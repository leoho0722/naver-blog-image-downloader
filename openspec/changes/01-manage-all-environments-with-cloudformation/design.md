## Context

`add-go-agent-photo-parser` 以 `infra/test-photo-resources.yaml` 與 `infra/test-api-gateway.yaml` 建立獨立的測試環境，決策「用 CloudFormation 管理獨立測試 API Gateway」與「用 CloudFormation 建立獨立測試基礎設施」的理由是「獨立 API ID 隔離自動部署」，並由版控重建測試資源。本變更沿用這兩項決策：測試與正式仍是各自獨立的 stack 與 API，只把模板改成兩個環境共用，Go AI 解析器的運算資源另放一份模板。

正式環境的現況（依 repo 內容）：
- Python Lambda 為容器映像函式，手動建立。`.github/workflows/backend-cd.yml` 以 `secrets.AWS_ACCESS_KEY_ID` 登入，推映像到 `secrets.AWS_ECR_REPOSITORY_URI` 的版本標籤，執行 `aws lambda update-function-code`，以 `update-function-configuration` 覆寫記憶體 2048 MB、逾時 120 秒並合併 `S3_BUCKET_NAME`，再於「Update IAM policy」步驟以 `create-policy-version` 改寫客戶受管政策並附加到角色。該政策含 `whatsnew/` 讀寫、帶 prefix 條件的 `ListBucket`、`packages/` 的 `s3:HeadObject` 與只針對未帶版本函式 ARN 的自呼叫。checkout 未指定 ref，取得的是 `main` 最新 commit；workflow 層級授予 `contents: write`；版號的 tag 已存在時 CD 失敗（根目錄 `CLAUDE.md` 版號表的 Fail）。
- S3 bucket 與受管政策由 `apps/backend/scripts/setup-aws-resources.sh` 建立；生命週期只有 `jobs/` 一條（一天到期）。bucket 的 `whatsnew/` 由 `/api/whatsNew` 路由提供，`apps/backend/scripts/manage_whats_new.py` 以本機 `.env` 的金鑰管理其內容（以 `setdefault` 載入，`.env` 中的金鑰優先於 `AWS_PROFILE`）。
- API Gateway 為 HTTP API、stage `default`，repo 內沒有定義；CORS 由 Python 的回應處理（`response_builder.py` 回傳 `*`）。測試環境則由 API Gateway 的 CORS 設定處理、stage 為 `test`、權限用內嵌政策、生命週期另有 `packages/`，測試 Python 函式另有 `AI_IMAGE_HOSTS`（打包 AI 任務時讀取）。現行測試模板是單向分層：運算 stack 輸出函式 ARN，API stack 建立所有路由。正式與測試的實際結構差異需由盤點確認。
- 函式名稱、ECR 網址、bucket 名稱與區域存放在 GitHub repository secrets；repo 為公開、允許 fork，只有第一次貢獻者的 workflow 需要核准；Actions 的 log 與執行摘要對外可見。
- Backend CD 與 Web CD 以 `workflow_run` 接在 Backend CI、Web CI 之後，只篩選 `branches: [main]` 與 `conclusion == 'success'`。依 GitHub 文件，`branches` 比對的是觸發端 workflow 執行的分支，fork 的 PR 從名為 `main` 的分支發出時同樣符合；`workflow_run` 執行時的 `GITHUB_REF` 是預設分支，因此 `production` environment「只允許 main」的規則也會放行。`web-cd.yml` 目前會 checkout `github.event.workflow_run.head_sha` 並帶 `LKAI_*` 金鑰與 `contents: write` 執行 repo 內的本地 action。
- 模板一致性測試目前在 `apps/backend-go/infra_contract_test.go`（Go Lambda 的 `package main`），以自寫的 `yamlNode` 解析「key: value」與巢狀區塊，不處理清單、flow 序列與 `Fn::If`。

CloudFormation 與 AWS CLI 的相關行為（AWS 文件「Resource type support」「Considerations during an import operation」「Drift-aware change sets」「DeletionPolicy attribute」與 AWS CLI `cloudformation deploy` 參考）：本變更用到的資源類型都支援匯入，`AWS::IAM::Policy` 不支援；`AWS::ApiGatewayV2::Integration` 不支援漂移偵測，`AWS::IAM::OIDCProvider` 支援。每個匯入資源都要有 `DeletionPolicy`（任何值皆可）；匯入那一次不能建立、刪除或修改其他資源，也不能新增或修改 Outputs；CloudFormation 不檢查模板與實際設定是否一致；一般 change set 只比對新模板與上次部署的模板，不看實際狀態；漂移偵測只比對模板有寫出的屬性，模板未建模的非預設值不會被發現。`AWS::Lambda::Permission` 的任何屬性變更都會替換資源。`DeletionPolicy: Retain` 在資源被移出模板或 stack 刪除時保留實體資源；`RetainExceptOnCreate` 在建立該資源的那次操作回滾時刪除它，其餘時候保留；`UpdateReplacePolicy` 只支援 `Delete`、`Retain`、`Snapshot`。`aws cloudformation deploy` 更新既有 stack 時，未指定的參數使用 stack 既有的值。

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
- 調整正式環境的記憶體、逾時、CORS 與既有 IAM 權限範圍（自呼叫權限的補強除外）。
- 為正式 Lambda 執行角色加上權限邊界（見「帳戶層級基礎 stack」的信任假設）。
- 為 `whatsnew/` 內容管理另設專用身分：2026-12-02 架構審查第 8 項，使用者決定不處理：What's New 之後會由 `03-remove-whats-new` 整個移除，在那之前沿用 `naver-prod-deployer`。

