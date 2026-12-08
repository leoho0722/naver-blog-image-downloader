# backend-ai-photo-parser Specification

## Purpose

Provide AI-assisted extraction of high-quality photos from public Naver Blog posts in the test and production environments, each on its own resources. Publish extraction jobs in the existing S3 format so Python can serve job status and deliver ZIP downloads.

## Requirements

### Requirement: API submits AI photo extraction asynchronously

The test and production API Gateway deployments SHALL each route `POST /api/photos/agent` to the Go backend of the same environment. The request SHALL contain a `blog_url` identifying a single public Naver Blog article on `blog.naver.com` or `m.blog.naver.com` over HTTPS and a UUID in the `Idempotency-Key` header. Go SHALL accept the article forms `/{blogId}/{logNo}`, `/PostView.naver?blogId=…&logNo=…`, `/PostView.nhn?blogId=…&logNo=…`, and `/{blogId}?logNo=…` with other query parameters ignored, and SHALL normalize each to `https://blog.naver.com/{blogId}/{logNo}`. The Go backend SHALL persist the initial job with `expires_at` set to 8 minutes after submission and SHALL return HTTP 202 with `job_id` and `status: "processing"` after confirming background dispatch or worker receipt. When the Lambda initialization could not configure the photo parser, the endpoint SHALL return HTTP 503 without creating a job or dispatching. Dispatch outcomes SHALL be classified as confirmed, unknown, or definitely rejected: timeouts, missing responses, Lambda throttling (HTTP 429), function update conflicts (HTTP 409), and service-side errors SHALL be unknown and SHALL leave the job processing with an HTTP 503 response; only errors that a retry cannot change, such as access denied, missing function, or invalid request (HTTP 400, 403, 404, 413), SHALL be definite rejections that persist the job as `failed` and return HTTP 500 with an `error` message. Each environment's API, Lambda functions and their asynchronous workers, IAM roles and policies, and the S3 bucket for jobs and ZIP files SHALL be that environment's own resources: a test request SHALL NOT reach a production resource, and a production request SHALL NOT reach a test resource. The production Web build SHALL use the production API configuration. Error messages returned to the Web SHALL use plain language that a non-technical user can act on and SHALL NOT ask the user to act on internal identifiers such as the `Idempotency-Key`.

#### Scenario: Accept an eligible test request

- **WHEN** a client submits a valid public Naver Blog article to the test AI endpoint and background dispatch succeeds
- **THEN** the endpoint returns HTTP 202 with a job ID and `status: "processing"` while extraction proceeds in the background, and the stored job expires 8 minutes after submission

#### Scenario: Accept the named test stage route

- **GIVEN** HTTP API payload format 2.0 provides a named stage and a raw path prefixed with that same stage
- **WHEN** the request targets `POST /api/photos/agent` after removing that prefix
- **THEN** Go handles the request as an AI submission

#### Scenario: Accept common Naver share URL forms

- **WHEN** a client submits an article URL in any supported form
- **THEN** Go stores the job with the normalized article URL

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

#### Scenario: Explain a malformed request without blaming the URL

- **WHEN** a client submits a supported article URL together with an unknown body field or without an `Idempotency-Key`
- **THEN** the endpoint returns HTTP 400 with an `error` that asks the user to reload the page and try again, and the `error` does not ask the user to paste a different URL

#### Scenario: Reject submissions while the parser is not configured

- **GIVEN** Lambda initialization failed to configure the photo parser
- **WHEN** a client submits a valid article
- **THEN** the endpoint returns HTTP 503, creates no job document, and dispatches no background event

#### Scenario: Report a background dispatch failure

- **GIVEN** the endpoint has persisted the initial job
- **WHEN** background dispatch is definitely rejected because the caller lacks permission to invoke the worker
- **THEN** the endpoint returns HTTP 500 with an `error` message and records the job as `failed`

#### Scenario: Keep a throttled dispatch retryable

- **GIVEN** the endpoint has persisted the initial job
- **WHEN** background dispatch fails with Lambda throttling or a function update conflict
- **THEN** the endpoint returns HTTP 503 and the job remains `processing`

#### Scenario: Accept AI submission in production

- **WHEN** a client submits a valid public Naver Blog article with an `Idempotency-Key` to the production AI endpoint and background dispatch succeeds
- **THEN** the endpoint returns HTTP 202 with a job ID and `status: "processing"`, and the production Go function stores the job in the production bucket

#### Scenario: Test extraction and packaging stay in the test environment

