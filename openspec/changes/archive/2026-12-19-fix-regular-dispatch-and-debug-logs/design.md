## Context

04（`04-forward-photo-submissions-to-job-service`，`backend-v3.0.0`，2026-12-18 部署）之後，`POST /api/photos` 的每一筆提交都經照片函式原樣轉給任務服務，由 `apps/backend/src/routes/jobs.py` 檢查請求、`apps/backend/src/jobs/submission.py` 的 `submit_regular_job` 建立任務並派送擷取 worker。02 起就在的兩個派送問題（#81）與 `DEBUG_MODE` 印出整個事件的問題（#143）因此都開始影響正式環境。

現況：

- **派送**：`submit_regular_job` 呼叫內部 API 的 `create`（`parser: "regular"`），回 `next: dispatch` 時交給 `_dispatch_job`。`_dispatch_job` 以 `workers.invoke_async_by_name` 非同步呼叫照片函式，結果分三類：202 已確認、`ServiceCallFailure.is_definite_rejection` 為真（HTTP 400、403、404、413）是確定拒絕、其他都是結果不明。確定拒絕一律呼叫 `reject_dispatch`；`create` 回的 `created`（這次是不是新建）沒有被使用。
- **一般任務不呼叫 `confirm_dispatch`**：沿用 `02-accept-regular-jobs-in-job-service` 的決策「派送擷取 worker：事件只帶 job_id，不呼叫 confirm_dispatch」，理由是少一次同步寫入，重複派送由 `claim` 去重。所以同一把 `Idempotency-Key` 在 worker 認領之前重送，`create` 都回 `created: false`、`next: dispatch`。
- **`dispatch_failure` 紀錄**：`submit_regular_job` 把派送失敗放在回傳的 `RegularJobSubmission.dispatch_failure`，由路由層的 `_submission_response` 呼叫 `_log_dispatch_failure` 印出。`reject_dispatch` 拋出例外（S3 的 `SlowDown`、`AccessDenied`）時，`submit_regular_job` 沒有回傳值，這一行就沒印。
- **`DEBUG_MODE`**：`helper.debug_print` 每次都把訊息收進 log list，`DEBUG_MODE` 有值時再印到標準輸出（CloudWatch）。正式環境三支 Python 函式都開著 `DEBUG_MODE`（`infra/photo-resources.yaml` 的 `EnvironmentSettings`）。印出整個事件或請求本文的有三處：`app.py` 入口的 `Event: {event}`、`request_body.read_request_body` 的 `Raw Event: {event}` 與 `Parsed Request Body: {body}`。擷取 worker 開啟文章前印 `正在訪問: {blog_url}`，這行也收進保存的擷取 log。#143 留言提到的「已將手機版 URL 轉為桌面版」那行已在 01（`backend-v2.4.0`）隨 #140 刪除，`apps/backend/src` 已經沒有。
- 任務服務與打包服務的入口（`job_service_app.py`、`packager_app.py`）本身不印事件；`routes/job_responses.py` 印的 `Response:` 是回給使用者的任務狀態與結果（`job_id`、`status`、`result` 的計數、照片網址、錯誤訊息），不含請求事件、帳號 ID 或 IP。

## Goals / Non-Goals

**Goals:**

- 同一把 key 重送時，派送被確定拒絕不會再把仍在處理中的一般任務改成 `failed`。
- 每一次沒有被確認的派送都剛好印一行 `dispatch_failure`，包括之後 `reject_dispatch` 以例外結束的情況。
- 三支 Python 函式在 `DEBUG_MODE` 下印出或收進 log 的內容，不含請求的本文、標頭、`requestContext`（帳號 ID、`x-forwarded-for` 的使用者 IP）與使用者送來的網址；擷取 worker 自己寫的紀錄不含任務的文章網址。

**Non-Goals:**

