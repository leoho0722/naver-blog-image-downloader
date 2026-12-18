## RENAMED Requirements

FROM: `### Requirement: Python accepts regular extraction jobs asynchronously`
TO: `### Requirement: The photo function forwards regular job submissions to the job service`

FROM: `### Requirement: Status query reports the stored regular job`
TO: `### Requirement: The job status route reports the stored regular job`

## MODIFIED Requirements

### Requirement: The photo function forwards regular job submissions to the job service

The Python photo function (`app.lambda_handler`) SHALL hand every HTTP API event for `POST /api/photos` to the job service, which decides the submission as the `backend-job-service` requirement "The job service accepts regular job submissions" describes: the request rules, the article URL check, the `Idempotency-Key`, the job creation with `parser: "regular"` and a deadline 480 seconds after creation, the dispatch of the extraction worker, and every response. The photo function SHALL NOT read or check the request body or headers of such an event and SHALL NOT read or write any S3 object while handling it.

It SHALL read the job service function name from its `JOB_SERVICE_FUNCTION_NAME` environment variable and SHALL invoke that function exactly once with `InvocationType: "RequestResponse"`, with the AWS SDK's own retries turned off, with a read timeout of 15 seconds, and with the received event unchanged as the payload, and SHALL NOT retry. When the invocation returns a JSON object whose `statusCode` is an integer and not a boolean, the photo function SHALL return that object unchanged. When Lambda refuses the invocation for lack of concurrency, the photo function SHALL return HTTP 503 with `{"error": "服務暫時忙碌，請稍後再試一次。"}`, the message the job service uses for the same situation, with the headers that `response_builder.build_response` adds to every API response. When `JOB_SERVICE_FUNCTION_NAME` is missing or empty, the invocation reports a function error or fails in any other way, or the returned payload is not a JSON object with an integer `statusCode`, the invocation of the photo function SHALL end as a function error.

For each such event, the photo function SHALL print exactly one line with `helper.log_event`, whatever the value of `DEBUG_MODE`, as the JSON object `{"event": "submission_forward", "outcome": <outcome>, "duration_ms": <integer milliseconds spent on the invocation>}`, plus `http_status` when the outcome is `ok`. The outcome SHALL be `ok`; `throttled`; `function_error`; `not_json_object` when the payload is not a JSON object; `malformed_response` when it is a JSON object without an integer `statusCode`; `timeout` when connecting to Lambda or reading its answer timed out; `connection_error` when the Lambda service could not be reached; `invoke_error` for any other AWS error; or `not_configured` when the environment variable is missing or empty and no invocation is made. The line SHALL NOT contain the event, the request body, any header, the submitted URL, the function name or ARN, or an account ID.

A request body that selects an operation with an `action` field, which pages older than Web 1.9.0 send, SHALL receive the job service's HTTP 400 with `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。"}`; the photo function SHALL NOT answer `action` itself. An HTTP API event for any other path or method SHALL receive HTTP 404 with `{"error": "未知的路徑: <path>"}` without reading the request body and without invoking any function. `OPTIONS` preflight requests and `_async_worker` events SHALL be handled as before.

#### Scenario: Submit a blog URL through the photo function

- **GIVEN** an empty photo bucket and a job service that answers through the shared flow fakes, with the current time 1900000000
- **WHEN** the photo function receives `POST /api/photos` with the `Idempotency-Key` `00000000-0000-4000-8000-000000000041` and the body `{"blog_url": "https://m.blog.naver.com/user/1"}`
- **THEN** the job service receives exactly one `RequestResponse` invocation whose payload equals the received event, and the response is HTTP 202 with `{"job_id": "00000000-0000-4000-8000-000000000041", "status": "processing"}`
- **AND** the stored job has `blog_url` `https://blog.naver.com/user/1`, `parser: "regular"`, `created_at` 1900000000, and `expires_at` 1900000480, and the extraction worker is invoked once with `InvocationType: "Event"` and `{"_async_worker": true, "_worker_type": "photos", "job_id": "00000000-0000-4000-8000-000000000041"}`
- **AND** the photo function prints one `submission_forward` line with `outcome: "ok"` and `http_status: 202`

#### Scenario: Ask pages that still send an action to reload

- **GIVEN** an empty photo bucket and a job service that answers through the shared flow fakes
- **WHEN** the photo function receives `POST /api/photos` without an `Idempotency-Key` header and with the listed body
- **THEN** the response is HTTP 400 with `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。"}`, no job is read or written, and no worker is invoked

