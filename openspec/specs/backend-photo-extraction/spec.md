# backend-photo-extraction Specification

## Purpose

Python's regular photo extraction: the job service accepts a Naver Blog URL through `POST /api/photos` and dispatches the extraction worker, the photo function runs only that worker, which extracts the photo URLs in the background, and `GET /api/jobs/{job_id}` reports the stored job state. It also fixes where regular job documents and extraction logs are stored, which the packaging flow and operators rely on.

## Requirements

### Requirement: Extraction worker publishes the job result

照片函式（只執行擷取 worker 的 Python 函式）收到帶 `_async_worker` 與 `_worker_type: "photos"` 的事件，或帶 `_async_worker` 而沒有 `_worker_type` 的事件時，SHALL 對事件的 `job_id` 執行擷取 worker。worker SHALL 忽略事件帶的 `blog_url`，使用它認領到的任務的 `blog_url`。worker 讀寫任務與保存擷取 log，SHALL 只透過照片函式的環境變數 `JOB_SERVICE_FUNCTION_NAME` 指定的任務服務函式，SHALL NOT 自己讀寫 `jobs/` 底下的任何物件。

**認領**：worker SHALL 先依 `photo-jobs` 需求「Each photo job runs its extraction at most once」認領任務，以同步方式呼叫任務服務，內容是 `{"op": "claim", "job_id": <job_id>, "claim_token": <新的小寫 UUID 第 4 版>, "request_id": <這次呼叫的 Lambda request id>, "parser": "regular"}`，並依結果決定：

- 任務服務回傳任務：worker 以這份任務繼續。
- 代號是 `not_found` 或 `not_processing`、`already_claimed`，或 `expired`：不論 `DEBUG_MODE` 是什麼，worker SHALL 以 `helper.log_event` 印出剛好一行 JSON 物件 `{"event": "extraction_skipped", "job_id": <job_id>, "reason": <reason>}`，`reason` 依序是 `job_not_processing`、`already_claimed`、`job_expired`，並正常結束。
- worker 認得的其他任務服務規則代號，例如 `conflict`、`malformed` 或 `bad_request`：worker SHALL 印出同一行，`reason` 是 `claim_refused`，另有 `error_code` 欄位放那個代號，並正常結束。
- 代號是 `unavailable`，或任務服務沒有並行名額而被 Lambda 拒絕：這次呼叫 SHALL 以錯誤結束，讓 Lambda 重新送達事件。
- 呼叫被確定拒絕，也就是 AWS 回 HTTP 400、403、404 或 413（例如沒有呼叫權限、函式不存在）：認領一定沒有執行，worker SHALL NOT 送出第二次，這次呼叫 SHALL 以錯誤結束，讓 Lambda 重新送達事件。
- 其他呼叫失敗，例如函式錯誤、逾時、回應的形狀不符，或 worker 不認得的錯誤代號：worker SHALL 以同一個認領代號把同一個請求再送一次，並依上面的規則處理第二次的結果；第二次又是這一類失敗時，這次呼叫 SHALL 以錯誤結束。

worker 沒有拿到任務時，SHALL NOT 開始擷取或啟動瀏覽器，也 SHALL NOT 對任務服務送出其他請求。

**完成期限**：worker 的完成期限 SHALL 是「這次呼叫結束的時間（以 Lambda context 的剩餘時間計算）」與「認領到的任務的 `expires_at`」兩者較早的那一個再往前 20 秒。worker SHALL 檢查兩次完成期限：認領到任務之後，以及啟動瀏覽器之前的清理做完之後。任何一次發現期限已過，SHALL NOT 開始擷取，SHALL 印出 `reason` 是 `finishing_deadline_passed` 的 `extraction_skipped`，並送出帶 `timed_out: true` 的 `fail`。期限還沒過時，worker SHALL 在需求「Python opens only Naver blog URLs」的網址檢查之後擷取照片並寫回結果。

**結果**：擷取到至少一個圖片網址時，任務 SHALL 變成 `completed`；沒有圖片網址而擷取回報錯誤時 SHALL 變成 `failed`；沒有圖片網址也沒有錯誤時 SHALL 變成 `completed`。這三種情況寫回的 `result` SHALL 是擷取結果（`total_images`、`successful_downloads`、`failure_downloads`、`image_urls`、`errors`，以及四捨五入到小數兩位的 `elapsed_time`）；不存在的文章的結果 SHALL 另外帶 `failure_category`，依 `photo-jobs` 需求「不存在的文章以文章不存在的失敗結束」。擷取拋出例外時，任務 SHALL 變成 `failed`，`result` 是 `{"error": <例外訊息>}`。

**寫回**：worker SHALL 以非同步方式（`InvocationType: "Event"`）呼叫任務服務寫回結果。完成的任務送 `{"op": "complete", "job_id": <job_id>, "claim_token": <認領代號>, "result": <result>}`，失敗的任務送 `{"op": "fail", "job_id": <job_id>, "claim_token": <認領代號>, "result": <result>}`；任務服務會套用保存認領結果的規則，所以任務期限之後才到的結果不會讓任務變成 `completed`。

- `complete` 或 `fail` 請求的 JSON 文字超過 262144 位元組時，worker SHALL NOT 送出它，SHALL 改送 `fail`，結果是 `{"total_images": 0, "successful_downloads": 0, "failure_downloads": 0, "image_urls": [], "errors": [<訊息>], "elapsed_time": <擷取花的時間>}`；取代 `complete` 時訊息是 `解析出來的照片資料太多，無法保存，請改用照片較少的文章。`，取代 `fail` 時是 `照片擷取失敗，請稍後再重新提交。`。並 SHALL 印出 `{"event": "result_too_large", "job_id": <job_id>, "image_url_count": <被取代的請求裡的圖片網址數>, "max_request_bytes": 262144}`。剛好 262144 位元組的請求 SHALL 照常送出。
- 每個 `complete` 或 `fail` 最多 SHALL 嘗試兩次，每次最多等 1 秒連線、1 秒等 Lambda 回應；最後一次嘗試也失敗，才 SHALL 算沒有被接受。
- Lambda 沒有接受 `complete` 或 `fail` 時，worker SHALL 照下面的規則保存 log，然後讓這次呼叫以錯誤結束。

**逾時處理**：到完成期限時擷取還沒返回，worker SHALL 依序送出帶 `timed_out: true` 的 `fail`、依需求「Extraction worker leaves no browser files or processes behind」對 Lambda 的規定停止瀏覽器行程，再保存收集的 log；之後才到的擷取結果或例外 SHALL NOT 送出。逾時處理已經開始時，worker SHALL 在瀏覽器關閉後的清理與保存 log 之前等它做完，最多等到完成期限之後 12 秒；這段時間比逾時處理預估的時間長。到那時仍未做完，worker SHALL 照常清理、保存 log 並返回，逾時處理 SHALL NOT 再開始還沒開始的步驟，也 SHALL NOT 再停止任何行程，所以不會停止下一次呼叫的瀏覽器，也不會把下一次呼叫的 log 存進這個任務。放棄之前已經送出的那一個請求，回來時仍會印出自己的紀錄。

**保存 log**：只要 worker 認領了任務，SHALL 在等過逾時處理之後，以同步方式呼叫任務服務保存收集的 log，內容是 `{"op": "save_extraction_log", "job_id": <job_id>, "claim_token": <認領代號>, "logs": [...]}`，只嘗試一次，最多等 1 秒連線、3 秒等任務服務回應，所以最後保存的 log 有逾時處理的紀錄。保存 log 因為任何原因失敗時，worker SHALL 以 `helper.log_event` 印出 `{"event": "extraction_log_not_saved", "job_id": <job_id>, "error_type": <錯誤的類別名稱>}`，SHALL NOT 重試，也 SHALL NOT 因此讓這次呼叫以錯誤結束。

#### Scenario: Publish the extraction outcome

- **GIVEN** 一個保存中的 `processing` 任務，期限晚於這次呼叫的結束時間
- **WHEN** 擷取 worker 對這個任務執行
- **THEN** 任務服務剛好收到一個非同步的 `complete` 或 `fail` 請求，帶 worker 的認領代號與表列的結果，任務最後是表列的狀態

##### Example: extraction outcomes

| 擷取的結果 | 請求 | 保存的狀態 | `result` |
| --- | --- | --- | --- |
| 2 個圖片網址，沒有錯誤 | `complete` | `completed` | 列出兩個網址的擷取結果 |
| 0 個圖片網址，錯誤是 `["等待圖片元素超時"]` | `fail` | `failed` | 帶那個錯誤的擷取結果 |
| 0 個圖片網址，沒有錯誤 | `complete` | `completed` | `image_urls` 是空的擷取結果 |
| 拋出訊息是 `boom` 的例外 | `fail` | `failed` | `{"error": "boom"}` |

#### Scenario: Run the extraction worker for either kind of worker event

- **GIVEN** 一個保存中的 `processing` 任務，`blog_url` 是 `https://blog.naver.com/user/1`
- **WHEN** 照片函式收到表列的事件
- **THEN** 擷取 worker 認領任務，瀏覽器開啟 `https://blog.naver.com/user/1`，任務離開 `processing`

##### Example: worker events

| 事件 | 由誰送出 |
| --- | --- |
| `{"_async_worker": true, "_worker_type": "photos", "job_id": <job_id>}` | 任務服務的一般任務提交 |
| `{"_async_worker": true, "_worker_type": "photos", "job_id": <job_id>, "blog_url": "https://example.com/"}` | change `04-forward-photo-submissions-to-job-service` 之前照片函式的提交 |
| `{"_async_worker": true, "job_id": <job_id>}` | 沒有 worker 類型的事件 |

#### Scenario: Store the extraction log for every outcome

