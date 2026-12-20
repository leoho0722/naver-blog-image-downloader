# backend-photo-extraction Specification

## Purpose

Python's regular photo extraction: the job service accepts a Naver Blog URL through `POST /api/photos` and dispatches the extraction worker, the photo function runs only that worker, which extracts the photo URLs in the background, and `GET /api/jobs/{job_id}` reports the stored job state. It also fixes where regular job documents and extraction logs are stored, which the packaging flow and operators rely on.

## Requirements

### Requirement: Extraction worker publishes the job result

When the photo function, the Python function that runs only the extraction worker, receives an event with `_async_worker` and `_worker_type: "photos"`, or with `_async_worker` and no `_worker_type`, it SHALL run the extraction worker for the event's `job_id`. The worker SHALL ignore any `blog_url` that the event carries and SHALL use the `blog_url` of the job that it claims. The worker SHALL read and write the job, and store its extraction log, only by invoking the job service function named by the photo function's `JOB_SERVICE_FUNCTION_NAME` environment variable, and SHALL NOT read or write any object under `jobs/` itself.

The worker SHALL first claim the job, as the `photo-jobs` requirement "Each photo job runs its extraction at most once" describes, by invoking the job service synchronously with `{"op": "claim", "job_id": <job_id>, "claim_token": <new lowercase UUID version 4>, "request_id": <Lambda request id of the invocation>, "parser": "regular"}`. It SHALL decide from the outcome:

- The job service returns the job: the worker continues with that stored job.
- The code `not_found` or `not_processing`, `already_claimed`, or `expired`: the worker SHALL print exactly one log line with `helper.log_event`, whatever the value of `DEBUG_MODE`, as the JSON object `{"event": "extraction_skipped", "job_id": <job_id>, "reason": <reason>}`, where `reason` is `job_not_processing`, `already_claimed`, or `job_expired` respectively, and SHALL end without an error.
- Any other code of the job service's rules that the worker recognizes, such as `conflict`, `malformed`, or `bad_request`: the worker SHALL print the same line with `reason: "claim_refused"` and an `error_code` field holding the code, and SHALL end without an error.
- The code `unavailable`, or Lambda refuses the invocation because the job service has no concurrency left: the invocation SHALL end with an error, so that Lambda delivers the event again.
- Any other failure of the invocation, such as a function error, a timeout, a response that is not of the expected shape, or an error code that the worker does not recognize: the worker SHALL send the same request once more with the same claim token and SHALL decide from that second outcome by the rules above, except that a second failure of this kind SHALL end the invocation with an error.

When the worker does not get the job back, it SHALL NOT start an extraction or a browser and SHALL NOT send any other request to the job service.

The worker's finishing deadline SHALL be 20 seconds before the earlier of the end of the invocation, as given by the remaining time of the Lambda context, and the claimed job's `expires_at`. When the finishing deadline has already passed once the job is claimed, the worker SHALL NOT start an extraction; it SHALL print the `extraction_skipped` line with `reason: "finishing_deadline_passed"` and SHALL send `fail` with `timed_out: true`. Otherwise, after the URL check of the requirement "Python opens only Naver blog URLs", it SHALL extract the photos and publish the outcome. The job SHALL become `completed` when at least one image URL was extracted, `failed` when no image URL was extracted and the extraction reported errors, and `completed` when no image URL was extracted and no error was reported; in these three cases the published `result` SHALL be the extraction result (`total_images`, `successful_downloads`, `failure_downloads`, `image_urls`, `errors`, and `elapsed_time` rounded to two decimals). When the extraction raises an exception, the job SHALL become `failed` with `result: {"error": <exception message>}`.

