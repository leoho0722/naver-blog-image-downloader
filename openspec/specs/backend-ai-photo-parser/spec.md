# backend-ai-photo-parser Specification

## Purpose

Provide AI-assisted extraction of high-quality photos from public Naver Blog posts in the test and production environments, each on its own resources. Publish extraction jobs in the existing S3 format so Python can serve job status and deliver ZIP downloads.

## Requirements

### Requirement: API submits AI photo extraction asynchronously

The test and production API Gateway deployments SHALL each route `POST /api/photos/agent` to the Go backend of the same environment. The request SHALL contain a `blog_url` identifying a single public Naver Blog article on `blog.naver.com` or `m.blog.naver.com` over HTTPS and a UUID in the `Idempotency-Key` header. The request body SHALL be a JSON object that has no member other than a single member named exactly `blog_url`, in lowercase, and in which no object at any depth names a member twice; a `blog_url` member holding JSON null SHALL be treated as a missing article URL. A body whose top-level value is not a JSON object, including the body text `null`, or that repeats `blog_url` with equal or different values, names a member that differs from `blog_url` only in letter case such as `BLOG_URL`, names any other member, or holds a `\u` escape of a lone surrogate anywhere, including in the query or fragment of `blog_url`, SHALL be answered with HTTP 400 and the plain-language message that asks the user to reload the page, and SHALL NOT be answered with the article URL message, create a job, or dispatch. Go SHALL read the first JSON value of the body completely before it reads its members: any error while reading the body, including the end of the input before the value is complete, SHALL count as malformed JSON, and an object SHALL end only at its matching `}`. Go SHALL read every number in the body as its text, so that the size of a number, such as `1e400`, `1e9999999999999999999`, or an integer of any length, SHALL NOT make the body malformed. Every HTTP 400 of this route SHALL carry the error code that the `photo-jobs` requirement "Photo job submissions name the reason for a rejected request with an error code" assigns, in the `error` message and as `error_code` and `error_meaning` of the `submit_rejected` line, which keeps its `reason` and `detail`. Go SHALL handle a request as the AI submission only when its raw path is exactly `/api/photos/agent`, or when the request names a stage and its raw path is exactly `/<stage>/api/photos/agent`; Go SHALL compare the raw path with `/api/photos/agent` before it removes any stage prefix, so a stage named `api` SHALL NOT turn `/api/photos/agent` into another path. Any other raw path SHALL receive HTTP 404. A request to the AI route whose method is not POST SHALL receive HTTP 405 with the header `Allow: POST`, and SHALL NOT call the job service or dispatch. Go SHALL accept a `blog_url` only when `NormalizeBlogURL` accepts it under the article URL check of the `photo-jobs` requirement "Photo jobs accept only single Naver blog article URLs", which accepts the article forms `/{blogId}/{logNo}`, `/PostView.naver?blogId=…&logNo=…`, `/PostView.nhn?blogId=…&logNo=…`, and `/{blogId}?logNo=…` with other query parameters ignored, and SHALL use the normalized URL that the check returns, `https://blog.naver.com/{blogId}/{logNo}`, as the job's `blog_url`. The Go backend SHALL create the initial job through the job service's `create`, which persists it with `expires_at` set to 8 minutes after submission, and SHALL return HTTP 202 with `job_id` and `status: "processing"` after confirming background dispatch or worker receipt. When the Lambda initialization could not configure the photo parser, the endpoint SHALL return HTTP 503 without creating a job or dispatching. Dispatch outcomes SHALL be classified as confirmed, unknown, or definitely rejected: timeouts, missing responses, Lambda throttling (HTTP 429), function update conflicts (HTTP 409), and service-side errors SHALL be unknown and SHALL leave the job processing with an HTTP 503 response; only errors that a retry cannot change, such as access denied, missing function, or invalid request (HTTP 400, 403, 404, 413), SHALL be definite rejections for which the Go backend calls the job service's `reject_dispatch`, which persists the job as `failed`, and the endpoint SHALL return HTTP 500 with an `error` message. Each environment's API, Lambda functions and their asynchronous workers, IAM roles and policies, and the S3 bucket for jobs and ZIP files SHALL be that environment's own resources: a test request SHALL NOT reach a production resource, and a production request SHALL NOT reach a test resource. The production Web build SHALL use the production API configuration. Error messages returned to the Web SHALL use plain language that a non-technical user can act on and SHALL NOT ask the user to act on internal identifiers such as the `Idempotency-Key`.

#### Scenario: Accept an eligible test request

- **WHEN** a client submits a valid public Naver Blog article to the test AI endpoint and background dispatch succeeds
- **THEN** the endpoint returns HTTP 202 with a job ID and `status: "processing"` while extraction proceeds in the background, and the stored job expires 8 minutes after submission

#### Scenario: Accept the named test stage route

- **GIVEN** HTTP API payload format 2.0 provides a named stage and a raw path prefixed with that same stage
- **WHEN** the request targets `POST /api/photos/agent` after removing that prefix
- **THEN** Go handles the request as an AI submission

#### Scenario: Accept the AI route under a stage named api

- **GIVEN** HTTP API payload format 2.0 names the stage `api`, and the job service creates the job and confirms the dispatch
- **WHEN** a client submits a valid article with a valid `Idempotency-Key` and the listed raw path
- **THEN** the endpoint answers as listed, and only an accepted request calls the job service's `create` and dispatches a background event

##### Example: raw paths under the stage `api`

| Raw path | Response | Notes |
| --- | --- | --- |
| `/api/photos/agent` | HTTP 202 | the route without the stage prefix |
| `/api/api/photos/agent` | HTTP 202 | the route with the stage prefix |
| `/photos/agent` | HTTP 404 | neither the route nor the route with the stage prefix |

#### Scenario: Accept common Naver share URL forms

- **WHEN** a client submits an article URL in any supported form
- **THEN** Go sends the normalized article URL to the job service's `create`, and the stored job contains that URL

##### Example: Normalize supported article URLs

| Submitted `blog_url` | Stored article URL |
| --- | --- |
| `https://blog.naver.com/user/12345` | `https://blog.naver.com/user/12345` |
| `https://m.blog.naver.com/PostView.naver?blogId=user&logNo=12345` | `https://blog.naver.com/user/12345` |
| `https://blog.naver.com/PostView.nhn?blogId=user&logNo=12345` | `https://blog.naver.com/user/12345` |
| `https://blog.naver.com/user?Redirect=Log&logNo=12345` | `https://blog.naver.com/user/12345` |

#### Scenario: Reject an invalid article URL

- **WHEN** a client submits a missing URL, a non-HTTPS URL, a URL for an unsupported host, a blog home URL without an article number, or a missing or invalid `Idempotency-Key`
- **THEN** the endpoint returns HTTP 400 and starts no extraction job

#### Scenario: Reject the spellings that the Web rejects

- **GIVEN** a valid `Idempotency-Key`
- **WHEN** a client submits a listed `blog_url` to the AI endpoint
- **THEN** the endpoint returns HTTP 400 with `{"error": "請貼上單篇 Naver 部落格文章的網址。（錯誤代碼：2022）"}`, calls no job service operation, and dispatches no background event

##### Example: spellings that Go accepted before the rule was shared

| `blog_url` | Why it is rejected |
| --- | --- |
| `https://blog.naver.com:/user/12345` | empty port |
| `https://blog.naver.com/user/12345?a=1;b=2` | `;` in the query |
| `https://blog.naver.com/user/12345?x=%FF` | a query part that does not decode to UTF-8 |
| `https://blog.naver.com/user/12345?q=a` followed by a backslash | backslash in the query |
| `https://blog.naver.com/user/12345#a` followed by U+0000 | control character in the fragment |
| `https://blog.naver.com/한글%2F12345` | encoded `/` in the path |

#### Scenario: Explain a malformed request without blaming the URL

- **WHEN** a client submits a supported article URL together with an unknown body field or without an `Idempotency-Key`
- **THEN** the endpoint returns HTTP 400 with an `error` that asks the user to reload the page and try again, and the `error` does not ask the user to paste a different URL

#### Scenario: Reject a body that repeats or misspells blog_url

- **GIVEN** a valid `Idempotency-Key`
- **WHEN** a client submits the listed body to the AI endpoint
- **THEN** the endpoint returns HTTP 400 with `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：<code>）"}` for the listed code, the `submit_rejected` line carries `reason: "invalid_request"` and that `error_code`, calls no job service operation, and dispatches no background event

##### Example: bodies that Go accepted before the member check

| Body text | Code | Why it is rejected |
| --- | --- | --- |
| `{"blog_url": "https://blog.naver.com/user/12345", "blog_url": "https://blog.naver.com/user/67890"}` | 2014 | `blog_url` appears twice with different values |
| `{"blog_url": "https://blog.naver.com/user/12345", "blog_url": "https://blog.naver.com/user/12345"}` | 2014 | `blog_url` appears twice with the same value |
| `{"BLOG_URL": "https://blog.naver.com/user/12345"}` | 2015 | the only member differs from `blog_url` in letter case |
| `{"blog_url": "https://blog.naver.com/user/12345", "Blog_Url": "https://blog.naver.com/user/12345"}` | 2015 | a second member differs from `blog_url` in letter case |
| `null` | 2013 | the top-level value is JSON null, not an object |

#### Scenario: Reject a body that ends before its JSON value is complete

- **GIVEN** a valid `Idempotency-Key`
- **WHEN** a client submits the listed body text to the AI endpoint
- **THEN** the endpoint returns HTTP 400 with `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2011）"}`, calls no job service operation, and dispatches no background event

