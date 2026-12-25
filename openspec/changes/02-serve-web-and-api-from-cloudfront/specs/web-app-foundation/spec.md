## ADDED Requirements

### Requirement: 正式網站以同一個網域呼叫 API

正式網站的所有 API 請求 SHALL 送到 `https://naver-blog.leoho.app/api/` 底下，SHALL NOT 直接連到 API Gateway 的網址。建置結果的檔案 SHALL NOT 含有 `execute-api` 網址。

#### Scenario: 完成一次擷取與下載

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change 02-serve-web-and-api-from-cloudfront 任務 3.3。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** 使用者在 `https://naver-blog.leoho.app/` 擷取一篇公開文章，並下載 ZIP
- **THEN** 送出任務、查詢狀態與打包的請求都送到 `https://naver-blog.leoho.app/api/`，沒有 CORS 預檢，也沒有請求送到 `execute-api` 網址

#### Scenario: 建置結果不含 API Gateway 網址

- **WHEN** Web CD 建置正式網站，而產生的任何檔案含有 `execute-api`
- **THEN** 建置失敗，不發布網站

## RENAMED Requirements

FROM: `### Requirement: Vite base path for GitHub Pages root deployment`
TO: `### Requirement: Vite base path for root deployment`

## MODIFIED Requirements

### Requirement: React Router v7 routing with two routes

網站 SHALL 使用 React Router v7 的 `createBrowserRouter`。路由 SHALL 分在兩個版面元件底下：`PublicLayout` 放隱私權政策與 404 頁面，`AppLayout` 放首頁（下載器與介紹內容）與相簿。路由器的 `basename` SHALL 是 `import.meta.env.BASE_URL`，讓路徑自動跟著部署的路徑前綴。

可以開啟的路徑 SHALL 是：

- `/`：在 `AppLayout` 裡顯示 `HomePage`
- `/gallery/:blogId`：在 `AppLayout` 裡顯示 `GalleryPage`
- `/privacy`：在 `PublicLayout` 裡顯示 `PrivacyPolicyPage`

不符合任何路由的路徑 SHALL 由 `*` 路由在 `PublicLayout` 裡顯示 `NotFoundPage`。

路由 SHALL NOT 包含任何舊路徑的轉址；`/app`、`/web` 與 `/intro/` 底下的舊路徑和其他不存在的路徑一樣，顯示 `NotFoundPage`。`LandingPage`、`IntroRootPage`、`IntroWebPage` 與 `IntroMobilePage` SHALL NOT 存在。

在網站內開啟新頁面時，頁面 SHALL 從頂端開始顯示。按上一頁、下一頁時 SHALL NOT 強制捲回頂端，由瀏覽器還原原本的位置。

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
- **THEN** 網址不變，`PublicLayout` 裡顯示 `NotFoundPage`

#### Scenario: 開啟新頁面時從頂端開始

- **GIVEN** 使用者在首頁往下捲動
- **WHEN** 使用者從首頁開啟相簿，再按上一頁
- **THEN** 相簿從頂端開始顯示；回到首頁時網站不會強制捲回頂端

#### Scenario: Navigate to unknown route

- **WHEN** 使用者開啟 `/something-that-does-not-exist`
- **THEN** `PublicLayout` 裡顯示 `NotFoundPage`

#### Scenario: Router basename tracks Vite base path

- **WHEN** 建置時的 `VITE_BASE_PATH` 是 `/naver-blog-image-downloader/`
- **THEN** `createBrowserRouter` 使用 `basename: "/naver-blog-image-downloader/"`，所有路由都以這個前綴解析

### Requirement: NotFoundPage as a first-class page

`NotFoundPage` SHALL 在 `PublicLayout` 裡渲染，並包含：

- 使用 `var(--font-display)` 的大型 `404` 數字
- 搭配數字的 lucide 圖示（例如 `MapPinOff` 或 `SearchX`）
- 來自 i18n 鍵 `notFound.title` 與 `notFound.desc` 的標題與說明
- 一個連結按鈕，到 `/`，文字來自 `notFound.ctaHome`
- 響應式版面：窄螢幕不會左右捲動

頁面的視覺 SHALL 和首頁的介紹區塊一致，SHALL NOT 只是簡單的佔位內容。頁面 SHALL NOT 有連到行動版介紹頁的按鈕，任何語系檔 SHALL NOT 有 `notFound.ctaMobileIntro` 或 `notFound.ctaWebApp`。

