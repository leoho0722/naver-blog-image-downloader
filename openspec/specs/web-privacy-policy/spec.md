# web-privacy-policy Specification

## Purpose

隱私政策頁（`/privacy`）—— 本專案對外的正式隱私政策，位於 PublicLayout 下，可從 `IntroFooter` 或任何外部引用連入。版面依序為：頁面標題、最後更新日期列、導言、由 i18n `privacy.sections` 陣列驅動的內容章節，以及導向 GitHub Issues 的聯絡區塊。章節至少涵蓋 dataCollection、dataUsage、thirdParty、dataTransfer、retention、security、userRights、children、legalBasis、changes 十個 id，內容須如實反映專案實際的資料處理方式（目前只有 Web 前端與 AWS Lambda 後端，不得宣告任何僅存在於行動版 App 的蒐集行為）。四語系（zh-TW/en/ja/ko）維持 key 結構與 section id 順序一致，由 `privacy-parity.test.ts` 把關；最後更新日期以 `lib/config/privacy-policy.ts` 的 `PRIVACY_POLICY_LAST_UPDATED` 為單一事實來源，與文案在同一次修訂中一起更新；`document.title` 與 `<meta name="description">` 於掛載時設定、卸載時還原。

## Requirements

### Requirement: Privacy policy page at /privacy

The Web app SHALL render a `PrivacyPolicyPage` component at the `/privacy` route within `PublicLayout`. The page SHALL serve as the canonical privacy policy for the project, linkable from the web `IntroFooter` and from any external reference. It SHALL NOT be described as the privacy policy backing an App Store Connect listing, a Google Play Console listing, or a mobile app Settings view, because the project no longer ships a mobile App.

The page SHALL contain, in this top-to-bottom order:

- Page title sourced from i18n key `privacy.pageTitle`
- A metadata row displaying the last-updated date, labeled with i18n key `privacy.lastUpdatedLabel`. The date value SHALL come from the `PRIVACY_POLICY_LAST_UPDATED` constant exported by `apps/web/src/lib/config/privacy-policy.ts`.
- Introductory paragraph from i18n key `privacy.intro`
- A sequence of content sections rendered from `t('privacy.sections', { returnObjects: true })`, where each section is an object with `id`, `title`, and `body` fields. `body` SHALL support either a plain string or an array of strings (rendered as paragraphs).
- A contact section with heading `privacy.contact.title`, body `privacy.contact.body`, and a call-to-action link whose label comes from `privacy.contact.issueLinkLabel` and whose `href` equals `privacy.contact.issueUrl`. The link SHALL open in a new tab (`target="_blank"` with `rel="noopener noreferrer"`).

The page SHALL NOT display any Web App version string. Version disclosure for the Web App belongs to the App Layout header; it is out of scope for the privacy policy page.

#### Scenario: Page renders at /privacy

- **WHEN** a user navigates to `/privacy`
- **THEN** `PrivacyPolicyPage` is rendered inside `PublicLayout` with the page title, last-updated row, intro paragraph, all configured sections, and contact block

#### Scenario: Last-updated date matches config constant

- **WHEN** `PRIVACY_POLICY_LAST_UPDATED` is updated in the same change that edits the policy text
- **THEN** the last-updated row on the rendered page shows that new date next to the `privacy.lastUpdatedLabel` label

#### Scenario: Version string is not rendered

- **WHEN** the page is rendered under any locale
- **THEN** no `v<semver>` text derived from `__APP_VERSION__` appears anywhere on the page

#### Scenario: Contact link points to GitHub issues in a new tab

- **WHEN** the page is rendered
- **THEN** the contact section contains an anchor whose `href` equals `privacy.contact.issueUrl` and whose `target` attribute equals `_blank`


