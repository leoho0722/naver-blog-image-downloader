# backend-job-service Specification

## Purpose

The job service is a Python Lambda function that reads job documents under `jobs/` on behalf of other functions and settles expired jobs while doing so. It answers synchronous internal requests, so that functions other than the photo function never read or write job storage themselves.

## Requirements

### Requirement: The job service answers internal requests

Each environment SHALL run a job service function separate from the photo function and the packaging service function. The job service SHALL accept a synchronous Lambda invocation whose event is a JSON object with an `op` field and SHALL return a JSON object. For `{"op": "get", "job_id": <non-empty string>}` it SHALL apply the rules of the photo function's status query to that job, including settling an expired `processing` job, AI or regular, to `failed` before answering. For `{"op": "get_packageable", "job_id": <non-empty string>}` it SHALL apply the same settling first and SHALL answer with the job only when the job's status after settling is `completed`. A successful request SHALL return `{"ok": true, "job": <job document>}`, where `<job document>` is the stored job document after settling, unchanged in shape. A rule failure SHALL return `{"ok": false, "error": {"code": <code>, "message": <message>, "retryable": <boolean>}}` with the code, message, and `retryable` listed below: `not_found` (`任務不存在`, `false`) when the job does not exist, also when it disappears while being settled; `not_ready` (`任務尚未完成或已失敗，不能打包`, `false`) only for `get_packageable` when the job is not `completed`; `malformed` (`任務資料格式錯誤`, `false`) when the AI fields of the job cannot be parsed; and `unavailable` (`任務狀態更新發生競爭，請稍後重試。`, `true`) only for `get` when 3 conditional writes in a row that settle an expired job fail and the job read after the last attempt is still expired. A `not_ready` error SHALL also carry `status`, the stored status when it is a string and `null` otherwise, and `is_ai`, which is `true` exactly when the job's `parser` is `"ai"`. When those 3 conditional writes fail during `get_packageable`, the job service SHALL read the stored job once more and SHALL return `not_ready` with that job's stored status. An event that is not an object, has no `op` or an `op` other than `get` and `get_packageable`, or lacks `job_id` as a non-empty string SHALL return the code `bad_request` with the message `無法辨識的任務服務請求` and `retryable: false` without reading or writing any S3 object. Any other error SHALL end the invocation as a function error. The job service SHALL NOT start a background worker and SHALL NOT invoke any Lambda function.

#### Scenario: Return a job from the job service

- **GIVEN** the stored job listed below
- **WHEN** the job service receives the listed operation for that job
- **THEN** it returns `ok: true` with the listed job, and the stored job ends as listed

##### Example: Successful job service requests

| Stored job | Operation | Returned `job` | Stored job afterwards |
| --- | --- | --- | --- |
| `completed` regular job with 2 image URLs | `get_packageable` | equal to the stored document | unchanged |
| `completed` AI job with 2 image URLs | `get_packageable` | equal to the stored document, with `parser: "ai"` | unchanged |
| `processing` regular job whose deadline is 10 seconds away | `get` | `status: "processing"` | unchanged |
| `processing` regular job whose deadline has passed | `get` | `status: "failed"`, `result.errors` is `["照片擷取逾時，請重新提交文章。"]` | `failed` with the same result |

#### Scenario: Report a rule failure as an error code

- **GIVEN** the stored state listed below
- **WHEN** the job service receives the listed operation
- **THEN** it returns `ok: false` with the listed code, message, `retryable`, and extra fields, and the stored job ends as listed

##### Example: Error codes

