## 1. 看守測試（先寫，確認在現行程式上失敗）

- [x] 1.1 依 design「打包 log 改存到 packages/{package_id}/{package_id}_logs.json」與「打包 log 的欄位改叫 package_id」，更新三個測試檔對打包 log 的期望。對應 spec 的三條需求：「Package worker logs are stored under the package prefix」（原名「Package worker logs keep their current location」）、「Package worker reports why a job cannot be packaged」的 `gone-package` 情境、「The packaging service keeps collected log entries only for the current invocation」：
  - `apps/backend/tests/test_packaging_flow.py`：輔助函式 `package_log_key` 改成 `packages/{package_id}/{package_id}_logs.json`。`test_store_package_log_under_job_prefix` 改名為 `test_store_package_log_under_package_prefix`，完成與失敗兩種情況都要確認文件欄位是 `{"package_id", "logs"}`，而且 `jobs/{package_id}/` 底下沒有任何物件（以替身 S3 的 `keys()` 檢查）。`test_leave_missing_package_state_uncreated` 改成檢查新位置與 `package_id` 欄位，並確認 `jobs/gone-package/` 底下沒有物件。
  - `apps/backend/tests/test_invocation_log_scope.py`：打包 log 的輔助函式改成新位置。`assert_stored_log` 改成依呼叫端指定的欄位名稱檢查文件形狀：擷取 log 仍是 `job_id`，打包 log 是 `package_id`。
  - `apps/backend/tests/test_ai_image_download.py`：`PACKAGE_LOG_KEY` 改成新位置，註解改寫。
  - 每個改動的測試上方都加上對應的 `spectra-scenario` 註解。
  - 驗證：在 devcontainer 以 `PYTHONPATH=src uv run --no-sync python -m unittest tests.test_packaging_flow tests.test_invocation_log_scope tests.test_ai_image_download` 執行，確認這些測試在現行程式上因位置或欄位不符而失敗（記下失敗的測試名稱）。
- [x] 1.2 [after: 1.1] 依 design「保存打包 log 失敗時只記錄、不讓 worker 失敗」與 spec「Package worker logs are stored under the package prefix」的寫入失敗情境，在 `apps/backend/tests/test_packaging_flow.py` 新增 `test_finish_package_worker_when_log_cannot_be_stored`：
  - 以替身 S3 的 `fail("put_object", <打包 log 的 key>, "AccessDenied", 403)` 讓寫打包 log 一律失敗（`storage/s3.py` 的 `write_json` 以 `put_object` 寫入，不攔截例外，所以 worker 收到的是 `ClientError`）。
  - 執行打包 worker，確認：worker 沒有拋出例外、打包文件是 `completed`、ZIP 存在。
  - 確認標準輸出剛好一行 JSON 的 `event` 是 `package_log_not_saved`，欄位剛好是 `event`、`package_id`、`error_type`，`error_type` 是 `ClientError`。
  - 加上 `spectra-scenario: backend-image-packaging / Finish the package worker when the log cannot be stored` 註解。
  - 驗證：在 devcontainer 執行這個測試，確認它在現行程式上失敗（worker 拋出例外）。

> 1.1、1.2 的執行紀錄（2026-12-15，devcontainer `boring_dijkstra`）：
> - 任務文字裡的 `PYTHONPATH=src` 照抄會因為找不到 `flow_fakes` 而無法載入測試；實際以 `PYTHONPATH=src:tests uv run --no-sync python -m unittest test_packaging_flow test_invocation_log_scope test_ai_image_download` 執行。
> - 現行程式上的結果：64 個測試中 3 個 failure、16 個 error，全部是位置或欄位不符。包括 `test_store_package_log_under_package_prefix`（completed、failed）、`test_leave_missing_package_state_uncreated`（兩種情況）、`test_store_only_the_workers_own_entries_in_the_package_log`、`test_ai_package_never_requests_redirect_destination_outside_approved_hosts`，以及經 `blocked_log_entries` 讀打包 log 的 `image_host_blocked` 相關測試（讀新位置時 `KeyError`）。
> - 1.2 的 `test_finish_package_worker_when_log_cannot_be_stored` 在現行程式上失敗（標準輸出沒有 `package_log_not_saved`）；2.1 改了位置之後，它改成以 worker 拋出 `ClientError` 失敗，2.2 完成後通過。
> - 依 `/spectra-verify` 的警告，`test_store_package_log_under_package_prefix` 改成照範例表的數值檢查：completed 只打包 1 張圖（`file_count` 為 1），failed 檢查錯誤訊息是 `所有圖片下載失敗`。

## 2. 實作

- [x] 2.1 [after: 1.1] 依 design「打包 log 改存到 packages/{package_id}/{package_id}_logs.json」與「打包 log 的欄位改叫 package_id」：
  - `apps/backend/src/storage/keys.py` 的 `package_log_key` 回傳 `packages/{package_id}/{package_id}_logs.json`，docstring 去掉「放錯位置、由 #72 處理」的說明，模組開頭的說明同步更新。
  - `apps/backend/src/packager/repository.py` 的 `save_package_log` 寫入 `{"package_id": package_id, "logs": logs}`，docstring 去掉「照現況保留」的說明。
  - 驗證：1.1 的測試全部通過；`tests/test_architecture_boundaries.py` 照常通過（存放位置字串仍只在 `storage/keys.py`）。
