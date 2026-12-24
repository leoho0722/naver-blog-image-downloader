## 1. 任務服務的內部請求

- [x] 1.1 修改既有需求「The job service answers internal requests」的任務 ID 檢查，依設計「在分派操作之前檢查寫入操作的任務 ID」：
  - 寫入操作的任務 ID 不是小寫 UUID 時回 `bad_request`，不讀寫 S3；`get_packageable` 照舊只要求非空字串。
  - 測試涵蓋「Unrecognized requests」的每一列。原本用 `j1` 的列換成小寫 UUID，才會繼續驗到它們要驗的欄位；`j1` 另外各有一列。
  - 其他測試檔裡用非 UUID 任務 ID 呼叫寫入操作的常數換成小寫 UUID。
  - 測試說明裡寫死的列數（全表、印一行的、不印的）跟著範例表更新。
  - `jobs/api.py` 各函式說明裡 `job_id` 的前提一起改：`_answer`、`_create`、`_record_dispatch`、`_claim`、`_complete`、`_fail`、`_save_extraction_log` 與 `_is_lowercase_uuid`。`_get_packageable` 仍是「非空字串」，`_is_non_empty_string` 與模組說明的無法辨識條件把它和寫入操作分開寫。
  - 驗證：新的列在修改之前失敗、之後通過；`test_job_service_writes`、`test_extraction_flow`、`test_extraction_deadline`、`test_browser_cleanup`、`test_regular_job_expiry` 通過。
- [x] 1.2 [after: 1.1] 需求「The job service records the dispatch outcome」、「The job service lets one worker claim a job」與「The job service stores the extraction log」跟著要求小寫 UUID，並補上「Dispatch outcomes」的新一列：
  - `failed` 而且已被認領的任務收到 `reject_dispatch` 時維持不變，列進範例表的測試（行為已經有，只是範例表沒有）。原本放在補充案例的那一筆移進範例表的清單，相關說明與列數一起改。
  - 模組說明的請求格式一起改成小寫 UUID。
  - 驗證：`test_job_service_writes` 通過；把「受理欄位優先」暫時拿掉時，新的一列失敗。
- [x] 1.3 [after: 1.2] 修改既有需求「The job service stores claimed results」的紀錄，依設計「紀錄的任務 ID 最多 64 個字元」與「印紀錄失敗時往外拋原本的例外」：
  - 測試涵蓋「紀錄裡過長的任務 ID 只留前 64 個字元」的每一列，以及「印紀錄失敗時仍拋出原本的例外」的 `complete` 與 `fail`。
  - 驗證：新測試在修改之前失敗、之後通過。
- [x] 1.4 [after: 1.3] 整理紀錄用的資料，行為不變，依設計「三種例外的 parser 由共同的基底保存」：
  - 回應缺少 `status` 的 `not_processing` 也印得出紀錄（`status` 是 `null`），不會蓋掉回答；測試經由 `handle_request` 執行。
  - `jobs/api.py` 的 `_Answer` 改名 `_RequestAnswer`；`jobs/errors.py` 開頭寫成九個例外，另有一個不直接拋出的共同基底，所以兩份 README 的個數不必改。
  - 驗證：既有的 `job_result_ignored` 測試不修改就通過，全部後端測試通過。
- [x] 1.5 [after: 1.4] 需求「The job service answers the job status route」的範例表補上 `expires_at` 是布林值與字串的兩列；程式行為不變，只補測試，測試說明的列數一起改：
  - 驗證：`test_resource_routes` 通過；把整數檢查暫時改成接受布林值時，新的一列失敗。

## 2. Python 客戶端與呼叫函式

- [x] 2.1 [after: 1.5] 修改既有需求「Python callers log every job service call」的認領回應，依設計「客戶端只檢查 claim 的 expires_at」：
  - 測試涵蓋「Call outcomes」新的兩列，另外包含 `null`、字串與小數；`get_packageable` 收到沒有 `expires_at` 的已完成任務時照常成功。測試說明的列數一起改（2.2 加列時也要）。
  - 驗證：新測試在修改之前失敗、之後通過；`test_job_service_client_calls` 通過。
- [x] 2.2 [after: 2.1] 同一條需求的非 202 回應，依設計「非 202 的失敗不帶狀態碼欄位」：
  - `job_service_call` 與提交入口的 `dispatch_failure` 都沒有 `error_http_status`。
  - `ServiceCallFailure` 的三個欄位各自有註解，docstring 裡重複的 `Attributes:` 拿掉；`tests/test_identifier_comments.py` 開頭說它是例外的那一句一起刪掉。
  - 驗證：新測試在修改之前失敗、之後通過；`test_workers`、`test_regular_job_submission` 通過。
- [x] 2.3 [after: 2.2] 整理客戶端與呼叫函式，紀錄的內容不變，依設計「改名只改會誤用的兩處」：
  - `jobs/client.py` 的 `_Answer` 改名 `_InterpretedAnswer`，`JobServiceRuleError` 改名 `UnmappedJobServiceRuleError`；`outcome` 一律取列舉的值；`request_too_large` 移出 `CallFailureKind`，這個列舉與測試的說明改成八種，並寫明 Go 的分類另外有它。`apps/backend/README.md` 與 `apps/backend/docs/README_en-US.md` 把它當成呼叫失敗分類的例子，改成另外列出：請求太大、沒有送出時的 `request_too_large`。
  - `invoke_sync` 與 `invoke_async_by_name` 的逾時秒數與次數不是不小於 1 的整數時，在建立連線之前拋出 `ValueError`；測試包含 0、負數、布林值、小數、字串與 `None`。
  - 驗證：`test_workers`、`test_job_service_client_calls` 通過。

## 3. 整體驗證

- [x] 3.1 [after: 2.3] 驗證整個 change：
  - Dev Container 內後端全部單元測試、`ruff check` 與 `ruff format --check` 通過；`apps/backend-go` 的共用範例測試通過；`spectra validate` 通過。
  - 後端版號是 3.2.1，`uv.lock` 一致。同一個 PR 只升一次，由 change `recover-package-claims-and-settlements` 的任務 5.2 執行。
  - `git diff` 確認 `contracts/job/operations.json` 沒有修改。
  - 結果（2026-12-24）：後端 986 個測試通過（略過 1 個只在真實 Chromium 執行的測試）、ruff 沒有問題；`apps/backend-go` 與 `infra/contract` 全部通過；`uv lock --check` 與 `spectra validate` 通過；`contracts/` 沒有修改。新測試放到修改前的程式執行，任務服務有 59 個失敗與 3 個錯誤，客戶端有 25 個失敗與 2 個錯誤，都是預期的列。逐條拿掉新的檢查共 23 種，每一種都有測試失敗。

## 封存時的提醒（不是這次 apply 的任務）

- 封存會以這次的清單覆蓋被修改需求的 `@trace`：提交之前和 `main` 原本的清單取聯集，去掉已經不存在的路徑。
- 封存會拿掉主 spec 檔尾的換行：最後一次封存之後，替 `openspec/specs/*/spec.md` 缺檔尾換行的各補一個。