- **GIVEN** 一個保存中的 `processing` 任務
- **WHEN** 擷取 worker 以完成的結果或例外結束
- **THEN** 任務服務在 `complete` 或 `fail` 請求之後收到帶 worker 認領代號的 `save_extraction_log`，`jobs/{job_id}/{job_id}_logs.json` 是 `{"job_id": <job_id>, "logs": [...]}`，至少有一筆紀錄

#### Scenario: Skip a job that the worker cannot claim

- **GIVEN** 表列的保存中任務、較早的執行保存的任務 log `{"job_id": <job_id>, "logs": ["earlier run"]}`，而且這次呼叫還有 120 秒
- **WHEN** 擷取 worker 對這個任務執行
- **THEN** 沒有開始擷取，任務服務只收到 `claim` 請求，任務 log 不變，保存的任務如表列，這次呼叫正常結束，標準輸出剛好有一行這個任務的 `extraction_skipped`，欄位如表列

##### Example: jobs the worker skips

| 保存的任務 | `claim` 的結果 | 之後保存的任務 | 紀錄的欄位 |
| --- | --- | --- | --- |
| 沒有 | `not_found` | 沒有 | `reason: "job_not_processing"` |
| `completed`，1 個圖片網址 | `not_processing` | 不變 | `reason: "job_not_processing"` |
| `failed`，逾時的結果 | `not_processing` | 不變 | `reason: "job_not_processing"` |
| `processing`，已由較早的執行以另一個認領代號認領 | `already_claimed` | 不變 | `reason: "already_claimed"` |
| `processing`，已到 `expires_at` | `expired` | `failed`，逾時的結果，由任務服務寫入 | `reason: "job_expired"` |
| `processing` 的 AI 任務，`parser: "ai"` | `conflict` | 不變 | `reason: "claim_refused"`、`error_code: "conflict"` |
| `processing` 的一般任務 | 代號 `bad_request` | 不變 | `reason: "claim_refused"`、`error_code: "bad_request"` |

#### Scenario: Leave the event to Lambda when the job service is busy

- **GIVEN** 一個保存中的 `processing` 任務
- **WHEN** 擷取 worker 對這個任務執行，任務服務以表列的方式回應 `claim`
- **THEN** 這次呼叫以錯誤結束，沒有開始擷取，沒有印出 `extraction_skipped`，保存的任務不變

##### Example: busy job service

| `claim` 的結果 |
| --- |
| 任務服務沒有並行名額，Lambda 拒絕這次呼叫 |
| 代號 `unavailable` |

#### Scenario: 認領被確定拒絕時不再認領一次

- **GIVEN** 一個保存中的 `processing` 任務
- **WHEN** 擷取 worker 對這個任務執行，Lambda 以表列的錯誤拒絕 `claim`
- **THEN** 只送出一次 `claim`，沒有開始擷取，沒有印出 `extraction_skipped`，這次呼叫以錯誤結束，保存的任務不變

##### Example: 確定拒絕

| AWS 錯誤代碼 | HTTP 狀態碼 |
| --- | --- |
| `AccessDeniedException` | 403 |
| `ResourceNotFoundException` | 404 |

#### Scenario: Claim again with the same token when the outcome is unknown

- **GIVEN** 一個保存中的 `processing` 任務，任務服務已經保存第一次 `claim` 的認領，但那次呼叫回報函式錯誤
- **WHEN** 擷取 worker 對這個任務執行
- **THEN** worker 以同一個認領代號與 request id 送出第二次 `claim`，拿到任務，照片剛好擷取一次

#### Scenario: Claim again when the code is not recognized

- **GIVEN** 一個保存中的 `processing` 任務，第一次 `claim` 得到 `ok: false` 與代號 `teapot`
- **WHEN** 擷取 worker 對這個任務執行，第二次 `claim` 回傳任務
- **THEN** 第二次 `claim` 帶同一個認領代號與 request id，第一次的回答沒有印出 `extraction_skipped`，照片剛好擷取一次

#### Scenario: Bound the time of each job service call

- **WHEN** 擷取 worker 以表列的操作呼叫任務服務
- **THEN** 這次呼叫最多嘗試表列的次數，每次最多等表列的時間連線與等回應

##### Example: Call limits

| 操作 | 嘗試次數 | 等連線 | 等回應 |
| --- | --- | --- | --- |
| `complete` | 2 | 1 秒 | 1 秒 |
| `fail` | 2 | 1 秒 | 1 秒 |
| `save_extraction_log` | 1 | 1 秒 | 3 秒 |

#### Scenario: Fail a job whose finishing deadline passed during the claim

- **GIVEN** 一個保存中的 `processing` 任務，`expires_at` 是 1300，目前時間是 1281，這次呼叫還有 120 秒
- **WHEN** 擷取 worker 對這個任務執行
- **THEN** worker 認領任務，沒有開始擷取，印出一行 `reason: "finishing_deadline_passed"` 的 `extraction_skipped`，送出帶 `timed_out: true` 的 `fail`，並保存 log

#### Scenario: 開始前的清理用完時間時不啟動瀏覽器

- **GIVEN** 一個保存中的 `processing` 任務，認領之後完成期限還沒過，但啟動瀏覽器之前的清理做完時已經到完成期限
- **WHEN** 擷取 worker 對這個任務執行
- **THEN** 沒有啟動瀏覽器，印出一行 `reason: "finishing_deadline_passed"` 的 `extraction_skipped`，任務服務剛好收到一個帶 `timed_out: true` 的 `fail`，之後保存 log
- **AND** 標準輸出有 `phase` 是 `start` 與 `end` 的兩行 `extraction_resources`

#### Scenario: Mark the job failed before Lambda stops the extraction

- **GIVEN** 一個保存中的 `processing` 任務，`expires_at` 在 300 秒之後，這次呼叫還有 120 秒，擷取一直沒有返回
- **WHEN** 擷取 worker 對這個任務執行
- **THEN** worker 開始 100 秒後，任務服務收到帶 `timed_out: true` 的 `fail`，送出之後才停止瀏覽器行程，最後任務服務才收到 `save_extraction_log`；擷取之後才回傳 2 個圖片網址時，沒有送出 `complete`

#### Scenario: Finish before the job deadline when it comes first

- **GIVEN** 一個保存中的 `processing` 任務，`expires_at` 在 60 秒之後，這次呼叫還有 120 秒，擷取一直沒有返回
- **WHEN** 擷取 worker 對這個任務執行
- **THEN** worker 開始 40 秒後，任務服務收到帶 `timed_out: true` 的 `fail`

#### Scenario: Wait for the timeout handling before returning

- **GIVEN** 一個保存中的 `processing` 任務，這次呼叫還有 20.2 秒；擷取在逾時處理送出 `fail` 之後馬上回傳 2 個圖片網址，這時逾時處理還在停止瀏覽器行程，並在等候上限之內做完
- **WHEN** 擷取 worker 對這個任務執行
- **THEN** 逾時處理還在執行時 worker 沒有返回；做完之後 worker 返回，沒有送出 `complete`，最後保存的 log 有逾時處理對這個任務的紀錄

#### Scenario: 等不到逾時處理時放棄剩下的步驟

- **GIVEN** 一個保存中的 `processing` 任務，逾時處理已經送出 `fail`，但停止瀏覽器行程那一步超過等候上限仍沒有做完
- **WHEN** 擷取 worker 等到上限之後返回，同一個執行環境接著處理下一次呼叫，這時停止行程那一步才結束
- **THEN** 逾時處理沒有再停止其他行程，沒有再送出 `save_extraction_log`，也沒有在下一次呼叫收集的 log 裡加上任何紀錄

#### Scenario: Replace a request that is too large

- **GIVEN** 一個保存中的 `processing` 任務，擷取的結果讓表列的請求剛好是表列的位元組數
- **WHEN** 擷取 worker 寫回結果
- **THEN** 任務服務收到表列的請求

##### Example: request size

| 結果 | 請求的 JSON 文字 | 任務服務收到的請求 |
| --- | --- | --- |
| 完成 | 262144 位元組 | 那個 `complete` 請求 |
| 完成 | 262145 位元組 | `fail`，`errors: ["解析出來的照片資料太多，無法保存，請改用照片較少的文章。"]`，並印出一行 `result_too_large` |
| 失敗 | 262145 位元組 | `fail`，`errors: ["照片擷取失敗，請稍後再重新提交。"]`，並印出一行 `result_too_large` |

#### Scenario: Keep the outcome when the log cannot be stored

- **GIVEN** 一個保存中的 `processing` 任務，擷取回傳 2 個圖片網址
- **WHEN** 擷取 worker 對這個任務執行，`save_extraction_log` 因為任務服務沒有並行名額而被 Lambda 拒絕
- **THEN** 任務服務已經收到 `complete`，標準輸出有一行 `error_type: "ServiceThrottledError"` 的 `extraction_log_not_saved`，這次呼叫正常結束

#### Scenario: End with an error when the result cannot be sent

- **GIVEN** 一個保存中的 `processing` 任務，擷取回傳 2 個圖片網址
- **WHEN** Lambda 沒有接受非同步的 `complete`
- **THEN** worker 仍然送出 `save_extraction_log`，之後這次呼叫以錯誤結束


<!-- @trace
source: clean-up-extraction-edge-cases
updated: 2026-12-24
code:
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/browser_cleanup.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/router.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - infra/README.md
  - infra/photo-resources.yaml
tests:
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_debug_output_scope.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_http_helpers.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_routes.py
  - apps/backend/tests/test_workers.py
  - infra/contract/shared/photo_resources_test.go
  - apps/backend/tests/browser_fakes.py
  - apps/backend/tests/test_extraction_result.py
  - apps/backend/tests/test_extraction_in_chromium.py
-->

---
### Requirement: The job status route reports the stored regular job

