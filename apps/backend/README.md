# Backend (AWS Lambda)

繁體中文 | [English](docs/README_en-US.md)

部署於 AWS Lambda（容器映像模式）的工具 API，透過模組化路由架構提供 Naver Blog 圖片擷取與圖片打包下載（採非同步 Polling）。API 對外有五條路由：`POST /api/photos`（提交文章網址，任務服務回應）、`POST /api/photos/agent`（AI 解析，由 Go 函式回應，不在這個後端）、`GET /api/jobs/{job_id}`（查詢任務進度，任務服務回應）、`POST /api/packages` 與 `GET /api/packages/{package_id}`（圖片打包與查詢打包進度，打包服務回應），見下方「API 使用方式」與「部署」。

提交、查詢與打包各走自己的路由。`POST /api/photos` 由任務服務檢查請求、建立任務並派送擷取 worker，本文只能有 `blog_url`，標頭必須帶 `Idempotency-Key`。照片函式只執行擷取 worker：不接任何 API 路由，也不讀寫 S3，任務一律經任務服務認領與寫回，每個任務最多擷取一次，見下方「背景擷取（擷取 worker）」。

> 產品定位、系統架構、非同步 Polling 設計脈絡請參閱 monorepo root [README.md](../../README.md)。
> 共用規範（正體中文註解、Conventional Commits、版號管理）請參閱 monorepo root [AGENTS.md](../../AGENTS.md)。

## 專案架構

```text
.
├── src/                        # 原始碼
│   ├── app.py                  #   照片函式（原函式）的 Lambda 入口點：只執行擷取 worker，背景事件交給 workers（只執行這個入口負責的類型），其他事件一律忽略並印一行 event_ignored；不接任何 API 路由，不匯入 router、routes、request_body、response_builder 與 storage；debug 輸出只記一行事件摘要，不記事件本身
│   ├── packager_app.py         #   打包服務函式的 Lambda 入口點：背景事件交給 workers（只執行 package），HTTP 事件交給 routes/packages.py，其餘事件一律忽略（印一行 event_ignored）
│   ├── job_service_app.py      #   任務服務函式的 Lambda 入口點：HTTP 事件交給 routes/jobs.py（GET /api/jobs/{job_id}，以及 POST /api/photos 的一般任務提交），其餘交給 jobs/api.py 的內部 API（get_packageable 讀取，以及七個寫入操作：Go 用其中六個，照片函式的擷取 worker 用 claim／complete／fail／save_extraction_log 四個，parser 為 regular 的 create 由提交入口使用），沒有背景 worker
│   ├── router.py               #   輕量級路由器（只給任務服務與打包服務用）：is_http_api_event 辨識 API Gateway 的 HTTP 事件，path_parameter 取路徑參數，extract_route_info 取請求路徑與方法（任何形狀的事件都不拋錯），answer_by_route_key 依 routeKey 交給路由表的處理函式、找不到回 404
│   ├── workers.py              #   背景 worker：@worker 註冊、dispatch 依入口負責的類型分派、invoke_async 自呼叫、invoke_sync 同步呼叫另一支函式、invoke_async_by_name 以非同步呼叫指定名稱的函式（ServiceCallFailure 說明呼叫失敗的分類）
│   ├── request_body.py         #   請求內容的嚴格檢查：任務服務的 POST /api/photos 用 inspect_request_body（可拒絕重複的成員名稱、把數字讀成精確的十進位數，不合格時回報原因），打包服務的 POST /api/packages 用 read_request_body 與 MALFORMED_BODY_MESSAGE（規則不變，不分原因）；照片函式不讀本文，不載入它；不記事件與請求內容，只匯入標準函式庫
│   ├── submission_request_errors.py #   提交請求被拒絕（POST /api/photos 回 400）時的錯誤代碼：SubmissionRequestErrorCode 與依代碼查白話說明的 submission_request_error_meaning（只匯入標準函式庫；代碼表見 photo-jobs spec 與 contracts/job/submission_request_errors.json，不在這裡另抄一份）
│   ├── routes/                 #   路由層：只負責請求解析、必填欄位驗證與 HTTP 回應（只有任務服務與打包服務載入，照片函式不接 API 路由）
│   │   ├── __init__.py         #     套件說明；不匯入任何子模組，各入口自己匯入需要的路由模組
│   │   ├── jobs.py             #     GET /api/jobs/{job_id} 與 POST /api/photos（一般任務提交），依 routeKey 對照表處理（任務服務載入），任務進度的回應對照也在這個檔案
│   │   └── packages.py         #     POST /api/packages、GET /api/packages/{package_id}，依 routeKey 對照表處理，直接呼叫打包規則並把結果與例外轉成回應（打包服務載入）
│   ├── jobs/                   #   任務服務
│   │   ├── __init__.py         #     套件說明
│   │   ├── api.py              #     任務服務的內部 API：八個操作（get_packageable 讀取，create／confirm_dispatch／reject_dispatch／claim／complete／fail／save_extraction_log 寫入）的固定回傳格式與錯誤代號；create 與 claim 的 parser 接受 ai 與 regular
│   │   ├── client.py           #     打包服務與擷取 worker 呼叫任務服務的客戶端（讀 JOB_SERVICE_FUNCTION_NAME；get_packageable／claim／save_extraction_log 經 workers.invoke_sync 同步呼叫，complete／fail 經 workers.invoke_async_by_name 非同步呼叫；每次呼叫印一行 job_service_call）
│   │   ├── errors.py           #     任務規則的九個例外（只匯入標準函式庫，任務服務與客戶端共用）
│   │   ├── repository.py       #     任務文件與擷取 log 的讀寫（只負責放在哪裡、怎麼讀寫）
│   │   ├── service.py          #     任務規則：建立與提交、認領、逾時收斂（AI 任務與一般任務）、可否打包、寫回結果與 log
│   │   └── submission.py       #     一般任務的提交流程：建立任務、派送擷取 worker、派送沒有被確認時印 dispatch_failure（任務服務的 POST /api/photos 呼叫）
│   ├── extraction/             #   圖片擷取
│   │   ├── __init__.py         #     套件說明
│   │   ├── article_page.py     #     判斷框架是不是仍停在這篇文章，以及 Naver 有沒有回報文章不存在
│   │   ├── browser_hosts.py    #     瀏覽器只連得到的核准網域（naver.com、pstatic.net）與啟動參數、被擋下的導覽的紀錄
│   │   └── naver.py            #     Naver Blog 擷取（Playwright、依文章順序去重）與 photos worker（經任務服務認領任務、寫回結果與保存 log）
│   ├── packager/               #   打包服務
│   │   ├── __init__.py         #     套件標記（空檔）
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
│   ├── data_models.py          #   JobStatus / PackageStatus enum、任務服務內部 API 的 JobServiceOperation（八個操作）/ JobServiceErrorCode / JobSubmissionNext enum、呼叫失敗分類 CallFailureKind enum、任務失敗種類 JobFailureCategory enum、DownloadResult dataclass
│   ├── helper.py               #   輔助函數（時間計算、除錯輸出、log 收集）
│   └── response_builder.py     #   HTTP Response Builder（含 CORS headers；build_response 的 extra_headers 讓路由加上只屬於這一次回應的標頭，例如 Cache-Control）
├── tests/                      # 測試
│   ├── browser_fakes.py        #   擷取測試共用的假 Playwright（瀏覽器、頁面與圖片元素）
│   ├── build_config_support.py #   建置設定看守測試共用的輔助函式
│   ├── flow_fakes.py           #   流程測試用的替身（記憶體 S3、Lambda（含同步呼叫）、擷取與圖片下載）
│   ├── flow_wiring.py          #   流程測試的接線（把替身接到後端模組，並依函式分派到照片函式、打包服務與任務服務三個入口）
│   ├── test_*.py               #   unittest 測試（含 test_architecture_boundaries.py 模組邊界看守）
│   ├── test_extraction_in_chromium.py # 以真實 Chromium 驗證擷取，只在正式映像裡手動執行，平常略過（指令見 CLAUDE.md）
│   └── api.http                #   REST Client API 測試檔（五條路由的範例：POST /api/photos 與 POST /api/photos/agent 的說明、GET /api/jobs/{job_id}、POST /api/packages、GET /api/packages/{package_id}）
├── Dockerfile                  # 容器映像定義（基底 mcr.microsoft.com/playwright/python:v1.65.3-noble，Python 3.12）
├── .python-version             # Python 版本（3.12），本機、CI 與映像共用
├── pyproject.toml              # 後端版號、依賴（正式與 dev 群組）、uv 版本與 Ruff 設定
└── uv.lock                     # 依賴的鎖定版本（以 uv lock 產生，不要手動編輯）
```

