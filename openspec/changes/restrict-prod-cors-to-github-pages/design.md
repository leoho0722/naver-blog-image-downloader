## Context

正式 API（stack `prod-api-gateway`，模板 `infra/platform/api-gateway.yaml`）由 API Gateway 處理 CORS。模板以 `Mappings` 的 `EnvironmentSettings` 存放兩個環境不同的固定值，正式環境的 `CorsAllowOrigin` 目前是 `"*"`，條件 `HasFixedCorsOrigin` 成立時 `AllowOrigins` 取這個值；測試環境的來源則來自受保護參數 `WebOrigin`。這個結構來自 change `01-manage-all-environments-with-cloudformation` 的決策「條件以功能命名」：正式的來源、方法與標頭寫在以 `Environment` 為鍵的 `Mappings`，測試的來源取自受保護參數 `WebOrigin`，兩者都沒有時不設 CORS。`infra/README.md` 的差異清單也已寫明收斂做法：「正式要限定來源時，改 `infra/platform/api-gateway.yaml` 的 `Mappings`（bump 平台版號）」。

2026-12-08 盤點的現況：

- 對正式 API 送預檢，`https://leoho0722.github.io`、`http://localhost:5173`、`https://other.example` 都得到 `access-control-allow-origin: *`、`access-control-allow-methods: OPTIONS,POST`、`access-control-allow-headers: content-type,idempotency-key`。
- GitHub Pages 的設定沒有自訂網域（`cname` 為空），網址是 `https://leoho0722.github.io/naver-blog-image-downloader/`，來源是 `https://leoho0722.github.io`。
- 本機的 `apps/web/.env`（gitignore）指向正式 API，所以本機 `pnpm dev`（預設 5173 連接埠）與 `pnpm preview`（預設 4173 連接埠）都從瀏覽器直接呼叫正式 API。
- 測試環境的 `test-api-gateway` 仍存在（`CREATE_COMPLETE`），CORS 只放行 `http://localhost:4173`，方法 `POST`，標頭 `content-type`、`idempotency-key`。
- Python 的 `apps/backend/src/response_builder.py` 在每個回應寫死 `Access-Control-Allow-Origin: *`。AWS 的 HTTP API CORS 文件寫明：API 設定了 CORS 時，API Gateway 會忽略後端整合回傳的 CORS 標頭；預檢由 API Gateway 直接回應（模板沒有 `OPTIONS` 路由），不會呼叫函式。
- CloudFormation 的 `AWS::ApiGatewayV2::Api` 文件寫明 `CorsConfiguration` 與其中的 `AllowOrigins` 屬於「不中斷更新」，API 不會被取代，API ID 與網址不變。

平台發版線由 change `04-add-platform-release-line` 建立，`platform-v1.0.0` 已在 2026-12-08 發布。該 change 的 Non-Goals「不改 API Gateway 的任何資源、路由、CORS 或節流設定」只限定它自己的範圍，不妨礙這次修改。

## Goals / Non-Goals

**Goals:**

- 正式 API 的 CORS 只允許 GitHub Pages 的來源 `https://leoho0722.github.io`，Python 路由與 AI 路由一起套用；方法與標頭維持現狀。
- 本機開發有明確、寫進文件的做法：改連測試環境的 API。
- 一致性測試固定正式的來源，日後誤改回 `*` 或改錯來源時 Platform CI 會失敗。
- 由平台發版線單獨部署（`infra/platform/VERSION` 升為 `1.1.0`），不動兩個後端的版號。

**Non-Goals:**