- [x] 2.2 [after: 1.2, 2.1] 依 design「保存打包 log 失敗時只記錄、不讓 worker 失敗」，`apps/backend/src/packager/worker.py` 的 `handle_package_worker` 在 `finally` 以 `try`／`except Exception` 包住 `repository.save_package_log`：
  - 失敗時以 `helper.log_event` 印出 `{"event": "package_log_not_saved", "package_id": package_id, "error_type": type(error).__name__}`，worker 照常返回。
  - 不匯入 `botocore`。註解用正體中文白話說明為什麼不讓例外往外拋（避免 Lambda 重做整個打包）。
  - 驗證：1.2 的測試通過；1.1 的測試照常通過。

## 3. 文件、模板註解與版號

- [x] 3.1 [after: 2.2] 更新文件與模板註解，內容和新行為一致：
  - `apps/backend/CLAUDE.md`：存放位置表的「打包 log」改成 `packages/{package_id}/{package_id}_logs.json`，拿掉「放錯的位置」；打包服務段落補上 `package_log_not_saved` 紀錄（寫在打包服務的日誌群組，可用 `event = "package_log_not_saved"` 查詢）。
  - `infra/photo-resources.yaml`：依 design「jobs/* 的寫入權限留給 #66 收回」，打包服務角色上方的註解改成「暫時還要讀寫 jobs/（讀任務與逾期收斂），等任務服務拆出來之後才會收回」，不再提打包紀錄；只改註解，不改任何權限。
  - 驗證：內容審閱；以 `git diff infra/photo-resources.yaml` 確認只有註解行變動；`infra/contract` 的 `go test ./shared/...` 在 devcontainer 通過；`cfn-lint` 由 PR 上的 CloudFormation Lint 檢查。
- [x] 3.2 [after: 3.1] 依 design「不改基礎設施，單一 PR 由 Backend CD 部署」，在 `apps/backend` 執行 `uv version --bump patch`，後端版號 2.2.0 → 2.2.1，`pyproject.toml` 與 `uv.lock` 一起更新。驗證：`tests/test_build_config_versions.py` 通過，`uv sync --locked` 不失敗。
- [x] 3.3 [after: 3.2] 完整檢查：
  - 在 devcontainer `boring_dijkstra` 的 `apps/backend` 執行 `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests`、`uv run --no-sync ruff check .`、`uv run --no-sync ruff format --check .`；容器內 uv 環境設定 `UV_PROJECT_ENVIRONMENT`，不碰共用的 `.venv`。
  - 執行 `spectra validate move-package-logs-to-packages`。
  - 驗證：記錄每個指令的結果，全部通過。

> 3.3 的執行紀錄（2026-12-15，devcontainer `boring_dijkstra`）：`unittest discover -s tests` 357 個測試通過；`ruff check .` 與 `ruff format --check .`（58 個檔案）通過；`infra/contract` 的 `go test ./shared/...` 通過；`spectra validate move-package-logs-to-packages` 通過。3.2 另以 `uv sync --locked` 確認鎖定檔與版號一致。

## 4. 合併後確認

- [x] 4.1 [after: 3.3] 合併後確認 Backend CD 部署了 `backend-v2.2.1`，只更新 `prod-photo-resources` stack。接著在正式網站打包一次（下載任一篇文章的照片），以唯讀身分確認：
  - `packages/{package_id}/{package_id}_logs.json` 存在，欄位是 `package_id`；
  - `jobs/{package_id}/` 沒有新物件；
  - 打包服務的日誌群組（`/aws/lambda/prod-photo-resources-python-packager`）查不到 `event = "package_log_not_saved"`。
  - 驗證：結果記在本任務備註。

> 4.1 的執行紀錄（2026-12-15）：
> - PR #149 合併為 `0e13bb9`。Backend CI 49432541089 與 Backend CD 49432695109 都成功；CD 只更新 `prod-photo-resources`（Build image、Deploy to production、Release 三個 job 都成功）。`backend-v2.2.1` 與 Release「Backend v2.2.1」都指向 `0e13bb9`。
> - 以正式 API 提交一篇文章並打包全部照片：任務 `63d83ff1-…` 擷取完成（23 張），打包 `c07f8212-c4fe-42bc-8b23-5d7d6720c540` 完成，`file_count` 為 23。
> - 以 `naver-root` 查詢（這是帳戶根金鑰，不是唯讀角色；只執行列出物件、讀取 log 文件與 Logs Insights 查詢這些不會修改資源的指令）：`packages/c07f8212-…/` 底下有 `c07f8212-…_logs.json`、`c07f8212-…_results.json` 與 `images.zip`；log 文件只有 `package_id` 與 `logs` 兩個欄位，`package_id` 正確，共 2 筆紀錄。`jobs/c07f8212-…/` 底下沒有任何物件；任務自己的資料夾只有任務文件與擷取 log。
> - 打包服務的日誌群組 `/aws/lambda/prod-photo-resources-python-packager` 近兩小時共 15 筆紀錄（3 筆屬於這次打包），以全文比對統計 `package_log_not_saved` 為 0 筆。
