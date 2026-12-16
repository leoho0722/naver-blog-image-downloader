## Context

- 任務服務函式 `<stack 名稱>-python-jobs`（入口 `job_service_app.lambda_handler`，1024 MB、10 秒）目前的內部 API 只有 `get` 與 `get_packageable`，錯誤代號是 `not_found`、`not_ready`、`malformed`、`unavailable`、`bad_request`（一個代號一種訊息，`_ERROR_DETAILS` 對照表），唯一的跨函式呼叫者是打包服務（`jobs/client.py`）。任務文件的形狀由 `contracts/job/cases.json` 固定，Python 與 Go 都以它測試。
- AI 任務的寫入規則現在只寫在 Go：
  - 提交（`apps/backend-go/submission.go`）：以 Idempotency-Key 當 `job_id`，用 S3 `IfNoneMatch: *` 建立任務，期限 8 分鐘；重送時依序判斷「parser 不是 ai → 409」「網址不同 → 409」「已受理（`dispatch_confirmed_at` 或 `worker_claimed_at`）→ 202」「已失敗 → 500」「處理中未逾期 → 重新派送」「處理中已逾期 → 以 ETag 條件寫入逾時失敗、回 500」。派送成功以條件寫入記錄 `dispatch_confirmed_at`；派送被確定拒絕時條件寫入失敗與「服務暫時無法開始處理這篇文章，請稍後再重新提交。」。
  - worker（`apps/backend-go/worker.go`）：讀任務 → 不是處理中就結束 → 逾期就寫逾時失敗 → 已認領就結束 → 解析器暫時不能用就回錯誤讓 Lambda 重送 → 解析器設定錯誤就寫失敗 → 以條件寫入 `worker_claimed_at` 認領；解析完重讀任務，逾期就寫逾時失敗，否則寫回 `completed` 或 `failed`。
  - 每一次條件寫入被搶先就重讀重判，最多 3 次。
- Python 的 `jobs/service.py` 已有逾期判斷（`is_ai_job_expired`、`regular_job_deadline`）、逾時結果（`timeout_result`，AI 任務是「AI 解析逾時，請重新提交文章。」）與條件寫入的收斂（`_converge_expired_job`）。`storage/s3.py` 只有 `IfMatch` 的條件寫入。
- 擁有者 2026-12-04 定案的「後端與 CI/CD 對齊計畫」（artifact PjkMhA5SFafoD8UKXsJHZN 的「任務服務的內部 API（已定案）」）列出 `create`、`get`、`confirm_dispatch`、`claim`、`complete`、`fail`，錯誤代號 `not_found`、`conflict`、`not_ready`、`expired`、`invalid`、可重試的 `unavailable`；認領代號由 worker 每次產生隨機 UUID，Lambda request id 另外記錄；`complete`、`fail` 以非同步呼叫，被節流時由 Lambda 重送；破壞性變更開新操作。
- #70 列出 Go 改用 `get` 會碰到的兩個差異：`get` 把逾期的處理中 AI 任務一律收斂成失敗（Go 重送只收斂沒有受理紀錄的任務）；`get` 不回 ETag。#69（路由切換 C）之後會讓一般任務沿用同一組寫入操作。

## Goals / Non-Goals

**Goals:**

- 任務服務提供 Go 需要的寫入操作，規則與 Go 現在的行為相同，讓 `02-switch-go-to-job-service` 切換後對外的 HTTP 狀態碼與訊息不變。
- 操作的欄位與語意一次涵蓋 #69 的一般任務，C 只需要放寬接受的值，不必依「破壞性變更開新操作」另開一組。
- 每個操作的請求與回應範例寫進 `contracts/job/operations.json`，由任務服務測試，Go 在 02 以同一份檔案測試。

**Non-Goals:**