- **不改 Go 後端（`apps/backend-go`）**：Go 的 AI 提交流程另有一個更窄的窗口，見 Risks 第一項，記到 #81。
- **不關閉正式環境的 `DEBUG_MODE`**：見決策「入口只記事件摘要」的否決方案。
- **瀏覽器函式庫的錯誤訊息**：Playwright 開啟頁面逾時這類例外的訊息可能帶有正在開啟的網址，擷取失敗時會成為結果的 `errors` 與擷取 log 的一部分。這是回給提交者本人看的錯誤說明，網址也是正規化之後的寫法（只有主機與路徑）；要改寫函式庫的訊息才能去掉，不在這個 change 處理。
- **擷取出來的照片網址**：擷取 log 逐張記下 Naver CDN 的照片網址，不是使用者輸入，保留（擷取除錯需要）。
- **不改 `DEBUG_MODE` 的意義**：沿用 `clear-debug-logs-per-invocation` 的 Non-Goal「不改 `DEBUG_MODE` 的意義」，`debug_print`、`log_entry`、`log_event` 的收集與印出規則不變，只改三處呼叫端傳進去的內容。
- 不改模板、參數檔、平台與 Web；不改 `contracts/job`；不改內部 API 的任何操作。

## Decisions

### 重送時的確定拒絕比照結果不明，不呼叫 reject_dispatch

`_dispatch_job` 多收一個參數，說明這次派送是不是重送（由 `submit_regular_job` 依 `create` 回的 `created` 傳入：`created: false` 就是重送）。派送被確定拒絕時：

| 這次派送 | 處理 | 回應 | 任務 | 紀錄 |
| --- | --- | --- | --- | --- |
| 第一次提交（`created: true`） | 呼叫 `reject_dispatch`（不變） | 依 `reject_dispatch` 的 `next`：`failed` 回 500、`accepted` 回 202；它回錯誤代號時回 503 | 通常是 `failed` | `dispatch_failure`（`rejected`）；`reject_dispatch` 回錯誤代號時另有 `submit_rejected`（`job_service_rule_error`） |
| 重送（`created: false`） | **不呼叫任何任務操作** | 503「服務暫時忙碌，請稍後再試一次。」 | 維持 `processing` | 只有 `dispatch_failure`（`rejected`），沒有 `submit_rejected` |

- **理由**：重送代表先前至少有一次請求走到 `next: dispatch`，那次的派送可能已經送達（只是回應遺失）。一次確定拒絕只能證明「這一次」沒有排進佇列，不能證明先前的也沒有；`reject_dispatch` 只該在確定沒有任何一次派送送達時把任務標成失敗，也就是第一次提交。
- **回應與紀錄**：重送時被確定拒絕，和結果不明一樣回 503、任務維持處理中，所以也比照結果不明不印 `submit_rejected`（`02-accept-regular-jobs-in-job-service` 的決策「紀錄沿用 Go 的事件名稱與欄位」規定的是「派送結果不明之外的 503 才印」，這裡多一種同性質的例外，Go 沒有這種情況）。`dispatch_failure` 照實記 `failure_kind: "rejected"` 與 AWS 的 `error_code`、`error_http_status`，維運才看得到權限或函式名稱的問題；`failure_kind` 的值仍只有 `rejected` 與 `outcome_unknown` 兩種，不新增。
- **使用者看到的**：Web 對 503 會以同一把 key 自動重送；拒絕若持續（例如權限真的壞了），每次都是 503，最後 Web 顯示錯誤。任務若先前其實也沒有送達，期限（480 秒）一到由狀態查詢收斂成逾時失敗；先前若已送達，worker 照常認領並完成。
- **對既有決策的影響**：`02-accept-regular-jobs-in-job-service` 的決策「派送擷取 worker：事件只帶 job_id，不呼叫 confirm_dispatch」的分類表寫「確定拒絕 → 呼叫 `reject_dispatch`」。這個 change 只把它限定在第一次提交；同一個決策的其他內容（事件只帶 `job_id`、不呼叫 `confirm_dispatch`、呼叫失敗的共用分類、派送的逾時）都不變，所以不標成取代整個決策。
- **否決的方案**：
  - 派送成功時記錄時間（例如 `dispatch_attempted_at`），`reject_dispatch` 看到就回 `accepted`：要新增任務文件欄位、改 `contracts/job/operations.json` 與 Go 的共用範例測試，範圍大得多；而且派送「成功」的回應正是可能遺失的那一個，記錄時間的寫入一樣可能沒做到。
  - 一般任務也呼叫 `confirm_dispatch`：推翻 02 的決策（多一次同步寫入）；`confirm_dispatch` 寫入失敗時，同樣的窗口仍在。
  - 重送時被確定拒絕改回 409 或 500：使用者會被要求換新的 key 重送，可能讓已在處理的任務重複擷取一次；503 讓 Web 以同一把 key 重送，安全。

