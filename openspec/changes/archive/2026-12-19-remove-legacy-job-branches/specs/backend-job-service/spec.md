## MODIFIED Requirements

### Requirement: The job service answers internal requests

Each environment SHALL run a job service function separate from the photo function and the packaging service function. The job service SHALL accept a synchronous Lambda invocation whose event is a JSON object with an `op` field and SHALL return a JSON object. For `{"op": "get_packageable", "job_id": <non-empty string>}` it SHALL first settle the job as the job status route does, as the requirement "The job service answers the job status route" describes it, changing an expired `processing` job, AI or regular, to `failed`, and SHALL answer with the job only when the job's status after settling is `completed`. A successful request SHALL return `{"ok": true, "job": <job document>}`, where `<job document>` is the stored job document after settling, unchanged in shape. A rule failure SHALL return `{"ok": false, "error": {"code": <code>, "message": <message>, "retryable": <boolean>}}` with the code, message, and `retryable` listed below: `not_found` (`任務不存在`, `false`) when the job does not exist, also when it disappears while being settled; `not_ready` (`任務尚未完成或已失敗，不能打包`, `false`) when the job is not `completed`; and `malformed` (`任務資料格式錯誤`, `false`) when the job cannot be judged, that is when it is `processing`, whatever its `parser`, and its `expires_at` is missing, is not an integer, or is a boolean. A `not_ready` error SHALL also carry `status`, the stored status when it is a string and `null` otherwise, and `is_ai`, which is `true` exactly when the job's `parser` is `"ai"`. When 3 conditional writes in a row that settle an expired job fail during `get_packageable`, the job service SHALL read the stored job once more and SHALL return `not_ready` with that job's stored status; `get_packageable` SHALL NOT return `unavailable`. An HTTP API event, meaning an object whose `requestContext` is an object holding an `http` object, SHALL be answered as the requirements "The job service answers the job status route" and "The job service accepts regular job submissions" describe and SHALL NOT be treated as an internal request. Any other event that is not an object, has no `op` or an `op` other than `get_packageable`, `create`, `confirm_dispatch`, `reject_dispatch`, `claim`, `complete`, `fail`, and `save_extraction_log`, lacks `job_id` as a non-empty string, or lacks a field in the form that the requirement of its write operation lists, SHALL return the code `bad_request` with the message `無法辨識的任務服務請求` and `retryable: false` without reading or writing any S3 object. An event whose `op` is `get` is such an event: the job service has no `get` operation, and the job status route reads a job inside the job service without an internal request. The write operations `create`, `confirm_dispatch`, `reject_dispatch`, `claim`, `complete`, `fail`, and `save_extraction_log` SHALL follow the requirements "The job service creates and replays submitted jobs", "The job service records the dispatch outcome", "The job service lets one worker claim a job", "The job service stores claimed results", and "The job service stores the extraction log", and SHALL use the same response shape with the codes those requirements list. Unknown extra fields in a request SHALL be ignored. Any other error SHALL end the invocation as a function error. The job service SHALL NOT start a background worker. An internal request SHALL NOT invoke any Lambda function; the only Lambda invocation the job service SHALL make is the asynchronous dispatch of the extraction worker that the requirement "The job service accepts regular job submissions" describes.

#### Scenario: Return a job from the job service

- **GIVEN** the stored job listed below
- **WHEN** the job service receives the listed operation for that job
- **THEN** it returns `ok: true` with the listed job, and the stored job ends as listed

##### Example: Successful job service requests

| Stored job | Operation | Returned `job` | Stored job afterwards |
| --- | --- | --- | --- |
| `completed` regular job with 2 image URLs | `get_packageable` | equal to the stored document | unchanged |
| `completed` AI job with 2 image URLs | `get_packageable` | equal to the stored document, with `parser: "ai"` | unchanged |

#### Scenario: Report a rule failure as an error code

- **GIVEN** the stored state listed below
- **WHEN** the job service receives the listed operation
- **THEN** it returns `ok: false` with the listed code, message, `retryable`, and extra fields, and the stored job ends as listed

##### Example: Error codes

