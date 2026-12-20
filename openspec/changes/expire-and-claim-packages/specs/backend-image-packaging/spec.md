## ADDED Requirements

### Requirement: Packages settle to failed after their deadline

When the packaging service answers `GET /api/packages/{package_id}` and reads a package whose `status` is `processing` and whose `expires_at` is an integer, a boolean not counting as one, that is not later than the current time in whole seconds, it SHALL store the package as `failed` with `result` `{"error": "打包時發生錯誤，請稍後再試。（錯誤代碼：1004）"}` and `updated_at` set to the current time, SHALL keep every other field of the stored package, SHALL make that write conditional on the ETag it read, and SHALL answer with the failed package as the requirement "Package status route returns current state" describes for a failed package. After that write succeeds, it SHALL print exactly one line with `helper.log_event`, whatever the value of `DEBUG_MODE`, as a JSON object with `event` `package_failed`, `package_id`, `job_id`, `error_type` `PackageDeadlineExceeded`, `error_code` `1004` as an integer, and `error_meaning` `打包沒有在期限內完成`. When S3 rejects the conditional write because the package changed after it was read, the service SHALL read the package again and decide again, at most 3 attempts in total; when all 3 attempts are rejected, it SHALL answer with the package it read last and SHALL NOT end the invocation with an error. A package whose `expires_at` is missing, is not an integer, or is a boolean SHALL NOT be settled, and a package whose `status` is not `processing` SHALL be answered as stored, whatever its `expires_at`.

#### Scenario: Settle a processing package that reached its deadline

- **GIVEN** a stored package `p1` for job `j1` in the listed state, and the current time is 1900000180
- **WHEN** a client sends `GET /api/packages/p1`
- **THEN** the response and the stored package are as listed, and standard output holds the listed number of `package_failed` lines

##### Example: package states at the deadline

| Stored `status` | Stored `expires_at` | Response | Stored package afterwards | `package_failed` lines |
| --- | --- | --- | --- | --- |
| `processing` | `1900000180` | HTTP 500, `status: "failed"`, `error: "打包時發生錯誤，請稍後再試。（錯誤代碼：1004）"` | `failed` with that `error`, `updated_at` 1900000180 | 1 |
| `processing` | `1900000100` | HTTP 500, `status: "failed"`, `error: "打包時發生錯誤，請稍後再試。（錯誤代碼：1004）"` | `failed` with that `error`, `updated_at` 1900000180 | 1 |
| `processing` | `1900000181` | HTTP 200, `status: "processing"` | unchanged | 0 |
| `processing` | missing | HTTP 200, `status: "processing"` | unchanged | 0 |
| `processing` | `"1900000100"` | HTTP 200, `status: "processing"` | unchanged | 0 |
| `processing` | `true` | HTTP 200, `status: "processing"` | unchanged | 0 |
| `completed` | `1900000100` | HTTP 200, `status: "completed"` with `download_url`, `file_count`, `file_size` | unchanged | 0 |
| `failed` with `error` `所有圖片下載失敗` | `1900000100` | HTTP 500, `status: "failed"`, `error: "所有圖片下載失敗"` | unchanged | 0 |

#### Scenario: Print the deadline failure only once

- **GIVEN** a stored `processing` package `p1` for job `j1` with `expires_at` 1900000180, and the current time is 1900000200
- **WHEN** a client sends `GET /api/packages/p1` twice
- **THEN** both responses are HTTP 500 with `error: "打包時發生錯誤，請稍後再試。（錯誤代碼：1004）"`
- **AND** standard output holds exactly one `package_failed` line, with `package_id` `p1`, `job_id` `j1`, `error_type` `PackageDeadlineExceeded`, `error_code` `1004`, and `error_meaning` `打包沒有在期限內完成`

#### Scenario: Answer with the worker's outcome when it was stored first