- **GIVEN** the test Web build uses the independent test API
- **WHEN** a tester runs both extraction modes and downloads a selected subset
- **THEN** each request and worker uses the corresponding test Lambda and its test IAM role, and the jobs and ZIP files are stored in the shared test bucket

#### Scenario: Production extraction and packaging stay in the production environment

- **GIVEN** the production Web build uses the production API
- **WHEN** a user runs both extraction modes and downloads a selected subset
- **THEN** each request and worker uses the corresponding production Lambda and its production IAM role, and the jobs and ZIP files are stored in the production bucket


<!-- @trace
source: add-go-agent-photo-parser, 02-launch-ai-parser-in-production
updated: 2026-12-04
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
  - apps/backend-go/Dockerfile
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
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
  - apps/backend/README.md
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
  - infra/account-bootstrap.yaml
  - infra/ai-parser.yaml
  - infra/api-gateway.yaml
  - infra/params/naver-account-bootstrap.json
  - infra/params/prod-ai-parser.json
  - infra/params/prod-api-gateway.json
  - infra/params/prod-photo-resources.json
  - infra/params/test-api-gateway.json
  - infra/params/test-photo-resources.json
  - infra/photo-resources.yaml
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
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/account/policy_test.go
  - infra/contract/aiparser/ai_parser_test.go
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

CloudFormation SHALL provision the Python test Lambda function, its execution role, and a shared private S3 bucket from the shared photo resources template with `Environment` set to `test`, and SHALL provision the Go test Lambda function and its distinct execution role from the AI parser template with `Environment` set to `test`. The test API Gateway SHALL be its own stack and SHALL route `/api/photos/agent` to the Go function exported by the test AI parser stack. The stacks SHALL take both test container images as inputs, configure both functions to use the test bucket, and output the two function ARNs and the bucket name. An operator SHALL be able to update the test stacks either locally or through the manually triggered test deployment workflow. The roles SHALL limit asynchronous invocation to their respective function and data access to the test bucket. The test web origin SHALL be able to retrieve a ZIP using its signed S3 URL. The Go function SHALL receive the Anthropic credential only as the ARN of a Secrets Manager secret in `ANTHROPIC_SECRET_ARN`, SHALL read the `ANTHROPIC_API_KEY` field of that secret during initialization and, after a transient read failure, SHALL retry the read on a later invocation no more than once per cooldown period. A read rejected because the secret does not exist, access is denied, or the request is invalid SHALL be a permanent configuration error that is not retried, and its role SHALL allow `secretsmanager:GetSecretValue` only on that secret. The function configuration SHALL NOT contain the API key. The model written in the AI parser template SHALL be an identifier that the Go parser accepts.

#### Scenario: Provision test workers and storage from source control

- **GIVEN** test images and test configuration are available
- **WHEN** an operator deploys the shared photo resources template, the AI parser template with the test bucket, and the API Gateway template with the two test functions, all with `Environment` set to `test`
- **THEN** the two routes invoke the dedicated test functions, and each function runs under its own test role and uses the same test bucket for task handoff

#### Scenario: Keep the API key out of the function configuration

- **GIVEN** the test infrastructure is deployed with a test secret ARN
- **WHEN** an operator reads the Go function configuration
- **THEN** its environment contains the secret ARN and no API key value

#### Scenario: Rotate the API key without redeploying

- **GIVEN** the Go function reads its key from the test secret
- **WHEN** an operator stores a new key value in the same secret and a new execution environment starts
- **THEN** the new execution environment uses the new key without a stack update


