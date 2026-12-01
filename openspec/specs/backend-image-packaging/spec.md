# backend-image-packaging Specification

## Purpose

後端圖片打包服務——接收 job_id 與可選 indices，從 Naver CDN 下載圖片、打包為 ZIP、上傳至 S3，回傳 pre-signed 下載連結。支援快取機制，相同 job_id + indices 的重複請求直接回傳現有 ZIP。

## Requirements

### Requirement: Package action accepts job_id and optional indices

The `/api/photos` endpoint SHALL accept `action: "package"` requests with a `job_id` (required) and an optional `indices` array of integers. When `indices` is omitted, all images from the original job SHALL be packaged. The endpoint SHALL return HTTP 202 with a `package_id` and `status: "processing"` for a new package job. In the test environment, both completed Go extraction jobs and completed Python extraction jobs SHALL be eligible for this same packaging action. Selection indexes SHALL refer to the published `image_urls` order of the supplied job. Python SHALL check that an AI job has a stored `completed` status before cache lookup, dispatch, or worker downloads. The package action SHALL reject an AI job without persisted completion with HTTP 409. The rejection message SHALL state that extraction failed for a `failed` job and that extraction is still running for a `processing` job, and the package worker SHALL record the same distinction. When an AI job document has malformed AI fields, such as an `expires_at` that cannot be parsed, the package action SHALL return HTTP 500 with an `error` message and no package status, the package worker SHALL mark the package as failed with an `error` message, and neither condition SHALL escape as an unhandled Lambda error.

#### Scenario: Package all images from a completed job

- **WHEN** client sends `{ "action": "package", "job_id": "<valid-job-id>" }` and the job status is "completed"
- **THEN** the system returns HTTP 202 with `{ "package_id": "<uuid>", "status": "processing" }`

#### Scenario: Package selected images by indices

- **WHEN** client sends `{ "action": "package", "job_id": "<valid-job-id>", "indices": [0, 2, 4] }`
- **THEN** the system packages only the images at positions 0, 2, and 4 from the job's `image_urls` array

#### Scenario: Package request with invalid job_id

- **WHEN** client sends `{ "action": "package", "job_id": "<non-existent-id>" }`
- **THEN** the system returns HTTP 404 with `{ "error": "任務不存在" }`

#### Scenario: Package request with missing job_id

- **WHEN** client sends `{ "action": "package" }`
- **THEN** the system returns HTTP 400 with `{ "error": "缺少 job_id 參數" }`

#### Scenario: Download the first and third photos of a completed Go job

- **GIVEN** a completed Go job in the test environment publishes an ordered list of 10 valid article photos
- **WHEN** the client requests its first and third photos using `indices: [0, 2]` and polls the package to completion
- **THEN** the existing package interface returns an S3 pre-signed URL whose ZIP contains exactly the first and third photos from the published list

#### Scenario: Reject packaging for an incomplete AI job

- **GIVEN** an AI extraction job has a persisted `processing` or `failed` status
- **WHEN** a client requests a ZIP for the job
- **THEN** the package action returns HTTP 409 with a message for that status, without returning a cached package or starting a package worker

##### Example: Rejection message by AI job status

| Persisted status | HTTP status | `error` |
| --- | --- | --- |
| `processing` | 409 | `AI 解析尚未完成，請稍後再試。` |
| `failed` | 409 | `AI 解析已失敗，無法打包，請重新提交文章。` |

#### Scenario: Report malformed AI job data when packaging

- **GIVEN** an AI job document whose `expires_at` cannot be parsed
- **WHEN** a client requests a ZIP for the job, or a package worker receives that job
- **THEN** the package action returns HTTP 500 with an `error` message and no package status, and the package worker marks the package as failed with an `error` message


