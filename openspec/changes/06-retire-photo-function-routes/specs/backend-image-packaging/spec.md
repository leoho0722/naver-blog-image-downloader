## ADDED Requirements

### Requirement: The packaging service serves only package routes and package workers

Each environment SHALL run the packaging rules in a packaging service function separate from the photo function and the job service function. The packaging service entry (`packager_app.lambda_handler`) SHALL hand an HTTP API event, meaning an object whose `requestContext` is an object holding an `http` object, to the package routes as the requirement "The packaging service answers the package routes" describes, and SHALL hand an object carrying `_async_worker` to `workers.dispatch`, which runs only the `package` worker and ignores every other worker type with a `worker_event_ignored` line. Every other event, including an object with an `op` field, an event that is not a JSON object, and an object whose `requestContext` is not an object, SHALL be ignored: the entry SHALL print exactly one line with `helper.log_event`, whatever the value of `DEBUG_MODE`, as the JSON object `{"event": "event_ignored", "reason": "unsupported_event"}`, SHALL return `None`, and SHALL NOT raise, read or write any S3 object, or invoke any function. The package routes SHALL call the package rules in the same process, without a request and response envelope between the route module and the rules.

#### Scenario: Ignore events the packaging service does not serve

- **WHEN** the packaging service receives the listed event
- **THEN** it returns `None` without raising, prints one `event_ignored` line with `reason: "unsupported_event"`, and makes no S3 call and no function invocation

##### Example: ignored events

| Event | Notes |
| --- | --- |
| `{"op": "request_package", "job_id": "j1", "indices": [0]}` | the internal request the photo function used to send |
| `{"op": "get_package", "package_id": "p1"}` | the internal request the photo function used to send |
| the string `"requestContext http"` | not a JSON object |
| `{"requestContext": "http"}` | `requestContext` is not an object |

## MODIFIED Requirements

### Requirement: Packaging service loads no extraction code

The packaging service entry and every module it imports, directly or indirectly, SHALL NOT import the photo extraction package or Playwright, and the only modules of the route package it SHALL import are the package itself (`routes`) and the package route module (`routes.packages`). The photo function entry and every module it imports SHALL NOT import any module of the packaging package (`packager`), including the package worker, the package submission rules, and the packaging service client.

#### Scenario: Check the imports of both entries

- **WHEN** the architecture boundary tests read the import chains starting at the packaging service entry and at the photo function entry
- **THEN** the packaging service chain contains no extraction module and no `playwright` import, the only modules under `routes` in that chain are `routes` and `routes.packages`, and the photo function chain contains no module under `packager`

### Requirement: The packaging service reads jobs only through the job service

The packaging service SHALL obtain the job for the package request and for the package worker only by invoking the job service function named by its `JOB_SERVICE_FUNCTION_NAME` environment variable with `{"op": "get_packageable", "job_id": <job_id>}`, exactly once per decision, with `InvocationType: "RequestResponse"`, with the AWS SDK's own retries turned off, with a read timeout of 15 seconds, shorter than the 30-second integration timeout of the API, so that a slow job service invocation ends the packaging service invocation before the client receives a gateway timeout, and SHALL NOT retry. It SHALL treat the job service's `not_found`, `not_ready` (with the returned `status` and `is_ai`), and `malformed` exactly as it treated the same outcomes when it read the job itself, so that the requirements "Package requests accept job_id and optional indices", "Package worker reports why a job cannot be packaged", and "Packaging settles an expired regular job before checking it" keep their responses and stored results; the settling write that the last requirement describes SHALL be performed by the job service. When the job service invocation is refused for lack of concurrency, the package worker SHALL mark the package `failed` with `打包服務忙碌中，請稍後再試。`, SHALL NOT download any image, and SHALL still store its package log. When `JOB_SERVICE_FUNCTION_NAME` is missing or empty, the invocation fails in any other way or reports a function error, or the response is not a JSON object of the expected shape or carries an error code other than `not_found`, `not_ready`, and `malformed`, the package request SHALL end the invocation as a function error, and the package worker SHALL mark the package `failed` without downloading any image. The packaging service entry and every module it imports, directly or indirectly, SHALL NOT import `jobs.service` or `jobs.repository`.