- 不把 CORS 當成存取控制：CORS 只讓瀏覽器擋下「讀取回應」，不擋請求本身；curl 等非瀏覽器呼叫照樣能呼叫正式 API。AI 路由的費用保護仍靠既有的節流（每秒 2 個請求、突發 5 個）。不加 API 金鑰、WAF 或使用者驗證。
- 不改 Python `response_builder.py` 自帶的 CORS 標頭：API Gateway 會忽略它，在正式環境不生效。要清掉它是 Python 發版線的另一個變更。
- 不改測試環境：`test-api-gateway` 與 `test-photo-resources` 的 `WebOrigin` 維持 `http://localhost:4173`，不重新部署測試 stack。
- 不改 Web 的程式碼、`VITE_API_BASE_URL`／`VITE_API_STAGE` secret 與 GitHub Pages 的部署流程，延續 change `01-manage-all-environments-with-cloudformation` 的 Non-Goals「把 GitHub Pages 納入 IaC，或改變 Web 的建置與 Pages 部署流程」。
- 不加 Vite 開發伺服器的 proxy，也不放行 localhost 來源（見 Decisions）。
- 不改 S3 bucket 的 CORS：正式 bucket 沒有 CORS，下載是瀏覽器直接導向預先簽名的網址，不受 CORS 管。
- 不設定 `MaxAge`、`AllowCredentials`、`ExposeHeaders`。
- 不決定測試環境是否保留或拆除；但這次之後本機開發依賴它（見 Risks）。

## Decisions

### 正式 CORS 只允許 GitHub Pages 的來源

把 `Mappings` 的 `EnvironmentSettings.prod.CorsAllowOrigin` 由 `"*"` 改成 `"https://leoho0722.github.io"`（協定加主機，不含路徑與結尾斜線，與瀏覽器送出的 `Origin` 標頭完全相同）。`HasFixedCorsOrigin`、`HasCorsOrigin` 與 `CorsConfiguration` 的組法都不變，`AllowOrigins` 仍是單一元素的清單，方法（`POST`、`OPTIONS`）與標頭（`content-type`、`idempotency-key`）不變。這沿用 `01-manage-all-environments-with-cloudformation` 的決策「條件以功能命名」：正式的固定值寫在 `Mappings`，只改值、不改結構。

- 來源是公開的資訊（repo 的 homepage 就是這個網址），所以直接寫在模板；測試的 `WebOrigin` 是受保護值的理由不適用於正式。
- 替代方案：維持 `*`（不採用：任何網站都能借訪客的瀏覽器呼叫並讀取結果，這正是 #74 要收掉的）。

### 本機開發改連測試環境的 API

2026-12-08 使用者決定：本機開發改呼叫測試環境的 API Gateway，正式 API 不為本機放行。

- 測試 API 目前只放行 `http://localhost:4173`，所以本機要用 4173 連接埠：`pnpm preview --port 4173 --strictPort`（`vite preview` 的預設連接埠就是 4173），或 `pnpm dev --port 4173 --strictPort`（`vite dev` 預設是 5173，必須指定）。`--strictPort` 讓連接埠被占用時直接失敗，不會悄悄換到別的連接埠、再被 CORS 擋下。
- 本機的 `apps/web/.env` 改填測試 API：`VITE_API_BASE_URL` 是 `https://<測試 API ID>.execute-api.ap-northeast-1.amazonaws.com`，`VITE_API_STAGE` 是 `test`。測試 API ID 只從 `test-api-gateway` 的 Outputs 取得，不寫進 repo、PR 或公開的 log（沿用 `infra/README.md`「以 Web 預覽連到測試 API」的規則）。
- 文件：`apps/web/CLAUDE.md` 的開發指令與環境變數說明寫明這個做法；`infra/README.md` 的「以 Web 預覽連到測試 API」補上「正式 API 只允許 GitHub Pages，本機一律連測試 API」。
- 替代方案：Vite 開發伺服器加 proxy 讓本機照樣連正式 API（不採用：要改 Web 程式與 Web 版號，橫跨平台與 Web 兩條發版線，而且本機開發會繼續產生正式環境的流量與模型費用）；正式再放行 `http://localhost:5173` 與 `http://localhost:4173`（不採用：與 #74 的「只留 GitHub Pages」不一致，任何人在自己電腦的 localhost 跑的網頁都能呼叫正式 API）。

### 只改 API Gateway，不改後端自帶的 CORS 標頭

