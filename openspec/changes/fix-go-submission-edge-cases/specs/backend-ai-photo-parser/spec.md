## MODIFIED Requirements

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
