## 1. 實作

- [x] 1.1 在 `apps/backend/src/data_models.py` 新增 `PackagerOperation`（`REQUEST_PACKAGE = "request_package"`、`GET_PACKAGE = "get_package"`）與 `PackagerErrorCode`（`INVALID`、`NOT_FOUND`、`NOT_READY`、`MALFORMED`、`UNAVAILABLE`、`BAD_REQUEST`，值依序是 `invalid`、`not_found`、`not_ready`、`malformed`、`unavailable`、`bad_request`）。
  - 寫法比照 `JobServiceErrorCode`：class docstring 的 `Attributes` 逐一說明每個成員代表的情況，並註明哪個代號只有某個操作會回、`UNAVAILABLE` 是唯一可以重試的代號。
  - 模組 docstring 一併提到打包服務內部 API 的這兩個列舉。

  驗證：內容審查確認每個成員的值和 `packager/api.py` 現有的 `_OP_*`、`_CODE_*` 字串逐字相同；devcontainer 內 `uv run --no-sync ruff check .` 通過。
- [x] 1.2 [after: 1.1] 任務服務的操作列舉改用完整單字：`apps/backend/src/data_models.py` 的 `JobServiceOp` 改名為 `JobServiceOperation`，成員（`GET`、`GET_PACKAGEABLE`）與值不變。
  - `apps/backend/src/jobs/api.py` 與 `apps/backend/src/jobs/client.py` 的匯入、程式、docstring 與註解跟著改成新名稱。
  - 內部 API 事件的 JSON 欄位仍是 `"op"`。

  驗證：devcontainer 內執行 `PYTHONPATH=src uv run --no-sync python -m unittest test_job_service test_job_service_packaging test_architecture_boundaries`，全部通過；`grep -rnwE "JobServiceOp" apps/backend/src` 沒有輸出（用 `-w` 比對整個字，`JobServiceOperation` 不會被算進去）。
- [x] 1.3 [after: 1.1] 打包服務的內部 API（`apps/backend/src/packager/api.py`）改用兩個打包列舉，對外結果不變：
  - 移除 `_OP_*` 與 `_CODE_*` 常數，`_error` 的 `code` 參數型別改成 `PackagerErrorCode`。
  - `handle_request` 確認事件是物件之後，以 `PackagerOperation(event.get("op"))` 轉換，拋出 `ValueError` 就回 `bad_request`，再以 `match` 分派；`request_package` 的 `job_id`、`get_package` 的 `package_id` 不是非空字串時，同樣回 `bad_request`。
  - 移除「只用 == 比對、不拿它查表」那則註解，改成說明 `op` 可能是任何 JSON 值、轉換失敗一律回 `bad_request`。
  - `apps/backend/tests/test_packager_service.py` 的 `EXTRA_UNRECOGNIZED_EVENTS` 加上 `op` 是布林（`True`）與數字（`1`）的兩列。

  驗證：devcontainer 內執行 `PYTHONPATH=src uv run --no-sync python -m unittest test_packager_service test_job_service_packaging`，全部通過；`grep -n "_OP_\|_CODE_" src/packager/api.py` 沒有輸出。
- [x] 1.4 [after: 1.1] 照片函式這一側改用打包列舉，對外回應不變：
  - `apps/backend/src/packager/client.py` 移除 `_OP_*` 常數，兩個請求的 `op` 改用 `PackagerOperation` 的成員，模組 docstring 的匯入說明改成 `workers`、`data_models` 與標準函式庫。
  - `apps/backend/src/routes/photos.py` 的 `_PACKAGE_ERROR_STATUS_CODES` 鍵改成 `PackagerErrorCode` 的成員，狀態碼不變：`INVALID` 400、`NOT_FOUND` 404、`NOT_READY` 409、`MALFORMED` 500、`UNAVAILABLE` 503。
  - `apps/backend/tests/test_package_forwarding.py` 新增一個測試：除了 `BAD_REQUEST` 之外，每個 `PackagerErrorCode` 在 `_PACKAGE_ERROR_STATUS_CODES` 都有狀態碼，而且 `BAD_REQUEST` 不在表裡。

  驗證：devcontainer 內執行 `PYTHONPATH=src uv run --no-sync python -m unittest test_package_forwarding test_architecture_boundaries test_workers`，全部通過；`grep -n "_OP_" src/packager/client.py` 沒有輸出。
