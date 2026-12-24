# backend-api-routes Specification

## Purpose

Defines which HTTP routes the backend exposes through the test and production APIs. It records that the What's New endpoint, which only served the discontinued mobile app, is retired together with its stored data and access rights.

## Requirements

### Requirement: The What's New endpoint is retired

The Python backend SHALL NOT register a handler for `/api/whatsNew` in any of its functions, and the shared API template SHALL NOT define a route for that path in any environment. A `POST /api/whatsNew` request SHALL receive HTTP 404 and SHALL NOT cause the backend to read or write any object in the photo bucket.

#### Scenario: Reject a What's New request at the backend

- **GIVEN** the listed Python function receives an HTTP API event for `POST /api/whatsNew` whose `routeKey` is `POST /api/whatsNew` and whose body is `{"version": "1.6.1", "locale": "zh-TW"}`
- **WHEN** the function's entry processes the event
- **THEN** the listed result holds
- **AND** the function makes no call to the photo bucket and invokes no function

##### Example: What's New request by function

| Function | Result |
| --- | --- |
| the job service (`job_service_app.lambda_handler`) | HTTP 404 whose body's `error` is `未知的路徑: /api/whatsNew`, and one `http_route_unknown` line |
| the packaging service (`packager_app.lambda_handler`) | HTTP 404 whose body's `error` is `未知的路徑: /api/whatsNew`, and one `http_route_unknown` line |
| the photo function (`app.lambda_handler`) | returns `None` and prints one `event_ignored` line with `reason: "not_a_worker_event"` |

#### Scenario: Define no What's New route in the templates

- **WHEN** the API template is evaluated with the test parameter file and with the production parameter file
- **THEN** no route key in either result contains `/api/whatsNew`
- **AND** the template defines no `HasWhatsNewRoute` condition

#### Scenario: Reject a What's New request at the production API

- **GIVEN** the release containing this change has been deployed to production
- **WHEN** a client sends `POST /api/whatsNew` to the production API base URL
- **THEN** the response status is 404
- **AND** submitting an article, polling its status, and packaging photos through the same base URL still succeed


<!-- @trace
source: 06-retire-photo-function-routes
updated: 2026-12-19
code:
  - apps/backend/.env.example
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/job_store/__init__.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/packager/api.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/router.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/job_responses.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/package_responses.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/routes/photos.py
  - apps/backend/src/workers.py
  - apps/backend/tests/api.http
  - apps/backend/uv.lock
  - infra/README.md
  - infra/api-gateway.yaml
  - infra/photo-resources.yaml
tests:
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_debug_output_scope.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_http_helpers.py
  - apps/backend/tests/test_invocation_log_scope.py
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
  - infra/contract/shared/api_gateway_test.go
  - infra/contract/shared/helpers_test.go
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: Project identities cannot access retired What's New data

After the retirement, the production photo bucket SHALL hold no objects under the `whatsnew/` prefix. No Lambda execution role defined by the shared templates and no operator policy created for this project SHALL grant read or write access to objects under that prefix or any listing permission limited to that prefix.

#### Scenario: Grant no What's New access in the templates

- **WHEN** the photo resources template is evaluated for test and for production
- **THEN** no policy statement of the Python execution role names a resource under `whatsnew/` or an `s3:prefix` condition for `whatsnew/`

#### Scenario: Remove the retired data

- **GIVEN** the `whatsnew/` objects have been copied to a backup location outside the repository
- **WHEN** the operator lists the production bucket under `whatsnew/`
- **THEN** the listing contains no objects

#### Scenario: Revoke operator access to the retired prefix

- **WHEN** an IAM policy simulation evaluates `s3:GetObject` and `s3:PutObject` on a `whatsnew/` key for `naver-prod-deployer`
- **THEN** both actions are implicitly denied

<!-- @trace
source: 03-remove-whats-new
updated: 2026-12-04
code:
  - apps/backend/.env.example
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - infra/README.md
  - infra/api-gateway.yaml
  - infra/photo-resources.yaml
tests:
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/shared/api_gateway_test.go
  - infra/contract/shared/helpers_test.go
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: API routes reject malformed request bodies