| Stored state | Operation | `code` | `message` | `retryable` | Extra fields | Stored job afterwards |
| --- | --- | --- | --- | --- | --- | --- |
| no job `missing` | `get_packageable` for `missing` | `not_found` | `任務不存在` | `false` | none | none |
| `processing` regular job whose deadline is 10 seconds away | `get_packageable` | `not_ready` | `任務尚未完成或已失敗，不能打包` | `false` | `status: "processing"`, `is_ai: false` | unchanged |
| `failed` AI job | `get_packageable` | `not_ready` | `任務尚未完成或已失敗，不能打包` | `false` | `status: "failed"`, `is_ai: true` | unchanged |
| `processing` regular job whose deadline has passed | `get_packageable` | `not_ready` | `任務尚未完成或已失敗，不能打包` | `false` | `status: "failed"`, `is_ai: false` | `failed` with the timeout result |
| regular job whose `status` is `42` | `get_packageable` | `not_ready` | `任務尚未完成或已失敗，不能打包` | `false` | `status: null`, `is_ai: false` | unchanged |
| `processing` AI job whose `expires_at` is the string `"soon"` | `get_packageable` | `malformed` | `任務資料格式錯誤` | `false` | none | unchanged |
| `processing` regular job with `parser: "regular"` and no `expires_at` | `get_packageable` | `malformed` | `任務資料格式錯誤` | `false` | none | unchanged |

#### Scenario: Reject an unrecognized request

- **GIVEN** any stored jobs
- **WHEN** the job service receives one of the events listed below
- **THEN** it returns `ok: false` with code `bad_request`, message `無法辨識的任務服務請求`, and `retryable: false`, reads or writes no S3 object, invokes no Lambda function, and prints one `job_result_ignored` line with `reason: "bad_request"` exactly when the event is an object whose `op` is `complete` or `fail`

##### Example: Unrecognized requests

| Event |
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
| `{"op": "claim", "job_id": "j1", "claim_token": "not-a-uuid", "request_id": "r-1", "parser": "ai"}` |
| `{"op": "claim", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1", "parser": "ai"}` |
| `{"op": "complete", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1", "result": []}` |
| `{"op": "fail", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1"}` |
| `{"op": "fail", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1", "result": {"errors": ["x"]}, "timed_out": true}` |
| `{"op": "fail", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1", "timed_out": false}` |
| `{"op": "save_extraction_log", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1"}` |
| `{"op": "save_extraction_log", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1", "logs": {}}` |
| `{"op": "save_extraction_log", "job_id": "j1", "claim_token": "not-a-uuid", "logs": []}` |

### Requirement: The job service answers the job status route

The API route `GET /api/jobs/{job_id}` SHALL be served by the job service function. When the job service receives an HTTP API event whose `routeKey` is `GET /api/jobs/{job_id}`, it SHALL take the job identifier from `pathParameters.job_id`, SHALL NOT read the request body, and, when the identifier is a non-empty string, SHALL answer: HTTP 200 with `job_id`, `status`, and `result` when the job has a result, for a job that is not `failed`; HTTP 500 with the same fields for a `failed` job, including a job settled to `failed` because its deadline passed; HTTP 404 with `{"error": "任務不存在"}` when the job does not exist; HTTP 503 with `{"error": "任務狀態更新發生競爭，請稍後重試。"}` when 3 conditional writes in a row that settle an expired job fail; and HTTP 500 with `{"error": "任務資料格式錯誤，無法查詢狀態。"}`, without writing the job, when the job cannot be judged, that is when it is `processing`, whatever its `parser`, and its `expires_at` is missing, is not an integer, or is a boolean. When `pathParameters.job_id` is missing, is not a string, or is an empty string, the job service SHALL return HTTP 400 with `{"error": "缺少 job_id 參數"}` without reading any S3 object. When the job service receives an HTTP API event whose `routeKey` is neither `GET /api/jobs/{job_id}` nor `POST /api/photos`, it SHALL return HTTP 404 with `{"error": "未知的路徑: <path>"}`, where `<path>` is the request path without the stage prefix, and SHALL record a log entry whose `event` is `http_route_unknown` and that carries the `route_key`, without reading any S3 object. Every response to `GET /api/jobs/{job_id}`, including the error responses, SHALL carry the header `Cache-Control: no-store`, and adding that header SHALL NOT change the headers of any other response of the same process. Any other error SHALL end the invocation as a function error.

#### Scenario: Answer the job status route for each stored job

- **GIVEN** the stored job listed below
- **WHEN** the job service receives `GET /api/jobs/{job_id}` for that job
- **THEN** the response has the listed status code and JSON body and carries `Cache-Control: no-store`

##### Example: Job status responses

