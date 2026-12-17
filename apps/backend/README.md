# Backend (AWS Lambda)

[繁體中文](docs/README_zh-TW.md) | [English](docs/README_en-US.md)

部署於 AWS Lambda（容器映像模式）的工具 API，透過模組化路由架構提供 `/api/photos` 端點（Naver Blog 圖片擷取 + 圖片打包下載，採非同步 Polling），以及三條資源路由 `GET /api/jobs/{job_id}`、`POST /api/packages`、`GET /api/packages/{package_id}`（對應 `/api/photos` 的 `status`、`package`、`package_status`，平台 1.3.0 起由 API Gateway 對外提供，見下方「API 使用方式」與「部署」）。

後端 2.4.1 起，任務服務函式的程式也能接收一般任務（`POST /api/photos`、`create` 與 `claim` 的 `parser: "regular"`、`save_extraction_log`，並能派送照片函式的擷取 worker）。後端 2.5.0 起，照片函式的擷取 worker 改經任務服務認領任務、寫回結果與保存擷取 log（不再自己讀寫 S3 的 `jobs/`），每個任務最多擷取一次，見下方「背景擷取（擷取 worker）」。**但 `POST /api/photos` 仍接到照片函式**：改接任務服務是 change `05-point-photo-route-at-job-service`，提交與狀態查詢的舊 action 到 change `04-forward-photo-submissions-to-job-service` 才改，所以任務服務的 `POST /api/photos` 提交入口目前還沒有呼叫者，見下方「任務服務的一般任務提交」。

> 產品定位、系統架構、非同步 Polling 設計脈絡請參閱 monorepo root [README.md](../../README.md)。
> 共用規範（正體中文註解、Conventional Commits、版號管理）請參閱 monorepo root [CLAUDE.md](../../CLAUDE.md)。

## 專案架構

```text
.
├── src/                        # 原始碼
│   ├── app.py                  #   照片函式（原函式）的 Lambda 入口點：背景事件交給 workers（只執行這個入口負責的類型），其餘依 path 路由（匯入 routes.photos 登記 @route）
│   ├── packager_app.py         #   打包服務函式的 Lambda 入口點：背景事件交給 workers（只執行 package），HTTP 事件交給 routes/packages.py，其餘交給 packager/api.py 的內部 API
│   ├── job_service_app.py      #   任務服務函式的 Lambda 入口點：HTTP 事件交給 routes/jobs.py（GET /api/jobs/{job_id}；POST /api/photos 已能接收一般任務，還沒有呼叫者），其餘交給 jobs/api.py 的內部 API（get／get_packageable 讀取，以及七個寫入操作：Go 用其中六個，照片函式的擷取 worker 用 claim／complete／fail／save_extraction_log 四個，parser 為 regular 的 create 還沒有呼叫者），沒有背景 worker
│   ├── router.py               #   輕量級路由器（@route 裝飾器；is_http_api_event 辨識 API Gateway 的 HTTP 事件，path_parameter 取路徑參數）
│   ├── workers.py              #   背景 worker：@worker 註冊、dispatch 依入口負責的類型分派、invoke_async 自呼叫、invoke_sync 同步呼叫另一支函式、invoke_async_by_name 以非同步呼叫指定名稱的函式（ServiceCallFailure 說明呼叫失敗的分類）
│   ├── request_body.py         #   請求內容的嚴格檢查（read_request_body、MALFORMED_BODY_MESSAGE），照片函式與 POST /api/packages 共用
│   ├── routes/                 #   路由層：只負責請求解析、必填欄位驗證、action 分派與 HTTP 回應
│   │   ├── __init__.py         #     套件說明；不匯入任何子模組，各入口自己匯入需要的路由模組
│   │   ├── photos.py           #     /api/photos — 圖片擷取與打包的 action 分派（照片函式載入）
│   │   ├── jobs.py             #     GET /api/jobs/{job_id} 與 POST /api/photos（一般任務提交，還沒有呼叫者），依 routeKey 對照表處理（任務服務載入）
│   │   ├── job_responses.py    #     任務進度的回應對照（照片函式與任務服務共用）
│   │   ├── packages.py         #     POST /api/packages、GET /api/packages/{package_id}，依 routeKey 對照表處理（打包服務載入）
│   │   └── package_responses.py #    打包內部 API 結果的回應對照與狀態碼表（照片函式與打包服務共用）
│   ├── jobs/                   #   任務服務
│   │   ├── __init__.py         #     套件說明
│   │   ├── api.py              #     任務服務的內部 API：九個操作（get／get_packageable 讀取，create／confirm_dispatch／reject_dispatch／claim／complete／fail／save_extraction_log 寫入）的固定回傳格式與錯誤代號；create 與 claim 的 parser 接受 ai 與 regular
│   │   ├── client.py           #     打包服務與擷取 worker 呼叫任務服務的客戶端（讀 JOB_SERVICE_FUNCTION_NAME；get_packageable／claim／save_extraction_log 經 workers.invoke_sync 同步呼叫，complete／fail 經 workers.invoke_async_by_name 非同步呼叫；每次呼叫印一行 job_service_call）
│   │   ├── errors.py           #     任務規則的九個例外（只匯入標準函式庫，任務服務與客戶端共用）
│   │   ├── repository.py       #     任務文件與擷取 log 的讀寫（只負責放在哪裡、怎麼讀寫）
│   │   ├── service.py          #     任務規則：建立與提交、認領、AI 逾時收斂、可否打包、寫回結果與 log
│   │   └── submission.py       #     一般任務的提交流程：建立任務、派送擷取 worker、記錄派送被確定拒絕（POST /api/photos 呼叫，還沒有呼叫者）
│   ├── extraction/             #   圖片擷取
│   │   ├── __init__.py         #     套件說明
│   │   └── naver.py            #     Naver Blog 擷取（Playwright、去重、排序）與 photos worker（經任務服務認領任務、寫回結果與保存 log）
│   ├── packager/               #   打包服務
│   │   ├── __init__.py         #     套件標記（空檔）
│   │   ├── api.py              #     打包服務的內部 API：request_package／get_package 的固定回傳格式與錯誤代號
│   │   ├── client.py           #     照片函式呼叫打包服務的客戶端（讀 PACKAGER_FUNCTION_NAME，經 workers.invoke_sync 同步呼叫）
│   │   ├── selection.py        #     indices 驗證、快取鍵、依索引選圖
│   │   ├── filenames.py        #     ZIP 內檔名（所有任務共用一套規則）
│   │   ├── fetcher.py          #     核准圖片主機清單（IMAGE_HOSTS，只設定在打包服務函式）、網址與轉址驗證（所有任務）、被擋主機的 JSON 紀錄、併發下載
│   │   ├── archive.py          #     寫出 ZIP 並回傳大小
│   │   ├── repository.py       #     打包文件、快取索引、ZIP 上傳與下載連結、打包 log
│   │   ├── service.py          #     快取重用、建立並派送打包、查詢打包狀態
│   │   └── worker.py           #     package 打包 worker：串起下載、打包、上傳與狀態更新
│   ├── storage/                #   S3 儲存層
│   │   ├── __init__.py         #     套件說明
│   │   ├── s3.py               #     唯一的 S3 出口（client、bucket、讀寫、預先簽名網址）
│   │   └── keys.py             #     所有 S3 存放位置的唯一定義
│   ├── blog_url.py             #   Naver 部落格單篇文章網址的檢查與正規化（提交入口與擷取 worker 共用）
│   ├── data_models.py          #   JobStatus / PackageStatus / PhotoAction enum、任務服務內部 API 的 JobServiceOperation（九個操作）/ JobServiceErrorCode / JobSubmissionNext enum、呼叫失敗分類 CallFailureKind enum、打包服務內部 API 的 PackagerOperation / PackagerErrorCode enum、DownloadResult dataclass
│   ├── helper.py               #   輔助函數（時間計算、除錯輸出、log 收集）
│   └── response_builder.py     #   HTTP Response Builder（含 CORS headers；build_response 的 extra_headers 讓路由加上只屬於這一次回應的標頭，例如 Cache-Control）
├── tests/                      # 測試
│   ├── build_config_support.py #   建置設定看守測試共用的輔助函式
│   ├── flow_fakes.py           #   流程測試用的替身（記憶體 S3、Lambda（含同步呼叫）、擷取與圖片下載）
│   ├── flow_wiring.py          #   流程測試的接線（把替身接到後端模組，並依函式分派到照片函式、打包服務與任務服務三個入口）
│   ├── test_*.py               #   unittest 測試（含 test_architecture_boundaries.py 模組邊界看守）
│   └── api.http                #   REST Client API 測試檔（POST /api/photos 與三條資源路由的範例）
├── Dockerfile                  # 容器映像定義（基底 mcr.microsoft.com/playwright/python:v1.65.3-noble，Python 3.12）
├── .python-version             # Python 版本（3.12），本機、CI 與映像共用
├── pyproject.toml              # 後端版號、依賴（正式與 dev 群組）、uv 版本與 Ruff 設定
└── uv.lock                     # 依賴的鎖定版本（以 uv lock 產生，不要手動編輯）
```

