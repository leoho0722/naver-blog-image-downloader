## Context

`add-go-agent-photo-parser` 以 `infra/test-photo-resources.yaml` 與 `infra/test-api-gateway.yaml` 建立獨立的測試環境，決策「用 CloudFormation 管理獨立測試 API Gateway」與「用 CloudFormation 建立獨立測試基礎設施」的理由是「獨立 API ID 隔離自動部署」，並由版控重建測試資源。本變更沿用這兩項決策：測試與正式仍是各自獨立的 stack 與 API，只把模板改成兩個環境共用，Go AI 解析器的運算資源另放一份模板。

正式環境的現況（依 repo 內容）：
- Python Lambda 為容器映像函式，手動建立。`.github/workflows/backend-cd.yml` 以 `secrets.AWS_ACCESS_KEY_ID` 登入，推映像到 `secrets.AWS_ECR_REPOSITORY_URI` 的版本標籤，執行 `aws lambda update-function-code`，以 `update-function-configuration` 覆寫記憶體 2048 MB、逾時 120 秒並合併 `S3_BUCKET_NAME`，再於「Update IAM policy」步驟以 `create-policy-version` 改寫客戶受管政策並附加到角色。該政策含 `whatsnew/` 讀寫、帶 prefix 條件的 `ListBucket`、`packages/` 的 `s3:HeadObject` 與只針對未帶版本函式 ARN 的自呼叫。checkout 未指定 ref，取得的是 `main` 最新 commit；workflow 層級授予 `contents: write`；版號的 tag 已存在時 CD 失敗（根目錄 `CLAUDE.md` 版號表的 Fail）。
- S3 bucket 與受管政策由 `apps/backend/scripts/setup-aws-resources.sh` 建立；生命週期只有 `jobs/` 一條（一天到期）。bucket 的 `whatsnew/` 由 `/api/whatsNew` 路由提供，`apps/backend/scripts/manage_whats_new.py` 以本機 `.env` 的金鑰管理其內容（以 `setdefault` 載入，`.env` 中的金鑰優先於 `AWS_PROFILE`）。
- API Gateway 為 HTTP API、stage `default`，repo 內沒有定義。兩個環境的 CORS 都由 API Gateway 的 CORS 設定處理（正式：來源 `*`、方法 `POST` 與 `OPTIONS`、標頭 `content-type`）；HTTP API 設定 CORS 後會覆寫後端回傳的 CORS 標頭，因此 Python `response_builder.py` 回傳的 `*` 不是實際生效的值。測試環境的 stage 為 `test`、權限用內嵌政策、生命週期另有 `packages/`，測試 Python 函式另有 `AI_IMAGE_HOSTS`（打包 AI 任務時讀取）。現行測試模板是單向分層：運算 stack 輸出函式 ARN，API stack 建立所有路由。
- 函式名稱、ECR 網址、bucket 名稱與區域存放在 GitHub repository secrets；repo 為公開、允許 fork，只有第一次貢獻者的 workflow 需要核准；Actions 的 log 與執行摘要對外可見。
- Backend CD 與 Web CD 以 `workflow_run` 接在 Backend CI、Web CI 之後，只篩選 `branches: [main]` 與 `conclusion == 'success'`。依 GitHub 文件，`branches` 比對的是觸發端 workflow 執行的分支，fork 的 PR 從名為 `main` 的分支發出時同樣符合；`workflow_run` 執行時的 `GITHUB_REF` 是預設分支，因此 `production` environment「只允許 main」的規則也會放行。`web-cd.yml` 目前會 checkout `github.event.workflow_run.head_sha` 並帶 `LKAI_*` 金鑰與 `contents: write` 執行 repo 內的本地 action。
- 模板一致性測試目前在 `apps/backend-go/infra_contract_test.go`（Go Lambda 的 `package main`），以自寫的 `yamlNode` 解析「key: value」與巢狀區塊，不處理清單、flow 序列與 `Fn::If`。
- 2026-12-02 以 `naver-prod-deployer` 盤點的正式現況（細節見本變更目錄的 `prod-inventory.md`）補充與修正了上述內容：
  - 帳戶不是本專案專用：另有 `x-media-downloader`、`xmd-github-cd`、`swiftui-sharing-news-backend` 等其他專案的 stack、函式、API 與 ECR repository。
  - 帳戶的 Lambda 並行上限為 10、未保留並行數為 10，由帳戶內所有函式共用。
  - GitHub OIDC provider 已存在，屬於 stack `xmd-github-cd` 的 `GitHubOidcProvider`（以 `CreateProvider` 條件建立，`DeletionPolicy` 與 `UpdateReplacePolicy` 皆為 `Retain`）。本 repo 的 OIDC `sub` 為預設格式（`use_immutable_subject: false`），`x-media-downloader` 已改用不可變格式。
  - 正式 API 另有 Lambda 主控台建立觸發器時產生的 `ANY /naver-blog-image-downloader` 路由（Python 沒有此路徑，回 404）。三條路由各有獨立整合，整合 URI 為函式 ARN 本身；三個呼叫權限的 `SourceArn` 為 `<API>/*/*/<路徑>` 且沒有 `SourceAccount`。API 與 stage 的描述為 `Created by AWS Lambda`，stage 開啟 `DetailedMetricsEnabled`，沒有標籤。
  - 正式函式有 Function URL（`AuthType: NONE`）與兩條允許任何人經由它呼叫函式的資源政策；公開 Pages 的 JS、`mobile-v1.6.1` 與 repo 歷史都沒有使用它。環境變數另有 `DEBUG_MODE=true`（只控制 debug log），描述為空字串，日誌保留 7 天。
  - 正式執行角色路徑為 `/service-role/`，附加兩個客戶受管政策：Lambda 主控台產生的 `AWSLambdaBasicExecutionRole-<UUID>`（含整個區域的 `logs:CreateLogGroup`）與 `naver-blog-downloader-async-policy`（已有 5 個版本，達 IAM 上限）。
  - 正式 bucket 開啟版本控制，生命週期只有 `jobs/` 一天到期，沒有舊版本到期與 `packages/` 規則；加密設定含 `BlockedEncryptionTypes: [SSE-C]`。
  - 正式 ECR repository 標籤可變、不掃描、沒有生命週期，現有 64 個映像；兩個測試 repository 標籤不可變、推送時掃描；三者的 repository policy 都是 Lambda 自動產生的版本。

CloudFormation 與 AWS CLI 的相關行為（AWS 文件「Resource type support」「Considerations during an import operation」「Drift-aware change sets」「DeletionPolicy attribute」與 AWS CLI `cloudformation deploy` 參考）：本變更用到的資源類型都支援匯入（含 `AWS::Lambda::Url` 與 `AWS::Lambda::Permission`），`AWS::IAM::Policy` 不支援；`AWS::ApiGatewayV2::Integration` 不支援漂移偵測。`AWS::S3::Bucket` 的 `ServerSideEncryptionRule` 支援 `BlockedEncryptionTypes`。`DeletionPolicy` 也適用於更新時被刪除的資源，但文件沒有寫明資源被移出模板時套用哪一版模板的值；`AWS::IAM::ManagedPolicy` 的文件沒有說明政策已有 5 個版本時更新會怎麼處理。每個匯入資源都要有 `DeletionPolicy`（任何值皆可）；匯入那一次不能建立、刪除或修改其他資源，也不能新增或修改 Outputs；CloudFormation 不檢查模板與實際設定是否一致；一般 change set 只比對新模板與上次部署的模板，不看實際狀態；漂移偵測只比對模板有寫出的屬性，模板未建模的非預設值不會被發現。`AWS::Lambda::Permission` 的任何屬性變更都會替換資源。`DeletionPolicy: Retain` 在資源被移出模板或 stack 刪除時保留實體資源；`RetainExceptOnCreate` 在建立該資源的那次操作回滾時刪除它，其餘時候保留；`UpdateReplacePolicy` 只支援 `Delete`、`Retain`、`Snapshot`。`aws cloudformation deploy` 更新既有 stack 時，未指定的參數使用 stack 既有的值。

## Goals / Non-Goals

**Goals:**

