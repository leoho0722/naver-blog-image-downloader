## MODIFIED Requirements

### Requirement: The photo function runs only the extraction worker

The Python photo function (`app.lambda_handler`) SHALL serve no API route. At the start of every invocation it SHALL empty the collected log and then record exactly one summary of the event with `helper.debug_print`, as the `backend-api-routes` requirement "Debug output does not record request contents" describes; it SHALL then hand an event that is a JSON object carrying the key `_async_worker` to `workers.dispatch`, whatever the value of that key, including `false` and `null`. `workers.dispatch` runs only the `photos` worker as the requirement "Extraction worker publishes the job result" describes and ignores every other worker type with a `worker_event_ignored` line. Every other event, including an HTTP API event, an event that is not a JSON object, and a JSON object whose `requestContext` is not an object, SHALL be ignored: the function SHALL print exactly one line with `helper.log_event`, whatever the value of `DEBUG_MODE`, as the JSON object `{"event": "event_ignored", "reason": "not_a_worker_event"}`, SHALL return `None`, and SHALL NOT raise, read or write any S3 object, or invoke any function. The line SHALL NOT contain any part of the event. The photo function entry and every module it imports, directly or indirectly, SHALL NOT import `router`, any module under `routes`, `request_body`, `response_builder`, `storage`, `jobs.service`, `jobs.repository`, or any module under `packager`.

#### Scenario: Ignore events that are not worker events

- **WHEN** the photo function receives the listed event
- **THEN** it returns `None` without raising, prints one `event_ignored` line with `reason: "not_a_worker_event"`, and makes no S3 call and no function invocation
- **AND** its collected log holds exactly two entries: the summary of the event first, then the `event_ignored` entry

##### Example: ignored events

| Event | Notes |
| --- | --- |
| an HTTP API event for `POST /api/photos` with the body `{"blog_url": "https://blog.naver.com/user/1"}` | the route now goes to the job service |
| an HTTP API event for `OPTIONS /api/photos` | preflight requests are answered by API Gateway |
| the string `"requestContext http"` | not a JSON object; reading a route from it used to raise `AttributeError` |
| `{"requestContext": "http"}` | `requestContext` is not an object; reading a route from it used to raise `TypeError` |
| `{}` | no `_async_worker` |

#### Scenario: Keep running the extraction worker

- **GIVEN** a regular job `00000000-0000-4000-8000-000000000061` created by the job service and still `processing`
- **WHEN** the photo function receives the listed event
- **THEN** the worker claims the job through the job service and publishes its result, and no `event_ignored` line is printed

##### Example: worker events whatever the marker value

| Event | Notes |
| --- | --- |
| `{"_async_worker": true, "_worker_type": "photos", "job_id": "00000000-0000-4000-8000-000000000061"}` | the event the job service dispatches |
| `{"_async_worker": false, "_worker_type": "photos", "job_id": "00000000-0000-4000-8000-000000000061"}` | only the presence of the key counts, not its value |

#### Scenario: Check the imports of the photo function entry

- **WHEN** the architecture boundary tests read the import chain starting at the photo function entry
- **THEN** the chain contains no `router`, no module under `routes`, no `request_body`, no `response_builder`, no `storage`, no `jobs.service`, no `jobs.repository`, and no module under `packager`