- Go 改呼叫任務服務、移除 Go 的 S3 權限：`02-switch-go-to-job-service`。
- 照片函式改經任務服務、一般任務改用這些操作（8 分鐘期限、必帶 Idempotency-Key 等）：#69。這個 change 不改一般任務的任何行為，`jobs.service.create`、`complete`、`fail` 等照片函式在用的函式不變。
- 任務服務檢查文章網址規則：網址規則仍由提交入口負責（Go 的 `NormalizeBlogURL`），見決策「欄位格式錯誤一律回 bad_request，網址規則留在提交入口」。
- 改變 `get` 與 `get_packageable` 的行為。
- 模板變更（任務服務角色已有 `jobs/*` 的讀寫），以及為任務服務設定 `EventInvokeConfig`。

## Decisions

### 任務服務新增六個寫入操作

| 操作 | 02 的呼叫方 | 呼叫方式 | 同一個請求重送 | 做什麼 |
| --- | --- | --- | --- | --- |
| `create` | Go 提交 | 同步 | 安全：以 `job_id` 判斷，第二次走重送規則 | 建立 AI 任務；已存在就套用重送規則並回 `next` |
| `confirm_dispatch` | Go 提交 | 同步 | 安全 | 記錄背景 worker 已受理 |
| `reject_dispatch` | Go 提交 | 同步 | 安全 | 派送被確定拒絕時，把還沒受理的任務改成失敗 |
| `claim` | Go worker | 同步 | 同一個認領代號回相同結果 | 認領處理中、未逾期、沒人認領的任務 |
| `complete` | Go worker | 非同步（`Event`） | 以 `job_id` 加認領代號判斷，第二次被忽略 | 寫入 `completed` 與結果 |
| `fail` | Go worker | 非同步（`Event`） | 同上 | 寫入 `failed` 與結果，或只回報解析到期 |

- 計畫列的五個寫入操作之外多了 `reject_dispatch`：派送被確定拒絕時，Go 現在會把任務寫成失敗（`add-go-agent-photo-parser` 的決策「提交去重與派送恢復」的「確定拒絕」一類），這筆寫入也要搬進任務服務。替代方案是不保存、讓任務停在處理中等期限，但同一把 key 重送時會重新派送，而不是回已保存的失敗，行為會改變，所以不採用。
- 替代方案「只把 S3 讀寫搬進任務服務（通用 storage API）」：擁有者 2026-12-04 已否決，規則會留在呼叫方。
- 這些操作在 02 上線前沒有呼叫者。這不違反 `02-split-python-backend-by-responsibility` 的決策「任務服務雛形只含 Python 現在用到的操作」的理由（不留正式流程不會呼叫的程式）：呼叫方在 02，而且提供方必須先部署（#70 的部署順序），兩個 change 一起起草。

### create 依重送規則回傳下一步 next

`create` 成功時回 `{"ok": true, "created": <bool>, "next": <下一步>, "job": <任務文件>}`，`next` 只有三種：`dispatch`（派送背景 worker）、`accepted`（回 202，不派送）、`failed`（回 500 與已保存的錯誤）。判斷順序與 Go 現在的重送規則相同：

1. 任務不存在：建立，`created: true`、`next: dispatch`。
2. 已存在的任務 `parser` 與請求不同：`conflict`，`field: "parser"`；`blog_url` 不同：`conflict`，`field: "blog_url"`。
3. 已受理（`dispatch_confirmed_at` 或 `worker_claimed_at` 不是 `null`）：`accepted`，不看狀態與期限，不寫入。
4. `failed`：`failed`；`completed`：`accepted`。
5. `processing` 而且還沒到 `expires_at`：`dispatch`。
6. `processing` 而且已到 `expires_at`（現在時間 ≥ `expires_at`）：以 ETag 條件寫入逾時結果（與 `get` 收斂的內容相同），`next: failed`。

