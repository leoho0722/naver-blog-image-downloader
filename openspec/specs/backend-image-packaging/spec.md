# backend-image-packaging Specification

## Purpose

後端圖片打包服務——接收 job_id 與可選 indices，從 Naver CDN 下載圖片、打包為 ZIP、上傳至 S3，回傳 pre-signed 下載連結。支援快取機制，相同 job_id + indices 的重複請求直接回傳現有 ZIP。

## Requirements

### Requirement: Package requests accept job_id and optional indices

The packaging service's route `POST /api/packages` SHALL accept a request body with a `job_id` (required) and an optional `indices` array of integers. When `indices` is omitted, all images from the original job SHALL be packaged. The route SHALL return HTTP 202 with a `package_id` and `status: "processing"` for a new package job. Completed Go extraction jobs and completed Python extraction jobs SHALL both be eligible for this same package request. Selection indexes SHALL refer to the published `image_urls` order of the supplied job. Python SHALL check that the job, whether an AI job or a regular job, has a stored `completed` status before cache lookup, dispatch, or worker downloads. The package request SHALL reject a job without persisted completion with HTTP 409. The rejection message SHALL depend on whether the job is an AI job, SHALL state that extraction failed for a `failed` job, and SHALL state that extraction is still running for any other status; the package worker SHALL record the same message when the job it receives is not completed. When an AI job document has malformed AI fields, such as an `expires_at` that cannot be parsed, the package request SHALL return HTTP 500 with an `error` message and no package status, the package worker SHALL mark the package as failed with an `error` message, and neither condition SHALL escape as an unhandled Lambda error. When `indices` is present but is not an array of integers, the package request SHALL return HTTP 400 with an `error` message and SHALL NOT create a package. The package worker SHALL ignore each index outside the range from `0` to `N - 1`, where `N` is the number of published images, including every negative index, and SHALL package the remaining images.

#### Scenario: Package all images from a completed job

- **WHEN** client sends `POST /api/packages` with `{ "job_id": "<valid-job-id>" }` and the job status is "completed"
- **THEN** the system returns HTTP 202 with `{ "package_id": "<uuid>", "status": "processing" }`

#### Scenario: Package selected images by indices

- **WHEN** client sends `POST /api/packages` with `{ "job_id": "<valid-job-id>", "indices": [0, 2, 4] }`
- **THEN** the system packages only the images at positions 0, 2, and 4 from the job's `image_urls` array

#### Scenario: Package request with invalid job_id

- **WHEN** client sends `POST /api/packages` with `{ "job_id": "<non-existent-id>" }`
- **THEN** the system returns HTTP 404 with `{ "error": "任務不存在" }`

#### Scenario: Package request with missing job_id

- **WHEN** client sends `POST /api/packages` with `{}`
- **THEN** the system returns HTTP 400 with `{ "error": "缺少 job_id 參數" }`

#### Scenario: Download the first and third photos of a completed Go job

- **GIVEN** a completed Go job in the test environment publishes an ordered list of 10 valid article photos
- **WHEN** the client requests its first and third photos using `indices: [0, 2]` and polls the package to completion
- **THEN** the package routes return an S3 pre-signed URL whose ZIP contains exactly the first and third photos from the published list

#### Scenario: Reject packaging for an incomplete job

- **GIVEN** an AI job or a regular job has the listed persisted status
- **WHEN** a client requests a ZIP for the job
- **THEN** the package request returns HTTP 409 with the listed message, without returning a cached package, creating a package, or starting a package worker

##### Example: Rejection message by job kind and status

| Job kind | Persisted status | HTTP status | `error` |
| --- | --- | --- | --- |
| AI | `processing` | 409 | `AI 解析尚未完成，請稍後再試。` |
| AI | `failed` | 409 | `AI 解析已失敗，無法打包，請重新提交文章。` |
| regular | `processing` | 409 | `照片擷取尚未完成，請稍後再試。` |
| regular | `failed` | 409 | `照片擷取已失敗，無法打包，請重新提交文章。` |

#### Scenario: Report malformed AI job data when packaging

- **GIVEN** an AI job document whose `expires_at` cannot be parsed
- **WHEN** a client requests a ZIP for the job, or a package worker receives that job
- **THEN** the package request returns HTTP 500 with an `error` message and no package status, and the package worker marks the package as failed with an `error` message

#### Scenario: Reject indices that are not integers

- **WHEN** a client sends `POST /api/packages` with `{ "job_id": "<valid-job-id>", "indices": [0, "2"] }`
- **THEN** the route returns HTTP 400 with an `error` message and creates no package

#### Scenario: Skip indices outside the published range

- **GIVEN** a completed job with 3 published images
- **WHEN** the package worker processes `indices: [0, -100, 2, 7]`
- **THEN** the ZIP contains the first and third images and the package completes

#### Scenario: Skip negative indices

- **GIVEN** a completed job with 3 published images
- **WHEN** the package worker processes `indices: [-1, 1]`
- **THEN** the ZIP contains only the second image and the package completes


<!-- @trace
source: 04-forward-photo-submissions-to-job-service
updated: 2026-12-18
code:
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/parser.go
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/helper.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/packager/api.py
  - apps/backend/src/packager/fetcher.py
  - apps/backend/src/packager/filenames.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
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
  - infra/ai-parser.yaml
  - infra/photo-resources.yaml
tests:
  - apps/backend-go/candidates_test.go
  - apps/backend-go/infra_contract_test.go
  - apps/backend-go/parser_test.go
  - apps/backend-go/secret_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_helper_log_event.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_submission_forward.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_resource_routes.py
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/shared/photo_resources_test.go
-->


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

---
### Requirement: Package cache reuses existing ZIP for same job and indices

When a package request arrives, the system SHALL compute a cache key from `job_id` and sorted `indices` (using `SHA-256(job_id + ":" + sorted(indices).join(","))`, first 16 characters). The system SHALL query existing packages in S3 for a matching `cache_key` with status "completed". If a matching completed package is found and the ZIP file still exists in S3, the system SHALL return HTTP 200 with the existing `package_id` and a freshly generated pre-signed URL, without triggering a new worker. If no match is found, the system SHALL proceed with creating a new package.

#### Scenario: Reuse existing completed package

- **WHEN** client sends `POST /api/packages` with `{ "job_id": "abc", "indices": [0, 1, 2] }` and a completed package with the same cache key exists in S3
- **THEN** the system returns HTTP 200 with the existing `package_id`, a new pre-signed `download_url`, `file_count`, and `file_size`

#### Scenario: No cache match proceeds normally

- **WHEN** client sends `POST /api/packages` with `{ "job_id": "abc", "indices": [0, 1, 2] }` and no completed package with matching cache key exists
- **THEN** the system creates a new package job and returns HTTP 202 with a new `package_id`

#### Scenario: Cache key with all images (no indices)

- **WHEN** client sends `POST /api/packages` with `{ "job_id": "abc" }` without indices and a cached package for all images exists
- **THEN** the system returns the cached result (cache key uses `"all"` as the indices component)

#### Scenario: Expired cache (ZIP deleted by lifecycle)

- **WHEN** a completed package exists in metadata but the ZIP file has been deleted by S3 lifecycle policy
- **THEN** the system treats it as a cache miss and creates a new package


<!-- @trace
source: 04-forward-photo-submissions-to-job-service
updated: 2026-12-18
code:
  - .github/workflows/web-ci.yml
  - CLAUDE.md
  - README.md
  - apps/backend/.env.example
  - apps/backend/.envExample
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/requirements.txt
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/job_store/__init__.py
  - apps/backend/src/job_store/package.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/packager/api.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/request_body.py
  - apps/backend/src/response_builder.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/job_responses.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/package_responses.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/routes/photos.py
  - apps/backend/uv.lock
  - apps/web/.env.example
  - apps/web/.gitkeep
  - apps/web/CLAUDE.md
  - apps/web/index.html
  - apps/web/package.json
  - apps/web/public/favicon.svg
  - apps/web/public/icons.svg
  - apps/web/public/icons/icon_default.png
  - apps/web/public/icons/icon_new.png
  - apps/web/src/App.tsx
  - apps/web/src/components/blog-input/BlogInputForm.tsx
  - apps/web/src/components/blog-input/FetchProgress.tsx
  - apps/web/src/components/download/DownloadProgress.tsx
  - apps/web/src/components/gallery/ImageViewer.tsx
  - apps/web/src/components/gallery/PhotoCard.tsx
  - apps/web/src/components/gallery/PhotoGrid.tsx
  - apps/web/src/components/gallery/SelectionToolbar.tsx
  - apps/web/src/components/layout/RootLayout.tsx
  - apps/web/src/components/settings/LanguageSwitcher.tsx
  - apps/web/src/components/settings/SettingsDrawer.tsx
  - apps/web/src/components/settings/ThemeSwitcher.tsx
  - apps/web/src/index.css
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/photos.ts
  - apps/web/src/lib/api/types.ts
  - apps/web/src/lib/config/api.ts
  - apps/web/src/lib/hooks/use-clipboard.ts
  - apps/web/src/lib/hooks/use-polling.ts
  - apps/web/src/lib/i18n/config.ts
  - apps/web/src/lib/i18n/messages/en.json
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/web/src/lib/services/blog-id.ts
  - apps/web/src/lib/services/url-validator.ts
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/src/lib/stores/use-download-store.ts
  - apps/web/src/lib/stores/use-gallery-store.ts
  - apps/web/src/lib/stores/use-settings-store.ts
  - apps/web/src/main.tsx
  - apps/web/src/pages/GalleryPage.tsx
  - apps/web/src/pages/HomePage.tsx
  - apps/web/src/pages/NotFoundPage.tsx
  - apps/web/src/routes.tsx
  - apps/web/tsconfig.json
  - apps/web/tsconfig.tsbuildinfo
  - apps/web/vite.config.ts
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
  - apps/web/src/__tests__/components/gallery/PhotoCard.test.tsx
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/lib/hooks/use-polling.test.ts
  - apps/web/src/__tests__/lib/services/blog-id.test.ts
  - apps/web/src/__tests__/lib/services/url-validator.test.ts
  - apps/web/src/__tests__/lib/stores/use-gallery-store.test.ts
  - apps/web/src/__tests__/setup.ts
-->

---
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


