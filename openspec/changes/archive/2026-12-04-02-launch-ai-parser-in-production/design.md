## Context

`add-go-agent-photo-parser` 把 Go AI 解析器部署在獨立的測試環境，「正式環境啟用 AI 解析、逐步轉移正式流量」列為該變更的範圍限制，留給後續處理；正式 API 依其規格拒絕 AI 路由，正式網站不顯示「使用 AI 解析」開關（`apps/web/src/lib/config/api.ts` 的 `isAiPhotoParserEnabled` 只在建置時 `VITE_ENABLE_AI_PHOTO_PARSER=true` 才回傳 true，`.github/workflows/deploy-pages.yml` 沒有設定這個旗標）。

`01-manage-all-environments-with-cloudformation`（以下稱 01）合併後的狀態是本變更第二階段的起點：
- 正式 Python 資源由 `prod-photo-resources` 與 `prod-api-gateway` 管理，Backend CD 以 OIDC 部署角色、正式執行角色與 repo 的參數檔更新它們。
- `infra/ai-parser.yaml` 只放 Go 的運算資源，接受 `test` 與 `prod`，資源名稱由 stack 名稱產生，輸出 `<環境>-GoFunctionArn`；01 只部署 `test-ai-parser`，Go 函式不設保留並行數。
- `infra/api-gateway.yaml` 擁有 API 的全部路由：AI 路由、整合與呼叫權限只在參數檔的 `EnableAiParser` 為 `true` 時建立，並匯入 Go 函式 ARN；`infra/photo-resources.yaml` 在同一個開關下為 Python 設定 `AI_IMAGE_HOSTS`。正式參數檔的 `EnableAiParser` 為 `false`。本變更第二階段拿掉這個開關（見「拿掉 AI 路由的開關」）。
- 正式 stack 已輸出 `prod-PhotoBucketName` 與 `prod-PythonFunctionArn`，並開啟 termination protection；條件以功能命名（例如 `ThrottleWholeStage`、`AiParserEnabled`）。
- 設計上固定的值（模型、圖片主機、節流、兩個環境的 CORS 設定）寫在模板；Anthropic secret ARN 是受保護值，只在本機首次建立 stack 時給定，之後沿用前值。
- 凡部署到正式環境或建立發版 tag 的 workflow，都只處理本 repo 推送到 `main` 的 commit；一致性檢查在 `infra/contract`（依模板分子套件）與 `apps/backend-go`。
- 01 合併前的審查與實測（2026-12-03）另外加上：Backend CD 要求被部署 commit 的版號等於 `origin/main` 宣告的版號（build 與 deploy 都檢查，deploy 在取得 AWS 憑證前以 sed 讀版號）、workflow 層級 concurrency 的 group 依來源條件決定、持有 OIDC 的 deploy job 只允許 docker `load`、`image inspect`、`tag`、`push`、`login`；部署角色補上 `cloudformation:GetTemplateSummary`；`naver-test-boundary` 只含測試 Lambda 執行時的權限；帳戶模板約 48,135 位元組（直接送出的上限 51,200）。
- `naver-prod-deployer` 自 2026-12-03 起平時停用；root access key 放在本機具名 profile `naver-root`，`default` profile 沒有金鑰。

01 的 1.2 盤點（2026-12-02）與同日的實測修正了本變更原本的兩個前提：
- **CORS**：正式 API 已設定 API Gateway 的 CORS（來源 `*`、方法 `POST` 與 `OPTIONS`、標頭 `content-type`）。HTTP API 設定 CORS 後會直接回應預檢，並覆寫整合回傳的 CORS 標頭，所以 Python `response_builder.py` 回傳的標頭不是實際生效的值。實測正式 `POST /api/photos` 的預檢回 HTTP 204、`access-control-allow-origin: *`、`access-control-allow-methods: OPTIONS,POST`、`access-control-allow-headers: content-type`；預檢若要求 `content-type,idempotency-key`，仍回 204 但不帶任何 CORS 標頭，瀏覽器會擋下。測試 API 的 AI 路由預檢回 204、`access-control-allow-headers: content-type,idempotency-key`。
- **並行數**：帳戶的 Lambda 並行上限為 10、未保留並行數為 10，由帳戶內所有函式共用（帳戶另有其他專案）；依 AWS 文件，Lambda 一律保留 100 個未保留並行數，因此正式 Go 函式無法設定保留並行數 2。

正式環境的 stage 承載既有 Python 路由，不能整個 stage 節流。HTTP API 不支援 AWS WAF，路由層級的節流只能以 stage 的 `RouteSettings` 依 route key 設定。

2026-12-02 使用者決定：AI 解析器正式上線並拆成接在 01 之後的本變更；正式網站同時開放開關且預設關閉；Go 使用自己的版號與 CD；正式費用防護沿用測試的節流值，只限 AI 路由。同日的架構審查後，AI 路由改由 API 模板擁有（方案 A）。同日稍後，使用者決定本變更與 01 同時開工、CORS 改由 API Gateway 處理、費用上限只靠 AI 路由節流。

## Goals / Non-Goals

**Goals:**