<!-- @trace
source: remove-mobile-app-flatten-web-routes
updated: 2026-08-31
code:
  - .agents/skills/spectra-drift/SKILL.md
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/routes.tsx
  - apps/web/src/pages/HomePage.tsx
  - apps/web/src/components/intro/FeatureCard.tsx
  - .agents/skills/spectra-commit/SKILL.md
  - apps/web/src/pages/GalleryPage.tsx
  - apps/web/src/lib/config/privacy-policy.ts
  - .agents/skills/spectra-apply/SKILL.md
  - apps/web/src/pages/PrivacyPolicyPage.tsx
  - README.md
  - AGENTS.md
  - .agents/skills/spectra-ingest/SKILL.md
  - .agents/skills/spectra-discuss/SKILL.md
  - apps/web/src/components/layout/PublicLayout.tsx
  - CLAUDE.md
  - apps/web/CLAUDE.md
  - apps/web/src/components/layout/AppLayout.tsx
  - .agents/skills/spectra-propose/SKILL.md
  - apps/web/src/lib/i18n/messages/en.json
  - apps/web/src/components/intro/IntroNav.tsx
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/web/src/pages/NotFoundPage.tsx
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - .agents/skills/spectra-archive/SKILL.md
  - apps/web/package.json
  - apps/web/src/lib/config/public-navigation.ts
tests:
  - apps/web/src/__tests__/components/layout/PublicLayout.test.tsx
  - apps/web/src/__tests__/lib/i18n/intro-parity.test.ts
  - apps/web/src/__tests__/pages/HomePage.test.tsx
  - apps/web/src/__tests__/components/layout/AppLayout.test.tsx
  - apps/web/src/__tests__/routes.test.tsx
-->

---
### Requirement: Four-locale content coverage with structural parity

The `privacy.*` i18n namespace SHALL exist in all four locale files `apps/web/src/lib/i18n/messages/{zh-TW,en,ja,ko}.json`. All four locales SHALL define the same set of keys (excluding differences in `privacy.sections[].body` array lengths), and `privacy.sections` SHALL have the same length with the same per-section `id` values in the same order.

The `privacy.contact.issueUrl` value SHALL be identical across all four locales, so that every locale links to the same canonical GitHub issues endpoint.

A unit test at `apps/web/src/__tests__/lib/i18n/privacy-parity.test.ts` SHALL assert that all four locales contain identical key paths under `privacy.*` (excluding `privacy.sections` sub-paths) and identical section `id` ordering.

#### Scenario: All four locales defined

- **WHEN** the privacy namespace is loaded from `zh-TW.json`, `en.json`, `ja.json`, and `ko.json`
- **THEN** every key path present in one locale is present in all four, and no locale has extra keys relative to the others

#### Scenario: Section id ordering matches across locales

- **WHEN** `privacy.sections` is read from each of the four locales
- **THEN** the resulting arrays have the same length and the same `id` value at every index position

#### Scenario: Issue URL is identical across locales

- **WHEN** `privacy.contact.issueUrl` is read from each of the four locales
- **THEN** all four locales return the same string value


<!-- @trace
source: add-privacy-policy-page
updated: 2026-04-18
code:
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/web/package.json
  - apps/web/src/routes.tsx
  - apps/web/src/components/privacy/PrivacyPolicySection.tsx
  - apps/web/src/lib/config/public-navigation.ts
  - apps/web/src/lib/config/privacy-policy.ts
  - apps/web/src/pages/PrivacyPolicyPage.tsx
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/web/src/lib/hooks/use-page-meta.ts
  - apps/web/src/components/intro/IntroFooter.tsx
  - apps/web/src/lib/i18n/messages/en.json
tests:
  - apps/web/src/__tests__/pages/PrivacyPolicyPage.test.tsx
  - apps/web/src/__tests__/lib/i18n/privacy-parity.test.ts
  - apps/web/src/__tests__/routes.test.tsx
  - apps/web/src/__tests__/components/intro/IntroFooter.test.tsx
-->

---
### Requirement: Required privacy content topics

`privacy.sections` SHALL 至少包含下列 `id` 的章節。順序由維護者決定，但四個語系 SHALL 一致：