<!-- @trace
source: expire-and-claim-packages
updated: 2026-12-20
code:
  - .archify/architecture-naver-backend-20261220-110258/naver-backend.html
  - .archify/architecture-naver-backend-go-20261220-110258/naver-backend-go.html
  - .archify/architecture-naver-overview-20261220-114300/naver-overview.html
  - .github/workflows/backend-cd.yml
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/web-cd.yml
  - .github/workflows/web-ci.yml
  - CLAUDE.md
  - README.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/article.go
  - apps/backend-go/http.go
  - apps/backend-go/submission_error_codes.go
  - apps/backend/.env.example
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/packager/archive.py
  - apps/backend/src/packager/error_codes.py
  - apps/backend/src/packager/fetcher.py
  - apps/backend/src/packager/repository.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/request_body.py
  - apps/backend/src/response_builder.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/storage/s3.py
  - apps/backend/src/submission_request_errors.py
  - apps/backend/uv.lock
  - apps/web/.env.example
  - apps/web/CLAUDE.md
  - apps/web/index.html
  - apps/web/package.json
  - apps/web/public/favicon.svg
  - apps/web/public/icons.svg
  - apps/web/src/App.tsx
  - apps/web/src/components/blog-input/BlogInputForm.tsx
  - apps/web/src/components/blog-input/FetchProgress.tsx
  - apps/web/src/components/download/DownloadProgress.tsx
  - apps/web/src/components/gallery/ImageViewer.tsx
  - apps/web/src/components/gallery/PhotoCard.tsx
  - apps/web/src/components/gallery/PhotoGrid.tsx
  - apps/web/src/components/gallery/SelectionToolbar.tsx
  - apps/web/src/components/settings/LanguageSwitcher.tsx
  - apps/web/src/components/settings/SettingsDrawer.tsx
  - apps/web/src/components/settings/ThemeSwitcher.tsx
  - apps/web/src/index.css
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/photos.ts
  - apps/web/src/lib/api/types.ts
  - apps/web/src/lib/config/api.ts
  - apps/web/src/lib/hooks/use-clipboard.ts
  - apps/web/src/lib/hooks/use-polling.ts
  - apps/web/src/lib/i18n/config.ts
  - apps/web/src/lib/i18n/messages/en.json
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/web/src/lib/services/blog-id.ts
  - apps/web/src/lib/services/url-validator.ts
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/src/lib/stores/use-download-store.ts
  - apps/web/src/lib/stores/use-gallery-store.ts
  - apps/web/src/lib/stores/use-settings-store.ts
  - apps/web/src/main.tsx
  - apps/web/src/pages/GalleryPage.tsx
  - apps/web/src/pages/HomePage.tsx
  - apps/web/src/pages/NotFoundPage.tsx
  - apps/web/src/routes.tsx
  - apps/web/tsconfig.json
  - apps/web/tsconfig.tsbuildinfo
  - apps/web/vite.config.ts
  - contracts/job/README.md
  - contracts/job/submission_request_errors.json
  - infra/README.md
  - infra/contract/platform/doc.go
  - infra/contract/shared/doc.go
  - infra/photo-resources.yaml
  - infra/platform/VERSION
  - infra/platform/photo-storage.yaml
tests:
  - apps/backend-go/article_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/main_test.go
  - apps/backend-go/submission_error_codes_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_package_deadline.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_error_codes.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_submission_request_errors.py
  - apps/web/src/__tests__/components/gallery/PhotoCard.test.tsx
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/lib/hooks/use-polling.test.ts
  - apps/web/src/__tests__/lib/services/blog-id.test.ts
  - apps/web/src/__tests__/lib/services/url-validator.test.ts
  - apps/web/src/__tests__/lib/stores/use-gallery-store.test.ts
  - apps/web/src/__tests__/setup.ts
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/platform/go_handler_path_test.go
  - infra/contract/shared/package_lifetime_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/checkout_uv_rules_test.go
  - infra/contract/workflows/ci_trigger_names_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/main_snapshot_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
  - infra/contract/workflows/release_lines_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - infra/contract/workflows/version_cross_check_behavior_test.go
-->

---
### Requirement: Package status route returns current state

The packaging service's route `GET /api/packages/{package_id}` SHALL take the package identifier from the path and SHALL return the current packaging state from S3. A request whose identifier is missing, is not a string, or is an empty string SHALL return HTTP 400 with `{ "error": "缺少 package_id 參數" }` without reading S3.

#### Scenario: Query processing package

- **WHEN** client sends `GET /api/packages/<uuid>` and packaging is in progress
- **THEN** the system returns HTTP 200 with `{ "package_id": "<uuid>", "status": "processing" }`

#### Scenario: Query completed package

- **WHEN** client sends `GET /api/packages/<uuid>` and packaging is completed
- **THEN** the system returns HTTP 200 with `{ "package_id": "<uuid>", "status": "completed", "download_url": "<s3-presigned-url>", "file_count": <N>, "file_size": <bytes> }`

#### Scenario: Query failed package

- **WHEN** client sends `GET /api/packages/<uuid>` and packaging failed
- **THEN** the system returns HTTP 500 with `{ "package_id": "<uuid>", "status": "failed", "error": "<message>" }`

#### Scenario: Query non-existent package

- **WHEN** client sends `GET /api/packages/<non-existent>`
- **THEN** the system returns HTTP 404 with `{ "error": "打包任務不存在" }`

#### Scenario: Query without a package ID

- **GIVEN** any stored packages
- **WHEN** the packaging service receives `GET /api/packages/{package_id}` with `pathParameters` `{"package_id": ""}`
- **THEN** the system returns HTTP 400 with `{ "error": "缺少 package_id 參數" }` and reads nothing from S3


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
  - apps/backend/tests/test_ai_image_download.py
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
  - apps/backend/tests/test_routes.py
-->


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

---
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


<!-- @trace
source: expire-and-claim-packages
updated: 2026-12-20
code:
  - .archify/architecture-naver-backend-20261220-110258/naver-backend.html
  - .archify/architecture-naver-backend-go-20261220-110258/naver-backend-go.html
  - .archify/architecture-naver-overview-20261220-114300/naver-overview.html
  - .github/workflows/backend-cd.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/web-cd.yml
  - README.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/article.go
  - apps/backend-go/http.go
  - apps/backend-go/submission_error_codes.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/packager/error_codes.py
  - apps/backend/src/packager/repository.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/request_body.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/submission_request_errors.py
  - apps/backend/uv.lock
  - apps/web/CLAUDE.md
  - apps/web/package.json
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/photos.ts
  - contracts/job/README.md
  - contracts/job/submission_request_errors.json
  - infra/README.md
  - infra/contract/platform/doc.go
  - infra/contract/shared/doc.go
  - infra/photo-resources.yaml
  - infra/platform/VERSION
  - infra/platform/photo-storage.yaml
tests:
  - apps/backend-go/article_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/main_test.go
  - apps/backend-go/submission_error_codes_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_package_deadline.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_error_codes.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_routes.py
  - apps/backend/tests/test_submission_request_errors.py
  - infra/contract/shared/package_lifetime_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/main_snapshot_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
-->

---
### Requirement: Async worker dispatch supports package type

建立新打包的提交 SHALL 由打包服務處理：打包服務 SHALL 以這次被呼叫的函式 ARN 呼叫自己，`InvocationType` 是 `"Event"`，payload 是 `{"_async_worker": true, "_worker_type": "package", "package_id": <package_id>, "job_id": <job_id>, "indices": <indices 或 null>}`。打包服務入口與照片函式入口 SHALL 各自把帶有 `_async_worker` 鍵的事件都當成 worker 事件，不論它的值是什麼。打包服務入口收到 `_worker_type: "package"` 的 worker 事件時，SHALL 以事件的 `package_id`、`job_id` 與 `indices` 執行打包 worker；SHALL 忽略其他每一種 worker 事件，包括沒有 `_worker_type` 的。照片函式入口 SHALL 忽略 `_worker_type` 存在而且不是 `photos` 的每一種 worker 事件，包括 `package`。忽略 worker 事件的入口 SHALL 直接返回，不寫入 S3、不呼叫函式、不拋出錯誤，不論同一個行程還載入了哪些 worker 模組。

入口每次忽略一個 worker 事件，不論 `DEBUG_MODE` 是什麼，SHALL 在標準輸出印出剛好一行紀錄。這一行 SHALL 是沒有前綴的單一 JSON 物件，而且只含 UTF-8 能編碼的字元。UTF-8 無法編碼的字元，例如落單的代理字元，SHALL 寫成 JSON 的 `\uXXXX` 跳脫，讓解析這一行得到的欄位值和原值相同。唯一的例外是值裡有高位代理字元緊接著低位代理字元的兩個字元：JSON 把這一對跳脫讀成一個字元，所以解析後是合成的那一個字元。這一行 SHALL 有下列欄位：

- `event`：字串 `worker_event_ignored`。
- `reason`：事件的 `_worker_type` 存在但不是字串時是 `invalid_type`；worker 類型是字串、但這個入口不執行它時是 `not_accepted`；入口會執行這個 worker 類型、但沒有任何載入的 worker 模組登記它時是 `not_registered`。
- `worker_type`：事件的 `_worker_type` 是字串時是它的值，事件沒有 `_worker_type` 時是 `photos`，`_worker_type` 不是字串時是 `null`。
- `accepted_types`：這個入口會執行的 worker 類型，由小到大排序的字串陣列。
- `job_id` 與 `package_id`：只有事件帶的值是字串時才照抄，否則沒有這個欄位。

執行 worker 的入口 SHALL NOT 對那個事件印出 `worker_event_ignored`。印出這一行 SHALL NOT 改變入口的回傳值，也 SHALL NOT 拋出錯誤。

#### Scenario: Package worker triggered by async invoke

- **GIVEN** 已完成的任務有一個 `processing` 的打包
- **WHEN** 打包服務收到 `{ "_async_worker": true, "_worker_type": "package", "package_id": "...", "job_id": "...", "indices": [...] }`
- **THEN** 打包 worker 以事件的資料執行，打包離開 `processing`，入口沒有印出 `worker_event_ignored`

#### Scenario: Dispatch the package worker from a new package request

- **GIVEN** 已完成的任務，指定的 indices 沒有可重用的打包
- **WHEN** 用戶端送出 `POST /api/packages`，本文是 `{"job_id": <job_id>, "indices": [0]}`
- **THEN** 打包服務以 `InvocationType: "Event"` 呼叫自己的函式 ARN 一次，payload 是帶新的 `package_id`、`job_id` 與 `[0]` 的 `package` worker 事件

#### Scenario: Ignore a worker event that the entry does not run

- **GIVEN** 任何已保存的任務與打包
- **WHEN** 表列的入口收到表列的 worker 事件
- **THEN** 入口回傳 `None`，沒有寫入 S3、呼叫函式或拋出錯誤，並印出剛好一行 `worker_event_ignored`，其他欄位等於表列的欄位

##### Example: Ignored worker events

| 入口 | 事件 | `event` 以外的欄位 |
| --- | --- | --- |
| 打包服務 | `{"_async_worker": true, "_worker_type": "thumbnail", "job_id": "abc"}` | `{"reason": "not_accepted", "worker_type": "thumbnail", "accepted_types": ["package"], "job_id": "abc"}` |
| 打包服務 | `{"_async_worker": true, "_worker_type": "photos", "job_id": "abc", "blog_url": "https://blog.naver.com/a/1"}` | `{"reason": "not_accepted", "worker_type": "photos", "accepted_types": ["package"], "job_id": "abc"}` |
| 打包服務 | `{"_async_worker": true, "job_id": "abc", "blog_url": "https://blog.naver.com/a/1"}` | `{"reason": "not_accepted", "worker_type": "photos", "accepted_types": ["package"], "job_id": "abc"}` |
| 照片函式 | `{"_async_worker": true, "_worker_type": "thumbnail", "job_id": "abc"}` | `{"reason": "not_accepted", "worker_type": "thumbnail", "accepted_types": ["photos"], "job_id": "abc"}` |
| 照片函式 | `{"_async_worker": true, "_worker_type": "package", "package_id": "p1", "job_id": "abc", "indices": null}` | `{"reason": "not_accepted", "worker_type": "package", "accepted_types": ["photos"], "job_id": "abc", "package_id": "p1"}` |
| 照片函式 | `{"_async_worker": true, "_worker_type": ["photos"], "job_id": "abc"}` | `{"reason": "invalid_type", "worker_type": null, "accepted_types": ["photos"], "job_id": "abc"}` |

#### Scenario: Log a worker type that no loaded module registers

- **GIVEN** 一個會執行 `package`、`photos` 與 `unknown` 的入口，沒有任何載入的 worker 模組登記 `unknown`
- **WHEN** 入口收到 `{"_async_worker": true, "_worker_type": "unknown", "job_id": 7}`
- **THEN** 入口沒有執行 worker，回傳 `None`，沒有錯誤，並印出剛好一行 `{"event": "worker_event_ignored", "reason": "not_registered", "worker_type": "unknown", "accepted_types": ["package", "photos", "unknown"]}`；因為事件的 `job_id` 不是字串，所以沒有 `job_id` 欄位

#### Scenario: Log an ignored event whose identifier UTF-8 cannot encode

