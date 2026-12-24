# backend-job-service Specification

## Purpose

The job service is a Python Lambda function that owns the job documents under `jobs/`: it reads and writes them on behalf of other functions, settles expired jobs while doing so, and answers the job routes `POST /api/photos` and `GET /api/jobs/{job_id}`. It answers internal requests from the other functions, so that no other function reads or writes job storage itself.

## Requirements

### Requirement: The job service answers internal requests

每個環境 SHALL 有一個任務服務函式，和照片函式、打包服務函式分開。任務服務 SHALL 接受同步的 Lambda 呼叫，事件是帶 `op` 欄位的 JSON 物件，並 SHALL 回傳 JSON 物件。

**可以打包的任務**：收到 `{"op": "get_packageable", "job_id": <非空字串>}` 時，SHALL 先照需求「The job service answers the job status route」的方式收斂任務，也就是把逾期的 `processing` 任務（AI 或一般）改成 `failed`；收斂之後 `status` 是 `completed` 才 SHALL 回傳任務。

**回傳的形狀**：成功的請求 SHALL 回傳 `{"ok": true, "job": <任務文件>}`，其中任務文件是收斂之後保存的文件，形狀不變。規則失敗 SHALL 回傳 `{"ok": false, "error": {"code": <代號>, "message": <訊息>, "retryable": <布林值>}}`。`get_packageable` 的代號、訊息與 `retryable` 是：

- `not_found`（`任務不存在`，`false`）：任務不存在，包括收斂途中消失。
- `not_ready`（`任務尚未完成或已失敗，不能打包`，`false`）：任務不是 `completed`。這個錯誤 SHALL 另外帶 `status`（保存的狀態是字串時是它，否則是 `null`）與 `is_ai`（只有任務的 `parser` 是 `"ai"` 時是 `true`）。
- `malformed`（`任務資料格式錯誤`，`false`）：任務無法判斷，也就是任務是 `processing`（不論 `parser` 是什麼），而 `expires_at` 缺少、不是整數或是布林值。

`get_packageable` 收斂逾期任務的條件寫入連續 3 次失敗時，任務服務 SHALL 再讀一次保存的任務，並 SHALL 回傳帶那個狀態的 `not_ready`；`get_packageable` SHALL NOT 回傳 `unavailable`。

**HTTP API 事件**：`requestContext` 是物件、而且裡面的 `http` 也是物件的事件，SHALL 照需求「The job service answers the job status route」與「The job service accepts regular job submissions」回應，SHALL NOT 當成內部請求。

**無法辨識的請求**：其他事件符合下列任何一項時，SHALL 回傳代號 `bad_request`、訊息 `無法辨識的任務服務請求`、`retryable: false`，不讀寫任何 S3 物件：

- 不是物件。
- 沒有 `op`，或 `op` 不是 `get_packageable`、`create`、`confirm_dispatch`、`reject_dispatch`、`claim`、`complete`、`fail`、`save_extraction_log` 其中之一。`op` 是 `get` 也算：任務服務沒有 `get` 操作，任務狀態路由在任務服務裡直接讀取任務，不經過內部請求。
- `op` 是 `get_packageable`，而 `job_id` 不是非空字串。
- `op` 是寫入操作，而 `job_id` 不是小寫 UUID。寫入操作的任務都是以小寫 UUID 建立的，其他寫法不會有任務；`get_packageable` 的 `job_id` 由使用者送來，格式不對時照舊是 `not_found`。
- 少了寫入操作的需求列出的欄位，或欄位的形式不符。

**寫入操作**：`create`、`confirm_dispatch`、`reject_dispatch`、`claim`、`complete`、`fail` 與 `save_extraction_log` SHALL 照需求「The job service creates and replays submitted jobs」、「The job service records the dispatch outcome」、「The job service lets one worker claim a job」、「The job service stores claimed results」與「The job service stores the extraction log」處理，並 SHALL 使用相同的回傳形狀與那些需求列出的代號。

請求裡多出來的未知欄位 SHALL 忽略。其他任何錯誤 SHALL 讓這次呼叫以函式錯誤結束。任務服務 SHALL NOT 啟動背景 worker。內部請求 SHALL NOT 呼叫任何 Lambda 函式；任務服務唯一的 Lambda 呼叫，是需求「The job service accepts regular job submissions」描述的、以非同步方式派送擷取 worker。

#### Scenario: Return a job from the job service

- **GIVEN** 保存的任務如表列
- **WHEN** 任務服務收到對這個任務的表列操作
- **THEN** 回傳 `ok: true` 與表列的任務，保存的任務最後如表列

##### Example: Successful job service requests

| 保存的任務 | 操作 | 回傳的 `job` | 之後保存的任務 |
| --- | --- | --- | --- |
| `completed` 的一般任務，有 2 個照片網址 | `get_packageable` | 和保存的文件相同 | 不變 |
| `completed` 的 AI 任務，有 2 個照片網址 | `get_packageable` | 和保存的文件相同，帶 `parser: "ai"` | 不變 |

#### Scenario: Report a rule failure as an error code

- **GIVEN** 保存的狀態如表列
- **WHEN** 任務服務收到表列的操作
- **THEN** 回傳 `ok: false` 與表列的代號、訊息、`retryable` 與其他欄位，保存的任務最後如表列

##### Example: Error codes

| 保存的狀態 | 操作 | `code` | `message` | `retryable` | 其他欄位 | 之後保存的任務 |
| --- | --- | --- | --- | --- | --- | --- |
| 沒有任務 `missing` | 對 `missing` 的 `get_packageable` | `not_found` | `任務不存在` | `false` | 無 | 無 |
| `processing` 的一般任務，期限還有 10 秒 | `get_packageable` | `not_ready` | `任務尚未完成或已失敗，不能打包` | `false` | `status: "processing"`、`is_ai: false` | 不變 |
| `failed` 的 AI 任務 | `get_packageable` | `not_ready` | `任務尚未完成或已失敗，不能打包` | `false` | `status: "failed"`、`is_ai: true` | 不變 |
| `processing` 的一般任務，期限已過 | `get_packageable` | `not_ready` | `任務尚未完成或已失敗，不能打包` | `false` | `status: "failed"`、`is_ai: false` | `failed`，結果是逾時結果 |
| 一般任務，`status` 是 `42` | `get_packageable` | `not_ready` | `任務尚未完成或已失敗，不能打包` | `false` | `status: null`、`is_ai: false` | 不變 |
| `processing` 的 AI 任務，`expires_at` 是字串 `"soon"` | `get_packageable` | `malformed` | `任務資料格式錯誤` | `false` | 無 | 不變 |
| `processing` 的一般任務，`parser` 是 `"regular"`，沒有 `expires_at` | `get_packageable` | `malformed` | `任務資料格式錯誤` | `false` | 無 | 不變 |

#### Scenario: Reject an unrecognized request

- **GIVEN** 任何保存的任務
- **WHEN** 任務服務收到下列其中一個事件
- **THEN** 回傳 `ok: false`、代號 `bad_request`、訊息 `無法辨識的任務服務請求` 與 `retryable: false`，不讀寫任何 S3 物件，不呼叫任何 Lambda 函式；只有事件是物件而且 `op` 是 `complete` 或 `fail` 時，印出一行 `reason: "bad_request"` 的 `job_result_ignored`

##### Example: Unrecognized requests