> 共用的任務案例 `contracts/job/cases.json`、任務服務寫入操作的請求與回應範例 `contracts/job/operations.json`（兩者由 Python 與 Go 後端共用），文章網址案例 `contracts/job/blog_urls.json`（Python、Go 後端與 Web 共用），以及提交請求的錯誤代碼與案例 `contracts/job/submission_request_errors.json`（Python 與 Go 後端共用）放在 repo 根目錄，不在這個資料夾裡；說明見 [`contracts/job/README.md`](../../contracts/job/README.md)。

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

**後端程式不會自動讀取 `.env`。** 這個檔案目前只有 `tests/api.http` 會讀（`AWS_REGION` 與 `API_GATEWAY_ID`）。要在本機執行任務服務或打包服務的程式時，先自己把 `S3_BUCKET_NAME` 匯出成環境變數；沒有設定時，程式一載入就以「S3_BUCKET_NAME 未設定」失敗。單元測試會自己設定測試用的名稱，不必匯出。

**`.env` 不放 AWS 金鑰。** 部署已全面改走 CloudFormation 與 GitHub OIDC，本機不再需要部署用的金鑰。Lambda 執行時用的環境變數由 `infra/photo-resources.yaml` 設定，不在這個檔案裡：照片函式只有 `DEBUG_MODE`（只有正式環境）與 `JOB_SERVICE_FUNCTION_NAME`（擷取 worker 用它呼叫任務服務，認領任務、寫回結果與保存 log），沒有 `S3_BUCKET_NAME`（照片函式不讀寫任何 S3 物件）；打包服務函式有 `S3_BUCKET_NAME`、`DEBUG_MODE`（只有正式環境）、讀任務用的 `JOB_SERVICE_FUNCTION_NAME`，以及只設定在它的 `IMAGE_HOSTS`；任務服務函式有 `S3_BUCKET_NAME`、`DEBUG_MODE`（只有正式環境），以及只設定在它、派送擷取 worker 用的 `EXTRACTION_FUNCTION_NAME`。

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

部署出問題時的回復、緊急程序與發版前檢查清單，請看 [`infra/README.md`](../../infra/README.md) 的「回復與緊急程序」與「發版檢查清單」。改模板時的演練與預覽、哪些變更要分多個 PR 上線，看同一份文件的「改模板的 PR：演練與預覽」與「要分多個 PR 上線的變更」。

## API 使用方式

API 對外有五條路由，下面各節依序說明每條路由的請求與回應。

| 路由 | 回應的函式 | 用途 |
|------|------------|------|
| `POST /api/photos` | 任務服務函式（`job_service_app.lambda_handler`） | 提交 Naver Blog 文章網址，建立一般任務；本文只有 `blog_url`，標頭要帶 `Idempotency-Key` |
| `POST /api/photos/agent` | Go 函式（AI 解析器，不在這個後端，見 [`apps/backend-go/README.md`](../backend-go/README.md)） | 提交 Naver Blog 文章網址，建立 AI 解析任務；請求格式與 `POST /api/photos` 相同 |
| `GET /api/jobs/{job_id}` | 任務服務函式（`job_service_app.lambda_handler`） | 查詢任務進度（一般任務與 AI 任務都一樣） |
| `POST /api/packages` | 打包服務函式（`packager_app.lambda_handler`） | 為已完成的任務建立圖片打包（ZIP） |
| `GET /api/packages/{package_id}` | 打包服務函式 | 查詢打包進度，完成時回下載連結 |

### 請求內容格式（`POST /api/photos` 與 `POST /api/packages`）

`POST /api/photos` 與 `POST /api/packages` 的請求內容必須是標準的 JSON 物件。檢查都由真正處理請求的函式做：`POST /api/photos` 由任務服務，`POST /api/packages` 由打包服務。兩條路由用的檢查函式不同（都在 `src/request_body.py`）：

- **任務服務的 `POST /api/photos`** 用 `request_body.inspect_request_body`：另外拒絕重複的成員名稱，把數字讀成精確的十進位數（所以數字本身再大都不算格式錯誤），並依原因回不同的錯誤代碼（見下方的回應說明）。頂層的數字寫到一半（例如 `1.`、`1e`、`1e+`）和 Go 後端一樣是格式錯誤。
- **打包服務的 `POST /api/packages`** 用 `request_body.read_request_body`，規則和以前相同：不分原因，不合格都回同一句訊息，沒有錯誤代碼。

以下任一情況一律回 HTTP 400，不會建立任務或打包，也不會呼叫任何任務操作、派送 worker 或呼叫其他 Lambda 函式：