| Stored state | Operation | `code` | `message` | `retryable` | Extra fields | Stored job afterwards |
| --- | --- | --- | --- | --- | --- | --- |
| no job `missing` | `get` for `missing` | `not_found` | `任務不存在` | `false` | none | none |
| no job `missing` | `get_packageable` for `missing` | `not_found` | `任務不存在` | `false` | none | none |
| `processing` regular job whose deadline is 10 seconds away | `get_packageable` | `not_ready` | `任務尚未完成或已失敗，不能打包` | `false` | `status: "processing"`, `is_ai: false` | unchanged |
| `failed` AI job | `get_packageable` | `not_ready` | `任務尚未完成或已失敗，不能打包` | `false` | `status: "failed"`, `is_ai: true` | unchanged |
| `processing` regular job whose deadline has passed | `get_packageable` | `not_ready` | `任務尚未完成或已失敗，不能打包` | `false` | `status: "failed"`, `is_ai: false` | `failed` with the timeout result |
| regular job whose `status` is `42` | `get_packageable` | `not_ready` | `任務尚未完成或已失敗，不能打包` | `false` | `status: null`, `is_ai: false` | unchanged |
| `processing` AI job whose `expires_at` is the string `"soon"` | `get` | `malformed` | `任務資料格式錯誤` | `false` | none | unchanged |
| `processing` AI job whose `expires_at` is the string `"soon"` | `get_packageable` | `malformed` | `任務資料格式錯誤` | `false` | none | unchanged |
| expired `processing` AI job whose 3 settling writes in a row lose to other writes that keep it `processing` and expired | `get` | `unavailable` | `任務狀態更新發生競爭，請稍後重試。` | `true` | none | `processing` |

#### Scenario: Reject an unrecognized request

- **GIVEN** any stored jobs
- **WHEN** the job service receives one of the events listed below
- **THEN** it returns `ok: false` with code `bad_request`, message `無法辨識的任務服務請求`, and `retryable: false`, reads or writes no S3 object, and invokes no Lambda function

##### Example: Unrecognized requests

| Event |
| --- |
| `{}` |
| `"get"` |
| `{"op": "create", "job_id": "j1"}` |
| `{"op": "get"}` |
| `{"op": "get_packageable", "job_id": ""}` |
| `{"op": "get", "job_id": 42}` |
| `{"_async_worker": true, "_worker_type": "photos", "job_id": "j1"}` |


<!-- @trace
source: split-job-service
updated: 2026-12-15
code:
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/packager/api.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/routes/photos.py
  - apps/backend/uv.lock
  - infra/README.md
  - infra/photo-resources.yaml
tests:
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_package_forwarding.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: The job service keeps collected log entries only for the current invocation

The job service entry (`job_service_app.lambda_handler`) SHALL empty the collected log, the module-level list that `helper.get_logs()` returns, at the start of every invocation, before it handles the event, whatever the event is. When an invocation returns or raises, the collected log SHALL hold only entries recorded during that invocation.

#### Scenario: Drop entries recorded before the invocation

- **GIVEN** the collected log holds an entry with the message `earlier-entry` recorded in the same process before the invocation
- **WHEN** the job service handles `{"op": "get", "job_id": "missing"}`
- **THEN** after it returns, `helper.get_logs()` contains no entry whose message is `earlier-entry`


<!-- @trace
source: split-job-service
updated: 2026-12-15
code:
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/packager/api.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/routes/photos.py
  - apps/backend/uv.lock
  - infra/README.md
  - infra/photo-resources.yaml
tests:
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_package_forwarding.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: The job service loads only job code

The job service entry and every module it imports, directly or indirectly, including imports written inside functions and the parent packages loaded with a submodule, SHALL NOT import the photo extraction package, the packaging package, the route package, or Playwright.

#### Scenario: Check the imports of the job service entry

- **WHEN** the architecture boundary tests read the import chain starting at the job service entry
- **THEN** the chain contains no module under `extraction`, `packager`, or `routes`, and no `playwright` import

<!-- @trace
source: split-job-service
updated: 2026-12-15
code:
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/packager/api.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/routes/photos.py
  - apps/backend/uv.lock
  - infra/README.md
  - infra/photo-resources.yaml
tests:
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_package_forwarding.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/shared/photo_resources_test.go
-->