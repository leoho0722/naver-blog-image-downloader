## ADDED Requirements

### Requirement: 正式網站以自訂網域提供

正式網站 SHALL 以 `https://naver-blog.leoho.app/` 提供，而且 SHALL 只以 HTTPS 提供內容。舊網址 `https://leoho0722.github.io/naver-blog-image-downloader/` 底下的路徑 SHALL 轉到新網址的相同路徑。

#### Scenario: 從自訂網域載入網站

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change serve-web-on-custom-domain 任務 3.2、3.3、3.4。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** 使用者開啟 `https://naver-blog.leoho.app/`
- **THEN** 瀏覽器顯示 `LandingPage`，憑證對這個網域有效，網站自己的 JS 與 CSS 都從 `https://naver-blog.leoho.app/assets/` 成功載入

#### Scenario: 舊網址轉到自訂網域

<!-- 只能在真實環境驗證，沒有自動化測試；範例表的組合也是。證據：change serve-web-on-custom-domain 任務 3.4。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** 使用者開啟舊網址底下的路徑
- **THEN** 瀏覽器最後停在自訂網域的相同路徑，並顯示對應的頁面

##### Example: 轉址前後的網址

| 開啟的網址 | 最後的網址 |
| --- | --- |
| `https://leoho0722.github.io/naver-blog-image-downloader/` | `https://naver-blog.leoho.app/` |
| `https://leoho0722.github.io/naver-blog-image-downloader/app` | `https://naver-blog.leoho.app/app` |

## MODIFIED Requirements

### Requirement: Vite base path for GitHub Pages root deployment

正式建置 SHALL 設定 `VITE_BASE_PATH=/`，因為網站位於自訂網域的根目錄。`vite.config.ts` 的 `base` SHALL 讀取 `process.env.VITE_BASE_PATH`，沒有設定時（本機開發）預設為 `/`。

#### Scenario: Production build uses root base path

- **WHEN** 以 `VITE_BASE_PATH=/` 執行 `pnpm build`
- **THEN** 產生的 `dist/index.html` 從 `/assets/` 引用資源，router 的 basename 是 `/`

#### Scenario: Local dev build uses root base path

- **WHEN** 沒有設定 `VITE_BASE_PATH` 就執行 `pnpm dev`
- **THEN** 開發伺服器在 `/` 提供網站，router 的 basename 是 `/`

### Requirement: Home-screen and PWA icons in the HTML shell

網站的 `index.html` SHALL 在 `<head>` 宣告 iOS 的 `apple-touch-icon`（PNG）與 web app manifest，並保留既有的 SVG favicon，讓 iOS 與 Android 的「加入主畫面」顯示品牌圖示，而不是網頁截圖或通用的預設圖示。

下列 PNG SHALL 存在於 `apps/web/public/`，而且背景 SHALL 不透明、填滿到邊緣、沒有透明的角落（iOS 會自己套用圓角，透明的像素會變成黑色）：

- `apple-touch-icon.png`：180×180，由 `<link rel="apple-touch-icon">` 引用
- `icon-192.png`：192×192，由 manifest 引用
- `icon-512.png`：512×512，由 manifest 引用

`<head>` SHALL 包含 `<link rel="apple-touch-icon" href="/apple-touch-icon.png">` 與 `<link rel="manifest" href="/manifest.webmanifest">`，`href` 使用從根目錄開始的路徑，讓 Vite 改寫成部署的 `base` 路徑（和既有的 favicon 宣告相同）。

`apps/web/public/manifest.webmanifest` SHALL 定義 `name`、`short_name`、引用 `icon-192.png`（192×192）與 `icon-512.png`（512×512）的 `icons` 陣列、`theme_color`、`background_color`、`display: "standalone"` 與 `start_url`。manifest 裡的每個網址（`icons[].src`、`start_url`、`scope`）SHALL 是相對路徑，讓它在任何部署的 `base` 路徑都能正確解析，包括正式網站的根目錄 `/` 與子路徑。

既有的 SVG favicon（`favicon.svg`）SHALL 維持不變，繼續作為桌面瀏覽器的分頁圖示。

#### Scenario: iOS home-screen icon shows the branded design

- **GIVEN** 部署的網站有 `apple-touch-icon.png`，並在 `<head>` 引用
- **WHEN** 使用者在 iPhone 的 Safari 或 Chrome 開啟網站，選擇「加入主畫面」
- **THEN** 主畫面的圖示是 180×180 的品牌 PNG 圖示，不是網頁截圖或通用的預設圖示

#### Scenario: Manifest URLs resolve under sub-path deployment

- **GIVEN** 網站部署在子路徑，例如 `/naver-blog-image-downloader/`
- **WHEN** 瀏覽器讀取 `manifest.webmanifest`，並解析 `icons[].src` 與 `start_url`
- **THEN** 每個網址都以 manifest 的位置解析到 `/naver-blog-image-downloader/` 底下並取得對應的檔案，不會在網域根目錄得到 404

##### Example: manifest URL resolution

| manifest 欄位 | 宣告的值 | 在子路徑解析後的網址 |
| --------------- | --------------- | ---------------------------------------------------- |
| `icons[0].src` | `icon-192.png` | `/naver-blog-image-downloader/icon-192.png` |
| `icons[1].src` | `icon-512.png` | `/naver-blog-image-downloader/icon-512.png` |
| `start_url` | `.` | `/naver-blog-image-downloader/` |

#### Scenario: 正式網站的 manifest 網址解析到根目錄

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change serve-web-on-custom-domain 任務 3.4。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** 網站部署在 `https://naver-blog.leoho.app/`
- **WHEN** 瀏覽器讀取 `manifest.webmanifest`，並解析 `icons[].src` 與 `start_url`
- **THEN** 圖示解析成 `https://naver-blog.leoho.app/icon-192.png` 與 `https://naver-blog.leoho.app/icon-512.png`，`start_url` 解析成 `https://naver-blog.leoho.app/`，而且都不是 404

#### Scenario: Production build emits icon assets and rewritten links

- **WHEN** 在 `apps/web/` 執行 `pnpm build`
- **THEN** `dist/` 包含 `apple-touch-icon.png`、`icon-192.png`、`icon-512.png` 與 `manifest.webmanifest`，建置後的 `index.html` 的 `<head>` 有 `apple-touch-icon` 與 `manifest` 的連結，`href` 以設定的 `base` 路徑開頭