- 不是合法的 JSON（包括巢狀太深、解析器無法處理；`isBase64Encoded` 為真的 base64 文字不會解碼，也算不合法）
- 含 `NaN`、`Infinity`、`-Infinity`；或大到溢位成無限大的數字（例如 `1e400`）、位數太多的整數，這一種只有 `POST /api/packages` 拒絕，任務服務不因數字的大小拒絕
- 不是 JSON 物件（例如陣列、字串、數字或 `null`）
- 有字串無法以 UTF-8 編碼，也就是含落單的代理字元（例如 JSON 跳脫 `\ud800`）；成對的跳脫（例如 `\ud83d\ude00`，合起來是 😀）照常接受。物件的鍵、用不到的欄位與陣列元素也會檢查
- 任何一層物件有重複的成員名稱，不論兩個值是否相同；只有 `POST /api/photos` 拒絕，`POST /api/packages` 同名時保留後面的值

回應（HTTP 400）的本文是 `{"error": "<訊息>"}`。訊息固定，不會帶回請求裡的任何文字，兩條路由的訊息不同；`POST /api/photos` 的訊息後面還帶這次被拒絕的原因的錯誤代碼，`POST /api/packages` 沒有：

| 路由 | 訊息 | 補充 |
|------|------|------|
| `POST /api/photos` | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：N）` | 除了上面的情況，還有：沒有本文或本文是空字串、本文標成 base64、以 UTF-8 計算超過 16384 位元組、有 `blog_url` 以外的欄位（舊頁面的 `action` 就是這一種）、`blog_url` 不是字串也不是 `null`；標頭 `Idempotency-Key` 缺少或不合格也是這一句（見下方「`POST /api/photos` — 提交文章網址」）。每一種原因有自己的錯誤代碼 `N`（例如多了 `blog_url` 以外的欄位是 `（錯誤代碼：2015）`），請求有好幾個問題時回第一個符合的；代碼表、判斷順序與每個代碼的意思見 `photo-jobs` spec 的需求「Photo job submissions name the reason for a rejected request with an error code」與 [`contracts/job/submission_request_errors.json`](../../contracts/job/submission_request_errors.json)，這裡不另抄一份 |
| `POST /api/packages` | `請求內容格式錯誤，請檢查輸入後再試一次。` | 沒有請求內容（HTTP 請求沒有 body，或 body 是空字串）時視同空物件 `{}`，再依 `job_id` 的規則回 `缺少 job_id 參數`；請求內容寫成 `null` 不算沒有內容，依上面第三點回 400 |

### `POST /api/photos` — 提交文章網址

API Gateway 直接把請求交給任務服務。檢查請求、建立任務、派送擷取 worker 與所有回應碼的規則都只有一份，在任務服務；帶 `action` 的本文（`download`、`status`、`package`、`package_status`，也就是 Web 1.8.2 以前的舊頁面）一律得到 400「這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2015）」。任務服務自己沒有並行名額（被 Lambda 拒絕）時，函式不會執行，改由 API Gateway 回 HTTP 503，本文不是下面表中的忙碌說明；Web 的提交遇到 503 會以同一把 `Idempotency-Key` 自動重送（安全），重送後仍失敗才顯示「伺服器暫時無法使用，請稍後再試」，細節見 [`infra/README.md`](../../infra/README.md) 的「API 路由一覽」。

#### 提交文章網址

請求：本文只有 `blog_url` 一個欄位，標頭 `Idempotency-Key` 帶一把 UUID，它就是任務的 `job_id`。每次提交新的文章都要換一把新的 key；重送同一個請求時沿用同一把，不會建立第二個任務。

```http
POST /api/photos
Content-Type: application/json
Idempotency-Key: 3f6c1a52-8d47-4b0e-9a1c-5e2b7d9f0a14

