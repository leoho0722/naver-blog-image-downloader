# Naver Blog Image Downloader Lambda

[繁體中文](../README.md) | English

A utility API deployed on AWS Lambda with a modular routing architecture. Currently it extracts high-quality image URLs from Naver Blog articles. Uses **API Gateway v2 (HTTP API)** + **async polling** architecture. The API has five routes: `POST /api/photos` (submit an article URL; answered by the job service), `POST /api/photos/agent` (AI parsing, answered by the Go function and not part of this backend), `GET /api/jobs/{job_id}` (query job progress), and `POST /api/packages` and `GET /api/packages/{package_id}` (package images and query packaging progress); see "API Usage" and "Deployment" below.

Submitting, querying and packaging each have their own routes. For `POST /api/photos`, the job service checks the request, creates the job and dispatches the extraction worker; the body may contain only `blog_url`, and the `Idempotency-Key` header is required. The photo function only runs the extraction worker: it serves no API route and does not read or write S3. It claims jobs and publishes results through the job service, and each job is extracted at most once; see "Background Extraction (the Extraction Worker)" below.

## Project Structure

```text
.
├── src/                        # Source code
│   ├── app.py                  #   Photo function (original function) entry point: only runs the extraction worker; background events go to workers (only the types this entry owns), and every other event is ignored with one event_ignored line; it serves no API route and does not import router, routes, request_body, response_builder or storage; the debug output records only one event-summary line, not the event itself
│   ├── packager_app.py         #   Packaging service function entry point: background events go to workers (only package), HTTP events go to routes/packages.py, every other event is ignored (one event_ignored line)
│   ├── job_service_app.py      #   Job service function entry point: HTTP events go to routes/jobs.py (GET /api/jobs/{job_id}, and the regular-job submission of POST /api/photos), others go to the internal API in jobs/api.py (get_packageable for reading, plus seven write operations: Go uses six of them, the photo function's extraction worker uses claim / complete / fail / save_extraction_log, and create with parser regular is used by the submission entry), no background worker
│   ├── router.py               #   Lightweight router (used only by the job service and the packaging service): is_http_api_event recognizes API Gateway HTTP events, path_parameter reads path parameters, extract_route_info reads the request path and method (it never raises, whatever the event looks like), answer_by_route_key hands the event to the handler in the route table by routeKey and answers 404 when there is none
│   ├── workers.py              #   Background workers: @worker registration, dispatch by the types an entry owns, invoke_async self-invocation, invoke_sync call to another function, invoke_async_by_name asynchronous call to a function by name (ServiceCallFailure classifies call failures)
│   ├── request_body.py         #   Strict request-body check: the job service's POST /api/photos uses inspect_request_body (which can reject repeated member names and read numbers as exact decimals, and reports why a body is unusable), and the packaging service's POST /api/packages uses read_request_body and MALFORMED_BODY_MESSAGE (rules unchanged, no distinction between reasons); the photo function does not read the body and does not load it; the module logs neither the event nor the request contents and imports only the standard library
│   ├── submission_request_errors.py #   Error codes for a rejected submission (HTTP 400 of POST /api/photos): SubmissionRequestErrorCode and submission_request_error_meaning, which looks up the plain-language meaning of a code (imports only the standard library; the code table is in the photo-jobs spec and contracts/job/submission_request_errors.json and is not copied here)
│   ├── routes/                 #   Route layer: request parsing, required-field checks, HTTP responses (loaded only by the job service and the packaging service; the photo function serves no API route)
│   │   ├── __init__.py         #     Package description; imports no submodule, each entry point imports the route modules it needs
│   │   ├── jobs.py             #     GET /api/jobs/{job_id} and POST /api/photos (regular job submission), handled through a routeKey table (loaded by the job service; the response mapping for job progress is in the same file)
│   │   └── packages.py         #     POST /api/packages and GET /api/packages/{package_id}, handled through a routeKey table; calls the packaging rules directly and turns their results and exceptions into responses (loaded by the packaging service)
│   ├── jobs/                   #   Job service
│   │   ├── __init__.py         #     Package description
│   │   ├── api.py              #     Internal API of the job service: fixed result shapes and error codes of eight operations (get_packageable read, create / confirm_dispatch / reject_dispatch / claim / complete / fail / save_extraction_log write); the parser of create and claim accepts ai and regular
│   │   ├── client.py           #     Client the packaging service and the extraction worker use to call the job service (reads JOB_SERVICE_FUNCTION_NAME; get_packageable / claim / save_extraction_log call through workers.invoke_sync, complete / fail call asynchronously through workers.invoke_async_by_name; every call prints one job_service_call line)
│   │   ├── errors.py           #     The nine job-rule exceptions (imports only the standard library; shared by the job service and the client)
│   │   ├── repository.py       #     Reads and writes job documents and extraction logs (where and how, no rules)
│   │   ├── service.py          #     Job rules: create and submit, claim, expiry convergence (AI jobs and regular jobs), packageability, write back results and logs
│   │   └── submission.py       #     Submission flow of regular jobs: create the job, dispatch the extraction worker, print dispatch_failure when a dispatch is not confirmed (called by the job service's POST /api/photos)
│   ├── extraction/             #   Image extraction
│   │   ├── __init__.py         #     Package description
│   │   ├── article_page.py     #     Decides whether a frame still shows this article, and whether Naver reported that the article does not exist
│   │   ├── browser_hosts.py    #     The only domains the browser can reach (naver.com, pstatic.net), the launch arguments, and the record of blocked navigations
│   │   └── naver.py            #     Naver Blog extraction (Playwright, dedup in article order) and the photos worker (claims jobs, publishes results and stores its log through the job service)
│   ├── packager/               #   Packaging service
│   │   ├── __init__.py         #     Package marker (empty file)
│   │   ├── selection.py        #     indices validation, cache key, image selection by index
│   │   ├── filenames.py        #     ZIP filenames (one set of rules shared by all jobs)
│   │   ├── fetcher.py          #     Approved image host list (IMAGE_HOSTS, set only on the packaging service function), URL and redirect validation (all jobs), JSON log of blocked hosts, concurrent download
│   │   ├── archive.py          #     Writes the ZIP and returns its size
│   │   ├── repository.py       #     Package documents, cache index, ZIP upload, download URLs, package log
│   │   ├── service.py          #     Cache reuse, create and dispatch packages, package status
│   │   └── worker.py           #     package worker: download, pack, upload and update status
│   ├── storage/                #   S3 storage layer
│   │   ├── __init__.py         #     Package description
│   │   ├── s3.py               #     The only S3 gateway (client, bucket, read/write, presigned URLs)
│   │   └── keys.py             #     The single definition of all S3 storage locations
│   ├── blog_url.py             #   Naver blog single-article URL check and normalization (shared by the submit entry and the extraction worker)
│   ├── data_models.py          #   JobStatus / PackageStatus enums, JobServiceOperation (eight operations) / JobServiceErrorCode / JobSubmissionNext enums of the job service internal API, CallFailureKind enum for call-failure classification, JobFailureCategory enum for the category of a failed job, DownloadResult dataclass
│   ├── helper.py               #   Helper functions (time, debug output, log collection)
│   └── response_builder.py     #   HTTP response builder (with CORS headers; the extra_headers argument of build_response lets a route add headers for that one response only, such as Cache-Control)
├── tests/                      # Tests
│   ├── browser_fakes.py        #   Shared fake Playwright for extraction tests (browser, page and image elements)
│   ├── build_config_support.py #   Shared helpers for the build-config guard tests
│   ├── flow_fakes.py           #   Fakes for flow tests (in-memory S3, Lambda with synchronous calls, extraction, image download)
│   ├── flow_wiring.py          #   Wiring for flow tests (connects the fakes to backend modules and routes calls to the photo function, packaging service and job service entries)
│   ├── test_*.py               #   unittest tests (including test_architecture_boundaries.py, the boundary guard)
│   ├── test_extraction_in_chromium.py # Verifies extraction with a real Chromium; run by hand inside the production image, skipped otherwise (command in CLAUDE.md)
│   └── api.http                #   REST Client API test file (examples for the five routes: notes for POST /api/photos and POST /api/photos/agent, GET /api/jobs/{job_id}, POST /api/packages, GET /api/packages/{package_id})
├── Dockerfile                  # Container image definition (base mcr.microsoft.com/playwright/python:v1.65.3-noble, Python 3.12)
├── .python-version             # Python version (3.12) shared by local development, CI and the image
├── pyproject.toml              # Backend version, dependencies (runtime and dev group), uv version and Ruff settings
└── uv.lock                     # Locked dependency versions (generated by uv lock; do not edit by hand)
```

