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


<!-- @trace
source: stream-package-zip-and-ci-followups
updated: 2026-12-20
code:
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - .github/workflows/web-ci.yml
  - CLAUDE.md
  - README.md
  - apps/backend/.env.example
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/packager/archive.py
  - apps/backend/src/packager/error_codes.py
  - apps/backend/src/packager/fetcher.py
  - apps/backend/src/packager/repository.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/response_builder.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/storage/s3.py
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
  - infra/README.md
  - infra/contract/platform/doc.go
  - infra/photo-resources.yaml
tests:
  - apps/backend/tests/api.http
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_packaging_error_codes.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_resource_routes.py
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


<!-- @trace
source: 01-cover-python-backend-flows
updated: 2026-12-09
tests:
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_routes.py
-->

---
### Requirement: Async worker dispatch supports package type

A package submission that creates a new package SHALL be handled by the packaging service, which SHALL invoke its own function at the invoked function ARN with `InvocationType: "Event"` and the payload `{"_async_worker": true, "_worker_type": "package", "package_id": <package_id>, "job_id": <job_id>, "indices": <indices or null>}`. The packaging service entry and the photo function entry SHALL each treat any event that contains the `_async_worker` key as a worker event, whatever its value. When the packaging service entry receives a worker event with `_worker_type: "package"`, it SHALL run the package worker with the event's `package_id`, `job_id`, and `indices`. The packaging service entry SHALL ignore every other worker event, including one without `_worker_type`. The photo function entry SHALL ignore every worker event whose `_worker_type` is present and is not `photos`, including `package`. An entry that ignores a worker event SHALL return without writing to S3, invoking a function, or raising an error, whatever other worker modules are loaded in the same process.

Each time an entry ignores a worker event, the entry SHALL print exactly one log line to standard output, whatever the value of `DEBUG_MODE`. The line SHALL be a single JSON object with no prefix and SHALL contain only characters that UTF-8 can encode: a character that UTF-8 cannot encode, such as a lone surrogate, SHALL be written as a JSON `\uXXXX` escape, so that parsing the line yields the original field values. The line SHALL contain these fields:

- `event`: the string `worker_event_ignored`.
- `reason`: `invalid_type` when the event's `_worker_type` is present and is not a string; `not_accepted` when the worker type is a string that the entry does not run; `not_registered` when the entry runs the worker type but no loaded worker module registers it.
- `worker_type`: the event's `_worker_type` when it is a string, `photos` when the event has no `_worker_type`, and `null` when `_worker_type` is not a string.
- `accepted_types`: the worker types that the entry runs, as an array of strings in ascending order.
- `job_id` and `package_id`: each copied from the event only when the event carries it as a string, and absent otherwise.

An entry that runs a worker SHALL NOT print a `worker_event_ignored` line for that event. Printing the line SHALL NOT change what the entry returns or raise an error.

#### Scenario: Package worker triggered by async invoke

- **GIVEN** a stored `processing` package for a completed job
- **WHEN** the packaging service receives an event with `{ "_async_worker": true, "_worker_type": "package", "package_id": "...", "job_id": "...", "indices": [...] }`
- **THEN** the package worker runs with the event data, the package leaves `processing`, and the entry prints no `worker_event_ignored` line

#### Scenario: Dispatch the package worker from a new package request

- **GIVEN** a stored completed job and no cached package for the requested indices
- **WHEN** a client sends `POST /api/packages` with `{"job_id": <job_id>, "indices": [0]}`
- **THEN** the packaging service invokes its own function ARN once with `InvocationType: "Event"` and the `package` worker payload carrying the new `package_id`, the `job_id`, and `[0]`

#### Scenario: Ignore a worker event that the entry does not run

- **GIVEN** any stored jobs and packages
- **WHEN** the listed entry receives the listed worker event
- **THEN** the entry returns `None` without an S3 write, a function invocation, or an error, and prints exactly one `worker_event_ignored` line whose other fields equal the listed fields

##### Example: Ignored worker events