- **GIVEN** 一個只執行 `photos` 的入口，標準輸出以嚴格的 UTF-8 編碼
- **WHEN** 入口收到 `{"_async_worker": true, "_worker_type": "thumbnail", "job_id": "\ud800"}`，`job_id` 是落單的代理字元
- **THEN** 入口沒有執行 worker，回傳 `None`，沒有錯誤，並印出剛好一行合法的 UTF-8；`job_id` 的值寫成 JSON 跳脫 `\ud800`，解析後得到 `{"event": "worker_event_ignored", "reason": "not_accepted", "worker_type": "thumbnail", "accepted_types": ["photos"], "job_id": "\ud800"}`


<!-- @trace
source: recover-package-claims-and-settlements
updated: 2026-12-24
code:
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/helper.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/request_body.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - infra/README.md
  - apps/backend/src/storage/s3.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/packager/repository.py
  - apps/backend/src/packager/archive.py
  - apps/backend/src/packager/error_codes.py
tests:
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_helper_log_event.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_workers.py
  - apps/backend/tests/test_package_deadline.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_archive.py
-->

---
### Requirement: Python validates downloads for every job

For every job, whether an AI job or a regular job, Python SHALL validate each selected image URL and every redirect destination against the approved image hosts before requesting it. Python SHALL read the approved image hosts from the `IMAGE_HOSTS` environment variable as a comma-separated list. The list SHALL be non-empty, SHALL contain only hosts among `postfiles.pstatic.net`, `mblogthumb-phinf.pstatic.net`, and `blogfiles.pstatic.net`, and SHALL NOT repeat a host; when the variable is missing or invalid, the package worker SHALL mark the package `failed` with an `error` message without downloading any image. A URL or redirect destination SHALL be accepted only when it uses HTTPS, its host is an approved host, and it has no user information and no explicit port. Python SHALL follow at most 4 redirects for one photo and SHALL NOT request a destination that fails validation. A photo whose URL or redirect destination is rejected, or that needs more than 4 redirects, SHALL count as a failed download. When a URL or redirect destination can be parsed but fails this validation, Python SHALL write one JSON log line to standard output, regardless of debug mode, containing `event: "image_host_blocked"`, `package_id`, `job_id`, `parser` (`ai` or `regular`), `stage` (`url` or `redirect`), `scheme`, and `host`, and SHALL NOT include the user information, path, or query of the URL; the package log SHALL receive the same entry. Each downloaded photo SHALL have a safe, unique file name in the ZIP. The file name SHALL keep Unicode letters, digits, `_`, `.`, and `-` from the decoded source file name and SHALL replace every other character with `_`. A source name that is empty, `.`, `..`, undecodable, or contains a path separator or control character SHALL become `photo_<position>.jpg`, where `<position>` is the photo's 1-based position in the job's published `image_urls`. Leading and trailing `.`, `_`, and `-` SHALL be removed from the name before its extension, and a name whose extension is missing or is not 1 to 12 ASCII letters or digits SHALL end with `.jpg`. When a name repeats another name in the same ZIP without regard to letter case, or equals `images.zip`, the later photo SHALL receive `_2`, `_3`, and so on before its extension. The file name SHALL be at most 255 UTF-8 bytes and truncation SHALL NOT split a multi-byte character. Existing package status and partial-download behavior SHALL apply.

#### Scenario: Reject an image URL or redirect outside the approved hosts

- **GIVEN** a job result includes a URL outside the approved hosts or a URL that redirects outside the approved hosts
- **WHEN** the Python worker packages that job
- **THEN** the worker does not issue a request to the disallowed destination, counts that photo as a failed download, and writes one `image_host_blocked` log line for it

##### Example: Blocked destinations

| Job kind | Requested URL | Redirect `Location` | Logged `stage` | Logged `scheme` | Logged `host` |
| --- | --- | --- | --- | --- | --- |
| regular | `https://images.example/a.jpg` | none | `url` | `https` | `images.example` |
| regular | `http://postfiles.pstatic.net/a.jpg` | none | `url` | `http` | `postfiles.pstatic.net` |
| AI | `https://postfiles.pstatic.net/a.jpg` | `https://images.example/b.jpg` | `redirect` | `https` | `images.example` |

#### Scenario: Download photos from every approved host

- **GIVEN** `IMAGE_HOSTS` is `postfiles.pstatic.net,mblogthumb-phinf.pstatic.net,blogfiles.pstatic.net` and a stored completed regular job whose `image_urls` are the listed HTTPS URLs, none of which redirects
- **WHEN** the package worker packages them without `indices`
- **THEN** the worker requests each listed URL, the package becomes `completed` with `file_count` 3, and no `image_host_blocked` log line is written

##### Example: Approved image hosts

| Image URL |
| --- |
| `https://postfiles.pstatic.net/a/first.jpg?type=w3840` |
| `https://mblogthumb-phinf.pstatic.net/b/second.jpg?type=w3840` |
| `https://blogfiles.pstatic.net/c/third.gif?type=w3840` |

#### Scenario: Limit the number of redirects

- **GIVEN** a photo URL on an approved host that redirects the listed number of times, every destination being on an approved host
- **WHEN** the Python worker packages a regular job containing that photo
- **THEN** the photo has the listed outcome, and no request is issued after the fourth redirect

##### Example: Redirect count

| Redirects before the image | Outcome |
| --- | --- |
| 4 | downloaded |
| 5 | failed download |

#### Scenario: Fail the package when the approved hosts are not configured

- **GIVEN** `IMAGE_HOSTS` is missing, or lists a host other than `postfiles.pstatic.net`, `mblogthumb-phinf.pstatic.net`, and `blogfiles.pstatic.net`
- **WHEN** the Python worker packages a completed regular job
- **THEN** the package becomes `failed` with an `error` message and no image is requested

#### Scenario: Preserve distinct photos with the same source file name

- **GIVEN** two verified selected photos come from distinct image URLs whose file names match
- **WHEN** the Python worker creates the ZIP
- **THEN** the ZIP contains both photos as separately named file entries

#### Scenario: Keep a Korean source file name

- **GIVEN** a verified photo URL whose path ends with a percent-encoded Korean file name
- **WHEN** the Python worker creates the ZIP
- **THEN** the ZIP entry uses the decoded Korean file name

##### Example: Decode a Korean file name

- **GIVEN** the selected image URL path ends with `%EC%82%AC%EC%A7%84_1.jpg`
- **WHEN** the Python worker creates the ZIP
- **THEN** the ZIP entry is named `사진_1.jpg`

#### Scenario: Truncate a long Unicode file name by bytes

- **GIVEN** a verified photo URL whose decoded file name has a stem of 100 Korean characters and the extension `.jpg`
- **WHEN** the Python worker creates the ZIP
- **THEN** the ZIP entry name is valid UTF-8, ends with `.jpg`, and is at most 255 bytes

#### Scenario: Name an undecodable photo by its album position

- **GIVEN** a client selects `indices: [0, 2]` and the third photo's source file name cannot be decoded
- **WHEN** the Python worker creates the ZIP
- **THEN** the ZIP entry for that photo is named `photo_3.jpg`

#### Scenario: Name regular-job photos in the ZIP

- **GIVEN** a stored completed regular job whose `image_urls` are the listed URLs, in the listed order
- **WHEN** the package worker packages them without `indices`
- **THEN** the ZIP entries carry the listed names

##### Example: regular-job ZIP entry names

| Image URL | ZIP entry name |
| --- | --- |
| `https://postfiles.pstatic.net/a/IMG%201234%20(1).jpg?type=w3840` | `IMG_1234__1.jpg` |
| `https://postfiles.pstatic.net/b/IMG%201234%20(1).jpg?type=w3840` | `IMG_1234__1_2.jpg` |
| `https://postfiles.pstatic.net/a/photo?type=w3840&ext=.png` | `photo.jpg` |
| `https://postfiles.pstatic.net/a/..%2F..%2Fx.jpg?type=w3840` | `photo_4.jpg` |


<!-- @trace
source: unify-packaging-rules
updated: 2026-12-11
code:
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/parser.go
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/helper.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/packager/fetcher.py
  - apps/backend/src/packager/filenames.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/routes/photos.py
  - apps/backend/uv.lock
  - infra/README.md
  - infra/ai-parser.yaml
  - infra/photo-resources.yaml
tests:
  - apps/backend-go/candidates_test.go
  - apps/backend-go/infra_contract_test.go
  - apps/backend-go/parser_test.go
  - apps/backend-go/secret_test.go
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_helper_log_event.py
  - apps/backend/tests/test_packaging_flow.py
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/shared/photo_resources_test.go
-->

---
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


<!-- @trace
source: expire-and-claim-packages
updated: 2026-12-20
code:
  - .archify/architecture-naver-backend-20261220-110258/naver-backend.html
  - .archify/architecture-naver-backend-go-20261220-110258/naver-backend-go.html
  - .archify/architecture-naver-overview-20261220-114300/naver-overview.html
  - .github/workflows/backend-cd.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/web-cd.yml
  - README.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/article.go
  - apps/backend-go/http.go
  - apps/backend-go/submission_error_codes.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/packager/error_codes.py
  - apps/backend/src/packager/repository.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/request_body.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/storage/keys.py
  - apps/backend/src/submission_request_errors.py
  - apps/backend/uv.lock
  - apps/web/CLAUDE.md
  - apps/web/package.json
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/photos.ts
  - contracts/job/README.md
  - contracts/job/submission_request_errors.json
  - infra/README.md
  - infra/contract/platform/doc.go
  - infra/contract/shared/doc.go
  - infra/photo-resources.yaml
  - infra/platform/VERSION
  - infra/platform/photo-storage.yaml
tests:
  - apps/backend-go/article_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/main_test.go
  - apps/backend-go/submission_error_codes_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_package_deadline.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_error_codes.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_routes.py
  - apps/backend/tests/test_submission_request_errors.py
  - infra/contract/shared/package_lifetime_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/main_snapshot_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
-->

---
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


<!-- @trace
source: expire-and-claim-packages
updated: 2026-12-20
code:
  - .archify/architecture-naver-backend-20261220-110258/naver-backend.html
  - .archify/architecture-naver-backend-go-20261220-110258/naver-backend-go.html
  - .archify/architecture-naver-overview-20261220-114300/naver-overview.html
  - .github/workflows/backend-cd.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/web-cd.yml
  - README.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/article.go
  - apps/backend-go/http.go
  - apps/backend-go/parser.go
  - apps/backend-go/submission_error_codes.go
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/helper.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/packager/error_codes.py
  - apps/backend/src/packager/fetcher.py
  - apps/backend/src/packager/filenames.py
  - apps/backend/src/packager/repository.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/request_body.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/storage/keys.py
  - apps/backend/src/submission_request_errors.py
  - apps/backend/uv.lock
  - apps/web/CLAUDE.md
  - apps/web/package.json
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/photos.ts
  - contracts/job/README.md
  - contracts/job/submission_request_errors.json
  - infra/README.md
  - infra/ai-parser.yaml
  - infra/contract/platform/doc.go
  - infra/contract/shared/doc.go
  - infra/photo-resources.yaml
  - infra/platform/VERSION
  - infra/platform/photo-storage.yaml
tests:
  - apps/backend-go/article_test.go
  - apps/backend-go/candidates_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/infra_contract_test.go
  - apps/backend-go/main_test.go
  - apps/backend-go/parser_test.go
  - apps/backend-go/secret_test.go
  - apps/backend-go/submission_error_codes_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_helper_log_event.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_package_deadline.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_error_codes.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_submission_request_errors.py
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/shared/package_lifetime_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/main_snapshot_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
-->

---
### Requirement: Packaging service loads no extraction code

The packaging service entry and every module it imports, directly or indirectly, SHALL NOT import the photo extraction package or Playwright, and the only modules of the route package it SHALL import are the package itself (`routes`) and the package route module (`routes.packages`). The photo function entry and every module it imports SHALL NOT import any module of the packaging package (`packager`), including the package worker, the package submission rules, and the packaging service client.

