# Naver Blog Image Downloader Lambda

[繁體中文](README_zh-TW.md)

A utility API deployed on AWS Lambda with a modular routing architecture. Currently it extracts high-quality image URLs from Naver Blog articles. Uses **API Gateway v2 (HTTP API)** + **async polling** architecture. The API has five routes: `POST /api/photos` (submit an article URL; the photo function forwards the request unchanged to the job service), `POST /api/photos/agent` (AI parsing, answered by the Go function and not part of this backend), `GET /api/jobs/{job_id}` (query job progress), and `POST /api/packages` and `GET /api/packages/{package_id}` (package images and query packaging progress); see "API Usage" and "Deployment" below.

Since backend 3.0.0 (change `04-forward-photo-submissions-to-job-service`, a major version), `POST /api/photos` no longer accepts `action`. The photo function only forwards the whole API Gateway event, unchanged and synchronously, to the job service, which checks the request, creates the job and answers (the body may contain only `blog_url`, and the `Idempotency-Key` header is required). It no longer handles the four actions `download`, `status`, `package` and `package_status`, no longer calls the packaging service, and no longer reads or writes `jobs/`. Job progress and packaging go only through `GET /api/jobs/{job_id}`, `POST /api/packages` and `GET /api/packages/{package_id}` (which is what Web 1.9.0 and later use). The photo function now has two jobs: forwarding `POST /api/photos`, and running the extraction worker.