The worker SHALL publish by invoking the job service asynchronously (`InvocationType: "Event"`) with `{"op": "complete", "job_id": <job_id>, "claim_token": <claim token>, "result": <result>}` for a completed job and `{"op": "fail", "job_id": <job_id>, "claim_token": <claim token>, "result": <result>}` for a failed job; the job service applies its rules for claimed results, so a result that arrives after the job's deadline does not make the job `completed`. When the JSON text of a `complete` or `fail` request is longer than 262144 bytes, the worker SHALL NOT send it; it SHALL instead send `fail` with the result `{"total_images": 0, "successful_downloads": 0, "failure_downloads": 0, "image_urls": [], "errors": [<message>], "elapsed_time": <the extraction's elapsed time>}`, where the message is `解析出來的照片資料太多，無法保存，請改用照片較少的文章。` in place of a `complete` request and `照片擷取失敗，請稍後再重新提交。` in place of a `fail` request, and SHALL print `{"event": "result_too_large", "job_id": <job_id>, "image_url_count": <number of image URLs in the replaced request>, "max_request_bytes": 262144}`. A request of exactly 262144 bytes SHALL be sent. Each `complete` or `fail` invocation SHALL be attempted at most twice, each attempt SHALL wait at most 1 second to connect and at most 1 second for Lambda's answer, and the invocation SHALL count as not accepted only when its last attempt fails. When Lambda does not accept a `complete` or `fail` invocation, the worker SHALL store its log as described below and then end the invocation with an error.

When the extraction has not returned by the finishing deadline, the worker SHALL send `fail` with `timed_out: true`, SHALL then stop the browser processes as the requirement "Extraction worker leaves no browser files or processes behind" describes for Lambda, and SHALL then store its collected log; an extraction result or exception that arrives after that SHALL NOT be sent. When that timeout handling has started, the worker SHALL wait up to 10 seconds for it to finish before the cleanup after the browser has closed and before storing its log, so no work of the timeout handling continues after the worker returns into a later invocation of the same execution environment.

Whenever the worker has claimed the job, it SHALL store its collected log, after any timeout handling that it waited for, by invoking the job service synchronously with `{"op": "save_extraction_log", "job_id": <job_id>, "claim_token": <claim token>, "logs": [...]}` in one attempt that waits at most 1 second to connect and at most 3 seconds for the job service's answer, so the log stored last holds the entries of that handling. When storing the log fails for any reason, the worker SHALL print `{"event": "extraction_log_not_saved", "job_id": <job_id>, "error_type": <class name of the error>}` with `helper.log_event`, SHALL NOT retry, and SHALL NOT end the invocation with an error because of it.

#### Scenario: Publish the extraction outcome

- **GIVEN** a stored `processing` job whose deadline is later than the end of the invocation
- **WHEN** the extraction worker runs for that job
- **THEN** the job service receives exactly one asynchronous `complete` or `fail` request with the worker's claim token and the listed result, and the stored job ends with the listed status

##### Example: extraction outcomes

| Extraction outcome | Request | Stored status | Result |
| ------------------ | ------- | ------------- | ------ |
| 2 image URLs, no errors | `complete` | `completed` | the extraction result listing both URLs |
| 0 image URLs, errors `["等待圖片元素超時"]` | `fail` | `failed` | the extraction result with that error |
| 0 image URLs, no errors | `complete` | `completed` | the extraction result with an empty `image_urls` |
| raises an exception with message `boom` | `fail` | `failed` | `{"error": "boom"}` |

#### Scenario: Run the extraction worker for either kind of worker event

- **GIVEN** a stored `processing` job whose `blog_url` is `https://blog.naver.com/user/1`
- **WHEN** the photo function receives the listed event
- **THEN** the extraction worker claims the job, the browser opens `https://blog.naver.com/user/1`, and the job leaves `processing`

##### Example: worker events

| Event | Sent by |
| --- | --- |
| `{"_async_worker": true, "_worker_type": "photos", "job_id": <job_id>}` | the job service's regular job submission |
| `{"_async_worker": true, "_worker_type": "photos", "job_id": <job_id>, "blog_url": "https://example.com/"}` | the photo function's submission before this change |
| `{"_async_worker": true, "job_id": <job_id>}` | an event without a worker type |

