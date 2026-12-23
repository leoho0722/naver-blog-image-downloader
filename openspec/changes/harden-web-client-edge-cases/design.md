## Context

相關的既有決定（以 `spectra decisions` 查詢）：

- `web-modern-platform-refresh`（2026-11-26）的「打包進行中阻擋 Esc：closedby="none" 加 cancel 攔截」：維持，這次只補上兩者都擋不住的情況。同一份 design 的 Risks 曾把「連按 Esc 直接關閉」當成等同取消而接受；規格寫的是打包中不關閉，這次改成符合規格。
- 同一個 change 的「色彩 token 改用 light-dark() 並以 --color-scheme 處理非色彩分支」與「以 color-scheme meta 取代 html.dark class」：維持，規格只補寫怎麼做到。

2026-12-23 的查證結果：

- 連按 5 次 Esc：Chromium 131 在第 3 次關閉對話框；加上重新打開之後，5 次都維持開啟，打包結束後 Esc 正常關閉。Chrome 159 修改前後都維持開啟。
- 有 CloseWatcher 而沒有 `closedby` 的版本，依 MDN browser-compat-data 8.1.14，只有以 Chromium 126 到 133 為基礎的瀏覽器（Chrome、Edge、Opera、Samsung Internet、Android WebView）。Chrome 以外沒有實測。
- 內容停住：Chromium 131 與 Chrome 159 修改前都一直等；計時器留到讀完內容後，都以逾時結束。
- 正式網站現在的 CSS 裡 `light-dark(` 是 0 個。明列版本之後，建置出的 CSS 與修改前相同；把版本提高到都支援 `light-dark()` 時，輸出會變成 23 個 `light-dark(`，沒有任何警告。
- `.`、`..`、`%2E%2E`、`.%2e` 都會被瀏覽器改成同一層或上一層路徑，所以只能不送出。

## Goals / Non-Goals

**Goals:**

- 任何一次請求最多等 30 秒就有結果。
- 打包中不會因為按鍵中斷。
- 支援的瀏覽器寫在專案裡，並由測試看守。

**Non-Goals:**

- 不加取消打包的按鈕，也不把失敗畫面的「關閉」改成「重試」：關閉之後相簿與選取都還在，再按一次下載就是重試。
- 不為每個顏色手寫替代值：建置時已經改寫。`pnpm dev` 不會改寫，舊瀏覽器要用 `pnpm preview` 測。
- 不特別處理 Android 的返回手勢，兩種情況都沒有實機確認：
  - Chromium 134 以上支援 `closedby`，返回手勢會離開相簿頁；打包的輪詢會繼續，完成時仍會下載。
  - Chromium 126 到 133 的返回手勢和 Esc 走同一條路，對話框會重新打開，打包結束之前無法用返回手勢離開。

## Decisions

### 計時器留到讀完內容才停

成功回應的內容被自己的計時器中止時，包成逾時錯誤並照既有規則重送。錯誤回應的內容讀不完時，仍依狀態碼處理，因為狀態碼已經足以決定顯示什麼。其他讀取錯誤照舊原樣丟出、不重送：例如成功回應的內容傳到一半斷線，會得到 `TypeError`，立刻失敗，使用者關閉之後可以再按一次下載。

判斷是不是自己的計時器中止的，看 `controller.signal.aborted`，不看例外的名稱：各瀏覽器中止讀取時丟出的例外不一定相同。

### 對話框被關閉後立刻重新打開

共用的 `useModalDialog` 加一個選用的 `shouldReopen`：關閉後先詢問，回答「是」就重新打開，不通知元件。只有打包對話框使用，另外兩個對話框不變。重新打開時淡入動畫會再播一次，約 0.3 秒。

不採用「記住狀態、關閉後另外顯示提示」：使用者要多一個步驟才能回到原本的畫面。

### 最低瀏覽器版本取 Tailwind CSS 4 的要求

它同時滿足主題切換用到的 `:has()`（Firefox 121）。清單放在獨立的檔案，測試才能拿它和規格比對，型別檢查也不必牽連整份建置設定。

打包 `index.css` 的測試使用網站自己的 `vite.config.ts`，只改成不寫出檔案與指定輸入檔。這樣之後有人改了其他設定（例如 `cssTarget` 或 `cssMinify`）讓輸出留下 `light-dark()` 時，測試也會失敗；另用一份設定打包就看不到。

## Implementation Contract

- **看得到的行為**：spec 的情境與範例表。正常使用時畫面與流程不變。
- **介面**：`useModalDialog` 多一個選用參數；API client 的函式與錯誤型別不變。
- **範圍內**：`apps/web` 的 API client、打包對話框、建置設定與對應的測試、說明。
- **範圍外**：後端、模板與版面。文案只改繁體中文的一句逾時訊息。

## Risks / Trade-offs

- [30 秒涵蓋內容之後，很慢的網路可能在內容傳完之前逾時] → 回應是小的 JSON，不含照片或 ZIP；查詢逾時會自動重送。
- [從大圖檢視器下載單張時，在 Chromium 126 到 133 連按 Esc] → 重新打開的打包對話框會和大圖檢視器歸在同一組，之後再按 Esc 可能把檢視器一起關閉。打包與下載不受影響，關閉檢視器也不會遺失資料，所以接受；不讓檢視器也重新打開，否則使用者關不掉它。
- [Safari 16.4 到 17.4 與 Firefox 128 沒有實機測試] → 依據是色彩切換只用到自訂屬性、`:has()` 與 media query，這些版本都支援。背景紋理的濃淡另外用 `@container style()`，Safari 18 與 Firefox 151 之前會維持亮色的淡紋理，不影響閱讀；這和現在相同。

## Migration Plan

合併後由 Web CD 部署。要復原時還原 commit 並再升一次 patch。
