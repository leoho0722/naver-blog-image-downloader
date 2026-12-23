# web-download-flow Specification

## Purpose

Web 版下載流程——呼叫後端打包 API、輪詢進度、透過 pre-signed URL 觸發瀏覽器下載。

## Requirements

### Requirement: Download triggers backend packaging API

The download flow SHALL send `POST /api/packages` with a JSON body that contains `job_id` and optional `indices`. For "Download All", `indices` SHALL be omitted. For "Download Selected", `indices` SHALL contain the indices of selected photos. For single image download, `indices` SHALL contain a single index. The package request SHALL carry no `Idempotency-Key` and SHALL be sent once even when it fails with a network error, a timeout, or HTTP 502, 503, or 504, because each request can create a new package.

#### Scenario: Trigger download all

- **WHEN** user clicks "Download All as ZIP"
- **THEN** the system sends `POST /api/packages` with body `{ "job_id": "<id>" }`

#### Scenario: Trigger download selected

- **WHEN** user has photos at indices 0, 3, 7 selected and clicks "Download Selected as ZIP"
- **THEN** the system sends `POST /api/packages` with body `{ "job_id": "<id>", "indices": [0, 3, 7] }`

#### Scenario: Send a package request once after a network error

- **WHEN** the `POST /api/packages` request fails with a network error
- **THEN** the system sends no second package request and displays the localized network error


<!-- @trace
source: switch-web-to-resource-routes
updated: 2026-12-16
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
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - infra/README.md
tests:
  - apps/web/src/__tests__/components/gallery/PhotoCard.test.tsx
  - apps/web/src/__tests__/lib/services/blog-id.test.ts
  - apps/backend/tests/api.http
  - apps/web/src/__tests__/lib/hooks/use-polling.test.ts
  - apps/web/src/__tests__/lib/services/url-validator.test.ts
  - apps/web/src/__tests__/lib/stores/use-gallery-store.test.ts
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/setup.ts
  - apps/web/src/__tests__/components/blog-input/BlogInputForm.test.tsx
-->

---
### Requirement: Poll packaging status until completion

The download flow SHALL poll `GET /api/packages/{package_id}` every 3 seconds after submitting a package request. Polling SHALL continue until the status is "completed" or "failed", or until a maximum of 200 attempts. A failed package returned with HTTP 500 and a package `status` SHALL be handled as a failed status. When packaging fails with a string `error` from the server, either in a package request response or in a failed package status, the dialog SHALL display that string. Otherwise the dialog SHALL display the message of the current locale: `packagingFailed` for a failed status without `error`, `packagingTimeout` after 200 attempts, `errorNetworkError` for a network error, `errorTimeout` for a request timeout, `errorServerUnavailable` for HTTP 502, 503, or 504 after any retries allowed for the request, `errorServerError` for HTTP 500, and `packagingFailed` for any other failure. The dialog SHALL NOT display browser error text, HTTP status text, raw response text, or fixed Traditional Chinese text produced by the Web client. When the download state is reset while a package request or a status poll is still waiting for a response, the later response SHALL NOT change the download state or navigate the browser.

#### Scenario: Packaging completes successfully

- **WHEN** the packaging status changes from "processing" to "completed"
- **THEN** polling stops and the download URL is obtained

#### Scenario: Poll the package with a GET request

- **GIVEN** `POST /api/packages` returned HTTP 202 with `package_id` `p1` and status "processing"
- **WHEN** the next status poll is sent
- **THEN** the request is `GET /api/packages/p1` with no request body

#### Scenario: Packaging fails

- **WHEN** the packaging status changes to "failed"
- **THEN** polling stops and an error message is displayed to the user

##### Example: Failed package returned with HTTP 500

- **GIVEN** a package is being polled
- **WHEN** `GET /api/packages/p1` responds with HTTP 500 and body `{"package_id": "p1", "status": "failed", "error": "打包服務忙碌中，請稍後再試。"}`
- **THEN** polling stops and the dialog displays `打包服務忙碌中，請稍後再試。`

#### Scenario: Packaging times out

- **WHEN** polling reaches 200 attempts without completion
- **THEN** a timeout error is displayed to the user

#### Scenario: Show a localized packaging network error

- **GIVEN** the locale is `en`
- **WHEN** the package request fails with a network error
- **THEN** the dialog displays the English value of `errorNetworkError` and does not display `Failed to fetch`

#### Scenario: Localize the packaging timeout

- **GIVEN** the locale is `ja`
- **WHEN** polling reaches 200 attempts without completion
- **THEN** the dialog displays the Japanese value of `packagingTimeout`

#### Scenario: Ignore a superseded packaging run

- **GIVEN** a packaging run is waiting for a status poll response
- **WHEN** the gallery switches to another result and resets the download state before the response arrives
- **THEN** the response leaves the download state reset and the browser is not navigated to that package's ZIP


<!-- @trace
source: switch-web-to-resource-routes
updated: 2026-12-16
code:
  - .github/workflows/web-ci.yml
  - README.md
  - apps/backend-go/README.md
  - apps/backend-go/submit.go
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/src/routes/photos.py
  - apps/web/.npmrc
  - apps/web/CLAUDE.md
  - apps/web/package.json
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/photos.ts
  - apps/web/src/lib/api/types.ts
  - apps/web/src/lib/i18n/messages/en.json
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/web/src/lib/services/url-validator.ts
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/src/lib/stores/use-download-store.ts
  - infra/README.md