- 正式網站的使用者可以開啟「使用 AI 解析」，由正式環境的 Go 函式解析，並以既有 Python 流程查詢狀態與打包下載。
- 正式 AI 資源由同一份 AI 解析器模板與正式參數檔建立，與 Python 共用正式 bucket，Anthropic 金鑰只以 secret ARN 交給 Go。
- 只對 AI 路由節流；正式 API 的 CORS 只多允許 `Idempotency-Key` 請求標頭，既有 Python 路由的節流、允許來源與方法維持不變。
- Go 以自己的版號與 Backend Go CD 部署，只改 Go 不必 bump Python，只改 Python 也不重新部署 Go；兩個 CD 共用同一個 reusable workflow，不複製步驟。
- 有寫明的 AI 費用緊急關閉程序；隱私政策如實說明 AI 解析會把文章內容送到 Anthropic。
- 不需要 01 檔案的部分與 01 同時開發，縮短整體時程。

**Non-Goals:**

- 預設開啟 AI 解析、逐步或比例轉移正式流量：開關預設關閉，由使用者自己選擇。
- 調整既有 Python 路由的節流、記憶體、逾時或 IAM 範圍。
- 為正式 Go 函式設定保留並行數：帳戶並行上限 10，見「費用上限只靠 AI 路由節流」。
- 為正式 Go 執行角色加上權限邊界：沿用 01「帳戶層級基礎 stack」記錄的信任假設。
- 更換模型：正式沿用 AI 解析器模板中寫定的模型（與測試相同）。
- What's New 公告內容與 Anthropic Console 的用量上限：前者由 `manage_whats_new.py` 另行管理，後者是 Anthropic 帳戶設定，兩者都由使用者自行決定。
- 在 01 合併前修改 01 新增或改寫的檔案、或執行任何正式 AWS 操作。

## Decisions

### 與 01 並行開發

2026-12-02 使用者決定本變更與 01 同時開工，分兩個階段：
1. **第一階段（與 01 並行）**：從 `main` 開分支 `features/launch-ai-parser-in-production`，放在獨立的 git worktree `.spectra/worktrees/02-launch-ai-parser-in-production`，不影響 01 的工作目錄。只做不需要 01 檔案的任務：查證 `parser.go` 送給模型的內容與 reusable workflow 的行為、正式網站開放 AI 開關（`deploy-pages.yml` 與 Web 測試）、隱私政策四語系、使用者建立正式 secret 與審閱隱私政策。
2. **第二階段（01 合併並封存後）**：把分支 rebase 到最新的 `main`，確認 01 的檔案與 tag 都在，再做模板、參數檔、帳戶 stack、CD 與所有正式 AWS 操作。預期 rebase 衝突只在版號檔：`apps/web/package.json`（01 為 `1.7.1`，本變更取 `1.8.0`）。

合併順序仍是 01 → 02 → 03：版號依序為後端 `1.6.1` → `1.7.0`、Web `1.7.1` → `1.8.0`，正式上線需要 01 建立的執行角色與匯入後的正式 stack。替代方案：從 01 的分支開分支，可以提早做依賴 01 檔案的任務，但 01 每次變動都要連帶 rebase，使用者選擇從 `main` 開分支。

### 正式 AI 資源沿用 AI 解析器模板

新增正式參數檔 `infra/params/prod-ai-parser.json`（`Environment` 為 `prod`），以 stack `prod-ai-parser` 部署 01 已完成的 AI 解析器模板：Go Lambda、執行角色與日誌群組（`/aws/lambda/prod-ai-parser-*`），資源名稱由 stack 名稱產生（2026-12-02 架構審查第 9 項）；正式 Go 角色不帶權限邊界（`UsePermissionsBoundary` 只在測試成立）。Go 以 `Fn::ImportValue` 讀取 `prod-PhotoBucketName`，與 Python 共用正式 bucket，並輸出 `prod-GoFunctionArn`。Anthropic 金鑰存在使用者建立的正式 secret（名稱在 `prod/` 之下，欄位 `ANTHROPIC_API_KEY`），模板只接收其 ARN 並只對該 secret 授予 `secretsmanager:GetSecretValue`；ARN 是受保護值，只在本機首次建立 stack 時給定。

AI 解析器模板本身不需要修改。替代方案：正式 Go 資源名稱以參數傳入。缺點是同一組名稱要在帳戶基礎 stack 與 `prod-ai-parser` 各給一次，且每加一個正式資源都要先改帳戶模板，不採用。

### 拿掉 AI 路由的開關

**Supersedes**: 01-manage-all-environments-with-cloudformation / 共用模板與 AI 解析器模板

2026-12-03 使用者決定：01 以參數 `EnableAiParser`（條件 `AiParserEnabled`）決定 API 模板是否建立 AI 路由、整合與呼叫權限，但 CloudFormation 與 cfn-lint（E3005）不允許 `DependsOn` 指向有條件的資源，stage 因此無法保證在 AI 路由建立之後才套用該路由的 `RouteSettings`（01 的 2.3 已遇過這個錯誤）。本變更讓兩個環境都提供 AI 路由後，這個開關只剩關閉 AI 的用途，所以移除它：
- `infra/api-gateway.yaml` 的 AI 路由、整合與呼叫權限在兩個環境一律建立，以 `Fn::ImportValue: !Sub "${Environment}-GoFunctionArn"` 連到 Go 函式；每個環境都必須先有自己的 AI 解析器 stack，才能建立或更新 API stack。
- `infra/photo-resources.yaml` 的 Python 一律取得 `AI_IMAGE_HOSTS`。
- 兩份模板與四個共用參數檔移除 `EnableAiParser` 參數與 `AiParserEnabled` 條件；測試 stack 的邏輯名稱與屬性不變，部署後沒有變更。

