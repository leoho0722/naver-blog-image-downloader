## MODIFIED Requirements

### Requirement: The job service answers internal requests

每個環境 SHALL 有一個任務服務函式，和照片函式、打包服務函式分開。任務服務 SHALL 接受同步的 Lambda 呼叫，事件是帶 `op` 欄位的 JSON 物件，並 SHALL 回傳 JSON 物件。

**可以打包的任務**：收到 `{"op": "get_packageable", "job_id": <非空字串>}` 時，SHALL 先照需求「The job service answers the job status route」的方式收斂任務，也就是把逾期的 `processing` 任務（AI 或一般）改成 `failed`；收斂之後 `status` 是 `completed` 才 SHALL 回傳任務。

**回傳的形狀**：成功的請求 SHALL 回傳 `{"ok": true, "job": <任務文件>}`，其中任務文件是收斂之後保存的文件，形狀不變。規則失敗 SHALL 回傳 `{"ok": false, "error": {"code": <代號>, "message": <訊息>, "retryable": <布林值>}}`。`get_packageable` 的代號、訊息與 `retryable` 是：

- `not_found`（`任務不存在`，`false`）：任務不存在，包括收斂途中消失。
- `not_ready`（`任務尚未完成或已失敗，不能打包`，`false`）：任務不是 `completed`。這個錯誤 SHALL 另外帶 `status`（保存的狀態是字串時是它，否則是 `null`）與 `is_ai`（只有任務的 `parser` 是 `"ai"` 時是 `true`）。
- `malformed`（`任務資料格式錯誤`，`false`）：任務無法判斷，也就是任務是 `processing`（不論 `parser` 是什麼），而 `expires_at` 缺少、不是整數或是布林值。

`get_packageable` 收斂逾期任務的條件寫入連續 3 次失敗時，任務服務 SHALL 再讀一次保存的任務，並 SHALL 回傳帶那個狀態的 `not_ready`；`get_packageable` SHALL NOT 回傳 `unavailable`。

**HTTP API 事件**：`requestContext` 是物件、而且裡面的 `http` 也是物件的事件，SHALL 照需求「The job service answers the job status route」與「The job service accepts regular job submissions」回應，SHALL NOT 當成內部請求。

**無法辨識的請求**：其他事件符合下列任何一項時，SHALL 回傳代號 `bad_request`、訊息 `無法辨識的任務服務請求`、`retryable: false`，不讀寫任何 S3 物件：

- 不是物件。
- 沒有 `op`，或 `op` 不是 `get_packageable`、`create`、`confirm_dispatch`、`reject_dispatch`、`claim`、`complete`、`fail`、`save_extraction_log` 其中之一。`op` 是 `get` 也算：任務服務沒有 `get` 操作，任務狀態路由在任務服務裡直接讀取任務，不經過內部請求。
- `op` 是 `get_packageable`，而 `job_id` 不是非空字串。
- `op` 是寫入操作，而 `job_id` 不是小寫 UUID。寫入操作的任務都是以小寫 UUID 建立的，其他寫法不會有任務；`get_packageable` 的 `job_id` 由使用者送來，格式不對時照舊是 `not_found`。
- 少了寫入操作的需求列出的欄位，或欄位的形式不符。

**寫入操作**：`create`、`confirm_dispatch`、`reject_dispatch`、`claim`、`complete`、`fail` 與 `save_extraction_log` SHALL 照需求「The job service creates and replays submitted jobs」、「The job service records the dispatch outcome」、「The job service lets one worker claim a job」、「The job service stores claimed results」與「The job service stores the extraction log」處理，並 SHALL 使用相同的回傳形狀與那些需求列出的代號。

請求裡多出來的未知欄位 SHALL 忽略。其他任何錯誤 SHALL 讓這次呼叫以函式錯誤結束。任務服務 SHALL NOT 啟動背景 worker。內部請求 SHALL NOT 呼叫任何 Lambda 函式；任務服務唯一的 Lambda 呼叫，是需求「The job service accepts regular job submissions」描述的、以非同步方式派送擷取 worker。

#### Scenario: Return a job from the job service

- **GIVEN** 保存的任務如表列
- **WHEN** 任務服務收到對這個任務的表列操作
- **THEN** 回傳 `ok: true` 與表列的任務，保存的任務最後如表列

##### Example: Successful job service requests

| 保存的任務 | 操作 | 回傳的 `job` | 之後保存的任務 |
| --- | --- | --- | --- |
| `completed` 的一般任務，有 2 個照片網址 | `get_packageable` | 和保存的文件相同 | 不變 |
| `completed` 的 AI 任務，有 2 個照片網址 | `get_packageable` | 和保存的文件相同，帶 `parser: "ai"` | 不變 |

#### Scenario: Report a rule failure as an error code

