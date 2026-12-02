## Why

`add-go-agent-photo-parser` 完成的 Go AI 解析器目前只在測試環境，正式網站的使用者用不到。2026-12-02 使用者決定讓 AI 解析器正式上線，並把上線拆成接在 `01-manage-all-environments-with-cloudformation` 之後的獨立變更：01 先讓正式環境由 CloudFormation 與 OIDC CD 管理，本變更再於其上加入正式的 Go 資源、發布流程與網站開關。同日使用者決定本變更與 01 同時開工：不需要 01 檔案的部分先做，其餘等 01 合併後再做。

## What Changes

- 以 01 完成的 AI 解析器模板與新的正式參數檔 `infra/params/prod-ai-parser.json`，在 stack `prod-ai-parser` 建立正式 Go Lambda、執行角色與日誌群組，資源名稱由 stack 名稱產生；Go 只取得正式 Anthropic secret 的 ARN，以 export 讀取正式 bucket，與 Python 共用。
- 正式共用參數檔的 `EnableAiParser` 改為 `true`：正式 API stack 建立 `POST /api/photos/agent` 路由、整合與呼叫權限，正式 Python 取得 `AI_IMAGE_HOSTS`，讓 AI 任務能在正式環境打包下載。
- 正式 API 只對 AI 路由節流（每秒 2 個請求、突發 5 個），節流設定與路由在同一份 API 模板，其他路由維持現況。帳戶的 Lambda 並行上限只有 10，無法設定保留並行數，費用上限只靠這個節流與 Anthropic 用量上限。
- 正式 API 的 CORS 由 API Gateway 處理（01 盤點確認），允許標頭加上 `idempotency-key`，讓 AI 提交的預檢通過；允許來源與方法不變，Go 不需要處理 CORS。
- 新增 Backend Go CD 之前，先把 Backend CD 的建置、部署、發版 job 抽成 reusable workflow；兩個 CD 共用它。
- Go 有自己的版號檔 `apps/backend-go/VERSION`（首版 `1.0.0`）與 tag `backend-go-v<version>`；Backend Go CD 在 Backend Go CI 對 `main` 的 push 成功後以 OIDC 與參數檔更新 `prod-ai-parser`，未 bump 時略過並註明 AI 解析器模板是否有未部署的變更。
- 帳戶基礎 stack 加入正式 Go 的 ECR repository，正式執行角色加入 `prod-ai-parser-*` 範圍。
- 正式網站在建置時開啟「使用 AI 解析」開關（預設關閉）；開關關閉時仍走既有 Python 路徑。
- 寫明 AI 費用的緊急關閉程序（立即把 Go 的保留並行數設為 0，帳戶不允許時改以參數檔關閉 AI 路由；以及以參數檔與 Web 發版長期關閉），並在上線驗收時演練。
- 開發分兩階段：第一階段在從 `main` 開的獨立 worktree 與 01 並行（查證、正式網站開關、隱私政策、正式 secret）；第二階段在 01 合併後 rebase，再做模板、CD 與正式上線。合併順序仍是 01 → 02 → 03。
- 隱私政策四個語系的資料蒐集、第三方服務與跨境傳輸章節，如實說明開啟 AI 解析時文章內容會送到 Anthropic 處理，並更新最後更新日期。
- 版號：後端 `1.7.0`、Go `1.0.0`、Web `1.8.0`。

## Capabilities

### New Capabilities

（無）

### Modified Capabilities

- `backend-ai-photo-parser`: AI 路由改為測試與正式環境都提供，各環境使用自己的資源；新增正式環境的 AI 解析資源、AI 路由節流、由 API Gateway 回應的跨來源預檢，以及 Go 的獨立版號與發布流程。
- `web-blog-input`: 「使用 AI 解析」開關改為正式網站也顯示（預設關閉），需求名稱不再限定測試網站。

## Impact

- 新增 infra/params/prod-ai-parser.json；infra/params/prod-photo-resources.json 與 infra/params/prod-api-gateway.json 開啟 AI 解析器；infra/api-gateway.yaml 的正式 CORS 允許標頭加上 idempotency-key 並加入 AI 路由節流；infra/account-bootstrap.yaml 與其參數檔加入正式 Go ECR 與角色範圍；infra/README.md。
- 新增 apps/backend-go/VERSION、apps/backend-go/README.md；infra/contract 的 shared、aiparser、account、workflows 子套件。
- 新增 Backend CD 與 Backend Go CD 共用的 reusable workflow 與 .github/workflows/backend-go-cd.yml；.github/workflows/backend-cd.yml 改為呼叫 reusable workflow；.github/workflows/deploy-pages.yml 開啟 AI 開關旗標。
- apps/web 的 BlogInputForm 與 API client 測試（正式情境改為開關預設關閉）、隱私政策四語系文案與 apps/web/src/lib/config/privacy-policy.ts；apps/web/package.json `1.8.0`；apps/backend/pyproject.toml `1.7.0`。
- CLAUDE.md 的版號表加入 backend-go 一列。
- AWS：正式 Secrets Manager secret（由使用者建立並寫入金鑰）、正式 Go ECR repository、stack `prod-ai-parser`；Anthropic API 的正式用量與費用。