> 共用的任務案例 `contracts/job/cases.json`、任務服務寫入操作的請求與回應範例 `contracts/job/operations.json`（兩者由 Python 與 Go 後端共用），以及文章網址案例 `contracts/job/blog_urls.json`（Python、Go 後端與 Web 共用）放在 repo 根目錄，不在這個資料夾裡；說明見 [`contracts/job/README.md`](../../contracts/job/README.md)。

> 後端沒有部署腳本或 Makefile 部署目標：Lambda、S3、IAM 與 API Gateway 都由 monorepo 的 [`infra/`](../../infra/README.md) CloudFormation 模板定義，部署流程見下方「部署」。

## 環境變數設定

將 `.env.example` 複製為 `.env`（`.env` 不進版控），只需要填本機開發用到的值：

```bash
# AWS 區域（tests/api.http 使用）
AWS_REGION=your_aws_region

# API Gateway ID（tests/api.http 的 REST Client 測試使用）
API_GATEWAY_ID=your_api_gateway_id

# S3 設定（非同步任務儲存）
S3_BUCKET_NAME=your_s3_bucket_name
```

**`.env` 不放 AWS 金鑰。** 部署已全面改走 CloudFormation 與 GitHub OIDC，本機不再需要部署用的金鑰。Lambda 執行時用的環境變數（`S3_BUCKET_NAME`、`DEBUG_MODE`、`PACKAGER_FUNCTION_NAME`、`JOB_SERVICE_FUNCTION_NAME` 等，其中 `JOB_SERVICE_FUNCTION_NAME` 只有照片函式與打包服務函式有；以及只設定在打包服務函式的 `IMAGE_HOSTS`，與只設定在任務服務函式的 `EXTRACTION_FUNCTION_NAME`）由 `infra/photo-resources.yaml` 設定，不在這個檔案裡。

## 部署

後端不從本機部署。所有 AWS 資源都由 [`infra/`](../../infra/README.md) 的 CloudFormation 模板管理，部署由 GitHub Actions 或有核准身分的本機操作完成：

| 環境 | 怎麼部署 | 說明 |
|------|----------|------|
| 正式 | 合併到 `main`，由 **Backend CD** 自動部署 | 以 GitHub OIDC 取得正式部署角色，建好映像後經 CloudFormation 只更新 `prod-photo-resources`，更新成功才建立 tag 與 Release。API Gateway（`prod-api-gateway`）由 **Platform CD** 部署，有自己的版號（`infra/platform/VERSION`），不在這裡部署。Go 版 AI 解析器（`prod-ai-parser`）有自己的版號與 **Backend Go CD**，不在這裡部署，見 [`apps/backend-go/README.md`](../backend-go/README.md) |
| 測試 | 手動執行 **Deploy Test** workflow（`.github/workflows/deploy-test.yml`） | 輸入要部署的分支或 commit，映像取自該 commit，模板與參數檔一律取自 `main`；合併到 `main` 不會部署測試環境 |
| 帳戶基礎（部署角色、執行角色、ECR repository） | 本機以暫時啟用的 `naver-prod-deployer` 部署 | 不由 CD 部署；步驟見 [`infra/README.md`](../../infra/README.md) |

測試環境的手動觸發方式：

```bash
gh workflow run deploy-test.yml --ref main -f ref=<要部署的分支或 commit>
```

部署出問題時的回復、緊急程序與發版前檢查清單，請看 [`infra/README.md`](../../infra/README.md) 的「回復與緊急程序」與「發版檢查清單」。

> 打包服務函式分三個 PR 依序上線：先加入打包服務函式（已完成，不升版號）、再讓照片函式改成轉呼叫打包服務（已完成，後端 2.1.1，2026-12-11 正式部署）、最後讓照片函式交出 `packages/*` 權限與 `IMAGE_HOSTS`、不再執行打包 worker（已完成，後端 2.1.2，2026-12-11 正式部署）。原計畫第三個 PR 要距第二個 PR 的正式部署至少 6 小時才合併，讓部署前已排給照片函式的打包 worker 事件先處理完；實際由擁有者決定提早合併，合併後確認正式環境沒有打包停在 `processing`。步驟與回復順序見 [`infra/README.md`](../../infra/README.md) 的「打包服務拆分的部署順序」。

> 任務服務函式分兩個 PR 依序上線：第一個 PR 新增任務服務函式，並讓打包服務改成經它讀任務（已完成，後端 2.2.2，2026-12-15 正式部署；打包服務角色當時仍保留 `jobs/*` 的讀寫權限）；第二個 PR 在第一個 PR 正式部署並確認後才合併，收回打包服務角色的 `jobs/*` 權限（已完成，後端 2.2.3，2026-12-15 正式部署）。現在打包服務只經任務服務讀任務，角色沒有任何 `jobs/*` 權限。步驟、預覽變更清單與回復順序見 [`infra/README.md`](../../infra/README.md) 的「任務服務拆分的部署順序（兩個 PR）」。

> 三條資源路由（`GET /api/jobs/{job_id}`、`POST /api/packages`、`GET /api/packages/{package_id}`）也分兩個 PR 依序上線（2026-12-16 都已上線：`backend-v2.3.0`、`platform-v1.3.0`），**順序是先後端、後平台，不能顛倒**：第一個 PR 是後端 2.3.0，三支函式都換成新映像，新程式能回應新路由，但 API Gateway 還沒設定這些路由；確認 Backend CD 部署成功後，才合併第二個 PR（平台 1.3.0），在 API Gateway 加上三條路由與呼叫權限，CORS 允許方法加上 `GET`。順序反過來時，新路由會打到舊程式：舊的任務服務與打包服務會把 HTTP 事件當成無法辨識的內部請求，回不含 `statusCode` 的 `bad_request` 物件，API Gateway 會把它當成 HTTP 200 的內容送出（不是 404）。平台 1.3.0 上線後，`prod-photo-resources` 的映像最早只能回復到 `backend-v2.3.0`；要退得更早，須先回復平台。