| 事件 |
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
| `{"op": "confirm_dispatch", "job_id": "j1"}` |
| `{"op": "reject_dispatch", "job_id": "j1"}` |
| `{"op": "claim", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1", "request_id": "r-1", "parser": "ai"}` |
| `{"op": "claim", "job_id": "00000000-0000-4000-8000-00000000001A", "claim_token": "00000000-0000-4000-8000-0000000000a1", "request_id": "r-1", "parser": "ai"}` |
| `{"op": "claim", "job_id": "00000000-0000-4000-8000-000000000010", "claim_token": "not-a-uuid", "request_id": "r-1", "parser": "ai"}` |
| `{"op": "claim", "job_id": "00000000-0000-4000-8000-000000000010", "claim_token": "00000000-0000-4000-8000-0000000000a1", "parser": "ai"}` |
| `{"op": "complete", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1", "result": {}}` |
| `{"op": "complete", "job_id": "00000000-0000-4000-8000-000000000010", "claim_token": "00000000-0000-4000-8000-0000000000a1", "result": []}` |
| `{"op": "fail", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1", "timed_out": true}` |
| `{"op": "fail", "job_id": "00000000-0000-4000-8000-000000000010", "claim_token": "00000000-0000-4000-8000-0000000000a1"}` |
| `{"op": "fail", "job_id": "00000000-0000-4000-8000-000000000010", "claim_token": "00000000-0000-4000-8000-0000000000a1", "result": {"errors": ["x"]}, "timed_out": true}` |
| `{"op": "fail", "job_id": "00000000-0000-4000-8000-000000000010", "claim_token": "00000000-0000-4000-8000-0000000000a1", "timed_out": false}` |
| `{"op": "save_extraction_log", "job_id": "j1", "claim_token": "00000000-0000-4000-8000-0000000000a1", "logs": []}` |
| `{"op": "save_extraction_log", "job_id": "00000000-0000-4000-8000-000000000010", "claim_token": "00000000-0000-4000-8000-0000000000a1"}` |
| `{"op": "save_extraction_log", "job_id": "00000000-0000-4000-8000-000000000010", "claim_token": "00000000-0000-4000-8000-0000000000a1", "logs": {}}` |
| `{"op": "save_extraction_log", "job_id": "00000000-0000-4000-8000-000000000010", "claim_token": "not-a-uuid", "logs": []}` |


<!-- @trace
source: tighten-job-service-inputs
updated: 2026-12-24
code:
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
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
  - apps/backend/tests/test_identifier_comments.py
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
| `processing` 的一般任務，`parser` 是 `"regular"`，`expires_at` 是布林值 `true` | 500 | `{"error": "任務資料格式錯誤，無法查詢狀態。"}` |
| `processing` 的一般任務，`parser` 是 `"regular"`，`expires_at` 是字串 `"1300"` | 500 | `{"error": "任務資料格式錯誤，無法查詢狀態。"}` |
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
source: tighten-job-service-inputs
updated: 2026-12-24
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
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_identifier_comments.py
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

任務服務 SHALL 接受 `{"op": "confirm_dispatch", "job_id": <小寫 UUID>}` 與 `{"op": "reject_dispatch", "job_id": <小寫 UUID>}`，並 SHALL 對兩者都回 `{"ok": true, "next": <"accepted" 或 "failed">, "job": <寫入之後保存的任務>}` 或錯誤。兩個受理欄位是 `dispatch_confirmed_at` 與 `worker_claimed_at`。兩個操作都 SHALL 這樣判斷：

- 任一個受理欄位不是 `null`，或任務是 `completed`：回傳 `next: "accepted"`，不寫入。
- 任務是 `failed`，而且兩個受理欄位都是 `null`：回傳 `next: "failed"`，不寫入。
- 任務是 `processing`，而且兩個受理欄位都是 `null`：
  - `confirm_dispatch` SHALL 把 `dispatch_confirmed_at` 與 `updated_at` 設成現在時間，回傳 `next: "accepted"`。
  - `reject_dispatch` SHALL 把 `status` 設成 `failed`、`updated_at` 設成現在時間，`result` 設成各項數量是 0、`image_urls` 是空陣列、`errors` 是 `["服務暫時無法開始處理這篇文章，請稍後再重新提交。"]`、`elapsed_time` 是 `0`，回傳 `next: "failed"`。

兩個操作都 SHALL NOT 拿現在時間和 `expires_at` 比較。任務不存在 SHALL 回傳 `not_found`，保存的狀態是其他值 SHALL 回傳 `malformed`。寫入被其他寫入搶先時，SHALL 重新讀取任務再判斷，合計最多 3 次，之後回傳 `unavailable`。

#### Scenario: Record the dispatch outcome

- **GIVEN** 保存的 AI 任務如表列
- **WHEN** 任務服務在時間 `1900000005` 收到對它的表列操作
- **THEN** 回傳 `ok: true` 與表列的 `next`，保存的任務最後如表列

##### Example: Dispatch outcomes

| 保存的任務 | 操作 | `next` | 之後保存的任務 |
| --- | --- | --- | --- |
| `processing`，兩個受理欄位都是 `null` | `confirm_dispatch` | `accepted` | `dispatch_confirmed_at` 與 `updated_at` 是 `1900000005` |
| `processing`，`worker_claimed_at` 是 `1900000004` | `confirm_dispatch` | `accepted` | 不變 |
| `failed`，兩個受理欄位都是 `null` | `confirm_dispatch` | `failed` | 不變 |
| `processing`，兩個受理欄位都是 `null`，`expires_at` 是 `1900000001` | `confirm_dispatch` | `accepted` | `dispatch_confirmed_at` 與 `updated_at` 是 `1900000005` |
| `processing`，兩個受理欄位都是 `null` | `reject_dispatch` | `failed` | `failed`，`updated_at` 是 `1900000005`，`result.errors` 是 `["服務暫時無法開始處理這篇文章，請稍後再重新提交。"]`，`result.elapsed_time` 是 `0` |
| `processing`，`dispatch_confirmed_at` 是 `1900000003` | `reject_dispatch` | `accepted` | 不變 |
| `completed`，`worker_claimed_at` 是 `1900000004` | `reject_dispatch` | `accepted` | 不變 |
| `failed`，`worker_claimed_at` 是 `1900000004` | `reject_dispatch` | `accepted` | 不變 |

#### Scenario: Report a missing job when recording the dispatch outcome

- **GIVEN** 沒有任務 `00000000-0000-4000-8000-000000000011`
- **WHEN** 任務服務收到對這個任務的 `confirm_dispatch` 或 `reject_dispatch`
- **THEN** 回傳 `ok: false` 與代號 `not_found`，不寫入任何 S3 物件


<!-- @trace
source: tighten-job-service-inputs
updated: 2026-12-24
code:
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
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
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/submission.py
  - apps/backend/src/workers.py
  - apps/backend/src/extraction/naver.py
tests:
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_job_operation_contracts.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_workers.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_identifier_comments.py
-->

---
### Requirement: The job service lets one worker claim a job

任務服務 SHALL 接受 `{"op": "claim", "job_id": <小寫 UUID>, "claim_token": <小寫 UUID>, "request_id": <非空字串>, "parser": <"ai" 或 "regular">}`，並 SHALL 依這個順序判斷：

