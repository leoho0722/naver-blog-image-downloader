# photo-jobs Specification

## Purpose

Rules that AI jobs and regular jobs share, whichever backend creates or processes them. They exist so the Web, the Go backend, and the Python backend accept the same submissions and treat a job the same way, with shared cases under `contracts/job/` that each implementation tests against.

## Requirements

### Requirement: Photo jobs accept only single Naver blog article URLs

Every place that decides whether a submitted `blog_url` can become a photo job SHALL use one article URL check: the Web's `isValid`, the Go backend's `NormalizeBlogURL`, and the Python backend's `blog_url.normalize_blog_url`. The check SHALL accept a string only when it points to a single Naver Blog article, SHALL reject every other string, and SHALL NOT raise or throw for any input.

The check SHALL first remove leading and trailing characters that Unicode defines as `White_Space`, as Go's `strings.TrimSpace` does; other characters, such as U+001F, are not removed. The remaining URL is split as written: the host is the text between `https://` and the first `/`, `?`, or `#`; the fragment is the text after the first `#`; the query is the text after the first `?` that comes before the fragment; and the path is the text from the end of the host up to the query or the fragment. An accepted URL SHALL meet all of the following:

- it is at most 2048 bytes in UTF-8;
- it starts with `https://`, where only the ASCII letters `A`–`Z` match their lower-case forms, so a non-ASCII character such as `ſ` (U+017F) never matches `s`;
- it contains no backslash and no control character U+0000–U+001F or U+007F;
- every `%` in it is followed by two hexadecimal digits;
- its host is exactly `blog.naver.com` or `m.blog.naver.com`, where only the ASCII letters `A`–`Z` match their lower-case forms, so user information, a port, an empty port, a `%`, a trailing dot, and any other host spelling are rejected;
- its path contains no `%2F` or `%5C` in any letter case, and is read as written, without resolving `.` or `..` segments;
- its query, when present, contains no `;`;
- its path is percent-decoded without changing `+`, decodes to valid UTF-8, and has at most one trailing `/` removed before it is split into segments at `/`;
- its query is split at `&`, empty parts are ignored, each part is split at its first `=` into a name and a value, and both are decoded as `application/x-www-form-urlencoded` (a `+` becomes a space, then percent escapes are decoded) before they are compared; parameter names are case-sensitive;
- every part of its query decodes to valid UTF-8, so a part such as `x=%FF` rejects the URL even when its form does not read that parameter;
- after this decoding, it has one of these forms, where other query parameters and the fragment are ignored:
  - the path is `/{blogId}/{logNo}`, optionally followed by `/`
  - the path is exactly `/PostView.naver` or `/PostView.nhn`, compared before any trailing `/` is removed, and the query has exactly one `blogId` and exactly one `logNo` parameter in any order
  - the path is `/{blogId}`, optionally followed by `/`, and the query has exactly one `logNo` parameter

`{blogId}` SHALL start with a Unicode letter or number, contain only Unicode letters, Unicode numbers, `_`, and `-`, and have at most 64 Unicode code points. `{logNo}` SHALL consist of 1 to 20 ASCII digits and SHALL NOT be all zeros.

The Go and Python checks SHALL return the normalized URL of an accepted string: `https://blog.naver.com/`, then `{blogId}` encoded as UTF-8 with every byte other than an ASCII letter, an ASCII digit, `-`, and `_` written as `%` and two upper-case hexadecimal digits, then `/`, then `{logNo}` as written, including leading zeros. A backend SHALL store and pass on only the normalized URL.

The shared cases SHALL live in `contracts/job/blog_urls.json` as `{"cases": [...]}`, where each case has a string `input`, a `normalized` that is the normalized URL or `null` when the check rejects the input, and a `note` that says why. The Python, Go, and Web unit tests SHALL each read the file and check every case: the Python and Go checks SHALL return `normalized` for an accepted input and reject an input whose `normalized` is `null`, and the Web's `isValid` SHALL return `true` exactly when `normalized` is not `null`. The file SHALL hold only inputs that JSON can carry as the same string in all three languages; inputs that are not strings, and strings with a lone surrogate, SHALL stay in the tests of the language that can receive them.