> 任務服務接收一般任務（change `02-accept-regular-jobs-in-job-service`，後端 2.4.1）只有一個 PR，不必排順序，因為新能力都還沒有呼叫者：模板只多兩處，任務服務角色多了呼叫照片函式的權限（Sid `LambdaExtractionInvoke`），任務服務函式多了環境變數 `EXTRACTION_FUNCTION_NAME`，其餘是程式。API Gateway 的模板（`infra/platform/api-gateway.yaml`）不變。照片函式的擷取 worker 改用任務服務是 change `03-move-extraction-worker-to-job-service`（後端 2.5.0，見下一段），API Gateway 的路由切換（change `05-point-photo-route-at-job-service`）還沒有做。步驟與預覽變更清單見 [`infra/README.md`](../../infra/README.md)。

> 擷取 worker 改經任務服務（change `03-move-extraction-worker-to-job-service`，後端 2.5.0）只有一個 PR，單獨演練與上線：模板只多兩處，照片函式的角色多了呼叫任務服務的權限（Sid `LambdaJobServiceInvoke`），照片函式多了環境變數 `JOB_SERVICE_FUNCTION_NAME`；其餘是程式。照片函式的 S3 權限（`jobs/*`）保留到 change `06-retire-photo-function-routes`，因為舊的提交與狀態查詢還在照片函式裡讀寫 `jobs/`，部署當下還在執行的舊 worker 也會直接寫 `jobs/`。回復的做法是 revert 這個 PR，再把後端版號改成比最新的 `backend-v*` tag 更新的 patch（2.5.0 之後沒有別的版本時，在 `apps/backend` 執行 `uv version 2.5.1`；revert 之後檔案裡是 2.4.1，不要用 `uv version --bump patch`）：舊 worker 直接讀寫 `jobs/`，S3 權限仍在，所以回復是安全的。步驟與預覽變更清單見 [`infra/README.md`](../../infra/README.md) 的「擷取 worker 改經任務服務的部署」。

## API 使用方式

### 請求內容格式（所有 action 共通）

`POST /api/photos` 的請求內容必須是標準的 JSON 物件。以下任一情況，不論 `action` 是什麼，一律回 HTTP 400，不會建立任務，也不會呼叫打包服務：

- 不是合法的 JSON（包括巢狀太深、解析器無法處理；`isBase64Encoded` 為真的 base64 文字不會解碼，也算不合法）
- 含 `NaN`、`Infinity`、`-Infinity`，或大到溢位成無限大的數字（例如 `1e400`）
- 不是 JSON 物件（例如陣列、字串、數字或 `null`）
- 有字串無法以 UTF-8 編碼，也就是含落單的代理字元（例如 JSON 跳脫 `\ud800`）；成對的跳脫（例如 `\ud83d\ude00`，合起來是 😀）照常接受。物件的鍵、用不到的欄位與陣列元素也會檢查

回應（HTTP 400）：

```json
{
  "error": "請求內容格式錯誤，請檢查輸入後再試一次。"
}
```

錯誤訊息固定，不會帶回請求裡的任何文字。沒有請求內容（HTTP 請求沒有 body，或 body 是空字串）時視同空物件 `{}`，照各 action 原本的規則處理（例如提交下載會回 `缺少 blog_url 參數`）。請求內容寫成 `null` 不算沒有內容，同樣依上面第三點回 400。`POST /api/packages` 的請求內容用同一套檢查，不合格一樣回 HTTP 400 與同一句訊息（見下方「資源路由」）。

### `POST /api/photos` — 圖片擷取

#### 提交下載請求

```json
{
  "action": "download",
  "blog_url": "https://blog.naver.com/username/12345"
}
```

`blog_url` 必須是單篇 Naver 部落格文章的網址。它會先去掉前後的空白（Unicode 定義的 `White_Space` 字元，和 Go 的 `strings.TrimSpace` 相同；U+001F 這類控制字元不算空白，不會被去掉），再依下面的規則檢查，全部符合才會建立任務。Web、Go 後端與這個後端用同一套規則，並以同一份案例檔 [`contracts/job/blog_urls.json`](../../contracts/job/blog_urls.json) 測試：

- 必須是字串
- 以 UTF-8 編碼後最多 2048 位元組
- 以 `https://` 開頭；只有 ASCII 的 `A`–`Z` 視同小寫，所以 `HTTPS://` 也行，但 `ſ`（U+017F）這類看起來像字母的非 ASCII 字元不算
- 不含控制字元（例如換行、Tab；範圍是 U+0000–U+001F 與 U+007F）與反斜線 `\`，每個 `%` 後面都要接兩個十六進位數字
- 主機剛好是 `blog.naver.com` 或 `m.blog.naver.com`（只有 ASCII 的 `A`–`Z` 視同小寫）；帳號密碼、連接埠（連空的連接埠，例如 `https://blog.naver.com:/...`，也不行）、`%`、結尾的點與其他寫法的主機都不合格
- 路徑不含 `%2F` 或 `%5C`（大小寫都算），並照原樣讀取，不處理 `.` 與 `..`；查詢不含 `;`
- 路徑與查詢都要能還原成合法的 UTF-8；查詢的每一段都要檢查，連這個網址用不到的參數也一樣（例如 `?x=%FF` 會讓整個網址不合格）
- 是下面三種單篇文章寫法之一；其他查詢參數與片段不影響結果，參數名稱分大小寫：
  - `/{blogId}/{logNo}`，結尾可以多一個 `/`
  - `/PostView.naver` 或 `/PostView.nhn`（結尾不能有 `/`），查詢剛好有一個 `blogId` 與一個 `logNo`，順序不拘
  - `/{blogId}`，結尾可以多一個 `/`，查詢剛好有一個 `logNo`
- 部落格 ID 以 Unicode 的字母或數字開頭，只含 Unicode 字母、數字、`_` 與 `-`，最多 64 個字元；文章編號是 1 到 20 個 ASCII 數字，不能全是 0

合格時，任務與擷取 worker 用的都是「正規網址」`https://blog.naver.com/{blogId}/{logNo}`：一律是桌面版主機；部落格 ID 以 UTF-8 編碼，除了 ASCII 字母、數字、`-` 與 `_` 以外的每個位元組都寫成 `%` 加兩位大寫十六進位（例如 `한글` 寫成 `%ED%95%9C%EA%B8%80`）；文章編號原樣保留，前導零不去掉。使用者送來的其他寫法（手機版主機、大小寫、前後空白、查詢參數、片段）都不會被保存，例如 `https://m.blog.naver.com/user/12345/?from=share#photos` 保存為 `https://blog.naver.com/user/12345`。

回應（HTTP 202）：

```json
{
  "job_id": "uuid-string",
  "status": "processing"
}
```

回應（HTTP 400）：本文是 `{"error": "<訊息>"}`。下面兩種情況都不建立任務、不寫入 S3、不派送 worker：

| 情況 | 訊息 |
|------|------|
| 沒帶 `blog_url`，或值是 `null`、空字串 | `缺少 blog_url 參數` |
| 值不是字串（例如數字、陣列）、只有空白，或不符合上面的規則（包含主機正確、但不是單篇文章的網址，例如部落格首頁） | `請貼上單篇 Naver 部落格文章的網址。` |

