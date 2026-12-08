## Why

PR #82（#74）把正式 API 的 CORS 限縮成只允許 `https://leoho0722.github.io` 之後，合併後的 `/spectra-review` 與 `/spectra-verify` 找出 `infra/contract/platform` 一致性測試的兩個空隙。依當時的合併門檻（只修會讓部署出錯、或照文件操作會出事的問題），這兩項沒有在封存 PR #83 處理，集中到 #84：

1. **來源格式檢查放過帶連接埠的寫法**：`browserOriginProblem` 會讓 `https://leoho0722.github.io:443`、`https://leoho0722.github.io:`（空連接埠）與 `https://:443`（只有連接埠、沒有主機名稱）通過（2026-12-09 以 Go 1.27.4 的 `net/url` 實測：三者的 `Host` 都不是空字串、全小寫、沒有路徑，而且整串剛好等於「`https://` 加 `Host`」）。瀏覽器送出的 `Origin` 不帶預設的 `:443`，模板的 `CorsAllowOrigin` 與常數 `prodCorsOrigin` 被一起改成這種寫法時，CI 會通過，GitHub Pages 網站卻會被自己的 API 擋下。
2. **spec 範例的來源沒有出現在斷言裡**：`backend-ai-photo-parser` 的範例「Origins the production API refuses」列出 `http://localhost:5173`、`http://localhost:4173`、`https://other.example`，但 `TestAPIGatewayProductionCorsRefusesOtherOrigins` 只以「`AllowOrigins` 剛好只有 GitHub Pages」在邏輯上排除它們，這三個值只寫在註解；額外傳入的網頁來源也只用假的 `https://web.example.test`，沒有用測試環境實際的值。

兩項都不影響目前的部署結果：正式來源已由 `platform-v1.1.0` 部署並驗收。現在處理的原因是 #83 已合併（#84 的前置條件已滿足）、原 change 的脈絡還新；而 roadmap 下一步 #60（照片 bucket 拆成獨立 stack）有一段期間要暫停會觸發部署的合併，先把這個小 PR 合併掉。

## What Changes

- **`browserOriginProblem` 擋下連接埠**：「缺少主機名稱」改以 `parsed.Hostname() == ""` 判斷（`https://:443` 會被擋下）；新增一項檢查，`parsed.Host != parsed.Hostname()` 時（帶任何連接埠，包括空連接埠）回傳白話原因，說明瀏覽器送出的 HTTPS 來源不帶預設的 `:443`、寫上連接埠就對不上。函式上方的註解同步改寫（目前寫「有連接埠時再加連接埠」，改成說明正式來源不帶連接埠）。
- **`TestBrowserOriginProblem` 補三個不合格的案例**：`https://leoho0722.github.io:443`、`https://leoho0722.github.io:`、`https://:443`。
- **`TestAPIGatewayProductionCorsRefusesOtherOrigins` 把範例的來源寫進斷言**：
  - 第二部分的每個案例，逐一斷言 `http://localhost:5173`、`http://localhost:4173`、`https://other.example` 不在正式 API 的 `AllowOrigins`。
  - 新增一個以 `WebOrigin: http://localhost:4173`（測試 stack 實際使用的值）傳入的案例，確認正式環境的 `AllowOrigins` 仍然只有 `prodCorsOrigin`；原本用 `fakeWebOrigin` 的案例保留。
  - 測試上方的註解與共用的失敗原因 `why`，把「帶連接埠」列進不合格的寫法，並把「三個來源只寫在註解」的說法改成實際斷言的描述。
- **不升版**：只改 `infra/contract/platform` 的一致性測試，模板、參數檔與 `infra/platform/VERSION` 都不變。
- **合併門檻**：範圍就是 #84 列的四個勾選項。PR 的 AI 審查或 `/spectra-review` 再提出的看守加強、覆蓋補強，一律記進 #81，不在這個 change 處理（沿用 change `04-add-platform-release-line` 的決策「PR #78 的合併門檻」的做法）。
- **實作與封存放在同一個 PR**：這個 change 沒有部署、也沒有部署後的驗收，`/spectra-verify` 在合併前就能跑完，所以合併前完成封存，不另開封存 PR。

## Non-Goals

- 不改模板 `infra/platform/api-gateway.yaml`、參數檔與平台版號，不重新部署 `prod-api-gateway`，也不改測試環境的 stack。
- 不換掉其他測試的 `fakeWebOrigin`：`TestAPIGatewayProductionApi`、`TestAPIGatewayTestEnvironmentApi`、`TestAPIGatewayOmitsCorsWithoutWebOrigin`、`TestAPIGatewayConditionsFollowEnvironment` 用它確認「有給網頁來源時才設 CORS」，和真實的值無關，照舊使用。
- 不以真實的預檢請求驗證：實際回應是 API Gateway 的行為，已在 #82 部署後以 curl 與瀏覽器驗收；這次只加強模板層的檢查。
- 不處理 #81 的 CI 看守與維運文件項目，也不新增 #84 以外的來源格式規則（例如 IDN、IP 位址）。

## Impact

- Affected specs: none
- Affected code:
  - New: (none)
  - Modified: infra/contract/platform/api_gateway_test.go
  - Removed: (none)
- Compatibility: no capability-level observable behavior changes。正式 API 的 CORS 設定與行為不變；只有一致性測試變嚴格，帶連接埠的正式來源從此會讓 CI 失敗。
- CI 與部署：PR 上會執行 Infra CI、Platform CI 與 Backend Go CI（三者都監聽 `infra/contract/platform`）。合併後 Platform CD 與 Backend Go CD 會接著執行，因 `platform-v1.1.0` 與 `backend-go-v1.0.1` 已存在而略過，不部署任何 stack。
