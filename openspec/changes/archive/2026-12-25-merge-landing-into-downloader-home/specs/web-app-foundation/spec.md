## MODIFIED Requirements

### Requirement: React Router v7 routing with two routes

網站 SHALL 使用 React Router v7 的 `createBrowserRouter`。路由 SHALL 分在兩個版面元件底下：`PublicLayout` 放隱私權政策與 404 頁面，`AppLayout` 放首頁（下載器與介紹內容）與相簿。路由器的 `basename` SHALL 是 `import.meta.env.BASE_URL`，讓路徑自動跟著部署的路徑前綴。

可以開啟的路徑 SHALL 是：

- `/`：在 `AppLayout` 裡顯示 `HomePage`
- `/gallery/:blogId`：在 `AppLayout` 裡顯示 `GalleryPage`
- `/privacy`：在 `PublicLayout` 裡顯示 `PrivacyPolicyPage`

不符合任何路由的路徑 SHALL 由 `*` 路由在 `PublicLayout` 裡顯示 `NotFoundPage`。

`web-legacy-redirects` 列出的舊路徑（例如 `/app` 與 `/intro/web`）SHALL 只有轉址，不顯示任何頁面；沒有列出的路徑仍由 `*` 路由處理。`LandingPage`、`IntroRootPage`、`IntroWebPage` 與 `IntroMobilePage` SHALL NOT 存在。

舊路徑的轉址 SHALL 依 `web-legacy-redirects` 的規定定義。

#### Scenario: Navigate to web app home

- **WHEN** 使用者開啟 `/`
- **THEN** `AppLayout` 裡顯示 `HomePage`

#### Scenario: Navigate to privacy policy page

- **WHEN** 使用者開啟 `/privacy`
- **THEN** `PublicLayout` 裡顯示 `PrivacyPolicyPage`

#### Scenario: Navigate to gallery with blogId after in-app fetch

- **GIVEN** 使用者在 `HomePage` 剛擷取完 `blogId` 是 `abc123def456` 的文章
- **WHEN** `HomePage` 呼叫 `navigate("/gallery/abc123def456", { state: { fetchResult, jobId } })`
- **THEN** `AppLayout` 裡顯示 `GalleryPage`，並列出這篇文章的照片

#### Scenario: Direct deep-link to gallery without state

- **GIVEN** 分頁裡沒有任何擷取結果
- **WHEN** 使用者直接開啟 `/gallery/abc123def456`（重新整理、外部連結或新分頁）
- **THEN** `GalleryPage` 發現沒有結果，立即導到 `/`，使用者可以在 `HomePage` 重新貼上網址

#### Scenario: Navigate to a removed intro path

- **WHEN** 使用者開啟 `/intro/web` 或 `/intro/mobile`
- **THEN** 瀏覽器以 `replace` 轉到 `/`，不顯示 `NotFoundPage`

#### Scenario: Navigate to unknown route

- **WHEN** 使用者開啟 `/something-that-does-not-exist`
- **THEN** `PublicLayout` 裡顯示 `NotFoundPage`

#### Scenario: Router basename tracks Vite base path

- **WHEN** 建置時的 `VITE_BASE_PATH` 是 `/naver-blog-image-downloader/`
- **THEN** `createBrowserRouter` 使用 `basename: "/naver-blog-image-downloader/"`，所有路由都以這個前綴解析

### Requirement: Build-time app version injection

Vite 的建置設定 SHALL 定義全域常數 `__APP_VERSION__`，值是建置時 `apps/web/package.json` 的 `version`，並有 TypeScript 宣告把它的型別標成 `string`。`AppLayout` 的頁首 SHALL 在網站名稱旁以 `v<semver>` 顯示版號，使用較不顯眼的樣式（`text-xs`、`color-on-surface-variant`），`AppLayout` 底下的每一頁都看得到。

#### Scenario: Version displayed in AppLayout header

- **WHEN** 使用者開啟 `AppLayout` 底下的任何頁面（例如 `/` 或 `/gallery/:blogId`）
- **THEN** 頁首以 `v<semver>` 的格式顯示目前版號（例如 `v1.2.0`）

#### Scenario: Version matches package.json

- **WHEN** `apps/web/package.json` 有 `"version": "1.2.0"`
- **THEN** 頁首顯示 `v1.2.0`

### Requirement: Two-layer layout separation

網站 SHALL 在 `apps/web/src/components/layout/` 定義兩個版面元件：

- `PublicLayout`：用於隱私權政策與 404 頁面，結構 SHALL 是 `<IntroNav /> <main><Outlet /></main> <IntroFooter />`。主題與語言 SHALL 來自 `useSettingsStore`，不自行管理主題狀態。`PublicLayout` SHALL 不帶任何 props 渲染 `<IntroNav />`，也 SHALL NOT 呼叫 `useMatches` 尋找路由提供的頁內連結。
- `AppLayout`：用於首頁與相簿（`/` 與 `/gallery/:blogId`）。

