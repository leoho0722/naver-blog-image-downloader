## RENAMED Requirements

FROM: `### Requirement: Package worker logs keep their current location`
TO: `### Requirement: Package worker logs are stored under the package prefix`

## MODIFIED Requirements

### Requirement: Package worker logs are stored under the package prefix

After every run, whether packaging completes or fails, the package worker SHALL store its collected log as `{"package_id": <package_id>, "logs": [...]}` at `packages/{package_id}/{package_id}_logs.json`. Python SHALL write objects for a package only under `packages/`: at `packages/{package_id}/{package_id}_results.json`, `packages/{package_id}/images.zip`, `packages/{package_id}/{package_id}_logs.json`, and the package's cache index. The package worker SHALL NOT write any object under `jobs/{package_id}/`.

When storing the package log raises an error, the package worker SHALL print exactly one JSON line `{"event": "package_log_not_saved", "package_id": <package_id>, "error_type": <exception class name>}` regardless of `DEBUG_MODE`, SHALL return normally without raising, and SHALL leave the package state it already stored unchanged, so that Lambda does not retry the package worker event.

#### Scenario: Store the package log under the package prefix

- **GIVEN** a stored `processing` package
- **WHEN** the package worker finishes with `completed` or with `failed`
- **THEN** `packages/{package_id}/{package_id}_logs.json` holds `{"package_id": <package_id>, "logs": [...]}` with at least one entry
- **AND** no object exists under `jobs/{package_id}/`

##### Example: completed and failed runs

| Package worker outcome | Log location | Log document fields | Objects under `jobs/{package_id}/` |
| ---------------------- | ------------ | ------------------- | ---------------------------------- |
| `completed` with 1 image | `packages/{package_id}/{package_id}_logs.json` | `package_id`, `logs` | none |
| `failed` with `所有圖片下載失敗` because every image download fails | `packages/{package_id}/{package_id}_logs.json` | `package_id`, `logs` | none |

#### Scenario: Finish the package worker when the log cannot be stored

- **GIVEN** a stored `processing` package for a completed job with at least one image, and S3 raises an error when the package log is written
- **WHEN** the package worker runs
- **THEN** the package is `completed` with its ZIP stored, the worker returns without raising, and standard output holds exactly one line whose JSON has `event` equal to `package_log_not_saved`, the `package_id`, and `error_type`
- **AND** the `package_log_not_saved` line carries no field other than `event`, `package_id`, and `error_type`

### Requirement: Package worker reports why a job cannot be packaged

The package worker SHALL decide from the stored job. It SHALL mark the package `failed` with `{"error": "原始任務不存在或無結果"}` when the job does not exist or is `completed` without a stored result, with the rejection message of the package action when the job is not `completed`, and with `{"error": "沒有可打包的圖片"}` when no image URL remains after applying `indices`; in each of these cases it SHALL NOT download any image or store a ZIP. When the package state document does not exist, the package worker SHALL NOT create it.

#### Scenario: Report why a job cannot be packaged

- **GIVEN** a stored `processing` package for the listed job state
- **WHEN** the package worker runs
- **THEN** the package becomes `failed` with the listed error and no ZIP is stored

##### Example: failure reasons

| Job state | `indices` | Stored error |
| --------- | --------- | ------------ |
| job document missing | `null` | `原始任務不存在或無結果` |
| regular, `processing` with `result: null` | `null` | `照片擷取尚未完成，請稍後再試。` |
| regular, `completed` with `result: null` | `null` | `原始任務不存在或無結果` |
| `completed` with 2 image URLs | `[]` | `沒有可打包的圖片` |
| `completed` with 2 image URLs | `[5, -1]` | `沒有可打包的圖片` |

#### Scenario: Leave a missing package state uncreated

- **GIVEN** a stored completed regular job and no package state for `gone-package`
- **WHEN** Lambda receives the package worker event for `gone-package`
- **THEN** no object exists at `packages/gone-package/gone-package_results.json`, `packages/gone-package/gone-package_logs.json` holds the worker log, and no object exists under `jobs/gone-package/`

### Requirement: The packaging service keeps collected log entries only for the current invocation

The packaging service function (`packager_app.lambda_handler`) SHALL empty the collected log, the module-level list that `helper.get_logs()` returns, at the start of every invocation, before it handles the event, whatever the event is: an internal request (`request_package`, `get_package`, or a request it answers with `bad_request`) or an `_async_worker` event. When an invocation returns or raises, the collected log SHALL hold only entries recorded during that invocation. `helper.debug_print`, `helper.log_entry`, and `helper.log_event` SHALL keep adding and printing entries exactly as before. The package worker SHALL still empty the collected log when it starts, so the package log stored at `packages/{package_id}/{package_id}_logs.json` SHALL hold only entries recorded after the worker started and no entry recorded during an earlier invocation.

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
- **THEN** `packages/{P}/{P}_logs.json` holds `{"package_id": <P>, "logs": [...]}` with at least one entry
- **AND** no entry in that log mentions `other-job`, and none has `event` equal to `worker_event_ignored`
