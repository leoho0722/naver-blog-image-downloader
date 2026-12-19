## MODIFIED Requirements

### Requirement: The job service answers internal requests

Each environment SHALL run a job service function separate from the photo function and the packaging service function. The job service SHALL accept a synchronous Lambda invocation whose event is a JSON object with an `op` field and SHALL return a JSON object. For `{"op": "get_packageable", "job_id": <non-empty string>}` it SHALL first settle the job as the job status route does, as the requirement "The job service answers the job status route" describes it, changing an expired `processing` job, AI or regular, to `failed`, and SHALL answer with the job only when the job's status after settling is `completed`. A successful request SHALL return `{"ok": true, "job": <job document>}`, where `<job document>` is the stored job document after settling, unchanged in shape. A rule failure SHALL return `{"ok": false, "error": {"code": <code>, "message": <message>, "retryable": <boolean>}}` with the code, message, and `retryable` listed below: `not_found` (`任務不存在`, `false`) when the job does not exist, also when it disappears while being settled; `not_ready` (`任務尚未完成或已失敗，不能打包`, `false`) when the job is not `completed`; and `malformed` (`任務資料格式錯誤`, `false`) when the AI fields of the job cannot be parsed. A `not_ready` error SHALL also carry `status`, the stored status when it is a string and `null` otherwise, and `is_ai`, which is `true` exactly when the job's `parser` is `"ai"`. When 3 conditional writes in a row that settle an expired job fail during `get_packageable`, the job service SHALL read the stored job once more and SHALL return `not_ready` with that job's stored status; `get_packageable` SHALL NOT return `unavailable`. An HTTP API event, meaning an object whose `requestContext` is an object holding an `http` object, SHALL be answered as the requirements "The job service answers the job status route" and "The job service accepts regular job submissions" describe and SHALL NOT be treated as an internal request. Any other event that is not an object, has no `op` or an `op` other than `get_packageable`, `create`, `confirm_dispatch`, `reject_dispatch`, `claim`, `complete`, `fail`, and `save_extraction_log`, lacks `job_id` as a non-empty string, or lacks a field in the form that the requirement of its write operation lists, SHALL return the code `bad_request` with the message `無法辨識的任務服務請求` and `retryable: false` without reading or writing any S3 object. An event whose `op` is `get` is such an event: the job service has no `get` operation, and the job status route reads a job inside the job service without an internal request. The write operations `create`, `confirm_dispatch`, `reject_dispatch`, `claim`, `complete`, `fail`, and `save_extraction_log` SHALL follow the requirements "The job service creates and replays submitted jobs", "The job service records the dispatch outcome", "The job service lets one worker claim a job", "The job service stores claimed results", and "The job service stores the extraction log", and SHALL use the same response shape with the codes those requirements list. Unknown extra fields in a request SHALL be ignored. Any other error SHALL end the invocation as a function error. The job service SHALL NOT start a background worker. An internal request SHALL NOT invoke any Lambda function; the only Lambda invocation the job service SHALL make is the asynchronous dispatch of the extraction worker that the requirement "The job service accepts regular job submissions" describes.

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

### Requirement: The job service keeps collected log entries only for the current invocation

The job service entry (`job_service_app.lambda_handler`) SHALL empty the collected log, the module-level list that `helper.get_logs()` returns, at the start of every invocation, before it handles the event, whatever the event is. When an invocation returns or raises, the collected log SHALL hold only entries recorded during that invocation.

#### Scenario: Drop entries recorded before the invocation

- **GIVEN** the collected log holds an entry with the message `earlier-entry` recorded in the same process before the invocation
- **WHEN** the job service handles `{"op": "get_packageable", "job_id": "missing"}`
- **THEN** after it returns, `helper.get_logs()` contains no entry whose message is `earlier-entry`

### Requirement: The job service stores claimed results

The job service SHALL accept `{"op": "complete", "job_id": <non-empty string>, "claim_token": <lowercase UUID>, "result": <JSON object>}` and `{"op": "fail", "job_id": <non-empty string>, "claim_token": <lowercase UUID>}` carrying exactly one of `result` as a JSON object and `timed_out: true`, from synchronous and asynchronous invocations alike, and SHALL decide in this order: a missing job returns `not_found`; a job whose `status` is not `processing` returns `not_processing` with `status`; a job whose `worker_claim_token` differs from the request's `claim_token` returns `claim_mismatch` with the message `任務不是由這個認領代號認領` and `retryable: false`; a job whose `expires_at` is not an integer returns `malformed`; a job whose `expires_at` is at or before the current time SHALL be changed to `failed` with the timeout result through a conditional write and returns `expired`; any other job SHALL get `status` `completed` for `complete` or `failed` for `fail`, `result` set to the request's `result`, or to the timeout result when `fail` carries `timed_out: true`, and `updated_at` set to the current time through a conditional write, and the operation returns `{"ok": true, "job": <stored job>}`. A conditional write that loses to another write SHALL be decided again after reading the job, at most 3 attempts in total; when the last attempt also loses, the invocation SHALL end as a function error so that Lambda retries an asynchronous event. For every outcome other than success, the job service SHALL print one log line `{"event": "job_result_ignored", "op": <op>, "job_id": <job_id>, "reason": <code>}` that `DEBUG_MODE` does not control; when the code is `not_processing`, the line SHALL also carry `status` with the stored status, or `null` when that status is not a string, and for any other code it SHALL NOT carry `status`. When the code is `not_processing`, `claim_mismatch`, or `expired`, the line SHALL also carry `parser` with the `parser` of the stored job, or `null` when the stored job has no `parser` or its `parser` is not a string; for any other code it SHALL NOT carry `parser`. The answer to the request SHALL NOT change because of this field. A `bad_request` answer to an event whose `op` is `complete` or `fail` SHALL also print that line with `reason: "bad_request"`, with `job_id` only when the event's `job_id` is a string. When `complete` or `fail` ends as a function error, whether because the last conditional write also loses or because of any other exception, the job service SHALL first print one log line `{"event": "job_result_failed", "op": <op>, "job_id": <job_id>, "error_type": <the exception class name>}` that `DEBUG_MODE` does not control, with `job_id` only when the event's `job_id` is a string, SHALL then let the same exception propagate, and SHALL NOT print `job_result_ignored` for that invocation; other operations SHALL print neither line. These operations SHALL NOT replace a `completed` or `failed` job.

