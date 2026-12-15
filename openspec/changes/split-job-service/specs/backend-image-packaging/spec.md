## MODIFIED Requirements

### Requirement: Packaging service answers internal requests

Each environment SHALL run the packaging rules in a packaging service function separate from the photo function that serves `POST /api/photos`. The packaging service SHALL accept a synchronous Lambda invocation whose event is a JSON object with an `op` field and SHALL return a JSON object. For `{"op": "request_package", "job_id": <non-empty string>, "indices": <any JSON value, optional>}` it SHALL apply the package submission rules to that job and those indices. For `{"op": "get_package", "package_id": <non-empty string>}` it SHALL apply the package status rules to that package. A successful `request_package` SHALL return `{"ok": true, "cached": <boolean>, "package": <package>}`, and a successful `get_package` SHALL return `{"ok": true, "package": <package>}`, where `<package>` holds exactly `package_id`, `status`, `download_url`, `file_count`, `file_size`, and `error`; `download_url` and `error` SHALL be `null` when they do not apply, and `file_count` and `file_size` SHALL be `0` unless the package is `completed`. A rule failure SHALL return `{"ok": false, "error": {"code": <code>, "message": <message>, "retryable": false}}` with the code and message listed below; the code `invalid` SHALL be used only for `indices` that are present and are not an array of integers. When the job service invocation that `request_package` makes is refused because the job service has no concurrency left, `request_package` SHALL return `{"ok": false, "error": {"code": "unavailable", "message": "打包服務忙碌中，請稍後再試。", "retryable": true}}` without looking up the cache, creating a package, or starting a package worker; `unavailable` is the only code whose `retryable` is `true`. An event that is not an object, has no `op` or an unknown `op`, or lacks the identifier its `op` needs as a non-empty string SHALL return the code `bad_request` with the message `無法辨識的打包服務請求` without reading or writing any S3 object. Any other error SHALL end the invocation as a function error.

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

### Requirement: Photo function forwards package actions to the packaging service

For `{"action": "package", ...}` and `{"action": "package_status", ...}` whose request body passes the request body check of the `backend-api-routes` requirement "The photo function rejects malformed request bodies", the photo function SHALL first check the required identifier; a request whose body fails that check SHALL receive that requirement's HTTP 400 without invoking the packaging service. The identifier check works as follows: when `job_id` (for `package`) or `package_id` (for `package_status`) is missing, empty, or not a string, it SHALL return HTTP 400 with `缺少 job_id 參數` or `缺少 package_id 參數` without invoking the packaging service. For a request that passes this check, the photo function SHALL keep returning the same HTTP status codes and response bodies as before the split. It SHALL invoke the packaging service function named by the `PACKAGER_FUNCTION_NAME` environment variable exactly once with `InvocationType: "RequestResponse"`, with the AWS SDK's own retries turned off and with a read timeout shorter than the API's 30-second integration timeout, sending `request_package` with the request's `job_id` and its `indices` unchanged, or `get_package` with the request's `package_id`, and SHALL NOT retry. It SHALL map a returned error code to HTTP 400 for `invalid`, HTTP 404 for `not_found`, HTTP 409 for `not_ready`, HTTP 500 for `malformed`, and HTTP 503 for `unavailable`, with the body `{"error": <message>}`. A successful `request_package` SHALL become HTTP 200 with `package_id`, `status`, `download_url`, `file_count`, and `file_size` when `cached` is true, and HTTP 202 with `package_id` and `status` otherwise. A successful `get_package` SHALL become HTTP 200 with `package_id`, `status`, `download_url`, `file_count`, and `file_size` for `completed`, HTTP 500 with `package_id`, `status`, and `error` for `failed`, and HTTP 200 with `package_id` and `status` for any other status. When the invocation is refused because the packaging service has no concurrency left, the photo function SHALL return HTTP 503 with `{"error": "打包服務忙碌中，請稍後再試。"}`. When `PACKAGER_FUNCTION_NAME` is missing, the invocation fails in any other way or reports a function error, the response is not a JSON object, or it carries an error code other than `invalid`, `not_found`, `not_ready`, `malformed`, and `unavailable` (including `bad_request`), the photo function SHALL end with an unhandled error. The photo function SHALL NOT read or write any object under `packages/`.

#### Scenario: Keep the package responses after the split

- **GIVEN** the packaging service returns the listed result
- **WHEN** a client posts the listed action to `POST /api/photos`
- **THEN** the client receives the listed HTTP status and body

##### Example: Responses built from packaging service results