- **GIVEN** 保存的狀態如表列
- **WHEN** 任務服務收到表列的操作
- **THEN** 回傳 `ok: false` 與表列的代號、訊息、`retryable` 與其他欄位，保存的任務最後如表列

##### Example: Error codes

| 保存的狀態 | 操作 | `code` | `message` | `retryable` | 其他欄位 | 之後保存的任務 |
| --- | --- | --- | --- | --- | --- | --- |
| 沒有任務 `missing` | 對 `missing` 的 `get_packageable` | `not_found` | `任務不存在` | `false` | 無 | 無 |
| `processing` 的一般任務，期限還有 10 秒 | `get_packageable` | `not_ready` | `任務尚未完成或已失敗，不能打包` | `false` | `status: "processing"`、`is_ai: false` | 不變 |
| `failed` 的 AI 任務 | `get_packageable` | `not_ready` | `任務尚未完成或已失敗，不能打包` | `false` | `status: "failed"`、`is_ai: true` | 不變 |
| `processing` 的一般任務，期限已過 | `get_packageable` | `not_ready` | `任務尚未完成或已失敗，不能打包` | `false` | `status: "failed"`、`is_ai: false` | `failed`，結果是逾時結果 |
| 一般任務，`status` 是 `42` | `get_packageable` | `not_ready` | `任務尚未完成或已失敗，不能打包` | `false` | `status: null`、`is_ai: false` | 不變 |
| `processing` 的 AI 任務，`expires_at` 是字串 `"soon"` | `get_packageable` | `malformed` | `任務資料格式錯誤` | `false` | 無 | 不變 |
| `processing` 的一般任務，`parser` 是 `"regular"`，沒有 `expires_at` | `get_packageable` | `malformed` | `任務資料格式錯誤` | `false` | 無 | 不變 |

#### Scenario: Reject an unrecognized request

- **GIVEN** 任何保存的任務
- **WHEN** 任務服務收到下列其中一個事件
- **THEN** 回傳 `ok: false`、代號 `bad_request`、訊息 `無法辨識的任務服務請求` 與 `retryable: false`，不讀寫任何 S3 物件，不呼叫任何 Lambda 函式；只有事件是物件而且 `op` 是 `complete` 或 `fail` 時，印出一行 `reason: "bad_request"` 的 `job_result_ignored`

##### Example: Unrecognized requests

| 事件 |
| --- |
| `{}` |
| `"get_packageable"` |
| `{"op": "create", "job_id": "j1"}` |
| `{"op": "get_packageable"}` |
| `{"op": "get_packageable", "job_id": ""}` |
| `{"op": "get_packageable", "job_id": 42}` |
| `{"op": "get", "job_id": "j1"}` |
| `{"_async_worker": true, "_worker_type": "photos", "job_id": "j1"}` |
| `{"op": "delete", "job_id": "j1"}` |
| `{"op": "create", "job_id": "00000000-0000-4000-8000-00000000001A", "blog_url": "https://blog.naver.com/fixture-user/225000000010", "parser": "ai"}` |
| `{"op": "create", "job_id": "00000000-0000-4000-8000-000000000010", "blog_url": "", "parser": "ai"}` |
| `{"op": "create", "job_id": "00000000-0000-4000-8000-000000000010", "blog_url": "https://blog.naver.com/fixture-user/225000000010", "parser": "Regular"}` |
| `{"op": "confirm_dispatch", "job_id": ""}` |
| `{"op": "confirm_dispatch", "job_id": "j1"}` |
| `{"op": "reject_dispatch", "job_id": "j1"}` |
| `{"op": "claim", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1", "request_id": "r-1", "parser": "ai"}` |
| `{"op": "claim", "job_id": "00000000-0000-4000-8000-00000000001A", "claim_token": "00000000-0000-4000-8000-0000000000a1", "request_id": "r-1", "parser": "ai"}` |
| `{"op": "claim", "job_id": "00000000-0000-4000-8000-000000000010", "claim_token": "not-a-uuid", "request_id": "r-1", "parser": "ai"}` |
| `{"op": "claim", "job_id": "00000000-0000-4000-8000-000000000010", "claim_token": "00000000-0000-4000-8000-0000000000a1", "parser": "ai"}` |
| `{"op": "complete", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1", "result": {}}` |
| `{"op": "complete", "job_id": "00000000-0000-4000-8000-000000000010", "claim_token": "00000000-0000-4000-8000-0000000000a1", "result": []}` |
| `{"op": "fail", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1", "timed_out": true}` |
| `{"op": "fail", "job_id": "00000000-0000-4000-8000-000000000010", "claim_token": "00000000-0000-4000-8000-0000000000a1"}` |
| `{"op": "fail", "job_id": "00000000-0000-4000-8000-000000000010", "claim_token": "00000000-0000-4000-8000-0000000000a1", "result": {"errors": ["x"]}, "timed_out": true}` |
| `{"op": "fail", "job_id": "00000000-0000-4000-8000-000000000010", "claim_token": "00000000-0000-4000-8000-0000000000a1", "timed_out": false}` |
| `{"op": "save_extraction_log", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1", "logs": []}` |
| `{"op": "save_extraction_log", "job_id": "00000000-0000-4000-8000-000000000010", "claim_token": "00000000-0000-4000-8000-0000000000a1"}` |
| `{"op": "save_extraction_log", "job_id": "00000000-0000-4000-8000-000000000010", "claim_token": "00000000-0000-4000-8000-0000000000a1", "logs": {}}` |
| `{"op": "save_extraction_log", "job_id": "00000000-0000-4000-8000-000000000010", "claim_token": "not-a-uuid", "logs": []}` |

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
| `processing` 的一般任務，`parser` 是 `"regular"`，`expires_at` 是布林值 `true` | 500 | `{"error": "任務資料格式錯誤，無法查詢狀態。"}` |
| `processing` 的一般任務，`parser` 是 `"regular"`，`expires_at` 是字串 `"1300"` | 500 | `{"error": "任務資料格式錯誤，無法查詢狀態。"}` |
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

