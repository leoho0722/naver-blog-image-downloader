## 1. 網域準備

- [x] 1.1 擁有者在 GitHub 個人帳號的 Settings → Pages 驗證 `leoho.app`，並長期保留 Cloudflare 的 TXT 記錄；驗證：GitHub 顯示網域已驗證，`dig +short TXT _github-pages-challenge-leoho0722.leoho.app` 有輸出。
- [x] 1.2 [after: 1.1] 擁有者依決策「網站使用子網域 naver-blog.leoho.app」，在 Cloudflare 新增 `CNAME`：`naver-blog` 指到 `leoho0722.github.io`，Proxy status 是 DNS only，這時還不設定 repo 的 Pages 自訂網域；驗證：`dig +short CNAME naver-blog.leoho.app` 回傳 `leoho0722.github.io.`。

## 2. 平台 PR：同時允許新舊來源

- [x] 2.1 依決策「正式 CORS 來源改成自訂網域，切換期間同時允許舊來源」，讓正式 API 的 `AllowOrigins` 剛好是 `https://naver-blog.leoho.app` 與 `https://leoho0722.github.io`，測試環境仍只有 `WebOrigin`。先改 `infra/contract/platform/api_gateway_test.go`（兩個固定來源都經過 `browserOriginProblem` 檢查，localhost 與第三方來源仍被拒絕），確認測試先失敗，再改 `infra/platform/api-gateway.yaml` 的 `Mappings`、`AllowOrigins` 與註解，並把 `infra/platform/VERSION` 升到 1.4.0；驗證：Dev Container 內 `infra/contract` 的 `go test -race -count=1 ./...` 通過，主機上的 `cfn-lint` 對 `infra/platform/api-gateway.yaml` 沒有錯誤。
- [x] 2.2 [after: 2.1] 讓 `infra/README.md`（環境差異表、一致性檢查說明、CORS 回復程序）與 `apps/web/CLAUDE.md`（本機不能直連正式 API 的說明）寫出切換期間允許的兩個來源；驗證：以 `git grep -n 'leoho0722.github.io' -- infra/README.md apps/web/CLAUDE.md` 逐處檢查內容和模板一致。
- [x] 2.3 [after: 1.1, 2.2] 合併平台 PR 並由 Platform CD 部署 1.4.0，正式 API 接受兩個來源；驗證：`platform-v1.4.0` tag 存在，以 `curl` 對 `/api/photos/agent` 送預檢，兩個來源各自拿到和自己相同的 `access-control-allow-origin`，`https://other.example` 拿不到。

## 3. 網站 PR 與切換

- [x] 3.1 [after: 2.2] 依決策「正式建置的路徑前綴改成根目錄」，完成需求「Vite base path for GitHub Pages root deployment」：`deploy-pages.yml` 的 `Build web app` 步驟使用 `VITE_BASE_PATH: /`，`apps/web/package.json` 升到 1.11.0。先在 `infra/contract/workflows/deploy_pages_test.go` 新增檢查這個值的測試，並標上 `spectra-scenario` 標記，確認測試先失敗再改 workflow；驗證：Dev Container 內 `infra/contract` 的 `go test -race -count=1 ./...` 與主機上的 `actionlint` 通過。PR 先開好，不合併。
- [x] 3.2 [after: 1.1, 1.2, 2.3, 3.1] 擁有者在 repo 的 Settings → Pages 把 Custom domain 設成 `naver-blog.leoho.app`，憑證簽好後開啟 Enforce HTTPS；驗證：`gh api repos/leoho0722/naver-blog-image-downloader/pages` 的 `cname` 是 `naver-blog.leoho.app`、`https_certificate.state` 是 `approved`、`https_enforced` 是 `true`。60 分鐘內沒有 `approved` 就清掉自訂網域，確認舊網址恢復正常後停止切換。
- [x] 3.3 [after: 3.2] 依決策「憑證簽好之後才合併網站的 PR」，合併網站 PR 並由 Web CD 部署 1.11.0；驗證：`web-v1.11.0` tag 存在，`https://naver-blog.leoho.app/` 的 HTML 引用 `/assets/`，引用的 JS 與 CSS 都回傳 200。
- [x] 3.4 [after: 3.3] 確認需求「正式網站以自訂網域提供」、「SPA fallback for direct URL entry on GitHub Pages」與「Home-screen and PWA icons in the HTML shell」在正式環境成立；驗證：以 Chrome 在新網址完成一次一般擷取與下載，開啟 `/intro/mobile`、`/web/app`、`/nonexistent` 得到 spec 寫的頁面，舊網址的首頁與 `/app` 轉到新網址的相同路徑，manifest 與兩個 PNG 圖示回傳 200。
  - spectra-exclude: web-legacy-redirects / Direct URL for a legacy intro path triggers redirect | 只能在部署後的真實環境觀察
  - spectra-exclude: web-legacy-redirects / Direct URL for legacy /web/app triggers redirect | 只能在部署後的真實環境觀察
  - spectra-exclude: web-legacy-redirects / Unknown path renders custom NotFoundPage | 只能在部署後的真實環境觀察
  - spectra-exclude: web-app-foundation / 從自訂網域載入網站 | 只能在部署後的真實環境觀察
  - spectra-exclude: web-app-foundation / 舊網址轉到自訂網域 | 只能在部署後的真實環境觀察
  - spectra-exclude: web-app-foundation / 舊網址轉到自訂網域 / 轉址前後的網址 | 只能在部署後的真實環境觀察
  - spectra-exclude: web-app-foundation / 正式網站的 manifest 網址解析到根目錄 | 只能在部署後的真實環境觀察