1. 任務不存在：回傳 `not_found`。
2. 保存的 `parser` 和請求不同：回傳 `conflict` 與 `field: "parser"`。保存的任務沒有 `parser` 欄位時，和任何請求都不同。
3. `status` 不是 `processing`：回傳 `not_processing` 與 `status`，保存的狀態是字串時是它，否則是 `null`。
4. `expires_at` 不是整數：回傳 `malformed`。
5. `expires_at` 早於或等於現在時間：SHALL 以條件寫入把任務改成 `failed`，結果是逾時結果，回傳 `expired`。
6. `worker_claimed_at` 不是 `null`：`worker_claim_token` 和請求的 `claim_token` 相同時，回傳 `{"ok": true, "job": <保存的任務>}`，不寫入；否則回傳 `already_claimed`。
7. 其他任務：SHALL 以條件寫入把 `worker_claimed_at` 與 `updated_at` 設成現在時間、`worker_claim_token` 設成請求的 `claim_token`、`worker_request_id` 設成請求的 `request_id`，回傳 `{"ok": true, "job": <認領後的任務>}`。

條件寫入被其他寫入搶先時，SHALL 重新讀取任務再判斷，合計最多 3 次，之後回傳 `unavailable`。訊息 SHALL 是：`not_processing` 是 `任務已經結束`，`already_claimed` 是 `任務已被其他 worker 認領`，`expired` 是 `任務已逾期`，`retryable` 都是 `false`。

#### Scenario: Claim a job once

- **GIVEN** 保存的 AI 任務 `00000000-0000-4000-8000-000000000010` 如表列，`created_at` 是 `1900000000`，`expires_at` 是 `1900000480`
- **WHEN** 任務服務在表列的時間收到對它的 `claim`，帶表列的認領代號、`request_id` 是 `r-2`、`parser: "ai"`
- **THEN** 回傳表列的結果，保存的任務最後如表列

##### Example: Claim outcomes

代號 A 是 `00000000-0000-4000-8000-0000000000a1`，代號 B 是 `00000000-0000-4000-8000-0000000000b2`。

| 保存的任務 | 代號 | 現在時間 | 結果 | 之後保存的任務 |
| --- | --- | --- | --- | --- |
| `processing`，`worker_claimed_at` 是 `null` | A | `1900000010` | `ok: true` | `worker_claimed_at` 與 `updated_at` 是 `1900000010`，`worker_claim_token` 是 A，`worker_request_id` 是 `r-2` |
| `processing`，在 `1900000010` 以代號 A 認領 | A | `1900000020` | `ok: true` 與保存的任務 | 不變 |
| `processing`，在 `1900000010` 以代號 A 認領 | B | `1900000020` | `already_claimed` | 不變 |
| `processing`，`worker_claimed_at` 是 `1900000010`，沒有 `worker_claim_token` | A | `1900000020` | `already_claimed` | 不變 |
| `completed` | A | `1900000020` | `not_processing` 與 `status: "completed"` | 不變 |
| `processing`，`worker_claimed_at` 是 `null` | A | `1900000480` | `expired` | `failed`，`updated_at` 是 `1900000480`，`result.errors` 是 `["AI 解析逾時，請重新提交文章。"]`，`result.elapsed_time` 是 `480` |
| `processing`，以代號 B 認領 | A | `1900000500` | `expired` | `failed`，結果是逾時結果，`result.elapsed_time` 是 `500` |
| `processing`，沒有 `parser` 欄位 | A | `1900000010` | `conflict` 與 `field: "parser"` | 不變 |

#### Scenario: Claim a regular job

- **GIVEN** 保存的任務 `00000000-0000-4000-8000-000000000011` 如表列，是 `processing`，`worker_claimed_at` 是 `null`，`created_at` 是 `1900000000`，`expires_at` 是 `1900000480`
- **WHEN** 任務服務在時間 `1900000010` 收到對它的 `claim`，帶代號 A、`request_id` 是 `r-3` 與表列的 `parser`
- **THEN** 回傳表列的結果，保存的任務最後如表列

##### Example: Claims of regular jobs

| 保存的任務 | 請求的 `parser` | 結果 | 之後保存的任務 |
| --- | --- | --- | --- |
| `parser: "regular"` | `regular` | `ok: true` | `worker_claimed_at` 與 `updated_at` 是 `1900000010`，`worker_claim_token` 是 A，`worker_request_id` 是 `r-3` |
| 沒有 `parser` 欄位 | `regular` | `conflict` 與 `field: "parser"` | 不變 |
| `parser: "regular"` | `ai` | `conflict` 與 `field: "parser"` | 不變 |
| `parser: "ai"` | `regular` | `conflict` 與 `field: "parser"` | 不變 |


<!-- @trace
source: tighten-job-service-inputs
updated: 2026-12-24
code:
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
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
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_identifier_comments.py
-->

---
### Requirement: The job service stores claimed results

任務服務 SHALL 接受 `{"op": "complete", "job_id": <小寫 UUID>, "claim_token": <小寫 UUID>, "result": <JSON 物件>}`，以及 `{"op": "fail", "job_id": <小寫 UUID>, "claim_token": <小寫 UUID>}` 加上剛好一個 `result`（JSON 物件）或 `timed_out: true`，不論是同步還是非同步呼叫，並 SHALL 依這個順序判斷：

1. 任務不存在：回傳 `not_found`。
2. `status` 不是 `processing`：回傳 `not_processing` 與 `status`。
3. `worker_claim_token` 和請求的 `claim_token` 不同：回傳 `claim_mismatch`，訊息是 `任務不是由這個認領代號認領`，`retryable: false`。
4. `expires_at` 不是整數：回傳 `malformed`。
5. `expires_at` 早於或等於現在時間：SHALL 以條件寫入把任務改成 `failed`，結果是逾時結果，回傳 `expired`。
6. 其他任務：SHALL 以條件寫入更新，`status` 對 `complete` 是 `completed`、對 `fail` 是 `failed`；`result` 是請求的 `result`，`fail` 帶 `timed_out: true` 時是逾時結果；`updated_at` 是現在時間；回傳 `{"ok": true, "job": <保存的任務>}`。

條件寫入被其他寫入搶先時，SHALL 重新讀取任務再判斷，合計最多 3 次；最後一次也被搶先時，這次呼叫 SHALL 以函式錯誤結束，讓 Lambda 重試非同步的事件。這兩個操作 SHALL NOT 取代 `completed` 或 `failed` 的任務。

**沒有成功的紀錄**：成功以外的每一種結果，任務服務 SHALL 印出一行 `{"event": "job_result_ignored", "op": <op>, "job_id": <job_id>, "reason": <代號>}`，不受 `DEBUG_MODE` 影響：

- 代號是 `not_processing` 時 SHALL 另外帶 `status`，值是保存的狀態，它不是字串時是 `null`；其他代號 SHALL NOT 帶 `status`。
- 代號是 `not_processing`、`claim_mismatch` 或 `expired` 時 SHALL 另外帶 `parser`，值是保存的任務的 `parser`，沒有這個欄位或它不是字串時是 `null`；其他代號 SHALL NOT 帶 `parser`。請求的回應 SHALL NOT 因為這個欄位改變。
- `op` 是 `complete` 或 `fail` 的事件回 `bad_request` 時，也 SHALL 印出這一行，`reason` 是 `bad_request`。

**以錯誤結束的紀錄**：`complete` 或 `fail` 以函式錯誤結束時，不論是最後一次條件寫入也被搶先，還是其他任何例外，任務服務 SHALL 先印出一行 `{"event": "job_result_failed", "op": <op>, "job_id": <job_id>, "error_type": <例外的類別名稱>}`，不受 `DEBUG_MODE` 影響，再 SHALL 讓同一個例外往外拋，並 SHALL NOT 在這次呼叫印出 `job_result_ignored`。印這一行時發生的錯誤 SHALL 忽略，往外拋的仍是原本的例外。其他操作 SHALL NOT 印出這兩種紀錄。

