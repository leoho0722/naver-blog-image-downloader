## 1. 首頁、路由與連結

- [x] 1.1 依決策「介紹內容改成首頁的區塊元件」，完成需求「Product landing page at /」、「Landing page i18n for four locales」與「Privacy link in IntroFooter」：`HomePage` 在下載器下方依序顯示 `IntroSection` 與 `IntroFooter`，歡迎卡關閉前兩者都不顯示，介紹區塊裡沒有連結，四個語系都沒有 `intro.root.cta`。先新增 `apps/web/src/__tests__/components/intro/IntroSection.test.tsx`，並更新 `pages/HomePage.test.tsx` 與 `lib/i18n/intro-parity.test.ts`，加上 `spectra-scenario` 標記並確認先失敗；驗證：這三個測試檔通過。`LandingPage` 在 1.2 路由改完後才刪除。
- [x] 1.2 [after: 1.1] 依決策「下載器與介紹內容合併在根路徑」、「相簿路徑改成 /gallery/:blogId」、「所有舊路徑都轉到首頁」與「404 頁面只留回首頁」，完成需求「React Router v7 routing with two routes」、「Legacy URL redirects via React Router Navigate」、「No redirect for deep links that require SPA state」、「Two-layer layout separation」、「NotFoundPage as a first-class page」與「Empty gallery state」：`/` 顯示首頁、`/gallery/:blogId` 顯示相簿、九個舊路徑都轉到 `/`、站內連結不再使用 `/app`、404 頁面只有一顆按鈕且四個語系都沒有 `notFound.ctaWebApp`，並刪除 `LandingPage` 與它的測試。先更新 `routes.test.tsx`、`pages/HomePage.test.tsx`、`pages/GalleryPage.test.tsx`、`components/layout/AppLayout.test.tsx` 與 `lib/i18n/intro-parity.test.ts`，加上 `spectra-scenario` 標記並確認先失敗，其中包含「擷取中離開首頁，完成後回到首頁仍進到相簿」；驗證：這些測試檔通過，並以 `git grep -n '/app' -- apps/web/src` 逐處確認只剩舊路徑的轉址與它的測試、說明。

## 2. 收尾檢查

- [x] 2.1 [after: 1.2] 完成需求「Build-time app version injection」在新路徑的顯示，把 `apps/web/package.json` 升到 1.12.0；驗證：`apps/web` 的全部 Vitest、格式檢查與型別檢查通過，只因本機缺少 LeoKit 而失敗的項目由 CI 確認。
- [x] 2.2 [after: 1.2] 以本機 dev server 與 Chrome 確認需求「Landing page theme and responsive design」：首頁的下載器、介紹區塊與頁尾，以及 404 頁面，在桌面與 375 像素寬、亮色與暗色主題都沒有重疊或左右捲動；驗證：檢查每種組合的截圖，畫面因缺少 LeoKit 無法在本機顯示時，改在 3.2 確認並記下原因。
  - spectra-exclude: web-landing / Dark theme applies M3 tokens | 只能以實際瀏覽器的畫面確認顏色與版面
  - spectra-exclude: web-landing / Narrow viewport stacks feature cards | 只能以實際瀏覽器的畫面確認顏色與版面
- [x] 2.3 [after: 1.2] `openspec/specs/web-legacy-redirects/spec.md` 的 Purpose 寫明所有舊路徑都轉到 `/`，`openspec/specs/web-landing/spec.md` 的 Purpose 寫明介紹內容是首頁 `/` 下載器下方的區塊，不再提到獨立頁面與主要按鈕；驗證：檢查 Purpose 內容和 delta spec 一致。Purpose 不在 delta spec 的範圍，封存時不會自動更新。

## 3. 部署與確認

- [x] 3.1 [after: 2.1, 2.2, 2.3] 合併 PR 並由 Web CD 部署 1.12.0；驗證：`web-v1.12.0` tag 存在，正式網站頁首顯示 `v1.12.0`。
- [x] 3.2 [after: 3.1] 確認需求「正式網站以自訂網域提供」與「SPA fallback for direct URL entry on GitHub Pages」在正式環境成立；驗證：以 Chrome 開啟 `/`、`/app`、`/intro/mobile`、`/web/app`、`/app/gallery/abc123def456` 與 `/nonexistent`，得到 spec 寫的頁面與網址，從 `/` 完成一次擷取並進到 `/gallery/:blogId`，舊網址的首頁與 `/app` 最後都停在 `https://naver-blog.leoho.app/`。
  - spectra-exclude: web-app-foundation / 從自訂網域載入網站 | 只能在部署後的真實環境觀察
  - spectra-exclude: web-app-foundation / 舊網址轉到自訂網域 | 只能在部署後的真實環境觀察
  - spectra-exclude: web-app-foundation / 舊網址轉到自訂網域 / 轉址前後的網址 | 只能在部署後的真實環境觀察
  - spectra-exclude: web-legacy-redirects / Direct URL for a legacy intro path triggers redirect | 只能在部署後的真實環境觀察
  - spectra-exclude: web-legacy-redirects / Direct URL for legacy /web/app triggers redirect | 只能在部署後的真實環境觀察
  - spectra-exclude: web-legacy-redirects / Unknown path renders custom NotFoundPage | 只能在部署後的真實環境觀察
