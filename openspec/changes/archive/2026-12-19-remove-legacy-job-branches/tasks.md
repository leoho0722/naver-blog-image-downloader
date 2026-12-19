## 1. 測試資料先帶 parser 與整數期限（程式還沒改，測試照樣全部通過）

- [x] 1.1 依設計「先讓測試任務帶 parser 與整數期限，再刪分支」，讓測試事先保存、之後會以 `parser: "regular"` 認領的一般任務都帶 `parser: "regular"`。刪除 `_stored_parser` 之後，這些測試才不會因為 `conflict` 失敗：
  - `apps/backend/tests/test_extraction_flow.py`：
    - `build_job_document` 預設加上 `"parser": "regular"`，`**overrides` 仍可換掉它。
    - 常數 `JOB_LIFETIME_SECONDS` 的註解與 `build_job_document` 的 docstring 改成描述帶 `parser` 的一般任務，不再寫「舊一般任務、沒有 parser 欄位」。
  - `apps/backend/tests/test_extraction_deadline.py`：`build_regular_job` 加上 `"parser": "regular"`，docstring 同步。
  - `apps/backend/tests/test_browser_cleanup.py`：`seed_processing_job` 保存的任務加上 `"parser": "regular"`。
  - `apps/backend/tests/test_regular_job_expiry.py`：
    - `build_regular_job` 多一個參數 `parser`，預設 `"regular"`，`None` 代表文件沒有這個欄位。
    - `StoppedRunExpiryTest` 認領的任務因此帶 `parser: "regular"`。
    - `STOPPED_RUN_*` 常數的註解拿掉「舊一般任務（沒有 parser 欄位，期限 300 秒）」。

  驗證：
  - 在 devcontainer 的 `apps/backend` 執行 `PYTHONPATH=src:tests uv run --no-sync python -m unittest test_extraction_flow test_extraction_deadline test_browser_cleanup test_regular_job_expiry`，全部通過。
  - agent 審閱 diff，確認只加了 `parser` 欄位、改了說明，斷言沒有變。

- [x] 1.2 同樣依設計「先讓測試任務帶 parser 與整數期限，再刪分支」，讓打包測試事先保存的一般任務帶 `parser: "regular"` 與整數 `expires_at`：
  - 期限是 `JOB_CREATED_AT + 480`（`1_700_000_380`），晚於兩個檔案的固定時鐘（`NOW`、`SUBMIT_TIME`、`WORKER_TIME`）。
  - 這樣刪除 `created_at` 退路之後，處理中的任務仍得到 409「照片擷取尚未完成，請稍後再試。」，不會變成資料格式錯誤。
  - 要改的函式：
    - `apps/backend/tests/test_packager_service.py` 的 `regular_job_document`：`seed_processing_regular_job` 用它保存處理中的一般任務。
    - `apps/backend/tests/test_packaging_flow.py` 的 `build_job_document`：`seed_job` 用它保存處理中的一般任務，例如預期 `REGULAR_PROCESSING_MESSAGE` 的那幾列。
    - 兩個函式的 docstring 都拿掉「沒有 parser 欄位」。

  驗證：
  - 在 devcontainer 執行 `PYTHONPATH=src:tests uv run --no-sync python -m unittest test_packager_service test_packaging_flow`，全部通過。
  - agent 審閱 diff，確認斷言沒有變。

## 2. 移除過渡分支（每一項做完，全部 Python 測試都通過）

