## ADDED Requirements

### Requirement: Failed AI jobs explain the failure in plain language

When extraction fails, the Go worker SHALL store a job result whose `result.errors` contains only a fixed Traditional Chinese explanation chosen by the failure category, and SHALL NOT store the text of the underlying error. The failed job result SHALL NOT keep any error or image URL that the parser returned together with the failure. The failure category SHALL be recorded in the structured log without the error text. A failure caused by the extraction deadline SHALL keep the timeout explanation.

#### Scenario: Keep internal error text out of the job result

- **GIVEN** a claimed job whose parser fails with an error whose text contains an internal address
- **WHEN** the worker publishes the job as `failed`
- **THEN** `result.errors` contains only the fixed explanation for that failure category and no part of the error text

#### Scenario: Discard the partial result of a failed parse

- **GIVEN** a claimed job whose parser fails and also returns an error message containing an internal address and one image URL
- **WHEN** the worker publishes the job as `failed`
- **THEN** `result.errors` contains only the fixed explanation for that failure category and the job result has no image URLs

### Requirement: Resubmitting an expired unaccepted job reports the timeout

When a submission reuses the `Idempotency-Key` of a `processing` AI job that has passed `expires_at` and has neither a dispatch confirmation nor a worker claim, the Go endpoint SHALL persist the job as `failed` with the timeout explanation through a conditional write and SHALL return HTTP 500 with that explanation. When the conditional write conflicts, the endpoint SHALL respond according to the job state it reads again.

#### Scenario: Resubmit an expired job that was never accepted

- **GIVEN** a `processing` AI job past `expires_at` without `dispatch_confirmed_at` or `worker_claimed_at`
- **WHEN** a client resubmits the same article with the same `Idempotency-Key`
- **THEN** the endpoint returns HTTP 500 with the timeout explanation and the stored job is `failed`

## MODIFIED Requirements

### Requirement: Python can look up a stable AI extraction result

The Go backend SHALL use a job ID and S3 task document compatible with the existing Python status and packaging interfaces. AI jobs SHALL record `parser: "ai"` and `expires_at` as UTC Unix seconds. Existing jobs without the AI marker SHALL remain readable. The Python status action SHALL return the stored processing, completed, or failed state. On observing an expired processing AI job, the Go worker and Python status or package handler SHALL persist failure through a conditional transition from processing. The Go worker SHALL check the deadline before publishing completion. A worker retry or late result SHALL NOT replace a persisted terminal state. On a conflicting write, the caller SHALL read the stored state before deciding its next transition or response. When repeated write conflicts prevent the status action from settling an expired job, it SHALL return HTTP 503 with an `error` message. When an AI job document has malformed AI fields, the status action SHALL return HTTP 500 with an `error` message. The status action SHALL NOT let either condition escape as an unhandled Lambda error.

#### Scenario: Poll an AI job through Python

- **GIVEN** the test AI endpoint returned a job ID
- **WHEN** a client polls `POST /api/photos` with `action: "status"` and that job ID before and after successful extraction
- **THEN** Python reports `processing` while the job is active and `completed` with the resulting photo list when it finishes

#### Scenario: Reject a late completion after timeout

- **GIVEN** an AI job remains processing past its deadline
- **WHEN** a client checks its status and a delayed worker subsequently tries to publish an image list
- **THEN** Python persists and reports a failed job with an error and the delayed result does not become a completed photo list

#### Scenario: Reject a late worker result without a status poll

- **GIVEN** an AI job is still processing and nobody has polled its status after the deadline
- **WHEN** the worker attempts to publish the photo list at or after `expires_at`
- **THEN** the worker persists failure and never publishes the late photo list

#### Scenario: Resolve a race between polling and worker publication

- **GIVEN** a Python status request and Go background worker read the same processing AI job
- **WHEN** both attempt conditional writes across the deadline
- **THEN** one terminal state is persisted and the losing side rereads it without allowing a completion after the deadline

#### Scenario: Retain a published index mapping on worker retry

- **GIVEN** a completed job lists photo A before photo B
- **WHEN** a worker retry produces the same two photos in the reverse order
- **THEN** subsequent status requests and packaging still read A at index 0 and B at index 1

#### Scenario: Report a retryable error when the status cannot settle

- **GIVEN** an expired processing AI job whose conditional failure write keeps conflicting
- **WHEN** a client polls its status
- **THEN** Python returns HTTP 503 with an `error` message

#### Scenario: Report malformed AI job data

- **GIVEN** an AI job document whose `expires_at` cannot be parsed
- **WHEN** a client polls its status
- **THEN** Python returns HTTP 500 with an `error` message and no job status

### Requirement: AI extraction records diagnostics and model usage

The Go worker SHALL emit one structured log record for each model call and one summary record for each job that reaches a terminal state, each keyed by `job_id`. A model-call record SHALL include the call number, the number of HTTP attempts including SDK retries, an outcome category of success, API error, transport error, or unverifiable response, the HTTP status and API error type when present, and the input, output, cache-creation, and cache-read token counts. A summary record SHALL include the terminal status, photo count, failed photo count, token totals across all model calls, elapsed seconds, the selection source (`model` or `heuristic_fallback`), the number of candidates selected by the model, the number selected by the SmartEditor image rule, and how many each selected that the other did not. A worker whose parser configuration is permanently invalid SHALL persist the job as `failed` and record the configuration error category. A worker whose parser is unavailable only because of a transient secret read failure SHALL record that category, leave the job `processing`, and return an error so that Lambda redelivers the background event. Records SHALL NOT contain API keys, article HTML, image URLs, or model output text.

#### Scenario: Record token usage for a completed job

- **GIVEN** the model call for a job succeeds
- **WHEN** the worker publishes `completed`
- **THEN** the logs contain one model-call record and one summary record with that `job_id`, the selection source `model`, and the token counts of that call

#### Scenario: Record the cause of a rejected model call

- **GIVEN** the Anthropic API rejects the model call with HTTP 401
- **WHEN** the worker publishes the job using the SmartEditor image rule
- **THEN** the model-call record contains outcome API error, HTTP status 401, and no API key, and the summary record's selection source is `heuristic_fallback`

#### Scenario: Record the selection source and differences

- **GIVEN** the model selects 23 candidates, including one candidate that the SmartEditor image rule does not select
- **WHEN** the worker publishes `completed`
- **THEN** the summary record reports selection source `model`, 23 model selections, 22 rule selections, 1 model-only selection, and 0 rule-only selections

#### Scenario: Fail a delivered job when the parser is unavailable

- **GIVEN** a processing job and a worker whose parser configuration is permanently invalid
- **WHEN** the worker receives the job's background event
- **THEN** it persists the job as `failed` through a conditional write and records the configuration error category

#### Scenario: Redeliver a job after a transient secret read failure

- **GIVEN** a processing job and a worker whose secret read failed transiently
- **WHEN** the worker receives the job's background event
- **THEN** the job stays `processing`, the worker returns an error so that Lambda redelivers the event, and the record contains the transient category

#### Scenario: Record retried model requests

- **GIVEN** the first HTTP request of a model call returns HTTP 529 and the SDK retry succeeds
- **WHEN** the worker publishes the job
- **THEN** that model-call record reports 2 HTTP attempts

#### Scenario: Fail fast when the secret cannot be accessed

- **GIVEN** a processing job and a worker whose secret read was rejected with access denied
- **WHEN** the worker receives the job's background event after the cooldown period
- **THEN** it persists the job as `failed` with a permanent configuration category and does not read the secret again
