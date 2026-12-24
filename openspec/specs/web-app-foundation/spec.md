# web-app-foundation Specification

## Purpose

Web 前端基礎建設——Vite + React 19 + React Router v7 專案架構、API client（timeout/retry/雙層 JSON 解析）、M3 色彩主題系統、BlogId 產生、URL 驗證。

## Requirements

### Requirement: Vite project initialization with React 19 and TypeScript

The web app SHALL be a Vite project at `apps/web/` using React 19, TypeScript, and SWC for compilation. The project SHALL include `vite.config.ts`, `tsconfig.json`, `tsconfig.app.json`, and `index.html` as the entry point. Local development SHALL serve the application at `http://localhost:4173`, the only local origin that the test API allows, by running the dev server with `--port 4173 --strictPort`, so that the dev server fails instead of moving to another port when port 4173 is already taken at the address it binds. Because `--strictPort` only detects a conflict at that address, local development SHALL stop any other server that answers `localhost:4173` (such as the local preview container) before starting the dev server.

#### Scenario: Development server starts successfully

- **WHEN** `pnpm dev --port 4173 --strictPort` is run in `apps/web/`
- **THEN** Vite dev server starts and serves the application at `http://localhost:4173`

#### Scenario: Development server refuses a taken port

- **WHEN** `pnpm dev --port 4173 --strictPort` is run in `apps/web/` while another process already listens on port 4173 at the same address that the dev server binds for `localhost`
- **THEN** Vite exits with an error instead of serving the application on a different port

#### Scenario: Production build produces static files

- **WHEN** `pnpm build` is run in `apps/web/`
- **THEN** static files are generated in `apps/web/dist/`


<!-- @trace
source: restrict-prod-cors-to-github-pages
updated: 2026-12-09
code:
  - README.md
  - apps/web/CLAUDE.md
  - infra/README.md
  - infra/platform/VERSION
  - infra/platform/api-gateway.yaml
tests:
  - infra/contract/platform/api_gateway_test.go
-->

---
### Requirement: React Router v7 routing with two routes

The app SHALL use React Router v7 with `createBrowserRouter`. Routes SHALL be organized under two layout components: `PublicLayout` (for the landing, privacy-policy, and not-found pages) and `AppLayout` (for the Web SPA). The router's `basename` SHALL be set to `import.meta.env.BASE_URL` so route paths automatically track the deployment base path.

The routable paths SHALL be:

- `/` — renders `LandingPage` within `PublicLayout`
- `/privacy` — renders `PrivacyPolicyPage` within `PublicLayout`
- `/app` — renders `HomePage` within `AppLayout`
- `/app/gallery/:blogId` — renders `GalleryPage` within `AppLayout`

Unmatched routes SHALL render `NotFoundPage` within `PublicLayout` via a `*` catch-all.

No route SHALL exist under an `/intro/` prefix, and no route SHALL render `IntroRootPage`, `IntroWebPage`, or `IntroMobilePage`; those components are deleted.

Legacy redirect routes SHALL also be defined (see the `web-legacy-redirects` capability for details).

#### Scenario: Navigate to root landing page

- **WHEN** user navigates to `/`
- **THEN** the `LandingPage` component is rendered within `PublicLayout`

#### Scenario: Navigate to privacy policy page

- **WHEN** user navigates to `/privacy`
- **THEN** the `PrivacyPolicyPage` component is rendered within `PublicLayout`

#### Scenario: Navigate to web app home

- **WHEN** user navigates to `/app`
- **THEN** the `HomePage` component is rendered within `AppLayout`

#### Scenario: Navigate to gallery with blogId after in-app fetch

- **WHEN** the user has just fetched photos via `HomePage` (so `GalleryStore` holds the photos array for `blogId="abc123def456"`) and `HomePage` calls `navigate("/app/gallery/abc123def456", { state: { fetchResult, jobId } })`
- **THEN** the `GalleryPage` component is rendered within `AppLayout` with `blogId` param value `abc123def456` and displays the photos from store

#### Scenario: Direct deep-link to gallery without state

- **WHEN** the user opens `/app/gallery/abc123def456` directly (reload, external link, or cold start) with no photos in `GalleryStore`
- **THEN** the `GalleryPage` component mounts, detects the empty state, and immediately calls `navigate("/app")` as a fallback; the user lands on `HomePage` where they can paste a URL to fetch photos. Cold-start deep linking is NOT supported in this spec; see `web-legacy-redirects` for the matching redirect rule

#### Scenario: Navigate to a removed intro path

- **WHEN** user navigates to `/intro/web` or `/intro/mobile`
- **THEN** the route matches a legacy redirect and the browser navigates to `/` via `replace`; `NotFoundPage` is NOT rendered

#### Scenario: Navigate to unknown route

- **WHEN** user navigates to `/something-that-does-not-exist`
- **THEN** the `NotFoundPage` component is rendered within `PublicLayout`

#### Scenario: Router basename tracks Vite base path

- **WHEN** `VITE_BASE_PATH` is set to `/naver-blog-image-downloader/` at build time
- **THEN** `createBrowserRouter` uses `basename: "/naver-blog-image-downloader/"` and all route paths are resolved relative to that base


