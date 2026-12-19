## MODIFIED Requirements

### Requirement: The job service answers the job status route

The API route `GET /api/jobs/{job_id}` SHALL be served by the job service function. When the job service receives an HTTP API event whose `routeKey` is `GET /api/jobs/{job_id}`, it SHALL take the job identifier from `pathParameters.job_id`, SHALL NOT read the request body, and, when the identifier is a non-empty string, SHALL answer: HTTP 200 with `job_id`, `status`, and `result` when the job has a result, for a job that is not `failed`; HTTP 500 with the same fields for a `failed` job, including a job settled to `failed` because its deadline passed; HTTP 404 with `{"error": "任務不存在"}` when the job does not exist; HTTP 503 with `{"error": "任務狀態更新發生競爭，請稍後重試。"}` when 3 conditional writes in a row that settle an expired job fail; and HTTP 500 with `{"error": "任務資料格式錯誤，無法查詢狀態。"}`, without writing the job, when the job cannot be judged, that is when it is `processing`, whatever its `parser`, and its `expires_at` is missing, is not an integer, or is a boolean. When `pathParameters.job_id` is missing, is not a string, or is an empty string, the job service SHALL return HTTP 400 with `{"error": "缺少 job_id 參數"}` without reading any S3 object. When the job service receives an HTTP API event whose `routeKey` is neither `GET /api/jobs/{job_id}` nor `POST /api/photos`, it SHALL return HTTP 404 with `{"error": "未知的路徑: <path>"}`, where `<path>` is the request path without the stage prefix, and SHALL record a log entry whose `event` is `http_route_unknown` and that carries the `route_key`, without reading any S3 object. Every response to `GET /api/jobs/{job_id}`, including the error responses, SHALL carry the header `Cache-Control: no-store`, and adding that header SHALL NOT change the headers of any other response of the same process. Any other error SHALL end the invocation as a function error.

#### Scenario: Answer the job status route for each stored job

- **GIVEN** the stored job listed below
- **WHEN** the job service receives `GET /api/jobs/{job_id}` for that job
- **THEN** the response has the listed status code and JSON body and carries `Cache-Control: no-store`

##### Example: Job status responses

| Stored job | Status code | Body |
| --- | --- | --- |
| `processing` regular job whose deadline is 10 seconds away | 200 | `job_id`, `status: "processing"` |
| `completed` regular job with 2 image URLs | 200 | `job_id`, `status: "completed"`, `result` with the 2 image URLs |
| `processing` regular job whose deadline has passed | 500 | `job_id`, `status: "failed"`, `result.errors` is `["照片擷取逾時，請重新提交文章。"]` |
| no job with that `job_id` | 404 | `{"error": "任務不存在"}` |
| `processing` AI job whose `expires_at` is the string `"soon"` | 500 | `{"error": "任務資料格式錯誤，無法查詢狀態。"}` |
| `processing` regular job with `parser: "regular"` and no `expires_at` | 500 | `{"error": "任務資料格式錯誤，無法查詢狀態。"}` |
| `completed` job without `parser` with 2 image URLs | 200 | `job_id`, `status: "completed"`, `result` with the 2 image URLs |
| `failed` job without `parser` whose `result.errors` is `["照片擷取逾時，請重新提交文章。"]` | 500 | `job_id`, `status: "failed"`, `result.errors` is `["照片擷取逾時，請重新提交文章。"]` |
| `processing` job without `parser` and with no `expires_at` | 500 | `{"error": "任務資料格式錯誤，無法查詢狀態。"}` |

#### Scenario: Reject a job status request without a job identifier

- **GIVEN** an HTTP API event with `routeKey` `GET /api/jobs/{job_id}`
- **WHEN** its `pathParameters` is as listed below
- **THEN** the job service returns HTTP 400 with `{"error": "缺少 job_id 參數"}` and `Cache-Control: no-store`, and reads no S3 object

##### Example: Missing job identifiers

| `pathParameters` |
| --- |
| missing |
| `{}` |
| `{"job_id": ""}` |

#### Scenario: Ignore the request body of the job status route

- **GIVEN** a stored `completed` regular job J
- **WHEN** the job service receives `GET /api/jobs/{job_id}` for J with the body `{not json`
- **THEN** it returns HTTP 200 with the status of J, not HTTP 400

#### Scenario: Answer an unknown route with 404

- **WHEN** the job service receives an HTTP API event with `routeKey` `POST /api/packages` and `rawPath` `/api/packages`
- **THEN** it returns HTTP 404 with `{"error": "未知的路徑: /api/packages"}` and reads no S3 object
- **AND** `helper.get_logs()` holds an entry whose `event` is `http_route_unknown` and whose `route_key` is `POST /api/packages`

#### Scenario: Keep the cache header out of other responses

- **WHEN** the job service answers `GET /api/jobs/{job_id}` and then answers `POST /api/photos` in the same process
- **THEN** the `POST /api/photos` response has no `Cache-Control` header