`GET /api/jobs/{job_id}` 由任務服務依 `backend-job-service` 需求「The job service answers the job status route」回應，對沒有 `parser: "ai"` 標記的任務 SHALL 回傳保存的狀態。它 SHALL NOT 寫入 S3，唯一的例外是依需求「Regular jobs end at their deadline」把逾期的一般任務標成 `failed`，這時回應 SHALL 是寫入之後的任務。

- `processing` 的任務，`expires_at` 是還沒過的整數：SHALL 回 HTTP 200，帶 `job_id` 與 `status`；保存的結果是 `null` 時不帶 `result`。
- `processing` 的任務，`expires_at` 缺少、不是整數或是布林值：SHALL 回 HTTP 500 與 `{"error": "任務資料格式錯誤，無法查詢狀態。"}`，沒有其他欄位，而且 SHALL NOT 寫入任務，如需求「Regular jobs end at their deadline」所述。
- `completed` 的任務：SHALL 回 HTTP 200，帶 `job_id`、`status` 與保存的 `result`。
- `failed` 的任務，保存的 `result.failure_category` 是 `article_not_found`：SHALL 回 HTTP 404，帶 `job_id`、`status`、保存的 `result` 與 `error`。
- 其他 `failed` 的任務：SHALL 回 HTTP 500，帶 `job_id`、`status` 與保存的 `result`。

條件寫入連續 3 次失敗，而且最後一次之後讀到的任務仍然逾期時，路由 SHALL 回 HTTP 503 與 `{"error": "任務狀態更新發生競爭，請稍後重試。"}`。`pathParameters.job_id` 缺少、不是字串或是空字串的請求 SHALL 回 HTTP 400 與 `{"error": "缺少 job_id 參數"}`；S3 回報任務文件不存在（`NoSuchKey`）的 `job_id` SHALL 回 HTTP 404 與 `{"error": "任務不存在"}`。讀取任務時的其他 S3 錯誤，例如 `AccessDenied`，SHALL NOT 當成任務不存在；SHALL 讓任務服務的這次呼叫以函式錯誤結束。

#### Scenario: Query a stored regular job

- **GIVEN** 保存的一般任務如表列，期限還沒過
- **WHEN** 用戶端送出這個任務的 `GET /api/jobs/{job_id}`
- **THEN** 回應的狀態碼與內容如表列，而且沒有寫入 S3

##### Example: stored states

說明 M 是 `找不到這篇文章，可能已被刪除，或網址有誤。`。

| 保存的狀態 | 保存的結果 | HTTP 狀態碼 | 回應內容 |
| ------------- | ------------- | ----------- | ------------- |
| `processing` | `null` | 200 | `job_id`、`status: "processing"` |
| `completed` | 1 個照片網址 | 200 | `job_id`、`status: "completed"`、`result` |
| `failed` | `{"error": "boom"}` | 500 | `job_id`、`status: "failed"`、`result` |
| `failed` | `{"failure_category": "article_not_found", "errors": [M]}` | 404 | `job_id`、`status: "failed"`、`result`、`error: M` |

#### Scenario: Report an expired regular job as failed

- **GIVEN** 保存的 `processing` 一般任務，期限已過
- **WHEN** 用戶端送出這個任務的 `GET /api/jobs/{job_id}`
- **THEN** 保存的任務變成 `failed`，結果是逾時結果；回應是 HTTP 500，帶 `job_id`、`status: "failed"` 與這個結果

#### Scenario: Report a processing regular job without an integer deadline

- **GIVEN** 保存的 `processing` 任務如表列
- **WHEN** 用戶端送出這個任務的 `GET /api/jobs/{job_id}`
- **THEN** 回應是 HTTP 500 與 `{"error": "任務資料格式錯誤，無法查詢狀態。"}`，而且沒有寫入 S3

##### Example: Processing jobs without an integer deadline

| 保存的任務 |
| --- |
| `processing`、`parser: "regular"`、`created_at: 1000`，沒有 `expires_at` |
| `processing`、`parser: "regular"`，`expires_at` 是字串 `"1300"` |
| `processing`、`parser: "regular"`、`expires_at: true` |
| `processing`，沒有 `parser` 欄位，`created_at: 1000`，沒有 `expires_at` |

#### Scenario: Ask the client to retry when settlement keeps conflicting

- **GIVEN** 保存的 `processing` 一般任務已經逾期，而且 3 次條件寫入之前，都有另一個寫入者改了任務文件、任務仍是逾期的 `processing`
- **WHEN** 用戶端送出這個任務的 `GET /api/jobs/{job_id}`
- **THEN** 回應是 HTTP 503 與 `{"error": "任務狀態更新發生競爭，請稍後重試。"}`

#### Scenario: Reject a status query without a job ID

- **GIVEN** 保存了任意的任務
- **WHEN** 任務服務收到 `GET /api/jobs/{job_id}`，`pathParameters` 是 `{"job_id": ""}`
- **THEN** 回應是 HTTP 400 與 `{"error": "缺少 job_id 參數"}`

#### Scenario: Report an unknown job

- **GIVEN** 沒有保存 `missing-job` 這個任務，S3 對它的文件回 `NoSuchKey`
- **WHEN** 用戶端送出 `GET /api/jobs/missing-job`
- **THEN** 回應是 HTTP 404 與 `{"error": "任務不存在"}`

#### Scenario: Propagate an S3 error other than a missing job

- **GIVEN** 讀取 `locked-job` 的任務文件時，S3 回 `AccessDenied`
- **WHEN** 用戶端送出 `GET /api/jobs/locked-job`
- **THEN** 任務服務的這次呼叫以那個 S3 錯誤作為函式錯誤結束，沒有回傳回應，也沒有寫入 S3


<!-- @trace
source: restrict-extraction-browser-hosts
updated: 2026-12-22
code:
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/article.go
  - apps/backend-go/job_service_client.go
  - apps/backend-go/parser.go
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/article_page.py
  - apps/backend/src/extraction/browser_cleanup.py
  - apps/backend/src/extraction/browser_hosts.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/jobs/submission.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/request_body.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - contracts/job/README.md
  - contracts/job/operations.json
  - infra/README.md
tests:
  - apps/backend-go/article_not_found_test.go
  - apps/backend-go/article_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/submission_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/browser_fakes.py
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_article_page.py
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_browser_hosts.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_extraction_in_chromium.py
  - apps/backend/tests/test_extraction_result.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_operation_contracts.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_unavailable_article_flow.py
  - apps/backend/tests/test_workers.py
-->

---
### Requirement: Regular jobs end at their deadline

A regular job is a job document without the `parser: "ai"` marker. The deadline of a regular job SHALL be its `expires_at`, which SHALL be an integer and not a boolean; no deadline SHALL be derived from `created_at`. A regular job is expired when its stored status is `processing` and the current UTC Unix time in seconds is at or after its deadline. When the job service reads a `processing` regular job whose `expires_at` is missing, is not an integer, or is a boolean, to answer the job status route or `get_packageable`, it SHALL NOT write the job and SHALL report the job as malformed, the same as a `processing` AI job with such an `expires_at`: the job status route SHALL return HTTP 500 with `{"error": "任務資料格式錯誤，無法查詢狀態。"}`, and `get_packageable` SHALL return the code `malformed`. A `completed` or `failed` regular job SHALL be answered from its stored status whatever its `expires_at`. When the job service reads an expired regular job to answer the job status route or `get_packageable`, it SHALL mark the job `failed` with a conditional write that succeeds only when the job document is unchanged since that read, and SHALL then continue with the failed job. The failed job SHALL keep its other stored fields, SHALL set `updated_at` to the current time, and SHALL store the timeout result `{"total_images": 0, "successful_downloads": 0, "failure_downloads": 0, "image_urls": [], "errors": ["照片擷取逾時，請重新提交文章。"], "elapsed_time": <max(0, now - created_at) in seconds>}`, using the current time in place of a `created_at` that is missing or not a number. When the conditional write fails because the job changed, the job service SHALL read the job again and decide again from the stored state, up to 3 write attempts in total. A regular job that is not expired SHALL NOT be written by these reads. Every job created through the job service's `create` stores an integer `expires_at` 480 seconds after `created_at`.

#### Scenario: Settle an expired regular job on read

- **GIVEN** a stored regular job in the listed state, and the current time listed
- **WHEN** a client sends `GET /api/jobs/{job_id}` for that job
- **THEN** the stored job and the response follow the listed outcome

##### Example: deadline outcomes

| Stored job | Current time | Stored status afterwards | Response |
| ---------- | ------------ | ------------------------ | -------- |
| `processing`, `created_at: 1000`, `expires_at: 1300` | 1299 | `processing` | HTTP 200, `status: "processing"` |
| `processing`, `created_at: 1000`, `expires_at: 1300` | 1300 | `failed` with the timeout result, `elapsed_time: 300` | HTTP 500, `status: "failed"`, the timeout result |
| `processing`, `created_at: 1000`, no `expires_at` | 1300 | `processing`, unchanged | HTTP 500, `{"error": "任務資料格式錯誤，無法查詢狀態。"}` |
| `processing`, `created_at: 1000`, no `expires_at` | 1299 | `processing`, unchanged | HTTP 500, `{"error": "任務資料格式錯誤，無法查詢狀態。"}` |
| `processing`, no `created_at`, no `expires_at` | 999999 | `processing`, unchanged | HTTP 500, `{"error": "任務資料格式錯誤，無法查詢狀態。"}` |
| `completed`, `expires_at: 1300`, 1 image URL | 5000 | `completed`, unchanged | HTTP 200, `status: "completed"` |
| `completed`, no `parser` field, no `expires_at`, 1 image URL | 5000 | `completed`, unchanged | HTTP 200, `status: "completed"` |

