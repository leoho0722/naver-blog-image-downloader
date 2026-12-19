## Context

- **`get` 的由來**：change `split-job-service`（2026-12-15）拆出任務服務時，內部 API 先做了 `get` 與 `get_packageable` 兩個讀取操作。`get_packageable` 給打包服務用；`get` 當時沒有呼叫者，是擁有者選定範圍時一併納入的，理由是先固定錯誤代號，#69 的狀態查詢與 #70 的 Go 就能直接使用（決策「任務服務的內部 API 只有 get 與 get_packageable」）。
- **後來沒人用它**：
  - 狀態查詢 `GET /api/jobs/{job_id}` 由任務服務自己回應，`routes/jobs.py` 的 `_job_status_response` 在同一個行程裡直接呼叫 `jobs.service.get`，不經內部 API。這符合後端 3.0.2 起「路由模組一律直接呼叫規則」的原則（見 `apps/backend/CLAUDE.md` 的「模組依賴方向」）。
  - Go 只用六個寫入操作，沒有 `get` 的常數。
  - Web 不碰內部 API。
- **#185 的由來**：change `06-retire-photo-function-routes` 的決策「記錄 get 操作的呼叫者」要求 #69 與 #70 都完成後搜尋呼叫者，沒有就開 issue 移除；它的 Non-Goals 也寫明「這一步只記錄呼叫者；沒有呼叫者時另開 issue，不在這裡刪除」。#185 就是那個 issue，搜尋結果寫在它的本文（2026-12-19，`main` 是 `27f7e0d`）。
- **現在的程式**：
  - `jobs/api.py`：`_answer` 的 `match` 有 `JobServiceOperation.GET` 分支，交給 `_get`；`_get` 呼叫 `service.get`，以 `_GET_ERRORS`（`JobNotFoundError`、`JobConflictError`、`MalformedJobError`）轉成錯誤代號。
  - `data_models.JobServiceOperation` 有 `GET = "get"`。
  - 任務服務入口 `job_service_app.lambda_handler` 把非 HTTP 事件交給 `jobs.api.handle_request`。
- **版號**：`apps/backend/pyproject.toml` 現在是 `3.0.3`，`backend-v3.0.3` 已有 tag（PR #188 統一 uv 版本時發布）。

## Goals / Non-Goals

**Goals:**

- 任務服務的內部 API 只剩八個有呼叫者的操作：`get_packageable`、`create`、`confirm_dispatch`、`reject_dispatch`、`claim`、`complete`、`fail`、`save_extraction_log`。
- spec、`apps/backend/CLAUDE.md`、三份 README 與 `contracts/job/README.md` 對內部 API 的描述和程式一致。
- 測試不再拿 `get` 當一般的內部請求，而且有一個測試確認 `get` 回 `bad_request`。

**Non-Goals:**

- **不動 `jobs.service.get`**：`GET /api/jobs/{job_id}` 仍直接呼叫它，`routes/jobs.py` 只能從 `jobs.service` 用 `get` 的邊界看守（`JOB_ROUTES_ALLOWED_JOB_SERVICE_NAMES`）也不變。
- **不動 #186 的過渡分支**：沒有 `parser` 的任務當成一般任務（`_stored_parser`），以及以 `created_at` 加 300 秒推算期限（`regular_job_deadline` 的退路），都留給 #186，等 `jobs/` 底下的舊任務文件刪光才處理。spec 裡「Logged parser」那一列的舊任務說明也一樣不動。
- **不改 `infra/README.md` 的歷史描述**：「任務服務拆分的部署順序」與「擷取 worker 改經任務服務的部署」寫的是當時的狀況（先提供 `get`、`get_packageable`），照實保留。
- **不改 Go**：Go 沒有 `get` 的常數，`contracts/job/operations.json` 也沒有 `get` 的範例，所以 Go 的程式與測試不必動。
- **不改 Web**：Web 不呼叫內部 API。

## Decisions

### 移除內部 API 的 get 操作，保留 jobs.service.get

**Supersedes**: split-job-service / 任務服務的內部 API 只有 get 與 get_packageable

