## Why

Web 目前直接呼叫 API Gateway 的網址。使用者希望改成呼叫 `https://naver-blog.leoho.app/api`，讓網站與 API 使用同一個網域。`01-add-web-hosting-on-cloudfront` 已準備好 CloudFront 與 S3，這個 change 把網站發布到那裡、改用同一個網域的 `/api`，再把網域從 GitHub Pages 切換過去。

## What Changes

- 正式網站的 API 請求改送到 `https://naver-blog.leoho.app/api/...`。同一個網域不需要 CORS 預檢，也不再把 API Gateway 網址寫進網頁。
- Web CD 改成把網站上傳到 S3，不再部署 GitHub Pages。版號、tag 與 Release 的規則不變。
- 直接開啟 `/privacy` 這類路徑時，狀態碼從 404 變成 200。
- Cloudflare 的 `naver-blog` CNAME 從 `leoho0722.github.io` 改指到 CloudFront。
- 隱私政策補上 CloudFront：請求會經過離使用者較近的節點，節點可能不在後端所在的 AWS 區域。
- **BREAKING**：舊網址 `https://leoho0722.github.io/naver-blog-image-downloader/` 不再轉址，也不再提供網站。確認新網站正常後，移除 GitHub Pages 的自訂網域設定並停用 Pages。
- **BREAKING**：新網域底下的舊路徑（`/app`、`/web`、`/intro/*` 與舊的相簿路徑，共 9 個）不再轉到首頁，改為顯示有「回首頁」按鈕的 404 頁面。
- 規格補上兩個 1.12.0 已經有的行為（程式不變）：開啟新頁面時從頂端開始，以及離開 404 頁面時還原分頁標題。
- Web CI 改用和正式建置相同的 API 設定，不再讀取 secret。
- Web 版號升到 1.13.0。

## Capabilities

### New Capabilities

（無）

### Modified Capabilities

- `web-app-foundation`：移除舊路徑的路由、API 位址的設定方式、正式網站由 CloudFront 提供、同一個網域呼叫 API。
- `web-legacy-redirects`：移除舊路徑的轉址；直接開啟網址時由 CloudFront 回傳 SPA。
- `delivery-pipelines`：Web CD 的部署目標從 GitHub Pages 改成 S3。
- `web-privacy-policy`：說明 CloudFront。

## Impact

- Affected specs: `web-app-foundation`、`web-legacy-redirects`、`delivery-pipelines`、`web-privacy-policy`
- Affected code:
  - New:
    - .github/workflows/deploy-web.yml
    - infra/contract/workflows/deploy_web_test.go
    - infra/contract/workflows/deploy_web_upload_behavior_test.go
    - apps/web/src/__tests__/lib/config/api.test.ts
  - Modified:
    - .github/workflows/web-cd.yml
    - .github/workflows/web-ci.yml
    - .github/workflows/release-component.yml
    - apps/web/src/lib/config/api.ts
    - apps/web/src/routes.tsx
    - apps/web/src/__tests__/routes.test.tsx
    - apps/web/src/__tests__/lib/api/client.test.ts
    - openspec/specs/web-legacy-redirects/spec.md
    - apps/web/src/lib/config/privacy-policy.ts
    - apps/web/src/lib/i18n/messages/zh-TW.json
    - apps/web/src/lib/i18n/messages/en.json
    - apps/web/src/lib/i18n/messages/ja.json
    - apps/web/src/lib/i18n/messages/ko.json
    - apps/web/src/__tests__/lib/i18n/privacy-parity.test.ts
    - apps/web/.env.example
    - apps/web/package.json
    - apps/web/CLAUDE.md
    - infra/contract/workflows/web_cd_test.go
    - infra/contract/workflows/web_ci_test.go
    - infra/contract/workflows/action_pinning_rules_test.go
    - infra/contract/workflows/release_lines_test.go
    - infra/contract/workflows/skip_steps_behavior_test.go
    - infra/README.md
    - README.md
    - AGENTS.md
  - Removed:
    - .github/workflows/deploy-pages.yml
    - infra/contract/workflows/deploy_pages_test.go