#### Scenario: Report a processing regular job without an integer deadline to the packaging service

- **GIVEN** a stored `processing` regular job with `parser: "regular"`, `created_at: 1000`, and no `expires_at`
- **WHEN** the job service receives `{"op": "get_packageable", "job_id": <job_id>}` for that job
- **THEN** it returns `ok: false` with code `malformed`, message `任務資料格式錯誤`, and `retryable: false`, and the stored job is unchanged

#### Scenario: Keep a result written by another writer during settlement

- **GIVEN** an expired `processing` regular job, and another writer stores `completed` with 1 image URL after the job status route reads the job and before its conditional write
- **WHEN** the job status route tries to mark the job `failed`
- **THEN** the conditional write fails, the job service reads the job again, the stored job stays `completed`, and the response is HTTP 200 with `status: "completed"`


<!-- @trace
source: remove-legacy-job-branches
updated: 2026-12-19
code:
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/browser_cleanup.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/request_body.py
  - apps/backend/src/router.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - contracts/job/README.md
  - contracts/job/operations.json
  - infra/README.md
tests:
  - apps/backend-go/job_service_client_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_http_helpers.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_operation_contracts.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_workers.py
-->

---
### Requirement: Extraction worker leaves no browser files or processes behind

以下的「在 Lambda 裡」SHALL 以環境變數 `AWS_LAMBDA_FUNCTION_NAME` 是不是非空字串判斷。

**瀏覽器的暫存目錄**：擷取 worker SHALL 以專用的暫存目錄啟動瀏覽器：Playwright driver 啟動時把 `TMPDIR` 設成那個目錄，之後還原成原本的值。

- 在 Lambda 裡，專用目錄 SHALL 是系統暫存目錄底下的 `naver-extraction`；worker SHALL 在啟動瀏覽器之前刪除它，瀏覽器關閉之後再刪除一次。
- 不在 Lambda 裡時，每次擷取 SHALL 建立自己的專用目錄，名稱以 `naver-extraction-` 開頭而且不重複，擷取結束時刪除；SHALL NOT 刪除別的擷取的目錄。
- 刪除專用目錄失敗時，SHALL 等 0.1 秒再刪除一次；第二次也失敗才算失敗。

**core dump**：Playwright driver 啟動時，worker SHALL 也把 core 檔大小（`RLIMIT_CORE`）的軟性上限設成 0，保留硬性上限，之後還原成原本的軟性上限，讓 driver 與它啟動的瀏覽器行程當掉時不寫出 core dump 檔。設定或還原上限失敗時 SHALL 記進收集的 log，SHALL NOT 讓擷取停止。

**關閉瀏覽器**：離開擷取的每一條路徑，worker SHALL 都關閉瀏覽器，包括等不到圖片元素、找不到圖片，以及擷取拋出例外。

**每次清理**：worker SHALL 在啟動瀏覽器之前與瀏覽器關閉之後各清理一次。

- 在 Lambda 裡，每次清理 SHALL 先停止瀏覽器行程，再刪除專用目錄與 core 檔，讓還在寫檔的行程不會讓刪除失敗，也不會在刪除之後又寫出檔案。
- 要停止的是命令列提到 `PLAYWRIGHT_BROWSERS_PATH` 指定的 Playwright 瀏覽器目錄，或提到 Playwright driver 目錄的每一個行程；只有 `PLAYWRIGHT_BROWSERS_PATH` 是絕對路徑而且不是 `/` 時才使用它。Lambda 的執行環境一次只跑一個呼叫，所以擷取開始時找到的這種行程一定是較早的呼叫留下的。
- 要刪除的 core 檔是系統暫存目錄正下方、名稱以 `core.` 開頭的一般檔案；SHALL NOT 跟隨符號連結，也 SHALL NOT 刪除資料夾。
- 不在 Lambda 裡時，SHALL NOT 停止任何行程，也 SHALL NOT 刪除那些檔案。

每次清理之後，不論 `DEBUG_MODE` 是什麼，worker SHALL 以 `helper.log_event` 印出剛好一行紀錄，是單一 JSON 物件，欄位如下：

- `event`：字串 `extraction_resources`。
- `phase`：啟動瀏覽器之前的清理是 `start`，瀏覽器關閉之後的清理是 `end`。
- `job_id`：worker 事件的任務 ID。
- `removed_bytes`：這次清理刪掉的檔案大小合計（位元組），包括專用目錄底下的檔案與 core 檔；沒有刪掉任何東西時是 `0`，不在 Lambda 裡時也是 `0`。
- `removed_core_dumps`：這次清理刪掉的 core 檔數量；不在 Lambda 裡時是 `0`。
- `stopped_processes`：這次清理停止的行程數量；不在 Lambda 裡時是 `0`。
- `tmp_used_bytes` 與 `tmp_free_bytes`：清理之後量到的、系統暫存目錄所在檔案系統已用與可用的位元組數。
- `largest_tmp_entries`：清理之後量到的、系統暫存目錄正下方最大的項目，最多 5 個，由大到小，每個是 `{"name": <名稱>, "bytes": <大小合計>}`；不在 Lambda 裡時 SHALL 是空陣列，不讀取系統暫存目錄的內容。

刪除、停止或量測失敗時，SHALL 記進收集的 log，SHALL NOT 改變任務的結果；量不到的欄位 SHALL 是 `null`。

#### Scenario: Close the browser on every path out of the extraction

- **GIVEN** 一個 Playwright 替身，頁面的行為如表列
- **WHEN** 執行擷取
- **THEN** 瀏覽器剛好關閉一次，之後專用目錄不存在

##### Example: extraction paths

| 頁面的行為 | 擷取的結果 |
| --- | --- |
| 兩個帶網址的圖片元素 | 2 個圖片網址 |
| 等候期間沒有出現圖片元素 | 錯誤 `等待圖片元素超時` |
| 等待圖片時拋出訊息含有 `closed` 的錯誤 | 開頭是 `瀏覽器/頁面被關閉` 的錯誤 |
| 等到圖片，但找不到圖片元素 | 錯誤 `未找到任何圖片` |
| `page.goto` 拋出訊息是 `net::ERR_FAILED` 的錯誤 | 錯誤 `net::ERR_FAILED` |

#### Scenario: Start the browser without core dumps

- **GIVEN** 一個 Playwright 替身，頁面有兩個帶網址的圖片元素，core 檔大小的軟性上限是 1048576 位元組
- **WHEN** 執行擷取
- **THEN** driver 啟動時軟性上限是 0，硬性上限不變，擷取之後軟性上限恢復成 1048576

#### Scenario: Remove core dumps only inside Lambda

- **GIVEN** 專用目錄不存在；系統暫存目錄有 8192 位元組的檔案 `core.chrome-headless.17`、資料夾 `core.cache`（裡面有 100 位元組的檔案），以及 700 位元組的檔案 `notes.log`
- **WHEN** 擷取 worker 在表列的環境開始擷取
- **THEN** 除了專用目錄以外，系統暫存目錄正下方只剩表列的項目，`start` 那一行的 `removed_bytes` 與 `removed_core_dumps` 如表列

##### Example: core dump cleanup by environment

| 環境 | 剩下的項目 | `removed_bytes` | `removed_core_dumps` |
| --- | --- | --- | --- |
| 在 Lambda 裡 | `core.cache`、`notes.log` | 8192 | 1 |
| 不在 Lambda 裡 | `core.chrome-headless.17`、`core.cache`、`notes.log` | 0 | 0 |

#### Scenario: 擷取途中寫出的 core 檔記在 end

- **GIVEN** worker 在 Lambda 裡，開始擷取時系統暫存目錄沒有 core 檔，擷取進行中寫出一個 `core.chrome-headless.18`
- **WHEN** 擷取 worker 執行完畢
- **THEN** `start` 那一行的 `removed_core_dumps` 是 0，`end` 那一行是 1

#### Scenario: Remove files and processes left by an earlier extraction

- **GIVEN** worker 在 Lambda 裡，專用目錄有較早的呼叫留下的 4096 位元組，而且有一個留下的瀏覽器行程還在執行
- **WHEN** 擷取 worker 開始擷取
- **THEN** 啟動瀏覽器之前，目錄已刪除、行程已停止，`start` 那一行是 `removed_bytes: 4096`、`stopped_processes: 1`

#### Scenario: 行程停止之前一直寫檔時仍刪得掉

- **GIVEN** worker 在 Lambda 裡，專用目錄有 4096 位元組，刪除的情況如表列
- **WHEN** 擷取 worker 開始擷取
- **THEN** 啟動瀏覽器之前目錄已不存在，`start` 那一行是 `removed_bytes: 4096`、`stopped_processes: 1`

##### Example: 刪除的情況

| 情況 |
| --- |
| 留下的瀏覽器行程被停止之前，刪除目錄都因為「目錄不是空的」而失敗 |
| 行程停止之後，第一次刪除仍因為「目錄不是空的」而失敗，第二次成功 |

#### Scenario: Stop no process outside Lambda

- **GIVEN** 沒有設定 `AWS_LAMBDA_FUNCTION_NAME`，有一個命令列提到 Playwright 瀏覽器目錄的行程正在執行
- **WHEN** 擷取 worker 執行一次擷取
- **THEN** 那個行程沒有被停止，兩行資源紀錄的 `stopped_processes` 都是 0

#### Scenario: 不在 Lambda 裡時不碰別的擷取的檔案

- **GIVEN** 沒有設定 `AWS_LAMBDA_FUNCTION_NAME`，系統暫存目錄有別的擷取的 `naver-extraction/other.bin` 與 `naver-extraction-other/other.bin`，以及別的工作的檔案 `private-notes.txt`
- **WHEN** 擷取 worker 連續執行兩次擷取
- **THEN** 兩次啟動瀏覽器的 `TMPDIR` 不同，名稱都以 `naver-extraction-` 開頭，擷取之後都已刪除，事先放的三個檔案都還在
- **AND** 每一行資源紀錄的 `largest_tmp_entries` 是空陣列，保存的 log 沒有 `private-notes.txt`

