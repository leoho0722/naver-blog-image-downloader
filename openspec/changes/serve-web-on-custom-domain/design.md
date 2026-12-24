## Context

- 網站由 `deploy-pages.yml` 建置並部署到 GitHub Pages（`build_type` 是 `workflow`），建置時 `VITE_BASE_PATH` 寫死 `/naver-blog-image-downloader/`。React Router 的 basename 跟著 Vite 的 `base` 走，manifest 內的網址都是相對路徑，所以前端程式不必改。
- 正式 API 的 CORS 來源是 `infra/platform/api-gateway.yaml` 的 `Mappings` 裡的單一字串 `CorsAllowOrigin`，`infra/contract/platform/api_gateway_test.go` 確認它剛好是 `https://leoho0722.github.io`。`infra/README.md` 已寫明：改用自訂網域前，先改正式來源並部署平台，再切換。
- 在 repo 設定 Pages 的自訂網域後，舊網址會立刻開始轉到新網址。`.app` 是瀏覽器強制 HTTPS 的頂級網域，GitHub 簽好憑證之前，新網址完全打不開。
- 正式 S3 bucket 沒有 CORS，下載是瀏覽器直接導向預先簽名的網址，不受來源影響。

## Goals / Non-Goals

**Goals:**

- `https://naver-blog.leoho.app/` 能完成載入、擷取與下載，舊網址會轉到新網址。
- 切換過程的每一步都能退回上一步，而且不放寬成 `*`。

**Non-Goals:**

- 不把 API 掛到自訂網域：使用者看不到 API 網址，`VITE_API_BASE_URL` 與 `VITE_API_STAGE` 不變。
- 不搬離 GitHub Pages，也不使用 Cloudflare 的 proxy、快取或 Pages 服務。
- 不把 GitHub Pages 與 Cloudflare DNS 納入 IaC，延續 `01-manage-all-environments-with-cloudformation` 的 Non-Goals。
- 不搬移舊網址存在瀏覽器裡的偏好設定（主題、語言、看過導覽）：兩個來源的儲存空間互相隔離，內容也能由使用者很快重設。
- 不做零中斷切換：要讓同一份網站同時支援兩種路徑，複雜度不值得。
- 不改測試環境的 CORS，也不改 Python 自帶的 CORS 標頭。

## Decisions

### 網站使用子網域 naver-blog.leoho.app

`leoho.app` 是擁有者的個人名稱，主網域留給其他用途。子網域只需要一筆 `CNAME` 指到 `leoho0722.github.io`。Cloudflare 的 Proxy status 設成 DNS only，讓 GitHub 能檢查 DNS 並簽發憑證。

- 替代方案：使用主網域 `leoho.app`。不採用：整個網域會被單一專案占用。
- workflow 部署不使用 `CNAME` 檔（GitHub 文件載明會忽略），所以網域只設定在 repo 的 Pages 設定，不在 repo 放 `CNAME`。

### 正式 CORS 來源改成自訂網域，切換期間同時允許舊來源

**Supersedes**: restrict-prod-cors-to-github-pages / 正式 CORS 只允許 GitHub Pages 的來源

- 切換期間：`CorsAllowOrigin` 改成 `https://naver-blog.leoho.app`，`Mappings` 另加一個鍵 `CorsTransitionOrigin`（正式是 `https://leoho0722.github.io`，測試是空字串）。`HasFixedCorsOrigin` 成立時，`AllowOrigins` 是這兩個值；不成立時仍只有 `WebOrigin`。
- 切換完成後：刪除 `CorsTransitionOrigin`，`AllowOrigins` 恢復成單一元素。
- 舊決策的理由（不允許任何網站借訪客的瀏覽器讀取 API）仍然成立，只有允許的來源改變。
- 替代方案：把 `CorsAllowOrigin` 改成清單。不採用：`HasFixedCorsOrigin` 以 `Fn::Equals` 和空字串比對，不能比對清單，為了過渡期改掉條件不划算。
- 替代方案：直接換成新來源。不採用：平台部署後到網域切換之間，舊網址的網站會打不到 API，退回時也要先重新部署平台。

### 正式建置的路徑前綴改成根目錄

**Supersedes**: unify-landing-in-apps-web / Vite base path 重新規劃

