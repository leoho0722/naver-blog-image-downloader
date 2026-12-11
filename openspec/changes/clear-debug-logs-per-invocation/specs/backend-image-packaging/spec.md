## ADDED Requirements

### Requirement: The packaging service keeps collected log entries only for the current invocation

The packaging service function (`packager_app.lambda_handler`) SHALL empty the collected log, the module-level list that `helper.get_logs()` returns, at the start of every invocation, before it handles the event, whatever the event is: an internal request (`request_package`, `get_package`, or a request it answers with `bad_request`) or an `_async_worker` event. When an invocation returns or raises, the collected log SHALL hold only entries recorded during that invocation. `helper.debug_print`, `helper.log_entry`, and `helper.log_event` SHALL keep adding and printing entries exactly as before. The package worker SHALL still empty the collected log when it starts, so the package log stored at `jobs/{package_id}/{package_id}_logs.json` SHALL hold only entries recorded after the worker started and no entry recorded during an earlier invocation.

#### Scenario: Do not carry entries across invocations

- **GIVEN** a stored completed job A with at least one image, and no package `unknown-package`
- **WHEN** the packaging service handles the listed earlier invocation and then `{"op": "get_package", "package_id": "unknown-package"}`, in the same process
- **THEN** `helper.get_logs()` contains no entry that mentions job A's `job_id` or the `package_id` created earlier
- **AND** `helper.get_logs()` contains no entry whose `event` is `worker_event_ignored`

##### Example: earlier invocations

| Earlier invocation | What it records today |
| --- | --- |
| `{"op": "request_package", "job_id": <job A>, "indices": [0]}` that creates package P | a message naming P before the package worker is dispatched |
| `{"_async_worker": true, "_worker_type": "photos", "job_id": <job A>}` | a `worker_event_ignored` entry carrying `job_id` |

#### Scenario: Store only the worker's own entries in the package log

- **GIVEN** a stored completed job A with at least one image
- **WHEN** the packaging service handles `request_package` for job A with indices `[0]`, creating package P, then the ignored event `{"_async_worker": true, "_worker_type": "photos", "job_id": "other-job"}`, and then runs the package worker for P
- **THEN** `jobs/{P}/{P}_logs.json` holds `{"job_id": <P>, "logs": [...]}` with at least one entry
- **AND** no entry in that log mentions `other-job`, and none has `event` equal to `worker_event_ignored`