擷取 worker 認領任務之後，會用同一個函式（`blog_url.normalize_blog_url`）檢查任務裡保存的網址（事件帶的網址一律忽略），瀏覽器開啟的就是它回傳的正規網址（一律是桌面版主機，不再另外改寫網址）。正常提交的網址早就是正規網址，會通過這次檢查；它擋下的是共用網址規則之前建立的舊任務（例如更早的版本接受過的部落格首頁網址）。若檢查不合格，任務會變成 `failed`，查詢狀態時回 HTTP 500，`result` 只有 `error`，內容是上表第二列的訊息。

#### 背景擷取（擷取 worker）

提交後，照片函式以非同步呼叫自己，派送 `photos` worker（照片函式的提交派送的事件帶 `job_id` 與 `blog_url`，任務服務的提交入口派送的事件只帶 `job_id`）。worker 只看事件的 `job_id`，網址一律取自它認領回來的任務；任務與擷取 log 都經任務服務函式讀寫，worker 自己不讀寫 S3。每次執行依序做：

1. **認領**：以新產生的認領代號（UUID）呼叫任務服務的 `claim`。拿到任務才繼續；任務不存在、已結束、已被別的認領代號認領、已逾期，或任務服務依規則拒絕時，只印一行 `extraction_skipped`（`reason` 依序是 `job_not_processing`、`already_claimed`、`job_expired`、`claim_refused`），不擷取就正常結束。任務服務沒有並行名額時，worker 以錯誤結束，由 Lambda 重送事件；結果不明（例如函式錯誤、逾時）時，以同一個認領代號再認領一次。Lambda 重送同一個事件時得到 `already_claimed`，所以每個任務最多擷取一次：記憶體用完的文章不再有第二次機會，要等任務期限才變成失敗（#125）。
2. **完成期限**：呼叫結束時間與任務期限較早的那個，再提早 20 秒。認領之後已經過了就不擷取，印一行 `extraction_skipped`（`finishing_deadline_passed`）並回報逾時失敗。
3. **擷取**：檢查網址、啟動瀏覽器擷取圖片；擷取卡住時，到完成期限由背景計時器回報逾時失敗、停止瀏覽器、保存 log。
4. **寫回**：以非同步呼叫送出 `complete` 或 `fail`（最多試 2 次，每次最多等 1 秒）；結果超過 256 KiB 時改送內容很小的失敗，並印一行 `result_too_large`。送不出時先保存 log，再以錯誤結束。
5. **保存 log**：認領成功之後，一定經任務服務保存擷取 log（連線最多等 1 秒、回應最多等 3 秒，只送一次）；保存失敗只印一行 `extraction_log_not_saved`，不影響結果。

這些紀錄與每次呼叫任務服務的 `job_service_call` 都寫在照片函式的日誌群組，說明見下方「Lambda 函式設定」；程式細節見 [`CLAUDE.md`](CLAUDE.md) 的「擷取 `extraction/`」。

#### 查詢任務狀態

```json
{
  "action": "status",
  "job_id": "uuid-string"
}
```

回應（完成，HTTP 200）：

```json
{
  "job_id": "uuid-string",
  "status": "completed",
  "result": {
    "total_images": 10,
    "successful_downloads": 10,
    "failure_downloads": 0,
    "image_urls": [
      "https://postfiles.pstatic.net/...",
      "https://postfiles.pstatic.net/..."
    ],
    "errors": [],
    "elapsed_time": 15.23
  }
}
```

### `POST /api/photos` — 圖片打包（Web 端下載用）

瀏覽器因 CORS 限制無法直接下載 Naver CDN 圖片，透過此功能在伺服器端打包為 ZIP 並產生 pre-signed 下載連結。支援快取：相同 job_id + indices 的重複請求會直接回傳現有 ZIP 的下載連結。

#### 提交打包請求

```json
{
  "action": "package",
  "job_id": "uuid-string",
  "indices": [0, 2, 4]
}
```

`job_id` 必須是非空字串：缺少、空字串或不是字串（例如數字）都回 HTTP 400（`缺少 job_id 參數`）。`indices` 為選填，省略時打包全部圖片。

回應（新任務，HTTP 202）：

```json
{
  "package_id": "uuid-string",
  "status": "processing"
}
```

回應（快取命中，HTTP 200）：

```json
{
  "package_id": "uuid-string",
  "status": "completed",
  "download_url": "https://s3...presigned-url",
  "file_count": 10,
  "file_size": 52428800
}
```

#### 查詢打包狀態

```json
{
  "action": "package_status",
  "package_id": "uuid-string"
}
```

回應（完成，HTTP 200）：

```json
{
  "package_id": "uuid-string",
  "status": "completed",
  "download_url": "https://s3...presigned-url",
  "file_count": 10,
  "file_size": 52428800
}
```

`package_id` 同樣必須是非空字串，缺少、空字串或不是字串都回 HTTP 400（`缺少 package_id 參數`）。

#### 打包的錯誤回應

打包的入口邏輯與打包 worker 在打包服務函式執行（見下方「Lambda 函式設定」），打包服務再向任務服務函式讀任務；照片函式把打包服務的結果轉成 HTTP 回應（新路由 `POST /api/packages`、`GET /api/packages/{package_id}` 由打包服務函式自己用同一份對照轉成回應，所以下表的狀態碼與訊息兩邊相同；只有「照片函式呼叫打包服務被 Lambda 拒絕」的 503 屬於舊 action，新路由沒有照片函式這一跳），錯誤回應的本文是 `{"error": "<訊息>"}`：

| 狀態碼 | 情況 |
|--------|------|
| 400 | `job_id`／`package_id` 缺少、空字串或不是字串；`indices` 格式錯誤 |
| 404 | 任務或打包不存在 |
| 409 | 任務尚未完成或已失敗，不能打包 |
| 500 | AI 任務資料格式錯誤，無法打包；`package_status` 查到打包失敗（回應另帶 `error`）；打包服務發生內部錯誤 |
| 503 | 打包服務忙碌中（Lambda 沒有可用的並行名額，打包服務本身或它呼叫的任務服務都算），請稍後再試；Web 的 `GET /api/packages/{package_id}` 會自動重試，`POST /api/packages` 只送一次、要使用者自行重試（舊頁面的 `package_status` 與 `package` 也是同樣的處理） |

### 資源路由（`GET /api/jobs/{job_id}`、`POST /api/packages`、`GET /api/packages/{package_id}`）

這三條路由是 `POST /api/photos` 的 `status`、`package`、`package_status` 三個 action 的對應新路由：狀態碼與回應內容和舊 action 相同，只是每個動作各有自己的路徑與 HTTP 方法，由負責那項工作的函式直接回應，不再經過照片函式。

> 這三條路由隨後端 2.3.0 與平台 1.3.0 於 2026-12-16 上線；`POST /api/photos` 與它的舊 action 照常可用。Web 1.9.0 起使用這三條新路由，舊 action 只剩 1.8.2 以前的舊頁面使用，到 #69 下架。

| 路由 | 回應的函式 | 對應的舊 action |
|------|------------|-----------------|
| `GET /api/jobs/{job_id}` | 任務服務函式（`<stack 名稱>-python-jobs`，入口 `job_service_app.lambda_handler`） | `status` |
| `POST /api/packages` | 打包服務函式（`<stack 名稱>-python-packager`，入口 `packager_app.lambda_handler`） | `package` |
| `GET /api/packages/{package_id}` | 打包服務函式 | `package_status` |

#### 查詢任務狀態：`GET /api/jobs/{job_id}`

不帶請求內容。回應（HTTP 200、404、500、503）與 `action: "status"` 相同，見上方「查詢任務狀態」。

#### 建立打包：`POST /api/packages`