<!-- @trace
source: add-go-agent-photo-parser
updated: 2026-12-01
code:
  - .devcontainer/devcontainer.json
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-pages.yml
  - .github/workflows/web-ci.yml
  - README.md
  - apps/backend-go/Dockerfile
  - apps/backend-go/README.md
  - apps/backend-go/candidates.go
  - apps/backend-go/go.mod
  - apps/backend-go/go.sum
  - apps/backend-go/job_store.go
  - apps/backend-go/main.go
  - apps/backend-go/observability.go
  - apps/backend-go/parser.go
  - apps/backend-go/secret.go
  - apps/backend-go/submit.go
  - apps/backend-go/testdata/naver_smarteditor_mobile.html
  - apps/backend-go/worker.go
  - apps/backend/pyproject.toml
  - apps/backend/src/job_store/base.py
  - apps/backend/src/job_store/job.py
  - apps/backend/src/routes/photos.py
  - apps/web/.env.example
  - apps/web/.npmrc
  - apps/web/leokit-scope-plugin.ts
  - apps/web/package.json
  - apps/web/src/components/blog-input/BlogInputForm.tsx
  - apps/web/src/components/blog-input/LeoKitBlogControls.tsx
  - apps/web/src/components/blog-input/leokit-blog-controls.css
  - apps/web/src/components/download/DownloadProgress.tsx
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/photos.ts
  - apps/web/src/lib/config/api.ts
  - apps/web/src/lib/i18n/messages/en.json
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/src/lib/stores/use-download-store.ts
  - apps/web/src/pages/GalleryPage.tsx
  - apps/web/src/vite-env.d.ts
  - apps/web/vite.config.ts
  - infra/README.md
  - infra/test-api-gateway.yaml
  - infra/test-photo-resources.yaml
tests:
  - apps/backend-go/candidates_test.go
  - apps/backend-go/infra_contract_test.go
  - apps/backend-go/job_state_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/parser_test.go
  - apps/backend-go/secret_test.go
  - apps/backend-go/submit_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/fixtures/ai-photo-jobs.json
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/web/src/__tests__/build/leokit-scope-plugin.test.ts
  - apps/web/src/__tests__/components/blog-input/BlogInputForm.test.tsx
  - apps/web/src/__tests__/components/download/DownloadProgress.test.tsx
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/pages/GalleryPage.test.tsx
  - apps/web/src/__tests__/pages/HomePage.test.tsx
-->

---
### Requirement: Package cache reuses existing ZIP for same job and indices

When a `package` request arrives, the system SHALL compute a cache key from `job_id` and sorted `indices` (using `SHA-256(job_id + ":" + sorted(indices).join(","))`, first 16 characters). The system SHALL query existing packages in S3 for a matching `cache_key` with status "completed". If a matching completed package is found and the ZIP file still exists in S3, the system SHALL return HTTP 200 with the existing `package_id` and a freshly generated pre-signed URL, without triggering a new worker. If no match is found, the system SHALL proceed with creating a new package.

#### Scenario: Reuse existing completed package

- **WHEN** client sends `{ "action": "package", "job_id": "abc", "indices": [0, 1, 2] }` and a completed package with the same cache key exists in S3
- **THEN** the system returns HTTP 200 with the existing `package_id`, a new pre-signed `download_url`, `file_count`, and `file_size`

#### Scenario: No cache match proceeds normally

- **WHEN** client sends `{ "action": "package", "job_id": "abc", "indices": [0, 1, 2] }` and no completed package with matching cache key exists
- **THEN** the system creates a new package job and returns HTTP 202 with a new `package_id`

#### Scenario: Cache key with all images (no indices)

- **WHEN** client sends `{ "action": "package", "job_id": "abc" }` without indices and a cached package for all images exists
- **THEN** the system returns the cached result (cache key uses `"all"` as the indices component)

#### Scenario: Expired cache (ZIP deleted by lifecycle)

- **WHEN** a completed package exists in metadata but the ZIP file has been deleted by S3 lifecycle policy
- **THEN** the system treats it as a cache miss and creates a new package


