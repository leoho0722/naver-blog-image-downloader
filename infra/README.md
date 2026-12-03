# 基礎設施操作手冊

這份文件說明本專案所有 AWS 基礎設施怎麼定義、怎麼部署、出問題時怎麼回復。測試環境與正式環境都由 `infra/` 底下的 CloudFormation 模板建立與更新，不再有任何手動部署腳本。

寫給誰：要改模板、調整環境設定、處理部署失敗，或要接手維運的人。不需要先懂 CloudFormation，文件會用白話說明每個名詞。

通則：

- 命令都從 repo 根目錄執行。
- 這個 repo 是公開的：**不要把帳號 ID、含帳號 ID 的 ARN 或網址、測試 API 的 ID 與網址、任何 secret 的 ARN 寫進 repo、PR、issue 或公開的 log**。文件裡一律用 `<AccountId>` 或 shell 變數代替；需要帳號 ID 時，在自己的終端機用 `aws sts get-caller-identity` 取得。
- 指令範例中的金鑰一律以 profile 名稱或 `<...>` 佔位，不要把真實金鑰貼進任何檔案。
- 區域是 `ap-northeast-1`。

## 情境導覽

| 我想要… | 看哪一節 |
| --- | --- |
| 知道有哪些模板、stack 與誰負責部署 | 模板與 stack 一覽 |
| 改一個設定值（記憶體、CORS、模型名稱…） | 參數與設定值的來源 |
| 在測試環境試我的分支 | CI／CD 與一致性檢查（Deploy Test）、本機部署測試環境 |
| 從零建立測試環境，或重新給定測試的受保護值 | 本機部署測試環境 |
| 發版前確認該做哪些事 | 發版檢查清單 |
| 正式環境部署成功但功能壞了 | 回復與緊急程序 |
| 刪掉測試 stack 之後清理留下來的資源 | 刪除政策與清除保留資源 |
| 部署帳戶基礎 stack（角色、ECR） | 本機操作正式環境與帳戶基礎 stack |
| 正式 stack 不見了或要重新接管 | 重新匯入正式資源、災難復原 |
| GitHub 登入 AWS 失敗 | 共用的 GitHub OIDC provider、不可變 sub 前綴與 repo 轉移 |
| 搞懂為什麼這樣設計 | 其他設計決策 |

## 模板與 stack 一覽

| 模板 | 內容 | stack 名稱 | 參數檔 | 誰部署 |
| --- | --- | --- | --- | --- |
| `infra/photo-resources.yaml` | Python Lambda 函式、執行角色、兩個客戶受管政策（S3 與自呼叫權限、日誌權限）、S3 bucket、日誌群組 | `test-photo-resources`、`prod-photo-resources` | `infra/params/test-photo-resources.json`、`infra/params/prod-photo-resources.json` | 正式：Backend CD；測試：Deploy Test workflow |
| `infra/api-gateway.yaml` | HTTP API、stage、這個 API 的全部路由、整合、CORS、Lambda 呼叫權限 | `test-api-gateway`、`prod-api-gateway` | `infra/params/test-api-gateway.json`、`infra/params/prod-api-gateway.json` | 正式：Backend CD；測試：Deploy Test workflow |
| `infra/ai-parser.yaml` | Go AI 解析器的 Lambda 函式、執行角色、日誌群組與 Anthropic secret 的讀取權限 | `test-ai-parser`、`prod-ai-parser` | `infra/params/test-ai-parser.json`、`infra/params/prod-ai-parser.json`（兩個檔都只有 `Environment`） | 測試：Deploy Test workflow；正式：以正式參數檔經正式執行角色部署，Backend CD 不部署這份模板 |
| `infra/account-bootstrap.yaml` | 兩個環境的部署角色與 CloudFormation 執行角色、測試的權限邊界 `naver-test-boundary`、三個 ECR repository | `naver-account-bootstrap` | `infra/params/naver-account-bootstrap.json` | 本機以暫時啟用的 `naver-prod-deployer`；不由 CD 部署 |

重點：

- **photo-resources 與 api-gateway 是兩個環境共用的模板**，用參數 `Environment`（只接受 `test` 與 `prod`）區分。正式環境的資源名稱寫在正式參數檔，與既有資源一致；測試環境不給名稱，由 stack 名稱衍生（例如函式是 `test-photo-resources-python-photo-parser`）。
- **Go 的資源另放在 `ai-parser.yaml`，不放進共用模板**。Go 與 Python 由各自的流程與版號部署：只改 Go，不應該牽動 Python 的正式部署。
- **每個 stack 都有對應的參數檔** `infra/params/<stack 名稱>.json`，內容是 `ParameterKey`／`ParameterValue` 的 JSON 清單，每次部署都明確傳入。
- 模板裡的 **條件一律以「功能」命名**（例如 `UsePermissionsBoundary`、`HasWhatsNewRoute`、`ThrottleWholeStage`、`ThrottleAiRouteOnly`），只在 `Conditions` 區段由 `Environment` 或參數推得一次，資源只引用條件名稱，不直接比對環境名稱。新增環境或調整差異時，只需要改 `Conditions` 區段。
- **AI 路由沒有開關**：兩份共用模板與四個共用參數檔都沒有 `EnableAiParser` 參數與 `AiParserEnabled` 條件。`api-gateway.yaml` 在兩個環境一律建立 `POST /api/photos/agent` 的路由、整合與呼叫權限，`photo-resources.yaml` 的 Python 函式一律有 `AI_IMAGE_HOSTS`。原本的開關有一個缺陷：CloudFormation 不允許 `DependsOn` 指向有條件的資源，stage 就無法保證在 AI 路由建立之後才對它設定節流。長期關閉 AI 因此不再是改參數檔，而是修改模板移除 AI 路由並經 PR 發版（程序見「AI 費用的緊急關閉」）。

## 參數與設定值的來源

每個值依性質放在下面其中一處，這樣設定值的來源都能在 PR 審查，不會有人在 AWS 主控台改了卻沒人知道。

| 性質 | 放在哪裡 | 例子 | 怎麼改 |
| --- | --- | --- | --- |
| 設計上固定的值 | 模板本身（兩個環境不同時，放在以 `Environment` 為鍵的 `Mappings`） | Python 記憶體 2048 MB 與逾時 120 秒；Go 記憶體 2048 MB 與逾時 360 秒；Go 的模型 `claude-sonnet-5-5`；核准的圖片主機清單；節流（測試整個 stage、正式只有 AI 路由，都是每秒 2 個請求、突發 5 個）；bucket 的生命週期規則與版本控制；日誌保留天數；兩個環境的 CORS（含允許的標頭）；API、stage 與函式的描述；詳細指標開關；`DEBUG_MODE` | 改模板，經 PR 審查後由對應的流程部署 |
| 公開的環境識別與名稱 | `infra/params/<stack 名稱>.json` | `Environment`（四個共用參數檔與兩個 `ai-parser` 參數檔都有）、正式資源名稱（函式、角色與路徑、兩個受管政策、bucket、API 名稱、stage 名稱）；帳戶 stack 的 `GitHubSubjectPrefix`、正式 API ID、三個 ECR repository 名稱 | 改參數檔，經 PR 審查；參數檔的變動會觸發對應的 CI |
| 每次部署才確定的值 | 部署時傳入，不寫進參數檔 | `PythonImageUri`、`GoImageUri`（映像的完整位址，以 `@sha256:` digest 固定版本） | CD、Deploy Test 與本機部署各自在部署時產生 |
| 含帳號 ID 或需要保護的值 | 只存在 stack 裡，只在本機第一次建立 stack 時給定 | Anthropic secret 的 ARN（`AnthropicSecretArn`）、測試的 Web 來源（`WebOrigin`） | 見下方「受保護值」 |
| GitHub 設定 | `production` 與 `test` 兩個 environment | environment secret `AWS_ACCOUNT_ID`、environment 變數 `AWS_REGION` | 見「帳戶基礎 stack 與部署身分」 |

不放進 GitHub 的值：測試 API 的 ID、測試 bucket 名稱、測試 Web 來源與 Anthropic secret ARN。部署角色與執行角色的 ARN、ECR repository 的網址，都由 workflow 以 `AWS_ACCOUNT_ID`、區域與命名規則組成。

為什麼不把所有值都做成「沿用 stack 前值」：這樣改了模板的預設值不會影響既有 stack、也不會報錯，模板就不再代表實際狀態。所以只有真的不能放進 repo 的值才這樣處理。

### 受保護值

受保護的值有兩個，模板都設為 `NoEcho`（`describe-stacks` 只會顯示 `****`）：

| 值 | 參數 | 用在哪個 stack | 取得方式 |
| --- | --- | --- | --- |
| 測試用的 Anthropic secret 的完整 ARN | `AnthropicSecretArn` | `test-ai-parser` | 金鑰存放在 Secrets Manager 的測試 secret（名稱在 `test/` 底下，例如 `test/ai-photo-parser/anthropic`）。取得 ARN：`aws secretsmanager describe-secret --secret-id <secret 名稱> --query ARN --output text` |
| 測試 Web 預覽的來源（協定加網址加連接埠，不含路徑與結尾斜線） | `WebOrigin` | `test-photo-resources`（bucket 的 CORS）、`test-api-gateway`（API 的 CORS） | 本機預覽固定用 4173 連接埠，所以是 `http://localhost:4173`；遠端來源必須是 HTTPS。必須與瀏覽器網址的來源完全相同 |

行為與注意事項：

- **只在第一次建立 stack 時由本機給定。之後的部署省略這兩個參數，`aws cloudformation deploy` 就沿用 stack 既有的值**（已實測：第二次部署時三個測試 stack 的變更集都是空的）。CD 與 Deploy Test workflow 因此完全不需要知道這些值。
- 第一次建立 `test-photo-resources` 與 `test-api-gateway` 時**沒給 `WebOrigin`，bucket 與 API 就不會設 CORS**，瀏覽器會被擋下；`AnthropicSecretArn` 沒有預設值，沒給會讓建立失敗。
- 刪掉 stack 再重建時，這兩個值都要重新給定（做法見「本機部署測試環境」）。要**修改**受保護值，也是以相同方式在那一次明確傳入，之後的部署再省略。
- 想確認目前 stack 實際用的值（結果含帳號 ID，只在自己的終端機看，不要貼到公開處）：
  - Web 來源：`aws apigatewayv2 get-api --api-id <測試 API ID> --query CorsConfiguration`（API ID 在 `test-api-gateway` 的 Outputs）。
  - Secret ARN：Go 函式的環境變數 `ANTHROPIC_SECRET_ARN`（需要 Lambda 讀取權限，見「本機操作身分」）。
- 金鑰本身不在 CloudFormation 或 Lambda 設定裡：Go 函式只拿到 secret 的 ARN，在初始化時用自己的角色讀一次 Secrets Manager。細節見 [`apps/backend-go/README.md`](../apps/backend-go/README.md) 的「金鑰讀取」。

## stack 之間的介面與建立順序

stack 之間只透過 CloudFormation 的 export 傳遞值，名稱一律以 `<環境>-` 開頭，匯入的一方一律用 `Fn::ImportValue` 取得，不自己重新推導：

| 提供方 | export 名稱 | 匯入方 |
| --- | --- | --- |
| `<環境>-photo-resources` | `<環境>-PhotoBucketName` | `<環境>-ai-parser` |
| `<環境>-photo-resources` | `<環境>-PythonFunctionArn` | `<環境>-api-gateway` |
| `<環境>-ai-parser` | `<環境>-GoFunctionArn` | `<環境>-api-gateway`（兩個環境一律匯入，沒有條件） |