The module `request_body` SHALL decide whether the JSON body of an API request can be used: `request_body.inspect_request_body` SHALL return either the parsed body or the reason the body cannot be used, and `request_body.read_request_body` SHALL return the parsed body of `inspect_request_body` called without options, or nothing when the body cannot be used. Every API route that reads a JSON body SHALL apply one of them before it reads any field of the body: the job service's `POST /api/photos` SHALL apply `inspect_request_body` with repeated member names rejected and numbers read as exact decimals, as the `backend-job-service` requirement "The job service accepts regular job submissions" describes, and the packaging service's `POST /api/packages` SHALL apply `read_request_body`, as the `backend-image-packaging` requirement "The packaging service answers the package routes" describes. Each route SHALL answer a rejected body with HTTP 400 and its own fixed `error` message, which SHALL NOT contain any text from the request, and with the headers that `response_builder.build_response` adds to every API response; the job service SHALL end its message with the error code that the `photo-jobs` requirement "Photo job submissions name the reason for a rejected request with an error code" assigns to the reason, and the packaging service's message SHALL carry no code. The check SHALL reject the body when any of the following holds: the first JSON value of the body text, after leading JSON whitespace, is not valid JSON, or parsing it fails, including a nesting depth that the JSON parser itself refuses and a number cut off after its decimal point, after `e` or `E`, or after the sign of its exponent, such as `1.` or `1e`, even when that number is the whole body; anything other than JSON whitespace follows that value, where JSON whitespace is only space, tab, line feed, and carriage return; the body contains `NaN`, `Infinity`, or `-Infinity`; unless the caller asks for numbers read as exact decimals, the body contains a number that overflows to infinity such as `1e400`; when the caller asks for it, an object at any depth names a member twice, whether or not the values are equal; the body is not empty and is marked `isBase64Encoded`, because base64 text is not decoded and never forms a JSON object; the parsed value is not a JSON object; or any string in the parsed body (object values, object keys, and array elements at any nesting depth) fails strict UTF-8 encoding, which happens only for a lone surrogate code point in U+D800–U+DFFF such as the one the JSON escape `\ud800` decodes to; when the caller asks to reject repeated member names, a string inside a value that a repeated member name replaces SHALL be checked in the same way. Neither function SHALL look at `isBase64Encoded` itself: a route that refuses every body marked `isBase64Encoded`, such as the job service's `POST /api/photos`, SHALL check the flag before it calls them. `inspect_request_body` SHALL report these reasons in this order: the first value is not valid JSON; data follows it; a string fails strict UTF-8 encoding; the value is not an object; a member name is repeated. Without the request to reject repeated member names, a member name that appears twice SHALL keep the value of its last occurrence, as the packaging route does; numbers read as exact decimals SHALL NOT make a body fail to parse or raise an error for their size, and a number whose exponent is too large for the decimal type, such as `1e9999999999999999999`, SHALL be read as a value that is neither a string, a JSON object, nor JSON null. While handling a rejected request, the route SHALL NOT call S3 and SHALL NOT invoke any Lambda function with either `InvocationType: "Event"` or `InvocationType: "RequestResponse"`. An event without a `body` field, an event whose `body` field holds JSON null, and an event whose `body` is an empty string SHALL be treated as an empty JSON object; a JSON null `body` field is distinct from the body text `null`, which parses to a value that is not a JSON object and is therefore rejected. A JSON escape pair that forms one valid character, such as `\ud83d\ude00` (😀), SHALL NOT be rejected. The check SHALL complete without a recursion error for every body that the JSON parser accepts, including a body nested 3000 levels deep. The Python photo function serves no API route and SHALL NOT apply this check.

#### Scenario: Reject a body that is not a standard JSON object

- **GIVEN** the job service receives `POST /api/photos` with the `Idempotency-Key` `00000000-0000-4000-8000-000000000042` and the listed body, and the packaging service receives `POST /api/packages` with the same body
- **WHEN** both handle their event
- **THEN** the job service returns HTTP 400 with `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：<code>）"}` for the listed job service code, and the packaging service returns HTTP 400 with `{"error": "請求內容格式錯誤，請檢查輸入後再試一次。"}`
- **AND** while handling the requests neither makes an S3 call, an `Event` invocation, or a `RequestResponse` invocation

##### Example: rejected body texts

| Body text | Job service code | Notes |
| --- | --- | --- |
| `{` | 2011 | not valid JSON |
| `[]` | 2013 | an array, not an object |
| `"abc"` | 2013 | a string, not an object |
| `1` | 2013 | a number, not an object |
| `null` | 2013 | JSON null, not an object |
| `{"x": ` followed by 10000 `[`, then 10000 `]`, then `}` | 2002 | deeper than the JSON parser accepts; the job service rejects its 20007 bytes before parsing |
| the base64 text of `{"job_id": "abc"}`, with `isBase64Encoded: true` | 2003 | base64 text is not decoded |
| `{"job_id": "abc", "indices": [NaN]}` | 2011 | non-standard constant |
| `{"job_id": "abc", "indices": [Infinity]}` | 2011 | non-standard constant |
| `{"job_id": "abc", "indices": [-Infinity]}` | 2011 | non-standard constant |
| `{"job_id": "abc", "indices": [1e400]}` | 2015 | overflows to infinity, which the packaging service rejects; the job service reads it as an exact decimal and rejects the member `job_id` |
| `{"blog_url": NaN}` | 2011 | non-standard constant outside `indices` |
| `1.` | 2011 | a number cut off after its decimal point |