#### Scenario: Check the imports of both entries

- **WHEN** the architecture boundary tests read the import chains starting at the packaging service entry and at the photo function entry
- **THEN** the packaging service chain contains no extraction module and no `playwright` import, the only modules under `routes` in that chain are `routes` and `routes.packages`, and the photo function chain contains no module under `packager`


<!-- @trace
source: 06-retire-photo-function-routes
updated: 2026-12-19
code:
  - apps/backend-go/README.md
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
  - apps/backend/src/response_builder.py
  - apps/backend/src/router.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/job_responses.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/package_responses.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/routes/photos.py
  - apps/backend/src/storage/s3.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - infra/README.md
  - infra/account-bootstrap.yaml
  - infra/photo-resources.yaml
  - infra/platform/VERSION
  - infra/platform/api-gateway.yaml
tests:
  - apps/backend-go/infra_contract_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_debug_output_scope.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_http_helpers.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_photo_submission_forward.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_routes.py
  - apps/backend/tests/test_workers.py
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/shared/helpers_test.go
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: The packaging service keeps collected log entries only for the current invocation

打包服務函式（`packager_app.lambda_handler`）SHALL 在每次呼叫一開始、處理事件之前，清空收集的 log，也就是 `helper.get_logs()` 回傳的那份模組層級清單，不論事件是什麼：`POST /api/packages`、`GET /api/packages/{package_id}` 或任何其他路由的 HTTP API 事件、帶 `_async_worker` 的事件，或需求「The packaging service serves only package routes and package workers」規定要忽略的事件。呼叫返回或拋出例外時，收集的 log SHALL 只有這次呼叫記下的紀錄。`helper.debug_print`、`helper.log_entry` 與 `helper.log_event` SHALL 維持原本收集與印出紀錄的方式。打包 worker 開始時 SHALL 仍清空收集的 log，所以存到 `packages/{package_id}/{package_id}_logs.json` 的打包 log SHALL 只有 worker 開始之後記下的紀錄，沒有前一次呼叫的紀錄。

#### Scenario: Do not carry entries across invocations

- **GIVEN** 已完成的任務 A 與任務 B，各至少有一張圖片；任務 B 以 `{"job_id": <任務 B>, "indices": [0]}` 建立的打包已完成，ZIP 仍在
- **WHEN** 打包服務在同一個行程先處理表列的前面呼叫，再處理 `POST /api/packages`，本文是 `{"job_id": <任務 B>, "indices": [0]}`，重用任務 B 的打包
- **THEN** `helper.get_logs()` 沒有任何一筆提到任務 A 的 `job_id`，或打包 P 的 `package_id`（有建立時）
- **AND** `helper.get_logs()` 沒有任何一筆的 `event` 是 `worker_event_ignored` 或 `event_ignored`
- **AND** 筆數等於打包服務只處理最後那個請求時記下的筆數，而且大於 0

##### Example: earlier invocations

| 前面的呼叫 | 它記下的紀錄 |
| --- | --- |
| `{"op": "get_package", "package_id": "p-of-job-A"}` | 一筆 `event_ignored` |
| `{"_async_worker": true, "_worker_type": "photos", "job_id": <任務 A>}` | 一筆帶 `job_id` 的 `worker_event_ignored` |
| `POST /api/packages`，本文是 `{"job_id": <任務 A>, "indices": [0]}`，建立打包 P | 派送打包 worker 之前一筆提到 P 的訊息 |

#### Scenario: Drop entries recorded before the invocation

- **GIVEN** 呼叫之前，收集的 log 已經有同一個行程記下、訊息是 `earlier-entry` 的一筆紀錄
- **WHEN** 打包服務處理表列的事件
- **THEN** 返回之後，`helper.get_logs()` 沒有訊息是 `earlier-entry` 的紀錄

##### Example: events

| 事件 | 說明 |
| --- | --- |
| `GET /api/packages/unknown-package` 的 HTTP API 事件 | 打包不存在 |
| `GET /api/jobs` 的 HTTP API 事件 | 不是打包服務的路由 |
| `{"_async_worker": true, "_worker_type": "photos", "job_id": "other-job"}` | 打包服務不執行的 worker |
| `{"op": "get_package", "package_id": "unknown-package"}` | 不屬於打包服務的事件 |
| 字串 `"get_package"` | 不是 JSON 物件 |

#### Scenario: Store only the worker's own entries in the package log

- **GIVEN** 已完成的任務 A，至少有一張圖片
- **WHEN** 打包服務處理 `POST /api/packages`，本文是 `{"job_id": <任務 A>, "indices": [0]}`，建立打包 P；接著處理要忽略的事件 `{"_async_worker": true, "_worker_type": "photos", "job_id": "other-job"}`；再執行 P 的打包 worker
- **THEN** `packages/{P}/{P}_logs.json` 是 `{"package_id": <P>, "logs": [...]}`，至少有一筆紀錄
- **AND** 那份 log 沒有任何一筆提到 `other-job`，也沒有任何一筆的 `event` 是 `worker_event_ignored`


<!-- @trace
source: recover-package-claims-and-settlements
updated: 2026-12-24
code:
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/helper.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/packager/repository.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/request_body.py
  - apps/backend/src/response_builder.py
  - apps/backend/src/router.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/storage/keys.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - infra/README.md
  - infra/photo-resources.yaml
  - infra/platform/VERSION
  - infra/platform/api-gateway.yaml
  - apps/backend/src/storage/s3.py
  - apps/backend/src/packager/archive.py
  - apps/backend/src/packager/error_codes.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
tests:
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_debug_output_scope.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_http_helpers.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_routes.py
  - apps/backend/tests/test_workers.py
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/shared/photo_resources_test.go
  - apps/backend/tests/test_package_deadline.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_archive.py
  - apps/backend/tests/test_helper_log_event.py
-->

---
### Requirement: Packaging settles an expired regular job before checking it

Before the packaging service decides whether a regular job can be packaged, for the package request and for the package worker alike, the job service SHALL apply the `backend-photo-extraction` requirement "Regular jobs end at their deadline" while it answers the packaging service's `get_packageable`: an expired `processing` regular job SHALL be marked `failed` with the timeout result through the same conditional write, and the packaging decision SHALL use the job after that write. The package request SHALL then reject the job with HTTP 409 and `照片擷取已失敗，無法打包，請重新提交文章。`, and the package worker SHALL mark the package `failed` with that message; neither SHALL return a cached package, create a package, start a package worker, or download any image. When 3 conditional write attempts in a row fail and the job read after the last attempt is still expired, the job service SHALL read the stored job once more and answer `not_ready` with that stored status, and the packaging service SHALL reject the job with the rejection message for that status, as the requirement "Package requests accept job_id and optional indices" lists for regular jobs. A `processing` regular job whose `expires_at` is missing, is not an integer, or is a boolean SHALL NOT be written and SHALL NOT be packaged: the job service SHALL answer `get_packageable` with `malformed` as the `backend-photo-extraction` requirement "Regular jobs end at their deadline" describes, the package request SHALL return HTTP 500 with `{"error": "任務資料格式錯誤，無法打包。"}`, and the package worker SHALL mark the package `failed` with `任務資料格式錯誤，無法打包。`; neither SHALL return a cached package, create a package, start a package worker, or download any image. A regular job that is not expired SHALL be decided from its stored status without any write to the job document.

#### Scenario: Reject packaging for an expired regular job

- **GIVEN** a stored `processing` regular job whose deadline has passed
- **WHEN** a client sends `POST /api/packages` with `{"job_id": <job_id>}`
- **THEN** the response is HTTP 409 with `{"error": "照片擷取已失敗，無法打包，請重新提交文章。"}`, the stored job becomes `failed` with the timeout result, and no package document, package worker invocation, or ZIP exists

#### Scenario: Fail a package whose regular job expired after the request

- **GIVEN** a stored `processing` package for a regular job that is `processing` and whose deadline has passed
- **WHEN** the package worker runs for that package
- **THEN** the package becomes `failed` with `照片擷取已失敗，無法打包，請重新提交文章。`, the stored job becomes `failed` with the timeout result, and no image is downloaded

#### Scenario: Keep rejecting a regular job that has not expired

- **GIVEN** a stored `processing` regular job whose deadline is 10 seconds away
- **WHEN** a client sends `POST /api/packages` with `{"job_id": <job_id>}`
- **THEN** the response is HTTP 409 with `{"error": "照片擷取尚未完成，請稍後再試。"}`, and the job document is unchanged

#### Scenario: Report a processing regular job without an integer deadline when packaging

- **GIVEN** a stored `processing` regular job with `parser: "regular"`, `created_at: 1000`, and no `expires_at`
- **WHEN** a client sends `POST /api/packages` with `{"job_id": <job_id>}`
- **THEN** the response is HTTP 500 with `{"error": "任務資料格式錯誤，無法打包。"}`, the job document is unchanged, and no package document, package worker invocation, or ZIP exists

#### Scenario: Fail a package whose regular job has no integer deadline

- **GIVEN** a stored `processing` package for a regular job that is `processing` with `parser: "regular"` and no `expires_at`
- **WHEN** the package worker runs for that package
- **THEN** the package becomes `failed` with `任務資料格式錯誤，無法打包。`, the job document is unchanged, and no image is downloaded


<!-- @trace
source: remove-legacy-job-branches
updated: 2026-12-19
code:
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/browser_cleanup.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/request_body.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - contracts/job/README.md
  - contracts/job/operations.json
  - infra/README.md
tests:
  - apps/backend-go/job_service_client_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_operation_contracts.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_workers.py
-->

---
### Requirement: The packaging service reads jobs only through the job service

The packaging service SHALL obtain the job for the package request and for the package worker only by invoking the job service function named by its `JOB_SERVICE_FUNCTION_NAME` environment variable with `{"op": "get_packageable", "job_id": <job_id>}`, exactly once per decision, with `InvocationType: "RequestResponse"`, with the AWS SDK's own retries turned off, with a read timeout of 15 seconds, shorter than the 30-second integration timeout of the API, so that a slow job service invocation ends the packaging service invocation before the client receives a gateway timeout, and SHALL NOT retry. It SHALL treat the job service's `not_found`, `not_ready` (with the returned `status` and `is_ai`), and `malformed` exactly as it treated the same outcomes when it read the job itself, so that the requirements "Package requests accept job_id and optional indices", "Package worker reports why a job cannot be packaged", and "Packaging settles an expired regular job before checking it" keep their responses and stored results; the settling write that the last requirement describes SHALL be performed by the job service. When the job service invocation is refused for lack of concurrency, the package worker SHALL mark the package `failed` with `打包服務忙碌中，請稍後再試。`, SHALL NOT download any image, and SHALL still store its package log. When `JOB_SERVICE_FUNCTION_NAME` is missing or empty, the invocation fails in any other way or reports a function error, or the response is not a JSON object of the expected shape or carries an error code other than `not_found`, `not_ready`, and `malformed`, the package request SHALL end the invocation as a function error, and the package worker SHALL mark the package `failed` without downloading any image. The packaging service entry and every module it imports, directly or indirectly, SHALL NOT import `jobs.service` or `jobs.repository`.

#### Scenario: Package a job through the job service

- **GIVEN** a stored completed regular job with 2 image URLs
- **WHEN** a client sends `POST /api/packages` with `{"job_id": <job_id>, "indices": [0]}` and the package worker runs
- **THEN** the job service received exactly two synchronous `get_packageable` requests for that job, one during the package request and one during the package worker, and the package becomes `completed` with `file_count` 1

#### Scenario: Handle a busy job service