01 其餘的模板分工不變：`infra/photo-resources.yaml` 與 `infra/api-gateway.yaml` 由兩個環境共用，以 `Environment` 區分；`infra/ai-parser.yaml` 只放 Go 的運算資源並輸出 Go 函式 ARN；API 模板擁有自己 API 的全部路由；Go 資源不放進共用模板。

代價：長期關閉 AI 不再是改參數檔，而是修改模板移除 AI 路由並經 PR 與 bump 發版（見「AI 費用的緊急關閉」）。替代方案：保留開關，改以 stage 標籤中的 `!If` 引用 AI 路由製造隱含依賴，可以保留以參數檔關閉的做法，但 stage 會多一個只為排序存在的標籤，使用者不採用。

### 正式 API 加入 AI 路由並只對 AI 路由節流

拿掉開關之後，正式 API stack 依模板建立 `POST /api/photos/agent` 路由、與 `prod-GoFunctionArn` 的整合、呼叫權限，正式 Python 取得 `AI_IMAGE_HOSTS`。`infra/api-gateway.yaml` 的 stage 以 `DependsOn` 等候 `PhotosRoute` 與 AI 路由建立，並只在正式環境（以功能命名的條件，例如 `ThrottleAiRouteOnly`）以 `RouteSettings` 對 route key `POST /api/photos/agent` 設定每秒 2 個請求、突發 5 個（值寫在模板）；測試維持整個 stage 節流（`ThrottleWholeStage`），stage 預設節流與其他路由維持盤點結果。AI 路由的 `RouteSettings` 另明確寫出與 stage 預設相同的詳細指標（`DetailedMetricsEnabled`，值取自 `Mappings`）：路由層級沒寫到的項目不一定沿用 stage 預設（2026-12-03 實作 2.2 時決定）。

路由與節流在同一個模板，不會形成跨 stack 的依賴，也不需要額外的開關參數。調整 AI 路由的節流值要改共用模板並 bump 後端版號，與其他 API 設定相同。

替代方案：整個 stage 節流（會擋到 Python 路由）、AWS WAF（HTTP API 不支援），不採用。

### 正式 API 的 CORS 加上 Idempotency-Key

正式與測試的 CORS 都由 API Gateway 處理（見 Context）。Web 送出 AI 提交時帶 `Idempotency-Key` 標頭，正式 API 目前的允許標頭只有 `content-type`，預檢會失敗。因此在 01 寫入 `infra/api-gateway.yaml` 的正式 CORS `Mappings` 中，把允許標頭改為 `content-type` 與 `idempotency-key`；允許來源（`*`）與方法（`POST`、`OPTIONS`）不變。這個設定套用到整個 API：Python 路由的預檢也會多允許 `idempotency-key`，對既有請求沒有影響。預檢由 API Gateway 回應，不會呼叫 Go 函式；Go 不需要輸出 CORS 標頭，也不需要 `OPTIONS` 路由。

本決定取代本變更原本的「Go 在正式環境自行處理 AI 路由的 CORS」（Go 回應預檢並建立 `OPTIONS /api/photos/agent` 路由）：API Gateway 會覆寫整合回傳的 CORS 標頭，原做法在正式環境不會生效；關閉 API Gateway 的 CORS 則會改變所有正式路由的行為。替代方案：只在 AI 路由回應不同的允許標頭，HTTP API 的 CORS 是 API 層級設定，做不到。

### 費用上限只靠 AI 路由節流

本變更原本以正式 Go 函式的保留並行數 2 限制同時執行的解析數。帳戶並行上限只有 10，無法設定保留並行數（見 Context），使用者決定只靠 AI 路由的節流（每秒 2 個請求、突發 5 個）限制模型費用，並建議使用者在 Anthropic Console 設定用量上限。Go 函式與帳戶內其他函式共用 10 個並行數：大量 AI 提交時，Lambda 可能節流 Go 的入口或背景 worker，也可能讓正式 Python 或其他專案的函式被節流；上線驗收記錄實際的回應碼。

替代方案：在 Service Quotas 申請提高帳戶的並行上限後保留原設計。使用者選擇不申請；日後上限提高時，可再以模板加回保留並行數。

### 先抽出 CD 的共用部分

依 2026-12-02 架構審查第 12 項，在新增 Backend Go CD 之前，把 Backend CD 的 `build`、`deploy`、`release` 三個 job 抽成 reusable workflow（`workflow_call`），輸入包含元件名稱、版號檔路徑、tag 前綴、Dockerfile 與建置目錄、ECR repository 名稱、依序更新的 stack 與其參數檔、映像參數名稱、Release notes 路徑，以及版號已發布時要失敗或略過。Backend CD 與 Backend Go CD 都只剩觸發條件、來源條件與呼叫。01 的一致性檢查是解析後的結構斷言，改為檢查被呼叫的 workflow 與呼叫端的輸入。

抽出時保留 01 最終的全部保護（2026-12-03 起）：build 與 deploy 都要求被部署 commit 的版號等於 `origin/main` 宣告的版號，deploy 在取得 AWS 憑證前重新 fetch main 並以不執行語言環境的方式讀版號；workflow 層級 concurrency 留在呼叫端，group 依來源條件決定，不合格的 run 以 `run_id` 各自成組；持有 OIDC 的 deploy job 只允許 docker `load`、`image inspect`、`tag`、`push`、`login`；`release` 保留 checkout 憑證以推送 tag。因此輸入另需版號檔的讀取方式：Python 讀 `apps/backend/pyproject.toml` 的 `[project].version`，Go 讀 `apps/backend-go/VERSION` 的純文字。

