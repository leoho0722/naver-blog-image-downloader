## Problem

一般任務（Python 擷取）遇到「圖片檔名帶有一長串數字」的文章時，擷取 worker 在瀏覽器擷取完成之後把照片函式的 2048 MB 記憶體用完（Lambda 回報 `Runtime.OutOfMemory`）。任務停在 `processing`，480 秒後才收斂成 `failed`，訊息是「照片擷取逾時，請重新提交文章。」，使用者下載不到這篇文章的照片（#125）。

- **重現**：在測試環境以一般任務送出 `https://blog.naver.com/14bogang/224508317507`。2026-12-19 實測（任務 `18d619bb-b581-4fca-a857-5977cd6bf84d`）：14.1 秒用完 2048 MB，480 秒後 `failed`。
- **已知會發生的文章**（#98 記下，2026-12-10 起在測試環境反覆重現）：`14bogang/224508317507`、`2min_love/224498167361`、`arium_log/224501487613`、`cookie360/224504284827`。
- **正式環境**（實測，日誌只保留 7 天）：2026-12-09 到 12-16 有 7 個任務用完記憶體，其中 2 個是 Claude Code 自己送的測試文章；2026-12-13 07:06 到 12-20 有 job_id 的 30 個擷取任務裡，4 個用完記憶體（2 個是自己送的）。樣本少，只能說明「正式環境確實會發生」。

同一段計算還有兩個使用者看不到、但資料是錯的問題：

- `failure_downloads` 算錯：檔名都抓不到數字時，失敗張數等於全部張數（依程式推斷：`b_melda/224502579003` 的檔名都抓不到數字，擷取到 111 張時失敗也會記成 111 張；沒有讀回任務文件確認）；抓到的數字沒有大到用完記憶體時（例如 `IMG_20261120_172811.jpg` 抓到 172811），失敗張數會是十幾萬。Web 只把這個欄位存進狀態，沒有畫面顯示它。
- 圖片順序可能和文章不同：檔名數字不是遞增時，圖片會依這些數字重排，抓不到數字的圖片被排到最後。

## Root Cause

`apps/backend/src/extraction/naver.py` 的 `download_images_from_naver_blog` 假設「圖片檔名裡的數字就是它在文章裡的序號」：

1. 關閉瀏覽器之後，用 `[/_](\d+)\.(jpg|jpeg|png|gif)` 從每個圖片網址抓一個數字，取最大值當應有張數（`expected_total`），再建立 `set(range(1, expected_total + 1))` 算出缺了哪些序號，當成失敗張數。抓不到任何數字時，失敗張數直接設成應有張數。
2. `_sort_urls_by_number` 用同一條規則抓數字，數字不是遞增時就依數字重排，抓不到數字的排到最後。

手機相機、截圖與 KakaoTalk 的檔名帶的是時間戳，不是序號。4 篇文章抓到的最大數字是 1,795,580,883,373（`900_1795580883373.jpg`）、1,796,010,059,443、1,738,394,846,579 與 165,701,910（`KakaoTalk_20261204_165701910.jpg`），第 1 步的集合大到任何 Lambda 記憶體設定都放不下。2026-12-20 在本機 2 GB 容器實測：直接呼叫 `download_images_from_naver_blog` 擷取 `14bogang` 被記憶體上限中止；只執行 `set(range(1, 165701910 + 1))` 也被中止。

這個假設來自 2026-03-22 的舊擷取方式：當時逐張點開圖片彈窗取網址，順序會亂、也會漏抓，所以 commit `d67ea1f` 依檔名序號排序並檢查缺漏。同一天 commit `c5284fa` 改成直接讀圖片元素的屬性，網址本來就是文章順序，也移除了點彈窗與補抓，但排序與缺漏計算留了下來。

## Proposed Solution

不再從檔名推算任何東西，張數與順序只依頁面上找到的圖片元素決定：

- 依文件順序（就是文章裡的順序）逐一讀取圖片元素的網址，去除重複的網址時保留第一次出現的位置，不再依檔名數字排序（刪除 `_sort_urls_by_number`）。
- `successful_downloads` 是去重後的網址數，`failure_downloads` 是讀不到可用網址的元素數，`total_images` 是兩者相加。這三個數字都不依賴檔名，所以不會再建立與檔名數字一樣大的集合，也不會算出錯的失敗張數。

這是移除根本原因的修正，不是緩解：會用完記憶體的計算整段刪除。張數與順序的規則細節與取捨寫在 design.md。版號：後端 patch（`3.0.6` → `3.0.7`）。

## Success Criteria

- 新的擷取結果測試（以假的 Playwright 直接呼叫 `download_images_from_naver_blog`）全部通過：檔名帶時間戳的圖片照常回傳、張數正確；網址維持文件順序；讀不到網址的元素算進 `failure_downloads`；重複的網址只算一次。在 devcontainer 執行後端的全部 unittest 與 ruff 都通過。
- 本機 2 GB 容器（後端映像）直接呼叫 `download_images_from_naver_blog('https://blog.naver.com/14bogang/224508317507')` 正常回傳 12 個網址，不再被記憶體上限中止（修正前實測 exit 137）。
- 部署到測試環境後，經測試 API 以一般任務送出上述 4 篇文章，都在 480 秒內變成 `completed`，照片數分別是 12、20、18、39 張（2026-12-19 在 Lambda 上只跑瀏覽器步驟的實測張數；作者之後改過文章時，以驗收當下重新量的張數為準並記錄），每篇回傳的照片順序和文章裡的順序一致（對照頁面開頭與結尾幾張，或對照同一篇文章的 AI 任務結果），照片函式的日誌沒有 `Runtime.OutOfMemory`。
- 正式環境部署後，以一般任務送出 `14bogang/224508317507`，變成 `completed`、12 張（或驗收當下重新量的張數），照片順序和文章一致。

## Impact

- Affected specs: backend-photo-extraction
- Affected code:
  - Modified: apps/backend/src/extraction/naver.py, apps/backend/src/data_models.py, apps/backend/tests/test_browser_cleanup.py, apps/backend/CLAUDE.md, apps/backend/README.md, apps/backend/docs/README_zh-TW.md, apps/backend/docs/README_en-US.md, apps/backend/pyproject.toml, apps/backend/uv.lock
  - New: apps/backend/tests/browser_fakes.py, apps/backend/tests/test_extraction_result.py
  - Removed: none