- 測試與正式環境由版控模板建立與更新；正式與測試的差異集中在參數檔與以功能命名的條件；Go AI 解析器的運算資源放在獨立模板，不進共用模板。
- 設定值的來源能在 PR 審查：設計上固定的值寫在模板，公開的環境識別值寫在 repo 的參數檔並在每次部署明確傳入，只有含帳號 ID 或需保護的值存在 stack 中。
- 正式現有資源以匯入接管，API 網址、函式名稱、bucket 與其中資料不變，不停機；只套用經審查的預期差異。
- CD 以 GitHub OIDC 取得權限受限的部署角色更新正式環境，不再使用長期金鑰；同帳號內的測試部署無法影響正式資源。
- Backend CD 與 Web CD 只處理本 repo 推送到 `main` 的 commit；fork 或 PR 觸發的 CI 不會讓任何 CD job 執行。
- 執行第三方程式碼（套件安裝、映像建置）的 job 不持有 OIDC 或 repo 寫入權限。
- 正式環境的執行設定改以模板為唯一來源，移除會覆寫設定的手動腳本與 CD 步驟；部署成功但功能壞掉時有寫明的回復路徑。

**Non-Goals:**

- 正式環境啟用 Go AI 解析器或 AI 路由：由接續的 `02-launch-ai-parser-in-production` 處理。
- 把 GitHub Pages 納入 IaC，或改變 Web 的建置與 Pages 部署流程（Web CD 只加來源檢查）。
- 在 repo 記錄帳號 ID 或含帳號 ID 的 ARN、URI。
- 調整正式環境的記憶體、逾時、CORS 與既有 IAM 權限範圍（自呼叫權限的補強與移除未使用的公開入口除外）。
- 為正式 Lambda 執行角色加上權限邊界（見「帳戶層級基礎 stack」的信任假設）。
- 管理帳戶的 GitHub OIDC provider：它屬於另一個專案的 stack，本專案只參照（見「帳戶層級基礎 stack」）。
- 為 Go 函式設定保留並行數（見「不設定保留並行數」）。
- 處理正式 bucket 的儲存累積（版本控制沒有舊版本到期、`packages/` 沒有到期規則）：本變更如實重現，另行追蹤。
- 為 `whatsnew/` 內容管理另設專用身分：2026-12-02 架構審查第 8 項，使用者決定不處理：What's New 之後會由 `03-remove-whats-new` 整個移除，在那之前沿用 `naver-prod-deployer`。

## Decisions

### 共用模板與 AI 解析器模板

`infra/photo-resources.yaml`（Python Lambda、執行角色、受管政策、S3、日誌群組）與 `infra/api-gateway.yaml`（HTTP API、stage、這個 API 的全部路由、整合、CORS、呼叫權限）由測試與正式共用，以參數 `Environment`（`AllowedValues: [test, prod]`）區分。`infra/ai-parser.yaml` 只放 Go AI 解析器的運算資源：Go Lambda、執行角色、日誌群組與 Anthropic secret 權限，並輸出 Go 函式 ARN。

API 模板擁有自己 API 的全部路由（2026-12-02 架構審查第 2 項，使用者選方案 A）：`/api/photos/agent` 路由、整合與呼叫權限放在 `infra/api-gateway.yaml`，只在參數檔的 `EnableAiParser` 為 `true` 的環境建立，並以 `Fn::ImportValue` 取得 AI 解析器 stack 輸出的 Go 函式 ARN。依賴因此是單向且 CloudFormation 看得到：`ai-parser` 匯入 `photo-resources` 的 bucket，`api-gateway` 匯入兩者的函式 ARN；AI 解析器 stack 在 API stack 仍匯入其輸出時不能被刪除。Go 映像更新只動 `ai-parser`，不動 API。

AI 解析器模板也接受 `test` 與 `prod`，所有資源名稱由 stack 名稱產生（例如 `${AWS::StackName}-go-photo-parser`），兩個環境的差異只有以功能命名的條件（例如是否套用權限邊界）。本變更只部署 `test-ai-parser`：沒有正式環境的 AI 解析器參數檔，Backend CD 也不部署此模板；正式部署由 `02-launch-ai-parser-in-production` 加入參數檔與 CD。Go 資源不放進共用模板：Go 與 Python 由各自的 CD 與版號部署，photo-resources 的變更只牽動 Python 的正式部署。

stack 命名為 `<環境>-photo-resources`、`<環境>-ai-parser`、`<環境>-api-gateway`。資源的邏輯 ID 不含環境字樣，因此測試環境以刪除舊 stack 再建立新 stack 的方式遷移，測試資料可捨棄。

替代方案：AI 路由放在 AI 解析器模板（本變更先前的設計）。缺點是正式環境要在 API stack 對 AI 路由節流時，兩個 stack 會形成 CloudFormation 看不到的互相依賴，重建要分三步、調整節流值要 bump Python，使用者改選方案 A。同一份模板以條件決定是否建立 Go 運算資源：只改 Go 也會觸發 Python 的正式 CD，不採用。

### 參數與設定值的來源

依 2026-12-02 架構審查第 1 項，每個值依性質放在三個地方之一，`infra/README.md` 列出完整對照表：
1. **設計上固定的值**：模型、圖片主機清單、節流值、記憶體、逾時、生命週期規則、bucket 版本控制、日誌保留天數、正式 API 的 CORS、stage 與函式的描述、詳細指標開關、`DEBUG_MODE`。寫在模板，兩個環境不同時用以 `Environment` 為鍵的 `Mappings`，不做成參數。改這些值就是改模板，經 PR 審查後由對應的 CD 部署。
2. **公開的環境識別與開關**：`Environment`、正式資源名稱（已在 repo 或 Pages 公開，含角色路徑與兩個受管政策名稱）、`EnableAiParser`、GitHub 的不可變 `sub` 前綴（owner 與 repo 的數字 ID 是公開值）。寫在 repo 的參數檔 `infra/params/<stack 名稱>.json`，每次部署（CD、測試部署 workflow、本機）都明確傳入；參數檔加入對應 CI 的觸發路徑。
3. **含帳號 ID 或需保護的值**：Anthropic secret ARN、測試 Web 來源。只在本機首次建立 stack 時給定，之後的部署不傳入，由 `aws cloudformation deploy` 沿用 stack 既有的值（AWS CLI 文件明載的行為，3.1 實際確認）；`infra/README.md` 列出這些值與重建時的取得方式。

GitHub 只存一個 environment secret `AWS_ACCOUNT_ID`（2026-12-02 架構審查第 14 項）：部署角色 ARN、執行角色 ARN 與 ECR repository URI 都由 workflow 以帳號 ID、區域與公開的命名規則組成；ECR repository 名稱寫在帳戶基礎 stack 的參數檔。`configure-aws-credentials` 設定 `mask-aws-account-id: true`，secret 本身也會被 GitHub 遮蔽。區域存為 environment 變數 `AWS_REGION`。

替代方案：所有值都靠「沿用 stack 前值」。缺點是改模板預設值不會影響既有 stack 而且不報錯，模板不再代表實際狀態，不採用。

### stack 之間的介面

每條依賴都以 export 傳遞，名稱以 `${Environment}-` 開頭，匯入方一律以 `Fn::ImportValue` 取得、不重新推導：

| 提供方 | export | 匯入方 |
| --- | --- | --- |
| `<環境>-photo-resources` | `<環境>-PhotoBucketName` | `<環境>-ai-parser` |
| `<環境>-photo-resources` | `<環境>-PythonFunctionArn` | `<環境>-api-gateway` |
| `<環境>-ai-parser` | `<環境>-GoFunctionArn` | `<環境>-api-gateway`（只在 `EnableAiParser` 為 `true`） |

API ID 與 stage 名稱只作為 `<環境>-api-gateway` 的 Outputs，不 export（沒有匯入方，也不讓測試 API ID 經過其他 stack）。export 被匯入後不能改名或移除，名稱由一致性測試固定。建立順序為 photo-resources → ai-parser → api-gateway。正式環境的 export 在匯入完成後的那一次更新加入（匯入時不能新增 Outputs），02 不必為了輸出再改共用模板。

### 條件以功能命名

依 2026-12-02 架構審查第 11 項，資源只引用以功能命名的條件，例如 `UsePermissionsBoundary`、`ThrottleWholeStage`、`HasWhatsNewRoute`、`AiParserEnabled`；這些條件只在 `Conditions` 區塊由 `Environment` 或參數推得一次。兩個環境都由 API Gateway 處理 CORS（1.2 盤點確認），正式的來源、方法與標頭寫在以 `Environment` 為鍵的 `Mappings`，測試的來源取自受保護參數 `WebOrigin`；兩者都沒有（測試第一次建立時沒給 `WebOrigin`）時，API 與 bucket 都不設 CORS，以條件判斷是否有來源（PR #40 審查：原本 API 會送出空字串的來源）。正式與測試的每一項差異、存在的原因與日後收斂的條件寫進 `infra/README.md`，不只留在本變更目錄的 `prod-inventory.md`，避免封存後失去紀錄。

