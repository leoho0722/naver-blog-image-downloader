# backend-job-service Specification

## Purpose

The job service is a Python Lambda function that owns the job documents under `jobs/`: it reads and writes them on behalf of other functions, settles expired jobs while doing so, and answers the job routes `POST /api/photos` and `GET /api/jobs/{job_id}`. It answers internal requests from the other functions, so that no other function reads or writes job storage itself.

## Requirements

### Requirement: The job service answers internal requests

Each environment SHALL run a job service function separate from the photo function and the packaging service function. The job service SHALL accept a synchronous Lambda invocation whose event is a JSON object with an `op` field and SHALL return a JSON object. For `{"op": "get_packageable", "job_id": <non-empty string>}` it SHALL first settle the job as the job status route does, as the requirement "The job service answers the job status route" describes it, changing an expired `processing` job, AI or regular, to `failed`, and SHALL answer with the job only when the job's status after settling is `completed`. A successful request SHALL return `{"ok": true, "job": <job document>}`, where `<job document>` is the stored job document after settling, unchanged in shape. A rule failure SHALL return `{"ok": false, "error": {"code": <code>, "message": <message>, "retryable": <boolean>}}` with the code, message, and `retryable` listed below: `not_found` (`任務不存在`, `false`) when the job does not exist, also when it disappears while being settled; `not_ready` (`任務尚未完成或已失敗，不能打包`, `false`) when the job is not `completed`; and `malformed` (`任務資料格式錯誤`, `false`) when the job cannot be judged, that is when it is `processing`, whatever its `parser`, and its `expires_at` is missing, is not an integer, or is a boolean. A `not_ready` error SHALL also carry `status`, the stored status when it is a string and `null` otherwise, and `is_ai`, which is `true` exactly when the job's `parser` is `"ai"`. When 3 conditional writes in a row that settle an expired job fail during `get_packageable`, the job service SHALL read the stored job once more and SHALL return `not_ready` with that job's stored status; `get_packageable` SHALL NOT return `unavailable`. An HTTP API event, meaning an object whose `requestContext` is an object holding an `http` object, SHALL be answered as the requirements "The job service answers the job status route" and "The job service accepts regular job submissions" describe and SHALL NOT be treated as an internal request. Any other event that is not an object, has no `op` or an `op` other than `get_packageable`, `create`, `confirm_dispatch`, `reject_dispatch`, `claim`, `complete`, `fail`, and `save_extraction_log`, lacks `job_id` as a non-empty string, or lacks a field in the form that the requirement of its write operation lists, SHALL return the code `bad_request` with the message `無法辨識的任務服務請求` and `retryable: false` without reading or writing any S3 object. An event whose `op` is `get` is such an event: the job service has no `get` operation, and the job status route reads a job inside the job service without an internal request. The write operations `create`, `confirm_dispatch`, `reject_dispatch`, `claim`, `complete`, `fail`, and `save_extraction_log` SHALL follow the requirements "The job service creates and replays submitted jobs", "The job service records the dispatch outcome", "The job service lets one worker claim a job", "The job service stores claimed results", and "The job service stores the extraction log", and SHALL use the same response shape with the codes those requirements list. Unknown extra fields in a request SHALL be ignored. Any other error SHALL end the invocation as a function error. The job service SHALL NOT start a background worker. An internal request SHALL NOT invoke any Lambda function; the only Lambda invocation the job service SHALL make is the asynchronous dispatch of the extraction worker that the requirement "The job service accepts regular job submissions" describes.

#### Scenario: Return a job from the job service

- **GIVEN** the stored job listed below
- **WHEN** the job service receives the listed operation for that job
- **THEN** it returns `ok: true` with the listed job, and the stored job ends as listed

##### Example: Successful job service requests

| Stored job | Operation | Returned `job` | Stored job afterwards |
| --- | --- | --- | --- |
| `completed` regular job with 2 image URLs | `get_packageable` | equal to the stored document | unchanged |
| `completed` AI job with 2 image URLs | `get_packageable` | equal to the stored document, with `parser: "ai"` | unchanged |

#### Scenario: Report a rule failure as an error code

- **GIVEN** the stored state listed below
- **WHEN** the job service receives the listed operation
- **THEN** it returns `ok: false` with the listed code, message, `retryable`, and extra fields, and the stored job ends as listed

##### Example: Error codes

| Stored state | Operation | `code` | `message` | `retryable` | Extra fields | Stored job afterwards |
| --- | --- | --- | --- | --- | --- | --- |
| no job `missing` | `get_packageable` for `missing` | `not_found` | `任務不存在` | `false` | none | none |
| `processing` regular job whose deadline is 10 seconds away | `get_packageable` | `not_ready` | `任務尚未完成或已失敗，不能打包` | `false` | `status: "processing"`, `is_ai: false` | unchanged |
| `failed` AI job | `get_packageable` | `not_ready` | `任務尚未完成或已失敗，不能打包` | `false` | `status: "failed"`, `is_ai: true` | unchanged |
| `processing` regular job whose deadline has passed | `get_packageable` | `not_ready` | `任務尚未完成或已失敗，不能打包` | `false` | `status: "failed"`, `is_ai: false` | `failed` with the timeout result |
| regular job whose `status` is `42` | `get_packageable` | `not_ready` | `任務尚未完成或已失敗，不能打包` | `false` | `status: null`, `is_ai: false` | unchanged |
| `processing` AI job whose `expires_at` is the string `"soon"` | `get_packageable` | `malformed` | `任務資料格式錯誤` | `false` | none | unchanged |
| `processing` regular job with `parser: "regular"` and no `expires_at` | `get_packageable` | `malformed` | `任務資料格式錯誤` | `false` | none | unchanged |

#### Scenario: Reject an unrecognized request

- **GIVEN** any stored jobs
- **WHEN** the job service receives one of the events listed below
- **THEN** it returns `ok: false` with code `bad_request`, message `無法辨識的任務服務請求`, and `retryable: false`, reads or writes no S3 object, invokes no Lambda function, and prints one `job_result_ignored` line with `reason: "bad_request"` exactly when the event is an object whose `op` is `complete` or `fail`

##### Example: Unrecognized requests

| Event |
| --- |
| `{}` |
| `"get_packageable"` |
| `{"op": "create", "job_id": "j1"}` |
| `{"op": "get_packageable"}` |
| `{"op": "get_packageable", "job_id": ""}` |
| `{"op": "get_packageable", "job_id": 42}` |
| `{"op": "get", "job_id": "j1"}` |
| `{"_async_worker": true, "_worker_type": "photos", "job_id": "j1"}` |
| `{"op": "delete", "job_id": "j1"}` |
| `{"op": "create", "job_id": "00000000-0000-4000-8000-00000000001A", "blog_url": "https://blog.naver.com/fixture-user/225000000010", "parser": "ai"}` |
| `{"op": "create", "job_id": "00000000-0000-4000-8000-000000000010", "blog_url": "", "parser": "ai"}` |
| `{"op": "create", "job_id": "00000000-0000-4000-8000-000000000010", "blog_url": "https://blog.naver.com/fixture-user/225000000010", "parser": "Regular"}` |
| `{"op": "confirm_dispatch", "job_id": ""}` |
| `{"op": "claim", "job_id": "j1", "claim_token": "not-a-uuid", "request_id": "r-1", "parser": "ai"}` |
| `{"op": "claim", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1", "parser": "ai"}` |
| `{"op": "complete", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1", "result": []}` |
| `{"op": "fail", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1"}` |
| `{"op": "fail", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1", "result": {"errors": ["x"]}, "timed_out": true}` |
| `{"op": "fail", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1", "timed_out": false}` |
| `{"op": "save_extraction_log", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1"}` |
| `{"op": "save_extraction_log", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1", "logs": {}}` |
| `{"op": "save_extraction_log", "job_id": "j1", "claim_token": "not-a-uuid", "logs": []}` |


<!-- @trace
source: remove-legacy-job-branches
updated: 2026-12-19
code:
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/jobs/submission.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/request_body.py
  - apps/backend/src/response_builder.py
  - apps/backend/src/router.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/storage/s3.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - contracts/job/README.md
  - contracts/job/cases.json
  - contracts/job/operations.json
  - infra/README.md
  - infra/photo-resources.yaml
  - infra/platform/VERSION
  - infra/platform/api-gateway.yaml
tests:
  - apps/backend-go/job_service_client_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_http_helpers.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_operation_contracts.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_workers.py
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: The job service keeps collected log entries only for the current invocation

The job service entry (`job_service_app.lambda_handler`) SHALL empty the collected log, the module-level list that `helper.get_logs()` returns, at the start of every invocation, before it handles the event, whatever the event is. When an invocation returns or raises, the collected log SHALL hold only entries recorded during that invocation.

