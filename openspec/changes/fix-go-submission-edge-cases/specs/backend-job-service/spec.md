## MODIFIED Requirements

### Requirement: The job service accepts regular job submissions

When the job service receives an HTTP API event whose `routeKey` is `POST /api/photos`, it SHALL handle a regular job submission with the request rules, messages, and response codes of the Go backend's `POST /api/photos/agent`, except where this requirement says otherwise. It SHALL check the request in this order and answer the first failure with HTTP 400 and the listed `error` followed by `（錯誤代碼：<value>）` for the code that the `photo-jobs` requirement "Photo job submissions name the reason for a rejected request with an error code" assigns to that failure, without calling any job service operation and without invoking any Lambda function:

1. The body SHALL NOT be marked `isBase64Encoded` (2003), SHALL be present and non-empty (2001), SHALL be encodable in UTF-8 (2017), SHALL be at most 16384 bytes in UTF-8 (2002), SHALL pass `request_body.inspect_request_body` with repeated member names rejected and numbers read as exact decimals (2011, 2012, 2017, 2013, or 2014 by the reason it reports), so that a member name repeated within any JSON object fails whether or not the repeated values are equal, SHALL have no member other than `blog_url` (2015), and its `blog_url`, when present, SHALL be a string or `null` (2016). A failure returns `這次送出的內容無法處理，請重新整理頁面後再試一次。`.
2. `blog_url` SHALL pass `blog_url.normalize_blog_url`. A missing or `null` value (2021) and a failing value (2022) return `請貼上單篇 Naver 部落格文章的網址。`.
3. Exactly one header whose name equals `Idempotency-Key` without regard to letter case SHALL be present, and its value with surrounding whitespace removed SHALL be a UUID in the 8-4-4-4-12 form, in either letter case, whose version digit is `1` to `8` and whose variant digit is `8`, `9`, `a`, or `b` in either letter case. A failure returns `這次送出的內容無法處理，請重新整理頁面後再試一次。`, with 2031 when the number of such headers is not one and 2032 otherwise. The lower-case form of that UUID is the `job_id`.

The job service SHALL then read its `EXTRACTION_FUNCTION_NAME` environment variable; a missing or empty value SHALL end the invocation as a function error before any job service operation. It SHALL call `create` through the same internal request handling that other callers use, with `{"op": "create", "job_id": <job_id>, "blog_url": <the normalized URL>, "parser": "regular"}`, and SHALL answer by the result:

- `next: "dispatch"`: dispatch the extraction worker and answer by the dispatch outcome.
- `next: "accepted"`: HTTP 202 with `{"job_id": <job_id>, "status": "processing"}`, without dispatching.
- `next: "failed"`: HTTP 500 with `{"error": <message>}`, where the message is the first non-blank string in the job's `result.errors`, otherwise the job's `result.error` when it is a non-blank string, otherwise `照片擷取失敗，請稍後再重新提交。`.
- `conflict` with `field: "parser"`: HTTP 409 with `{"error": "這次送出與先前的請求衝突，請重新送出一次。"}`.
- `conflict` with `field: "blog_url"`: HTTP 409 with `{"error": "這次送出與先前另一篇文章的請求衝突，請重新送出一次。"}`.
- any other error code: HTTP 503 with `{"error": "服務暫時忙碌，請稍後再試一次。"}`.