<!-- @trace
source: add-go-agent-photo-parser, 01-manage-all-environments-with-cloudformation
updated: 2026-12-03
code:
  - .devcontainer/devcontainer.json
  - .github/workflows/backend-cd.yml
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-pages.yml
  - .github/workflows/deploy-test.yml
  - .github/workflows/infra-ci.yml
  - .github/workflows/web-cd.yml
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
  - apps/backend/.env.example
  - apps/backend/CLAUDE.md
  - apps/backend/Makefile
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/scripts/deploy-image.sh
  - apps/backend/scripts/setup-aws-resources.sh
  - apps/backend/scripts/update-function.sh
  - apps/backend/src/job_store/base.py
  - apps/backend/src/job_store/job.py
  - apps/backend/src/routes/photos.py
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
  - infra/README.md
  - infra/account-bootstrap.yaml
  - infra/ai-parser.yaml
  - infra/api-gateway.yaml
  - infra/contract/account/doc.go
  - infra/contract/account/paths.go
  - infra/contract/aiparser/doc.go
  - infra/contract/aiparser/paths.go
  - infra/contract/conditions.go
  - infra/contract/doc.go
  - infra/contract/go.mod
  - infra/contract/go.sum
  - infra/contract/intrinsic.go
  - infra/contract/params.go
  - infra/contract/repo.go
  - infra/contract/resolve.go
  - infra/contract/shared/doc.go
  - infra/contract/shared/paths.go
  - infra/contract/template.go
  - infra/contract/testdata/condition-cycle.yaml
  - infra/contract/testdata/duplicate-key-nested.yaml
  - infra/contract/testdata/duplicate-key-top-level.yaml
  - infra/contract/testdata/intrinsics.yaml
  - infra/contract/testdata/params-duplicate-key.json
  - infra/contract/testdata/params-use-previous-value.json
  - infra/contract/testdata/params-valid.json
  - infra/contract/testdata/params-wrong-shape.json
  - infra/contract/testdata/template-anchor-alias.yaml
  - infra/contract/testdata/template-merge-key.yaml
  - infra/contract/testdata/unknown-tag.yaml
  - infra/contract/testdata/workflow-anchor-alias.yml
  - infra/contract/testdata/workflow-duplicate-key.yml
  - infra/contract/testdata/workflow-merge-key.yml
  - infra/contract/testdata/workflow-sample.yml
  - infra/contract/workflow.go
  - infra/contract/workflows/doc.go
  - infra/contract/workflows/paths.go
  - infra/contract/yamlnode.go
  - infra/params/naver-account-bootstrap.json
  - infra/params/prod-api-gateway.json
  - infra/params/prod-photo-resources.json
  - infra/params/test-ai-parser.json
  - infra/params/test-api-gateway.json
  - infra/params/test-photo-resources.json
  - infra/photo-resources.yaml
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
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/account/identifiers_test.go
  - infra/contract/account/policy_test.go
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/aiparser/helpers_test.go
  - infra/contract/conditions_test.go
  - infra/contract/helpers_test.go
  - infra/contract/intrinsic_test.go
  - infra/contract/params_test.go
  - infra/contract/repo_test.go
  - infra/contract/resolve_test.go
  - infra/contract/shared/api_gateway_test.go
  - infra/contract/shared/helpers_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/shared/public_entry_test.go
  - infra/contract/template_test.go
  - infra/contract/workflow_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/web_cd_test.go
  - infra/contract/workflows/workflows_test.go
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

The Go backend SHALL publish distinct body-photo URLs in article order. Each URL SHALL be a validated HTTPS URL for an allowed image host and SHALL identify the highest available quality supported by article evidence and a verified CDN transformation when applicable. Image verification SHALL decode JPEG, PNG, GIF, and WebP dimensions, and image requests SHALL advertise only those formats. A completed result SHALL contain `total_images`, `successful_downloads`, `failure_downloads`, `image_urls`, `errors`, and `elapsed_time` in the existing result format. `total_images` SHALL count every selected body photo, including photos that were skipped; selected photos that resolve to the same verified URL SHALL count once. Images without a source, without HTTPS, or outside the allowed hosts SHALL NOT become candidates and SHALL NOT be requested. When the article is readable, a selected photo that redirects outside the allowed hosts, fails to download, or cannot be measured SHALL be omitted from `image_urls`, counted in `failure_downloads`, and described in `result.errors` by its position among the selected photos, without a request to any disallowed destination. The backend SHALL publish `completed` when at least one body photo is verified and SHALL publish `failed` when body photos exist but none can be verified. The backend SHALL publish an empty completed result only when the article was read successfully and the absence of body photos can be established. When the desktop page has no matching `mainFrame` for the requested article, the backend SHALL read the mobile page of the same article. If the final article URL belongs to a different post or the article cannot be read, the backend SHALL publish `failed` with a user-facing message in `result.errors`. After reading the article, Go SHALL collect image candidates from the allowed hosts inside the article body container, or from the whole page when no SmartEditor body container exists, and SHALL describe each candidate to the model only with text features: candidate number, whether it is inside the body container, module type, class, alternative or caption text, nearby text, declared size, and the image host and file name without the rest of the URL. Images from other hosts SHALL NOT be sent to the model, and image bytes SHALL NOT be sent. When the article cannot be read, the backend SHALL NOT call the model. When the readable article has no candidate, the backend SHALL publish an empty completed result without a model call. Otherwise the backend SHALL call the model once per job with structured output constrained by a JSON schema, asking for the numbers of the body-photo candidates in article order, and SHALL treat a response that contains an unknown or repeated candidate number as unusable. When the model selects no candidate, the backend SHALL publish an empty completed result only if the SmartEditor image rule also selects no candidate, and SHALL otherwise treat the response as unusable. When more than 200 candidates are collected, the backend SHALL skip the model call and use the SmartEditor image rule. Go SHALL verify only the selected candidates, in article order. When the model call fails or its response is unusable, the backend SHALL use the SmartEditor image rule, which selects candidates of class `se-image-resource` inside the body container; when that rule selects no candidate while candidates exist, the backend SHALL publish `failed`. The model call SHALL retry transient API errors, including HTTP 408, 409, 429, 5xx, and 529, at most 2 times within the extraction deadline. The published URLs SHALL always be the list verified by Go. The worker SHALL bound the extraction by the job's `expires_at` minus the publication reserve and SHALL NOT start a model call after that point.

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
### Requirement: AI extraction records diagnostics and model usage