#### Scenario: Drop entries recorded before the invocation

- **GIVEN** the collected log holds an entry with the message `earlier-entry` recorded in the same process before the invocation
- **WHEN** the job service handles `{"op": "get_packageable", "job_id": "missing"}`
- **THEN** after it returns, `helper.get_logs()` contains no entry whose message is `earlier-entry`


<!-- @trace
source: remove-unused-job-service-get
updated: 2026-12-19
code:
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/data_models.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/router.py
  - apps/backend/uv.lock
  - contracts/job/README.md
  - infra/README.md
  - infra/photo-resources.yaml
tests:
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_http_helpers.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: The job service loads only job code

The job service entry and every module it imports, directly or indirectly, including imports written inside functions and the parent packages loaded with a submodule, SHALL NOT import the photo extraction package, the packaging package, or Playwright, and the only modules of the route package it SHALL import are the package itself (`routes`) and the job route module (`routes.jobs`). The package route module (`routes.packages`) and any route module added later SHALL NOT be imported.

#### Scenario: Check the imports of the job service entry

- **WHEN** the architecture boundary tests read the import chain starting at the job service entry
- **THEN** the chain contains no module under `extraction` or `packager` and no `playwright` import, and the only modules under `routes` in the chain are `routes` and `routes.jobs`


<!-- @trace
source: 06-retire-photo-function-routes
updated: 2026-12-19
code:
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/packager/api.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/request_body.py
  - apps/backend/src/response_builder.py
  - apps/backend/src/router.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/job_responses.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/package_responses.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/routes/photos.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - infra/README.md
  - infra/photo-resources.yaml
  - infra/platform/VERSION
  - infra/platform/api-gateway.yaml
tests:
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_debug_output_scope.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_http_helpers.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_photo_submission_forward.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_routes.py
  - apps/backend/tests/test_workers.py
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: The job service answers the job status route

API 路由 `GET /api/jobs/{job_id}` SHALL 由任務服務函式回應。任務服務收到 `routeKey` 是 `GET /api/jobs/{job_id}` 的 HTTP API 事件時，SHALL 從 `pathParameters.job_id` 取得任務識別碼，SHALL NOT 讀取請求內容；識別碼是非空字串時，SHALL 這樣回應：

- 任務不是 `failed`：HTTP 200，帶 `job_id` 與 `status`，任務有結果時另帶 `result`。
- 任務是 `failed`，而且 `result` 是物件、它的 `failure_category` 是字串 `article_not_found`：HTTP 404，帶 `job_id`、`status`、`result` 與 `error`。`error` 是 `result.errors` 裡第一個非空白的字串；沒有這樣的字串時是 `找不到這篇文章，可能已被刪除，或網址有誤。`。
- 其他 `failed` 的任務，包括因為期限已過而收斂成 `failed` 的任務：HTTP 500，帶 `job_id` 與 `status`，任務有結果時另帶 `result`。`result` 不是物件，或 `failure_category` 是其他值時也一樣，SHALL NOT 因此以函式錯誤結束。
- 任務不存在：HTTP 404 與 `{"error": "任務不存在"}`，沒有 `status`。
- 收斂逾期任務的條件寫入連續 3 次失敗：HTTP 503 與 `{"error": "任務狀態更新發生競爭，請稍後重試。"}`。
- 任務無法判斷，也就是任務是 `processing`（不論 `parser` 是什麼），而 `expires_at` 缺少、不是整數或是布林值：HTTP 500 與 `{"error": "任務資料格式錯誤，無法查詢狀態。"}`，不寫入任務。

`pathParameters.job_id` 缺少、不是字串或是空字串時，任務服務 SHALL 回 HTTP 400 與 `{"error": "缺少 job_id 參數"}`，不讀取任何 S3 物件。任務服務收到 `routeKey` 既不是 `GET /api/jobs/{job_id}` 也不是 `POST /api/photos` 的 HTTP API 事件時，SHALL 回 HTTP 404 與 `{"error": "未知的路徑: <path>"}`，其中 `<path>` 是去掉 stage 前綴的請求路徑，並 SHALL 記下一筆 `event` 是 `http_route_unknown`、帶 `route_key` 的 log，不讀取任何 S3 物件。`GET /api/jobs/{job_id}` 的每個回應，包括錯誤回應，SHALL 帶標頭 `Cache-Control: no-store`；加上這個標頭 SHALL NOT 改變同一個行程裡其他回應的標頭。其他任何錯誤 SHALL 讓這次呼叫以函式錯誤結束。

#### Scenario: Answer the job status route for each stored job

- **GIVEN** 保存的任務如表列
- **WHEN** 任務服務收到這個任務的 `GET /api/jobs/{job_id}`
- **THEN** 回應的狀態碼與 JSON 內容如表列，而且帶 `Cache-Control: no-store`

##### Example: Job status responses

| 保存的任務 | 狀態碼 | 內容 |
| --- | --- | --- |
| `processing` 的一般任務，期限還有 10 秒 | 200 | `job_id`、`status: "processing"` |
| `completed` 的一般任務，有 2 個照片網址 | 200 | `job_id`、`status: "completed"`、帶 2 個照片網址的 `result` |
| `processing` 的一般任務，期限已過 | 500 | `job_id`、`status: "failed"`、`result.errors` 是 `["照片擷取逾時，請重新提交文章。"]` |
| 沒有這個 `job_id` 的任務 | 404 | `{"error": "任務不存在"}` |
| `processing` 的 AI 任務，`expires_at` 是字串 `"soon"` | 500 | `{"error": "任務資料格式錯誤，無法查詢狀態。"}` |
| `processing` 的一般任務，`parser` 是 `"regular"`，沒有 `expires_at` | 500 | `{"error": "任務資料格式錯誤，無法查詢狀態。"}` |
| `completed` 的任務，沒有 `parser`，有 2 個照片網址 | 200 | `job_id`、`status: "completed"`、帶 2 個照片網址的 `result` |
| `failed` 的任務，沒有 `parser`，`result.errors` 是 `["照片擷取逾時，請重新提交文章。"]` | 500 | `job_id`、`status: "failed"`、`result.errors` 是 `["照片擷取逾時，請重新提交文章。"]` |
| `processing` 的任務，沒有 `parser`，也沒有 `expires_at` | 500 | `{"error": "任務資料格式錯誤，無法查詢狀態。"}` |

#### Scenario: 文章不存在的任務回 404

- **GIVEN** 保存的任務是 `failed`，`parser` 與 `result` 如表列
- **WHEN** 任務服務收到這個任務的 `GET /api/jobs/{job_id}`
- **THEN** 回應的狀態碼與 `error` 如表列，內容都有 `job_id`、`status: "failed"` 與原樣的 `result`，而且帶 `Cache-Control: no-store`

##### Example: 失敗種類與狀態碼

說明 M 是 `找不到這篇文章，可能已被刪除，或網址有誤。`。

| `parser` | `result` | 狀態碼 | `error` |
| --- | --- | --- | --- |
| `regular` | `{"failure_category": "article_not_found", "errors": [M]}` | 404 | M |
| `ai` | `{"failure_category": "article_not_found", "errors": [M]}` | 404 | M |
| `regular` | `{"failure_category": "article_not_found", "errors": []}` | 404 | M |
| `regular` | `{"failure_category": "other", "errors": ["失敗"]}` | 500 | 沒有這個欄位 |
| `regular` | `{"failure_category": ["article_not_found"], "errors": ["失敗"]}` | 500 | 沒有這個欄位 |
| `regular` | `["article_not_found"]` | 500 | 沒有這個欄位 |

#### Scenario: Reject a job status request without a job identifier

- **GIVEN** `routeKey` 是 `GET /api/jobs/{job_id}` 的 HTTP API 事件
- **WHEN** 它的 `pathParameters` 如表列
- **THEN** 任務服務回 HTTP 400 與 `{"error": "缺少 job_id 參數"}`，帶 `Cache-Control: no-store`，而且沒有讀取 S3 物件

##### Example: Missing job identifiers

| `pathParameters` |
| --- |
| 缺少 |
| `{}` |
| `{"job_id": ""}` |

#### Scenario: Ignore the request body of the job status route

- **GIVEN** 保存的 `completed` 一般任務 J
- **WHEN** 任務服務收到 J 的 `GET /api/jobs/{job_id}`，請求內容是 `{not json`
- **THEN** 回 HTTP 200 與 J 的狀態，不是 HTTP 400

#### Scenario: Answer an unknown route with 404

