## MODIFIED Requirements

### Requirement: API client unit tests with MSW

Unit tests SHALL cover `client.ts` (timeout, retry, dual-layer JSON parsing) and `photos.ts` (submitJob, checkJobStatus, requestPackage, checkPackageStatus) using MSW to mock HTTP responses.

#### Scenario: API client retry test

- **GIVEN** a read-only request or a request that carries an `Idempotency-Key`
- **WHEN** MSW returns HTTP 503 twice then HTTP 200
- **THEN** the test verifies the client retries and returns the successful response

#### Scenario: Dual-layer JSON parsing test

- **WHEN** MSW returns `{ "statusCode": 200, "body": "{\"job_id\": \"abc\"}" }`
- **THEN** the test verifies the client returns `{ "job_id": "abc" }`