顯示這個頁面時，瀏覽器的分頁標題 SHALL 含有 `404`；離開頁面後 SHALL 還原成原本的標題。

#### Scenario: NotFoundPage renders under PublicLayout

- **WHEN** 使用者開啟 `/nonexistent` 這類不存在的路徑
- **THEN** `PublicLayout` 裡顯示 `NotFoundPage`，有 404 數字、圖示、標題、說明與剛好一個連結按鈕

#### Scenario: NotFoundPage "Go home" CTA navigates to root

- **WHEN** 使用者在 `NotFoundPage` 按 `notFound.ctaHome` 的按鈕
- **THEN** 瀏覽器導到 `/`，顯示 `HomePage`，分頁標題還原成進入 404 頁面之前的標題

#### Scenario: NotFoundPage has no mobile intro CTA

- **WHEN** 以任何語系顯示 `NotFoundPage`
- **THEN** 沒有連到 `/intro/mobile` 的按鈕，也沒有 `notFound.ctaMobileIntro` 的文字

### Requirement: Environment variable configuration

API 的位址 SHALL 以 Vite 環境變數設定，由 `import.meta.env` 讀取，`.env.example` SHALL 列出這些變數：

- `VITE_API_BASE_URL`：必填。值是 `/` 時，API 請求 SHALL 送到網站自己的網域；其他值 SHALL 是 API 的基底網址。沒有設定時 SHALL 丟出錯誤，不能靜默使用同一個網域。
- `VITE_API_STAGE`：選填。有值時接在基底網址後面，沒有值時省略。

正式網站 SHALL 以 `VITE_API_BASE_URL=/` 建置，不設定 `VITE_API_STAGE`；這個值 SHALL 寫在 workflow 裡，不使用 secret。

#### Scenario: API client uses environment variables

- **WHEN** 以下表的環境變數建置網站，並送出一般擷取
- **THEN** 請求送到表列的網址

##### Example: API 位址的組合

| `VITE_API_BASE_URL` | `VITE_API_STAGE` | 請求網址 |
| --- | --- | --- |
| `https://example.com` | `prod` | `https://example.com/prod/api/photos` |
| `https://example.com` | 沒有設定 | `https://example.com/api/photos` |
| `/` | 沒有設定 | `/api/photos`（網站自己的網域） |

#### Scenario: 缺少 API 位址

- **WHEN** 沒有設定 `VITE_API_BASE_URL`
- **THEN** 載入 API 設定時丟出指出 `VITE_API_BASE_URL` 的錯誤

### Requirement: Vite base path for root deployment

正式建置 SHALL 設定 `VITE_BASE_PATH=/`，因為網站位於自訂網域的根目錄。`vite.config.ts` 的 `base` SHALL 讀取 `process.env.VITE_BASE_PATH`，沒有設定時（本機開發）預設為 `/`。

#### Scenario: Production build uses root base path

- **WHEN** 以 `VITE_BASE_PATH=/` 執行 `pnpm build`
- **THEN** 產生的 `dist/index.html` 從 `/assets/` 引用資源，router 的 basename 是 `/`

#### Scenario: Local dev build uses root base path

- **WHEN** 沒有設定 `VITE_BASE_PATH` 就執行 `pnpm dev`
- **THEN** 開發伺服器在 `/` 提供網站，router 的 basename 是 `/`

### Requirement: 正式網站以自訂網域提供

正式網站 SHALL 以 `https://naver-blog.leoho.app/` 提供，由 CloudFront 與 S3 提供檔案，而且 SHALL 只以 HTTPS 提供內容。舊網址 `https://leoho0722.github.io/naver-blog-image-downloader/` SHALL NOT 提供網站，也 SHALL NOT 轉到自訂網域。

#### Scenario: 從自訂網域載入網站

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change 02-serve-web-and-api-from-cloudfront 任務 3.3。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** 使用者開啟 `https://naver-blog.leoho.app/`
- **THEN** 瀏覽器顯示 `HomePage`（首次造訪先顯示歡迎卡），憑證對這個網域有效，網站自己的 JS 與 CSS 都從 `https://naver-blog.leoho.app/assets/` 成功載入

#### Scenario: 舊網址不再提供網站

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change 02-serve-web-and-api-from-cloudfront 任務 3.4。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** 使用者開啟 `https://leoho0722.github.io/naver-blog-image-downloader/` 或它底下的路徑
- **THEN** GitHub 回傳狀態碼 404，瀏覽器不會轉到 `https://naver-blog.leoho.app`，也不會顯示網站