## Decisions

### 共用模板與 AI 解析器模板

`infra/photo-resources.yaml`（Python Lambda、執行角色、受管政策、S3、日誌群組）與 `infra/api-gateway.yaml`（HTTP API、stage、這個 API 的全部路由、整合、CORS、呼叫權限）由測試與正式共用，以參數 `Environment`（`AllowedValues: [test, prod]`）區分。`infra/ai-parser.yaml` 只放 Go AI 解析器的運算資源：Go Lambda、執行角色、日誌群組、保留並行數與 Anthropic secret 權限，並輸出 Go 函式 ARN。

API 模板擁有自己 API 的全部路由（2026-12-02 架構審查第 2 項，使用者選方案 A）：`/api/photos/agent` 路由、整合與呼叫權限放在 `infra/api-gateway.yaml`，只在參數檔的 `EnableAiParser` 為 `true` 的環境建立，並以 `Fn::ImportValue` 取得 AI 解析器 stack 輸出的 Go 函式 ARN。依賴因此是單向且 CloudFormation 看得到：`ai-parser` 匯入 `photo-resources` 的 bucket，`api-gateway` 匯入兩者的函式 ARN；AI 解析器 stack 在 API stack 仍匯入其輸出時不能被刪除。Go 映像更新只動 `ai-parser`，不動 API。

AI 解析器模板也接受 `test` 與 `prod`，所有資源名稱由 stack 名稱產生（例如 `${AWS::StackName}-go-photo-parser`），兩個環境的差異只有以功能命名的條件（例如是否套用權限邊界）。本變更只部署 `test-ai-parser`：沒有正式環境的 AI 解析器參數檔，Backend CD 也不部署此模板；正式部署由 `02-launch-ai-parser-in-production` 加入參數檔與 CD。Go 資源不放進共用模板：Go 與 Python 由各自的 CD 與版號部署，photo-resources 的變更只牽動 Python 的正式部署。

stack 命名為 `<環境>-photo-resources`、`<環境>-ai-parser`、`<環境>-api-gateway`。資源的邏輯 ID 不含環境字樣，因此測試環境以刪除舊 stack 再建立新 stack 的方式遷移，測試資料可捨棄。

替代方案：AI 路由放在 AI 解析器模板（本變更先前的設計）。缺點是正式環境要在 API stack 對 AI 路由節流時，兩個 stack 會形成 CloudFormation 看不到的互相依賴，重建要分三步、調整節流值要 bump Python，使用者改選方案 A。同一份模板以條件決定是否建立 Go 運算資源：只改 Go 也會觸發 Python 的正式 CD，不採用。

### 參數與設定值的來源

依 2026-12-02 架構審查第 1 項，每個值依性質放在三個地方之一，`infra/README.md` 列出完整對照表：
1. **設計上固定的值**：模型、圖片主機清單、節流值、保留並行數、記憶體、逾時、生命週期規則。寫在模板，兩個環境不同時用以 `Environment` 為鍵的 `Mappings`，不做成參數。改這些值就是改模板，經 PR 審查後由對應的 CD 部署。
2. **公開的環境識別與開關**：`Environment`、正式資源名稱（已在 repo 或 Pages 公開）、`EnableAiParser`。寫在 repo 的參數檔 `infra/params/<stack 名稱>.json`，每次部署（CD、測試部署 workflow、本機）都明確傳入；參數檔加入對應 CI 的觸發路徑。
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

依 2026-12-02 架構審查第 11 項，資源只引用以功能命名的條件，例如 `CorsByApiGateway`、`UsePermissionsBoundary`、`ThrottleWholeStage`、`HasWhatsNewRoute`、`AiParserEnabled`；這些條件只在 `Conditions` 區塊由 `Environment` 或參數推得一次。正式與測試的每一項差異、存在的原因與日後收斂的條件寫進 `infra/README.md`，不只留在本變更目錄的 `prod-inventory.md`，避免封存後失去紀錄。

### 正式資源以匯入方式接管

依 2026-12-02 架構審查第 4 項，以分支上的 commit 順序取代 `ImportMode` 參數，正式 stack 與帳戶基礎 stack 用同一套做法：
1. 以 `naver-prod-deployer` 盤點現況（見「本機操作身分 naver-prod-deployer」），含整合的 payload 版本、逾時與 URI、角色上所有附加的受管政策，以及 Lambda 的映像設定（`ImageConfig`）、`EphemeralStorage`、`Architectures`、`LoggingConfig`、非同步呼叫設定（`EventInvokeConfig`）與保留並行數；模板必須寫出所有與預設值不同的屬性，否則漂移偵測看不到。
2. **匯入用的 commit**：模板的正式那一側完全等於現況，不含 Outputs 區段、不含任何正式尚不存在的資源（`EnableAiParser` 為 `false`）、自呼叫權限不含 `:*`，每個資源設 `DeletionPolicy: Retain`，API 整合的函式 ARN 以 `!Sub` 組成（此時還沒有 export 可匯入）。以這個 commit 對 `prod-photo-resources` 與 `prod-api-gateway` 建立 `IMPORT` change set，`--role-arn` 指定正式 CloudFormation 執行角色，`PythonImageUri` 使用現有函式的映像 digest；resources-to-import 檔放在 repo 外。
3. 匯入後執行漂移偵測；有差異就在分支上修正模板正式那一側並更新，直到漂移偵測沒有差異。整合不支援漂移偵測，改以盤點結果逐項比對。
4. **匯入後的 commit**：加入自呼叫權限的 `:*`、兩個 stack 的 Outputs 與 export、依「資源的刪除政策與防誤刪」調整刪除政策、整合改以 `Fn::ImportValue` 取得函式 ARN（值不變，不觸發替換）。以同一個 `PythonImageUri` 產生一般更新的 change set，內容應只包含這些預期差異，交使用者逐項確認後執行，再對兩個 stack 開啟 termination protection。stack 之後沿用正式執行角色。

