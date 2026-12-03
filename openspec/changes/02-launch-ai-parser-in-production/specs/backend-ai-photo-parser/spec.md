## RENAMED Requirements

- FROM: `### Requirement: Test API submits AI photo extraction asynchronously`
- TO: `### Requirement: API submits AI photo extraction asynchronously`

## MODIFIED Requirements

### Requirement: Test API submits AI photo extraction asynchronously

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

## ADDED Requirements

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

### Requirement: The AI route answers cross-origin requests in production

The production API SHALL answer cross-origin preflight requests through its API Gateway CORS configuration, allowing the origin `*`, the methods `OPTIONS` and `POST`, and the request headers `content-type` and `idempotency-key`, without invoking the Go function. Adding the AI route SHALL NOT change the origin or methods that the production API allows for the existing Python routes; the only change to their CORS behavior SHALL be the additionally allowed `idempotency-key` header.

#### Scenario: Answer the AI preflight in production

- **WHEN** a browser on the production Web origin sends a preflight `OPTIONS` request for `POST /api/photos/agent` that asks to send `Content-Type` and `Idempotency-Key`
- **THEN** the production API returns HTTP 204 with headers that allow that origin, the `POST` method, and both request headers, and the Go function is not invoked

##### Example: Preflight response headers

- **GIVEN** an `OPTIONS /api/photos/agent` request with `Access-Control-Request-Method: POST` and `Access-Control-Request-Headers: content-type,idempotency-key`
- **WHEN** the production API responds
- **THEN** the status is 204, `access-control-allow-origin` is `*`, `access-control-allow-methods` is `OPTIONS,POST`, and `access-control-allow-headers` is `content-type,idempotency-key`

#### Scenario: Keep the Python routes' CORS origin and methods

- **WHEN** a browser sends a preflight request for `POST /api/photos` to the production API that asks to send `Content-Type`
- **THEN** the response is HTTP 204 and still allows the origin `*` and the methods `OPTIONS,POST`, as before the AI route was added

### Requirement: Go releases deploy production through their own workflow

The Go backend SHALL keep its semantic version in `apps/backend-go/VERSION`. When Backend Go CI succeeds for a push to `main` and that version has no `backend-go-v<version>` tag, the Backend Go CD workflow SHALL build the Go image in a job without deployment credentials, push it to the production Go ECR repository with a tag that contains the version and the commit, update the production AI parser stack through the production execution role by passing its parameter file and the new Go image, and create the `backend-go-v<version>` tag and Release on the deployed commit only after the stack update succeeds. When the tag already exists, the workflow SHALL skip deployment and report a notice that states whether the Go source under `apps/backend-go`, the AI parser template, or its production parameter file changed since the last Go release. Runs of the Backend Go CD workflow SHALL be serialized as whole runs. A Python release SHALL NOT redeploy the Go function, and a Go release SHALL NOT update the production photo resources or API Gateway stacks.

#### Scenario: Release a new Go version

- **WHEN** a commit that bumps `apps/backend-go/VERSION` to a version without a tag is pushed to `main` and passes Backend Go CI
- **THEN** the production Go function runs the image built from that commit, and the `backend-go-v<version>` tag and Release point to that commit

#### Scenario: Skip an unchanged Go version

- **WHEN** a commit that changes the AI parser template without bumping `apps/backend-go/VERSION` is pushed to `main` and passes Backend Go CI
- **THEN** Backend Go CD reports a notice that the AI parser template changed since the last Go release, pushes no image, and updates no stack

#### Scenario: Report unreleased Go source changes

- **WHEN** a commit that changes Go source under `apps/backend-go` without bumping `apps/backend-go/VERSION` is pushed to `main` and passes Backend Go CI
- **THEN** Backend Go CD reports a notice that the Go source changed since the last Go release, pushes no image, and updates no stack

#### Scenario: Keep Python and Go releases independent

- **WHEN** a commit that bumps only the Python backend version is pushed to `main`
- **THEN** Backend CD updates the production photo resources and API Gateway stacks, and the production AI parser stack is not updated

#### Scenario: Do not release Go after a failed stack update

- **WHEN** the production AI parser stack update fails and CloudFormation rolls back
- **THEN** Backend Go CD fails and no `backend-go-v` tag or Release is created