- **WHEN** 任務服務收到 `routeKey` 是 `POST /api/packages`、`rawPath` 是 `/api/packages` 的 HTTP API 事件
- **THEN** 回 HTTP 404 與 `{"error": "未知的路徑: /api/packages"}`，而且沒有讀取 S3 物件
- **AND** `helper.get_logs()` 有一筆 `event` 是 `http_route_unknown`、`route_key` 是 `POST /api/packages` 的紀錄

#### Scenario: Keep the cache header out of other responses

- **WHEN** 任務服務在同一個行程裡先回應 `GET /api/jobs/{job_id}`，再回應 `POST /api/photos`
- **THEN** `POST /api/photos` 的回應沒有 `Cache-Control` 標頭


<!-- @trace
source: restrict-extraction-browser-hosts
updated: 2026-12-22
code:
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/article.go
  - apps/backend-go/job_service_client.go
  - apps/backend-go/parser.go
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/article_page.py
  - apps/backend/src/extraction/browser_hosts.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/jobs/submission.py
  - apps/backend/src/packager/archive.py
  - apps/backend/src/packager/error_codes.py
  - apps/backend/src/packager/fetcher.py
  - apps/backend/src/packager/repository.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/request_body.py
  - apps/backend/src/response_builder.py
  - apps/backend/src/router.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/storage/s3.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - contracts/job/README.md
  - contracts/job/operations.json
  - infra/README.md
  - infra/contract/platform/doc.go
  - infra/photo-resources.yaml
  - infra/platform/VERSION
  - infra/platform/api-gateway.yaml
tests:
  - apps/backend-go/article_not_found_test.go
  - apps/backend-go/article_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/submission_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/browser_fakes.py
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_article_page.py
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_browser_hosts.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_extraction_in_chromium.py
  - apps/backend/tests/test_extraction_result.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_http_helpers.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_operation_contracts.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_error_codes.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_unavailable_article_flow.py
  - apps/backend/tests/test_workers.py
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/platform/go_handler_path_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/checkout_uv_rules_test.go
  - infra/contract/workflows/ci_trigger_names_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
  - infra/contract/workflows/release_lines_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - infra/contract/workflows/version_cross_check_behavior_test.go
-->

---
### Requirement: The job service creates and replays submitted jobs

The job service SHALL accept `{"op": "create", "job_id": <lowercase UUID>, "blog_url": <non-empty string>, "parser": <"ai" or "regular">}`, where a lowercase UUID matches `^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`. When no job with that ID exists, it SHALL write the job only if the object is still absent, with `job_id`, `status` `processing`, the given `blog_url`, `result` `null`, `created_at` set to the current UTC Unix second, `parser` set to the request's `parser`, `expires_at` set to `created_at` plus 480, and `dispatch_confirmed_at` and `worker_claimed_at` set to `null`, and SHALL return `{"ok": true, "created": true, "next": "dispatch", "job": <the new job>}`. When the job already exists, it SHALL return `created: false` and SHALL decide in this order: a stored `parser` that differs from the request returns the code `conflict` with `field: "parser"`, and a stored job without a `parser` field differs from every request; a stored `blog_url` that differs from the request character for character returns `conflict` with `field: "blog_url"`; a job whose `dispatch_confirmed_at` or `worker_claimed_at` is not `null` returns `next: "accepted"`; a `failed` job returns `next: "failed"`; a `completed` job returns `next: "accepted"`; a `processing` job whose `expires_at` is later than the current time returns `next: "dispatch"`; a `processing` job whose `expires_at` is at or before the current time SHALL be changed to `failed` with the same timeout result that the status query writes, through a conditional write, and returns `next: "failed"`. The returned `job` SHALL be the stored job after any write. Any other stored status, or an `expires_at` that is not an integer when the last two rules need it, SHALL return `malformed`. When the create write or the settling write loses to another write, the job service SHALL read the job again and decide again, at most 3 attempts in total, and SHALL then return `unavailable`. `conflict` SHALL carry the message `請求與已保存的任務不符` and `retryable: false`. The job service SHALL NOT check whether `blog_url` follows the Naver article URL rules.

#### Scenario: Create a new AI job

- **GIVEN** no job `00000000-0000-4000-8000-000000000010` exists and the current time is `1900000000`
- **WHEN** the job service receives `{"op": "create", "job_id": "00000000-0000-4000-8000-000000000010", "blog_url": "https://blog.naver.com/fixture-user/225000000010", "parser": "ai"}`
- **THEN** it returns `ok: true`, `created: true`, and `next: "dispatch"`, and the returned and stored job is `{"job_id": "00000000-0000-4000-8000-000000000010", "status": "processing", "blog_url": "https://blog.naver.com/fixture-user/225000000010", "result": null, "created_at": 1900000000, "parser": "ai", "expires_at": 1900000480, "dispatch_confirmed_at": null, "worker_claimed_at": null}`

#### Scenario: Create a new regular job

- **GIVEN** no job `00000000-0000-4000-8000-000000000011` exists and the current time is `1900000000`
- **WHEN** the job service receives `{"op": "create", "job_id": "00000000-0000-4000-8000-000000000011", "blog_url": "https://blog.naver.com/fixture-user/225000000011", "parser": "regular"}`
- **THEN** it returns `ok: true`, `created: true`, and `next: "dispatch"`, and the returned and stored job is `{"job_id": "00000000-0000-4000-8000-000000000011", "status": "processing", "blog_url": "https://blog.naver.com/fixture-user/225000000011", "result": null, "created_at": 1900000000, "parser": "regular", "expires_at": 1900000480, "dispatch_confirmed_at": null, "worker_claimed_at": null}`

#### Scenario: Settle an expired regular job on replay

- **GIVEN** the stored regular job `00000000-0000-4000-8000-000000000011` is `processing` with `parser: "regular"`, both acceptance fields `null`, `created_at` `1900000000`, and `expires_at` `1900000480`
- **WHEN** the job service receives `create` with the same `job_id`, the same `blog_url`, and `parser: "regular"` at time `1900000480`
- **THEN** it returns `ok: true`, `created: false`, and `next: "failed"`, and the stored job is `failed` with `updated_at` `1900000480`, `result.errors` `["照片擷取逾時，請重新提交文章。"]`, and `result.elapsed_time` `480`

#### Scenario: Replay a submission for an existing job

- **GIVEN** the stored AI job `00000000-0000-4000-8000-000000000010` listed below, with `blog_url` `https://blog.naver.com/fixture-user/225000000010`, `created_at` `1900000000`, and `expires_at` `1900000480`
- **WHEN** the job service receives `create` with the same `job_id`, the same `blog_url`, and `parser: "ai"` at the listed time
- **THEN** it returns `ok: true`, `created: false`, and the listed `next`, and the stored job ends as listed

##### Example: Replay outcomes

| Stored job | Current time | `next` | Stored job afterwards |
| --- | --- | --- | --- |
| `processing`, both acceptance fields `null` | `1900000100` | `dispatch` | unchanged |
| `processing`, `dispatch_confirmed_at` `1900000001` | `1900000600` | `accepted` | unchanged |
| `processing`, `worker_claimed_at` `1900000002` | `1900000600` | `accepted` | unchanged |
| `processing`, both acceptance fields `null` | `1900000480` | `failed` | `failed`, `updated_at` `1900000480`, `result.errors` `["AI 解析逾時，請重新提交文章。"]`, `result.elapsed_time` `480` |
| `failed` with `result.errors` `["服務暫時無法開始處理這篇文章，請稍後再重新提交。"]`, both acceptance fields `null` | `1900000100` | `failed` | unchanged |
| `completed`, `worker_claimed_at` `1900000002` | `1900000100` | `accepted` | unchanged |

#### Scenario: Reject a submission that conflicts with the stored job

- **GIVEN** the stored job listed below
- **WHEN** the job service receives the listed `create` request for job `00000000-0000-4000-8000-000000000010`
- **THEN** it returns `ok: false` with code `conflict`, message `請求與已保存的任務不符`, `retryable: false`, and the listed `field`, and the stored job is unchanged

##### Example: Conflicting submissions

| Stored job | Request | `field` |
| --- | --- | --- |
| AI job with `blog_url` `https://blog.naver.com/fixture-user/225000000010` | `blog_url` `https://blog.naver.com/fixture-user/225000000099`, `parser: "ai"` | `blog_url` |
| job without a `parser` field with `blog_url` `https://blog.naver.com/fixture-user/225000000010` | `blog_url` `https://blog.naver.com/fixture-user/225000000010`, `parser: "ai"` | `parser` |
| job without a `parser` field with `blog_url` `https://blog.naver.com/fixture-user/225000000010` | `blog_url` `https://blog.naver.com/fixture-user/225000000010`, `parser: "regular"` | `parser` |
| AI job with `blog_url` `https://blog.naver.com/fixture-user/225000000010` | `blog_url` `https://blog.naver.com/fixture-user/225000000010`, `parser: "regular"` | `parser` |