`infra/README.md` 把這套程序寫成日後重新匯入時的步驟。不使用 drift-aware change set（`REVERT_DRIFT`）：它會把未建模的實際值改回模板值，並移除 stack 外附加的政策，風險高於上述「先對齊再套用」。

替代方案：重建正式資源後切換 API 網址。使用者選擇匯入，以保留 API 網址與 `whatsnew/` 資料、避免停機。以 `ImportMode` 參數切換兩種模式（本變更先前的設計）：一次性用途卻留下永久的條件分支與參數，且不處理 Outputs，不採用。

### 資源的刪除政策與防誤刪

依 2026-12-02 架構審查第 3 項，依資源性質分類，一致性測試檢查分類表：
- **持有資料或對外識別的資源**（S3 bucket、HTTP API 與 stage、Lambda 函式、IAM 角色與受管政策、日誌群組、ECR repository、OIDC provider）：匯入的資源 `DeletionPolicy: Retain`；本變更新建的資源 `DeletionPolicy: RetainExceptOnCreate`，建立失敗回滾時會被刪除、下次部署可以重建；兩者的 `UpdateReplacePolicy` 都是 `Retain`。
- **可由模板重建的附屬資源**（Route、Integration、`AWS::Lambda::Permission`）：匯入時與其他資源一樣先設 `Retain`，匯入後的 commit 改為預設的刪除行為；新建的直接用預設行為。從模板刪掉的路由或權限因此會真的從 AWS 移除，替換 `Lambda::Permission` 也不會留下舊授權。

誤刪 stack 改在來源阻擋：正式 stack 與帳戶基礎 stack 開啟 termination protection，部署角色與執行角色都沒有 `cloudformation:DeleteStack`。刪除測試 stack 後保留的資源依 `infra/README.md` 的步驟清除。不使用 `AWS::LanguageExtensions`。

### 帳戶層級基礎 stack

`infra/account-bootstrap.yaml` 以 stack 名稱 `naver-account-bootstrap`（不落在 `prod-*`、`test-*` 前綴內）管理以下資源，刪除政策依上節分類：
- GitHub OIDC provider（`token.actions.githubusercontent.com`，audience `sts.amazonaws.com`）；若盤點發現已存在，以匯入接管。
- 每個環境一個部署角色（命名 `naver-deploy-<環境>`）：只能操作名稱以自己環境前綴（`prod-*` 或 `test-*`）開頭的 stack、推送自己環境的 ECR repository、把自己環境的執行角色交給 CloudFormation（`iam:PassRole`），沒有 `cloudformation:DeleteStack`。正式信任 `repo:<GitHubRepository>:environment:production`，測試信任 `environment:test`。
- 每個環境一個 CloudFormation 執行角色（命名 `naver-cfn-exec-<環境>`），實際建立與修改資源的權限放在這裡，並具備 CloudFormation 處理資源時需要的讀取權限（Get、List、Describe）：
  - 正式執行角色只能管理以參數傳入的正式資源：函式、角色、受管政策、bucket、日誌群組，以及以參數傳入的正式 API ID 底下的 API Gateway 資源（`/apis/<ProdApiId>` 與其子資源）。
  - 測試執行角色只能管理名稱以 `test-` 開頭的函式、角色、受管政策與 bucket、`/aws/lambda/test-*` 日誌群組、`test/*` secret，以及帶 `Environment=test` 標籤的 API Gateway 資源（建立時以 `aws:RequestTag/Environment` 要求帶標籤，修改時以 `aws:ResourceTag/Environment` 比對）；明確拒絕正式 API ID 與正式資源名稱。建立或更新角色時必須附上權限邊界 `naver-test-boundary`（以 `iam:PermissionsBoundary` 條件限定），並明確拒絕 `iam:DeleteRolePermissionsBoundary` 與改成其他邊界的 `iam:PutRolePermissionsBoundary`。HTTP API 的 route 與 integration 能否以 API 的標籤授權，在實作 2.5 前以 AWS 文件查證；不支援時改以測試 stack 的標籤與資源 ARN 組合限定，並把結論寫回本節。
  - 權限邊界 `naver-test-boundary` 只允許測試資源：`test-` 函式與 bucket、`secret:test/*`、`log-group:/aws/lambda/test-*`、帶 `Environment=test` 標籤的 API Gateway 資源。
  - 兩個執行角色都明確拒絕修改 `naver-deploy-*`、`naver-cfn-exec-*` 與權限邊界政策；兩者都具備 Lambda 拉取自己環境映像所需的 ECR 權限（`BatchGetImage`、`GetDownloadUrlForLayer`）。
- 三個 ECR repository（正式 Python、測試 Python、測試 Go），以匯入接管；名稱寫在本 stack 的參數檔，repository policy、標籤可變性與掃描等於盤點結果；生命週期改為「保留最近 10 個發版映像」（設計值；ECR 生命週期只能依數量、時間與標籤篩選，表達不了「使用中的 digest」），回復時需要的前幾版映像因此仍在。

此 stack 定義 CD 自己的權限，由本機以 `naver-prod-deployer` 部署，不由 CD 部署；匯入同樣依「正式資源以匯入方式接管」的 commit 順序（先匯入 ECR 與既有 OIDC provider，再以下一個 commit 加入角色、邊界與輸出）。本機的 `naver-prod-deployer` 與 `naver-test-deployer` 需要對各自環境執行角色的 `iam:PassRole`，讓匯入、測試重建與正式更新在合併前就經由執行角色進行。GitHub 的 `production` 與 `test` environment 都把部署分支限定為 `main`。