<!-- @trace
source: web-app-with-backend-packaging
updated: 2026-04-12
code:
  - apps/web/src/pages/GalleryPage.tsx
  - apps/web/tsconfig.tsbuildinfo
  - apps/web/src/lib/i18n/messages/ja.json
  - CLAUDE.md
  - apps/web/src/lib/services/url-validator.ts
  - apps/web/src/lib/services/blog-id.ts
  - apps/web/CLAUDE.md
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/index.html
  - apps/backend/src/data_models.py
  - apps/web/src/components/blog-input/BlogInputForm.tsx
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/backend/src/routes/photos.py
  - apps/web/package.json
  - apps/web/src/components/settings/LanguageSwitcher.tsx
  - apps/web/src/lib/api/photos.ts
  - apps/web/src/pages/NotFoundPage.tsx
  - apps/web/public/icons.svg
  - apps/web/src/components/gallery/ImageViewer.tsx
  - apps/web/src/components/gallery/SelectionToolbar.tsx
  - apps/backend/pyproject.toml
  - apps/backend/src/response_builder.py
  - apps/web/src/components/blog-input/FetchProgress.tsx
  - apps/web/src/lib/api/types.ts
  - apps/web/vite.config.ts
  - apps/web/src/components/layout/RootLayout.tsx
  - .github/workflows/web-ci.yml
  - apps/web/src/lib/hooks/use-clipboard.ts
  - apps/web/src/lib/api/client.ts
  - apps/web/src/App.tsx
  - apps/backend/README.md
  - apps/web/src/components/settings/SettingsDrawer.tsx
  - apps/backend/CLAUDE.md
  - apps/web/src/index.css
  - apps/web/src/components/settings/ThemeSwitcher.tsx
  - apps/web/src/routes.tsx
  - apps/web/src/lib/config/api.ts
  - apps/web/src/lib/stores/use-settings-store.ts
  - apps/web/tsconfig.json
  - apps/backend/requirements.txt
  - apps/web/.gitkeep
  - apps/web/public/icons/icon_new.png
  - README.md
  - apps/web/src/lib/i18n/messages/en.json
  - apps/backend/src/job_store/package.py
  - apps/web/.env.example
  - apps/web/public/icons/icon_default.png
  - apps/web/src/main.tsx
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/pages/HomePage.tsx
  - apps/backend/.envExample
  - apps/web/public/favicon.svg
  - apps/web/src/lib/stores/use-gallery-store.ts
  - apps/web/src/components/gallery/PhotoGrid.tsx
  - apps/web/src/lib/i18n/config.ts
  - apps/backend/src/app.py
  - apps/web/src/lib/stores/use-download-store.ts
  - apps/web/src/lib/hooks/use-polling.ts
  - apps/backend/.env.example
  - apps/backend/src/job_store/__init__.py
  - apps/web/src/components/download/DownloadProgress.tsx
  - apps/web/src/components/gallery/PhotoCard.tsx
tests:
  - apps/web/src/__tests__/components/gallery/PhotoCard.test.tsx
  - apps/web/src/__tests__/lib/services/blog-id.test.ts
  - apps/backend/tests/api.http
  - apps/web/src/__tests__/lib/hooks/use-polling.test.ts
  - apps/web/src/__tests__/lib/services/url-validator.test.ts
  - apps/web/src/__tests__/lib/stores/use-gallery-store.test.ts
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/setup.ts
-->

---
### Requirement: Package worker downloads images and creates ZIP

The package worker SHALL use `httpx.AsyncClient` to concurrently download images from Naver CDN to Lambda `/tmp`. The worker SHALL package all downloaded images into a ZIP file using Python `zipfile` module, upload the ZIP to S3 at `packages/{package_id}/images.zip`, and update the package status to "completed" with a pre-signed S3 download URL valid for 1 hour.

#### Scenario: Successful packaging of all images