<!-- @trace
source: remove-mobile-app-flatten-web-routes
updated: 2026-08-31
code:
  - apps/mobile/.claude/settings.json
  - .agents/skills/spectra-drift/SKILL.md
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-40x40@2x.png
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-60x60@2x.png
  - apps/mobile/lib/data/models/dtos/photo_download_response.dart
  - apps/mobile/lib/ui/photo_detail/widgets/photo_detail_view.dart
  - apps/mobile/scripts/screenshot_matrix.json
  - .github/workflows/mobile-cd.yml
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/routes.tsx
  - apps/mobile/ios/Runner/Configurations/Info.plist
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-29x29@2x.png
  - apps/mobile/lib/screenshot/screenshot_scenarios.dart
  - apps/web/src/pages/HomePage.tsx
  - apps/mobile/ios/Podfile
  - apps/mobile/ios/Runner/Features/PhotoViewer/View/ZoomableImageView.swift
  - apps/mobile/l10n.yaml
  - apps/mobile/lib/amplifyconfiguration.dart
  - apps/mobile/ios/Runner/Services/PhotoService.swift
  - apps/mobile/android/app/src/main/res/mipmap-hdpi/ic_launcher.png
  - apps/mobile/lib/ui/core/app_error.dart
  - apps/mobile/.claude/skills/store-assets/frames/.gitkeep
  - apps/mobile/android/gradle.properties
  - apps/mobile/README.md
  - apps/mobile/lib/data/services/photo_service.dart
  - apps/web/src/components/intro/FeatureCard.tsx
  - apps/web/src/components/intro/ScreenshotCarousel.tsx
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-76x76@2x.png
  - apps/mobile/android/app/src/main/res/values-night/styles.xml
  - apps/mobile/lib/data/services/whats_new_data_source.dart
  - apps/mobile/.claude/skills/store-assets/SKILL.md
  - apps/mobile/assets/samples/sample_photo_03.jpg
  - apps/mobile/ios/RunnerTests/PhotoFileInfoTests.swift
  - .agents/skills/spectra-commit/SKILL.md
  - apps/mobile/.claude/skills/spectra-audit/SKILL.md
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-20x20@3x.png
  - apps/mobile/lib/l10n/app_localizations_ko.dart
  - apps/web/src/pages/intro/IntroWebPage.tsx
  - apps/mobile/ios/Runner/Applications/AppDelegate.swift
  - apps/mobile/ios/Runner/Applications/Channels/Features/GalleryChannel.swift
  - apps/mobile/ios/Runner/Features/Base.lproj/LaunchScreen.storyboard
  - apps/mobile/lib/data/services/auth_service.dart
  - apps/mobile/lib/ui/photo_gallery/widgets/photo_gallery_view.dart
  - apps/mobile/lib/app.dart
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/applications/channels/features/GalleryChannel.kt
  - apps/web/public/intro/mobile/setting_view_ios_snapshot.png
  - apps/mobile/.claude/skills/spectra-debug/SKILL.md
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-20x20@2x.png
  - apps/mobile/lib/config/whats_new_icon_resolver.dart
  - apps/mobile/lib/data/services/photo_viewer_service.dart
  - apps/mobile/lib/data/repositories/cache_repository.dart
  - apps/mobile/CLAUDE.md
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/applications/MainActivity.kt
  - apps/mobile/lib/data/services/api_service.dart
  - apps/web/public/intro/mobile/setting_view_android_snapshot.png
  - apps/web/src/pages/GalleryPage.tsx
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/viewmodel/PhotoViewerViewModel.kt
  - apps/mobile/lib/ui/core/naver_url_validator.dart
  - apps/mobile/ios/Runner/Applications/Channels/Features/AppIconChannel.swift
  - apps/mobile/assets/store/google-play-feature-graphic.png
  - apps/mobile/lib/ui/photo_gallery/view_model/photo_gallery_view_model.dart
  - apps/mobile/android/app/src/main/res/mipmap-mdpi/ic_launcher.png
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-1024x1024.png
  - apps/mobile/lib/l10n/app_localizations.dart
  - apps/mobile/android/app/build.gradle.kts
  - apps/mobile/lib/screenshot/app_runtime_mode.dart
  - apps/web/src/components/intro/DownloadBadge.tsx
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/LaunchImage.imageset/LaunchImage.png
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/view/FileInfoContent.kt
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-40x40@3x.png
  - apps/mobile/lib/ui/core/view_model/app_settings_view_model.dart
  - apps/web/src/lib/config/privacy-policy.ts
  - apps/mobile/android/app/src/main/res/drawable/launch_background.xml
  - apps/mobile/ios/Runner.xcodeproj/project.pbxproj
  - apps/mobile/lib/ui/settings/widgets/settings_view.dart
  - apps/mobile/lib/l10n/app_zh_TW.arb
  - apps/mobile/lib/config/app_config.dart
  - apps/mobile/lib/routing/app_router.dart
  - apps/mobile/lib/screenshot/screenshot_config.dart
  - apps/mobile/ios/Runner/GoogleService-Info.plist
  - apps/mobile/scripts/generate_maestro_matrix.dart
  - apps/mobile/ios/Runner/Headers/Runner-Bridging-Header.h
  - .agents/skills/spectra-apply/SKILL.md
  - apps/mobile/ios/Runner.xcodeproj/project.xcworkspace/xcshareddata/IDEWorkspaceChecks.plist
  - apps/web/src/pages/PrivacyPolicyPage.tsx
  - README.md
  - apps/mobile/scripts/run_ios_screenshot_matrix.sh
  - AGENTS.md
  - apps/mobile/ios/Runner/Features/PhotoViewer/View/AsyncButton.swift
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-60x60@3x.png
  - apps/mobile/lib/data/services/crashlytics_service.dart
  - apps/mobile/lib/data/services/local_storage_service.dart
  - apps/mobile/.claude/skills/spectra-ingest/SKILL.md
  - apps/mobile/lib/data/models/dtos/whats_new_request.dart
  - apps/mobile/assets/screenshots/store_listings.json
  - apps/mobile/assets/samples/sample_photo_06.jpg
  - apps/mobile/ios/Runner/Features/PhotoViewer/View/PhotoViewerNavigationBar.swift
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/services/PhotoService.kt
  - apps/mobile/ios/Runner/Features/PhotoViewer/View/PhotoViewerView.swift
  - .agents/skills/spectra-ingest/SKILL.md
  - apps/mobile/.claude/skills/store-assets/.python-version
  - apps/mobile/ios/Runner.xcodeproj/project.xcworkspace/xcshareddata/swiftpm/Package.resolved
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-1024x1024.png
  - apps/mobile/lib/data/models/blog_cache_metadata.dart
  - apps/mobile/lib/screenshot/widgets/screenshot_scaffold.dart
  - apps/mobile/lib/ui/photo_gallery/widgets/photo_card.dart
  - apps/mobile/lib/ui/whats_new/widgets/whats_new_dialog.dart
  - apps/mobile/assets/samples/sample_photo_04.jpg
  - apps/web/public/intro/mobile/photo_gallery_view_ios_snapshot.png
  - apps/web/public/intro/mobile/blog_input_view_ios_snapshot.png
  - apps/mobile/lib/ui/photo_detail/view_model/photo_detail_view_model.dart
  - apps/mobile/.claude/skills/spectra-ask/SKILL.md
  - apps/mobile/lib/data/models/download_batch_result.dart
  - apps/mobile/lib/l10n/app_en.arb
  - .agents/skills/spectra-discuss/SKILL.md
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/Contents.json
  - apps/mobile/lib/screenshot/screenshot_app.dart
  - apps/mobile/lib/utils/constants.dart
  - apps/mobile/android/app/src/main/res/mipmap-xxxhdpi/ic_launcher.png
  - apps/mobile/.maestro/screenshot_matrix.yaml
  - apps/mobile/lib/ui/whats_new/widgets/whats_new_view.dart
  - apps/mobile/.claude/skills/screenshot-workflow/SKILL.md
  - apps/mobile/devtools_options.yaml
  - apps/mobile/scripts/screenshot_common.sh
  - apps/mobile/lib/data/services/log_service.dart
  - apps/web/src/components/layout/PublicLayout.tsx
  - apps/mobile/ios/Runner/Features/PhotoViewer/Model/PhotoFileInfo.swift
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/view/PhotoViewerActivity.kt
  - apps/mobile/scripts/run_android_screenshot_matrix.sh
  - apps/mobile/ios/Runner.xcodeproj/xcshareddata/xcschemes/Runner.xcscheme
  - apps/mobile/pubspec.yaml
  - CLAUDE.md
  - apps/mobile/assets/samples/sample_photo_09.jpg
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/Contents.json
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-60x60@2x.png
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-76x76@2x.png
  - apps/web/CLAUDE.md
  - apps/mobile/lib/data/repositories/photo_repository.dart
  - apps/web/public/intro/mobile/photo_gallery_view_android_snapshot.png
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/applications/channels/features/PhotoViewerChannel.kt
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-83.5x83.5@2x.png
  - apps/web/src/components/layout/AppLayout.tsx
  - apps/mobile/.claude/skills/spectra-propose/SKILL.md
  - apps/mobile/ios/Runner/Features/Base.lproj/Main.storyboard
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-38x38@3x.png
  - apps/mobile/ios/Runner/Features/PhotoViewer/ViewModel/PhotoViewerViewModel.swift
  - apps/mobile/analysis_options.yaml
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/LaunchImage.imageset/LaunchImage@2x.png
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/LaunchImage.imageset/LaunchImage@3x.png
  - apps/mobile/android/app/src/main/AndroidManifest.xml
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-29x29@2x.png
  - apps/mobile/.claude/skills/spectra-apply/SKILL.md
  - apps/mobile/android/app/src/main/res/drawable-v21/launch_background.xml
  - apps/mobile/ios/Flutter/Debug.xcconfig
  - .agents/skills/spectra-propose/SKILL.md
  - apps/web/src/pages/intro/IntroRootPage.tsx
  - apps/web/src/lib/i18n/messages/en.json
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-76x76.png
  - apps/mobile/lib/ui/blog_input/view_model/blog_input_view_model.dart
  - apps/mobile/lib/config/whats_new_registry.dart
  - apps/mobile/ios/Podfile.lock
  - .github/workflows/mobile-ci.yml
  - apps/mobile/assets/samples/sample_photo_02.jpg
  - apps/mobile/ios/Runner.xcodeproj/project.xcworkspace/contents.xcworkspacedata
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-38x38@2x.png
  - apps/mobile/android/app/src/main/res/mipmap-hdpi/ic_launcher_new.png
  - apps/mobile/lib/data/repositories/log_repository.dart
  - apps/mobile/lib/l10n/app_ja.arb
  - apps/mobile/android/app/google-services.json
  - apps/mobile/lib/data/models/dtos/whats_new_response.dart
  - apps/mobile/lib/ui/download/widgets/download_view.dart
  - apps/web/public/intro/mobile/blog_input_view_android_snapshot.png
  - apps/web/public/intro/mobile/photo_detail_view_android_snapshot.png
  - apps/mobile/android/app/src/profile/AndroidManifest.xml
  - apps/mobile/android/build.gradle.kts
  - apps/mobile/lib/data/models/dtos/photo_download_request.dart
  - apps/mobile/android/app/src/main/res/mipmap-xhdpi/ic_launcher_new.png
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-20x20@2x.png
  - apps/web/src/components/intro/IntroNav.tsx
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/Contents.json
  - apps/mobile/lib/screenshot/screenshot_mock_data.dart
  - apps/mobile/lib/data/models/photo_entity.dart
  - apps/mobile/.claude/skills/store-assets/pyproject.toml
  - apps/mobile/assets/icons/icon_default.png
  - apps/mobile/lib/data/services/app_icon_service.dart
  - apps/web/src/pages/intro/IntroMobilePage.tsx
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/LaunchImage.imageset/Contents.json
  - apps/mobile/ios/Runner/Features/PhotoViewer/View/CapsuleBottomBar.swift
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-29x29@3x.png
  - apps/web/src/pages/NotFoundPage.tsx
  - apps/mobile/lib/data/services/file_download_service.dart
  - apps/mobile/ios/Runner/Services/PhotoSaveable.swift
  - apps/web/public/intro/mobile/photo_detail_view_ios_snapshot.png
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/view/CapsuleBottomBar.kt
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - .agents/skills/spectra-archive/SKILL.md
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-40x40.png
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/LaunchImage.imageset/README.md
  - apps/mobile/lib/config/app_settings_keys.dart
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/model/PhotoFileInfo.kt
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-40x40@2x.png
  - apps/mobile/lib/utils/extensions.dart
  - apps/mobile/ios/Runner.xcworkspace/xcshareddata/IDEWorkspaceChecks.plist
  - apps/mobile/ios/Runner/Applications/SceneDelegate.swift
  - apps/mobile/assets/samples/sample_photo_08.jpg
  - apps/mobile/.claude/skills/spectra-discuss/SKILL.md
  - apps/mobile/lib/config/privacy_policy_url.dart
  - apps/mobile/.claude/skills/spectra-archive/SKILL.md
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/view/ZoomableImage.kt
  - apps/web/src/pages/LandingPage.tsx
  - apps/mobile/lib/data/models/whats_new_item.dart
  - apps/mobile/lib/ui/blog_input/widgets/blog_input_view.dart
  - apps/mobile/.claude/skills/store-assets/uv.lock
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-20x20.png
  - apps/mobile/scripts/sync_scenarios.dart
  - apps/web/package.json
  - apps/mobile/lib/l10n/app_localizations_ja.dart
  - apps/mobile/lib/data/models/dtos/job_status_response.dart
  - apps/mobile/.metadata
  - apps/mobile/android/app/src/main/res/mipmap-xxxhdpi/ic_launcher_new.png
  - apps/mobile/assets/icons/icon_new.png
  - apps/mobile/lib/ui/settings/view_model/settings_view_model.dart
  - apps/mobile/pubspec.lock
  - apps/mobile/lib/l10n/app_localizations_zh.dart
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/model/ThemeColors.kt
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/services/PhotoSaveable.kt
  - apps/mobile/.maestro/take_screenshot.yaml
  - apps/mobile/lib/data/repositories/settings_repository.dart
  - apps/mobile/.claude/skills/store-assets/config.json
  - apps/mobile/ios/Flutter/Release.xcconfig
  - apps/mobile/ios/Runner.xcworkspace/xcshareddata/WorkspaceSettings.xcsettings
  - apps/mobile/assets/samples/sample_photo_05.jpg
  - apps/mobile/lib/data/models/fetch_result.dart
  - apps/mobile/android/app/src/main/res/mipmap-xxhdpi/ic_launcher.png
  - apps/mobile/assets/samples/sample_photo_01.jpg
  - apps/mobile/assets/samples/sample_photo_07.jpg
  - apps/mobile/.claude/skills/store-assets/generate.py
  - apps/mobile/ios/Runner/Features/PhotoViewer/View/FileInfoSheet.swift
  - apps/mobile/lib/config/app_icon.dart
  - apps/mobile/android/app/src/debug/AndroidManifest.xml
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-29x29@3x.png
  - apps/mobile/lib/ui/whats_new/view_model/whats_new_view_model.dart
  - apps/mobile/android/app/src/main/res/mipmap-mdpi/ic_launcher_new.png
  - apps/mobile/android/app/src/main/res/mipmap-xxhdpi/ic_launcher_new.png
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-20x20@3x.png
  - apps/mobile/lib/ui/download/view_model/download_view_model.dart
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/applications/channels/features/AppIconChannel.kt
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-29x29.png
  - apps/mobile/lib/config/supported_locale.dart
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/view/PhotoViewerScreen.kt
  - apps/mobile/.claude/skills/store-assets/fonts/.gitkeep
  - apps/mobile/lib/l10n/app_localizations_en.dart
  - apps/mobile/android/app/src/main/res/mipmap-xhdpi/ic_launcher.png
  - apps/mobile/ios/Runner.xcworkspace/xcshareddata/swiftpm/Package.resolved
  - apps/mobile/android/settings.gradle.kts
  - apps/mobile/ios/Flutter/AppFrameworkInfo.plist
  - apps/mobile/ios/RunnerTests/ThemeColorsTests.swift
  - apps/mobile/lib/screenshot/screenshot_scenario_definitions.dart
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-40x40@3x.png
  - apps/mobile/ios/RunnerTests/PhotoViewerViewModelTests.swift
  - apps/mobile/android/app/src/main/res/values/styles.xml
  - apps/mobile/lib/l10n/app_ko.arb
  - apps/mobile/lib/main.dart
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-60x60@3x.png
  - apps/mobile/ios/Runner.xcworkspace/contents.xcworkspacedata
  - apps/web/src/lib/config/public-navigation.ts
  - apps/mobile/ios/Runner/Applications/Channels/Features/PhotoViewerChannel.swift
  - apps/mobile/ios/Runner/Features/PhotoViewer/View/PhotoViewerController.swift
  - apps/mobile/lib/config/bottom_sheet_animation.dart
  - apps/mobile/ios/Runner/Features/PhotoViewer/View/ZoomableScrollView.swift
  - apps/mobile/lib/config/theme.dart
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-83.5x83.5@2x.png
  - apps/mobile/ios/Runner/Features/PhotoViewer/Model/ThemeColors.swift
  - apps/mobile/ios/Runner.xcodeproj/project.xcworkspace/xcshareddata/WorkspaceSettings.xcsettings
  - apps/mobile/lib/l10n/app_zh.arb
  - apps/mobile/android/gradle/wrapper/gradle-wrapper.properties
  - apps/web/src/components/intro/StepCard.tsx
tests:
  - apps/web/src/__tests__/components/layout/PublicLayout.test.tsx
  - apps/mobile/android/app/src/test/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/viewmodel/PhotoViewerViewModelTest.kt
  - apps/mobile/test/widget_test.dart
  - apps/mobile/test/ui/blog_input/blog_input_view_model_test.dart
  - apps/mobile/android/app/src/test/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/model/ThemeColorsTest.kt
  - apps/web/src/__tests__/lib/i18n/intro-parity.test.ts
  - apps/web/src/__tests__/pages/HomePage.test.tsx
  - apps/mobile/test/ui/core/naver_url_validator_test.dart
  - apps/web/src/__tests__/components/intro/DownloadBadge.test.tsx
  - apps/mobile/test/data/services/api_service_test.dart
  - apps/web/src/__tests__/pages/LandingPage.test.tsx
  - apps/mobile/test/ui/photo_detail/photo_detail_view_model_test.dart
  - apps/mobile/test/data/repositories/photo_repository_test.dart
  - apps/web/src/__tests__/components/layout/AppLayout.test.tsx
  - apps/mobile/test/ui/download/download_view_model_test.dart
  - apps/web/src/__tests__/routes.test.tsx
  - apps/mobile/test/config/privacy_policy_url_test.dart
  - apps/mobile/android/app/src/test/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/model/PhotoFileInfoTest.kt
  - apps/mobile/test/data/repositories/cache_repository_test.dart
  - apps/mobile/test/ui/photo_gallery/photo_gallery_view_model_test.dart
-->

---
### Requirement: API client with timeout, retry, and dual-layer JSON parsing

`lib/api/client.ts` 的 API client SHALL 提供 POST 請求與唯讀的 GET 請求。兩者 SHALL 以 `fetch()` 送出，並解開 API Gateway Lambda proxy 的雙層 JSON，也就是 `body` 欄位是 JSON 字串的回應。GET 請求 SHALL NOT 帶請求內容，也 SHALL NOT 帶 client 自己設定的請求標頭，讓瀏覽器不必先送 CORS 預檢。

**時限**：每一次請求 SHALL 以 `AbortController` 設 30 秒時限，從送出請求算到讀完回應內容。讀取成功回應的內容時被這個時限中止，SHALL 視為逾時，並適用和其他逾時相同的重送規則；錯誤回應的內容讀不完（包括超過時限與連線中斷）或不是 JSON 時，SHALL 當成沒有內容，依 HTTP 狀態碼處理。

