## MODIFIED Requirements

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