- **GIVEN** a stored `processing` package `p1` with `expires_at` 1900000180, the current time is 1900000180, and S3 rejects the settling write because the package worker stored `completed` with 3 images after the status route read the package
- **WHEN** a client sends `GET /api/packages/p1`
- **THEN** the response is HTTP 200 with `status: "completed"` and `file_count: 3`, the stored package stays `completed`, and standard output holds no `package_failed` line

#### Scenario: Answer with the last package read when every settling write is rejected

- **GIVEN** a stored `processing` package `p1` for job `j1` with `expires_at` 1900000180, the current time is 1900000180, and after each of the status route's 3 reads the package changes while staying `processing`, so S3 rejects all 3 settling writes
- **WHEN** a client sends `GET /api/packages/p1`
- **THEN** the response is HTTP 200 with `status: "processing"`, the invocation does not end with an error, and standard output holds no `package_failed` line

### Requirement: Each package runs its worker at most once

Before the package worker invokes the job service, it SHALL claim the package with a claim token that it creates for that run alone, a new random lowercase UUID version 4, and SHALL record the Lambda request id of the run, `context.aws_request_id`, separately as `worker_request_id`, or `null` when the context has no request id. The claim SHALL decide from the stored package in this order:

1. No stored package state: the outcome is `package_not_found`.
2. `status` is not `processing`: the outcome is `not_processing`.
3. `expires_at` is an integer, a boolean not counting as one, that is not later than the current time: the worker SHALL settle the package exactly as the requirement "Packages settle to failed after their deadline" describes, with the same stored failure and the same `package_failed` line, and the outcome is `deadline_passed`.
4. `worker_claimed_at` holds a value other than `null`: when `worker_claim_token` equals the run's claim token, which means that this run already stored its claim, the outcome is `claimed` and the worker SHALL NOT write the package state again; otherwise the outcome is `already_claimed`.
5. Otherwise the worker SHALL store `worker_claimed_at` and `updated_at` set to the current time, `worker_claim_token`, and `worker_request_id`, keeping every other field, with a write conditional on the ETag it read, and the outcome is `claimed`.

When S3 rejects a conditional write because the package changed after it was read, the worker SHALL read the package again and decide again, at most 3 attempts in total; when all 3 attempts are rejected, the outcome is `claim_conflict`. When the outcome is not `claimed`, the worker SHALL print exactly one line with `helper.log_event`, whatever the value of `DEBUG_MODE`, as a JSON object with exactly the fields `event` `package_worker_skipped`, `package_id`, `job_id`, and `reason` holding the outcome, and SHALL end without raising, without invoking the job service, without requesting any image, without writing or uploading a ZIP, without storing a package log, and without writing the package state except for the settlement of case 3. A run that Lambda starts for the same worker event after an earlier run claimed the package, whether as a retry after that run was stopped or as a repeated delivery, SHALL therefore end with `already_claimed`, and the package SHALL settle through its deadline when no run stores an outcome.

When reading the package state or writing the claim raises an error other than S3 rejecting the conditional write, the worker SHALL let that error end the invocation, so that Lambda retries the worker event, and SHALL NOT invoke the job service, print a `package_failed` line, store a package log, or treat the error as a failure of the packaging.

#### Scenario: Claim a new package

- **GIVEN** a stored `processing` package `p1` for a completed job `j1` with 2 approved image URLs, created at 1900000000 with `expires_at` 1900000180, and the current time is 1900000001
- **WHEN** Lambda runs the package worker for `p1` with request id `req-1`
- **THEN** before the job service is invoked, the stored package holds `worker_claimed_at` 1900000001, a lowercase UUID version 4 as `worker_claim_token`, and `worker_request_id` `req-1`
- **AND** the package ends `completed` with `file_count: 2`, still holding those three fields

#### Scenario: Skip a run that cannot claim the package