#### Scenario: Store the extraction log for every outcome

- **GIVEN** a stored `processing` job
- **WHEN** the extraction worker finishes with a completed result or with an exception
- **THEN** the job service receives `save_extraction_log` with the worker's claim token after the `complete` or `fail` request, and `jobs/{job_id}/{job_id}_logs.json` holds `{"job_id": <job_id>, "logs": [...]}` with at least one log entry

#### Scenario: Skip a job that the worker cannot claim

- **GIVEN** the listed stored job, a job log `{"job_id": <job_id>, "logs": ["earlier run"]}` stored by an earlier run, and the invocation has 120 seconds left
- **WHEN** the extraction worker runs for that job
- **THEN** no extraction starts, the job service receives only the `claim` request, the job log is unchanged, the stored job is the listed one, the invocation ends without an error, and standard output holds exactly one `extraction_skipped` line for the job with the listed fields

##### Example: jobs the worker skips

| Stored job | `claim` outcome | Stored job afterwards | Logged fields |
| ---------- | --------------- | --------------------- | ------------- |
| none | `not_found` | none | `reason: "job_not_processing"` |
| `completed` with 1 image URL | `not_processing` | unchanged | `reason: "job_not_processing"` |
| `failed` with the timeout result | `not_processing` | unchanged | `reason: "job_not_processing"` |
| `processing`, claimed by an earlier run with another claim token | `already_claimed` | unchanged | `reason: "already_claimed"` |
| `processing`, `expires_at` already reached | `expired` | `failed` with the timeout result, written by the job service | `reason: "job_expired"` |
| `processing` AI job with `parser: "ai"` | `conflict` | unchanged | `reason: "claim_refused"`, `error_code: "conflict"` |
| `processing` regular job | the code `bad_request` | unchanged | `reason: "claim_refused"`, `error_code: "bad_request"` |

#### Scenario: Leave the event to Lambda when the job service is busy

- **GIVEN** a stored `processing` job
- **WHEN** the extraction worker runs for that job and the job service answers the `claim` request in the listed way
- **THEN** the invocation ends with an error, no extraction starts, no `extraction_skipped` line is printed, and the stored job is unchanged

##### Example: busy job service

| `claim` outcome |
| --- |
| Lambda refuses the invocation because the job service has no concurrency left |
| the code `unavailable` |

#### Scenario: Claim again with the same token when the outcome is unknown

- **GIVEN** a stored `processing` job, and the job service stores the claim of the first `claim` request but the invocation reports a function error
- **WHEN** the extraction worker runs for that job
- **THEN** the worker sends a second `claim` request with the same claim token and request id, gets the job back, and extracts the photos exactly once

#### Scenario: Claim again when the code is not recognized

- **GIVEN** a stored `processing` job, and the first `claim` request is answered with `ok: false` and the code `teapot`
- **WHEN** the extraction worker runs for that job and the second `claim` request returns the job
- **THEN** the second `claim` request carries the same claim token and request id, no `extraction_skipped` line is printed for the first answer, and the worker extracts the photos exactly once

#### Scenario: Bound the time of each job service call

- **WHEN** the extraction worker invokes the job service with the listed operation
- **THEN** the invocation makes at most the listed number of attempts, and each attempt waits at most the listed time to connect and for the answer

##### Example: Call limits

| Operation | Attempts | Wait to connect | Wait for the answer |
| --- | --- | --- | --- |
| `complete` | 2 | 1 second | 1 second |
| `fail` | 2 | 1 second | 1 second |
| `save_extraction_log` | 1 | 1 second | 3 seconds |

#### Scenario: Fail a job whose finishing deadline passed during the claim

- **GIVEN** a stored `processing` job with `expires_at: 1300`, the current time 1281, and the invocation has 120 seconds left
- **WHEN** the extraction worker runs for that job
- **THEN** the worker claims the job, starts no extraction, prints one `extraction_skipped` line with `reason: "finishing_deadline_passed"`, sends `fail` with `timed_out: true`, and stores its log

