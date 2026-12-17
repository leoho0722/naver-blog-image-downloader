# backend-api-routes Specification

## Purpose

Defines which HTTP routes the backend exposes through the test and production APIs. It records that the What's New endpoint, which only served the discontinued mobile app, is retired together with its stored data and access rights.

## Requirements

### Requirement: The What's New endpoint is retired

The Python backend SHALL NOT register a handler for `/api/whatsNew`, and the shared API template SHALL NOT define a route for that path in any environment. A `POST /api/whatsNew` request SHALL receive HTTP 404 and SHALL NOT cause the backend to read or write any object in the photo bucket.

#### Scenario: Reject a What's New request at the backend

- **GIVEN** the Python function receives an HTTP API event for `POST /api/whatsNew` with the body `{"version": "1.6.1", "locale": "zh-TW"}`
- **WHEN** `lambda_handler` processes the event
- **THEN** the response status is 404 and the body's `error` is `未知的路徑: /api/whatsNew`
- **AND** the function makes no call to the photo bucket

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
source: 03-remove-whats-new
updated: 2026-12-04
code:
  - apps/backend/.env.example
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/job_store/__init__.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/tests/api.http
  - infra/README.md
  - infra/api-gateway.yaml
  - infra/photo-resources.yaml
tests:
  - apps/backend/tests/test_routes.py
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
### Requirement: The photo function rejects malformed request bodies

When the Python photo function (`app.lambda_handler`) receives an HTTP API event, it SHALL first look up the route for the request's path and method. When no route matches, it SHALL return the existing HTTP 404 with `{"error": "未知的路徑: <path>"}` without parsing the request body. When a route matches, it SHALL parse and check the request body before reading `action` or calling the route handler, and SHALL reject the body when any of the following holds: the body text is not valid JSON, or parsing it fails, including a nesting depth that the JSON parser itself refuses; the body contains `NaN`, `Infinity`, `-Infinity`, or a number that overflows to infinity such as `1e400`; the parsed value is not a JSON object; or any string in the parsed body (object values, object keys, and array elements at any nesting depth) fails strict UTF-8 encoding, which happens only for a lone surrogate code point in U+D800–U+DFFF such as the one the JSON escape `\ud800` decodes to. A rejected body SHALL receive HTTP 400 with `{"error": "請求內容格式錯誤，請檢查輸入後再試一次。"}` and the same CORS headers as the function's other responses. While handling such a request, the function SHALL NOT call S3, SHALL NOT invoke any Lambda function with either `InvocationType: "Event"` or `InvocationType: "RequestResponse"`, and SHALL NOT create any AWS client. This response SHALL take precedence over every action-specific response, and its body SHALL NOT contain any text from the request. An event without a `body` field, an event whose `body` field holds JSON null, and an event whose `body` is an empty string SHALL be treated as an empty JSON object, as before; a JSON null `body` field is distinct from the body text `null`, which parses to a value that is not a JSON object and is therefore rejected. A JSON escape pair that forms one valid character, such as `\ud83d\ude00` (😀), SHALL NOT be rejected. The check SHALL complete without a recursion error for every body that the JSON parser accepts, including a body nested 3000 levels deep. Async worker events (carrying `_async_worker`) and `OPTIONS` preflight requests SHALL NOT be subject to this check, and requests whose body passes the check SHALL behave exactly as before.

#### Scenario: Reject a body that is not a standard JSON object

- **GIVEN** the photo function receives a `POST /api/photos` HTTP API event whose `body` is the listed text
- **WHEN** `lambda_handler` processes the event
- **THEN** the response is HTTP 400 with `{"error": "請求內容格式錯誤，請檢查輸入後再試一次。"}`
- **AND** while handling the request the function makes no S3 call, no `Event` invocation, and no `RequestResponse` invocation, and creates no AWS client

##### Example: rejected body texts