> The shared job cases `contracts/job/cases.json`, the request and response examples of the job service write operations `contracts/job/operations.json` (both shared by the Python and Go backends), the article URL cases `contracts/job/blog_urls.json` (shared by the Python backend, the Go backend, and the Web app), and the submission error codes and cases `contracts/job/submission_request_errors.json` (shared by the Python and Go backends) live at the repo root, not in this folder; see [`contracts/job/README.md`](../../../contracts/job/README.md).

> The backend has no deployment scripts or Makefile deploy targets. Lambda, S3, IAM and API Gateway are all defined by the CloudFormation templates in the monorepo's [`infra/`](../../../infra/README.md) directory; see "Deployment" below.

## Environment Variables

In `apps/backend`, copy `.env.example` to `.env` (`.env` is not committed) and fill in only the values used by local development:

```bash
# AWS region (used by tests/api.http)
AWS_REGION=your_aws_region

# API Gateway ID (used by the REST Client tests in tests/api.http)
API_GATEWAY_ID=your_api_gateway_id

# S3 configuration (async job storage)
S3_BUCKET_NAME=your_s3_bucket_name
```

**The backend code does not read `.env` by itself.** Only `tests/api.http` reads this file today (`AWS_REGION` and `API_GATEWAY_ID`). To run the job service or packaging service code on your machine, export `S3_BUCKET_NAME` as an environment variable first; without it, the code fails as soon as it is loaded, with the message `S3_BUCKET_NAME 未設定` ("not set"). The unit tests set their own test name, so they do not need it.

**Do not put AWS keys in `.env`.** Deployment now goes entirely through CloudFormation and GitHub OIDC, so no deployment keys are needed on your machine. The environment variables the Lambda functions use at runtime are set by `infra/photo-resources.yaml`, not by this file: the photo function has only `DEBUG_MODE` (production only) and `JOB_SERVICE_FUNCTION_NAME` (the extraction worker uses it to call the job service to claim jobs, publish results and store its log), and does not have `S3_BUCKET_NAME` (the photo function reads and writes no S3 object); the packaging service function has `S3_BUCKET_NAME`, `DEBUG_MODE` (production only), `JOB_SERVICE_FUNCTION_NAME` (to read jobs) and `IMAGE_HOSTS`, which is set only on it; the job service function has `S3_BUCKET_NAME`, `DEBUG_MODE` (production only) and `EXTRACTION_FUNCTION_NAME`, which is set only on it (to dispatch the extraction worker).

## Deployment

The backend is not deployed from a local machine. Every AWS resource is managed by the CloudFormation templates in [`infra/`](../../../infra/README.md), and deployment is done by GitHub Actions or by an approved local identity:

| Environment | How it is deployed | Notes |
|-------------|--------------------|-------|
| Production | Merge to `main`; **Backend CD** deploys automatically | Assumes the production deployment role through GitHub OIDC, builds the image, then updates only `prod-photo-resources` through CloudFormation. The tag and Release are created only after that update succeeds. The API Gateway stack `prod-api-gateway` is deployed by **Platform CD** from `infra/platform/api-gateway.yaml`, with its own version in `infra/platform/VERSION` |
| Test | Run the **Deploy Test** workflow manually (`.github/workflows/deploy-test.yml`) | Enter the branch or commit to deploy. The images are built from that commit; the templates and parameter files always come from `main`. Merging to `main` does not deploy the test environment |
| Account base (deployment roles, execution roles, ECR repositories) | Deployed locally with a temporarily enabled `naver-prod-deployer` | Not deployed by CD; see [`infra/README.md`](../../../infra/README.md) |

To start a test deployment:

```bash
gh workflow run deploy-test.yml --ref main -f ref=<branch or commit to deploy>
```

For rollback, emergency procedures and the pre-release checklist, see the sections "Rollback and emergency procedures" (回復與緊急程序) and "Release checklist" (發版檢查清單) in [`infra/README.md`](../../../infra/README.md), which is written in Traditional Chinese. For rehearsing and previewing a template change, and for changes that must go live in more than one pull request, see the sections "改模板的 PR：演練與預覽" (rehearsal and preview) and "要分多個 PR 上線的變更" (changes that need several pull requests) in the same document.

## API Usage

The API has five routes. The sections below describe the request and response of each route in turn.

| Route | Answered by | Purpose |
|-------|-------------|---------|
| `POST /api/photos` | The job service function (`job_service_app.lambda_handler`) | Submit a Naver Blog article URL and create a regular job; the body contains only `blog_url`, and the `Idempotency-Key` header is required |
| `POST /api/photos/agent` | The Go function (not part of this backend; see [`apps/backend-go/README.md`](../../backend-go/README.md)) | Submit a Naver Blog article URL and create an AI parsing job; the request format is the same as `POST /api/photos` |
| `GET /api/jobs/{job_id}` | The job service function (`job_service_app.lambda_handler`) | Query job progress (the same for regular jobs and AI jobs) |
| `POST /api/packages` | The packaging service function (`packager_app.lambda_handler`) | Package the images of a completed job into a ZIP |
| `GET /api/packages/{package_id}` | The packaging service function | Query packaging progress; a download link is returned when it is done |

### Request Body Format (`POST /api/photos` and `POST /api/packages`)

The request body of `POST /api/photos` and `POST /api/packages` must be a standard JSON object. The checks are made by the function that really handles the request: the job service for `POST /api/photos` and the packaging service for `POST /api/packages`. The two routes use different check functions (both in `src/request_body.py`):

- **The job service's `POST /api/photos`** uses `request_body.inspect_request_body`: it also rejects repeated member names, reads numbers as exact decimals (so a number is never a format error just because it is large), and answers with a different error code for each reason (see the response description below). A top-level number that is cut off halfway (for example `1.`, `1e`, or `1e+`) is a format error, the same as in the Go backend.
- **The packaging service's `POST /api/packages`** uses `request_body.read_request_body`, with the same rules as before: it does not tell the reasons apart, every invalid body gets the same message, and there is no error code.

In each of the following cases the API returns HTTP 400, creates no job or package, and does not call any job operation, dispatch a worker, or call another Lambda function:

