# backend-photo-extraction Specification

## Purpose

Python's regular photo extraction behind `POST /api/photos`: it accepts a Naver Blog URL, extracts the photo URLs in a background worker, and reports the stored job state. It also fixes where regular job documents and extraction logs are stored, which the packaging flow and operators rely on.

## Requirements

### Requirement: Python accepts regular extraction jobs asynchronously

The rules in this requirement SHALL apply only to a request whose body passes the request body check of the `backend-api-routes` requirement "The photo function rejects malformed request bodies"; a request whose body fails that check SHALL receive that requirement's HTTP 400 instead, including a request whose `action` would otherwise be unknown. The `/api/photos` endpoint SHALL treat a request without `action`, or with `action: "download"`, as an extraction submission. A submission whose `blog_url` is absent, `null`, or the empty string `""` SHALL return HTTP 400 with `{"error": "缺少 blog_url 參數"}` and SHALL NOT write to S3 or invoke a worker. Any other `blog_url` SHALL pass `blog_url.normalize_blog_url`, the Python check of the `photo-jobs` requirement "Photo jobs accept only single Naver blog article URLs"; a submission whose `blog_url` fails that check, including a value that is not a string, a string that holds only whitespace, and a Naver blog URL that does not point to a single article, SHALL return HTTP 400 with `{"error": "請貼上單篇 Naver 部落格文章的網址。"}`, SHALL NOT echo any part of the submitted value, and SHALL NOT write to S3 or invoke a worker. When `blog_url` passes the check, Python SHALL store a new job at `jobs/{job_id}/{job_id}_results.json` with `job_id`, `status: "processing"`, the normalized URL that the check returns as `blog_url`, `result: null`, `created_at` in UTC Unix seconds, and `expires_at` equal to `created_at` plus 300, and SHALL store it before invoking the worker. Python SHALL then invoke its own function at the invoked function ARN with `InvocationType: "Event"` and the payload `{"_async_worker": true, "_worker_type": "photos", "job_id": <job_id>, "blog_url": <the stored blog_url>}`, and SHALL return HTTP 202 with `job_id` and `status: "processing"`. A request with an `action` outside `download`, `status`, `package`, and `package_status` SHALL return HTTP 400 with `{"error": "未知的 action: <action>"}`.

#### Scenario: Submit a blog URL

- **GIVEN** an empty photo bucket
- **WHEN** a client posts `{"blog_url": "https://blog.naver.com/user/1"}` to `/api/photos`
- **THEN** the response is HTTP 202 with a new `job_id` and `status: "processing"`, the job document at `jobs/{job_id}/{job_id}_results.json` has `status: "processing"`, `result: null`, and `expires_at` equal to its `created_at` plus 300, the document is written before the invocation, and the function is invoked once with `InvocationType: "Event"` and the `photos` worker payload for that job

#### Scenario: Reject a submission without a blog URL

- **GIVEN** an empty photo bucket
- **WHEN** a client posts `{"action": "download"}` to `/api/photos`
- **THEN** the response is HTTP 400 with `{"error": "缺少 blog_url 參數"}`, nothing is written to S3, and no worker is invoked

#### Scenario: Reject a submission whose blog URL is not a single Naver blog article

- **GIVEN** an empty photo bucket
- **WHEN** a client posts `{"action": "download", "blog_url": <value>}` to `/api/photos` with a listed value
- **THEN** the response is HTTP 400 with `{"error": "請貼上單篇 Naver 部落格文章的網址。"}`, nothing is written to S3, and no worker is invoked

##### Example: rejected blog URL values

| `blog_url` value | Why it fails the check |
| ---------------- | ---------------------- |
| `"https://example.com/"` | host is not a Naver blog host |
| `"http://blog.naver.com/user/1"` | scheme is not `https` |
| `"https://blog.naver.com.evil.example/user/1"` | host only starts with a Naver blog host |
| `"https://evil.example/?u=https://blog.naver.com/user/1"` | the Naver blog URL is only in the query |
| `"https://user@blog.naver.com/user/1"` | user information |
| `"https://evil.example\\@blog.naver.com/user/1"` (the JSON escape for one backslash) | user information and a backslash; Chromium reads the backslash as a path separator and would open `evil.example` |
| `"https://blog.naver.com:443/user/1"` | port number |
| `"https://blog.naver.com:/user/1"` | empty port |
| `"https://blog.naver.com./user/1"` | host ends with a dot |
| `"https://bl\tog.naver.com/user/1"` (a tab inside the host) | control character |
| `"https:blog.naver.com/user/1"` | no network location |
| `"https://blog.naver.com/user"` | blog home page, not an article |
| `"https://blog.naver.com/user/1?q="` followed by 2017 `a` characters | 2049 UTF-8 bytes, longer than 2048 |
| `"   "` | only whitespace |
| `123` | not a string |