### 正式資源以匯入方式接管

依 2026-12-02 架構審查第 4 項，以分支上的 commit 順序取代 `ImportMode` 參數，正式 stack 與帳戶基礎 stack 用同一套做法：
1. 以 `naver-prod-deployer` 盤點現況（見「本機操作身分 naver-prod-deployer」；2026-12-02 完成，結果在 `prod-inventory.md`），含整合的 payload 版本、逾時與 URI、角色上所有附加的受管政策，以及 Lambda 的映像設定（`ImageConfig`）、`EphemeralStorage`、`Architectures`、`LoggingConfig`、非同步呼叫設定（`EventInvokeConfig`）與保留並行數；模板必須寫出所有與預設值不同的屬性，否則漂移偵測看不到。
2. **匯入用的 commit**：模板的正式那一側完全等於現況，含 Function URL 與其兩條公開權限、`ANY /naver-blog-image-downloader` 路由與其整合和權限、兩個受管政策與 `/service-role/` 角色路徑，API 與 stage 不帶標籤；不含 Outputs 區段、不含任何正式尚不存在的資源（`EnableAiParser` 為 `false`）、自呼叫權限不含 `:*`，每個資源設 `DeletionPolicy: Retain`，API 整合的函式 ARN 以 `!Sub` 組成（此時還沒有 export 可匯入）。以這個 commit 對 `prod-photo-resources` 與 `prod-api-gateway` 建立 `IMPORT` change set，`--role-arn` 指定正式 CloudFormation 執行角色，`PythonImageUri` 使用現有函式的映像 digest；resources-to-import 檔放在 repo 外。這個 commit 是只用於匯入的過渡版本：`infra/contract` 中檢查刪除政策分類、export 與自呼叫 `:*` 的斷言在它上面預期失敗，匯入後的 commit 恢復通過。
3. 匯入後執行漂移偵測；有差異就在分支上修正模板正式那一側並更新，直到漂移偵測沒有差異。整合不支援漂移偵測，改以盤點結果逐項比對。
4. **匯入後的 commit**：加入自呼叫權限的 `:*`、兩個 stack 的 Outputs 與 export、API 與 stage 的 `Environment` 標籤、依「資源的刪除政策與防誤刪」調整刪除政策（含即將移除的 Function URL、其權限與 `ANY` 路由的整合和權限改為預設刪除行為）、整合改以 `Fn::ImportValue` 取得函式 ARN（值不變，不觸發替換）。`naver-blog-downloader-async-policy` 已有 5 個版本，CloudFormation 文件沒有說明此時更新的行為，因此執行前在使用者同意後刪除它的非預設舊版本（預設版本不動），執行後記錄版本數，確認 CloudFormation 是否自行清除舊版本。以同一個 `PythonImageUri` 產生一般更新的 change set，內容應只包含這些預期差異，交使用者逐項確認後執行，再對兩個 stack 開啟 termination protection。stack 之後沿用正式執行角色。
5. **移除公開入口的 commit**：見「移除正式環境未使用的公開入口」。

`infra/README.md` 把這套程序寫成日後重新匯入時的步驟。不使用 drift-aware change set（`REVERT_DRIFT`）：它會把未建模的實際值改回模板值，並移除 stack 外附加的政策，風險高於上述「先對齊再套用」。

替代方案：重建正式資源後切換 API 網址。使用者選擇匯入，以保留 API 網址與 `whatsnew/` 資料、避免停機。以 `ImportMode` 參數切換兩種模式（本變更先前的設計）：一次性用途卻留下永久的條件分支與參數，且不處理 Outputs，不採用。

### 資源的刪除政策與防誤刪

依 2026-12-02 架構審查第 3 項，依資源性質分類，一致性測試檢查分類表：
- **持有資料或對外識別的資源**（S3 bucket、HTTP API 與 stage、Lambda 函式、IAM 角色與受管政策、日誌群組、ECR repository）：最終模板一律 `DeletionPolicy: RetainExceptOnCreate`：本變更新建的資源在建立失敗回滾時會被刪除、下次部署可以重建，對匯入的正式資源則等同 `Retain`（匯入不算建立）；`UpdateReplacePolicy` 都是 `Retain`。`DeletionPolicy: Retain` 只出現在匯入用的過渡 commit（匯入時每個資源都必須有刪除政策）與帳戶基礎 stack 的三個 ECR repository。
- **可由模板重建的附屬資源**（Route、Integration、`AWS::Lambda::Permission`）：匯入時與其他資源一樣先設 `Retain`，匯入後的 commit 改為預設的刪除行為；新建的直接用預設行為。從模板刪掉的路由或權限因此會真的從 AWS 移除，替換 `Lambda::Permission` 也不會留下舊授權。
- **即將移除的 Function URL**（`AWS::Lambda::Url`）：只存在於匯入用與匯入後的 commit；匯入時設 `Retain`，匯入後的 commit 改為預設刪除行為，再由下一個 commit 移除。最終模板不含這個資源類型。

誤刪 stack 改在來源阻擋：正式 stack 與帳戶基礎 stack 開啟 termination protection，部署角色與執行角色都沒有 `cloudformation:DeleteStack`。刪除測試 stack 後保留的資源依 `infra/README.md` 的步驟清除。不使用 `AWS::LanguageExtensions`。

### 帳戶層級基礎 stack

`infra/account-bootstrap.yaml` 以 stack 名稱 `naver-account-bootstrap`（不落在 `prod-*`、`test-*` 前綴內）管理以下資源，刪除政策依上節分類：
- 每個環境一個部署角色（命名 `naver-deploy-<環境>`）：只能操作名稱以自己環境前綴（`prod-*` 或 `test-*`）開頭的 stack、推送自己環境的 ECR repository、把自己環境的執行角色交給 CloudFormation（`iam:PassRole`），沒有 `cloudformation:DeleteStack`。信任帳戶內既有的 GitHub OIDC provider（見下方），要求 audience `sts.amazonaws.com`；`sub` 以參數 `GitHubSubjectPrefix`（不可變格式 `repo:leoho0722@73574800/naver-blog-image-downloader@1207857578`，寫在參數檔）組成，正式只信任 `<前綴>:environment:production`，測試只信任 `<前綴>:environment:test`。
- 每個環境一個 CloudFormation 執行角色（命名 `naver-cfn-exec-<環境>`），實際建立與修改資源的權限放在這裡，並具備 CloudFormation 處理資源時需要的讀取權限（Get、List、Describe）：
  - 正式執行角色只能管理以參數傳入的正式資源：函式、角色、受管政策、bucket、日誌群組，以及以參數傳入的正式 API ID 底下的 API Gateway 資源（`/apis/<ProdApiId>` 與其子資源）。
  - 測試執行角色只能管理名稱以 `test-` 開頭的函式、角色、受管政策與 bucket、`/aws/lambda/test-*` 日誌群組、`test/*` secret，以及下述範圍的 API Gateway 資源；明確拒絕正式 API ID 與正式資源名稱。建立或更新角色時必須附上權限邊界 `naver-test-boundary`（以 `iam:PermissionsBoundary` 條件限定），並明確拒絕 `iam:DeleteRolePermissionsBoundary` 與改成其他邊界的 `iam:PutRolePermissionsBoundary`。
  - API Gateway 的範圍（2026-12-02 查證後使用者決定）：HTTP API 本身與 stage 依標籤限定，建立時以 `aws:RequestTag/Environment` 要求 `test`，修改與刪除時以 `aws:ResourceTag/Environment` 比對 `test`；路由、整合與 deployment 等不能加標籤的子資源，允許 `/apis/*` 底下的操作，並明確拒絕以參數傳入的正式 API ID（`/apis/<ProdApiId>` 與其子資源）。另以一致性檢查（任務 2.3）確保共用模板中每個路由、整合與 stage 的 `ApiId` 都是指向同一份模板內 HTTP API 資源的 `!Ref`，讓 CloudFormation 只會改到自己建立的 API。
  - 權限邊界 `naver-test-boundary` 只套用在測試 Lambda 的執行角色上，只涵蓋它們執行時需要的權限：測試 bucket 的物件讀寫與列出、`log-group:/aws/lambda/test-*` 的寫入日誌、呼叫 `test-` 函式、讀取 `secret:test/*`。邊界不含 API Gateway、IAM、sts 與建立日誌群組的權限（PR #40 審查：原本與測試執行角色相同範圍的 API Gateway 權限已移除，管理 API 的權限只在測試執行角色上）。

