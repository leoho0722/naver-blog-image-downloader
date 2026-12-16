## MODIFIED Requirements

### Requirement: The job service answers internal requests

Each environment SHALL run a job service function separate from the photo function and the packaging service function. The job service SHALL accept a synchronous Lambda invocation whose event is a JSON object with an `op` field and SHALL return a JSON object. For `{"op": "get", "job_id": <non-empty string>}` it SHALL apply the rules of the photo function's status query to that job, including settling an expired `processing` job, AI or regular, to `failed` before answering. For `{"op": "get_packageable", "job_id": <non-empty string>}` it SHALL apply the same settling first and SHALL answer with the job only when the job's status after settling is `completed`. A successful request SHALL return `{"ok": true, "job": <job document>}`, where `<job document>` is the stored job document after settling, unchanged in shape. A rule failure SHALL return `{"ok": false, "error": {"code": <code>, "message": <message>, "retryable": <boolean>}}` with the code, message, and `retryable` listed below: `not_found` (`任務不存在`, `false`) when the job does not exist, also when it disappears while being settled; `not_ready` (`任務尚未完成或已失敗，不能打包`, `false`) only for `get_packageable` when the job is not `completed`; `malformed` (`任務資料格式錯誤`, `false`) when the AI fields of the job cannot be parsed; and `unavailable` (`任務狀態更新發生競爭，請稍後重試。`, `true`), among these two operations only for `get`, when 3 conditional writes in a row that settle an expired job fail and the job read after the last attempt is still expired. A `not_ready` error SHALL also carry `status`, the stored status when it is a string and `null` otherwise, and `is_ai`, which is `true` exactly when the job's `parser` is `"ai"`. When those 3 conditional writes fail during `get_packageable`, the job service SHALL read the stored job once more and SHALL return `not_ready` with that job's stored status. An HTTP API event, meaning an object whose `requestContext` is an object holding an `http` object, SHALL be answered as the requirement "The job service answers the job status route" describes and SHALL NOT be treated as an internal request. Any other event that is not an object, has no `op` or an `op` other than `get`, `get_packageable`, `create`, `confirm_dispatch`, `reject_dispatch`, `claim`, `complete`, and `fail`, lacks `job_id` as a non-empty string, or lacks a field in the form that the requirement of its write operation lists, SHALL return the code `bad_request` with the message `無法辨識的任務服務請求` and `retryable: false` without reading or writing any S3 object. The write operations `create`, `confirm_dispatch`, `reject_dispatch`, `claim`, `complete`, and `fail` SHALL follow the requirements "The job service creates and replays submitted jobs", "The job service records the dispatch outcome", "The job service lets one worker claim a job", and "The job service stores claimed results", and SHALL use the same response shape with the codes those requirements list. Unknown extra fields in a request SHALL be ignored. Any other error SHALL end the invocation as a function error. The job service SHALL NOT start a background worker and SHALL NOT invoke any Lambda function.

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
| `{"op": "create", "job_id": "00000000-0000-4000-8000-000000000010", "blog_url": "https://blog.naver.com/fixture-user/225000000010", "parser": "regular"}` |
| `{"op": "confirm_dispatch", "job_id": ""}` |
| `{"op": "claim", "job_id": "j1", "claim_token": "not-a-uuid", "request_id": "r-1", "parser": "ai"}` |
| `{"op": "claim", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1", "parser": "ai"}` |
| `{"op": "complete", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1", "result": []}` |
| `{"op": "fail", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1"}` |
| `{"op": "fail", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1", "result": {"errors": ["x"]}, "timed_out": true}` |
| `{"op": "fail", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1", "timed_out": false}` |

## ADDED Requirements

### Requirement: The job service creates and replays submitted jobs

