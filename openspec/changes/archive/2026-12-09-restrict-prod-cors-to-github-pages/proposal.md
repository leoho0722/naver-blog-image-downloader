## Why

正式 API 目前允許任何網站來源（`*`）從瀏覽器呼叫：任何第三方網頁都能借訪客的瀏覽器呼叫 Python 路由與 AI 路由並讀取結果，而 AI 路由每呼叫一次都會產生模型費用。正式網站只部署在 GitHub Pages；平台發版線（#59，change `04-add-platform-release-line`）已經上線，現在可以只改 API Gateway、由平台線單獨部署，不必動兩個後端（#74）。

## What Changes

- 正式 API 的 CORS 允許來源由 `*` 改成只有 `https://leoho0722.github.io`（GitHub Pages 網站的來源，不含路徑）；允許的方法（`POST`、`OPTIONS`）與標頭（`content-type`、`idempotency-key`）不變。CORS 是整個 API 的設定，Python 路由（`POST /api/photos`）與 AI 路由（`POST /api/photos/agent`）一起套用。
- **BREAKING**（只影響瀏覽器呼叫端）：其他來源的網頁不再得到 CORS 允許，包括本機執行 `pnpm dev`、`pnpm preview` 時直接連正式 API。curl、CI 這類不經瀏覽器的呼叫不受 CORS 影響。
- 本機開發改連測試環境的 API（stack `test-api-gateway`，目前只放行 `http://localhost:4173`），開發伺服器固定用 4173 連接埠；`apps/web/CLAUDE.md`、`infra/README.md` 與根目錄 `README.md` 的「快速開始」寫明做法。
- 平台版號 `infra/platform/VERSION` 由 `1.0.0` 升為 `1.1.0`，合併後由 Platform CD 部署 `prod-api-gateway` 並建立 `platform-v1.1.0`。
- `infra/contract/platform` 的一致性測試改成檢查新的正式來源，並確認來源是單一個、瀏覽器會送出的 HTTPS 來源（不是 `*`，沒有路徑、問號、井號、大寫或帳號密碼）。

盤點結果（2026-12-08 實測）：

- **目前允許的來源**：對正式 API 的 `POST /api/photos/agent` 送預檢，`https://leoho0722.github.io`、`http://localhost:5173`、`https://other.example` 三個來源都得到 `access-control-allow-origin: *`。
- **實際的呼叫端**：GitHub Pages 網站（repo 的 Pages 設定沒有自訂網域，網址是 `https://leoho0722.github.io/naver-blog-image-downloader/`）；本機開發（gitignore 的 `apps/web/.env` 指向正式 API）。測試環境的網頁預覽連的是測試 API，不受影響；行動版 App 已移除，不需相容。
- **後端自帶的 CORS 標頭**：Python 的 `response_builder.py` 在回應寫死 `Access-Control-Allow-Origin: *`，但 API 設定了 CORS 時，API Gateway 會忽略後端回傳的 CORS 標頭（AWS HTTP API CORS 文件），所以只改 API Gateway 就生效。測試環境實測佐證：從不被允許的來源送出不觸發預檢的 POST（`Content-Type: text/plain`），回應沒有 `access-control-allow-origin`；從被允許的來源送出，回應的值是設定的來源而不是 Python 的 `*`。

## Non-Goals (optional)

（寫在 design.md 的 Goals / Non-Goals。）

## Capabilities

### New Capabilities

（無）

### Modified Capabilities

- `backend-ai-photo-parser`: 「The AI route answers cross-origin requests in production」的允許來源由 `*` 改成只有 GitHub Pages 的來源，並補上「Python 路由同樣只允許這個來源」「其他來源不得到允許」與「其他來源不觸發預檢的請求也拿不到允許」三個情境。
- `web-app-foundation`: 「Vite project initialization with React 19 and TypeScript」的本機開發伺服器由 `http://localhost:5173` 改為以 `--port 4173 --strictPort` 固定在 `http://localhost:4173`（測試 API 唯一放行的本機來源）。

## Impact

- 受影響的程式與設定：
  - infra/platform/api-gateway.yaml（`Mappings` 正式環境的 `CorsAllowOrigin` 與相關註解）
  - infra/platform/VERSION
  - infra/contract/platform/api_gateway_test.go
- 受影響的文件：infra/README.md、apps/web/CLAUDE.md、README.md
- 受影響的 AWS 資源：`prod-api-gateway` 的 HTTP API `CorsConfiguration`；CloudFormation 對 `AllowOrigins` 的更新屬於不中斷更新，API 不會重建，網址不變。
- 不動 Python、Go、Web 的程式碼與版號；不動測試環境的 stack。