- **GIVEN** a stored completed regular job with 2 image URLs, and the job service invocation listed below is refused for lack of concurrency
- **WHEN** the listed step runs
- **THEN** the listed outcome holds

##### Example: Busy job service outcomes

| Step whose job service invocation is refused | Outcome |
| --- | --- |
| a client sends `POST /api/packages` with `{"job_id": <job_id>}` | HTTP 503 with `{"error": "打包服務忙碌中，請稍後再試。"}`, and no package document or package worker invocation exists |
| the package worker runs for a stored `processing` package of that job | the package becomes `failed` with `打包服務忙碌中，請稍後再試。`, no image is downloaded, and `packages/{package_id}/{package_id}_logs.json` holds the worker log |

#### Scenario: Fail without retry when the job service call fails

- **GIVEN** a stored completed regular job, and the job service invocation of the package request ends as listed
- **WHEN** a client sends `POST /api/packages` with `{"job_id": <job_id>}`
- **THEN** the packaging service makes exactly one job service invocation attempt, no package document exists, and the packaging service invocation ends with a function error

##### Example: Failed job service calls

| Job service invocation result |
| --- |
| `FunctionError: "Unhandled"` |
| payload that is not a JSON object |
| `ok: false` with code `bad_request` |
| `ok: true` without a `job` object |

#### Scenario: Check the imports of the packaging service entry for job storage

- **WHEN** the architecture boundary tests read the import chain starting at the packaging service entry
- **THEN** the chain contains no `jobs.service` and no `jobs.repository`


<!-- @trace
source: 06-retire-photo-function-routes
updated: 2026-12-19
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
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/packager/api.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/request_body.py
  - apps/backend/src/router.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/job_responses.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/package_responses.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/routes/photos.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - infra/README.md
  - infra/photo-resources.yaml
tests:
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_debug_output_scope.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_http_helpers.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_photo_submission_forward.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_routes.py
  - apps/backend/tests/test_workers.py
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: The packaging service answers the package routes

The API routes `POST /api/packages` and `GET /api/packages/{package_id}` SHALL be served by the packaging service function.

When the packaging service receives an HTTP API event whose `routeKey` is `POST /api/packages`, it SHALL first apply the request body check of the `backend-api-routes` requirement "API routes reject malformed request bodies" and SHALL return HTTP 400 with `{"error": "請求內容格式錯誤，請檢查輸入後再試一次。"}` for a body that fails it. For a body that passes, when `job_id` is missing, is not a string, or is an empty string, it SHALL return HTTP 400 with `{"error": "缺少 job_id 參數"}`. Otherwise it SHALL answer with the request's `job_id`, and its `indices` when the request has one, as the requirements "Package requests accept job_id and optional indices", "Package cache reuses existing ZIP for same job and indices", "Packaging settles an expired regular job before checking it", and "The packaging service reads jobs only through the job service" describe. Fields of the body other than `job_id` and `indices` SHALL be ignored. The route module SHALL call the package rules in the same process and SHALL turn their outcomes into the responses listed below; no other function or request envelope SHALL sit between the route and the rules.

When the packaging service receives an HTTP API event whose `routeKey` is `GET /api/packages/{package_id}`, it SHALL take the package identifier from `pathParameters.package_id` and SHALL NOT read the request body. When the identifier is missing, is not a string, or is an empty string, it SHALL return HTTP 400 with `{"error": "缺少 package_id 參數"}`. Otherwise it SHALL answer as the requirement "Package status route returns current state" describes.

A request that these routes reject with HTTP 400 because its body fails the request body check or its identifier is missing, not a string, or empty SHALL NOT read or write any S3 object and SHALL NOT invoke any Lambda function. When the packaging service receives an HTTP API event whose `routeKey` is any other value, it SHALL return HTTP 404 with `{"error": "未知的路徑: <path>"}`, where `<path>` is the request path without the stage prefix, and SHALL record a log entry whose `event` is `http_route_unknown` and that carries the `route_key`, without reading or writing any S3 object. Every response to `GET /api/packages/{package_id}`, including the error responses, SHALL carry the header `Cache-Control: no-store`, and adding that header SHALL NOT change the headers of any other response of the same process; responses to `POST /api/packages` SHALL NOT carry it. Any other error, such as a failed S3 read, SHALL end the invocation as a function error instead of returning an HTTP response.

#### Scenario: Answer the package routes

- **GIVEN** the stored state listed below
- **WHEN** a client sends the listed request to the packaging service
- **THEN** the response has the listed status code and JSON body

##### Example: Package route responses

| Stored state | Request to the packaging service | Status code | Body |
| --- | --- | --- | --- |
| completed job with 2 images, no reusable package for indices `[0]` | `POST /api/packages` with `{"job_id": <job>, "indices": [0]}` | 202 | `package_id`, `status: "processing"` |
| completed job, completed package reusable for indices `[0]` | `POST /api/packages` with `{"job_id": <job>, "indices": [0]}` | 200 | `package_id`, `status: "completed"`, `download_url`, `file_count`, `file_size` |
| completed job | `POST /api/packages` with `{"job_id": <job>, "indices": "0"}` | 400 | `{"error": "照片選擇格式錯誤，請重新選擇照片後再試一次。"}` |
| no job with that `job_id` | `POST /api/packages` with `{"job_id": "missing-job"}` | 404 | `{"error": "任務不存在"}` |
| `processing` AI job | `POST /api/packages` with `{"job_id": <job>}` | 409 | `{"error": "AI 解析尚未完成，請稍後再試。"}` |
| `processing` AI job whose `expires_at` cannot be parsed | `POST /api/packages` with `{"job_id": <job>}` | 500 | `{"error": "任務資料格式錯誤，無法打包。"}` |
| `processing` regular job with `parser: "regular"` and no `expires_at` | `POST /api/packages` with `{"job_id": <job>}` | 500 | `{"error": "任務資料格式錯誤，無法打包。"}` |
| package in `processing` | `GET /api/packages/{package_id}` | 200 | `package_id`, `status: "processing"` |
| completed package | `GET /api/packages/{package_id}` | 200 | `package_id`, `status: "completed"`, `download_url`, `file_count`, `file_size` |
| failed package whose result error is `部分圖片下載失敗` | `GET /api/packages/{package_id}` | 500 | `package_id`, `status: "failed"`, `error: "部分圖片下載失敗"` |
| no package `unknown-package` | `GET /api/packages/unknown-package` | 404 | `{"error": "打包任務不存在"}` |

#### Scenario: Report a busy job service through the package route

- **GIVEN** a stored completed job, and the job service refuses the invocation because it has no concurrency left
- **WHEN** a client sends `POST /api/packages` with that `job_id`
- **THEN** the packaging service returns HTTP 503 with `{"error": "打包服務忙碌中，請稍後再試。"}`, creates no package, and starts no package worker

#### Scenario: Reject a malformed package request

- **WHEN** a client sends the listed request
- **THEN** the packaging service returns the listed HTTP 400 response, reads or writes no S3 object, and invokes no Lambda function

##### Example: Rejected package requests

| Request | Body of the HTTP 400 response |
| --- | --- |
| `POST /api/packages` with the body `{"job_id": "a", "indices": [NaN]}` | `{"error": "請求內容格式錯誤，請檢查輸入後再試一次。"}` |
| `POST /api/packages` with the body `[1, 2]` | `{"error": "請求內容格式錯誤，請檢查輸入後再試一次。"}` |
| `POST /api/packages` with the body `{"indices": [0]}` | `{"error": "缺少 job_id 參數"}` |
| `POST /api/packages` with the body `{"job_id": 123}` | `{"error": "缺少 job_id 參數"}` |
| `GET /api/packages/{package_id}` with `pathParameters` `{"package_id": ""}` | `{"error": "缺少 package_id 參數"}` |

#### Scenario: Mark package status responses as not cacheable

- **WHEN** the packaging service answers `GET /api/packages/{package_id}` with any status code, and then answers `POST /api/packages`, in the same process
- **THEN** the first response carries `Cache-Control: no-store` and the second response has no `Cache-Control` header

#### Scenario: End the invocation when storage fails

- **GIVEN** reading the stored package `p1` fails with an S3 `AccessDenied` error
- **WHEN** the packaging service handles `GET /api/packages/p1`
- **THEN** the invocation ends as a function error instead of returning an HTTP response

#### Scenario: Answer an unknown route with 404

- **WHEN** the packaging service receives an HTTP API event with `routeKey` `GET /api/jobs/{job_id}` and `rawPath` `/api/jobs/j1`
- **THEN** it returns HTTP 404 with `{"error": "未知的路徑: /api/jobs/j1"}` and reads or writes no S3 object
- **AND** `helper.get_logs()` holds an entry whose `event` is `http_route_unknown` and whose `route_key` is `GET /api/jobs/{job_id}`


<!-- @trace
source: remove-legacy-job-branches
updated: 2026-12-19
code:
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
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
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/request_body.py
  - apps/backend/src/response_builder.py
  - apps/backend/src/router.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - contracts/job/README.md
  - contracts/job/operations.json
  - infra/README.md
  - infra/photo-resources.yaml
  - infra/platform/VERSION
  - infra/platform/api-gateway.yaml
tests:
  - apps/backend-go/job_service_client_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_debug_output_scope.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_http_helpers.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_operation_contracts.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_routes.py
  - apps/backend/tests/test_workers.py
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/shared/photo_resources_test.go
-->

---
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

<!-- @trace
source: stream-package-zip-and-ci-followups
updated: 2026-12-20
code:
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/packager/archive.py
  - apps/backend/src/packager/error_codes.py
  - apps/backend/src/packager/fetcher.py
  - apps/backend/src/packager/repository.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/router.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/storage/s3.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - infra/README.md
  - infra/contract/platform/doc.go
  - infra/photo-resources.yaml
tests:
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_debug_output_scope.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_http_helpers.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_error_codes.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_routes.py
  - apps/backend/tests/test_workers.py
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/platform/go_handler_path_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/checkout_uv_rules_test.go
  - infra/contract/workflows/ci_trigger_names_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
  - infra/contract/workflows/release_lines_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - infra/contract/workflows/version_cross_check_behavior_test.go
-->

---
### Requirement: Packages settle to failed after their deadline

打包服務回答 `GET /api/packages/{package_id}` 時，讀到 `status` 是 `processing`、`expires_at` 是整數（布林不算整數）而且不晚於目前整數秒的打包，SHALL 把它收斂成失敗：

- 存成 `failed`，`result` 是 `{"error": "打包時發生錯誤，請稍後再試。（錯誤代碼：1004）"}`，`updated_at` 是目前時間，`settlement_token` 是這次收斂的代號；其他欄位 SHALL 維持不變。
- 這次寫入 SHALL 以讀到的 ETag 作為條件，並依需求「Package status route returns current state」對失敗打包的規定，以收斂後的打包回答。
- 寫入成功之後，不論 `DEBUG_MODE` 是什麼，SHALL 以 `helper.log_event` 印出剛好一行 JSON 物件：`event` 是 `package_failed`，帶 `package_id`、`job_id`，`error_type` 是 `PackageDeadlineExceeded`，`error_code` 是整數 `1004`，`error_meaning` 是 `打包沒有在期限內完成`。

**收斂代號**：每次狀態查詢 SHALL 產生一個新的小寫 UUID 第 4 版作為自己的收斂代號，同一次查詢的每次嘗試都用同一個；打包 worker 收斂時 SHALL 使用這次執行的認領代號。讀到的打包是 `failed`，而且 `settlement_token` 等於自己的代號時，表示自己的收斂已經寫入、只是沒有收到回應，SHALL 視為寫入成功：不再寫入，照樣印出上面那一行，並以這份打包回答。API 的回應 SHALL NOT 包含 `settlement_token`。