**紀錄裡的 `job_id`**：兩種紀錄都只在事件的 `job_id` 是字串時帶這個欄位，並 SHALL 最多只寫前 64 個字元；正常的任務 ID 是 36 個字元。

#### Scenario: Store a claimed worker result

- **GIVEN** 保存的 AI 任務 `00000000-0000-4000-8000-000000000010` 如表列，`created_at` 是 `1900000000`，`expires_at` 是 `1900000480`
- **WHEN** 任務服務在表列的時間收到表列的請求
- **THEN** 回傳表列的結果，保存的任務最後如表列；只有表列的原因不是「無」時印出一行 `job_result_ignored`，表列有 `status` 時帶它，原因是 `not_processing`、`claim_mismatch` 或 `expired` 時帶 `parser: "ai"`

##### Example: Result outcomes

代號 A 是 `00000000-0000-4000-8000-0000000000a1`，代號 B 是 `00000000-0000-4000-8000-0000000000b2`。結果 R 是 `{"total_images": 2, "successful_downloads": 2, "failure_downloads": 0, "image_urls": ["https://blogfiles.pstatic.net/fixture/a.jpg?type=w3840", "https://blogfiles.pstatic.net/fixture/b.jpg?type=w3840"], "errors": [], "elapsed_time": 42.5}`。

| 保存的任務 | 請求 | 現在時間 | 結果 | 之後保存的任務 | 紀錄的原因 |
| --- | --- | --- | --- | --- | --- |
| `processing`，以代號 A 認領 | `complete`，代號 A，結果 R | `1900000300` | `ok: true` | `completed`，`result` 是 R，`updated_at` 是 `1900000300` | 無 |
| `processing`，以代號 A 認領 | `fail`，代號 A，結果的 `errors` 是 `["服務暫時無法解析這篇文章，請稍後再重新提交。"]` | `1900000300` | `ok: true` | `failed`，結果是請求的結果，`updated_at` 是 `1900000300` | 無 |
| `processing`，以代號 A 認領 | `fail`，代號 A，`timed_out: true` | `1900000460` | `ok: true` | `failed`，`result.errors` 是 `["AI 解析逾時，請重新提交文章。"]`，`result.elapsed_time` 是 `460` | 無 |
| `processing`，以代號 A 認領 | `complete`，代號 A，結果 R | `1900000480` | `expired` | `failed`，結果是逾時結果，`result.elapsed_time` 是 `480` | `expired` |
| `completed`，結果是 R，以代號 A 認領 | `complete`，代號 A，結果 R | `1900000310` | `not_processing` 與 `status: "completed"` | 不變 | `not_processing` 與 `status: "completed"` |
| `processing`，以代號 A 認領 | `complete`，代號 B，結果 R | `1900000300` | `claim_mismatch` | 不變 | `claim_mismatch` |
| `processing`，`worker_claimed_at` 是 `null` | `fail`，代號 A，`timed_out: true` | `1900000300` | `claim_mismatch` | 不變 | `claim_mismatch` |
| 沒有任務 | `complete`，代號 A，結果 R | `1900000300` | `not_found` | 沒有任務 | `not_found` |

#### Scenario: Let Lambda retry a contended result

- **GIVEN** 以代號 A 認領的 `processing` AI 任務，連續 3 次條件寫入都被其他寫入搶先，而那些寫入都讓任務維持 `processing`、以代號 A 認領
- **WHEN** 任務服務收到帶代號 A 的 `complete`
- **THEN** 這次呼叫以函式錯誤結束，保存的任務仍是 `processing`，任務服務剛好印出一行 `job_result_failed`，帶 `op: "complete"`、任務的 `job_id` 與 `error_type: "JobConflictError"`，沒有 `job_result_ignored`

#### Scenario: Log a result that arrives after a status query failed the job

- **GIVEN** 保存的 AI 任務 `00000000-0000-4000-8000-000000000010` 是 `processing`，以代號 A 認領，`created_at` 是 `1900000000`，`expires_at` 是 `1900000480`
- **WHEN** 任務服務在 `1900000485` 回應這個任務的 `GET /api/jobs/{job_id}`，接著在 `1900000500` 收到帶代號 A 與結果 R 的 `complete`
- **THEN** 狀態查詢回 HTTP 500 與 `status: "failed"`，把任務改成 `failed`，結果是逾時結果，`result.elapsed_time` 是 `485`，不印 `job_result_ignored` 或 `job_result_failed`；`complete` 回傳 `not_processing` 與 `status: "failed"`，任務不變，任務服務印出一行 `job_result_ignored`，帶 `op: "complete"`、`reason: "not_processing"`、`status: "failed"` 與 `parser: "ai"`

#### Scenario: Log the parser of an ignored result

- **GIVEN** 保存的任務如表列，代號 A 是 `00000000-0000-4000-8000-0000000000a1`，結果 R 是情境「Store a claimed worker result」的結果 R
- **WHEN** 任務服務在表列的時間收到帶代號 A 與結果 R 的 `complete`
- **THEN** 印出一行 `job_result_ignored`，帶 `op: "complete"` 與表列的欄位，除了 `event`、`op`、`job_id` 與這些欄位以外沒有其他欄位

##### Example: Logged parser

| 保存的任務 | 現在時間 | 紀錄的欄位 |
| --- | --- | --- |
| `processing` 的一般任務，`parser: "regular"`，以代號 A 認領，`expires_at` 是 `1900000480` | `1900000480` | `reason: "expired"`、`parser: "regular"` |
| `failed` 的任務，沒有 `parser`（change `04-forward-photo-submissions-to-job-service` 之前由照片函式建立的一般任務） | `1900000300` | `reason: "not_processing"`、`status: "failed"`、`parser: null` |
| `processing` 的一般任務，`parser: "regular"`，以代號 B `00000000-0000-4000-8000-0000000000b2` 認領 | `1900000300` | `reason: "claim_mismatch"`、`parser: "regular"` |
| 沒有任務 | `1900000300` | `reason: "not_found"` |

#### Scenario: 紀錄裡過長的任務 ID 只留前 64 個字元

- **GIVEN** `op` 是 `complete`，`job_id` 是表列的長度，其他欄位都符合格式
- **WHEN** 任務服務處理這個事件，結果如表列
- **THEN** 印出表列的紀錄，它的 `job_id` 是表列的長度，內容是原本的開頭

##### Example: 紀錄裡任務 ID 的長度

| 事件的 `job_id` | 結果 | 紀錄 | 紀錄裡 `job_id` 的長度 |
| --- | --- | --- | --- |
| 5000 個字元 | `bad_request` | `job_result_ignored` | 64 |
| 65 個字元 | `bad_request` | `job_result_ignored` | 64 |
| 64 個字元 | `bad_request` | `job_result_ignored` | 64 |
| 小寫 UUID，36 個字元 | 以函式錯誤結束 | `job_result_failed` | 36 |

#### Scenario: 印紀錄失敗時仍拋出原本的例外

- **GIVEN** 讀取任務時 S3 回 `AccessDenied`，而且印出 `job_result_failed` 時也發生錯誤
- **WHEN** 任務服務收到這個任務的 `complete` 或 `fail`
- **THEN** 這次呼叫以 S3 的 `AccessDenied` 結束，不是印紀錄的錯誤


<!-- @trace
source: tighten-job-service-inputs
updated: 2026-12-24
code:
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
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
  - apps/backend/src/jobs/submission.py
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
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_identifier_comments.py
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