To dispatch, the job service SHALL invoke the function named by `EXTRACTION_FUNCTION_NAME` exactly once, with `InvocationType: "Event"`, with the AWS SDK's own retries turned off, and with the payload `{"_async_worker": true, "_worker_type": "photos", "job_id": <job_id>}`; the worker reads the article URL from the job it claims. The outcome SHALL be classified as follows: an answer with HTTP status 202 is confirmed; an AWS error whose HTTP status is 400, 403, 404, or 413 is definitely rejected; every other outcome, including a timeout, a connection error, throttling (HTTP 429), a function update conflict (HTTP 409), a service error, an answer with a status other than 202, and any exception that the invocation itself raises, is unknown. A confirmed dispatch SHALL be answered with HTTP 202, `job_id`, and `status: "processing"`, and the job service SHALL NOT call `confirm_dispatch`: a regular job counts as accepted only when a worker claims it, and `claim` turns a repeated dispatch into `already_claimed`. When `create` answered with `created: true`, a definitely rejected dispatch SHALL be followed by `reject_dispatch` for the job and answered by its `next` in the way `create`'s `accepted` and `failed` are answered, or with HTTP 503 when it returns an error. When `create` answered with `created: false`, an earlier request with the same key already reached `next: "dispatch"` and that earlier dispatch can already be queued, so a definitely rejected dispatch proves nothing about it: the job service SHALL answer it like an unknown outcome, with HTTP 503 and `{"error": "服務暫時忙碌，請稍後再試一次。"}`, SHALL NOT call `reject_dispatch` or any other job service operation for it, and SHALL leave the job `processing`. An unknown outcome SHALL be answered with HTTP 503 and SHALL leave the job `processing`, so that the same `Idempotency-Key` sent again dispatches the job again.

Each HTTP 400 and 409 response, and each HTTP 503 response other than the ones for an unknown dispatch outcome and for a definitely rejected dispatch of a repeated submission, SHALL be accompanied by exactly one `submit_rejected` line printed with `helper.log_event`, whatever the value of `DEBUG_MODE`, with `http_status`, the listed `reason`, `error_code` and `error_meaning` for an HTTP 400 from the request checks, `job_id` once the request has passed the checks, and `job_service_operation` and `job_service_outcome` when the reason is `job_service_rule_error`. Each dispatch that is not confirmed SHALL be accompanied by exactly one `dispatch_failure` line with `job_id`, `failure_kind` (`rejected` or `outcome_unknown`), `error_type`, and, when the AWS error has them, `error_code` and `error_http_status`; a definitely rejected dispatch of a repeated submission SHALL carry `failure_kind: "rejected"`. The job service SHALL print that line as soon as the dispatch fails, before it calls `reject_dispatch` or answers, so that the line is printed even when `reject_dispatch` then ends the invocation as a function error. The event names, field names, and reason values SHALL be the ones the Go backend uses for the same situation, and no line SHALL contain the submitted URL, a function name or ARN, or an account ID. Every response of this route SHALL carry the headers that `response_builder.build_response` adds to every API response and SHALL NOT carry `Cache-Control`. The route SHALL read and write S3 objects only through `create` and `reject_dispatch`. Any other error outside the dispatch, such as an S3 error, SHALL end the invocation as a function error.

#### Scenario: Accept a new regular submission

- **GIVEN** no job `00000000-0000-4000-8000-000000000011` exists and `EXTRACTION_FUNCTION_NAME` names the photo function
- **WHEN** the job service receives `POST /api/photos` with the body `{"blog_url": "https://m.blog.naver.com/fixture-user/225000000011"}` and the header `Idempotency-Key: 00000000-0000-4000-8000-000000000011`, and the dispatch is answered with HTTP 202
- **THEN** the response is HTTP 202 with `{"job_id": "00000000-0000-4000-8000-000000000011", "status": "processing"}`, the stored job has `parser: "regular"`, `blog_url` `https://blog.naver.com/fixture-user/225000000011`, and `dispatch_confirmed_at` `null`, and the photo function was invoked once with `InvocationType: "Event"` and `{"_async_worker": true, "_worker_type": "photos", "job_id": "00000000-0000-4000-8000-000000000011"}`

#### Scenario: Reject a request that fails the checks

- **GIVEN** no stored jobs
- **WHEN** the job service receives `POST /api/photos` with a listed body and header
- **THEN** the response is HTTP 400 with the listed `error`, no S3 object is read or written, no Lambda function is invoked, and one `submit_rejected` line with `reason: "invalid_request"` and the `error_code` and `error_meaning` of the code at the end of that `error` is printed

##### Example: Rejected submission requests

The valid key is `00000000-0000-4000-8000-000000000011`; the article URL is `https://blog.naver.com/fixture-user/225000000011`.