#### Scenario: Report malformed or contended replays

- **GIVEN** the stored AI job listed below with the request's `job_id` and `blog_url`
- **WHEN** the job service receives `create` for it at time `1900000500`
- **THEN** it returns the listed code and `retryable`, and the stored job ends as listed

##### Example: Replays that cannot be decided

| Stored job | `code` | `retryable` | Stored job afterwards |
| --- | --- | --- | --- |
| `processing`, both acceptance fields `null`, `expires_at` is the string `"soon"` | `malformed` | `false` | unchanged |
| `processing`, both acceptance fields `null`, `expires_at` `1900000480`, and 3 settling writes in a row lose to writes that keep it `processing` without acceptance | `unavailable` | `true` | `processing` |


<!-- @trace
source: remove-legacy-job-branches
updated: 2026-12-19
code:
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/jobs/submission.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/storage/s3.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - contracts/job/README.md
  - contracts/job/cases.json
  - contracts/job/operations.json
  - infra/README.md
  - infra/photo-resources.yaml
tests:
  - apps/backend-go/job_service_client_test.go
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_job_operation_contracts.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_workers.py
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: The job service records the dispatch outcome

The job service SHALL accept `{"op": "confirm_dispatch", "job_id": <non-empty string>}` and `{"op": "reject_dispatch", "job_id": <non-empty string>}` and SHALL answer both with `{"ok": true, "next": <"accepted" or "failed">, "job": <the stored job after any write>}` or an error. For both operations, a job whose `dispatch_confirmed_at` or `worker_claimed_at` is not `null`, or a `completed` job, SHALL return `next: "accepted"` without a write, and a `failed` job whose two acceptance fields are `null` SHALL return `next: "failed"` without a write. For a `processing` job whose two acceptance fields are `null`, `confirm_dispatch` SHALL set `dispatch_confirmed_at` and `updated_at` to the current time and return `next: "accepted"`, and `reject_dispatch` SHALL set `status` to `failed`, `updated_at` to the current time, and `result` to zero counts, an empty `image_urls`, `errors` `["服務暫時無法開始處理這篇文章，請稍後再重新提交。"]`, and `elapsed_time` `0`, and return `next: "failed"`. Neither operation SHALL compare the current time with `expires_at`. A missing job SHALL return `not_found`, any other stored status SHALL return `malformed`, and a write that loses to another write SHALL be decided again after reading the job, at most 3 attempts in total, before the operation returns `unavailable`.

#### Scenario: Record the dispatch outcome

- **GIVEN** the stored AI job listed below
- **WHEN** the job service receives the listed operation for it at time `1900000005`
- **THEN** it returns `ok: true` with the listed `next`, and the stored job ends as listed

##### Example: Dispatch outcomes

| Stored job | Operation | `next` | Stored job afterwards |
| --- | --- | --- | --- |
| `processing`, both acceptance fields `null` | `confirm_dispatch` | `accepted` | `dispatch_confirmed_at` and `updated_at` are `1900000005` |
| `processing`, `worker_claimed_at` `1900000004` | `confirm_dispatch` | `accepted` | unchanged |
| `failed`, both acceptance fields `null` | `confirm_dispatch` | `failed` | unchanged |
| `processing`, both acceptance fields `null`, `expires_at` `1900000001` | `confirm_dispatch` | `accepted` | `dispatch_confirmed_at` and `updated_at` are `1900000005` |
| `processing`, both acceptance fields `null` | `reject_dispatch` | `failed` | `failed`, `updated_at` `1900000005`, `result.errors` `["服務暫時無法開始處理這篇文章，請稍後再重新提交。"]`, `result.elapsed_time` `0` |
| `processing`, `dispatch_confirmed_at` `1900000003` | `reject_dispatch` | `accepted` | unchanged |
| `completed`, `worker_claimed_at` `1900000004` | `reject_dispatch` | `accepted` | unchanged |

#### Scenario: Report a missing job when recording the dispatch outcome

- **GIVEN** no job `00000000-0000-4000-8000-000000000011` exists
- **WHEN** the job service receives `confirm_dispatch` or `reject_dispatch` for that job
- **THEN** it returns `ok: false` with code `not_found` and writes no S3 object


<!-- @trace
source: 01-add-job-service-write-operations
updated: 2026-12-16
code:
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/data_models.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/storage/s3.py
  - apps/backend/uv.lock
  - contracts/job/README.md
  - contracts/job/cases.json
  - contracts/job/operations.json
  - infra/README.md
tests:
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_job_operation_contracts.py
  - apps/backend/tests/test_job_service_writes.py
-->

---
### Requirement: The job service lets one worker claim a job

The job service SHALL accept `{"op": "claim", "job_id": <non-empty string>, "claim_token": <lowercase UUID>, "request_id": <non-empty string>, "parser": <"ai" or "regular">}` and SHALL decide in this order: a missing job returns `not_found`; a stored `parser` that differs from the request returns `conflict` with `field: "parser"`, and a stored job without a `parser` field differs from every request; a job whose `status` is not `processing` returns `not_processing` with `status`, the stored status when it is a string and `null` otherwise; a job whose `expires_at` is not an integer returns `malformed`; a job whose `expires_at` is at or before the current time SHALL be changed to `failed` with the timeout result through a conditional write and returns `expired`; a job whose `worker_claimed_at` is not `null` returns `{"ok": true, "job": <stored job>}` without a write when its `worker_claim_token` equals the request's `claim_token`, and returns `already_claimed` otherwise; any other job SHALL get `worker_claimed_at` and `updated_at` set to the current time, `worker_claim_token` set to the request's `claim_token`, and `worker_request_id` set to the request's `request_id` through a conditional write, and the operation returns `{"ok": true, "job": <claimed job>}`. A conditional write that loses to another write SHALL be decided again after reading the job, at most 3 attempts in total, before the operation returns `unavailable`. The messages SHALL be `任務已經結束` for `not_processing`, `任務已被其他 worker 認領` for `already_claimed`, and `任務已逾期` for `expired`, each with `retryable: false`.

#### Scenario: Claim a job once

- **GIVEN** the stored AI job `00000000-0000-4000-8000-000000000010` listed below, with `created_at` `1900000000` and `expires_at` `1900000480`
- **WHEN** the job service receives `claim` for it with the listed claim token, `request_id` `r-2`, and `parser: "ai"` at the listed time
- **THEN** it returns the listed result, and the stored job ends as listed

##### Example: Claim outcomes

Token A is `00000000-0000-4000-8000-0000000000a1` and token B is `00000000-0000-4000-8000-0000000000b2`.

| Stored job | Token | Current time | Result | Stored job afterwards |
| --- | --- | --- | --- | --- |
| `processing`, `worker_claimed_at` `null` | A | `1900000010` | `ok: true` | `worker_claimed_at` and `updated_at` `1900000010`, `worker_claim_token` A, `worker_request_id` `r-2` |
| `processing`, claimed with token A at `1900000010` | A | `1900000020` | `ok: true` with the stored job | unchanged |
| `processing`, claimed with token A at `1900000010` | B | `1900000020` | `already_claimed` | unchanged |
| `processing`, `worker_claimed_at` `1900000010` without `worker_claim_token` | A | `1900000020` | `already_claimed` | unchanged |
| `completed` | A | `1900000020` | `not_processing` with `status: "completed"` | unchanged |
| `processing`, `worker_claimed_at` `null` | A | `1900000480` | `expired` | `failed`, `updated_at` `1900000480`, `result.errors` `["AI 解析逾時，請重新提交文章。"]`, `result.elapsed_time` `480` |
| `processing`, claimed with token B | A | `1900000500` | `expired` | `failed` with the timeout result, `result.elapsed_time` `500` |
| job without a `parser` field, `processing` | A | `1900000010` | `conflict` with `field: "parser"` | unchanged |

#### Scenario: Claim a regular job

- **GIVEN** the stored job `00000000-0000-4000-8000-000000000011` listed below, `processing` with `worker_claimed_at` `null`, `created_at` `1900000000`, and `expires_at` `1900000480`
- **WHEN** the job service receives `claim` for it with token A, `request_id` `r-3`, and the listed `parser` at time `1900000010`
- **THEN** it returns the listed result, and the stored job ends as listed

##### Example: Claims of regular jobs

