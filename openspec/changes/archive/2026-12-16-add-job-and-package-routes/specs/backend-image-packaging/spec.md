## ADDED Requirements

### Requirement: The packaging service answers the package routes

The API routes `POST /api/packages` and `GET /api/packages/{package_id}` SHALL be served by the packaging service function.

When the packaging service receives an HTTP API event whose `routeKey` is `POST /api/packages`, it SHALL first apply the request body check of the `backend-api-routes` requirement "The photo function rejects malformed request bodies" and SHALL return that requirement's HTTP 400 for a body that fails it. For a body that passes, when `job_id` is missing, is not a string, or is an empty string, it SHALL return HTTP 400 with `{"error": "缺少 job_id 參數"}`. Otherwise, given the same stored jobs and packages, it SHALL answer with the same HTTP status code and JSON body that the photo function returns for `POST /api/photos` with `{"action": "package", "job_id": <job_id>}` plus the request's `indices` when the request has one, and SHALL have the same effects: the same package created or reused, and a package worker started exactly when that action starts one. Fields of the body other than `job_id` and `indices` SHALL be ignored.

When the packaging service receives an HTTP API event whose `routeKey` is `GET /api/packages/{package_id}`, it SHALL take the package identifier from `pathParameters.package_id` and SHALL NOT read the request body. When the identifier is missing, is not a string, or is an empty string, it SHALL return HTTP 400 with `{"error": "缺少 package_id 參數"}`. Otherwise, given the same stored packages, it SHALL answer with the same HTTP status code and JSON body that the photo function returns for `POST /api/photos` with `{"action": "package_status", "package_id": <package_id>}`.

A request that these routes reject with HTTP 400 because its body fails the request body check or its identifier is missing, not a string, or empty SHALL NOT read or write any S3 object and SHALL NOT invoke any Lambda function. When the packaging service receives an HTTP API event whose `routeKey` is any other value, it SHALL return HTTP 404 with `{"error": "未知的路徑: <path>"}`, where `<path>` is the request path without the stage prefix, and SHALL record a log entry whose `event` is `http_route_unknown` and that carries the `route_key`, without reading or writing any S3 object. Every response to `GET /api/packages/{package_id}`, including the error responses, SHALL carry the header `Cache-Control: no-store`, and adding that header SHALL NOT change the headers of any other response of the same process; responses to `POST /api/packages` SHALL NOT carry it. Any other error, such as a failed S3 read, SHALL end the invocation as a function error instead of returning an HTTP response.

#### Scenario: Answer the package routes like the package actions

- **GIVEN** the stored state listed below
- **WHEN** a client sends the listed request to the packaging service, and the equivalent `POST /api/photos` action to the photo function
- **THEN** both responses have the listed status code and the same JSON body

##### Example: Package route responses

| Stored state | Request to the packaging service | Equivalent action | Status code | Body |
| --- | --- | --- | --- | --- |
| completed job with 2 images, no reusable package for indices `[0]` | `POST /api/packages` with `{"job_id": <job>, "indices": [0]}` | `package` | 202 | `package_id`, `status: "processing"` |
| completed job, completed package reusable for indices `[0]` | `POST /api/packages` with `{"job_id": <job>, "indices": [0]}` | `package` | 200 | `package_id`, `status: "completed"`, `download_url`, `file_count`, `file_size` |
| completed job | `POST /api/packages` with `{"job_id": <job>, "indices": "0"}` | `package` | 400 | `{"error": <the invalid indices message>}` |
| no job with that `job_id` | `POST /api/packages` with `{"job_id": "missing-job"}` | `package` | 404 | `{"error": "任務不存在"}` |
| `processing` AI job | `POST /api/packages` with `{"job_id": <job>}` | `package` | 409 | `{"error": "AI 解析尚未完成，請稍後再試。"}` |
| package in `processing` | `GET /api/packages/{package_id}` | `package_status` | 200 | `package_id`, `status: "processing"` |
| completed package | `GET /api/packages/{package_id}` | `package_status` | 200 | `package_id`, `status: "completed"`, `download_url`, `file_count`, `file_size` |
| failed package whose result error is `部分圖片下載失敗` | `GET /api/packages/{package_id}` | `package_status` | 500 | `package_id`, `status: "failed"`, `error: "部分圖片下載失敗"` |
| no package `unknown-package` | `GET /api/packages/unknown-package` | `package_status` | 404 | the not-found message of the packaging service |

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