選 reusable workflow 而不是本地 composite action：`workflow_run` 觸發時，呼叫端以 `uses: ./.github/workflows/…` 取得的被呼叫 workflow 來自觸發當下的預設分支，不是被部署的 commit；composite action 則從部署 job checkout 的目錄載入，等於執行被部署版本的程式，違反 01「部署 job 只載入映像」的原則。deploy-test 的形狀不同，不併入。

1.2 查證（2026-12-02，GitHub 文件「Reuse workflows」「Events that trigger workflows」「OpenID Connect」）：
- 以 `./.github/workflows/…` 參照同一 repo 的 reusable workflow 時，被呼叫的 workflow 來自與呼叫端相同的 commit；`workflow_run` 觸發的呼叫端 commit 是當下預設分支的最新 commit，所以被呼叫的部署步驟來自 `main`，不是被部署的 `head_sha`，符合上述選擇。
- 被呼叫 workflow 的 job 可以宣告 `environment` 並讀取該 environment 的 secret；呼叫端的 job 不能用 `environment`，且仍須以 `secrets: inherit` 或指名傳入 secret，否則 secret 會變成空字串而不報錯。`AWS_ACCOUNT_ID` 只存在 production environment。依 GitHub 文件（Reuse workflows 的 environment secret 一節），呼叫端仍須傳入，即使 secret 只存在 environment 也可以指名傳入（`AWS_ACCOUNT_ID: ${{ secrets.AWS_ACCOUNT_ID }}`），宣告 `environment` 的被呼叫 job 會拿到 environment 的值；呼叫端沒傳時會解析為空字串而不報錯。因此 reusable workflow 以 `required: true` 宣告 `AWS_ACCOUNT_ID`，兩個呼叫端都指名傳入它與三個 `LKAI_*`（不用 `inherit`）。修正紀錄：3.1 驗證時誤讀文件，改成 `required: false`、呼叫端不傳，PR #43 合併後 Backend CD 與 Backend Go CD 都在取得 AWS 憑證前因 `AWS_ACCOUNT_ID` 為空而失敗（沒有改動任何 AWS 資源），由 6.2 改回本段的做法。文件沒有說明 environment 變數（`vars`）是否傳到被呼叫的 job：`AWS_REGION` 改以 `workflow_call` 的輸入傳入（3.1）。
- 權限在呼叫鏈中只能維持或縮小：呼叫端的 job 授予被呼叫 job 需要的最大權限（`contents: write`、`id-token: write`），被呼叫 workflow 的各 job 再各自縮小（`build` 只有 `contents: read`）。被呼叫 job 的 OIDC `sub` 與一般 job 相同（含 environment 名稱），01 的部署角色信任條件不必改。
- environment 的保護規則套用在宣告它的被呼叫 job 上（依文件推論，3.1 以 01 的負向驗收方式確認）；巢狀最多十層，secret 只傳給直接被呼叫的 workflow。

### Go 的獨立版號與 Backend Go CD

新增 `apps/backend-go/VERSION`（內容為 semver 三段，首版 `1.0.0`）與 tag `backend-go-v<version>`，CLAUDE.md 的版號表加入一列。未 bump 時 CD 為 Skip：notice 註明自上一個 Go tag 以來 Go 程式（`apps/backend-go`）、`infra/ai-parser.yaml` 或其正式參數檔是否有變更，避免程式或模板的變更靜默地等下一次發版才套用（Go 程式一項為 2026-12-03 review 採納：修了 Go 程式卻忘記 bump 版號時，CD 綠燈但 notice 原本只寫模板與參數檔沒有變更，看不出修正沒有上線）。

新增 `.github/workflows/backend-go-cd.yml`，以 `workflow_run` 接在 Backend Go CI 之後，套用 01「CD 只部署 main 上由 push 觸發的 commit」的條件，workflow 層級權限 `{}`，呼叫上一節的 reusable workflow：建置 `apps/backend-go/Dockerfile` 的 `linux/amd64` 映像（`--provenance=false --sbom=false`），以標籤 `<version>-<commit 前 12 碼>` 推送到正式 Go ECR，以 `aws cloudformation deploy --role-arn <正式執行角色>` 傳入 `infra/params/prod-ai-parser.json` 與 `GoImageUri`（`<repository>@<digest>`）更新 `prod-ai-parser`，成功後在部署的 commit 建立 tag 與 Release（notes 路徑為 `apps/backend-go`、`infra/ai-parser.yaml` 與其正式參數檔）。concurrency 設在 workflow 層級，與 Backend CD 各自獨立：方案 A 之後 Go 映像更新只動 `prod-ai-parser`，函式 ARN 不變，與 API stack 的更新沒有衝突。Backend Go CD 先檢查 tag：tag 已存在時略過（不建置、不部署，所以不需要比對版號）；tag 不存在時才要求被部署 commit 的 Go 版號等於 `origin/main` 宣告的版號，不相等時失敗，避免較舊的 commit 在較新的版本之後才部署。2026-12-03 review 採納這個順序：原本先比對版號，沒有 bump Go 版號的 commit 若遇到另一個 commit 同時 bump，會在 `main` 上留下一次沒有保護作用的失敗，也不會輸出略過的 notice。Backend CD 的失敗模式不論順序結果都相同。Backend Go CI 的觸發路徑加入 `infra/params/prod-ai-parser.json`，讓正式參數檔的變更也經過 Go 的一致性檢查。