任務服務 SHALL 接受 `{"op": "save_extraction_log", "job_id": <小寫 UUID>, "claim_token": <小寫 UUID>, "logs": <JSON 陣列>}`，由認領任務的擷取 worker 以同步方式送出，並 SHALL 依這個順序判斷：

1. 任務不存在：回傳 `not_found`。
2. `worker_claim_token` 和請求的 `claim_token` 不同，包括沒有 worker 認領的任務，以及認領時沒有記下代號的任務：回傳 `claim_mismatch`。
3. 其他任務：SHALL 把物件 `jobs/{job_id}/{job_id}_logs.json` 寫成 `{"job_id": <job_id>, "logs": <請求的 logs>}`，取代這個任務先前的 log，並 SHALL 回傳 `{"ok": true}`。

這個操作 SHALL NOT 改變任務文件，也 SHALL NOT 依任務的狀態或期限決定，因為 worker 在送出結果與處理逾時之後才保存 log。`logs` 的元素 SHALL 照原樣保存。`job_id` 或 `claim_token` 不是小寫 UUID，或 `logs` 不是 JSON 陣列時，SHALL 回傳 `bad_request`，不讀寫任何 S3 物件。S3 的錯誤 SHALL 讓這次呼叫以函式錯誤結束。

#### Scenario: Save the log of the worker that claimed the job

- **GIVEN** 保存的任務 `00000000-0000-4000-8000-000000000011` 如表列，還沒有 log 物件
- **WHEN** 任務服務收到 `{"op": "save_extraction_log", "job_id": "00000000-0000-4000-8000-000000000011", "claim_token": <代號 A>, "logs": [{"timestamp": 1900000020.5, "message": "開始擷取"}]}`
- **THEN** 回傳表列的結果，log 物件最後如表列，任務文件不變

##### Example: Log saving outcomes

代號 A 是 `00000000-0000-4000-8000-0000000000a1`，代號 B 是 `00000000-0000-4000-8000-0000000000b2`。

| 保存的任務 | 結果 | 之後的 log 物件 |
| --- | --- | --- |
| `processing`，以代號 A 認領 | `{"ok": true}` | `{"job_id": "00000000-0000-4000-8000-000000000011", "logs": [{"timestamp": 1900000020.5, "message": "開始擷取"}]}` |
| `completed`，以代號 A 認領 | `{"ok": true}` | 同上 |
| `failed`，結果是逾時結果，以代號 A 認領，`expires_at` 已過 | `{"ok": true}` | 同上 |
| `processing`，以代號 B 認領 | `claim_mismatch` | 沒有 |
| `processing`，`worker_claimed_at` 是 `null` | `claim_mismatch` | 沒有 |
| 沒有任務 | `not_found` | 沒有 |

#### Scenario: Replace an earlier log

- **GIVEN** 以代號 A 認領的 `completed` 任務，已有一筆紀錄的 log 物件
- **WHEN** 任務服務收到這個任務的 `save_extraction_log`，帶代號 A 與兩筆紀錄
- **THEN** 回傳 `{"ok": true}`，log 物件裡剛好是新的兩筆紀錄


<!-- @trace
source: tighten-job-service-inputs
updated: 2026-12-24
code:
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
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
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/extraction/naver.py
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
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_identifier_comments.py
-->

---
### Requirement: The job service accepts regular job submissions

任務服務收到 `routeKey` 是 `POST /api/photos` 的 HTTP API 事件時，SHALL 處理一般任務的提交；除了這個需求另外規定的部分，請求的規則、訊息與回應碼 SHALL 和 Go 後端的 `POST /api/photos/agent` 相同。它 SHALL 依下面的順序檢查請求，遇到第一個不合格的項目就回 HTTP 400，`error` 是列出的訊息接著 `（錯誤代碼：<value>）`，代碼是 `photo-jobs` 需求「Photo job submissions name the reason for a rejected request with an error code」對那個問題指定的代碼；這時 SHALL NOT 呼叫任何任務服務操作，也 SHALL NOT 呼叫任何 Lambda 函式：

1. 本文 SHALL NOT 標成 `isBase64Encoded`（2003），SHALL 存在而且不是空的（2001），SHALL 能以 UTF-8 編碼（2017），以 UTF-8 計算 SHALL 最多 16384 位元組（2002）；並 SHALL 通過 `request_body.inspect_request_body` 的檢查，檢查時拒絕重複的欄位名稱、數字以精確的十進位讀取（依回報的原因是 2011、2012、2017、2013 或 2014），所以任何一個 JSON 物件裡有重複的欄位名稱都不合格，不論重複的值是否相同；SHALL 沒有 `blog_url` 以外的欄位（2015）；有 `blog_url` 時，它 SHALL 是字串或 `null`（2016）。不合格時回 `這次送出的內容無法處理，請重新整理頁面後再試一次。`。
2. `blog_url` SHALL 通過 `blog_url.normalize_blog_url`。沒有這個欄位或值是 `null`（2021），以及值不合格（2022）時，回 `請貼上單篇 Naver 部落格文章的網址。`。
3. 名稱不分大小寫等於 `Idempotency-Key` 的標頭 SHALL 剛好有一個；去掉前後空白之後，它的值 SHALL 是 8-4-4-4-12 形式的 UUID，大小寫都可以，版本位數是 `1` 到 `8`，變體位數是 `8`、`9`、`a` 或 `b`（大小寫都可以）。不合格時回 `這次送出的內容無法處理，請重新整理頁面後再試一次。`，標頭的數量不是一個時代碼是 2031，其他情況是 2032。這個 UUID 的小寫形式就是 `job_id`。

接著任務服務 SHALL 讀取環境變數 `EXTRACTION_FUNCTION_NAME`；沒有設定或是空的時，SHALL 在呼叫任何任務服務操作之前，讓這次呼叫以函式錯誤結束。它 SHALL 經由和其他呼叫端相同的內部請求處理呼叫 `create`，內容是 `{"op": "create", "job_id": <job_id>, "blog_url": <正規化的網址>, "parser": "regular"}`，並 SHALL 依結果回應：

- `next: "dispatch"`：派送擷取 worker，依派送的結果回應。
- `next: "accepted"`：HTTP 202 與 `{"job_id": <job_id>, "status": "processing"}`，不派送。
- `next: "failed"`：HTTP 500 與 `{"error": <訊息>}`，訊息是任務的 `result.errors` 裡第一個不是空白的字串；沒有時是不為空白的 `result.error` 字串；都沒有時是 `照片擷取失敗，請稍後再重新提交。`。
- `conflict` 帶 `field: "parser"`：HTTP 409 與 `{"error": "這次送出與先前的請求衝突，請重新送出一次。"}`。
- `conflict` 帶 `field: "blog_url"`：HTTP 409 與 `{"error": "這次送出與先前另一篇文章的請求衝突，請重新送出一次。"}`。
- 其他任何錯誤代號，或 `conflict` 沒有帶上面兩種 `field`：HTTP 503 與 `{"error": "服務暫時忙碌，請稍後再試一次。"}`。這一點和 Go 端點不同：提交入口與 `create` 在同一個映像裡，不會遇到比自己新的 `field`。

