## MODIFIED Requirements

### Requirement: Package worker downloads images and creates ZIP

The package worker SHALL use `httpx.AsyncClient` to download images from Naver CDN concurrently, at most 8 images at a time. The worker SHALL keep each downloaded image in memory and SHALL NOT write it to a file of its own. When every download of a batch has finished, the worker SHALL write each image of that batch that downloaded successfully into one ZIP file named `images.zip` in a temporary directory under Lambda `/tmp`, using the Python `zipfile` module with the `ZIP_STORED` method, SHALL do so before it starts the next batch, and SHALL NOT keep the content of a batch once that batch has been written. The entries of the ZIP SHALL follow the order of the selected images in the job's published `image_urls`. From the first download until the upload, the worker's temporary directory SHALL hold no file other than `images.zip`. The packaging service function SHALL have 2048 MB of ephemeral storage. The worker SHALL upload the ZIP to S3 at `packages/{package_id}/images.zip` and update the package status to "completed" with a pre-signed S3 download URL valid for 1 hour.

An image whose download fails SHALL be left out of the ZIP, and the other images SHALL still be packaged. When no image downloads successfully, the worker SHALL mark the package `failed` with `{"error": "所有圖片下載失敗"}`. A failed write to the ZIP SHALL NOT be counted as a failed download of an image.

When the worker raises an error that no other requirement of this capability assigns a message to, such as a failed write to the ZIP, a full `/tmp`, a failed upload, or an `IMAGE_HOSTS` value that cannot be used, the worker SHALL pick a packaging error code for it: `1001` when the error is an `OSError` whose `errno` is `ENOSPC`, `1002` when it is an `S3UploadFailedError`, which the backend's ZIP upload SHALL raise for every upload failure that S3 or botocore reports, including a lost connection or a timeout that boto3 itself does not wrap, `1003` when the approved image hosts cannot be read from `IMAGE_HOSTS`, and `1000` for any other error. The worker SHALL mark the package `failed` with `{"error": "打包時發生錯誤，請稍後再試。（錯誤代碼：<code>）"}`, where `<code>` is the decimal value of the picked code, and SHALL NOT put the error's own message in the stored `error`. The worker SHALL also print exactly one line with `helper.log_event`, whatever the value of `DEBUG_MODE`, as a JSON object with `event` `package_failed`, `package_id`, `job_id`, `error_type` holding the class name of the error, `error_code` holding the code as an integer, and `error_meaning` holding the meaning of the code; the line SHALL NOT contain the error's own message. The backend SHALL keep one table that maps the value of each packaging error code to its meaning, and SHALL take `error_meaning` from that table by the code's value.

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
| `9999` | `未知的錯誤代碼` |

#### Scenario: Give the packaging service room for a large ZIP

- **WHEN** the shared templates are evaluated with the production or the test parameter files
- **THEN** the packaging service function has `EphemeralStorage.Size` 2048

### Requirement: The packaging service serves only package routes and package workers

Each environment SHALL run the packaging rules in a packaging service function separate from the photo function and the job service function. The packaging service entry (`packager_app.lambda_handler`) SHALL hand an HTTP API event, meaning an object whose `requestContext` is an object holding an `http` object, to the package routes as the requirement "The packaging service answers the package routes" describes, and SHALL hand an object carrying `_async_worker` to `workers.dispatch`, which runs only the `package` worker and ignores every other worker type with a `worker_event_ignored` line. Every other event, including an object with an `op` field, an event that is not a JSON object, and an object whose `requestContext` is not an object, SHALL be ignored: the entry SHALL print exactly one line with `helper.log_event`, whatever the value of `DEBUG_MODE`, as the JSON object `{"event": "event_ignored", "reason": "unsupported_event"}`, SHALL return `None`, and SHALL NOT raise, read or write any S3 object, or invoke any function. How the package routes call the package rules is defined only by the requirement "The packaging service answers the package routes".

#### Scenario: Ignore events the packaging service does not serve

- **WHEN** the packaging service receives the listed event
- **THEN** it returns `None` without raising, prints one `event_ignored` line with `reason: "unsupported_event"`, and makes no S3 call and no function invocation

##### Example: ignored events

| Event | Notes |
| --- | --- |
| `{"op": "request_package", "job_id": "j1", "indices": [0]}` | the internal request the photo function used to send |
| `{"op": "get_package", "package_id": "p1"}` | the internal request the photo function used to send |
| the string `"requestContext http"` | not a JSON object |
| `{"requestContext": "http"}` | `requestContext` is not an object |