#### Scenario: Package a job through the job service

- **GIVEN** a stored completed regular job with 2 image URLs
- **WHEN** a client sends `POST /api/packages` with `{"job_id": <job_id>, "indices": [0]}` and the package worker runs
- **THEN** the job service received exactly two synchronous `get_packageable` requests for that job, one during the package request and one during the package worker, and the package becomes `completed` with `file_count` 1

#### Scenario: Handle a busy job service

- **GIVEN** a stored completed regular job with 2 image URLs, and the job service invocation listed below is refused for lack of concurrency
- **WHEN** the listed step runs
- **THEN** the listed outcome holds

##### Example: Busy job service outcomes

| Step whose job service invocation is refused | Outcome |
| --- | --- |
| a client sends `POST /api/packages` with `{"job_id": <job_id>}` | HTTP 503 with `{"error": "打包服務忙碌中，請稍後再試。"}`, and no package document or package worker invocation exists |
| the package worker runs for a stored `processing` package of that job | the package becomes `failed` with `打包服務忙碌中，請稍後再試。`, no image is downloaded, and `packages/{package_id}/{package_id}_logs.json` holds the worker log |

#### Scenario: Fail without retry when the job service call fails

- **GIVEN** a stored completed regular job, and the job service invocation of the package request ends as listed
- **WHEN** a client sends `POST /api/packages` with `{"job_id": <job_id>}`
- **THEN** the packaging service makes exactly one job service invocation attempt, no package document exists, and the packaging service invocation ends with a function error

##### Example: Failed job service calls

| Job service invocation result |
| --- |
| `FunctionError: "Unhandled"` |
| payload that is not a JSON object |
| `ok: false` with code `bad_request` |
| `ok: true` without a `job` object |

#### Scenario: Check the imports of the packaging service entry for job storage

- **WHEN** the architecture boundary tests read the import chain starting at the packaging service entry
- **THEN** the chain contains no `jobs.service` and no `jobs.repository`

### Requirement: The packaging service keeps collected log entries only for the current invocation

The packaging service function (`packager_app.lambda_handler`) SHALL empty the collected log, the module-level list that `helper.get_logs()` returns, at the start of every invocation, before it handles the event, whatever the event is: an HTTP API event for `POST /api/packages`, `GET /api/packages/{package_id}`, or any other route, an `_async_worker` event, or an event that it ignores as the requirement "The packaging service serves only package routes and package workers" describes. When an invocation returns or raises, the collected log SHALL hold only entries recorded during that invocation. `helper.debug_print`, `helper.log_entry`, and `helper.log_event` SHALL keep adding and printing entries exactly as before. The package worker SHALL still empty the collected log when it starts, so the package log stored at `packages/{package_id}/{package_id}_logs.json` SHALL hold only entries recorded after the worker started and no entry recorded during an earlier invocation.

#### Scenario: Do not carry entries across invocations

- **GIVEN** a stored completed job A with at least one image, and no package `unknown-package`
- **WHEN** the packaging service handles the listed earlier invocation and then `GET /api/packages/unknown-package`, in the same process
- **THEN** `helper.get_logs()` contains no entry that mentions job A's `job_id` or the `package_id` created earlier
- **AND** `helper.get_logs()` contains no entry whose `event` is `worker_event_ignored` or `event_ignored`

##### Example: earlier invocations

| Earlier invocation | What it records |
| --- | --- |
| `{"op": "get_package", "package_id": "p-of-job-A"}` | an `event_ignored` entry |
| `{"_async_worker": true, "_worker_type": "photos", "job_id": <job A>}` | a `worker_event_ignored` entry carrying `job_id` |
| `POST /api/packages` with `{"job_id": <job A>, "indices": [0]}` that creates package P | a message naming P before the package worker is dispatched |

