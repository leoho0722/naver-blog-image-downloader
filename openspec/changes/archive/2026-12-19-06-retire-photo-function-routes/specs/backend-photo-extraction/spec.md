## ADDED Requirements

### Requirement: The photo function runs only the extraction worker

The Python photo function (`app.lambda_handler`) SHALL serve no API route. At the start of every invocation it SHALL empty the collected log and then record exactly one summary of the event with `helper.debug_print`, as the `backend-api-routes` requirement "Debug output does not record request contents" describes; it SHALL then hand an event that is a JSON object carrying `_async_worker` to `workers.dispatch`, which runs only the `photos` worker as the requirement "Extraction worker publishes the job result" describes and ignores every other worker type with a `worker_event_ignored` line. Every other event, including an HTTP API event, an event that is not a JSON object, and a JSON object whose `requestContext` is not an object, SHALL be ignored: the function SHALL print exactly one line with `helper.log_event`, whatever the value of `DEBUG_MODE`, as the JSON object `{"event": "event_ignored", "reason": "not_a_worker_event"}`, SHALL return `None`, and SHALL NOT raise, read or write any S3 object, or invoke any function. The line SHALL NOT contain any part of the event. The photo function entry and every module it imports, directly or indirectly, SHALL NOT import `router`, any module under `routes`, `request_body`, `response_builder`, `storage`, `jobs.service`, `jobs.repository`, or any module under `packager`.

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
- **WHEN** the photo function receives `{"_async_worker": true, "_worker_type": "photos", "job_id": "00000000-0000-4000-8000-000000000061"}`
- **THEN** the worker claims the job through the job service and publishes its result, and no `event_ignored` line is printed

#### Scenario: Check the imports of the photo function entry

- **WHEN** the architecture boundary tests read the import chain starting at the photo function entry
- **THEN** the chain contains no `router`, no module under `routes`, no `request_body`, no `response_builder`, no `storage`, no `jobs.service`, no `jobs.repository`, and no module under `packager`

## MODIFIED Requirements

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

## REMOVED Requirements

### Requirement: The photo function forwards regular job submissions to the job service

**Reason**: Since `05-point-photo-route-at-job-service`, API Gateway sends `POST /api/photos` to the job service directly, so the photo function receives no request to forward.

**Migration**: None for clients: `POST /api/photos` keeps the responses of the `backend-job-service` requirement "The job service accepts regular job submissions". An HTTP API event that still reaches the photo function, for example through a direct invocation, is ignored as the requirement "The photo function runs only the extraction worker" describes.