#### Scenario: Accept the spellings of a Naver blog article

- **GIVEN** an empty photo bucket
- **WHEN** a client posts `{"action": "download", "blog_url": <value>}` to `/api/photos` with a listed value
- **THEN** the response is HTTP 202, and both the stored job's `blog_url` and the worker payload's `blog_url` equal the listed stored value

##### Example: accepted blog URL values

| `blog_url` value | Stored `blog_url` |
| ---------------- | ----------------- |
| `"https://m.blog.naver.com/user/1"` | `https://blog.naver.com/user/1` |
| `"HTTPS://BLOG.NAVER.COM/user/1"` | `https://blog.naver.com/user/1` |
| `"  https://blog.naver.com/user/1\n"` | `https://blog.naver.com/user/1` |
| `"https://blog.naver.com/PostView.naver?blogId=user&logNo=1"` | `https://blog.naver.com/user/1` |
| `"https://blog.naver.com/user/1?q="` followed by 2016 `a` characters | `https://blog.naver.com/user/1` (the input is 2048 UTF-8 bytes) |

#### Scenario: Reject an unknown action

- **GIVEN** any stored jobs
- **WHEN** a client posts `{"action": "zip"}` to `/api/photos`
- **THEN** the response is HTTP 400 with `{"error": "未知的 action: zip"}`


<!-- @trace
source: 01-share-job-submission-rules
updated: 2026-12-17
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
  - apps/backend/src/app.py
  - apps/backend/src/blog_url.py
  - apps/backend/src/extraction/browser_cleanup.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/routes/photos.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - apps/web/CLAUDE.md
  - contracts/job/README.md
  - contracts/job/blog_urls.json
  - infra/README.md
tests:
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_blog_url.py
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_workers.py
  - apps/web/src/__tests__/lib/services/url-validator.test.ts
-->

---
### Requirement: Extraction worker publishes the job result

When the photo function, the Python function that serves `POST /api/photos`, receives an event with `_async_worker` and `_worker_type: "photos"`, or with `_async_worker` and no `_worker_type`, Python SHALL first read the stored job. The worker's finishing deadline SHALL be 20 seconds before the earlier of the end of the invocation, as given by the remaining time of the Lambda context, and the job's deadline as defined in the requirement "Regular jobs end at their deadline". When the job document does not exist, its status is not `processing`, or its finishing deadline has already passed, the worker SHALL NOT start an extraction and SHALL NOT write any object to S3, neither the job document nor the extraction log, so the log stored by an earlier run of the job is kept; it SHALL instead print exactly one log line with `helper.log_event`, whatever the value of `DEBUG_MODE`, as the JSON object `{"event": "extraction_skipped", "job_id": <job_id>, "reason": <reason>}`, where `reason` is `job_not_processing` when the job document does not exist or its status is not `processing`, and `finishing_deadline_passed` when its finishing deadline has passed. Otherwise Python SHALL extract the photos of the event's `blog_url` and update the stored job. The job SHALL become `completed` when at least one image URL was extracted, `failed` when no image URL was extracted and the extraction reported errors, and `completed` when no image URL was extracted and no error was reported; in these three cases the stored `result` SHALL be the extraction result (`total_images`, `successful_downloads`, `failure_downloads`, `image_urls`, `errors`, and `elapsed_time` rounded to two decimals). When the extraction raises an exception, the job SHALL become `failed` with `result: {"error": <exception message>}`. When the extraction has not returned by the finishing deadline, the worker SHALL mark the job `failed` with the timeout result of the requirement "Regular jobs end at their deadline", SHALL store its collected log, and SHALL stop the browser processes as the requirement "Extraction worker leaves no browser files or processes behind" describes for Lambda; an extraction result or exception that arrives after that SHALL NOT write the job document. When that timeout handling has started, the worker SHALL wait up to 10 seconds for it to finish before the cleanup after the browser has closed and before storing its log, so no work of the timeout handling continues after the worker returns into a later invocation of the same execution environment. Each update SHALL set `updated_at` and SHALL keep the other stored fields. When the job document no longer exists at the time of an update, the worker SHALL NOT create it. Whenever the worker has started an extraction, it SHALL store its collected log as `{"job_id": <job_id>, "logs": [...]}` at `jobs/{job_id}/{job_id}_logs.json`, after any timeout handling that it waited for, so the log stored last holds the entries of that handling.

