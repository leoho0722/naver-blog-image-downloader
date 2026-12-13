## MODIFIED Requirements

### Requirement: Python accepts regular extraction jobs asynchronously

The rules in this requirement SHALL apply only to a request whose body passes the request body check of the `backend-api-routes` requirement "The photo function rejects malformed request bodies"; a request whose body fails that check SHALL receive that requirement's HTTP 400 instead, including a request whose `action` would otherwise be unknown. The `/api/photos` endpoint SHALL treat a request without `action`, or with `action: "download"`, as an extraction submission. A submission whose `blog_url` is absent, `null`, or the empty string `""` SHALL return HTTP 400 with `{"error": "缺少 blog_url 參數"}` and SHALL NOT write to S3 or invoke a worker. Any other `blog_url` SHALL pass the Naver blog URL check of the requirement "Python opens only Naver blog URLs"; a submission whose `blog_url` fails that check, including a value that is not a string and a string that holds only whitespace, SHALL return HTTP 400 with `{"error": "blog_url 必須是 Naver 部落格的 HTTPS 網址（blog.naver.com 或 m.blog.naver.com）。"}`, SHALL NOT echo any part of the submitted value, and SHALL NOT write to S3 or invoke a worker. When `blog_url` passes the check, Python SHALL store a new job at `jobs/{job_id}/{job_id}_results.json` with `job_id`, `status: "processing"`, the `blog_url` with its leading and trailing whitespace removed, `result: null`, `created_at` in UTC Unix seconds, and `expires_at` equal to `created_at` plus 300, and SHALL store it before invoking the worker. Python SHALL then invoke its own function at the invoked function ARN with `InvocationType: "Event"` and the payload `{"_async_worker": true, "_worker_type": "photos", "job_id": <job_id>, "blog_url": <the stored blog_url>}`, and SHALL return HTTP 202 with `job_id` and `status: "processing"`. A request with an `action` outside `download`, `status`, `package`, and `package_status` SHALL return HTTP 400 with `{"error": "未知的 action: <action>"}`.

#### Scenario: Submit a blog URL

- **GIVEN** an empty photo bucket
- **WHEN** a client posts `{"blog_url": "https://blog.naver.com/user/1"}` to `/api/photos`
- **THEN** the response is HTTP 202 with a new `job_id` and `status: "processing"`, the job document at `jobs/{job_id}/{job_id}_results.json` has `status: "processing"`, `result: null`, and `expires_at` equal to its `created_at` plus 300, the document is written before the invocation, and the function is invoked once with `InvocationType: "Event"` and the `photos` worker payload for that job

#### Scenario: Reject a submission without a blog URL

- **GIVEN** an empty photo bucket
- **WHEN** a client posts `{"action": "download"}` to `/api/photos`
- **THEN** the response is HTTP 400 with `{"error": "缺少 blog_url 參數"}`, nothing is written to S3, and no worker is invoked

#### Scenario: Reject a submission whose blog URL is not a Naver blog URL

- **GIVEN** an empty photo bucket
- **WHEN** a client posts `{"action": "download", "blog_url": <value>}` to `/api/photos` with a listed value
- **THEN** the response is HTTP 400 with `{"error": "blog_url 必須是 Naver 部落格的 HTTPS 網址（blog.naver.com 或 m.blog.naver.com）。"}`, nothing is written to S3, and no worker is invoked

##### Example: rejected blog URL values

| `blog_url` value | Why it fails the check |
| ---------------- | ---------------------- |
| `"https://example.com/"` | host is not a Naver blog host |
| `"http://blog.naver.com/user/1"` | scheme is not `https` |
| `"https://blog.naver.com.evil.example/user/1"` | host only starts with a Naver blog host |
| `"https://evil.example/?u=https://blog.naver.com/user/1"` | the Naver blog URL is only in the query |
| `"https://user@blog.naver.com/user/1"` | user information |
| `"https://evil.example\\@blog.naver.com/user/1"` (the JSON escape for one backslash) | user information and a backslash; Chromium reads the backslash as a path separator and would open `evil.example` |
| `"https://blog.naver.com:443/user/1"` | port number |
| `"https://blog.naver.com./user/1"` | host ends with a dot |
| `"https://bl\tog.naver.com/user/1"` (a tab inside the host) | control character; Python's URL parser would silently drop it |
| `"https:blog.naver.com/user/1"` | no network location |
| `"https://blog.naver.com/"` followed by 2026 `a` characters | 2049 UTF-8 bytes, longer than 2048 |
| `"   "` | only whitespace |
| `123` | not a string |

#### Scenario: Accept the spellings of a Naver blog URL

- **GIVEN** an empty photo bucket
- **WHEN** a client posts `{"action": "download", "blog_url": <value>}` to `/api/photos` with a listed value
- **THEN** the response is HTTP 202, and both the stored job's `blog_url` and the worker payload's `blog_url` equal the listed stored value