- **WHEN** the package worker processes a request with 10 valid image URLs
- **THEN** the worker downloads all 10 images, creates a ZIP file, uploads to S3 at `packages/{package_id}/images.zip`, and updates status to "completed" with `download_url`, `file_count: 10`, and `file_size` in bytes

#### Scenario: Partial download failure during packaging

- **WHEN** the worker fails to download 2 out of 10 images
- **THEN** the worker packages the 8 successfully downloaded images into the ZIP file and updates status to "completed" with `file_count: 8`

#### Scenario: Complete failure during packaging

- **WHEN** the worker fails to download any images or encounters a critical error
- **THEN** the worker updates the package status to "failed" with an error message


<!-- @trace
source: web-app-with-backend-packaging
updated: 2026-04-12
code:
  - apps/web/src/pages/GalleryPage.tsx
  - apps/web/tsconfig.tsbuildinfo
  - apps/web/src/lib/i18n/messages/ja.json
  - CLAUDE.md
  - apps/web/src/lib/services/url-validator.ts
  - apps/web/src/lib/services/blog-id.ts
  - apps/web/CLAUDE.md
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/index.html
  - apps/backend/src/data_models.py
  - apps/web/src/components/blog-input/BlogInputForm.tsx
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/backend/src/routes/photos.py
  - apps/web/package.json
  - apps/web/src/components/settings/LanguageSwitcher.tsx
  - apps/web/src/lib/api/photos.ts
  - apps/web/src/pages/NotFoundPage.tsx
  - apps/web/public/icons.svg
  - apps/web/src/components/gallery/ImageViewer.tsx
  - apps/web/src/components/gallery/SelectionToolbar.tsx
  - apps/backend/pyproject.toml
  - apps/backend/src/response_builder.py
  - apps/web/src/components/blog-input/FetchProgress.tsx
  - apps/web/src/lib/api/types.ts
  - apps/web/vite.config.ts
  - apps/web/src/components/layout/RootLayout.tsx
  - .github/workflows/web-ci.yml
  - apps/web/src/lib/hooks/use-clipboard.ts
  - apps/web/src/lib/api/client.ts
  - apps/web/src/App.tsx
  - apps/backend/README.md
  - apps/web/src/components/settings/SettingsDrawer.tsx
  - apps/backend/CLAUDE.md
  - apps/web/src/index.css
  - apps/web/src/components/settings/ThemeSwitcher.tsx
  - apps/web/src/routes.tsx
  - apps/web/src/lib/config/api.ts
  - apps/web/src/lib/stores/use-settings-store.ts
  - apps/web/tsconfig.json
  - apps/backend/requirements.txt
  - apps/web/.gitkeep
  - apps/web/public/icons/icon_new.png
  - README.md
  - apps/web/src/lib/i18n/messages/en.json
  - apps/backend/src/job_store/package.py
  - apps/web/.env.example
  - apps/web/public/icons/icon_default.png
  - apps/web/src/main.tsx
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/pages/HomePage.tsx
  - apps/backend/.envExample
  - apps/web/public/favicon.svg
  - apps/web/src/lib/stores/use-gallery-store.ts
  - apps/web/src/components/gallery/PhotoGrid.tsx
  - apps/web/src/lib/i18n/config.ts
  - apps/backend/src/app.py
  - apps/web/src/lib/stores/use-download-store.ts
  - apps/web/src/lib/hooks/use-polling.ts
  - apps/backend/.env.example
  - apps/backend/src/job_store/__init__.py
  - apps/web/src/components/download/DownloadProgress.tsx
  - apps/web/src/components/gallery/PhotoCard.tsx
tests:
  - apps/web/src/__tests__/components/gallery/PhotoCard.test.tsx
  - apps/web/src/__tests__/lib/services/blog-id.test.ts
  - apps/backend/tests/api.http
  - apps/web/src/__tests__/lib/hooks/use-polling.test.ts
  - apps/web/src/__tests__/lib/services/url-validator.test.ts
  - apps/web/src/__tests__/lib/stores/use-gallery-store.test.ts
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/setup.ts
-->

