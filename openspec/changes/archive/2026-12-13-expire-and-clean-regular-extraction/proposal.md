## Problem

一般任務（不是 AI 任務）送出後，由照片函式的背景擷取 worker 在 Lambda 裡執行 Playwright。這裡有兩個問題，對應 #98 與 #97。

**任務永遠停在 `processing`（#98）**。#64 的文章調查（測試環境，2026-12-10）送出 19 篇，有 4 篇一直停在 `processing`，約 10 小時後再查仍是 `processing`。使用者會遇到兩件事：

- Web 輪詢 200 次、約 10 分鐘後（`apps/web/src/lib/stores/use-blog-input-store.ts` 的 `MAX_POLL_ATTEMPTS`）只會顯示逾時，任務本身永遠不會結束。
- 這些任務要求打包時，永遠回 HTTP 409「照片擷取尚未完成，請稍後再試。」。

**瀏覽器留下的暫存檔與行程（#97）**。#64 的測試環境演練（2026-12-11，PR #96）觀察到下面兩件事（實測）：

- 同一個執行環境擷取 3 次之後，`/tmp` 用完，出現 `[Errno 28] No space left on device`。
- 每次擷取後，函式的最大記憶體用量都更高：1137 → 1192 → 1436 MB。

當時打包和擷取在同一支函式，所以連打包也失敗。#101（2026-12-11 合併）把打包移到打包服務函式，打包這一側已不受影響；照片函式這一側的暫存檔與記憶體仍會一路累積，讓後續擷取變慢或失敗。

這個 change 第一次部署到測試環境後（2026-12-13，任務 7.1 的紀錄），資源紀錄指出 `/tmp` 留下的是什麼（實測）：

- 一次正常完成的擷取（111 張）之後，系統暫存目錄多了一個 Chrome 的 core dump `core.chrome-headless.17`，檔案標示大小 1250586624 位元組。
- 擷取前 `/tmp` 只用 8192 位元組，擷取後是 271519744 位元組，這個檔案實際佔用約 260 MB，是 512 MB 的一半。
- 它不在專用目錄裡，第一版的清理刪不到它；之後同一個執行環境的擷取又寫出新的 core dump。

重現方式：在本機，只要讓擷取替身停住不回傳，再查詢狀態，任務就一直是 `processing`，沒有任何程式會把它改成失敗。#98 列出的 4 個測試環境任務已被 bucket 的 1 天生命週期刪除，部署後的驗證改用會用完記憶體的同一篇文章重新送出。

## Root Cause

1. **擷取被中止時沒有人寫回失敗**。`apps/backend/src/extraction/naver.py` 的 `handle_extraction_worker` 只有在 Python 拋出例外時，才經 `jobs.service.fail` 把任務標成 `failed`。函式超過 120 秒（`infra/photo-resources.yaml` 的 `Timeout: 120`）或記憶體用完而被 Lambda 中止時，`except` 與 `finally` 都不會執行，任務停在 `processing`，擷取 log 也不會寫進 S3。
2. **一般任務沒有期限**。`jobs.service.create` 建立的一般任務沒有 `expires_at`，逾時收斂（`_converge_expired_ai_job`）只處理 `parser: "ai"` 的任務，`get_packageable` 也明寫「一般任務沒有到期欄位，不做逾時收斂」。所以只要 worker 沒寫回，就沒有任何程式會結束這個任務。
3. **瀏覽器只有在成功時才關閉**。`download_images_from_naver_blog` 只在最後呼叫 `browser.close()`。「等待圖片元素超時」、「未找到任何圖片」等提早 return 的路徑，只靠離開 `sync_playwright()` 時收尾。被 Lambda 中止時則完全不收尾，上一次留下的 Chromium 行程與暫存檔，會留給同一個執行環境的下一次擷取。
4. **Chromium 當掉時，Linux 核心把 core dump 寫進 `/tmp`**。照片函式的 core dump 大小上限沒有限制成 0，所以 Chromium 的行程當掉時，核心會在系統暫存目錄寫出 `core.<程式名稱>.<行程編號>`。這個檔案不是 Playwright 或 Chromium 的暫存檔，不受 `TMPDIR` 影響，也沒有任何程式會刪它。一個就佔掉 `/tmp` 約一半，符合 #97「同一個執行環境擷取 3 次之後 `/tmp` 用完」的觀察。Chromium 為什麼當掉不在這個 change 的範圍內：那次擷取照常完成，影響的是留下的檔案。

擷取為什麼會超過 120 秒，目前還沒確認。當時用的身分不能讀測試環境的日誌，沒有看到 `Task timed out` 或記憶體用完的紀錄。#97 觀察到的暫存檔與記憶體累積是最可能的原因（推測，未確認），這個 change 的第一個任務會查 CloudWatch Logs 確認。這個 change 的修正不依賴查到的結果：不論中止的原因是什麼，任務都會在期限內結束。

## Proposed Solution

1. **一般任務也有期限，逾期就收斂成失敗**（移除根本原因 2）：
   - 建立一般任務時寫入 `expires_at`，設為建立時間加 5 分鐘。
   - 狀態查詢與打包讀到逾期的 `processing` 一般任務時，比照 AI 任務，以條件寫入（只在任務沒被別人更新時才寫入）標成 `failed`，訊息是「照片擷取逾時，請重新提交文章。」。
   - 這個 change 部署前建立、沒有 `expires_at` 的一般任務，以 `created_at` 加 5 分鐘當期限，所以 #98 列出的舊任務查詢時也會結束。