- Not valid JSON (including nesting too deep for the parser to handle, and base64 text with `isBase64Encoded` set to true, which is not decoded and is therefore also treated as invalid)
- Contains `NaN`, `Infinity`, or `-Infinity`; or a number too large that overflows to infinity (for example `1e400`) or an integer with too many digits, which only `POST /api/packages` rejects, since the job service does not reject a number because of its size
- Not a JSON object (for example an array, a string, a number, or `null`)
- Contains a string that cannot be encoded as UTF-8, that is, a lone surrogate code point (for example the JSON escape `\ud800`). A valid surrogate pair (for example `\ud83d\ude00`, which together make 😀) is accepted as usual. Object keys, unused fields, and array elements are checked too
- An object at any depth names a member twice, whether or not the two values are equal; only `POST /api/photos` rejects this, and `POST /api/packages` keeps the later value when a name repeats

The response (HTTP 400) body is `{"error": "<message>"}`. The message is fixed and never includes any text from the request; the two routes use different messages, and the message of `POST /api/photos` is followed by the error code of the reason the request was rejected, while `POST /api/packages` has no code:

| Route | Message | Notes |
|-------|---------|-------|
| `POST /api/photos` | `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：N）` ("This submission cannot be processed; reload the page and try again. (Error code: N)") | Besides the cases above: no body or an empty-string body, a body marked as base64, a body over 16384 bytes counted as UTF-8, a field other than `blog_url` (the `action` of an old page is exactly this case), or a `blog_url` that is neither a string nor `null`; a missing or invalid `Idempotency-Key` header returns the same message (see "`POST /api/photos` — Submit an Article URL" below). Each reason has its own error code `N` (for example a field other than `blog_url` is `（錯誤代碼：2015）`), and when a request has several problems the first one that applies is answered; the code table, the order of the checks, and the meaning of every code are in the requirement "Photo job submissions name the reason for a rejected request with an error code" of the `photo-jobs` spec and in [`contracts/job/submission_request_errors.json`](../../../contracts/job/submission_request_errors.json), and are not copied here |
| `POST /api/packages` | `請求內容格式錯誤，請檢查輸入後再試一次。` ("The request body is malformed; check it and try again.") | A request with no content (no body at all, or an empty-string body) is treated as an empty object `{}` and then follows the `job_id` rule (`缺少 job_id 參數`); a body of `null` is not a missing body and is rejected with HTTP 400 under the third rule above |

### `POST /api/photos` — Submit an Article URL

API Gateway hands the request straight to the job service. The rules for checking the request, creating the job, dispatching the extraction worker and every status code exist in one place only, the job service. A body that carries an `action` (`download`, `status`, `package` or `package_status`, which means a page of Web 1.8.2 or older) always gets HTTP 400 with "這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2015）". When the job service itself has no concurrency slot (Lambda rejects the call), the function does not run and API Gateway answers HTTP 503 instead, which is not the busy message in the table below; the Web app's submission resends automatically with the same `Idempotency-Key` on a 503 (this is safe) and shows "伺服器暫時無法使用，請稍後再試" ("The server is temporarily unavailable, try again later") only if the resend also fails; the details are in the section "API 路由一覽" (API routes) of [`infra/README.md`](../../../infra/README.md).

#### Submit an Article URL

Request: the body contains only the single field `blog_url`, and the `Idempotency-Key` header carries a UUID, which is the job's `job_id`. Use a new key for every new article; when resending the same request, keep the same key, and no second job is created.

```http
POST /api/photos
Content-Type: application/json
Idempotency-Key: 3f6c1a52-8d47-4b0e-9a1c-5e2b7d9f0a14

{
  "blog_url": "https://blog.naver.com/username/12345"
}
```

The request is checked in order, and the first item that fails decides the response: body → article URL → `Idempotency-Key`. The URL is checked before the key, so when both are invalid, the user sees the message asking for a single-article URL.

