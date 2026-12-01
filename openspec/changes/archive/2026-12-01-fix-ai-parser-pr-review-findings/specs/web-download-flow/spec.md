## MODIFIED Requirements

### Requirement: Poll packaging status until completion

The download flow SHALL poll `package_status` every 3 seconds after submitting a package request. Polling SHALL continue until the status is "completed" or "failed", or until a maximum of 200 attempts. When packaging fails with a string `error` from the server, either in a package request response or in a failed package status, the dialog SHALL display that string. Otherwise the dialog SHALL display the message of the current locale: `packagingFailed` for a failed status without `error`, `packagingTimeout` after 200 attempts, `errorNetworkError` for a network error, `errorTimeout` for a request timeout, `errorServerUnavailable` for HTTP 502, 503, or 504 after any retries allowed for the request, `errorServerError` for HTTP 500, and `packagingFailed` for any other failure. The dialog SHALL NOT display browser error text, HTTP status text, raw response text, or fixed Traditional Chinese text produced by the Web client. When the download state is reset while a package request or a status poll is still waiting for a response, the later response SHALL NOT change the download state or navigate the browser.

#### Scenario: Packaging completes successfully

- **WHEN** the packaging status changes from "processing" to "completed"
- **THEN** polling stops and the download URL is obtained

#### Scenario: Packaging fails

- **WHEN** the packaging status changes to "failed"
- **THEN** polling stops and an error message is displayed to the user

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
