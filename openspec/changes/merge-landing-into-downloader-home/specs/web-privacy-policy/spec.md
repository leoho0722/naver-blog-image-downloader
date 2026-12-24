## MODIFIED Requirements

### Requirement: Privacy link in IntroFooter

`IntroFooter` 元件 SHALL 渲染文字來自 i18n 鍵 `privacy.footerLink`、導到 `/privacy` 的連結。首頁 `HomePage` 的介紹區塊下方，以及使用 `PublicLayout` 的 `NotFoundPage` 與 `PrivacyPolicyPage`，SHALL 都有 `IntroFooter`。

#### Scenario: Footer shows privacy link on landing page

- **GIVEN** 使用者已關閉歡迎卡
- **WHEN** 使用者開啟 `/`
- **THEN** 頁面底部的 `IntroFooter` 顯示 `privacy.footerLink` 的連結，指到 `/privacy`

#### Scenario: Clicking footer privacy link navigates to page

- **WHEN** 使用者在任何有 `IntroFooter` 的頁面按隱私政策連結
- **THEN** 瀏覽器導到 `/privacy`，顯示 `PrivacyPolicyPage`