{
  "blog_url": "https://blog.naver.com/username/12345"
}
```

請求依序檢查，第一個不合格的項目決定回應：本文 → 文章網址 → `Idempotency-Key`；網址排在 key 之前，所以兩者都不合格時看到的是請貼上單篇文章網址的訊息。

- **本文**：不可以標成 base64（這個後端不解碼，不論內容是不是合法 JSON）、以 UTF-8 計算最多 16384 位元組（剛好 16384 照常接受）、必須通過上面「請求內容格式」的嚴格檢查，而且只能有 `blog_url` 一個欄位（只有大小寫不同的 `BLOG_URL` 也算多餘的欄位，Go 後端的 `POST /api/photos/agent` 也一樣拒絕，Web 只送小寫的 `blog_url`）；`blog_url` 在本文裡重複出現（值相同或不同都算）時回格式錯誤；`blog_url` 不是字串也不是 `null` 時同樣回格式錯誤。
- **文章網址**：見下面的規則，不合格（包含沒帶、`null` 與空字串）回 `請貼上單篇 Naver 部落格文章的網址。（錯誤代碼：N）`，`N` 是 2021（沒帶或 `null`）或 2022（其他不合格的網址，包含空字串）。
- **`Idempotency-Key`**：標頭剛好一個（名稱不分大小寫），值去掉前後空白後是標準寫法的 UUID（8-4-4-4-12，版本數字 1 到 8、變體數字 8、9、a、b，大小寫都接受），轉成小寫當成 `job_id`。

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

回應：

| 狀態碼 | 情況 | 本文 |
|--------|------|------|
| 202 | 任務已受理（新建立並派送成功，或重送時任務已受理、已完成；worker 認領過就算已受理，之後失敗的也是，結果要查詢任務才知道） | `{"job_id": "uuid-string", "status": "processing"}`；一般任務的期限是建立時間加 480 秒 |
| 400 | 本文、網址或 `Idempotency-Key` 不合格 | 本文與 key 不合格是 `這次送出的內容無法處理，請重新整理頁面後再試一次。`，網址不合格（沒帶 `blog_url`、`null`、空字串、只有空白，或不符合上面的規則，包含主機正確、但不是單篇文章的網址，例如部落格首頁）是 `請貼上單篇 Naver 部落格文章的網址。`；兩句後面都接 `（錯誤代碼：N）`（代碼表見上面「請求內容格式」）；都不建立任務、不寫入 S3、不派送 worker、不呼叫任何任務操作 |
| 409 | 同一把 key 已綁定其他任務，或已用於另一篇文章 | `這次送出與先前的請求衝突，請重新送出一次。` 或 `這次送出與先前另一篇文章的請求衝突，請重新送出一次。` |
| 500 | 重送時任務已失敗（或已逾期）而且從未被 worker 認領，或第一次提交時派送被確定拒絕而任務標成失敗 | 任務保存的失敗說明；沒有時是 `照片擷取失敗，請稍後再重新提交。` |
| 503 | 任務服務回了其他錯誤代號；派送結果不明；或重送（同一把 key 先前已建立過任務）時派送被確定拒絕（後端 3.0.1 起）。後兩種任務都維持處理中，同一把 key 再送會重新派送 | `服務暫時忙碌，請稍後再試一次。` |

本文都是 `{"error": "<訊息>"}`（202 除外）。任務服務自己以函式錯誤結束時（例如 `EXTRACTION_FUNCTION_NAME` 沒設定）由 API Gateway 回 500；任務服務自己沒有並行名額（被 Lambda 拒絕）時，函式不會執行，改由 API Gateway 回 503，本文不是上表的忙碌說明（見上面「`POST /api/photos` — 提交文章網址」）。任務服務若已經建立任務才失敗，重送同一把 key 會得到原本任務的結果，不會重複建立；Web 對 500 不自動重送（只在網路錯誤、逾時與 502、503、504 時以同一把 key 重送），使用者手動再送會產生新的 key，就會多一個任務、多擷取一次（接受的取捨）。

**流程**：任務服務經 `jobs.api` 的 `create`（`parser: "regular"`，期限 480 秒）建立任務，再以 `InvocationType: Event` 非同步呼叫環境變數 `EXTRACTION_FUNCTION_NAME` 指定的照片函式，只呼叫一次、關閉 AWS SDK 的重試；事件是 `{"_async_worker": true, "_worker_type": "photos", "job_id": <任務 ID>}`，**不帶網址**，worker 之後認領任務時才從任務取得網址。派送結果：狀態碼 202 算已確認；AWS 回 400、403、404、413 算確定拒絕：第一次提交時呼叫 `reject_dispatch`（任務還沒受理時把它標成失敗並回 500，已受理就維持原狀、回已受理）；重送（同一把 key 先前已建立過任務）時不呼叫 `reject_dispatch`，比照結果不明，任務維持處理中、回 503（後端 3.0.1 起），因為先前的派送可能已經送達（只是回應遺失），這一次的拒絕不能證明先前的也沒送到；其他情況（逾時、連線錯誤、節流、函式更新中、服務端錯誤、非 202）算結果不明。不呼叫 `confirm_dispatch`：一般任務在 worker 認領之前都算沒有受理。`EXTRACTION_FUNCTION_NAME` 沒設定時，請求檢查通過之後、建立任務之前，這次呼叫就以函式錯誤結束，不建立任務。回應只帶 CORS 標頭，不帶 `Cache-Control`。

**紀錄**（一行 JSON，不受 `DEBUG_MODE` 影響，不放網址、函式名稱、ARN 或帳號 ID）：

- 任務服務印 `submit_rejected`（400、409，以及任務服務回了錯誤代號的 503；`reason` 是 `invalid_request`、`key_bound_to_other_job`、`key_used_for_other_article` 或 `job_service_rule_error`；400 的紀錄多帶 `error_code`（錯誤代碼，整數）與 `error_meaning`（代碼的白話說明），409 與 503 的紀錄不帶）與 `dispatch_failure`（派送沒有被確認時；`failure_kind` 是 `rejected` 或 `outcome_unknown`，另有 `error_type`，以及 AWS 錯誤才有的 `error_code`、`error_http_status`），欄位與事件名稱和 Go 相同；`dispatch_failure` 在派送失敗的當下就印（後端 3.0.1 起，早於 `reject_dispatch`），所以 `reject_dispatch` 之後以例外結束（例如 S3 的 `AccessDenied`）時，這一行也已經在日誌裡；派送結果不明，以及重送時派送被確定拒絕（兩種都回 503）時，只印 `dispatch_failure`，不印 `submit_rejected`。寫在任務服務函式的日誌群組 `/aws/lambda/<stack 名稱>-python-jobs`。

**API Gateway 的接法**：`POST /api/photos` 直接接到任務服務，一筆提交佔任務服務一個並行名額（任務服務在回應前派送擷取 worker，worker 執行時另佔一個）。

#### 文章網址的後續檢查

擷取 worker 認領任務之後，會用同一個函式（`blog_url.normalize_blog_url`）檢查任務裡保存的網址（事件帶的網址一律忽略），瀏覽器開啟的就是它回傳的正規網址（一律是桌面版主機，不再另外改寫網址）。正常提交的網址早就是正規網址，會通過這次檢查；它擋下的是共用網址規則之前建立的舊任務（例如更早的版本接受過的部落格首頁網址）。若檢查不合格，任務會變成 `failed`，查詢任務進度時回 HTTP 500，`result` 只有 `error`，內容是 `請貼上單篇 Naver 部落格文章的網址。`。

#### 背景擷取（擷取 worker）

提交之後，任務服務以非同步呼叫照片函式，派送 `photos` worker（事件只帶 `job_id`）。worker 只看事件的 `job_id`，網址一律取自它認領回來的任務；任務與擷取 log 都經任務服務函式讀寫，worker 自己不讀寫 S3。每次執行依序做：

1. **認領**：以新產生的認領代號（UUID）呼叫任務服務的 `claim`。拿到任務才繼續；任務不存在、已結束、已被別的認領代號認領、已逾期，或任務服務依規則拒絕時，只印一行 `extraction_skipped`（`reason` 依序是 `job_not_processing`、`already_claimed`、`job_expired`、`claim_refused`），不擷取就正常結束。任務服務沒有並行名額，或這次呼叫被確定拒絕（AWS 回 400、403、404 或 413，例如沒有權限、函式不存在）時，worker 不再認領一次，直接以錯誤結束，由 Lambda 重送事件；結果不明（例如函式錯誤、逾時）時，以同一個認領代號再認領一次。Lambda 重送同一個事件時得到 `already_claimed`，所以每個任務最多擷取一次：記憶體用完的文章不再有第二次機會，要等任務期限才變成失敗（#125）。
2. **完成期限**：呼叫結束時間與任務期限較早的那個，再提早 20 秒。認領之後，以及啟動瀏覽器之前的清理做完之後，各檢查一次；已經過了就不啟動瀏覽器，印一行 `extraction_skipped`（`finishing_deadline_passed`）並回報逾時失敗。
3. **擷取**：檢查網址、啟動瀏覽器擷取圖片；擷取卡住時，到完成期限由背景計時器回報逾時失敗、停止瀏覽器、保存 log；worker 最多等它到完成期限之後 12 秒，等不到就要它放棄剩下的步驟，不影響同一個執行環境的下一個任務。後端 3.2.0 起：
   - 瀏覽器只連得到 `naver.com`、`pstatic.net` 與它們的子網域。頁面要前往其他主機時（重新導向、程式、iframe、圖片、WebSocket 或 WebRTC 都一樣），瀏覽器在建立連線之前就停下。文章旁邊的外部小工具因此不會載入，不影響照片。
   - 只採用這篇文章的照片。Naver 會把看不到的文章帶到文章列表，那裡的照片不算。
   - 沒有取得照片時，`errors` 依序是第一個符合的說明：文章不存在是 `找不到這篇文章，可能已被刪除，或網址有誤。`（查詢時回 HTTP 404）；文章頁面被帶離 Naver 是 `文章頁面轉往 Naver 以外的網站，無法擷取照片。`；頁面已經不是這篇文章（例如不公開的文章）是 `無法讀取這篇文章，請確認網址是否正確，或稍後再試。`；其他情況和以前相同，例如 `等待圖片元素超時`。
4. **寫回**：以非同步呼叫送出 `complete` 或 `fail`（最多試 2 次，每次最多等 1 秒）；結果超過 256 KiB 時改送內容很小的失敗，並印一行 `result_too_large`。送不出時先保存 log，再以錯誤結束。
5. **保存 log**：認領成功之後，一定經任務服務保存擷取 log（連線最多等 1 秒、回應最多等 3 秒，只送一次）；保存失敗只印一行 `extraction_log_not_saved`，不影響結果。

這些紀錄與每次呼叫任務服務的 `job_service_call` 都寫在照片函式的日誌群組，說明見下方「Lambda 函式設定」；程式細節見 [`src/extraction/naver.py`](src/extraction/naver.py) 的 `handle_extraction_worker` 說明。

### `GET /api/jobs/{job_id}` — 查詢任務進度

由任務服務函式（`<stack 名稱>-python-jobs`，入口 `job_service_app.lambda_handler`）直接回應，不經照片函式。不帶請求內容；`job_id` 就是提交時的 `Idempotency-Key`（`POST /api/photos` 與 `POST /api/photos/agent` 都是），缺少回 HTTP 400（`缺少 job_id 參數`），這時不讀任何 S3 物件。逾期的處理中任務會先收斂成 `failed`。回應的狀態碼：200（處理中與已完成，已完成時帶 `result`）、404（任務不存在；或任務已失敗，原因是文章不存在，見下方）、500（任務因其他原因失敗，`result` 帶失敗說明；或任務資料格式錯誤，AI 任務與一般任務都會，回應只帶 `error`：「任務資料格式錯誤，無法查詢狀態。」）、503（逾期任務的收斂持續競爭，稍後重試）。快取標頭見下方「共通規則」。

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

回應（文章不存在，HTTP 404，後端 3.2.0 起；一般任務與 AI 任務都一樣）：

```json
{
  "job_id": "uuid-string",
  "status": "failed",
  "result": {
    "total_images": 0,
    "successful_downloads": 0,
    "failure_downloads": 0,
    "image_urls": [],
    "errors": ["找不到這篇文章，可能已被刪除，或網址有誤。"],
    "failure_category": "article_not_found",
    "elapsed_time": 0.92
  },
  "error": "找不到這篇文章，可能已被刪除，或網址有誤。"
}
```

兩種 404 以 `status` 分辨：文章不存在時有 `status: "failed"` 與 `result`，任務已經結束，再查也一樣；任務不存在時本文只有 `{"error": "任務不存在"}`。以同一把 `Idempotency-Key` 重送文章不存在的任務時，因為 worker 已經認領過，`POST /api/photos` 回 HTTP 202，不會再擷取一次；接著查詢仍是 404。

### 圖片打包（Web 端下載用）：`POST /api/packages` 與 `GET /api/packages/{package_id}`

瀏覽器因 CORS 限制無法直接下載 Naver CDN 圖片，透過這兩條路由在伺服器端打包為 ZIP 並產生 pre-signed 下載連結。兩條路由由打包服務函式（`<stack 名稱>-python-packager`，入口 `packager_app.lambda_handler`）直接回應，不經照片函式。支援快取：相同 job_id + indices 的重複請求會直接回傳現有 ZIP 的下載連結。

#### 建立打包：`POST /api/packages`

```json
{
  "job_id": "uuid-string",
  "indices": [0, 2, 4]
}
```

`job_id` 必須是非空字串：缺少、空字串或不是字串（例如數字）都回 HTTP 400（`缺少 job_id 參數`）。`indices` 為選填，省略時打包全部圖片，格式錯誤回 400。請求內容用上面「請求內容格式」的嚴格檢查，不合格回 HTTP 400（`請求內容格式錯誤，請檢查輸入後再試一次。`），以上兩種 400 都不讀寫 S3、不呼叫任何 Lambda。任務要已完成才能打包，否則回 409。回應不帶 `Cache-Control`。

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

#### 查詢打包進度：`GET /api/packages/{package_id}`

不帶請求內容。`package_id` 必須是非空字串，缺少回 HTTP 400（`缺少 package_id 參數`）。快取標頭見下方「共通規則」。處理中只帶 `package_id` 與 `status`；打包失敗回 HTTP 500，帶 `package_id`、`status` 與 `error`；打包不存在回 404。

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

#### 打包的錯誤回應

打包的入口邏輯與打包 worker 在打包服務函式執行（見下方「Lambda 函式設定」），打包服務再向任務服務函式讀任務。錯誤回應的本文是 `{"error": "<訊息>"}`：

| 狀態碼 | 情況 |
|--------|------|
| 400 | `job_id`／`package_id` 缺少、空字串或不是字串；`indices` 格式錯誤；請求內容不合格 |
| 404 | 任務或打包不存在 |
| 409 | 任務尚未完成或已失敗，不能打包 |
| 500 | 任務資料格式錯誤，無法打包（AI 任務與一般任務都會）；`GET /api/packages/{package_id}` 查到打包失敗（回應另帶 `error`）；打包服務發生內部錯誤 |
| 503 | 打包服務忙碌中（任務服務沒有可用的並行名額，打包服務回報可以重試的錯誤），請稍後再試；Web 的 `GET /api/packages/{package_id}` 會自動重試，`POST /api/packages` 只送一次、要使用者自行重試 |

#### 共通規則

- **`Cache-Control`**：兩條 `GET` 路由（`GET /api/jobs/{job_id}`、`GET /api/packages/{package_id}`）的每個回應（含 400 與錯誤回應，未知路由的 404 除外）都帶 `Cache-Control: no-store`，進度與下載連結不會被瀏覽器或中間的快取重用；`POST /api/packages` 與 `POST /api/photos` 不帶。
- **未知路由**：函式收到程式不認得的路由時回 HTTP 404（`未知的路徑: <path>`），並印出 `http_route_unknown` 紀錄，意思與查法見下方「Lambda 函式設定」的「未知路由的紀錄」。
- **並行名額**：`POST /api/packages` 在呼叫任務服務的期間佔 2 個並行名額（打包服務、任務服務）。任務服務沒有名額時回 HTTP 503「打包服務忙碌中，請稍後再試。」。打包服務或任務服務自己沒有名額、接不到 API Gateway 的請求時，函式不會執行，由 API Gateway 回 503，本文與 Web 的處理見 [`infra/README.md`](../../infra/README.md) 的「API 路由一覽」。

### 回應欄位說明（photos）

`GET /api/jobs/{job_id}` 回傳的 `result`，一般任務與 AI 任務用同一組欄位，兩種任務都遵守三條規則：照片依文章裡出現的順序排列；指向同一個網址的照片只算一張；`total_images` 等於 `successful_downloads` 加 `failure_downloads`。

| 欄位 | 說明 |
|------|------|
| `job_id` | 任務 ID（用於輪詢查詢） |
| `status` | 任務狀態（`processing` / `completed` / `failed`） |
| `result.total_images` | 照片總數，等於 `successful_downloads` 加 `failure_downloads` |
| `result.successful_downloads` | 取得網址的照片數，等於 `image_urls` 的張數 |
| `result.failure_downloads` | 沒有成功取得的照片數，兩種任務的算法不同，見表格下方 |
| `result.image_urls` | 照片網址清單，依文章順序排列，同一個網址只出現一次 |
| `result.errors` | 錯誤訊息清單 |
| `result.failure_category` | 失敗的種類，只有文章不存在時才有，值是 `article_not_found` |
| `error` | 給使用者看的說明，只有文章不存在（HTTP 404）時才有，和 `result.errors` 是同一句 |
| `result.elapsed_time` | 處理時間（秒） |

`failure_downloads` 的算法：

- 一般任務：文章裡讀不到可用網址的圖片元素數（後端 3.0.7 起；以前從檔名裡的數字推算張數，檔名帶時間戳時會算錯，甚至用完照片函式的記憶體，見 #125）。
- AI 任務：AI 選中、但驗證沒有通過的照片數。沒有來源、或不是核准圖片主機上的 HTTPS 網址的圖片一開始就不成為候選，不計入任何張數。

## CI/CD（GitHub Actions）

- **Backend CI**（`.github/workflows/backend-ci.yml`）：`apps/backend/**`、`contracts/job/**`（Python 與 Go 後端共用的任務案例，Python、Go 與 Web 三邊共用的文章網址案例 `blog_urls.json`，以及 Python 與 Go 後端共用的提交請求錯誤代碼 `submission_request_errors.json`；Web CI 也監聽這個資料夾）、photo-resources 模板（`infra/photo-resources.yaml`）、它的兩份參數檔（正式與測試）、`infra/contract/shared/**`、`infra/contract` 根套件（`infra/contract/*.go`、`go.mod`、`go.sum`）或 workflow 本身（`.github/workflows/backend-ci.yml`）有變動時觸發，包含五個 job；同一個 PR 有新的推送時會取消還在執行的舊 run，`push` 到 `main` 與手動執行的 run 各自獨立、不會被取消：
  - `lint`：唯讀的 Ruff lint + format 檢查（以 uv 安裝 `uv.lock` 鎖定版本的 ruff，checkout 不保存憑證）。檢查的是 PR 分支最新的 commit；有問題就失敗，不分觸發方式。來自本 repo 的 PR 會接著由 `lint-autofix` 修正並推回，推回的 commit 會重新執行 CI，通過後 PR 就恢復正常；`push`、手動執行與來自 fork 的 PR 沒有自動修正，要在本機修正後重新提交。這幾個 CI 有 paths 過濾，沒觸發的 workflow 會讓必要檢查一直停在等待，目前不建議把它們的 job 設成分支保護的必要檢查。詳見 [`infra/README.md`](../../infra/README.md) 的「workflow 一覽」。
  - `lint-autofix`：只在來自本 repo 的 PR 上、`lint` 發現問題時執行（fork 的 PR 拿不到 App 的私鑰，修正推不回 fork），以 GitHub App 的安裝 token checkout 並推回修正（`GITHUB_TOKEN` 只能讀取），推回的 commit 會觸發 CI，修正 commit 的作者是 App 的 bot（App 與 repo 設定見 [`infra/README.md`](../../infra/README.md) 的「GitHub App 與 repo 設定」）；只套用 Ruff 的安全修正（`ruff check --fix`，不帶 `--unsafe-fixes`）與 `ruff format`，修正後先檢查，再確認只改到 `apps/backend` 底下已在版控裡的 `.py` 檔，兩項都通過才把變更 commit 回 PR branch；仍有問題或改到其他檔案時不推回任何修正、讓 job 失敗，由人在本機處理。和 Backend Go CI、Web CI、Infra CI 的 `format-autofix` 排隊執行（共用同一個 concurrency group），同時有問題時不會互相讓推送被拒。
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
| 照片函式（原函式） | `app.lambda_handler`（映像預設的入口） | 只執行擷取 worker（只執行 `photos`，收到 `package` 的 worker 事件會忽略；worker 經任務服務函式認領任務、寫回結果與保存 log，不讀寫 `jobs/`）；不接任何 API 路由，收到擷取 worker 以外的事件一律忽略並印一行 `event_ignored`；不呼叫打包服務；只有環境變數 `DEBUG_MODE`（只有正式環境）與 `JOB_SERVICE_FUNCTION_NAME`，受管政策只有呼叫任務服務的權限（Sid `LambdaJobServiceInvoke`），沒有任何 S3 權限（`jobs/*`、`packages/*` 都沒有），沒有 `S3_BUCKET_NAME` 與 `IMAGE_HOSTS`，也不匯出函式 ARN | 照舊 |
| 打包服務函式 `<stack 名稱>-python-packager`（正式是 `prod-photo-resources-python-packager`） | `packager_app.lambda_handler`（模板以 `ImageConfig.Command` 換入口） | 打包的入口邏輯與打包 worker；經任務服務函式讀任務；回應 API Gateway 的 `POST /api/packages` 與 `GET /api/packages/{package_id}`；有 `packages/*` 的 S3 權限、`IMAGE_HOSTS` 與 `JOB_SERVICE_FUNCTION_NAME` | `/aws/lambda/<stack 名稱>-python-packager` |
| 任務服務函式 `<stack 名稱>-python-jobs`（正式是 `prod-photo-resources-python-jobs`） | `job_service_app.lambda_handler`（模板以 `ImageConfig.Command` 換入口） | 讀取任務並收斂逾期任務，以同步呼叫回應 `get_packageable` 與五個寫入操作（`create`、`confirm_dispatch`、`reject_dispatch`、`claim`、`save_extraction_log`），以非同步呼叫接收 `complete` 與 `fail`（Go 用其中六個；照片函式的擷取 worker 用 `claim`、`complete`、`fail`、`save_extraction_log`；`parser: "regular"` 的 `create` 由 `POST /api/photos` 提交入口使用），也回應 API Gateway 的 `POST /api/photos`（一般任務的提交）與 `GET /api/jobs/{job_id}`；沒有背景 worker；唯一會呼叫的函式是同一個 stack 的照片函式（Sid `LambdaExtractionInvoke`，只有 `POST /api/photos` 會以非同步呼叫派送擷取 worker），不能呼叫打包服務或 Go 函式；S3 只有 `jobs/*` 的讀寫權限，沒有 `packages/*` 的權限，也沒有 `IMAGE_HOSTS` | `/aws/lambda/<stack 名稱>-python-jobs` |

照片函式與打包服務函式的記憶體與逾時相同，暫存空間不同：

- **Memory**: 2048 MB
- **Timeout**: 120 秒
- **Ephemeral storage**: 照片函式 512 MB，打包服務函式 2048 MB
- **Runtime**: Container Image

任務服務函式的設定：

- **Memory**: 1024 MB
- **Timeout**: 10 秒
- **Ephemeral storage**: 512 MB
- **Runtime**: Container Image

打包服務與任務服務相關的注意事項：

- **`S3_BUCKET_NAME`**：任務服務函式與打包服務函式的環境變數（照片函式沒有，它不讀寫任何 S3 物件），值是照片 bucket 的名稱，由模板從照片儲存 stack 匯入。沒設定或是空字串時，這兩支函式載入就失敗，日誌寫「S3_BUCKET_NAME 未設定」，不讀寫任何 bucket，API 回 500（推論，未實測）；程式裡沒有預設的 bucket 名稱。怎麼發現與恢復見 [infra/README.md](../../infra/README.md) 的「任務服務或打包服務無法啟動」。
- **`JOB_SERVICE_FUNCTION_NAME`**：打包服務函式與照片函式的環境變數（任務服務函式本身沒有），值是任務服務函式的名稱，由模板提供；兩者都靠它找到任務服務，並有呼叫它的權限（Sid `LambdaJobServiceInvoke`，打包服務的角色與照片函式的角色各有一個）。打包服務沒設定或是空字串時，打包請求會以未處理的錯誤結束（API 回 500），打包 worker 會把打包標成失敗；照片函式沒設定或是空字串時，擷取 worker 的認領會以錯誤結束（`RuntimeError`），任務等期限才收斂成逾時失敗。
- **`EXTRACTION_FUNCTION_NAME`**：任務服務函式的環境變數（只有任務服務函式有），值是照片函式的名稱，由模板提供（用名稱組成，不用 `Ref` 或 `Fn::GetAtt` 指向照片函式，照片函式引用任務服務，互相引用會讓兩支函式互相依賴）；任務服務靠它派送擷取 worker，並有呼叫它的權限（Sid `LambdaExtractionInvoke`，兩個 ARN：不帶版本與加上 `:*`）。沒設定或是空字串時，`POST /api/photos` 通過請求檢查之後會以函式錯誤結束，不建立任務。
- **任務服務的日誌**：任務服務函式的紀錄寫在自己的日誌群組 `/aws/lambda/<stack 名稱>-python-jobs`，不在照片函式或打包服務函式的日誌群組；逾期任務的收斂寫入在打包路徑上由任務服務執行，打包服務的日誌看不到這筆寫入。
- **`IMAGE_HOSTS`**：只設定在打包服務函式（值是核准的三個圖片主機），照片函式沒有這個環境變數；圖片主機檢查在打包 worker 執行，所以只有打包服務函式需要。
- **被擋圖片主機的紀錄**：打包 worker 發現圖片網址不在核准主機清單（`IMAGE_HOSTS`）時，會印出一行 JSON 紀錄 `{"event": "image_host_blocked", ...}`。這筆紀錄寫在**打包服務函式**的日誌群組 `/aws/lambda/<stack 名稱>-python-packager`，不在照片函式的日誌群組；用 CloudWatch Logs Insights 查詢時要選打包服務的日誌群組，並以 `event = "image_host_blocked"` 篩選。
- **被忽略的 worker 事件的紀錄**：背景事件的類型不在某支函式負責的範圍內（例如照片函式收到 `_worker_type` 是 `package` 的事件），或這個類型在範圍內卻沒有載入負責處理它的模組時，函式不會執行這個事件，會印出一行 JSON 紀錄 `{"event": "worker_event_ignored", "reason": ..., "worker_type": ..., "accepted_types": [...]}`；事件的 `job_id`、`package_id` 是文字時，紀錄裡才會帶上對應的欄位。`reason` 有三種：`invalid_type` 表示事件帶的 `_worker_type` 不是文字（紀錄裡的 `worker_type` 會是 `null`），認不得它是哪種工作；`not_accepted` 表示類型是文字，但這支函式不負責這種類型；`not_registered` 表示這支函式負責這種類型，但沒有載入處理它的模組（例如忘了在入口匯入 worker 模組）。`accepted_types` 是這支函式負責的類型（照片函式是 `["photos"]`，打包服務函式是 `["package"]`）。這筆紀錄不受 `DEBUG_MODE` 影響。**兩支函式各寫在自己的日誌群組**：照片函式的紀錄寫在照片函式的日誌群組，打包服務函式的紀錄寫在 `/aws/lambda/<stack 名稱>-python-packager`，看日誌群組就知道是哪支函式忽略的；用 CloudWatch Logs Insights 查詢時要選對應的日誌群組，並以 `event = "worker_event_ignored"` 篩選。
- **被忽略的事件的紀錄 `event_ignored`**（後端 3.0.2 起）：照片函式收到不是擷取 worker 的事件（API Gateway 的 HTTP 事件、不是 JSON 物件的事件、直接呼叫或設定錯誤送來的事件），打包服務收到不屬於它的事件（不是 worker 事件，也不是 API Gateway 的 HTTP 事件，例如帶 `op` 的內部請求）時，不處理也不回應（回傳 `None`），只印一行 JSON 紀錄 `{"event": "event_ignored", "reason": ...}`：照片函式的 `reason` 是 `not_a_worker_event`，打包服務是 `unsupported_event`。紀錄不含事件的任何內容（事件可能帶使用者的網址），不受 `DEBUG_MODE` 影響，各寫在自己的日誌群組，用 CloudWatch Logs Insights 以 `event = "event_ignored"` 篩選。API Gateway 不會把任何路由送到照片函式，所以照片函式的日誌群組出現這筆紀錄，代表有人直接呼叫或設定錯誤。
- **未知路由的紀錄**：任務服務函式與打包服務函式收到 API Gateway 的請求，但事件的 `routeKey` 不在程式的路由對照表裡時，回 HTTP 404，並印出一行 JSON 紀錄 `{"event": "http_route_unknown", "route_key": ...}`。API Gateway 只會送出模板設定的路由，所以這筆紀錄代表模板與程式的路由名稱對不上；404 不進錯誤監控，這筆紀錄是唯一的線索。紀錄寫在回應那個請求的函式自己的日誌群組（任務服務是 `/aws/lambda/<stack 名稱>-python-jobs`，打包服務是 `/aws/lambda/<stack 名稱>-python-packager`），用 CloudWatch Logs Insights 查詢時以 `event = "http_route_unknown"` 篩選。這筆紀錄不受 `DEBUG_MODE` 影響。
- **`job_service_call` 紀錄**：打包服務與照片函式的擷取 worker 每次呼叫任務服務，都印一行 JSON 紀錄 `{"event": "job_service_call", "op": ..., "job_id": ..., "outcome": ..., "duration_ms": ...}`（AWS 錯誤帶有錯誤代碼或 HTTP 狀態碼時另有 `error_code` 與 `error_http_status`；Lambda 以 202 以外的狀態碼回應非同步呼叫不是 AWS 錯誤，沒有這兩個欄位），欄位與 `outcome` 的值和 Go 客戶端相同；`outcome` 是 `ok`、`queued`（非同步呼叫已排進佇列）、任務服務回報的錯誤代號、呼叫失敗的分類（例如 `throttled`、`timeout`、`unknown_error_code`），或請求太大、沒有送出時的 `request_too_large`。這筆紀錄不受 `DEBUG_MODE` 影響，寫在呼叫端函式自己的日誌群組（照片函式或打包服務函式），不含網址、認領代號、結果內容或函式名稱；用 CloudWatch Logs Insights 以 `event = "job_service_call"` 篩選，可以量測每個操作的往返時間。
- **擷取 worker 的紀錄**（後端 2.5.0 起，寫在照片函式的日誌群組，不受 `DEBUG_MODE` 影響）：`extraction_skipped`（沒有擷取，`reason` 是 `job_not_processing`、`already_claimed`、`job_expired`、`claim_refused`（另帶 `error_code`）或 `finishing_deadline_passed`）、`extraction_rejected`（任務裡的網址不合格）、`result_too_large`（結果超過 256 KiB，改送內容很小的失敗）、`extraction_log_not_saved`（擷取 log 存不進任務服務，只記錄、不影響結果，欄位有 `error_type`）、`extraction_resources`（啟動瀏覽器之前與瀏覽器關閉之後各一行，`phase` 是 `start` 與 `end`；記下這次清理刪掉的檔案大小 `removed_bytes`、刪掉的 core dump 檔案數 `removed_core_dumps`（後端 3.2.1 起）、停止的行程數 `stopped_processes`，以及清理之後暫存空間的已用、剩餘與最大的項目；不在 Lambda 裡執行時不清理別人的檔案，`largest_tmp_entries` 是空陣列）、`extraction_navigation_blocked`（後端 3.2.0 起；瀏覽器要開啟核准網域以外的頁面而被擋下，每次擷取最多一行，只有圖片或程式被擋下時不印；`main_frame` 是 `true` 代表整個文章頁面要離開 Naver，是 `false` 代表只有頁面裡的 iframe，例如側欄小工具；`hosts` 是被擋下的主機名稱，最多 5 個，不含網址的其他部分），都用 `event` 篩選。
- **`DEBUG_MODE` 的輸出**（後端 3.0.1 起）：環境變數 `DEBUG_MODE` 有值時，debug 訊息（以 `[DEBUG]` 開頭）會印到標準輸出，也就是 CloudWatch；正式環境三支 Python 函式都開著它，所以 debug 訊息不記請求內容（本文、標頭、帳號 ID、使用者的 IP、使用者送來的網址）。照片函式每次呼叫只記一行事件摘要（以「事件摘要：」開頭）：背景 worker 事件記類型與 `job_id`、`package_id`（是文字才記），API Gateway 請求只記 HTTP 方法與路徑，其他事件只記型別名稱；任務服務與打包服務檢查請求內容時不印事件與本文；擷取開啟文章頁面時只寫「正在開啟文章頁面」，不記文章網址（照片網址照常記）；等到圖片之後記下讀到幾張、另有幾張沒有可見標記而不擷取（後端 3.2.1 起），用來看有沒有漏抓照片。`DEBUG_MODE` 本身的意思沒有變，改的是記什麼；上面各種 JSON 紀錄一樣不受它影響。
- **並行名額**：帳戶的 Lambda 並行上限是 1000，扣除 Go AI 解析函式保留的名額之後，由其他函式共用（見 [`infra/README.md`](../../infra/README.md) 的「只有 AI 解析函式設定保留並行數」）。一次提交 `POST /api/photos` 佔任務服務 1 個名額（worker 執行時另佔 1 個）；任務服務自己沒有名額時，錯誤由 API Gateway 回 HTTP 503，不是任務服務自己回的「服務暫時忙碌，請稍後再試一次。」（細節見 [`infra/README.md`](../../infra/README.md) 的「API 路由一覽」）。一次 `POST /api/packages` 在呼叫任務服務的期間，打包服務在等任務服務回應、任務服務在執行，同時佔 2 個名額；打包 worker 開始時也會再呼叫一次任務服務。任務服務沒有名額而被拒絕時，打包服務回報可以重試的 `unavailable`，`POST /api/packages` 回 HTTP 503「打包服務忙碌中，請稍後再試。」；打包 worker 遇到時，把打包標成失敗（錯誤是同一句訊息），不下載圖片，使用者重新打包即可。照片函式的擷取 worker 每個任務也會呼叫任務服務：`claim` 與 `save_extraction_log` 各一次同步呼叫，加上一次非同步的 `complete` 或 `fail`，和 `GET /api/jobs/{job_id}` 的輪詢共用任務服務的並行名額；`claim` 被節流時，worker 以錯誤結束，由 Lambda 重送事件。

## 注意事項

1. 圖片擷取（`POST /api/photos` 與 `GET /api/jobs/{job_id}`）僅回傳圖片 URL，不下載圖片；打包服務（`POST /api/packages` 與 `GET /api/packages/{package_id}`）會實際下載圖片並打包為 ZIP
2. 使用 Chromium 瀏覽器進行網頁操作，會消耗較多記憶體
3. 處理時間取決於文章中的圖片數量
4. S3 中的任務記錄會在 1 天後自動過期清除