#### Scenario: Reject a lone surrogate anywhere in the body

- **GIVEN** the listed route receives a body text that carries the six-character JSON escape `\ud800` exactly as API Gateway delivers it, and the job service request carries a valid `Idempotency-Key`
- **WHEN** the route handles the event
- **THEN** the response is the route's HTTP 400 for a malformed body, which for the job service ends with `（錯誤代碼：2017）`, no job or package is written, and no function is invoked

##### Example: where the lone surrogate sits

| Route | Request body | Notes |
| --- | --- | --- |
| `POST /api/photos` | `{"blog_url": "\ud800"}` | the field the route reads |
| `POST /api/packages` | `{"job_id": "\ud800"}` | the field the route reads |
| `POST /api/packages` | `{"job_id": "abc", "\ud800": 1}` | object keys are checked |
| `POST /api/packages` | `{"job_id": "abc", "indices": [0, "\ud800"]}` | array elements are checked |
| `POST /api/packages` | `{"job_id": "abc", "extra": <the string "\ud800" inside 3000 nested arrays>}` | the check finishes without a recursion error |

#### Scenario: Reject repeated member names only where the route asks for it

- **GIVEN** no stored jobs
- **WHEN** the job service receives `POST /api/photos` with the `Idempotency-Key` `00000000-0000-4000-8000-000000000042` and the body `{"blog_url": "https://blog.naver.com/user/12345", "blog_url": "https://blog.naver.com/user/12345"}`, and the packaging service receives `POST /api/packages` with the body `{"job_id": "first", "job_id": "second"}`
- **THEN** the job service returns HTTP 400 with `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2014）"}` and invokes no function
- **AND** the packaging service asks the job service for `get_packageable` of `second` and returns HTTP 404 with `{"error": "任務不存在"}`

#### Scenario: Report the reason a body cannot be used

- **WHEN** `request_body.inspect_request_body` is called with repeated member names rejected and numbers read as exact decimals, for an event whose body text is listed
- **THEN** it returns the listed reason and no parsed body, or the parsed body and no reason
- **AND** for the same body texts `request_body.read_request_body` returns `{"a": 2}` for `{"a": 1, "a": 2}`, `{"x": {"a": 2}}` for `{"x": {"a": 1, "a": 2}}`, `{"x": 1}` for `{"x": "\ud800", "x": 1}` and for `{"x": ["\ud800"], "x": 1}`, because without the request to reject repeated member names a replaced value is not checked, and nothing for every other listed body text, including `{"a": 1e400}` and `{"a": 1e9999999999999999999}`

##### Example: reasons by body text

| Body text | Reason | Notes |
| --- | --- | --- |
| `{` | the first value is not valid JSON | |
| `{"a": 1} x` | data follows the first value | |
| `{"a": "\ud800"}` | a string fails strict UTF-8 encoding | |
| `[]` | the value is not an object | |
| `{"a": 1, "a": 2}` | a member name is repeated | |
| `{"x": {"a": 1, "a": 2}}` | a member name is repeated | repeated inside a nested object |
| `{"x": "\ud800", "x": 1}` | a string fails strict UTF-8 encoding | the encoding reason comes before the repeated name, and the replaced value is checked |
| `{"x": ["\ud800"], "x": 1}` | a string fails strict UTF-8 encoding | the lone surrogate sits inside an array that the repeated name replaces |
| `{"a": 1e400}` | none; the parsed body holds the exact decimal `1e400` | |
| `{"a": 1e9999999999999999999}` | none; the parsed body holds, under `a`, a value that is neither a string, an object, nor null | the exponent is too large for a decimal |
| `1.` | the first value is not valid JSON | a number cut off after its decimal point |
| `1.5.` | data follows the first value | the complete number `1.5` is followed by `.` |
| U+000C followed by `{"a": 1}` | the first value is not valid JSON | U+000C is not JSON whitespace |
| `{"a": 1}` followed by U+000C | data follows the first value | U+000C is not JSON whitespace |

#### Scenario: Accept text with a valid surrogate pair