| Stored job | Request `parser` | Result | Stored job afterwards |
| --- | --- | --- | --- |
| `parser: "regular"` | `regular` | `ok: true` | `worker_claimed_at` and `updated_at` `1900000010`, `worker_claim_token` A, `worker_request_id` `r-3` |
| no `parser` field | `regular` | `conflict` with `field: "parser"` | unchanged |
| `parser: "regular"` | `ai` | `conflict` with `field: "parser"` | unchanged |
| `parser: "ai"` | `regular` | `conflict` with `field: "parser"` | unchanged |


<!-- @trace
source: remove-legacy-job-branches
updated: 2026-12-19
code:
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/jobs/submission.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/storage/s3.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - contracts/job/README.md
  - contracts/job/cases.json
  - contracts/job/operations.json
  - infra/README.md
  - infra/photo-resources.yaml
tests:
  - apps/backend-go/job_service_client_test.go
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_job_operation_contracts.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_workers.py
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: The job service stores claimed results

The job service SHALL accept `{"op": "complete", "job_id": <non-empty string>, "claim_token": <lowercase UUID>, "result": <JSON object>}` and `{"op": "fail", "job_id": <non-empty string>, "claim_token": <lowercase UUID>}` carrying exactly one of `result` as a JSON object and `timed_out: true`, from synchronous and asynchronous invocations alike, and SHALL decide in this order: a missing job returns `not_found`; a job whose `status` is not `processing` returns `not_processing` with `status`; a job whose `worker_claim_token` differs from the request's `claim_token` returns `claim_mismatch` with the message `任務不是由這個認領代號認領` and `retryable: false`; a job whose `expires_at` is not an integer returns `malformed`; a job whose `expires_at` is at or before the current time SHALL be changed to `failed` with the timeout result through a conditional write and returns `expired`; any other job SHALL get `status` `completed` for `complete` or `failed` for `fail`, `result` set to the request's `result`, or to the timeout result when `fail` carries `timed_out: true`, and `updated_at` set to the current time through a conditional write, and the operation returns `{"ok": true, "job": <stored job>}`. A conditional write that loses to another write SHALL be decided again after reading the job, at most 3 attempts in total; when the last attempt also loses, the invocation SHALL end as a function error so that Lambda retries an asynchronous event. For every outcome other than success, the job service SHALL print one log line `{"event": "job_result_ignored", "op": <op>, "job_id": <job_id>, "reason": <code>}` that `DEBUG_MODE` does not control; when the code is `not_processing`, the line SHALL also carry `status` with the stored status, or `null` when that status is not a string, and for any other code it SHALL NOT carry `status`. When the code is `not_processing`, `claim_mismatch`, or `expired`, the line SHALL also carry `parser` with the `parser` of the stored job, or `null` when the stored job has no `parser` or its `parser` is not a string; for any other code it SHALL NOT carry `parser`. The answer to the request SHALL NOT change because of this field. A `bad_request` answer to an event whose `op` is `complete` or `fail` SHALL also print that line with `reason: "bad_request"`, with `job_id` only when the event's `job_id` is a string. When `complete` or `fail` ends as a function error, whether because the last conditional write also loses or because of any other exception, the job service SHALL first print one log line `{"event": "job_result_failed", "op": <op>, "job_id": <job_id>, "error_type": <the exception class name>}` that `DEBUG_MODE` does not control, with `job_id` only when the event's `job_id` is a string, SHALL then let the same exception propagate, and SHALL NOT print `job_result_ignored` for that invocation; other operations SHALL print neither line. These operations SHALL NOT replace a `completed` or `failed` job.

#### Scenario: Store a claimed worker result

- **GIVEN** the stored AI job `00000000-0000-4000-8000-000000000010` listed below, with `created_at` `1900000000` and `expires_at` `1900000480`
- **WHEN** the job service receives the listed request at the listed time
- **THEN** it returns the listed result, the stored job ends as listed, and it prints a `job_result_ignored` line exactly when the listed reason is not "none", carrying the listed `status` when one is listed and `parser: "ai"` when the listed reason is `not_processing`, `claim_mismatch`, or `expired`

##### Example: Result outcomes

Token A is `00000000-0000-4000-8000-0000000000a1` and token B is `00000000-0000-4000-8000-0000000000b2`. Result R is `{"total_images": 2, "successful_downloads": 2, "failure_downloads": 0, "image_urls": ["https://blogfiles.pstatic.net/fixture/a.jpg?type=w3840", "https://blogfiles.pstatic.net/fixture/b.jpg?type=w3840"], "errors": [], "elapsed_time": 42.5}`.

| Stored job | Request | Current time | Result | Stored job afterwards | Logged reason |
| --- | --- | --- | --- | --- | --- |
| `processing`, claimed with token A | `complete`, token A, result R | `1900000300` | `ok: true` | `completed`, `result` R, `updated_at` `1900000300` | none |
| `processing`, claimed with token A | `fail`, token A, result with `errors` `["服務暫時無法解析這篇文章，請稍後再重新提交。"]` | `1900000300` | `ok: true` | `failed` with that result, `updated_at` `1900000300` | none |
| `processing`, claimed with token A | `fail`, token A, `timed_out: true` | `1900000460` | `ok: true` | `failed`, `result.errors` `["AI 解析逾時，請重新提交文章。"]`, `result.elapsed_time` `460` | none |
| `processing`, claimed with token A | `complete`, token A, result R | `1900000480` | `expired` | `failed` with the timeout result, `result.elapsed_time` `480` | `expired` |
| `completed` with result R, claimed with token A | `complete`, token A, result R | `1900000310` | `not_processing` with `status: "completed"` | unchanged | `not_processing` with `status: "completed"` |
| `processing`, claimed with token A | `complete`, token B, result R | `1900000300` | `claim_mismatch` | unchanged | `claim_mismatch` |
| `processing`, `worker_claimed_at` `null` | `fail`, token A, `timed_out: true` | `1900000300` | `claim_mismatch` | unchanged | `claim_mismatch` |
| no job | `complete`, token A, result R | `1900000300` | `not_found` | no job | `not_found` |

#### Scenario: Let Lambda retry a contended result

- **GIVEN** a `processing` AI job claimed with token A whose 3 conditional writes in a row lose to writes that keep it `processing` and claimed with token A
- **WHEN** the job service receives `complete` with token A
- **THEN** the invocation ends as a function error, the stored job is still `processing`, and the job service prints exactly one `job_result_failed` line with `op: "complete"`, the job's `job_id`, and `error_type: "JobConflictError"`, and no `job_result_ignored` line

#### Scenario: Log a result that arrives after a status query failed the job

- **GIVEN** the stored AI job `00000000-0000-4000-8000-000000000010` is `processing`, claimed with token A, with `created_at` `1900000000` and `expires_at` `1900000480`
- **WHEN** the job service answers `GET /api/jobs/{job_id}` for that job at `1900000485`, and then receives `complete` with token A and result R at `1900000500`
- **THEN** the status query returns HTTP 500 with `status: "failed"` and changes the job to `failed` with the timeout result and `result.elapsed_time` `485`, prints no `job_result_ignored` or `job_result_failed` line, the `complete` returns `not_processing` with `status: "failed"` and leaves the job unchanged, and the job service prints one `job_result_ignored` line with `op: "complete"`, `reason: "not_processing"`, `status: "failed"`, and `parser: "ai"`

#### Scenario: Log the parser of an ignored result

- **GIVEN** the listed stored job, token A `00000000-0000-4000-8000-0000000000a1`, and result R of the scenario "Store a claimed worker result"
- **WHEN** the job service receives `complete` with token A and result R at the listed time
- **THEN** it prints one `job_result_ignored` line with `op: "complete"` and the listed fields, and no other field than `event`, `op`, `job_id`, and those

##### Example: Logged parser

| Stored job | Current time | Logged fields |
| --- | --- | --- |
| `processing` regular job with `parser: "regular"`, claimed with token A, `expires_at` `1900000480` | `1900000480` | `reason: "expired"`, `parser: "regular"` |
| `failed` job without `parser`, created by the photo function before this change | `1900000300` | `reason: "not_processing"`, `status: "failed"`, `parser: null` |
| `processing` regular job with `parser: "regular"`, claimed with token B `00000000-0000-4000-8000-0000000000b2` | `1900000300` | `reason: "claim_mismatch"`, `parser: "regular"` |
| no job | `1900000300` | `reason: "not_found"` |


<!-- @trace
source: remove-unused-job-service-get
updated: 2026-12-19
code:
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/router.py
  - apps/backend/src/storage/s3.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - contracts/job/README.md
  - contracts/job/cases.json
  - contracts/job/operations.json
  - infra/README.md
  - infra/photo-resources.yaml
