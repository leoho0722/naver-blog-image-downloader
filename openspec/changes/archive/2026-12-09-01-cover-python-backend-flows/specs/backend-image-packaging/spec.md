## RENAMED Requirements

FROM: `### Requirement: PackageStore manages S3 state`
TO: `### Requirement: Package state is stored in S3`

## MODIFIED Requirements

### Requirement: Package state is stored in S3

When a package is created, Python SHALL generate a new UUID as `package_id`, SHALL store the package state at `packages/{package_id}/{package_id}_results.json` with `package_id`, `status: "processing"`, `job_id`, `indices`, `cache_key`, `result: null`, and `created_at`, and SHALL store the cache index `{"package_id": <package_id>}` at `packages/cache/{cache_key}.json`. Both documents SHALL be stored before the package worker is invoked. The ZIP SHALL be stored at `packages/{package_id}/images.zip`, and the worker SHALL upload it before it marks the package `completed`. A download URL SHALL be an S3 pre-signed GET URL for that ZIP valid for 3600 seconds, generated anew on every request. A cache lookup SHALL return the stored package only when the cache index can be read, the package state's `status` is `completed`, and the ZIP existence check succeeds. Any S3 error while reading the cache index, including `AccessDenied` from a role without `s3:ListBucket`, and any S3 error while checking the ZIP, including the HTTP 403 that such a role receives there (reported with error code `403`, because a HEAD response has no body), SHALL count as no match, and so SHALL a package state that S3 reports as missing (`NoSuchKey`). Any other S3 error while reading the package state SHALL escape the handler, as a failed job read does.

#### Scenario: Create a new package job

- **GIVEN** a stored completed job `abc`
- **WHEN** a package is created for `abc` with `indices: [0, 2]`
- **THEN** a new UUID is returned as `package_id`, `packages/{package_id}/{package_id}_results.json` holds `status: "processing"` with the job ID, the indices, and the cache key, and `packages/cache/{cache_key}.json` holds that `package_id`, both written before the worker invocation

#### Scenario: Generate pre-signed download URL

- **GIVEN** a completed package with a stored ZIP
- **WHEN** a download URL is generated for that package
- **THEN** the URL is an S3 pre-signed GET URL for `packages/{package_id}/images.zip` valid for 3600 seconds

#### Scenario: Find package by cache key

- **GIVEN** a cache index pointing to a `completed` package whose ZIP exists
- **WHEN** the cache is looked up with that cache key
- **THEN** the stored package state is returned

#### Scenario: No package found by cache key

- **GIVEN** one of the listed cache states
- **WHEN** the cache is looked up with that cache key
- **THEN** no match is reported and a package request proceeds to create a new package with HTTP 202

##### Example: cache states without a match

| Cache index | Package state | ZIP check |
| ----------- | ------------- | --------- |
| missing (`NoSuchKey`) | (not read) | (not checked) |
| read fails with `AccessDenied` | (not read) | (not checked) |
| present | missing (`NoSuchKey`) | (not checked) |
| present | `processing` | (not checked) |
| present | `failed` | (not checked) |
| present | `completed` | ZIP deleted by the lifecycle rule (404) |
| present | `completed` | check fails with HTTP 403 (error code `403`) |

### Requirement: Async worker dispatch supports package type

A package submission that creates a new package SHALL invoke the function at the invoked function ARN with `InvocationType: "Event"` and the payload `{"_async_worker": true, "_worker_type": "package", "package_id": <package_id>, "job_id": <job_id>, "indices": <indices or null>}`. The Lambda entry SHALL treat any event that contains the `_async_worker` key as a worker event, whatever its value. When the Lambda entry receives a worker event with `_worker_type: "package"`, it SHALL run the package worker with the event's `package_id`, `job_id`, and `indices`. A worker event whose `_worker_type` is neither `photos` nor `package` SHALL be ignored: the entry SHALL return without writing to S3, invoking a function, or raising an error.

#### Scenario: Package worker triggered by async invoke

- **GIVEN** a stored `processing` package for a completed job
- **WHEN** Lambda receives an event with `{ "_async_worker": true, "_worker_type": "package", "package_id": "...", "job_id": "...", "indices": [...] }`
- **THEN** the package worker runs with the event data and the package leaves `processing`

#### Scenario: Dispatch the package worker from a new package request

- **GIVEN** a stored completed job and no cached package for the requested indices
- **WHEN** a client posts `{"action": "package", "job_id": <job_id>, "indices": [0]}`
- **THEN** the function is invoked once at the invoked function ARN with `InvocationType: "Event"` and the `package` worker payload carrying the new `package_id`, the `job_id`, and `[0]`

#### Scenario: Ignore an unknown worker type

- **GIVEN** any stored jobs and packages
- **WHEN** Lambda receives `{"_async_worker": true, "_worker_type": "thumbnail", "job_id": "abc"}`
- **THEN** the entry returns `None` without an S3 write, a function invocation, or an error

### Requirement: Package status query returns current state

