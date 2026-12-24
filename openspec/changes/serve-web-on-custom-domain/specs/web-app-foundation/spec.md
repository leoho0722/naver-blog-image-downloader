## ADDED Requirements

### Requirement: 正式網站以自訂網域提供

正式網站 SHALL 以 `https://naver-blog.leoho.app/` 提供，而且 SHALL 只以 HTTPS 提供內容。舊網址 `https://leoho0722.github.io/naver-blog-image-downloader/` 底下的路徑 SHALL 轉到新網址的相同路徑。

#### Scenario: 從自訂網域載入網站

- **WHEN** 使用者開啟 `https://naver-blog.leoho.app/`
- **THEN** 瀏覽器顯示 `LandingPage`，憑證對這個網域有效，網站自己的 JS 與 CSS 都從 `https://naver-blog.leoho.app/assets/` 成功載入

#### Scenario: 舊網址轉到自訂網域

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

The web app `index.html` SHALL declare an iOS `apple-touch-icon` (PNG) and a web app manifest in the `<head>`, in addition to the existing SVG favicon, so that "Add to Home Screen" on iOS and Android displays the branded app icon rather than a page screenshot or a generic placeholder.

The following PNG assets SHALL exist in `apps/web/public/` and SHALL each use an opaque, edge-to-edge background with no transparent corners (iOS applies its own rounded-corner mask, and transparent pixels render as black):

- `apple-touch-icon.png` — 180×180, referenced by `<link rel="apple-touch-icon">`
- `icon-192.png` — 192×192, referenced by the manifest
- `icon-512.png` — 512×512, referenced by the manifest

The `<head>` SHALL include `<link rel="apple-touch-icon" href="/apple-touch-icon.png">` and `<link rel="manifest" href="/manifest.webmanifest">`, using root-absolute `href` values so Vite rewrites them to the deployment `base` path (matching the existing favicon declaration).

`apps/web/public/manifest.webmanifest` SHALL define `name`, `short_name`, an `icons` array referencing `icon-192.png` (192×192) and `icon-512.png` (512×512), `theme_color`, `background_color`, `display: "standalone"`, and `start_url`. Every URL inside the manifest (`icons[].src`, `start_url`, `scope`) SHALL be a relative path so the manifest resolves correctly under any deployment `base` path, including the production root `/` and a sub-path.

The existing SVG favicon (`favicon.svg`) SHALL remain unchanged and continue to serve as the browser-tab icon on desktop browsers.

#### Scenario: iOS home-screen icon shows the branded design

- **GIVEN** the web app is deployed with `apple-touch-icon.png` present and linked in the `<head>`
- **WHEN** a user opens the site in Safari or Chrome on iPhone and chooses "Add to Home Screen"
- **THEN** the home-screen icon displays the branded 180×180 PNG icon instead of a page screenshot or a generic placeholder

#### Scenario: Manifest URLs resolve under sub-path deployment

- **GIVEN** the app is deployed at a sub-path such as `/naver-blog-image-downloader/`
- **WHEN** a browser fetches `manifest.webmanifest` and resolves its `icons[].src` and `start_url`
- **THEN** each URL resolves relative to the manifest location under `/naver-blog-image-downloader/` and returns the corresponding asset, not a 404 at the domain root

##### Example: manifest URL resolution

| Manifest field  | Declared value  | Resolved URL under sub-path                          |
| --------------- | --------------- | ---------------------------------------------------- |
| `icons[0].src`  | `icon-192.png`  | `/naver-blog-image-downloader/icon-192.png`          |
| `icons[1].src`  | `icon-512.png`  | `/naver-blog-image-downloader/icon-512.png`          |
| `start_url`     | `.`             | `/naver-blog-image-downloader/`                      |

#### Scenario: 正式網站的 manifest 網址解析到根目錄

- **GIVEN** 網站部署在 `https://naver-blog.leoho.app/`
- **WHEN** 瀏覽器讀取 `manifest.webmanifest`，並解析 `icons[].src` 與 `start_url`
- **THEN** 圖示解析成 `https://naver-blog.leoho.app/icon-192.png` 與 `https://naver-blog.leoho.app/icon-512.png`，`start_url` 解析成 `https://naver-blog.leoho.app/`，而且都不是 404

#### Scenario: Production build emits icon assets and rewritten links

- **WHEN** `pnpm build` runs in `apps/web/`
- **THEN** `dist/` contains `apple-touch-icon.png`, `icon-192.png`, `icon-512.png`, and `manifest.webmanifest`, and the built `index.html` `<head>` contains `apple-touch-icon` and `manifest` links whose `href` values are prefixed with the configured `base` path