### Requirement: The job service records the dispatch outcome

任務服務 SHALL 接受 `{"op": "confirm_dispatch", "job_id": <小寫 UUID>}` 與 `{"op": "reject_dispatch", "job_id": <小寫 UUID>}`，並 SHALL 對兩者都回 `{"ok": true, "next": <"accepted" 或 "failed">, "job": <寫入之後保存的任務>}` 或錯誤。兩個受理欄位是 `dispatch_confirmed_at` 與 `worker_claimed_at`。兩個操作都 SHALL 這樣判斷：

- 任一個受理欄位不是 `null`，或任務是 `completed`：回傳 `next: "accepted"`，不寫入。
- 任務是 `failed`，而且兩個受理欄位都是 `null`：回傳 `next: "failed"`，不寫入。
- 任務是 `processing`，而且兩個受理欄位都是 `null`：
  - `confirm_dispatch` SHALL 把 `dispatch_confirmed_at` 與 `updated_at` 設成現在時間，回傳 `next: "accepted"`。
  - `reject_dispatch` SHALL 把 `status` 設成 `failed`、`updated_at` 設成現在時間，`result` 設成各項數量是 0、`image_urls` 是空陣列、`errors` 是 `["服務暫時無法開始處理這篇文章，請稍後再重新提交。"]`、`elapsed_time` 是 `0`，回傳 `next: "failed"`。

兩個操作都 SHALL NOT 拿現在時間和 `expires_at` 比較。任務不存在 SHALL 回傳 `not_found`，保存的狀態是其他值 SHALL 回傳 `malformed`。寫入被其他寫入搶先時，SHALL 重新讀取任務再判斷，合計最多 3 次，之後回傳 `unavailable`。

#### Scenario: Record the dispatch outcome

- **GIVEN** 保存的 AI 任務如表列
- **WHEN** 任務服務在時間 `1900000005` 收到對它的表列操作
- **THEN** 回傳 `ok: true` 與表列的 `next`，保存的任務最後如表列

##### Example: Dispatch outcomes

| 保存的任務 | 操作 | `next` | 之後保存的任務 |
| --- | --- | --- | --- |
| `processing`，兩個受理欄位都是 `null` | `confirm_dispatch` | `accepted` | `dispatch_confirmed_at` 與 `updated_at` 是 `1900000005` |
| `processing`，`worker_claimed_at` 是 `1900000004` | `confirm_dispatch` | `accepted` | 不變 |
| `failed`，兩個受理欄位都是 `null` | `confirm_dispatch` | `failed` | 不變 |
| `processing`，兩個受理欄位都是 `null`，`expires_at` 是 `1900000001` | `confirm_dispatch` | `accepted` | `dispatch_confirmed_at` 與 `updated_at` 是 `1900000005` |
| `processing`，兩個受理欄位都是 `null` | `reject_dispatch` | `failed` | `failed`，`updated_at` 是 `1900000005`，`result.errors` 是 `["服務暫時無法開始處理這篇文章，請稍後再重新提交。"]`，`result.elapsed_time` 是 `0` |
| `processing`，`dispatch_confirmed_at` 是 `1900000003` | `reject_dispatch` | `accepted` | 不變 |
| `completed`，`worker_claimed_at` 是 `1900000004` | `reject_dispatch` | `accepted` | 不變 |
| `failed`，`worker_claimed_at` 是 `1900000004` | `reject_dispatch` | `accepted` | 不變 |

#### Scenario: Report a missing job when recording the dispatch outcome