- API 的 ID 與 stage 名稱只是 `<環境>-api-gateway` 的 Outputs（`ApiId`、`StageName`），**不 export**：沒有其他 stack 需要它們，也不讓測試 API 的 ID 經過其他 stack。
- **建立順序**：`photo-resources` → `ai-parser` → `api-gateway`。**刪除順序相反**：CloudFormation 不允許刪除還被別的 stack 匯入的 export，也不允許刪除提供方 stack。
- export 一旦被匯入就**不能改名或移除**，名稱由 `infra/contract` 的一致性測試固定。
- `api-gateway` 擁有這個 API 的全部路由（含 `/api/photos/agent`）：每條路由各有自己的整合與呼叫權限。`/api/photos/agent` 的三個資源在兩個環境一律建立、沒有條件，Go 函式的 ARN 一律以 `Fn::ImportValue` 匯入，所以 Go 映像更新只動 `ai-parser`，不動 API。
- **每個環境都必須先有自己的 `ai-parser` stack，才能建立或更新 `api-gateway`**：匯入不到 `<環境>-GoFunctionArn` 時，API stack 的更新會失敗並回滾。正式環境的順序是 `prod-photo-resources` → `prod-ai-parser` → `prod-api-gateway`；`prod-ai-parser` 以 `infra/params/prod-ai-parser.json` 部署，檔案只有 `Environment: prod`，Go 映像位址與 Anthropic secret 的 ARN 在部署時才給定，不寫進檔案。

## 正式與測試的差異清單與收斂條件

原則：正式環境的差異大多是「如實重現正式現況」，不是設計選擇。**改變正式環境的行為一律是獨立的變更**，不夾帶在別的變更裡：先確認不影響正式功能，再改模板，經 PR 審查後 bump 後端版號由 Backend CD 部署。

### 目前仍然不同的項目

| 項目 | 正式 | 測試 | 為什麼不同 | 什麼時候可以收斂 |
| --- | --- | --- | --- | --- |
| API 的 CORS 來源與方法 | 來源 `*`；方法 `POST`、`OPTIONS` | 來源是受保護參數 `WebOrigin`；方法 `POST` | 正式是建立 API 時的現況；測試的來源是受保護值。兩個環境的允許標頭已經相同（`content-type`、`idempotency-key`：AI 路由上線時，正式加上 AI 提交會帶的 `idempotency-key`；預檢由 API Gateway 回應，模板沒有 `OPTIONS` 路由） | 正式要限定來源時，改 `api-gateway.yaml` 的 `Mappings` |
| stage 名稱、API 與 stage 描述、詳細指標 | `default`、`Created by AWS Lambda`、開啟 | `test`、自訂描述、關閉 | stage 名稱是正式網址的一部分，改名會改網址 | stage 名稱不收斂；描述與詳細指標可隨時改 `Mappings` |
| 節流的範圍 | 只對 AI 路由 `POST /api/photos/agent`：每秒 2 個請求、突發 5 個（stage 的 `RouteSettings`，條件 `ThrottleAiRouteOnly`）；stage 預設與其他路由沒有節流 | 整個 stage 每秒 2 個請求、突發 5 個（`ThrottleWholeStage`） | 兩邊的網址都公開、模型呼叫有費用；正式 stage 還承載既有的 Python 路由，不能整個 stage 節流 | 不收斂：節流值相同，範圍不同是為了不擋到正式的 Python 路由；要調整節流值，改共用模板並 bump 後端版號 |
| `POST /api/whatsNew` 路由與 `whatsnew/` 的讀寫權限 | 有（`HasWhatsNewRoute`） | 沒有 | 正式網站使用 | What's New 功能移除時，連同路由與權限一併從模板刪除 |
| 資源名稱 | 固定名稱，寫在參數檔（與既有資源一致，不能改） | 由 stack 名稱衍生；bucket 由 CloudFormation 產生名稱 | 正式名稱已在使用 | 不收斂 |
| IAM 角色路徑 | 角色 `/service-role/`、日誌政策 `/service-role/`、存取政策 `/` | 全部 `/` | 正式是 Lambda 主控台建立的現況 | 不收斂（改路徑要替換角色） |
| 日誌政策的 `logs:CreateLogGroup`（整個區域） | 有（`AllowLogGroupCreation`） | 沒有 | 正式是 Lambda 主控台產生的內容，如實保留 | 日誌群組已由模板建立，這條權限實際用不到；可在獨立的變更中移除 |
| 測試專用的 S3 權限 | 沒有 | `s3:AbortMultipartUpload`（`packages/`）與整個 bucket 的 `s3:ListBucket` | 測試需要清除中斷的分段上傳與確認物件是否存在 | 不收斂 |
| bucket 生命週期 | 只有 `jobs/` 一天到期 | `jobs/`、`packages/` 都一天到期，並清除中斷的分段上傳 | 正式現況；正式的 `packages/` ZIP 目前不會到期 | 在獨立的變更中補上正式的 `packages/` 到期規則（要考慮使用者可下載 ZIP 的保存期） |
| bucket 版本控制 | 開啟 | 關閉 | 正式現況；但生命週期沒有舊版本到期規則，儲存量會一直累積 | 在獨立的變更中補上舊版本到期規則，另行追蹤 |
| bucket CORS | 沒有 | 有（`WebOrigin`） | 正式現況 | 不收斂 |
| 日誌保留天數 | Python 7 天 | Python 與 Go 各 14 天 | 正式現況 | 可隨時改 `Mappings` |
| 函式描述 | 空字串 | 有自訂描述 | 正式現況 | 可隨時改 `Mappings` |
| `DEBUG_MODE` 環境變數 | `true` | 不設定 | Python 程式以「有值就開啟」判斷，連字串 `false` 都會被當成開啟，所以測試必須整個不設定 | 正式要關閉時，把 `Mappings` 的值改成空字串 |
| 權限邊界 | 正式的 Python 執行角色不套用 | 測試的執行角色一律套用 `naver-test-boundary` | 避免改變正式現有權限 | 為正式 Lambda 角色加上不縮減現有權限的邊界，留待後續變更 |
| ECR repository 設定 | 標籤可變、推送時不掃描 | 標籤不可變、推送時掃描 | 正式 repository 是既有的，設定如實接管 | 新流程的映像標籤都是唯一的，可評估正式也改為不可變與掃描，另行決定 |

### 已經收斂的項目

兩個環境現在由同一份模板定義，下列項目不再有差異：

- 整合的位址一律是函式 ARN 本身（`AWS_PROXY`、`POST`、payload 版本 `2.0`、逾時 30000 毫秒）。
- Lambda 呼叫權限的 `SourceArn` 一律是 `<API>/*/*/<路徑>`，且不帶 `SourceAccount`（如實重現正式現況，要收緊是獨立的變更）。
- 兩個環境都用兩個客戶受管政策，不再是「正式用受管政策、測試用內嵌政策」。
- 自呼叫權限一律涵蓋不帶版本與帶版本的函式 ARN（見「其他設計決策」）。
- 兩個環境都由 API Gateway 處理 CORS，允許的標頭相同（`content-type`、`idempotency-key`）。
- `POST /api/photos/agent` 的路由、整合與呼叫權限，以及 Python 的 `AI_IMAGE_HOSTS`，兩個環境一律存在，沒有開關（見上方「重點」）。

### 最終模板已經移除的項目

正式環境原本有、但最終模板已不再包含：Function URL 與它的兩條公開呼叫權限、`ANY /naver-blog-image-downloader` 路由與其整合和權限（見「其他設計決策」）。

## 帳戶基礎 stack 與部署身分

`naver-account-bootstrap` 定義「CD 自己的權限」，所以由本機部署，不由 CD 部署。它管理：

| 資源 | 用途 | 權限範圍 |
| --- | --- | --- |
| `naver-deploy-prod` | GitHub Actions 以 OIDC 取得的正式部署角色 | 只能操作名稱以 `prod-` 開頭的 stack 的變更集、推送正式 ECR repository、把正式執行角色交給 CloudFormation；**本身不能建立資源，也沒有 `cloudformation:DeleteStack`** |
| `naver-deploy-test` | 測試部署角色 | 同上，範圍換成 `test-` 開頭的 stack、兩個測試 ECR repository 與測試執行角色 |
| `naver-cfn-exec-prod` | 正式的 CloudFormation 執行角色：實際建立與修改資源的是它 | 只能管理以參數傳入的正式資源（函式、角色、兩個受管政策、bucket、日誌群組）與正式 API ID 底下的 API Gateway 資源；沒有 `cloudformation:DeleteStack`；拒絕修改部署角色、執行角色與權限邊界 |
| `naver-cfn-exec-test` | 測試的 CloudFormation 執行角色 | 只能管理 `test-` 開頭的函式、角色、受管政策與 bucket、`/aws/lambda/test-*` 日誌群組、`test/*` secret、帶 `Environment=test` 標籤的 HTTP API 與 stage，以及正式 API 以外的路由、整合與 deployment；建立角色必須附上 `naver-test-boundary`，且拒絕移除或換成其他邊界；明確拒絕正式資源與正式 API ID，也拒絕修改部署角色、執行角色與權限邊界 |
| `naver-test-boundary` | 測試用的權限邊界（permissions boundary） | 測試的 Lambda 角色實際可用的權限，是「自己的政策」與「這份邊界」的交集。邊界只涵蓋 Lambda 執行時需要的權限（測試 bucket 的物件讀寫、寫入 `/aws/lambda/test-*` 日誌、呼叫 `test-` 函式、讀取 `test/*` secret），不含 API Gateway、IAM、sts 與建立日誌群組的權限，所以測試角色即使政策寫錯，也無法修改任何 API 或再建立、提升其他角色 |
| 三個 ECR repository | 正式 Python 映像、測試 Python 映像、測試 Go 映像（名稱寫在參數檔） | 生命週期只保留最近 10 個映像（依推送時間，不論標籤格式）；刪除 stack 時映像保留 |

**登入與部署的流程**：GitHub Actions job → 以 OIDC 向 AWS 換取部署角色的短期憑證 → 部署角色只能建立「指定使用執行角色」的變更集 → CloudFormation 以執行角色的身分建立資源。所以 CD 即使被劫持，也只能做執行角色允許的事。

**信任條件**：

- 部署角色信任帳戶內既有的 GitHub OIDC provider（ARN 由 `${AWS::AccountId}` 組成，模板不寫死帳號 ID，也不管理 provider 本身，見「共用的 GitHub OIDC provider」）。
- 要求 audience 為 `sts.amazonaws.com`。
- `sub` 以 `StringEquals` 完全比對（不用萬用字元）：正式只接受 `<GitHubSubjectPrefix>:environment:production`，測試只接受 `<GitHubSubjectPrefix>:environment:test`。前綴是 `repo:<owner>@<ownerId>/<repo>@<repoId>` 的不可變格式，寫在 `infra/params/naver-account-bootstrap.json`。
- GitHub 的 `production` 與 `test` 兩個 environment，部署分支都只允許 `main`：從功能分支執行、宣告這兩個 environment 的 job 會被 GitHub 擋下，拿不到 OIDC token。

**GitHub 端的設定**（用 `gh` 確認；owner 與 repo 名稱是公開資訊）：

```bash
# 兩個 environment 的部署分支規則（應只有 main）
gh api repos/leoho0722/naver-blog-image-downloader/environments/production/deployment-branch-policies
gh api repos/leoho0722/naver-blog-image-downloader/environments/test/deployment-branch-policies

# secret 與變數的名稱（應各有 AWS_ACCOUNT_ID 與 AWS_REGION，值不會顯示）
gh secret list --env production
gh variable list --env production
gh secret list --env test
gh variable list --env test

# 是否啟用不可變的 sub（use_immutable_subject 應為 true）
gh api repos/leoho0722/naver-blog-image-downloader/actions/oidc/customization/sub
```

`AWS_ACCOUNT_ID` 由維運者自己在終端機設定，值不會出現在任何檔案或對話中，例如：