#### Scenario: Store a claimed worker result

- **GIVEN** the stored AI job `00000000-0000-4000-8000-000000000010` listed below, with `created_at` `1900000000` and `expires_at` `1900000480`
- **WHEN** the job service receives the listed request at the listed time
- **THEN** it returns the listed result, the stored job ends as listed, and it prints a `job_result_ignored` line exactly when the listed reason is not "none", carrying the listed `status` when one is listed and `parser: "ai"` when the listed reason is `not_processing`, `claim_mismatch`, or `expired`

##### Example: Result outcomes

Token A is `00000000-0000-4000-8000-0000000000a1` and token B is `00000000-0000-4000-8000-0000000000b2`. Result R is `{"total_images": 2, "successful_downloads": 2, "failure_downloads": 0, "image_urls": ["https://blogfiles.pstatic.net/fixture/a.jpg?type=w3840", "https://blogfiles.pstatic.net/fixture/b.jpg?type=w3840"], "errors": [], "elapsed_time": 42.5}`.

| Stored job | Request | Current time | Result | Stored job afterwards | Logged reason |
| --- | --- | --- | --- | --- | --- |
| `processing`, claimed with token A | `complete`, token A, result R | `1900000300` | `ok: true` | `completed`, `result` R, `updated_at` `1900000300` | none |
| `processing`, claimed with token A | `fail`, token A, result with `errors` `["服務暫時無法解析這篇文章，請稍後再重新提交。"]` | `1900000300` | `ok: true` | `failed` with that result, `updated_at` `1900000300` | none |
| `processing`, claimed with token A | `fail`, token A, `timed_out: true` | `1900000460` | `ok: true` | `failed`, `result.errors` `["AI 解析逾時，請重新提交文章。"]`, `result.elapsed_time` `460` | none |
| `processing`, claimed with token A | `complete`, token A, result R | `1900000480` | `expired` | `failed` with the timeout result, `result.elapsed_time` `480` | `expired` |
| `completed` with result R, claimed with token A | `complete`, token A, result R | `1900000310` | `not_processing` with `status: "completed"` | unchanged | `not_processing` with `status: "completed"` |
| `processing`, claimed with token A | `complete`, token B, result R | `1900000300` | `claim_mismatch` | unchanged | `claim_mismatch` |
| `processing`, `worker_claimed_at` `null` | `fail`, token A, `timed_out: true` | `1900000300` | `claim_mismatch` | unchanged | `claim_mismatch` |
| no job | `complete`, token A, result R | `1900000300` | `not_found` | no job | `not_found` |

#### Scenario: Let Lambda retry a contended result

- **GIVEN** a `processing` AI job claimed with token A whose 3 conditional writes in a row lose to writes that keep it `processing` and claimed with token A
- **WHEN** the job service receives `complete` with token A
- **THEN** the invocation ends as a function error, the stored job is still `processing`, and the job service prints exactly one `job_result_failed` line with `op: "complete"`, the job's `job_id`, and `error_type: "JobConflictError"`, and no `job_result_ignored` line

#### Scenario: Log a result that arrives after a status query failed the job

- **GIVEN** the stored AI job `00000000-0000-4000-8000-000000000010` is `processing`, claimed with token A, with `created_at` `1900000000` and `expires_at` `1900000480`
- **WHEN** the job service answers `GET /api/jobs/{job_id}` for that job at `1900000485`, and then receives `complete` with token A and result R at `1900000500`
- **THEN** the status query returns HTTP 500 with `status: "failed"` and changes the job to `failed` with the timeout result and `result.elapsed_time` `485`, prints no `job_result_ignored` or `job_result_failed` line, the `complete` returns `not_processing` with `status: "failed"` and leaves the job unchanged, and the job service prints one `job_result_ignored` line with `op: "complete"`, `reason: "not_processing"`, `status: "failed"`, and `parser: "ai"`

#### Scenario: Log the parser of an ignored result

- **GIVEN** the listed stored job, token A `00000000-0000-4000-8000-0000000000a1`, and result R of the scenario "Store a claimed worker result"
- **WHEN** the job service receives `complete` with token A and result R at the listed time
- **THEN** it prints one `job_result_ignored` line with `op: "complete"` and the listed fields, and no other field than `event`, `op`, `job_id`, and those

##### Example: Logged parser

| Stored job | Current time | Logged fields |
| --- | --- | --- |
| `processing` regular job with `parser: "regular"`, claimed with token A, `expires_at` `1900000480` | `1900000480` | `reason: "expired"`, `parser: "regular"` |
| `failed` job without `parser`, created by the photo function before this change | `1900000300` | `reason: "not_processing"`, `status: "failed"`, `parser: null` |
| `processing` regular job with `parser: "regular"`, claimed with token B `00000000-0000-4000-8000-0000000000b2` | `1900000300` | `reason: "claim_mismatch"`, `parser: "regular"` |
| no job | `1900000300` | `reason: "not_found"` |