查證依據（AWS 文件「Tagging API Gateway resources」的支援資源清單、「Using tags to control access to API Gateway REST API resources」與 Service Authorization Reference「Amazon API Gateway Management V2」）：子資源繼承父資源標籤只記載於 REST API（V1）；HTTP API（V2）只有 Api、Stage、DomainName、VpcLink 能加標籤，路由與整合不能加標籤，文件也沒有說明會以所屬 API 的標籤授權。V2 建立 API（`apigateway:POST`）的條件鍵列有 `aws:RequestTag`，Api 與 Stage 的修改與刪除列有 `aws:ResourceTag`。`CreateIntegration` 另對應 `iam:PassRole`（只在整合帶 credentials 角色時需要，本專案的整合沒有），`CreateStage` 對應 `apigateway:POST` 與 `apigateway:PUT`。因此原設計「帶 `Environment=test` 標籤的 API Gateway 資源」對路由與整合不成立。替代方案：依測試 API ID 限定（範圍最窄，但每次重建測試 API 都要先在本機更新帳戶 stack），以及照原設計在 3.1 實測（文件未載明，實測成功也證明不了限制對其他 API 有效），都不採用。
  - 兩個執行角色都明確拒絕修改 `naver-deploy-*`、`naver-cfn-exec-*` 與權限邊界政策；兩者都具備 Lambda 拉取自己環境映像所需的 ECR 權限（`BatchGetImage`、`GetDownloadUrlForLayer`）。
- 三個 ECR repository（正式 Python、測試 Python、測試 Go），以匯入接管；名稱寫在本 stack 的參數檔，repository policy、標籤可變性與掃描等於盤點結果；生命週期改為「保留最近 10 個映像，不分標籤」（設計值；ECR 生命週期只能依數量、時間與標籤篩選，表達不了「使用中的 digest」）。正式 repository 只有 Backend CD 會推送，所以等同保留最近 10 個發版映像，回復時需要的前幾版映像因此仍在。

此 stack 定義 CD 自己的權限，由本機以 `naver-prod-deployer` 部署，不由 CD 部署；匯入同樣依「正式資源以匯入方式接管」的 commit 順序（先匯入三個 ECR repository，再以下一個 commit 加入角色、邊界與輸出）。帳戶內還有其他專案的資源（`x-media-downloader`、`xmd-github-cd`、`swiftui-sharing-news-backend` 等），部署角色、執行角色與權限邊界一律以名稱前綴、參數傳入的正式資源名稱與標籤限定，不涵蓋它們。

GitHub OIDC provider 不由本 stack 管理（2026-12-02 盤點後使用者決定共用既有 provider）：同一帳戶的同一網址只能有一個 provider（ARN 由網址組成），既有的 provider 屬於 `xmd-github-cd`，無法匯入也不能另建。部署角色以 `arn:${AWS::Partition}:iam::${AWS::AccountId}:oidc-provider/token.actions.githubusercontent.com` 參照它；各專案的角色各自以 `sub` 限定 repo，共用 provider 不會讓兩個專案取得對方的權限。依賴關係寫進 `infra/README.md`：`xmd-github-cd` 對它設了 `Retain`，刪除那個 stack 時 provider 仍保留；若 provider 日後被移除，需在中立的 stack 重新建立後再部署本 stack。替代方案：把 provider 搬到兩個專案共用的中立 stack，需要修改另一個專案的 stack，不採用。本機的 `naver-prod-deployer` 與 `naver-test-deployer` 需要對各自環境執行角色的 `iam:PassRole`，讓匯入、測試重建與正式更新在合併前就經由執行角色進行。GitHub 的 `production` 與 `test` environment 都把部署分支限定為 `main`。

信任假設：正式執行角色能改寫正式 Lambda 執行角色的受管政策，Lambda 程式因此可取得任何權限；部署角色與執行角色上的拒絕只約束它們自己。實際效果是「能把 commit 合併到 `main` 的人等同擁有帳戶管理權限」，由 GitHub 的合併權限與 CD 來源檢查守住。為正式 Lambda 角色加上不縮減現有權限的邊界留待後續變更。

OIDC `sub` 採用不可變格式（2026-12-02 使用者決定，與 `x-media-downloader` 一致）：5.1 在使用者同意後啟用本 repo 的 `use_immutable_subject`，`sub` 因此帶有 owner 與 repo 的數字 ID，repo 改名或他人建立同名 repo 時無法冒用。repo 轉移到其他 owner 時 owner ID 會改變，需更新參數檔的 `GitHubSubjectPrefix`；README 註明此事。

替代方案：部署角色直接擁有建立資源的權限，或執行角色不設邊界。同帳號內測試部署會部署任意分支的程式，必須防止它建立高權限角色或改寫正式資源，不採用。

### 識別值的保護目標

真正要保護的是帳號 ID 與含帳號 ID 的 ARN、URI，以及測試 API 網址（由 API ID 與區域組成）。帳號 ID 只存為 GitHub environment secret `AWS_ACCOUNT_ID`（見「參數與設定值的來源」），log 中的帳號 ID 由 `mask-aws-account-id: true` 遮蔽。正式資源名稱（函式、角色、受管政策、bucket、ECR repository 名稱）與區域寫在參數檔或 environment 變數，這些名稱有些已在 repo 或 Pages 中公開，不另外隱藏；GitHub owner 與 repo 的數字 ID 也是公開值，寫在帳戶基礎 stack 的參數檔。測試 API ID 不經過任何 export、參數或 workflow：只在 `test-api-gateway` 的 Outputs，workflow 不讀取。測試 Web 來源與 Anthropic secret ARN 不放進 GitHub 或 repo，只在 stack 中沿用前值。模板與參數檔不寫死帳號 ID，以 `${AWS::AccountId}` 取得；resources-to-import 檔與本機的受保護參數放在 repo 外；驗收紀錄與 `prod-inventory.md` 不寫入帳號 ID、ARN 或測試 API 網址。

### CD 只部署 main 上由 push 觸發的 commit

Backend CD 與 Web CD 的每個 job 都以 `if` 要求：`github.event.workflow_run.conclusion == 'success'`、`github.event.workflow_run.event == 'push'`、`github.event.workflow_run.head_repository.full_name == github.repository`、`github.event.workflow_run.head_branch == 'main'`。checkout `head_sha` 後先取得 `origin/main`，以 `git merge-base --is-ancestor "$HEAD_SHA" origin/main` 確認該 commit 位於 `main`，不符合就讓 job 失敗。一致性測試檢查兩個 CD 的每個 job 都帶上述條件與確認步驟。

依據：GitHub 文件說明 `workflow_run` 的 `branches` 比對觸發端執行的分支、`GITHUB_REF` 為預設分支；GitHub Security Lab 建議排除 `pull_request` 觸發的情況；fork 的 run 可能與上游有相同的分支名稱。未對正式環境實測。

### Backend CD 改用 CloudFormation 部署

`backend-cd.yml` 的 workflow 層級權限改為 `{}`，`concurrency` 設在 workflow 層級（以整個 run 為單位序列化，不取消進行中的 run；2026-12-02 架構審查第 10 項），拆成三個 job，三者都帶上一節的來源條件：
1. `build`：權限只有 `contents: read`；checkout `head_sha`（`persist-credentials: false`）並確認在 `main`；版號檢查（`backend-v<version>` tag 已存在時 job 失敗，沿用 `CLAUDE.md` 的 Fail；`head_sha` 的版號不等於 `origin/main` 當下宣告的版號時也失敗，`deploy` job 在部署前再比對一次，見下方 concurrency 的說明）；建映像（`--provenance=false --sbom=false`），以 `docker save` 存成檔案並上傳為 artifact（保存 1 天）。這個 job 沒有 AWS 權限，映像建置中的 pip 與 Playwright 安裝在 Docker 建置容器內執行。
2. `deploy`：`needs: build`，`environment: production`，權限只有 `id-token: write` 與 `contents: read`；checkout `head_sha`（`persist-credentials: false`）只取模板與參數檔；下載 artifact 並 `docker load`，不執行任何套件安裝或該 commit 的腳本；以帳號 ID 組成正式部署角色 ARN，以 OIDC 取得權限（`mask-aws-account-id: true`）；以標籤 `<version>-<commit 前 12 碼>` 推送到正式 ECR（同一個標籤已存在時沿用其 digest，代表同一 commit 的重跑）；`aws cloudformation deploy` 依序更新 `prod-photo-resources` 與 `prod-api-gateway`，每次傳入該 stack 的參數檔與 `PythonImageUri`（`<repository>@<digest>`），帶 `--capabilities CAPABILITY_NAMED_IAM`、`--role-arn`（正式執行角色）與 `--no-fail-on-empty-changeset`。
3. `release`：`needs: deploy`，權限只有 `contents: write`；checkout `head_sha` 並確認在 `main`（這個 job 的 checkout 刻意保留憑證，因為本地 action 要以它推送 tag；`build`、`deploy` 都是 `persist-credentials: false`），tag 與 Release notes（`PREVIOUS_TAG..HEAD`，路徑含 `apps/backend`、兩份共用模板與其參數檔）都建在部署的 commit 上；沿用現有的本地 action。