替代方案：與 Python 共用後端版號、由 Backend CD 一次部署兩者。缺點是只改 Go 也要 bump Python 的版號檔，且每次 Python 發版都會重新部署 Go，使用者選擇分開。

### 帳戶基礎 stack 的正式 Go 範圍

`infra/account-bootstrap.yaml` 新增正式 Go 的 ECR repository（新建、`DeletionPolicy: RetainExceptOnCreate`、標籤不可變、生命週期保留最近 10 個發版映像，名稱寫在帳戶基礎 stack 的參數檔），輸出其 URI。正式執行角色加入以前綴 `prod-ai-parser-*` 限定的 Lambda 函式、IAM 角色與日誌群組 `/aws/lambda/prod-ai-parser-*`，以及把這些角色交給 Lambda 的 `iam:PassRole`；正式部署角色加入推送該 repository 的權限（stack 範圍已是 01 的 `prod-*`）。既有的 Python 資源仍逐一列名。部署角色已有 01 補上的 `cloudformation:GetTemplateSummary`，`naver-test-boundary` 不需要改。帳戶模板直接送出的上限是 51,200 位元組（加入正式 Go 後為 50,938，只剩約 260）：加入正式 Go 後若超過，以精簡 YAML 註解處理，不另建 S3 bucket 上傳模板；`infra/contract/account` 的大小檢查守住這個上限。

帳戶基礎 stack 由 `naver-prod-deployer` 自己的權限部署（不帶 `--role-arn`）。2026-12-03 查證：它的 `NaverProdDeployerPolicy` 只能修改既有三個 repository 的設定，沒有 `ecr:CreateRepository`，無法建立正式 Go repository。5.2 部署前由帳戶擁有者以 `--profile naver-root` 新增政策版本，補上本變更上線需要、v2 沒有的權限（2026-12-03 對照 v2 查證：v2 對 ECR、Lambda、API Gateway 與 Secrets Manager 除了 ECR 設定外都只有讀取）：

- 正式 Go repository：`ecr:CreateRepository` 與 `ecr:DeleteRepository`（這個 repository 是 `RetainExceptOnCreate`，更新失敗回滾時 CloudFormation 會刪除剛建立的 repository），並納入既有的 ECR 設定修改權限；5.3 推送第一個映像需要的 `ecr:BatchCheckLayerAvailability`、`InitiateLayerUpload`、`UploadLayerPart`、`CompleteLayerUpload`、`PutImage`、`BatchGetImage`，只限這個 repository，加上不支援資源層級的 `ecr:GetAuthorizationToken`。
- 正式 secret：`secretsmanager:DescribeSecret`，只限 `prod/` 之下的 secret，用來確認 5.1 建立的 secret 並在本機取得 ARN，不能讀取內容。
- 緊急止血：`lambda:PutFunctionConcurrency` 與 `lambda:DeleteFunctionConcurrency`，只限 `prod-ai-parser-*` 函式；備案用的 `apigateway:PATCH`，只限正式 API 的 stage。

其他專案的資源仍不允許。政策差異與政策模擬結果在執行前展示並取得使用者同意。

### 正式網站開放 AI 開關

第一階段的做法，已由「拿掉網站的 AI 建置旗標」取代（4.1 完成的旗標設定由 4.3 移除）：`.github/workflows/deploy-pages.yml` 的建置步驟設定 `VITE_ENABLE_AI_PHOTO_PARSER: 'true'`，正式網站顯示預設關閉的「使用 AI 解析」開關；關閉時沿用既有 Python 路徑，開啟時送到正式 `POST /api/photos/agent`。程式不需要新增分支：`isAiPhotoParserEnabled` 與表單行為已由旗標控制。旗標寫在 repo 的 workflow 中，不改讀 repository 變數：狀態可在 PR 審查，代價是隱藏開關需要一次 Web patch 發版；緊急止血靠「AI 費用的緊急關閉」的 API 端關閉。`web-blog-input` 的需求名稱改為不限定測試網站；`apps/web/.env.example` 的預設值維持 `false`，本機開發不受影響。Web 版號 `1.8.0`。這項在第一階段完成；旗標其後由 4.3 移除，所以 Deploy Pages 最終沒有變更，網站的開關改依「拿掉網站的 AI 建置旗標」隨本變更合併上線。

### 拿掉網站的 AI 建置旗標

2026-12-03 使用者決定：拿掉建置旗標 `VITE_ENABLE_AI_PHOTO_PARSER`，所有建置（含正式網站與本機開發）都顯示預設關閉的「使用 AI 解析」開關；關閉時沿用既有 Python 路徑，開啟時送到該建置設定的 API 的 `POST /api/photos/agent`。這個旗標原本讓開關只出現在測試網站（`add-go-agent-photo-parser`「網址輸入框區塊全面採用 LeoKit」中的一項細節，該決定採用 LeoKit 的部分不變）；本變更讓 AI 路由在兩個環境都存在後，旗標不再區隔任何環境，與「拿掉 AI 路由的開關」一致。