The Go worker SHALL emit one structured log record for each model call and one summary record for each job that reaches a terminal state, each keyed by `job_id`. A model-call record SHALL include the call number, the number of HTTP attempts including SDK retries, an outcome category of success, API error, transport error, or unverifiable response, the HTTP status and API error type when present, and the input, output, cache-creation, and cache-read token counts. A summary record SHALL include the terminal status, photo count, failed photo count, token totals across all model calls, elapsed seconds, the selection source (`model` or `heuristic_fallback`), the number of candidates selected by the model, the number selected by the SmartEditor image rule, and how many each selected that the other did not. A worker whose parser configuration is permanently invalid SHALL persist the job as `failed` and record the configuration error category. A worker whose parser is unavailable only because of a transient secret read failure SHALL record that category, leave the job `processing`, and return an error so that Lambda redelivers the background event. Records SHALL NOT contain API keys, article HTML, image URLs, or model output text.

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
- **THEN** it persists the job as `failed` through a conditional write and records the configuration error category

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
- **THEN** it persists the job as `failed` with a permanent configuration category and does not read the secret again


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
### Requirement: Python can look up a stable AI extraction result

The Go backend SHALL use a job ID and S3 task document compatible with the existing Python status and packaging interfaces. AI jobs SHALL record `parser: "ai"` and `expires_at` as UTC Unix seconds. Existing jobs without the AI marker SHALL remain readable. The Python status action SHALL return the stored processing, completed, or failed state. On observing an expired processing AI job, the Go worker and Python status or package handler SHALL persist failure through a conditional transition from processing. The Go worker SHALL check the deadline before publishing completion. A worker retry or late result SHALL NOT replace a persisted terminal state. On a conflicting write, the caller SHALL read the stored state before deciding its next transition or response. When repeated write conflicts prevent the status action from settling an expired job, it SHALL return HTTP 503 with an `error` message. When an AI job document has malformed AI fields, the status action SHALL return HTTP 500 with an `error` message. The status action SHALL NOT let either condition escape as an unhandled Lambda error.

#### Scenario: Poll an AI job through Python

- **GIVEN** the test AI endpoint returned a job ID
- **WHEN** a client polls `POST /api/photos` with `action: "status"` and that job ID before and after successful extraction
- **THEN** Python reports `processing` while the job is active and `completed` with the resulting photo list when it finishes

#### Scenario: Reject a late completion after timeout

- **GIVEN** an AI job remains processing past its deadline
- **WHEN** a client checks its status and a delayed worker subsequently tries to publish an image list
- **THEN** Python persists and reports a failed job with an error and the delayed result does not become a completed photo list

#### Scenario: Reject a late worker result without a status poll

- **GIVEN** an AI job is still processing and nobody has polled its status after the deadline
- **WHEN** the worker attempts to publish the photo list at or after `expires_at`
- **THEN** the worker persists failure and never publishes the late photo list

#### Scenario: Resolve a race between polling and worker publication

- **GIVEN** a Python status request and Go background worker read the same processing AI job
- **WHEN** both attempt conditional writes across the deadline
- **THEN** one terminal state is persisted and the losing side rereads it without allowing a completion after the deadline

#### Scenario: Retain a published index mapping on worker retry

- **GIVEN** a completed job lists photo A before photo B
- **WHEN** a worker retry produces the same two photos in the reverse order
- **THEN** subsequent status requests and packaging still read A at index 0 and B at index 1

#### Scenario: Report a retryable error when the status cannot settle