`concurrency` 設在 workflow 層級。架構審查曾建議加上 `queue: max` 以保留所有等待中的 run，但 GitHub 文件沒有明確支援這個屬性，所以沒有採用，接受預設的「新的等待 run 取代舊的」。group 名稱依來源條件決定（PR #40 第四輪審查）：`concurrency` 在 job 的 `if` 之前就生效，所以 fork 從名為 `main` 的分支發的 PR、手動觸發的 Backend CI、main 上失敗的 CI 等不合格的 run，即使三個 job 都被略過，也會進入同一個 group，取代等待中的合法部署。因此只有與 job `if` 相同四個條件都成立的 run 使用 `backend-cd`，其他 run 以 `run_id` 各自成組，不會取代任何 run。CD run 的排隊順序取決於 Backend CI 何時跑完，不一定是 commit 的先後，因此「後排隊的 run 一定較新」不成立（2026-12-02 程式碼審查）：較舊的 commit 可能在較新的版本部署後才執行，或取代較新版本的等待 run。所以 `build` 與 `deploy` 都要求 `head_sha` 的版號等於 `origin/main` 當下宣告的版號，不相等就失敗、不推送映像也不更新 stack，正式環境不會被換回舊版；較新版本的 run 若因此被取代而取消，要手動重跑它。

移除 `update-function-code`、`update-function-configuration` 與「Update IAM policy」步驟，不再讀取舊的 repository secrets。

photo stack 成功但 API stack 失敗時，正式函式已換成新映像而沒有 tag；重跑同一個 run 即可補完（同一個映像標籤沿用 digest、photo stack 為空變更、API stack 重試）。同版本、不同 commit 的部署（例如第一次部署失敗後修正又未 bump）會推送新標籤與新映像，不會沿用修正前的映像。模板或參數檔變更與程式變更一樣需要 bump 後端版號才會部署。

### 一致性檢查的位置與 CI 分工

依 2026-12-02 架構審查第 5 項，一致性檢查分三類放置：
1. **Go 常數與模板字面值的一致性**（AI 路由路徑對 `agentPhotoPath`、模型名稱規則、環境變數名稱、圖片主機清單對 Go 的核准清單）：留在 `apps/backend-go`，由 Backend Go CI 執行。
2. **模板不變量與 workflow 結構**（刪除政策分類、條件與輸出、export 名稱、權限邊界、IAM 信任與範圍、帳號 ID 掃描、各 workflow 的觸發條件、來源條件、權限分配、`needs`、environment、concurrency、映像標籤格式、只傳入參數檔與映像參數）：搬到獨立的 Go 模組 `infra/contract`，以 `gopkg.in/yaml.v3` 的 Node API 解析並保留 `!Ref`、`!If`、`!Sub`、`!ImportValue` 等標籤，提供依參數值求值條件的輔助函式；第一個測試先確認標籤保留可行。測試依模板分成子套件，各 CI 只檢查自己部署的模板。
3. **文字比對證明不了的行為**（部署 job 不執行該 commit 的腳本、摘要不含測試 API ID 或網址、映像確實以 digest 部署）：明列由 6.2 的驗收負責，不寫成看似涵蓋的測試；結構上可檢查的部分（例如部署 job 沒有 `run` 執行套件管理工具）仍由第 2 類檢查。

CI 分工：
- `backend-ci.yml` 的 `pull_request` 觸發路徑加入兩份共用模板、其參數檔、`infra/contract/shared/**` 與 `infra/contract` 的根套件（`*.go`、`go.mod`、`go.sum`）；`push` 只保留會影響正式部署的路徑（`apps/backend/**`、兩份共用模板、兩個正式參數檔與 workflow 本身），避免只改一致性檢查或測試參數的合併觸發 Backend CD 並因版號未 bump 而失敗（PR #40 審查）。新增模板檢查 job（`contents: read`、`persist-credentials: false`）：對兩份共用模板執行 `cfn-lint` 與 `infra/contract` 的共用模板子套件，作為部署前的關卡。
- `backend-go-ci.yml` 的觸發路徑縮為 Go 目錄、共用 fixtures、`infra/ai-parser.yaml`、`infra/api-gateway.yaml`（AI 路由字面值）、`infra/photo-resources.yaml`（Go 的一致性測試讀取其中的圖片主機清單）、AI 解析器參數檔與 `infra/contract/**`（AI 解析器子套件所在的模組），執行第 1 類檢查與 `infra/contract` 的 AI 解析器子套件。
- 新增 `infra-ci.yml`：在 `infra/**` 或 `.github/workflows/**` 變更時觸發，執行全部模板的 `cfn-lint`、`actionlint`，以及 `infra/contract` 的全部套件（`go test -race ./...`：根套件的模板載入、條件求值與化簡，加上四個子套件，修改根套件時所有依賴它的檢查都會重跑），並對 `infra/contract` 執行 `gofmt -l` 與 `go vet`；不接任何 CD。

因此任何 `infra/` 與 workflow 的變更都會被 lint，而 Backend CI 不需要編譯 Go Lambda 套件。`s3:HeadObject` 造成的動作名稱警告以受管政策資源層級的 `Metadata` 忽略；`Metadata` 只能放在資源層級，因此會忽略該資源上的這條規則，一致性測試另外確認該政策的動作清單等於盤點結果。

### Web CD 加上來源檢查

`web-cd.yml` 的 `version` 與 `release` job 套用「CD 只部署 main 上由 push 觸發的 commit」的條件與確認步驟，其餘發版流程不變（版號未 bump 時仍為 Skip）。Web 版號 `1.7.0` → `1.7.1`，合併時由 Web CD 實際走一次正向路徑。

### 測試環境手動觸發部署

新增 `.github/workflows/deploy-test.yml`，只以 `workflow_dispatch` 觸發並從 `main` 執行（受 `test` environment 的部署分支限制），輸入要部署的分支或 commit。workflow 層級權限 `{}`，`concurrency` 設在 workflow 層級。輸入以 `env:` 傳入 shell，不直接展開在指令中。
1. `build` job（`contents: read`，沒有 OIDC）：把輸入解析成 commit SHA，而且這個 commit 必須能從本 repo 的分支或 tag 到達，不以 SHA 直接向 GitHub 抓取（PR #40 第五輪審查：fork 或只存在於 pull request 的 commit 也抓得到，未經審查的 Go 程式會被部署成能讀取測試 Anthropic 金鑰的函式）；checkout 該 SHA（`persist-credentials: false`）到獨立目錄，只用來建 Go 與 Python 映像（`linux/amd64`、`--provenance=false --sbom=false`），不執行該 ref 中的任何本地 action 或腳本；`docker save` 後上傳 artifact（保存 1 天）。
2. `deploy` job（`needs: build`，`environment: test`，`id-token: write`、`contents: read`）：checkout `main` 取得模板與參數檔；`docker load`；以 OIDC 取得測試部署角色；以 `<commit 前 12 碼>-<run_id>-<run_attempt>` 的唯一標籤推送到兩個測試 ECR（測試 repository 的標籤不可變）；以 `main` 的模板與參數檔依序更新 `test-photo-resources`、`test-ai-parser`、`test-api-gateway`，除參數檔外只傳入映像參數，受保護的值沿用 stack 前值。
3. 執行摘要只輸出解析後的 commit SHA、映像 digest 與各 stack 狀態，不輸出測試 API ID 或網址；workflow 不以 `describe-stacks` 讀取 API ID，也不把它放進 `env:` 或步驟輸出。

測試 stage 設定整個 stage 的節流（設計值：每秒 2 個請求、突發 5 個），寫在模板，限制公開網址被濫用時的模型費用；3.1 的端到端驗收確認不影響單人測試。Go 函式不設保留並行數（見下節）。合併到 `main` 不部署測試環境。