##### Example: accepted blog URL values

| `blog_url` value | Stored `blog_url` |
| ---------------- | ----------------- |
| `"https://m.blog.naver.com/user/1"` | `https://m.blog.naver.com/user/1` |
| `"HTTPS://BLOG.NAVER.COM/user/1"` | `HTTPS://BLOG.NAVER.COM/user/1` |
| `"  https://blog.naver.com/user/1\n"` | `https://blog.naver.com/user/1` |
| `"https://blog.naver.com/user"` | `https://blog.naver.com/user` (the path is not checked) |
| `"https://blog.naver.com/"` followed by 2025 `a` characters | the same value, 2048 UTF-8 bytes |

#### Scenario: Reject an unknown action

- **GIVEN** any stored jobs
- **WHEN** a client posts `{"action": "zip"}` to `/api/photos`
- **THEN** the response is HTTP 400 with `{"error": "未知的 action: zip"}`

## ADDED Requirements

### Requirement: Python opens only Naver blog URLs

Python SHALL decide whether a `blog_url` is a Naver blog URL with one check, shared by the extraction submission and the extraction worker. The check SHALL remove leading and trailing whitespace, as Python's `str.strip()` defines it, and SHALL then accept the value only when all of the following hold: the value is a string; it is at most 2048 bytes when encoded as UTF-8; it contains no control character U+0000–U+001F or U+007F and no backslash; its scheme is `https`, compared case-insensitively; it has a network location; the network location has no user information and no port number; and its host, lowercased, is exactly `blog.naver.com` or `m.blog.naver.com`. The check SHALL NOT examine the path, the query, or the fragment. The check SHALL NOT raise for any input, including a string with a lone surrogate, and SHALL treat such an input as failing.

This requirement SHALL govern the URL that the extraction worker asks the browser to open first. Redirects, refreshes and navigations that the opened page performs afterwards SHALL be outside this requirement.

When the extraction worker of the requirement "Extraction worker publishes the job result" finds a stored `processing` job whose finishing deadline has not passed, and the event's `blog_url` fails the check, the worker SHALL NOT start a browser or an extraction; it SHALL mark the job `failed` with `result: {"error": "blog_url 必須是 Naver 部落格的 HTTPS 網址（blog.naver.com 或 m.blog.naver.com）。"}`, SHALL print exactly one log line with `helper.log_event`, whatever the value of `DEBUG_MODE`, as the JSON object `{"event": "extraction_rejected", "job_id": <job_id>, "reason": "blog_url_not_allowed"}`, and SHALL store its collected log at `jobs/{job_id}/{job_id}_logs.json`. The update SHALL follow the update rules of the requirement "Extraction worker publishes the job result". When the job does not exist, is not `processing`, or its finishing deadline has passed, the worker SHALL skip the job as that requirement describes, whatever the `blog_url`.

#### Scenario: Refuse a worker event whose blog URL is not a Naver blog URL

- **GIVEN** a stored `processing` job whose deadline is later than the end of the invocation
- **WHEN** the extraction worker runs for an event with that `job_id` and `blog_url` `https://example.com/`
- **THEN** no browser and no extraction start, the job is `failed` with `result: {"error": "blog_url 必須是 Naver 部落格的 HTTPS 網址（blog.naver.com 或 m.blog.naver.com）。"}`, `jobs/{job_id}/{job_id}_logs.json` is stored, and standard output holds exactly one `extraction_rejected` line with that `job_id` and `reason: "blog_url_not_allowed"`

#### Scenario: Skip a settled job before checking its blog URL

- **GIVEN** a stored `completed` job
- **WHEN** the extraction worker runs for an event with that `job_id` and `blog_url` `https://example.com/`
- **THEN** no extraction starts, the job document is unchanged, standard output holds exactly one `extraction_skipped` line with `reason: "job_not_processing"`, and no `extraction_rejected` line is printed

#### Scenario: Check a blog URL without raising

- **WHEN** the check receives a listed value
- **THEN** it returns the listed result and raises no exception

##### Example: check results

| Input | Result |
| ----- | ------ |
| `"https://blog.naver.com/user/1"` | accepted, `https://blog.naver.com/user/1` |
| `" https://m.blog.naver.com/user/1 "` | accepted, `https://m.blog.naver.com/user/1` |
| `"https://blog.naver.com:/user/1"` (a colon with no port number) | accepted, unchanged |
| `"https://blog.naver.com:abc/user/1"` | rejected (the port is not a number) |
| `"https://[blog.naver.com/user/1"` | rejected (Python's parser raises `ValueError`) |
| `"https://blog.naver.com/user/1?q=\ud800"` (a lone surrogate) | rejected |
| `None` | rejected |
| `["https://blog.naver.com/user/1"]` | rejected |