- **GIVEN** 沒有任務 `00000000-0000-4000-8000-000000000011`
- **WHEN** 任務服務收到對這個任務的 `confirm_dispatch` 或 `reject_dispatch`
- **THEN** 回傳 `ok: false` 與代號 `not_found`，不寫入任何 S3 物件

### Requirement: The job service lets one worker claim a job

任務服務 SHALL 接受 `{"op": "claim", "job_id": <小寫 UUID>, "claim_token": <小寫 UUID>, "request_id": <非空字串>, "parser": <"ai" 或 "regular">}`，並 SHALL 依這個順序判斷：

1. 任務不存在：回傳 `not_found`。
2. 保存的 `parser` 和請求不同：回傳 `conflict` 與 `field: "parser"`。保存的任務沒有 `parser` 欄位時，和任何請求都不同。
3. `status` 不是 `processing`：回傳 `not_processing` 與 `status`，保存的狀態是字串時是它，否則是 `null`。
4. `expires_at` 不是整數：回傳 `malformed`。
5. `expires_at` 早於或等於現在時間：SHALL 以條件寫入把任務改成 `failed`，結果是逾時結果，回傳 `expired`。
6. `worker_claimed_at` 不是 `null`：`worker_claim_token` 和請求的 `claim_token` 相同時，回傳 `{"ok": true, "job": <保存的任務>}`，不寫入；否則回傳 `already_claimed`。
7. 其他任務：SHALL 以條件寫入把 `worker_claimed_at` 與 `updated_at` 設成現在時間、`worker_claim_token` 設成請求的 `claim_token`、`worker_request_id` 設成請求的 `request_id`，回傳 `{"ok": true, "job": <認領後的任務>}`。

條件寫入被其他寫入搶先時，SHALL 重新讀取任務再判斷，合計最多 3 次，之後回傳 `unavailable`。訊息 SHALL 是：`not_processing` 是 `任務已經結束`，`already_claimed` 是 `任務已被其他 worker 認領`，`expired` 是 `任務已逾期`，`retryable` 都是 `false`。

#### Scenario: Claim a job once

- **GIVEN** 保存的 AI 任務 `00000000-0000-4000-8000-000000000010` 如表列，`created_at` 是 `1900000000`，`expires_at` 是 `1900000480`
- **WHEN** 任務服務在表列的時間收到對它的 `claim`，帶表列的認領代號、`request_id` 是 `r-2`、`parser: "ai"`
- **THEN** 回傳表列的結果，保存的任務最後如表列

##### Example: Claim outcomes

代號 A 是 `00000000-0000-4000-8000-0000000000a1`，代號 B 是 `00000000-0000-4000-8000-0000000000b2`。

| 保存的任務 | 代號 | 現在時間 | 結果 | 之後保存的任務 |
| --- | --- | --- | --- | --- |
| `processing`，`worker_claimed_at` 是 `null` | A | `1900000010` | `ok: true` | `worker_claimed_at` 與 `updated_at` 是 `1900000010`，`worker_claim_token` 是 A，`worker_request_id` 是 `r-2` |
| `processing`，在 `1900000010` 以代號 A 認領 | A | `1900000020` | `ok: true` 與保存的任務 | 不變 |
| `processing`，在 `1900000010` 以代號 A 認領 | B | `1900000020` | `already_claimed` | 不變 |
| `processing`，`worker_claimed_at` 是 `1900000010`，沒有 `worker_claim_token` | A | `1900000020` | `already_claimed` | 不變 |
| `completed` | A | `1900000020` | `not_processing` 與 `status: "completed"` | 不變 |
| `processing`，`worker_claimed_at` 是 `null` | A | `1900000480` | `expired` | `failed`，`updated_at` 是 `1900000480`，`result.errors` 是 `["AI 解析逾時，請重新提交文章。"]`，`result.elapsed_time` 是 `480` |
| `processing`，以代號 B 認領 | A | `1900000500` | `expired` | `failed`，結果是逾時結果，`result.elapsed_time` 是 `500` |
| `processing`，沒有 `parser` 欄位 | A | `1900000010` | `conflict` 與 `field: "parser"` | 不變 |

#### Scenario: Claim a regular job

- **GIVEN** 保存的任務 `00000000-0000-4000-8000-000000000011` 如表列，是 `processing`，`worker_claimed_at` 是 `null`，`created_at` 是 `1900000000`，`expires_at` 是 `1900000480`
- **WHEN** 任務服務在時間 `1900000010` 收到對它的 `claim`，帶代號 A、`request_id` 是 `r-3` 與表列的 `parser`
- **THEN** 回傳表列的結果，保存的任務最後如表列

##### Example: Claims of regular jobs