### 不設定保留並行數

本變更原本為 Go 函式設定保留並行數 2，與 stage 節流一起限制 AI 費用。1.2 盤點測得帳戶的 Lambda 並行上限為 10、未保留並行數為 10；依 AWS 文件「Lambda concurrency」，Lambda 一律保留 100 個未保留並行數，上限 10 的帳戶無法替任何函式設定保留並行數（依文件推論，3.1 部署時若 AWS 接受設定即代表推論有誤）。2026-12-02 使用者決定拿掉保留並行數，只靠測試 stage 的節流限制費用。

替代方案：在 Service Quotas 申請提高帳戶的並行上限後保留這項設計。使用者選擇不申請。代價見 Risks：10 個並行數由帳戶內所有函式共用，測試 Go 函式執行時可能讓正式 Python 或其他專案的函式被節流。日後上限提高時，可再以模板加回保留並行數。

### 本機操作身分 naver-prod-deployer

比照 `naver-test-deployer`，由 root 建立 IAM user `naver-prod-deployer` 與客戶受管政策 `NaverProdDeployerPolicy`：可讀取本變更涉及的服務設定，可操作 `prod-*` 與 `naver-account-bootstrap` stack（含開關 termination protection）、執行匯入、建立部署角色與執行角色、把正式執行角色交給 CloudFormation，並可讀、寫、刪除正式 bucket 的 `whatsnew/`（刪除供 `03-remove-whats-new` 使用）。它能建立部署角色，權限屬帳戶管理等級，不是受限身分；平時停用 access key，只在匯入、部署帳戶基礎 stack、管理 `whatsnew/` 內容與緊急修復時暫時啟用。建議以 MFA 保護，使用者 2026-12-02 選擇不在政策中強制 MFA（強制時每次使用都需要使用者輸入一次性驗證碼）。

1.2 依盤點前的草稿建立，範圍較寬：可管理 GitHub OIDC provider、可修改所有 ECR repository 的設定、`whatsnew/` 不限 bucket。盤點發現帳戶內有其他專案、OIDC provider 屬於其他專案，因此在 5.1 部署帳戶基礎 stack 前，由 root 在使用者同意後更新政策：移除 OIDC provider 的管理權限，ECR 設定的寫入限定本專案的三個 repository，`whatsnew/` 限定 `naver-blog-download-jobs`，加入 `03-remove-whats-new` 刪除版本控制留下的舊版本所需的 `s3:ListBucketVersions`（限定 `whatsnew/` 前綴）與 `s3:DeleteObjectVersion`（`whatsnew/*`），並加入 4.3 需要的 CloudWatch 指標讀取（`cloudwatch:GetMetricData`、`cloudwatch:GetMetricStatistics`、`cloudwatch:ListMetrics`）。政策版本上限為 5，更新時刪除不再使用的舊版本。

### 移除手動部署腳本

刪除 `apps/backend/Makefile` 的部署目標與 `apps/backend/scripts/deploy-image.sh`、`update-function.sh`、`setup-aws-resources.sh`，並更新 `apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md`、`apps/backend/.env.example`、`apps/backend/CLAUDE.md`、`apps/backend-go/README.md` 的測試範圍說明與根目錄 `README.md`（含 `make deploy` 的說明）。保留會與模板互相覆寫的手動路徑，等於讓正式設定再次脫離版控。`manage_whats_new.py` 保留，README 說明改用暫時啟用的 `naver-prod-deployer`，並提醒先移除本機 `.env` 中的舊金鑰（它以 `setdefault` 載入 `.env`，會優先於 `AWS_PROFILE`）。

`infra/README.md` 改寫為基礎設施的操作手冊：四份模板與 stack 名稱、參數來源對照表與受保護值的取得方式、stack 之間的介面與建立順序、正式與測試的差異清單與收斂條件、本機部署與重新匯入的程序、刪除政策與清除保留資源的步驟、回復與緊急程序、發版檢查清單（見 Risks）、共用 GitHub OIDC provider 的依賴與重建步驟、不可變 `sub` 前綴的更新時機。`.archify/` 的架構圖與 `openspec/specs/` 的追蹤區塊屬於歷史產物，不在本變更修改範圍。

### 回復與緊急關閉

依 2026-12-02 架構審查第 7 項：
- **標準回復**：部署成功但功能壞掉時，revert 有問題的 commit 並 bump patch 版號，由 Backend CD 正常部署。重跑舊的 run 會因 tag 已存在而失敗，不作為回復方式。
- **緊急回復**：等不及 CI 時，由使用者同意後以暫時啟用的 `naver-prod-deployer`，取前一個 `backend-v*` tag 的模板與參數檔，以該版映像的 digest（正式 ECR 保留最近 10 個映像，只有 Backend CD 會推送）經正式執行角色 `aws cloudformation deploy`；之後仍以 revert 與 bump 讓 `main` 跟上，否則下次 CD 會再部署壞掉的版本。
- **合併後到停用長期金鑰之前**以舊 `backend-cd.yml` 回滾時，它會在 stack 外改寫函式設定與受管政策（例如蓋掉自呼叫的 `:*`）；回滾後必須執行漂移偵測，再以模板重新套用。

步驟寫進 `infra/README.md`。AI 費用的緊急關閉屬 02。

### Python 自呼叫權限涵蓋帶版本的函式 ARN

正式與測試的 Python 執行角色允許以 `function:<name>` 與 `function:<name>:*` 自呼叫。這是本變更唯一主動擴大的正式權限，在「匯入後的 commit」中套用，解決 `add-go-agent-photo-parser` 第三輪審查第 17 項的潛在風險（日後改用 alias 或版本 ARN 時自呼叫被拒）。

### 移除正式環境未使用的公開入口

1.2 盤點發現兩個由 Lambda 主控台建立觸發器時留下的入口：
- 正式函式的 Function URL（`AuthType: NONE`）與兩條允許任何人經由它呼叫函式的資源政策（`FunctionURLAllowPublicAccess`、`FunctionURLAllowInvokeAction`）。任何人都能不經 API Gateway、不受其設定限制地直接呼叫函式。
- 正式 API 的 `ANY /naver-blog-image-downloader` 路由，以及它的整合與呼叫權限。Python 沒有這個路徑，請求只會得到 404。

公開 Pages 的 JS 只呼叫正式 HTTP API，`mobile-v1.6.1` 的設定也是 API Gateway 網址，repo 歷史中沒有出現 Function URL。2026-12-02 使用者決定接管後經 stack 移除兩者，作為「如實重現」的第二個例外：
1. 匯入用的 commit 照現況匯入它們（`Retain`），匯入後的 commit 改為預設刪除行為（與其他附屬資源相同）。
2. 移除前以 CloudWatch 讀取 Function URL 的 `UrlRequestCount` 與 API 的路由指標，確認近 30 天沒有經由這兩個入口的成功請求；有請求時先回報使用者再決定。
3. **移除公開入口的 commit** 刪除 Function URL、其兩條權限、`ANY` 路由與其整合和權限，並在 `infra/contract/shared` 加入檢查：以正式參數檔求值時模板不含 `AWS::Lambda::Url`、principal 為 `*` 的 `AWS::Lambda::Permission`，以及以 `ANY ` 開頭的路由。change set 應只包含這些刪除，交使用者確認後執行。
4. 驗收：`aws lambda get-function-url-config` 回報找不到設定，函式資源政策不含 principal `*`，API 只剩 `POST /api/photos` 與 `POST /api/whatsNew`，正式提交與狀態查詢仍成功。

先改刪除政策再移除，是因為文件沒有寫明資源被移出模板時套用哪一版模板的 `DeletionPolicy`；分兩步時兩版都是刪除行為，結果不受這一點影響。替代方案：在匯入前手動刪除。這樣不需要匯入它們，但正式資源會在 stack 之外被修改，也沒有 change set 可審查，不採用。

### 合併時序

PR #39（backend 1.6.0）已於 2026-12-01 合併，舊 CD 已發布 `backend-v1.6.0` 與 `web-v1.7.0`。本變更從最新的 `main` 開分支，工作區中尚未 commit 的 `harden-deploy-pages-permissions` 封存作為新分支的第一個 commit；後端版號 `1.6.1`、Web 版號 `1.7.1`。從匯入正式資源（4.1）開始到本變更合併（6.1）之間，凍結所有會 bump 後端版號的合併，避免舊 CD 以 `update-function-code` 與改寫受管政策的方式覆寫已匯入的資源。帳戶基礎 stack 與 GitHub environment（5.1）必須在測試重建（3.1）與正式匯入（4.1）之前完成，讓兩者都經由執行角色進行。本變更必須在 4.2、4.3 與 5.1 完成後才合併，因為合併會立刻以新 CD 發布 `1.6.1`，而最終模板已不含公開入口。`02-launch-ai-parser-in-production` 在本變更合併並封存後才開始實作。