- [x] 2.1 依設計「資料格式錯誤的訊息拿掉「AI」，兩種任務共用」，把兩句訊息改成不帶「AI」。對應 spec「The job service answers the job status route」與「The packaging service answers the package routes」的範例表：
  - 程式：
    - `apps/backend/src/routes/jobs.py`：`_AI_STATUS_MALFORMED_MESSAGE` 改名 `_STATUS_MALFORMED_MESSAGE`，值改成「任務資料格式錯誤，無法查詢狀態。」。
    - `apps/backend/src/packager/service.py`：`AI_PACKAGE_MALFORMED_MESSAGE` 改名 `PACKAGE_MALFORMED_MESSAGE`，值改成「任務資料格式錯誤，無法打包。」。`routes/packages.py` 與 `packager/worker.py` 改用新名稱。
  - 說明與 debug 訊息：「AI 欄位格式錯誤」「AI 任務的資料格式錯誤」改成「任務資料格式錯誤」，行為不變；debug 訊息 `任務 {job_id} 的 AI 欄位格式錯誤: {error}` 改成 `任務 {job_id} 的資料格式錯誤: {error}`。範圍：
    - `data_models.py`：`MALFORMED` 的說明。
    - `jobs/api.py`、`jobs/client.py`、`jobs/errors.py`（`MalformedJobError`）。
    - `routes/jobs.py`、`routes/packages.py`、`packager/service.py`、`packager/worker.py`。
    - `jobs/service.py` 不在這一項：它的說明由 2.3 一起改。
  - 測試：
    - `apps/backend/tests/test_resource_routes.py`：`AI_MALFORMED_MESSAGE` 與 `AI_PACKAGE_MALFORMED_MESSAGE` 改名（拿掉 `AI_`），值改成新句子，上方的註解同步。
    - `apps/backend/tests/test_ai_packaging.py`：`MALFORMED_MESSAGE` 的值改成新句子。
    - `apps/backend/tests/test_flow_fakes_lambda.py`：`JOB_SERVICE_ENTRY_KEYWORD` 是用 `jobs/api.py` 印的 debug 訊息認出任務服務自己那筆紀錄的關鍵字，值改成「資料格式錯誤」，上方註解同步；不改的話，debug 訊息換掉之後這個測試會失敗。
    - `apps/backend/tests/test_job_service.py`（模組 docstring 與錯誤訊息的註解）與 `apps/backend/tests/test_job_operation_contracts.py`（註解）：「AI 欄位格式錯誤」改成「任務資料格式錯誤」。

  驗證：
  - 在 devcontainer 執行 `PYTHONPATH=src:tests uv run --no-sync python -m unittest test_resource_routes test_ai_packaging test_packager_service test_flow_fakes_lambda test_job_service test_job_operation_contracts`，全部通過。
  - `grep -rn "AI 任務資料格式錯誤\|AI 欄位格式錯誤\|AI_PACKAGE_MALFORMED_MESSAGE\|_AI_STATUS_MALFORMED_MESSAGE" apps/backend/src apps/backend/tests` 只剩 `apps/backend/src/jobs/service.py` 的結果。

- [x] 2.2 [after: 1.1, 2.1] 依設計「沒有 parser 欄位的任務和任何請求都不符」與「共用範例刪除 claim_legacy_without_parser，不另加 conflict 範例」，讓保存的任務沒有 `parser` 欄位時，`create` 重送與 `claim` 都回 `conflict`（`field: "parser"`），任務不變。對應 spec「The job service creates and replays submitted jobs」與「The job service lets one worker claim a job」：
  - 程式：
    - `apps/backend/src/jobs/service.py`：刪除 `_stored_parser` 與 `_REGULAR_PARSER`。`create_submission` 的重送比對與 `claim` 的比對直接比較 `job.get("parser")`。`_stored_parser_or_none` 保留。
    - 同一個檔案的說明拿掉「沒有 parser 欄位當成 regular」：模組常數的註解，以及 `_stored_parser_or_none`、`create_submission`、`claim` 的 docstring。
    - `apps/backend/src/jobs/client.py`：`_REGULAR_PARSER` 的註解拿掉同一句。
  - 共用範例（三個檔案在同一個 commit 改）：
    - 刪除 `contracts/job/operations.json` 的 `claim_legacy_without_parser`。
    - `apps/backend-go/job_service_client_test.go`：`examplesNotSentByGoClient` 拿掉這個名稱，上方註解拿掉「也不會認領沒有 parser 欄位的舊一般任務」。清單裡的名稱不是範例時，`TestJobServiceClientMatchesSharedExamples` 會失敗，所以兩邊要一起改。
    - `contracts/job/README.md`：刪除描述這個範例的段落，略過清單從九個改成八個。
  - `apps/backend/tests/test_job_service_writes.py`：
    - 重送表：刪除 `job_without_a_parser_processing_before_its_deadline`、`job_without_a_parser_processing_exactly_at_its_deadline`、`job_without_a_parser_completed`、`job_without_a_parser_failed`。
    - 不符表：`job_without_a_parser_with_another_blog_url` 改成 spec「Conflicting submissions」新增的那一列（沒有 `parser` 欄位的任務以相同網址與 `parser: "regular"` 重送，`field` 是 `parser`，任務不變）。同表「沒有 `parser` 欄位、請求 `parser: "ai"`」那一列還沒有測試的話一併補上。
    - 認領：
      - `claim_a_job_without_a_parser_as_regular` 改成回 `conflict`（`field: "parser"`）、不寫入，對應 spec「Claims of regular jobs」的「no `parser` field」那一列。
      - `claim_a_job_without_a_parser_exactly_at_the_deadline` 改成回 `conflict`、不寫入，因為 `parser` 比對排在期限之前。
    - `RuleErrorParserTest`：`claim_a_failed_job_without_a_parser` 改成保存的任務帶 `parser: "regular"`，預期 `JobNotProcessingError` 的 `parser` 是 `"regular"`。「沒有 parser 欄位時 `parser` 是 `None`」仍由 `complete_a_finished_job_without_a_parser` 涵蓋。
    - 寫著「沒有 parser 欄位的舊任務當成 regular」的說明同步改：模組 docstring、表格上方的註解、各測試的 docstring，以及只剩上面用途的常數（例如 `LEGACY_REGULAR_JOB`）。
    - 不看 `parser` 的操作不變：`confirm_job_without_a_parser`、`complete_a_job_without_a_parser`、`failed_job_without_a_parser`、`save_for_a_job_without_a_parser_claimed_with_token_a`。
  - `apps/backend/tests/test_regular_job_submission.py`：`test_treat_a_stored_job_without_parser_as_regular` 改名，並改成驗證：
    - 沒有 `parser` 欄位的已保存任務被重送時回 409「這次送出與先前的請求衝突，請重新送出一次。」。
    - 印一行 `reason` 是 `key_bound_to_other_job` 的 `submit_rejected`。
    - 沒有派送，任務不變。

  驗證：
  - 在 devcontainer 的 `apps/backend` 執行 `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests`，全部通過。
  - 在 devcontainer 的 `apps/backend-go` 執行 `go test ./...`，通過。