- 理由：讓呼叫端只依 `next` 決定回應，不必自己判斷「是否已受理」與「是否逾期」；#69 一般任務的提交入口也只看 `next`，受理與期限的規則只在任務服務一份。
- 這就是 #70 第一個差異的處理：`create` 只收斂沒有受理紀錄的逾期任務（沿用 `fix-ai-parser-pr-review-findings` 的決策「逾期未受理任務重送時收斂為逾時失敗」），已受理的逾期任務回 `accepted`，由之後的狀態查詢收斂；`get` 的規則不變。需要不同語意時開新操作、不改 `get`，這裡的新操作就是 `create`。
- 替代方案：回傳任務讓呼叫端自己判斷。不採用：呼叫端要複製受理與期限的規則，Go 與 #69 的 Python 會各寫一份。

### 狀態轉移都在任務服務內做條件寫入，回應不帶 ETag

每個寫入操作在任務服務內讀任務、判斷、以 ETag 條件寫入；被搶先就重讀重判，最多 3 次。呼叫端不做條件寫入，所以任何回應都不帶 ETag。這是 #70 第二個差異的處理。連續 3 次被搶先時：同步操作（`create`、`confirm_dispatch`、`reject_dispatch`、`claim`）回 `unavailable`（`retryable: true`）；非同步操作（`complete`、`fail`）讓這次呼叫以函式錯誤結束，交給 Lambda 的非同步重試。

### confirm_dispatch 與 reject_dispatch 也回 next

兩者都回 `{"ok": true, "next": "accepted" | "failed", "job": ...}`：已受理或 `completed` 回 `accepted`（不寫入）；`failed` 回 `failed`；`processing` 時 `confirm_dispatch` 寫入 `dispatch_confirmed_at`、`updated_at` 後回 `accepted`，`reject_dispatch` 寫入失敗結果（三個計數 0、`image_urls` 空、`errors` 只有「服務暫時無法開始處理這篇文章，請稍後再重新提交。」、`elapsed_time` 0，與 Go 現在寫的相同）後回 `failed`。兩者都不檢查期限，與 Go 現在的行為相同。

- 與 Go 現在的一處差異：Go 確認派送時讀到「沒有受理紀錄的 `failed`」回 503，這裡回 `failed`，02 會回 500 與已保存的錯誤。這只發生在同一把 key 的兩個請求同時派送、其中一個被確定拒絕的情況；之後用同一把 key 重送本來就得到同一個 500，所以直接回 500。

### 認領代號由 worker 每次產生，Lambda request id 另外記錄

`claim` 帶 `claim_token`（小寫 UUID，worker 每次執行產生一個）與 `request_id`（這次 Lambda 呼叫的 request id）；成功時寫入 `worker_claimed_at`、`updated_at`、`worker_claim_token`、`worker_request_id`。同一個代號重送回相同結果（不寫入）；別的代號回 `already_claimed`。Lambda 重送同一個背景事件時，worker 產生新代號，得到 `already_claimed` 而不解析，所以每個任務最多一次付費解析（`add-go-agent-photo-parser` 的決策「提交去重與派送恢復」）。

- 判斷順序：不存在 → `not_found`；`parser` 不同 → `conflict`（`field: "parser"`）；不是 `processing` → `not_processing`（帶 `status`）；已到期 → 條件寫入逾時結果後回 `expired`；已認領 → 同代號回成功、不同代號回 `already_claimed`；否則條件寫入認領。期限排在已認領之前，與 Go worker 現在的順序相同。
- 替代方案：以 Lambda request id 當代號。不採用：Lambda 重送同一個事件時可能沿用同一個 request id，重送會被當成同一次認領而再解析一次。

### complete 與 fail 以非同步呼叫，期限以任務服務處理時的時間判斷