- **GIVEN** an expired processing AI job whose conditional failure write keeps conflicting
- **WHEN** a client polls its status
- **THEN** Python returns HTTP 503 with an `error` message

#### Scenario: Report malformed AI job data

- **GIVEN** an AI job document whose `expires_at` cannot be parsed
- **WHEN** a client polls its status
- **THEN** Python returns HTTP 500 with an `error` message and no job status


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

When a submission reuses the `Idempotency-Key` of a `processing` AI job that has passed `expires_at` and has neither a dispatch confirmation nor a worker claim, the Go endpoint SHALL persist the job as `failed` with the timeout explanation through a conditional write and SHALL return HTTP 500 with that explanation. When the conditional write conflicts, the endpoint SHALL respond according to the job state it reads again.

#### Scenario: Resubmit an expired job that was never accepted

- **GIVEN** a `processing` AI job past `expires_at` without `dispatch_confirmed_at` or `worker_claimed_at`
- **WHEN** a client resubmits the same article with the same `Idempotency-Key`
- **THEN** the endpoint returns HTTP 500 with the timeout explanation and the stored job is `failed`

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
### Requirement: Production AI extraction runs on dedicated production resources

CloudFormation SHALL provision the production Go Lambda function, its execution role, and its log group from the AI parser template with the production parameter file, in a stack separate from the production photo resources and API Gateway stacks, with resource names derived from that stack's name. The production AI parser stack SHALL read the production bucket name from the export of the production photo resources stack, so that the Go function uses the bucket that the production Python function uses. The production API Gateway stack SHALL add the `POST /api/photos/agent` route, its integration with the Go function exported by the production AI parser stack, and the invoke permission. Neither API Gateway stack SHALL define an `OPTIONS` route. The Go function SHALL receive the Anthropic credential only as the ARN of a production Secrets Manager secret in `ANTHROPIC_SECRET_ARN`, its role SHALL allow `secretsmanager:GetSecretValue` only on that secret, and the function configuration SHALL NOT contain the API key. The production stage SHALL throttle `POST /api/photos/agent` to 2 requests per second with a burst of 5 and SHALL keep the existing throttling of every other route. Setting the reserved concurrency of the production Go function to 0 SHALL stop AI extraction without affecting the Python routes.

#### Scenario: Package an AI job in production

- **GIVEN** the production AI parser stack is deployed and a production AI job has completed
- **WHEN** a user requests a ZIP of that job's photos
- **THEN** the production Python function packages the photos from the production bucket and returns a signed URL for the ZIP

#### Scenario: Throttle only the AI route

- **WHEN** a client sends more than 5 requests to `POST /api/photos/agent` of the production API within one second while another client submits to `POST /api/photos`
- **THEN** the requests to the AI route beyond the limit receive HTTP 429, and the request to `POST /api/photos` is not rejected by that limit

#### Scenario: Keep the API key out of the production function configuration

- **GIVEN** the production AI parser stack is deployed with a production secret ARN
- **WHEN** an operator reads the production Go function configuration
- **THEN** its environment contains the secret ARN and no API key value

#### Scenario: Stop AI extraction in an emergency

- **GIVEN** the production AI route is deployed
- **WHEN** an operator sets the reserved concurrency of the production Go function to 0 and a client submits an article to the AI endpoint
- **THEN** the submission fails without a model request, and a submission to `POST /api/photos` still succeeds


<!-- @trace
source: 02-launch-ai-parser-in-production
updated: 2026-12-04
code:
  - .github/workflows/backend-cd.yml
  - .github/workflows/backend-go-cd.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-backend-component.yml
  - .github/workflows/deploy-pages.yml
  - CLAUDE.md
  - README.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend/README.md
  - apps/backend/pyproject.toml
  - apps/web/.env.example
  - apps/web/src/components/blog-input/BlogInputForm.tsx
  - apps/web/src/components/blog-input/LeoKitBlogControls.tsx
  - apps/web/src/lib/config/api.ts
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/src/vite-env.d.ts
  - infra/README.md
  - infra/account-bootstrap.yaml
  - infra/ai-parser.yaml
  - infra/api-gateway.yaml
  - infra/params/naver-account-bootstrap.json
  - infra/params/prod-ai-parser.json
  - infra/params/prod-api-gateway.json
  - infra/params/prod-photo-resources.json
  - infra/params/test-api-gateway.json
  - infra/params/test-photo-resources.json
  - infra/photo-resources.yaml
