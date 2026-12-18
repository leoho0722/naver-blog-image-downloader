## RENAMED Requirements

FROM: `### Requirement: The photo function rejects malformed request bodies`
TO: `### Requirement: API routes reject malformed request bodies`

## MODIFIED Requirements

### Requirement: API routes reject malformed request bodies

The function `request_body.read_request_body` SHALL decide whether the JSON body of an API request can be used. Every API route that reads a JSON body SHALL apply it before it reads any field of the body: the job service's `POST /api/photos`, as the `backend-job-service` requirement "The job service accepts regular job submissions" describes, and the packaging service's `POST /api/packages`, as the `backend-image-packaging` requirement "The packaging service answers the package routes" describes. Each route SHALL answer a rejected body with HTTP 400 and its own fixed `error` message, which SHALL NOT contain any text from the request, and with the headers that `response_builder.build_response` adds to every API response. The check SHALL reject the body when any of the following holds: the body text is not valid JSON, or parsing it fails, including a nesting depth that the JSON parser itself refuses; the body contains `NaN`, `Infinity`, `-Infinity`, or a number that overflows to infinity such as `1e400`; the body is marked `isBase64Encoded`, because base64 text is not decoded; the parsed value is not a JSON object; or any string in the parsed body (object values, object keys, and array elements at any nesting depth) fails strict UTF-8 encoding, which happens only for a lone surrogate code point in U+D800–U+DFFF such as the one the JSON escape `\ud800` decodes to. While handling a rejected request, the route SHALL NOT call S3 and SHALL NOT invoke any Lambda function with either `InvocationType: "Event"` or `InvocationType: "RequestResponse"`. An event without a `body` field, an event whose `body` field holds JSON null, and an event whose `body` is an empty string SHALL be treated as an empty JSON object; a JSON null `body` field is distinct from the body text `null`, which parses to a value that is not a JSON object and is therefore rejected. A JSON escape pair that forms one valid character, such as `\ud83d\ude00` (😀), SHALL NOT be rejected. The check SHALL complete without a recursion error for every body that the JSON parser accepts, including a body nested 3000 levels deep. The Python photo function SHALL NOT apply this check: it hands `POST /api/photos` to the job service unchanged, as the `backend-photo-extraction` requirement "The photo function forwards regular job submissions to the job service" describes.

#### Scenario: Reject a body that is not a standard JSON object

- **GIVEN** the job service receives `POST /api/photos` with the `Idempotency-Key` `00000000-0000-4000-8000-000000000042` and the listed body, and the packaging service receives `POST /api/packages` with the same body
- **WHEN** both handle their event
- **THEN** the job service returns HTTP 400 with `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。"}` and the packaging service returns HTTP 400 with `{"error": "請求內容格式錯誤，請檢查輸入後再試一次。"}`
- **AND** while handling the requests neither makes an S3 call, an `Event` invocation, or a `RequestResponse` invocation

##### Example: rejected body texts

| Body text | Notes |
| --- | --- |
| `{` | not valid JSON |
| `[]` | an array, not an object |
| `"abc"` | a string, not an object |
| `1` | a number, not an object |
| `null` | JSON null, not an object |
| `{"x": ` followed by 10000 `[`, then 10000 `]`, then `}` | deeper than the JSON parser accepts |
| the base64 text of `{"job_id": "abc"}`, with `isBase64Encoded: true` | base64 text is not decoded |
| `{"job_id": "abc", "indices": [NaN]}` | non-standard constant |
| `{"job_id": "abc", "indices": [Infinity]}` | non-standard constant |
| `{"job_id": "abc", "indices": [-Infinity]}` | non-standard constant |
| `{"job_id": "abc", "indices": [1e400]}` | overflows to infinity |
| `{"blog_url": NaN}` | non-standard constant outside `indices` |

#### Scenario: Reject a lone surrogate anywhere in the body

- **GIVEN** the listed route receives a body text that carries the six-character JSON escape `\ud800` exactly as API Gateway delivers it, and the job service request carries a valid `Idempotency-Key`
- **WHEN** the route handles the event
- **THEN** the response is the route's HTTP 400 for a malformed body, no job or package is written, and no function is invoked

##### Example: where the lone surrogate sits

| Route | Request body | Notes |
| --- | --- | --- |
| `POST /api/photos` | `{"blog_url": "\ud800"}` | the field the route reads |
| `POST /api/packages` | `{"job_id": "\ud800"}` | the field the route reads |
| `POST /api/packages` | `{"job_id": "abc", "\ud800": 1}` | object keys are checked |
| `POST /api/packages` | `{"job_id": "abc", "indices": [0, "\ud800"]}` | array elements are checked |
| `POST /api/packages` | `{"job_id": "abc", "extra": <the string "\ud800" inside 3000 nested arrays>}` | the check finishes without a recursion error |

#### Scenario: Accept text with a valid surrogate pair

- **GIVEN** no job is stored for the identifier `中文한글😀`
- **WHEN** the packaging service receives `POST /api/packages` with the body `{"job_id": "中文한글\ud83d\ude00"}`, where `\ud83d\ude00` is the escape pair for 😀
- **THEN** the body passes the check, the job service receives `get_packageable` for `中文한글😀`, and the response is HTTP 404 with `{"error": "任務不存在"}`

#### Scenario: Treat an empty body as an empty object

- **GIVEN** the packaging service receives a `POST /api/packages` HTTP API event whose `body` is as listed
- **WHEN** it handles the event
- **THEN** the response is HTTP 400 with `{"error": "缺少 job_id 參數"}`, not the malformed-body message
- **AND** nothing is written to S3 and no function is invoked

##### Example: empty bodies

| Event `body` | Notes |
| --- | --- |
| an empty string | empty body text |
| no `body` field | the event carries no `body` key at all |
| JSON null (`None` in Python) | the `body` key is present but holds null; the body text `null` is a different case and is rejected |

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
| three `POST /api/photos` requests with key A and the body `{"blog_url": "https://blog.naver.com/user/1"}` | the whole event and a `submission_forward` entry each |
| one `POST /api/unknown` request with the body `{"job_id": "A"}` | the whole event (`Event:`), then HTTP 404 |
| one event `{"_async_worker": true, "_worker_type": "package", "job_id": "A"}` | the event and a `worker_event_ignored` entry carrying `job_id` |

#### Scenario: Store only the worker's own entries in the extraction log

- **GIVEN** a dispatched regular job A whose extraction worker has not run yet, and a job service stand-in that answers forwarded requests with HTTP 202
- **WHEN** the photo function forwards three `POST /api/photos` requests with the `Idempotency-Key` B and then runs the extraction worker for job A
- **THEN** the worker's `save_extraction_log` request for job A carries at least one log entry
- **AND** no entry in that request mentions B
