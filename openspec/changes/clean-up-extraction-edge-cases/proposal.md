## Problem

照片擷取在幾種少見的情況會白做工、留下檔案，或給使用者看不懂的訊息（#123、#197、#200）：

1. **已經來不及還是啟動瀏覽器**：擷取前的清理用完時間時，任務已標成逾時失敗，程式仍照樣啟動瀏覽器，留下的瀏覽器可能沒有人停止。
2. **清理會失敗**：先刪目錄、後停止行程。前一次留下的瀏覽器還在寫檔時，刪除會因為「目錄不是空的」而失敗。實測 1 核心的環境，150 次有 142 次失敗。
3. **逾時處理可能拖到下一個任務**：主執行緒最多等 10 秒，剛好等於各步驟上限的合計。等不到時，剩下的步驟會在下一次呼叫繼續執行，可能停掉新任務的瀏覽器，或把新任務的 log 存進舊任務。
4. **確定會失敗的認領多送一次**：沒有權限或函式不存在時，再送一次結果相同，日誌還寫成「結果不明」。
5. **等圖片時整個頁面被帶走，使用者看到英文的技術訊息**：真實 Chromium 重現，先跳出刪除說明再離開的文章也是如此，應該回「找不到這篇文章」（404），現在是 500。
6. **看不出有沒有漏抓照片**：沒有可見標記的照片不會出現在任何張數或 log。
7. **在開發機與 CI 會影響別的工作**：並行的擷取會互刪同一個目錄；清理還會掃描整個共用的暫存目錄，把別的工作的檔名寫進任務 log。
8. **看不出 core dump 有沒有關掉**：紀錄只有刪掉的總大小。

## Root Cause

- 完成期限只在認領之後檢查一次，沒有算進清理花的時間。
- 清理的順序是刪目錄、刪 core 檔、停止行程，刪除失敗也不再試。
- 等候上限設成和各步驟上限的合計相同，而且等不到時沒有通知逾時處理停手。
- 認領把所有呼叫失敗當成同一類。
- 文章框架只在開啟頁面之後取得一次；整個頁面離開時框架被移除，它的網址停在舊值。
- 專用目錄不分環境都用固定名稱，量測也不分環境都掃描整個暫存目錄。

## Proposed Solution

- 清理之後再檢查一次完成期限，已過就不啟動瀏覽器。
- 先停止行程再刪檔案；刪目錄失敗時等 0.1 秒再刪一次。
- 最多等到完成期限之後 12 秒；等不到時宣告放棄，逾時處理不再做還沒開始的步驟。
- 認領被確定拒絕（400、403、404、413）時直接以錯誤結束，由 Lambda 重送。
- 等待圖片之後重新取得文章框架再判斷；讀取途中出錯時先等 0.1 秒，讓頁面的網址更新。
- 記下沒有被選到的照片數量，以及刪掉的 core 檔數量。
- 在 Lambda 以外，每次擷取用自己的目錄，也不掃描系統暫存目錄。

使用者看得到的改變只有第 5 項：原本顯示英文技術訊息的情況，改成既有的「無法讀取這篇文章」或「找不到這篇文章」。

**版號**：後端 patch（`3.2.0` → `3.2.1`），和 change `recover-package-claims-and-settlements`、`tighten-job-service-inputs` 在同一個 PR，只升一次。

## Success Criteria

- 後端全部單元測試通過；行為有改變的新測試在修改程式之前失敗、之後通過。
- 以正式的 Dockerfile 建出的映像執行 `test_extraction_in_chromium.py` 兩次（第二次模擬 Lambda 環境），全部通過、沒有略過。
- `spectra validate` 通過。
- 部署後擷取一篇文章，張數和部署前相同，`end` 那一行的 `removed_core_dumps` 是 0。

## Impact

- Affected specs: backend-photo-extraction
- Affected code:
  - Modified: apps/backend/src/extraction/naver.py, apps/backend/src/extraction/browser_cleanup.py, apps/backend/src/jobs/client.py, apps/backend/src/data_models.py, apps/backend/tests/browser_fakes.py, apps/backend/tests/flow_fakes.py, apps/backend/tests/test_browser_cleanup.py, apps/backend/tests/test_extraction_deadline.py, apps/backend/tests/test_extraction_flow.py, apps/backend/tests/test_extraction_result.py, apps/backend/tests/test_extraction_in_chromium.py, apps/backend/README.md, apps/backend/docs/README_en-US.md, apps/backend/CLAUDE.md, infra/README.md, apps/backend/pyproject.toml, apps/backend/uv.lock
  - New: none
  - Removed: none
- 部署：Backend CD（`backend-v3.2.1`）。CloudFormation 模板與其他元件不變。
- 關聯 issue：#123、#197、#200。