#### Scenario: Normalize the supported spellings of an article

- **WHEN** a listed `blog_url` passes through the Go or the Python check
- **THEN** the check returns the listed normalized URL

##### Example: accepted article URLs

| `blog_url` | Normalized URL | Notes |
| --- | --- | --- |
| `https://blog.naver.com/user/12345` | `https://blog.naver.com/user/12345` | article path |
| `https://m.blog.naver.com/user/12345/?from=share#photos` | `https://blog.naver.com/user/12345` | mobile host, trailing slash, query, and fragment |
| `HTTPS://M.BLOG.NAVER.COM/user/12345` | `https://blog.naver.com/user/12345` | mobile host in upper case |
| `https://blog.naver.com/PostView.naver?blogId=user&logNo=12345` | `https://blog.naver.com/user/12345` | PostView query |
| `https://m.blog.naver.com/PostView.nhn?logNo=12345&blogId=user&Redirect=Log` | `https://blog.naver.com/user/12345` | parameters in another order with another parameter |
| `https://blog.naver.com/user?Redirect=Log&logNo=12345` | `https://blog.naver.com/user/12345` | blog ID path with `logNo` |
| `https://blog.naver.com/user/00012345` | `https://blog.naver.com/user/00012345` | leading zeros are kept |
| `https://blog.naver.com/한글/12345` | `https://blog.naver.com/%ED%95%9C%EA%B8%80/12345` | non-ASCII blog ID |
| `  https://blog.naver.com/user/12345` followed by a newline | `https://blog.naver.com/user/12345` | surrounding whitespace |

#### Scenario: Reject a URL that is not a single article or uses an unusual spelling

- **WHEN** a listed `blog_url` passes through the Web, the Go, or the Python check
- **THEN** every check rejects it

##### Example: rejected URLs that an implementation accepted before this rule was shared

| `blog_url` | Why it is rejected | Accepted before by |
| --- | --- | --- |
| `https://blog.naver.com/user` | blog home page, not an article | Python |
| `https://blog.naver.com:/user/12345` | empty port | Python, Go |
| `https://blog.naver.com/user/12345?a=1;b=2` | `;` in the query | Python, Go |
| `https://blog.naver.com/user/12345?x=%zz` | malformed percent escape in the query | Python, Go |
| `https://blog.naver.com/user/12345?x=%FF` | a query part that does not decode to UTF-8 | Python, Go |
| `https://blog.naver.com/user/12345?q=a` followed by a backslash | backslash in the query | Go |
| `https://blog.naver.com/user/12345#a` followed by U+0000 | control character in the fragment | Go |
| `https://blog.naver.com/한글%2F12345` | encoded `/` in the path | Python, Go |
| `https://blog.naver.com/PostView.naver/?blogId=user&logNo=12345` | PostView path with a trailing slash | Python |
| U+001F followed by `https://blog.naver.com/user/12345` | a control character is not whitespace | Python |

#### Scenario: Every implementation agrees on the shared cases

- **GIVEN** `contracts/job/blog_urls.json`
- **WHEN** the Python, Go, and Web unit tests run
- **THEN** each test checks every case in the file, and a case whose result differs from its `normalized` value fails that test

<!-- @trace
source: 01-share-job-submission-rules
updated: 2026-12-17
code:
  - .github/workflows/web-ci.yml
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/http.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/blog_url.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/routes/photos.py
  - apps/backend/uv.lock
  - apps/web/CLAUDE.md
  - contracts/job/README.md
  - contracts/job/blog_urls.json
  - infra/README.md
tests:
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_blog_url.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/web/src/__tests__/lib/services/url-validator.test.ts
-->

---
### Requirement: Each photo job runs its extraction at most once

