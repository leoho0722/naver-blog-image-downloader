## MODIFIED Requirements

### Requirement: The job service accepts regular job submissions

任務服務收到 `routeKey` 是 `POST /api/photos` 的 HTTP API 事件時，SHALL 處理一般任務的提交；除了這個需求另外規定的部分，請求的規則、訊息與回應碼 SHALL 和 Go 後端的 `POST /api/photos/agent` 相同。它 SHALL 依下面的順序檢查請求，遇到第一個不合格的項目就回 HTTP 400，`error` 是列出的訊息接著 `（錯誤代碼：<value>）`，代碼是 `photo-jobs` 需求「Photo job submissions name the reason for a rejected request with an error code」對那個問題指定的代碼；這時 SHALL NOT 呼叫任何任務服務操作，也 SHALL NOT 呼叫任何 Lambda 函式：

1. 本文 SHALL NOT 標成 `isBase64Encoded`（2003），SHALL 存在而且不是空的（2001），SHALL 能以 UTF-8 編碼（2017），以 UTF-8 計算 SHALL 最多 16384 位元組（2002）；並 SHALL 通過 `request_body.inspect_request_body` 的檢查，檢查時拒絕重複的欄位名稱、數字以精確的十進位讀取（依回報的原因是 2011、2012、2017、2013 或 2014），所以任何一個 JSON 物件裡有重複的欄位名稱都不合格，不論重複的值是否相同；SHALL 沒有 `blog_url` 以外的欄位（2015）；有 `blog_url` 時，它 SHALL 是字串或 `null`（2016）。不合格時回 `這次送出的內容無法處理，請重新整理頁面後再試一次。`。
2. `blog_url` SHALL 通過 `blog_url.normalize_blog_url`。沒有這個欄位或值是 `null`（2021），以及值不合格（2022）時，回 `請貼上單篇 Naver 部落格文章的網址。`。
3. 名稱不分大小寫等於 `Idempotency-Key` 的標頭 SHALL 剛好有一個；去掉前後空白之後，它的值 SHALL 是 8-4-4-4-12 形式的 UUID，大小寫都可以，版本位數是 `1` 到 `8`，變體位數是 `8`、`9`、`a` 或 `b`（大小寫都可以）。不合格時回 `這次送出的內容無法處理，請重新整理頁面後再試一次。`，標頭的數量不是一個時代碼是 2031，其他情況是 2032。這個 UUID 的小寫形式就是 `job_id`。

接著任務服務 SHALL 讀取環境變數 `EXTRACTION_FUNCTION_NAME`；沒有設定或是空的時，SHALL 在呼叫任何任務服務操作之前，讓這次呼叫以函式錯誤結束。它 SHALL 經由和其他呼叫端相同的內部請求處理呼叫 `create`，內容是 `{"op": "create", "job_id": <job_id>, "blog_url": <正規化的網址>, "parser": "regular"}`，並 SHALL 依結果回應：

- `next: "dispatch"`：派送擷取 worker，依派送的結果回應。
- `next: "accepted"`：HTTP 202 與 `{"job_id": <job_id>, "status": "processing"}`，不派送。
- `next: "failed"`：HTTP 500 與 `{"error": <訊息>}`，訊息是任務的 `result.errors` 裡第一個不是空白的字串；沒有時是不為空白的 `result.error` 字串；都沒有時是 `照片擷取失敗，請稍後再重新提交。`。
- `conflict` 帶 `field: "parser"`：HTTP 409 與 `{"error": "這次送出與先前的請求衝突，請重新送出一次。"}`。
- `conflict` 帶 `field: "blog_url"`：HTTP 409 與 `{"error": "這次送出與先前另一篇文章的請求衝突，請重新送出一次。"}`。
- 其他任何錯誤代號，或 `conflict` 沒有帶上面兩種 `field`：HTTP 503 與 `{"error": "服務暫時忙碌，請稍後再試一次。"}`。這一點和 Go 端點不同：提交入口與 `create` 在同一個映像裡，不會遇到比自己新的 `field`。

派送時，任務服務 SHALL 剛好呼叫一次 `EXTRACTION_FUNCTION_NAME` 指定的函式，`InvocationType` 是 `"Event"`，關閉 AWS SDK 自己的重試，payload 是 `{"_async_worker": true, "_worker_type": "photos", "job_id": <job_id>}`；worker 從它認領的任務讀取文章網址。結果 SHALL 這樣分類：以 HTTP 狀態碼 202 回應的是已確認；HTTP 狀態碼是 400、403、404 或 413 的 AWS 錯誤是確定被拒絕；其他每一種結果，包括逾時、連線錯誤、節流（HTTP 429）、函式更新衝突（HTTP 409）、服務錯誤、狀態碼不是 202 的回應，以及呼叫本身拋出的任何例外，都是結果不明。

