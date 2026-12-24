# web-legacy-redirects Specification

## Purpose

舊 URL 相容規則：對使用者可能存成書籤或被外部引用的舊路徑，以 React Router `<Navigate replace>` 轉到現在的路徑。舊的首頁與介紹頁（`/web`、`/intro/web`、`/intro/mobile`）轉到 `/`，舊的下載器入口（`/web/app`、`/app/web`）轉到 `/app`；依賴 SPA 記憶體狀態的舊深連結（`/web/app/gallery/:blogId`、`/app/web/gallery/:blogId`）也轉到 `/app`，不帶 blogId。並定義 GitHub Pages 所需的 `404.html` SPA fallback。

## Requirements

### Requirement: Legacy URL redirects via React Router Navigate

The app SHALL define legacy URL redirects in `routes.tsx` using React Router's `<Navigate replace>` element to preserve compatibility for URLs that users bookmarked or shared under earlier route layouts — both the original `/web/app/` sub-path deployment and the `/intro/*` plus `/app/web` layout that preceded the removal of the mobile App.

The following redirects SHALL be in effect:

- `/web` → `/` (the product landing page)
- `/intro/web` → `/` (the Web intro page was merged into the landing page)
- `/intro/mobile` → `/` (the mobile intro page was deleted with the mobile App)
- `/web/app` → `/app` (the Web SPA entry)
- `/app/web` → `/app` (the Web SPA entry under its previous path)
- `/web/app/gallery/:blogId` → `/app` (NOT a gallery path; the `blogId` SHALL be dropped)
- `/app/web/gallery/:blogId` → `/app` (NOT `/app/gallery/:blogId`; the `blogId` SHALL be dropped)

All redirects SHALL use `replace` so the legacy URL does not stay in browser history.

#### Scenario: /web redirects to the landing page

- **WHEN** user navigates to `/web`
- **THEN** the browser immediately navigates to `/` via `replace` (the back button does not return to `/web`)

#### Scenario: /intro/web redirects to the landing page

- **WHEN** user navigates to `/intro/web`
- **THEN** the browser immediately navigates to `/` via `replace` and `LandingPage` renders

#### Scenario: /intro/mobile redirects to the landing page

- **WHEN** user navigates to `/intro/mobile`
- **THEN** the browser immediately navigates to `/` via `replace` and `LandingPage` renders; the user does NOT see `NotFoundPage`

#### Scenario: /app/web redirects to /app

- **WHEN** user navigates to `/app/web`
- **THEN** the browser immediately navigates to `/app` via `replace` and `HomePage` renders under `AppLayout`

#### Scenario: /web/app redirects to /app

- **WHEN** user navigates to `/web/app`
- **THEN** the browser immediately navigates to `/app` via `replace`

#### Scenario: Legacy gallery deep links redirect to the SPA entry without blogId

- **WHEN** user navigates to `/app/web/gallery/abc123def456` or `/web/app/gallery/abc123def456`
- **THEN** the browser immediately navigates to `/app` via `replace`, NOT to `/app/gallery/abc123def456`

##### Example: full redirect table

| Legacy path | Redirect target | Cold-start capable |
| --- | --- | --- |
| `/web` | `/` | yes |
| `/intro/web` | `/` | yes |
| `/intro/mobile` | `/` | yes |
| `/web/app` | `/app` | yes |
| `/app/web` | `/app` | yes |
| `/web/app/gallery/abc123def456` | `/app` | no — `blogId` dropped |
| `/app/web/gallery/abc123def456` | `/app` | no — `blogId` dropped |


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
### Requirement: No redirect for deep links that require SPA state

The app SHALL NOT add a redirect for any URL pattern whose new equivalent requires in-memory SPA state to render correctly. Specifically, `/web/app/gallery/:blogId` and `/app/web/gallery/:blogId` SHALL redirect to the SPA entry `/app` (not to `/app/gallery/:blogId`), because a cold-loaded `GalleryPage` has no photos state and would immediately fall back to `/app` anyway.

#### Scenario: Redirecting to a deep path with required state is forbidden