| Body | `Idempotency-Key` header | `error` |
| --- | --- | --- |
| `{"action": "download", "blog_url": <article URL>}` (a page older than Web 1.9.0) | none | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2015）` |
| `{"action": "status", "job_id": "00000000-0000-4000-8000-000000000011"}` | none | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2015）` |
| no body | the valid key | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2001）` |
| `{"blog_url": 123}` | the valid key | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2016）` |
| `{"blog_url": <article URL>, "blog_url": "https://blog.naver.com/fixture-user/225000000099"}` | the valid key | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2014）` |
| `{"blog_url": <article URL>, "blog_url": <article URL>}` | the valid key | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2014）` |
| `{"blog_url": <article URL>}` marked `isBase64Encoded` | the valid key | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2003）` |
| `{"blog_url": <article URL>, "note": "` followed by 16400 `a` characters and `"}` | the valid key | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2002）` |
| `{}` | the valid key | `請貼上單篇 Naver 部落格文章的網址。（錯誤代碼：2021）` |
| `{"blog_url": null}` | the valid key | `請貼上單篇 Naver 部落格文章的網址。（錯誤代碼：2021）` |
| `{"blog_url": "https://blog.naver.com/fixture-user"}` | none | `請貼上單篇 Naver 部落格文章的網址。（錯誤代碼：2022）` |
| `{"blog_url": <article URL>}` | none | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2031）` |
| `{"blog_url": <article URL>}` | `not-a-uuid` | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2032）` |
| `{"blog_url": <article URL>}` | `00000000-0000-0000-8000-000000000011` (version `0`) | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2032）` |
| `{"blog_url": <article URL>}` | both `Idempotency-Key` and `idempotency-key` | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2031）` |

#### Scenario: Answer a repeated submission from the stored job

- **GIVEN** the stored job `00000000-0000-4000-8000-000000000011` listed below with `created_at` `1900000000` and `expires_at` `1900000480`
- **WHEN** the job service receives `POST /api/photos` with that key and the listed `blog_url` at time `1900000100`, and any dispatch is answered with HTTP 202
- **THEN** the response is the listed one, and the photo function is invoked as many times as listed

##### Example: Repeated submissions

| Stored job | Submitted `blog_url` | Response | Dispatches |
| --- | --- | --- | --- |
| regular, `processing`, `worker_claimed_at` `null` | `https://blog.naver.com/fixture-user/225000000011` | HTTP 202 with `job_id` and `status: "processing"` | 1 |
| regular, `processing`, claimed by a worker | `https://blog.naver.com/fixture-user/225000000011` | HTTP 202 with `job_id` and `status: "processing"` | 0 |
| regular, `completed` | `https://blog.naver.com/fixture-user/225000000011` | HTTP 202 with `job_id` and `status: "processing"` | 0 |
| regular, `failed` with `result.errors` `["找不到文章中的照片"]` | `https://blog.naver.com/fixture-user/225000000011` | HTTP 500 with `{"error": "找不到文章中的照片"}` | 0 |
| regular, `failed` with `result` `{"error": "瀏覽器啟動失敗"}` | `https://blog.naver.com/fixture-user/225000000011` | HTTP 500 with `{"error": "瀏覽器啟動失敗"}` | 0 |
| regular, `processing` | `https://blog.naver.com/fixture-user/225000000099` | HTTP 409 with `{"error": "這次送出與先前另一篇文章的請求衝突，請重新送出一次。"}` | 0 |
| AI, `processing` | `https://blog.naver.com/fixture-user/225000000011` | HTTP 409 with `{"error": "這次送出與先前的請求衝突，請重新送出一次。"}` | 0 |

#### Scenario: Answer by the dispatch outcome

- **GIVEN** no job `00000000-0000-4000-8000-000000000011` exists
- **WHEN** the job service receives a valid submission with that key and the dispatch ends as listed
- **THEN** the response, the stored job, and the log lines are as listed

##### Example: Dispatch outcomes

