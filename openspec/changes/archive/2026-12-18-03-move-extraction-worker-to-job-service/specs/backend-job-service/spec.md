## ADDED Requirements

### Requirement: Python callers log every job service call

Each invocation of the job service function made by Python's job service client (`jobs.client`), whether from the packaging service or from the extraction worker, SHALL print exactly one line with `helper.log_event`, whatever the value of `DEBUG_MODE`, as a JSON object with the same event and field names as the Go client's `job_service_call` record: `event` (`job_service_call`), `op` (the operation sent), `job_id` (present only when the request's `job_id` is a string), `outcome`, and `duration_ms` (the integer number of milliseconds from just before the invocation to just after its outcome is known). When the failure of an invocation carries an AWS error code or an HTTP status code, the line SHALL also carry `error_code` and `error_http_status`; otherwise it SHALL NOT carry these fields. `outcome` SHALL be one of:

- `ok`: a synchronous invocation returned `ok: true`.
- `queued`: Lambda accepted an asynchronous invocation (`InvocationType: "Event"`).
- the error code of the job service's answer, such as `not_found` or `already_claimed`, when a synchronous invocation returned `ok: false` with a recognized code.
- `throttled`: Lambda refused the invocation because the job service has no concurrency left.
- `function_error`: the job service ended with a function error.
- `not_json_object`: the response is not a JSON object.
- `malformed_response`: the response is a JSON object that does not have the expected shape.
- `unknown_error_code`: the response carries an error code that the caller does not recognize.
- `request_too_large`: the request was not sent because it is longer than the limit of the invocation type.
- `timeout`: connecting to Lambda or reading its answer timed out.
- `connection_error`: the Lambda service could not be reached.
- `invoke_error`: any other AWS error.

Each invocation that the caller sends SHALL print its own line, so a `claim` that the worker sends again with the same token prints a second line. Retries that the AWS SDK makes inside one invocation, such as the second attempt of an asynchronous `complete` or `fail`, belong to that invocation and SHALL NOT print another line. The line SHALL NOT contain the request's `result`, `logs`, `blog_url`, `claim_token`, the function name or ARN, or the text of an error message.

#### Scenario: Log each job service call of the extraction worker

- **GIVEN** a stored `processing` regular job and an extraction that returns 2 image URLs
- **WHEN** the extraction worker runs for that job
- **THEN** standard output holds, in order, one `job_service_call` line with `op: "claim"` and `outcome: "ok"`, one with `op: "complete"` and `outcome: "queued"`, and one with `op: "save_extraction_log"` and `outcome: "ok"`, each with the job's `job_id` and an integer `duration_ms`

#### Scenario: Log the outcome of a failed call

- **WHEN** the extraction worker or the packaging service invokes the job service and the invocation ends in the listed way
- **THEN** the `job_service_call` line for it has the listed `outcome`

##### Example: Call outcomes

| Invocation ends | `outcome` |
| --- | --- |
| `claim` returns the code `already_claimed` | `already_claimed` |
| `get_packageable` returns the code `not_ready` | `not_ready` |
| Lambda refuses the invocation with `TooManyRequestsException` | `throttled`, with `error_code: "TooManyRequestsException"` and `error_http_status: 429` |
| the response reports `FunctionError: "Unhandled"` | `function_error` |
| the response is the JSON text `[]` | `not_json_object` |
| the response is `{"ok": true}` without `job` for `claim` | `malformed_response` |
| the response carries the code `teapot` | `unknown_error_code` |
| the `complete` request is 262145 bytes long | `request_too_large`, and no invocation is made |
| the read times out | `timeout` |
| Lambda refuses the invocation with `AccessDeniedException` | `invoke_error`, with `error_code: "AccessDeniedException"` and `error_http_status: 403` |

## MODIFIED Requirements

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
- **WHEN** the job service answers `get` for that job at `1900000485`, and then receives `complete` with token A and result R at `1900000500`
- **THEN** the `get` changes the job to `failed` with the timeout result and `result.elapsed_time` `485`, the `complete` returns `not_processing` with `status: "failed"` and leaves the job unchanged, and the job service prints one `job_result_ignored` line with `op: "complete"`, `reason: "not_processing"`, `status: "failed"`, and `parser: "ai"`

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