##### Example: incomplete bodies

| Body text | Notes |
| --- | --- |
| `{"blog_url": "https://blog.naver.com/user/12345"` | the closing brace is missing |
| `{` | only the opening brace |
| three spaces | only whitespace |
| `1.` | a number cut off after its decimal point |
| `1e+` | a number cut off after the sign of its exponent |

#### Scenario: Classify a number of any size by where it sits

- **GIVEN** a valid `Idempotency-Key`
- **WHEN** a client submits the listed body text to the AI endpoint
- **THEN** the endpoint returns HTTP 400 with `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：<code>）"}` for the listed code, calls no job service operation, and dispatches no background event

##### Example: numbers too large for a floating-point value

| Body text | Code | Why it is rejected |
| --- | --- | --- |
| `1e400` | 2013 | the top-level value is a number, not an object |
| `{"blog_url": 1e400}` | 2016 | `blog_url` holds a number |
| `{"x": 1e400}` | 2015 | the body has a member other than `blog_url` |
| `{"blog_url": 1e9999999999999999999}` | 2016 | `blog_url` holds a number whose exponent is too large for a decimal |
| `{"x": 1e9999999999999999999}` | 2015 | the body has a member other than `blog_url` |
| `{"blog_url": ` followed by 5000 `9` characters and `}` | 2016 | `blog_url` holds an integer longer than a floating-point value holds |

#### Scenario: Reject a lone surrogate escape in the article URL

- **GIVEN** a valid `Idempotency-Key`; `\ud800` stands for the six characters of that JSON escape in the body text
- **WHEN** a client submits `{"blog_url": "https://blog.naver.com/user/12345?x=\ud800"}` or `{"blog_url": "https://blog.naver.com/user/12345#\ud800"}` to the AI endpoint
- **THEN** the endpoint returns HTTP 400 with `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2017）"}`, calls no job service operation, and dispatches no background event

#### Scenario: Treat a null blog_url as a missing article URL

- **GIVEN** a valid `Idempotency-Key`
- **WHEN** a client submits the body `{"blog_url": null}` to the AI endpoint
- **THEN** the endpoint returns HTTP 400 with `{"error": "請貼上單篇 Naver 部落格文章的網址。（錯誤代碼：2021）"}`, calls no job service operation, and dispatches no background event

#### Scenario: Name the allowed method when the method is wrong

- **GIVEN** a valid `Idempotency-Key` and the supported article URL `https://blog.naver.com/user/12345`
- **WHEN** a client sends the request to `/api/photos/agent` with the method `GET`
- **THEN** the endpoint returns HTTP 405 with `{"error": "這個操作目前不支援，請重新整理頁面後再試一次。"}` and the header `Allow: POST`, calls no job service operation, and dispatches no background event

#### Scenario: Reject submissions while the parser is not configured

- **GIVEN** Lambda initialization failed to configure the photo parser
- **WHEN** a client submits a valid article
- **THEN** the endpoint returns HTTP 503, creates no job document, and dispatches no background event

#### Scenario: Report a background dispatch failure

- **GIVEN** the job service has created the initial job for the endpoint
- **WHEN** background dispatch is definitely rejected because the caller lacks permission to invoke the worker
- **THEN** the endpoint returns HTTP 500 with an `error` message, and the job service records the job as `failed`

#### Scenario: Keep a throttled dispatch retryable

- **GIVEN** the job service has created the initial job for the endpoint
- **WHEN** background dispatch fails with Lambda throttling or a function update conflict
- **THEN** the endpoint returns HTTP 503 and the job remains `processing`

#### Scenario: Accept AI submission in production

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change 02-launch-ai-parser-in-production 任務 5.4；改由任務服務寫入之後是 02-switch-go-to-job-service 任務 1.10、2.4。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** a client submits a valid public Naver Blog article with an `Idempotency-Key` to the production AI endpoint and background dispatch succeeds
- **THEN** the endpoint returns HTTP 202 with a job ID and `status: "processing"`, and the production job service stores the job in the production bucket

#### Scenario: Test extraction and packaging stay in the test environment

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change add-go-agent-photo-parser 任務 4.2、5.12。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** the test Web build uses the independent test API
- **WHEN** a tester runs both extraction modes and downloads a selected subset
- **THEN** each request and worker uses the corresponding test Lambda and its test IAM role, and the jobs and ZIP files are stored in the shared test bucket

#### Scenario: Production extraction and packaging stay in the production environment

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change 02-launch-ai-parser-in-production 任務 5.4。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** the production Web build uses the production API
- **WHEN** a user runs both extraction modes and downloads a selected subset
- **THEN** each request and worker uses the corresponding production Lambda and its production IAM role, and the jobs and ZIP files are stored in the production bucket


<!-- @trace
source: fix-go-submission-edge-cases
updated: 2026-12-20
code:
  - .devcontainer/devcontainer.json
  - .github/workflows/backend-cd.yml
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-cd.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-backend-component.yml
  - .github/workflows/deploy-pages.yml
  - .github/workflows/web-ci.yml
  - CLAUDE.md
  - README.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/Dockerfile
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/article.go
  - apps/backend-go/candidates.go
  - apps/backend-go/go.mod
  - apps/backend-go/go.sum
  - apps/backend-go/http.go
  - apps/backend-go/job_service_client.go
  - apps/backend-go/job_store.go
  - apps/backend-go/main.go
  - apps/backend-go/observability.go
  - apps/backend-go/parser.go
  - apps/backend-go/secret.go
  - apps/backend-go/submission.go
  - apps/backend-go/submission_error_codes.go
  - apps/backend-go/submit.go
  - apps/backend-go/testdata/naver_smarteditor_mobile.html
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/blog_url.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/job_store/base.py
  - apps/backend/src/job_store/job.py
  - apps/backend/src/request_body.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/photos.py
  - apps/backend/src/submission_request_errors.py
  - apps/backend/uv.lock
  - apps/web/.env.example
  - apps/web/.npmrc
  - apps/web/CLAUDE.md
  - apps/web/leokit-scope-plugin.ts
  - apps/web/package.json
  - apps/web/src/components/blog-input/BlogInputForm.tsx
  - apps/web/src/components/blog-input/LeoKitBlogControls.tsx
  - apps/web/src/components/blog-input/leokit-blog-controls.css
  - apps/web/src/components/download/DownloadProgress.tsx
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/photos.ts
  - apps/web/src/lib/config/api.ts
  - apps/web/src/lib/i18n/messages/en.json
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/src/lib/stores/use-download-store.ts
  - apps/web/src/pages/GalleryPage.tsx
  - apps/web/src/vite-env.d.ts
  - apps/web/vite.config.ts
  - contracts/job/README.md
  - contracts/job/blog_urls.json
  - contracts/job/operations.json
  - contracts/job/submission_request_errors.json
  - infra/README.md
  - infra/account-bootstrap.yaml
  - infra/ai-parser.yaml
  - infra/api-gateway.yaml
  - infra/contract/aiparser/doc.go
  - infra/contract/aiparser/paths.go
  - infra/contract/platform/paths.go
  - infra/params/naver-account-bootstrap.json
  - infra/params/prod-ai-parser.json
  - infra/params/prod-api-gateway.json
  - infra/params/prod-photo-resources.json
  - infra/params/test-api-gateway.json
  - infra/params/test-photo-resources.json
  - infra/photo-resources.yaml
tests:
  - apps/backend-go/article_test.go
  - apps/backend-go/candidates_test.go
  - apps/backend-go/dispatch_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/infra_contract_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/job_state_test.go
  - apps/backend-go/main_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/parser_test.go
  - apps/backend-go/secret_test.go
  - apps/backend-go/submission_error_codes_test.go
  - apps/backend-go/submission_test.go
  - apps/backend-go/submit_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/fixtures/ai-photo-jobs.json
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_blog_url.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_submission_request_errors.py
  - apps/web/src/__tests__/build/leokit-scope-plugin.test.ts
  - apps/web/src/__tests__/components/blog-input/BlogInputForm.test.tsx
  - apps/web/src/__tests__/components/download/DownloadProgress.test.tsx
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/lib/services/url-validator.test.ts
  - apps/web/src/__tests__/pages/GalleryPage.test.tsx
  - apps/web/src/__tests__/pages/HomePage.test.tsx
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/account/policy_test.go
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/aiparser/helpers_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/shared/api_gateway_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/helpers_test.go
-->

---
### Requirement: Test extraction infrastructure can be provisioned independently

CloudFormation SHALL provision a shared private S3 bucket from the photo storage template, the Python test Lambda function and its execution role from the shared photo resources template, and the Go test Lambda function and its distinct execution role from the AI parser template, all with `Environment` set to `test`. The test API Gateway SHALL be its own stack and SHALL route `/api/photos/agent` to the Go function exported by the test AI parser stack. The stacks SHALL take both test container images as inputs, configure the test job service and packaging service functions to use the test bucket by importing its name from the test photo storage stack, the Python function to reach jobs only through the test job service, and the Go function to reach jobs through the test job service by importing `test-JobServiceFunctionArn`, and output the ARNs of the Go function, the test job service function, and the test packaging service function, and the bucket name; the Python function's ARN SHALL NOT be exported. An operator SHALL be able to update the test stacks either locally or through the manually triggered test deployment workflow. The Python role SHALL allow `lambda:InvokeFunction` only on the test job service function and SHALL allow no S3 action; the Go role SHALL allow no S3 action and SHALL allow `lambda:InvokeFunction` only on its own function and the test job service function. The test web origin SHALL be able to retrieve a ZIP using its signed S3 URL. The Go function SHALL receive the Anthropic credential only as the ARN of a Secrets Manager secret in `ANTHROPIC_SECRET_ARN`, SHALL read the `ANTHROPIC_API_KEY` field of that secret during initialization and, after a transient read failure, SHALL retry the read on a later invocation no more than once per cooldown period. A read rejected because the secret does not exist, access is denied, or the request is invalid SHALL be a permanent configuration error that is not retried, and its role SHALL allow `secretsmanager:GetSecretValue` only on that secret. The function configuration SHALL NOT contain the API key. The model written in the AI parser template SHALL be an identifier that the Go parser accepts.