**條件寫入被拒絕**：S3 因為打包在讀取之後變更或已不存在而拒絕條件寫入時，SHALL 重新讀取再判斷一次，合計最多 3 次。重讀時打包已不存在，SHALL 照打包不存在回答。3 次都被拒絕時，SHALL 以最後一次讀到的打包回答，SHALL NOT 讓這次呼叫以錯誤結束。

`expires_at` 不存在、不是整數或是布林的打包 SHALL NOT 被收斂；`status` 不是 `processing` 的打包，不論 `expires_at` 是什麼，SHALL 依保存的內容回答。

#### Scenario: Settle a processing package that reached its deadline

- **GIVEN** 任務 `j1` 的打包 `p1` 保存成表列的狀態，目前時間是 1900000180
- **WHEN** 用戶端送出 `GET /api/packages/p1`
- **THEN** 回應與保存的打包如表列，標準輸出有表列行數的 `package_failed`

##### Example: package states at the deadline

| 保存的 `status` | 保存的 `expires_at` | 回應 | 之後保存的打包 | `package_failed` 行數 |
| --- | --- | --- | --- | --- |
| `processing` | `1900000180` | HTTP 500、`status: "failed"`、`error: "打包時發生錯誤，請稍後再試。（錯誤代碼：1004）"` | `failed`，帶那個 `error`，`updated_at` 是 1900000180 | 1 |
| `processing` | `1900000100` | HTTP 500、`status: "failed"`、`error: "打包時發生錯誤，請稍後再試。（錯誤代碼：1004）"` | `failed`，帶那個 `error`，`updated_at` 是 1900000180 | 1 |
| `processing` | `1900000181` | HTTP 200、`status: "processing"` | 不變 | 0 |
| `processing` | 不存在 | HTTP 200、`status: "processing"` | 不變 | 0 |
| `processing` | `"1900000100"` | HTTP 200、`status: "processing"` | 不變 | 0 |
| `processing` | `true` | HTTP 200、`status: "processing"` | 不變 | 0 |
| `completed` | `1900000100` | HTTP 200、`status: "completed"`，帶 `download_url`、`file_count`、`file_size` | 不變 | 0 |
| `failed`，`error` 是 `所有圖片下載失敗` | `1900000100` | HTTP 500、`status: "failed"`、`error: "所有圖片下載失敗"` | 不變 | 0 |

#### Scenario: Print the deadline failure only once

- **GIVEN** 任務 `j1` 的打包 `p1` 是 `processing`，`expires_at` 是 1900000180，目前時間是 1900000200
- **WHEN** 用戶端送出兩次 `GET /api/packages/p1`
- **THEN** 兩次回應都是 HTTP 500，`error` 是 `打包時發生錯誤，請稍後再試。（錯誤代碼：1004）`
- **AND** 標準輸出剛好有一行 `package_failed`，`package_id` 是 `p1`、`job_id` 是 `j1`、`error_type` 是 `PackageDeadlineExceeded`、`error_code` 是 `1004`、`error_meaning` 是 `打包沒有在期限內完成`

#### Scenario: Answer with the worker's outcome when it was stored first

- **GIVEN** 打包 `p1` 是 `processing`，`expires_at` 是 1900000180，目前時間是 1900000180；狀態查詢讀取之後，打包 worker 先存成 3 張圖片的 `completed`，所以 S3 拒絕收斂的寫入
- **WHEN** 用戶端送出 `GET /api/packages/p1`
- **THEN** 回應是 HTTP 200，`status: "completed"`、`file_count: 3`；保存的打包維持 `completed`，標準輸出沒有 `package_failed`

#### Scenario: Answer with the last package read when every settling write is rejected

- **GIVEN** 任務 `j1` 的打包 `p1` 是 `processing`，`expires_at` 是 1900000180，目前時間是 1900000180；狀態查詢的 3 次讀取之後，打包都有變更但維持 `processing`，所以 S3 拒絕全部 3 次收斂的寫入
- **WHEN** 用戶端送出 `GET /api/packages/p1`
- **THEN** 回應是 HTTP 200、`status: "processing"`，這次呼叫沒有以錯誤結束，標準輸出沒有 `package_failed`

#### Scenario: 收斂的回應遺失時仍印一行

- **GIVEN** 任務 `j1` 的打包 `p1` 是 `processing`，`expires_at` 是 1900000180，目前時間是 1900000180；第一次收斂的寫入已經寫進 S3，但沒有收到回應，重送的同一個寫入因為打包已變更而被拒絕
- **WHEN** 用戶端送出 `GET /api/packages/p1`
- **THEN** 回應是 HTTP 500，`error` 是 `打包時發生錯誤，請稍後再試。（錯誤代碼：1004）`，內容沒有 `settlement_token`，標準輸出剛好有一行 `package_failed`

#### Scenario: 別人先收斂時不重複印

- **GIVEN** 任務 `j1` 的打包 `p1` 是 `processing`，`expires_at` 是 1900000180，目前時間是 1900000180；這次查詢讀取之後，另一次狀態查詢在同一秒先把它收斂成失敗，帶不同的 `settlement_token`
- **WHEN** 這次查詢的收斂寫入被 S3 拒絕，再重新讀取
- **THEN** 這次查詢回 HTTP 500 與同一個 `error`，沒有印出 `package_failed`

#### Scenario: 收斂時打包已被刪除

- **GIVEN** 打包 `p1` 是 `processing`，`expires_at` 是 1900000180，目前時間是 1900000180；狀態查詢讀取之後，生命週期規則刪除了這份打包文件，所以 S3 以 `NoSuchKey` 拒絕收斂的寫入
- **WHEN** 用戶端送出 `GET /api/packages/p1`
- **THEN** 回應和打包從來不存在時相同，是 HTTP 404；標準輸出沒有 `package_failed`，也沒有重新建立打包文件


<!-- @trace
source: recover-package-claims-and-settlements
updated: 2026-12-24
code:
  - .archify/architecture-naver-backend-20261220-110258/naver-backend.html
  - .archify/architecture-naver-backend-go-20261220-110258/naver-backend-go.html
  - .archify/architecture-naver-overview-20261220-114300/naver-overview.html
  - .github/workflows/backend-cd.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/web-cd.yml
  - README.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/article.go
  - apps/backend-go/http.go
  - apps/backend-go/submission_error_codes.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/pyproject.toml
  - apps/backend/src/packager/error_codes.py
  - apps/backend/src/packager/repository.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/request_body.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/submission_request_errors.py
  - apps/backend/uv.lock
  - apps/web/CLAUDE.md
  - apps/web/package.json
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/photos.ts
  - contracts/job/README.md
  - contracts/job/submission_request_errors.json
  - infra/README.md
  - infra/contract/platform/doc.go
  - infra/contract/shared/doc.go
  - infra/photo-resources.yaml
  - infra/platform/VERSION
  - infra/platform/photo-storage.yaml
  - apps/backend/src/storage/s3.py
  - apps/backend/src/packager/archive.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/helper.py
tests:
  - apps/backend-go/article_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/main_test.go
  - apps/backend-go/submission_error_codes_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_package_deadline.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_error_codes.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_submission_request_errors.py
  - infra/contract/shared/package_lifetime_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/main_snapshot_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_archive.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_helper_log_event.py
-->

---
### Requirement: Each package runs its worker at most once

打包 worker 呼叫任務服務之前，SHALL 以只屬於這次執行的認領代號認領打包，代號是新產生的小寫 UUID 第 4 版；並 SHALL 把這次執行的 Lambda request id（`context.aws_request_id`）另外記成 `worker_request_id`，context 沒有 request id 或它不是字串時記成 `null`。認領 SHALL 依保存的打包，照下面的順序判斷：

1. 沒有保存的打包：結果是 `package_not_found`。
2. `status` 是 `failed`，而且 `settlement_token` 等於這次執行的認領代號：表示這次執行已經把它收斂，SHALL 依需求「Packages settle to failed after their deadline」視為寫入成功並印出同一行 `package_failed`，結果是 `deadline_passed`。
3. `status` 不是 `processing`：結果是 `not_processing`。
4. `expires_at` 是整數（布林不算整數）而且不晚於目前時間：worker SHALL 完全依需求「Packages settle to failed after their deadline」收斂這個打包，保存相同的失敗並印出相同的 `package_failed`，`settlement_token` 是這次執行的認領代號，結果是 `deadline_passed`。
5. `worker_claimed_at` 的值不是 `null`：`worker_claim_token` 等於這次執行的認領代號時，表示這次執行已經存好認領，結果是 `claimed`，worker SHALL NOT 再寫一次；否則結果是 `already_claimed`。
6. 其他情況，worker SHALL 以讀到的 ETag 作為條件寫入 `worker_claimed_at`、`updated_at`（都是目前時間）、`worker_claim_token` 與 `worker_request_id`，其他欄位維持不變，結果是 `claimed`。

**條件寫入被拒絕**：S3 因為打包在讀取之後變更或已不存在而拒絕條件寫入時，worker SHALL 重新讀取再判斷一次，合計最多 3 次；3 次都被拒絕時，結果是 `claim_conflict`。

**沒有認領到**：結果不是 `claimed` 時，不論 `DEBUG_MODE` 是什麼，worker SHALL 以 `helper.log_event` 印出剛好一行 JSON 物件，欄位剛好是 `event`（`package_worker_skipped`）、`package_id`、`job_id` 與 `reason`（這次的結果）；並 SHALL 正常結束，不拋出例外、不呼叫任務服務、不下載圖片、不寫入或上傳 ZIP、不保存打包 log，除了第 4 點的收斂以外也不寫入打包狀態。所以 Lambda 對同一個 worker 事件再執行一次時，不論是前一次被中止後的重試，還是重複送達，只要前一次已經認領，SHALL 以 `already_claimed` 結束；沒有任何一次執行存下結果時，打包 SHALL 由期限收斂。

**認領時出錯**：讀取打包狀態、寫入認領或收斂打包時發生條件寫入被拒絕以外的錯誤，worker SHALL 以同一個認領代號與 request id 再認領一次。第二次又發生這種錯誤時，SHALL 讓錯誤結束這次呼叫，由 Lambda 重試這個 worker 事件；這時 SHALL NOT 呼叫任務服務、印出 `package_failed`、保存打包 log，也 SHALL NOT 把這個錯誤當成打包失敗。

#### Scenario: Claim a new package

- **GIVEN** 已完成的任務 `j1` 有 2 個核准的圖片網址，它的打包 `p1` 是 `processing`，在 1900000000 建立，`expires_at` 是 1900000180，目前時間是 1900000001
- **WHEN** Lambda 以 request id `req-1` 執行 `p1` 的打包 worker
- **THEN** 呼叫任務服務之前，保存的打包有 `worker_claimed_at` 1900000001、小寫 UUID 第 4 版的 `worker_claim_token`，以及 `worker_request_id` `req-1`
- **AND** 打包最後是 `completed`、`file_count: 2`，仍保有那三個欄位

#### Scenario: Skip a run that cannot claim the package

- **GIVEN** 已完成的任務 `j1` 有 2 個核准的圖片網址，它的打包 `p1` 如表列，目前時間是 1900000065
- **WHEN** Lambda 執行 `p1` 的打包 worker
- **THEN** 標準輸出剛好有一行 `package_worker_skipped`，`package_id` 是 `p1`、`job_id` 是 `j1`，`reason` 如表列
- **AND** 沒有呼叫任務服務，沒有下載圖片，`packages/p1/images.zip` 與 `packages/p1/p1_logs.json` 都不存在，保存的打包如表列

##### Example: runs that do not claim

