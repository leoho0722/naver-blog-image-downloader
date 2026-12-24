# web-landing Specification

## Purpose

首頁 `/` 下載器下方的產品介紹區塊，是專案唯一的產品介紹，沒有自己的路徑。內容依序是主視覺圖示、標題、兩行說明、四張功能卡（貼上網址、照片牆、批次下載、多語系）與技術說明，之後接 `IntroFooter`。區塊裡沒有連結按鈕、平台選擇卡，也不提到行動版 App。支援 zh-TW、en、ja、ko 四個語系與 system、light、dark 三種主題，顏色都來自 M3 CSS 變數。

## Requirements

### Requirement: Product landing page at /

首頁 `/` SHALL 在下載器下方顯示介紹內容。介紹內容 SHALL 是專案唯一的產品介紹，沒有自己的路徑，使用者往下捲動就看得到。

介紹區塊由上到下 SHALL 依序包含：

- 以 lucide 圖示元件呈現的主視覺圖示
- 來自 i18n 鍵 `intro.root.title` 的標題，層級是 `h2`
- 來自 `intro.root.taglineLine1` 與 `intro.root.taglineLine2` 的兩行說明
- 四個 `FeatureCard`，介紹貼上網址、照片牆、批次下載與多語系，內容來自 `intro.root.featureUrl`、`intro.root.featureGrid`、`intro.root.featureBatch` 與 `intro.root.featureI18n`
- 來自 `intro.root.tech` 的技術說明

介紹區塊之後 SHALL 接 `IntroFooter`。首次造訪、歡迎卡還沒關閉時，SHALL NOT 顯示介紹區塊與頁尾。擷取進行中 SHALL 繼續顯示介紹區塊。

介紹區塊 SHALL NOT 有前往下載器的按鈕，因為下載器就在同一頁上方；SHALL NOT 有平台選擇卡，也 SHALL NOT 提到行動版 App。相簿頁 SHALL NOT 顯示介紹區塊。

`apps/web/src/pages/LandingPage.tsx` 與 `apps/web/src/pages/intro/` SHALL NOT 存在。

#### Scenario: Navigate to root renders the landing page

- **GIVEN** 使用者已關閉歡迎卡
- **WHEN** 使用者開啟 `/`
- **THEN** 頁面先顯示下載器，再往下依序是介紹區塊的標題、兩行說明、四張功能卡、技術說明與 `IntroFooter`

#### Scenario: 首次造訪先顯示歡迎卡

- **GIVEN** 使用者沒有關閉過歡迎卡
- **WHEN** 使用者開啟 `/`
- **THEN** 頁面只顯示歡迎卡，關閉後才出現下載器、介紹區塊與頁尾

#### Scenario: 介紹區塊沒有前往下載器的按鈕

- **WHEN** 顯示介紹區塊
- **THEN** 介紹區塊裡沒有任何連結

#### Scenario: Landing page does not mention the mobile app

- **WHEN** 以任何語系顯示介紹區塊
- **THEN** 沒有 App Store 或 Google Play 的下載徽章、平台選擇卡，也沒有連到 `/intro/mobile` 的連結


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
### Requirement: Landing page i18n for four locales

介紹區塊的所有文字 SHALL 來自 `intro.root.*` 的 i18n 鍵。介紹區塊用到的每個鍵，四個支援的語系（`zh-TW`、`en`、`ja`、`ko`）SHALL 都有完整翻譯。

`intro.root.*` SHALL 包含 `title`、`taglineLine1`、`taglineLine2`、`featureUrl.title`、`featureUrl.desc`、`featureGrid.title`、`featureGrid.desc`、`featureBatch.title`、`featureBatch.desc`、`featureI18n.title`、`featureI18n.desc` 與 `tech`。

任何語系檔 SHALL NOT 有這些鍵：`intro.root.cta`、`intro.root.cardAppTitle`、`intro.root.cardAppDesc`、`intro.root.cardWebTitle`、`intro.root.cardWebDesc`、`intro.root.cardLearnMore`，以及 `intro.web.*` 與 `intro.mobile.*` 底下的所有鍵。

#### Scenario: Language switch updates all landing page text

- **GIVEN** 使用者以 `zh-TW` 看 `/`
- **WHEN** 使用者把語言切換成 `en`
- **THEN** 介紹區塊的標題、說明、四張功能卡與技術說明立即換成英文，不必重新載入頁面

#### Scenario: All four locales carry identical intro key structure

- **WHEN** 比較 `zh-TW.json`、`en.json`、`ja.json` 與 `ko.json` 在 `intro` 底下攤平後的鍵
- **THEN** 四個語系的鍵完全相同，沒有缺少也沒有多出來的鍵

##### Example: keys removed from every locale

| 鍵 | 是否存在 | 原因 |
| --- | --- | --- |
| `intro.root.title` | 是 | 介紹區塊的標題 |
| `intro.root.cta` | 否 | 下載器在同一頁，不需要前往的按鈕 |
| `intro.root.cardAppTitle` | 否 | 平台選擇卡已移除 |
| `intro.web.back` | 否 | 介紹內容沒有自己的頁面，不需要返回連結 |
| `intro.mobile.hero.title` | 否 | 行動版介紹頁已移除 |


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
### Requirement: Landing page theme and responsive design

介紹區塊 SHALL 支援 `useSettingsStore` 管理的三種主題（`system`、`light`、`dark`）。所有顏色 SHALL 來自 `index.css` 定義的 M3 CSS 變數（`--color-*`），SHALL NOT 寫死十六進位色碼。功能卡 SHALL 是響應式版面，窄螢幕上下排列。

#### Scenario: Dark theme applies M3 tokens

- **GIVEN** 使用者正在看 `/` 的介紹區塊
- **WHEN** 使用者切換成暗色主題
- **THEN** 頁面背景、卡片背景與文字顏色都使用 `--color-*` 的暗色值，沒有寫死的色碼蓋過它們

#### Scenario: Narrow viewport stacks feature cards

- **WHEN** 畫面寬度是 375 像素
- **THEN** 四張功能卡上下排列，頁面不會左右捲動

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
