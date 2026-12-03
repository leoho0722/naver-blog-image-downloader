## Why

`add-go-agent-photo-parser` 完成的 Go AI 解析器目前只在測試環境，正式網站的使用者用不到。2026-12-02 使用者決定讓 AI 解析器正式上線，並把上線拆成接在 `01-manage-all-environments-with-cloudformation` 之後的獨立變更：01 先讓正式環境由 CloudFormation 與 OIDC CD 管理，本變更再於其上加入正式的 Go 資源、發布流程與網站開關。同日使用者決定本變更與 01 同時開工：不需要 01 檔案的部分先做，其餘等 01 合併後再做。

## What Changes

- 以 01 完成的 AI 解析器模板與新的正式參數檔 `infra/params/prod-ai-parser.json`，在 stack `prod-ai-parser` 建立正式 Go Lambda、執行角色與日誌群組，資源名稱由 stack 名稱產生；Go 只取得正式 Anthropic secret 的 ARN，以 export 讀取正式 bucket，與 Python 共用。
- 拿掉 AI 路由的開關（2026-12-03 使用者決定）：01 以參數 `EnableAiParser`（條件 `AiParserEnabled`）控制 AI 路由，但 stage 不能以 `DependsOn` 等候有條件的路由。兩份共用模板與四個共用參數檔移除這個開關，測試與正式的 API stack 一律建立 `POST /api/photos/agent` 路由、整合與呼叫權限，Python 一律取得 `AI_IMAGE_HOSTS`，讓 AI 任務能在正式環境打包下載；測試 stack 不會因此改變。
- 正式 API 只對 AI 路由節流（每秒 2 個請求、突發 5 個），stage 以 `DependsOn` 等候 AI 路由建立後再套用；節流設定與路由在同一份 API 模板，其他路由維持現況。帳戶的 Lambda 並行上限只有 10，無法設定保留並行數，費用上限只靠這個節流與 Anthropic 用量上限。
- 正式 API 的 CORS 由 API Gateway 處理（01 盤點確認），允許標頭加上 `idempotency-key`，讓 AI 提交的預檢通過；允許來源與方法不變，Go 不需要處理 CORS。
- 新增 Backend Go CD 之前，先把 Backend CD 的建置、部署、發版 job 抽成 reusable workflow；兩個 CD 共用它，並保留 01 最終的保護（版號必須等於 `main` 宣告的版號、不合格的 run 不會取代等待中的部署、部署 job 只允許必要的 docker 指令）。
- Go 有自己的版號檔 `apps/backend-go/VERSION`（首版 `1.0.0`）與 tag `backend-go-v<version>`；Backend Go CD 在 Backend Go CI 對 `main` 的 push 成功後以 OIDC 與參數檔更新 `prod-ai-parser`，未 bump 時略過並逐一註明 Go 程式、AI 解析器模板與正式參數檔是否有未部署的變更。
- 帳戶基礎 stack 加入正式 Go 的 ECR repository，正式執行角色加入 `prod-ai-parser-*` 範圍。
- 網站拿掉 AI 建置旗標（2026-12-03 使用者決定）：所有建置（含正式網站）都顯示「使用 AI 解析」開關（預設關閉）；開關關閉時仍走既有 Python 路徑。
- 寫明 AI 費用的緊急關閉程序（立即把 Go 的保留並行數設為 0，帳戶不允許時改以 `update-stage` 把 AI 路由的節流暫時設為 0、事後設回模板的值並以漂移偵測確認；長期關閉改為修改模板移除 AI 路由並經 PR 發版，搭配 Web 發版移除開關），並在上線驗收時演練。
- 開發分兩階段：第一階段在從 `main` 開的獨立 worktree 與 01 並行（查證、正式網站開關、隱私政策、正式 secret）；第二階段在 01 合併後 rebase，再做模板、CD 與正式上線。合併順序仍是 01 → 02 → 03。
- 隱私政策四個語系的資料蒐集、第三方服務與跨境傳輸章節，如實說明開啟 AI 解析時文章內容會送到 Anthropic 處理，並更新最後更新日期。
- 版號：後端 `1.7.0`、Go `1.0.0`、Web `1.8.0`；PR #43 合併後兩個後端 CD 的修正（6.2）再 patch bump 為後端 `1.7.1`、Go `1.0.1`。

## Capabilities

### New Capabilities

（無）

### Modified Capabilities

- `backend-ai-photo-parser`: AI 路由改為測試與正式環境都提供，各環境使用自己的資源；新增正式環境的 AI 解析資源、AI 路由節流、由 API Gateway 回應的跨來源預檢，以及 Go 的獨立版號與發布流程。
- `infrastructure-environments`: AI 路由、整合與呼叫權限，以及 Python 取得的 AI 圖片主機，改為兩個環境都有，不再由參數開關控制。
- `web-blog-input`: 「使用 AI 解析」開關改為每個建置都顯示（預設關閉），不再由建置旗標控制，需求名稱不再限定測試網站；`Accessible URL input field` 不再要求未設定旗標的建置隱藏開關。

## Impact

- 新增 infra/params/prod-ai-parser.json；infra/photo-resources.yaml、infra/api-gateway.yaml 與四個共用參數檔（infra/params/test-photo-resources.json、prod-photo-resources.json、test-api-gateway.json、prod-api-gateway.json）移除 EnableAiParser；infra/api-gateway.yaml 的正式 CORS 允許標頭加上 idempotency-key 並加入 AI 路由節流；infra/account-bootstrap.yaml 與其參數檔加入正式 Go ECR 與角色範圍；infra/README.md。
- 新增 apps/backend-go/VERSION；修改 apps/backend-go/README.md；infra/contract 的 shared、aiparser、account、workflows 子套件。
- 新增 Backend CD 與 Backend Go CD 共用的 reusable workflow 與 .github/workflows/backend-go-cd.yml；.github/workflows/backend-go-ci.yml 的觸發路徑加入正式 AI 解析器參數檔；apps/backend-go/infra_contract_test.go；.github/workflows/backend-cd.yml 改為呼叫 reusable workflow。
- apps/web 拿掉 AI 建置旗標：apps/web/src/lib/config/api.ts、apps/web/src/components/blog-input/BlogInputForm.tsx、apps/web/src/components/blog-input/LeoKitBlogControls.tsx、apps/web/src/lib/stores/use-blog-input-store.ts、apps/web/src/vite-env.d.ts、apps/web/.env.example（.github/workflows/deploy-pages.yml 在 4.1 加入、4.3 移除旗標，最終沒有變更）；BlogInputForm 與 API client 測試（開關一律顯示且預設關閉）、隱私政策四語系文案與 apps/web/src/lib/config/privacy-policy.ts；apps/web/package.json `1.8.0`；apps/backend/pyproject.toml `1.7.1`（6.2 修正時由 `1.7.0` patch bump）。
- CLAUDE.md 的版號表加入 backend-go 一列。
- AWS：正式 Secrets Manager secret（由使用者建立並寫入金鑰）、正式 Go ECR repository、stack `prod-ai-parser`；Anthropic API 的正式用量與費用。