| Action | Packaging service result | HTTP status | Body fields |
| --- | --- | --- | --- |
| `package` | `ok: true`, `cached: false`, status `processing` | 202 | `package_id`, `status` |
| `package` | `ok: true`, `cached: true`, status `completed` | 200 | `package_id`, `status`, `download_url`, `file_count`, `file_size` |
| `package` | `invalid` | 400 | `error` |
| `package` | `not_found` | 404 | `error` |
| `package` | `not_ready` | 409 | `error` |
| `package` | `malformed` | 500 | `error` |
| `package` | `unavailable` with message `打包服務忙碌中，請稍後再試。` | 503 | `error` |
| `package` | invocation refused for lack of concurrency | 503 | `error` |
| `package_status` | `ok: true`, status `processing` | 200 | `package_id`, `status` |
| `package_status` | `ok: true`, status `completed` | 200 | `package_id`, `status`, `download_url`, `file_count`, `file_size` |
| `package_status` | `ok: true`, status `failed` | 500 | `package_id`, `status`, `error` |
| `package_status` | `not_found` | 404 | `error` |
| `package_status` | invocation refused for lack of concurrency | 503 | `error` |

#### Scenario: Reject a missing identifier before calling the packaging service

- **WHEN** a client posts one of the listed bodies to `POST /api/photos`
- **THEN** the response is HTTP 400 with the listed `error`, and the packaging service is not invoked

##### Example: Identifiers rejected by the photo function

| Request body | `error` |
| --- | --- |
| `{"action": "package"}` | `缺少 job_id 參數` |
| `{"action": "package", "job_id": ""}` | `缺少 job_id 參數` |
| `{"action": "package", "job_id": 42}` | `缺少 job_id 參數` |
| `{"action": "package_status"}` | `缺少 package_id 參數` |
| `{"action": "package_status", "package_id": ["p1"]}` | `缺少 package_id 參數` |

#### Scenario: Fail without retry when the packaging service call fails

- **GIVEN** the packaging service invocation fails as listed
- **WHEN** a client posts `{"action": "package", "job_id": "job-1"}`
- **THEN** the photo function makes exactly one invocation attempt and ends with the listed outcome

##### Example: Failed packaging service calls

| Invocation result | Photo function outcome |
| --- | --- |
| refused for lack of concurrency | HTTP 503 with `打包服務忙碌中，請稍後再試。` |
| `FunctionError: "Unhandled"` | unhandled error |
| payload that is not a JSON object | unhandled error |
| `ok: false` with code `bad_request` | unhandled error |

## ADDED Requirements

### Requirement: The packaging service reads jobs only through the job service

The packaging service SHALL obtain the job for the package action and for the package worker only by invoking the job service function named by its `JOB_SERVICE_FUNCTION_NAME` environment variable with `{"op": "get_packageable", "job_id": <job_id>}`, exactly once per decision, with `InvocationType: "RequestResponse"`, with the AWS SDK's own retries turned off, with a read timeout shorter than the read timeout the photo function uses for its packaging service invocation, so that a slow job service invocation ends the packaging service invocation before the photo function stops waiting, and SHALL NOT retry. It SHALL treat the job service's `not_found`, `not_ready` (with the returned `status` and `is_ai`), and `malformed` exactly as it treated the same outcomes when it read the job itself, so that the requirements "Package action accepts job_id and optional indices", "Package worker reports why a job cannot be packaged", and "Packaging settles an expired regular job before checking it" keep their responses and stored results; the settling write that the last requirement describes SHALL be performed by the job service. When the job service invocation is refused for lack of concurrency, the package worker SHALL mark the package `failed` with `打包服務忙碌中，請稍後再試。`, SHALL NOT download any image, and SHALL still store its package log. When `JOB_SERVICE_FUNCTION_NAME` is missing or empty, the invocation fails in any other way or reports a function error, or the response is not a JSON object of the expected shape or carries an error code other than `not_found`, `not_ready`, and `malformed`, `request_package` SHALL end the invocation as a function error, and the package worker SHALL mark the package `failed` without downloading any image. The packaging service entry and every module it imports, directly or indirectly, SHALL NOT import `jobs.service` or `jobs.repository`.

#### Scenario: Package a job through the job service

- **GIVEN** a stored completed regular job with 2 image URLs
- **WHEN** a client posts `{"action": "package", "job_id": <job_id>, "indices": [0]}` and the package worker runs
- **THEN** the job service received exactly two synchronous `get_packageable` requests for that job, one during the package action and one during the package worker, and the package becomes `completed` with `file_count` 1

#### Scenario: Handle a busy job service

- **GIVEN** a stored completed regular job with 2 image URLs, and the job service invocation listed below is refused for lack of concurrency
- **WHEN** the listed step runs
- **THEN** the listed outcome holds

##### Example: Busy job service outcomes

| Step whose job service invocation is refused | Outcome |
| --- | --- |
| a client posts `{"action": "package", "job_id": <job_id>}` | HTTP 503 with `{"error": "打包服務忙碌中，請稍後再試。"}`, and no package document or package worker invocation exists |
| the package worker runs for a stored `processing` package of that job | the package becomes `failed` with `打包服務忙碌中，請稍後再試。`, no image is downloaded, and `packages/{package_id}/{package_id}_logs.json` holds the worker log |

#### Scenario: Fail without retry when the job service call fails

- **GIVEN** a stored completed regular job, and the job service invocation of the package action ends as listed
- **WHEN** a client posts `{"action": "package", "job_id": <job_id>}`
- **THEN** the packaging service makes exactly one job service invocation attempt, no package document exists, and the photo function ends with an unhandled error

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

