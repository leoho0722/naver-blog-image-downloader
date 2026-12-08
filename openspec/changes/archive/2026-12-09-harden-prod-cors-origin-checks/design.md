## Context

change `restrict-prod-cors-to-github-pages`（已封存，PR #82、#83）把正式 API 的 CORS 由 `*` 改成只允許 `https://leoho0722.github.io`，並在 `infra/contract/platform/api_gateway_test.go` 加上兩層看守：

- 純函式 `browserOriginProblem` 以 `net/url` 解析來源，要求剛好是「小寫的 `https://` 加全小寫的主機」，不依賴期望值常數 `prodCorsOrigin`，所以模板與常數被一起改錯時仍會失敗（決策「一致性測試固定正式的來源」）。它的表格測試是 `TestBrowserOriginProblem`。
- `TestAPIGatewayProductionCorsRefusesOtherOrigins`（標了 `spectra-scenario: backend-ai-photo-parser / Refuse other origins in production` 與範例「Origins the production API refuses」）先檢查 `Mappings` 的正式固定來源，再檢查套用參數後的 `CorsConfiguration.AllowOrigins` 剛好只有 `prodCorsOrigin`；第二部分有兩個案例：沒有傳入網頁來源、額外傳入 `fakeWebOrigin`（`https://web.example.test`）。

封存時的後續事項（`openspec/changes/archive/2026-12-09-restrict-prod-cors-to-github-pages/design.md` 的「後續事項」，issue #84）指出兩個空隙：`browserOriginProblem` 放過帶連接埠的寫法；spec 範例的三個來源沒有出現在斷言裡。2026-12-09 以 Go 1.27.4 實測 `net/url` 對相關寫法的解析：

| 來源 | `Host` | `Hostname()` | 目前的檢查 |
| ---- | ------ | ------------ | ---------- |
| `https://leoho0722.github.io` | `leoho0722.github.io` | `leoho0722.github.io` | 合格（正確） |
| `https://leoho0722.github.io:443` | `leoho0722.github.io:443` | `leoho0722.github.io` | 合格（應不合格） |
| `https://leoho0722.github.io:` | `leoho0722.github.io:` | `leoho0722.github.io` | 合格（應不合格） |
| `https://:443` | `:443` | （空字串） | 合格（應不合格） |
| `https://` | （空字串） | （空字串） | 不合格（正確） |

這份 design 用來固定檢查的寫法、失敗訊息與合併門檻，避免實作或 PR 審查時把範圍擴大。這個 change 不改任何 capability 層級的可觀察行為：正式 API 的 CORS 設定與回應都不變。

## Goals / Non-Goals

**Goals:**

- 帶連接埠（包括空連接埠）或只有連接埠沒有主機名稱的正式來源，讓 `browserOriginProblem` 判定不合格，`TestBrowserOriginProblem` 有對應的案例。
- spec 範例「Origins the production API refuses」的三個來源以字面值寫進 `TestAPIGatewayProductionCorsRefusesOtherOrigins`，逐一斷言不在正式 API 的 `AllowOrigins`。
- 以測試 stack 實際使用的 `WebOrigin`（`http://localhost:4173`）傳入正式環境，確認正式的 `AllowOrigins` 仍只有固定來源。

**Non-Goals:**

- 不改模板、參數檔、平台版號，不部署；不改測試環境。
- 不換掉其他測試的 `fakeWebOrigin`（它們只確認「有給網頁來源時才設 CORS」）。
- 不新增 #84 以外的來源格式規則（例如 IDN、IP 位址），不處理 #81 的項目。

## Decisions

### 以 `Hostname()` 與 `Host` 比對判斷主機與連接埠

「缺少主機名稱」由 `parsed.Host == ""` 改成 `parsed.Hostname() == ""`；接著新增「`parsed.Host != parsed.Hostname()` 就不合格」的檢查，放在缺少主機名稱之後、主機大小寫檢查之前，原因寫成白話：瀏覽器送出的 HTTPS 來源不寫預設的 `:443`，模板寫上連接埠就永遠對不上，GitHub Pages 網站會被擋下。檢查順序讓 `https://:443` 回報「缺少主機名稱」，`https://leoho0722.github.io:443` 與 `https://leoho0722.github.io:` 回報連接埠的原因。

- 替代方案：判斷 `parsed.Port() != ""`。不採用：空連接埠（`https://leoho0722.github.io:`）的 `Port()` 是空字串，會漏掉。
- 替代方案：以字串比對 `:` 或正規表示式。不採用：函式其餘檢查都建立在 `net/url` 的解析結果上，混用字串規則容易和解析結果不一致。

### 被拒絕的來源以字面值寫在測試裡，每個案例都逐一斷言

`TestAPIGatewayProductionCorsRefusesOtherOrigins` 內定義一份清單，剛好是 spec 範例的三個來源：`http://localhost:5173`（本機 `pnpm dev` 的預設連接埠）、`http://localhost:4173`（本機預覽與開發；本機改連測試 API）、`https://other.example`（第三方網站），每個元素各自以註解寫出它代表的情境。第二部分的每個案例在既有的「剛好只有 `prodCorsOrigin`」斷言之外，逐一檢查清單裡的來源不在 `AllowOrigins`，失敗訊息寫出是哪個來源、哪個案例。

- 替代方案：只保留「剛好只有一個來源」的斷言，靠邏輯排除。不採用：這正是 #84 指出的空隙，spec 範例的值沒有出現在任何斷言裡，範例改了也不會有測試跟著變。

### 新增以 `http://localhost:4173` 傳入的案例，保留 `fakeWebOrigin` 的案例