- `complete` 帶 `result`（JSON 物件）；`fail` 帶 `result`，或改帶 `"timed_out": true` 表示 worker 的解析期限已到，由任務服務寫入 `timeout_result`（Go 不必再保留一份逾時訊息，#69 的擷取 worker 計時到期也用同一個）。兩者只能擇一。
- 判斷順序：不存在 → `not_found`；不是 `processing` → `not_processing`；`worker_claim_token` 不是這個代號 → `claim_mismatch`；已到期 → 條件寫入逾時結果後回 `expired`；否則條件寫入 `status`、`result`、`updated_at`。
- 期限用任務服務處理這個事件時的時間判斷，維持「期限之後不會出現 `completed`」：期限後的狀態查詢與期限後才處理的 `complete` 都收斂成同一個逾時失敗。Go 仍在期限前 20 秒（`parserPublishReserve`）停止解析，留時間給事件排隊。
- 呼叫端收不到非同步呼叫的回傳值，所以除了成功以外的每種結果，任務服務都以 `helper.log_event` 印一行 `{"event": "job_result_ignored", "op", "job_id", "reason": <錯誤代號>}`，可用 CloudWatch Logs Insights 在任務服務的日誌群組查詢。`op` 是 `complete`／`fail` 卻被判成 `bad_request`（欄位缺少或格式不對，例如兩邊的請求形狀不一致）時也印這一行，`reason` 是 `bad_request`，`job_id` 是字串才帶：非同步呼叫的呼叫端看不到回應，函式又正常結束、Lambda 不會重送，沒有這行就查不到結果為什麼沒寫進去。`reason` 是 `not_processing` 時另帶 `status`（已保存的狀態，不是字串時為 `null`），其他 `reason` 不帶，理由見決策「被丟掉的付費結果要查得到」。
- `complete`／`fail` 以函式錯誤結束時（連續 3 次被搶先的 `JobConflictError`，或 S3 的 `SlowDown`、`AccessDenied` 這類規則以外的例外），先印一行 `{"event": "job_result_failed", "op", "job_id", "error_type": <例外類別名稱>}`（`job_id` 是字串才帶），再讓同一個例外原樣往外拋；這時不印 `job_result_ignored`，其他操作的例外也不印。
- 理由：沿用計畫「被節流時 Lambda 自動重送」，worker 不必等待也不必自己重試；結果最多 200 個網址（`apps/backend-go/candidates.go` 的 `maxImageCandidates`），估計數十 KB，低於非同步呼叫的請求上限（AWS 文件 2026 年列為 1 MB），Go 在 02 送出前檢查大小；Go 的檢查門檻是 256 KiB，刻意低於 AWS 上限，見 02 的 design。
- 替代方案：同步呼叫加上 Go 自己重試。不採用：worker 要多處理節流與逾時，任務服務被節流時還會佔著 Go 的執行時間。

### 錯誤代號：新增 conflict、not_processing、already_claimed、claim_mismatch、expired

沿用 `split-job-service` 的決策「任務服務的錯誤代號」：一個代號一種訊息，由 `_ERROR_DETAILS` 對照表決定，只有 `unavailable` 的 `retryable` 是 `true`。

| 代號 | 訊息 | 會回它的操作 | 另帶 |
| --- | --- | --- | --- |
| `conflict` | 請求與已保存的任務不符 | `create`、`claim` | `field`：`parser` 或 `blog_url` |
| `not_processing` | 任務已經結束 | `claim`、`complete`、`fail` | `status`：已保存的狀態，不是字串時為 `null` |
| `already_claimed` | 任務已被其他 worker 認領 | `claim` | 無 |
| `claim_mismatch` | 任務不是由這個認領代號認領 | `complete`、`fail` | 無 |
| `expired` | 任務已逾期 | `claim`、`complete`、`fail` | 無 |
| `not_found` | 任務不存在（沿用） | `create` 以外的五個寫入操作（`create` 遇到不存在的任務會建立） | 無 |
| `malformed` | 任務資料格式錯誤（沿用） | 六個寫入操作都會 | 無 |
| `unavailable` | 任務狀態更新發生競爭，請稍後重試。（沿用） | `create`、`confirm_dispatch`、`reject_dispatch`、`claim` | 無 |

- 計畫的 `invalid` 不採用，見下一個決策。

### 欄位格式錯誤一律回 bad_request，網址規則留在提交入口