做法：移除 `apps/web/src/lib/config/api.ts` 的 `isAiPhotoParserEnabled`，`BlogInputForm` 一律顯示開關，`use-blog-input-store` 只依使用者的選擇決定路徑；移除 `apps/web/src/vite-env.d.ts` 的型別宣告、`apps/web/.env.example` 的項目、`.github/workflows/deploy-pages.yml` 的設定，以及 `infra/README.md` 測試網站建置指令中的旗標。Web 測試不再以 `vi.stubEnv` 設定旗標，改為驗證沒有任何 AI 相關建置設定時也顯示開關。`web-blog-input` 的需求 `Accessible URL input field` 原本要求未設定旗標的建置不顯示開關，一併改為每個建置都顯示。Web 版號維持 `1.8.0`（尚未發布）。

代價：之後要隱藏開關，需要修改程式並發布 Web 版本，不能只改 workflow 的設定；緊急止血仍靠「AI 費用的緊急關閉」的 API 端關閉。

### 隱私政策揭露 Anthropic 的處理

`privacy.sections` 的 `dataCollection`、`thirdParty`、`dataTransfer` 目前只列 AWS 與 Naver，並寫明不會把資料移轉給其他第三方。本變更在四個語系同步說明：使用者開啟「使用 AI 解析」時，後端會把文章內容中解析照片所需的部分（依下面 1.2 的查證，是圖片附近的文字片段與圖片的說明資訊，不含文章網址本身、整篇正文與圖片檔案）送到 Anthropic 的 API 處理；關閉時與現況相同。送出的內容以 `apps/backend-go/parser.go` 實際組成的模型請求為準，不寫出未經查證的保存期限或用途；`PRIVACY_POLICY_LAST_UPDATED` 改為實作當天。文案由使用者審閱後才上線。

1.2 查證（2026-12-02，`apps/backend-go/parser.go` 的 `selectionRequest` 與 `candidates.go` 的 `formatCandidatesForModel`）：Go 自己下載 Naver 文章頁面，送到 Anthropic 的只有一次請求，內容是固定的系統提示，加上一則使用者訊息：文章中每張候選圖片一行，欄位為編號、是否位於正文、編輯器模組類型與 class、頁面標示的寬高、圖片主機與檔名、alt 文字、照片說明，以及圖片前後最近的可讀文字。alt、說明、檔名與 class 各最多 200 字，前後文字各最多 80 字。文章網址本身、整篇正文與圖片檔案都不會送出。SmartEditor 規則已能判定時不呼叫模型（`selectBySmartEditorRule`）。隱私政策依此描述「開啟 AI 解析時，文章中圖片附近的文字片段與圖片的說明資訊會送到 Anthropic 處理」，不寫保存期限或用途。

### AI 費用的緊急關閉

依 2026-12-02 架構審查第 7 項：
- **立即止血**：由使用者決定，或主對話在使用者同意後，以暫時啟用的 `naver-prod-deployer` 執行 `aws lambda put-function-concurrency --reserved-concurrent-executions 0` 於正式 Go 函式。AI 提交立刻被 Lambda 節流而失敗，不會呼叫模型；Python 路由不受影響。這是 stack 外的手動變更，模板沒有保留並行數，漂移偵測也看不到這個屬性：恢復時執行 `aws lambda delete-function-concurrency`，再以 `aws lambda get-function-concurrency` 確認沒有殘留設定。帳戶並行上限 10 時能否把保留並行數設為 0 未經查證，5.4 演練時確認；不能設定時，立即止血改為以 `aws apigatewayv2 update-stage` 把正式 stage 中 AI 路由的 `RouteSettings` 暫時設為每秒 0 個請求、突發 0（AI 提交一律回 429，Python 路由不受影響）。這也是 stack 外的緊急修改：恢復時再以 `update-stage` 把 AI 路由設回模板的值（每秒 2 個請求、突發 5，詳細指標與 stage 預設相同），以 `aws apigatewayv2 get-stage` 確認與模板相同，並對 `prod-api-gateway` 做漂移偵測。模板沒有變更時重新部署只會得到空的 change set，不會把 stack 外的修改改回來，所以不以重新部署恢復（2026-12-03 實作 3.2 時修正；拿掉 AI 路由開關後，取代原本以 `EnableAiParser=false` 部署的備案）。
- **長期關閉**：修改 `infra/api-gateway.yaml` 移除 AI 路由、整合與呼叫權限（必要時一併移除 Python 的 `AI_IMAGE_HOSTS`），經 PR 並 bump 後端版號由 Backend CD 部署；並發布 Web 版本移除網站的「使用 AI 解析」開關。在那之前，立即止血的設定維持不動。

程序寫進 `apps/backend-go/README.md` 與 `infra/README.md`，並在上線驗收時演練一次立即止血與恢復。

### 上線順序