第二部分的案例由兩個變成三個：沒有傳入網頁來源、額外傳入 `fakeWebOrigin`、額外傳入測試 stack 實際的 `WebOrigin` `http://localhost:4173`。這個值寫成具名常數並以註解指向 `infra/README.md` 的參數表（測試 stack 的 `WebOrigin` 就是這個值）。

- 替代方案：把 `fakeWebOrigin` 案例換成 `http://localhost:4173`。不採用：兩個案例檢查的東西不同，假的來源確認「任何額外傳入的值都不會進正式清單」，真實的值確認「最可能被誤傳進正式環境的那個值」也不會。

### 合併門檻：#84 的四個勾選項做完就停

沿用 change `04-add-platform-release-line` 的決策「PR #78 的合併門檻」的做法，並在這個 change 開始前就定好：

- 範圍就是 #84 的四個勾選項（上面三個決策涵蓋）。
- PR 的 AI 審查、`/spectra-review` 或 `/spectra-verify` 提出的問題，只有「讓這次改的測試判斷錯誤（該失敗卻通過、該通過卻失敗）」或「讓 CI 失敗」的會在這個 PR 修正。
- 其他看守加強、覆蓋補強、訊息細節，一律記進 #81 的清單（在討論串回覆「移到 #81」後 resolve），不在這個 PR 逐輪修正。

### 實作與封存放在同一個 PR

change `restrict-prod-cors-to-github-pages` 分成實作 PR（#82）與封存 PR（#83），是因為要等 Platform CD 部署 `platform-v1.1.0` 並以 curl 與瀏覽器驗收之後才能封存。這個 change 不部署、沒有部署後的驗收，`/spectra-verify` 在合併前就能完成，所以在同一個 PR 內完成實作、驗證與 `/spectra-archive`。

## Implementation Contract

**範圍內**：只修改 `infra/contract/platform/api_gateway_test.go` 的 `browserOriginProblem`、`TestBrowserOriginProblem`、`TestAPIGatewayProductionCorsRefusesOtherOrigins`（含函式上方註解與共用的失敗原因 `why`），以及為了新案例新增的具名常數；另外是這個 change 自己的 `openspec/` 檔案與封存。

**範圍外**：`infra/platform/api-gateway.yaml`、`infra/params/`、`infra/platform/VERSION`、其他測試檔與其他測試函式、任何 workflow。

**可觀察的結果**（在 `infra/contract` 目錄執行）：

- `go test -race -count=1 . ./platform`（Platform CI 的指令）與 `go test -race -count=1 ./...`（Infra CI 的指令）全部通過；`go vet ./...` 沒有輸出問題；`gofmt -l .` 沒有列出任何檔案。
- `TestBrowserOriginProblem` 有 `https://leoho0722.github.io:443`、`https://leoho0722.github.io:`、`https://:443` 三個 `wantOK: false` 的案例；改 `browserOriginProblem` 之前先加案例並執行，三個新案例失敗（測試先失敗、證明它真的會抓到問題），改完後通過。
- `browserOriginProblem("https://:443")` 回傳「缺少主機名稱」的原因；`browserOriginProblem("https://leoho0722.github.io:443")` 與 `browserOriginProblem("https://leoho0722.github.io:")` 回傳提到連接埠的原因；`browserOriginProblem("https://leoho0722.github.io")` 仍回傳空字串。
- `go test -run 'TestAPIGatewayProductionCorsRefusesOtherOrigins' -v ./platform` 列出三個子測試（沒有傳入網頁來源、額外傳入 `fakeWebOrigin`、額外傳入 `http://localhost:4173`），全部通過。

**反向驗證（暫時修改，驗證後還原）**：

- 把模板 `Mappings` 的正式 `CorsAllowOrigin` 與常數 `prodCorsOrigin` 一起改成 `https://leoho0722.github.io:443`：`TestAPIGatewayProductionCorsRefusesOtherOrigins` 失敗，訊息含連接埠的原因。
- 把兩者一起改成 `http://localhost:4173`：同一個測試失敗，訊息除了格式問題，也指出 `http://localhost:4173` 出現在正式 API 的 `AllowOrigins`。
- 還原後 `git diff --stat infra/platform` 沒有任何輸出，測試全部通過。

**不變的行為**：capability 層級的可觀察行為不變；正式與測試 API 的 CORS 設定、回應都不變，`openspec/specs/` 不修改。

## Risks / Trade-offs

- [以 IP 位址寫的 IPv6 主機（例如 `https://[::1]`）也會因 `Host` 帶方括號而被判定不合格，原因寫的是連接埠] → 正式來源是 GitHub Pages 的網域，IP 位址本來就不是合格的正式來源；不為它另寫訊息。
- [清單裡的三個來源與 spec 範例日後不同步] → 測試已標 `spectra-scenario` 指向該範例；之後改範例的 change 要一起改清單。
- [PR 的 AI 審查逐輪提出新的看守加強，範圍擴大] → 依決策「合併門檻：#84 的四個勾選項做完就停」，只修讓測試判斷錯誤或讓 CI 失敗的問題，其餘記進 #81。

## Migration Plan

1. 實作、驗證、`/spectra-archive` 都在同一個分支完成，開一個 PR。
2. PR 上 Infra CI、Platform CI、Backend Go CI 通過，AI 審查依合併門檻處理後合併。
3. 合併後 Platform CD 與 Backend Go CD 執行並因 `platform-v1.1.0`、`backend-go-v1.0.1` 已存在而略過，沒有部署。
4. 回復：只動測試，直接 revert 這個 PR 即可，不影響任何 AWS 資源。

## Open Questions

（無）
