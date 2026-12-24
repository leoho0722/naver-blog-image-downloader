# web-blog-input Specification

## Purpose

Web 版 URL 輸入功能——文字輸入框、剪貼簿貼上、拖放 URL、Naver URL 驗證與正規化、提交任務與輪詢進度。

## Requirements

### Requirement: URL text input with paste button

The BlogInputForm SHALL provide a text input field for entering Naver Blog URLs and a paste button that reads from `navigator.clipboard.readText()`. The input field SHALL display a placeholder hint showing the expected URL format.

#### Scenario: User types a URL

- **WHEN** user types `https://blog.naver.com/user/12345` into the input field
- **THEN** the input value updates to the typed URL

#### Scenario: User clicks paste button

- **WHEN** user clicks the paste button and clipboard contains `https://blog.naver.com/user/12345`
- **THEN** the input field is populated with the clipboard content

#### Scenario: Clipboard is empty

- **WHEN** user clicks the paste button and clipboard is empty
- **THEN** a toast notification informs the user that the clipboard is empty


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
### Requirement: Drag-and-drop URL support

The BlogInputForm SHALL accept URLs dragged and dropped onto the input area. The component SHALL extract text from the `DataTransfer` object and validate it as a Naver Blog URL.

#### Scenario: Valid URL dropped

- **WHEN** user drops text `https://blog.naver.com/user/12345` onto the input area
- **THEN** the input field is populated with the dropped URL

#### Scenario: Invalid text dropped

- **WHEN** user drops non-URL text onto the input area
- **THEN** the input is rejected and the field remains unchanged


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
### Requirement: URL validation before submission

The BlogInputForm SHALL validate the trimmed URL using the Naver URL validator before submission, so that only a URL pointing to a single Naver Blog article is submitted. Invalid URLs, including a Naver Blog home page, SHALL prevent submission, SHALL NOT trigger any API request, and SHALL display the invalid URL error message, which SHALL tell the user in the current locale to enter the URL of a single Naver Blog post. Empty URLs SHALL show an empty URL error.

#### Scenario: Submit valid URL

- **WHEN** user enters a valid Naver Blog article URL and clicks the fetch button
- **THEN** the fetch process begins

#### Scenario: Submit invalid URL

- **WHEN** user enters `https://example.com` and clicks the fetch button
- **THEN** an error message is displayed and no API call is made

#### Scenario: Submit a blog home page URL

- **WHEN** user enters `https://blog.naver.com/user` and clicks the fetch button
- **THEN** the invalid URL error message is displayed and no API call is made

##### Example: Invalid URL message in Traditional Chinese

- **GIVEN** the locale is `zh-TW`
- **WHEN** user submits `https://blog.naver.com/user`
- **THEN** the form displays `請貼上單篇 Naver Blog 文章的網址`

#### Scenario: Submit empty URL

- **WHEN** user clicks the fetch button with an empty input
- **THEN** an empty URL error message is displayed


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
### Requirement: Clipboard detection on window focus

The BlogInputForm SHALL listen for `window focus` events and check the clipboard for Naver Blog URLs. When a valid URL is detected, the user SHALL be prompted to paste it.

#### Scenario: Valid URL detected in clipboard on focus

- **WHEN** user switches back to the browser tab and clipboard contains a valid Naver Blog URL
- **THEN** a prompt appears asking if the user wants to paste the URL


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
### Requirement: Fetch photos with three-phase progress

