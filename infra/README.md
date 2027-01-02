# 基礎設施操作手冊

這份文件說明本專案所有 AWS 基礎設施怎麼定義、怎麼部署、出問題時怎麼回復。測試環境與正式環境都由 `infra/` 底下的 CloudFormation 模板建立與更新，不再有任何手動部署腳本。

寫給誰：要改模板、調整環境設定、處理部署失敗，或要接手維運的人。不需要先懂 CloudFormation，文件會用白話說明每個名詞。

通則：

- 命令都從 repo 根目錄執行。
- 這個 repo 是公開的：**不要把帳號 ID、含帳號 ID 的 ARN 或網址、測試 API 的 ID 與網址、任何 secret 的 ARN 寫進 repo、PR、issue 或公開的 log**。文件裡一律用 `<AccountId>` 或 shell 變數代替；需要帳號 ID 時，在自己的終端機用 `aws sts get-caller-identity` 取得。
- 指令範例中的金鑰一律以 profile 名稱或 `<...>` 佔位，不要把真實金鑰貼進任何檔案。
- 區域是 `ap-northeast-1`；唯一的例外是網站憑證 `prod-web-certificate`，在 `us-east-1`。

## 情境導覽

| 我想要… | 看哪一節 |
| --- | --- |
| 知道有哪些模板、stack 與誰負責部署 | 模板與 stack 一覽 |
| 改一個設定值（記憶體、CORS、模型名稱…） | 參數與設定值的來源 |
| 在測試環境試我的分支 | CI／CD 與一致性檢查（Deploy Test）、本機部署測試環境 |
| 從零建立測試環境，或重新給定測試的受保護值 | 本機部署測試環境 |
| 發版前確認該做哪些事 | 發版檢查清單 |
| 查被丟掉的付費結果、打包為什麼失敗、呼叫任務服務花多久、有沒有漏抓照片，或很多文章同時讀不到 | 日常觀察 |
| 正式環境部署成功但功能壞了，或想知道最早能退回到哪個版本 | 回復與緊急程序（含「回復的下限」） |
| 正式的 AI 解析讓模型費用失控，要立刻或長期關掉 | 回復與緊急程序（AI 費用的緊急關閉） |
| 第一次建立正式的 `prod-ai-parser`，或了解 Go 怎麼發版 | 本機操作正式環境與帳戶基礎 stack（首次建立 `prod-ai-parser`）、CI／CD 與一致性檢查（Backend Go CD、三條發版線的部署順序） |
| 第一次建立網站主機（S3 與 CloudFront），或了解網站憑證與發布權限 | 本機操作正式環境與帳戶基礎 stack（首次建立網站主機）、其他設計決策（網站憑證使用萬用字元網域） |
| 新增或調整 API 路由（Python 或 Go 的路由都一樣），或了解 API Gateway 怎麼發版 | CI／CD 與一致性檢查（Platform CI 與 Platform CD、三條發版線的部署順序） |
| 讓 Web 的修改上線、重新部署網站，或了解網站為什麼不能靠改 DNS 退回 | CI／CD 與一致性檢查（Web CD） |
| 刪掉測試 stack 之後清理留下來的資源 | 刪除政策與清除保留資源 |
| 部署帳戶基礎 stack（角色、ECR） | 本機操作正式環境與帳戶基礎 stack |
| 正式 stack 不見了或要重新接管 | 重新匯入正式資源、災難復原 |
| 改照片 bucket 的設定（生命週期、CORS…），或新增、移除 photo-storage 的 export | 發版檢查清單、CI／CD 與一致性檢查（Platform CI 與 Platform CD、三條發版線的部署順序）、其他設計決策（照片 bucket 放在平台線） |
| 照片 bucket 的 stack（photo-storage）不見了，或要把既有的測試 bucket 接回新建的 stack | 重新匯入正式資源（photo-storage 的匯入）、刪除政策與清除保留資源（刪除測試 stack） |
| GitHub 登入 AWS 失敗 | 共用的 GitHub OIDC provider、不可變 sub 前綴與 repo 轉移 |
| 查被擋圖片主機（`image_host_blocked`）的紀錄在哪，或了解打包服務函式 | 模板與 stack 一覽（重點） |
| 了解任務服務函式（`<stack 名稱>-python-jobs`）、它為什麼能呼叫照片函式（`EXTRACTION_FUNCTION_NAME`、`LambdaExtractionInvoke`），或其他函式怎麼經它存取任務（`JOB_SERVICE_FUNCTION_NAME`） | 模板與 stack 一覽（重點） |
| 知道函式沒有並行名額時，瀏覽器會收到什麼 | API 路由一覽 |
| 改了模板，要在合併前演練，或預覽正式 stack 會變更哪些資源 | CI／CD 與一致性檢查（改模板的 PR：演練與預覽） |
| 收回函式的權限、把背景工作交給另一支函式、移除 export，或改路由接到的函式，要分幾個 PR、中間等多久 | CI／CD 與一致性檢查（要分多個 PR 上線的變更） |
| 了解四支函式收到非同步事件時的重試次數與事件最長保留時間（`EventInvokeConfig`） | CI／CD 與一致性檢查（非同步呼叫設定） |
| 搞懂為什麼這樣設計 | 其他設計決策 |

## 模板與 stack 一覽

| 模板 | 內容 | stack 名稱 | 參數檔 | 誰部署 |
| --- | --- | --- | --- | --- |
| `infra/platform/photo-storage.yaml` | 照片服務共用的 S3 bucket（只放 S3 資源，不放函式與 IAM），匯出 `<環境>-PhotoBucketName` 給 Python 的 photo-resources stack 匯入（Go 的 ai-parser 不碰儲存桶）；2026-12-09 起由這份模板管理，原本屬於 `photo-resources` | `test-photo-storage`、`prod-photo-storage` | `infra/params/test-photo-storage.json`（只有 `Environment`）、`infra/params/prod-photo-storage.json`（`Environment` 加正式 bucket 名稱 `PhotoBucketName`） | 正式：Platform CD（版號檔 `infra/platform/VERSION`）；測試：Deploy Test workflow。兩個 stack 一開始都是以資源匯入建立的（接管既有的 bucket）；Platform CD 與 Deploy Test 更新之前會先確認 stack 存在，不存在就失敗，不會代為建立；stack 不見了要接回時，見「重新匯入正式資源」的「photo-storage 的匯入」 |
| `infra/photo-resources.yaml` | Python Lambda 函式（照片函式只執行擷取 worker，不匯出 ARN）、執行角色、兩個客戶受管政策（照片函式的 `PythonPolicy` 只有呼叫任務服務的權限，沒有任何 S3 權限；另一個是日誌權限）、日誌群組；另有打包服務函式（`<stack 名稱>-python-packager`，與照片函式同一個映像、以 `ImageConfig` 換入口）、它的執行角色（只有內嵌政策，沒有任何 `jobs/*` 權限）與日誌群組，並匯出 `<環境>-PackagerFunctionArn`；還有任務服務函式（`<stack 名稱>-python-jobs`，同一個映像、以 `ImageConfig` 換入口）、它的執行角色（只有內嵌政策，其中一個 statement 允許呼叫照片函式、派送擷取 worker，Sid `LambdaExtractionInvoke`）與日誌群組，並匯出 `<環境>-JobServiceFunctionArn`，函式的環境變數 `EXTRACTION_FUNCTION_NAME` 是照片函式的名稱；**不含 S3 bucket**，bucket 名稱以 `Fn::ImportValue` 匯入 `<環境>-PhotoBucketName` | `test-photo-resources`、`prod-photo-resources` | `infra/params/test-photo-resources.json`、`infra/params/prod-photo-resources.json` | 正式：Backend CD；測試：Deploy Test workflow |
| `infra/ai-parser.yaml` | Go AI 解析器的 Lambda 函式、執行角色、日誌群組；角色的權限有呼叫任務服務函式（Sid `InvokeJobService`，只涵蓋匯入的那一個函式 ARN）與 Anthropic secret 的讀取，Go 函式的環境變數 `JOB_SERVICE_FUNCTION_NAME` 就是這個 ARN。任務服務函式 ARN 匯入 `<環境>-JobServiceFunctionArn`（photo-resources 匯出）。Go 不讀寫 S3，模板沒有任何儲存桶相關的內容 | `test-ai-parser`、`prod-ai-parser` | `infra/params/test-ai-parser.json`、`infra/params/prod-ai-parser.json`（兩個檔都只有 `Environment`） | 測試：Deploy Test workflow；正式：Backend Go CD 更新（以正式參數檔經正式執行角色部署），第一次建立由本機完成；Backend CD 與 Platform CD 都不部署這份模板 |
| `infra/platform/api-gateway.yaml` | HTTP API、stage、這個 API 的全部路由、整合、CORS、Lambda 呼叫權限 | `test-api-gateway`、`prod-api-gateway` | `infra/params/test-api-gateway.json`、`infra/params/prod-api-gateway.json` | 正式：Platform CD（版號檔 `infra/platform/VERSION`）；測試：Deploy Test workflow |
| `infra/account-bootstrap.yaml` | 兩個環境的部署角色與 CloudFormation 執行角色、測試的權限邊界 `naver-test-boundary`、四個 ECR repository | `naver-account-bootstrap` | `infra/params/naver-account-bootstrap.json` | 本機以暫時啟用的 `naver-prod-deployer`；不由 CD 部署 |
| `infra/platform/web-hosting.yaml` | 網站主機：放網站檔案的私有 S3 bucket，以及網域是 `naver-blog.leoho.app` 的 CloudFront distribution（`/api/*` 轉到正式 API，其他路徑讀 bucket；沒有副檔名的路徑由 CloudFront Function 對應到 `index.html`）；只有正式環境，不匯出也不匯入任何名稱 | `prod-web-hosting` | `infra/params/prod-web-hosting.json`（`ApiId` 必須和 `infra/params/naver-account-bootstrap.json` 的 `ProdApiId` 相同，由測試檢查） | Platform CD（版號檔 `infra/platform/VERSION`）；第一次建立由本機完成（2026-12-25，見「首次建立網站主機」），stack 不存在時 Platform CD 會失敗，不會代為建立 |
| `infra/web-certificate.yaml` | CloudFront 使用的 `*.leoho.app` 憑證，以 DNS 驗證 | `prod-web-certificate`（在 `us-east-1`） | `infra/params/prod-web-certificate.json` | 本機以暫時啟用的 `naver-prod-deployer`；不由 CD 部署 |
| `infra/web-account-bootstrap.yaml` | 網站的部署權限：附加到 `naver-cfn-exec-prod` 的政策 `naver-cfn-exec-prod-web`，以及發布網站檔案的角色 `naver-publish-prod-web` | `naver-web-account-bootstrap` | `infra/params/naver-web-account-bootstrap.json` | 本機以暫時啟用的 `naver-prod-deployer`；不由 CD 部署 |

重點：

- **photo-resources、photo-storage 與 api-gateway 是兩個環境共用的模板**，用參數 `Environment`（只接受 `test` 與 `prod`）區分。正式環境的資源名稱寫在正式參數檔，與既有資源一致；測試環境不給名稱，由 stack 名稱衍生（例如函式是 `test-photo-resources-python-photo-parser`）。
- **Go 的資源另放在 `ai-parser.yaml`，不放進共用模板**。照片 bucket、Python、Go、API Gateway 與網站主機由各自的流程與版號部署：bucket、API Gateway 與網站主機屬於平台發版線（`infra/platform/VERSION` 與 Platform CD，一次依序更新 photo-storage、API Gateway 與網站主機三個 stack），Python 是 `apps/backend/pyproject.toml` 與 Backend CD，Go 是 `apps/backend-go/VERSION` 與 Backend Go CD：只改其中一條線，不會重新部署另外兩條線，例如只改 Go 不牽動 Python 與平台的正式部署，只改 API 路由或 bucket 的設定也不必 bump 後端版號。
- **每個 stack 都有對應的參數檔** `infra/params/<stack 名稱>.json`，內容是 `ParameterKey`／`ParameterValue` 的 JSON 清單，每次部署都明確傳入。
- 模板裡的 **條件一律以「功能」命名**（例如 `UsePermissionsBoundary`、`ThrottleWholeStage`、`ThrottleAiRouteOnly`），只在 `Conditions` 區段由 `Environment` 或參數推得一次，資源只引用條件名稱，不直接比對環境名稱。新增環境或調整差異時，只需要改 `Conditions` 區段。
- **打包服務函式與照片函式在同一個 stack**（`photo-resources.yaml`）：打包服務函式 `<stack 名稱>-python-packager`（正式是 `prod-photo-resources-python-packager`）與照片函式用同一個映像，模板以 `ImageConfig.Command` 把入口換成 `packager_app.lambda_handler`（照片函式用映像預設的 `app.lambda_handler`）；記憶體 2048 MB、逾時 120 秒，與照片函式相同；`/tmp` 是 2048 MB（後端 3.0.6 起，打包時 ZIP 寫在這裡，照片函式與任務服務函式仍是 512 MB；超過 512 MB 的部分依設定大小乘上執行時間計費，每次呼叫都算，包括輪詢，以每月 1,000 次打包加 10 萬次輪詢估計，每月不到 0.01 美元，這是估計值，尚未以帳單核對），有自己的執行角色（`<stack 名稱>-python-packager-role`，只有內嵌政策）與日誌群組，並匯出 `<環境>-PackagerFunctionArn`。維運時要知道：
  - **`packages/*` 權限與 `IMAGE_HOSTS` 只在打包服務函式**：照片函式的受管政策只有呼叫任務服務的權限（沒有任何 S3 權限），所以沒有任何 `packages/*` 的權限，也沒有 `IMAGE_HOSTS`；打包 ZIP 的讀寫與核准圖片主機清單都在打包服務函式（角色的內嵌政策與環境變數）。照片函式收到 `package` 的 worker 事件會直接忽略。
  - **日誌在打包服務的日誌群組**：打包 worker 與 API 路由的紀錄寫在 `/aws/lambda/<stack 名稱>-python-packager`，不在照片函式的日誌群組。被擋圖片主機的 `image_host_blocked` 紀錄也在這裡：用 CloudWatch Logs Insights 查詢時要選這個日誌群組，以 `event = "image_host_blocked"` 篩選。
  - **並行名額**：帳戶的 Lambda 並行上限是 1000，打包服務函式沒有設保留並行數，和其他沒有設定的函式共用扣除保留後的名額（見「只有 AI 解析函式設定保留並行數」）。`POST /api/packages`、`GET /api/packages/{package_id}` 由 API Gateway 直接接到打包服務，打包服務沒有名額時的回應見「API 路由一覽」。
- **任務服務函式與照片函式在同一個 stack**（`photo-resources.yaml`）：任務服務函式 `<stack 名稱>-python-jobs`（正式是 `prod-photo-resources-python-jobs`）與另外兩支函式用同一個映像，模板以 `ImageConfig.Command` 把入口換成 `job_service_app.lambda_handler`；記憶體 1024 MB、逾時 10 秒（比呼叫端同步呼叫的 15 秒讀取逾時短：打包服務的 `get_packageable` 與擷取 worker 的 `claim` 都等 15 秒，任務服務卡住時會先以函式錯誤結束；擷取 worker 的 `save_extraction_log` 只等 3 秒，等不到就放棄，只少一份除錯資料）、`/tmp` 512 MB，有自己的執行角色（`<stack 名稱>-python-jobs-role`，只有內嵌政策）與日誌群組，並匯出 `<環境>-JobServiceFunctionArn`。它是唯一讀寫 `jobs/` 任務文件的函式，讀到逾期的處理中任務時把它收斂成 `failed`。它回應兩種呼叫：API 路由 `POST /api/photos`（建立一般任務，並派送照片函式的擷取 worker）與 `GET /api/jobs/{job_id}`（見「API 路由一覽」），以及打包服務、Go 函式與擷取 worker 經 Lambda Invoke 的內部呼叫；沒有背景 worker。維運時要知道：
  - **`JOB_SERVICE_FUNCTION_NAME`**：打包服務函式、照片函式與 Go 函式有，任務服務函式本身沒有；都不要手動改。打包服務函式與照片函式的值是任務服務函式的名稱（`photo-resources.yaml` 以 `!Ref` 提供）：打包服務用它同步呼叫任務服務；照片函式的擷取 worker 用它同步呼叫（`claim`、`save_extraction_log`）與非同步呼叫（`complete`、`fail`）任務服務。兩支函式的角色政策（打包服務角色的內嵌政策，與照片函式的受管政策 `PythonPolicy`）都有 Sid `LambdaJobServiceInvoke`，只允許呼叫這支函式（不帶版本與帶 `:*` 兩種 ARN）。Go 函式的值是任務服務函式的 ARN（`ai-parser.yaml` 以 `Fn::ImportValue` 匯入 `<環境>-JobServiceFunctionArn`），Go 角色的內嵌政策（Sid `InvokeJobService`）也只允許呼叫這個 ARN（不帶版本與別名）；Lambda Invoke 的函式名稱可以直接放 ARN。
  - **`S3_BUCKET_NAME`**：只有任務服務函式與打包服務函式有，值由模板匯入 `<環境>-PhotoBucketName`，不要手動改。沒設定或是空字串時，這兩支函式載入就失敗，不讀寫任何 bucket，也沒有預設的 bucket 名稱可用；怎麼發現與恢復見「日常觀察」的「任務服務或打包服務無法啟動」。
  - **任務服務的角色只有 `jobs/*`，加上呼叫照片函式**：內嵌政策有四個 statement：寫自己的日誌、`jobs/*` 的 `s3:GetObject` 與 `s3:PutObject`、整個 bucket 的 `s3:ListBucket`，以及 `LambdaExtractionInvoke`（只有 `lambda:InvokeFunction`，資源是同一個 stack 的照片函式，不帶版本的 ARN 與加上 `:*` 的 ARN 兩個）。除此之外不能呼叫任何函式（不能呼叫打包服務或 Go 函式），沒有任何 `packages/*` 的權限，函式也沒有 `IMAGE_HOSTS`。測試環境套用權限邊界。
  - **`EXTRACTION_FUNCTION_NAME`**：只有任務服務函式有，值是照片函式的名稱（測試 `test-photo-resources-python-photo-parser`，正式 `naver-blog-image-downloader`），不要手動改。名稱與上一項的政策資源都是用名稱組成（`PythonFunctionName` 有值時用它，否則用 `${AWS::StackName}-python-photo-parser`，與照片函式的 `FunctionName` 相同），**不用 `Ref` 或 `Fn::GetAtt` 指向照片函式的資源**：照片函式以 `!Ref JobServiceFunction` 取得任務服務的名稱，若任務服務這邊也引用照片函式，兩支函式就會互相依賴，CloudFormation 會拒絕整個模板；合約測試看守這一點。沒設定或是空字串時，任務服務的 `POST /api/photos` 在建立任務之前就以函式錯誤結束。
  - **只有任務服務函式能讀寫 `jobs/`**：打包服務與照片函式都經任務服務存取任務，角色沒有任何 `jobs/*` 權限（照片函式沒有任何 S3 權限）；程式若又直接讀寫 `jobs/`，會被 S3 以 `AccessDenied` 擋下。
  - **日誌在任務服務的日誌群組**：任務服務的紀錄寫在 `/aws/lambda/<stack 名稱>-python-jobs`，不在另外兩支函式的日誌群組。逾期的一般任務在打包路徑上由任務服務收斂（寫入發生在任務服務），打包服務的日誌看不到這筆寫入。
  - **並行名額**：任務服務函式沒有設保留並行數，和其他沒有設定的函式共用名額（見「只有 AI 解析函式設定保留並行數」）。各種操作佔用的名額：
    - 一次一般任務的提交（`POST /api/photos`）佔任務服務 1 個；任務服務在回應之前派送擷取 worker，worker 執行時另佔照片函式 1 個。
    - 一次 AI 提交同時佔 Go 與任務服務各 1 個（`create` 與 `confirm_dispatch` 各呼叫一次，都很短）。
    - 背景 worker 的 `claim`、擷取 worker 的 `save_extraction_log`，以及非同步的 `complete`、`fail`，每次呼叫各佔任務服務 1 個。
    - 一次 `POST /api/packages` 在呼叫任務服務的期間佔 2 個（打包服務在等、任務服務在執行），打包 worker 開始時也會再呼叫一次任務服務。

    任務服務沒有名額時：API 路由的請求由 API Gateway 回應（見「API 路由一覽」）；打包服務回報可以重試的 `unavailable`，`POST /api/packages` 回 HTTP 503「打包服務忙碌中，請稍後再試。」（要使用者自行重試）；已排入的打包 worker 把打包標成 `failed`，錯誤是同一句訊息，不下載圖片，使用者重新打包即可。
- **AI 路由沒有開關**：兩份共用模板（`photo-resources.yaml` 與 `platform/api-gateway.yaml`）與四個共用參數檔都沒有 `EnableAiParser` 參數與 `AiParserEnabled` 條件。`api-gateway.yaml` 在兩個環境一律建立 `POST /api/photos/agent` 的路由、整合與呼叫權限；`photo-resources.yaml` 的打包服務函式（`PackagerFunction`）與 `ai-parser.yaml` 的 Go 函式也一律有 `IMAGE_HOSTS`，它是 Python 打包（所有任務，在打包服務函式執行）與 Go AI 解析器共用的核准圖片主機清單，兩個環境一律設定、沒有開關；照片函式（`PythonFunction`）沒有這個環境變數。原本的開關有一個缺陷：CloudFormation 不允許 `DependsOn` 指向有條件的資源，stage 就無法保證在 AI 路由建立之後才對它設定節流。長期關閉 AI 因此不再是改參數檔，而是修改模板移除 AI 路由並經 PR 發版（程序見「AI 費用的緊急關閉」）。

## 參數與設定值的來源

每個值依性質放在下面其中一處，這樣設定值的來源都能在 PR 審查，不會有人在 AWS 主控台改了卻沒人知道。

| 性質 | 放在哪裡 | 例子 | 怎麼改 |
| --- | --- | --- | --- |
| 設計上固定的值 | 模板本身（兩個環境不同時，放在以 `Environment` 為鍵的 `Mappings`） | Python 照片函式與打包服務函式的記憶體 2048 MB 與逾時 120 秒、任務服務函式的記憶體 1024 MB 與逾時 10 秒；Go 記憶體 2048 MB、逾時 360 秒與保留並行數 10；Go 的模型 `claude-sonnet-5-5`；核准的圖片主機清單；節流（測試整個 stage、正式只有 AI 路由，都是每秒 2 個請求、突發 5 個）；bucket 的生命週期規則與版本控制；日誌保留天數；兩個環境的 CORS（含允許的標頭）；API、stage 與函式的描述；詳細指標開關；`DEBUG_MODE` | 改模板，經 PR 審查後由對應的流程部署 |
| 公開的環境識別與名稱 | `infra/params/<stack 名稱>.json` | `Environment`（photo-storage、photo-resources、api-gateway 與 `ai-parser` 的測試與正式參數檔都有）、正式資源名稱（函式、角色與路徑、兩個受管政策、API 名稱、stage 名稱）、正式 bucket 的名稱（`PhotoBucketName`，只寫在 `prod-photo-storage.json`；`prod-photo-resources.json` 與 `prod-ai-parser.json` 都沒有，Python 的模板匯入 `<環境>-PhotoBucketName`）；帳戶 stack 的 `GitHubSubjectPrefix`、正式 API ID、正式 bucket 名稱（`ProdPhotoBucketName`，用來限定正式執行角色的 S3 權限）、四個 ECR repository 名稱（正式與測試各一個 Python 與 Go 的 repository） | 改參數檔，經 PR 審查；參數檔的變動會觸發對應的 CI |
| 每次部署才確定的值 | 部署時傳入，不寫進參數檔 | `PythonImageUri`、`GoImageUri`（映像的完整位址，以 `@sha256:` digest 固定版本） | CD、Deploy Test 與本機部署各自在部署時產生 |
| 含帳號 ID 或需要保護的值 | 只存在 stack 裡，只在本機第一次建立 stack 時給定 | Anthropic secret 的 ARN（`AnthropicSecretArn`，測試與正式各一個）、測試的 Web 來源（`WebOrigin`，用在 `test-photo-storage` 與 `test-api-gateway`）、測試 bucket 的名稱（`PhotoBucketName`，只存在 `test-photo-storage` 一個 stack） | 見下方「受保護值」 |
| GitHub 設定 | `production` 與 `test` 兩個 environment | 兩個 environment 的 secret `AWS_ACCOUNT_ID`；`test` 的 environment 變數 `AWS_REGION`（`production` 不再讀它：Backend CD、Backend Go CD 與 Platform CD 的區域由呼叫端 workflow 傳入） | 見「帳戶基礎 stack 與部署身分」 |

不放進 GitHub 的值：測試 API 的 ID、測試 bucket 名稱、測試 Web 來源，以及測試與正式的 Anthropic secret ARN。部署角色與執行角色的 ARN、ECR repository 的網址，都由 workflow 以 `AWS_ACCOUNT_ID`、區域與命名規則組成。

正式 CD（Backend CD、Backend Go CD 與 Platform CD）取得這兩個值的方式：
- **區域**不是機密，由三個呼叫端 workflow 以輸入 `aws_region`（`ap-northeast-1`）直接傳給可重複使用的 workflow。原本讀的是 `production` environment 的變數 `AWS_REGION`，但呼叫端的 job 不能使用 environment，GitHub 的文件也沒有說明被呼叫的 job 讀不讀得到 environment 的變數，所以不依賴它。
- **帳號 ID** `AWS_ACCOUNT_ID` 只存在 `production` environment 的 secret，三個呼叫端（`backend-cd.yml`、`backend-go-cd.yml` 與 `platform-cd.yml`）都以同名運算式指名傳入（`AWS_ACCOUNT_ID: ${{ secrets.AWS_ACCOUNT_ID }}`）：依 GitHub 文件（Reuse workflows 的 environment secret 一節），呼叫端仍須傳入 secret，即使它只存在 environment 也可以指名傳入；被呼叫的 workflow 裡宣告 `environment: production` 的 `deploy` job 拿到的是 environment 的值，並在取得 AWS 憑證之前檢查它是 12 位數字。呼叫端沒傳入時 secret 會解析為空字串而不是錯誤，所以可重複使用的 workflow 把它宣告為 `required: true`（只檢查呼叫端有沒有傳入，不檢查值，值由 `deploy` job 的檢查步驟負責）。呼叫端另以指名的方式傳入 Release Notes 用的四個 `LKAI_*` 金鑰（三個 API 金鑰與 Codex 的 access token），五個 secret 都不使用 `secrets: inherit`。

為什麼不把所有值都做成「沿用 stack 前值」：這樣改了模板的預設值不會影響既有 stack、也不會報錯，模板就不再代表實際狀態。所以只有真的不能放進 repo 的值才這樣處理。

### 受保護值

受保護的值有五個。兩個 Anthropic secret ARN、測試 Web 來源與網站憑證 ARN，模板都設為 `NoEcho`（`describe-stacks` 只會顯示 `****`）；測試 bucket 的名稱不是機密，模板沒有設 `NoEcho`，`describe-stacks` 看得到，它只是依「不放進 GitHub 的值」的規則不寫進 repo 與參數檔：

| 值 | 參數 | 用在哪個 stack | 取得方式 |
| --- | --- | --- | --- |
| 測試用的 Anthropic secret 的完整 ARN | `AnthropicSecretArn` | `test-ai-parser` | 金鑰存放在 Secrets Manager 的測試 secret（名稱在 `test/` 底下，例如 `test/ai-photo-parser/anthropic`）。取得 ARN：`aws secretsmanager describe-secret --secret-id <secret 名稱> --query ARN --output text` |
| 正式用的 Anthropic secret 的完整 ARN | `AnthropicSecretArn` | `prod-ai-parser` | 金鑰存放在 Secrets Manager 的正式 secret，命名規則見下方「正式 secret 的命名規則」。取得 ARN 的指令與測試相同，只在自己的終端機執行，ARN 不寫進任何公開的地方 |
| 測試 Web 預覽的來源（協定加網址加連接埠，不含路徑與結尾斜線） | `WebOrigin` | `test-photo-storage`（bucket 的 CORS）、`test-api-gateway`（API 的 CORS） | 本機預覽固定用 4173 連接埠，所以是 `http://localhost:4173`；遠端來源必須是 HTTPS。必須與瀏覽器網址的來源完全相同；`test-photo-storage` 與 `test-api-gateway` 要是同一個值 |
| 測試 bucket 的名稱 | `PhotoBucketName` | `test-photo-storage`（bucket 本身；只存在這一個 stack，Go 不需要這個值，Python 的 `test-photo-resources` 匯入 `test-PhotoBucketName`） | 測試 bucket 的名稱由 CloudFormation 產生（以資源匯入接管既有 bucket 時，填入它的實際名稱）。要查目前的值，讀 `test-photo-storage` 的輸出 `PhotoBucketName`，指令在這張表的下方 |
| 網站憑證的 ARN | `CertificateArn` | `prod-web-hosting` | 讀 `us-east-1` 的 `prod-web-certificate` 的輸出 `CertificateArn`，指令見「首次建立網站主機」；ARN 含帳號 ID |

取得測試 bucket 的名稱：它只存在 `test-photo-storage`，讀它的輸出（結果含實際的 bucket 名稱，只在自己的終端機看，不要貼到公開處）：

```bash
aws cloudformation describe-stacks --stack-name test-photo-storage \
  --query "Stacks[0].Outputs[?OutputKey=='PhotoBucketName'].OutputValue | [0]" --output text
```

這個名稱也是 `test-photo-storage` 的參數 `PhotoBucketName`，但只有以資源匯入（或明確給定名稱）建立的 stack 才有值；第一次建立時參數留空，由 CloudFormation 產生名稱，參數就是空字串，所以讀輸出最可靠。

行為與注意事項：

- **只在第一次建立 stack 時由本機給定。之後的部署省略這些參數，`aws cloudformation deploy` 就沿用 stack 既有的值**（已實測：第二次部署時測試 stack 的變更集都是空的）。依據：AWS CLI 的 `deploy` 會把模板裡每個沒有列在 `--parameter-overrides` 的參數標成「沿用前值」（`UsePreviousValue`，見 AWS CLI 原始碼 `awscli/customizations/cloudformation/deploy.py` 的 `merge_parameters`），官方文件對 `--parameter-overrides` 的說明也是：更新 stack 時沒有指定的參數沿用 stack 既有的值，只有新建立的 stack 才必須給定沒有預設值的參數。Deploy Test、Backend CD 與 Backend Go CD 因此完全不需要知道這些值：正式參數檔 `infra/params/prod-ai-parser.json` 只有 `Environment`，Backend Go CD 只另外補上 `GoImageUri`，`AnthropicSecretArn` 不在其中，所以每次更新 `prod-ai-parser` 都沿用它上面的現值，不會變成預設值或空值（`infra/contract/workflows` 的測試守住這一點：參數檔與兩個 workflow 都不能出現這個參數，模板裡它也不能有預設值）。
- **`test-photo-storage` 的 `PhotoBucketName` 與 `WebOrigin` 也是只存在 stack 的值**：第一次建立時由本機給定 `WebOrigin`，`PhotoBucketName` 留空（模板的預設值是空字串，由 CloudFormation 以 stack 名稱產生 bucket 名稱）；以資源匯入接管既有的 bucket 時，兩個都要給定實際的值（見「重新匯入正式資源」的「photo-storage 的匯入」）。之後的部署（Deploy Test 與本機）一律省略，沿用 stack 上的值。`infra/contract` 的測試守住這一點：`test-photo-storage.json` 只有 `Environment`（`platform` 的 `TestPhotoStorageParameterFiles`），Deploy Test workflow 與四個測試參數檔都不能出現受保護的參數（`AnthropicSecretArn`、`WebOrigin`）。
- 第一次建立 `test-photo-storage` 與 `test-api-gateway` 時**沒給 `WebOrigin`，bucket 與 API 就不會設 CORS**，瀏覽器會被擋下（bucket 的 CORS 只由 `test-photo-storage` 的 `WebOrigin` 控制：把 `WebOrigin` 傳給沒有這個參數的 stack 沒有作用）；`AnthropicSecretArn` 沒有預設值，第一次建立 `test-ai-parser` 或 `prod-ai-parser` 時沒給會讓建立失敗（所以 Backend Go CD 只能更新既有的 `prod-ai-parser`，不能建立它）。`PhotoBucketName` 只有 `test-photo-storage` 與正式的 `prod-photo-storage` 有；`photo-resources` 與 `ai-parser` 兩份模板都沒有這個參數；`photo-resources` 匯入 `<環境>-PhotoBucketName`，`ai-parser` 不碰儲存桶。
- 刪掉 stack 再重建時，這些值都要重新給定（做法見「本機部署測試環境」）；測試 bucket 的名稱只存在 `test-photo-storage`，刪除前要先記下（見「刪除測試 stack」）。要**修改**受保護值，也是以相同方式在那一次明確傳入，之後的部署再省略。
- 想確認目前 stack 實際用的值（結果含帳號 ID，只在自己的終端機看，不要貼到公開處）：
  - Web 來源：`aws apigatewayv2 get-api --api-id <測試 API ID> --query CorsConfiguration`（API ID 在 `test-api-gateway` 的 Outputs）。
  - Secret ARN：Go 函式的環境變數 `ANTHROPIC_SECRET_ARN`（需要 Lambda 讀取權限，見「本機操作身分」）。
  - 測試 bucket 名稱：`test-photo-storage` 的輸出 `PhotoBucketName`（指令見上方「受保護值」的表格之後）。`test-photo-resources` 沒有這個值，它匯入 `test-PhotoBucketName`，可以用 `aws cloudformation list-imports --export-name test-PhotoBucketName` 確認匯入方只有 `test-photo-resources`。
- 金鑰本身不在 CloudFormation 或 Lambda 設定裡：Go 函式只拿到 secret 的 ARN，在初始化時用自己的角色讀一次 Secrets Manager。細節見 [`apps/backend-go/README.md`](../apps/backend-go/README.md) 的「金鑰讀取」。

### 正式 secret 的命名規則

正式的 Anthropic 金鑰放在 Secrets Manager 的正式 secret，由使用者自己建立並輸入金鑰（金鑰只由使用者輸入，不經過 repo、CI 或對話）：

- **名稱在 `prod/` 之下**，命名比照測試 secret 的 `test/ai-photo-parser/anthropic`，例如 `prod/ai-photo-parser/anthropic`（實際名稱以使用者建立的為準）。測試與正式以名稱前綴區分：測試角色只能讀 `test/*`，正式 Go 角色只對傳入的那一個 secret 授權。
- **內容是 JSON，頂層欄位是 `ANTHROPIC_API_KEY`**（值是非空白的文字），與測試 secret 相同；Go 函式依這個欄位讀取金鑰。
- **文件、PR、issue 與 log 都不寫 ARN**（ARN 含帳號 ID）。只在自己的終端機以 `aws secretsmanager describe-secret --secret-id <secret 名稱> --query ARN --output text` 取得，第一次建立 `prod-ai-parser` 時帶入（見「首次建立 `prod-ai-parser`」），之後 Backend Go CD 的更新沿用 stack 上的現值。
- 輪替金鑰的做法與測試相同：以 `put-secret-value` 為同一個 secret 寫入新版本，不必更換 ARN，也不必重新部署（見「輪替 Anthropic 金鑰」，把 `--secret-id` 換成正式 secret 的名稱）。
- 建議同時在 Anthropic Console 設定用量上限（Anthropic 帳戶的設定，不在 repo），作為費用失控時的最後一道防線（見「AI 費用的緊急關閉」）。

## stack 之間的介面與建立順序

stack 之間只透過 CloudFormation 的 export 傳遞值，名稱一律以 `<環境>-` 開頭，匯入的一方一律用 `Fn::ImportValue` 取得，不自己重新推導：

| 提供方 | export 名稱 | 匯入方 | 發版線（提供方 → 匯入方） |
| --- | --- | --- | --- |
| `<環境>-photo-storage` | `<環境>-PhotoBucketName` | `<環境>-photo-resources`（以 `Fn::ImportValue` 匯入，沒有條件；`<環境>-ai-parser` 不匯入它） | 平台（Platform CD）→ Python（Backend CD） |
| `<環境>-photo-resources` | `<環境>-PackagerFunctionArn`（打包服務函式） | `<環境>-api-gateway`（`POST /api/packages` 與 `GET /api/packages/{package_id}` 的整合，見「API 路由一覽」） | Python（Backend CD）→ 平台（Platform CD） |
| `<環境>-photo-resources` | `<環境>-JobServiceFunctionArn`（任務服務函式） | `<環境>-api-gateway`（`GET /api/jobs/{job_id}` 與 `POST /api/photos` 的整合與呼叫權限，見「API 路由一覽」）與 `<環境>-ai-parser`（函式的環境變數 `JOB_SERVICE_FUNCTION_NAME` 與角色的 `InvokeJobService` 呼叫權限都用它） | Python（Backend CD）→ 平台（Platform CD）與 Go（Backend Go CD） |
| `<環境>-ai-parser` | `<環境>-GoFunctionArn` | `<環境>-api-gateway`（兩個環境一律匯入，沒有條件） | Go（Backend Go CD）→ 平台（Platform CD） |

- **照片函式沒有 export**：它不接任何 API 路由，`<環境>-PythonFunctionArn` 已在後端 3.0.2 移除。想把路由接回照片函式的平台模板，會因為匯入不到而失敗。
- API 的 ID 與 stage 名稱只是 `<環境>-api-gateway` 的 Outputs（`ApiId`、`StageName`），**不 export**：沒有其他 stack 需要它們，也不讓測試 API 的 ID 經過其他 stack。
- **建立順序**：`photo-storage` → `photo-resources` → `ai-parser` → `api-gateway`。**刪除順序相反**（`api-gateway` → `ai-parser` → `photo-resources` → `photo-storage`）：CloudFormation 不允許刪除還被別的 stack 匯入的 export，也不允許刪除提供方 stack。例外是 `photo-storage` 的第一次建立：它不是依這個順序新建的，而是以資源匯入接管既有的 bucket（見「重新匯入正式資源」）。
- **每個環境都必須先有自己的 `photo-storage` stack，才能建立或更新 `photo-resources`**：匯入不到 `<環境>-PhotoBucketName` 時，`photo-resources` 的更新會失敗並回滾。`ai-parser` 不匯入 photo-storage 的任何名稱，所以不依賴它。`photo-storage` 本身不匯入任何 export。
- **每個環境都必須先有自己的 `photo-resources` stack，才能建立或更新 `ai-parser`**：`ai-parser` 匯入 `<環境>-JobServiceFunctionArn`，匯入不到時更新會失敗並回滾；刪除時順序相反，`photo-resources` 的這個匯出被 `ai-parser` 與 `api-gateway` 匯入期間，不能改名、移除或刪除 stack。
- export 一旦被匯入就**不能改名或移除**，名稱由 `infra/contract` 的一致性測試固定。提供方與匯入方分屬不同的發版線，兩邊的 CI 各自只檢查自己的模板，所以 `platform` 子套件另有對照測試，確認 API Gateway 匯入的函式 ARN 有人 export、photo-resources 匯入的 bucket 名稱與 photo-storage 匯出的一致，而且 ai-parser 不匯入 photo-storage 的任何名稱（見「一致性檢查」）。
- `api-gateway` 擁有這個 API 的全部路由（含 `/api/photos/agent`）：每條路由各有自己的整合與呼叫權限。`/api/photos/agent` 的三個資源在兩個環境一律建立、沒有條件，Go 函式的 ARN 一律以 `Fn::ImportValue` 匯入，所以 Go 映像更新只動 `ai-parser`，不動 API。
- **每個環境都必須先有自己的 `ai-parser` stack，才能建立或更新 `api-gateway`**：匯入不到 `<環境>-GoFunctionArn` 時，API stack 的更新會失敗並回滾。正式環境的順序是 `prod-photo-storage` → `prod-photo-resources` → `prod-ai-parser` → `prod-api-gateway`；`prod-ai-parser` 以 `infra/params/prod-ai-parser.json` 部署，檔案只有 `Environment: prod`，Go 映像位址與 Anthropic secret 的 ARN 在部署時才給定，不寫進檔案。第一次建立由本機完成（見「首次建立 `prod-ai-parser`」），之後 Go 映像與模板的更新由 Backend Go CD 負責；多條發版線同時改到互相依賴的檔案時的先後順序，見「三條發版線的部署順序」。

### API 路由一覽

這個 API 的全部路由都定義在 `infra/platform/api-gateway.yaml`（平台發版線），正式與測試兩個環境都建立。每條路由各有自己的整合（指向函式的 ARN，以 `Fn::ImportValue` 匯入上面匯出表的名稱）與呼叫權限：

| 路由 | 接到的函式（匯入的匯出名稱） |
| --- | --- |
| `POST /api/photos` | 任務服務（`<環境>-JobServiceFunctionArn`，函式 `<stack 名稱>-python-jobs`） |
| `POST /api/photos/agent` | Go 函式（`<環境>-GoFunctionArn`） |
| `GET /api/jobs/{job_id}` | 任務服務（`<環境>-JobServiceFunctionArn`，函式 `<stack 名稱>-python-jobs`） |
| `POST /api/packages` | 打包服務（`<環境>-PackagerFunctionArn`，函式 `<stack 名稱>-python-packager`） |
| `GET /api/packages/{package_id}` | 打包服務（`<環境>-PackagerFunctionArn`，與 `POST /api/packages` 同一支函式） |

- `POST /api/photos` 的本文只能有 `blog_url`，必須帶 `Idempotency-Key`；帶 `action` 的請求（Web 1.8.2 以前的舊頁面）得到 400「這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2015）」。查詢任務進度與打包走表中的另外三條路由。照片函式不接任何 API 路由，只執行背景的擷取 worker（由任務服務以 `EXTRACTION_FUNCTION_NAME` 派送）。
- **函式沒有並行名額時，由 API Gateway 回應**：任務服務或打包服務被 Lambda 節流時，函式不會執行，API Gateway 回 HTTP 503 `{"message":"Service Unavailable"}` 並帶 `access-control-allow-origin`，函式的日誌群組沒有任何紀錄。這是 2026-12-16 在測試環境把保留並行數暫時設成 0 的實測結果（`GET /api/jobs/{job_id}`、`POST /api/packages`、`GET /api/packages/{package_id}` 三條）；`POST /api/photos` 是同一種整合，依此推論也一樣，沒有另外實測。Web 的提交會以同一把 `Idempotency-Key` 自動重送，GET 查詢最多送 3 次，`POST /api/packages` 只送一次，仍失敗都顯示「伺服器暫時無法使用，請稍後再試」。這和任務服務自己回的 503「服務暫時忙碌，請稍後再試一次。」（派送結果不明之類的情況）不同，後者有日誌可查。AI 提交也一樣：Go 函式同時執行的數量達到上限 10 個時，由 API Gateway 回 503，Go 的日誌沒有紀錄，要看 Go 函式的 `Throttles` 指標。
  - **怎麼確認是這種 503**：函式的日誌查不到，要對照同一段時間的兩個 CloudWatch 指標（`naver-readonly` 就能讀）。任務服務或打包服務函式的 `Throttles`（`AWS/Lambda`）有值，而且 API 的 `5xx`（`AWS/ApiGateway`，維度 `ApiId`）同時增加，才是名額不足。HTTP API 的指標名稱是 `5xx`，不是 REST API 的 `5XXError`。只看其中一個不夠：任務失敗（文章不存在除外，那是 404）或打包失敗時，兩條 GET 本來就回 500，也算進 `5xx`；`Throttles` 也包含其他函式的內部呼叫被節流。正式環境開了詳細指標，`5xx` 可以再依路由細分（維度 `ApiId`、`Stage`、`Method`、`Resource`）；測試環境沒開，只能看整個 API。
- 每條路由各有自己的整合與呼叫權限。模板的邏輯名稱是 `JobStatusRoute`、`JobStatusIntegration`、`JobStatusInvokePermission`，以及 `PackageCreate*`、`PackageStatus*` 開頭的同類資源。呼叫權限的 `SourceArn` 把路徑參數寫成 `*`：`/*/*/api/jobs/*`、`/*/*/api/packages`、`/*/*/api/packages/*`，因為 execute-api 的 ARN 用的是實際請求的路徑（例如 `job_id` 的實際值），不是模板裡的 `{job_id}`。
- 路由名稱要和後端的路由對照表一致：任務服務與打包服務依 API Gateway 事件的 `routeKey` 找處理函式，模板裡接到這兩支函式（匯入 `<環境>-JobServiceFunctionArn` 或 `<環境>-PackagerFunctionArn`）的路由，路由鍵都必須在 Python 後端對應的路由對照表（`apps/backend/src/routes/jobs.py` 與 `packages.py` 的 `_ROUTES`）裡；對照表多出來的鍵允許，所以新增路由要先合併後端。`POST /api/photos` 從平台 1.3.1 起接任務服務，由這個一般的服務比對涵蓋。模板裡路由可以匯入的函式 ARN 只有三個：`<環境>-JobServiceFunctionArn` 與 `<環境>-PackagerFunctionArn`（這兩個和路由對照表比對），以及 `<環境>-GoFunctionArn`（認得、但不比對）。照片函式不接任何 API 路由（後端 3.0.2 起連這個匯出也移除了），所以 `<環境>-PythonFunctionArn` 和其他不認得的匯出一樣：任何路由匯入它，下面兩個測試都會失敗，提醒要決定這條路由接到哪支函式。Go 函式的路由不在這個比對裡（由 `apps/backend-go/infra_contract_test.go` 比對）。兩邊各有一個測試：`infra/contract/platform/route_tables_test.go` 的 `TestAPIGatewayRoutesMatchServiceRouteTables`（Platform CI 與 Infra CI 執行，讀 Python 原始碼，擋下只改模板的 PR），以及 `apps/backend/tests/test_route_table_template.py`（Backend CI 執行，擋下只改 Python 的 PR，並檢查處理函式讀取的路徑參數名和路由鍵 `{...}` 裡的名稱一致；另外有一個測試 `test_each_example_route_is_wired_through_template_route_table_and_handler`，把四個範例寫死，逐列確認模板的匯出、對照表的鍵與處理函式讀的路徑參數：任務服務的 `POST /api/photos`（不讀路徑參數）與 `GET /api/jobs/{job_id}`（讀 `job_id`），打包服務的 `POST /api/packages`（不讀）與 `GET /api/packages/{package_id}`（讀 `package_id`），這樣模板與對照表被一起改錯時也擋得住）。兩個 CI 的觸發路徑都不改：Backend CI 不監聽平台檔案，Platform CI 不監聽 Python 後端，各自在自己這一邊有變更時執行，再讀另一邊的檔案比對。

## 正式與測試的差異清單與收斂條件

原則：正式環境的差異大多是「如實重現正式現況」，不是設計選擇。**改變正式環境的行為一律是獨立的變更**，不夾帶在別的變更裡：先確認不影響正式功能，再改模板，經 PR 審查後 bump 該模板所屬發版線的版號，由對應的 CD 部署（photo-resources 是後端版號與 Backend CD，photo-storage、API Gateway 與網站主機是 `infra/platform/VERSION` 與 Platform CD）。

### 目前仍然不同的項目

| 項目 | 正式 | 測試 | 為什麼不同 | 什麼時候可以收斂 |
| --- | --- | --- | --- | --- |
| API 的 CORS 來源與方法 | 來源只有網站自訂網域的 `https://naver-blog.leoho.app`（寫在 `Mappings` 的 `CorsAllowOrigin`，平台 1.4.1 起只有這一個）；方法 `GET`、`POST`、`OPTIONS` | 來源是受保護參數 `WebOrigin`；方法 `GET`、`POST` | 正式只服務自己的網站，本機開發改連測試 API（見「以 Web 預覽連到測試 API」）；測試的來源是受保護值。兩個環境的允許標頭已經相同（`content-type`、`idempotency-key`：AI 路由上線時，正式加上 AI 提交會帶的 `idempotency-key`；預檢由 API Gateway 回應，模板沒有 `OPTIONS` 路由） | 不收斂。網站更換網域之前，先讓 `infra/platform/api-gateway.yaml` 同時允許新來源與目前的來源（做法參考 `platform-v1.4.0` 的 `CorsTransitionOrigin`），並 bump 平台版號，部署完成後再切換；確認網站在新網域正常之後，再移除舊來源 |
| stage 名稱、API 與 stage 描述、詳細指標 | `default`、`Created by AWS Lambda`、開啟 | `test`、自訂描述、關閉 | stage 名稱是正式網址的一部分，改名會改網址 | stage 名稱不收斂；描述與詳細指標可隨時改 `Mappings` |
| 節流的範圍 | 只對 AI 路由 `POST /api/photos/agent`：每秒 2 個請求、突發 5 個（stage 的 `RouteSettings`，條件 `ThrottleAiRouteOnly`）；stage 預設與其他路由沒有節流 | 整個 stage 每秒 2 個請求、突發 5 個（`ThrottleWholeStage`） | 兩邊的網址都公開、模型呼叫有費用；正式 stage 還承載一般任務的提交、任務查詢與打包等不節流的路由，不能整個 stage 節流 | 不收斂：節流值相同，範圍不同是為了不擋到正式的這些路由；要調整節流值，改 API Gateway 模板並 bump 平台版號 |
| 資源名稱 | 固定名稱，寫在參數檔（與既有資源一致，不能改） | 由 stack 名稱衍生；bucket 由 CloudFormation 產生名稱 | 正式名稱已在使用 | 不收斂 |
| IAM 角色路徑 | 角色 `/service-role/`、日誌政策 `/service-role/`、存取政策 `/` | 全部 `/` | 正式是 Lambda 主控台建立的現況 | 不收斂（改路徑要替換角色） |
| 日誌政策的 `logs:CreateLogGroup`（整個區域） | 有（`AllowLogGroupCreation`） | 沒有 | 正式是 Lambda 主控台產生的內容，如實保留 | 日誌群組已由模板建立，這條權限實際用不到；可在獨立的變更中移除 |
| 測試專用的 S3 權限 | 沒有 | `s3:AbortMultipartUpload`（`packages/`，只有打包服務函式的角色有，照片函式沒有任何 `packages/*` 權限） | 測試需要清除中斷的分段上傳 | 不收斂 |
| `jobs/` 清除中斷的分段上傳（photo-storage 的 `expire-jobs` 規則） | 沒有 | 有（中斷的分段上傳 1 天後清除，由條件 `CleanUpIncompleteUploads` 決定） | 正式現況；`jobs/` 的任務文件不用分段上傳，沒有需要清除的內容。bucket 的其他保留規則兩個環境已經相同（見下方「已經收斂的項目」） | 不收斂；若要收斂，改 `infra/platform/photo-storage.yaml` 的 `expire-jobs` 與條件 `CleanUpIncompleteUploads` 並 bump 平台版號 |
| bucket CORS（photo-storage） | 沒有 | 有（`test-photo-storage` 的受保護值 `WebOrigin`） | 正式現況 | 不收斂 |
| 日誌保留天數 | Python 7 天 | Python 與 Go 各 14 天 | 正式現況 | 可隨時改 `Mappings` |
| 函式描述 | 空字串 | 有自訂描述 | 正式現況 | 可隨時改 `Mappings` |
| `DEBUG_MODE` 環境變數 | `true` | 不設定 | Python 程式以「有值就開啟」判斷，連字串 `false` 都會被當成開啟，所以測試必須整個不設定 | 正式要關閉時，把 `Mappings` 的值改成空字串 |
| 權限邊界 | 正式的 Python 與 Go 執行角色都不套用 | 測試的執行角色一律套用 `naver-test-boundary` | Python：避免改變正式現有權限；Go：沿用帳戶基礎 stack 記錄的信任假設，正式 Go 角色只有內嵌政策，只對傳入的那一個 secret 授權。**影響**：正式執行角色可以改寫 Python 角色的受管政策內容，也可以建立 `prod-ai-parser-*` 與 `prod-photo-resources-*` 角色並寫入任意內嵌政策，而且正式 Go 角色與 `prod-photo-resources-*` 角色沒有權限邊界；所以合併到 `main` 的模板變更，可以讓 Python 角色或新建的 Go 角色與 `prod-photo-resources-*` 角色取得任意權限，包括帳戶管理權限與其他專案的資源。信任來源是 `main` 的審查，加上 `production` environment 只允許 `main` 部署；這是使用者在 2026-12-03 接受的風險（見「帳戶基礎 stack 與部署身分」的信任假設） | 留給後續的基礎設施變更：為正式 Python 與 Go 角色加上不縮減現有權限的邊界（含正式 Go 角色的權限邊界）、收窄正式 Go ECR repository policy 的 `aws:sourceArn`，以及處理帳戶模板的大小（目前 51,025 位元組、上限 51,200，需要改經 S3 上傳或拆分模板） |
| ECR repository 設定 | 正式 Python：標籤可變、推送時不掃描；正式 Go：標籤不可變、推送時掃描 | 標籤不可變、推送時掃描 | 正式 Python repository 是既有的，設定如實接管；正式 Go repository 是新建的，設定比照測試 | 新流程的映像標籤都是唯一的，可評估正式 Python 也改為不可變與掃描，另行決定 |

### 已經收斂的項目

兩個環境現在由同一份模板定義，下列項目不再有差異：

- 整合的位址一律是函式 ARN 本身（`AWS_PROXY`、`POST`、payload 版本 `2.0`、逾時 30000 毫秒）。
- Lambda 呼叫權限的 `SourceArn` 一律是 `<API>/*/*/<路徑>`，且不帶 `SourceAccount`（如實重現正式現況，要收緊是獨立的變更）。
- 兩個環境都用兩個客戶受管政策，不再是「正式用受管政策、測試用內嵌政策」。
- 打包服務函式與任務服務函式的執行角色在兩個環境都有整個 bucket 的 `s3:ListBucket`，讀不到物件時 S3 回 `NoSuchKey`（不是 `AccessDenied`）。照片函式的角色在兩個環境都沒有任何 S3 權限。
- 自呼叫權限（打包服務與 Go）一律涵蓋不帶版本與帶版本的函式 ARN（見「其他設計決策」）。
- 兩個環境都由 API Gateway 處理 CORS，允許的標頭相同（`content-type`、`idempotency-key`）。
- `POST /api/photos/agent` 的路由、整合與呼叫權限，以及打包服務函式（`PackagerFunction`）與 Go 函式共用的 `IMAGE_HOSTS`，兩個環境一律存在，沒有開關（見上方「重點」）。
- photo-storage 的 bucket 保留規則（需求「Photo bucket keeps only temporary data」）：版本控制兩個環境都是 `Suspended`；`packages/` 兩個環境都 1 天到期，並在 1 天後清除中斷的分段上傳；第三條規則 `clean-up-old-versions` 涵蓋整個 bucket，舊版本在變成舊版本 1 天後永久刪除，只剩刪除標記的物件會把刪除標記也清掉。模板沒有 `Mappings` 與條件 `ExpireTemporaryPackages`。唯一還有差異的是 `jobs/` 清除中斷的分段上傳（見上方表格）。

### 最終模板已經移除的項目

正式環境原本有、但最終模板已不再包含：Function URL 與它的兩條公開呼叫權限、`ANY /naver-blog-image-downloader` 路由與其整合和權限（見「其他設計決策」）。

## 帳戶基礎 stack 與部署身分

`naver-account-bootstrap` 定義「CD 自己的權限」，所以由本機部署，不由 CD 部署。它管理：

| 資源 | 用途 | 權限範圍 |
| --- | --- | --- |
| `naver-deploy-prod` | GitHub Actions 以 OIDC 取得的正式部署角色 | 只能操作名稱以 `prod-` 開頭的 stack 的變更集、推送兩個正式 ECR repository（Python 與 Go）、把正式執行角色交給 CloudFormation；**本身不能建立資源，也沒有 `cloudformation:DeleteStack`** |
| `naver-deploy-test` | 測試部署角色 | 同上，範圍換成 `test-` 開頭的 stack、兩個測試 ECR repository 與測試執行角色 |
| `naver-cfn-exec-prod` | 正式的 CloudFormation 執行角色：實際建立與修改資源的是它 | 只能管理以參數傳入的正式 Python 資源（函式、角色、兩個受管政策、bucket、日誌群組）與正式 API ID 底下的 API Gateway 資源，以及以前綴限定、名稱由 stack 名稱組成的正式 Go 與 Python 新資源：名稱以 `prod-ai-parser-` 或 `prod-photo-resources-`（打包服務、任務服務等）開頭的 Lambda 函式與 IAM 角色（角色只有內嵌政策，沒有受管政策與權限邊界的動作）、日誌群組 `/aws/lambda/prod-ai-parser-*` 與 `/aws/lambda/prod-photo-resources-*`，和把這些角色交給 Lambda 的 `iam:PassRole`（只能交給 `lambda.amazonaws.com`）；既有的 Python 資源仍逐一列名；沒有 `cloudformation:DeleteStack`；拒絕修改部署角色、執行角色與權限邊界 |
| `naver-cfn-exec-test` | 測試的 CloudFormation 執行角色 | 只能管理 `test-` 開頭的函式、角色、受管政策與 bucket、`/aws/lambda/test-*` 日誌群組、`test/*` secret、帶 `Environment=test` 標籤的 HTTP API 與 stage，以及正式 API 以外的路由、整合與 deployment；建立角色必須附上 `naver-test-boundary`，且拒絕移除或換成其他邊界；明確拒絕正式資源與正式 API ID，也拒絕修改部署角色、執行角色與權限邊界 |
| `naver-test-boundary` | 測試用的權限邊界（permissions boundary） | 測試的 Lambda 角色實際可用的權限，是「自己的政策」與「這份邊界」的交集。邊界只涵蓋 Lambda 執行時需要的權限（測試 bucket 的物件讀寫、寫入 `/aws/lambda/test-*` 日誌、呼叫 `test-` 函式、讀取 `test/*` secret），不含 API Gateway、IAM、sts 與建立日誌群組的權限，所以測試角色即使政策寫錯，也無法修改任何 API 或再建立、提升其他角色 |
| `naver-cfn-exec-prod-web`（政策）、`naver-publish-prod-web`（角色） | 網站主機的部署權限，在另一個 stack `naver-web-account-bootstrap` | 政策附加到 `naver-cfn-exec-prod`，只能管理 `prod-web-hosting-` 開頭的 bucket 本身與 CloudFront Function、帶標籤 `Component=prod-web-hosting` 的 distribution，以及 CloudFront 的存取控制（不支援名稱與標籤，所以涵蓋帳戶內全部）；不能讀寫網站檔案。角色的信任條件和 `naver-deploy-prod` 相同，只能讀 `prod-web-hosting` stack，以及列出、讀取、寫入網站檔案，不能刪除 |
| 四個 ECR repository | 正式 Python 映像、正式 Go 映像（`prod-go-agent-photo-parser`，新建、標籤不可變、推送時掃描）、測試 Python 映像、測試 Go 映像（名稱都寫在參數檔） | 生命週期只保留最近 10 個映像（依推送時間，不論標籤格式）；刪除 stack 時映像保留 |

**登入與部署的流程**：GitHub Actions job → 以 OIDC 向 AWS 換取部署角色的短期憑證 → 部署角色只能建立「指定使用執行角色」的變更集 → CloudFormation 以執行角色的身分建立資源。所以 CD 即使被劫持，也只能做執行角色允許的事。

**信任條件**：

- 部署角色信任帳戶內既有的 GitHub OIDC provider（ARN 由 `${AWS::AccountId}` 組成，模板不寫死帳號 ID，也不管理 provider 本身，見「共用的 GitHub OIDC provider」）。
- 要求 audience 為 `sts.amazonaws.com`。
- `sub` 以 `StringEquals` 完全比對（不用萬用字元）：正式只接受 `<GitHubSubjectPrefix>:environment:production`，測試只接受 `<GitHubSubjectPrefix>:environment:test`。前綴是 `repo:<owner>@<ownerId>/<repo>@<repoId>` 的不可變格式，寫在 `infra/params/naver-account-bootstrap.json`。
- GitHub 的 `production` 與 `test` 兩個 environment，部署分支都只允許 `main`：從功能分支執行、宣告這兩個 environment 的 job 會被 GitHub 擋下，拿不到 OIDC token。

**GitHub 端的設定**（用 `gh` 確認；owner 與 repo 名稱是公開資訊）：

```bash
# 兩個 environment 的部署分支規則（應只有 main）
gh api repos/leoho0722/naver-blog-image-downloader/environments/production/deployment-branch-policies
gh api repos/leoho0722/naver-blog-image-downloader/environments/test/deployment-branch-policies

# secret 與變數的名稱（值不會顯示）：
# production 只需要 secret AWS_ACCOUNT_ID（Backend CD、Backend Go CD 與 Platform CD 的區域由呼叫端 workflow 傳入，不讀變數 AWS_REGION，留著也無妨）；
# test 需要 secret AWS_ACCOUNT_ID 與變數 AWS_REGION（Deploy Test 讀取）
gh secret list --env production
gh variable list --env production
gh secret list --env test
gh variable list --env test

# 是否啟用不可變的 sub（use_immutable_subject 應為 true）
gh api repos/leoho0722/naver-blog-image-downloader/actions/oidc/customization/sub
```

`AWS_ACCOUNT_ID` 由維運者自己在終端機設定，值不會出現在任何檔案或對話中，例如：

```bash
aws sts get-caller-identity --query Account --output text | gh secret set AWS_ACCOUNT_ID --env production
```

**其他注意事項**：

- 帳戶內還有其他專案的資源，所有角色與邊界都以名稱前綴、參數傳入的正式資源名稱與標籤限定範圍，不涵蓋它們。
- **前提：帳戶內不得存在沒有權限邊界、名稱以 `test-` 開頭的角色。** 測試執行角色對 `test-` 角色做 `PutRolePolicy`、`DeleteRolePolicy`、`AttachRolePolicy`、`DetachRolePolicy` 時，要求目標角色帶 `naver-test-boundary`。但 `UpdateAssumeRolePolicy` 與受管政策版本相關的動作不支援這個條件，所以一旦出現沒有邊界的 `test-` 角色（例如手動建立的），它的信任政策或附加的受管政策仍可能被改寫。這種角色要以本機身分清除，不能經由測試執行角色處理。檢查方式：`aws iam list-roles --query 'Roles[?starts_with(RoleName, \`test-\`)].RoleName'` 列出的每個角色，`get-role` 都要看得到 `naver-test-boundary`。
- 這個 stack 開啟 termination protection；模板大小有上限，見「本機操作正式環境與帳戶基礎 stack」。
- **信任假設與已接受的殘餘風險**（使用者於 2026-12-03 接受）：正式執行角色能改寫正式 Lambda 執行角色的受管政策，所以實際效果是「能把 commit 合併到 `main` 的人，等同擁有帳戶管理權限」，由 GitHub 的合併權限與 CD 的來源檢查守住。
  - **影響**：正式執行角色可以改寫 Python 角色的受管政策內容，也可以建立 `prod-ai-parser-*` 與 `prod-photo-resources-*` 角色並寫入任意內嵌政策，而且正式 Go 角色與 `prod-photo-resources-*` 角色沒有權限邊界。所以合併到 `main` 的模板變更，可以讓 Python 角色或新建的 Go 角色與 `prod-photo-resources-*` 角色取得任意權限，包括帳戶管理權限與其他專案的資源。
  - **信任來源**：`main` 的審查，加上 `production` environment 只允許 `main` 部署（見「CD 只部署 main 上由 push 觸發的 commit」）。
  - **留給後續的基礎設施變更**：正式 Go 角色的權限邊界、正式 Go ECR repository policy 的 `aws:sourceArn` 收窄，以及帳戶模板的大小（目前 51,025 位元組、上限 51,200，加上這些內容會超過，需要改經 S3 上傳或拆分模板）。在那之前，審查 `main` 的 IAM 變更時要把它們當成帳戶管理權限的變更看待。
- **API Gateway 的限制**：HTTP API 的路由與整合不能加標籤，無法依標籤授權。所以 API 本身與 stage 依標籤限定（建立時要求 `Environment=test`，修改與刪除時比對 `Environment` 標籤），路由與整合等子資源則允許 `/apis/*` 底下的操作並明確拒絕正式 API ID；另由 `infra/contract/platform` 的測試確保 API Gateway 模板中每個路由、整合與 stage 的 `ApiId` 都是指向同一份模板內 API 的 `!Ref`。**已知的殘餘風險**（PR #40 審查，尚未收斂）：
  - 其他專案 HTTP API 的路由、整合、deployment 與 CORS，都在測試執行角色的 `/apis/*` 範圍內，只排除本專案的正式 API。
  - 只要其他專案的 API 也帶 `Environment=test` 標籤，它本身與它的 stage 也在範圍內。
  - 「只執行 `main` 上審查過的模板」只對 Deploy Test 成立：持有 `naver-test-deployer` 的人可以在本機用尚未合併的模板，經由 `naver-cfn-exec-test` 部署（發版檢查清單也建議這樣預演），部署角色與本機身分都只限制執行角色、不限制模板內容。所以能修改其他專案 API 的實際門檻是「持有 `naver-test-deployer`」，`infra/contract/platform` 的一致性檢查只保護經 PR 審查的模板。
  - 以測試 API ID 做允許清單不可行：路由與 API 在同一次 stack 建立中產生，事先不知道 ID，而且測試 API ID 不寫進公開的 repo。
  - 後續變更會改用本專案專屬的標籤鍵，並另外設計子資源的限定方式。在那之前，`naver-test-deployer` 只發給帳戶擁有者，不交給其他人。
- 建立帶標籤的 HTTP API stage 時，CloudFormation 另外會呼叫 `apigateway:TagResource`；帳戶模板已授權這個動作（以及 `UntagResource`）。

## 本機操作身分

本機有兩個 IAM user，各自限定範圍。兩者都是長期金鑰，只在需要時使用；金鑰只存在自己電腦的 AWS profile 裡，不進 repo。另有一個只能讀取的確認用身分 `naver-readonly`（2026-12-15 起），經 IAM Identity Center 登入、沒有長期金鑰，部署後確認與日常查詢都用它（見下方「確認用的唯讀身分」）。

`naver-prod-deployer` 的 access key 平時是停用狀態（2026-12-03 起），要操作正式環境或帳戶基礎 stack 時，再由帳戶擁有者暫時啟用。**過渡狀態：帳戶擁有者目前仍以本機具名 profile `naver-root` 的 root access key 執行 root 才能做的操作**（例如更新兩個 deployer 的政策、啟用或停用金鑰）。root 金鑰無法用 IAM 政策或權限邊界限縮，一旦外洩影響整個帳戶，所以這不是長期做法。後續變更（與「改用專案專屬標籤鍵」同一個基礎設施變更）會：

1. 改用 IAM Identity Center（帳戶已經有 Identity Center 的管理員權限集角色，可以直接沿用），或建立一個要求 MFA 的管理用 IAM 角色，承接這些操作。
2. 確認新身分可用後，刪除 root access key；之後 root 才能做的事只在主控台以 MFA 進行。

在那之前：

- root 金鑰只放在本機的具名 profile `naver-root`，不放進任何 CI、repo 或 GitHub secret。
- 本機的 `default` profile 不放任何金鑰（2026-12-03 起）。AWS CLI、SDK 與其他工具在沒有指定 profile 時會讀 `default`；它沒有金鑰，忘了指定 profile 的指令就會直接失敗，不會默默以 root 執行。
- root 操作一律明確寫出 `--profile naver-root`（或 `AWS_PROFILE=naver-root`），不要把 `AWS_PROFILE` 長期設成 `naver-root`。

**沒有任何腳本再從本機 `.env` 載入 AWS 金鑰**，身分一律由具名 profile 或 `AWS_PROFILE` 指定。如果 `apps/backend/.env` 還留著舊的 AWS 金鑰（`AWS_ACCESS_KEY_ID`、`AWS_SECRET_ACCESS_KEY`、`AWS_SESSION_TOKEN`），請刪除。

| 身分 | 用途 | 範圍 | 使用規則 |
| --- | --- | --- | --- |
| `naver-test-deployer`（政策 `NaverTestDeployerPolicy`） | 本機部署與操作測試環境 | 操作 `test-photo-storage`、`test-photo-resources`、`test-ai-parser`、`test-api-gateway` 四個 stack（`test-photo-storage` 含建立、資源匯入與更新；另有 `ListImports`、漂移偵測、stack 事件與資源的讀取，以及測試 bucket 的 `head-bucket`）、推送測試 ECR 映像、把 `naver-cfn-exec-test` 交給 CloudFormation（`iam:PassRole`） | 部署時一律以 `--role-arn` 指定測試執行角色。**沒有 Lambda 與日誌的讀取權限**：讀函式設定、查日誌這類檢查改用 `naver-readonly`（它只能讀本專案的單一函式，也不能列出全部函式） |
| `naver-prod-deployer`（政策 `NaverProdDeployerPolicy`） | 匯入正式資源、部署帳戶基礎 stack、首次建立或重建 `prod-ai-parser`、AI 費用的緊急止血，以及其他緊急修復。讀取檢查改用 `naver-readonly`，不必為此啟用 | 操作 `prod-*`、`naver-account-bootstrap` 與 `naver-web-account-bootstrap` stack（含開關 termination protection）、執行匯入、建立部署角色與執行角色、把 `naver-cfn-exec-prod` 交給 CloudFormation、讀取本專案涉及的服務設定與 CloudWatch 指標、修改本專案四個 ECR repository 的設定；**上線 AI 解析時新增的政策版本另外涵蓋**（原政策對 ECR、Lambda、API Gateway 與 Secrets Manager 除了 ECR 設定之外都只有讀取）：正式 Go repository 的建立、刪除與推送（含 `ecr:GetAuthorizationToken`）、`prod/` 之下 secret 的 `secretsmanager:DescribeSecret`（不能讀取內容）、`prod-ai-parser-*` 函式的 `lambda:PutFunctionConcurrency` 與 `lambda:DeleteFunctionConcurrency`、正式 API stage 的 `apigateway:PATCH`（細節見下方）；**建立網站主機時新增的政策版本（v5，2026-12-25）另外涵蓋**網站的發布角色、憑證與測試頁（細節見下方）；**不能管理 OIDC provider，也不能修改帳戶內其他專案的資源** | **它能建立部署角色，權限屬於帳戶管理等級，不是受限身分**。平時停用 access key，只在上述情況暫時啟用，用完立刻停用；建議以 MFA 保護（目前政策沒有強制 MFA）；每次啟用前都要取得使用者同意 |

兩個政策的內容以 IAM 裡的實際版本為準（政策由帳戶擁有者以 root 建立，不在 repo）。政策有 5 個版本的上限，更新時要先刪除不再使用的舊版本。

`NaverProdDeployerPolicy` 原本對 ECR、Lambda、API Gateway 與 Secrets Manager，除了既有三個 repository 的設定之外都只有讀取，所以無法建立正式 Go repository，也不能執行下面的緊急止血。正式 AI 解析上線需要下列權限，由帳戶擁有者在部署加入正式 Go 範圍的帳戶基礎 stack 之前，以 `--profile naver-root` 新增政策版本（政策不在 repo，實際內容以 IAM 裡的版本為準，這些權限是否足夠以實際使用的結果為準：緊急止血的兩個 Lambda 權限已在 2026-12-03 的上線驗收演練確認足夠，備案用的 `apigateway:PATCH` 尚未實測）：

- **正式 Go repository**：`ecr:CreateRepository` 與 `ecr:DeleteRepository`（這個 repository 是 `RetainExceptOnCreate`，更新失敗回滾時 CloudFormation 會刪除剛建立的 repository），並納入既有的 ECR 設定修改權限；推送第一個映像需要的 `ecr:BatchCheckLayerAvailability`、`ecr:InitiateLayerUpload`、`ecr:UploadLayerPart`、`ecr:CompleteLayerUpload`、`ecr:PutImage`、`ecr:BatchGetImage`，只限這個 repository，加上不支援資源層級限定的 `ecr:GetAuthorizationToken`。
- **正式 secret**：`secretsmanager:DescribeSecret`，只限 `prod/` 之下的 secret，用來確認 secret 存在並在本機取得 ARN，不能讀取內容。
- **緊急止血**：`lambda:PutFunctionConcurrency` 與 `lambda:DeleteFunctionConcurrency`，只限 `prod-ai-parser-*` 函式（2026-12-03 的演練已確認足夠）；備案用的 `apigateway:PATCH`，只限正式 API 的 stage（備案尚未實測，權限是否足夠還沒確認）。

建立網站主機需要的權限在 2026-12-25 以 v5 新增。建立三個 stack 與上傳測試頁都已實際用過，確認足夠；刪除憑證與發布角色只做過政策模擬，還沒實測：

- **發布角色**：建立、修改與刪除 `naver-publish-prod-web`。
- **網站憑證**：只在 `us-east-1`。只能以 DNS 驗證申請 `*.leoho.app`；可以讀取這個區域的所有憑證；只能刪除 `prod-web-certificate` 建立的憑證（以 CloudFormation 加上的 stack 標籤辨認）；可以替它的憑證與不屬於任何 stack 的憑證加標籤，因為剛申請的憑證可能還沒有 stack 標籤。
- **測試頁**：`s3:PutObject`，只限 `prod-web-hosting-*` bucket 的 `index.html`。

其他專案的 stack、角色與 bucket 仍不能修改。政策的差異與政策模擬的結果，在執行前先給使用者看並取得同意。

啟用與停用 `naver-prod-deployer` 的 access key（需要有 IAM 權限的管理身分，`<管理身分 profile>` 是帳戶擁有者自己的 profile，過渡期間是 `naver-root`）：

```bash
# 查看金鑰 ID 與狀態
aws iam list-access-keys --user-name naver-prod-deployer --profile <管理身分 profile>

# 啟用
aws iam update-access-key --user-name naver-prod-deployer \
  --access-key-id <AccessKeyId> --status Active --profile <管理身分 profile>

# 用完立刻停用
aws iam update-access-key --user-name naver-prod-deployer \
  --access-key-id <AccessKeyId> --status Inactive --profile <管理身分 profile>
```

使用前確認身分：

```bash
export AWS_PROFILE=naver-prod-deployer
aws sts get-caller-identity
```

### 確認用的唯讀身分

部署後確認（例如 change 的「合併後確認」任務）、查日誌與看設定，一律用本機 profile `naver-readonly`，不用 `naver-root`，也不為此啟用 `naver-prod-deployer`（例外見本節最後）。它是 IAM Identity Center 的權限集 `NaverReadOnlyVerifier`，只指派給帳戶擁有者在這個帳戶的 Identity Center 使用者；登入時由 Identity Center 驗證（含 MFA 設定），拿到的是會自動到期的暫時憑證（工作階段 4 小時，Identity Center 的登入還有效時 CLI 會自動換新），電腦上沒有長期金鑰。

權限只有讀取，而且限定本專案的資源：

| 服務 | 能做的事 | 範圍 |
| --- | --- | --- |
| S3 | 列出 bucket、讀 bucket 設定（生命週期、加密、公開存取封鎖等）、讀物件 | 正式與測試 bucket；物件只限 `jobs/*` 與 `packages/*` |
| CloudWatch Logs | 讀日誌、Logs Insights 查詢 | 本專案的日誌群組（`naver-blog-image-downloader`、`prod-photo-resources-*`、`prod-ai-parser-*`，以及對應的 `test-*`） |
| CloudWatch | 讀指標與告警 | 全部（這些動作不能限定資源） |
| CloudFormation | 讀 stack、事件、資源、模板與漂移結果 | 本專案的九個 stack；列出 stack 與匯出值不限 |
| Lambda | 讀函式設定、並行上限、版本、別名與資源政策 | 本專案的函式；**不能 `ListFunctions`**（它會連其他專案函式的環境變數一起回傳） |
| IAM | 讀角色與政策、`SimulatePrincipalPolicy` | 本專案的函式角色、部署角色與執行角色；帳戶自訂的政策 |

沒有任何寫入、刪除、呼叫函式或讀取 secret 內容的權限。下面三類檢查它做不到，仍要經擁有者同意後暫時啟用 `naver-prod-deployer`：

- **API Gateway 的讀取**（例如「驗證與漂移偵測」的 `get-routes`、`get-stage`，以及測試 API 的 `get-api`）：權限集沒有 API Gateway，因為測試 API 的 ID 會隨 stack 重建改變，無法只限定本專案的 API。之後要加時，以正式與測試 API 的 ID 限定範圍。
- **`prod-web-hosting`、`prod-web-certificate` 與 `naver-web-account-bootstrap` 三個 stack**：權限集建立時還沒有它們，讀取會回報 `AccessDenied`。
- **漂移偵測**（`detect-stack-drift`）：它會啟動一次偵測作業，不算純讀取，權限集只有讀取偵測結果（`describe-stack-resource-drifts`）。政策內容以 Identity Center 裡的版本為準（不在 repo），建立前以 IAM 政策模擬器確認過：該允許的讀取都允許，寫入、刪除與範圍外的讀取都拒絕。

本機設定（`~/.aws/config`，只有登入網址、帳號與角色名稱，沒有金鑰）：

```ini
[sso-session naver]
sso_start_url = https://<Identity Store ID>.awsapps.com/start
sso_region = ap-northeast-1
sso_registration_scopes = sso:account:access

[profile naver-readonly]
sso_session = naver
sso_account_id = <帳號>
sso_role_name = NaverReadOnlyVerifier
region = ap-northeast-1
output = json
```

使用方式：

```bash
# 登入（會開瀏覽器）；登入過期時再執行一次
aws sso login --profile naver-readonly

# 之後的查詢都指定這個 profile
aws sts get-caller-identity --profile naver-readonly
```

修改權限：帳戶擁有者以 Identity Center 的管理身分（過渡期間是 `naver-root`）執行 `aws sso-admin put-inline-policy-to-permission-set` 換掉政策，再執行 `aws sso-admin provision-permission-set` 把新政策套用到帳戶；改之前同樣先用政策模擬器確認，並把差異給使用者看。撤銷：刪除帳戶指派（`delete-account-assignment`）與權限集（`delete-permission-set`），帳戶裡的 `AWSReservedSSO_NaverReadOnlyVerifier_*` 角色會一併移除。

## CI／CD 與一致性檢查

### workflow 一覽

| workflow | 何時執行 | 做什麼 | AWS 權限 |
| --- | --- | --- | --- |
| Backend CI（`backend-ci.yml`） | `pull_request` 與 `push` 到 `main` 監聽同一組路徑：`apps/backend/**`、`contracts/job/**`（兩個後端共用的任務案例，與三邊共用的文章網址案例 `blog_urls.json`）、`infra/photo-resources.yaml` 與它的兩個參數檔（正式與測試）、`infra/contract/shared/**` 或根套件（`infra/contract/*.go`、`go.mod`、`go.sum`）、workflow 本身（`backend-ci.yml`）、cfn-lint 的 action（`.github/actions/setup-cfn-lint/**`）、Dev Container 的 `.devcontainer/Dockerfile`（它的 uv 映像必須和 `apps/backend/Dockerfile` 的相同，由 Python 單元測試檢查）變動；photo-storage 與 API Gateway 的模板與參數檔不在其中，由 Platform CI 檢查 | Ruff 檢查（唯讀，有問題就失敗，不分觸發方式；來自本 repo 的 PR 另由 `lint-autofix` job 套用安全修正，再檢查通過才以 GitHub App 的安裝 token 推回（推回的 commit 會觸發 CI）、修不掉就不推回並失敗；和 Backend Go CI、Web CI、Infra CI 的修正 job 排隊執行，四邊同時有問題時不會互相讓推送被拒）、以 uv 安裝 `uv.lock` 鎖定的依賴後執行 Python 單元測試、photo-resources 模板的 `cfn-lint` 與 `infra/contract` 的根套件、`shared` 與 `platform` 子套件（`go test -race -count=1 . ./shared ./platform`；`platform` 是跨發版線的檢查，見「一致性檢查」），以及只建置、不推送的 Python 映像（`image`）；同一個 PR 有新的推送時取消舊的 run | 無 |
| Backend CD（`backend-cd.yml`） | Backend CI 成功後（`workflow_run`） | 呼叫可重複使用的 workflow：版號檢查（要部署的版號必須是 `main` 目前宣告的版號）、建置 Python 映像、更新正式的 `prod-photo-resources`（只有這一個 stack）、建立 `backend-v<version>` tag 與 Release；版號已發布時略過並輸出 notice（`main` 宣告的版號沒有 tag 時另有 warning，見「Backend CD」） | 只有 `deploy` job 有 |
| Backend Go CI（`backend-go-ci.yml`） | `apps/backend-go/**`（含版號檔 `VERSION`）、`contracts/job/**`（兩個後端共用的任務案例，與三邊共用的文章網址案例 `blog_urls.json`）、`infra/ai-parser.yaml`、`infra/photo-resources.yaml` 與 `infra/platform/api-gateway.yaml`（Go 的一致性測試會讀取它們）、AI 解析器參數檔（測試與正式）、`infra/contract/**`，或 workflow 本身（`backend-go-ci.yml`）變動 | Go 格式（唯讀的 `format` job，不符就失敗，不分觸發方式；來自本 repo 的 PR 另由 `format-autofix` job 以 `gofmt -w` 修正、以 `gofmt -l` 確認沒有剩餘後，才以 GitHub App 的安裝 token 推回（推回的 commit 會觸發 CI；順序和 Backend CI 的 `lint-autofix` 相同，確認失敗就不推回並失敗），不必等測試通過；和 Backend CI、Web CI、Infra CI 的修正 job 排隊執行，四邊同時有問題時不會互相讓推送被拒）、`go vet` 與測試（`test` job）、`infra/contract` 的根套件、`aiparser` 與 `platform` 子套件（`go test -race -count=1 . ./aiparser ./platform`；`platform` 是跨發版線的檢查，見「一致性檢查」），以及只建置、不推送的 Go 映像（`image`）；同一個 PR 有新的推送時取消舊的 run | 無 |
| Backend Go CD（`backend-go-cd.yml`） | Backend Go CI 成功後（`workflow_run`） | 呼叫同一個可重複使用的 workflow：版號檢查、建置 Go 映像、更新正式的 `prod-ai-parser`、建立 `backend-go-v<version>` tag 與 Release；版號已發布時略過並輸出 notice | 只有 `deploy` job 有 |
| Platform CI（`platform-ci.yml`） | `pull_request` 與 `push` 到 `main` 監聽同一組十二個路徑：`infra/platform/**`（含版號檔 `VERSION` 與三份模板）、兩個 API Gateway 參數檔（`infra/params/prod-api-gateway.json`、`infra/params/test-api-gateway.json`）、兩個 photo-storage 參數檔（`infra/params/prod-photo-storage.json`、`infra/params/test-photo-storage.json`）、網站主機的正式參數檔（`infra/params/prod-web-hosting.json`）、`infra/contract/platform/**`、根套件（`infra/contract/*.go`、`go.mod`、`go.sum`）、workflow 本身（`platform-ci.yml`）、cfn-lint 的 action（`.github/actions/setup-cfn-lint/**`）；也可以手動執行 | `Platform Template Lint`（以 `cfn-lint` 檢查 `infra/platform/*.yaml`，含 API Gateway、photo-storage 與網站主機三份模板；版號見 `.github/actions/setup-cfn-lint/action.yml`）與 `Platform Contract Tests`（`infra/contract` 的根套件與 `platform` 子套件，`go test -race -count=1 . ./platform`）；只讀取、不部署，沒有自動修正 job；同一個 PR 有新的推送時取消舊的 run（push 與手動執行不會被取消） | 無 |
| Platform CD（`platform-cd.yml`） | Platform CI 成功後（`workflow_run`） | 呼叫同一個可重複使用的 workflow：版號檢查、依序更新正式的 `prod-photo-storage`、`prod-api-gateway` 與 `prod-web-hosting`（沒有映像，不建置也不推送；前面的 stack 更新失敗時不更新後面的，也不發版）、建立 `platform-v<version>` tag 與 Release（標題「Platform v<version>」）；版號已發布時略過並輸出 notice（`main` 宣告的版號沒有 tag 時另有 warning，見「Backend CD」） | 只有 `deploy` job 有 |
| 可重複使用的部署 workflow（`deploy-component.yml`） | 只能被 Backend CD、Backend Go CD 與 Platform CD 以 `workflow_call` 呼叫，不會被任何事件直接觸發 | `build` 與 `deploy` 兩個 job 的全部步驟，`release` job 只呼叫 `release-component.yml`（發版的步驟在那裡）；元件的設定（版號檔、tag 前綴、stack 清單等）都由呼叫端以輸入傳入；映像的三個輸入（Dockerfile、建置目錄、repository）選填，三個都填或都不填（Platform CD 一個都不填）；模板只能放在 `infra/<檔名>.yaml` 或 `infra/platform/<檔名>.yaml`（與 `STACK_PATTERN` 一致）；新增其他子目錄時，要先改 `STACK_PATTERN`，以及 `infra/contract/workflows` 裡負責檢查它的測試（`stackLinePattern` 與 `TestDeployComponentWorkflowStackTemplatePath`） | 只有 `deploy` job 有 |
| 可重複使用的發版 workflow（`release-component.yml`） | 只能以 `workflow_call` 呼叫，有兩個呼叫端：`deploy-component.yml` 的 `release` job（Backend CD、Backend Go CD 與 Platform CD 的第三層），以及 Web CD 的 `release` job（第二層）；不會被任何事件直接觸發 | `release` job 的全部步驟：先檢查呼叫端傳入的輸入（`component_name`、`tag`、`tag_prefix`、`version`、`version_format`、`deploy_content_paths`、`deploy_run_attempt`；`version_format` 只能是 `pyproject`、`plain-text` 或 `package-json`，最後一種是 Web 讀 `apps/web/package.json` 用的），格式不合格就在動到任何 tag 之前失敗；再整理自上一個 tag 以來的 commit、用 LKAIKit 的 lkai 撰寫 Release Notes，在建立 tag 之前比對部署內容和 `main` 最新的內容，最後建立 tag 與 GitHub Release；來源條件與 `deploy-component.yml` 的四個條件相同 | 無（只有 `contents: write`） |
| Infra CI（`infra-ci.yml`） | `infra/**`、`.github/workflows/**` 或 `.github/actions/setup-cfn-lint/**` 變動 | 全部模板的 `cfn-lint`（`infra/*.yaml` 與 `infra/platform/*.yaml`，版號見 `.github/actions/setup-cfn-lint/action.yml`）、全部 workflow 的 `actionlint`；`format`（`Infra Format Check`）以唯讀方式檢查 `infra/contract` 整個模組的 `gofmt`，不符就失敗，不分觸發方式；來自本 repo 的 PR 另由 `format-autofix`（`Auto-fix infra gofmt (PR only)`）以 `gofmt -w` 修正 `infra/contract` 底下的 Go 檔，再以 GitHub App 的安裝 token 推回（commit 訊息是 `style(infra): 自動修正程式碼格式 (gofmt)`，推回的 commit 會觸發 CI；順序與 Backend CI 的 `lint-autofix` 相同，確認失敗就不推回並失敗）；`contract-tests`（`Infra Contract Tests`）執行 `go vet ./...`，以及整個 `infra/contract` 模組（根套件與 `shared`、`platform`、`aiparser`、`account`、`workflows` 所有子套件）的 `go test -race -count=1 ./...`（只檢查、不部署）；同一個 PR 有新的推送時取消舊的 run（push 與手動執行不會被取消） | 無 |
| Deploy Test（`deploy-test.yml`） | 只能手動觸發（`workflow_dispatch`） | 建置 Go 與 Python 映像、確認四個測試 stack 都存在，再依序更新它們（`test-photo-storage` 以 `infra/platform/photo-storage.yaml` 部署，`test-api-gateway` 以 `infra/platform/api-gateway.yaml` 部署） | 只有 `deploy` job 有 |
| Web CI（`web-ci.yml`） | `push` 到 `main` 與 `pull_request`（目標 `main`）：`apps/web/**`、`contracts/job/**`（網址檢查的單元測試會讀 `contracts/job/blog_urls.json`；`contracts/job` 不在 Web 的部署內容裡，只改它時，Web 的版號已有 tag 的話，Web CD 依版號關卡略過、不部署網站）或 `.github/workflows/web-ci.yml` 變動；也可以手動執行（`workflow_dispatch`） | 安裝依賴後依序做型別檢查（`pnpm exec tsc -b`）、測試、建置與 Prettier 格式檢查（`pnpm format:check`），都在 `build-and-test` job（顯示名稱 `Build, Test & Format`），檢查的是觸發這次 CI 的 commit（PR 是和 `main` 合併後的暫時 commit）；格式不符時最後一步讓 job 失敗，不分觸發方式；來自本 repo 的 PR 另由 `format-autofix` job（顯示名稱 `Auto-fix Formatting (PR only)`）以 `pnpm format` 修正，再以 GitHub App 的安裝 token 推回（推回的 commit 會觸發 CI；推回前不再執行一次格式檢查，Prettier 遇到語法錯誤會直接失敗、不推回）；和 Backend CI、Backend Go CI、Infra CI 的修正 job 排隊執行；同一個 PR 有新的推送時取消舊的 run（push 與手動執行不會被取消） | 無 |
| Web CD（`web-cd.yml`） | Web CI 成功後（`workflow_run`） | 三個 job 依序執行：`version`（版號關卡：版號已有 tag 就略過；要部署時，版號必須是 `main` 目前宣告的版號，部署內容也不能已被 `main` 較新的 commit 取代）→ `site`（呼叫 `deploy-web.yml`，建置網站並上傳到 S3）→ `release`（呼叫 `release-component.yml`，建立 `web-v<version>` tag 與 Release「Web v<version>」）；`site` 失敗時不建立 tag；版號已發布時 `site` 與 `release` 都略過、網站不更新，並輸出 notice（部署內容在 tag 之後有變更、或 `main` 宣告的版號沒有 tag 時另有 warning，見「Web CD」） | `naver-publish-prod-web`（只由 `site` 呼叫的 `deploy-web.yml` 的 `publish` job 使用） |
| 可重複使用的網站部署 workflow（Deploy Web，`deploy-web.yml`） | 只能被 Web CD 的 `site` job 以 `workflow_call` 呼叫，不會被任何事件直接觸發：push 到 `main` 不會部署，也沒有手動執行的入口 | `build` job 建置 Web CI 驗證過的那個 commit（建置前先確認它位於 `main`），確認結果不含 API Gateway 的網址，再上傳成 artifact；它沒有 AWS 權限，也不使用任何 repo secret。`publish` job 只下載 artifact 並上傳到 S3，不 checkout、不安裝套件。兩個 job 的第一步都確認版號關卡是同一次執行做的判斷（輸入 `version_run_attempt`），只重跑失敗的 job 時會失敗、不建置也不部署（見「Web CD」的「重新部署」） | `naver-publish-prod-web`（只有 `publish` job，宣告 `environment: production`） |

沒有任何 CD 以 `workflow_run` 監聽 Infra CI，所以它的結果不會觸發部署。

**發版是三層巢狀呼叫**：Backend CD、Backend Go CD 與 Platform CD 呼叫 `deploy-component.yml`，它的 `release` job 再呼叫 `release-component.yml`（`backend-cd.yml` → `deploy-component.yml` → `release-component.yml`）。因此 Actions 畫面上，發版的 job 名稱多了一層，例如「backend / release / Release Notes & GitHub Release」：第一段是 Backend CD 的呼叫 job（`backend`），中間的 `release` 是 `deploy-component.yml` 裡呼叫 `release-component.yml` 的那一層，最後一段是 `release-component.yml` 裡實際執行的 job。這只是名稱多了一層，重跑與手動補發的做法見「Backend CD」的「失敗時」（沒有 tag 時選「Re-run all jobs」，tag 已存在只缺 Release 時選「Re-run failed jobs」）。注意重跑會沿用原本那次執行的 workflow 檔（巢狀呼叫的 `./.github/workflows/...` 也取自同一個 commit）：release 因暫時性的原因失敗（網路、LKAIKit 暫時不可用）可以照「失敗時」重跑；因 workflow 本身的接線錯誤失敗（例如漏傳 secret、輸入名稱打錯）時，把修正合併到 `main` 之後重跑舊的 run 仍會用錯誤的接線，要讓含修正的 commit 觸發新的 run（下一次 bump），或等問題修正後處理（見「失敗時」）。

**Web CD 只有兩層巢狀**：Web 沒有 stack 與映像，不經過 `deploy-component.yml`，Web CD 的兩個呼叫 job 各自直接呼叫一個共用 workflow：`site` job 呼叫 `deploy-web.yml`（建置並部署網站），`release` job 呼叫 `release-component.yml`（建立 tag 與 Release），也就是 `web-cd.yml` → `deploy-web.yml` 與 `web-cd.yml` → `release-component.yml`。Actions 畫面上的 job 名稱同樣多一層，例如「site / Build website」、「site / Publish website to S3」與「release / Release Notes & GitHub Release」：前一段是 Web CD 的呼叫 job，後一段是被呼叫的 workflow 裡實際執行的 job。重跑沿用原本那次執行的 workflow 檔這件事，對 Web CD 也一樣；Web CD 沒有 tag 時重跑一律選「Re-run all jobs」，tag 已存在只缺 Release 時先選「Re-run failed jobs」（見「Web CD」的「重新部署」）。

**目前不建議把這幾個 CI 的 job 設成必要檢查**：Backend CI、Backend Go CI、Platform CI、Web CI 與 Infra CI 都有 paths 過濾。GitHub 只有在 job 被 job 層級的 `if` 略過時才把它當成成功（顯示為 skipped）；整個 workflow 因 paths 過濾沒有觸發時，它的檢查會一直停在 Pending，要求這些檢查通過的 PR 無法合併，例如把 Backend CI 的 job 設成必要檢查後，只改 Web 的 PR 就會一直等不到結果。之後改成不受 paths 過濾影響的設計（另開 change 處理）時再設必要檢查，屆時只要列檢查 job，不必列四個修正 job（見下一段）。必要檢查只看 job 名稱、不分 workflow，所以 Infra CI 的兩個 job 名稱刻意加上 infra，才不會和 Backend Go CI 的同名 job 分不出來。

**格式有問題時檢查 job 一律失敗，PR 上看到紅燈時先等自動修正**：Backend CI 的 `Lint & Format Check`（`lint`）、Backend Go CI 的 `Format Check`（`format`）、Infra CI 的 `Infra Format Check`（`format`）與 Web CI 的 `Build, Test & Format`（`build-and-test`）發現 Ruff、gofmt 或 Prettier 的問題時都會失敗，不分觸發方式：

- **來自本 repo 的 PR**：檢查 job 失敗之後，同一個 run 的修正 job（`Auto-fix Ruff (PR only)`、`Auto-fix gofmt (PR only)`、`Auto-fix infra gofmt (PR only)`、`Auto-fix Formatting (PR only)`）接著執行，把修正推回 PR 分支；推回的 commit 觸發新的 run，新的 run 通過後 PR 就恢復正常，不必手動處理。修不掉、被取消或設定有問題而沒有推回時，檢查 job 的失敗會留在 PR 上，要自己在本機修正。
- **push 到 `main`、手動執行與 fork 的 PR**：沒有自動修正，在本機執行格式化指令後重新提交。
- **Web CI 失敗，修正 job 卻沒有推回任何修正**：先把 `main` 合併到 PR 分支。Web CI 檢查的是 PR 和 `main` 合併後的內容，修正 job 只修 PR 分支上的檔案；格式問題在 `main` 那一邊，或 `main` 升級了 Prettier 時，PR 分支上沒有東西可修。
- 檢查 job 因為其他原因失敗（例如 Web 的測試沒過、安裝工具失敗），或整個 run 被新的推送取消時，修正 job 不會執行。沒有要修的東西時，修正 job 顯示為略過（skipped）。

**修正 job 以 GitHub App 推回，推回的 commit 會觸發 CI**：四個修正 job（Backend CI 的 `lint-autofix`、Backend Go CI、Web CI 與 Infra CI 的 `format-autofix`）都以 GitHub App 的安裝 token 推回修正。Infra CI 的修正只改 `infra/contract` 底下的 Go 檔，不動模板、參數檔與 workflow 檔（App 沒有 Workflows 權限，所以不能推 workflow 檔的變更）。四份 CI 的 `GITHUB_TOKEN`（GitHub 替每次 workflow 執行自動發出的存取憑證）都只能讀取，沒有任何 job 能用它寫入（Web 的修正 job 另有 `packages: read`，用來安裝 `@leoho0722` 的套件）。不用 `GITHUB_TOKEN` 推回的原因：GitHub 不會為它推送的 commit 建立任何 workflow run，修正成功後 PR 最新的 commit 上沒有任何檢查結果；設了必要檢查之後，PR 會停在「等待檢查回報」，合併不了。以 App 的 token 推回則和一般推送一樣，會觸發 PR 上所有 workflow，在新的 commit 上重新檢查；這次沒有東西要修時，修正 job 顯示為略過（skipped）。修正 commit 的作者是 App 的 bot（`<app-slug>[bot]`），PR 的時間軸上看得出是 App 推回的。修不掉問題的時候修正 job 不會推回（Web 是 Prettier 遇到語法錯誤時），失敗結果留在 PR 最新的 commit 上。

**推回之前會確認改動的範圍**（步驟 `Verify only expected files changed`）：修正 commit 推回之前沒有人審查，所以每個修正 job 只推回預期的檔案，而且只推回已經在版控裡的檔案。整個 repo 只要有其他改動（範圍以外的檔案、新增或刪除的檔案），job 就失敗並列出那些檔案，什麼都不推回：

| 修正 job | 會推回的檔案 |
| --- | --- |
| Backend CI 的 `lint-autofix` | `apps/backend` 底下的 `*.py` |
| Backend Go CI 的 `format-autofix` | `apps/backend-go` 底下的 `*.go` |
| Infra CI 的 `format-autofix` | `infra/contract` 底下的 `*.go` |
| Web CI 的 `format-autofix` | `apps/web/src` 底下的檔案 |

看到這個步驟失敗時，在本機執行同一個格式化指令，確認多出來的改動從哪裡來（例如安裝工具改寫了 lockfile，或格式化指令的範圍變大）。刻意要擴大範圍時，workflow 的步驟、`openspec/specs/delivery-pipelines` 的範圍表與看守測試要一起改。

四個修正 job 共用 job 層級的 concurrency group `autofix-pr-<PR 編號>`（`cancel-in-progress: false`，排隊時不取消執行中的修正 job），推到同一個 PR 分支時一個接一個排隊執行：後執行的那個 checkout 時已經包含前一個的修正，推送不會因為遠端已有新 commit 而被拒。限制是 GitHub 同一個 group 預設只保留一個等待中的 job：四個修正 job 同時有東西要修時，第三、第四個排進來會把前一個等待中的取消（它在舊的 commit 上顯示為已取消）。被取消的那個修正能不能補上，要看執行中的那個修正 job 有沒有推回：有推回的話，推回的 commit 會觸發新的 run，由新的 run 重新判斷還有沒有東西要修，被取消的那個就補上了；執行中的那個沒有推回的話（後端修不掉、推回前確認失敗，`infra/contract` 的 gofmt 修不掉，Web 的 `pnpm format` 遇到語法錯誤，或設定檢查、產生 App token 失敗），不會有新的 run，被取消的那個沒有人補，它所屬 workflow 的檢查 job（Backend CI 的 `lint`、Backend Go CI 與 Infra CI 的 `format`、Web CI 的 `build-and-test`）仍是失敗，並留下一個顯示為已取消（cancelled）的修正 job。

**維運者看到已取消的修正 job 時怎麼處理**：先看同一個 PR 上其他修正 job 有沒有推回。有推回的話，會由新的 run 補上，不用處理；它失敗、沒有推回的話，把那個問題修好再推送即可（推送會觸發新的 run，重新判斷所有格式問題），或到 GitHub 的 Actions 頁面，對被取消的那個 run 選「Re-run all jobs」重新執行（修正 job 的 checkout 取的是 PR 分支最新的內容，重新執行時會處理當下的格式問題）。

**Backend CI 的 `push` 與 `pull_request` 監聽同一組路徑**：兩個事件的路徑清單完全相同（元素與順序都一樣），包含 `apps/backend/**`、`contracts/job/**`（兩個後端共用的任務案例，與三邊共用的文章網址案例 `blog_urls.json`）、`infra/photo-resources.yaml` 與它的兩個參數檔（`prod-photo-resources.json`、`test-photo-resources.json`）、`infra/contract` 的 photo-resources 模板一致性檢查（`shared` 子套件的 `infra/contract/shared/**`，與它依賴的根套件 `infra/contract/*.go`、`go.mod`、`go.sum`），workflow 本身（`.github/workflows/backend-ci.yml`）與 cfn-lint 的 action（`.github/actions/setup-cfn-lint/**`，升級 cfn-lint 的 PR 也會觸發這條 CI），以及 Dev Container 的 `.devcontainer/Dockerfile`（它的 uv 映像必須和 `apps/backend/Dockerfile` 的逐字相同，由 `apps/backend/tests/test_build_config_dockerfile.py` 檢查，只升級 Dev Container 的 uv 也要跑這項檢查）。`infra/ai-parser.yaml` 與它的參數檔、photo-storage 與 API Gateway 的模板與各自的兩個參數檔則兩邊都不觸發（前者改由 Backend Go CI 觸發，由 Backend Go CD 部署；後者改由 Platform CI 觸發，由 Platform CD 部署）。photo-storage 與兩個後端模板之間的介面，由兩邊各自的一致性測試檢查（見「一致性檢查」）：多讓後端 CI 監聽 photo-storage，對部署把關沒有幫助，還會讓只改 bucket 的 PR 多跑兩條後端 CI。合併到 `main` 之後，Backend CI 成功會接著觸發 Backend CD，由 CD 依版號決定：`backend-v<version>` tag 還不存在就部署，已經存在就略過並輸出 notice，列出沒有部署的變更。所以只改一致性檢查、測試環境參數檔或 CI 檔的合併不必 bump 版號：Backend CI 照常執行，Backend CD 略過並輸出 notice。`infra/contract/workflows` 的 `TestBackendCITriggerPaths` 檢查兩個事件的路徑必須完全相同，而且恰好等於預期的清單。

**只改 `contracts/job/` 的 PR**：`contracts/job/`（`cases.json`、`operations.json` 與 `blog_urls.json`，說明見 [`contracts/job/README.md`](../contracts/job/README.md)）放的是共用的測試資料：任務案例，以及任務服務寫入操作的請求與回應範例，由 Python 與 Go 後端共用；文章網址案例 `blog_urls.json` 由 Python 後端、Go 後端與 Web 三邊共用，三邊的測試都讀它。Backend CI、Backend Go CI 與 Web CI 都監聽這個資料夾。這種 PR 合併後，三個 CI 都會執行，接著 Backend CD、Backend Go CD 與 Web CD 也會執行。三個元件目前的版號都已發布（對應的 tag 已存在）時，三個 CD 都略過、不部署：Web CD 略過時網站不更新，`contracts/job` 本來就不在 Web 的部署內容裡，所以不必 bump Web 的版號；如果之前已經 bump 但還沒發布的版號，CD 會照常部署那個版號。

**Platform CI 也一樣，`push` 與 `pull_request` 監聽同一組十二個路徑**（元素與順序都一樣）：`infra/platform/**`（含版號檔 `VERSION` 與三份模板）、`infra/params/prod-api-gateway.json`、`infra/params/test-api-gateway.json`、`infra/params/prod-photo-storage.json`、`infra/params/test-photo-storage.json`、`infra/params/prod-web-hosting.json`、`infra/contract/platform/**`、根套件（`infra/contract/*.go`、`infra/contract/go.mod`、`infra/contract/go.sum`），以及 workflow 本身（`.github/workflows/platform-ci.yml`）與 cfn-lint 的 action（`.github/actions/setup-cfn-lint/**`）；`TestPlatformCITriggerPaths` 檢查兩個事件相同而且恰好等於預期的清單。API Gateway 與 photo-storage 的四個參數檔都要觸發：參數檔和模板一起部署（測試環境的參數檔由 Deploy Test 與本機部署使用），參數的變更要先經過 `cfn-lint` 與一致性檢查。Platform CI 只讀取、不部署，也沒有自動修正 job（`infra/contract` 的 gofmt 由 Infra CI 檢查，並在 PR 上自動修正），所以上面四個修正 job 的說明不適用於它。合併到 `main` 之後，Platform CI 成功會接著觸發 Platform CD，由 CD 依 `infra/platform/VERSION` 決定部署還是略過（見「Platform CI 與 Platform CD」）：只改測試環境參數檔或 CI 檔的合併不必 bump 平台版號，Platform CD 略過並輸出 notice。

### GitHub App 與 repo 設定

修正 job 用的 GitHub App 與 repo 設定如下，由維運者在 GitHub 網頁上建立與設定；私鑰只存在 repo 的 secret，不會出現在任何檔案裡：

- **App**：名稱是 `naverblog-image-downloader-autofix`。權限只有 Repository permissions 的 Contents: Read and write（Metadata: Read-only 是 GitHub 強制附帶的唯讀權限），其他都不給；Webhook 不啟用（它不需要接收任何事件）；只安裝到這個 repo（Only select repositories）。不用個人 token（Personal Access Token）的原因：它綁定個人帳號，帳號的權限一變動就失效，而且會過期，過期後修正悄悄推不回去；App 不屬於任何人的帳號，私鑰也不會自動過期。
- **repo 的設定**：放在 repo 的 Settings → Secrets and variables → Actions，一共兩項。Variables 分頁的變數 `AUTOFIX_APP_CLIENT_ID`，值是 App 的 Client ID（App 設定頁上看得到，不是機密，所以放變數）；Secrets 分頁的 secret `AUTOFIX_APP_PRIVATE_KEY`，值是 App 的私鑰（`.pem` 檔的全文）。這兩項是 repo 層級的設定（不是 environment 層級），四份 CI 的修正 job 共用。可以用 `gh` 確認名稱都在：

  ```bash
  # 應該各有 AUTOFIX_APP_CLIENT_ID（變數）與 AUTOFIX_APP_PRIVATE_KEY（secret）；secret 只列名稱，不會顯示內容
  gh variable list
  gh secret list
  ```

- **缺少設定時**：修正 job 的第一步（`Check GitHub App settings`）會檢查，變數或 secret 缺少時，以 `::error::` 說明要設定什麼並讓 job 失敗，不會悄悄退回 `GITHUB_TOKEN`（退回的話，推回的 commit 不會觸發 CI，又不容易察覺）。修正 job 只在檢查發現問題時才執行，所以缺少設定時，沒有格式問題的 PR 看不到這個失敗。
- **fork 的 PR**：GitHub 不把 secret 交給 fork 的 PR，修正 job 不會執行，只由檢查 job 回報失敗。
- **token 的範圍**：修正 job 每次執行時才產生 token，只要求 contents 寫入、只涵蓋這個 repo，job 結束時自動撤銷。產生 token 的 `actions/create-github-app-token` 以 commit SHA 固定（它拿得到私鑰，tag 可以被移動，SHA 不會）。只有修正 job 能引用私鑰：四份 CI 各只有一個修正 job 讀得到 `AUTOFIX_APP_PRIVATE_KEY`，由 `infra/contract/workflows` 的看守測試確認（App token 步驟的輸入、權限與固定方式也由這些測試檢查）。
- **輪替私鑰**（懷疑私鑰外洩，或定期更換時）：
  1. 在 App 設定頁的 Private keys 區塊按 Generate a private key，下載新的 `.pem`。App 可以同時有多把私鑰，所以先加新的、確認後再刪舊的，修正不會中斷。
  2. 把新私鑰的全文更新到 secret `AUTOFIX_APP_PRIVATE_KEY`（repo 的 Settings → Secrets and variables → Actions → Secrets）。
  3. 確認修正 job 正常：例如開一個測試用的 PR、故意放一個格式不符的檔案，看修正 job 成功推回、推回的 commit 也有觸發 CI。
  4. 確認後回到 App 設定頁刪除舊的私鑰（刪除後立刻失效），並刪掉本機下載的 `.pem`。

### CD 只部署 main 上由 push 觸發的 commit

Backend CD、Backend Go CD、Platform CD 與 Web CD 以 `workflow_run` 接在 CI 之後。`workflow_run` 的分支條件比對的是「觸發端 workflow 執行的分支」，fork 的 PR 從名為 `main` 的分支發出時也符合，所以光靠分支條件擋不住。因此每個 CD 的**每個 job**（Backend CD、Backend Go CD 與 Platform CD 的呼叫 job，以及它們呼叫的可重複使用 workflow 的 `build`、`deploy`、`release`；Web CD 的 `version`、`site`、`release`，加上它們呼叫的 `deploy-web.yml` 的 `build`、`publish`，以及 `release-component.yml` 的 `release`）都要同時滿足：

- CI 的結論是成功；
- 觸發事件是 `push`（不是 `pull_request`）；
- 觸發端的 repository 是本 repo（不是 fork）；
- 觸發端的分支是 `main`。

checkout `head_sha` 之後，還要用 `git merge-base --is-ancestor` 確認該 commit 是 `origin/main` 的祖先；取不到 `origin/main` 或不符合時 job 失敗，不會放行。`infra/contract/workflows` 的測試檢查每個 job 都帶這些條件與確認步驟。

### Backend CD：用 CloudFormation 部署正式環境

Backend CD 的檔案（`backend-cd.yml`）只剩觸發條件、來源條件、workflow 層級的權限與 `concurrency`，以及一個傳入 Python 元件設定的呼叫 job；`build` 與 `deploy` 兩個 job 的步驟都在可重複使用的 workflow `deploy-component.yml`，發版的 `release` job 再呼叫 `release-component.yml`（Backend Go CD 與 Platform CD 也走同一條鏈，見下面兩節）。**Backend CD 只更新 `prod-photo-resources` 一個 stack**：照片 bucket（`prod-photo-storage`）與 API Gateway 由 Platform CD 部署，改它們不必 bump 後端版號，也不會觸發 Backend CD。選可重複使用的 workflow 而不是本地 composite action 的原因：被呼叫的 workflow 來自呼叫端的 commit，而呼叫端以 `workflow_run` 觸發時，那是 `main` 的最新 commit，所以部署步驟一律來自 `main`，不是被部署的那個 commit；composite action 則從 `deploy` job checkout 的目錄載入，等於執行被部署版本的程式。呼叫端授予被呼叫 workflow 各 job 需要的最大權限（`contents: write`、`id-token: write`），被呼叫的 workflow 再逐 job 縮小。**區域與帳號 ID 的來源**見「參數與設定值的來源」：區域由呼叫端以輸入傳入，帳號 ID 由呼叫端以同名運算式指名傳入（`required: true`），宣告 `environment: production` 的 `deploy` job 拿到的是 `production` environment 的值。以下說明以 Python 元件的設定為例。

workflow 層級權限是 `{}`（什麼都沒有），`concurrency` 設在呼叫端的 workflow 層級、不取消進行中的部署（取消到一半的 CloudFormation 更新風險比等待更高）。只有符合來源條件的 run（與下方三個 job 的 `if` 完全相同）才放進共用的 `backend-cd` group；不合格的 run（fork 從自己的 `main` 分支發的 PR、手動觸發的 Backend CI、`main` 上失敗的 Backend CI）同樣會觸發這個 workflow，三個 job 都會被略過，但 `concurrency` 在 job 的 `if` 判斷之前就生效，所以它們改以 `run_id` 各自放進獨立的 group（`backend-cd-skipped-<run_id>`），不會取代等待中的合法部署，外部人士開 fork PR 也無法藉此取消正式部署。可重複使用的 workflow 自己不設 `concurrency`，避免兩邊的 group 互相卡死。合格的 run 在同一個 group 裡同一時間只有一個執行中與一個等待中，較新的等待 run 會取代較舊的。**排隊順序取決於 Backend CI 跑完的先後，不是 commit 的先後**，所以被取代或排在後面的 run，部署的不一定是較新的 commit；因此 `build` 與 `deploy` 都會比對「這次要部署的版號」與「`main` 目前宣告的版號」，不相等就失敗，不會把正式環境換回較舊的版本（見下方失敗時的處理）。三個 job，權限逐層縮小：

1. **build**（只有 `contents: read`，沒有任何 AWS 權限）：checkout `head_sha`（不保存憑證）並由 `Verify commit is on main` 取得一次 `main` 確認 commit 位於 `main`；讀取 `apps/backend/pyproject.toml` 的版號後，版號步驟以一次 `git fetch` 同時取得 `main` 與所有 tag 並記下 `main` 的 commit SHA（`main_sha`），作為這個 job 版號檢查與內容檢查共同依據的唯一一次取得，先檢查 `backend-v<version>` tag：已存在就略過，輸出 notice、逐一註明 `apps/backend`、`infra/photo-resources.yaml` 與 `infra/params/prod-photo-resources.json`（共三個路徑，不含測試環境參數檔）自該 tag 以來有沒有變更，不建置、不比對 `main` 的版號，`deploy` 與 `release` 也被略過；略過時另外讀 `origin/main` 宣告的版號（就是同一個快照，不再 fetch），那個版號沒有 tag（或讀不到）就輸出 warning（見下方「較新版號的 CD run 若被取消」）；tag 不存在才從記下的 `main_sha` 讀出 `main` 的版號，兩者不相等就失敗（不推送映像、不更新 stack），接著內容步驟直接用同一個 `main_sha` 比對部署內容（不再取得 `main`），確保版號與部署內容對同一個 commit 判斷；接著建置映像（關閉 provenance 與 SBOM，Lambda 不接受 manifest list）並存成 artifact（保存 1 天）。映像裡的依賴安裝（uv 依 `uv.lock` 安裝）都在 Docker 建置容器內執行。讀版號的三個地方（`build` 的版號步驟、略過時輸出 warning 的步驟、`deploy` 的比對步驟）都以 `sed` 讀取，所以 `pyproject.toml` 的版號必須以雙引號書寫（`version = "X.Y.Z"`，現在就是這個寫法），單引號或寫在 `[project]` 以外的區段都讀不到。
2. **deploy**（`environment: production`、`id-token: write`、`contents: read`，唯一能申請 OIDC token 的 job）：`Verify commit is on main` 先取得一次 `main` 確認 commit 位於 `main`；載入映像後、取得 AWS 憑證之前，版號步驟重新取得一次 `main` 並記下它的 commit SHA（`main_sha`），作為這個 job 版號檢查與內容檢查共同依據的唯一一次取得，從這個快照再比對一次版號（縮小 `build` 到部署之間 `main` 又前進的時間窗；這個 job 不執行任何語言環境，所以和 `build` 一樣以 `sed` 讀 `[project]` 區段的 `version`），不相等就失敗，不推送映像也不更新任何 stack；接著內容步驟直接用同一個 `main_sha` 再比對一次部署內容（不再取得 `main`），不同就失敗；取得 AWS 憑證之後、登入 ECR 之前，先以 `describe-stacks` 確認要更新的每個 stack 都已經存在（步驟 `Check production stacks exist`，見「失敗時」）；通過後以標籤 `<version>-<commit 前 12 碼>` 推送到正式 ECR（同一個標籤已存在時沿用它的 digest，代表同一個 commit 重跑）；再以映像 digest、參數檔、`CAPABILITY_NAMED_IAM` 與正式執行角色更新 `prod-photo-resources`（只有這一個 stack），帶 `--no-fail-on-empty-changeset`。**這個 job 不執行套件安裝，也不執行該 commit 的腳本**（checkout 只為了取得模板與參數檔）；其中的 `docker` 指令只允許 `load`、`image inspect`、`tag`、`push`（`login` 若出現也可以），不能執行或建立容器（`run`、`exec`、`create`、`compose`），由 `infra/contract/workflows` 的測試檢查。
3. **release**（只有 `contents: write`，呼叫 `release-component.yml`，步驟在那裡）：`prod-photo-resources` 更新成功才執行；在已部署的那個 commit 上建立 tag 與 Release，Release notes 涵蓋 `apps/backend`、`infra/photo-resources.yaml` 與它的兩個參數檔（正式與測試）的變動，共四個路徑。

失敗時：

- CloudFormation 更新開始後失敗會自動回滾，CD 失敗且不建立 tag。
- **`Check production stacks exist` 失敗時**：這次沒有推送映像、沒有更新任何 stack，也不建立 tag。原因是 stack 不存在、只有還沒執行的變更集（狀態 `REVIEW_IN_PROGRESS`），或讀不到狀態（沒有權限、連線失敗），錯誤訊息會寫出是哪個 stack。先擋下來的理由：`aws cloudformation deploy` 遇到不存在的 stack 會直接建立一個新的，例如空的 bucket，或網址不同的 API。stack 真的不見了時，照「重新匯入正式資源」在本機接回，從來沒有建立過的 `prod-ai-parser` 照「首次建立 `prod-ai-parser`」建立；只是讀不到狀態時，排除原因就好。之後在同一個 run 選「Re-run failed jobs」重跑。三條發版線（Backend CD、Backend Go CD、Platform CD）都有這個檢查。
- **更新失敗時，重試或提交修正之前，先確認 stack 狀態**：以 `naver-readonly` 執行 `AWS_PROFILE=naver-readonly aws cloudformation describe-stacks --stack-name prod-photo-resources --region ap-northeast-1 --query 'Stacks[0].StackStatus' --output text`。失敗發生在更新開始之前（例如取得憑證或建立變更集時），stack 沒有被改動，會維持原本的穩定狀態：更新過的是 `UPDATE_COMPLETE`，建立或匯入後沒更新過的是 `CREATE_COMPLETE` 或 `IMPORT_COMPLETE`；更新開始後失敗會回滾到 `UPDATE_ROLLBACK_COMPLETE`（已回到更新前的狀態）。`CREATE_COMPLETE`、`UPDATE_COMPLETE`、`UPDATE_ROLLBACK_COMPLETE`、`IMPORT_COMPLETE`、`IMPORT_ROLLBACK_COMPLETE` 都可以再更新（`ROLLBACK_COMPLETE` 是建立失敗、不能更新）；`UPDATE_ROLLBACK_IN_PROGRESS`（或其他 `_IN_PROGRESS`）要等它結束，再看一次；`UPDATE_ROLLBACK_FAILED` 代表回滾也失敗，要先以 `AWS_PROFILE=naver-readonly aws cloudformation describe-stack-events --stack-name prod-photo-resources --region ap-northeast-1` 找出失敗事件（`UPDATE_FAILED` 或 `UPDATE_ROLLBACK_FAILED`）的原因並排除，再以暫時啟用的 `naver-prod-deployer` 執行 `AWS_PROFILE=naver-prod-deployer aws cloudformation continue-update-rollback --stack-name prod-photo-resources --region ap-northeast-1 --role-arn arn:aws:iam::<帳號 ID>:role/naver-cfn-exec-prod` 繼續回滾（`--role-arn` 要用 CD 相同的 `naver-cfn-exec-prod`，之後的操作都會沿用它；不要加 `--resources-to-skip`，跳過的資源會被標成 `UPDATE_COMPLETE`，與模板不一致）。確認狀態是上面列出可以再更新的狀態之一（處理過回滾失敗的話會是 `UPDATE_ROLLBACK_COMPLETE`）且正式 API 可用之後，才依失敗原因重跑或提交修正。
- `deploy` 失敗時，確認狀態是上面列出可以再更新的狀態之一後，若距離這個 run 的 `build` 完成不到 1 天，在 GitHub 的 run 頁面選「Re-run failed jobs」即可重試：映像標籤已存在而沿用 digest。超過 1 天（映像 artifact 只保留 1 天，見 `deploy-component.yml` 的 `retention-days`），或重跑時在下載映像的步驟失敗，先確認這個候選版本仍是要部署的版本（`main` 宣告的版號沒有變），再選「Re-run all jobs」重新建置並產生 artifact；平台線（Platform CD）沒有映像，不受映像 artifact 保存期限的限制。
- **更新成功但 `release` 失敗而沒有 tag 時**：在這個 run 頁面選「**Re-run all jobs**」。只重跑 release（選「Re-run failed jobs」）在沒有 tag 時會被 `Refuse a re-run of only the release` 直接拒絕（在撰寫 Release Notes 之前失敗），release 不再自行從 git 歷史推斷哪個 commit 最後部署了這個版號。**2026-12-20 之前觸發的 run 一律不要重跑**（四條發版線都一樣）：重跑沿用當時的 workflow，沒有這個拒絕步驟，tag 可能建在目前沒有部署的 commit 上。它們的版號都已經有 tag，或已被較新的版號取代，沒有需要補的（2026-12-23 核對）；過了 2027-01-19，這些 run 都超過 30 天的重跑期限，這幾句就可以刪掉。選「Re-run all jobs」會重新跑過版號與部署內容的關卡：通過時，對同一個 commit 會沿用 ECR 既有的映像 digest、CloudFormation 變更集為空，並在同一次執行裡建立 tag 與 Release；若 `main` 已改用新的版號，版號關卡會失敗，舊版號不會有 tag 與 Release，這是預期的結果，不要自行補 tag。失敗步驟是 `Verify deployed content still matches main before release` 時先看錯誤訊息：說明部署內容和 `main` 目前的內容不同時不要重跑，照下面「部署內容和 `main` 不同時失敗」處理；說明無法取得 `main`、讀不到 `main` 的版號或無法比對時，排除原因後同樣選「Re-run all jobs」重新判斷。

  **步驟拒絕建立 tag 時**：不要自行補 tag。先到 Actions 頁面看這條發版線還有沒有排隊中或執行中的 CD run，以及 `main` 上還沒跑完的 CI：有的話等它們結束，較新的修正會由它們部署並建立這個版號的 tag。都結束了仍沒有這個版號的 tag 時，bump 版號再合併：新版號的 run 會部署 `main` 目前的內容並建立新版號的 tag（Platform CD 會依序更新每個 stack，讓它們回到同一個 commit 的內容），舊版號不會有 tag 與 Release，和「版號不是 `main` 目前宣告的版號時失敗」那項的結果相同。

  **tag 已存在、只缺 Release 時**（例如 `Create release` 推送 tag 之後建立 Release 失敗）：在這個 run 頁面選「**Re-run failed jobs**」。`Check existing release tag` 排在拒絕只重跑之前，會確認遠端 tag 指向這次部署的 commit 且 Release 不存在（HTTP 404），接著略過拒絕判斷與內容比對，由 `Create release for existing tag` 以 `--verify-tag` 自動補建 Release，不移動也不重建 tag（這種情況不要選「Re-run all jobs」，重跑全部會在部署關卡看到 tag 已存在而略過，補不回 Release）。如果 `Check existing release tag` 因讀不到遠端 tag 而失敗，排除原因後先以 `git ls-remote` 確認 tag 是否存在（tag 已存在時選「Re-run failed jobs」，tag 不存在時改選「Re-run all jobs」）；如果是在已確認 tag 指向這次部署 commit 之後查詢 Release 失敗，排除原因後選「Re-run failed jobs」重新檢查。若超過初次執行 30 天已無法在 Actions 重跑，才改在本機執行 `gh release create <tag> --verify-tag --title "<元件> v<版號>" --generate-notes` 手動補建 Release（`--verify-tag` 讓遠端沒有這個 tag 時直接失敗，避免打錯版號時從預設分支建立新的 tag；元件是 `Backend`、`Backend Go` 或 `Platform`，和自動建立的 Release 標題相同；`--generate-notes` 由 GitHub 產生內容，不是 LKAIKit 撰寫的 Release Notes），不要移動或重建 tag。維持「不要自行補 tag」的規則。
- 同一個版號、不同 commit 的部署（例如第一次部署失敗、修正後沒有 bump 版號）會推送新標籤與新映像，不會沿用修正前的映像。
- **photo-resources 模板或它的正式參數檔的變更和程式變更一樣，要 bump 後端版號才會部署**；`infra/ai-parser.yaml` 與 `infra/params/prod-ai-parser.json` 由 Backend Go CD 部署（要 bump `apps/backend-go/VERSION`），photo-storage、API Gateway 與網站主機的模板與它們的正式參數檔由 Platform CD 部署（要 bump `infra/platform/VERSION`；測試參數檔由 Deploy Test 與本機部署使用），它們的變更都不觸發 Backend CD，也不部署 Python 的正式 stack。沒有 bump 時 Backend CD 不會失敗，而是略過並輸出 notice，逐一註明三個路徑（`apps/backend`、`infra/photo-resources.yaml`、`infra/params/prod-photo-resources.json`）自 `backend-v<version>` tag 以來有沒有變更；看到某個路徑「有 N 個 commit 的變更」，代表它的變更還沒部署，要 bump 版號才會套用。只改測試環境參數檔或 photo-resources 模板一致性檢查（`infra/contract/shared/**` 與根套件 `infra/contract/*.go`、`go.mod`、`go.sum`）的合併，也會觸發 Backend CI 與 Backend CD，CD 只是略過（`infra/contract` 的其他子套件，例如 `platform`、`workflows`、`account`、`aiparser`，不觸發 Backend CI）；測試環境參數檔不列在 notice 裡，因為 Backend CD 不部署它們（要經 Deploy Test 或本機部署才會套用到測試環境）。
- **版號不是 `main` 目前宣告的版號時失敗**（這個比對只在 `backend-v<version>` tag 不存在、要部署時進行；tag 已存在就略過，不比對）：例如先後合併 `1.6.2` 與 `1.6.3` 兩個 commit，若 `1.6.3` 的 Backend CI 先跑完並完成部署，`1.6.2` 的 run 之後才輪到時會在版號檢查失敗，不會把正式環境換回 `1.6.2`。這時什麼都不用做；`1.6.2` 的變更已包含在 `1.6.3` 的 commit 裡，但不會有 `backend-v1.6.2` 的 tag 與 Release。
- **部署內容和 `main` 不同時失敗（版號還沒有 tag、沿用同一個版號修正時）**：部署內容是這次會被部署出去的檔案，也就是每個 stack 的模板與正式參數檔，加上呼叫端以 `image_source_paths` 傳入的映像原始碼；測試、文件與合約測試不算。**每個 stack 的參數檔與模板由 stack 名稱固定決定，Dockerfile 固定是建置目錄底下的 `Dockerfile`**：`deploy-component.yml` 的 `Validate inputs` 要求參數檔是 `infra/params/<stack 名稱>.json`、模板檔名是 stack 名稱去掉 `prod-` 再加 `.yaml`（只能放在 `infra/` 或 `infra/platform/`，兩個目錄不能有同名模板），有映像時 `dockerfile_path` 必須是 `<build_context>/Dockerfile`；呼叫端改選其他既有檔案會在建置之前失敗，不會逃過部署內容的比對。在 `build` 與 `deploy` 兩個關卡裡，版號步驟是版號檢查與內容檢查共同依據的唯一一次取得 `main`，記下它的 commit SHA（`main_sha`），兩步都對同一個 commit 判斷，內容步驟不再取得 `main`（`Verify commit is on main` 另外取得一次 `main`，只用來確認 commit 位於 `main`；兩步之間 `main` 若改用新版號，內容步驟仍對同一個快照比對，不會誤報成同一個版號已有較新的部署內容，AWS 線的新版號由 `deploy` job 的版號步驟擋下）。例如 A 把版號 bump 成 `2.1.8`，A 的 CD 還沒部署完就合併了沿用 `2.1.8` 的修正 B，A 的 run 會在三個地方之一失敗，log 都有一行 error，接著逐行列出和 `main` 不同的檔案：
  - build job 的 `Verify deployed content matches main`，或 deploy job 取得 AWS 憑證之前的 `Verify deployed content still matches main`（兩者各自對同一個 job 的版號步驟記下的 `main_sha` 比對，不另外 fetch）：這個 run 不推送映像、不更新 stack，也不建立 tag 與 Release。
  - `release-component.yml` 的 release job 建立 tag 之前的 `Verify deployed content still matches main before release`（B 在 A 更新 stack 或撰寫 Release Notes 時才合併）：正式環境已經是 A 的內容，但不建立 tag 與 Release。B 的 run 接著會部署 B 的內容並建立 tag。不要重跑 A 的 run，重跑同樣會失敗。這個步驟先比對版號：release 最後一次取得的 `main` 宣告了不同的版號（例如 B 把版號升到下一版）時不會失敗，照常建立 A 的版號的 tag 與 Release，較新的版號由 B 的 run 部署。

  看到這種失敗時，確認 B 的修正已經部署：這個版號的 tag 與 Release 存在，而且 tag 所在的 commit 包含 B（`git merge-base --is-ancestor <B 的 commit> <tag>` 成立）。tag 不一定指向 `main` 最新的 commit：B 之後只改文件或其他元件的 commit 不會觸發這條線的 CD。還沒有 tag 時，到 Actions 頁面找這條線版號相同、包含 B 的 CD run（通常是 B 自己的 run），它被取消或失敗時重跑它。不這樣檢查的話，A 的 run 會把被 B 取代的舊內容部署出去並建立 tag，B 的 run 之後看到版號已有 tag 就略過，正式環境會停在舊內容。

  **仍有一個很短的時間窗**：B 在 A 的 release job 最後一次比對之後、tag 推上去之前才合併（只有建立 tag 與 Release 的時間），A 照常建立 tag，B 的 run 之後會略過，並以下面「部署內容和已發布的不同」的 warning 列出 B 改的檔案。這時要再 bump 版號才會部署 B 的內容；不要重跑 B 的 run，重跑仍會因 tag 已存在而略過。
- **較新版號的 CD run 若被取消，要重跑它**：兩個 run 排隊時，若較舊版號的 run 取代了較新版號的等待 run，較新版號的 run 會被取消，而較舊版號的 run 又會因版號不符而失敗（它的 tag 已存在時則是略過），結果沒有任何 run 部署 `main` 目前宣告的版號。到 GitHub Actions 找到被取消的那個 run（版號是 `main` 目前宣告的那個），選「Re-run all jobs」即可。略過的 run 結果是綠色，這種情況不會有紅色的 run 提醒，所以**合併 bump 版號的 PR 之後，確認 `main` 宣告的版號有對應的 `backend-v` tag 與 Release**（Backend Go CD 看 `backend-go-v`，Platform CD 看 `platform-v`）；沒有的話，就是部署它的 run 被取消了，照上面的方式重跑。這個手動檢查不能因為有了下面的 warning 而省略。
- **略過的 run 可能帶 warning**：三個 CD 共用的部署 workflow 在「版號已發布而略過」時多做一件事（步驟 `Warn if main's version is unreleased`）：讀 `origin/main` 宣告的版號，那個版號沒有對應的 tag（或讀不到版號檔）就輸出 warning，出現在這個綠色 run 的註記（Annotations）裡，run 仍然是成功。warning 只是提醒，**有已知的誤報**：沒有 bump 的 commit 與 bump 版號的 commit 先後合併時，前者的 CD 略過的那一刻，後者的 CI 可能還在執行、還沒有任何 CD run；較新版號的部署 run 在 group 裡等待時也一樣。所以看到 warning 時依序判斷：
  1. `main` 最新 commit 的 CI 還在執行，或有正在執行、等待中的 CD run：先等它們跑完，再確認 `main` 宣告的版號有沒有對應的 tag。
  2. 都沒有（CI 已經結束，也沒有執行中或等待中的 CD run）而 tag 還是沒有：到 Actions 頁面找版號是 `main` 目前宣告的那個、被取消或失敗的 CD run，重跑它。
- **略過的 run 若部署內容和已發布的不同，會輸出另一個 warning**（步驟 `Warn if deployed content changed since the release tag`）：版號已有 tag 而略過時，比對這次 commit 和 tag 所在 commit 的部署內容。tag 所在 commit 比這次的 commit 舊而內容不同時，輸出一行 warning，寫出 tag 名稱、不同的檔案數，並註明要再 bump 版號才會部署，接著逐行列出檔案；run 仍然是成功。tag 建在比這次 commit 新的 commit 上（同版號的較新 commit 已經先部署，例如較舊的 commit 的 run 排在後面才執行，或重跑了較舊的 run）時，tag 已經包含這次的內容，只輸出一行一般文字，不輸出 warning。兩個 commit 分岔或找不到 tag 時，輸出「無法比對」的 warning。這代表版號已有 tag 之後，任何部署內容的修正都要再 bump 版號才會部署。只改測試、文件或合約測試時，部署內容和 tag 相同，不會出現這個 warning。
- **`image_source_paths` 要和 Dockerfile、`.dockerignore` 一起維護**：Backend CD 傳入 `apps/backend/Dockerfile`、`apps/backend/.dockerignore`、`apps/backend/Dockerfile.dockerignore`、`apps/backend/pyproject.toml`、`apps/backend/uv.lock`、`apps/backend/src`：`.dockerignore` 放行、Dockerfile 實際複製的檔案，加上 `.dockerignore` 與 `Dockerfile.dockerignore`（Docker 在建置目錄同時存在 `.dockerignore` 與 `<Dockerfile 名稱>.dockerignore` 時，會優先讀取後者，所以兩者都會改變進入映像的檔案；目前 repo 沒有 `apps/backend/Dockerfile.dockerignore`，合約測試對這個由 Docker 決定名稱的檔案例外允許不存在，`git diff` 平常不受影響，日後新增它就會立刻被當成部署內容的差異）。改 Dockerfile 或 `.dockerignore` 時，要一起改 `backend-cd.yml` 的 `image_source_paths` 與合約測試 `infra/contract/workflows` 裡的對照表。漏掉時只會退回只比對版號的行為：漏列的檔案改了，不會被當成部署內容的差異。
- 重跑舊的 run 會因為 tag 已存在而略過、不部署任何東西，所以**不能當成回復方式**。

### Backend Go CD：部署正式的 Go AI 解析器

Backend Go CD（`backend-go-cd.yml`）接在 Backend Go CI 之後（`workflow_run`），更新正式的 `prod-ai-parser`。它和 Backend CD 呼叫同一個可重複使用的 workflow，所以 `build`、`deploy`、`release` 三個 job 的步驟與保護都一樣（見上一節：四個來源條件、`origin/main` 祖先確認、版號必須等於 `main` 宣告的版號、`deploy` 取得憑證前再比對一次、更新前確認 stack 已經存在、`deploy` 的 `docker` 指令白名單、`release` 保留 checkout 憑證）；兩者的差別只在傳入的設定：

| 設定 | Backend CD（Python） | Backend Go CD |
| --- | --- | --- |
| 版號檔 | `apps/backend/pyproject.toml` 的 `[project].version`（`uv.lock` 也記錄同一個版號，以 `uv version --bump` 修改才會兩邊一起更新） | `apps/backend-go/VERSION`（純文字，第一行就是版號，第一個發布的版本是 `1.0.1`） |
| tag 與 Release | `backend-v<version>`、標題「Backend v<version>」 | `backend-go-v<version>`、標題「Backend Go v<version>」 |
| 映像 | `apps/backend/Dockerfile` → 正式 Python repository（`naver-blog-image-downloader-lambda`） | `apps/backend-go/Dockerfile` → 正式 Go repository（`prod-go-agent-photo-parser`） |
| 映像標籤 | `<version>-<commit 前 12 碼>` | 相同 |
| 更新的 stack | 只有 `prod-photo-resources`（參數檔 `infra/params/prod-photo-resources.json`，接收 `PythonImageUri`） | 只有 `prod-ai-parser`（參數檔 `infra/params/prod-ai-parser.json`，接收 `GoImageUri`） |
| 版號已發布（tag 已存在） | 略過，輸出 notice，不比對 `main` 的版號（`main` 宣告的版號沒有 tag 時另有 warning） | 略過，輸出 notice，不比對 `main` 的版號（見下；同樣可能有 warning） |
| Release Notes 涵蓋的路徑 | `apps/backend`、`infra/photo-resources.yaml` 與它的兩個參數檔（共四個路徑） | `apps/backend-go`、`infra/ai-parser.yaml` 與 `infra/params/prod-ai-parser.json` |
| 略過時 notice 列出的路徑 | `apps/backend`、`infra/photo-resources.yaml` 與 `infra/params/prod-photo-resources.json`（不含測試環境參數檔） | `apps/backend-go`、`infra/ai-parser.yaml` 與 `infra/params/prod-ai-parser.json` |
| `concurrency` group | `backend-cd`（不合格的 run 是 `backend-cd-skipped-<run_id>`） | `backend-go-cd`（不合格的 run 是 `backend-go-cd-skipped-<run_id>`），與 Backend CD、Platform CD 各自序列化、互不等待 |

重點：

- **版號已發布時略過，不是失敗**：Backend Go CI 的觸發路徑涵蓋 Go 程式、AI 解析器模板、正式參數檔，以及 `infra/photo-resources.yaml` 與 `infra/platform/api-gateway.yaml`（Go 的一致性測試會讀取它們），只改它們卻沒有 bump `apps/backend-go/VERSION` 的合併也會讓 Backend Go CD 跑起來。這時它不建置、不推送映像、不更新 stack，只在 log 輸出 notice，逐一註明自上一個 `backend-go-v*` tag 以來，Go 程式（`apps/backend-go`）、AI 解析器模板（`infra/ai-parser.yaml`）與正式參數檔（`infra/params/prod-ai-parser.json`）各自有沒有變更，每個路徑一行，讀 notice 就分得出是哪個路徑有變更。**看到某個路徑「有 N 個 commit 的變更」的 notice，代表那個路徑的程式、模板或正式參數檔改了但還沒部署，要 bump `apps/backend-go/VERSION` 才會套用**；三個路徑都沒有變更就是單純的略過。（Backend Go CD 先檢查 tag：tag 已存在就略過，不比對 `main` 的版號，所以沒有 bump 版號的 commit 不會因為 `main` 剛好有人 bump 了版號而失敗，仍然輸出略過的 notice；tag 不存在才是要部署，這時版號必須等於 `main` 宣告的版號，不相等時失敗。）
- **更新 `prod-ai-parser` 時沿用 Anthropic secret 的 ARN**：參數檔只有 `Environment`，`deploy` 只補上 `GoImageUri`（`<repository>@<digest>`），`AnthropicSecretArn` 不傳，沿用 stack 上的現值（依據見「受保護值」）。`prod-ai-parser` 不存在時，Backend Go CD 在推送映像之前就失敗，不會嘗試建立它（缺少 `AnthropicSecretArn`，建立也不會成功），要先依「首次建立 `prod-ai-parser`」在本機建立。
- **更新失敗不發版**：CloudFormation 更新開始後失敗會自動回滾，Backend Go CD 失敗，不建立 `backend-go-v<version>` tag 與 Release。重試或提交修正之前，先依「Backend CD」的「失敗時」確認 stack 狀態（stack 名稱換成 `prod-ai-parser`，判讀與 `continue-update-rollback` 的做法都相同）。`deploy` 失敗時，「Re-run failed jobs」可以重試：同一個 commit 的映像標籤已在 ECR，沿用它的 digest（距離 `build` 完成超過 1 天時映像 artifact 已過期，改用「Re-run all jobs」，見「Backend CD」的「失敗時」）。更新成功但 `release` 失敗而沒有 tag 時，改選「Re-run all jobs」；tag 已存在、只缺 Release 時選「Re-run failed jobs」自動補建（超過 30 天才手動補建，見「Backend CD」的「失敗時」）。
- **只更新 `prod-ai-parser`**：Go 映像更新不改函式 ARN，不牽動 `prod-photo-storage`、`prod-photo-resources` 與 `prod-api-gateway`；反過來，Python 發版與平台發版也不會重新部署 Go。
- **要部署（tag 不存在）時，版號必須是 `main` 目前宣告的版號**，處理方式與 Backend CD 相同（較舊版號的 run 失敗不是問題；較新版號的 run 被取消時要重跑它）；tag 已存在而略過時不比對。
- **部署內容的比對與略過時的 warning 和 Backend CD 相同**（見「Backend CD」的「失敗時」）：沿用同一個版號修正時，較舊 commit 的 run 因部署內容和 `main` 不同而失敗，由同一個版號較新的 commit 的 run 部署；版號已有 tag 時，部署內容的修正要再 bump `apps/backend-go/VERSION`。Go 的部署內容是 `prod-ai-parser` 的模板與正式參數檔，加上 `apps/backend-go` 底下除了 `*_test.go`、`testdata` 與 `*.md` 以外的檔案（Go 的 Dockerfile 以 `COPY . .` 複製整個資料夾，但測試與文件不影響建置出來的執行檔）。改 Dockerfile 的複製範圍時，要一起改 `backend-go-cd.yml` 的 `image_source_paths` 與合約測試的對照表。

### Platform CI 與 Platform CD：部署正式的 photo-storage、API Gateway 與網站主機

平台發版線負責三個共用的基礎設施：照片 bucket（模板是 `infra/platform/photo-storage.yaml`）、API Gateway（模板是 `infra/platform/api-gateway.yaml`）與網站主機（模板是 `infra/platform/web-hosting.yaml`，只有正式環境）。版號放在 `infra/platform/VERSION`（純文字，第一行就是版號，第一個版本是 `1.0.0`），tag 是 `platform-v<version>`，Release 標題是「Platform v<version>」。這條線有自己的版號與 CD，所以改 bucket 的設定、API 路由、整合、CORS、節流或 CloudFront 的設定不必 bump 後端版號，只改 Python 或 Go 也不會重新部署平台的 stack。stack 名稱（`prod-photo-storage`、`test-photo-storage`、`prod-api-gateway`、`test-api-gateway`、`prod-web-hosting`）與參數檔（`infra/params/prod-photo-storage.json`、`infra/params/test-photo-storage.json`、`infra/params/prod-api-gateway.json`、`infra/params/test-api-gateway.json`、`infra/params/prod-web-hosting.json`）都在 `infra/` 底下。照片 bucket 原本屬於 Python 的 stack，2026-12-09 搬到 photo-storage，理由見「其他設計決策」的「照片 bucket 放在平台線」。

**Platform CI**（`platform-ci.yml`）只讀取、不部署，沒有自動修正 job（`infra/contract` 的 gofmt 由 Infra CI 檢查，並在 PR 上自動修正）：

- 觸發路徑是 `push` 與 `pull_request` 共用的十二個路徑（清單見上方「workflow 一覽」的 Platform CI 一列）。
- `Platform Template Lint`：用本地 action `.github/actions/setup-cfn-lint` 安裝 cfn-lint，檢查 `infra/platform/*.yaml`（目前是 API Gateway、photo-storage 與網站主機三份模板）。cfn-lint 的版號只寫在 `.github/actions/setup-cfn-lint/action.yml`，Backend CI 與 Infra CI 也用同一個 action，要升級時只改那一個檔案。
- `Platform Contract Tests`：在 `infra/contract` 執行 `go test -race -count=1 . ./platform`，也就是 API Gateway、photo-storage 與網站主機的一致性檢查（見「一致性檢查」），同時執行根套件的共用函式與它們的自測。
- 全部模板的 `cfn-lint` 與 workflow 檢查仍由 Infra CI 負責。

**Platform CD**（`platform-cd.yml`）接在 Platform CI 之後（`workflow_run`），和 Backend CD、Backend Go CD 呼叫同一個可重複使用的 workflow，所以 `build`、`deploy`、`release` 三個 job 的步驟與保護都一樣（四個來源條件、`origin/main` 祖先確認、版號必須等於 `main` 宣告的版號、`deploy` 取得憑證前再比對一次、更新前確認 stack 已經存在、`deploy` 的 `docker` 指令白名單、`release` 保留 checkout 憑證）。差別只在傳入的設定：

| 設定 | Platform CD |
| --- | --- |
| 版號檔 | `infra/platform/VERSION`（純文字，第一行就是版號） |
| tag 與 Release | `platform-v<version>`、標題「Platform v<version>」 |
| 映像 | 沒有：Dockerfile、建置目錄、repository 三個輸入一個都不傳，所以不建置、不載入、不推送映像（`build` job 只做輸入驗證、版號與 tag 的檢查） |
| 更新的 stack | 依序更新三個 stack：`prod-photo-storage`（模板 `infra/platform/photo-storage.yaml`，參數檔 `infra/params/prod-photo-storage.json`）、`prod-api-gateway`（模板 `infra/platform/api-gateway.yaml`，參數檔 `infra/params/prod-api-gateway.json`），最後 `prod-web-hosting`（模板 `infra/platform/web-hosting.yaml`，參數檔 `infra/params/prod-web-hosting.json`；憑證 ARN 不在參數檔裡，沿用 stack 上的現值），三個都沒有接收映像的參數；清單的順序就是更新順序，前面的 stack 更新失敗時不會更新後面的，也不發版；Python 與 Go 的函式 stack 不在這裡更新，各由自己的發版線負責 |
| 版號已發布（tag 已存在） | 略過，輸出 notice，不比對 `main` 的版號；`main` 宣告的版號沒有 tag 時另有 warning（見「Backend CD」） |
| Release Notes 涵蓋的路徑 | 版號檔 `infra/platform/VERSION`、三份模板、photo-storage 與 API Gateway 的正式與測試參數檔（四個），以及網站主機的正式參數檔，共九個檔案 |
| 略過時 notice 列出的路徑 | 三份模板與各自的正式參數檔，共六個檔案：`infra/platform/photo-storage.yaml`、`infra/params/prod-photo-storage.json`、`infra/platform/api-gateway.yaml`、`infra/params/prod-api-gateway.json`、`infra/platform/web-hosting.yaml`、`infra/params/prod-web-hosting.json`（不含測試環境參數檔） |
| `concurrency` group | `platform-cd`（不合格的 run 是 `platform-cd-skipped-<run_id>`），與 Backend CD、Backend Go CD 各自序列化、互不等待 |

重點：

- **版號已發布時略過，不是失敗**：Platform CI 的觸發路徑涵蓋平台模板資料夾、兩個 API Gateway 參數檔、兩個 photo-storage 參數檔與網站主機的正式參數檔，只改它們卻沒有 bump `infra/platform/VERSION` 的合併也會讓 Platform CD 跑起來。這時它不更新 stack，只輸出 notice，逐一註明自上一個 `platform-v*` tag 以來，三份模板與它們的正式參數檔（共六個檔案）各自有沒有變更，每個檔案一行，看得出是哪個 stack 改了。**看到某個檔案「有 N 個 commit 的變更」的 notice，代表那些變更還沒部署，要 bump `infra/platform/VERSION` 才會套用**；測試環境參數檔不列在 notice 裡，因為它由 Deploy Test 或本機部署套用，bump 平台版號也不會部署它。
- **一次 bump 會同時部署三份平台模板**：三個 stack 共用一個版號，所以只為 API Gateway bump 版號，也會把 `photo-storage.yaml` 與 `web-hosting.yaml` 裡還沒發布的變更一起部署出去（背景見「其他設計決策」的「照片 bucket 放在平台線」）。bump 平台版號之前，先看最近一次略過的 Platform CD 的 notice，或用 `git log <最新的 platform-v* tag>..main -- infra/platform infra/params/prod-photo-storage.json infra/params/prod-api-gateway.json infra/params/prod-web-hosting.json` 確認另外兩份模板有沒有未發布的變更，有的話確認那是要一起發布的。
- **只更新 `prod-photo-storage`、`prod-api-gateway` 與 `prod-web-hosting`，而且順序固定**：`prod-photo-resources`（Python）匯入 photo-storage 匯出的 `<環境>-PhotoBucketName`，`prod-api-gateway` 匯入 `prod-GoFunctionArn`、`prod-PackagerFunctionArn` 與 `prod-JobServiceFunctionArn`，匯入不到時更新失敗並回滾（見「stack 之間的介面與建立順序」）。Python 或 Go 換映像不改變函式 ARN，不需要重新部署 API Gateway。`prod-web-hosting` 不匯入也不匯出任何名稱，排在最後是因為它的 `/api/*` 轉到 API Gateway。**這三個 stack 必須已經存在**：任何一個不存在時，Platform CD 在更新之前就失敗，三個都不更新，也不會代為建立（見「Backend CD」的「失敗時」）。`prod-photo-storage` 要以匯入接回，做法見「重新匯入正式資源」的「photo-storage 的匯入」。
- **更新失敗不發版**：CloudFormation 更新開始後失敗會自動回滾，回滾完成（`UPDATE_ROLLBACK_COMPLETE`）時失敗的那個 stack 會回到更新前的狀態，Platform CD 失敗，不建立 tag 與 Release。三個 stack 依序更新：前面的失敗時，後面的完全沒有被更新；排在失敗的 stack 前面的，變更已經生效但沒有 tag（重跑時它們的變更集為空）。下面的指令以 `prod-api-gateway` 為例，失敗的是另外兩個時，把指令裡的 stack 名稱換成它，判讀與 `continue-update-rollback` 的做法都相同；`naver-readonly` 目前讀不到 `prod-web-hosting`，查它的狀態與事件要改用暫時啟用的 `naver-prod-deployer`。**重試或提交修正之前，先確認 stack 狀態**：以 `naver-readonly` 執行 `AWS_PROFILE=naver-readonly aws cloudformation describe-stacks --stack-name prod-api-gateway --region ap-northeast-1 --query 'Stacks[0].StackStatus' --output text`。失敗發生在更新開始之前（例如取得憑證或建立變更集時），stack 沒有被改動，會維持原本的穩定狀態：更新過的是 `UPDATE_COMPLETE`，建立或匯入後沒更新過的是 `CREATE_COMPLETE` 或 `IMPORT_COMPLETE`；更新開始後失敗會回滾到 `UPDATE_ROLLBACK_COMPLETE`（已回到更新前的狀態）。`CREATE_COMPLETE`、`UPDATE_COMPLETE`、`UPDATE_ROLLBACK_COMPLETE`、`IMPORT_COMPLETE`、`IMPORT_ROLLBACK_COMPLETE` 都可以再更新（`ROLLBACK_COMPLETE` 是建立失敗、不能更新）；`UPDATE_ROLLBACK_IN_PROGRESS`（或其他 `_IN_PROGRESS`）要等它結束，再看一次；`UPDATE_ROLLBACK_FAILED` 代表回滾也失敗，要先以 `AWS_PROFILE=naver-readonly aws cloudformation describe-stack-events --stack-name prod-api-gateway --region ap-northeast-1` 找出失敗事件（`UPDATE_FAILED` 或 `UPDATE_ROLLBACK_FAILED`）的原因並排除，再以暫時啟用的 `naver-prod-deployer` 執行 `AWS_PROFILE=naver-prod-deployer aws cloudformation continue-update-rollback --stack-name prod-api-gateway --region ap-northeast-1 --role-arn arn:aws:iam::<帳號 ID>:role/naver-cfn-exec-prod` 繼續回滾（`--role-arn` 要用 CD 相同的 `naver-cfn-exec-prod`，之後的操作都會沿用它；不要加 `--resources-to-skip`，跳過的資源會被標成 `UPDATE_COMPLETE`，與模板不一致）。確認狀態是上面列出可以再更新的狀態之一（處理過回滾失敗的話會是 `UPDATE_ROLLBACK_COMPLETE`）且正式 API 可用之後，才依下面的處理方式重跑或提交修正。處理方式分兩種：
  - **暫時性的失敗**（例如 AWS 或 GitHub 暫時出錯，程式與設定都沒有問題）：`deploy` 失敗時，先確認狀態是上面列出可以再更新的狀態之一，再在原本的 run 頁面選「Re-run failed jobs」重跑（它使用原本的 commit 與 workflow 檔，不含之後的修正）。更新成功但 `release` 失敗而沒有 tag 時，改選「Re-run all jobs」（三個 stack 的變更集都會為空，release 在同一次執行建立 tag 與 Release）；tag 已存在、只缺 Release 時，選「Re-run failed jobs」自動補建 Release（見「Backend CD」的「失敗時」）。
  - **需要新 commit 的修正**：合併後會不會觸發 Platform CI，要看改到的檔案。改到觸發路徑內的檔案（`infra/platform/` 底下的檔案、`infra/params/prod-api-gateway.json`、`infra/params/test-api-gateway.json`、`infra/params/prod-photo-storage.json`、`infra/params/test-photo-storage.json`、`infra/params/prod-web-hosting.json`、`infra/contract/platform/` 底下的檔案、`infra/contract/` 根目錄的 Go 檔與 `go.mod`、`go.sum`、`.github/workflows/platform-ci.yml`）時，合併後會觸發 Platform CI，它成功後接著觸發 Platform CD，版號沒有發布過就會再部署。只改到觸發路徑以外的檔案（例如 `.github/workflows/platform-cd.yml`、`.github/workflows/deploy-component.yml`）時，合併不會觸發 Platform CI，也就不會有 Platform CD。這時要在同一個 PR bump `infra/platform/VERSION`，也就是改成一個還沒有 tag 的新版號（做法見「標準回復」），合併後由新的 Platform CI 觸發 Platform CD，部署修正後的 commit。
- **要部署（tag 不存在）時，版號必須是 `main` 目前宣告的版號**，處理方式與 Backend CD 相同（較舊版號的 run 失敗不是問題；較新版號的 run 被取消時要重跑它）；合併 bump 平台版號的 PR 之後，確認 `main` 宣告的版號有對應的 `platform-v` tag 與 Release。
- **部署內容的比對與略過時的 warning 和 Backend CD 相同**（見「Backend CD」的「失敗時」）：平台線沒有映像，不傳 `image_source_paths`，部署內容只有三個 stack 的模板與正式參數檔（`infra/platform/photo-storage.yaml`、`infra/params/prod-photo-storage.json`、`infra/platform/api-gateway.yaml`、`infra/params/prod-api-gateway.json`、`infra/platform/web-hosting.yaml`、`infra/params/prod-web-hosting.json`）。略過時的 warning 逐行列出不同的檔案，和 notice 一樣看得出是哪份模板有未發布的變更。

### 三條發版線的部署順序

Backend CD（Python）、Backend Go CD 與 Platform CD 各自獨立、可能同時執行，先後不定；同一個 PR 同時 bump 兩個以上的版號時，它們就是同時執行，沒有順序保證。同一次合併若同時改了「提供 export 或被讀取的一方」與「匯入或讀取它的一方」，順序錯了就會失敗，或讓正式環境短暫出錯。規則：**先發提供 export 或讀取資料的一方**。

- 例如 `prod-api-gateway` 以 `Fn::ImportValue` 匯入 `prod-ai-parser` 的 `prod-GoFunctionArn`，所以先有 `prod-ai-parser`，才能建立或更新 API 的 AI 路由；匯入的 export 一旦被匯入就不能改名或移除。
- **照片 bucket 的 export（`<環境>-PhotoBucketName`）**：平台線同時在函式線的上游（`photo-storage` 提供 bucket 名稱，只有 Python 的 `photo-resources` 匯入它）與下游（`api-gateway` 匯入函式的 ARN）。stack 之間的依賴仍是單向：`photo-storage` → `photo-resources` → `api-gateway`（Go 的 `ai-parser` 只匯入 photo-resources 的任務服務 ARN），所以規則一樣是先發提供方：
  - **新增 photo-storage 的 export，而 Python 函式線要開始匯入時，先發平台線**：合併後確認 Platform CD 成功、`platform-v<新版號>` 的 tag 與 Release 已建立（export 已存在），再發 Backend CD。順序錯了，`prod-photo-resources` 的更新會因為匯入不到 export 而失敗並回滾。
  - **移除時順序反過來**：先發 Backend CD 讓 `photo-resources` 停止匯入，確認它的 CD 成功，再發平台線移除 export（export 被匯入時不能移除或改名）。
  - **一次合併同時需要兩個方向時**（例如函式線要改匯入新的 export，同時要移除舊的），拆成「平台 → 函式線 → 平台」三個 PR：先新增新的 export，再讓函式線改匯入，最後移除舊的 export。
  - **export 的「值」要改**（換 bucket、拆成兩個 bucket）不在上面的規則內：export 被匯入時不能修改，而一個 bucket 同時只能屬於一個 stack，所以要重走 2026-12-09 搬移 bucket 時的過渡參數流程：先讓匯入方（現在只有 `photo-resources`）改用參數取得 bucket 名稱，再讓提供方放手（bucket 因刪除政策留在 AWS 上），接著把 bucket 匯入新的 stack 並補上 export，最後讓匯入方改回 `Fn::ImportValue` 並移除過渡用的參數。詳細的步驟與理由見 `openspec/changes/archive/2026-12-09-move-photo-bucket-to-storage-stack/design.md`（實際操作紀錄在同一個資料夾的 `tasks.md`）。
- **Go 呼叫任務服務的操作：Python 要先於 Go**。`prod-ai-parser` 匯入 `prod-photo-resources` 的 `prod-JobServiceFunctionArn`，Go 也呼叫任務服務的內部操作，所以新增操作，或讓操作多接受一種寫法時，先發 Python，確認 Backend CD 成功後再發 Go。要移除操作或舊的寫法時相反：Python 先同時接受新舊兩種，等 Go 改用新的並部署成功，再以另一個 PR 從 Python 移除舊的；否則還在執行的 Go 會被任務服務拒絕，AI 提交會失敗。
- **Python 與 Go 的路由都照這條規則**：路由、整合與 CORS 屬於平台線，處理請求的程式屬於 Python 線或 Go 線。API Gateway 拆成平台線之前，Backend CD 在同一個 run 先更新 `prod-photo-resources`、再更新 `prod-api-gateway`，新增 Python 路由時程式一定先上線；現在不再有這個自動保證：對既有函式新增路由、改整合屬性（payload 格式、逾時）或 CORS 標頭時，匯入的函式 ARN 沒有變，CloudFormation 不會失敗，路由可能比程式先上線（Platform CD 不建置映像，通常會比 Backend CD 先跑完，這是推論，沒有量測）。
  - **新增 Python 路由的做法**：先以一個 PR 加上 handler，並 bump 後端版號（在 `apps/backend` 執行 `uv version --bump minor`，同時更新 `pyproject.toml` 與 `uv.lock`）；合併後確認 Backend CD 成功、`backend-v<新版號>` 的 tag 與 Release 已建立（新程式已經上線）。再以另一個 PR 在 `infra/platform/api-gateway.yaml` 加上路由、整合與呼叫權限，並 bump `infra/platform/VERSION`；合併後確認 Platform CD 成功、`platform-v<新版號>` 的 tag 已建立。Go 的路由一樣，只是第一個 PR bump 的是 `apps/backend-go/VERSION`，確認的是 Backend Go CD。任務服務與打包服務的路由還多一道檢查：模板的路由鍵必須已經在後端的 `_ROUTES` 裡，所以平台 PR 先合併會被合約測試（`route_tables_test.go`）擋下。移除這類路由時，先以平台 PR 拿掉路由並 bump `infra/platform/VERSION`，合併後確認 Platform CD 成功、`platform-v<新版號>` 的 tag 已建立，再以後端 PR 移除對照表的鍵；後端 PR 先合併會被 `test_route_table_template.py` 擋下。兩個比對測試只檢查 main 上的檔案，擋得住合併順序，擋不住部署順序：平台 PR 沒有 bump 版號、或 Platform CD 失敗時，正式環境的 API Gateway 仍有這條路由，這時合併後端 PR，這條路由的每個請求都會回 404「未知的路徑」（只看得到 `http_route_unknown` 紀錄），所以要自己確認平台已部署。
  - **順序錯了的後果**：新增路由時，路由比程式先上線，只是短暫由舊程式回 404；改整合屬性而且需要程式配合時，順序錯的那段時間正式路由會出錯，所以後者更要照順序。
- **回復時順序相反**：先回復用到它的一方，也就是 Web → 平台 → 函式線。例如先回復平台、拿掉 Web 正在呼叫的路由，Web 會得到 API Gateway 的 404。各元件最早能退到哪一版見「回復的下限」。
- 三條線各自序列化、互不等待，所以函式的 stack 與平台的 stack（photo-storage、API Gateway）可以同時更新：換映像不改變函式 ARN，也不改變 bucket 名稱；export 名稱由兩邊各自的測試與 `platform` 的對照測試固定；新增 export 時順序錯了，CloudFormation 會直接失敗，不會改到現有資源。
- S3 任務文件的格式改版時，先發讀取的一方（讓它同時看得懂新舊格式），再發寫入的一方。
- 做法：把變更拆成兩個 PR，先合併提供方、確認它的 CD 成功（tag 與 Release 已建立），再合併匯入方；只有「順序錯了也不會出事」的變更，才可以在同一個 PR 同時 bump 兩邊的版號。
- 已經因順序失敗時：更新已開始的 stack 會自動回滾；先依「Backend CD」的「失敗時」確認 stack 狀態可以再更新（見那裡的判讀；回滾也失敗時照那裡的步驟處理），等提供方部署完成後，再在失敗的 run 選「Re-run failed jobs」（失敗的是 Backend CD 或 Backend Go CD，而且距離 `build` 完成超過 1 天時，改用「Re-run all jobs」，見「Backend CD」的「失敗時」）。
- 目前只以這條規則處理，沒有自動化；出現一次因順序造成的失敗（或正式路由因順序錯誤而出錯）之後，再考慮自動化。

### 改模板的 PR：演練與預覽

改 `infra/` 模板的 PR，合併前在測試環境用分支的模板演練，再預覽正式 stack 的變更清單。只改程式、沒有改模板時，以 Deploy Test 部署分支演練就夠了。

**在測試環境演練**。Deploy Test 的模板一律取自 `main`，用它部署分支不會套用分支的模板，所以模板要從本機更新：

1. PR 也改了程式時，先以 Deploy Test 部署分支，建置並推送它的映像（這時模板仍取自 `main`）。
2. 執行 `gh workflow disable deploy-test.yml` 暫停 Deploy Test，避免演練到一半被 `main` 的模板蓋掉。
3. 以 `naver-test-deployer` 在本機用分支上的模板與 `infra/params/<測試 stack 名稱>.json` 建立測試 stack 的變更清單，說明後執行。映像參數沿用剛部署的值；受保護的值不傳，沿用 stack 上的現值（做法見「本機部署測試環境」的「之後的更新」）。
4. 對測試 API 跑通一篇一般任務、一篇 AI 任務與一次打包，再加上這次改動影響到的情境。確認相關函式的日誌群組沒有錯誤、`Task timed out` 與 `AccessDenied`，任務服務的日誌群組沒有 `job_result_failed`。
5. 合併後執行 `gh workflow enable deploy-test.yml` 恢復 Deploy Test，再以 Deploy Test 部署 `main`。

演練紀錄寫進 PR 或 change 的 `tasks.md` 時，帳號 ID、API ID、ARN 與預先簽名網址一律遮蔽。

**預覽正式 stack 的變更清單**。確定「只改了預期的資源」才合併。預覽的內容必須是 CI 已通過的那個 commit，不是工作目錄裡的檔案：工作目錄可能有還沒提交、還沒通過 CI 的改動，預覽的清單就和之後部署的內容對不上。

1. 確認這個 PR 的 CI 全部通過（`gh pr checks <PR 編號>`）。下面的指令會在同一次查詢再確認一次，檢查沒有全部通過時不會取得 commit；它只看得到已經出現的檢查，剛推新 commit 時，先等這個 PR 該跑的 workflow 都出現在 `gh pr checks` 而且跑完，再執行指令。PR 分支要已包含最新的 `main`：`pull_request` 觸發的 CI 測的是 PR 合併進 `main` 的結果，分支已包含 `main` 時，head commit 的內容才等於那個結果。預覽之後、合併之前，`main` 又合併了別的 PR，或 PR 又有新的 commit 時，重做一次。
2. 經擁有者同意後，暫時啟用 `naver-prod-deployer`（見「本機操作身分」）。
3. 執行下面的指令：以 head commit 建立乾淨的 worktree（`--detach`，不建立也不移動分支），從裡面取模板與正式參數檔，建立一份**不執行**的變更集。把印出的 commit 記進 PR 說明或 change 的 `tasks.md`，之後才對得上「預覽的是哪一版」。
4. 逐項向擁有者說明變更集後刪除它，停用 `naver-prod-deployer` 並確認金鑰狀態是 `Inactive`，最後才合併。合併時帶上預覽的 commit：`gh pr merge <PR 編號> --squash --match-head-commit <預覽的 commit>`，PR 在預覽之後有新的 commit 時會拒絕合併。

| `STACK_NAME` | `TEMPLATE_PATH` | `IMAGE_PARAMETER` |
| --- | --- | --- |
| `prod-photo-resources` | `infra/photo-resources.yaml` | `PythonImageUri` |
| `prod-ai-parser`（`AnthropicSecretArn` 不傳，沿用 stack 上的現值） | `infra/ai-parser.yaml` | `GoImageUri` |
| `prod-api-gateway` | `infra/platform/api-gateway.yaml` | 空字串（沒有映像） |
| `prod-photo-storage` | `infra/platform/photo-storage.yaml` | 空字串（沒有映像） |
| `prod-web-hosting`（`CertificateArn` 不傳，沿用 stack 上的現值） | `infra/platform/web-hosting.yaml` | 空字串（沒有映像） |

```bash
export AWS_PROFILE=naver-prod-deployer
export AWS_REGION=ap-northeast-1

# 一次查詢同時取得 PR 的 head commit（完整 SHA）與它的檢查結果；全部通過才會有值，
# 避免「看 CI」和「取得 commit」之間，有人或自動修正 job 又推了新的 commit
PREVIEW_COMMIT="$(gh pr view <PR 編號> --json headRefOid,statusCheckRollup --jq '
  if (.statusCheckRollup | length) > 0
    and all(.statusCheckRollup[]; (.conclusion // .state) as $result | $result == "SUCCESS" or $result == "SKIPPED" or $result == "NEUTRAL")
  then .headRefOid else empty end')"
# 要預覽的 stack，對照上表填寫
STACK_NAME=prod-photo-resources
TEMPLATE_PATH=infra/photo-resources.yaml
IMAGE_PARAMETER=PythonImageUri
# 留空就沿用正式函式目前的映像；想在清單裡一起看到映像的變更，才填和現值不同的映像位址（帶 digest）
PREVIEW_IMAGE_URI=""

(
  set -euo pipefail
  WORK_DIR="$(mktemp -d)"
  PREVIEW_DIR="$WORK_DIR/preview"
  # 成功或失敗都先移除 worktree，再刪掉整個暫存目錄
  trap 'git worktree remove --force "$PREVIEW_DIR" 2>/dev/null || true; rm -rf "$WORK_DIR"; git worktree prune' EXIT

  git fetch --quiet origin
  # 先確認本機有這個 commit：不在本機時 merge-base 也會失敗，訊息會誤報成「沒有包含 main」
  git cat-file -e "${PREVIEW_COMMIT:?沒有取得 commit：PR 的檢查還沒全部通過，先執行 gh pr checks 查看}^{commit}" 2>/dev/null \
    || { echo "本機沒有 commit ${PREVIEW_COMMIT}：fork 的 PR 先執行 git fetch origin pull/<PR 編號>/head" >&2; exit 1; }
  git merge-base --is-ancestor origin/main "$PREVIEW_COMMIT" \
    || { echo "PR 分支還沒包含最新的 main：先把 main 合併進 PR 分支（或 rebase），等 CI 重跑通過再預覽" >&2; exit 1; }

  git worktree add --detach "$PREVIEW_DIR" "$PREVIEW_COMMIT"
  echo "預覽的 commit：$(git -C "$PREVIEW_DIR" rev-parse HEAD)"

  AWS_ACCOUNT_ID="$(aws sts get-caller-identity --query Account --output text)"
  PROD_EXEC_ROLE_ARN="arn:aws:iam::${AWS_ACCOUNT_ID}:role/naver-cfn-exec-prod"

  cp "$PREVIEW_DIR/infra/params/${STACK_NAME}.json" "$WORK_DIR/base.params.json"
  if [ -n "$IMAGE_PARAMETER" ]; then
    # 沒有指定映像時，沿用正式函式目前使用的映像（帶 digest），映像的更新才不會混進變更清單
    if [ -z "$PREVIEW_IMAGE_URI" ]; then
      PREVIEW_IMAGE_URI="$(aws cloudformation describe-stacks --stack-name "$STACK_NAME" \
        --query "Stacks[0].Parameters[?ParameterKey=='${IMAGE_PARAMETER}'].ParameterValue | [0]" --output text)"
    fi
    jq --arg key "$IMAGE_PARAMETER" --arg image "$PREVIEW_IMAGE_URI" \
      '. + [{ParameterKey: $key, ParameterValue: $image}]' \
      "$WORK_DIR/base.params.json" > "$WORK_DIR/preview.params.json"
  else
    cp "$WORK_DIR/base.params.json" "$WORK_DIR/preview.params.json"
  fi

  # 只建立變更集，不執行（--no-execute-changeset）
  aws cloudformation deploy --stack-name "$STACK_NAME" \
    --template-file "$PREVIEW_DIR/$TEMPLATE_PATH" \
    --parameter-overrides "file://$WORK_DIR/preview.params.json" \
    --capabilities CAPABILITY_NAMED_IAM --role-arn "$PROD_EXEC_ROLE_ARN" \
    --no-execute-changeset
)

# 逐項檢視（輸出會顯示變更集的 ARN）；說明完畢後刪除
aws cloudformation describe-change-set --change-set-name <變更集 ARN> \
  --query 'Changes[].ResourceChange.[Action,LogicalResourceId,ResourceType,Replacement]' --output table
aws cloudformation delete-change-set --change-set-name <變更集 ARN>
```

讀變更清單時要知道：

- 出現預期以外的資源，或 `Replacement` 欄出現不在預期內的 `True` 或 `Conditional` 時，不要合併，先找出原因。改 `AWS::Lambda::Permission` 的 `FunctionName` 是預期會取代的例子（見「要分多個 PR 上線的變更」的「改一條路由接到的函式」）。
- `PREVIEW_IMAGE_URI` 留空時沿用目前的映像，所以清單不會有映像的變更。合併後實際部署時，同一個模板裡每支函式的映像也會是 Modify。想在預覽時一起看到，把 `PREVIEW_IMAGE_URI` 填成和現值不同的映像位址（帶 digest，例如演練時 Deploy Test 建置的）；變更集不執行，不會真的換掉正式的映像。
- 變更集只列資源，不列輸出：新增或移除 export，要在部署之後以 `describe-stacks`（看 Outputs）與 `list-exports` 確認。
- Platform CD 每次都更新 `prod-photo-storage`、`prod-api-gateway` 與 `prod-web-hosting` 三個 stack，只為其中一個 bump 平台版號之前，也要確認另外兩份模板沒有不該一起發布的變更（見「Platform CI 與 Platform CD」的「一次 bump 會同時部署三份平台模板」）。

### 要分多個 PR 上線的變更

下面幾種變更放進同一個 PR 會讓正式環境短暫出錯，或讓部署失敗。每個 PR 都要等前一個正式部署並確認之後才合併；回復時順序相反，先 revert 後面的 PR，再 revert 前面的（只 revert 前面的，舊程式會在已經收回權限的角色上執行而失敗）。

- **收回函式的權限或環境變數**：先部署不再使用它的程式，再以另一個 PR 從模板收回。同一次 stack 更新裡，函式的程式與角色的權限不保證同時生效，部署當下還在執行的舊程式也仍需要舊的權限。第一個 PR 部署完成後，至少等過那支函式的逾時（照片函式與打包服務函式 120 秒、任務服務函式 10 秒、Go 函式 360 秒）才合併第二個 PR。排隊中的非同步事件由執行當下的程式處理，不必等。正式環境的程式已經不用這個權限時，一個 PR 就夠。
- **把一種背景工作交給另一支函式**：第一個 PR 讓新的函式處理、把事件改派給它，原本的函式仍保留這種 worker 與需要的權限，用來處理部署當下已經排給它的事件；第二個 PR 才讓原本的函式不再處理，並收回權限。從第一個 PR 的 CD 部署完成起，要等滿原本那支函式的事件最長保留時間（見「非同步呼叫設定」）才合併第二個 PR。太早合併，排隊中的事件會被忽略，只印 `worker_event_ignored`，對應的任務或打包停在 `processing`，到期限才變成失敗。沒有等滿就合併時，事後這樣確認：
  - 列出 `created_at`（UTC 的 Unix 秒數）介於「第二次部署完成的時間減最長保留時間」與「第一次部署完成的時間」之間的任務或打包文件，確認沒有停在 `processing` 或逾時失敗的。範圍用時間算，不要用日期算：往前推可能跨過午夜。
  - 在原本那支函式的日誌群組以 Logs Insights 查 `filter event = "worker_event_ignored"`。

  第一個 PR 部署後又 revert 時也有同樣的損失：已經排給新函式的事件，revert 之後沒有程式處理，對應的任務或打包停在 `processing` 到期限為止，使用者要重新送出。
- **移除 export**：先讓每個匯入方停止匯入並部署成功，再移除 export。CloudFormation 不允許移除仍被匯入的 export，順序錯了，更新會失敗並回滾。合併前先確認兩個環境都沒有匯入方。`naver-readonly` 沒有 `cloudformation:ListImports` 權限（2026-12-19 實測回 `AccessDenied`），所以兩個環境的做法不同：測試環境直接查；正式環境讀每個 stack 目前部署的模板，export 的名稱只能出現在註解與提供方自己的輸出，不能出現在 `Fn::ImportValue`（`-B2` 一起印出前兩行，`Fn::ImportValue:` 和名稱寫在不同行時也看得到）。

  ```bash
  # export 名稱去掉環境前綴，例如 PackagerFunctionArn
  EXPORT_NAME=<export 名稱>

  # 測試環境：沒有匯入方時回「is not imported by any stack」
  AWS_PROFILE=naver-test-deployer aws cloudformation list-imports --export-name "test-${EXPORT_NAME}" --region ap-northeast-1

  # 正式環境：搜尋每個還沒刪除的 stack（任何狀態）目前部署的模板
  for stack in $(AWS_PROFILE=naver-readonly aws cloudformation list-stacks --region ap-northeast-1 \
      --query 'StackSummaries[?StackStatus!=`DELETE_COMPLETE`].StackName' --output text); do
    echo "== $stack"
    AWS_PROFILE=naver-readonly aws cloudformation get-template --stack-name "$stack" --region ap-northeast-1 \
      --query TemplateBody --output text | grep -n -B2 "$EXPORT_NAME"
  done
  ```

- **改一條路由接到的函式**：先部署新函式的程式（它的 `_ROUTES` 要有這條路由鍵），再以平台的 PR 改整合與呼叫權限匯入的名稱。整合要以 `DependsOn` 指向自己的呼叫權限（`POST /api/photos` 的 `PhotosIntegration` 已經有，合約測試看守）：`AWS::Lambda::Permission` 改 `FunctionName` 會被取代，新的權限先建立，舊的在 stack 更新完成後的清理階段才刪除；少了這個 `DependsOn`，整合可能比新的權限先切換，那幾秒的請求會失敗。預期的變更清單是整合 Modify、呼叫權限 Modify 且 `Replacement: True`。回復時權限一樣會被取代，所以 revert 之後要把 `DependsOn` 與它的合約測試留著。
- **模板用到執行角色還沒有的權限**：先以一個 PR 改帳戶基礎模板，合併後由本機部署（見「部署帳戶基礎 stack」），再合併用到它的模板。順序反過來時，CloudFormation 會因為執行角色沒有權限而失敗並回滾，不影響現有資源；補部署帳戶基礎 stack 之後，在失敗的 run 選「Re-run failed jobs」。

### 非同步呼叫設定

四支函式都會收到非同步事件，模板各有一個 `AWS::Lambda::EventInvokeConfig`（套用在 `$LATEST`），明確設定重試次數與事件最長保留時間：

| 模板 | 設定 | 函式 | 收到的非同步事件 | 重試次數 | 事件最長保留時間 |
| --- | --- | --- | --- | --- | --- |
| `infra/photo-resources.yaml` | `PythonEventInvokeConfig` | 照片函式（擷取 worker） | 任務服務派送的擷取工作 | 2 | 480 秒（任務期限 `SUBMISSION_LIFETIME_SECONDS`） |
| `infra/photo-resources.yaml` | `PackagerEventInvokeConfig` | 打包服務函式 | 打包服務派給自己的打包工作 | 2 | 180 秒（打包期限 `PACKAGE_LIFETIME_SECONDS`） |
| `infra/photo-resources.yaml` | `JobServiceEventInvokeConfig` | 任務服務函式 | 兩個 worker 送來的 `complete` 與 `fail` | 2 | 480 秒（任務期限） |
| `infra/ai-parser.yaml` | `GoEventInvokeConfig` | Go 函式 | Go 派給自己的 AI 解析工作 | 2 | 480 秒（任務期限） |

- 重試次數和 Lambda 的預設相同；保留時間比預設的 6 小時短，等於各自處理的工作的期限。事件在任務或打包建立之後才排進佇列，所以事件待滿期限時，工作一定已經逾期，丟掉不改變結果。被丟掉的事件算進各函式的 `AsyncEventsDropped` 指標；沒有設定失敗時的轉送目的地。
- 兩個期限常數在 Python 原始碼（`apps/backend/src/jobs/service.py`、`apps/backend/src/packager/service.py`）。合約測試（`infra/contract/shared/event_invoke_config_test.go`、`infra/contract/aiparser/event_invoke_config_test.go`）以文字讀這兩個常數，要求保留時間相等；改了期限就要同步改兩個模板。
- 設定沒有刪除政策：從模板移除並更新 stack 時，設定就從函式上移除，回到 Lambda 的預設（重試 2 次、事件最多保留 6 小時）。
- `naver-readonly` 沒有 `lambda:ListFunctionEventInvokeConfigs` 權限（2026-12-20 實測），只能以 `describe-stack-resources` 確認設定存在；值由合約測試保證。

### Deploy Test：手動觸發的測試環境部署

只能由人在 GitHub Actions 手動執行，並從 `main` 觸發。合併到 `main` **不會**部署測試環境。

```bash
gh workflow run deploy-test.yml --ref main -f ref=<要部署的分支、tag 或 commit>
gh run watch
```

- 輸入的 `ref` 以環境變數傳進 shell（不直接展開在指令中），驗證格式後解析成完整的 commit SHA。
- **只能部署已經推送到本 repo 的分支或 tag 上的 commit**：fork 的 pull request 或只存在於 pull request 的 commit 會被拒絕。解析只看 checkout 已經取得的遠端分支、tag 與 commit（縮寫的 SHA 也可以），不會以輸入向 GitHub 另外抓取；解析出 SHA 之後，還會用 `git for-each-ref --contains` 確認它能從 `refs/remotes/origin` 的分支或 `refs/tags` 到達，沒有就失敗並說明原因。原因：GitHub 允許用 SHA 抓取 fork 的 pull request 裡的 commit，如果以輸入抓取，未經審查的 Go 程式就能被部署，成為能讀取測試用 Anthropic secret 的函式。要預演還沒合併的 fork 變更，先由有寫入權限的人把它推成本 repo 的分支。這個檢查需要完整歷史，所以解析之前的 checkout 設 `fetch-depth: 0`（取得所有遠端分支與 tag，不含 `refs/pull/*`）；`infra/contract/workflows` 的測試檢查這些設定。
- **映像取自輸入的 commit，模板與參數檔一律取自 `main`**（經過審查的版本）。
- `build` job 只有 `contents: read`、沒有 AWS 權限：輸入的 commit 被 checkout 到獨立資料夾，只用來建 Go 與 Python 映像，不執行裡面的本地 action 或腳本。
- `deploy` job 宣告 `environment: test`，從 `main` checkout 模板；以標籤 `<commit 前 12 碼>-<run_id>-<run_attempt>` 推送到兩個測試 ECR（測試 repository 的標籤不可變，標籤必須唯一）；依序更新 `test-photo-storage`、`test-photo-resources`、`test-ai-parser`、`test-api-gateway`（photo-storage 與 API Gateway 的模板分別是 `infra/platform/photo-storage.yaml` 與 `infra/platform/api-gateway.yaml`，都不接收映像），除了參數檔只傳入映像參數（只有 photo-resources 與 ai-parser 有），受保護的值沿用 stack 前值。這個 job 的 `docker` 指令與 Backend CD 相同，只允許 `load`、`image inspect`、`tag`、`push`（`login` 若出現也可以），不能執行或建立容器。
- **四個測試 stack 都必須已經存在**：取得 AWS 憑證之後、登入 ECR 之前，步驟 `Check test stacks exist` 逐一確認四個 stack；任何一個不存在、只有還沒執行的變更集（`REVIEW_IN_PROGRESS`）或讀不到狀態時就失敗，不推送映像，也不更新任何 stack。原因：測試 bucket 的名稱、`WebOrigin` 與 Anthropic secret 的 ARN 都只存在 stack，不由 Deploy Test 傳入，讓它建立的話，會得到沒有 CORS 的空 bucket（兩個測試函式也會改用它），或網址不同的新 API。缺少的 stack 在本機建立，做法見「本機部署測試環境」與「刪除測試 stack」。
- 執行摘要只寫三樣東西：commit SHA、兩個映像的 digest、四個 stack 的狀態。workflow **不讀取測試 API 的 ID 或網址**，也不把它們放進 `env:` 或步驟輸出（公開的 Actions log 看得到）。
- 從功能分支執行（`--ref <功能分支>`）時，`deploy` job 會被 `test` environment 的部署分支規則擋下，拿不到 OIDC token；`build` job 仍會執行，但它沒有 AWS 權限。

### Web CD：部署網站到 S3 並建立 tag 與 Release

Web CD 的檔案（`web-cd.yml`）只有觸發條件、來源條件、workflow 層級的權限與 `concurrency`、版號關卡（`version` job），以及兩個呼叫 job；建置與部署網站的步驟在 `deploy-web.yml`，建立 tag 與 Release 的步驟在 `release-component.yml`（兩個都是可以被別的 workflow 呼叫的 workflow，呼叫關係見上面的「Web CD 只有兩層巢狀」）。**網站只有 Web CD 這一條路徑會上線**：push 到 `main` 本身不會部署，`deploy-web.yml` 只接受 `workflow_call`、沒有手動執行的入口，因為手動執行會繞過版號關卡，讓沒有對應 tag 的內容上線。**Web 發版線不更新任何 CloudFormation stack，也沒有映像**（網站主機 `prod-web-hosting` 由平台發版線管理），所以下面的「部署內容」指網站的檔案，「部署」指把網站上傳到 S3，由 CloudFront 提供給使用者。

來源檢查與 Backend CD 相同：`version`、`site`、`release` 三個 job 都套用上面「CD 只部署 main 上由 push 觸發的 commit」的四個來源條件與 `main` 祖先確認（確認步驟在 `version` job、`deploy-web.yml` 的 `build` job 與 `release-component.yml` 的 `release` job）。

workflow 層級權限是 `{}`，各 job 只宣告自己需要的權限，三個 job 依序執行：

1. **version**（`ubuntu-latest`，只有 `contents: read`，不引用任何 secret、不安裝套件、不執行 repo 裡的程式）：checkout `head_sha`；由 `Verify commit is on main` 取得一次 `main` 確認 commit 位於 `main`；宣告部署內容（見下）；版號步驟讀取 `apps/web/package.json` 頂層的 `version`，以一次 `git fetch` 同時取得 `main` 與所有 tag 並記下 `main` 的 commit SHA（`main_sha`），作為這個 job 版號檢查與內容檢查共同依據的唯一一次取得，再檢查 `web-v<version>` tag 是否已存在；接著交叉比對：先用 `python3` 的標準函式庫確認頂層剛好有一個 `version`，再用 Node.js 讀一次同一個版號；`version` 重複、檔案不是合法的 JSON，或兩種讀法的結果不同（結尾多一個換行也算）就失敗，不建置也不部署。版號必須寫成頂層、縮排兩個空白、雙引號的 `"version": "X.Y.Z"`（Prettier 格式化後就是這個寫法），讀不到或不是三段數字也會失敗。tag 已存在就略過（見下面「版號沒有 bump 時」）；tag 不存在才是要部署：版號與部署內容都對同一個 `main_sha` 判斷（版號必須等於該快照宣告的版號，內容步驟不再取得 `main`，直接用同一個 `main_sha` 比對部署內容），不符就失敗。這個版號關卡的步驟和 `deploy-component.yml` 的 `build` job 逐字相同（只多了宣告部署內容與交叉比對兩步），由 `infra/contract/workflows` 的測試確認，所以和另外三條發版線用同一套判斷與訊息。
2. **site**（呼叫 `deploy-web.yml`）：`version` 沒有略過才執行。
   - `build` job（`contents: read`、`packages: read`）建置 Web CI 驗證過的那個 commit（不是 `main` 當下最新的 commit）。API 的位置直接寫在 workflow（`VITE_API_BASE_URL: /`，代表 API 在網站自己的網域）；建置結果出現 `execute-api` 就失敗，不發布。
   - `publish` job（只有 `id-token: write`，宣告 `environment: production`）以 OIDC 取得發布角色 `naver-publish-prod-web`，從 `prod-web-hosting` 的輸出查到 bucket 名稱並遮蔽，再依下表的順序上傳。它不 checkout，也不執行 repo 的程式。

   | 順序 | 檔案 | `Cache-Control` |
   | --- | --- | --- |
   | 1 | `assets/`（檔名含雜湊） | `public, max-age=31536000, immutable` |
   | 2 | 其他檔案（`manifest.webmanifest` 另外指定類型 `application/manifest+json`） | `public, max-age=300` |
   | 3 | `index.html` | `no-cache` |

   `index.html` 最後才換，所以上傳到一半失敗時，使用者看到的仍是完整的舊網頁。部署後不需要清除 CloudFront 的快取。舊檔案不會刪除，已經開著舊版網頁的分頁才能繼續載入它們；發布角色也沒有刪除的權限。
3. **release**（呼叫 `release-component.yml`，只有 `contents: write`）：`site` 成功才執行；在已部署的 commit 上建立 `web-v<version>` tag 與 Release「Web v<version>」，Release Notes 涵蓋 `apps/web` 自上一個 `web-v` tag 以來的 commit，建立 tag 之前再比對一次部署內容和 `main`。

`site` 失敗時 `release` 不會執行，所以不會建立 tag 與 Release；還沒換到 `index.html` 就失敗時，網頁維持原本的版本。保證是單向的：**每個 `web-v` tag 都對應一次成功的部署**，但最新的 `web-v` tag 不一定是線上版本。`site` 成功、`release` 失敗時（例如建立 tag 前的比對失敗），新網站已經上線，最新的 tag 仍指向上一版。要確認線上是哪個 commit，看最後一次 `site` 成功的 Web CD run：它的「site / Build website」裡 `Verify commit is on main` 印出的完整 SHA 就是線上網站的 commit；不要只看 tag。

**任何 Web 修改都要 bump `apps/web/package.json` 的版號才會上線**：沒有 bump 的修改合併後，Web CD 會略過，網站不更新。這裡的「Web 修改」指部署內容：`apps/web` 整個目錄，扣掉 `apps/web/src/__tests__`（測試檔）、`apps/web/CLAUDE.md` 與 `apps/web/.env.example`，這三處不會進到建置結果，只改它們不需要 bump。`vite.config.ts`、`package.json`、`pnpm-lock.yaml`、`.npmrc`、`.node-version`、`tsconfig.json`、`index.html`、`public/` 與 `src/`（測試除外）都算部署內容；只改 `vite.config.ts` 裡的測試設定也會被當成部署內容的變更，這是保守的取捨：漏算會讓修正永遠不上線，多算只會多一次提醒。

**版號沒有 bump 時**（`web-v<version>` tag 已存在）：`site` 與 `release` 都略過，Web CD 仍是成功（綠色），網站內容不變。這種 run 的註記（Annotations）會有：

- notice：說明這次略過，並註明自該 tag 以來 `apps/web` 有沒有變更（幾個 commit）。這個 notice 以整個 `apps/web` 計算，測試、`CLAUDE.md` 等不算部署內容的變更也會算進去；有沒有還沒上線的網站修改，看下一項 warning。
- warning（部署內容在 tag 之後有變更）：列出和 tag 不同的檔案，代表這些變更還沒部署，要再 bump 版號才會上線。只改測試、`CLAUDE.md` 或 `.env.example` 時不會有這個 warning。
- warning（`main` 宣告的版號還沒有 tag）：那個版號可能還沒部署；判斷與處理方式和 Backend CD 的同一個 warning 相同（見「Backend CD」的「略過的 run 可能帶 warning」與「較新版號的 CD run 若被取消，要重跑它」）。

**同一個版號的修正**：規則和另外三條發版線相同（細節見「Backend CD」的「失敗時」，看到失敗時怎麼確認也寫在那裡），差異只有兩點：部署內容是網站的檔案；Web 沒有 `deploy` job 那一道比對（`deploy-web.yml` 建置前只確認 commit 位於 `main`，不再比對部署內容），所以比對點是 `version` job 的建置前，以及 `release-component.yml` 建立 tag 之前，共兩道，不是三道。

- 版號已有 tag：部署內容的修正要再 bump 才會上線，略過的 run 以 warning 列出還沒部署的檔案。
- 版號還沒有 tag：沿用同一個版號，由改了部署內容的較新 commit 的 run 部署並建立 tag。較舊 commit 的 run 會在 `version` job 的 `Verify deployed content matches main` 失敗，不建置、不部署、不建立 tag；較新的修正若是在較舊 run 部署網站期間才合併，較舊的 run 則在 `release-component.yml` 建立 tag 之前的 `Verify deployed content still matches main before release` 失敗：網站已是較舊 run 的內容，但不建立 tag，由較新 commit 的 run 接著部署並建立 tag。不要重跑較舊的 run，重跑同樣會失敗。
- 只有在較舊 commit 的 run 建立 tag 前的最後一次比對之後才合併的修正，會被略過並以 warning 列出，這時要再 bump。

**重新部署要重跑 Web CD**：push 不會直接部署，`deploy-web.yml` 也沒有手動執行的入口，要讓網站上線或重新部署，都走 Web CD。

- 暫時性的失敗（網路、AWS 暫時不可用、LKAIKit 暫時不可用）：到那次 Web CD 的 run 頁面選「**Re-run all jobs**」。`version` 會重新判斷版號關卡（tag 是否已存在、版號是否仍是 `main` 宣告的版號、部署內容是否仍等於 `main`），通過才建置、部署，再建立 tag 與 Release。`site` 成功、只有 `release` 失敗時（網站已更新、沒有 tag）也一樣，會再部署一次相同的網站內容，再補上 tag 與 Release。
- 沒有 tag 時不要選「Re-run failed jobs」：它不會重跑已成功的 `version`，會沿用第一次執行的判斷。例如 run A 的部署失敗之後，run B 已部署並發布了較新的版本，這時只重跑 A 失敗的 job，會把 A 的內容蓋回網站。所以 `deploy-web.yml` 的 build 與 publish 的第一步都會確認版號關卡是這次執行做的判斷（`version` job 傳入的 `version_run_attempt` 等於這次的 `github.run_attempt`），不是就失敗並要求改選「Re-run all jobs」，網站與 tag 都不變。只有 `release` 失敗而沒有 tag 時，只重跑 release 一樣會被 `Refuse a re-run of only the release` 拒絕（若拿不到 `site` 的輸出，則在更前面的 `Validate release inputs` 失敗），不建立 tag，請改選「Re-run all jobs」。
- `release` 失敗時，先看這個版號的 tag 與 Release 是否已存在（`git ls-remote --tags origin web-v<版號>` 與 `gh release view web-v<版號>`）：
  - 沒有 tag：照上面選「Re-run all jobs」。`main` 這時若已宣告較新的版號，重跑會在 `version` 因版號不是 `main` 宣告的版號而失敗，這個版號就不會有 tag 與 Release：網站會由較新版號的 run 部署並建立它的 tag，和另外三條發版線的「舊版號不會有 tag 與 Release」相同，不要自行補 tag。
  - 已有 tag、缺 Release：共用的 `create-release` 先推送 tag 再建立 Release，兩步之間失敗時會這樣。這時選「Re-run all jobs」會在 `version` 因 tag 已存在而略過，補不回 Release；**先選「Re-run failed jobs」**，`release-component.yml` 的 `Check existing release tag` 會確認遠端 tag 指向這次部署的 commit、略過拒絕判斷與內容比對，由 `Create release for existing tag` 以 `--verify-tag` 自動補建 Release（不重新部署、不移動 tag）。若因為 `Validate release inputs` 拿不到 `site` 傳出的執行次數而失敗，或超過初次執行 30 天已無法重跑，才改手動補建：先確認遠端 tag 指向那次 Web CD 實際建置的 commit（run 頁面顯示的 commit 可能是 `main` 較新的 commit，要以那次 run 的「site / Build website」裡 `Verify commit is on main` 印出的完整 SHA 為準），再以 `gh release create web-v<版號> --verify-tag --title "Web v<版號>" --notes-file <Release Notes 檔案>` 補建 Release（`--verify-tag` 讓 tag 不存在時直接失敗，不會另外建立 tag）；不重新部署、不移動 tag。
- 重跑只適用版號還沒有 tag 的 run：tag 已存在時（例如 `release` 已成功），重跑會因 tag 已存在而略過，不會部署任何東西，所以**不能當成回復方式**。已經上線的網站要再修正（包含回復成舊內容）時，修正後 bump 版號，經 PR 合併，由 Web CD 部署。
- 接線錯誤（例如漏傳 secret、輸入名稱打錯）：重跑沿用原本那次執行的 workflow 檔（巢狀呼叫的 `./.github/workflows/...` 也取自同一個 commit），把修正合併到 `main` 之後重跑舊的 run 仍會用錯誤的接線，要讓含修正的 commit 觸發新的 Web CD run。Web CD 由 Web CI 觸發，而 Web CI 只在 `apps/web/**`、`contracts/job/**` 或 `web-ci.yml` 變動時執行，所以只改 `web-cd.yml`、`deploy-web.yml` 或 `release-component.yml` 的修正，合併後不會自動觸發 Web CD：要在同一個 PR 一併放進會觸發 Web CI 的變動（例如 bump 版號），或等下一個改到 `apps/web/**` 或 `contracts/job/**` 的 commit 合併，它的 Web CD run 才會載入修正。版號還沒有 tag 時不必再 bump，新的 run 照常通過版號關卡、部署並建立 tag；`release` 失敗而網站已更新的情況，新的 run 會以修正 commit 再部署一次相同的網站內容，tag 建在修正 commit 上。

**網站主機的切換已在 2026-12-25 完成**：Web 1.13.0 是第一個發布到 S3 的版本，`naver-blog.leoho.app` 的 CNAME 已從 GitHub Pages 改成 CloudFront distribution 的網域（Cloudflare 的 **Proxy status 是 DNS only**）。GitHub Pages 與它的自訂網域設定已停用，舊網址顯示 GitHub 的 404 頁面，不會轉址；repo secret `VITE_API_BASE_URL` 與 `VITE_API_STAGE` 也已刪除。切換的步驟與驗證結果見 `openspec/changes/archive/2026-12-25-02-serve-web-and-api-from-cloudfront/`。

- **不能靠改 DNS 退回**：GitHub Pages 上已經沒有網站。修正或還原程式後 bump 版號，由 Web CD 重新部署（最早可以還原到哪一版，見「回復的下限」）。
- **不要重跑任何舊的 Deploy Pages run**（改由 Web CD 部署之前、由 push 觸發的那些）：GitHub Pages 已停用，而且它們的 workflow 檔是舊的，不經過版號關卡。

**部署網站只需要一個 secret**：`site` job 以指名方式把 `AWS_ACCOUNT_ID` 傳入 `deploy-web.yml`（不使用 `secrets: inherit`，發版用的 `LKAI_*` 不會交給建置網站的程式），只有 `publish` job 引用它。它存在 `production` environment，`publish` 在取得 AWS 憑證之前先檢查它是 12 位數字。

**共用訊息的對應**：`release-component.yml` 的錯誤訊息由四條發版線共用：拒絕只重跑 release（`Refuse a re-run of only the release`）與建立 tag 前比對步驟（`Verify deployed content still matches main before release`）的可重跑錯誤都要求在 run 頁面選「Re-run all jobs」；遠端 tag 讀取失敗（`Check existing release tag` 的 `git ls-remote`）會要求先確認 tag 是否已存在，已存在時選「Re-run failed jobs」，不存在時改選「Re-run all jobs」；Release 讀取失敗（已確認 tag 指向這次部署的 commit）則要求排除原因後選「Re-run failed jobs」。這套訊息對四條線都適用：Web 沒有 tag 時選「Re-run all jobs」，已有 tag、只缺 Release 時先選「Re-run failed jobs」，只在 `Validate release inputs` 拿不到 `site` 輸出（或超過 30 天）時改人工補建。

**concurrency**：workflow 層級的 `concurrency` 與 Platform CD 同一個寫法。合格的 run（Web CI 成功、由 push 觸發、來自本 repo、分支是 `main`）放進 group `web-cd`；不合格的 run（fork 的 PR、手動觸發的 Web CI、`main` 上失敗的 Web CI）以 `run_id` 各自放進 `web-cd-skipped-<run_id>`，不會取代等待中的合法部署。`cancel-in-progress` 是 `false`，不取消進行中的部署（取消到一半的網站上傳與發版，風險比等待更高）。`web-cd` 和 `backend-cd`、`backend-go-cd`、`platform-cd` 都不同，四條發版線各自排隊、互不等待；`deploy-web.yml` 與 `release-component.yml` 不設 `concurrency`，避免和呼叫端的 group 互相卡死。同一個 group 同時只有一個執行中與一個等待中的 run，較新的等待 run 會取代較舊的；被取代而取消的 run 若剛好是 `main` 目前宣告的版號，沒有任何 run 會部署它，要到 Actions 頁面重跑那個 run（見「Backend CD」的「較新版號的 CD run 若被取消，要重跑它」）。所以合併 bump 版號的 PR 之後，確認 `main` 宣告的版號有對應的 `web-v` tag 與 Release。

**Node 與 pnpm 的版本只寫一處**：Node 的主版號寫在 `apps/web/.node-version`，pnpm 的版本寫在 `apps/web/package.json` 的 `packageManager`；Web CI 與 `deploy-web.yml` 都從這兩個檔案讀，不在 workflow 裡寫版本。要升級 Node 或 pnpm 只改這兩處；它們都在 `apps/web` 底下，算部署內容，要 bump 版號才會上線。

### 一致性檢查（`infra/contract`）

`infra/contract` 是獨立的 Go 模組，用 `gopkg.in/yaml.v3` 的 Node API 解析模板（保留 `!Ref`、`!If`、`!Sub`、`!ImportValue` 等簡寫），檢查的寫法是解析後的結構斷言，不比對原始文字排版，也不連線 AWS 或 GitHub。依性質分成幾個子套件。Infra CI 在 `infra/**`、workflow 或 cfn-lint 的 action 變更時執行整個模組（`go test -race -count=1 ./...`），所以每個子套件都有 Infra CI 把關；Backend CI、Backend Go CI 與 Platform CI 另外在各自的路徑變更時，執行根套件、自己部署的模板對應的子套件，以及讀取它們的其他發版線的檢查，作為部署前的關卡（後端 3.0.6 起，Backend CI 與 Backend Go CI 也執行整個 `platform`：只改 photo-resources 或 AI 解析器模板的 export，或只改 Go 的 `agentPhotoPath` 時，在 Backend CD、Backend Go CD 部署前就被擋下）：

| 子套件 | 檢查內容 | 由誰執行 |
| --- | --- | --- |
| `infra/contract`（根套件） | 各子套件共用的載入與求值工具本身：模板與參數檔的載入（保留 `!Ref`、`!If` 等簡寫標籤，拒絕未知標籤、重複的鍵、錨點與合併鍵）、條件求值、依參數化簡 `!If` 與資源求值、內建函式簡寫的辨識、workflow 載入、repo 路徑；以及 `shared` 與 `platform` 共用的檢查邏輯（模板在各環境的取值與化簡 `EnvironmentView`，含 `Fn::Sub`；取值輔助；公開入口偵測；帳號 ID 偵測），和 `shared`、`platform`、`aiparser` 三者共用的刪除政策分類表與檢查，以及 `shared` 與 `aiparser` 共用的非同步呼叫設定檢查（`CheckEventInvokeConfigs`）與 Python 期限常數讀取（`ReadRepoPythonIntegerConstant`，略過 docstring），它們自己的測試只在這裡做一次（`TestDeletionClassificationTable`、`TestPublicEntryDetectorFindsKnownPatterns`）；這些工具出錯會讓所有子套件的檢查失真，所以也要執行測試 | Infra CI（`./...`）；Backend CI、Platform CI 與 Backend Go CI 因它變動而觸發（`push` 與 `pull_request` 都是），分別執行 `. ./shared ./platform`、`. ./platform` 與 `. ./aiparser ./platform`，三條發版線的 CI 都會執行根套件 |
| `infra/contract/shared` | photo-resources 模板（照片服務）：不含 Go 資源、沒有 bucket（沒有 `AWS::S3::Bucket`，bucket 屬性的檢查在 `platform`）、輸出只有 `PackagerFunctionArn` 與 `JobServiceFunctionArn`（照片函式不匯出 ARN）、沒有參數 `PhotoBucketName` 與 `WebOrigin`，打包服務函式與任務服務函式的 `S3_BUCKET_NAME` 與 S3 權限的 ARN 都以 `Fn::ImportValue` 匯入 `<環境>-PhotoBucketName`（照片函式沒有 `S3_BUCKET_NAME`），而且這個名稱由 `infra/platform/photo-storage.yaml` 匯出（為此只讀它的輸出與 bucket 名稱，不檢查它的其他內容）、沒有 `EnableAiParser`／`AiParserEnabled`、打包服務函式一律有 `IMAGE_HOSTS`（值是三個核准主機，直接寫成純文字字面值，不能用 `Fn::If` 等內建函式），照片函式與任務服務函式沒有 `IMAGE_HOSTS`、`JOB_SERVICE_FUNCTION_NAME` 只在打包服務函式與照片函式（值都是任務服務函式的 `Ref`，任務服務函式自己沒有）、照片函式的受管政策與角色只能呼叫同一個 stack 的任務服務（Sid `LambdaJobServiceInvoke`，含不帶版本與 `:*` 兩個 ARN），沒有任何 S3 動作與其他函式（`TestPhotoFunctionRoleAllowsOnlyJobServiceInvoke`；`packages/*` 的權限只在打包服務的角色）、任務服務的角色只能呼叫同一個 stack 的照片函式（Sid `LambdaExtractionInvoke`，兩個 ARN 都由名稱組成，不能用 `Ref`、`Fn::GetAtt` 指向照片函式）且 S3 只有 `jobs/*` 與儲存桶列舉、任務服務函式的環境變數 `EXTRACTION_FUNCTION_NAME` 是照片函式的名稱（只有任務服務函式有）、打包服務的角色沒有任何 `jobs/*` 的 S3 動作（任務只經任務服務讀取）、沒有任何資源用到 `s3:HeadObject` 或忽略 cfn-lint 規則、刪除政策分類、自呼叫權限（只有打包服務）、export 名稱、權限邊界條件、正式環境沒有公開入口（Function URL、principal 為 `*` 的呼叫權限）、兩個參數檔不含帳號 ID 與 `PhotoBucketName` | Backend CI 的模板檢查 job（`./shared`）與 Infra CI（`./...`） |
| `infra/contract/platform` | **照片儲存模板**（`infra/platform/photo-storage.yaml`，檔案是 `photo_storage_test.go`）：只放 S3 資源（不放函式與 IAM）、bucket 的屬性（加密含禁止 SSE-C、擁有權、公開存取封鎖、CORS；兩個環境的版本控制都是 `Suspended`、生命週期都剛好三條規則 `expire-jobs`、`expire-packages`、`clean-up-old-versions`，模板沒有 `Mappings` 與條件 `ExpireTemporaryPackages`）、刪除政策分類與正式環境保留資料、沒有帳號識別值、輸出與 export 名稱（`<環境>-PhotoBucketName`）、參數檔（正式檔含 `naver-blog-download-jobs`，測試檔只有 `Environment`）、沒有公開入口。**網站主機模板**（`infra/platform/web-hosting.yaml`，檔案是 `web_hosting_test.go`）：路徑分流、快取與錯誤設定、bucket 不公開、別名與 TLS、參數檔的 `ApiId`，並以 Node 實際執行模板裡的 CloudFront Function（執行環境需要 `node`）。**API Gateway 模板**（`infra/platform/api-gateway.yaml`）：沒有 `EnableAiParser`／`AiParserEnabled`、AI 路由資源在兩個環境一律建立且 stage 依賴它、正式 CORS 只允許網站自訂網域的來源（`https://naver-blog.leoho.app`，不得是 `*`、不得帶路徑或結尾斜線），允許的方法剛好是 `GET`、`POST`、`OPTIONS`，標頭（含 `idempotency-key`）不變、沒有 `OPTIONS` 路由、AI 路由的 `RouteSettings` 只在正式存在且 stage 其他節流不變、路由與整合都掛在同一份模板的 API、匯入的 export 名稱符合命名規則（只匯入任務服務、打包服務與 Go 函式三個函式的 ARN，平台 1.3.1 起不再匯入照片函式的）、`POST /api/photos` 的整合 `PhotosIntegration` 的 `DependsOn` 要含它自己的呼叫權限 `PhotosInvokePermission`（`TestAPIGatewayPhotosIntegrationWaitsForInvokePermission`，兩個環境都檢查）、刪除政策分類、正式環境沒有公開入口（`ANY` 路由、`$default` 路由、principal 為 `*` 的呼叫權限）、參數檔不含帳號 ID；AI 路由的 `RouteKey`（`POST ` 加路徑）與呼叫權限的路徑，取自 `apps/backend-go/http.go` 的常數 `agentPhotoPath`（`go_handler_path_test.go` 以 `go/parser` 讀原始碼，不寫死 `/api/photos/agent`；找不到這個常數、或它的值不是單一個字串字面值時，用到 AI 路由的測試（經由 `goHandlerAgentPath` 取得路徑）會失敗並指出檔案與常數，不略過，其他測試照常執行，`TestReadGoStringConstant` 有固定原始碼的案例）。另有三個對照測試。`TestAPIGatewayImportsMatchExportedNames`：對 `test`、`prod` 各以自己的參數檔求出有效的匯入與 export（條件不成立的資源與輸出不算，`Fn::If` 只算被選中的分支；條件或名稱求值不出來時失敗並列出模板與項目，不略過），API Gateway 匯入的名稱，都必須是同一個環境的 photo-resources、photo-storage 或 AI 解析器三份模板其中一份 export 的，三個提供方在同一個環境 export 的名稱兩兩不重複（photo-storage 的 `PhotoBucketName` 不被 API Gateway 匯入，只參與名稱重複檢查；平台 1.3.1 起不再要求 photo-resources 的 `PythonFunctionArn` 被 API Gateway 匯入，因為照片函式不接任何路由，後端 3.0.2（change `06-retire-photo-function-routes`）已移除這個匯出）。`TestPhotoStorageExportMatchesBackendImports`：photo-storage 匯出的 bucket 名稱沒有條件，photo-resources 必須匯入它；AI 解析器模板不匯入 photo-storage 匯出的任何名稱（它只經任務服務函式的 ARN 取得任務，那個 ARN 由 photo-resources 匯出，不在這裡檢查）。前兩個測試讀多份模板，才擋得住只改其中一邊的名稱；三條發版線的 CI 都執行整個 `platform`，所以只改其中一邊時，那一邊的 CI 就會失敗。`TestAPIGatewayRoutesMatchServiceRouteTables`：讀 Python 兩支路由檔（`apps/backend/src/routes/jobs.py` 與 `packages.py`）的 `_ROUTES`（逐行讀原始碼，寫法改了就失敗，有 `TestReadRouteTableKeys` 的固定字串案例）；測試與正式兩個環境的每條路由，都要歸到三個已知匯入名稱（`JobServiceFunctionArn`、`PackagerFunctionArn`、`GoFunctionArn`）之一，匯入 `PythonFunctionArn`（照片函式不接任何 API 路由）或其他不認得的名稱都算失敗，任務服務與打包服務在兩個環境都至少要有一條路由（否則比對會空轉）；接到任務服務與打包服務的路由鍵（含平台 1.3.1 起的 `POST /api/photos`），都要在對應的對照表裡，對照表多出的鍵允許；`GoFunctionArn` 認得、但不比對；change 04 加的「接到照片函式的路由鍵也要在任務服務的對照表裡」轉送比對已刪除；只改 Python 的那一邊，由 Backend CI 的 `apps/backend/tests/test_route_table_template.py` 擋下（它也用同一套逐行規則讀 `_ROUTES`，這裡讀不懂的寫法在 Backend CI 就會失敗）；兩個 CI 的觸發路徑都不改 | Platform CI（`. ./platform`）、Backend CI（`. ./shared ./platform`）、Backend Go CI（`. ./aiparser ./platform`）與 Infra CI（`./...`）；只改 photo-resources、AI 解析器模板或 Go 的 `agentPhotoPath` 時，由 Backend CI 或 Backend Go CI 在部署前擋下 |
| `infra/contract/aiparser` | AI 解析器模板：Go 角色只對單一 secret 授權、角色沒有任何 S3 動作與 S3 ARN、角色呼叫任務服務的權限（Sid `InvokeJobService`）只有 `lambda:InvokeFunction` 與匯入的任務服務函式 ARN（不帶版本與別名）、刪除政策分類、export 名稱、權限邊界、環境變數與固定值（Go 函式的環境變數是 `JOB_SERVICE_FUNCTION_NAME`、`IMAGE_HOSTS`、`ANTHROPIC_MODEL`、`ANTHROPIC_SECRET_ARN` 四個，沒有 `S3_BUCKET_NAME`）；兩個參數檔都只有 `Environment`、不含 `PhotoBucketName`、儲存桶名稱或 S3 ARN；環境變數 `JOB_SERVICE_FUNCTION_NAME` 與角色的呼叫權限都以 `Fn::ImportValue` 匯入 `<環境>-JobServiceFunctionArn`（模板沒有自己用 stack 名稱推導任務服務的函式名稱），這個名稱由 `infra/photo-resources.yaml` 匯出（為此只讀它的輸出）；模板匯入的名稱只有任務服務函式 ARN 這一個，模板沒有 `AWS::S3::Bucket`、儲存桶名稱或 S3 ARN（`TestAIParserTemplateHasNoBucket`）；正式函式設定只放 secret ARN 不放金鑰、參數檔不含帳號 ID | Backend Go CI（`./aiparser`；`infra/photo-resources.yaml` 變動時也會執行）與 Infra CI（`./...`） |
| `infra/contract/account` | 網站憑證與網站部署權限模板（沒有 workflow 部署它們、repo 沒有憑證 ARN、發布角色與網站政策的範圍）；帳戶模板：信任條件（含沒有 OIDC provider 資源、provider ARN 由 `AWS::AccountId` 組成、只接受不可變格式的 `sub`）、權限範圍（含 `prod-photo-storage`、`test-photo-storage` 兩個 stack）、沒有 `DeleteStack`（含這兩個 stack）、`infra/*.yaml`、`infra/platform/*.yaml` 與 `infra/params/*.json` 都不含 12 位數帳號 ID 或含帳號 ID 的 ARN | Infra CI（`./...`） |
| `infra/contract/workflows` | workflow 的結構：觸發條件、來源條件、權限分配、`needs`、environment、concurrency（Backend CD、Backend Go CD、Platform CD 與 Web CD 的 group 依來源條件決定，不合格的 run 各自一組，四個 group 互不相同）、映像標籤格式、可重複使用的 workflow 的 `build` 與 `deploy` 都比對 `origin/main` 的版號、每次部署都傳入參數檔、測試 API ID 不出現在 `env:` 與步驟輸出、持有 OIDC 權限的 `deploy` job 的 `docker` 指令只能是 `load`、`image inspect`、`tag`、`push`；三個呼叫端傳入的輸入與 secret（區域由呼叫端以輸入傳入，三份必須相同；`AWS_ACCOUNT_ID` 在可重複使用的 workflow 是 `required: true`，三個呼叫端的 secret 剛好是它加四個 `LKAI_*`、值都是同名運算式，只有宣告 `environment: production` 的 job 引用它）；可重複使用的 workflow 的映像輸入選填（三個都填或都不填）、略過時的 warning 步驟、四份讀版號的 `read_version`（`deploy-component.yml` 三份、`release-component.yml` 一份）逐字相同，而且 `package-json` 讀法只讀頂層的 `version`；Backend Go CD 與 Platform CD 的略過（含 notice 的路徑）、Platform CD 沒有映像輸入、依序更新 `prod-photo-storage` 與 `prod-api-gateway`（實際執行更新步驟，確認 photo-storage 失敗時不會更新 API Gateway）、Deploy Test 依序更新四個測試 stack 並在摘要列出四個（受保護的參數只有 `AnthropicSecretArn` 與 `WebOrigin`）、Platform CI 的觸發路徑（`push` 與 `pull_request` 相同，含兩個 photo-storage 參數檔）與每個 Release Notes 路徑都有觸發、photo-storage 的模板與兩個參數檔不會觸發 Backend CI（模板與正式參數檔也不會觸發 Backend Go CI）、Infra CI 的 `cfn-lint` 涵蓋 photo-storage 模板、`prod-ai-parser` 的正式參數檔沒有 `AnthropicSecretArn`、Backend Go CI 的觸發路徑含 `infra/params/prod-ai-parser.json`、Python、Go、平台與 Web 四條發版線（發版線表 `release_lines_test.go`）的元件名稱、tag 前綴、版號檔、concurrency group、Release Notes 路徑互不重疊，三條 AWS 線另外檢查 stack（Web 沒有 stack、映像與區域，這些欄位必須是空的；Python 與 Go 之間另外檢查 ECR repository）、三個 CI 的模板檢查都用 `.github/actions/setup-cfn-lint` 安裝 cfn-lint（版號只鎖在那個 action 的一處，`.github/workflows/` 沒有任何步驟直接以 pip 安裝 cfn-lint）、`Dockerfile` 與 `linux/amd64` 建置方式相容；Web 發版線：Deploy Web 只接受 `workflow_call`（沒有 `push`、手動執行與 concurrency），build 與 publish 的第一步都拒絕沿用較早一次執行的版號關卡（以 bash 實際執行比對），只有 Web CD 呼叫它；`build` 沒有 AWS 權限與 secret，`publish` 只使用 `naver-publish-prod-web`、不 checkout；上傳腳本以假的 `aws` 實際執行，確認上傳順序、`Cache-Control`、失敗時不更換 `index.html`、沒有刪除動作；建置結果含 `execute-api` 時失敗；整個 `.github/workflows/` 不再使用 GitHub Pages 的部署 action 與 `pages: write`；Web CI 的測試與建置使用和正式網站相同的 `VITE_API_BASE_URL`；`deploy-component.yml` 的 `build` job 在版號步驟之後，以 `python3 -I -c` 與 `tomllib` 再讀一次 `pyproject.toml` 的版號，和 `sed` 讀到的不同或讀不到時失敗（只對 `pyproject` 讀法執行，看守與實際執行步驟的行為測試在 `deploy_component_test.go`、`version_cross_check_behavior_test.go`，含工作目錄裡的 `tomllib.py` 不會被載入）；必要檢查的 job 的 `actions/checkout` 只接受觸發的 commit（不設 `repository`，`ref` 只能不寫或是 `${{ github.sha }}`）、必要檢查步驟實際生效的 shell 只能是預設或 `bash`（依步驟、job、workflow 的 `defaults.run.shell` 求出）、四條 CD 的 `workflow_run` 各自只等自己那條線的 CI；Web CD 的 job 順序（`version` → `site` → `release`）、權限、concurrency、傳給 `release-component.yml` 的輸入、`version` job 的版號關卡步驟與 `deploy-component.yml` 的 `build` job 逐字相同、Web 的部署內容與 Node.js 的版號交叉比對；Web CI 的 `push` 路徑涵蓋 Web 的每一個部署內容路徑，所有 workflow 的 Node 與 pnpm 版本都不寫死，改讀 `apps/web/.node-version` 與 `apps/web/package.json` 的 `packageManager`（`github-scripts-test.yml` 例外，它測的是 `.github/scripts`） | Infra CI（`./...`） |
| `apps/backend-go/infra_contract_test.go` | 只核對 Go 常數與模板字面值：AI 路由路徑（讀 `infra/platform/api-gateway.yaml`）、AI 路由沒有開關、模型名稱規則、Go 函式的環境變數只有 `ANTHROPIC_SECRET_ARN`、模板裡匯入任務服務函式 ARN 的環境變數名稱等於 Go 讀取的 `JOB_SERVICE_FUNCTION_NAME`、兩份模板（Go 函式與打包服務函式 `PackagerFunction`）的 `IMAGE_HOSTS` 都等於 Go 的核准清單（三個主機，不看順序，值必須是字面值），而且函式的環境變數裡不能有其他以 `IMAGE_HOSTS` 結尾的名稱 | Backend Go CI |

**`shared` 與 `platform` 共用根套件 `infra/contract` 的輔助函式**（載入模板與參數檔、化簡屬性、取值輔助、公開入口偵測、帳號 ID 偵測），刪除政策分類表與檢查連 `aiparser` 也共用同一份，非同步呼叫設定的檢查與 Python 期限常數的讀取由 `shared` 與 `aiparser` 共用，都只在根套件維護；各子套件的 `helpers_test.go` 只留接 `testing.T` 的薄包裝與自己專用的輔助函式。根套件的檔案變動會觸發 Backend CI、Backend Go CI、Platform CI 與 Infra CI，所以共用程式的改動會被各條線自己執行的根套件與子套件測試一起檢查，不會有一邊修了、另一邊沒跟上卻沒人發現的情形。`aiparser` 其餘的輔助函式（含多處理 `Fn::ImportValue` 的 `Fn::Sub` 化簡）仍是自己的一份。

所有 `go test` 都加上 `-count=1`，因為 Go 的測試快取不會因為模組之外的檔案改變而失效，模板、參數檔與 workflow 都在 `infra/contract` 模組之外，不加的話只改模板時可能直接沿用上次的成功結果。

本機執行：

```bash
# 一致性測試
(cd infra/contract && go test -race -count=1 ./...)

# 格式與靜態檢查：Infra CI 對 infra/contract 整個模組執行，gofmt 有輸出就代表要修正
(cd infra/contract && gofmt -l . && go vet ./...)

# 模板檢查：版號與 CI 相同，寫在 .github/actions/setup-cfn-lint/action.yml，把 <版號> 換成那裡的版號（平台模板在 infra/platform/，要一起檢查）
uvx cfn-lint@<版號> infra/*.yaml infra/platform/*.yaml

# workflow 檢查
actionlint
```

**文字比對證明不了的事，不寫成看似涵蓋的測試**：部署 job 真的沒有執行該 commit 的腳本、摘要真的不含測試 API 的 ID 或網址、映像真的以 digest 部署，這些靠實際執行 workflow 後檢視 log 與摘要確認；結構上看得出的部分（例如 `deploy` job 沒有任何執行套件管理工具的步驟）仍由 `workflows` 子套件檢查。

## 本機部署測試環境

平常用 Deploy Test workflow 就夠了。下面這些情況才需要在本機部署：

- 第一次建立測試環境，或刪除 stack 後重建（要給定受保護值）；
- 想預演「還沒合併的模板變更」（Deploy Test 固定使用 `main` 的模板）；
- 修改受保護值。

Docker、AWS CLI 與部署指令在主機的 shell 執行（Dev Container 不保證提供 Docker 或 `cfn-lint`），並使用核准的測試身分；Web 的 build 與 preview 則在 Dev Container 執行。

### 部署指令的共同寫法

```bash
aws cloudformation deploy \
  --stack-name <stack 名稱> \
  --template-file infra/<模板>.yaml \
  --parameter-overrides "file://<參數檔>" \
  --capabilities CAPABILITY_NAMED_IAM \
  --role-arn <執行角色 ARN> \
  --no-fail-on-empty-changeset
```

- **`--capabilities CAPABILITY_NAMED_IAM`**：模板會建立有明確名稱的 IAM 角色與政策。CloudFormation 要求部署者明確表示「我知道這會建立有名稱的 IAM 資源」，沒有帶就會拒絕。所有部署（CD、Deploy Test、本機）都要帶。
- **`--role-arn`**：指定由執行角色代為建立資源（測試用 `naver-cfn-exec-test`，正式用 `naver-cfn-exec-prod`）。部署者本身的權限不夠建立這些資源，也不應該夠。
- **`--no-fail-on-empty-changeset`**：沒有變更時視為成功，重複部署不會報錯。
- **參數只能用「一個」`file://` 參數檔**：`--parameter-overrides` 的第一個值是 JSON 檔時，後面再接的 `Key=Value` 會被默默忽略。要多傳映像位址或受保護值，就用 `jq` 把額外參數併進參數檔的**複本**，再傳入複本：

  ```bash
  jq --arg image "$IMAGE_URI" \
     '. + [{ParameterKey: "PythonImageUri", ParameterValue: $image}]' \
     infra/params/test-photo-resources.json > "$WORK_DIR/photo-resources.json"
  ```

- 複本檔可能含受保護值，不要放在 repo 裡。上面的 `jq` 片段只示範怎麼把參數併進複本，實際執行時寫在部署區塊的子 shell 裡。除了「photo-storage 的匯入」（見該節），文件中的部署區塊都把暫存目錄 `WORK_DIR` 放在子 shell（`( … )`）裡：子 shell 結束時（不論成功或失敗）會以 `trap` 刪除暫存目錄；失敗時以失敗的結束狀態結束，後面的部署不會接著執行。嚴格模式（`set -euo pipefail`）只在子 shell 裡生效，不影響終端機；之後區塊或終端機還要沿用的 `export` 與變數設定，則留在子 shell 外面。

### 準備映像

測試 ECR repository 的標籤不可變，所以每次推送都要用新標籤。映像一律建成 `linux/amd64`，關閉 provenance 與 SBOM（Lambda 只接受單一映像的 manifest，不接受 manifest list）。

```bash
export AWS_PROFILE=naver-test-deployer
export AWS_REGION=ap-northeast-1

AWS_ACCOUNT_ID="$(aws sts get-caller-identity --query Account --output text)"
ECR_REGISTRY="${AWS_ACCOUNT_ID}.dkr.ecr.${AWS_REGION}.amazonaws.com"
TEST_EXEC_ROLE_ARN="arn:aws:iam::${AWS_ACCOUNT_ID}:role/naver-cfn-exec-test"
PYTHON_REPOSITORY="test-python-photo-parser"
GO_REPOSITORY="test-go-agent-photo-parser"
IMAGE_TAG="$(git rev-parse --short=12 HEAD)-manual-$(date -u +%Y%m%d%H%M%S)"

aws ecr get-login-password | docker login --username AWS --password-stdin "$ECR_REGISTRY"

# apps/backend/.dockerignore 只讓 Dockerfile、pyproject.toml、uv.lock 與 src/ 進入 build context，
# 本機的 .env（可能還留著舊的 AWS 金鑰）不會被送進去，也就不可能被打包進映像
docker build --platform linux/amd64 --provenance=false --sbom=false \
  -t "${ECR_REGISTRY}/${PYTHON_REPOSITORY}:${IMAGE_TAG}" \
  -f apps/backend/Dockerfile apps/backend
docker build --platform linux/amd64 --provenance=false --sbom=false \
  -t "${ECR_REGISTRY}/${GO_REPOSITORY}:${IMAGE_TAG}" \
  -f apps/backend-go/Dockerfile apps/backend-go

docker push "${ECR_REGISTRY}/${PYTHON_REPOSITORY}:${IMAGE_TAG}"
docker push "${ECR_REGISTRY}/${GO_REPOSITORY}:${IMAGE_TAG}"

# 以 digest 指定映像：標籤可以被改指到別的映像，digest 不行
PYTHON_DIGEST="$(aws ecr describe-images --repository-name "$PYTHON_REPOSITORY" \
  --image-ids "imageTag=${IMAGE_TAG}" --query 'imageDetails[0].imageDigest' --output text)"
GO_DIGEST="$(aws ecr describe-images --repository-name "$GO_REPOSITORY" \
  --image-ids "imageTag=${IMAGE_TAG}" --query 'imageDetails[0].imageDigest' --output text)"
PYTHON_IMAGE_URI="${ECR_REGISTRY}/${PYTHON_REPOSITORY}@${PYTHON_DIGEST}"
GO_IMAGE_URI="${ECR_REGISTRY}/${GO_REPOSITORY}@${GO_DIGEST}"
```

### 第一次建立（或刪除後重建）：給定受保護值

先在 Secrets Manager 準備測試用的 secret（已有就跳過；建立需要 Secrets Manager 權限，權限不足時請帳戶擁有者協助）。內容是 JSON，頂層欄位名稱是 `ANTHROPIC_API_KEY`；金鑰只放在 Secrets Manager，不放進 repo、文件、CloudFormation 參數或輸出。以不顯示的方式讀入金鑰，避免留在 shell 歷史紀錄（需要 `jq`）：

```bash
read -r -s -p "Anthropic 金鑰：" ANTHROPIC_API_KEY_INPUT; echo
aws secretsmanager create-secret --name test/ai-photo-parser/anthropic \
  --secret-string "$(jq -cn --arg key "$ANTHROPIC_API_KEY_INPUT" '{ANTHROPIC_API_KEY: $key}')"
unset ANTHROPIC_API_KEY_INPUT
```

取得受保護值，再依「建立順序」部署四個 stack（`photo-storage` → `photo-resources` → `ai-parser` → `api-gateway`）。四個都要在這裡建立：Deploy Test 只更新既有的 stack，缺任何一個就失敗。`test-photo-storage` 已經以匯入接回時，不要整段執行，做法見「刪除測試 stack」：

```bash
(
  set -euo pipefail
  : "${TEST_EXEC_ROLE_ARN:?請先執行「準備映像」區塊}"
  : "${PYTHON_IMAGE_URI:?請先執行「準備映像」區塊}"
  : "${GO_IMAGE_URI:?請先執行「準備映像」區塊}"
  WORK_DIR="$(mktemp -d)"
  trap 'rm -rf "$WORK_DIR"' EXIT

  TEST_ANTHROPIC_SECRET_ARN="$(aws secretsmanager describe-secret \
    --secret-id test/ai-photo-parser/anthropic --query ARN --output text)"
  read -r -p "測試 Web 預覽的來源（不含路徑，例如 http://localhost:4173）：" TEST_WEB_ORIGIN

  # 1. test-photo-storage：只有 WebOrigin（bucket 的 CORS）
  #    PhotoBucketName 不給，留空由 CloudFormation 產生 bucket 名稱
  jq --arg origin "$TEST_WEB_ORIGIN" \
    '. + [{ParameterKey: "WebOrigin", ParameterValue: $origin}]' \
    infra/params/test-photo-storage.json > "$WORK_DIR/photo-storage.json"
  aws cloudformation deploy \
    --stack-name test-photo-storage \
    --template-file infra/platform/photo-storage.yaml \
    --parameter-overrides "file://$WORK_DIR/photo-storage.json" \
    --capabilities CAPABILITY_NAMED_IAM \
    --role-arn "$TEST_EXEC_ROLE_ARN" \
    --no-fail-on-empty-changeset

  # 2. test-photo-resources：只有映像（bucket 名稱匯入 test-PhotoBucketName）
  jq --arg image "$PYTHON_IMAGE_URI" \
    '. + [{ParameterKey: "PythonImageUri", ParameterValue: $image}]' \
    infra/params/test-photo-resources.json > "$WORK_DIR/photo-resources.json"
  aws cloudformation deploy \
    --stack-name test-photo-resources \
    --template-file infra/photo-resources.yaml \
    --parameter-overrides "file://$WORK_DIR/photo-resources.json" \
    --capabilities CAPABILITY_NAMED_IAM \
    --role-arn "$TEST_EXEC_ROLE_ARN" \
    --no-fail-on-empty-changeset

  # 3. test-ai-parser：映像與 secret ARN（任務服務函式 ARN 匯入 test-JobServiceFunctionArn，這個 export 已由前面的 test-photo-resources 提供）
  jq --arg image "$GO_IMAGE_URI" --arg secret "$TEST_ANTHROPIC_SECRET_ARN" \
    '. + [{ParameterKey: "GoImageUri", ParameterValue: $image},
          {ParameterKey: "AnthropicSecretArn", ParameterValue: $secret}]' \
    infra/params/test-ai-parser.json > "$WORK_DIR/ai-parser.json"
  aws cloudformation deploy \
    --stack-name test-ai-parser \
    --template-file infra/ai-parser.yaml \
    --parameter-overrides "file://$WORK_DIR/ai-parser.json" \
    --capabilities CAPABILITY_NAMED_IAM \
    --role-arn "$TEST_EXEC_ROLE_ARN" \
    --no-fail-on-empty-changeset

  # 4. test-api-gateway：只有 WebOrigin
  jq --arg origin "$TEST_WEB_ORIGIN" \
    '. + [{ParameterKey: "WebOrigin", ParameterValue: $origin}]' \
    infra/params/test-api-gateway.json > "$WORK_DIR/api-gateway.json"
  aws cloudformation deploy \
    --stack-name test-api-gateway \
    --template-file infra/platform/api-gateway.yaml \
    --parameter-overrides "file://$WORK_DIR/api-gateway.json" \
    --capabilities CAPABILITY_NAMED_IAM \
    --role-arn "$TEST_EXEC_ROLE_ARN" \
    --no-fail-on-empty-changeset
)
```

`test-photo-storage` 的 bucket 名稱留空，由 CloudFormation 以 stack 名稱產生；之後 `test-photo-resources` 匯入 `test-PhotoBucketName` 取得它。bucket 的 CORS 來源由 `test-photo-storage` 的 `WebOrigin` 控制，要與 `test-api-gateway` 的 `WebOrigin` 是同一個值（上面第 1 步與第 4 步都傳 `$TEST_WEB_ORIGIN`）。**要接回既有的測試 bucket（例如刪除 stack 之前記下了它的名稱）時，第 1 步不要用 `deploy` 建立，改用資源匯入**：做法與不照做的後果見「重新匯入正式資源」的「photo-storage 的匯入」，`deploy` 只會建立另一個新的空 bucket。

### 之後的更新

把上面 `jq` 裡的 `WebOrigin` 與 `AnthropicSecretArn` 拿掉，**只傳映像參數**（只有 `test-photo-resources` 與 `test-ai-parser` 有映像參數）；`test-photo-storage` 與 `test-api-gateway` 直接傳 `file://infra/params/<stack 名稱>.json` 即可。受保護值會沿用 stack 前值：`WebOrigin`（`test-photo-storage` 與 `test-api-gateway`）與 `AnthropicSecretArn`（`test-ai-parser`），`test-photo-storage` 的 `PhotoBucketName` 也一樣。這也是 Deploy Test workflow 的做法，可用來確認沿用行為：更新後四個 stack 的變更集（沒有程式變更時）應該是「沒有任何變更」，且 bucket 與 API 的 CORS 來源不變。細節見「受保護值」。

### 核對與測試

`naver-test-deployer` 沒有 Lambda 讀取權限。要核對函式設定時，改用 `naver-readonly`（見「確認用的唯讀身分」）：

```bash
# Go 函式的環境變數「名稱」：應有 ANTHROPIC_SECRET_ARN、ANTHROPIC_MODEL、IMAGE_HOSTS、JOB_SERVICE_FUNCTION_NAME，
# 沒有 S3_BUCKET_NAME，而且沒有 ANTHROPIC_API_KEY（只列名稱、不列值）
AWS_PROFILE=naver-readonly aws lambda get-function-configuration \
  --function-name test-ai-parser-go-photo-parser \
  --query 'keys(Environment.Variables)' --output json

# 四個 stack 的狀態
for stack in test-photo-storage test-photo-resources test-ai-parser test-api-gateway; do
  aws cloudformation describe-stacks --stack-name "$stack" --query 'Stacks[0].StackStatus' --output text
done
```

端到端確認請用 Web 預覽：AI 與 Python 兩種模式各貼一篇測試文章，確認都取得照片，並測試打包下載。

### 以 Web 預覽連到測試 API

正式 API 的 CORS 只允許網站自己的來源，本機開發（`pnpm dev` 與 `pnpm preview`）一律連這裡的測試 API，並使用 4173 連接埠（測試 stack 的 `WebOrigin` 是 `http://localhost:4173`）；本機 `.env` 的寫法見 [`apps/web/CLAUDE.md`](../apps/web/CLAUDE.md) 的「開發規範」。**拆除測試環境之前，要先決定本機開發的替代做法**（例如重建測試環境，或另開變更讓 Vite 開發伺服器代轉請求），否則本機沒有瀏覽器可以呼叫的 API。

測試 API 的 ID 只在 `test-api-gateway` 的 Outputs 裡，不要貼進 repo、PR 或公開的 log。在 AWS shell 取得後，只把值帶到 Dev Container 的 Web 終端機：

```bash
aws cloudformation describe-stacks --stack-name test-api-gateway \
  --query 'Stacks[0].Outputs[].[OutputKey,OutputValue]' --output table
```

API 的基底網址是 `https://<ApiId>.execute-api.ap-northeast-1.amazonaws.com`（不含 stage），stage 是 `StageName` 輸出（`test`）。在 Dev Container 的終端機貼入：

```bash
read -r -p "API 基底網址（不含 stage）：" VITE_API_BASE_URL
export VITE_API_BASE_URL VITE_API_STAGE=test
cd apps/web
pnpm build
pnpm preview --host 0.0.0.0 --port 4173 --strictPort
```

Vite 在 build 時讀取這兩個環境變數。網頁的「使用 AI 解析」開關在每個建置都會顯示（預設關閉），不需要任何建置旗標。開啟 preview 後，確認瀏覽器網址的來源與部署時給定的 `WebOrigin` 完全相同，否則 CORS 會擋下請求。

### 輪替 Anthropic 金鑰

輪替時直接為同一個 secret 寫入新版本，不必更換 ARN，也不必重新部署 stack：

```bash
read -r -s -p "新的 Anthropic 金鑰：" NEW_ANTHROPIC_API_KEY; echo
aws secretsmanager put-secret-value \
  --secret-id test/ai-photo-parser/anthropic \
  --secret-string "$(jq -cn --arg key "$NEW_ANTHROPIC_API_KEY" '{ANTHROPIC_API_KEY: $key}')"
unset NEW_ANTHROPIC_API_KEY
```

Go 函式只在初始化時讀取一次金鑰，所以新建立的執行環境才會讀到新值；已經在執行的環境仍使用記憶體中的舊金鑰，直到 Lambda 回收它。**確認新值生效之前，先不要撤銷舊金鑰。** 若 secret 改用自訂的 KMS 金鑰，模板沒有對應權限，需另外替 Go 角色加上對該金鑰的 `kms:Decrypt`（使用 AWS 受管的 `aws/secretsmanager` 金鑰時不需要）。

## 本機操作正式環境與帳戶基礎 stack

正式 stack 平常只由 CD 更新：`prod-photo-storage`、`prod-api-gateway` 與 `prod-web-hosting` 由 Platform CD，`prod-photo-resources` 由 Backend CD，`prod-ai-parser` 由 Backend Go CD。本機操作正式環境只用於：部署帳戶基礎 stack、首次建立 `prod-ai-parser` 與網站主機、重新匯入（含 `prod-photo-storage`）、緊急回復與緊急關閉，一律使用暫時啟用的 `naver-prod-deployer`，並經正式執行角色。讀取檢查用 `naver-readonly`（見「確認用的唯讀身分」）；API Gateway 與網站主機相關 stack 的讀取，以及漂移偵測例外，仍用 `naver-prod-deployer`（原因見同一節）。

### 首次建立 `prod-ai-parser`

Backend Go CD 只更新既有的 `prod-ai-parser`：stack 不存在時，它在推送映像之前就失敗，不會建立（正式參數檔也沒有建立時需要的 `AnthropicSecretArn`）。所以第一次建立（或刪除後重建）由本機完成。前提：

- `prod-photo-resources` 已存在並匯出 `prod-JobServiceFunctionArn`（任務服務函式，`backend-v2.3.2` 起含 Go 呼叫的六個寫入操作）：`prod-ai-parser` 以 `Fn::ImportValue` 匯入它，作為 Go 函式的 `JOB_SERVICE_FUNCTION_NAME` 與角色的呼叫權限；匯入不到時建立會失敗並回滾；
- 帳戶基礎 stack 已經部署（有正式 Go repository，執行角色有 `prod-ai-parser-*` 的範圍，見「部署帳戶基礎 stack」）；
- 正式 secret 已建立，金鑰已由使用者放入（見「正式 secret 的命名規則」）；
- `naver-prod-deployer` 已有上線 AI 解析時新增的政策版本（正式 Go repository 的推送、`prod/` 之下 secret 的 `DescribeSecret`，見「本機操作身分」）。

建立完成後，API 的 AI 路由才能建立或更新（`prod-api-gateway` 匯入 `prod-GoFunctionArn`，順序見「stack 之間的介面與建立順序」）。

```bash
export AWS_PROFILE=naver-prod-deployer
export AWS_REGION=ap-northeast-1

AWS_ACCOUNT_ID="$(aws sts get-caller-identity --query Account --output text)"
ECR_REGISTRY="${AWS_ACCOUNT_ID}.dkr.ecr.${AWS_REGION}.amazonaws.com"
PROD_EXEC_ROLE_ARN="arn:aws:iam::${AWS_ACCOUNT_ID}:role/naver-cfn-exec-prod"
GO_REPOSITORY="$(jq -r '.[] | select(.ParameterKey=="ProdGoEcrRepositoryName") | .ParameterValue' \
  infra/params/naver-account-bootstrap.json)"

(
  set -euo pipefail
  WORK_DIR="$(mktemp -d)"
  trap 'rm -rf "$WORK_DIR"' EXIT

  # 正式 Go repository 的標籤不可變；手動推送的標籤加上 manual，不會和 CD 的標籤相撞
  IMAGE_TAG="$(cat apps/backend-go/VERSION)-$(git rev-parse --short=12 HEAD)-manual-$(date -u +%Y%m%d%H%M%S)"

  # 1. 建置並推送映像（和 CD 相同：linux/amd64、關閉 provenance 與 SBOM，Lambda 不接受 manifest list）
  aws ecr get-login-password | docker login --username AWS --password-stdin "$ECR_REGISTRY"
  docker build --platform linux/amd64 --provenance=false --sbom=false \
    -t "${ECR_REGISTRY}/${GO_REPOSITORY}:${IMAGE_TAG}" \
    -f apps/backend-go/Dockerfile apps/backend-go
  docker push "${ECR_REGISTRY}/${GO_REPOSITORY}:${IMAGE_TAG}"
  GO_DIGEST="$(aws ecr describe-images --repository-name "$GO_REPOSITORY" \
    --image-ids "imageTag=${IMAGE_TAG}" --query 'imageDetails[0].imageDigest' --output text)"

  # 2. 取得正式 secret 的 ARN（只在自己的終端機，不要貼到公開處；`secretsmanager:DescribeSecret` 來自上面新增的政策版本，只限 prod/ 之下的 secret、不能讀取內容）
  read -r -p "正式 secret 的名稱（在 prod/ 底下）：" PROD_SECRET_NAME
  PROD_ANTHROPIC_SECRET_ARN="$(aws secretsmanager describe-secret \
    --secret-id "$PROD_SECRET_NAME" --query ARN --output text)"

  # 3. 以正式參數檔、映像 digest 與 secret ARN 建立 stack（走正式執行角色）
  jq --arg image "${ECR_REGISTRY}/${GO_REPOSITORY}@${GO_DIGEST}" --arg secret "$PROD_ANTHROPIC_SECRET_ARN" \
    '. + [{ParameterKey: "GoImageUri", ParameterValue: $image},
          {ParameterKey: "AnthropicSecretArn", ParameterValue: $secret}]' \
    infra/params/prod-ai-parser.json > "$WORK_DIR/ai-parser.json"
  aws cloudformation deploy \
    --stack-name prod-ai-parser \
    --template-file infra/ai-parser.yaml \
    --parameter-overrides "file://$WORK_DIR/ai-parser.json" \
    --capabilities CAPABILITY_NAMED_IAM \
    --role-arn "$PROD_EXEC_ROLE_ARN" \
    --no-fail-on-empty-changeset

  # 4. 確認：stack 狀態，以及函式的環境變數「名稱」（只列名稱、不列值）：應有 ANTHROPIC_SECRET_ARN、ANTHROPIC_MODEL、
  #    IMAGE_HOSTS、JOB_SERVICE_FUNCTION_NAME，沒有 S3_BUCKET_NAME，而且沒有 ANTHROPIC_API_KEY
  aws cloudformation describe-stacks --stack-name prod-ai-parser --query 'Stacks[0].StackStatus' --output text
  aws lambda get-function-configuration --function-name prod-ai-parser-go-photo-parser \
    --query 'keys(Environment.Variables)' --output json

  # 注意：前面任一行失敗時，子 shell 會在這裡之前結束，步驟 5 不會執行；先解決原因，再手動執行步驟 5
  # 5. 開啟 termination protection（與其他正式 stack 相同；只擋刪除，不影響之後 Backend Go CD 的更新）
  aws cloudformation update-termination-protection --enable-termination-protection --stack-name prod-ai-parser
)
```

之後 Go 的更新交給 Backend Go CD，不再傳 `AnthropicSecretArn`。要**修改** secret 的 ARN（例如換成另一個 secret），只能在本機部署時明確傳入新值，不經 CD。

### 首次建立網站主機

依序建立三個 stack，每一步都先給使用者看過內容並取得同意。這些步驟已在 2026-12-25 切換網域之前執行完成，當時沒有使用者連到新的主機。現在 `naver-blog.leoho.app` 由 `prod-web-hosting` 提供，對它的任何操作都會直接影響使用者。

前提：帳戶擁有者已讓 `naver-prod-deployer` 能操作 `naver-web-account-bootstrap` 與 `us-east-1` 的 `prod-web-certificate`（含它的 ACM 憑證）。

```bash
export AWS_PROFILE=naver-prod-deployer
export AWS_REGION=ap-northeast-1
AWS_ACCOUNT_ID="$(aws sts get-caller-identity --query Account --output text)"
PROD_EXEC_ROLE_ARN="arn:aws:iam::${AWS_ACCOUNT_ID}:role/naver-cfn-exec-prod"
```

**1. 部署權限 `naver-web-account-bootstrap`**：和帳戶基礎 stack 一樣不帶 `--role-arn`，先只建立變更集。

```bash
aws cloudformation deploy \
  --stack-name naver-web-account-bootstrap \
  --template-file infra/web-account-bootstrap.yaml \
  --parameter-overrides file://infra/params/naver-web-account-bootstrap.json \
  --capabilities CAPABILITY_NAMED_IAM \
  --no-execute-changeset
```

以 `describe-change-set` 確認只新增一個政策與一個角色，再執行變更集並開啟 termination protection（檢視與執行的指令見「部署帳戶基礎 stack」）：

```bash
aws cloudformation wait stack-create-complete --stack-name naver-web-account-bootstrap
aws cloudformation update-termination-protection --enable-termination-protection \
  --stack-name naver-web-account-bootstrap
```

**2. 憑證 `prod-web-certificate`**：在 `us-east-1`，同樣不帶 `--role-arn`。stack 會停在 `CREATE_IN_PROGRESS`，直到憑證驗證完成。

```bash
aws cloudformation create-stack --region us-east-1 \
  --stack-name prod-web-certificate \
  --template-body file://infra/web-certificate.yaml \
  --parameters file://infra/params/prod-web-certificate.json

# 等一兩分鐘再查驗證記錄；結果只有名稱與值，不含帳號 ID
CERTIFICATE_ARN="$(aws cloudformation describe-stack-resource --region us-east-1 \
  --stack-name prod-web-certificate --logical-resource-id WebCertificate \
  --query StackResourceDetail.PhysicalResourceId --output text)"
aws acm describe-certificate --region us-east-1 --certificate-arn "$CERTIFICATE_ARN" \
  --query 'Certificate.DomainValidationOptions[0].ResourceRecord' --output table
```

由網域擁有者在 Cloudflare 新增這筆 CNAME，**Proxy status 選 DNS only**。驗證通過後確認憑證狀態是 `ISSUED`，再開啟 termination protection：

```bash
aws cloudformation wait stack-create-complete --region us-east-1 --stack-name prod-web-certificate
aws acm describe-certificate --region us-east-1 --certificate-arn "$CERTIFICATE_ARN" \
  --query Certificate.Status --output text
aws cloudformation update-termination-protection --region us-east-1 --enable-termination-protection \
  --stack-name prod-web-certificate
```

**這筆驗證記錄要一直留在 Cloudflare**：ACM 每次自動續簽都會再檢查，刪掉的話憑證會在到期後失效，網站就打不開。

**3. 網站主機 `prod-web-hosting`**：經正式執行角色建立，憑證 ARN 只在這一次給定，之後的部署省略，沿用 stack 上的值。

```bash
(
  set -euo pipefail
  WORK_DIR="$(mktemp -d)"
  trap 'rm -rf "$WORK_DIR"' EXIT

  CERTIFICATE_ARN="$(aws cloudformation describe-stacks --region us-east-1 --stack-name prod-web-certificate \
    --query "Stacks[0].Outputs[?OutputKey=='CertificateArn'].OutputValue | [0]" --output text)"
  jq --arg certificate "$CERTIFICATE_ARN" \
    '. + [{ParameterKey: "CertificateArn", ParameterValue: $certificate}]' \
    infra/params/prod-web-hosting.json > "$WORK_DIR/web-hosting.json"
  aws cloudformation deploy \
    --stack-name prod-web-hosting \
    --template-file infra/platform/web-hosting.yaml \
    --parameter-overrides "file://$WORK_DIR/web-hosting.json" \
    --role-arn "$PROD_EXEC_ROLE_ARN"
  aws cloudformation update-termination-protection --enable-termination-protection --stack-name prod-web-hosting
)
```

切換網域之前，用正式網域的名稱直接連到 distribution 來測試（`curl` 會照常檢查憑證）：

```bash
DISTRIBUTION_DOMAIN="$(aws cloudformation describe-stacks --stack-name prod-web-hosting \
  --query "Stacks[0].Outputs[?OutputKey=='DistributionDomainName'].OutputValue | [0]" --output text)"
curl -sS -i --connect-to "naver-blog.leoho.app:443:${DISTRIBUTION_DOMAIN}:443" \
  https://naver-blog.leoho.app/api/not-a-route
```

**現在不要上傳測試用的 `index.html`**：它會直接取代正式網站的首頁，直到 Web CD 部署新的版號。只有網站主機重建之後、還沒有使用者連到它時才可以，而且要加 `--cache-control no-cache`（`aws s3 cp index.html "s3://<bucket 名稱>/index.html" --cache-control no-cache`）：沒有這個標頭的檔案，CloudFront 會快取一天，之後發布的正式網站會被測試頁蓋住。

建立失敗時，新建的資源會回滾刪除；補上原因後，先刪除停在 `ROLLBACK_COMPLETE` 的 stack 再重試（見「建立失敗的 stack」，`--role-arn` 換成 `$PROD_EXEC_ROLE_ARN`；憑證與權限的 stack 不帶 `--role-arn`，憑證的刪除與等待指令都要加 `--region us-east-1`）。

### 部署帳戶基礎 stack

任何對 `infra/account-bootstrap.yaml` 或 `infra/params/naver-account-bootstrap.json` 的變更，都要在合併後由本機部署（CD 沒有這個 stack 的權限，也不該有）：

```bash
export AWS_PROFILE=naver-prod-deployer
export AWS_REGION=ap-northeast-1

# 先只建立變更集，不執行
aws cloudformation deploy \
  --stack-name naver-account-bootstrap \
  --template-file infra/account-bootstrap.yaml \
  --parameter-overrides file://infra/params/naver-account-bootstrap.json \
  --capabilities CAPABILITY_NAMED_IAM \
  --no-execute-changeset
```

輸出會顯示變更集的名稱（ARN）。用下面的指令逐項檢查，確認只有預期的變更：

```bash
aws cloudformation describe-change-set --change-set-name <變更集 ARN> \
  --query 'Changes[].ResourceChange.[Action,LogicalResourceId,ResourceType,Replacement]' --output table
```

沒問題才執行：

```bash
aws cloudformation execute-change-set --change-set-name <變更集 ARN>
aws cloudformation describe-stacks --stack-name naver-account-bootstrap \
  --query 'Stacks[0].[StackStatus,EnableTerminationProtection]' --output text
```

注意事項：

- 這個 stack **不帶 `--role-arn`**：由 `naver-prod-deployer` 自己的權限建立與修改角色。
- 變更集中，部署角色可能出現「Modify」但 `Replacement` 是 `False`、起因是執行角色的 `Arn`：部署角色的政策以 `!GetAtt` 引用執行角色的 ARN，ARN 沒有改變，屬於正常現象。
- **模板大小**：直接送出模板（`--template-file`）的上限是 51,200 位元組，這份模板目前 51,025 位元組（加入正式 Go 的範圍與 `prod-photo-resources-*` 的範圍時，都只精簡了 YAML 註解；加入非同步呼叫設定的權限時沒有精簡，多了三行動作並加長兩處註解），離上限只剩 175 位元組；`infra/contract/account` 的測試守門，超過會讓測試失敗。超過時先考慮精簡模板；不得已才改成經 S3 上傳（需要一個暫存 bucket 與對應權限）。
- stack 的 termination protection 必須維持開啟。
- 輸出（`describe-stacks` 的 Outputs）含部署角色 ARN、執行角色 ARN 與四個 repository 網址，含帳號 ID，只在自己的終端機看。
- **正式 Go repository 是帳戶基礎 stack 新建的**（不是匯入既有的）：部署前，`naver-prod-deployer` 的政策 `NaverProdDeployerPolicy` 要先由帳戶擁有者以 `--profile naver-root` 新增政策版本（見「本機操作身分」），否則它沒有 `ecr:CreateRepository`，變更集執行時會因權限不足而失敗。
- **正式執行角色依名稱前綴放行 `prod-photo-resources-*` 與 `prod-ai-parser-*`**：打包服務、任務服務與 Go 的函式、角色、日誌群組，名稱都由 stack 名稱組成，涵蓋在前綴之內，新增同類的函式不必改帳戶基礎模板。`prod-photo-resources-` 的範圍有四處：函式管理（含帶版本或別名的 ARN）、`iam:PassRole`（只能交給 `lambda.amazonaws.com`）、角色管理（含內嵌政策的 `iam:PutRolePolicy` 與 `iam:DeleteRolePolicy`，不含受管政策與權限邊界的動作）、`/aws/lambda/prod-photo-resources-*` 的日誌群組。其餘的 Python 資源（照片函式的函式、角色、政策與日誌群組）逐一列名。測試執行角色涵蓋 `test-*`。
- **兩個執行角色可以管理非同步呼叫設定**：`ManageProdFunction`、`ManageProdPrefixedFunctions` 與 `ManageTestFunctions` 有 `lambda:*FunctionEventInvokeConfig`。這個萬用字元只對到非同步呼叫設定的四個動作（Put、Update、Delete、Get），用它而不逐一列出，是因為模板大小快到上限。要收回這個權限，先確認兩個模板都已經沒有 `AWS::Lambda::EventInvokeConfig`，否則之後移除設定的 stack 更新會因權限不足失敗。替新的函式加上這個設定之前，先由 `naver-prod-deployer` 以 `aws lambda list-function-event-invoke-configs --function-name <函式名稱>` 確認它沒有在模板之外設定過：已有設定時，CloudFormation 建立同一個設定會失敗（`naver-readonly` 沒有這個查詢的權限）。

### 驗證與漂移偵測

「漂移」指 AWS 上實際的設定與 stack 記錄的模板不一致（例如有人在主控台改了設定）。**漂移偵測只比對模板有寫出的屬性**，模板沒寫的非預設值看不出來；另外 `AWS::ApiGatewayV2::Integration` 不支援漂移偵測，要用 `aws apigatewayv2 get-integrations --api-id <API ID>` 自己逐項比對。`prod-web-hosting` 還沒做過漂移偵測：`naver-prod-deployer` 的政策沒有 CloudFront 的讀取權限，要由擁有者先補上（依政策內容判斷，未實測）。

```bash
STACK=prod-photo-resources   # 或 prod-photo-storage、prod-api-gateway、prod-ai-parser、naver-account-bootstrap
DRIFT_ID="$(aws cloudformation detect-stack-drift --stack-name "$STACK" \
  --query StackDriftDetectionId --output text)"
aws cloudformation describe-stack-drift-detection-status \
  --stack-drift-detection-id "$DRIFT_ID" --query '[DetectionStatus,StackDriftStatus]' --output text
# 狀態為 DETECTION_COMPLETE 後，列出有差異的資源（IN_SYNC 代表沒有差異）
aws cloudformation describe-stack-resource-drifts --stack-name "$STACK" \
  --stack-resource-drift-status-filters MODIFIED DELETED
```

正式 API 的 ID 已在 `infra/params/naver-account-bootstrap.json`（公開值），不需要另外記：

```bash
PROD_API_ID="$(jq -r '.[] | select(.ParameterKey=="ProdApiId") | .ParameterValue' \
  infra/params/naver-account-bootstrap.json)"
PROD_FUNCTION="$(jq -r '.[] | select(.ParameterKey=="PythonFunctionName") | .ParameterValue' \
  infra/params/prod-photo-resources.json)"

# 正式 API 的路由應該與「API 路由一覽」相同
aws apigatewayv2 get-routes --api-id "$PROD_API_ID" --query 'Items[].RouteKey'

# AI 路由的節流：stage 的 RouteSettings 應只有 POST /api/photos/agent 一項，每秒 2 個請求、突發 5 個
PROD_STAGE="$(jq -r '.[] | select(.ParameterKey=="StageName") | .ParameterValue' infra/params/prod-api-gateway.json)"
aws apigatewayv2 get-stage --api-id "$PROD_API_ID" --stage-name "$PROD_STAGE" --query RouteSettings

# 函式沒有 Function URL：應回報找不到設定（ResourceNotFoundException）
aws lambda get-function-url-config --function-name "$PROD_FUNCTION"

# 函式的資源政策：principal 只應該有 apigateway.amazonaws.com，不應該有 *
aws lambda get-policy --function-name "$PROD_FUNCTION" --query Policy --output text \
  | jq '.Statement[].Principal'
```

**確認部署中的模板是哪個 commit 的**：以 `naver-readonly` 取出 stack 部署中的模板，和那個 commit 的模板比對，沒有輸出就是相同。CloudFormation 保存的模板裡，中文這類非 ASCII 字元都已變成 `?`（2026-12-19 以 `naver-readonly` 查三個正式 stack 確認），所以比對前先把 repo 模板的非 ASCII 字元同樣換成 `?`（下面的 `perl`），不換的話每一行中文註解都會被列成差異；`diff -B` 忽略結尾空行的差異。下面以 `prod-api-gateway` 為例，其他 stack 換掉名稱與模板路徑（`prod-photo-storage` 是 `infra/platform/photo-storage.yaml`、`prod-photo-resources` 是 `infra/photo-resources.yaml`、`prod-ai-parser` 是 `infra/ai-parser.yaml`、`prod-web-hosting` 是 `infra/platform/web-hosting.yaml`，但它的 `--profile` 要改用暫時啟用的 `naver-prod-deployer`）：

```bash
diff -B \
  <(aws cloudformation get-template --stack-name prod-api-gateway \
    --profile naver-readonly --region ap-northeast-1 --query TemplateBody --output text) \
  <(git show <commit 或 tag>:infra/platform/api-gateway.yaml | perl -CS -pe 's/[^\x00-\x7F]/?/g')
```

Python 與 Go 還要看映像：stack 的參數 `PythonImageUri`、`GoImageUri` 記著目前使用的映像。以目前的模板搭配舊映像回復過時，模板與映像可能來自不同的 commit，兩者都要比對。

## 重新匯入正式資源

「匯入」是把已經存在的資源交給 stack 管理，不重建、不停機、API 網址與 bucket 內的資料都不變。適用情境：正式 stack 不見了（例如被誤刪，資源因 `Retain` 保留下來）、或要把資源重新接管。正式 stack 的第一次接管用的就是同一套做法（先匯入並對齊，再套用差異）；2026-12-09 照片 bucket 搬到 photo-storage 時，`prod-photo-storage` 與 `test-photo-storage` 也是這樣建立的（見下方「photo-storage 的匯入」）。

原則：**先讓模板的正式那一側與 AWS 上的現況完全一致，再匯入，再套用差異**。CloudFormation 不會檢查模板與實際設定是否一致，所以一致性要靠自己確認。

**匯入的順序**依 stack 之間的依賴（見「stack 之間的介面與建立順序」）：先 `prod-photo-storage`（bucket 與它的 export），再 `prod-photo-resources`（Python 函式的 stack，匯入 bucket 名稱），接著 `prod-ai-parser`（Go 函式的 stack，只匯入 `prod-photo-resources` 的任務服務函式 ARN，所以一定在 `prod-photo-resources` 之後），最後 `prod-api-gateway`（匯入任務服務、打包服務與 Go 函式三個函式的 ARN）。bucket 屬於 photo-storage 模板（`infra/platform/photo-storage.yaml`），所以匯入 bucket 的對象是 `prod-photo-storage`（測試是 `test-photo-storage`），不是 `prod-photo-resources`；`prod-photo-resources` 只有函式、角色、政策與日誌群組。photo-storage 有幾個和其他 stack 不同的地方，見下方「photo-storage 的匯入」。

1. **盤點現況**（以 `naver-prod-deployer` 唯讀；HTTP API 的設定 `naver-readonly` 讀不到，其他項目也可以改用 `naver-readonly`）：HTTP API（路由、整合的 payload 版本與逾時與位址、CORS、stage、標籤）、Lambda（映像 digest、`ImageConfig`、記憶體、逾時、`EphemeralStorage`、`Architectures`、`LoggingConfig`、環境變數名稱、`EventInvokeConfig`、保留並行數、執行角色與資源政策）、執行角色與附加的所有政策、S3（生命週期、CORS、公開存取封鎖、加密、版本控制、bucket 政策）、日誌群組保留天數。**模板必須寫出所有與預設值不同的屬性**，否則漂移偵測看不到。
2. **準備匯入用的模板**：以 repo 上目前的模板為基礎，在 **repo 外**複製一份並做機械式修改：
   - 刪除 `Outputs` 區段（匯入那一次不能新增或修改 Outputs）；
   - 每個資源都要有 `DeletionPolicy`（任何值皆可，用 `Retain` 最安全）；
   - 把模板裡的 `Fn::ImportValue` 換成以實際值組成的寫法，因為 stack 不在時 export 也不存在：API 整合與呼叫權限裡的函式 ARN，換成以 `!Sub` 組成的 ARN；後端模板裡的 bucket 名稱（打包服務函式與任務服務函式的 `S3_BUCKET_NAME`，以及這兩支函式角色的 S3 權限；後端 3.0.2 起照片函式與它的受管政策沒有這些），換成實際的 bucket 名稱，權限的 ARN 以 `!Sub` 組成（例如 `arn:${AWS::Partition}:s3:::<bucket 名稱>/jobs/*`）；Go 的任務服務函式 ARN（函式的 `JOB_SERVICE_FUNCTION_NAME` 與角色 `InvokeJobService` 的 Resource）同理，換成以 `!Sub` 組成的實際 ARN。最後一步套用正式模板時會改回 `Fn::ImportValue`，值不變，不會替換；
   - 不含 AWS 上已經不存在的資源（匯入只能接管現有的資源）：例如 AI 路由、整合與呼叫權限在 AWS 上不存在時，從匯入用模板拿掉，並同步拿掉 stage 的 `DependsOn` 對 AI 路由的依賴與 `RouteSettings`，留到第 6 步的更新由正式模板建立。
3. **準備 resources-to-import 檔**（放在 repo 外，含識別值）：一個 JSON 清單，每個要匯入的資源一筆：

   ```json
   [
     {
       "ResourceType": "AWS::S3::Bucket",
       "LogicalResourceId": "PhotoBucket",
       "ResourceIdentifier": {"BucketName": "<PhotoBucketName 參數值>"}
     }
   ]
   ```

   這個 `PhotoBucket` 的範例屬於 `prod-photo-storage`（匯入用模板是 photo-storage 模板的複本），不屬於 `prod-photo-resources`；匯入 `prod-photo-resources` 的是函式、角色、兩個受管政策與日誌群組。

   各資源類型需要的識別欄位名稱不同，可用 `aws cloudformation get-template-summary --template-body file://<匯入用模板>` 輸出的 `ResourceIdentifierSummaries` 查詢。
4. **建立並執行 `IMPORT` 變更集**：依上面的順序，先對 `prod-photo-storage` 做，再對 `prod-photo-resources`、`prod-ai-parser`，最後對 `prod-api-gateway`。`PythonImageUri` 與 `GoImageUri` 要填現有函式的映像 digest（`aws lambda get-function --function-name <函式名稱> --query Code.ResolvedImageUri`）。下面以 `prod-photo-resources` 為例，換成其他 stack 時，`--stack-name`、模板與參數檔都跟著換。

   ```bash
   aws cloudformation create-change-set \
     --stack-name prod-photo-resources \
     --change-set-name import-<日期> \
     --change-set-type IMPORT \
     --template-body file://<匯入用模板> \
     --parameters file://<帶 PythonImageUri 的參數檔複本> \
     --resources-to-import file://<resources-to-import 檔> \
     --capabilities CAPABILITY_NAMED_IAM \
     --role-arn <正式執行角色 ARN>
   aws cloudformation describe-change-set --stack-name prod-photo-resources --change-set-name import-<日期>
   aws cloudformation execute-change-set --stack-name prod-photo-resources --change-set-name import-<日期>
   ```

   檢視變更集時，應該只有「匯入」，沒有建立、刪除或修改其他資源。匯入失敗不影響正式資源；以保留資源的方式刪除失敗的 stack 後重試。
5. **漂移偵測並對齊**：匯入後執行漂移偵測（見上一節）；有差異就修正模板的正式那一側並更新，直到沒有差異。整合不支援漂移偵測，以盤點結果逐項比對。
6. **套用最終模板**：以 repo 上正式的模板與參數檔，用 `aws cloudformation deploy`（`--role-arn` 指定正式執行角色，`PythonImageUri` 與匯入時相同）更新。這次的變更集**只應該包含預期的差異**：加入 `Outputs` 與 export、把刪除政策改回最終值、整合改以 `Fn::ImportValue` 取得函式 ARN、Python 模板改以 `Fn::ImportValue` 取得 bucket 名稱（值都不變，不會替換）等。出現預期以外的差異就不要執行，回到對齊步驟。
7. **開啟 termination protection**：

   ```bash
   aws cloudformation update-termination-protection --enable-termination-protection --stack-name prod-photo-storage
   aws cloudformation update-termination-protection --enable-termination-protection --stack-name prod-photo-resources
   aws cloudformation update-termination-protection --enable-termination-protection --stack-name prod-ai-parser
   aws cloudformation update-termination-protection --enable-termination-protection --stack-name prod-api-gateway
   ```

注意：

- **匯入期間暫停合併會 bump 版號的 PR**，避免 CD 在 stack 處於匯入狀態時部署：匯入 `prod-photo-resources` 時，暫停會 bump 後端版號（`apps/backend/pyproject.toml`）的 PR；匯入 `prod-ai-parser` 時，暫停會 bump `apps/backend-go/VERSION` 的 PR；匯入 `prod-photo-storage` 或 `prod-api-gateway` 時，暫停會 bump `infra/platform/VERSION` 的 PR，原因相同。匯入 `prod-photo-storage` 時另外要暫停合併其他 PR（見下方「photo-storage 的匯入」）。
- 受管政策 `PythonPolicyName` 的版本數上限是 5。實測（2026-12-02）：CloudFormation 更新政策內容時會新增一個版本並設為預設，**保留上一個版本、刪除更早的版本**，所以由 CloudFormation 管理後，版本數維持在 2 個（匯入後第一次更新時 `naver-blog-downloader-async-policy` 從 v13 變成 v14、v13；`naver-test-boundary` 從 v1、v2 變成 v2、v3）。版本上限只會在 stack 之外另外建立版本時碰到，例如匯入前這份政策已有 5 個版本。匯入或重新匯入前先檢查版本數，已滿就先刪除非預設的舊版本（預設版本不動；`naver-prod-deployer` 沒有刪除版本的權限，由帳戶擁有者以 root 執行）：

  ```bash
  aws iam list-policy-versions --policy-arn <政策 ARN> --query 'Versions[].[VersionId,IsDefaultVersion]' --output table
  aws iam delete-policy-version --policy-arn <政策 ARN> --version-id <非預設的版本 ID>
  ```

- 不要使用 drift-aware change set（`REVERT_DRIFT`）：它會把模板沒寫到的實際值改回模板值，並移除 stack 外附加的政策，風險比上面「先對齊再套用」更高。
- 帳戶基礎 stack 用同一套做法接管 ECR repository：先匯入三個既有的 repository（正式 Python、測試 Python、測試 Go），再以下一次更新加入角色、邊界、輸出與新建的正式 Go repository。

### photo-storage 的匯入

`prod-photo-storage` 與 `test-photo-storage` 就是用上面的做法建立的：2026-12-09 照片 bucket 從 `prod-photo-resources`、`test-photo-resources` 放手之後，以資源匯入接管**同一個** bucket，名稱、物件與設定都沒有改變。之後 stack 不見了要接回，也走同一套做法。和上面的通用步驟不同的地方：

- **匯入用的模板**：以 repo 上的 `infra/platform/photo-storage.yaml` 為基礎，在 repo 外複製一份，只做兩項機械式修改：刪除 `Outputs`（匯入那一次不能新增輸出）、`PhotoBucket` 的 `DeletionPolicy` 改成 `Retain`。這份模板沒有 `Fn::ImportValue`，不需要換成 `!Sub`。
- **resources-to-import 檔**：`ResourceType` 是 `AWS::S3::Bucket`，`LogicalResourceId` 是 `PhotoBucket`，`ResourceIdentifier.BucketName` 是實際的 bucket 名稱（格式見上面的步驟 3）。
- **參數**：正式環境直接用 `infra/params/prod-photo-storage.json`（`PhotoBucketName` 已經是 `naver-blog-download-jobs`）。**測試環境要在本機另外給定實際的 bucket 名稱與 `WebOrigin`**，兩個值都不寫進 repo（名稱是刪除 stack 前記下的，見「刪除測試 stack」）：

  ```bash
  read -r -p "測試 bucket 的名稱：" TEST_PHOTO_BUCKET_NAME
  read -r -p "測試 Web 預覽的來源（例如 http://localhost:4173）：" TEST_WEB_ORIGIN
  # 這份複本不放進子 shell：下面的 IMPORT 變更集與套用最終模板都要沿用它，全部完成後見下方「刪除複本」
  WORK_DIR="$(mktemp -d)"
  jq --arg bucket "$TEST_PHOTO_BUCKET_NAME" --arg origin "$TEST_WEB_ORIGIN" \
    '. + [{ParameterKey: "PhotoBucketName", ParameterValue: $bucket},
          {ParameterKey: "WebOrigin", ParameterValue: $origin}]' \
    infra/params/test-photo-storage.json > "$WORK_DIR/photo-storage.params.json"
  ```

- **建立並執行 `IMPORT` 變更集**：`--stack-name` 是 `prod-photo-storage`（測試是 `test-photo-storage`），`--role-arn` 指定該環境的執行角色（正式 `naver-cfn-exec-prod`，測試 `naver-cfn-exec-test`）。檢視變更集時，只能有一項「匯入 `PhotoBucket`」。
- **漂移偵測，`PhotoBucket` 必須是 `IN_SYNC`**（做法見「驗證與漂移偵測」）：有差異就**不要補 export**，先修正模板（另開 PR 合併到 `main`，平台版號先不 bump，避免 Platform CD 在匯入進行中部署）並以一般更新對齊，直到沒有差異。
- **補上 export**：沒有差異之後，以 repo 上**未修改**的模板、同一個參數檔（測試環境用同一份帶實際值的複本）與同一個執行角色執行 `aws cloudformation deploy`。這次的變更集只應該有 `PhotoBucket` 的 `DeletionPolicy` 修改（改回 `RetainExceptOnCreate`）與加入輸出和 export，不應該有替換或屬性修改；出現預期以外的差異就不要執行。再部署一次應該回報沒有變更。
- **正式環境最後開啟 termination protection**（見上面的步驟 7）。
- **正式匯入期間暫停合併其他 PR**：從匯入開始到補上 export、開啟 termination protection 並停用 `naver-prod-deployer` 之間，bucket 在匯入完成之前不受任何 stack 管理，`prod-PhotoBucketName` 也還沒有 export，`prod-photo-resources` 這段期間的更新會失敗。所以不要改 bucket 的設定，也不要合併其他 PR（不只是會 bump `infra/platform/VERSION` 的），到全部完成之後才恢復。
- **刪除複本**：測試環境的 IMPORT 變更集（上面的步驟 4）與套用最終模板（步驟 6）都要沿用這份複本，所以這個區塊的 `WORK_DIR` 不放進子 shell。全部完成之後，在同一個終端機執行 `rm -rf "$WORK_DIR"`。

**不要用 `aws cloudformation deploy` 直接建立 `prod-photo-storage` 或 `test-photo-storage`**，bucket 已經存在時一律以資源匯入建立。Platform CD 與 Deploy Test 會先確認 stack 存在才更新，不會代為建立；在本機執行則沒有這道檢查，stack 不存在時 `deploy` 會直接建立。兩個環境的後果不同：

- **正式**：`infra/params/prod-photo-storage.json` 寫了 `naver-blog-download-jobs`，建立會因名稱重複而失敗，stack 停在 `ROLLBACK_COMPLETE`（推論，未實測）；部署角色沒有 `DeleteStack`，要以 `naver-prod-deployer` 刪除後改用匯入。
- **測試**：`infra/params/test-photo-storage.json` 沒有 bucket 名稱，參數預設是空字串，模板會讓 CloudFormation 產生名稱，所以建立會**成功**：另外產生一個新的空 bucket，沒有給 `WebOrigin` 時也沒有 CORS，並把它的名稱匯出成 `test-PhotoBucketName`。這不會報錯，卻會讓兩個測試函式改用這個空 bucket，原本的測試 bucket 也無法再匯入同名的 stack。發生時要先刪除這個 stack 與新產生的空 bucket（做法見「刪除測試 stack」與「清除保留下來的資源」），再照上面的程序重做。

## 刪除政策與清除保留資源

**核心設計：誤刪 stack 不應該連資料一起消失。**

| 資源性質 | 資源 | `DeletionPolicy` | `UpdateReplacePolicy` | 效果 |
| --- | --- | --- | --- | --- |
| 持有資料或對外識別 | S3 bucket、HTTP API 與 stage、Lambda 函式、IAM 角色與受管政策、日誌群組、網站的 distribution 與憑證，以及 distribution 使用中的存取控制、CloudFront Function 與 bucket 政策 | `RetainExceptOnCreate` | `Retain` | 已存在的資源在 stack 被刪除或被替換時都保留；只有「建立這個資源的那一次操作失敗並回滾」時才會被刪除，所以建立失敗不留殘骸，下一次可以重新建立 |
| 持有資料，以匯入接管 | 三個既有的 ECR repository（正式 Python、測試 Python、測試 Go） | `Retain` | `Retain` | 刪除 stack 或替換資源時映像都保留 |
| 持有資料，新建 | 正式 Go ECR repository | `RetainExceptOnCreate` | `Retain` | 已存在時刪除 stack 或替換資源，映像都保留；只有建立它的那次更新失敗回滾時才會被刪除（所以 `naver-prod-deployer` 需要刪除這個 repository 的權限） |
| 可由模板重建的附屬資源 | 路由、整合、`AWS::Lambda::Permission`（`AWS::Lambda::Url` 若再出現也一樣） | 預設（刪除） | 預設 | 從模板刪掉的路由或權限，會真的從 AWS 移除；替換呼叫權限也不會留下舊授權 |

對匯入接管的正式資源，`RetainExceptOnCreate` 的效果等同 `Retain`。分類表由 `infra/contract` 的一致性測試檢查。

**防誤刪的另一半在來源阻擋**：

- 正式 stack（`prod-photo-storage`、`prod-photo-resources`、`prod-api-gateway`、`prod-ai-parser`）與帳戶基礎 stack 開啟 termination protection（`prod-ai-parser` 在首次建立之後開啟，見「首次建立 `prod-ai-parser`」；`prod-photo-storage` 在匯入並補上 export 之後開啟，見「重新匯入正式資源」）；網站的三個 stack（`prod-web-hosting`、`prod-web-certificate`、`naver-web-account-bootstrap`）在首次建立時開啟；
- 部署角色與執行角色都沒有 `cloudformation:DeleteStack`。

要真的刪除正式 stack，必須由有權限的人先關閉 termination protection（`aws cloudformation update-termination-protection --no-enable-termination-protection`），且資源因為 `Retain` 仍會留下。這是刻意的設計，不要為了方便而放寬。

### 刪除測試 stack

測試 stack 沒有 termination protection，可以用 `naver-test-deployer` 刪除，但要依反向順序（`api-gateway` → `ai-parser` → `photo-resources` → `photo-storage`）：CloudFormation 不允許刪除還被匯入的 export，`photo-storage` 的 `<環境>-PhotoBucketName` 只被 `photo-resources` 匯入，所以最後才能刪。**先記下之後要用的識別值**（刪除後就查不到了）：測試 bucket 因保留政策不會隨 stack 刪除，但它的名稱只存在 `test-photo-storage` 上，沒有記下來，就找不回它，也無法再接回新的 stack：

```bash
export AWS_PROFILE=naver-test-deployer
export AWS_REGION=ap-northeast-1
AWS_ACCOUNT_ID="$(aws sts get-caller-identity --query Account --output text)"
TEST_EXEC_ROLE_ARN="arn:aws:iam::${AWS_ACCOUNT_ID}:role/naver-cfn-exec-test"

# 先記下 bucket 名稱與 API ID（只在自己的終端機，不要貼到公開處）
# bucket 屬於 test-photo-storage，名稱讀它的輸出（見「受保護值」）
TEST_BUCKET="$(aws cloudformation describe-stacks --stack-name test-photo-storage \
  --query "Stacks[0].Outputs[?OutputKey=='PhotoBucketName'].OutputValue | [0]" --output text)"
TEST_API_ID="$(aws cloudformation describe-stacks --stack-name test-api-gateway \
  --query "Stacks[0].Outputs[?OutputKey=='ApiId'].OutputValue | [0]" --output text)"

# test-photo-storage 的 export 被 test-photo-resources 匯入，所以最後才刪
for stack in test-api-gateway test-ai-parser test-photo-resources test-photo-storage; do
  aws cloudformation delete-stack --stack-name "$stack" --role-arn "$TEST_EXEC_ROLE_ARN"
  aws cloudformation wait stack-delete-complete --stack-name "$stack"
done
```

刪除後重建測試環境有兩條路，都在本機執行；四個 stack 都重建好之前，Deploy Test 會在更新之前失敗，不會代為建立。

- **不需要接回原本的 bucket**（測試資料一天內就會到期）：照「本機部署測試環境」的「第一次建立」建立新的 bucket（那裡的第 1 步會給定 `WebOrigin`），再依下一節清掉舊的 bucket。
- **要接回原本的 bucket**：用上面記下的名稱，以資源匯入建立 `test-photo-storage`（做法見「重新匯入正式資源」的「photo-storage 的匯入」），不要清除那個 bucket。匯入完成之後，其餘三個 stack 照「第一次建立」的第 2 到 4 步建立，**略過第 1 步**：那一步是用來建立新的 bucket。它和其他步驟在同一個程式區塊，所以不要整段執行，先刪掉第 1 步的 `jq` 與 `aws cloudformation deploy` 兩個指令再執行。

### 清除保留下來的資源

因為上面的刪除政策，刪除 stack 之後這些測試資源**仍然存在**。測試資源的名稱由 stack 名稱衍生，所以**用同樣的 stack 名稱重建之前必須先清掉**，否則會因為名稱重複而失敗（bucket 與 API 的名稱不衝突，但仍建議一併清除，避免留下沒人管的資源與費用）：

| 資源 | 名稱 |
| --- | --- |
| Lambda 函式 | `test-photo-resources-python-photo-parser`、`test-photo-resources-python-packager`、`test-photo-resources-python-jobs`、`test-ai-parser-go-photo-parser` |
| 執行角色 | `test-photo-resources-python-photo-parser-role`、`test-photo-resources-python-packager-role`、`test-photo-resources-python-jobs-role`、`test-ai-parser-go-photo-parser-role`（後三個角色的政策是內嵌的，刪除角色之前要先刪除） |
| 客戶受管政策 | `test-photo-resources-python-photo-policy`、`test-photo-resources-python-basic-execution-policy` |
| 日誌群組 | `/aws/lambda/` 加上面四個函式名稱 |
| S3 bucket | 上面記下的 `$TEST_BUCKET`（`test-photo-storage` 的 bucket，名稱由 CloudFormation 產生） |
| HTTP API | 上面記下的 `$TEST_API_ID`（`test-api-gateway-http-api`） |

清除的指令（權限不足時，由帳戶擁有者以管理身分執行；先確認每一項都是測試資源，名稱沒有任何一項屬於正式環境）：

```bash
for function_name in test-photo-resources-python-photo-parser test-photo-resources-python-packager \
    test-photo-resources-python-jobs test-ai-parser-go-photo-parser; do
  aws lambda delete-function --function-name "$function_name"
  aws logs delete-log-group --log-group-name "/aws/lambda/${function_name}"
done

# 角色要先卸下受管政策、刪除內嵌政策才能刪除
for policy in test-photo-resources-python-photo-policy test-photo-resources-python-basic-execution-policy; do
  aws iam detach-role-policy --role-name test-photo-resources-python-photo-parser-role \
    --policy-arn "arn:aws:iam::${AWS_ACCOUNT_ID}:policy/${policy}"
  aws iam delete-policy --policy-arn "arn:aws:iam::${AWS_ACCOUNT_ID}:policy/${policy}"
done
aws iam delete-role --role-name test-photo-resources-python-photo-parser-role
for name in packager jobs; do
  aws iam delete-role-policy --role-name "test-photo-resources-python-${name}-role" \
    --policy-name "test-photo-resources-python-${name}-policy"
  aws iam delete-role --role-name "test-photo-resources-python-${name}-role"
done
aws iam delete-role-policy --role-name test-ai-parser-go-photo-parser-role --policy-name GoPhotoParserPolicy
aws iam delete-role --role-name test-ai-parser-go-photo-parser-role

# 先清空 bucket 再刪除
aws s3 rm "s3://${TEST_BUCKET}" --recursive
aws s3api delete-bucket --bucket "$TEST_BUCKET"

aws apigatewayv2 delete-api --api-id "$TEST_API_ID"
```

測試的 Anthropic secret（`test/` 底下）與 ECR 測試 repository 不屬於這些 stack，不會被刪除，也不需要清除。

**stack 還在、只有某支函式被移出時，不要用上面整段指令**，它會連還在使用的資源一起刪掉。用沒有打包服務或任務服務的舊模板更新 `<環境>-photo-resources`，那支函式、角色與日誌群組會被移出 stack 但留在帳戶裡，之後再部署有它的模板會因為名稱重複而失敗。這時只刪那一支，正式環境也一樣，由帳戶擁有者以管理身分執行：

```bash
STACK_NAME=<stack 名稱>
# 只填被移出 stack 的那一支：<stack 名稱>-python-packager 或 <stack 名稱>-python-jobs
ORPHAN_NAME=<函式的完整名稱>

(
  set -euo pipefail
  # 身分與區域只在這個子 shell 裡生效，執行完不會留在終端機
  export AWS_PROFILE="<管理身分的 profile>"
  export AWS_REGION=ap-northeast-1

  # 函式、角色與日誌群組只要有一項還屬於這個 stack，就停下來，什麼都不刪
  STACK_RESOURCES="$(aws cloudformation describe-stack-resources --stack-name "$STACK_NAME" \
    --query 'StackResources[].[PhysicalResourceId]' --output text)"
  for resource in "$ORPHAN_NAME" "${ORPHAN_NAME}-role" "/aws/lambda/${ORPHAN_NAME}"; do
    if grep -qxF -- "$resource" <<< "$STACK_RESOURCES"; then
      echo "$resource 仍屬於 ${STACK_NAME}，停止，沒有刪除任何資源" >&2
      exit 1
    fi
  done

  aws lambda delete-function --function-name "$ORPHAN_NAME"
  # 角色要先刪除內嵌政策才能刪除
  aws iam delete-role-policy --role-name "${ORPHAN_NAME}-role" --policy-name "${ORPHAN_NAME}-policy"
  aws iam delete-role --role-name "${ORPHAN_NAME}-role"
  aws logs delete-log-group --log-group-name "/aws/lambda/${ORPHAN_NAME}"
)
```

**確定不再使用網站主機時**，刪除 stack 之後，保留下來的資源由帳戶擁有者以管理身分依下面的順序清除。先確認 `naver-blog.leoho.app` 的 DNS 已經不指向 CloudFront，而且 bucket 裡沒有要留的檔案；刪除之後都無法復原。刪除 stack 前，先以 `aws cloudformation describe-stack-resources --stack-name prod-web-hosting` 記下每個資源的 ID。

1. distribution：在 CloudFront 主控台停用，等部署完成後刪除。沒有刪除它之前，下面的函式、存取控制與憑證都刪不掉。
2. CloudFront Function `prod-web-hosting-page-router` 與存取控制 `prod-web-hosting-site`。兩者的名稱固定，沒有刪除就重建 `prod-web-hosting`，會因名稱重複而失敗。
3. 網站 bucket：它保留舊版本，要用 S3 主控台的「清空」連同所有版本一起刪除，再刪除 bucket。
4. `prod-web-certificate` 保留的憑證（`us-east-1`），以及 Cloudflare 的驗證記錄。
5. `naver-web-account-bootstrap` 保留的政策（先從 `naver-cfn-exec-prod` 卸下）與角色 `naver-publish-prod-web`。

### 建立失敗的 stack

新建立 stack 時失敗，因為 `RetainExceptOnCreate`，這一次建立的資源會一併回滾刪除，不需要手動清理；但 stack 會停在 `ROLLBACK_COMPLETE`，必須先刪除它才能用同樣名稱重建：

```bash
aws cloudformation delete-stack --stack-name <stack 名稱> --role-arn "$TEST_EXEC_ROLE_ARN"
aws cloudformation wait stack-delete-complete --stack-name <stack 名稱>
```

## 回復與緊急程序

### 回復的下限

回復不能早於下表的版本，標準回復與緊急回復都一樣。唯一的例外是照表格後面的三步回到後端 3.0.0 以前：第 2 步的 `prod-api-gateway` 用 `platform-v1.3.0`，第 3 步的 Python 最早可以到 `backend-v2.3.2`。ECR 只保留最近 10 個映像，所以緊急回復（直接用舊映像）最多只能退到最近 10 版；要退得更早，走標準回復，由 CD 重新建置映像。

| 回復的對象 | 最早可用的版本 | 原因 |
| --- | --- | --- |
| Python（`prod-photo-resources`），取舊 tag 的模板，或用目前的模板搭配舊映像 | `backend-v2.5.0` | 更早的映像和現在的其他元件對不上，三個理由各自成立：（1）API Gateway 直接把 `POST /api/photos` 交給任務服務，但 `backend-v2.4.1` 的任務服務派送的事件只帶 `job_id`，同一個映像的擷取 worker 卻要讀事件裡的 `blog_url`；`backend-v2.4.1` 之前的任務服務沒有這條路由，提交全部回 404。（2）目前模板的照片函式沒有任何 `jobs/*` 權限，更早的擷取 worker 直接讀寫 `jobs/`，會被 S3 以 `AccessDenied` 擋下。（3）`backend-v2.3.2` 之前的任務服務沒有 Go 需要的寫入操作，或不印結果被丟掉的紀錄：AI 提交全部回 503，或付費解析的結果不見了卻查不出來。`backend-v2.5.0` 到 `backend-v3.0.1` 的映像搭配目前的模板也能執行（2026-12-21 以 `backend-v3.1.4` 的模板，比對這幾個 tag 的原始碼與模板差異確認，沒有實測；之後模板有改動時要重新確認）。要注意後端 3.1.0 之前的映像沒有打包期限：打包事件在佇列待滿 180 秒被丟掉時（見「非同步呼叫設定」），那個打包會一直停在處理中 |
| Go（`prod-ai-parser`），取舊 tag 的模板 | `backend-go-v1.0.1`（每個 tag 的模板都可用） | `backend-go-v1.0.7` 與更早的模板匯入 `<環境>-PhotoBucketName`（由 `prod-photo-storage` 提供），或以參數取得 bucket 名稱（`backend-go-v1.0.2`，它的正式參數檔有值），都仍然成立 |
| Go（`prod-ai-parser`），用目前的模板搭配舊映像 | `backend-go-v1.0.7` | 更早的映像直接讀寫 `jobs/`，目前的模板已沒有 S3 權限，會因為權限不足而失敗（推論，未實測）。要用更早的映像，必須取那個 tag 的模板，S3 權限才會回來 |
| 平台的 `prod-api-gateway` | `platform-v1.4.0` | `platform-v1.4.0` 之前的模板只允許來源 `https://leoho0722.github.io`，直接呼叫 API Gateway 的網站（Web 1.12.0 以前）會被 CORS 擋下。Web 1.13.0 起網站與 API 同網域，不受 CORS 影響，但沒有實測過更早的模板，所以下限不放寬。`platform-v1.3.1` 之前的模板把 `POST /api/photos` 接到照片函式，並匯入 `<環境>-PythonFunctionArn`。後端 3.0.2 起照片函式不處理這條路由，這個 export 也已不存在：部署會因為匯入不到而失敗，就算改成不匯入的寫法，提交也會全部失敗。`platform-v1.3.0` 之前的模板另外還沒有 Web 呼叫的三條路由（查詢任務、送出打包、查詢打包） |
| 平台的 `prod-photo-storage` | `platform-v1.1.1` | photo-storage 的模板與參數檔從這一版才存在 |
| Web（網站） | `web-v1.13.0` | 更早的版本要求建置時有 `VITE_API_STAGE`，`deploy-web.yml` 不提供這個值，網站一開啟就會出錯。真的要還原更早的內容時，保留 1.13.0 的 `apps/web/src/lib/config/api.ts` 與它的測試；`web-v1.9.0` 之前的版本另外還以 `action` 呼叫 `POST /api/photos`，後端 3.0.0 起不再接受 |

**更早的 Python 模板還會留下孤兒資源或直接失敗**，所以不要為了取舊模板而繞過上表：`backend-v2.2.2` 之前的模板沒有任務服務，`backend-v2.1.1` 之前的也沒有打包服務，用它們更新 `prod-photo-resources`，這些函式、角色與日誌群組會被移出 stack，卻因為刪除政策是 `RetainExceptOnCreate` 而留在 AWS 上，之後的部署都會因為同名資源已存在而失敗（要先照「清除保留下來的資源」的做法刪除）；`backend-v2.0.2` 與更早的模板仍定義 bucket，會嘗試建立已存在的 bucket 而失敗。這兩點都是推論，未實測。

**標準回復不要 revert 搬移 bucket 的那幾個 commit**（change `move-photo-bucket-to-storage-stack`，2026-12-09）：讓 `photo-resources` 模板又定義 `PhotoBucket`，CloudFormation 會嘗試建立已經存在的 `naver-blog-download-jobs`，更新失敗並回滾（推論，未實測）。有問題時開新的 PR 往前修正。

**真的要回到後端 3.0.0 以前**（由照片函式處理 `POST /api/photos` 與舊的 `action`）時，要依序三步，每一步都確認部署成功才做下一步。這條路徑沒有實測過：

1. 讓照片函式的程式、權限與 `PythonFunctionArn` export 回到 `backend-v3.0.1` 的狀態，bump 比最新 tag 更新的 patch 後部署。這是後端 3.0.2 的 PR（#184）改掉的內容，但之後的改動和它重疊，不能直接 revert（2026-12-21 試過，`routes/`、`router.py`、`packager/service.py`、`uv.lock` 等檔案會衝突），要手動處理。部署前這樣確認改齊了：
   - 模板：執行 `git diff backend-v3.0.1 -- infra/photo-resources.yaml`，註解以外只能剩下後端 3.0.2 之後才加的三個 `AWS::Lambda::EventInvokeConfig` 與打包服務 2048 MB 的 `/tmp`。多出其他差異，就是還有權限、環境變數或 export 沒有改回來。
   - 程式：把 #184 刪掉的 `apps/backend/tests/test_photo_submission_forward.py` 加回來並通過（它用到的 `flow_wiring.py` 也是 #184 改的，要一起處理），它驗證照片函式會把 `POST /api/photos` 轉送給任務服務。
   - 合約測試：`infra/contract/shared/photo_resources_test.go` 也要跟著改回。現在的測試不允許照片函式有 S3 權限、呼叫自己或打包服務，也不允許 `PythonFunctionArn` 輸出，只改模板 CI 不會通過。
   - 合併前先在測試環境演練（做法見「改模板的 PR：演練與預覽」）。
2. 把 `prod-api-gateway` 回復到 `platform-v1.3.0`，並在它的模板加上 `DependsOn`、把正式的 `CorsAllowOrigin` 改成 `https://naver-blog.leoho.app`（做法見「平台的緊急回復」），提交才會回到照片函式。第 1 步還沒做就回復平台，會因為匯入不到 `PythonFunctionArn` 而失敗。`main` 也要跟著回到同樣的狀態，否則下一次平台發版會把 `POST /api/photos` 接回任務服務：這要把平台 1.3.1 的 PR（#182）改掉的模板和路由的合約測試一起改回去（合約測試只認得任務服務、打包服務與 Go 三個 export，只改模板 CI 不會通過），但保留 `DependsOn`、現在的 CORS 來源與它們的測試；它同樣不能直接 revert（2026-12-21 試過，`api_gateway_test.go`、`exports_test.go` 與 `VERSION` 會衝突）。
3. 最後才回復 Python。前兩步做完後，上表 Python 的第 1、2 個理由不再成立，但第 3 個仍然成立，所以不能早於 `backend-v2.3.2`。

### 標準回復

部署成功但功能壞掉時：**revert 有問題的 commit，再 bump 版號的 patch，經 PR 合併，由 Backend CD、Backend Go CD 或 Platform CD 正常部署。** 不要重跑舊的 run：tag 已存在，三個 CD 都只會略過、什麼都不部署。

bump 的起點是「目前已發布的版號」，也就是該發版線最新的 tag（Python 是 `backend-v*`，Go 是 `backend-go-v*`，平台是 `platform-v*`），新版號要比它更新，而不是 revert 之後檔案裡剩下的版號。查最新的 tag 前先 `git fetch --tags`，再執行 `git tag --list 'platform-v*' --sort=-v:refname | head -1`（Python 與 Go 換成對應的前綴）。新版號的 tag 也要還不存在，例如要發 `1.0.2`，`git tag --list 'platform-v1.0.2'` 必須沒有輸出，否則 CD 只會略過。

**只把 revert 後的版號加一，會得到已發布的版號，CD 只會略過**：例如有問題的 commit 把版號從 `1.0.0` 升成 `1.0.1` 並已發布。revert 後版號回到 `1.0.0`，若只加一又是 `1.0.1`，tag 已經存在，CD 只會略過，正式環境仍是有問題的版本。這時要改成 `1.0.2`，也就是比最新的 tag `1.0.1` 再加一。

改版號的方式：

- Python 在 `apps/backend` 執行 `uv version 1.0.2` 直接指定版號，會一併更新 `pyproject.toml` 與 `uv.lock`。revert 之後不要直接用 `uv version --bump patch`，它是從檔案裡的版號加一，可能又得到已發布的版號。
- Go 是 `apps/backend-go/VERSION`，平台（photo-storage、API Gateway 與網站主機）是 `infra/platform/VERSION`，兩者都是純文字檔，直接改第一行。

### 緊急回復（Python）

等不及走 PR 與 CI 時，在使用者同意後，以暫時啟用的 `naver-prod-deployer`，取前一個 `backend-v*` tag 的模板與參數檔，用該版映像的 digest，經正式執行角色更新 `prod-photo-resources`。ECR 保留最近 10 個映像，所以最近幾版的映像都還在。**最早可用的 tag 是 `backend-v2.5.0`**（原因見「回復的下限」）。

**只更新 `prod-photo-resources`，不碰 `prod-photo-storage` 與 `prod-api-gateway`**：兩者由平台發版線部署，`backend-v*` tag 的樹裡的平台模板是那個 commit 當時的內容，可能含有還沒發版的平台變更，也可能少了後來才發版的平台變更，拿來更新平台的 stack 會把不相干的變更一起部署出去或退回去。平台的 stack 要回復時，見下面的「平台的緊急回復」。

```bash
export AWS_PROFILE=naver-prod-deployer
export AWS_REGION=ap-northeast-1
AWS_ACCOUNT_ID="$(aws sts get-caller-identity --query Account --output text)"
PROD_EXEC_ROLE_ARN="arn:aws:iam::${AWS_ACCOUNT_ID}:role/naver-cfn-exec-prod"

# 列出最近 10 個發版 tag，看過再選要退回哪一版
git fetch --tags
git for-each-ref --count=10 --sort=-version:refname --format='%(refname:short)' 'refs/tags/backend-v*'
```

選好之後填進 `ROLLBACK_TAG`，再執行：

```bash
# 上面選的 tag，不早於 backend-v2.5.0
ROLLBACK_TAG="<前一個 backend-v tag>"

(
  set -euo pipefail
  # 還沒填 tag、填到別條發版線的 tag，或版本太舊時，在這裡就停下
  { [[ "$ROLLBACK_TAG" == backend-v* ]] && git merge-base --is-ancestor backend-v2.5.0 "$ROLLBACK_TAG"; } \
    || { echo "ROLLBACK_TAG 要填 backend-v2.5.0 或之後的 tag，目前是：$ROLLBACK_TAG" >&2; exit 1; }
  WORK_DIR="$(mktemp -d)"
  trap 'rm -rf "$WORK_DIR"' EXIT

  PROD_REPOSITORY="$(jq -r '.[] | select(.ParameterKey=="ProdEcrRepositoryName") | .ParameterValue' \
    infra/params/naver-account-bootstrap.json)"
  ECR_REGISTRY="${AWS_ACCOUNT_ID}.dkr.ecr.${AWS_REGION}.amazonaws.com"

  # 1. 取出該版的模板與參數檔（放在 repo 外；只會用到 photo-resources 的模板與參數檔）
  git archive "$ROLLBACK_TAG" infra | tar -x -C "$WORK_DIR"

  # 2. 找該版的映像：標籤是 <版號>-<commit 前 12 碼>
  SHA12="$(git rev-parse "${ROLLBACK_TAG}^{commit}" | cut -c1-12)"
  DIGEST="$(aws ecr describe-images --repository-name "$PROD_REPOSITORY" \
    --image-ids "imageTag=${ROLLBACK_TAG#backend-v}-${SHA12}" --query 'imageDetails[0].imageDigest' --output text)"

  # 3. 更新 prod-photo-resources（和 Backend CD 相同的做法；不更新平台的 stack）
  jq --arg image "${ECR_REGISTRY}/${PROD_REPOSITORY}@${DIGEST}" \
    '. + [{ParameterKey: "PythonImageUri", ParameterValue: $image}]' \
    "$WORK_DIR/infra/params/prod-photo-resources.json" > "$WORK_DIR/photo-resources.params.json"
  aws cloudformation deploy --stack-name prod-photo-resources \
    --template-file "$WORK_DIR/infra/photo-resources.yaml" \
    --parameter-overrides "file://$WORK_DIR/photo-resources.params.json" \
    --capabilities CAPABILITY_NAMED_IAM --role-arn "$PROD_EXEC_ROLE_ARN" --no-fail-on-empty-changeset
)
```

之後：

1. 做漂移偵測與正式 API 的提交、狀態查詢確認功能恢復（見「驗證與漂移偵測」）。
2. **仍要用 revert 加 bump 後端版號讓 `main` 跟上**（版號要比最新的 `backend-v*` tag 更新，做法見「標準回復」），否則下次 CD 會再把有問題的版本部署回去。
3. 立刻停用 `naver-prod-deployer` 的 access key。

也可以用**目前的模板**搭配舊映像：把上面指令的模板與參數檔換成目前 `main` 的 `infra/photo-resources.yaml` 與 `infra/params/prod-photo-resources.json`，`PythonImageUri` 用舊映像的 digest。只想退回程式、保留模板的變更時用這個做法，映像的下限相同。

### Go 的緊急回復

做法與 Python 的緊急回復相同，只是對象換成 `prod-ai-parser`：在使用者同意後，以暫時啟用的 `naver-prod-deployer`，取前一個 `backend-go-v*` tag 的模板與參數檔，用該版映像的 digest（標籤是 `<版號>-<commit 前 12 碼>`，正式 Go repository 保留最近 10 個映像），經正式執行角色更新 `prod-ai-parser`。**不傳 `AnthropicSecretArn`**，沿用 stack 上的現值。`prod-ai-parser` 開啟了 termination protection，它只擋刪除，不影響這裡的更新。Go 依賴後端的任務服務，回復 Go 不需要動後端。

**每個 `backend-go-v*` tag 的模板都可用**（見「回復的下限」），下面的指令取出整個 tag 的 `infra`，可以直接用；但那一版的映像要還在 ECR（最近 10 個），已經被清除的版本要走標準回復，由 CD 重新建置。也可以用**目前的模板搭配舊映像**，但映像不能早於 `backend-go-v1.0.7`：把指令的模板與參數檔換成目前 `main` 的 `infra/ai-parser.yaml` 與 `infra/params/prod-ai-parser.json`，`GoImageUri` 用舊映像的 digest。

**`backend-go-v1.1.2` 之前的模板沒有保留並行數**：用它更新會移除同時執行的上限（見「只有 AI 解析函式設定保留並行數」），緊急關閉期間設成的 0 也會一起消失，AI 會立刻恢復。所以緊急關閉期間不要用這些模板，改用目前的模板搭配舊映像，更新後立刻再設一次 0。

先列出最近 10 個發版 tag，看過再選：

```bash
git fetch --tags
git for-each-ref --count=10 --sort=-version:refname --format='%(refname:short)' 'refs/tags/backend-go-v*'
```

選好之後填進 `ROLLBACK_TAG`，再執行：

```bash
# 假設已設定 AWS_PROFILE、AWS_REGION、AWS_ACCOUNT_ID、ECR_REGISTRY、PROD_EXEC_ROLE_ARN、GO_REPOSITORY（見「首次建立 prod-ai-parser」）
# 上面選的 tag
ROLLBACK_TAG="<前一個 backend-go-v tag>"

(
  set -euo pipefail
  # 還沒填 tag，或填到別條發版線的 tag 時，在這裡就停下
  { [[ "$ROLLBACK_TAG" == backend-go-v* ]] && git rev-parse --quiet --verify "refs/tags/$ROLLBACK_TAG" >/dev/null; } \
    || { echo "ROLLBACK_TAG 要填現有的 backend-go-v tag，目前是：$ROLLBACK_TAG" >&2; exit 1; }
  : "${ECR_REGISTRY:?請先在同一個終端機執行「首次建立 prod-ai-parser」開頭的環境設定（只要設定段，不要執行整個區塊）}"
  : "${PROD_EXEC_ROLE_ARN:?請先在同一個終端機執行「首次建立 prod-ai-parser」開頭的環境設定（只要設定段，不要執行整個區塊）}"
  : "${GO_REPOSITORY:?請先在同一個終端機執行「首次建立 prod-ai-parser」開頭的環境設定（只要設定段，不要執行整個區塊）}"
  WORK_DIR="$(mktemp -d)"
  trap 'rm -rf "$WORK_DIR"' EXIT

  git archive "$ROLLBACK_TAG" infra | tar -x -C "$WORK_DIR"

  SHA12="$(git rev-parse "${ROLLBACK_TAG}^{commit}" | cut -c1-12)"
  DIGEST="$(aws ecr describe-images --repository-name "$GO_REPOSITORY" \
    --image-ids "imageTag=${ROLLBACK_TAG#backend-go-v}-${SHA12}" --query 'imageDetails[0].imageDigest' --output text)"

  jq --arg image "${ECR_REGISTRY}/${GO_REPOSITORY}@${DIGEST}" \
    '. + [{ParameterKey: "GoImageUri", ParameterValue: $image}]' \
    "$WORK_DIR/infra/params/prod-ai-parser.json" > "$WORK_DIR/ai-parser.params.json"
  aws cloudformation deploy --stack-name prod-ai-parser \
    --template-file "$WORK_DIR/infra/ai-parser.yaml" \
    --parameter-overrides "file://$WORK_DIR/ai-parser.params.json" \
    --capabilities CAPABILITY_NAMED_IAM --role-arn "$PROD_EXEC_ROLE_ARN" --no-fail-on-empty-changeset
)
```

之後仍要用 revert 加 bump `apps/backend-go/VERSION` 讓 `main` 跟上（版號要比最新的 `backend-go-v*` tag 更新，做法見「標準回復」），並立刻停用 `naver-prod-deployer` 的 access key。問題出在 AI 解析本身、一時退不回去時，先依下面的「AI 費用的緊急關閉」停掉 AI 解析，再修正後發版。

### 平台的緊急回復

平台發版線有三個正式 stack：`prod-photo-storage`（照片 bucket）、`prod-api-gateway` 與 `prod-web-hosting`（網站主機）。**`prod-web-hosting` 從 `platform-v1.5.0` 才由這條線部署，還沒有可以退回的舊版**，出問題時往前修（revert 或直接修正，再 bump 版號）；這一節的步驟只適用另外兩個。做法與 Python、Go 的緊急回復相同，只是**沒有映像要找**：在使用者同意後，以暫時啟用的 `naver-prod-deployer`，取前一個 `platform-v*` tag 的模板與正式參數檔，經正式執行角色更新**出問題的那一個 stack**，其他的不動（Platform CD 每次三個一起更新，緊急回復不必）。這些 stack 都開啟了 termination protection，它只擋刪除，不影響這裡的更新。不要用 `backend-v*` tag 的樹來回復平台的 stack（原因見「緊急回復（Python）」）。

| stack | 取自前一個 `platform-v*` tag 的檔案 | 最早可用的 tag（原因見「回復的下限」） |
| --- | --- | --- |
| `prod-api-gateway` | `infra/platform/api-gateway.yaml`、`infra/params/prod-api-gateway.json` | `platform-v1.4.0`；只有照「回復的下限」的三步回到後端 3.0.0 以前時，才用 `platform-v1.3.0` |
| `prod-photo-storage` | `infra/platform/photo-storage.yaml`、`infra/params/prod-photo-storage.json` | `platform-v1.1.1` |

photo-storage 的問題出在到期規則時，回復模板也找不回已經過期被刪除的物件。

**先列出 tag，再確認退版有沒有用**：前一個 tag 的模板可能和正式環境現在的內容相同，退回去什麼都不會變。以 `prod-api-gateway` 為例（`prod-photo-storage` 換成表格裡它的兩個檔案），沒有輸出，或只差註解與 `Description`，就代表退到那一版沒有作用：

```bash
git fetch --tags
git for-each-ref --count=10 --sort=-version:refname --format='%(refname:short)' 'refs/tags/platform-v*'
git diff <要退回的 tag> <最新的 platform-v tag> -- infra/platform/api-gateway.yaml infra/params/prod-api-gateway.json
```

比對的結果（`prod-api-gateway` 是 2026-12-25，`prod-photo-storage` 是 2026-12-23）：

- **`prod-api-gateway` 只能退到 `platform-v1.4.0`，但退回去幾乎沒有作用**：它和目前的模板只差在多允許已停用的舊來源 `https://leoho0722.github.io`。有問題時往前修：revert 有問題的 commit 或直接修正，bump `infra/platform/VERSION`，由 Platform CD 部署（做法見「標準回復」）。
- **`prod-photo-storage` 只有退到 `platform-v1.1.1` 才有作用**：`platform-v1.2.0` 起只改過註解與 `Description`。`platform-v1.1.1` 的正式 bucket 會保留舊版本，`packages/` 也沒有到期規則。

之後的平台版本改了這兩份模板的內容時，更新或刪掉這兩點。

回復 `prod-api-gateway`。只有照「回復的下限」的三步回到後端 3.0.0 以前時，才會用到 `platform-v1.3.0`；它的模板沒有 `PhotosIntegration` 的 `DependsOn: PhotosInvokePermission`，要在取出模板之後、部署之前加上（指令會暫停，讓你修改），否則整合可能比照片函式的新權限先切回去，那幾秒的提交會失敗（見「要分多個 PR 上線的變更」）。它的正式 `CorsAllowOrigin` 也還是舊網址，要一起改成 `https://naver-blog.leoho.app`，否則直接呼叫 API Gateway 的舊網站（Web 1.12.0 以前）會被 CORS 擋下；1.13.0 起網站與 API 同網域，不受影響：

```bash
# 假設已設定 AWS_PROFILE、AWS_REGION、AWS_ACCOUNT_ID、PROD_EXEC_ROLE_ARN（見「緊急回復（Python）」的第一個區塊）
# 上面選的 tag，不早於 platform-v1.4.0；只有照「回復的下限」的三步回到後端 3.0.0 以前時，才填 platform-v1.3.0
PLATFORM_TAG="<前一個 platform-v tag>"

(
  set -euo pipefail
  # 還沒填 tag、填到別條發版線的 tag，或版本太舊時，在這裡就停下
  { [[ "$PLATFORM_TAG" == platform-v1.3.0 ]] \
    || { [[ "$PLATFORM_TAG" == platform-v* ]] && git merge-base --is-ancestor platform-v1.4.0 "$PLATFORM_TAG"; }; } \
    || { echo "PLATFORM_TAG 要填 platform-v1.4.0 或之後的 tag（例外只有 platform-v1.3.0），目前是：$PLATFORM_TAG" >&2; exit 1; }
  : "${PROD_EXEC_ROLE_ARN:?請先在同一個終端機執行「緊急回復（Python）」的第一個區塊}"
  WORK_DIR="$(mktemp -d)"
  trap 'rm -rf "$WORK_DIR"' EXIT

  # 1. 取出該版的模板與參數檔（放在 repo 外）
  git show "${PLATFORM_TAG}:infra/platform/api-gateway.yaml" > "$WORK_DIR/api-gateway.yaml"
  git show "${PLATFORM_TAG}:infra/params/prod-api-gateway.json" > "$WORK_DIR/prod-api-gateway.json"

  # 回到 platform-v1.3.0 時，要先改模板的兩個地方：到另一個終端機編輯下面印出的暫存目錄裡的 api-gateway.yaml，
  # 在 PhotosIntegration 底下（和 Type 同一層）加上「DependsOn:」與「- PhotosInvokePermission」兩行，
  # 並把 Mappings 的正式 CorsAllowOrigin 改成 "https://naver-blog.leoho.app"，存檔後回到這裡按 Enter；其他情況直接按 Enter
  echo "暫存目錄：$WORK_DIR"
  printf '%s' "確認模板與參數檔無誤後按 Enter 繼續部署："
  read -r _
  # 模板沒有放行現在的網站來源時就停下，否則部署後網站的請求全部會被 CORS 擋下
  grep -q '^ *CorsAllowOrigin: "https://naver-blog.leoho.app"' "$WORK_DIR/api-gateway.yaml" \
    || { echo "模板的正式 CorsAllowOrigin 不是 https://naver-blog.leoho.app，沒有部署" >&2; exit 1; }

  # 2. 更新 prod-api-gateway（和 Platform CD 相同的做法；沒有映像，不用查 ECR，也不傳其他參數）
  aws cloudformation deploy --stack-name prod-api-gateway \
    --template-file "$WORK_DIR/api-gateway.yaml" \
    --parameter-overrides "file://$WORK_DIR/prod-api-gateway.json" \
    --capabilities CAPABILITY_NAMED_IAM --role-arn "$PROD_EXEC_ROLE_ARN" --no-fail-on-empty-changeset
)
```

回復 `prod-photo-storage`（`PLATFORM_TAG` 要在這裡重新設定，它的下限和 `prod-api-gateway` 不同；其他變數沿用上面的設定）：

```bash
# 選好的 tag，不早於 platform-v1.1.1
PLATFORM_TAG="<前一個 platform-v tag>"

(
  set -euo pipefail
  # 還沒填 tag、填到別條發版線的 tag，或版本太舊時，在這裡就停下
  { [[ "$PLATFORM_TAG" == platform-v* ]] && git merge-base --is-ancestor platform-v1.1.1 "$PLATFORM_TAG"; } \
    || { echo "PLATFORM_TAG 要填 platform-v1.1.1 或之後的 tag，目前是：$PLATFORM_TAG" >&2; exit 1; }
  : "${PROD_EXEC_ROLE_ARN:?請先在同一個終端機執行「緊急回復（Python）」的第一個區塊}"
  WORK_DIR="$(mktemp -d)"
  trap 'rm -rf "$WORK_DIR"' EXIT

  git show "${PLATFORM_TAG}:infra/platform/photo-storage.yaml" > "$WORK_DIR/photo-storage.yaml"
  git show "${PLATFORM_TAG}:infra/params/prod-photo-storage.json" > "$WORK_DIR/prod-photo-storage.json"

  aws cloudformation deploy --stack-name prod-photo-storage \
    --template-file "$WORK_DIR/photo-storage.yaml" \
    --parameter-overrides "file://$WORK_DIR/prod-photo-storage.json" \
    --capabilities CAPABILITY_NAMED_IAM --role-arn "$PROD_EXEC_ROLE_ARN" --no-fail-on-empty-changeset
)
```

`prod-photo-storage` 與 `prod-api-gateway` 都要回復時，先 `prod-photo-storage`、再 `prod-api-gateway`（和 Platform CD 的順序相同）。

之後：

1. 做漂移偵測與正式 API 的提交、狀態查詢確認功能恢復（見「驗證與漂移偵測」）。
2. **仍要用 revert 加 bump `infra/platform/VERSION` 讓 `main` 跟上**（版號要比最新的 `platform-v*` tag 更新，做法見「標準回復」），否則下次 Platform CD 會再把有問題的版本部署回去。
   - **例外：回復正式 CORS 的來源時不要直接 revert**。例如 `platform-v1.1.0` 起正式只允許網站自己的來源，部署後網站被擋下時，revert 那次改動會把模板恢復成 `*`，同時刪掉擋 `*` 的看守測試（`TestAPIGatewayProductionCorsRefusesOtherOrigins`、`TestBrowserOriginProblem`），看守就在沒人察覺的情況下消失。這時改成修正來源：從瀏覽器開發者工具的請求標頭找出網站實際送出的 `Origin`，把 `infra/platform/api-gateway.yaml` 的 `Mappings` 正式 `CorsAllowOrigin` 與 `infra/contract/platform/api_gateway_test.go` 的 `prodCorsOrigin` 改成它（這個來源若列在測試的 `refusedOrigins`，例如舊網址，也要從那裡移除），保留兩個看守測試，再 bump `infra/platform/VERSION`。確實需要暫時恢復 `*` 時，要在 PR 寫明這個決定與理由，測試同步改成明確期望 `*`，不能只刪掉看守測試。
3. 立刻停用 `naver-prod-deployer` 的 access key。

### AI 費用的緊急關閉

正式 API 的 `POST /api/photos/agent` 會呼叫 Anthropic 的模型，模型費用依用量計算。現有的防護有三層：AI 路由的節流（每秒 2 個請求、突發 5 個，只限這一條路由，Python 路由不受影響）、Go 函式最多同時執行 10 個（保留並行數），以及 Anthropic Console 的用量上限（Anthropic 帳戶的設定，不在 repo，建議一定要設）。前兩層只限制速度，沒有總量上限，所以需要一套可以立刻動手的關閉程序。程序分成「立即止血」與「長期關閉」：立即止血有兩種做法（1a 首選、1b 備案），都是 stack 外的手動變更，立刻生效、不需要發版：1a 已在 2026-12-03 的上線驗收演練成功，1b 沒有演練、是尚未實測的備案，只在 1a 失敗時才使用；長期關閉（2）要改模板並發版。

**1a. 立即止血（首選）：把 Go 函式的保留並行數設為 0**

由使用者決定，或在使用者同意後，以暫時啟用的 `naver-prod-deployer` 執行（用完立刻停用 access key）。`lambda:PutFunctionConcurrency` 與 `lambda:DeleteFunctionConcurrency`（只限 `prod-ai-parser-*` 函式）來自上線 AI 解析時新增的政策版本，原政策對 Lambda 只有讀取（見「本機操作身分」）；2026-12-03 的上線驗收演練已確認這兩個權限足夠，指令都能執行。函式名稱是 stack 名稱加上固定的字尾：

```bash
export AWS_PROFILE=naver-prod-deployer
export AWS_REGION=ap-northeast-1

# 止血：保留並行數 0，Lambda 一律節流這個函式的呼叫
aws lambda put-function-concurrency \
  --function-name prod-ai-parser-go-photo-parser \
  --reserved-concurrent-executions 0
```

效果：AI 的提交與背景 worker 的呼叫都被 Lambda 節流而失敗，不會再呼叫模型；Python 路由不受影響（已經在執行中的解析會跑完）。**這是 stack 外的手動變更**，關閉期間要注意：

- **先不要更新 `prod-ai-parser`，包含不要合併會讓 Backend Go CD 部署的 PR**。非更新不可時（例如發布修正版），更新一完成就立刻再設一次 0，並以 `get-function-concurrency` 確認；更新完成到重設之間，AI 可能會短暫恢復。保留並行數寫在模板裡，Go 每次發版又都會更新同一支函式（映像位址會變），CloudFormation 會不會順便把它改回模板的 10，還沒有實測。
- **不要用 `backend-go-v1.1.2` 之前的模板做緊急回復**：那些模板沒有保留並行數，更新時會移除這個設定，AI 立刻恢復呼叫模型。要退回程式時，改用目前的模板搭配舊映像。
- `prod-ai-parser` 的漂移偵測會顯示 Go 函式和模板不同，這是止血造成的，不要因此改回去（依漂移偵測比對模板屬性的規則推論，未實測）。

恢復要自己做並確認，不要期待 CD 自動恢復，否則 AI 可能一直失敗。做法是把保留並行數**設回部署中的模板的值**。先以 `naver-readonly` 讀出這個值：

```bash
aws cloudformation get-template --stack-name prod-ai-parser \
  --profile naver-readonly --region ap-northeast-1 \
  --query TemplateBody --output text | grep 'ReservedConcurrentExecutions:'
```

下面指令裡的 `10` 是這份文件寫成時的模板值；讀到的值不同時，先把指令裡的值改成讀到的，再執行。讀不到任何值，代表部署中的是 `backend-go-v1.1.2` 之前的模板：這時先設成 10，再讓 `main` 的模板重新部署。

```bash
# 恢復：設回模板的值
aws lambda put-function-concurrency \
  --function-name prod-ai-parser-go-photo-parser \
  --reserved-concurrent-executions 10

# 確認：ReservedConcurrentExecutions 等於模板的值
aws lambda get-function-concurrency --function-name prod-ai-parser-go-photo-parser
```

**不要用 `delete-function-concurrency` 恢復**：它會把同時執行的上限一起移除，AI 解析看起來正常，但少了一層費用防護。恢復後對 `prod-ai-parser` 做漂移偵測，確認沒有差異（做法見「驗證與漂移偵測」）。

演練結果（2026-12-03，取得使用者同意後對正式 Go 函式執行）：當時帳戶的 Lambda 並行上限只有 10、模板沒有設定保留並行數，帳戶允許把保留並行數設為 0。設為 0 之後，AI 請求回 HTTP 503，Python 路由維持正常；以 `delete-function-concurrency` 恢復後，`get-function-concurrency` 沒有輸出（沒有殘留設定）。現在的恢復指令改成設回 10，用的是和止血相同的 `put-function-concurrency`，還沒有重新演練。1a 可以直接使用；只有日後指令被拒絕（例如帳戶設定改變）時，才改用 1b。

**1b. 立即止血（備案，尚未實測）：1a 失敗時，以 `update-stage` 把 AI 路由的節流暫時設為 0**

**這個做法沒有演練過**：2026-12-03 的上線驗收只演練了 1a，因為帳戶允許設為 0，所以沒有執行 `update-stage`。API Gateway 是否接受節流值 0、`apigateway:PATCH` 的權限是否足夠，都還沒有確認；只在 1a 失敗時才使用，執行時要照下面的做法以 `get-stage` 確認結果。

把正式 stage 中 AI 路由的 `RouteSettings` 暫時改成每秒 0 個請求、突發 0：AI 提交一律回 HTTP 429，不會呼叫 Go 函式，Python 路由不受影響。正式 stage 的 `RouteSettings` 只有 AI 路由這一項，所以整個取代不會動到其他路由；`DetailedMetricsEnabled` 維持和模板相同的值（正式環境是開啟，與 stage 預設相同）。這需要 `apigateway:PATCH`（只限正式 API 的 stage），同樣來自上線 AI 解析時新增的政策版本。

```bash
PROD_API_ID="$(jq -r '.[] | select(.ParameterKey=="ProdApiId") | .ParameterValue' \
  infra/params/naver-account-bootstrap.json)"
PROD_STAGE="$(jq -r '.[] | select(.ParameterKey=="StageName") | .ParameterValue' infra/params/prod-api-gateway.json)"

# 止血：AI 路由的節流設為 0
aws apigatewayv2 update-stage --api-id "$PROD_API_ID" --stage-name "$PROD_STAGE" \
  --route-settings '{"POST /api/photos/agent":{"ThrottlingRateLimit":0,"ThrottlingBurstLimit":0,"DetailedMetricsEnabled":true}}'

# 確認
aws apigatewayv2 get-stage --api-id "$PROD_API_ID" --stage-name "$PROD_STAGE" --query RouteSettings
```

這同樣是 stack 外的緊急修改，**恢復要把節流設回部署中的模板的值**，再以 `get-stage` 確認與它相同，最後對 `prod-api-gateway` 做漂移偵測確認沒有差異（做法見「驗證與漂移偵測」）。**「部署中的模板」是 `prod-api-gateway` 這個 stack 目前實際部署的模板，不是工作目錄裡的 `infra/platform/api-gateway.yaml`**，也不要憑記憶：工作目錄可能在別的分支，或有還沒合併、還沒部署的修改（例如正在改節流的 PR），照它設定，會把節流設成正式環境從沒部署過的值。所以**恢復之前，先以 `naver-readonly` 執行 `aws cloudformation get-template --stack-name prod-api-gateway --profile naver-readonly --region ap-northeast-1`**，讀出 `ApiStage` 的 `RouteSettings`：路由鍵、每秒請求數（`ThrottlingRateLimit`）與突發數（`ThrottlingBurstLimit`）；`DetailedMetricsEnabled` 在模板裡是 `!FindInMap`，值要看同一份模板 `Mappings` 的 `prod` 區段。指令明確帶 `--profile` 與 `--region`，不受前面 `export` 的 `AWS_PROFILE` 影響：

```bash
# 讀出 prod-api-gateway 目前部署的模板：RouteSettings 段是 ApiStage 的節流設定，prod: 段是正式環境的 Mappings 值（含 DetailedMetrics）
aws cloudformation get-template --stack-name prod-api-gateway \
  --profile naver-readonly --region ap-northeast-1 \
  --query TemplateBody --output text | grep -n -A 8 -E '^ *(RouteSettings|prod):'
```

下面指令裡的 `2`、`5` 與 `true` 是這份文件寫成時的模板值；讀到的值不同時，以讀到的為準，先把指令裡的值改成讀到的，再執行：

```bash
aws apigatewayv2 update-stage --api-id "$PROD_API_ID" --stage-name "$PROD_STAGE" \
  --route-settings '{"POST /api/photos/agent":{"ThrottlingRateLimit":2,"ThrottlingBurstLimit":5,"DetailedMetricsEnabled":true}}'

# 確認與部署中的模板相同：RouteSettings 只有 POST /api/photos/agent 一項，值與上面讀到的相同（寫成這份文件時是 2、5 與 true）
aws apigatewayv2 get-stage --api-id "$PROD_API_ID" --stage-name "$PROD_STAGE" --query RouteSettings
```

API Gateway 是否接受節流值 0 尚未實測（見上）；兩種做法都不能用時（1a 被拒絕、1b 又不被接受），回到長期關閉的做法（要走 PR 與發版），並先到 Anthropic Console 調低用量上限止血。

為什麼不是「以模板重新套用」就好：模板沒有變更時，`aws cloudformation deploy` 的變更集是空的，CloudFormation 只比對模板，不會把 stack 外的修改改回來。有發版也一樣：CloudFormation 只更新模板中屬性有變的資源，只有 `ApiStage` 本身的設定在模板中改變時，才會重新套用 stage 的設定；其他發版（例如下一次 Platform CD 只改了別的資源）都不會恢復被 `update-stage` 改掉的節流。所以 1b 的恢復一律以上面的 `update-stage` 設回部署中的模板的值（先以 `get-template` 讀出，不以工作目錄的模板為準），並以 `get-stage` 與漂移偵測確認；不要期待 CD 自動恢復，也不必因此凍結其他發版。

**2. 長期關閉：移除 AI 路由並發版**

立即止血只是暫時的。AI 路由沒有開關（見「模板與 stack 一覽」），要長期關閉 AI 解析就得改模板：

1. 修改 `infra/platform/api-gateway.yaml`：移除 AI 路由、整合與呼叫權限（`AiAgentRoute`、`AiAgentIntegration`、`AiAgentInvokePermission`），以及 stage 的 `DependsOn` 與 `RouteSettings` 裡對它的引用。不要移除打包服務函式（`PackagerFunction`）的 `IMAGE_HOSTS`（`infra/photo-resources.yaml`）：所有打包（含一般任務）都要用這份核准圖片主機清單，移除會讓每一次打包都失敗。
2. **同一個 PR 也要更新要求 AI 路由存在的一致性檢查**：把預期改成「兩個環境都沒有這個入口」，不是刪掉或略過檢查；否則 Platform CI 會失敗，Platform CD 也不會部署。要改的測試（它們都會要求 AI 路由或它的資源存在）：
   - `infra/contract/platform/api_gateway_test.go`：`TestAPIGatewayAiResourcesExistInBothEnvironments`、`TestAPIGatewayThrottlesOnlyTheAiRoute`、`TestAPIGatewayProductionCorsAnswersAiPreflight`、`TestAPIGatewayStageDependsOnlyOnUnconditionalRoutes`。`TestAPIGatewayProductionCorsCoversPythonRoutes` 會確認 Python 與 AI 兩條路由都建立在正式環境：只把 AI 路由從它檢查的路由清單拿掉，Python 路由與 CORS 設定的檢查要保留。另外，預期路由列在 `apiGatewayCases` 與 `apiRoutes` 的測試（`TestAPIGatewayResourceSet`、`TestAPIGatewayRoutesIntegrationsAndPermissions`、`TestAPIGatewayImportsFollowNamingRule`、`TestAPIGatewayAttachesOnlyToOwnApi`、`TestAPIGatewayRouteRemovedWithItsDefinition`）也要把 AI 路由從這兩份清單拿掉。
   - `apps/backend-go/infra_contract_test.go`：`TestInfraAIRouteMatchesGoHandler`、`TestInfraAIInvokePermissionMatchesAgentPhotoPath`、`TestInfraAIResourcesHaveNoSwitch`。
   - `infra/contract/aiparser/ai_parser_test.go`：`TestAIParserInterfaceMatchesOtherTemplates`（要求 API 模板的 `AiAgentIntegration` 與 `AiAgentInvokePermission` 存在，並匯入 Go 函式的 ARN）。
3. 經 PR 審查，bump `infra/platform/VERSION`（純文字，第一行就是版號，例如 `1.0.0` 改成 `1.0.1`），由 Platform CD 部署。
4. 同時發布 Web 版本，移除網站的「使用 AI 解析」開關（bump `apps/web/package.json` 的版號，由 Web CD 部署網站並建立 tag；開關不再有建置旗標，要改程式才能隱藏）。
5. 在這些完成之前，立即止血的設定維持不動；完成後再恢復（設回模板的值，見 1a），或保留。`prod-ai-parser` 本身可以留著（沒有路由就不會被呼叫），之後要不要刪除另行決定（它的 export 被 API stack 匯入時不能刪，路由移除後才可以）。

1a 的立即止血與恢復已在 2026-12-03 的上線驗收演練過一次（結果見 1a）；1b 沒有演練。測試環境的 AI 費用則由整個 stage 的節流與測試函式自己的保留並行數限制（見「只有 AI 解析函式設定保留並行數」），測試 stage 本來就只承載測試用的路由，所以整個 stage 節流是安全的。

## 發版檢查清單

模板或參數檔的變更無法在 CI 的測試環境預演，所以合併前先自己檢查：

**合併前：**

- [ ] **後端線**：後端程式、`infra/photo-resources.yaml` 或它的正式參數檔有變動，已在 `apps/backend` 以 `uv version --bump patch`（或 `minor`、`major`）bump `pyproject.toml` 的 `project.version`，`uv.lock` 跟著更新（沒 bump，Backend CD 只會略過並輸出 notice，變更不會部署；只改 `pyproject.toml` 而沒更新 `uv.lock`，CI 的 `uv sync --locked` 會失敗）。
- [ ] **平台線**：照片 bucket 的模板（`infra/platform/photo-storage.yaml`）、API Gateway 的模板（`infra/platform/api-gateway.yaml`）、網站主機的模板（`infra/platform/web-hosting.yaml`）或它們的正式參數檔（`infra/params/prod-photo-storage.json`、`infra/params/prod-api-gateway.json`、`infra/params/prod-web-hosting.json`）有變動，已 bump `infra/platform/VERSION`（沒 bump，Platform CD 只會略過並輸出 notice，變更不會部署；改 bucket 的設定不必 bump 後端版號）。
- [ ] **bucket 設定的變更**（到期規則、版本控制、CORS）：PR 說明有寫預期的變更集內容；到期規則讓物件過期被刪除後無法回復，要寫明哪個前綴、幾天到期，並在本機以 `naver-test-deployer` 預演過。一次 bump 會同時部署三份平台模板，只為 API Gateway bump 版號之前，先確認另外兩份沒有不該一起發布的變更（做法見「Platform CI 與 Platform CD」）。
- [ ] **Go 線**：Go 程式、`infra/ai-parser.yaml` 或 `infra/params/prod-ai-parser.json` 有變動，已 bump `apps/backend-go/VERSION`（沒 bump，Backend Go CD 只會略過並輸出 notice，變更不會部署）。
- [ ] 需要程式配合的路由或整合變更（新增 Python 或 Go 的路由、改整合屬性或 CORS 標頭），已拆成兩個 PR：先 bump 提供方（後端或 Go）的版號、確認它的 CD 成功，再以另一個 PR bump 平台版號（見「三條發版線的部署順序」）。
- [ ] 新增或移除 photo-storage 的 export，或函式線要開始（停止）匯入它時，已依「三條發版線的部署順序」拆成多個 PR，先後順序正確；export 的**值**要改（換 bucket、拆 bucket）時，改走過渡參數流程，不在同一個 PR 直接改。
- [ ] Backend CI（含模板檢查）、Backend Go CI、Platform CI、Infra CI 都通過（只有路徑有變動的 CI 會執行）。
- [ ] **共用模板或參數檔的變更，已經在測試環境預演過**：合併前用這個分支的模板從本機演練（做法見「改模板的 PR：演練與預覽」）；或者合併後、bump 版號之前，先在 `main` 手動執行一次 Deploy Test，確認成功再 bump（這次合併對應的 CD 會因版號未 bump 而略過，屬於預期）。後一種做法的前提是目前宣告的版號已有對應的發版 tag：CD 判斷的是 tag 是否存在，不是這次有沒有 bump，上一次部署失敗而還沒有 tag 時，合併後 CI 成功就會觸發正式部署，等不到預演；這時只能在合併前用分支的模板在本機預演。
- [ ] 變更 IAM 權限、API 路由或刪除政策時，PR 說明有寫預期的變更集內容，並已預覽正式 stack 的變更清單（做法見「改模板的 PR：演練與預覽」）。
- [ ] 收回權限、把背景工作交給另一支函式、移除 export，或改路由接到的函式時，已依「要分多個 PR 上線的變更」拆成多個 PR。
- [ ] 改到 Python 的受管政策時，已確認正式政策的版本數少於 5；有人在 stack 之外替它建立過版本時，先請帳戶擁有者刪除非預設的舊版本（CloudFormation 更新時只保留上一個版本，正常情況下維持 2 個）。
- [ ] **首次上線（或刪除後重建）**：合併前已依「首次建立 `prod-ai-parser`」在本機建立 `prod-ai-parser`，並以新增的 `NaverProdDeployerPolicy` 版本部署帳戶基礎 stack。原因：`prod-api-gateway` 無條件匯入 `prod-GoFunctionArn`，`prod-ai-parser` 不存在時 Platform CD 的更新會失敗並回滾；Backend Go CD 也只能更新既有的 stack，不能建立它。`prod-photo-storage` 也必須先存在並匯出 `prod-PhotoBucketName`，否則 `prod-photo-resources` 的更新會因匯入不到而失敗並回滾；`prod-photo-resources` 也必須先存在並匯出 `prod-JobServiceFunctionArn`，否則 `prod-ai-parser`（Go 1.0.7 起）的更新同樣會因匯入不到而失敗並回滾。
- [ ] 沒有改動 export 名稱（已被匯入的 export 不能改名或移除）。
- [ ] 沒有把帳號 ID、含帳號 ID 的 ARN、測試 API 的 ID 或網址、secret 的 ARN 寫進任何檔案。
- [ ] 改帳戶模板的話，已確認大小仍低於 51,200 位元組，且知道要在合併後由本機部署。

**合併後：**

- [ ] 有 bump 後端版號時，Backend CD 的 `build`、`deploy`、`release` 三個 job 都成功，並建立了 `backend-v<version>` tag 與 Release；`prod-photo-resources` 的漂移偵測沒有差異。沒有 bump 時它應該是成功並輸出略過的 notice（三個路徑）。
- [ ] 有 bump `infra/platform/VERSION` 時，Platform CD 的 `build`、`deploy`、`release` 三個 job 都成功，並建立了 `platform-v<version>` tag 與 Release；`prod-photo-storage` 與 `prod-api-gateway` 的漂移偵測沒有差異，`prod-web-hosting` 部署中的模板和那個 commit 相同（它還不能做漂移偵測，見「驗證與漂移偵測」）。沒有 bump 時它應該是成功並輸出略過的 notice：若 notice 說三份平台模板或它們的正式參數檔有變更，代表那些變更還沒部署，要 bump `infra/platform/VERSION`。
- [ ] 有 bump `apps/backend-go/VERSION` 時，Backend Go CD 的 `build`、`deploy`、`release` 三個 job 都成功，並建立了 `backend-go-v<version>` tag 與 Release；`prod-ai-parser` 的漂移偵測沒有差異。沒有 bump 時它應該是成功並輸出略過的 notice：若 notice 說 Go 程式、模板或正式參數檔有變更，代表那些變更還沒部署，要 bump `apps/backend-go/VERSION`。
- [ ] 正式 API 的提交、狀態查詢與打包都正常。
- [ ] 同一次合併同時改了兩條以上發版線互相依賴的檔案時，確認提供方的 CD 先成功（見「三條發版線的部署順序」）。
- [ ] **合併 bump 版號的 PR 之後，確認 `main` 宣告的版號有對應的 tag**（`backend-v`、`backend-go-v` 或 `platform-v`，看 bump 的是哪個版號檔）。略過的 CD run 若出現「`main` 宣告的版號還沒有 tag」的 warning，先看 `main` 最新 commit 的 CI 還在不在執行、有沒有正在執行或等待中的 CD run，等它們跑完再確認；都沒有才去重跑被取消或失敗的 CD run（見「CI／CD 與一致性檢查」的 Backend CD）。
- [ ] 短時間內連續合併了多個 bump 版號的 PR 時，確認 `main` 目前宣告的版號那一個 CD run（Backend CD、Backend Go CD 或 Platform CD）有成功部署；若它被取消，重跑它（見「CI／CD 與一致性檢查」）。

## 災難復原

災難復原**走本機身分與匯入**，不走 CD：

| 情境 | 做法 |
| --- | --- |
| 正式 stack 被刪除，資源因 `Retain` 都還在 | 以 `naver-prod-deployer` 經正式執行角色重新匯入（見「重新匯入正式資源」），順序是 `prod-photo-storage` → `prod-photo-resources` → `prod-ai-parser` → `prod-api-gateway` |
| `prod-photo-storage` 被刪除（要先關閉 termination protection；它的 export 被 `prod-photo-resources` 匯入時 CloudFormation 不允許刪除，所以要先處理這個匯入方），bucket 與裡面的物件因 `Retain` 還在 | 以 `naver-prod-deployer` 把 `naver-blog-download-jobs` 匯入新建的 `prod-photo-storage`，漂移偵測沒有差異後補上 export，再開啟 termination protection（做法見「重新匯入正式資源」的「photo-storage 的匯入」）。**不要用 `aws cloudformation deploy` 直接建立**：同名的 bucket 已存在，建立會失敗 |
| `prod-ai-parser` 被刪除（要先關閉 termination protection），函式、角色與日誌群組因保留而還在 | 直接用「首次建立」的做法重新建立會因名稱重複而失敗，要依「重新匯入正式資源」的做法把它們匯入新建的 stack（`prod-photo-resources` 要先存在並匯出 `prod-JobServiceFunctionArn`；匯入用模板裡的 `Fn::ImportValue` 要換成實際值），匯入後再開啟 termination protection；secret ARN 要重新給定 |
| 帳戶基礎 stack 的角色損壞或被刪 | CD 本身依賴這些角色，只能在本機以 `naver-prod-deployer` 重新部署（見「部署帳戶基礎 stack」） |
| 正式 HTTP API 被刪除 | 正式執行角色以「既有的 API ID」限定範圍，新的 API 有新的 ID，執行角色管不到，**無法從零重建**。需要由帳戶擁有者以管理身分在 stack 外重建 API，更新 `infra/params/naver-account-bootstrap.json` 的 `ProdApiId` 並重新部署帳戶基礎 stack，再依「重新匯入正式資源」接管。**API ID 會改變，正式網址跟著改**，網站經 CloudFront 呼叫 API，所以要把 `infra/params/prod-web-hosting.json` 的 `ApiId` 改成新的，bump `infra/platform/VERSION` 後由 Platform CD 部署；Web 不必重新部署。若需要重建正式 API 變成常態，改以標籤限定正式 API（與測試一致） |
| `naver-prod-deployer` 的金鑰遺失 | 由帳戶擁有者以 root 重新建立金鑰，並重新設定本機 profile |

## 共用的 GitHub OIDC provider

GitHub Actions 用 OIDC 登入 AWS，需要帳戶裡有一個 OIDC provider（網址 `token.actions.githubusercontent.com`，audience `sts.amazonaws.com`）。**同一個帳戶、同一個網址只能有一個 provider**，而帳戶內既有的那個屬於另一個專案的 stack `xmd-github-cd`，所以：

- 本專案**不管理** provider：`naver-account-bootstrap` 不含 `AWS::IAM::OIDCProvider` 資源，部署角色只以 `arn:aws:iam::<AccountId>:oidc-provider/token.actions.githubusercontent.com`（`${AWS::AccountId}` 組成）參照它。
- 共用不會讓兩個專案取得對方的權限：每個專案的角色各自以 `sub` 限定自己的 repo。
- `xmd-github-cd` 對 provider 設了 `DeletionPolicy` 與 `UpdateReplacePolicy` 都是 `Retain`，刪除那個 stack 時 provider 仍然保留。

**症狀**：Backend CD、Backend Go CD、Platform CD 或 Deploy Test 的 `deploy` job 在「Configure AWS credentials」步驟失敗，訊息指出找不到 OpenID Connect provider 或無法 assume role。

**確認與重建**：

```bash
# 確認 provider 還在
aws iam list-open-id-connect-providers
```

若 provider 被移除：

1. 在中立的 stack 或由帳戶擁有者重新建立同網址的 provider（不要放進 `naver-account-bootstrap`：它會與另一個專案互相牽制）。provider 的 ARN 由網址組成，重建後 ARN 不變：

   ```bash
   aws iam create-open-id-connect-provider \
     --url https://token.actions.githubusercontent.com \
     --client-id-list sts.amazonaws.com
   ```

2. 以 `naver-prod-deployer` 重新部署帳戶基礎 stack（見「部署帳戶基礎 stack」），確認兩個部署角色的信任政策仍指向它。
3. 重新執行失敗的 CD 或 Deploy Test，確認可以登入。

## 不可變 sub 前綴與 repo 轉移

GitHub 發給 workflow 的 OIDC 憑證裡，有一個 `sub` 欄位標示「這是哪個 repo 的哪個 environment」。預設格式只含名稱，repo 改名、或有人建立同名 repo 時，可能被冒用。所以本 repo 啟用了不可變格式（`use_immutable_subject`），`sub` 會帶上 owner 與 repo 的**數字 ID**：

```text
repo:<owner>@<ownerId>/<repo>@<repoId>:environment:<production 或 test>
```

部署角色用 `StringEquals` 完全比對這個值；前綴部分是帳戶 stack 的參數 `GitHubSubjectPrefix`，寫在 `infra/params/naver-account-bootstrap.json`（owner 與 repo 的數字 ID 是公開值）。

**repo 轉移到其他 owner、或更名時，前綴會改變，必須更新，否則所有 CD 都會因為無法登入而失敗**：

1. 取得新的前綴（owner 登入名稱、owner ID、repo 名稱、repo ID）：

   ```bash
   gh api repos/<新 owner>/<repo> --jq '"repo:\(.owner.login)@\(.owner.id)/\(.name)@\(.id)"'
   ```

2. 更新 `infra/params/naver-account-bootstrap.json` 的 `GitHubSubjectPrefix`，經 PR 審查合併。
3. 以 `naver-prod-deployer` 在本機重新部署 `naver-account-bootstrap`（見「部署帳戶基礎 stack」；這一步完成之前 CD 無法登入）。
4. 轉移後重新確認 GitHub 設定（見「帳戶基礎 stack 與部署身分」的 `gh` 指令）：兩個 environment 的部署分支規則、secret `AWS_ACCOUNT_ID`、`test` environment 的變數 `AWS_REGION`，以及 `use_immutable_subject` 仍為 `true`。

## 日常觀察

這一節的查詢都用 CloudWatch Logs Insights，要先選對日誌群組：照片函式 `/aws/lambda/<stack 名稱>-python-photo-parser`（正式環境是 `/aws/lambda/naver-blog-image-downloader`）、任務服務 `/aws/lambda/<stack 名稱>-python-jobs`、打包服務 `/aws/lambda/<stack 名稱>-python-packager`、Go 函式 `/aws/lambda/<stack 名稱>-go-photo-parser`。各紀錄的欄位以印出它的模組說明為準。Go 函式的查詢見 [`apps/backend-go/README.md`](../apps/backend-go/README.md) 的「任務服務客戶端」與「結構化紀錄與用量」。

### 期限之後送到的結果會被丟掉

任務服務被節流或執行失敗時，`complete` 的非同步重試可能拖過任務期限：任務改成逾時失敗，已付費的 AI 解析結果被丟掉。這是「期限之後不會把結果存成 `completed`」的取捨，接受。

- 任務服務的非同步呼叫設定（`JobServiceEventInvokeConfig`）是重試 2 次、事件最多保留 480 秒。被節流時 Lambda 會在之後重送，直到事件待滿 480 秒；函式錯誤之後的重試要等更久（AWS 文件寫第一次重試約在 1 分鐘後，沒有實測），所以期限前最後一分多鐘送出的結果只要失敗一次就會逾期。
- 結果拖過期限才送到時，任務多半已經被輪詢收斂成 `failed`，任務服務回的是 `not_processing`，不是 `expired`；只查 `expired` 會漏掉最擔心的情況。

日常檢查看下面三個訊號，前兩個在任務服務的日誌群組（`/aws/lambda/<stack 名稱>-python-jobs`）以 CloudWatch Logs Insights 查。紀錄欄位的完整說明在 `apps/backend/src/jobs/api.py` 的模組說明。

1. 被丟掉的付費結果：

   ```text
   filter event = "job_result_ignored" and op = "complete" and parser = "ai" and (reason = "expired" or (reason = "not_processing" and status = "failed"))
   | stats count()
   ```

   `status` 是 `completed` 的 `not_processing` 是同一個認領代號的結果重複送達，不算。`parser = "ai"` 排除一般任務：後端 2.5.0 起一般任務也經 `complete` 寫回，拖過期限時一樣會印這行，但那不是付費損失。要一起看一般任務，拿掉 `parser = "ai"`，改成 `| stats count() by parser`；一般任務的筆數多，代表擷取常拖過期限，使用者看到的是逾時失敗。

2. 以函式錯誤結束、交給 Lambda 重試的結果：

   ```text
   filter event = "job_result_failed" and op = "complete"
   | stats count()
   ```

   重試成功的不會出現在第 1 項；重試用完或待滿 480 秒被丟棄的，看第 3 項。

3. 任務服務函式的 Lambda 指標 `Throttles`、`Errors`、`AsyncEventsDropped`（`AWS/Lambda` 命名空間）。`AsyncEventsDropped` 是重試用完，或在佇列待滿 480 秒而被丟棄的事件；待滿 480 秒的 `complete` 處理的任務已經逾期，不會再印第 1 項的紀錄，只算進這個指標。

   這個指標不分 `complete` 與 `fail`，也不分 AI 與一般任務，所以它的數字不等於付費損失的筆數。要估付費損失時，對照同一段時間任務服務的 `Throttles`，以及 Go 函式已經送出的 `complete` 筆數（在 Go 的日誌群組查；它是上限，大部分都正常寫入）：

   ```text
   filter event = "job_service_call" and op = "complete" and outcome = "queued"
   | stats count() by bin(1h)
   ```

三個訊號持續出現時，先看「其他設計決策」的「只有 AI 解析函式設定保留並行數」裡「任務服務的並行名額會被擠掉」那一項。

### 任務服務或打包服務無法啟動

後端 3.2.3 起，這兩支函式的環境變數 `S3_BUCKET_NAME` 沒設定或是空字串時，函式載入就失敗（之前會悄悄改用正式 bucket 的名稱）。模板在兩個環境都有設定，由 `infra/contract/shared` 看守，所以只有在 stack 以外的修改拿掉變數時才會發生。

**怎麼發現**：處理函式沒有執行，所以不會印任何事件紀錄，包括上面「期限之後送到的結果會被丟掉」第 2 項查的 `job_result_failed`。看這支函式的 Lambda 指標 `Errors`，並在它的日誌群組查：

```text
filter @message like /S3_BUCKET_NAME 未設定/
| stats count() by bin(5m)
```

**影響**（推論，未實測）：

- 經 API 呼叫時回 500；其他函式同步呼叫任務服務時得到函式錯誤。
- 任務服務無法啟動時，新的任務不會開始擷取或付費解析，因為 worker 要先認領成功。已經認領的任務會遺失結果，包括已付費的 AI 結果：`complete` 與 `fail` 是非同步呼叫，呼叫端只看到「已排進佇列」，日誌看起來正常。事件重試 2 次或待滿 480 秒後被丟棄，任務等到期限才變成逾時失敗。被丟掉的事件算進任務服務的 `AsyncEventsDropped` 指標。

**怎麼恢復**：重新部署不會恢復。模板沒有變更時變更集是空的，版號已有 tag 時 Backend CD 也會略過。要直接改函式的設定，把環境變數設回部署中的模板的內容（以下依文件整理，還沒有實際演練過）：

1. **準備身分**：改設定需要 `lambda:UpdateFunctionConfiguration`，`naver-readonly`、`naver-test-deployer` 與 `naver-prod-deployer` 依「本機操作身分」列出的範圍都沒有這個權限。先取得使用者同意，再由帳戶擁有者以管理身分（過渡期間是 `naver-root`）執行，或先替 `naver-prod-deployer` 新增只限這兩支函式的權限。
2. **列出應有的全部變數**：以部署中的模板（`aws cloudformation get-template`）這支函式 `Environment` 底下的每一個變數為準，不能只看函式現有的變數，因為被拿掉的可能不只 `S3_BUCKET_NAME`。`S3_BUCKET_NAME` 的值是 export `<環境>-PhotoBucketName` 的值；模板裡以條件或資源參照決定的值（例如 `EXTRACTION_FUNCTION_NAME`、`JOB_SERVICE_FUNCTION_NAME`），要依這個 stack 的參數、資源與同一份模板的 `Mappings` 換成實際的值。條件的結果是 `AWS::NoValue` 的變數不要列入：測試環境的 `DEBUG_MODE` 就是這樣，不能填 `false`，因為程式把任何非空的值都當成開啟。這一步與讀取函式現有的設定用 `naver-readonly` 就能做。
3. **整組送出**：`aws lambda update-function-configuration --environment` 會整組取代環境變數，漏掉的會被刪除，所以要把第 2 步的全部變數一起送出。
4. **確認**：再讀一次函式設定，和第 2 步的清單逐一核對，並做漂移偵測（見「驗證與漂移偵測」）。`naver-readonly` 不能啟動漂移偵測：測試環境用 `naver-test-deployer`，正式環境經同意後暫時啟用 `naver-prod-deployer`。

### 呼叫任務服務的往返時間

照片函式（擷取 worker）與打包服務每次呼叫任務服務，都在自己的日誌群組印一行 `job_service_call`（欄位見 `apps/backend/src/jobs/client.py`）。看每個操作的筆數與往返時間：

```text
filter event = "job_service_call"
| stats count(), avg(duration_ms), max(duration_ms) by op, outcome
```

### 派送擷取 worker 失敗

任務服務派送擷取 worker 沒有被確認時，在任務服務的日誌群組印一行 `dispatch_failure`：

```text
filter event = "dispatch_failure"
| stats count() by failure_kind, error_type, error_code
```

- **`failure_kind` 是 `rejected`**：AWS 以 400、403、404 或 413 確定拒絕。第一次提交時任務標成失敗、使用者看到 500；同一把 `Idempotency-Key` 重送時任務維持處理中、使用者看到 503。看 `error_code`：`AccessDeniedException` 查權限，`ResourceNotFoundException` 查函式名稱，其他查送出的內容。
- **`failure_kind` 是 `outcome_unknown`**：不確定有沒有送到，任務維持處理中、使用者看到 503。再分成三種：
  - 有 `error_code`：AWS 回的其他錯誤。`TooManyRequestsException` 是節流，`ResourceConflictException` 是函式正在更新。
  - 沒有 `error_code`，`error_type` 是逾時或連線類（`ReadTimeoutError`、`ConnectTimeoutError`、`EndpointConnectionError`、`ConnectionClosedError`、`SSLError` 等）：網路問題。`ServiceCallFailure` 是回應的狀態碼不是 202。
  - 沒有 `error_code` 的其他名稱（例如 `TypeError`、`ValueError`、`ParamValidationError`、`NoCredentialsError`）：程式或設定有問題。這些例外也當成結果不明，不會出現在 Lambda 的 `Errors` 指標，只有這裡看得到。

### 文章頁面離開 Naver，或很多文章同時讀不到

擷取用的瀏覽器只連得到 `naver.com`、`pstatic.net` 與它們的子網域（後端 3.2.0 起），只採用這篇文章的照片。這兩條規則寫死在 `apps/backend/src/extraction/browser_hosts.py` 與 `article_page.py`。在照片函式的日誌群組查：

- **整個文章頁面要離開 Naver 的次數**：

  ```text
  filter event = "extraction_navigation_blocked" and main_frame = 1
  | fields @timestamp, job_id, hosts.0, hosts.1
  | sort @timestamp desc
  ```

  Logs Insights 把 JSON 的 `true`、`false` 讀成 `1`、`0`。偶爾一筆是那篇文章自己把讀者帶到別的網站，使用者看到「文章頁面轉往 Naver 以外的網站，無法擷取照片。」。`main_frame` 是 `false` 的紀錄是側欄小工具（例如 `blog.naverblogwidget.com`）載入不了，是正常的，照片不受影響。

- **Naver 換了網域或文章網址的形式**：徵兆是原本正常的多篇文章同時以「等待圖片元素超時」或「無法讀取這篇文章，請確認網址是否正確，或稍後再試。」失敗，或上面的查詢突然多出很多筆、`hosts` 是同一個看起來屬於 Naver 的主機。處理方式：在瀏覽器打開其中一篇，從開發者工具的 Network 看文章頁與照片用了哪些主機、`iframe#mainFrame` 的網址長什麼樣子。

  - 換了網域：確認新主機確實屬於 Naver，再把網域加進 `browser_hosts.py` 的 `APPROVED_DOMAINS`。
  - 換了文章網址的形式：照 `apps/backend/CLAUDE.md` 的「文章網址規則」更新共用的規則。

  兩種都要在映像裡跑過真實瀏覽器的測試（指令見 `apps/backend/CLAUDE.md`）再發版。要先恢復服務時，照「緊急回復（Python）」退回 3.2.0 以前的映像；那一版沒有主機限制，看不到的文章也會回傳文章列表的照片，只當作暫時的措施。

### 漏抓照片，或擷取仍寫出 core dump

後端 3.2.1 起，在照片函式的日誌群組查：

- **有照片沒有被擷取的任務**：擷取只讀有可見標記（`egjs-visible`）的圖片，沒有標記的只記下數量。查詢列出有這種圖片的擷取：

  ```text
  filter @message like /張沒有 egjs-visible 標記、不擷取/
  | parse @message "找到 * 張圖片，另有 * 張沒有" as found_photos, skipped_photos
  | filter skipped_photos > 0
  | sort @timestamp desc
  | display @timestamp, @logStream, found_photos, skipped_photos
  ```

  最後一行用 `display`：`parse` 取出的欄位再列進 `fields`，Logs Insights 會以「Ephemeral field is already defined」拒絕這個查詢。

  這一行是 debug 訊息，沒有任務 ID：在同一個 log stream 往前找最近的「Worker 開始處理任務」，就是這個任務。整篇文章的圖片都沒有標記時不會有這一行，任務會以「等待圖片元素超時」失敗。偶爾一兩張可能是文章裡的裝飾圖；很多文章都有、張數又多時，代表 Naver 改了頁面，要更新 `apps/backend/src/extraction/naver.py` 的選擇器。

- **擷取之後仍寫出 core dump 的任務**：瀏覽器啟動時已經關掉 core dump，正常不會有任何結果。有結果代表瀏覽器當掉，而且關閉的設定沒有生效；一個檔案實測佔約 260 MB，會佔用 `/tmp`：

  ```text
  filter event = "extraction_resources" and phase = "end" and removed_core_dumps > 0
  | fields @timestamp, job_id, removed_core_dumps, removed_bytes
  | sort @timestamp desc
  ```

  只看 `phase` 是 `end` 的紀錄：`start` 那一行刪掉的，是更早的呼叫留下的檔案。

### 打包為什麼失敗或被略過

在打包服務的日誌群組查。紀錄的意思與 `reason` 的值見 `apps/backend/src/packager/worker.py` 與 `apps/backend/src/packager/service.py` 的 `PackageClaimOutcome`、`PackageResultOutcome`。

- **失敗的打包數與原因**：期限之後才發生的非預期失敗，會先印一行真正原因的 `package_failed`，寫入結果時發現已過期限、收斂成 1004 後再印第二行，所以要依 `package_id` 去重，原因看較早那一行：

  ```text
  filter event = "package_failed"
  | stats earliest(error_code) as cause_code by package_id
  | stats count() by cause_code
  ```

  日誌算出來的數量可能偏多，也可能偏少；某一個打包到底有沒有失敗，以 S3 的打包文件（`packages/{package_id}/{package_id}_results.json`）的 `status` 為準：

  - 少印一行 1004：打包文件已收斂成失敗，但沒有印紀錄。只有兩種情況：收斂時連續被別的寫入搶先，第三次（最後一次）寫入其實成功、卻沒收到回應；或寫入成功後連線中斷，讓那次呼叫以錯誤結束（worker 會再試一次，兩次都出錯才會漏）。
  - 多印一行 1000：打包其實已完成。保存 `completed` 兩次都出錯，但其中一次其實已經寫入，worker 只好當成非預期的失敗。

- **沒有認領到打包的執行**（例如 Lambda 重試或同一個事件重複送達，得到 `already_claimed`）：

  ```text
  filter event = "package_worker_skipped"
  | stats count() by reason
  ```

- **已經認領、結果卻沒寫進打包文件的執行**：

  ```text
  filter event = "package_result_ignored"
  | stats count() by status, reason
  ```

  `reason` 是 `write_conflict` 時，結果可能其實已經寫入：第三次（最後一次）寫入成功、卻沒收到回應時也會印這一行。以 S3 的打包文件的 `status` 為準。

  這兩種紀錄的 `reason` 常是 `deadline_passed` 時，對照打包服務函式的 `Throttles` 指標，確認是不是並行名額被節流、拉長了事件排隊；必要時調長 `PACKAGE_LIFETIME_SECONDS`（合約測試要求它至少比函式的 `Timeout` 長 60 秒）。

- **打包 log 存不進 S3 的次數**：打包本身不受影響，只少一份除錯用的 log，所以只留查詢、不建告警。照片函式的日誌群組以 `extraction_log_not_saved` 查同樣的情況。

  ```text
  filter event = "package_log_not_saved"
  | stats count() by error_type
  ```

- **被 Lambda 強制結束的執行**沒有打包 log，原因要看同一個 request id 的 `REPORT` 行：撞到執行時限時帶 `Status: timeout`（不會另外印 `Task timed out`），記憶體用完時帶 `Status: error` 與 `Error Type: Runtime.OutOfMemory`。之後這個打包會由期限收斂，印一行 1004 的 `package_failed`。

## 其他設計決策

### 只有 AI 解析函式設定保留並行數

測試與正式的 Go 函式各設定 Lambda 的「保留並行數」（`ReservedConcurrentExecutions`）10，同一時間最多執行 10 個，提交與背景解析合計。Python 的三支函式（照片、打包服務、任務服務）都沒有設定：

- **帳戶的 Lambda 並行上限是 1000**（`ap-northeast-1`，2026-12-25 從 10 提高）。保留並行數同時是下限與上限：這些名額只給那支函式用，那支函式也不能用更多。兩支 Go 函式共保留 20 個，其他函式共用剩下的 980 個。
- **為什麼要設定**：以前整個帳戶只有 10 個名額，間接限制了 AI 解析。上限提高後，只剩 API stage 的節流；解析變慢時（函式最長執行 360 秒），同時執行數可以累積到約 720 個（每秒 2 個乘上 360 秒的估計值）。
- **為什麼是 10**：等於以前整個帳戶的上限，不會比以前更受限。2026-12-25 查近 30 天的指標，正式函式平常最多同時執行 2 個，只有一天達到 10 個。`Throttles` 指標持續大於 0 時再調高。
- **代價**：10 個名額都被很慢的解析佔滿時，後面的任務會排隊。任務期限從提交起算 480 秒，排隊越久，能解析的時間越短：可能已經呼叫模型，卻仍以逾時失敗結束；排隊超過 480 秒的則直接丟掉，不呼叫模型。
- **API stage 的節流仍然需要**：**測試環境整個 stage 節流**（每秒 2 個請求、突發 5 個），因為測試 stage 只有測試用的路由；**正式環境只對 AI 路由節流**（同樣每秒 2 個請求、突發 5 個），因為正式 stage 還承載一般任務的提交、任務查詢與打包等不節流的路由，不能整個 stage 節流（HTTP API 不支援 AWS WAF，路由層級的節流只能以 stage 的 `RouteSettings` 設定）。解析很快時，主要由節流限制；解析變慢時，由保留並行數限制。兩者都不限制總費用，總量由 Anthropic Console 的用量上限控制。
- **帳戶上限不能低於 120**：Lambda 要求至少留 100 個名額給沒有設定的函式，加上兩支函式保留的 20 個。低於這個值時，設定保留並行數的部署會失敗（依 AWS 文件推論，未實測）。
- 要立刻停掉正式的 AI 解析時，把正式函式的保留並行數暫時設為 0，恢復時設回模板的值（見「AI 費用的緊急關閉」）。
- **任務服務的並行名額會被擠掉**：任務服務同時承接沒有節流的 `GET /api/jobs/{job_id}` 輪詢、一般任務的提交，以及 Go 函式與擷取 worker 的內部呼叫，也沒有保留並行數。帳戶上限提高到 1000 之後很難發生，但輪詢量極大時仍會擠掉 `create` 與 `claim`（回 503，可以恢復）和 `complete`（結果可能被丟掉，見「期限之後送到的結果會被丟掉」）。那一節的三個訊號持續出現時，再評估三個對策：替任務服務設定保留並行數、對 `GET /api/jobs/{job_id}` 加節流（平台 patch），或用同一個映像拆出只收內部呼叫的函式。

### 自呼叫權限涵蓋帶版本的函式 ARN

打包服務函式與 Go 函式以非同步方式呼叫自己來跑背景工作，兩個環境的執行角色都允許對自己的 `function:<名稱>` 與 `function:<名稱>:*` 兩種 ARN 呼叫。派送用的是「這次呼叫使用的函式 ARN」：API Gateway 匯入的 ARN 不帶版本，所以目前只用到前一種；日後路由改接別名或版本時，這個 ARN 會帶著別名或版本，少了 `:*`，自呼叫就會被拒絕。

照片函式不呼叫自己，也沒有這個權限：擷取 worker 由任務服務派送，原本的自呼叫權限在後端 3.0.2 收回。

### API Gateway 是獨立的平台發版線

API Gateway 原本跟著 Backend CD 一起部署，所以只改路由、CORS 或節流也要 bump 後端版號、重建 Python 映像。它現在放在 `infra/platform/`，有自己的版號檔、CI 與 CD（Platform CI、Platform CD，tag 是 `platform-v<version>`）：

- 改 API 的路由或節流不必 bump 後端版號，也不會牽動 Python 的映像與函式；只改 Python 或 Go 也不會重新部署 API Gateway。
- 代價是部署順序不再自動保證：以前 Backend CD 在同一個 run 先更新 `prod-photo-resources`、再更新 `prod-api-gateway`，新增 Python 路由時程式一定先上線；現在需要程式配合的路由或整合變更，要自己拆成兩個 PR、先發提供方（見「三條發版線的部署順序」）。沒有為此加自動化，出現一次失敗再考慮。
- 三條線各自序列化、互不等待：函式的 stack 與 API Gateway 的 stack 可以同時更新，因為換映像不改變函式 ARN，export 名稱又由兩邊各自的測試與對照測試固定。
- 平台模板放在 `infra/` 底下的子目錄 `infra/platform/`：版號檔和模板放在一起，目錄的變動就是 Platform CI 的觸發路徑；Infra CI 的 `cfn-lint` 範圍因此是 `infra/*.yaml infra/platform/*.yaml`（不用 `infra/**/*.yaml`，因為 `infra/contract/testdata/` 有刻意寫壞的 YAML 樣本）。
- 一致性檢查的 `shared` 與 `platform` 子套件共用根套件 `infra/contract` 的輔助函式與刪除政策分類表，只在根套件維護一份（見「一致性檢查」）。
- 照片 bucket 也由這條平台線部署：平台線的三個 stack 依序更新，photo-storage 在前（見下一節）。

### 照片 bucket 放在平台線

照片 bucket（正式是 `naver-blog-download-jobs`）由平台發版線管理：模板是 `infra/platform/photo-storage.yaml`，正式環境由 Platform CD 部署，測試環境由 Deploy Test 部署。只有 `photo-resources` 匯入它的名稱，Go 的 stack 不碰它。這樣放的理由：

- 改 bucket 的設定（到期規則、加密、版本控制、CORS）是照片資料的約定，不該綁在 Python 的版號與 Backend CD 上；每次 Python 發版，也不會再對裝著正式資料的 stack 跑變更集。
- 平台線因此同時在函式線的上游（photo-storage 提供 bucket 名稱，只有 Python 的 photo-resources 匯入它）與下游（API Gateway 匯入函式的 ARN）；stack 之間的依賴仍是單向：photo-storage → photo-resources → ai-parser → api-gateway。對應的部署先後規則見「三條發版線的部署順序」。
- 到期規則因此由平台線發版：ZIP 的保存期（`packages/` 的到期規則）在平台模板，預簽網址的效期在 Python 程式，拆服務時要寫明每個前綴的規則由誰審查。

**歷史**：bucket 原本在 Python 的 stack（`prod-photo-resources`、`test-photo-resources`），2026-12-09 以 CloudFormation 的資源匯入搬到現在的 stack。搬的是同一個 bucket，名稱、物件與設定都沒有改變。當時 Go 也直接讀寫它，搬出來還有一個理由：`ai-parser` 不必為了 bucket 名稱依賴 Python 的 stack。這個理由現在已經不適用：Go 1.0.7 起改經任務服務存取任務，`ai-parser` 改為匯入 `photo-resources` 的 `<環境>-JobServiceFunctionArn`；Go 1.0.8 起也不再匯入 bucket 名稱。

**為什麼不自成一條發版線**：每條線都要多一組 workflow 與看守測試。等 #63 讓新增發版線變便宜、bucket 設定變更變頻繁，或拆服務後出現更多儲存資源時再評估。

**要接受的取捨**：bucket 與 API Gateway 共用一個版號，一次 bump 會同時部署兩份模板。例如 bucket 的到期規則改了卻沒有 bump，之後一個只為 API Gateway bump 的版本會把到期規則一起部署出去（被刪掉的物件無法回復）。Platform CD 略過時的 notice 會逐份說明哪一個檔案有還沒部署的變更；bump 之前依「Platform CI 與 Platform CD」與發版檢查清單的做法先確認。

### 網站憑證使用萬用字元網域

憑證機構簽發前會檢查網域的 CAA 記錄（指定哪些機構可以簽發），而且會跟著 CNAME 查。建立憑證時，`naver-blog.leoho.app` 還指向 GitHub Pages，查到的是 `github.io` 的限制，裡面沒有 Amazon，所以只為它申請的憑證簽不下來。`*.leoho.app` 檢查的是 `leoho.app`，它沒有 CAA 記錄，切換網域之前就能簽好，之後續簽也不受影響。日後要在 `leoho.app` 加 CAA 記錄時，必須允許 `amazon.com`。

代價是這張憑證涵蓋所有一層子網域；它沒有開放匯出私鑰，只能用在同一個 AWS 帳戶的服務上。

### 映像建置的指令寫在四個 workflow，不抽成共用的 action

`docker build` 寫在 Backend CI、Backend Go CI、`deploy-component.yml` 與 Deploy Test，內容大同小異。沒有抽成本地的 composite action，理由是：

- **正式部署不能用**：composite action 從 job checkout 的目錄載入，正式部署用它等於執行被部署那個版本的程式（見 `deploy-component.yml` 開頭的說明）。抽出來之後，正式部署那一份仍要另外維護。
- **抽出來省不了多少**：每一處只有一個指令。不同的地方都有原因，例如正式部署加 `--no-cache`、Deploy Test 從獨立資料夾建置，抽成 action 反而要多傳參數。
- **不一致會被擋下**：`infra/contract/workflows` 的測試逐處檢查必要的選項（`--provenance=false`、`--sbom=false`、`linux/amd64`）、Dockerfile 與建置目錄。

建置變成好幾個步驟，或這些測試已經擋不住差異時，再重新評估。

### Python 與 uv 的版本寫在多處

Web 的 Node 與 pnpm、cfn-lint 與 ruff，在 CI 與 CD 都只有一處寫版號。Python 3.12 與 uv 做不到，因為各工具只讀自己的設定檔，沒有共同的來源；改成建置時再傳入版號，直接執行 `docker build` 就不保證得到正確的版本。所以維持寫在多處，靠測試比對：

| 版本 | 寫在哪裡 | 有沒有測試比對 |
| --- | --- | --- |
| Python | `apps/backend` 的 `.python-version`、`pyproject.toml`（`requires-python` 與 ruff 的 `target-version`）、`Dockerfile`（`UV_PYTHON`） | 有，不一致時 Backend CI 失敗 |
| Python | `.github/actions/setup-cfn-lint/action.yml`、`.devcontainer/devcontainer.json` | **沒有，升級時要自己記得改**。前者只用來執行 cfn-lint，後者只用在開發環境，漏改不影響正式環境 |
| uv | `apps/backend` 的 `pyproject.toml`（`required-version`）與 `Dockerfile`、`.devcontainer/Dockerfile` | 有，不一致時 Backend CI 失敗 |

### 已移除正式環境未使用的公開入口

正式環境原本有兩個由 Lambda 主控台建立觸發器時留下的入口，在接管後已經透過 stack 移除（最終模板不含它們）：

- 正式函式的 **Function URL**（無認證）與兩條允許任何人呼叫它的資源政策：任何人都能繞過 API Gateway 與它的設定，直接呼叫函式。
- 正式 API 的 **`ANY /naver-blog-image-downloader` 路由**與它的整合、呼叫權限：Python 沒有這個路徑，請求只會得到 404。

公開的網頁只呼叫正式 HTTP API，repo 歷史中也沒有使用過 Function URL。`infra/contract/shared`（photo-resources 模板）與 `infra/contract/platform`（API Gateway 模板）的測試確認：以正式參數檔求值時，模板不含 `AWS::Lambda::Url`、principal 為 `*` 的 `AWS::Lambda::Permission`、以 `ANY ` 開頭的路由與 `$default` 路由。確認指令見「驗證與漂移偵測」。

## 已移除的舊流程

下列手動流程已全部移除。保留任何會與模板互相覆寫的手動路徑，等於讓正式設定又脫離版控，下一次 CloudFormation 部署就會蓋掉手動改的內容，或造成漂移：

- `apps/backend/scripts/deploy-image.sh`、`apps/backend/scripts/update-function.sh`、`apps/backend/scripts/setup-aws-resources.sh` 與 `apps/backend/Makefile` 的部署目標（`make deploy` 等）：以本機金鑰建映像、推 ECR、覆寫 Lambda 設定、建立 S3 與 IAM。正式部署改由 Backend CD 經 CloudFormation 完成，函式設定與權限以模板為唯一來源。
- 測試環境專用的舊模板（`infra/test-photo-resources.yaml`、`infra/test-api-gateway.yaml`）：測試與正式現在共用 `photo-resources.yaml` 與 `platform/api-gateway.yaml`，測試由 Deploy Test workflow 部署；stack 名稱 `test-photo-resources` 與 `test-api-gateway` 沿用。
- Backend CD 原本的長期金鑰、`aws lambda update-function-code`、`update-function-configuration` 與「Update IAM policy」步驟，以及對應的 repository secrets（`AWS_ACCESS_KEY_ID`、`AWS_SECRET_ACCESS_KEY`、`AWS_LAMBDA_FUNCTION_NAME`、`S3_BUCKET_NAME`、`AWS_ECR_REPOSITORY_URI`、`AWS_REGION`）：CD 不再讀取它們，這些 secrets 已於 2026-12-03 刪除。舊 CD 用的其實是 root 的 access key（帳戶內沒有另外的 CI 專用金鑰），因為它曾存放在 GitHub secret，視為已外洩並輪替：本機改用新的 root 金鑰。刪除前做了三項唯讀排查（2026-12-03）：以舊金鑰為條件查詢所有 17 個已啟用區域、完整 90 天的 CloudTrail 事件，只有 `ap-northeast-1` 與 `us-east-1` 共 102 筆，用戶端只有本機 AWS CLI 與 GitHub Actions，建立或修改資源的事件都對應到已知的工作；IAM 沒有不明的 user、access key、role 或 provider；9 月起的費用只有 `ap-northeast-1` 的 ECR、Secrets Manager 與 S3。沒有發現濫用的跡象後，舊金鑰與輪替前的 credentials 備份檔已於 2026-12-03 刪除。這只能排除 CloudTrail 管理事件與帳單看得到的活動，資料事件（例如 S3 物件讀取）不在 CloudTrail 事件歷史中。