| 保存的任務 | 請求的 `parser` | 結果 | 之後保存的任務 |
| --- | --- | --- | --- |
| `parser: "regular"` | `regular` | `ok: true` | `worker_claimed_at` 與 `updated_at` 是 `1900000010`，`worker_claim_token` 是 A，`worker_request_id` 是 `r-3` |
| 沒有 `parser` 欄位 | `regular` | `conflict` 與 `field: "parser"` | 不變 |
| `parser: "regular"` | `ai` | `conflict` 與 `field: "parser"` | 不變 |
| `parser: "ai"` | `regular` | `conflict` 與 `field: "parser"` | 不變 |

### Requirement: The job service stores claimed results

任務服務 SHALL 接受 `{"op": "complete", "job_id": <小寫 UUID>, "claim_token": <小寫 UUID>, "result": <JSON 物件>}`，以及 `{"op": "fail", "job_id": <小寫 UUID>, "claim_token": <小寫 UUID>}` 加上剛好一個 `result`（JSON 物件）或 `timed_out: true`，不論是同步還是非同步呼叫，並 SHALL 依這個順序判斷：

1. 任務不存在：回傳 `not_found`。
2. `status` 不是 `processing`：回傳 `not_processing` 與 `status`。
3. `worker_claim_token` 和請求的 `claim_token` 不同：回傳 `claim_mismatch`，訊息是 `任務不是由這個認領代號認領`，`retryable: false`。
4. `expires_at` 不是整數：回傳 `malformed`。
5. `expires_at` 早於或等於現在時間：SHALL 以條件寫入把任務改成 `failed`，結果是逾時結果，回傳 `expired`。
6. 其他任務：SHALL 以條件寫入更新，`status` 對 `complete` 是 `completed`、對 `fail` 是 `failed`；`result` 是請求的 `result`，`fail` 帶 `timed_out: true` 時是逾時結果；`updated_at` 是現在時間；回傳 `{"ok": true, "job": <保存的任務>}`。

條件寫入被其他寫入搶先時，SHALL 重新讀取任務再判斷，合計最多 3 次；最後一次也被搶先時，這次呼叫 SHALL 以函式錯誤結束，讓 Lambda 重試非同步的事件。這兩個操作 SHALL NOT 取代 `completed` 或 `failed` 的任務。

**沒有成功的紀錄**：成功以外的每一種結果，任務服務 SHALL 印出一行 `{"event": "job_result_ignored", "op": <op>, "job_id": <job_id>, "reason": <代號>}`，不受 `DEBUG_MODE` 影響：

- 代號是 `not_processing` 時 SHALL 另外帶 `status`，值是保存的狀態，它不是字串時是 `null`；其他代號 SHALL NOT 帶 `status`。
- 代號是 `not_processing`、`claim_mismatch` 或 `expired` 時 SHALL 另外帶 `parser`，值是保存的任務的 `parser`，沒有這個欄位或它不是字串時是 `null`；其他代號 SHALL NOT 帶 `parser`。請求的回應 SHALL NOT 因為這個欄位改變。
- `op` 是 `complete` 或 `fail` 的事件回 `bad_request` 時，也 SHALL 印出這一行，`reason` 是 `bad_request`。

**以錯誤結束的紀錄**：`complete` 或 `fail` 以函式錯誤結束時，不論是最後一次條件寫入也被搶先，還是其他任何例外，任務服務 SHALL 先印出一行 `{"event": "job_result_failed", "op": <op>, "job_id": <job_id>, "error_type": <例外的類別名稱>}`，不受 `DEBUG_MODE` 影響，再 SHALL 讓同一個例外往外拋，並 SHALL NOT 在這次呼叫印出 `job_result_ignored`。印這一行時發生的錯誤 SHALL 忽略，往外拋的仍是原本的例外。其他操作 SHALL NOT 印出這兩種紀錄。

**紀錄裡的 `job_id`**：兩種紀錄都只在事件的 `job_id` 是字串時帶這個欄位，並 SHALL 最多只寫前 64 個字元；正常的任務 ID 是 36 個字元。

#### Scenario: Store a claimed worker result

- **GIVEN** 保存的 AI 任務 `00000000-0000-4000-8000-000000000010` 如表列，`created_at` 是 `1900000000`，`expires_at` 是 `1900000480`
- **WHEN** 任務服務在表列的時間收到表列的請求
- **THEN** 回傳表列的結果，保存的任務最後如表列；只有表列的原因不是「無」時印出一行 `job_result_ignored`，表列有 `status` 時帶它，原因是 `not_processing`、`claim_mismatch` 或 `expired` 時帶 `parser: "ai"`

##### Example: Result outcomes

代號 A 是 `00000000-0000-4000-8000-0000000000a1`，代號 B 是 `00000000-0000-4000-8000-0000000000b2`。結果 R 是 `{"total_images": 2, "successful_downloads": 2, "failure_downloads": 0, "image_urls": ["https://blogfiles.pstatic.net/fixture/a.jpg?type=w3840", "https://blogfiles.pstatic.net/fixture/b.jpg?type=w3840"], "errors": [], "elapsed_time": 42.5}`。

