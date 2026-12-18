## ADDED Requirements

### Requirement: Debug output does not record request contents

When `DEBUG_MODE` is set, the Python photo function (`app.lambda_handler`), the job service function (`job_service_app.lambda_handler`), and the packaging service function (`packager_app.lambda_handler`) SHALL NOT print to standard output, and SHALL NOT add to the collected log, any of these parts of an API Gateway event: the body, the headers, the `requestContext` other than the HTTP method, `pathParameters`, `queryStringParameters`, `rawQueryString`, and `cookies`; nor any article URL that the request carries. This SHALL hold for every route that these functions answer and for every event that the photo function forwards to the job service. This requirement covers the API Gateway event of the invocation that receives the request; it does not forbid identifiers that name a job or a package (`job_id`, which is the lowercased `Idempotency-Key`, and `package_id`), the `rawPath` in the photo function's summary, the response that a route returns to the caller (such as the `Response:` debug line of `GET /api/jobs/{job_id}`), or the fields of a later worker event (such as the `indices` that the packaging worker reads).

The photo function SHALL still record, with `helper.debug_print`, exactly one summary entry for each event before it handles the event: for an object with `_async_worker`, the summary SHALL name `_worker_type` when it is a string, or say that no usable type is given otherwise, and SHALL name `job_id` and `package_id` when each is a string; for an HTTP API event, meaning an object whose `requestContext` is an object holding an `http` object, the summary SHALL name the HTTP method and `rawPath` when each is a string; for any other event, the summary SHALL name only the type of the event. Building the summary SHALL NOT raise for any event. `request_body.read_request_body` SHALL NOT record the event or the parsed body; its rules and its result SHALL stay as the requirement "API routes reject malformed request bodies" describes. Lines printed with `helper.log_event`, such as `submission_forward`, `submit_rejected`, and `dispatch_failure`, SHALL keep the fields that their own requirements list.

#### Scenario: Keep request contents out of debug output

- **GIVEN** `DEBUG_MODE` is set, and the listed event carries `requestContext.accountId` `123456789012`, the header `x-forwarded-for: 203.0.113.7`, and the header `x-debug-marker: header-marker-7f3a`
- **WHEN** the listed function handles the event
- **THEN** neither standard output nor the collected log of any function that handled the event contains `123456789012`, `203.0.113.7`, `header-marker-7f3a`, or the listed body marker

##### Example: Events that carry request contents

| Event | Function that receives it | Body marker |
| --- | --- | --- |
| `POST /api/photos` with the body `{"blog_url": "https://blog.naver.com/bodymarkeruser/225000000011"}` and a valid `Idempotency-Key`, forwarded to the job service, which creates the job and dispatches the worker | photo function, then job service | `bodymarkeruser` |
| `POST /api/packages` with the body `{"job_id": <a completed job>, "indices": [0], "note": "body-marker-9c2e"}` | packaging service | `body-marker-9c2e` |

#### Scenario: Record a summary of each event in the photo function

- **GIVEN** `DEBUG_MODE` is set
- **WHEN** the photo function handles the listed event
- **THEN** the first entry of its collected log is the summary of the event, naming the listed values and none of the other fields of the event, and no other entry of its collected log is a summary of the event

##### Example: Event summaries

| Event | Summary names |
| --- | --- |
| HTTP API event with method `POST` and `rawPath` `/default/api/photos` | `POST` and `/default/api/photos` |
| `{"_async_worker": true, "_worker_type": "package", "job_id": "00000000-0000-4000-8000-000000000011", "note": "field-marker-5d1b"}` | `package` and `00000000-0000-4000-8000-000000000011`, and not `field-marker-5d1b` |
| `{"_async_worker": true, "_worker_type": 7, "job_id": 123}` | that no usable `_worker_type` is given, and no `job_id` |
| `["not", "an", "object"]` | only the type `list` |

## MODIFIED Requirements

### Requirement: The photo function keeps collected log entries only for the current invocation

The collected log is the module-level list that `helper.get_logs()` returns; `helper.debug_print`, `helper.log_entry`, and `helper.log_event` add entries to it. The Python photo function (`app.lambda_handler`) SHALL empty the collected log at the start of every invocation, before it records any entry for the event, whatever the event is: a `POST /api/photos` request that it forwards to the job service, an event for an unknown route, a CORS preflight, or an `_async_worker` event. When an invocation returns or raises, the collected log SHALL hold only entries recorded during that invocation. Recording SHALL stay as it is: the three helpers SHALL keep adding entries regardless of `DEBUG_MODE` and SHALL keep printing exactly as before. The extraction worker SHALL still empty the collected log when it starts, so the extraction log that the worker sends with the job service's `save_extraction_log` SHALL hold only entries recorded after the worker started and no entry recorded during an earlier invocation.

#### Scenario: Do not carry entries across invocations

- **GIVEN** a job service stand-in that answers every forwarded request with HTTP 202, and the `Idempotency-Key` values A and B
- **WHEN** the photo function handles the listed earlier invocations and then a `POST /api/photos` request with key B, all in the same process
- **THEN** `helper.get_logs()` contains no entry that mentions A
- **AND** the number of entries equals the number the photo function records when it handles only the request with key B

##### Example: earlier invocations

| Earlier invocations | What they record |
| --- | --- |
| three `POST /api/photos` requests with key A and the body `{"blog_url": "https://blog.naver.com/user/1"}` | an event summary with the method and the path, and a `submission_forward` entry each |
| one `POST /api/unknown` request with the body `{"job_id": "A"}` | an event summary with the method and the path, then HTTP 404 |
| one event `{"_async_worker": true, "_worker_type": "package", "job_id": "A"}` | an event summary carrying `_worker_type` and `job_id`, and a `worker_event_ignored` entry carrying `job_id` |

#### Scenario: Store only the worker's own entries in the extraction log

- **GIVEN** a dispatched regular job A whose extraction worker has not run yet, and a job service stand-in that answers forwarded requests with HTTP 202
- **WHEN** the photo function forwards three `POST /api/photos` requests with the `Idempotency-Key` B and then runs the extraction worker for job A
- **THEN** the worker's `save_extraction_log` request for job A carries at least one log entry
- **AND** no entry in that request mentions B