---
### Requirement: Package status query returns current state

The `/api/photos` endpoint SHALL accept `action: "package_status"` requests with a `package_id`. The system SHALL return the current packaging state from S3.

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


<!-- @trace
source: web-app-with-backend-packaging
updated: 2026-04-12
code:
  - apps/web/src/pages/GalleryPage.tsx
  - apps/web/tsconfig.tsbuildinfo
  - apps/web/src/lib/i18n/messages/ja.json
  - CLAUDE.md
  - apps/web/src/lib/services/url-validator.ts
  - apps/web/src/lib/services/blog-id.ts
  - apps/web/CLAUDE.md
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/index.html
  - apps/backend/src/data_models.py
  - apps/web/src/components/blog-input/BlogInputForm.tsx
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/backend/src/routes/photos.py
  - apps/web/package.json
  - apps/web/src/components/settings/LanguageSwitcher.tsx
  - apps/web/src/lib/api/photos.ts
  - apps/web/src/pages/NotFoundPage.tsx
  - apps/web/public/icons.svg
  - apps/web/src/components/gallery/ImageViewer.tsx
  - apps/web/src/components/gallery/SelectionToolbar.tsx
  - apps/backend/pyproject.toml
  - apps/backend/src/response_builder.py
  - apps/web/src/components/blog-input/FetchProgress.tsx
  - apps/web/src/lib/api/types.ts
  - apps/web/vite.config.ts
  - apps/web/src/components/layout/RootLayout.tsx
  - .github/workflows/web-ci.yml
  - apps/web/src/lib/hooks/use-clipboard.ts
  - apps/web/src/lib/api/client.ts
  - apps/web/src/App.tsx
  - apps/backend/README.md
  - apps/web/src/components/settings/SettingsDrawer.tsx
  - apps/backend/CLAUDE.md
  - apps/web/src/index.css
  - apps/web/src/components/settings/ThemeSwitcher.tsx
  - apps/web/src/routes.tsx
  - apps/web/src/lib/config/api.ts
  - apps/web/src/lib/stores/use-settings-store.ts
  - apps/web/tsconfig.json
  - apps/backend/requirements.txt
  - apps/web/.gitkeep
  - apps/web/public/icons/icon_new.png
  - README.md
  - apps/web/src/lib/i18n/messages/en.json
  - apps/backend/src/job_store/package.py
  - apps/web/.env.example
  - apps/web/public/icons/icon_default.png
  - apps/web/src/main.tsx
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/pages/HomePage.tsx
  - apps/backend/.envExample
  - apps/web/public/favicon.svg
  - apps/web/src/lib/stores/use-gallery-store.ts
  - apps/web/src/components/gallery/PhotoGrid.tsx
  - apps/web/src/lib/i18n/config.ts
  - apps/backend/src/app.py
  - apps/web/src/lib/stores/use-download-store.ts
  - apps/web/src/lib/hooks/use-polling.ts
  - apps/backend/.env.example
  - apps/backend/src/job_store/__init__.py
  - apps/web/src/components/download/DownloadProgress.tsx
  - apps/web/src/components/gallery/PhotoCard.tsx
tests:
  - apps/web/src/__tests__/components/gallery/PhotoCard.test.tsx
  - apps/web/src/__tests__/lib/services/blog-id.test.ts
  - apps/backend/tests/api.http
  - apps/web/src/__tests__/lib/hooks/use-polling.test.ts
  - apps/web/src/__tests__/lib/services/url-validator.test.ts
  - apps/web/src/__tests__/lib/stores/use-gallery-store.test.ts
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/setup.ts
-->

---
### Requirement: PackageStore manages S3 state

