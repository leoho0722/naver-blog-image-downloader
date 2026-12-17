## MODIFIED Requirements

### Requirement: API submits AI photo extraction asynchronously

The test and production API Gateway deployments SHALL each route `POST /api/photos/agent` to the Go backend of the same environment. The request SHALL contain a `blog_url` identifying a single public Naver Blog article on `blog.naver.com` or `m.blog.naver.com` over HTTPS and a UUID in the `Idempotency-Key` header. Go SHALL accept a `blog_url` only when `NormalizeBlogURL` accepts it under the article URL check of the `photo-jobs` requirement "Photo jobs accept only single Naver blog article URLs", which accepts the article forms `/{blogId}/{logNo}`, `/PostView.naver?blogId=…&logNo=…`, `/PostView.nhn?blogId=…&logNo=…`, and `/{blogId}?logNo=…` with other query parameters ignored, and SHALL use the normalized URL that the check returns, `https://blog.naver.com/{blogId}/{logNo}`, as the job's `blog_url`. The Go backend SHALL create the initial job through the job service's `create`, which persists it with `expires_at` set to 8 minutes after submission, and SHALL return HTTP 202 with `job_id` and `status: "processing"` after confirming background dispatch or worker receipt. When the Lambda initialization could not configure the photo parser, the endpoint SHALL return HTTP 503 without creating a job or dispatching. Dispatch outcomes SHALL be classified as confirmed, unknown, or definitely rejected: timeouts, missing responses, Lambda throttling (HTTP 429), function update conflicts (HTTP 409), and service-side errors SHALL be unknown and SHALL leave the job processing with an HTTP 503 response; only errors that a retry cannot change, such as access denied, missing function, or invalid request (HTTP 400, 403, 404, 413), SHALL be definite rejections for which the Go backend calls the job service's `reject_dispatch`, which persists the job as `failed`, and the endpoint SHALL return HTTP 500 with an `error` message. Each environment's API, Lambda functions and their asynchronous workers, IAM roles and policies, and the S3 bucket for jobs and ZIP files SHALL be that environment's own resources: a test request SHALL NOT reach a production resource, and a production request SHALL NOT reach a test resource. The production Web build SHALL use the production API configuration. Error messages returned to the Web SHALL use plain language that a non-technical user can act on and SHALL NOT ask the user to act on internal identifiers such as the `Idempotency-Key`.

#### Scenario: Accept an eligible test request

- **WHEN** a client submits a valid public Naver Blog article to the test AI endpoint and background dispatch succeeds
- **THEN** the endpoint returns HTTP 202 with a job ID and `status: "processing"` while extraction proceeds in the background, and the stored job expires 8 minutes after submission

#### Scenario: Accept the named test stage route

- **GIVEN** HTTP API payload format 2.0 provides a named stage and a raw path prefixed with that same stage
- **WHEN** the request targets `POST /api/photos/agent` after removing that prefix
- **THEN** Go handles the request as an AI submission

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
- **THEN** the endpoint returns HTTP 400 with `{"error": "請貼上單篇 Naver 部落格文章的網址。"}`, calls no job service operation, and dispatches no background event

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

- **WHEN** a client submits a valid public Naver Blog article with an `Idempotency-Key` to the production AI endpoint and background dispatch succeeds
- **THEN** the endpoint returns HTTP 202 with a job ID and `status: "processing"`, and the production job service stores the job in the production bucket

#### Scenario: Test extraction and packaging stay in the test environment

- **GIVEN** the test Web build uses the independent test API
- **WHEN** a tester runs both extraction modes and downloads a selected subset
- **THEN** each request and worker uses the corresponding test Lambda and its test IAM role, and the jobs and ZIP files are stored in the shared test bucket

#### Scenario: Production extraction and packaging stay in the production environment

- **GIVEN** the production Web build uses the production API
- **WHEN** a user runs both extraction modes and downloads a selected subset
- **THEN** each request and worker uses the corresponding production Lambda and its production IAM role, and the jobs and ZIP files are stored in the production bucket