#### Scenario: Publish the extraction outcome

- **GIVEN** a stored `processing` job whose deadline is later than the end of the invocation
- **WHEN** the extraction worker runs for that job
- **THEN** the stored status and result follow the extraction outcome

##### Example: extraction outcomes

| Extraction outcome | Stored status | Stored result |
| ------------------ | ------------- | ------------- |
| 2 image URLs, no errors | `completed` | the extraction result listing both URLs |
| 0 image URLs, errors `["等待圖片元素超時"]` | `failed` | the extraction result with that error |
| 0 image URLs, no errors | `completed` | the extraction result with an empty `image_urls` |
| raises an exception with message `boom` | `failed` | `{"error": "boom"}` |

#### Scenario: Run the extraction worker for an event without a worker type

- **GIVEN** a stored `processing` job
- **WHEN** the photo function receives `{"_async_worker": true, "job_id": <job_id>, "blog_url": <blog_url>}`
- **THEN** the extraction worker runs and the job leaves `processing`

#### Scenario: Store the extraction log for every outcome

- **GIVEN** a stored `processing` job
- **WHEN** the extraction worker finishes with a completed result or with an exception
- **THEN** `jobs/{job_id}/{job_id}_logs.json` holds `{"job_id": <job_id>, "logs": [...]}` with at least one log entry

#### Scenario: Skip a job that no longer exists

- **GIVEN** no job document for `gone-job`
- **WHEN** the extraction worker runs for `gone-job`
- **THEN** no extraction starts, no object is written under `jobs/gone-job/`, and standard output holds exactly one `extraction_skipped` line with `job_id: "gone-job"` and `reason: "job_not_processing"`

#### Scenario: Skip a job that a retry finds already settled or expired

- **GIVEN** a stored regular job in the listed state, a job log `{"job_id": <job_id>, "logs": ["earlier run"]}` stored by an earlier run, and the invocation has 120 seconds left
- **WHEN** the extraction worker runs for that job
- **THEN** no extraction starts, the job document and the job log are unchanged, and standard output holds exactly one `extraction_skipped` line for the job with the listed reason

##### Example: jobs the worker skips

| Stored job | Current time | Reason |
| ---------- | ------------ | ------ |
| `completed` with 1 image URL | any | `job_not_processing` |
| `failed` with the timeout result | any | `job_not_processing` |
| `processing`, `expires_at: 1300` | 1281 | `finishing_deadline_passed` |
| `processing`, `expires_at: 1300` | 1400 | `finishing_deadline_passed` |

#### Scenario: Mark the job failed before Lambda stops the extraction

- **GIVEN** a stored `processing` job whose `expires_at` is 300 seconds away, an invocation with 120 seconds left, and an extraction that does not return
- **WHEN** the extraction worker runs for that job
- **THEN** 100 seconds after the worker starts, the job is `failed` with the timeout result and the job log is stored, and when the extraction later returns 2 image URLs the job stays `failed`

#### Scenario: Finish before the job deadline when it comes first

- **GIVEN** a stored `processing` job whose `expires_at` is 60 seconds away, an invocation with 120 seconds left, and an extraction that does not return
- **WHEN** the extraction worker runs for that job
- **THEN** 40 seconds after the worker starts, the job is `failed` with the timeout result

#### Scenario: Wait for the timeout handling before returning

- **GIVEN** a stored `processing` job, an invocation with 20.2 seconds left, an extraction that returns 2 image URLs right after the timeout handling marks the job `failed`, and a timeout handling that is still stopping browser processes when the extraction returns
- **WHEN** the extraction worker runs for that job
- **THEN** the worker does not return while the timeout handling is still running; once the handling finishes, the worker returns, the job stays `failed`, and the job log stored last holds the timeout handling's entry for that job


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
### Requirement: Status query reports the stored regular job