| 保存的任務 | 請求 | 現在時間 | 結果 | 之後保存的任務 | 紀錄的原因 |
| --- | --- | --- | --- | --- | --- |
| `processing`，以代號 A 認領 | `complete`，代號 A，結果 R | `1900000300` | `ok: true` | `completed`，`result` 是 R，`updated_at` 是 `1900000300` | 無 |
| `processing`，以代號 A 認領 | `fail`，代號 A，結果的 `errors` 是 `["服務暫時無法解析這篇文章，請稍後再重新提交。"]` | `1900000300` | `ok: true` | `failed`，結果是請求的結果，`updated_at` 是 `1900000300` | 無 |
| `processing`，以代號 A 認領 | `fail`，代號 A，`timed_out: true` | `1900000460` | `ok: true` | `failed`，`result.errors` 是 `["AI 解析逾時，請重新提交文章。"]`，`result.elapsed_time` 是 `460` | 無 |
| `processing`，以代號 A 認領 | `complete`，代號 A，結果 R | `1900000480` | `expired` | `failed`，結果是逾時結果，`result.elapsed_time` 是 `480` | `expired` |
| `completed`，結果是 R，以代號 A 認領 | `complete`，代號 A，結果 R | `1900000310` | `not_processing` 與 `status: "completed"` | 不變 | `not_processing` 與 `status: "completed"` |
| `processing`，以代號 A 認領 | `complete`，代號 B，結果 R | `1900000300` | `claim_mismatch` | 不變 | `claim_mismatch` |
| `processing`，`worker_claimed_at` 是 `null` | `fail`，代號 A，`timed_out: true` | `1900000300` | `claim_mismatch` | 不變 | `claim_mismatch` |
| 沒有任務 | `complete`，代號 A，結果 R | `1900000300` | `not_found` | 沒有任務 | `not_found` |

#### Scenario: Let Lambda retry a contended result

- **GIVEN** 以代號 A 認領的 `processing` AI 任務，連續 3 次條件寫入都被其他寫入搶先，而那些寫入都讓任務維持 `processing`、以代號 A 認領
- **WHEN** 任務服務收到帶代號 A 的 `complete`
- **THEN** 這次呼叫以函式錯誤結束，保存的任務仍是 `processing`，任務服務剛好印出一行 `job_result_failed`，帶 `op: "complete"`、任務的 `job_id` 與 `error_type: "JobConflictError"`，沒有 `job_result_ignored`

#### Scenario: Log a result that arrives after a status query failed the job

- **GIVEN** 保存的 AI 任務 `00000000-0000-4000-8000-000000000010` 是 `processing`，以代號 A 認領，`created_at` 是 `1900000000`，`expires_at` 是 `1900000480`
- **WHEN** 任務服務在 `1900000485` 回應這個任務的 `GET /api/jobs/{job_id}`，接著在 `1900000500` 收到帶代號 A 與結果 R 的 `complete`
- **THEN** 狀態查詢回 HTTP 500 與 `status: "failed"`，把任務改成 `failed`，結果是逾時結果，`result.elapsed_time` 是 `485`，不印 `job_result_ignored` 或 `job_result_failed`；`complete` 回傳 `not_processing` 與 `status: "failed"`，任務不變，任務服務印出一行 `job_result_ignored`，帶 `op: "complete"`、`reason: "not_processing"`、`status: "failed"` 與 `parser: "ai"`

#### Scenario: Log the parser of an ignored result

- **GIVEN** 保存的任務如表列，代號 A 是 `00000000-0000-4000-8000-0000000000a1`，結果 R 是情境「Store a claimed worker result」的結果 R
- **WHEN** 任務服務在表列的時間收到帶代號 A 與結果 R 的 `complete`
- **THEN** 印出一行 `job_result_ignored`，帶 `op: "complete"` 與表列的欄位，除了 `event`、`op`、`job_id` 與這些欄位以外沒有其他欄位

##### Example: Logged parser

| 保存的任務 | 現在時間 | 紀錄的欄位 |
| --- | --- | --- |
| `processing` 的一般任務，`parser: "regular"`，以代號 A 認領，`expires_at` 是 `1900000480` | `1900000480` | `reason: "expired"`、`parser: "regular"` |
| `failed` 的任務，沒有 `parser`（change `04-forward-photo-submissions-to-job-service` 之前由照片函式建立的一般任務） | `1900000300` | `reason: "not_processing"`、`status: "failed"`、`parser: null` |
| `processing` 的一般任務，`parser: "regular"`，以代號 B `00000000-0000-4000-8000-0000000000b2` 認領 | `1900000300` | `reason: "claim_mismatch"`、`parser: "regular"` |
| 沒有任務 | `1900000300` | `reason: "not_found"` |

