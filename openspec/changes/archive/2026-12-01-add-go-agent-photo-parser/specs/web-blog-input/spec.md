## ADDED Requirements

### Requirement: Test web users can choose AI photo extraction

The blog input form SHALL provide a LeoKit Toggle below the URL input in the enabled test deployment. Its Traditional Chinese visible and accessible label SHALL be `使用 AI 解析`, with equivalent provider-neutral labels in the other supported locales. The switch SHALL be operable by keyboard and initially off. At submission the form SHALL capture the current choice. Off SHALL submit to `POST /api/photos` with `action: "download"`. On SHALL submit to `POST /api/photos/agent` with a new UUID in `Idempotency-Key` for each explicit submission. Any retry of that submission, including a retry after a network error or a request timeout, SHALL reuse the same key. In either mode the form SHALL use the returned `job_id` for existing Python status and packaging interactions. When a request fails with a JSON body that has a string `error` field, the form SHALL display that string instead of the raw response text. An HTTP 500 response whose body carries a job `status` SHALL keep being handled as a job state, and any other HTTP 500 response SHALL be shown as an error without starting or continuing status polling. The production deployment SHALL omit the switch and SHALL submit through the existing Python extraction route.

#### Scenario: Change the extraction route for the next submission

- **GIVEN** a tester has opened the blog input form in the enabled test deployment
- **WHEN** the tester submits a valid URL with the default switch state, then enables the switch and submits the URL again
- **THEN** the first request uses the Python extraction route, the second uses the Go extraction route, and each request is polled using its own job ID

#### Scenario: Reuse the request key during an HTTP retry

- **GIVEN** a tester submits an article using AI and the first request returns HTTP 504
- **WHEN** the Web client retries the request and the tester later intentionally submits the same article again
- **THEN** the retry sends the same `Idempotency-Key` and the later submission sends a new key

#### Scenario: Use the switch by keyboard

- **GIVEN** the test form is displayed in Traditional Chinese
- **WHEN** the tester focuses the enabled switch and presses Space
- **THEN** the control is announced as `使用 AI 解析` with a switch role and its checked state changes

#### Scenario: Display the server's error message

- **GIVEN** a tester submits an article with the AI switch enabled
- **WHEN** the endpoint responds with a non-retryable error whose JSON body has an `error` string
- **THEN** the form displays that string and does not display the raw JSON text

##### Example: Show a rejected article URL message

- **GIVEN** the AI endpoint responds with HTTP 400 and body `{"error":"請貼上單篇 Naver 部落格文章的網址。"}`
- **WHEN** the form shows the submission error
- **THEN** the displayed message is `請貼上單篇 Naver 部落格文章的網址。`

#### Scenario: Retry an AI submission after a network error

- **GIVEN** a tester submits an article using AI
- **WHEN** the first request fails with a network error or times out and the Web client retries
- **THEN** the retry sends the same `Idempotency-Key`

#### Scenario: Show an error for a server crash

- **GIVEN** a tester submits an article
- **WHEN** the endpoint responds with HTTP 500 and body `{"message":"Internal Server Error"}`
- **THEN** the form displays a server error and does not poll a job status

#### Scenario: Use production photo extraction

- **WHEN** a user opens the form and submits a valid article URL in production
- **THEN** the form displays no AI switch and submits the article to the existing Python extraction route

##### Example: Production submission uses the Python route

- **GIVEN** the production Web build is open
- **WHEN** the user submits `https://blog.naver.com/user/12345`
- **THEN** the form sends `POST /api/photos` with `action: "download"` and `blog_url: "https://blog.naver.com/user/12345"` and displays no AI switch

## MODIFIED Requirements

### Requirement: Accessible URL input field

In every deployment the BlogInputForm SHALL use a LeoKit TextField for the URL input, a LeoKit Button for the paste button, and a submit-type LeoKit Button for the fetch button, and these controls SHALL follow the resolved light or dark theme. The buttons SHALL keep their existing localized labels, both buttons SHALL be disabled while a request is in progress, and the fetch button SHALL show the localized fetching label during that time. Synchronizing the URL field, the buttons, and the AI switch SHALL preserve input focus and reflect the current locale and enabled state. LeoKit styles SHALL be confined to these controls. The BlogInputForm URL input SHALL be associated with a visually hidden `<label>` whose text comes from the localized key `blogInputUrlLabel`. The placeholder SHALL remain a format hint only. The input SHALL set `name="blogUrl"`, `required`, `autocapitalize="none"`, `autocorrect="off"`, `spellcheck="false"`, and `enterkeyhint="go"`, and its computed font size SHALL be at least 16px so that iOS Safari does not zoom the page when the input gains focus. The form SHALL set `noValidate` so that validation errors are always reported by the app's localized messages instead of the browser's native validation bubble. When an error message is shown, it SHALL be rendered with `role="alert"` and referenced by the input's `aria-describedby`. For the empty-URL and invalid-URL errors the input SHALL also set `aria-invalid="true"`. The paste button SHALL NOT carry an `aria-label` that duplicates its visible text.

#### Scenario: Input has a programmatic label

- **WHEN** the home page renders the blog input form
- **THEN** the URL input's accessible name is the localized `blogInputUrlLabel` text

#### Scenario: App validation replaces the native bubble

- **WHEN** the user submits `blog.naver.com/user/1` without a scheme
- **THEN** no native validation bubble appears, the localized invalid-URL message is shown with `role="alert"`, and the input has `aria-invalid="true"` and `aria-describedby` pointing at that message