```bash
aws sts get-caller-identity --query Account --output text | gh secret set AWS_ACCOUNT_ID --env production
```

**其他注意事項**：

- 帳戶內還有其他專案的資源，所有角色與邊界都以名稱前綴、參數傳入的正式資源名稱與標籤限定範圍，不涵蓋它們。
- **前提：帳戶內不得存在沒有權限邊界、名稱以 `test-` 開頭的角色。** 測試執行角色對 `test-` 角色做 `PutRolePolicy`、`DeleteRolePolicy`、`AttachRolePolicy`、`DetachRolePolicy` 時，要求目標角色帶 `naver-test-boundary`。但 `UpdateAssumeRolePolicy` 與受管政策版本相關的動作不支援這個條件，所以一旦出現沒有邊界的 `test-` 角色（例如手動建立的），它的信任政策或附加的受管政策仍可能被改寫。這種角色要以本機身分清除，不能經由測試執行角色處理。檢查方式：`aws iam list-roles --query 'Roles[?starts_with(RoleName, \`test-\`)].RoleName'` 列出的每個角色，`get-role` 都要看得到 `naver-test-boundary`。
- 這個 stack 開啟 termination protection；模板大小有上限，見「本機操作正式環境與帳戶基礎 stack」。
- **信任假設**：正式執行角色能改寫正式 Lambda 執行角色的受管政策，所以實際效果是「能把 commit 合併到 `main` 的人，等同擁有帳戶管理權限」，由 GitHub 的合併權限與 CD 的來源檢查守住。
- **API Gateway 的限制**：HTTP API 的路由與整合不能加標籤，無法依標籤授權。所以 API 本身與 stage 依標籤限定（建立時要求 `Environment=test`，修改與刪除時比對 `Environment` 標籤），路由與整合等子資源則允許 `/apis/*` 底下的操作並明確拒絕正式 API ID；另由 `infra/contract/shared` 的測試確保共用模板中每個路由、整合與 stage 的 `ApiId` 都是指向同一份模板內 API 的 `!Ref`。**已知的殘餘風險**（PR #40 審查，尚未收斂）：
  - 其他專案 HTTP API 的路由、整合、deployment 與 CORS，都在測試執行角色的 `/apis/*` 範圍內，只排除本專案的正式 API。
  - 只要其他專案的 API 也帶 `Environment=test` 標籤，它本身與它的 stage 也在範圍內。
  - 「只執行 `main` 上審查過的模板」只對 Deploy Test 成立：持有 `naver-test-deployer` 的人可以在本機用尚未合併的模板，經由 `naver-cfn-exec-test` 部署（發版檢查清單也建議這樣預演），部署角色與本機身分都只限制執行角色、不限制模板內容。所以能修改其他專案 API 的實際門檻是「持有 `naver-test-deployer`」，`infra/contract/shared` 的一致性檢查只保護經 PR 審查的模板。
  - 以測試 API ID 做允許清單不可行：路由與 API 在同一次 stack 建立中產生，事先不知道 ID，而且測試 API ID 不寫進公開的 repo。
  - 後續變更會改用本專案專屬的標籤鍵，並另外設計子資源的限定方式。在那之前，`naver-test-deployer` 只發給帳戶擁有者，不交給其他人。
- 建立帶標籤的 HTTP API stage 時，CloudFormation 另外會呼叫 `apigateway:TagResource`；帳戶模板已授權這個動作（以及 `UntagResource`）。

## 本機操作身分

本機有兩個 IAM user，各自限定範圍。兩者都是長期金鑰，只在需要時使用；金鑰只存在自己電腦的 AWS profile 裡，不進 repo。

`naver-prod-deployer` 的 access key 平時是停用狀態（2026-12-03 起），要操作正式環境或帳戶基礎 stack 時，再由帳戶擁有者暫時啟用。**過渡狀態：帳戶擁有者目前仍以本機具名 profile `naver-root` 的 root access key 執行 root 才能做的操作**（例如更新兩個 deployer 的政策、啟用或停用金鑰）。root 金鑰無法用 IAM 政策或權限邊界限縮，一旦外洩影響整個帳戶，所以這不是長期做法。後續變更（與「改用專案專屬標籤鍵」同一個基礎設施變更）會：

1. 改用 IAM Identity Center（帳戶已經有 Identity Center 的管理員權限集角色，可以直接沿用），或建立一個要求 MFA 的管理用 IAM 角色，承接這些操作。
2. 確認新身分可用後，刪除 root access key；之後 root 才能做的事只在主控台以 MFA 進行。

在那之前：

- root 金鑰只放在本機的具名 profile `naver-root`，不放進任何 CI、repo 或 GitHub secret。
- 本機的 `default` profile 不放任何金鑰（2026-12-03 起）。AWS CLI、SDK 與其他工具在沒有指定 profile 時會讀 `default`；它沒有金鑰，忘了指定 profile 的指令就會直接失敗，不會默默以 root 執行。
- root 操作一律明確寫出 `--profile naver-root`（或 `AWS_PROFILE=naver-root`），不要把 `AWS_PROFILE` 長期設成 `naver-root`。

| 身分 | 用途 | 範圍 | 使用規則 |
| --- | --- | --- | --- |
| `naver-test-deployer`（政策 `NaverTestDeployerPolicy`） | 本機部署與操作測試環境 | 操作 `test-photo-resources`、`test-ai-parser`、`test-api-gateway` 三個 stack、推送測試 ECR 映像、把 `naver-cfn-exec-test` 交給 CloudFormation（`iam:PassRole`） | 部署時一律以 `--role-arn` 指定測試執行角色。**沒有 Lambda 列表、日誌讀取等權限**，這類讀取檢查改用暫時啟用的 `naver-prod-deployer` |
| `naver-prod-deployer`（政策 `NaverProdDeployerPolicy`） | 匯入正式資源、部署帳戶基礎 stack、管理 `whatsnew/` 內容、緊急修復；也用於讀取檢查 | 操作 `prod-*` 與 `naver-account-bootstrap` stack（含開關 termination protection）、執行匯入、建立部署角色與執行角色、把 `naver-cfn-exec-prod` 交給 CloudFormation、讀寫刪除正式 bucket 的 `whatsnew/`（含刪除舊版本）、讀取本專案涉及的服務設定與 CloudWatch 指標、修改本專案三個 ECR repository 的設定；**不能管理 OIDC provider，也不能修改帳戶內其他專案的資源** | **它能建立部署角色，權限屬於帳戶管理等級，不是受限身分**。平時停用 access key，只在上述情況暫時啟用，用完立刻停用；建議以 MFA 保護（目前政策沒有強制 MFA）；每次啟用前都要取得使用者同意 |

兩個政策的內容以 IAM 裡的實際版本為準（政策由帳戶擁有者以 root 建立，不在 repo）。政策有 5 個版本的上限，更新時要先刪除不再使用的舊版本。

啟用與停用 `naver-prod-deployer` 的 access key（需要有 IAM 權限的管理身分，`<管理身分 profile>` 是帳戶擁有者自己的 profile，過渡期間是 `naver-root`）：

```bash
# 查看金鑰 ID 與狀態
aws iam list-access-keys --user-name naver-prod-deployer --profile <管理身分 profile>

# 啟用
aws iam update-access-key --user-name naver-prod-deployer \
  --access-key-id <AccessKeyId> --status Active --profile <管理身分 profile>

# 用完立刻停用
aws iam update-access-key --user-name naver-prod-deployer \
  --access-key-id <AccessKeyId> --status Inactive --profile <管理身分 profile>
```

使用前確認身分：

```bash
export AWS_PROFILE=naver-prod-deployer
aws sts get-caller-identity
```

## CI／CD 與一致性檢查

### workflow 一覽

| workflow | 何時執行 | 做什麼 | AWS 權限 |
| --- | --- | --- | --- |
| Backend CI（`backend-ci.yml`） | `pull_request`：`apps/backend/**`、兩份共用模板、四個共用參數檔（含測試環境）、`infra/contract/shared/**` 或根套件（`infra/contract/*.go`、`go.mod`、`go.sum`）變動。`push` 到 `main`：只有 `apps/backend/**`、兩份共用模板、兩個正式參數檔或 workflow 本身變動 | Ruff、Python 單元測試、共用模板的 `cfn-lint` 與 `infra/contract` 的 `shared` 子套件 | 無 |
| Backend CD（`backend-cd.yml`） | Backend CI 成功後（`workflow_run`） | 版號檢查（要部署的版號必須是 `main` 目前宣告的版號）、建置映像、部署兩個正式 stack、建立 tag 與 Release | 只有 `deploy` job 有 |
| Backend Go CI（`backend-go-ci.yml`） | `apps/backend-go/**`、共用 fixtures、`infra/ai-parser.yaml`、兩份共用模板、AI 解析器參數檔或 `infra/contract/**` 變動 | Go 格式、`go vet`、測試，以及 `infra/contract` 的 `aiparser` 子套件 | 無 |
| Infra CI（`infra-ci.yml`） | `infra/**` 或 `.github/workflows/**` 變動 | 全部模板的 `cfn-lint`、全部 workflow 的 `actionlint`、`infra/contract` 的 `gofmt` 與 `go vet`，以及整個 `infra/contract` 模組（根套件與 `shared`、`aiparser`、`account`、`workflows` 所有子套件）的 `go test -race ./...`（只檢查、不部署） | 無 |
| Deploy Test（`deploy-test.yml`） | 只能手動觸發（`workflow_dispatch`） | 建置 Go 與 Python 映像、更新三個測試 stack | 只有 `deploy` job 有 |
| Web CD（`web-cd.yml`） | Web CI 成功後（`workflow_run`） | 版號檢查、建立 tag 與 Release（不部署） | 無 |

沒有任何 CD 以 `workflow_run` 監聽 Infra CI，所以它的結果不會觸發部署。

**Backend CI 的 `push` 與 `pull_request` 觸發路徑刻意不同**：Backend CI 在 `main` 上成功後會接著觸發 Backend CD，而 CD 在版號沒有 bump 時一定失敗。所以 `push` 只保留會影響正式部署的檔案；測試環境的參數檔（`infra/params/test-*.json`）與 `infra/contract` 的一致性檢查（`shared` 子套件與根套件）只放在 `pull_request`，當作合併前的關卡，合併到 `main` 之後不會再觸發 Backend CI 與 Backend CD。`infra/ai-parser.yaml` 與它的參數檔則兩邊都不觸發。`infra/contract/workflows` 的測試分別檢查兩個事件的路徑。

### CD 只部署 main 上由 push 觸發的 commit

Backend CD 與 Web CD 以 `workflow_run` 接在 CI 之後。`workflow_run` 的分支條件比對的是「觸發端 workflow 執行的分支」，fork 的 PR 從名為 `main` 的分支發出時也符合，所以光靠分支條件擋不住。因此兩個 CD 的**每個 job**（Backend CD 的 `build`、`deploy`、`release`，Web CD 的 `version`、`release`）都要同時滿足：

- CI 的結論是成功；
- 觸發事件是 `push`（不是 `pull_request`）；
- 觸發端的 repository 是本 repo（不是 fork）；
- 觸發端的分支是 `main`。

checkout `head_sha` 之後，還要用 `git merge-base --is-ancestor` 確認該 commit 是 `origin/main` 的祖先；取不到 `origin/main` 或不符合時 job 失敗，不會放行。`infra/contract/workflows` 的測試檢查每個 job 都帶這些條件與確認步驟。

### Backend CD：用 CloudFormation 部署正式環境