```json
{
  "job_id": "uuid-string",
  "indices": [0, 2, 4]
}
```

`job_id` 必須是非空字串，缺少、空字串或不是字串都回 HTTP 400（`缺少 job_id 參數`）；`indices` 為選填，省略時打包全部圖片，格式錯誤回 400。請求內容用與 `POST /api/photos` 相同的嚴格檢查，不合格回 HTTP 400（`請求內容格式錯誤，請檢查輸入後再試一次。`），以上兩種 400 都不讀寫 S3、不呼叫任何 Lambda。回應（新任務 HTTP 202、快取命中 HTTP 200）與 `action: "package"` 相同，見上方「提交打包請求」。

#### 查詢打包狀態：`GET /api/packages/{package_id}`

不帶請求內容。`package_id` 缺少回 HTTP 400（`缺少 package_id 參數`）。回應（HTTP 200、404，打包失敗時 500）與 `action: "package_status"` 相同，見上方「查詢打包狀態」。

#### 共通規則

- **錯誤回應**：狀態碼與訊息和舊 action 完全相同（見上方「打包的錯誤回應」）。
- **`Cache-Control`**：兩條 `GET` 路由的每個回應（含 400 與錯誤回應，未知路由的 404 除外）都帶 `Cache-Control: no-store`，進度與下載連結不會被瀏覽器或中間的快取重用；`POST /api/packages` 與 `POST /api/photos` 不帶。
- **未知路由**：函式收到模板設定了、程式卻不認得的路由時（兩邊的路由名稱對不上），回 HTTP 404（`未知的路徑: <path>`），並印出一行 JSON 紀錄 `{"event": "http_route_unknown", "route_key": ...}`。API Gateway 只會送出模板設定的路由，所以出現這筆紀錄代表模板與程式的路由名稱不一致；404 不進錯誤監控，這筆紀錄是唯一的線索，要用 CloudWatch Logs Insights 在任務服務或打包服務的日誌群組以 `event = "http_route_unknown"` 查詢。
- **並行名額**：`POST /api/packages` 在呼叫任務服務的期間佔 2 個並行名額（打包服務、任務服務），比舊 `package` action 的 3 個少了照片函式那一個；任務服務沒有名額時一樣回 HTTP 503「打包服務忙碌中，請稍後再試。」。函式本身沒有並行名額（被 Lambda 拒絕）時，是 API Gateway 自己回錯誤，不是這支程式回的。2026-12-16 在測試環境把任務服務與打包服務的保留並行數暫時設成 0 實測：三條路由都回 HTTP 503 `{"message":"Service Unavailable"}`，並帶 `access-control-allow-origin`，瀏覽器讀得到狀態碼；Web 1.9.0 的 GET 查詢最多送 3 次（兩條 GET 共用同一段重送，實測任務輪詢送了 3 次）、`POST /api/packages` 只送一次，之後都顯示「伺服器暫時無法使用，請稍後再試」（`errorServerUnavailable`），不是舊路徑的「打包服務忙碌中，請稍後再試。」。

### 任務服務的一般任務提交（`POST /api/photos`，還沒有呼叫者）

後端 2.4.1 起，任務服務函式（`<stack 名稱>-python-jobs`）的程式有一條 `POST /api/photos` 提交入口（`routes/jobs.py`），請求規則、錯誤訊息與回應碼比照 Go 後端的 `POST /api/photos/agent`。**這條路由目前沒有流量**：API Gateway 的 `POST /api/photos` 仍接到照片函式（上面「`POST /api/photos` — 圖片擷取」的 `action: "download"`），改接到任務服務是 change `05-point-photo-route-at-job-service`；照片函式的擷取 worker 自後端 2.5.0（change `03-move-extraction-worker-to-job-service`）起已經任務服務認領任務、寫回結果與保存 log，而且只看事件的 `job_id`（這條路由派送的事件正是只帶 `job_id`），所以這條路由接上之後 worker 不必再改。所以下面描述的是已寫好、已部署但還沒被使用的行為。

請求：本文只有 `blog_url`（不帶 `action`），標頭帶 `Idempotency-Key`（UUID，就是任務的 `job_id`）：

```json
{
  "blog_url": "https://blog.naver.com/username/12345"
}
```

- **檢查順序**：本文 → 文章網址 → `Idempotency-Key`，第一個不合格的項目決定回應；網址排在 key 之前，所以兩者都不合格時看到的是請貼上單篇文章網址的訊息。
- **本文**：不可以標成 base64（這個後端不解碼，不論內容是不是合法 JSON）、以 UTF-8 計算最多 16384 位元組（剛好 16384 照常接受）、必須通過上面「請求內容格式」的嚴格檢查，而且只能有 `blog_url` 一個欄位（只有大小寫不同的 `BLOG_URL` 也算多餘的欄位，Go 後端則接受它，兩邊在這一點不同，只有直接呼叫 API 的人會碰到，Web 只送小寫的 `blog_url`）；`blog_url` 不是字串也不是 `null` 時同樣回格式錯誤。
- **文章網址**：用和 `action: "download"` 相同的規則（`blog_url.normalize_blog_url`），不合格回 `請貼上單篇 Naver 部落格文章的網址。`。
- **`Idempotency-Key`**：標頭剛好一個（名稱不分大小寫）、值去掉前後空白後是標準寫法的 UUID（版本數字 1 到 8、變體數字 8、9、a、b，大小寫都接受），轉成小寫當成 `job_id`；重送同一把 key 是安全的。

| 狀態碼 | 情況 | 本文 |
|--------|------|------|
| 202 | 任務已受理（新建立並派送成功，或重送時任務已受理、已完成） | `{"job_id": ..., "status": "processing"}` |
| 400 | 本文、網址或 `Idempotency-Key` 不合格 | 本文與 key 不合格是 `這次送出的內容無法處理，請重新整理頁面後再試一次。`，網址不合格是 `請貼上單篇 Naver 部落格文章的網址。`；都不呼叫任何任務操作與 Lambda |
| 409 | 同一把 key 已綁定其他任務，或已用於另一篇文章 | `這次送出與先前的請求衝突，請重新送出一次。` 或 `這次送出與先前另一篇文章的請求衝突，請重新送出一次。` |
| 500 | 重送時任務已失敗（或已逾期），或派送被確定拒絕而任務標成失敗 | 任務保存的失敗說明；沒有時是 `照片擷取失敗，請稍後再重新提交。` |
| 503 | 任務服務回了其他錯誤代號，或派送結果不明（任務維持處理中，同一把 key 再送會重新派送） | `服務暫時忙碌，請稍後再試一次。` |

流程：經 `jobs.api` 的 `create`（`parser: "regular"`，期限 480 秒）建立任務，再以 `InvocationType: Event` 非同步呼叫環境變數 `EXTRACTION_FUNCTION_NAME` 指定的照片函式，只呼叫一次、關閉 AWS SDK 的重試；事件是 `{"_async_worker": true, "_worker_type": "photos", "job_id": <任務 ID>}`，**不帶網址**，worker 之後認領任務時才從任務取得網址。派送結果：狀態碼 202 算已確認；AWS 回 400、403、404、413 算確定拒絕，呼叫 `reject_dispatch`（任務還沒受理時把它標成失敗，已受理就維持原狀、回已受理）；其他情況（逾時、連線錯誤、節流、函式更新中、服務端錯誤、非 202）算結果不明。不呼叫 `confirm_dispatch`：一般任務在 worker 認領之前都算沒有受理。`EXTRACTION_FUNCTION_NAME` 沒設定時，請求檢查通過之後、建立任務之前，這次呼叫就以函式錯誤結束，不建立任務。