`action: "status"` SHALL return the stored state of a job that has no `parser: "ai"` marker. It SHALL NOT write to S3, except to mark an expired regular job `failed` as the requirement "Regular jobs end at their deadline" describes; the response SHALL then report the job after that write. A `processing` job SHALL return HTTP 200 with `job_id` and `status`, and without a `result` key while the stored result is `null`. A `completed` job SHALL return HTTP 200 with `job_id`, `status`, and the stored `result`. A `failed` job SHALL return HTTP 500 with `job_id`, `status`, and the stored `result`. When 3 conditional write attempts in a row fail and the job read after the last attempt is still expired, the status query SHALL return HTTP 503 with `{"error": "任務狀態更新發生競爭，請稍後重試。"}`. A request without `job_id` SHALL return HTTP 400 with `{"error": "缺少 job_id 參數"}`, and a `job_id` whose document S3 reports as missing (`NoSuchKey`) SHALL return HTTP 404 with `{"error": "任務不存在"}`. Any other S3 error while reading the job, such as `AccessDenied`, SHALL NOT be reported as an unknown job; it SHALL escape the handler as an unhandled function error.

#### Scenario: Query a stored regular job

- **GIVEN** a stored regular job in the listed state whose deadline has not passed
- **WHEN** a client posts `{"action": "status", "job_id": <job_id>}`
- **THEN** the response matches the listed status code and body, and nothing is written to S3

##### Example: stored states

| Stored status | Stored result | HTTP status | Response body |
| ------------- | ------------- | ----------- | ------------- |
| `processing` | `null` | 200 | `job_id`, `status: "processing"` |
| `completed` | 1 image URL | 200 | `job_id`, `status: "completed"`, `result` |
| `failed` | `{"error": "boom"}` | 500 | `job_id`, `status: "failed"`, `result` |

#### Scenario: Report an expired regular job as failed

- **GIVEN** a stored `processing` regular job whose deadline has passed
- **WHEN** a client posts `{"action": "status", "job_id": <job_id>}`
- **THEN** the stored job becomes `failed` with the timeout result, and the response is HTTP 500 with `job_id`, `status: "failed"`, and that result

#### Scenario: Ask the client to retry when settlement keeps conflicting

- **GIVEN** a stored expired `processing` regular job, and another writer changes the job document before each of 3 conditional writes while leaving it expired `processing`
- **WHEN** a client posts `{"action": "status", "job_id": <job_id>}`
- **THEN** the response is HTTP 503 with `{"error": "任務狀態更新發生競爭，請稍後重試。"}`

#### Scenario: Reject a status query without a job ID

- **GIVEN** any stored jobs
- **WHEN** a client posts `{"action": "status"}`
- **THEN** the response is HTTP 400 with `{"error": "缺少 job_id 參數"}`

#### Scenario: Report an unknown job

- **GIVEN** no job stored for `missing-job` and S3 answers `NoSuchKey` for its document
- **WHEN** a client posts `{"action": "status", "job_id": "missing-job"}`
- **THEN** the response is HTTP 404 with `{"error": "任務不存在"}`

#### Scenario: Propagate an S3 error other than a missing job

- **GIVEN** S3 answers `AccessDenied` when the job document of `locked-job` is read
- **WHEN** a client posts `{"action": "status", "job_id": "locked-job"}`
- **THEN** the handler raises that S3 error instead of returning a response, and nothing is written to S3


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
### Requirement: Regular jobs end at their deadline

A regular job is a job document without the `parser: "ai"` marker. The deadline of a regular job SHALL be its `expires_at` when `expires_at` is an integer and not a boolean; otherwise `created_at` plus 300 seconds when `created_at` is an integer or a float and not a boolean; a regular job with neither has no deadline. A regular job is expired when its stored status is `processing` and the current UTC Unix time in seconds is at or after its deadline. When the status query or the packaging service reads an expired regular job, Python SHALL mark it `failed` with a conditional write that succeeds only when the job document is unchanged since that read, and SHALL then continue with the failed job. The failed job SHALL keep its other stored fields, SHALL set `updated_at` to the current time, and SHALL store the timeout result `{"total_images": 0, "successful_downloads": 0, "failure_downloads": 0, "image_urls": [], "errors": ["照片擷取逾時，請重新提交文章。"], "elapsed_time": <max(0, now - created_at) in seconds>}`, using the current time in place of a `created_at` that is missing or not a number. When the conditional write fails because the job changed, Python SHALL read the job again and decide again from the stored state, up to 3 write attempts in total. A regular job that is not expired SHALL NOT be written by the status query or the packaging service.