- [x] 2.3 [after: 1.2, 2.2] 依設計「期限規則不分任務種類，缺整數 expires_at 一律是資料格式錯誤」，刪除 `created_at` 退路。對應 spec「Regular jobs end at their deadline」「The job status route reports the stored regular job」「The job service answers internal requests」「Packaging settles an expired regular job before checking it」：
  - 程式（`apps/backend/src/jobs/service.py`）：
    - 刪除 `REGULAR_JOB_LIFETIME_SECONDS`、`regular_job_deadline`、`is_ai_job_expired`。
    - `_ai_job_deadline` 改名 `_job_deadline`，例外訊息不帶「AI」。
    - `_is_expired` 改成：任務不是 `processing` 就回 `False`；是 `processing` 就以 `_job_deadline` 判斷，`expires_at` 缺少、不是整數或是布林值時拋出 `MalformedJobError`，不再依 `parser` 分流。
    - `SUBMISSION_LIFETIME_SECONDS` 的註解拿掉和 300 秒常數的比較，`get`、`get_packageable` 等 docstring 的「AI 欄位格式錯誤」改成「任務資料格式錯誤」。
    - `timeout_result` 不變，`elapsed_time` 仍用 `created_at` 計算。
  - 測試：
    - `apps/backend/tests/test_regular_job_expiry.py` 的 `DEADLINE_CASES` 照 spec「deadline outcomes」新表：
      - 三列沒有 `expires_at` 的處理中任務改成 HTTP 500 `{"error": "任務資料格式錯誤，無法查詢狀態。"}`，任務不變，沒有 S3 寫入。
      - 新增「已完成、沒有 `parser` 與 `expires_at`」那一列，回 200。
      - `DeadlineCase` 要能表達「回 500 但沒有收斂」的列。
    - 狀態查詢：spec「Report a processing regular job without an integer deadline」的四列，經 `GET /api/jobs/{job_id}` 都回 500 與新訊息，沒有 S3 寫入。
    - `get_packageable`：沒有 `expires_at` 的處理中一般任務回 `malformed`（`任務資料格式錯誤`、`retryable: false`），任務不變。測試加在 `apps/backend/tests/test_job_service.py` 的 `ERROR_CASES`，對應 spec「Error codes」的新列。
    - 範例表的新列：
      - `apps/backend/tests/test_resource_routes.py` 的狀態查詢案例：spec「Job status responses」新列。
      - 同一個檔案的打包路由案例：spec「Package route responses」新列，回 500「任務資料格式錯誤，無法打包。」，沒有建立打包。
    - 打包：spec「Packaging settles an expired regular job before checking it」的兩個新情境，寫在 `test_regular_job_expiry.py` 的打包測試：
      - 打包請求回 500，沒有打包文件、沒有派送、沒有 ZIP，任務不變。
      - 打包 worker 把處理中的打包標成 `failed`，錯誤是「任務資料格式錯誤，無法打包。」，沒有下載圖片，任務不變。

  驗證：
  - 在 devcontainer 執行 `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests`，全部通過。
  - `grep -rnE 'regular_job_deadline|REGULAR_JOB_LIFETIME_SECONDS|is_ai_job_expired|_ai_job_deadline|_stored_parser\(|AI 任務資料格式錯誤|AI 欄位格式錯誤' apps/backend/src apps/backend/tests` 沒有結果。