#### Scenario: Provision test workers and storage from source control

- **GIVEN** test images and test configuration are available
- **WHEN** an operator deploys the photo storage template, the shared photo resources template, the AI parser template, and the API Gateway template with the two test functions, all with `Environment` set to `test`
- **THEN** the AI route invokes the Go test function and the regular route invokes the test job service, each function runs under its own test role, the job service and the packaging service use the bucket of the test photo storage stack, and the Python function and the Go function read and write jobs only through the test job service

#### Scenario: Keep the API key out of the function configuration

- **GIVEN** the test infrastructure is deployed with a test secret ARN
- **WHEN** an operator reads the Go function configuration
- **THEN** its environment contains the secret ARN and no API key value

#### Scenario: Rotate the API key without redeploying

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change add-go-agent-photo-parser 任務 5.12。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** the Go function reads its key from the test secret
- **WHEN** an operator stores a new key value in the same secret and a new execution environment starts
- **THEN** the new execution environment uses the new key without a stack update

#### Scenario: Limit what the test Python role can invoke

- **GIVEN** the shared photo resources template deployed with `Environment` set to `test`
- **WHEN** an operator reads the policies of the Python test role
- **THEN** `lambda:InvokeFunction` is allowed only on the test job service function, by its unqualified ARN and by its qualified ARNs, and no S3 action is allowed


<!-- @trace
source: 06-retire-photo-function-routes
updated: 2026-12-19
code:
  - .github/workflows/deploy-test.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/platform-ci.yml
  - CLAUDE.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/go.mod
  - apps/backend-go/go.sum
  - apps/backend-go/http.go
  - apps/backend-go/job_service_client.go
  - apps/backend-go/job_store.go
  - apps/backend-go/main.go
  - apps/backend-go/parser.go
  - apps/backend-go/submission.go
  - apps/backend-go/worker.go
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
  - apps/backend/uv.lock
  - contracts/job/README.md
  - contracts/job/operations.json
  - infra/README.md
  - infra/ai-parser.yaml
  - infra/contract/aiparser/doc.go
  - infra/contract/aiparser/paths.go
  - infra/contract/deletion.go
  - infra/contract/doc.go
  - infra/contract/platform/doc.go
  - infra/contract/platform/paths.go
  - infra/contract/shared/doc.go
  - infra/contract/shared/paths.go
  - infra/params/prod-ai-parser.json
  - infra/params/prod-photo-resources.json
  - infra/params/prod-photo-storage.json
  - infra/params/test-photo-storage.json
  - infra/photo-resources.yaml
  - infra/platform/VERSION
  - infra/platform/photo-storage.yaml
tests:
  - apps/backend-go/dispatch_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/infra_contract_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/job_state_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/parser_test.go
  - apps/backend-go/secret_test.go
  - apps/backend-go/submission_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_debug_output_scope.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_http_helpers.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_photo_submission_forward.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_routes.py
  - apps/backend/tests/test_workers.py
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/aiparser/helpers_test.go
  - infra/contract/deletion_test.go
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/platform/helpers_test.go
  - infra/contract/platform/photo_storage_test.go
  - infra/contract/platform/public_entry_test.go
  - infra/contract/shared/helpers_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/platform_cd_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
-->

---
### Requirement: AI submission retries share one job

The Go endpoint SHALL associate the UUID sent in `Idempotency-Key` with one job and the normalized article URL. A repeat request with the same key and URL SHALL return the same accepted job ID after acceptance and SHALL NOT dispatch another job. A repeat request for a job that is processing, unexpired, and has neither dispatch confirmation nor a worker claim SHALL dispatch the same job again and respond according to the classified dispatch outcome. A repeat request for a failed job SHALL return HTTP 500 with the persisted error. Reusing a key for a different normalized URL SHALL return HTTP 409. Duplicate background deliveries for a job SHALL start at most one billable extraction. An intentional later submission with a new key SHALL create a new job.

#### Scenario: Retry after the acceptance response is lost

- **GIVEN** a valid submission was dispatched and the acceptance response was lost
- **WHEN** the client retries with the same key and the same normalized URL and the background event is delivered twice
- **THEN** the accepted retry returns the original job ID and at most one billable extraction runs

#### Scenario: Recover a job whose dispatch outcome was unknown

- **GIVEN** the first dispatch timed out, the job is processing without dispatch confirmation or a worker claim, and no background event was delivered
- **WHEN** the client retries with the same key and the same normalized URL and the second dispatch is confirmed
- **THEN** the retry returns HTTP 202 with the original job ID and the worker runs one extraction

#### Scenario: Reject conflicting use of the same request key

- **GIVEN** a request key is already associated with a normalized article URL
- **WHEN** the client resubmits the key with a different normalized article URL
- **THEN** the endpoint returns HTTP 409 and starts no new job


<!-- @trace
source: add-go-agent-photo-parser
updated: 2026-12-01
code:
  - .devcontainer/devcontainer.json
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-pages.yml
  - .github/workflows/web-ci.yml
  - README.md
  - apps/backend-go/Dockerfile
  - apps/backend-go/README.md
  - apps/backend-go/candidates.go
  - apps/backend-go/go.mod
  - apps/backend-go/go.sum
  - apps/backend-go/job_store.go
  - apps/backend-go/main.go
  - apps/backend-go/observability.go
  - apps/backend-go/parser.go
  - apps/backend-go/secret.go
  - apps/backend-go/submit.go
  - apps/backend-go/testdata/naver_smarteditor_mobile.html
  - apps/backend-go/worker.go
  - apps/backend/pyproject.toml
  - apps/backend/src/job_store/base.py
  - apps/backend/src/job_store/job.py
  - apps/backend/src/routes/photos.py
  - apps/web/.env.example
  - apps/web/.npmrc
  - apps/web/leokit-scope-plugin.ts
  - apps/web/package.json
  - apps/web/src/components/blog-input/BlogInputForm.tsx
  - apps/web/src/components/blog-input/LeoKitBlogControls.tsx
  - apps/web/src/components/blog-input/leokit-blog-controls.css
  - apps/web/src/components/download/DownloadProgress.tsx
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/photos.ts
  - apps/web/src/lib/config/api.ts
  - apps/web/src/lib/i18n/messages/en.json
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/src/lib/stores/use-download-store.ts
  - apps/web/src/pages/GalleryPage.tsx
  - apps/web/src/vite-env.d.ts
  - apps/web/vite.config.ts
  - infra/README.md
  - infra/test-api-gateway.yaml
  - infra/test-photo-resources.yaml
tests:
  - apps/backend-go/candidates_test.go
  - apps/backend-go/infra_contract_test.go
  - apps/backend-go/job_state_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/parser_test.go
  - apps/backend-go/secret_test.go
  - apps/backend-go/submit_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/fixtures/ai-photo-jobs.json
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/web/src/__tests__/build/leokit-scope-plugin.test.ts
  - apps/web/src/__tests__/components/blog-input/BlogInputForm.test.tsx
  - apps/web/src/__tests__/components/download/DownloadProgress.test.tsx
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/pages/GalleryPage.test.tsx
  - apps/web/src/__tests__/pages/HomePage.test.tsx
-->

---
### Requirement: AI extraction returns verified photos in article order