- **GIVEN** the listed stored package `p1` for a completed job `j1` with 2 approved image URLs, and the current time is 1900000065
- **WHEN** Lambda runs the package worker for `p1`
- **THEN** standard output holds exactly one `package_worker_skipped` line with `package_id` `p1`, `job_id` `j1`, and the listed `reason`
- **AND** the job service is not invoked, no image is requested, no object exists at `packages/p1/images.zip` or `packages/p1/p1_logs.json`, and the stored package is as listed

##### Example: runs that do not claim

| Stored package | `reason` | Stored package afterwards |
| --- | --- | --- |
| none | `package_not_found` | none |
| `completed` with 2 images | `not_processing` | unchanged |
| `failed` with `error` `所有圖片下載失敗` | `not_processing` | unchanged |
| `processing`, `expires_at` 1900000060, not claimed | `deadline_passed` | `failed` with `error` `打包時發生錯誤，請稍後再試。（錯誤代碼：1004）`, and one `package_failed` line with `error_code` 1004 |
| `processing`, `expires_at` 1900000180, `worker_claimed_at` 1900000001 by another claim token | `already_claimed` | unchanged |

#### Scenario: Leave a retried run to the deadline

- **GIVEN** a stored `processing` package `p1` with `expires_at` 1900000180 that a run claimed at 1900000001 and that stopped without storing an outcome
- **WHEN** Lambda runs the package worker for `p1` again at 1900000065, and a client then sends `GET /api/packages/p1` at 1900000180
- **THEN** the second run prints one `package_worker_skipped` line with `reason` `already_claimed` and requests no image
- **AND** the status response is HTTP 500 with `error: "打包時發生錯誤，請稍後再試。（錯誤代碼：1004）"`

#### Scenario: Continue a run whose own claim was already stored

- **GIVEN** a stored `processing` package `p1` for a completed job `j1` with 2 approved image URLs, with `expires_at` 1900000180, the current time is 1900000001, and the run's claim write reaches S3 but its answer is lost, so the repeated write is rejected because the package changed
- **WHEN** Lambda runs the package worker for `p1`
- **THEN** standard output holds no `package_worker_skipped` line, and the job service is invoked once
- **AND** the package ends `completed` with `file_count: 2`, holding the run's claim token as `worker_claim_token`

#### Scenario: Skip a run whose claim keeps being rejected

- **GIVEN** a stored `processing` package `p1` for a completed job `j1` with `expires_at` 1900000180 and no claim, the current time is 1900000001, and after each of the worker's 3 reads the package changes while staying `processing` and unclaimed, so S3 rejects all 3 claim writes
- **WHEN** Lambda runs the package worker for `p1`
- **THEN** standard output holds exactly one `package_worker_skipped` line with `package_id` `p1`, `job_id` `j1`, and `reason` `claim_conflict`
- **AND** the job service is not invoked, no image is requested, and no object exists at `packages/p1/images.zip` or `packages/p1/p1_logs.json`

#### Scenario: Let Lambda retry when the claim cannot reach S3

- **GIVEN** a stored `processing` package `p1` for a completed job `j1` with `expires_at` 1900000180 and no claim, the current time is 1900000001, and S3 answers the claim write with the error `SlowDown`
- **WHEN** Lambda runs the package worker for `p1`
- **THEN** the invocation ends with that error, and the stored package is unchanged and holds no claim
- **AND** the job service is not invoked, no object exists at `packages/p1/p1_logs.json`, and standard output holds no `package_failed` line and no `package_worker_skipped` line

#### Scenario: Run the worker for a package without an integer deadline

- **GIVEN** a stored `processing` package `p1` for a completed job `j1` with 2 approved image URLs, created at 1700000000 before packages had a deadline, so that it has no `expires_at`, and the current time is 1900000000
- **WHEN** Lambda runs the package worker for `p1`
- **THEN** the run claims the package, and the package ends `completed` with `file_count: 2` and still has no `expires_at`
- **AND** standard output holds no `package_failed` line and no `package_result_ignored` line