tests:
  - apps/backend-go/infra_contract_test.go
  - apps/web/src/__tests__/components/blog-input/BlogInputForm.test.tsx
  - apps/web/src/__tests__/lib/api/client.test.ts
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/account/policy_test.go
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/shared/api_gateway_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/helpers_test.go
-->

---
### Requirement: The AI route answers cross-origin requests in production

The production API SHALL answer cross-origin preflight requests through its API Gateway CORS configuration, allowing only the GitHub Pages origin `https://leoho0722.github.io`, the methods `OPTIONS` and `POST`, and the request headers `content-type` and `idempotency-key`, without invoking the Go function or the Python function. The CORS configuration covers the whole production API, so the Python route `POST /api/photos` SHALL allow the same origin, methods, and request headers as the AI route `POST /api/photos/agent`. The production API SHALL NOT allow the wildcard origin `*`, and a preflight request from any origin other than `https://leoho0722.github.io` SHALL NOT receive an `access-control-allow-origin` header. A request that a browser sends without a preflight from any other origin SHALL NOT receive an `access-control-allow-origin` header either, even though the Python function returns its own CORS headers.

#### Scenario: Answer the AI preflight in production

- **WHEN** a browser on the GitHub Pages origin `https://leoho0722.github.io` sends a preflight `OPTIONS` request for `POST /api/photos/agent` that asks to send `Content-Type` and `Idempotency-Key`
- **THEN** the production API returns HTTP 204 with headers that allow that origin, the `POST` method, and both request headers, and the Go function is not invoked

##### Example: Preflight response headers

- **GIVEN** an `OPTIONS /api/photos/agent` request with `Origin: https://leoho0722.github.io`, `Access-Control-Request-Method: POST` and `Access-Control-Request-Headers: content-type,idempotency-key`
- **WHEN** the production API responds
- **THEN** the status is 204, `access-control-allow-origin` is `https://leoho0722.github.io`, `access-control-allow-methods` is `OPTIONS,POST`, and `access-control-allow-headers` is `content-type,idempotency-key`

#### Scenario: Apply the GitHub Pages origin to the Python routes

- **WHEN** a browser on `https://leoho0722.github.io` sends a preflight request for `POST /api/photos` to the production API that asks to send `Content-Type`
- **THEN** the response is HTTP 204, allows the origin `https://leoho0722.github.io` and the methods `OPTIONS,POST`, and the Python function is not invoked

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


<!-- @trace
source: restrict-prod-cors-to-github-pages
updated: 2026-12-09
code:
  - README.md
  - apps/web/CLAUDE.md
  - infra/README.md
  - infra/platform/VERSION
  - infra/platform/api-gateway.yaml
tests:
  - infra/contract/platform/api_gateway_test.go
-->

---
### Requirement: Go releases deploy production through their own workflow

The Go backend SHALL keep its semantic version in `apps/backend-go/VERSION`. When Backend Go CI succeeds for a push to `main` and that version has no `backend-go-v<version>` tag, the Backend Go CD workflow SHALL build the Go image in a job without deployment credentials, push it to the production Go ECR repository with a tag that contains the version and the commit, update the production AI parser stack through the production execution role by passing its parameter file and the new Go image, and create the `backend-go-v<version>` tag and Release on the deployed commit only after the stack update succeeds. When the tag already exists, the workflow SHALL skip deployment and report a notice that states whether the Go source under `apps/backend-go`, the AI parser template, or its production parameter file changed since the last Go release. Runs of the Backend Go CD workflow SHALL be serialized as whole runs. A Python release SHALL NOT redeploy the Go function, and a Go release SHALL NOT update the production photo resources or API Gateway stacks.

#### Scenario: Release a new Go version

- **WHEN** a commit that bumps `apps/backend-go/VERSION` to a version without a tag is pushed to `main` and passes Backend Go CI
- **THEN** the production Go function runs the image built from that commit, and the `backend-go-v<version>` tag and Release point to that commit

#### Scenario: Skip an unchanged Go version

- **GIVEN** the Go version already has a `backend-go-v` tag
- **WHEN** a commit that changes the AI parser template without bumping `apps/backend-go/VERSION` is pushed to `main` and passes Backend Go CI
- **THEN** Backend Go CD reports a notice that the AI parser template changed since the last Go release, pushes no image, and updates no stack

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
source: 04-add-platform-release-line
updated: 2026-12-08
code:
  - .github/workflows/backend-cd.yml
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-cd.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-backend-component.yml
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
  - infra/contract/shared/api_gateway_test.go
  - infra/contract/shared/helpers_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/shared/public_entry_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/backend_go_ci_test.go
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