The Go backend SHALL publish distinct body-photo URLs in article order. Each URL SHALL be a validated HTTPS URL for an allowed image host and SHALL identify the highest available quality supported by article evidence and a verified CDN transformation when applicable. Image verification SHALL decode JPEG, PNG, GIF, and WebP dimensions, and image requests SHALL advertise only those formats. A completed result SHALL contain `total_images`, `successful_downloads`, `failure_downloads`, `image_urls`, `errors`, and `elapsed_time` in the existing result format. `total_images` SHALL count every selected body photo, including photos that were skipped; selected photos that resolve to the same verified URL SHALL count once. Images without a source, without HTTPS, or outside the allowed hosts SHALL NOT become candidates and SHALL NOT be requested. When the article is readable, a selected photo that redirects outside the allowed hosts, fails to download, or cannot be measured SHALL be omitted from `image_urls`, counted in `failure_downloads`, and described in `result.errors` by its position among the selected photos, without a request to any disallowed destination. The backend SHALL publish `completed` when at least one body photo is verified and SHALL publish `failed` when body photos exist but none can be verified. The backend SHALL publish an empty completed result only when the article was read successfully and the absence of body photos can be established. When the desktop page has no matching `mainFrame` for the requested article, the backend SHALL read the mobile page of the same article. If the final article URL belongs to a different post or the article cannot be read, the backend SHALL publish `failed` with a user-facing message in `result.errors`. Go SHALL decide which post a final article URL belongs to, after redirects, with the article forms that the submission accepts: `/{blogId}/{logNo}`, `/PostView.naver?blogId=…&logNo=…`, `/PostView.nhn?blogId=…&logNo=…`, and `/{blogId}?logNo=…` with other query parameters ignored. A final URL in any of these forms whose blog ID and article number equal those of the requested article SHALL be the requested post, and every other final URL SHALL belong to a different post. When the final URL of the desktop page belongs to a different post, the backend SHALL publish `failed` without reading the mobile page. The backend SHALL read a desktop `mainFrame` only when its source is `/PostView.naver` on an approved article host and names the requested post; for a `mainFrame` with any other source, the backend SHALL NOT request that source and SHALL read the mobile page instead. After reading the article, Go SHALL collect image candidates from the allowed hosts inside the article body container, or from the whole page when no SmartEditor body container exists, and SHALL describe each candidate to the model only with text features: candidate number, whether it is inside the body container, module type, class, alternative or caption text, nearby text, declared size, and the image host and file name without the rest of the URL. Images from other hosts SHALL NOT be sent to the model, and image bytes SHALL NOT be sent. When the article cannot be read, the backend SHALL NOT call the model. When the readable article has no candidate, the backend SHALL publish an empty completed result without a model call. Otherwise the backend SHALL call the model once per job with structured output constrained by a JSON schema, asking for the numbers of the body-photo candidates in article order, and SHALL treat a response that contains an unknown or repeated candidate number as unusable. When the model selects no candidate, the backend SHALL publish an empty completed result only if the SmartEditor image rule also selects no candidate, and SHALL otherwise treat the response as unusable. When more than 200 candidates are collected, the backend SHALL skip the model call and use the SmartEditor image rule. Go SHALL verify only the selected candidates, in article order. When the model call fails or its response is unusable, the backend SHALL use the SmartEditor image rule, which selects candidates of class `se-image-resource` inside the body container; when that rule selects no candidate while candidates exist, the backend SHALL publish `failed`. The model call SHALL retry transient API errors, including HTTP 408, 409, 429, 5xx, and 529, at most 2 times within the extraction deadline. The published URLs SHALL always be the list verified by Go. The worker SHALL bound the extraction by the job's `expires_at` minus the publication reserve and SHALL NOT start a model call after that point.

#### Scenario: Keep supported body photos and remove repeated references

- **GIVEN** a public post has a lazy-loaded photo A and then photo B, contains a repeated reference to A, and includes an unrelated profile image
- **WHEN** the source provides evidence for the high-quality versions of A and B
- **THEN** `image_urls` contains the verified URLs of A and B in that order

#### Scenario: Distinguish an empty article from a failed read

- **WHEN** the Go backend processes a valid article that has no body photos or an article whose body cannot be read
- **THEN** it publishes `completed` with an empty array for the first article and `failed` with `result.errors` for the unreadable article

#### Scenario: Skip a photo that cannot be verified

- **GIVEN** a readable article has body photos A, B, and C in that order
- **WHEN** the image host returns HTTP 404 for B and verifies A and C
- **THEN** the backend publishes `completed` with the URLs of A and C, `total_images` equal to 3, `failure_downloads` equal to 1, and an error that identifies photo 2

##### Example: Partial verification result

- **GIVEN** body photos at positions 1, 2, and 3 where position 2 returns HTTP 404
- **WHEN** the worker publishes the result
- **THEN** `image_urls` has 2 entries, `total_images` is 3, `successful_downloads` is 2, `failure_downloads` is 1, and `errors` has 1 entry naming position 2

#### Scenario: Fail when no body photo can be verified

- **GIVEN** a readable article has body photos and every photo fails verification
- **WHEN** the worker publishes the result
- **THEN** it publishes `failed` with a user-facing error and no image list

#### Scenario: Stop extraction at the job deadline

- **GIVEN** a worker claims a job whose `expires_at` is earlier than the end of the extraction window
- **WHEN** the job deadline minus the publication reserve passes during extraction
- **THEN** no further model call starts and the job is persisted as `failed` with the timeout message

#### Scenario: Read the mobile page when the desktop frame does not match

- **GIVEN** the desktop page's `mainFrame` points to a different post and the mobile page of the requested article is readable
- **WHEN** the worker extracts photos
- **THEN** it publishes the verified photos from the mobile page of the requested article

#### Scenario: Follow a desktop redirect to another form of the same article

- **GIVEN** the requested article is `https://blog.naver.com/user/12345`, and every page in the table is a readable article with one body photo
- **WHEN** the desktop page redirects to the listed final URL
- **THEN** the backend answers as listed

##### Example: desktop final URLs after a redirect

| Final desktop URL | Result |
| --- | --- |
| `https://blog.naver.com/PostView.nhn?blogId=user&logNo=12345` | publishes the verified photo from that page |
| `https://blog.naver.com/user?Redirect=Log&logNo=12345` | publishes the verified photo from that page |
| `https://blog.naver.com/PostView.naver?blogId=user&logNo=12345` | publishes the verified photo from that page |
| `https://blog.naver.com/PostView.nhn?blogId=user&logNo=67890` | publishes `failed` without reading the mobile page or calling the model |
| `https://blog.naver.com/other?logNo=12345` | publishes `failed` without reading the mobile page or calling the model |

#### Scenario: Follow a mobile redirect to another form of the same article

- **GIVEN** the desktop page of `https://blog.naver.com/user/12345` has a `mainFrame` that points to a different post
- **WHEN** the mobile page redirects to `https://m.blog.naver.com/PostView.nhn?blogId=user&logNo=12345`, which is a readable article
- **THEN** the backend publishes the verified photos from that page

#### Scenario: Read only a PostView.naver frame

- **GIVEN** the desktop page of `https://blog.naver.com/user/12345` has a `mainFrame` whose source is `/PostView.nhn?blogId=user&logNo=12345`, and the mobile page of the article is readable
- **WHEN** the worker extracts photos
- **THEN** the backend does not request the `mainFrame` source and publishes the verified photos from the mobile page

#### Scenario: Verify a WebP photo

- **GIVEN** a body photo is served as WebP
- **WHEN** the worker measures its dimensions
- **THEN** the photo is verified and included in `image_urls`

#### Scenario: Select body photos from the candidates

- **GIVEN** a readable article has candidates 1, 2, and 3, where candidate 2 is the author profile image
- **WHEN** the model returns candidate numbers 1 and 3
- **THEN** the backend verifies only candidates 1 and 3 and publishes their URLs in that order, with no request for candidate 2

##### Example: Model selection result

- **GIVEN** candidates 1 and 3 are body photos and candidate 2 is a profile image
- **WHEN** the model responds with `{"photo_ids": [1, 3]}`
- **THEN** `image_urls` has 2 entries, the URL of candidate 1 first and the URL of candidate 3 second

#### Scenario: Read an article without the SmartEditor body

- **GIVEN** a readable article page has no SmartEditor body container and contains two body photos from allowed hosts
- **WHEN** the model selects both candidates
- **THEN** the backend publishes both verified photos in article order

#### Scenario: Use the editor rule when the model fails

- **GIVEN** a readable SmartEditor article whose body photos have class `se-image-resource`
- **WHEN** the model call fails after its retries
- **THEN** the backend publishes the verified photos selected by the SmartEditor image rule and records the selection source as `heuristic_fallback`

#### Scenario: Reject an unknown candidate number

- **GIVEN** a readable article with candidates 1 and 2
- **WHEN** the model returns candidate numbers 1 and 9
- **THEN** the backend treats the response as unusable and uses the SmartEditor image rule

#### Scenario: Cross-check an empty model selection

- **GIVEN** a readable article with candidates
- **WHEN** the model returns no candidate number
- **THEN** the backend publishes `completed` with an empty array when no candidate has class `se-image-resource` inside the body container, and otherwise publishes the verified photos selected by the SmartEditor image rule

#### Scenario: Skip the model for an unreadable article

- **WHEN** the requested article cannot be read
- **THEN** the backend publishes `failed` and makes no model call

#### Scenario: Retry an overloaded model response

- **GIVEN** Go has collected the article's image candidates
- **WHEN** the first model request returns HTTP 529 and the retry succeeds before the deadline
- **THEN** the backend publishes `completed` with the verified URLs of the selected candidates


<!-- @trace
source: fix-go-submission-edge-cases
updated: 2026-12-20
code:
  - .devcontainer/devcontainer.json
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-pages.yml
  - .github/workflows/web-ci.yml
  - README.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/Dockerfile
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/article.go
  - apps/backend-go/candidates.go
  - apps/backend-go/go.mod
  - apps/backend-go/go.sum
  - apps/backend-go/http.go
  - apps/backend-go/job_store.go
  - apps/backend-go/main.go
  - apps/backend-go/observability.go
  - apps/backend-go/parser.go
  - apps/backend-go/secret.go
  - apps/backend-go/submission_error_codes.go
  - apps/backend-go/submit.go
  - apps/backend-go/testdata/naver_smarteditor_mobile.html
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/job_store/base.py
  - apps/backend/src/job_store/job.py
  - apps/backend/src/request_body.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/photos.py
  - apps/backend/src/submission_request_errors.py
  - apps/backend/uv.lock
  - apps/web/.env.example
  - apps/web/.npmrc
  - apps/web/leokit-scope-plugin.ts
  - apps/web/package.json
  - apps/web/src/components/blog-input/BlogInputForm.tsx
  - apps/web/src/components/blog-input/LeoKitBlogControls.tsx
  - apps/web/src/components/blog-input/leokit-blog-controls.css
  - apps/web/src/components/download/DownloadProgress.tsx
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/photos.ts
  - apps/web/src/lib/config/api.ts
  - apps/web/src/lib/i18n/messages/en.json
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/src/lib/stores/use-download-store.ts
  - apps/web/src/pages/GalleryPage.tsx
  - apps/web/src/vite-env.d.ts
  - apps/web/vite.config.ts
  - contracts/job/README.md
  - contracts/job/submission_request_errors.json
  - infra/README.md
  - infra/test-api-gateway.yaml
  - infra/test-photo-resources.yaml