The BlogInputForm SHALL call `submitJob(blogUrl)` to initiate photo extraction and then poll `checkJobStatus(jobId)` every 3 seconds (max 200 attempts). The UI SHALL display three progress phases: submitting, processing, and completed. On success, the HomePage effect SHALL first call `navigate()` to `/gallery/:blogId` with `fetchResult` and `jobId` as router state, then call `reset()` to clear the blog input store. The store reset MUST NOT occur before navigation is queued. Photo filenames extracted from image URLs SHALL be decoded via `decodeURIComponent()` before storage in the `PhotoEntity.filename` field. When a request fails with a string `error` from the server, the form SHALL display that string. When a request fails without such a string, the form SHALL display the message of the current locale for the failure type: `errorNetworkError` for a network error, `errorTimeout` for a request timeout, `errorServerUnavailable` for HTTP 502, 503, or 504 after any retries allowed for the request, `errorServerError` for HTTP 500, and `errorGeneric` for any other failure. The form SHALL NOT display browser error text, HTTP status text, raw response text, or fixed Traditional Chinese text produced by the Web client. When a polled job status is `failed`, the form SHALL display the job's `result.errors`; when they are empty and the response carries a non-empty string `error`, the form SHALL display that string.

#### Scenario: Successful fetch with navigation

- **WHEN** user submits a valid URL and the job completes with 10 images
- **THEN** the progress indicator shows submitting → processing → completed, then navigates to `/gallery/<blogId>` with `fetchResult` and `jobId` in router state

#### Scenario: Store reset after navigation

- **WHEN** the HomePage effect detects `fetchPhase === "completed"` with a non-null `fetchResult`
- **THEN** `navigate()` is called first, then `reset()` clears `blogUrl`, `fetchPhase`, `fetchResult`, and `jobId`

#### Scenario: Encoded filename decoding

- **WHEN** an image URL path segment contains URL-encoded characters (e.g., `%EC%82%AC%EC%A7%84.jpg`)
- **THEN** the `PhotoEntity.filename` stores the decoded string (e.g., `1_사진.jpg`)

#### Scenario: Fetch timeout after max attempts

- **WHEN** polling reaches 200 attempts without completion
- **THEN** a timeout error is displayed to the user

#### Scenario: Fetch failure from server

- **WHEN** the server returns job status "failed"
- **THEN** an error dialog displays the server error message

#### Scenario: Show a localized network error

- **GIVEN** the locale is `en`
- **WHEN** the submission fails with a network error such as a blocked cross-origin request
- **THEN** the form displays the English value of `errorNetworkError` and does not display `Failed to fetch`

##### Example: Failure type to displayed message

| Failure | Displayed message |
| --- | --- |
| Network error | `errorNetworkError` in the current locale |
| Request timeout | `errorTimeout` in the current locale |
| HTTP 503 with no `error` string, after any retries allowed for the request | `errorServerUnavailable` in the current locale |
| HTTP 500 without job status or `error` string | `errorServerError` in the current locale |
| HTTP 404 with non-JSON body | `errorGeneric` in the current locale |
| HTTP 400 with `{"error":"請貼上單篇 Naver 部落格文章的網址。"}` | `請貼上單篇 Naver 部落格文章的網址。` |

#### Scenario: Show the top-level error of a failed job

- **GIVEN** a submitted job
- **WHEN** a status poll returns `{ "status": "failed", "error": "任務失敗" }` without `result.errors`
- **THEN** the form displays `任務失敗`


<!-- @trace
source: fix-ai-parser-pr-review-findings
updated: 2026-12-01
code:
  - .github/workflows/web-ci.yml
  - apps/backend-go/README.md
  - apps/backend-go/submit.go
  - apps/backend-go/worker.go
  - apps/backend/src/routes/photos.py
  - apps/web/.npmrc
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/types.ts
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/src/lib/stores/use-download-store.ts
tests:
  - apps/backend-go/observability_test.go
  - apps/backend-go/submit_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/web/src/__tests__/components/download/DownloadProgress.test.tsx
  - apps/web/src/__tests__/lib/api/client.test.ts
-->

---
### Requirement: Accessible URL input field