## MODIFIED Requirements

### Requirement: Packaging service answers internal requests

Each environment SHALL run the packaging rules in a packaging service function separate from the photo function that serves `POST /api/photos`. The packaging service SHALL accept a synchronous Lambda invocation whose event is a JSON object with an `op` field and SHALL return a JSON object. For `{"op": "request_package", "job_id": <non-empty string>, "indices": <any JSON value, optional>}` it SHALL apply the package submission rules to that job and those indices. For `{"op": "get_package", "package_id": <non-empty string>}` it SHALL apply the package status rules to that package. A successful `request_package` SHALL return `{"ok": true, "cached": <boolean>, "package": <package>}`, and a successful `get_package` SHALL return `{"ok": true, "package": <package>}`, where `<package>` holds exactly `package_id`, `status`, `download_url`, `file_count`, `file_size`, and `error`; `download_url` and `error` SHALL be `null` when they do not apply, and `file_count` and `file_size` SHALL be `0` unless the package is `completed`. A rule failure SHALL return `{"ok": false, "error": {"code": <code>, "message": <message>, "retryable": false}}` with the code and message listed below; the code `invalid` SHALL be used only for `indices` that are present and are not an array of integers. When the job service invocation that `request_package` makes is refused because the job service has no concurrency left, `request_package` SHALL return `{"ok": false, "error": {"code": "unavailable", "message": "打包服務忙碌中，請稍後再試。", "retryable": true}}` without looking up the cache, creating a package, or starting a package worker; `unavailable` is the only code whose `retryable` is `true`. An HTTP API event, meaning an object whose `requestContext` is an object holding an `http` object, SHALL be answered as the requirement "The packaging service answers the package routes" describes and SHALL NOT be treated as an internal request. Any other event that is not an object, has no `op` or an unknown `op`, or lacks the identifier its `op` needs as a non-empty string SHALL return the code `bad_request` with the message `無法辨識的打包服務請求` without reading or writing any S3 object. Any other error SHALL end the invocation as a function error.

#### Scenario: Return a package from the packaging service

- **GIVEN** a stored completed job
- **WHEN** the packaging service receives `request_package` for that job, then `get_package` for the returned `package_id`
- **THEN** both return `ok: true` with a package object holding the six fields

##### Example: Package request outcomes

| Stored state | Operation | Result |
| --- | --- | --- |
| completed job, no reusable package for indices `[0]` | `request_package` with `[0]` | `cached: false`, `package.status: "processing"`, `download_url` and `error` are `null`, `file_count` and `file_size` are `0` |
| completed job, completed package reusable for indices `[0]` | `request_package` with `[0]` | `cached: true`, `package.status: "completed"` with a fresh `download_url`, `file_count`, and `file_size` |
| failed package whose result error is `部分圖片下載失敗` | `get_package` | `package.status: "failed"`, `package.error: "部分圖片下載失敗"` |

#### Scenario: Report a rule failure as an error code

- **GIVEN** the stored state listed below
- **WHEN** the packaging service receives the listed operation
- **THEN** it returns `ok: false` with the listed code and message, `retryable: false`, and creates no package

##### Example: Error codes

| Stored state | Operation | `code` | `message` |
| --- | --- | --- | --- |
| completed job | `request_package` with `indices: "0"` | `invalid` | `照片選擇格式錯誤，請重新選擇照片後再試一次。` |
| no job `missing` | `request_package` for `missing` | `not_found` | `任務不存在` |
| `processing` regular job | `request_package` | `not_ready` | `照片擷取尚未完成，請稍後再試。` |
| `failed` AI job | `request_package` | `not_ready` | `AI 解析已失敗，無法打包，請重新提交文章。` |
| AI job whose `expires_at` cannot be parsed | `request_package` | `malformed` | `AI 任務資料格式錯誤，無法打包。` |
| no package `gone` | `get_package` for `gone` | `not_found` | `打包任務不存在` |

