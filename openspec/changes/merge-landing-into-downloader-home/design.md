## Context

`apps/web/src/routes.tsx` 有兩個版面：`PublicLayout` 放介紹頁（`/`）、隱私權政策（`/privacy`）與 404 頁面，`AppLayout` 放下載器（`/app`）與相簿（`/app/gallery/:blogId`）。舊網址以 `<Navigate replace>` 轉址，站內連結的路徑寫死在各元件裡。

相簿的照片只存在記憶體，直接開啟相簿網址時會退回下載器。`unify-landing-in-apps-web` 的「舊 URL 相容策略分類」因此規定：舊的相簿網址不帶 `blogId`，直接轉到下載器。這次沿用這條規則。

隱私權政策的連結目前只在 `PublicLayout` 的頁尾，下載器沒有。

## Goals / Non-Goals

**Goals:**

- 打開 `/` 就能貼網址下載，往下捲動就能看到介紹。
- 以前能用的網址都不會變成 404 頁面。
- 首頁找得到隱私權政策。

**Non-Goals:**

- 不改寫介紹文字，也不重新設計功能卡，只搬位置並移除不需要的按鈕。
- 不改下載器本身的版面與擷取流程，也不改歡迎卡。
- 不改 API 的呼叫位置；「Web 以 `/api` 呼叫 API」另開 change。
- 不讓相簿網址可以直接開啟。

## Decisions

### 下載器與介紹內容合併在根路徑

**Supersedes**: unify-landing-in-apps-web / URL 結構 /intro/* 與 /app/*

`/` 由 `AppLayout` 顯示 `HomePage`，下載器在上方，介紹區塊在下方。原本的結構為多個平台預留路徑，行動版移除後只剩一個下載器，不需要兩個頁面。

下載器維持現在的高度（至少 78vh），所以打開時主要看到的仍是輸入框。

### 介紹內容改成首頁的區塊元件

`LandingPage` 的內容搬到 `components/intro/IntroSection.tsx`，由 `HomePage` 顯示在下載器之後，再接 `IntroFooter`。標題從 `h1` 改成 `h2`，因為它不再是頁面的主標題；移除主要按鈕與 `intro.root.cta`；下載器的標題改成 `h1`，讓首頁仍有主標題；分頁標題改由 `HomePage` 以 `appTitle` 設定，跟著語系切換。

區塊放在 `HomePage` 而不是 `AppLayout`，相簿才不會出現介紹內容，頁尾也不會和相簿底部固定的選取工具列重疊。

首次造訪時，`HomePage` 只顯示歡迎卡，介紹區塊與頁尾和下載器一起在關閉後出現。擷取進行中介紹區塊保持顯示，避免版面突然變短。

### 相簿路徑改成 /gallery/:blogId

`/app` 移除後，相簿跟著下載器放在根路徑底下。

### 所有舊路徑都轉到首頁

`/app` 和其他舊路徑都直接轉到 `/`，不經過第二次轉址。舊的介紹頁路徑也轉到 `/` 的頂端，不捲動到介紹區塊。

### 404 頁面只留回首頁

「前往下載器」和「回首頁」會到同一頁，所以刪除第二顆按鈕與 `notFound.ctaWebApp`。

### 開啟新頁面時捲回頂端

實作時在瀏覽器發現：換頁會沿用原本的捲動位置。首頁變長後，擷取中往下看介紹，完成後開啟的相簿會停在中段；頁尾的隱私政策連結也一樣。所以在所有路由外面加一層 `ScrollToTopOutlet`，開啟新頁面或轉址時捲到頂端，按上一頁時不處理，由瀏覽器還原位置。

不使用 React Router 的 `ScrollRestoration`：它會把捲動位置寫進 `sessionStorage`，隱私政策就要跟著說明，而這裡只需要捲回頂端。

### 404 頁面離開時還原分頁標題

相簿不設定分頁標題，沿用 `index.html` 的標題，所以 404 頁面改用 `usePageMeta`，離開時還原，不會把 404 的標題留給其他頁面。說明文字也從「選擇繼續的方向」改成回首頁，因為只剩一顆按鈕。

## Implementation Contract

| 路徑 | 結果 |
| --- | --- |
| `/` | `AppLayout` 裡的 `HomePage`：下載器、`IntroSection`、`IntroFooter` |
| `/gallery/:blogId` | `AppLayout` 裡的 `GalleryPage`；沒有結果時退回 `/` |
| `/privacy` | `PublicLayout` 裡的 `PrivacyPolicyPage` |
| `/app`、`/app/web`、`/web/app`、`/web`、`/intro/web`、`/intro/mobile` | 轉到 `/` |
| `/app/gallery/:blogId`、`/app/web/gallery/:blogId`、`/web/app/gallery/:blogId` | 轉到 `/`，不帶 `blogId` |
| 其他 | `PublicLayout` 裡的 `NotFoundPage` |

站內連結：兩個版面頁首的網站名稱、相簿的返回與退回、404 頁面的按鈕都到 `/`；擷取完成後到 `/gallery/:blogId`。

版號：`apps/web/package.json` 從 1.11.0 升到 1.12.0（使用者可見的行為變更）。

驗收：`apps/web` 的 Vitest、格式檢查與型別檢查通過；本機因缺少 LeoKit 跑不了的測試與建置由 CI 執行；部署後以 Chrome 確認正式網站。

範圍外：`infra/`、後端與 `.github/` 都不改。

## Risks / Trade-offs

- [使用者沒發現下方有介紹內容] → 可以接受；首頁的主要用途是下載，下載器高度 78vh，多數螢幕會露出介紹區塊的開頭，實際畫面在任務 2.2 確認。
- [擷取進行中按了頁尾的隱私政策] → 擷取狀態存在全域 store，離開首頁不會清掉；任務 1.2 以測試確認回到首頁後仍能進到相簿。
- [漏改寫死的 `/app` 路徑] → 轉址會讓連結仍可使用，但多跳一次；以搜尋確認只剩舊路徑的轉址。

## Migration Plan

合併後由 Web CD 部署 1.12.0。需要退回時，還原這次的 commit 並升版號重新部署；不涉及資料或 API。
