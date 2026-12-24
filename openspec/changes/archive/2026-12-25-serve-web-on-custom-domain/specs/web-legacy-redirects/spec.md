## MODIFIED Requirements

### Requirement: SPA fallback for direct URL entry on GitHub Pages

`deploy-pages.yml` workflow SHALL 把 `apps/web/dist/index.html` 複製成 Pages artifact 裡的 `404.html`。GitHub Pages 收到不符合任何靜態檔案的路徑時，SHALL 回傳 `404.html`（也就是 SPA 的入口），讓 React Router 在瀏覽器端接手並顯示對應的路由（包含舊路徑的轉址）。SPA 處理的任何路徑，使用者 SHALL NOT 看到 GitHub Pages 預設的 404 頁面。

#### Scenario: Direct URL for a legacy intro path triggers redirect

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change serve-web-on-custom-domain 任務 3.4。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** 使用者直接開啟 `https://naver-blog.leoho.app/intro/mobile`（不是在網站內點選）
- **THEN** GitHub Pages 回傳 `404.html`，SPA 載入，React Router 對應到 `/intro/mobile` 的轉址路由，網址換成 `/` 並顯示 `LandingPage`；使用者不會看到 GitHub 預設的 404 頁面

#### Scenario: Direct URL for legacy /web/app triggers redirect

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change serve-web-on-custom-domain 任務 3.4。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** 使用者直接開啟 `https://naver-blog.leoho.app/web/app`
- **THEN** GitHub Pages 回傳 `404.html`，SPA 載入，React Router 對應到 `/web/app` 路由，`<Navigate replace to="/app" />` 把網址換成 `/app`，並顯示 `HomePage`

#### Scenario: Unknown path renders custom NotFoundPage

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change serve-web-on-custom-domain 任務 3.4。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** 使用者直接開啟 `https://naver-blog.leoho.app/nonexistent`
- **THEN** GitHub Pages 回傳 `404.html`，SPA 載入，React Router 對應到 `*` 路由，並在 `PublicLayout` 裡顯示自訂的 `NotFoundPage`；使用者不會看到 GitHub 預設的 404 頁面