#### Scenario: Reject an unrecognized request

- **GIVEN** any stored jobs and packages
- **WHEN** the packaging service receives one of the events listed below
- **THEN** it returns `ok: false` with code `bad_request` and message `無法辨識的打包服務請求`, and reads or writes no S3 object

##### Example: Unrecognized requests

| Event |
| --- |
| `{}` |
| `"request_package"` |
| `{"op": "delete_package", "package_id": "p1"}` |
| `{"op": "request_package"}` |
| `{"op": "request_package", "job_id": ""}` |
| `{"op": "get_package", "package_id": 42}` |

#### Scenario: Report a busy job service as a retryable error

- **GIVEN** a stored completed job, and the job service invocation of the next `request_package` is refused for lack of concurrency
- **WHEN** the packaging service receives `request_package` for that job
- **THEN** it returns `ok: false` with code `unavailable`, message `打包服務忙碌中，請稍後再試。`, and `retryable: true`, and no package document, cache index, or package worker invocation exists

### Requirement: The packaging service keeps collected log entries only for the current invocation

The packaging service function (`packager_app.lambda_handler`) SHALL empty the collected log, the module-level list that `helper.get_logs()` returns, at the start of every invocation, before it handles the event, whatever the event is: an internal request (`request_package`, `get_package`, or a request it answers with `bad_request`), an HTTP API event for `POST /api/packages`, `GET /api/packages/{package_id}`, or any other route, or an `_async_worker` event. When an invocation returns or raises, the collected log SHALL hold only entries recorded during that invocation. `helper.debug_print`, `helper.log_entry`, and `helper.log_event` SHALL keep adding and printing entries exactly as before. The package worker SHALL still empty the collected log when it starts, so the package log stored at `packages/{package_id}/{package_id}_logs.json` SHALL hold only entries recorded after the worker started and no entry recorded during an earlier invocation.

#### Scenario: Do not carry entries across invocations

- **GIVEN** a stored completed job A with at least one image, and no package `unknown-package`
- **WHEN** the packaging service handles the listed earlier invocation and then `{"op": "get_package", "package_id": "unknown-package"}`, in the same process
- **THEN** `helper.get_logs()` contains no entry that mentions job A's `job_id` or the `package_id` created earlier
- **AND** `helper.get_logs()` contains no entry whose `event` is `worker_event_ignored`

##### Example: earlier invocations

| Earlier invocation | What it records today |
| --- | --- |
| `{"op": "request_package", "job_id": <job A>, "indices": [0]}` that creates package P | a message naming P before the package worker is dispatched |
| `{"_async_worker": true, "_worker_type": "photos", "job_id": <job A>}` | a `worker_event_ignored` entry carrying `job_id` |
| `POST /api/packages` with `{"job_id": <job A>, "indices": [0]}` that creates package P | a message naming P before the package worker is dispatched |

#### Scenario: Store only the worker's own entries in the package log

- **GIVEN** a stored completed job A with at least one image
- **WHEN** the packaging service handles `request_package` for job A with indices `[0]`, creating package P, then the ignored event `{"_async_worker": true, "_worker_type": "photos", "job_id": "other-job"}`, and then runs the package worker for P
- **THEN** `packages/{P}/{P}_logs.json` holds `{"package_id": <P>, "logs": [...]}` with at least one entry
- **AND** no entry in that log mentions `other-job`, and none has `event` equal to `worker_event_ignored`

### Requirement: Packaging service loads no extraction code

The packaging service entry and every module it imports, directly or indirectly, SHALL NOT import the photo extraction package or Playwright, and the only modules of the route package it SHALL import are the package itself (`routes`), the package route module (`routes.packages`), and the shared package response module (`routes.package_responses`). After the photo function stops handling package workers, the photo function entry and every module it imports SHALL NOT import the package worker or the package submission rules.

#### Scenario: Check the imports of both entries

- **WHEN** the architecture boundary tests read the import chains starting at the packaging service entry and at the photo function entry
- **THEN** the packaging service chain contains no extraction module and no `playwright` import, the only modules under `routes` in that chain are `routes`, `routes.packages`, and `routes.package_responses`, and the photo function chain contains no `packager.worker` and no `packager.service`
