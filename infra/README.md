# 基礎設施操作手冊

這份文件說明本專案所有 AWS 基礎設施怎麼定義、怎麼部署、出問題時怎麼回復。測試環境與正式環境都由 `infra/` 底下的 CloudFormation 模板建立與更新，不再有任何手動部署腳本。

寫給誰：要改模板、調整環境設定、處理部署失敗，或要接手維運的人。不需要先懂 CloudFormation，文件會用白話說明每個名詞。

通則：

- 命令都從 repo 根目錄執行。
- 這個 repo 是公開的：**不要把帳號 ID、含帳號 ID 的 ARN 或網址、測試 API 的 ID 與網址、任何 secret 的 ARN 寫進 repo、PR、issue 或公開的 log**。文件裡一律用 `<AccountId>` 或 shell 變數代替；需要帳號 ID 時，在自己的終端機用 `aws sts get-caller-identity` 取得。
- 指令範例中的金鑰一律以 profile 名稱或 `<...>` 佔位，不要把真實金鑰貼進任何檔案。
- 區域是 `ap-northeast-1`。

## 情境導覽

| 我想要… | 看哪一節 |
| --- | --- |
| 知道有哪些模板、stack 與誰負責部署 | 模板與 stack 一覽 |
| 改一個設定值（記憶體、CORS、模型名稱…） | 參數與設定值的來源 |
| 在測試環境試我的分支 | CI／CD 與一致性檢查（Deploy Test）、本機部署測試環境 |
| 從零建立測試環境，或重新給定測試的受保護值 | 本機部署測試環境 |
| 發版前確認該做哪些事 | 發版檢查清單 |
| 查被丟掉的付費結果、打包為什麼失敗，或呼叫任務服務花多久 | 日常觀察 |
| 正式環境部署成功但功能壞了，或想知道最早能退回到哪個版本 | 回復與緊急程序（含「回復的下限」） |
| 正式的 AI 解析讓模型費用失控，要立刻或長期關掉 | 回復與緊急程序（AI 費用的緊急關閉） |
| 第一次建立正式的 `prod-ai-parser`，或了解 Go 怎麼發版 | 本機操作正式環境與帳戶基礎 stack（首次建立 `prod-ai-parser`）、CI／CD 與一致性檢查（Backend Go CD、三條發版線的部署順序） |
| 新增或調整 API 路由（Python 或 Go 的路由都一樣），或了解 API Gateway 怎麼發版 | CI／CD 與一致性檢查（Platform CI 與 Platform CD、三條發版線的部署順序） |
| 讓 Web 的修改上線、重新部署網站，或更換建置網站用的 `VITE_API_*` secret | CI／CD 與一致性檢查（Web CD） |
| 刪掉測試 stack 之後清理留下來的資源 | 刪除政策與清除保留資源 |
| 部署帳戶基礎 stack（角色、ECR） | 本機操作正式環境與帳戶基礎 stack |
| 正式 stack 不見了或要重新接管 | 重新匯入正式資源、災難復原 |
| 改照片 bucket 的設定（生命週期、CORS…），或新增、移除 photo-storage 的 export | 發版檢查清單、CI／CD 與一致性檢查（Platform CI 與 Platform CD、三條發版線的部署順序）、其他設計決策（照片 bucket 放在平台線） |
| 照片 bucket 的 stack（photo-storage）不見了，或要把既有的測試 bucket 接回新建的 stack | 重新匯入正式資源（photo-storage 的匯入）、刪除政策與清除保留資源（刪除測試 stack） |
| GitHub 登入 AWS 失敗 | 共用的 GitHub OIDC provider、不可變 sub 前綴與 repo 轉移 |
| 查被擋圖片主機（`image_host_blocked`）的紀錄在哪、了解打包服務函式，或打包服務拆分的三個 PR 怎麼上線（第三個 PR 何時能合併） | 模板與 stack 一覽（重點）、CI／CD 與一致性檢查（打包服務拆分的部署順序） |
| 了解任務服務函式（`<stack 名稱>-python-jobs`），或任務服務拆分的兩個 PR 怎麼上線（合併順序、預覽變更清單、回復順序，以及 revert 後留在帳戶裡的資源），或任務服務為什麼能呼叫照片函式（`EXTRACTION_FUNCTION_NAME`、`LambdaExtractionInvoke`） | 模板與 stack 一覽（重點）、CI／CD 與一致性檢查（任務服務拆分的部署順序、任務服務接收一般任務的部署） |
| 了解 Go 怎麼經任務服務存取任務（環境變數 `JOB_SERVICE_FUNCTION_NAME`、角色的 `InvokeJobService`），或它的兩個 PR 怎麼上線（合併順序、預覽變更清單、回復順序） | 模板與 stack 一覽（重點）、CI／CD 與一致性檢查（Go 改經任務服務的部署順序）、回復與緊急程序（回復的下限） |
| 了解照片函式的擷取 worker 怎麼經任務服務認領、寫回與保存 log（照片函式的 `JOB_SERVICE_FUNCTION_NAME`、`LambdaJobServiceInvoke`），或這次上線與回復的做法（當時為什麼照片函式的 S3 權限還保留，後端 3.0.2 才收回） | 模板與 stack 一覽（重點）、CI／CD 與一致性檢查（擷取 worker 改經任務服務的部署）、回復與緊急程序（回復的下限） |
| 了解照片函式怎麼把 `POST /api/photos` 轉送給任務服務、為什麼 API 不再接受 `action`（後端 3.0.0），或這次上線的合併門檻（`legacy_action_request`）、預覽變更清單與回復做法（Web 不能回到 `web-v1.9.0` 之前） | 模板與 stack 一覽（重點）、CI／CD 與一致性檢查（照片函式轉送提交的部署）、回復與緊急程序（回復的下限） |
| 了解 API Gateway 怎麼直接把 `POST /api/photos` 交給任務服務（平台 1.3.1），或這次上線的前提（正式環境要先是後端 3.0.0 以後）、預覽變更清單、測試環境的演練與回復做法（後端 3.0.2 部署後平台不能回到 `platform-v1.3.1` 之前；平台 1.3.1 之後 Python 映像不能回到 `backend-v2.5.0` 之前） | API 路由一覽、CI／CD 與一致性檢查（API Gateway 改接任務服務的部署）、回復與緊急程序（回復的下限） |
| 了解後端 3.0.2 怎麼刪除照片函式的轉送與路由、收回它的 S3 權限、環境變數與 `PythonFunctionArn` 匯出，或這次上線的前提（確認 `PythonFunctionArn` 沒有匯入方）、預期的變更清單與回復做法（平台不能低於 `platform-v1.3.1`、Python 映像不能低於 `backend-v2.5.0`、回到後端 3.0.0 以前的三步順序） | 模板與 stack 一覽（重點）、CI／CD 與一致性檢查（刪除照片函式轉送與路由、收回權限的部署）、回復與緊急程序（回復的下限） |
| 了解四支函式收到非同步事件時的重試次數與事件最長保留時間（`EventInvokeConfig`），或這次上線的順序（帳戶基礎 stack 要先部署）、測試環境的演練與回復做法 | CI／CD 與一致性檢查（非同步呼叫設定的部署）、本機操作正式環境與帳戶基礎 stack（部署帳戶基礎 stack） |
| 搞懂為什麼這樣設計 | 其他設計決策 |

## 模板與 stack 一覽

| 模板 | 內容 | stack 名稱 | 參數檔 | 誰部署 |
| --- | --- | --- | --- | --- |
| `infra/platform/photo-storage.yaml` | 照片服務共用的 S3 bucket（只放 S3 資源，不放函式與 IAM），匯出 `<環境>-PhotoBucketName` 給 Python 的 photo-resources stack 匯入（Go 的 ai-parser 不碰儲存桶）；2026-12-09 起由這份模板管理，原本屬於 `photo-resources` | `test-photo-storage`、`prod-photo-storage` | `infra/params/test-photo-storage.json`（只有 `Environment`）、`infra/params/prod-photo-storage.json`（`Environment` 加正式 bucket 名稱 `PhotoBucketName`） | 正式：Platform CD（版號檔 `infra/platform/VERSION`）；測試：Deploy Test workflow。兩個 stack 一開始都是以資源匯入建立的（接管既有的 bucket）；Platform CD 與 Deploy Test 的 `deploy` 不檢查 stack 是否存在，stack 不存在時不要讓它們建立（見「重新匯入正式資源」） |
| `infra/photo-resources.yaml` | Python Lambda 函式（照片函式只執行擷取 worker，不匯出 ARN）、執行角色、兩個客戶受管政策（照片函式的 `PythonPolicy` 只有呼叫任務服務的權限，沒有任何 S3 權限；另一個是日誌權限）、日誌群組；另有打包服務函式（`<stack 名稱>-python-packager`，與照片函式同一個映像、以 `ImageConfig` 換入口）、它的執行角色（只有內嵌政策，沒有任何 `jobs/*` 權限）與日誌群組，並匯出 `<環境>-PackagerFunctionArn`；還有任務服務函式（`<stack 名稱>-python-jobs`，同一個映像、以 `ImageConfig` 換入口）、它的執行角色（只有內嵌政策，其中一個 statement 允許呼叫照片函式、派送擷取 worker，Sid `LambdaExtractionInvoke`）與日誌群組，並匯出 `<環境>-JobServiceFunctionArn`，函式的環境變數 `EXTRACTION_FUNCTION_NAME` 是照片函式的名稱；**不含 S3 bucket**，bucket 名稱以 `Fn::ImportValue` 匯入 `<環境>-PhotoBucketName` | `test-photo-resources`、`prod-photo-resources` | `infra/params/test-photo-resources.json`、`infra/params/prod-photo-resources.json` | 正式：Backend CD；測試：Deploy Test workflow |
| `infra/ai-parser.yaml` | Go AI 解析器的 Lambda 函式、執行角色、日誌群組；角色的權限有呼叫任務服務函式（Sid `InvokeJobService`，只涵蓋匯入的那一個函式 ARN）與 Anthropic secret 的讀取，Go 函式的環境變數 `JOB_SERVICE_FUNCTION_NAME` 就是這個 ARN。任務服務函式 ARN 匯入 `<環境>-JobServiceFunctionArn`（photo-resources 匯出）。Go 1.0.7 起程式不再讀寫 S3；第二個 PR（Go 1.0.8）移除了第一個 PR 暫時保留的儲存桶匯入、`S3_BUCKET_NAME` 與兩個 `jobs/*` S3 權限（`ReadAndWriteJobObjects`、`CheckJobObjectExistence`），移除後模板沒有任何儲存桶相關的內容（見「Go 改經任務服務的部署順序（兩個 PR）」） | `test-ai-parser`、`prod-ai-parser` | `infra/params/test-ai-parser.json`、`infra/params/prod-ai-parser.json`（兩個檔都只有 `Environment`） | 測試：Deploy Test workflow；正式：Backend Go CD 更新（以正式參數檔經正式執行角色部署），第一次建立由本機完成；Backend CD 與 Platform CD 都不部署這份模板 |
| `infra/platform/api-gateway.yaml` | HTTP API、stage、這個 API 的全部路由、整合、CORS、Lambda 呼叫權限 | `test-api-gateway`、`prod-api-gateway` | `infra/params/test-api-gateway.json`、`infra/params/prod-api-gateway.json` | 正式：Platform CD（版號檔 `infra/platform/VERSION`）；測試：Deploy Test workflow |
| `infra/account-bootstrap.yaml` | 兩個環境的部署角色與 CloudFormation 執行角色、測試的權限邊界 `naver-test-boundary`、四個 ECR repository | `naver-account-bootstrap` | `infra/params/naver-account-bootstrap.json` | 本機以暫時啟用的 `naver-prod-deployer`；不由 CD 部署 |

重點：

- **photo-resources、photo-storage 與 api-gateway 是兩個環境共用的模板**，用參數 `Environment`（只接受 `test` 與 `prod`）區分。正式環境的資源名稱寫在正式參數檔，與既有資源一致；測試環境不給名稱，由 stack 名稱衍生（例如函式是 `test-photo-resources-python-photo-parser`）。
- **Go 的資源另放在 `ai-parser.yaml`，不放進共用模板**。照片 bucket、Python、Go 與 API Gateway 由各自的流程與版號部署：bucket 與 API Gateway 屬於平台發版線（`infra/platform/VERSION` 與 Platform CD，一次依序更新 photo-storage 與 API Gateway 兩個 stack），Python 是 `apps/backend/pyproject.toml` 與 Backend CD，Go 是 `apps/backend-go/VERSION` 與 Backend Go CD：只改其中一條線，不會重新部署另外兩條線，例如只改 Go 不牽動 Python 與平台的正式部署，只改 API 路由或 bucket 的設定也不必 bump 後端版號。
- **每個 stack 都有對應的參數檔** `infra/params/<stack 名稱>.json`，內容是 `ParameterKey`／`ParameterValue` 的 JSON 清單，每次部署都明確傳入。
- 模板裡的 **條件一律以「功能」命名**（例如 `UsePermissionsBoundary`、`ThrottleWholeStage`、`ThrottleAiRouteOnly`），只在 `Conditions` 區段由 `Environment` 或參數推得一次，資源只引用條件名稱，不直接比對環境名稱。新增環境或調整差異時，只需要改 `Conditions` 區段。
- **打包服務函式與照片函式在同一個 stack**（`photo-resources.yaml`）：打包服務函式 `<stack 名稱>-python-packager`（正式是 `prod-photo-resources-python-packager`）與照片函式用同一個映像，模板以 `ImageConfig.Command` 把入口換成 `packager_app.lambda_handler`（照片函式用映像預設的 `app.lambda_handler`）；記憶體 2048 MB、逾時 120 秒，與照片函式相同；`/tmp` 是 2048 MB（後端 3.0.6 起，打包時 ZIP 寫在這裡，照片函式與任務服務函式仍是 512 MB），有自己的執行角色（`<stack 名稱>-python-packager-role`，只有內嵌政策）與日誌群組，並匯出 `<環境>-PackagerFunctionArn`。維運時要知道：
  - **`PACKAGER_FUNCTION_NAME`**：後端 3.0.2 之前，照片函式的環境變數，值是打包服務函式的名稱（模板以 `!Ref` 提供）。後端 3.0.0 之前，照片函式用它同步呼叫打包服務（`package` 與 `package_status` 兩個 action），它的政策也只允許呼叫這支函式；**後端 3.0.0 起照片函式不再呼叫打包服務**（`POST /api/photos` 的 action 已移除，照片函式只剩把提交轉送給任務服務與擷取 worker，見「照片函式轉送提交的部署」；平台 1.3.1 起 API Gateway 連提交也不再送到照片函式，照片函式只剩擷取 worker，見「API Gateway 改接任務服務的部署」），所以這個環境變數與呼叫打包服務的政策（Sid `LambdaPackagerInvoke`）已沒有程式使用，模板保留了一段時間，後端 3.0.2（change `06-retire-photo-function-routes`）已收回它們，照片函式現在沒有這個環境變數。
  - **`packages/*` 權限與 `IMAGE_HOSTS` 只在打包服務函式**：照片函式的受管政策只有呼叫任務服務的權限（後端 3.0.2 起沒有任何 S3 權限），所以沒有任何 `packages/*` 的權限，也沒有 `IMAGE_HOSTS`；打包 ZIP 的讀寫與核准圖片主機清單都在打包服務函式（角色的內嵌政策與環境變數）。照片函式收到 `package` 的 worker 事件會直接忽略。
  - **日誌在打包服務的日誌群組**：打包 worker 與內部 API 的紀錄寫在 `/aws/lambda/<stack 名稱>-python-packager`，不在照片函式的日誌群組。被擋圖片主機的 `image_host_blocked` 紀錄也在這裡：用 CloudWatch Logs Insights 查詢時要選這個日誌群組，以 `event = "image_host_blocked"` 篩選。
  - **並行名額**：帳戶的 Lambda 並行上限只有 10、由所有函式共用。後端 3.0.0 之前，轉呼叫期間照片函式在等打包服務回應時，兩支函式同時各佔一個名額（打包服務再呼叫任務服務時是 3 個，見下一項），打包服務沒有名額而被拒絕時，照片函式回 HTTP 503「打包服務忙碌中，請稍後再試。」（Web 1.8.2 以前的舊頁面對 `package_status` 遇到 503 會自動重試，`package` 要使用者自行重試）；後端 3.0.0 起照片函式不再呼叫打包服務，這些舊 action 的請求一律得到任務服務回的 400。Web 1.9.0 起改用新路由（見本項最後）。打包服務函式和其他 Python 函式一樣沒有設保留並行數（見「不設定保留並行數」）。平台 1.3.0 的 `POST /api/packages`、`GET /api/packages/{package_id}` 直接接到打包服務，不經照片函式，比後端 3.0.0 之前的 `package` action 少佔一個名額；打包服務本身沒有名額時（`GET /api/jobs/{job_id}` 則是任務服務本身沒有名額時），錯誤由 API Gateway 直接回給瀏覽器，函式的程式不會執行。2026-12-16 在測試環境把任務服務與打包服務的保留並行數暫時設成 0 實測：三條新路由都回 HTTP 503 `{"message":"Service Unavailable"}`，並帶 `access-control-allow-origin`，瀏覽器讀得到狀態碼；Web 1.9.0 的 GET 查詢最多送 3 次（兩條 GET 共用同一段重送，實測任務輪詢送了 3 次）、`POST /api/packages` 只送一次，之後都顯示「伺服器暫時無法使用，請稍後再試」（`errorServerUnavailable`），不是舊路徑的「打包服務忙碌中，請稍後再試。」。
- **任務服務函式與照片函式在同一個 stack**（`photo-resources.yaml`）：任務服務函式 `<stack 名稱>-python-jobs`（正式是 `prod-photo-resources-python-jobs`）與另外兩支函式用同一個映像，模板以 `ImageConfig.Command` 把入口換成 `job_service_app.lambda_handler`；記憶體 1024 MB、逾時 10 秒（比呼叫端同步呼叫的 15 秒讀取逾時短：打包服務的 `get_packageable` 與擷取 worker 的 `claim` 都等 15 秒，任務服務卡住時會先以函式錯誤結束；平台 1.3.1 起 `POST /api/photos` 由 API Gateway 直接呼叫任務服務（整合逾時 30 秒），不再有照片函式轉送時等的 15 秒；擷取 worker 的 `save_extraction_log` 只等 3 秒，等不到就放棄，只少一份除錯資料）、`/tmp` 512 MB，有自己的執行角色（`<stack 名稱>-python-jobs-role`，只有內嵌政策）與日誌群組，並匯出 `<環境>-JobServiceFunctionArn`。它替其他函式讀取 `jobs/` 的任務文件，讀到逾期的處理中任務時把它收斂成 `failed`；回應打包服務、Go 函式與照片函式（擷取 worker 自後端 2.5.0 起，轉送 `POST /api/photos` 的提交自後端 3.0.0 起）的呼叫（Go 1.0.7 起，Go 的提交與背景 worker 經它建立、認領與寫回任務，見「Go 改經任務服務的部署順序（兩個 PR）」），平台 1.3.0 起也回應 API 路由 `GET /api/jobs/{job_id}`（見「API 路由一覽」）；後端 2.4.1 起程式另外能接收一般任務的 `POST /api/photos` 並派送照片函式的擷取 worker（見「任務服務接收一般任務的部署」）；後端 3.0.0 到平台 1.3.1 之前，這條路徑的呼叫者是照片函式（由照片函式把整個事件原樣同步轉給任務服務，見「照片函式轉送提交的部署」）；**平台 1.3.1（change `05-point-photo-route-at-job-service`）起，API Gateway 直接把 `POST /api/photos` 交給任務服務**，請求規則與回應碼都由任務服務決定，收到的事件和以前照片函式轉送來的完全相同，照片函式不再接任何 API 路由（見「API Gateway 改接任務服務的部署」）；沒有背景 worker。維運時要知道：
  - **`JOB_SERVICE_FUNCTION_NAME`**：打包服務函式、照片函式（後端 2.5.0 起）與 Go 函式有，任務服務函式本身沒有；Go 函式的值和另外兩支不同，都不要手動改。打包服務函式與照片函式的值都是任務服務函式的名稱（`photo-resources.yaml` 以 `!Ref` 提供）：打包服務用它同步呼叫任務服務；照片函式的擷取 worker 用它同步呼叫（`claim`、`save_extraction_log`）與非同步呼叫（`complete`、`fail`）任務服務，見「擷取 worker 改經任務服務的部署」；後端 3.0.0 到平台 1.3.1 之前，照片函式也用它同步轉送 `POST /api/photos`（讀取逾時 15 秒、只試一次），見「照片函式轉送提交的部署」；平台 1.3.1 起 API Gateway 不再把這條路由送到照片函式，這段轉送程式已在後端 3.0.2（change `06-retire-photo-function-routes`）刪除。兩支函式的角色政策（打包服務角色的內嵌政策，與照片函式的受管政策 `PythonPolicy`）都有 Sid `LambdaJobServiceInvoke`，也只允許呼叫這支函式（不帶版本與帶 `:*` 兩種 ARN）。Go 函式的值是任務服務函式的 ARN（`ai-parser.yaml` 以 `Fn::ImportValue` 匯入 `<環境>-JobServiceFunctionArn`），Go 角色的內嵌政策（Sid `InvokeJobService`）也只允許呼叫這個 ARN（不帶版本與別名）；Lambda Invoke 的函式名稱可以直接放 ARN。
  - **任務服務的角色只有 `jobs/*`，加上呼叫照片函式**：內嵌政策有四個 statement：寫自己的日誌、`jobs/*` 的 `s3:GetObject` 與 `s3:PutObject`、整個 bucket 的 `s3:ListBucket`，以及後端 2.4.1 起的 `LambdaExtractionInvoke`（只有 `lambda:InvokeFunction`，資源是同一個 stack 的照片函式，不帶版本的 ARN 與加上 `:*` 的 ARN 兩個）。除此之外不能呼叫任何函式（不能呼叫打包服務或 Go 函式），沒有任何 `packages/*` 的權限，函式也沒有 `IMAGE_HOSTS`。測試環境套用權限邊界。
  - **`EXTRACTION_FUNCTION_NAME`**：只有任務服務函式有（後端 2.4.1 起），值是照片函式的名稱（測試 `test-photo-resources-python-photo-parser`，正式 `naver-blog-image-downloader`），不要手動改。名稱與上一項的政策資源都是用名稱組成（`PythonFunctionName` 有值時用它，否則用 `${AWS::StackName}-python-photo-parser`，與照片函式的 `FunctionName` 相同），**不用 `Ref` 或 `Fn::GetAtt` 指向照片函式的資源**：照片函式（後端 2.5.0 起）以 `!Ref JobServiceFunction` 取得任務服務的名稱，若任務服務這邊也引用照片函式，兩支函式就會互相依賴，CloudFormation 會拒絕整個模板；合約測試看守這一點。沒設定或是空字串時，任務服務的 `POST /api/photos` 在建立任務之前就以函式錯誤結束。
  - **打包服務角色沒有任何 `jobs/*` 權限**：打包服務經任務服務讀任務，它角色的 `S3JobStorage`（`jobs/*` 的讀寫）已在第二個 PR 收回（原因與順序見「任務服務拆分的部署順序（兩個 PR）」）。Python 這邊，現在只有任務服務函式能讀寫 `jobs/`：照片函式的程式自後端 3.0.0 起已不讀寫它（擷取 worker 自後端 2.5.0 起經任務服務，提交改為轉送，狀態查詢與打包的舊 action 已移除），它的 `S3JobStorage` 與 `S3BucketObjectCheck` 在後端 3.0.2（change `06-retire-photo-function-routes`）收回，照片函式沒有任何 S3 權限；打包服務或照片函式若又直接讀寫 `jobs/`，會被 S3 以 `AccessDenied` 擋下。
  - **日誌在任務服務的日誌群組**：任務服務的紀錄寫在 `/aws/lambda/<stack 名稱>-python-jobs`，不在另外兩支函式的日誌群組。逾期的一般任務在打包路徑上由任務服務收斂（寫入發生在任務服務），打包服務的日誌看不到這筆寫入。
  - **並行名額**：一次 AI 提交同時佔 Go 與任務服務各 1 個名額（`create` 與 `confirm_dispatch` 各呼叫一次，都很短）；背景 worker 的 `claim` 與非同步的 `complete`、`fail` 也各佔任務服務一個名額。一次 `POST /api/packages` 在呼叫任務服務的期間，同時佔 2 個並行名額（打包服務在等任務服務、任務服務在執行）；後端 3.0.0 之前經照片函式的 `package` action 是 3 個（多了照片函式在等打包服務），那條路徑已移除；打包 worker 開始時也會再呼叫一次任務服務。後端 3.0.0 到平台 1.3.1 之前，一次 `POST /api/photos` 提交在照片函式轉送的期間，照片函式（等任務服務回應）與任務服務同時各佔 1 個名額（共 2 個；任務服務在回應之前就派送擷取 worker，worker 開始執行到轉送返回之間短暫是 3 個），任務服務被 Lambda 拒絕時，照片函式回 HTTP 503「服務暫時忙碌，請稍後再試一次。」。平台 1.3.1（change `05-point-photo-route-at-job-service`）起 API Gateway 直接接任務服務，少了照片函式那一段同步呼叫：一筆提交只佔任務服務 1 個名額（任務服務在回應前派送擷取 worker，worker 執行時另佔 1 個）。任務服務自己沒有名額時，錯誤由 API Gateway 回應，不再是照片函式回的「服務暫時忙碌，請稍後再試一次。」（回應內容、實測與 Web 的處理見「API Gateway 改接任務服務的部署」）。任務服務自己回的 503「服務暫時忙碌，請稍後再試一次。」（任務服務回了錯誤代號、派送結果不明、重送時派送被確定拒絕）仍然存在。帳戶的並行上限只有 10、由所有函式共用。任務服務沒有名額而被拒絕時，打包服務回報可以重試的 `unavailable`，`POST /api/packages` 回 HTTP 503「打包服務忙碌中，請稍後再試。」（要使用者自行重試）；已排入的打包 worker 則把打包標成 `failed`，錯誤是同一句訊息，不下載圖片，使用者重新打包即可。任務服務函式和其他 Python 函式一樣沒有設保留並行數。
- **AI 路由沒有開關**：兩份共用模板（`photo-resources.yaml` 與 `platform/api-gateway.yaml`）與四個共用參數檔都沒有 `EnableAiParser` 參數與 `AiParserEnabled` 條件。`api-gateway.yaml` 在兩個環境一律建立 `POST /api/photos/agent` 的路由、整合與呼叫權限；`photo-resources.yaml` 的打包服務函式（`PackagerFunction`）與 `ai-parser.yaml` 的 Go 函式也一律有 `IMAGE_HOSTS`，它是 Python 打包（所有任務，在打包服務函式執行）與 Go AI 解析器共用的核准圖片主機清單，兩個環境一律設定、沒有開關；照片函式（`PythonFunction`）沒有這個環境變數。原本的開關有一個缺陷：CloudFormation 不允許 `DependsOn` 指向有條件的資源，stage 就無法保證在 AI 路由建立之後才對它設定節流。長期關閉 AI 因此不再是改參數檔，而是修改模板移除 AI 路由並經 PR 發版（程序見「AI 費用的緊急關閉」）。

## 參數與設定值的來源

每個值依性質放在下面其中一處，這樣設定值的來源都能在 PR 審查，不會有人在 AWS 主控台改了卻沒人知道。

| 性質 | 放在哪裡 | 例子 | 怎麼改 |
| --- | --- | --- | --- |
| 設計上固定的值 | 模板本身（兩個環境不同時，放在以 `Environment` 為鍵的 `Mappings`） | Python 照片函式與打包服務函式的記憶體 2048 MB 與逾時 120 秒、任務服務函式的記憶體 1024 MB 與逾時 10 秒；Go 記憶體 2048 MB 與逾時 360 秒；Go 的模型 `claude-sonnet-5-5`；核准的圖片主機清單；節流（測試整個 stage、正式只有 AI 路由，都是每秒 2 個請求、突發 5 個）；bucket 的生命週期規則與版本控制；日誌保留天數；兩個環境的 CORS（含允許的標頭）；API、stage 與函式的描述；詳細指標開關；`DEBUG_MODE` | 改模板，經 PR 審查後由對應的流程部署 |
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

受保護的值有四個。前三個（兩個 Anthropic secret ARN 與測試 Web 來源）模板都設為 `NoEcho`（`describe-stacks` 只會顯示 `****`）；第四個（測試 bucket 的名稱）不是機密，模板沒有設 `NoEcho`，`describe-stacks` 看得到，它只是依「不放進 GitHub 的值」的規則不寫進 repo 與參數檔：

| 值 | 參數 | 用在哪個 stack | 取得方式 |
| --- | --- | --- | --- |
| 測試用的 Anthropic secret 的完整 ARN | `AnthropicSecretArn` | `test-ai-parser` | 金鑰存放在 Secrets Manager 的測試 secret（名稱在 `test/` 底下，例如 `test/ai-photo-parser/anthropic`）。取得 ARN：`aws secretsmanager describe-secret --secret-id <secret 名稱> --query ARN --output text` |
| 正式用的 Anthropic secret 的完整 ARN | `AnthropicSecretArn` | `prod-ai-parser` | 金鑰存放在 Secrets Manager 的正式 secret，命名規則見下方「正式 secret 的命名規則」。取得 ARN 的指令與測試相同，只在自己的終端機執行，ARN 不寫進任何公開的地方 |
| 測試 Web 預覽的來源（協定加網址加連接埠，不含路徑與結尾斜線） | `WebOrigin` | `test-photo-storage`（bucket 的 CORS）、`test-api-gateway`（API 的 CORS） | 本機預覽固定用 4173 連接埠，所以是 `http://localhost:4173`；遠端來源必須是 HTTPS。必須與瀏覽器網址的來源完全相同；`test-photo-storage` 與 `test-api-gateway` 要是同一個值 |
| 測試 bucket 的名稱 | `PhotoBucketName` | `test-photo-storage`（bucket 本身；只存在這一個 stack，Go 不需要這個值，Python 的 `test-photo-resources` 匯入 `test-PhotoBucketName`） | 測試 bucket 的名稱由 CloudFormation 產生（以資源匯入接管既有 bucket 時，填入它的實際名稱）。要查目前的值，讀 `test-photo-storage` 的輸出 `PhotoBucketName`，指令在這張表的下方 |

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
| `<環境>-photo-resources` | `<環境>-PackagerFunctionArn`（打包服務函式） | `<環境>-api-gateway`（`POST /api/packages` 與 `GET /api/packages/{package_id}` 的整合，見「API 路由一覽」）；平台 1.3.0 部署後，photo-resources 不能再改名或移除這個匯出 | Python（Backend CD）→ 平台（Platform CD） |
| `<環境>-photo-resources` | `<環境>-JobServiceFunctionArn`（任務服務函式） | `<環境>-api-gateway`（`GET /api/jobs/{job_id}` 的整合，#67，平台 1.3.0 起；`POST /api/photos` 的整合與呼叫權限，平台 1.3.1 起；見「API 路由一覽」）與 `<環境>-ai-parser`（Go 1.0.7 起：函式的環境變數 `JOB_SERVICE_FUNCTION_NAME` 與角色的 `InvokeJobService` 呼叫權限都用它）；平台 1.3.0 部署後，photo-resources 不能再改名或移除這個匯出 | Python（Backend CD）→ 平台（Platform CD）與 Go（Backend Go CD） |
| `<環境>-ai-parser` | `<環境>-GoFunctionArn` | `<環境>-api-gateway`（兩個環境一律匯入，沒有條件） | Go（Backend Go CD）→ 平台（Platform CD） |

- **`<環境>-PythonFunctionArn` 已在後端 3.0.2 移除**：照片函式不接任何 API 路由，所以平台 1.3.1 起 `<環境>-api-gateway` 不再匯入它，photo-resources 也在後端 3.0.2（change `06-retire-photo-function-routes`）刪除輸出 `PythonFunctionArn` 與這個匯出。CloudFormation 不允許移除仍被匯入的匯出，所以 3.0.2 合併前要先確認它沒有匯入方（做法見「刪除照片函式轉送與路由、收回權限的部署」）；之後任何想把路由接回照片函式的平台模板，都會因為匯入不到而失敗。

- API 的 ID 與 stage 名稱只是 `<環境>-api-gateway` 的 Outputs（`ApiId`、`StageName`），**不 export**：沒有其他 stack 需要它們，也不讓測試 API 的 ID 經過其他 stack。
- **建立順序**：`photo-storage` → `photo-resources` → `ai-parser` → `api-gateway`。**刪除順序相反**（`api-gateway` → `ai-parser` → `photo-resources` → `photo-storage`）：CloudFormation 不允許刪除還被別的 stack 匯入的 export，也不允許刪除提供方 stack。例外是 `photo-storage` 的第一次建立：它不是依這個順序新建的，而是以資源匯入接管既有的 bucket（見「重新匯入正式資源」）。
- **每個環境都必須先有自己的 `photo-storage` stack，才能建立或更新 `photo-resources`**：匯入不到 `<環境>-PhotoBucketName` 時，`photo-resources` 的更新會失敗並回滾。`ai-parser` 不匯入 photo-storage 的任何名稱，所以不依賴它。`photo-storage` 本身不匯入任何 export。
- **每個環境都必須先有自己的 `photo-resources` stack，才能建立或更新 `ai-parser`**（Go 1.0.7 起）：`ai-parser` 匯入 `<環境>-JobServiceFunctionArn`，匯入不到時更新會失敗並回滾；刪除時順序相反，`photo-resources` 的這個匯出被 `ai-parser` 與 `api-gateway` 匯入期間，不能改名、移除或刪除 stack。
- export 一旦被匯入就**不能改名或移除**，名稱由 `infra/contract` 的一致性測試固定。提供方與匯入方分屬不同的發版線，兩邊的 CI 各自只檢查自己的模板，所以 `platform` 子套件另有對照測試，確認 API Gateway 匯入的函式 ARN 有人 export、photo-resources 匯入的 bucket 名稱與 photo-storage 匯出的一致，而且 ai-parser 不匯入 photo-storage 的任何名稱（見「一致性檢查」）。
- `api-gateway` 擁有這個 API 的全部路由（含 `/api/photos/agent`）：每條路由各有自己的整合與呼叫權限。`/api/photos/agent` 的三個資源在兩個環境一律建立、沒有條件，Go 函式的 ARN 一律以 `Fn::ImportValue` 匯入，所以 Go 映像更新只動 `ai-parser`，不動 API。
- **每個環境都必須先有自己的 `ai-parser` stack，才能建立或更新 `api-gateway`**：匯入不到 `<環境>-GoFunctionArn` 時，API stack 的更新會失敗並回滾。正式環境的順序是 `prod-photo-storage` → `prod-photo-resources` → `prod-ai-parser` → `prod-api-gateway`；`prod-ai-parser` 以 `infra/params/prod-ai-parser.json` 部署，檔案只有 `Environment: prod`，Go 映像位址與 Anthropic secret 的 ARN 在部署時才給定，不寫進檔案。第一次建立由本機完成（見「首次建立 `prod-ai-parser`」），之後 Go 映像與模板的更新由 Backend Go CD 負責；多條發版線同時改到互相依賴的檔案時的先後順序，見「三條發版線的部署順序」。

### API 路由一覽

這個 API 的全部路由都定義在 `infra/platform/api-gateway.yaml`（平台發版線），正式與測試兩個環境都建立。每條路由各有自己的整合（指向函式的 ARN，以 `Fn::ImportValue` 匯入上面匯出表的名稱）與呼叫權限：

| 路由 | 接到的函式（匯入的匯出名稱） | 取代的舊 action（後端 3.0.0 起 `POST /api/photos` 不再接受 action） |
| --- | --- | --- |
| `POST /api/photos` | 任務服務（`<環境>-JobServiceFunctionArn`，函式 `<stack 名稱>-python-jobs`），平台 1.3.1（change `05-point-photo-route-at-job-service`）起；平台 1.3.0 以前接照片函式（`<環境>-PythonFunctionArn`），後端 3.0.0 起由照片函式把整個事件原樣同步轉給任務服務 | — |
| `POST /api/photos/agent` | Go 函式（`<環境>-GoFunctionArn`），照舊 | — |
| `GET /api/jobs/{job_id}` | 任務服務（`<環境>-JobServiceFunctionArn`，函式 `<stack 名稱>-python-jobs`） | `POST /api/photos` 的 `status` |
| `POST /api/packages` | 打包服務（`<環境>-PackagerFunctionArn`，函式 `<stack 名稱>-python-packager`） | `package` |
| `GET /api/packages/{package_id}` | 打包服務（`<環境>-PackagerFunctionArn`，與 `POST /api/packages` 同一支函式） | `package_status` |

- `POST /api/photos` 在後端 3.0.0 之前處理 `download`、`status`、`package`、`package_status` 四個 action；3.0.0 起這四個 action 都移除，提交由任務服務決定怎麼回答（本文只能有 `blog_url`，必須帶 `Idempotency-Key`），帶 `action` 的請求得到 400「這次送出的內容無法處理，請重新整理頁面後再試一次。」（後端 3.0.8 起後面接「（錯誤代碼：2015）」）。查詢任務進度與打包只走表中的 `GET /api/jobs/{job_id}`、`POST /api/packages`、`GET /api/packages/{package_id}` 三條路由。
- 平台 1.3.1 起，`POST /api/photos` 由 API Gateway 直接交給任務服務：任務服務收到的事件和以前照片函式轉送來的完全相同，任務服務自己回的回應也相同（202、400、409、500 與任務服務回的 503 規則都不變）。唯一的差異在任務服務被 Lambda 節流、函式沒有執行時，改由 API Gateway 回 503（回應內容、Web 的處理與實測見「API Gateway 改接任務服務的部署」）。照片函式不再接任何 API 路由，只執行背景的擷取 worker（仍由任務服務以 `EXTRACTION_FUNCTION_NAME` 派送）。這條路由的三個資源（`PhotosRoute`、`PhotosIntegration`、`PhotosInvokePermission`）沿用原本的邏輯 ID，只換匯入的名稱；整合另外要等新的呼叫權限建好才切換，做法與預期的變更清單見「API Gateway 改接任務服務的部署」。
- 最後三條是平台 1.3.0 加上的新路由，接到的函式要後端 2.3.0 起的程式才能正確回應。2.3.0 之前的任務服務與打包服務程式會對這些請求回不含 `statusCode` 的 `bad_request` 物件，API Gateway 再把它當成 HTTP 200 送出（見「三條發版線的部署順序」的「順序錯了的後果」）。
- 每條路由各有自己的整合與呼叫權限。模板的邏輯名稱是 `JobStatusRoute`、`JobStatusIntegration`、`JobStatusInvokePermission`，以及 `PackageCreate*`、`PackageStatus*` 開頭的同類資源。呼叫權限的 `SourceArn` 把路徑參數寫成 `*`：`/*/*/api/jobs/*`、`/*/*/api/packages`、`/*/*/api/packages/*`，因為 execute-api 的 ARN 用的是實際請求的路徑（例如 `job_id` 的實際值），不是模板裡的 `{job_id}`。
- 路由名稱要和後端的路由對照表一致：任務服務與打包服務依 API Gateway 事件的 `routeKey` 找處理函式，模板裡接到這兩支函式（匯入 `<環境>-JobServiceFunctionArn` 或 `<環境>-PackagerFunctionArn`）的路由，路由鍵都必須在 Python 後端對應的路由對照表（`apps/backend/src/routes/jobs.py` 與 `packages.py` 的 `_ROUTES`）裡；對照表多出來的鍵允許，所以新增路由要先合併後端。`POST /api/photos` 從平台 1.3.1 起接任務服務，由這個一般的服務比對涵蓋。模板裡路由可以匯入的函式 ARN 只有三個：`<環境>-JobServiceFunctionArn` 與 `<環境>-PackagerFunctionArn`（這兩個和路由對照表比對），以及 `<環境>-GoFunctionArn`（認得、但不比對）。照片函式不接任何 API 路由（後端 3.0.2 起連這個匯出也移除了），所以 `<環境>-PythonFunctionArn` 和其他不認得的匯出一樣：任何路由匯入它，下面兩個測試都會失敗，提醒要決定這條路由接到哪支函式。Go 函式的路由不在這個比對裡（由 `apps/backend-go/infra_contract_test.go` 比對）。兩邊各有一個測試：`infra/contract/platform/route_tables_test.go` 的 `TestAPIGatewayRoutesMatchServiceRouteTables`（Platform CI 與 Infra CI 執行，讀 Python 原始碼，擋下只改模板的 PR），以及 `apps/backend/tests/test_route_table_template.py`（Backend CI 執行，擋下只改 Python 的 PR，並檢查處理函式讀取的路徑參數名和路由鍵 `{...}` 裡的名稱一致；另外有一個測試 `test_each_example_route_is_wired_through_template_route_table_and_handler`，把四個範例寫死，逐列確認模板的匯出、對照表的鍵與處理函式讀的路徑參數：任務服務的 `POST /api/photos`（不讀路徑參數）與 `GET /api/jobs/{job_id}`（讀 `job_id`），打包服務的 `POST /api/packages`（不讀）與 `GET /api/packages/{package_id}`（讀 `package_id`），這樣模板與對照表被一起改錯時也擋得住）。兩個 CI 的觸發路徑都不改：Backend CI 不監聽平台檔案，Platform CI 不監聽 Python 後端，各自在自己這一邊有變更時執行，再讀另一邊的檔案比對。

## 正式與測試的差異清單與收斂條件

原則：正式環境的差異大多是「如實重現正式現況」，不是設計選擇。**改變正式環境的行為一律是獨立的變更**，不夾帶在別的變更裡：先確認不影響正式功能，再改模板，經 PR 審查後 bump 該模板所屬發版線的版號，由對應的 CD 部署（photo-resources 是後端版號與 Backend CD，photo-storage 與 API Gateway 是 `infra/platform/VERSION` 與 Platform CD）。

### 目前仍然不同的項目

| 項目 | 正式 | 測試 | 為什麼不同 | 什麼時候可以收斂 |
| --- | --- | --- | --- | --- |
| API 的 CORS 來源與方法 | 來源只有 GitHub Pages 的 `https://leoho0722.github.io`（寫在 `Mappings`）；方法 `GET`、`POST`、`OPTIONS` | 來源是受保護參數 `WebOrigin`；方法 `GET`、`POST` | 正式只服務 GitHub Pages 網站，本機開發改連測試 API（見「以 Web 預覽連到測試 API」）；測試的來源是受保護值。兩個環境的允許標頭已經相同（`content-type`、`idempotency-key`：AI 路由上線時，正式加上 AI 提交會帶的 `idempotency-key`；預檢由 API Gateway 回應，模板沒有 `OPTIONS` 路由） | 不收斂。GitHub Pages 改用自訂網域或 GitHub 帳號改名之前，先改 `infra/platform/api-gateway.yaml` 的 `Mappings` 的正式來源並 bump 平台版號，部署完成後再切換；只改 repo 名稱不影響來源（路徑不屬於來源） |
| stage 名稱、API 與 stage 描述、詳細指標 | `default`、`Created by AWS Lambda`、開啟 | `test`、自訂描述、關閉 | stage 名稱是正式網址的一部分，改名會改網址 | stage 名稱不收斂；描述與詳細指標可隨時改 `Mappings` |
| 節流的範圍 | 只對 AI 路由 `POST /api/photos/agent`：每秒 2 個請求、突發 5 個（stage 的 `RouteSettings`，條件 `ThrottleAiRouteOnly`）；stage 預設與其他路由沒有節流 | 整個 stage 每秒 2 個請求、突發 5 個（`ThrottleWholeStage`） | 兩邊的網址都公開、模型呼叫有費用；正式 stage 還承載既有的 Python 路由，不能整個 stage 節流 | 不收斂：節流值相同，範圍不同是為了不擋到正式的 Python 路由；要調整節流值，改 API Gateway 模板並 bump 平台版號 |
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
- 打包服務函式與任務服務函式的執行角色在兩個環境都有整個 bucket 的 `s3:ListBucket`，讀不到物件時 S3 回 `NoSuchKey`（不是 `AccessDenied`）。照片函式的角色後端 3.0.2（change `06-retire-photo-function-routes`）起在兩個環境都沒有任何 S3 權限。
- 自呼叫權限一律涵蓋不帶版本與帶版本的函式 ARN（見「其他設計決策」）。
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
| `naver-prod-deployer`（政策 `NaverProdDeployerPolicy`） | 匯入正式資源、部署帳戶基礎 stack、首次建立或重建 `prod-ai-parser`、AI 費用的緊急止血，以及其他緊急修復。讀取檢查改用 `naver-readonly`，不必為此啟用 | 操作 `prod-*` 與 `naver-account-bootstrap` stack（含開關 termination protection）、執行匯入、建立部署角色與執行角色、把 `naver-cfn-exec-prod` 交給 CloudFormation、讀取本專案涉及的服務設定與 CloudWatch 指標、修改本專案四個 ECR repository 的設定；**上線 AI 解析時新增的政策版本另外涵蓋**（原政策對 ECR、Lambda、API Gateway 與 Secrets Manager 除了 ECR 設定之外都只有讀取）：正式 Go repository 的建立、刪除與推送（含 `ecr:GetAuthorizationToken`）、`prod/` 之下 secret 的 `secretsmanager:DescribeSecret`（不能讀取內容）、`prod-ai-parser-*` 函式的 `lambda:PutFunctionConcurrency` 與 `lambda:DeleteFunctionConcurrency`、正式 API stage 的 `apigateway:PATCH`（細節見下方）；**不能管理 OIDC provider，也不能修改帳戶內其他專案的資源** | **它能建立部署角色，權限屬於帳戶管理等級，不是受限身分**。平時停用 access key，只在上述情況暫時啟用，用完立刻停用；建議以 MFA 保護（目前政策沒有強制 MFA）；每次啟用前都要取得使用者同意 |

兩個政策的內容以 IAM 裡的實際版本為準（政策由帳戶擁有者以 root 建立，不在 repo）。政策有 5 個版本的上限，更新時要先刪除不再使用的舊版本。

`NaverProdDeployerPolicy` 原本對 ECR、Lambda、API Gateway 與 Secrets Manager，除了既有三個 repository 的設定之外都只有讀取，所以無法建立正式 Go repository，也不能執行下面的緊急止血。正式 AI 解析上線需要下列權限，由帳戶擁有者在部署加入正式 Go 範圍的帳戶基礎 stack 之前，以 `--profile naver-root` 新增政策版本（政策不在 repo，實際內容以 IAM 裡的版本為準，這些權限是否足夠以實際使用的結果為準：緊急止血的兩個 Lambda 權限已在 2026-12-03 的上線驗收演練確認足夠，備案用的 `apigateway:PATCH` 尚未實測）：

- **正式 Go repository**：`ecr:CreateRepository` 與 `ecr:DeleteRepository`（這個 repository 是 `RetainExceptOnCreate`，更新失敗回滾時 CloudFormation 會刪除剛建立的 repository），並納入既有的 ECR 設定修改權限；推送第一個映像需要的 `ecr:BatchCheckLayerAvailability`、`ecr:InitiateLayerUpload`、`ecr:UploadLayerPart`、`ecr:CompleteLayerUpload`、`ecr:PutImage`、`ecr:BatchGetImage`，只限這個 repository，加上不支援資源層級限定的 `ecr:GetAuthorizationToken`。
- **正式 secret**：`secretsmanager:DescribeSecret`，只限 `prod/` 之下的 secret，用來確認 secret 存在並在本機取得 ARN，不能讀取內容。
- **緊急止血**：`lambda:PutFunctionConcurrency` 與 `lambda:DeleteFunctionConcurrency`，只限 `prod-ai-parser-*` 函式（2026-12-03 的演練已確認足夠）；備案用的 `apigateway:PATCH`，只限正式 API 的 stage（備案尚未實測，權限是否足夠還沒確認）。

其他專案的資源仍不允許。政策的差異與政策模擬的結果，在執行前先給使用者看並取得同意。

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

沒有任何寫入、刪除、呼叫函式或讀取 secret 內容的權限。下面兩類檢查它做不到，仍要經擁有者同意後暫時啟用 `naver-prod-deployer`：

- **API Gateway 的讀取**（例如「驗證與漂移偵測」的 `get-routes`、`get-stage`，以及測試 API 的 `get-api`）：權限集沒有 API Gateway，因為測試 API 的 ID 會隨 stack 重建改變，無法只限定本專案的 API。之後要加時，以正式與測試 API 的 ID 限定範圍。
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
| Backend CI（`backend-ci.yml`） | `pull_request` 與 `push` 到 `main` 監聽同一組路徑：`apps/backend/**`、`contracts/job/**`（兩個後端共用的任務案例，與三邊共用的文章網址案例 `blog_urls.json`）、`infra/photo-resources.yaml` 與它的兩個參數檔（正式與測試）、`infra/contract/shared/**` 或根套件（`infra/contract/*.go`、`go.mod`、`go.sum`）、workflow 本身（`backend-ci.yml`）、cfn-lint 的 action（`.github/actions/setup-cfn-lint/**`）、Dev Container 的 `.devcontainer/Dockerfile`（它的 uv 映像必須和 `apps/backend/Dockerfile` 的相同，由 Python 單元測試檢查）變動；photo-storage 與 API Gateway 的模板與參數檔不在其中，由 Platform CI 檢查 | Ruff 檢查（唯讀；來自本 repo 的 PR 上有問題時由 `lint-autofix` job 套用安全修正，再檢查通過才以 GitHub App 的安裝 token 推回（推回的 commit 會觸發 CI）、修不掉就不推回並失敗，push、手動執行與 fork 的 PR 有問題直接失敗；和 Backend Go CI、Web CI、Infra CI 的修正 job 排隊執行，四邊同時有問題時不會互相讓推送被拒）、以 uv 安裝 `uv.lock` 鎖定的依賴後執行 Python 單元測試、photo-resources 模板的 `cfn-lint` 與 `infra/contract` 的根套件、`shared` 與 `platform` 子套件（`go test -race -count=1 . ./shared ./platform`；`platform` 是跨發版線的檢查，見「一致性檢查」），以及只建置、不推送的 Python 映像（`image`）；同一個 PR 有新的推送時取消舊的 run | 無 |
| Backend CD（`backend-cd.yml`） | Backend CI 成功後（`workflow_run`） | 呼叫可重複使用的 workflow：版號檢查（要部署的版號必須是 `main` 目前宣告的版號）、建置 Python 映像、更新正式的 `prod-photo-resources`（只有這一個 stack）、建立 `backend-v<version>` tag 與 Release；版號已發布時略過並輸出 notice（`main` 宣告的版號沒有 tag 時另有 warning，見「Backend CD」） | 只有 `deploy` job 有 |
| Backend Go CI（`backend-go-ci.yml`） | `apps/backend-go/**`（含版號檔 `VERSION`）、`contracts/job/**`（兩個後端共用的任務案例，與三邊共用的文章網址案例 `blog_urls.json`）、`infra/ai-parser.yaml`、`infra/photo-resources.yaml` 與 `infra/platform/api-gateway.yaml`（Go 的一致性測試會讀取它們）、AI 解析器參數檔（測試與正式）、`infra/contract/**`，或 workflow 本身（`backend-go-ci.yml`）變動 | Go 格式（唯讀的 `format` job；來自本 repo 的 PR 上不符時由 `format-autofix` job 以 `gofmt -w` 修正、以 `gofmt -l` 確認沒有剩餘後，才以 GitHub App 的安裝 token 推回（推回的 commit 會觸發 CI；順序和 Backend CI 的 `lint-autofix` 相同，確認失敗就不推回並失敗），不必等測試通過；push、手動執行與 fork 的 PR 不符直接失敗；和 Backend CI、Web CI、Infra CI 的修正 job 排隊執行，四邊同時有問題時不會互相讓推送被拒）、`go vet` 與測試（`test` job）、`infra/contract` 的根套件、`aiparser` 與 `platform` 子套件（`go test -race -count=1 . ./aiparser ./platform`；`platform` 是跨發版線的檢查，見「一致性檢查」），以及只建置、不推送的 Go 映像（`image`）；同一個 PR 有新的推送時取消舊的 run | 無 |
| Backend Go CD（`backend-go-cd.yml`） | Backend Go CI 成功後（`workflow_run`） | 呼叫同一個可重複使用的 workflow：版號檢查、建置 Go 映像、更新正式的 `prod-ai-parser`、建立 `backend-go-v<version>` tag 與 Release；版號已發布時略過並輸出 notice | 只有 `deploy` job 有 |
| Platform CI（`platform-ci.yml`） | `pull_request` 與 `push` 到 `main` 監聽同一組十一個路徑：`infra/platform/**`（含版號檔 `VERSION` 與兩份模板）、兩個 API Gateway 參數檔（`infra/params/prod-api-gateway.json`、`infra/params/test-api-gateway.json`）、兩個 photo-storage 參數檔（`infra/params/prod-photo-storage.json`、`infra/params/test-photo-storage.json`）、`infra/contract/platform/**`、根套件（`infra/contract/*.go`、`go.mod`、`go.sum`）、workflow 本身（`platform-ci.yml`）、cfn-lint 的 action（`.github/actions/setup-cfn-lint/**`）；也可以手動執行 | `Platform Template Lint`（以 `cfn-lint` 檢查 `infra/platform/*.yaml`，含 API Gateway 與 photo-storage 兩份模板；版號見 `.github/actions/setup-cfn-lint/action.yml`）與 `Platform Contract Tests`（`infra/contract` 的根套件與 `platform` 子套件，`go test -race -count=1 . ./platform`）；只讀取、不部署，沒有自動修正 job；同一個 PR 有新的推送時取消舊的 run（push 與手動執行不會被取消） | 無 |
| Platform CD（`platform-cd.yml`） | Platform CI 成功後（`workflow_run`） | 呼叫同一個可重複使用的 workflow：版號檢查、依序更新正式的 `prod-photo-storage` 與 `prod-api-gateway`（沒有映像，不建置也不推送；photo-storage 更新失敗時不更新 API Gateway，也不發版）、建立 `platform-v<version>` tag 與 Release（標題「Platform v<version>」）；版號已發布時略過並輸出 notice（`main` 宣告的版號沒有 tag 時另有 warning，見「Backend CD」） | 只有 `deploy` job 有 |
| 可重複使用的部署 workflow（`deploy-component.yml`） | 只能被 Backend CD、Backend Go CD 與 Platform CD 以 `workflow_call` 呼叫，不會被任何事件直接觸發 | `build` 與 `deploy` 兩個 job 的全部步驟，`release` job 只呼叫 `release-component.yml`（發版的步驟在那裡）；元件的設定（版號檔、tag 前綴、stack 清單等）都由呼叫端以輸入傳入；映像的三個輸入（Dockerfile、建置目錄、repository）選填，三個都填或都不填（Platform CD 一個都不填）；模板只能放在 `infra/<檔名>.yaml` 或 `infra/platform/<檔名>.yaml`（與 `STACK_PATTERN` 一致）；新增其他子目錄時，要先改 `STACK_PATTERN`，以及 `infra/contract/workflows` 裡負責檢查它的測試（`stackLinePattern` 與 `TestDeployComponentWorkflowStackTemplatePath`） | 只有 `deploy` job 有 |
| 可重複使用的發版 workflow（`release-component.yml`） | 只能以 `workflow_call` 呼叫，有兩個呼叫端：`deploy-component.yml` 的 `release` job（Backend CD、Backend Go CD 與 Platform CD 的第三層），以及 Web CD 的 `release` job（第二層）；不會被任何事件直接觸發 | `release` job 的全部步驟：先檢查呼叫端傳入的輸入（`component_name`、`tag`、`tag_prefix`、`version`、`version_format`、`deploy_content_paths`、`deploy_run_attempt`；`version_format` 只能是 `pyproject`、`plain-text` 或 `package-json`，最後一種是 Web 讀 `apps/web/package.json` 用的），格式不合格就在動到任何 tag 之前失敗；再整理自上一個 tag 以來的 commit、用 LKAIKit 的 lkai 撰寫 Release Notes，在建立 tag 之前比對部署內容和 `main` 最新的內容，最後建立 tag 與 GitHub Release；來源條件與 `deploy-component.yml` 的四個條件相同 | 無（只有 `contents: write`） |
| Infra CI（`infra-ci.yml`） | `infra/**`、`.github/workflows/**` 或 `.github/actions/setup-cfn-lint/**` 變動 | 全部模板的 `cfn-lint`（`infra/*.yaml` 與 `infra/platform/*.yaml`，版號見 `.github/actions/setup-cfn-lint/action.yml`）、全部 workflow 的 `actionlint`；`format`（`Infra Format Check`）以唯讀方式檢查 `infra/contract` 整個模組的 `gofmt`，來自本 repo 的 PR 上不符時，由 `format-autofix`（`Auto-fix infra gofmt (PR only)`）以 `gofmt -w` 修正 `infra/contract` 底下的 Go 檔，再以 GitHub App 的安裝 token 推回（commit 訊息是 `style(infra): 自動修正程式碼格式 (gofmt)`，推回的 commit 會觸發 CI；順序與 Backend CI 的 `lint-autofix` 相同，確認失敗就不推回並失敗）；push 到 `main`、手動執行與 fork 的 PR 格式不符直接失敗；`contract-tests`（`Infra Contract Tests`）執行 `go vet ./...`，以及整個 `infra/contract` 模組（根套件與 `shared`、`platform`、`aiparser`、`account`、`workflows` 所有子套件）的 `go test -race -count=1 ./...`（只檢查、不部署） | 無 |
| Deploy Test（`deploy-test.yml`） | 只能手動觸發（`workflow_dispatch`） | 建置 Go 與 Python 映像、依序更新四個測試 stack（`test-photo-storage` 以 `infra/platform/photo-storage.yaml` 部署，`test-api-gateway` 以 `infra/platform/api-gateway.yaml` 部署） | 只有 `deploy` job 有 |
| Web CI（`web-ci.yml`） | `push` 到 `main` 與 `pull_request`（目標 `main`）：`apps/web/**`、`contracts/job/**`（網址檢查的單元測試會讀 `contracts/job/blog_urls.json`；`contracts/job` 不在 Web 的部署內容裡，只改它時，Web 的版號已有 tag 的話，Web CD 依版號關卡略過、不部署網站）或 `.github/workflows/web-ci.yml` 變動；也可以手動執行（`workflow_dispatch`） | 安裝依賴後依序做型別檢查（`pnpm exec tsc -b`）、測試、建置與 Prettier 格式檢查（`pnpm format:check`），都在 `build-and-test` job（顯示名稱 `Build, Test & Format`）；格式不符時，來自本 repo 的 PR 由 `format-autofix` job（顯示名稱 `Auto-fix Formatting (PR only)`）以 `pnpm format` 修正，再以 GitHub App 的安裝 token 推回（推回的 commit 會觸發 CI；它不做推回前的再確認，Prettier 遇到語法錯誤會直接失敗、不推回）；push、手動執行與 fork 的 PR 格式不符時，`build-and-test` 的最後一步直接失敗；和 Backend CI、Backend Go CI、Infra CI 的修正 job 排隊執行 | 無 |
| Web CD（`web-cd.yml`） | Web CI 成功後（`workflow_run`） | 三個 job 依序執行：`version`（版號關卡：版號已有 tag 就略過；要部署時，版號必須是 `main` 目前宣告的版號，部署內容也不能已被 `main` 較新的 commit 取代）→ `pages`（呼叫 `deploy-pages.yml`，建置並部署 GitHub Pages）→ `release`（呼叫 `release-component.yml`，建立 `web-v<version>` tag 與 Release「Web v<version>」）；`pages` 失敗時不建立 tag；版號已發布時 `pages` 與 `release` 都略過、網站不更新，並輸出 notice（部署內容在 tag 之後有變更、或 `main` 宣告的版號沒有 tag 時另有 warning，見「Web CD」） | 無 |
| 可重複使用的網站部署 workflow（Deploy Pages，`deploy-pages.yml`） | 只能被 Web CD 的 `pages` job 以 `workflow_call` 呼叫，不會被任何事件直接觸發：push 到 `main` 不會部署，也沒有手動執行的入口 | `build` job 建置 Web CI 驗證過的那個 commit（建置前先確認它位於 `main`），組成 Pages artifact（把 `index.html` 複製成 `404.html` 作為 SPA fallback）並上傳；`deploy` job 部署到 GitHub Pages（它不 checkout、不安裝套件，只有 `pages: write` 與 `id-token: write`）；兩個 job 的第一步都確認版號關卡是同一次執行做的判斷（輸入 `version_run_attempt`），只重跑失敗的 job 時會失敗、不建置也不部署（見「Web CD」的「重新部署」）；建置網站用的 `VITE_API_BASE_URL`、`VITE_API_STAGE` 由 Web CD 以指名方式傳入 | 無（`pages: write` 與 `id-token: write` 只用來部署 GitHub Pages，不是 AWS 權限） |

沒有任何 CD 以 `workflow_run` 監聽 Infra CI，所以它的結果不會觸發部署。

**發版是三層巢狀呼叫**：Backend CD、Backend Go CD 與 Platform CD 呼叫 `deploy-component.yml`，它的 `release` job 再呼叫 `release-component.yml`（`backend-cd.yml` → `deploy-component.yml` → `release-component.yml`）。因此 Actions 畫面上，發版的 job 名稱多了一層，例如「backend / release / Release Notes & GitHub Release」：第一段是 Backend CD 的呼叫 job（`backend`），中間的 `release` 是 `deploy-component.yml` 裡呼叫 `release-component.yml` 的那一層，最後一段是 `release-component.yml` 裡實際執行的 job。這只是名稱多了一層，重跑與手動補發的做法見「Backend CD」的「失敗時」（沒有 tag 時選「Re-run all jobs」，tag 已存在只缺 Release 時選「Re-run failed jobs」）。注意重跑會沿用原本那次執行的 workflow 檔（巢狀呼叫的 `./.github/workflows/...` 也取自同一個 commit）：release 因暫時性的原因失敗（網路、LKAIKit 暫時不可用）可以照「失敗時」重跑；因 workflow 本身的接線錯誤失敗（例如漏傳 secret、輸入名稱打錯）時，把修正合併到 `main` 之後重跑舊的 run 仍會用錯誤的接線，要讓含修正的 commit 觸發新的 run（下一次 bump），或等問題修正後處理（見「失敗時」）。

**Web CD 只有兩層巢狀**：Web 沒有 stack 與映像，不經過 `deploy-component.yml`，Web CD 的兩個呼叫 job 各自直接呼叫一個共用 workflow：`pages` job 呼叫 `deploy-pages.yml`（建置並部署網站），`release` job 呼叫 `release-component.yml`（建立 tag 與 Release），也就是 `web-cd.yml` → `deploy-pages.yml` 與 `web-cd.yml` → `release-component.yml`。Actions 畫面上的 job 名稱同樣多一層，例如「pages / Build Pages artifact」、「pages / Deploy to GitHub Pages」與「release / Release Notes & GitHub Release」：前一段是 Web CD 的呼叫 job，後一段是被呼叫的 workflow 裡實際執行的 job。重跑沿用原本那次執行的 workflow 檔這件事，對 Web CD 也一樣；Web CD 沒有 tag 時重跑一律選「Re-run all jobs」，tag 已存在只缺 Release 時先選「Re-run failed jobs」（見「Web CD」的「重新部署」）。

**目前不建議把這幾個 CI 的 job 設成必要檢查**：Backend CI、Backend Go CI、Platform CI、Web CI 與 Infra CI 都有 paths 過濾。GitHub 只有在 job 被 job 層級的 `if` 略過時才把它當成成功（顯示為 skipped）；整個 workflow 因 paths 過濾沒有觸發時，它的檢查會一直停在 Pending，要求這些檢查通過的 PR 無法合併，例如把 Backend CI 的 job 設成必要檢查後，只改 Web 的 PR 就會一直等不到結果。之後改成不受 paths 過濾影響的設計（另開 change 處理）時再設必要檢查，屆時四個修正 job 也要計入：來自本 repo 的 PR 上，Ruff、gofmt 或 Prettier 的格式問題不會讓檢查 job 失敗，Backend CI 的 `Lint & Format Check`（`lint`）、Backend Go CI 的 `Format Check`（`format`）、Infra CI 的 `Infra Format Check`（`format`）與 Web CI 的 `Build, Test & Format`（`build-and-test`；型別檢查、測試與建置失敗仍會讓它失敗，只有格式不符不會）這時維持通過，改由修正 job 套用修正；修不掉的時候，只有修正 job（`Auto-fix Ruff (PR only)`、Backend Go CI 的 `Auto-fix gofmt (PR only)`、Infra CI 的 `Auto-fix infra gofmt (PR only)`、`Auto-fix Formatting (PR only)`）失敗。Infra CI 的兩個 job 名稱刻意加上 infra，因為必要檢查只看 job 名稱、不分 workflow，和 Backend Go CI 同名會分不出是哪一個，只把檢查 job 列為必要檢查的話，修不掉的問題仍可能被合併。修正 job 沒有要修的東西時顯示為略過（skipped），GitHub 把略過的 job 當成成功，不會擋住合併。`push` 到 `main`、手動執行與 fork 的 PR 不會自動修正，有問題時檢查 job 本身就失敗。

**修正 job 以 GitHub App 推回，推回的 commit 會觸發 CI**：四個修正 job（Backend CI 的 `lint-autofix`、Backend Go CI、Web CI 與 Infra CI 的 `format-autofix`）都以 GitHub App 的安裝 token 推回修正。Infra CI 的修正只改 `infra/contract` 底下的 Go 檔，不動模板、參數檔與 workflow 檔（App 沒有 Workflows 權限，所以不能推 workflow 檔的變更）。四份 CI 的 `GITHUB_TOKEN`（GitHub 替每次 workflow 執行自動發出的存取憑證）都只能讀取，沒有任何 job 能用它寫入（Web 的修正 job 另有 `packages: read`，用來安裝 `@leoho0722` 的套件）。不用 `GITHUB_TOKEN` 推回的原因：GitHub 不會為它推送的 commit 建立任何 workflow run，修正成功後 PR 最新的 commit 上沒有任何檢查結果；設了必要檢查之後，PR 會停在「等待檢查回報」，合併不了。以 App 的 token 推回則和一般推送一樣，會觸發 PR 上所有 workflow，在新的 commit 上重新檢查；這次沒有東西要修時，修正 job 顯示為略過（skipped）。修正 commit 的作者是 App 的 bot（`<app-slug>[bot]`），PR 的時間軸上看得出是 App 推回的。修不掉問題的時候修正 job 不會推回（Web 是 Prettier 遇到語法錯誤時），失敗結果留在 PR 最新的 commit 上。

四個修正 job 共用 job 層級的 concurrency group `autofix-pr-<PR 編號>`（`cancel-in-progress: false`，排隊時不取消執行中的修正 job），推到同一個 PR 分支時一個接一個排隊執行：後執行的那個 checkout 時已經包含前一個的修正，推送不會因為遠端已有新 commit 而被拒。限制是 GitHub 同一個 group 預設只保留一個等待中的 job：四個修正 job 同時有東西要修時，第三、第四個排進來會把前一個等待中的取消（它在舊的 commit 上顯示為已取消）。被取消的那個修正能不能補上，要看執行中的那個修正 job 有沒有推回：有推回的話，推回的 commit 會觸發新的 run，由新的 run 重新判斷還有沒有東西要修，被取消的那個就補上了；執行中的那個沒有推回的話（後端修不掉、推回前確認失敗，`infra/contract` 的 gofmt 修不掉，Web 的 `pnpm format` 遇到語法錯誤，或設定檢查、產生 App token 失敗），不會有新的 run，被取消的那個沒有人補，它所屬 workflow 的檢查 job（Backend CI 的 `lint`、Backend Go CI 與 Infra CI 的 `format`、Web CI 的 `build-and-test`）在來自本 repo 的 PR 上維持通過，只留下一個顯示為已取消（cancelled）的修正 job。

**維運者看到已取消的修正 job 時怎麼處理**：先看同一個 PR 上其他修正 job 有沒有推回。有推回的話，會由新的 run 補上，不用處理；它失敗、沒有推回的話，把那個問題修好再推送即可（推送會觸發新的 run，重新判斷所有格式問題），或到 GitHub 的 Actions 頁面，對被取消的那個 run 選「Re-run all jobs」重新執行（修正 job 的 checkout 取的是 PR 分支最新的內容，重新執行時會處理當下的格式問題）。

**Backend CI 的 `push` 與 `pull_request` 監聽同一組路徑**：兩個事件的路徑清單完全相同（元素與順序都一樣），包含 `apps/backend/**`、`contracts/job/**`（兩個後端共用的任務案例，與三邊共用的文章網址案例 `blog_urls.json`）、`infra/photo-resources.yaml` 與它的兩個參數檔（`prod-photo-resources.json`、`test-photo-resources.json`）、`infra/contract` 的 photo-resources 模板一致性檢查（`shared` 子套件的 `infra/contract/shared/**`，與它依賴的根套件 `infra/contract/*.go`、`go.mod`、`go.sum`），workflow 本身（`.github/workflows/backend-ci.yml`）與 cfn-lint 的 action（`.github/actions/setup-cfn-lint/**`，升級 cfn-lint 的 PR 也會觸發這條 CI），以及 Dev Container 的 `.devcontainer/Dockerfile`（它的 uv 映像必須和 `apps/backend/Dockerfile` 的逐字相同，由 `apps/backend/tests/test_build_config_dockerfile.py` 檢查，只升級 Dev Container 的 uv 也要跑這項檢查）。`infra/ai-parser.yaml` 與它的參數檔、photo-storage 與 API Gateway 的模板與各自的兩個參數檔則兩邊都不觸發（前者改由 Backend Go CI 觸發，由 Backend Go CD 部署；後者改由 Platform CI 觸發，由 Platform CD 部署）。photo-storage 與兩個後端模板之間的介面，由兩邊各自的一致性測試檢查（見「一致性檢查」）：多讓後端 CI 監聽 photo-storage，對部署把關沒有幫助，還會讓只改 bucket 的 PR 多跑兩條後端 CI。合併到 `main` 之後，Backend CI 成功會接著觸發 Backend CD，由 CD 依版號決定：`backend-v<version>` tag 還不存在就部署，已經存在就略過並輸出 notice，列出沒有部署的變更。所以只改一致性檢查、測試環境參數檔或 CI 檔的合併不必 bump 版號：Backend CI 照常執行，Backend CD 略過並輸出 notice。`infra/contract/workflows` 的 `TestBackendCITriggerPaths` 檢查兩個事件的路徑必須完全相同，而且恰好等於預期的清單。

**只改 `contracts/job/` 的 PR**：`contracts/job/`（`cases.json`、`operations.json` 與 `blog_urls.json`，說明見 [`contracts/job/README.md`](../contracts/job/README.md)）放的是共用的測試資料：任務案例，以及任務服務寫入操作的請求與回應範例，由 Python 與 Go 後端共用；文章網址案例 `blog_urls.json` 由 Python 後端、Go 後端與 Web 三邊共用，三邊的測試都讀它。Backend CI、Backend Go CI 與 Web CI 都監聽這個資料夾。這種 PR 合併後，三個 CI 都會執行，接著 Backend CD、Backend Go CD 與 Web CD 也會執行。三個元件目前的版號都已發布（對應的 tag 已存在）時，三個 CD 都略過、不部署：Web CD 略過時網站不更新，`contracts/job` 本來就不在 Web 的部署內容裡，所以不必 bump Web 的版號；如果之前已經 bump 但還沒發布的版號，CD 會照常部署那個版號。

**Platform CI 也一樣，`push` 與 `pull_request` 監聽同一組十一個路徑**（元素與順序都一樣）：`infra/platform/**`（含版號檔 `VERSION` 與兩份模板）、`infra/params/prod-api-gateway.json`、`infra/params/test-api-gateway.json`、`infra/params/prod-photo-storage.json`、`infra/params/test-photo-storage.json`、`infra/contract/platform/**`、根套件（`infra/contract/*.go`、`infra/contract/go.mod`、`infra/contract/go.sum`），以及 workflow 本身（`.github/workflows/platform-ci.yml`）與 cfn-lint 的 action（`.github/actions/setup-cfn-lint/**`）；`TestPlatformCITriggerPaths` 檢查兩個事件相同而且恰好等於預期的清單。API Gateway 與 photo-storage 的四個參數檔都要觸發：參數檔和模板一起部署（測試環境的參數檔由 Deploy Test 與本機部署使用），參數的變更要先經過 `cfn-lint` 與一致性檢查。Platform CI 只讀取、不部署，也沒有自動修正 job（`infra/contract` 的 gofmt 由 Infra CI 檢查，並在 PR 上自動修正），所以上面四個修正 job 的說明不適用於它。合併到 `main` 之後，Platform CI 成功會接著觸發 Platform CD，由 CD 依 `infra/platform/VERSION` 決定部署還是略過（見「Platform CI 與 Platform CD」）：只改測試環境參數檔或 CI 檔的合併不必 bump 平台版號，Platform CD 略過並輸出 notice。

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
- **fork 的 PR**：GitHub 不把 secret 交給 fork 的 PR，修正 job 不會執行，改由檢查 job 直接失敗。
- **token 的範圍**：修正 job 每次執行時才產生 token，只要求 contents 寫入、只涵蓋這個 repo，job 結束時自動撤銷。產生 token 的 `actions/create-github-app-token` 以 commit SHA 固定（它拿得到私鑰，tag 可以被移動，SHA 不會）。只有修正 job 能引用私鑰：四份 CI 各只有一個修正 job 讀得到 `AUTOFIX_APP_PRIVATE_KEY`，由 `infra/contract/workflows` 的看守測試確認（App token 步驟的輸入、權限與固定方式也由這些測試檢查）。
- **輪替私鑰**（懷疑私鑰外洩，或定期更換時）：
  1. 在 App 設定頁的 Private keys 區塊按 Generate a private key，下載新的 `.pem`。App 可以同時有多把私鑰，所以先加新的、確認後再刪舊的，修正不會中斷。
  2. 把新私鑰的全文更新到 secret `AUTOFIX_APP_PRIVATE_KEY`（repo 的 Settings → Secrets and variables → Actions → Secrets）。
  3. 確認修正 job 正常：例如開一個測試用的 PR、故意放一個格式不符的檔案，看修正 job 成功推回、推回的 commit 也有觸發 CI。
  4. 確認後回到 App 設定頁刪除舊的私鑰（刪除後立刻失效），並刪掉本機下載的 `.pem`。

### CD 只部署 main 上由 push 觸發的 commit

Backend CD、Backend Go CD、Platform CD 與 Web CD 以 `workflow_run` 接在 CI 之後。`workflow_run` 的分支條件比對的是「觸發端 workflow 執行的分支」，fork 的 PR 從名為 `main` 的分支發出時也符合，所以光靠分支條件擋不住。因此每個 CD 的**每個 job**（Backend CD、Backend Go CD 與 Platform CD 的呼叫 job，以及它們呼叫的可重複使用 workflow 的 `build`、`deploy`、`release`；Web CD 的 `version`、`pages`、`release`，加上它們呼叫的 `deploy-pages.yml` 的 `build`、`deploy`，以及 `release-component.yml` 的 `release`）都要同時滿足：

- CI 的結論是成功；
- 觸發事件是 `push`（不是 `pull_request`）；
- 觸發端的 repository 是本 repo（不是 fork）；
- 觸發端的分支是 `main`。

checkout `head_sha` 之後，還要用 `git merge-base --is-ancestor` 確認該 commit 是 `origin/main` 的祖先；取不到 `origin/main` 或不符合時 job 失敗，不會放行。`infra/contract/workflows` 的測試檢查每個 job 都帶這些條件與確認步驟。

### Backend CD：用 CloudFormation 部署正式環境

Backend CD 的檔案（`backend-cd.yml`）只剩觸發條件、來源條件、workflow 層級的權限與 `concurrency`，以及一個傳入 Python 元件設定的呼叫 job；`build` 與 `deploy` 兩個 job 的步驟都在可重複使用的 workflow `deploy-component.yml`，發版的 `release` job 再呼叫 `release-component.yml`（Backend Go CD 與 Platform CD 也走同一條鏈，見下面兩節）。**Backend CD 只更新 `prod-photo-resources` 一個 stack**：照片 bucket（`prod-photo-storage`）與 API Gateway 由 Platform CD 部署，改它們不必 bump 後端版號，也不會觸發 Backend CD。選可重複使用的 workflow 而不是本地 composite action 的原因：被呼叫的 workflow 來自呼叫端的 commit，而呼叫端以 `workflow_run` 觸發時，那是 `main` 的最新 commit，所以部署步驟一律來自 `main`，不是被部署的那個 commit；composite action 則從 `deploy` job checkout 的目錄載入，等於執行被部署版本的程式。呼叫端授予被呼叫 workflow 各 job 需要的最大權限（`contents: write`、`id-token: write`），被呼叫的 workflow 再逐 job 縮小。**區域與帳號 ID 的來源**見「參數與設定值的來源」：區域由呼叫端以輸入傳入，帳號 ID 由呼叫端以同名運算式指名傳入（`required: true`），宣告 `environment: production` 的 `deploy` job 拿到的是 `production` environment 的值。以下說明以 Python 元件的設定為例。

workflow 層級權限是 `{}`（什麼都沒有），`concurrency` 設在呼叫端的 workflow 層級、不取消進行中的部署（取消到一半的 CloudFormation 更新風險比等待更高）。只有符合來源條件的 run（與下方三個 job 的 `if` 完全相同）才放進共用的 `backend-cd` group；不合格的 run（fork 從自己的 `main` 分支發的 PR、手動觸發的 Backend CI、`main` 上失敗的 Backend CI）同樣會觸發這個 workflow，三個 job 都會被略過，但 `concurrency` 在 job 的 `if` 判斷之前就生效，所以它們改以 `run_id` 各自放進獨立的 group（`backend-cd-skipped-<run_id>`），不會取代等待中的合法部署，外部人士開 fork PR 也無法藉此取消正式部署。可重複使用的 workflow 自己不設 `concurrency`，避免兩邊的 group 互相卡死。合格的 run 在同一個 group 裡同一時間只有一個執行中與一個等待中，較新的等待 run 會取代較舊的。**排隊順序取決於 Backend CI 跑完的先後，不是 commit 的先後**，所以被取代或排在後面的 run，部署的不一定是較新的 commit；因此 `build` 與 `deploy` 都會比對「這次要部署的版號」與「`main` 目前宣告的版號」，不相等就失敗，不會把正式環境換回較舊的版本（見下方失敗時的處理）。三個 job，權限逐層縮小：

1. **build**（只有 `contents: read`，沒有任何 AWS 權限）：checkout `head_sha`（不保存憑證）並由 `Verify commit is on main` 取得一次 `main` 確認 commit 位於 `main`；讀取 `apps/backend/pyproject.toml` 的版號後，版號步驟以一次 `git fetch` 同時取得 `main` 與所有 tag 並記下 `main` 的 commit SHA（`main_sha`），作為這個 job 版號檢查與內容檢查共同依據的唯一一次取得，先檢查 `backend-v<version>` tag：已存在就略過，輸出 notice、逐一註明 `apps/backend`、`infra/photo-resources.yaml` 與 `infra/params/prod-photo-resources.json`（共三個路徑，不含測試環境參數檔）自該 tag 以來有沒有變更，不建置、不比對 `main` 的版號，`deploy` 與 `release` 也被略過；略過時另外讀 `origin/main` 宣告的版號（就是同一個快照，不再 fetch），那個版號沒有 tag（或讀不到）就輸出 warning（見下方「較新版號的 CD run 若被取消」）；tag 不存在才從記下的 `main_sha` 讀出 `main` 的版號，兩者不相等就失敗（不推送映像、不更新 stack），接著內容步驟直接用同一個 `main_sha` 比對部署內容（不再取得 `main`），確保版號與部署內容對同一個 commit 判斷；接著建置映像（關閉 provenance 與 SBOM，Lambda 不接受 manifest list）並存成 artifact（保存 1 天）。映像裡的依賴安裝（uv 依 `uv.lock` 安裝）都在 Docker 建置容器內執行。讀版號的三個地方（`build` 的版號步驟、略過時輸出 warning 的步驟、`deploy` 的比對步驟）都以 `sed` 讀取，所以 `pyproject.toml` 的版號必須以雙引號書寫（`version = "X.Y.Z"`，現在就是這個寫法），單引號或寫在 `[project]` 以外的區段都讀不到。
2. **deploy**（`environment: production`、`id-token: write`、`contents: read`，唯一能申請 OIDC token 的 job）：`Verify commit is on main` 先取得一次 `main` 確認 commit 位於 `main`；載入映像後、取得 AWS 憑證之前，版號步驟重新取得一次 `main` 並記下它的 commit SHA（`main_sha`），作為這個 job 版號檢查與內容檢查共同依據的唯一一次取得，從這個快照再比對一次版號（縮小 `build` 到部署之間 `main` 又前進的時間窗；這個 job 不執行任何語言環境，所以和 `build` 一樣以 `sed` 讀 `[project]` 區段的 `version`），不相等就失敗，不推送映像也不更新任何 stack；接著內容步驟直接用同一個 `main_sha` 再比對一次部署內容（不再取得 `main`），不同就失敗；通過後以標籤 `<version>-<commit 前 12 碼>` 推送到正式 ECR（同一個標籤已存在時沿用它的 digest，代表同一個 commit 重跑）；再以映像 digest、參數檔、`CAPABILITY_NAMED_IAM` 與正式執行角色更新 `prod-photo-resources`（只有這一個 stack），帶 `--no-fail-on-empty-changeset`。**這個 job 不執行套件安裝，也不執行該 commit 的腳本**（checkout 只為了取得模板與參數檔）；其中的 `docker` 指令只允許 `load`、`image inspect`、`tag`、`push`（`login` 若出現也可以），不能執行或建立容器（`run`、`exec`、`create`、`compose`），由 `infra/contract/workflows` 的測試檢查。
3. **release**（只有 `contents: write`，呼叫 `release-component.yml`，步驟在那裡）：`prod-photo-resources` 更新成功才執行；在已部署的那個 commit 上建立 tag 與 Release，Release notes 涵蓋 `apps/backend`、`infra/photo-resources.yaml` 與它的兩個參數檔（正式與測試）的變動，共四個路徑。

失敗時：

- CloudFormation 更新開始後失敗會自動回滾，CD 失敗且不建立 tag。
- **更新失敗時，重試或提交修正之前，先確認 stack 狀態**：以 `naver-readonly` 執行 `AWS_PROFILE=naver-readonly aws cloudformation describe-stacks --stack-name prod-photo-resources --region ap-northeast-1 --query 'Stacks[0].StackStatus' --output text`。失敗發生在更新開始之前（例如取得憑證或建立變更集時），stack 沒有被改動，會維持原本的穩定狀態：更新過的是 `UPDATE_COMPLETE`，建立或匯入後沒更新過的是 `CREATE_COMPLETE` 或 `IMPORT_COMPLETE`；更新開始後失敗會回滾到 `UPDATE_ROLLBACK_COMPLETE`（已回到更新前的狀態）。`CREATE_COMPLETE`、`UPDATE_COMPLETE`、`UPDATE_ROLLBACK_COMPLETE`、`IMPORT_COMPLETE`、`IMPORT_ROLLBACK_COMPLETE` 都可以再更新（`ROLLBACK_COMPLETE` 是建立失敗、不能更新）；`UPDATE_ROLLBACK_IN_PROGRESS`（或其他 `_IN_PROGRESS`）要等它結束，再看一次；`UPDATE_ROLLBACK_FAILED` 代表回滾也失敗，要先以 `AWS_PROFILE=naver-readonly aws cloudformation describe-stack-events --stack-name prod-photo-resources --region ap-northeast-1` 找出失敗事件（`UPDATE_FAILED` 或 `UPDATE_ROLLBACK_FAILED`）的原因並排除，再以暫時啟用的 `naver-prod-deployer` 執行 `AWS_PROFILE=naver-prod-deployer aws cloudformation continue-update-rollback --stack-name prod-photo-resources --region ap-northeast-1 --role-arn arn:aws:iam::<帳號 ID>:role/naver-cfn-exec-prod` 繼續回滾（`--role-arn` 要用 CD 相同的 `naver-cfn-exec-prod`，之後的操作都會沿用它；不要加 `--resources-to-skip`，跳過的資源會被標成 `UPDATE_COMPLETE`，與模板不一致）。確認狀態是上面列出可以再更新的狀態之一（處理過回滾失敗的話會是 `UPDATE_ROLLBACK_COMPLETE`）且正式 API 可用之後，才依失敗原因重跑或提交修正。
- `deploy` 失敗時，確認狀態是上面列出可以再更新的狀態之一後，若距離這個 run 的 `build` 完成不到 1 天，在 GitHub 的 run 頁面選「Re-run failed jobs」即可重試：映像標籤已存在而沿用 digest。超過 1 天（映像 artifact 只保留 1 天，見 `deploy-component.yml` 的 `retention-days`），或重跑時在下載映像的步驟失敗，先確認這個候選版本仍是要部署的版本（`main` 宣告的版號沒有變），再選「Re-run all jobs」重新建置並產生 artifact；平台線（Platform CD）沒有映像，不受映像 artifact 保存期限的限制。
- **更新成功但 `release` 失敗而沒有 tag 時**：在這個 run 頁面選「**Re-run all jobs**」。只重跑 release（選「Re-run failed jobs」）在沒有 tag 時會被 `Refuse a re-run of only the release` 直接拒絕（在撰寫 Release Notes 之前失敗），release 不再自行從 git 歷史推斷哪個 commit 最後部署了這個版號。選「Re-run all jobs」會重新跑過版號與部署內容的關卡：通過時，對同一個 commit 會沿用 ECR 既有的映像 digest、CloudFormation 變更集為空，並在同一次執行裡建立 tag 與 Release；若 `main` 已改用新的版號，版號關卡會失敗，舊版號不會有 tag 與 Release，這是預期的結果，不要自行補 tag。失敗步驟是 `Verify deployed content still matches main before release` 時先看錯誤訊息：說明部署內容和 `main` 目前的內容不同時不要重跑，照下面「部署內容和 `main` 不同時失敗」處理；說明無法取得 `main`、讀不到 `main` 的版號或無法比對時，排除原因後同樣選「Re-run all jobs」重新判斷。

  **步驟拒絕建立 tag 時**：不要自行補 tag。先到 Actions 頁面看這條發版線還有沒有排隊中或執行中的 CD run，以及 `main` 上還沒跑完的 CI：有的話等它們結束，較新的修正會由它們部署並建立這個版號的 tag。都結束了仍沒有這個版號的 tag 時，bump 版號再合併：新版號的 run 會部署 `main` 目前的內容並建立新版號的 tag（Platform CD 會依序更新每個 stack，讓它們回到同一個 commit 的內容），舊版號不會有 tag 與 Release，和「版號不是 `main` 目前宣告的版號時失敗」那項的結果相同。

  **tag 已存在、只缺 Release 時**（例如 `Create release` 推送 tag 之後建立 Release 失敗）：在這個 run 頁面選「**Re-run failed jobs**」。`Check existing release tag` 排在拒絕只重跑之前，會確認遠端 tag 指向這次部署的 commit 且 Release 不存在（HTTP 404），接著略過拒絕判斷與內容比對，由 `Create release for existing tag` 以 `--verify-tag` 自動補建 Release，不移動也不重建 tag（這種情況不要選「Re-run all jobs」，重跑全部會在部署關卡看到 tag 已存在而略過，補不回 Release）。如果 `Check existing release tag` 因讀不到遠端 tag 而失敗，排除原因後先以 `git ls-remote` 確認 tag 是否存在（tag 已存在時選「Re-run failed jobs」，tag 不存在時改選「Re-run all jobs」）；如果是在已確認 tag 指向這次部署 commit 之後查詢 Release 失敗，排除原因後選「Re-run failed jobs」重新檢查。若超過初次執行 30 天已無法在 Actions 重跑，才改在本機執行 `gh release create <tag> --verify-tag --title "<元件> v<版號>" --generate-notes` 手動補建 Release（`--verify-tag` 讓遠端沒有這個 tag 時直接失敗，避免打錯版號時從預設分支建立新的 tag；元件是 `Backend`、`Backend Go` 或 `Platform`，和自動建立的 Release 標題相同；`--generate-notes` 由 GitHub 產生內容，不是 LKAIKit 撰寫的 Release Notes），不要移動或重建 tag。維持「不要自行補 tag」的規則。
- **只重跑 release 之前，先核對 stack 目前部署的內容、tag 與 Release**（**只適用於拒絕只重跑 release 的變更合併之前觸發的舊 run**：重跑沿用原本那次執行的 workflow 檔，所以舊 run 只重跑 release 時仍走舊的歷史比對流程；新 run 在沒有 tag 時會直接拒絕只重跑 release，不需要走這份核對；Backend Go CD、Platform CD 與 Web CD 的舊 run 也照這一項）：舊版 `release` 不會去看 stack 實際部署了什麼，所以重跑舊 run 的 release 之前要自己確認 tag 會建在真正部署的那個 commit 上。核對一律用唯讀的 `naver-readonly`，每個 AWS 指令都明確帶 `--profile` 與 `--region`，紀錄裡的帳號 ID 一律遮蔽：
  1. **找出要重跑的 run 部署的 commit**：到那個 run 的 `build` job，看 `Verify commit is on main` 步驟印出的「commit <完整 SHA> 位於 main」，那個 SHA 就是這個 run 部署的 commit（run 頁面標示的 commit 可能是 `main` 較新的 commit，不要拿它當依據）；映像標籤 `<版號>-<commit 前 12 碼>` 的後半也是它。
  2. **tag 與 Release 是否已經存在**：`<版號>` 換成這個 run 的版號，Backend Go CD 的 tag 是 `backend-go-v<版號>`，Platform CD 是 `platform-v<版號>`。`git ls-remote` 有輸出代表 tag 已經推上去；`gh release view` 找得到會印出 Release 的內容，找不到會以錯誤結束。

     ```bash
     git ls-remote --tags origin backend-v<版號>
     gh release view backend-v<版號>
     ```

  3. **stack 目前部署的內容，是不是這個 commit 的**：
     - Python 與 Go 比對映像的 digest：stack 的映像參數記著目前使用的映像（帶 digest），和這個 run 的 `deploy` job 摘要（「Backend image」，列出標籤與 digest）寫的 digest 比對。Python 看 `prod-photo-resources` 的 `PythonImageUri`，Go 看 `prod-ai-parser` 的 `GoImageUri`；下面的指令以 Python 為例，Go 把 stack 名稱與參數名稱換掉。指令只印出 `@` 後面的 digest，不會印出帳號 ID。兩個 digest 相同，代表 stack 目前部署的就是這個 run 的 commit。

       ```bash
       aws cloudformation describe-stacks --stack-name prod-photo-resources \
         --profile naver-readonly --region ap-northeast-1 \
         --query "Stacks[0].Parameters[?ParameterKey=='PythonImageUri'].ParameterValue | [0]" --output text | sed 's/.*@//'
       ```

     - Platform CD 沒有映像，改比對模板：把 `prod-photo-storage` 與 `prod-api-gateway` 部署中的模板，和這個 run 的 commit 上對應的模板比對，兩份都沒有差異，才代表 stack 目前部署的是這個 run 的 commit。CloudFormation 保存的模板裡，中文這類非 ASCII 字元都已變成 `?`（2026-12-19 以 `naver-readonly` 查 `prod-photo-storage`、`prod-api-gateway`、`prod-photo-resources` 確認），所以比對前先把 repo 模板的非 ASCII 字元同樣換成 `?`（下面的 `perl`），不換的話每一行中文註解都會被列成差異；`diff -B` 忽略結尾空行的差異。這樣比對，2026-12-19 的正式環境和最新的 tag 沒有任何差異；有差異時先看差在哪裡再判斷。

       ```bash
       diff -B \
         <(aws cloudformation get-template --stack-name prod-photo-storage \
           --profile naver-readonly --region ap-northeast-1 --query TemplateBody --output text) \
         <(git show <這個 run 的 commit>:infra/platform/photo-storage.yaml | perl -CS -pe 's/[^\x00-\x7F]/?/g')
       diff -B \
         <(aws cloudformation get-template --stack-name prod-api-gateway \
           --profile naver-readonly --region ap-northeast-1 --query TemplateBody --output text) \
         <(git show <這個 run 的 commit>:infra/platform/api-gateway.yaml | perl -CS -pe 's/[^\x00-\x7F]/?/g')
       ```

  4. **依核對結果處理**：
     - tag 不存在，而且 stack 目前部署的就是這個 run 的 commit：可以重跑這個 run 的 release。
     - tag 已經存在：舊 run 的 `create-release` 重跑會在建立 tag 時失敗；只缺 Release 時，改照上面「tag 已存在、只缺 Release 時」的手動 `gh release create --verify-tag` 做法補建（新 run 則直接選「Re-run failed jobs」自動補建）。
     - **stack 目前部署的是別的內容（已有後續部署）**：不要重跑這個 run 的 release，否則 tag 會建在沒有部署的 commit 上。依歷史發版處理：後續部署沿用同一個版號時，改重跑那個後續 run 的 release（先對它做同樣的核對）；後續部署用的是較新的版號時，這個版號不補 tag 與 Release，和上面「步驟拒絕建立 tag 時」的「舊版號不會有 tag 與 Release」相同，不要自行補 tag。
- 同一個版號、不同 commit 的部署（例如第一次部署失敗、修正後沒有 bump 版號）會推送新標籤與新映像，不會沿用修正前的映像。
- **photo-resources 模板或它的正式參數檔的變更和程式變更一樣，要 bump 後端版號才會部署**；`infra/ai-parser.yaml` 與 `infra/params/prod-ai-parser.json` 由 Backend Go CD 部署（要 bump `apps/backend-go/VERSION`），photo-storage 與 API Gateway 的模板與它們的正式參數檔由 Platform CD 部署（要 bump `infra/platform/VERSION`；測試參數檔由 Deploy Test 與本機部署使用），它們的變更都不觸發 Backend CD，也不部署 Python 的正式 stack。沒有 bump 時 Backend CD 不會失敗，而是略過並輸出 notice，逐一註明三個路徑（`apps/backend`、`infra/photo-resources.yaml`、`infra/params/prod-photo-resources.json`）自 `backend-v<version>` tag 以來有沒有變更；看到某個路徑「有 N 個 commit 的變更」，代表它的變更還沒部署，要 bump 版號才會套用。只改測試環境參數檔或 photo-resources 模板一致性檢查（`infra/contract/shared/**` 與根套件 `infra/contract/*.go`、`go.mod`、`go.sum`）的合併，也會觸發 Backend CI 與 Backend CD，CD 只是略過（`infra/contract` 的其他子套件，例如 `platform`、`workflows`、`account`、`aiparser`，不觸發 Backend CI）；測試環境參數檔不列在 notice 裡，因為 Backend CD 不部署它們（要經 Deploy Test 或本機部署才會套用到測試環境）。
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

Backend Go CD（`backend-go-cd.yml`）接在 Backend Go CI 之後（`workflow_run`），更新正式的 `prod-ai-parser`。它和 Backend CD 呼叫同一個可重複使用的 workflow，所以 `build`、`deploy`、`release` 三個 job 的步驟與保護都一樣（見上一節：四個來源條件、`origin/main` 祖先確認、版號必須等於 `main` 宣告的版號、`deploy` 取得憑證前再比對一次、`deploy` 的 `docker` 指令白名單、`release` 保留 checkout 憑證）；兩者的差別只在傳入的設定：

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
- **更新 `prod-ai-parser` 時沿用 Anthropic secret 的 ARN**：參數檔只有 `Environment`，`deploy` 只補上 `GoImageUri`（`<repository>@<digest>`），`AnthropicSecretArn` 不傳，沿用 stack 上的現值（依據見「受保護值」）。`prod-ai-parser` 不存在時 Backend Go CD 無法建立它（缺少 `AnthropicSecretArn`），要先依「首次建立 `prod-ai-parser`」在本機建立。
- **更新失敗不發版**：CloudFormation 更新開始後失敗會自動回滾，Backend Go CD 失敗，不建立 `backend-go-v<version>` tag 與 Release。重試或提交修正之前，先依「Backend CD」的「失敗時」確認 stack 狀態（stack 名稱換成 `prod-ai-parser`，判讀與 `continue-update-rollback` 的做法都相同）。`deploy` 失敗時，「Re-run failed jobs」可以重試：同一個 commit 的映像標籤已在 ECR，沿用它的 digest（距離 `build` 完成超過 1 天時映像 artifact 已過期，改用「Re-run all jobs」，見「Backend CD」的「失敗時」）。更新成功但 `release` 失敗而沒有 tag 時，改選「Re-run all jobs」；tag 已存在、只缺 Release 時選「Re-run failed jobs」自動補建（超過 30 天才手動補建，見「Backend CD」的「失敗時」）。只有拒絕只重跑 release 的變更合併之前觸發的舊 run，才需要照「只重跑 release 之前，先核對 stack 目前部署的內容、tag 與 Release」核對：tag 是 `backend-go-v<版號>`，stack 目前部署的內容看 `prod-ai-parser` 的 `GoImageUri` 的 digest。
- **只更新 `prod-ai-parser`**：Go 映像更新不改函式 ARN，不牽動 `prod-photo-storage`、`prod-photo-resources` 與 `prod-api-gateway`；反過來，Python 發版與平台發版也不會重新部署 Go。
- **要部署（tag 不存在）時，版號必須是 `main` 目前宣告的版號**，處理方式與 Backend CD 相同（較舊版號的 run 失敗不是問題；較新版號的 run 被取消時要重跑它）；tag 已存在而略過時不比對。
- **部署內容的比對與略過時的 warning 和 Backend CD 相同**（見「Backend CD」的「失敗時」）：沿用同一個版號修正時，較舊 commit 的 run 因部署內容和 `main` 不同而失敗，由同一個版號較新的 commit 的 run 部署；版號已有 tag 時，部署內容的修正要再 bump `apps/backend-go/VERSION`。Go 的部署內容是 `prod-ai-parser` 的模板與正式參數檔，加上 `apps/backend-go` 底下除了 `*_test.go`、`testdata` 與 `*.md` 以外的檔案（Go 的 Dockerfile 以 `COPY . .` 複製整個資料夾，但測試與文件不影響建置出來的執行檔）。改 Dockerfile 的複製範圍時，要一起改 `backend-go-cd.yml` 的 `image_source_paths` 與合約測試的對照表。

### Platform CI 與 Platform CD：部署正式的 photo-storage 與 API Gateway

平台發版線負責兩個共用的基礎設施：照片 bucket（模板是 `infra/platform/photo-storage.yaml`）與 API Gateway（模板是 `infra/platform/api-gateway.yaml`）。版號放在 `infra/platform/VERSION`（純文字，第一行就是版號，第一個版本是 `1.0.0`），tag 是 `platform-v<version>`，Release 標題是「Platform v<version>」。這條線有自己的版號與 CD，所以改 bucket 的設定、API 路由、整合、CORS 或節流不必 bump 後端版號，只改 Python 或 Go 也不會重新部署平台的 stack。stack 名稱（`prod-photo-storage`、`test-photo-storage`、`prod-api-gateway`、`test-api-gateway`）與參數檔（`infra/params/prod-photo-storage.json`、`infra/params/test-photo-storage.json`、`infra/params/prod-api-gateway.json`、`infra/params/test-api-gateway.json`）都在 `infra/` 底下。照片 bucket 原本屬於 Python 的 stack，2026-12-09 搬到 photo-storage，理由見「其他設計決策」的「照片 bucket 放在平台線」。

**Platform CI**（`platform-ci.yml`）只讀取、不部署，沒有自動修正 job（`infra/contract` 的 gofmt 由 Infra CI 檢查，並在 PR 上自動修正）：

- 觸發路徑是 `push` 與 `pull_request` 共用的十一個路徑（清單見上方「workflow 一覽」的 Platform CI 一列）。
- `Platform Template Lint`：用本地 action `.github/actions/setup-cfn-lint` 安裝 cfn-lint，檢查 `infra/platform/*.yaml`（目前是 API Gateway 與 photo-storage 兩份模板）。cfn-lint 的版號只寫在 `.github/actions/setup-cfn-lint/action.yml`，Backend CI 與 Infra CI 也用同一個 action，要升級時只改那一個檔案。
- `Platform Contract Tests`：在 `infra/contract` 執行 `go test -race -count=1 . ./platform`，也就是 API Gateway 與 photo-storage 的一致性檢查（見「一致性檢查」），同時執行根套件的共用函式與它們的自測。
- 全部模板的 `cfn-lint` 與 workflow 檢查仍由 Infra CI 負責。

**Platform CD**（`platform-cd.yml`）接在 Platform CI 之後（`workflow_run`），和 Backend CD、Backend Go CD 呼叫同一個可重複使用的 workflow，所以 `build`、`deploy`、`release` 三個 job 的步驟與保護都一樣（四個來源條件、`origin/main` 祖先確認、版號必須等於 `main` 宣告的版號、`deploy` 取得憑證前再比對一次、`deploy` 的 `docker` 指令白名單、`release` 保留 checkout 憑證）。差別只在傳入的設定：

| 設定 | Platform CD |
| --- | --- |
| 版號檔 | `infra/platform/VERSION`（純文字，第一行就是版號） |
| tag 與 Release | `platform-v<version>`、標題「Platform v<version>」 |
| 映像 | 沒有：Dockerfile、建置目錄、repository 三個輸入一個都不傳，所以不建置、不載入、不推送映像（`build` job 只做輸入驗證、版號與 tag 的檢查） |
| 更新的 stack | 依序更新兩個 stack：`prod-photo-storage`（模板 `infra/platform/photo-storage.yaml`，參數檔 `infra/params/prod-photo-storage.json`）再 `prod-api-gateway`（模板 `infra/platform/api-gateway.yaml`，參數檔 `infra/params/prod-api-gateway.json`），兩個都沒有接收映像的參數；清單的順序就是更新順序，photo-storage 更新失敗時不會更新 API Gateway，也不發版；Python 與 Go 的函式 stack 不在這裡更新，各由自己的發版線負責 |
| 版號已發布（tag 已存在） | 略過，輸出 notice，不比對 `main` 的版號；`main` 宣告的版號沒有 tag 時另有 warning（見「Backend CD」） |
| Release Notes 涵蓋的路徑 | `infra/platform` 與 photo-storage、API Gateway 的正式與測試參數檔（四個），共五個路徑 |
| 略過時 notice 列出的路徑 | `infra/platform`、`infra/params/prod-photo-storage.json` 與 `infra/params/prod-api-gateway.json`，共三個路徑（不含測試環境參數檔） |
| `concurrency` group | `platform-cd`（不合格的 run 是 `platform-cd-skipped-<run_id>`），與 Backend CD、Backend Go CD 各自序列化、互不等待 |

重點：

- **版號已發布時略過，不是失敗**：Platform CI 的觸發路徑涵蓋平台模板資料夾、兩個 API Gateway 參數檔與兩個 photo-storage 參數檔，只改它們卻沒有 bump `infra/platform/VERSION` 的合併也會讓 Platform CD 跑起來。這時它不更新 stack，只輸出 notice，逐一註明自上一個 `platform-v*` tag 以來，`infra/platform`、`infra/params/prod-photo-storage.json` 與 `infra/params/prod-api-gateway.json` 各自有沒有變更，每個路徑一行。**看到某個路徑「有 N 個 commit 的變更」的 notice，代表那些變更還沒部署，要 bump `infra/platform/VERSION` 才會套用**；測試環境參數檔不列在 notice 裡，因為它由 Deploy Test 或本機部署套用，bump 平台版號也不會部署它。
- **略過說明以整個 `infra/platform` 資料夾為單位（已知限制，追蹤在 #197）**：notice 分不出是哪份模板有未發布的變更，所以只為 API Gateway bump 版號，也會把 `photo-storage.yaml` 裡還沒發布的 bucket 變更一起部署出去（背景見「其他設計決策」的「照片 bucket 放在平台線」）。bump 平台版號之前，先用 `git log <最新的 platform-v* tag>..main -- infra/platform/photo-storage.yaml infra/params/prod-photo-storage.json` 確認 bucket 有沒有未發布的變更，有的話確認那是要一起發布的。
- **只更新 `prod-photo-storage` 與 `prod-api-gateway`，而且 photo-storage 在前**：`prod-photo-resources`（Python）匯入 photo-storage 匯出的 `<環境>-PhotoBucketName`，`prod-api-gateway` 匯入 `prod-GoFunctionArn`、`prod-PackagerFunctionArn` 與 `prod-JobServiceFunctionArn`（平台 1.3.1 起不再匯入 `prod-PythonFunctionArn`），匯入不到時更新失敗並回滾（見「stack 之間的介面與建立順序」）。Python 或 Go 換映像不改變函式 ARN，不需要重新部署 API Gateway。**這兩個 stack 必須已經存在**：Platform CD 不檢查 stack 是否存在，不存在時 `deploy` 會嘗試建立；`prod-photo-storage` 不存在時建立會因 bucket 名稱重複而失敗（見「重新匯入正式資源」的「photo-storage 的匯入」）。
- **更新失敗不發版**：CloudFormation 更新開始後失敗會自動回滾，回滾完成（`UPDATE_ROLLBACK_COMPLETE`）時失敗的那個 stack 會回到更新前的狀態，Platform CD 失敗，不建立 tag 與 Release。兩個 stack 依序更新：`prod-photo-storage` 失敗時，`prod-api-gateway` 完全沒有被更新；`prod-photo-storage` 成功、`prod-api-gateway` 失敗時，bucket 的變更已經生效但沒有 tag（重跑時 photo-storage 的變更集為空）。下面的指令以 `prod-api-gateway` 為例，失敗的是 `prod-photo-storage` 時，把指令裡的 stack 名稱換成它，判讀與 `continue-update-rollback` 的做法都相同。**重試或提交修正之前，先確認 stack 狀態**：以 `naver-readonly` 執行 `AWS_PROFILE=naver-readonly aws cloudformation describe-stacks --stack-name prod-api-gateway --region ap-northeast-1 --query 'Stacks[0].StackStatus' --output text`。失敗發生在更新開始之前（例如取得憑證或建立變更集時），stack 沒有被改動，會維持原本的穩定狀態：更新過的是 `UPDATE_COMPLETE`，建立或匯入後沒更新過的是 `CREATE_COMPLETE` 或 `IMPORT_COMPLETE`；更新開始後失敗會回滾到 `UPDATE_ROLLBACK_COMPLETE`（已回到更新前的狀態）。`CREATE_COMPLETE`、`UPDATE_COMPLETE`、`UPDATE_ROLLBACK_COMPLETE`、`IMPORT_COMPLETE`、`IMPORT_ROLLBACK_COMPLETE` 都可以再更新（`ROLLBACK_COMPLETE` 是建立失敗、不能更新）；`UPDATE_ROLLBACK_IN_PROGRESS`（或其他 `_IN_PROGRESS`）要等它結束，再看一次；`UPDATE_ROLLBACK_FAILED` 代表回滾也失敗，要先以 `AWS_PROFILE=naver-readonly aws cloudformation describe-stack-events --stack-name prod-api-gateway --region ap-northeast-1` 找出失敗事件（`UPDATE_FAILED` 或 `UPDATE_ROLLBACK_FAILED`）的原因並排除，再以暫時啟用的 `naver-prod-deployer` 執行 `AWS_PROFILE=naver-prod-deployer aws cloudformation continue-update-rollback --stack-name prod-api-gateway --region ap-northeast-1 --role-arn arn:aws:iam::<帳號 ID>:role/naver-cfn-exec-prod` 繼續回滾（`--role-arn` 要用 CD 相同的 `naver-cfn-exec-prod`，之後的操作都會沿用它；不要加 `--resources-to-skip`，跳過的資源會被標成 `UPDATE_COMPLETE`，與模板不一致）。確認狀態是上面列出可以再更新的狀態之一（處理過回滾失敗的話會是 `UPDATE_ROLLBACK_COMPLETE`）且正式 API 可用之後，才依下面的處理方式重跑或提交修正。處理方式分兩種：
  - **暫時性的失敗**（例如 AWS 或 GitHub 暫時出錯，程式與設定都沒有問題）：`deploy` 失敗時，先確認狀態是上面列出可以再更新的狀態之一，再在原本的 run 頁面選「Re-run failed jobs」重跑（它使用原本的 commit 與 workflow 檔，不含之後的修正）。更新成功但 `release` 失敗而沒有 tag 時，改選「Re-run all jobs」（兩個 stack 的變更集都會為空，release 在同一次執行建立 tag 與 Release）；tag 已存在、只缺 Release 時，選「Re-run failed jobs」自動補建 Release（見「Backend CD」的「失敗時」）。只有拒絕只重跑 release 的變更合併之前觸發的舊 run，才需要照「只重跑 release 之前，先核對 stack 目前部署的內容、tag 與 Release」核對：tag 是 `platform-v<版號>`，平台沒有映像，stack 目前部署的內容改比對 `prod-photo-storage` 與 `prod-api-gateway` 部署中的模板（那一項有指令）。
  - **需要新 commit 的修正**：合併後會不會觸發 Platform CI，要看改到的檔案。改到觸發路徑內的檔案（`infra/platform/` 底下的檔案、`infra/params/prod-api-gateway.json`、`infra/params/test-api-gateway.json`、`infra/params/prod-photo-storage.json`、`infra/params/test-photo-storage.json`、`infra/contract/platform/` 底下的檔案、`infra/contract/` 根目錄的 Go 檔與 `go.mod`、`go.sum`、`.github/workflows/platform-ci.yml`）時，合併後會觸發 Platform CI，它成功後接著觸發 Platform CD，版號沒有發布過就會再部署。只改到觸發路徑以外的檔案（例如 `.github/workflows/platform-cd.yml`、`.github/workflows/deploy-component.yml`）時，合併不會觸發 Platform CI，也就不會有 Platform CD。這時要在同一個 PR bump `infra/platform/VERSION`，也就是改成一個還沒有 tag 的新版號（做法見「標準回復」），合併後由新的 Platform CI 觸發 Platform CD，部署修正後的 commit。
- **要部署（tag 不存在）時，版號必須是 `main` 目前宣告的版號**，處理方式與 Backend CD 相同（較舊版號的 run 失敗不是問題；較新版號的 run 被取消時要重跑它）；合併 bump 平台版號的 PR 之後，確認 `main` 宣告的版號有對應的 `platform-v` tag 與 Release。
- **部署內容的比對與略過時的 warning 和 Backend CD 相同**（見「Backend CD」的「失敗時」）：平台線沒有映像，不傳 `image_source_paths`，部署內容只有兩個 stack 的模板與正式參數檔（`infra/platform/photo-storage.yaml`、`infra/params/prod-photo-storage.json`、`infra/platform/api-gateway.yaml`、`infra/params/prod-api-gateway.json`）。略過時的 warning 逐行列出不同的檔案，看得出是哪份模板有未發布的變更；notice 仍以整個 `infra/platform` 資料夾為單位（見上面 #197 的已知限制）。
- **第一次由 Platform CD 部署（`1.0.0`）**：模板內容與 `backend-v2.0.2` 部署的 API Gateway 模板（模板移到 `infra/platform/` 之前的檔案）相同（只有註解不同），參數檔沒有變動，所以預期 CloudFormation 回報 `prod-api-gateway` 沒有變更，Platform CD 仍會建立 `platform-v1.0.0` 的 tag 與 Release。這份 Release Notes 內容很少但是正確：`git log` 不會跟著路徑移動之前的歷史，只列出模板搬到 `infra/platform` 之後的 commit。
- **第一次由 Platform CD 部署 photo-storage（`1.1.1`）**：`prod-photo-storage` 已在 2026-12-09 以資源匯入建立並補上 export，模板與參數檔和 `main` 相同，所以預期 CloudFormation 對 `prod-photo-storage` 與 `prod-api-gateway` 都回報沒有變更，Platform CD 仍會建立 `platform-v1.1.1` 的 tag 與 Release。

### 三條發版線的部署順序

Backend CD（Python）、Backend Go CD 與 Platform CD 各自獨立、可能同時執行，先後不定；同一個 PR 同時 bump 兩個以上的版號時，它們就是同時執行，沒有順序保證。同一次合併若同時改了「提供 export 或被讀取的一方」與「匯入或讀取它的一方」，順序錯了就會失敗，或讓正式環境短暫出錯。規則：**先發提供 export 或讀取資料的一方**。

- 例如 `prod-api-gateway` 以 `Fn::ImportValue` 匯入 `prod-ai-parser` 的 `prod-GoFunctionArn`，所以先有 `prod-ai-parser`，才能建立或更新 API 的 AI 路由；匯入的 export 一旦被匯入就不能改名或移除。
- **照片 bucket 的 export（`<環境>-PhotoBucketName`）**：平台線同時在函式線的上游（`photo-storage` 提供 bucket 名稱，只有 Python 的 `photo-resources` 匯入它）與下游（`api-gateway` 匯入函式的 ARN）。stack 之間的依賴仍是單向：`photo-storage` → `photo-resources` → `api-gateway`（Go 的 `ai-parser` 只匯入 photo-resources 的任務服務 ARN），所以規則一樣是先發提供方：
  - **新增 photo-storage 的 export，而 Python 函式線要開始匯入時，先發平台線**：合併後確認 Platform CD 成功、`platform-v<新版號>` 的 tag 與 Release 已建立（export 已存在），再發 Backend CD。順序錯了，`prod-photo-resources` 的更新會因為匯入不到 export 而失敗並回滾。
  - **移除時順序反過來**：先發 Backend CD 讓 `photo-resources` 停止匯入，確認它的 CD 成功，再發平台線移除 export（export 被匯入時不能移除或改名）。
  - **一次合併同時需要兩個方向時**（例如函式線要改匯入新的 export，同時要移除舊的），拆成「平台 → 函式線 → 平台」三個 PR：先新增新的 export，再讓函式線改匯入，最後移除舊的 export。
  - **export 的「值」要改**（換 bucket、拆成兩個 bucket）不在上面的規則內：export 被匯入時不能修改，而一個 bucket 同時只能屬於一個 stack，所以要重走 2026-12-09 搬移 bucket 時的過渡參數流程：先讓匯入方（現在只有 `photo-resources`）改用參數取得 bucket 名稱，再讓提供方放手（bucket 因刪除政策留在 AWS 上），接著把 bucket 匯入新的 stack 並補上 export，最後讓匯入方改回 `Fn::ImportValue` 並移除過渡用的參數。詳細的步驟與理由見 `openspec/changes/archive/2026-12-09-move-photo-bucket-to-storage-stack/design.md`（實際操作紀錄在同一個資料夾的 `tasks.md`）。
- **Go 經任務服務（Go 1.0.7）：Python 要先於 Go**。Go 呼叫任務服務的六個寫入操作，`prod-ai-parser` 也匯入 `prod-photo-resources` 的 `prod-JobServiceFunctionArn`，所以後端要先部署含寫入操作的 `backend-v2.3.2`（已完成），之後才能合併 Go 1.0.7。Go 的兩個 PR 之間另有順序與等待時間，見「Go 改經任務服務的部署順序（兩個 PR）」。
- **Python 與 Go 的路由都照這條規則**：路由、整合與 CORS 屬於平台線，處理請求的程式屬於 Python 線或 Go 線。API Gateway 拆成平台線之前，Backend CD 在同一個 run 先更新 `prod-photo-resources`、再更新 `prod-api-gateway`，新增 Python 路由時程式一定先上線；現在不再有這個自動保證：對既有函式新增路由、改整合屬性（payload 格式、逾時）或 CORS 標頭時，匯入的函式 ARN 沒有變，CloudFormation 不會失敗，路由可能比程式先上線（Platform CD 不建置映像，通常會比 Backend CD 先跑完，這是推論，沒有量測）。
  - **新增 Python 路由的做法**：先以一個 PR 加上 handler，並 bump 後端版號（在 `apps/backend` 執行 `uv version --bump minor`，同時更新 `pyproject.toml` 與 `uv.lock`）；合併後確認 Backend CD 成功、`backend-v<新版號>` 的 tag 與 Release 已建立（新程式已經上線）。再以另一個 PR 在 `infra/platform/api-gateway.yaml` 加上路由、整合與呼叫權限，並 bump `infra/platform/VERSION`；合併後確認 Platform CD 成功、`platform-v<新版號>` 的 tag 已建立。Go 的路由一樣，只是第一個 PR bump 的是 `apps/backend-go/VERSION`，確認的是 Backend Go CD。任務服務與打包服務的路由還多一道檢查：模板的路由鍵必須已經在後端的 `_ROUTES` 裡，所以平台 PR 先合併會被合約測試（`route_tables_test.go`）擋下。移除這類路由時，先以平台 PR 拿掉路由並 bump `infra/platform/VERSION`，合併後確認 Platform CD 成功、`platform-v<新版號>` 的 tag 已建立，再以後端 PR 移除對照表的鍵；後端 PR 先合併會被 `test_route_table_template.py` 擋下。兩個比對測試只檢查 main 上的檔案，擋得住合併順序，擋不住部署順序：平台 PR 沒有 bump 版號、或 Platform CD 失敗時，正式環境的 API Gateway 仍有這條路由，這時合併後端 PR，這條路由的每個請求都會回 404「未知的路徑」（只看得到 `http_route_unknown` 紀錄），所以要自己確認平台已部署。
  - **順序錯了的後果**：新增路由時，路由比程式先上線，只是短暫由舊程式回 404；改整合屬性而且需要程式配合時，順序錯的那段時間正式路由會出錯，所以後者更要照順序。**但打包與任務服務的三條新路由（見「API 路由一覽」）不是回 404**：它們接到的是打包服務與任務服務函式，舊程式會把 HTTP 事件當成無法辨識的內部請求，回 `{"ok": false, "error": {"code": "bad_request", ...}}` 這種不含 `statusCode` 的物件。API Gateway 會把它當成 HTTP 200 的內容送出，錯誤監控也看不到。所以後端 2.3.0 一定要先部署成功，才能部署平台 1.3.0。
- **打包與任務的三條新路由（平台 1.3.0）：photo-resources 要先於 API Gateway**。`prod-api-gateway` 匯入的 `prod-PackagerFunctionArn` 與 `prod-JobServiceFunctionArn` 由 `prod-photo-resources` 提供，而這三條路由接到的程式要後端 2.3.0 才能正確回應。所以分兩個 PR、依序上線：先合併後端 2.3.0（`apps/backend` 的 minor 升版），確認 Backend CD 成功、`backend-v2.3.0` 的 tag 與 Release 已建立；之後才合併平台 1.3.0（在 `infra/platform/api-gateway.yaml` 加上三條路由、整合與呼叫權限，並把 `infra/platform/VERSION` 升到 1.3.0），再確認 Platform CD 成功、`platform-v1.3.0` 的 tag 與 Release 已建立。**回復的順序是 Web、平台、後端**：Web 1.9.0 起呼叫這三條新路由（查詢任務、送出打包、查詢打包），所以要把平台回復到 1.3.0 之前，必須先把 Web 回復成舊 action 的寫法（revert 加 bump Web 的版號，由 Web CD 部署），確認 Web 已部署後才回復平台，再回復後端；先回復平台的話，三條路由會消失，Web 的查詢與打包都會得到 API Gateway 的 404。回復後端時，若平台路由已經上線，要先回復平台，否則三條新路由會打到舊程式（見「回復的下限」）。後端 3.0.0（change `04-forward-photo-submissions-to-job-service`）部署之後，這裡「先把 Web 回復成舊 action 的寫法」的做法不能用：Web 不能回到 `web-v1.9.0` 之前，因為 3.0.0 起 `POST /api/photos` 不再接受 action（見「回復的下限」的 Web 與 Python 兩列）。
- **API Gateway 改接任務服務（平台 1.3.1）：後端 3.0.0 要先於平台**。平台 1.3.1 讓 API Gateway 直接把 `POST /api/photos` 交給任務服務，所以正式環境要先是後端 3.0.0 以後的映像（合併當時正式是 `backend-v3.0.1`）：任務服務收到帶 `action` 的請求才會回 400「這次送出的內容無法處理，請重新整理頁面後再試一次。」。若平台比後端 3.0.0 先上線，拿掉 `action` 的時間點就變成這個平台 patch，不是後端的 major。這次改的是已經存在的路由整合，匯出名稱沒有變，所以不是 export 順序的問題；前提與確認方式見「API Gateway 改接任務服務的部署」。
- **刪除照片函式轉送與路由、收回權限（後端 3.0.2）：平台 1.3.1 要先於後端 3.0.2**。後端 3.0.2 移除輸出 `PythonFunctionArn`，而 `prod-api-gateway` 在平台 1.3.1 之前匯入它，CloudFormation 不允許移除仍被匯入的匯出。所以正式環境要先部署平台 1.3.1（API Gateway 不再匯入它），合併前確認 `prod-PythonFunctionArn` 沒有匯入方（做法見下面的步驟），才合併後端 3.0.2；順序錯了，`prod-photo-resources` 的更新會失敗並回滾，不會留下一半的狀態。這是「移除時順序反過來」那一條規則的例子：先讓匯入方停止匯入，再移除匯出。步驟見「刪除照片函式轉送與路由、收回權限的部署」。
- 三條線各自序列化、互不等待，所以函式的 stack 與平台的 stack（photo-storage、API Gateway）可以同時更新：換映像不改變函式 ARN，也不改變 bucket 名稱；export 名稱由兩邊各自的測試與 `platform` 的對照測試固定；新增 export 時順序錯了，CloudFormation 會直接失敗，不會改到現有資源。
- S3 任務文件的格式改版時，先發讀取的一方（讓它同時看得懂新舊格式），再發寫入的一方。
- 做法：把變更拆成兩個 PR，先合併提供方、確認它的 CD 成功（tag 與 Release 已建立），再合併匯入方；只有「順序錯了也不會出事」的變更，才可以在同一個 PR 同時 bump 兩邊的版號。
- 已經因順序失敗時：更新已開始的 stack 會自動回滾；先依「Backend CD」的「失敗時」確認 stack 狀態可以再更新（見那裡的判讀；回滾也失敗時照那裡的步驟處理），等提供方部署完成後，再在失敗的 run 選「Re-run failed jobs」（失敗的是 Backend CD 或 Backend Go CD，而且距離 `build` 完成超過 1 天時，改用「Re-run all jobs」，見「Backend CD」的「失敗時」）。
- 目前只以這條規則處理，沒有自動化；出現一次因順序造成的失敗（或正式路由因順序錯誤而出錯）之後，再考慮自動化。

### 打包服務拆分的部署順序（三個 PR）

打包原本由 Python 照片函式自己處理。change `split-packaging-service` 把打包的入口邏輯與打包 worker 拆到同一個 stack 的打包服務函式（`<stack 名稱>-python-packager`），照片函式的 `package` 與 `package_status` 改成同步呼叫它。這件事分成三個 PR，**必須依序合併與部署**，不能併成一個，也不能調換順序：

- Deploy Test 的模板一律取自 `main`，打包服務的模板要先進 `main`，第二個 PR 才能在測試環境演練；第一個 PR 的映像還沒有打包服務的入口，所以第一個 PR 不升版號、不部署。
- 照片函式一邊改成轉呼叫、一邊收回打包權限的話，CloudFormation 會先更新政策、後更新函式程式碼，中間正在處理的打包會失敗；部署當下已排入佇列、送到照片函式的打包 worker 事件也會被忽略，打包就一直停在 `processing`。所以照片函式要等第三個 PR 才交出權限。

1. **第一個 PR（已完成，不升後端版號）**：
   - 內容：正式執行角色放行 `prod-photo-resources-*`（帳戶基礎模板，見「部署帳戶基礎 stack」最後一點）；photo-resources 模板加入打包服務函式、角色、日誌群組與輸出 `PackagerFunctionArn`，照片函式多了環境變數 `PACKAGER_FUNCTION_NAME` 與呼叫打包服務的權限。
   - 不升版號：Backend CD 只會略過，並在 notice 列出模板尚未部署。
   - 帳戶基礎 stack 要在合併前由本機部署；沒有的話，之後任何升後端版號的部署，都會因為正式執行角色沒有 `prod-photo-resources-*` 的權限而失敗。
   - 測試環境：合併前先 `gh workflow disable deploy-test.yml` 暫停 Deploy Test，本機以分支上的模板演練；合併後 `gh workflow enable deploy-test.yml` 恢復，再以 Deploy Test 部署 `main`。
   - 代價：第一個 PR 合併後到第二個 PR 部署前，`main` 的模板比正式環境多一支打包服務。這段期間若有其他 PR 升了後端版號，Backend CD 會一併建立這支打包服務，但它的映像還沒有打包服務的入口，照片函式也還不會呼叫它，所以只是閒置。
2. **第二個 PR（已完成，後端 2.1.1，2026-12-11 15:06:20 台北時間正式部署）**：照片函式的 `package` 與 `package_status` 改成同步呼叫打包服務，打包的入口邏輯與打包 worker 都在打包服務執行。當時照片函式仍保留 `packages/*` 權限、`IMAGE_HOSTS` 與打包 worker 的註冊（`WORKER_TYPES` 仍含 `package`），用來處理部署當下已排入佇列、送到照片函式的打包 worker 事件。
   - 合併前：
     1. 讀取帳戶過去 14 天 `AWS/Lambda` 的 `ConcurrentExecutions`（最大值）與 `Throttles`（總和）。最大並行數不超過 6、而且沒有任何節流，才照原計畫維持上限 10；任一條件不成立就暫停，由擁有者決定是否申請調高上限。原因：轉呼叫期間，照片函式等待打包服務時同時佔 2 個名額，打包 worker 照舊佔 1 個。
     2. 以 Deploy Test 部署這個 PR 的分支演練（模板沒有改，不必暫停 Deploy Test）：對測試 API 打包一般任務與 AI 任務（新建、快取命中、`package_status` 到完成），並試四種拒絕情況（照片選擇格式錯誤、任務不存在、任務尚未完成、AI 任務資料格式錯誤）。確認打包 worker 的紀錄在 `/aws/lambda/test-photo-resources-python-packager`，照片函式的日誌群組沒有打包 worker 的紀錄。記下閒置後第一個 `package` 請求的耗時：超過 15 秒就停下來，重新決定照片函式同步呼叫的 25 秒讀取逾時（它必須短於 API Gateway 的 30 秒整合逾時）。
     3. 預覽正式 stack 的變更清單（做法見下方）。
   - 合併後：Backend CD 建立正式的打包服務並更新照片函式。確認 export `prod-PackagerFunctionArn` 存在，對正式 API 各打包並下載一次一般任務與 AI 任務，打包 worker 的紀錄在打包服務的日誌群組。**記下 Backend CD 的 `deploy` job 完成的時間**，第三個 PR 的 6 小時從這一刻起算（這次是 2026-12-11 15:06:20 台北時間）。
3. **第三個 PR（已完成，後端 2.1.2，2026-12-11 16:09:22 台北時間正式部署）**：照片函式交出 `packages/*` 權限（Python 受管政策移除 `S3PackageStorage`，測試環境另外移除 `S3PackageUploadAbort`）與 `IMAGE_HOSTS`，`app.py` 不再匯入 `packager.worker`，`WORKER_TYPES` 只剩 `{"photos"}`；之後照片函式收到 `package` 的 worker 事件會直接忽略（不寫 S3、不呼叫函式、不拋錯），邊界測試也看守照片函式的匯入鏈不含 `packager.worker` 與 `packager.service`。
   - **原計畫要距第二個 PR 的正式部署至少 6 小時才合併**。原因：當時 photo-resources 模板沒有設定 `EventInvokeConfig`（後端 3.1.3 起已明確設定，見「非同步呼叫設定的部署」），Lambda 預設把非同步事件保留最長 6 小時；第二個 PR 部署前已排給照片函式的打包 worker 事件，要在照片函式還有權限與打包 worker 的時候處理完。太早合併的話，這些事件會被忽略，對應的打包就一直停在 `processing`。
   - 實際執行：擁有者決定提早合併，16:03:39 合併（距第二個 PR 的部署 57 分 19 秒），Backend CD 於 16:09:22 部署完成。部署當下還可能留在佇列裡的，只有第三個 PR 部署前 6 小時內（10:09:22 起）、第二個 PR 部署前（15:06:20 止）排給照片函式的打包 worker 事件。每個這種事件都對應一份建立時就是 `processing` 的打包文件，所以檢查這段時間建立的打包文件就夠了。合併後檢查的是 UTC 當天（台北時間 08:00 起）寫入的打包文件，涵蓋這段時間，全部是 `completed`，沒有打包停在 `processing`。
   - 日後交出 worker 的變更若沒等滿事件的最長保留時間就合併，照同樣的方法確認。最長保留時間看交出 worker 的那支函式：後端 3.1.3 起照片函式、任務服務函式與 Go 函式是 480 秒，打包服務函式是 180 秒（見「非同步呼叫設定的部署」）；這次的 6 小時是當時 Lambda 的預設。列出 `created_at`（打包文件的建立時間，UTC 的 Unix 秒數）介於「這次部署完成時間減最長保留時間」與「上一次部署完成時間」之間的打包文件，確認沒有一份停在 `processing`。範圍要用時間算，不要用日期算：往前推可能跨過午夜。交出 worker 的函式忽略事件時會印出 `worker_event_ignored`（後端 2.1.3 起），可以在它的日誌群組以 Logs Insights 查 `event = "worker_event_ignored"`，和檢查打包文件互相印證。
   - 合併前（這個 PR 改了模板，Deploy Test 又固定取 `main` 的模板，所以要先暫停 Deploy Test，本機用分支模板演練）：
     1. 以 Deploy Test 部署這個 PR 的分支，建置並推送它的映像（這時模板仍取自 `main`）。
     2. `gh workflow disable deploy-test.yml` 暫停 Deploy Test。
     3. 以 `naver-test-deployer` 在本機用分支上的 `infra/photo-resources.yaml` 更新 `test-photo-resources`，`PythonImageUri` 沿用剛部署的值（做法見「本機部署測試環境」）。
     4. 重跑第二個 PR 的打包情境，結果要相同；並確認測試環境照片函式的角色政策沒有 `packages/` 的動作、函式沒有 `IMAGE_HOSTS`。
     5. 預覽正式 stack 的變更清單（做法見下方）。
   - 合併後：Backend CD 更新正式環境；`gh workflow enable deploy-test.yml` 恢復 Deploy Test，再以 Deploy Test 部署 `main`。確認兩個環境都能打包並下載一般任務與 AI 任務，正式照片函式的角色政策沒有 `packages/` 的動作。

**預覽正式 stack 的變更清單**（第二與第三個 PR 合併前各做一次）：模板要確定「只改了預期的資源」才合併。**預覽的內容必須是 CI 已通過的那個 commit，不是工作目錄裡的檔案**：工作目錄可能有還沒提交、還沒通過 CI 的改動，預覽出來的清單就和之後合併、部署的內容對不上。做法：

1. 先確認這個 PR 的 CI 全部通過，而且通過的就是目前的 head commit（`gh pr checks <PR 編號>`）；PR 又推了新的 commit，就等新的 CI 通過再預覽。PR 分支還要已包含最新的 `main`（指令區塊以 `git merge-base --is-ancestor` 檢查，沒有就停下來）：`pull_request` 觸發的 CI 測的是 PR 合併進 `main` 的結果，分支已包含 `main` 時，head commit 的內容就等於那個合併結果；沒有的話，先把 `main` 合併進 PR 分支（或 rebase），等 CI 重跑通過再預覽。預覽之後、合併之前 `main` 又合併了別的 PR 時，重做一次。
2. 在 repo 根目錄，以那個 head commit 建立**乾淨的 worktree**（`git worktree add --detach`）：只含已經提交的內容，不建立也不移動任何分支，用完就移除。commit 還不在本機時，先 `git fetch origin`。
3. 在 worktree 裡取模板與參數檔（下面的指令用 `$PREVIEW_DIR` 指向它），並以 `git rev-parse HEAD` 印出實際預覽的完整 commit，記進 PR 說明或這個 change 的 `tasks.md`，之後才對得上「預覽的是哪一版」。
4. 經擁有者同意後暫時啟用 `naver-prod-deployer`（見「本機操作身分」），用那個 commit 的模板、正式參數檔、正式執行角色，以及正式函式目前使用的映像，對 `prod-photo-resources` 建立一份**不執行**的變更集。逐項向擁有者說明後刪除，再合併，最後停用 `naver-prod-deployer`。

指令區塊把 worktree 與暫存目錄都放在 `mktemp -d` 的目錄裡，`trap` 在成功或失敗時都會先移除 worktree、再刪掉整個暫存目錄：

```bash
export AWS_PROFILE=naver-prod-deployer
export AWS_REGION=ap-northeast-1

# 這個 PR 的 head commit（完整 SHA）；先確認它的 CI 已經通過
PREVIEW_COMMIT="$(gh pr view <PR 編號> --json headRefOid --jq .headRefOid)"

(
  set -euo pipefail
  WORK_DIR="$(mktemp -d)"
  PREVIEW_DIR="$WORK_DIR/preview"
  trap 'git worktree remove --force "$PREVIEW_DIR" 2>/dev/null || true; rm -rf "$WORK_DIR"; git worktree prune' EXIT

  # PR 分支必須已包含最新的 main：CI 測的是「PR 合併進 main 的結果」，head 少了 main 後來的變更時，預覽的模板就和合併後部署的內容不同
  git fetch --quiet origin
  # 先確認本機有這個 commit：不在本機時 merge-base 也會失敗，訊息會誤報成「沒有包含 main」
  git cat-file -e "${PREVIEW_COMMIT:?請先設定 PREVIEW_COMMIT}^{commit}" 2>/dev/null \
    || { echo "本機沒有 commit $PREVIEW_COMMIT：fork 的 PR 先執行 git fetch origin pull/<PR 編號>/head" >&2; exit 1; }
  git merge-base --is-ancestor origin/main "$PREVIEW_COMMIT" \
    || { echo "PR 分支還沒包含最新的 main：先把 main 合併進 PR 分支（或 rebase），等 CI 重跑通過再預覽" >&2; exit 1; }

  # 以 commit 建立乾淨的 worktree（--detach：不建立也不移動分支），不會用到工作目錄裡還沒提交或還沒通過 CI 的改動
  git worktree add --detach "$PREVIEW_DIR" "$PREVIEW_COMMIT"
  # 記下實際預覽的 commit
  echo "預覽的 commit：$(git -C "$PREVIEW_DIR" rev-parse HEAD)"

  AWS_ACCOUNT_ID="$(aws sts get-caller-identity --query Account --output text)"
  PROD_EXEC_ROLE_ARN="arn:aws:iam::${AWS_ACCOUNT_ID}:role/naver-cfn-exec-prod"

  # 正式函式目前使用的映像（stack 參數 PythonImageUri，帶 digest），沿用它才不會把映像更新也混進變更清單
  CURRENT_IMAGE_URI="$(aws cloudformation describe-stacks --stack-name prod-photo-resources \
    --query "Stacks[0].Parameters[?ParameterKey=='PythonImageUri'].ParameterValue | [0]" --output text)"

  jq --arg image "$CURRENT_IMAGE_URI" \
    '. + [{ParameterKey: "PythonImageUri", ParameterValue: $image}]' \
    "$PREVIEW_DIR/infra/params/prod-photo-resources.json" > "$WORK_DIR/photo-resources.params.json"

  # 只建立變更集，不執行（--no-execute-changeset）
  aws cloudformation deploy --stack-name prod-photo-resources \
    --template-file "$PREVIEW_DIR/infra/photo-resources.yaml" \
    --parameter-overrides "file://$WORK_DIR/photo-resources.params.json" \
    --capabilities CAPABILITY_NAMED_IAM --role-arn "$PROD_EXEC_ROLE_ARN" \
    --no-execute-changeset
)

# 逐項檢視（輸出會顯示變更集的 ARN）；說明完畢後刪除
aws cloudformation describe-change-set --change-set-name <變更集 ARN> \
  --query 'Changes[].ResourceChange.[Action,LogicalResourceId,ResourceType,Replacement]' --output table
aws cloudformation delete-change-set --change-set-name <變更集 ARN>
```

- **第二個 PR 預期**：新增打包服務的函式、角色與日誌群組；修改照片函式（多了 `PACKAGER_FUNCTION_NAME`）與 Python 受管政策（多了呼叫打包服務的權限）；沒有任何資源被替換（`Replacement` 欄不是 `True`，也不是 `Conditional`）。第一個 PR 合併後若已有其他 PR 升了後端版號，打包服務那時就已經建立，這時不會再有新增項目。
- **第三個 PR 預期**：只修改照片函式（移除 `IMAGE_HOSTS`）與 Python 受管政策（移除 `S3PackageStorage`，測試環境另外移除 `S3PackageUploadAbort`，也就是 `packages/*` 的權限）；沒有替換。
- 清單出現預期以外的項目、或有任何替換時，不要合併，先找出原因。

**回復方式**：

- 第二個 PR 部署後出問題：revert 第二個 PR，並依「標準回復」bump 版號部署。照片函式恢復自己處理打包（它仍有 `packages/*` 權限與打包 worker），打包服務留著閒置。部署當下排在打包服務的打包 worker 事件會失敗（revert 後的映像沒有 `packager_app`，這些事件以匯入錯誤結束），那幾個打包停在 `processing`，使用者重新打包即可。
- 第三個 PR 部署之後：要先 revert 第三個 PR，再 revert 第二個 PR。順序顛倒的話，照片函式會在沒有 `packages/*` 權限的情況下自己打包。
- 緊急回復（取舊 tag 的模板，或目前的模板搭配舊映像）的下限不同，見「回復的下限」與「緊急回復（Python）」。

### 任務服務拆分的部署順序（兩個 PR）

打包服務原本自己讀 `jobs/` 的任務文件，讀到逾期的處理中任務時還會自己改寫成 `failed`，所以它的角色原本保有 `jobs/*` 的讀寫（打包服務拆分時留下的暫時權限）。change `split-job-service` 新增任務服務函式（`<stack 名稱>-python-jobs`）擁有 `jobs/` 的讀取與逾期收斂，先提供 `get` 與 `get_packageable` 兩個讀取類的內部操作；打包服務改成經它確認任務能不能打包，再收回打包服務角色對 `jobs/*` 的全部權限。這件事分成兩個 PR（兩個都已完成），**必須依序合併與部署**，不能併成一個，也不能調換順序：

- 同一次 stack 更新裡，函式的程式與角色的權限不保證同時生效；部署當下正在執行的打包服務呼叫還是舊程式，會直接讀 `jobs/`。所以打包服務角色要等第二個 PR 才收回 `jobs/*`，舊程式在收回權限前就已經停止。
- 不必像打包服務拆分的第三個 PR 等 6 小時：Lambda 處理排隊中的非同步事件時，執行的是函式當下的程式，所以第一個 PR 部署後，排隊中的打包 worker 事件都由新程式（經任務服務）處理。
- 範圍外：照片函式仍直接讀寫 `jobs/`（建立任務、擷取 worker、狀態查詢）；寫入類操作、任務服務的 API 路由（匯出的 `<環境>-JobServiceFunctionArn` 就是為它預留的）與 Go 改用任務服務，都在後續的 change（API 路由已在平台 1.3.0 上線，Go 改用任務服務見「Go 改經任務服務的部署順序（兩個 PR）」）。
- 後續的 change `01-add-job-service-write-operations` 另外新增六個寫入操作（`create`、`confirm_dispatch`、`reject_dispatch`、`claim`、`complete`、`fail`），只換映像、模板不變（任務服務角色本來就有 `jobs/*` 的讀寫）；它們的呼叫者是 Go 函式：change `02-switch-go-to-job-service` 讓 Go 1.0.7 起經它們存取任務（見「Go 改經任務服務的部署順序（兩個 PR）」）。
- 再後續的 change `02-accept-regular-jobs-in-job-service`（後端 2.4.1）讓任務服務能接收一般任務、派送擷取 worker，**模板有變動**（角色多了 `LambdaExtractionInvoke`、函式多了 `EXTRACTION_FUNCTION_NAME`），見「任務服務接收一般任務的部署」。

1. **第一個 PR（已完成，後端 2.2.2，2026-12-15 正式部署）**：
   - 內容：photo-resources 模板新增 `JobServiceLogGroup`、`JobServiceRole`、`JobServiceFunction` 與輸出 `JobServiceFunctionArn`（匯出 `<環境>-JobServiceFunctionArn`）；打包服務函式多了環境變數 `JOB_SERVICE_FUNCTION_NAME`，`PackagerRole` 多了呼叫任務服務的權限（Sid `LambdaJobServiceInvoke`）；打包程式改經任務服務讀任務。當時 `PackagerRole` 的 `S3JobStorage` 暫時保留，由第二個 PR 收回。
   - 帳戶基礎 stack 不必先部署：正式執行角色已經放行 `prod-photo-resources-*`（見「部署帳戶基礎 stack」最後一點），新函式、角色與日誌群組的名稱都在這個前綴之下。
   - 合併前（這個 PR 改了模板，Deploy Test 又固定取 `main` 的模板，所以要先暫停 Deploy Test，本機用分支模板演練）：
     1. 以 Deploy Test 部署這個 PR 的分支，建置並推送它的映像（這時模板仍取自 `main`）。
     2. `gh workflow disable deploy-test.yml` 暫停 Deploy Test。
     3. 以 `naver-test-deployer` 在本機用分支上的 `infra/photo-resources.yaml` 與 `infra/params/test-photo-resources.json` 建立變更清單，說明後執行；`PythonImageUri` 沿用剛部署的值（做法見「本機部署測試環境」）。
     4. 對測試 API 跑打包情境：一般任務打包全部、`[0, 2]`、快取命中；AI 任務打包全部；`invalid`、`not_found`、`not_ready`。記下任務服務函式的設定（入口、記憶體、逾時、環境變數、日誌群組）、打包服務的 `JOB_SERVICE_FUNCTION_NAME`、每個情境的 HTTP 狀態與耗時、ZIP 內容，以及任務服務的 `Init Duration`、`Duration`、`Max Memory Used`，並確認任務服務與打包服務兩個日誌群組的呼叫次數，以及打包服務沒有錯誤。任務服務的 `Init Duration` 超過 3 秒時，記錄並另開 issue 評估精簡映像，不阻擋這個 PR。
     5. 閒置 15 分鐘後再打包一次：閒置後第一個 `package` 請求可能要等打包服務與任務服務兩次冷啟動，超過 15 秒就停下來重新評估。
     6. 預覽正式 stack 的變更清單（做法見下方）。
   - 合併後：Backend CD 部署正式環境並建立 `backend-v2.2.2`；`gh workflow enable deploy-test.yml` 恢復 Deploy Test，再以 Deploy Test 部署 `main`。用 `naver-readonly` 確認正式任務服務函式（`prod-photo-resources-python-jobs`）的設定與打包服務的 `JOB_SERVICE_FUNCTION_NAME`；對正式 API 打包一篇已完成的一般任務（202 → `completed`，ZIP 可下載）；並以 Logs Insights 確認部署後到確認時為止，任務服務日誌群組看得到對應的呼叫，打包服務日誌群組沒有錯誤或 `Task timed out`。**第一個 PR 正式部署並確認之後，才能合併第二個 PR。**
2. **第二個 PR（已完成，後端 2.2.3，2026-12-15 正式部署）**：移除 `PackagerRole` 的 `S3JobStorage` 與相關的暫時註解，從此打包服務角色沒有任何 `jobs/*` 的動作（photo-resources 模板裡，`jobs/*` 只剩照片函式的受管政策與任務服務的角色有）；合約測試 `TestPackagerRoleS3Access` 斷言打包服務角色沒有任何 `jobs/*` 動作。
   - 合併前：做法同第一個 PR（Deploy Test 部署分支、暫停 Deploy Test、以 `naver-test-deployer` 用分支模板更新 `test-photo-resources`），再重跑第一個 PR 的打包情境。變更清單只應修改 `PackagerRole`；更新後打包服務角色的內嵌政策沒有 `jobs/` 的資源；打包情境的結果與第一個 PR 相同、打包 log 照常寫進 `packages/`，打包服務日誌群組沒有 `AccessDenied`。接著預覽正式 stack 的變更清單（做法見下方）。
   - 合併後：Backend CD 部署正式環境並建立 `backend-v2.2.3`；恢復 Deploy Test 並部署 `main`。用 `naver-readonly` 確認打包服務角色的政策沒有 `jobs/` 的資源；對正式 API 打包一次成功；並以 Logs Insights 確認部署後到確認時為止，打包服務日誌群組查不到 `AccessDenied`、`package_log_not_saved` 與 `worker_event_ignored`。

**預覽正式 stack 的變更清單**（兩個 PR 合併前各做一次）：做法與「打包服務拆分的部署順序（三個 PR）」相同，包含以 CI 已通過、已包含最新 `main` 的 head commit 建立乾淨的 worktree（`git worktree add --detach`）、記錄 `git rev-parse HEAD`，前置確認與理由見那一節。經擁有者同意後暫時啟用 `naver-prod-deployer`（見「本機操作身分」），在那個 worktree 裡，用該 commit 的模板、正式參數檔、正式執行角色，以及正式函式目前使用的映像，對 `prod-photo-resources` 建立一份**不執行**的變更集。逐項向擁有者說明後刪除，再停用 `naver-prod-deployer` 並確認金鑰狀態是 `Inactive`，最後才合併：

```bash
export AWS_PROFILE=naver-prod-deployer
export AWS_REGION=ap-northeast-1

# 這個 PR 的 head commit（完整 SHA）；先確認它的 CI 已經通過
PREVIEW_COMMIT="$(gh pr view <PR 編號> --json headRefOid --jq .headRefOid)"

(
  set -euo pipefail
  WORK_DIR="$(mktemp -d)"
  PREVIEW_DIR="$WORK_DIR/preview"
  trap 'git worktree remove --force "$PREVIEW_DIR" 2>/dev/null || true; rm -rf "$WORK_DIR"; git worktree prune' EXIT

  # PR 分支必須已包含最新的 main：CI 測的是「PR 合併進 main 的結果」，head 少了 main 後來的變更時，預覽的模板就和合併後部署的內容不同
  git fetch --quiet origin
  # 先確認本機有這個 commit：不在本機時 merge-base 也會失敗，訊息會誤報成「沒有包含 main」
  git cat-file -e "${PREVIEW_COMMIT:?請先設定 PREVIEW_COMMIT}^{commit}" 2>/dev/null \
    || { echo "本機沒有 commit $PREVIEW_COMMIT：fork 的 PR 先執行 git fetch origin pull/<PR 編號>/head" >&2; exit 1; }
  git merge-base --is-ancestor origin/main "$PREVIEW_COMMIT" \
    || { echo "PR 分支還沒包含最新的 main：先把 main 合併進 PR 分支（或 rebase），等 CI 重跑通過再預覽" >&2; exit 1; }

  # 以 commit 建立乾淨的 worktree（--detach：不建立也不移動分支），不會用到工作目錄裡還沒提交或還沒通過 CI 的改動
  git worktree add --detach "$PREVIEW_DIR" "$PREVIEW_COMMIT"
  # 記下實際預覽的 commit
  echo "預覽的 commit：$(git -C "$PREVIEW_DIR" rev-parse HEAD)"

  AWS_ACCOUNT_ID="$(aws sts get-caller-identity --query Account --output text)"
  PROD_EXEC_ROLE_ARN="arn:aws:iam::${AWS_ACCOUNT_ID}:role/naver-cfn-exec-prod"

  # 正式函式目前使用的映像（stack 參數 PythonImageUri，帶 digest），沿用它才不會把映像更新也混進變更清單
  CURRENT_IMAGE_URI="$(aws cloudformation describe-stacks --stack-name prod-photo-resources \
    --query "Stacks[0].Parameters[?ParameterKey=='PythonImageUri'].ParameterValue | [0]" --output text)"

  jq --arg image "$CURRENT_IMAGE_URI" \
    '. + [{ParameterKey: "PythonImageUri", ParameterValue: $image}]' \
    "$PREVIEW_DIR/infra/params/prod-photo-resources.json" > "$WORK_DIR/photo-resources.params.json"

  # 只建立變更集，不執行（--no-execute-changeset）
  aws cloudformation deploy --stack-name prod-photo-resources \
    --template-file "$PREVIEW_DIR/infra/photo-resources.yaml" \
    --parameter-overrides "file://$WORK_DIR/photo-resources.params.json" \
    --capabilities CAPABILITY_NAMED_IAM --role-arn "$PROD_EXEC_ROLE_ARN" \
    --no-execute-changeset
)

# 逐項檢視（輸出會顯示變更集的 ARN）；說明完畢後刪除
aws cloudformation describe-change-set --change-set-name <變更集 ARN> \
  --query 'Changes[].ResourceChange.[Action,LogicalResourceId,ResourceType,Replacement]' --output table
aws cloudformation delete-change-set --change-set-name <變更集 ARN>
```

- **第一個 PR 預期**：新增 `JobServiceLogGroup`、`JobServiceRole`、`JobServiceFunction`；修改 `PackagerFunction`（多了 `JOB_SERVICE_FUNCTION_NAME`）與 `PackagerRole`（多了呼叫任務服務的權限）；沒有任何資源被替換（`Replacement` 欄不是 `True`，也不是 `Conditional`）。
- **第二個 PR 預期**：只修改 `PackagerRole`（移除 `S3JobStorage`，也就是 `jobs/*` 的權限）；沒有替換。刪除變更集後，stack 沒有其他變更集。
- 清單出現預期以外的項目、或有任何替換時，不要合併，先找出原因。

**回復方式**：

- 第二個 PR 部署後出問題：revert 第二個 PR，並依「標準回復」bump 版號部署，打包服務角色拿回 `jobs/*`；任務服務與打包服務的程式不變。
- 第一個 PR 部署後出問題：**要先 revert 第二個 PR（如果已經合併），再 revert 第一個 PR，順序不能反**，每次都依「標準回復」bump 版號部署。第一個 PR 被 revert 時，打包服務回到舊程式、直接讀 `jobs/`，需要第二個 PR 收回的 `jobs/*` 權限；順序顛倒的話，打包會在沒有 `jobs/*` 權限的情況下自己讀任務而失敗。
- **revert 第一個 PR 之後，任務服務的資源會留在帳戶裡**：模板不再定義任務服務的函式、角色與日誌群組（`JobServiceFunction`、`JobServiceRole`、`JobServiceLogGroup`），它們會從 stack 移除，但因為 `DeletionPolicy` 是 `RetainExceptOnCreate`（`UpdateReplacePolicy` 是 `Retain`），資源本身仍在帳戶裡：函式 `<stack 名稱>-python-jobs`、角色 `<stack 名稱>-python-jobs-role`（內嵌政策 `<stack 名稱>-python-jobs-policy`）與日誌群組 `/aws/lambda/<stack 名稱>-python-jobs`。**之後要再部署第一個 PR，先手動刪除這三個資源**，否則建立同名資源會失敗。刪除由帳戶擁有者以管理身分執行，先確認每一項的名稱都屬於要清掉的那個 stack（正式是 `prod-photo-resources-python-jobs` 開頭的三項）：

  ```bash
  aws lambda delete-function --function-name <stack 名稱>-python-jobs
  # 角色要先刪除內嵌政策才能刪除
  aws iam delete-role-policy --role-name <stack 名稱>-python-jobs-role --policy-name <stack 名稱>-python-jobs-policy
  aws iam delete-role --role-name <stack 名稱>-python-jobs-role
  aws logs delete-log-group --log-group-name /aws/lambda/<stack 名稱>-python-jobs
  ```

- 緊急回復（取舊 tag 的模板，或目前的模板搭配舊映像）的下限不同，見「回復的下限」與「緊急回復（Python）」：正式 stack 含有任務服務之後，用早於 `backend-v2.2.2` 的 tag 的模板更新，同樣會讓這三個資源被移出 stack 卻留在帳戶裡；第二個 PR 部署之後，目前的模板搭配早於 `backend-v2.2.2` 的映像，打包服務的舊程式會直接讀 `jobs/`，被 S3 以 `AccessDenied` 擋下，所有打包都會失敗（見「回復的下限」）。

### 任務服務接收一般任務的部署

change `02-accept-regular-jobs-in-job-service`（後端 2.4.1、Go 1.0.10）讓任務服務具備一般任務需要的三件事：`create` 與 `claim` 接受 `parser: "regular"`、保存擷取 log 的 `save_extraction_log`、提交入口 `POST /api/photos`（並能非同步派送照片函式的擷取 worker）。**這些在 2.4.1 當時都還沒有呼叫者**（後端 3.0.0 起，照片函式把 `POST /api/photos` 轉送到這條提交入口，見「照片函式轉送提交的部署」）：API Gateway 的 `POST /api/photos` 仍接到照片函式（模板 `infra/platform/api-gateway.yaml` 不變，也不 bump 平台版號），照片函式的擷取 worker 也仍是舊的（讀事件的 `blog_url`，用 `jobs.service` 的舊函式；後端 2.5.0 起已改經任務服務，見下一節）。所以對使用者沒有任何差異，只有一個 PR，**不必排合併順序**。

- **模板的變動**（`infra/photo-resources.yaml`，只有兩處）：
  - `JobServiceRole` 的內嵌政策多一個 statement，Sid `LambdaExtractionInvoke`，只允許 `lambda:InvokeFunction`，資源是照片函式不帶版本的 ARN 與加上 `:*` 的 ARN。程式以非同步（`InvocationType: Event`）派送，但 IAM 的 `lambda:InvokeFunction` 不分同步與非同步，所以政策動作只有它。
  - `JobServiceFunction` 多一個環境變數 `EXTRACTION_FUNCTION_NAME`，值是照片函式的名稱。
  - 名稱與兩個 ARN 都用名稱組成（當時和 `LambdaSelfInvoke` 相同的 `!If`，後端 3.0.2 刪除 `LambdaSelfInvoke` 之後，是和照片函式的 `FunctionName` 相同的 `!If`），不用 `Ref` 或 `Fn::GetAtt`：change 03（後端 2.5.0）讓照片函式以 `!Ref JobServiceFunction` 取得任務服務的名稱（`JOB_SERVICE_FUNCTION_NAME`，與打包服務相同），如果這裡引用照片函式，兩支函式互相依賴，CloudFormation 會拒絕整個模板。照片函式與打包服務、打包服務與任務服務之間的授權（`LambdaPackagerInvoke`、`LambdaJobServiceInvoke`）早已用同樣的寫法。
  - 合約測試（`infra/contract/shared/photo_resources_test.go`）：`TestJobServiceRoleInvokesOnlyExtractionFunction`（取代原本看守「任務服務不能呼叫任何函式」的 `TestJobServiceRoleCannotInvokeAnyFunction`）確認兩個環境都只能呼叫照片函式的兩個 ARN、不能引用照片函式的資源；`TestJobServiceRoleInlinePolicy` 的 statement 數是 4；`TestJobServiceFunctionSettings` 檢查 `EXTRACTION_FUNCTION_NAME`。
- **預覽正式環境的變更清單**：比照「發版檢查清單」，做法同「打包服務拆分的部署順序（三個 PR）」的「預覽正式 stack 的變更清單」（以 CI 已通過、已包含最新 `main` 的 head commit 建立乾淨的 worktree 執行並記錄 `git rev-parse HEAD`）。預期只有 `JobServiceRole` 的政策與 `JobServiceFunction` 的環境變數（Modify），加上三支函式的映像；不能有任何 `Replacement: True`。
- **確認部署的設定**：用 `naver-readonly` 讀任務服務函式的設定與角色政策，確認 `EXTRACTION_FUNCTION_NAME` 是上面的名稱、`LambdaExtractionInvoke` 只指向它（紀錄中的 ARN 與帳號 ID 一律遮蔽）。
- **測試環境的演練**：Deploy Test 的模板一律取自 `main`，所以要演練分支上的模板，要用 `naver-test-deployer` 以分支上的 `infra/photo-resources.yaml` 與 `infra/params/test-photo-resources.json` 建立變更清單（`PythonImageUri` 沿用 Deploy Test 剛部署的值，做法見「本機部署測試環境」），說明後執行。新路由沒有呼叫者，照片函式也仍是舊 worker，所以這次演練不從外部呼叫新路由；它的 AWS 接線（權限、環境變數、派送）要到 change 04（照片函式把提交轉給這條路由）的演練才第一次端對端執行，那時要記錄任務服務冷啟動的 `Init Duration` 與 `Duration`：`invoke_async_by_name` 的連線逾時 2 秒、讀取逾時 3 秒是估計值（讓派送最多約 5 秒，加上 `create`，仍在任務服務的 10 秒上限內），冷啟動時超過 5 秒就在 change 04 把任務服務的逾時調高，並讓讀取逾時跟著調整。
- **回復**：revert 這個 PR，後端與 Go 各 bump patch（沒有呼叫者，回復不影響使用者）。這次不改變「回復的下限」：Python 映像的回復下限在 API Gateway 改接任務服務（平台 1.3.1，change 05）之後才改變，已寫進「回復的下限」。
- **範圍外**：擷取 worker 改用任務服務（change `03-move-extraction-worker-to-job-service`，後端 2.5.0，見下一節）、照片函式把提交轉給任務服務（change `04-forward-photo-submissions-to-job-service`）、API Gateway 改接任務服務（change `05-point-photo-route-at-job-service`）、收回照片函式的 S3 權限與刪除舊函式（change `06-retire-photo-function-routes`）。

### 擷取 worker 改經任務服務的部署

change `03-move-extraction-worker-to-job-service`（後端 2.5.0，Python minor）讓照片函式的擷取 worker 改經任務服務：認領（`claim`）、非同步寫回（`complete`、`fail`）與保存擷取 log（`save_extraction_log`）。**只換 worker**：照片函式的提交與狀態查詢仍是舊的（`jobs.service` 的 `create` 與 `get`，到 change `04-forward-photo-submissions-to-job-service` 才改），API Gateway 的 `POST /api/photos` 仍接到照片函式（change `05-point-photo-route-at-job-service`），所以任務服務的提交入口 `POST /api/photos` 仍沒有流量。只有一個 PR，單獨演練與上線，**不必排合併順序**，也不 bump 平台與 Go 的版號。使用者看得到的差異是：Lambda 重送同一個事件不再重跑擷取，記憶體用完的文章不再有第二次機會（任務停在處理中，等期限才失敗，#125），所以升的是 minor。

- **模板的變動**（`infra/photo-resources.yaml`，只有兩處）：
  - 照片函式的受管政策 `PythonPolicy` 多一個 statement，Sid `LambdaJobServiceInvoke`，只允許 `lambda:InvokeFunction`，資源是任務服務函式不帶版本的 ARN（`<stack 名稱>-python-jobs`）與加上 `:*` 的 ARN，寫法比照打包服務角色的同名 statement。同步呼叫（`claim`、`save_extraction_log`）與非同步呼叫（`complete`、`fail`）都靠它，IAM 的 `lambda:InvokeFunction` 不分同步與非同步。照片函式角色能呼叫的函式因此剛好三組（自己、打包服務、任務服務），兩個環境都一樣。
  - `PythonFunction` 多一個環境變數 `JOB_SERVICE_FUNCTION_NAME: !Ref JobServiceFunction`，值是任務服務函式的名稱，和打包服務函式的同名變數相同；任務服務函式本身沒有這個變數。
  - 不會互相依賴：change 02 讓任務服務以名稱組出照片函式的 ARN 與 `EXTRACTION_FUNCTION_NAME`，沒有 `Ref`／`Fn::GetAtt` 指向 `PythonFunction`，所以照片函式這邊用 `!Ref` 指向任務服務是安全的。
  - **S3 權限（`S3JobStorage`）當時不收，後端 3.0.2（change `06-retire-photo-function-routes`）才收回**：舊的提交與狀態查詢還在照片函式裡讀寫 `jobs/`，部署當下還在執行的舊 worker 也會直接寫 `jobs/`。
  - 合約測試（`infra/contract/shared/photo_resources_test.go`）：`TestJobServiceFunctionNameOnlyOnPackager` 改名為 `TestJobServiceFunctionNameOnlyOnPackagerAndPhotoFunction`（只有打包服務函式與照片函式有 `JOB_SERVICE_FUNCTION_NAME`，任務服務函式自己沒有）；`TestPhotoResourcesSelfInvokeCoversQualifiedArns` 與 `TestPackagerInvokePermissions` 把照片函式角色能呼叫的函式改成剛好三組（每組都含不帶版本與 `:*` 兩個 ARN）；兩個環境的受管政策 statement 清單與函式的環境變數清單，也多了 `LambdaJobServiceInvoke` 與 `JOB_SERVICE_FUNCTION_NAME`。
- **部署當下舊 worker 與新 worker 的關係**：同一個事件只會送到一個執行環境，所以對同一個任務只會有一個 worker 在執行。部署當下還在執行或已排進佇列的舊 worker 直接讀寫 `jobs/`，不看認領代號；舊 worker 寫完之後，新 worker 的重送得到 `not_processing`。新 worker 認領的任務帶 `worker_claim_token`，之後同一個任務的重送事件得到 `already_claimed`。照片函式舊的提交建立的一般任務沒有 `parser` 欄位，任務服務的 `claim` 把它當成 `"regular"`，所以新 worker 認領得到它們。
- **預覽正式環境的變更清單**：比照「發版檢查清單」，做法同「打包服務拆分的部署順序（三個 PR）」的「預覽正式 stack 的變更清單」（以 CI 已通過、已包含最新 `main` 的 head commit 建立乾淨的 worktree 執行並記錄 `git rev-parse HEAD`）。預期只有 `PythonPolicy`（多了 `LambdaJobServiceInvoke`）與 `PythonFunction` 的環境變數（多了 `JOB_SERVICE_FUNCTION_NAME`）是 Modify，加上三支函式的映像；不能有任何 `Replacement: True`。
- **測試環境的演練**：Deploy Test 的模板一律取自 `main`，所以要演練分支上的模板，要用 `naver-test-deployer` 以分支上的 `infra/photo-resources.yaml` 與 `infra/params/test-photo-resources.json` 建立變更清單（`PythonImageUri` 沿用 Deploy Test 剛部署的值，做法見「本機部署測試環境」），說明後執行。之後從本機 Web 開發伺服器（指向測試 API）各送一次一般任務與 AI 任務、相簿、全部下載，另送一篇不存在的文章看錯誤訊息；再以舊頁面的請求形狀（`{"action": "status", "job_id": ...}`）送一次 `POST /api/photos`，確認照片函式印出 `legacy_action_request`（`action: "status"`）。要記錄：照片函式日誌的 `job_service_call`（`claim`、`complete`、`save_extraction_log` 的 `duration_ms`）、照片函式的 Init Duration、Duration、Max Memory Used，以及任務服務的 Init Duration 與 `save_extraction_log`、`complete` 的 `duration_ms`（對照設計的時間預算：寫回最多約 5 秒、保存 log 最多 4 秒）；任務服務日誌不能有 `job_result_ignored` 或 `job_result_failed`。紀錄中的帳號 ID、API ID、ARN 與預先簽名網址一律遮蔽。
- **合併後的確認**：Backend CD 部署 `backend-v2.5.0` 之後，正式環境各送一篇一般任務與 AI 任務；用 `naver-readonly` 確認正式照片函式的環境變數名稱有 `JOB_SERVICE_FUNCTION_NAME`（只列名稱，不列值）；以 Logs Insights 確認照片函式日誌群組的 `job_service_call` 沒有持續的失敗，任務服務日誌群組被丟掉的付費結果（要帶 `parser = "ai"`）與 `job_result_failed` 的查詢都是 0 筆，一般任務的同類紀錄量不多（change 04 之前的一般任務都由照片函式舊的 `create` 建立、沒有 `parser` 欄位，紀錄裡記成 `null`，所以不能用 `parser = "regular"` 篩選，要拿掉 `parser = "ai"` 條件、以 `stats count() by parser` 分組看），任務服務的 `Throttles`、`Errors`、`AsyncEventsDropped` 指標沒有異常（查詢與意義見「期限之後送到的結果會被丟掉」）。
- **回復**：revert 這個 PR，再把後端版號改成比最新的 `backend-v*` tag 更新的 patch（2.5.0 之後沒有別的版本時是 2.5.1，在 `apps/backend` 執行 `uv version 2.5.1`；revert 之後檔案裡是 2.4.1，不要用 `uv version --bump patch`，會得到比已部署的 2.5.0 還舊的 2.4.2，見「標準回復」）。回復是安全的：舊 worker 直接讀寫 `jobs/`，照片函式的 S3 權限在後端 3.0.2 之前仍在（`S3JobStorage` 沒有收），所以回復到 2.4.1 的程式不會被 S3 擋下；回復後 `JOB_SERVICE_FUNCTION_NAME` 與 `LambdaJobServiceInvoke` 也一起移除，舊程式不使用它們；已由新 worker 認領的任務帶著 `worker_claim_token`，舊 worker 不看這個欄位，照常寫回。這次不新增「回復的下限」（見該節的說明），但後端 3.0.2（change 06）收回照片函式的 S3 權限之後，下限變成 `backend-v2.5.0`。
- **範圍外**：照片函式把提交轉給任務服務並移除舊 action（change `04-forward-photo-submissions-to-job-service`）、API Gateway 改接任務服務（change `05-point-photo-route-at-job-service`）、收回照片函式的 S3 權限與刪除舊函式（change `06-retire-photo-function-routes`）。

### 照片函式轉送提交的部署

change `04-forward-photo-submissions-to-job-service`（後端 3.0.0，Python major）讓照片函式的 `POST /api/photos` 只把整個 API Gateway 事件原樣同步轉給任務服務（環境變數 `JOB_SERVICE_FUNCTION_NAME`，讀取逾時 15 秒、只試一次），再把任務服務的回應原樣回傳；照片函式不讀本文，也不再處理 `download`、`status`、`package`、`package_status` 四個 action。**這是 API 的破壞性變更**（`POST /api/photos` 不再接受 `action`），所以升 major。只有一個 PR，**模板不改**，也不 bump 平台與 Go 的版號：當時 API Gateway 的 `POST /api/photos` 仍接到照片函式；改接任務服務已由平台 1.3.1（change `05-point-photo-route-at-job-service`）完成，見「API Gateway 改接任務服務的部署」；收回照片函式不再使用的權限與轉送是 change `06-retire-photo-function-routes`（後端 3.0.2，見「刪除照片函式轉送與路由、收回權限的部署」）。

- **程式的變動**：
  - 提交的規則都由任務服務決定：一般任務 `parser` 是 `"regular"`、期限是建立時間加 480 秒；本文只能有 `blog_url`，必須帶合格的 `Idempotency-Key`（UUID，就是 `job_id`）；帶 `action` 的本文或沒有合格的 key 回 400「這次送出的內容無法處理，請重新整理頁面後再試一次。」，網址不合格回 400「請貼上單篇 Naver 部落格文章的網址。」，成功回 202。
  - 照片函式每次轉送印一行 `submission_forward`（`event`、`outcome`、`duration_ms`，`outcome` 是 `ok` 時另帶 `http_status`）；任務服務被 Lambda 節流（沒有並行名額）時回 503「服務暫時忙碌，請稍後再試一次。」，Web 以同一把 `Idempotency-Key` 重送是安全的；其他轉送失敗讓這次呼叫以函式錯誤結束（API Gateway 回 500）。Web 不會對 500 自動重送，使用者手動再送會產生新的 key；任務服務若已經建立了任務，就會多一個任務、多擷取一次（接受的取捨，平台 1.3.1 之後這一段消失，見「API Gateway 改接任務服務的部署」）。`outcome` 是 `timeout` 或 `function_error` 時，對照任務服務日誌群組同一時段那次呼叫有沒有正常結束，正常結束代表任務多半已經建立。每天的筆數以 `filter event = "submission_forward" and outcome in ["timeout", "function_error"] | stats count() by bin(1d)` 在照片函式的日誌群組查，筆數不低時，是提早做 change 05 的依據（change 05 已由平台 1.3.1 完成）。
  - 已移除：`data_models.PhotoAction`、`jobs.service.create`、`packager/client.py`、照片函式的 action 處理與 `legacy_action_request` 紀錄。照片函式不再呼叫打包服務，也不再讀寫 `jobs/`。
- **模板當時仍保留、後端 3.0.2（change `06-retire-photo-function-routes`）才收回的東西**：照片函式的 `PACKAGER_FUNCTION_NAME`、呼叫打包服務的權限（Sid `LambdaPackagerInvoke`）、自呼叫的權限（Sid `LambdaSelfInvoke`：擷取 worker 改由任務服務派送，照片函式不再派送自己）、`jobs/*` 的 S3 讀寫權限（`S3JobStorage`）與整個 bucket 的 `s3:ListBucket`（`S3BucketObjectCheck`）。程式已經不用它們，但回復到 2.5.0 的程式還要用（見下面的「回復」），所以這次不收。
- **合併前的門檻：確認舊頁面已經走完**（change `03-move-extraction-worker-to-job-service` 加的 `legacy_action_request` 紀錄）。Web 1.9.0 起的提交不帶 `action`，帶 `action` 的請求只會來自 1.8.2 以前的舊頁面。以 `naver-readonly` 唯讀查正式環境照片函式的日誌群組（`/aws/lambda/naver-blog-image-downloader`），在 PR 合併前執行：以 CloudWatch Logs Insights 查 `filter event = "legacy_action_request" | stats count() by bin(1d), action`，以 UTC 日為單位計數並依 `action` 分組，範圍是 03 上線之後、日誌保留期內（正式環境 7 天）的每一天。
  - **門檻**：03（後端 2.5.0）已在正式環境上線至少 3 天，而且最近連續 3 天每天都是 0 筆。3 天是估計值：舊頁面是沒有重新整理的分頁，使用者回來時多半會重新載入，連續 3 天沒有任何請求，代表已經沒有人停在舊頁面。
  - **沒過門檻就不合併**，隔天再查；03 上線滿 14 天仍沒過，回報擁有者決定（例如在 Web 加提示，或接受舊頁面看到重新整理的訊息）。
  - 每天的筆數與 `action` 分布寫在這個 change 的 `tasks.md` 對應任務下方，帳號 ID 遮蔽。
  - 實際結果：擁有者於 2026-12-18 改判提早通過（03 上線後 0 筆、照片函式一天只有個位數呼叫，再等幾乎沒有新資訊），理由寫在 change 04 的 `tasks.md` 任務 2.2。
- **預覽正式環境的變更清單**：做法同「打包服務拆分的部署順序（三個 PR）」的「預覽正式 stack 的變更清單」（以 CI 已通過、已包含最新 `main` 的 head commit 建立乾淨的 worktree（`git worktree add --detach`）執行並記錄 `git rev-parse HEAD`、暫時啟用 `naver-prod-deployer`、只建立變更集不執行、逐項說明後刪除、停用金鑰），但這次模板沒有變，變更只會是映像：`PythonImageUri` 不要沿用正式現值（沿用的話變更清單是空的，看不出有沒有預期以外的項目），改成與現值不同的映像位址，例如演練時 Deploy Test 建置的映像位址（帶 digest；只建立變更集、不執行，不會真的換掉正式的映像）。**預期只有三支函式（`PythonFunction`、`PackagerFunction`、`JobServiceFunction`）的映像是 Modify，沒有任何 `Replacement: True`**，其他資源都不應出現。
- **測試環境的演練**：以 Deploy Test 部署這個 PR 的分支（模板沒有改，取自 `main` 的模板與分支的模板相同，不必在本機用分支模板更新），再 `gh workflow disable deploy-test.yml` 暫停 Deploy Test，避免演練到一半被別的部署蓋掉；合併後恢復。用 Claude in Chrome 從本機 Web 開發伺服器（指向測試 API）完成：一般任務與 AI 任務、相簿與全部下載（ZIP 只存到 scratchpad）、一篇不存在的文章；另在同一個分頁以 `fetch` 送 `{"action": "status", "job_id": <剛才的任務>}` 到測試 API 的 `POST /api/photos`，確認畫面會顯示的是重新整理的那一句訊息。要記錄：
  - 兩種任務都 `completed`、打包完成；一般任務的 `expires_at` 是 `created_at` 加 480；帶 `action` 的請求得到 400 與「這次送出的內容無法處理，請重新整理頁面後再試一次。」。
  - 照片函式日誌的 `submission_forward` 的 `duration_ms`（冷啟動與熱啟動各一次），不能有 `ok` 以外的 `outcome`；照片函式與任務服務的 Init Duration、Duration、Max Memory Used。
  - 任務服務冷啟動時處理 `POST /api/photos` 的 Init Duration 與 Duration：change `02-accept-regular-jobs-in-job-service` 定的門檻是超過 5 秒就要調高任務服務的逾時（模板）、讓派送的讀取逾時跟著調整，再重新演練（`workers.invoke_async_by_name` 的連線逾時 2 秒、讀取逾時 3 秒是估計值，這次是它第一次端對端執行）。這個門檻成立時，這次就不再是「模板不改」，要先處理再合併。
  - 任務服務日誌的 `job_result_ignored`（`op = "complete"`）與 `job_result_failed` 都是 0 筆。
  - 紀錄中的帳號 ID、API ID、ARN、預先簽名網址一律遮蔽。
- **合併後的確認**：Backend CD 部署 `backend-v3.0.0`；`gh workflow enable deploy-test.yml` 恢復 Deploy Test，再以 Deploy Test 部署 `main`。
  1. 在正式 Web 各送一篇一般任務與 AI 任務，都 `completed`。
  2. 以 `curl` 送一次帶 `action` 的請求到正式 API 的 `POST /api/photos`，確認得到 400 與重新整理的那一句訊息（正式 API 的網址只在自己的終端機設定，不要貼進公開處）：

     ```bash
     # API_BASE_URL 是正式 API 含 stage 的基底網址
     curl -i -X POST "$API_BASE_URL/api/photos" \
       -H 'Content-Type: application/json' \
       -d '{"action": "status", "job_id": "00000000-0000-4000-8000-000000000000"}'
     ```

  3. 部署後到確認時，照片函式日誌群組的 `submission_forward` 沒有持續的失敗：`filter event = "submission_forward" | stats count() by outcome`，`ok` 以外的 `outcome`（`throttled`、`function_error`、`timeout`、`malformed_response` 等）沒有持續出現，也不應該有 `not_configured`。
  4. 任務服務的三個訊號沒有異常：被丟掉的付費結果（`job_result_ignored`，`op = "complete"`，`reason` 是 `expired`，或是 `not_processing` 且 `status` 是 `failed`；AI 任務加 `parser = "ai"`）、`job_result_failed`，以及任務服務函式的 `Throttles`、`Errors`、`AsyncEventsDropped` 指標（查詢與意義見「期限之後送到的結果會被丟掉」）。3.0.0 起任務服務建立的一般任務記 `parser = "regular"`，一般任務的同類紀錄可以用它篩選（量多代表擷取常拖過期限、結果被丟掉，使用者看到的是逾時失敗，但這不是付費損失）。
  5. 確認紀錄寫在這個 change 的 `tasks.md` 對應任務下方。
- **回復**：revert 這個 PR，再把後端版號改成比最新的 `backend-v*` tag 更新的 patch（3.0.0 之後沒有別的版本時是 3.0.1，在 `apps/backend` 執行 `uv version 3.0.1`；revert 之後檔案裡是 2.5.0，不要用 `uv version --bump patch`，會得到比已部署的 3.0.0 還舊的 2.5.1，見「標準回復」）。回復本身是安全的，細節見「回復的下限」的 Python 3.0.0 那一列：
  - `action` 會回來（照片函式又處理四個 action），因為模板沒有變，照片函式的 S3 權限與 `PACKAGER_FUNCTION_NAME`、`LambdaPackagerInvoke` 在後端 3.0.2 之前都還在。
  - 任務服務建立的一般任務（`parser: "regular"`、期限 480 秒）舊的 `status` 仍讀得到。
  - **平台 1.3.1（change `05-point-photo-route-at-job-service`）部署之後，API Gateway 已直接接任務服務，回復 Python 不會讓 `action` 回來。**
  - 後端 3.0.2（change `06-retire-photo-function-routes`）部署之後，照片函式的權限已收回，不能只 revert 這個 PR：要依序先 revert 後端 3.0.2 的 PR，再回復平台到 1.3.0，最後才回復 Python（見「刪除照片函式轉送與路由、收回權限的部署」的「回復」與「回復的下限」）。
  - Web 不能回到 `web-v1.9.0` 之前（見「回復的下限」的 Web 那一列）。
- **範圍外**：API Gateway 改接任務服務（已由平台 1.3.1 完成，見「API Gateway 改接任務服務的部署」）、刪除轉送並收回照片函式的權限（change `06-retire-photo-function-routes`，已由後端 3.0.2 完成，見「刪除照片函式轉送與路由、收回權限的部署」）。

### API Gateway 改接任務服務的部署

change `05-point-photo-route-at-job-service`（平台 1.3.1，平台 patch，#69 路由切換的第五步）讓 API Gateway 直接把 `POST /api/photos` 交給任務服務（函式 `<stack 名稱>-python-jobs`），不再經過照片函式。任務服務收到的事件和以前照片函式轉送來的完全相同，任務服務自己回的回應也相同（202、400、409、500 與任務服務回的 503 規則都不變），所以對使用者來說只是少了一跳。唯一的差異在任務服務被 Lambda 節流、函式沒有執行時：以前由照片函式回 503「服務暫時忙碌，請稍後再試一次。」，現在由 API Gateway 回 503 `{"message":"Service Unavailable"}`，任務服務的日誌群組沒有任何紀錄（2026-12-16 在測試環境把任務服務的保留並行數暫時設成 0 實測，直接接 Lambda 的三條路由 `GET /api/jobs/{job_id}`、`POST /api/packages`、`GET /api/packages/{package_id}` 都回同一種 503，並帶 `access-control-allow-origin`；`POST /api/photos` 改接後是同一種整合，依此推論也一樣，沒有另外實測）；Web 以同一把 `Idempotency-Key` 自動重送，仍失敗時顯示「伺服器暫時無法使用，請稍後再試」。照片函式從此不接任何 API 路由，只執行背景的擷取 worker（仍由任務服務以 `EXTRACTION_FUNCTION_NAME` 派送）。只有一個 PR，**只改平台模板與合約測試**，也不 bump 後端與 Go 的版號：`apps/backend/tests` 只改測試，不屬於 Python 的部署內容。

- **模板的變動**（`infra/platform/api-gateway.yaml`，`POST /api/photos` 的三個資源沿用原本的邏輯 ID，只換匯入的名稱）：
  - `PhotosIntegration`：`IntegrationUri` 改成匯入 `<環境>-JobServiceFunctionArn`（以前是 `<環境>-PythonFunctionArn`），其他屬性不變（AWS_PROXY、POST、payload 2.0、逾時 30000 毫秒）。CloudFormation 以更新處理，不會取代。
  - `PhotosInvokePermission`：`FunctionName` 改成同一個匯入，`SourceArn` 不變。`AWS::Lambda::Permission` 改 `FunctionName` 會被取代：CloudFormation 先建立新的權限，舊的權限在 stack 更新完成後的清理階段才刪除，所以切換期間兩支函式都有權限。
  - `PhotosRoute` 沒有改（原本就依賴 `PhotosInvokePermission`）。
  - **`PhotosIntegration` 新增 `DependsOn: PhotosInvokePermission`**：讓新的權限一定先建好，整合才切換。少了這一行，整合與權限之間沒有先後順序，整合可能先切到任務服務，而任務服務還沒有權限，那幾秒的請求會失敗。
  - 合約測試（同一個 PR）：`infra/contract/platform/api_gateway_test.go` 的 `apiPhotosRoute` 改成匯入任務服務，新增 `TestAPIGatewayPhotosIntegrationWaitsForInvokePermission`（兩個環境的 `PhotosIntegration` 的 `DependsOn` 都要含 `PhotosInvokePermission`），`TestAPIGatewayResourceRoutesPerEnvironment` 的範例表多了兩個環境的 `POST /api/photos`；`route_tables_test.go` 的已知匯出只剩 `JobServiceFunctionArn`、`PackagerFunctionArn`（和路由對照表比對）與 `GoFunctionArn`（認得、不比對），匯入 `PythonFunctionArn` 的路由會讓測試失敗，change 04 加的轉送比對已刪除；`exports_test.go` 刪除「photo-resources 的 `PythonFunctionArn` 必須被 API Gateway 匯入」，匯入的名稱仍要有提供方、export 名稱不重複等檢查不變；`apps/backend/tests/test_route_table_template.py` 的已知匯出同樣只剩三個，並把範例表的四列寫死（見「API 路由一覽」）。
- **合併前的前提：正式環境已經是後端 3.0.0 以後的映像**（合併當時正式是 `backend-v3.0.1`），也就是照片函式已經在轉送、帶 `action` 的請求由任務服務回 400。若平台比後端 3.0.0 先上線，任務服務會直接收到 Web 1.8.2 以前舊頁面帶 `action` 的請求，拿掉 `action` 的時間點就變成這個平台 patch。合併前以 `gh` 確認 `backend-v3.0.0` 的 tag 與它的 Backend CD run 已成功，並以 `naver-readonly` 確認正式照片函式的日誌群組（`/aws/lambda/naver-blog-image-downloader`）在那次部署之後出現過 `submission_forward`。
- **預覽正式環境的變更清單**：做法同「打包服務拆分的部署順序（三個 PR）」的「預覽正式 stack 的變更清單」（以 CI 已通過、已包含最新 `main` 的 head commit 建立乾淨的 worktree（`git worktree add --detach`）執行並記錄 `git rev-parse HEAD`、暫時啟用 `naver-prod-deployer`、只建立變更集不執行、逐項說明後刪除、停用金鑰），對象換成 `prod-api-gateway`，用那個 commit 上的 `infra/platform/api-gateway.yaml` 與 `infra/params/prod-api-gateway.json`，沒有映像參數。**預期只有兩項**：`PhotosIntegration` 是 Modify；`PhotosInvokePermission` 是 Modify 且 `Replacement: True`（它被取代是預期的，理由見上面）。其他資源都不應出現，尤其不能有路由、stage 或其他整合。bump 平台版號之前，也先確認 `photo-storage.yaml` 沒有不該一起發布的變更（見「Platform CI 與 Platform CD」的 #197 限制）。
- **測試環境的演練**：Deploy Test 的模板一律取自 `main`，用它部署分支不會套用這次的 API Gateway 模板，演練期間也要停用，否則會把測試環境蓋回 `main` 的模板：
  1. 確認測試環境的三支 Python 函式是 `main`（後端 3.0.0 以後）的映像；不是的話，先以 Deploy Test 部署 `main`。
  2. 執行 `gh workflow disable deploy-test.yml` 暫停 Deploy Test。
  3. 以 `naver-test-deployer`，用分支上的 `infra/platform/api-gateway.yaml` 與 `infra/params/test-api-gateway.json` 建立 `test-api-gateway` 的變更清單（`WebOrigin` 不傳，沿用 stack 上的現值，做法見「本機部署測試環境」的「之後的更新」），說明後執行。變更清單只應有 `PhotosIntegration`（Modify）與 `PhotosInvokePermission`（Modify，`Replacement: True`）。
  4. 用 Claude in Chrome 從本機 Web 開發伺服器（指向測試 API）操作：一般任務與 AI 任務、相簿、全部下載（ZIP 只存到 scratchpad）、一篇不存在的文章；另在同一個分頁以 `fetch` 送一次 `{"action": "status", "job_id": <剛才的任務>}` 到測試 API 的 `POST /api/photos`。
  5. 要確認：兩種任務都 `completed`、打包完成；帶 `action` 的請求得到 400 與「這次送出的內容無法處理，請重新整理頁面後再試一次。」；部署完成之後照片函式的日誌群組沒有 `submission_forward`；任務服務的日誌群組有那次帶 `action` 請求的 `submit_rejected`（`reason` 是 `invalid_request`，`http_status` 是 400）；任務服務沒有錯誤，`job_result_ignored`（`op = "complete"`）與 `job_result_failed` 都是 0 筆；提交的耗時比 change 04 演練時少了轉送那一段。
  6. 記錄比照 `02-switch-go-to-job-service` 任務 1.8 的 14 項清單（不含閒置測試與 GIF），寫在這個 change 的 `tasks.md` 對應任務下方；帳號 ID、API ID、ARN、預先簽名網址一律遮蔽。
- **合併後的確認**：Platform CD 部署並建立 `platform-v1.3.1` 的 tag 與 Release；`gh workflow enable deploy-test.yml` 恢復 Deploy Test，再以 Deploy Test 部署 `main`。
  1. 在正式 Web 送一篇一般任務，`completed`。
  2. 以 `curl` 送一次帶 `action` 的請求到正式 API 的 `POST /api/photos`，確認得到 400 與重新整理的那一句訊息（正式 API 的網址只在自己的終端機設定，不要貼進公開處）：

     ```bash
     # API_BASE_URL 是正式 API 含 stage 的基底網址
     curl -i -X POST "$API_BASE_URL/api/photos" \
       -H 'Content-Type: application/json' \
       -d '{"action": "status", "job_id": "00000000-0000-4000-8000-000000000000"}'
     ```

  3. 照片函式的日誌群組在部署完成之後不再出現 `submission_forward`：`filter event = "submission_forward" | stats count() by bin(1h)`，部署完成之後的時段應該是 0 筆（部署當下已經在轉送中的請求，可能在部署前後各印出幾筆，看部署完成之後的時段）。
  4. 任務服務的三個訊號沒有異常：被丟掉的付費結果（`job_result_ignored`，`op = "complete"`，`reason` 是 `expired`，或是 `not_processing` 且 `status` 是 `failed`；AI 任務加 `parser = "ai"`）、`job_result_failed`，以及任務服務函式的 `Throttles`、`Errors`、`AsyncEventsDropped` 指標（查詢與意義見「期限之後送到的結果會被丟掉」）。少了照片函式那一段呼叫，一筆提交只佔任務服務 1 個並行名額；若任務服務的 `Throttles` 常見，使用者看到的是 API Gateway 的 503 `{"message":"Service Unavailable"}`（Web 會自動重送，仍失敗才顯示「伺服器暫時無法使用，請稍後再試」），再另開 change 調整，不在這一步處理。
  5. 確認紀錄寫在這個 change 的 `tasks.md` 對應任務下方。
- **回復**：revert 這個 PR，**把 `PhotosIntegration` 的 `DependsOn: PhotosInvokePermission` 與它的合約測試 `TestAPIGatewayPhotosIntegrationWaitsForInvokePermission`（`infra/contract/platform/api_gateway_test.go`）加回來**，再 bump 平台 patch，API Gateway 就回到照片函式。版號要比最新的 `platform-v*` tag 更新（1.3.1 之後沒有別的版本時是 1.3.2，直接把 `infra/platform/VERSION` 改成 1.3.2；revert 之後檔案裡是 1.3.0，只加一會得到已發布的 1.3.1，CD 只會略過，見「標準回復」）。
  - **為什麼要加回 `DependsOn`**：回復時 `PhotosInvokePermission` 的 `FunctionName` 從任務服務改回照片函式，一樣會被取代（新的權限先建立，舊的在清理階段才刪除）。revert 會把 `DependsOn` 一起拿掉，整合就可能比照片函式的新權限先切回去，回復的那幾秒 `POST /api/photos` 會失敗，正是這個 change 要避免的情況。這個依賴不論整合指向哪支函式都成立，它的測試也不看整合指向哪支函式，所以兩者都留著。
  - **為什麼不只改兩個 `Fn::ImportValue`**：合約測試只認得任務服務、打包服務與 Go 三個匯出，路由匯入 `PythonFunctionArn` 會讓 Go 與 Python 的路由比對測試都失敗，所以要整個 revert，讓測試一起回到 1.3.0 的版本。2026-12-18（UTC）在暫時分支上演練過：revert 之後加回這兩處，`infra/contract` 的 Go 測試（`go vet`、`go test -race -count=1 ./...`）、`cfn-lint infra/platform/api-gateway.yaml` 與 `tests/test_route_table_template.py` 都通過。
  - **回復是否安全要看後端 3.0.2（change 06）有沒有部署**：3.0.2 部署之前，照片函式仍會轉送，回復安全；3.0.2 部署之後，照片函式已不處理 `POST /api/photos`，回復會讓提交全部回 404，所以 3.0.2 部署後平台不能回到 `platform-v1.3.1` 之前。
  - 平台 1.3.1 上線之後，`prod-photo-resources` 的映像也不能回到 `backend-v2.5.0` 之前。
  - 兩條下限與理由見「回復的下限」。
- **範圍外**：刪除照片函式的轉送與路由程式（`routes/photos.py`、`submission_forward` 紀錄、`app.py` 的路由查找）、移除 `PythonFunctionArn` 匯出、收回照片函式不再使用的權限與環境變數（`PACKAGER_FUNCTION_NAME`、`LambdaPackagerInvoke`、`LambdaSelfInvoke`、`S3JobStorage`、`S3BucketObjectCheck`），都是 change `06-retire-photo-function-routes`（後端 3.0.2，見「刪除照片函式轉送與路由、收回權限的部署」）。這些在平台 1.3.1 之後、後端 3.0.2 之前仍在，只是照片函式收不到請求。

### 刪除照片函式轉送與路由、收回權限的部署

change `06-retire-photo-function-routes`（後端 3.0.2，Python patch，#69 路由切換的第六步，也是最後一步）刪除照片函式裡已經收不到請求的轉送與路由程式，並收回它不再使用的權限、環境變數與 `PythonFunctionArn` 匯出。**沒有任何對外行為改變**：平台 1.3.1 起 API Gateway 就不再把任何 API 路由送到照片函式，Web、Go 與平台都不用動，所以只升後端的 patch。只有一個 PR，同時改程式與 `infra/photo-resources.yaml`，Backend CD 以 `backend-v3.0.2` 部署。

- **程式的變動**（`apps/backend`）：
  - 照片函式的入口 `app.lambda_handler` 只把含 `_async_worker` 的事件交給 `workers.dispatch`，其他事件一律忽略：以 `helper.log_event` 印剛好一行 `{"event": "event_ignored", "reason": "not_a_worker_event"}`，回傳 `None`；這一行不受 `DEBUG_MODE` 影響，也不含事件內容。後端 3.0.1 的事件摘要保留。#116（`router.extract_route_info` 遇到字串事件或 `requestContext` 不是物件的事件會拋錯）隨之解決。
  - 刪除 `routes/photos.py`（轉送與 `submission_forward` 紀錄）、`routes/job_responses.py` 與 `routes/package_responses.py`（回應對照，併回各自的路由模組）、`packager/api.py`（打包的內部 API）、`router.route`、`router.find_handler` 與 `@route` 登記表，以及 `data_models.PackagerOperation` 與 `PackagerErrorCode`。
  - 打包服務的入口只處理 worker 事件與 HTTP 事件，其他事件（包括帶 `op` 的物件）印一行 `{"event": "event_ignored", "reason": "unsupported_event"}` 並回傳 `None`；打包路由直接呼叫打包規則，不再經內部 API。
  - 新增 `router.answer_by_route_key`：任務服務與打包服務的路由模組共用它處理未知路由（404 與 `http_route_unknown` 紀錄）。
- **模板的變動**（`infra/photo-resources.yaml`，邏輯 ID 與名稱都不變）：
  - 照片函式的受管政策 `PythonPolicy` 刪除 `S3JobStorage`、`S3BucketObjectCheck`、`LambdaSelfInvoke`、`LambdaPackagerInvoke`，只留 `LambdaJobServiceInvoke`：照片函式沒有任何 S3 權限，能呼叫的函式只有任務服務。CloudFormation 只更新政策內容（新增一個政策版本），政策名稱不變。
  - 照片函式的環境變數刪除 `S3_BUCKET_NAME` 與 `PACKAGER_FUNCTION_NAME`，只留 `DEBUG_MODE`（只有正式環境）與 `JOB_SERVICE_FUNCTION_NAME`；測試環境的 `FunctionDescription` 改成 `Dedicated test Python extraction worker.`。
  - 刪除輸出 `PythonFunctionArn` 與匯出 `<環境>-PythonFunctionArn`；`PackagerFunctionArn` 與 `JobServiceFunctionArn` 的 `Description` 改成實際的匯入方（`JobServiceFunctionArn` 給同一環境的 API Gateway stack 與 AI 解析器 stack 匯入）。
  - 合約測試（`infra/contract/shared/photo_resources_test.go`）：新增 `TestPhotoFunctionRoleAllowsOnlyJobServiceInvoke`，嚴格比對照片函式的政策與角色只有 `LambdaJobServiceInvoke`，多出任何 S3 動作或多出任何可呼叫的函式都會失敗；`TestPhotoResourcesExports` 改成兩個輸出；`TestPhotoResourcesSelfInvokeCoversQualifiedArns` 只檢查打包服務。
- **順序與安全性**：
  - 後端 3.0.0 起的照片函式程式已不讀寫 S3、不呼叫自己、不呼叫打包服務，所以同一次 stack 更新裡，程式與權限不同時生效也沒關係：部署當下還在執行的 3.0.1 worker 不需要被收回的權限（後端 2.5.0 起經任務服務讀寫）。演練與正式確認都看照片函式日誌群組的 `AccessDenied`。
  - 照片函式的入口匯入鏈不含 `storage`、`jobs.service` 與 `jobs.repository`（邊界測試看守）。就算有人日後加回匯入，照片函式也沒有任何 S3 權限，只會得到 `AccessDenied`，不會寫到別的儲存桶。
- **合併前的前提：平台 1.3.1 已經部署，`<環境>-PythonFunctionArn` 沒有匯入方**。CloudFormation 不允許移除仍被別的 stack 匯入的匯出：平台 1.3.0 以前的 `<環境>-api-gateway` 匯入它，所以兩個環境的 API Gateway 都要先套用平台 1.3.1。不靠更新失敗來發現，合併前（也包括演練前）確認兩個環境都沒有匯入方。`naver-readonly` 沒有 `cloudformation:ListImports` 權限（2026-12-19 實測回 `AccessDenied`），所以兩個環境用不同的做法：
  - **測試環境**：以 `naver-test-deployer` 執行 `list-imports`；沒有匯入方時回 `Export 'test-PythonFunctionArn' is not imported by any stack.`，不會列出任何 stack。
  - **正式環境**：以 `naver-readonly` 讀帳戶內每個沒有刪除的 stack（任何狀態，包括更新中與回滾失敗的）目前部署的模板，搜尋 `PythonFunctionArn`（模板是 YAML 或 JSON 都一樣，`grep` 找的是字串）；它只能出現在註解（平台 1.3.1 的 `api-gateway` 模板寫著「不再匯入」）與 photo-resources 自己的輸出，不能出現在任何 `Fn::ImportValue`。

  ```bash
  AWS_PROFILE=naver-test-deployer aws cloudformation list-imports --export-name test-PythonFunctionArn --region ap-northeast-1
  for stack in $(AWS_PROFILE=naver-readonly aws cloudformation list-stacks --region ap-northeast-1 \
      --query 'StackSummaries[?StackStatus!=`DELETE_COMPLETE`].StackName' --output text); do
    echo "== $stack"
    AWS_PROFILE=naver-readonly aws cloudformation get-template --stack-name "$stack" --region ap-northeast-1 \
      --query TemplateBody --output text | grep -n 'PythonFunctionArn'
  done
  ```

  另以 `gh` 確認 `platform-v1.3.1` 的 tag 已建立，而且它的 Platform CD run 成功。
- **預覽正式環境的變更清單**：做法同「打包服務拆分的部署順序（三個 PR）」的「預覽正式 stack 的變更清單」（以 CI 已通過、已包含最新 `main` 的 head commit 建立乾淨的 worktree（`git worktree add --detach`）執行並記錄 `git rev-parse HEAD`、暫時啟用 `naver-prod-deployer`、只建立變更集不執行、逐項說明後刪除、停用金鑰），對象是 `prod-photo-resources`，用那個 commit 上的 `infra/photo-resources.yaml` 與 `infra/params/prod-photo-resources.json`。`PythonImageUri` 改成與現值不同的映像位址（例如演練時 Deploy Test 建置的映像，帶 digest），才看得到三支函式的映像變更；只建立變更集、不執行，不會真的換掉正式的映像。**預期的變更清單**：
  - `PythonPolicy`：Modify。
  - `PythonFunction`：Modify（映像與環境變數）。
  - `PackagerFunction` 與 `JobServiceFunction`：Modify（映像）。
  - 沒有任何 `Replacement: True`，也不應出現其他資源。
  - CloudFormation 的變更集只列資源，不列輸出，所以輸出 `PythonFunctionArn` 的移除不會出現在清單裡；合併、Backend CD 部署之後，以 `naver-readonly` 執行 `describe-stacks`（看 `prod-photo-resources` 的 Outputs）與 `list-exports`，確認 `prod-PythonFunctionArn` 已消失。
- **測試環境的演練**：Deploy Test 的模板一律取自 `main`，用它部署分支不會套用這次的模板，所以部署要分兩步（下面第 2 項：先以 Deploy Test 換映像，再以分支的模板更新 stack）。演練的步驟：
  1. 確認 `test-api-gateway` 已套用平台 1.3.1，而且 `test-PythonFunctionArn` 沒有匯入方（上面的指令）。
  2. 以 Deploy Test 部署分支（建置並推送映像；模板仍取自 `main`），結束後執行 `gh workflow disable deploy-test.yml`，避免演練到一半被別的部署蓋掉；再以 `naver-test-deployer`，用分支上的 `infra/photo-resources.yaml` 與 `infra/params/test-photo-resources.json` 建立 `test-photo-resources` 的變更清單，`PythonImageUri` 沿用剛部署的值（做法見「本機部署測試環境」的「之後的更新」），說明後執行。不做這一步，測試環境的照片函式仍保有舊的權限與匯出，演練看不到收回權限的效果。變更清單預期只有 `PythonPolicy`（Modify）與 `PythonFunction`（Modify，環境變數）兩項：映像已由 Deploy Test 換好，所以不像正式的預覽那樣有三支函式的映像變更；輸出的移除不會列在變更集裡，執行後以 `describe-stacks` 的 Outputs 與 `list-exports` 確認 `test-PythonFunctionArn` 已消失。
  3. 用 Claude in Chrome 從本機 Web 開發伺服器（指向測試 API）完成一般任務與 AI 任務、相簿、全部下載（ZIP 只存到 scratchpad），以及一篇不存在的文章；另以測試部署者 profile 直接呼叫照片函式的三種事件（API Gateway 形狀的事件、字串 `"requestContext http"`、`{"requestContext": "http"}`）與打包服務的 `{"op": "get_package", "package_id": "p1"}`。
  4. 要確認：兩種任務都 `completed`、打包完成；直接呼叫的事件都回 `null`，各留一行 `event_ignored`，沒有錯誤；照片函式日誌群組沒有 `AccessDenied` 與錯誤；任務服務沒有錯誤，`job_result_ignored`（`op = "complete"`）與 `job_result_failed` 都是 0 筆。照片函式的 Init Duration 與 Max Memory Used 另外記錄，和平台 1.3.1 演練時的數字並列（匯入的模組變少，預期 Init Duration 下降，這是推論，以量到的數字為準）。
  5. 記錄比照 `02-switch-go-to-job-service` 任務 1.8 的 14 項清單（不含閒置測試與 GIF），寫在這個 change 的 `tasks.md` 對應任務下方；帳號 ID、API ID、ARN、預先簽名網址一律遮蔽。
- **合併後的確認**：Backend CD 部署並建立 `backend-v3.0.2` 的 tag 與 Release；`gh workflow enable deploy-test.yml` 恢復 Deploy Test，再以 Deploy Test 部署 `main`。
  1. 在正式 Web 各送一篇一般任務與 AI 任務，並各打包一次，都完成。
  2. 照片函式的日誌群組沒有 `AccessDenied`、`event_ignored` 與錯誤：正式環境沒有任何東西會送擷取 worker 以外的事件給照片函式，出現 `event_ignored` 代表有人直接呼叫或設定錯誤。
  3. 任務服務沒有錯誤，兩個 Logs Insights 查詢都是 0 筆：被丟掉的付費結果（`job_result_ignored`，`op = "complete"`，`reason` 是 `expired`，或是 `not_processing` 且 `status` 是 `failed`；AI 任務加 `parser = "ai"`）與 `job_result_failed`（查詢與意義見「期限之後送到的結果會被丟掉」）。
  4. 三支函式的 `Errors`、`Throttles`，以及任務服務的 `AsyncEventsDropped` 沒有異常。
  5. 以 `naver-readonly` 執行 `describe-stacks` 與 `list-exports`，`prod-photo-resources` 的輸出與帳戶的匯出都沒有 `PythonFunctionArn`（變更集不列輸出，所以要在部署之後確認）。
  6. 確認紀錄寫在這個 change 的 `tasks.md` 對應任務下方。
- **回復**：revert 這個 PR，並把後端版號改成比最新的 `backend-v*` tag 更新的 patch（3.0.2 之後沒有別的版本時是 3.0.3，在 `apps/backend` 執行 `uv version 3.0.3`；revert 之後檔案裡是 3.0.1，它已有 tag，沿用會被 Backend CD 略過，不要用 `uv version --bump patch`，見「標準回復」），Backend CD 就會以 3.0.1 的程式與模板部署，權限與匯出都會回來。這樣回復是安全的。
  - **要回到後端 3.0.0 以前（04 之前，照片函式還處理 `POST /api/photos` 與舊 action）要依序三步**：先 revert 這個 PR（讓 `PythonFunctionArn` 匯出與照片函式的權限回來）；再把 `prod-api-gateway` 回復到 `platform-v1.3.0`（05 之前，`POST /api/photos` 才會回到照片函式，做法見「平台的緊急回復」與「API Gateway 改接任務服務的部署」的「回復」）；最後才回復 Python。順序顛倒會失敗：這個 PR 還在時回復平台，`platform-v1.3.0` 的模板匯入已不存在的 `PythonFunctionArn`，部署會失敗。
  - **這個 PR 部署之後的兩條下限**（細節見「回復的下限」）：平台不能低於 `platform-v1.3.1`；`prod-photo-resources` 的映像不能低於 `backend-v2.5.0`，除了平台 1.3.1 寫下的理由（`backend-v2.4.1` 的任務服務與擷取 worker 對不上），還有照片函式已沒有任何 `jobs/*` 權限：`backend-v2.5.0` 之前的擷取 worker 直接讀寫 `jobs/`，會被 S3 以 `AccessDenied` 擋下。
- **範圍外**：記憶體用完的根本解法（#125）；`infra/platform/api-gateway.yaml` 檔頭「既有的 Python 路由」的說明（要改平台模板，就得 bump 平台版號，留給下一次平台變更）。

### Go 改經任務服務的部署順序（兩個 PR）

Go 原本自己以條件寫入讀寫 S3 的 `jobs/`，提交入口與背景 worker 各自判斷受理與期限。change `02-switch-go-to-job-service` 讓 Go 改經任務服務的六個寫入操作（`create`、`confirm_dispatch`、`reject_dispatch`、`claim`、`complete`、`fail`；操作由 change `01-add-job-service-write-operations` 新增，後端 `backend-v2.3.2` 起已正式上線）存取任務，任務規則只剩 Python 任務服務一份，`jobs/` 的寫入者只剩照片函式與任務服務。這件事分成兩個 PR（都是 Go 的 patch 版號），**必須依序合併與部署**，不能併成一個，也不能調換順序。目前的狀態：兩個 PR 都已正式部署並確認，這件事已完成。第一個 PR（Go 1.0.7，PR #169）在 2026-12-16 確認；第二個 PR（Go 1.0.8，PR #170）在 2026-12-17 確認，Go 角色從此沒有 S3 權限。

- 兩個 PR 都在 `backend-v2.3.2` 正式部署之後才合併：Go 呼叫的操作要先在任務服務上線。`prod-ai-parser` 也匯入 `prod-photo-resources` 的 `prod-JobServiceFunctionArn`，所以 `prod-photo-resources` 要先於 `prod-ai-parser` 存在（見「stack 之間的介面與建立順序」）。
- 同一次 stack 更新裡，函式的程式與角色的權限不保證同時生效；部署當下正在執行的舊 worker 還會直接讀寫 `jobs/`。所以 Go 角色要等第二個 PR 才收回 S3 權限。
- 第二個 PR 不必像打包服務拆分的第三個 PR 等 6 小時：Lambda 處理排隊中的非同步事件時，執行的是函式當下的程式，所以第一個 PR 部署後，排隊中的背景事件都由新程式（經任務服務）處理。只要等到部署當下還在執行的舊 worker 都結束：Go 函式的逾時是 360 秒，所以第一個 PR 正式部署並確認後，至少再過 6 分鐘才合併第二個 PR。
- 範圍外：照片函式仍直接讀寫 `jobs/`（#69）；API Gateway 模板與帳戶基礎模板都不用改（測試角色的權限邊界 `naver-test-boundary` 已允許呼叫 `test-*` 函式，正式部署角色已能改 `prod-ai-parser-*` 角色的內嵌政策）。這兩個 PR 都沒有新增資源，只修改 `prod-ai-parser` 的 `GoRole` 與 `GoFunction`。

1. **第一個 PR（Go 1.0.7）**：
   - 內容：Go 程式改經任務服務，刪除 S3 任務儲存（程式不再有 S3 用戶端，也不讀 `S3_BUCKET_NAME`）；`infra/ai-parser.yaml` 給 Go 角色呼叫任務服務的權限（Sid `InvokeJobService`，`lambda:InvokeFunction`，Resource 只有匯入的 `<環境>-JobServiceFunctionArn`），Go 函式多了環境變數 `JOB_SERVICE_FUNCTION_NAME`（同一個匯入）；當時**暫時保留** `ReadAndWriteJobObjects`、`CheckJobObjectExistence` 兩個 S3 Sid 與 `S3_BUCKET_NAME`，只為部署當下仍在執行的舊程式；第二個 PR 已把它們移除。
   - 合併前（這個 PR 改了模板，Deploy Test 又固定取 `main` 的模板，所以要先暫停 Deploy Test，本機用分支模板演練）：
     1. 以 Deploy Test 部署這個 PR 的分支，建置並推送它的映像（這時模板仍取自 `main`）。部署到測試環境的 Python 映像要是含六個寫入操作的 `backend-v2.3.2` 以後版本，否則所有 AI 提交都回 503。
     2. `gh workflow disable deploy-test.yml` 暫停 Deploy Test。
     3. 以 `naver-test-deployer` 在本機用分支上的 `infra/ai-parser.yaml` 與 `infra/params/test-ai-parser.json` 建立變更清單，說明後執行；`GoImageUri` 沿用剛部署的值，`AnthropicSecretArn` 不傳，沿用 stack 既有的值（做法見「本機部署測試環境」）。
     4. 對測試 API 跑 AI 情境：提交 → 輪詢到 `completed` → 打包下載；同一把 key 重送回同一個 ID 且只解析一次；同一把 key 換網址回 409；另送一篇一般任務（`POST /api/photos`）；閒置 15 分鐘後再提交一次（Go 與任務服務可能各冷啟動一次，超過 15 秒就停下來重新評估）。記下 Go 日誌 `job_service_call` 各操作的 `outcome` 與 `duration_ms`、Go 與任務服務的 `Init Duration`、`Duration`、`Max Memory Used`，並確認 Go 日誌群組沒有 `ERROR`、`panic`、`Task timed out`、`AccessDenied`，任務服務日誌群組沒有錯誤、`job_result_ignored` 與 `job_result_failed`。
     5. 預覽正式 stack 的變更清單（做法見下方）。
   - 合併後：Backend Go CD 部署正式環境並建立 `backend-go-v1.0.7`；`gh workflow enable deploy-test.yml` 恢復 Deploy Test，再以 Deploy Test 部署 `main`。用 `naver-readonly` 確認正式 Go 函式（`prod-ai-parser-go-photo-parser`）的環境變數名稱有 `JOB_SERVICE_FUNCTION_NAME`（只列名稱，不列值）；經擁有者同意後對正式 API 送一篇 AI 解析並輪詢到 `completed`（`create`、`confirm_dispatch`、`claim`、`complete` 這幾個寫入路徑第一次在正式環境實際執行）；並以 Logs Insights 確認部署後到確認時為止，Go 日誌群組的 `job_service_call` 沒有持續的失敗，任務服務日誌群組沒有錯誤，`job_result_ignored`（被丟掉的付費結果）與 `job_result_failed` 的查詢都是 0 筆，任務服務的 `Throttles`、`Errors`、`AsyncEventsDropped` 指標沒有異常（查詢與意義見「期限之後送到的結果會被丟掉」與 [`apps/backend-go/README.md`](../apps/backend-go/README.md) 的「任務服務客戶端」）。**第一個 PR 正式部署並確認之後，至少再過 6 分鐘，才能合併第二個 PR。**
2. **第二個 PR（Go 1.0.8）**：移除 `ReadAndWriteJobObjects`、`CheckJobObjectExistence`、`S3_BUCKET_NAME` 與提到儲存桶的註解，合約測試改成斷言 Go 角色沒有任何 S3 動作、模板沒有儲存桶名稱或 S3 ARN。合併後由 Backend Go CD 部署，部署後照第一個 PR 的做法確認。合併前的演練與合併後的確認做法同第一個 PR，變更清單只應修改 `GoRole` 與 `GoFunction`，更新後 Go 角色的內嵌政策沒有 S3 動作、函式沒有 `S3_BUCKET_NAME`，Go 日誌群組沒有 `AccessDenied`。

**預覽正式 stack 的變更清單**（兩個 PR 合併前各做一次）：做法與「任務服務拆分的部署順序（兩個 PR）」相同（也就是「打包服務拆分的部署順序（三個 PR）」的做法），只是對象換成 `prod-ai-parser`，包含以 CI 已通過、已包含最新 `main` 的 head commit 建立乾淨的 worktree（`git worktree add --detach`）、記錄 `git rev-parse HEAD`，前置確認與理由見「打包服務拆分的部署順序（三個 PR）」。經擁有者同意後暫時啟用 `naver-prod-deployer`（見「本機操作身分」），在那個 worktree 裡，用該 commit 的模板、正式參數檔、正式執行角色，以及正式函式目前使用的映像，對 `prod-ai-parser` 建立一份**不執行**的變更集。逐項向擁有者說明後刪除，再停用 `naver-prod-deployer` 並確認金鑰狀態是 `Inactive`，最後才合併：

```bash
export AWS_PROFILE=naver-prod-deployer
export AWS_REGION=ap-northeast-1

# 這個 PR 的 head commit（完整 SHA）；先確認它的 CI 已經通過
PREVIEW_COMMIT="$(gh pr view <PR 編號> --json headRefOid --jq .headRefOid)"

(
  set -euo pipefail
  WORK_DIR="$(mktemp -d)"
  PREVIEW_DIR="$WORK_DIR/preview"
  trap 'git worktree remove --force "$PREVIEW_DIR" 2>/dev/null || true; rm -rf "$WORK_DIR"; git worktree prune' EXIT

  # PR 分支必須已包含最新的 main：CI 測的是「PR 合併進 main 的結果」，head 少了 main 後來的變更時，預覽的模板就和合併後部署的內容不同
  git fetch --quiet origin
  # 先確認本機有這個 commit：不在本機時 merge-base 也會失敗，訊息會誤報成「沒有包含 main」
  git cat-file -e "${PREVIEW_COMMIT:?請先設定 PREVIEW_COMMIT}^{commit}" 2>/dev/null \
    || { echo "本機沒有 commit $PREVIEW_COMMIT：fork 的 PR 先執行 git fetch origin pull/<PR 編號>/head" >&2; exit 1; }
  git merge-base --is-ancestor origin/main "$PREVIEW_COMMIT" \
    || { echo "PR 分支還沒包含最新的 main：先把 main 合併進 PR 分支（或 rebase），等 CI 重跑通過再預覽" >&2; exit 1; }

  # 以 commit 建立乾淨的 worktree（--detach：不建立也不移動分支），不會用到工作目錄裡還沒提交或還沒通過 CI 的改動
  git worktree add --detach "$PREVIEW_DIR" "$PREVIEW_COMMIT"
  # 記下實際預覽的 commit
  echo "預覽的 commit：$(git -C "$PREVIEW_DIR" rev-parse HEAD)"

  AWS_ACCOUNT_ID="$(aws sts get-caller-identity --query Account --output text)"
  PROD_EXEC_ROLE_ARN="arn:aws:iam::${AWS_ACCOUNT_ID}:role/naver-cfn-exec-prod"

  # 正式函式目前使用的映像（stack 參數 GoImageUri，帶 digest），沿用它才不會把映像更新也混進變更清單
  CURRENT_IMAGE_URI="$(aws cloudformation describe-stacks --stack-name prod-ai-parser \
    --query "Stacks[0].Parameters[?ParameterKey=='GoImageUri'].ParameterValue | [0]" --output text)"

  jq --arg image "$CURRENT_IMAGE_URI" \
    '. + [{ParameterKey: "GoImageUri", ParameterValue: $image}]' \
    "$PREVIEW_DIR/infra/params/prod-ai-parser.json" > "$WORK_DIR/ai-parser.params.json"

  # 只建立變更集，不執行（--no-execute-changeset）；AnthropicSecretArn 不傳，沿用 stack 上的現值
  aws cloudformation deploy --stack-name prod-ai-parser \
    --template-file "$PREVIEW_DIR/infra/ai-parser.yaml" \
    --parameter-overrides "file://$WORK_DIR/ai-parser.params.json" \
    --capabilities CAPABILITY_NAMED_IAM --role-arn "$PROD_EXEC_ROLE_ARN" \
    --no-execute-changeset
)

# 逐項檢視（輸出會顯示變更集的 ARN）；說明完畢後刪除
aws cloudformation describe-change-set --change-set-name <變更集 ARN> \
  --query 'Changes[].ResourceChange.[Action,LogicalResourceId,ResourceType,Replacement]' --output table
aws cloudformation delete-change-set --change-set-name <變更集 ARN>
```

- **第一個 PR 預期**：只修改 `GoRole`（多了 `InvokeJobService`）與 `GoFunction`（多了環境變數 `JOB_SERVICE_FUNCTION_NAME`）；沒有任何資源被替換（`Replacement` 欄不是 `True`，也不是 `Conditional`）。
- **第二個 PR 預期**：只修改 `GoRole`（移除 `ReadAndWriteJobObjects` 與 `CheckJobObjectExistence`）與 `GoFunction`（移除 `S3_BUCKET_NAME`）；沒有替換。刪除變更集後，stack 沒有其他變更集。
- 清單出現預期以外的項目、或有任何替換時，不要合併，先找出原因。

**回復方式**：

- 第二個 PR 部署後出問題：revert 第二個 PR，並依「標準回復」bump Go 版號部署，Go 角色拿回 S3 權限與 `S3_BUCKET_NAME`；Go 程式不變，仍經任務服務。
- 第一個 PR 部署後出問題：**要先 revert 第二個 PR（如果已經合併），再 revert 第一個 PR，順序不能反**，每次都依「標準回復」bump Go 版號部署。第一個 PR 被 revert 時，Go 回到舊程式、直接讀寫 `jobs/`，需要第二個 PR 收回的 S3 權限；順序顛倒的話，舊程式會在沒有 S3 權限的情況下讀寫任務而失敗。這兩個 PR 都沒有新增資源，所以 revert 之後不會有資源留在帳戶裡。
- **第一個 PR 上線後，後端（Python）不能回復到 `backend-v2.3.2`（change 01 完成的版本）之前**：`backend-v2.3.0` 以前沒有寫入操作，任務服務會把 Go 呼叫的操作當成無法辨識的請求，所有 AI 提交都回 503；非同步送出的 `complete` 與 `fail` 也被當成無法辨識的請求，而這些版本不印 `job_result_ignored`，也不印 `job_result_failed`，付費解析的結果會被默默丟掉，任務在期限後變成逾時失敗，Go 的 `job_service_call` 只會記 `queued`。`backend-v2.3.1` 已有寫入操作，但不印 `job_result_failed`，`job_result_ignored` 在 `not_processing` 時也不帶 `status`，被丟掉的付費結果查不出來，所以也不用它。要退得更早，必須先把 Go 回復到沒有呼叫任務服務的版本（見上一項）。見「回復的下限」。

### 非同步呼叫設定的部署（兩個 PR）

change `set-event-invoke-config`（#203）替四支會收到非同步事件的函式，在模板明確設定 Lambda 的非同步呼叫設定（`AWS::Lambda::EventInvokeConfig`，套用在 `$LATEST`）。以前四支函式都沒有這個設定，沿用 Lambda 的預設：函式以錯誤結束時再重試 2 次，事件在佇列最多保留 6 小時。

| 模板 | 設定 | 函式 | 收到的非同步事件 | 重試次數 | 事件最長保留時間 |
| --- | --- | --- | --- | --- | --- |
| `infra/photo-resources.yaml` | `PythonEventInvokeConfig` | 照片函式（擷取 worker） | 任務服務派送的擷取工作 | 2 | 480 秒（任務期限 `SUBMISSION_LIFETIME_SECONDS`） |
| `infra/photo-resources.yaml` | `PackagerEventInvokeConfig` | 打包服務函式 | 打包服務派給自己的打包工作 | 2 | 180 秒（打包期限 `PACKAGE_LIFETIME_SECONDS`） |
| `infra/photo-resources.yaml` | `JobServiceEventInvokeConfig` | 任務服務函式 | 兩個 worker 送來的 `complete` 與 `fail` | 2 | 480 秒（任務期限） |
| `infra/ai-parser.yaml` | `GoEventInvokeConfig` | Go 函式 | Go 派給自己的 AI 解析工作 | 2 | 480 秒（任務期限） |

- 重試次數和 Lambda 的預設相同。保留時間縮短成各自處理的工作的期限：事件在任務或打包建立之後才排進佇列，所以事件待滿期限時，工作一定已經逾期，丟掉不改變結果（狀態查詢會把逾期的工作記為失敗）。被丟掉的事件算進各函式的 `AsyncEventsDropped`；不設定失敗時的轉送目的地。
- 兩個期限常數在 Python 原始碼（`apps/backend/src/jobs/service.py`、`apps/backend/src/packager/service.py`）。合約測試（`infra/contract/shared/event_invoke_config_test.go`、`infra/contract/aiparser/event_invoke_config_test.go`）以文字讀這兩個常數，要求保留時間相等；改了期限就要同步改兩個模板。
- 設定沒有刪除政策：從模板移除並更新 stack 時，設定就從函式上移除，回到 Lambda 的預設。

1. **第一個 PR（#217，2026-12-20 合併，不升版號）**：帳戶基礎模板的三個 statement 加 `lambda:*FunctionEventInvokeConfig`，讓兩個 CloudFormation 執行角色能管理各自環境函式的非同步呼叫設定。合併後由擁有者在本機部署帳戶基礎 stack（見「部署帳戶基礎 stack」最後一點），並在同一段時間以 `naver-prod-deployer` 查八支函式有沒有模板之外的既有設定。
2. **第二個 PR（後端 3.1.3、Go 1.0.12）**：兩個模板新增四個設定，加上合約測試與文件。**要在帳戶基礎 stack 部署之後才部署**：順序反過來時，CloudFormation 建立設定會因執行角色沒有權限而失敗，stack 回到更新前的狀態（不影響現有資源）；部署帳戶基礎 stack 之後，在失敗的 run 選「Re-run failed jobs」。
   - 合併前（這個 PR 改了模板，Deploy Test 又固定取 `main` 的模板，所以要先暫停 Deploy Test，本機用分支模板演練）：
     1. 以 Deploy Test 部署這個 PR 的分支，建置並推送它的映像（這時模板仍取自 `main`）。
     2. `gh workflow disable deploy-test.yml` 暫停 Deploy Test。
     3. 以 `naver-test-deployer` 在本機用分支上的 `infra/photo-resources.yaml` 更新 `test-photo-resources`、用 `infra/ai-parser.yaml` 更新 `test-ai-parser`，先建立變更清單、說明後執行；映像參數沿用剛部署的值，其他受保護的值沿用 stack 既有的值（做法見「本機部署測試環境」）。變更清單預期：`test-photo-resources` 有三個設定是 Add，`test-ai-parser` 有一個設定是 Add，沒有任何資源被替換。
     4. 以 `aws cloudformation describe-stack-resources --profile naver-readonly` 確認 `test-photo-resources` 有三個、`test-ai-parser` 有一個 `AWS::Lambda::EventInvokeConfig`，狀態都是 `CREATE_COMPLETE`；設定本身的值由合約測試保證（`naver-readonly` 沒有 `lambda:ListFunctionEventInvokeConfigs`，2026-12-20 實測）。再對測試 API 各跑通一篇一般任務、一篇 AI 任務與一次打包（任務與打包都是 `completed`）。
   - 合併後：Backend CD 與 Backend Go CD 部署正式環境，並建立 `backend-v3.1.3` 與 `backend-go-v1.0.12`；變更集預期 `prod-photo-resources` 三個設定是 Add、三支函式是 Modify（映像），`prod-ai-parser` 一個設定是 Add、`GoFunction` 是 Modify（映像），沒有 `Replacement: True`。`gh workflow enable deploy-test.yml` 恢復 Deploy Test，再以 Deploy Test 部署 `main`。以 `describe-stack-resources --profile naver-readonly` 確認正式的 `prod-photo-resources` 有三個、`prod-ai-parser` 有一個設定是 `CREATE_COMPLETE`，經擁有者同意後，正式環境各跑通一篇一般任務、一篇 AI 任務與一次打包。

**回復方式**：revert 第二個 PR，依「標準回復」bump 後端與 Go 的 patch（兩條線各自部署；revert 後檔案裡的版號比已發布的低，要明確指定新版號）。設定部署後就從函式上移除，回到 Lambda 的預設（重試 2 次、事件最多保留 6 小時）。帳戶基礎 stack 的權限不必收回；真的要收回，要先確認兩個模板都已經沒有這些設定，否則之後移除設定的 stack 更新會因權限不足失敗。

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
- **`test-photo-storage` 必須已經存在**：Deploy Test 不檢查 stack 是否存在，不存在時 `deploy` 會嘗試建立。測試 bucket 的名稱與 `WebOrigin` 都只存在 stack、不由 Deploy Test 傳入，所以 stack 被刪除之後不要讓 Deploy Test 重建它：會建立一個新的空 bucket（名稱由 CloudFormation 產生）而且沒有 CORS，兩個測試函式也會改用它。重建的做法見「本機部署測試環境」與「刪除測試 stack」。
- 執行摘要只寫三樣東西：commit SHA、兩個映像的 digest、四個 stack 的狀態。workflow **不讀取測試 API 的 ID 或網址**，也不把它們放進 `env:` 或步驟輸出（公開的 Actions log 看得到）。
- 從功能分支執行（`--ref <功能分支>`）時，`deploy` job 會被 `test` environment 的部署分支規則擋下，拿不到 OIDC token；`build` job 仍會執行，但它沒有 AWS 權限。

### Web CD：部署 GitHub Pages 並建立 tag 與 Release

Web CD 的檔案（`web-cd.yml`）只有觸發條件、來源條件、workflow 層級的權限與 `concurrency`、版號關卡（`version` job），以及兩個呼叫 job；建置與部署網站的步驟在 `deploy-pages.yml`，建立 tag 與 Release 的步驟在 `release-component.yml`（兩個都是可以被別的 workflow 呼叫的 workflow，呼叫關係見上面的「Web CD 只有兩層巢狀」）。**網站只有 Web CD 這一條路徑會上線**：push 到 `main` 本身不會部署，`deploy-pages.yml` 只接受 `workflow_call`、沒有手動執行的入口，因為手動執行會繞過版號關卡，讓沒有對應 tag 的內容上線。**Web 沒有 CloudFormation stack，也沒有映像**，所以下面的「部署內容」指網站的檔案，「部署」指部署網站（GitHub Pages）。

來源檢查與 Backend CD 相同：`version`、`pages`、`release` 三個 job 都套用上面「CD 只部署 main 上由 push 觸發的 commit」的四個來源條件與 `main` 祖先確認（確認步驟在 `version` job、`deploy-pages.yml` 的 `build` job 與 `release-component.yml` 的 `release` job）。

workflow 層級權限是 `{}`，各 job 只宣告自己需要的權限，三個 job 依序執行：

1. **version**（`ubuntu-latest`，只有 `contents: read`，不引用任何 secret、不安裝套件、不執行 repo 裡的程式）：checkout `head_sha`；由 `Verify commit is on main` 取得一次 `main` 確認 commit 位於 `main`；宣告部署內容（見下）；版號步驟讀取 `apps/web/package.json` 頂層的 `version`，以一次 `git fetch` 同時取得 `main` 與所有 tag 並記下 `main` 的 commit SHA（`main_sha`），作為這個 job 版號檢查與內容檢查共同依據的唯一一次取得，再檢查 `web-v<version>` tag 是否已存在；接著用 Node.js 讀一次同一個版號交叉比對，兩種讀法的結果不同就失敗，不建置也不部署。版號必須寫成頂層、縮排兩個空白、雙引號的 `"version": "X.Y.Z"`（Prettier 格式化後就是這個寫法），讀不到或不是三段數字也會失敗。tag 已存在就略過（見下面「版號沒有 bump 時」）；tag 不存在才是要部署：版號與部署內容都對同一個 `main_sha` 判斷（版號必須等於該快照宣告的版號，內容步驟不再取得 `main`，直接用同一個 `main_sha` 比對部署內容），不符就失敗。這個版號關卡的步驟和 `deploy-component.yml` 的 `build` job 逐字相同（只多了宣告部署內容與 Node.js 交叉比對兩步），由 `infra/contract/workflows` 的測試確認，所以和另外三條發版線用同一套判斷與訊息。
2. **pages**（呼叫 `deploy-pages.yml`）：`version` 沒有略過才執行。它的 `build` job（`contents: read`、`packages: read`）建置 Web CI 驗證過的那個 commit（不是 `main` 當下最新的 commit），組成 Pages artifact；`deploy` job（只有 `pages: write` 與 `id-token: write`，宣告 `environment: github-pages`，不 checkout、不執行 repo 的程式）部署到 GitHub Pages。
3. **release**（呼叫 `release-component.yml`，只有 `contents: write`）：`pages` 成功才執行；在已部署的 commit 上建立 `web-v<version>` tag 與 Release「Web v<version>」，Release Notes 涵蓋 `apps/web` 自上一個 `web-v` tag 以來的 commit，建立 tag 之前再比對一次部署內容和 `main`。

`pages` 失敗時 `release` 不會執行，所以不會建立 tag 與 Release，網站維持原本的內容。保證是單向的：**每個 `web-v` tag 都對應一次成功的部署**，但最新的 `web-v` tag 不一定是線上版本。`pages` 成功、`release` 失敗時（例如建立 tag 前的比對失敗），新網站已經上線，最新的 tag 仍指向上一版。要確認線上是哪個 commit，看最後一次 `pages` 成功的 Web CD run：它的「pages / Build Pages artifact」裡 `Verify commit is on main` 印出的完整 SHA 就是線上網站的 commit；不要只看 tag。

**任何 Web 修改都要 bump `apps/web/package.json` 的版號才會上線**：沒有 bump 的修改合併後，Web CD 會略過，網站不更新。這裡的「Web 修改」指部署內容：`apps/web` 整個目錄，扣掉 `apps/web/src/__tests__`（測試檔）、`apps/web/CLAUDE.md` 與 `apps/web/.env.example`，這三處不會進到建置結果，只改它們不需要 bump。`vite.config.ts`、`package.json`、`pnpm-lock.yaml`、`.npmrc`、`.node-version`、`tsconfig.json`、`index.html`、`public/` 與 `src/`（測試除外）都算部署內容；只改 `vite.config.ts` 裡的測試設定也會被當成部署內容的變更，這是保守的取捨：漏算會讓修正永遠不上線，多算只會多一次提醒。

**版號沒有 bump 時**（`web-v<version>` tag 已存在）：`pages` 與 `release` 都略過，Web CD 仍是成功（綠色），網站內容不變。這種 run 的註記（Annotations）會有：

- notice：說明這次略過，並註明自該 tag 以來 `apps/web` 有沒有變更（幾個 commit）。這個 notice 以整個 `apps/web` 計算，測試、`CLAUDE.md` 等不算部署內容的變更也會算進去；有沒有還沒上線的網站修改，看下一項 warning。
- warning（部署內容在 tag 之後有變更）：列出和 tag 不同的檔案，代表這些變更還沒部署，要再 bump 版號才會上線。只改測試、`CLAUDE.md` 或 `.env.example` 時不會有這個 warning。
- warning（`main` 宣告的版號還沒有 tag）：那個版號可能還沒部署；判斷與處理方式和 Backend CD 的同一個 warning 相同（見「Backend CD」的「略過的 run 可能帶 warning」與「較新版號的 CD run 若被取消，要重跑它」）。

**同一個版號的修正**：規則和另外三條發版線相同（細節見「Backend CD」的「失敗時」，看到失敗時怎麼確認也寫在那裡），差異只有兩點：部署內容是網站的檔案；Web 沒有 `deploy` job 那一道比對（`deploy-pages.yml` 建置前只確認 commit 位於 `main`，不再比對部署內容），所以比對點是 `version` job 的建置前，以及 `release-component.yml` 建立 tag 之前，共兩道，不是三道。

- 版號已有 tag：部署內容的修正要再 bump 才會上線，略過的 run 以 warning 列出還沒部署的檔案。
- 版號還沒有 tag：沿用同一個版號，由改了部署內容的較新 commit 的 run 部署並建立 tag。較舊 commit 的 run 會在 `version` job 的 `Verify deployed content matches main` 失敗，不建置、不部署、不建立 tag；較新的修正若是在較舊 run 部署網站期間才合併，較舊的 run 則在 `release-component.yml` 建立 tag 之前的 `Verify deployed content still matches main before release` 失敗：網站已是較舊 run 的內容，但不建立 tag，由較新 commit 的 run 接著部署並建立 tag。不要重跑較舊的 run，重跑同樣會失敗。
- 只有在較舊 commit 的 run 建立 tag 前的最後一次比對之後才合併的修正，會被略過並以 warning 列出，這時要再 bump。

**重新部署要重跑 Web CD**：push 不會直接部署，`deploy-pages.yml` 也沒有手動執行的入口，要讓網站上線或重新部署，都走 Web CD。

- 暫時性的失敗（網路、GitHub Pages 暫時不可用、LKAIKit 暫時不可用）：到那次 Web CD 的 run 頁面選「**Re-run all jobs**」。`version` 會重新判斷版號關卡（tag 是否已存在、版號是否仍是 `main` 宣告的版號、部署內容是否仍等於 `main`），通過才建置、部署，再建立 tag 與 Release。`pages` 成功、只有 `release` 失敗時（網站已更新、沒有 tag）也一樣，會再部署一次相同的網站內容，再補上 tag 與 Release。
- 沒有 tag 時不要選「Re-run failed jobs」：它不會重跑已成功的 `version`，會沿用第一次執行的判斷。例如 run A 的部署失敗之後，run B 已部署並發布了較新的版本，這時只重跑 A 失敗的 job，會把 A 的內容蓋回網站。所以 `deploy-pages.yml` 的 build 與 deploy 的第一步都會確認版號關卡是這次執行做的判斷（`version` job 傳入的 `version_run_attempt` 等於這次的 `github.run_attempt`），不是就失敗並要求改選「Re-run all jobs」，網站與 tag 都不變。只有 `release` 失敗而沒有 tag 時，只重跑 release 一樣會被 `Refuse a re-run of only the release` 拒絕（若拿不到 `pages` 的輸出，則在更前面的 `Validate release inputs` 失敗），不建立 tag，請改選「Re-run all jobs」。
- `release` 失敗時，先看這個版號的 tag 與 Release 是否已存在（`git ls-remote --tags origin web-v<版號>` 與 `gh release view web-v<版號>`；只有拒絕只重跑 release 的變更合併之前觸發的舊 run，才需要照「Backend CD」的「失敗時」的「只重跑 release 之前，先核對 stack 目前部署的內容、tag 與 Release」核對線上網站的 commit，也就是最後一次成功的 `pages` job 中 `Verify commit is on main` 印出的完整 SHA）：
  - 沒有 tag：照上面選「Re-run all jobs」。`main` 這時若已宣告較新的版號，重跑會在 `version` 因版號不是 `main` 宣告的版號而失敗，這個版號就不會有 tag 與 Release：網站會由較新版號的 run 部署並建立它的 tag，和另外三條發版線的「舊版號不會有 tag 與 Release」相同，不要自行補 tag。
  - 已有 tag、缺 Release：共用的 `create-release` 先推送 tag 再建立 Release，兩步之間失敗時會這樣。這時選「Re-run all jobs」會在 `version` 因 tag 已存在而略過，補不回 Release；**先選「Re-run failed jobs」**，`release-component.yml` 的 `Check existing release tag` 會確認遠端 tag 指向這次部署的 commit、略過拒絕判斷與內容比對，由 `Create release for existing tag` 以 `--verify-tag` 自動補建 Release（不重新部署、不移動 tag）。若因為 `Validate release inputs` 拿不到 `pages` 傳出的執行次數而失敗，或超過初次執行 30 天已無法重跑，才改手動補建：先確認遠端 tag 指向那次 Web CD 實際建置的 commit（run 頁面顯示的 commit 可能是 `main` 較新的 commit，要以那次 run 的「pages / Build Pages artifact」裡 `Verify commit is on main` 印出的完整 SHA 為準），再以 `gh release create web-v<版號> --verify-tag --title "Web v<版號>" --notes-file <Release Notes 檔案>` 補建 Release（`--verify-tag` 讓 tag 不存在時直接失敗，不會另外建立 tag）；不重新部署、不移動 tag。
- **切換時確認沒有舊的 Deploy Pages run 還在進行**：合併這個流程的 PR 之前，確認沒有排隊、等待或執行中的 Deploy Pages run（`gh run list --workflow deploy-pages.yml` 列出的每個 run 的狀態都要是 `completed`）；有的話等它結束再合併，否則它可能在新的 Web CD 部署並建立 tag 之後，才把舊內容部署上去。
- **不要重跑切換前的 Deploy Pages run**：改成這個流程之前，由 push 觸發的 Deploy Pages run 仍留在 Actions 頁面，可以重跑。它們沿用舊的 workflow 檔，不經過版號關卡，用的是舊的 concurrency group `pages`（不和 `web-cd` 互斥），重跑會把當時的舊內容部署上去；之後重跑新的 Web CD 也會因 tag 已存在而略過。誤重跑而網站倒退時，bump 新的修補版，經 PR 合併，由 Web CD 部署。
- 重跑只適用版號還沒有 tag 的 run：tag 已存在時（例如 `release` 已成功），重跑會因 tag 已存在而略過，不會部署任何東西，所以**不能當成回復方式**。已經上線的網站要再修正（包含回復成舊內容）時，修正後 bump 版號，經 PR 合併，由 Web CD 部署。
- 接線錯誤（例如漏傳 secret、輸入名稱打錯）：重跑沿用原本那次執行的 workflow 檔（巢狀呼叫的 `./.github/workflows/...` 也取自同一個 commit），把修正合併到 `main` 之後重跑舊的 run 仍會用錯誤的接線，要讓含修正的 commit 觸發新的 Web CD run。Web CD 由 Web CI 觸發，而 Web CI 只在 `apps/web/**`、`contracts/job/**` 或 `web-ci.yml` 變動時執行，所以只改 `web-cd.yml`、`deploy-pages.yml` 或 `release-component.yml` 的修正，合併後不會自動觸發 Web CD：要在同一個 PR 一併放進會觸發 Web CI 的變動（例如 bump 版號），或等下一個改到 `apps/web/**` 或 `contracts/job/**` 的 commit 合併，它的 Web CD run 才會載入修正。版號還沒有 tag 時不必再 bump，新的 run 照常通過版號關卡、部署並建立 tag；`release` 失敗而網站已更新的情況，新的 run 會以修正 commit 再部署一次相同的網站內容，tag 建在修正 commit 上。

**建置網站用的 `VITE_API_BASE_URL` 與 `VITE_API_STAGE` 是 repo 的 secret**：`pages` job 以指名方式傳入 `deploy-pages.yml`（不使用 `secrets: inherit`，發版用的 `LKAI_*` 不會交給建置網站的程式）。它們不在 repo 裡，部署內容的比對看不到，改了 secret 也不會觸發任何 run：**改了這兩個 secret 要重新發版（bump 版號，經 PR 合併）才會生效**，已發布的版號重跑會因為 tag 已存在而略過，不會用新的值重新建置。`deploy-pages.yml` 把兩個 secret 宣告成必填，但 `required: true` 只檢查有沒有傳入、不檢查值（repo 的 secret 沒有設定時傳入的是空字串），所以 build job 在安裝套件之前以 `Require API settings` 步驟確認兩者都有值：缺任何一個就失敗，錯誤訊息只列缺少的名稱，不建置、不部署、不建立 tag。設定好之後到那次 Web CD 的 run 頁面選「Re-run all jobs」即可（這時版號還沒有 tag）。

**共用訊息的對應**：`release-component.yml` 的錯誤訊息由四條發版線共用：拒絕只重跑 release（`Refuse a re-run of only the release`）與建立 tag 前比對步驟（`Verify deployed content still matches main before release`）的可重跑錯誤都要求在 run 頁面選「Re-run all jobs」；遠端 tag 讀取失敗（`Check existing release tag` 的 `git ls-remote`）會要求先確認 tag 是否已存在，已存在時選「Re-run failed jobs」，不存在時改選「Re-run all jobs」；Release 讀取失敗（已確認 tag 指向這次部署的 commit）則要求排除原因後選「Re-run failed jobs」。這套訊息對四條線都適用：Web 沒有 tag 時選「Re-run all jobs」，已有 tag、只缺 Release 時先選「Re-run failed jobs」，只在 `Validate release inputs` 拿不到 `pages` 輸出（或超過 30 天）時改人工補建。

**concurrency**：workflow 層級的 `concurrency` 與 Platform CD 同一個寫法。合格的 run（Web CI 成功、由 push 觸發、來自本 repo、分支是 `main`）放進 group `web-cd`；不合格的 run（fork 的 PR、手動觸發的 Web CI、`main` 上失敗的 Web CI）以 `run_id` 各自放進 `web-cd-skipped-<run_id>`，不會取代等待中的合法部署。`cancel-in-progress` 是 `false`，不取消進行中的部署（取消到一半的 GitHub Pages 部署與發版，風險比等待更高）。`web-cd` 和 `backend-cd`、`backend-go-cd`、`platform-cd` 都不同，四條發版線各自排隊、互不等待；`deploy-pages.yml` 與 `release-component.yml` 不設 `concurrency`，避免和呼叫端的 group 互相卡死。同一個 group 同時只有一個執行中與一個等待中的 run，較新的等待 run 會取代較舊的；被取代而取消的 run 若剛好是 `main` 目前宣告的版號，沒有任何 run 會部署它，要到 Actions 頁面重跑那個 run（見「Backend CD」的「較新版號的 CD run 若被取消，要重跑它」）。所以合併 bump 版號的 PR 之後，確認 `main` 宣告的版號有對應的 `web-v` tag 與 Release。

**Node 與 pnpm 的版本只寫一處**：Node 的主版號寫在 `apps/web/.node-version`，pnpm 的版本寫在 `apps/web/package.json` 的 `packageManager`；Web CI 與 `deploy-pages.yml` 都從這兩個檔案讀，不在 workflow 裡寫版本。要升級 Node 或 pnpm 只改這兩處；它們都在 `apps/web` 底下，算部署內容，要 bump 版號才會上線。

### 一致性檢查（`infra/contract`）

`infra/contract` 是獨立的 Go 模組，用 `gopkg.in/yaml.v3` 的 Node API 解析模板（保留 `!Ref`、`!If`、`!Sub`、`!ImportValue` 等簡寫），檢查的寫法是解析後的結構斷言，不比對原始文字排版，也不連線 AWS 或 GitHub。依性質分成幾個子套件。Infra CI 在 `infra/**`、workflow 或 cfn-lint 的 action 變更時執行整個模組（`go test -race -count=1 ./...`），所以每個子套件都有 Infra CI 把關；Backend CI、Backend Go CI 與 Platform CI 另外在各自的路徑變更時，執行根套件、自己部署的模板對應的子套件，以及讀取它們的其他發版線的檢查，作為部署前的關卡（後端 3.0.6 起，Backend CI 與 Backend Go CI 也執行整個 `platform`：只改 photo-resources 或 AI 解析器模板的 export，或只改 Go 的 `agentPhotoPath` 時，在 Backend CD、Backend Go CD 部署前就被擋下）：

| 子套件 | 檢查內容 | 由誰執行 |
| --- | --- | --- |
| `infra/contract`（根套件） | 各子套件共用的載入與求值工具本身：模板與參數檔的載入（保留 `!Ref`、`!If` 等簡寫標籤，拒絕未知標籤、重複的鍵、錨點與合併鍵）、條件求值、依參數化簡 `!If` 與資源求值、內建函式簡寫的辨識、workflow 載入、repo 路徑；以及 `shared` 與 `platform` 共用的檢查邏輯（模板在各環境的取值與化簡 `EnvironmentView`，含 `Fn::Sub`；取值輔助；公開入口偵測；帳號 ID 偵測），和 `shared`、`platform`、`aiparser` 三者共用的刪除政策分類表與檢查，它們自己的測試只在這裡做一次（`TestDeletionClassificationTable`、`TestPublicEntryDetectorFindsKnownPatterns`）；這些工具出錯會讓所有子套件的檢查失真，所以也要執行測試 | Infra CI（`./...`）；Backend CI、Platform CI 與 Backend Go CI 因它變動而觸發（`push` 與 `pull_request` 都是），分別執行 `. ./shared ./platform`、`. ./platform` 與 `. ./aiparser ./platform`，三條發版線的 CI 都會執行根套件 |
| `infra/contract/shared` | photo-resources 模板（照片服務）：不含 Go 資源、沒有 bucket（沒有 `AWS::S3::Bucket`，bucket 屬性的檢查在 `platform`）、輸出只有 `PackagerFunctionArn` 與 `JobServiceFunctionArn`（照片函式不匯出 ARN）、沒有參數 `PhotoBucketName` 與 `WebOrigin`，打包服務函式與任務服務函式的 `S3_BUCKET_NAME` 與 S3 權限的 ARN 都以 `Fn::ImportValue` 匯入 `<環境>-PhotoBucketName`（照片函式沒有 `S3_BUCKET_NAME`），而且這個名稱由 `infra/platform/photo-storage.yaml` 匯出（為此只讀它的輸出與 bucket 名稱，不檢查它的其他內容）、沒有 `EnableAiParser`／`AiParserEnabled`、打包服務函式一律有 `IMAGE_HOSTS`（值是三個核准主機，直接寫成純文字字面值，不能用 `Fn::If` 等內建函式），照片函式與任務服務函式沒有 `IMAGE_HOSTS`、`JOB_SERVICE_FUNCTION_NAME` 只在打包服務函式與照片函式（值都是任務服務函式的 `Ref`，任務服務函式自己沒有）、照片函式的受管政策與角色只能呼叫同一個 stack 的任務服務（Sid `LambdaJobServiceInvoke`，含不帶版本與 `:*` 兩個 ARN），沒有任何 S3 動作與其他函式（`TestPhotoFunctionRoleAllowsOnlyJobServiceInvoke`；`packages/*` 的權限只在打包服務的角色）、任務服務的角色只能呼叫同一個 stack 的照片函式（Sid `LambdaExtractionInvoke`，兩個 ARN 都由名稱組成，不能用 `Ref`、`Fn::GetAtt` 指向照片函式）且 S3 只有 `jobs/*` 與儲存桶列舉、任務服務函式的環境變數 `EXTRACTION_FUNCTION_NAME` 是照片函式的名稱（只有任務服務函式有）、打包服務的角色沒有任何 `jobs/*` 的 S3 動作（任務只經任務服務讀取）、沒有任何資源用到 `s3:HeadObject` 或忽略 cfn-lint 規則、刪除政策分類、自呼叫權限（只有打包服務）、export 名稱、權限邊界條件、正式環境沒有公開入口（Function URL、principal 為 `*` 的呼叫權限）、兩個參數檔不含帳號 ID 與 `PhotoBucketName` | Backend CI 的模板檢查 job（`./shared`）與 Infra CI（`./...`） |
| `infra/contract/platform` | **照片儲存模板**（`infra/platform/photo-storage.yaml`，檔案是 `photo_storage_test.go`）：只放 S3 資源（不放函式與 IAM）、bucket 的屬性（加密含禁止 SSE-C、擁有權、公開存取封鎖、CORS；兩個環境的版本控制都是 `Suspended`、生命週期都剛好三條規則 `expire-jobs`、`expire-packages`、`clean-up-old-versions`，模板沒有 `Mappings` 與條件 `ExpireTemporaryPackages`）、刪除政策分類與正式環境保留資料、沒有帳號識別值、輸出與 export 名稱（`<環境>-PhotoBucketName`）、參數檔（正式檔含 `naver-blog-download-jobs`，測試檔只有 `Environment`）、沒有公開入口。**API Gateway 模板**（`infra/platform/api-gateway.yaml`）：沒有 `EnableAiParser`／`AiParserEnabled`、AI 路由資源在兩個環境一律建立且 stage 依賴它、正式 CORS 只允許 GitHub Pages 的來源（`https://leoho0722.github.io`，不得是 `*`、不得帶路徑或結尾斜線），允許的方法剛好是 `GET`、`POST`、`OPTIONS`，標頭（含 `idempotency-key`）不變、沒有 `OPTIONS` 路由、AI 路由的 `RouteSettings` 只在正式存在且 stage 其他節流不變、路由與整合都掛在同一份模板的 API、匯入的 export 名稱符合命名規則（只匯入任務服務、打包服務與 Go 函式三個函式的 ARN，平台 1.3.1 起不再匯入照片函式的）、`POST /api/photos` 的整合 `PhotosIntegration` 的 `DependsOn` 要含它自己的呼叫權限 `PhotosInvokePermission`（`TestAPIGatewayPhotosIntegrationWaitsForInvokePermission`，兩個環境都檢查）、刪除政策分類、正式環境沒有公開入口（`ANY` 路由、`$default` 路由、principal 為 `*` 的呼叫權限）、參數檔不含帳號 ID；AI 路由的 `RouteKey`（`POST ` 加路徑）與呼叫權限的路徑，取自 `apps/backend-go/http.go` 的常數 `agentPhotoPath`（`go_handler_path_test.go` 以 `go/parser` 讀原始碼，不寫死 `/api/photos/agent`；找不到這個常數、或它的值不是單一個字串字面值時，整個套件在 `TestMain` 印出指出檔案與常數的訊息後失敗，不略過，`TestReadGoStringConstant` 有固定原始碼的案例）。另有三個對照測試。`TestAPIGatewayImportsMatchExportedNames`：對 `test`、`prod` 各以自己的參數檔求出有效的匯入與 export（條件不成立的資源與輸出不算，`Fn::If` 只算被選中的分支；條件或名稱求值不出來時失敗並列出模板與項目，不略過），API Gateway 匯入的名稱，都必須是同一個環境的 photo-resources、photo-storage 或 AI 解析器三份模板其中一份 export 的，三個提供方在同一個環境 export 的名稱兩兩不重複（photo-storage 的 `PhotoBucketName` 不被 API Gateway 匯入，只參與名稱重複檢查；平台 1.3.1 起不再要求 photo-resources 的 `PythonFunctionArn` 被 API Gateway 匯入，因為照片函式不接任何路由，後端 3.0.2（change `06-retire-photo-function-routes`）已移除這個匯出）。`TestPhotoStorageExportMatchesBackendImports`：photo-storage 匯出的 bucket 名稱沒有條件，photo-resources 必須匯入它；AI 解析器模板不匯入 photo-storage 匯出的任何名稱（它只經任務服務函式的 ARN 取得任務，那個 ARN 由 photo-resources 匯出，不在這裡檢查）。前兩個測試讀多份模板，才擋得住只改其中一邊的名稱；三條發版線的 CI 都執行整個 `platform`，所以只改其中一邊時，那一邊的 CI 就會失敗。`TestAPIGatewayRoutesMatchServiceRouteTables`：讀 Python 兩支路由檔（`apps/backend/src/routes/jobs.py` 與 `packages.py`）的 `_ROUTES`（逐行讀原始碼，寫法改了就失敗，有 `TestReadRouteTableKeys` 的固定字串案例）；測試與正式兩個環境的每條路由，都要歸到三個已知匯入名稱（`JobServiceFunctionArn`、`PackagerFunctionArn`、`GoFunctionArn`）之一，匯入 `PythonFunctionArn`（照片函式不接任何 API 路由）或其他不認得的名稱都算失敗，任務服務與打包服務在兩個環境都至少要有一條路由（否則比對會空轉）；接到任務服務與打包服務的路由鍵（含平台 1.3.1 起的 `POST /api/photos`），都要在對應的對照表裡，對照表多出的鍵允許；`GoFunctionArn` 認得、但不比對；change 04 加的「接到照片函式的路由鍵也要在任務服務的對照表裡」轉送比對已刪除；只改 Python 的那一邊，由 Backend CI 的 `apps/backend/tests/test_route_table_template.py` 擋下（它也用同一套逐行規則讀 `_ROUTES`，這裡讀不懂的寫法在 Backend CI 就會失敗）；兩個 CI 的觸發路徑都不改 | Platform CI（`. ./platform`）、Backend CI（`. ./shared ./platform`）、Backend Go CI（`. ./aiparser ./platform`）與 Infra CI（`./...`）；只改 photo-resources、AI 解析器模板或 Go 的 `agentPhotoPath` 時，由 Backend CI 或 Backend Go CI 在部署前擋下 |
| `infra/contract/aiparser` | AI 解析器模板：Go 角色只對單一 secret 授權、角色沒有任何 S3 動作與 S3 ARN、角色呼叫任務服務的權限（Sid `InvokeJobService`）只有 `lambda:InvokeFunction` 與匯入的任務服務函式 ARN（不帶版本與別名）、刪除政策分類、export 名稱、權限邊界、環境變數與固定值（Go 函式的環境變數是 `JOB_SERVICE_FUNCTION_NAME`、`IMAGE_HOSTS`、`ANTHROPIC_MODEL`、`ANTHROPIC_SECRET_ARN` 四個，沒有 `S3_BUCKET_NAME`）；兩個參數檔都只有 `Environment`、不含 `PhotoBucketName`、儲存桶名稱或 S3 ARN；環境變數 `JOB_SERVICE_FUNCTION_NAME` 與角色的呼叫權限都以 `Fn::ImportValue` 匯入 `<環境>-JobServiceFunctionArn`（模板沒有自己用 stack 名稱推導任務服務的函式名稱），這個名稱由 `infra/photo-resources.yaml` 匯出（為此只讀它的輸出）；模板匯入的名稱只有任務服務函式 ARN 這一個，模板沒有 `AWS::S3::Bucket`、儲存桶名稱或 S3 ARN（`TestAIParserTemplateHasNoBucket`）；正式函式設定只放 secret ARN 不放金鑰、參數檔不含帳號 ID | Backend Go CI（`./aiparser`；`infra/photo-resources.yaml` 變動時也會執行）與 Infra CI（`./...`） |
| `infra/contract/account` | 帳戶模板：信任條件（含沒有 OIDC provider 資源、provider ARN 由 `AWS::AccountId` 組成、只接受不可變格式的 `sub`）、權限範圍（含 `prod-photo-storage`、`test-photo-storage` 兩個 stack）、沒有 `DeleteStack`（含這兩個 stack）、`infra/*.yaml`、`infra/platform/*.yaml` 與 `infra/params/*.json` 都不含 12 位數帳號 ID 或含帳號 ID 的 ARN | Infra CI（`./...`） |
| `infra/contract/workflows` | workflow 的結構：觸發條件、來源條件、權限分配、`needs`、environment、concurrency（Backend CD、Backend Go CD、Platform CD 與 Web CD 的 group 依來源條件決定，不合格的 run 各自一組，四個 group 互不相同）、映像標籤格式、可重複使用的 workflow 的 `build` 與 `deploy` 都比對 `origin/main` 的版號、每次部署都傳入參數檔、測試 API ID 不出現在 `env:` 與步驟輸出、持有 OIDC 權限的 `deploy` job 的 `docker` 指令只能是 `load`、`image inspect`、`tag`、`push`；三個呼叫端傳入的輸入與 secret（區域由呼叫端以輸入傳入，三份必須相同；`AWS_ACCOUNT_ID` 在可重複使用的 workflow 是 `required: true`，三個呼叫端的 secret 剛好是它加四個 `LKAI_*`、值都是同名運算式，只有宣告 `environment: production` 的 job 引用它）；可重複使用的 workflow 的映像輸入選填（三個都填或都不填）、略過時的 warning 步驟、四份讀版號的 `read_version`（`deploy-component.yml` 三份、`release-component.yml` 一份）逐字相同，而且 `package-json` 讀法只讀頂層的 `version`；Backend Go CD 與 Platform CD 的略過（含 notice 的路徑）、Platform CD 沒有映像輸入、依序更新 `prod-photo-storage` 與 `prod-api-gateway`（實際執行更新步驟，確認 photo-storage 失敗時不會更新 API Gateway）、Deploy Test 依序更新四個測試 stack 並在摘要列出四個（受保護的參數只有 `AnthropicSecretArn` 與 `WebOrigin`）、Platform CI 的觸發路徑（`push` 與 `pull_request` 相同，含兩個 photo-storage 參數檔）與每個 Release Notes 路徑都有觸發、photo-storage 的模板與兩個參數檔不會觸發 Backend CI（模板與正式參數檔也不會觸發 Backend Go CI）、Infra CI 的 `cfn-lint` 涵蓋 photo-storage 模板、`prod-ai-parser` 的正式參數檔沒有 `AnthropicSecretArn`、Backend Go CI 的觸發路徑含 `infra/params/prod-ai-parser.json`、Python、Go、平台與 Web 四條發版線（發版線表 `release_lines_test.go`）的元件名稱、tag 前綴、版號檔、concurrency group、Release Notes 路徑互不重疊，三條 AWS 線另外檢查 stack（Web 沒有 stack、映像與區域，這些欄位必須是空的；Python 與 Go 之間另外檢查 ECR repository）、三個 CI 的模板檢查都用 `.github/actions/setup-cfn-lint` 安裝 cfn-lint（版號只鎖在那個 action 的一處，`.github/workflows/` 沒有任何步驟直接以 pip 安裝 cfn-lint）、`Dockerfile` 與 `linux/amd64` 建置方式相容；Web 發版線：Deploy Pages 只接受 `workflow_call`（沒有 `push`、手動執行與 concurrency），build 與 deploy 的第一步都拒絕沿用較早一次執行的版號關卡（以 bash 實際執行比對），只有 Web CD 呼叫它，整個 `.github/workflows/` 只有它使用 `actions/deploy-pages`、只有它的 job 與 Web CD 呼叫它的 job 宣告 `pages: write`；`deploy-component.yml` 的 `build` job 在版號步驟之後，以 `python3 -I -c` 與 `tomllib` 再讀一次 `pyproject.toml` 的版號，和 `sed` 讀到的不同或讀不到時失敗（只對 `pyproject` 讀法執行，看守與實際執行步驟的行為測試在 `deploy_component_test.go`、`version_cross_check_behavior_test.go`，含工作目錄裡的 `tomllib.py` 不會被載入）；必要檢查的 job 的 `actions/checkout` 只接受觸發的 commit（不設 `repository`，`ref` 只能不寫或是 `${{ github.sha }}`）、必要檢查步驟實際生效的 shell 只能是預設或 `bash`（依步驟、job、workflow 的 `defaults.run.shell` 求出）、四條 CD 的 `workflow_run` 各自只等自己那條線的 CI；Web CD 的 job 順序（`version` → `pages` → `release`）、權限、concurrency、傳給 `release-component.yml` 的輸入、`version` job 的版號關卡步驟與 `deploy-component.yml` 的 `build` job 逐字相同、Web 的部署內容與 Node.js 的版號交叉比對；Web CI 的 `push` 路徑涵蓋 Web 的每一個部署內容路徑，所有 workflow 的 Node 與 pnpm 版本都不寫死，改讀 `apps/web/.node-version` 與 `apps/web/package.json` 的 `packageManager`（`github-scripts-test.yml` 例外，它測的是 `.github/scripts`） | Infra CI（`./...`） |
| `apps/backend-go/infra_contract_test.go` | 只核對 Go 常數與模板字面值：AI 路由路徑（讀 `infra/platform/api-gateway.yaml`）、AI 路由沒有開關、模型名稱規則、Go 函式的環境變數只有 `ANTHROPIC_SECRET_ARN`、模板裡匯入任務服務函式 ARN 的環境變數名稱等於 Go 讀取的 `JOB_SERVICE_FUNCTION_NAME`、兩份模板（Go 函式與打包服務函式 `PackagerFunction`）的 `IMAGE_HOSTS` 都等於 Go 的核准清單（三個主機，不看順序，值必須是字面值），而且函式的環境變數裡不能有其他以 `IMAGE_HOSTS` 結尾的名稱 | Backend Go CI |

**`shared` 與 `platform` 共用根套件 `infra/contract` 的輔助函式**（載入模板與參數檔、化簡屬性、取值輔助、公開入口偵測、帳號 ID 偵測），刪除政策分類表與檢查連 `aiparser` 也共用同一份，只在根套件維護；各子套件的 `helpers_test.go` 只留接 `testing.T` 的薄包裝與自己專用的輔助函式。根套件的檔案變動會觸發 Backend CI、Backend Go CI、Platform CI 與 Infra CI，所以共用程式的改動會被各條線自己執行的根套件與子套件測試一起檢查，不會有一邊修了、另一邊沒跟上卻沒人發現的情形。`aiparser` 其餘的輔助函式（含多處理 `Fn::ImportValue` 的 `Fn::Sub` 化簡）仍是自己的一份。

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

取得受保護值，再依「建立順序」部署四個 stack（`photo-storage` → `photo-resources` → `ai-parser` → `api-gateway`）：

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

正式 API 的 CORS 只允許 GitHub Pages 的來源，本機開發（`pnpm dev` 與 `pnpm preview`）一律連這裡的測試 API，並使用 4173 連接埠（測試 stack 的 `WebOrigin` 是 `http://localhost:4173`）；本機 `.env` 的寫法見 [`apps/web/CLAUDE.md`](../apps/web/CLAUDE.md) 的「開發規範」。**拆除測試環境之前，要先決定本機開發的替代做法**（例如重建測試環境，或另開變更讓 Vite 開發伺服器代轉請求），否則本機沒有瀏覽器可以呼叫的 API。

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

正式 stack 平常只由 CD 更新：`prod-photo-storage` 與 `prod-api-gateway` 由 Platform CD，`prod-photo-resources` 由 Backend CD，`prod-ai-parser` 由 Backend Go CD。本機操作正式環境只用於：部署帳戶基礎 stack、首次建立 `prod-ai-parser`、重新匯入（含 `prod-photo-storage`）、緊急回復與緊急關閉，一律使用暫時啟用的 `naver-prod-deployer`，並經正式執行角色。讀取檢查用 `naver-readonly`（見「確認用的唯讀身分」）；API Gateway 的讀取與漂移偵測例外，仍用 `naver-prod-deployer`（原因見同一節）。

### 首次建立 `prod-ai-parser`

Backend Go CD 只更新既有的 `prod-ai-parser`：正式參數檔沒有 `AnthropicSecretArn`，stack 不存在時建立會失敗。所以第一次建立（或刪除後重建）由本機完成。前提：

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
- **正式執行角色放行 `prod-photo-resources-*`（change `split-packaging-service`）**：Python 資源 stack 新增打包服務時，函式、角色與日誌群組的名稱由 stack 名稱組成（例如函式 `prod-photo-resources-python-packager`），所以正式執行角色比照 `prod-ai-parser-*`，只新增 `prod-photo-resources-` 這個前綴的範圍，共四處：函式管理（含帶版本或別名的 ARN）、`iam:PassRole`（只能交給 `lambda.amazonaws.com`）、角色管理（含內嵌政策的 `iam:PutRolePolicy` 與 `iam:DeleteRolePolicy`，不含受管政策與權限邊界的動作）、`/aws/lambda/prod-photo-resources-*` 的日誌群組。既有的 Python 資源仍逐一列名，部署角色、測試執行角色與 `naver-test-boundary` 都沒有改（測試執行角色本來就涵蓋 `test-*`）。**這次要在加入打包服務模板的 PR 合併前部署**，和上面「合併後部署」的一般做法不同：由帳戶擁有者以 `--profile naver-root` 暫時啟用 `naver-prod-deployer`（見「本機操作身分」），在本機以該 PR 分支上的 `infra/account-bootstrap.yaml` 照上面的指令建立變更集，審閱只新增 `prod-photo-resources-*` 的允許範圍後執行，用完立刻停用金鑰。沒有在合併前部署的話，之後任何升後端版號的部署，都會因為正式執行角色沒有 `prod-photo-resources-*` 的權限而失敗。任務服務（change `split-job-service`）的函式 `prod-photo-resources-python-jobs`、角色 `prod-photo-resources-python-jobs-role` 與日誌群組 `/aws/lambda/prod-photo-resources-python-jobs` 也在這個前綴之下，不需要再改帳戶基礎模板。
- **兩個執行角色可以管理非同步呼叫設定（change `set-event-invoke-config`，#203）**：`ManageProdFunction`、`ManageProdPrefixedFunctions` 與 `ManageTestFunctions` 各多一個動作 `lambda:*FunctionEventInvokeConfig`，資源範圍不變。這個萬用字元只對到非同步呼叫設定的四個動作（Put、Update、Delete、Get）；用萬用字元而不逐一列出，是因為加入前模板只剩約 390 位元組，逐一列出三個動作會超過上限。CloudFormation 建立、更新與刪除 `AWS::Lambda::EventInvokeConfig` 時要用到這些動作，所以這次要在**加入這些設定的模板 PR 合併之前**部署；照一般做法，在改帳戶基礎模板的 PR 合併後部署即可。部署時趁 `naver-prod-deployer` 還啟用著，以 `aws lambda list-function-event-invoke-configs --function-name <函式名稱>` 查八支函式目前有沒有在模板之外設定的非同步呼叫設定：正式的 `naver-blog-image-downloader`、`prod-photo-resources-python-packager`、`prod-photo-resources-python-jobs`、`prod-ai-parser-go-photo-parser`，以及測試的 `test-photo-resources-python-photo-parser`、`test-photo-resources-python-packager`、`test-photo-resources-python-jobs`、`test-ai-parser-go-photo-parser`。查到既有的設定時，CloudFormation 建立同一個設定會失敗，要先記錄它的值並決定刪除或改用匯入，再合併模板 PR。`naver-readonly` 沒有這個查詢的權限（2026-12-20 實測 AccessDenied）。部署角色與 `naver-test-boundary` 都沒有改。

### 驗證與漂移偵測

「漂移」指 AWS 上實際的設定與 stack 記錄的模板不一致（例如有人在主控台改了設定）。**漂移偵測只比對模板有寫出的屬性**，模板沒寫的非預設值看不出來；另外 `AWS::ApiGatewayV2::Integration` 不支援漂移偵測，要用 `aws apigatewayv2 get-integrations --api-id <API ID>` 自己逐項比對。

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

# 正式 API 的路由應該與「API 路由一覽」相同（平台 1.3.0 之前只有 POST /api/photos 與 POST /api/photos/agent 兩條）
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

**不要用 `aws cloudformation deploy` 直接建立 `prod-photo-storage` 或 `test-photo-storage`**，一律以資源匯入建立。Platform CD 與 Deploy Test 也一樣：它們不檢查 stack 是否存在，stack 不存在時 `deploy` 會嘗試建立。兩個環境的後果不同：

- **正式**：`infra/params/prod-photo-storage.json` 寫了 `naver-blog-download-jobs`，建立會因名稱重複而失敗，stack 停在 `ROLLBACK_COMPLETE`（推論，未實測）；部署角色沒有 `DeleteStack`，要以 `naver-prod-deployer` 刪除後改用匯入。
- **測試**：`infra/params/test-photo-storage.json` 沒有 bucket 名稱，參數預設是空字串，模板會讓 CloudFormation 產生名稱，所以建立會**成功**：另外產生一個新的空 bucket，沒有給 `WebOrigin` 時也沒有 CORS，並把它的名稱匯出成 `test-PhotoBucketName`。這不會報錯，卻會讓兩個測試函式改用這個空 bucket，原本的測試 bucket 也無法再匯入同名的 stack。發生時要先刪除這個 stack 與新產生的空 bucket（做法見「刪除測試 stack」與「清除保留下來的資源」），再照上面的程序重做。

## 刪除政策與清除保留資源

**核心設計：誤刪 stack 不應該連資料一起消失。**

| 資源性質 | 資源 | `DeletionPolicy` | `UpdateReplacePolicy` | 效果 |
| --- | --- | --- | --- | --- |
| 持有資料或對外識別 | S3 bucket、HTTP API 與 stage、Lambda 函式、IAM 角色與受管政策、日誌群組 | `RetainExceptOnCreate` | `Retain` | 已存在的資源在 stack 被刪除或被替換時都保留；只有「建立這個資源的那一次操作失敗並回滾」時才會被刪除，所以建立失敗不留殘骸，下一次可以重新建立 |
| 持有資料，以匯入接管 | 三個既有的 ECR repository（正式 Python、測試 Python、測試 Go） | `Retain` | `Retain` | 刪除 stack 或替換資源時映像都保留 |
| 持有資料，新建 | 正式 Go ECR repository | `RetainExceptOnCreate` | `Retain` | 已存在時刪除 stack 或替換資源，映像都保留；只有建立它的那次更新失敗回滾時才會被刪除（所以 `naver-prod-deployer` 需要刪除這個 repository 的權限） |
| 可由模板重建的附屬資源 | 路由、整合、`AWS::Lambda::Permission`（`AWS::Lambda::Url` 若再出現也一樣） | 預設（刪除） | 預設 | 從模板刪掉的路由或權限，會真的從 AWS 移除；替換呼叫權限也不會留下舊授權 |

對匯入接管的正式資源，`RetainExceptOnCreate` 的效果等同 `Retain`。分類表由 `infra/contract` 的一致性測試檢查。

**防誤刪的另一半在來源阻擋**：

- 正式 stack（`prod-photo-storage`、`prod-photo-resources`、`prod-api-gateway`、`prod-ai-parser`）與帳戶基礎 stack 開啟 termination protection（`prod-ai-parser` 在首次建立之後開啟，見「首次建立 `prod-ai-parser`」；`prod-photo-storage` 在匯入並補上 export 之後開啟，見「重新匯入正式資源」）；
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

刪除後重建測試環境有兩條路。**不要讓 Deploy Test 重建 `test-photo-storage`**：它不傳受保護值，會建立一個沒有 CORS 的新 bucket（後果見「重新匯入正式資源」的「photo-storage 的匯入」）。

- **不需要接回原本的 bucket**（測試資料一天內就會到期）：照「本機部署測試環境」的「第一次建立」建立新的 bucket（那裡的第 1 步會給定 `WebOrigin`），再依下一節清掉舊的 bucket。
- **要接回原本的 bucket**：用上面記下的名稱，以資源匯入建立 `test-photo-storage`（做法見「重新匯入正式資源」的「photo-storage 的匯入」），不要清除那個 bucket。

### 清除保留下來的資源

因為上面的刪除政策，刪除 stack 之後這些測試資源**仍然存在**。測試資源的名稱由 stack 名稱衍生，所以**用同樣的 stack 名稱重建之前必須先清掉**，否則會因為名稱重複而失敗（bucket 與 API 的名稱不衝突，但仍建議一併清除，避免留下沒人管的資源與費用）：

| 資源 | 名稱 |
| --- | --- |
| Lambda 函式 | `test-photo-resources-python-photo-parser`、`test-ai-parser-go-photo-parser` |
| 執行角色 | `test-photo-resources-python-photo-parser-role`、`test-ai-parser-go-photo-parser-role`（Go 角色的政策是內嵌的，隨角色一起刪除） |
| 客戶受管政策 | `test-photo-resources-python-photo-policy`、`test-photo-resources-python-basic-execution-policy` |
| 日誌群組 | `/aws/lambda/test-photo-resources-python-photo-parser`、`/aws/lambda/test-ai-parser-go-photo-parser` |
| S3 bucket | 上面記下的 `$TEST_BUCKET`（`test-photo-storage` 的 bucket，名稱由 CloudFormation 產生） |
| HTTP API | 上面記下的 `$TEST_API_ID`（`test-api-gateway-http-api`） |

清除的指令（權限不足時，由帳戶擁有者以管理身分執行；先確認每一項都是測試資源，名稱沒有任何一項屬於正式環境）：

```bash
aws lambda delete-function --function-name test-photo-resources-python-photo-parser
aws lambda delete-function --function-name test-ai-parser-go-photo-parser

# 角色要先卸下受管政策才能刪除
for policy in test-photo-resources-python-photo-policy test-photo-resources-python-basic-execution-policy; do
  aws iam detach-role-policy --role-name test-photo-resources-python-photo-parser-role \
    --policy-arn "arn:aws:iam::${AWS_ACCOUNT_ID}:policy/${policy}"
  aws iam delete-policy --policy-arn "arn:aws:iam::${AWS_ACCOUNT_ID}:policy/${policy}"
done
aws iam delete-role --role-name test-photo-resources-python-photo-parser-role
aws iam delete-role-policy --role-name test-ai-parser-go-photo-parser-role --policy-name GoPhotoParserPolicy
aws iam delete-role --role-name test-ai-parser-go-photo-parser-role

aws logs delete-log-group --log-group-name /aws/lambda/test-photo-resources-python-photo-parser
aws logs delete-log-group --log-group-name /aws/lambda/test-ai-parser-go-photo-parser

# 先清空 bucket 再刪除
aws s3 rm "s3://${TEST_BUCKET}" --recursive
aws s3api delete-bucket --bucket "$TEST_BUCKET"

aws apigatewayv2 delete-api --api-id "$TEST_API_ID"
```

測試的 Anthropic secret（`test/` 底下）與 ECR 測試 repository 不屬於這些 stack，不會被刪除，也不需要清除。

### 建立失敗的 stack

新建立 stack 時失敗，因為 `RetainExceptOnCreate`，這一次建立的資源會一併回滾刪除，不需要手動清理；但 stack 會停在 `ROLLBACK_COMPLETE`，必須先刪除它才能用同樣名稱重建：

```bash
aws cloudformation delete-stack --stack-name <stack 名稱> --role-arn "$TEST_EXEC_ROLE_ARN"
aws cloudformation wait stack-delete-complete --stack-name <stack 名稱>
```

## 回復與緊急程序

### 回復的下限

照片 bucket 搬到 photo-storage（2026-12-09）之後，bucket 的歸屬與兩個後端取得 bucket 名稱的方式都改變過，所以回復有下限：

- **標準回復不要 revert 搬移 bucket 的那幾個 commit**（change `move-photo-bucket-to-storage-stack` 的三個 PR：Go 改用參數取得名稱，Python 的 stack 放手 bucket 並新增 photo-storage 模板，兩個後端改回匯入並讓平台線部署 photo-storage）。例如讓 `photo-resources` 模板又定義 `PhotoBucket`，CloudFormation 會嘗試建立已經存在的 `naver-blog-download-jobs`，更新失敗並回滾（推論，未實測）。有問題時開新的 PR 往前修正，並 bump 該發版線的版號（版號要比最新的 tag 更新，見「標準回復」）。
- **目前的模板不能搭配早於 Go 1.0.7 的映像**：Go 1.0.7 之前的映像直接讀寫 `jobs/`，目前的模板已經沒有 S3 權限（見下表 Go 的兩列），用它們會因為權限不足而失敗。
- **緊急回復（取舊 tag 的模板）要在下表的「最早可用的 tag」之後**：

| 回復的對象 | 最早可用的 tag | 原因 |
| --- | --- | --- |
| Python（`prod-photo-resources`），正式 stack 還沒有打包服務時 | `backend-v2.0.3` | `backend-v2.0.2` 與更早的模板仍定義 bucket，用它更新會嘗試建立已存在的 bucket 而失敗（推論，未實測）。`backend-v2.0.3` 的模板以參數 `PhotoBucketName` 取得名稱，它的正式參數檔在那個 tag 裡有 `PhotoBucketName: naver-blog-download-jobs`，可以直接用；`backend-v2.0.4` 起改回匯入 `<環境>-PhotoBucketName` |
| Python（`prod-photo-resources`），正式 stack 含有打包服務之後 | 第一個含打包服務模板的 `backend-v*` tag（即 `backend-v2.1.1`，已發布），不早於上一列的 `backend-v2.0.3` | 打包服務的函式、角色與日誌群組是 `prod-photo-resources` 的資源，刪除政策是 `RetainExceptOnCreate`。把打包服務放進模板的 PR 不升後端版號，所以 `backend-v2.1.0` 與更早的 tag 的模板沒有打包服務；用它更新 `prod-photo-resources`，這三個資源會被移出 stack、卻留在 AWS 上，之後任何含打包服務的部署都會因為同名資源已存在而失敗（推論，未實測）。判斷方式見「緊急回復（Python）」 |
| Python（`prod-photo-resources`），正式 stack 含有任務服務之後 | 第一個含任務服務模板的 `backend-v*` tag（即任務服務拆分的第一個 PR 正式部署後發布的 `backend-v2.2.2`），不早於上一列的 `backend-v2.1.1` | 任務服務的函式、角色與日誌群組是 `prod-photo-resources` 的資源，刪除政策是 `RetainExceptOnCreate`。用更早的 tag 的模板更新 `prod-photo-resources`，這三個資源會被移出 stack、卻留在 AWS 上，之後任何含任務服務的部署都會因為同名資源已存在而失敗（做法與清理見「任務服務拆分的部署順序（兩個 PR）」的回復方式）。判斷方式同打包服務：`describe-stack-resources` 有 `prod-photo-resources-python-jobs` 就是已含 |
| Python（`prod-photo-resources`）用目前的模板搭配舊映像，打包服務拆分的第三個 PR（照片函式交出 `packages/*` 權限）部署之後 | 映像最早只能用 `backend-v2.1.1` 的（這一列限制的是映像，不是 tag 的模板） | 更早的映像由照片函式自己打包，但照片函式已經沒有 `packages/*` 權限，打包會失敗。第三個 PR 之前沒有這個限制 |
| Python（`prod-photo-resources`）用目前的模板搭配舊映像，任務服務拆分的第二個 PR（打包服務角色收回 `jobs/*` 權限）部署之後 | 映像最早只能用 `backend-v2.2.2` 的（這一列限制的是映像，不是 tag 的模板；比上一列的 `backend-v2.1.1` 更新，兩個限制同時成立時以這一列為準） | 更早的映像裡，打包服務的程式直接讀 `jobs/`，但打包服務角色已經沒有 `jobs/*` 權限，會被 S3 以 `AccessDenied` 擋下，所有打包都會失敗。`backend-v2.2.2` 起打包服務經任務服務讀任務，不受影響。第二個 PR 之前沒有這個限制 |
| Python（`prod-photo-resources`）用目前的模板搭配舊映像，平台 1.3.0（三條新路由）部署之後 | 映像最早只能用 `backend-v2.3.0` 的（這一列限制的是映像，不是 tag 的模板；比上面各列的下限都新，兩個限制同時成立時以這一列為準） | 更早的映像對新路由會回不含 `statusCode` 的 `bad_request` 物件，API Gateway 當成 HTTP 200 送出（見「三條發版線的部署順序」的「順序錯了的後果」），錯誤監控看不到。要退得更早，必須先把 `prod-api-gateway` 回復到平台 1.3.0 之前的版本（做法見「平台的緊急回復」），而這又要先把 Web 回復成舊 action 的寫法（Web 1.9.0 起呼叫三條新路由，見「三條發版線的部署順序」）；後端 3.0.0 部署之後這條路走不通：Web 不能回到 `web-v1.9.0` 之前（見本表 Web 那一列） |
| Python（`prod-photo-resources`）任何回復，Go 1.0.7（Go 改經任務服務）部署之後 | 映像最早只能用 `backend-v2.3.2` 的（這一列限制的是映像：不論取舊 tag 的模板，還是用目前的模板搭配舊映像，部署的映像都不能早於它；比上面各列的下限都新，兩個限制同時成立時以這一列為準） | `backend-v2.3.0` 以前的映像沒有任務服務的六個寫入操作：Go 呼叫的 `create`、`confirm_dispatch`、`reject_dispatch`、`claim` 被當成無法辨識的請求，所有 AI 提交都回 503；非同步送出的 `complete`、`fail` 也被當成無法辨識的請求，而這些映像不印 `job_result_ignored`，也不印 `job_result_failed`，付費解析的結果會被默默丟掉，任務在期限後變成逾時失敗，Go 的 `job_service_call` 只會記 `queued`。`backend-v2.3.1` 已有寫入操作，但不印 `job_result_failed`，`job_result_ignored` 在 `not_processing` 時也不帶 `status`，被丟掉的付費結果查不出來，所以下限是 `backend-v2.3.2`。要退得更早，必須先把 Go 回復到沒有呼叫任務服務的版本（做法見「Go 改經任務服務的部署順序（兩個 PR）」的回復方式） |
| Python（`prod-photo-resources`）用目前的模板搭配舊映像，擷取 worker 改經任務服務（後端 2.5.0）部署之後 | 沒有新的下限：下限仍由上面各列決定（以 `backend-v2.3.2` 最新）；回復到 `backend-v2.4.1` 是安全的 | 舊 worker 直接讀寫 `jobs/`，而照片函式的 S3 權限（`S3JobStorage`）在後端 3.0.2 之前仍在，所以舊映像不會被 S3 擋下；回復後也不需要 `JOB_SERVICE_FUNCTION_NAME` 與 `LambdaJobServiceInvoke`，它們跟著模板一起移除。後端 3.0.2（change `06-retire-photo-function-routes`）收回照片函式的 `jobs/*` 權限之後，舊 worker 會被 S3 以 `AccessDenied` 擋下，下限就變成 `backend-v2.5.0`（見後端 3.0.2 那一列） |
| Python（`prod-photo-resources`）用目前的模板搭配舊映像，照片函式轉送提交並移除 action（後端 3.0.0）部署之後 | 沒有新的下限：下限仍由上面各列決定（以 `backend-v2.3.2` 最新）；回復到 2.5.0 的程式是安全的 | 3.0.0 沒有改模板，照片函式的 S3 權限（`S3JobStorage`）、`PACKAGER_FUNCTION_NAME` 與呼叫打包服務的權限都還在，2.5.0 的照片函式需要的東西都在，回復之後 `action`（`download`、`status`、`package`、`package_status`）又由照片函式處理。任務服務在 3.0.0 之後建立的一般任務（`parser: "regular"`、期限 480 秒）舊的 `status` 仍讀得到（期限取任務的 `expires_at`）。做法是 revert 這個 PR，再 bump 比最新的 `backend-v*` tag 更新的 patch：revert 之後檔案裡是 2.5.0，3.0.0 之後沒有別的版本時是 3.0.1，在 `apps/backend` 執行 `uv version 3.0.1`，不要用 `uv version --bump patch`（見「標準回復」）。**平台 1.3.1（change `05-point-photo-route-at-job-service`）部署之後，API Gateway 直接接任務服務，`POST /api/photos` 不再經過照片函式，回復 Python 不會讓 `action` 回來**（任務服務一律回 400），而且映像的下限改由下一列決定；後端 3.0.2（change `06-retire-photo-function-routes`）部署之後，照片函式的權限已收回，要回到 2.5.0 的程式必須先 revert 3.0.2 的 PR（見後端 3.0.2 那一列） |
| Python（`prod-photo-resources`）用目前的模板搭配舊映像，平台 1.3.1（API Gateway 改接任務服務）部署之後 | 映像最早只能用 `backend-v2.5.0` 的（這一列限制的是映像，不是 tag 的模板；比上面各列的下限都新，兩個限制同時成立時以這一列為準） | `backend-v2.4.1` 的任務服務有 `POST /api/photos`，但它派送擷取 worker 的事件只帶 `job_id`，而同一個映像的擷取 worker 還是 change 03 之前的舊程式，會讀事件裡的 `blog_url`，讀不到就無法擷取；`backend-v2.4.1` 之前的任務服務沒有這條路由，API Gateway 送來的提交會全部回 404。`backend-v2.5.0` 起擷取 worker 改為認領任務、從任務取得網址，才和任務服務的事件對得上。要回得更早，必須先把 `prod-api-gateway` 回到 `platform-v1.3.0`（做法見「平台的緊急回復」），提交才會回到照片函式處理；這只有在後端 3.0.2（change `06-retire-photo-function-routes`）部署之前才做得到（見下面後端 3.0.2 與平台那兩列） |
| Python（`prod-photo-resources`）用目前的模板搭配舊映像，刪除照片函式轉送與路由、收回權限（後端 3.0.2）部署之後 | 映像最早只能用 `backend-v2.5.0` 的（這一列限制的是映像，不是 tag 的模板；和上一列相同，兩個理由同時成立） | 上一列的理由照舊（`backend-v2.4.1` 的任務服務與擷取 worker 對不上，`backend-v2.4.1` 之前沒有 `POST /api/photos`）。另一個理由是權限：照片函式已沒有任何 `jobs/*` 權限（`S3JobStorage` 與 `S3BucketObjectCheck` 都收回），`backend-v2.5.0` 之前的擷取 worker 直接讀寫 `jobs/`，會被 S3 以 `AccessDenied` 擋下，擷取全部失敗；`backend-v2.5.0` 起 worker 經任務服務讀寫任務，不受影響。`backend-v2.5.0` 到 `backend-v3.0.1` 的映像搭配目前的模板也能執行（以 `git grep` 讀這幾個 tag 的原始碼確認，沒有實測）：模板拿掉的 `PACKAGER_FUNCTION_NAME` 只在呼叫打包服務時才讀，`S3_BUCKET_NAME` 在載入 `storage.s3` 時讀但有預設值，都不會讓載入失敗；平台 1.3.1 起照片函式只收到擷取 worker 事件，這些映像的 worker 只經任務服務（`JOB_SERVICE_FUNCTION_NAME` 與 `LambdaJobServiceInvoke` 仍在），用不到這兩個變數與 S3。**回復這個 PR 本身是安全的**：revert 這個 PR 並 bump 比最新的 `backend-v*` tag 更新的 patch（3.0.2 之後沒有別的版本時是 3.0.3，在 `apps/backend` 執行 `uv version 3.0.3`，不要用 `uv version --bump patch`，見「標準回復」），就回到 3.0.1 的程式與模板，權限與匯出都回來。**要回到後端 3.0.0 以前（04 之前）要依序三步**：先 revert 這個 PR，再把 `prod-api-gateway` 回復到 `platform-v1.3.0`（05 之前，做法見「平台的緊急回復」），最後才回復 Python（見「刪除照片函式轉送與路由、收回權限的部署」的「回復」）；順序顛倒會失敗：這個 PR 還在時回復平台，`platform-v1.3.0` 的模板匯入已不存在的 `PythonFunctionArn`，部署會失敗。Web 不能回到 `web-v1.9.0` 之前的限制仍成立（見本表 Web 那一列） |
| Go（`prod-ai-parser`） | `backend-go-v1.0.1`（第一個 Go 版本，每個 tag 都可用） | `backend-go-v1.0.1`，以及 `backend-go-v1.0.3` 到 `backend-go-v1.0.7` 的模板匯入 `<環境>-PhotoBucketName`，這個 export 現在由 `prod-photo-storage` 提供；`backend-go-v1.0.8` 起的模板不匯入它；`backend-go-v1.0.2` 的模板以參數 `PhotoBucketName` 取得名稱，它的正式參數檔在那個 tag 裡有 `PhotoBucketName: naver-blog-download-jobs`，可以直接用 |
| Go（`prod-ai-parser`），第二個 PR（Go 1.0.8）部署之後，用目前的模板搭配 1.0.7 以前的映像 | `backend-go-v1.0.7`（這一列限制的是映像，不是 tag 的模板） | 1.0.7 以前的映像直接讀寫 `jobs/`，目前的模板已沒有 S3 權限，會因為權限不足而失敗（推論，未實測）。要用 1.0.7 以前的映像，必須取舊 tag 的模板，那份模板的 S3 權限才會拿回來（做法見「Go 的緊急回復」）。1.0.7 與之後的映像用目前的模板即可 |
| 平台的 `prod-api-gateway` | `platform-v1.3.0`（要用更早的 tag，必須先把 Web 回復成舊 action 的寫法） | 每個平台 tag 都有 API Gateway 的模板與正式參數檔，但 Web 1.9.0 起呼叫的三條新路由（`GET /api/jobs/{job_id}`、`POST /api/packages`、`GET /api/packages/{package_id}`）從平台 1.3.0 才有，更早的模板沒有它們，Web 的查詢與打包會得到 API Gateway 的 404。要用更早的 tag，先把 Web 回復成舊 action 的寫法（revert 加 bump Web 的版號，由 Web CD 部署），確認 Web 已部署後才回復平台。後端 3.0.0 部署之後不能這樣做：Web 不能回到 `web-v1.9.0` 之前（見本表 Web 那一列），所以下限就是 `platform-v1.3.0` |
| 平台的 `prod-api-gateway`，後端 3.0.2（change `06-retire-photo-function-routes`，刪除照片函式的轉送、收回 `PythonFunctionArn` 匯出）部署之後 | `platform-v1.3.1`（後端 3.0.2 部署之前不適用，那段時間下限仍是上一列的 `platform-v1.3.0`） | 平台 1.3.1 起 API Gateway 直接把 `POST /api/photos` 交給任務服務；`platform-v1.3.0` 以前的模板接照片函式，要靠照片函式把請求轉給任務服務，而且匯入 `<環境>-PythonFunctionArn`。後端 3.0.2 部署之後，照片函式已不處理 `POST /api/photos`，這個匯出也已不存在：回到 `platform-v1.3.0` 或更早的 tag，部署會因為匯入不到而失敗，就算改成不匯入的寫法，提交也會全部回 404。所以後端 3.0.2 部署後，平台不能回到 `platform-v1.3.1` 之前。後端 3.0.2 部署之前，照片函式仍會轉送，回復安全（做法是 revert 平台 1.3.1 的 PR 並 bump 平台 patch，見「API Gateway 改接任務服務的部署」）；要回到平台 1.3.0 之前，必須先 revert 後端 3.0.2 的 PR（見上面 Python 後端 3.0.2 那一列） |
| 平台的 `prod-photo-storage` | `platform-v1.1.1` | photo-storage 的模板與參數檔從 `platform-v1.1.1` 才存在，`platform-v1.1.0` 與更早的 tag 只能用來回復 API Gateway |
| Web（網站），後端 3.0.0（change `04-forward-photo-submissions-to-job-service`）部署之後 | `web-v1.9.0` | `web-v1.9.0` 之前的版本（1.8.2 以前）送 `action`：提交帶 `action: "download"`，查詢與打包各帶 `status`、`package`、`package_status`。後端 3.0.0 起 `POST /api/photos` 不再接受 `action`，這些請求一律只會得到 400「這次送出的內容無法處理，請重新整理頁面後再試一次。」（後端 3.0.8 起後面接「（錯誤代碼：2015）」），提交、查詢、打包都不能用。所以 Web 不能回到 `web-v1.9.0` 之前（revert 加 bump Web 的版號的做法也一樣）。要用更早的 Web，後端必須先回復到 3.0.0 之前讓 `action` 回來（見上面 Python 3.0.0 那一列）；平台 1.3.1（change `05-point-photo-route-at-job-service`）部署之後連這一步也做不到（API Gateway 已直接接任務服務，回復 Python 不會讓 `action` 回來），這一列的下限不會再放寬 |

需要退回更早的程式（映像）時，不取舊 tag 的模板，改用**目前的模板搭配舊映像的 digest**（做法見各緊急回復小節）。

### 標準回復

部署成功但功能壞掉時：**revert 有問題的 commit，再 bump 版號的 patch，經 PR 合併，由 Backend CD、Backend Go CD 或 Platform CD 正常部署。** 不要重跑舊的 run：tag 已存在，三個 CD 都只會略過、什麼都不部署。

bump 的起點是「目前已發布的版號」，也就是該發版線最新的 tag（Python 是 `backend-v*`，Go 是 `backend-go-v*`，平台是 `platform-v*`），新版號要比它更新，而不是 revert 之後檔案裡剩下的版號。查最新的 tag 前先 `git fetch --tags`，再執行 `git tag --list 'platform-v*' --sort=-v:refname | head -1`（Python 與 Go 換成對應的前綴）。新版號的 tag 也要還不存在，例如要發 `1.0.2`，`git tag --list 'platform-v1.0.2'` 必須沒有輸出，否則 CD 只會略過。

**只把 revert 後的版號加一，會得到已發布的版號，CD 只會略過**：例如有問題的 commit 把版號從 `1.0.0` 升成 `1.0.1` 並已發布。revert 後版號回到 `1.0.0`，若只加一又是 `1.0.1`，tag 已經存在，CD 只會略過，正式環境仍是有問題的版本。這時要改成 `1.0.2`，也就是比最新的 tag `1.0.1` 再加一。

改版號的方式：

- Python 在 `apps/backend` 執行 `uv version 1.0.2` 直接指定版號，會一併更新 `pyproject.toml` 與 `uv.lock`。revert 之後不要直接用 `uv version --bump patch`，它是從檔案裡的版號加一，可能又得到已發布的版號。
- Go 是 `apps/backend-go/VERSION`，平台（photo-storage 與 API Gateway）是 `infra/platform/VERSION`，兩者都是純文字檔，直接改第一行。

### 緊急回復（Python）

等不及走 PR 與 CI 時，在使用者同意後，以暫時啟用的 `naver-prod-deployer`，取前一個 `backend-v*` tag 的模板與參數檔，用該版映像的 digest，經正式執行角色更新 `prod-photo-resources`。ECR 保留最近 10 個映像，所以最近幾版的映像都還在。

**最早可用的 tag 是 `backend-v2.0.3`**（見「回復的下限」）：`backend-v2.0.2` 與更早的 `photo-resources` 模板仍定義 bucket，用它更新 `prod-photo-resources` 會嘗試建立已存在的 `naver-blog-download-jobs` 而失敗並回滾（推論，未實測）。`backend-v2.0.3` 的模板以參數 `PhotoBucketName` 取得 bucket 名稱，它的正式參數檔在那個 tag 裡就有 `PhotoBucketName: naver-blog-download-jobs`，下面的指令用 `git archive` 取出整個 tag 的 `infra`，會一併取得，可以直接用；`backend-v2.0.4` 起改回匯入 `<環境>-PhotoBucketName`，參數檔沒有這個參數。需要退回更早的程式時，改用**目前的模板搭配舊映像的 digest**（見本節最後的「限制」）。

**正式 stack 一旦含有打包服務，最早可用的 tag 改成第一個含打包服務模板的 `backend-v*` tag（即 `backend-v2.1.1`，已發布）**：把打包服務放進模板的 PR 不升後端版號，所以 `backend-v2.1.0` 與更早的 tag 的模板沒有打包服務。用它們更新 `prod-photo-resources`，打包服務的函式、角色與日誌群組會被移出 stack，但因為刪除政策是 `RetainExceptOnCreate` 而留在 AWS 上；之後任何含打包服務的部署都會因為同名資源已存在而失敗（推論，未實測）。判斷正式 stack 是否已含打包服務（有輸出就是已含，沒有輸出就仍適用上面的 `backend-v2.0.3`）：

```bash
aws cloudformation describe-stack-resources --stack-name prod-photo-resources \
  --query "StackResources[?PhysicalResourceId=='prod-photo-resources-python-packager'].LogicalResourceId" --output text
```

**只更新 `prod-photo-resources`，不碰 `prod-photo-storage` 與 `prod-api-gateway`**：兩者由平台發版線部署，`backend-v2.0.2` 之後的 `backend-v*` tag 的樹裡已經沒有原路徑（`infra/api-gateway.yaml`）的 API Gateway 模板（模板搬到 `infra/platform/` 了），而且樹裡的平台模板是那個 commit 當時的內容，可能含有還沒發版的平台變更，也可能少了後來才發版的平台變更，拿來更新平台的 stack 會把不相干的變更一起部署出去或退回去。平台的 stack 要回復時，見下面的「平台的緊急回復」。

```bash
export AWS_PROFILE=naver-prod-deployer
export AWS_REGION=ap-northeast-1
AWS_ACCOUNT_ID="$(aws sts get-caller-identity --query Account --output text)"
PROD_EXEC_ROLE_ARN="arn:aws:iam::${AWS_ACCOUNT_ID}:role/naver-cfn-exec-prod"

(
  set -euo pipefail
  WORK_DIR="$(mktemp -d)"
  trap 'rm -rf "$WORK_DIR"' EXIT

  PROD_REPOSITORY="$(jq -r '.[] | select(.ParameterKey=="ProdEcrRepositoryName") | .ParameterValue' \
    infra/params/naver-account-bootstrap.json)"
  ECR_REGISTRY="${AWS_ACCOUNT_ID}.dkr.ecr.${AWS_REGION}.amazonaws.com"

  # 1. 找前一個發版 tag，取出該版的模板與參數檔（放在 repo 外；只會用到 photo-resources 的模板與參數檔）
  git fetch --tags
  git tag --list 'backend-v*' --sort=-version:refname | head
  git archive <前一個 backend-v tag> infra | tar -x -C "$WORK_DIR"

  # 2. 找該版的映像：標籤是 <版號>-<commit 前 12 碼>
  SHA12="$(git rev-parse --short=12 '<前一個 backend-v tag>^{commit}')"
  DIGEST="$(aws ecr describe-images --repository-name "$PROD_REPOSITORY" \
    --image-ids "imageTag=<版號>-${SHA12}" --query 'imageDetails[0].imageDigest' --output text)"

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

限制：`backend-v1.6.1` 是第一個由 CloudFormation 部署的版本，更早的 tag 沒有模板；`backend-v2.0.2` 與更早的 tag 又不能用（見上；正式 stack 含有打包服務之後，下限還要往後移到第一個含打包服務模板的 tag；含有任務服務之後，再往後移到第一個含任務服務模板的 tag）。若需要退回更早的程式，用**目前的模板**搭配那一版的映像 digest：把上面指令的模板與參數檔換成目前 `main` 的 `infra/photo-resources.yaml` 與 `infra/params/prod-photo-resources.json`，`PythonImageUri` 用舊映像的 digest（舊流程的映像標籤是純版號，例如 `1.6.0`；ECR 只保留最近 10 個映像，太舊的可能已被清除）。打包服務拆分的第三個 PR（照片函式交出 `packages/*` 權限）部署之後，這個做法的映像最早只能用 `backend-v2.1.1` 的：更早的映像由照片函式自己打包，但照片函式已經沒有 `packages/*` 權限（見「回復的下限」）。任務服務拆分的第二個 PR（打包服務角色收回 `jobs/*` 權限）部署之後，下限再往後移到 `backend-v2.2.2` 的映像：更早的映像裡，打包服務直接讀 `jobs/`，但它的角色已經沒有 `jobs/*` 權限，所有打包都會失敗。平台 1.3.0 的三條新路由部署之後，下限再往後移到 `backend-v2.3.0` 的映像：更早的映像會對新路由回不含 `statusCode` 的 `bad_request` 物件，API Gateway 當成 HTTP 200 送出；要退得更早，先回復 `prod-api-gateway`，而這又要先把 Web 回復成舊 action 的寫法（見「回復的下限」）。Go 1.0.7（Go 改經任務服務）部署之後，下限再往後移到 `backend-v2.3.2` 的映像：更早的映像沒有任務服務的六個寫入操作，Go 的 AI 提交會全部回 503，付費解析的結果也會被默默丟掉（見「回復的下限」）；要退得更早，必須先把 Go 回復到沒有呼叫任務服務的版本。後端 3.0.0（照片函式轉送提交並移除 action）部署之後沒有新的下限：回復到 2.5.0 的映像是安全的（`action` 會回來）。平台 1.3.1（API Gateway 改接任務服務）部署之後，下限再往後移到 `backend-v2.5.0` 的映像：`backend-v2.4.1` 的任務服務派送擷取 worker 的事件只帶 `job_id`，但同一個映像的擷取 worker 還是舊程式，會讀事件裡的 `blog_url`；`backend-v2.4.1` 之前的任務服務沒有 `POST /api/photos`，提交全部回 404；要退得更早，先把 `prod-api-gateway` 回到 `platform-v1.3.0`（只有後端 3.0.2（change `06-retire-photo-function-routes`）部署之前才做得到；3.0.2 部署之後，下限仍是 `backend-v2.5.0`，多一個理由是照片函式已沒有任何 `jobs/*` 權限，更早的擷取 worker 會被 S3 以 `AccessDenied` 擋下，要回得更早必須依序先 revert 3.0.2 的 PR、再回復平台、最後才回復 Python，見「回復的下限」）。平台 1.3.1 部署之後，回復 Python 也不會讓 `action` 回來；Web 不能回到 `web-v1.9.0` 之前（見「回復的下限」的 Python 3.0.0、平台 1.3.1 與 Web 各列）。

### Go 的緊急回復

做法與 Python 的緊急回復相同，只是對象換成 `prod-ai-parser`（Go 與後端的相依方向：Go 1.0.7 起依賴 `backend-v2.3.2` 以後的任務服務，回復 Go 不需要動後端；反過來，後端不能回復到那個版本之前，見「回復的下限」）：在使用者同意後，以暫時啟用的 `naver-prod-deployer`，取前一個 `backend-go-v*` tag 的模板與參數檔，用該版映像的 digest（標籤是 `<版號>-<commit 前 12 碼>`，正式 Go repository 保留最近 10 個映像），經正式執行角色更新 `prod-ai-parser`。**不傳 `AnthropicSecretArn`**，沿用 stack 上的現值。`prod-ai-parser` 開啟了 termination protection，它只擋刪除，不影響這裡的更新。

**每個 `backend-go-v*` tag 都可用**（見「回復的下限」）：`backend-go-v1.0.1`，以及 `backend-go-v1.0.3` 到 `backend-go-v1.0.7` 的模板匯入 `<環境>-PhotoBucketName`（現在由 `prod-photo-storage` 提供），`backend-go-v1.0.8` 起的模板不匯入它；`backend-go-v1.0.2` 的模板以參數 `PhotoBucketName` 取得 bucket 名稱，它的正式參數檔在那個 tag 裡就有 `PhotoBucketName: naver-blog-download-jobs`，下面的指令取出整個 tag 的 `infra`，可以直接用。需要退回 1.0.7 以前的程式時，不能用目前的模板搭配舊映像：目前的模板已沒有 S3 權限，1.0.7 以前的映像會因為權限不足而失敗（推論，未實測），要改用該版 tag 的模板，也就是上面指令取出的 `infra`。需要退回 1.0.7 與之後的程式時，才改用**目前的模板搭配舊映像的 digest**：把下面指令的模板與參數檔換成目前 `main` 的 `infra/ai-parser.yaml` 與 `infra/params/prod-ai-parser.json`，`GoImageUri` 用舊映像的 digest。

```bash
# 假設已設定 AWS_PROFILE、AWS_REGION、AWS_ACCOUNT_ID、ECR_REGISTRY、PROD_EXEC_ROLE_ARN、GO_REPOSITORY（見「首次建立 prod-ai-parser」）
(
  set -euo pipefail
  : "${ECR_REGISTRY:?請先在同一個終端機執行「首次建立 prod-ai-parser」開頭的環境設定（只要設定段，不要執行整個區塊）}"
  : "${PROD_EXEC_ROLE_ARN:?請先在同一個終端機執行「首次建立 prod-ai-parser」開頭的環境設定（只要設定段，不要執行整個區塊）}"
  : "${GO_REPOSITORY:?請先在同一個終端機執行「首次建立 prod-ai-parser」開頭的環境設定（只要設定段，不要執行整個區塊）}"
  WORK_DIR="$(mktemp -d)"
  trap 'rm -rf "$WORK_DIR"' EXIT

  git fetch --tags
  git tag --list 'backend-go-v*' --sort=-version:refname | head
  git archive <前一個 backend-go-v tag> infra | tar -x -C "$WORK_DIR"

  SHA12="$(git rev-parse --short=12 '<前一個 backend-go-v tag>^{commit}')"
  DIGEST="$(aws ecr describe-images --repository-name "$GO_REPOSITORY" \
    --image-ids "imageTag=<版號>-${SHA12}" --query 'imageDetails[0].imageDigest' --output text)"

  jq --arg image "${ECR_REGISTRY}/${GO_REPOSITORY}@${DIGEST}" \
    '. + [{ParameterKey: "GoImageUri", ParameterValue: $image}]' \
    "$WORK_DIR/infra/params/prod-ai-parser.json" > "$WORK_DIR/ai-parser.params.json"
  aws cloudformation deploy --stack-name prod-ai-parser \
    --template-file "$WORK_DIR/infra/ai-parser.yaml" \
    --parameter-overrides "file://$WORK_DIR/ai-parser.params.json" \
    --capabilities CAPABILITY_NAMED_IAM --role-arn "$PROD_EXEC_ROLE_ARN" --no-fail-on-empty-changeset
)
```

之後仍要用 revert 加 bump `apps/backend-go/VERSION` 讓 `main` 跟上（版號要比最新的 `backend-go-v*` tag 更新，做法見「標準回復」），並立刻停用 `naver-prod-deployer` 的 access key。限制：第一個 Go 版本 `backend-go-v1.0.1` 之前沒有更早的 tag 可退回；這時若問題出在 AI 解析本身，先依下面的「AI 費用的緊急關閉」停掉 AI 解析，再修正後發版。

### 平台的緊急回復

平台發版線現在有兩個正式 stack：`prod-photo-storage`（照片 bucket）與 `prod-api-gateway`。做法與 Python、Go 的緊急回復相同，只是**沒有映像要找**：在使用者同意後，以暫時啟用的 `naver-prod-deployer`，取前一個 `platform-v*` tag 的模板與正式參數檔，經正式執行角色更新**出問題的那一個 stack**，另一個不動（Platform CD 每次兩個一起更新，緊急回復不必）。兩個 stack 都開啟了 termination protection，它只擋刪除，不影響這裡的更新。不要用 `backend-v*` tag 的樹來回復平台的 stack（原因見「緊急回復（Python）」）。

**取前一個 tag 時要確認它有那份模板**（見「回復的下限」）：

| stack | 取自前一個 `platform-v*` tag 的檔案 | 最早可用的 tag |
| --- | --- | --- |
| `prod-api-gateway` | `infra/platform/api-gateway.yaml`、`infra/params/prod-api-gateway.json` | `platform-v1.3.0`：Web 1.9.0 起呼叫的三條新路由從這一版才有，更早的 tag 只能在先把 Web 回復成舊 action 的寫法之後使用（更早的做法見下方「限制」）；後端 3.0.0 部署之後，Web 不能回到 `web-v1.9.0` 之前（見「回復的下限」的 Web 那一列），所以下限就是 `platform-v1.3.0`；**後端 3.0.2（change `06-retire-photo-function-routes`）部署之後，下限再往後移到 `platform-v1.3.1`**：1.3.0 讓 `POST /api/photos` 回到照片函式、又匯入已不存在的 `PythonFunctionArn`，而 3.0.2 之後照片函式已不處理它，提交會全部回 404（見「回復的下限」的後端 3.0.2 與平台那幾列） |
| `prod-photo-storage` | `infra/platform/photo-storage.yaml`、`infra/params/prod-photo-storage.json` | `platform-v1.1.1`：`platform-v1.1.0` 與更早的 tag 沒有 photo-storage 的模板與參數檔，只能用來回復 API Gateway |

`platform-v1.1.1` 是 photo-storage 的第一個版本，問題就出在它時沒有更早的 tag 可退回，要用 revert 加 bump `infra/platform/VERSION` 往前修正（見「標準回復」）；bucket 的到期規則一旦讓物件過期被刪除，回復模板也找不回物件。回復的 tag 也必須仍然匯出 `<環境>-PhotoBucketName`（`platform-v1.1.1` 起都有），否則被匯入的 export 無法移除。

回復 `prod-api-gateway`（前一個 tag 必須不早於 `platform-v1.3.0`；要用更早的 tag，必須先把 Web 回復成舊 action 的寫法並確認已部署，見上表；後端 3.0.0 部署之後不能這樣做，見「回復的下限」的 Web 那一列；回復到 `platform-v1.3.0`（讓 `POST /api/photos` 回到照片函式）之前，**先確認後端 3.0.2（change `06-retire-photo-function-routes`）還沒部署**：3.0.2 部署之後照片函式不再處理 `POST /api/photos`，1.3.0 的模板又匯入已不存在的 `PythonFunctionArn`，回到 1.3.0 會部署失敗或讓提交全部回 404，要先 revert 3.0.2 的 PR）。從 `platform-v1.3.1` 以後回到 `platform-v1.3.0` 時，1.3.0 的模板沒有 `PhotosIntegration` 的 `DependsOn: PhotosInvokePermission`：第 1 步取出模板之後、部署之前，在 `$WORK_DIR/api-gateway.yaml` 的 `PhotosIntegration` 底下加上 `DependsOn:` 與 `- PhotosInvokePermission` 兩行（和 `Type` 同一層），再照常部署（下方指令在取出模板之後會暫停，讓你在另一個終端機修改，見該指令的註解）。回復時呼叫權限的 `FunctionName` 改回照片函式，一樣會被取代，少了這個依賴，整合可能比照片函式的新權限先切回去，回復的那幾秒提交會失敗（見「API Gateway 改接任務服務的部署」的「回復」）。步驟：

```bash
# 假設已設定 AWS_PROFILE、AWS_REGION、AWS_ACCOUNT_ID、PROD_EXEC_ROLE_ARN（見「緊急回復（Python）」）
(
  set -euo pipefail
  : "${PROD_EXEC_ROLE_ARN:?請先在同一個終端機執行「緊急回復（Python）」開頭的環境設定（只要設定段，不要執行整個區塊）}"
  WORK_DIR="$(mktemp -d)"
  trap 'rm -rf "$WORK_DIR"' EXIT

  # 1. 找前一個平台發版 tag，取出該版的模板與參數檔（放在 repo 外）
  git fetch --tags
  git tag --list 'platform-v*' --sort=-version:refname | head
  PLATFORM_TAG="<前一個 platform-v tag>"
  git show "${PLATFORM_TAG}:infra/platform/api-gateway.yaml" > "$WORK_DIR/api-gateway.yaml"
  git show "${PLATFORM_TAG}:infra/params/prod-api-gateway.json" > "$WORK_DIR/prod-api-gateway.json"

  # 從 platform-v1.3.1 以後回到 platform-v1.3.0 時，要先在模板加上 DependsOn（見上文）：到另一個終端機編輯下面印出的暫存目錄裡的 api-gateway.yaml，存檔後回到這裡按 Enter；其他情況直接按 Enter
  echo "暫存目錄：$WORK_DIR"
  printf '%s' "確認模板與參數檔無誤後按 Enter 繼續部署："
  read -r _

  # 2. 更新 prod-api-gateway（和 Platform CD 相同的做法；沒有映像，不用查 ECR，也不傳其他參數）
  aws cloudformation deploy --stack-name prod-api-gateway \
    --template-file "$WORK_DIR/api-gateway.yaml" \
    --parameter-overrides "file://$WORK_DIR/prod-api-gateway.json" \
    --capabilities CAPABILITY_NAMED_IAM --role-arn "$PROD_EXEC_ROLE_ARN" --no-fail-on-empty-changeset
)
```

回復 `prod-photo-storage`（前一個 tag 必須不早於 `platform-v1.1.1`；變數沿用上面的設定）：

```bash
(
  set -euo pipefail
  : "${PROD_EXEC_ROLE_ARN:?請先在同一個終端機執行「緊急回復（Python）」開頭的環境設定（只要設定段，不要執行整個區塊）}"
  WORK_DIR="$(mktemp -d)"
  trap 'rm -rf "$WORK_DIR"' EXIT

  git fetch --tags
  git tag --list 'platform-v*' --sort=-version:refname | head
  PLATFORM_TAG="<前一個 platform-v tag，不早於 platform-v1.1.1>"
  git show "${PLATFORM_TAG}:infra/platform/photo-storage.yaml" > "$WORK_DIR/photo-storage.yaml"
  git show "${PLATFORM_TAG}:infra/params/prod-photo-storage.json" > "$WORK_DIR/prod-photo-storage.json"

  aws cloudformation deploy --stack-name prod-photo-storage \
    --template-file "$WORK_DIR/photo-storage.yaml" \
    --parameter-overrides "file://$WORK_DIR/prod-photo-storage.json" \
    --capabilities CAPABILITY_NAMED_IAM --role-arn "$PROD_EXEC_ROLE_ARN" --no-fail-on-empty-changeset
)
```

兩個 stack 都要回復時，先 `prod-photo-storage`、再 `prod-api-gateway`（和 Platform CD 的順序相同）。

之後：

1. 做漂移偵測與正式 API 的提交、狀態查詢確認功能恢復（見「驗證與漂移偵測」）。
2. **仍要用 revert 加 bump `infra/platform/VERSION` 讓 `main` 跟上**（版號要比最新的 `platform-v*` tag 更新，做法見「標準回復」），否則下次 Platform CD 會再把有問題的版本部署回去（第一版 `platform-v1.0.0` 例外，見下面的限制）。
   - **例外：回復正式 CORS 的來源時不要直接 revert**。例如 `platform-v1.1.0` 起正式只允許 GitHub Pages 的來源，部署後網站被擋下時，revert 會把模板恢復成 `*`，同時刪掉擋 `*` 的看守測試（`TestAPIGatewayProductionCorsRefusesOtherOrigins`、`TestBrowserOriginProblem`），看守就在沒人察覺的情況下消失。這時改成修正來源：從瀏覽器開發者工具的請求標頭找出網站實際送出的 `Origin`，把 `infra/platform/api-gateway.yaml` 的 `Mappings` 正式 `CorsAllowOrigin` 與 `infra/contract/platform/api_gateway_test.go` 的 `prodCorsOrigin` 改成它，保留兩個看守測試，再 bump `infra/platform/VERSION`。確實需要暫時恢復 `*` 時，要在 PR 寫明這個決定與理由，測試同步改成明確期望 `*`，不能只刪掉看守測試。
3. 立刻停用 `naver-prod-deployer` 的 access key。

限制（只適用於 `prod-api-gateway`）：`platform-v1.0.0` 是第一個平台版本，它之前沒有更早的 `platform-v*` tag 可退回。**Web 1.9.0 起，退到 `platform-v1.3.0` 之前（包括下面取 `backend-v2.0.2` 的模板的做法）都不適用，除非先把 Web 回復成舊 action 的寫法**（revert 加 bump Web 的版號，由 Web CD 部署，確認已部署；後端 3.0.0 部署之後這個前提也不成立，Web 不能回到 `web-v1.9.0` 之前，見「回復的下限」的 Web 那一列）：`platform-v1.3.0` 之前的模板與 `backend-v2.0.2` 的模板都沒有 Web 呼叫的三條新路由，退回之後 Web 的查詢與打包會得到 API Gateway 的 404。先回復 Web 之後，要退回 `platform-v1.0.0` 之前的狀態，只能取 `backend-v2.0.2`（API Gateway 改由平台發版線部署之前，由 Backend CD 部署的版本）的模板，它在移到 `infra/platform/` 之前的路徑（見下面的指令），參數檔的路徑沒有變。把子 shell 裡取出 `api-gateway.yaml` 與 `prod-api-gateway.json` 的兩行（也就是 `git show "${PLATFORM_TAG}:infra/platform/api-gateway.yaml" > …` 與 `git show "${PLATFORM_TAG}:infra/params/prod-api-gateway.json" > …`，位於 `WORK_DIR` 建立之後）換成下面兩行，子 shell 裡其餘步驟相同：

```bash
git show backend-v2.0.2:infra/api-gateway.yaml > "$WORK_DIR/api-gateway.yaml"
git show backend-v2.0.2:infra/params/prod-api-gateway.json > "$WORK_DIR/prod-api-gateway.json"
```

第一版時讓 `main` 跟上的做法不同：**不要整筆 revert 首次發版的 commit**，那個 commit 同時新增了 `infra/platform/VERSION`、Platform CI 與 Platform CD，revert 會連它們一起移除，之後的修正就不會由 Platform CD 部署。改成開一個 PR：保留平台的 workflow 與新路徑，只把舊模板的內容放回新路徑，確認正式參數檔仍是要用的值，再把 `infra/platform/VERSION` 調升成還沒有 tag 的新版號（例如 `1.0.1`），合併後由 Platform CI 觸發 Platform CD 部署。以下指令在這個 PR 分支上執行，第一行會把 `infra/platform/api-gateway.yaml` 整個換成舊版模板：

```bash
git show backend-v2.0.2:infra/api-gateway.yaml > infra/platform/api-gateway.yaml
git diff backend-v2.0.2 -- infra/params/prod-api-gateway.json   # 確認正式參數檔，沒有差異或差異是要保留的
echo 1.0.1 > infra/platform/VERSION                             # 版號要比最新的 platform-v* tag 更新
```

### AI 費用的緊急關閉

正式 API 的 `POST /api/photos/agent` 會呼叫 Anthropic 的模型，模型費用依用量計算。現有的防護有兩層：AI 路由的節流（每秒 2 個請求、突發 5 個，只限這一條路由，Python 路由不受影響），以及 Anthropic Console 的用量上限（Anthropic 帳戶的設定，不在 repo，建議一定要設）。節流只限制速度，沒有總量上限，所以需要一套可以立刻動手的關閉程序。程序分成「立即止血」與「長期關閉」：立即止血有兩種做法（1a 首選、1b 備案），都是 stack 外的手動變更，立刻生效、不需要發版：1a 已在 2026-12-03 的上線驗收演練成功，1b 沒有演練、是尚未實測的備案，只在 1a 失敗時才使用；長期關閉（2）要改模板並發版。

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

效果：AI 的提交與背景 worker 的呼叫都被 Lambda 節流而失敗，不會再呼叫模型；Python 路由不受影響（已經在執行中的解析會跑完）。**這是 stack 外的手動變更**：模板沒有設定保留並行數，漂移偵測也看不到這個屬性，所以恢復一定要自己做並確認，否則 AI 會一直失敗：

```bash
# 恢復：移除保留並行數的設定
aws lambda delete-function-concurrency --function-name prod-ai-parser-go-photo-parser

# 確認沒有殘留設定：回應裡不應該再有 ReservedConcurrentExecutions
aws lambda get-function-concurrency --function-name prod-ai-parser-go-photo-parser
```

演練結果（2026-12-03，取得使用者同意後對正式 Go 函式執行）：帳戶的 Lambda 並行上限只有 10（見「不設定保留並行數」），但這個帳戶允許把保留並行數設為 0。設為 0 之後，AI 請求回 HTTP 503，Python 路由維持正常；以 `delete-function-concurrency` 恢復後，`get-function-concurrency` 沒有輸出（沒有殘留設定）。所以 1a 可以直接使用；只有日後指令被拒絕（例如帳戶設定改變）時，才改用 1b。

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
5. 在這些完成之前，立即止血的設定維持不動；完成後再恢復（`delete-function-concurrency`），或保留。`prod-ai-parser` 本身可以留著（沒有路由就不會被呼叫），之後要不要刪除另行決定（它的 export 被 API stack 匯入時不能刪，路由移除後才可以）。

1a 的立即止血與恢復已在 2026-12-03 的上線驗收演練過一次（結果見 1a）；1b 沒有演練。測試環境的 AI 費用則由整個 stage 的節流限制（見「不設定保留並行數」），測試 stage 本來就只承載測試用的路由，所以整個 stage 節流是安全的。

## 發版檢查清單

模板或參數檔的變更無法在 CI 的測試環境預演，所以合併前先自己檢查：

**合併前：**

- [ ] **後端線**：後端程式、`infra/photo-resources.yaml` 或它的正式參數檔有變動，已在 `apps/backend` 以 `uv version --bump patch`（或 `minor`、`major`）bump `pyproject.toml` 的 `project.version`，`uv.lock` 跟著更新（沒 bump，Backend CD 只會略過並輸出 notice，變更不會部署；只改 `pyproject.toml` 而沒更新 `uv.lock`，CI 的 `uv sync --locked` 會失敗）。
- [ ] **平台線**：照片 bucket 的模板（`infra/platform/photo-storage.yaml`）、API Gateway 的模板（`infra/platform/api-gateway.yaml`）或它們的正式參數檔（`infra/params/prod-photo-storage.json`、`infra/params/prod-api-gateway.json`）有變動，已 bump `infra/platform/VERSION`（沒 bump，Platform CD 只會略過並輸出 notice，變更不會部署；改 bucket 的設定不必 bump 後端版號）。
- [ ] **bucket 設定的變更**（到期規則、版本控制、CORS）：PR 說明有寫預期的變更集內容；到期規則讓物件過期被刪除後無法回復，要寫明哪個前綴、幾天到期，並在本機以 `naver-test-deployer` 預演過。Platform CD 的略過說明分不出是哪份模板有未發布的變更（見「其他設計決策」的「照片 bucket 放在平台線」），只為 API Gateway bump 版號之前，先確認 `photo-storage.yaml` 沒有不該一起發布的變更。
- [ ] **Go 線**：Go 程式、`infra/ai-parser.yaml` 或 `infra/params/prod-ai-parser.json` 有變動，已 bump `apps/backend-go/VERSION`（沒 bump，Backend Go CD 只會略過並輸出 notice，變更不會部署）。
- [ ] 需要程式配合的路由或整合變更（新增 Python 或 Go 的路由、改整合屬性或 CORS 標頭），已拆成兩個 PR：先 bump 提供方（後端或 Go）的版號、確認它的 CD 成功，再以另一個 PR bump 平台版號（見「三條發版線的部署順序」）。
- [ ] 新增或移除 photo-storage 的 export，或函式線要開始（停止）匯入它時，已依「三條發版線的部署順序」拆成多個 PR，先後順序正確；export 的**值**要改（換 bucket、拆 bucket）時，改走過渡參數流程，不在同一個 PR 直接改。
- [ ] Backend CI（含模板檢查）、Backend Go CI、Platform CI、Infra CI 都通過（只有路徑有變動的 CI 會執行）。
- [ ] **共用模板或參數檔的變更，已經在測試環境預演過**：在本機以 `naver-test-deployer` 把這個分支的模板部署到測試環境（見「本機部署測試環境」，用 Deploy Test 不行，它固定使用 `main` 的模板；預演到合併之間有人執行 Deploy Test，會以 `main` 的模板蓋掉預演的結果，需要時先以 `gh workflow disable deploy-test.yml` 暫停，合併後再以 `gh workflow enable deploy-test.yml` 恢復）；或者合併後、bump 版號之前，先在 `main` 手動執行一次 Deploy Test，確認成功再 bump（這次合併對應的 CD 會因版號未 bump 而略過，屬於預期）。後一種做法的前提是目前宣告的版號已有對應的發版 tag：CD 判斷的是 tag 是否存在，不是這次有沒有 bump，上一次部署失敗而還沒有 tag 時，合併後 CI 成功就會觸發正式部署，等不到預演；這時只能在合併前用分支的模板在本機預演。
- [ ] 變更 IAM 權限、API 路由或刪除政策時，PR 說明有寫預期的變更集內容。
- [ ] 改到 Python 的受管政策時，已確認正式政策的版本數少於 5；有人在 stack 之外替它建立過版本時，先請帳戶擁有者刪除非預設的舊版本（CloudFormation 更新時只保留上一個版本，正常情況下維持 2 個）。
- [ ] **首次上線（或刪除後重建）**：合併前已依「首次建立 `prod-ai-parser`」在本機建立 `prod-ai-parser`，並以新增的 `NaverProdDeployerPolicy` 版本部署帳戶基礎 stack。原因：`prod-api-gateway` 無條件匯入 `prod-GoFunctionArn`，`prod-ai-parser` 不存在時 Platform CD 的更新會失敗並回滾；Backend Go CD 也只能更新既有的 stack，不能建立它。`prod-photo-storage` 也必須先存在並匯出 `prod-PhotoBucketName`，否則 `prod-photo-resources` 的更新會因匯入不到而失敗並回滾；`prod-photo-resources` 也必須先存在並匯出 `prod-JobServiceFunctionArn`，否則 `prod-ai-parser`（Go 1.0.7 起）的更新同樣會因匯入不到而失敗並回滾。
- [ ] 沒有改動 export 名稱（已被匯入的 export 不能改名或移除）。
- [ ] 沒有把帳號 ID、含帳號 ID 的 ARN、測試 API 的 ID 或網址、secret 的 ARN 寫進任何檔案。
- [ ] 改帳戶模板的話，已確認大小仍低於 51,200 位元組，且知道要在合併後由本機部署。

**合併後：**

- [ ] 有 bump 後端版號時，Backend CD 的 `build`、`deploy`、`release` 三個 job 都成功，並建立了 `backend-v<version>` tag 與 Release；`prod-photo-resources` 的漂移偵測沒有差異。沒有 bump 時它應該是成功並輸出略過的 notice（三個路徑）。
- [ ] 有 bump `infra/platform/VERSION` 時，Platform CD 的 `build`、`deploy`、`release` 三個 job 都成功，並建立了 `platform-v<version>` tag 與 Release；`prod-photo-storage` 與 `prod-api-gateway` 的漂移偵測沒有差異。沒有 bump 時它應該是成功並輸出略過的 notice：若 notice 說平台模板資料夾或兩個正式參數檔（photo-storage、API Gateway）有變更，代表那些變更還沒部署，要 bump `infra/platform/VERSION`。
- [ ] 有 bump `apps/backend-go/VERSION` 時，Backend Go CD 的 `build`、`deploy`、`release` 三個 job 都成功，並建立了 `backend-go-v<version>` tag 與 Release；`prod-ai-parser` 的漂移偵測沒有差異。沒有 bump 時它應該是成功並輸出略過的 notice：若 notice 說 Go 程式、模板或正式參數檔有變更，代表那些變更還沒部署，要 bump `apps/backend-go/VERSION`。
- [ ] 正式 API 的提交、狀態查詢與打包都正常。
- [ ] 同一次合併同時改了兩條以上發版線互相依賴的檔案時，確認提供方的 CD 先成功（見「三條發版線的部署順序」）。
- [ ] 第一次合併後，確認三個 CD 的 `deploy` job 拿到 `production` environment 的 `AWS_ACCOUNT_ID`（三個呼叫端都有指名傳入；取得 AWS 憑證前的檢查通過），environment 的部署分支規則與 OIDC `sub` 都套用在被呼叫的 `deploy` job（這些只能在實際執行後確認）。
- [ ] 第一次由 Platform CD 部署（`platform-v1.0.0`）時，`deploy` job 的 log 顯示 `prod-api-gateway` 沒有變更（模板內容與 `backend-v2.0.2` 部署的相同），`platform-v1.0.0` 的 tag 與 Release 建立在合併的那個 commit 上。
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
| 正式 HTTP API 被刪除 | 正式執行角色以「既有的 API ID」限定範圍，新的 API 有新的 ID，執行角色管不到，**無法從零重建**。需要由帳戶擁有者以管理身分在 stack 外重建 API，更新 `infra/params/naver-account-bootstrap.json` 的 `ProdApiId` 並重新部署帳戶基礎 stack，再依「重新匯入正式資源」接管。**API ID 會改變，正式網址跟著改**，要更新 Web 的 `VITE_API_BASE_URL` 並重新部署 Pages。若需要重建正式 API 變成常態，改以標籤限定正式 API（與測試一致） |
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

這一節的查詢都用 CloudWatch Logs Insights，要先選對日誌群組：照片函式 `/aws/lambda/<stack 名稱>-python-photo-parser`、任務服務 `/aws/lambda/<stack 名稱>-python-jobs`、打包服務 `/aws/lambda/<stack 名稱>-python-packager`、Go 函式 `/aws/lambda/<stack 名稱>-go-photo-parser`。各紀錄的欄位以印出它的模組說明為準。Go 函式的查詢見 [`apps/backend-go/README.md`](../apps/backend-go/README.md) 的「任務服務客戶端」與「結構化紀錄與用量」。

### 期限之後送到的結果會被丟掉

任務服務被節流或執行失敗時，`complete` 的非同步重試可能拖過任務期限：任務改成逾時失敗，已付費的 AI 解析結果被丟掉。這是「期限之後不會出現 `completed`」的取捨，接受。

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

三個訊號持續出現時，先看「其他設計決策」的「不設定保留並行數」裡「任務服務的並行名額會被擠掉」那一項。

### 呼叫任務服務的往返時間

照片函式（擷取 worker）與打包服務每次呼叫任務服務，都在自己的日誌群組印一行 `job_service_call`（欄位見 `apps/backend/src/jobs/client.py`）。看每個操作的筆數與往返時間：

```text
filter event = "job_service_call"
| stats count(), avg(duration_ms), max(duration_ms) by op, outcome
```

### 打包為什麼失敗或被略過

在打包服務的日誌群組查。紀錄的意思與 `reason` 的值見 `apps/backend/src/packager/worker.py` 與 `apps/backend/src/packager/service.py` 的 `PackageClaimOutcome`、`PackageResultOutcome`。

- **失敗的打包數與原因**：期限之後才發生的非預期失敗，會先印一行真正原因的 `package_failed`，寫入結果時發現已過期限、收斂成 1004 後再印第二行，所以要依 `package_id` 去重，原因看較早那一行：

  ```text
  filter event = "package_failed"
  | stats earliest(error_code) as cause_code by package_id
  | stats count() by cause_code
  ```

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

  這兩種紀錄的 `reason` 常是 `deadline_passed` 時，對照打包服務函式的 `Throttles` 指標，確認是不是並行名額被節流、拉長了事件排隊；必要時調長 `PACKAGE_LIFETIME_SECONDS`（合約測試要求它至少比函式的 `Timeout` 長 60 秒）。

- **被 Lambda 強制結束的執行**沒有打包 log，原因要看同一個 request id 的 `REPORT` 行：撞到執行時限時帶 `Status: timeout`（不會另外印 `Task timed out`），記憶體用完時帶 `Status: error` 與 `Error Type: Runtime.OutOfMemory`。之後這個打包會由期限收斂，印一行 1004 的 `package_failed`。

## 其他設計決策

### 不設定保留並行數

Go 函式（測試與正式）與 Python 函式（含打包服務函式與任務服務函式）都沒有設定 Lambda 的「保留並行數」（`ReservedConcurrentExecutions`）：

- 帳戶的 Lambda 並行上限只有 10，由帳戶內所有函式共用；Lambda 一律保留 100 個未保留並行數，所以上限 10 的帳戶無法替任何函式設定大於 0 的保留並行數。這條限制只針對大於 0 的值：保留並行數會從未保留的並行數池扣除，而未保留的部分必須至少留下上面說的 100 個，上限 10 做不到；設為 0 不會占用任何並行數，不受這條限制，所以可以用於緊急止血（2026-12-03 已演練，見「AI 費用的緊急關閉」）。
- AI 費用改由 API stage 的節流限制：**測試環境整個 stage 節流**（每秒 2 個請求、突發 5 個），因為測試 stage 只有測試用的路由；**正式環境只對 AI 路由節流**（同樣每秒 2 個請求、突發 5 個），因為正式 stage 還承載既有的 Python 路由，不能整個 stage 節流（HTTP API 不支援 AWS WAF，路由層級的節流只能以 stage 的 `RouteSettings` 設定）。
- 代價：10 個並行數是共用的，Go 函式（測試或正式）大量執行時，可能讓正式的 Python 函式或其他專案的函式被節流。
- 要立刻停掉正式的 AI 解析時，保留並行數是「緊急止血」才用的手動設定，不由模板管理（見「AI 費用的緊急關閉」）；2026-12-03 的演練確認這個帳戶允許把正式 Go 函式的保留並行數設為 0。
- 日後在 Service Quotas 把帳戶的並行上限調高之後，可以用模板加回保留並行數。
- **任務服務的並行名額會被擠掉**：任務服務同時承接沒有節流的 `GET /api/jobs/{job_id}` 輪詢、一般任務的提交，以及 Go 函式與擷取 worker 的內部呼叫，又不能保留並行數。輪詢量大時會擠掉 `create` 與 `claim`（回 503，可以恢復）和 `complete`（結果可能被丟掉，見「期限之後送到的結果會被丟掉」）。那一節的三個訊號持續出現時，再評估兩個對策：對 `GET /api/jobs/{job_id}` 加節流（平台 patch），或用同一個映像拆出只收內部呼叫的函式。

### Python 自呼叫權限涵蓋帶版本的函式 ARN

Python 函式會以非同步方式呼叫自己來跑背景工作：後端 3.0.2 之前，照片函式與打包服務函式都這樣做；3.0.2 起只剩打包服務函式（照片函式的擷取 worker 由任務服務派送，它的自呼叫權限 `LambdaSelfInvoke` 已收回）。當時兩個環境的 Python 執行角色（與 Go 的角色）都允許對 `function:<名稱>` 與 `function:<名稱>:*` 呼叫，這樣日後改用 alias 或版本 ARN 時，自呼叫才不會被拒絕。這是這次基礎設施變更中，唯一主動擴大的正式權限。打包服務函式的角色同樣允許呼叫自己（不帶版本與 `:*` 兩種 ARN），因為打包 worker 由打包服務以自己的函式 ARN 非同步派送。

### API Gateway 是獨立的平台發版線

API Gateway 原本跟著 Backend CD 一起部署，所以只改路由、CORS 或節流也要 bump 後端版號、重建 Python 映像。它現在放在 `infra/platform/`，有自己的版號檔、CI 與 CD（Platform CI、Platform CD，tag 是 `platform-v<version>`）：

- 改 API 的路由或節流不必 bump 後端版號，也不會牽動 Python 的映像與函式；只改 Python 或 Go 也不會重新部署 API Gateway。
- 代價是部署順序不再自動保證：以前 Backend CD 在同一個 run 先更新 `prod-photo-resources`、再更新 `prod-api-gateway`，新增 Python 路由時程式一定先上線；現在需要程式配合的路由或整合變更，要自己拆成兩個 PR、先發提供方（見「三條發版線的部署順序」）。沒有為此加自動化，出現一次失敗再考慮。
- 三條線各自序列化、互不等待：函式的 stack 與 API Gateway 的 stack 可以同時更新，因為換映像不改變函式 ARN，export 名稱又由兩邊各自的測試與對照測試固定。
- 平台模板放在 `infra/` 底下的子目錄 `infra/platform/`：版號檔和模板放在一起，目錄的變動就是 Platform CI 的觸發路徑；Infra CI 的 `cfn-lint` 範圍因此是 `infra/*.yaml infra/platform/*.yaml`（不用 `infra/**/*.yaml`，因為 `infra/contract/testdata/` 有刻意寫壞的 YAML 樣本）。
- 一致性檢查的 `shared` 與 `platform` 子套件共用根套件 `infra/contract` 的輔助函式與刪除政策分類表，只在根套件維護一份（見「一致性檢查」）。
- 照片 bucket 也由這條平台線部署：平台線的兩個 stack 依序更新，photo-storage 在前（見下一節）。

### 照片 bucket 放在平台線

照片 bucket（正式是 `naver-blog-download-jobs`）原本是 Python 與 Go 兩個後端共用的資料層。Go 改經任務服務之後，Go 的 stack 不再碰它（Go 1.0.8 起模板也沒有儲存桶的權限），只剩 Python 會直接讀寫它。2026-12-09 它從 Python 的 stack（`prod-photo-resources`、`test-photo-resources`）搬到 `prod-photo-storage`、`test-photo-storage`（模板是 `infra/platform/photo-storage.yaml`），由平台發版線部署：正式環境由 Platform CD，測試環境由 Deploy Test。搬的是**同一個** bucket：以 CloudFormation 的資源匯入接管，名稱、物件與設定都沒有改變。這樣放的理由：

- 改 bucket 的設定（到期規則、加密、版本控制、CORS）是照片資料的約定，不該綁在 Python 的版號與 Backend CD 上；每次 Python 發版，也不會再對裝著正式資料的 stack 跑變更集。
- Go 的 stack 不再依賴 Python 的 stack 取得 bucket 名稱，兩條函式線之間沒有不必要的耦合。
- 平台線因此同時在函式線的上游（photo-storage 提供 bucket 名稱，只有 Python 的 photo-resources 匯入它）與下游（API Gateway 匯入函式的 ARN）；stack 之間的依賴仍是單向：photo-storage → photo-resources → api-gateway。對應的部署先後規則見「三條發版線的部署順序」。
- 到期規則因此由平台線發版：ZIP 的保存期（`packages/` 的到期規則）在平台模板，預簽網址的效期在 Python 程式，拆服務時要寫明每個前綴的規則由誰審查。

**為什麼不自成一條發版線**：每條線都要多一組 workflow 與看守測試。等 #63 讓新增發版線變便宜、bucket 設定變更變頻繁，或拆服務後出現更多儲存資源時再評估。

**已知限制（追蹤在 #197，預定在調整 bucket 到期規則的 #73 之前處理）**：Platform CD 的略過說明以整個 `infra/platform` 資料夾為單位，分不出是哪份模板有未發布的變更。例如 bucket 的到期規則改了卻沒有 bump，之後一個只為 API Gateway bump 的版本會把到期規則一起部署出去（被刪掉的物件無法回復），略過的 notice 也看不出是哪一份模板有變更。在拆開之前，依「Platform CI 與 Platform CD」與發版檢查清單的做法先確認 `photo-storage.yaml` 有沒有未發布的變更。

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