workflow 層級權限是 `{}`（什麼都沒有），`concurrency` 設在 workflow 層級、不取消進行中的部署（取消到一半的 CloudFormation 更新風險比等待更高）。只有符合來源條件的 run（與下方三個 job 的 `if` 完全相同）才放進共用的 `backend-cd` group；不合格的 run（fork 從自己的 `main` 分支發的 PR、手動觸發的 Backend CI、`main` 上失敗的 Backend CI）同樣會觸發這個 workflow，三個 job 都會被略過，但 `concurrency` 在 job 的 `if` 判斷之前就生效，所以它們改以 `run_id` 各自放進獨立的 group（`backend-cd-skipped-<run_id>`），不會取代等待中的合法部署，外部人士開 fork PR 也無法藉此取消正式部署。合格的 run 在同一個 group 裡同一時間只有一個執行中與一個等待中，較新的等待 run 會取代較舊的。**排隊順序取決於 Backend CI 跑完的先後，不是 commit 的先後**，所以被取代或排在後面的 run，部署的不一定是較新的 commit；因此 `build` 與 `deploy` 都會比對「這次要部署的版號」與「`main` 目前宣告的版號」，不相等就失敗，不會把正式環境換回較舊的版本（見下方失敗時的處理）。三個 job，權限逐層縮小：

1. **build**（只有 `contents: read`，沒有任何 AWS 權限）：checkout `head_sha`（不保存憑證）；讀取 `apps/backend/pyproject.toml` 的版號，再以同樣的方式讀出 `origin/main` 上的版號，兩者不相等就失敗（不推送映像、不更新 stack）；`backend-v<version>` tag 已存在也失敗；建置映像（關閉 provenance 與 SBOM，Lambda 不接受 manifest list）並存成 artifact（保存 1 天）。映像裡的 pip 與 Playwright 安裝都在 Docker 建置容器內執行。
2. **deploy**（`environment: production`、`id-token: write`、`contents: read`，唯一能申請 OIDC token 的 job）：載入映像後、取得 AWS 憑證之前，重新取得 `origin/main` 再比對一次版號（縮小 `build` 到部署之間 `main` 又前進的時間窗；這個 job 不執行任何語言環境，所以改以 `sed` 讀 `[project]` 區段的 `version`），不相等就失敗，不推送映像也不更新任何 stack；接著以標籤 `<version>-<commit 前 12 碼>` 推送到正式 ECR（同一個標籤已存在時沿用它的 digest，代表同一個 commit 重跑）；再以映像 digest、參數檔、`CAPABILITY_NAMED_IAM` 與正式執行角色，依序更新 `prod-photo-resources`、`prod-api-gateway`，兩次都帶 `--no-fail-on-empty-changeset`。**這個 job 不執行套件安裝，也不執行該 commit 的腳本**（checkout 只為了取得模板與參數檔）；其中的 `docker` 指令只允許 `load`、`image inspect`、`tag`、`push`（`login` 若出現也可以），不能執行或建立容器（`run`、`exec`、`create`、`compose`），由 `infra/contract/workflows` 的測試檢查。
3. **release**（只有 `contents: write`）：兩個 stack 都成功才執行；在已部署的那個 commit 上建立 tag 與 Release，Release notes 涵蓋 `apps/backend`、兩份共用模板與四個參數檔的變動。

失敗時：

- CloudFormation 更新失敗會自動回滾，CD 失敗且不建立 tag。
- `prod-photo-resources` 成功但 `prod-api-gateway` 失敗時，正式函式已換成新映像、但沒有 tag。在 GitHub 的 run 頁面選「Re-run failed jobs」（或重跑整個 run）即可補完：映像標籤已存在而沿用 digest、photo stack 變更集為空、API stack 重試。
- 同一個版號、不同 commit 的部署（例如第一次部署失敗、修正後沒有 bump 版號）會推送新標籤與新映像，不會沿用修正前的映像。
- **模板或參數檔的變更和程式變更一樣，要 bump 後端版號才會部署**；`infra/ai-parser.yaml` 的變更不觸發 Backend CD，也不部署 Python 的正式 stack。只改測試環境參數檔或 `infra/contract` 一致性檢查的合併，不會觸發 Backend CI（`push`），所以也不會觸發 Backend CD（不會因為版號沒有 bump 而失敗）；這兩類變更在 PR 階段由 Backend CI 檢查。
- **版號不是 `main` 目前宣告的版號時失敗**：例如先後合併 `1.6.2` 與 `1.6.3` 兩個 commit，若 `1.6.3` 的 Backend CI 先跑完並完成部署，`1.6.2` 的 run 之後才輪到時會在版號檢查失敗，不會把正式環境換回 `1.6.2`。這時什麼都不用做；`1.6.2` 的變更已包含在 `1.6.3` 的 commit 裡，但不會有 `backend-v1.6.2` 的 tag 與 Release。
- **較新版號的 CD run 若被取消，要重跑它**：兩個 run 排隊時，若較舊版號的 run 取代了較新版號的等待 run，較新版號的 run 會被取消，而較舊版號的 run 又會因版號不符而失敗，結果沒有任何 run 部署 `main` 目前宣告的版號。到 GitHub Actions 找到被取消的那個 run（版號是 `main` 目前宣告的那個），選「Re-run all jobs」即可。
- 重跑舊的 run 會因為 tag 已存在而失敗，所以**不能當成回復方式**。

### Deploy Test：手動觸發的測試環境部署

只能由人在 GitHub Actions 手動執行，並從 `main` 觸發。合併到 `main` **不會**部署測試環境。

```bash
gh workflow run deploy-test.yml --ref main -f ref=<要部署的分支、tag 或 commit>
gh run watch
```

- 輸入的 `ref` 以環境變數傳進 shell（不直接展開在指令中），驗證格式後解析成完整的 commit SHA。
- **只能部署已經推送到本 repo 的分支或 tag 上的 commit**：fork 的 pull request 或只存在於 pull request 的 commit 會被拒絕。解析只看 checkout 已經取得的遠端分支、tag 與 commit（縮寫的 SHA 也可以），不會以輸入向 GitHub 另外抓取；解析出 SHA 之後，還會用 `git for-each-ref --contains` 確認它能從 `refs/remotes/origin` 的分支或 `refs/tags` 到達，沒有就失敗並說明原因。原因：GitHub 允許用 SHA 抓取 fork 的 pull request 裡的 commit，如果以輸入抓取，未經審查的 Go 程式就能被部署，成為能讀取測試用 Anthropic secret 的函式。要預演還沒合併的 fork 變更，先由有寫入權限的人把它推成本 repo 的分支。這個檢查需要完整歷史，所以解析之前的 checkout 設 `fetch-depth: 0`（取得所有遠端分支與 tag，不含 `refs/pull/*`）；`infra/contract/workflows` 的測試檢查這些設定。
- **映像取自輸入的 commit，模板與參數檔一律取自 `main`**（經過審查的版本）。
- `build` job 只有 `contents: read`、沒有 AWS 權限：輸入的 commit 被 checkout 到獨立資料夾，只用來建 Go 與 Python 映像，不執行裡面的本地 action 或腳本。
- `deploy` job 宣告 `environment: test`，從 `main` checkout 模板；以標籤 `<commit 前 12 碼>-<run_id>-<run_attempt>` 推送到兩個測試 ECR（測試 repository 的標籤不可變，標籤必須唯一）；依序更新 `test-photo-resources`、`test-ai-parser`、`test-api-gateway`，除了參數檔只傳入映像參數，受保護的值沿用 stack 前值。這個 job 的 `docker` 指令與 Backend CD 相同，只允許 `load`、`image inspect`、`tag`、`push`（`login` 若出現也可以），不能執行或建立容器。
- 執行摘要只寫三樣東西：commit SHA、兩個映像的 digest、三個 stack 的狀態。workflow **不讀取測試 API 的 ID 或網址**，也不把它們放進 `env:` 或步驟輸出（公開的 Actions log 看得到）。
- 從功能分支執行（`--ref <功能分支>`）時，`deploy` job 會被 `test` environment 的部署分支規則擋下，拿不到 OIDC token；`build` job 仍會執行，但它沒有 AWS 權限。

### Web CD

行為與 Backend CD 的來源檢查相同：`version` 與 `release` 兩個 job 都套用上面的四個來源條件與 `main` 祖先確認；其餘流程不變（版號沒有 bump 時略過發版，只顯示 notice）。

### 一致性檢查（`infra/contract`）

`infra/contract` 是獨立的 Go 模組，用 `gopkg.in/yaml.v3` 的 Node API 解析模板（保留 `!Ref`、`!If`、`!Sub`、`!ImportValue` 等簡寫），檢查的寫法是解析後的結構斷言，不比對原始文字排版，也不連線 AWS 或 GitHub。依性質分成幾個子套件。Infra CI 在 `infra/**` 或 workflow 變更時執行整個模組（`go test -race ./...`），所以每個子套件都有 Infra CI 把關；Backend CI 與 Backend Go CI 另外在各自的路徑變更時，先執行自己部署的模板對應的子套件，作為部署前的關卡：

| 子套件 | 檢查內容 | 由誰執行 |
| --- | --- | --- |
| `infra/contract`（根套件） | 各子套件共用的載入與求值工具本身：模板與參數檔的載入（保留 `!Ref`、`!If` 等簡寫標籤，拒絕未知標籤、重複的鍵、錨點與合併鍵）、條件求值、依參數化簡 `!If` 與資源求值、內建函式簡寫的辨識、workflow 載入、repo 路徑；這些工具出錯會讓所有子套件的檢查失真，所以也要執行測試 | Infra CI（`./...`）；Backend CI 在 `pull_request` 因它變動而觸發，但只執行 `./shared` |
| `infra/contract/shared` | 兩份共用模板：不含 Go 資源、沒有 `EnableAiParser`／`AiParserEnabled`、AI 路由資源在兩個環境一律建立且 stage 依賴它、正式 CORS 的允許標頭含 `idempotency-key` 且來源與方法不變、沒有 `OPTIONS` 路由、AI 路由的 `RouteSettings` 只在正式存在且 stage 其他節流不變、Python 一律有 `AI_IMAGE_HOSTS`、路由與整合都掛在同一份模板的 API、刪除政策分類、自呼叫權限、export 名稱、權限邊界條件、正式環境沒有公開入口（Function URL、`ANY` 路由、principal 為 `*` 的呼叫權限）、參數檔不含帳號 ID | Backend CI 的模板檢查 job（`./shared`）與 Infra CI（`./...`） |
| `infra/contract/aiparser` | AI 解析器模板：Go 角色只對單一 secret 授權、刪除政策分類、export 名稱、權限邊界、環境變數與固定值；測試與正式兩個參數檔只有 `Environment`、正式函式設定只放 secret ARN 不放金鑰、參數檔不含帳號 ID | Backend Go CI（`./aiparser`）與 Infra CI（`./...`） |
| `infra/contract/account` | 帳戶模板：信任條件（含沒有 OIDC provider 資源、provider ARN 由 `AWS::AccountId` 組成、只接受不可變格式的 `sub`）、權限範圍、沒有 `DeleteStack`、`infra/*.yaml` 與 `infra/params/*.json` 都不含 12 位數帳號 ID 或含帳號 ID 的 ARN | Infra CI（`./...`） |
| `infra/contract/workflows` | workflow 的結構：觸發條件、來源條件、權限分配、`needs`、environment、concurrency（Backend CD 的 group 依來源條件決定，不合格的 run 各自一組）、映像標籤格式、Backend CD 的 `build` 與 `deploy` 都比對 `origin/main` 的版號、每次部署都傳入參數檔、測試 API ID 不出現在 `env:` 與步驟輸出、持有 OIDC 權限的 `deploy` job 的 `docker` 指令只能是 `load`、`image inspect`、`tag`、`push` | Infra CI（`./...`） |
| `apps/backend-go/infra_contract_test.go` | 只核對 Go 常數與模板字面值：AI 路由路徑、AI 路由與 Python 的 `AI_IMAGE_HOSTS` 沒有開關、模型名稱規則、Go 函式的環境變數只有 `ANTHROPIC_SECRET_ARN`、圖片主機清單 | Backend Go CI |