## 3. 文件

- [x] 3.1 [after: 2.3] 依 spec「The job service creates and replays submitted jobs」「The job service lets one worker claim a job」「Regular jobs end at their deadline」，把說明文件改成刪除分支之後的現況：
  - `apps/backend/CLAUDE.md`：
    - `jobs/api.py` 的 `create` 與 `claim` 說明：拿掉「沒有 `parser` 欄位當成 `"regular"`」，寫明現在回 `conflict`。
    - 錯誤代號表 `malformed` 那一列：「AI 任務資料格式錯誤」改成「任務資料格式錯誤」，寫明兩種任務都會。
    - 打包對照表與狀態查詢的訊息改成新句子。
    - `jobs/service.py` 段落：`REGULAR_JOB_LIFETIME_SECONDS`、`regular_job_deadline`、`_stored_parser`、「一般任務的期限」、`MalformedJobError` 的說明改成新規則。
    - 擷取 worker 的認領說明拿掉「沒有 `parser` 欄位的舊一般任務也當成 `"regular"`」。
    - change 03、04 的歷史描述與 `job_result_ignored` 的 `parser: null` 保留，但不再寫成現在仍會發生：補一句「後端 3.0.5 起不再接受沒有 `parser` 的任務」。
    - 共用範例的「九個」改成「八個」。
  - 三份 README（`apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md`）：打包錯誤回應的 500 說明改成新句子，英文版拿掉 "AI"，三份內容一致。
  - `apps/backend-go/CLAUDE.md`：略過清單的說明拿掉「或沒有 `parser` 欄位的舊任務」，「共九個」改成「共八個」。

  驗證：
  - `grep -rn "AI 任務資料格式錯誤\|當成 .regular\|REGULAR_JOB_LIFETIME_SECONDS\|regular_job_deadline\|_stored_parser\b\|九個範例\|共九個\|claim_legacy_without_parser" apps/backend apps/backend-go contracts` 沒有描述舊行為的結果（`infra/README.md` 的歷史演練紀錄不在範圍）。
  - agent 審閱三份 README 的對應段落一致。

## 4. 版號與完整驗證

- [x] 4.1 Python patch 版號 `3.0.4 → 3.0.5`：在 `apps/backend` 執行 `uv version --bump patch`，`pyproject.toml` 與 `uv.lock` 都記成 3.0.5。只改 `_test.go` 不屬於 Go 的部署內容，不 bump Go。

  驗證：在 devcontainer 執行 `PYTHONPATH=src:tests uv run --no-sync python -m unittest test_build_config_versions`，通過。

- [x] 4.2 [after: 3.1, 4.1] 在 devcontainer 跑完整驗證，結果記在這個任務下方：
  - `apps/backend`：`PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests` 全部通過；`uv run --no-sync ruff check .` 與 `uv run --no-sync ruff format --check .` 乾淨。
  - `apps/backend-go`：`go test ./...` 通過。
  - repo 根目錄：`spectra validate remove-legacy-job-branches` 通過。

  結果（2026-12-19，devcontainer）：
  - `unittest discover`：759 個測試全部通過（OK）。
  - `ruff check .`：All checks passed；`ruff format --check .`：74 files already formatted。
  - `go test -count=1 ./...`：ok。
  - `spectra validate remove-legacy-job-branches`：valid。