#### Scenario: Report resources at the start and end of an extraction

- **GIVEN** 一個保存中的 `processing` 一般任務，期限晚於這次呼叫的結束時間
- **WHEN** 擷取 worker 對這個任務執行
- **THEN** 標準輸出剛好有兩行這個任務的 `extraction_resources`，第一行的 `phase` 是 `start`，第二行是 `end`，兩行都有上面列出的每一個欄位


<!-- @trace
source: clean-up-extraction-edge-cases
updated: 2026-12-24
code:
  - apps/backend/CLAUDE.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/extraction/browser_cleanup.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - apps/backend/src/jobs/client.py
  - apps/backend/src/data_models.py
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - infra/README.md
tests:
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_workers.py
  - apps/backend/tests/browser_fakes.py
  - apps/backend/tests/test_extraction_result.py
  - apps/backend/tests/test_extraction_in_chromium.py
-->

---
### Requirement: Python opens only Naver blog URLs

Python SHALL 以同一個函式 `blog_url.normalize_blog_url` 決定 `blog_url` 能不能開啟，提交擷取與擷取 worker 共用它。這個函式 SHALL 實作 `photo-jobs` 需求「Photo jobs accept only single Naver blog article URLs」的文章網址檢查與正規網址；可以接受的值 SHALL 回傳正規網址，其他任何值 SHALL 回傳 `None`；任何輸入都 SHALL NOT 拋出例外，包括不是字串的值與含有落單代理字元的字串，這兩種 SHALL 拒絕。

這個需求 SHALL 規範擷取 worker 要瀏覽器第一個開啟的網址：worker SHALL 開啟 `normalize_blog_url` 對它認領的任務的 `blog_url` 回傳的正規網址，SHALL NOT 使用 worker 事件帶的任何 `blog_url`，開啟之前也 SHALL NOT 以其他方式改寫網址。頁面開啟之後的重新導向、重新整理與導覽能連到哪些主機，SHALL 依需求「擷取用的瀏覽器只連得到 Naver 的主機」。

需求「Extraction worker publishes the job result」的擷取 worker 認領了完成期限還沒過的任務，而任務的 `blog_url` 沒有通過檢查時，worker SHALL NOT 啟動瀏覽器或擷取；SHALL 以 `helper.log_event` 印出剛好一行紀錄，不論 `DEBUG_MODE` 的值，內容是 JSON 物件 `{"event": "extraction_rejected", "job_id": <job_id>, "reason": "blog_url_not_allowed"}`；SHALL 送出帶 `result: {"error": "請貼上單篇 Naver 部落格文章的網址。"}` 的 `fail`，並保存收集到的 log，兩者都照那個需求的規定。worker 沒有從 `claim` 拿回任務，或認領之後完成期限已經過了，不論 `blog_url` 是什麼，SHALL 照那個需求的規定處理任務。

#### Scenario: Refuse a stored blog URL that is not a single Naver blog article

- **GIVEN** 已保存的 `processing` 任務，期限晚於這次呼叫的結束時間，`blog_url` 如表列
- **WHEN** 擷取 worker 處理帶有這個 `job_id` 的事件
- **THEN** 沒有啟動瀏覽器或擷取，任務是 `failed`，`result` 是 `{"error": "請貼上單篇 Naver 部落格文章的網址。"}`，`jobs/{job_id}/{job_id}_logs.json` 已保存，標準輸出剛好有一行 `extraction_rejected`，帶這個 `job_id` 與 `reason: "blog_url_not_allowed"`

##### Example: blog URLs the worker refuses

| 保存的 `blog_url` | 原因 |
| --- | --- |
| `https://example.com/` | 不是 Naver 部落格的主機 |
| `https://blog.naver.com/user` | 部落格首頁，由 change `01-share-job-submission-rules` 之前接受的提交保存 |

#### Scenario: Open the desktop article page for any accepted spelling

- **GIVEN** 已保存的 `processing` 任務，期限晚於這次呼叫的結束時間，`blog_url` 如表列
- **WHEN** 擷取 worker 處理帶有這個 `job_id` 的事件
- **THEN** 瀏覽器第一個被要求開啟的是表列的網址

##### Example: URLs the browser opens

| 保存的 `blog_url` | 瀏覽器開啟的網址 |
| --- | --- |
| `https://blog.naver.com/user/1` | `https://blog.naver.com/user/1` |
| `https://m.blog.naver.com/user/1` | `https://blog.naver.com/user/1` |
| `HTTPS://M.BLOG.NAVER.COM/user/1` | `https://blog.naver.com/user/1` |
| `https://m.blog.naver.com/PostView.naver?blogId=user&logNo=1` | `https://blog.naver.com/user/1` |

#### Scenario: Skip a settled job before checking its blog URL

- **GIVEN** 已保存的 `completed` 任務，`blog_url` 是 `https://example.com/`
- **WHEN** 擷取 worker 處理帶有這個 `job_id` 的事件
- **THEN** 沒有啟動擷取，任務文件不變，標準輸出剛好有一行 `extraction_skipped`，帶 `reason: "job_not_processing"`，而且沒有印出 `extraction_rejected`

#### Scenario: Check a blog URL without raising

- **WHEN** `normalize_blog_url` 收到表列的值
- **THEN** 回傳表列的結果，而且不拋出例外

##### Example: check results

| 輸入 | 結果 |
| ----- | ------ |
| `"https://blog.naver.com/user/1"` | `"https://blog.naver.com/user/1"` |
| `" https://m.blog.naver.com/user/1 "` | `"https://blog.naver.com/user/1"` |
| `"https://blog.naver.com:/user/1"`（有冒號、沒有連接埠號碼） | `None` |
| `"https://blog.naver.com:abc/user/1"` | `None` |
| `"https://[blog.naver.com/user/1"` | `None` |
| `"https://blog.naver.com/user/1?q=\ud800"`（落單的代理字元） | `None` |
| `None` | `None` |
| `["https://blog.naver.com/user/1"]` | `None` |
| `b"https://blog.naver.com/user/1"` | `None` |


<!-- @trace
source: restrict-extraction-browser-hosts
updated: 2026-12-22
code:
  - .github/workflows/web-ci.yml
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/article.go
  - apps/backend-go/http.go
  - apps/backend-go/job_service_client.go
  - apps/backend-go/parser.go
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/blog_url.py
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/article_page.py
  - apps/backend/src/extraction/browser_hosts.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/jobs/submission.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/photos.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - apps/web/CLAUDE.md
  - contracts/job/README.md
  - contracts/job/blog_urls.json
  - contracts/job/operations.json
  - infra/README.md
  - infra/photo-resources.yaml
tests:
  - apps/backend-go/article_not_found_test.go
  - apps/backend-go/article_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/submission_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/browser_fakes.py
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_article_page.py
  - apps/backend/tests/test_blog_url.py
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_browser_hosts.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_extraction_in_chromium.py
  - apps/backend/tests/test_extraction_result.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_unavailable_article_flow.py
  - apps/backend/tests/test_workers.py
  - apps/web/src/__tests__/lib/services/url-validator.test.ts
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: The extraction worker does not record the article URL

The entries that the extraction worker records itself, with `helper.debug_print`, `helper.log_entry`, or `helper.log_event`, from the moment it claims a job until it stores its collected log, SHALL NOT contain the `blog_url` of the claimed job, neither as stored nor in its normalized form, whatever the value of `DEBUG_MODE`. So the extraction log that the worker sends with `save_extraction_log`, and the lines that the worker prints, SHALL NOT contain that URL. This SHALL hold for the step that opens the article page in the browser, which SHALL record a fixed message without the URL. The worker SHALL keep recording the image URLs that it extracts. Messages of errors raised by the browser library, which the worker records as they are, SHALL be outside this requirement; the job document SHALL remain the place where the article URL of a job is kept.

#### Scenario: Open the article without recording its URL

- **GIVEN** `DEBUG_MODE` is set and the browser is replaced by a stand-in whose article page holds two images
- **WHEN** the extraction opens the normalized URL `https://blog.naver.com/urlmarkeruser/225000000011`
- **THEN** the collected log holds an entry saying that the article page is being opened, no entry contains `urlmarkeruser`, standard output does not contain `urlmarkeruser`, and the collected log still names the two image URLs

#### Scenario: Store an extraction log without the article URL

- **GIVEN** `DEBUG_MODE` is set and a stored `processing` regular job `00000000-0000-4000-8000-000000000011` whose `blog_url` is `https://blog.naver.com/urlmarkeruser/225000000011` and whose deadline is later than the end of the invocation
- **WHEN** the photo function runs the extraction worker for an event with that `job_id` and the extraction returns one image URL
- **THEN** the job is `completed`, and neither the stored extraction log `jobs/00000000-0000-4000-8000-000000000011/00000000-0000-4000-8000-000000000011_logs.json` nor standard output contains `urlmarkeruser`

<!-- @trace
source: fix-regular-dispatch-and-debug-logs
updated: 2026-12-19
code:
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/jobs/submission.py
  - apps/backend/src/request_body.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/uv.lock
tests:
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_debug_output_scope.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_regular_job_submission.py
-->

---
### Requirement: The photo function runs only the extraction worker

Python 照片函式（`app.lambda_handler`）SHALL NOT 服務任何 API 路由。每次呼叫一開始 SHALL 清空收集的 log，再依 `backend-api-routes` 需求「Debug output does not record request contents」以 `helper.debug_print` 記下剛好一筆事件摘要；接著 SHALL 把帶有鍵 `_async_worker` 的 JSON 物件事件交給 `workers.dispatch`，不論那個鍵的值是什麼，包括 `false` 與 `null`。`workers.dispatch` 只依需求「Extraction worker publishes the job result」執行 `photos` worker，其他每一種 worker 類型都忽略並印出一行 `worker_event_ignored`。

