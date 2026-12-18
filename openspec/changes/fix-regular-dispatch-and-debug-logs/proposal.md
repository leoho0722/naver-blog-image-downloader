## Problem

04（`backend-v3.0.0`，2026-12-18 部署）讓照片函式把 `POST /api/photos` 原樣轉給任務服務之後，任務服務的一般任務提交路由開始有真正的流量。原本規劃要在 04 之前修好的三件事沒有修，現在都會在正式環境發生：

1. **重送時把會完成的任務改成失敗**（#81 issuecomment-7812593545）：使用者第一次提交時，派送擷取 worker 已經成功（Lambda 回 202），只是回應在網路上遺失；Web 以同一把 `Idempotency-Key` 重送，第二次派送剛好被 Lambda 確定拒絕（HTTP 400、403、404、413，例如兩次請求之間權限或函式正在變更）。任務服務就呼叫 `reject_dispatch`，把仍在處理中、worker 已經排進佇列的任務改成 `failed`。排隊中的 worker 認領時得到 `not_processing` 而結束，使用者看到 500「服務暫時無法開始處理這篇文章，請稍後再重新提交。」，但這篇原本會完成。
2. **派送被拒絕的原因可能從日誌消失**（#81 issuecomment-7814152359）：第一次提交的派送被確定拒絕（例如照片函式名稱設錯，Lambda 回 404）之後，`reject_dispatch` 讀寫 S3 時遇到 `SlowDown` 或 `AccessDenied`，例外直接往外拋，這次呼叫以函式錯誤結束。日誌只剩 S3 的錯誤堆疊，沒有 `dispatch_failure`，看不到真正被拒絕的原因（例如 `error_code: ResourceNotFoundException`），違反 spec「每次沒確認的派送都印一行 `dispatch_failure`」。
3. **`DEBUG_MODE` 的輸出記下整個請求**（#143）：正式環境三支 Python 函式的 `DEBUG_MODE` 都開啟（`infra/photo-resources.yaml`），所以 `helper.debug_print` 會印到 CloudWatch：
   - 照片函式入口印 `Event: {event}`：04 之後它收到的 `POST /api/photos` 事件就是使用者的整個請求，包括送來的文章網址、`requestContext.accountId`（AWS 帳號 ID）與 `x-forwarded-for`（使用者 IP）。
   - `request_body.read_request_body` 印 `Raw Event: {event}` 與 `Parsed Request Body: {body}`：任務服務的 `POST /api/photos` 與打包服務的 `POST /api/packages` 都經過它，兩支函式的日誌群組也記下整個事件。
   - 擷取 worker 印 `正在訪問: {blog_url}`，這行也收進經任務服務保存到 S3 的擷取 log。

## Root Cause

1. 一般任務刻意不呼叫 `confirm_dispatch`（02 的決策，見 design），所以在被 worker 認領之前都算沒有受理，同一把 key 重送時 `create` 回 `created: false`、`next: dispatch` 再派送一次。`apps/backend/src/jobs/submission.py` 的 `_dispatch_job` 卻把這次重送的確定拒絕，當成「這個任務從來沒有派送成功」，呼叫 `reject_dispatch`。重送時，一次確定拒絕不能證明先前的派送也沒有送達。
2. `dispatch_failure` 由路由層（`apps/backend/src/routes/jobs.py` 的 `_submission_response`）在拿到 `submit_regular_job` 的結果之後才印；`reject_dispatch` 拋出例外時根本拿不到結果。Go 的做法是先印紀錄、再呼叫 `RejectDispatch`（`apps/backend-go/submission.go`）。
3. 三處 `debug_print` 直接把整個事件、請求本文或網址轉成文字印出，沒有限定要記哪些欄位。`DEBUG_MODE` 是為了擷取除錯而開，卻讓這些行連帶記下請求內容。

## Proposed Solution