| Entry | Event | Logged fields other than `event` |
| --- | --- | --- |
| packaging service | `{"_async_worker": true, "_worker_type": "thumbnail", "job_id": "abc"}` | `{"reason": "not_accepted", "worker_type": "thumbnail", "accepted_types": ["package"], "job_id": "abc"}` |
| packaging service | `{"_async_worker": true, "_worker_type": "photos", "job_id": "abc", "blog_url": "https://blog.naver.com/a/1"}` | `{"reason": "not_accepted", "worker_type": "photos", "accepted_types": ["package"], "job_id": "abc"}` |
| packaging service | `{"_async_worker": true, "job_id": "abc", "blog_url": "https://blog.naver.com/a/1"}` | `{"reason": "not_accepted", "worker_type": "photos", "accepted_types": ["package"], "job_id": "abc"}` |
| photo function | `{"_async_worker": true, "_worker_type": "thumbnail", "job_id": "abc"}` | `{"reason": "not_accepted", "worker_type": "thumbnail", "accepted_types": ["photos"], "job_id": "abc"}` |
| photo function | `{"_async_worker": true, "_worker_type": "package", "package_id": "p1", "job_id": "abc", "indices": null}` | `{"reason": "not_accepted", "worker_type": "package", "accepted_types": ["photos"], "job_id": "abc", "package_id": "p1"}` |
| photo function | `{"_async_worker": true, "_worker_type": ["photos"], "job_id": "abc"}` | `{"reason": "invalid_type", "worker_type": null, "accepted_types": ["photos"], "job_id": "abc"}` |

#### Scenario: Log a worker type that no loaded module registers

- **GIVEN** an entry that runs the worker types `package`, `photos`, and `unknown`, and no loaded worker module registers `unknown`
- **WHEN** the entry receives `{"_async_worker": true, "_worker_type": "unknown", "job_id": 7}`
- **THEN** the entry runs no worker, returns `None` without an error, and prints exactly one line `{"event": "worker_event_ignored", "reason": "not_registered", "worker_type": "unknown", "accepted_types": ["package", "photos", "unknown"]}` with no `job_id` field, because the event's `job_id` is not a string

#### Scenario: Log an ignored event whose identifier UTF-8 cannot encode

- **GIVEN** an entry that runs only the worker type `photos` and whose standard output encodes text as strict UTF-8
- **WHEN** the entry receives `{"_async_worker": true, "_worker_type": "thumbnail", "job_id": "\ud800"}`, whose `job_id` is a lone surrogate
- **THEN** the entry runs no worker, returns `None` without an error, and prints exactly one line that is valid UTF-8, writes the `job_id` value as the JSON escape `\ud800`, and parses to `{"event": "worker_event_ignored", "reason": "not_accepted", "worker_type": "thumbnail", "accepted_types": ["photos"], "job_id": "\ud800"}`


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
  - apps/backend/src/helper.py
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
  - apps/backend/src/workers.py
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
  - apps/backend/tests/test_helper_log_event.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_submission_forward.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_workers.py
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

After every run, whether packaging completes or fails, the package worker SHALL store its collected log as `{"package_id": <package_id>, "logs": [...]}` at `packages/{package_id}/{package_id}_logs.json`. Python SHALL write objects for a package only under `packages/`: at `packages/{package_id}/{package_id}_results.json`, `packages/{package_id}/images.zip`, `packages/{package_id}/{package_id}_logs.json`, and the package's cache index. The package worker SHALL NOT write any object under `jobs/{package_id}/`.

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

#### Scenario: Finish the package worker when the log cannot be stored

- **GIVEN** a stored `processing` package for a completed job with at least one image, and S3 raises an error when the package log is written
- **WHEN** the package worker runs
- **THEN** the package is `completed` with its ZIP stored, the worker returns without raising, and standard output holds exactly one line whose JSON has `event` equal to `package_log_not_saved`, the `package_id`, and `error_type`
- **AND** the `package_log_not_saved` line carries no field other than `event`, `package_id`, and `error_type`


<!-- @trace
source: move-package-logs-to-packages
updated: 2026-12-15
code:
  - apps/backend/CLAUDE.md
  - apps/backend/pyproject.toml
  - apps/backend/src/packager/repository.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/storage/keys.py
  - apps/backend/uv.lock
  - infra/photo-resources.yaml
