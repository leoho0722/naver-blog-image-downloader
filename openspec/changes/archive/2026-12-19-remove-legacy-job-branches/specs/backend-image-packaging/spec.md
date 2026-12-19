## MODIFIED Requirements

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
| `processing` AI job whose `expires_at` cannot be parsed | `POST /api/packages` with `{"job_id": <job>}` | 500 | `{"error": "任務資料格式錯誤，無法打包。"}` |
| `processing` regular job with `parser: "regular"` and no `expires_at` | `POST /api/packages` with `{"job_id": <job>}` | 500 | `{"error": "任務資料格式錯誤，無法打包。"}` |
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

### Requirement: Packaging settles an expired regular job before checking it

Before the packaging service decides whether a regular job can be packaged, for the package request and for the package worker alike, the job service SHALL apply the `backend-photo-extraction` requirement "Regular jobs end at their deadline" while it answers the packaging service's `get_packageable`: an expired `processing` regular job SHALL be marked `failed` with the timeout result through the same conditional write, and the packaging decision SHALL use the job after that write. The package request SHALL then reject the job with HTTP 409 and `照片擷取已失敗，無法打包，請重新提交文章。`, and the package worker SHALL mark the package `failed` with that message; neither SHALL return a cached package, create a package, start a package worker, or download any image. When 3 conditional write attempts in a row fail and the job read after the last attempt is still expired, the job service SHALL read the stored job once more and answer `not_ready` with that stored status, and the packaging service SHALL reject the job with the rejection message for that status, as the requirement "Package requests accept job_id and optional indices" lists for regular jobs. A `processing` regular job whose `expires_at` is missing, is not an integer, or is a boolean SHALL NOT be written and SHALL NOT be packaged: the job service SHALL answer `get_packageable` with `malformed` as the `backend-photo-extraction` requirement "Regular jobs end at their deadline" describes, the package request SHALL return HTTP 500 with `{"error": "任務資料格式錯誤，無法打包。"}`, and the package worker SHALL mark the package `failed` with `任務資料格式錯誤，無法打包。`; neither SHALL return a cached package, create a package, start a package worker, or download any image. A regular job that is not expired SHALL be decided from its stored status without any write to the job document.

#### Scenario: Reject packaging for an expired regular job

- **GIVEN** a stored `processing` regular job whose deadline has passed
- **WHEN** a client sends `POST /api/packages` with `{"job_id": <job_id>}`
- **THEN** the response is HTTP 409 with `{"error": "照片擷取已失敗，無法打包，請重新提交文章。"}`, the stored job becomes `failed` with the timeout result, and no package document, package worker invocation, or ZIP exists

#### Scenario: Fail a package whose regular job expired after the request

- **GIVEN** a stored `processing` package for a regular job that is `processing` and whose deadline has passed
- **WHEN** the package worker runs for that package
- **THEN** the package becomes `failed` with `照片擷取已失敗，無法打包，請重新提交文章。`, the stored job becomes `failed` with the timeout result, and no image is downloaded

#### Scenario: Keep rejecting a regular job that has not expired

- **GIVEN** a stored `processing` regular job whose deadline is 10 seconds away
- **WHEN** a client sends `POST /api/packages` with `{"job_id": <job_id>}`
- **THEN** the response is HTTP 409 with `{"error": "照片擷取尚未完成，請稍後再試。"}`, and the job document is unchanged

#### Scenario: Report a processing regular job without an integer deadline when packaging

- **GIVEN** a stored `processing` regular job with `parser: "regular"`, `created_at: 1000`, and no `expires_at`
- **WHEN** a client sends `POST /api/packages` with `{"job_id": <job_id>}`
- **THEN** the response is HTTP 500 with `{"error": "任務資料格式錯誤，無法打包。"}`, the job document is unchanged, and no package document, package worker invocation, or ZIP exists

#### Scenario: Fail a package whose regular job has no integer deadline

- **GIVEN** a stored `processing` package for a regular job that is `processing` with `parser: "regular"` and no `expires_at`
- **WHEN** the package worker runs for that package
- **THEN** the package becomes `failed` with `任務資料格式錯誤，無法打包。`, the job document is unchanged, and no image is downloaded