**重送**：GET 請求，以及帶 `Idempotency-Key` 的 POST 請求，遇到 HTTP 502、503、504、網路錯誤或逾時時 SHALL 自動重送，最多嘗試 3 次，間隔 1 秒與 2 秒，沿用相同的標頭。其他請求遇到 HTTP 502、503 或 504 時 SHALL 只送一次，網路錯誤或逾時之後也 SHALL NOT 重送。

**識別碼**：任務與打包的識別碼放進路徑之前 SHALL 先做百分比編碼。識別碼是空字串、`.` 或 `..` 時，client SHALL 丟出失敗類型是 other 的 `ApiError`，SHALL NOT 送出請求，因為放進路徑之後會指到別的路徑：空字串讓那一段路徑空白，瀏覽器則把 `.` 與 `..`（包括編碼後的 `%2E`）當成同一層或上一層路徑。

**錯誤**：HTTP 500 的回應只有在內容帶有任務或打包的 `status` 時 SHALL 回傳給呼叫端，否則 client SHALL 丟出錯誤。client 丟出的錯誤 SHALL 是 `ApiError`，記下失敗類型（network、timeout、server unavailable、server error 或 other）、因為 HTTP 狀態碼而失敗時的狀態碼，以及伺服器有回的 `error` 字串；網路錯誤與逾時不帶狀態碼。`ApiError` 的訊息 SHALL 只供除錯，SHALL NOT 顯示給使用者。只有 `fetch()` 本身丟出的錯誤 SHALL 歸為連線失敗；讀取或解析成功回應的內容時發生的錯誤，除了上述的內容逾時，SHALL 原樣丟出，SHALL NOT 當成連線失敗而重送。

#### Scenario: Successful API call with dual-layer JSON

- **WHEN** API 回傳 `{ "statusCode": 200, "body": "{\"job_id\": \"abc\"}" }`
- **THEN** client 解析外層 JSON，發現 `body` 欄位是字串，回傳 `{ "job_id": "abc" }`

#### Scenario: Request timeout after 30 seconds

- **WHEN** API 在 30 秒內沒有回應
- **THEN** client 中止請求並丟出逾時錯誤

#### Scenario: 回應內容一直沒傳完時視為逾時

- **GIVEN** 伺服器已送出狀態碼與標頭，內容卻一直沒有傳完
- **WHEN** client 送出表列的請求
- **THEN** 每次滿 30 秒就中止，送出的次數與最後的結果如表列

##### Example: 內容沒傳完時的結果

| 請求 | 狀態碼 | 送出次數 | 結果 |
| --- | --- | --- | --- |
| GET | 200 | 3 | 失敗類型是 timeout 的 `ApiError` |
| 帶 `Idempotency-Key` 的 POST | 202 | 3，每次同一把 key | 失敗類型是 timeout 的 `ApiError` |
| 沒有 `Idempotency-Key` 的 POST | 202 | 1 | 失敗類型是 timeout 的 `ApiError` |
| GET | 503 | 3 | 失敗類型是 server unavailable、狀態碼是 503 的 `ApiError`，沒有伺服器的 `error` 字串 |
| GET | 400 | 1 | 失敗類型是 other、狀態碼是 400 的 `ApiError`，沒有伺服器的 `error` 字串 |

#### Scenario: 識別碼會改變請求路徑時不送出請求

- **WHEN** 以空字串、`.` 或 `..` 當成識別碼，查詢任務狀態或打包狀態
- **THEN** client 丟出失敗類型是 other 的 `ApiError`，沒有送出任何請求

#### Scenario: Send a status query as a simple GET request

- **WHEN** client 對 `/api/jobs/abc` 送出 GET 請求
- **THEN** 請求的方法是 `GET`，沒有內容，也沒有 `Content-Type` 或 `Idempotency-Key` 標頭

#### Scenario: Retry on 503 with exponential backoff

- **GIVEN** GET 請求，或帶 `Idempotency-Key` 的 POST 請求
- **WHEN** API 前兩次回 HTTP 503，第三次回 HTTP 200
- **THEN** client 在 1 秒與 2 秒之後重送，並回傳成功的回應

#### Scenario: Exhaust retries on persistent 502

- **GIVEN** GET 請求，或帶 `Idempotency-Key` 的 POST 請求
- **WHEN** API 3 次都回 HTTP 502
- **THEN** client 在第三次失敗之後丟出錯誤

#### Scenario: Send an unkeyed submission once on 504

- **GIVEN** 沒有帶 `Idempotency-Key` 的 POST 請求
- **WHEN** API 回 HTTP 504、503 或 502
- **THEN** client 只送一次，並丟出失敗類型是 server unavailable、帶收到的 HTTP 狀態碼的 `ApiError`

#### Scenario: Keep polling through a brief network error

- **GIVEN** 網頁正在輪詢任務狀態
- **WHEN** 其中一次查詢發生網路錯誤，而重送成功
- **THEN** 輪詢繼續，沒有顯示錯誤，任務完成時使用它的結果

#### Scenario: Return a failed status carried by HTTP 500 from a GET request

- **WHEN** GET 請求收到 HTTP 500，內容是 `{"package_id": "p1", "status": "failed", "error": "打包失敗"}`
- **THEN** client 把那份內容回傳給呼叫端，沒有丟出錯誤

#### Scenario: Record the failure type of a thrown error

- **WHEN** API 回 HTTP 404，內容不是 JSON
- **THEN** client 丟出失敗類型是 other、HTTP 狀態碼是 404、沒有伺服器 `error` 字串的 `ApiError`

#### Scenario: Keep response processing errors out of the network category

- **GIVEN** GET 請求的回應內容無法處理，並引發 `TypeError`
- **WHEN** client 處理這個回應
- **THEN** client 只送一次請求，並原樣丟出那個錯誤，不是失敗類型為 network 的 `ApiError`


<!-- @trace
source: harden-web-client-edge-cases
updated: 2026-12-24
code:
  - .github/workflows/web-ci.yml
  - README.md
  - apps/backend-go/README.md
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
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
  - apps/web/src/lib/hooks/use-modal-dialog.ts
  - apps/web/src/components/download/DownloadProgress.tsx
  - apps/web/vite.config.ts
  - apps/web/browser-targets.ts
tests:
  - apps/backend-go/observability_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/web/src/__tests__/components/blog-input/BlogInputForm.test.tsx
  - apps/web/src/__tests__/components/download/DownloadProgress.test.tsx
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/lib/services/url-validator.test.ts
  - apps/web/src/__tests__/test-utils/dialog.ts
  - apps/web/src/__tests__/build/browser-support.test.ts
-->

---
### Requirement: Environment variable configuration

The API base URL and stage SHALL be configured via Vite environment variables `VITE_API_BASE_URL` and `VITE_API_STAGE`, accessed via `import.meta.env`. An `.env.example` file SHALL document the required variables.

#### Scenario: API client uses environment variables

- **WHEN** `VITE_API_BASE_URL` is set to `https://example.com` and `VITE_API_STAGE` is set to `prod`
- **THEN** the API client sends requests to `https://example.com/prod/api/photos`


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
### Requirement: M3 color theme with dark mode support

App SHALL 在 `apps/web/src/index.css` 的 `:root` 以 CSS 自訂屬性定義亮色與暗色的色彩 token，沿用 Material 3 的名稱（`--color-primary`、`--color-surface`、`--color-scrim` 等）。每個色彩 token 在原始碼 SHALL 以 `light-dark()` 一次寫出亮色與暗色兩個值。`apps/web/index.html` SHALL 宣告 `<meta name="color-scheme" content="light dark">`。

**跟著 meta 切換**：`:root` 的 `color-scheme` SHALL 預設是 `light dark`。根元素宣告了 `color-scheme` 之後，瀏覽器不再採用 meta 的值，所以 CSS SHALL 以 `:has()` 比對這個 meta 的 `content` 屬性：值是 `dark` 或 `light` 時，把 `:root` 的 `color-scheme` 改成同一個值，讓色彩 token、捲軸與原生表單元件跟著 meta。`<html>` 元素 SHALL NOT 帶 `dark` class。

**色彩以外的樣式**：要分亮暗的非色彩樣式 SHALL 依 `:root` 的 `--color-scheme` 判斷。這個自訂屬性 SHALL 由 CSS 產生：預設是 `light`，`prefers-color-scheme: dark` 時是 `dark`，meta 的 `content` 是 `light` 或 `dark` 時以同一組 `:has()` 規則改成那個值。瀏覽器不支援 style query 時，這類樣式 SHALL 維持亮色的值，內容仍可閱讀。

**支援的瀏覽器**：網站支援的最低版本 SHALL 是 Chrome 111、Edge 111、Safari 16.4（含 iOS 16.4）與 Firefox 128，並 SHALL 明列在建置設定的 `build.target`，不使用 Vite 的預設值。建置出的 CSS SHALL NOT 含有 `light-dark()`，讓支援範圍內不認得它的瀏覽器也能顯示顏色。

#### Scenario: Default follows the OS preference

<!-- 只能在瀏覽器觀察，沒有自動化測試。證據：change harden-web-client-edge-cases 任務 4.1。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** meta 的內容是 `light dark`，而作業系統偏好暗色
- **THEN** 每個 `--color-*` token 都是暗色的值，根元素計算後的 `color-scheme` 以暗色顯示原生元件

#### Scenario: Meta override pins the scheme

<!-- 只能在瀏覽器觀察，沒有自動化測試；範例表的組合也是。證據：change harden-web-client-edge-cases 任務 4.1。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** meta 的內容設成 `light`，而作業系統偏好暗色
- **THEN** 每個 `--color-*` token 都是亮色的值

##### Example: resolved scheme by meta content and OS preference

| meta 的內容 | 作業系統偏好 | 結果 |
| --- | --- | --- |
| `light dark` | 亮色 | 亮色 |
| `light dark` | 暗色 | 暗色 |
| `light` | 暗色 | 亮色 |
| `dark` | 亮色 | 暗色 |

#### Scenario: 瀏覽器不支援 light-dark() 時仍有顏色

- **GIVEN** 支援範圍內、不認得 `light-dark()` 的瀏覽器，例如 Safari 16.4
- **WHEN** 使用者開啟正式建置的頁面
- **THEN** 每個 `--color-*` token 都有值，並依 meta 與系統設定顯示亮色或暗色

#### Scenario: No dark class on the root element

- **WHEN** 使用者在跟隨系統、亮色與暗色主題之間切換
- **THEN** `<html>` 元素的 class 清單始終沒有 `dark`

#### Scenario: Page follows the OS when scripts fail

<!-- 只能在瀏覽器觀察，沒有自動化測試。證據：change harden-web-client-edge-cases 任務 4.1。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** JavaScript 載入失敗，而作業系統偏好暗色
- **THEN** 頁面仍以暗色 token 顯示，因為 meta 保持預設的 `light dark`


<!-- @trace
source: harden-web-client-edge-cases
updated: 2026-12-24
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
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/photos.ts
  - apps/web/src/lib/services/url-validator.ts
  - apps/web/vite.config.ts
  - apps/web/browser-targets.ts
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
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/build/browser-support.test.ts
-->

---
### Requirement: BlogId generation using Web Crypto API

The `blog-id.ts` service SHALL generate a blogId by computing SHA-256 of the blog URL and returning the first 16 hexadecimal characters. This SHALL match the mobile app's `CacheRepository.blogId()` output.

#### Scenario: Generate blogId from URL

- **WHEN** `blogId("https://blog.naver.com/user/12345")` is called
- **THEN** the function returns the first 16 characters of the SHA-256 hex digest of the input string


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
### Requirement: Naver URL validator ported from mobile

The `url-validator.ts` service SHALL return `true` from `isValid(url)` exactly when `url` passes the article URL check of the `photo-jobs` requirement "Photo jobs accept only single Naver blog article URLs", and SHALL return `false` for every other string without throwing. The Web SHALL NOT accept an input that the Go or the Python backend rejects, and SHALL NOT reject an input that both backends accept; the shared cases in `contracts/job/blog_urls.json` SHALL be the record of that agreement. The Web unit tests for `url-validator.ts` SHALL read that file and check `isValid` against every case, and Web CI SHALL run when a file under `contracts/job/` changes. `normalize(url)` SHALL convert mobile URLs to desktop URLs by replacing the first `://m.blog.naver.com/`, written in lower case, with `://blog.naver.com/`, and leave the rest of the URL unchanged; a mobile host written with any upper-case letter is not converted. The backends store their own normalized URL, so `normalize` SHALL NOT be required to produce the backends' normalized URL.