兩個版面頁首的網站名稱 SHALL 都連到 `/`。

#### Scenario: PublicLayout renders child route

- **WHEN** 網址符合 `/privacy` 這類子路由
- **THEN** `PublicLayout` 依序渲染 `<IntroNav />`、`<main>` 裡的對應頁面與 `<IntroFooter />`

#### Scenario: PublicLayout renders no anchor navigation

- **WHEN** 顯示任何 `PublicLayout` 頁面
- **THEN** 頁首只有網站名稱連結與主題、語言控制項，沒有 `href` 以 `#` 開頭的頁內連結

#### Scenario: AppLayout header brand links to app root

- **WHEN** 使用者在 `AppLayout` 底下的任何頁面按頁首的網站名稱
- **THEN** 瀏覽器導到 `/`，顯示 `HomePage`

#### Scenario: PublicLayout 的網站名稱連到首頁

- **WHEN** 使用者在 `PublicLayout` 底下的任何頁面按頁首的網站名稱
- **THEN** 瀏覽器導到 `/`，顯示 `HomePage`

#### Scenario: Both layouts share theme and locale state

- **WHEN** 使用者在 `PublicLayout` 的頁面把主題從亮色切換成暗色
- **THEN** 移到 `AppLayout` 的頁面後仍是暗色，不必再切換一次

### Requirement: NotFoundPage as a first-class page

`NotFoundPage` SHALL 在 `PublicLayout` 裡渲染，並包含：

- 使用 `var(--font-display)` 的大型 `404` 數字
- 搭配數字的 lucide 圖示（例如 `MapPinOff` 或 `SearchX`）
- 來自 i18n 鍵 `notFound.title` 與 `notFound.desc` 的標題與說明
- 一個連結按鈕，到 `/`，文字來自 `notFound.ctaHome`
- 響應式版面：窄螢幕不會左右捲動

頁面的視覺 SHALL 和首頁的介紹區塊一致，SHALL NOT 只是簡單的佔位內容。頁面 SHALL NOT 有連到行動版介紹頁的按鈕，任何語系檔 SHALL NOT 有 `notFound.ctaMobileIntro` 或 `notFound.ctaWebApp`。

#### Scenario: NotFoundPage renders under PublicLayout

- **WHEN** 使用者開啟 `/nonexistent` 這類不存在的路徑
- **THEN** `PublicLayout` 裡顯示 `NotFoundPage`，有 404 數字、圖示、標題、說明與剛好一個連結按鈕

#### Scenario: NotFoundPage "Go home" CTA navigates to root

- **WHEN** 使用者在 `NotFoundPage` 按 `notFound.ctaHome` 的按鈕
- **THEN** 瀏覽器導到 `/`，顯示 `HomePage`

#### Scenario: NotFoundPage has no mobile intro CTA

- **WHEN** 以任何語系顯示 `NotFoundPage`
- **THEN** 沒有連到 `/intro/mobile` 的按鈕，也沒有 `notFound.ctaMobileIntro` 的文字

### Requirement: 正式網站以自訂網域提供

正式網站 SHALL 以 `https://naver-blog.leoho.app/` 提供，而且 SHALL 只以 HTTPS 提供內容。舊網址 `https://leoho0722.github.io/naver-blog-image-downloader/` 底下的路徑 SHALL 轉到新網址的相同路徑。

#### Scenario: 從自訂網域載入網站

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change merge-landing-into-downloader-home 任務 3.2（顯示首頁）、serve-web-on-custom-domain 任務 3.2 與 3.3（憑證與資源載入）。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** 使用者開啟 `https://naver-blog.leoho.app/`
- **THEN** 瀏覽器顯示 `HomePage`（首次造訪先顯示歡迎卡），憑證對這個網域有效，網站自己的 JS 與 CSS 都從 `https://naver-blog.leoho.app/assets/` 成功載入

#### Scenario: 舊網址轉到自訂網域

<!-- 只能在真實環境驗證，沒有自動化測試；範例表的組合也是。證據：change merge-landing-into-downloader-home 任務 3.2。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** 使用者開啟舊網址底下的路徑
- **THEN** 瀏覽器轉到自訂網域的相同路徑，並顯示對應的頁面；這個路徑在 `web-legacy-redirects` 有轉址時，最後停在轉址目的地

##### Example: 轉址前後的網址

| 開啟的網址 | 最後的網址 |
| --- | --- |
| `https://leoho0722.github.io/naver-blog-image-downloader/` | `https://naver-blog.leoho.app/` |
| `https://leoho0722.github.io/naver-blog-image-downloader/app` | `https://naver-blog.leoho.app/` |