tests:
  - apps/backend-go/article_test.go
  - apps/backend-go/candidates_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/infra_contract_test.go
  - apps/backend-go/job_state_test.go
  - apps/backend-go/main_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/parser_test.go
  - apps/backend-go/secret_test.go
  - apps/backend-go/submission_error_codes_test.go
  - apps/backend-go/submit_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/fixtures/ai-photo-jobs.json
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_submission_request_errors.py
  - apps/web/src/__tests__/build/leokit-scope-plugin.test.ts
  - apps/web/src/__tests__/components/blog-input/BlogInputForm.test.tsx
  - apps/web/src/__tests__/components/download/DownloadProgress.test.tsx
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/pages/GalleryPage.test.tsx
  - apps/web/src/__tests__/pages/HomePage.test.tsx
-->

---
### Requirement: AI extraction records diagnostics and model usage

The Go worker SHALL emit one structured log record for each model call and one summary record for each job whose terminal result the worker sends to the job service and for each job that the job service reports as expired when the worker claims it, each keyed by `job_id`. A model-call record SHALL include the call number, the number of HTTP attempts including SDK retries, an outcome category of success, API error, transport error, or unverifiable response, the HTTP status and API error type when present, and the input, output, cache-creation, and cache-read token counts. A summary record SHALL include the terminal status that the worker sent, or `failed` for an expired claim, photo count, failed photo count, token totals across all model calls, elapsed seconds, the selection source (`model` or `heuristic_fallback`), the number of candidates selected by the model, the number selected by the SmartEditor image rule, and how many each selected that the other did not. A worker whose parser configuration is permanently invalid SHALL claim the job, send it to the job service as `failed`, and record the configuration error category. A worker whose parser is unavailable only because of a transient secret read failure SHALL record that category, SHALL NOT call the job service, and SHALL return an error so that Lambda redelivers the background event while the job stays `processing`. Records SHALL NOT contain API keys, article HTML, image URLs, or model output text.

#### Scenario: Record token usage for a completed job

- **GIVEN** the model call for a job succeeds
- **WHEN** the worker publishes `completed`
- **THEN** the logs contain one model-call record and one summary record with that `job_id`, the selection source `model`, and the token counts of that call

#### Scenario: Record the cause of a rejected model call

- **GIVEN** the Anthropic API rejects the model call with HTTP 401
- **WHEN** the worker publishes the job using the SmartEditor image rule
- **THEN** the model-call record contains outcome API error, HTTP status 401, and no API key, and the summary record's selection source is `heuristic_fallback`

#### Scenario: Record the selection source and differences

- **GIVEN** the model selects 23 candidates, including one candidate that the SmartEditor image rule does not select
- **WHEN** the worker publishes `completed`
- **THEN** the summary record reports selection source `model`, 23 model selections, 22 rule selections, 1 model-only selection, and 0 rule-only selections

#### Scenario: Fail a delivered job when the parser is unavailable

- **GIVEN** a processing job and a worker whose parser configuration is permanently invalid
- **WHEN** the worker receives the job's background event
- **THEN** it claims the job, sends `fail` to the job service, the job service stores the job as `failed`, and the worker records the configuration error category

#### Scenario: Redeliver a job after a transient secret read failure

- **GIVEN** a processing job and a worker whose secret read failed transiently
- **WHEN** the worker receives the job's background event
- **THEN** the job stays `processing`, the worker returns an error so that Lambda redelivers the event, and the record contains the transient category

#### Scenario: Record retried model requests

- **GIVEN** the first HTTP request of a model call returns HTTP 529 and the SDK retry succeeds
- **WHEN** the worker publishes the job
- **THEN** that model-call record reports 2 HTTP attempts

#### Scenario: Fail fast when the secret cannot be accessed

- **GIVEN** a processing job and a worker whose secret read was rejected with access denied
- **WHEN** the worker receives the job's background event after the cooldown period
- **THEN** the job service stores the job as `failed` from the worker's `fail`, the worker records a permanent configuration category, and it does not read the secret again


<!-- @trace
source: 02-switch-go-to-job-service
updated: 2026-12-17
code:
  - .github/workflows/web-ci.yml
  - CLAUDE.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/go.mod
  - apps/backend-go/go.sum
  - apps/backend-go/http.go
  - apps/backend-go/job_service_client.go
  - apps/backend-go/job_store.go
  - apps/backend-go/main.go
  - apps/backend-go/parser.go
  - apps/backend-go/submission.go
  - apps/backend-go/submit.go
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/backend/src/routes/photos.py
  - apps/web/.npmrc
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/types.ts
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/src/lib/stores/use-download-store.ts
  - contracts/job/README.md
  - contracts/job/operations.json
  - infra/README.md
  - infra/ai-parser.yaml
  - infra/contract/aiparser/doc.go
  - infra/contract/aiparser/paths.go
  - infra/contract/platform/paths.go
tests:
  - apps/backend-go/dispatch_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/infra_contract_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/job_state_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/parser_test.go
  - apps/backend-go/secret_test.go
  - apps/backend-go/submission_test.go
  - apps/backend-go/submit_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/web/src/__tests__/components/download/DownloadProgress.test.tsx
  - apps/web/src/__tests__/lib/api/client.test.ts
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/aiparser/helpers_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: Python can look up a stable AI extraction result

The Go backend SHALL create, claim, and finish AI jobs only through the job service, which stores them as S3 task documents that the job status route and the package routes read. AI jobs SHALL record `parser: "ai"` and `expires_at` as UTC Unix seconds. Jobs without the AI marker SHALL remain readable through the job status route when they are `completed` or `failed`, or `processing` with an integer `expires_at`; a `processing` job without the AI marker whose `expires_at` is missing, is not an integer, or is a boolean SHALL be answered as malformed job data, as the `backend-job-service` requirement "The job service answers the job status route" describes. The job status route `GET /api/jobs/{job_id}`, which the job service answers, SHALL return the stored processing, completed, or failed state. On observing an expired processing AI job, the job service, whether it serves a Go submission, claim, or worker result, a job status request, or a package request, SHALL persist failure through a conditional transition from processing. The Go worker SHALL stop extraction before the deadline, and the job service SHALL compare the deadline with the time at which it stores a worker result. A worker retry or late result SHALL NOT replace a persisted terminal state. On a conflicting write, the job service SHALL read the stored state before deciding its next transition or response. When repeated write conflicts prevent the job status route from settling an expired job, it SHALL return HTTP 503 with an `error` message. When an AI job document has malformed AI fields, the job status route SHALL return HTTP 500 with an `error` message. The job service SHALL NOT let either condition escape as an unhandled Lambda error.

#### Scenario: Poll an AI job through the job status route

- **GIVEN** the AI endpoint returned a job ID
- **WHEN** a client polls `GET /api/jobs/{job_id}` with that job ID before and after successful extraction
- **THEN** the job service reports `processing` while the job is active and `completed` with the resulting photo list when it finishes

#### Scenario: Reject a late completion after timeout

- **GIVEN** an AI job remains processing past its deadline
- **WHEN** a client checks its status and a delayed worker subsequently tries to publish an image list
- **THEN** the job service persists and reports a failed job with an error and the delayed result does not become a completed photo list

#### Scenario: Reject a late worker result without a status poll

- **GIVEN** an AI job is still processing and nobody has polled its status after the deadline
- **WHEN** the worker attempts to publish the photo list at or after `expires_at`
- **THEN** the job service persists failure and never stores the late photo list

#### Scenario: Resolve a race between polling and worker publication

- **GIVEN** a status request and a Go worker result reach the job service for the same processing AI job
- **WHEN** both lead to conditional writes across the deadline
- **THEN** one terminal state is persisted and the losing write is decided again from the stored state without allowing a completion after the deadline

#### Scenario: Retain a published index mapping on worker retry

- **GIVEN** a completed job lists photo A before photo B
- **WHEN** a worker retry produces the same two photos in the reverse order
- **THEN** subsequent status requests and packaging still read A at index 0 and B at index 1

#### Scenario: Report a retryable error when the status cannot settle

- **GIVEN** an expired processing AI job whose conditional failure write keeps conflicting
- **WHEN** a client polls its status
- **THEN** the job service returns HTTP 503 with an `error` message

#### Scenario: Report malformed AI job data

- **GIVEN** an AI job document whose `expires_at` cannot be parsed
- **WHEN** a client polls its status
- **THEN** the job service returns HTTP 500 with an `error` message and no job status


<!-- @trace
source: stream-package-zip-and-ci-followups
updated: 2026-12-20
code:
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - .github/workflows/web-ci.yml
  - CLAUDE.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/go.mod
  - apps/backend-go/go.sum
  - apps/backend-go/http.go
  - apps/backend-go/job_service_client.go
  - apps/backend-go/main.go
  - apps/backend-go/parser.go
  - apps/backend-go/submission.go
  - apps/backend-go/worker.go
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
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/packager/archive.py
  - apps/backend/src/packager/error_codes.py
  - apps/backend/src/packager/fetcher.py
  - apps/backend/src/packager/repository.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/request_body.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/storage/s3.py
  - apps/backend/uv.lock
  - apps/web/.npmrc
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/types.ts
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/src/lib/stores/use-download-store.ts
  - contracts/job/README.md
  - contracts/job/operations.json
  - infra/README.md
  - infra/ai-parser.yaml
  - infra/contract/aiparser/doc.go
  - infra/contract/aiparser/paths.go
  - infra/contract/platform/doc.go
  - infra/contract/platform/paths.go
  - infra/photo-resources.yaml
