## MODIFIED Requirements

### Requirement: API client with timeout, retry, and dual-layer JSON parsing

`lib/api/client.ts` 的 API client SHALL 提供 POST 請求與唯讀的 GET 請求。兩者 SHALL 以 `fetch()` 送出，並解開 API Gateway Lambda proxy 的雙層 JSON，也就是 `body` 欄位是 JSON 字串的回應。GET 請求 SHALL NOT 帶請求內容，也 SHALL NOT 帶 client 自己設定的請求標頭，讓瀏覽器不必先送 CORS 預檢。

**時限**：每一次請求 SHALL 以 `AbortController` 設 30 秒時限，從送出請求算到讀完回應內容。讀取成功回應的內容時被這個時限中止，SHALL 視為逾時，並適用和其他逾時相同的重送規則；錯誤回應的內容讀不完（包括超過時限與連線中斷）或不是 JSON 時，SHALL 當成沒有內容，依 HTTP 狀態碼處理。

**重送**：GET 請求，以及帶 `Idempotency-Key` 的 POST 請求，遇到 HTTP 502、503、504、網路錯誤或逾時時 SHALL 自動重送，最多嘗試 3 次，間隔 1 秒與 2 秒，沿用相同的標頭。其他請求遇到 HTTP 502、503 或 504 時 SHALL 只送一次，網路錯誤或逾時之後也 SHALL NOT 重送。

**識別碼**：任務與打包的識別碼放進路徑之前 SHALL 先做百分比編碼。識別碼是空字串、`.` 或 `..` 時，client SHALL 丟出失敗類型是 other 的 `ApiError`，SHALL NOT 送出請求，因為放進路徑之後會指到別的路徑：空字串讓那一段路徑空白，瀏覽器則把 `.` 與 `..`（包括編碼後的 `%2E`）當成同一層或上一層路徑。

**錯誤**：HTTP 500 的回應只有在內容帶有任務或打包的 `status` 時 SHALL 回傳給呼叫端，否則 client SHALL 丟出錯誤。client 丟出的錯誤 SHALL 是 `ApiError`，記下失敗類型（network、timeout、server unavailable、server error 或 other）、因為 HTTP 狀態碼而失敗時的狀態碼，以及伺服器有回的 `error` 字串；網路錯誤與逾時不帶狀態碼。`ApiError` 的訊息 SHALL 只供除錯，SHALL NOT 顯示給使用者。只有 `fetch()` 本身丟出的錯誤 SHALL 歸為連線失敗；讀取或解析成功回應的內容時發生的錯誤，除了上述的內容逾時，SHALL 原樣丟出，SHALL NOT 當成連線失敗而重送。

#### Scenario: Successful API call with dual-layer JSON

- **WHEN** API 回傳 `{ "statusCode": 200, "body": "{\"job_id\": \"abc\"}" }`
- **THEN** client 解析外層 JSON，發現 `body` 欄位是字串，回傳 `{ "job_id": "abc" }`

#### Scenario: Request timeout after 30 seconds

- **WHEN** API 在 30 秒內沒有回應
- **THEN** client 中止請求並丟出逾時錯誤

#### Scenario: 回應內容一直沒傳完時視為逾時

- **GIVEN** 伺服器已送出狀態碼與標頭，內容卻一直沒有傳完
- **WHEN** client 送出表列的請求
- **THEN** 每次滿 30 秒就中止，送出的次數與最後的結果如表列

##### Example: 內容沒傳完時的結果

| 請求 | 狀態碼 | 送出次數 | 結果 |
| --- | --- | --- | --- |
| GET | 200 | 3 | 失敗類型是 timeout 的 `ApiError` |
| 帶 `Idempotency-Key` 的 POST | 202 | 3，每次同一把 key | 失敗類型是 timeout 的 `ApiError` |
| 沒有 `Idempotency-Key` 的 POST | 202 | 1 | 失敗類型是 timeout 的 `ApiError` |
| GET | 503 | 3 | 失敗類型是 server unavailable、狀態碼是 503 的 `ApiError`，沒有伺服器的 `error` 字串 |
| GET | 400 | 1 | 失敗類型是 other、狀態碼是 400 的 `ApiError`，沒有伺服器的 `error` 字串 |

#### Scenario: 識別碼會改變請求路徑時不送出請求

- **WHEN** 以空字串、`.` 或 `..` 當成識別碼，查詢任務狀態或打包狀態
- **THEN** client 丟出失敗類型是 other 的 `ApiError`，沒有送出任何請求

#### Scenario: Send a status query as a simple GET request

- **WHEN** client 對 `/api/jobs/abc` 送出 GET 請求
- **THEN** 請求的方法是 `GET`，沒有內容，也沒有 `Content-Type` 或 `Idempotency-Key` 標頭

#### Scenario: Retry on 503 with exponential backoff

- **GIVEN** GET 請求，或帶 `Idempotency-Key` 的 POST 請求
- **WHEN** API 前兩次回 HTTP 503，第三次回 HTTP 200
- **THEN** client 在 1 秒與 2 秒之後重送，並回傳成功的回應

#### Scenario: Exhaust retries on persistent 502