- **做法**：刪除 `jobs/api.py` 的 `get` 分支、`_get` 與 `_GET_ERRORS`，以及 `data_models.JobServiceOperation.GET`；`jobs.service.get` 保留。
- **為什麼刪**：
  - 當初保留 `get` 的理由是給 #69 的狀態查詢與 #70 的 Go 使用，兩者完成後都沒有用它。
  - `split-job-service` 的決策本身也寫「不留正式流程不會呼叫的程式」，`get` 是那次唯一的例外，現在例外的理由已經不存在。
- **那個決策裡仍然成立的部分**：`get_packageable` 成功時回傳整份任務文件、不挑欄位。打包 worker 需要 `result.image_urls` 與 `parser`，任務文件的形狀由 `contracts/job` 固定，這次不改。
- **為什麼保留 `jobs.service.get`**：狀態查詢的規則（逾期收斂、持續競爭回 503）只在它裡面，路由直接呼叫它符合「路由模組一律直接呼叫規則」。
- **#69、#70 沒用 `get` 是對的，不是漏掉了**：
  - **狀態查詢**：
    - API Gateway 把 `GET /api/jobs/{job_id}` 直接交給任務服務，任務服務就是 `jobs/` 的擁有者，依資料歸屬拆服務時，擁有者直接回應自己的路由。
    - 在同一個行程裡改經 `jobs.api.handle_request` 送 `get`，不會多一道邊界，只會多一層轉換：例外先轉成錯誤代號，路由再把代號轉成 HTTP。change `06-retire-photo-function-routes` 刪除 `packager/api.py`，收掉的就是這種轉換。
    - 06 的統一原則是：只有「請求欄位檢查只寫在內部 API 裡、而且內部 API 還有其他呼叫者」的操作才經內部 API（見 `apps/backend/CLAUDE.md` 的「模組依賴方向」）。狀態查詢不符合：`get` 的 `job_id` 檢查雖然寫在 `jobs/api.py`，但路由本來就以 `router.path_parameter` 自己取出並檢查 `job_id`，不依賴內部 API；`get` 也沒有其他呼叫者。
    - 改由別的函式接狀態查詢、再以 Lambda 呼叫 `get`，每次輪詢會多一跳與一次冷啟動的機會，還同時佔兩個並行名額。帳戶並行上限是 10，輪詢又是流量最大的路徑。
  - **Go**：
    - `create` 依重送規則回傳任務文件，`claim` 回傳 worker 要用的 `blog_url` 與 `expires_at`，AI 任務的狀態查詢也走同一條 `GET /api/jobs/{job_id}`，所以 Go 沒有單獨讀任務的需要。
    - 先 `get` 再決定要不要 `claim`，中間的狀態可能已被別人改掉，還多一次同步呼叫；`claim` 本身就是讀、判斷、條件寫入一次完成。
  - **`get_packageable` 不是 `get` 的替代品**：它是打包專用的讀取，持續被搶先時回 `not_ready` 帶重讀到的狀態，不回 `unavailable`。讀取類操作有它一個就夠了。
- **什麼情況下要加回讀取操作**：
  - **條件**：之後有一支沒有 `jobs/` 權限的函式需要讀任務狀態，例如決定讓回應狀態查詢的函式不持有 S3 權限。
  - **不屬於這個條件的情況**：`apps/backend/CLAUDE.md` 的「並行名額的風險」記的選項是「用同一個映像拆出只收內部呼叫的函式」。照那個做法拆，兩支函式都持有 `jobs/` 權限，狀態查詢仍在自己的行程直接呼叫 `jobs.service.get`，不需要加回 `get`。
  - **做法**：依那個呼叫者的需要設計讀取操作與錯誤代號；需求剛好和這次移除的 `get` 相同時，revert 這個 change 的程式部分就能拿回來，再 bump patch。
  - **不必加回**：同一個行程裡讀任務（任務服務自己的路由），照樣直接呼叫 `jobs.service.get`。
- **不採用的做法**：
  - **保留 `get` 並寫下理由**：沒有可寫的理由。之後真的有其他函式要讀任務時，依當時的呼叫者設計操作，比沿用一個沒有用過的介面準確。
  - **保留 `get` 但標成已棄用**：沒有呼叫者需要過渡期，只會多一段要維護的說明。

### get 改回 bad_request，不留相容處理

