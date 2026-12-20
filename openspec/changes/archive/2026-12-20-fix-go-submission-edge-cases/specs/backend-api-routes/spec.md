## MODIFIED Requirements

### Requirement: API routes reject malformed request bodies

The module `request_body` SHALL decide whether the JSON body of an API request can be used: `request_body.inspect_request_body` SHALL return either the parsed body or the reason the body cannot be used, and `request_body.read_request_body` SHALL return the parsed body of `inspect_request_body` called without options, or nothing when the body cannot be used. Every API route that reads a JSON body SHALL apply one of them before it reads any field of the body: the job service's `POST /api/photos` SHALL apply `inspect_request_body` with repeated member names rejected and numbers read as exact decimals, as the `backend-job-service` requirement "The job service accepts regular job submissions" describes, and the packaging service's `POST /api/packages` SHALL apply `read_request_body`, as the `backend-image-packaging` requirement "The packaging service answers the package routes" describes. Each route SHALL answer a rejected body with HTTP 400 and its own fixed `error` message, which SHALL NOT contain any text from the request, and with the headers that `response_builder.build_response` adds to every API response; the job service SHALL end its message with the error code that the `photo-jobs` requirement "Photo job submissions name the reason for a rejected request with an error code" assigns to the reason, and the packaging service's message SHALL carry no code. The check SHALL reject the body when any of the following holds: the first JSON value of the body text, after leading JSON whitespace, is not valid JSON, or parsing it fails, including a nesting depth that the JSON parser itself refuses and a number cut off after its decimal point, after `e` or `E`, or after the sign of its exponent, such as `1.` or `1e`, even when that number is the whole body; anything other than JSON whitespace follows that value, where JSON whitespace is only space, tab, line feed, and carriage return; the body contains `NaN`, `Infinity`, or `-Infinity`; unless the caller asks for numbers read as exact decimals, the body contains a number that overflows to infinity such as `1e400`; when the caller asks for it, an object at any depth names a member twice, whether or not the values are equal; the body is not empty and is marked `isBase64Encoded`, because base64 text is not decoded and never forms a JSON object; the parsed value is not a JSON object; or any string in the parsed body (object values, object keys, and array elements at any nesting depth) fails strict UTF-8 encoding, which happens only for a lone surrogate code point in U+D800–U+DFFF such as the one the JSON escape `\ud800` decodes to; when the caller asks to reject repeated member names, a string inside a value that a repeated member name replaces SHALL be checked in the same way. Neither function SHALL look at `isBase64Encoded` itself: a route that refuses every body marked `isBase64Encoded`, such as the job service's `POST /api/photos`, SHALL check the flag before it calls them. `inspect_request_body` SHALL report these reasons in this order: the first value is not valid JSON; data follows it; a string fails strict UTF-8 encoding; the value is not an object; a member name is repeated. Without the request to reject repeated member names, a member name that appears twice SHALL keep the value of its last occurrence, as the packaging route does; numbers read as exact decimals SHALL NOT make a body fail to parse or raise an error for their size, and a number whose exponent is too large for the decimal type, such as `1e9999999999999999999`, SHALL be read as a value that is neither a string, a JSON object, nor JSON null. While handling a rejected request, the route SHALL NOT call S3 and SHALL NOT invoke any Lambda function with either `InvocationType: "Event"` or `InvocationType: "RequestResponse"`. An event without a `body` field, an event whose `body` field holds JSON null, and an event whose `body` is an empty string SHALL be treated as an empty JSON object; a JSON null `body` field is distinct from the body text `null`, which parses to a value that is not a JSON object and is therefore rejected. A JSON escape pair that forms one valid character, such as `\ud83d\ude00` (😀), SHALL NOT be rejected. The check SHALL complete without a recursion error for every body that the JSON parser accepts, including a body nested 3000 levels deep. The Python photo function serves no API route and SHALL NOT apply this check.

#### Scenario: Reject a body that is not a standard JSON object

- **GIVEN** the job service receives `POST /api/photos` with the `Idempotency-Key` `00000000-0000-4000-8000-000000000042` and the listed body, and the packaging service receives `POST /api/packages` with the same body
- **WHEN** both handle their event
- **THEN** the job service returns HTTP 400 with `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：<code>）"}` for the listed job service code, and the packaging service returns HTTP 400 with `{"error": "請求內容格式錯誤，請檢查輸入後再試一次。"}`
- **AND** while handling the requests neither makes an S3 call, an `Event` invocation, or a `RequestResponse` invocation

##### Example: rejected body texts

