## 1. 清理

- [x] 1.1 修改既有需求「Extraction worker leaves no browser files or processes behind」的 Lambda 清理，依設計「先停止行程，刪除失敗再試一次」：
  - 每次清理先停止行程，再刪除專用目錄與 core 檔；刪除目錄失敗時等 0.1 秒再刪一次。
  - `extraction_resources` 多一個欄位 `removed_core_dumps`。
  - 測試涵蓋「行程停止之前一直寫檔時仍刪得掉」的兩列、「擷取途中寫出的 core 檔記在 end」，以及「Remove core dumps only inside Lambda」新增的一欄。
  - 驗證：新測試在修改之前失敗、之後通過；`test_browser_cleanup` 通過。
- [x] 1.2 [after: 1.1] 同一條需求的 Lambda 以外部分，依設計「Lambda 以外用自己的目錄，不量測共用的暫存目錄」：
  - 每次擷取用自己的目錄，不刪別人的；`largest_tmp_entries` 是空陣列。
  - 測試涵蓋「不在 Lambda 裡時不碰別的擷取的檔案」；既有測試裡依賴固定目錄的案例改成模擬 Lambda 環境。
  - 驗證：同 1.1。

## 2. 認領、期限與逾時

- [x] 2.1 [after: 1.2] 修改既有需求「Extraction worker publishes the job result」的認領，依設計「認領被確定拒絕時直接往外拋」：
  - 測試涵蓋「認領被確定拒絕時不再認領一次」的每一列；其他失敗照舊再認領一次。
  - 兩份 README 的「認領」步驟寫明：呼叫被確定拒絕（400、403、404、413）時不再認領一次，由 Lambda 重送事件。
  - 驗證：新測試在修改之前失敗、之後通過；`test_extraction_flow` 通過。
- [x] 2.2 [after: 2.1] 同一條需求的完成期限，依設計「清理之後再檢查一次完成期限」：
  - 測試涵蓋「開始前的清理用完時間時不啟動瀏覽器」。
  - 兩份 README 的「完成期限」步驟寫明清理之後也會檢查。
  - 驗證：同 2.1，另跑 `test_extraction_deadline`。
- [x] 2.3 [after: 2.2] 同一條需求的逾時處理，依設計「最多等到完成期限之後 12 秒，等不到就宣告放棄」：
  - 測試涵蓋「等不到逾時處理時放棄剩下的步驟」；另有一個測試以各步驟的常數，加上重試間隔與停止行程的預留值計算合計，等候時間必須比它長，等完之後也還放得下保存 log；主執行緒晚 6 秒才開始等時，仍在完成期限之後 12 秒結束。
  - `test_browser_cleanup.py` 另有一個測試：有兩個留下的行程，停止第一個之後宣告放棄，第二個不會被停止。`test_extraction_deadline.py` 停止瀏覽器的替身要接受新的參數。
  - 每一步返回或失敗之後，寫 debug 訊息之前也先確認有沒有放棄；停止行程的迴圈也一樣。測試斷言下一次呼叫收集的 log 沒有多出紀錄。
  - `jobs/client.py` 提到「10 秒內」的說明一起改。
  - 驗證：同 2.2，另跑 `test_browser_cleanup`。

## 3. 頁面判斷與紀錄

- [x] 3.1 [after: 2.3] 修改既有需求「一般任務只從這篇文章的頁面讀取照片」，依設計「等待之後重新取得文章框架」：
  - 測試以假的 Playwright 與真實的 Chromium 各涵蓋「等圖片時整個頁面離開這篇文章」的每一列；「換頁的錯誤比新的網址早到」的每一列以假的 Playwright 涵蓋（真實瀏覽器裡這個時機無法固定重現）。
  - 發生錯誤時，等待、重新取得框架與判斷文章是否不存在，都在關閉瀏覽器之前做完；開啟網址失敗時照舊回原本的錯誤。
  - `apps/backend/CLAUDE.md` 說明判斷之前要重新取得框架。
  - 驗證：新測試在修改之前失敗、之後通過；`test_extraction_result` 通過。
- [x] 3.2 [after: 3.1] 實作需求「擷取記下沒有被選到的照片數量」，依設計「沒有被選到的照片寫進既有的 debug log」：
  - 測試涵蓋「記下沒有被選到的照片」與「離開這篇文章時不記照片數量」。
  - `DownloadResult.image_urls` 的註解寫明依文章順序、已去重；失敗不去重的註解補上理由。
  - 驗證：同 3.1。
- [x] 3.3 修改既有需求「The photo function runs only the extraction worker」的範例，`_async_worker` 是 `null` 時也會執行 worker。程式行為不變，測試已由 PR #232 加入：
  - 驗證：`test_keep_running_the_extraction_worker_when_the_marker_is_null` 通過；把判斷暫時改成看值時它會失敗。

## 4. 文件與整體驗證

- [x] 4.1 [after: 3.2, 3.3] `infra/README.md` 的日常觀察有兩個新的查詢：漏抓的照片，以及擷取之後仍寫出 core dump 的任務。
  - 漏抓照片的那一行沒有任務 ID，所以查詢帶 `@logStream`，並寫明：在同一個 log stream 往前找最近的「Worker 開始處理任務」，就是這個任務。整篇都沒有可見標記的文章不會有這一行，要看「等待圖片元素超時」的失敗。
  - 驗證：兩個查詢以唯讀身分在正式環境的日誌群組執行，沒有語法錯誤；部署 3.2.1 之前查不到新的欄位是正常的。
  - 結果（2026-12-24，`naver-readonly`，正式環境照片函式最近 7 天的日誌，部署 3.2.1 之前）：漏抓照片的查詢原本以 `fields` 列出 `parse` 取出的欄位，被 Logs Insights 拒絕；改用 `display` 之後兩個查詢都執行成功，結果都是 0 列。另外以同樣的寫法解析目前版本的「找到 N 張圖片」，取得 40 列；以新訊息的文字模擬時，兩個張數都解析得到。
- [x] 4.2 [after: 4.1] 以正式映像與真實的 Chromium 驗證：
  - 依 `apps/backend/CLAUDE.md` 的指令執行 `test_extraction_in_chromium.py`，再加上 `-e AWS_LAMBDA_FUNCTION_NAME=chromium-test` 執行一次；兩次都全部通過、沒有略過，把結果記在這個任務下方。
  - `apps/backend/CLAUDE.md` 的 Chromium 測試指令寫明要跑這兩次，因為 Lambda 裡外用的暫存目錄不同。
  - 後端版號是 3.2.1，`uv.lock` 一致。同一個 PR 只升一次，由 change `recover-package-claims-and-settlements` 的任務 5.2 執行。
  - 驗證：Dev Container 內後端全部單元測試、`ruff check` 與 `ruff format --check` 通過；`spectra validate` 通過。
  - 結果（2026-12-24，正式映像 arm64）：兩次都是 9 個測試全部通過、沒有略過，分別花 71 秒與 78 秒。兩次之後只改了註解。
  - 停止瀏覽器那一步的時間（設計裡的預留值）：同一個映像限制 1.2 個核心、2048 MB，對執行中的 Chromium 停止 20 次，最長 0.003 秒；卡住的 Playwright 呼叫在停止之後最長 0.014 秒結束。

## 封存時的提醒（不是這次 apply 的任務）

- 封存會以這次的清單覆蓋被修改需求的 `@trace`：提交之前和 `main` 原本的清單取聯集，去掉已經不存在的路徑。
- 封存會拿掉主 spec 檔尾的換行：最後一次封存之後，替 `openspec/specs/*/spec.md` 缺檔尾換行的各補一個。
