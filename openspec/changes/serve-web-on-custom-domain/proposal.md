## Why

網站目前的網址是 `https://leoho0722.github.io/naver-blog-image-downloader/`，又長又綁著 GitHub 帳號與 repo 名稱。擁有者已買下 `leoho.app`，要讓網站改用 `https://naver-blog.leoho.app/`。正式 API 只接受 GitHub Pages 的來源，網站的檔案路徑也寫死 repo 名稱，不先調整就切換網域，網站會無法使用。

## What Changes

- 網站的正式網址改成 `https://naver-blog.leoho.app/`，仍由 GitHub Pages 提供；舊網址由 GitHub Pages 轉到新網址。
- 正式網站的路徑前綴由 `/naver-blog-image-downloader/` 改成根目錄 `/`。
- 正式 API 允許的 CORS 來源由 `https://leoho0722.github.io` 換成 `https://naver-blog.leoho.app`。切換期間兩個來源同時允許，驗證完成後移除舊來源。
- **BREAKING**：切換完成後，從 `https://leoho0722.github.io` 發出的瀏覽器請求讀不到正式 API 的回應。

## Capabilities

### New Capabilities

（無）

### Modified Capabilities

- `backend-ai-photo-parser`：正式 API 唯一允許的 CORS 來源改成 `https://naver-blog.leoho.app`。
- `web-app-foundation`：新增正式網址的需求；正式建置的路徑前綴改成 `/`；manifest 的說明跟著改。
- `web-legacy-redirects`：直接輸入網址的情境改用新網址。

## Impact

- Affected specs: `backend-ai-photo-parser`、`web-app-foundation`、`web-legacy-redirects`
- Affected code:
  - Modified:
    - infra/platform/api-gateway.yaml
    - infra/platform/VERSION
    - infra/contract/platform/api_gateway_test.go
    - infra/contract/workflows/deploy_pages_test.go
    - infra/README.md
    - .github/workflows/deploy-pages.yml
    - apps/web/package.json
    - apps/web/CLAUDE.md
  - New: （無）
  - Removed: （無）
- 版號：platform 先升 1.4.0（加入新來源）、再升 1.4.1（移除舊來源）；web 升 1.11.0。backend 與 backend-go 不動。
- repo 以外的設定（由擁有者操作）：Cloudflare 的 DNS 記錄、GitHub 帳號的 domain 驗證、repo 的 Pages 自訂網域與 Enforce HTTPS。
- 使用者影響：切換時網站會短暫中斷；存在瀏覽器裡的主題、語言與「看過導覽」不會帶到新網址。