### dispatch_failure 在派送失敗當下由提交流程印出

- `dispatch_failure` 的印出從 `routes/jobs.py` 移到 `jobs/submission.py`：`_dispatch_job` 拿到派送失敗（`DispatchFailure`）之後，**在任何後續動作之前**（包括呼叫 `reject_dispatch`）就以 `helper.log_event` 印一行，比照 Go 的 `apps/backend-go/submission.go`（先 `logDispatchFailure` 再 `RejectDispatch`）。事件名稱、欄位、順序與值都不變：`event`、`job_id`、`failure_kind`、`error_type`，以及 AWS 錯誤帶有時才寫的 `error_code`、`error_http_status`。
- 路由層刪除 `_log_dispatch_failure` 與 `_DISPATCH_FAILURE_EVENT`；`_submission_response` 只印 `submit_rejected`。
- `RegularJobSubmission` 刪除 `dispatch_failure` 欄位：唯一的讀取者是路由層印紀錄的那一段（以 `grep -rn "dispatch_failure" apps/backend/src` 確認，`apps/backend/tests` 只比對印出的紀錄，不讀這個欄位）。`_failed_submission` 與 `_busy_from_rule_error` 的 `dispatch_failure` 參數一併刪除。`DispatchFailure` 與 `DispatchFailureKind` 保留，給 `_invoke_extraction_worker` 回傳與印紀錄用。
- `jobs/submission.py` 因此匯入 `helper`；模組 docstring 的「只匯入 workers、jobs.api、data_models 與標準函式庫」「紀錄都由路由層決定」改寫成：`dispatch_failure` 由提交流程在派送失敗當下印（與 Go 相同的位置），`submit_rejected` 與 HTTP 回應仍由路由層決定。`tests/test_architecture_boundaries.py` 對 `jobs/submission.py` 沒有匯入限制（它看守的是 `jobs.api` 的匯入鏈不含 `jobs.submission`，以及 `routes/jobs.py` 自己的匯入），不必改。
- **否決的方案**：由路由層傳入回呼函式給 `submit_regular_job`：多一層間接，只為了讓紀錄留在路由層；`dispatch_failure` 描述的是派送本身，不是 HTTP 回應，放在派送的地方最直接，也和 Go 一致。

### 入口只記事件摘要

- `app.py` 的 `helper.debug_print(f"Event: {event}")` 改成只記摘要，由新的私有函式（例如 `_describe_event(event) -> str`）組出，任何型別的事件都不拋例外：
  - 帶 `_async_worker` 的 dict：記 `_worker_type`（是字串時才記，否則寫「沒有可用的類型」）與 `job_id`、`package_id`（各自是字串時才記）。
  - API Gateway 事件（`router.is_http_api_event(event)` 為真）：記 `requestContext.http.method` 與 `rawPath`（各自是字串時才記），不記 `rawQueryString`。
  - 其他事件：只記事件的型別名稱（例如 `dict`、`list`）。
  - 不記 `body`、`headers`、`requestContext` 的其他欄位（`accountId`、`identity`、`sourceIp` 等）、`pathParameters`、`queryStringParameters`、`cookies`，也不記 dict 的其他鍵。
- 摘要仍經 `helper.debug_print`：收進 log list、`DEBUG_MODE` 有值時印出，行為與原本相同，只是內容變小。
- **為什麼不用 `router.extract_route_info`**：它假設事件是 dict，遇到不是 API Gateway 格式的事件可能拋錯（#116，由 06 處理）；摘要函式自己逐欄檢查型別，不依賴它。
- **否決的方案**：直接關閉正式環境的 `DEBUG_MODE`：擷取 log（保存到 S3、除錯擷取失敗時唯一的線索）的收集不受 `DEBUG_MODE` 影響，但標準輸出會少掉所有 `[DEBUG]` 行，排查正式環境的問題要先改模板再部署；而且它是模板變更，要走 Backend CD 並另外演練。只移除不該印的內容，問題就解決了。

### 請求內容檢查不印事件與本文

- `request_body.read_request_body` 刪除 `Raw Event: {event}` 與 `Parsed Request Body: {body}` 兩行，不換成摘要：任務服務與打包服務的入口本來就不印事件，呼叫它的兩條路由各自有不受 `DEBUG_MODE` 影響的結構化紀錄（`submit_rejected`、`http_route_unknown` 等），除錯不需要整個本文。
- 檢查規則、回傳值與 `MALFORMED_BODY_MESSAGE` 都不變。

