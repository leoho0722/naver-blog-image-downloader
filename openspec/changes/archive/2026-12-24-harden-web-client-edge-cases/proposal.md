## Problem

網頁有四個少見但會讓使用者卡住、或中斷下載的情況（#34、#197）：

1. **內容傳到一半停住時會一直等**：伺服器已經開始回應，但內容沒有傳完（例如行動網路斷續）。30 秒的時限在收到標頭後就停止計時，畫面會停在「打包中」或「擷取中」，關不掉。
2. **連按 Esc 會中斷打包**：Chrome 126 到 133 連按 Esc 時，瀏覽器會直接關閉對話框，這一次的 ZIP 就不會下載。規格寫的是打包中不能關閉。
3. **舊瀏覽器的顏色沒有保證**：網站在 Safari 16.4 到 17.4 能顯示顏色，是因為建置工具的預設值剛好會改寫 CSS。這個預設值會隨工具升級提高，之後可能在沒有任何警告的情況下，讓這些瀏覽器的頁面沒有顏色。
4. **識別碼是空的、`.` 或 `..` 時會查到別的路徑**：正常不會發生，但規格與程式都沒有擋。

另外有一個函式名稱與一段檔案說明和現況不符。

## Root Cause

- 逾時計時器在讀取內容之前就停止。
- 舊版 Chrome 不支援 `closedby`，又會讓連按 Esc 略過網頁的取消。先前的設計把它當成等同使用者取消而接受，和規格的「不關閉對話框」不一致。
- 最低瀏覽器版本沒有寫在專案裡。
- 百分比編碼不會處理 `.`，而瀏覽器把 `%2E` 也當成 `.`。

## Proposed Solution

- 時限改成涵蓋到讀完內容；查詢照既有規則重送，打包的建立請求只送一次。
- 打包中對話框被瀏覽器關閉時立刻重新打開，打包不中斷。
- 明列最低瀏覽器版本：Chrome 與 Edge 111、Safari 與 iOS 16.4、Firefox 128，並以測試確認建置結果。
- 識別碼是空字串、`.` 或 `..` 時直接丟出錯誤，不送出請求。
- 繁體中文的逾時訊息從「擷取逾時，請稍後再試」改成「等候逾時，請稍後再試」：它也用在打包的請求，第 1 項修好之後更容易出現在打包對話框。其他三個語系本來就沒有提到擷取，不必改。
- `hasJobStatus` 改名 `hasStatusField`（它也用在打包狀態）；網址檢查的檔案說明改成以共用規格為準。

不需要新增「取消打包」按鈕：打包超過 180 秒時後端會改成失敗，網頁輪詢也有上限，補上第 1 項之後不會再有無限等待的情況。

**版號**：Web patch（`1.9.3` → `1.9.4`）。和 change `disclose-anthropic-transfer-safeguard` 一起上線時，合併成一次 minor（`1.10.0`）。

## Success Criteria

- Web 全部測試、型別檢查與格式檢查通過；新測試在修改之前失敗、之後通過。
- 打包 `index.css` 得到的 CSS 沒有 `light-dark(`，而且和設定最低版本之前的輸出相同。
- 在 Chrome 實際打包一次：打包中連按 Esc 對話框不關閉，ZIP 正常下載；亮色、暗色與跟隨系統三種主題都正常。目前的 Chrome 在修改之前就不會關閉，所以另外用 Chromium 126 到 133 的任一版確認會重新打開。
- `spectra validate` 通過。

## Impact

- Affected specs: web-app-foundation, web-download-flow
- Affected code:
  - Modified: apps/web/src/lib/api/client.ts, apps/web/src/lib/api/photos.ts, apps/web/src/lib/hooks/use-modal-dialog.ts, apps/web/src/components/download/DownloadProgress.tsx, apps/web/src/lib/services/url-validator.ts, apps/web/src/lib/i18n/messages/zh-TW.json, apps/web/vite.config.ts, apps/web/src/__tests__/lib/api/client.test.ts, apps/web/src/__tests__/components/download/DownloadProgress.test.tsx, apps/web/src/__tests__/test-utils/dialog.ts, apps/web/CLAUDE.md, apps/web/package.json
  - New: apps/web/browser-targets.ts, apps/web/src/__tests__/build/browser-support.test.ts
  - Removed: none
- 部署：Web CD。後端與模板不變。
- 關聯 issue：#34、#197。
