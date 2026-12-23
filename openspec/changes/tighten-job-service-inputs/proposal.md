## Problem

任務服務與它的 Python 客戶端在幾個邊界情況檢查得不夠嚴，或紀錄寫錯（#197）：

1. **寫入操作接受任何任務 ID**：`create` 只收小寫 UUID，其他寫入操作只要求非空字串。任務 ID 會放進 S3 的路徑，格式不對的請求會多讀一次 S3，而不是直接拒絕。
2. **紀錄可以變得很長**：被拒絕的 `complete`／`fail` 會把事件裡的任務 ID 原樣印出來，不管它有多長。
3. **真正的錯誤可能被蓋掉**：`complete`／`fail` 以錯誤結束前會先印一行紀錄。印紀錄自己出錯時，往外拋的是印紀錄的錯誤，看不到原本的原因（例如 S3 的權限不足）。
4. **認領回來的期限沒有檢查**：回應少了 `expires_at` 時，紀錄寫成功，擷取 worker 之後才以看不出原因的錯誤結束，任務停在處理中直到期限。
5. **紀錄看起來像 AWS 拒絕了呼叫**：Lambda 以 202 以外的狀態碼回應非同步呼叫時，紀錄仍寫 `error_http_status`，但這個欄位代表 AWS 錯誤帶的狀態碼。

程式裡另有幾處同名或重複的定義容易誤用，規格的兩張範例表也缺少已經有的行為。

## Root Cause

- 任務 ID 的格式只在 `create` 檢查，紀錄直接使用事件裡的值。
- 印紀錄的那一段沒有和「重新拋出原本的例外」分開處理。
- 客戶端只檢查回應有沒有 `job` 物件，沒有檢查 worker 需要的欄位。
- 非 202 的失敗和 AWS 錯誤共用同一個欄位。

## Proposed Solution

- 寫入操作的任務 ID 都要是小寫 UUID；`get_packageable` 不改，因為它的任務 ID 來自使用者，格式不對時應該照舊回「任務不存在」。
- 兩種紀錄的任務 ID 最多寫前 64 個字元。
- 印紀錄失敗時忽略，往外拋原本的例外。
- `claim` 的成功回應沒有整數的 `expires_at` 時，算成回應格式不對，worker 照既有的規則再認領一次。
- 非 202 的失敗不帶 `error_http_status`，和 Go 相同。
- 整理程式，行為不變：兩個同名的 `_Answer` 與意思和 Go 不同的 `JobServiceRuleError` 改名、三種例外的 `parser` 集中到一個基底、`request_too_large` 移出呼叫失敗的分類、呼叫函式檢查逾時參數、三個例外欄位各自加註解。
- 規格的「派送結果」與「任務狀態」範例表補上已經有的三種情況。

使用者看得到的行為不變。

**版號**：後端 patch（`3.2.0` → `3.2.1`），和 change `recover-package-claims-and-settlements`、`clean-up-extraction-edge-cases` 在同一個 PR，只升一次。

## Success Criteria

- 後端全部單元測試通過；五項行為的新測試在修改程式之前失敗、之後通過。
- `contracts/job/operations.json` 不必修改，Python 與 Go 的共用範例測試都通過。
- `spectra validate` 通過。
- 部署後提交一篇一般文章與一篇 AI 文章都能完成，任務服務的日誌沒有 `reason` 是 `bad_request` 的 `job_result_ignored`；這兩篇文章提交期間，照片函式與 Go 函式的日誌沒有 `outcome` 是 `bad_request` 的 `job_service_call`（`create`、`claim` 這類操作的錯誤代號記在呼叫的那一邊）。

## Impact

- Affected specs: backend-job-service
- Affected code:
  - Modified: apps/backend/src/jobs/api.py, apps/backend/src/jobs/client.py, apps/backend/src/jobs/errors.py, apps/backend/src/jobs/submission.py, apps/backend/src/workers.py, apps/backend/src/data_models.py, apps/backend/src/extraction/naver.py, apps/backend/tests/test_job_service_writes.py, apps/backend/tests/test_job_service_client_calls.py, apps/backend/tests/test_workers.py, apps/backend/tests/test_resource_routes.py, apps/backend/tests/test_regular_job_submission.py, apps/backend/tests/test_browser_cleanup.py, apps/backend/tests/test_extraction_deadline.py, apps/backend/tests/test_extraction_flow.py, apps/backend/tests/test_regular_job_expiry.py, apps/backend/tests/test_identifier_comments.py, apps/backend/README.md, apps/backend/docs/README_en-US.md, apps/backend/pyproject.toml, apps/backend/uv.lock
  - New: none
  - Removed: none
- 部署：Backend CD（`backend-v3.2.1`）。CloudFormation 模板、Go 與 Web 不變。Go 送出的任務 ID 本來就是小寫 UUID，兩邊的部署順序沒有限制。
- 關聯 issue：#197。