##### Example: requests from pages older than Web 1.9.0

| Body |
| --- |
| `{"action": "download", "blog_url": "https://blog.naver.com/user/1"}` |
| `{"action": "status", "job_id": "00000000-0000-4000-8000-000000000041"}` |
| `{"action": "package", "job_id": "00000000-0000-4000-8000-000000000041", "indices": [0]}` |
| `{"action": "package_status", "package_id": "p1"}` |

#### Scenario: Forward a body without reading it

- **GIVEN** a job service stand-in that answers every invocation with `{"statusCode": 400, "headers": {"Content-Type": "application/json"}, "body": "{\"error\": \"x\"}"}`
- **WHEN** the photo function receives `POST /api/photos` whose `body` is the text `{`
- **THEN** the job service receives the event unchanged and the photo function returns the stand-in's object unchanged

#### Scenario: Report a busy job service

- **GIVEN** Lambda refuses the invocation of the job service for lack of concurrency
- **WHEN** the photo function receives `POST /api/photos` with a valid submission
- **THEN** the response is HTTP 503 with `{"error": "服務暫時忙碌，請稍後再試一次。"}`, and the photo function prints one `submission_forward` line with `outcome: "throttled"`

#### Scenario: End the invocation when the forward fails

- **GIVEN** the job service invocation ends as listed
- **WHEN** the photo function receives `POST /api/photos` with a valid submission
- **THEN** the invocation of the photo function ends as a function error after exactly one invocation attempt, and the photo function prints one `submission_forward` line with the listed outcome

##### Example: failed forwards

| Job service invocation | `outcome` |
| --- | --- |
| `FunctionError: "Unhandled"` | `function_error` |
| payload `[]` | `not_json_object` |
| payload `{"body": "{}"}` without `statusCode` | `malformed_response` |
| payload `{"statusCode": true}` | `malformed_response` |
| the read times out after 15 seconds | `timeout` |
| `JOB_SERVICE_FUNCTION_NAME` is empty, so no invocation is attempted | `not_configured` |

#### Scenario: Return 404 for an unknown path without parsing the body

- **GIVEN** the photo function receives a `POST /api/whatsNew` HTTP API event whose `body` is `{`
- **WHEN** `lambda_handler` processes the event
- **THEN** the response is HTTP 404 with `{"error": "未知的路徑: /api/whatsNew"}`, no function is invoked, and the function makes no call to the photo bucket

### Requirement: The job status route reports the stored regular job

`GET /api/jobs/{job_id}`, which the job service answers as the `backend-job-service` requirement "The job service answers the job status route" describes, SHALL return the stored state of a job that has no `parser: "ai"` marker. It SHALL NOT write to S3, except to mark an expired regular job `failed` as the requirement "Regular jobs end at their deadline" describes; the response SHALL then report the job after that write. A `processing` job SHALL return HTTP 200 with `job_id` and `status`, and without a `result` key while the stored result is `null`. A `completed` job SHALL return HTTP 200 with `job_id`, `status`, and the stored `result`. A `failed` job SHALL return HTTP 500 with `job_id`, `status`, and the stored `result`. When 3 conditional write attempts in a row fail and the job read after the last attempt is still expired, the route SHALL return HTTP 503 with `{"error": "任務狀態更新發生競爭，請稍後重試。"}`. A request whose `pathParameters.job_id` is missing, is not a string, or is an empty string SHALL return HTTP 400 with `{"error": "缺少 job_id 參數"}`, and a `job_id` whose document S3 reports as missing (`NoSuchKey`) SHALL return HTTP 404 with `{"error": "任務不存在"}`. Any other S3 error while reading the job, such as `AccessDenied`, SHALL NOT be reported as an unknown job; it SHALL end the job service invocation as a function error.

#### Scenario: Query a stored regular job

- **GIVEN** a stored regular job in the listed state whose deadline has not passed
- **WHEN** a client sends `GET /api/jobs/{job_id}` for that job
- **THEN** the response matches the listed status code and body, and nothing is written to S3

##### Example: stored states

| Stored status | Stored result | HTTP status | Response body |
| ------------- | ------------- | ----------- | ------------- |
| `processing` | `null` | 200 | `job_id`, `status: "processing"` |
| `completed` | 1 image URL | 200 | `job_id`, `status: "completed"`, `result` |
| `failed` | `{"error": "boom"}` | 500 | `job_id`, `status: "failed"`, `result` |

#### Scenario: Report an expired regular job as failed

