## 1. API client

- [x] 1.1 修改既有需求「API client with timeout, retry, and dual-layer JSON parsing」的時限，依設計「計時器留到讀完內容才停」：
  - 測試涵蓋「回應內容一直沒傳完時視為逾時」的每一列。
  - `messages/zh-TW.json` 的 `errorTimeout` 改成「等候逾時，請稍後再試」。
  - `client.ts` 關於逾時、`statusCode` 與重送規則的註解包含「已收到狀態碼，但內容沒傳完」的情況，並寫明逾時不帶狀態碼。
  - 驗證：新測試在修改之前失敗、之後通過；`client.test.ts` 的既有測試不修改就通過。
- [x] 1.2 [after: 1.1] 同一條需求的識別碼檢查：
  - 識別碼是空字串、`.` 或 `..` 時不送出請求；測試涵蓋「識別碼會改變請求路徑時不送出請求」。
  - `hasJobStatus` 改名 `hasStatusField`，行為不變。
  - 驗證：新測試在修改之前失敗、之後通過。

## 2. 打包對話框

- [x] 2.1 修改既有需求「Download progress dialog」，依設計「對話框被關閉後立刻重新打開」：
  - 測試涵蓋「打包中連按 Escape 不會中斷打包」，包括打包結束後能正常關閉。
  - 更新 `DownloadProgress.tsx` 裡「Safari 不支援 `closedby`」的過時註解，並補一句：返回手勢可能離開相簿頁，但打包會繼續，除非之後又擷取了另一篇文章。
  - 其他兩個對話框的測試不修改就通過。
  - 驗證：新測試在修改之前失敗、之後通過。

## 3. 瀏覽器支援

- [x] 3.1 修改既有需求「M3 color theme with dark mode support」，依設計「最低瀏覽器版本取 Tailwind CSS 4 的要求」：
  - 測試確認版本清單等於規格，並以網站自己的 `vite.config.ts` 打包 `index.css`（只改成不寫出檔案與指定輸入檔），輸出裡每個以 `light-dark()` 定義的色彩 token 都有值，而且沒有 `light-dark(`。先確認這個設定檔在 Vitest 的環境裡載入得了。
  - `apps/web/CLAUDE.md` 說明最低版本寫在哪裡。
  - 驗證：把清單暫時改成都支援 `light-dark()` 的版本時，測試失敗；設定 `build.target` 前後各打包一次 `index.css`，CSS 的雜湊相同，把兩個值記在這個任務下方。
  - 結果（2026-12-23）：設定前後的 SHA-256 都是 `3564e73117e17ad76726b5955a5b199af723667903469b743e83d12205726777`（37092 字，`light-dark(` 出現 0 次）。
  - 「依 meta 與系統設定顯示亮色或暗色」要在瀏覽器觀察，證據是任務 4.1 的三種主題：建置結果已經沒有 `light-dark()`，新舊瀏覽器走的是同一段改寫後的 CSS。

## 4. 文件與整體驗證

- [x] 4.1 [after: 1.2, 2.1, 3.1] 網址檢查的檔案說明改成以共用規格為準，並驗證整個 change：
  - `apps/web/package.json` 升一次 patch：先執行 `git fetch origin --tags`，`origin/main` 的版號已經有 tag 才往上跳（目前是 1.9.3 → 1.9.4），還沒有 tag 時沿用同一個版號。和 change `disclose-anthropic-transfer-safeguard` 同一個 PR 時，只升它的那一次 minor。
  - 執行全部測試、型別檢查與格式檢查。本機缺少 LeoKit 時，型別檢查、`BlogInputForm` 的測試與完整建置以 PR 的 Web CI 結果為準；看畫面時在不提交的複本裡用假的 LeoKit 模組。
  - 在 Chrome 開啟網頁，實際提交文章、打包並在打包中連按 Esc，再切換三種主題。另外停用 JavaScript、把系統設成暗色，確認頁面仍是暗色。
  - 用 Chromium 126 到 133 的任一版開同一個頁面，打包中連按 5 次 Esc，確認對話框會重新打開。再從大圖檢視器下載單張、連按 5 次 Esc：打包對話框仍開著，ZIP 照常下載，完成後能關閉；檢視器可能一起關閉，是已知並接受的結果。
  - 把環境、版本與結果記在這個任務下方。
  - `spectra validate` 通過。
  - 結果（2026-12-24，macOS 27.3，網頁 1.10.0 的建置結果以 `vite preview` 在本機開啟，連測試環境的 API；LeoKit 用不提交的假模組代替）：
    1. Chrome 159：提交一般文章擷取到 23 張。按「下載全部」後連按 5 次 Esc，對話框一直開著（`closedby="none"`，沒有 `cancel` 與 `close` 事件），約 9 秒後顯示「打包好了」並導向 `images.zip`。完成後按一次 Esc 能關閉，焦點回到「下載全部」。另以獨立的設定檔重跑一次並存檔：ZIP 下載完成（82,896,875 位元組、23 個檔案，解壓檢查沒有錯誤）；從大圖檢視器下載單張時連按 5 次 Esc，檢視器與打包對話框都還開著。
    2. Chrome 159：系統是暗色時，「暗色」「亮色」「系統」三種主題的背景依序是 `rgb(34, 30, 24)`、`rgb(247, 243, 236)`、`rgb(34, 30, 24)`。
    3. Chromium 131.0.6778.33（Playwright 1.49.1 附的版本）：按「下載全部」後連按 5 次 Esc，瀏覽器強行關閉對話框 4 次（不能取消的 `cancel` 之後接著 `close`），每次都重新打開；`images.zip` 下載完成（82,896,875 位元組、23 個檔案，解壓檢查沒有錯誤），完成後按 Esc 能關閉。
    4. Chromium 131：從大圖檢視器下載單張、連按 5 次 Esc，打包對話框仍開著，檢視器一起關閉（已知並接受的結果）；ZIP 下載完成（1 個檔案），按「確定」能關閉。
    5. Chromium 131 停用 JavaScript 開 `/app`：系統暗色時背景是 `rgb(34, 30, 24)`，亮色時是 `rgb(247, 243, 236)`。
    6. 網頁測試 639 個通過，只有 `BlogInputForm.test.tsx` 因本機沒有 LeoKit 載入失敗；型別檢查只剩 LeoKit 相關的 3 個錯誤；格式檢查通過。這三項以 PR 的 Web CI 為準。

## 不寫自動化測試的情境

以下情境的行為沒有改變。測試用的 jsdom 不會計算 `color-scheme` 與 `light-dark()`，只能在瀏覽器觀察。

- spectra-exclude: web-app-foundation / Default follows the OS preference | 只能在瀏覽器觀察；證據是 2026-12-23 以打包後的 index.css 在 Chromium 131 與 Chrome 159 實測，以及任務 4.1。
- spectra-exclude: web-app-foundation / Meta override pins the scheme | 同上。
- spectra-exclude: web-app-foundation / Meta override pins the scheme / resolved scheme by meta content and OS preference | 同上；實測涵蓋系統亮暗與 meta 三種值的 6 種組合。
- spectra-exclude: web-app-foundation / Page follows the OS when scripts fail | 只能在瀏覽器觀察；證據是任務 4.1 停用 JavaScript 的結果。

## 封存時的提醒（不是這次 apply 的任務）

- 封存會以這次的清單覆蓋被修改需求的 `@trace`：提交之前和 `main` 原本的清單取聯集，去掉已經不存在的路徑。
- 封存會拿掉主 spec 檔尾的換行：最後一次封存之後，替 `openspec/specs/*/spec.md` 缺檔尾換行的各補一個。
