# web-legacy-redirects Specification

## Purpose

舊 URL 相容規則：對使用者可能存成書籤或被外部引用的舊路徑，以 React Router `<Navigate replace>` 轉到現在的路徑。下載器、介紹頁與相簿的所有舊路徑都轉到首頁 `/`；舊的相簿路徑不帶 blogId，因為直接開啟的相簿沒有照片資料。並定義 GitHub Pages 所需的 `404.html` SPA fallback。

## Requirements

### Requirement: Legacy URL redirects via React Router Navigate

網站 SHALL 在 `routes.tsx` 以 React Router 的 `<Navigate replace>` 定義舊路徑的轉址，讓使用者在先前各版路徑存的書籤與分享的連結仍可使用。

下列舊路徑 SHALL 都轉到首頁 `/`，首頁同時有下載器與介紹內容：

- 下載器的舊路徑：`/app`、`/app/web`、`/web/app`
- 介紹頁的舊路徑：`/web`、`/intro/web`、`/intro/mobile`
- 相簿的舊路徑：`/app/gallery/:blogId`、`/app/web/gallery/:blogId`、`/web/app/gallery/:blogId`。SHALL 捨棄 `blogId`，不轉到 `/gallery/:blogId`

所有轉址 SHALL 使用 `replace`，讓舊路徑不留在瀏覽紀錄裡。

#### Scenario: /web redirects to the landing page

- **WHEN** 使用者開啟 `/web`
- **THEN** 瀏覽器立即以 `replace` 轉到 `/`，按上一頁不會回到 `/web`

#### Scenario: /intro/web redirects to the landing page

- **WHEN** 使用者開啟 `/intro/web`
- **THEN** 瀏覽器立即以 `replace` 轉到 `/`，顯示 `HomePage`

#### Scenario: /intro/mobile redirects to the landing page

- **WHEN** 使用者開啟 `/intro/mobile`
- **THEN** 瀏覽器立即以 `replace` 轉到 `/`，顯示 `HomePage`，不會看到 `NotFoundPage`

#### Scenario: 舊的下載器路徑轉到首頁

- **WHEN** 使用者開啟 `/app`、`/web/app` 或 `/app/web`
- **THEN** 瀏覽器立即以 `replace` 轉到 `/`，`AppLayout` 裡顯示 `HomePage`

#### Scenario: Legacy gallery deep links redirect to the SPA entry without blogId

- **WHEN** 使用者開啟 `/app/gallery/abc123def456`、`/app/web/gallery/abc123def456` 或 `/web/app/gallery/abc123def456`
- **THEN** 瀏覽器立即以 `replace` 轉到 `/`，不會轉到 `/gallery/abc123def456`

##### Example: full redirect table

| 舊路徑 | 轉址目的地 | 是否保留 `blogId` |
| --- | --- | --- |
| `/app` | `/` | 不適用 |
| `/app/web` | `/` | 不適用 |
| `/web/app` | `/` | 不適用 |
| `/web` | `/` | 不適用 |
| `/intro/web` | `/` | 不適用 |
| `/intro/mobile` | `/` | 不適用 |
| `/app/gallery/abc123def456` | `/` | 否 |
| `/app/web/gallery/abc123def456` | `/` | 否 |
| `/web/app/gallery/abc123def456` | `/` | 否 |


<!-- @trace
source: merge-landing-into-downloader-home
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
tests:
  - apps/web/src/__tests__/components/intro/IntroSection.test.tsx
  - apps/web/src/__tests__/components/layout/AppLayout.test.tsx
  - apps/web/src/__tests__/components/layout/PublicLayout.test.tsx
  - apps/web/src/__tests__/lib/i18n/intro-parity.test.ts
  - apps/web/src/__tests__/pages/GalleryPage.test.tsx
  - apps/web/src/__tests__/pages/HomePage.test.tsx
  - apps/web/src/__tests__/routes.test.tsx
-->

---
### Requirement: No redirect for deep links that require SPA state