#### Scenario: Mark the job failed before Lambda stops the extraction

- **GIVEN** a stored `processing` job whose `expires_at` is 300 seconds away, an invocation with 120 seconds left, and an extraction that does not return
- **WHEN** the extraction worker runs for that job
- **THEN** 100 seconds after the worker starts, the job service receives `fail` with `timed_out: true`, the browser processes are stopped after that request is sent, and only then does the job service receive `save_extraction_log`; when the extraction later returns 2 image URLs no `complete` request is sent

#### Scenario: Finish before the job deadline when it comes first

- **GIVEN** a stored `processing` job whose `expires_at` is 60 seconds away, an invocation with 120 seconds left, and an extraction that does not return
- **WHEN** the extraction worker runs for that job
- **THEN** 40 seconds after the worker starts, the job service receives `fail` with `timed_out: true`

#### Scenario: Wait for the timeout handling before returning

- **GIVEN** a stored `processing` job, an invocation with 20.2 seconds left, an extraction that returns 2 image URLs right after the timeout handling sends `fail`, and a timeout handling that is still stopping browser processes when the extraction returns
- **WHEN** the extraction worker runs for that job
- **THEN** the worker does not return while the timeout handling is still running; once the handling finishes, the worker returns, no `complete` request is sent, and the log stored last holds the timeout handling's entry for that job

#### Scenario: Replace a request that is too large

- **GIVEN** a stored `processing` job and an extraction whose outcome makes the listed request the listed number of bytes long
- **WHEN** the extraction worker publishes the outcome
- **THEN** the job service receives the listed request

##### Example: request size

| Outcome | JSON text of the request | Request the job service receives |
| --- | --- | --- |
| completed | 262144 bytes | that `complete` request |
| completed | 262145 bytes | `fail` with `errors: ["解析出來的照片資料太多，無法保存，請改用照片較少的文章。"]`, and one `result_too_large` line is printed |
| failed | 262145 bytes | `fail` with `errors: ["照片擷取失敗，請稍後再重新提交。"]`, and one `result_too_large` line is printed |

#### Scenario: Keep the outcome when the log cannot be stored

- **GIVEN** a stored `processing` job and an extraction that returns 2 image URLs
- **WHEN** the extraction worker runs for that job and Lambda refuses the `save_extraction_log` invocation because the job service has no concurrency left
- **THEN** the job service has received the `complete` request, standard output holds one `extraction_log_not_saved` line with `error_type: "ServiceThrottledError"`, and the invocation ends without an error

#### Scenario: End with an error when the result cannot be sent

- **GIVEN** a stored `processing` job and an extraction that returns 2 image URLs
- **WHEN** Lambda does not accept the asynchronous `complete` invocation
- **THEN** the worker still sends `save_extraction_log`, and then the invocation ends with an error


<!-- @trace
source: 06-retire-photo-function-routes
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
  - apps/backend/src/packager/api.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/router.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/job_responses.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/package_responses.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/routes/photos.py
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
  - apps/backend/tests/test_photo_submission_forward.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_routes.py
  - apps/backend/tests/test_workers.py
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: The job status route reports the stored regular job