| Body text | Notes |
| --- | --- |
| `{` | not valid JSON |
| `[]` | an array, not an object |
| `"abc"` | a string, not an object |
| `1` | a number, not an object |
| `null` | JSON null, not an object |
| `{"x": ` followed by 10000 `[`, then 10000 `]`, then `}` | deeper than the JSON parser accepts |
| the base64 text of `{"action": "status", "job_id": "abc"}`, with `isBase64Encoded: true` | base64 text is not decoded |
| `{"action": "package", "job_id": "abc", "indices": [NaN]}` | non-standard constant |
| `{"action": "package", "job_id": "abc", "indices": [Infinity]}` | non-standard constant |
| `{"action": "package", "job_id": "abc", "indices": [-Infinity]}` | non-standard constant |
| `{"action": "package", "job_id": "abc", "indices": [1e400]}` | overflows to infinity |
| `{"action": "download", "blog_url": NaN}` | non-standard constant outside `indices` |

#### Scenario: Reject a lone surrogate in each photos action

- **GIVEN** the photo function receives a `POST /api/photos` HTTP API event whose body text carries the six-character JSON escape `\ud800` exactly as API Gateway delivers it
- **WHEN** `lambda_handler` processes the event
- **THEN** the response is HTTP 400 with `{"error": "請求內容格式錯誤，請檢查輸入後再試一次。"}`
- **AND** while handling the request the function makes no S3 call, no `Event` invocation, and no `RequestResponse` invocation, and creates no AWS client

##### Example: rejected request bodies with a lone surrogate

| Request body | Response before this change, measured with S3 keys encoded as strictly as botocore does |
| --- | --- |
| `{"action": "\ud800"}` | HTTP 400 echoing the lone surrogate in `未知的 action: …` |
| `{"action": "download", "blog_url": "\ud800"}` | unhandled `UnicodeEncodeError` while writing the job |
| `{"action": "status", "job_id": "\ud800"}` | unhandled `UnicodeEncodeError` while building the S3 key |
| `{"action": "package", "job_id": "\ud800"}` | packaging service function error, unhandled `ServiceInvocationError` |
| `{"action": "package_status", "package_id": "\ud800"}` | packaging service function error, unhandled `ServiceInvocationError` |

#### Scenario: Reject a lone surrogate outside the fields the action uses

- **GIVEN** the photo function receives a `POST /api/photos` HTTP API event whose body is otherwise a valid download submission with `blog_url` `https://blog.naver.com/user/1`
- **WHEN** the body also carries a lone surrogate in a place the action does not read
- **THEN** the response is HTTP 400 with `{"error": "請求內容格式錯誤，請檢查輸入後再試一次。"}`
- **AND** no job is written and no worker is invoked

##### Example: where the lone surrogate sits

| Extra content in the body | Notes |
| --- | --- |
| an object key `"\ud800"` with value `1` | object keys are checked |
| `"indices": [0, "\ud800"]` | array elements are checked |
| `"extra"` holding the string `"\ud800"` inside 3000 nested arrays | the check finishes without a recursion error |

#### Scenario: Accept text with a valid surrogate pair

- **GIVEN** the photo function receives a `POST /api/photos` HTTP API event for `{"action": "download", "blog_url": "https://blog.naver.com/user/1?q=中文한글\ud83d\ude00"}`, where `\ud83d\ude00` is the escape pair for 😀
- **WHEN** `lambda_handler` processes the event
- **THEN** the response is HTTP 202 with a `job_id` and `status: "processing"`
- **AND** the stored job's `blog_url` equals `https://blog.naver.com/user/1`, the normalized URL of the submitted article

#### Scenario: Treat an empty body as an empty object

- **GIVEN** the photo function receives a `POST /api/photos` HTTP API event whose `body` is as listed
- **WHEN** `lambda_handler` processes the event
- **THEN** the response is HTTP 400 with `{"error": "缺少 blog_url 參數"}`, as before this change
- **AND** nothing is written to S3 and no worker is invoked