本機執行：

```bash
# 一致性測試
(cd infra/contract && go test -race ./...)

# 格式與靜態檢查：Infra CI 對 infra/contract 整個模組執行，gofmt 有輸出就代表要修正
(cd infra/contract && gofmt -l . && go vet ./...)

# 模板檢查：CI 固定使用 cfn-lint 1.61.0
uvx cfn-lint@1.61.0 infra/*.yaml

# workflow 檢查
actionlint
```

**文字比對證明不了的事，不寫成看似涵蓋的測試**：部署 job 真的沒有執行該 commit 的腳本、摘要真的不含測試 API 的 ID 或網址、映像真的以 digest 部署，這些靠實際執行 workflow 後檢視 log 與摘要確認；結構上看得出的部分（例如 `deploy` job 沒有任何執行套件管理工具的步驟）仍由 `workflows` 子套件檢查。

## 本機部署測試環境

平常用 Deploy Test workflow 就夠了。下面這些情況才需要在本機部署：

- 第一次建立測試環境，或刪除 stack 後重建（要給定受保護值）；
- 想預演「還沒合併的模板變更」（Deploy Test 固定使用 `main` 的模板）；
- 修改受保護值。

Docker、AWS CLI 與部署指令在主機的 shell 執行（Dev Container 不保證提供 Docker 或 `cfn-lint`），並使用核准的測試身分；Web 的 build 與 preview 則在 Dev Container 執行。

### 部署指令的共同寫法

```bash
aws cloudformation deploy \
  --stack-name <stack 名稱> \
  --template-file infra/<模板>.yaml \
  --parameter-overrides "file://<參數檔>" \
  --capabilities CAPABILITY_NAMED_IAM \
  --role-arn <執行角色 ARN> \
  --no-fail-on-empty-changeset
```

- **`--capabilities CAPABILITY_NAMED_IAM`**：模板會建立有明確名稱的 IAM 角色與政策。CloudFormation 要求部署者明確表示「我知道這會建立有名稱的 IAM 資源」，沒有帶就會拒絕。所有部署（CD、Deploy Test、本機）都要帶。
- **`--role-arn`**：指定由執行角色代為建立資源（測試用 `naver-cfn-exec-test`，正式用 `naver-cfn-exec-prod`）。部署者本身的權限不夠建立這些資源，也不應該夠。
- **`--no-fail-on-empty-changeset`**：沒有變更時視為成功，重複部署不會報錯。
- **參數只能用「一個」`file://` 參數檔**：`--parameter-overrides` 的第一個值是 JSON 檔時，後面再接的 `Key=Value` 會被默默忽略。要多傳映像位址或受保護值，就用 `jq` 把額外參數併進參數檔的**複本**，再傳入複本：

  ```bash
  jq --arg image "$IMAGE_URI" \
     '. + [{ParameterKey: "PythonImageUri", ParameterValue: $image}]' \
     infra/params/test-photo-resources.json > "$WORK_DIR/photo-resources.json"
  ```

- 複本檔可能含受保護值，用完要刪除（`rm -rf "$WORK_DIR"`），不要放在 repo 裡。

### 準備映像

測試 ECR repository 的標籤不可變，所以每次推送都要用新標籤。映像一律建成 `linux/amd64`，關閉 provenance 與 SBOM（Lambda 只接受單一映像的 manifest，不接受 manifest list）。

```bash
export AWS_PROFILE=naver-test-deployer
export AWS_REGION=ap-northeast-1

AWS_ACCOUNT_ID="$(aws sts get-caller-identity --query Account --output text)"
ECR_REGISTRY="${AWS_ACCOUNT_ID}.dkr.ecr.${AWS_REGION}.amazonaws.com"
TEST_EXEC_ROLE_ARN="arn:aws:iam::${AWS_ACCOUNT_ID}:role/naver-cfn-exec-test"
PYTHON_REPOSITORY="test-python-photo-parser"
GO_REPOSITORY="test-go-agent-photo-parser"
IMAGE_TAG="$(git rev-parse --short=12 HEAD)-manual-$(date -u +%Y%m%d%H%M%S)"

aws ecr get-login-password | docker login --username AWS --password-stdin "$ECR_REGISTRY"

# apps/backend/.dockerignore 只讓 Dockerfile、requirements.txt 與 src/ 進入 build context，
# 本機的 .env（可能還留著舊的 AWS 金鑰）不會被送進去，也就不可能被打包進映像
docker build --platform linux/amd64 --provenance=false --sbom=false \
  -t "${ECR_REGISTRY}/${PYTHON_REPOSITORY}:${IMAGE_TAG}" \
  -f apps/backend/Dockerfile apps/backend
docker build --platform linux/amd64 --provenance=false --sbom=false \
  -t "${ECR_REGISTRY}/${GO_REPOSITORY}:${IMAGE_TAG}" \
  -f apps/backend-go/Dockerfile apps/backend-go

docker push "${ECR_REGISTRY}/${PYTHON_REPOSITORY}:${IMAGE_TAG}"
docker push "${ECR_REGISTRY}/${GO_REPOSITORY}:${IMAGE_TAG}"

# 以 digest 指定映像：標籤可以被改指到別的映像，digest 不行
PYTHON_DIGEST="$(aws ecr describe-images --repository-name "$PYTHON_REPOSITORY" \
  --image-ids "imageTag=${IMAGE_TAG}" --query 'imageDetails[0].imageDigest' --output text)"
GO_DIGEST="$(aws ecr describe-images --repository-name "$GO_REPOSITORY" \
  --image-ids "imageTag=${IMAGE_TAG}" --query 'imageDetails[0].imageDigest' --output text)"
PYTHON_IMAGE_URI="${ECR_REGISTRY}/${PYTHON_REPOSITORY}@${PYTHON_DIGEST}"
GO_IMAGE_URI="${ECR_REGISTRY}/${GO_REPOSITORY}@${GO_DIGEST}"
```

### 第一次建立（或刪除後重建）：給定受保護值

先在 Secrets Manager 準備測試用的 secret（已有就跳過；建立需要 Secrets Manager 權限，權限不足時請帳戶擁有者協助）。內容是 JSON，頂層欄位名稱是 `ANTHROPIC_API_KEY`；金鑰只放在 Secrets Manager，不放進 repo、文件、CloudFormation 參數或輸出。以不顯示的方式讀入金鑰，避免留在 shell 歷史紀錄（需要 `jq`）：

```bash
read -r -s -p "Anthropic 金鑰：" ANTHROPIC_API_KEY_INPUT; echo
aws secretsmanager create-secret --name test/ai-photo-parser/anthropic \
  --secret-string "$(jq -cn --arg key "$ANTHROPIC_API_KEY_INPUT" '{ANTHROPIC_API_KEY: $key}')"
unset ANTHROPIC_API_KEY_INPUT
```

取得受保護值，再依「建立順序」部署三個 stack（`photo-resources` → `ai-parser` → `api-gateway`）：

```bash
TEST_ANTHROPIC_SECRET_ARN="$(aws secretsmanager describe-secret \
  --secret-id test/ai-photo-parser/anthropic --query ARN --output text)"
read -r -p "測試 Web 預覽的來源（不含路徑，例如 http://localhost:4173）：" TEST_WEB_ORIGIN
WORK_DIR="$(mktemp -d)"

# 1. test-photo-resources：映像與 WebOrigin
jq --arg image "$PYTHON_IMAGE_URI" --arg origin "$TEST_WEB_ORIGIN" \
  '. + [{ParameterKey: "PythonImageUri", ParameterValue: $image},
        {ParameterKey: "WebOrigin", ParameterValue: $origin}]' \
  infra/params/test-photo-resources.json > "$WORK_DIR/photo-resources.json"
aws cloudformation deploy \
  --stack-name test-photo-resources \
  --template-file infra/photo-resources.yaml \
  --parameter-overrides "file://$WORK_DIR/photo-resources.json" \
  --capabilities CAPABILITY_NAMED_IAM \
  --role-arn "$TEST_EXEC_ROLE_ARN" \
  --no-fail-on-empty-changeset

# 2. test-ai-parser：映像與 secret ARN
jq --arg image "$GO_IMAGE_URI" --arg secret "$TEST_ANTHROPIC_SECRET_ARN" \
  '. + [{ParameterKey: "GoImageUri", ParameterValue: $image},
        {ParameterKey: "AnthropicSecretArn", ParameterValue: $secret}]' \
  infra/params/test-ai-parser.json > "$WORK_DIR/ai-parser.json"
aws cloudformation deploy \
  --stack-name test-ai-parser \
  --template-file infra/ai-parser.yaml \
  --parameter-overrides "file://$WORK_DIR/ai-parser.json" \
  --capabilities CAPABILITY_NAMED_IAM \
  --role-arn "$TEST_EXEC_ROLE_ARN" \
  --no-fail-on-empty-changeset

# 3. test-api-gateway：只有 WebOrigin
jq --arg origin "$TEST_WEB_ORIGIN" \
  '. + [{ParameterKey: "WebOrigin", ParameterValue: $origin}]' \
  infra/params/test-api-gateway.json > "$WORK_DIR/api-gateway.json"
aws cloudformation deploy \
  --stack-name test-api-gateway \
  --template-file infra/api-gateway.yaml \
  --parameter-overrides "file://$WORK_DIR/api-gateway.json" \
  --capabilities CAPABILITY_NAMED_IAM \
  --role-arn "$TEST_EXEC_ROLE_ARN" \
  --no-fail-on-empty-changeset

rm -rf "$WORK_DIR"
```

`test-photo-resources` 的 `WebOrigin` 與 `test-api-gateway` 的 `WebOrigin` 要是同一個值。

### 之後的更新

把上面 `jq` 裡的 `WebOrigin` 與 `AnthropicSecretArn` 兩項拿掉，**只傳映像參數**；`test-api-gateway` 直接傳 `file://infra/params/test-api-gateway.json` 即可。受保護值會沿用 stack 前值。這也是 Deploy Test workflow 的做法，可用來確認沿用行為：更新後三個 stack 的變更集（沒有程式變更時）應該是「沒有任何變更」，且 API 的 CORS 來源不變。

### 核對與測試

`naver-test-deployer` 沒有 Lambda 讀取權限。要核對函式設定時，暫時啟用 `naver-prod-deployer`（見「本機操作身分」）：

```bash
# Go 函式的環境變數「名稱」：應有 ANTHROPIC_SECRET_ARN、ANTHROPIC_MODEL、AI_IMAGE_HOSTS、S3_BUCKET_NAME，
# 而且沒有 ANTHROPIC_API_KEY（只列名稱、不列值）
AWS_PROFILE=naver-prod-deployer aws lambda get-function-configuration \
  --function-name test-ai-parser-go-photo-parser \
  --query 'keys(Environment.Variables)' --output json

# 三個 stack 的狀態
for stack in test-photo-resources test-ai-parser test-api-gateway; do
  aws cloudformation describe-stacks --stack-name "$stack" --query 'Stacks[0].StackStatus' --output text
done
```

端到端確認請用 Web 預覽：AI 與 Python 兩種模式各貼一篇測試文章，確認都取得照片，並測試打包下載。

### 以 Web 預覽連到測試 API

測試 API 的 ID 只在 `test-api-gateway` 的 Outputs 裡，不要貼進 repo、PR 或公開的 log。在 AWS shell 取得後，只把值帶到 Dev Container 的 Web 終端機：

```bash
aws cloudformation describe-stacks --stack-name test-api-gateway \
  --query 'Stacks[0].Outputs[].[OutputKey,OutputValue]' --output table
```