- `dataCollection`：蒐集哪些類別的資料
- `dataUsage`：使用資料的目的。說明第三方服務自身怎麼處理資料時，Anthropic 的部分 SHALL 指到 `thirdParty` 章節
- `thirdParty`：處理資料的第三方服務，逐一寫出名稱。AWS 的部分 SHALL 寫明網站與 API 經由 Amazon CloudFront 提供。Anthropic 的部分 SHALL 寫明它依商業服務條款（Commercial Terms of Service）與資料處理附約（Data Processing Addendum）處理收到的資料，SHALL NOT 請使用者參閱它的隱私政策，因為那份政策不適用於代客戶處理的內容
- `dataTransfer`：說明資料的跨境傳輸（GDPR 第 13 條第 1 項 (f)、PIPA 第 17 條），並 SHALL 分別寫出 AWS 與 Anthropic 的傳輸保障措施。Anthropic 的部分 SHALL 寫明只在使用者開啟「使用 AI 解析」時傳送、內容可能在 EU/EEA 以外的地區處理、保障措施是 Anthropic 資料處理附約（Data Processing Addendum）納入的 Standard Contractual Clauses（SCC），以及附約全文的網址。SHALL 寫明使用者的請求會經過離使用者較近的 CloudFront 節點，節點可能不在後端所在的 AWS 區域，擷取與打包仍在維運者選定的 AWS 區域執行
- `retention`：資料保存多久、怎麼刪除，包括專案停止時會刪除雲端上所有紀錄的承諾
- `security`：基本的安全措施（傳輸加密，以及依平台預設的靜態加密）
- `userRights`：使用者可以自己做的事，並明確說明專案沒有蒐集可識別身分的資料，所以無法逐一依使用者履行 GDPR 第 15 至 20 條的權利
- `children`：對兒童資料的立場，並提到 COPPA、PIPA 與 GDPR 的年齡門檻不同
- `legalBasis`：對 EU/EEA 使用者依據的 GDPR 第 6 條法律基礎，以及其他司法管轄區的適用說明
- `changes`：政策變更怎麼公告，以及公告後繼續使用的效果

每個章節的內容 SHALL 如實描述專案實際的資料處理方式，SHALL NOT 寫出營運上做不到的未來或絕對承諾，例如無條件逐一刪除匿名紀錄。

專案只有 Web app 與 AWS Lambda 後端，所以政策內容 SHALL NOT 宣稱蒐集或處理只存在於行動版 App 的資料類別。具體來說，任何章節都 SHALL NOT 提到匿名裝置識別碼、Firebase Authentication、Cloud Firestore 操作紀錄、Firebase Crashlytics 當機報告、從 App 設定畫面清除的裝置快取，或以解除安裝 App 停止蒐集資料。原本讓使用者在 App 與 Web 之間選擇的說法（例如「由 App 或 Web 送出」）SHALL 只寫 Web。

#### Scenario: All required section ids present

- **WHEN** 從 `zh-TW.json` 讀取 `privacy.sections`
- **THEN** 陣列裡各物件的 `id` 涵蓋上面清單的每一項

#### Scenario: No mobile-only data practice is claimed

- **WHEN** 檢查四個語系檔案中任一個的所有章節 `body` 文字
- **THEN** 沒有宣稱蒐集匿名裝置識別碼、Firebase Authentication 資料、Cloud Firestore 操作紀錄或 Firebase Crashlytics 當機報告，也沒有要使用者解除安裝 App 或從 App 設定畫面清除快取的說明

#### Scenario: Third-party list matches the surviving stack

- **WHEN** 在任一語系讀取 `thirdParty` 章節
- **THEN** 內容寫出後端使用的 AWS 服務、對 Naver 的聲明，以及只在開啟「使用 AI 解析」時使用的 Anthropic，並且沒有提到 Google LLC 的 Firebase 服務
- **AND** Anthropic 的部分寫出 Commercial Terms of Service 與 Data Processing Addendum

#### Scenario: 資料用途把 Anthropic 的資料處理指到第三方服務章節

- **WHEN** 在任一語系讀取 `dataUsage` 章節
- **THEN** 剛好有一段提到 Anthropic，並寫出該語系 `thirdParty` 章節的標題

#### Scenario: 寫出傳送到 Anthropic 的保障措施