The job service SHALL accept `{"op": "create", "job_id": <lowercase UUID>, "blog_url": <non-empty string>, "parser": "ai"}`, where a lowercase UUID matches `^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`. When no job with that ID exists, it SHALL write the job only if the object is still absent, with `job_id`, `status` `processing`, the given `blog_url`, `result` `null`, `created_at` set to the current UTC Unix second, `parser` `"ai"`, `expires_at` set to `created_at` plus 480, and `dispatch_confirmed_at` and `worker_claimed_at` set to `null`, and SHALL return `{"ok": true, "created": true, "next": "dispatch", "job": <the new job>}`. When the job already exists, it SHALL return `created: false` and SHALL decide in this order: a stored `parser` that differs from the request returns the code `conflict` with `field: "parser"`; a stored `blog_url` that differs from the request character for character returns `conflict` with `field: "blog_url"`; a job whose `dispatch_confirmed_at` or `worker_claimed_at` is not `null` returns `next: "accepted"`; a `failed` job returns `next: "failed"`; a `completed` job returns `next: "accepted"`; a `processing` job whose `expires_at` is later than the current time returns `next: "dispatch"`; a `processing` job whose `expires_at` is at or before the current time SHALL be changed to `failed` with the same timeout result that the status query writes, through a conditional write, and returns `next: "failed"`. The returned `job` SHALL be the stored job after any write. Any other stored status, or an `expires_at` that is not an integer when the last two rules need it, SHALL return `malformed`. When the create write or the settling write loses to another write, the job service SHALL read the job again and decide again, at most 3 attempts in total, and SHALL then return `unavailable`. `conflict` SHALL carry the message `請求與已保存的任務不符` and `retryable: false`. The job service SHALL NOT check whether `blog_url` follows the Naver article URL rules.

#### Scenario: Create a new AI job

- **GIVEN** no job `00000000-0000-4000-8000-000000000010` exists and the current time is `1900000000`
- **WHEN** the job service receives `{"op": "create", "job_id": "00000000-0000-4000-8000-000000000010", "blog_url": "https://blog.naver.com/fixture-user/225000000010", "parser": "ai"}`
- **THEN** it returns `ok: true`, `created: true`, and `next: "dispatch"`, and the returned and stored job is `{"job_id": "00000000-0000-4000-8000-000000000010", "status": "processing", "blog_url": "https://blog.naver.com/fixture-user/225000000010", "result": null, "created_at": 1900000000, "parser": "ai", "expires_at": 1900000480, "dispatch_confirmed_at": null, "worker_claimed_at": null}`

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
| job without `parser` (a regular job) with `blog_url` `https://blog.naver.com/fixture-user/225000000010` | `blog_url` `https://blog.naver.com/fixture-user/225000000010`, `parser: "ai"` | `parser` |

#### Scenario: Report malformed or contended replays

- **GIVEN** the stored AI job listed below with the request's `job_id` and `blog_url`
- **WHEN** the job service receives `create` for it at time `1900000500`
- **THEN** it returns the listed code and `retryable`, and the stored job ends as listed

##### Example: Replays that cannot be decided

| Stored job | `code` | `retryable` | Stored job afterwards |
| --- | --- | --- | --- |
| `processing`, both acceptance fields `null`, `expires_at` is the string `"soon"` | `malformed` | `false` | unchanged |
| `processing`, both acceptance fields `null`, `expires_at` `1900000480`, and 3 settling writes in a row lose to writes that keep it `processing` without acceptance | `unavailable` | `true` | `processing` |

### Requirement: The job service records the dispatch outcome

The job service SHALL accept `{"op": "confirm_dispatch", "job_id": <non-empty string>}` and `{"op": "reject_dispatch", "job_id": <non-empty string>}` and SHALL answer both with `{"ok": true, "next": <"accepted" or "failed">, "job": <the stored job after any write>}` or an error. For both operations, a job whose `dispatch_confirmed_at` or `worker_claimed_at` is not `null`, or a `completed` job, SHALL return `next: "accepted"` without a write, and a `failed` job whose two acceptance fields are `null` SHALL return `next: "failed"` without a write. For a `processing` job whose two acceptance fields are `null`, `confirm_dispatch` SHALL set `dispatch_confirmed_at` and `updated_at` to the current time and return `next: "accepted"`, and `reject_dispatch` SHALL set `status` to `failed`, `updated_at` to the current time, and `result` to zero counts, an empty `image_urls`, `errors` `["服務暫時無法開始處理這篇文章，請稍後再重新提交。"]`, and `elapsed_time` `0`, and return `next: "failed"`. Neither operation SHALL compare the current time with `expires_at`. A missing job SHALL return `not_found`, any other stored status SHALL return `malformed`, and a write that loses to another write SHALL be decided again after reading the job, at most 3 attempts in total, before the operation returns `unavailable`.