缺少欄位或格式不對（例如 `job_id` 不是小寫 UUID、`parser` 不是 `ai`、`fail` 同時帶或都沒帶 `result` 與 `timed_out`）一律回既有的 `bad_request`，不讀寫 S3。任務服務不檢查 `blog_url` 是否符合 Naver 網址規則，原樣保存呼叫端送來的字串，比較時逐字比對（Go 送的一律是 `NormalizeBlogURL` 的結果）。

- 理由：網址規則現在由 Go 與照片函式各自實作，#69 要把網址案例寫成共用契約，任務服務要不要一起檢查，等共用案例出現時再決定；現在在任務服務另寫一份 Python 版規則，萬一比 Go 嚴格，會讓 Go 接受的網址在建立任務時被拒絕。
- 替代方案：照計畫回 `invalid`。延後到 #69。

### 建立任務用「只在不存在時寫入」

`storage/s3.py` 新增帶 `IfNoneMatch="*"` 的寫入，S3 回 412 或 409 時拋出既有的 `ConditionalWriteConflict`；`jobs/repository.py` 新增對應的建立函式。`create` 遇到它就讀回既有任務走重送規則；讀不到就再試建立，連同重讀最多 3 次，之後回 `unavailable`。新任務的形狀與 `contracts/job/cases.json` 的 `new_pending` 相同：`job_id`、`status: "processing"`、`blog_url`、`result: null`、`created_at`、`parser: "ai"`、`expires_at = created_at + 480`、`dispatch_confirmed_at: null`、`worker_claimed_at: null`。

### #69 的一般任務怎麼沿用這些操作

這個 change 不實作，只確認欄位與語意不必另開操作。#69 的規劃是 `POST /api/photos` 的提交改由任務服務接收，照片函式只剩擷取 worker、由任務服務在背景觸發，所以下面以角色描述：

- 提交入口的 `create`：`parser` 這次只接受 `"ai"`；#69 增加一般任務的值（接受更多值不影響現有呼叫者）。8 分鐘期限是 `create` 建立的每個任務都套用的規則；`job_id` 就是 Idempotency-Key，所以一般任務也必須帶鍵。
- 一般任務沒有派送確認：提交入口不呼叫 `confirm_dispatch`，任務在被認領前都算沒有受理，重送時 `create` 回 `dispatch`，重複派送由 `claim` 去重；派送被確定拒絕時可用 `reject_dispatch`。
- 擷取 worker 以 `claim` 認領（帶自己的 `parser`），以非同步的 `complete`／`fail` 寫回，計時到期用 `fail` 的 `timed_out`；被節流時交給 Lambda 的非同步重試。

這組操作沒有涵蓋、#69 要另外處理的事（都是新增，不改這六個操作的介面）：

- 擷取 log 仍寫在 `jobs/{job_id}/{job_id}_logs.json`：收回照片函式的 `jobs/*` 權限時，要新增保存 log 的操作，或把 log 搬到別的位置。
- 任務服務要能非同步觸發擷取 worker：主 spec「The job service answers internal requests」現在寫任務服務 SHALL NOT invoke any Lambda function，#69 要改這條，並給任務服務角色呼叫權限。
- 欄位格式檢查只在 `jobs/api.py`：任務服務自己的 HTTP 提交路由若像 `routes/job_responses.py` 那樣直接呼叫 `jobs.service`，會繞過檢查，要經同一段檢查。
- 一般任務改用 `claim` 後，Lambda 重送同一個事件不會再重跑擷取（#125 記錄現在照片函式記憶體用完後會重跑），這是行為變更，要寫進 #69 的 spec。
- 結果大小的檢查在呼叫端：02 的 Go 送出 `complete` 前檢查 256 KiB，擷取 worker 也要自己檢查。

### 操作範例寫進 contracts/job/operations.json