`GET /api/jobs/{job_id}`, which the job service answers as the `backend-job-service` requirement "The job service answers the job status route" describes, SHALL return the stored state of a job that has no `parser: "ai"` marker. It SHALL NOT write to S3, except to mark an expired regular job `failed` as the requirement "Regular jobs end at their deadline" describes; the response SHALL then report the job after that write. A `processing` job whose `expires_at` is an integer that has not passed SHALL return HTTP 200 with `job_id` and `status`, and without a `result` key while the stored result is `null`. A `processing` job whose `expires_at` is missing, is not an integer, or is a boolean SHALL return HTTP 500 with `{"error": "任務資料格式錯誤，無法查詢狀態。"}` and no other field, and SHALL NOT be written, as the requirement "Regular jobs end at their deadline" describes. A `completed` job SHALL return HTTP 200 with `job_id`, `status`, and the stored `result`. A `failed` job SHALL return HTTP 500 with `job_id`, `status`, and the stored `result`. When 3 conditional write attempts in a row fail and the job read after the last attempt is still expired, the route SHALL return HTTP 503 with `{"error": "任務狀態更新發生競爭，請稍後重試。"}`. A request whose `pathParameters.job_id` is missing, is not a string, or is an empty string SHALL return HTTP 400 with `{"error": "缺少 job_id 參數"}`, and a `job_id` whose document S3 reports as missing (`NoSuchKey`) SHALL return HTTP 404 with `{"error": "任務不存在"}`. Any other S3 error while reading the job, such as `AccessDenied`, SHALL NOT be reported as an unknown job; it SHALL end the job service invocation as a function error.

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

#### Scenario: Report a processing regular job without an integer deadline

- **GIVEN** the stored `processing` job listed below
- **WHEN** a client sends `GET /api/jobs/{job_id}` for that job
- **THEN** the response is HTTP 500 with `{"error": "任務資料格式錯誤，無法查詢狀態。"}`, and nothing is written to S3

##### Example: Processing jobs without an integer deadline

| Stored job |
| --- |
| `processing`, `parser: "regular"`, `created_at: 1000`, no `expires_at` |
| `processing`, `parser: "regular"`, `expires_at` is the string `"1300"` |
| `processing`, `parser: "regular"`, `expires_at: true` |
| `processing`, no `parser` field, `created_at: 1000`, no `expires_at` |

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

The extraction worker SHALL start the browser with a dedicated temporary directory named `naver-extraction` under the system temporary directory, by setting `TMPDIR` to that directory while the Playwright driver starts and restoring the previous value afterwards. While the Playwright driver starts, the worker SHALL also set the soft limit of the core file size (`RLIMIT_CORE`) to 0, keeping the hard limit, and SHALL restore the previous soft limit afterwards, so the driver and the browser processes it starts write no core dump file when they crash; a failure to set or restore that limit SHALL be written to the collected log and SHALL NOT stop the extraction. The worker SHALL delete that directory before it starts the browser and again after the browser has closed. The worker SHALL close the browser on every path out of the extraction, including an extraction that finds no image element in time, finds no image, or raises an exception. When the worker runs inside Lambda, which it SHALL detect by the `AWS_LAMBDA_FUNCTION_NAME` environment variable being set to a non-empty value, it SHALL also stop, before starting the browser and after the browser has closed, every process whose command line refers to the Playwright browser directory named by `PLAYWRIGHT_BROWSERS_PATH` or to the Playwright driver directory, using `PLAYWRIGHT_BROWSERS_PATH` only when it is an absolute path other than `/`; outside Lambda it SHALL NOT stop any process. Lambda runs one invocation at a time in an execution environment, so every such process found at the start of an extraction was left by an earlier invocation. Inside Lambda each cleanup SHALL also delete every regular file directly under the system temporary directory whose name starts with `core.`, without following symbolic links and without deleting directories; outside Lambda it SHALL NOT delete those files.

After each cleanup the worker SHALL print exactly one log line with `helper.log_event`, whatever the value of `DEBUG_MODE`. The line SHALL be a single JSON object with these fields:

- `event`: the string `extraction_resources`.
- `phase`: `start` for the cleanup before the browser starts, `end` for the cleanup after the browser has closed.
- `job_id`: the job ID of the worker event.
- `removed_bytes`: the total size in bytes of the files that the cleanup deleted, counting the files under the dedicated directory and, inside Lambda, the `core.` files; `0` when it deleted nothing.
- `stopped_processes`: the number of processes that the cleanup stopped, `0` outside Lambda.
- `tmp_used_bytes` and `tmp_free_bytes`: the used and free bytes of the file system that holds the system temporary directory, measured after the cleanup.
- `largest_tmp_entries`: up to 5 entries directly under the system temporary directory, measured after the cleanup, each as `{"name": <entry name>, "bytes": <total size>}`, largest first.