| Stored job | Status code | Body |
| --- | --- | --- |
| `processing` regular job whose deadline is 10 seconds away | 200 | `job_id`, `status: "processing"` |
| `completed` regular job with 2 image URLs | 200 | `job_id`, `status: "completed"`, `result` with the 2 image URLs |
| `processing` regular job whose deadline has passed | 500 | `job_id`, `status: "failed"`, `result.errors` is `["照片擷取逾時，請重新提交文章。"]` |
| no job with that `job_id` | 404 | `{"error": "任務不存在"}` |
| `processing` AI job whose `expires_at` is the string `"soon"` | 500 | `{"error": "任務資料格式錯誤，無法查詢狀態。"}` |
| `processing` regular job with `parser: "regular"` and no `expires_at` | 500 | `{"error": "任務資料格式錯誤，無法查詢狀態。"}` |

#### Scenario: Reject a job status request without a job identifier

- **GIVEN** an HTTP API event with `routeKey` `GET /api/jobs/{job_id}`
- **WHEN** its `pathParameters` is as listed below
- **THEN** the job service returns HTTP 400 with `{"error": "缺少 job_id 參數"}` and `Cache-Control: no-store`, and reads no S3 object

##### Example: Missing job identifiers

| `pathParameters` |
| --- |
| missing |
| `{}` |
| `{"job_id": ""}` |

#### Scenario: Ignore the request body of the job status route

- **GIVEN** a stored `completed` regular job J
- **WHEN** the job service receives `GET /api/jobs/{job_id}` for J with the body `{not json`
- **THEN** it returns HTTP 200 with the status of J, not HTTP 400

#### Scenario: Answer an unknown route with 404

- **WHEN** the job service receives an HTTP API event with `routeKey` `POST /api/packages` and `rawPath` `/api/packages`
- **THEN** it returns HTTP 404 with `{"error": "未知的路徑: /api/packages"}` and reads no S3 object
- **AND** `helper.get_logs()` holds an entry whose `event` is `http_route_unknown` and whose `route_key` is `POST /api/packages`

#### Scenario: Keep the cache header out of other responses

- **WHEN** the job service answers `GET /api/jobs/{job_id}` and then answers `POST /api/photos` in the same process
- **THEN** the `POST /api/photos` response has no `Cache-Control` header

### Requirement: The job service creates and replays submitted jobs

The job service SHALL accept `{"op": "create", "job_id": <lowercase UUID>, "blog_url": <non-empty string>, "parser": <"ai" or "regular">}`, where a lowercase UUID matches `^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`. When no job with that ID exists, it SHALL write the job only if the object is still absent, with `job_id`, `status` `processing`, the given `blog_url`, `result` `null`, `created_at` set to the current UTC Unix second, `parser` set to the request's `parser`, `expires_at` set to `created_at` plus 480, and `dispatch_confirmed_at` and `worker_claimed_at` set to `null`, and SHALL return `{"ok": true, "created": true, "next": "dispatch", "job": <the new job>}`. When the job already exists, it SHALL return `created: false` and SHALL decide in this order: a stored `parser` that differs from the request returns the code `conflict` with `field: "parser"`, and a stored job without a `parser` field differs from every request; a stored `blog_url` that differs from the request character for character returns `conflict` with `field: "blog_url"`; a job whose `dispatch_confirmed_at` or `worker_claimed_at` is not `null` returns `next: "accepted"`; a `failed` job returns `next: "failed"`; a `completed` job returns `next: "accepted"`; a `processing` job whose `expires_at` is later than the current time returns `next: "dispatch"`; a `processing` job whose `expires_at` is at or before the current time SHALL be changed to `failed` with the same timeout result that the status query writes, through a conditional write, and returns `next: "failed"`. The returned `job` SHALL be the stored job after any write. Any other stored status, or an `expires_at` that is not an integer when the last two rules need it, SHALL return `malformed`. When the create write or the settling write loses to another write, the job service SHALL read the job again and decide again, at most 3 attempts in total, and SHALL then return `unavailable`. `conflict` SHALL carry the message `請求與已保存的任務不符` and `retryable: false`. The job service SHALL NOT check whether `blog_url` follows the Naver article URL rules.

#### Scenario: Create a new AI job

- **GIVEN** no job `00000000-0000-4000-8000-000000000010` exists and the current time is `1900000000`
- **WHEN** the job service receives `{"op": "create", "job_id": "00000000-0000-4000-8000-000000000010", "blog_url": "https://blog.naver.com/fixture-user/225000000010", "parser": "ai"}`
- **THEN** it returns `ok: true`, `created: true`, and `next: "dispatch"`, and the returned and stored job is `{"job_id": "00000000-0000-4000-8000-000000000010", "status": "processing", "blog_url": "https://blog.naver.com/fixture-user/225000000010", "result": null, "created_at": 1900000000, "parser": "ai", "expires_at": 1900000480, "dispatch_confirmed_at": null, "worker_claimed_at": null}`

#### Scenario: Create a new regular job

