## RENAMED Requirements

- FROM: `### Requirement: Test web users can choose AI photo extraction`
- TO: `### Requirement: Web users can choose AI photo extraction`

## MODIFIED Requirements

### Requirement: Test web users can choose AI photo extraction

The blog input form SHALL provide a LeoKit Toggle below the URL input in every deployment built with `VITE_ENABLE_AI_PHOTO_PARSER=true`, which includes the production deployment. Its Traditional Chinese visible and accessible label SHALL be `使用 AI 解析`, with equivalent provider-neutral labels in the other supported locales. The switch SHALL be operable by keyboard and initially off. At submission the form SHALL capture the current choice. Off SHALL submit to `POST /api/photos` with `action: "download"`. On SHALL submit to `POST /api/photos/agent` with a new UUID in `Idempotency-Key` for each explicit submission. Any retry of that submission, including a retry after a network error or a request timeout, SHALL reuse the same key. In either mode the form SHALL use the returned `job_id` for existing Python status and packaging interactions. When a request fails with a JSON body that has a string `error` field, the form SHALL display that string instead of the raw response text. An HTTP 500 response whose body carries a job `status` SHALL keep being handled as a job state, and any other HTTP 500 response SHALL be shown as an error without starting or continuing status polling. Because the switch is initially off, a production submission made without turning it on SHALL use the existing Python extraction route.

#### Scenario: Change the extraction route for the next submission

- **GIVEN** a user has opened the blog input form in a deployment that shows the AI switch
- **WHEN** the user submits a valid URL with the default switch state, then enables the switch and submits the URL again
- **THEN** the first request uses the Python extraction route, the second uses the Go extraction route, and each request is polled using its own job ID

#### Scenario: Reuse the request key during an HTTP retry

- **GIVEN** a user submits an article using AI and the first request returns HTTP 504
- **WHEN** the Web client retries the request and the user later intentionally submits the same article again
- **THEN** the retry sends the same `Idempotency-Key` and the later submission sends a new key

#### Scenario: Use the switch by keyboard

- **GIVEN** the form with the AI switch is displayed in Traditional Chinese
- **WHEN** the user focuses the enabled switch and presses Space
- **THEN** the control is announced as `使用 AI 解析` with a switch role and its checked state changes

#### Scenario: Display the server's error message

- **GIVEN** a user submits an article with the AI switch enabled
- **WHEN** the endpoint responds with a non-retryable error whose JSON body has an `error` string
- **THEN** the form displays that string and does not display the raw JSON text

##### Example: Show a rejected article URL message

- **GIVEN** the AI endpoint responds with HTTP 400 and body `{"error":"請貼上單篇 Naver 部落格文章的網址。"}`
- **WHEN** the form shows the submission error
- **THEN** the displayed message is `請貼上單篇 Naver 部落格文章的網址。`

#### Scenario: Retry an AI submission after a network error

- **GIVEN** a user submits an article using AI
- **WHEN** the first request fails with a network error or times out and the Web client retries
- **THEN** the retry sends the same `Idempotency-Key`

#### Scenario: Show an error for a server crash

- **GIVEN** a user submits an article
- **WHEN** the endpoint responds with HTTP 500 and body `{"message":"Internal Server Error"}`
- **THEN** the form displays a server error and does not poll a job status

#### Scenario: Use production photo extraction

- **WHEN** a user opens the form in production and submits a valid article URL without turning on the AI switch
- **THEN** the form displays the AI switch in its off state and submits the article to the existing Python extraction route

##### Example: Production submission uses the Python route

- **GIVEN** the production Web build is open and the AI switch is left off
- **WHEN** the user submits `https://blog.naver.com/user/12345`
- **THEN** the form sends `POST /api/photos` with `action: "download"` and `blog_url: "https://blog.naver.com/user/12345"`, and the AI switch is displayed unchecked

#### Scenario: Use AI extraction in production

- **GIVEN** the production Web build is open
- **WHEN** the user turns on the AI switch and submits a valid article URL
- **THEN** the form sends `POST /api/photos/agent` to the production API with a new `Idempotency-Key` and polls the returned job ID through the existing Python status route
