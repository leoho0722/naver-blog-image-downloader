## MODIFIED Requirements

### Requirement: API submits AI photo extraction asynchronously

The test and production API Gateway deployments SHALL each route `POST /api/photos/agent` to the Go backend of the same environment. The request SHALL contain a `blog_url` identifying a single public Naver Blog article on `blog.naver.com` or `m.blog.naver.com` over HTTPS and a UUID in the `Idempotency-Key` header. Go SHALL accept the article forms `/{blogId}/{logNo}`, `/PostView.naver?blogId=…&logNo=…`, `/PostView.nhn?blogId=…&logNo=…`, and `/{blogId}?logNo=…` with other query parameters ignored, and SHALL normalize each to `https://blog.naver.com/{blogId}/{logNo}`. The Go backend SHALL create the initial job through the job service's `create`, which persists it with `expires_at` set to 8 minutes after submission, and SHALL return HTTP 202 with `job_id` and `status: "processing"` after confirming background dispatch or worker receipt. When the Lambda initialization could not configure the photo parser, the endpoint SHALL return HTTP 503 without creating a job or dispatching. Dispatch outcomes SHALL be classified as confirmed, unknown, or definitely rejected: timeouts, missing responses, Lambda throttling (HTTP 429), function update conflicts (HTTP 409), and service-side errors SHALL be unknown and SHALL leave the job processing with an HTTP 503 response; only errors that a retry cannot change, such as access denied, missing function, or invalid request (HTTP 400, 403, 404, 413), SHALL be definite rejections for which the Go backend calls the job service's `reject_dispatch`, which persists the job as `failed`, and the endpoint SHALL return HTTP 500 with an `error` message. Each environment's API, Lambda functions and their asynchronous workers, IAM roles and policies, and the S3 bucket for jobs and ZIP files SHALL be that environment's own resources: a test request SHALL NOT reach a production resource, and a production request SHALL NOT reach a test resource. The production Web build SHALL use the production API configuration. Error messages returned to the Web SHALL use plain language that a non-technical user can act on and SHALL NOT ask the user to act on internal identifiers such as the `Idempotency-Key`.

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

### Requirement: Python can look up a stable AI extraction result

The Go backend SHALL create, claim, and finish AI jobs only through the job service, which stores them as S3 task documents compatible with the existing Python status and packaging interfaces. AI jobs SHALL record `parser: "ai"` and `expires_at` as UTC Unix seconds. Existing jobs without the AI marker SHALL remain readable. The Python status action SHALL return the stored processing, completed, or failed state. On observing an expired processing AI job, the job service, whether it serves a Go submission, claim, or worker result or a Python status or package request, SHALL persist failure through a conditional transition from processing. The Go worker SHALL stop extraction before the deadline, and the job service SHALL compare the deadline with the time at which it stores a worker result. A worker retry or late result SHALL NOT replace a persisted terminal state. On a conflicting write, the job service SHALL read the stored state before deciding its next transition or response. When repeated write conflicts prevent the status action from settling an expired job, it SHALL return HTTP 503 with an `error` message. When an AI job document has malformed AI fields, the status action SHALL return HTTP 500 with an `error` message. The status action SHALL NOT let either condition escape as an unhandled Lambda error.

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
- **THEN** Python returns HTTP 503 with an `error` message

#### Scenario: Report malformed AI job data

- **GIVEN** an AI job document whose `expires_at` cannot be parsed
- **WHEN** a client polls its status
- **THEN** Python returns HTTP 500 with an `error` message and no job status

### Requirement: Resubmitting an expired unaccepted job reports the timeout

When a submission reuses the `Idempotency-Key` of a `processing` AI job that has passed `expires_at` and has neither a dispatch confirmation nor a worker claim, the job service SHALL persist the job as `failed` with the timeout explanation through a conditional write when the Go endpoint calls `create`, and the Go endpoint SHALL return HTTP 500 with that explanation. When the conditional write conflicts, the job service SHALL decide again from the job state it reads again, and the Go endpoint SHALL respond according to that decision.

#### Scenario: Resubmit an expired job that was never accepted

- **GIVEN** a `processing` AI job past `expires_at` without `dispatch_confirmed_at` or `worker_claimed_at`
- **WHEN** a client resubmits the same article with the same `Idempotency-Key`
- **THEN** the endpoint returns HTTP 500 with the timeout explanation and the stored job is `failed`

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

### Requirement: Production AI extraction runs on dedicated production resources

CloudFormation SHALL provision the production Go Lambda function, its execution role, and its log group from the AI parser template with the production parameter file, in a stack separate from the production photo storage, photo resources, and API Gateway stacks, with resource names derived from that stack's name. The production AI parser stack SHALL import `prod-JobServiceFunctionArn` from the production photo resources stack, so that the Go function reads and writes jobs only through the production job service, and SHALL NOT reference the photo bucket. The production API Gateway stack SHALL add the `POST /api/photos/agent` route, its integration with the Go function exported by the production AI parser stack, and the invoke permission. Neither API Gateway stack SHALL define an `OPTIONS` route. The Go function SHALL receive the Anthropic credential only as the ARN of a production Secrets Manager secret in `ANTHROPIC_SECRET_ARN`, its role SHALL allow `secretsmanager:GetSecretValue` only on that secret, and the function configuration SHALL NOT contain the API key. The production stage SHALL throttle `POST /api/photos/agent` to 2 requests per second with a burst of 5 and SHALL keep the existing throttling of every other route. Setting the reserved concurrency of the production Go function to 0 SHALL stop AI extraction without affecting the Python routes.