API 設定了 CORS 時，API Gateway 會忽略後端整合回傳的 CORS 標頭（AWS HTTP API CORS 文件），所以 Python 回應裡的 `Access-Control-Allow-Origin: *` 在正式環境不會送到瀏覽器；Go 本來就不輸出 CORS 標頭。只改 API Gateway 就能讓兩條路由都只允許 GitHub Pages，不必動 Python 或 Go 的程式與版號。

- 替代方案：同時把 Python 的標頭改成 GitHub Pages 的來源（不採用：在正式環境沒有效果，卻要多一條 Python 發版線的部署；要清理可另開變更）。

### 平台版號升為 1.1.0，以單一 PR 部署

`infra/platform/VERSION` 由 `1.0.0` 升為 `1.1.0`（minor）：這是 API 對外行為的變更（其他來源的瀏覽器呼叫會被擋下），不是修正。

- 不需要拆成兩個 PR：change `04-add-platform-release-line` 的決策「Platform CD 接在 Platform CI 之後並自成 concurrency group」記錄的部署順序規則，只要求「需要程式配合的路由或整合變更」先發布提供方。這次 Python、Go 與 Web 的程式都不用配合（Web 的來源本來就是 GitHub Pages），所以模板、測試、文件與版號放在同一個 PR。
- `apps/web/CLAUDE.md` 在 `apps/web/**` 底下，合併後 Deploy Pages 與 Web CI 也會執行：Deploy Pages 以相同的程式重建並重新部署 Pages（內容不變）；Web CD 因 `apps/web/package.json` 的版號沒變而略過。只改文件，不 bump Web 版號。

### 一致性測試固定正式的來源

`infra/contract/platform` 的 API Gateway 測試把正式來源的期望值由 `*` 改成 `https://leoho0722.github.io`，並確認 `AllowOrigins` 剛好只有這一個來源、不是 `*`、是 `https://` 開頭、沒有路徑與結尾斜線。對應 spec 情境的測試以 `spectra-scenario:` 註解標出情境名稱。實際的預檢回應（得到或沒得到 `access-control-allow-origin`）是 API Gateway 的行為，模板測試只能檢查設定，真實回應在部署後以 curl 與瀏覽器驗收。

## Implementation Contract

**行為（部署後可觀察）**

- 從 `https://leoho0722.github.io` 對正式 API 的 `POST /api/photos` 或 `POST /api/photos/agent` 送預檢：回應 HTTP 204，`access-control-allow-origin` 是 `https://leoho0722.github.io`，`access-control-allow-methods` 是 `OPTIONS,POST`，`access-control-allow-headers` 是 `content-type,idempotency-key`；Python 與 Go 函式都不會被呼叫。
- 從其他來源（例如 `http://localhost:5173`、`http://localhost:4173`、`https://other.example`）送同樣的預檢：回應沒有 `access-control-allow-origin` 標頭，瀏覽器不會送出後續的 `POST`。
- GitHub Pages 網站的 Python 模式照常可以取得照片清單，瀏覽器 console 沒有 CORS 錯誤。
- 本機依文件把 `apps/web/.env` 指向測試 API，並以 `pnpm dev --port 4173 --strictPort` 或 `pnpm preview --port 4173 --strictPort` 啟動時，可以完成照片查詢。

**介面與資料形狀**

- `infra/platform/api-gateway.yaml`：`Mappings.EnvironmentSettings.prod.CorsAllowOrigin` 是字串 `https://leoho0722.github.io`；`prod` 列的 `CorsAllowMethods`、`CorsAllowHeaders`、`test` 列的所有值、`Conditions` 與 `HttpApi.CorsConfiguration` 的組法都不變。描述正式 CORS 的註解改成「只允許 GitHub Pages 的來源」，並說明本機開發改連測試 API。
- `infra/platform/VERSION` 的第一行是 `1.1.0`。
- 正式 HTTP API 的 `CorsConfiguration` 仍只有 `AllowOrigins`、`AllowMethods`、`AllowHeaders` 三項。

**失敗模式**