##### Example: empty bodies

| Event `body` | Notes |
| --- | --- |
| an empty string | empty body text |
| no `body` field | the event carries no `body` key at all |
| JSON null (`None` in Python) | the `body` key is present but holds null; the body text `null` is a different case and is rejected |

#### Scenario: Return 404 for an unknown path without parsing the body

- **GIVEN** the photo function receives a `POST /api/whatsNew` HTTP API event whose `body` is `{`
- **WHEN** `lambda_handler` processes the event
- **THEN** the response is HTTP 404 with `{"error": "未知的路徑: /api/whatsNew"}`
- **AND** the function makes no call to the photo bucket


<!-- @trace
source: 01-share-job-submission-rules
updated: 2026-12-17
code:
  - .github/workflows/web-ci.yml
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/http.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/blog_url.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/router.py
  - apps/backend/src/routes/photos.py
  - apps/backend/uv.lock
  - apps/web/CLAUDE.md
  - contracts/job/README.md
  - contracts/job/blog_urls.json
  - infra/README.md
tests:
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_blog_url.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/web/src/__tests__/lib/services/url-validator.test.ts
-->

---
### Requirement: The photo function keeps collected log entries only for the current invocation

The collected log is the module-level list that `helper.get_logs()` returns; `helper.debug_print`, `helper.log_entry`, and `helper.log_event` add entries to it. The Python photo function (`app.lambda_handler`) SHALL empty the collected log at the start of every invocation, before it records any entry for the event, whatever the event is: an HTTP API event for a known route, an event for an unknown route, a CORS preflight, an event whose body fails the request body check, or an `_async_worker` event. When an invocation returns or raises, the collected log SHALL hold only entries recorded during that invocation. Recording SHALL stay as it is: the three helpers SHALL keep adding entries regardless of `DEBUG_MODE` and SHALL keep printing exactly as before. The extraction worker SHALL still empty the collected log when it starts, so the extraction log stored at `jobs/{job_id}/{job_id}_logs.json` SHALL hold only entries recorded after the worker started and no entry recorded during an earlier invocation.

#### Scenario: Do not carry entries across invocations

- **GIVEN** stored jobs A and B
- **WHEN** the photo function handles the listed earlier invocations and then a `status` request for job B, all in the same process
- **THEN** `helper.get_logs()` contains no entry that mentions job A's `job_id`
- **AND** the number of entries equals the number the photo function records when it handles only the `status` request for job B

##### Example: earlier invocations

| Earlier invocations | What they record today |
| --- | --- |
| three `POST /api/photos` requests with body `{"action": "status", "job_id": <job A>}` | four entries each, two of them holding the whole event |
| one `POST /api/photos` request whose body text is `{"action": "status", "job_id": "<job A>"` (no closing brace) | the whole event twice (`Event:` and `Raw Event:`), then HTTP 400 for the malformed body |
| one `POST /api/unknown` request with body `{"job_id": "<job A>"}` | the whole event (`Event:`), then HTTP 404 |
| one event `{"_async_worker": true, "_worker_type": "package", "job_id": <job A>}` | the event and a `worker_event_ignored` entry carrying `job_id` |

#### Scenario: Store only the worker's own entries in the extraction log

- **GIVEN** a submitted job A whose extraction worker has not run yet, and a stored job B
- **WHEN** the photo function handles three `status` requests for job B and then runs the extraction worker for job A
- **THEN** `jobs/{A}/{A}_logs.json` holds `{"job_id": <A>, "logs": [...]}` with at least one entry
- **AND** no entry in that log mentions job B's `job_id`

<!-- @trace
source: clear-debug-logs-per-invocation
updated: 2026-12-11
code:
  - apps/backend/CLAUDE.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/helper.py
  - apps/backend/src/packager_app.py
  - apps/backend/uv.lock
tests:
  - apps/backend/tests/test_invocation_log_scope.py
-->