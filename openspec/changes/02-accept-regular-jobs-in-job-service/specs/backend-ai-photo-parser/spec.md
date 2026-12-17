## MODIFIED Requirements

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
