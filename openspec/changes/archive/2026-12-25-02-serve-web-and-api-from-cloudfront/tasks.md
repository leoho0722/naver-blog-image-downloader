## 1. 前置與 Web 程式

- [x] 1.1 確認前置的兩個 change 都已封存，而且這份 delta spec 和目前的主規格一致；驗證：`spectra list --json` 沒有 `merge-landing-into-downloader-home` 與 `01-add-web-hosting-on-cloudfront`，`spectra validate 02-serve-web-and-api-from-cloudfront` 通過，並逐條比對被修改的需求沒有漏掉主規格後來新增的內容。
- [x] 1.2 [after: 1.1] 依決策「API 使用網站自己的網域」，完成需求「Environment variable configuration」：`VITE_API_BASE_URL` 是 `/` 時請求送到網站自己的網域，`VITE_API_STAGE` 選填，缺少 `VITE_API_BASE_URL` 時丟錯，`.env.example` 與 `apps/web/CLAUDE.md` 說明用法。先新增 `apps/web/src/__tests__/lib/config/api.test.ts`，以 spec 範例表的三種組合與缺值測試，標上 `spectra-scenario` 標記並確認先失敗；驗證：這個測試檔與 `client.test.ts` 通過。
- [x] 1.3 [after: 1.1] 完成需求「Required privacy content topics」：四個語系的隱私政策都說明 CloudFront 與節點的處理地區，`PRIVACY_POLICY_LAST_UPDATED` 改成修改當天。先更新 `privacy-parity.test.ts` 並確認先失敗；驗證：這個測試檔通過，並逐一核對四個語系的意思相同。
- [x] 1.4 [after: 1.1] 依決策「移除所有舊路徑的轉址」，完成需求「React Router v7 routing with two routes」並移除「Legacy URL redirects via React Router Navigate」與「No redirect for deep links that require SPA state」：九個舊路徑都顯示 404 頁面，網址不變，`routes.tsx` 沒有 `LEGACY_PATHS`；`apps/web/CLAUDE.md` 不再說明舊網址的轉址，`openspec/specs/web-legacy-redirects/spec.md` 的 Purpose 改成說明目前的行為（Purpose 封存時不會自動更新）。先把 `routes.test.tsx` 的轉址測試改成以 spec 範例表的九個路徑確認 404 頁面，並為既有的捲回頂端測試標上情境「開啟新頁面時從頂端開始」，標上 `spectra-scenario` 標記並確認先失敗；驗證：這個測試檔通過，而且 `apps/web/src` 除了這個測試，沒有其他地方提到舊路徑。

## 2. 發布流程

- [x] 2.1 [after: 1.2] 依決策「Web CD 改成上傳到 S3」與「先上傳資源，最後才換 index.html，不清除快取」，完成需求「Web CD deploys the website only for a new web version」、「正式網站以同一個網域呼叫 API」的建置檢查與「Vite base path for root deployment」：以 `deploy-web.yml` 取代 `deploy-pages.yml`，行為符合 design 的 Implementation Contract。先以 `infra/contract/workflows/deploy_web_test.go` 取代 `deploy_pages_test.go`，並更新 `web_cd_test.go` 與 `release_lines_test.go`，涵蓋權限、角色、上傳順序、快取、沒有刪除動作、`execute-api` 檢查與上傳失敗時不更換 `index.html`，確認先失敗；`web-ci.yml` 的測試與建置也直接使用 `VITE_API_BASE_URL=/`，不讀 secret，由 `web_ci_test.go` 看守；驗證：Dev Container 內 `infra/contract` 的 `go test -race -count=1 ./...` 與主機的 `actionlint` 通過。
- [x] 2.2 [after: 2.1] 需求「Skipped releases warn when the version declared on main has no tag」、「Release workflows deploy only the latest content of a version」、「Deployment gates decide on one snapshot of main」與「Releases refuse a re-run of only the release」在新的部署目標仍成立：既有測試的情境標記改成新名稱，workflow 的訊息與註解不再提到 GitHub Pages 的部署；驗證：同 2.1 的測試，並以 `git grep -n 'GitHub Pages' -- .github infra/contract` 確認沒有任何地方還說網站由 GitHub Pages 部署。
- [x] 2.3 [after: 1.4, 2.2] `infra/README.md`、`README.md`、`AGENTS.md` 與 `apps/web/CLAUDE.md` 說明新的部署流程、切換與退回步驟、GitHub Pages 已停用，以及不再使用的 secret；`infra/README.md` 移除退回舊網址的做法（路徑前綴與正式 CORS 的說明），repo 裡沒有指到舊網址的網站連結；驗證：逐項對照 design，指令與路徑都存在。
- [x] 2.4 [after: 1.3, 2.3] `apps/web/package.json` 升到 1.13.0；驗證：`apps/web` 的全部 Vitest、格式檢查與型別檢查通過，只因本機缺少 LeoKit 而失敗的項目由 CI 確認。