tests:
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_http_helpers.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_operation_contracts.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_workers.py
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: Job service operations have shared examples

The repository SHALL keep `contracts/job/operations.json` as `{"examples": [...]}`, where each example has a unique `name`, the `op`, `now` as a UTC Unix second, `stored` as the job document before the call or `null` when no job exists, `request`, `response`, and `stored_after` as the job document after the call or `null` when no job exists. The Backend CI SHALL run every example against the job service entry with an in-memory S3 that holds `stored` and with the time fixed at `now`, and SHALL fail when the response or the stored job afterwards differs from the example. Every write operation and every code that the write-operation requirements list SHALL appear in at least one example, except `unavailable`, which needs writes that keep losing and is therefore tested outside the shared examples; the CI SHALL fail when an operation or code is missing. `contracts/job/cases.json` SHALL include a job that `claim` wrote, with `worker_claim_token` and `worker_request_id`. `save_extraction_log`, and `create` and `claim` with `parser: "regular"`, SHALL each appear in at least one example. The Go job service client test SHALL check every example whose request the Go client can send, and SHALL name every other example in an explicit list of examples it does not send, so that an example added to the file fails the Go test until it is given an expectation or added to that list.

#### Scenario: Check the job service against the shared examples

- **WHEN** the backend test suite runs
- **THEN** every example in `contracts/job/operations.json` returns its `response` and leaves its `stored_after`

#### Scenario: Require an example for every operation and code

- **GIVEN** `contracts/job/operations.json` has no example whose `op` is `claim`
- **WHEN** the backend test suite runs
- **THEN** the shared example test fails and names `claim`

#### Scenario: Make the Go test decide about a new example

- **GIVEN** an example named `save_extraction_log_saved` is added to `contracts/job/operations.json`
- **WHEN** the Go test suite runs before that name has an expectation or is in the list of examples the Go client does not send
- **THEN** the Go shared example test fails and names `save_extraction_log_saved`


<!-- @trace
source: 02-accept-regular-jobs-in-job-service
updated: 2026-12-18
code:
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/data_models.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/jobs/submission.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/storage/s3.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - contracts/job/README.md
  - contracts/job/cases.json
  - contracts/job/operations.json
  - infra/README.md
  - infra/photo-resources.yaml
tests:
  - apps/backend-go/job_service_client_test.go
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_job_operation_contracts.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_workers.py
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: The job service stores the extraction log

The job service SHALL accept `{"op": "save_extraction_log", "job_id": <non-empty string>, "claim_token": <lowercase UUID>, "logs": <JSON array>}`, which the extraction worker that claimed the job sends synchronously, and SHALL decide in this order: a missing job returns `not_found`; a job whose `worker_claim_token` differs from the request's `claim_token`, including a job that no worker claimed and a claim recorded without a token, returns `claim_mismatch`; any other job SHALL get the object `jobs/{job_id}/{job_id}_logs.json` written with `{"job_id": <job_id>, "logs": <the request's logs>}`, replacing an earlier log of that job, and the operation SHALL return `{"ok": true}`. The operation SHALL NOT change the job document and SHALL NOT depend on the job's status or deadline, because the worker saves its log after it has sent the result and after the deadline handling. The elements of `logs` SHALL be stored as given. A `claim_token` that is not a lowercase UUID, or a `logs` value that is not a JSON array, SHALL return `bad_request` without reading or writing any S3 object. An S3 error SHALL end the invocation as a function error.

#### Scenario: Save the log of the worker that claimed the job

- **GIVEN** the stored job `00000000-0000-4000-8000-000000000011` listed below and no log object for it
- **WHEN** the job service receives `{"op": "save_extraction_log", "job_id": "00000000-0000-4000-8000-000000000011", "claim_token": <token A>, "logs": [{"timestamp": 1900000020.5, "message": "開始擷取"}]}`
- **THEN** it returns the listed result, the log object ends as listed, and the job document is unchanged

##### Example: Log saving outcomes

Token A is `00000000-0000-4000-8000-0000000000a1` and token B is `00000000-0000-4000-8000-0000000000b2`.

| Stored job | Result | Log object afterwards |
| --- | --- | --- |
| `processing`, claimed with token A | `{"ok": true}` | `{"job_id": "00000000-0000-4000-8000-000000000011", "logs": [{"timestamp": 1900000020.5, "message": "開始擷取"}]}` |
| `completed`, claimed with token A | `{"ok": true}` | same as above |
| `failed` with the timeout result, claimed with token A, `expires_at` in the past | `{"ok": true}` | same as above |
| `processing`, claimed with token B | `claim_mismatch` | none |
| `processing`, `worker_claimed_at` `null` | `claim_mismatch` | none |
| no job | `not_found` | none |

#### Scenario: Replace an earlier log

- **GIVEN** a `completed` job claimed with token A and a log object for it with one entry
- **WHEN** the job service receives `save_extraction_log` for that job with token A and two entries
- **THEN** it returns `{"ok": true}`, and the log object holds exactly the two new entries


<!-- @trace
source: 02-accept-regular-jobs-in-job-service
updated: 2026-12-18
code:
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/data_models.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/jobs/submission.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - contracts/job/README.md
  - contracts/job/operations.json
  - infra/README.md
  - infra/photo-resources.yaml
tests:
  - apps/backend-go/job_service_client_test.go
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_job_operation_contracts.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_workers.py
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: The job service accepts regular job submissions

When the job service receives an HTTP API event whose `routeKey` is `POST /api/photos`, it SHALL handle a regular job submission with the request rules, messages, and response codes of the Go backend's `POST /api/photos/agent`, except where this requirement says otherwise. It SHALL check the request in this order and answer the first failure with HTTP 400 and the listed `error` followed by `（錯誤代碼：<value>）` for the code that the `photo-jobs` requirement "Photo job submissions name the reason for a rejected request with an error code" assigns to that failure, without calling any job service operation and without invoking any Lambda function:

1. The body SHALL NOT be marked `isBase64Encoded` (2003), SHALL be present and non-empty (2001), SHALL be encodable in UTF-8 (2017), SHALL be at most 16384 bytes in UTF-8 (2002), SHALL pass `request_body.inspect_request_body` with repeated member names rejected and numbers read as exact decimals (2011, 2012, 2017, 2013, or 2014 by the reason it reports), so that a member name repeated within any JSON object fails whether or not the repeated values are equal, SHALL have no member other than `blog_url` (2015), and its `blog_url`, when present, SHALL be a string or `null` (2016). A failure returns `這次送出的內容無法處理，請重新整理頁面後再試一次。`.
2. `blog_url` SHALL pass `blog_url.normalize_blog_url`. A missing or `null` value (2021) and a failing value (2022) return `請貼上單篇 Naver 部落格文章的網址。`.
3. Exactly one header whose name equals `Idempotency-Key` without regard to letter case SHALL be present, and its value with surrounding whitespace removed SHALL be a UUID in the 8-4-4-4-12 form, in either letter case, whose version digit is `1` to `8` and whose variant digit is `8`, `9`, `a`, or `b` in either letter case. A failure returns `這次送出的內容無法處理，請重新整理頁面後再試一次。`, with 2031 when the number of such headers is not one and 2032 otherwise. The lower-case form of that UUID is the `job_id`.

The job service SHALL then read its `EXTRACTION_FUNCTION_NAME` environment variable; a missing or empty value SHALL end the invocation as a function error before any job service operation. It SHALL call `create` through the same internal request handling that other callers use, with `{"op": "create", "job_id": <job_id>, "blog_url": <the normalized URL>, "parser": "regular"}`, and SHALL answer by the result:

- `next: "dispatch"`: dispatch the extraction worker and answer by the dispatch outcome.
- `next: "accepted"`: HTTP 202 with `{"job_id": <job_id>, "status": "processing"}`, without dispatching.
- `next: "failed"`: HTTP 500 with `{"error": <message>}`, where the message is the first non-blank string in the job's `result.errors`, otherwise the job's `result.error` when it is a non-blank string, otherwise `照片擷取失敗，請稍後再重新提交。`.
- `conflict` with `field: "parser"`: HTTP 409 with `{"error": "這次送出與先前的請求衝突，請重新送出一次。"}`.
- `conflict` with `field: "blog_url"`: HTTP 409 with `{"error": "這次送出與先前另一篇文章的請求衝突，請重新送出一次。"}`.
- any other error code: HTTP 503 with `{"error": "服務暫時忙碌，請稍後再試一次。"}`.

To dispatch, the job service SHALL invoke the function named by `EXTRACTION_FUNCTION_NAME` exactly once, with `InvocationType: "Event"`, with the AWS SDK's own retries turned off, and with the payload `{"_async_worker": true, "_worker_type": "photos", "job_id": <job_id>}`; the worker reads the article URL from the job it claims. The outcome SHALL be classified as follows: an answer with HTTP status 202 is confirmed; an AWS error whose HTTP status is 400, 403, 404, or 413 is definitely rejected; every other outcome, including a timeout, a connection error, throttling (HTTP 429), a function update conflict (HTTP 409), a service error, an answer with a status other than 202, and any exception that the invocation itself raises, is unknown. A confirmed dispatch SHALL be answered with HTTP 202, `job_id`, and `status: "processing"`, and the job service SHALL NOT call `confirm_dispatch`: a regular job counts as accepted only when a worker claims it, and `claim` turns a repeated dispatch into `already_claimed`. When `create` answered with `created: true`, a definitely rejected dispatch SHALL be followed by `reject_dispatch` for the job and answered by its `next` in the way `create`'s `accepted` and `failed` are answered, or with HTTP 503 when it returns an error. When `create` answered with `created: false`, an earlier request with the same key already reached `next: "dispatch"` and that earlier dispatch can already be queued, so a definitely rejected dispatch proves nothing about it: the job service SHALL answer it like an unknown outcome, with HTTP 503 and `{"error": "服務暫時忙碌，請稍後再試一次。"}`, SHALL NOT call `reject_dispatch` or any other job service operation for it, and SHALL leave the job `processing`. An unknown outcome SHALL be answered with HTTP 503 and SHALL leave the job `processing`, so that the same `Idempotency-Key` sent again dispatches the job again.

Each HTTP 400 and 409 response, and each HTTP 503 response other than the ones for an unknown dispatch outcome and for a definitely rejected dispatch of a repeated submission, SHALL be accompanied by exactly one `submit_rejected` line printed with `helper.log_event`, whatever the value of `DEBUG_MODE`, with `http_status`, the listed `reason`, `error_code` and `error_meaning` for an HTTP 400 from the request checks, `job_id` once the request has passed the checks, and `job_service_operation` and `job_service_outcome` when the reason is `job_service_rule_error`. Each dispatch that is not confirmed SHALL be accompanied by exactly one `dispatch_failure` line with `job_id`, `failure_kind` (`rejected` or `outcome_unknown`), `error_type`, and, when the AWS error has them, `error_code` and `error_http_status`; a definitely rejected dispatch of a repeated submission SHALL carry `failure_kind: "rejected"`. The job service SHALL print that line as soon as the dispatch fails, before it calls `reject_dispatch` or answers, so that the line is printed even when `reject_dispatch` then ends the invocation as a function error. The event names, field names, and reason values SHALL be the ones the Go backend uses for the same situation, and no line SHALL contain the submitted URL, a function name or ARN, or an account ID. Every response of this route SHALL carry the headers that `response_builder.build_response` adds to every API response and SHALL NOT carry `Cache-Control`. The route SHALL read and write S3 objects only through `create` and `reject_dispatch`. Any other error outside the dispatch, such as an S3 error, SHALL end the invocation as a function error.

#### Scenario: Accept a new regular submission

- **GIVEN** no job `00000000-0000-4000-8000-000000000011` exists and `EXTRACTION_FUNCTION_NAME` names the photo function
- **WHEN** the job service receives `POST /api/photos` with the body `{"blog_url": "https://m.blog.naver.com/fixture-user/225000000011"}` and the header `Idempotency-Key: 00000000-0000-4000-8000-000000000011`, and the dispatch is answered with HTTP 202
- **THEN** the response is HTTP 202 with `{"job_id": "00000000-0000-4000-8000-000000000011", "status": "processing"}`, the stored job has `parser: "regular"`, `blog_url` `https://blog.naver.com/fixture-user/225000000011`, and `dispatch_confirmed_at` `null`, and the photo function was invoked once with `InvocationType: "Event"` and `{"_async_worker": true, "_worker_type": "photos", "job_id": "00000000-0000-4000-8000-000000000011"}`