#### Scenario: Valid desktop URL

- **WHEN** `isValid("https://blog.naver.com/user/12345")` is called
- **THEN** the function returns `true`

#### Scenario: Valid mobile URL normalized

- **WHEN** `normalize("https://m.blog.naver.com/user/12345")` is called
- **THEN** the function returns `"https://blog.naver.com/user/12345"`

#### Scenario: Invalid URL rejected

- **WHEN** `isValid("https://example.com/page")` is called
- **THEN** the function returns `false`

#### Scenario: Reject a URL that does not point to a single article

- **WHEN** `isValid` is called with a Naver Blog home page or another non-article URL
- **THEN** the function returns `false`

##### Example: article URL forms

| Input | Expected | Notes |
| ----- | -------- | ----- |
| `https://blog.naver.com/user/12345` | `true` | article path |
| `https://m.blog.naver.com/user/12345/?from=share#photos` | `true` | mobile host, trailing slash, query, and fragment |
| `https://blog.naver.com/PostView.naver?blogId=user&logNo=12345` | `true` | PostView.naver query |
| `https://m.blog.naver.com/PostView.nhn?logNo=12345&blogId=user&Redirect=Log` | `true` | PostView.nhn query in another order with another parameter |
| `https://blog.naver.com/user?Redirect=Log&logNo=12345` | `true` | blog ID path with `logNo` |
| `https://blog.naver.com/user?log%4Eo=12345` | `true` | parameter name is decoded before it is compared |
| `https://blog.naver.com/my_blog-1?logNo=12345` | `true` | blog ID with underscore and hyphen |
| `HTTPS://BLOG.NAVER.COM/user/12345` | `true` | scheme and host in upper case |
| `  https://blog.naver.com/user/12345  ` | `true` | surrounding whitespace |
| `https://blog.naver.com/user` | `false` | blog home page |
| `https://blog.naver.com` | `false` | no path |
| `https://blog.naver.com/user?logNo=1&logNo=2` | `false` | `logNo` repeated |
| `https://blog.naver.com/user?logNo=1&%6CogNo=2` | `false` | an encoded parameter name repeats `logNo` |
| `https://blog.naver.com/user?LOGNO=12345` | `false` | parameter names are case-sensitive |
| `https://blog.naver.com/user?logNo=123+45` | `false` | `+` in the query decodes to a space |
| `https://blog.naver.com/user#?logNo=12345` | `false` | `logNo` appears only in the fragment |
| `https://blog.naver.com/user?x=1#&logNo=12345` | `false` | `logNo` after `#` belongs to the fragment |
| `https://blog.naver.com/PostView.naver?blogId=user` | `false` | `logNo` missing |
| `https://blog.naver.com/PostView.naver/?blogId=user&logNo=12345` | `false` | PostView path with a trailing slash |
| `https://blog.naver.com/user/000` | `false` | `logNo` all zeros |
| `https://blog.naver.com/user/12a` | `false` | `logNo` not digits |
| `https://blog.naver.com/a/b/c` | `false` | three path segments |
| `https://blog.naver.com/user/12345//` | `false` | two trailing slashes |
| `https://blog.naver.com/x/../user/12345` | `false` | `..` segment is not resolved |
| `https://blog.naver.com/_user/12345` | `false` | blog ID starts with `_` |
| `http://blog.naver.com/user/12345` | `false` | not HTTPS |
| `httpſ://blog.naver.com/user/12345` | `false` | non-ASCII letter in the scheme |
| `https:blog.naver.com/user/12345` | `false` | missing `//` |
| `https://blog.naver.com:443/user/12345` | `false` | port |
| `https://name@blog.naver.com/user/12345` | `false` | user information |
| `https://blog.naver.com./user/12345` | `false` | trailing dot in host |
| `https://blog%2Enaver.com/user/12345` | `false` | `%` in host |
| `https://blog．naver.com/user/12345` | `false` | full-width dot in host |
| `https://blog.naver.com/user%2F1/12345` | `false` | encoded `/` in path |
| `https://blog.naver.com/user/12345#%zz` | `false` | malformed percent escape |
| `https://evil.example\@blog.naver.com/user/12345` | `false` | backslash |
| `https://blog.naver.com/user/12345?q=` followed by 2100 `a` characters | `false` | longer than 2048 bytes |

#### Scenario: Check the validator against the shared cases

- **GIVEN** `contracts/job/blog_urls.json`
- **WHEN** the Web unit tests for `url-validator.ts` run
- **THEN** `isValid` returns `true` for every case whose `normalized` is not `null` and `false` for every case whose `normalized` is `null`


<!-- @trace
source: 01-share-job-submission-rules
updated: 2026-12-17
code:
  - .github/workflows/web-ci.yml
  - CLAUDE.md
  - README.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/http.go
  - apps/backend/.env.example
  - apps/backend/.envExample
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/requirements.txt
  - apps/backend/src/app.py
  - apps/backend/src/blog_url.py
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/job_store/__init__.py
  - apps/backend/src/job_store/package.py
  - apps/backend/src/response_builder.py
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
  - contracts/job/blog_urls.json
  - infra/README.md
tests:
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_blog_url.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/web/src/__tests__/components/blog-input/BlogInputForm.test.tsx
  - apps/web/src/__tests__/components/gallery/PhotoCard.test.tsx
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/lib/hooks/use-polling.test.ts
  - apps/web/src/__tests__/lib/services/blog-id.test.ts
  - apps/web/src/__tests__/lib/services/url-validator.test.ts
  - apps/web/src/__tests__/lib/stores/use-gallery-store.test.ts
  - apps/web/src/__tests__/setup.ts
-->

---
### Requirement: Build-time app version injection

The Vite build configuration SHALL define a global constant `__APP_VERSION__` injected at build time from the `version` field of `apps/web/package.json`. A TypeScript declaration SHALL exist so that `__APP_VERSION__` is typed as `string`. The `AppLayout` header SHALL display the version as `v<semver>` next to the app title, using subdued styling (`text-xs`, `color-on-surface-variant`) that is visible on all pages rendered under `AppLayout`.

#### Scenario: Version displayed in AppLayout header

- **WHEN** the user opens any page rendered under `AppLayout` (such as `/app/web` or `/app/web/gallery/:blogId`)
- **THEN** the header displays the current version string in the format `v<semver>` (e.g., `v1.2.0`)

#### Scenario: Version matches package.json

- **WHEN** `apps/web/package.json` has `"version": "1.2.0"`
- **THEN** the header displays `v1.2.0`


<!-- @trace
source: unify-landing-in-apps-web
updated: 2026-04-18
code:
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/pages/HomePage.tsx
  - apps/web/public/intro/mobile/photo_gallery_view_android_snapshot.png
  - apps/web/src/routes.tsx
  - docs/mobile/images/setting_view_ios_snapshot.png
  - apps/web/src/components/intro/ScreenshotCarousel.tsx
  - docs/web/index.html
  - apps/web/public/intro/mobile/photo_detail_view_ios_snapshot.png
  - apps/web/public/intro/mobile/setting_view_ios_snapshot.png
  - docs/mobile/images/photo_gallery_view_android_snapshot.png
  - docs/mobile/images/photo_gallery_view_ios_snapshot.png
  - apps/web/public/intro/mobile/blog_input_view_ios_snapshot.png
  - docs/mobile/index.html
  - apps/web/src/pages/intro/IntroRootPage.tsx
  - apps/web/public/intro/mobile/blog_input_view_android_snapshot.png
  - apps/web/src/components/layout/AppLayout.tsx
  - docs/mobile/css/style.css
  - docs/mobile/js/main.js
  - docs/mobile/images/photo_detail_view_android_snapshot.png
  - .github/workflows/deploy-pages.yml
  - apps/web/src/lib/i18n/messages/en.json
  - apps/web/src/pages/GalleryPage.tsx
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/web/src/lib/stores/use-settings-store.ts
  - apps/web/src/components/intro/DownloadBadge.tsx
  - apps/web/public/intro/mobile/setting_view_android_snapshot.png
  - apps/web/public/intro/mobile/photo_detail_view_android_snapshot.png
  - apps/web/src/pages/intro/IntroMobilePage.tsx
  - apps/web/src/components/intro/FeatureCard.tsx
  - docs/mobile/images/setting_view_android_snapshot.png
  - docs/mobile/images/blog_input_view_android_snapshot.png
  - docs/mobile/images/blog_input_view_ios_snapshot.png
  - apps/web/src/components/layout/ThemeLocaleControls.tsx
  - README.md
  - apps/web/CLAUDE.md
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/web/src/components/layout/PublicLayout.tsx
  - docs/mobile/images/photo_detail_view_ios_snapshot.png
  - apps/web/src/App.tsx
  - apps/web/package.json
  - docs/index.html
  - docs/mobile/mobile-architecture.md
  - apps/web/src/components/intro/IntroFooter.tsx
  - apps/web/src/pages/NotFoundPage.tsx
  - docs/mobile/js/i18n.js
  - apps/web/src/lib/config/ui-controls.ts
  - apps/web/src/components/intro/IntroNav.tsx
  - apps/web/src/components/intro/StepCard.tsx
  - apps/web/src/pages/intro/IntroWebPage.tsx
  - apps/web/public/intro/mobile/photo_gallery_view_ios_snapshot.png
  - apps/web/src/lib/config/public-navigation.ts
tests:
  - apps/web/src/__tests__/components/intro/DownloadBadge.test.tsx
  - apps/web/src/__tests__/pages/HomePage.test.tsx
  - apps/web/src/__tests__/routes.test.tsx
  - apps/web/src/__tests__/lib/i18n/intro-parity.test.ts
  - apps/web/src/__tests__/components/layout/AppLayout.test.tsx
  - apps/web/src/__tests__/components/layout/PublicLayout.test.tsx
-->

---
### Requirement: Two-layer layout separation

The app SHALL define two layout components under `apps/web/src/components/layout/`:

- `PublicLayout` — for the landing, privacy-policy, and not-found pages. Structure SHALL be `<IntroNav /> <main><Outlet /></main> <IntroFooter />`. The layout SHALL consume `useSettingsStore` for theme and locale, and SHALL NOT manage theme state independently. `PublicLayout` SHALL render `<IntroNav />` with no props and SHALL NOT call `useMatches` to look up route-supplied anchor links.
- `AppLayout` — for the Web SPA pages (`/app` and `/app/gallery/:blogId`). The header brand link SHALL point to `/app` instead of `/`.

#### Scenario: PublicLayout renders child route

- **WHEN** a child route such as `/` or `/privacy` is matched
- **THEN** `PublicLayout` renders `<IntroNav />`, the matched child component in `<main>`, and `<IntroFooter />`

#### Scenario: PublicLayout renders no anchor navigation

- **WHEN** any `PublicLayout` page is rendered
- **THEN** the header contains the brand link and the theme/locale controls only, and contains no in-page anchor links whose `href` begins with `#`

#### Scenario: AppLayout header brand links to app root

- **WHEN** the user views any page rendered under `AppLayout` and clicks the brand/title link in the header
- **THEN** the browser navigates to `/app`

#### Scenario: Both layouts share theme and locale state

- **WHEN** the user switches theme from light to dark while viewing a `PublicLayout` page
- **THEN** navigating to an `AppLayout` page shows the same dark theme without re-toggling


