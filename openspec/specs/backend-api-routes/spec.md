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

模組 `request_body` SHALL 決定 API 請求的 JSON 本文能不能使用：`request_body.inspect_request_body` SHALL 回傳解析後的本文，或本文不能使用的原因；`request_body.read_request_body` SHALL 回傳不帶選項呼叫 `inspect_request_body` 得到的本文，本文不能使用時什麼都不回傳。

**哪些路由要檢查**：每一條讀取 JSON 本文的 API 路由，SHALL 在讀取本文的任何欄位之前先套用其中一個：任務服務的 `POST /api/photos` SHALL 套用 `inspect_request_body`，拒絕重複的成員名稱，並以精確的十進位數讀取數字，如 `backend-job-service` 需求「The job service accepts regular job submissions」所述；打包服務的 `POST /api/packages` SHALL 套用 `read_request_body`，如 `backend-image-packaging` 需求「The packaging service answers the package routes」所述。Python 的照片函式沒有提供 API 路由，SHALL NOT 套用這個檢查。

**怎麼回應**：被拒絕的本文，每條路由 SHALL 回 HTTP 400 與自己固定的 `error` 訊息，SHALL NOT 包含請求裡的任何文字，並帶 `response_builder.build_response` 為每個 API 回應加上的標頭。任務服務 SHALL 在訊息結尾加上 `photo-jobs` 需求「Photo job submissions name the reason for a rejected request with an error code」為那個原因指定的錯誤代碼；打包服務的訊息 SHALL NOT 帶代碼。處理被拒絕的請求時，路由 SHALL NOT 呼叫 S3，也 SHALL NOT 以 `InvocationType: "Event"` 或 `InvocationType: "RequestResponse"` 呼叫任何 Lambda 函式。

**什麼會被拒絕**：下列任何一項成立時，檢查 SHALL 拒絕本文：

- 略過開頭的 JSON 空白字元之後，本文的第一個 JSON 值不是合法的 JSON，或解析失敗，包括 JSON 解析器自己拒絕的巢狀深度，以及在小數點之後、`e` 或 `E` 之後，或指數的正負號之後中斷的數字，例如 `1.` 或 `1e`，即使那個數字就是整個本文。
- 那個值之後還有 JSON 空白字元以外的內容；JSON 空白字元只有空格、tab、換行與歸位。
- 本文含有 `NaN`、`Infinity` 或 `-Infinity`。
- 呼叫端沒有要求以精確的十進位數讀取數字，而本文含有會溢位成無限大的數字，例如 `1e400`。
- 呼叫端要求時，任何深度的物件有重複的成員名稱，不論值是否相同。
- 解析後的值不是 JSON 物件。
- 解析後的本文裡有任何字串（任何巢狀深度的物件值、物件的名稱與陣列元素）無法以嚴格的 UTF-8 編碼。只有落單的代理字元 U+D800–U+DFFF 會這樣，例如 JSON 跳脫 `\ud800` 解碼得到的字元。呼叫端要求拒絕重複的成員名稱時，被重複名稱取代的值裡的字串 SHALL 以同樣的方式檢查。

**base64 本文**：兩個函式都 SHALL NOT 查看 `isBase64Encoded`。API Gateway 標成 `isBase64Encoded` 的本文是 base64 文字，兩個函式不先解碼，所以這種不是空的本文不會是 JSON 物件，會照上面的條件被拒絕；標了旗標、但文字本身是合法 JSON 物件的本文照常解析。要拒絕所有標成 `isBase64Encoded` 的本文的路由，例如任務服務的 `POST /api/photos`，SHALL 在呼叫這兩個函式之前先檢查旗標。

**原因的順序**：`inspect_request_body` SHALL 依這個順序回報原因：第一個值不是合法的 JSON；後面還有資料；有字串無法以嚴格的 UTF-8 編碼；值不是物件；成員名稱重複。

**照常接受的內容**：

- 沒有要求拒絕重複的成員名稱時，出現兩次的名稱 SHALL 保留最後一次的值，打包路由就是這樣。
- 以精確的十進位數讀取的數字 SHALL NOT 因為大小讓本文解析失敗或發生錯誤；指數大到十進位型別放不下的數字，例如 `1e9999999999999999999`，SHALL 讀成一個不是字串、不是 JSON 物件也不是 JSON null 的值。
- 事件沒有 `body` 欄位、`body` 欄位是 JSON null，或 `body` 是空字串時，SHALL 當成空的 JSON 物件。`body` 欄位是 JSON null 和本文文字 `null` 不同，後者解析後不是 JSON 物件，所以會被拒絕。
- 組成一個有效字元的一對 JSON 跳脫，例如 `\ud83d\ude00`（😀），SHALL NOT 被拒絕。
- JSON 解析器接受的每一個本文，包括 3000 層巢狀的本文，檢查 SHALL 都能完成，不發生遞迴錯誤。

