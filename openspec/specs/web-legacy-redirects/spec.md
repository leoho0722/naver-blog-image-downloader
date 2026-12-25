# web-legacy-redirects Specification

## Purpose

使用者直接開啟網址時的規則：正式網站對 `/api/` 以外、最後一段沒有副檔名的路徑都回傳 `index.html`，由 React Router 顯示對應的頁面；沒有對應路由的路徑（包含以前的舊路徑 `/app`、`/web` 與 `/intro/`）顯示自訂的 404 頁面，不轉址。

## Requirements

### Requirement: SPA fallback for direct URL entry

使用者直接開啟 `/api/` 以外、最後一段沒有副檔名的路徑時（SPA 的路徑都是這種形式），正式網站 SHALL 以狀態碼 200 回傳 `index.html`，讓 React Router 在瀏覽器端顯示對應的頁面。沒有對應路由的路徑（包含以前的舊路徑）SHALL 顯示自訂的 `NotFoundPage`。這些路徑 SHALL NOT 顯示 CloudFront 或 S3 的錯誤頁面。最後一段有副檔名的路徑視為檔案，檔案不存在時回 404（見 `infrastructure-environments`）。`/api/` 底下的路徑由 API 回應，不回傳 `index.html`。

#### Scenario: 直接開啟隱私政策

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change 02-serve-web-and-api-from-cloudfront 任務 3.3。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** 使用者直接開啟 `https://naver-blog.leoho.app/privacy`（不是在網站內點選）
- **THEN** CloudFront 以狀態碼 200 回傳 `index.html`，網站顯示 `PrivacyPolicyPage`

#### Scenario: Unknown path renders custom NotFoundPage

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change 02-serve-web-and-api-from-cloudfront 任務 3.3。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** 使用者直接開啟 `https://naver-blog.leoho.app/nonexistent`
- **THEN** CloudFront 回傳 `index.html`，SPA 載入，React Router 對應到 `*` 路由，並在 `PublicLayout` 裡顯示自訂的 `NotFoundPage`；使用者不會看到 CloudFront 或 S3 的錯誤頁面

#### Scenario: 舊路徑顯示 404 頁面

- **WHEN** 使用者開啟以前的路徑
- **THEN** 網址不變，`PublicLayout` 裡顯示 `NotFoundPage`，頁面有回到 `/` 的按鈕

##### Example: 不再轉址的舊路徑

| 舊路徑 | 結果 |
| --- | --- |
| `/app` | `NotFoundPage` |
| `/app/web` | `NotFoundPage` |
| `/web/app` | `NotFoundPage` |
| `/web` | `NotFoundPage` |
| `/intro/web` | `NotFoundPage` |
| `/intro/mobile` | `NotFoundPage` |
| `/app/gallery/abc123def456` | `NotFoundPage` |
| `/app/web/gallery/abc123def456` | `NotFoundPage` |
| `/web/app/gallery/abc123def456` | `NotFoundPage` |

<!-- @trace
source: 02-serve-web-and-api-from-cloudfront
updated: 2026-12-25
code:
  - .agents/skills/spectra-apply/SKILL.md
  - .agents/skills/spectra-archive/SKILL.md
  - .agents/skills/spectra-commit/SKILL.md
  - .agents/skills/spectra-discuss/SKILL.md
  - .agents/skills/spectra-drift/SKILL.md
  - .agents/skills/spectra-ingest/SKILL.md
  - .agents/skills/spectra-propose/SKILL.md
  - AGENTS.md
  - CLAUDE.md
  - README.md
  - apps/web/CLAUDE.md
  - apps/web/package.json
  - apps/web/src/components/intro/FeatureCard.tsx
  - apps/web/src/components/intro/IntroFooter.tsx
  - apps/web/src/components/intro/IntroNav.tsx
  - apps/web/src/components/intro/IntroSection.tsx
  - apps/web/src/components/layout/AppLayout.tsx
  - apps/web/src/components/layout/PublicLayout.tsx
  - apps/web/src/components/layout/ScrollToTopOutlet.tsx
  - apps/web/src/lib/config/privacy-policy.ts
  - apps/web/src/lib/config/public-navigation.ts
  - apps/web/src/lib/i18n/messages/en.json
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/web/src/lib/services/blog-id.ts
  - apps/web/src/pages/GalleryPage.tsx
  - apps/web/src/pages/HomePage.tsx
  - apps/web/src/pages/NotFoundPage.tsx
  - apps/web/src/pages/PrivacyPolicyPage.tsx
  - apps/web/src/routes.tsx
  - infra/README.md
  - infra/platform/VERSION
  - infra/platform/api-gateway.yaml
  - .github/workflows/deploy-web.yml
  - .github/workflows/release-component.yml
  - .github/workflows/web-cd.yml
  - .github/workflows/web-ci.yml
  - apps/web/.env.example
  - apps/web/src/lib/config/api.ts
tests:
  - apps/web/src/__tests__/components/intro/IntroSection.test.tsx
  - apps/web/src/__tests__/components/layout/AppLayout.test.tsx
  - apps/web/src/__tests__/components/layout/PublicLayout.test.tsx
  - apps/web/src/__tests__/lib/i18n/intro-parity.test.ts
  - apps/web/src/__tests__/pages/GalleryPage.test.tsx
  - apps/web/src/__tests__/pages/HomePage.test.tsx
  - apps/web/src/__tests__/routes.test.tsx
  - infra/contract/platform/api_gateway_test.go
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/lib/config/api.test.ts
  - apps/web/src/__tests__/lib/i18n/privacy-parity.test.ts
  - infra/contract/workflows/action_pinning_rules_test.go
  - infra/contract/workflows/deploy_web_test.go
  - infra/contract/workflows/deploy_web_upload_behavior_test.go
  - infra/contract/workflows/release_lines_test.go
  - infra/contract/workflows/web_cd_test.go
  - infra/contract/workflows/web_ci_test.go
-->