##### Example: error type to input state

| Error type | `aria-invalid` on input | Message referenced by `aria-describedby` |
| --- | --- | --- |
| `emptyUrl` | `true` | yes |
| `invalidUrl` | `true` | yes |
| `networkError` | absent | yes |
| no error | absent | no |

#### Scenario: Use LeoKit controls in every deployment

- **GIVEN** the Web app is built without `VITE_ENABLE_AI_PHOTO_PARSER=true`
- **WHEN** the blog input form renders
- **THEN** the URL field is a LeoKit TextField, the paste and fetch buttons are LeoKit Buttons, and no AI switch is displayed

#### Scenario: Show the fetching state on the LeoKit buttons

- **GIVEN** the user has submitted a valid article URL
- **WHEN** the request is in progress
- **THEN** both LeoKit buttons are disabled and the fetch button shows the localized `blogInputFetching` label

#### Scenario: Keep LeoKit styles scoped when LeoKit is linked from source

- **GIVEN** the LeoKit stylesheets resolve to a path outside `node_modules`, as with a linked local checkout
- **WHEN** the Web app is built
- **THEN** every LeoKit rule in the output is scoped to `.leokit-blog-controls`, and a build that loads a LeoKit stylesheet without scoping any of its rules fails

#### Scenario: Preserve paste and drop in the LeoKit URL field

- **GIVEN** the blog input form is displayed
- **WHEN** the user pastes through the form's paste button or drops a valid article URL on the form
- **THEN** the URL field displays the supplied URL and submission uses that value

#### Scenario: Preserve focus while updating the URL field

- **GIVEN** the user has focused the LeoKit URL field
- **WHEN** the user types successive characters and the controlled value updates
- **THEN** the field receives all characters in order and retains focus

#### Scenario: Refresh accessible labels when the locale changes

- **WHEN** the locale changes while the test URL form is mounted
- **THEN** the URL field's accessible name and the AI switch label reflect the current locale

##### Example: Switch the test form from Traditional Chinese to English

- **GIVEN** the test form is mounted in `zh-TW` and the switch is labeled `使用 AI 解析`
- **WHEN** the tester changes the locale to `en`
- **THEN** the URL field uses the English value of `blogInputUrlLabel` and the switch uses its English AI parsing label

### Requirement: Fetch photos with three-phase progress

The BlogInputForm SHALL call `submitJob(blogUrl)` to initiate photo extraction and then poll `checkJobStatus(jobId)` every 3 seconds (max 200 attempts). The UI SHALL display three progress phases: submitting, processing, and completed. On success, the HomePage effect SHALL first call `navigate()` to `/gallery/:blogId` with `fetchResult` and `jobId` as router state, then call `reset()` to clear the blog input store. The store reset MUST NOT occur before navigation is queued. Photo filenames extracted from image URLs SHALL be decoded via `decodeURIComponent()` before storage in the `PhotoEntity.filename` field. When a request fails with a string `error` from the server, the form SHALL display that string. When a request fails without such a string, the form SHALL display the message of the current locale for the failure type: `errorNetworkError` for a network error, `errorTimeout` for a request timeout, `errorServerUnavailable` for HTTP 502, 503, or 504 after retries, `errorServerError` for HTTP 500, and `errorGeneric` for any other failure. The form SHALL NOT display browser error text, HTTP status text, raw response text, or fixed Traditional Chinese text produced by the Web client.

#### Scenario: Successful fetch with navigation

- **WHEN** user submits a valid URL and the job completes with 10 images
- **THEN** the progress indicator shows submitting → processing → completed, then navigates to `/gallery/<blogId>` with `fetchResult` and `jobId` in router state

#### Scenario: Store reset after navigation

- **WHEN** the HomePage effect detects `fetchPhase === "completed"` with a non-null `fetchResult`
- **THEN** `navigate()` is called first, then `reset()` clears `blogUrl`, `fetchPhase`, `fetchResult`, and `jobId`

#### Scenario: Encoded filename decoding

- **WHEN** an image URL path segment contains URL-encoded characters (e.g., `%EC%82%AC%EC%A7%84.jpg`)
- **THEN** the `PhotoEntity.filename` stores the decoded string (e.g., `1_사진.jpg`)

#### Scenario: Fetch timeout after max attempts

- **WHEN** polling reaches 200 attempts without completion
- **THEN** a timeout error is displayed to the user

#### Scenario: Fetch failure from server

- **WHEN** the server returns job status "failed"
- **THEN** an error dialog displays the server error message

#### Scenario: Show a localized network error

- **GIVEN** the locale is `en`
- **WHEN** the submission fails with a network error such as a blocked cross-origin request
- **THEN** the form displays the English value of `errorNetworkError` and does not display `Failed to fetch`

##### Example: Failure type to displayed message

| Failure | Displayed message |
| --- | --- |
| Network error | `errorNetworkError` in the current locale |
| Request timeout | `errorTimeout` in the current locale |
| HTTP 503 after retries, no `error` string | `errorServerUnavailable` in the current locale |
| HTTP 500 without job status or `error` string | `errorServerError` in the current locale |
| HTTP 404 with non-JSON body | `errorGeneric` in the current locale |
| HTTP 400 with `{"error":"請貼上單篇 Naver 部落格文章的網址。"}` | `請貼上單篇 Naver 部落格文章的網址。` |