`contracts/job/operations.json` 是 `{"examples": [...]}`，每個範例有 `name`（不重複）、`op`、`now`（UTC 秒）、`stored`（呼叫前的任務文件，沒有任務時是 `null`）、`request`、`response`、`stored_after`（呼叫後的任務文件，沒有任務時是 `null`）。任務服務的測試逐一以記憶體 S3 放入 `stored`、固定時間、呼叫任務服務入口，比對 `response` 與 `stored_after`；02 的 Go 測試以同一份範例檢查客戶端組出的請求與對回應的解讀。`contracts/job/README.md` 說明欄位與兩邊怎麼使用；`cases.json` 加一個由 `claim` 寫入的已認領案例（含 `worker_claim_token`、`worker_request_id`）。Backend CI 與 Backend Go CI 都已監聽 `contracts/job/`，不必改 workflow。

- 這延續 `split-job-service` 的 Non-Goal：內部 API 文件在 Go 開始呼叫時寫進 `contracts/job`；由提供方先寫，02 直接使用。

### 被丟掉的付費結果要查得到：not_processing 帶 status，函式錯誤印 job_result_failed

封存前的 spectra-review 發現原本的觀察方式會漏算，所以在 2.3.1 上線後補一個 patch（2.3.2），02 上線前部署。

- `complete` 拖過期限才送到時，任務多半已經不是處理中：Web 每 3 秒輪詢 `GET /api/jobs/{job_id}`（最多 10 分鐘，比 8 分鐘的期限長），輪詢走 `jobs.service.get`，期限一到就把處理中的 AI 任務收斂成 `failed`。這時 `complete` 回 `not_processing`，不是 `expired`。原本的紀錄沒有 `status`，分不出這是同一個認領代號重複送達（任務是 `completed`）還是結果被丟掉（任務是 `failed`），而原本的查詢只算 `expired`，正好漏掉最擔心的節流與重試。所以 `reason` 是 `not_processing` 時另帶 `status`。
- 模板沒有設定 `EventInvokeConfig`，Lambda 對非同步事件預設再重試 2 次，用完後事件直接丟棄，也沒有失敗時的轉送目的地。`complete`／`fail` 以函式錯誤結束時，原本日誌只剩不含任務 ID 的 traceback（`JobConflictError` 的訊息不帶 ID），所以在例外往外拋之前印一行帶 `job_id` 與例外類別名稱的 `job_result_failed`。
- 只有 `not_processing` 帶 `status`：其他代號的已保存狀態都是固定的（`expired` 已收斂成 `failed`、`claim_mismatch` 仍是處理中），或沒有任務（`not_found`）、沒有讀任務（`bad_request`）。
- 替代方案：設定 `EventInvokeConfig` 與失敗時的轉送目的地（例如 SQS）。不採用：要改模板與角色權限，超出這個只換映像的 change；先以紀錄與指標觀察，訊號出現時再評估。
- 版號 patch：只多紀錄欄位與一種紀錄，回應與規則都不變，使用者看不到差異。

### 只換映像、patch 版號，測試環境演練只做回歸檢查

模板不變，Backend CD 只換三支 Python 函式的映像，版號 patch（對外行為不變）。新操作在 02 之前沒有呼叫者，雲端上的實際呼叫在 02 的測試環境演練一起做；這次的演練確認既有流程（一般擷取、狀態查詢、打包、Go 的 AI 解析）不受影響，以及任務服務冷啟動時間沒有變長。沒有模板變更，所以不預覽正式 stack 的變更清單（和一般的後端發版相同）。

## Implementation Contract

**行為**

- 任務服務的內部 API 接受 `op` 為 `get`、`get_packageable`、`create`、`confirm_dispatch`、`reject_dispatch`、`claim`、`complete`、`fail` 的事件；前兩個不變。HTTP 事件照舊交給 `routes.jobs`。
- 請求欄位（多出的欄位忽略）：
  - `create`：`job_id`（小寫 UUID，`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`）、`blog_url`（非空字串）、`parser`（`"ai"`）。
  - `confirm_dispatch`、`reject_dispatch`：`job_id`（非空字串）。
  - `claim`：`job_id`（非空字串）、`claim_token`（小寫 UUID）、`request_id`（非空字串）、`parser`（`"ai"`）。
  - `complete`：`job_id`、`claim_token`、`result`（JSON 物件）。
  - `fail`：`job_id`、`claim_token`，加上 `result`（JSON 物件）或 `timed_out: true` 其中之一。