#### Scenario: Record the dispatch outcome

- **GIVEN** the stored AI job listed below
- **WHEN** the job service receives the listed operation for it at time `1900000005`
- **THEN** it returns `ok: true` with the listed `next`, and the stored job ends as listed

##### Example: Dispatch outcomes

| Stored job | Operation | `next` | Stored job afterwards |
| --- | --- | --- | --- |
| `processing`, both acceptance fields `null` | `confirm_dispatch` | `accepted` | `dispatch_confirmed_at` and `updated_at` are `1900000005` |
| `processing`, `worker_claimed_at` `1900000004` | `confirm_dispatch` | `accepted` | unchanged |
| `failed`, both acceptance fields `null` | `confirm_dispatch` | `failed` | unchanged |
| `processing`, both acceptance fields `null`, `expires_at` `1900000001` | `confirm_dispatch` | `accepted` | `dispatch_confirmed_at` and `updated_at` are `1900000005` |
| `processing`, both acceptance fields `null` | `reject_dispatch` | `failed` | `failed`, `updated_at` `1900000005`, `result.errors` `["服務暫時無法開始處理這篇文章，請稍後再重新提交。"]`, `result.elapsed_time` `0` |
| `processing`, `dispatch_confirmed_at` `1900000003` | `reject_dispatch` | `accepted` | unchanged |
| `completed`, `worker_claimed_at` `1900000004` | `reject_dispatch` | `accepted` | unchanged |

#### Scenario: Report a missing job when recording the dispatch outcome

- **GIVEN** no job `00000000-0000-4000-8000-000000000011` exists
- **WHEN** the job service receives `confirm_dispatch` or `reject_dispatch` for that job
- **THEN** it returns `ok: false` with code `not_found` and writes no S3 object

### Requirement: The job service lets one worker claim a job

The job service SHALL accept `{"op": "claim", "job_id": <non-empty string>, "claim_token": <lowercase UUID>, "request_id": <non-empty string>, "parser": "ai"}` and SHALL decide in this order: a missing job returns `not_found`; a stored `parser` that differs from the request returns `conflict` with `field: "parser"`; a job whose `status` is not `processing` returns `not_processing` with `status`, the stored status when it is a string and `null` otherwise; a job whose `expires_at` is not an integer returns `malformed`; a job whose `expires_at` is at or before the current time SHALL be changed to `failed` with the timeout result through a conditional write and returns `expired`; a job whose `worker_claimed_at` is not `null` returns `{"ok": true, "job": <stored job>}` without a write when its `worker_claim_token` equals the request's `claim_token`, and returns `already_claimed` otherwise; any other job SHALL get `worker_claimed_at` and `updated_at` set to the current time, `worker_claim_token` set to the request's `claim_token`, and `worker_request_id` set to the request's `request_id` through a conditional write, and the operation returns `{"ok": true, "job": <claimed job>}`. A conditional write that loses to another write SHALL be decided again after reading the job, at most 3 attempts in total, before the operation returns `unavailable`. The messages SHALL be `任務已經結束` for `not_processing`, `任務已被其他 worker 認領` for `already_claimed`, and `任務已逾期` for `expired`, each with `retryable: false`.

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
| job without `parser` (a regular job), `processing` | A | `1900000010` | `conflict` with `field: "parser"` | unchanged |

### Requirement: The job service stores claimed results