#### Scenario: Reject a body that is not a standard JSON object

- **GIVEN** 任務服務收到 `POST /api/photos`，帶 `Idempotency-Key` `00000000-0000-4000-8000-000000000042` 與表列的本文；打包服務收到 `POST /api/packages` 與相同的本文
- **WHEN** 兩個處理函式處理各自的事件
- **THEN** 任務服務以表列的代碼回 HTTP 400 與 `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：<code>）"}`，打包服務回 HTTP 400 與 `{"error": "請求內容格式錯誤，請檢查輸入後再試一次。"}`
- **AND** 處理請求時兩者都沒有呼叫 S3，也沒有 `Event` 或 `RequestResponse` 的呼叫

##### Example: rejected body texts

| 本文文字 | 任務服務的代碼 | 說明 |
| --- | --- | --- |
| `{` | 2011 | 不是合法的 JSON |
| `[]` | 2013 | 陣列，不是物件 |
| `"abc"` | 2013 | 字串，不是物件 |
| `1` | 2013 | 數字，不是物件 |
| `null` | 2013 | JSON null，不是物件 |
| `{"x": ` 後面接 10000 個 `[`、10000 個 `]`，再接 `}` | 2002 | 比 JSON 解析器接受的還深；任務服務在解析之前就因為 20007 位元組而拒絕 |
| `{"job_id": "abc"}` 的 base64 文字，帶 `isBase64Encoded: true` | 2003 | base64 文字不會解碼 |
| `{"job_id": "abc", "indices": [NaN]}` | 2011 | 非標準的常數 |
| `{"job_id": "abc", "indices": [Infinity]}` | 2011 | 非標準的常數 |
| `{"job_id": "abc", "indices": [-Infinity]}` | 2011 | 非標準的常數 |
| `{"job_id": "abc", "indices": [1e400]}` | 2015 | 會溢位成無限大，打包服務拒絕；任務服務讀成精確的十進位數，因為成員 `job_id` 而拒絕 |
| `{"blog_url": NaN}` | 2011 | `indices` 以外的非標準常數 |
| `1.` | 2011 | 在小數點之後中斷的數字 |

#### Scenario: Reject a lone surrogate anywhere in the body

- **GIVEN** 表列的路由收到的本文文字，含有 API Gateway 原樣送來的六個字元 JSON 跳脫 `\ud800`；任務服務的請求帶有效的 `Idempotency-Key`
- **WHEN** 路由處理這個事件
- **THEN** 回應是那條路由對格式錯誤本文的 HTTP 400，任務服務的訊息以 `（錯誤代碼：2017）` 結尾；沒有寫入任務或打包，也沒有呼叫函式

##### Example: where the lone surrogate sits

| 路由 | 請求本文 | 說明 |
| --- | --- | --- |
| `POST /api/photos` | `{"blog_url": "\ud800"}` | 路由會讀的欄位 |
| `POST /api/packages` | `{"job_id": "\ud800"}` | 路由會讀的欄位 |
| `POST /api/packages` | `{"job_id": "abc", "\ud800": 1}` | 物件的名稱也會檢查 |
| `POST /api/packages` | `{"job_id": "abc", "indices": [0, "\ud800"]}` | 陣列的元素也會檢查 |
| `POST /api/packages` | `{"job_id": "abc", "extra": <包在 3000 層陣列裡的字串 "\ud800">}` | 檢查能完成，不發生遞迴錯誤 |

#### Scenario: Reject repeated member names only where the route asks for it

- **GIVEN** 沒有保存的任務
- **WHEN** 任務服務收到 `POST /api/photos`，帶 `Idempotency-Key` `00000000-0000-4000-8000-000000000042` 與本文 `{"blog_url": "https://blog.naver.com/user/12345", "blog_url": "https://blog.naver.com/user/12345"}`；打包服務收到 `POST /api/packages`，本文是 `{"job_id": "first", "job_id": "second"}`
- **THEN** 任務服務回 HTTP 400 與 `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2014）"}`，沒有呼叫函式
- **AND** 打包服務向任務服務要求 `second` 的 `get_packageable`，回 HTTP 404 與 `{"error": "任務不存在"}`