In every deployment the BlogInputForm SHALL use a LeoKit TextField for the URL input, a LeoKit Button for the paste button, and a submit-type LeoKit Button for the fetch button, and these controls SHALL follow the resolved light or dark theme. The buttons SHALL keep their existing localized labels, both buttons SHALL be disabled while a request is in progress, and the fetch button SHALL show the localized fetching label during that time. Synchronizing the URL field, the buttons, and the AI switch SHALL preserve input focus and reflect the current locale and enabled state. LeoKit styles SHALL be confined to these controls. The BlogInputForm URL input SHALL be associated with a visually hidden `<label>` whose text comes from the localized key `blogInputUrlLabel`. The placeholder SHALL remain a format hint only. The input SHALL set `name="blogUrl"`, `required`, `autocapitalize="none"`, `autocorrect="off"`, `spellcheck="false"`, and `enterkeyhint="go"`, and its computed font size SHALL be at least 16px so that iOS Safari does not zoom the page when the input gains focus. The form SHALL set `noValidate` so that validation errors are always reported by the app's localized messages instead of the browser's native validation bubble. When an error message is shown, it SHALL be rendered with `role="alert"` and referenced by the input's `aria-describedby`. For the empty-URL and invalid-URL errors the input SHALL also set `aria-invalid="true"`. The paste button SHALL NOT carry an `aria-label` that duplicates its visible text.

#### Scenario: Input has a programmatic label

- **WHEN** the home page renders the blog input form
- **THEN** the URL input's accessible name is the localized `blogInputUrlLabel` text

#### Scenario: App validation replaces the native bubble

- **WHEN** the user submits `blog.naver.com/user/1` without a scheme
- **THEN** no native validation bubble appears, the localized invalid-URL message is shown with `role="alert"`, and the input has `aria-invalid="true"` and `aria-describedby` pointing at that message

##### Example: error type to input state

| Error type | `aria-invalid` on input | Message referenced by `aria-describedby` |
| --- | --- | --- |
| `emptyUrl` | `true` | yes |
| `invalidUrl` | `true` | yes |
| `networkError` | absent | yes |
| no error | absent | no |

#### Scenario: Use LeoKit controls in every deployment

- **GIVEN** the Web app is built for any deployment
- **WHEN** the blog input form renders
- **THEN** the URL field is a LeoKit TextField, the paste and fetch buttons are LeoKit Buttons, and the AI switch is a LeoKit Toggle

#### Scenario: Show the fetching state on the LeoKit buttons

- **GIVEN** the user has submitted a valid article URL
- **WHEN** the request is in progress
- **THEN** both LeoKit buttons are disabled and the fetch button shows the localized `blogInputFetching` label

#### Scenario: Keep LeoKit styles scoped when LeoKit is linked from source

- **GIVEN** the LeoKit stylesheets resolve to a path outside `node_modules`, as with a linked local checkout
- **WHEN** the Web app is built
- **THEN** every LeoKit rule in the output is scoped to `.leokit-blog-controls`, and a build that loads a LeoKit stylesheet without scoping any of its rules fails

#### Scenario: Preserve paste and drop in the LeoKit URL field

- **GIVEN** the blog input form is displayed
- **WHEN** the user pastes through the form's paste button or drops a valid article URL on the form
- **THEN** the URL field displays the supplied URL and submission uses that value

#### Scenario: Preserve focus while updating the URL field

- **GIVEN** the user has focused the LeoKit URL field
- **WHEN** the user types successive characters and the controlled value updates
- **THEN** the field receives all characters in order and retains focus

#### Scenario: Refresh accessible labels when the locale changes

- **WHEN** the locale changes while the URL form is mounted
- **THEN** the URL field's accessible name and the AI switch label reflect the current locale

##### Example: Switch the form from Traditional Chinese to English

- **GIVEN** the form is mounted in `zh-TW` and the switch is labeled `使用 AI 解析`
- **WHEN** the user changes the locale to `en`
- **THEN** the URL field uses the English value of `blogInputUrlLabel` and the switch uses its English AI parsing label