tests:
  - apps/backend-go/dispatch_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/infra_contract_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/job_state_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/parser_test.go
  - apps/backend-go/secret_test.go
  - apps/backend-go/submission_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_packaging_error_codes.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_resource_routes.py
  - apps/web/src/__tests__/components/download/DownloadProgress.test.tsx
  - apps/web/src/__tests__/lib/api/client.test.ts
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/aiparser/helpers_test.go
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
### Requirement: Failed AI jobs explain the failure in plain language

When extraction fails, the Go worker SHALL store a job result whose `result.errors` contains only a fixed Traditional Chinese explanation chosen by the failure category, and SHALL NOT store the text of the underlying error. The failed job result SHALL NOT keep any error or image URL that the parser returned together with the failure. The failure category SHALL be recorded in the structured log without the error text. A failure caused by the extraction deadline SHALL keep the timeout explanation.

#### Scenario: Keep internal error text out of the job result

- **GIVEN** a claimed job whose parser fails with an error whose text contains an internal address
- **WHEN** the worker publishes the job as `failed`
- **THEN** `result.errors` contains only the fixed explanation for that failure category and no part of the error text

#### Scenario: Discard the partial result of a failed parse

- **GIVEN** a claimed job whose parser fails and also returns an error message containing an internal address and one image URL
- **WHEN** the worker publishes the job as `failed`
- **THEN** `result.errors` contains only the fixed explanation for that failure category and the job result has no image URLs


<!-- @trace
source: fix-ai-parser-pr-review-findings
updated: 2026-12-01
code:
  - .github/workflows/web-ci.yml
  - apps/backend-go/README.md
  - apps/backend-go/submit.go
  - apps/backend-go/worker.go
  - apps/backend/src/routes/photos.py
  - apps/web/.npmrc
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/types.ts
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/src/lib/stores/use-download-store.ts
tests:
  - apps/backend-go/observability_test.go
  - apps/backend-go/submit_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/web/src/__tests__/components/download/DownloadProgress.test.tsx
  - apps/web/src/__tests__/lib/api/client.test.ts
-->

---
### Requirement: Resubmitting an expired unaccepted job reports the timeout

When a submission reuses the `Idempotency-Key` of a `processing` AI job that has passed `expires_at` and has neither a dispatch confirmation nor a worker claim, the job service SHALL persist the job as `failed` with the timeout explanation through a conditional write when the Go endpoint calls `create`, and the Go endpoint SHALL return HTTP 500 with that explanation. When the conditional write conflicts, the job service SHALL decide again from the job state it reads again, and the Go endpoint SHALL respond according to that decision.

#### Scenario: Resubmit an expired job that was never accepted

- **GIVEN** a `processing` AI job past `expires_at` without `dispatch_confirmed_at` or `worker_claimed_at`
- **WHEN** a client resubmits the same article with the same `Idempotency-Key`
- **THEN** the endpoint returns HTTP 500 with the timeout explanation and the stored job is `failed`


<!-- @trace
source: 02-switch-go-to-job-service
updated: 2026-12-17
code:
  - .github/workflows/web-ci.yml
  - CLAUDE.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/go.mod
  - apps/backend-go/go.sum
  - apps/backend-go/http.go
  - apps/backend-go/job_service_client.go
  - apps/backend-go/job_store.go
  - apps/backend-go/main.go
  - apps/backend-go/parser.go
  - apps/backend-go/submission.go
  - apps/backend-go/submit.go
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/backend/src/routes/photos.py
  - apps/web/.npmrc
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/types.ts
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/src/lib/stores/use-download-store.ts
  - contracts/job/README.md
  - contracts/job/operations.json
  - infra/README.md
  - infra/ai-parser.yaml
  - infra/contract/aiparser/doc.go
  - infra/contract/aiparser/paths.go
  - infra/contract/platform/paths.go
tests:
  - apps/backend-go/dispatch_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/infra_contract_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/job_state_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/parser_test.go
  - apps/backend-go/secret_test.go
  - apps/backend-go/submission_test.go
  - apps/backend-go/submit_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/web/src/__tests__/components/download/DownloadProgress.test.tsx
  - apps/web/src/__tests__/lib/api/client.test.ts
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/aiparser/helpers_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: Production AI extraction runs on dedicated production resources

CloudFormation SHALL provision the production Go Lambda function, its execution role, and its log group from the AI parser template with the production parameter file, in a stack separate from the production photo storage, photo resources, and API Gateway stacks, with resource names derived from that stack's name. The production AI parser stack SHALL import `prod-JobServiceFunctionArn` from the production photo resources stack, so that the Go function reads and writes jobs only through the production job service, and SHALL NOT reference the photo bucket. The production API Gateway stack SHALL add the `POST /api/photos/agent` route, its integration with the Go function exported by the production AI parser stack, and the invoke permission. Neither API Gateway stack SHALL define an `OPTIONS` route. The Go function SHALL receive the Anthropic credential only as the ARN of a production Secrets Manager secret in `ANTHROPIC_SECRET_ARN`, its role SHALL allow `secretsmanager:GetSecretValue` only on that secret, and the function configuration SHALL NOT contain the API key. The production stage SHALL throttle `POST /api/photos/agent` to 2 requests per second with a burst of 5 and SHALL keep the existing throttling of every other route. Setting the reserved concurrency of the production Go function to 0 SHALL stop AI extraction without affecting the Python routes.

#### Scenario: Package an AI job in production

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change 02-launch-ai-parser-in-production 任務 5.4。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** the production AI parser stack is deployed and a production AI job has completed
- **WHEN** a user requests a ZIP of that job's photos
- **THEN** the production Python function packages the photos from the production bucket and returns a signed URL for the ZIP

#### Scenario: Reach jobs through the production job service

- **GIVEN** the production photo resources stack exports `prod-JobServiceFunctionArn`
- **WHEN** the production AI parser stack is deployed with `infra/params/prod-ai-parser.json`
- **THEN** the Go function's `JOB_SERVICE_FUNCTION_NAME` is the ARN of `prod-photo-resources-python-jobs`, its role allows `lambda:InvokeFunction` on that ARN and no S3 action, the function has no `S3_BUCKET_NAME`, and `infra/params/prod-ai-parser.json` contains no function ARN or bucket name

#### Scenario: Throttle only the AI route

- **WHEN** a client sends more than 5 requests to `POST /api/photos/agent` of the production API within one second while another client submits to `POST /api/photos`
- **THEN** the requests to the AI route beyond the limit receive HTTP 429, and the request to `POST /api/photos` is not rejected by that limit

#### Scenario: Keep the API key out of the production function configuration

- **GIVEN** the production AI parser stack is deployed with a production secret ARN
- **WHEN** an operator reads the production Go function configuration
- **THEN** its environment contains the secret ARN and no API key value

#### Scenario: Stop AI extraction in an emergency

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change 02-launch-ai-parser-in-production 任務 5.4 的止血演練，步驟見 infra/README.md「AI 費用的緊急關閉」。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** the production AI route is deployed
- **WHEN** an operator sets the reserved concurrency of the production Go function to 0 and a client submits an article to the AI endpoint
- **THEN** the submission fails without a model request, and a submission to `POST /api/photos` still succeeds


<!-- @trace
source: 02-switch-go-to-job-service
updated: 2026-12-17
code:
  - .github/workflows/deploy-test.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/platform-ci.yml
  - CLAUDE.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/go.mod
  - apps/backend-go/go.sum
  - apps/backend-go/http.go
  - apps/backend-go/job_service_client.go
  - apps/backend-go/job_store.go
  - apps/backend-go/main.go
  - apps/backend-go/parser.go
  - apps/backend-go/submission.go
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/backend/pyproject.toml
  - apps/backend/uv.lock
  - contracts/job/README.md
  - contracts/job/operations.json
  - infra/README.md
  - infra/ai-parser.yaml
  - infra/contract/aiparser/doc.go
  - infra/contract/aiparser/paths.go
  - infra/contract/deletion.go
  - infra/contract/doc.go
  - infra/contract/platform/doc.go
  - infra/contract/platform/paths.go
  - infra/contract/shared/doc.go
  - infra/contract/shared/paths.go
  - infra/params/prod-ai-parser.json
  - infra/params/prod-photo-resources.json
  - infra/params/prod-photo-storage.json
  - infra/params/test-photo-storage.json
  - infra/photo-resources.yaml
  - infra/platform/VERSION
  - infra/platform/photo-storage.yaml
tests:
  - apps/backend-go/dispatch_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/infra_contract_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/job_state_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/parser_test.go
  - apps/backend-go/secret_test.go
  - apps/backend-go/submission_test.go
  - apps/backend-go/worker_claim_test.go
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/aiparser/helpers_test.go
  - infra/contract/deletion_test.go
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/platform/helpers_test.go
  - infra/contract/platform/photo_storage_test.go
  - infra/contract/platform/public_entry_test.go
  - infra/contract/shared/helpers_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/platform_cd_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
-->

---
### Requirement: The AI route answers cross-origin requests in production

