## MODIFIED Requirements

### Requirement: The job service answers the job status route

API 路由 `GET /api/jobs/{job_id}` SHALL 由任務服務函式回應。任務服務收到 `routeKey` 是 `GET /api/jobs/{job_id}` 的 HTTP API 事件時，SHALL 從 `pathParameters.job_id` 取得任務識別碼，SHALL NOT 讀取請求內容；識別碼是非空字串時，SHALL 這樣回應：

- 任務不是 `failed`：HTTP 200，帶 `job_id` 與 `status`，任務有結果時另帶 `result`。
- 任務是 `failed`，而且 `result` 是物件、它的 `failure_category` 是字串 `article_not_found`：HTTP 404，帶 `job_id`、`status`、`result` 與 `error`。`error` 是 `result.errors` 裡第一個非空白的字串；沒有這樣的字串時是 `找不到這篇文章，可能已被刪除，或網址有誤。`。
- 其他 `failed` 的任務，包括因為期限已過而收斂成 `failed` 的任務：HTTP 500，帶 `job_id` 與 `status`，任務有結果時另帶 `result`。`result` 不是物件，或 `failure_category` 是其他值時也一樣，SHALL NOT 因此以函式錯誤結束。
- 任務不存在：HTTP 404 與 `{"error": "任務不存在"}`，沒有 `status`。
- 收斂逾期任務的條件寫入連續 3 次失敗：HTTP 503 與 `{"error": "任務狀態更新發生競爭，請稍後重試。"}`。
- 任務無法判斷，也就是任務是 `processing`（不論 `parser` 是什麼），而 `expires_at` 缺少、不是整數或是布林值：HTTP 500 與 `{"error": "任務資料格式錯誤，無法查詢狀態。"}`，不寫入任務。

`pathParameters.job_id` 缺少、不是字串或是空字串時，任務服務 SHALL 回 HTTP 400 與 `{"error": "缺少 job_id 參數"}`，不讀取任何 S3 物件。任務服務收到 `routeKey` 既不是 `GET /api/jobs/{job_id}` 也不是 `POST /api/photos` 的 HTTP API 事件時，SHALL 回 HTTP 404 與 `{"error": "未知的路徑: <path>"}`，其中 `<path>` 是去掉 stage 前綴的請求路徑，並 SHALL 記下一筆 `event` 是 `http_route_unknown`、帶 `route_key` 的 log，不讀取任何 S3 物件。`GET /api/jobs/{job_id}` 的每個回應，包括錯誤回應，SHALL 帶標頭 `Cache-Control: no-store`；加上這個標頭 SHALL NOT 改變同一個行程裡其他回應的標頭。其他任何錯誤 SHALL 讓這次呼叫以函式錯誤結束。

#### Scenario: Answer the job status route for each stored job

- **GIVEN** 保存的任務如表列
- **WHEN** 任務服務收到這個任務的 `GET /api/jobs/{job_id}`
- **THEN** 回應的狀態碼與 JSON 內容如表列，而且帶 `Cache-Control: no-store`

##### Example: Job status responses

| 保存的任務 | 狀態碼 | 內容 |
| --- | --- | --- |
| `processing` 的一般任務，期限還有 10 秒 | 200 | `job_id`、`status: "processing"` |
| `completed` 的一般任務，有 2 個照片網址 | 200 | `job_id`、`status: "completed"`、帶 2 個照片網址的 `result` |
| `processing` 的一般任務，期限已過 | 500 | `job_id`、`status: "failed"`、`result.errors` 是 `["照片擷取逾時，請重新提交文章。"]` |
| 沒有這個 `job_id` 的任務 | 404 | `{"error": "任務不存在"}` |
| `processing` 的 AI 任務，`expires_at` 是字串 `"soon"` | 500 | `{"error": "任務資料格式錯誤，無法查詢狀態。"}` |
| `processing` 的一般任務，`parser` 是 `"regular"`，沒有 `expires_at` | 500 | `{"error": "任務資料格式錯誤，無法查詢狀態。"}` |
| `completed` 的任務，沒有 `parser`，有 2 個照片網址 | 200 | `job_id`、`status: "completed"`、帶 2 個照片網址的 `result` |
| `failed` 的任務，沒有 `parser`，`result.errors` 是 `["照片擷取逾時，請重新提交文章。"]` | 500 | `job_id`、`status: "failed"`、`result.errors` 是 `["照片擷取逾時，請重新提交文章。"]` |
| `processing` 的任務，沒有 `parser`，也沒有 `expires_at` | 500 | `{"error": "任務資料格式錯誤，無法查詢狀態。"}` |

#### Scenario: 文章不存在的任務回 404

- **GIVEN** 保存的任務是 `failed`，`parser` 與 `result` 如表列
- **WHEN** 任務服務收到這個任務的 `GET /api/jobs/{job_id}`
- **THEN** 回應的狀態碼與 `error` 如表列，內容都有 `job_id`、`status: "failed"` 與原樣的 `result`，而且帶 `Cache-Control: no-store`

##### Example: 失敗種類與狀態碼

說明 M 是 `找不到這篇文章，可能已被刪除，或網址有誤。`。

| `parser` | `result` | 狀態碼 | `error` |
| --- | --- | --- | --- |
| `regular` | `{"failure_category": "article_not_found", "errors": [M]}` | 404 | M |
| `ai` | `{"failure_category": "article_not_found", "errors": [M]}` | 404 | M |
| `regular` | `{"failure_category": "article_not_found", "errors": []}` | 404 | M |
| `regular` | `{"failure_category": "other", "errors": ["失敗"]}` | 500 | 沒有這個欄位 |
| `regular` | `{"failure_category": ["article_not_found"], "errors": ["失敗"]}` | 500 | 沒有這個欄位 |
| `regular` | `["article_not_found"]` | 500 | 沒有這個欄位 |

#### Scenario: Reject a job status request without a job identifier

- **GIVEN** `routeKey` 是 `GET /api/jobs/{job_id}` 的 HTTP API 事件
- **WHEN** 它的 `pathParameters` 如表列
- **THEN** 任務服務回 HTTP 400 與 `{"error": "缺少 job_id 參數"}`，帶 `Cache-Control: no-store`，而且沒有讀取 S3 物件

##### Example: Missing job identifiers

| `pathParameters` |
| --- |
| 缺少 |
| `{}` |
| `{"job_id": ""}` |

#### Scenario: Ignore the request body of the job status route

- **GIVEN** 保存的 `completed` 一般任務 J
- **WHEN** 任務服務收到 J 的 `GET /api/jobs/{job_id}`，請求內容是 `{not json`
- **THEN** 回 HTTP 200 與 J 的狀態，不是 HTTP 400

#### Scenario: Answer an unknown route with 404

- **WHEN** 任務服務收到 `routeKey` 是 `POST /api/packages`、`rawPath` 是 `/api/packages` 的 HTTP API 事件
- **THEN** 回 HTTP 404 與 `{"error": "未知的路徑: /api/packages"}`，而且沒有讀取 S3 物件
- **AND** `helper.get_logs()` 有一筆 `event` 是 `http_route_unknown`、`route_key` 是 `POST /api/packages` 的紀錄

#### Scenario: Keep the cache header out of other responses

- **WHEN** 任務服務在同一個行程裡先回應 `GET /api/jobs/{job_id}`，再回應 `POST /api/photos`
- **THEN** `POST /api/photos` 的回應沒有 `Cache-Control` 標頭
