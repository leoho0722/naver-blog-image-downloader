## MODIFIED Requirements

### Requirement: The job service answers internal requests

Each environment SHALL run a job service function separate from the photo function and the packaging service function. The job service SHALL accept a synchronous Lambda invocation whose event is a JSON object with an `op` field and SHALL return a JSON object. For `{"op": "get", "job_id": <non-empty string>}` it SHALL apply the rules of the job status route, as the requirement "The job service answers the job status route" lists them, to that job, including settling an expired `processing` job, AI or regular, to `failed` before answering. For `{"op": "get_packageable", "job_id": <non-empty string>}` it SHALL apply the same settling first and SHALL answer with the job only when the job's status after settling is `completed`. A successful request SHALL return `{"ok": true, "job": <job document>}`, where `<job document>` is the stored job document after settling, unchanged in shape. A rule failure SHALL return `{"ok": false, "error": {"code": <code>, "message": <message>, "retryable": <boolean>}}` with the code, message, and `retryable` listed below: `not_found` (`任務不存在`, `false`) when the job does not exist, also when it disappears while being settled; `not_ready` (`任務尚未完成或已失敗，不能打包`, `false`) only for `get_packageable` when the job is not `completed`; `malformed` (`任務資料格式錯誤`, `false`) when the AI fields of the job cannot be parsed; and `unavailable` (`任務狀態更新發生競爭，請稍後重試。`, `true`), among these two operations only for `get`, when 3 conditional writes in a row that settle an expired job fail and the job read after the last attempt is still expired. A `not_ready` error SHALL also carry `status`, the stored status when it is a string and `null` otherwise, and `is_ai`, which is `true` exactly when the job's `parser` is `"ai"`. When those 3 conditional writes fail during `get_packageable`, the job service SHALL read the stored job once more and SHALL return `not_ready` with that job's stored status. An HTTP API event, meaning an object whose `requestContext` is an object holding an `http` object, SHALL be answered as the requirements "The job service answers the job status route" and "The job service accepts regular job submissions" describe and SHALL NOT be treated as an internal request. Any other event that is not an object, has no `op` or an `op` other than `get`, `get_packageable`, `create`, `confirm_dispatch`, `reject_dispatch`, `claim`, `complete`, `fail`, and `save_extraction_log`, lacks `job_id` as a non-empty string, or lacks a field in the form that the requirement of its write operation lists, SHALL return the code `bad_request` with the message `無法辨識的任務服務請求` and `retryable: false` without reading or writing any S3 object. The write operations `create`, `confirm_dispatch`, `reject_dispatch`, `claim`, `complete`, `fail`, and `save_extraction_log` SHALL follow the requirements "The job service creates and replays submitted jobs", "The job service records the dispatch outcome", "The job service lets one worker claim a job", "The job service stores claimed results", and "The job service stores the extraction log", and SHALL use the same response shape with the codes those requirements list. Unknown extra fields in a request SHALL be ignored. Any other error SHALL end the invocation as a function error. The job service SHALL NOT start a background worker. An internal request SHALL NOT invoke any Lambda function; the only Lambda invocation the job service SHALL make is the asynchronous dispatch of the extraction worker that the requirement "The job service accepts regular job submissions" describes.

#### Scenario: Return a job from the job service

- **GIVEN** the stored job listed below
- **WHEN** the job service receives the listed operation for that job
- **THEN** it returns `ok: true` with the listed job, and the stored job ends as listed

##### Example: Successful job service requests

| Stored job | Operation | Returned `job` | Stored job afterwards |
| --- | --- | --- | --- |
| `completed` regular job with 2 image URLs | `get_packageable` | equal to the stored document | unchanged |
| `completed` AI job with 2 image URLs | `get_packageable` | equal to the stored document, with `parser: "ai"` | unchanged |
| `processing` regular job whose deadline is 10 seconds away | `get` | `status: "processing"` | unchanged |
| `processing` regular job whose deadline has passed | `get` | `status: "failed"`, `result.errors` is `["照片擷取逾時，請重新提交文章。"]` | `failed` with the same result |

#### Scenario: Report a rule failure as an error code

- **GIVEN** the stored state listed below
- **WHEN** the job service receives the listed operation
- **THEN** it returns `ok: false` with the listed code, message, `retryable`, and extra fields, and the stored job ends as listed

