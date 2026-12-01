# backend-ai-photo-parser Specification

## Purpose

Provide a test-environment path for AI-assisted extraction of high-quality photos from public Naver Blog posts. Publish extraction jobs in the existing S3 format so Python can serve job status and deliver ZIP downloads.

## Requirements

### Requirement: Test API submits AI photo extraction asynchronously

The test API Gateway deployment SHALL route `POST /api/photos/agent` to the Go backend. The request SHALL contain a `blog_url` identifying a single public Naver Blog article on `blog.naver.com` or `m.blog.naver.com` over HTTPS and a UUID in the `Idempotency-Key` header. Go SHALL accept the article forms `/{blogId}/{logNo}`, `/PostView.naver?blogId=…&logNo=…`, `/PostView.nhn?blogId=…&logNo=…`, and `/{blogId}?logNo=…` with other query parameters ignored, and SHALL normalize each to `https://blog.naver.com/{blogId}/{logNo}`. The Go backend SHALL persist the initial job with `expires_at` set to 8 minutes after submission and SHALL return HTTP 202 with `job_id` and `status: "processing"` after confirming background dispatch or worker receipt. When the Lambda initialization could not configure the photo parser, the endpoint SHALL return HTTP 503 without creating a job or dispatching. Dispatch outcomes SHALL be classified as confirmed, unknown, or definitely rejected: timeouts, missing responses, Lambda throttling (HTTP 429), function update conflicts (HTTP 409), and service-side errors SHALL be unknown and SHALL leave the job processing with an HTTP 503 response; only errors that a retry cannot change, such as access denied, missing function, or invalid request (HTTP 400, 403, 404, 413), SHALL be definite rejections that persist the job as `failed` and return HTTP 500 with an `error` message. The test API, Lambda functions and their asynchronous workers, IAM roles and policies, and the S3 bucket for jobs and ZIP files SHALL use dedicated test resources. The production API deployment SHALL reject the AI route. The production Web build SHALL use the production API configuration. Error messages returned to the Web SHALL use plain language that a non-technical user can act on and SHALL NOT ask the user to act on internal identifiers such as the `Idempotency-Key`.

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

#### Scenario: Reject AI submission in production

- **WHEN** a client sends `POST /api/photos/agent` to the production deployment
- **THEN** production rejects the request before any AI extraction starts

#### Scenario: Test extraction and packaging stay in the test environment

- **GIVEN** the test Web build uses the independent test API
- **WHEN** a tester runs both extraction modes and downloads a selected subset
- **THEN** each request and worker uses the corresponding test Lambda and its test IAM role, and the jobs and ZIP files are stored in the shared test bucket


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
### Requirement: Test extraction infrastructure can be provisioned independently

CloudFormation SHALL provision the two dedicated test Lambda functions, their distinct execution roles, and a shared private S3 bucket in a stack separate from the test API Gateway. The stack SHALL take both test container images as inputs, configure both functions to use its bucket, and output the two function ARNs and the bucket name. The roles SHALL limit asynchronous invocation to their respective function and data access to the test bucket. The test web origin SHALL be able to retrieve a ZIP using its signed S3 URL. The Go function SHALL receive the Anthropic credential only as the ARN of a Secrets Manager secret in `ANTHROPIC_SECRET_ARN`, SHALL read the `ANTHROPIC_API_KEY` field of that secret during initialization and, after a transient read failure, SHALL retry the read on a later invocation no more than once per cooldown period. A read rejected because the secret does not exist, access is denied, or the request is invalid SHALL be a permanent configuration error that is not retried, and its role SHALL allow `secretsmanager:GetSecretValue` only on that secret. The function configuration SHALL NOT contain the API key. The model parameter SHALL accept only identifiers that the Go parser accepts.

#### Scenario: Provision test workers and storage from source control

- **GIVEN** test images and test configuration are available
- **WHEN** an operator deploys the test infrastructure and passes its function ARN outputs to the test Gateway stack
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
### Requirement: Python can look up a stable AI extraction result

The Go backend SHALL use a job ID and S3 task document compatible with the existing Python status and packaging interfaces. AI jobs SHALL record `parser: "ai"` and `expires_at` as UTC Unix seconds. Existing jobs without the AI marker SHALL remain readable. The Python status action SHALL return the stored processing, completed, or failed state. On observing an expired processing AI job, the Go worker and Python status or package handler SHALL persist failure through a conditional transition from processing. The Go worker SHALL check the deadline before publishing completion. A worker retry or late result SHALL NOT replace a persisted terminal state. On a conflicting write, the caller SHALL read the stored state before deciding its next transition or response. When repeated write conflicts prevent the status action from settling an expired job, it SHALL return HTTP 503 with an `error` message. When an AI job document has malformed AI fields, the status action SHALL return HTTP 500 with an `error` message. The status action SHALL NOT let either condition escape as an unhandled Lambda error.

#### Scenario: Poll an AI job through Python

- **GIVEN** the test AI endpoint returned a job ID
- **WHEN** a client polls `POST /api/photos` with `action: "status"` and that job ID before and after successful extraction
- **THEN** Python reports `processing` while the job is active and `completed` with the resulting photo list when it finishes

#### Scenario: Fail fast when the secret cannot be accessed

- **GIVEN** a processing job and a worker whose secret read was rejected with access denied
- **WHEN** the worker receives the job's background event after the cooldown period
- **THEN** it persists the job as `failed` with a permanent configuration category and does not read the secret again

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