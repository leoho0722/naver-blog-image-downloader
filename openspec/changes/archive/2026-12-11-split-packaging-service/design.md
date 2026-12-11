## Context

- Python 後端目前只有一支函式（正式 `naver-blog-image-downloader`，測試 `test-photo-resources-python-photo-parser`），用 Playwright 映像，同時負責一般擷取、任務查詢、打包與打包 worker。打包 worker 由這支函式以 `context.invoked_function_arn` 非同步呼叫自己執行。
- 打包流程的現況（`apps/backend/src/routes/photos.py`、`packager/service.py`、`packager/worker.py`）：
  - 入口的檢查順序是「缺 `job_id` → `indices` 格式 → `jobs.service.get_packageable` → 查快取 → 建立打包並派送 worker」。
  - 入口與 worker 都會經 `get_packageable` 讀任務；AI 任務逾期時以條件寫入把任務改成失敗。
  - 打包 log 寫在 `jobs/{package_id}/{package_id}_logs.json`（放錯位置，#72）。
- 這支函式的角色對 `jobs/*` 與 `packages/*` 都能讀寫。`/tmp` 是 512 MB，擷取與打包共用。#64 的測試環境演練中，同一個執行環境擷取 3 次後 `/tmp` 被佔滿，之後的打包都失敗（#97）。
- 部署限制：
  - Backend CD 經共用部署 workflow 只建一個 Python 映像，以 `PythonImageUri` 更新 `prod-photo-resources`。
  - Deploy Test 的模板與參數檔一律取自 `main`，映像取自輸入的分支。
  - 正式執行角色 `naver-cfn-exec-prod` 只允許既有的 Python 資源（逐一列名）與 `prod-ai-parser-*` 開頭的 Go 資源；測試執行角色允許 `test-*` 開頭的資源。
  - 帳戶基礎模板 `infra/account-bootstrap.yaml` 目前 50,938 位元組，直接送出的上限是 51,200；這個 stack 由擁有者以 `naver-prod-deployer` 在本機部署。
- 帳戶 Lambda 並行上限是 10，沒有申請調高（`02-launch-ai-parser-in-production` 的「費用上限只靠 AI 路由節流」）。
- 目標架構與順序見 #76：先拆打包服務（#65，這個 change），再拆任務服務（#66），最後切換路由（#75）。

## Goals / Non-Goals

**Goals:**

- 打包的入口邏輯與打包 worker 在新的打包服務函式執行，不載入 Playwright，有自己的角色、日誌群組與 `/tmp`。
- 原函式仍是 `POST /api/photos` 的入口，`package` 與 `package_status` 的 HTTP 回應（狀態碼、欄位、訊息）不變，只有兩個例外：識別碼不是字串時改回 400（見「原函式以同步呼叫轉給打包服務」），打包服務被節流時回 503（見「打包服務被節流時回 503」）。
- 完成後打包服務是 `packages/` 唯一的讀寫者；原函式不再有 `packages/` 權限，也不再執行打包 worker。
- 打包服務匯出函式 ARN，讓 #67 可以直接把打包路由接到它。

**Non-Goals:**

- 不新增 API 路由，也不改 API Gateway（#67）。
- 不拆任務服務，也不改任務規則；打包服務暫時直接讀寫 `jobs/`（#66 收回）。
- 不做不含 Playwright 的精簡映像，不改共用部署 workflow、Backend CD、Deploy Test 與 Backend CI 的映像流程。
- 不改打包函式的記憶體、逾時與 `/tmp` 大小，也不處理擷取留在 `/tmp` 的檔案（#97）。
- 不搬打包 log 的位置（#72），不改 ZIP 的寫法（#71），不改 `packages/` 的到期規則（#73）。
- 不改 Go 後端與 Web。
- 不設定保留並行數，也不申請調高帳戶並行上限（除非下面「拆分前先看並行數」的條件成立，再由擁有者決定）。

## Decisions

### 打包服務沿用同一個映像，以 ImageConfig 換入口

打包服務函式的 `Code.ImageUri` 也是 `PythonImageUri`，以 `ImageConfig.Command: ["packager_app.lambda_handler"]` 指定入口；Dockerfile 的 `ENTRYPOINT`（awslambdaric）與 `CMD`（原函式的 `app.lambda_handler`）不變。`packager_app` 只匯入打包需要的模組，不匯入 `extraction` 或 Playwright。