- **WHEN** a legacy URL pattern's new path would require state not present at cold load (for example, the `photos` array for `GalleryPage`)
- **THEN** the redirect target SHALL be the nearest parent path that can cold-start (for example, `/app`), not the deep path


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
### Requirement: SPA fallback for direct URL entry on GitHub Pages

`deploy-pages.yml` workflow SHALL 把 `apps/web/dist/index.html` 複製成 Pages artifact 裡的 `404.html`。GitHub Pages 收到不符合任何靜態檔案的路徑時，SHALL 回傳 `404.html`（也就是 SPA 的入口），讓 React Router 在瀏覽器端接手並顯示對應的路由（包含舊路徑的轉址）。SPA 處理的任何路徑，使用者 SHALL NOT 看到 GitHub Pages 預設的 404 頁面。

#### Scenario: Direct URL for a legacy intro path triggers redirect

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change serve-web-on-custom-domain 任務 3.4。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** 使用者直接開啟 `https://naver-blog.leoho.app/intro/mobile`（不是在網站內點選）
- **THEN** GitHub Pages 回傳 `404.html`，SPA 載入，React Router 對應到 `/intro/mobile` 的轉址路由，網址換成 `/` 並顯示 `LandingPage`；使用者不會看到 GitHub 預設的 404 頁面

#### Scenario: Direct URL for legacy /web/app triggers redirect

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change serve-web-on-custom-domain 任務 3.4。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** 使用者直接開啟 `https://naver-blog.leoho.app/web/app`
- **THEN** GitHub Pages 回傳 `404.html`，SPA 載入，React Router 對應到 `/web/app` 路由，`<Navigate replace to="/app" />` 把網址換成 `/app`，並顯示 `HomePage`

#### Scenario: Unknown path renders custom NotFoundPage

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change serve-web-on-custom-domain 任務 3.4。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** 使用者直接開啟 `https://naver-blog.leoho.app/nonexistent`
- **THEN** GitHub Pages 回傳 `404.html`，SPA 載入，React Router 對應到 `*` 路由，並在 `PublicLayout` 裡顯示自訂的 `NotFoundPage`；使用者不會看到 GitHub 預設的 404 頁面

<!-- @trace
source: serve-web-on-custom-domain
updated: 2026-12-25
code:
  - .agents/skills/spectra-apply/SKILL.md
  - .agents/skills/spectra-archive/SKILL.md
  - .agents/skills/spectra-commit/SKILL.md
  - .agents/skills/spectra-discuss/SKILL.md
  - .agents/skills/spectra-drift/SKILL.md
  - .agents/skills/spectra-ingest/SKILL.md
  - .agents/skills/spectra-propose/SKILL.md
  - .github/workflows/deploy-pages.yml
  - AGENTS.md
  - CLAUDE.md
  - README.md
  - apps/web/CLAUDE.md
  - apps/web/package.json
  - apps/web/src/components/intro/FeatureCard.tsx
  - apps/web/src/components/intro/IntroNav.tsx
  - apps/web/src/components/layout/AppLayout.tsx
  - apps/web/src/components/layout/PublicLayout.tsx
  - apps/web/src/lib/config/privacy-policy.ts
  - apps/web/src/lib/config/public-navigation.ts
  - apps/web/src/lib/i18n/messages/en.json
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/web/src/pages/GalleryPage.tsx
  - apps/web/src/pages/HomePage.tsx
  - apps/web/src/pages/LandingPage.tsx
  - apps/web/src/pages/NotFoundPage.tsx
  - apps/web/src/pages/PrivacyPolicyPage.tsx
  - apps/web/src/routes.tsx
  - infra/README.md
  - infra/platform/VERSION
  - infra/platform/api-gateway.yaml
tests:
  - apps/web/src/__tests__/components/layout/AppLayout.test.tsx
  - apps/web/src/__tests__/components/layout/PublicLayout.test.tsx
  - apps/web/src/__tests__/lib/i18n/intro-parity.test.ts
  - apps/web/src/__tests__/pages/HomePage.test.tsx
  - apps/web/src/__tests__/pages/LandingPage.test.tsx
  - apps/web/src/__tests__/routes.test.tsx
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/workflows/deploy_pages_test.go
-->