信任假設：正式執行角色能改寫正式 Lambda 執行角色的受管政策，Lambda 程式因此可取得任何權限；部署角色與執行角色上的拒絕只約束它們自己。實際效果是「能把 commit 合併到 `main` 的人等同擁有帳戶管理權限」，由 GitHub 的合併權限與 CD 來源檢查守住。為正式 Lambda 角色加上不縮減現有權限的邊界留待後續變更。

GitHub 的 OIDC `sub` 未來可能改為不可變格式（`owner@id/repo@id`，repo 改名、轉移或主動啟用時）；README 註明此事，屆時更新信任條件。

替代方案：部署角色直接擁有建立資源的權限，或執行角色不設邊界。同帳號內測試部署會部署任意分支的程式，必須防止它建立高權限角色或改寫正式資源，不採用。

### 識別值的保護目標

真正要保護的是帳號 ID 與含帳號 ID 的 ARN、URI，以及測試 API 網址（由 API ID 與區域組成）。帳號 ID 只存為 GitHub environment secret `AWS_ACCOUNT_ID`（見「參數與設定值的來源」），log 中的帳號 ID 由 `mask-aws-account-id: true` 遮蔽。正式資源名稱（函式、角色、受管政策、bucket、ECR repository 名稱）與區域寫在參數檔或 environment 變數，這些名稱有些已在 repo 或 Pages 中公開，不另外隱藏。測試 API ID 不經過任何 export、參數或 workflow：只在 `test-api-gateway` 的 Outputs，workflow 不讀取。測試 Web 來源與 Anthropic secret ARN 不放進 GitHub 或 repo，只在 stack 中沿用前值。模板與參數檔不寫死帳號 ID，以 `${AWS::AccountId}` 取得；resources-to-import 檔與本機的受保護參數放在 repo 外；驗收紀錄與 `prod-inventory.md` 不寫入帳號 ID、ARN 或測試 API 網址。

### CD 只部署 main 上由 push 觸發的 commit

Backend CD 與 Web CD 的每個 job 都以 `if` 要求：`github.event.workflow_run.conclusion == 'success'`、`github.event.workflow_run.event == 'push'`、`github.event.workflow_run.head_repository.full_name == github.repository`、`github.event.workflow_run.head_branch == 'main'`。checkout `head_sha` 後先取得 `origin/main`，以 `git merge-base --is-ancestor "$HEAD_SHA" origin/main` 確認該 commit 位於 `main`，不符合就讓 job 失敗。一致性測試檢查兩個 CD 的每個 job 都帶上述條件與確認步驟。

依據：GitHub 文件說明 `workflow_run` 的 `branches` 比對觸發端執行的分支、`GITHUB_REF` 為預設分支；GitHub Security Lab 建議排除 `pull_request` 觸發的情況；fork 的 run 可能與上游有相同的分支名稱。未對正式環境實測。

### Backend CD 改用 CloudFormation 部署

`backend-cd.yml` 的 workflow 層級權限改為 `{}`，`concurrency` 設在 workflow 層級（以整個 run 為單位序列化，不取消進行中的 run；2026-12-02 架構審查第 10 項），拆成三個 job，三者都帶上一節的來源條件：
1. `build`：權限只有 `contents: read`；checkout `head_sha`（`persist-credentials: false`）並確認在 `main`；版號檢查（`backend-v<version>` tag 已存在時 job 失敗，沿用 `CLAUDE.md` 的 Fail）；建映像（`--provenance=false --sbom=false`），以 `docker save` 存成檔案並上傳為 artifact（保存 1 天）。這個 job 沒有 AWS 權限，映像建置中的 pip 與 Playwright 安裝在 Docker 建置容器內執行。
2. `deploy`：`needs: build`，`environment: production`，權限只有 `id-token: write` 與 `contents: read`；checkout `head_sha`（`persist-credentials: false`）只取模板與參數檔；下載 artifact 並 `docker load`，不執行任何套件安裝或該 commit 的腳本；以帳號 ID 組成正式部署角色 ARN，以 OIDC 取得權限（`mask-aws-account-id: true`）；以標籤 `<version>-<commit 前 12 碼>` 推送到正式 ECR（同一個標籤已存在時沿用其 digest，代表同一 commit 的重跑）；`aws cloudformation deploy` 依序更新 `prod-photo-resources` 與 `prod-api-gateway`，每次傳入該 stack 的參數檔與 `PythonImageUri`（`<repository>@<digest>`），帶 `--capabilities CAPABILITY_NAMED_IAM`、`--role-arn`（正式執行角色）與 `--no-fail-on-empty-changeset`。
3. `release`：`needs: deploy`，權限只有 `contents: write`；checkout `head_sha` 並確認在 `main`，tag 與 Release notes（`PREVIOUS_TAG..HEAD`，路徑含 `apps/backend`、兩份共用模板與其參數檔）都建在部署的 commit 上；沿用現有的本地 action。

workflow 層級的 `concurrency` 依審查建議另設 `queue: max` 以保留所有等待中的 run；這個屬性要在實作時以 GitHub 文件、`actionlint` 與實際執行確認。不支援時接受 GitHub 預設的「新的等待 run 取代舊的」：`main` 是線性歷史，較新的 run 部署的 commit 已包含被取代的那一個，版號未發布時仍會發布。

移除 `update-function-code`、`update-function-configuration` 與「Update IAM policy」步驟，不再讀取舊的 repository secrets。