### 擷取 log 不記文章網址

- 擷取開啟文章頁面前的 `正在訪問: {blog_url}` 改成不帶網址的固定文字（例如「正在開啟文章頁面」）。
- **理由**：任務文件本身就保存正規網址（`jobs/{job_id}/{job_id}_results.json` 的 `blog_url`），擷取 log 存在同一個任務的位置，不必再記一次；#141 已把「網址檢查通過」那行改成不記網址，這行是剩下的一處。01 之後開啟的一律是正規網址（只有主機與路徑），所以這行在 #143 寫成時擔心的查詢參數已經不存在，但仍沒有必要記。
- 不改：照片網址的逐張紀錄、去重與排序的紀錄、`extraction_resources` 等結構化紀錄。

## Implementation Contract

**行為**

1. **重送時被確定拒絕**：已存在、處理中、還沒被認領的一般任務，以同一把 `Idempotency-Key` 重送，派送回 AWS 錯誤 `AccessDeniedException`（HTTP 403）時，回應是 HTTP 503 `{"error": "服務暫時忙碌，請稍後再試一次。"}`，保存的任務仍是 `processing`、內容不變，沒有呼叫 `reject_dispatch`（S3 沒有寫入），標準輸出剛好一行 `dispatch_failure`（`failure_kind: "rejected"`、`error_type`、`error_code: "AccessDeniedException"`、`error_http_status: 403`），沒有 `submit_rejected`。HTTP 400、404、413 的確定拒絕相同。
2. **第一次提交被確定拒絕**：不變，仍呼叫 `reject_dispatch`，回 HTTP 500「服務暫時無法開始處理這篇文章，請稍後再重新提交。」，任務是 `failed`，一行 `dispatch_failure`（`rejected`）。
3. **`reject_dispatch` 以例外結束**：第一次提交的派送回 403、`reject_dispatch` 讀寫 S3 遇到 `AccessDenied`，這次呼叫以函式錯誤結束（例外往外拋），標準輸出仍剛好一行 `dispatch_failure`（`failure_kind: "rejected"`、`error_code: "AccessDeniedException"`、`error_http_status: 403`），而且印在例外之前。
4. **紀錄的位置**：每一次沒有被確認的派送剛好一行 `dispatch_failure`，由 `jobs/submission.py` 印；`routes/jobs.py` 不再印它。欄位與值和 02 的 spec、Go 相同。
5. **`DEBUG_MODE` 的輸出**：`DEBUG_MODE` 開啟時，下列呼叫印到標準輸出的內容與收進 `helper.get_logs()` 的內容，都不含事件帶的帳號 ID、`x-forwarded-for` 的 IP、請求本文裡的值與使用者送來的網址（`Idempotency-Key` 不在其中：它轉成小寫就是 `job_id`，事件摘要、`dispatch_failure` 等紀錄本來就記 `job_id`）：
   - 照片函式收到 `POST /api/photos`（轉送到任務服務，任務服務真的處理提交）
   - 打包服務收到 `POST /api/packages`
   - 照片函式收到擷取 worker 事件並完成一次擷取：保存的擷取 log 與標準輸出不含任務的 `blog_url`
   入口的摘要行仍在：照片函式的 log list 第一筆是事件摘要（HTTP 方法與路徑，或 worker 類型與 `job_id`）。擷取 worker 開始時會清空 log list，所以照片函式執行擷取 worker 的呼叫，摘要只留在標準輸出（`DEBUG_MODE` 開啟時）。

**介面與資料形狀**

- `jobs.submission.RegularJobSubmission` 少了 `dispatch_failure` 欄位，其餘欄位不變；`submit_regular_job(job_id, blog_url)` 的簽名不變。
- `_dispatch_job` 多一個表示「這次是不是重送」的參數（名稱不縮寫，例如 `is_repeated_submission`）。
- `dispatch_failure`、`submit_rejected` 的事件名稱、欄位與值不變；HTTP 回應碼與訊息只有「重送時被確定拒絕」由 500 改成 503。
- `request_body.read_request_body` 的簽名與回傳值不變。

**驗收**