### Requirement: The package worker stores its outcome only while it holds the package

Every outcome that a package worker run stores after it claimed the package, namely `completed` and every failure that the requirements "Package worker downloads images and creates ZIP" and "Package worker reports why a job cannot be packaged" assign, together with the failures the worker stores when the job service is busy or cannot be read, SHALL be stored with a write conditional on the ETag that the run read just before it, deciding from the stored package in this order:

1. No stored package state: the outcome is `package_not_found`.
2. `status` is not `processing`: when `worker_claim_token` equals the run's claim token and the stored `status` and `result` equal the outcome that the run is storing, which means that this run already stored that outcome, the outcome is `stored` and the worker SHALL NOT write the package state again; otherwise the outcome is `not_processing`.
3. `worker_claim_token` differs from the run's claim token: the outcome is `claim_mismatch`.
4. `expires_at` is an integer, a boolean not counting as one, that is not later than the current time: the worker SHALL settle the package exactly as the requirement "Packages settle to failed after their deadline" describes, with the same stored failure and the same `package_failed` line, and the outcome is `deadline_passed`.
5. Otherwise the worker SHALL store the outcome's `status` and `result` and set `updated_at` to the current time, keeping every other field, and the outcome is `stored`.

When S3 rejects the conditional write, the worker SHALL read the package again and decide again, at most 3 attempts in total; when all 3 attempts are rejected, the outcome is `write_conflict`. When the outcome is not `stored`, the worker SHALL leave the stored package as the decision left it and SHALL print exactly one line with `helper.log_event`, whatever the value of `DEBUG_MODE`, as a JSON object with exactly the fields `event` `package_result_ignored`, `package_id`, `job_id`, `status` holding the status that the run meant to store, and `reason` holding the outcome. The worker SHALL still store its package log, and a `package_failed` line printed for an unexpected failure before the write SHALL stay printed.

#### Scenario: Keep the stored package when the outcome arrives late

- **GIVEN** a stored package `p1` for job `j1` that the current run claimed with its claim token and that is in the listed state when the run stores `completed` with 1 image, and the current time is the listed time
- **WHEN** the run stores its outcome
- **THEN** the stored package is as listed, and standard output holds the listed lines

##### Example: outcome writes

| State when the run stores its outcome | Current time | Stored package afterwards | Lines printed |
| --- | --- | --- | --- |
| `processing`, claimed by this run, `expires_at` 1900000180 | 1900000150 | `completed` with `file_count: 1` | none |
| `failed` with the `1004` error, settled by the status route | 1900000190 | unchanged | one `package_result_ignored` with `status` `completed` and `reason` `not_processing` |
| `processing`, `worker_claim_token` of another run | 1900000150 | unchanged | one `package_result_ignored` with `status` `completed` and `reason` `claim_mismatch` |
| `processing`, claimed by this run, `expires_at` 1900000180 | 1900000180 | `failed` with the `1004` error | one `package_failed` with `error_code` 1004, then one `package_result_ignored` with `status` `completed` and `reason` `deadline_passed` |
| removed | 1900000150 | none | one `package_result_ignored` with `status` `completed` and `reason` `package_not_found` |

#### Scenario: Keep the package log of a run whose outcome was ignored

- **GIVEN** a stored package `p1` that the current run claimed, and the status route settles it to the `1004` failure while the run is uploading the ZIP
- **WHEN** the run stores `completed` and its outcome is `not_processing`
- **THEN** `packages/p1/p1_logs.json` holds the run's log, and the stored package stays `failed` with the `1004` error

#### Scenario: Treat an outcome the run already stored as stored

- **GIVEN** a stored package `p1` for job `j1` that the current run claimed, with `expires_at` 1900000180, the current time is 1900000150, and the run's write of `completed` with 1 image reaches S3 but its answer is lost, so the repeated write is rejected because the package changed
- **WHEN** the run stores its outcome
- **THEN** the stored package is `completed` with `file_count: 1`, and standard output holds no `package_result_ignored` line