#### Scenario: 紀錄裡過長的任務 ID 只留前 64 個字元

- **GIVEN** `op` 是 `complete`，`job_id` 是表列的長度，其他欄位都符合格式
- **WHEN** 任務服務處理這個事件，結果如表列
- **THEN** 印出表列的紀錄，它的 `job_id` 是表列的長度，內容是原本的開頭

##### Example: 紀錄裡任務 ID 的長度

| 事件的 `job_id` | 結果 | 紀錄 | 紀錄裡 `job_id` 的長度 |
| --- | --- | --- | --- |
| 5000 個字元 | `bad_request` | `job_result_ignored` | 64 |
| 65 個字元 | `bad_request` | `job_result_ignored` | 64 |
| 64 個字元 | `bad_request` | `job_result_ignored` | 64 |
| 小寫 UUID，36 個字元 | 以函式錯誤結束 | `job_result_failed` | 36 |

#### Scenario: 印紀錄失敗時仍拋出原本的例外

- **GIVEN** 讀取任務時 S3 回 `AccessDenied`，而且印出 `job_result_failed` 時也發生錯誤
- **WHEN** 任務服務收到這個任務的 `complete` 或 `fail`
- **THEN** 這次呼叫以 S3 的 `AccessDenied` 結束，不是印紀錄的錯誤

### Requirement: The job service stores the extraction log

任務服務 SHALL 接受 `{"op": "save_extraction_log", "job_id": <小寫 UUID>, "claim_token": <小寫 UUID>, "logs": <JSON 陣列>}`，由認領任務的擷取 worker 以同步方式送出，並 SHALL 依這個順序判斷：

1. 任務不存在：回傳 `not_found`。
2. `worker_claim_token` 和請求的 `claim_token` 不同，包括沒有 worker 認領的任務，以及認領時沒有記下代號的任務：回傳 `claim_mismatch`。
3. 其他任務：SHALL 把物件 `jobs/{job_id}/{job_id}_logs.json` 寫成 `{"job_id": <job_id>, "logs": <請求的 logs>}`，取代這個任務先前的 log，並 SHALL 回傳 `{"ok": true}`。

這個操作 SHALL NOT 改變任務文件，也 SHALL NOT 依任務的狀態或期限決定，因為 worker 在送出結果與處理逾時之後才保存 log。`logs` 的元素 SHALL 照原樣保存。`job_id` 或 `claim_token` 不是小寫 UUID，或 `logs` 不是 JSON 陣列時，SHALL 回傳 `bad_request`，不讀寫任何 S3 物件。S3 的錯誤 SHALL 讓這次呼叫以函式錯誤結束。

#### Scenario: Save the log of the worker that claimed the job

- **GIVEN** 保存的任務 `00000000-0000-4000-8000-000000000011` 如表列，還沒有 log 物件
- **WHEN** 任務服務收到 `{"op": "save_extraction_log", "job_id": "00000000-0000-4000-8000-000000000011", "claim_token": <代號 A>, "logs": [{"timestamp": 1900000020.5, "message": "開始擷取"}]}`
- **THEN** 回傳表列的結果，log 物件最後如表列，任務文件不變

##### Example: Log saving outcomes

代號 A 是 `00000000-0000-4000-8000-0000000000a1`，代號 B 是 `00000000-0000-4000-8000-0000000000b2`。

| 保存的任務 | 結果 | 之後的 log 物件 |
| --- | --- | --- |
| `processing`，以代號 A 認領 | `{"ok": true}` | `{"job_id": "00000000-0000-4000-8000-000000000011", "logs": [{"timestamp": 1900000020.5, "message": "開始擷取"}]}` |
| `completed`，以代號 A 認領 | `{"ok": true}` | 同上 |
| `failed`，結果是逾時結果，以代號 A 認領，`expires_at` 已過 | `{"ok": true}` | 同上 |
| `processing`，以代號 B 認領 | `claim_mismatch` | 沒有 |
| `processing`，`worker_claimed_at` 是 `null` | `claim_mismatch` | 沒有 |
| 沒有任務 | `not_found` | 沒有 |

#### Scenario: Replace an earlier log

- **GIVEN** 以代號 A 認領的 `completed` 任務，已有一筆紀錄的 log 物件
- **WHEN** 任務服務收到這個任務的 `save_extraction_log`，帶代號 A 與兩筆紀錄
- **THEN** 回傳 `{"ok": true}`，log 物件裡剛好是新的兩筆紀錄

### Requirement: Python callers log every job service call