## Implementation Contract

**行為**：
- 以兩個環境的參數檔依序部署 `photo-resources`、`ai-parser`、`api-gateway`，測試環境得到與現在相同的結構：Go 與 Python 兩個 Lambda、兩條路由（AI 路由由 API stack 建立）、共用 bucket、Go 只取得 secret ARN、Python 有 `AI_IMAGE_HOSTS`；測試 stage 有節流，Go 不設保留並行數。
- 以正式參數檔部署共用模板時（`EnableAiParser` 為 `false`），stack 只含 Python 相關資源與 `POST /api/photos`、`POST /api/whatsNew` 兩條路由，沒有任何 Go 資源、AI 路由、Function URL 或 `ANY` 路由（Function URL 與 `ANY` 路由只出現在匯入用與匯入後的過渡 commit）。
- 合併到 `main` 且後端版號未發布時，Backend CD 以 OIDC 取得正式部署角色並用 CloudFormation 與參數檔更新正式環境；版號已發布時失敗且不部署；正式 API 網址、函式名稱與 bucket 不變。
- fork 或 PR 觸發的 Backend CI、Web CI 成功時，Backend CD 與 Web CD 的 job 都不執行。
- 從 `main` 手動執行測試部署 workflow 並指定任一分支，可用該分支的程式與 `main` 的模板、參數檔更新測試環境；摘要不含測試 API ID 或網址。
- 從模板刪除路由或權限後部署，該路由或權限從 AWS 移除；建立新函式失敗回滾後不留下函式；正式 stack 無法被部署角色刪除。

**介面**：
- 共用模板參數：`Environment`、正式名稱參數（`PythonFunctionName`、`PythonRoleName`、`PythonRolePath`、`PythonPolicyName`、`PythonBasicExecutionPolicyName`、`PhotoBucketName`、API 名稱與 stage 名稱等，以 `prod-inventory.md` 為準）、`EnableAiParser`、`PythonImageUri`；受保護參數：測試 `WebOrigin`。設計上固定的值（含正式 CORS、描述、詳細指標、日誌保留、bucket 版本控制、`DEBUG_MODE`）以 `Mappings` 或字面值寫在模板。
- AI 解析器模板參數：`Environment`、`GoImageUri`；受保護參數：Anthropic secret ARN。以 `Fn::ImportValue` 取得 bucket 名稱。
- export：`<環境>-PhotoBucketName`、`<環境>-PythonFunctionArn`、`<環境>-GoFunctionArn`；`<環境>-api-gateway` 的 Outputs 含 API ID 與 stage 名稱（不 export）。
- 參數檔：`infra/params/<stack 名稱>.json`，涵蓋本變更的五個環境 stack 與 `naver-account-bootstrap`；`prod-ai-parser` 的參數檔由 `02-launch-ai-parser-in-production` 加入。
- 帳戶基礎模板參數：`GitHubSubjectPrefix`（不可變 `sub` 前綴）、正式資源名稱與正式 API ID（供執行角色限定範圍）、三個 ECR repository 名稱；不含 OIDC provider 資源，以 `${AWS::AccountId}` 組成的 ARN 參照既有 provider；輸出部署角色 ARN、執行角色 ARN 與三個 ECR repository URI。
- GitHub：`production`、`test` environment（部署分支 `main`）；repo 啟用 `use_immutable_subject`；secret 只有 `AWS_ACCOUNT_ID`；變數 `AWS_REGION`。CD 不再讀取 `AWS_ACCESS_KEY_ID`、`AWS_SECRET_ACCESS_KEY`、`AWS_LAMBDA_FUNCTION_NAME`、`S3_BUCKET_NAME`、`AWS_ECR_REPOSITORY_URI`、`AWS_REGION` 等 repository secrets。
- 一致性檢查：Go 模組 `infra/contract`（依模板分子套件）與 `apps/backend-go` 的 Go 常數檢查；新 workflow `infra-ci.yml`。

**失敗模式**：
- 功能分支的 job 宣告 `production` 或 `test` environment 時，GitHub 依部署分支規則擋下 job，取不到 OIDC token；未宣告 environment 的 job 向部署角色要憑證時被 AWS 拒絕。
- fork 或 PR 觸發的 CI 成功時，CD 的 `if` 條件不成立，所有 job 略過；`head_sha` 不在 `main` 時確認步驟讓 job 失敗。
- CloudFormation 更新失敗時自動回滾，CD 失敗且不建立 tag；photo stack 已成功而 API stack 失敗時，重跑同一個 run 補完；新建資源的建立失敗回滾時一併刪除。
- 匯入失敗不影響正式資源；以保留資源的方式刪除失敗的 stack 後重試。
- 匯入後 commit 的 change set 若出現預期以外的差異，不執行，回到對齊步驟。
- 刪除仍被匯入的 export 或其提供方 stack 時，CloudFormation 拒絕。

**驗收**：
- Backend CI 的模板檢查 job、Backend Go CI 與 `infra-ci.yml` 通過。`infra/contract` 檢查：photo-resources 不含 Go 資源；API 模板的 AI 路由、整合、權限都帶 `AiParserEnabled` 條件；路由、整合與 stage 的 `ApiId` 都以 `!Ref` 指向同一份模板的 HTTP API；刪除政策符合分類表；自呼叫權限涵蓋 `:*`；export 名稱；測試條件下的角色帶權限邊界；部署角色與執行角色的信任與權限範圍（含 stack 前綴、沒有 `DeleteStack`、帳戶模板不含 OIDC provider、信任以 `${AWS::AccountId}` 組成的 provider ARN 與不可變 `sub`）；以正式參數檔求值時模板不含 Function URL、principal 為 `*` 的呼叫權限與 `ANY` 路由；四份模板與參數檔不含 12 位數帳號 ID 或含帳號 ID 的 ARN；兩個 CD 的每個 job 都帶來源條件與 `main` 確認步驟；Backend CD 與測試部署的 workflow 層級權限為 `{}`、workflow 層級 concurrency、建置 job 沒有 `id-token`；checkout 不保存憑證；觸發條件、environment、OIDC、映像標籤格式、每次部署傳入參數檔、移除的步驟；測試 API ID 不出現在 `env:` 與步驟輸出。`apps/backend-go` 檢查 AI 路由路徑、模型規則、環境變數名稱與圖片主機清單和 Go 常數一致。
- 測試環境以新模板經測試執行角色重建後，AI 與 Python 模式各跑 1.3 的桌面版文章得到 23 張，AI 任務的打包下載成功；只傳參數檔與映像參數的更新沿用受保護值。
- 正式環境經正式執行角色匯入並對齊後漂移偵測沒有差異；匯入後 commit 的 change set 只含預期差異；套用後正式提交、狀態查詢、打包與 `/api/whatsNew` 都正常；移除公開入口後正式函式沒有 Function URL、資源政策不含 principal `*`、API 沒有 `ANY` 路由；正式 stack 與帳戶基礎 stack 的 termination protection 為開啟。
- 合併後正式 CD 以 OIDC 部署 `1.6.1` 成功，Web CD 發布 `1.7.1` 成功；功能分支宣告 `production` 的 job 被擋下；測試部署從功能分支觸發時被擋下、從 `main` 觸發可部署功能分支。

**範圍**：
- **範圍內**：四份模板與參數檔、匯入、移除正式環境未使用的公開入口、帳戶基礎 stack、兩個 CD 的來源檢查、Backend CD 改寫、測試部署 workflow、`infra/contract` 與 `infra-ci.yml`、Backend CI 與 Backend Go CI 的檢查調整、`naver-prod-deployer` 與其收窄、GitHub environment 與不可變 `sub` 設定、移除手動部署腳本、文件（含回復程序）。
- **範圍外**：正式環境的 Go 運算資源與 AI 路由、Pages、正式執行設定的調整（自呼叫權限與移除公開入口除外）、Web 的建置與 Pages 部署流程、正式 Lambda 角色的權限邊界、`whatsnew/` 專用身分、`.archify/` 架構圖、GitHub OIDC provider 的管理、Go 函式的保留並行數、正式 bucket 的儲存累積、帳戶內其他專案的資源。

## Risks / Trade-offs