- **GIVEN** no job `00000000-0000-4000-8000-000000000011` exists and the current time is `1900000000`
- **WHEN** the job service receives `{"op": "create", "job_id": "00000000-0000-4000-8000-000000000011", "blog_url": "https://blog.naver.com/fixture-user/225000000011", "parser": "regular"}`
- **THEN** it returns `ok: true`, `created: true`, and `next: "dispatch"`, and the returned and stored job is `{"job_id": "00000000-0000-4000-8000-000000000011", "status": "processing", "blog_url": "https://blog.naver.com/fixture-user/225000000011", "result": null, "created_at": 1900000000, "parser": "regular", "expires_at": 1900000480, "dispatch_confirmed_at": null, "worker_claimed_at": null}`

#### Scenario: Settle an expired regular job on replay

- **GIVEN** the stored regular job `00000000-0000-4000-8000-000000000011` is `processing` with `parser: "regular"`, both acceptance fields `null`, `created_at` `1900000000`, and `expires_at` `1900000480`
- **WHEN** the job service receives `create` with the same `job_id`, the same `blog_url`, and `parser: "regular"` at time `1900000480`
- **THEN** it returns `ok: true`, `created: false`, and `next: "failed"`, and the stored job is `failed` with `updated_at` `1900000480`, `result.errors` `["照片擷取逾時，請重新提交文章。"]`, and `result.elapsed_time` `480`

#### Scenario: Replay a submission for an existing job

- **GIVEN** the stored AI job `00000000-0000-4000-8000-000000000010` listed below, with `blog_url` `https://blog.naver.com/fixture-user/225000000010`, `created_at` `1900000000`, and `expires_at` `1900000480`
- **WHEN** the job service receives `create` with the same `job_id`, the same `blog_url`, and `parser: "ai"` at the listed time
- **THEN** it returns `ok: true`, `created: false`, and the listed `next`, and the stored job ends as listed

##### Example: Replay outcomes

| Stored job | Current time | `next` | Stored job afterwards |
| --- | --- | --- | --- |
| `processing`, both acceptance fields `null` | `1900000100` | `dispatch` | unchanged |
| `processing`, `dispatch_confirmed_at` `1900000001` | `1900000600` | `accepted` | unchanged |
| `processing`, `worker_claimed_at` `1900000002` | `1900000600` | `accepted` | unchanged |
| `processing`, both acceptance fields `null` | `1900000480` | `failed` | `failed`, `updated_at` `1900000480`, `result.errors` `["AI 解析逾時，請重新提交文章。"]`, `result.elapsed_time` `480` |
| `failed` with `result.errors` `["服務暫時無法開始處理這篇文章，請稍後再重新提交。"]`, both acceptance fields `null` | `1900000100` | `failed` | unchanged |
| `completed`, `worker_claimed_at` `1900000002` | `1900000100` | `accepted` | unchanged |

#### Scenario: Reject a submission that conflicts with the stored job

- **GIVEN** the stored job listed below
- **WHEN** the job service receives the listed `create` request for job `00000000-0000-4000-8000-000000000010`
- **THEN** it returns `ok: false` with code `conflict`, message `請求與已保存的任務不符`, `retryable: false`, and the listed `field`, and the stored job is unchanged

##### Example: Conflicting submissions

| Stored job | Request | `field` |
| --- | --- | --- |
| AI job with `blog_url` `https://blog.naver.com/fixture-user/225000000010` | `blog_url` `https://blog.naver.com/fixture-user/225000000099`, `parser: "ai"` | `blog_url` |
| job without a `parser` field with `blog_url` `https://blog.naver.com/fixture-user/225000000010` | `blog_url` `https://blog.naver.com/fixture-user/225000000010`, `parser: "ai"` | `parser` |
| job without a `parser` field with `blog_url` `https://blog.naver.com/fixture-user/225000000010` | `blog_url` `https://blog.naver.com/fixture-user/225000000010`, `parser: "regular"` | `parser` |
| AI job with `blog_url` `https://blog.naver.com/fixture-user/225000000010` | `blog_url` `https://blog.naver.com/fixture-user/225000000010`, `parser: "regular"` | `parser` |

#### Scenario: Report malformed or contended replays

- **GIVEN** the stored AI job listed below with the request's `job_id` and `blog_url`
- **WHEN** the job service receives `create` for it at time `1900000500`
- **THEN** it returns the listed code and `retryable`, and the stored job ends as listed

##### Example: Replays that cannot be decided