- **GIVEN** a stored `processing` regular job whose deadline has passed
- **WHEN** a client sends `GET /api/jobs/{job_id}` for that job
- **THEN** the stored job becomes `failed` with the timeout result, and the response is HTTP 500 with `job_id`, `status: "failed"`, and that result

#### Scenario: Ask the client to retry when settlement keeps conflicting

- **GIVEN** a stored expired `processing` regular job, and another writer changes the job document before each of 3 conditional writes while leaving it expired `processing`
- **WHEN** a client sends `GET /api/jobs/{job_id}` for that job
- **THEN** the response is HTTP 503 with `{"error": "任務狀態更新發生競爭，請稍後重試。"}`

#### Scenario: Reject a status query without a job ID

- **GIVEN** any stored jobs
- **WHEN** the job service receives `GET /api/jobs/{job_id}` with `pathParameters` `{"job_id": ""}`
- **THEN** the response is HTTP 400 with `{"error": "缺少 job_id 參數"}`

#### Scenario: Report an unknown job

- **GIVEN** no job stored for `missing-job` and S3 answers `NoSuchKey` for its document
- **WHEN** a client sends `GET /api/jobs/missing-job`
- **THEN** the response is HTTP 404 with `{"error": "任務不存在"}`

#### Scenario: Propagate an S3 error other than a missing job

- **GIVEN** S3 answers `AccessDenied` when the job document of `locked-job` is read
- **WHEN** a client sends `GET /api/jobs/locked-job`
- **THEN** the job service invocation ends with that S3 error as a function error instead of returning a response, and nothing is written to S3

### Requirement: Regular jobs end at their deadline

A regular job is a job document without the `parser: "ai"` marker. The deadline of a regular job SHALL be its `expires_at` when `expires_at` is an integer and not a boolean; otherwise `created_at` plus 300 seconds when `created_at` is an integer or a float and not a boolean; a regular job with neither has no deadline. A regular job is expired when its stored status is `processing` and the current UTC Unix time in seconds is at or after its deadline. When the job service reads an expired regular job to answer the job status route, `get`, or `get_packageable`, it SHALL mark the job `failed` with a conditional write that succeeds only when the job document is unchanged since that read, and SHALL then continue with the failed job. The failed job SHALL keep its other stored fields, SHALL set `updated_at` to the current time, and SHALL store the timeout result `{"total_images": 0, "successful_downloads": 0, "failure_downloads": 0, "image_urls": [], "errors": ["照片擷取逾時，請重新提交文章。"], "elapsed_time": <max(0, now - created_at) in seconds>}`, using the current time in place of a `created_at` that is missing or not a number. When the conditional write fails because the job changed, the job service SHALL read the job again and decide again from the stored state, up to 3 write attempts in total. A regular job that is not expired SHALL NOT be written by these reads. A regular job created through the job service's `create` stores `expires_at` 480 seconds after `created_at`; the 300-second rule applies only to regular jobs stored without an integer `expires_at`.

#### Scenario: Settle an expired regular job on read

- **GIVEN** a stored regular job in the listed state, and the current time listed
- **WHEN** a client sends `GET /api/jobs/{job_id}` for that job
- **THEN** the stored job and the response follow the listed outcome

##### Example: deadline outcomes

| Stored job | Current time | Stored status afterwards | Response |
| ---------- | ------------ | ------------------------ | -------- |
| `processing`, `created_at: 1000`, `expires_at: 1300` | 1299 | `processing` | HTTP 200, `status: "processing"` |
| `processing`, `created_at: 1000`, `expires_at: 1300` | 1300 | `failed` with the timeout result, `elapsed_time: 300` | HTTP 500, `status: "failed"`, the timeout result |
| `processing`, `created_at: 1000`, no `expires_at` | 1300 | `failed` with the timeout result | HTTP 500, `status: "failed"` |
| `processing`, `created_at: 1000`, no `expires_at` | 1299 | `processing` | HTTP 200, `status: "processing"` |
| `processing`, no `created_at`, no `expires_at` | 999999 | `processing` | HTTP 200, `status: "processing"` |
| `completed`, `expires_at: 1300`, 1 image URL | 5000 | `completed`, unchanged | HTTP 200, `status: "completed"` |

#### Scenario: Keep a result written by another writer during settlement

- **GIVEN** an expired `processing` regular job, and another writer stores `completed` with 1 image URL after the job status route reads the job and before its conditional write
- **WHEN** the job status route tries to mark the job `failed`
- **THEN** the conditional write fails, the job service reads the job again, the stored job stays `completed`, and the response is HTTP 200 with `status: "completed"`