- 理由：共用部署 workflow 刻意只支援一個映像（`04-add-platform-release-line` 的「共用部署 workflow 改成映像可選」：零個或一個映像），Backend CD、Deploy Test 與 CI 的契約測試都逐字固定了單一映像；帳戶基礎模板也只剩 262 位元組，放不下兩個新的 ECR repository。把打包移到自己的函式、自己的角色與 `/tmp`，用同一個映像就達得到。
- 替代方案：照「後端與 CI/CD 對齊計畫」新增精簡映像。不採用（擁有者 2026-12-11 決定），延到 #66 任務服務也需要時再評估。

### 打包服務的內部 API：request_package 與 get_package

打包服務以 Lambda 直接呼叫（`RequestResponse`）接受兩種操作，事件內容是 `{"op": ...}`，回傳 JSON 物件；錯誤以固定代號表示，只有原函式的 HTTP 入口轉成狀態碼。形狀見 Implementation Contract。

- 理由：沿用計畫為任務服務定下的內部 API 寫法（操作式、固定錯誤代號、附 `retryable`），兩個服務的內部呼叫長得一樣。
- 內部 API 只是包住 `02-split-python-backend-by-responsibility` 的「打包服務的介面」：`request_package` 與 `get_status` 的回傳形狀、預設值與驗證順序都不變，只是改由打包服務呼叫。那個決定的理由（入口不依賴打包的內部模組）照樣成立：入口改經 `packager/client.py`，不碰 `selection` 等模組。對外仍是 `/api/photos` 的兩個 action（`web-app-with-backend-packaging` 的「後端打包服務架構：擴充現有 /api/photos endpoint」），新路由由 #67 處理。
- 錯誤訊息由打包服務決定，入口只負責把代號對應成狀態碼；#67 讓 API Gateway 直接接到打包服務時，同一份訊息可以沿用。
- 內部請求本身格式錯（不是物件、不認得的 `op`、缺少識別碼）用 `bad_request`，和使用者送錯照片選擇的 `invalid` 分開（擁有者 2026-12-11 依架構審查決定）。兩支函式是 stack 裡兩個各自更新的資源，部署當下可能短暫版本不一致；這類內部錯誤若也回 400，使用者會看到內部訊息，錯誤監控也看不到。所以原函式把 `bad_request` 與任何不認得的代號都當成服務錯誤（未處理的錯誤，API 回 500）。
- 替代方案：打包服務直接回傳 HTTP 形狀（狀態碼加本文）。不採用：內部呼叫會綁死在 HTTP 上，任務服務也要求只有對外入口轉成狀態碼。

### 原函式以同步呼叫轉給打包服務

`routes/photos.py` 的 `package` 先檢查 `job_id`，`package_status` 先檢查 `package_id`：缺少、空字串或不是字串都照舊回 400（`缺少 job_id 參數`／`缺少 package_id 參數`），不呼叫打包服務。通過檢查後，`package` 把 `job_id` 與原樣的 `indices` 交給打包服務的 `request_package`，`package_status` 把 `package_id` 交給 `get_package`。`indices` 的格式驗證、讀任務、查快取、建立打包與派送 worker 都在打包服務裡依原本的順序進行，所以「缺 `job_id` → `indices` 格式 → 讀任務」的順序不變。

- 呼叫用 `workers.invoke_sync`（新增，與 `invoke_async` 放在一起，因為只有 `workers.py` 與 `storage/s3.py` 可以匯入 boto3）。它只嘗試一次：`request_package` 每次都會建立新的打包文件，重試可能派送兩個 worker。
- boto3 的 Lambda client 預設會自己重試（節流、5xx 與連線錯誤），讀取逾時預設 60 秒。所以 `invoke_sync` 建立 client 時要明確設定：總嘗試次數 1（關閉 SDK 的重試）、連線逾時 5 秒、讀取逾時 25 秒。讀取逾時要短於 API Gateway 的 30 秒整合逾時，原函式才不會在使用者已收到錯誤後還在等。25 秒是估計值，前提是打包服務冷啟動加上 `request_package` 遠低於它；3.5 的演練會記錄閒置後第一個 `package` 請求的耗時，超過 15 秒就停下來重新決定（架構審查 2026-12-11 指出）。
- 設定要匯入 `botocore.config.Config`。邊界規則放行 `workers.py` 匯入 `botocore.config`，其他 botocore 模組仍只有 `storage/s3.py` 能匯入；不走 `boto3.session.Config` 這種剛好避開規則的寫法。
- 打包服務的函式名稱由環境變數 `PACKAGER_FUNCTION_NAME` 提供，值來自模板對打包服務函式的 `Ref`。
- 不是字串的識別碼（例如數字 `42`）現在會被當成 S3 key 的一部分去查，查不到回 404；拆分後改在入口回 400。Web 一律送字串，這只影響手動組出的請求；內部 API 因此可以只接受字串。
- 替代方案：非同步呼叫後讓入口自己讀打包文件。不採用：入口要回應快取命中、拒絕原因與新的 `package_id`，必須等打包服務的結果。

