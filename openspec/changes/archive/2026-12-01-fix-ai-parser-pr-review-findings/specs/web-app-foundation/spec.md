## MODIFIED Requirements

### Requirement: API client with timeout, retry, and dual-layer JSON parsing

The API client at `lib/api/client.ts` SHALL wrap `fetch()` with: a 30-second timeout via `AbortController` and dual-layer JSON parsing for API Gateway Lambda proxy responses where the `body` field is a JSON string. A request that carries an `Idempotency-Key`, or that is marked read-only such as a job or package status query, SHALL be retried automatically on HTTP 502, HTTP 503, HTTP 504, a network error, or a timeout (max 3 attempts, exponential backoff 1s/2s/4s), reusing the same headers. Any other request SHALL be sent once when it receives HTTP 502, HTTP 503, or HTTP 504. An HTTP 500 response SHALL be returned to the caller only when its body carries a job `status`; otherwise the client SHALL throw. Every error the client throws SHALL be an `ApiError` that records the failure type (network, timeout, server unavailable, server error, or other), the HTTP status when present, and the server's `error` string when present. The `ApiError` message SHALL be for debugging only and SHALL NOT be displayed to users. Only an error thrown by the `fetch()` call itself SHALL be classified as a network failure; an error raised while reading or parsing a received response SHALL propagate unchanged and SHALL NOT be retried as a network failure.

#### Scenario: Successful API call with dual-layer JSON

- **WHEN** the API returns `{ "statusCode": 200, "body": "{\"job_id\": \"abc\"}" }`
- **THEN** the client parses the outer JSON, detects the string `body` field, and returns `{ "job_id": "abc" }`

#### Scenario: Request timeout after 30 seconds

- **WHEN** the API does not respond within 30 seconds
- **THEN** the client aborts the request and throws a timeout error

#### Scenario: Retry on 503 with exponential backoff

- **GIVEN** a read-only request or a request that carries an `Idempotency-Key`
- **WHEN** the API returns HTTP 503 on the first two attempts and HTTP 200 on the third
- **THEN** the client retries after 1s and 2s delays, then returns the successful response

#### Scenario: Exhaust retries on persistent 502

- **GIVEN** a read-only request or a request that carries an `Idempotency-Key`
- **WHEN** the API returns HTTP 502 on all 3 attempts
- **THEN** the client throws an error after the third failed attempt

#### Scenario: Send an unkeyed submission once on 504

- **GIVEN** a request that carries no `Idempotency-Key` and is not marked read-only
- **WHEN** the API returns HTTP 504, HTTP 503, or HTTP 502
- **THEN** the client sends the request once and throws an `ApiError` with failure type server unavailable and the received HTTP status

#### Scenario: Keep polling through a brief network error

- **GIVEN** the Web client is polling a job status
- **WHEN** one status request fails with a network error and its retry succeeds
- **THEN** polling continues without showing an error and the job result is used when it completes

#### Scenario: Record the failure type of a thrown error

- **WHEN** the API returns HTTP 404 with a non-JSON body
- **THEN** the client throws an `ApiError` with failure type other, HTTP status 404, and no server `error` string

#### Scenario: Keep response processing errors out of the network category

- **GIVEN** a read-only request whose response body cannot be processed and raises a `TypeError`
- **WHEN** the client handles the response
- **THEN** the client sends the request once and rethrows that error instead of an `ApiError` with failure type network
