## MODIFIED Requirements

### Requirement: Fetch photos with three-phase progress

The BlogInputForm SHALL call `submitJob(blogUrl)` to initiate photo extraction and then poll `checkJobStatus(jobId)` every 3 seconds (max 200 attempts). The UI SHALL display three progress phases: submitting, processing, and completed. On success, the HomePage effect SHALL first call `navigate()` to `/gallery/:blogId` with `fetchResult` and `jobId` as router state, then call `reset()` to clear the blog input store. The store reset MUST NOT occur before navigation is queued. Photo filenames extracted from image URLs SHALL be decoded via `decodeURIComponent()` before storage in the `PhotoEntity.filename` field. When a request fails with a string `error` from the server, the form SHALL display that string. When a request fails without such a string, the form SHALL display the message of the current locale for the failure type: `errorNetworkError` for a network error, `errorTimeout` for a request timeout, `errorServerUnavailable` for HTTP 502, 503, or 504 after any retries allowed for the request, `errorServerError` for HTTP 500, and `errorGeneric` for any other failure. The form SHALL NOT display browser error text, HTTP status text, raw response text, or fixed Traditional Chinese text produced by the Web client. When a polled job status is `failed`, the form SHALL display the job's `result.errors`; when they are empty and the response carries a non-empty string `error`, the form SHALL display that string.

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
| HTTP 503 with no `error` string, after any retries allowed for the request | `errorServerUnavailable` in the current locale |
| HTTP 500 without job status or `error` string | `errorServerError` in the current locale |
| HTTP 404 with non-JSON body | `errorGeneric` in the current locale |
| HTTP 400 with `{"error":"請貼上單篇 Naver 部落格文章的網址。"}` | `請貼上單篇 Naver 部落格文章的網址。` |

#### Scenario: Show the top-level error of a failed job

- **GIVEN** a submitted job
- **WHEN** a status poll returns `{ "status": "failed", "error": "任務失敗" }` without `result.errors`
- **THEN** the form displays `任務失敗`
