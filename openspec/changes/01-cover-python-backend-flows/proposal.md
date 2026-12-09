## Summary

在搬移 Python 後端的程式之前，先為一般任務的提交、擷取 worker、狀態查詢、打包與 `package_status` 補上經由 Lambda 入口的測試，並把既有測試改成不依賴 `routes/photos.py` 的模組變數；同時把目前的行為寫成 spec。正式程式完全不改。這是 GitHub issue #61 的第一步，第二步是 `02-split-python-backend-by-responsibility`。

## Motivation

- 一般任務的提交、擷取 worker 與 `package_status` 沒有任何直接測試，測試幾乎都在測 AI 分支。#61 要把 946 行的 `apps/backend/src/routes/photos.py`（2026-12-09 以 `wc -l` 量測）依職責拆開，沒有測試就無法證明搬移前後的行為相同。
- 既有的 AI 測試以 `FakeJobStore`、`FakePackageStore` 取代 `photos.job_store` 等模組變數，並直接呼叫 `photos._handle_package`、`photos.handle_package_worker`；`test_routes.py` 靠掃描 `routes.*` 模組變數裡的 `BaseStore` 實例接上替身。程式一搬移，這些替身就跟著失效，等於在搬移的同時重寫測試。
- 有些目前的行為只靠寬鬆的錯誤處理成立，卻沒有任何測試：正式環境的 Python 角色沒有 `s3:ListBucket`，S3 對不存在的物件回 `AccessDenied`，第一次打包能成功，靠的是讀快取索引與檢查 ZIP 時「任何 S3 錯誤都當成沒有快取」。搬移時只要把這兩處改成只認 `NoSuchKey`，正式環境每個沒有快取的打包請求都會回 500，而測試環境（有 `s3:ListBucket`）照樣通過。
- 一般擷取沒有 spec；`backend-image-packaging` 的兩個 requirement 寫死 `PackageStore(BaseStore)`、`app.py` 的 `handle_async_worker` 與 `routes/photos.py`，搬移後就不成立。打包 log 存在 `jobs/{package_id}/` 這個放錯的位置、一般任務打包時不檢查任務狀態，也都沒有任何 spec 或測試記錄，#64 與 #72 修改時無從對照。

## Proposed Solution

- 新增兩個測試輔助模組：`apps/backend/tests/flow_fakes.py` 放記憶體版的 S3（含 ETag、條件寫入、任意錯誤注入與「任一操作之前」的回呼）、Lambda、Playwright 擷取與圖片下載替身，以及 S3 與 Lambda 共用的依序事件紀錄；`apps/backend/tests/flow_wiring.py` 是「把替身接到後端」的唯一一處。下一步搬移程式時只准改 `flow_wiring.py`。
- 新增一般擷取與打包的流程測試，只經由 `app.lambda_handler` 呼叫後端，斷言 HTTP 回應、每個 S3 位置寫入的 JSON（包括放錯的打包 log）、Lambda 收到的事件、寫入與派送的先後順序，以及 S3 回 `AccessDenied` 時的現況。
- 既有的 AI 任務測試與路由測試改用同一組替身與 Lambda 入口；只測純函式的測試照舊直接呼叫。
- 以一輪「故意改壞正式程式、確認測試會失敗、再還原」的抽查證明安全網真的會擋下退化。
- spec：新增 `backend-photo-extraction`；`backend-image-packaging` 把兩個寫死程式名稱的 requirement 改以行為描述、補上快取遇到 S3 錯誤與不認得的 worker 類型、`package_status` 缺少 `package_id`，並新增打包 log 位置與「一般任務打包不檢查狀態」兩個 requirement。

不改 `apps/backend/src/`，不升版：合併後 Backend CI 執行，Backend CD 依既有規則略過並以 notice 列出未部署的變更。

## Impact

- Affected specs:
  - New: `backend-photo-extraction`
  - Modified: `backend-image-packaging`
- Affected code:
  - Modified:
    - apps/backend/tests/test_ai_job_state.py
    - apps/backend/tests/test_ai_packaging.py
    - apps/backend/tests/test_ai_image_download.py
    - apps/backend/tests/test_routes.py
  - New:
    - apps/backend/tests/flow_fakes.py
    - apps/backend/tests/flow_wiring.py
    - apps/backend/tests/test_extraction_flow.py
    - apps/backend/tests/test_packaging_flow.py
  - Removed: 無
