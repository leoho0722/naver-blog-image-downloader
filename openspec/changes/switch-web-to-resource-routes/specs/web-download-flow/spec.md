## MODIFIED Requirements

### Requirement: Download triggers backend packaging API

The download flow SHALL send `POST /api/packages` with a JSON body that contains `job_id` and optional `indices`. For "Download All", `indices` SHALL be omitted. For "Download Selected", `indices` SHALL contain the indices of selected photos. For single image download, `indices` SHALL contain a single index. The package request SHALL carry no `Idempotency-Key` and SHALL be sent once even when it fails with a network error, a timeout, or HTTP 502, 503, or 504, because each request can create a new package.

#### Scenario: Trigger download all

- **WHEN** user clicks "Download All as ZIP"
- **THEN** the system sends `POST /api/packages` with body `{ "job_id": "<id>" }`

#### Scenario: Trigger download selected

- **WHEN** user has photos at indices 0, 3, 7 selected and clicks "Download Selected as ZIP"
- **THEN** the system sends `POST /api/packages` with body `{ "job_id": "<id>", "indices": [0, 3, 7] }`

#### Scenario: Send a package request once after a network error

- **WHEN** the `POST /api/packages` request fails with a network error
- **THEN** the system sends no second package request and displays the localized network error

### Requirement: Poll packaging status until completion

The download flow SHALL poll `GET /api/packages/{package_id}` every 3 seconds after submitting a package request. Polling SHALL continue until the status is "completed" or "failed", or until a maximum of 200 attempts. A failed package returned with HTTP 500 and a package `status` SHALL be handled as a failed status. When packaging fails with a string `error` from the server, either in a package request response or in a failed package status, the dialog SHALL display that string. Otherwise the dialog SHALL display the message of the current locale: `packagingFailed` for a failed status without `error`, `packagingTimeout` after 200 attempts, `errorNetworkError` for a network error, `errorTimeout` for a request timeout, `errorServerUnavailable` for HTTP 502, 503, or 504 after any retries allowed for the request, `errorServerError` for HTTP 500, and `packagingFailed` for any other failure. The dialog SHALL NOT display browser error text, HTTP status text, raw response text, or fixed Traditional Chinese text produced by the Web client. When the download state is reset while a package request or a status poll is still waiting for a response, the later response SHALL NOT change the download state or navigate the browser.

#### Scenario: Packaging completes successfully

- **WHEN** the packaging status changes from "processing" to "completed"
- **THEN** polling stops and the download URL is obtained

#### Scenario: Poll the package with a GET request

- **GIVEN** `POST /api/packages` returned HTTP 202 with `package_id` `p1` and status "processing"
- **WHEN** the next status poll is sent
- **THEN** the request is `GET /api/packages/p1` with no request body

#### Scenario: Packaging fails

- **WHEN** the packaging status changes to "failed"
- **THEN** polling stops and an error message is displayed to the user

##### Example: Failed package returned with HTTP 500

- **GIVEN** a package is being polled
- **WHEN** `GET /api/packages/p1` responds with HTTP 500 and body `{"package_id": "p1", "status": "failed", "error": "打包服務忙碌中，請稍後再試。"}`
- **THEN** polling stops and the dialog displays `打包服務忙碌中，請稍後再試。`

#### Scenario: Packaging times out

- **WHEN** polling reaches 200 attempts without completion
- **THEN** a timeout error is displayed to the user

#### Scenario: Show a localized packaging network error

- **GIVEN** the locale is `en`
- **WHEN** the package request fails with a network error
- **THEN** the dialog displays the English value of `errorNetworkError` and does not display `Failed to fetch`

#### Scenario: Localize the packaging timeout

- **GIVEN** the locale is `ja`
- **WHEN** polling reaches 200 attempts without completion
- **THEN** the dialog displays the Japanese value of `packagingTimeout`

#### Scenario: Ignore a superseded packaging run

- **GIVEN** a packaging run is waiting for a status poll response
- **WHEN** the gallery switches to another result and resets the download state before the response arrives
- **THEN** the response leaves the download state reset and the browser is not navigated to that package's ZIP