### 打包服務被節流時回 503

打包服務沒有並行名額、呼叫被 Lambda 拒絕（`TooManyRequestsException`）時，`workers.invoke_sync` 拋出 `workers.ServiceThrottledError`，原函式回 HTTP 503 與 `{"error": "打包服務忙碌中，請稍後再試。"}`。辨識用 `client.exceptions.TooManyRequestsException`，不必匯入 botocore 的錯誤型別。

- 理由：轉呼叫期間每次 `package_status` 都佔 2 個名額。回 500 時，Web 的輪詢收到沒有任務狀態的 500 會直接進入錯誤畫面，背景的打包其實還在跑；回 503 時，Web 既有的「唯讀請求遇到 502、503、504 自動重試」會吸收掉 `package_status` 的短暫節流。`package` 會建立打包，Web 不重送 503，使用者看到錯誤後自行重試。這也和 #66 計畫的 `unavailable`／`retryable` 一致（擁有者 2026-12-11 依架構審查決定）。
- 替代方案：維持 500，在設計寫明輪詢會中止。不採用：拆分讓這個情況變多，使用者看到的失敗其實不是失敗。

### 打包服務暫時讀寫 jobs/

任務服務拆出前，打包服務照舊經 `jobs.service.get_packageable` 讀任務、收斂逾期的 AI 任務，打包 log 照舊寫在 `jobs/{package_id}/`。所以它的角色在 `jobs/*` 有 `s3:GetObject` 與 `s3:PutObject`。#66 改成呼叫任務服務的 `get_packageable` 時收回。

- 理由：打包程式可以原封搬過去，打包規則、拒絕訊息與 log 位置都不變（擁有者 2026-12-11 決定）。
- 替代方案：由原函式先檢查任務，再把照片網址傳給打包服務，角色只開 `packages/`。不採用：worker 不能再重讀任務，打包 log 要先搬到 `packages/`（等於把 #72 併進來），#66 時接法還要再改一次。

### 正式資源以 prod-photo-resources- 前綴放行

正式執行角色比照 Go 的 `prod-ai-parser-*`，把 `prod-photo-resources-*` 加進函式、角色（含內嵌政策）、`iam:PassRole` 與日誌群組 `/aws/lambda/prod-photo-resources-*` 的允許範圍；既有的 Python 資源仍逐一列名。打包服務的角色只用內嵌政策，所以不必放行新的受管政策。帳戶基礎模板以精簡 YAML 註解騰出空間，不改成經 S3 上傳模板。

- 理由：新資源的名稱由 stack 名稱衍生，以前綴放行和 Go 的做法一致，#66 的任務服務也會落在同一個前綴下，不必再改一次帳戶基礎 stack。精簡註解是 `02-launch-ai-parser-in-production` 的「帳戶基礎 stack 的正式 Go 範圍」已定的處理方式。
- 測試環境不必改：測試執行角色本來就允許 `test-*`，`naver-test-boundary` 也允許 `test-*` 的函式互相呼叫與寫入 `/aws/lambda/test-*`。
- 替代方案：逐一列出打包服務的名稱。不採用：#66 又要改一次帳戶基礎 stack，模板空間也更緊。

### 模板加入打包服務但不升後端版號

第一個 PR 同時改帳戶基礎模板與 photo-resources 模板，不升 `apps/backend/pyproject.toml` 的版號；Backend CD 只會略過，並在 notice 列出模板尚未部署。帳戶基礎 stack 在第一個 PR 合併前，由本機以分支上的模板部署（比照 `02-launch-ai-parser-in-production` 的「上線順序」）。第二個 PR 升版號，由 Backend CD 一起部署模板與程式。

- 理由：Deploy Test 的模板一律取自 `main`，打包服務的模板必須先進 `main`，第二個 PR 才能用 Deploy Test 演練；而第一個 PR 的映像還沒有打包服務的入口，不該觸發正式部署。
- 代價：第一個 PR 合併後到第二個 PR 部署前，`main` 的模板比正式環境多一支打包服務。這段期間若有其他 PR 升後端版號，Backend CD 會一併建立這支打包服務；它的映像還沒有打包服務的入口，但原函式還不會呼叫它，所以只是閒置。帳戶基礎 stack 已在合併前部署，這個部署不會因為權限而失敗。

### 每個 PR 合併前先在測試環境演練

比照 `move-photo-bucket-to-storage-stack` 的「測試環境先演練，每一步都在合併前完成」：