- 已確認的派送 SHALL 回 HTTP 202、`job_id` 與 `status: "processing"`，任務服務 SHALL NOT 呼叫 `confirm_dispatch`：一般任務在 worker 認領時才算受理，重複的派送在 `claim` 時會得到 `already_claimed`。
- `create` 回 `created: true` 而派送確定被拒絕時，SHALL 對這個任務呼叫 `reject_dispatch`，並依它的 `next`，以 `create` 的 `accepted` 與 `failed` 相同的方式回應；它回錯誤時 SHALL 回 HTTP 503。
- `create` 回 `created: false` 時，先前以同一把 key 送來的請求已經得到 `next: "dispatch"`，那次派送可能已經在排隊，所以這次確定被拒絕證明不了先前的結果：任務服務 SHALL 和結果不明一樣回 HTTP 503 與 `{"error": "服務暫時忙碌，請稍後再試一次。"}`，SHALL NOT 為它呼叫 `reject_dispatch` 或任何其他任務服務操作，任務 SHALL 維持 `processing`。
- 結果不明時 SHALL 回 HTTP 503，任務 SHALL 維持 `processing`，所以以同一把 `Idempotency-Key` 再送一次會再派送這個任務。

每個 HTTP 400 與 409 的回應，以及每個 HTTP 503 的回應（派送結果不明、重送的派送確定被拒絕這兩種除外），不論 `DEBUG_MODE` 是什麼，SHALL 以 `helper.log_event` 印出剛好一行 `submit_rejected`，帶 `http_status`、列出的 `reason`；請求檢查得到的 HTTP 400 另有 `error_code` 與 `error_meaning`；請求通過檢查之後另有 `job_id`；`reason` 是 `job_service_rule_error` 時另有 `job_service_operation` 與 `job_service_outcome`。每次沒有確認的派送 SHALL 印出剛好一行 `dispatch_failure`，帶 `job_id`、`failure_kind`（`rejected` 或 `outcome_unknown`）、`error_type`，以及 AWS 錯誤有帶時的 `error_code` 與 `error_http_status`；重送的派送確定被拒絕時，`failure_kind` SHALL 是 `rejected`。任務服務 SHALL 在派送一失敗就印出這一行，先於呼叫 `reject_dispatch` 或回應，所以 `reject_dispatch` 之後讓這次呼叫以函式錯誤結束時，這一行也已經印出。

事件名稱、欄位名稱與 `reason` 的值 SHALL 和 Go 後端對相同情況使用的一樣；任何一行 SHALL NOT 包含送出的網址、函式名稱或 ARN，或帳號 ID。這條路由的每個回應 SHALL 帶 `response_builder.build_response` 加在每個 API 回應上的標頭，SHALL NOT 帶 `Cache-Control`。這條路由 SHALL 只透過 `create` 與 `reject_dispatch` 讀寫 S3 物件。派送以外的任何其他錯誤，例如 S3 錯誤，SHALL 讓這次呼叫以函式錯誤結束。

#### Scenario: Accept a new regular submission

- **GIVEN** 任務 `00000000-0000-4000-8000-000000000011` 不存在，`EXTRACTION_FUNCTION_NAME` 指定照片函式
- **WHEN** 任務服務收到 `POST /api/photos`，本文是 `{"blog_url": "https://m.blog.naver.com/fixture-user/225000000011"}`，標頭是 `Idempotency-Key: 00000000-0000-4000-8000-000000000011`，派送以 HTTP 202 回應
- **THEN** 回應是 HTTP 202 與 `{"job_id": "00000000-0000-4000-8000-000000000011", "status": "processing"}`；保存的任務有 `parser: "regular"`、`blog_url` 是 `https://blog.naver.com/fixture-user/225000000011`、`dispatch_confirmed_at` 是 `null`；照片函式被呼叫一次，`InvocationType` 是 `"Event"`，內容是 `{"_async_worker": true, "_worker_type": "photos", "job_id": "00000000-0000-4000-8000-000000000011"}`

#### Scenario: Reject a request that fails the checks

- **GIVEN** 沒有保存的任務
- **WHEN** 任務服務收到 `POST /api/photos`，本文與標頭如表列
- **THEN** 回應是 HTTP 400 與表列的 `error`，沒有讀寫 S3 物件，沒有呼叫 Lambda 函式，並印出一行 `reason: "invalid_request"` 的 `submit_rejected`，`error_code` 與 `error_meaning` 是那個 `error` 最後的代碼與它的意思

##### Example: Rejected submission requests

