## Summary

把下載器移到網站首頁 `/`，介紹內容接在下載器下方，並移除 `/app` 這個頁面。

## Motivation

目前打開 `https://naver-blog.leoho.app/` 看到的是介紹頁，要再按一次「立即開始使用」才會到 `/app` 的下載器。這個工具只有一個用途，多這一步沒有幫助。從主畫面圖示開啟的使用者也一樣，因為 manifest 的 `start_url` 會解析到 `/`。

## Proposed Solution

- `/` 上方是下載器，往下捲動是原本介紹頁的標題、說明、四張功能卡與技術說明，最後是有隱私政策與 GitHub 連結的頁尾。
- 介紹內容不再有「立即開始使用」按鈕，因為下載器就在同一頁上方。
- 相簿路徑從 `/app/gallery/:blogId` 改成 `/gallery/:blogId`。
- `/app` 不再是頁面，但會轉到 `/`，舊書籤直接到下載器。其他舊的下載器、介紹頁與相簿路徑也都轉到 `/`。
- 404 頁面只留「回首頁」，因為「前往下載器」會到同一頁。

## Alternatives Considered

- **對調 `/` 與 `/app`，介紹頁留在 `/app`**：`/app` 的舊書籤會先看到介紹頁，下載器也要另外加連結才找得到介紹頁。
- **讓 `/app` 顯示 404 頁面**：路徑移除得最徹底，但 `/app` 是到目前為止的下載器網址，存了書籤的使用者會以為網站壞了。

## Impact

- Affected specs: `web-app-foundation`、`web-landing`、`web-legacy-redirects`、`web-photo-gallery`、`web-privacy-policy`
- Affected code:
  - Modified:
    - apps/web/src/routes.tsx
    - apps/web/src/components/layout/AppLayout.tsx
    - apps/web/src/components/layout/PublicLayout.tsx
    - apps/web/src/components/intro/IntroNav.tsx
    - apps/web/src/components/intro/IntroFooter.tsx
    - apps/web/src/pages/HomePage.tsx
    - apps/web/src/pages/GalleryPage.tsx
    - apps/web/src/pages/NotFoundPage.tsx
    - apps/web/src/lib/i18n/messages/zh-TW.json
    - apps/web/src/lib/i18n/messages/en.json
    - apps/web/src/lib/i18n/messages/ja.json
    - apps/web/src/lib/i18n/messages/ko.json
    - apps/web/src/__tests__/routes.test.tsx
    - apps/web/src/__tests__/pages/HomePage.test.tsx
    - apps/web/src/__tests__/pages/GalleryPage.test.tsx
    - apps/web/src/__tests__/components/layout/AppLayout.test.tsx
    - apps/web/src/__tests__/lib/i18n/intro-parity.test.ts
    - apps/web/package.json
    - openspec/specs/web-landing/spec.md
    - openspec/specs/web-legacy-redirects/spec.md
    - README.md
  - New:
    - apps/web/src/components/intro/IntroSection.tsx
    - apps/web/src/components/layout/ScrollToTopOutlet.tsx
    - apps/web/src/__tests__/components/intro/IntroSection.test.tsx
  - Removed:
    - apps/web/src/pages/LandingPage.tsx
    - apps/web/src/__tests__/pages/LandingPage.test.tsx
