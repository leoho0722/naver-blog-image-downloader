## Summary

移除任務服務內部 API 的 `get` 操作：它從 change `split-job-service` 做出來到現在，一直沒有任何呼叫者。`GET /api/jobs/{job_id}` 的狀態查詢在任務服務自己的行程裡直接呼叫 `jobs.service.get`，不經過這個操作，所以保留 `jobs.service.get`，對外行為不變。

## Motivation

- **當初保留的理由已經不存在**：change `split-job-service`（2026-12-15）在還沒有呼叫者時先做出 `get`，理由是先把讀取的錯誤代號固定下來，讓 #69 的狀態查詢與 #70 的 Go 直接使用。#69（change 01～06，最後一步是 PR #184，`backend-v3.0.2`）與 #70 都已完成，結果兩邊都沒有用它：
  - **狀態查詢**：`routes/jobs.py` 的 `_job_status_response` 在任務服務自己的行程裡直接呼叫 `jobs.service.get`，不經內部 API。
  - **Go**：只用 `create`、`confirm_dispatch`、`reject_dispatch`、`claim`、`complete`、`fail` 六個操作，連 `get` 的常數都沒有定義。
- **已經搜尋確認**：change `06-retire-photo-function-routes` 的決策「記錄 get 操作的呼叫者」要求在 #69 與 #70 完成後找出呼叫者、沒有就開 issue 移除。2026-12-19 在 `main`（`27f7e0d`）搜尋 `apps/backend/src`、`apps/backend-go`、`apps/web/src`，沒有任何程式送出 `"op": "get"`，所以開了 #185。
- **留著的成本**：
  - **規則與說明**：`jobs/api.py` 的 `_get` 與 `_GET_ERRORS`、`data_models.JobServiceOperation.GET`，以及 spec 與 `apps/backend/CLAUDE.md` 裡「九個操作」的寫法，都在描述一個沒人呼叫的介面。
  - **讀程式的人看不出它沒用到**：`unavailable` 的說明寫「讀取類只有 `get` 會回」，看文件會以為有某個呼叫端在處理這個代號。
  - **測試**：`apps/backend/tests` 有 8 個測試檔送出 `get`（2026-12-19 實際搜尋），大多只是拿它當「一般的內部請求」範例，以後改內部 API 時都要跟著維護。

## Proposed Solution

- **程式**：移除 `jobs/api.py` 的 `get` 分支、`_get` 與 `_GET_ERRORS`，以及 `data_models.JobServiceOperation.GET`。之後送 `{"op": "get", ...}` 會和其他不認得的操作一樣回 `bad_request`，不讀寫 S3。`jobs.service.get` 保留不動。
- **spec**：
  - `backend-job-service` 的「The job service answers internal requests」改成只描述 `get_packageable` 與寫入操作：操作清單拿掉 `get`；範例表裡 `get` 的成功與錯誤列都刪除，這些列在「The job service answers the job status route」與其他 spec 已有對應的 HTTP 情境；「Unrecognized requests」把用 `get` 的三列改成 `get_packageable`，另外加一列 `{"op": "get", "job_id": "j1"}`。
  - 「keeps collected log entries」與「stores claimed results」兩個需求裡以 `get` 描述的情境，改成 `get_packageable` 與 `GET /api/jobs/{job_id}`。
  - `backend-photo-extraction` 的「Regular jobs end at their deadline」拿掉 `get`。
- **測試**：
  - 拿 `get` 當一般內部請求的測試，改用 `get_packageable`。
  - 驗證 `get` 規則的測試，刪除或改成經 `GET /api/jobs/{job_id}`；刪除的那些，狀態查詢的路由測試已經涵蓋同樣的結果。
  - 新增一個測試：確認 `get` 回 `bad_request`。
- **文件**：
  - `apps/backend/CLAUDE.md`、三份 README（`apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md`）與 `contracts/job/README.md` 的操作清單與說明改成八個操作。
  - `infra/README.md` 裡的歷史描述照實保留，不改。
- **版號**：Python patch。移除沒有呼叫者的內部操作，對外行為不變；`backend-v3.0.3` 已發布，所以是 `3.0.3 → 3.0.4`。

## Alternatives Considered

- **保留 `get` 並寫下理由**：#185 列出這個選項。不採用：保留的理由（給 #69、#70 使用）已經沒有對象，之後要是真的需要從別的函式讀任務，再依當時的呼叫者設計操作比較準確；而且回復很簡單，revert 再 bump patch 就好。
- **保留 `get` 但標成已棄用**：沒有呼叫者需要過渡期，棄用只會多一段要維護的說明。

## Impact

- Affected specs:
  - `backend-job-service`
  - `backend-photo-extraction`
- Affected code:
  - Modified:
    - apps/backend/src/jobs/api.py
    - apps/backend/src/jobs/__init__.py
    - apps/backend/src/jobs/client.py
    - apps/backend/src/data_models.py
    - apps/backend/src/job_service_app.py
    - apps/backend/src/router.py
    - apps/backend/tests/test_job_service.py
    - apps/backend/tests/test_job_service_writes.py
    - apps/backend/tests/test_resource_routes.py
    - apps/backend/tests/test_http_helpers.py
    - apps/backend/tests/test_invocation_log_scope.py
    - apps/backend/tests/test_regular_job_submission.py
    - apps/backend/tests/test_job_service_client_calls.py
    - apps/backend/tests/test_flow_fakes_lambda.py
    - apps/backend/CLAUDE.md
    - apps/backend/README.md
    - apps/backend/docs/README_zh-TW.md
    - apps/backend/docs/README_en-US.md
    - apps/backend/pyproject.toml
    - apps/backend/uv.lock
    - contracts/job/README.md
  - New: 無
  - Removed: 無