photo stack 成功但 API stack 失敗時，正式函式已換成新映像而沒有 tag；重跑同一個 run 即可補完（同一個映像標籤沿用 digest、photo stack 為空變更、API stack 重試）。同版本、不同 commit 的部署（例如第一次部署失敗後修正又未 bump）會推送新標籤與新映像，不會沿用修正前的映像。模板或參數檔變更與程式變更一樣需要 bump 後端版號才會部署。

### 一致性檢查的位置與 CI 分工

依 2026-12-02 架構審查第 5 項，一致性檢查分三類放置：
1. **Go 常數與模板字面值的一致性**（AI 路由路徑對 `agentPhotoPath`、模型名稱規則、環境變數名稱、圖片主機清單對 Go 的核准清單）：留在 `apps/backend-go`，由 Backend Go CI 執行。
2. **模板不變量與 workflow 結構**（刪除政策分類、條件與輸出、export 名稱、權限邊界、IAM 信任與範圍、帳號 ID 掃描、各 workflow 的觸發條件、來源條件、權限分配、`needs`、environment、concurrency、映像標籤格式、只傳入參數檔與映像參數）：搬到獨立的 Go 模組 `infra/contract`，以 `gopkg.in/yaml.v3` 的 Node API 解析並保留 `!Ref`、`!If`、`!Sub`、`!ImportValue` 等標籤，提供依參數值求值條件的輔助函式；第一個測試先確認標籤保留可行。測試依模板分成子套件，各 CI 只檢查自己部署的模板。
3. **文字比對證明不了的行為**（部署 job 不執行該 commit 的腳本、摘要不含測試 API ID 或網址、映像確實以 digest 部署）：明列由 6.2 的驗收負責，不寫成看似涵蓋的測試；結構上可檢查的部分（例如部署 job 沒有 `run` 執行套件管理工具）仍由第 2 類檢查。

CI 分工：
- `backend-ci.yml` 的觸發路徑加入兩份共用模板、其參數檔與 `infra/contract/shared/**`，新增模板檢查 job（`contents: read`、`persist-credentials: false`）：對兩份共用模板執行 `cfn-lint` 與 `infra/contract` 的共用模板子套件，作為部署前的關卡。
- `backend-go-ci.yml` 的觸發路徑縮為 Go 目錄、共用 fixtures、`infra/ai-parser.yaml`、`infra/api-gateway.yaml`（AI 路由字面值）與 AI 解析器參數檔，執行第 1 類檢查與 `infra/contract` 的 AI 解析器子套件。
- 新增 `infra-ci.yml`：在 `infra/**` 或 `.github/workflows/**` 變更時觸發，執行全部模板的 `cfn-lint`、`actionlint`、帳戶模板與 workflow 結構子套件；不接任何 CD。

因此任何 `infra/` 與 workflow 的變更都會被 lint，而 Backend CI 不需要編譯 Go Lambda 套件。`s3:HeadObject` 造成的動作名稱警告以受管政策資源層級的 `Metadata` 忽略；`Metadata` 只能放在資源層級，因此會忽略該資源上的這條規則，一致性測試另外確認該政策的動作清單等於盤點結果。

### Web CD 加上來源檢查

`web-cd.yml` 的 `version` 與 `release` job 套用「CD 只部署 main 上由 push 觸發的 commit」的條件與確認步驟，其餘發版流程不變（版號未 bump 時仍為 Skip）。Web 版號 `1.7.0` → `1.7.1`，合併時由 Web CD 實際走一次正向路徑。

### 測試環境手動觸發部署

新增 `.github/workflows/deploy-test.yml`，只以 `workflow_dispatch` 觸發並從 `main` 執行（受 `test` environment 的部署分支限制），輸入要部署的分支或 commit。workflow 層級權限 `{}`，`concurrency` 設在 workflow 層級。輸入以 `env:` 傳入 shell，不直接展開在指令中。
1. `build` job（`contents: read`，沒有 OIDC）：把輸入解析成 commit SHA；checkout 該 SHA（`persist-credentials: false`）到獨立目錄，只用來建 Go 與 Python 映像（`linux/amd64`、`--provenance=false --sbom=false`），不執行該 ref 中的任何本地 action 或腳本；`docker save` 後上傳 artifact（保存 1 天）。
2. `deploy` job（`needs: build`，`environment: test`，`id-token: write`、`contents: read`）：checkout `main` 取得模板與參數檔；`docker load`；以 OIDC 取得測試部署角色；以 `<commit 前 12 碼>-<run_id>-<run_attempt>` 的唯一標籤推送到兩個測試 ECR（測試 repository 的標籤不可變）；以 `main` 的模板與參數檔依序更新 `test-photo-resources`、`test-ai-parser`、`test-api-gateway`，除參數檔外只傳入映像參數，受保護的值沿用 stack 前值。
3. 執行摘要只輸出解析後的 commit SHA、映像 digest 與各 stack 狀態，不輸出測試 API ID 或網址；workflow 不以 `describe-stacks` 讀取 API ID，也不把它放進 `env:` 或步驟輸出。

測試 stage 設定整個 stage 的節流（設計值：每秒 2 個請求、突發 5 個），Go 函式設定保留並行數 2（設計值），兩者寫在模板；限制公開網址被濫用時的模型費用。兩個值以 3.1 的端到端驗收確認不影響單人測試，保留並行數需要帳戶的未保留並行數高於下限，1.2 一併讀取。合併到 `main` 不部署測試環境。

### 本機操作身分 naver-prod-deployer