#### Scenario: Store only the worker's own entries in the package log

- **GIVEN** a stored completed job A with at least one image
- **WHEN** the packaging service handles `POST /api/packages` with `{"job_id": <job A>, "indices": [0]}`, creating package P, then the ignored event `{"_async_worker": true, "_worker_type": "photos", "job_id": "other-job"}`, and then runs the package worker for P
- **THEN** `packages/{P}/{P}_logs.json` holds `{"package_id": <P>, "logs": [...]}` with at least one entry
- **AND** no entry in that log mentions `other-job`, and none has `event` equal to `worker_event_ignored`

### Requirement: The packaging service answers the package routes

The API routes `POST /api/packages` and `GET /api/packages/{package_id}` SHALL be served by the packaging service function.

When the packaging service receives an HTTP API event whose `routeKey` is `POST /api/packages`, it SHALL first apply the request body check of the `backend-api-routes` requirement "API routes reject malformed request bodies" and SHALL return HTTP 400 with `{"error": "請求內容格式錯誤，請檢查輸入後再試一次。"}` for a body that fails it. For a body that passes, when `job_id` is missing, is not a string, or is an empty string, it SHALL return HTTP 400 with `{"error": "缺少 job_id 參數"}`. Otherwise it SHALL answer with the request's `job_id`, and its `indices` when the request has one, as the requirements "Package requests accept job_id and optional indices", "Package cache reuses existing ZIP for same job and indices", "Packaging settles an expired regular job before checking it", and "The packaging service reads jobs only through the job service" describe. Fields of the body other than `job_id` and `indices` SHALL be ignored. The route module SHALL call the package rules in the same process and SHALL turn their outcomes into the responses listed below; no other function or request envelope SHALL sit between the route and the rules.

When the packaging service receives an HTTP API event whose `routeKey` is `GET /api/packages/{package_id}`, it SHALL take the package identifier from `pathParameters.package_id` and SHALL NOT read the request body. When the identifier is missing, is not a string, or is an empty string, it SHALL return HTTP 400 with `{"error": "缺少 package_id 參數"}`. Otherwise it SHALL answer as the requirement "Package status route returns current state" describes.

A request that these routes reject with HTTP 400 because its body fails the request body check or its identifier is missing, not a string, or empty SHALL NOT read or write any S3 object and SHALL NOT invoke any Lambda function. When the packaging service receives an HTTP API event whose `routeKey` is any other value, it SHALL return HTTP 404 with `{"error": "未知的路徑: <path>"}`, where `<path>` is the request path without the stage prefix, and SHALL record a log entry whose `event` is `http_route_unknown` and that carries the `route_key`, without reading or writing any S3 object. Every response to `GET /api/packages/{package_id}`, including the error responses, SHALL carry the header `Cache-Control: no-store`, and adding that header SHALL NOT change the headers of any other response of the same process; responses to `POST /api/packages` SHALL NOT carry it. Any other error, such as a failed S3 read, SHALL end the invocation as a function error instead of returning an HTTP response.

#### Scenario: Answer the package routes

- **GIVEN** the stored state listed below
- **WHEN** a client sends the listed request to the packaging service
- **THEN** the response has the listed status code and JSON body

##### Example: Package route responses