- [x] 3.5 [after: 3.4] repo 首頁顯示的網站連結是 `https://naver-blog.leoho.app/`；驗證：`gh repo view --json homepageUrl` 回傳新網址。

## 4. 收尾 PR：移除舊來源

- [x] 4.1 [after: 3.4] 完成需求「The AI route answers cross-origin requests in production」的最終狀態：正式 API 只允許 `https://naver-blog.leoho.app`。先把 `infra/contract/platform/api_gateway_test.go` 改成剛好一個來源，並把 `https://leoho0722.github.io` 加進被拒絕的來源，確認測試先失敗，再刪除 `infra/platform/api-gateway.yaml` 的 `CorsTransitionOrigin`，並把 `infra/platform/VERSION` 升到 1.4.1；驗證：Dev Container 內 `infra/contract` 的 `go test -race -count=1 ./...` 與主機上的 `cfn-lint` 通過。
- [x] 4.2 [after: 4.1] `infra/README.md`、`apps/web/CLAUDE.md` 與模板註解只把 `https://naver-blog.leoho.app` 寫成正式來源，並寫明退回舊網址時要先重新允許舊來源，`prod-api-gateway` 的退回下限只留 `platform-v1.4.0`；驗證：以 `git grep -n 'leoho0722.github.io' -- infra apps/web .github` 逐處檢查，剩下的只有被拒絕的來源、DNS 目標與退回說明。
- [x] 4.3 [after: 4.2] 合併收尾 PR 並由 Platform CD 部署 1.4.1，正式 API 拒絕舊來源；驗證：`platform-v1.4.1` tag 存在，預檢只對 `https://naver-blog.leoho.app` 回傳 `access-control-allow-origin`，再以 Chrome 在新網址完成一次擷取。
  - 2026-12-25 以 curl 對正式 API 實測不預檢的請求：`POST /api/photos`（`text/plain`，內容 `{}`）、`GET /api/jobs/{job_id}` 與 `GET /api/packages/{package_id}`，只有來源 `https://naver-blog.leoho.app` 得到 `access-control-allow-origin`；`https://leoho0722.github.io`、`https://other.example` 與 `http://localhost:5173` 都沒有。
  - spectra-exclude: backend-ai-photo-parser / Refuse other origins without a preflight | 只能在部署後的真實環境觀察
  - spectra-exclude: backend-ai-photo-parser / Refuse other origins without a preflight / Simple POST from a third-party website | 只能在部署後的真實環境觀察
  - spectra-exclude: backend-ai-photo-parser / Allow GitHub Pages to read the resource routes / Origins of a simple GET | 只能在部署後的真實環境觀察