<!-- @trace
source: remove-mobile-app-flatten-web-routes
updated: 2026-08-31
code:
  - apps/mobile/.claude/settings.json
  - .agents/skills/spectra-drift/SKILL.md
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-40x40@2x.png
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-60x60@2x.png
  - apps/mobile/lib/data/models/dtos/photo_download_response.dart
  - apps/mobile/lib/ui/photo_detail/widgets/photo_detail_view.dart
  - apps/mobile/scripts/screenshot_matrix.json
  - .github/workflows/mobile-cd.yml
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/routes.tsx
  - apps/mobile/ios/Runner/Configurations/Info.plist
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-29x29@2x.png
  - apps/mobile/lib/screenshot/screenshot_scenarios.dart
  - apps/web/src/pages/HomePage.tsx
  - apps/mobile/ios/Podfile
  - apps/mobile/ios/Runner/Features/PhotoViewer/View/ZoomableImageView.swift
  - apps/mobile/l10n.yaml
  - apps/mobile/lib/amplifyconfiguration.dart
  - apps/mobile/ios/Runner/Services/PhotoService.swift
  - apps/mobile/android/app/src/main/res/mipmap-hdpi/ic_launcher.png
  - apps/mobile/lib/ui/core/app_error.dart
  - apps/mobile/.claude/skills/store-assets/frames/.gitkeep
  - apps/mobile/android/gradle.properties
  - apps/mobile/README.md
  - apps/mobile/lib/data/services/photo_service.dart
  - apps/web/src/components/intro/FeatureCard.tsx
  - apps/web/src/components/intro/ScreenshotCarousel.tsx
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-76x76@2x.png
  - apps/mobile/android/app/src/main/res/values-night/styles.xml
  - apps/mobile/lib/data/services/whats_new_data_source.dart
  - apps/mobile/.claude/skills/store-assets/SKILL.md
  - apps/mobile/assets/samples/sample_photo_03.jpg
  - apps/mobile/ios/RunnerTests/PhotoFileInfoTests.swift
  - .agents/skills/spectra-commit/SKILL.md
  - apps/mobile/.claude/skills/spectra-audit/SKILL.md
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-20x20@3x.png
  - apps/mobile/lib/l10n/app_localizations_ko.dart
  - apps/web/src/pages/intro/IntroWebPage.tsx
  - apps/mobile/ios/Runner/Applications/AppDelegate.swift
  - apps/mobile/ios/Runner/Applications/Channels/Features/GalleryChannel.swift
  - apps/mobile/ios/Runner/Features/Base.lproj/LaunchScreen.storyboard
  - apps/mobile/lib/data/services/auth_service.dart
  - apps/mobile/lib/ui/photo_gallery/widgets/photo_gallery_view.dart
  - apps/mobile/lib/app.dart
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/applications/channels/features/GalleryChannel.kt
  - apps/web/public/intro/mobile/setting_view_ios_snapshot.png
  - apps/mobile/.claude/skills/spectra-debug/SKILL.md
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-20x20@2x.png
  - apps/mobile/lib/config/whats_new_icon_resolver.dart
  - apps/mobile/lib/data/services/photo_viewer_service.dart
  - apps/mobile/lib/data/repositories/cache_repository.dart
  - apps/mobile/CLAUDE.md
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/applications/MainActivity.kt
  - apps/mobile/lib/data/services/api_service.dart
  - apps/web/public/intro/mobile/setting_view_android_snapshot.png
  - apps/web/src/pages/GalleryPage.tsx
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/viewmodel/PhotoViewerViewModel.kt
  - apps/mobile/lib/ui/core/naver_url_validator.dart
  - apps/mobile/ios/Runner/Applications/Channels/Features/AppIconChannel.swift
  - apps/mobile/assets/store/google-play-feature-graphic.png
  - apps/mobile/lib/ui/photo_gallery/view_model/photo_gallery_view_model.dart
  - apps/mobile/android/app/src/main/res/mipmap-mdpi/ic_launcher.png
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-1024x1024.png
  - apps/mobile/lib/l10n/app_localizations.dart
  - apps/mobile/android/app/build.gradle.kts
  - apps/mobile/lib/screenshot/app_runtime_mode.dart
  - apps/web/src/components/intro/DownloadBadge.tsx
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/LaunchImage.imageset/LaunchImage.png
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/view/FileInfoContent.kt
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-40x40@3x.png
  - apps/mobile/lib/ui/core/view_model/app_settings_view_model.dart
  - apps/web/src/lib/config/privacy-policy.ts
  - apps/mobile/android/app/src/main/res/drawable/launch_background.xml
  - apps/mobile/ios/Runner.xcodeproj/project.pbxproj
  - apps/mobile/lib/ui/settings/widgets/settings_view.dart
  - apps/mobile/lib/l10n/app_zh_TW.arb
  - apps/mobile/lib/config/app_config.dart
  - apps/mobile/lib/routing/app_router.dart
  - apps/mobile/lib/screenshot/screenshot_config.dart
  - apps/mobile/ios/Runner/GoogleService-Info.plist
  - apps/mobile/scripts/generate_maestro_matrix.dart
  - apps/mobile/ios/Runner/Headers/Runner-Bridging-Header.h
  - .agents/skills/spectra-apply/SKILL.md
  - apps/mobile/ios/Runner.xcodeproj/project.xcworkspace/xcshareddata/IDEWorkspaceChecks.plist
  - apps/web/src/pages/PrivacyPolicyPage.tsx
  - README.md
  - apps/mobile/scripts/run_ios_screenshot_matrix.sh
  - AGENTS.md
  - apps/mobile/ios/Runner/Features/PhotoViewer/View/AsyncButton.swift
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-60x60@3x.png
  - apps/mobile/lib/data/services/crashlytics_service.dart
  - apps/mobile/lib/data/services/local_storage_service.dart
  - apps/mobile/.claude/skills/spectra-ingest/SKILL.md
  - apps/mobile/lib/data/models/dtos/whats_new_request.dart
  - apps/mobile/assets/screenshots/store_listings.json
  - apps/mobile/assets/samples/sample_photo_06.jpg
  - apps/mobile/ios/Runner/Features/PhotoViewer/View/PhotoViewerNavigationBar.swift
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/services/PhotoService.kt
  - apps/mobile/ios/Runner/Features/PhotoViewer/View/PhotoViewerView.swift
  - .agents/skills/spectra-ingest/SKILL.md
  - apps/mobile/.claude/skills/store-assets/.python-version
  - apps/mobile/ios/Runner.xcodeproj/project.xcworkspace/xcshareddata/swiftpm/Package.resolved
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-1024x1024.png
  - apps/mobile/lib/data/models/blog_cache_metadata.dart
  - apps/mobile/lib/screenshot/widgets/screenshot_scaffold.dart
  - apps/mobile/lib/ui/photo_gallery/widgets/photo_card.dart
  - apps/mobile/lib/ui/whats_new/widgets/whats_new_dialog.dart
  - apps/mobile/assets/samples/sample_photo_04.jpg
  - apps/web/public/intro/mobile/photo_gallery_view_ios_snapshot.png
  - apps/web/public/intro/mobile/blog_input_view_ios_snapshot.png
  - apps/mobile/lib/ui/photo_detail/view_model/photo_detail_view_model.dart
  - apps/mobile/.claude/skills/spectra-ask/SKILL.md
  - apps/mobile/lib/data/models/download_batch_result.dart
  - apps/mobile/lib/l10n/app_en.arb
  - .agents/skills/spectra-discuss/SKILL.md
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/Contents.json
  - apps/mobile/lib/screenshot/screenshot_app.dart
  - apps/mobile/lib/utils/constants.dart
  - apps/mobile/android/app/src/main/res/mipmap-xxxhdpi/ic_launcher.png
  - apps/mobile/.maestro/screenshot_matrix.yaml
  - apps/mobile/lib/ui/whats_new/widgets/whats_new_view.dart
  - apps/mobile/.claude/skills/screenshot-workflow/SKILL.md
  - apps/mobile/devtools_options.yaml
  - apps/mobile/scripts/screenshot_common.sh
  - apps/mobile/lib/data/services/log_service.dart
  - apps/web/src/components/layout/PublicLayout.tsx
  - apps/mobile/ios/Runner/Features/PhotoViewer/Model/PhotoFileInfo.swift
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/view/PhotoViewerActivity.kt
  - apps/mobile/scripts/run_android_screenshot_matrix.sh
  - apps/mobile/ios/Runner.xcodeproj/xcshareddata/xcschemes/Runner.xcscheme
  - apps/mobile/pubspec.yaml
  - CLAUDE.md
  - apps/mobile/assets/samples/sample_photo_09.jpg
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/Contents.json
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-60x60@2x.png
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-76x76@2x.png
  - apps/web/CLAUDE.md
  - apps/mobile/lib/data/repositories/photo_repository.dart
  - apps/web/public/intro/mobile/photo_gallery_view_android_snapshot.png
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/applications/channels/features/PhotoViewerChannel.kt
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-83.5x83.5@2x.png
  - apps/web/src/components/layout/AppLayout.tsx
  - apps/mobile/.claude/skills/spectra-propose/SKILL.md
  - apps/mobile/ios/Runner/Features/Base.lproj/Main.storyboard
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-38x38@3x.png
  - apps/mobile/ios/Runner/Features/PhotoViewer/ViewModel/PhotoViewerViewModel.swift
  - apps/mobile/analysis_options.yaml
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/LaunchImage.imageset/LaunchImage@2x.png
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/LaunchImage.imageset/LaunchImage@3x.png
  - apps/mobile/android/app/src/main/AndroidManifest.xml
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-29x29@2x.png
  - apps/mobile/.claude/skills/spectra-apply/SKILL.md
  - apps/mobile/android/app/src/main/res/drawable-v21/launch_background.xml
  - apps/mobile/ios/Flutter/Debug.xcconfig
  - .agents/skills/spectra-propose/SKILL.md
  - apps/web/src/pages/intro/IntroRootPage.tsx
  - apps/web/src/lib/i18n/messages/en.json
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-76x76.png
  - apps/mobile/lib/ui/blog_input/view_model/blog_input_view_model.dart
  - apps/mobile/lib/config/whats_new_registry.dart
  - apps/mobile/ios/Podfile.lock
  - .github/workflows/mobile-ci.yml
  - apps/mobile/assets/samples/sample_photo_02.jpg
  - apps/mobile/ios/Runner.xcodeproj/project.xcworkspace/contents.xcworkspacedata
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-38x38@2x.png
  - apps/mobile/android/app/src/main/res/mipmap-hdpi/ic_launcher_new.png
  - apps/mobile/lib/data/repositories/log_repository.dart
  - apps/mobile/lib/l10n/app_ja.arb
  - apps/mobile/android/app/google-services.json
  - apps/mobile/lib/data/models/dtos/whats_new_response.dart
  - apps/mobile/lib/ui/download/widgets/download_view.dart
  - apps/web/public/intro/mobile/blog_input_view_android_snapshot.png
  - apps/web/public/intro/mobile/photo_detail_view_android_snapshot.png
  - apps/mobile/android/app/src/profile/AndroidManifest.xml
  - apps/mobile/android/build.gradle.kts
  - apps/mobile/lib/data/models/dtos/photo_download_request.dart
  - apps/mobile/android/app/src/main/res/mipmap-xhdpi/ic_launcher_new.png
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-20x20@2x.png
  - apps/web/src/components/intro/IntroNav.tsx
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/Contents.json
  - apps/mobile/lib/screenshot/screenshot_mock_data.dart
  - apps/mobile/lib/data/models/photo_entity.dart
  - apps/mobile/.claude/skills/store-assets/pyproject.toml
  - apps/mobile/assets/icons/icon_default.png
  - apps/mobile/lib/data/services/app_icon_service.dart
  - apps/web/src/pages/intro/IntroMobilePage.tsx
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/LaunchImage.imageset/Contents.json
  - apps/mobile/ios/Runner/Features/PhotoViewer/View/CapsuleBottomBar.swift
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-29x29@3x.png
  - apps/web/src/pages/NotFoundPage.tsx
  - apps/mobile/lib/data/services/file_download_service.dart
  - apps/mobile/ios/Runner/Services/PhotoSaveable.swift
  - apps/web/public/intro/mobile/photo_detail_view_ios_snapshot.png
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/view/CapsuleBottomBar.kt
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - .agents/skills/spectra-archive/SKILL.md
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-40x40.png
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/LaunchImage.imageset/README.md
  - apps/mobile/lib/config/app_settings_keys.dart
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/model/PhotoFileInfo.kt
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-40x40@2x.png
  - apps/mobile/lib/utils/extensions.dart
  - apps/mobile/ios/Runner.xcworkspace/xcshareddata/IDEWorkspaceChecks.plist
  - apps/mobile/ios/Runner/Applications/SceneDelegate.swift
  - apps/mobile/assets/samples/sample_photo_08.jpg
  - apps/mobile/.claude/skills/spectra-discuss/SKILL.md
  - apps/mobile/lib/config/privacy_policy_url.dart
  - apps/mobile/.claude/skills/spectra-archive/SKILL.md
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/view/ZoomableImage.kt
  - apps/web/src/pages/LandingPage.tsx
  - apps/mobile/lib/data/models/whats_new_item.dart
  - apps/mobile/lib/ui/blog_input/widgets/blog_input_view.dart
  - apps/mobile/.claude/skills/store-assets/uv.lock
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-20x20.png
  - apps/mobile/scripts/sync_scenarios.dart
  - apps/web/package.json
  - apps/mobile/lib/l10n/app_localizations_ja.dart
  - apps/mobile/lib/data/models/dtos/job_status_response.dart
  - apps/mobile/.metadata
  - apps/mobile/android/app/src/main/res/mipmap-xxxhdpi/ic_launcher_new.png
  - apps/mobile/assets/icons/icon_new.png
  - apps/mobile/lib/ui/settings/view_model/settings_view_model.dart
  - apps/mobile/pubspec.lock
  - apps/mobile/lib/l10n/app_localizations_zh.dart
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/model/ThemeColors.kt
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/services/PhotoSaveable.kt
  - apps/mobile/.maestro/take_screenshot.yaml
  - apps/mobile/lib/data/repositories/settings_repository.dart
  - apps/mobile/.claude/skills/store-assets/config.json
  - apps/mobile/ios/Flutter/Release.xcconfig
  - apps/mobile/ios/Runner.xcworkspace/xcshareddata/WorkspaceSettings.xcsettings
  - apps/mobile/assets/samples/sample_photo_05.jpg
  - apps/mobile/lib/data/models/fetch_result.dart
  - apps/mobile/android/app/src/main/res/mipmap-xxhdpi/ic_launcher.png
  - apps/mobile/assets/samples/sample_photo_01.jpg
  - apps/mobile/assets/samples/sample_photo_07.jpg
  - apps/mobile/.claude/skills/store-assets/generate.py
  - apps/mobile/ios/Runner/Features/PhotoViewer/View/FileInfoSheet.swift
  - apps/mobile/lib/config/app_icon.dart
  - apps/mobile/android/app/src/debug/AndroidManifest.xml
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-29x29@3x.png
  - apps/mobile/lib/ui/whats_new/view_model/whats_new_view_model.dart
  - apps/mobile/android/app/src/main/res/mipmap-mdpi/ic_launcher_new.png
  - apps/mobile/android/app/src/main/res/mipmap-xxhdpi/ic_launcher_new.png
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-20x20@3x.png
  - apps/mobile/lib/ui/download/view_model/download_view_model.dart
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/applications/channels/features/AppIconChannel.kt
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-29x29.png
  - apps/mobile/lib/config/supported_locale.dart
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/view/PhotoViewerScreen.kt
  - apps/mobile/.claude/skills/store-assets/fonts/.gitkeep
  - apps/mobile/lib/l10n/app_localizations_en.dart
  - apps/mobile/android/app/src/main/res/mipmap-xhdpi/ic_launcher.png
  - apps/mobile/ios/Runner.xcworkspace/xcshareddata/swiftpm/Package.resolved
  - apps/mobile/android/settings.gradle.kts
  - apps/mobile/ios/Flutter/AppFrameworkInfo.plist
  - apps/mobile/ios/RunnerTests/ThemeColorsTests.swift
  - apps/mobile/lib/screenshot/screenshot_scenario_definitions.dart
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-40x40@3x.png
  - apps/mobile/ios/RunnerTests/PhotoViewerViewModelTests.swift
  - apps/mobile/android/app/src/main/res/values/styles.xml
  - apps/mobile/lib/l10n/app_ko.arb
  - apps/mobile/lib/main.dart
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-60x60@3x.png
  - apps/mobile/ios/Runner.xcworkspace/contents.xcworkspacedata
  - apps/web/src/lib/config/public-navigation.ts
  - apps/mobile/ios/Runner/Applications/Channels/Features/PhotoViewerChannel.swift
  - apps/mobile/ios/Runner/Features/PhotoViewer/View/PhotoViewerController.swift
  - apps/mobile/lib/config/bottom_sheet_animation.dart
  - apps/mobile/ios/Runner/Features/PhotoViewer/View/ZoomableScrollView.swift
  - apps/mobile/lib/config/theme.dart
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-83.5x83.5@2x.png
  - apps/mobile/ios/Runner/Features/PhotoViewer/Model/ThemeColors.swift
  - apps/mobile/ios/Runner.xcodeproj/project.xcworkspace/xcshareddata/WorkspaceSettings.xcsettings
  - apps/mobile/lib/l10n/app_zh.arb
  - apps/mobile/android/gradle/wrapper/gradle-wrapper.properties
  - apps/web/src/components/intro/StepCard.tsx