The production API SHALL answer cross-origin preflight requests through its API Gateway CORS configuration, allowing only the GitHub Pages origin `https://leoho0722.github.io`, the methods `GET`, `OPTIONS`, and `POST`, and the request headers `content-type` and `idempotency-key`, without invoking the Go function or the Python function. The CORS configuration covers the whole production API, so the Python route `POST /api/photos`, the job status route `GET /api/jobs/{job_id}`, and the package routes `POST /api/packages` and `GET /api/packages/{package_id}` SHALL allow the same origin, methods, and request headers as the AI route `POST /api/photos/agent`. The production API SHALL NOT allow the wildcard origin `*`, and a preflight request from any origin other than `https://leoho0722.github.io` SHALL NOT receive an `access-control-allow-origin` header. A request that a browser sends without a preflight from any other origin SHALL NOT receive an `access-control-allow-origin` header either, even though the Python function returns its own CORS headers.

#### Scenario: Answer the AI preflight in production

- **WHEN** a browser on the GitHub Pages origin `https://leoho0722.github.io` sends a preflight `OPTIONS` request for `POST /api/photos/agent` that asks to send `Content-Type` and `Idempotency-Key`
- **THEN** the production API returns HTTP 204 with headers that allow that origin, the `POST` method, and both request headers, and the Go function is not invoked

##### Example: Preflight response headers

- **GIVEN** an `OPTIONS /api/photos/agent` request with `Origin: https://leoho0722.github.io`, `Access-Control-Request-Method: POST` and `Access-Control-Request-Headers: content-type,idempotency-key`
- **WHEN** the production API responds
- **THEN** the status is 204, `access-control-allow-origin` is `https://leoho0722.github.io`, `access-control-allow-methods` lists exactly `GET`, `OPTIONS`, and `POST`, and `access-control-allow-headers` is `content-type,idempotency-key`

#### Scenario: Apply the GitHub Pages origin to the Python routes

- **WHEN** a browser on `https://leoho0722.github.io` sends a preflight request for `POST /api/photos` to the production API that asks to send `Content-Type`
- **THEN** the response is HTTP 204, allows the origin `https://leoho0722.github.io` and the methods `GET`, `OPTIONS`, and `POST`, and the Python function is not invoked

#### Scenario: Refuse other origins in production

- **WHEN** a browser on any origin other than `https://leoho0722.github.io` sends a preflight request for `POST /api/photos` or `POST /api/photos/agent` to the production API
- **THEN** the response does not include an `access-control-allow-origin` header, so the browser does not send the `POST` request

##### Example: Origins the production API refuses

- **GIVEN** a preflight request with `Access-Control-Request-Method: POST` and `Access-Control-Request-Headers: content-type`
- **WHEN** the request carries one of the origins below
- **THEN** the production API response has no `access-control-allow-origin` header

| Origin | Route | Notes |
| ------ | ----- | ----- |
| `http://localhost:5173` | `POST /api/photos` | local `pnpm dev` on its default port |
| `http://localhost:4173` | `POST /api/photos/agent` | local preview; local development calls the test API instead |
| `https://other.example` | `POST /api/photos/agent` | third-party website |

#### Scenario: Refuse other origins without a preflight

- **WHEN** a page on any origin other than `https://leoho0722.github.io` sends a `POST /api/photos` request that the browser does not preflight, such as one with `Content-Type: text/plain`
- **THEN** the production API response does not include an `access-control-allow-origin` header, even though the Python function returns `Access-Control-Allow-Origin: *`, so the page cannot read the response

##### Example: Simple POST from a third-party website

- **GIVEN** a `POST /api/photos` request with `Origin: https://other.example`, `Content-Type: text/plain` and the body `{}`
- **WHEN** the production API responds
- **THEN** the response has no `access-control-allow-origin` header

#### Scenario: Allow GitHub Pages to read the resource routes

- **WHEN** a page on the listed origin sends `GET /api/jobs/{job_id}` or `GET /api/packages/{package_id}` to the production API without custom request headers, so the browser sends no preflight
- **THEN** the response carries the listed `access-control-allow-origin` value

##### Example: Origins of a simple GET

| Origin | `access-control-allow-origin` |
| --- | --- |
| `https://leoho0722.github.io` | `https://leoho0722.github.io` |
| `https://other.example` | absent |
| `http://localhost:5173` | absent |


<!-- @trace
source: add-job-and-package-routes
updated: 2026-12-16
code:
  - README.md
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/packager/api.py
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
  - apps/backend/uv.lock
  - apps/web/CLAUDE.md
  - infra/README.md
  - infra/platform/VERSION
  - infra/platform/api-gateway.yaml
tests:
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_http_helpers.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_resource_routes.py
  - infra/contract/platform/api_gateway_test.go
-->

---
### Requirement: Go releases deploy production through their own workflow

The Go backend SHALL keep its semantic version in `apps/backend-go/VERSION`. When Backend Go CI succeeds for a push to `main` and that version has no `backend-go-v<version>` tag, the Backend Go CD workflow SHALL build the Go image in a job without deployment credentials, push it to the production Go ECR repository with a tag that contains the version and the commit, update the production AI parser stack through the production execution role by passing its parameter file and the new Go image, and create the `backend-go-v<version>` tag and Release on the deployed commit only after the stack update succeeds. When the tag already exists, the workflow SHALL skip deployment and report a notice that states whether the Go source under `apps/backend-go`, the AI parser template, or its production parameter file changed since the last Go release, and SHALL report a warning when the deployed content of the verified commit differs from that of the commit the release tag points to, as defined in the `delivery-pipelines` capability by the requirement "Release workflows deploy only the latest content of a version". When that version has no tag but the deployed content of the verified commit differs from that of the latest `main` while both declare the same version, the workflow SHALL fail without pushing an image or updating a stack, as defined by the same requirement. Runs of the Backend Go CD workflow SHALL be serialized as whole runs. A Python release SHALL NOT redeploy the Go function, and a Go release SHALL NOT update the production photo resources or API Gateway stacks.

#### Scenario: Release a new Go version

- **WHEN** a commit that bumps `apps/backend-go/VERSION` to a version without a tag is pushed to `main` and passes Backend Go CI
- **THEN** the production Go function runs the image built from that commit, and the `backend-go-v<version>` tag and Release point to that commit

#### Scenario: Skip an unchanged Go version

- **GIVEN** the Go version already has a `backend-go-v` tag
- **WHEN** a commit that changes the AI parser template without bumping `apps/backend-go/VERSION` is pushed to `main` and passes Backend Go CI
- **THEN** Backend Go CD reports a notice that the AI parser template changed since the last Go release and a warning that lists `infra/ai-parser.yaml` as deployed content changed since the release tag, pushes no image, and updates no stack

#### Scenario: Report unreleased Go source changes

- **GIVEN** the Go version already has a `backend-go-v` tag
- **WHEN** a commit that changes Go source under `apps/backend-go` without bumping `apps/backend-go/VERSION` is pushed to `main` and passes Backend Go CI
- **THEN** Backend Go CD reports a notice that the Go source changed since the last Go release, pushes no image, and updates no stack

#### Scenario: Keep Python and Go releases independent

- **WHEN** a commit that bumps only the Python backend version is pushed to `main`
- **THEN** Backend CD updates the production photo resources stack, and neither the production AI parser stack nor the production API Gateway stack is updated

#### Scenario: Do not release Go after a failed stack update

- **WHEN** the production AI parser stack update fails and CloudFormation rolls back
- **THEN** Backend Go CD fails and no `backend-go-v` tag or Release is created

<!-- @trace
source: block-stale-same-version-release
updated: 2026-12-13
code:
  - .github/workflows/backend-cd.yml
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-cd.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - .github/workflows/infra-ci.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/platform-ci.yml
  - CLAUDE.md
  - README.md
  - apps/backend-go/README.md
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - infra/README.md
  - infra/ai-parser.yaml
  - infra/contract/account_ids.go
  - infra/contract/aiparser/doc.go
  - infra/contract/collect.go
  - infra/contract/deletion.go
  - infra/contract/doc.go
  - infra/contract/environment_view.go
  - infra/contract/platform/doc.go
  - infra/contract/platform/paths.go
  - infra/contract/public_entry.go
  - infra/contract/retired_whats_new.go
  - infra/contract/shared/doc.go
  - infra/contract/shared/paths.go
  - infra/contract/values.go
  - infra/platform/VERSION
  - infra/platform/api-gateway.yaml
tests:
  - apps/backend-go/infra_contract_test.go
  - infra/contract/account/identifiers_test.go
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/aiparser/helpers_test.go
  - infra/contract/deletion_test.go
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/platform/helpers_test.go
  - infra/contract/platform/public_entry_test.go
  - infra/contract/public_entry_test.go
  - infra/contract/shared/helpers_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/shared/public_entry_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/image_build_rules_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/output_limit_test.go
  - infra/contract/workflows/permission_rules_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
  - infra/contract/workflows/process_group_other_test.go
  - infra/contract/workflows/process_group_unix_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
-->

---
### Requirement: The Go backend reaches jobs only through the job service

