## MODIFIED Requirements

### Requirement: API client with timeout, retry, and dual-layer JSON parsing

The API client at `lib/api/client.ts` SHALL provide a POST request and a read-only GET request. Both SHALL wrap `fetch()` with a 30-second timeout via `AbortController` and dual-layer JSON parsing for API Gateway Lambda proxy responses where the `body` field is a JSON string. A GET request SHALL send no request body and no request header set by the client, so that the browser sends it without a CORS preflight. A GET request, and a POST request that carries an `Idempotency-Key`, SHALL be retried automatically on HTTP 502, HTTP 503, HTTP 504, a network error, or a timeout (max 3 attempts, exponential backoff 1s/2s/4s), reusing the same headers. Any other request SHALL be sent once when it receives HTTP 502, HTTP 503, or HTTP 504, and SHALL NOT be retried after a network error or a timeout. An HTTP 500 response SHALL be returned to the caller only when its body carries a job or package `status`; otherwise the client SHALL throw. Every error the client throws SHALL be an `ApiError` that records the failure type (network, timeout, server unavailable, server error, or other), the HTTP status when present, and the server's `error` string when present. The `ApiError` message SHALL be for debugging only and SHALL NOT be displayed to users. Only an error thrown by the `fetch()` call itself SHALL be classified as a network failure; an error raised while reading or parsing a received response SHALL propagate unchanged and SHALL NOT be retried as a network failure.

#### Scenario: Successful API call with dual-layer JSON

- **WHEN** the API returns `{ "statusCode": 200, "body": "{\"job_id\": \"abc\"}" }`
- **THEN** the client parses the outer JSON, detects the string `body` field, and returns `{ "job_id": "abc" }`

#### Scenario: Request timeout after 30 seconds

- **WHEN** the API does not respond within 30 seconds
- **THEN** the client aborts the request and throws a timeout error

#### Scenario: Send a status query as a simple GET request

- **WHEN** the client sends a GET request for `/api/jobs/abc`
- **THEN** the request uses method `GET`, has no body, and carries no `Content-Type` or `Idempotency-Key` header

#### Scenario: Retry on 503 with exponential backoff

- **GIVEN** a GET request or a POST request that carries an `Idempotency-Key`
- **WHEN** the API returns HTTP 503 on the first two attempts and HTTP 200 on the third
- **THEN** the client retries after 1s and 2s delays, then returns the successful response

#### Scenario: Exhaust retries on persistent 502

- **GIVEN** a GET request or a POST request that carries an `Idempotency-Key`
- **WHEN** the API returns HTTP 502 on all 3 attempts
- **THEN** the client throws an error after the third failed attempt

#### Scenario: Send an unkeyed submission once on 504

- **GIVEN** a POST request that carries no `Idempotency-Key`
- **WHEN** the API returns HTTP 504, HTTP 503, or HTTP 502
- **THEN** the client sends the request once and throws an `ApiError` with failure type server unavailable and the received HTTP status

#### Scenario: Keep polling through a brief network error

- **GIVEN** the Web client is polling a job status
- **WHEN** one status request fails with a network error and its retry succeeds
- **THEN** polling continues without showing an error and the job result is used when it completes

#### Scenario: Return a failed status carried by HTTP 500 from a GET request

- **WHEN** a GET request receives HTTP 500 with body `{"package_id": "p1", "status": "failed", "error": "打包失敗"}`
- **THEN** the client returns that body to the caller instead of throwing

#### Scenario: Record the failure type of a thrown error

- **WHEN** the API returns HTTP 404 with a non-JSON body
- **THEN** the client throws an `ApiError` with failure type other, HTTP status 404, and no server `error` string

#### Scenario: Keep response processing errors out of the network category

- **GIVEN** a GET request whose response body cannot be processed and raises a `TypeError`
- **WHEN** the client handles the response
- **THEN** the client sends the request once and rethrows that error instead of an `ApiError` with failure type network

### Requirement: Naver URL validator ported from mobile

The `url-validator.ts` service SHALL return `true` from `isValid(url)` only when `url` points to a single Naver Blog article, using the rules of the Go backend's article URL check, and SHALL return `false` for every other string without throwing. The validator SHALL NOT accept an input that the Go backend rejects. Where a rule below is stricter than the Go backend for an unusual input, the validator SHALL follow the rule and reject that input. After leading and trailing whitespace is removed, the URL is split as written: the host is the text between `https://` and the first `/`, `?`, or `#`; the fragment is the text after the first `#`; the query is the text after the first `?` that comes before the fragment; and the path is the text from the end of the host up to the query or the fragment. A valid URL SHALL meet all of the following:

- it is at most 2048 bytes in UTF-8;
- it starts with `https://`, where only the ASCII letters `A`–`Z` match their lower-case forms, so a non-ASCII character such as `ſ` (U+017F) never matches `s`;
- it contains no backslash and no control character U+0000–U+001F or U+007F;
- every `%` in it is followed by two hexadecimal digits;
- its host is exactly `blog.naver.com` or `m.blog.naver.com`, where only the ASCII letters `A`–`Z` match their lower-case forms, so user information, a port, a `%`, a trailing dot, and any other host spelling are rejected;
- its path contains no `%2F` or `%5C` in any letter case, and is read as written, without resolving `.` or `..` segments;
- its query, when present, contains no `;`;
- its path is percent-decoded without changing `+`, and at most one trailing `/` is removed before the path is split into segments at `/`;
- its query is split at `&`, empty parts are ignored, each part is split at its first `=` into a name and a value, and both are decoded as `application/x-www-form-urlencoded` (a `+` becomes a space, then percent escapes are decoded) before they are compared; parameter names are case-sensitive;
- after this decoding, it has one of these forms, where other query parameters and the fragment are ignored:
  - the path is `/{blogId}/{logNo}`, optionally followed by `/`
  - the path is exactly `/PostView.naver` or `/PostView.nhn`, and the query has exactly one `blogId` and exactly one `logNo` parameter in any order
  - the path is `/{blogId}`, optionally followed by `/`, and the query has exactly one `logNo` parameter

