## MODIFIED Requirements

### Requirement: The photo function keeps collected log entries only for the current invocation

The collected log is the module-level list that `helper.get_logs()` returns; `helper.debug_print`, `helper.log_entry`, and `helper.log_event` add entries to it. The Python photo function (`app.lambda_handler`) SHALL empty the collected log at the start of every invocation, before it records any entry for the event, whatever the event is: an `_async_worker` event or an event that it ignores as the `backend-photo-extraction` requirement "The photo function runs only the extraction worker" describes. When an invocation returns or raises, the collected log SHALL hold only entries recorded during that invocation. Recording SHALL stay as it is: the three helpers SHALL keep adding entries regardless of `DEBUG_MODE` and SHALL keep printing exactly as before. The extraction worker SHALL still empty the collected log when it starts, so the extraction log that the worker sends with the job service's `save_extraction_log` SHALL hold only entries recorded after the worker started and no entry recorded during an earlier invocation.

#### Scenario: Do not carry entries across invocations

- **GIVEN** the job IDs A and B
- **WHEN** the photo function handles the listed earlier invocations and then the event `{"_async_worker": true, "_worker_type": "package", "job_id": B}`, all in the same process
- **THEN** `helper.get_logs()` contains no entry that mentions A
- **AND** the number of entries equals the number the photo function records when it handles only the event for B

##### Example: earlier invocations

| Earlier invocations | What they record |
| --- | --- |
| three events `{"_async_worker": true, "_worker_type": "package", "job_id": A}` | an event summary carrying `_worker_type` and `job_id`, and a `worker_event_ignored` entry carrying `job_id`, each |
| one event `{"_async_worker": true, "_worker_type": "thumbnail", "job_id": A}` | an event summary carrying `_worker_type` and `job_id`, and a `worker_event_ignored` entry carrying `job_id` |
| one HTTP API event for `POST /api/photos` with the body `{"blog_url": "https://blog.naver.com/user/1"}` | an event summary with the method and the path, and an `event_ignored` entry |

#### Scenario: Store only the worker's own entries in the extraction log

- **GIVEN** a dispatched regular job A whose extraction worker has not run yet, and a job ID B
- **WHEN** the photo function receives three events `{"_async_worker": true, "_worker_type": "package", "job_id": B}` and then runs the extraction worker for job A
- **THEN** the worker's `save_extraction_log` request for job A carries at least one log entry
- **AND** no entry in that request mentions B