A failure while deleting, stopping, or measuring SHALL be written to the collected log and SHALL NOT change the job outcome; a field that cannot be measured SHALL be `null`.

#### Scenario: Close the browser on every path out of the extraction

- **GIVEN** a Playwright stand-in whose page behaves as listed
- **WHEN** the extraction runs
- **THEN** the browser is closed exactly once and the dedicated directory does not exist afterwards

##### Example: extraction paths

| Page behavior | Extraction result |
| ------------- | ----------------- |
| two image elements with URLs | 2 image URLs |
| no image element within the wait | error `等待圖片元素超時` |
| the image wait raises an error whose message contains `closed` | error starting with `瀏覽器/頁面被關閉` |
| image wait succeeds but no image element is found | error `未找到任何圖片` |
| `page.goto` raises an error with message `net::ERR_FAILED` | error `net::ERR_FAILED` |

#### Scenario: Start the browser without core dumps

- **GIVEN** a Playwright stand-in whose page has two image elements with URLs, and the soft limit of the core file size is 1048576 bytes
- **WHEN** the extraction runs
- **THEN** the soft limit is 0 when the driver starts, the hard limit is unchanged, and the soft limit is 1048576 again after the extraction

#### Scenario: Remove core dumps only inside Lambda

- **GIVEN** the dedicated directory does not exist, and the system temporary directory holds an 8192-byte file `core.chrome-headless.17`, a directory `core.cache` holding a 100-byte file, and a 700-byte file `notes.log`
- **WHEN** the extraction worker starts an extraction in the listed environment
- **THEN** only the listed entries remain directly under the system temporary directory, apart from the dedicated directory, and the `start` line reports the listed `removed_bytes`

##### Example: core dump cleanup by environment

| Environment | Entries left | `removed_bytes` |
| ----------- | ------------ | --------------- |
| inside Lambda | `core.cache`, `notes.log` | 8192 |
| outside Lambda | `core.chrome-headless.17`, `core.cache`, `notes.log` | 0 |

#### Scenario: Remove files and processes left by an earlier extraction

- **GIVEN** the worker runs inside Lambda, the dedicated directory holds 4096 bytes left by an earlier invocation, and one leftover browser process is running
- **WHEN** the extraction worker starts an extraction
- **THEN** the directory is deleted and the process is stopped before the browser starts, and the `start` line reports `removed_bytes: 4096` and `stopped_processes: 1`

#### Scenario: Stop no process outside Lambda

- **GIVEN** `AWS_LAMBDA_FUNCTION_NAME` is not set and a process whose command line refers to the Playwright browser directory is running
- **WHEN** the extraction worker runs an extraction
- **THEN** the process is not stopped, and both resource lines report `stopped_processes: 0`

#### Scenario: Report resources at the start and end of an extraction

- **GIVEN** a stored `processing` regular job whose deadline is later than the end of the invocation
- **WHEN** the extraction worker runs for that job
- **THEN** standard output holds exactly two `extraction_resources` lines for the job, the first with `phase: "start"` and the second with `phase: "end"`, each with every listed field

<!-- @trace
source: expire-and-clean-regular-extraction
updated: 2026-12-13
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
-->

---
### Requirement: Python opens only Naver blog URLs

Python SHALL decide whether a `blog_url` can be opened with one function, `blog_url.normalize_blog_url`, shared by the extraction submission and the extraction worker. The function SHALL implement the article URL check and the normalized URL of the `photo-jobs` requirement "Photo jobs accept only single Naver blog article URLs", SHALL return the normalized URL for an accepted value and `None` for any other value, and SHALL NOT raise for any input, including a value that is not a string and a string with a lone surrogate, both of which it SHALL reject.