派送時，任務服務 SHALL 剛好呼叫一次 `EXTRACTION_FUNCTION_NAME` 指定的函式，`InvocationType` 是 `"Event"`，關閉 AWS SDK 自己的重試，payload 是 `{"_async_worker": true, "_worker_type": "photos", "job_id": <job_id>}`；worker 從它認領的任務讀取文章網址。結果 SHALL 這樣分類：以 HTTP 狀態碼 202 回應的是已確認；HTTP 狀態碼是 400、403、404 或 413 的 AWS 錯誤是確定被拒絕；其他每一種結果，包括逾時、連線錯誤、節流（HTTP 429）、函式更新衝突（HTTP 409）、服務錯誤、狀態碼不是 202 的回應，以及呼叫本身拋出的任何例外，都是結果不明。

- 已確認的派送 SHALL 回 HTTP 202、`job_id` 與 `status: "processing"`，任務服務 SHALL NOT 呼叫 `confirm_dispatch`：一般任務在 worker 認領時才算受理，重複的派送在 `claim` 時會得到 `already_claimed`。
- `create` 回 `created: true` 而派送確定被拒絕時，SHALL 對這個任務呼叫 `reject_dispatch`，並依它的 `next`，以 `create` 的 `accepted` 與 `failed` 相同的方式回應；它回錯誤時 SHALL 回 HTTP 503。
- `create` 回 `created: false` 時，先前以同一把 key 送來的請求已經得到 `next: "dispatch"`，那次派送可能已經在排隊，所以這次確定被拒絕證明不了先前的結果：任務服務 SHALL 和結果不明一樣回 HTTP 503 與 `{"error": "服務暫時忙碌，請稍後再試一次。"}`，SHALL NOT 為它呼叫 `reject_dispatch` 或任何其他任務服務操作，任務 SHALL 維持 `processing`。
- 結果不明時 SHALL 回 HTTP 503，任務 SHALL 維持 `processing`，所以以同一把 `Idempotency-Key` 再送一次會再派送這個任務。

每個 HTTP 400 與 409 的回應，以及每個 HTTP 503 的回應（派送結果不明、重送的派送確定被拒絕這兩種除外），不論 `DEBUG_MODE` 是什麼，SHALL 以 `helper.log_event` 印出剛好一行 `submit_rejected`，帶 `http_status`、列出的 `reason`；請求檢查得到的 HTTP 400 另有 `error_code` 與 `error_meaning`；請求通過檢查之後另有 `job_id`；`reason` 是 `job_service_rule_error` 時另有 `job_service_operation` 與 `job_service_outcome`。每次沒有確認的派送 SHALL 印出剛好一行 `dispatch_failure`，帶 `job_id`、`failure_kind`（`rejected` 或 `outcome_unknown`）、`error_type`，以及 AWS 錯誤有帶時的 `error_code` 與 `error_http_status`；重送的派送確定被拒絕時，`failure_kind` SHALL 是 `rejected`。任務服務 SHALL 在派送一失敗就印出這一行，先於呼叫 `reject_dispatch` 或回應，所以 `reject_dispatch` 之後讓這次呼叫以函式錯誤結束時，這一行也已經印出。

事件名稱、欄位名稱與 `reason` 的值 SHALL 和 Go 後端對相同情況使用的一樣；任何一行 SHALL NOT 包含送出的網址、函式名稱或 ARN，或帳號 ID。這條路由的每個回應 SHALL 帶 `response_builder.build_response` 加在每個 API 回應上的標頭，SHALL NOT 帶 `Cache-Control`。這條路由 SHALL 只透過 `create` 與 `reject_dispatch` 讀寫 S3 物件。派送以外的任何其他錯誤，例如 S3 錯誤，SHALL 讓這次呼叫以函式錯誤結束。

#### Scenario: Accept a new regular submission

- **GIVEN** 任務 `00000000-0000-4000-8000-000000000011` 不存在，`EXTRACTION_FUNCTION_NAME` 指定照片函式
- **WHEN** 任務服務收到 `POST /api/photos`，本文是 `{"blog_url": "https://m.blog.naver.com/fixture-user/225000000011"}`，標頭是 `Idempotency-Key: 00000000-0000-4000-8000-000000000011`，派送以 HTTP 202 回應
- **THEN** 回應是 HTTP 202 與 `{"job_id": "00000000-0000-4000-8000-000000000011", "status": "processing"}`；保存的任務有 `parser: "regular"`、`blog_url` 是 `https://blog.naver.com/fixture-user/225000000011`、`dispatch_confirmed_at` 是 `null`；照片函式被呼叫一次，`InvocationType` 是 `"Event"`，內容是 `{"_async_worker": true, "_worker_type": "photos", "job_id": "00000000-0000-4000-8000-000000000011"}`

#### Scenario: Reject a request that fails the checks

- **GIVEN** 沒有保存的任務
- **WHEN** 任務服務收到 `POST /api/photos`，本文與標頭如表列
- **THEN** 回應是 HTTP 400 與表列的 `error`，沒有讀寫 S3 物件，沒有呼叫 Lambda 函式，並印出一行 `reason: "invalid_request"` 的 `submit_rejected`，`error_code` 與 `error_meaning` 是那個 `error` 最後的代碼與它的意思

##### Example: Rejected submission requests

有效的 key 是 `00000000-0000-4000-8000-000000000011`；文章網址是 `https://blog.naver.com/fixture-user/225000000011`。

| 本文 | `Idempotency-Key` 標頭 | `error` |
| --- | --- | --- |
| `{"action": "download", "blog_url": <文章網址>}`（Web 1.9.0 之前的頁面） | 沒有 | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2015）` |
| `{"action": "status", "job_id": "00000000-0000-4000-8000-000000000011"}` | 沒有 | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2015）` |
| 沒有本文 | 有效的 key | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2001）` |
| `{"blog_url": 123}` | 有效的 key | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2016）` |
| `{"blog_url": <文章網址>, "blog_url": "https://blog.naver.com/fixture-user/225000000099"}` | 有效的 key | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2014）` |
| `{"blog_url": <文章網址>, "blog_url": <文章網址>}` | 有效的 key | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2014）` |
| 標成 `isBase64Encoded` 的 `{"blog_url": <文章網址>}` | 有效的 key | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2003）` |
| `{"blog_url": <文章網址>, "note": "` 接著 16400 個 `a` 與 `"}` | 有效的 key | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2002）` |
| `{}` | 有效的 key | `請貼上單篇 Naver 部落格文章的網址。（錯誤代碼：2021）` |
| `{"blog_url": null}` | 有效的 key | `請貼上單篇 Naver 部落格文章的網址。（錯誤代碼：2021）` |
| `{"blog_url": "https://blog.naver.com/fixture-user"}` | 沒有 | `請貼上單篇 Naver 部落格文章的網址。（錯誤代碼：2022）` |
| `{"blog_url": <文章網址>}` | 沒有 | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2031）` |
| `{"blog_url": <文章網址>}` | `not-a-uuid` | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2032）` |
| `{"blog_url": <文章網址>}` | `00000000-0000-0000-8000-000000000011`（版本是 `0`） | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2032）` |
| `{"blog_url": <文章網址>}` | 同時有 `Idempotency-Key` 與 `idempotency-key` | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2031）` |

#### Scenario: Answer a repeated submission from the stored job

- **GIVEN** 表列的已保存任務 `00000000-0000-4000-8000-000000000011`，`created_at` 是 `1900000000`，`expires_at` 是 `1900000480`
- **WHEN** 任務服務在 `1900000100` 收到帶那把 key 與表列 `blog_url` 的 `POST /api/photos`，有派送時以 HTTP 202 回應
- **THEN** 回應如表列，照片函式被呼叫的次數如表列

##### Example: Repeated submissions

