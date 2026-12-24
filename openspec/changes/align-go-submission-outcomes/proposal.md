## Problem

Go 後端（AI 解析）的提交入口與紀錄有幾處結果不對或查不到原因（#197、#209）：

1. **重送可能把正在排隊的 AI 任務改成失敗**：派送結果不明之後以同一把 key 重送，而重送的派送剛好被確定拒絕時，任務會被標成失敗，但先前那次派送可能已經送達。一般任務已在 2026-12-19 改成維持處理中，AI 任務還沒有。
2. **衝突的說明會變成「忙碌」**：任務服務之後回報新的衝突欄位時，Go 會回可重試的 503，Web 自動重試幾次都不會成功，使用者看不到「請重新送出一次」。
3. **有一種 400 沒有錯誤代碼**：Lambda 收到讀不成 API Gateway 格式的事件時，回的 400 沒有代碼也沒有紀錄，和規格「每個 400 都帶代碼」不符。
4. **紀錄缺少或寫錯原因**：
   - 看不到任務服務要提交入口做的下一步。
   - 結果太大而照規則改送失敗說明時，記成錯誤。
   - 任務保存的網址不對時，只看得到任務失敗，沒有原因。
5. **規格和現況不一致**：
   - 規格說標成 `isBase64Encoded` 的本文一律拒絕，實際上不查看這個標記。
   - 規格允許共用案例檔放表格以外的案例，實際上由產生器依表格產生。
   - AI 提交的網址範例少了 `%zz`。

## Root Cause

- 派送失敗的處理不分第一次提交與重送。
- 客戶端把不認得的衝突欄位當成「回應形狀不對」。
- 入口在交給提交流程之前就回應，沒有經過錯誤代碼的共用函式。
- 呼叫紀錄只看成功或失敗，不分失敗的種類。

## Proposed Solution

- 重送的派送被確定拒絕時回 503，任務維持處理中，不呼叫 `reject_dispatch`；第一次提交照舊回 500 並標成失敗。
- 不認得的衝突欄位回 409 與「這次送出與先前的請求衝突，請重新送出一次。」。
- 新增錯誤代碼 2042（`EVENT_UNREADABLE`），並寫一筆 `submit_rejected`。Python 的代碼表同步加上，它不會產生這個代碼。
- `job_service_call` 成功時帶 `next`；結果太大改記成警告；任務網址不對時寫一筆 `article_url_invalid`。
- 規格改成和現況一致，並補上 `%zz` 的範例。一般任務提交的規格寫明：不認得的衝突欄位照舊回 503，和 Go 不同；程式不變。
- 整理程式，行為不變：常數名稱不再縮寫並補上完整的型別前綴、逾時代碼自己列出、只剩暫存用途的型別移到測試、函式搬到使用它的檔案、解析器無法使用的紀錄文字改成符合寫入的時機。

**版號**：Go patch（`1.1.0` → `1.1.1`），後端 patch（只因為代碼表多一筆）。實際的版號以開 PR 時 `main` 的版號與 tag 為準。

## Success Criteria

- Go、Python 與 Web 的單元測試都通過；改變行為的新測試在修改程式之前失敗、之後通過。
- 產生器以 `--check` 比對共用案例檔，結果一致。
- `spectra validate` 通過。
- 部署後提交一篇 AI 文章能完成，`job_service_call` 的 `create` 與 `confirm_dispatch` 帶 `next`。

## Impact

- Affected specs: backend-ai-photo-parser, photo-jobs, backend-api-routes, backend-job-service
- Affected code:
  - Modified: apps/backend-go/main.go, apps/backend-go/http.go, apps/backend-go/submission.go, apps/backend-go/dispatch.go, apps/backend-go/worker.go, apps/backend-go/observability.go, apps/backend-go/job_service_client.go, apps/backend-go/secret.go, apps/backend-go/submission_error_codes.go, apps/backend-go/helpers_test.go, apps/backend-go/main_test.go, apps/backend-go/http_test.go, apps/backend-go/submission_test.go, apps/backend-go/dispatch_test.go, apps/backend-go/job_service_client_test.go, apps/backend-go/worker_claim_test.go, apps/backend-go/infra_contract_test.go, apps/backend-go/README.md, apps/backend-go/CLAUDE.md, apps/backend-go/VERSION, apps/backend/src/submission_request_errors.py, apps/backend/tests/test_regular_job_submission.py, apps/backend/pyproject.toml, apps/backend/uv.lock, contracts/job/submission_request_errors.json, contracts/job/README.md, infra/ai-parser.yaml, infra/README.md
  - New: none
  - Removed: none
- 部署：Backend CD 與 Backend Go CD。兩邊沒有先後限制：Python 不會產生 2042，Go 也不依賴 Python 的代碼表。CloudFormation 模板只改一處註解，Web 不變。
- 關聯 issue：#197、#209。