回應只帶 CORS 標頭，不帶 `Cache-Control`。紀錄（一行 JSON，不受 `DEBUG_MODE` 影響，事件名稱與欄位和 Go 相同，不放網址、函式名稱、ARN 或帳號 ID）：`submit_rejected`（400、409，以及任務服務回了錯誤代號的 503；`reason` 是 `invalid_request`、`key_bound_to_other_job`、`key_used_for_other_article` 或 `job_service_rule_error`）與 `dispatch_failure`（派送沒有被確認時；`failure_kind` 是 `rejected` 或 `outcome_unknown`，另有 `error_type`，以及 AWS 錯誤才有的 `error_code`、`error_http_status`）；派送結果不明時只印 `dispatch_failure`。紀錄寫在任務服務函式的日誌群組 `/aws/lambda/<stack 名稱>-python-jobs`。

### 回應欄位說明（photos）

| 欄位 | 說明 |
|------|------|
| `job_id` | 任務 ID（用於輪詢查詢） |
| `status` | 任務狀態（`processing` / `completed` / `failed`） |
| `result.total_images` | 文章中找到的圖片總數 |
| `result.successful_downloads` | 成功取得 URL 的圖片數量 |
| `result.failure_downloads` | 處理失敗的圖片數量 |
| `result.image_urls` | 圖片 URL 清單 |
| `result.errors` | 錯誤訊息清單 |
| `result.elapsed_time` | 處理時間（秒） |

## CI/CD（GitHub Actions）

- **Backend CI**（`.github/workflows/backend-ci.yml`）：`apps/backend/**`、`contracts/job/**`（Python 與 Go 後端共用的任務案例，以及 Python、Go 與 Web 三邊共用的文章網址案例 `blog_urls.json`；Web CI 也監聽這個資料夾）、photo-resources 模板（`infra/photo-resources.yaml`）、它的兩份參數檔（正式與測試）、`infra/contract/shared/**`、`infra/contract` 根套件（`infra/contract/*.go`、`go.mod`、`go.sum`）或 workflow 本身（`.github/workflows/backend-ci.yml`）有變動時觸發，包含五個 job；同一個 PR 有新的推送時會取消還在執行的舊 run，`push` 到 `main` 與手動執行的 run 各自獨立、不會被取消：
  - `lint`：唯讀的 Ruff lint + format 檢查（以 uv 安裝 `uv.lock` 鎖定版本的 ruff，checkout 不保存憑證）。檢查的是 PR 分支最新的 commit；不會自動修正的情況（`push`、手動執行、來自 fork 的 PR）有問題就直接 fail。來自本 repo 的 PR 上有問題時這個 job 維持通過，改由 `lint-autofix` 修正並回報結果；這幾個 CI 有 paths 過濾，沒觸發的 workflow 會讓必要檢查一直停在等待，目前不建議把它們的 job 設成分支保護的必要檢查；之後要設時三個修正 job 也要計入。詳見 [`infra/README.md`](../../infra/README.md) 的「workflow 一覽」。
  - `lint-autofix`：只在來自本 repo 的 PR 上、`lint` 發現問題時執行（fork 的 PR 拿不到 App 的私鑰，修正推不回 fork），以 GitHub App 的安裝 token checkout 並推回修正（`GITHUB_TOKEN` 只能讀取），推回的 commit 會觸發 CI，修正 commit 的作者是 App 的 bot（App 與 repo 設定見 [`infra/README.md`](../../infra/README.md) 的「GitHub App 與 repo 設定」）；只套用 Ruff 的安全修正（`ruff check --fix`，不帶 `--unsafe-fixes`）與 `ruff format`，修正後先檢查，通過才把變更 commit 回 PR branch；仍有問題就不推回任何修正、讓 PR 失敗，由人在本機處理（先檢查再推回，修不掉的問題不會被推回 PR 分支）。和 Backend Go CI、Web CI 的 `format-autofix` 排隊執行（共用同一個 concurrency group），三邊同時有問題時不會互相讓推送被拒。
  - `test`：以 `uv sync --locked` 安裝 `uv.lock` 鎖定的依賴後執行 Python 單元測試；`uv.lock` 與 `pyproject.toml` 不一致時直接失敗。
  - `templates`：對 photo-resources 模板執行 `cfn-lint`，並執行 `infra/contract` 的 `shared` 一致性測試，作為部署到正式環境前的關卡。
  - `image`：以和 Backend CD 相同的旗標（關閉 provenance 與 SBOM、`linux/amd64`）建置 Python 映像，只建置、不推送，沒有任何 AWS 權限；Dockerfile 或依賴出錯在 PR 階段就會發現。
- **Backend CD**（`.github/workflows/backend-cd.yml`）：Backend CI 成功後透過 `workflow_run` 觸發。檔案本身只剩觸發條件、來源條件、workflow 層級的權限與 `concurrency`，以及一個傳入 Python 元件設定的呼叫 job；`build`、`deploy` 兩個 job 的步驟在可重複使用的 workflow `.github/workflows/deploy-component.yml`，`release` job 的步驟在它再呼叫的 `.github/workflows/release-component.yml`（Backend Go CD 與 Platform CD 也走同一條呼叫鏈）。每個 job 都只處理「本 repo 推送到 `main` 的 commit」：CI 必須成功、由 `push` 觸發、來源 repository 是本 repo（不是 fork）、分支是 `main`，而且 checkout 的 commit 必須是 `origin/main` 的祖先，否則 job 失敗。
  1. **build**（只有 `contents: read`，沒有任何 AWS 權限）：從 `apps/backend/pyproject.toml` 讀取 `project.version`，組成 `backend-v<semver>` tag；該 tag 已存在時略過並輸出 notice（不建置、不部署，見下方「發版流程」）；建構 Docker 映像（context = `apps/backend`）並存成 artifact（保存 1 天）。
  2. **deploy**（`environment: production`，唯一能申請 OIDC token 的 job）：載入 build 建好的映像，以標籤 `<version>-<commit 前 12 碼>` 推送到正式 ECR；再以映像 digest、`infra/params/` 的參數檔與正式 CloudFormation 執行角色，只更新 `prod-photo-resources`（API Gateway 由 Platform CD 負責）。這個 job 不安裝任何套件，也不執行該 commit 的腳本。
  3. **release**（只有 `contents: write`）：取得自上次 tag 以來的 commit 記錄（路徑含 `apps/backend`、photo-resources 模板與它的兩份參數檔）；在 macOS runner 以 LKAIKit 的 `lkai`（供應商與模型設定於 `.github/lkai.json`）生成正體中文 Release Notes（fallback: 原始 commit log）；在已部署的 commit 上建立 git tag `backend-v<semver>` 並發布 GitHub Release（title = `Backend v<semver>`）。