#### Scenario: Reject a request that fails the checks

- **GIVEN** no stored jobs
- **WHEN** the job service receives `POST /api/photos` with a listed body and header
- **THEN** the response is HTTP 400 with the listed `error`, no S3 object is read or written, no Lambda function is invoked, and one `submit_rejected` line with `reason: "invalid_request"` and the `error_code` and `error_meaning` of the code at the end of that `error` is printed

##### Example: Rejected submission requests

The valid key is `00000000-0000-4000-8000-000000000011`; the article URL is `https://blog.naver.com/fixture-user/225000000011`.

| Body | `Idempotency-Key` header | `error` |
| --- | --- | --- |
| `{"action": "download", "blog_url": <article URL>}` (a page older than Web 1.9.0) | none | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2015）` |
| `{"action": "status", "job_id": "00000000-0000-4000-8000-000000000011"}` | none | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2015）` |
| no body | the valid key | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2001）` |
| `{"blog_url": 123}` | the valid key | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2016）` |
| `{"blog_url": <article URL>, "blog_url": "https://blog.naver.com/fixture-user/225000000099"}` | the valid key | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2014）` |
| `{"blog_url": <article URL>, "blog_url": <article URL>}` | the valid key | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2014）` |
| `{"blog_url": <article URL>}` marked `isBase64Encoded` | the valid key | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2003）` |
| `{"blog_url": <article URL>, "note": "` followed by 16400 `a` characters and `"}` | the valid key | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2002）` |
| `{}` | the valid key | `請貼上單篇 Naver 部落格文章的網址。（錯誤代碼：2021）` |
| `{"blog_url": null}` | the valid key | `請貼上單篇 Naver 部落格文章的網址。（錯誤代碼：2021）` |
| `{"blog_url": "https://blog.naver.com/fixture-user"}` | none | `請貼上單篇 Naver 部落格文章的網址。（錯誤代碼：2022）` |
| `{"blog_url": <article URL>}` | none | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2031）` |
| `{"blog_url": <article URL>}` | `not-a-uuid` | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2032）` |
| `{"blog_url": <article URL>}` | `00000000-0000-0000-8000-000000000011` (version `0`) | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2032）` |
| `{"blog_url": <article URL>}` | both `Idempotency-Key` and `idempotency-key` | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2031）` |

#### Scenario: Answer a repeated submission from the stored job

- **GIVEN** the stored job `00000000-0000-4000-8000-000000000011` listed below with `created_at` `1900000000` and `expires_at` `1900000480`
- **WHEN** the job service receives `POST /api/photos` with that key and the listed `blog_url` at time `1900000100`, and any dispatch is answered with HTTP 202
- **THEN** the response is the listed one, and the photo function is invoked as many times as listed

##### Example: Repeated submissions

| Stored job | Submitted `blog_url` | Response | Dispatches |
| --- | --- | --- | --- |
| regular, `processing`, `worker_claimed_at` `null` | `https://blog.naver.com/fixture-user/225000000011` | HTTP 202 with `job_id` and `status: "processing"` | 1 |
| regular, `processing`, claimed by a worker | `https://blog.naver.com/fixture-user/225000000011` | HTTP 202 with `job_id` and `status: "processing"` | 0 |
| regular, `completed` | `https://blog.naver.com/fixture-user/225000000011` | HTTP 202 with `job_id` and `status: "processing"` | 0 |
| regular, `failed` with `result.errors` `["找不到文章中的照片"]` | `https://blog.naver.com/fixture-user/225000000011` | HTTP 500 with `{"error": "找不到文章中的照片"}` | 0 |
| regular, `failed` with `result` `{"error": "瀏覽器啟動失敗"}` | `https://blog.naver.com/fixture-user/225000000011` | HTTP 500 with `{"error": "瀏覽器啟動失敗"}` | 0 |
| regular, `processing` | `https://blog.naver.com/fixture-user/225000000099` | HTTP 409 with `{"error": "這次送出與先前另一篇文章的請求衝突，請重新送出一次。"}` | 0 |
| AI, `processing` | `https://blog.naver.com/fixture-user/225000000011` | HTTP 409 with `{"error": "這次送出與先前的請求衝突，請重新送出一次。"}` | 0 |

#### Scenario: Answer by the dispatch outcome

- **GIVEN** no job `00000000-0000-4000-8000-000000000011` exists
- **WHEN** the job service receives a valid submission with that key and the dispatch ends as listed
- **THEN** the response, the stored job, and the log lines are as listed

##### Example: Dispatch outcomes