`PackageStore(BaseStore)` SHALL provide `create_package`, `update_package`, `get_package`, `generate_download_url`, and `find_by_cache_key` methods. The S3 key format SHALL be `packages/{package_id}/{package_id}_results.json` for state and `packages/{package_id}/images.zip` for the ZIP file. Each package metadata SHALL include a `cache_key` field. `generate_download_url` SHALL return an S3 pre-signed URL valid for 1 hour. `find_by_cache_key` SHALL search existing packages for a matching cache key with status "completed".

#### Scenario: Create a new package job

- **WHEN** `create_package(job_id, indices)` is called
- **THEN** a new UUID is generated, state is written to S3 with status "processing", and the UUID is returned

#### Scenario: Generate pre-signed download URL

- **WHEN** `generate_download_url(package_id)` is called for a completed package
- **THEN** an S3 pre-signed URL for `packages/{package_id}/images.zip` valid for 3600 seconds is returned

#### Scenario: Find package by cache key

- **WHEN** `find_by_cache_key(cache_key)` is called and a completed package with that cache key exists
- **THEN** the package metadata dict is returned

#### Scenario: No package found by cache key

- **WHEN** `find_by_cache_key(cache_key)` is called and no matching completed package exists
- **THEN** `None` is returned


<!-- @trace
source: web-app-with-backend-packaging
updated: 2026-04-12
code:
  - apps/web/src/pages/GalleryPage.tsx
  - apps/web/tsconfig.tsbuildinfo
  - apps/web/src/lib/i18n/messages/ja.json
  - CLAUDE.md
  - apps/web/src/lib/services/url-validator.ts
  - apps/web/src/lib/services/blog-id.ts
  - apps/web/CLAUDE.md
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/index.html
  - apps/backend/src/data_models.py
  - apps/web/src/components/blog-input/BlogInputForm.tsx
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/backend/src/routes/photos.py
  - apps/web/package.json
  - apps/web/src/components/settings/LanguageSwitcher.tsx
  - apps/web/src/lib/api/photos.ts
  - apps/web/src/pages/NotFoundPage.tsx
  - apps/web/public/icons.svg
  - apps/web/src/components/gallery/ImageViewer.tsx
  - apps/web/src/components/gallery/SelectionToolbar.tsx
  - apps/backend/pyproject.toml
  - apps/backend/src/response_builder.py
  - apps/web/src/components/blog-input/FetchProgress.tsx
  - apps/web/src/lib/api/types.ts
  - apps/web/vite.config.ts
  - apps/web/src/components/layout/RootLayout.tsx
  - .github/workflows/web-ci.yml
  - apps/web/src/lib/hooks/use-clipboard.ts
  - apps/web/src/lib/api/client.ts
  - apps/web/src/App.tsx
  - apps/backend/README.md
  - apps/web/src/components/settings/SettingsDrawer.tsx
  - apps/backend/CLAUDE.md
  - apps/web/src/index.css
  - apps/web/src/components/settings/ThemeSwitcher.tsx
  - apps/web/src/routes.tsx
  - apps/web/src/lib/config/api.ts
  - apps/web/src/lib/stores/use-settings-store.ts
  - apps/web/tsconfig.json
  - apps/backend/requirements.txt
  - apps/web/.gitkeep
  - apps/web/public/icons/icon_new.png
  - README.md
  - apps/web/src/lib/i18n/messages/en.json
  - apps/backend/src/job_store/package.py
  - apps/web/.env.example
  - apps/web/public/icons/icon_default.png
  - apps/web/src/main.tsx
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/pages/HomePage.tsx
  - apps/backend/.envExample
  - apps/web/public/favicon.svg
  - apps/web/src/lib/stores/use-gallery-store.ts
  - apps/web/src/components/gallery/PhotoGrid.tsx
  - apps/web/src/lib/i18n/config.ts
  - apps/backend/src/app.py
  - apps/web/src/lib/stores/use-download-store.ts
  - apps/web/src/lib/hooks/use-polling.ts
  - apps/backend/.env.example
  - apps/backend/src/job_store/__init__.py
  - apps/web/src/components/download/DownloadProgress.tsx
  - apps/web/src/components/gallery/PhotoCard.tsx