#### Scenario: Report the reason a body cannot be used

- **WHEN** 以「拒絕重複的成員名稱、以精確的十進位數讀取數字」呼叫 `request_body.inspect_request_body`，事件的本文文字如表列
- **THEN** 回傳表列的原因而沒有解析後的本文，或回傳解析後的本文而沒有原因
- **AND** 對相同的本文文字，`request_body.read_request_body` 對 `{"a": 1, "a": 2}` 回傳 `{"a": 2}`，對 `{"x": {"a": 1, "a": 2}}` 回傳 `{"x": {"a": 2}}`，對 `{"x": "\ud800", "x": 1}` 與 `{"x": ["\ud800"], "x": 1}` 回傳 `{"x": 1}`，因為沒有要求拒絕重複的成員名稱時不檢查被取代的值；對表列的其他本文文字，包括 `{"a": 1e400}` 與 `{"a": 1e9999999999999999999}`，什麼都不回傳

##### Example: reasons by body text

| 本文文字 | 原因 | 說明 |
| --- | --- | --- |
| `{` | 第一個值不是合法的 JSON | |
| `{"a": 1} x` | 第一個值後面還有資料 | |
| `{"a": "\ud800"}` | 有字串無法以嚴格的 UTF-8 編碼 | |
| `[]` | 值不是物件 | |
| `{"a": 1, "a": 2}` | 成員名稱重複 | |
| `{"x": {"a": 1, "a": 2}}` | 成員名稱重複 | 在內層的物件重複 |
| `{"x": "\ud800", "x": 1}` | 有字串無法以嚴格的 UTF-8 編碼 | 編碼的原因排在名稱重複之前，而且會檢查被取代的值 |
| `{"x": ["\ud800"], "x": 1}` | 有字串無法以嚴格的 UTF-8 編碼 | 落單的代理字元在被重複名稱取代的陣列裡 |
| `{"a": 1e400}` | 無；解析後的本文是精確的十進位數 `1e400` | |
| `{"a": 1e9999999999999999999}` | 無；解析後的本文在 `a` 底下是不是字串、不是物件也不是 null 的值 | 指數大到十進位型別放不下 |
| `1.` | 第一個值不是合法的 JSON | 在小數點之後中斷的數字 |
| `1.5.` | 第一個值後面還有資料 | 完整的數字 `1.5` 後面接著 `.` |
| U+000C 後面接 `{"a": 1}` | 第一個值不是合法的 JSON | U+000C 不是 JSON 空白字元 |
| `{"a": 1}` 後面接 U+000C | 第一個值後面還有資料 | U+000C 不是 JSON 空白字元 |

#### Scenario: Accept text with a valid surrogate pair

- **GIVEN** 沒有識別碼是 `中文한글😀` 的任務
- **WHEN** 打包服務收到 `POST /api/packages`，本文是 `{"job_id": "中文한글\ud83d\ude00"}`，其中 `\ud83d\ude00` 是 😀 的一對跳脫
- **THEN** 本文通過檢查，任務服務收到 `中文한글😀` 的 `get_packageable`，回應是 HTTP 404 與 `{"error": "任務不存在"}`

#### Scenario: Treat an empty body as an empty object

- **GIVEN** 打包服務收到 `POST /api/packages` 的 HTTP API 事件，`body` 如表列
- **WHEN** 它處理這個事件
- **THEN** 回應是 HTTP 400 與 `{"error": "缺少 job_id 參數"}`，不是格式錯誤的訊息
- **AND** 沒有寫入 S3，也沒有呼叫函式

##### Example: empty bodies

| 事件的 `body` | 說明 |
| --- | --- |
| 空字串 | 本文文字是空的 |
| 沒有 `body` 欄位 | 事件完全沒有 `body` 這個名稱 |
| JSON null（Python 是 `None`） | 有 `body` 欄位但值是 null；本文文字 `null` 是另一種情況，會被拒絕 |


<!-- @trace
source: align-go-submission-outcomes
updated: 2026-12-24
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
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/request_body.py
  - apps/backend/src/router.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/submission_request_errors.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - apps/web/CLAUDE.md
  - contracts/job/README.md
  - contracts/job/blog_urls.json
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
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_routes.py
  - apps/backend/tests/test_submission_request_errors.py
  - apps/backend/tests/test_workers.py
  - apps/web/src/__tests__/lib/services/url-validator.test.ts
  - infra/contract/shared/photo_resources_test.go
  - apps/backend-go/submission_test.go
  - apps/backend-go/dispatch_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend-go/infra_contract_test.go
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