| 保存的任務 | 送出的 `blog_url` | 回應 | 派送次數 |
| --- | --- | --- | --- |
| 一般，`processing`，`worker_claimed_at` 是 `null` | `https://blog.naver.com/fixture-user/225000000011` | HTTP 202，帶 `job_id` 與 `status: "processing"` | 1 |
| 一般，`processing`，已被 worker 認領 | `https://blog.naver.com/fixture-user/225000000011` | HTTP 202，帶 `job_id` 與 `status: "processing"` | 0 |
| 一般，`completed` | `https://blog.naver.com/fixture-user/225000000011` | HTTP 202，帶 `job_id` 與 `status: "processing"` | 0 |
| 一般，`failed`，`result.errors` 是 `["找不到文章中的照片"]` | `https://blog.naver.com/fixture-user/225000000011` | HTTP 500 與 `{"error": "找不到文章中的照片"}` | 0 |
| 一般，`failed`，`result` 是 `{"error": "瀏覽器啟動失敗"}` | `https://blog.naver.com/fixture-user/225000000011` | HTTP 500 與 `{"error": "瀏覽器啟動失敗"}` | 0 |
| 一般，`processing` | `https://blog.naver.com/fixture-user/225000000099` | HTTP 409 與 `{"error": "這次送出與先前另一篇文章的請求衝突，請重新送出一次。"}` | 0 |
| AI，`processing` | `https://blog.naver.com/fixture-user/225000000011` | HTTP 409 與 `{"error": "這次送出與先前的請求衝突，請重新送出一次。"}` | 0 |

#### Scenario: Answer by the dispatch outcome

- **GIVEN** 任務 `00000000-0000-4000-8000-000000000011` 不存在
- **WHEN** 任務服務收到帶那把 key 的有效提交，派送的結果如表列
- **THEN** 回應、保存的任務與印出的紀錄如表列

##### Example: Dispatch outcomes

| 派送 | 回應 | 保存的任務 | 印出的紀錄 |
| --- | --- | --- | --- |
| 以 HTTP 202 回應 | HTTP 202 | `processing`，`dispatch_confirmed_at` 是 `null` | 沒有 |
| AWS 錯誤 `AccessDeniedException`，HTTP 403 | HTTP 500 與 `{"error": "服務暫時無法開始處理這篇文章，請稍後再重新提交。"}` | `failed`，帶 `reject_dispatch` 的結果 | 一行 `failure_kind: "rejected"` 的 `dispatch_failure` |
| AWS 錯誤 `TooManyRequestsException`，HTTP 429 | HTTP 503 與 `{"error": "服務暫時忙碌，請稍後再試一次。"}` | `processing` | 一行 `failure_kind: "outcome_unknown"` 的 `dispatch_failure` |
| AWS 錯誤 `ResourceConflictException`，HTTP 409 | HTTP 503 與 `{"error": "服務暫時忙碌，請稍後再試一次。"}` | `processing` | 一行 `failure_kind: "outcome_unknown"` 的 `dispatch_failure` |
| 讀取逾時 | HTTP 503 與 `{"error": "服務暫時忙碌，請稍後再試一次。"}` | `processing` | 一行 `failure_kind: "outcome_unknown"` 的 `dispatch_failure` |

#### Scenario: Keep a repeated submission processing when its dispatch is definitely rejected

- **GIVEN** 保存的一般任務 `00000000-0000-4000-8000-000000000011` 是 `processing`，`worker_claimed_at` 是 `null`，`blog_url` 是 `https://blog.naver.com/fixture-user/225000000011`，`created_at` 是 `1900000000`，`expires_at` 是 `1900000480`
- **WHEN** 任務服務在 `1900000100` 收到帶那把 key 與那個 `blog_url` 的 `POST /api/photos`，派送以表列的 AWS 錯誤結束
- **THEN** 回應是 HTTP 503 與 `{"error": "服務暫時忙碌，請稍後再試一次。"}`；保存的任務不變，仍是 `processing`；沒有呼叫 `reject_dispatch`，也沒有寫入 S3 物件；標準輸出剛好有一行 `dispatch_failure`，`job_id` 是 `00000000-0000-4000-8000-000000000011`、`failure_kind` 是 `rejected`，`error_code` 與 `error_http_status` 如表列；沒有印出 `submit_rejected`

##### Example: Definite rejections of a repeated dispatch

| AWS 錯誤 | `error_code` | `error_http_status` |
| --- | --- | --- |
| `InvalidRequestContentException`，HTTP 400 | `InvalidRequestContentException` | `400` |
| `AccessDeniedException`，HTTP 403 | `AccessDeniedException` | `403` |
| `ResourceNotFoundException`，HTTP 404 | `ResourceNotFoundException` | `404` |
| `RequestTooLargeException`，HTTP 413 | `RequestTooLargeException` | `413` |

#### Scenario: Log a rejected dispatch before reject_dispatch fails

- **GIVEN** 任務 `00000000-0000-4000-8000-000000000011` 不存在；`create` 存好這個任務之後，每一次 S3 讀寫都以 `AccessDenied` 失敗
- **WHEN** 任務服務收到帶那把 key 的有效提交，派送以 AWS 錯誤 `AccessDeniedException`（HTTP 403）結束，所以任務服務呼叫 `reject_dispatch`，而 `reject_dispatch` 拋出那個 S3 錯誤
- **THEN** 這次呼叫以函式錯誤結束，標準輸出剛好有一行 `dispatch_failure`，`job_id` 是 `00000000-0000-4000-8000-000000000011`、`failure_kind` 是 `rejected`、`error_code` 是 `AccessDeniedException`、`error_http_status` 是 403，而且在錯誤結束這次呼叫之前就已印出

#### Scenario: Log the reason of a rejected submission

- **WHEN** 任務服務以表列的回應回答一次提交
- **THEN** 它印出剛好一行 `submit_rejected`，`reason` 如表列

##### Example: Rejection reasons

| 回應 | `reason` |
| --- | --- |
| 請求檢查得到的 HTTP 400 | `invalid_request`，帶 `error` 最後那個代碼的 `error_code` 與 `error_meaning` |
| `conflict` 帶 `field: "parser"` 的 HTTP 409 | `key_bound_to_other_job` |
| `conflict` 帶 `field: "blog_url"` 的 HTTP 409 | `key_used_for_other_article` |
| `create` 回 `unavailable` 的 HTTP 503 | `job_service_rule_error`，帶 `job_service_operation: "create"` 與 `job_service_outcome: "unavailable"` |

#### Scenario: Stop before creating a job when the worker is not configured

- **GIVEN** 沒有設定 `EXTRACTION_FUNCTION_NAME`
- **WHEN** 任務服務收到有效的提交
- **THEN** 這次呼叫以函式錯誤結束，沒有建立任務，也沒有呼叫 Lambda 函式


<!-- @trace
source: align-go-submission-outcomes
updated: 2026-12-24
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
  - apps/backend-go/main.go
  - apps/backend-go/submission.go
  - apps/backend-go/dispatch.go
  - apps/backend-go/worker.go
  - apps/backend-go/observability.go
  - apps/backend-go/job_service_client.go
  - apps/backend-go/secret.go
  - infra/ai-parser.yaml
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
  - apps/backend-go/submission_test.go
  - apps/backend-go/dispatch_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend-go/infra_contract_test.go
-->

---
### Requirement: Python callers log every job service call

