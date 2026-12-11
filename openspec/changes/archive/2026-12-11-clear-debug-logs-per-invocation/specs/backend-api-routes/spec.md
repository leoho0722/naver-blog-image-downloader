## ADDED Requirements

### Requirement: The photo function keeps collected log entries only for the current invocation

The collected log is the module-level list that `helper.get_logs()` returns; `helper.debug_print`, `helper.log_entry`, and `helper.log_event` add entries to it. The Python photo function (`app.lambda_handler`) SHALL empty the collected log at the start of every invocation, before it records any entry for the event, whatever the event is: an HTTP API event for a known route, an event for an unknown route, a CORS preflight, an event whose body fails the request body check, or an `_async_worker` event. When an invocation returns or raises, the collected log SHALL hold only entries recorded during that invocation. Recording SHALL stay as it is: the three helpers SHALL keep adding entries regardless of `DEBUG_MODE` and SHALL keep printing exactly as before. The extraction worker SHALL still empty the collected log when it starts, so the extraction log stored at `jobs/{job_id}/{job_id}_logs.json` SHALL hold only entries recorded after the worker started and no entry recorded during an earlier invocation.

#### Scenario: Do not carry entries across invocations

- **GIVEN** stored jobs A and B
- **WHEN** the photo function handles the listed earlier invocations and then a `status` request for job B, all in the same process
- **THEN** `helper.get_logs()` contains no entry that mentions job A's `job_id`
- **AND** the number of entries equals the number the photo function records when it handles only the `status` request for job B

##### Example: earlier invocations

| Earlier invocations | What they record today |
| --- | --- |
| three `POST /api/photos` requests with body `{"action": "status", "job_id": <job A>}` | four entries each, two of them holding the whole event |
| one `POST /api/photos` request whose body text is `{"action": "status", "job_id": "<job A>"` (no closing brace) | the whole event twice (`Event:` and `Raw Event:`), then HTTP 400 for the malformed body |
| one `POST /api/unknown` request with body `{"job_id": "<job A>"}` | the whole event (`Event:`), then HTTP 404 |
| one event `{"_async_worker": true, "_worker_type": "package", "job_id": <job A>}` | the event and a `worker_event_ignored` entry carrying `job_id` |

#### Scenario: Store only the worker's own entries in the extraction log

- **GIVEN** a submitted job A whose extraction worker has not run yet, and a stored job B
- **WHEN** the photo function handles three `status` requests for job B and then runs the extraction worker for job A
- **THEN** `jobs/{A}/{A}_logs.json` holds `{"job_id": <A>, "logs": [...]}` with at least one entry
- **AND** no entry in that log mentions job B's `job_id`