Background: since backend 2.4.1, the code of the job service function can accept regular jobs (`POST /api/photos`, `parser: "regular"` in `create` and `claim`, `save_extraction_log`, and dispatching the photo function's extraction worker). Since backend 2.5.0, the photo function's extraction worker claims jobs, publishes results, and stores its extraction log through the job service (it no longer reads or writes `jobs/` in S3 itself), and each job is extracted at most once; see "Background Extraction (the Extraction Worker)" below. **API Gateway's `POST /api/photos` still goes to the photo function**: pointing it at the job service is change `05-point-photo-route-at-job-service`, and taking back the permissions and the forwarding that the photo function no longer needs is change `06-retire-photo-function-routes`.

## Project Structure

```text
.
├── src/                        # Source code
│   ├── app.py                  #   Photo function (original function) entry point: background events go to workers (only the types this entry owns), others are routed by path (imports routes.photos to register @route); once a route is found, the body is not read and the event goes to the route unchanged; the debug output records only one event-summary line, not the event itself (since backend 3.0.1)
│   ├── packager_app.py         #   Packaging service function entry point: background events go to workers (only package), HTTP events go to routes/packages.py, others go to the internal API in packager/api.py
│   ├── job_service_app.py      #   Job service function entry point: HTTP events go to routes/jobs.py (GET /api/jobs/{job_id}, and the regular-job submission of POST /api/photos, which the photo function forwards since backend 3.0.0), others go to the internal API in jobs/api.py (get / get_packageable for reading, plus seven write operations: Go uses six of them, the photo function's extraction worker uses claim / complete / fail / save_extraction_log, and create with parser regular is used by the submission entry), no background worker
│   ├── router.py               #   Lightweight router (@route decorator; is_http_api_event recognizes API Gateway HTTP events, path_parameter reads path parameters)
│   ├── workers.py              #   Background workers: @worker registration, dispatch by the types an entry owns, invoke_async self-invocation, invoke_sync call to another function, invoke_async_by_name asynchronous call to a function by name (ServiceCallFailure classifies call failures)
│   ├── request_body.py         #   Strict request-body check (read_request_body, MALFORMED_BODY_MESSAGE), shared by the job service's POST /api/photos and the packaging service's POST /api/packages (the photo function does not read the body and does not load it; the module logs neither the event nor the request contents and imports only the standard library)
│   ├── routes/                 #   Route layer: request parsing, required-field checks, HTTP responses (the photo function's route only forwards and does not parse the request)
│   │   ├── __init__.py         #     Package description; imports no submodule, each entry point imports the route modules it needs
│   │   ├── photos.py           #     POST /api/photos — forwards the event unchanged and synchronously to the job service, returns its response unchanged, prints one submission_forward line per forward (loaded by the photo function)
│   │   ├── jobs.py             #     GET /api/jobs/{job_id} and POST /api/photos (regular job submission, forwarded by the photo function), handled through a routeKey table (loaded by the job service)
│   │   ├── job_responses.py    #     Response mapping for job progress (loaded by the job service)
│   │   ├── packages.py         #     POST /api/packages and GET /api/packages/{package_id}, handled through a routeKey table (loaded by the packaging service)
│   │   └── package_responses.py #    Response mapping and status-code table for packaging internal API results (loaded by the packaging service)
│   ├── jobs/                   #   Job service
│   │   ├── __init__.py         #     Package description
│   │   ├── api.py              #     Internal API of the job service: fixed result shapes and error codes of nine operations (get / get_packageable read, create / confirm_dispatch / reject_dispatch / claim / complete / fail / save_extraction_log write); the parser of create and claim accepts ai and regular
│   │   ├── client.py           #     Client the packaging service and the extraction worker use to call the job service (reads JOB_SERVICE_FUNCTION_NAME; get_packageable / claim / save_extraction_log call through workers.invoke_sync, complete / fail call asynchronously through workers.invoke_async_by_name; every call prints one job_service_call line)
│   │   ├── errors.py           #     The nine job-rule exceptions (imports only the standard library; shared by the job service and the client)
│   │   ├── repository.py       #     Reads and writes job documents and extraction logs (where and how, no rules)
│   │   ├── service.py          #     Job rules: create and submit, claim, AI expiry convergence, packageability, write back results and logs
│   │   └── submission.py       #     Submission flow of regular jobs: create the job, dispatch the extraction worker, print dispatch_failure when a dispatch is not confirmed (called by the job service's POST /api/photos)
│   ├── extraction/             #   Image extraction
│   │   ├── __init__.py         #     Package description
│   │   └── naver.py            #     Naver Blog extraction (Playwright, dedup, sort) and the photos worker (claims jobs, publishes results and stores its log through the job service)
│   ├── packager/               #   Packaging service
│   │   ├── __init__.py         #     Package marker (empty file)
│   │   ├── api.py              #     Internal API of the packaging service: fixed result shapes and error codes of request_package / get_package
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
│   ├── data_models.py          #   JobStatus / PackageStatus enums, JobServiceOperation (nine operations) / JobServiceErrorCode / JobSubmissionNext enums of the job service internal API, CallFailureKind enum for call-failure classification, PackagerOperation / PackagerErrorCode enums of the packaging service internal API, DownloadResult dataclass
│   ├── helper.py               #   Helper functions (time, debug output, log collection)
│   └── response_builder.py     #   HTTP response builder (with CORS headers; the extra_headers argument of build_response lets a route add headers for that one response only, such as Cache-Control)
├── tests/                      # Tests
│   ├── build_config_support.py #   Shared helpers for the build-config guard tests
│   ├── flow_fakes.py           #   Fakes for flow tests (in-memory S3, Lambda with synchronous calls, extraction, image download)
│   ├── flow_wiring.py          #   Wiring for flow tests (connects the fakes to backend modules and routes calls to the photo function, packaging service and job service entries)
│   ├── test_*.py               #   unittest tests (including test_architecture_boundaries.py, the boundary guard)
│   └── api.http                #   REST Client API test file (examples for the five routes: notes for POST /api/photos and POST /api/photos/agent, GET /api/jobs/{job_id}, POST /api/packages, GET /api/packages/{package_id})
├── Dockerfile                  # Container image definition (base mcr.microsoft.com/playwright/python:v1.65.3-noble, Python 3.12)
├── .python-version             # Python version (3.12) shared by local development, CI and the image
├── pyproject.toml              # Backend version, dependencies (runtime and dev group), uv version and Ruff settings
└── uv.lock                     # Locked dependency versions (generated by uv lock; do not edit by hand)
```

> The shared job cases `contracts/job/cases.json`, the request and response examples of the job service write operations `contracts/job/operations.json` (both shared by the Python and Go backends), and the article URL cases `contracts/job/blog_urls.json` (shared by the Python backend, the Go backend, and the Web app) live at the repo root, not in this folder; see [`contracts/job/README.md`](../../../contracts/job/README.md).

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

**Do not put AWS keys in `.env`.** Deployment now goes entirely through CloudFormation and GitHub OIDC, so no deployment keys are needed on your machine. The environment variables the Lambda functions use at runtime (`S3_BUCKET_NAME`, `DEBUG_MODE`, `PACKAGER_FUNCTION_NAME`, `JOB_SERVICE_FUNCTION_NAME`, and so on, where `JOB_SERVICE_FUNCTION_NAME` is set only on the photo function and the packaging service function: the photo function uses it to forward `POST /api/photos` and to call the job operations of the extraction worker, and the packaging service uses it to read jobs; since backend 3.0.0 the photo function no longer calls the packaging service, so nothing uses `PACKAGER_FUNCTION_NAME`, and the template keeps it for now until change `06-retire-photo-function-routes` takes it away; plus `IMAGE_HOSTS`, which is set only on the packaging service function, and `EXTRACTION_FUNCTION_NAME`, which is set only on the job service function) are set by `infra/photo-resources.yaml`, not by this file.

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

For rollback, emergency procedures and the pre-release checklist, see the sections "Rollback and emergency procedures" (回復與緊急程序) and "Release checklist" (發版檢查清單) in [`infra/README.md`](../../../infra/README.md), which is written in Traditional Chinese.

> The packaging service function goes live in three pull requests, in order: first add the packaging service function (done, no version bump), then make the photo function forward packaging to it (done, backend 2.1.1, deployed to production on 2026-12-11), and finally make the photo function give up its `packages/*` permissions and `IMAGE_HOSTS` and stop running the package worker (done, backend 2.1.2, deployed to production on 2026-12-11). The plan was to merge the third pull request at least 6 hours after the second one's production deployment, so that packaging worker events queued for the photo function before the deployment would be processed first; the owner decided to merge it earlier, and after the merge we confirmed that no package in production was stuck in `processing`. For the steps and the rollback order, see the section "打包服務拆分的部署順序" (deployment order of the packaging service split) in [`infra/README.md`](../../../infra/README.md).

> The job service function goes live in two pull requests, in order. The first adds the job service function and makes the packaging service read jobs through it (done, backend 2.2.2, deployed to production on 2026-12-15; the packaging service role still kept its read and write permissions on `jobs/*` at that point). The second is merged only after the first has been deployed to production and confirmed, and takes the `jobs/*` permissions away from the packaging service role (done, backend 2.2.3, deployed to production on 2026-12-15). The packaging service now reads jobs only through the job service, and its role has no permission on `jobs/*`. For the steps, the change-set preview and the rollback order, see the section "任務服務拆分的部署順序（兩個 PR）" (deployment order of the job service split, two pull requests) in [`infra/README.md`](../../../infra/README.md).

> The three resource routes (`GET /api/jobs/{job_id}`, `POST /api/packages` and `GET /api/packages/{package_id}`) also went live in two pull requests, in order (both live since 2026-12-16: `backend-v2.3.0` and `platform-v1.3.0`), and **the order is backend first, platform second; it must not be reversed**. The first pull request is backend 2.3.0: all three functions switch to the new image, and the new code can answer the new routes, but API Gateway does not have these routes yet. Only after Backend CD has deployed successfully is the second pull request (platform 1.3.0) merged; it adds the three routes and their invoke permissions to API Gateway and adds `GET` to the CORS allowed methods. If the order is reversed, the new routes hit the old code: the old job service and packaging service treat the HTTP event as an unrecognized internal request and return a `bad_request` object without a `statusCode`, which API Gateway sends out as the content of an HTTP 200 (not a 404). Once platform 1.3.0 is live, the image of `prod-photo-resources` can be rolled back no further than `backend-v2.3.0`; to go back further, roll back the platform first.

> The job service accepting regular jobs (change `02-accept-regular-jobs-in-job-service`, backend 2.4.1) is a single pull request with no required order, because none of the new capabilities had a caller yet at 2.4.1 (since backend 3.0.0, the photo function forwards `POST /api/photos` to the submission entry of the job service). The template changes in only two places: the job service role gains permission to invoke the photo function (Sid `LambdaExtractionInvoke`), and the job service function gains the environment variable `EXTRACTION_FUNCTION_NAME`; everything else is code. The API Gateway template (`infra/platform/api-gateway.yaml`) is unchanged. Switching the photo function's extraction worker to the job service is change `03-move-extraction-worker-to-job-service` (backend 2.5.0, see the next paragraph); the API Gateway route switch (change `05-point-photo-route-at-job-service`) is not done yet. For the steps and the change-set preview, see [`infra/README.md`](../../../infra/README.md).

> Moving the extraction worker to the job service (change `03-move-extraction-worker-to-job-service`, backend 2.5.0) is a single pull request, rehearsed and released on its own. The template changes in only two places: the photo function's role gains permission to invoke the job service (Sid `LambdaJobServiceInvoke`), and the photo function gains the environment variable `JOB_SERVICE_FUNCTION_NAME`; everything else is code. The photo function's S3 permission on `jobs/*` stays until change `06-retire-photo-function-routes`, because the old submission and status query still read and write `jobs/` inside the photo function, and an old worker that is still running at deployment time also writes `jobs/` directly. To roll back, revert this pull request and set the backend version to a patch newer than the latest `backend-v*` tag (with no later release, run `uv version 2.5.1` in `apps/backend`; after the revert the file says 2.4.1, so do not use `uv version --bump patch`): the old worker reads and writes `jobs/` directly and the S3 permission is still there, so rolling back is safe. For the steps and the change-set preview, see the section "擷取 worker 改經任務服務的部署" (moving the extraction worker to the job service) in [`infra/README.md`](../../../infra/README.md).

> The photo function forwarding submissions and the removal of the old actions (change `04-forward-photo-submissions-to-job-service`, backend 3.0.0, a major version) is also a single pull request, and **the template does not change**: only the three functions switch to a new image, and the photo function's S3 permission (`jobs/*`), `PACKAGER_FUNCTION_NAME` and permission to invoke the packaging service all stay for now, until change `06-retire-photo-function-routes` takes them away. The breaking change of the API is that `POST /api/photos` no longer accepts `action`, so before merging, the `legacy_action_request` record is used to confirm that the old pages are gone (in the photo function's production log group, counted per UTC day: at least 3 days after 03 went live, and 0 records for each of the last 3 days in a row; if not, do not merge and check again the next day, and report to the owner if it still fails 14 days after 03 went live; the daily counts are recorded under task 2.2 in change 04's `tasks.md`, and the full procedure is in "照片函式轉送提交的部署" in `infra/README.md`). To roll back, revert this pull request and set the backend version to a patch newer than the latest `backend-v*` tag (with no later release, run `uv version 3.0.1` in `apps/backend`; after the revert the file says 2.5.0, so do not use `uv version --bump patch`): `action` comes back, and regular jobs created by the job service (`parser: "regular"`, deadline 480 seconds) can still be read by the old `status`; once change `05-point-photo-route-at-job-service` is deployed, API Gateway points straight at the job service, and rolling back Python does not bring `action` back. The Web app must not go back before `web-v1.9.0`. For the steps, the merge gate and the rollback floor, see the sections "照片函式轉送提交的部署" (deployment of the photo function forwarding submissions) and "回復的下限" (rollback floor) in [`infra/README.md`](../../../infra/README.md).

## API Usage

The API has five routes. Since backend 3.0.0, `POST /api/photos` no longer accepts `action`. The sections below describe the request and response of each route in turn.

| Route | Answered by | Purpose |
|-------|-------------|---------|
| `POST /api/photos` | The photo function (`app.lambda_handler`) receives it, forwards the whole API Gateway event unchanged and synchronously to the job service, and returns the job service's response | Submit a Naver Blog article URL and create a regular job; the body contains only `blog_url`, and the `Idempotency-Key` header is required |
| `POST /api/photos/agent` | The Go function (not part of this backend; see [`apps/backend-go/README.md`](../../backend-go/README.md)) | Submit a Naver Blog article URL and create an AI parsing job; the request format is the same as `POST /api/photos` |
| `GET /api/jobs/{job_id}` | The job service function (`job_service_app.lambda_handler`) | Query job progress (the same for regular jobs and AI jobs) |
| `POST /api/packages` | The packaging service function (`packager_app.lambda_handler`) | Package the images of a completed job into a ZIP |
| `GET /api/packages/{package_id}` | The packaging service function | Query packaging progress; a download link is returned when it is done |

### Request Body Format (`POST /api/photos` and `POST /api/packages`)

The request body of `POST /api/photos` and `POST /api/packages` must be a standard JSON object. When the photo function forwards `POST /api/photos`, it does not read the body; the checks are made by the function that really handles the request: the job service for `POST /api/photos` and the packaging service for `POST /api/packages`, both with the same strict check (`request_body.read_request_body`). In each of the following cases the API returns HTTP 400, creates no job or package, and does not call any job operation, dispatch a worker, or call another Lambda function:

- Not valid JSON (including nesting too deep for the parser to handle, and base64 text with `isBase64Encoded` set to true, which is not decoded and is therefore also treated as invalid)
- Contains `NaN`, `Infinity`, or `-Infinity`, or a number too large that overflows to infinity (for example `1e400`)
- Not a JSON object (for example an array, a string, a number, or `null`)
- Contains a string that cannot be encoded as UTF-8, that is, a lone surrogate code point (for example the JSON escape `\ud800`). A valid surrogate pair (for example `\ud83d\ude00`, which together make 😀) is accepted as usual. Object keys, unused fields, and array elements are checked too

The response (HTTP 400) body is `{"error": "<message>"}`. The message is fixed and never includes any text from the request; the two routes use different messages:

| Route | Message | Notes |
|-------|---------|-------|
| `POST /api/photos` | `這次送出的內容無法處理，請重新整理頁面後再試一次。` ("This submission cannot be processed; reload the page and try again.") | Besides the four cases above: no body or an empty-string body, a body marked as base64, a body over 16384 bytes counted as UTF-8, a field other than `blog_url` (the `action` of an old page is exactly this case), or a `blog_url` that is neither a string nor `null`; a missing or invalid `Idempotency-Key` header returns the same message (see "`POST /api/photos` — Submit an Article URL" below) |
| `POST /api/packages` | `請求內容格式錯誤，請檢查輸入後再試一次。` ("The request body is malformed; check it and try again.") | A request with no content (no body at all, or an empty-string body) is treated as an empty object `{}` and then follows the `job_id` rule (`缺少 job_id 參數`); a body of `null` is not a missing body and is rejected with HTTP 400 under the third rule above |

### `POST /api/photos` — Submit an Article URL

After receiving the request, the photo function reads neither the body nor the headers. It forwards the whole API Gateway event unchanged and synchronously to the job service (environment variable `JOB_SERVICE_FUNCTION_NAME`, read timeout 15 seconds, called once and never retried) and returns the job service's response unchanged. The rules for checking the request, creating the job, dispatching the extraction worker and every status code exist in one place only, the job service. Since backend 3.0.0 there is no `action`: a body that carries one (`download`, `status`, `package` or `package_status`, which means a page of 1.8.2 or older) always gets HTTP 400 with "這次送出的內容無法處理，請重新整理頁面後再試一次。". The photo function has only one response of its own: when the job service is throttled by Lambda (no concurrency slot), it returns HTTP 503 `{"error": "服務暫時忙碌，請稍後再試一次。"}` ("The service is busy, try again later."); the job service created nothing in that case, so the Web app can safely resend with the same `Idempotency-Key`.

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

- **Body**: it must not be marked as base64 (this backend does not decode it, whether or not the content is valid JSON); it is at most 16384 bytes counted as UTF-8 (exactly 16384 is accepted as usual); it must pass the strict check in "Request Body Format" above; and it may contain only the single field `blog_url` (`BLOG_URL`, which differs only in letter case, also counts as an extra field; the Go backend accepts it, so the two backends differ on this point, which only people calling the API directly will meet, since the Web app sends only the lower-case `blog_url`). A `blog_url` that is neither a string nor `null` also returns the format error.
- **Article URL**: see the rules below. A URL that fails (including a missing `blog_url`, `null` and an empty string) returns `請貼上單篇 Naver 部落格文章的網址。` ("Paste the URL of a single Naver blog article.").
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
| 202 | The job is accepted (newly created and dispatched, or, on a resend, already accepted or already completed) | `{"job_id": "uuid-string", "status": "processing"}`; the deadline of a regular job is the creation time plus 480 seconds |
| 400 | The body, the URL or `Idempotency-Key` is invalid | For an invalid body or key: `這次送出的內容無法處理，請重新整理頁面後再試一次。`; for an invalid URL (no `blog_url`, `null`, an empty string, not a string, only whitespace, or not meeting the rules above, including a URL with the right host that is not a single article, such as a blog home page): `請貼上單篇 Naver 部落格文章的網址。`; in none of these cases is a job created, anything written to S3, a worker dispatched or any job operation called |
| 409 | The same key is already bound to a different job, or has already been used for another article | `這次送出與先前的請求衝突，請重新送出一次。` or `這次送出與先前另一篇文章的請求衝突，請重新送出一次。` |
| 500 | On a resend, the job has already failed (or expired), or, on a first submission, the dispatch was definitely rejected and the job was marked failed | The failure message stored with the job; if there is none, `照片擷取失敗，請稍後再重新提交。` |
| 503 | The job service is throttled by Lambda while the photo function forwards the request; the job service returned another error code; the dispatch outcome is unknown; or, on a resend (the same key already created a job earlier), the dispatch was definitely rejected (since backend 3.0.1). In the last two cases the job stays in processing, and sending the same key again dispatches it again | `服務暫時忙碌，請稍後再試一次。` |

Every body except the 202 is `{"error": "<message>"}`. When the forwarding fails in any other way (the job service fails to run, returns something that is not a JSON object or has no integer `statusCode`, a read timeout, a connection error, or `JOB_SERVICE_FUNCTION_NAME` is not set), the photo function returns no HTTP response and the invocation ends with a function error, so API Gateway returns 500; the job service may already have created the job and the photo function cannot tell. Resending the same key returns the result of the original job and never creates a duplicate, but the Web app does not resend automatically after a 500 (it resends with the same key only after a network error, a timeout, or a 502, 503 or 504), and a manual resubmission generates a new key, so if the job service had already created a job, a second job is created and the article is extracted again (an accepted trade-off; this forwarding step disappears once change 05 points API Gateway at the job service). When the photo function itself has no concurrency available (Lambda rejects the invocation), the code never runs and API Gateway returns 503 with `{"message":"Service Unavailable"}`, not the busy message in the table above.

**Flow**: the job service creates the job through `create` of `jobs.api` (`parser: "regular"`, deadline 480 seconds), then invokes the photo function named by the environment variable `EXTRACTION_FUNCTION_NAME` asynchronously with `InvocationType: Event`, once only and with AWS SDK retries turned off. The event is `{"_async_worker": true, "_worker_type": "photos", "job_id": <job ID>}` and **carries no URL**; the worker gets the URL from the job only when it claims the job later. Dispatch outcomes: status code 202 counts as confirmed; AWS returning 400, 403, 404 or 413 counts as a definite rejection: on a first submission it calls `reject_dispatch` (if the job has not been accepted yet, it is marked failed and the response is 500; if it has already been accepted, it is left as it is and the response is "accepted"); on a resend (the same key already created a job earlier) `reject_dispatch` is not called and the rejection is treated like an unknown outcome, so the job stays in processing and the response is 503 (since backend 3.0.1), because the earlier dispatch may already have been delivered (only its response was lost), and this one rejection cannot prove that the earlier one did not arrive; anything else (timeout, connection error, throttling, a function update in progress, a server error, a status other than 202) counts as an unknown outcome. `confirm_dispatch` is not called: a regular job counts as not accepted until a worker claims it. When `EXTRACTION_FUNCTION_NAME` is not set, the call ends with a function error after the request checks pass and before the job is created, and no job is created. The response carries only the CORS headers, not `Cache-Control`.

**Records** (one JSON line each, not affected by `DEBUG_MODE`; they contain no URL, function name, ARN or account ID):

- The photo function prints one `submission_forward` line for every forward, with the fields `event`, `outcome` and `duration_ms` (integer milliseconds), plus `http_status` (the HTTP status code of the job service's response) when `outcome` is `ok`. The other values of `outcome` are `throttled`, the class of a failed call (`function_error`, `not_json_object`, `timeout`, `connection_error`, `invoke_error` and so on), `malformed_response` (the returned object has no integer `statusCode`) and `not_configured` (`JOB_SERVICE_FUNCTION_NAME` is not set). It is written to the photo function's log group; filter with `event = "submission_forward"`.
- The job service prints `submit_rejected` (400, 409, and the 503 where the job service returned an error code; `reason` is `invalid_request`, `key_bound_to_other_job`, `key_used_for_other_article` or `job_service_rule_error`) and `dispatch_failure` (when the dispatch was not confirmed; `failure_kind` is `rejected` or `outcome_unknown`, plus `error_type`, and `error_code` and `error_http_status` only for AWS errors), with the same event names and fields as Go; `dispatch_failure` is printed at the moment the dispatch fails (since backend 3.0.1, before `reject_dispatch`), so even when the call ends with an exception after `reject_dispatch` (for example an S3 `AccessDenied`), this line is already in the log; when the dispatch outcome is unknown, and when a resend's dispatch is definitely rejected (both answer 503), only `dispatch_failure` is printed and `submit_rejected` is not. They are written to the job service function's log group `/aws/lambda/<stack name>-python-jobs`.

**How API Gateway is wired**: `POST /api/photos` still goes to the photo function for now, which forwards it; pointing it at the job service is change `05-point-photo-route-at-job-service`. So there is one extra synchronous call from the photo function to the job service, and the two functions each hold one concurrency slot at the same time (the account limit is 10); after 05 this step disappears.

#### The Later Check of the Article URL

After claiming a job (see "Background Extraction (the Extraction Worker)" below), the extraction worker checks the URL stored in the job with the same function (`blog_url.normalize_blog_url`); the URL that the event carries is always ignored. The browser opens the normalized URL that the function returns (always the desktop host; the URL is not rewritten any other way). A URL submitted through this endpoint is already normalized, so it passes this check; the check stops jobs that were created before the shared URL rules (for example a blog home page URL that an earlier version accepted). If the check fails, the job becomes `failed`. A job progress query then returns HTTP 500, and `result` contains only `error`, whose value is `請貼上單篇 Naver 部落格文章的網址。`.

#### Background Extraction (the Extraction Worker)

After a submission, the job service invokes the photo function asynchronously to dispatch the `photos` worker (the event carries only `job_id`; the events that the photo function itself dispatched before backend 3.0.0 also carried `blog_url`, which the worker always ignores). The worker looks only at the event's `job_id` and always takes the URL from the job it claims. It reads and writes the job and stores its extraction log only through the job service function, and never reads or writes S3 itself. Each run does these steps in order:

1. **Claim**: calls the job service's `claim` with a newly generated claim token (a UUID). It continues only when it gets the job back. When the job does not exist, has already ended, was claimed by another claim token, has expired, or the job service refuses by its rules, the worker prints one `extraction_skipped` line (`reason` is `job_not_processing`, `already_claimed`, `job_expired` or `claim_refused` respectively), does not extract, and ends normally. When the job service has no concurrency left, the worker ends with an error so that Lambda delivers the event again; when the outcome is unknown (for example a function error or a timeout), it claims once more with the same claim token. When Lambda delivers the same event again, the claim returns `already_claimed`, so each job is extracted at most once: an article that runs out of memory no longer gets a second attempt and fails only when the job's deadline arrives (#125).
2. **Finishing deadline**: the earlier of the end of the invocation and the job's deadline, minus 20 seconds. If it has already passed once the job is claimed, the worker does not extract; it prints one `extraction_skipped` line (`finishing_deadline_passed`) and reports a timeout failure.
3. **Extract**: checks the URL, starts the browser, and extracts the image URLs. If the extraction has not returned by the finishing deadline, a background timer reports the timeout failure, stops the browser, and stores the log.
4. **Publish**: sends `complete` or `fail` with an asynchronous invocation (at most 2 attempts, each waiting at most 1 second); a result larger than 256 KiB is replaced by a small failure and one `result_too_large` line is printed. When Lambda does not accept the invocation, the worker stores its log first and then ends with an error.
5. **Store the log**: once the job is claimed, the worker always stores its extraction log through the job service (one attempt, at most 1 second to connect and 3 seconds for the answer); when storing fails, it only prints one `extraction_log_not_saved` line and the outcome is not affected.

These records, and the `job_service_call` line printed for every call to the job service, are written to the photo function's log group; see "Lambda Function Configuration" below. For the code-level details, see the section "擷取 `extraction/`" (extraction) in [`CLAUDE.md`](../CLAUDE.md).

### `GET /api/jobs/{job_id}` — Query Job Progress

Answered directly by the job service function (`<stack name>-python-jobs`, entry point `job_service_app.lambda_handler`), not through the photo function. There is no request body; `job_id` is the `Idempotency-Key` of the submission (for both `POST /api/photos` and `POST /api/photos/agent`), and a missing `job_id` returns HTTP 400 (`缺少 job_id 參數`, "the job_id parameter is missing") without reading any S3 object. An expired job in processing is settled into `failed` first. Status codes: 200 (processing and completed; a completed job carries `result`), 404 (the job does not exist), 500 (the job has failed, with the failure message in `result`; or the AI job data is malformed), 503 (settling an expired job keeps losing the race; try again later). Every response (including 400 and error responses, except the 404 for an unknown route) carries `Cache-Control: no-store`, so progress is not reused by browsers or intermediate caches.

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

### Image Packaging: `POST /api/packages` and `GET /api/packages/{package_id}`

Both routes are answered directly by the packaging service function (`<stack name>-python-packager`, entry point `packager_app.lambda_handler`), not through the photo function. Caching is supported: a repeated request with the same job_id + indices returns the download link of the existing ZIP straight away. These two routes and `GET /api/jobs/{job_id}` went live with backend 2.3.0 and platform 1.3.0 on 2026-12-16, and the Web app has used them since 1.9.0; since backend 3.0.0 they are the only way to query progress and to package.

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

No request body. A missing `package_id` returns HTTP 400 (`缺少 package_id 參數`). Every response (including 400 and error responses, except the 404 for an unknown route) carries `Cache-Control: no-store`, so progress and download links are not reused by browsers or intermediate caches. Response (HTTP 200): while processing, only `package_id` and `status`; when completed, also `download_url`, `file_count` and `file_size` (same shape as the cache-hit response above); a failed package returns HTTP 500 with `package_id`, `status` and `error`; a package that does not exist returns 404.

#### Package Error Responses and Common Rules

- **Error responses**: the body is `{"error": "<message>"}`. 400: `job_id` or `package_id` is missing, empty or not a string, `indices` is malformed, or the request body is not valid; 404: the job or package does not exist; 409: the job is not finished or has failed, so it cannot be packaged; 500: the AI job data is malformed and cannot be packaged, or the package failed (`GET /api/packages/{package_id}`); 503: the job service has no concurrency slot left, and the packaging service reports a retryable error with the message "打包服務忙碌中，請稍後再試。" (the packaging service is busy, try again later).
- **`Cache-Control`**: every response of the two `GET` routes (including 400 and error responses, except the 404 for an unknown route) carries `Cache-Control: no-store`, so progress and download links are not reused by browsers or intermediate caches. `POST /api/packages` and `POST /api/photos` do not carry it.
- **Unknown routes**: when a function receives a route that the template sets up but the code does not recognize (the route names of the two sides do not match), it returns HTTP 404 (`未知的路徑: <path>`) and prints one JSON line `{"event": "http_route_unknown", "route_key": ...}`. API Gateway only sends the routes the template sets up, so this record means the route names in the template and in the code disagree. A 404 does not reach error monitoring, so this record is the only clue; query it with CloudWatch Logs Insights in the log group of the job service or the packaging service, filtering with `event = "http_route_unknown"`.
- **Concurrency**: while `POST /api/packages` calls the job service, it holds 2 concurrency slots (the packaging service and the job service); before backend 3.0.0, the `package` action through the photo function held 3, and that path has been removed. When a function itself has no concurrency slot left (the call is refused by Lambda), the error is returned by API Gateway, not by this code. This was measured on 2026-12-16 in the test environment by temporarily setting the reserved concurrency of the job service and the packaging service to 0: all three routes (`GET /api/jobs/{job_id}`, `POST /api/packages` and `GET /api/packages/{package_id}`) returned HTTP 503 `{"message":"Service Unavailable"}` with `access-control-allow-origin`, so the browser can read the status code. Web 1.9.0 sends a GET request up to 3 times (both GET routes share the same retry; the job polling was observed sending 3 requests) and `POST /api/packages` once, and then shows `errorServerUnavailable` ("Server temporarily unavailable. Please try again later." in English), not the "打包服務忙碌中，請稍後再試。" that the packaging service itself returns.

### Response Fields (photos)

| Field                         | Description                                      |
| ----------------------------- | ------------------------------------------------ |
| `job_id`                      | Job ID (used for polling)                        |
| `status`                      | Job status (`processing` / `completed` / `failed`) |
| `result.total_images`         | Total number of images found in the article      |
| `result.successful_downloads` | Number of images with URLs successfully retrieved |
| `result.failure_downloads`    | Number of images that failed to process          |
| `result.image_urls`           | List of image URLs                               |
| `result.errors`               | List of error messages                           |
| `result.elapsed_time`         | Processing time (in seconds)                     |

## CI/CD (GitHub Actions)

- **Backend CI** (`.github/workflows/backend-ci.yml`): Runs when `apps/backend/**`, `contracts/job/**` (job cases shared by the Python and Go backends, plus the article URL cases `blog_urls.json` shared by Python, Go, and the Web app; Web CI also runs when this folder changes), the photo-resources template (`infra/photo-resources.yaml`), its two parameter files (production and test), `infra/contract/shared/**`, the `infra/contract` root package (`infra/contract/*.go`, `go.mod`, `go.sum`), or the workflow file itself (`.github/workflows/backend-ci.yml`) change. It has five jobs. A new push to a pull request cancels that pull request's run still in progress; runs for pushes to `main` and manual runs are independent and never cancelled:
  - `lint`: read-only Ruff lint + format checks (ruff is installed with uv at the version locked in `uv.lock`; checkout keeps no credentials). It checks the latest commit of the pull request branch. When nothing can fix issues automatically (`push`, manual runs, pull requests from forks), any issue fails the job. On pull requests from this repository, issues keep this job green and `lint-autofix` fixes them and reports the result; these CI workflows use path filters, and a workflow that is not triggered leaves its required checks pending forever, so setting their jobs as required status checks in branch protection is not recommended for now. When required checks are set up later, include all three auto-fix jobs too (see the workflow overview section (「workflow 一覽」) of [`infra/README.md`](../../../infra/README.md)).
  - `lint-autofix`: runs only on pull requests from this repository when `lint` found issues (a fork's pull request cannot get the GitHub App's private key, so fixes cannot be pushed back to the fork). It checks out and pushes back with the GitHub App's installation token (`GITHUB_TOKEN` is read-only), so the commit it pushes triggers CI like a normal push, and the fix commit's author is the App's bot (for the App and repo settings, see the 「GitHub App 與 repo 設定」 section of [`infra/README.md`](../../../infra/README.md)). It applies only Ruff's safe fixes (`ruff check --fix`, without `--unsafe-fixes`) and `ruff format`, then checks again and commits the changes back to the PR branch only if that check passes; if issues remain it pushes nothing and fails the PR so a person can fix them locally (checking before pushing means issues that cannot be fixed are never pushed to the PR branch). It queues with the `format-autofix` jobs of Backend Go CI and Web CI (they share one concurrency group), so when all three find issues at the same time, none of the pushes is rejected because of another.
  - `test`: installs the dependencies locked in `uv.lock` with `uv sync --locked`, then runs the Python unit tests; it fails when `uv.lock` and `pyproject.toml` disagree.
  - `templates`: `cfn-lint` on the photo-resources template plus the `shared` contract tests in `infra/contract`, as a gate before anything reaches production.
  - `image`: builds the Python image with the same flags as Backend CD (provenance and SBOM off, `linux/amd64`). It only builds, never pushes, and has no AWS permissions, so Dockerfile or dependency problems show up on the pull request.
- **Backend CD** (`.github/workflows/backend-cd.yml`): Triggered through `workflow_run` after Backend CI succeeds. All three jobs only handle commits that this repository pushed to `main`: CI must have succeeded, the trigger must be a `push`, the source repository must be this repository (not a fork), the branch must be `main`, and the checked-out commit must be an ancestor of `origin/main`, otherwise the job fails.
  1. **build** (only `contents: read`, no AWS permissions): reads `project.version` from `apps/backend/pyproject.toml` to form the `backend-v<semver>` tag; if that tag already exists, it skips the run and prints a notice (see **Release flow** below); builds the Docker image and stores it as an artifact (kept for 1 day).
  2. **deploy** (`environment: production`, the only job that can request an OIDC token): loads the image built by `build`, pushes it to the production ECR repository with the tag `<version>-<first 12 characters of the commit>`, then updates `prod-photo-resources` using the image digest, the parameter files in `infra/params/`, and the production CloudFormation execution role. The API Gateway stack is not updated here; Platform CD deploys it. This job installs no packages and runs no scripts from the commit.
  3. **release** (only `contents: write`): collects the commits since the previous tag; generates release notes with LKAIKit's `lkai` CLI on a macOS runner (provider and model configured in `.github/lkai.json`); creates the git tag `backend-v<semver>` on the deployed commit and publishes the GitHub Release.

**GitHub settings**: the `production` environment (deployment branches limited to `main`) holds the secret `AWS_ACCOUNT_ID` and the variable `AWS_REGION`; the repository secret `LKAI_ANTHROPIC_API_KEY` is used for release notes. Backend CD no longer uses any AWS keys.

**Release flow**: in `apps/backend`, run `uv version --bump patch` (or `minor`, `major`), which updates both `project.version` in `pyproject.toml` and the project version recorded in `uv.lock` (changing only `pyproject.toml` makes CI's `uv sync --locked` fail; if you edit the version by hand, run `uv lock` afterwards) → merge to main through a PR → Backend CI passes → Backend CD deploys and creates the `backend-v<version>` release. Any change to the code, the photo-resources template or its production parameter file (`infra/params/prod-photo-resources.json`) needs a version bump; without one, Backend CD skips the deployment and prints a notice listing the changes that are not deployed yet. A change to the API Gateway template or its production parameter file (`infra/params/prod-api-gateway.json`) needs a bump of `infra/platform/VERSION` instead; Platform CD deploys it. Both CD workflows apply only the production parameter files; a change to a test parameter file only (`infra/params/test-*.json`) is applied to the test environment with Deploy Test after it is merged to `main`, and needs no version bump.

## Lambda Function Configuration

The functions' memory, timeout, environment variables and execution role permissions are all managed by `infra/photo-resources.yaml`, and every deployment applies the template's values. Do not change them in the console or with `aws lambda update-function-configuration`; the next deployment will overwrite the change. To adjust a setting, edit the template, review it in a PR, and deploy it with a backend version bump.

The same template creates three Lambda functions in each environment. They share one container image and each has its own execution role and log group:

| Function | Entry point | Responsibility | Log group |
|----------|-------------|----------------|-----------|
| Photo function (the original function) | `app.lambda_handler` (the image's default entry point) | The forwarding of `POST /api/photos` (since backend 3.0.0: it forwards the whole event unchanged and synchronously to the job service and returns its response, and no longer handles any action) and the extraction worker (it runs only `photos` and ignores a `package` worker event; since backend 2.5.0 the worker claims jobs, publishes results and stores its log through the job service function and does not read or write `jobs/`); since backend 3.0.0 it no longer calls the packaging service and no longer reads or writes `jobs/`; has `JOB_SERVICE_FUNCTION_NAME` and permission to invoke the job service (Sid `LambdaJobServiceInvoke`); the template still keeps `PACKAGER_FUNCTION_NAME`, the permission to invoke the packaging service and the S3 read and write permission on `jobs/*`, but no code uses them any more (change `06-retire-photo-function-routes` takes them away); no S3 permission on `packages/*`, and no `IMAGE_HOSTS` | Unchanged |
| Packaging service function `<stack name>-python-packager` (`prod-photo-resources-python-packager` in production) | `packager_app.lambda_handler` (the template swaps the entry point with `ImageConfig.Command`) | The entry logic of packaging and the package worker; reads jobs through the job service function; answers API Gateway's `POST /api/packages` and `GET /api/packages/{package_id}` (since platform 1.3.0); has the S3 permission on `packages/*`, `IMAGE_HOSTS` and `JOB_SERVICE_FUNCTION_NAME` | `/aws/lambda/<stack name>-python-packager` |
| Job service function `<stack name>-python-jobs` (`prod-photo-resources-python-jobs` in production) | `job_service_app.lambda_handler` (the template swaps the entry point with `ImageConfig.Command`) | Reads jobs and settles expired jobs, answering `get`, `get_packageable` and five write operations (`create`, `confirm_dispatch`, `reject_dispatch`, `claim`, `save_extraction_log`) over synchronous invocations and receiving `complete` and `fail` over asynchronous invocations (Go has used six of them since 1.0.7; the photo function's extraction worker has used `claim`, `complete`, `fail` and `save_extraction_log` since backend 2.5.0; `create` with `parser: "regular"` is used by the `POST /api/photos` submission entry), and also API Gateway's `GET /api/jobs/{job_id}` (since platform 1.3.0); it also has the `POST /api/photos` regular-job submission entry (the code exists since backend 2.4.1, and since backend 3.0.0 the photo function forwards requests to it; API Gateway does not point straight at it yet, which is change `05-point-photo-route-at-job-service`); has no background worker; the only function it invokes is the photo function of the same stack (Sid `LambdaExtractionInvoke`; only `POST /api/photos` uses it, to dispatch the extraction worker with an asynchronous invocation), and it cannot invoke the packaging service or the Go function; has only the S3 read and write permission on `jobs/*`, no permission on `packages/*`, and no `IMAGE_HOSTS` | `/aws/lambda/<stack name>-python-jobs` |

The photo function and the packaging service function use the same settings:

- **Memory**: 2048 MB
- **Timeout**: 120 seconds
- **Ephemeral storage**: 512 MB
- **Runtime**: Container Image

The job service function's settings:

- **Memory**: 1024 MB
- **Timeout**: 10 seconds
- **Ephemeral storage**: 512 MB
- **Runtime**: Container Image

Notes on the packaging service and the job service:

- **`PACKAGER_FUNCTION_NAME`**: an environment variable of the photo function. Its value is the name of the packaging service function, supplied by the template. Before backend 3.0.0 the photo function used it to find the packaging service; since 3.0.0 the photo function no longer calls the packaging service and no code uses it, and the template keeps it for now, together with the permission to invoke the packaging service (Sid `LambdaPackagerInvoke`), until change `06-retire-photo-function-routes` takes them away.
- **`JOB_SERVICE_FUNCTION_NAME`**: an environment variable of the packaging service function and of the photo function (the job service function itself does not have it). Its value is the name of the job service function, supplied by the template; both functions use it to find the job service, and both are allowed to invoke it (Sid `LambdaJobServiceInvoke`, one in the packaging service's role and one in the photo function's role). When it is not set or is an empty string on the packaging service, a packaging request ends with an unhandled error (the API returns 500), and the package worker marks the package as failed; on the photo function, the extraction worker's claim ends with an error (`RuntimeError`), and the job fails with a timeout only when its deadline arrives; when forwarding `POST /api/photos`, the photo function calls no function and the invocation ends with a function error (the API returns 500), and the `outcome` of `submission_forward` is `not_configured`. The photo function uses it to forward submissions (since backend 3.0.0, a synchronous call with a 15-second read timeout) and for the job operations of the extraction worker.
- **`EXTRACTION_FUNCTION_NAME`**: an environment variable of the job service function (only the job service function has it). Its value is the name of the photo function, supplied by the template (built from names, not from `Ref` or `Fn::GetAtt` pointing at the photo function, so that the two functions do not depend on each other now that the photo function references the job service (since backend 2.5.0)); the job service uses it to dispatch the extraction worker, and is allowed to invoke it (Sid `LambdaExtractionInvoke`, two ARNs: without a version and with `:*` added). When it is not set or is an empty string, `POST /api/photos` ends with a function error after the request checks pass, and no job is created. Since backend 3.0.0 it is used by every submission (the job service dispatches the extraction worker with it).
- **Job service logs**: the job service function writes to its own log group, `/aws/lambda/<stack name>-python-jobs`, not to the log group of the photo function or the packaging service function. On the packaging path, the write that settles an expired job is performed by the job service, so the packaging service's log does not show it.
- **`IMAGE_HOSTS`**: set only on the packaging service function (the three approved image hosts); the photo function does not have this environment variable. The image host check runs in the package worker, so only the packaging service function needs it.
- **Records of blocked image hosts**: when the package worker finds an image URL whose host is not in the approved host list (`IMAGE_HOSTS`), it prints one JSON line `{"event": "image_host_blocked", ...}`. This record is written to the log group of the **packaging service function**, `/aws/lambda/<stack name>-python-packager`, not to the photo function's log group. When you query with CloudWatch Logs Insights, select the packaging service's log group and filter with `event = "image_host_blocked"`.
- **Records of ignored worker events**: when a background event's type is outside the types that a function handles (for example, the photo function receiving an event whose `_worker_type` is `package`), or the type is one it handles but the module that handles it is not loaded, the function does not run the event. Instead it prints one JSON line `{"event": "worker_event_ignored", "reason": ..., "worker_type": ..., "accepted_types": [...]}`. The event's `job_id` or `package_id` is included only when it is a string. `reason` has three values: `invalid_type` means the event's `_worker_type` is not a string (the record's `worker_type` is `null`), so the function cannot tell what kind of work it is; `not_accepted` means the type is a string, but this function does not handle that type; `not_registered` means this function handles the type, but the module that handles it is not loaded (for example, an import was forgotten at the entry point). `accepted_types` lists the types this function handles (`["photos"]` for the photo function, `["package"]` for the packaging service function). This record is not affected by `DEBUG_MODE`. **Each function writes to its own log group**: the photo function's records go to the photo function's log group, and the packaging service function's records go to `/aws/lambda/<stack name>-python-packager`, so the log group tells you which function ignored the event. When you query with CloudWatch Logs Insights, select the matching log group and filter with `event = "worker_event_ignored"`.
- **Records of unknown routes**: when the job service function or the packaging service function receives an API Gateway request whose `routeKey` is not in the code's route table, it returns HTTP 404 and prints one JSON line `{"event": "http_route_unknown", "route_key": ...}`. API Gateway only sends the routes the template sets up, so this record means the route names in the template and in the code do not match; a 404 does not reach error monitoring, so this record is the only clue. The record goes to the log group of the function that answered the request (`/aws/lambda/<stack name>-python-jobs` for the job service, `/aws/lambda/<stack name>-python-packager` for the packaging service); when you query with CloudWatch Logs Insights, filter with `event = "http_route_unknown"`. This record is not affected by `DEBUG_MODE`.
- **`job_service_call` records**: every call that the packaging service or the photo function's extraction worker makes to the job service prints one JSON line `{"event": "job_service_call", "op": ..., "job_id": ..., "outcome": ..., "duration_ms": ...}` (a failure that carries an AWS error code also has `error_code` and `error_http_status`), with the same fields and `outcome` values as the Go client. `outcome` is `ok`, `queued` (an asynchronous invocation was queued), the error code that the job service returned, or the class of the failed call (for example `throttled`, `timeout`, `unknown_error_code` or `request_too_large`). This record is not affected by `DEBUG_MODE`, is written to the log group of the calling function (the photo function or the packaging service function), and contains no URL, claim token, result content or function name. Filter with `event = "job_service_call"` in CloudWatch Logs Insights to measure the round-trip time of each operation.
- **Records of the extraction worker** (since backend 2.5.0, written to the photo function's log group, not affected by `DEBUG_MODE`): `extraction_skipped` (nothing was extracted; `reason` is `job_not_processing`, `already_claimed`, `job_expired`, `claim_refused` (with an extra `error_code`) or `finishing_deadline_passed`), `extraction_rejected` (the URL in the job is not acceptable), `result_too_large` (the result is over 256 KiB and a small failure is sent instead), and `extraction_log_not_saved` (the extraction log could not be stored through the job service; only recorded, the outcome is not affected; it has an `error_type` field). Filter each with `event`.
- **Records of forwarding, `submission_forward`** (since backend 3.0.0): for every forward of `POST /api/photos`, the photo function prints one line `{"event": "submission_forward", "outcome": ..., "duration_ms": ...}`, plus `http_status` (the HTTP status code of the job service's response) when `outcome` is `ok`. `outcome` is `ok` (the job service's response is returned as it is), `throttled` (the job service was throttled and the photo function returns 503), `not_configured` (`JOB_SERVICE_FUNCTION_NAME` is not set), `malformed_response` (the returned object has no integer `statusCode`), or the class of the failed call (`function_error`, `not_json_object`, `timeout`, `connection_error`, `invoke_error` and so on). This record is not affected by `DEBUG_MODE`, is written to the photo function's log group, and is filtered with `event = "submission_forward"`; it contains no event, request body, header, article URL, function name, ARN, account ID or exception message. After a release, check that no `outcome` other than `ok` keeps appearing. The old `legacy_action_request` record (the line printed when a body carried `action`) was removed together with the actions; it was the merge gate for removing them and has served its purpose.
- **Output of `DEBUG_MODE`** (since backend 3.0.1): when the environment variable `DEBUG_MODE` has a value, debug messages (starting with `[DEBUG]`) are printed to standard output, which is CloudWatch; all three Python functions have it on in production, so debug messages do not record request contents (body, headers, account ID, the user's IP, the URL the user sent). The photo function records only one event-summary line per invocation (starting with "事件摘要："): for a background worker event, the type and the `job_id` and `package_id` (only when they are strings); for an API Gateway request, only the HTTP method and the path; for any other event, only its type name. The job service and the packaging service print neither the event nor the body when they check the request contents. When the extraction opens the article page it writes only "正在開啟文章頁面" (opening the article page) and does not record the article URL (photo URLs are still recorded). The meaning of `DEBUG_MODE` itself has not changed, only what is recorded; the JSON records above are still not affected by it.
- **Concurrency**: the account's Lambda concurrency limit is shared by all functions. While the photo function forwards one `POST /api/photos` submission, the photo function (waiting for the job service) and the job service each hold one slot at the same time (2 in total; the job service dispatches the extraction worker before it responds, so for a short time between the worker starting and the forward returning there are 3); when the job service is refused by Lambda, the photo function returns HTTP 503 with "服務暫時忙碌，請稍後再試一次。" (the service is busy, try again later). Once API Gateway points at the job service (change `05-point-photo-route-at-job-service`), this forwarding step disappears and only the job service's 1 slot remains. While one `POST /api/packages` request calls the job service, the packaging service waits for the job service and the job service runs, so 2 slots are held (before backend 3.0.0, the `package` action through the photo function held 3; that path has been removed); the package worker also calls the job service once when it starts. When the job service has no slot left and the call is refused, the packaging service reports a retryable `unavailable`, and `POST /api/packages` returns HTTP 503 with "打包服務忙碌中，請稍後再試。" (the packaging service is busy, try again later); the package worker marks the package as failed (with the same message) without downloading any image, and the user simply packages again. Since backend 2.5.0 the photo function's extraction worker also calls the job service for every job: one synchronous `claim`, one synchronous `save_extraction_log`, and one asynchronous `complete` or `fail`; these share the job service's concurrency with the polling of `GET /api/jobs/{job_id}`, and when `claim` is throttled the worker ends with an error so that Lambda delivers the event again.

## Notes

1. Image extraction (`POST /api/photos` and `GET /api/jobs/{job_id}`) only returns image URLs and does not download images; the packaging service (`POST /api/packages` and `GET /api/packages/{package_id}`) really downloads the images and packs them into a ZIP
2. Uses a Chromium browser for web operations, which consumes more memory
3. Processing time depends on the number of images in the article
4. Job records in S3 are automatically expired and cleaned up after 1 day