第一階段與 01 並行，不碰正式環境。第二階段在 01 合併並封存後進行；正式環境的變更在本變更合併前由本機依序完成，合併後由三個 CD 各自以空變更或映像更新收尾：
1. 使用者在 Secrets Manager 建立正式 secret 並寫入金鑰（金鑰只由使用者輸入），建議同時設定 Anthropic 用量上限。這一步可在第一階段完成。
2. 以 `naver-prod-deployer` 更新帳戶基礎 stack（正式 Go ECR 與執行角色的 `prod-ai-parser-*` 範圍）。`naver-prod-deployer` 平時停用：凡需要它的步驟（含步驟 1 的確認、3～5 與合併後的驗收），先由使用者以 `--profile naver-root` 暫時啟用，用完立即停用。
3. 以本分支的 Go 程式建置映像並推送到正式 Go ECR，經正式執行角色以 `infra/params/prod-ai-parser.json` 與 secret ARN 建立 `prod-ai-parser`。
4. 經正式執行角色以本分支的模板與正式參數檔（已移除 `EnableAiParser`）更新 `prod-photo-resources` 與 `prod-api-gateway`，`PythonImageUri` 沿用現有 digest；change set 應只含 `AI_IMAGE_HOSTS`、AI 路由、整合、呼叫權限、AI 路由的節流與 CORS 允許標頭。
5. 以 curl 驗收正式 AI 路由，並演練一次緊急止血與恢復。
6. 合併：Backend CD 發布後端版本（共用 stack 為空變更或只換映像）、Backend Go CD 發布 Go 版本（`prod-ai-parser` 換成 `main` 建置的映像）。PR #43 合併後兩個 CD 因 `AWS_ACCOUNT_ID` 為空而失敗，6.2 修正時依 CLAUDE.md 做 patch bump，實際發布 `backend-v1.7.1` 與 `backend-go-v1.0.1`、Web CD 發布 `web-v1.8.0`，Deploy Pages 部署一律顯示開關的建置。

從步驟 4 到合併之間，凍結其他會 bump 後端版號的合併：Backend CD 若以 `main` 上仍以開關控制 AI 路由、正式參數檔關閉它的模板更新，會移除剛上線的 AI 路由。

## Implementation Contract

**行為**：
- 正式網站顯示「使用 AI 解析」開關，預設關閉；關閉時送 `POST /api/photos` 與 `action: "download"`，開啟時送正式 `POST /api/photos/agent` 與 `Idempotency-Key`，兩者都以回傳的 `job_id` 查詢狀態與打包。
- 正式 AI 任務由正式 Go 函式解析，任務與 ZIP 存放在正式 bucket，正式 Python 能打包 AI 任務的照片。
- 正式 API 對 `POST /api/photos/agent` 超過每秒 2 個、突發 5 個的請求回 429；其他路由的節流不變。
- 瀏覽器對正式 API 的跨來源預檢得到 HTTP 204，允許來源 `*`、方法 `OPTIONS,POST`、標頭 `content-type,idempotency-key`；預檢不呼叫 Go 函式。
- 合併到 `main` 且 `apps/backend-go/VERSION` 沒有對應 tag 時，Backend Go CD 更新 `prod-ai-parser` 並建立 `backend-go-v<version>`；tag 已存在時略過並輸出 notice，註明 Go 程式、AI 解析器模板或參數檔自上一個 Go tag 以來是否變更。
- 把正式 Go 函式的保留並行數設為 0 時（若帳戶允許），AI 提交失敗且不呼叫模型，Python 路由正常。

**介面**：
- 參數檔：新增 `infra/params/prod-ai-parser.json`；四個共用參數檔移除 `EnableAiParser`。
- `infra/api-gateway.yaml`：AI 路由、整合與呼叫權限沒有條件；stage 的 `DependsOn` 含 AI 路由；正式 CORS `Mappings` 的允許標頭加上 `idempotency-key`；只在正式時 AI 路由的 `RouteSettings`；沒有 `OPTIONS` 路由。`infra/photo-resources.yaml`：Python 一律有 `AI_IMAGE_HOSTS`。
- `apps/backend-go/VERSION`、tag `backend-go-v<version>`、reusable workflow 與 `backend-go-cd.yml`。
- `apps/web`、`.github/workflows` 與 `infra/README.md` 都不再有 `VITE_ENABLE_AI_PHOTO_PARSER`，表單在每個建置都顯示預設關閉的開關。

**失敗模式**：
- 正式 secret 不存在或無權讀取時，Go 依既有規則把它視為設定錯誤，AI 提交回 503，不影響 Python 路由。
- 帳戶的 10 個並行數用盡時，Lambda 節流新的呼叫：AI 提交失敗，Web 對帶鍵的請求依既有規則重試，仍失敗時顯示錯誤；其他函式也可能同時被節流。
- `prod-ai-parser` 更新失敗時 CloudFormation 回滾，Backend Go CD 失敗且不建立 tag。
- 在 `prod-ai-parser` 存在之前就以拿掉開關的模板更新正式 API stack 時，API stack 因匯入不到 Go 函式 ARN 而更新失敗並回滾。
- 第二階段 rebase 出現版號檔以外的衝突時，停下並回報，代表 01 改動了第一階段的檔案。

**驗收**：
- `infra/contract` 檢查：正式 CORS 的允許標頭含 `idempotency-key`、允許來源與方法不變、模板沒有 `OPTIONS` 路由；模板與參數檔沒有 `EnableAiParser` 與 `AiParserEnabled`、AI 路由在兩個環境都存在且 stage 依賴它；AI 路由的 `RouteSettings` 只在正式存在、stage 的其他節流不變；正式參數檔的內容與不含帳號 ID；帳戶模板的正式 Go 範圍與 ECR；reusable workflow 與兩個呼叫端的結構（來源條件、權限分配、映像標籤格式、傳入參數檔、Go 為 Skip 與 Backend 為 Fail、各自依來源條件決定 group 的 workflow 層級 concurrency、build 與 deploy 的版號等於 main 宣告的版號、deploy job 的 docker 白名單）；Backend Go CI 的觸發路徑含正式 AI 解析器參數檔。`cfn-lint` 與 `actionlint` 通過。
- Web 單元測試驗證沒有任何 AI 相關建置設定時也顯示開關，且開關預設關閉、送 Python 路徑；`privacy-parity.test.ts` 通過。
- 合併前以 curl 對正式 API 驗證：AI 提交與狀態查詢、01 驗收使用的桌面版測試文章得到 23 張照片、AI 任務打包下載、AI 路由與 `/api/photos` 的預檢標頭、AI 路由的 429，並演練緊急止血與恢復。
- 合併後三個 CD 與 Deploy Pages 成功，以 Claude in Chrome 在正式網站開啟開關完成一次解析與下載。