- **GIVEN** GET 請求，或帶 `Idempotency-Key` 的 POST 請求
- **WHEN** API 3 次都回 HTTP 502
- **THEN** client 在第三次失敗之後丟出錯誤

#### Scenario: Send an unkeyed submission once on 504

- **GIVEN** 沒有帶 `Idempotency-Key` 的 POST 請求
- **WHEN** API 回 HTTP 504、503 或 502
- **THEN** client 只送一次，並丟出失敗類型是 server unavailable、帶收到的 HTTP 狀態碼的 `ApiError`

#### Scenario: Keep polling through a brief network error

- **GIVEN** 網頁正在輪詢任務狀態
- **WHEN** 其中一次查詢發生網路錯誤，而重送成功
- **THEN** 輪詢繼續，沒有顯示錯誤，任務完成時使用它的結果

#### Scenario: Return a failed status carried by HTTP 500 from a GET request

- **WHEN** GET 請求收到 HTTP 500，內容是 `{"package_id": "p1", "status": "failed", "error": "打包失敗"}`
- **THEN** client 把那份內容回傳給呼叫端，沒有丟出錯誤

#### Scenario: Record the failure type of a thrown error

- **WHEN** API 回 HTTP 404，內容不是 JSON
- **THEN** client 丟出失敗類型是 other、HTTP 狀態碼是 404、沒有伺服器 `error` 字串的 `ApiError`

#### Scenario: Keep response processing errors out of the network category

- **GIVEN** GET 請求的回應內容無法處理，並引發 `TypeError`
- **WHEN** client 處理這個回應
- **THEN** client 只送一次請求，並原樣丟出那個錯誤，不是失敗類型為 network 的 `ApiError`

### Requirement: M3 color theme with dark mode support

App SHALL 在 `apps/web/src/index.css` 的 `:root` 以 CSS 自訂屬性定義亮色與暗色的色彩 token，沿用 Material 3 的名稱（`--color-primary`、`--color-surface`、`--color-scrim` 等）。每個色彩 token 在原始碼 SHALL 以 `light-dark()` 一次寫出亮色與暗色兩個值。`apps/web/index.html` SHALL 宣告 `<meta name="color-scheme" content="light dark">`。

**跟著 meta 切換**：`:root` 的 `color-scheme` SHALL 預設是 `light dark`。根元素宣告了 `color-scheme` 之後，瀏覽器不再採用 meta 的值，所以 CSS SHALL 以 `:has()` 比對這個 meta 的 `content` 屬性：值是 `dark` 或 `light` 時，把 `:root` 的 `color-scheme` 改成同一個值，讓色彩 token、捲軸與原生表單元件跟著 meta。`<html>` 元素 SHALL NOT 帶 `dark` class。

**色彩以外的樣式**：要分亮暗的非色彩樣式 SHALL 依 `:root` 的 `--color-scheme` 判斷。這個自訂屬性 SHALL 由 CSS 產生：預設是 `light`，`prefers-color-scheme: dark` 時是 `dark`，meta 的 `content` 是 `light` 或 `dark` 時以同一組 `:has()` 規則改成那個值。瀏覽器不支援 style query 時，這類樣式 SHALL 維持亮色的值，內容仍可閱讀。

**支援的瀏覽器**：網站支援的最低版本 SHALL 是 Chrome 111、Edge 111、Safari 16.4（含 iOS 16.4）與 Firefox 128，並 SHALL 明列在建置設定的 `build.target`，不使用 Vite 的預設值。建置出的 CSS SHALL NOT 含有 `light-dark()`，讓支援範圍內不認得它的瀏覽器也能顯示顏色。

#### Scenario: Default follows the OS preference

- **WHEN** meta 的內容是 `light dark`，而作業系統偏好暗色
- **THEN** 每個 `--color-*` token 都是暗色的值，根元素計算後的 `color-scheme` 以暗色顯示原生元件

#### Scenario: Meta override pins the scheme

- **WHEN** meta 的內容設成 `light`，而作業系統偏好暗色
- **THEN** 每個 `--color-*` token 都是亮色的值

##### Example: resolved scheme by meta content and OS preference

| meta 的內容 | 作業系統偏好 | 結果 |
| --- | --- | --- |
| `light dark` | 亮色 | 亮色 |
| `light dark` | 暗色 | 暗色 |
| `light` | 暗色 | 亮色 |
| `dark` | 亮色 | 暗色 |

#### Scenario: 瀏覽器不支援 light-dark() 時仍有顏色

- **GIVEN** 支援範圍內、不認得 `light-dark()` 的瀏覽器，例如 Safari 16.4
- **WHEN** 使用者開啟正式建置的頁面
- **THEN** 每個 `--color-*` token 都有值，並依 meta 與系統設定顯示亮色或暗色

#### Scenario: No dark class on the root element

- **WHEN** 使用者在跟隨系統、亮色與暗色主題之間切換
- **THEN** `<html>` 元素的 class 清單始終沒有 `dark`

#### Scenario: Page follows the OS when scripts fail

- **WHEN** JavaScript 載入失敗，而作業系統偏好暗色
- **THEN** 頁面仍以暗色 token 顯示，因為 meta 保持預設的 `light dark`