- 第一個 PR 與第三個 PR 改了模板，而 Deploy Test 的模板一律取自 `main`，所以要以 `naver-test-deployer` 在本機用分支上的模板更新 `test-photo-resources`。第一個 PR 的映像參數沿用 stack 上的值；第三個 PR 先以 Deploy Test 部署分支（建置並推送映像），再用分支上的模板更新，映像參數沿用剛部署的值。
- 從本機演練到那個 PR 合併之前，以 `gh workflow disable deploy-test.yml` 暫停 Deploy Test，合併後以 `gh workflow enable deploy-test.yml` 恢復，再以 Deploy Test 部署 `main`。暫停的原因：這段期間以 `main` 的舊模板部署，第一個 PR 演練建立的打包服務資源會因 `RetainExceptOnCreate` 被留下、脫離 stack，之後再以新模板部署時，同名資源已存在而失敗（推論，未實測）。
- 第二個 PR 沒有改模板，直接以 Deploy Test 部署分支演練。

### 合併前預覽正式 stack 的變更清單

比照 `03-remove-whats-new` 的「合併前預覽正式 stack 的變更清單」：第二個與第三個 PR 合併前，以暫時啟用的 `naver-prod-deployer`，用 `main` 加上那個 PR 的模板、正式參數檔、`--role-arn` 指定的正式執行角色，以及正式函式目前的映像 digest，對 `prod-photo-resources` 建立一份不執行的變更清單。逐項向擁有者說明後刪除，再合併。

- 第二個 PR 預期：新增打包服務的函式、角色與日誌群組；修改原函式（多了 `PACKAGER_FUNCTION_NAME`）與 Python 受管政策（多了呼叫打包服務）；沒有任何資源被替換（Replacement）。
- 第三個 PR 預期：只修改原函式（移除 `IMAGE_HOSTS`）與 Python 受管政策（移除 `packages/*`）；沒有替換。

### 原函式在第三個 PR 才交出打包權限

第二個 PR 部署後，原函式不再處理打包請求，但仍保留 `packages/*` 權限、`IMAGE_HOSTS` 與打包 worker 的註冊，用來處理部署當下已排入佇列、送到原函式的打包 worker 事件。第三個 PR 才移除這些。

- 理由：同一次部署就收回時，CloudFormation 先更新政策、後更新函式程式碼，中間正在處理的打包會失敗；已排入佇列的打包 worker 事件會被原函式忽略，打包就一直停在 `processing`（擁有者 2026-12-11 決定分成三個 PR）。
- 第三個 PR 之後，原函式收到 `_worker_type: "package"` 的事件時照「不認得的 worker 類型」忽略。

### 拆分前先看並行數

第二個 PR 合併前，讀取帳戶過去 14 天 `AWS/Lambda` 的 `ConcurrentExecutions`（最大值）與 `Throttles`（總和）。兩個條件都成立才照原計畫維持上限 10：最大並行數不超過 6，而且沒有任何節流。任一條件不成立就暫停，由擁有者決定是否申請調高上限。

- 理由：轉呼叫期間，原函式等待打包服務回應時同時佔 2 個名額，打包 worker 照舊佔 1 個。等待時間是估計值：打包服務熱啟動時不到 1 秒，冷啟動時可能數秒；3.5 的演練會記錄實際耗時。門檻留 4 個名額給這段重疊與 Go 的 AI 解析。

### 每個入口只執行自己負責的 worker 類型

`workers.dispatch` 多一個參數，列出這個入口負責的 worker 類型；事件的類型不在清單裡就忽略。原函式在第二個 PR 列 `photos` 與 `package`，第三個 PR 只列 `photos`；打包服務只列 `package`。沒帶 `_worker_type` 的事件照舊當成 `photos`。

- 理由：註冊表是同一個行程共用的。測試會在同一個行程同時載入兩個入口，正式環境日後也可能有模組間接匯入另一種 worker；只靠「有沒有匯入」決定會不會執行，打包服務就可能執行擷取 worker。由入口明列類型，行為不受匯入順序影響。
- 替代方案：每個入口各自建立註冊表。不採用：`@worker` 裝飾器要知道自己屬於哪個入口，改動比較大。

### 打包服務入口不載入 Playwright，由邊界測試看守

`tests/test_architecture_boundaries.py` 新增一條規則：從 `src/packager_app.py` 出發的匯入鏈不得包含 `extraction` 或 `playwright`。

- 理由：換入口的好處建立在「打包服務不載入 Playwright」上；日後有人在打包模組裡匯入擷取程式時，測試要能擋下。

### 測試替身依函式名稱分派 Lambda 呼叫