其他每一種事件，包括 HTTP API 事件、不是 JSON 物件的事件，以及 `requestContext` 不是物件的 JSON 物件，SHALL 被忽略：不論 `DEBUG_MODE` 是什麼，函式 SHALL 以 `helper.log_event` 印出剛好一行 JSON 物件 `{"event": "event_ignored", "reason": "not_a_worker_event"}`，回傳 `None`，SHALL NOT 拋出例外、讀寫任何 S3 物件或呼叫任何函式。這一行 SHALL NOT 包含事件的任何內容。

照片函式入口，以及它直接或間接匯入的每個模組，SHALL NOT 匯入 `router`、`routes` 底下的任何模組、`request_body`、`response_builder`、`storage`、`jobs.service`、`jobs.repository`，或 `packager` 底下的任何模組。

#### Scenario: Ignore events that are not worker events

- **WHEN** 照片函式收到表列的事件
- **THEN** 它回傳 `None`，沒有拋出例外，印出一行 `reason: "not_a_worker_event"` 的 `event_ignored`，沒有呼叫 S3 也沒有呼叫函式
- **AND** 收集的 log 剛好有兩筆：先是事件的摘要，再來是 `event_ignored`

##### Example: ignored events

| 事件 | 說明 |
| --- | --- |
| `POST /api/photos` 的 HTTP API 事件，本文是 `{"blog_url": "https://blog.naver.com/user/1"}` | 這條路由現在由任務服務處理 |
| `OPTIONS /api/photos` 的 HTTP API 事件 | 預檢請求由 API Gateway 回答 |
| 字串 `"requestContext http"` | 不是 JSON 物件；以前從它讀取路由會拋出 `AttributeError` |
| `{"requestContext": "http"}` | `requestContext` 不是物件；以前從它讀取路由會拋出 `TypeError` |
| `{}` | 沒有 `_async_worker` |

#### Scenario: Keep running the extraction worker

- **GIVEN** 任務服務建立的一般任務 `00000000-0000-4000-8000-000000000061`，仍是 `processing`
- **WHEN** 照片函式收到表列的事件
- **THEN** worker 透過任務服務認領任務並寫回結果，沒有印出 `event_ignored`

##### Example: worker events whatever the marker value

| 事件 | 說明 |
| --- | --- |
| `{"_async_worker": true, "_worker_type": "photos", "job_id": "00000000-0000-4000-8000-000000000061"}` | 任務服務派送的事件 |
| `{"_async_worker": false, "_worker_type": "photos", "job_id": "00000000-0000-4000-8000-000000000061"}` | 只看有沒有這個鍵，不看它的值 |
| `{"_async_worker": null, "_worker_type": "photos", "job_id": "00000000-0000-4000-8000-000000000061"}` | 同上，`null` 也算有這個鍵 |

#### Scenario: Check the imports of the photo function entry

- **WHEN** 架構邊界測試讀取從照片函式入口開始的匯入鏈
- **THEN** 匯入鏈沒有 `router`、`routes` 底下的任何模組、`request_body`、`response_builder`、`storage`、`jobs.service`、`jobs.repository`，也沒有 `packager` 底下的任何模組


<!-- @trace
source: clean-up-extraction-edge-cases
updated: 2026-12-24
code:
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/packager/archive.py
  - apps/backend/src/packager/error_codes.py
  - apps/backend/src/packager/fetcher.py
  - apps/backend/src/packager/repository.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/router.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/storage/s3.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - infra/README.md
  - infra/contract/platform/doc.go
  - infra/photo-resources.yaml
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/extraction/browser_cleanup.py
  - apps/backend/src/jobs/client.py
tests:
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_debug_output_scope.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_http_helpers.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_error_codes.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_routes.py
  - apps/backend/tests/test_workers.py
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/platform/go_handler_path_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/checkout_uv_rules_test.go
  - infra/contract/workflows/ci_trigger_names_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
  - infra/contract/workflows/release_lines_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - infra/contract/workflows/version_cross_check_behavior_test.go
  - apps/backend/tests/browser_fakes.py
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_result.py
  - apps/backend/tests/test_extraction_in_chromium.py
-->

---
### Requirement: Extraction counts and orders photos by the article's image elements

`download_images_from_naver_blog` SHALL take the image elements that match `img.se-image-resource.egjs-visible` in the article frame, in document order. For each element it SHALL read `data-lazy-src`, or `src` when `data-lazy-src` is absent or empty. When that value starts with `http`, the element's photo URL SHALL be that value with its `?type=<parameter>` query, when present, replaced by `?type=w3840`. Otherwise the element SHALL count as a failure, and the extraction SHALL add the error `第{position}張圖片無法取得 URL` to `errors`, where `{position}` is the element's 1-based position among the image elements.

`image_urls` SHALL hold the distinct photo URLs in the document order of their first occurrence. `successful_downloads` SHALL be the number of URLs in `image_urls`, `failure_downloads` SHALL be the number of elements that count as failures, and `total_images` SHALL be `successful_downloads + failure_downloads`. The extraction SHALL NOT read numbers from the file names of the photo URLs to count, order, or check the photos: no file name SHALL change the URLs in `image_urls`, their order, or the three counts, and the time and memory the extraction spends counting, ordering, and deduplicating the photos SHALL grow only with the number of image elements, never with any number read from a file name. These rules apply once the wait for the image elements has succeeded. When that wait succeeds but no image element is found, the extraction SHALL return `total_images: 0`, `successful_downloads: 0`, `failure_downloads: 0`, `image_urls: []`, and `errors: ["未找到任何圖片"]`.

#### Scenario: Count photos whose file names hold timestamps

- **GIVEN** an article whose image elements carry photo URLs whose file names hold long numbers, such as phone timestamps
- **WHEN** the extraction reads the image elements
- **THEN** every element's photo URL is returned in document order, the counts are the number of elements, and the extraction finishes without building anything sized by those numbers

##### Example: three timestamp file names

- **GIVEN** three image elements whose `data-lazy-src` values are `https://postfiles.pstatic.net/a/900_1795580883373.jpg?type=w80_blur`, `https://postfiles.pstatic.net/a/KakaoTalk_20261204_165701910.jpg?type=w80_blur`, and `https://postfiles.pstatic.net/a/IMG_20261120_172811.jpg?type=w80_blur`
- **WHEN** `download_images_from_naver_blog` runs on the article
- **THEN** `image_urls` is `https://postfiles.pstatic.net/a/900_1795580883373.jpg?type=w3840`, `https://postfiles.pstatic.net/a/KakaoTalk_20261204_165701910.jpg?type=w3840`, `https://postfiles.pstatic.net/a/IMG_20261120_172811.jpg?type=w3840` in that order, `total_images` is 3, `successful_downloads` is 3, `failure_downloads` is 0, and `errors` is empty

#### Scenario: Keep the article order of the photos

- **GIVEN** an article whose image elements carry file names whose numbers do not increase in document order, and an element whose file name holds no number
- **WHEN** the extraction reads the image elements
- **THEN** `image_urls` keeps the document order of the elements, and the element without a number keeps its position

##### Example: numbers out of order

- **GIVEN** four image elements whose `data-lazy-src` values are `https://postfiles.pstatic.net/a/3.jpg?type=w80_blur`, `https://postfiles.pstatic.net/a/photo.jpg?type=w80_blur`, `https://postfiles.pstatic.net/a/1.jpg?type=w80_blur`, and `https://postfiles.pstatic.net/a/2.jpg?type=w80_blur`
- **WHEN** `download_images_from_naver_blog` runs on the article
- **THEN** `image_urls` is the `3.jpg`, `photo.jpg`, `1.jpg`, `2.jpg` URLs with `?type=w3840`, in that order, and `total_images` is 4

#### Scenario: Count an image element without a usable URL as a failure

- **GIVEN** an article with image elements that carry a usable URL in `data-lazy-src` or only in `src`, and image elements without a usable URL
- **WHEN** the extraction reads the image elements
- **THEN** only the usable URLs are returned, each element without a usable URL counts once in `failure_downloads` with an error that names its position, and `total_images` is the sum of the two counts

##### Example: a mix of usable and unusable elements

- **GIVEN** four image elements, in document order: one with `data-lazy-src` `https://postfiles.pstatic.net/a/one.jpg?type=w80_blur`; one with no attributes; one with only `src` `data:image/gif;base64,R0lGODlhAQABAAAAACw=`; and one with only `src` `https://postfiles.pstatic.net/a/four.jpg?type=w80_blur`
- **WHEN** `download_images_from_naver_blog` runs on the article
- **THEN** `image_urls` is `https://postfiles.pstatic.net/a/one.jpg?type=w3840` and `https://postfiles.pstatic.net/a/four.jpg?type=w3840` in that order, `successful_downloads` is 2, `failure_downloads` is 2, `total_images` is 4, and `errors` is `第2張圖片無法取得 URL` and `第3張圖片無法取得 URL` in that order

#### Scenario: Count a repeated photo URL once

- **GIVEN** an article with two image elements whose URLs become the same photo URL after the `?type=` query is replaced
- **WHEN** the extraction reads the image elements
- **THEN** `image_urls` holds that photo URL once, and the repeated element counts neither as a success nor as a failure

##### Example: the same photo in two sizes