- **GIVEN** no job is stored for the identifier `中文한글😀`
- **WHEN** the packaging service receives `POST /api/packages` with the body `{"job_id": "中文한글\ud83d\ude00"}`, where `\ud83d\ude00` is the escape pair for 😀
- **THEN** the body passes the check, the job service receives `get_packageable` for `中文한글😀`, and the response is HTTP 404 with `{"error": "任務不存在"}`

#### Scenario: Treat an empty body as an empty object

- **GIVEN** the packaging service receives a `POST /api/packages` HTTP API event whose `body` is as listed
- **WHEN** it handles the event
- **THEN** the response is HTTP 400 with `{"error": "缺少 job_id 參數"}`, not the malformed-body message
- **AND** nothing is written to S3 and no function is invoked

##### Example: empty bodies

| Event `body` | Notes |
| --- | --- |
| an empty string | empty body text |
| no `body` field | the event carries no `body` key at all |
| JSON null (`None` in Python) | the `body` key is present but holds null; the body text `null` is a different case and is rejected |


<!-- @trace
source: fix-go-submission-edge-cases
updated: 2026-12-20
code:
  - .github/workflows/web-ci.yml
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
  - apps/backend/src/blog_url.py
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/packager/api.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/request_body.py
  - apps/backend/src/router.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/job_responses.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/package_responses.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/routes/photos.py
  - apps/backend/src/submission_request_errors.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - apps/web/CLAUDE.md
  - contracts/job/README.md
  - contracts/job/blog_urls.json
  - contracts/job/submission_request_errors.json
  - infra/README.md
  - infra/photo-resources.yaml
tests:
  - apps/backend-go/article_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/main_test.go
  - apps/backend-go/submission_error_codes_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_blog_url.py
  - apps/backend/tests/test_debug_output_scope.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_http_helpers.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_photo_submission_forward.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_routes.py
  - apps/backend/tests/test_submission_request_errors.py
  - apps/backend/tests/test_workers.py
  - apps/web/src/__tests__/lib/services/url-validator.test.ts
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: The photo function keeps collected log entries only for the current invocation

The collected log is the module-level list that `helper.get_logs()` returns; `helper.debug_print`, `helper.log_entry`, and `helper.log_event` add entries to it. The Python photo function (`app.lambda_handler`) SHALL empty the collected log at the start of every invocation, before it records any entry for the event, whatever the event is: an `_async_worker` event or an event that it ignores as the `backend-photo-extraction` requirement "The photo function runs only the extraction worker" describes. When an invocation returns or raises, the collected log SHALL hold only entries recorded during that invocation. Recording SHALL stay as it is: the three helpers SHALL keep adding entries regardless of `DEBUG_MODE` and SHALL keep printing exactly as before. The extraction worker SHALL still empty the collected log when it starts, so the extraction log that the worker sends with the job service's `save_extraction_log` SHALL hold only entries recorded after the worker started and no entry recorded during an earlier invocation.

#### Scenario: Do not carry entries across invocations

- **GIVEN** the job IDs A and B
- **WHEN** the photo function handles the listed earlier invocations and then the event `{"_async_worker": true, "_worker_type": "package", "job_id": B}`, all in the same process
- **THEN** `helper.get_logs()` contains no entry that mentions A
- **AND** the number of entries equals the number the photo function records when it handles only the event for B

##### Example: earlier invocations

| Earlier invocations | What they record |
| --- | --- |
| three events `{"_async_worker": true, "_worker_type": "package", "job_id": A}` | an event summary carrying `_worker_type` and `job_id`, and a `worker_event_ignored` entry carrying `job_id`, each |
| one event `{"_async_worker": true, "_worker_type": "thumbnail", "job_id": A}` | an event summary carrying `_worker_type` and `job_id`, and a `worker_event_ignored` entry carrying `job_id` |
| one HTTP API event for `POST /api/photos` with the body `{"blog_url": "https://blog.naver.com/user/1"}` | an event summary with the method and the path, and an `event_ignored` entry |

#### Scenario: Store only the worker's own entries in the extraction log

- **GIVEN** a dispatched regular job A whose extraction worker has not run yet, and a job ID B
- **WHEN** the photo function receives three events `{"_async_worker": true, "_worker_type": "package", "job_id": B}` and then runs the extraction worker for job A
- **THEN** the worker's `save_extraction_log` request for job A carries at least one log entry
- **AND** no entry in that request mentions B