流程測試的 `FakeLambda` 要能處理 `RequestResponse`：
- 依 `FunctionName` 找到 `flow_wiring` 登記的處理函式，執行後把回傳值包成可讀取的 `Payload`。`flow_fakes` 照舊不匯入後端模組，處理函式由 `flow_wiring` 登記。
- 照正式環境跨過 Lambda 邊界的樣子模擬：
  - 事件與回傳值都經過 JSON 序列化再解析，處理函式回傳了不能轉成 JSON 的值（例如 dataclass）時，測試會失敗。
  - 處理函式拋出例外時，不讓例外穿出 `invoke()`，改回 `{"StatusCode": 200, "FunctionError": "Unhandled", "Payload": <errorMessage 與 errorType 的 JSON>}`。
  - 可以安排下一次呼叫被節流（拋出替身自己的 `exceptions.TooManyRequestsException`），或回傳不是 JSON 物件的內容。
- 同步呼叫另外記在一份清單，`invocations` 照舊只記 `Event` 呼叫（也就是 worker 派送）。既有測試對 `invocations` 的斷言因此照舊代表「派送了幾個 worker」，不必因為多了同步呼叫而全部改寫。
- `flow_wiring` 為打包服務準備自己的 context（函式名稱與 `invoked_function_arn` 都和原函式不同），並設定原函式的 `PACKAGER_FUNCTION_NAME`。`run_dispatched_workers` 依 `Event` 呼叫的函式 ARN，把事件交給原函式或打包服務的入口。
- 既有測試會用 `Backend.handle_event` 把手動組出的 `package` worker 事件直接交給入口（`test_packaging_flow.py`、`test_ai_packaging.py` 與 `test_ai_image_download.py` 的 `run_package_worker`）。`handle_event` 改成照正式環境的流向分派：`_worker_type` 是 `package` 的 worker 事件交給打包服務入口，其他事件交給原函式入口；另外提供指定入口的方法，給「入口忽略不負責的 worker 事件」這類測試使用。這樣第三個 PR 讓原函式忽略 `package` 事件後，這些測試不必改。

- 理由：既有的打包情境測試都經 `app.lambda_handler` 進入；讓替身照真實的呼叫路徑分派，這些測試就能證明 HTTP 回應不變。第二個與第三個 PR 要改的既有斷言只有兩類：斷言打包 worker 派送對象的測試，改成斷言打包服務的 ARN；`test_propagate_s3_error_reading_package_state` 原本斷言 S3 的 `ClientError` 從原函式拋出，跨過邊界後改成斷言原函式拋出 `workers.ServiceInvocationError`，並確認打包服務那一側確實因 `AccessDenied` 以函式錯誤結束。

## Implementation Contract

### 使用者與維運者看到的行為

- `POST /api/photos` 的 `package` 與 `package_status`：狀態碼、回應欄位與訊息都和現在相同，只有兩個例外：識別碼不是字串時回 400，打包服務被節流時回 503。
- 打包的入口邏輯與打包 worker 都在打包服務函式執行，日誌寫在 `/aws/lambda/<stack 名稱>-python-packager`。被擋圖片主機的 `image_host_blocked` 紀錄也改在這個日誌群組。
- 第三個 PR 之後，原函式的角色沒有 `packages/*` 權限，函式沒有 `IMAGE_HOSTS`，也不執行打包 worker。

### 打包服務的入口 `packager_app.lambda_handler(event, context)`

- 事件含 `_async_worker` 時交給 `workers.dispatch(event, {"package"})`：只執行 `package` worker，其他類型（包括沒帶 `_worker_type`、被當成 `photos` 的事件）都忽略，不管同一個行程是否載入了其他 worker。
- `{"op": "request_package", "job_id": <非空字串>, "indices": <任何 JSON 值，可省略>}`：執行 `packager.service.request_package(job_id, indices, context)`。
- `{"op": "get_package", "package_id": <非空字串>}`：執行 `packager.service.get_status(package_id)`。
- 其他任何內容（不是物件、沒有 `op`、不認得的 `op`、缺少或不是字串的 `job_id`／`package_id`）：回傳 `bad_request` 錯誤，訊息「無法辨識的打包服務請求」，不讀寫 S3。
- 成功時：
  - `request_package` 回 `{"ok": true, "cached": <bool>, "package": <打包內容>}`。
  - `get_package` 回 `{"ok": true, "package": <打包內容>}`。
  - 打包內容是 `PackageView` 的六個欄位：`package_id`、`status`、`download_url`、`file_count`、`file_size`、`error`。不適用時 `download_url` 與 `error` 是 `null`，`file_count` 與 `file_size` 是 `0`（`PackageView` 現有的預設值）。