API 的基底網址是 `https://<ApiId>.execute-api.ap-northeast-1.amazonaws.com`（不含 stage），stage 是 `StageName` 輸出（`test`）。在 Dev Container 的終端機貼入：

```bash
read -r -p "API 基底網址（不含 stage）：" VITE_API_BASE_URL
export VITE_API_BASE_URL VITE_API_STAGE=test VITE_ENABLE_AI_PHOTO_PARSER=true
cd apps/web
pnpm build
pnpm preview --host 0.0.0.0 --port 4173 --strictPort
```

Vite 在 build 時讀取這三個環境變數。開啟 preview 後，確認瀏覽器網址的來源與部署時給定的 `WebOrigin` 完全相同，否則 CORS 會擋下請求。

### 輪替 Anthropic 金鑰

輪替時直接為同一個 secret 寫入新版本，不必更換 ARN，也不必重新部署 stack：

```bash
read -r -s -p "新的 Anthropic 金鑰：" NEW_ANTHROPIC_API_KEY; echo
aws secretsmanager put-secret-value \
  --secret-id test/ai-photo-parser/anthropic \
  --secret-string "$(jq -cn --arg key "$NEW_ANTHROPIC_API_KEY" '{ANTHROPIC_API_KEY: $key}')"
unset NEW_ANTHROPIC_API_KEY
```

Go 函式只在初始化時讀取一次金鑰，所以新建立的執行環境才會讀到新值；已經在執行的環境仍使用記憶體中的舊金鑰，直到 Lambda 回收它。**確認新值生效之前，先不要撤銷舊金鑰。** 若 secret 改用自訂的 KMS 金鑰，模板沒有對應權限，需另外替 Go 角色加上對該金鑰的 `kms:Decrypt`（使用 AWS 受管的 `aws/secretsmanager` 金鑰時不需要）。

## 本機操作正式環境與帳戶基礎 stack

正式 stack 平常只由 Backend CD 更新。本機操作正式環境只用於：部署帳戶基礎 stack、重新匯入、緊急回復，以及讀取檢查，一律使用暫時啟用的 `naver-prod-deployer`，並經正式執行角色。

### 部署帳戶基礎 stack

任何對 `infra/account-bootstrap.yaml` 或 `infra/params/naver-account-bootstrap.json` 的變更，都要在合併後由本機部署（CD 沒有這個 stack 的權限，也不該有）：

```bash
export AWS_PROFILE=naver-prod-deployer
export AWS_REGION=ap-northeast-1

# 先只建立變更集，不執行
aws cloudformation deploy \
  --stack-name naver-account-bootstrap \
  --template-file infra/account-bootstrap.yaml \
  --parameter-overrides file://infra/params/naver-account-bootstrap.json \
  --capabilities CAPABILITY_NAMED_IAM \
  --no-execute-changeset
```

輸出會顯示變更集的名稱（ARN）。用下面的指令逐項檢查，確認只有預期的變更：

```bash
aws cloudformation describe-change-set --change-set-name <變更集 ARN> \
  --query 'Changes[].ResourceChange.[Action,LogicalResourceId,ResourceType,Replacement]' --output table
```

沒問題才執行：

```bash
aws cloudformation execute-change-set --change-set-name <變更集 ARN>
aws cloudformation describe-stacks --stack-name naver-account-bootstrap \
  --query 'Stacks[0].[StackStatus,EnableTerminationProtection]' --output text
```

注意事項：

- 這個 stack **不帶 `--role-arn`**：由 `naver-prod-deployer` 自己的權限建立與修改角色。
- 變更集中，部署角色可能出現「Modify」但 `Replacement` 是 `False`、起因是執行角色的 `Arn`：部署角色的政策以 `!GetAtt` 引用執行角色的 ARN，ARN 沒有改變，屬於正常現象。
- **模板大小**：直接送出模板（`--template-file`）的上限是 51,200 位元組，這份模板目前約 50,012 位元組，已很接近上限；`infra/contract/account` 的測試守門，超過會讓測試失敗。超過時先考慮精簡模板；不得已才改成經 S3 上傳（需要一個暫存 bucket 與對應權限）。
- stack 的 termination protection 必須維持開啟。
- 輸出（`describe-stacks` 的 Outputs）含部署角色 ARN、執行角色 ARN 與三個 repository 網址，含帳號 ID，只在自己的終端機看。

### 驗證與漂移偵測

「漂移」指 AWS 上實際的設定與 stack 記錄的模板不一致（例如有人在主控台改了設定）。**漂移偵測只比對模板有寫出的屬性**，模板沒寫的非預設值看不出來；另外 `AWS::ApiGatewayV2::Integration` 不支援漂移偵測，要用 `aws apigatewayv2 get-integrations --api-id <API ID>` 自己逐項比對。

```bash
STACK=prod-photo-resources   # 或 prod-api-gateway、naver-account-bootstrap
DRIFT_ID="$(aws cloudformation detect-stack-drift --stack-name "$STACK" \
  --query StackDriftDetectionId --output text)"
aws cloudformation describe-stack-drift-detection-status \
  --stack-drift-detection-id "$DRIFT_ID" --query '[DetectionStatus,StackDriftStatus]' --output text
# 狀態為 DETECTION_COMPLETE 後，列出有差異的資源（IN_SYNC 代表沒有差異）
aws cloudformation describe-stack-resource-drifts --stack-name "$STACK" \
  --stack-resource-drift-status-filters MODIFIED DELETED
```

正式 API 的 ID 已在 `infra/params/naver-account-bootstrap.json`（公開值），不需要另外記：

```bash
PROD_API_ID="$(jq -r '.[] | select(.ParameterKey=="ProdApiId") | .ParameterValue' \
  infra/params/naver-account-bootstrap.json)"
PROD_FUNCTION="$(jq -r '.[] | select(.ParameterKey=="PythonFunctionName") | .ParameterValue' \
  infra/params/prod-photo-resources.json)"

# 正式 API 只應該有 POST /api/photos 與 POST /api/whatsNew 兩條路由
aws apigatewayv2 get-routes --api-id "$PROD_API_ID" --query 'Items[].RouteKey'

# 函式沒有 Function URL：應回報找不到設定（ResourceNotFoundException）
aws lambda get-function-url-config --function-name "$PROD_FUNCTION"

# 函式的資源政策：principal 只應該有 apigateway.amazonaws.com，不應該有 *
aws lambda get-policy --function-name "$PROD_FUNCTION" --query Policy --output text \
  | jq '.Statement[].Principal'
```

## 重新匯入正式資源

「匯入」是把已經存在的資源交給 stack 管理，不重建、不停機、API 網址與 bucket 內的資料都不變。適用情境：正式 stack 不見了（例如被誤刪，資源因 `Retain` 保留下來）、或要把資源重新接管。正式 stack 的第一次接管用的就是同一套做法（先匯入並對齊，再套用差異）。

原則：**先讓模板的正式那一側與 AWS 上的現況完全一致，再匯入，再套用差異**。CloudFormation 不會檢查模板與實際設定是否一致，所以一致性要靠自己確認。

1. **盤點現況**（以 `naver-prod-deployer` 唯讀）：HTTP API（路由、整合的 payload 版本與逾時與位址、CORS、stage、標籤）、Lambda（映像 digest、`ImageConfig`、記憶體、逾時、`EphemeralStorage`、`Architectures`、`LoggingConfig`、環境變數名稱、`EventInvokeConfig`、保留並行數、執行角色與資源政策）、執行角色與附加的所有政策、S3（生命週期、CORS、公開存取封鎖、加密、版本控制、bucket 政策）、日誌群組保留天數。**模板必須寫出所有與預設值不同的屬性**，否則漂移偵測看不到。
2. **準備匯入用的模板**：以 repo 上目前的模板為基礎，在 **repo 外**複製一份並做機械式修改：
   - 刪除 `Outputs` 區段（匯入那一次不能新增或修改 Outputs）；
   - 每個資源都要有 `DeletionPolicy`（任何值皆可，用 `Retain` 最安全）；
   - 把 API 整合與呼叫權限裡的 `Fn::ImportValue`（函式 ARN）換成以 `!Sub` 組成的 ARN，因為 stack 不在時 export 也不存在；
   - 不含 AWS 上已經不存在的資源（匯入只能接管現有的資源）：例如 AI 路由、整合與呼叫權限在 AWS 上不存在時，從匯入用模板拿掉，並同步拿掉 stage 的 `DependsOn` 對 AI 路由的依賴與 `RouteSettings`，留到第 6 步的更新由正式模板建立。
3. **準備 resources-to-import 檔**（放在 repo 外，含識別值）：一個 JSON 清單，每個要匯入的資源一筆：

   ```json
   [
     {
       "ResourceType": "AWS::S3::Bucket",
       "LogicalResourceId": "PhotoBucket",
       "ResourceIdentifier": {"BucketName": "<PhotoBucketName 參數值>"}
     }
   ]
   ```

   各資源類型需要的識別欄位名稱不同，可用 `aws cloudformation get-template-summary --template-body file://<匯入用模板>` 輸出的 `ResourceIdentifierSummaries` 查詢。
4. **建立並執行 `IMPORT` 變更集**：對 `prod-photo-resources` 先做，再對 `prod-api-gateway`。`PythonImageUri` 要填現有函式的映像 digest（`aws lambda get-function --function-name <函式名稱> --query Code.ResolvedImageUri`）。

   ```bash
   aws cloudformation create-change-set \
     --stack-name prod-photo-resources \
     --change-set-name import-<日期> \
     --change-set-type IMPORT \
     --template-body file://<匯入用模板> \
     --parameters file://<帶 PythonImageUri 的參數檔複本> \
     --resources-to-import file://<resources-to-import 檔> \
     --capabilities CAPABILITY_NAMED_IAM \
     --role-arn <正式執行角色 ARN>
   aws cloudformation describe-change-set --stack-name prod-photo-resources --change-set-name import-<日期>
   aws cloudformation execute-change-set --stack-name prod-photo-resources --change-set-name import-<日期>
   ```

   檢視變更集時，應該只有「匯入」，沒有建立、刪除或修改其他資源。匯入失敗不影響正式資源；以保留資源的方式刪除失敗的 stack 後重試。
5. **漂移偵測並對齊**：匯入後執行漂移偵測（見上一節）；有差異就修正模板的正式那一側並更新，直到沒有差異。整合不支援漂移偵測，以盤點結果逐項比對。
6. **套用最終模板**：以 repo 上正式的模板與參數檔，用 `aws cloudformation deploy`（`--role-arn` 指定正式執行角色，`PythonImageUri` 與匯入時相同）更新。這次的變更集**只應該包含預期的差異**：加入 `Outputs` 與 export、把刪除政策改回最終值、整合改以 `Fn::ImportValue` 取得函式 ARN（值不變，不會替換）等。出現預期以外的差異就不要執行，回到對齊步驟。
7. **開啟 termination protection**：

   ```bash
   aws cloudformation update-termination-protection --enable-termination-protection --stack-name prod-photo-resources
   aws cloudformation update-termination-protection --enable-termination-protection --stack-name prod-api-gateway
   ```

注意：

- **匯入期間暫停合併會 bump 後端版號的 PR**，避免 Backend CD 在 stack 處於匯入狀態時部署。
- 受管政策 `PythonPolicyName` 的版本數上限是 5。實測（2026-12-02）：CloudFormation 更新政策內容時會新增一個版本並設為預設，**保留上一個版本、刪除更早的版本**，所以由 CloudFormation 管理後，版本數維持在 2 個（匯入後第一次更新時 `naver-blog-downloader-async-policy` 從 v13 變成 v14、v13；`naver-test-boundary` 從 v1、v2 變成 v2、v3）。版本上限只會在 stack 之外另外建立版本時碰到，例如匯入前這份政策已有 5 個版本。匯入或重新匯入前先檢查版本數，已滿就先刪除非預設的舊版本（預設版本不動；`naver-prod-deployer` 沒有刪除版本的權限，由帳戶擁有者以 root 執行）：

  ```bash
  aws iam list-policy-versions --policy-arn <政策 ARN> --query 'Versions[].[VersionId,IsDefaultVersion]' --output table
  aws iam delete-policy-version --policy-arn <政策 ARN> --version-id <非預設的版本 ID>
  ```