- 成功回應：`create` 是 `{"ok": true, "created", "next", "job"}`；`confirm_dispatch`、`reject_dispatch` 是 `{"ok": true, "next", "job"}`；`claim`、`complete`、`fail` 是 `{"ok": true, "job"}`。`job` 是寫入後（或沒有寫入時讀到）的任務文件。
- 失敗回應沿用 `{"ok": false, "error": {"code", "message", "retryable"}}`，代號、訊息與另帶的欄位見決策的代號表。
- 各操作的判斷順序見決策「create 依重送規則回傳下一步 next」「confirm_dispatch 與 reject_dispatch 也回 next」「認領代號由 worker 每次產生，Lambda request id 另外記錄」「complete 與 fail 以非同步呼叫，期限以任務服務處理時的時間判斷」。逾期一律指「現在時間 ≥ `expires_at`」，`expires_at` 不是整數（不含布林值）時回 `malformed`；逾時結果一律是 `timeout_result(job, now)`。
- 寫入的欄位：建立見決策「建立任務用只在不存在時寫入」；確認派送寫 `dispatch_confirmed_at`、`updated_at`；確定拒絕、逾時、`complete`、`fail` 寫 `status`、`result`、`updated_at`；認領寫 `worker_claimed_at`、`updated_at`、`worker_claim_token`、`worker_request_id`。其他欄位原樣保留。
- `complete`、`fail` 沒有成功時印 `job_result_ignored`（`reason` 是 `not_processing` 時另帶 `status`）；連續 3 次被搶先時以 `JobConflictError` 讓呼叫以函式錯誤結束。這兩個操作以函式錯誤結束時（含其他例外），先印一行 `job_result_failed`（`op`、字串的 `job_id`、`error_type`）再讓例外往外拋。同步操作連續 3 次被搶先回 `unavailable`。
- 其他例外（例如 S3 的 `AccessDenied`）照舊不攔截。

**介面**

- `data_models.JobServiceOperation` 加 `CREATE`、`CONFIRM_DISPATCH`、`REJECT_DISPATCH`、`CLAIM`、`COMPLETE`、`FAIL`；`JobServiceErrorCode` 加 `CONFLICT`、`NOT_PROCESSING`、`ALREADY_CLAIMED`、`CLAIM_MISMATCH`、`EXPIRED`；新增 `JobSubmissionNext`（`DISPATCH`、`ACCEPTED`、`FAILED`）。三者都是 `StrEnum`。
- `jobs/errors.py` 新增具名例外：`JobRequestMismatchError(field)`、`JobNotProcessingError(status)`、`JobAlreadyClaimedError`、`ClaimMismatchError`、`JobExpiredError`；`JobConflictError` 仍只代表條件寫入連續被搶先。`jobs/api.py` 把它們對應成代號，HTTP 狀態碼不在 `jobs/`（沿用 `02-split-python-backend-by-responsibility` 的決策「任務規則以具名例外回報，HTTP 對應留在入口」）。
- `jobs/service.py` 新增 `create_submission`、`confirm_dispatch`、`reject_dispatch`、`claim`、`complete_claimed`、`fail_claimed`；照片函式在用的 `create`、`complete`、`fail`、`get`、`get_packageable`、`get_processing` 不變。新舊兩組建立與寫回函式（`create`／`complete`／`fail` 與 `create_submission`／`complete_claimed`／`fail_claimed`）規則不同，並存只是過渡：#69 讓一般任務改用新的一組後，移除舊的一組。
- `jobs/repository.py` 新增只在不存在時建立任務的函式；`storage/s3.py` 新增 `IfNoneMatch="*"` 的寫入；`tests/flow_fakes.py` 的記憶體 S3 支援 `IfNoneMatch="*"`（物件已存在時拋出與 S3 相同的 412 錯誤）。
- `contracts/job/operations.json` 的格式見決策「操作範例寫進 contracts/job/operations.json」。