有效的 key 是 `00000000-0000-4000-8000-000000000011`；文章網址是 `https://blog.naver.com/fixture-user/225000000011`。

| 本文 | `Idempotency-Key` 標頭 | `error` |
| --- | --- | --- |
| `{"action": "download", "blog_url": <文章網址>}`（Web 1.9.0 之前的頁面） | 沒有 | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2015）` |
| `{"action": "status", "job_id": "00000000-0000-4000-8000-000000000011"}` | 沒有 | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2015）` |
| 沒有本文 | 有效的 key | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2001）` |
| `{"blog_url": 123}` | 有效的 key | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2016）` |
| `{"blog_url": <文章網址>, "blog_url": "https://blog.naver.com/fixture-user/225000000099"}` | 有效的 key | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2014）` |
| `{"blog_url": <文章網址>, "blog_url": <文章網址>}` | 有效的 key | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2014）` |
| 標成 `isBase64Encoded` 的 `{"blog_url": <文章網址>}` | 有效的 key | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2003）` |
| `{"blog_url": <文章網址>, "note": "` 接著 16400 個 `a` 與 `"}` | 有效的 key | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2002）` |
| `{}` | 有效的 key | `請貼上單篇 Naver 部落格文章的網址。（錯誤代碼：2021）` |
| `{"blog_url": null}` | 有效的 key | `請貼上單篇 Naver 部落格文章的網址。（錯誤代碼：2021）` |
| `{"blog_url": "https://blog.naver.com/fixture-user"}` | 沒有 | `請貼上單篇 Naver 部落格文章的網址。（錯誤代碼：2022）` |
| `{"blog_url": <文章網址>}` | 沒有 | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2031）` |
| `{"blog_url": <文章網址>}` | `not-a-uuid` | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2032）` |
| `{"blog_url": <文章網址>}` | `00000000-0000-0000-8000-000000000011`（版本是 `0`） | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2032）` |
| `{"blog_url": <文章網址>}` | 同時有 `Idempotency-Key` 與 `idempotency-key` | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2031）` |

#### Scenario: Answer a repeated submission from the stored job

- **GIVEN** 表列的已保存任務 `00000000-0000-4000-8000-000000000011`，`created_at` 是 `1900000000`，`expires_at` 是 `1900000480`
- **WHEN** 任務服務在 `1900000100` 收到帶那把 key 與表列 `blog_url` 的 `POST /api/photos`，有派送時以 HTTP 202 回應
- **THEN** 回應如表列，照片函式被呼叫的次數如表列

##### Example: Repeated submissions

| 保存的任務 | 送出的 `blog_url` | 回應 | 派送次數 |
| --- | --- | --- | --- |
| 一般，`processing`，`worker_claimed_at` 是 `null` | `https://blog.naver.com/fixture-user/225000000011` | HTTP 202，帶 `job_id` 與 `status: "processing"` | 1 |
| 一般，`processing`，已被 worker 認領 | `https://blog.naver.com/fixture-user/225000000011` | HTTP 202，帶 `job_id` 與 `status: "processing"` | 0 |
| 一般，`completed` | `https://blog.naver.com/fixture-user/225000000011` | HTTP 202，帶 `job_id` 與 `status: "processing"` | 0 |
| 一般，`failed`，`result.errors` 是 `["找不到文章中的照片"]` | `https://blog.naver.com/fixture-user/225000000011` | HTTP 500 與 `{"error": "找不到文章中的照片"}` | 0 |
| 一般，`failed`，`result` 是 `{"error": "瀏覽器啟動失敗"}` | `https://blog.naver.com/fixture-user/225000000011` | HTTP 500 與 `{"error": "瀏覽器啟動失敗"}` | 0 |
| 一般，`processing` | `https://blog.naver.com/fixture-user/225000000099` | HTTP 409 與 `{"error": "這次送出與先前另一篇文章的請求衝突，請重新送出一次。"}` | 0 |
| AI，`processing` | `https://blog.naver.com/fixture-user/225000000011` | HTTP 409 與 `{"error": "這次送出與先前的請求衝突，請重新送出一次。"}` | 0 |

#### Scenario: Answer by the dispatch outcome

- **GIVEN** 任務 `00000000-0000-4000-8000-000000000011` 不存在
- **WHEN** 任務服務收到帶那把 key 的有效提交，派送的結果如表列
- **THEN** 回應、保存的任務與印出的紀錄如表列

##### Example: Dispatch outcomes