- 失敗時回 `{"ok": false, "error": {"code": <代號>, "message": <訊息>, "retryable": false}}`。代號與原函式的對應如下：

| 情況 | code | message | 原函式回應 |
| --- | --- | --- | --- |
| `indices` 格式錯誤（`InvalidIndicesError`） | `invalid` | 照片選擇格式錯誤，請重新選擇照片後再試一次。 | 400 |
| 任務不存在（`JobNotFoundError`） | `not_found` | 任務不存在 | 404 |
| 任務尚未完成或已失敗（`JobNotReadyError`） | `not_ready` | `rejection_message(status, is_ai=...)` 的四種訊息之一 | 409 |
| AI 任務資料格式錯誤（`MalformedJobError`） | `malformed` | AI 任務資料格式錯誤，無法打包。 | 500 |
| 打包不存在（`PackageNotFoundError`） | `not_found` | 打包任務不存在 | 404 |
| 無法辨識的內部請求 | `bad_request` | 無法辨識的打包服務請求 | 未處理的錯誤（API 回 500） |

- 其他例外（例如 S3 的 `AccessDenied`）不攔截，讓這次呼叫以函式錯誤結束。

### 原函式的轉呼叫

- `workers.dispatch(event, worker_types)`：`worker_types` 是這個入口負責的類型集合，事件類型不在集合裡就忽略。原函式入口第二個 PR 傳 `{"photos", "package"}`，第三個 PR 傳 `{"photos"}`。
- `workers.invoke_sync(function_name, payload) -> dict`：以 `InvocationType: "RequestResponse"` 呼叫一次。
  - Lambda client 以 `botocore.config.Config(retries={"total_max_attempts": 1}, connect_timeout=5, read_timeout=25)` 建立。
  - 呼叫被節流（`client.exceptions.TooManyRequestsException`）時，拋出 `workers.ServiceThrottledError`。
  - 回應帶 `FunctionError`，或內容不是 JSON 物件時，拋出 `workers.ServiceInvocationError`。
  - 每次呼叫才建立 Lambda client（和 `invoke_async` 相同，測試替身才接得上）。
- `packager/client.py` 提供 `request_package(job_id, indices) -> dict` 與 `get_package(package_id) -> dict`，回傳打包服務的結果物件。
  - 函式名稱讀 `PACKAGER_FUNCTION_NAME`；沒設定時拋出 `RuntimeError`（訊息「PACKAGER_FUNCTION_NAME 未設定」）。
- `routes/photos.py` 先檢查識別碼：缺少、空字串或不是字串回 400，不呼叫打包服務。之後依上表把 `invalid`、`not_found`、`not_ready`、`malformed` 轉成狀態碼與 `{"error": <message>}`；`ServiceThrottledError` 轉成 503 與 `{"error": "打包服務忙碌中，請稍後再試。"}`；`bad_request` 或任何不認得的代號拋出 `workers.ServiceInvocationError`。成功時的回應和現在相同：
  - `package`：快取命中回 200（`package_id`、`status`、`download_url`、`file_count`、`file_size`）；新建立回 202（`package_id`、`status`）。
  - `package_status`：`completed` 回 200 並加上三個欄位；`failed` 回 500 並加上 `error`；其他狀態回 200，只有 `package_id` 與 `status`。
- `ServiceInvocationError`、`RuntimeError` 與節流以外的 boto3 錯誤（包括讀取逾時）都不攔截，原函式以未處理例外結束，API 回 500。這和現在 S3 錯誤往外拋的結果相同。

### photo-resources 模板（第一個 PR）

- 新資源：
  - 打包服務函式 `${AWS::StackName}-python-packager`：映像 `PythonImageUri`，`ImageConfig.Command` 為 `packager_app.lambda_handler`，`x86_64`。
    - 記憶體 2048 MB，逾時 120 秒，`/tmp` 512 MB。
    - 環境變數 `S3_BUCKET_NAME`（匯入 `<環境>-PhotoBucketName`）、`DEBUG_MODE`（條件同原函式）、`IMAGE_HOSTS`（三個主機）。
    - 日誌格式 Text，寫到自己的日誌群組。
  - 日誌群組 `/aws/lambda/${AWS::StackName}-python-packager`，保留天數同原函式（Mappings）。
  - 角色 `${AWS::StackName}-python-packager-role`：路徑 `/`，測試環境套用 `naver-test-boundary`，只有一份內嵌政策：
    - 寫入自己的日誌群組。
    - `jobs/*` 的 `s3:GetObject`、`s3:PutObject`。
    - `packages/*` 的 `s3:GetObject`、`s3:PutObject`。不列 `s3:HeadObject`：檢查 ZIP 是否存在的 HeadObject 由 `s3:GetObject` 授權，原函式的政策列了它，只是照正式現況重現。
    - 測試環境另有 `packages/*` 的 `s3:AbortMultipartUpload` 與整個 bucket 的 `s3:ListBucket`（條件同原函式）。
    - 呼叫自己（不帶版本的 ARN 與 `:*`）。