比照 `naver-test-deployer`，由 root 建立 IAM user `naver-prod-deployer` 與客戶受管政策 `NaverProdDeployerPolicy`：可讀取本變更涉及的服務設定，可操作 `prod-*` 與 `naver-account-bootstrap` stack（含開關 termination protection）、執行匯入、建立 OIDC provider 與部署角色、把正式執行角色交給 CloudFormation，並可讀寫正式 bucket 的 `whatsnew/`。它能建立部署角色與 OIDC provider，權限屬帳戶管理等級，不是受限身分；平時停用 access key，只在匯入、部署帳戶基礎 stack、管理 `whatsnew/` 內容與緊急修復時暫時啟用，並建議以 MFA 保護。

### 移除手動部署腳本

刪除 `apps/backend/Makefile` 的部署目標與 `apps/backend/scripts/deploy-image.sh`、`update-function.sh`、`setup-aws-resources.sh`，並更新 `apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md`、`apps/backend/.env.example`、`apps/backend/CLAUDE.md`、`apps/backend-go/README.md` 的測試範圍說明與根目錄 `README.md`（含 `make deploy` 的說明）。保留會與模板互相覆寫的手動路徑，等於讓正式設定再次脫離版控。`manage_whats_new.py` 保留，README 說明改用暫時啟用的 `naver-prod-deployer`，並提醒先移除本機 `.env` 中的舊金鑰（它以 `setdefault` 載入 `.env`，會優先於 `AWS_PROFILE`）。

`infra/README.md` 改寫為基礎設施的操作手冊：四份模板與 stack 名稱、參數來源對照表與受保護值的取得方式、stack 之間的介面與建立順序、正式與測試的差異清單與收斂條件、本機部署與重新匯入的程序、刪除政策與清除保留資源的步驟、回復與緊急程序、發版檢查清單（見 Risks）。`.archify/` 的架構圖與 `openspec/specs/` 的追蹤區塊屬於歷史產物，不在本變更修改範圍。

### 回復與緊急關閉

依 2026-12-02 架構審查第 7 項：
- **標準回復**：部署成功但功能壞掉時，revert 有問題的 commit 並 bump patch 版號，由 Backend CD 正常部署。重跑舊的 run 會因 tag 已存在而失敗，不作為回復方式。
- **緊急回復**：等不及 CI 時，由使用者同意後以暫時啟用的 `naver-prod-deployer`，取前一個 `backend-v*` tag 的模板與參數檔，以該版映像的 digest（ECR 保留最近 10 個發版映像）經正式執行角色 `aws cloudformation deploy`；之後仍以 revert 與 bump 讓 `main` 跟上，否則下次 CD 會再部署壞掉的版本。
- **合併後到停用長期金鑰之前**以舊 `backend-cd.yml` 回滾時，它會在 stack 外改寫函式設定與受管政策（例如蓋掉自呼叫的 `:*`）；回滾後必須執行漂移偵測，再以模板重新套用。

步驟寫進 `infra/README.md`。AI 費用的緊急關閉屬 02。

### Python 自呼叫權限涵蓋帶版本的函式 ARN

正式與測試的 Python 執行角色允許以 `function:<name>` 與 `function:<name>:*` 自呼叫。這是本變更唯一主動調整的正式權限，在「匯入後的 commit」中套用，解決 `add-go-agent-photo-parser` 第三輪審查第 17 項的潛在風險（日後改用 alias 或版本 ARN 時自呼叫被拒）。

### 合併時序

PR #39（backend 1.6.0）已於 2026-12-01 合併，舊 CD 已發布 `backend-v1.6.0` 與 `web-v1.7.0`。本變更從最新的 `main` 開分支，工作區中尚未 commit 的 `harden-deploy-pages-permissions` 封存作為新分支的第一個 commit；後端版號 `1.6.1`、Web 版號 `1.7.1`。從匯入正式資源（4.1）開始到本變更合併（6.1）之間，凍結所有會 bump 後端版號的合併，避免舊 CD 以 `update-function-code` 與改寫受管政策的方式覆寫已匯入的資源。帳戶基礎 stack 與 GitHub environment（5.1）必須在測試重建（3.1）與正式匯入（4.1）之前完成，讓兩者都經由執行角色進行。本變更必須在 4.2 與 5.1 完成後才合併，因為合併會立刻以新 CD 發布 `1.6.1`。`02-launch-ai-parser-in-production` 在本變更合併並封存後才開始實作。

## Implementation Contract

**行為**：
- 以兩個環境的參數檔依序部署 `photo-resources`、`ai-parser`、`api-gateway`，測試環境得到與現在相同的結構：Go 與 Python 兩個 Lambda、兩條路由（AI 路由由 API stack 建立）、共用 bucket、Go 只取得 secret ARN、Python 有 `AI_IMAGE_HOSTS`；測試 stage 有節流、Go 有保留並行數。
- 以正式參數檔部署共用模板時（`EnableAiParser` 為 `false`），stack 只含 Python 相關資源與盤點到的正式路由（例如 `/api/photos`、`/api/whatsNew`），沒有任何 Go 資源或 AI 路由。
- 合併到 `main` 且後端版號未發布時，Backend CD 以 OIDC 取得正式部署角色並用 CloudFormation 與參數檔更新正式環境；版號已發布時失敗且不部署；正式 API 網址、函式名稱與 bucket 不變。
- fork 或 PR 觸發的 Backend CI、Web CI 成功時，Backend CD 與 Web CD 的 job 都不執行。
- 從 `main` 手動執行測試部署 workflow 並指定任一分支，可用該分支的程式與 `main` 的模板、參數檔更新測試環境；摘要不含測試 API ID 或網址。
- 從模板刪除路由或權限後部署，該路由或權限從 AWS 移除；建立新函式失敗回滾後不留下函式；正式 stack 無法被部署角色刪除。