tests:
  - apps/web/src/__tests__/components/layout/PublicLayout.test.tsx
  - apps/mobile/android/app/src/test/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/viewmodel/PhotoViewerViewModelTest.kt
  - apps/mobile/test/widget_test.dart
  - apps/mobile/test/ui/blog_input/blog_input_view_model_test.dart
  - apps/mobile/android/app/src/test/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/model/ThemeColorsTest.kt
  - apps/web/src/__tests__/lib/i18n/intro-parity.test.ts
  - apps/web/src/__tests__/pages/HomePage.test.tsx
  - apps/mobile/test/ui/core/naver_url_validator_test.dart
  - apps/web/src/__tests__/components/intro/DownloadBadge.test.tsx
  - apps/mobile/test/data/services/api_service_test.dart
  - apps/web/src/__tests__/pages/LandingPage.test.tsx
  - apps/mobile/test/ui/photo_detail/photo_detail_view_model_test.dart
  - apps/mobile/test/data/repositories/photo_repository_test.dart
  - apps/web/src/__tests__/components/layout/AppLayout.test.tsx
  - apps/mobile/test/ui/download/download_view_model_test.dart
  - apps/web/src/__tests__/routes.test.tsx
  - apps/mobile/test/config/privacy_policy_url_test.dart
  - apps/mobile/android/app/src/test/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/model/PhotoFileInfoTest.kt
  - apps/mobile/test/data/repositories/cache_repository_test.dart
  - apps/mobile/test/ui/photo_gallery/photo_gallery_view_model_test.dart
-->

---
### Requirement: NotFoundPage as a first-class page

`NotFoundPage` SHALL be rendered under `PublicLayout` and SHALL include:

- A hero area with a large `404` numeral using `var(--font-display)`
- A lucide icon (such as `MapPinOff` or `SearchX`) paired with the numeral
- A main heading and subheading sourced from i18n keys `notFound.title` and `notFound.desc`
- Two calls-to-action as links:
  - Primary "Go home" → `/` (label from `notFound.ctaHome`)
  - Secondary "Go to Web app" → `/app` (label from `notFound.ctaWebApp`)
- Responsive layout: CTAs stacked on narrow viewports, horizontal on desktop

The page SHALL be visually consistent with `LandingPage` and SHALL NOT appear as a minimal placeholder. The page SHALL NOT render a CTA pointing at a mobile intro page, and the i18n key `notFound.ctaMobileIntro` SHALL NOT exist in any locale file.

#### Scenario: NotFoundPage renders under PublicLayout

- **WHEN** user navigates to an unknown path such as `/nonexistent`
- **THEN** `NotFoundPage` is rendered within `PublicLayout` with the hero 404, icon, heading, subheading, and exactly two CTA links

#### Scenario: NotFoundPage "Go home" CTA navigates to root

- **WHEN** user clicks the primary CTA labeled from `notFound.ctaHome` on `NotFoundPage`
- **THEN** the browser navigates to `/`

#### Scenario: NotFoundPage "Go to Web app" CTA navigates to SPA

- **WHEN** user clicks the secondary CTA labeled from `notFound.ctaWebApp` on `NotFoundPage`
- **THEN** the browser navigates to `/app`

#### Scenario: NotFoundPage has no mobile intro CTA

- **WHEN** `NotFoundPage` is rendered under any locale
- **THEN** no CTA navigating to `/intro/mobile` is present and no text resolved from `notFound.ctaMobileIntro` appears