`deploy-pages.yml` 的 `VITE_BASE_PATH` 改成 `/`，明確寫出來，不依賴 `vite.config.ts` 的預設值，並由看守測試確認。這個檔案不屬於 Web 的部署內容，所以同一個 PR 要把 `apps/web/package.json` 升到 1.11.0，Web CD 才會重新部署。

### 憑證簽好之後才合併網站的 PR

順序是：平台允許兩個來源 → 設定自訂網域 → 等憑證狀態變成 `approved` → 合併網站的 PR。

- 憑證遲遲沒簽好時，清掉自訂網域就能退回，舊的網站內容還在、不必重新部署。
- 代價是憑證簽好後還要等 Web CI 與 Web CD。2026-12-24 的一次實測是 Web CI 51 秒、Web CD 2 分 42 秒。這段期間新網址的首頁載得到，但 JS 與 CSS 會是 404。
- 替代方案：先部署根目錄版本再設定網域。不採用：舊網址會立刻壞掉，憑證沒簽好時也沒有能用的版本可退。

## Implementation Contract

**行為**

- 開啟 `https://naver-blog.leoho.app/` 或任一 SPA 路徑，會載入網站，資源從 `/assets/` 載入。
- 開啟 `https://leoho0722.github.io/naver-blog-image-downloader/<路徑>`，會轉到 `https://naver-blog.leoho.app/<路徑>`。
- 正式 API 的預檢：切換期間對兩個來源都回傳相同值的 `access-control-allow-origin`；完成後只對 `https://naver-blog.leoho.app` 回傳。允許的方法與標頭不變。

**介面**

- `infra/platform/api-gateway.yaml` 的 `Mappings.EnvironmentSettings`：`CorsAllowOrigin` 是正式的長期來源，`CorsTransitionOrigin` 只存在於切換期間。
- `deploy-pages.yml` 的 `Build web app` 步驟：`VITE_BASE_PATH` 是 `/`。

**失敗情況**

- 來源多了路徑、連接埠或結尾斜線：`browserOriginProblem` 讓一致性測試失敗，切換期間兩個值都要檢查。
- 憑證沒有簽好：不合併網站的 PR，照 Migration Plan 退回。

**驗收**

- Dev Container 內 `infra/contract` 的 `go test -race -count=1 ./...` 通過；主機上的 `cfn-lint` 通過。
- 部署後以 `curl` 檢查兩個階段的預檢標頭，並以 Chrome 在新網址完成一次擷取與下載。

**範圍**

- 納入：正式 CORS 來源、正式建置的路徑前綴、相關看守測試與文件、repo homepage。
- 不納入：API 網域、後端程式、前端畫面、測試環境。

## Risks / Trade-offs

- [憑證簽發可能很久，期間新舊網址都打不開] → 先完成 DNS 與 domain 驗證再設定自訂網域，選離峰時段；等 60 分鐘還沒 `approved` 就退回。60 分鐘是人為設定的上限，不是實測值。
- [網域被別人拿去架 GitHub Pages] → 在 GitHub 帳號驗證 `leoho.app`，驗證完成才部署允許新來源的平台版本；TXT 記錄長期保留，不加 `*` 萬用記錄。
- [已加到手機主畫面的舊捷徑會離開原本的 scope，可能顯示瀏覽器列] → 接受，使用者重新加入即可。
- [切換期間多允許一個來源] → 舊來源原本就被允許，風險沒有增加；驗證完成後立刻移除，不設觀察期。

## Migration Plan

1. 擁有者驗證 `leoho.app` 並加上 `CNAME`。
2. 合併平台 PR，Platform CD 部署 1.4.0，確認兩個來源的預檢都通過。
3. 擁有者設定 Pages 的自訂網域，等憑證 `approved`，再開啟 Enforce HTTPS。
4. 合併網站 PR，Web CD 部署 1.11.0，驗證新網址與轉址。
5. 合併收尾 PR，Platform CD 部署 1.4.1，確認舊來源被拒絕。

退回方式：

- 第 3 步失敗：清掉 Pages 的自訂網域，舊網址恢復提供原本的內容。
- 第 4 步失敗：優先往前修正。要退回舊網址時，清掉自訂網域，並以新的 web patch 版號把 `VITE_BASE_PATH` 改回 `/naver-blog-image-downloader/`。
- 第 5 步之後要退回舊網址：先以新的平台版號重新允許舊來源，再做第 4 步的退回。