Each photo job, AI or regular, SHALL be extracted by at most one worker run. Before a worker reads the article of a job, it SHALL claim the job through the job service's `claim` operation with a claim token that it creates for that run alone, and a run that does not get the job back from `claim` SHALL NOT read the article, call a model, or start a browser. The Go worker and the Python extraction worker SHALL each create a new random lowercase UUID version 4 as the claim token for every run, and SHALL record the Lambda request id of the run separately as `request_id`, so that a run started by Lambda delivering the same worker event again gets `already_claimed` and ends without extracting. A job whose claiming run ended without publishing a result, for example because it ran out of memory, SHALL stay `processing` until its deadline, after which the job service settles it to `failed` with the timeout message of its parser.

#### Scenario: Do not extract a job again for a repeated worker event

- **GIVEN** a stored `processing` job of the listed parser that an earlier run claimed with another claim token and that has not reached its deadline
- **WHEN** Lambda delivers the same worker event again to the listed worker
- **THEN** the worker's `claim` returns `already_claimed`, and the worker reads no article, starts no browser, calls no model, and sends no `complete` or `fail` for the job

##### Example: Repeated worker events

| Parser | Worker |
| --- | --- |
| `ai` | the Go worker of `POST /api/photos/agent` |
| `regular` | the Python extraction worker in the photo function |

#### Scenario: Settle a job whose only run stopped early

- **GIVEN** a stored `processing` regular job with `expires_at` 1900000300, claimed at 1900000001 by a run that stopped without publishing a result
- **WHEN** a client reads the job at 1900000300 through `GET /api/jobs/{job_id}`
- **THEN** the job is `failed` with `errors: ["照片擷取逾時，請重新提交文章。"]`

<!-- @trace
source: 03-move-extraction-worker-to-job-service
updated: 2026-12-18
code:
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/routes/photos.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - infra/README.md
  - infra/photo-resources.yaml
tests:
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_workers.py
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: Both kinds of photo jobs use the same routes and deadline

A photo job SHALL be created, queried, and packaged through the same routes whichever parser extracts it, and the job service SHALL decide every one of these requests. A regular job SHALL be submitted with `POST /api/photos` and an AI job with `POST /api/photos/agent`; each submission SHALL call the job service's `create` with the request's `Idempotency-Key` as `job_id` and the job's `parser`, `"regular"` or `"ai"`, so that every new job stores `expires_at` equal to its `created_at` plus 480 seconds. Every photo job SHALL be read with `GET /api/jobs/{job_id}` and packaged with `POST /api/packages` and `GET /api/packages/{package_id}`. No API route SHALL select an operation from an `action` field of the request body; a `POST /api/photos` body that carries `action` SHALL receive HTTP 400 with `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。"}` without reading or writing any job.

#### Scenario: Follow both kinds of jobs through the same routes

- **GIVEN** an empty photo bucket and the current time 1900000000
- **WHEN** a client submits the listed article with the listed `Idempotency-Key` to the listed route and then sends `GET /api/jobs/{job_id}` for that key
- **THEN** the stored job has the listed `parser` and `expires_at`, and the status response is HTTP 200 with `status: "processing"`

##### Example: submissions of both kinds

| Route | `Idempotency-Key` | Article URL | Stored `parser` | Stored `expires_at` |
| --- | --- | --- | --- | --- |
| `POST /api/photos` | `00000000-0000-4000-8000-000000000044` | `https://blog.naver.com/user/44` | `regular` | 1900000480 |
| `POST /api/photos/agent` | `00000000-0000-4000-8000-000000000045` | `https://blog.naver.com/user/45` | `ai` | 1900000480 |

#### Scenario: Refuse a body that selects an operation

- **GIVEN** a stored `completed` regular job `00000000-0000-4000-8000-000000000044`
- **WHEN** a client posts `{"action": "status", "job_id": "00000000-0000-4000-8000-000000000044"}` to `/api/photos` without an `Idempotency-Key`
- **THEN** the response is HTTP 400 with `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。"}`, and the stored job is unchanged

<!-- @trace
source: 04-forward-photo-submissions-to-job-service
updated: 2026-12-18
code:
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/packager/api.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/request_body.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/job_responses.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/package_responses.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/routes/photos.py
  - apps/backend/uv.lock
  - infra/README.md
tests:
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_submission_forward.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_resource_routes.py
-->