- **WHEN** 在任一語系讀取 `dataTransfer` 章節
- **THEN** 剛好有一段寫出 `https://www.anthropic.com/legal/data-processing-addendum`，同一段也寫出 Anthropic、Data Processing Addendum、Standard Contractual Clauses 與它的縮寫 SCC
- **AND** 那一段寫明開啟「使用 AI 解析」時傳送的內容，可能在 EU/EEA 以外的地區處理
- **AND** 同一個章節寫明沒有開啟「使用 AI 解析」時不會傳送
- **AND** 剛好有另一段寫出 Amazon Web Services 與它的 SCC，那一段沒有提到 Anthropic

#### Scenario: 說明 CloudFront 的處理地區

- **WHEN** 在任一語系讀取 `thirdParty` 與 `dataTransfer` 章節
- **THEN** `thirdParty` 寫出 Amazon CloudFront；`dataTransfer` 寫明使用者的請求會經過離使用者較近的 CloudFront 節點，節點可能不在後端所在的 AWS 區域，擷取與打包仍在維運者選定的 AWS 區域執行


<!-- @trace
source: 02-serve-web-and-api-from-cloudfront
updated: 2026-12-25
code:
  - .agents/skills/spectra-drift/SKILL.md
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/routes.tsx
  - apps/web/src/pages/HomePage.tsx
  - apps/web/src/components/intro/FeatureCard.tsx
  - .agents/skills/spectra-commit/SKILL.md
  - apps/web/src/pages/GalleryPage.tsx
  - apps/web/src/lib/config/privacy-policy.ts
  - .agents/skills/spectra-apply/SKILL.md
  - apps/web/src/pages/PrivacyPolicyPage.tsx
  - README.md
  - AGENTS.md
  - .agents/skills/spectra-ingest/SKILL.md
  - .agents/skills/spectra-discuss/SKILL.md
  - apps/web/src/components/layout/PublicLayout.tsx
  - CLAUDE.md
  - apps/web/CLAUDE.md
  - apps/web/src/components/layout/AppLayout.tsx
  - .agents/skills/spectra-propose/SKILL.md
  - apps/web/src/lib/i18n/messages/en.json
  - apps/web/src/components/intro/IntroNav.tsx
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/web/src/pages/NotFoundPage.tsx
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - .agents/skills/spectra-archive/SKILL.md
  - apps/web/package.json
  - apps/web/src/lib/config/public-navigation.ts
  - apps/web/src/components/privacy/PrivacyPolicySection.tsx
  - .github/workflows/deploy-web.yml
  - .github/workflows/release-component.yml
  - .github/workflows/web-cd.yml
  - .github/workflows/web-ci.yml
  - apps/web/.env.example
  - apps/web/src/lib/config/api.ts
  - infra/README.md
tests:
  - apps/web/src/__tests__/components/layout/PublicLayout.test.tsx
  - apps/web/src/__tests__/lib/i18n/intro-parity.test.ts
  - apps/web/src/__tests__/pages/HomePage.test.tsx
  - apps/web/src/__tests__/components/layout/AppLayout.test.tsx
  - apps/web/src/__tests__/routes.test.tsx
  - apps/web/src/__tests__/lib/i18n/privacy-parity.test.ts
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/lib/config/api.test.ts
  - infra/contract/workflows/action_pinning_rules_test.go
  - infra/contract/workflows/deploy_web_test.go
  - infra/contract/workflows/deploy_web_upload_behavior_test.go
  - infra/contract/workflows/release_lines_test.go
  - infra/contract/workflows/web_cd_test.go
  - infra/contract/workflows/web_ci_test.go
-->

---
### Requirement: Privacy link in IntroFooter

`IntroFooter` 元件 SHALL 渲染文字來自 i18n 鍵 `privacy.footerLink`、導到 `/privacy` 的連結。首頁 `HomePage` 的介紹區塊下方，以及使用 `PublicLayout` 的 `NotFoundPage` 與 `PrivacyPolicyPage`，SHALL 都有 `IntroFooter`。

#### Scenario: Footer shows privacy link on landing page

- **GIVEN** 使用者已關閉歡迎卡
- **WHEN** 使用者開啟 `/`
- **THEN** 頁面底部的 `IntroFooter` 顯示 `privacy.footerLink` 的連結，指到 `/privacy`