Python 的任務服務客戶端（`jobs.client`）每次呼叫任務服務函式，不論來自打包服務還是擷取 worker，SHALL 以 `helper.log_event` 剛好印出一行 JSON 物件，不受 `DEBUG_MODE` 影響。事件與欄位名稱和 Go 客戶端的 `job_service_call` 紀錄相同：`event`（`job_service_call`）、`op`（送出的操作）、`job_id`（只有請求的 `job_id` 是字串時才有）、`outcome` 與 `duration_ms`（從呼叫之前到知道結果之後的毫秒數，整數）。呼叫失敗而且 AWS 錯誤帶有錯誤代碼或 HTTP 狀態碼時，這一行 SHALL 另外帶 `error_code` 與 `error_http_status`；否則 SHALL NOT 帶這兩個欄位，Lambda 以 202 以外的狀態碼回應非同步呼叫也是這樣，因為它不是 AWS 錯誤。`outcome` SHALL 是下列其中之一：

- `ok`：同步呼叫回傳 `ok: true`。
- `queued`：Lambda 接受了非同步呼叫（`InvocationType: "Event"`）。
- 任務服務回應的錯誤代號，例如 `not_found` 或 `already_claimed`：同步呼叫回傳 `ok: false` 與認得的代號。
- `throttled`：任務服務沒有並行名額，Lambda 拒絕呼叫。
- `function_error`：任務服務以函式錯誤結束。
- `not_json_object`：回應不是 JSON 物件。
- `malformed_response`：回應是 JSON 物件，但不是預期的形狀，包括 `claim` 成功卻沒有整數的 `job.expires_at`；或 Lambda 以 202 以外的狀態碼回應非同步呼叫。
- `unknown_error_code`：回應帶的錯誤代號是呼叫端不認得的。
- `request_too_large`：請求超過這種呼叫方式的上限，沒有送出。
- `timeout`：連線到 Lambda 或讀取回應逾時。
- `connection_error`：連不到 Lambda 服務。
- `invoke_error`：其他任何 AWS 錯誤。

擷取 worker 用認領回來的 `expires_at` 計算完成期限，所以 `claim` 成功時客戶端 SHALL 確認它是整數（布林值不算）；`get_packageable` SHALL NOT 檢查，因為已完成的任務不論 `expires_at` 是什麼都可以打包。

呼叫端送出的每一次呼叫 SHALL 各印一行，所以 worker 以同一個代號再送一次的 `claim` 會印第二行。AWS SDK 在一次呼叫裡自己做的重試，例如非同步 `complete` 或 `fail` 的第二次嘗試，屬於那一次呼叫，SHALL NOT 另外印一行。這一行 SHALL NOT 包含請求的 `result`、`logs`、`blog_url`、`claim_token`、函式名稱或 ARN，也不包含錯誤訊息的內容。

#### Scenario: Log each job service call of the extraction worker

- **GIVEN** 保存的 `processing` 一般任務，以及回傳 2 個照片網址的擷取
- **WHEN** 擷取 worker 處理這個任務
- **THEN** 標準輸出依序有一行 `op: "claim"`、`outcome: "ok"` 的 `job_service_call`，一行 `op: "complete"`、`outcome: "queued"`，一行 `op: "save_extraction_log"`、`outcome: "ok"`，每一行都帶任務的 `job_id` 與整數的 `duration_ms`

#### Scenario: Log the outcome of a failed call

- **WHEN** 擷取 worker 或打包服務呼叫任務服務，而呼叫以表列的方式結束
- **THEN** 這次呼叫的 `job_service_call` 有表列的 `outcome`

##### Example: Call outcomes

| 呼叫怎麼結束 | `outcome` |
| --- | --- |
| `claim` 回傳代號 `already_claimed` | `already_claimed` |
| `get_packageable` 回傳代號 `not_ready` | `not_ready` |
| Lambda 以 `TooManyRequestsException` 拒絕呼叫 | `throttled`，帶 `error_code: "TooManyRequestsException"` 與 `error_http_status: 429` |
| 回應帶 `FunctionError: "Unhandled"` | `function_error` |
| 回應是 JSON 文字 `[]` | `not_json_object` |
| `claim` 的回應是 `{"ok": true}`，沒有 `job` | `malformed_response` |
| `claim` 的回應是 `ok: true`，`job` 沒有 `expires_at` | `malformed_response` |
| `claim` 的回應是 `ok: true`，`job.expires_at` 是 `true` | `malformed_response` |
| 回應帶代號 `teapot` | `unknown_error_code` |
| `complete` 的請求長 262145 個位元組 | `request_too_large`，而且沒有呼叫 |
| `complete` 的非同步呼叫，Lambda 回應的狀態碼是 200 | `malformed_response`，沒有 `error_code` 與 `error_http_status` |
| 讀取逾時 | `timeout` |
| Lambda 以 `AccessDeniedException` 拒絕呼叫 | `invoke_error`，帶 `error_code: "AccessDeniedException"` 與 `error_http_status: 403` |


<!-- @trace
source: tighten-job-service-inputs
updated: 2026-12-24
code:
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/pyproject.toml
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - infra/README.md
  - infra/photo-resources.yaml
  - apps/backend/src/jobs/submission.py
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
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_identifier_comments.py
-->

---
### Requirement: 任務文件在讀取之後消失時重新判斷

任務服務以讀到的 ETag 作為條件寫入任務文件時，S3 回 `NoSuchKey`（讀取之後任務文件被刪除，例如生命週期規則清掉）SHALL 和條件衝突一樣處理：重新讀取再判斷一次，次數的上限和條件衝突共用。重新讀取時任務文件已不存在，SHALL 得到和任務從來不存在時相同的結果，SHALL NOT 讓這次呼叫以錯誤結束。S3 的其他錯誤，包括儲存桶不存在的 `NoSuchBucket`，SHALL 照舊往外拋。

#### Scenario: 寫入時任務文件已被刪除

- **GIVEN** 任務服務讀到一個任務之後，任務文件在寫入之前被刪除，所以 S3 以 `NoSuchKey` 拒絕寫入
- **WHEN** 任務服務處理表列的請求
- **THEN** 結果如表列，這次呼叫沒有以錯誤結束

##### Example: 各請求的結果

| 請求 | 讀到的任務 | 結果 |
| --- | --- | --- |
| 內部操作 `claim` | 還沒有到期限、沒有被認領的 `processing` 任務 | 錯誤代號是 `not_found` |
| `GET /api/jobs/{job_id}` | 已過期限的 `processing` 任務 | HTTP 404，和任務不存在時相同 |
| 內部操作 `create`，任務 ID、`blog_url` 與 `parser` 都相同 | 已過期限的 `processing` AI 任務，`dispatch_confirmed_at` 與 `worker_claimed_at` 都是 `null` | 重新建立任務：`created` 是 `true`，`next` 是 `dispatch`，保存的任務是 `processing` |

#### Scenario: 儲存桶不存在時照舊以錯誤結束

- **GIVEN** 任務服務讀到一個還沒有到期限、沒有被認領的任務
- **WHEN** 寫入認領時 S3 回 `NoSuchBucket`
- **THEN** 這次呼叫以那個錯誤結束

<!-- @trace
source: recover-package-claims-and-settlements
updated: 2026-12-24
code:
  - apps/backend/src/storage/s3.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/repository.py
  - apps/backend/src/packager/archive.py
  - apps/backend/src/packager/error_codes.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/helper.py
  - apps/backend/CLAUDE.md
  - infra/README.md
  - apps/backend/pyproject.toml
  - apps/backend/uv.lock
tests:
  - apps/backend/tests/test_package_deadline.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_archive.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_helper_log_event.py
-->