**驗收**

- `tests/test_job_service_writes.py` 逐列涵蓋 delta spec 的 Example 表；`tests/test_job_operation_contracts.py` 逐一執行 `contracts/job/operations.json` 的範例，並確認六個寫入操作與五個新代號都至少出現在一個範例；`tests/test_job_service.py` 的既有測試不改斷言照常通過；`tests/test_architecture_boundaries.py` 照常通過（`botocore` 只有 `storage/s3.py` 匯入、`jobs/`、`packages/` 的字串只在 `storage/keys.py`）。
- devcontainer 內整套 `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests`、`ruff check`、`ruff format --check` 通過。

**範圍**

- 範圍內：`jobs/`、`data_models.py`、`storage/s3.py`、測試替身、`contracts/job/`、文件與後端版號。
- 範圍外：Go 的任何程式與模板（02）、照片函式與一般任務（#69）、`infra/photo-resources.yaml`、任務服務的記憶體與逾時。

## Risks / Trade-offs

- [02 延後上線，新操作一直沒有呼叫者] → 兩個 change 一起起草、依序實作；02 的第一個 PR 在這個 change 部署並確認後就開始。
- [過渡期 Go 與任務服務各有一份規則] → 02 上線前，任務服務的新操作沒有呼叫者，正式資料只由 Go 寫入；兩邊寫出的文件形狀由 `contracts/job` 的案例固定。
- [任務服務被節流或執行失敗時，`complete` 的非同步重試可能拖過期限，已付費的結果被丟掉，任務改成逾時失敗] → Go 在期限前 20 秒停止解析；任務服務每次執行很短。被節流時 Lambda 會在之後重送；函式錯誤時的重送要等更久（AWS 文件寫第一次重試約在 1 分鐘後，這個 change 沒有實測），期限前最後一分多鐘送出的結果只要失敗一次就會逾期。這是「期限之後不會出現 completed」的取捨，接受。觀察方式（任務 1.9 修正後）：
  1. 以 CloudWatch Logs Insights 在任務服務的日誌群組查 `event = "job_result_ignored" and op = "complete" and (reason = "expired" or (reason = "not_processing" and status = "failed"))` 的筆數，也就是被丟掉的付費結果。`status = "completed"` 的 `not_processing` 是同一個代號重複送達，不算。
  2. 同一個日誌群組查 `event = "job_result_failed" and op = "complete"` 的筆數，也就是以函式錯誤結束、交給 Lambda 重試的結果；重試成功就不會再出現在第 1 項。
  3. 任務服務的 Lambda 指標 `Throttles`、`Errors`、`AsyncEventsDropped`（重試用完被丟棄的事件）。

  02 上線後的確認與之後的日常檢查都用這些訊號，`apps/backend/CLAUDE.md` 的「觀察被丟掉的付費結果」寫同一份查詢。
- [任務服務同時承接不受節流的 `GET /api/jobs/{job_id}` 輪詢與內部寫入，帳戶並行上限 10、無法保留並行數] → 輪詢量大時會擠掉 `create`／`claim`（回 503，可恢復）與 `complete`（結果被丟掉）。帳戶名額本來就共用，這條路徑是新增的。先記下；上一項的訊號出現時再選對這條路由加節流（平台 patch），或用同一個映像拆出只收內部呼叫的函式。
- [02 上線後，後端回復到這個版本之前，Go 會呼叫不存在的操作而得到 `bad_request`] → 02 的文件任務在 `infra/README.md` 的「回復的下限」加上這一列。

## Migration Plan

1. 實作、測試、文件與 patch 版號在同一個 PR；合併前在測試環境做回歸演練（任務 1.7）。
2. 合併後 Backend CD 換三支 Python 函式的映像，確認正式環境的狀態查詢、打包與 Go 的 AI 解析照常（任務 1.8）。
3. 回復：revert 這個 PR 並 bump patch，由 Backend CD 部署。02 的第一個 PR 部署之後不能單獨回復這個 change，要先回復 02。
