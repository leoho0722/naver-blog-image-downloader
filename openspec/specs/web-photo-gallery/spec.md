# web-photo-gallery Specification

## Purpose

Web 版照片牆——響應式圖片 Grid、選取模式（個別/全選）、批次下載工具列。

## Requirements

### Requirement: Responsive photo grid layout

The PhotoGrid SHALL display photos in a responsive CSS grid: 2 columns below 640px, 3 columns from 640px, and 4 columns from 768px. Images SHALL use `<img>` tags with Naver CDN URLs directly and `referrerPolicy="no-referrer"` to prevent the browser from sending a `Referer` header that would cause Naver CDN to reject the image request. The first 4 photos in the grid SHALL NOT be lazy-loaded, and the first photo SHALL use `fetchpriority="high"`; every later photo SHALL use `loading="lazy"`.

#### Scenario: Mobile viewport displays 2 columns

- **WHEN** the viewport width is 375px and 10 photos are loaded
- **THEN** the grid renders with 2 columns

#### Scenario: Desktop viewport displays 4 columns

- **WHEN** the viewport width is 1440px and 10 photos are loaded
- **THEN** the grid renders with 4 columns

#### Scenario: Lazy loading of images

- **WHEN** the gallery page loads with 50 photos
- **THEN** only visible images are loaded initially; off-screen images load as the user scrolls

##### Example: loading attributes by grid position

| Photo position (1-based) | `loading` | `fetchpriority` |
| ------------------------ | --------- | --------------- |
| 1                        | absent    | `high`          |
| 2–4                      | absent    | absent          |
| 5 and later              | `lazy`    | absent          |

#### Scenario: Cross-origin image loading with no referrer

- **WHEN** the gallery page renders photos from Naver CDN on a non-Naver domain
- **THEN** the `<img>` tag includes `referrerPolicy="no-referrer"` and the images load successfully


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

---
### Requirement: Selection mode with individual and batch selection

The gallery SHALL support a selection mode toggled by a button. In selection mode, each photo card SHALL display a checkbox overlay. Users SHALL be able to select individual photos or select all photos at once.

#### Scenario: Toggle selection mode

- **WHEN** user clicks the selection mode button
- **THEN** checkboxes appear on all photo cards

#### Scenario: Select individual photo

- **WHEN** user clicks a photo card in selection mode
- **THEN** that photo is marked as selected with a visual indicator

#### Scenario: Select all photos

- **WHEN** user clicks "Select All" in selection mode
- **THEN** all photos are marked as selected

#### Scenario: Deselect all and exit selection mode

- **WHEN** user clicks the selection mode button again while in selection mode
- **THEN** all selections are cleared and checkboxes disappear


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
### Requirement: Selection toolbar with download actions

The SelectionToolbar SHALL appear when selection mode is active. It SHALL show the count of selected photos and provide two actions: "Download All as ZIP" and "Download Selected as ZIP" (enabled only when at least one photo is selected).

#### Scenario: Download all as ZIP

- **WHEN** user clicks "Download All as ZIP"
- **THEN** the download flow is triggered for all photos

#### Scenario: Download selected as ZIP

- **WHEN** user has 3 photos selected and clicks "Download Selected as ZIP"
- **THEN** the download flow is triggered for only the 3 selected photos

#### Scenario: Download selected disabled when none selected

- **WHEN** selection mode is active but no photos are selected
- **THEN** the "Download Selected as ZIP" button is disabled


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
### Requirement: Empty gallery state

The gallery SHALL display a centered message when no photos are available. A successfully completed fetch with an empty photo list SHALL open the gallery and show the localized empty state without download actions. Opening the gallery without an available result for the requested article SHALL return to the blog input. A failed fetch SHALL show its error on the blog input and SHALL NOT open the empty gallery.

#### Scenario: No photos returned from fetch

- **WHEN** the gallery page loads with an empty photos array from a completed fetch
- **THEN** a centered localized "No photos" message is displayed and download actions are unavailable

#### Scenario: Open the gallery without a result

- **WHEN** the user opens a gallery URL without a result for that article
- **THEN** the Web app returns to the blog input

##### Example: Open a gallery URL in a fresh tab

- **GIVEN** the tab has no result for `sample-post`
- **WHEN** the user opens `/app/gallery/sample-post`
- **THEN** the Web app returns to `/app`

#### Scenario: Show a failed read on the blog input

- **WHEN** the user submits an article and extraction reports failure
- **THEN** the Web app stays on the blog input and displays the extraction error

##### Example: Display the failed task error

- **GIVEN** the user has submitted a public article with the AI switch enabled
- **WHEN** the status response contains `status: "failed"` and `result.errors: ["無法讀取文章"]`
- **THEN** the blog input displays `無法讀取文章`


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
### Requirement: Selection state exposed to assistive technologies

In selection mode, each photo card button SHALL expose `aria-pressed` reflecting whether that photo is selected. Outside selection mode, the photo card button SHALL NOT expose `aria-pressed`, because activating it opens the image viewer instead of toggling a state.

#### Scenario: Selected card reports pressed state

- **WHEN** selection mode is on and the user selects the second photo
- **THEN** the second photo card button has `aria-pressed="true"` and the other cards have `aria-pressed="false"`

#### Scenario: No pressed state outside selection mode

- **WHEN** selection mode is off
- **THEN** no photo card button has an `aria-pressed` attribute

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