| 保存的打包 | `reason` | 之後保存的打包 |
| --- | --- | --- |
| 沒有 | `package_not_found` | 沒有 |
| `completed`，2 張圖片 | `not_processing` | 不變 |
| `failed`，`error` 是 `所有圖片下載失敗` | `not_processing` | 不變 |
| `processing`，`expires_at` 1900000060，沒有被認領 | `deadline_passed` | `failed`，`error` 是 `打包時發生錯誤，請稍後再試。（錯誤代碼：1004）`，另有一行 `error_code` 是 1004 的 `package_failed` |
| `processing`，`expires_at` 1900000180，`worker_claimed_at` 1900000001，認領代號是別人的 | `already_claimed` | 不變 |

#### Scenario: Leave a retried run to the deadline

- **GIVEN** 打包 `p1` 是 `processing`，`expires_at` 是 1900000180，有一次執行在 1900000001 認領之後停掉，沒有存下結果
- **WHEN** Lambda 在 1900000065 再執行 `p1` 的打包 worker，之後用戶端在 1900000180 送出 `GET /api/packages/p1`
- **THEN** 第二次執行印出一行 `reason` 是 `already_claimed` 的 `package_worker_skipped`，沒有下載圖片
- **AND** 狀態回應是 HTTP 500，`error` 是 `打包時發生錯誤，請稍後再試。（錯誤代碼：1004）`

#### Scenario: Continue a run whose own claim was already stored

- **GIVEN** 已完成的任務 `j1` 有 2 個核准的圖片網址，它的打包 `p1` 是 `processing`，`expires_at` 是 1900000180，目前時間是 1900000001；這次執行的認領已經寫進 S3，但沒有收到回應，重送的寫入因為打包已變更而被拒絕
- **WHEN** Lambda 執行 `p1` 的打包 worker
- **THEN** 標準輸出沒有 `package_worker_skipped`，任務服務被呼叫一次
- **AND** 打包最後是 `completed`、`file_count: 2`，`worker_claim_token` 是這次執行的認領代號

#### Scenario: Skip a run whose claim keeps being rejected

- **GIVEN** 已完成的任務 `j1` 的打包 `p1` 是 `processing`，`expires_at` 是 1900000180，沒有被認領，目前時間是 1900000001；worker 的 3 次讀取之後，打包都有變更但維持 `processing` 而且沒有被認領，所以 S3 拒絕全部 3 次認領的寫入
- **WHEN** Lambda 執行 `p1` 的打包 worker
- **THEN** 標準輸出剛好有一行 `package_worker_skipped`，`package_id` 是 `p1`、`job_id` 是 `j1`、`reason` 是 `claim_conflict`
- **AND** 沒有呼叫任務服務，沒有下載圖片，`packages/p1/images.zip` 與 `packages/p1/p1_logs.json` 都不存在

#### Scenario: Let Lambda retry when the claim cannot reach S3

- **GIVEN** 已完成的任務 `j1` 的打包 `p1` 是 `processing`，`expires_at` 是 1900000180，沒有被認領，目前時間是 1900000001，S3 對每一次認領的寫入都回錯誤 `SlowDown`
- **WHEN** Lambda 執行 `p1` 的打包 worker
- **THEN** worker 認領兩次，兩次用同一個認領代號，之後這次呼叫以那個錯誤結束；保存的打包不變，沒有認領
- **AND** 沒有呼叫任務服務，`packages/p1/p1_logs.json` 不存在，標準輸出沒有 `package_failed` 與 `package_worker_skipped`

#### Scenario: 第一次認領出錯，再認領一次就成功

- **GIVEN** 已完成的任務 `j1` 有 2 個核准的圖片網址，它的打包 `p1` 是 `processing`，`expires_at` 是 1900000180，沒有被認領，目前時間是 1900000001，第一次認領的情況如表列，之後 S3 恢復正常
- **WHEN** Lambda 執行 `p1` 的打包 worker
- **THEN** 打包最後是 `completed`、`file_count: 2`，標準輸出沒有 `package_worker_skipped`，這次呼叫沒有以錯誤結束

##### Example: 第一次認領的情況

| 第一次認領 | 保存的打包 |
| --- | --- |
| 讀取打包狀態時 S3 回 `SlowDown` | 沒有認領 |
| 寫入認領時 S3 回 `SlowDown` | 沒有認領 |
| 認領已經寫入，但連線中斷，沒有收到回應 | 已有這次執行的認領代號 |

#### Scenario: 認領時收斂的回應遺失仍印一行

- **GIVEN** 已完成的任務 `j1` 的打包 `p1` 是 `processing`，`expires_at` 是 1900000060，沒有被認領，目前時間是 1900000065；worker 收斂它的寫入已經存進 S3，但沒有收到回應，之後的情況如表列
- **WHEN** Lambda 執行 `p1` 的打包 worker
- **THEN** 標準輸出剛好有一行 `error_code` 是 1004 的 `package_failed`，以及一行 `reason` 是 `deadline_passed` 的 `package_worker_skipped`
- **AND** 這次呼叫沒有以錯誤結束，沒有呼叫任務服務

##### Example: 沒有收到回應之後

| 情況 |
| --- |
| SDK 重送同一個寫入，因為打包已變更而被拒絕 |
| 連線中斷，worker 以同一個認領代號再認領一次 |

#### Scenario: request id 不是字串時照常打包

- **GIVEN** 已完成的任務 `j1` 有 2 個核准的圖片網址，它的打包 `p1` 是 `processing`，還沒有到期限，沒有被認領
- **WHEN** Lambda 執行 `p1` 的打包 worker，context 的 `aws_request_id` 如表列
- **THEN** 打包最後是 `completed`，`worker_request_id` 如表列

##### Example: request id 的值

| `context.aws_request_id` | `worker_request_id` |
| --- | --- |
| `"req-1"` | `"req-1"` |
| 沒有這個屬性 | `null` |
| `12345` | `null` |
| `b"req-1"` | `null` |
| `True` | `null` |

#### Scenario: 認領時打包已被刪除

- **GIVEN** 打包 `p1` 是 `processing`，還沒有到期限，沒有被認領；worker 讀取之後，打包文件被刪除，所以 S3 以 `NoSuchKey` 拒絕認領的寫入
- **WHEN** Lambda 執行 `p1` 的打包 worker
- **THEN** 標準輸出剛好有一行 `reason` 是 `package_not_found` 的 `package_worker_skipped`，這次呼叫沒有以錯誤結束，也沒有重新建立打包文件

#### Scenario: Run the worker for a package without an integer deadline

- **GIVEN** 已完成的任務 `j1` 有 2 個核准的圖片網址，它的打包 `p1` 是 `processing`，在打包有期限之前的 1700000000 建立，所以沒有 `expires_at`，目前時間是 1900000000
- **WHEN** Lambda 執行 `p1` 的打包 worker
- **THEN** 這次執行認領了打包，打包最後是 `completed`、`file_count: 2`，仍然沒有 `expires_at`
- **AND** 標準輸出沒有 `package_failed` 與 `package_result_ignored`


<!-- @trace
source: recover-package-claims-and-settlements
updated: 2026-12-24
code:
  - .archify/architecture-naver-backend-20261220-110258/naver-backend.html
  - .archify/architecture-naver-backend-go-20261220-110258/naver-backend-go.html
  - .archify/architecture-naver-overview-20261220-114300/naver-overview.html
  - .github/workflows/backend-cd.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/web-cd.yml
  - README.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/article.go
  - apps/backend-go/http.go
  - apps/backend-go/submission_error_codes.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/pyproject.toml
  - apps/backend/src/packager/error_codes.py
  - apps/backend/src/packager/repository.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/request_body.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/submission_request_errors.py
  - apps/backend/uv.lock
  - apps/web/CLAUDE.md
  - apps/web/package.json
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/photos.ts
  - contracts/job/README.md
  - contracts/job/submission_request_errors.json
  - infra/README.md
  - infra/contract/platform/doc.go
  - infra/contract/shared/doc.go
  - infra/photo-resources.yaml
  - infra/platform/VERSION
  - infra/platform/photo-storage.yaml
  - apps/backend/src/storage/s3.py
  - apps/backend/src/packager/archive.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/helper.py
tests:
  - apps/backend-go/article_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/main_test.go
  - apps/backend-go/submission_error_codes_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_package_deadline.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_error_codes.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_submission_request_errors.py
  - infra/contract/shared/package_lifetime_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/main_snapshot_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_archive.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_helper_log_event.py
-->

---
### Requirement: The package worker stores its outcome only while it holds the package

打包 worker 認領之後要保存的每一種結果，也就是 `completed`、需求「Package worker downloads images and creates ZIP」與「Package worker reports why a job cannot be packaged」規定的每一種失敗，以及任務服務忙碌或讀不到時的失敗，SHALL 以寫入前剛讀到的 ETag 作為條件保存，並依保存的打包照下面的順序判斷：

1. 沒有保存的打包：結果是 `package_not_found`。
2. `status` 是 `failed`，而且 `settlement_token` 等於這次執行的認領代號：表示這次執行已經把它收斂，SHALL 依需求「Packages settle to failed after their deadline」視為寫入成功並印出同一行 `package_failed`，結果是 `deadline_passed`。
3. `status` 不是 `processing`：`worker_claim_token` 等於這次執行的認領代號，而且保存的 `status` 與 `result` 等於這次要保存的結果時，表示這次執行已經存好，結果是 `stored`，worker SHALL NOT 再寫一次；否則結果是 `not_processing`。
4. `worker_claim_token` 和這次執行的認領代號不同：結果是 `claim_mismatch`。
5. `expires_at` 是整數（布林不算整數）而且不晚於目前時間：worker SHALL 完全依需求「Packages settle to failed after their deadline」收斂這個打包，保存相同的失敗並印出相同的 `package_failed`，`settlement_token` 是這次執行的認領代號，結果是 `deadline_passed`。
6. 其他情況，worker SHALL 保存這次結果的 `status` 與 `result`，把 `updated_at` 設成目前時間，其他欄位維持不變，結果是 `stored`。

S3 因為打包在讀取之後變更或已不存在而拒絕條件寫入時，worker SHALL 重新讀取再判斷一次，合計最多 3 次；3 次都被拒絕時，結果是 `write_conflict`。

**保存時出錯**：讀取打包狀態、保存結果或收斂打包時發生條件寫入被拒絕以外的錯誤，worker SHALL 以同一個認領代號、`status` 與 `result` 再保存一次。第二次又發生這種錯誤時，SHALL 依需求「Package worker downloads images and creates ZIP」對其他錯誤的規定處理；保存那個失敗也同樣最多兩次，都出錯時 SHALL 讓錯誤結束這次呼叫。

結果不是 `stored` 時，worker SHALL 讓保存的打包維持判斷之後的樣子，並以 `helper.log_event` 印出剛好一行 JSON 物件，不論 `DEBUG_MODE` 是什麼，欄位剛好是 `event`（`package_result_ignored`）、`package_id`、`job_id`、`status`（這次原本要保存的狀態）與 `reason`（這次的結果）。worker SHALL 仍保存打包 log；寫入之前因為預期以外的失敗印出的 `package_failed` SHALL 照樣保留。

#### Scenario: Keep the stored package when the outcome arrives late

- **GIVEN** 任務 `j1` 的打包 `p1` 已由這次執行以自己的認領代號認領；這次執行要保存 1 張圖片的 `completed` 時，打包如表列，目前時間如表列
- **WHEN** 這次執行保存結果
- **THEN** 保存的打包如表列，標準輸出有表列的紀錄

##### Example: outcome writes