<!-- @trace
source: add-go-agent-photo-parser, 02-launch-ai-parser-in-production
updated: 2026-12-04
code:
  - .devcontainer/devcontainer.json
  - .github/workflows/backend-cd.yml
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-cd.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-backend-component.yml
  - .github/workflows/deploy-pages.yml
  - .github/workflows/web-ci.yml
  - CLAUDE.md
  - README.md
  - apps/backend-go/Dockerfile
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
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
  - apps/backend/README.md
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
  - infra/account-bootstrap.yaml
  - infra/ai-parser.yaml
  - infra/api-gateway.yaml
  - infra/params/naver-account-bootstrap.json
  - infra/params/prod-ai-parser.json
  - infra/params/prod-api-gateway.json
  - infra/params/prod-photo-resources.json
  - infra/params/test-api-gateway.json
  - infra/params/test-photo-resources.json
  - infra/photo-resources.yaml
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
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/account/policy_test.go
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/shared/api_gateway_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/helpers_test.go
-->

---
### Requirement: Fetch progress step semantics

FetchProgress SHALL render its three steps (submitting, processing, completed) as an ordered list with `role="list"`, one list item per step, and SHALL mark the list item of the current phase with `aria-current="step"`. Decorative connector lines between steps SHALL be hidden from assistive technologies with `aria-hidden="true"`.

#### Scenario: Current step is announced

- **WHEN** the fetch phase is `processing`
- **THEN** the second list item has `aria-current="step"` and the other two list items have no `aria-current`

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
### Requirement: Web users can choose AI photo extraction

The blog input form SHALL provide a LeoKit Toggle below the URL input in every deployment, including production, and its presence SHALL NOT depend on any build-time setting. Its Traditional Chinese visible and accessible label SHALL be `使用 AI 解析`, with equivalent provider-neutral labels in the other supported locales. The switch SHALL be operable by keyboard and initially off. At submission the form SHALL capture the current choice. Off SHALL submit to `POST /api/photos` with a JSON body that holds only `blog_url` and no `action` field. On SHALL submit to `POST /api/photos/agent`. In either mode the submission SHALL carry a new UUID in `Idempotency-Key` for each explicit submission, and any retry of that submission, including a retry after a network error or a request timeout, SHALL reuse the same key. In either mode the form SHALL poll the returned `job_id` through `GET /api/jobs/{job_id}` and SHALL use the same `job_id` for packaging. When a request fails with a JSON body that has a string `error` field, the form SHALL display that string instead of the raw response text. An HTTP 500 response whose body carries a job `status` SHALL keep being handled as a job state, and any other HTTP 500 response SHALL be shown as an error without starting or continuing status polling. Because the switch is initially off, a production submission made without turning it on SHALL use the Python extraction route.

#### Scenario: Show the AI switch without a build setting

- **GIVEN** the Web app is built with only `VITE_API_BASE_URL` and `VITE_API_STAGE` set
- **WHEN** the blog input form renders
- **THEN** the form displays the AI switch below the URL input in its off state

#### Scenario: Change the extraction route for the next submission

- **GIVEN** a user has opened the blog input form
- **WHEN** the user submits a valid URL with the default switch state, then enables the switch and submits the URL again
- **THEN** the first request uses the Python extraction route, the second uses the Go extraction route, and each job is polled through `GET /api/jobs/{job_id}` using its own job ID

#### Scenario: Reuse the request key during an HTTP retry

- **GIVEN** a user submits an article using AI and the first request returns HTTP 504
- **WHEN** the Web client retries the request and the user later intentionally submits the same article again
- **THEN** the retry sends the same `Idempotency-Key` and the later submission sends a new key

#### Scenario: Retry a Python submission with its key

- **GIVEN** a user submits an article with the AI switch off
- **WHEN** the first `POST /api/photos` request fails with a network error and the Web client retries
- **THEN** the retry sends the same `Idempotency-Key` as the first request, and a later intentional submission sends a new key

#### Scenario: Use the switch by keyboard

- **GIVEN** the form with the AI switch is displayed in Traditional Chinese
- **WHEN** the user focuses the enabled switch and presses Space
- **THEN** the control is announced as `使用 AI 解析` with a switch role and its checked state changes

#### Scenario: Display the server's error message