#### Scenario: Ignore an outcome whose write keeps being rejected

- **GIVEN** a stored package `p1` for job `j1` that the current run claimed, with `expires_at` 1900000180, the current time is 1900000150, and after each of the run's 3 reads the package changes while staying `processing` and claimed by the run, so S3 rejects all 3 writes
- **WHEN** the run stores `completed` with 1 image
- **THEN** standard output holds exactly one `package_result_ignored` line with `status` `completed` and `reason` `write_conflict`, the stored package stays `processing`, and `packages/p1/p1_logs.json` holds the run's log

### Requirement: The package deadline outlasts the packaging service timeout

The packaging rules SHALL hold the package lifetime as one constant `PACKAGE_LIFETIME_SECONDS` with the value `180`, written on a line of its own as `PACKAGE_LIFETIME_SECONDS = 180`, and every package created SHALL store `expires_at` equal to its `created_at` plus that constant. The lifetime SHALL be at least 60 seconds longer than the `Timeout` of the packaging service function in every environment. The infrastructure contract tests that Backend CI runs SHALL read the constant from the Python source of the packaging rules and SHALL fail, naming the file and the constant and saying how to fix it, when that line cannot be read as one integer literal or when the lifetime is shorter than the `Timeout` of the packaging service function plus 60 seconds in either environment.

#### Scenario: Compare the package lifetime with the function timeout

- **WHEN** the shared templates are evaluated with the production and the test parameter files and compared with the listed package lifetime
- **THEN** the contract test has the listed result

##### Example: lifetime and timeout

| `PACKAGE_LIFETIME_SECONDS` | Packaging service `Timeout` | Contract test |
| --- | --- | --- |
| `180` | `120` | passes |
| `150` | `120` | fails |
| `180` | `130` | fails |
| line missing from the Python source | `120` | fails and names the file and the constant |

## MODIFIED Requirements

### Requirement: Package worker downloads images and creates ZIP

The package worker SHALL use `httpx.AsyncClient` to download images from Naver CDN concurrently, at most 8 images at a time. The worker SHALL keep each downloaded image in memory and SHALL NOT write it to a file of its own. When every download of a batch has finished, the worker SHALL write each image of that batch that downloaded successfully into one ZIP file named `images.zip` in a temporary directory under Lambda `/tmp`, using the Python `zipfile` module with the `ZIP_STORED` method, SHALL do so before it starts the next batch, and SHALL NOT keep the content of a batch once that batch has been written. The entries of the ZIP SHALL follow the order of the selected images in the job's published `image_urls`. From the first download until the upload, the worker's temporary directory SHALL hold no file other than `images.zip`. The packaging service function SHALL have 2048 MB of ephemeral storage. The worker SHALL upload the ZIP to S3 at `packages/{package_id}/images.zip` and store the package as "completed" with a pre-signed S3 download URL valid for 1 hour, as the requirement "The package worker stores its outcome only while it holds the package" describes.

An image whose download fails SHALL be left out of the ZIP, and the other images SHALL still be packaged. When no image downloads successfully, the worker SHALL mark the package `failed` with `{"error": "所有圖片下載失敗"}`. A failed write to the ZIP SHALL NOT be counted as a failed download of an image.