<!-- @trace
source: remove-mobile-app-flatten-web-routes
updated: 2026-08-31
code:
  - apps/mobile/.claude/settings.json
  - .agents/skills/spectra-drift/SKILL.md
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-40x40@2x.png
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-60x60@2x.png
  - apps/mobile/lib/data/models/dtos/photo_download_response.dart
  - apps/mobile/lib/ui/photo_detail/widgets/photo_detail_view.dart
  - apps/mobile/scripts/screenshot_matrix.json
  - .github/workflows/mobile-cd.yml
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/routes.tsx
  - apps/mobile/ios/Runner/Configurations/Info.plist
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-29x29@2x.png
  - apps/mobile/lib/screenshot/screenshot_scenarios.dart
  - apps/web/src/pages/HomePage.tsx
  - apps/mobile/ios/Podfile
  - apps/mobile/ios/Runner/Features/PhotoViewer/View/ZoomableImageView.swift
  - apps/mobile/l10n.yaml
  - apps/mobile/lib/amplifyconfiguration.dart
  - apps/mobile/ios/Runner/Services/PhotoService.swift
  - apps/mobile/android/app/src/main/res/mipmap-hdpi/ic_launcher.png
  - apps/mobile/lib/ui/core/app_error.dart
  - apps/mobile/.claude/skills/store-assets/frames/.gitkeep
  - apps/mobile/android/gradle.properties
  - apps/mobile/README.md
  - apps/mobile/lib/data/services/photo_service.dart
  - apps/web/src/components/intro/FeatureCard.tsx
  - apps/web/src/components/intro/ScreenshotCarousel.tsx
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-76x76@2x.png
  - apps/mobile/android/app/src/main/res/values-night/styles.xml
  - apps/mobile/lib/data/services/whats_new_data_source.dart
  - apps/mobile/.claude/skills/store-assets/SKILL.md
  - apps/mobile/assets/samples/sample_photo_03.jpg
  - apps/mobile/ios/RunnerTests/PhotoFileInfoTests.swift
  - .agents/skills/spectra-commit/SKILL.md
  - apps/mobile/.claude/skills/spectra-audit/SKILL.md
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-20x20@3x.png
  - apps/mobile/lib/l10n/app_localizations_ko.dart
  - apps/web/src/pages/intro/IntroWebPage.tsx
  - apps/mobile/ios/Runner/Applications/AppDelegate.swift
  - apps/mobile/ios/Runner/Applications/Channels/Features/GalleryChannel.swift
  - apps/mobile/ios/Runner/Features/Base.lproj/LaunchScreen.storyboard
  - apps/mobile/lib/data/services/auth_service.dart
  - apps/mobile/lib/ui/photo_gallery/widgets/photo_gallery_view.dart
  - apps/mobile/lib/app.dart
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/applications/channels/features/GalleryChannel.kt
  - apps/web/public/intro/mobile/setting_view_ios_snapshot.png
  - apps/mobile/.claude/skills/spectra-debug/SKILL.md
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-20x20@2x.png
  - apps/mobile/lib/config/whats_new_icon_resolver.dart
  - apps/mobile/lib/data/services/photo_viewer_service.dart
  - apps/mobile/lib/data/repositories/cache_repository.dart
  - apps/mobile/CLAUDE.md
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/applications/MainActivity.kt
  - apps/mobile/lib/data/services/api_service.dart
  - apps/web/public/intro/mobile/setting_view_android_snapshot.png
  - apps/web/src/pages/GalleryPage.tsx
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/viewmodel/PhotoViewerViewModel.kt
  - apps/mobile/lib/ui/core/naver_url_validator.dart
  - apps/mobile/ios/Runner/Applications/Channels/Features/AppIconChannel.swift
  - apps/mobile/assets/store/google-play-feature-graphic.png
  - apps/mobile/lib/ui/photo_gallery/view_model/photo_gallery_view_model.dart
  - apps/mobile/android/app/src/main/res/mipmap-mdpi/ic_launcher.png
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-1024x1024.png
  - apps/mobile/lib/l10n/app_localizations.dart
  - apps/mobile/android/app/build.gradle.kts
  - apps/mobile/lib/screenshot/app_runtime_mode.dart
  - apps/web/src/components/intro/DownloadBadge.tsx
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/LaunchImage.imageset/LaunchImage.png
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/view/FileInfoContent.kt
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-40x40@3x.png
  - apps/mobile/lib/ui/core/view_model/app_settings_view_model.dart
  - apps/web/src/lib/config/privacy-policy.ts
  - apps/mobile/android/app/src/main/res/drawable/launch_background.xml
  - apps/mobile/ios/Runner.xcodeproj/project.pbxproj
  - apps/mobile/lib/ui/settings/widgets/settings_view.dart
  - apps/mobile/lib/l10n/app_zh_TW.arb
  - apps/mobile/lib/config/app_config.dart
  - apps/mobile/lib/routing/app_router.dart
  - apps/mobile/lib/screenshot/screenshot_config.dart
  - apps/mobile/ios/Runner/GoogleService-Info.plist
  - apps/mobile/scripts/generate_maestro_matrix.dart
  - apps/mobile/ios/Runner/Headers/Runner-Bridging-Header.h
  - .agents/skills/spectra-apply/SKILL.md
  - apps/mobile/ios/Runner.xcodeproj/project.xcworkspace/xcshareddata/IDEWorkspaceChecks.plist
  - apps/web/src/pages/PrivacyPolicyPage.tsx
  - README.md
  - apps/mobile/scripts/run_ios_screenshot_matrix.sh
  - AGENTS.md
  - apps/mobile/ios/Runner/Features/PhotoViewer/View/AsyncButton.swift
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-60x60@3x.png
  - apps/mobile/lib/data/services/crashlytics_service.dart
  - apps/mobile/lib/data/services/local_storage_service.dart
  - apps/mobile/.claude/skills/spectra-ingest/SKILL.md
  - apps/mobile/lib/data/models/dtos/whats_new_request.dart
  - apps/mobile/assets/screenshots/store_listings.json
  - apps/mobile/assets/samples/sample_photo_06.jpg
  - apps/mobile/ios/Runner/Features/PhotoViewer/View/PhotoViewerNavigationBar.swift
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/services/PhotoService.kt
  - apps/mobile/ios/Runner/Features/PhotoViewer/View/PhotoViewerView.swift
  - .agents/skills/spectra-ingest/SKILL.md
  - apps/mobile/.claude/skills/store-assets/.python-version
  - apps/mobile/ios/Runner.xcodeproj/project.xcworkspace/xcshareddata/swiftpm/Package.resolved
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-1024x1024.png
  - apps/mobile/lib/data/models/blog_cache_metadata.dart
  - apps/mobile/lib/screenshot/widgets/screenshot_scaffold.dart
  - apps/mobile/lib/ui/photo_gallery/widgets/photo_card.dart
  - apps/mobile/lib/ui/whats_new/widgets/whats_new_dialog.dart
  - apps/mobile/assets/samples/sample_photo_04.jpg
  - apps/web/public/intro/mobile/photo_gallery_view_ios_snapshot.png
  - apps/web/public/intro/mobile/blog_input_view_ios_snapshot.png
  - apps/mobile/lib/ui/photo_detail/view_model/photo_detail_view_model.dart
  - apps/mobile/.claude/skills/spectra-ask/SKILL.md
  - apps/mobile/lib/data/models/download_batch_result.dart
  - apps/mobile/lib/l10n/app_en.arb
  - .agents/skills/spectra-discuss/SKILL.md
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/Contents.json
  - apps/mobile/lib/screenshot/screenshot_app.dart
  - apps/mobile/lib/utils/constants.dart
  - apps/mobile/android/app/src/main/res/mipmap-xxxhdpi/ic_launcher.png
  - apps/mobile/.maestro/screenshot_matrix.yaml
  - apps/mobile/lib/ui/whats_new/widgets/whats_new_view.dart
  - apps/mobile/.claude/skills/screenshot-workflow/SKILL.md
  - apps/mobile/devtools_options.yaml
  - apps/mobile/scripts/screenshot_common.sh
  - apps/mobile/lib/data/services/log_service.dart
  - apps/web/src/components/layout/PublicLayout.tsx
  - apps/mobile/ios/Runner/Features/PhotoViewer/Model/PhotoFileInfo.swift
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/view/PhotoViewerActivity.kt
  - apps/mobile/scripts/run_android_screenshot_matrix.sh
  - apps/mobile/ios/Runner.xcodeproj/xcshareddata/xcschemes/Runner.xcscheme
  - apps/mobile/pubspec.yaml
  - CLAUDE.md
  - apps/mobile/assets/samples/sample_photo_09.jpg
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/Contents.json
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-60x60@2x.png
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-76x76@2x.png
  - apps/web/CLAUDE.md
  - apps/mobile/lib/data/repositories/photo_repository.dart
  - apps/web/public/intro/mobile/photo_gallery_view_android_snapshot.png
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/applications/channels/features/PhotoViewerChannel.kt
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-83.5x83.5@2x.png
  - apps/web/src/components/layout/AppLayout.tsx
  - apps/mobile/.claude/skills/spectra-propose/SKILL.md
  - apps/mobile/ios/Runner/Features/Base.lproj/Main.storyboard
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-38x38@3x.png
  - apps/mobile/ios/Runner/Features/PhotoViewer/ViewModel/PhotoViewerViewModel.swift
  - apps/mobile/analysis_options.yaml
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/LaunchImage.imageset/LaunchImage@2x.png
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/LaunchImage.imageset/LaunchImage@3x.png
  - apps/mobile/android/app/src/main/AndroidManifest.xml
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-29x29@2x.png
  - apps/mobile/.claude/skills/spectra-apply/SKILL.md
  - apps/mobile/android/app/src/main/res/drawable-v21/launch_background.xml
  - apps/mobile/ios/Flutter/Debug.xcconfig
  - .agents/skills/spectra-propose/SKILL.md
  - apps/web/src/pages/intro/IntroRootPage.tsx
  - apps/web/src/lib/i18n/messages/en.json
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-76x76.png
  - apps/mobile/lib/ui/blog_input/view_model/blog_input_view_model.dart
  - apps/mobile/lib/config/whats_new_registry.dart
  - apps/mobile/ios/Podfile.lock
  - .github/workflows/mobile-ci.yml
  - apps/mobile/assets/samples/sample_photo_02.jpg
  - apps/mobile/ios/Runner.xcodeproj/project.xcworkspace/contents.xcworkspacedata
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-38x38@2x.png
  - apps/mobile/android/app/src/main/res/mipmap-hdpi/ic_launcher_new.png
  - apps/mobile/lib/data/repositories/log_repository.dart
  - apps/mobile/lib/l10n/app_ja.arb
  - apps/mobile/android/app/google-services.json
  - apps/mobile/lib/data/models/dtos/whats_new_response.dart
  - apps/mobile/lib/ui/download/widgets/download_view.dart
  - apps/web/public/intro/mobile/blog_input_view_android_snapshot.png
  - apps/web/public/intro/mobile/photo_detail_view_android_snapshot.png
  - apps/mobile/android/app/src/profile/AndroidManifest.xml
  - apps/mobile/android/build.gradle.kts
  - apps/mobile/lib/data/models/dtos/photo_download_request.dart
  - apps/mobile/android/app/src/main/res/mipmap-xhdpi/ic_launcher_new.png
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-20x20@2x.png
  - apps/web/src/components/intro/IntroNav.tsx
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/Contents.json
  - apps/mobile/lib/screenshot/screenshot_mock_data.dart
  - apps/mobile/lib/data/models/photo_entity.dart
  - apps/mobile/.claude/skills/store-assets/pyproject.toml
  - apps/mobile/assets/icons/icon_default.png
  - apps/mobile/lib/data/services/app_icon_service.dart
  - apps/web/src/pages/intro/IntroMobilePage.tsx
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/LaunchImage.imageset/Contents.json
  - apps/mobile/ios/Runner/Features/PhotoViewer/View/CapsuleBottomBar.swift
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-29x29@3x.png
  - apps/web/src/pages/NotFoundPage.tsx
  - apps/mobile/lib/data/services/file_download_service.dart
  - apps/mobile/ios/Runner/Services/PhotoSaveable.swift
  - apps/web/public/intro/mobile/photo_detail_view_ios_snapshot.png
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/view/CapsuleBottomBar.kt
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - .agents/skills/spectra-archive/SKILL.md
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-40x40.png
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/LaunchImage.imageset/README.md
  - apps/mobile/lib/config/app_settings_keys.dart
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/model/PhotoFileInfo.kt
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-40x40@2x.png
  - apps/mobile/lib/utils/extensions.dart
  - apps/mobile/ios/Runner.xcworkspace/xcshareddata/IDEWorkspaceChecks.plist
  - apps/mobile/ios/Runner/Applications/SceneDelegate.swift
  - apps/mobile/assets/samples/sample_photo_08.jpg
  - apps/mobile/.claude/skills/spectra-discuss/SKILL.md
  - apps/mobile/lib/config/privacy_policy_url.dart
  - apps/mobile/.claude/skills/spectra-archive/SKILL.md
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/view/ZoomableImage.kt
  - apps/web/src/pages/LandingPage.tsx
  - apps/mobile/lib/data/models/whats_new_item.dart
  - apps/mobile/lib/ui/blog_input/widgets/blog_input_view.dart
  - apps/mobile/.claude/skills/store-assets/uv.lock
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-20x20.png
  - apps/mobile/scripts/sync_scenarios.dart
  - apps/web/package.json
  - apps/mobile/lib/l10n/app_localizations_ja.dart
  - apps/mobile/lib/data/models/dtos/job_status_response.dart
  - apps/mobile/.metadata
  - apps/mobile/android/app/src/main/res/mipmap-xxxhdpi/ic_launcher_new.png
  - apps/mobile/assets/icons/icon_new.png
  - apps/mobile/lib/ui/settings/view_model/settings_view_model.dart
  - apps/mobile/pubspec.lock
  - apps/mobile/lib/l10n/app_localizations_zh.dart
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/model/ThemeColors.kt
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/services/PhotoSaveable.kt
  - apps/mobile/.maestro/take_screenshot.yaml
  - apps/mobile/lib/data/repositories/settings_repository.dart
  - apps/mobile/.claude/skills/store-assets/config.json
  - apps/mobile/ios/Flutter/Release.xcconfig
  - apps/mobile/ios/Runner.xcworkspace/xcshareddata/WorkspaceSettings.xcsettings
  - apps/mobile/assets/samples/sample_photo_05.jpg
  - apps/mobile/lib/data/models/fetch_result.dart
  - apps/mobile/android/app/src/main/res/mipmap-xxhdpi/ic_launcher.png
  - apps/mobile/assets/samples/sample_photo_01.jpg
  - apps/mobile/assets/samples/sample_photo_07.jpg
  - apps/mobile/.claude/skills/store-assets/generate.py
  - apps/mobile/ios/Runner/Features/PhotoViewer/View/FileInfoSheet.swift
  - apps/mobile/lib/config/app_icon.dart
  - apps/mobile/android/app/src/debug/AndroidManifest.xml
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-29x29@3x.png
  - apps/mobile/lib/ui/whats_new/view_model/whats_new_view_model.dart
  - apps/mobile/android/app/src/main/res/mipmap-mdpi/ic_launcher_new.png
  - apps/mobile/android/app/src/main/res/mipmap-xxhdpi/ic_launcher_new.png
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-20x20@3x.png
  - apps/mobile/lib/ui/download/view_model/download_view_model.dart
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/applications/channels/features/AppIconChannel.kt
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-29x29.png
  - apps/mobile/lib/config/supported_locale.dart
  - apps/mobile/android/app/src/main/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/view/PhotoViewerScreen.kt
  - apps/mobile/.claude/skills/store-assets/fonts/.gitkeep
  - apps/mobile/lib/l10n/app_localizations_en.dart
  - apps/mobile/android/app/src/main/res/mipmap-xhdpi/ic_launcher.png
  - apps/mobile/ios/Runner.xcworkspace/xcshareddata/swiftpm/Package.resolved
  - apps/mobile/android/settings.gradle.kts
  - apps/mobile/ios/Flutter/AppFrameworkInfo.plist
  - apps/mobile/ios/RunnerTests/ThemeColorsTests.swift
  - apps/mobile/lib/screenshot/screenshot_scenario_definitions.dart
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/NewAppIcon.appiconset/ic_appicon_new-40x40@3x.png
  - apps/mobile/ios/RunnerTests/PhotoViewerViewModelTests.swift
  - apps/mobile/android/app/src/main/res/values/styles.xml
  - apps/mobile/lib/l10n/app_ko.arb
  - apps/mobile/lib/main.dart
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-60x60@3x.png
  - apps/mobile/ios/Runner.xcworkspace/contents.xcworkspacedata
  - apps/web/src/lib/config/public-navigation.ts
  - apps/mobile/ios/Runner/Applications/Channels/Features/PhotoViewerChannel.swift
  - apps/mobile/ios/Runner/Features/PhotoViewer/View/PhotoViewerController.swift
  - apps/mobile/lib/config/bottom_sheet_animation.dart
  - apps/mobile/ios/Runner/Features/PhotoViewer/View/ZoomableScrollView.swift
  - apps/mobile/lib/config/theme.dart
  - apps/mobile/ios/Runner/Resources/Assets.xcassets/AppIcon.appiconset/ic_appicon-83.5x83.5@2x.png
  - apps/mobile/ios/Runner/Features/PhotoViewer/Model/ThemeColors.swift
  - apps/mobile/ios/Runner.xcodeproj/project.xcworkspace/xcshareddata/WorkspaceSettings.xcsettings
  - apps/mobile/lib/l10n/app_zh.arb
  - apps/mobile/android/gradle/wrapper/gradle-wrapper.properties
  - apps/web/src/components/intro/StepCard.tsx