The `/api/photos` endpoint SHALL accept `action: "package_status"` requests with a `package_id`. The system SHALL return the current packaging state from S3. A request without `package_id` SHALL return HTTP 400 with `{ "error": "缺少 package_id 參數" }` without reading S3.

#### Scenario: Query processing package

- **WHEN** client sends `{ "action": "package_status", "package_id": "<uuid>" }` and packaging is in progress
- **THEN** the system returns HTTP 200 with `{ "package_id": "<uuid>", "status": "processing" }`

#### Scenario: Query completed package

- **WHEN** client sends `{ "action": "package_status", "package_id": "<uuid>" }` and packaging is completed
- **THEN** the system returns HTTP 200 with `{ "package_id": "<uuid>", "status": "completed", "download_url": "<s3-presigned-url>", "file_count": <N>, "file_size": <bytes> }`

#### Scenario: Query failed package

- **WHEN** client sends `{ "action": "package_status", "package_id": "<uuid>" }` and packaging failed
- **THEN** the system returns HTTP 500 with `{ "package_id": "<uuid>", "status": "failed", "error": "<message>" }`

#### Scenario: Query non-existent package

- **WHEN** client sends `{ "action": "package_status", "package_id": "<non-existent>" }`
- **THEN** the system returns HTTP 404 with `{ "error": "打包任務不存在" }`

#### Scenario: Query without a package ID

- **GIVEN** any stored packages
- **WHEN** client sends `{ "action": "package_status" }`
- **THEN** the system returns HTTP 400 with `{ "error": "缺少 package_id 參數" }` and reads nothing from S3

## ADDED Requirements

### Requirement: Package worker logs keep their current location

After every run, whether packaging completes or fails, the package worker SHALL store its collected log as `{"job_id": <package_id>, "logs": [...]}` at `jobs/{package_id}/{package_id}_logs.json`. Apart from this log, Python SHALL write objects for the package only at `packages/{package_id}/{package_id}_results.json`, `packages/{package_id}/images.zip`, and the package's cache index.

#### Scenario: Store the package log under the job prefix

- **GIVEN** a stored `processing` package
- **WHEN** the package worker finishes with `completed` or with `failed`
- **THEN** `jobs/{package_id}/{package_id}_logs.json` holds `{"job_id": <package_id>, "logs": [...]}`, and no other new object exists under `jobs/{package_id}/`

### Requirement: Regular jobs are packaged without a status check

For a job without `parser: "ai"`, the package action SHALL accept the request without checking the stored job status, and the package worker SHALL decide from the stored result. The package worker SHALL mark the package `failed` with `{"error": "原始任務不存在或無結果"}` when the job does not exist or has no stored result, and with `{"error": "沒有可打包的圖片"}` when no image URL remains after applying `indices`. The ZIP entry name of a regular job's photo SHALL be the percent-decoded last path segment of its URL without the query string; when that segment is empty or has no `.`, the name SHALL be `<n><extension>`, where `<n>` is the photo's 1-based position among the photos selected for this package and `<extension>` is the first `.jpg`, `.jpeg`, `.png`, or `.gif` found in the URL (case-insensitive), or `.jpg` when none is found. When the package state document does not exist, the package worker SHALL NOT create it.

#### Scenario: Accept packaging of a regular job that is still processing

- **GIVEN** a stored regular job with `status: "processing"` and `result: null`
- **WHEN** a client posts `{"action": "package", "job_id": <job_id>}` and the dispatched package worker runs
- **THEN** the package request returns HTTP 202, and the package becomes `failed` with `{"error": "原始任務不存在或無結果"}`

#### Scenario: Report why a regular job cannot be packaged

- **GIVEN** a stored `processing` package for the listed job state
- **WHEN** the package worker runs
- **THEN** the package becomes `failed` with the listed error and no ZIP is stored

##### Example: failure reasons

| Job state | `indices` | Stored error |
| --------- | --------- | ------------ |
| job document missing | `null` | `原始任務不存在或無結果` |
| `completed` with 2 image URLs | `[]` | `沒有可打包的圖片` |
| `completed` with 2 image URLs | `[5, -1]` | `沒有可打包的圖片` |

#### Scenario: Name regular-job photos in the ZIP

- **GIVEN** a stored completed regular job whose `image_urls` are the listed URLs
- **WHEN** the package worker packages them without `indices`
- **THEN** the ZIP entries carry the listed names

##### Example: regular-job ZIP entry names

| Image URL | ZIP entry name |
| --------- | -------------- |
| `https://blogfiles.pstatic.net/a/%ED%95%9C%EA%B8%80.jpg?type=w3840` | `한글.jpg` |
| `https://blogfiles.pstatic.net/a/photo?type=w3840&ext=.png` | `2.png` |
| `https://blogfiles.pstatic.net/a/noext?type=w3840` | `3.jpg` |

#### Scenario: Leave a missing package state uncreated

- **GIVEN** a stored completed regular job and no package state for `gone-package`
- **WHEN** Lambda receives the package worker event for `gone-package`
- **THEN** no object exists at `packages/gone-package/gone-package_results.json`, and `jobs/gone-package/gone-package_logs.json` holds the worker log