##### Example: Error codes

| Stored state | Operation | `code` | `message` | `retryable` | Extra fields | Stored job afterwards |
| --- | --- | --- | --- | --- | --- | --- |
| no job `missing` | `get` for `missing` | `not_found` | `任務不存在` | `false` | none | none |
| no job `missing` | `get_packageable` for `missing` | `not_found` | `任務不存在` | `false` | none | none |
| `processing` regular job whose deadline is 10 seconds away | `get_packageable` | `not_ready` | `任務尚未完成或已失敗，不能打包` | `false` | `status: "processing"`, `is_ai: false` | unchanged |
| `failed` AI job | `get_packageable` | `not_ready` | `任務尚未完成或已失敗，不能打包` | `false` | `status: "failed"`, `is_ai: true` | unchanged |
| `processing` regular job whose deadline has passed | `get_packageable` | `not_ready` | `任務尚未完成或已失敗，不能打包` | `false` | `status: "failed"`, `is_ai: false` | `failed` with the timeout result |
| regular job whose `status` is `42` | `get_packageable` | `not_ready` | `任務尚未完成或已失敗，不能打包` | `false` | `status: null`, `is_ai: false` | unchanged |
| `processing` AI job whose `expires_at` is the string `"soon"` | `get` | `malformed` | `任務資料格式錯誤` | `false` | none | unchanged |
| `processing` AI job whose `expires_at` is the string `"soon"` | `get_packageable` | `malformed` | `任務資料格式錯誤` | `false` | none | unchanged |
| expired `processing` AI job whose 3 settling writes in a row lose to other writes that keep it `processing` and expired | `get` | `unavailable` | `任務狀態更新發生競爭，請稍後重試。` | `true` | none | `processing` |

#### Scenario: Reject an unrecognized request

- **GIVEN** any stored jobs
- **WHEN** the job service receives one of the events listed below
- **THEN** it returns `ok: false` with code `bad_request`, message `無法辨識的任務服務請求`, and `retryable: false`, reads or writes no S3 object, invokes no Lambda function, and prints one `job_result_ignored` line with `reason: "bad_request"` exactly when the event is an object whose `op` is `complete` or `fail`

##### Example: Unrecognized requests

| Event |
| --- |
| `{}` |
| `"get"` |
| `{"op": "create", "job_id": "j1"}` |
| `{"op": "get"}` |
| `{"op": "get_packageable", "job_id": ""}` |
| `{"op": "get", "job_id": 42}` |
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

The API route `GET /api/jobs/{job_id}` SHALL be served by the job service function. When the job service receives an HTTP API event whose `routeKey` is `GET /api/jobs/{job_id}`, it SHALL take the job identifier from `pathParameters.job_id`, SHALL NOT read the request body, and, when the identifier is a non-empty string, SHALL answer: HTTP 200 with `job_id`, `status`, and `result` when the job has a result, for a job that is not `failed`; HTTP 500 with the same fields for a `failed` job, including a job settled to `failed` because its deadline passed; HTTP 404 with `{"error": "任務不存在"}` when the job does not exist; HTTP 503 with `{"error": "任務狀態更新發生競爭，請稍後重試。"}` when 3 conditional writes in a row that settle an expired job fail; and HTTP 500 with `{"error": "AI 任務資料格式錯誤，無法查詢狀態。"}` when the AI fields of the job cannot be parsed. When `pathParameters.job_id` is missing, is not a string, or is an empty string, the job service SHALL return HTTP 400 with `{"error": "缺少 job_id 參數"}` without reading any S3 object. When the job service receives an HTTP API event whose `routeKey` is neither `GET /api/jobs/{job_id}` nor `POST /api/photos`, it SHALL return HTTP 404 with `{"error": "未知的路徑: <path>"}`, where `<path>` is the request path without the stage prefix, and SHALL record a log entry whose `event` is `http_route_unknown` and that carries the `route_key`, without reading any S3 object. Every response to `GET /api/jobs/{job_id}`, including the error responses, SHALL carry the header `Cache-Control: no-store`, and adding that header SHALL NOT change the headers of any other response of the same process. Any other error SHALL end the invocation as a function error.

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
| `processing` AI job whose `expires_at` is the string `"soon"` | 500 | `{"error": "AI 任務資料格式錯誤，無法查詢狀態。"}` |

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