- **GIVEN** two image elements whose `data-lazy-src` values are `https://postfiles.pstatic.net/a/1.jpg?type=w80_blur` and `https://postfiles.pstatic.net/a/1.jpg?type=w966`
- **WHEN** `download_images_from_naver_blog` runs on the article
- **THEN** `image_urls` is `https://postfiles.pstatic.net/a/1.jpg?type=w3840` only, `total_images` is 1, `successful_downloads` is 1, `failure_downloads` is 0, and `errors` is empty

<!-- @trace
source: fix-extraction-image-count-and-order
updated: 2026-12-20
code:
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/uv.lock
tests:
  - apps/backend/tests/browser_fakes.py
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_extraction_result.py
-->

---
### Requirement: 擷取用的瀏覽器只連得到 Naver 的主機

擷取 worker 啟動的瀏覽器 SHALL 只連得到核准網域的主機。核准網域是 `naver.com` 與 `pstatic.net`，含它們的所有子網域；主機名稱不分大小寫。其他主機 SHALL NOT 收到這個瀏覽器的任何請求，包括名稱只有一部分和核准網域相同的主機、結尾帶句點的主機名稱，以及任何 IP 位址。

這個限制 SHALL 適用於瀏覽器發出的每一種請求：開啟文章頁面、HTTP 重新導向的每一跳、meta refresh、頁面程式觸發的導覽、iframe、圖片與程式這類子資源、WebSocket，以及 WebRTC。限制 SHALL 從瀏覽器啟動時就生效，SHALL NOT 能以環境變數或任務內容放寬。瀏覽器啟動參數與程式判斷主機是否核准時，SHALL 使用同一份核准網域清單。

iframe 或子資源因為這個限制而載入失敗時，擷取結果的照片網址、順序、張數與錯誤清單 SHALL 和它們載入成功時相同。

#### Scenario: 外部主機收不到瀏覽器的請求

- **GIVEN** 核准主機 `blog.naver.com` 上的頁面以表列的方式前往外部主機 `external.test`，而且沒有這個限制時 `external.test` 連得到
- **WHEN** 擷取函式以真實的瀏覽器開啟這個頁面
- **THEN** `external.test` 收到的請求數是 0

##### Example: 前往外部主機的方式

| 頁面前往外部主機的方式 |
| --- |
| 頁面本身回 HTTP 302，`Location` 是外部主機 |
| 頁面本身回 HTTP 302 到核准主機的另一頁，那一頁再回 302 到外部主機 |
| 頁面以 `<meta http-equiv="refresh">` 前往外部主機 |
| 頁面的程式設定 `location.href` 為外部主機 |
| iframe 的網址是外部主機 |
| iframe 的網址是核准主機，回 HTTP 302 到外部主機 |
| 圖片的網址是外部主機 |
| 頁面的程式以 WebSocket 連到外部主機 |
| 頁面的程式以 WebRTC 向外部主機的 IP 位址送 UDP 封包 |

#### Scenario: 判斷主機是否核准

- **WHEN** 程式判斷表列的主機是否核准
- **THEN** 結果如表列

##### Example: 主機與判斷結果

| 主機 | 是否核准 |
| --- | --- |
| `naver.com` | 是 |
| `blog.naver.com` | 是 |
| `BLOG.NAVER.COM` | 是 |
| `a.b.naver.com` | 是 |
| `pstatic.net` | 是 |
| `postfiles.pstatic.net` | 是 |
| `evilnaver.com` | 否 |
| `naver.com.evil.test` | 否 |
| `navercorp.com` | 否 |
| `blog.naver.com.`（結尾帶句點） | 否 |
| `169.254.169.254` | 否 |
| `127.0.0.1` | 否 |
| `::1` | 否 |
| `localhost` | 否 |
| 空字串 | 否 |

#### Scenario: 外部小工具被擋時照常取得照片

- **GIVEN** 文章頁面有 `iframe#mainFrame`，裡面有兩個帶網址的圖片元素，頁面另有一個網址是 `external.test` 的 iframe
- **WHEN** 擷取函式以真實的瀏覽器開啟這篇文章
- **THEN** `image_urls` 依文章順序有兩個照片網址，`total_images` 是 2、`failure_downloads` 是 0、`errors` 是空的，而且 `external.test` 收到的請求數是 0


<!-- @trace
source: restrict-extraction-browser-hosts
updated: 2026-12-22
code:
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/article.go
  - apps/backend-go/job_service_client.go
  - apps/backend-go/parser.go
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/article_page.py
  - apps/backend/src/extraction/browser_hosts.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/jobs/submission.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/uv.lock
  - contracts/job/operations.json
  - infra/README.md
tests:
  - apps/backend-go/article_not_found_test.go
  - apps/backend-go/article_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/submission_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/browser_fakes.py
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/test_article_page.py
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_browser_hosts.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_extraction_in_chromium.py
  - apps/backend/tests/test_extraction_result.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_unavailable_article_flow.py
-->

---
### Requirement: 被擋下的導覽留下紀錄，文章頁面離開 Naver 時以固定說明失敗

這個需求說的「導覽」是瀏覽器載入一份文件的請求，不論是在文章頁面的最上層框架、iframe 還是另開的視窗；「被擋下」是指它的主機不在需求「擷取用的瀏覽器只連得到 Naver 的主機」的核准網域。

文章頁面最上層框架的導覽被擋下、這次擷取沒有取得任何照片網址，而且文章沒有被判定為不存在時，擷取結果 SHALL 是 `total_images: 0`、`successful_downloads: 0`、`failure_downloads: 0`、`image_urls: []` 與 `errors: ["文章頁面轉往 Naver 以外的網站，無法擷取照片。"]`，SHALL NOT 帶有瀏覽器的錯誤訊息。已經取得照片網址時，擷取結果 SHALL 不受被擋下的導覽影響。

一次擷取有任何導覽被擋下時，擷取 worker SHALL 在瀏覽器關閉之後以 `helper.log_event` 印出剛好一行紀錄，不受 `DEBUG_MODE` 影響；沒有導覽被擋下時 SHALL NOT 印出這行紀錄，只有子資源被擋下時也一樣。紀錄 SHALL 剛好有這四個欄位：

- `event`：字串 `extraction_navigation_blocked`。
- `job_id`：這次擷取的任務 ID。
- `main_frame`：文章頁面最上層框架的導覽曾被擋下時是 `true`，否則是 `false`。
- `hosts`：被擋下的導覽的主機名稱，去除重複，依第一次出現的順序，最多 5 個；SHALL NOT 含有網址的路徑、查詢字串或帳密。

處理被擋下的導覽時發生的錯誤 SHALL NOT 改變擷取結果。

#### Scenario: 文章頁面離開 Naver 而沒有照片

- **GIVEN** 文章頁面以表列的方式前往外部主機 `external.test`，擷取沒有取得任何照片網址
- **WHEN** 擷取函式開啟這篇文章
- **THEN** 三個張數都是 0、`image_urls` 是空的，`errors` 剛好是 `["文章頁面轉往 Naver 以外的網站，無法擷取照片。"]`，標準輸出剛好有一行 `extraction_navigation_blocked`，其中 `main_frame` 是 `true`、`hosts` 是 `["external.test"]`

##### Example: 離開 Naver 的時機

| 離開的方式 | 沒有這個需求時的錯誤 |
| --- | --- |
| 開啟文章時就回 HTTP 302 到外部主機 | 瀏覽器的 `net::ERR_NAME_NOT_RESOLVED` 訊息 |
| 頁面載入之後、圖片出現之前，由程式前往外部主機 | `等待圖片元素超時` |

#### Scenario: 已取得照片時結果不變

- **GIVEN** 擷取讀到兩個帶網址的圖片元素，這次擷取中最上層框架的一次導覽被擋下
- **WHEN** 擷取結束
- **THEN** `image_urls` 有兩個照片網址、`errors` 是空的，標準輸出剛好有一行 `extraction_navigation_blocked`，其中 `main_frame` 是 `true`

#### Scenario: 每次擷取最多一行紀錄

- **GIVEN** 任務 ID 是 `00000000-0000-4000-8000-000000000011`，擷取讀到兩個帶網址的圖片元素，期間被擋下的請求如表列
- **WHEN** 擷取結束
- **THEN** 標準輸出的 `extraction_navigation_blocked` 紀錄如表列，有紀錄時 `job_id` 是這個任務 ID，而且沒有表列以外的欄位

##### Example: 被擋下的請求與紀錄

| 被擋下的請求 | 紀錄 |
| --- | --- |
| 沒有 | 沒有 |
| 只有圖片 `https://external.test/a.jpg` | 沒有 |
| iframe 前往 `https://widget.test/w?id=1` 共 5 次 | 一行，`main_frame: false`、`hosts: ["widget.test"]` |
| iframe 依序前往 `h1.test` 到 `h7.test` | 一行，`main_frame: false`、`hosts` 是 `h1.test` 到 `h5.test` |
| 一次導覽讀不到所屬的框架，主機是 `external.test` | 一行，`main_frame: false`、`hosts: ["external.test"]` |


<!-- @trace
source: restrict-extraction-browser-hosts
updated: 2026-12-22
code:
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/article.go
  - apps/backend-go/job_service_client.go
  - apps/backend-go/parser.go
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/article_page.py
  - apps/backend/src/extraction/browser_hosts.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/jobs/submission.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/uv.lock
  - contracts/job/operations.json
  - infra/README.md
tests:
  - apps/backend-go/article_not_found_test.go
  - apps/backend-go/article_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/submission_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/browser_fakes.py
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/test_article_page.py
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_browser_hosts.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_extraction_in_chromium.py
  - apps/backend/tests/test_extraction_result.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_unavailable_article_flow.py
-->

---
### Requirement: 一般任務只從這篇文章的頁面讀取照片