**介面**：
- 共用模板參數：`Environment`、正式名稱參數（`PythonFunctionName`、`PythonRoleName`、`PythonPolicyName`、`PhotoBucketName`、API 名稱與 stage 名稱等，以盤點結果為準）、`EnableAiParser`、`PythonImageUri`；受保護參數：測試 `WebOrigin`。設計上固定的值以 `Mappings` 或字面值寫在模板。
- AI 解析器模板參數：`Environment`、`GoImageUri`；受保護參數：Anthropic secret ARN。以 `Fn::ImportValue` 取得 bucket 名稱。
- export：`<環境>-PhotoBucketName`、`<環境>-PythonFunctionArn`、`<環境>-GoFunctionArn`；`<環境>-api-gateway` 的 Outputs 含 API ID 與 stage 名稱（不 export）。
- 參數檔：`infra/params/<stack 名稱>.json`，涵蓋六個環境 stack 與 `naver-account-bootstrap`。
- 帳戶基礎模板參數：`GitHubRepository`、正式資源名稱與正式 API ID（供執行角色限定範圍）、三個 ECR repository 名稱；輸出部署角色 ARN、執行角色 ARN 與三個 ECR repository URI。
- GitHub：`production`、`test` environment（部署分支 `main`）；secret 只有 `AWS_ACCOUNT_ID`；變數 `AWS_REGION`。CD 不再讀取 `AWS_ACCESS_KEY_ID`、`AWS_SECRET_ACCESS_KEY`、`AWS_LAMBDA_FUNCTION_NAME`、`S3_BUCKET_NAME`、`AWS_ECR_REPOSITORY_URI`、`AWS_REGION` 等 repository secrets。
- 一致性檢查：Go 模組 `infra/contract`（依模板分子套件）與 `apps/backend-go` 的 Go 常數檢查；新 workflow `infra-ci.yml`。

**失敗模式**：
- 功能分支的 job 宣告 `production` 或 `test` environment 時，GitHub 依部署分支規則擋下 job，取不到 OIDC token；未宣告 environment 的 job 向部署角色要憑證時被 AWS 拒絕。
- fork 或 PR 觸發的 CI 成功時，CD 的 `if` 條件不成立，所有 job 略過；`head_sha` 不在 `main` 時確認步驟讓 job 失敗。
- CloudFormation 更新失敗時自動回滾，CD 失敗且不建立 tag；photo stack 已成功而 API stack 失敗時，重跑同一個 run 補完；新建資源的建立失敗回滾時一併刪除。
- 匯入失敗不影響正式資源；以保留資源的方式刪除失敗的 stack 後重試。
- 匯入後 commit 的 change set 若出現預期以外的差異，不執行，回到對齊步驟。
- 刪除仍被匯入的 export 或其提供方 stack 時，CloudFormation 拒絕。

**驗收**：
- Backend CI 的模板檢查 job、Backend Go CI 與 `infra-ci.yml` 通過。`infra/contract` 檢查：photo-resources 不含 Go 資源；API 模板的 AI 路由、整合、權限都帶 `AiParserEnabled` 條件；刪除政策符合分類表；自呼叫權限涵蓋 `:*`；export 名稱；測試條件下的角色帶權限邊界；部署角色與執行角色的信任與權限範圍（含 stack 前綴、沒有 `DeleteStack`）；四份模板與參數檔不含 12 位數帳號 ID 或含帳號 ID 的 ARN；兩個 CD 的每個 job 都帶來源條件與 `main` 確認步驟；Backend CD 與測試部署的 workflow 層級權限為 `{}`、workflow 層級 concurrency、建置 job 沒有 `id-token`；checkout 不保存憑證；觸發條件、environment、OIDC、映像標籤格式、每次部署傳入參數檔、移除的步驟；測試 API ID 不出現在 `env:` 與步驟輸出。`apps/backend-go` 檢查 AI 路由路徑、模型規則、環境變數名稱與圖片主機清單和 Go 常數一致。
- 測試環境以新模板經測試執行角色重建後，AI 與 Python 模式各跑 1.3 的桌面版文章得到 23 張，AI 任務的打包下載成功；只傳參數檔與映像參數的更新沿用受保護值。
- 正式環境經正式執行角色匯入並對齊後漂移偵測沒有差異；匯入後 commit 的 change set 只含預期差異；套用後正式提交、狀態查詢、打包與 `/api/whatsNew` 都正常；正式 stack 與帳戶基礎 stack 的 termination protection 為開啟。
- 合併後正式 CD 以 OIDC 部署 `1.6.1` 成功，Web CD 發布 `1.7.1` 成功；功能分支宣告 `production` 的 job 被擋下；測試部署從功能分支觸發時被擋下、從 `main` 觸發可部署功能分支。

**範圍**：
- **範圍內**：四份模板與參數檔、匯入、帳戶基礎 stack、兩個 CD 的來源檢查、Backend CD 改寫、測試部署 workflow、`infra/contract` 與 `infra-ci.yml`、Backend CI 與 Backend Go CI 的檢查調整、`naver-prod-deployer`、GitHub environment 設定、移除手動部署腳本、文件（含回復程序）。
- **範圍外**：正式環境的 Go 運算資源與 AI 路由、Pages、正式執行設定的調整（自呼叫權限除外）、Web 的建置與 Pages 部署流程、正式 Lambda 角色的權限邊界、`whatsnew/` 專用身分、`.archify/` 架構圖。

## Risks / Trade-offs