This requirement SHALL govern the URL that the extraction worker asks the browser to open first: the worker SHALL open the normalized URL that `normalize_blog_url` returns for the `blog_url` of the job it claimed, SHALL NOT use any `blog_url` carried by the worker event, and SHALL NOT rewrite the URL in any other way before opening it. Redirects, refreshes and navigations that the opened page performs afterwards SHALL be outside this requirement.

When the extraction worker of the requirement "Extraction worker publishes the job result" has claimed a job whose finishing deadline has not passed, and the claimed job's `blog_url` fails the check, the worker SHALL NOT start a browser or an extraction; it SHALL print exactly one log line with `helper.log_event`, whatever the value of `DEBUG_MODE`, as the JSON object `{"event": "extraction_rejected", "job_id": <job_id>, "reason": "blog_url_not_allowed"}`, SHALL send `fail` with `result: {"error": "請貼上單篇 Naver 部落格文章的網址。"}`, and SHALL store its collected log, both as that requirement describes. When the worker does not get the job back from `claim`, or the finishing deadline has passed once the job is claimed, the worker SHALL handle the job as that requirement describes, whatever the `blog_url`.

#### Scenario: Refuse a stored blog URL that is not a single Naver blog article

- **GIVEN** a stored `processing` job whose deadline is later than the end of the invocation and whose `blog_url` is listed
- **WHEN** the extraction worker runs for an event with that `job_id`
- **THEN** no browser and no extraction start, the job is `failed` with `result: {"error": "請貼上單篇 Naver 部落格文章的網址。"}`, `jobs/{job_id}/{job_id}_logs.json` is stored, and standard output holds exactly one `extraction_rejected` line with that `job_id` and `reason: "blog_url_not_allowed"`

##### Example: blog URLs the worker refuses

| Stored `blog_url` | Why |
| --- | --- |
| `https://example.com/` | not a Naver blog host |
| `https://blog.naver.com/user` | blog home page, stored by a submission accepted before change `01-share-job-submission-rules` |

#### Scenario: Open the desktop article page for any accepted spelling

- **GIVEN** a stored `processing` job whose deadline is later than the end of the invocation and whose `blog_url` is listed
- **WHEN** the extraction worker runs for an event with that `job_id`
- **THEN** the browser is asked to open the listed URL first

##### Example: URLs the browser opens

| Stored `blog_url` | URL the browser opens |
| --- | --- |
| `https://blog.naver.com/user/1` | `https://blog.naver.com/user/1` |
| `https://m.blog.naver.com/user/1` | `https://blog.naver.com/user/1` |
| `HTTPS://M.BLOG.NAVER.COM/user/1` | `https://blog.naver.com/user/1` |
| `https://m.blog.naver.com/PostView.naver?blogId=user&logNo=1` | `https://blog.naver.com/user/1` |

#### Scenario: Skip a settled job before checking its blog URL

- **GIVEN** a stored `completed` job whose `blog_url` is `https://example.com/`
- **WHEN** the extraction worker runs for an event with that `job_id`
- **THEN** no extraction starts, the job document is unchanged, standard output holds exactly one `extraction_skipped` line with `reason: "job_not_processing"`, and no `extraction_rejected` line is printed

#### Scenario: Check a blog URL without raising

- **WHEN** `normalize_blog_url` receives a listed value
- **THEN** it returns the listed result and raises no exception

##### Example: check results

| Input | Result |
| ----- | ------ |
| `"https://blog.naver.com/user/1"` | `"https://blog.naver.com/user/1"` |
| `" https://m.blog.naver.com/user/1 "` | `"https://blog.naver.com/user/1"` |
| `"https://blog.naver.com:/user/1"` (a colon with no port number) | `None` |
| `"https://blog.naver.com:abc/user/1"` | `None` |
| `"https://[blog.naver.com/user/1"` | `None` |
| `"https://blog.naver.com/user/1?q=\ud800"` (a lone surrogate) | `None` |
| `None` | `None` |
| `["https://blog.naver.com/user/1"]` | `None` |
| `b"https://blog.naver.com/user/1"` | `None` |