- `apps/backend/tests/test_regular_job_submission.py`：新增重送時被確定拒絕的測試（403、400、404、413，每種都確認 503、任務不變、沒有呼叫 `reject_dispatch`、紀錄如上）與 `reject_dispatch` 拋出 S3 例外時仍印 `dispatch_failure` 的測試；既有的「Dispatch outcomes」範例照常通過。
- 新增 `apps/backend/tests/test_debug_output_scope.py`：開著 `DEBUG_MODE`，以帶標記值的事件（`requestContext.accountId` `123456789012`、`x-forwarded-for` `203.0.113.7`、標頭與 `blog_url` 帶可辨識的值；`Idempotency-Key` 就是 `job_id`，不當成標記）跑上面三種呼叫，標準輸出與 log list（以及保存的擷取 log）都不含這些標記；照片函式的事件摘要行存在。
- `apps/backend/tests/test_invocation_log_scope.py` 照常通過（它比對的是筆數與識別碼，摘要變小不影響筆數）。
- `apps/backend/tests/test_extraction_deadline.py` 兩段 docstring 裡「入口會印 `[DEBUG] Event: ...`」的說法改成新的行為。
- devcontainer 內全部單元測試、`ruff check`、`ruff format --check` 通過。

**範圍**

- 範圍內：`apps/backend/src/jobs/submission.py`、`apps/backend/src/routes/jobs.py`、`apps/backend/src/app.py`、`apps/backend/src/request_body.py`、`apps/backend/src/extraction/naver.py` 的上述行為與對應的測試、四份文件（`apps/backend/CLAUDE.md`、`apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md`）、版號 `3.0.1`。
- 範圍外：Go 後端、模板與參數檔、`contracts/job`、內部 API 的操作、`DEBUG_MODE` 的設定、照片網址的紀錄、Playwright 錯誤訊息的內容、#116（06 處理）。

## Risks / Trade-offs

- [Go 的 AI 任務在「202 之後 `confirm_dispatch` 寫入失敗、使用者以同一把 key 再送一次、第二次派送剛好被確定拒絕」時，仍會呼叫 `reject_dispatch`，把已排進佇列的 AI 任務改成失敗] → Go 收到 202 之後就呼叫 `confirm_dispatch`，正常情況下重送時 `create` 回 `accepted`、不再派送，所以只剩這個比一般任務窄得多的窗口；這個 change 不改 Go，記到 #81，之後若要處理，比照這裡的做法（重送時的確定拒絕不呼叫 `reject_dispatch`）。
- [重送時被確定拒絕，而先前的派送其實也沒有送達] → 任務停在 `processing`，到期限（480 秒）由狀態查詢收斂成逾時失敗，使用者等 8 分鐘才看到失敗，而不是立刻看到 500。觸發條件是第一次派送結果不明、重送時又剛好被確定拒絕，兩次之間權限或函式正在變更，極少見；以 `dispatch_failure` 的 `failure_kind = "rejected"` 查得到。
- [拒絕持續時 Web 一直收到 503] → Web 對 503 的自動重送有上限，之後顯示錯誤；維運以 `dispatch_failure` 的 `error_code` 找原因（例如 `AccessDeniedException`）。
- [`DEBUG_MODE` 少了整個事件，排查請求格式的問題時資訊變少] → 請求格式的問題由任務服務的 `submit_rejected`（`reason: "invalid_request"`）與打包服務的 400 回應看得到；需要看整個請求時，在測試環境重現。
- [`test_invocation_log_scope.py` 判斷「沒有提到前一次的識別碼」的力道變弱] → 摘要不再帶本文與標頭，前一次呼叫的 key 本來就不會出現在摘要裡；測試另外比對筆數，跨呼叫累積仍會讓筆數不同而失敗。

## Migration Plan

1. 一個 PR：程式、測試、文件與版號（`3.0.1`）一起合併；模板不變，Backend CD 只換三支函式的映像。
2. 合併前以 Deploy Test 部署分支到測試環境演練：送一般任務與 AI 任務各一篇，查三支函式日誌群組部署後的 `[DEBUG]` 行。
3. 合併後確認正式環境：同樣查日誌群組，並以正式 Web 送一篇一般任務。
4. **回復**：revert 這個 PR，再把版號改成比最新的 `backend-v*` tag 更新的 patch（`3.0.1` 之後沒有別的版本時是 `3.0.2`，在 `apps/backend` 執行 `uv version 3.0.2`）。回復是安全的：沒有改任務文件格式、模板與任何操作，舊程式讀得懂新程式留下的所有資料。