Python 的任務服務客戶端（`jobs.client`）每次呼叫任務服務函式，不論來自打包服務還是擷取 worker，SHALL 以 `helper.log_event` 剛好印出一行 JSON 物件，不受 `DEBUG_MODE` 影響。事件與欄位名稱和 Go 客戶端的 `job_service_call` 紀錄相同：`event`（`job_service_call`）、`op`（送出的操作）、`job_id`（只有請求的 `job_id` 是字串時才有）、`outcome` 與 `duration_ms`（從呼叫之前到知道結果之後的毫秒數，整數）。呼叫失敗而且 AWS 錯誤帶有錯誤代碼或 HTTP 狀態碼時，這一行 SHALL 另外帶 `error_code` 與 `error_http_status`；否則 SHALL NOT 帶這兩個欄位，Lambda 以 202 以外的狀態碼回應非同步呼叫也是這樣，因為它不是 AWS 錯誤。`outcome` SHALL 是下列其中之一：

- `ok`：同步呼叫回傳 `ok: true`。
- `queued`：Lambda 接受了非同步呼叫（`InvocationType: "Event"`）。
- 任務服務回應的錯誤代號，例如 `not_found` 或 `already_claimed`：同步呼叫回傳 `ok: false` 與認得的代號。
- `throttled`：任務服務沒有並行名額，Lambda 拒絕呼叫。
- `function_error`：任務服務以函式錯誤結束。
- `not_json_object`：回應不是 JSON 物件。
- `malformed_response`：回應是 JSON 物件，但不是預期的形狀，包括 `claim` 成功卻沒有整數的 `job.expires_at`；或 Lambda 以 202 以外的狀態碼回應非同步呼叫。
- `unknown_error_code`：回應帶的錯誤代號是呼叫端不認得的。
- `request_too_large`：請求超過這種呼叫方式的上限，沒有送出。
- `timeout`：連線到 Lambda 或讀取回應逾時。
- `connection_error`：連不到 Lambda 服務。
- `invoke_error`：其他任何 AWS 錯誤。

擷取 worker 用認領回來的 `expires_at` 計算完成期限，所以 `claim` 成功時客戶端 SHALL 確認它是整數（布林值不算）；`get_packageable` SHALL NOT 檢查，因為已完成的任務不論 `expires_at` 是什麼都可以打包。

呼叫端送出的每一次呼叫 SHALL 各印一行，所以 worker 以同一個代號再送一次的 `claim` 會印第二行。AWS SDK 在一次呼叫裡自己做的重試，例如非同步 `complete` 或 `fail` 的第二次嘗試，屬於那一次呼叫，SHALL NOT 另外印一行。這一行 SHALL NOT 包含請求的 `result`、`logs`、`blog_url`、`claim_token`、函式名稱或 ARN，也不包含錯誤訊息的內容。

#### Scenario: Log each job service call of the extraction worker

- **GIVEN** 保存的 `processing` 一般任務，以及回傳 2 個照片網址的擷取
- **WHEN** 擷取 worker 處理這個任務
- **THEN** 標準輸出依序有一行 `op: "claim"`、`outcome: "ok"` 的 `job_service_call`，一行 `op: "complete"`、`outcome: "queued"`，一行 `op: "save_extraction_log"`、`outcome: "ok"`，每一行都帶任務的 `job_id` 與整數的 `duration_ms`

#### Scenario: Log the outcome of a failed call

- **WHEN** 擷取 worker 或打包服務呼叫任務服務，而呼叫以表列的方式結束
- **THEN** 這次呼叫的 `job_service_call` 有表列的 `outcome`

##### Example: Call outcomes

| 呼叫怎麼結束 | `outcome` |
| --- | --- |
| `claim` 回傳代號 `already_claimed` | `already_claimed` |
| `get_packageable` 回傳代號 `not_ready` | `not_ready` |
| Lambda 以 `TooManyRequestsException` 拒絕呼叫 | `throttled`，帶 `error_code: "TooManyRequestsException"` 與 `error_http_status: 429` |
| 回應帶 `FunctionError: "Unhandled"` | `function_error` |
| 回應是 JSON 文字 `[]` | `not_json_object` |
| `claim` 的回應是 `{"ok": true}`，沒有 `job` | `malformed_response` |
| `claim` 的回應是 `ok: true`，`job` 沒有 `expires_at` | `malformed_response` |
| `claim` 的回應是 `ok: true`，`job.expires_at` 是 `true` | `malformed_response` |
| 回應帶代號 `teapot` | `unknown_error_code` |
| `complete` 的請求長 262145 個位元組 | `request_too_large`，而且沒有呼叫 |
| `complete` 的非同步呼叫，Lambda 回應的狀態碼是 200 | `malformed_response`，沒有 `error_code` 與 `error_http_status` |
| 讀取逾時 | `timeout` |
| Lambda 以 `AccessDeniedException` 拒絕呼叫 | `invoke_error`，帶 `error_code: "AccessDeniedException"` 與 `error_http_status: 403` |