- 輸出 `PackagerFunctionArn`，export 名稱 `${Environment}-PackagerFunctionArn`。
- 刪除政策依模板的分類表：函式、角色、日誌群組都用 `RetainExceptOnCreate`，`UpdateReplacePolicy` 用 `Retain`。
- 原函式：
  - 新增環境變數 `PACKAGER_FUNCTION_NAME`（`!Ref` 打包服務函式）。
  - `PythonPolicy` 新增一條允許呼叫打包服務（不帶版本的 ARN 與 `:*`）。
  - ARN 由衍生名稱組成，不用 `GetAtt`，避免政策與函式互相依賴。

### 帳戶基礎模板（第一個 PR）

- 正式執行角色的四個地方加入 `prod-photo-resources-*`：
  - 函式管理的允許清單，含 `:*`。
  - `iam:PassRole`，只能交給 `lambda.amazonaws.com`。
  - 角色管理，含 `iam:PutRolePolicy`、`iam:DeleteRolePolicy`。
  - 日誌群組管理，含 `:*`。
- 不放行新的受管政策，不改部署角色、測試執行角色與 `naver-test-boundary`。
- 模板大小仍低於 51,200 位元組。

### 第三個 PR

- 原函式的 `PythonPolicy` 移除 `packages/*` 的權限：正式與測試的 `S3PackageStorage`，以及測試的 `S3PackageUploadAbort`。
- 原函式移除 `IMAGE_HOSTS`。
- `app.py` 不再匯入 `packager.worker`，交給 `workers.dispatch` 的類型只剩 `photos`；原函式收到 `package` worker 事件時忽略。
- 原函式的匯入鏈不再包含 `packager.worker` 與 `packager.service`，由邊界測試看守。

### 驗收

- devcontainer 內通過：後端 unittest、`ruff check`、`ruff format --check`，以及 `infra/contract` 的 `go test ./...`。
- `cfn-lint` 檢查兩份模板沒有錯誤。
- `infra/contract/shared` 的測試以兩個環境的參數檔評估 photo-resources 模板，逐項比對兩個角色的 S3 動作、呼叫範圍與日誌範圍（第一個 PR 時原函式仍保留 `packages/*`，第三個 PR 改成沒有）。
- 既有的打包情境測試經 `app.lambda_handler` 通過，並斷言打包 worker 的派送對象是打包服務的 ARN。
- 新增的測試涵蓋：打包服務的兩個操作與每個錯誤代號、`bad_request` 請求不碰 S3、不是字串的識別碼在原函式回 400、`invoke_sync` 建立 client 時帶的重試與逾時設定、節流回 503、其他轉呼叫失敗時原函式只呼叫一次就拋出、兩個入口各自忽略不負責的 worker 事件，以及打包服務的匯入鏈不含 Playwright。
- 測試環境演練與正式環境確認的項目見 tasks。

### 範圍

- 在範圍內：
  - 打包服務函式、角色與日誌群組。
  - 內部 API 與原函式的轉呼叫。
  - 正式執行角色的前綴放行與帳戶基礎模板的精簡。
  - 原函式交出打包權限。
  - 流程測試替身、文件與版號。
- 不在範圍內：見 Non-Goals。

## Risks / Trade-offs

- [打包服務第一次被呼叫時要載入大映像，冷啟動較慢] → 只影響閒置後的第一個打包請求；測試環境演練記錄冷啟動時 `package` 請求的回應時間。精簡映像留到 #66 再評估。
- [轉呼叫期間同時佔 2 個並行名額] → 拆分前先看並行數；打包服務被節流時入口回 503，`package_status` 由 Web 的唯讀重試吸收，`package` 由使用者重試。
- [revert 第二個 PR 後，兩支函式共用的新映像沒有 `packager_app`] → 當下排在打包服務的打包 worker 事件會以匯入錯誤結束，那幾個打包停在 `processing`；視窗只有部署的那一刻，接受，使用者重新打包即可。
- [正式執行角色以前綴放行，範圍比逐一列名寬] → 只放行這個 stack 衍生的名稱，既有的 Python 資源仍逐一列名；`infra/contract/account` 的測試固定前綴只能是 `prod-ai-parser-` 與 `prod-photo-resources-`。
- [帳戶基礎 stack 若沒在第一個 PR 合併前部署，之後任何升後端版號的部署都會因為正式執行角色沒有權限而失敗] → 帳戶基礎 stack 的部署是第一個 PR 合併的前提（tasks 2.4）。
- [打包服務暫時能讀寫所有任務文件] → 原函式本來就有同樣的權限，範圍沒有變大；#66 收回。
- [`image_host_blocked` 紀錄改到另一個日誌群組] → 文件寫明要查打包服務的日誌群組。