<!-- @trace
source: 03-move-extraction-worker-to-job-service
updated: 2026-12-18
code:
  - .github/workflows/web-ci.yml
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/http.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/blog_url.py
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/routes/photos.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - apps/web/CLAUDE.md
  - contracts/job/README.md
  - contracts/job/blog_urls.json
  - infra/README.md
  - infra/photo-resources.yaml
tests:
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_blog_url.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_packaging_flow.py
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

The Python photo function (`app.lambda_handler`) SHALL serve no API route. At the start of every invocation it SHALL empty the collected log and then record exactly one summary of the event with `helper.debug_print`, as the `backend-api-routes` requirement "Debug output does not record request contents" describes; it SHALL then hand an event that is a JSON object carrying the key `_async_worker` to `workers.dispatch`, whatever the value of that key, including `false` and `null`. `workers.dispatch` runs only the `photos` worker as the requirement "Extraction worker publishes the job result" describes and ignores every other worker type with a `worker_event_ignored` line. Every other event, including an HTTP API event, an event that is not a JSON object, and a JSON object whose `requestContext` is not an object, SHALL be ignored: the function SHALL print exactly one line with `helper.log_event`, whatever the value of `DEBUG_MODE`, as the JSON object `{"event": "event_ignored", "reason": "not_a_worker_event"}`, SHALL return `None`, and SHALL NOT raise, read or write any S3 object, or invoke any function. The line SHALL NOT contain any part of the event. The photo function entry and every module it imports, directly or indirectly, SHALL NOT import `router`, any module under `routes`, `request_body`, `response_builder`, `storage`, `jobs.service`, `jobs.repository`, or any module under `packager`.

#### Scenario: Ignore events that are not worker events

- **WHEN** the photo function receives the listed event
- **THEN** it returns `None` without raising, prints one `event_ignored` line with `reason: "not_a_worker_event"`, and makes no S3 call and no function invocation
- **AND** its collected log holds exactly two entries: the summary of the event first, then the `event_ignored` entry

##### Example: ignored events

| Event | Notes |
| --- | --- |
| an HTTP API event for `POST /api/photos` with the body `{"blog_url": "https://blog.naver.com/user/1"}` | the route now goes to the job service |
| an HTTP API event for `OPTIONS /api/photos` | preflight requests are answered by API Gateway |
| the string `"requestContext http"` | not a JSON object; reading a route from it used to raise `AttributeError` |
| `{"requestContext": "http"}` | `requestContext` is not an object; reading a route from it used to raise `TypeError` |
| `{}` | no `_async_worker` |

#### Scenario: Keep running the extraction worker

- **GIVEN** a regular job `00000000-0000-4000-8000-000000000061` created by the job service and still `processing`
- **WHEN** the photo function receives the listed event
- **THEN** the worker claims the job through the job service and publishes its result, and no `event_ignored` line is printed

##### Example: worker events whatever the marker value

| Event | Notes |
| --- | --- |
| `{"_async_worker": true, "_worker_type": "photos", "job_id": "00000000-0000-4000-8000-000000000061"}` | the event the job service dispatches |
| `{"_async_worker": false, "_worker_type": "photos", "job_id": "00000000-0000-4000-8000-000000000061"}` | only the presence of the key counts, not its value |

#### Scenario: Check the imports of the photo function entry

- **WHEN** the architecture boundary tests read the import chain starting at the photo function entry
- **THEN** the chain contains no `router`, no module under `routes`, no `request_body`, no `response_builder`, no `storage`, no `jobs.service`, no `jobs.repository`, and no module under `packager`

<!-- @trace
source: stream-package-zip-and-ci-followups
updated: 2026-12-20
code:
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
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