- 不要使用 drift-aware change set（`REVERT_DRIFT`）：它會把模板沒寫到的實際值改回模板值，並移除 stack 外附加的政策，風險比上面「先對齊再套用」更高。
- 帳戶基礎 stack 用同一套做法接管 ECR repository：先匯入三個 repository，再以下一次更新加入角色、邊界與輸出。

## 刪除政策與清除保留資源

**核心設計：誤刪 stack 不應該連資料一起消失。**

| 資源性質 | 資源 | `DeletionPolicy` | `UpdateReplacePolicy` | 效果 |
| --- | --- | --- | --- | --- |
| 持有資料或對外識別 | S3 bucket、HTTP API 與 stage、Lambda 函式、IAM 角色與受管政策、日誌群組 | `RetainExceptOnCreate` | `Retain` | 已存在的資源在 stack 被刪除或被替換時都保留；只有「建立這個資源的那一次操作失敗並回滾」時才會被刪除，所以建立失敗不留殘骸，下一次可以重新建立 |
| 持有資料，以匯入接管 | 三個 ECR repository | `Retain` | `Retain` | 刪除 stack 或替換資源時映像都保留 |
| 可由模板重建的附屬資源 | 路由、整合、`AWS::Lambda::Permission`（`AWS::Lambda::Url` 若再出現也一樣） | 預設（刪除） | 預設 | 從模板刪掉的路由或權限，會真的從 AWS 移除；替換呼叫權限也不會留下舊授權 |

對匯入接管的正式資源，`RetainExceptOnCreate` 的效果等同 `Retain`。分類表由 `infra/contract` 的一致性測試檢查。

**防誤刪的另一半在來源阻擋**：

- 正式 stack（`prod-photo-resources`、`prod-api-gateway`）與帳戶基礎 stack 開啟 termination protection；
- 部署角色與執行角色都沒有 `cloudformation:DeleteStack`。

要真的刪除正式 stack，必須由有權限的人先關閉 termination protection（`aws cloudformation update-termination-protection --no-enable-termination-protection`），且資源因為 `Retain` 仍會留下。這是刻意的設計，不要為了方便而放寬。

### 刪除測試 stack

測試 stack 沒有 termination protection，可以用 `naver-test-deployer` 刪除，但要依反向順序（`api-gateway` → `ai-parser` → `photo-resources`），並**先記下之後要用的識別值**（刪除後就查不到了）：

```bash
export AWS_PROFILE=naver-test-deployer
export AWS_REGION=ap-northeast-1
AWS_ACCOUNT_ID="$(aws sts get-caller-identity --query Account --output text)"
TEST_EXEC_ROLE_ARN="arn:aws:iam::${AWS_ACCOUNT_ID}:role/naver-cfn-exec-test"

# 先記下 bucket 名稱與 API ID（只在自己的終端機，不要貼到公開處）
TEST_BUCKET="$(aws cloudformation describe-stacks --stack-name test-photo-resources \
  --query "Stacks[0].Outputs[?OutputKey=='PhotoBucketName'].OutputValue | [0]" --output text)"
TEST_API_ID="$(aws cloudformation describe-stacks --stack-name test-api-gateway \
  --query "Stacks[0].Outputs[?OutputKey=='ApiId'].OutputValue | [0]" --output text)"

for stack in test-api-gateway test-ai-parser test-photo-resources; do
  aws cloudformation delete-stack --stack-name "$stack" --role-arn "$TEST_EXEC_ROLE_ARN"
  aws cloudformation wait stack-delete-complete --stack-name "$stack"
done
```

### 清除保留下來的資源

因為上面的刪除政策，刪除 stack 之後這些測試資源**仍然存在**。測試資源的名稱由 stack 名稱衍生，所以**用同樣的 stack 名稱重建之前必須先清掉**，否則會因為名稱重複而失敗（bucket 與 API 的名稱不衝突，但仍建議一併清除，避免留下沒人管的資源與費用）：

| 資源 | 名稱 |
| --- | --- |
| Lambda 函式 | `test-photo-resources-python-photo-parser`、`test-ai-parser-go-photo-parser` |
| 執行角色 | `test-photo-resources-python-photo-parser-role`、`test-ai-parser-go-photo-parser-role`（Go 角色的政策是內嵌的，隨角色一起刪除） |
| 客戶受管政策 | `test-photo-resources-python-photo-policy`、`test-photo-resources-python-basic-execution-policy` |
| 日誌群組 | `/aws/lambda/test-photo-resources-python-photo-parser`、`/aws/lambda/test-ai-parser-go-photo-parser` |
| S3 bucket | 上面記下的 `$TEST_BUCKET`（名稱由 CloudFormation 產生） |
| HTTP API | 上面記下的 `$TEST_API_ID`（`test-api-gateway-http-api`） |

清除的指令（權限不足時，由帳戶擁有者以管理身分執行；先確認每一項都是測試資源，名稱沒有任何一項屬於正式環境）：

```bash
aws lambda delete-function --function-name test-photo-resources-python-photo-parser
aws lambda delete-function --function-name test-ai-parser-go-photo-parser

# 角色要先卸下受管政策才能刪除
for policy in test-photo-resources-python-photo-policy test-photo-resources-python-basic-execution-policy; do
  aws iam detach-role-policy --role-name test-photo-resources-python-photo-parser-role \
    --policy-arn "arn:aws:iam::${AWS_ACCOUNT_ID}:policy/${policy}"
  aws iam delete-policy --policy-arn "arn:aws:iam::${AWS_ACCOUNT_ID}:policy/${policy}"
done
aws iam delete-role --role-name test-photo-resources-python-photo-parser-role
aws iam delete-role-policy --role-name test-ai-parser-go-photo-parser-role --policy-name GoPhotoParserPolicy
aws iam delete-role --role-name test-ai-parser-go-photo-parser-role

aws logs delete-log-group --log-group-name /aws/lambda/test-photo-resources-python-photo-parser
aws logs delete-log-group --log-group-name /aws/lambda/test-ai-parser-go-photo-parser

# 先清空 bucket 再刪除
aws s3 rm "s3://${TEST_BUCKET}" --recursive
aws s3api delete-bucket --bucket "$TEST_BUCKET"

aws apigatewayv2 delete-api --api-id "$TEST_API_ID"
```

測試的 Anthropic secret（`test/` 底下）與 ECR 測試 repository 不屬於這些 stack，不會被刪除，也不需要清除。

### 建立失敗的 stack

新建立 stack 時失敗，因為 `RetainExceptOnCreate`，這一次建立的資源會一併回滾刪除，不需要手動清理；但 stack 會停在 `ROLLBACK_COMPLETE`，必須先刪除它才能用同樣名稱重建：

```bash
aws cloudformation delete-stack --stack-name <stack 名稱> --role-arn "$TEST_EXEC_ROLE_ARN"
aws cloudformation wait stack-delete-complete --stack-name <stack 名稱>
```

## 回復與緊急程序

### 標準回復

部署成功但功能壞掉時：**revert 有問題的 commit，bump 後端的 patch 版號，經 PR 合併，由 Backend CD 正常部署。** 不要重跑舊的 run：tag 已存在，它會失敗。

### 緊急回復

等不及走 PR 與 CI 時，在使用者同意後，以暫時啟用的 `naver-prod-deployer`，取前一個版本的模板與參數檔，用該版映像的 digest，經正式執行角色部署。ECR 保留最近 10 個映像，所以最近幾版的映像都還在。

```bash
export AWS_PROFILE=naver-prod-deployer
export AWS_REGION=ap-northeast-1
AWS_ACCOUNT_ID="$(aws sts get-caller-identity --query Account --output text)"
PROD_EXEC_ROLE_ARN="arn:aws:iam::${AWS_ACCOUNT_ID}:role/naver-cfn-exec-prod"
PROD_REPOSITORY="$(jq -r '.[] | select(.ParameterKey=="ProdEcrRepositoryName") | .ParameterValue' \
  infra/params/naver-account-bootstrap.json)"
ECR_REGISTRY="${AWS_ACCOUNT_ID}.dkr.ecr.${AWS_REGION}.amazonaws.com"

# 1. 找前一個發版 tag，取出該版的模板與參數檔（放在 repo 外）
git fetch --tags
git tag --list 'backend-v*' --sort=-version:refname | head
WORK_DIR="$(mktemp -d)"
git archive <前一個 backend-v tag> infra | tar -x -C "$WORK_DIR"

# 2. 找該版的映像：標籤是 <版號>-<commit 前 12 碼>
SHA12="$(git rev-parse --short=12 '<前一個 backend-v tag>^{commit}')"
DIGEST="$(aws ecr describe-images --repository-name "$PROD_REPOSITORY" \
  --image-ids "imageTag=<版號>-${SHA12}" --query 'imageDetails[0].imageDigest' --output text)"

# 3. 依序更新兩個正式 stack（和 Backend CD 相同的做法）
jq --arg image "${ECR_REGISTRY}/${PROD_REPOSITORY}@${DIGEST}" \
  '. + [{ParameterKey: "PythonImageUri", ParameterValue: $image}]' \
  "$WORK_DIR/infra/params/prod-photo-resources.json" > "$WORK_DIR/photo-resources.params.json"
aws cloudformation deploy --stack-name prod-photo-resources \
  --template-file "$WORK_DIR/infra/photo-resources.yaml" \
  --parameter-overrides "file://$WORK_DIR/photo-resources.params.json" \
  --capabilities CAPABILITY_NAMED_IAM --role-arn "$PROD_EXEC_ROLE_ARN" --no-fail-on-empty-changeset
aws cloudformation deploy --stack-name prod-api-gateway \
  --template-file "$WORK_DIR/infra/api-gateway.yaml" \
  --parameter-overrides "file://$WORK_DIR/infra/params/prod-api-gateway.json" \
  --capabilities CAPABILITY_NAMED_IAM --role-arn "$PROD_EXEC_ROLE_ARN" --no-fail-on-empty-changeset
rm -rf "$WORK_DIR"
```

之後：

1. 做漂移偵測與正式 API 的提交、狀態查詢確認功能恢復（見「驗證與漂移偵測」）。
2. **仍要用 revert 加 bump 版號讓 `main` 跟上**，否則下次 CD 會再把有問題的版本部署回去。
3. 立刻停用 `naver-prod-deployer` 的 access key。

限制：`backend-v1.6.1` 是第一個由 CloudFormation 部署的版本，更早的 tag 沒有模板。若需要退回更早的映像，用目前的模板搭配那一版的映像 digest（舊流程的映像標籤是純版號，例如 `1.6.0`；ECR 只保留最近 10 個映像，太舊的可能已被清除）。

### AI 費用的緊急關閉

正式環境目前沒有 AI 解析器，沒有這個問題；啟用正式 AI 解析器時，再補上緊急關閉的做法。測試環境的 AI 費用由 stage 節流限制。

## 發版檢查清單

模板或參數檔的變更無法在 CI 的測試環境預演，所以合併前先自己檢查：

**合併前：**