When the worker raises an error that no other requirement of this capability assigns a message to, such as a failed write to the ZIP, a full `/tmp`, a failed upload, or an `IMAGE_HOSTS` value that cannot be used, the worker SHALL pick a packaging error code for it: `1001` when the error is an `OSError` whose `errno` is `ENOSPC`, `1002` when it is an `S3UploadFailedError`, which the backend's ZIP upload SHALL raise for every upload failure that S3 or botocore reports, including a lost connection or a timeout that boto3 itself does not wrap, `1003` when the approved image hosts cannot be read from `IMAGE_HOSTS`, and `1000` for any other error. The worker SHALL mark the package `failed` with `{"error": "打包時發生錯誤，請稍後再試。（錯誤代碼：<code>）"}`, where `<code>` is the decimal value of the picked code, and SHALL NOT put the error's own message in the stored `error`. The worker SHALL also print exactly one line with `helper.log_event`, whatever the value of `DEBUG_MODE`, as a JSON object with `event` `package_failed`, `package_id`, `job_id`, `error_type` holding the class name of the error, `error_code` holding the code as an integer, and `error_meaning` holding the meaning of the code; the line SHALL NOT contain the error's own message. The backend SHALL keep one table that maps the value of each packaging error code to its meaning, and SHALL take `error_meaning` from that table by the code's value. The table SHALL also hold the code `1004`, which no error raised by the worker maps to and which the backend uses only for a package that did not finish before its deadline, as the requirement "Packages settle to failed after their deadline" describes. The backend SHALL build the stored `error` of every packaging error code from the same fixed sentence `打包時發生錯誤，請稍後再試。` followed by `（錯誤代碼：<code>）`.

#### Scenario: Successful packaging of all images

- **WHEN** the package worker processes a request with 10 valid image URLs
- **THEN** the worker downloads all 10 images, creates a ZIP file, uploads to S3 at `packages/{package_id}/images.zip`, and updates status to "completed" with `download_url`, `file_count: 10`, and `file_size` in bytes

#### Scenario: Partial download failure during packaging

- **WHEN** the worker fails to download 2 out of 10 images
- **THEN** the worker packages the 8 successfully downloaded images into the ZIP file and updates status to "completed" with `file_count: 8`

#### Scenario: Complete failure during packaging

- **WHEN** the worker fails to download any image
- **THEN** the worker updates the package status to "failed" with `{"error": "所有圖片下載失敗"}` and stores no ZIP

#### Scenario: Store images without compression in album order

- **GIVEN** a stored completed job whose `image_urls` are three approved image URLs whose file names are `a.jpg`, `b.jpg`, and `c.jpg`, in that order
- **WHEN** the package worker packages the job without `indices`
- **THEN** the stored ZIP has the entries `a.jpg`, `b.jpg`, and `c.jpg` in that order, every entry uses the `ZIP_STORED` method, and every entry holds the bytes that its URL returned

#### Scenario: Keep only the ZIP in the temporary directory

- **GIVEN** a stored completed job with 10 approved image URLs
- **WHEN** the package worker writes each downloaded image into the ZIP
- **THEN** after every write, the worker's temporary directory holds exactly one file, `images.zip`

#### Scenario: Hide the error of an unexpected packaging failure

- **GIVEN** a stored `processing` package for a completed job with 3 approved image URLs
- **WHEN** the package worker runs and the listed failure happens
- **THEN** the package becomes `failed` with the listed `error`, and the stored `error` contains neither `Errno` nor the error's own message
- **AND** standard output holds exactly one `package_failed` line with the package's `package_id` and `job_id`, the listed `error_type` and `error_code`, and the `error_meaning` of that code, and the line contains neither `Errno` nor the error's own message

##### Example: unexpected failures

| Failure | Stored `error` | `error_type` | `error_code` |
| --- | --- | --- | --- |
| writing the second image into the ZIP raises `OSError(28, "No space left on device")` | `打包時發生錯誤，請稍後再試。（錯誤代碼：1001）` | `OSError` | `1001` |
| uploading the ZIP to S3 fails with `AccessDenied`, which boto3 raises as `S3UploadFailedError` | `打包時發生錯誤，請稍後再試。（錯誤代碼：1002）` | `S3UploadFailedError` | `1002` |
| uploading the ZIP to S3 cannot connect to S3 (`EndpointConnectionError`), which the backend's upload wraps as `S3UploadFailedError` | `打包時發生錯誤，請稍後再試。（錯誤代碼：1002）` | `S3UploadFailedError` | `1002` |
| `IMAGE_HOSTS` is missing | `打包時發生錯誤，請稍後再試。（錯誤代碼：1003）` | `ImageHostsConfigurationError` | `1003` |
| writing the second image into the ZIP raises `PermissionError(13, "Permission denied")` | `打包時發生錯誤，請稍後再試。（錯誤代碼：1000）` | `PermissionError` | `1000` |