<!-- @trace
source: stream-package-zip-and-ci-followups
updated: 2026-12-20
code:
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/helper.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/client.py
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
  - apps/backend/src/router.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/storage/s3.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - infra/README.md
  - infra/contract/platform/doc.go
  - infra/photo-resources.yaml
tests:
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_debug_output_scope.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_http_helpers.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_error_codes.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_routes.py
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
### Requirement: Debug output does not record request contents

When `DEBUG_MODE` is set, the Python photo function (`app.lambda_handler`), the job service function (`job_service_app.lambda_handler`), and the packaging service function (`packager_app.lambda_handler`) SHALL NOT print to standard output, and SHALL NOT add to the collected log, any of these parts of an API Gateway event: the body, the headers, the `requestContext` other than the HTTP method, `pathParameters`, `queryStringParameters`, `rawQueryString`, and `cookies`; nor any article URL that the request carries. This SHALL hold for every route that these functions answer and for every HTTP API event that the photo function ignores, as the `backend-photo-extraction` requirement "The photo function runs only the extraction worker" describes. This requirement covers the API Gateway event of the invocation that receives the request; it does not forbid identifiers that name a job or a package (`job_id`, which is the lowercased `Idempotency-Key`, and `package_id`), the `rawPath` in the photo function's summary, the response that a route returns to the caller (such as the `Response:` debug line of `GET /api/jobs/{job_id}`), or the fields of a later worker event (such as the `indices` that the packaging worker reads).

The photo function SHALL still record, with `helper.debug_print`, exactly one summary entry for each event before it runs or ignores the event: for an object with `_async_worker`, the summary SHALL name `_worker_type` when it is a string, or say that no usable type is given otherwise, and SHALL name `job_id` and `package_id` when each is a string; for an HTTP API event, meaning an object whose `requestContext` is an object holding an `http` object, the summary SHALL name the HTTP method and `rawPath` when each is a string; for any other event, the summary SHALL name only the type of the event. Building the summary SHALL NOT raise for any event. `request_body.read_request_body` SHALL NOT record the event or the parsed body; its rules and its result SHALL stay as the requirement "API routes reject malformed request bodies" describes. Lines printed with `helper.log_event`, such as `event_ignored`, `submit_rejected`, and `dispatch_failure`, SHALL keep the fields that their own requirements list.

#### Scenario: Keep request contents out of debug output

- **GIVEN** `DEBUG_MODE` is set, and the listed event carries `requestContext.accountId` `123456789012`, the header `x-forwarded-for: 203.0.113.7`, and the header `x-debug-marker: header-marker-7f3a`
- **WHEN** the listed function handles the event
- **THEN** neither standard output nor the collected log of any function that handled the event contains `123456789012`, `203.0.113.7`, `header-marker-7f3a`, or the listed body marker

##### Example: Events that carry request contents

| Event | Function that receives it | Body marker |
| --- | --- | --- |
| `POST /api/photos` with the body `{"blog_url": "https://blog.naver.com/bodymarkeruser/225000000011"}` and a valid `Idempotency-Key`, which the job service answers by creating the job and dispatching the worker | job service | `bodymarkeruser` |
| the same `POST /api/photos` event, which the photo function ignores: it returns `None` and prints one `event_ignored` line | photo function | `bodymarkeruser` |
| `POST /api/packages` with the body `{"job_id": <a completed job>, "indices": [0], "note": "body-marker-9c2e"}` | packaging service | `body-marker-9c2e` |

#### Scenario: Record a summary of each event in the photo function

- **GIVEN** `DEBUG_MODE` is set
- **WHEN** the photo function handles the listed event
- **THEN** the first entry of its collected log is the summary of the event, naming the listed values and none of the other fields of the event, and no other entry of its collected log is a summary of the event

##### Example: Event summaries

| Event | Summary names |
| --- | --- |
| HTTP API event with method `POST` and `rawPath` `/default/api/photos` | `POST` and `/default/api/photos` |
| `{"_async_worker": true, "_worker_type": "package", "job_id": "00000000-0000-4000-8000-000000000011", "note": "field-marker-5d1b"}` | `package` and `00000000-0000-4000-8000-000000000011`, and not `field-marker-5d1b` |
| `{"_async_worker": true, "_worker_type": 7, "job_id": 123}` | that no usable `_worker_type` is given, and no `job_id` |
| `["not", "an", "object"]` | only the type `list` |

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
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/submission.py
  - apps/backend/src/packager/api.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/request_body.py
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
tests:
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_debug_output_scope.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_http_helpers.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_photo_submission_forward.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_routes.py
  - apps/backend/tests/test_workers.py
  - infra/contract/shared/photo_resources_test.go
-->