擷取函式從 `iframe#mainFrame` 讀取圖片元素，沒有這個 iframe 時從最上層框架讀取。讀取的當下，這個框架的網址經 `blog_url.normalize_blog_url` 整理之後 SHALL 等於這次開啟的正規網址；不相等時 SHALL NOT 採用框架裡的任何照片。等待圖片元素的期間，整個頁面可能被帶到別頁，`iframe#mainFrame` 因此被移除；這時 SHALL 改以離開之後的頁面判斷，SHALL NOT 以被移除的框架停留的舊網址判斷。取得這個框架之後、讀完照片網址之前發生任何錯誤時，包括等待圖片元素時逾時以外的錯誤，擷取函式 SHALL 在關閉瀏覽器之前先等 0.1 秒，再以當時的頁面判斷，因為換頁的錯誤可能比新的網址早到。

擷取沒有取得照片時，SHALL 依下面的順序決定結果，取第一個符合的：

1. 有 `photo-jobs` 需求「不存在的文章以文章不存在的失敗結束」列出的證據：擷取結果是那個需求規定的結果。瀏覽器跳出過含有刪除說明的提示視窗，而且要讀取的框架已經離開這篇文章，或框架的內容含有刪除說明時，也算 Naver 在這篇文章顯示了刪除說明。框架仍是這篇文章的內容時 SHALL NOT 算，那段說明來自頁面裡的其他框架。例外：上一段說的錯誤發生之後，框架的網址仍是這篇文章時，SHALL NOT 讀取框架的內容，因為讀取內容沒有逾時，頁面卡住時會一直等；這時只看錯誤發生之前已經有的證據。
2. 文章頁面最上層框架的導覽被擋下：依需求「被擋下的導覽留下紀錄，文章頁面離開 Naver 時以固定說明失敗」。
3. 要讀取的框架已經不是這篇文章，例如 Naver 把不公開的文章帶到文章列表：三個張數都是 0、`image_urls` 是空的、`errors` 剛好是 `["無法讀取這篇文章，請確認網址是否正確，或稍後再試。"]`，沒有 `failure_category`。
4. 其他情況：和這個需求加入之前相同，例如 `["等待圖片元素超時"]`。

開始等待圖片元素之前已經有第 1 項的證據時，擷取函式 SHALL NOT 等待圖片元素。頁面跳出的提示視窗 SHALL 一律關閉，不論內容是什麼；處理提示視窗或頁面回應時發生的錯誤 SHALL NOT 改變擷取結果。

#### Scenario: 不採用文章列表的照片

- **GIVEN** 文章頁面有 `iframe#mainFrame`，它載入 `/PostView.naver` 之後如表列，再把框架帶到同一個部落格的 `/PostList.naver`，那一頁有 3 個帶網址的圖片元素
- **WHEN** 擷取函式以真實的瀏覽器開啟這篇文章
- **THEN** `image_urls` 是空的，三個張數都是 0，`errors` 與 `failure_category` 如表列

##### Example: 框架離開這篇文章的原因

| `/PostView.naver` 的回應 | `errors` | `failure_category` |
| --- | --- | --- |
| 404，跳出刪除說明 | `["找不到這篇文章，可能已被刪除，或網址有誤。"]` | `article_not_found` |
| 200，跳出 `비공개 글 입니다.`（意思是「不公開的文章」） | `["無法讀取這篇文章，請確認網址是否正確，或稍後再試。"]` | 沒有 |

#### Scenario: 文章頁面本身就是不存在的證據

- **GIVEN** 文章頁面沒有 `iframe#mainFrame`，回應如表列
- **WHEN** 擷取函式以真實的瀏覽器開啟這篇文章
- **THEN** `failure_category` 是 `article_not_found`，`errors` 是 `["找不到這篇文章，可能已被刪除，或網址有誤。"]`，而且沒有等待圖片元素

##### Example: 文章頁面的回應

| 狀態碼 | 內容 |
| --- | --- |
| 404 | Naver 的錯誤頁 |
| 200 | 跳出刪除說明，再前往 `https://section.blog.naver.com` |

#### Scenario: 等圖片時整個頁面離開這篇文章

- **GIVEN** 文章頁面有 `iframe#mainFrame`，它載入 `/PostView.naver`，2 秒後如表列，再把整個頁面帶到 `https://section.blog.naver.com/`，在這之前沒有出現圖片元素
- **WHEN** 擷取函式以真實的瀏覽器開啟這篇文章
- **THEN** `image_urls` 是空的，三個張數都是 0，`errors` 與 `failure_category` 如表列

##### Example: 離開之前的提示視窗

| 提示視窗 | `errors` | `failure_category` |
| --- | --- | --- |
| 沒有 | `["無法讀取這篇文章，請確認網址是否正確，或稍後再試。"]` | 沒有 |
| 刪除說明 | `["找不到這篇文章，可能已被刪除，或網址有誤。"]` | `article_not_found` |

#### Scenario: 換頁的錯誤比新的網址早到

- **GIVEN** 文章頁面有 `iframe#mainFrame`；讀取照片時頁面或框架被帶離這篇文章，丟出表列的錯誤，網址在表列的時候才更新
- **WHEN** 擷取函式開啟這篇文章
- **THEN** `image_urls` 是空的，三個張數都是 0，`errors` 是 `["無法讀取這篇文章，請確認網址是否正確，或稍後再試。"]`，沒有 `failure_category`

##### Example: 錯誤與網址的先後

| 發生錯誤的步驟 | 錯誤 | 網址更新 |
| --- | --- | --- |
| 查詢已經出現的 2 個圖片元素 | `Execution context was destroyed` | 錯誤之後 0.1 秒之內，整個頁面變成 `https://section.blog.naver.com/` |
| 等待圖片元素 | `Frame was detached` | 錯誤之後 0.1 秒之內，整個頁面變成 `https://section.blog.naver.com/` |
| 查詢已經出現的 2 個圖片元素 | `Execution context was destroyed` | 錯誤之前只有框架變成同一個部落格的 `/PostList.naver`；關閉瀏覽器時框架被移除 |

#### Scenario: 嵌入的另一篇文章已刪除時照常讀取

- **GIVEN** 文章頁面的 `iframe#mainFrame` 停在這篇文章的 `/PostView.naver`，裡面有 2 個帶網址的圖片元素，以及一個指向另一篇文章 `/PostView.naver?blogId=user&logNo=2` 的 iframe；那一篇已刪除，回 200 並跳出刪除說明
- **WHEN** 擷取函式以真實的瀏覽器開啟這篇文章
- **THEN** `image_urls` 依文章順序有這 2 個照片網址，`errors` 是空的，結果沒有 `failure_category`

#### Scenario: 正常文章照常讀取

- **GIVEN** 文章頁面有 `iframe#mainFrame`，它停在 `/PostView.naver?blogId=user&logNo=1&redirect=Dlog`，裡面有 2 個帶網址的圖片元素；這次開啟的正規網址是 `https://blog.naver.com/user/1`
- **WHEN** 擷取函式開啟這篇文章
- **THEN** `image_urls` 依文章順序有這 2 個照片網址，`errors` 是空的，結果沒有 `failure_category`


<!-- @trace
source: clean-up-extraction-edge-cases
updated: 2026-12-24
code:
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/article.go
  - apps/backend-go/job_service_client.go
  - apps/backend-go/parser.go
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/pyproject.toml
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/article_page.py
  - apps/backend/src/extraction/browser_hosts.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/jobs/submission.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/uv.lock
  - contracts/job/operations.json
  - infra/README.md
  - apps/backend/src/extraction/browser_cleanup.py
  - apps/backend/src/jobs/client.py
tests:
  - apps/backend-go/article_not_found_test.go
  - apps/backend-go/article_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/submission_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/browser_fakes.py
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/test_article_page.py
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_browser_hosts.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_extraction_in_chromium.py
  - apps/backend/tests/test_extraction_result.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_unavailable_article_flow.py
-->

---
### Requirement: 擷取記下沒有被選到的照片數量

等到圖片元素，而且確認框架仍停在這篇文章之後，擷取函式 SHALL 以 `helper.debug_print` 記下一筆訊息，說明讀到的圖片元素數，以及同一個框架裡符合 `img.se-image-resource`、但沒有 class `egjs-visible` 的圖片元素數。後者不會被讀取，SHALL NOT 算進 `total_images`、`successful_downloads` 與 `failure_downloads`，也 SHALL NOT 加進 `errors`。框架已經離開這篇文章時 SHALL NOT 記這筆訊息，因為數到的是別頁的圖片。

#### Scenario: 記下沒有被選到的照片

- **GIVEN** 框架裡有 2 個帶網址、有 `egjs-visible` 的圖片元素，另有 3 個沒有 `egjs-visible` 的 `img.se-image-resource`
- **WHEN** 擷取函式讀取這篇文章
- **THEN** `image_urls` 有 2 個照片網址、`total_images` 是 2、`errors` 是空的，收集的 log 有一筆訊息 `找到 2 張圖片，另有 3 張沒有 egjs-visible 標記、不擷取`

#### Scenario: 離開這篇文章時不記照片數量

- **GIVEN** 讀取照片的框架已經停在部落格的文章列表，裡面有 2 個有 `egjs-visible` 的圖片元素，另有 3 個沒有
- **WHEN** 擷取函式讀取這篇文章
- **THEN** `errors` 是 `["無法讀取這篇文章，請確認網址是否正確，或稍後再試。"]`，收集的 log 沒有寫出圖片數量的訊息

<!-- @trace
source: clean-up-extraction-edge-cases
updated: 2026-12-24
code:
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/extraction/browser_cleanup.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/data_models.py
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/CLAUDE.md
  - infra/README.md
  - apps/backend/pyproject.toml
  - apps/backend/uv.lock
tests:
  - apps/backend/tests/browser_fakes.py
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_extraction_result.py
  - apps/backend/tests/test_extraction_in_chromium.py
-->