#### Scenario: Look up the meaning of every packaging error code

- **WHEN** the backend looks up the listed code value in its table of packaging error codes
- **THEN** it gets the listed meaning

##### Example: packaging error codes

| Code value | Meaning |
| --- | --- |
| `1000` | `其他非預期的錯誤` |
| `1001` | `打包服務的暫存空間不足` |
| `1002` | `ZIP 上傳到 S3 失敗` |
| `1003` | `圖片主機設定（IMAGE_HOSTS）無法使用` |
| `1004` | `打包沒有在期限內完成` |
| `9999` | `未知的錯誤代碼` |

#### Scenario: Give the packaging service room for a large ZIP

- **WHEN** the shared templates are evaluated with the production or the test parameter files
- **THEN** the packaging service function has `EphemeralStorage.Size` 2048

### Requirement: Package state is stored in S3

When a package is created, Python SHALL generate a new UUID as `package_id`, SHALL store the package state at `packages/{package_id}/{package_id}_results.json` with `package_id`, `status: "processing"`, `job_id`, `indices`, `cache_key`, `result: null`, `created_at` holding the current time in whole seconds, and `expires_at` holding `created_at` plus the package lifetime of the requirement "The package deadline outlasts the packaging service timeout", and SHALL store the cache index `{"package_id": <package_id>}` at `packages/cache/{cache_key}.json`. Both documents SHALL be stored before the package worker is invoked. The ZIP SHALL be stored at `packages/{package_id}/images.zip`, and the worker SHALL upload it before it marks the package `completed`. A download URL SHALL be an S3 pre-signed GET URL for that ZIP valid for 3600 seconds, generated anew on every request. A cache lookup SHALL return the stored package only when the cache index can be read, the package state's `status` is `completed`, and the ZIP existence check succeeds. Any S3 error while reading the cache index, including `AccessDenied` from a role without `s3:ListBucket`, and any S3 error while checking the ZIP, including the HTTP 403 that such a role receives there (reported with error code `403`, because a HEAD response has no body), SHALL count as no match, and so SHALL a package state that S3 reports as missing (`NoSuchKey`). Any other S3 error while reading the package state SHALL escape the handler, as a failed job read does.

#### Scenario: Create a new package job

- **GIVEN** a stored completed job `abc`, and the current time is 1900000000
- **WHEN** a package is created for `abc` with `indices: [0, 2]`
- **THEN** a new UUID is returned as `package_id`, `packages/{package_id}/{package_id}_results.json` holds `status: "processing"` with the job ID, the indices, the cache key, `created_at` 1900000000, and `expires_at` 1900000180, and `packages/cache/{cache_key}.json` holds that `package_id`, both written before the worker invocation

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

### Requirement: Package worker reports why a job cannot be packaged

The package worker SHALL decide from the stored job. It SHALL mark the package `failed` with `{"error": "原始任務不存在或無結果"}` when the job does not exist or is `completed` without a stored result, with the rejection message of the package request when the job is not `completed`, and with `{"error": "沒有可打包的圖片"}` when no image URL remains after applying `indices`; in each of these cases it SHALL NOT download any image or store a ZIP. When the package state document does not exist, the package worker SHALL NOT create it, SHALL NOT read the job, and SHALL end as the requirement "Each package runs its worker at most once" describes for the outcome `package_not_found`.

#### Scenario: Report why a job cannot be packaged