| 保存結果時的打包 | 目前時間 | 之後保存的打包 | 印出的紀錄 |
| --- | --- | --- | --- |
| `processing`，由這次執行認領，`expires_at` 1900000180 | 1900000150 | `completed`，`file_count: 1` | 沒有 |
| `failed`，帶 `1004` 的錯誤，由狀態查詢收斂 | 1900000190 | 不變 | 一行 `package_result_ignored`，`status` 是 `completed`、`reason` 是 `not_processing` |
| `processing`，`worker_claim_token` 是另一次執行的 | 1900000150 | 不變 | 一行 `package_result_ignored`，`status` 是 `completed`、`reason` 是 `claim_mismatch` |
| `processing`，由這次執行認領，`expires_at` 1900000180 | 1900000180 | `failed`，帶 `1004` 的錯誤 | 一行 `error_code` 是 1004 的 `package_failed`，再一行 `package_result_ignored`，`status` 是 `completed`、`reason` 是 `deadline_passed` |
| 已被刪除 | 1900000150 | 沒有 | 一行 `package_result_ignored`，`status` 是 `completed`、`reason` 是 `package_not_found` |

#### Scenario: Keep the package log of a run whose outcome was ignored

- **GIVEN** 打包 `p1` 已由這次執行認領；這次執行上傳 ZIP 的期間，狀態查詢把它收斂成 `1004` 的失敗
- **WHEN** 這次執行保存 `completed`，結果是 `not_processing`
- **THEN** `packages/p1/p1_logs.json` 有這次執行的 log，保存的打包維持 `failed` 與 `1004` 的錯誤

#### Scenario: Treat an outcome the run already stored as stored

- **GIVEN** 任務 `j1` 的打包 `p1` 已由這次執行認領，`expires_at` 是 1900000180，目前時間是 1900000150；這次執行寫入 1 張圖片的 `completed` 已經寫進 S3，但沒有收到回應，重送的寫入因為打包已變更而被拒絕
- **WHEN** 這次執行保存結果
- **THEN** 保存的打包是 `completed`、`file_count: 1`，標準輸出沒有 `package_result_ignored`

#### Scenario: Ignore an outcome whose write keeps being rejected

- **GIVEN** 任務 `j1` 的打包 `p1` 已由這次執行認領，`expires_at` 是 1900000180，目前時間是 1900000150；這次執行的 3 次讀取之後，打包都有變更但維持 `processing`、認領代號不變，所以 S3 拒絕全部 3 次寫入
- **WHEN** 這次執行保存 1 張圖片的 `completed`
- **THEN** 標準輸出剛好有一行 `package_result_ignored`，`status` 是 `completed`、`reason` 是 `write_conflict`；保存的打包維持 `processing`，`packages/p1/p1_logs.json` 有這次執行的 log

#### Scenario: worker 收斂的回應遺失時仍印一行

- **GIVEN** 任務 `j1` 的打包 `p1` 已由這次執行認領，`expires_at` 是 1900000180，目前時間是 1900000180；第一次收斂的寫入已經寫進 S3，但沒有收到回應，重送的寫入因為打包已變更而被拒絕
- **WHEN** 這次執行保存 1 張圖片的 `completed`
- **THEN** 標準輸出有一行 `error_code` 是 1004 的 `package_failed`，再一行 `reason` 是 `deadline_passed` 的 `package_result_ignored`；保存的打包是 `failed`

#### Scenario: 第一次保存出錯，再保存一次就成功

- **GIVEN** 任務 `j1` 的打包 `p1` 已由這次執行認領，`expires_at` 是 1900000180；這次執行已上傳 1 張圖片的 ZIP，第一次保存 `completed` 的情況與目前時間如表列，之後 S3 恢復正常
- **WHEN** 這次執行保存結果
- **THEN** 保存的打包與印出的紀錄如表列，這次呼叫沒有以錯誤結束

##### Example: 第一次保存的情況

| 第一次保存 | 目前時間 | 之後保存的打包 | 印出的紀錄 |
| --- | --- | --- | --- |
| 讀取打包狀態時 S3 回 `SlowDown` | 1900000150 | `completed`，`file_count: 1` | 沒有 |
| 寫入結果時 S3 回 `SlowDown` | 1900000150 | `completed`，`file_count: 1` | 沒有 |
| 結果已經寫入，但連線中斷，沒有收到回應 | 1900000150 | `completed`，`file_count: 1` | 沒有 |
| 收斂已經寫入，但連線中斷，沒有收到回應 | 1900000180 | `failed`，帶 `1004` 的錯誤 | 一行 `error_code` 是 1004 的 `package_failed`，再一行 `package_result_ignored`，`status` 是 `completed`、`reason` 是 `deadline_passed` |

#### Scenario: 每次保存都出錯時以錯誤結束

- **GIVEN** 任務 `j1` 的打包 `p1` 已由這次執行認領，還沒有到期限；這次執行已上傳 1 張圖片的 ZIP，S3 對每一次保存的寫入都回 `SlowDown`
- **WHEN** 這次執行保存結果
- **THEN** worker 保存 `completed` 兩次，再保存 `failed` 兩次，之後這次呼叫以那個錯誤結束；保存的打包維持 `processing`
- **AND** 標準輸出剛好有一行 `package_failed`，`error_code` 是 1000，沒有 `package_result_ignored`；`packages/p1/p1_logs.json` 有這次執行的 log

#### Scenario: 保存結果時打包已被刪除

- **GIVEN** 任務 `j1` 的打包 `p1` 已由這次執行認領，還沒有到期限；這次執行讀取之後，打包文件被刪除，所以 S3 以 `NoSuchKey` 拒絕寫入
- **WHEN** 這次執行保存 1 張圖片的 `completed`
- **THEN** 標準輸出剛好有一行 `reason` 是 `package_not_found` 的 `package_result_ignored`，沒有 `package_failed`，也沒有重新建立打包文件


<!-- @trace
source: recover-package-claims-and-settlements
updated: 2026-12-24
code:
  - .archify/architecture-naver-backend-20261220-110258/naver-backend.html
  - .archify/architecture-naver-backend-go-20261220-110258/naver-backend-go.html
  - .archify/architecture-naver-overview-20261220-114300/naver-overview.html
  - .github/workflows/backend-cd.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/web-cd.yml
  - README.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/article.go
  - apps/backend-go/http.go
  - apps/backend-go/submission_error_codes.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/pyproject.toml
  - apps/backend/src/packager/error_codes.py
  - apps/backend/src/packager/repository.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/request_body.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/submission_request_errors.py
  - apps/backend/uv.lock
  - apps/web/CLAUDE.md
  - apps/web/package.json
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/photos.ts
  - contracts/job/README.md
  - contracts/job/submission_request_errors.json
  - infra/README.md
  - infra/contract/platform/doc.go
  - infra/contract/shared/doc.go
  - infra/photo-resources.yaml
  - infra/platform/VERSION
  - infra/platform/photo-storage.yaml
  - apps/backend/src/storage/s3.py
  - apps/backend/src/packager/archive.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/helper.py
tests:
  - apps/backend-go/article_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/main_test.go
  - apps/backend-go/submission_error_codes_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_package_deadline.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_error_codes.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_submission_request_errors.py
  - infra/contract/shared/package_lifetime_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/main_snapshot_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_archive.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_helper_log_event.py
-->

---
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

<!-- @trace
source: expire-and-claim-packages
updated: 2026-12-20
code:
  - .archify/architecture-naver-backend-20261220-110258/naver-backend.html
  - .archify/architecture-naver-backend-go-20261220-110258/naver-backend-go.html
  - .archify/architecture-naver-overview-20261220-114300/naver-overview.html
  - .github/workflows/backend-cd.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/web-cd.yml
  - README.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/article.go
  - apps/backend-go/http.go
  - apps/backend-go/submission_error_codes.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/packager/error_codes.py
  - apps/backend/src/packager/repository.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/request_body.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/submission_request_errors.py
  - apps/backend/uv.lock
  - apps/web/CLAUDE.md
  - apps/web/package.json
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/photos.ts
  - contracts/job/README.md
  - contracts/job/submission_request_errors.json
  - infra/README.md
  - infra/contract/platform/doc.go
  - infra/contract/shared/doc.go
  - infra/photo-resources.yaml
  - infra/platform/VERSION
  - infra/platform/photo-storage.yaml
tests:
  - apps/backend-go/article_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/main_test.go
  - apps/backend-go/submission_error_codes_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_package_deadline.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_error_codes.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_submission_request_errors.py
  - infra/contract/shared/package_lifetime_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/main_snapshot_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
-->

---
### Requirement: 打包的錯誤代碼依先發生的錯誤決定

寫入 ZIP 的途中已經發生錯誤，離開時關閉 ZIP 檔又失敗時，打包服務 SHALL 以先發生的那個錯誤決定錯誤代碼、`package_failed` 的 `error_type` 與回給使用者的說明；關閉的錯誤只記進打包 log，而且只記例外的類別名稱。寫入都成功而關閉失敗時，ZIP 不完整，SHALL 以關閉的錯誤當成打包失敗，SHALL NOT 存成 `completed`。

#### Scenario: 寫入與關閉都失敗

- **GIVEN** 一個已認領的打包，寫入 ZIP 與關閉 ZIP 的情況如表列
- **WHEN** 打包 worker 執行到結束
- **THEN** 打包是 `failed`，錯誤代碼與 `package_failed` 的 `error_type` 如表列

##### Example: 錯誤的先後

| 寫入 ZIP | 關閉 ZIP | 錯誤代碼 | `error_type` |
| --- | --- | --- | --- |
| 第二張圖片拋出 `PermissionError` | 成功 | `1000` | `PermissionError` |
| 第二張圖片拋出 `PermissionError` | 再拋出 `OSError`（errno 28，空間不足） | `1000` | `PermissionError` |
| 成功 | 拋出 `OSError`（errno 28，空間不足） | `1001` | `OSError` |


<!-- @trace
source: recover-package-claims-and-settlements
updated: 2026-12-24
code:
  - apps/backend/src/storage/s3.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/repository.py
  - apps/backend/src/packager/archive.py
  - apps/backend/src/packager/error_codes.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/helper.py
  - apps/backend/CLAUDE.md
  - infra/README.md
  - apps/backend/pyproject.toml
  - apps/backend/uv.lock
tests:
  - apps/backend/tests/test_package_deadline.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_archive.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_helper_log_event.py
-->

---
### Requirement: 打包開始前清掉之前留下的暫存目錄

打包 worker 在 Lambda 裡認領成功之後，SHALL 在建立這次的暫存目錄之前，刪除系統暫存目錄裡名稱以 `pkg_` 開頭、之前的執行留下的目錄。函式逾時或執行環境當掉時，暫存目錄來不及刪，而 Lambda 重用同一個執行環境時不會清空 `/tmp`，留下的 ZIP 會佔掉下一次打包的空間。

- 其他名稱的檔案與目錄 SHALL NOT 被刪除。
- 不在 Lambda 裡執行時 SHALL NOT 刪除任何東西。
- 列不出目錄或刪不掉其中一個時，SHALL 記進打包 log，只記例外的類別名稱，接著處理其他目錄並照常打包。

#### Scenario: 清掉被中止的打包留下的檔案

- **GIVEN** 系統暫存目錄有 `pkg_old/images.zip` 與 `other/file`，環境如表列
- **WHEN** 打包 worker 執行一個有 2 個核准圖片網址的打包
- **THEN** 打包是 `completed`，`pkg_old` 與 `other` 是否存在如表列

##### Example: 執行環境

| 環境 | `pkg_old` | `other` |
| --- | --- | --- |
| Lambda | 已刪除 | 存在 |
| Lambda，但刪除 `pkg_old` 時拋出 `PermissionError` | 存在 | 存在 |
| 不是 Lambda | 存在 | 存在 |

<!-- @trace
source: recover-package-claims-and-settlements
updated: 2026-12-24
code:
  - apps/backend/src/storage/s3.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/repository.py
  - apps/backend/src/packager/archive.py
  - apps/backend/src/packager/error_codes.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/helper.py
  - apps/backend/CLAUDE.md
  - infra/README.md
  - apps/backend/pyproject.toml
  - apps/backend/uv.lock
tests:
  - apps/backend/tests/test_package_deadline.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_archive.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_helper_log_event.py
-->
