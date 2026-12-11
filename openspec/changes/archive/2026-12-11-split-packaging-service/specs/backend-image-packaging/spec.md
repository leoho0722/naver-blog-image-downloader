## ADDED Requirements

### Requirement: Packaging service answers internal requests

Each environment SHALL run the packaging rules in a packaging service function separate from the photo function that serves `POST /api/photos`. The packaging service SHALL accept a synchronous Lambda invocation whose event is a JSON object with an `op` field and SHALL return a JSON object. For `{"op": "request_package", "job_id": <non-empty string>, "indices": <any JSON value, optional>}` it SHALL apply the package submission rules to that job and those indices. For `{"op": "get_package", "package_id": <non-empty string>}` it SHALL apply the package status rules to that package. A successful `request_package` SHALL return `{"ok": true, "cached": <boolean>, "package": <package>}`, and a successful `get_package` SHALL return `{"ok": true, "package": <package>}`, where `<package>` holds exactly `package_id`, `status`, `download_url`, `file_count`, `file_size`, and `error`; `download_url` and `error` SHALL be `null` when they do not apply, and `file_count` and `file_size` SHALL be `0` unless the package is `completed`. A rule failure SHALL return `{"ok": false, "error": {"code": <code>, "message": <message>, "retryable": false}}` with the code and message listed below; the code `invalid` SHALL be used only for `indices` that are present and are not an array of integers. An event that is not an object, has no `op` or an unknown `op`, or lacks the identifier its `op` needs as a non-empty string SHALL return the code `bad_request` with the message `無法辨識的打包服務請求` without reading or writing any S3 object. Any other error SHALL end the invocation as a function error.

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

### Requirement: Photo function forwards package actions to the packaging service

For `{"action": "package", ...}` and `{"action": "package_status", ...}` the photo function SHALL first check the required identifier: when `job_id` (for `package`) or `package_id` (for `package_status`) is missing, empty, or not a string, it SHALL return HTTP 400 with `缺少 job_id 參數` or `缺少 package_id 參數` without invoking the packaging service. For a request that passes this check, the photo function SHALL keep returning the same HTTP status codes and response bodies as before the split. It SHALL invoke the packaging service function named by the `PACKAGER_FUNCTION_NAME` environment variable exactly once with `InvocationType: "RequestResponse"`, with the AWS SDK's own retries turned off and with a read timeout shorter than the API's 30-second integration timeout, sending `request_package` with the request's `job_id` and its `indices` unchanged, or `get_package` with the request's `package_id`, and SHALL NOT retry. It SHALL map a returned error code to HTTP 400 for `invalid`, HTTP 404 for `not_found`, HTTP 409 for `not_ready`, and HTTP 500 for `malformed`, with the body `{"error": <message>}`. A successful `request_package` SHALL become HTTP 200 with `package_id`, `status`, `download_url`, `file_count`, and `file_size` when `cached` is true, and HTTP 202 with `package_id` and `status` otherwise. A successful `get_package` SHALL become HTTP 200 with `package_id`, `status`, `download_url`, `file_count`, and `file_size` for `completed`, HTTP 500 with `package_id`, `status`, and `error` for `failed`, and HTTP 200 with `package_id` and `status` for any other status. When the invocation is refused because the packaging service has no concurrency left, the photo function SHALL return HTTP 503 with `{"error": "打包服務忙碌中，請稍後再試。"}`. When `PACKAGER_FUNCTION_NAME` is missing, the invocation fails in any other way or reports a function error, the response is not a JSON object, or it carries an error code other than `invalid`, `not_found`, `not_ready`, and `malformed` (including `bad_request`), the photo function SHALL end with an unhandled error. The photo function SHALL NOT read or write any object under `packages/`.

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

### Requirement: Packaging service loads no extraction code

The packaging service entry and every module it imports, directly or indirectly, SHALL NOT import the photo extraction package or Playwright. After the photo function stops handling package workers, the photo function entry and every module it imports SHALL NOT import the package worker or the package submission rules.

#### Scenario: Check the imports of both entries

- **WHEN** the architecture boundary tests read the import chains starting at the packaging service entry and at the photo function entry
- **THEN** the packaging service chain contains no extraction module and no `playwright` import, and the photo function chain contains no `packager.worker` and no `packager.service`

## MODIFIED Requirements

### Requirement: Async worker dispatch supports package type

A package submission that creates a new package SHALL be handled by the packaging service, which SHALL invoke its own function at the invoked function ARN with `InvocationType: "Event"` and the payload `{"_async_worker": true, "_worker_type": "package", "package_id": <package_id>, "job_id": <job_id>, "indices": <indices or null>}`. The packaging service entry and the photo function entry SHALL each treat any event that contains the `_async_worker` key as a worker event, whatever its value. When the packaging service entry receives a worker event with `_worker_type: "package"`, it SHALL run the package worker with the event's `package_id`, `job_id`, and `indices`. The packaging service entry SHALL ignore every other worker event, including one without `_worker_type`. The photo function entry SHALL ignore every worker event whose `_worker_type` is present and is not `photos`, including `package`. An entry that ignores a worker event SHALL return without writing to S3, invoking a function, or raising an error, whatever other worker modules are loaded in the same process.

#### Scenario: Package worker triggered by async invoke

- **GIVEN** a stored `processing` package for a completed job
- **WHEN** the packaging service receives an event with `{ "_async_worker": true, "_worker_type": "package", "package_id": "...", "job_id": "...", "indices": [...] }`
- **THEN** the package worker runs with the event data and the package leaves `processing`

#### Scenario: Dispatch the package worker from a new package request

- **GIVEN** a stored completed job and no cached package for the requested indices
- **WHEN** a client posts `{"action": "package", "job_id": <job_id>, "indices": [0]}`
- **THEN** the photo function invokes the packaging service once with `RequestResponse`, and the packaging service invokes its own function ARN once with `InvocationType: "Event"` and the `package` worker payload carrying the new `package_id`, the `job_id`, and `[0]`; the photo function makes no `Event` invocation

#### Scenario: Ignore a worker event that the entry does not run

- **GIVEN** any stored jobs and packages
- **WHEN** the listed entry receives the listed worker event
- **THEN** the entry returns `None` without an S3 write, a function invocation, or an error

##### Example: Ignored worker events

| Entry | Event |
| --- | --- |
| packaging service | `{"_async_worker": true, "_worker_type": "thumbnail", "job_id": "abc"}` |
| packaging service | `{"_async_worker": true, "_worker_type": "photos", "job_id": "abc", "blog_url": "https://blog.naver.com/a/1"}` |
| packaging service | `{"_async_worker": true, "job_id": "abc", "blog_url": "https://blog.naver.com/a/1"}` |
| photo function | `{"_async_worker": true, "_worker_type": "thumbnail", "job_id": "abc"}` |
| photo function | `{"_async_worker": true, "_worker_type": "package", "package_id": "p1", "job_id": "abc", "indices": null}` |