- [模板與正式現況不一致，套用時改到正式環境] → 匯入用的 commit 完全等於現況；模板寫出所有非預設屬性；漂移偵測到零差異才繼續；整合不支援漂移偵測，以盤點逐項比對；匯入後 commit 的 change set 交使用者逐項確認，只含預期差異才執行；執行後立即檢查正式 API。
- [舊 CD 在匯入後覆寫正式資源] → 從匯入到本變更合併之間凍結 bump 後端版號的合併。
- [fork 觸發 CD 部署或發版] → 每個 CD job 檢查觸發事件、來源 repository 與分支，並確認 commit 位於 `main`；無法對正式環境實測，以一致性檢查與合併後的正向驗收為證據。
- [同帳號內測試部署影響正式資源或其他專案的資源] → 測試執行角色以名稱、路徑與標籤限定測試資源，建立角色必須附權限邊界且不能移除或替換邊界，明確拒絕正式資源與部署相關角色；測試部署的模板與參數檔固定取自 `main`；建置不受信任程式的 job 沒有 OIDC 權限。
- [執行角色缺少 CloudFormation 需要的讀取或 PassRole 權限] → 測試重建（3.1）與正式匯入、更新（4.1、4.2）都經由執行角色進行，合併前就發現並修正。
- [HTTP API 的路由與整合不能以標籤授權，測試執行角色對它們的範圍較寬] → 已查證（見「帳戶層級基礎 stack」）：API 與 stage 依標籤限定、子資源明確拒絕正式 API ID，並以一致性檢查確保共用模板只把路由、整合與 stage 掛在自己的 API 上。殘餘風險：其他專案（例如 `swiftui-sharing-news-backend`）API 的子資源，以及其他專案帶 `Environment=test` 標籤的 API，都在測試執行角色的範圍內。「只以 `main` 上經審查的模板使用」只對 Deploy Test 成立：持有 `naver-test-deployer` 的人可以在本機用未合併的模板經測試執行角色部署（PR #40 審查）。以測試 API ID 做允許清單不可行，因為路由與 API 在同一次建立中產生，而且測試 API ID 不寫進 repo。本變更先在 `infra/README.md` 寫明這個風險，並限定 `naver-test-deployer` 只發給帳戶擁有者；改用專案專屬標籤鍵並重新設計子資源的限定方式，留給後續變更。
- [OIDC 設定錯誤導致 CD 無法部署] → 舊的長期金鑰保留到 OIDC 部署成功一次之後才停用；失敗時 CloudFormation 回滾，正式環境維持原狀。
- [公開的 Actions log 洩漏識別值或測試網址] → 帳號 ID 只存為 secret 並遮蔽；測試 API ID 不經 workflow 傳遞；測試部署摘要不輸出網址；測試 stage 節流限制濫用的費用。
- [受保護值只存在 stack 中，重建時遺失] → `infra/README.md` 列出每個受保護值與取得方式；3.1 確認沿用前值的行為。
- [`queue: max` 不受支援、CD 的排隊順序不等於 commit 順序] → 接受預設的取代行為，不合格的 run 以 `run_id` 各自成組、不會取代合法部署，以「版號必須等於 `origin/main` 宣告的版號」擋下較舊的 commit；較新版本的 run 被取代時需要手動重跑，錯誤訊息與 `infra/README.md` 有說明。
- [一致性測試以 YAML 標籤解析不可行] → `infra/contract` 的第一個測試先確認 `yaml.v3` Node API 能保留 CloudFormation 簡寫標籤；不可行時改以 `cfn-lint` 的 JSON 轉換或長格式內建函式撰寫模板，並寫回 design。
- [模板或參數檔變更也需要 bump 後端版號才會部署] → 沿用既有「未 bump 就失敗」的紀律；AI 解析器模板不觸發 Backend CD。
- [節流的設計值未經實測] → 3.1 以端到端驗收確認不影響單人測試，必要時調整後記錄實際值。
- [帳戶的 Lambda 並行上限只有 10，由所有專案共用，Go 函式又沒有保留並行數] → 測試 Go 執行時可能讓正式 Python 或其他專案的函式被節流，AI 費用只受測試 stage 節流（每秒 2 個請求、突發 5 個）限制；日後在 Service Quotas 提高上限後，可再以模板加回保留並行數。
- [共用的 GitHub OIDC provider 被另一個專案移除] → `xmd-github-cd` 對它設了 `Retain`，刪除那個 stack 不會移除它；`infra/README.md` 寫明重新建立與重新部署帳戶基礎 stack 的步驟。
- [`naver-blog-downloader-async-policy` 已達 5 個版本，CloudFormation 文件沒有說明此時更新的行為] → 4.2 前在使用者同意後刪除非預設的舊版本，執行後記錄版本數；若 CloudFormation 不清除舊版本，README 記錄定期清理。
- [移除公開入口時有未知的呼叫者] → 4.3 移除前以 CloudWatch 指標確認近 30 天沒有經由 Function URL 或 `ANY` 路由的成功請求；有請求時先回報使用者再決定。
- [匯入用的 commit 讓一致性測試暫時失敗] → 這個 commit 只用於匯入，下一個 commit 恢復通過；分支在 6.1 才開 PR，CI 只檢查最終狀態。
- [能合併到 `main` 的人等同擁有帳戶管理權限] → 記錄為信任假設；由 GitHub 合併權限與 CD 來源檢查守住，正式 Lambda 角色的邊界留待後續變更。
- [正式執行角色無法從零重建正式 API]（審查第 16 項，之後再說）→ 正式執行角色以既有名稱與 API ID 限定，重建時 API ID 尚不存在；README 寫明災難復原走本機身分與匯入。觸發條件：需要重建正式 API 時，改以標籤限定正式 API，與測試一致。
- [加第三個環境的成本]（審查第 18 項，之後再說）→ 採用參數檔、以 stack 名稱衍生名稱與功能命名條件後，新增環境約為一組參數檔、帳戶模板一組角色與一個 GitHub environment，加上泛化部署 workflow。觸發條件：出現第三個環境的需求時。
- [模板變更無法在 CI 的測試環境預演]（審查第 19 項，之後再說）→ README 的發版檢查清單：共用模板或參數檔的變更在合併前先以本機測試身分部署到測試環境，或合併後、bump 前先執行一次測試部署 workflow。觸發條件：模板變更造成正式部署失敗時，考慮自動化。

## Migration Plan

1. 確認 PR #39 已合併、`backend-v1.6.0` 與 `web-v1.7.0` 已發布；從最新的 `main` 開分支，先 commit `harden-deploy-pages-permissions` 的封存，再移入本變更。
2. 由 root 建立 `naver-prod-deployer`，盤點正式資源現況、兩個測試 ECR repository、帳戶未保留並行數與 GitHub OIDC provider 是否存在（2026-12-02 完成，結果見 `prod-inventory.md`）。
3. 建立 `infra/contract`，撰寫四份模板、參數檔與一致性檢查（HTTP API 的標籤授權已查證，見「帳戶層級基礎 stack」）。`infra/contract` 完成後分三條線並行：共用與 AI 解析器模板、帳戶基礎模板與其部署、部署 workflow（2026-12-02 使用者決定）。
4. 由 root 收窄 `NaverProdDeployerPolicy`；部署帳戶基礎 stack（三個 ECR repository 以匯入接管，再以下一個 commit 加入參照既有 OIDC provider 的角色與邊界），開啟 termination protection，設定 GitHub environment 並啟用不可變 `sub`。
5. 本機以 `naver-test-deployer` 經測試執行角色刪除舊測試 stack（先清空 bucket、清除保留資源）並以新模板與參數檔重建三個測試 stack，驗收並確認受保護值沿用前值。
6. 以 `naver-prod-deployer` 經正式執行角色用匯入用的 commit 匯入正式資源並對齊，再以匯入後的 commit 套用預期差異並驗收，開啟 termination protection，最後以移除公開入口的 commit 刪除 Function URL 與 `ANY` 路由；從匯入起凍結 bump 後端版號的合併。
7. 完成部署 workflow、`infra-ci.yml`、Web CD 來源檢查與文件後合併本變更；驗收兩個 CD 與測試部署，再停用長期金鑰。

回滾：合併前，正式資源仍可用舊流程管理（匯入的資源都設 `Retain`，關閉 termination protection 後刪除 stack 不會刪除資源）；合併後到停用長期金鑰之前，可還原舊的 `backend-cd.yml` 以長期金鑰部署，之後依「回復與緊急關閉」執行漂移偵測並以模板重新套用。