- [x] 1.5 [after: 1.2, 1.3, 1.4] 說明文件和程式一致：
  - `apps/backend/CLAUDE.md`：
    - 「共用基礎設施」的 `data_models` 那一行改成 `JobServiceOperation`，並補上 `PackagerOperation`（`request_package`、`get_package`）與 `PackagerErrorCode`（六個代號），說明打包服務、`packager/client.py` 與 `routes/photos.py` 共用同一份；
    - 「任務服務」一節的 `jobs/api.py` 說明改成新名稱；
    - 「打包服務」一節的 `packager/api.py` 說明提到操作名稱與錯誤代號來自兩個打包列舉；
    - `packager/client.py` 說明的匯入限制改成「只匯入 `workers`、`data_models` 與標準函式庫」。
  - `apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md`：專案結構樹中 `data_models.py` 那一行改成 `JobServiceOperation`，並補上 `PackagerOperation` 與 `PackagerErrorCode`；英文版用英文，三份說法一致。

  驗證：`grep -rnwE "JobServiceOp|PackagerOp" apps/backend/src apps/backend/CLAUDE.md apps/backend/README.md apps/backend/docs` 沒有輸出；`grep -n "PackagerOperation\|PackagerErrorCode" apps/backend/CLAUDE.md apps/backend/README.md apps/backend/docs/*.md` 列出上述位置；CLAUDE.md 沒有殘留「只匯入 `workers` 與標準函式庫」的說法；四份文件的 `\u` 跳脫字元數量和修改前相同。
- [x] 1.6 [after: 1.5] 在 `apps/backend` 執行 `uv version --bump patch`（2.2.3 → 2.2.4，同時更新 `uv.lock`），並在 devcontainer 內跑完整檢查：`uv sync --locked`、`PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests`、`uv run --no-sync ruff check .`、`uv run --no-sync ruff format --check .`，全部通過（含 `test_build_config_versions`）。

## 2. 合併與部署確認

- [x] 2.1 [after: 1.6] 開 PR 並以 `/code-review high` 審查，修正後合併；Backend CD 成功並建立 `backend-v2.2.4`。驗證：在本任務下記錄 PR 編號、合併 commit、Backend CD run 的結論與 tag。
  - 確認紀錄（2026-12-15，台北時間）：
    - PR #156（`bdf5b93`）：`/code-review high` 沒有發現問題；CI 除了 LKAIKit（額度不足，依擁有者指示以 code-review 為準）都通過。22:43:42 squash 合併（`d38f49c`）。
    - Backend CD run 49566746217：建置 22:44:55–22:46:29、部署正式環境 22:46:34–22:50:30、發版 22:50:36–22:52:15，結論 `success`，建立 `backend-v2.2.4`（指向 `d38f49c`，Release 22:52:11 發布）。
    - 以 `naver-readonly` 確認三支正式函式都在部署時段內換成同一個映像，`LastUpdateStatus` 都是 `Successful`：照片函式 22:49:35、打包服務 22:48:48、任務服務 22:48:02。
- [x] 2.2 [after: 2.1] 確認正式環境的打包行為不變：
  - 對正式 API 提交一篇一般任務並打包全部，結果是 202 → `completed`，ZIP 可以下載；
  - 再送一次 `indices` 格式錯誤的 `package`，回 400 與「照片選擇格式錯誤，請重新選擇照片後再試一次。」；
  - 以 `naver-readonly` 用 Logs Insights 查打包服務與任務服務的日誌群組，從部署開始到確認時，沒有 error、Traceback 或 `Task timed out`。

  驗證：在本任務下記錄各請求的狀態碼與回應，以及日誌查詢的結果。

  - 確認紀錄（2026-12-15，台北時間；文章 `agrippa0603/224502345639`；日誌以 `naver-readonly` 讀取）：
    - 一般任務提交 202（4.36 秒），22:53:29 查詢為 `completed`（4 張照片）；打包全部 202（3.77 秒），`package_status` 200 `completed`、4 個檔案、13,187,060 bytes；ZIP 可以下載，內容是 `_08`、`_09`、`_10`、`_11`，大小和 2.2.3 上線時的確認相同。
    - `indices` 是字串 `"0"` 的 `package`：400，`{"error": "照片選擇格式錯誤，請重新選擇照片後再試一次。"}`。另外確認 `not_found` 的兩種訊息：不存在的任務 404「任務不存在」，不存在的打包（`package_status`）404「打包任務不存在」。
    - Logs Insights（兩個日誌群組，22:46:34 到 22:58）：打包服務 7 次呼叫（最長 1,800 ms），任務服務 3 次（最長 98 ms）；以 `/(?i)(error|traceback|timed out)/` 篩選，掃描 33 筆、符合 0 筆。同一時段以 `/REPORT/` 篩選符合 10 筆，作為對照，確認這種查詢有效。前兩次錯誤查詢的掃描筆數顯示 0，不採用。`filter-log-events` 以 `ERROR`、`Error`、`error`、`Traceback`、`"Task timed out"`、`AccessDenied`、`worker_event_ignored` 逐一計數也都是 0。
    - 任務服務的 3 次呼叫是兩次 `get_packageable`（打包請求與打包 worker）加上任務不存在的那一次；`indices` 格式錯誤在呼叫任務服務之前就回傳。
