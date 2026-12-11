## MODIFIED Requirements

### Requirement: Photo function forwards package actions to the packaging service

For `{"action": "package", ...}` and `{"action": "package_status", ...}` whose request body passes the request body check of the `backend-api-routes` requirement "The photo function rejects malformed request bodies", the photo function SHALL first check the required identifier; a request whose body fails that check SHALL receive that requirement's HTTP 400 without invoking the packaging service. The identifier check works as follows: when `job_id` (for `package`) or `package_id` (for `package_status`) is missing, empty, or not a string, it SHALL return HTTP 400 with `缺少 job_id 參數` or `缺少 package_id 參數` without invoking the packaging service. For a request that passes this check, the photo function SHALL keep returning the same HTTP status codes and response bodies as before the split. It SHALL invoke the packaging service function named by the `PACKAGER_FUNCTION_NAME` environment variable exactly once with `InvocationType: "RequestResponse"`, with the AWS SDK's own retries turned off and with a read timeout shorter than the API's 30-second integration timeout, sending `request_package` with the request's `job_id` and its `indices` unchanged, or `get_package` with the request's `package_id`, and SHALL NOT retry. It SHALL map a returned error code to HTTP 400 for `invalid`, HTTP 404 for `not_found`, HTTP 409 for `not_ready`, and HTTP 500 for `malformed`, with the body `{"error": <message>}`. A successful `request_package` SHALL become HTTP 200 with `package_id`, `status`, `download_url`, `file_count`, and `file_size` when `cached` is true, and HTTP 202 with `package_id` and `status` otherwise. A successful `get_package` SHALL become HTTP 200 with `package_id`, `status`, `download_url`, `file_count`, and `file_size` for `completed`, HTTP 500 with `package_id`, `status`, and `error` for `failed`, and HTTP 200 with `package_id` and `status` for any other status. When the invocation is refused because the packaging service has no concurrency left, the photo function SHALL return HTTP 503 with `{"error": "打包服務忙碌中，請稍後再試。"}`. When `PACKAGER_FUNCTION_NAME` is missing, the invocation fails in any other way or reports a function error, the response is not a JSON object, or it carries an error code other than `invalid`, `not_found`, `not_ready`, and `malformed` (including `bad_request`), the photo function SHALL end with an unhandled error. The photo function SHALL NOT read or write any object under `packages/`.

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