- [模板與正式現況不一致，套用時改到正式環境] → 匯入用的 commit 完全等於現況；模板寫出所有非預設屬性；漂移偵測到零差異才繼續；整合不支援漂移偵測，以盤點逐項比對；匯入後 commit 的 change set 交使用者逐項確認，只含預期差異才執行；執行後立即檢查正式 API。
- [舊 CD 在匯入後覆寫正式資源] → 從匯入到本變更合併之間凍結 bump 後端版號的合併。
- [fork 觸發 CD 部署或發版] → 每個 CD job 檢查觸發事件、來源 repository 與分支，並確認 commit 位於 `main`；無法對正式環境實測，以一致性檢查與合併後的正向驗收為證據。
- [同帳號內測試部署影響正式資源] → 測試執行角色以名稱、路徑與標籤限定測試資源，建立角色必須附權限邊界且不能移除或替換邊界，明確拒絕正式資源與部署相關角色；測試部署的模板與參數檔固定取自 `main`；建置不受信任程式的 job 沒有 OIDC 權限。
- [執行角色缺少 CloudFormation 需要的讀取或 PassRole 權限] → 測試重建（3.1）與正式匯入、更新（4.1、4.2）都經由執行角色進行，合併前就發現並修正。
- [HTTP API 的 route 與 integration 不支援以標籤授權] → 實作 2.5 前查證，不支援時改用替代限定方式並寫回 design。
- [OIDC 設定錯誤導致 CD 無法部署] → 舊的長期金鑰保留到 OIDC 部署成功一次之後才停用；失敗時 CloudFormation 回滾，正式環境維持原狀。
- [公開的 Actions log 洩漏識別值或測試網址] → 帳號 ID 只存為 secret 並遮蔽；測試 API ID 不經 workflow 傳遞；測試部署摘要不輸出網址；測試 stage 節流與 Go 保留並行數限制濫用的費用。
- [受保護值只存在 stack 中，重建時遺失] → `infra/README.md` 列出每個受保護值與取得方式；3.1 確認沿用前值的行為。
- [`queue: max` 不受支援] → 接受預設的取代行為（線性歷史下較新的 run 已包含舊 commit），以實作時的實際執行確認。
- [一致性測試以 YAML 標籤解析不可行] → `infra/contract` 的第一個測試先確認 `yaml.v3` Node API 能保留 CloudFormation 簡寫標籤；不可行時改以 `cfn-lint` 的 JSON 轉換或長格式內建函式撰寫模板，並寫回 design。
- [模板或參數檔變更也需要 bump 後端版號才會部署] → 沿用既有「未 bump 就失敗」的紀律；AI 解析器模板不觸發 Backend CD。
- [節流與保留並行數的設計值未經實測] → 3.1 以端到端驗收確認不影響單人測試，必要時調整後記錄實際值。
- [能合併到 `main` 的人等同擁有帳戶管理權限] → 記錄為信任假設；由 GitHub 合併權限與 CD 來源檢查守住，正式 Lambda 角色的邊界留待後續變更。
- [正式執行角色無法從零重建正式 API]（審查第 16 項，之後再說）→ 正式執行角色以既有名稱與 API ID 限定，重建時 API ID 尚不存在；README 寫明災難復原走本機身分與匯入。觸發條件：需要重建正式 API 時，改以標籤限定正式 API，與測試一致。
- [加第三個環境的成本]（審查第 18 項，之後再說）→ 採用參數檔、以 stack 名稱衍生名稱與功能命名條件後，新增環境約為一組參數檔、帳戶模板一組角色與一個 GitHub environment，加上泛化部署 workflow。觸發條件：出現第三個環境的需求時。
- [模板變更無法在 CI 的測試環境預演]（審查第 19 項，之後再說）→ README 的發版檢查清單：共用模板或參數檔的變更在合併前先以本機測試身分部署到測試環境，或合併後、bump 前先執行一次測試部署 workflow。觸發條件：模板變更造成正式部署失敗時，考慮自動化。

## Migration Plan

1. 確認 PR #39 已合併、`backend-v1.6.0` 與 `web-v1.7.0` 已發布；從最新的 `main` 開分支，先 commit `harden-deploy-pages-permissions` 的封存，再移入本變更。
2. 由 root 建立 `naver-prod-deployer`，盤點正式資源現況、兩個測試 ECR repository、帳戶未保留並行數與 GitHub OIDC provider 是否存在。
3. 建立 `infra/contract`，撰寫四份模板、參數檔與一致性檢查（2.5 前查證 HTTP API 的標籤授權）。
4. 部署帳戶基礎 stack（ECR 與既有 OIDC provider 以匯入接管，再以下一個 commit 加入角色與邊界），開啟 termination protection，設定 GitHub environment。
5. 本機以 `naver-test-deployer` 經測試執行角色刪除舊測試 stack（先清空 bucket、清除保留資源）並以新模板與參數檔重建三個測試 stack，驗收並確認受保護值沿用前值。
6. 以 `naver-prod-deployer` 經正式執行角色用匯入用的 commit 匯入正式資源並對齊，再以匯入後的 commit 套用預期差異並驗收，開啟 termination protection；從匯入起凍結 bump 後端版號的合併。
7. 完成部署 workflow、`infra-ci.yml`、Web CD 來源檢查與文件後合併本變更；驗收兩個 CD 與測試部署，再停用長期金鑰。

回滾：合併前，正式資源仍可用舊流程管理（匯入的資源都設 `Retain`，關閉 termination protection 後刪除 stack 不會刪除資源）；合併後到停用長期金鑰之前，可還原舊的 `backend-cd.yml` 以長期金鑰部署，之後依「回復與緊急關閉」執行漂移偵測並以模板重新套用。