#### Scenario: Settle an expired regular job on read

- **GIVEN** a stored regular job in the listed state, and the current time listed
- **WHEN** a client posts `{"action": "status", "job_id": <job_id>}`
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

- **GIVEN** an expired `processing` regular job, and the extraction worker stores `completed` with 1 image URL after the status query reads the job and before its conditional write
- **WHEN** the status query tries to mark the job `failed`
- **THEN** the conditional write fails, the status query reads the job again, the stored job stays `completed`, and the response is HTTP 200 with `status: "completed"`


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

This requirement SHALL govern the URL that the extraction worker asks the browser to open first: the worker SHALL open the normalized URL that `normalize_blog_url` returns for the event's `blog_url`, and SHALL NOT rewrite the URL in any other way before opening it. Redirects, refreshes and navigations that the opened page performs afterwards SHALL be outside this requirement.

When the extraction worker of the requirement "Extraction worker publishes the job result" finds a stored `processing` job whose finishing deadline has not passed, and the event's `blog_url` fails the check, the worker SHALL NOT start a browser or an extraction; it SHALL mark the job `failed` with `result: {"error": "請貼上單篇 Naver 部落格文章的網址。"}`, SHALL print exactly one log line with `helper.log_event`, whatever the value of `DEBUG_MODE`, as the JSON object `{"event": "extraction_rejected", "job_id": <job_id>, "reason": "blog_url_not_allowed"}`, and SHALL store its collected log at `jobs/{job_id}/{job_id}_logs.json`. The update SHALL follow the update rules of the requirement "Extraction worker publishes the job result". When the job does not exist, is not `processing`, or its finishing deadline has passed, the worker SHALL skip the job as that requirement describes, whatever the `blog_url`.

#### Scenario: Refuse a worker event whose blog URL is not a single Naver blog article

- **GIVEN** a stored `processing` job whose deadline is later than the end of the invocation
- **WHEN** the extraction worker runs for an event with that `job_id` and a listed `blog_url`
- **THEN** no browser and no extraction start, the job is `failed` with `result: {"error": "請貼上單篇 Naver 部落格文章的網址。"}`, `jobs/{job_id}/{job_id}_logs.json` is stored, and standard output holds exactly one `extraction_rejected` line with that `job_id` and `reason: "blog_url_not_allowed"`

##### Example: blog URLs the worker refuses

| `blog_url` | Why |
| --- | --- |
| `https://example.com/` | not a Naver blog host |
| `https://blog.naver.com/user` | blog home page, stored by a submission accepted before this change |

#### Scenario: Open the desktop article page for any accepted spelling

- **GIVEN** a stored `processing` job whose deadline is later than the end of the invocation
- **WHEN** the extraction worker runs for an event with that `job_id` and a listed `blog_url`
- **THEN** the browser is asked to open the listed URL first

##### Example: URLs the browser opens

| Event `blog_url` | URL the browser opens |
| --- | --- |
| `https://blog.naver.com/user/1` | `https://blog.naver.com/user/1` |
| `https://m.blog.naver.com/user/1` | `https://blog.naver.com/user/1` |
| `HTTPS://M.BLOG.NAVER.COM/user/1` | `https://blog.naver.com/user/1` |
| `https://m.blog.naver.com/PostView.naver?blogId=user&logNo=1` | `https://blog.naver.com/user/1` |

#### Scenario: Skip a settled job before checking its blog URL

- **GIVEN** a stored `completed` job
- **WHEN** the extraction worker runs for an event with that `job_id` and `blog_url` `https://example.com/`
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
source: 01-share-job-submission-rules
updated: 2026-12-17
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
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/routes/photos.py
  - apps/backend/uv.lock
  - apps/web/CLAUDE.md
  - contracts/job/README.md
  - contracts/job/blog_urls.json
  - infra/README.md
tests:
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_blog_url.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/web/src/__tests__/lib/services/url-validator.test.ts
-->