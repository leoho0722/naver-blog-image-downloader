## MODIFIED Requirements

### Requirement: Python can look up a stable AI extraction result

The Go backend SHALL create, claim, and finish AI jobs only through the job service, which stores them as S3 task documents that the job status route and the package routes read. AI jobs SHALL record `parser: "ai"` and `expires_at` as UTC Unix seconds. Jobs without the AI marker SHALL remain readable through the job status route when they are `completed` or `failed`, or `processing` with an integer `expires_at`; a `processing` job without the AI marker whose `expires_at` is missing, is not an integer, or is a boolean SHALL be answered as malformed job data, as the `backend-job-service` requirement "The job service answers the job status route" describes. The job status route `GET /api/jobs/{job_id}`, which the job service answers, SHALL return the stored processing, completed, or failed state. On observing an expired processing AI job, the job service, whether it serves a Go submission, claim, or worker result, a job status request, or a package request, SHALL persist failure through a conditional transition from processing. The Go worker SHALL stop extraction before the deadline, and the job service SHALL compare the deadline with the time at which it stores a worker result. A worker retry or late result SHALL NOT replace a persisted terminal state. On a conflicting write, the job service SHALL read the stored state before deciding its next transition or response. When repeated write conflicts prevent the job status route from settling an expired job, it SHALL return HTTP 503 with an `error` message. When an AI job document has malformed AI fields, the job status route SHALL return HTTP 500 with an `error` message. The job service SHALL NOT let either condition escape as an unhandled Lambda error.

#### Scenario: Poll an AI job through the job status route

- **GIVEN** the AI endpoint returned a job ID
- **WHEN** a client polls `GET /api/jobs/{job_id}` with that job ID before and after successful extraction
- **THEN** the job service reports `processing` while the job is active and `completed` with the resulting photo list when it finishes

#### Scenario: Reject a late completion after timeout

- **GIVEN** an AI job remains processing past its deadline
- **WHEN** a client checks its status and a delayed worker subsequently tries to publish an image list
- **THEN** the job service persists and reports a failed job with an error and the delayed result does not become a completed photo list

#### Scenario: Reject a late worker result without a status poll

- **GIVEN** an AI job is still processing and nobody has polled its status after the deadline
- **WHEN** the worker attempts to publish the photo list at or after `expires_at`
- **THEN** the job service persists failure and never stores the late photo list

#### Scenario: Resolve a race between polling and worker publication

- **GIVEN** a status request and a Go worker result reach the job service for the same processing AI job
- **WHEN** both lead to conditional writes across the deadline
- **THEN** one terminal state is persisted and the losing write is decided again from the stored state without allowing a completion after the deadline

#### Scenario: Retain a published index mapping on worker retry

- **GIVEN** a completed job lists photo A before photo B
- **WHEN** a worker retry produces the same two photos in the reverse order
- **THEN** subsequent status requests and packaging still read A at index 0 and B at index 1

#### Scenario: Report a retryable error when the status cannot settle

- **GIVEN** an expired processing AI job whose conditional failure write keeps conflicting
- **WHEN** a client polls its status
- **THEN** the job service returns HTTP 503 with an `error` message

#### Scenario: Report malformed AI job data

- **GIVEN** an AI job document whose `expires_at` cannot be parsed
- **WHEN** a client polls its status
- **THEN** the job service returns HTTP 500 with an `error` message and no job status
