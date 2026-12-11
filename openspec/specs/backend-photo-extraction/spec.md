# backend-photo-extraction Specification

## Purpose

Python's regular photo extraction behind `POST /api/photos`: it accepts a Naver Blog URL, extracts the photo URLs in a background worker, and reports the stored job state. It also fixes where regular job documents and extraction logs are stored, which the packaging flow and operators rely on.

## Requirements

### Requirement: Python accepts regular extraction jobs asynchronously

The rules in this requirement SHALL apply only to a request whose body passes the request body check of the `backend-api-routes` requirement "The photo function rejects malformed request bodies"; a request whose body fails that check SHALL receive that requirement's HTTP 400 instead, including a request whose `action` would otherwise be unknown. The `/api/photos` endpoint SHALL treat a request without `action`, or with `action: "download"`, as an extraction submission. When `blog_url` is present, Python SHALL store a new job at `jobs/{job_id}/{job_id}_results.json` with `job_id`, `status: "processing"`, the `blog_url`, `result: null`, and `created_at` in UTC Unix seconds, and SHALL store it before invoking the worker. Python SHALL then invoke its own function at the invoked function ARN with `InvocationType: "Event"` and the payload `{"_async_worker": true, "_worker_type": "photos", "job_id": <job_id>, "blog_url": <blog_url>}`, and SHALL return HTTP 202 with `job_id` and `status: "processing"`. A submission without `blog_url` SHALL return HTTP 400 with `{"error": "缺少 blog_url 參數"}` and SHALL NOT write to S3 or invoke a worker. A request with an `action` outside `download`, `status`, `package`, and `package_status` SHALL return HTTP 400 with `{"error": "未知的 action: <action>"}`.

#### Scenario: Submit a blog URL

- **GIVEN** an empty photo bucket
- **WHEN** a client posts `{"blog_url": "https://blog.naver.com/user/1"}` to `/api/photos`
- **THEN** the response is HTTP 202 with a new `job_id` and `status: "processing"`, the job document at `jobs/{job_id}/{job_id}_results.json` has `status: "processing"` and `result: null`, the document is written before the invocation, and the function is invoked once with `InvocationType: "Event"` and the `photos` worker payload for that job

#### Scenario: Reject a submission without a blog URL

- **GIVEN** an empty photo bucket
- **WHEN** a client posts `{"action": "download"}` to `/api/photos`
- **THEN** the response is HTTP 400 with `{"error": "缺少 blog_url 參數"}`, nothing is written to S3, and no worker is invoked

#### Scenario: Reject an unknown action

- **GIVEN** any stored jobs
- **WHEN** a client posts `{"action": "zip"}` to `/api/photos`
- **THEN** the response is HTTP 400 with `{"error": "未知的 action: zip"}`


<!-- @trace
source: reject-malformed-request-body
updated: 2026-12-11
code:
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/router.py
  - apps/backend/uv.lock
tests:
  - apps/backend/tests/test_malformed_request_body.py
-->

---
### Requirement: Extraction worker publishes the job result

When the photo function, the Python function that serves `POST /api/photos`, receives an event with `_async_worker` and `_worker_type: "photos"`, or with `_async_worker` and no `_worker_type`, Python SHALL extract the photos of the event's `blog_url` and update the stored job. The job SHALL become `completed` when at least one image URL was extracted, `failed` when no image URL was extracted and the extraction reported errors, and `completed` when no image URL was extracted and no error was reported; in these three cases the stored `result` SHALL be the extraction result (`total_images`, `successful_downloads`, `failure_downloads`, `image_urls`, `errors`, and `elapsed_time` rounded to two decimals). When the extraction raises an exception, the job SHALL become `failed` with `result: {"error": <exception message>}`. Each update SHALL set `updated_at` and SHALL keep the other stored fields. When the job document no longer exists, the worker SHALL NOT create it. In every case the worker SHALL store its collected log as `{"job_id": <job_id>, "logs": [...]}` at `jobs/{job_id}/{job_id}_logs.json`.

#### Scenario: Publish the extraction outcome

- **GIVEN** a stored `processing` job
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

#### Scenario: Skip the update for a job that no longer exists

- **GIVEN** no job document for `gone-job`
- **WHEN** the extraction worker runs for `gone-job` and extracts 1 image URL
- **THEN** no object exists at `jobs/gone-job/gone-job_results.json`, and `jobs/gone-job/gone-job_logs.json` holds the worker log


<!-- @trace
source: split-packaging-service
updated: 2026-12-11
code:
  - apps/backend-go/README.md
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/packager/api.py
  - apps/backend/src/packager/client.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/routes/photos.py
  - apps/backend/src/storage/s3.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - infra/README.md
  - infra/account-bootstrap.yaml
  - infra/photo-resources.yaml
tests:
  - apps/backend-go/infra_contract_test.go
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_package_forwarding.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_workers.py
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/shared/helpers_test.go
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: Status query reports the stored regular job

`action: "status"` SHALL return the stored state of a job that has no `parser: "ai"` marker without writing to S3. A `processing` job SHALL return HTTP 200 with `job_id` and `status`, and without a `result` key while the stored result is `null`. A `completed` job SHALL return HTTP 200 with `job_id`, `status`, and the stored `result`. A `failed` job SHALL return HTTP 500 with `job_id`, `status`, and the stored `result`. A request without `job_id` SHALL return HTTP 400 with `{"error": "缺少 job_id 參數"}`, and a `job_id` whose document S3 reports as missing (`NoSuchKey`) SHALL return HTTP 404 with `{"error": "任務不存在"}`. Any other S3 error while reading the job, such as `AccessDenied`, SHALL NOT be reported as an unknown job; it SHALL escape the handler as an unhandled function error.

#### Scenario: Query a stored regular job

- **GIVEN** a stored regular job in the listed state
- **WHEN** a client posts `{"action": "status", "job_id": <job_id>}`
- **THEN** the response matches the listed status code and body, and nothing is written to S3

##### Example: stored states

| Stored status | Stored result | HTTP status | Response body |
| ------------- | ------------- | ----------- | ------------- |
| `processing` | `null` | 200 | `job_id`, `status: "processing"` |
| `completed` | 1 image URL | 200 | `job_id`, `status: "completed"`, `result` |
| `failed` | `{"error": "boom"}` | 500 | `job_id`, `status: "failed"`, `result` |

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
source: 01-cover-python-backend-flows
updated: 2026-12-09
tests:
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_routes.py
-->