## 3. 發布與切換

- [x] 3.1 [after: 2.4] 合併 PR 並由 Web CD 部署 1.13.0；驗證：`web-v1.13.0` tag 存在，網站 bucket 有 `index.html` 與 `assets/`，三類檔案的 `Cache-Control` 符合 spec，目前的網域仍提供 GitHub Pages 上的前一版。
  - 2026-12-25 部署後的結果：Web CD 全部成功，`web-v1.13.0` tag 與 Release 已建立；`index.html` 是 `no-cache`，`manifest.webmanifest` 快取 300 秒，JS 是一年期的 `immutable`。
- [x] 3.2 [after: 3.1] 依決策「先發布到 CloudFront，驗證後才切換 DNS」，在切換之前測試新主機；驗證：以 `curl --connect-to` 確認首頁、深層路徑、不存在的檔案與 API 錯誤的回應，再以 Chrome 開啟 distribution 網域完成一次擷取與打包，請求都送到同一個網域的 `/api/`。
  - 2026-12-25 切換前的結果：`/`、`/privacy`、`/app`、`/nonexistent` 都是 200 的 `index.html`，不存在的 `.js` 是 404，API 的錯誤維持 JSON 的 404；以 Chrome 開啟 distribution 網域擷取 23 張照片並打包成功，請求都在同一個網域。
  - 2026-12-25 切換前的基準（同一台電腦各查 20 次不存在的任務，重複使用連線）：直接呼叫 API Gateway 中位數 69 ms，經 CloudFront 中位數 129 ms，每次查詢約多 60 ms。
- [x] 3.3 [after: 3.2] 取得使用者同意後，擁有者把 Cloudflare 的 `naver-blog` CNAME 改成 distribution 網域（DNS only），確認需求「正式網站以自訂網域提供」、「SPA fallback for direct URL entry」與「正式網站以同一個網域呼叫 API」成立；驗證：`dig` 得到 distribution 網域，以 Chrome 完成一次擷取與 ZIP 下載，網路請求沒有 `execute-api`，直接開啟 `/privacy`、`/app`、`/nonexistent` 得到 spec 寫的頁面，並記錄切換前後查詢任務狀態的時間。
  - 2026-12-25 切換後的結果：公開 DNS 都指向 distribution；憑證是 Amazon 簽發的 `*.leoho.app`，驗證通過；首頁的 JS 與 CSS 都從 `/assets/` 以 200 載入；以正式網址擷取 23 張照片並下載 ZIP（23 個檔案，沒有損壞），API 請求都送到 `naver-blog.leoho.app/api/`；`/privacy` 顯示隱私政策，`/app` 與 `/nonexistent` 顯示 `NotFoundPage`。查詢不存在的任務 19 次（重複使用連線），中位數 135 ms；切換前直接呼叫 API Gateway 是 69 ms。
  - spectra-exclude: web-app-foundation / 完成一次擷取與下載 | 只能在部署後的真實環境觀察
  - spectra-exclude: web-app-foundation / 從自訂網域載入網站 | 只能在部署後的真實環境觀察
  - spectra-exclude: web-legacy-redirects / 直接開啟隱私政策 | 只能在部署後的真實環境觀察
  - spectra-exclude: web-legacy-redirects / Unknown path renders custom NotFoundPage | 只能在部署後的真實環境觀察
- [x] 3.4 [after: 3.3] 依決策「切換確認後停用 GitHub Pages，不保留舊網址」，取得使用者同意後，移除 repo 的 GitHub Pages 自訂網域設定並停用 Pages；驗證：查詢 repo 的 Pages 設定得到 404，舊網址的首頁與 `/app` 都回傳 404 而且沒有轉址，`https://naver-blog.leoho.app/` 仍正常開啟並能呼叫 `/api/`。
  - 2026-12-25 停用後的結果：Pages 設定查詢得到 404；舊網址的首頁與 `/app` 都是 404，沒有轉址；正式網站的首頁與 `/privacy` 是 200，`/api/jobs/` 查詢不存在的任務回傳 JSON 的 404。
  - spectra-exclude: web-app-foundation / 舊網址不再提供網站 | 只能在部署後的真實環境觀察
- [x] 3.5 [after: 3.4] 取得使用者同意後，刪除 repo 的 `VITE_API_BASE_URL` 與 `VITE_API_STAGE` secret；驗證：`gh secret list` 沒有這兩個名稱，而且沒有任何 workflow 引用它們。
  - 2026-12-25 刪除後的結果：`gh secret list` 已沒有這兩個名稱，`.github/` 裡沒有 `secrets.VITE_API` 的引用。