#### Scenario: Clicking footer privacy link navigates to page

- **WHEN** 使用者在任何有 `IntroFooter` 的頁面按隱私政策連結
- **THEN** 瀏覽器導到 `/privacy`，顯示 `PrivacyPolicyPage`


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
### Requirement: Privacy-policy config constant

The module `apps/web/src/lib/config/privacy-policy.ts` SHALL export:

- `PRIVACY_POLICY_LAST_UPDATED: string` — ISO 8601 date (`YYYY-MM-DD`) of the most recent substantive content update

This constant SHALL be the single source of truth consumed by `PrivacyPolicyPage` for the displayed last-updated date. Updating this constant SHALL be the mechanism for signaling a policy revision, and the i18n content SHALL be updated in the same revision whenever the wording of any section changes.

The contact channel (a GitHub Issues URL) is stored in i18n as `privacy.contact.issueUrl` rather than as a TypeScript constant, because the locale files also carry the localized `issueLinkLabel` that must stay adjacent to the URL.

#### Scenario: Last-updated constant exported as ISO date

- **WHEN** the module `apps/web/src/lib/config/privacy-policy.ts` is imported
- **THEN** `PRIVACY_POLICY_LAST_UPDATED` resolves to a string matching `/^\d{4}-\d{2}-\d{2}$/`


<!-- @trace
source: add-privacy-policy-page
updated: 2026-04-18
code:
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/web/package.json
  - apps/web/src/routes.tsx
  - apps/web/src/components/privacy/PrivacyPolicySection.tsx
  - apps/web/src/lib/config/public-navigation.ts
  - apps/web/src/lib/config/privacy-policy.ts
  - apps/web/src/pages/PrivacyPolicyPage.tsx
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/web/src/lib/hooks/use-page-meta.ts
  - apps/web/src/components/intro/IntroFooter.tsx
  - apps/web/src/lib/i18n/messages/en.json
tests:
  - apps/web/src/__tests__/pages/PrivacyPolicyPage.test.tsx
  - apps/web/src/__tests__/lib/i18n/privacy-parity.test.ts
  - apps/web/src/__tests__/routes.test.tsx
  - apps/web/src/__tests__/components/intro/IntroFooter.test.tsx
-->

---
### Requirement: Page-level meta set at runtime

When `PrivacyPolicyPage` mounts, it SHALL set `document.title` to the localized value of `privacy.pageTitle`, and it SHALL ensure a `<meta name="description">` element exists in `document.head` with content derived from `privacy.metaDescription`. When the component unmounts, it SHALL restore the previous `document.title` value so that other routes are not affected.

#### Scenario: Document title updated on mount

- **WHEN** a user opens `/privacy`
- **THEN** `document.title` equals the value of `privacy.pageTitle` for the current locale

#### Scenario: Document title restored on unmount

- **WHEN** a user navigates away from `/privacy` to `/`
- **THEN** `document.title` equals the value it had before `PrivacyPolicyPage` mounted

#### Scenario: Meta description uses the dedicated i18n key

- **WHEN** `PrivacyPolicyPage` is mounted
- **THEN** the `<meta name="description">` element in `document.head` has `content` equal to the localized `privacy.metaDescription` value

<!-- @trace
source: add-privacy-policy-page
updated: 2026-04-18
code:
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/web/package.json
  - apps/web/src/routes.tsx
  - apps/web/src/components/privacy/PrivacyPolicySection.tsx
  - apps/web/src/lib/config/public-navigation.ts
  - apps/web/src/lib/config/privacy-policy.ts
  - apps/web/src/pages/PrivacyPolicyPage.tsx
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/web/src/lib/hooks/use-page-meta.ts
  - apps/web/src/components/intro/IntroFooter.tsx
  - apps/web/src/lib/i18n/messages/en.json
tests:
  - apps/web/src/__tests__/pages/PrivacyPolicyPage.test.tsx
  - apps/web/src/__tests__/lib/i18n/privacy-parity.test.ts
  - apps/web/src/__tests__/routes.test.tsx
  - apps/web/src/__tests__/components/intro/IntroFooter.test.tsx
-->
