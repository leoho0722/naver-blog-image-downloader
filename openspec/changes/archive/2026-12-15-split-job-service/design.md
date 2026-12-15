## Context

- 現在 `jobs/` 有三個讀寫者：照片函式（建立任務、擷取 worker 寫回結果、狀態查詢時收斂逾期任務）、打包服務函式（`jobs.service.get_packageable`：確認任務能不能打包，讀到逾期的處理中任務時改寫成 `failed`），以及 Go 函式（AI 任務）。任務規則集中在 `apps/backend/src/jobs/service.py`，但跑在兩個 Python 執行環境裡。
- 打包服務用到 `get_packageable` 的地方有兩處：`packager.service.request_package`（只確認能不能打包）與 `packager.worker.handle_package_worker`（還要讀 `result.image_urls`，以及 `parser` 決定 `image_host_blocked` 紀錄的 `"parser": "ai"|"regular"`）。
- 打包服務角色的 `jobs/*` 讀寫是 `split-packaging-service` 留下的暫時權限（決策「打包服務暫時讀寫 jobs/」），`move-package-logs-to-packages` 的決策「jobs/* 的寫入權限留給 #66 收回」把收回排到這個 change。打包 log 已在 `packages/`（PR #149），所以打包服務對 `jobs/` 剩下的寫入只來自逾期收斂。
- 擁有者 2026-12-15 選定範圍：一個 change、兩個 PR，任務服務先只提供讀取類的 `get` 與 `get_packageable`；寫入類操作（`create`、`confirm_dispatch`、`claim`、`complete`／`fail`）在 #69、#70 與使用它們的程式一起做。
- 限制：帳戶 Lambda 並行上限 10，所有函式共用；API Gateway 整合逾時 30 秒；`workers.invoke_sync` 只試一次、連線逾時 5 秒、讀取逾時 25 秒；正式部署角色只放行 `prod-photo-resources-*` 前綴的函式、角色與日誌群組；共用部署 workflow 只支援一個映像。

## Goals / Non-Goals

**Goals:**

- 每個環境有一支任務服務函式 `<stack 名稱>-python-jobs`，以內部 API 提供 `get` 與 `get_packageable`，規則與現在的 `jobs.service.get`、`jobs.service.get_packageable` 相同。
- 打包服務只經任務服務讀任務：不再匯入 `jobs.service` 與 `jobs.repository`，第二個 PR 後角色沒有任何 `jobs/*` 權限。
- 對外行為不變：`POST /api/photos` 的四個 action 回應與現在相同；唯一新增的是任務服務沒有並行名額時，打包回 503（`package`）或打包標成失敗（打包 worker），訊息都是「打包服務忙碌中，請稍後再試。」。
- 匯出 `<環境>-JobServiceFunctionArn`，給 #67 的 API 路由使用。

**Non-Goals:**

- 寫入類操作（`create`、`confirm_dispatch`、`claim`、`complete`、`fail`）：在 #69（照片函式改成擷取 worker）與 #70（Go 改用任務服務）和使用它們的程式一起做。
- 照片函式改經任務服務：照片函式仍直接讀寫 `jobs/`（建立任務、擷取 worker、狀態查詢），屬於 #69。
- 任務服務接 API 路由（HTTP 事件）：#67。
- 任務服務的精簡映像：見決策「任務服務沿用同一個映像，以 ImageConfig 換入口」。
- `contracts/job` 的內部 API 文件：Go 在 #70 開始呼叫任務服務時，再把操作寫進 `contracts/job`；這次的契約寫在 `backend-job-service` spec。
- 打包時邊下載邊寫入 ZIP（#71）。

## Decisions

### 任務服務沿用同一個映像，以 ImageConfig 換入口

任務服務函式的 `Code.ImageUri` 是 `PythonImageUri`，以 `ImageConfig.Command: ["job_service_app.lambda_handler"]` 換入口；Dockerfile 不變。`job_service_app` 只匯入任務需要的模組（`helper`、`jobs.api`、`jobs.service`、`jobs.repository`、`storage`），不匯入 `extraction`、Playwright、`packager` 與 `routes`。

- 理由：沿用 `split-packaging-service` 的決策「打包服務沿用同一個映像，以 ImageConfig 換入口」。共用部署 workflow 只支援一個映像，帳戶基礎模板放不下新的 ECR repository，這兩個限制都還在。那條決策把精簡映像「延到 #66 任務服務也需要時再評估」；這次評估的結論是仍不採用：任務服務不載入 Playwright，冷啟動主要花在載入映像與匯入 boto3，打包服務用同一個映像量到的 `Init Duration` 是 747 ms 與 931 ms（2026-12-11 測試環境實測）。
- 量測：任務 1.8 在測試環境記錄任務服務的 `Init Duration`。超過 3 秒時，在任務下記錄並開 issue 評估精簡映像；不阻擋這個 change。
- 替代方案：新增精簡映像。不採用，理由同上。

### 任務服務的內部 API 只有 get 與 get_packageable

事件是 `{"op": "get" | "get_packageable", "job_id": <非空字串>}`，成功都回 `{"ok": true, "job": <任務文件>}`，任務文件就是 `jobs/{job_id}/{job_id}_results.json` 收斂後的內容（形狀由 `contracts/job` 固定）。

- 理由：沿用 `02-split-python-backend-by-responsibility` 的決策「任務服務雛形只含 Python 現在用到的操作」：寫入類操作現在沒有跨函式的呼叫者，等 #69、#70 的呼叫者出現再做，不留正式流程不會呼叫的程式。`get_packageable` 是這次唯一有呼叫者的操作（打包服務）。`get` 在這個 change 沒有呼叫者，是擁有者 2026-12-15 選定範圍時一併納入的讀取操作：它的規則和現在的狀態查詢相同（逾期收斂、持續競爭時請稍後再查），先固定錯誤代號，#69 的狀態查詢與 #70 的 Go 就能直接使用。
- 成功回傳整份任務文件，不挑欄位：打包 worker 需要 `result.image_urls` 與 `parser`，任務文件的形狀已由 `contracts/job` 與 Go 共用，挑欄位等於再定一份形狀。任務文件以 JSON 傳遞，Lambda 同步呼叫的上限是 6 MB；一篇文章的圖片網址加起來估計在數十 KB（估計值：100 張、每個網址約 200 字元約 20 KB），不會碰到上限。
- 替代方案：照「後端與 CI/CD 對齊計畫」一次做齊六個操作。不採用，理由同上。

### 任務服務的錯誤代號

規則失敗回 `{"ok": false, "error": {"code", "message", "retryable", ...}}`，比照打包服務的內部 API（`split-packaging-service` 的決策「打包服務的內部 API：request_package 與 get_package」：規則失敗回代號，無法辨識的請求回 `bad_request`，其他例外讓呼叫以函式錯誤結束）：

| 情況 | `code` | `message` | `retryable` | 額外欄位 |
| --- | --- | --- | --- | --- |
| 任務不存在（`JobNotFoundError`） | `not_found` | 任務不存在 | `false` | 無 |
| 任務還不能打包（`JobNotReadyError`，只有 `get_packageable`） | `not_ready` | 任務尚未完成或已失敗，不能打包 | `false` | `status`（已保存的狀態，字串或 `null`）、`is_ai`（布林） |
| AI 欄位格式錯誤（`MalformedJobError`） | `malformed` | 任務資料格式錯誤 | `false` | 無 |
| 逾期收斂持續被搶先（`JobConflictError`，只有 `get`） | `unavailable` | 任務狀態更新發生競爭，請稍後重試。 | `true` | 無 |
| 無法辨識的請求 | `bad_request` | 無法辨識的任務服務請求 | `false` | 無 |

- `not_ready` 帶 `status` 與 `is_ai`，不帶給使用者的訊息：訊息由打包服務的 `rejection_message(status, is_ai)` 決定，與現在 `JobNotReadyError` 的分工相同。
- `unavailable` 是「後端與 CI/CD 對齊計畫」的可重試代號；計畫的其他代號（`conflict`、`expired`、`invalid`）屬於寫入類操作，這次不定義。
- 替代方案：`not_ready` 直接帶打包的拒絕訊息。不採用：任務服務不該知道打包的用語，#70 的 Go 也會呼叫任務服務。

### 例外搬到 jobs/errors.py，客戶端把錯誤代號還原成同一組例外

四個例外（`JobNotFoundError`、`JobConflictError`、`MalformedJobError`、`JobNotReadyError`）搬到只匯入標準函式庫的 `jobs/errors.py`；`jobs/service.py` 從那裡匯入，`job_service.JobNotFoundError` 這類既有寫法照常可用。`jobs/client.py` 的 `get_packageable(job_id)` 把錯誤代號還原成同一組例外，打包服務的 `except` 分支與訊息都不用改。

- 理由：例外留在 `jobs/service.py` 時，客戶端一匯入就會把 `jobs.repository` 與 `storage` 一起載入打包服務，邊界測試無法看守「打包服務不碰任務儲存」。
- 替代方案：客戶端定義自己的例外。不採用：打包服務的錯誤處理要跟著改兩處，又多一組意思相同的例外。

### 打包服務經 jobs/client.py 同步呼叫任務服務

`jobs/client.py` 的 `get_packageable(job_id)` 讀環境變數 `JOB_SERVICE_FUNCTION_NAME`（模板以任務服務函式的 `Ref` 提供，每次呼叫才讀；沒設定或是空字串時拋出 `RuntimeError`，不呼叫 Lambda），經 `workers.invoke_sync` 同步呼叫一次、不重試，讀取逾時 15 秒（`invoke_sync` 新增只能用關鍵字傳入的 `read_timeout_seconds`，預設仍是 25 秒）：任務服務的執行上限 10 秒再留 5 秒給冷啟動，而且比照片函式等打包服務的 25 秒短。兩層的讀取逾時一樣長時，打包服務與任務服務都冷啟動、任務服務又跑到上限，照片函式會先放棄等待並回 500，打包服務卻繼續建立打包、派送 worker；內層較短，打包服務會在建立打包之前就以函式錯誤結束。只匯入 `workers`、`jobs.errors`、`data_models` 與標準函式庫：操作名稱與錯誤代號是 `data_models` 的 `JobServiceOp`、`JobServiceErrorCode`（`StrEnum`，比照 `PhotoAction`），任務服務的 `jobs/api.py` 與客戶端共用同一份，兩邊的代號不會各寫一份字串；`data_models` 只匯入標準函式庫，客戶端匯入它不會載入任務儲存。`packager.service.request_package` 與 `packager.worker.handle_package_worker` 改呼叫它。

- 結果的形狀不對時不猜測：`ok` 不是布林、成功卻沒有 `job` 物件、失敗卻沒有 `error` 物件或 `code`／`message` 不是字串、`not_ready` 的 `status` 不是字串或 `null`、`is_ai` 不是布林，或代號不是 `not_found`、`not_ready`、`malformed`，都拋出 `workers.ServiceInvocationError`。
- 理由：沿用 `split-packaging-service` 的決策「原函式以同步呼叫轉給打包服務」：只試一次，因為呼叫端無法分辨失敗前有沒有執行；`get_packageable` 的逾期收斂是條件寫入，重試本身安全，但同步呼叫鏈在 API Gateway 的 30 秒內，重試只會拉長使用者等待。
- 替代方案：打包服務直接讀 `jobs/`（現況）。不採用，這就是這個 change 要拿掉的。

### 任務服務被節流時，打包入口回 unavailable、打包 worker 把打包標成失敗

- `request_package`：`workers.ServiceThrottledError` 由 `packager.api` 轉成 `{"code": "unavailable", "message": "打包服務忙碌中，請稍後再試。", "retryable": true}`；照片函式把 `unavailable` 對應成 HTTP 503，回應本文 `{"error": <訊息>}`，與打包服務本身被節流時相同。這時沒有查快取、沒有建立打包、沒有派送 worker。
- 打包 worker：把打包標成 `failed`，錯誤是「打包服務忙碌中，請稍後再試。」，不下載圖片；打包 log 照常保存。
- 打包 worker 遇到節流以外的取任務失敗（任務服務執行失敗、回傳內容不對、呼叫被拒絕、`JOB_SERVICE_FUNCTION_NAME` 沒設定）：同樣標成 `failed`、不下載圖片、不往外拋，但錯誤是固定訊息「暫時無法讀取任務資料，請稍後再試。」，例外類別與說明只寫進打包 log。例外的說明可能帶函式名稱、任務服務的呼叫堆疊，呼叫權限有問題時還有帳號 ID 與角色 ARN，Web 會原樣顯示打包文件的錯誤，所以不能放進去。
- 理由：打包文件沒有期限，也沒有收斂機制。讓 worker 拋出例外交給 Lambda 重試（預設 2 次，間隔約 1 分鐘與 2 分鐘），重試都失敗時事件被丟棄，打包會一直停在 `processing`，Web 只能輪詢到自己的上限。快取只重用 `completed` 的打包（`packager.service` 的 `_find_reusable_package`），所以標成失敗後使用者重新打包會建立新的打包。這次呼叫發生在 worker 一開始，還沒下載任何圖片，失敗的成本只有使用者再按一次。
- 替代方案：worker 拋出例外交給 Lambda 重試（「後端與 CI/CD 對齊計畫」對擷取 worker 的原則）。不採用，理由同上；擷取任務有期限與收斂，打包沒有。

### 任務服務函式的記憶體 1024 MB、逾時 10 秒

- 逾時 10 秒：一次 `get_packageable` 最多是 4 次讀取與 3 次條件寫入小型 JSON（估計值：每次 S3 操作數十毫秒，總計 1 秒內；任務 1.8 以測試環境的 `Duration` 確認）。逾時短於 `invoke_sync` 的 25 秒讀取逾時，任務服務卡住時會先以函式錯誤結束，呼叫端收到 `ServiceInvocationError`，不會等到讀取逾時。
- 記憶體 1024 MB：任務服務不處理圖片，只要比打包服務（2048 MB）小；Lambda 依記憶體分配 CPU，太小會拉長冷啟動時匯入 boto3 的時間。這是估計值，任務 1.8 記錄 `Init Duration` 與 `Max Memory Used`。
- `/tmp` 512 MB、`x86_64`、日誌格式 Text，與另外兩支函式相同。
- 替代方案：與打包服務相同的 2048 MB、120 秒。不採用：120 秒比呼叫端的讀取逾時長，卡住的呼叫在呼叫端放棄後還會繼續佔用並行名額。

### 流程測試以 Lambda 替身執行任務服務，並給它自己的 log 清單

`tests/flow_wiring.py` 設定 `JOB_SERVICE_FUNCTION_NAME`，在 Lambda 替身登記任務服務的處理函式（執行 `job_service_app.lambda_handler`），`Entry` 加上任務服務。處理函式執行期間以 `mock.patch.object(helper, "_logs", [])` 換上一份新的 log 清單，結束後還原。

- 理由：正式環境的任務服務在另一個行程，它入口的 `helper.clear_logs()` 不會清掉打包 worker 收集的紀錄；流程測試在同一個行程裡巢狀執行，不隔開的話，打包 worker 存下的打包 log 會少掉呼叫任務服務之前的紀錄，測試結果與正式環境不同。
- Lambda 替身的 `throttle_next_call` 與 `respond_to_next_call_with` 加上可省略的 `function_name` 參數：帶了就只影響下一次呼叫該函式的同步呼叫。巢狀呼叫時（照片函式 → 打包服務 → 任務服務），測試才能只讓任務服務那一段被節流。

### 兩個 PR：先加任務服務並切換，再收回打包服務的 jobs/* 權限

- 第一個 PR：新增任務服務函式、角色、日誌群組與匯出；打包服務多了 `JOB_SERVICE_FUNCTION_NAME` 與呼叫任務服務的權限，程式改經任務服務；打包服務角色暫時保留 `jobs/*` 讀寫。
- 第二個 PR：第一個 PR 正式部署並確認後，移除打包服務角色的 `S3JobStorage`。
- 理由：同一次 stack 更新裡，函式的程式與角色的權限不保證同時生效；部署當下正在執行的打包服務呼叫還是舊程式，會直接讀 `jobs/`。分兩個 PR，舊程式在收回權限前就已經停止。不必像 `split-packaging-service` 的第三個 PR 等 6 小時：Lambda 處理排隊中的非同步事件時執行的是函式當下的程式，第一個 PR 部署後，排隊中的打包 worker 事件都會由新程式（經任務服務）處理。這延續 `move-package-logs-to-packages` 的決策「jobs/* 的寫入權限留給 #66 收回」。
- 替代方案：一個 PR 同時切換與收回。不採用，理由同上。

### 合併前在測試環境演練，並預覽正式 stack 的變更清單

- 每個 PR 合併前，先以 Deploy Test 部署分支（建置並推送映像；模板仍取自 `main`），執行 `gh workflow disable deploy-test.yml`，再以 `naver-test-deployer` 用分支上的 `infra/photo-resources.yaml` 更新 `test-photo-resources`（`PythonImageUri` 沿用剛部署的值），跑打包情境；合併後恢復 Deploy Test 並部署 `main`。做法與 `split-packaging-service` 的任務 2.3、4.3 相同。
- 合併前，經擁有者同意暫時啟用 `naver-prod-deployer`，對 `prod-photo-resources` 建立不執行的變更清單，逐項說明後刪除，再停用金鑰並確認 `Inactive`：沿用 `split-packaging-service` 的決策「合併前預覽正式 stack 的變更清單」。讀函式設定與日誌改用 `naver-readonly`（它的權限以 `prod-photo-resources-*` 涵蓋新函式、角色與日誌群組）。

## Implementation Contract

**使用者與維運者看到的行為**

- `POST /api/photos` 的 `download`、`status`、`package`、`package_status` 回應與現在相同，包括逾期一般任務的打包拒絕（409「照片擷取已失敗，無法打包，請重新提交文章。」，任務改成 `failed`）。
- 新增的失敗情況：任務服務沒有並行名額時，`package` 回 503「打包服務忙碌中，請稍後再試。」；已排入的打包 worker 把打包標成 `failed`，錯誤是同一句訊息。
- 每個環境多一支函式 `<stack 名稱>-python-jobs`（正式是 `prod-photo-resources-python-jobs`）、角色 `<stack 名稱>-python-jobs-role`、日誌群組 `/aws/lambda/<stack 名稱>-python-jobs`，以及匯出 `<環境>-JobServiceFunctionArn`。逾期一般任務的收斂寫入改由任務服務執行。
- 一次 `package` 請求在呼叫任務服務的期間同時佔 3 個並行名額（照片函式、打包服務、任務服務）。

**介面**

- `job_service_app.lambda_handler(event, context)`：先 `helper.clear_logs()`，再把事件交給 `jobs.api.handle_request(event, context)`，回傳它的結果。沒有背景 worker，帶 `_async_worker` 的事件沒有 `op`，回 `bad_request`。
- `jobs.api.handle_request(event, context) -> dict`：見決策「任務服務的內部 API 只有 get 與 get_packageable」與「任務服務的錯誤代號」。`bad_request` 的判斷：事件不是物件、沒有 `op` 或 `op` 不是 `get`／`get_packageable`、`job_id` 缺少或不是非空字串；這時不讀寫 S3。其他例外不攔截。
- `jobs.client.get_packageable(job_id: str) -> dict`：回傳任務文件；拋出 `jobs.errors` 的 `JobNotFoundError`、`JobNotReadyError(status, is_ai)`、`MalformedJobError`，或 `workers.ServiceThrottledError`、`workers.ServiceInvocationError`、`RuntimeError`（環境變數沒設定）。
- 打包服務內部 API：`request_package` 多一種失敗 `{"ok": false, "error": {"code": "unavailable", "message": "打包服務忙碌中，請稍後再試。", "retryable": true}}`；其他代號的 `retryable` 仍是 `false`。
- 照片函式：`_PACKAGE_ERROR_STATUS_CODES` 多一個 `"unavailable": 503`。

**失敗模式**

- 任務服務函式錯誤、回傳內容不是 JSON 物件或形狀不對、讀取逾時：`request_package` 讓例外往外拋，打包服務以函式錯誤結束，照片函式以未處理的錯誤結束（API 回 500）；打包 worker 把打包標成 `failed`，錯誤是固定訊息「暫時無法讀取任務資料，請稍後再試。」，例外類別與說明只寫進打包 log（見決策「任務服務被節流時，打包入口回 unavailable、打包 worker 把打包標成失敗」的最後一點）。
- `JOB_SERVICE_FUNCTION_NAME` 沒設定：`RuntimeError`，結果同上。

**驗收**

- devcontainer 內 `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests`、`uv run --no-sync ruff check .`、`uv run --no-sync ruff format --check .` 通過。
- `infra/contract` 的 `go test ./...` 與 `cfn-lint infra/photo-resources.yaml` 通過。
- 測試環境演練（任務 1.8、2.2）、正式變更清單預覽（任務 1.9、2.3）與正式部署後的確認（任務 1.10、2.4）結果記錄在任務下。

**範圍**

- 範圍內：任務服務函式與它的兩個操作、打包服務改經任務服務、照片函式對 `unavailable` 的對應、模板、合約測試、說明文件、兩次版號 bump。
- 範圍外：Non-Goals 列出的項目；照片函式的 `jobs/*` 權限與程式；Go。

## Risks / Trade-offs

- [並行名額] 一次 `package` 請求同時佔 3 個名額（原本 2 個），帳戶上限 10 → 任務服務的呼叫很短（估計 1 秒內，任務 1.8 量測），名額用盡時回 503 由使用者重試，與 `split-packaging-service` 擁有者接受的風險同類；說明文件寫明 3 個名額。
- [冷啟動] 閒置後第一個 `package` 請求可能要等打包服務與任務服務兩次冷啟動 → 任務 1.8 量測閒置後第一個 `package` 的耗時；超過 15 秒時停下來重新評估（與 `split-packaging-service` 對 `invoke_sync` 讀取逾時的門檻相同）。
- [節流時打包失敗] 打包 worker 被節流就把打包標成失敗，使用者要再按一次 → 換來打包不會停在 `processing`；見決策「任務服務被節流時，打包入口回 unavailable、打包 worker 把打包標成失敗」。
- [收斂寫入換了執行者] 逾期一般任務的收斂寫入改由任務服務執行，打包服務的日誌看不到這筆寫入 → 規則程式（`jobs/service.py`）不變，流程測試照舊覆蓋；說明文件寫明收斂寫入由任務服務執行。
- [第二個 PR 收權限後有程式還在直接讀 jobs/] → 邊界測試看守打包服務的匯入鏈不含 `jobs.service` 與 `jobs.repository`；收權限前在測試環境演練，正式部署後以 Logs Insights 查打包服務日誌有沒有 `AccessDenied`。

## Migration Plan

1. 第一個 PR（後端 2.2.1 → 2.2.2，patch）：任務 1.1 到 1.7 實作；1.8 測試環境演練；1.9 預覽正式變更清單（預期：新增 `JobServiceLogGroup`、`JobServiceRole`、`JobServiceFunction`；修改 `PackagerFunction`、`PackagerRole`；沒有替換）；合併後 Backend CD 部署，1.10 確認。
2. 第二個 PR（2.2.2 → 2.2.3，patch）：第一個 PR 正式部署並確認後才合併。2.1 實作；2.2 測試環境演練；2.3 預覽正式變更清單（預期：只修改 `PackagerRole`）；合併後 2.4 確認。
3. 回復：
   - 第二個 PR 部署後有問題：revert 第二個 PR，打包服務角色拿回 `jobs/*`。
   - 第一個 PR 部署後有問題：先 revert 第二個 PR（如果已合併），再 revert 第一個 PR。順序不能反：第一個 PR 被 revert 時打包服務的舊程式直接讀 `jobs/`，需要第二個 PR 收回的權限。revert 第一個 PR 時，任務服務的函式、角色與日誌群組會從 stack 移除，但因為 `DeletionPolicy` 是 `RetainExceptOnCreate`，資源本身留在帳戶裡；之後要再部署第一個 PR，先手動刪除這三個資源，否則建立同名資源會失敗。
