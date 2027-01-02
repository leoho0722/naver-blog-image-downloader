## Problem

打包服務與任務服務的環境變數 `S3_BUCKET_NAME` 沒有設定時，後端不會報錯，而是改用寫死在程式裡的正式 bucket 名稱 `naver-blog-download-jobs`。

兩個環境的模板都有設定這個變數，也有測試看守。但預設值剛好是正式 bucket 的名稱，所以正式函式就算因為模板以外的修改而少了這個變數，也不會有任何症狀。設定出錯時，這個預設值讓問題更難發現，後果也更嚴重：

- **測試環境漏設**：函式會去讀寫正式 bucket。測試角色沒有權限，S3 會拒絕，但錯誤訊息指向正式 bucket，看不出真正的原因是漏了環境變數。打包的快取查詢會把任何 S3 錯誤當成「沒有快取」，所以這一步看不到錯誤，要到寫入打包文件時才失敗。
- **在本機執行後端程式時漏設**：使用的 AWS 身分若有正式環境的權限，就會直接讀寫正式環境的任務與打包檔。

重現方式：在沒有 `S3_BUCKET_NAME` 的環境載入 `storage.s3`，`BUCKET_NAME` 的值是 `naver-blog-download-jobs`，沒有任何錯誤。

## Root Cause

`apps/backend/src/storage/s3.py` 以 `os.environ.get("S3_BUCKET_NAME", "naver-blog-download-jobs")` 讀取 bucket 名稱。預設值剛好是正式 bucket 的名稱，所以漏設變數和「要使用正式 bucket」在程式裡沒有差別。

這是已知但還沒處理的問題：`02-split-python-backend-by-responsibility` 的 Non-Goals 寫明「要改成『缺少就失敗』屬於行為變更，留給之後的 change 決定」。「後端與 CI/CD 對齊計畫」也把它列為 S3 儲存層的問題，2027-01-02 核對時確認仍未處理。

## Proposed Solution

拿掉預設值。`S3_BUCKET_NAME` 沒有設定或是空字串時，`storage.s3` 在載入時就拋出 `RuntimeError`，訊息是「S3_BUCKET_NAME 未設定」。打包服務與任務服務的入口都會載入這個模組，所以漏設時函式無法啟動：不會讀寫任何 bucket，日誌直接寫出缺少哪個變數。各種呼叫方式看到的結果見 design 的 Implementation Contract。

這直接移除根本原因：程式裡不再有任何 bucket 名稱，漏設就不可能變成「使用正式 bucket」。

照片函式沒有這個變數，也不載入 `storage`，不受影響。有設定變數時，所有行為都和現在相同。

同一個 PR 順便修正 `apps/backend/src/storage/keys.py` 的模組說明：它仍列出已刪除的 `apps/backend-go/job_store.go`，以及已經沒有 S3 權限的 `infra/ai-parser.yaml`。這只改說明，不改行為。

## Success Criteria

- 沒有 `S3_BUCKET_NAME`，或它是空字串時，在新的 Python 行程載入 `job_service_app` 與 `packager_app` 都失敗，錯誤是 `RuntimeError`，訊息含 `S3_BUCKET_NAME`（新測試 `apps/backend/tests/test_s3_bucket_name.py`）。
- 有設定時，兩個入口都能載入，`storage.s3.BUCKET_NAME` 等於設定的值（同一個測試檔）。
- 沒有 `S3_BUCKET_NAME` 時，照片函式的入口 `app` 照常載入（同一個測試檔）。
- `git grep -n "naver-blog-download-jobs" -- apps/backend` 沒有結果。
- 每個後端測試模組在沒有 `S3_BUCKET_NAME` 的環境單獨執行也能載入，不依賴其他測試模組先設定變數。
- 合併之前，已確認正式環境的任務服務與打包服務實際上都有這個變數。
- 後端完整的單元測試與 Ruff 檢查通過；`infra/contract` 不需要修改，因為它已經檢查兩個環境、兩支函式的模板都有設定這個變數。
- 合併後 Backend CD 成功並建立 tag `backend-v3.2.3`；正式網站能完成一次照片擷取與打包下載，兩支服務的日誌沒有「S3_BUCKET_NAME 未設定」。

## Impact

- Affected specs: `infrastructure-environments`（新增一條需求）
- Affected code:
  - Modified:
    - `apps/backend/src/storage/s3.py`
    - `apps/backend/src/storage/keys.py`
    - `apps/backend/pyproject.toml`
    - `apps/backend/uv.lock`
    - `apps/backend/README.md`
    - `apps/backend/docs/README_en-US.md`
    - `infra/README.md`
    - `apps/backend/tests/flow_wiring.py`
    - `apps/backend/tests/flow_fakes.py`
    - `apps/backend/tests/test_packaging_error_codes.py`
    - `apps/backend/tests/test_packaging_flow.py`
    - `apps/backend/tests/test_extraction_flow.py`
    - `apps/backend/tests/test_architecture_boundaries.py`
  - New:
    - `apps/backend/tests/test_s3_bucket_name.py`
  - Removed: 無
