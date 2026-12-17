## MODIFIED Requirements

### Requirement: The photo function rejects malformed request bodies

When the Python photo function (`app.lambda_handler`) receives an HTTP API event, it SHALL first look up the route for the request's path and method. When no route matches, it SHALL return the existing HTTP 404 with `{"error": "未知的路徑: <path>"}` without parsing the request body. When a route matches, it SHALL parse and check the request body before reading `action` or calling the route handler, and SHALL reject the body when any of the following holds: the body text is not valid JSON, or parsing it fails, including a nesting depth that the JSON parser itself refuses; the body contains `NaN`, `Infinity`, `-Infinity`, or a number that overflows to infinity such as `1e400`; the parsed value is not a JSON object; or any string in the parsed body (object values, object keys, and array elements at any nesting depth) fails strict UTF-8 encoding, which happens only for a lone surrogate code point in U+D800–U+DFFF such as the one the JSON escape `\ud800` decodes to. A rejected body SHALL receive HTTP 400 with `{"error": "請求內容格式錯誤，請檢查輸入後再試一次。"}` and the same CORS headers as the function's other responses. While handling such a request, the function SHALL NOT call S3, SHALL NOT invoke any Lambda function with either `InvocationType: "Event"` or `InvocationType: "RequestResponse"`, and SHALL NOT create any AWS client. This response SHALL take precedence over every action-specific response, and its body SHALL NOT contain any text from the request. An event without a `body` field, an event whose `body` field holds JSON null, and an event whose `body` is an empty string SHALL be treated as an empty JSON object, as before; a JSON null `body` field is distinct from the body text `null`, which parses to a value that is not a JSON object and is therefore rejected. A JSON escape pair that forms one valid character, such as `\ud83d\ude00` (😀), SHALL NOT be rejected. The check SHALL complete without a recursion error for every body that the JSON parser accepts, including a body nested 3000 levels deep. Async worker events (carrying `_async_worker`) and `OPTIONS` preflight requests SHALL NOT be subject to this check, and requests whose body passes the check SHALL behave exactly as before.

#### Scenario: Reject a body that is not a standard JSON object

- **GIVEN** the photo function receives a `POST /api/photos` HTTP API event whose `body` is the listed text
- **WHEN** `lambda_handler` processes the event
- **THEN** the response is HTTP 400 with `{"error": "請求內容格式錯誤，請檢查輸入後再試一次。"}`
- **AND** while handling the request the function makes no S3 call, no `Event` invocation, and no `RequestResponse` invocation, and creates no AWS client

##### Example: rejected body texts

| Body text | Notes |
| --- | --- |
| `{` | not valid JSON |
| `[]` | an array, not an object |
| `"abc"` | a string, not an object |
| `1` | a number, not an object |
| `null` | JSON null, not an object |
| `{"x": ` followed by 10000 `[`, then 10000 `]`, then `}` | deeper than the JSON parser accepts |
| the base64 text of `{"action": "status", "job_id": "abc"}`, with `isBase64Encoded: true` | base64 text is not decoded |
| `{"action": "package", "job_id": "abc", "indices": [NaN]}` | non-standard constant |
| `{"action": "package", "job_id": "abc", "indices": [Infinity]}` | non-standard constant |
| `{"action": "package", "job_id": "abc", "indices": [-Infinity]}` | non-standard constant |
| `{"action": "package", "job_id": "abc", "indices": [1e400]}` | overflows to infinity |
| `{"action": "download", "blog_url": NaN}` | non-standard constant outside `indices` |

#### Scenario: Reject a lone surrogate in each photos action

- **GIVEN** the photo function receives a `POST /api/photos` HTTP API event whose body text carries the six-character JSON escape `\ud800` exactly as API Gateway delivers it
- **WHEN** `lambda_handler` processes the event
- **THEN** the response is HTTP 400 with `{"error": "請求內容格式錯誤，請檢查輸入後再試一次。"}`
- **AND** while handling the request the function makes no S3 call, no `Event` invocation, and no `RequestResponse` invocation, and creates no AWS client

##### Example: rejected request bodies with a lone surrogate

| Request body | Response before this change, measured with S3 keys encoded as strictly as botocore does |
| --- | --- |
| `{"action": "\ud800"}` | HTTP 400 echoing the lone surrogate in `未知的 action: …` |
| `{"action": "download", "blog_url": "\ud800"}` | unhandled `UnicodeEncodeError` while writing the job |
| `{"action": "status", "job_id": "\ud800"}` | unhandled `UnicodeEncodeError` while building the S3 key |
| `{"action": "package", "job_id": "\ud800"}` | packaging service function error, unhandled `ServiceInvocationError` |
| `{"action": "package_status", "package_id": "\ud800"}` | packaging service function error, unhandled `ServiceInvocationError` |

#### Scenario: Reject a lone surrogate outside the fields the action uses

- **GIVEN** the photo function receives a `POST /api/photos` HTTP API event whose body is otherwise a valid download submission with `blog_url` `https://blog.naver.com/user/1`
- **WHEN** the body also carries a lone surrogate in a place the action does not read
- **THEN** the response is HTTP 400 with `{"error": "請求內容格式錯誤，請檢查輸入後再試一次。"}`
- **AND** no job is written and no worker is invoked

##### Example: where the lone surrogate sits

| Extra content in the body | Notes |
| --- | --- |
| an object key `"\ud800"` with value `1` | object keys are checked |
| `"indices": [0, "\ud800"]` | array elements are checked |
| `"extra"` holding the string `"\ud800"` inside 3000 nested arrays | the check finishes without a recursion error |

#### Scenario: Accept text with a valid surrogate pair

- **GIVEN** the photo function receives a `POST /api/photos` HTTP API event for `{"action": "download", "blog_url": "https://blog.naver.com/user/1?q=中文한글\ud83d\ude00"}`, where `\ud83d\ude00` is the escape pair for 😀
- **WHEN** `lambda_handler` processes the event
- **THEN** the response is HTTP 202 with a `job_id` and `status: "processing"`
- **AND** the stored job's `blog_url` equals `https://blog.naver.com/user/1`, the normalized URL of the submitted article

#### Scenario: Treat an empty body as an empty object

- **GIVEN** the photo function receives a `POST /api/photos` HTTP API event whose `body` is as listed
- **WHEN** `lambda_handler` processes the event
- **THEN** the response is HTTP 400 with `{"error": "缺少 blog_url 參數"}`, as before this change
- **AND** nothing is written to S3 and no worker is invoked

##### Example: empty bodies

| Event `body` | Notes |
| --- | --- |
| an empty string | empty body text |
| no `body` field | the event carries no `body` key at all |
| JSON null (`None` in Python) | the `body` key is present but holds null; the body text `null` is a different case and is rejected |

#### Scenario: Return 404 for an unknown path without parsing the body

- **GIVEN** the photo function receives a `POST /api/whatsNew` HTTP API event whose `body` is `{`
- **WHEN** `lambda_handler` processes the event
- **THEN** the response is HTTP 404 with `{"error": "未知的路徑: /api/whatsNew"}`
- **AND** the function makes no call to the photo bucket