- **做法**：移除之後，`{"op": "get", ...}` 走 `_answer` 原本處理「不認得的 op」的路徑：`JobServiceOperation("get")` 拋出 `ValueError`，回 `bad_request`（`無法辨識的任務服務請求`，`retryable: false`），不讀寫 S3。`complete`、`fail` 以外的操作不印 `job_result_ignored`，所以 `get` 也不印。
- **不用特別處理**：`_answer` 先檢查 `job_id`、再轉換 `op`，兩種 `bad_request` 的回應相同，呼叫端分不出差別。
- **不採用的做法**：給 `get` 一個專用的錯誤代號或訊息。不採用，因為沒有呼叫者會讀到它；新增錯誤代號還會牽動 Go 對不認得代號的處理（見 `contracts/job/README.md` 的相容性規則）。

### spec 刪除 get 的範例列，由狀態查詢路由的既有情境承接

`backend-job-service` 的「The job service answers internal requests」有五列範例用 `get`。每一列在其他需求都已有以 `GET /api/jobs/{job_id}` 描述的對應情境，所以直接刪除，不改寫成新的情境：

| 刪除的 `get` 範例列 | 已經涵蓋同樣結果的情境 |
| --- | --- |
| 期限還有 10 秒的處理中一般任務，回 `processing` | `backend-job-service`「Answer the job status route for each stored job」第 1 列（200） |
| 期限已過的處理中一般任務，收斂成 `failed` | 同上第 3 列（500，逾時結果）；`backend-photo-extraction`「Settle an expired regular job on read」 |
| 沒有任務，回 `not_found` | 同上第 4 列（404） |
| AI 任務的 `expires_at` 是字串，回 `malformed` | 同上第 5 列（500，AI 資料格式錯誤） |
| 逾期收斂連續 3 次被搶先，回 `unavailable` | `backend-photo-extraction`「Ask the client to retry when settlement keeps conflicting」（一般任務，503）；`backend-ai-photo-parser`「Report a retryable error when the status cannot settle」（AI 任務，503） |

另外三處以 `get` 描述的地方改寫：

- **「Unrecognized requests」**：用 `get` 的三列（字串事件、缺 `job_id`、`job_id` 是數字）改成 `get_packageable`。字串事件那一列繼續測「事件不是物件」，另外兩列繼續測「認得的操作、`job_id` 不合格」；再加一列 `{"op": "get", "job_id": "j1"}`，確認 `get` 已經不被接受。
- **「Drop entries recorded before the invocation」**：事件改成 `get_packageable`。沒有任務時它一樣回 `not_found`，也一樣讀 `jobs/missing/missing_results.json`。
- **「Log a result that arrives after a status query failed the job」**：狀態查詢改用 `GET /api/jobs/{job_id}`，這才是正式環境裡真的會把任務收斂成 `failed` 的路徑。

`backend-photo-extraction` 的「Regular jobs end at their deadline」只把讀取的入口從「the job status route, `get`, or `get_packageable`」改成「the job status route or `get_packageable`」，規則本身不變。

### 以 get 當範例的測試改用 get_packageable，驗證 get 規則的測試改走狀態查詢路由或刪除

測試裡的 `get` 分成兩類，處理方式不同：

- **拿 `get` 當一般的內部請求**（測的是入口分流、log 清空、Lambda 替身、內部請求不被當成 HTTP 請求等，和 `get` 的規則無關）：改用 `get_packageable`，帶同樣的 `job_id`。對沒有任務的 `job_id`，兩者都回 `not_found`，而且都只讀一次 `jobs/<job_id>/<job_id>_results.json`；對已完成的任務，兩者都回 `{"ok": true, "job": <任務文件>}`。斷言不必改，只改事件與說明文字。
  - `test_resource_routes.py`
  - `test_regular_job_submission.py`
  - `test_http_helpers.py`
  - `test_invocation_log_scope.py`
  - `test_flow_fakes_lambda.py`
  - `test_job_service_client_calls.py`（只有 `invoke_sync` 設定測試送給假 client 的內容，任務服務不會執行）