**範圍**：
- **範圍內**：移除 `EnableAiParser` 開關、正式參數檔、API 模板的正式 CORS 允許標頭與 AI 路由節流、帳戶模板的正式 Go 範圍、reusable workflow、Go 版號與 Backend Go CD、拿掉網站的 AI 建置旗標、Web 測試、隱私政策四語系、CLAUDE.md 與 README（含緊急關閉程序）、正式上線與驗收、第一階段的分支與 worktree。
- **範圍外**：Python 路由的節流與其他設定、Go 的 CORS 處理與 `OPTIONS` 路由、Go 函式的保留並行數、模型更換、What's New 公告、Anthropic 用量上限、正式 Go 角色的權限邊界。

## Risks / Trade-offs

- [正式執行角色可以改寫 Python 角色的受管政策內容、建立 `prod-ai-parser-*` 角色並寫入任意內嵌政策，正式 Go 角色沒有權限邊界] → 合併到 `main` 的模板變更可以讓這些角色取得任意權限，包括帳戶管理權限；信任來源是 `main` 的審查與只允許 `main` 部署的 `production` environment。2026-12-03 使用者接受這個風險（PR #43 審查），README 寫明影響；正式 Go 角色的權限邊界與正式 Go ECR repository policy 的 `aws:sourceArn` 收窄留給後續的基礎設施 change。
- [帳戶模板只剩約 260 位元組，上限 51,200] → 下一次加入帳戶層級資源時，精簡註解很可能不夠；在後續的基礎設施 change 決定改經 S3 上傳模板或拆分模板，再補回這次精簡掉的說明註解。
- [模型費用被公開網址濫用] → AI 路由節流（每秒 2 個、突發 5 個）；建議使用者在 Anthropic Console 設定用量上限；有寫明且演練過的緊急止血程序。Go 沒有保留並行數，同時執行的解析數只受帳戶並行上限限制。
- [帳戶的 10 個並行數由所有函式共用] → 大量 AI 提交可能讓正式 Python 或其他專案的函式被節流；上線驗收記錄實際回應碼，必要時申請提高上限或以 ingest 調整節流值。
- [緊急止血的「保留並行數設為 0」在上限 10 的帳戶無法設定] → 5.4 演練確認；不行時改以 `update-stage` 把 AI 路由的節流暫時設為 0，事後以 `update-stage` 設回模板的值，以 `get-stage` 與漂移偵測確認。
- [拿掉開關後，長期關閉 AI 需要修改模板並發版] → 立即止血不依賴模板；長期關閉經 PR 審查與 Backend CD，至少要一次完整的 CI 與部署時間。
- [被呼叫的 workflow 讀不到 environment secret，或從被部署的 commit 載入] → 1.2 以 GitHub 文件確認；不成立時改為在兩個 CD 內嵌步驟，並以一致性檢查固定兩者一致。
- [第二階段 rebase 衝突] → 第一階段只改 01 不改的檔案；預期只有 `apps/web/package.json` 的版號衝突，其他衝突時停下回報。
- [兩條發版線之間的部署順序]（審查第 17 項，之後再說）→ 同一次合併同時改提供 export 的一方與匯入方時，CD 先後不定；README 記一條規則：先發提供 export 或讀取資料的一方（例如先有 `prod-ai-parser` 才能啟用 API 的 AI 路由，S3 任務格式改版時先發讀取方）。觸發條件：出現一次因順序失敗的部署後，再考慮自動化。
- [CORS 的實作分散]（審查第 15 項）→ 已解決：兩個環境都由 API Gateway 的 CORS 設定處理，允許的標頭寫在同一份模板的 `Mappings`，新增請求標頭只改一處。
- [隱私政策描述與實際送出的內容不符] → 依 `parser.go` 的模型請求撰寫，由使用者審閱。
- [正式 secret ARN 洩漏帳號 ID] → 只在本機建立 stack 時給定，不進 repo 或 GitHub。

## Migration Plan

第一階段與 01 並行；第二階段依「上線順序」的六個步驟進行，前五步在合併前完成並驗收。

回滾：
- 合併前：以 `main` 上的模板與正式參數檔（仍以開關關閉 AI 路由、CORS 允許標頭只有 `content-type`）經正式執行角色更新兩個共用 stack，移除 AI 路由與 `AI_IMAGE_HOSTS`；再關閉 termination protection（若有開啟）後刪除 `prod-ai-parser`（新建資源為 `RetainExceptOnCreate`，刪除 stack 會保留函式、角色與日誌群組，需依 `infra/README.md` 手動清除）。正式網站尚未部署一律顯示開關的 Web 版本，使用者看不到開關。
- 合併後：依「AI 費用的緊急關閉」先止血，再以長期關閉的步驟移除路由與網站開關。