tests:
  - apps/web/src/__tests__/components/layout/PublicLayout.test.tsx
  - apps/mobile/android/app/src/test/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/viewmodel/PhotoViewerViewModelTest.kt
  - apps/mobile/test/widget_test.dart
  - apps/mobile/test/ui/blog_input/blog_input_view_model_test.dart
  - apps/mobile/android/app/src/test/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/model/ThemeColorsTest.kt
  - apps/web/src/__tests__/lib/i18n/intro-parity.test.ts
  - apps/web/src/__tests__/pages/HomePage.test.tsx
  - apps/mobile/test/ui/core/naver_url_validator_test.dart
  - apps/web/src/__tests__/components/intro/DownloadBadge.test.tsx
  - apps/mobile/test/data/services/api_service_test.dart
  - apps/web/src/__tests__/pages/LandingPage.test.tsx
  - apps/mobile/test/ui/photo_detail/photo_detail_view_model_test.dart
  - apps/mobile/test/data/repositories/photo_repository_test.dart
  - apps/web/src/__tests__/components/layout/AppLayout.test.tsx
  - apps/mobile/test/ui/download/download_view_model_test.dart
  - apps/web/src/__tests__/routes.test.tsx
  - apps/mobile/test/config/privacy_policy_url_test.dart
  - apps/mobile/android/app/src/test/kotlin/com/leoho/naverBlogImageDownloader/android/features/photoviewer/model/PhotoFileInfoTest.kt
  - apps/mobile/test/data/repositories/cache_repository_test.dart
  - apps/mobile/test/ui/photo_gallery/photo_gallery_view_model_test.dart
-->

---
### Requirement: Vite base path for GitHub Pages root deployment

The production build SHALL set `VITE_BASE_PATH=/naver-blog-image-downloader/` (no `web/app/` suffix). The Vite `base` option in `vite.config.ts` SHALL read from `process.env.VITE_BASE_PATH` and default to `/` for local development.

#### Scenario: Production build uses root base path

- **WHEN** `pnpm build` is run with `VITE_BASE_PATH=/naver-blog-image-downloader/`
- **THEN** the resulting `dist/index.html` references assets under `/naver-blog-image-downloader/assets/` and the router basename is `/naver-blog-image-downloader/`

#### Scenario: Local dev build uses root base path

- **WHEN** `pnpm dev` is run without `VITE_BASE_PATH` set
- **THEN** the dev server serves the app at `/` and the router basename is `/`

<!-- @trace
source: unify-landing-in-apps-web
updated: 2026-04-18
code:
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/pages/HomePage.tsx
  - apps/web/public/intro/mobile/photo_gallery_view_android_snapshot.png
  - apps/web/src/routes.tsx
  - docs/mobile/images/setting_view_ios_snapshot.png
  - apps/web/src/components/intro/ScreenshotCarousel.tsx
  - docs/web/index.html
  - apps/web/public/intro/mobile/photo_detail_view_ios_snapshot.png
  - apps/web/public/intro/mobile/setting_view_ios_snapshot.png
  - docs/mobile/images/photo_gallery_view_android_snapshot.png
  - docs/mobile/images/photo_gallery_view_ios_snapshot.png
  - apps/web/public/intro/mobile/blog_input_view_ios_snapshot.png
  - docs/mobile/index.html
  - apps/web/src/pages/intro/IntroRootPage.tsx
  - apps/web/public/intro/mobile/blog_input_view_android_snapshot.png
  - apps/web/src/components/layout/AppLayout.tsx
  - docs/mobile/css/style.css
  - docs/mobile/js/main.js
  - docs/mobile/images/photo_detail_view_android_snapshot.png
  - .github/workflows/deploy-pages.yml
  - apps/web/src/lib/i18n/messages/en.json
  - apps/web/src/pages/GalleryPage.tsx
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/web/src/lib/stores/use-settings-store.ts
  - apps/web/src/components/intro/DownloadBadge.tsx
  - apps/web/public/intro/mobile/setting_view_android_snapshot.png
  - apps/web/public/intro/mobile/photo_detail_view_android_snapshot.png
  - apps/web/src/pages/intro/IntroMobilePage.tsx
  - apps/web/src/components/intro/FeatureCard.tsx
  - docs/mobile/images/setting_view_android_snapshot.png
  - docs/mobile/images/blog_input_view_android_snapshot.png
  - docs/mobile/images/blog_input_view_ios_snapshot.png
  - apps/web/src/components/layout/ThemeLocaleControls.tsx
  - README.md
  - apps/web/CLAUDE.md
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/web/src/components/layout/PublicLayout.tsx
  - docs/mobile/images/photo_detail_view_ios_snapshot.png
  - apps/web/src/App.tsx
  - apps/web/package.json
  - docs/index.html
  - docs/mobile/mobile-architecture.md
  - apps/web/src/components/intro/IntroFooter.tsx
  - apps/web/src/pages/NotFoundPage.tsx
  - docs/mobile/js/i18n.js
  - apps/web/src/lib/config/ui-controls.ts
  - apps/web/src/components/intro/IntroNav.tsx
  - apps/web/src/components/intro/StepCard.tsx
  - apps/web/src/pages/intro/IntroWebPage.tsx
  - apps/web/public/intro/mobile/photo_gallery_view_ios_snapshot.png
  - apps/web/src/lib/config/public-navigation.ts
tests:
  - apps/web/src/__tests__/components/intro/DownloadBadge.test.tsx
  - apps/web/src/__tests__/pages/HomePage.test.tsx
  - apps/web/src/__tests__/routes.test.tsx
  - apps/web/src/__tests__/lib/i18n/intro-parity.test.ts
  - apps/web/src/__tests__/components/layout/AppLayout.test.tsx
  - apps/web/src/__tests__/components/layout/PublicLayout.test.tsx
-->

---
### Requirement: Home-screen and PWA icons in the HTML shell

The web app `index.html` SHALL declare an iOS `apple-touch-icon` (PNG) and a web app manifest in the `<head>`, in addition to the existing SVG favicon, so that "Add to Home Screen" on iOS and Android displays the branded app icon rather than a page screenshot or a generic placeholder.

The following PNG assets SHALL exist in `apps/web/public/` and SHALL each use an opaque, edge-to-edge background with no transparent corners (iOS applies its own rounded-corner mask, and transparent pixels render as black):

- `apple-touch-icon.png` — 180×180, referenced by `<link rel="apple-touch-icon">`
- `icon-192.png` — 192×192, referenced by the manifest
- `icon-512.png` — 512×512, referenced by the manifest

The `<head>` SHALL include `<link rel="apple-touch-icon" href="/apple-touch-icon.png">` and `<link rel="manifest" href="/manifest.webmanifest">`, using root-absolute `href` values so Vite rewrites them to the deployment `base` path (matching the existing favicon declaration).

`apps/web/public/manifest.webmanifest` SHALL define `name`, `short_name`, an `icons` array referencing `icon-192.png` (192×192) and `icon-512.png` (512×512), `theme_color`, `background_color`, `display: "standalone"`, and `start_url`. Every URL inside the manifest (`icons[].src`, `start_url`, `scope`) SHALL be a relative path so the manifest resolves correctly under the GitHub Pages sub-path deployment (`/naver-blog-image-downloader/`) rather than the domain root.

The existing SVG favicon (`favicon.svg`) SHALL remain unchanged and continue to serve as the browser-tab icon on desktop browsers.

#### Scenario: iOS home-screen icon shows the branded design

- **GIVEN** the web app is deployed with `apple-touch-icon.png` present and linked in the `<head>`
- **WHEN** a user opens the site in Safari or Chrome on iPhone and chooses "Add to Home Screen"
- **THEN** the home-screen icon displays the branded 180×180 PNG icon instead of a page screenshot or a generic placeholder

#### Scenario: Manifest URLs resolve under sub-path deployment

- **GIVEN** the app is deployed to GitHub Pages at base path `/naver-blog-image-downloader/`
- **WHEN** a browser fetches `manifest.webmanifest` and resolves its `icons[].src` and `start_url`
- **THEN** each URL resolves relative to the manifest location under `/naver-blog-image-downloader/` and returns the corresponding asset, not a 404 at the domain root

##### Example: manifest URL resolution

| Manifest field  | Declared value  | Resolved URL under sub-path                          |
| --------------- | --------------- | ---------------------------------------------------- |
| `icons[0].src`  | `icon-192.png`  | `/naver-blog-image-downloader/icon-192.png`          |
| `icons[1].src`  | `icon-512.png`  | `/naver-blog-image-downloader/icon-512.png`          |
| `start_url`     | `.`             | `/naver-blog-image-downloader/`                      |

#### Scenario: Production build emits icon assets and rewritten links

- **WHEN** `pnpm build` runs in `apps/web/`
- **THEN** `dist/` contains `apple-touch-icon.png`, `icon-192.png`, `icon-512.png`, and `manifest.webmanifest`, and the built `index.html` `<head>` contains `apple-touch-icon` and `manifest` links whose `href` values are prefixed with the configured `base` path

<!-- @trace
source: web-home-screen-icons
updated: 2026-07-10
code:
  - apps/web/package.json
  - apps/web/public/apple-touch-icon.png
  - apps/web/public/icon-192.png
  - apps/web/public/manifest.webmanifest
  - apps/web/public/icon-512.png
  - apps/web/index.html
-->

---
### Requirement: Native modal dialogs for blocking overlays

Blocking overlays — the image viewer (`ImageViewer`), the first-visit onboarding card (`OnboardingCard`), and the packaging progress dialog (`DownloadProgress`) — SHALL render as native `<dialog>` elements opened with `HTMLDialogElement.showModal()` through a shared hook. They SHALL NOT set `role="dialog"` or `aria-modal`, SHALL NOT be rendered through `createPortal`, and SHALL NOT register window-level Escape key listeners. Each dialog SHALL have an accessible name through `aria-labelledby` or `aria-label`. When a user action dismisses an overlay, the component SHALL call `HTMLDialogElement.close()` and SHALL update React state from the dialog's `close` event, so that the browser returns focus to the element that opened the dialog. Scrolling over the backdrop or inside an open modal dialog SHALL NOT scroll the page underneath; this SHALL be achieved with `overscroll-behavior: contain` on `dialog:modal` and on `dialog::backdrop` (with `overflow: hidden`), and SHALL NOT be achieved by setting `overflow: hidden` or `position: fixed` on `<html>` or `<body>`.

#### Scenario: Focus stays inside an open dialog

- **WHEN** the image viewer is open and the user presses Tab repeatedly
- **THEN** focus cycles only through controls inside the viewer and the gallery behind it is inert

#### Scenario: Escape closes through the native close request

- **WHEN** the image viewer or the onboarding card is open and the user presses Escape
- **THEN** the dialog closes and the component's close or dismiss callback runs exactly once

#### Scenario: Focus returns to the opener

- **WHEN** the user opens the image viewer from a photo card button and then activates the viewer's close button
- **THEN** the viewer closes and focus returns to that photo card button

#### Scenario: Onboarding card focus and heading

- **WHEN** the onboarding card opens
- **THEN** focus is placed on the card itself rather than on its Start button, and the card is named by its title, which is a level-1 heading

#### Scenario: Background page does not scroll behind a dialog

- **WHEN** a modal dialog is open and the user scrolls with the pointer over the backdrop
- **THEN** the page underneath keeps its scroll position and the root element keeps its scrollbar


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
### Requirement: Web fonts loaded from the HTML shell

`apps/web/src/index.css` SHALL NOT use CSS `@import` to load remote font stylesheets. `apps/web/index.html` SHALL load the Gowun Dodum stylesheet from Google Fonts and the Pretendard variable stylesheet from jsDelivr with `<link rel="stylesheet">`, and SHALL declare `<link rel="preconnect">` for `https://fonts.googleapis.com`, for `https://fonts.gstatic.com` with `crossorigin`, and for `https://cdn.jsdelivr.net` with `crossorigin`.

#### Scenario: No CSS import chain for fonts

- **WHEN** the production build's CSS bundle is inspected
- **THEN** it contains no `@import` rule pointing at `fonts.googleapis.com` or `cdn.jsdelivr.net`

#### Scenario: Font stylesheets start loading from the HTML

- **WHEN** the built `index.html` head is inspected
- **THEN** it contains the three preconnect links and the two font stylesheet links before the app's own stylesheet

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