- **驗證 `get` 自己的規則**：
  - `test_job_service.py`：`SUCCESS_CASES` 與 `ERROR_CASES` 裡 `op` 是 `get` 的四筆刪除，上一節的對照表已列出涵蓋它們的測試；連續被搶先回 `unavailable` 的 `test_ask_client_to_retry_when_settlement_keeps_conflicting` 刪除，`test_regular_job_expiry.py` 的同名測試經 `GET /api/jobs/{job_id}` 做了同樣的斷言（3 次嘗試、ETag 每次不同、任務維持處理中）；AI 任務的 503 由 `test_ai_job_state.py` 的 `test_status_returns_503_when_expiry_write_keeps_conflicting` 涵蓋，它不數嘗試次數，次數由 `test_job_service.py` 的 `CONFLICT_CASES`（`ai_job_still_processing`，經 `get_packageable`）斷言，狀態查詢與 `get_packageable` 共用 `jobs/service.py` 的 `_converge_expired_job`；`test_do_not_catch_unexpected_errors` 只留 `get_packageable`。
  - `test_job_service_writes.py`：`test_log_a_result_that_arrives_after_a_status_query_failed_the_job` 改成先以 `GET /api/jobs/{job_id}` 經任務服務入口查詢，斷言 HTTP 500、`status: "failed"`、`result.elapsed_time` 485，查詢本身不印 `job_result_ignored` 與 `job_result_failed`，其餘斷言不變；`test_print_nothing_for_the_errors_of_the_other_operations` 的 `get` 那一筆改成對不存在的任務送 `get_packageable`。
  - 兩個檔案的無法辨識請求清單照新的「Unrecognized requests」表更新，`SPEC_UNRECOGNIZED_EVENTS` 從 21 列變成 22 列；`test_job_service.py` 的補充清單（`EXTRA_UNRECOGNIZED_EVENTS`）裡用到 `get` 的每一筆都改用 `get_packageable`，重複的刪掉（改完的完整清單見 tasks 1.4）。其中測 `op` 大小寫與型別的三筆（`{"op": "GET"}`、`{"op": ["get"]}`、`{"op": {"name": "get"}}`）一定要改：移除之後 `get` 本來就不認得，這三筆不論程式對不對都回 `bad_request`，就測不出「把 `op` 轉小寫」這類錯誤。

### 版號 bump 到 3.0.4（Python patch）

- **為什麼是 patch**：移除的是沒有呼叫者的內部操作，API Gateway 的路由、Web 與 Go 看到的行為都不變。
- **怎麼 bump**：`backend-v3.0.3` 已發布，所以在 `apps/backend` 執行 `uv version --bump patch` 得到 `3.0.4`，`uv.lock` 由同一個指令更新。
- **不必 bump 的部分**：Go 與平台不動，也不必 bump。

## Implementation Contract

- **行為**：
  - 任務服務的內部 API 收到 `{"op": "get", "job_id": <任何值>}` 時，回 `{"ok": false, "error": {"code": "bad_request", "message": "無法辨識的任務服務請求", "retryable": false}}`，不讀寫任何 S3 物件，不呼叫任何 Lambda，不印 `job_result_ignored`。
  - 其他八個操作的請求與回應完全不變。
  - `GET /api/jobs/{job_id}` 的回應（200、404、500、503，帶 `Cache-Control: no-store`）完全不變。
- **介面**：
  - `data_models.JobServiceOperation` 剛好八個成員：`GET_PACKAGEABLE`、`CREATE`、`CONFIRM_DISPATCH`、`REJECT_DISPATCH`、`CLAIM`、`COMPLETE`、`FAIL`、`SAVE_EXTRACTION_LOG`。
  - `jobs.api` 沒有 `_get` 與 `_GET_ERRORS`。
  - `jobs.service.get` 的簽名與行為不變。