- **GIVEN** a user submits an article with the AI switch enabled
- **WHEN** the endpoint responds with a non-retryable error whose JSON body has an `error` string
- **THEN** the form displays that string and does not display the raw JSON text

##### Example: Show a rejected article URL message

- **GIVEN** the AI endpoint responds with HTTP 400 and body `{"error":"請貼上單篇 Naver 部落格文章的網址。"}`
- **WHEN** the form shows the submission error
- **THEN** the displayed message is `請貼上單篇 Naver 部落格文章的網址。`

#### Scenario: Retry an AI submission after a network error

- **GIVEN** a user submits an article using AI
- **WHEN** the first request fails with a network error or times out and the Web client retries
- **THEN** the retry sends the same `Idempotency-Key`

#### Scenario: Show an error for a server crash

- **GIVEN** a user submits an article
- **WHEN** the endpoint responds with HTTP 500 and body `{"message":"Internal Server Error"}`
- **THEN** the form displays a server error and does not poll a job status

#### Scenario: Show the errors of a failed job returned with HTTP 500

- **GIVEN** a submitted job is being polled
- **WHEN** `GET /api/jobs/{job_id}` responds with HTTP 500 and body `{"job_id": "j1", "status": "failed", "result": {"errors": ["照片擷取逾時，請重新提交文章。"]}}`
- **THEN** polling stops and the form displays `照片擷取逾時，請重新提交文章。`

#### Scenario: Use production photo extraction

- **WHEN** a user opens the form in production and submits a valid article URL without turning on the AI switch
- **THEN** the form displays the AI switch in its off state and submits the article to the Python extraction route

##### Example: Production submission uses the Python route

- **GIVEN** the production Web build is open and the AI switch is left off
- **WHEN** the user submits `https://blog.naver.com/user/12345`
- **THEN** the form sends `POST /api/photos` with the body `{"blog_url": "https://blog.naver.com/user/12345"}`, without an `action` field, and a UUID in `Idempotency-Key`, and the AI switch is displayed unchecked

#### Scenario: Use AI extraction in production

- **GIVEN** the production Web build is open
- **WHEN** the user turns on the AI switch and submits a valid article URL
- **THEN** the form sends `POST /api/photos/agent` to the production API with a new `Idempotency-Key` and polls the returned job ID through `GET /api/jobs/{job_id}`

<!-- @trace
source: switch-web-to-resource-routes
updated: 2026-12-16
code:
  - .devcontainer/devcontainer.json
  - .github/workflows/backend-cd.yml
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-cd.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-backend-component.yml
  - .github/workflows/deploy-pages.yml
  - .github/workflows/web-ci.yml
  - CLAUDE.md
  - README.md
  - apps/backend-go/Dockerfile
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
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
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/job_store/base.py
  - apps/backend/src/job_store/job.py
  - apps/backend/src/routes/photos.py
  - apps/web/.env.example
  - apps/web/.npmrc
  - apps/web/CLAUDE.md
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
  - apps/web/src/lib/services/url-validator.ts
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/src/lib/stores/use-download-store.ts
  - apps/web/src/pages/GalleryPage.tsx
  - apps/web/src/vite-env.d.ts
  - apps/web/vite.config.ts
  - infra/README.md
  - infra/account-bootstrap.yaml
  - infra/ai-parser.yaml
  - infra/api-gateway.yaml
  - infra/params/naver-account-bootstrap.json
  - infra/params/prod-ai-parser.json
  - infra/params/prod-api-gateway.json
  - infra/params/prod-photo-resources.json
  - infra/params/test-api-gateway.json
  - infra/params/test-photo-resources.json
  - infra/photo-resources.yaml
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
  - apps/web/src/__tests__/lib/services/url-validator.test.ts
  - apps/web/src/__tests__/pages/GalleryPage.test.tsx
  - apps/web/src/__tests__/pages/HomePage.test.tsx
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/account/policy_test.go
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/shared/api_gateway_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/helpers_test.go
-->
