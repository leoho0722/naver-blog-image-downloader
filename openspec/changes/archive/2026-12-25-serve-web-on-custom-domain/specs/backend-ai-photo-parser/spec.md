## MODIFIED Requirements

### Requirement: The AI route answers cross-origin requests in production

正式 API SHALL 以 API Gateway 的 CORS 設定回應跨來源的預檢請求，只允許正式網站的來源 `https://naver-blog.leoho.app`、方法 `GET`、`OPTIONS` 與 `POST`，以及請求標頭 `content-type` 與 `idempotency-key`，而且不呼叫 Go 函式或 Python 函式。CORS 設定涵蓋整個正式 API，所以 Python 路由 `POST /api/photos`、任務查詢路由 `GET /api/jobs/{job_id}`，以及打包路由 `POST /api/packages` 與 `GET /api/packages/{package_id}`，允許的來源、方法與請求標頭 SHALL 和 AI 路由 `POST /api/photos/agent` 相同。正式 API SHALL NOT 允許任何來源 `*`；來自 `https://naver-blog.leoho.app` 以外來源的預檢請求 SHALL NOT 得到 `access-control-allow-origin` 標頭。其他來源送出、瀏覽器不預檢的請求，也 SHALL NOT 得到 `access-control-allow-origin` 標頭，即使 Python 函式會回傳自己的 CORS 標頭。

#### Scenario: Answer the AI preflight in production

- **WHEN** 正式網站來源 `https://naver-blog.leoho.app` 的瀏覽器對 `POST /api/photos/agent` 送出預檢 `OPTIONS` 請求，要求送出 `Content-Type` 與 `Idempotency-Key`
- **THEN** 正式 API 回傳 HTTP 204，標頭允許這個來源、`POST` 方法與兩個請求標頭，而且不呼叫 Go 函式

##### Example: Preflight response headers

- **GIVEN** 一個 `OPTIONS /api/photos/agent` 請求，帶 `Origin: https://naver-blog.leoho.app`、`Access-Control-Request-Method: POST` 與 `Access-Control-Request-Headers: content-type,idempotency-key`
- **WHEN** 正式 API 回應
- **THEN** 狀態碼是 204，`access-control-allow-origin` 是 `https://naver-blog.leoho.app`，`access-control-allow-methods` 剛好列出 `GET`、`OPTIONS` 與 `POST`，`access-control-allow-headers` 是 `content-type,idempotency-key`

#### Scenario: Apply the GitHub Pages origin to the Python routes

- **WHEN** `https://naver-blog.leoho.app` 的瀏覽器對正式 API 的 `POST /api/photos` 送出預檢請求，要求送出 `Content-Type`
- **THEN** 回應是 HTTP 204，允許來源 `https://naver-blog.leoho.app` 與方法 `GET`、`OPTIONS`、`POST`，而且不呼叫 Python 函式

#### Scenario: Refuse other origins in production

- **WHEN** `https://naver-blog.leoho.app` 以外來源的瀏覽器對正式 API 的 `POST /api/photos` 或 `POST /api/photos/agent` 送出預檢請求
- **THEN** 回應沒有 `access-control-allow-origin` 標頭，所以瀏覽器不會送出 `POST` 請求

##### Example: Origins the production API refuses

- **GIVEN** 一個預檢請求，帶 `Access-Control-Request-Method: POST` 與 `Access-Control-Request-Headers: content-type`
- **WHEN** 請求帶著下表的其中一個來源
- **THEN** 正式 API 的回應沒有 `access-control-allow-origin` 標頭

| 來源 | 路由 | 說明 |
| ------ | ----- | ----- |
| `http://localhost:5173` | `POST /api/photos` | 本機 `pnpm dev` 的預設連接埠 |
| `http://localhost:4173` | `POST /api/photos/agent` | 本機預覽；本機開發改連測試 API |
| `https://other.example` | `POST /api/photos/agent` | 第三方網站 |
| `https://leoho0722.github.io` | `POST /api/photos/agent` | 網站以前的來源，已由自訂網域取代 |

#### Scenario: Refuse other origins without a preflight

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change serve-web-on-custom-domain 任務 4.3。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** `https://naver-blog.leoho.app` 以外來源的網頁送出瀏覽器不預檢的 `POST /api/photos` 請求，例如 `Content-Type: text/plain`
- **THEN** 正式 API 的回應沒有 `access-control-allow-origin` 標頭，即使 Python 函式回傳 `Access-Control-Allow-Origin: *`，所以網頁讀不到回應

##### Example: Simple POST from a third-party website

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change serve-web-on-custom-domain 任務 4.3。delta spec 帶到這個範例時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** 一個 `POST /api/photos` 請求，帶 `Origin: https://other.example`、`Content-Type: text/plain` 與內容 `{}`
- **WHEN** 正式 API 回應
- **THEN** 回應沒有 `access-control-allow-origin` 標頭

#### Scenario: Allow GitHub Pages to read the resource routes

- **WHEN** 下表來源的網頁對正式 API 送出 `GET /api/jobs/{job_id}` 或 `GET /api/packages/{package_id}`，不帶自訂請求標頭，所以瀏覽器不預檢
- **THEN** 回應的 `access-control-allow-origin` 是下表列出的值

##### Example: Origins of a simple GET

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change serve-web-on-custom-domain 任務 4.3。delta spec 帶到這個範例時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

| 來源 | `access-control-allow-origin` |
| --- | --- |
| `https://naver-blog.leoho.app` | `https://naver-blog.leoho.app` |
| `https://leoho0722.github.io` | 沒有這個標頭 |
| `https://other.example` | 沒有這個標頭 |
| `http://localhost:5173` | 沒有這個標頭 |