- [ ] 後端程式、共用模板（`infra/photo-resources.yaml`、`infra/api-gateway.yaml`）或其參數檔有變動，已 bump `apps/backend/pyproject.toml` 的 `project.version`（沒 bump，Backend CD 會在版號檢查失敗、不部署）。
- [ ] Backend CI（含模板檢查）、Backend Go CI、Infra CI 都通過。
- [ ] **共用模板或參數檔的變更，已經在測試環境預演過**：在本機以 `naver-test-deployer` 把這個分支的模板部署到測試環境（見「本機部署測試環境」，用 Deploy Test 不行，它固定使用 `main` 的模板）；或者合併後、bump 版號之前，先在 `main` 手動執行一次 Deploy Test，確認成功再 bump（這次合併的 Backend CD 會因版號未 bump 而失敗，屬於預期）。
- [ ] 變更 IAM 權限、API 路由或刪除政策時，PR 說明有寫預期的變更集內容。
- [ ] 改到 Python 的受管政策時，已確認正式政策的版本數少於 5；有人在 stack 之外替它建立過版本時，先請帳戶擁有者刪除非預設的舊版本（CloudFormation 更新時只保留上一個版本，正常情況下維持 2 個）。
- [ ] 沒有改動 export 名稱（已被匯入的 export 不能改名或移除）。
- [ ] 沒有把帳號 ID、含帳號 ID 的 ARN、測試 API 的 ID 或網址、secret 的 ARN 寫進任何檔案。
- [ ] 改帳戶模板的話，已確認大小仍低於 51,200 位元組，且知道要在合併後由本機部署。

**合併後：**

- [ ] Backend CD 的 `build`、`deploy`、`release` 三個 job 都成功，並建立了 `backend-v<version>` tag 與 Release。
- [ ] 正式 API 的提交、狀態查詢、打包與 `/api/whatsNew` 都正常。
- [ ] 兩個正式 stack 的漂移偵測沒有差異。
- [ ] 若 `prod-photo-resources` 成功而 `prod-api-gateway` 失敗，重跑同一個 run（見「CI／CD 與一致性檢查」）。
- [ ] 短時間內連續合併了多個 bump 版號的 PR 時，確認 `main` 目前宣告的版號那一個 Backend CD run 有成功部署；若它被取消，重跑它（見「CI／CD 與一致性檢查」）。

## 災難復原

災難復原**走本機身分與匯入**，不走 CD：

| 情境 | 做法 |
| --- | --- |
| 正式 stack 被刪除，資源因 `Retain` 都還在 | 以 `naver-prod-deployer` 經正式執行角色重新匯入（見「重新匯入正式資源」） |
| 帳戶基礎 stack 的角色損壞或被刪 | CD 本身依賴這些角色，只能在本機以 `naver-prod-deployer` 重新部署（見「部署帳戶基礎 stack」） |
| 正式 HTTP API 被刪除 | 正式執行角色以「既有的 API ID」限定範圍，新的 API 有新的 ID，執行角色管不到，**無法從零重建**。需要由帳戶擁有者以管理身分在 stack 外重建 API，更新 `infra/params/naver-account-bootstrap.json` 的 `ProdApiId` 並重新部署帳戶基礎 stack，再依「重新匯入正式資源」接管。**API ID 會改變，正式網址跟著改**，要更新 Web 的 `VITE_API_BASE_URL` 並重新部署 Pages。若需要重建正式 API 變成常態，改以標籤限定正式 API（與測試一致） |
| `naver-prod-deployer` 的金鑰遺失 | 由帳戶擁有者以 root 重新建立金鑰，並重新設定本機 profile |

## 共用的 GitHub OIDC provider

GitHub Actions 用 OIDC 登入 AWS，需要帳戶裡有一個 OIDC provider（網址 `token.actions.githubusercontent.com`，audience `sts.amazonaws.com`）。**同一個帳戶、同一個網址只能有一個 provider**，而帳戶內既有的那個屬於另一個專案的 stack `xmd-github-cd`，所以：

- 本專案**不管理** provider：`naver-account-bootstrap` 不含 `AWS::IAM::OIDCProvider` 資源，部署角色只以 `arn:aws:iam::<AccountId>:oidc-provider/token.actions.githubusercontent.com`（`${AWS::AccountId}` 組成）參照它。
- 共用不會讓兩個專案取得對方的權限：每個專案的角色各自以 `sub` 限定自己的 repo。
- `xmd-github-cd` 對 provider 設了 `DeletionPolicy` 與 `UpdateReplacePolicy` 都是 `Retain`，刪除那個 stack 時 provider 仍然保留。

**症狀**：Backend CD 或 Deploy Test 的 `deploy` job 在「Configure AWS credentials」步驟失敗，訊息指出找不到 OpenID Connect provider 或無法 assume role。

**確認與重建**：

```bash
# 確認 provider 還在
aws iam list-open-id-connect-providers
```

若 provider 被移除：

1. 在中立的 stack 或由帳戶擁有者重新建立同網址的 provider（不要放進 `naver-account-bootstrap`：它會與另一個專案互相牽制）。provider 的 ARN 由網址組成，重建後 ARN 不變：

   ```bash
   aws iam create-open-id-connect-provider \
     --url https://token.actions.githubusercontent.com \
     --client-id-list sts.amazonaws.com
   ```

2. 以 `naver-prod-deployer` 重新部署帳戶基礎 stack（見「部署帳戶基礎 stack」），確認兩個部署角色的信任政策仍指向它。
3. 重新執行失敗的 CD 或 Deploy Test，確認可以登入。

## 不可變 sub 前綴與 repo 轉移

GitHub 發給 workflow 的 OIDC 憑證裡，有一個 `sub` 欄位標示「這是哪個 repo 的哪個 environment」。預設格式只含名稱，repo 改名、或有人建立同名 repo 時，可能被冒用。所以本 repo 啟用了不可變格式（`use_immutable_subject`），`sub` 會帶上 owner 與 repo 的**數字 ID**：

```text
repo:<owner>@<ownerId>/<repo>@<repoId>:environment:<production 或 test>
```

部署角色用 `StringEquals` 完全比對這個值；前綴部分是帳戶 stack 的參數 `GitHubSubjectPrefix`，寫在 `infra/params/naver-account-bootstrap.json`（owner 與 repo 的數字 ID 是公開值）。

**repo 轉移到其他 owner、或更名時，前綴會改變，必須更新，否則所有 CD 都會因為無法登入而失敗**：

1. 取得新的前綴（owner 登入名稱、owner ID、repo 名稱、repo ID）：

   ```bash
   gh api repos/<新 owner>/<repo> --jq '"repo:\(.owner.login)@\(.owner.id)/\(.name)@\(.id)"'
   ```

2. 更新 `infra/params/naver-account-bootstrap.json` 的 `GitHubSubjectPrefix`，經 PR 審查合併。
3. 以 `naver-prod-deployer` 在本機重新部署 `naver-account-bootstrap`（見「部署帳戶基礎 stack」；這一步完成之前 CD 無法登入）。
4. 轉移後重新確認 GitHub 設定（見「帳戶基礎 stack 與部署身分」的 `gh` 指令）：兩個 environment 的部署分支規則、secret `AWS_ACCOUNT_ID`、變數 `AWS_REGION`，以及 `use_immutable_subject` 仍為 `true`。

## 其他設計決策

### 不設定保留並行數

Go 函式與 Python 函式都沒有設定 Lambda 的「保留並行數」（`ReservedConcurrentExecutions`）：

- 帳戶的 Lambda 並行上限只有 10，由帳戶內所有函式共用；Lambda 一律保留 100 個未保留並行數，所以上限 10 的帳戶無法替任何函式設定保留並行數。
- 測試環境的 AI 費用改由測試 stage 的節流（每秒 2 個請求、突發 5 個）限制。
- 代價：10 個並行數是共用的，測試的 Go 函式大量執行時，可能讓正式的 Python 函式或其他專案的函式被節流。
- 日後在 Service Quotas 把帳戶的並行上限調高之後，可以用模板加回保留並行數。

### Python 自呼叫權限涵蓋帶版本的函式 ARN

Python 函式會以非同步方式呼叫自己來跑背景工作。兩個環境的 Python 執行角色（與 Go 的角色）都允許對 `function:<名稱>` 與 `function:<名稱>:*` 呼叫，這樣日後改用 alias 或版本 ARN 時，自呼叫才不會被拒絕。這是這次基礎設施變更中，唯一主動擴大的正式權限。

### 已移除正式環境未使用的公開入口

正式環境原本有兩個由 Lambda 主控台建立觸發器時留下的入口，在接管後已經透過 stack 移除（最終模板不含它們）：

- 正式函式的 **Function URL**（無認證）與兩條允許任何人呼叫它的資源政策：任何人都能繞過 API Gateway 與它的設定，直接呼叫函式。
- 正式 API 的 **`ANY /naver-blog-image-downloader` 路由**與它的整合、呼叫權限：Python 沒有這個路徑，請求只會得到 404。

公開的網頁只呼叫正式 HTTP API，repo 歷史中也沒有使用過 Function URL。`infra/contract/shared` 的測試確認：以正式參數檔求值時，模板不含 `AWS::Lambda::Url`、principal 為 `*` 的 `AWS::Lambda::Permission` 與以 `ANY ` 開頭的路由。確認指令見「驗證與漂移偵測」。

## 已移除的舊流程

下列手動流程已全部移除。保留任何會與模板互相覆寫的手動路徑，等於讓正式設定又脫離版控，下一次 CloudFormation 部署就會蓋掉手動改的內容，或造成漂移：

- `apps/backend/scripts/deploy-image.sh`、`apps/backend/scripts/update-function.sh`、`apps/backend/scripts/setup-aws-resources.sh` 與 `apps/backend/Makefile` 的部署目標（`make deploy` 等）：以本機金鑰建映像、推 ECR、覆寫 Lambda 設定、建立 S3 與 IAM。正式部署改由 Backend CD 經 CloudFormation 完成，函式設定與權限以模板為唯一來源。
- 測試環境專用的舊模板（`infra/test-photo-resources.yaml`、`infra/test-api-gateway.yaml`）：測試與正式現在共用 `photo-resources.yaml` 與 `api-gateway.yaml`，由 Deploy Test workflow 部署；stack 名稱 `test-photo-resources` 與 `test-api-gateway` 沿用。
- Backend CD 原本的長期金鑰、`aws lambda update-function-code`、`update-function-configuration` 與「Update IAM policy」步驟，以及對應的 repository secrets（`AWS_ACCESS_KEY_ID`、`AWS_SECRET_ACCESS_KEY`、`AWS_LAMBDA_FUNCTION_NAME`、`S3_BUCKET_NAME`、`AWS_ECR_REPOSITORY_URI`、`AWS_REGION`）：CD 不再讀取它們，這些 secrets 已於 2026-12-03 刪除。舊 CD 用的其實是 root 的 access key（帳戶內沒有另外的 CI 專用金鑰），因為它曾存放在 GitHub secret，視為已外洩並輪替：本機改用新的 root 金鑰。刪除前做了三項唯讀排查（2026-12-03）：以舊金鑰為條件查詢所有 17 個已啟用區域、完整 90 天的 CloudTrail 事件，只有 `ap-northeast-1` 與 `us-east-1` 共 102 筆，用戶端只有本機 AWS CLI 與 GitHub Actions，建立或修改資源的事件都對應到已知的工作；IAM 沒有不明的 user、access key、role 或 provider；9 月起的費用只有 `ap-northeast-1` 的 ECR、Secrets Manager 與 S3。沒有發現濫用的跡象後，舊金鑰與輪替前的 credentials 備份檔已於 2026-12-03 刪除。這只能排除 CloudTrail 管理事件與帳單看得到的活動，資料事件（例如 S3 物件讀取）不在 CloudTrail 事件歷史中。

`apps/backend/scripts/manage_whats_new.py` 保留，用於管理 `whatsnew/` 的內容，改用暫時啟用的 `naver-prod-deployer`，細節見 [`apps/backend/README.md`](../apps/backend/README.md)。
