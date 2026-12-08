## 1. 來源格式檢查擋下連接埠

- [x] 1.1 在 `TestBrowserOriginProblem` 新增三個 `wantOK: false` 的案例：`https://leoho0722.github.io:443`（帶預設連接埠）、`https://leoho0722.github.io:`（空連接埠）、`https://:443`（只有連接埠、沒有主機名稱），這一步先不改 `browserOriginProblem`；驗證：在 `infra/contract` 執行 `go test -count=1 -run TestBrowserOriginProblem -v ./platform`，剛好這三個新子測試失敗、原有的子測試都通過（證明新案例確實抓得到目前的空隙）。
- [x] 1.2 [after: 1.1] 依 design 決策「以 `Hostname()` 與 `Host` 比對判斷主機與連接埠」改寫 `browserOriginProblem`：缺少主機名稱改以 `parsed.Hostname() == ""` 判斷，接著在主機大小寫檢查之前，`parsed.Host != parsed.Hostname()` 時回傳提到連接埠的白話原因；函式上方的註解改成說明正式來源不帶連接埠（拿掉「有連接埠時再加連接埠」的說法）；驗證：同一個指令的子測試全部通過，並以內容審查確認 `https://:443` 回報缺少主機名稱、另外兩個新案例回報連接埠，`https://leoho0722.github.io` 仍然合格。

## 2. 被拒絕的來源寫進正式 CORS 的測試

- [x] 2.1 [after: 1.2] 依 design 決策「被拒絕的來源以字面值寫在測試裡，每個案例都逐一斷言」與「新增以 `http://localhost:4173` 傳入的案例，保留 `fakeWebOrigin` 的案例」，`TestAPIGatewayProductionCorsRefusesOtherOrigins` 加入 spec 範例「Origins the production API refuses」的三個來源清單（`http://localhost:5173`、`http://localhost:4173`、`https://other.example`，每個元素各自以註解寫出它代表的情境），第二部分的每個案例逐一斷言它們不在正式 API 的 `AllowOrigins`，失敗訊息寫出是哪個來源、哪個案例；新增第三個案例，以具名常數 `http://localhost:4173`（常數的註解指向 `infra/README.md` 參數表裡測試 stack 的 `WebOrigin`）傳入 `WebOrigin`，原本用 `fakeWebOrigin` 的案例保留；測試上方的註解與共用的 `why` 把帶連接埠列為不合格的寫法，並把「三個來源只寫在註解」的說法改成實際斷言的描述；驗證：`go test -count=1 -run TestAPIGatewayProductionCorsRefusesOtherOrigins -v ./platform` 列出三個子測試，全部通過。
- [x] 2.2 [after: 2.1] 反向驗證新斷言確實會失敗：暫時把 `infra/platform/api-gateway.yaml` 的正式 `CorsAllowOrigin` 與常數 `prodCorsOrigin` 一起改成 `https://leoho0722.github.io:443`，確認 `TestAPIGatewayProductionCorsRefusesOtherOrigins` 失敗且訊息含連接埠的原因；再一起改成 `http://localhost:4173`，確認失敗訊息指出這個來源出現在正式 API 的 `AllowOrigins`；驗證：兩次的失敗訊息寫進任務回報，還原後 `git diff --stat infra/platform` 沒有輸出，同一個測試通過。

## 3. 整體檢查

- [x] 3.1 [after: 2.2] 在 `infra/contract` 執行 CI 會跑的檢查：`gofmt -l .` 沒有列出任何檔案、`go vet ./...` 沒有回報問題、`go test -race -count=1 ./...`（Infra CI）與 `go test -race -count=1 . ./platform`（Platform CI）全部通過；驗證：四個指令的輸出。
- [x] 3.2 [after: 3.1] 確認改動範圍符合 design 的 Implementation Contract：相對於 `main` 的差異只有 `infra/contract/platform/api_gateway_test.go` 與這個 change 的 `openspec/` 檔案，`infra/platform/VERSION`、模板、參數檔與 workflow 都沒有變；驗證：`git diff --stat main` 的輸出。

## 4. 驗收與封存

- [x] 4.1 [after: 3.2] 執行 `/spectra-verify harden-prod-cors-origin-checks`，確認任務與 design 的 Implementation Contract 都對得上；驗證：verify 報告沒有 Critical。
- [x] 4.2 [after: 4.1] 以正體中文 Conventional Commits（type `test`、scope `infra`，body 用列點）提交並開 PR，PR 說明寫 `Closes #84`；Infra CI、Platform CI、Backend Go CI 通過，PR 的 AI 審查依 design 決策「合併門檻：#84 的四個勾選項做完就停」處理，延後的項目在 #81 留言記錄，並在原討論串回覆後 resolve；驗證：PR 頁面三個 CI 都通過，AI 審查的討論串都已回覆。
  - 紀錄（2026-12-09，PR #85）：Infra CI、Platform CI、Backend Go CI 的檢查全部通過；`LKAIKit Review` 因額度不足失敗、沒有產生審查意見，使用者指示不處理。`/spectra-verify` 的 Suggestion（`TestBrowserOriginProblem` 鎖住回報的原因）依合併門檻記到 #81。
- [x] 4.3 [after: 4.2] 使用者確認 AI 審查只剩延後到 #81 的項目，同意結束審查循環；驗證：使用者在對話中明確同意。
- [x] 4.4 [after: 4.3] 在同一個 PR 的分支執行 `/spectra-archive harden-prod-cors-origin-checks` 並推上去，讓實作與封存一起合併；驗證：change 移到 `openspec/changes/archive/` 底下、`spectra list` 不再列出它，推上去後三個 CI 仍然通過。
