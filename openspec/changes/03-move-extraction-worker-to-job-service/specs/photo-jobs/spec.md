## ADDED Requirements

### Requirement: Each photo job runs its extraction at most once

Each photo job, AI or regular, SHALL be extracted by at most one worker run. Before a worker reads the article of a job, it SHALL claim the job through the job service's `claim` operation with a claim token that it creates for that run alone, and a run that does not get the job back from `claim` SHALL NOT read the article, call a model, or start a browser. The Go worker and the Python extraction worker SHALL each create a new random lowercase UUID version 4 as the claim token for every run, and SHALL record the Lambda request id of the run separately as `request_id`, so that a run started by Lambda delivering the same worker event again gets `already_claimed` and ends without extracting. A job whose claiming run ended without publishing a result, for example because it ran out of memory, SHALL stay `processing` until its deadline, after which the job service settles it to `failed` with the timeout message of its parser.

#### Scenario: Do not extract a job again for a repeated worker event

- **GIVEN** a stored `processing` job of the listed parser that an earlier run claimed with another claim token and that has not reached its deadline
- **WHEN** Lambda delivers the same worker event again to the listed worker
- **THEN** the worker's `claim` returns `already_claimed`, and the worker reads no article, starts no browser, calls no model, and sends no `complete` or `fail` for the job

##### Example: Repeated worker events

| Parser | Worker |
| --- | --- |
| `ai` | the Go worker of `POST /api/photos/agent` |
| `regular` | the Python extraction worker in the photo function |

#### Scenario: Settle a job whose only run stopped early

- **GIVEN** a stored `processing` regular job with `expires_at` 1900000300, claimed at 1900000001 by a run that stopped without publishing a result
- **WHEN** a client reads the job at 1900000300 through `GET /api/jobs/{job_id}`
- **THEN** the job is `failed` with `errors: ["照片擷取逾時，請重新提交文章。"]`
