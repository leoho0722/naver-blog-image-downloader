## Why

路由切換 C（#69）要讓照片函式只剩擷取 worker，而且不再直接讀寫 `jobs/`。02（`02-accept-regular-jobs-in-job-service`）已經讓任務服務能認領一般任務、替 worker 保存擷取 log，但擷取 worker 本身還是直接讀寫 S3：

- 開始前以 `jobs.service.get_processing` 讀任務。
- 以舊的 `jobs.service.complete`／`fail` 直接覆蓋任務文件，不做條件寫入。
- 以 `jobs.service.save_extraction_log` 寫擷取 log。

這帶來兩個問題：

- **任務規則有兩份**：一般任務的寫回規則和任務服務的規則不同，期限之後仍可能寫入 `completed`。
- **重送會重跑擷取**：Lambda 重送同一個背景事件時（例如記憶體用完，見 #125），worker 會再跑一次擷取。

這個 change 只換擷取 worker，提交仍走照片函式原本的路徑，所以能單獨演練、上線與回復。下一個 change（`04-forward-photo-submissions-to-job-service`）才把提交交給任務服務並移除 action。

## What Changes

- **擷取 worker 經任務服務讀寫任務**：
  - 開始時以 `claim`（`parser: "regular"`）認領任務；每次執行產生新的認領代號，Lambda 的 request id 另外記錄。
  - 不再讀事件裡的 `blog_url`，改用認領回來的任務的網址。02 的派送事件只帶 `job_id`，照片函式舊程式排進佇列的事件仍帶網址，兩種事件都照同一套規則處理。
  - 結果以非同步的 `complete`／`fail` 寫回，計時到期送 `fail` 的 `timed_out: true`，逾時結果由任務服務寫入。
  - 擷取 log 以同步的 `save_extraction_log` 保存；保存失敗只印 `extraction_log_not_saved`，不讓這次呼叫失敗。
- **認領不到就不擷取**：
  - 任務不存在、已結束、已被認領或已逾期時，只印一行 `extraction_skipped`。
  - Lambda 重送同一個事件時，新的一次會得到 `already_claimed` 而結束，**不會再跑第二次擷取**。這是行為變更：記憶體用完的文章不再重跑，任務等期限到才變成失敗。
  - 任務服務被節流或持續競爭時，讓這次呼叫以錯誤結束，交給 Lambda 重送；認領結果不明時，以同一個認領代號再認領一次（比照 Go）。
- **結果大小檢查**：`complete` 的請求超過 256 KiB 時不送，改送內容很小的 `fail`，並印 `result_too_large`，說明文字與 Go 相同。
- **Python 也記錄每次呼叫任務服務**：`jobs.client` 每次呼叫印一行 `job_service_call`，事件與欄位名稱和 Go 相同；打包服務的 `get_packageable` 也一樣。
- **寫回重試一次、各步有時間上限**：`complete`／`fail` 最多送兩次（連線與回應各 1 秒），`save_extraction_log` 只送一次（連線 1 秒、回應 3 秒）；計時到期時依序送 `timed_out`、停止瀏覽器、保存 log，三步合計不超過主執行緒等候的 10 秒。
- **兩個給觀察用的紀錄欄位**：照片函式收到帶 `action` 的請求時印 `legacy_action_request`，04 以它確認舊頁面已經走完；任務服務的 `job_result_ignored` 多帶 `parser`，被丟掉的付費結果只算 AI 任務。
- **移除舊的寫回函式**：`jobs.service` 的 `complete`、`fail`、`get_processing`、`save_extraction_log` 沒有呼叫者，一併移除。提交用的舊 `create` 與狀態查詢的 `get` 仍由照片函式使用，留到 04、06。
- **模板**：照片函式可以呼叫同一個 stack 的任務服務（同步與非同步），並有環境變數 `JOB_SERVICE_FUNCTION_NAME`。照片函式的 S3 權限暫時保留：舊的提交與狀態查詢仍在使用，部署當下還在執行的舊 worker 也需要。
- **共用規則**：`photo-jobs` 加上「每個任務最多擷取一次」，AI 任務（Go 已經是這樣）與一般任務一體適用。
- **版號**：Python minor（2.4.1 → 2.5.0），因為重送不再重跑擷取，使用者看得到差異。