tests:
  - apps/web/src/__tests__/components/gallery/PhotoCard.test.tsx
  - apps/web/src/__tests__/lib/services/blog-id.test.ts
  - apps/backend/tests/api.http
  - apps/web/src/__tests__/lib/hooks/use-polling.test.ts
  - apps/web/src/__tests__/lib/services/url-validator.test.ts
  - apps/web/src/__tests__/lib/stores/use-gallery-store.test.ts
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/setup.ts
-->

---
### Requirement: Async worker dispatch supports package type

`app.py`'s `handle_async_worker` SHALL dispatch events with `_worker_type: "package"` to the package worker function in `routes/photos.py`.

#### Scenario: Package worker triggered by async invoke

- **WHEN** Lambda receives an event with `{ "_async_worker": true, "_worker_type": "package", "package_id": "...", "job_id": "...", "indices": [...] }`
- **THEN** the system calls the package worker function with the event data

<!-- @trace
source: web-app-with-backend-packaging
updated: 2026-04-12
code:
  - apps/web/src/pages/GalleryPage.tsx
  - apps/web/tsconfig.tsbuildinfo
  - apps/web/src/lib/i18n/messages/ja.json
  - CLAUDE.md
  - apps/web/src/lib/services/url-validator.ts
  - apps/web/src/lib/services/blog-id.ts
  - apps/web/CLAUDE.md
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/index.html
  - apps/backend/src/data_models.py
  - apps/web/src/components/blog-input/BlogInputForm.tsx
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/backend/src/routes/photos.py
  - apps/web/package.json
  - apps/web/src/components/settings/LanguageSwitcher.tsx
  - apps/web/src/lib/api/photos.ts
  - apps/web/src/pages/NotFoundPage.tsx
  - apps/web/public/icons.svg
  - apps/web/src/components/gallery/ImageViewer.tsx
  - apps/web/src/components/gallery/SelectionToolbar.tsx
  - apps/backend/pyproject.toml
  - apps/backend/src/response_builder.py
  - apps/web/src/components/blog-input/FetchProgress.tsx
  - apps/web/src/lib/api/types.ts
  - apps/web/vite.config.ts
  - apps/web/src/components/layout/RootLayout.tsx
  - .github/workflows/web-ci.yml
  - apps/web/src/lib/hooks/use-clipboard.ts
  - apps/web/src/lib/api/client.ts
  - apps/web/src/App.tsx
  - apps/backend/README.md
  - apps/web/src/components/settings/SettingsDrawer.tsx
  - apps/backend/CLAUDE.md
  - apps/web/src/index.css
  - apps/web/src/components/settings/ThemeSwitcher.tsx
  - apps/web/src/routes.tsx
  - apps/web/src/lib/config/api.ts
  - apps/web/src/lib/stores/use-settings-store.ts
  - apps/web/tsconfig.json
  - apps/backend/requirements.txt
  - apps/web/.gitkeep
  - apps/web/public/icons/icon_new.png
  - README.md
  - apps/web/src/lib/i18n/messages/en.json
  - apps/backend/src/job_store/package.py
  - apps/web/.env.example
  - apps/web/public/icons/icon_default.png
  - apps/web/src/main.tsx
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/pages/HomePage.tsx
  - apps/backend/.envExample
  - apps/web/public/favicon.svg
  - apps/web/src/lib/stores/use-gallery-store.ts
  - apps/web/src/components/gallery/PhotoGrid.tsx
  - apps/web/src/lib/i18n/config.ts
  - apps/backend/src/app.py
  - apps/web/src/lib/stores/use-download-store.ts
  - apps/web/src/lib/hooks/use-polling.ts
  - apps/backend/.env.example
  - apps/backend/src/job_store/__init__.py
  - apps/web/src/components/download/DownloadProgress.tsx
  - apps/web/src/components/gallery/PhotoCard.tsx
