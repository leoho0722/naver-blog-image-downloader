## MODIFIED Requirements

### Requirement: Async worker dispatch supports package type

A package submission that creates a new package SHALL be handled by the packaging service, which SHALL invoke its own function at the invoked function ARN with `InvocationType: "Event"` and the payload `{"_async_worker": true, "_worker_type": "package", "package_id": <package_id>, "job_id": <job_id>, "indices": <indices or null>}`. The packaging service entry and the photo function entry SHALL each treat any event that contains the `_async_worker` key as a worker event, whatever its value. When the packaging service entry receives a worker event with `_worker_type: "package"`, it SHALL run the package worker with the event's `package_id`, `job_id`, and `indices`. The packaging service entry SHALL ignore every other worker event, including one without `_worker_type`. The photo function entry SHALL ignore every worker event whose `_worker_type` is present and is not `photos`, including `package`. An entry that ignores a worker event SHALL return without writing to S3, invoking a function, or raising an error, whatever other worker modules are loaded in the same process.

Each time an entry ignores a worker event, the entry SHALL print exactly one log line to standard output, whatever the value of `DEBUG_MODE`. The line SHALL be a single JSON object with no prefix and SHALL contain only characters that UTF-8 can encode: a character that UTF-8 cannot encode, such as a lone surrogate, SHALL be written as a JSON `\uXXXX` escape, so that parsing the line yields the original field values. The line SHALL contain these fields:

- `event`: the string `worker_event_ignored`.
- `reason`: `invalid_type` when the event's `_worker_type` is present and is not a string; `not_accepted` when the worker type is a string that the entry does not run; `not_registered` when the entry runs the worker type but no loaded worker module registers it.
- `worker_type`: the event's `_worker_type` when it is a string, `photos` when the event has no `_worker_type`, and `null` when `_worker_type` is not a string.
- `accepted_types`: the worker types that the entry runs, as an array of strings in ascending order.
- `job_id` and `package_id`: each copied from the event only when the event carries it as a string, and absent otherwise.

An entry that runs a worker SHALL NOT print a `worker_event_ignored` line for that event. Printing the line SHALL NOT change what the entry returns or raise an error.

#### Scenario: Package worker triggered by async invoke

- **GIVEN** a stored `processing` package for a completed job
- **WHEN** the packaging service receives an event with `{ "_async_worker": true, "_worker_type": "package", "package_id": "...", "job_id": "...", "indices": [...] }`
- **THEN** the package worker runs with the event data, the package leaves `processing`, and the entry prints no `worker_event_ignored` line

#### Scenario: Dispatch the package worker from a new package request

- **GIVEN** a stored completed job and no cached package for the requested indices
- **WHEN** a client posts `{"action": "package", "job_id": <job_id>, "indices": [0]}`
- **THEN** the photo function invokes the packaging service once with `RequestResponse`, and the packaging service invokes its own function ARN once with `InvocationType: "Event"` and the `package` worker payload carrying the new `package_id`, the `job_id`, and `[0]`; the photo function makes no `Event` invocation

#### Scenario: Ignore a worker event that the entry does not run

- **GIVEN** any stored jobs and packages
- **WHEN** the listed entry receives the listed worker event
- **THEN** the entry returns `None` without an S3 write, a function invocation, or an error, and prints exactly one `worker_event_ignored` line whose other fields equal the listed fields

##### Example: Ignored worker events

| Entry | Event | Logged fields other than `event` |
| --- | --- | --- |
| packaging service | `{"_async_worker": true, "_worker_type": "thumbnail", "job_id": "abc"}` | `{"reason": "not_accepted", "worker_type": "thumbnail", "accepted_types": ["package"], "job_id": "abc"}` |
| packaging service | `{"_async_worker": true, "_worker_type": "photos", "job_id": "abc", "blog_url": "https://blog.naver.com/a/1"}` | `{"reason": "not_accepted", "worker_type": "photos", "accepted_types": ["package"], "job_id": "abc"}` |
| packaging service | `{"_async_worker": true, "job_id": "abc", "blog_url": "https://blog.naver.com/a/1"}` | `{"reason": "not_accepted", "worker_type": "photos", "accepted_types": ["package"], "job_id": "abc"}` |
| photo function | `{"_async_worker": true, "_worker_type": "thumbnail", "job_id": "abc"}` | `{"reason": "not_accepted", "worker_type": "thumbnail", "accepted_types": ["photos"], "job_id": "abc"}` |
| photo function | `{"_async_worker": true, "_worker_type": "package", "package_id": "p1", "job_id": "abc", "indices": null}` | `{"reason": "not_accepted", "worker_type": "package", "accepted_types": ["photos"], "job_id": "abc", "package_id": "p1"}` |
| photo function | `{"_async_worker": true, "_worker_type": ["photos"], "job_id": "abc"}` | `{"reason": "invalid_type", "worker_type": null, "accepted_types": ["photos"], "job_id": "abc"}` |

#### Scenario: Log a worker type that no loaded module registers

- **GIVEN** an entry that runs the worker types `package`, `photos`, and `unknown`, and no loaded worker module registers `unknown`
- **WHEN** the entry receives `{"_async_worker": true, "_worker_type": "unknown", "job_id": 7}`
- **THEN** the entry runs no worker, returns `None` without an error, and prints exactly one line `{"event": "worker_event_ignored", "reason": "not_registered", "worker_type": "unknown", "accepted_types": ["package", "photos", "unknown"]}` with no `job_id` field, because the event's `job_id` is not a string

#### Scenario: Log an ignored event whose identifier UTF-8 cannot encode

- **GIVEN** an entry that runs only the worker type `photos` and whose standard output encodes text as strict UTF-8
- **WHEN** the entry receives `{"_async_worker": true, "_worker_type": "thumbnail", "job_id": "\ud800"}`, whose `job_id` is a lone surrogate
- **THEN** the entry runs no worker, returns `None` without an error, and prints exactly one line that is valid UTF-8, writes the `job_id` value as the JSON escape `\ud800`, and parses to `{"event": "worker_event_ignored", "reason": "not_accepted", "worker_type": "thumbnail", "accepted_types": ["photos"], "job_id": "\ud800"}`