tests:
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_routes.py
-->


<!-- @trace
source: move-package-logs-to-packages
updated: 2026-12-15
code:
  - apps/backend/CLAUDE.md
  - apps/backend/pyproject.toml
  - apps/backend/src/packager/repository.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/storage/keys.py
  - apps/backend/uv.lock
  - infra/photo-resources.yaml
tests:
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_routes.py
-->

---
### Requirement: Package worker reports why a job cannot be packaged

The package worker SHALL decide from the stored job. It SHALL mark the package `failed` with `{"error": "原始任務不存在或無結果"}` when the job does not exist or is `completed` without a stored result, with the rejection message of the package request when the job is not `completed`, and with `{"error": "沒有可打包的圖片"}` when no image URL remains after applying `indices`; in each of these cases it SHALL NOT download any image or store a ZIP. When the package state document does not exist, the package worker SHALL NOT create it.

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
- **THEN** no object exists at `packages/gone-package/gone-package_results.json`, `packages/gone-package/gone-package_logs.json` holds the worker log, and no object exists under `jobs/gone-package/`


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
  - apps/backend/src/packager/repository.py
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
  - apps/backend/src/storage/keys.py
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

The packaging service function (`packager_app.lambda_handler`) SHALL empty the collected log, the module-level list that `helper.get_logs()` returns, at the start of every invocation, before it handles the event, whatever the event is: an HTTP API event for `POST /api/packages`, `GET /api/packages/{package_id}`, or any other route, an `_async_worker` event, or an event that it ignores as the requirement "The packaging service serves only package routes and package workers" describes. When an invocation returns or raises, the collected log SHALL hold only entries recorded during that invocation. `helper.debug_print`, `helper.log_entry`, and `helper.log_event` SHALL keep adding and printing entries exactly as before. The package worker SHALL still empty the collected log when it starts, so the package log stored at `packages/{package_id}/{package_id}_logs.json` SHALL hold only entries recorded after the worker started and no entry recorded during an earlier invocation.

#### Scenario: Do not carry entries across invocations

- **GIVEN** a stored completed job A with at least one image, and no package `unknown-package`
- **WHEN** the packaging service handles the listed earlier invocation and then `GET /api/packages/unknown-package`, in the same process
- **THEN** `helper.get_logs()` contains no entry that mentions job A's `job_id` or the `package_id` created earlier
- **AND** `helper.get_logs()` contains no entry whose `event` is `worker_event_ignored` or `event_ignored`

##### Example: earlier invocations

| Earlier invocation | What it records |
| --- | --- |
| `{"op": "get_package", "package_id": "p-of-job-A"}` | an `event_ignored` entry |
| `{"_async_worker": true, "_worker_type": "photos", "job_id": <job A>}` | a `worker_event_ignored` entry carrying `job_id` |
| `POST /api/packages` with `{"job_id": <job A>, "indices": [0]}` that creates package P | a message naming P before the package worker is dispatched |

#### Scenario: Store only the worker's own entries in the package log

- **GIVEN** a stored completed job A with at least one image
- **WHEN** the packaging service handles `POST /api/packages` with `{"job_id": <job A>, "indices": [0]}`, creating package P, then the ignored event `{"_async_worker": true, "_worker_type": "photos", "job_id": "other-job"}`, and then runs the package worker for P
- **THEN** `packages/{P}/{P}_logs.json` holds `{"package_id": <P>, "logs": [...]}` with at least one entry
- **AND** no entry in that log mentions `other-job`, and none has `event` equal to `worker_event_ignored`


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
  - apps/backend/src/helper.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/packager/api.py
  - apps/backend/src/packager/repository.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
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
  - apps/backend/src/storage/keys.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - infra/README.md
  - infra/photo-resources.yaml
  - infra/platform/VERSION
  - infra/platform/api-gateway.yaml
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
  - apps/backend/tests/test_photo_submission_forward.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_routes.py
  - apps/backend/tests/test_workers.py
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/shared/photo_resources_test.go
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