新路徑需要記憶體裡的資料才能顯示時，網站 SHALL NOT 把舊路徑轉到那個新路徑。`/app/gallery/:blogId`、`/web/app/gallery/:blogId` 與 `/app/web/gallery/:blogId` SHALL 轉到首頁 `/`，不轉到 `/gallery/:blogId`，因為直接開啟的 `GalleryPage` 沒有照片資料，會立即退回 `/`。

#### Scenario: Redirecting to a deep path with required state is forbidden

- **WHEN** 舊路徑對應的新路徑需要直接開啟時沒有的資料（例如 `GalleryPage` 的照片清單）
- **THEN** 轉址目的地 SHALL 是最接近而且能直接開啟的上層路徑（例如 `/`），不是那個深層路徑


<!-- @trace
source: merge-landing-into-downloader-home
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
tests:
  - apps/web/src/__tests__/components/intro/IntroSection.test.tsx
  - apps/web/src/__tests__/components/layout/AppLayout.test.tsx
  - apps/web/src/__tests__/components/layout/PublicLayout.test.tsx
  - apps/web/src/__tests__/lib/i18n/intro-parity.test.ts
  - apps/web/src/__tests__/pages/GalleryPage.test.tsx
  - apps/web/src/__tests__/pages/HomePage.test.tsx
  - apps/web/src/__tests__/routes.test.tsx
-->

---
### Requirement: SPA fallback for direct URL entry on GitHub Pages

`deploy-pages.yml` workflow SHALL 把 `apps/web/dist/index.html` 複製成 Pages artifact 裡的 `404.html`。GitHub Pages 收到不符合任何靜態檔案的路徑時，SHALL 回傳 `404.html`（也就是 SPA 的入口），讓 React Router 在瀏覽器端接手並顯示對應的路由（包含舊路徑的轉址）。SPA 處理的任何路徑，使用者 SHALL NOT 看到 GitHub Pages 預設的 404 頁面。

#### Scenario: Direct URL for a legacy intro path triggers redirect

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change merge-landing-into-downloader-home 任務 3.2。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** 使用者直接開啟 `https://naver-blog.leoho.app/intro/mobile`（不是在網站內點選）
- **THEN** GitHub Pages 回傳 `404.html`，SPA 載入，React Router 對應到 `/intro/mobile` 的轉址路由，網址換成 `/` 並顯示 `HomePage`；使用者不會看到 GitHub 預設的 404 頁面

#### Scenario: Direct URL for legacy /web/app triggers redirect

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change merge-landing-into-downloader-home 任務 3.2。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** 使用者直接開啟 `https://naver-blog.leoho.app/web/app`
- **THEN** GitHub Pages 回傳 `404.html`，SPA 載入，React Router 對應到 `/web/app` 的轉址路由，網址換成 `/` 並顯示 `HomePage`

#### Scenario: Unknown path renders custom NotFoundPage

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change merge-landing-into-downloader-home 任務 3.2。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** 使用者直接開啟 `https://naver-blog.leoho.app/nonexistent`
- **THEN** GitHub Pages 回傳 `404.html`，SPA 載入，React Router 對應到 `*` 路由，並在 `PublicLayout` 裡顯示自訂的 `NotFoundPage`；使用者不會看到 GitHub 預設的 404 頁面

<!-- @trace
source: merge-landing-into-downloader-home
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
tests:
  - apps/web/src/__tests__/components/intro/IntroSection.test.tsx
  - apps/web/src/__tests__/components/layout/AppLayout.test.tsx
  - apps/web/src/__tests__/components/layout/PublicLayout.test.tsx
  - apps/web/src/__tests__/lib/i18n/intro-parity.test.ts
  - apps/web/src/__tests__/pages/GalleryPage.test.tsx
  - apps/web/src/__tests__/pages/HomePage.test.tsx
  - apps/web/src/__tests__/routes.test.tsx
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/workflows/deploy_pages_test.go
-->