| Dispatch | Response | Stored job | Log lines |
| --- | --- | --- | --- |
| answered with HTTP 202 | HTTP 202 | `processing`, `dispatch_confirmed_at` `null` | none |
| AWS error `AccessDeniedException` with HTTP 403 | HTTP 500 with `{"error": "服務暫時無法開始處理這篇文章，請稍後再重新提交。"}` | `failed` with the `reject_dispatch` result | one `dispatch_failure` with `failure_kind: "rejected"` |
| AWS error `TooManyRequestsException` with HTTP 429 | HTTP 503 with `{"error": "服務暫時忙碌，請稍後再試一次。"}` | `processing` | one `dispatch_failure` with `failure_kind: "outcome_unknown"` |
| AWS error `ResourceConflictException` with HTTP 409 | HTTP 503 with `{"error": "服務暫時忙碌，請稍後再試一次。"}` | `processing` | one `dispatch_failure` with `failure_kind: "outcome_unknown"` |
| read timeout | HTTP 503 with `{"error": "服務暫時忙碌，請稍後再試一次。"}` | `processing` | one `dispatch_failure` with `failure_kind: "outcome_unknown"` |

#### Scenario: Keep a repeated submission processing when its dispatch is definitely rejected

- **GIVEN** a stored regular job `00000000-0000-4000-8000-000000000011` that is `processing`, has `worker_claimed_at` `null`, has `blog_url` `https://blog.naver.com/fixture-user/225000000011`, and has `created_at` `1900000000` and `expires_at` `1900000480`
- **WHEN** the job service receives `POST /api/photos` with that key and that `blog_url` at time `1900000100`, and the dispatch ends with the listed AWS error
- **THEN** the response is HTTP 503 with `{"error": "服務暫時忙碌，請稍後再試一次。"}`, the stored job is unchanged and still `processing`, `reject_dispatch` is not called and no S3 object is written, standard output holds exactly one `dispatch_failure` line with `job_id` `00000000-0000-4000-8000-000000000011`, `failure_kind: "rejected"`, and the listed `error_code` and `error_http_status`, and no `submit_rejected` line is printed

##### Example: Definite rejections of a repeated dispatch

| AWS error | `error_code` | `error_http_status` |
| --- | --- | --- |
| `InvalidRequestContentException` with HTTP 400 | `InvalidRequestContentException` | `400` |
| `AccessDeniedException` with HTTP 403 | `AccessDeniedException` | `403` |
| `ResourceNotFoundException` with HTTP 404 | `ResourceNotFoundException` | `404` |
| `RequestTooLargeException` with HTTP 413 | `RequestTooLargeException` | `413` |

#### Scenario: Log a rejected dispatch before reject_dispatch fails

- **GIVEN** no job `00000000-0000-4000-8000-000000000011` exists, and every S3 read or write made after `create` has stored that job fails with `AccessDenied`
- **WHEN** the job service receives a valid submission with that key, and the dispatch ends with the AWS error `AccessDeniedException` with HTTP 403, so that the job service calls `reject_dispatch` and `reject_dispatch` raises the S3 error
- **THEN** the invocation ends as a function error, and standard output holds exactly one `dispatch_failure` line with `job_id` `00000000-0000-4000-8000-000000000011`, `failure_kind: "rejected"`, `error_code: "AccessDeniedException"`, and `error_http_status: 403`, printed before the error ends the invocation

#### Scenario: Log the reason of a rejected submission

- **WHEN** the job service answers a submission with a listed response
- **THEN** it prints exactly one `submit_rejected` line with the listed `reason`

##### Example: Rejection reasons

| Response | `reason` |
| --- | --- |
| HTTP 400 from the request checks | `invalid_request`, with `error_code` and `error_meaning` of the code at the end of the `error` |
| HTTP 409 for `conflict` with `field: "parser"` | `key_bound_to_other_job` |
| HTTP 409 for `conflict` with `field: "blog_url"` | `key_used_for_other_article` |
| HTTP 503 for `create` returning `unavailable` | `job_service_rule_error`, with `job_service_operation: "create"` and `job_service_outcome: "unavailable"` |

#### Scenario: Stop before creating a job when the worker is not configured

- **GIVEN** `EXTRACTION_FUNCTION_NAME` is not set
- **WHEN** the job service receives a valid submission
- **THEN** the invocation ends as a function error, no job is created, and no Lambda function is invoked