- **GIVEN** a stored `processing` package for the listed job state
- **WHEN** the package worker runs
- **THEN** the package becomes `failed` with the listed error and no ZIP is stored

##### Example: failure reasons

| Job state | `indices` | Stored error |
| --------- | --------- | ------------ |
| job document missing | `null` | `原始任務不存在或無結果` |
| regular, `processing` with `result: null` | `null` | `照片擷取尚未完成，請稍後再試。` |
| regular, `completed` with `result: null` | `null` | `原始任務不存在或無結果` |
| `completed` with 2 image URLs | `[]` | `沒有可打包的圖片` |
| `completed` with 2 image URLs | `[5, -1]` | `沒有可打包的圖片` |

#### Scenario: Leave a missing package state uncreated

- **GIVEN** a stored completed regular job and no package state for `gone-package`
- **WHEN** Lambda receives the package worker event for `gone-package`
- **THEN** no object exists at `packages/gone-package/gone-package_results.json` or `packages/gone-package/gone-package_logs.json`, no object exists under `jobs/gone-package/`, and the job service is not invoked
- **AND** standard output holds exactly one `package_worker_skipped` line with `package_id` `gone-package` and `reason` `package_not_found`

### Requirement: Package worker logs are stored under the package prefix

After every run that claims the package, as the requirement "Each package runs its worker at most once" describes, whether packaging completes or fails and whether its outcome is stored or ignored, the package worker SHALL store its collected log as `{"package_id": <package_id>, "logs": [...]}` at `packages/{package_id}/{package_id}_logs.json`. A run that does not claim the package SHALL NOT store a package log, so that it does not replace the log of an earlier run. Python SHALL write objects for a package only under `packages/`: at `packages/{package_id}/{package_id}_results.json`, `packages/{package_id}/images.zip`, `packages/{package_id}/{package_id}_logs.json`, and the package's cache index. The package worker SHALL NOT write any object under `jobs/{package_id}/`.

When storing the package log raises an error, the package worker SHALL print exactly one JSON line `{"event": "package_log_not_saved", "package_id": <package_id>, "error_type": <exception class name>}` regardless of `DEBUG_MODE`, SHALL return normally without raising, and SHALL leave the package state it already stored unchanged, so that Lambda does not retry the package worker event.

#### Scenario: Store the package log under the package prefix

- **GIVEN** a stored `processing` package
- **WHEN** the package worker finishes with `completed` or with `failed`
- **THEN** `packages/{package_id}/{package_id}_logs.json` holds `{"package_id": <package_id>, "logs": [...]}` with at least one entry
- **AND** no object exists under `jobs/{package_id}/`

##### Example: completed and failed runs

| Package worker outcome | Log location | Log document fields | Objects under `jobs/{package_id}/` |
| ---------------------- | ------------ | ------------------- | ---------------------------------- |
| `completed` with 1 image | `packages/{package_id}/{package_id}_logs.json` | `package_id`, `logs` | none |
| `failed` with `所有圖片下載失敗` because every image download fails | `packages/{package_id}/{package_id}_logs.json` | `package_id`, `logs` | none |

#### Scenario: Keep the earlier log when a repeated run is skipped

- **GIVEN** a package `p1` whose earlier run ended `completed` and stored its package log
- **WHEN** Lambda runs the package worker for `p1` again
- **THEN** the second run ends with `reason` `not_processing` and `packages/p1/p1_logs.json` still holds the earlier run's log

#### Scenario: Finish the package worker when the log cannot be stored

- **GIVEN** a stored `processing` package for a completed job with at least one image, and S3 raises an error when the package log is written
- **WHEN** the package worker runs
- **THEN** the package is `completed` with its ZIP stored, the worker returns without raising, and standard output holds exactly one line whose JSON has `event` equal to `package_log_not_saved`, the `package_id`, and `error_type`
- **AND** the `package_log_not_saved` line carries no field other than `event`, `package_id`, and `error_type`