- 來源寫錯（例如多了結尾斜線、寫成 `http://`、帶上 `/naver-blog-image-downloader` 路徑）：一致性測試失敗，Platform CI 不通過，無法合併。
- 部署後 GitHub Pages 網站被 CORS 擋下：依 `infra/README.md`「平台的緊急回復」取 `platform-v1.0.0` 的模板更新 `prod-api-gateway`，再以 revert 加 bump 版號（`1.1.1`，比最新的 `platform-v1.1.0` 更新）讓 `main` 跟上。
- Platform CD 部署失敗：CloudFormation 自動回滾，正式 API 維持 `*`，不建立 tag；處理方式依 `infra/README.md`「Platform CI 與 Platform CD」的「更新失敗不發版」。

**驗收**

- `infra/contract` 執行 `go test -race -count=1 . ./platform` 通過（Platform CI 的同一組測試），Infra CI 的 `./...` 也通過。
- `cfn-lint` 檢查 `infra/platform/api-gateway.yaml` 沒有錯誤。
- 合併後 Platform CD 成功，`platform-v1.1.0` 的 tag 與 Release 建立；部署後正式 API 仍在原本的網址回應（API ID 沒有改變，代表 API 沒有被取代）。
- 部署後以 curl 送上面兩種預檢，結果符合「行為」；以 Claude in Chrome 在 GitHub Pages 網站用 Python 模式查詢一篇文章，確認取得照片且 console 沒有 CORS 錯誤。

**範圍**

- 範圍內：`infra/platform/api-gateway.yaml` 的正式來源與註解、`infra/platform/VERSION`、`infra/contract/platform/api_gateway_test.go`、`infra/README.md`、`apps/web/CLAUDE.md`、本機 `apps/web/.env`（gitignore，不進 repo）、合併後的部署與驗收。
- 範圍外：Python、Go、Web 的程式碼與版號；測試環境的 stack；S3 bucket 的 CORS；API 金鑰或其他存取控制。

## Risks / Trade-offs

- [GitHub Pages 的來源由帳號下所有 Pages 網站共用：`https://leoho0722.github.io` 底下的其他 repo 網站也算同一個來源] → 那些網站都由同一位擁有者控制，可以接受；CORS 無法以路徑區分。
- [Pages 改用自訂網域，或 GitHub 帳號改名，來源就會改變，正式網站會被擋] → `infra/README.md` 的差異清單寫明：改網域或帳號名稱之前，先改 `Mappings` 的正式來源並 bump 平台版號，部署完成後再切換。只改 repo 名稱不影響來源（路徑不屬於來源）。
- [本機開發依賴測試環境：測試環境拆除後，本機沒有瀏覽器可以呼叫的 API] → 拆除測試環境前要先決定本機的替代做法（重建測試環境或另開變更加 proxy）；這點寫進 `infra/README.md`。
- [CORS 只擋讀取回應，不擋請求：第三方網站仍可用表單這類「簡單請求」送出 POST 觸發函式，只是讀不到結果] → 這是現有行為，這次不處理；費用保護仍靠 AI 路由的節流。
- [本機只能用 4173 連接埠] → 文件寫明 `--strictPort`，連接埠被占用時直接失敗而不是悄悄換連接埠。

## Migration Plan

1. 合併前（建議）：本機的 `apps/web/.env` 改填測試 API，並以 4173 連接埠確認本機可以查詢照片。這一步不進 repo。
2. 一個 PR 包含模板、測試、文件與 `infra/platform/VERSION` 的 `1.1.0`；Platform CI 與 Infra CI 通過後合併。
3. 合併後 Platform CI 觸發 Platform CD，更新 `prod-api-gateway`（只修改 `HttpApi` 的 `CorsConfiguration`），建立 `platform-v1.1.0` 的 tag 與 Release。
4. 部署後驗收：curl 預檢（GitHub Pages 來源與其他來源各一次，兩條路由），以及在 GitHub Pages 網站以 Python 模式實際查詢。
5. 回復：GitHub Pages 網站被擋時，依 `infra/README.md`「平台的緊急回復」取 `platform-v1.0.0` 的模板與參數檔更新 `prod-api-gateway`，之後 revert 並把 `infra/platform/VERSION` 改成 `1.1.1`，經 PR 由 Platform CD 部署。