**GitHub 設定**：`production` environment（部署分支只允許 `main`）的 secret `AWS_ACCOUNT_ID`；repository secret `LKAI_ANTHROPIC_API_KEY`（Release Notes）。Backend CD 不再使用任何 AWS 金鑰。區域與帳號 ID 的來源：
- **區域**（`ap-northeast-1`）由 `backend-cd.yml` 以輸入 `aws_region` 傳給可重複使用的 workflow，不再讀 `production` environment 的變數 `AWS_REGION`（呼叫端的 job 不能使用 environment，讀不到它）。
- **帳號 ID** `AWS_ACCOUNT_ID` 只存在 `production` environment 的 secret，三個呼叫端（`backend-cd.yml`、`backend-go-cd.yml` 與 `platform-cd.yml`）都以同名運算式指名傳入（依 GitHub 文件，呼叫端仍須傳入 secret，即使它只存在 environment 也可以指名傳入）；被呼叫的 workflow 裡宣告 `environment: production` 的 `deploy` job 拿到的是 environment 的值，並在取得 AWS 憑證前檢查它是 12 位數字。沒傳入時 secret 會解析為空字串而不報錯，所以可重複使用的 workflow 把它宣告為 `required: true`（只檢查呼叫端有沒有傳入，不檢查值）。呼叫端另以指名的方式傳入 Release Notes 用的四個 `LKAI_*` secret（`LKAI_ANTHROPIC_API_KEY`、`LKAI_OPENAI_API_KEY`、`LKAI_GEMINI_API_KEY` 三個 API 金鑰與 `LKAI_CODEX_ACCESS_TOKEN`），不使用 `secrets: inherit`。

**發版流程**：在 `apps/backend` 執行 `uv version --bump patch`（或 `minor`、`major`），它會同時修改 `pyproject.toml` 的 `project.version` 與 `uv.lock` 裡記錄的專案版號（只改 `pyproject.toml` 的話，CI 的 `uv sync --locked` 會失敗；手動改了就接著執行 `uv lock`）→ 經 PR merge 到 main → Backend CI 綠 → Backend CD 自動部署並建立 `backend-v<version>` release。程式、photo-resources 模板或它的正式參數檔（`infra/params/prod-photo-resources.json`）有變動都要 bump 版號；沒有 bump 時 Backend CD 略過部署，只輸出 notice 列出尚未部署的變更。API Gateway 的模板或它的正式參數檔（`infra/params/prod-api-gateway.json`）有變動，則要 bump `infra/platform/VERSION`，由 Platform CD 部署。兩條 CD 只套用正式參數檔；只改測試參數檔（`infra/params/test-*.json`）時，合併到 `main` 後以 Deploy Test 套用到測試環境，不必 bump 版號。

## Lambda 函式設定

函式的記憶體、逾時、環境變數與執行角色權限都由 `infra/photo-resources.yaml` 管理，每次部署都會套用模板的值；不要在主控台或用 `aws lambda update-function-configuration` 手動改，下次部署會被蓋回。要調整就改模板，經 PR 審查後 bump 後端版號部署。

同一份模板在每個環境建立三支 Lambda 函式，共用同一個容器映像，各有自己的執行角色與日誌群組：

| 函式 | 入口 | 負責 | 日誌群組 |
|------|------|------|----------|
| 照片函式（原函式） | `app.lambda_handler`（映像預設的入口） | `POST /api/photos` 的所有 action、擷取 worker（只執行 `photos`，收到 `package` 的 worker 事件會忽略；後端 2.5.0 起 worker 經任務服務函式認領任務、寫回結果與保存 log，不讀寫 `jobs/`）；`package` 與 `package_status` 以同步呼叫轉給打包服務函式；有 `JOB_SERVICE_FUNCTION_NAME`，並有呼叫任務服務的權限（Sid `LambdaJobServiceInvoke`）；仍有 `jobs/*` 的 S3 讀寫權限（舊的提交與狀態查詢還在用，change `06-retire-photo-function-routes` 才收回），沒有 `packages/*` 的 S3 權限，也沒有 `IMAGE_HOSTS` | 照舊 |
| 打包服務函式 `<stack 名稱>-python-packager`（正式是 `prod-photo-resources-python-packager`） | `packager_app.lambda_handler`（模板以 `ImageConfig.Command` 換入口） | 打包的入口邏輯與打包 worker；經任務服務函式讀任務；以同步呼叫回應照片函式的 `request_package` 與 `get_package`，也回應 API Gateway 的 `POST /api/packages` 與 `GET /api/packages/{package_id}`（平台 1.3.0 起）；有 `packages/*` 的 S3 權限、`IMAGE_HOSTS` 與 `JOB_SERVICE_FUNCTION_NAME` | `/aws/lambda/<stack 名稱>-python-packager` |
| 任務服務函式 `<stack 名稱>-python-jobs`（正式是 `prod-photo-resources-python-jobs`） | `job_service_app.lambda_handler`（模板以 `ImageConfig.Command` 換入口） | 讀取任務並收斂逾期任務，以同步呼叫回應 `get`、`get_packageable` 與五個寫入操作（`create`、`confirm_dispatch`、`reject_dispatch`、`claim`、`save_extraction_log`），以非同步呼叫接收 `complete` 與 `fail`（Go 從 1.0.7 起用其中六個；照片函式的擷取 worker 從後端 2.5.0 起用 `claim`、`complete`、`fail`、`save_extraction_log`；`parser: "regular"` 的 `create` 還沒有呼叫者），也回應 API Gateway 的 `GET /api/jobs/{job_id}`（平台 1.3.0 起）；程式裡另有 `POST /api/photos` 一般任務提交入口（後端 2.4.1 起，API Gateway 還沒有接過來，沒有流量）；沒有背景 worker；唯一會呼叫的函式是同一個 stack 的照片函式（Sid `LambdaExtractionInvoke`，只有 `POST /api/photos` 會以非同步呼叫派送擷取 worker），不能呼叫打包服務或 Go 函式；S3 只有 `jobs/*` 的讀寫權限，沒有 `packages/*` 的權限，也沒有 `IMAGE_HOSTS` | `/aws/lambda/<stack 名稱>-python-jobs` |

照片函式與打包服務函式的設定相同：

- **Memory**: 2048 MB
- **Timeout**: 120 秒
- **Ephemeral storage**: 512 MB
- **Runtime**: Container Image

任務服務函式的設定：

- **Memory**: 1024 MB
- **Timeout**: 10 秒
- **Ephemeral storage**: 512 MB
- **Runtime**: Container Image

打包服務與任務服務相關的注意事項：