| Body text | Job service code | Notes |
| --- | --- | --- |
| `{` | 2011 | not valid JSON |
| `[]` | 2013 | an array, not an object |
| `"abc"` | 2013 | a string, not an object |
| `1` | 2013 | a number, not an object |
| `null` | 2013 | JSON null, not an object |
| `{"x": ` followed by 10000 `[`, then 10000 `]`, then `}` | 2002 | deeper than the JSON parser accepts; the job service rejects its 20007 bytes before parsing |
| the base64 text of `{"job_id": "abc"}`, with `isBase64Encoded: true` | 2003 | base64 text is not decoded |
| `{"job_id": "abc", "indices": [NaN]}` | 2011 | non-standard constant |
| `{"job_id": "abc", "indices": [Infinity]}` | 2011 | non-standard constant |
| `{"job_id": "abc", "indices": [-Infinity]}` | 2011 | non-standard constant |
| `{"job_id": "abc", "indices": [1e400]}` | 2015 | overflows to infinity, which the packaging service rejects; the job service reads it as an exact decimal and rejects the member `job_id` |
| `{"blog_url": NaN}` | 2011 | non-standard constant outside `indices` |
| `1.` | 2011 | a number cut off after its decimal point |

#### Scenario: Reject a lone surrogate anywhere in the body

- **GIVEN** the listed route receives a body text that carries the six-character JSON escape `\ud800` exactly as API Gateway delivers it, and the job service request carries a valid `Idempotency-Key`
- **WHEN** the route handles the event
- **THEN** the response is the route's HTTP 400 for a malformed body, which for the job service ends with `（錯誤代碼：2017）`, no job or package is written, and no function is invoked

##### Example: where the lone surrogate sits

| Route | Request body | Notes |
| --- | --- | --- |
| `POST /api/photos` | `{"blog_url": "\ud800"}` | the field the route reads |
| `POST /api/packages` | `{"job_id": "\ud800"}` | the field the route reads |
| `POST /api/packages` | `{"job_id": "abc", "\ud800": 1}` | object keys are checked |
| `POST /api/packages` | `{"job_id": "abc", "indices": [0, "\ud800"]}` | array elements are checked |
| `POST /api/packages` | `{"job_id": "abc", "extra": <the string "\ud800" inside 3000 nested arrays>}` | the check finishes without a recursion error |

#### Scenario: Reject repeated member names only where the route asks for it

- **GIVEN** no stored jobs
- **WHEN** the job service receives `POST /api/photos` with the `Idempotency-Key` `00000000-0000-4000-8000-000000000042` and the body `{"blog_url": "https://blog.naver.com/user/12345", "blog_url": "https://blog.naver.com/user/12345"}`, and the packaging service receives `POST /api/packages` with the body `{"job_id": "first", "job_id": "second"}`
- **THEN** the job service returns HTTP 400 with `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2014）"}` and invokes no function
- **AND** the packaging service asks the job service for `get_packageable` of `second` and returns HTTP 404 with `{"error": "任務不存在"}`

#### Scenario: Report the reason a body cannot be used

- **WHEN** `request_body.inspect_request_body` is called with repeated member names rejected and numbers read as exact decimals, for an event whose body text is listed
- **THEN** it returns the listed reason and no parsed body, or the parsed body and no reason
- **AND** for the same body texts `request_body.read_request_body` returns `{"a": 2}` for `{"a": 1, "a": 2}`, `{"x": {"a": 2}}` for `{"x": {"a": 1, "a": 2}}`, `{"x": 1}` for `{"x": "\ud800", "x": 1}` and for `{"x": ["\ud800"], "x": 1}`, because without the request to reject repeated member names a replaced value is not checked, and nothing for every other listed body text, including `{"a": 1e400}` and `{"a": 1e9999999999999999999}`

##### Example: reasons by body text

| Body text | Reason | Notes |
| --- | --- | --- |
| `{` | the first value is not valid JSON | |
| `{"a": 1} x` | data follows the first value | |
| `{"a": "\ud800"}` | a string fails strict UTF-8 encoding | |
| `[]` | the value is not an object | |
| `{"a": 1, "a": 2}` | a member name is repeated | |
| `{"x": {"a": 1, "a": 2}}` | a member name is repeated | repeated inside a nested object |
| `{"x": "\ud800", "x": 1}` | a string fails strict UTF-8 encoding | the encoding reason comes before the repeated name, and the replaced value is checked |
| `{"x": ["\ud800"], "x": 1}` | a string fails strict UTF-8 encoding | the lone surrogate sits inside an array that the repeated name replaces |
| `{"a": 1e400}` | none; the parsed body holds the exact decimal `1e400` | |
| `{"a": 1e9999999999999999999}` | none; the parsed body holds, under `a`, a value that is neither a string, an object, nor null | the exponent is too large for a decimal |
| `1.` | the first value is not valid JSON | a number cut off after its decimal point |
| `1.5.` | data follows the first value | the complete number `1.5` is followed by `.` |
| U+000C followed by `{"a": 1}` | the first value is not valid JSON | U+000C is not JSON whitespace |
| `{"a": 1}` followed by U+000C | data follows the first value | U+000C is not JSON whitespace |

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