tests:
  - apps/backend-go/observability_test.go
  - apps/backend-go/submit_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/web/src/__tests__/components/blog-input/BlogInputForm.test.tsx
  - apps/web/src/__tests__/components/download/DownloadProgress.test.tsx
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/lib/services/url-validator.test.ts
-->

---
### Requirement: Trigger browser download via pre-signed URL

When packaging is completed, the system SHALL trigger a browser download by setting `window.location.href` to the pre-signed S3 download URL. This approach avoids CORS restrictions since browser navigation is not subject to CORS checks.

#### Scenario: Automatic download after packaging completes

- **WHEN** packaging status is "completed" with a `download_url`
- **THEN** the browser navigates to `download_url`, triggering the ZIP file download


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
### Requirement: Download progress dialog

The DownloadProgress component SHALL display a native modal dialog while a packaging request is active. While packaging, the dialog SHALL show the localized packaging text and hint together with an indeterminate native `<progress>` element whose accessible name is the packaging text; under `prefers-reduced-motion: reduce` the indeterminate animation SHALL slow down instead of stopping. While packaging, Escape and other close requests SHALL NOT close the dialog. When packaging completes, the browser download SHALL be triggered automatically and the dialog SHALL show a success summary with the photo count and an OK button. When packaging fails, the dialog SHALL show the error message and a close button. The success and failure messages SHALL be rendered inside a `role="status"` region so that assistive technologies announce them. In the completed and failed states, activating the OK or close button, or pressing Escape, SHALL close the dialog and reset the download state to idle.

#### Scenario: Show packaging progress

- **WHEN** packaging is in progress
- **THEN** a modal dialog displays the packaging text with an indeterminate `<progress>` element named by that text

#### Scenario: Escape is ignored while packaging

- **WHEN** packaging is in progress and the user presses Escape
- **THEN** the dialog stays open and packaging continues

#### Scenario: Completion triggers the download and shows a summary

- **WHEN** the download URL is obtained for a package of 12 photos
- **THEN** the browser navigates to the download URL and the dialog shows the success summary for 12 photos with an OK button inside a status region

#### Scenario: Show error with close button

- **WHEN** packaging fails
- **THEN** the dialog shows the error message inside a status region and a close button

#### Scenario: Escape closes after completion or failure

- **WHEN** the dialog shows the success summary or the error message and the user presses Escape
- **THEN** the dialog closes and the download phase returns to idle

<!-- @trace
source: web-modern-platform-refresh
updated: 2026-11-26
code:
  - apps/web/CLAUDE.md
  - apps/web/index.html
  - apps/web/package.json
  - apps/web/src/components/blog-input/BlogInputForm.tsx
  - apps/web/src/components/blog-input/FetchProgress.tsx
  - apps/web/src/components/download/DownloadProgress.tsx
  - apps/web/src/components/gallery/ImageViewer.tsx
  - apps/web/src/components/gallery/PhotoCard.tsx
  - apps/web/src/components/gallery/PhotoGrid.tsx
  - apps/web/src/components/layout/AppHeaderControls.tsx
  - apps/web/src/components/layout/ThemeLocaleControls.tsx
  - apps/web/src/components/onboarding/OnboardingCard.tsx
  - apps/web/src/index.css
  - apps/web/src/lib/config/ui-controls.ts
  - apps/web/src/lib/hooks/use-color-scheme.ts
  - apps/web/src/lib/hooks/use-modal-dialog.ts
  - apps/web/src/lib/i18n/messages/en.json
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/web/src/lib/polyfills/popover.ts
  - apps/web/src/lib/stores/use-settings-store.ts
  - apps/web/src/main.tsx
tests:
  - apps/web/src/__tests__/components/blog-input/BlogInputForm.test.tsx
  - apps/web/src/__tests__/components/download/DownloadProgress.test.tsx
  - apps/web/src/__tests__/components/gallery/ImageViewer.test.tsx
  - apps/web/src/__tests__/components/gallery/PhotoCard.test.tsx
  - apps/web/src/__tests__/components/layout/AppHeaderControls.test.tsx
  - apps/web/src/__tests__/components/layout/AppLayout.test.tsx
  - apps/web/src/__tests__/components/layout/PublicLayout.test.tsx
  - apps/web/src/__tests__/components/onboarding/OnboardingCard.test.tsx
  - apps/web/src/__tests__/lib/config/ui-controls.test.ts
  - apps/web/src/__tests__/lib/hooks/use-color-scheme.test.tsx
  - apps/web/src/__tests__/lib/hooks/use-modal-dialog.test.tsx
  - apps/web/src/__tests__/lib/polyfills/popover.test.ts
  - apps/web/src/__tests__/lib/stores/use-settings-store.test.ts
  - apps/web/src/__tests__/routes.test.tsx
  - apps/web/src/__tests__/setup.ts
  - apps/web/src/__tests__/test-utils/dialog.ts
-->