- **Body**: it must not be marked as base64 (this backend does not decode it, whether or not the content is valid JSON); it is at most 16384 bytes counted as UTF-8 (exactly 16384 is accepted as usual); it must pass the strict check in "Request Body Format" above; and it may contain only the single field `blog_url` (`BLOG_URL`, which differs only in letter case, also counts as an extra field; the Go backend's `POST /api/photos/agent` rejects it too, and the Web app sends only the lower-case `blog_url`). A `blog_url` that appears more than once in the body (whether the values are equal or not) also returns the format error, and so does a `blog_url` that is neither a string nor `null`.
- **Article URL**: see the rules below. A URL that fails (including a missing `blog_url`, `null` and an empty string) returns `請貼上單篇 Naver 部落格文章的網址。（錯誤代碼：N）` ("Paste the URL of a single Naver blog article. (Error code: N)"), where `N` is 2021 for a missing `blog_url` or `null`, and 2022 for any other URL that fails, including an empty string.
- **`Idempotency-Key`**: exactly one header (the name is case-insensitive) whose value, after trimming leading and trailing whitespace, is a UUID in the standard form (8-4-4-4-12, version digit 1 to 8, variant digit 8, 9, a, or b, in either letter case); it is converted to lower case and used as the `job_id`.

`blog_url` must be the URL of a single Naver blog article. It is first trimmed of leading and trailing whitespace (the characters Unicode defines as `White_Space`, the same as Go's `strings.TrimSpace`; a control character such as U+001F is not whitespace and is not removed), then checked against the rules below. A job is created only when every rule passes. The Web app, the Go backend, and this backend use the same rules and test them against the same case file, [`contracts/job/blog_urls.json`](../../../contracts/job/blog_urls.json):

- It must be a string.
- It must be at most 2048 bytes when encoded as UTF-8.
- It must start with `https://`. Only the ASCII letters `A`–`Z` match their lower-case forms, so `HTTPS://` is accepted, but a non-ASCII look-alike such as `ſ` (U+017F) is not.
- It must not contain control characters (for example line breaks or tabs; the range is U+0000–U+001F and U+007F) or a backslash `\`, and every `%` must be followed by two hexadecimal digits.
- The host must be exactly `blog.naver.com` or `m.blog.naver.com` (only the ASCII letters `A`–`Z` match their lower-case forms). User information, a port (including an empty port, for example `https://blog.naver.com:/...`), a `%`, a trailing dot, and any other spelling of the host are rejected.
- The path must not contain `%2F` or `%5C` (in any letter case) and is read as written, without resolving `.` or `..`; the query must not contain `;`.
- The path and the query must decode to valid UTF-8. Every part of the query is checked, even a parameter that this URL does not use (for example `?x=%FF` rejects the whole URL).
- It must have one of the three single-article forms below. Other query parameters and the fragment are ignored, and parameter names are case-sensitive:
  - `/{blogId}/{logNo}`, optionally followed by `/`.
  - `/PostView.naver` or `/PostView.nhn` (no trailing `/`), with exactly one `blogId` and exactly one `logNo` parameter, in any order.
  - `/{blogId}`, optionally followed by `/`, with exactly one `logNo` parameter.
- The blog ID starts with a Unicode letter or number, contains only Unicode letters, Unicode numbers, `_`, and `-`, and has at most 64 Unicode code points. The article number is 1 to 20 ASCII digits and is not all zeros.

When the URL passes, both the stored job and the extraction worker use the normalized URL `https://blog.naver.com/{blogId}/{logNo}`: it always uses the desktop host; the blog ID is encoded as UTF-8, and every byte other than an ASCII letter, an ASCII digit, `-`, and `_` is written as `%` and two upper-case hexadecimal digits (for example `한글` becomes `%ED%95%9C%EA%B8%80`); the article number is kept as written, including leading zeros. The other spellings that the user sent (mobile host, letter case, surrounding whitespace, query parameters, fragment) are not stored; for example `https://m.blog.naver.com/user/12345/?from=share#photos` is stored as `https://blog.naver.com/user/12345`.

Responses:

| Status | Case | Body |
|--------|------|------|
| 202 | The job is accepted (newly created and dispatched, or, on a resend, already accepted or already completed; a job that a worker has claimed counts as accepted even if it failed afterwards, so query the job for its result) | `{"job_id": "uuid-string", "status": "processing"}`; the deadline of a regular job is the creation time plus 480 seconds |
| 400 | The body, the URL or `Idempotency-Key` is invalid | For an invalid body or key: `這次送出的內容無法處理，請重新整理頁面後再試一次。`; for an invalid URL (no `blog_url`, `null`, an empty string, only whitespace, or not meeting the rules above, including a URL with the right host that is not a single article, such as a blog home page): `請貼上單篇 Naver 部落格文章的網址。`; both messages are followed by `（錯誤代碼：N）` (the code table is described in "Request Body Format" above); in none of these cases is a job created, anything written to S3, a worker dispatched or any job operation called |
| 409 | The same key is already bound to a different job, or has already been used for another article | `這次送出與先前的請求衝突，請重新送出一次。` or `這次送出與先前另一篇文章的請求衝突，請重新送出一次。` |
| 500 | On a resend, the job has already failed (or expired) and no worker ever claimed it, or, on a first submission, the dispatch was definitely rejected and the job was marked failed | The failure message stored with the job; if there is none, `照片擷取失敗，請稍後再重新提交。` |
| 503 | The job service returned another error code; the dispatch outcome is unknown; or, on a resend (the same key already created a job earlier), the dispatch was definitely rejected (since backend 3.0.1). In the last two cases the job stays in processing, and sending the same key again dispatches it again | `服務暫時忙碌，請稍後再試一次。` |

Every body except the 202 is `{"error": "<message>"}`. If the job service itself ends with a function error (for example `EXTRACTION_FUNCTION_NAME` is not set), API Gateway returns 500; if the job service itself has no concurrency available (Lambda rejects the invocation), the code never runs and API Gateway returns 503 instead, not the busy message in the table above (see "`POST /api/photos` — Submit an Article URL" above). If the job service had already created a job before it failed, resending the same key returns the result of the original job and never creates a duplicate; the Web app does not resend automatically after a 500 (it resends with the same key only after a network error, a timeout, or a 502, 503 or 504), and a manual resubmission generates a new key, so a second job is created and the article is extracted again (an accepted trade-off).

**Flow**: the job service creates the job through `create` of `jobs.api` (`parser: "regular"`, deadline 480 seconds), then invokes the photo function named by the environment variable `EXTRACTION_FUNCTION_NAME` asynchronously with `InvocationType: Event`, once only and with AWS SDK retries turned off. The event is `{"_async_worker": true, "_worker_type": "photos", "job_id": <job ID>}` and **carries no URL**; the worker gets the URL from the job only when it claims the job later. Dispatch outcomes: status code 202 counts as confirmed; AWS returning 400, 403, 404 or 413 counts as a definite rejection: on a first submission it calls `reject_dispatch` (if the job has not been accepted yet, it is marked failed and the response is 500; if it has already been accepted, it is left as it is and the response is "accepted"); on a resend (the same key already created a job earlier) `reject_dispatch` is not called and the rejection is treated like an unknown outcome, so the job stays in processing and the response is 503 (since backend 3.0.1), because the earlier dispatch may already have been delivered (only its response was lost), and this one rejection cannot prove that the earlier one did not arrive; anything else (timeout, connection error, throttling, a function update in progress, a server error, a status other than 202) counts as an unknown outcome. `confirm_dispatch` is not called: a regular job counts as not accepted until a worker claims it. When `EXTRACTION_FUNCTION_NAME` is not set, the call ends with a function error after the request checks pass and before the job is created, and no job is created. The response carries only the CORS headers, not `Cache-Control`.

**Records** (one JSON line each, not affected by `DEBUG_MODE`; they contain no URL, function name, ARN or account ID):

- The job service prints `submit_rejected` (400, 409, and the 503 where the job service returned an error code; `reason` is `invalid_request`, `key_bound_to_other_job`, `key_used_for_other_article` or `job_service_rule_error`; the record of a 400 also carries `error_code` (the error code, an integer) and `error_meaning` (the plain-language meaning of the code), and the records of a 409 and a 503 do not) and `dispatch_failure` (when the dispatch was not confirmed; `failure_kind` is `rejected` or `outcome_unknown`, plus `error_type`, and `error_code` and `error_http_status` only for AWS errors), with the same event names and fields as Go; `dispatch_failure` is printed at the moment the dispatch fails (since backend 3.0.1, before `reject_dispatch`), so even when the call ends with an exception after `reject_dispatch` (for example an S3 `AccessDenied`), this line is already in the log; when the dispatch outcome is unknown, and when a resend's dispatch is definitely rejected (both answer 503), only `dispatch_failure` is printed and `submit_rejected` is not. They are written to the job service function's log group `/aws/lambda/<stack name>-python-jobs`.

**How API Gateway is wired**: `POST /api/photos` goes straight to the job service, and one submission holds one job service concurrency slot (the account limit is 10; the job service dispatches the extraction worker before it responds, and the worker holds another slot while it runs).

#### The Later Check of the Article URL

After claiming a job (see "Background Extraction (the Extraction Worker)" below), the extraction worker checks the URL stored in the job with the same function (`blog_url.normalize_blog_url`); the URL that the event carries is always ignored. The browser opens the normalized URL that the function returns (always the desktop host; the URL is not rewritten any other way). A URL submitted through this endpoint is already normalized, so it passes this check; the check stops jobs that were created before the shared URL rules (for example a blog home page URL that an earlier version accepted). If the check fails, the job becomes `failed`. A job progress query then returns HTTP 500, and `result` contains only `error`, whose value is `請貼上單篇 Naver 部落格文章的網址。`.

#### Background Extraction (the Extraction Worker)

After a submission, the job service invokes the photo function asynchronously to dispatch the `photos` worker (the event carries only `job_id`). The worker looks only at the event's `job_id` and always takes the URL from the job it claims. It reads and writes the job and stores its extraction log only through the job service function, and never reads or writes S3 itself. Each run does these steps in order:

1. **Claim**: calls the job service's `claim` with a newly generated claim token (a UUID). It continues only when it gets the job back. When the job does not exist, has already ended, was claimed by another claim token, has expired, or the job service refuses by its rules, the worker prints one `extraction_skipped` line (`reason` is `job_not_processing`, `already_claimed`, `job_expired` or `claim_refused` respectively), does not extract, and ends normally. When the job service has no concurrency left, or the call is definitely rejected (AWS returns 400, 403, 404 or 413, for example because of a missing permission or a function that does not exist), the worker does not claim again; it ends with an error so that Lambda delivers the event again. When the outcome is unknown (for example a function error or a timeout), it claims once more with the same claim token. When Lambda delivers the same event again, the claim returns `already_claimed`, so each job is extracted at most once: an article that runs out of memory no longer gets a second attempt and fails only when the job's deadline arrives (#125).
2. **Finishing deadline**: the earlier of the end of the invocation and the job's deadline, minus 20 seconds. The worker checks it twice: once the job is claimed, and again after the cleanup that runs before the browser starts. If it has already passed, the worker does not start the browser; it prints one `extraction_skipped` line (`finishing_deadline_passed`) and reports a timeout failure.
3. **Extract**: checks the URL, starts the browser, and extracts the image URLs. If the extraction has not returned by the finishing deadline, a background timer reports the timeout failure, stops the browser, and stores the log; the worker waits for it until at most 12 seconds after the finishing deadline, then makes it give up the remaining steps, so the next job in the same execution environment is not affected. Since backend 3.2.0:
   - The browser can reach only `naver.com`, `pstatic.net` and their subdomains. When the page heads for any other host (by redirect, script, iframe, image, WebSocket or WebRTC), the browser stops before it opens a connection. External widgets beside the article therefore do not load; the photos are not affected.
   - Only photos of this article are used. Naver takes an article that cannot be viewed to the post list; photos there do not count.
   - When no photo was obtained, `errors` holds the first message that applies: the article does not exist, `找不到這篇文章，可能已被刪除，或網址有誤。` ("the article cannot be found; it may have been deleted, or the URL is wrong"; the query returns HTTP 404); the article page was taken away from Naver, `文章頁面轉往 Naver 以外的網站，無法擷取照片。` ("the article page went to a site outside Naver; photos cannot be extracted"); the page is no longer this article (for example a private article), `無法讀取這篇文章，請確認網址是否正確，或稍後再試。` ("the article cannot be read; check the URL or try again later"); any other case is unchanged, for example `等待圖片元素超時` ("timed out waiting for image elements").
4. **Publish**: sends `complete` or `fail` with an asynchronous invocation (at most 2 attempts, each waiting at most 1 second); a result larger than 256 KiB is replaced by a small failure and one `result_too_large` line is printed. When Lambda does not accept the invocation, the worker stores its log first and then ends with an error.
5. **Store the log**: once the job is claimed, the worker always stores its extraction log through the job service (one attempt, at most 1 second to connect and 3 seconds for the answer); when storing fails, it only prints one `extraction_log_not_saved` line and the outcome is not affected.

These records, and the `job_service_call` line printed for every call to the job service, are written to the photo function's log group; see "Lambda Function Configuration" below. For the code-level details, see the docstring of `handle_extraction_worker` in [`src/extraction/naver.py`](../src/extraction/naver.py).

### `GET /api/jobs/{job_id}` — Query Job Progress

Answered directly by the job service function (`<stack name>-python-jobs`, entry point `job_service_app.lambda_handler`), not through the photo function. There is no request body; `job_id` is the `Idempotency-Key` of the submission (for both `POST /api/photos` and `POST /api/photos/agent`), and a missing `job_id` returns HTTP 400 (`缺少 job_id 參數`, "the job_id parameter is missing") without reading any S3 object. An expired job in processing is settled into `failed` first. Status codes: 200 (processing and completed; a completed job carries `result`), 404 (the job does not exist; or the job has failed because the article does not exist, see below), 500 (the job has failed for another reason, with the failure message in `result`; or the job data is malformed, which happens for both AI jobs and regular jobs, and the body then carries only `error`: `任務資料格式錯誤，無法查詢狀態。` ("the job data is malformed; the status cannot be queried")), 503 (settling an expired job keeps losing the race; try again later). For the cache header, see "Package Error Responses and Common Rules" below.

Response (completed, HTTP 200):

```json
{
  "job_id": "uuid-string",
  "status": "completed",
  "result": {
    "total_images": 10,
    "successful_downloads": 10,
    "failure_downloads": 0,
    "image_urls": [
      "https://postfiles.pstatic.net/...",
      "https://postfiles.pstatic.net/..."
    ],
    "errors": [],
    "elapsed_time": 15.23
  }
}
```

Response (the article does not exist, HTTP 404, since backend 3.2.0; the same for regular jobs and AI jobs):

```json
{
  "job_id": "uuid-string",
  "status": "failed",
  "result": {
    "total_images": 0,
    "successful_downloads": 0,
    "failure_downloads": 0,
    "image_urls": [],
    "errors": ["找不到這篇文章，可能已被刪除，或網址有誤。"],
    "failure_category": "article_not_found",
    "elapsed_time": 0.92
  },
  "error": "找不到這篇文章，可能已被刪除，或網址有誤。"
}
```

Tell the two kinds of 404 apart by `status`: when the article does not exist, the body has `status: "failed"` and `result`; the job has ended, and querying again gives the same answer. When the job does not exist, the body is only `{"error": "任務不存在"}` ("the job does not exist"). Resending such a job to `POST /api/photos` with the same `Idempotency-Key` returns HTTP 202, because a worker has already claimed the job, and does not extract the article again; querying the job afterwards still returns 404.

### Image Packaging: `POST /api/packages` and `GET /api/packages/{package_id}`

Both routes are answered directly by the packaging service function (`<stack name>-python-packager`, entry point `packager_app.lambda_handler`), not through the photo function. Caching is supported: a repeated request with the same job_id + indices returns the download link of the existing ZIP straight away.

#### Create a Package: `POST /api/packages`

```json
{
  "job_id": "uuid-string",
  "indices": [0, 2, 4]
}
```

`job_id` must be a non-empty string; a missing, empty or non-string value returns HTTP 400 (`缺少 job_id 參數`). `indices` is optional and, when omitted, all images are packaged; a malformed `indices` returns 400. The request body goes through the strict check in "Request Body Format" above and is rejected with HTTP 400 (`請求內容格式錯誤，請檢查輸入後再試一次。`) when it is not valid. Neither kind of 400 reads or writes S3 or calls any Lambda function. The job must be completed before it can be packaged, otherwise the response is 409. The response does not carry `Cache-Control`.

Response (new package, HTTP 202):

```json
{
  "package_id": "uuid-string",
  "status": "processing"
}
```

Response (cache hit, HTTP 200):

```json
{
  "package_id": "uuid-string",
  "status": "completed",
  "download_url": "https://s3...presigned-url",
  "file_count": 10,
  "file_size": 52428800
}
```

#### Query Package Progress: `GET /api/packages/{package_id}`

No request body. A missing `package_id` returns HTTP 400 (`缺少 package_id 參數`). For the cache header, see "Package Error Responses and Common Rules" below. Response (HTTP 200): while processing, only `package_id` and `status`; when completed, also `download_url`, `file_count` and `file_size` (same shape as the cache-hit response above); a failed package returns HTTP 500 with `package_id`, `status` and `error`; a package that does not exist returns 404.

#### Package Error Responses and Common Rules

- **Error responses**: the body is `{"error": "<message>"}`. 400: `job_id` or `package_id` is missing, empty or not a string, `indices` is malformed, or the request body is not valid; 404: the job or package does not exist; 409: the job is not finished or has failed, so it cannot be packaged; 500: the job data is malformed (for both AI jobs and regular jobs) and cannot be packaged, or the package failed (`GET /api/packages/{package_id}`); 503: the job service has no concurrency slot left, and the packaging service reports a retryable error with the message "打包服務忙碌中，請稍後再試。" (the packaging service is busy, try again later).
- **`Cache-Control`**: every response of the two `GET` routes (including 400 and error responses, except the 404 for an unknown route) carries `Cache-Control: no-store`, so progress and download links are not reused by browsers or intermediate caches. `POST /api/packages` and `POST /api/photos` do not carry it.
- **Unknown routes**: when a function receives a route the code does not recognize, it returns HTTP 404 (`未知的路徑: <path>`) and prints an `http_route_unknown` record. What the record means and how to query it is under "Records of unknown routes" in "Lambda Function Configuration" below.
- **Concurrency**: while `POST /api/packages` calls the job service, it holds 2 concurrency slots (the packaging service and the job service). When the job service has no slot, the answer is HTTP 503 with "打包服務忙碌中，請稍後再試。" (the packaging service is busy, try again later). When the packaging service or the job service itself has no slot for a request from API Gateway, the function does not run and API Gateway answers 503; the body and what the Web app does are in the section "API 路由一覽" (API routes) of [`infra/README.md`](../../../infra/README.md).

### Response Fields (photos)

The `result` returned by `GET /api/jobs/{job_id}` has the same fields for regular jobs and AI jobs, and both kinds of jobs follow three rules: photos are listed in the order they appear in the article; photos that point to the same URL count once; `total_images` equals `successful_downloads` plus `failure_downloads`.

| Field                         | Description                                      |
| ----------------------------- | ------------------------------------------------ |
| `job_id`                      | Job ID (used for polling)                        |
| `status`                      | Job status (`processing` / `completed` / `failed`) |
| `result.total_images`         | Total number of photos; equals `successful_downloads` plus `failure_downloads` |
| `result.successful_downloads` | Number of photos with a URL; equals the number of entries in `image_urls` |
| `result.failure_downloads`    | Number of photos that could not be obtained; the two kinds of jobs count it differently, see below the table |
| `result.image_urls`           | Photo URLs in article order, each URL listed once |
| `result.errors`               | List of error messages                           |
| `result.failure_category`     | Category of the failure; present only when the article does not exist, with the value `article_not_found` |
| `error`                       | Message for the user; present only when the article does not exist (HTTP 404), and the same sentence as in `result.errors` |
| `result.elapsed_time`         | Processing time (in seconds)                     |

How `failure_downloads` is counted:

- Regular jobs: the number of image elements in the article without a usable URL (since backend 3.0.7; earlier versions derived the counts from numbers in file names, which went wrong for file names with timestamps and could use up the photo function's memory, see #125).
- AI jobs: the number of photos the AI selected that failed verification. Images without a source, or whose URL is not an HTTPS URL on an approved image host, never become candidates and are not counted at all.

## CI/CD (GitHub Actions)

- **Backend CI** (`.github/workflows/backend-ci.yml`): Runs when `apps/backend/**`, `contracts/job/**` (job cases and job service operation examples shared by the Python and Go backends, the article URL cases `blog_urls.json` shared by Python, Go, and the Web app, and the submission error codes `submission_request_errors.json` shared by the Python and Go backends; Web CI also runs when this folder changes), the photo-resources template (`infra/photo-resources.yaml`), its two parameter files (production and test), `infra/contract/shared/**`, the `infra/contract` root package (`infra/contract/*.go`, `go.mod`, `go.sum`), the workflow file itself (`.github/workflows/backend-ci.yml`), the cfn-lint action (`.github/actions/setup-cfn-lint/**`), or the Dev Container's `.devcontainer/Dockerfile` change. It has five jobs. A new push to a pull request cancels that pull request's run still in progress; runs for pushes to `main` and manual runs are independent and never cancelled:
  - `lint`: read-only Ruff lint + format checks (ruff is installed with uv at the version locked in `uv.lock`; checkout keeps no credentials). It checks the latest commit of the pull request branch. Any issue fails the job, whatever triggered it. On pull requests from this repository, `lint-autofix` then fixes the issues and pushes the fix back; that commit runs CI again, and the pull request turns green once the new run passes. `push`, manual runs, and pull requests from forks have no automatic fix, so fix the issues locally and push again. These CI workflows use path filters, and a workflow that is not triggered leaves its required checks pending forever, so setting their jobs as required status checks in branch protection is not recommended for now (see the workflow overview section (「workflow 一覽」) of [`infra/README.md`](../../../infra/README.md)).
  - `lint-autofix`: runs only on pull requests from this repository when `lint` found issues (a fork's pull request cannot get the GitHub App's private key, so fixes cannot be pushed back to the fork). It checks out and pushes back with the GitHub App's installation token (`GITHUB_TOKEN` is read-only), so the commit it pushes triggers CI like a normal push, and the fix commit's author is the App's bot (for the App and repo settings, see the 「GitHub App 與 repo 設定」 section of [`infra/README.md`](../../../infra/README.md)). It applies only Ruff's safe fixes (`ruff check --fix`, without `--unsafe-fixes`) and `ruff format`, then checks again and confirms that only tracked `.py` files under `apps/backend` changed; it commits the changes back to the PR branch only if both checks pass. If issues remain or any other file changed, it pushes nothing and fails so a person can fix them locally. It queues with the `format-autofix` jobs of Backend Go CI, Web CI, and Infra CI (they share one concurrency group), so when several find issues at the same time, none of the pushes is rejected because of another.
  - `test`: installs the dependencies locked in `uv.lock` with `uv sync --locked`, then runs the Python unit tests; it fails when `uv.lock` and `pyproject.toml` disagree.
  - `templates`: `cfn-lint` on the photo-resources template plus the root package, `shared`, and `platform` contract tests in `infra/contract`, as a gate before anything reaches production.
  - `image`: builds the Python image with the same flags as Backend CD (provenance and SBOM off, `linux/amd64`). It only builds, never pushes, and has no AWS permissions, so Dockerfile or dependency problems show up on the pull request.
- **Backend CD** (`.github/workflows/backend-cd.yml`): Triggered through `workflow_run` after Backend CI succeeds. All three jobs only handle commits that this repository pushed to `main`: CI must have succeeded, the trigger must be a `push`, the source repository must be this repository (not a fork), the branch must be `main`, and the checked-out commit must be an ancestor of `origin/main`, otherwise the job fails.
  1. **build** (only `contents: read`, no AWS permissions): reads `project.version` from `apps/backend/pyproject.toml` to form the `backend-v<semver>` tag; if that tag already exists, it skips the run and prints a notice (see **Release flow** below); builds the Docker image and stores it as an artifact (kept for 1 day).
  2. **deploy** (`environment: production`, the only job that can request an OIDC token): loads the image built by `build`, pushes it to the production ECR repository with the tag `<version>-<first 12 characters of the commit>`, then updates `prod-photo-resources` using the image digest, the parameter files in `infra/params/`, and the production CloudFormation execution role. The API Gateway stack is not updated here; Platform CD deploys it. This job installs no packages and runs no scripts from the commit.
  3. **release** (only `contents: write`): collects the commits since the previous tag; uses that commit list as the release notes (rewritten after the release with the `release-notes` skill); creates the git tag `backend-v<semver>` on the deployed commit and publishes the GitHub Release.

**GitHub settings**: the `production` environment (deployment branches limited to `main`) holds the secret `AWS_ACCOUNT_ID`; the region (`ap-northeast-1`) is passed by `backend-cd.yml` and is not read from an environment variable. Backend CD no longer uses any AWS keys.

**Release flow**: in `apps/backend`, run `uv version --bump patch` (or `minor`, `major`), which updates both `project.version` in `pyproject.toml` and the project version recorded in `uv.lock` (changing only `pyproject.toml` makes CI's `uv sync --locked` fail; if you edit the version by hand, run `uv lock` afterwards) → merge to main through a PR → Backend CI passes → Backend CD deploys and creates the `backend-v<version>` release. Any change to the code, the photo-resources template or its production parameter file (`infra/params/prod-photo-resources.json`) needs a version bump; without one, Backend CD skips the deployment and prints a notice listing the changes that are not deployed yet. A change to the API Gateway template or its production parameter file (`infra/params/prod-api-gateway.json`) needs a bump of `infra/platform/VERSION` instead; Platform CD deploys it. Both CD workflows apply only the production parameter files; a change to a test parameter file only (`infra/params/test-*.json`) is applied to the test environment with Deploy Test after it is merged to `main`, and needs no version bump.

## Lambda Function Configuration

The functions' memory, timeout, environment variables and execution role permissions are all managed by `infra/photo-resources.yaml`, and every deployment applies the template's values. Do not change them in the console or with `aws lambda update-function-configuration`; the next deployment will overwrite the change. To adjust a setting, edit the template, review it in a PR, and deploy it with a backend version bump.

The same template creates three Lambda functions in each environment. They share one container image and each has its own execution role and log group:

| Function | Entry point | Responsibility | Log group |
|----------|-------------|----------------|-----------|
| Photo function (the original function) | `app.lambda_handler` (the image's default entry point) | Only runs the extraction worker (it runs only `photos` and ignores a `package` worker event; the worker claims jobs, publishes results and stores its log through the job service function and does not read or write `jobs/`); it serves no API route, and ignores every event other than an extraction worker event by printing one `event_ignored` line; does not call the packaging service; its only environment variables are `DEBUG_MODE` (production only) and `JOB_SERVICE_FUNCTION_NAME`, its managed policy only allows invoking the job service (Sid `LambdaJobServiceInvoke`), it has no S3 permission at all (neither `jobs/*` nor `packages/*`), no `S3_BUCKET_NAME` or `IMAGE_HOSTS`, and it exports no function ARN | Unchanged |
| Packaging service function `<stack name>-python-packager` (`prod-photo-resources-python-packager` in production) | `packager_app.lambda_handler` (the template swaps the entry point with `ImageConfig.Command`) | The entry logic of packaging and the package worker; reads jobs through the job service function; answers API Gateway's `POST /api/packages` and `GET /api/packages/{package_id}`; has the S3 permission on `packages/*`, `IMAGE_HOSTS` and `JOB_SERVICE_FUNCTION_NAME` | `/aws/lambda/<stack name>-python-packager` |
| Job service function `<stack name>-python-jobs` (`prod-photo-resources-python-jobs` in production) | `job_service_app.lambda_handler` (the template swaps the entry point with `ImageConfig.Command`) | Reads jobs and settles expired jobs, answering `get_packageable` and five write operations (`create`, `confirm_dispatch`, `reject_dispatch`, `claim`, `save_extraction_log`) over synchronous invocations and receiving `complete` and `fail` over asynchronous invocations (Go uses six of them; the photo function's extraction worker uses `claim`, `complete`, `fail` and `save_extraction_log`; `create` with `parser: "regular"` is used by the `POST /api/photos` submission entry), and also API Gateway's `POST /api/photos` (regular job submission) and `GET /api/jobs/{job_id}`; has no background worker; the only function it invokes is the photo function of the same stack (Sid `LambdaExtractionInvoke`; only `POST /api/photos` uses it, to dispatch the extraction worker with an asynchronous invocation), and it cannot invoke the packaging service or the Go function; has only the S3 read and write permission on `jobs/*`, no permission on `packages/*`, and no `IMAGE_HOSTS` | `/aws/lambda/<stack name>-python-jobs` |

The photo function and the packaging service function use the same memory and timeout, but different ephemeral storage:

- **Memory**: 2048 MB
- **Timeout**: 120 seconds
- **Ephemeral storage**: 512 MB for the photo function, 2048 MB for the packaging service function
- **Runtime**: Container Image

The job service function's settings:

- **Memory**: 1024 MB
- **Timeout**: 10 seconds
- **Ephemeral storage**: 512 MB
- **Runtime**: Container Image

Notes on the packaging service and the job service:

- **`S3_BUCKET_NAME`**: an environment variable of the job service function and of the packaging service function (the photo function does not have it, because it does not read or write any S3 object). Its value is the name of the photo bucket, which the template imports from the photo storage stack. When it is not set or is an empty string, these two functions fail while loading, the log shows `S3_BUCKET_NAME 未設定` ("not set"), no bucket is read or written, and the API returns 500 (inferred, not measured); the code has no default bucket name. To find out how to detect and recover from this, see the section 「任務服務或打包服務無法啟動」 in [infra/README.md](../../../infra/README.md).
- **`JOB_SERVICE_FUNCTION_NAME`**: an environment variable of the packaging service function and of the photo function (the job service function itself does not have it). Its value is the name of the job service function, supplied by the template; both functions use it to find the job service, and both are allowed to invoke it (Sid `LambdaJobServiceInvoke`, one in the packaging service's role and one in the photo function's role). When it is not set or is an empty string on the packaging service, a packaging request ends with an unhandled error (the API returns 500), and the package worker marks the package as failed; on the photo function, the extraction worker's claim ends with an error (`RuntimeError`), and the job fails with a timeout only when its deadline arrives.
- **`EXTRACTION_FUNCTION_NAME`**: an environment variable of the job service function (only the job service function has it). Its value is the name of the photo function, supplied by the template (built from names, not from `Ref` or `Fn::GetAtt` pointing at the photo function, because the photo function references the job service, and references in both directions would make the two functions depend on each other); the job service uses it to dispatch the extraction worker, and is allowed to invoke it (Sid `LambdaExtractionInvoke`, two ARNs: without a version and with `:*` added). When it is not set or is an empty string, `POST /api/photos` ends with a function error after the request checks pass, and no job is created.
- **Job service logs**: the job service function writes to its own log group, `/aws/lambda/<stack name>-python-jobs`, not to the log group of the photo function or the packaging service function. On the packaging path, the write that settles an expired job is performed by the job service, so the packaging service's log does not show it.
- **`IMAGE_HOSTS`**: set only on the packaging service function (the three approved image hosts); the photo function does not have this environment variable. The image host check runs in the package worker, so only the packaging service function needs it.
- **Records of blocked image hosts**: when the package worker finds an image URL whose host is not in the approved host list (`IMAGE_HOSTS`), it prints one JSON line `{"event": "image_host_blocked", ...}`. This record is written to the log group of the **packaging service function**, `/aws/lambda/<stack name>-python-packager`, not to the photo function's log group. When you query with CloudWatch Logs Insights, select the packaging service's log group and filter with `event = "image_host_blocked"`.
- **Records of ignored worker events**: when a background event's type is outside the types that a function handles (for example, the photo function receiving an event whose `_worker_type` is `package`), or the type is one it handles but the module that handles it is not loaded, the function does not run the event. Instead it prints one JSON line `{"event": "worker_event_ignored", "reason": ..., "worker_type": ..., "accepted_types": [...]}`. The event's `job_id` or `package_id` is included only when it is a string. `reason` has three values: `invalid_type` means the event's `_worker_type` is not a string (the record's `worker_type` is `null`), so the function cannot tell what kind of work it is; `not_accepted` means the type is a string, but this function does not handle that type; `not_registered` means this function handles the type, but the module that handles it is not loaded (for example, an import was forgotten at the entry point). `accepted_types` lists the types this function handles (`["photos"]` for the photo function, `["package"]` for the packaging service function). This record is not affected by `DEBUG_MODE`. **Each function writes to its own log group**: the photo function's records go to the photo function's log group, and the packaging service function's records go to `/aws/lambda/<stack name>-python-packager`, so the log group tells you which function ignored the event. When you query with CloudWatch Logs Insights, select the matching log group and filter with `event = "worker_event_ignored"`.
- **Records of ignored events, `event_ignored`** (since backend 3.0.2): when the photo function receives an event that is not an extraction worker event (an API Gateway HTTP event, an event that is not a JSON object, or an event sent by a direct call or a configuration mistake), or when the packaging service receives an event that does not belong to it (neither a worker event nor an API Gateway HTTP event, for example an internal request that carries `op`), it neither handles nor answers it (it returns `None`) and prints only one JSON line `{"event": "event_ignored", "reason": ...}`: `reason` is `not_a_worker_event` for the photo function and `unsupported_event` for the packaging service. The record contains nothing from the event (the event may carry a user's URL), is not affected by `DEBUG_MODE`, is written to each function's own log group, and is filtered in CloudWatch Logs Insights with `event = "event_ignored"`. API Gateway sends no route to the photo function, so a record in the photo function's log group means someone called it directly or something is misconfigured.
- **Records of unknown routes**: when the job service function or the packaging service function receives an API Gateway request whose `routeKey` is not in the code's route table, it returns HTTP 404 and prints one JSON line `{"event": "http_route_unknown", "route_key": ...}`. API Gateway only sends the routes the template sets up, so this record means the route names in the template and in the code do not match; a 404 does not reach error monitoring, so this record is the only clue. The record goes to the log group of the function that answered the request (`/aws/lambda/<stack name>-python-jobs` for the job service, `/aws/lambda/<stack name>-python-packager` for the packaging service); when you query with CloudWatch Logs Insights, filter with `event = "http_route_unknown"`. This record is not affected by `DEBUG_MODE`.
- **`job_service_call` records**: every call that the packaging service or the photo function's extraction worker makes to the job service prints one JSON line `{"event": "job_service_call", "op": ..., "job_id": ..., "outcome": ..., "duration_ms": ...}` (an AWS error that carries an error code or an HTTP status also has `error_code` and `error_http_status`; an asynchronous invocation that Lambda answers with a status other than 202 is not an AWS error and has neither), with the same fields and `outcome` values as the Go client. `outcome` is `ok`, `queued` (an asynchronous invocation was queued), the error code that the job service returned, the class of the failed call (for example `throttled`, `timeout` or `unknown_error_code`), or `request_too_large` when the request was too large and was not sent. This record is not affected by `DEBUG_MODE`, is written to the log group of the calling function (the photo function or the packaging service function), and contains no URL, claim token, result content or function name. Filter with `event = "job_service_call"` in CloudWatch Logs Insights to measure the round-trip time of each operation.
- **Records of the extraction worker** (since backend 2.5.0, written to the photo function's log group, not affected by `DEBUG_MODE`): `extraction_skipped` (nothing was extracted; `reason` is `job_not_processing`, `already_claimed`, `job_expired`, `claim_refused` (with an extra `error_code`) or `finishing_deadline_passed`), `extraction_rejected` (the URL in the job is not acceptable), `result_too_large` (the result is over 256 KiB and a small failure is sent instead), `extraction_log_not_saved` (the extraction log could not be stored through the job service; only recorded, the outcome is not affected; it has an `error_type` field), `extraction_resources` (one line before the browser starts and one after it closes, with `phase` set to `start` and `end`; it records the size of the files this cleanup removed, `removed_bytes`, the number of core dump files it removed, `removed_core_dumps` (since backend 3.2.1), the number of processes it stopped, `stopped_processes`, and the used space, free space and largest entries of the temporary directory after the cleanup; outside Lambda it leaves other programs' files alone and `largest_tmp_entries` is an empty array), and `extraction_navigation_blocked` (since backend 3.2.0; the browser was stopped from opening a page outside the approved domains; at most one line per extraction, and none when only images or scripts were blocked; `main_frame` is `true` when the whole article page was leaving Naver and `false` when it was only an iframe in the page, such as a sidebar widget; `hosts` lists the blocked host names, at most 5, without any other part of the URL). Filter each with `event`.
- **Output of `DEBUG_MODE`** (since backend 3.0.1): when the environment variable `DEBUG_MODE` has a value, debug messages (starting with `[DEBUG]`) are printed to standard output, which is CloudWatch; all three Python functions have it on in production, so debug messages do not record request contents (body, headers, account ID, the user's IP, the URL the user sent). The photo function records only one event-summary line per invocation (starting with "事件摘要："): for a background worker event, the type and the `job_id` and `package_id` (only when they are strings); for an API Gateway request, only the HTTP method and the path; for any other event, only its type name. The job service and the packaging service print neither the event nor the body when they check the request contents. When the extraction opens the article page it writes only "正在開啟文章頁面" (opening the article page) and does not record the article URL (photo URLs are still recorded). After photos appear on the page, it records how many were read and how many others were skipped because they carry no visible marker (since backend 3.2.1), which helps to find photos that were missed. The meaning of `DEBUG_MODE` itself has not changed, only what is recorded; the JSON records above are still not affected by it.
- **Concurrency**: the account's Lambda concurrency limit is shared by all functions. One `POST /api/photos` submission holds 1 job service slot (the worker holds another while it runs). When the job service itself has no slot, the error is answered by API Gateway as an HTTP 503, not by the job service's own busy message "服務暫時忙碌，請稍後再試一次。" (the service is busy, try again later); see the section "API 路由一覽" of [`infra/README.md`](../../../infra/README.md) for the details. While one `POST /api/packages` request calls the job service, the packaging service waits for the job service and the job service runs, so 2 slots are held; the package worker also calls the job service once when it starts. When the job service has no slot left and the call is refused, the packaging service reports a retryable `unavailable`, and `POST /api/packages` returns HTTP 503 with "打包服務忙碌中，請稍後再試。" (the packaging service is busy, try again later); the package worker marks the package as failed (with the same message) without downloading any image, and the user simply packages again. The photo function's extraction worker also calls the job service for every job: one synchronous `claim`, one synchronous `save_extraction_log`, and one asynchronous `complete` or `fail`; these share the job service's concurrency with the polling of `GET /api/jobs/{job_id}`, and when `claim` is throttled the worker ends with an error so that Lambda delivers the event again.

## Notes

1. Image extraction (`POST /api/photos` and `GET /api/jobs/{job_id}`) only returns image URLs and does not download images; the packaging service (`POST /api/packages` and `GET /api/packages/{package_id}`) really downloads the images and packs them into a ZIP
2. Uses a Chromium browser for web operations, which consumes more memory
3. Processing time depends on the number of images in the article
4. Job records in S3 are automatically expired and cleaned up after 1 day