1. **重送時的確定拒絕改成結果不明**：`_dispatch_job` 知道這次派送是不是重送（`create` 回的 `created`）。`created: false` 時被確定拒絕，比照結果不明處理：不呼叫 `reject_dispatch`、任務維持 `processing`、回 503「服務暫時忙碌，請稍後再試一次。」、不印 `submit_rejected`；`dispatch_failure` 照實記 `failure_kind: "rejected"` 與 AWS 的錯誤代碼。第一次提交（`created: true`）沒有先前的派送，確定拒絕仍呼叫 `reject_dispatch` 並回 500。這樣 `reject_dispatch` 只在「確定沒有任何一次派送送達」時才會把任務標成失敗，根因消失。先前的派送若其實也沒有送達，任務到期限（480 秒）由狀態查詢收斂成逾時失敗。
2. **`dispatch_failure` 在派送失敗當下印**：移到 `jobs/submission.py`，派送沒有被確認時立刻印，排在呼叫 `reject_dispatch` 之前；事件名稱、欄位與值都不變，路由層不再印它。`reject_dispatch` 之後再拋出任何例外，這一行都已經在日誌裡。
3. **`DEBUG_MODE` 的輸出只記必要欄位**：照片函式入口改記事件摘要（worker 事件的 `_worker_type` 與 `job_id`，或 API Gateway 事件的 HTTP 方法與路徑）；`read_request_body` 不再印事件與本文；擷取 worker 開啟文章頁面時不記網址（任務文件本身就保存網址）。三支函式在 `DEBUG_MODE` 下印出或收進 log 的內容都不再含請求本文、標頭、`requestContext` 與使用者送來的網址。

## Success Criteria

- `apps/backend/tests/test_regular_job_submission.py`：已存在、處理中、未認領的一般任務以同一把 key 重送，派送回 `AccessDeniedException`（HTTP 403）時，回應是 HTTP 503 忙碌訊息、任務仍是 `processing`、沒有呼叫 `reject_dispatch`、剛好一行 `dispatch_failure`（`failure_kind: "rejected"`）、沒有 `submit_rejected`；第一次提交被確定拒絕時仍是 HTTP 500 與 `failed`。
- 同一個測試檔：第一次提交派送回 403、`reject_dispatch` 讀寫 S3 遇到 `AccessDenied` 時，這次呼叫以函式錯誤結束，標準輸出剛好一行 `dispatch_failure`（`error_code: "AccessDeniedException"`、`error_http_status: 403`）。
- 新的測試：`DEBUG_MODE` 開啟，經照片函式送一次 `POST /api/photos`（轉送到任務服務）、經打包服務送一次 `POST /api/packages`、跑一次擷取 worker，標準輸出與保存的 log 都不含事件帶的帳號 ID `123456789012`、`x-forwarded-for` 的 `203.0.113.7`、請求本文裡的標記與任務的文章網址。
- devcontainer 內 `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests`、`ruff check`、`ruff format --check` 全部通過。
- 測試環境與正式環境部署後，以 `naver-readonly` 查三支函式的日誌群組，部署後的 `[DEBUG]` 行不含帳號 ID、`x-forwarded-for` 的 IP、請求本文與文章網址；正式 Web 送一篇一般任務仍完成。

## Impact

- Affected specs: `backend-job-service`、`backend-api-routes`、`backend-photo-extraction`
- Affected code:
  - Modified:
    - `apps/backend/src/jobs/submission.py`
    - `apps/backend/src/routes/jobs.py`
    - `apps/backend/src/app.py`
    - `apps/backend/src/request_body.py`
    - `apps/backend/src/extraction/naver.py`
    - `apps/backend/tests/test_regular_job_submission.py`
    - `apps/backend/tests/test_invocation_log_scope.py`
    - `apps/backend/tests/test_extraction_deadline.py`
    - `apps/backend/tests/test_browser_cleanup.py`
    - `apps/backend/tests/test_extraction_flow.py`
    - `apps/backend/pyproject.toml`
    - `apps/backend/uv.lock`
    - `apps/backend/CLAUDE.md`
    - `apps/backend/README.md`
    - `apps/backend/docs/README_zh-TW.md`
    - `apps/backend/docs/README_en-US.md`
  - New:
    - `apps/backend/tests/test_debug_output_scope.py`
  - Removed: 無
- 版號：Python patch（`3.0.0` → `3.0.1`）。模板、參數檔、平台與 Web 都不改。
- Closes #143；Refs #81（#81 是追蹤用的 issue，不關閉）。