## Non-Goals

- **提交改由任務服務接收、移除 action、8 分鐘期限套用到一般任務**：屬於 `04-forward-photo-submissions-to-job-service`。這個 change 之後，一般任務仍由舊的 `jobs.service.create` 建立，期限仍是 5 分鐘。
- **API Gateway 改接任務服務**：屬於 `05-point-photo-route-at-job-service`。
- **收回照片函式的 S3 權限與 `PACKAGER_FUNCTION_NAME`**：屬於 `06-retire-photo-function-routes`。
- **記憶體用完的根本解法**：#125。

## Capabilities

### New Capabilities

（無）

### Modified Capabilities

- `photo-jobs`：新增「Each photo job runs its extraction at most once」。
- `backend-photo-extraction`：「Extraction worker publishes the job result」改成經任務服務認領與寫回；「Python opens only Naver blog URLs」改成檢查認領回來的任務的網址；「Python accepts regular extraction jobs asynchronously」加上帶 action 的請求要印 `legacy_action_request`（04 的合併門檻）。
- `backend-job-service`：新增「Python callers log every job service call」；「The job service stores claimed results」的 `job_result_ignored` 多帶 `parser`。
- `backend-ai-photo-parser`：「Test extraction infrastructure can be provisioned independently」改成照片函式的角色也能呼叫任務服務。
- `infrastructure-environments`：
  - 「Python self-invocation accepts qualified function ARNs」加上照片函式可以呼叫任務服務。
  - 「Packaging service owns package storage access」的照片函式可呼叫對象加上任務服務。
  - 「Environments are defined by shared templates」讓照片函式也拿到任務服務的函式名稱。

## Impact

- Python：
  - 程式：`apps/backend/src/extraction/naver.py`、`apps/backend/src/jobs/client.py`、`apps/backend/src/jobs/service.py`、`apps/backend/src/jobs/repository.py`、`apps/backend/src/workers.py`、`apps/backend/src/data_models.py`、`apps/backend/src/jobs/errors.py`、`apps/backend/src/jobs/api.py`、`apps/backend/src/routes/photos.py`。
  - 測試：`apps/backend/tests/test_extraction_flow.py`、`apps/backend/tests/test_extraction_deadline.py`、`apps/backend/tests/test_job_service_client_calls.py`（新增）、`apps/backend/tests/test_job_service_packaging.py`、`apps/backend/tests/test_architecture_boundaries.py`、`apps/backend/tests/flow_fakes.py`、`apps/backend/tests/flow_wiring.py`、`apps/backend/tests/test_flow_fakes_lambda.py`、`apps/backend/tests/test_job_service_writes.py`、`apps/backend/tests/test_invocation_log_scope.py`、`apps/backend/tests/test_packaging_flow.py`、`apps/backend/tests/test_workers.py`、`apps/backend/tests/test_regular_job_expiry.py`（封存前補上「Settle a job whose only run stopped early」的測試）。
  - 版號：`apps/backend/pyproject.toml`、`apps/backend/uv.lock`。
  - 文件：`apps/backend/CLAUDE.md`、`apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md`。
- 模板：`infra/photo-resources.yaml`；合約測試在 `infra/contract/shared/photo_resources_test.go`。
- 文件：`infra/README.md`、`apps/backend-go/CLAUDE.md`、`apps/backend-go/README.md`（只改查詢範例與說明，Go 不 bump）。
- Go 測試：`apps/backend-go/worker_claim_test.go`（封存前替既有的重複事件測試加上 `photo-jobs` 情境的標註與「不送 `fail`」的斷言，Go 程式不變、不 bump）。