| Stored job | `code` | `retryable` | Stored job afterwards |
| --- | --- | --- | --- |
| `processing`, both acceptance fields `null`, `expires_at` is the string `"soon"` | `malformed` | `false` | unchanged |
| `processing`, both acceptance fields `null`, `expires_at` `1900000480`, and 3 settling writes in a row lose to writes that keep it `processing` without acceptance | `unavailable` | `true` | `processing` |

### Requirement: The job service lets one worker claim a job

The job service SHALL accept `{"op": "claim", "job_id": <non-empty string>, "claim_token": <lowercase UUID>, "request_id": <non-empty string>, "parser": <"ai" or "regular">}` and SHALL decide in this order: a missing job returns `not_found`; a stored `parser` that differs from the request returns `conflict` with `field: "parser"`, and a stored job without a `parser` field differs from every request; a job whose `status` is not `processing` returns `not_processing` with `status`, the stored status when it is a string and `null` otherwise; a job whose `expires_at` is not an integer returns `malformed`; a job whose `expires_at` is at or before the current time SHALL be changed to `failed` with the timeout result through a conditional write and returns `expired`; a job whose `worker_claimed_at` is not `null` returns `{"ok": true, "job": <stored job>}` without a write when its `worker_claim_token` equals the request's `claim_token`, and returns `already_claimed` otherwise; any other job SHALL get `worker_claimed_at` and `updated_at` set to the current time, `worker_claim_token` set to the request's `claim_token`, and `worker_request_id` set to the request's `request_id` through a conditional write, and the operation returns `{"ok": true, "job": <claimed job>}`. A conditional write that loses to another write SHALL be decided again after reading the job, at most 3 attempts in total, before the operation returns `unavailable`. The messages SHALL be `任務已經結束` for `not_processing`, `任務已被其他 worker 認領` for `already_claimed`, and `任務已逾期` for `expired`, each with `retryable: false`.

#### Scenario: Claim a job once

- **GIVEN** the stored AI job `00000000-0000-4000-8000-000000000010` listed below, with `created_at` `1900000000` and `expires_at` `1900000480`
- **WHEN** the job service receives `claim` for it with the listed claim token, `request_id` `r-2`, and `parser: "ai"` at the listed time
- **THEN** it returns the listed result, and the stored job ends as listed

##### Example: Claim outcomes

Token A is `00000000-0000-4000-8000-0000000000a1` and token B is `00000000-0000-4000-8000-0000000000b2`.

| Stored job | Token | Current time | Result | Stored job afterwards |
| --- | --- | --- | --- | --- |
| `processing`, `worker_claimed_at` `null` | A | `1900000010` | `ok: true` | `worker_claimed_at` and `updated_at` `1900000010`, `worker_claim_token` A, `worker_request_id` `r-2` |
| `processing`, claimed with token A at `1900000010` | A | `1900000020` | `ok: true` with the stored job | unchanged |
| `processing`, claimed with token A at `1900000010` | B | `1900000020` | `already_claimed` | unchanged |
| `processing`, `worker_claimed_at` `1900000010` without `worker_claim_token` | A | `1900000020` | `already_claimed` | unchanged |
| `completed` | A | `1900000020` | `not_processing` with `status: "completed"` | unchanged |
| `processing`, `worker_claimed_at` `null` | A | `1900000480` | `expired` | `failed`, `updated_at` `1900000480`, `result.errors` `["AI 解析逾時，請重新提交文章。"]`, `result.elapsed_time` `480` |
| `processing`, claimed with token B | A | `1900000500` | `expired` | `failed` with the timeout result, `result.elapsed_time` `500` |
| job without a `parser` field, `processing` | A | `1900000010` | `conflict` with `field: "parser"` | unchanged |

#### Scenario: Claim a regular job

- **GIVEN** the stored job `00000000-0000-4000-8000-000000000011` listed below, `processing` with `worker_claimed_at` `null`, `created_at` `1900000000`, and `expires_at` `1900000480`
- **WHEN** the job service receives `claim` for it with token A, `request_id` `r-3`, and the listed `parser` at time `1900000010`
- **THEN** it returns the listed result, and the stored job ends as listed

##### Example: Claims of regular jobs

| Stored job | Request `parser` | Result | Stored job afterwards |
| --- | --- | --- | --- |
| `parser: "regular"` | `regular` | `ok: true` | `worker_claimed_at` and `updated_at` `1900000010`, `worker_claim_token` A, `worker_request_id` `r-3` |
| no `parser` field | `regular` | `conflict` with `field: "parser"` | unchanged |
| `parser: "regular"` | `ai` | `conflict` with `field: "parser"` | unchanged |
| `parser: "ai"` | `regular` | `conflict` with `field: "parser"` | unchanged |