2. **worker 在被中止前自己寫回失敗**（移除根本原因 1）：
   - worker 開始時先讀任務，任務不存在、已經不是 `processing` 或已經逾期，就不擷取，也不寫任何 S3 物件，只印一行 `extraction_skipped` 紀錄。這樣 Lambda 預設的非同步重試不會蓋掉已經結束的任務，也不會蓋掉前一次執行留下的擷取 log。
   - 開始擷取後，在「函式剩餘時間」與「任務期限」兩者較早的那一個之前 20 秒，由背景計時把任務寫回失敗並保存擷取 log，再停止瀏覽器。不論 Playwright 停在哪一步，任務都會結束，log 也會留下。worker 返回前會等這段處理做完（最多 10 秒），不讓它延續到下一次呼叫。
3. **瀏覽器的暫存檔與行程不再跨擷取累積**（移除根本原因 3）：
   - 每次擷取讓瀏覽器把暫存檔寫在專用的目錄。
   - 瀏覽器不論成功、失敗或提早 return 都會關閉。
   - 擷取開始前與結束後，都刪掉這個目錄，並停止上一次留下的瀏覽器行程。
   - 擷取開始與結束時，各印一行資源紀錄（`/tmp` 用量、最大的幾個項目、還在執行的瀏覽器行程數），之後可以用正式環境的日誌確認累積是否消失。
4. **瀏覽器不寫 core dump，已經留下的在 Lambda 裡刪掉**（移除根本原因 4）：
   - driver 啟動時，把 core dump 的大小上限暫時設成 0，driver 與它啟動的 Chromium 都繼承這個上限，當掉時不會寫出 core 檔；driver 啟動後還原。
   - 在 Lambda 裡，每次清理也刪掉系統暫存目錄第一層名稱以 `core.` 開頭的檔案，處理部署前就已經留下的檔案。

函式的逾時、記憶體、`/tmp` 大小與非同步重試設定都不改。不改的理由寫在 design.md。

## Non-Goals (optional)

不做的範圍與不採用的替代方案寫在 design.md。

## Success Criteria

- 新測試通過，全部經由 Lambda 入口（`app.lambda_handler`、`packager_app.lambda_handler`）驗證：
  - 新建立的一般任務有 `expires_at`，等於 `created_at` 加 300 秒。
  - 逾期的 `processing` 一般任務查詢時回 HTTP 500，`status: "failed"`，`result.errors` 是「照片擷取逾時，請重新提交文章。」；沒有 `expires_at` 的舊任務以 `created_at` 判斷。
  - 逾期的 `processing` 一般任務要求打包時回 HTTP 409「照片擷取已失敗，無法打包，請重新提交文章。」，任務文件變成 `failed`。
  - 擷取替身停住不回傳時，worker 在期限前把任務寫回 `failed`，並寫入擷取 log。
  - worker 收到已經不是 `processing` 或已逾期的任務時不擷取，任務文件與前一次執行的擷取 log 都不變，標準輸出有一行 `extraction_skipped`。
  - 逾時處理還在停止瀏覽器時擷取就回傳，worker 會等逾時處理做完才返回。
  - 擷取提早 return 或拋出例外時，瀏覽器都會關閉，專用暫存目錄被刪除。
  - driver 啟動當下的 core dump 大小上限是 0，結束後還原成原本的值。
  - 在 Lambda 裡，清理會刪掉系統暫存目錄第一層的 `core.` 檔案並計入 `removed_bytes`；在 Lambda 以外不刪。
- 修改程式之前，上面「逾期任務查詢時回失敗」、「擷取替身停住時寫回失敗」與「core dump」的測試會失敗，證明測試抓得到問題。
- 在 devcontainer 跑後端完整 `unittest`，以及 `ruff check`、`ruff format --check`，全部通過。
- 第一個任務在測試環境的 CloudWatch Logs 查 #98 的 4 個任務，記錄是逾時、記憶體用完還是其他原因。
- 重新部署到測試環境後，正常完成的擷取，`end` 資源紀錄的 `largest_tmp_entries` 沒有 `core.` 開頭的項目，`tmp_used_bytes` 不再比 `start` 多出約 260 MB。
- 部署後 Backend CD 成功、`backend-v2.1.6` release 存在。正式環境送出一篇文章能正常完成，日誌裡有開始與結束兩行資源紀錄。

## Impact

- Affected specs: backend-photo-extraction, backend-image-packaging
- Affected code:
  - Modified:
    - apps/backend/src/jobs/service.py
    - apps/backend/src/extraction/naver.py
    - apps/backend/src/workers.py
    - apps/backend/src/packager/worker.py
    - apps/backend/src/app.py
    - apps/backend/src/packager_app.py
    - apps/backend/tests/flow_fakes.py
    - apps/backend/tests/flow_wiring.py
    - apps/backend/tests/test_workers.py
    - apps/backend/CLAUDE.md
    - apps/backend/pyproject.toml
    - apps/backend/uv.lock
  - New:
    - apps/backend/src/extraction/browser_cleanup.py
    - apps/backend/tests/test_regular_job_expiry.py
    - apps/backend/tests/test_extraction_deadline.py
    - apps/backend/tests/test_browser_cleanup.py
  - Removed: 無