`{blogId}` SHALL start with a Unicode letter or number, contain only Unicode letters, Unicode numbers, `_`, and `-`, and have at most 64 characters. `{logNo}` SHALL consist of 1 to 20 ASCII digits and SHALL NOT be all zeros. `normalize(url)` SHALL convert mobile URLs (`m.blog.naver.com`) to desktop URLs (`blog.naver.com`) and leave the rest of the URL unchanged.

#### Scenario: Valid desktop URL

- **WHEN** `isValid("https://blog.naver.com/user/12345")` is called
- **THEN** the function returns `true`

#### Scenario: Valid mobile URL normalized

- **WHEN** `normalize("https://m.blog.naver.com/user/12345")` is called
- **THEN** the function returns `"https://blog.naver.com/user/12345"`

#### Scenario: Invalid URL rejected

- **WHEN** `isValid("https://example.com/page")` is called
- **THEN** the function returns `false`

#### Scenario: Reject a URL that does not point to a single article

- **WHEN** `isValid` is called with a Naver Blog home page or another non-article URL
- **THEN** the function returns `false`

##### Example: article URL forms

| Input | Expected | Notes |
| ----- | -------- | ----- |
| `https://blog.naver.com/user/12345` | `true` | article path |
| `https://m.blog.naver.com/user/12345/?from=share#photos` | `true` | mobile host, trailing slash, query, and fragment |
| `https://blog.naver.com/PostView.naver?blogId=user&logNo=12345` | `true` | PostView.naver query |
| `https://m.blog.naver.com/PostView.nhn?logNo=12345&blogId=user&Redirect=Log` | `true` | PostView.nhn query in another order with another parameter |
| `https://blog.naver.com/user?Redirect=Log&logNo=12345` | `true` | blog ID path with `logNo` |
| `https://blog.naver.com/user?log%4Eo=12345` | `true` | parameter name is decoded before it is compared |
| `https://blog.naver.com/my_blog-1?logNo=12345` | `true` | blog ID with underscore and hyphen |
| `HTTPS://BLOG.NAVER.COM/user/12345` | `true` | scheme and host in upper case |
| `  https://blog.naver.com/user/12345  ` | `true` | surrounding whitespace |
| `https://blog.naver.com/user` | `false` | blog home page |
| `https://blog.naver.com` | `false` | no path |
| `https://blog.naver.com/user?logNo=1&logNo=2` | `false` | `logNo` repeated |
| `https://blog.naver.com/user?logNo=1&%6CogNo=2` | `false` | an encoded parameter name repeats `logNo` |
| `https://blog.naver.com/user?LOGNO=12345` | `false` | parameter names are case-sensitive |
| `https://blog.naver.com/user?logNo=123+45` | `false` | `+` in the query decodes to a space |
| `https://blog.naver.com/user#?logNo=12345` | `false` | `logNo` appears only in the fragment |
| `https://blog.naver.com/user?x=1#&logNo=12345` | `false` | `logNo` after `#` belongs to the fragment |
| `https://blog.naver.com/PostView.naver?blogId=user` | `false` | `logNo` missing |
| `https://blog.naver.com/PostView.naver/?blogId=user&logNo=12345` | `false` | PostView path with a trailing slash |
| `https://blog.naver.com/user/000` | `false` | `logNo` all zeros |
| `https://blog.naver.com/user/12a` | `false` | `logNo` not digits |
| `https://blog.naver.com/a/b/c` | `false` | three path segments |
| `https://blog.naver.com/user/12345//` | `false` | two trailing slashes |
| `https://blog.naver.com/x/../user/12345` | `false` | `..` segment is not resolved |
| `https://blog.naver.com/_user/12345` | `false` | blog ID starts with `_` |
| `http://blog.naver.com/user/12345` | `false` | not HTTPS |
| `httpſ://blog.naver.com/user/12345` | `false` | non-ASCII letter in the scheme |
| `https:blog.naver.com/user/12345` | `false` | missing `//` |
| `https://blog.naver.com:443/user/12345` | `false` | port |
| `https://name@blog.naver.com/user/12345` | `false` | user information |
| `https://blog.naver.com./user/12345` | `false` | trailing dot in host |
| `https://blog%2Enaver.com/user/12345` | `false` | `%` in host |
| `https://blog．naver.com/user/12345` | `false` | full-width dot in host |
| `https://blog.naver.com/user%2F1/12345` | `false` | encoded `/` in path |
| `https://blog.naver.com/user/12345#%zz` | `false` | malformed percent escape |
| `https://evil.example\@blog.naver.com/user/12345` | `false` | backslash |
| `https://blog.naver.com/user/12345?q=` followed by 2100 `a` characters | `false` | longer than 2048 bytes |