tests:
  - apps/web/src/__tests__/components/gallery/PhotoCard.test.tsx
  - apps/web/src/__tests__/lib/services/blog-id.test.ts
  - apps/backend/tests/api.http
  - apps/web/src/__tests__/lib/hooks/use-polling.test.ts
  - apps/web/src/__tests__/lib/services/url-validator.test.ts
  - apps/web/src/__tests__/lib/stores/use-gallery-store.test.ts
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/setup.ts
-->

---
### Requirement: Python validates downloads from AI extraction jobs

For a Go extraction job, Python SHALL validate each selected image URL and every redirect destination against the approved HTTPS image hosts before fetching it. Each downloaded photo SHALL have a safe, unique file name in the ZIP. The file name SHALL keep Unicode letters, digits, `_`, `.`, and `-` from the decoded source file name and SHALL replace every other character with `_`. A source name that is empty, `.`, `..`, undecodable, or contains a path separator or control character SHALL become `photo_<position>.jpg`, where `<position>` is the photo's 1-based position in the job's published `image_urls`. The file name SHALL be at most 255 UTF-8 bytes and truncation SHALL NOT split a multi-byte character. Existing package status and partial-download behavior SHALL apply.

#### Scenario: Reject an image URL or redirect outside the approved hosts

- **GIVEN** an AI extraction result includes a URL outside the approved hosts or a URL that redirects outside the approved hosts
- **WHEN** the Python worker packages that job
- **THEN** the worker does not issue a download to the disallowed destination and counts that photo as a failed download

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

<!-- @trace
source: add-go-agent-photo-parser
updated: 2026-12-01
code:
  - .devcontainer/devcontainer.json
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-pages.yml
  - .github/workflows/web-ci.yml
  - README.md
  - apps/backend-go/Dockerfile
  - apps/backend-go/README.md
  - apps/backend-go/candidates.go
  - apps/backend-go/go.mod
  - apps/backend-go/go.sum
  - apps/backend-go/job_store.go
  - apps/backend-go/main.go
  - apps/backend-go/observability.go
  - apps/backend-go/parser.go
  - apps/backend-go/secret.go
  - apps/backend-go/submit.go
  - apps/backend-go/testdata/naver_smarteditor_mobile.html
  - apps/backend-go/worker.go
  - apps/backend/pyproject.toml
  - apps/backend/src/job_store/base.py
  - apps/backend/src/job_store/job.py
  - apps/backend/src/routes/photos.py
  - apps/web/.env.example
  - apps/web/.npmrc
  - apps/web/leokit-scope-plugin.ts
  - apps/web/package.json
  - apps/web/src/components/blog-input/BlogInputForm.tsx
  - apps/web/src/components/blog-input/LeoKitBlogControls.tsx
  - apps/web/src/components/blog-input/leokit-blog-controls.css
  - apps/web/src/components/download/DownloadProgress.tsx
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/photos.ts
  - apps/web/src/lib/config/api.ts
  - apps/web/src/lib/i18n/messages/en.json
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/src/lib/stores/use-download-store.ts
  - apps/web/src/pages/GalleryPage.tsx
  - apps/web/src/vite-env.d.ts
  - apps/web/vite.config.ts
  - infra/README.md
  - infra/test-api-gateway.yaml
  - infra/test-photo-resources.yaml
tests:
  - apps/backend-go/candidates_test.go
  - apps/backend-go/infra_contract_test.go
  - apps/backend-go/job_state_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/parser_test.go
  - apps/backend-go/secret_test.go
  - apps/backend-go/submit_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/fixtures/ai-photo-jobs.json
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/web/src/__tests__/build/leokit-scope-plugin.test.ts
  - apps/web/src/__tests__/components/blog-input/BlogInputForm.test.tsx
  - apps/web/src/__tests__/components/download/DownloadProgress.test.tsx
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/pages/GalleryPage.test.tsx
  - apps/web/src/__tests__/pages/HomePage.test.tsx
-->