The job service SHALL accept `{"op": "complete", "job_id": <non-empty string>, "claim_token": <lowercase UUID>, "result": <JSON object>}` and `{"op": "fail", "job_id": <non-empty string>, "claim_token": <lowercase UUID>}` carrying exactly one of `result` as a JSON object and `timed_out: true`, from synchronous and asynchronous invocations alike, and SHALL decide in this order: a missing job returns `not_found`; a job whose `status` is not `processing` returns `not_processing` with `status`; a job whose `worker_claim_token` differs from the request's `claim_token` returns `claim_mismatch` with the message `任務不是由這個認領代號認領` and `retryable: false`; a job whose `expires_at` is not an integer returns `malformed`; a job whose `expires_at` is at or before the current time SHALL be changed to `failed` with the timeout result through a conditional write and returns `expired`; any other job SHALL get `status` `completed` for `complete` or `failed` for `fail`, `result` set to the request's `result`, or to the timeout result when `fail` carries `timed_out: true`, and `updated_at` set to the current time through a conditional write, and the operation returns `{"ok": true, "job": <stored job>}`. A conditional write that loses to another write SHALL be decided again after reading the job, at most 3 attempts in total; when the last attempt also loses, the invocation SHALL end as a function error so that Lambda retries an asynchronous event. For every outcome other than success, the job service SHALL print one log line `{"event": "job_result_ignored", "op": <op>, "job_id": <job_id>, "reason": <code>}` that `DEBUG_MODE` does not control; when the code is `not_processing`, the line SHALL also carry `status` with the stored status, or `null` when that status is not a string, and for any other code it SHALL NOT carry `status`. A `bad_request` answer to an event whose `op` is `complete` or `fail` SHALL also print that line with `reason: "bad_request"`, with `job_id` only when the event's `job_id` is a string. When `complete` or `fail` ends as a function error, whether because the last conditional write also loses or because of any other exception, the job service SHALL first print one log line `{"event": "job_result_failed", "op": <op>, "job_id": <job_id>, "error_type": <the exception class name>}` that `DEBUG_MODE` does not control, with `job_id` only when the event's `job_id` is a string, SHALL then let the same exception propagate, and SHALL NOT print `job_result_ignored` for that invocation; other operations SHALL print neither line. These operations SHALL NOT replace a `completed` or `failed` job.

#### Scenario: Store a claimed worker result

- **GIVEN** the stored AI job `00000000-0000-4000-8000-000000000010` listed below, with `created_at` `1900000000` and `expires_at` `1900000480`
- **WHEN** the job service receives the listed request at the listed time
- **THEN** it returns the listed result, the stored job ends as listed, and it prints a `job_result_ignored` line exactly when the listed reason is not "none", carrying the listed `status` when one is listed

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
- **THEN** the `get` changes the job to `failed` with the timeout result and `result.elapsed_time` `485`, the `complete` returns `not_processing` with `status: "failed"` and leaves the job unchanged, and the job service prints one `job_result_ignored` line with `op: "complete"`, `reason: "not_processing"`, and `status: "failed"`

### Requirement: Job service operations have shared examples

The repository SHALL keep `contracts/job/operations.json` as `{"examples": [...]}`, where each example has a unique `name`, the `op`, `now` as a UTC Unix second, `stored` as the job document before the call or `null` when no job exists, `request`, `response`, and `stored_after` as the job document after the call or `null` when no job exists. The Backend CI SHALL run every example against the job service entry with an in-memory S3 that holds `stored` and with the time fixed at `now`, and SHALL fail when the response or the stored job afterwards differs from the example. Every write operation and every code that the write-operation requirements list SHALL appear in at least one example, except `unavailable`, which needs writes that keep losing and is therefore tested outside the shared examples; the CI SHALL fail when an operation or code is missing. `contracts/job/cases.json` SHALL include a job that `claim` wrote, with `worker_claim_token` and `worker_request_id`.

#### Scenario: Check the job service against the shared examples

- **WHEN** the backend test suite runs
- **THEN** every example in `contracts/job/operations.json` returns its `response` and leaves its `stored_after`

#### Scenario: Require an example for every operation and code

- **GIVEN** `contracts/job/operations.json` has no example whose `op` is `claim`
- **WHEN** the backend test suite runs
- **THEN** the shared example test fails and names `claim`