| Stored state | Request to the packaging service | Status code | Body |
| --- | --- | --- | --- |
| completed job with 2 images, no reusable package for indices `[0]` | `POST /api/packages` with `{"job_id": <job>, "indices": [0]}` | 202 | `package_id`, `status: "processing"` |
| completed job, completed package reusable for indices `[0]` | `POST /api/packages` with `{"job_id": <job>, "indices": [0]}` | 200 | `package_id`, `status: "completed"`, `download_url`, `file_count`, `file_size` |
| completed job | `POST /api/packages` with `{"job_id": <job>, "indices": "0"}` | 400 | `{"error": "照片選擇格式錯誤，請重新選擇照片後再試一次。"}` |
| no job with that `job_id` | `POST /api/packages` with `{"job_id": "missing-job"}` | 404 | `{"error": "任務不存在"}` |
| `processing` AI job | `POST /api/packages` with `{"job_id": <job>}` | 409 | `{"error": "AI 解析尚未完成，請稍後再試。"}` |
| AI job whose `expires_at` cannot be parsed | `POST /api/packages` with `{"job_id": <job>}` | 500 | `{"error": "AI 任務資料格式錯誤，無法打包。"}` |
| package in `processing` | `GET /api/packages/{package_id}` | 200 | `package_id`, `status: "processing"` |
| completed package | `GET /api/packages/{package_id}` | 200 | `package_id`, `status: "completed"`, `download_url`, `file_count`, `file_size` |
| failed package whose result error is `部分圖片下載失敗` | `GET /api/packages/{package_id}` | 500 | `package_id`, `status: "failed"`, `error: "部分圖片下載失敗"` |
| no package `unknown-package` | `GET /api/packages/unknown-package` | 404 | `{"error": "打包任務不存在"}` |

#### Scenario: Report a busy job service through the package route

- **GIVEN** a stored completed job, and the job service refuses the invocation because it has no concurrency left
- **WHEN** a client sends `POST /api/packages` with that `job_id`
- **THEN** the packaging service returns HTTP 503 with `{"error": "打包服務忙碌中，請稍後再試。"}`, creates no package, and starts no package worker

#### Scenario: Reject a malformed package request

- **WHEN** a client sends the listed request
- **THEN** the packaging service returns the listed HTTP 400 response, reads or writes no S3 object, and invokes no Lambda function

##### Example: Rejected package requests

| Request | Body of the HTTP 400 response |
| --- | --- |
| `POST /api/packages` with the body `{"job_id": "a", "indices": [NaN]}` | `{"error": "請求內容格式錯誤，請檢查輸入後再試一次。"}` |
| `POST /api/packages` with the body `[1, 2]` | `{"error": "請求內容格式錯誤，請檢查輸入後再試一次。"}` |
| `POST /api/packages` with the body `{"indices": [0]}` | `{"error": "缺少 job_id 參數"}` |
| `POST /api/packages` with the body `{"job_id": 123}` | `{"error": "缺少 job_id 參數"}` |
| `GET /api/packages/{package_id}` with `pathParameters` `{"package_id": ""}` | `{"error": "缺少 package_id 參數"}` |

#### Scenario: Mark package status responses as not cacheable

- **WHEN** the packaging service answers `GET /api/packages/{package_id}` with any status code, and then answers `POST /api/packages`, in the same process
- **THEN** the first response carries `Cache-Control: no-store` and the second response has no `Cache-Control` header

#### Scenario: End the invocation when storage fails

- **GIVEN** reading the stored package `p1` fails with an S3 `AccessDenied` error
- **WHEN** the packaging service handles `GET /api/packages/p1`
- **THEN** the invocation ends as a function error instead of returning an HTTP response

#### Scenario: Answer an unknown route with 404

- **WHEN** the packaging service receives an HTTP API event with `routeKey` `GET /api/jobs/{job_id}` and `rawPath` `/api/jobs/j1`
- **THEN** it returns HTTP 404 with `{"error": "未知的路徑: /api/jobs/j1"}` and reads or writes no S3 object
- **AND** `helper.get_logs()` holds an entry whose `event` is `http_route_unknown` and whose `route_key` is `GET /api/jobs/{job_id}`

## REMOVED Requirements

### Requirement: Packaging service answers internal requests

**Reason**: The photo function was the only caller of the internal `request_package` and `get_package` requests, and it stopped calling the packaging service in `04-forward-photo-submissions-to-job-service`. The package routes call the package rules in the same process.

**Migration**: Clients use `POST /api/packages` and `GET /api/packages/{package_id}`, whose responses the requirements "Package requests accept job_id and optional indices", "Package status route returns current state", and "The packaging service answers the package routes" describe. An internal request that still reaches the packaging service is ignored as the requirement "The packaging service serves only package routes and package workers" describes.