- **失敗模式**：沒有新的錯誤代號。之後若有人誤送 `get`，得到的是和其他不認得的操作相同的 `bad_request`。
- **驗收**：
  - 在 devcontainer 的 `apps/backend` 執行 `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests`，全部通過；`uv run --no-sync ruff check .` 與 `uv run --no-sync ruff format --check .` 都沒有問題。
  - `test_job_service_writes.py` 的無法辨識請求表裡，`{"op": "get", "job_id": "j1"}` 那一列通過：回 `bad_request`、沒有 S3 與 Lambda 呼叫、沒有 `job_result_ignored`。
  - 搜尋 `apps/backend/src`，沒有 `JobServiceOperation.GET`、`_GET_ERRORS`、`def _get(`。
  - 搜尋 `apps/backend/tests`：`"op": "get"` 只出現在刻意測 `bad_request` 的清單裡。
  - 搜尋 `apps/backend/CLAUDE.md`、三份 README 與 `contracts/job/README.md`：不再說任務服務有九個操作（中文常寫成「九個」「共九個」「上面九個之一」，英文是「nine operations」），也不再把 `get` 列成內部 API 的操作（包括「get／get_packageable 讀取」這種寫法）。歷史描述（例如 `split-job-service` 當時提供了 `get`）可以留，但要用過去式寫明已經移除。
  - Go 的測試（`apps/backend-go` 的 `go test ./...`）不受影響，照常通過。
- **範圍內**：
  - **程式**：`jobs/api.py`、`data_models.py`；`jobs/__init__.py`、`jobs/client.py`、`job_service_app.py`、`router.py` 只改 docstring 或註解裡的操作清單、範例與說明。
  - **測試**：上一節列出的測試檔。
  - **spec 與文件**：兩份 delta spec、`apps/backend/CLAUDE.md`、三份 README、`contracts/job/README.md`。
  - **版號**：`pyproject.toml` 與 `uv.lock`。
- **範圍外**：
  - `jobs.service` 的任何程式。
  - #186 的兩段過渡分支。
  - `infra/README.md` 的歷史描述。
  - Go、Web、平台模板與參數檔。

## Risks / Trade-offs

- [有沒有找到的呼叫者仍在送 `get`] → #185 已在 `apps/backend/src`、`apps/backend-go`、`apps/web/src` 搜尋過；呼叫內部 API 要有 `lambda:InvokeFunction` 權限，模板裡能呼叫任務服務的只有打包服務、照片函式（`infra/photo-resources.yaml` 的 `LambdaJobServiceInvoke`）與 Go（`infra/ai-parser.yaml` 的 `InvokeJobService`）三個角色，三者的程式都在搜尋範圍內；API Gateway 也能呼叫它，但只送帶 `requestContext.http` 的 HTTP 事件，不會被當成內部請求。所以不會有 repo 之外的呼叫者。萬一真的有，對方會拿到 `bad_request`，revert 這個 change 再 bump patch 就能回復。
- [上線後無法從日誌確認沒有漏掉的呼叫者] → 任務服務只對 `complete`、`fail` 印 `job_result_ignored`，有人送 `get` 拿到 `bad_request` 時不會留下日誌，所以 3.1 的「日誌沒有錯誤」證明不了這一點。這件事靠上一項的 IAM 論證保證，不靠上線後確認。帳戶管理員也能直接呼叫函式，但那是手動操作，不是程式的呼叫者。
- [刪除 `get` 的範例列後，內部 API 的範例看起來少了逾期收斂成功的例子] → 收斂由「Return a job from the job service」以外的需求涵蓋：`get_packageable` 的逾期收斂在「Error codes」表的 `not_ready`（`status: "failed"`）那一列，狀態查詢的收斂在「Answer the job status route for each stored job」。
- [測試改用 `get_packageable` 後，有些測試的意圖變得不那麼直覺] → 每個改動的測試同步更新 docstring，寫明它測的是入口或替身的行為，和用哪個操作無關。

## Migration Plan

1. 合併到 `main` 後，Backend CD 以 `backend-v3.0.4` 部署三支 Python 函式的新映像；模板與參數檔不變，所以變更清單只有三支函式的映像。
2. **部署後確認**：在正式 Web 送出一篇文章，等到完成後打包全部照片下載。這條流程會用到任務服務的 `GET /api/jobs/{job_id}`（直接呼叫 `jobs.service.get`），以及打包服務經任務服務呼叫的 `get_packageable`。
3. **回復**：revert 這個 PR，再把後端版號改成比最新的 `backend-v*` tag 更新的 patch（3.0.4 之後沒有別的版本時是 3.0.5，在 `apps/backend` 執行 `uv version 3.0.5`；revert 之後檔案裡是 3.0.3，不要用 `uv version --bump patch`），細節見 `infra/README.md` 的「標準回復」。回復不影響任何呼叫者。