The Go backend SHALL call the job service of its environment, named by `JOB_SERVICE_FUNCTION_NAME`, synchronously for `create`, `confirm_dispatch`, `reject_dispatch`, and `claim` and asynchronously for `complete` and `fail`, and SHALL NOT read or write any S3 object. The AI parser template SHALL set `JOB_SERVICE_FUNCTION_NAME` to the import of `<environment>-JobServiceFunctionArn`, SHALL allow the Go role `lambda:InvokeFunction` on that ARN, and SHALL give the Go role no S3 action and the Go function no `S3_BUCKET_NAME`. The submission endpoint SHALL answer from the job service's result: `next: "dispatch"` dispatches the background event, `next: "accepted"` returns HTTP 202 with the job ID, `next: "failed"` returns HTTP 500 with the job's stored error, `conflict` with `field: "parser"` returns HTTP 409 with `這次送出與先前的請求衝突，請重新送出一次。`, and `conflict` with `field: "blog_url"` returns HTTP 409 with `這次送出與先前另一篇文章的請求衝突，請重新送出一次。`; after a confirmed dispatch it SHALL call `confirm_dispatch` and after a definitely rejected dispatch `reject_dispatch`, and SHALL answer from their `next` the same way. Every other code, a throttled or failed invocation, a timeout, and a response that is not the documented shape SHALL return the retryable HTTP 503. The submission SHALL finish within 25 seconds, and each synchronous call SHALL wait at most 15 seconds. The worker SHALL check the parser before claiming, SHALL claim the job with a new random lowercase UUID claim token and the Lambda request ID, SHALL repeat once with the same token a claim whose invocation fails for any reason other than throttling (a timeout, a connection error, a function error, or a response that is not the documented shape), SHALL end without an error on `already_claimed`, `not_processing`, `not_found`, or `expired`, SHALL return an error on any other failed claim so that Lambda redelivers the event, and SHALL send `fail` with `timed_out: true` when its extraction deadline passes, `fail` with the failure explanation when extraction fails, and `complete` otherwise. A `complete` request larger than 256 KiB SHALL be replaced by `fail` with `解析出來的照片資料太多，無法保存，請改用照片較少的文章。`. The Go tests SHALL check every example of these six operations in `contracts/job/operations.json` except the examples that the Go tests list by name as not sent by the Go client, such as the examples of regular jobs: the client SHALL build the example's `request` from its inputs, and every other example's `response` SHALL map to an outcome that the Go tests list for that example's name. A name in that list that is not an example in the file SHALL fail the Go tests.

#### Scenario: Answer a submission from the job service result

- **GIVEN** the job service answers `create` for the submitted key as listed below
- **WHEN** a client submits an article to `POST /api/photos/agent` with that `Idempotency-Key`
- **THEN** the Go endpoint makes the listed calls and returns the listed response

##### Example: Submission outcomes

| `create` result | Dispatch outcome | Later call and its result | Response |
| --- | --- | --- | --- |
| `next: "dispatch"` | confirmed | `confirm_dispatch` returns `next: "accepted"` | HTTP 202 with the job ID |
| `next: "dispatch"` | definitely rejected | `reject_dispatch` returns `next: "failed"` with error `服務暫時無法開始處理這篇文章，請稍後再重新提交。` | HTTP 500 with that error |
| `next: "dispatch"` | unknown | none | HTTP 503 |
| `next: "accepted"` | none | none | HTTP 202 with the job ID |
| `next: "failed"` with error `AI 解析逾時，請重新提交文章。` | none | none | HTTP 500 with that error |
| `conflict` with `field: "blog_url"` | none | none | HTTP 409 with `這次送出與先前另一篇文章的請求衝突，請重新送出一次。` |
| `unavailable` | none | none | HTTP 503 |
| the invocation is throttled | none | none | HTTP 503 |

#### Scenario: Run a worker through the job service

- **GIVEN** a background event for an AI job and the job service results listed below
- **WHEN** the Go worker handles the event
- **THEN** it makes the listed calls and ends as listed, and it never reads or writes an S3 object

##### Example: Worker outcomes

| Parser | `claim` result | Extraction | Calls after the claim | Worker ends |
| --- | --- | --- | --- | --- |
| ready | `ok: true` | succeeds with 2 photos | `complete` with those photos | without an error |
| ready | `ok: true` | passes its deadline | `fail` with `timed_out: true` | without an error |
| ready | `already_claimed` | not started | none | without an error |
| ready | `expired` | not started | none, and one summary record with status `failed` | without an error |
| ready | the invocation is throttled | not started | none | with an error so that Lambda redelivers the event |
| ready | times out, then `ok: true` on the repeat with the same token | succeeds with 2 photos | `complete` with those photos | without an error |
| ready | fails with a function error on both calls with the same token | not started | none | with an error so that Lambda redelivers the event |
| permanently invalid | `ok: true` | not started | `fail` with `服務暫時無法解析這篇文章，請稍後再重新提交。` | without an error |
| transient secret read failure | not called | not started | none | with an error so that Lambda redelivers the event |

#### Scenario: Keep the Go template away from the photo bucket

- **WHEN** the AI parser template is evaluated with the test and with the production parameter file
- **THEN** the Go function's environment has `JOB_SERVICE_FUNCTION_NAME` equal to the import of `<environment>-JobServiceFunctionArn` and no `S3_BUCKET_NAME`, the Go role allows `lambda:InvokeFunction` only on its own function and that import, and the template contains no S3 action, bucket name, or S3 ARN

#### Scenario: Check the Go client against the shared examples

- **GIVEN** `contracts/job/operations.json` gains an example for `claim` that the Go tests do not list
- **WHEN** the Go test suite runs
- **THEN** the shared example test fails and names that example

#### Scenario: Skip the examples that the Go client does not send

- **GIVEN** `contracts/job/operations.json` holds the regular job examples `create_regular_new` and `claim_regular`, and the Go tests list both names as not sent by the Go client
- **WHEN** the Go test suite runs
- **THEN** the shared example test passes without an expected outcome for either example
- **AND** when the list also holds a name that is not an example in the file, the shared example test fails and names it

<!-- @trace
source: 02-accept-regular-jobs-in-job-service
updated: 2026-12-18
code:
  - CLAUDE.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/go.mod
  - apps/backend-go/go.sum
  - apps/backend-go/http.go
  - apps/backend-go/job_service_client.go
  - apps/backend-go/job_store.go
  - apps/backend-go/main.go
  - apps/backend-go/parser.go
  - apps/backend-go/submission.go
  - apps/backend-go/worker.go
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
  - infra/ai-parser.yaml
  - infra/contract/aiparser/doc.go
  - infra/contract/aiparser/paths.go
  - infra/contract/platform/paths.go
  - infra/photo-resources.yaml
tests:
  - apps/backend-go/dispatch_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/infra_contract_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/job_state_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/parser_test.go
  - apps/backend-go/secret_test.go
  - apps/backend-go/submission_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_job_operation_contracts.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_workers.py
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/aiparser/helpers_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: AI 任務讀不到不存在的文章時以文章不存在結束

Go 後端讀不到文章正文，原本要以「讀不到文章」失敗時，SHALL 先看這次讀取有沒有 `photo-jobs` 需求「不存在的文章以文章不存在的失敗結束」列出的證據：

- 桌面版文章頁、內嵌的 `mainFrame` 或手機版文章頁回 HTTP 404，而且重新導向之後的最終網址仍是這篇文章。
- 上述任一種頁面回 HTTP 200，最終網址仍是這篇文章，內容含有那個需求寫的刪除說明。

有任一證據時，任務 SHALL 以那個需求規定的結果失敗，`parse_failed` 紀錄的 `failure_category` SHALL 是 `article_not_found`；都沒有時 SHALL 照舊以 `article_unreadable` 失敗。讀到文章正文時，這些證據 SHALL NOT 影響結果。

讀取頁面的順序與次數 SHALL 照需求「AI extraction returns verified photos in article order」，不因為這個需求而改變。文章不存在時 SHALL NOT 呼叫模型，也 SHALL NOT 請求任何圖片。

#### Scenario: 分辨不存在與讀不到

- **GIVEN** 任務的文章是 `https://blog.naver.com/user/12345`，Naver 的回應如表列
- **WHEN** worker 解析這篇文章
- **THEN** 任務是 `failed`，`parse_failed` 紀錄的 `failure_category` 如表列，沒有呼叫模型，也沒有請求圖片

##### Example: 回應與失敗種類

| 桌面版文章頁 | `mainFrame` | 手機版文章頁 | `failure_category` |
| --- | --- | --- | --- |
| 200，有 `mainFrame` | 404 | 404 | `article_not_found` |
| 404 | 沒有 | 轉到 `/MobileErrorView.naver`，200 | `article_not_found` |
| 200，只有刪除說明 | 沒有 | 轉到 `/MobileErrorView.naver`，200 | `article_not_found` |
| 200，有 `mainFrame` | 200，只有刪除說明 | 轉到 `/MobileErrorView.naver`，200 | `article_not_found` |
| 503 | 沒有 | 200，只有刪除說明 | `article_not_found` |
| 503 | 沒有 | 404 | `article_not_found` |
| 200，有 `mainFrame` | 200，沒有正文 | 200，沒有正文 | `article_unreadable` |
| 503 | 沒有 | 503 | `article_unreadable` |
| 轉到另一篇文章，404 | 沒有 | 200，沒有正文 | `article_unreadable` |

#### Scenario: 讀到正文時不看證據

- **GIVEN** 桌面版文章頁有 `mainFrame`，`mainFrame` 回 404，手機版文章頁回 200，正文有一張驗證得過的照片
- **WHEN** worker 解析這篇文章
- **THEN** 任務是 `completed`，`image_urls` 有這張照片

<!-- @trace
source: restrict-extraction-browser-hosts
updated: 2026-12-22
code:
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
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/article_page.py
  - apps/backend/src/extraction/browser_hosts.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/jobs/submission.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/uv.lock
  - contracts/job/operations.json
  - infra/README.md
tests:
  - apps/backend-go/article_not_found_test.go
  - apps/backend-go/article_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/submission_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/browser_fakes.py
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/test_article_page.py
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_browser_hosts.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_extraction_in_chromium.py
  - apps/backend/tests/test_extraction_result.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_unavailable_article_flow.py
-->