## Migration Plan

1. 擁有者授權後讀取並行數（「拆分前先看並行數」）。
2. 第一個 PR（帳戶基礎模板與 photo-resources 模板，不升後端版號）：暫停 Deploy Test，以本機演練測試環境；擁有者暫時啟用 `naver-prod-deployer`，以變更集部署帳戶基礎 stack，確認後停用；合併；恢復 Deploy Test 並部署 `main`。
3. 第二個 PR（後端 2.1.1）：以 Deploy Test 部署分支演練；預覽正式 stack 的變更清單；合併，Backend CD 建立正式的打包服務並部署原函式；確認正式環境。
4. 第三個 PR（後端 2.1.2）：距第二個 PR 的正式部署至少 6 小時才合併（模板沒有設定 `EventInvokeConfig`，Lambda 預設把非同步事件保留最長 6 小時；部署前已排給原函式的打包 worker 事件要先處理完）。以 Deploy Test 部署分支，暫停 Deploy Test，以本機用分支模板演練；預覽正式 stack 的變更清單；合併，Backend CD 部署；恢復 Deploy Test 並部署 `main`；確認兩個環境。實際執行時，擁有者決定不等滿 6 小時：第二個 PR 於 2026-12-11 15:06:20（台北時間）正式部署，第三個 PR 於 16:03:39 合併（相距 57 分 19 秒）。合併後檢查正式 bucket 當天的打包文件全部是 `completed`，沒有打包停在 `processing`（見 tasks 4.4）。
5. 完成後依慣例更新 issue 樹：
   - #65：記錄完成範圍與暫時開放的 `jobs/` 權限。
   - #76：步驟表標記完成；「共用精簡映像」改成延後評估。
   - #66：
     - 要收回打包服務的 `jobs/` 權限，並改呼叫任務服務的 `get_packageable`。
     - `jobs/*` 的 `s3:PutObject` 要等 #72 把打包 log 搬到 `packages/` 才能收回（打包 worker 在 `finally` 寫 log，先收回權限會讓 worker 在標成完成後以錯誤結束、被 Lambda 重送；推論，未實測）。
     - #69 移除轉呼叫前，`package` 會是原函式 → 打包服務 → 任務服務三層同步呼叫，佔 3 個並行名額。
     - 打包服務用了 `malformed` 與 `bad_request` 兩個代號，都不在 #66 計畫的代號清單裡；`invalid` 也收窄成只用於照片選擇格式錯誤。內部請求格式錯（`bad_request`）由呼叫端當成服務錯誤，任務服務的內部 API 建議沿用這個慣例。
     - 「共用精簡映像」改成延後評估。
   - #67：可直接使用 `<環境>-PackagerFunctionArn`。

回復方式：
- 第二個 PR 部署後出問題：revert 第二個 PR 並升版號部署，原函式恢復自己處理打包。這時它仍有 `packages/*` 權限與打包 worker，打包服務留著閒置。當下排在打包服務的打包 worker 事件會失敗（見 Risks）。
- 第三個 PR 之後：要先 revert 第三個 PR，再 revert 第二個 PR。
- 緊急回復（取舊 tag 的模板）的下限改變，`infra/README.md` 的「回復的下限」表與「緊急回復（Python）」要跟著更新。這段更新放在第一個 PR，以條件描述：第一個 PR 合併後若有其他 PR 升版號，打包服務會提早建立；revert 第二個 PR 也不會把這段退回。
  - 正式 stack 一旦含有打包服務，Python 最早可用的 tag 是第一個含打包服務模板的 `backend-v*` tag（照計畫是 `backend-v2.1.1`）。第一個 PR 不升版號，`backend-v2.1.0` 與更早的模板沒有打包服務；用它更新 `prod-photo-resources`，打包服務的函式、角色與日誌群組會被移出 stack 但留在 AWS 上（`RetainExceptOnCreate`），之後任何含打包服務的部署都會因同名資源已存在而失敗（推論，未實測）。
  - 第三個 PR 部署後，「目前的模板搭配舊映像」最早只能用 2.1.1 的映像：更早的映像由原函式自己打包，但原函式已經沒有 `packages/*` 權限。