- **`PACKAGER_FUNCTION_NAME`**：照片函式的環境變數，值是打包服務函式的名稱，由模板提供；照片函式靠它找到打包服務。沒設定時，通過識別碼檢查的打包請求會以未處理的錯誤結束（API 回 500）。
- **`JOB_SERVICE_FUNCTION_NAME`**：打包服務函式與照片函式的環境變數（任務服務函式本身沒有），值是任務服務函式的名稱，由模板提供；兩者都靠它找到任務服務，並有呼叫它的權限（Sid `LambdaJobServiceInvoke`，打包服務的角色與照片函式的角色各有一個）。打包服務沒設定或是空字串時，打包請求會以未處理的錯誤結束（API 回 500），打包 worker 會把打包標成失敗；照片函式沒設定或是空字串時，擷取 worker 的認領會以錯誤結束（`RuntimeError`），任務等期限才收斂成逾時失敗。
- **`EXTRACTION_FUNCTION_NAME`**：任務服務函式的環境變數（只有任務服務函式有），值是照片函式的名稱，由模板提供（用名稱組成，不用 `Ref` 或 `Fn::GetAtt` 指向照片函式，避免照片函式引用任務服務時（後端 2.5.0 起）兩支函式互相依賴）；任務服務靠它派送擷取 worker，並有呼叫它的權限（Sid `LambdaExtractionInvoke`，兩個 ARN：不帶版本與加上 `:*`）。沒設定或是空字串時，`POST /api/photos` 通過請求檢查之後會以函式錯誤結束，不建立任務。目前沒有呼叫者，所以不會真的用到。
- **任務服務的日誌**：任務服務函式的紀錄寫在自己的日誌群組 `/aws/lambda/<stack 名稱>-python-jobs`，不在照片函式或打包服務函式的日誌群組；逾期任務的收斂寫入在打包路徑上由任務服務執行，打包服務的日誌看不到這筆寫入。
- **`IMAGE_HOSTS`**：只設定在打包服務函式（值是核准的三個圖片主機），照片函式沒有這個環境變數；圖片主機檢查在打包 worker 執行，所以只有打包服務函式需要。
- **被擋圖片主機的紀錄**：打包 worker 發現圖片網址不在核准主機清單（`IMAGE_HOSTS`）時，會印出一行 JSON 紀錄 `{"event": "image_host_blocked", ...}`。這筆紀錄寫在**打包服務函式**的日誌群組 `/aws/lambda/<stack 名稱>-python-packager`，不在照片函式的日誌群組；用 CloudWatch Logs Insights 查詢時要選打包服務的日誌群組，並以 `event = "image_host_blocked"` 篩選。
- **被忽略的 worker 事件的紀錄**：背景事件的類型不在某支函式負責的範圍內（例如照片函式收到 `_worker_type` 是 `package` 的事件），或這個類型在範圍內卻沒有載入負責處理它的模組時，函式不會執行這個事件，會印出一行 JSON 紀錄 `{"event": "worker_event_ignored", "reason": ..., "worker_type": ..., "accepted_types": [...]}`；事件的 `job_id`、`package_id` 是文字時，紀錄裡才會帶上對應的欄位。`reason` 有三種：`invalid_type` 表示事件帶的 `_worker_type` 不是文字（紀錄裡的 `worker_type` 會是 `null`），認不得它是哪種工作；`not_accepted` 表示類型是文字，但這支函式不負責這種類型；`not_registered` 表示這支函式負責這種類型，但沒有載入處理它的模組（例如忘了在入口匯入 worker 模組）。`accepted_types` 是這支函式負責的類型（照片函式是 `["photos"]`，打包服務函式是 `["package"]`）。這筆紀錄不受 `DEBUG_MODE` 影響。**兩支函式各寫在自己的日誌群組**：照片函式的紀錄寫在照片函式的日誌群組，打包服務函式的紀錄寫在 `/aws/lambda/<stack 名稱>-python-packager`，看日誌群組就知道是哪支函式忽略的；用 CloudWatch Logs Insights 查詢時要選對應的日誌群組，並以 `event = "worker_event_ignored"` 篩選。
- **未知路由的紀錄**：任務服務函式與打包服務函式收到 API Gateway 的請求，但事件的 `routeKey` 不在程式的路由對照表裡時，回 HTTP 404，並印出一行 JSON 紀錄 `{"event": "http_route_unknown", "route_key": ...}`。API Gateway 只會送出模板設定的路由，所以這筆紀錄代表模板與程式的路由名稱對不上；404 不進錯誤監控，這筆紀錄是唯一的線索。紀錄寫在回應那個請求的函式自己的日誌群組（任務服務是 `/aws/lambda/<stack 名稱>-python-jobs`，打包服務是 `/aws/lambda/<stack 名稱>-python-packager`），用 CloudWatch Logs Insights 查詢時以 `event = "http_route_unknown"` 篩選。這筆紀錄不受 `DEBUG_MODE` 影響。
- **`job_service_call` 紀錄**：打包服務與照片函式的擷取 worker 每次呼叫任務服務，都印一行 JSON 紀錄 `{"event": "job_service_call", "op": ..., "job_id": ..., "outcome": ..., "duration_ms": ...}`（呼叫失敗帶 AWS 錯誤代碼時另有 `error_code` 與 `error_http_status`），欄位與 `outcome` 的值和 Go 客戶端相同；`outcome` 是 `ok`、`queued`（非同步呼叫已排進佇列）、任務服務回報的錯誤代號，或呼叫失敗的分類（例如 `throttled`、`timeout`、`unknown_error_code`、`request_too_large`）。這筆紀錄不受 `DEBUG_MODE` 影響，寫在呼叫端函式自己的日誌群組（照片函式或打包服務函式），不含網址、認領代號、結果內容或函式名稱；用 CloudWatch Logs Insights 以 `event = "job_service_call"` 篩選，可以量測每個操作的往返時間。
- **擷取 worker 的紀錄**（後端 2.5.0 起，寫在照片函式的日誌群組，不受 `DEBUG_MODE` 影響）：`extraction_skipped`（沒有擷取，`reason` 是 `job_not_processing`、`already_claimed`、`job_expired`、`claim_refused`（另帶 `error_code`）或 `finishing_deadline_passed`）、`extraction_rejected`（任務裡的網址不合格）、`result_too_large`（結果超過 256 KiB，改送內容很小的失敗）、`extraction_log_not_saved`（擷取 log 存不進任務服務，只記錄、不影響結果，欄位有 `error_type`），都用 `event` 篩選。
- **舊 action 的紀錄 `legacy_action_request`**：`POST /api/photos` 的請求內容帶 `action` 欄位時（不論值是什麼），照片函式在套用 action 的規則之前印一行 `{"event": "legacy_action_request", "action": <值>}`；`action` 是 `download`、`status`、`package`、`package_status` 其中之一時記原值，其他任何值一律記成 `unknown`，不帶使用者送來的任意文字；沒有 `action` 欄位，或請求內容不合格（回 400）時不印。這筆紀錄不受 `DEBUG_MODE` 影響，寫在照片函式的日誌群組，用 `event = "legacy_action_request"` 篩選。Web 1.9.0 起的提交不帶 `action`，帶 `action` 的請求只會來自 1.8.2 以前的舊頁面，所以它是 change `04-forward-photo-submissions-to-job-service` 拿掉舊 action 的合併門檻：連續幾天都是 0 筆，才能拿掉；拿掉 action 時，這筆紀錄跟著移除。
- **並行名額**：帳戶的 Lambda 並行上限由所有函式共用。一次 `package` 請求在轉呼叫期間，照片函式在等打包服務回應、打包服務在等任務服務回應，三支函式同時各佔一個名額（共 3 個）；打包 worker 開始時也會再呼叫一次任務服務。打包服務沒有名額而被拒絕時，照片函式回 HTTP 503「打包服務忙碌中，請稍後再試。」。任務服務沒有名額而被拒絕時，打包服務回報可以重試的 `unavailable`，照片函式一樣回 HTTP 503 與同一句訊息；打包 worker 遇到時，把打包標成失敗（錯誤是同一句訊息），不下載圖片，使用者重新打包即可。新路由 `POST /api/packages` 由 API Gateway 直接接到打包服務，不經照片函式，呼叫任務服務的期間只佔 2 個名額（打包服務、任務服務）。照片函式的擷取 worker（後端 2.5.0 起）每個任務也會呼叫任務服務：`claim` 與 `save_extraction_log` 各一次同步呼叫，加上一次非同步的 `complete` 或 `fail`，和 `GET /api/jobs/{job_id}` 的輪詢共用任務服務的並行名額；`claim` 被節流時，worker 以錯誤結束，由 Lambda 重送事件。

## 注意事項

1. 圖片擷取（download/status）僅回傳圖片 URL，不下載圖片；打包服務（package/package_status）會實際下載圖片並打包為 ZIP
2. 使用 Chromium 瀏覽器進行網頁操作，會消耗較多記憶體
3. 處理時間取決於文章中的圖片數量
4. S3 中的任務記錄會在 1 天後自動過期清除