| 派送 | 回應 | 保存的任務 | 印出的紀錄 |
| --- | --- | --- | --- |
| 以 HTTP 202 回應 | HTTP 202 | `processing`，`dispatch_confirmed_at` 是 `null` | 沒有 |
| AWS 錯誤 `AccessDeniedException`，HTTP 403 | HTTP 500 與 `{"error": "服務暫時無法開始處理這篇文章，請稍後再重新提交。"}` | `failed`，帶 `reject_dispatch` 的結果 | 一行 `failure_kind: "rejected"` 的 `dispatch_failure` |
| AWS 錯誤 `TooManyRequestsException`，HTTP 429 | HTTP 503 與 `{"error": "服務暫時忙碌，請稍後再試一次。"}` | `processing` | 一行 `failure_kind: "outcome_unknown"` 的 `dispatch_failure` |
| AWS 錯誤 `ResourceConflictException`，HTTP 409 | HTTP 503 與 `{"error": "服務暫時忙碌，請稍後再試一次。"}` | `processing` | 一行 `failure_kind: "outcome_unknown"` 的 `dispatch_failure` |
| 讀取逾時 | HTTP 503 與 `{"error": "服務暫時忙碌，請稍後再試一次。"}` | `processing` | 一行 `failure_kind: "outcome_unknown"` 的 `dispatch_failure` |

#### Scenario: Keep a repeated submission processing when its dispatch is definitely rejected

- **GIVEN** 保存的一般任務 `00000000-0000-4000-8000-000000000011` 是 `processing`，`worker_claimed_at` 是 `null`，`blog_url` 是 `https://blog.naver.com/fixture-user/225000000011`，`created_at` 是 `1900000000`，`expires_at` 是 `1900000480`
- **WHEN** 任務服務在 `1900000100` 收到帶那把 key 與那個 `blog_url` 的 `POST /api/photos`，派送以表列的 AWS 錯誤結束
- **THEN** 回應是 HTTP 503 與 `{"error": "服務暫時忙碌，請稍後再試一次。"}`；保存的任務不變，仍是 `processing`；沒有呼叫 `reject_dispatch`，也沒有寫入 S3 物件；標準輸出剛好有一行 `dispatch_failure`，`job_id` 是 `00000000-0000-4000-8000-000000000011`、`failure_kind` 是 `rejected`，`error_code` 與 `error_http_status` 如表列；沒有印出 `submit_rejected`

##### Example: Definite rejections of a repeated dispatch

| AWS 錯誤 | `error_code` | `error_http_status` |
| --- | --- | --- |
| `InvalidRequestContentException`，HTTP 400 | `InvalidRequestContentException` | `400` |
| `AccessDeniedException`，HTTP 403 | `AccessDeniedException` | `403` |
| `ResourceNotFoundException`，HTTP 404 | `ResourceNotFoundException` | `404` |
| `RequestTooLargeException`，HTTP 413 | `RequestTooLargeException` | `413` |

#### Scenario: Log a rejected dispatch before reject_dispatch fails

- **GIVEN** 任務 `00000000-0000-4000-8000-000000000011` 不存在；`create` 存好這個任務之後，每一次 S3 讀寫都以 `AccessDenied` 失敗
- **WHEN** 任務服務收到帶那把 key 的有效提交，派送以 AWS 錯誤 `AccessDeniedException`（HTTP 403）結束，所以任務服務呼叫 `reject_dispatch`，而 `reject_dispatch` 拋出那個 S3 錯誤
- **THEN** 這次呼叫以函式錯誤結束，標準輸出剛好有一行 `dispatch_failure`，`job_id` 是 `00000000-0000-4000-8000-000000000011`、`failure_kind` 是 `rejected`、`error_code` 是 `AccessDeniedException`、`error_http_status` 是 403，而且在錯誤結束這次呼叫之前就已印出

#### Scenario: Log the reason of a rejected submission

- **WHEN** 任務服務以表列的回應回答一次提交
- **THEN** 它印出剛好一行 `submit_rejected`，`reason` 如表列

##### Example: Rejection reasons

| 回應 | `reason` |
| --- | --- |
| 請求檢查得到的 HTTP 400 | `invalid_request`，帶 `error` 最後那個代碼的 `error_code` 與 `error_meaning` |
| `conflict` 帶 `field: "parser"` 的 HTTP 409 | `key_bound_to_other_job` |
| `conflict` 帶 `field: "blog_url"` 的 HTTP 409 | `key_used_for_other_article` |
| `create` 回 `unavailable` 的 HTTP 503 | `job_service_rule_error`，帶 `job_service_operation: "create"` 與 `job_service_outcome: "unavailable"` |

#### Scenario: Stop before creating a job when the worker is not configured

- **GIVEN** 沒有設定 `EXTRACTION_FUNCTION_NAME`
- **WHEN** 任務服務收到有效的提交
- **THEN** 這次呼叫以函式錯誤結束，沒有建立任務，也沒有呼叫 Lambda 函式