## 5. 上線與追蹤

- [x] 5.1 [after: 4.2] 開 PR 並審查，再依設計「合併前再確認一次刪除條件」確認刪除條件：
  - 開 PR：commit 用正體中文 Conventional Commits，開好後跑 `/code-review high`。
  - 合併前以 `--profile naver-readonly` 唯讀列出正式 bucket 的 `jobs/*/*_results.json`，逐份確認都有 `parser` 欄位。
  - 結果記在這個任務下方：份數、時間範圍與缺少 `parser` 的份數，不記內容。
  - 有缺少 `parser` 的文件就不合併，回報擁有者決定。

  結果：
  - PR：#191（commit `2bf5230`）。
  - 刪除條件（2026-12-19T11:34Z，`naver-readonly` 唯讀）：正式 bucket 的 `jobs/*/*_results.json` 共 8 份，最後修改時間 2026-12-18T14:38Z ~ 2026-12-19T09:54Z，缺少 `parser` 的 0 份。

- [x] 5.2 [after: 5.1] 合併與部署：
  - 擁有者同意後 squash 合併。
  - Backend CD 部署 `backend-v3.0.5` 成功後做正式確認：在正式網站送一篇一般任務，確認完成並能打包下載。
  - 以 `--profile naver-readonly` 查任務服務與打包服務在部署之後的日誌，沒有 `job_result_failed` 與未處理的錯誤。
  - 結果記在這個任務下方。

  上線紀錄（2026-12-19 UTC）：
  - **合併**：PR #191 的 CI 兩輪都全部通過；`/code-review high` 沒有找到重要問題。LKAIKit 兩輪都提出同一個 🟡（「沒有 `parser` 的任務以 `ai` 認領沒有測試」），查證是誤判：`CLAIM_CASES` 的 `claim_a_job_without_a_parser` 就是這個情況（`claim_event()` 預設送 `parser: "ai"`），兩次都附證據回覆並解決討論串；另兩個 🟢（測試輔助函式的命名、多餘的賦值）不擋合併，沒改。擁有者同意後 squash 合併成 `103f231`。
  - **部署**：Backend CD 成功並建立 `backend-v3.0.5`；三支函式在 11:47:55 到 11:48:42 換成同一個新映像，狀態都是 `Successful`（Go 與 Web 的 CD 因沒有升版號而略過）。
  - **正式確認**（Claude in Chrome，正式 Web）：
    - 一般任務 `440af425`，網址 `https://m.blog.naver.com/edament/224238392216`：任務服務冷啟動（Init Duration 2,834.22 ms），擷取 worker 11:51:59 認領、11:52:09 送出 `complete`（`queued`），頁面顯示 23 張照片。
    - 下載全部：打包完成，打包服務呼叫兩次 `get_packageable` 都是 `ok`（187 ms、92 ms）；下載的 ZIP 82,847,249 bytes（和 #185 的正式確認相同），有 23 個檔案，`unzip -t` 沒有錯誤。
    - 以 `naver-readonly` 查部署完成（11:48:42）之後的日誌：任務服務 38 筆、打包服務 17 筆、照片函式 91 筆，都沒有 `ERROR`、`Traceback`、`job_result_failed`、`job_result_ignored`、`AccessDenied`、`submit_rejected`、`MalformedJob` 與逾時。

- [x] 5.3 [after: 5.2] 更新 issue 與記憶：
  - 在 #186 留言說明完成的範圍與版號，並關閉 #186；Web 的兩個過時註解留到下一次 Web 發版，在留言裡註明。
  - 依 #186 所在的 issue 樹，比照 #60 的做法更新父 issue 的步驟表。
  - 更新記憶 `project_backend_service_split.md`。

  結果（2026-12-19 UTC）：
  - **#186**：已留言說明完成範圍、`backend-v3.0.5`、刪除條件與正式確認結果，並註明 Web 的兩個過時註解留到下一次 Web 發版（issuecomment-7866607191），之後關閉。
  - **步驟表**：#186 沒有設定父 issue（本文只寫 `Refs #69`），#75 的步驟表也沒有列 #186（和 #185 相同），不需要更新。
  - **記憶**：`project_backend_service_split.md` 已記上 #186 完成、PR #191 與 `backend-v3.0.5`。