| Dispatch | Response | Stored job | Log lines |
| --- | --- | --- | --- |
| answered with HTTP 202 | HTTP 202 | `processing`, `dispatch_confirmed_at` `null` | none |
| AWS error `AccessDeniedException` with HTTP 403 | HTTP 500 with `{"error": "服務暫時無法開始處理這篇文章，請稍後再重新提交。"}` | `failed` with the `reject_dispatch` result | one `dispatch_failure` with `failure_kind: "rejected"` |
| AWS error `TooManyRequestsException` with HTTP 429 | HTTP 503 with `{"error": "服務暫時忙碌，請稍後再試一次。"}` | `processing` | one `dispatch_failure` with `failure_kind: "outcome_unknown"` |
| AWS error `ResourceConflictException` with HTTP 409 | HTTP 503 with `{"error": "服務暫時忙碌，請稍後再試一次。"}` | `processing` | one `dispatch_failure` with `failure_kind: "outcome_unknown"` |
| read timeout | HTTP 503 with `{"error": "服務暫時忙碌，請稍後再試一次。"}` | `processing` | one `dispatch_failure` with `failure_kind: "outcome_unknown"` |

#### Scenario: Keep a repeated submission processing when its dispatch is definitely rejected

- **GIVEN** a stored regular job `00000000-0000-4000-8000-000000000011` that is `processing`, has `worker_claimed_at` `null`, has `blog_url` `https://blog.naver.com/fixture-user/225000000011`, and has `created_at` `1900000000` and `expires_at` `1900000480`
- **WHEN** the job service receives `POST /api/photos` with that key and that `blog_url` at time `1900000100`, and the dispatch ends with the listed AWS error
- **THEN** the response is HTTP 503 with `{"error": "服務暫時忙碌，請稍後再試一次。"}`, the stored job is unchanged and still `processing`, `reject_dispatch` is not called and no S3 object is written, standard output holds exactly one `dispatch_failure` line with `job_id` `00000000-0000-4000-8000-000000000011`, `failure_kind: "rejected"`, and the listed `error_code` and `error_http_status`, and no `submit_rejected` line is printed

##### Example: Definite rejections of a repeated dispatch

| AWS error | `error_code` | `error_http_status` |
| --- | --- | --- |
| `InvalidRequestContentException` with HTTP 400 | `InvalidRequestContentException` | `400` |
| `AccessDeniedException` with HTTP 403 | `AccessDeniedException` | `403` |
| `ResourceNotFoundException` with HTTP 404 | `ResourceNotFoundException` | `404` |
| `RequestTooLargeException` with HTTP 413 | `RequestTooLargeException` | `413` |

#### Scenario: Log a rejected dispatch before reject_dispatch fails

- **GIVEN** no job `00000000-0000-4000-8000-000000000011` exists, and every S3 read or write made after `create` has stored that job fails with `AccessDenied`
- **WHEN** the job service receives a valid submission with that key, and the dispatch ends with the AWS error `AccessDeniedException` with HTTP 403, so that the job service calls `reject_dispatch` and `reject_dispatch` raises the S3 error
- **THEN** the invocation ends as a function error, and standard output holds exactly one `dispatch_failure` line with `job_id` `00000000-0000-4000-8000-000000000011`, `failure_kind: "rejected"`, `error_code: "AccessDeniedException"`, and `error_http_status: 403`, printed before the error ends the invocation

#### Scenario: Log the reason of a rejected submission

- **WHEN** the job service answers a submission with a listed response
- **THEN** it prints exactly one `submit_rejected` line with the listed `reason`

##### Example: Rejection reasons

| Response | `reason` |
| --- | --- |
| HTTP 400 from the request checks | `invalid_request`, with `error_code` and `error_meaning` of the code at the end of the `error` |
| HTTP 409 for `conflict` with `field: "parser"` | `key_bound_to_other_job` |
| HTTP 409 for `conflict` with `field: "blog_url"` | `key_used_for_other_article` |
| HTTP 503 for `create` returning `unavailable` | `job_service_rule_error`, with `job_service_operation: "create"` and `job_service_outcome: "unavailable"` |

#### Scenario: Stop before creating a job when the worker is not configured

- **GIVEN** `EXTRACTION_FUNCTION_NAME` is not set
- **WHEN** the job service receives a valid submission
- **THEN** the invocation ends as a function error, no job is created, and no Lambda function is invoked


<!-- @trace
source: fix-go-submission-edge-cases
updated: 2026-12-20
code:
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/article.go
  - apps/backend-go/http.go
  - apps/backend-go/submission_error_codes.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/jobs/submission.py
  - apps/backend/src/request_body.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/submission_request_errors.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - contracts/job/README.md
  - contracts/job/operations.json
  - contracts/job/submission_request_errors.json
  - infra/README.md
  - infra/photo-resources.yaml
tests:
  - apps/backend-go/article_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/main_test.go
  - apps/backend-go/submission_error_codes_test.go
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_debug_output_scope.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_operation_contracts.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_submission_request_errors.py
  - apps/backend/tests/test_workers.py
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: Python callers log every job service call

Each invocation of the job service function made by Python's job service client (`jobs.client`), whether from the packaging service or from the extraction worker, SHALL print exactly one line with `helper.log_event`, whatever the value of `DEBUG_MODE`, as a JSON object with the same event and field names as the Go client's `job_service_call` record: `event` (`job_service_call`), `op` (the operation sent), `job_id` (present only when the request's `job_id` is a string), `outcome`, and `duration_ms` (the integer number of milliseconds from just before the invocation to just after its outcome is known). When the failure of an invocation carries an AWS error code or an HTTP status code, the line SHALL also carry `error_code` and `error_http_status`; otherwise it SHALL NOT carry these fields. `outcome` SHALL be one of:

- `ok`: a synchronous invocation returned `ok: true`.
- `queued`: Lambda accepted an asynchronous invocation (`InvocationType: "Event"`).
- the error code of the job service's answer, such as `not_found` or `already_claimed`, when a synchronous invocation returned `ok: false` with a recognized code.
- `throttled`: Lambda refused the invocation because the job service has no concurrency left.
- `function_error`: the job service ended with a function error.
- `not_json_object`: the response is not a JSON object.
- `malformed_response`: the response is a JSON object that does not have the expected shape.
- `unknown_error_code`: the response carries an error code that the caller does not recognize.
- `request_too_large`: the request was not sent because it is longer than the limit of the invocation type.
- `timeout`: connecting to Lambda or reading its answer timed out.
- `connection_error`: the Lambda service could not be reached.
- `invoke_error`: any other AWS error.

Each invocation that the caller sends SHALL print its own line, so a `claim` that the worker sends again with the same token prints a second line. Retries that the AWS SDK makes inside one invocation, such as the second attempt of an asynchronous `complete` or `fail`, belong to that invocation and SHALL NOT print another line. The line SHALL NOT contain the request's `result`, `logs`, `blog_url`, `claim_token`, the function name or ARN, or the text of an error message.

#### Scenario: Log each job service call of the extraction worker

- **GIVEN** a stored `processing` regular job and an extraction that returns 2 image URLs
- **WHEN** the extraction worker runs for that job
- **THEN** standard output holds, in order, one `job_service_call` line with `op: "claim"` and `outcome: "ok"`, one with `op: "complete"` and `outcome: "queued"`, and one with `op: "save_extraction_log"` and `outcome: "ok"`, each with the job's `job_id` and an integer `duration_ms`

#### Scenario: Log the outcome of a failed call

- **WHEN** the extraction worker or the packaging service invokes the job service and the invocation ends in the listed way
- **THEN** the `job_service_call` line for it has the listed `outcome`

##### Example: Call outcomes

| Invocation ends | `outcome` |
| --- | --- |
| `claim` returns the code `already_claimed` | `already_claimed` |
| `get_packageable` returns the code `not_ready` | `not_ready` |
| Lambda refuses the invocation with `TooManyRequestsException` | `throttled`, with `error_code: "TooManyRequestsException"` and `error_http_status: 429` |
| the response reports `FunctionError: "Unhandled"` | `function_error` |
| the response is the JSON text `[]` | `not_json_object` |
| the response is `{"ok": true}` without `job` for `claim` | `malformed_response` |
| the response carries the code `teapot` | `unknown_error_code` |
| the `complete` request is 262145 bytes long | `request_too_large`, and no invocation is made |
| the read times out | `timeout` |
| Lambda refuses the invocation with `AccessDeniedException` | `invoke_error`, with `error_code: "AccessDeniedException"` and `error_http_status: 403` |

<!-- @trace
source: 03-move-extraction-worker-to-job-service
updated: 2026-12-18
code:
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/routes/photos.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - infra/README.md
  - infra/photo-resources.yaml
tests:
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_workers.py
  - infra/contract/shared/photo_resources_test.go
-->