#### Scenario: Package an AI job in production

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

- **GIVEN** the production AI route is deployed
- **WHEN** an operator sets the reserved concurrency of the production Go function to 0 and a client submits an article to the AI endpoint
- **THEN** the submission fails without a model request, and a submission to `POST /api/photos` still succeeds

### Requirement: Test extraction infrastructure can be provisioned independently

CloudFormation SHALL provision a shared private S3 bucket from the photo storage template, the Python test Lambda function and its execution role from the shared photo resources template, and the Go test Lambda function and its distinct execution role from the AI parser template, all with `Environment` set to `test`. The test API Gateway SHALL be its own stack and SHALL route `/api/photos/agent` to the Go function exported by the test AI parser stack. The stacks SHALL take both test container images as inputs, configure the Python function to use the test bucket by importing its name from the test photo storage stack and the Go function to reach jobs through the test job service by importing `test-JobServiceFunctionArn`, and output the two function ARNs and the bucket name. An operator SHALL be able to update the test stacks either locally or through the manually triggered test deployment workflow. The roles SHALL limit asynchronous invocation to their respective function; the Python role SHALL limit data access to the test bucket, and the Go role SHALL allow no S3 action and SHALL allow `lambda:InvokeFunction` only on its own function and the test job service function. The test web origin SHALL be able to retrieve a ZIP using its signed S3 URL. The Go function SHALL receive the Anthropic credential only as the ARN of a Secrets Manager secret in `ANTHROPIC_SECRET_ARN`, SHALL read the `ANTHROPIC_API_KEY` field of that secret during initialization and, after a transient read failure, SHALL retry the read on a later invocation no more than once per cooldown period. A read rejected because the secret does not exist, access is denied, or the request is invalid SHALL be a permanent configuration error that is not retried, and its role SHALL allow `secretsmanager:GetSecretValue` only on that secret. The function configuration SHALL NOT contain the API key. The model written in the AI parser template SHALL be an identifier that the Go parser accepts.

#### Scenario: Provision test workers and storage from source control

- **GIVEN** test images and test configuration are available
- **WHEN** an operator deploys the photo storage template, the shared photo resources template, the AI parser template, and the API Gateway template with the two test functions, all with `Environment` set to `test`
- **THEN** the two routes invoke the dedicated test functions, each function runs under its own test role, the Python function uses the bucket of the test photo storage stack for task handoff, and the Go function reads and writes jobs through the test job service

#### Scenario: Keep the API key out of the function configuration

- **GIVEN** the test infrastructure is deployed with a test secret ARN
- **WHEN** an operator reads the Go function configuration
- **THEN** its environment contains the secret ARN and no API key value

#### Scenario: Rotate the API key without redeploying

- **GIVEN** the Go function reads its key from the test secret
- **WHEN** an operator stores a new key value in the same secret and a new execution environment starts
- **THEN** the new execution environment uses the new key without a stack update

## ADDED Requirements

### Requirement: The Go backend reaches jobs only through the job service

The Go backend SHALL call the job service of its environment, named by `JOB_SERVICE_FUNCTION_NAME`, synchronously for `create`, `confirm_dispatch`, `reject_dispatch`, and `claim` and asynchronously for `complete` and `fail`, and SHALL NOT read or write any S3 object. The AI parser template SHALL set `JOB_SERVICE_FUNCTION_NAME` to the import of `<environment>-JobServiceFunctionArn`, SHALL allow the Go role `lambda:InvokeFunction` on that ARN, and SHALL give the Go role no S3 action and the Go function no `S3_BUCKET_NAME`. The submission endpoint SHALL answer from the job service's result: `next: "dispatch"` dispatches the background event, `next: "accepted"` returns HTTP 202 with the job ID, `next: "failed"` returns HTTP 500 with the job's stored error, `conflict` with `field: "parser"` returns HTTP 409 with `這次送出與先前的請求衝突，請重新送出一次。`, and `conflict` with `field: "blog_url"` returns HTTP 409 with `這次送出與先前另一篇文章的請求衝突，請重新送出一次。`; after a confirmed dispatch it SHALL call `confirm_dispatch` and after a definitely rejected dispatch `reject_dispatch`, and SHALL answer from their `next` the same way. Every other code, a throttled or failed invocation, a timeout, and a response that is not the documented shape SHALL return the retryable HTTP 503. The submission SHALL finish within 25 seconds, and each synchronous call SHALL wait at most 15 seconds. The worker SHALL check the parser before claiming, SHALL claim the job with a new random lowercase UUID claim token and the Lambda request ID, SHALL repeat once with the same token a claim whose invocation fails for any reason other than throttling (a timeout, a connection error, a function error, or a response that is not the documented shape), SHALL end without an error on `already_claimed`, `not_processing`, `not_found`, or `expired`, SHALL return an error on any other failed claim so that Lambda redelivers the event, and SHALL send `fail` with `timed_out: true` when its extraction deadline passes, `fail` with the failure explanation when extraction fails, and `complete` otherwise. A `complete` request larger than 256 KiB SHALL be replaced by `fail` with `解析出來的照片資料太多，無法保存，請改用照片較少的文章。`. The Go tests SHALL check every example of these six operations in `contracts/job/operations.json`: the client SHALL build the example's `request` from its inputs, and every example's `response` SHALL map to an outcome that the Go tests list for that example's name.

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
