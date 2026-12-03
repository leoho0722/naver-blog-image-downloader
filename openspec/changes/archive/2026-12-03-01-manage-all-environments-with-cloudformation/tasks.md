## 1. 開分支、本機身分與正式現況

交辦時使用單一任務。主對話提供該項的完整需求、參考檔與可修改的 repo 相對路徑；共同參考為根目錄 `CLAUDE.md`、本變更的設計與規格。實作者依清單修改原始碼、模板、參數檔、workflow 或測試檔，並回報修改摘要、實際自檢與阻礙；各任務中的「Luna」指當次交辦的實作者：2026-12-02 起改由 Claude 實作 subagent 擔任，依難易度選 `haiku-max-implementer` 或 `sonnet-xhigh-implementer`。`infra/contract` 完成後分三條線並行：模板線 2.2→2.3→2.4、帳戶線 2.5→5.1、workflow 線 5.2→（5.3、5.6）→5.4；AWS 操作 3.1→4.1→4.2→4.3→6.1→6.2 依序進行。並行的任務改動不同檔案：同一子套件內各任務使用自己的測試檔（例如 `workflows/backend_cd_test.go`、`workflows/web_cd_test.go`），共用的輔助函式放在根套件 `contract`。主對話執行建置、測試、`cfn-lint`、`actionlint`、AWS 與 GitHub 操作、部署及 Spectra 狀態更新；凡會修改 AWS 資源、GitHub 設定或刪除資料的步驟，執行前先向使用者說明並取得同意。repo 為公開，任何紀錄（含本檔的驗收紀錄與 `prod-inventory.md`）都不得寫入帳號 ID、含帳號 ID 的 ARN、URI 或測試 API 網址。workflow 的寫法遵循 repo 現行慣例：workflow 層級權限最小、需要時在 job 層級提高，執行第三方安裝或建置的 job 不帶寫入或 OIDC 權限，checkout 設 `persist-credentials: false`。一致性檢查寫成解析後的結構斷言，不比對原始文字排版。

- [x] 1.1 主對話依「合併時序」確認前置並開分支。先 `git fetch --tags`，確認 `backend-v1.6.0` 與 `web-v1.7.0` 的 tag 與 Release 存在；以 `git checkout -b features/manage-all-environments-with-cloudformation` 從最新的 `main` 開分支，先把工作區中 `harden-deploy-pages-permissions` 的封存 commit 為第一個 commit，再把本變更的文件 commit 進分支。完成後：`git tag` 含兩個 tag；分支的第一個 commit 只含該封存；`spectra list` 在新分支上列出本變更。
- [x] 1.2 [after: 1.1] 主對話落實「本機操作身分 naver-prod-deployer」並盤點現況，作為「正式資源以匯入方式接管」的對齊依據。執行前向使用者說明將以 root 建立的 IAM user、`NaverProdDeployerPolicy` 的允許範圍（`prod-*` 與 `naver-account-bootstrap` stack、termination protection、`whatsnew/` 讀寫、對正式執行角色的 `iam:PassRole`）、它屬帳戶管理等級的權限與建議的 MFA，以及本機 profile，取得同意後建立。以該 profile 讀取：HTTP API 的 ID、路由、整合（payload 版本、逾時、URI）、CORS、stage 與標籤；Lambda 的映像 digest、`ImageConfig`、記憶體、逾時、`EphemeralStorage`、`Architectures`、`LoggingConfig`、環境變數名稱、`EventInvokeConfig`、保留並行數、執行角色與資源政策；執行角色附加的所有受管與內嵌政策；S3 的生命週期、CORS、公開存取封鎖、加密、版本控制與 bucket 政策；日誌群組保留天數；正式與兩個測試 ECR repository 的 repository policy、標籤可變性、掃描與生命週期政策；帳戶的未保留並行數；帳戶是否已有 GitHub OIDC provider。含識別值的原始輸出存放在 repo 外；不含識別值的屬性摘要，以及「正式與測試的結構差異清單」寫入本變更目錄的 `prod-inventory.md`（識別值以模板參數名稱代替）。完成後：`aws sts get-caller-identity --profile naver-prod-deployer` 回傳該 user；建立名稱不屬於 `prod-*` 或 `naver-account-bootstrap` 的 stack 被拒；摘要逐項列出 2.2～2.5 要對齊的屬性（含所有非預設值）；`grep -E '[0-9]{12}|arn:aws:[^ ]*:[0-9]{12}'` 對 `prod-inventory.md` 沒有結果。

## 2. 一致性檢查模組與模板

- [x] 2.1 [after: 1.2] 落實「一致性檢查的位置與 CI 分工」的 `infra/contract` 模組。Luna 可新增 `infra/contract/` 下的 `go.mod`、`go.sum` 與 Go 原始碼及測試。完成後：模組以 `gopkg.in/yaml.v3` 的 Node API 載入 CloudFormation 模板並保留 `!Ref`、`!If`、`!Sub`、`!GetAtt`、`!ImportValue`、`!Equals`、`!And`、`!Condition` 等簡寫標籤，提供依參數值求值 `Conditions` 與取出資源屬性的輔助函式，以及載入 workflow YAML 與參數檔的輔助函式；測試依模板分子套件（`shared`、`aiparser`、`account`、`workflows`）的骨架就位。第一個測試先以一份含各種簡寫標籤的固定樣本確認標籤保留與條件求值（先寫會失敗的測試）；不可行時依 Risks 改用替代做法並以 `/spectra-ingest` 寫回 design。主對話在 `infra/contract` 執行 `go test -race ./...`。
- [x] 2.2 [after: 2.1] 落實「共用模板與 AI 解析器模板」的運算與儲存部分、「參數與設定值的來源」、「stack 之間的介面」的 photo-resources 部分、「條件以功能命名」、「資源的刪除政策與防誤刪」與「Python 自呼叫權限涵蓋帶版本的函式 ARN」，涵蓋 Environments are defined by shared templates 的 photo-resources 部分與 Python self-invocation accepts qualified function ARNs。Luna 可新增 `infra/photo-resources.yaml`、`infra/params/test-photo-resources.json`、`infra/params/prod-photo-resources.json` 與 `infra/contract/shared` 的測試。完成後：模板以 `Environment` 建立 Python Lambda、執行角色、兩個受管政策（`PythonPolicyName` 與 `PythonBasicExecutionPolicyName`）、S3 與日誌群組；正式那一側逐項等於 `prod-inventory.md`，寫出所有非預設屬性（含 `/service-role/` 角色路徑、`DEBUG_MODE`、空描述、日誌保留 7 天、bucket 版本控制、`TransitionDefaultMinimumObjectSize`、`BlockedEncryptionTypes`、區域層級的 `logs:CreateLogGroup`、`whatsnew/` 權限與 `s3:HeadObject`，後者以受管政策資源層級的 `Metadata` 忽略 `cfn-lint` 的動作名稱警告）；記憶體、逾時、圖片主機清單、生命週期規則、描述、日誌保留、版本控制與 `DEBUG_MODE` 寫在模板或以 `Environment` 為鍵的 `Mappings`；模板不含 Function URL（只出現在 4.1、4.2 的過渡 commit），刪除政策分類表把 `AWS::Lambda::Url` 列為預設刪除行為；正式名稱寫在正式參數檔、測試名稱由 stack 名稱產生；`AiParserEnabled` 條件下 Python 設定 `AI_IMAGE_HOSTS`（測試參數檔 `EnableAiParser` 為 `true`、正式為 `false`）；`UsePermissionsBoundary` 條件下角色設定 `PermissionsBoundary`（ARN 以 `${AWS::Partition}`、`${AWS::AccountId}` 組成）；輸出並 export `<環境>-PhotoBucketName` 與 `<環境>-PythonFunctionArn`；資源依分類表設定刪除政策；兩個環境的自呼叫權限都涵蓋 `function:<name>:*`；資源只引用以功能命名的條件。`infra/contract/shared` 檢查：不含 Go 資源、刪除政策分類、自呼叫權限、權限邊界條件、export 名稱、兩個受管政策的動作清單等於盤點結果、參數檔不含帳號 ID。測試涵蓋規格情境「Keep production data when a stack is deleted」「Clean up after a failed creation」的模板部分與「Self-invoke through a qualified ARN」。主對話執行 `cfn-lint` 與 `infra/contract` 的 `go test -race ./...`。匯入用的版本在 4.1 由這份模板產生。
- [x] 2.3 [after: 2.2] 落實「共用模板與 AI 解析器模板」的 API Gateway 部分與「stack 之間的介面」的 api-gateway 部分。Luna 可新增 `infra/api-gateway.yaml`、`infra/params/test-api-gateway.json`、`infra/params/prod-api-gateway.json`，可修改 `infra/contract/shared` 的測試。完成後：模板擁有 API 的全部路由；stage 名稱、`HasWhatsNewRoute`、`ThrottleWholeStage` 等條件由 `Environment` 推得；兩個環境都寫 `CorsConfiguration`，正式的來源 `*`、方法 `POST` 與 `OPTIONS`、標頭 `content-type` 寫在 `Mappings`，測試來源取自受保護參數 `WebOrigin`；Python 路由與整合屬性的正式那一側等於 `prod-inventory.md`（`POST /api/photos` 與 `POST /api/whatsNew` 各有獨立整合：`AWS_PROXY`、`POST`、`2.0`、30000 毫秒、URI 為函式 ARN；呼叫權限的 `SourceArn` 為 `<API>/*/*/<路徑>` 且不帶 `SourceAccount`；API 與 stage 的描述與 `DetailedMetricsEnabled` 依環境）；模板不含 `ANY /naver-blog-image-downloader` 路由（只出現在 4.1、4.2 的過渡 commit）；`/api/photos/agent` 路由、整合與呼叫權限只在 `AiParserEnabled` 時建立，整合以 `Fn::ImportValue` 取得 `<環境>-GoFunctionArn`；Python 整合以 `Fn::ImportValue` 取得 `<環境>-PythonFunctionArn`；測試 stage 整個節流每秒 2 個請求、突發 5 個（寫在模板）；API 與 stage 帶 `Environment` 標籤；測試 Web 來源為受保護參數；Outputs 含 API ID 與 stage 名稱且不 export；路由、整合與權限使用預設刪除行為，其餘依分類表。`infra/contract/shared` 檢查：AI 路由資源都帶 `AiParserEnabled` 條件、呼叫權限的 stage 與路徑與路由一致、每個路由、整合與 stage 的 `ApiId` 都以 `!Ref` 指向同一份模板的 `AWS::ApiGatewayV2::Api`、Outputs 不 export API ID、刪除政策分類。測試涵蓋規格情境「Keep Go resources out of the shared templates」與「Remove a route with its template definition」的模板部分，以及「Attach API resources only to the template's own API」。主對話執行 `cfn-lint` 與 `infra/contract` 的 `go test -race ./...`。
- [x] 2.4 [after: 2.3] 落實「共用模板與 AI 解析器模板」的 AI 解析器部分，涵蓋 Test extraction infrastructure can be provisioned independently。Luna 可新增 `infra/ai-parser.yaml`、`infra/params/test-ai-parser.json` 與 `infra/contract/aiparser` 的測試，可修改 `apps/backend-go/infra_contract_test.go`。完成後：模板接受 `test` 與 `prod`，資源名稱由 stack 名稱產生；以 `Fn::ImportValue` 取得 `<環境>-PhotoBucketName`，以參數接收 `GoImageUri` 與受保護的 secret ARN，模型與圖片主機清單寫在模板，不設保留並行數（見 design「不設定保留並行數」）；建立 Go Lambda、角色（`UsePermissionsBoundary` 時帶權限邊界）、日誌群組，輸出並 export `<環境>-GoFunctionArn`；新建資源依分類表使用 `RetainExceptOnCreate`；本變更只有測試參數檔。`apps/backend-go/infra_contract_test.go` 改讀新模板，只保留 Go 常數與模板字面值的一致性：API 模板的 AI 路由路徑等於 `agentPhotoPath`、模型名稱符合 Go 的規則、Go 函式的環境變數只有 `ANTHROPIC_SECRET_ARN` 而沒有 `ANTHROPIC_API_KEY`、兩份模板的圖片主機清單等於 Go 的核准清單；其餘模板檢查移到 `infra/contract/aiparser`（Go 角色只對單一 secret 授權、刪除政策分類、export 名稱）。測試涵蓋規格情境「Deploy the test environment from the templates」與「Change a fixed value through the template」的模板部分、「Provision test workers and storage from source control」「Keep the API key out of the function configuration」。主對話執行 `cfn-lint`、`apps/backend-go` 與 `infra/contract` 的 `go test -race ./...`。
- [x] 2.5 [after: 2.1] 落實「帳戶層級基礎 stack」與「識別值的保護目標」，涵蓋 Deployments use short-lived role credentials 的模板部分。API Gateway 的權限範圍採 design「帳戶層級基礎 stack」已查證的做法（HTTP API 與 stage 依標籤限定，路由與整合等子資源拒絕正式 API ID）。Luna 可新增 `infra/account-bootstrap.yaml`、`infra/params/naver-account-bootstrap.json` 與 `infra/contract/account` 的測試。完成後：模板不含 OIDC provider，部署角色以 `${AWS::Partition}`、`${AWS::AccountId}` 組成的 ARN 參照帳戶內既有的 provider；模板管理 `naver-deploy-<環境>` 部署角色、`naver-cfn-exec-<環境>` 執行角色、權限邊界政策 `naver-test-boundary` 與三個 ECR repository（名稱寫在參數檔，repository policy、標籤可變性、掃描與加密等於盤點結果，生命週期保留最近 10 個發版映像）；部署角色要求 audience `sts.amazonaws.com`，`sub` 以參數 `GitHubSubjectPrefix`（參數檔寫入不可變前綴 `repo:leoho0722@73574800/naver-blog-image-downloader@1207857578`）組成，分別只接受 `<前綴>:environment:production` 與 `<前綴>:environment:test`；所有角色的範圍都不涵蓋帳戶內其他專案的資源；權限限定自己環境前綴的 stack、repository 與執行角色，沒有 `cloudformation:DeleteStack`；執行角色具備 CloudFormation 需要的讀取權限與拉取自己環境映像的 ECR 權限，沒有 `cloudformation:DeleteStack`；正式執行角色只能管理以參數傳入的正式資源與正式 API ID 底下的資源；測試執行角色只能管理 `test-` 開頭的函式、角色、政策與 bucket、`/aws/lambda/test-*` 日誌群組、`test/*` secret、帶 `Environment=test` 標籤的 HTTP API 與 stage（建立時以 `aws:RequestTag/Environment`、修改刪除時以 `aws:ResourceTag/Environment` 比對），以及正式 API ID 以外 `/apis/*` 底下的路由、整合與 deployment，建立角色必須附權限邊界，並拒絕 `iam:DeleteRolePermissionsBoundary` 與改成其他邊界的 `iam:PutRolePermissionsBoundary`；權限邊界只允許上述測試資源；兩個執行角色都明確拒絕修改部署角色、執行角色與權限邊界，測試執行角色另拒絕正式資源與正式 API ID；刪除政策依分類表。`infra/contract/account` 檢查上述信任條件（含模板沒有 `AWS::IAM::OIDCProvider` 資源、provider ARN 由 `AWS::AccountId` 組成、只接受不可變格式的 `sub`）、權限範圍與刪除政策，並掃描 `infra/*.yaml` 與 `infra/params/*.json` 當下的所有檔案不含 12 位數帳號 ID 與含帳號 ID 的 ARN（2.5 可能早於 2.2～2.4 完成，因此以檔案清單掃描，不寫死四份模板）。測試涵蓋規格情境「Keep the test execution role away from production」「Keep account identifiers out of the templates」「Keep account resources when the account stack is deleted」「Trust this repository by its immutable IDs」與其範例「Subjects accepted by the deployment roles」，以及「Block deletion of a production stack」的角色權限部分。主對話執行 `cfn-lint` 與 `infra/contract` 的 `go test -race ./...`。

## 3. 測試環境遷移

- [x] 3.1 [after: 2.4, 5.1] 主對話以新模板重建測試環境。執行前向使用者說明將清空的測試 bucket、刪除的 `test-photo-resources` 與 `test-api-gateway` 舊 stack 及要手動清除的保留資源，取得同意後執行；再以 `naver-test-deployer`、`--role-arn` 指定測試執行角色，以測試參數檔依序部署 `test-photo-resources`、`test-ai-parser` 與 `test-api-gateway`，受保護值（Anthropic secret ARN、測試 Web 來源）只在這次由本機給定（必要時先擴充 `NaverTestDeployerPolicy`，含對測試執行角色的 `iam:PassRole`）；之後以只傳參數檔與映像參數的 `aws cloudformation deploy` 再更新一次，確認受保護值沿用前值。完成後：三個 stack 由測試執行角色建立；測試 preview 以新 API 設定重建，AI 與 Python 模式各跑 1.3 的桌面版文章得到 23 張，AI 任務的打包下載成功；在節流下單人測試沒有被拒（若被拒，調整模板中的節流值並記錄實際值）；Go 函式的環境變數不含金鑰；受保護值在第二次更新後不變；結果寫回驗收紀錄。
  - spectra-exclude: backend-ai-photo-parser / Rotate the API key without redeploying | 需要新的 Lambda 執行環境讀取 Secrets Manager 才能觀察；本變更只改模板、不改讀取方式，以 add-go-agent-photo-parser 5.12 的輪替驗收為證據

## 4. 正式資源接管

- [x] 4.1 [after: 3.1] 主對話依「正式資源以匯入方式接管」完成匯入與對齊，涵蓋 Production resources are adopted without replacement 的匯入部分。從此任務開始到 6.1 合併前，依「合併時序」凍結所有會 bump 後端版號的合併。在分支上建立匯入用的 commit（Luna 可修改 2.2、2.3 的模板與正式參數檔）：正式那一側等於現況（含 Function URL 與其兩條公開權限、`ANY /naver-blog-image-downloader` 路由與其整合和權限，API 與 stage 不帶標籤）、沒有 Outputs 區段、`EnableAiParser` 為 `false`、自呼叫權限不含 `:*`、每個資源 `DeletionPolicy: Retain`、Python 整合的函式 ARN 以 `!Sub` 組成；這個過渡 commit 上 `infra/contract` 的刪除政策、export 與自呼叫斷言預期失敗。以 `naver-prod-deployer` 在 repo 外準備 resources-to-import 檔，以 `--role-arn` 指定正式執行角色、`PythonImageUri` 為現有函式的映像 digest，對 `prod-photo-resources` 與 `prod-api-gateway` 建立 `IMPORT` change set，向使用者說明要匯入的資源後執行；匯入後執行漂移偵測，有差異就修正模板正式那一側並更新，直到沒有差異；整合以 `prod-inventory.md` 逐項比對。完成後：兩個 stack 由正式執行角色建立，漂移偵測結果為 `IN_SYNC`，正式 API 的提交與狀態查詢在匯入前後都成功；不含識別值的過程寫回驗收紀錄。
  - spectra-exclude: infrastructure-environments / Detect no drift after adoption | 需要實際匯入正式資源才能執行漂移偵測；以 4.1 的漂移偵測紀錄為證據
- [x] 4.2 [after: 4.1] 主對話建立匯入後的 commit 並套用預期差異：加入自呼叫權限的 `:*`、兩個 stack 的 Outputs 與 export、API 與 stage 的 `Environment` 標籤、依「資源的刪除政策與防誤刪」調整刪除政策（Function URL、其兩條權限與 `ANY` 路由的整合和權限改為預設刪除行為）、Python 整合改以 `Fn::ImportValue` 取得函式 ARN。`naver-blog-downloader-async-policy` 已有 5 個版本，執行前向使用者說明並取得同意後以 root 刪除它的非預設舊版本（預設版本不動）。以與 4.1 相同的 `PythonImageUri`、正式參數檔與正式執行角色產生兩個 stack 的更新 change set，向使用者逐項說明（預期只有上述差異，整合不被替換），取得同意後執行，再對兩個 stack 開啟 termination protection。完成後：經由既有的正式 API 網址提交文章、查詢狀態、打包照片與呼叫 `/api/whatsNew` 都成功，函式名稱與 bucket 未變；更新後該政策的版本數寫入驗收紀錄（確認 CloudFormation 是否清除舊版本）；兩個 stack 的 `EnableTerminationProtection` 為 true，以部署角色身分嘗試刪除被拒；`infra/contract` 的 `go test -race ./...` 在這個 commit 通過；結果寫回驗收紀錄。
  - spectra-exclude: infrastructure-environments / Keep the production API after adoption | 需要實際匯入並更新正式環境才能觀察；以 4.2 的驗收紀錄為證據
  - spectra-exclude: infrastructure-environments / Block deletion of a production stack | termination protection 是 stack 的設定而非模板內容；角色沒有 `DeleteStack` 由 2.5 的一致性檢查涵蓋，實際阻擋以 4.2 的驗收紀錄為證據
- [x] 4.3 [after: 4.2] 主對話依「移除正式環境未使用的公開入口」移除 Function URL 與 `ANY` 路由，涵蓋 Production resources are adopted without replacement 的移除部分。先以 `naver-prod-deployer` 讀取 CloudWatch 近 30 天 Function URL 的 `UrlRequestCount` 與 `ANY /naver-blog-image-downloader` 路由的請求數；有成功請求時先回報使用者再決定是否繼續。在分支上建立移除公開入口的 commit（Luna 可修改 `infra/photo-resources.yaml`、`infra/api-gateway.yaml` 與 `infra/contract/shared` 的測試）：刪除 Function URL、其兩條權限、`ANY` 路由與其整合和權限，並在 `infra/contract/shared` 加入檢查：以正式參數檔求值時，模板不含 `AWS::Lambda::Url`、principal 為 `*` 的 `AWS::Lambda::Permission` 與 `ANY ` 開頭的路由。以與 4.2 相同的 `PythonImageUri`、正式參數檔與正式執行角色產生兩個 stack 的 change set，向使用者說明（預期只有上述資源的刪除），取得同意後執行。完成後：`aws lambda get-function-url-config` 回報找不到設定；`aws lambda get-policy` 不含 principal `*`；`aws apigatewayv2 get-routes` 只剩 `POST /api/photos` 與 `POST /api/whatsNew`；經由正式 API 網址提交文章與查詢狀態成功；兩個 stack 的漂移偵測為 `IN_SYNC`；`cfn-lint` 與 `infra/contract` 的 `go test -race ./...` 通過；不含識別值的結果寫回驗收紀錄。測試涵蓋規格情境「Define no public function URL in the templates」。
  - spectra-exclude: infrastructure-environments / Remove unused public entry points after adoption | 需要實際移除正式資源才能觀察；以 4.3 的驗收紀錄為證據

## 5. 部署流程

- [x] 5.1 [after: 2.5] 主對話收窄本機身分、部署帳戶基礎 stack 並設定 GitHub。開始前向使用者說明 `NaverProdDeployerPolicy` 的收窄內容（移除 OIDC provider 的管理權限、ECR 設定的寫入限定本專案三個 repository、`whatsnew/` 限定 `naver-blog-download-jobs`、加入 03 刪除舊版本所需的 `s3:ListBucketVersions`（限定 `whatsnew/` 前綴）與 `s3:DeleteObjectVersion`（`whatsnew/*`）、加入 4.3 需要的 CloudWatch 指標讀取），取得同意後以 root 建立新版本並設為預設。再以 `naver-prod-deployer` 依「正式資源以匯入方式接管」的 commit 順序，先以匯入用的版本接管三個既有 ECR repository，再以下一個 commit 加入部署角色、執行角色、權限邊界與輸出，並開啟 termination protection；向使用者說明後，以 `gh` 建立 `production` 與 `test` environment，兩者的部署分支都限定 `main`，啟用本 repo 的 OIDC `use_immutable_subject`，設定變數 `AWS_REGION`；environment secret `AWS_ACCOUNT_ID` 由使用者自行以 `gh secret set --env` 設定；測試 API ID、測試 bucket、測試 Web 來源與 Anthropic secret ARN 不放進 GitHub。完成後：政策模擬顯示 `naver-prod-deployer` 不能修改 OIDC provider 與其他專案的 ECR repository；stack 輸出部署角色 ARN、執行角色 ARN 與三個 repository URI；IAM 讀得到兩個部署角色以不可變 `sub` 限定 environment 的信任條件；`gh api repos/leoho0722/naver-blog-image-downloader/actions/oidc/customization/sub` 顯示 `use_immutable_subject` 為 true；`gh api` 讀到兩個 environment 的部署分支規則與齊全的 secret、變數名稱；stack 的 termination protection 為開啟。
- [x] 5.2 [after: 2.3] 落實「CD 只部署 main 上由 push 觸發的 commit」的 Backend CD 部分與「Backend CD 改用 CloudFormation 部署」，涵蓋 Backend CD deploys production through CloudFormation 與 Release workflows run only for commits pushed to main。Luna 可修改 `.github/workflows/backend-cd.yml`、`.github/workflows/backend-ci.yml`、`apps/backend/pyproject.toml`，可新增 `infra/contract/workflows` 的測試。完成後：`backend-cd.yml` 的 workflow 層級權限為 `{}`，`concurrency` 在 workflow 層級（不取消進行中的 run；`queue: max` 經 `actionlint` 與 GitHub 文件確認支援才加入），`build`、`deploy`、`release` 三個 job 都帶 `workflow_run.event == 'push'`、`head_repository.full_name == github.repository`、`head_branch == 'main'` 與 CI 成功的條件；checkout `head_sha`（`persist-credentials: false`）後以 `git merge-base --is-ancestor` 確認位於 `origin/main`；`build` 只有 `contents: read`，tag 已存在時失敗，建映像後 `docker save` 上傳 artifact（`retention-days: 1`）；`deploy` 以 `environment: production`、`id-token: write`、`contents: read`、`mask-aws-account-id: true`，以 `AWS_ACCOUNT_ID` 組成角色 ARN 與 repository URI，`docker load` 後以 `<version>-<commit 前 12 碼>` 標籤推送（同標籤已存在才沿用 digest），以 digest、參數檔、`CAPABILITY_NAMED_IAM`、正式執行角色依序更新 `prod-photo-resources` 與 `prod-api-gateway`，兩次都帶 `--no-fail-on-empty-changeset`，不執行套件安裝或該 commit 的腳本；`release` 只有 `contents: write`，在部署的 commit 建立 tag 與 Release，notes 的路徑含 `apps/backend`、兩份共用模板與其參數檔；移除 `update-function-code`、`update-function-configuration` 與「Update IAM policy」步驟，不再讀取舊的 repository secrets。`backend-ci.yml` 的觸發路徑加入兩份共用模板、其參數檔與 `infra/contract/shared/**`，新增 `contents: read`、`persist-credentials: false` 的模板檢查 job，對兩份共用模板執行 `cfn-lint` 與 `infra/contract` 的 `shared` 子套件。後端版號 `1.6.0` → `1.6.1`。`infra/contract/workflows` 檢查上述條件、權限分配、concurrency 位置、映像標籤格式、每次部署傳入參數檔、tag 已存在時失敗，以及 Backend CD 沒有任何步驟使用 `infra/ai-parser.yaml`。測試涵蓋規格情境「Deploy production with the production role」「Release a new backend version」「Deploy a fix that kept the same version」「Fail on an unchanged backend version」「Build images without deployment credentials」的 Backend CD 部分、「Ignore a fork pull request that passes CI」的 Backend CD 部分與範例「Function settings come from the template」「Do not release after a failed stack update」「Leave the Python production stacks untouched by AI parser template changes」與「Keep Go resources out of the shared templates」的部署部分。主對話執行 `actionlint` 與 `infra/contract` 的 `go test -race ./...`。
- [x] 5.3 [after: 5.2] 落實「測試環境手動觸發部署」，涵蓋 Test environment deploys on demand。Luna 可新增 `.github/workflows/deploy-test.yml`，可修改 `infra/contract/workflows` 的測試。完成後：workflow 只以 `workflow_dispatch` 觸發、接受要部署的分支或 commit 並以 `env:` 傳入 shell 解析成 commit SHA；workflow 層級權限 `{}` 與 workflow 層級 `concurrency`；`build` job 只有 `contents: read`，checkout 該 SHA（`persist-credentials: false`）只用於建 Go 與 Python 映像、不執行其中的本地 action 或腳本，`docker save` 後上傳 artifact（`retention-days: 1`）；`deploy` job 宣告 `environment: test`、`id-token: write`、`contents: read`，從 `main` checkout 模板與參數檔，`docker load` 後以 `<commit 前 12 碼>-<run_id>-<run_attempt>` 標籤推送，以參數檔依序更新 `test-photo-resources`、`test-ai-parser`、`test-api-gateway`，除參數檔外只傳入映像參數；不讀取測試 API ID，執行摘要只含 commit SHA、映像 digest 與 stack 狀態。`infra/contract/workflows` 檢查觸發條件只有 `workflow_dispatch`、沒有 workflow 在 push 到 `main` 時更新測試 stack、`build` 沒有 `id-token` 權限、`deploy` 沒有執行套件管理工具的步驟、映像標籤唯一、測試 API ID 不出現在 `env:` 與步驟輸出。測試涵蓋規格情境「Leave the test environment unchanged on merge」、「Deploy a feature branch to the test environment」的流程結構與「Build images without deployment credentials」的測試部署部分。主對話執行 `actionlint` 與 `infra/contract` 的 `go test -race ./...`。
- [x] 5.4 [after: 5.3] 落實「一致性檢查的位置與 CI 分工」的 CI 部分。Luna 可新增 `.github/workflows/infra-ci.yml`，可修改 `.github/workflows/backend-go-ci.yml`。完成後：`infra-ci.yml` 在 `infra/**` 或 `.github/workflows/**` 變更時觸發（PR 與 push），workflow 層級權限 `contents: read`，執行全部模板的 `cfn-lint`、`actionlint`，以及 `infra/contract` 的 `account` 與 `workflows` 子套件，不被任何 CD 以 `workflow_run` 監聽；`backend-go-ci.yml` 的觸發路徑縮為 `apps/backend-go/**`、共用 fixtures、`infra/ai-parser.yaml`、`infra/api-gateway.yaml` 與 AI 解析器參數檔，執行 Go 測試與 `infra/contract` 的 `aiparser` 子套件，不再對全部模板執行 `cfn-lint`。`infra/contract/workflows` 檢查 `infra-ci.yml` 的觸發路徑、權限，以及沒有 CD 監聽它。主對話執行 `actionlint` 與 `infra/contract` 的 `go test -race ./...`。
- [x] 5.5 [after: 3.1] 落實「移除手動部署腳本」與「回復與緊急關閉」的文件部分。Luna 可刪除 `infra/test-photo-resources.yaml`、`infra/test-api-gateway.yaml`、`apps/backend/scripts/deploy-image.sh`、`apps/backend/scripts/update-function.sh`、`apps/backend/scripts/setup-aws-resources.sh`，可修改 `infra/README.md`、`apps/backend/Makefile`、`apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md`、`apps/backend/.env.example`、`apps/backend/CLAUDE.md`、`apps/backend-go/README.md` 與根目錄 `README.md`。完成後：`infra/README.md` 依 design 的「移除手動部署腳本」涵蓋四份模板與 stack 名稱、參數來源對照表與受保護值的取得方式、stack 之間的介面與建立順序、正式與測試的差異清單與收斂條件、本機部署與重新匯入程序（經執行角色）、`CAPABILITY_NAMED_IAM`、刪除政策與清除保留資源的步驟、標準與緊急回復程序、發版檢查清單、災難復原走本機身分與匯入、共用 GitHub OIDC provider 的依賴與重建步驟、不可變 `sub` 前綴在 repo 轉移時的更新；Makefile 不再有部署目標；後端文件說明正式由 Backend CD 經 CloudFormation 部署、測試由手動觸發的 workflow 部署、帳戶基礎 stack 由本機部署，以及 `manage_whats_new.py` 改用暫時啟用的 `naver-prod-deployer` 並先移除本機 `.env` 中的舊金鑰；`apps/backend-go/README.md` 的測試範圍說明列出 `infra/contract` 的分工與測試部署 workflow；`.env.example` 不再列部署用的 AWS 金鑰；`git grep -n -E 'test-photo-resources\.yaml|test-api-gateway\.yaml|deploy-image|setup-aws-resources|make deploy' -- . ':!openspec/changes/01-manage-all-environments-with-cloudformation' ':!openspec/changes/archive' ':!openspec/specs' ':!.archify'` 只剩說明移除原因的文字或沒有結果。主對話以內容檢視與上述搜尋驗證。
- [x] 5.6 [after: 5.2] 落實「Web CD 加上來源檢查」，涵蓋 Release workflows run only for commits pushed to main 的 Web CD 部分。Luna 可修改 `.github/workflows/web-cd.yml`、`apps/web/package.json` 與 `infra/contract/workflows` 的測試。完成後：`web-cd.yml` 的 `version` 與 `release` job 都帶與 Backend CD 相同的來源條件，checkout `head_sha` 後以 `git merge-base --is-ancestor` 確認位於 `origin/main`，其餘步驟不變；Web 版號 `1.7.0` → `1.7.1`；`infra/contract/workflows` 檢查兩個 job 的條件與確認步驟。測試涵蓋規格情境「Ignore a fork pull request that passes CI」的 Web CD 部分。主對話執行 `actionlint` 與 `infra/contract` 的 `go test -race ./...`。

## 6. 合併與驗收

- [x] 6.1 [after: 4.3, 5.1, 5.4, 5.5, 5.6] 依「合併時序」合併本變更。主對話在使用者同意後 push 分支並開 PR，確認 Backend CI（含模板檢查）、Backend Go CI、`infra-ci.yml` 與 Web CI（因 Web 版號變更而觸發）通過；合併由使用者執行或在使用者同意後執行。完成後：PR 已合併到 `main`，凍結 bump 後端版號的合併解除。
- [x] 6.2 [after: 6.1] 主對話驗收部署流程並停用長期金鑰。確認 Backend CD 的三個 job 依來源條件執行、以 OIDC 取得正式部署角色、以 `1.6.1-<commit>` 映像 digest 與參數檔更新兩個正式 stack 並在該 commit 建立 `backend-v1.6.1` tag 與 Release，正式函式設定為模板值，正式 API 的提交、狀態查詢、打包與 `/api/whatsNew` 成功，部署 job 的 log 沒有執行套件安裝或該 commit 的腳本；確認 Web CD 通過來源檢查並建立 `web-v1.7.1` tag 與 Release；從 `main` 觸發測試部署 workflow 並以一個功能分支作為輸入，確認測試 stack 更新且摘要不含 API ID 與網址；以 `gh workflow run deploy-test.yml --ref <功能分支>` 確認部署 job 被 GitHub 擋下；在功能分支上以暫時加入、push 觸發且宣告 `production` environment 的 workflow 確認被擋下，驗收後刪除該 workflow 與分支。之後向使用者說明將停用的 CI access key、將刪除的 repository secrets（`AWS_ACCESS_KEY_ID`、`AWS_SECRET_ACCESS_KEY`、`AWS_LAMBDA_FUNCTION_NAME`、`S3_BUCKET_NAME`、`AWS_ECR_REPOSITORY_URI`、`AWS_REGION`）與 `naver-prod-deployer` 的金鑰，取得同意後執行。完成後：`aws iam list-access-keys` 顯示兩組金鑰為 `Inactive`；`gh secret list` 不含上述名稱；`git grep -n -E 'AWS_ACCESS_KEY_ID|AWS_SECRET_ACCESS_KEY' -- .github/workflows` 沒有結果。結果寫回驗收紀錄。
  - spectra-exclude: infrastructure-environments / Block production deployments from a feature branch | 由 GitHub environment 的部署分支規則執行，單元測試無法模擬；以 6.2 的負向驗收紀錄為證據
  - spectra-exclude: infrastructure-environments / Block a test deployment started from a feature branch | 由 GitHub environment 的部署分支規則執行，單元測試無法模擬；以 6.2 的負向驗收紀錄為證據
  - spectra-exclude: infrastructure-environments / Release from a push to main | 需要實際 push 到 main 並由 Web CD 發版才能觀察；條件由 5.6 的一致性檢查涵蓋，發版結果以 6.2 的驗收紀錄為證據

## 主對話驗證紀錄

### 1.1 前置確認與開分支（2026-12-02）

- `git fetch --tags` 後本機有 `backend-v1.6.0` 與 `web-v1.7.0`；`gh release view` 確認兩個 Release 存在（2026-12-01 發布）。開分支前本機 `main` 與 `origin/main` 一致（`cccf85a`）。
- 以 `git checkout -b features/manage-all-environments-with-cloudformation` 開分支；第一個 commit `e42979b` 只含 `harden-deploy-pages-permissions` 的封存（4 個檔案移入 `openspec/changes/archive/2026-12-02-harden-deploy-pages-permissions/`），第二個 commit `4af9b15` 加入本變更的文件。commit 前確認本變更目錄不含 12 位數帳號 ID、含帳號 ID 的 ARN 或 API Gateway 網址。
- `spectra list` 在新分支上列出本變更（in-progress）。

### 1.2 本機操作身分與正式現況盤點（2026-12-02）

- 使用者同意後，以 root 建立 IAM user `naver-prod-deployer`、客戶受管政策 `NaverProdDeployerPolicy`（10 個 statement，3,949 字元）與本機 profile；access key 直接寫入 profile，未出現在對話或檔案中。政策不強制 MFA（使用者選擇），金鑰保持啟用到 6.2 停用。
- `aws sts get-caller-identity --profile naver-prod-deployer` 回傳該 user。以該身分實際建立 `probe-not-allowed` stack 被拒（`AccessDenied`，沒有任何政策允許 `cloudformation:CreateStack`）。
- 政策模擬：`prod-photo-resources`、`prod-api-gateway`、`naver-account-bootstrap` 的 `CreateStack` 為 `allowed`，`test-photo-resources` 與其他名稱為 `implicitDeny`；`iam:PassRole` 只有 `naver-cfn-exec-prod` 交給 `cloudformation.amazonaws.com` 為 `allowed`；`lambda:UpdateFunctionCode`、`ecr:DeleteRepository`、改寫 `naver-blog-downloader-async-policy` 與自身政策、`jobs/` 寫入皆為 `implicitDeny`；`whatsnew/` 寫入為 `allowed`。
- 盤點結果寫入 `prod-inventory.md`，原始輸出存放在 repo 外；`grep -E '[0-9]{12}|arn:aws:[^ ]*:[0-9]{12}'` 對 `prod-inventory.md` 沒有結果。
- 盤點推翻或修正了 design 的六項前提（見 `prod-inventory.md` 的「與 design 假設不同的項目」），2.2 以後的任務需先以 `/spectra-ingest` 更新 artifact。

### 依 1.2 盤點更新 artifact（2026-12-02）

- 以 `/spectra-ingest` 寫回盤點修正的事實（正式 CORS 由 API Gateway 處理、兩個受管政策與 `/service-role/` 路徑、bucket 版本控制、`DEBUG_MODE`、帳戶內有其他專案）與使用者的四項決定：共用 `xmd-github-cd` 的 GitHub OIDC provider、拿掉 Go 函式的保留並行數、匯入後經 stack 移除 Function URL 與 `ANY /naver-blog-image-downloader` 路由、OIDC `sub` 改用不可變格式。
- 新增 4.3（移除公開入口），6.1 改排在 4.3 之後；2.2～2.5、3.1、4.1、4.2、5.1、5.5 依上述內容修改，沒有取消任何任務。

### 改為並行開發與 API Gateway 範圍查證（2026-12-02）

- 使用者決定改成並行開發：2.5 改接在 2.1 之後、5.2 改接在 2.3 之後、3.1 改為等待 2.4 與 5.1；實作改由 Claude 實作 subagent 擔任。沒有取消任何任務。
- 2.5 開工前的查證已完成並寫入 design「帳戶層級基礎 stack」：HTTP API 的路由與整合不能以標籤授權，改採「API 與 stage 依標籤限定、子資源拒絕正式 API ID、一致性檢查限制路由只掛在同一份模板的 API」，由使用者選定；2.3 加入對應的一致性檢查。
- 配合 `03-remove-whats-new` 改為並行開發：5.1 收窄 `NaverProdDeployerPolicy` 時另加入 `s3:ListBucketVersions`（`whatsnew/` 前綴）與 `s3:DeleteObjectVersion`（`whatsnew/*`），讓 03 能刪除正式 bucket 的舊版本；03 收回 `whatsnew/` 權限時一併收回。

### 2.1 一致性檢查模組 `infra/contract`（2026-12-02）

- 由 `sonnet-xhigh-implementer` 實作，分兩階段：第一階段只寫測試、固定樣本與回傳「尚未實作」的空殼；主對話執行 `go mod tidy`、`gofmt -l .`（沒有輸出）、`go vet ./...`（沒有訊息）與 `go test -race ./...`，根套件與 `workflows` 的每個測試都因「尚未實作」失敗，新測試在實作前如預期失敗。第二階段換成實作並刪除空殼。
- 第二階段後：`gofmt -l .` 沒有輸出、`go vet ./...` 沒有訊息；`go test -race -count=1 ./...` 通過，24 個頂層測試、206 個子測試，沒有略過。`TestLoadTemplatePreservesShortFormTags` 以 `testdata/intrinsics.yaml` 確認 `yaml.v3` 的 Node API 保留 `!Ref`、`!If`、`!Sub`、`!GetAtt`、`!ImportValue`、`!Equals`、`!And`、`!Or`、`!Not`、`!Condition`、`!FindInMap`、`!Join`、`!Select`、`!Split`，Risks 的替代做法不需要。`workflows` 子套件的 `TestEveryRepositoryWorkflowLoads` 載入 repo 現有的 8 個 workflow。
- 依 audit 檢查清單加入的嚴格行為：未知標籤、重複鍵、YAML anchor／alias／合併鍵、多份文件、非純文字鍵、未宣告參數、不在 AllowedValues 的值、條件循環、參數檔的未知欄位與重複鍵都回錯誤，錯誤訊息指出出錯的名稱或檔案。
- YAML 的一個節點只能有一個標籤，`!ImportValue !Sub "…"` 不合法；模板一律寫成 `Fn::ImportValue: !Sub "…"`（與 design 的 `Fn::ImportValue` 一致）。缺值只在條件實際讀到該參數時才算錯誤，因為參數檔不傳映像參數。

### 2.2 共用的 photo-resources 模板（2026-12-02）

- 由 `sonnet-xhigh-implementer` 新增 `infra/photo-resources.yaml`、`infra/params/test-photo-resources.json`、`infra/params/prod-photo-resources.json` 與 `infra/contract/shared` 的 `helpers_test.go`、`photo_resources_test.go`。主對話修正一處編譯錯誤（`TestPhotoResourcesReferenceOnlyFunctionalConditions` 中沒有用到的迴圈變數）後：`uvx cfn-lint infra/photo-resources.yaml` 沒有訊息（`BlockedEncryptionTypes` 與資源層級的 `W3037` 忽略都被接受）；`gofmt -l` 沒有輸出、`go vet` 沒有訊息；`go test -race -count=1 . ./shared` 通過，`shared` 有 23 個頂層測試與 17 個子測試。
- 設計重點：正式名稱與路徑只寫在正式參數檔，測試名稱由 stack 名稱衍生、測試 bucket 由 CloudFormation 產生名稱；兩個環境都用客戶受管政策，正式的日誌政策與存取政策路徑不同（`/service-role/` 與 `/`），另設 `PythonBasicExecutionPolicyPath` 參數；`DEBUG_MODE` 只在正式設定（`helper.py` 以有無值判斷，字串 `false` 也會開啟，所以測試以條件整個不設）；最終模板六個資源都是 `RetainExceptOnCreate`＋`UpdateReplacePolicy: Retain`（對匯入的正式資源等同 `Retain`）；刪除政策分類表把 `AWS::Lambda::Url` 列為預設刪除行為。
- 待 4.1 以漂移偵測確認的假設：兩個受管政策 statement 的 JSON 形狀（`Sid`、單元素清單）、生命週期以 `Prefix` 撰寫。測試環境首次建立時必須給 `WebOrigin`，否則 bucket 與 API 不設 CORS（3.1 注意）。

### 2.5 帳戶層級基礎模板（2026-12-02）

- 由 `sonnet-xhigh-implementer` 新增 `infra/account-bootstrap.yaml`（4 個角色、權限邊界 `naver-test-boundary`、3 個 ECR repository，不含 OIDC provider）、`infra/params/naver-account-bootstrap.json` 與 `infra/contract/account` 的三個測試檔。第一次 `uvx cfn-lint` 抓到 4 個 IAM 角色的中文 `Description`（E3031，IAM 只接受 Latin-1，部署會失敗）與 3 個 ECR policy 的 `Version: 2008-10-17` 警告（W2511）；退回修正為英文說明（中文保留為 YAML 註解，權限邊界的政策說明一併改英文），ECR 的版本照盤點保留並在資源層級忽略 W2511，另加測試守住 IAM 說明的字元範圍與只允許這個忽略。
- 修正後 `uvx cfn-lint infra/account-bootstrap.yaml infra/photo-resources.yaml` 沒有訊息；`gofmt -l`、`go vet ./...` 沒有訊息；`go test -race -count=1 ./...` 全部通過，`account` 有 22 個頂層測試、393 個子測試。模板 49,456 位元組，低於 `aws cloudformation deploy` 直接送模板的 51,200 位元組上限（有測試守門）。正式 API ID 只出現在 `infra/params/naver-account-bootstrap.json`（公開值，design 允許）。
- 設計重點：部署角色只信任以 `${AWS::AccountId}` 組成的既有 OIDC provider 與不可變 `sub`，`CreateChangeSet` 以 `cloudformation:RoleArn` 限定只能交出自己環境的執行角色，明確拒絕刪除 stack；測試執行角色依 design 的 API Gateway 範圍（API 與 stage 依標籤，子資源拒絕正式 API ID），建立角色必須帶 `naver-test-boundary`；ECR 生命週期為「依推送時間保留最近 10 個映像」（不依標籤格式）。
- 後續要實測的假設：部署角色沒給 `ValidateTemplate`／`GetTemplateSummary`（5.1、6.2 若 `aws cloudformation deploy` 需要再補）；正式執行角色的標籤路徑 `/tags/*<ProdApiId>*`（4.2 加標籤時確認）；舊的測試 HTTP API 沒有 `Environment` 標籤，3.1 刪除舊 stack 時改用 `naver-test-deployer` 本身的權限、不帶 `--role-arn`。

### 2.3 共用的 API Gateway 模板（2026-12-02）

- 由 `sonnet-xhigh-implementer` 新增 `infra/api-gateway.yaml`、兩個參數檔與 `infra/contract/shared/api_gateway_test.go`。三條路由（`POST /api/photos`、正式才有的 `POST /api/whatsNew`、`AiParserEnabled` 才有的 `POST /api/photos/agent`）各有自己的整合與呼叫權限，整合 URI 與權限的函式名稱都以 `Fn::ImportValue: !Sub "${Environment}-…"` 取得；CORS 兩個環境都由 API Gateway 設定（正式值在 `Mappings`，測試來源取自受保護參數 `WebOrigin`）；測試 stage 整個節流每秒 2、突發 5；API 與 stage 帶 `Environment` 標籤；Outputs 只有 API ID 與 stage 名稱且不 export。
- 第一次 `uvx cfn-lint` 抓到 E3005：stage 的 `DependsOn` 列了兩條有條件的路由，條件不成立時 CloudFormation 會拒絕模板；退回修正為只依賴一定存在的 `PhotosRoute`，測試改為檢查 stage 只依賴沒有條件的路由。修正後三份模板的 `uvx cfn-lint` 沒有訊息；`gofmt -l`、`go vet ./...` 沒有訊息；`go test -race -count=1 ./...` 全部通過，`shared` 共 41 個頂層測試、40 個子測試。
- 對 02 的影響：02 原本設計讓 stage 以 `DependsOn` 等候有條件的 AI 路由再設定 `RouteSettings`，同樣會觸發 E3005，02 第二階段需要改用其他做法。

### 5.1 收窄本機身分、部署帳戶基礎 stack 並設定 GitHub（2026-12-02）

- 使用者同意後以 root 為 `NaverProdDeployerPolicy` 建立 v2 並設為預設：移除 OIDC provider 的管理權限、ECR 設定寫入限定本專案三個 repository、`whatsnew/` 限定 `naver-blog-download-jobs` 並加入 `s3:ListBucketVersions` 與 `s3:DeleteObjectVersion`、加入 CloudWatch 指標讀取。政策模擬：修改 OIDC provider、修改其他專案的 ECR repository、寫入其他 bucket 的 `whatsnew/` 皆為 `implicitDeny`；本專案 ECR 生命週期、正式 bucket 刪除 `whatsnew/` 舊版本、CloudWatch 讀取、建立 `naver-deploy-prod` 皆為 `allowed`。
- 帳戶基礎 stack：從已 commit 的最終模板機械產生匯入用版本（只留三個 ECR repository 與其參數、移除 `LifecyclePolicy` 與 Outputs、刪除政策皆 `Retain`，放在 repo 外），`IMPORT` change set 只有三筆 `Import`，執行後 `IMPORT_COMPLETE`，漂移偵測 `IN_SYNC`（三個 repository 皆無差異）。再以 `infra/account-bootstrap.yaml` 與參數檔建立更新 change set：新增 4 個角色與權限邊界、三個 repository 只修改 `LifecyclePolicy`（`Replacement: False`），執行後 `UPDATE_COMPLETE` 並開啟 termination protection；stack 輸出 4 個角色 ARN 與 3 個 repository URI；兩個部署角色的信任條件以 `StringEquals` 要求 `aud` 為 `sts.amazonaws.com` 與不可變格式的 `sub`（production／test）。ECR 生命週期由 ECR 非同步清理，執行當下正式 repository 仍有 64 個映像，使用中的 `1.6.0` 存在。
- GitHub：建立 `production` 與 `test` environment，部署分支規則都只有 `main`；兩者都有變數 `AWS_REGION`；使用者以 `aws sts … | gh secret set AWS_ACCOUNT_ID --env …` 自行設定兩個 environment 的 secret（值未出現在對話或檔案中），`gh api` 確認 secret 名稱齊全；啟用 repo 的 `use_immutable_subject`，`sub` 前綴為 `repo:leoho0722@73574800/naver-blog-image-downloader@1207857578`。

### 2.4 Go AI 解析器模板（2026-12-02）

- 由 `sonnet-xhigh-implementer` 新增 `infra/ai-parser.yaml`（Go 函式、執行角色、日誌群組，名稱由 stack 名稱衍生；以 `Fn::ImportValue: !Sub "${Environment}-PhotoBucketName"` 取得 bucket；模型與圖片主機寫在模板；不設保留並行數；角色只對受保護參數 `AnthropicSecretArn` 的 secret 授予 `GetSecretValue`；測試帶 `naver-test-boundary`；輸出並 export `${Environment}-GoFunctionArn`；三個資源 `RetainExceptOnCreate`＋`UpdateReplacePolicy: Retain`）、`infra/params/test-ai-parser.json`（只有 `Environment=test`）、`infra/contract/aiparser` 的測試，並改寫 `apps/backend-go/infra_contract_test.go` 只保留 Go 常數與模板字面值的一致性（AI 路由與呼叫權限路徑對 `agentPhotoPath`、模型名稱規則、只傳 secret ARN、兩份模板的圖片主機對核准清單）。
- 一次通過：四份模板的 `uvx cfn-lint` 沒有訊息；`infra/contract` 與 `apps/backend-go` 的 `gofmt -l`、`go vet ./...` 沒有訊息，`go test -race -count=1 ./...` 全部通過（`aiparser` 21 個頂層測試，`apps/backend-go` 的 `TestInfra*` 5 個）。
- 提醒：5.4 縮小 `backend-go-ci.yml` 的觸發路徑時，要包含兩份共用模板、`infra/ai-parser.yaml`、`infra/params/test-ai-parser.json` 與 `infra/contract/**`；`TestAIParserParameterFile` 要求沒有 `prod-ai-parser.json`，02 加入正式參數檔時要同步調整。

### 5.2 Backend CD 改用 OIDC 與 CloudFormation（2026-12-02）

- 由 `sonnet-xhigh-implementer` 重寫 `.github/workflows/backend-cd.yml`（workflow 層級 `permissions: {}` 與不取消的 `concurrency`；`build`、`deploy`、`release` 三個 job 都帶四個來源條件，checkout `head_sha` 後以 `git merge-base --is-ancestor` 確認位於 `origin/main`；`build` 只有 `contents: read`，tag 已存在時失敗，`docker save` 上傳 artifact 保存 1 天；`deploy` 以 `environment: production` 經 OIDC 取得 `naver-deploy-prod`，以 `<version>-<commit 前 12 碼>` 推送（同標籤已存在則沿用 digest），經 `naver-cfn-exec-prod` 依序更新兩個正式 stack；`release` 只有 `contents: write`），在 `backend-ci.yml` 加入兩份共用模板、參數檔與 `infra/contract` 的觸發路徑及 `templates` 檢查 job，後端版號 `1.6.1`，並新增 `infra/contract/workflows` 的 `helpers_test.go`、`backend_cd_test.go`、`backend_ci_test.go`。
- 一次通過：`actionlint` 對兩個 workflow 沒有訊息；`gofmt -l`、`go vet ./...` 沒有訊息；`go test -race -count=1 ./...` 全部通過（`workflows` 24 個頂層測試）；兩個 workflow 不含 12 位數數字。
- 與任務原文不同的地方：`aws cloudformation deploy --parameter-overrides` 的第一個值是 JSON 檔時，後面的 `Key=Value` 會被忽略，所以 photo-resources 以 `jq` 把 `PythonImageUri` 併入參數檔的複本後傳入；`release` 的 checkout 保留憑證，因為本地 action `create-release` 要推送 tag（`build`、`deploy` 都是 `persist-credentials: false`）；沒有加 `queue: max`（GitHub 文件未明確支援，接受預設的取代行為）。Release notes 的路徑含四個參數檔。

### 5.6 Web CD 加上來源檢查（2026-12-02）

- 由 `haiku-max-implementer` 照 Backend CD 的寫法修改 `.github/workflows/web-cd.yml`：`version` 與 `release` 兩個 job 的 `if` 都帶四個來源條件（`release` 另保留 `needs.version.outputs.skip == 'false'`），checkout `head_sha` 後新增「確認 commit 位於 main」步驟，不是 `origin/main` 的祖先就失敗；其餘步驟與權限不變。Web 版號 `1.7.1`。新增 `infra/contract/workflows/web_cd_test.go` 檢查觸發條件、job 清單、兩個 job 的來源條件與確認步驟。
- `actionlint .github/workflows/web-cd.yml` 沒有訊息；`go test -race -count=1 ./workflows` 通過。`apps/web/CLAUDE.md` 的 Web CD 說明未提到來源檢查，留待 5.5 的文件更新一併補上。

### 5.3 手動觸發的測試部署 workflow（2026-12-02）

- 由 `sonnet-xhigh-implementer` 新增 `.github/workflows/deploy-test.yml`：只以 `workflow_dispatch` 觸發，輸入 `ref` 經 `env:` 進入 shell，驗證格式後依遠端分支、tag、commit 的順序解析成 40 碼 SHA（找不到時再 `git fetch` 該 ref）；`build` 只有 `contents: read`，把輸入的 commit checkout 到獨立目錄後只用來建 Go 與 Python 映像，`docker save` 上傳 artifact 保存 1 天；`deploy` 宣告 `environment: test`、`id-token: write`、`contents: read`，從 `main` checkout 模板與參數檔，以 `<commit 前 12 碼>-<run_id>-<run_attempt>` 推送兩個測試 ECR，經 `naver-cfn-exec-test` 依序更新三個測試 stack（映像參數以 `jq` 併入參數檔的複本，受保護參數不傳）；摘要只寫 commit SHA、兩個 digest 與三個 stack 的狀態。新增 `infra/contract/workflows/deploy_test_test.go`。
- `actionlint` 沒有訊息；`gofmt -l`、`go vet ./...` 沒有訊息；`go test -race -count=1 ./...` 全部通過（`workflows` 共 43 個頂層測試，與 5.2、5.6 的測試一起編譯沒有撞名）；workflow 不含 12 位數數字。
- 「Block a test deployment started from a feature branch」由 GitHub environment 的部署分支規則執行，維持以 6.2 的負向驗收為證據；從功能分支觸發時 `build` 仍會執行（沒有 AWS 權限），`deploy` 由 `test` environment 擋下。

### 5.4 Infra CI 與 Backend Go CI 的分工（2026-12-02）

- 由 `haiku-max-implementer` 新增 `.github/workflows/infra-ci.yml`（`Infra CI`：push 與 PR 到 `main` 且變動 `infra/**` 或 `.github/workflows/**` 時觸發，workflow 層級 `contents: read`、checkout 不保存憑證；三個 job：`cfn-lint==1.61.0` 檢查 `infra/*.yaml`、以 `go install` 鎖定 `actionlint@v1.7.12` 後檢查全部 workflow、在 `infra/contract` 執行 `go test -race ./account ./workflows`），並把 `backend-go-ci.yml` 的觸發路徑縮為 Go 目錄、共用 fixtures、`infra/ai-parser.yaml`、兩份共用模板（`apps/backend-go/infra_contract_test.go` 讀它們）、`infra/params/test-ai-parser.json`、`infra/contract/**` 與自身，另加只有 `contents: read` 的 `go test -race ./aiparser` job。新增 `infra_ci_test.go` 與 `backend_go_ci_test.go`。
- 一次通過：`actionlint`（全部 workflow）沒有訊息；`uvx cfn-lint infra/*.yaml`（含 5.5 才刪除的兩份舊測試模板）沒有訊息；`gofmt -l`、`go vet ./...` 沒有訊息；`go test -race -count=1 ./...` 全部通過（`workflows` 共 54 個頂層測試）。沒有任何 workflow 以 `workflow_run` 監聽 `Infra CI`。

### 3.1 以新模板重建測試環境（2026-12-02）

- 前置：使用者以 root 執行腳本，把 `NaverTestDeployerPolicy` 更新為 v3（stack 範圍加上 `test-ai-parser`，新增把 `naver-cfn-exec-test` 交給 CloudFormation 的 `iam:PassRole`）。兩個測試映像以標籤 `4721d3dcd56c-manual-31` 推送到測試 ECR。舊測試 bucket 原本就沒有物件；舊的 `test-api-gateway` 與 `test-photo-resources` 以 `naver-test-deployer` 自己的權限刪除（不帶 `--role-arn`，舊 HTTP API 沒有 `Environment` 標籤），舊模板沒有保留政策，資源隨 stack 一起刪除。測試 secret 的 ARN 只記在 repo 外。
- 第一次建立：`test-photo-resources`、`test-ai-parser` 經測試執行角色 `CREATE_COMPLETE`；`test-api-gateway` 失敗，原因是建立帶標籤的 stage 時 CloudFormation 另外呼叫 `apigateway:TagResource`，測試執行角色沒有這個權限。失敗的 stack（`ROLLBACK_COMPLETE`）已刪除。
- 修正 2.5 的模板：由原實作者在測試執行角色與 `naver-test-boundary` 的建立段落（`aws:RequestTag/Environment=test`）加入 `apigateway:TagResource`，在管理段落（`aws:ResourceTag/Environment=test`）加入 `TagResource` 與 `UntagResource`；正式執行角色的 `ManageProdApi` 也加入兩者，資源範圍不變；政策模擬測試新增 31 個案例。`cfn-lint` 1.61.0 的 API Gateway 動作清單沒有這兩個動作（W3037），因此在這三個 IAM 資源層級忽略 W3037；`TestLintIgnoresAreLimitedToKnownCases` 限定只有這三個資源能忽略 W3037、三個 ECR repository 只能忽略 W2511，`TestIgnoredW3037OnlyHidesTagActionNames` 限定這三個資源中不在標準清單的 API Gateway 動作只能是這兩個。主對話把忽略暫時換成無效代碼重跑 `cfn-lint`，W3037 只出現在 `tagresource`（5 處）與 `untagresource`（3 處），這三個資源的其他動作名稱都通過檢查。修正後 `uvx cfn-lint infra/*.yaml` 沒有訊息；`gofmt -l`、`go vet ./...` 沒有訊息；`go test -race -count=1 ./...` 全部通過；模板 50,012 位元組。
- 以 `naver-prod-deployer` 更新 `naver-account-bootstrap`：change set 修改 `ProdExecutionRole`、`TestExecutionRole` 的 `Policies` 與 `TestPermissionsBoundary` 的 `PolicyDocument`（另含 `Metadata`）；兩個部署角色也列為 Modify，但來源是 `ResourceAttribute`、評估為 `Dynamic`、起因為執行角色的 `Arn`（部署角色政策以 `!GetAtt` 引用，ARN 不會改變），全部 `Replacement: False`。執行後 `UPDATE_COMPLETE`。
- 重新執行第一次建立：三個 stack 都是 `CREATE_COMPLETE`，`RoleARN` 都是 `naver-cfn-exec-test`。stage 建立成功，證實 `apigateway:TagResource` 是正確的動作名稱；`UntagResource` 這次沒有用到，尚未實測。
- 第二次部署只傳 repo 參數檔與映像參數：三個 stack 都是空的 change set（沒有任何變更），受保護值沿用前值。前後比對：API 與 bucket 的 CORS 來源都與第一次給定的測試 Web 來源相同（受保護值，紀錄不寫出實際值）；Go 函式的 secret ARN 與第一次給定的值相同（在腳本內比對，值未輸出）；兩個函式的映像 digest 不變。
- 其他檢查：Go 函式的環境變數只有 secret ARN，沒有金鑰；記憶體 2048 MB、逾時 360 秒、`x86_64`，沒有保留並行數；兩個執行角色都帶 `naver-test-boundary`；`test-GoFunctionArn`、`test-PhotoBucketName`、`test-PythonFunctionArn` 三個 export 存在。預檢請求回傳 204，允許來源等於測試 Web 來源，允許標頭 `content-type,idempotency-key`。
- 端到端（1.3 的桌面版文章）：以腳本帶測試 Web 來源作為 `Origin` 呼叫新 API，Python 模式與 AI 模式都完成並得到 23 張，兩者的打包都成功，下載的 ZIP 各有 23 個檔案（回報 23）。Go 函式日誌記錄 AI 模型呼叫 1 次、結果成功，任務 `photo_count` 為 23，表示新角色讀得到 secret。測試 preview 以新 API 設定重建（打包檔指向新的 API ID），以 Claude in Chrome 實際操作，AI 與 Python 模式都顯示 23 張，主控台沒有錯誤；瀏覽器端沒有按「下載全部」（會存檔到使用者電腦），ZIP 內容以腳本驗證。
- 節流：stage 為每秒 2 次、突發 5 次，以上單人測試（每 3 秒輪詢）沒有任何請求被拒，節流值不需調整。

### 5.5 文件與移除手動部署腳本（2026-12-02）

- 由 `sonnet-xhigh-implementer` 刪除 `infra/test-photo-resources.yaml`、`infra/test-api-gateway.yaml`、三個部署腳本，以及只剩部署目標的 `apps/backend/Makefile`（整個檔案刪除，三個目標都是部署用）；`infra/contract`、`apps/backend-go` 與 `.github/workflows` 都沒有引用被刪的檔案。
- `infra/README.md` 改寫為操作手冊，涵蓋任務列出的每一項：四份模板與 stack、參數來源對照表與受保護值、stack 介面與建立順序、正式與測試的差異與收斂條件、帳戶 stack 與部署身分、本機部署（`CAPABILITY_NAMED_IAM`、`--role-arn`、以 `jq` 併入參數檔複本）、重新匯入、刪除政策與清除保留資源、標準與緊急回復、發版檢查清單、災難復原、共用 OIDC provider、不可變 `sub` 前綴。3.1 的實測結果（`TagResource`、受保護值沿用前值、51,200 位元組上限、舊測試 API 沒有標籤）已寫入。後端三份 README、`apps/backend/CLAUDE.md`、`.env.example`（不再列部署用金鑰與函式、ECR 設定）、`apps/backend-go/README.md`（`infra/contract` 分工與 Deploy Test）與根目錄 `README.md` 一併更新；`manage_whats_new.py` 改用 `AWS_PROFILE=naver-prod-deployer` 並提醒先移除 `.env` 的舊金鑰。另依 5.6 的紀錄補上 `apps/web/CLAUDE.md` 的 Web CD 來源檢查（任務原文沒有列出這個檔案）。
- 主對話驗證：任務的 `git grep` 只剩 `infra/README.md`「已移除的舊流程」兩行說明移除原因；九份文件沒有 12 位數數字、含帳號 ID 的 ARN、secret ARN，測試與正式 API ID 都沒有出現；抽查模型名稱、記憶體、逾時與 `NoEcho` 與模板一致。
- 待後續任務回填或核對：`infra/README.md` 寫的是合併時的最終狀態，termination protection、沒有 Function URL 與 `ANY` 路由、`infra/contract/shared` 的「沒有公開入口」檢查要在 4.2、4.3 完成後才成立；受管政策版本是否由 CloudFormation 清除，依 4.2 的實測回填；「停用長期金鑰之前的過渡期」一節在 6.2 之後可以刪除。

### 4.1 匯入正式資源（2026-12-02）

- 匯入用 commit `144c40a` 由 `sonnet-xhigh-implementer` 修改兩份共用模板與兩個正式參數檔：Function URL 與它的兩條公開權限以條件 `FunctionUrlEnabled`（參數 `EnableFunctionUrl`）只在正式出現；`ANY /naver-blog-image-downloader` 的路由、整合與呼叫權限以條件 `ConsoleTriggerRouteEnabled`（參數 `EnableConsoleTriggerRoute`）只在正式出現；正式以參數 `PythonFunctionName`（條件 `HasPythonFunctionName`）用 `!Sub` 組出函式 ARN，測試維持 `Fn::ImportValue`；條件 `TagResourcesWithEnvironment` 讓只有測試的 API 與 stage 帶標籤；所有資源 `Retain`、沒有 Outputs、自呼叫不含 `:*`；受管政策只有一項的 `Action`、`Resource` 與條件值寫成字串，與現況的 JSON 形狀一致。新參數的預設值都讓這些資源不出現，測試參數檔不用改。`uvx cfn-lint infra/*.yaml` 沒有訊息；`infra/contract` 失敗的測試正好是實作者事先列出的 22 個（`shared` 21 個：刪除政策分類、Outputs 與 export、自呼叫 `:*`、`Fn::ImportValue` 與匯入次數、正式 API 與 stage 的標籤，以及新資源、參數與條件造成的資源清單、參數檔、條件與路由檢查；`aiparser` 的 `TestAIParserInterfaceMatchesOtherTemplates`），其他子套件與 `apps/backend-go` 的 `TestInfra*` 通過。
- 匯入識別值由 `naver-prod-deployer` 從 AWS 現況讀出，resources-to-import 檔與參數檔複本放在 repo 外；`naver-prod-deployer` 沒有 `lambda:GetFunctionUrlConfig`，改用有授權的 `list-function-url-configs`（1.2 盤點也是用它）。20 個識別值都找到；資源政策 5 條 statement（Function URL 2 條、三條路由各 1 條）、路由 3 條、stage 1 個，與模板一致。`PythonImageUri` 使用現有函式映像的 digest（函式記錄的 `ImageUri` 是 `1.6.0` 標籤，漂移偵測沒有把兩者判成差異）。
- 匯入前，正式 API 以 Python 模式提交 1.3 的桌面版文章回傳 202，狀態查詢為 completed、23 張。兩個 `IMPORT` change set 只有 `Import`（`prod-photo-resources` 9 個、`prod-api-gateway` 11 個），使用者同意後執行，兩個 stack 都是 `IMPORT_COMPLETE`，`RoleARN` 為 `naver-cfn-exec-prod`。匯入後同樣的提交與狀態查詢回傳 202、completed、23 張。
- 第一次漂移偵測：`prod-api-gateway` 為 `IN_SYNC`；`prod-photo-resources` 的日誌群組偵測失敗（`Access denied for operation 'logs:DescribeIndexPolicies'`），其餘 8 個 `IN_SYNC`。漂移偵測使用 stack 的執行角色（同一次偵測讀到了 Function URL，而 `naver-prod-deployer` 沒有 `lambda:GetFunctionUrlConfig`）。以各資源類型讀取處理程序需要的權限做政策模擬，兩個執行角色都缺 `logs:DescribeIndexPolicies`、`logs:GetDataProtectionPolicy`、`logs:DescribeResourcePolicies`；其餘不是 allowed 的項目只用於未使用的功能（API 定義放在 S3 的 `s3:getObject`、自管金鑰加密環境變數的 `kms:Decrypt`），或因模擬未帶標籤條件（測試 API 的 `apigateway:GET`）；S3 讀取處理程序列出的 `s3:ListTagsForResource` 沒有授權，但 bucket 偵測為 `IN_SYNC`，沒有加入。
- 修正 2.5 的模板：由原實作者把 `logs:GetDataProtectionPolicy` 併入兩個執行角色管理自己環境日誌群組的 statement，並新增唯讀的 `ListLogGroupsAndPolicies`（`logs:DescribeLogGroups`、`logs:DescribeIndexPolicies`、`logs:DescribeResourcePolicies`，這兩個動作不支援資源層級限定，資源為 `*`）；`naver-test-boundary` 不需要改（執行角色本身沒有權限邊界）；新增 18 個政策模擬案例。把 W3037 的忽略暫時拿掉重跑 `cfn-lint`，警告仍只有 `tagresource` 與 `untagresource`，新加的日誌動作名稱都在清單內；`uvx cfn-lint infra/*.yaml` 沒有訊息，`account` 測試通過，模板 50,234 位元組。帳戶 stack 的 change set 修改兩個執行角色的 `Policies`，兩個部署角色因 `!GetAtt` 引用列為 `Dynamic`，全部 `Replacement: False`；使用者同意後執行，`UPDATE_COMPLETE`。
- 第二次漂移偵測：`prod-photo-resources` 9 個資源、`prod-api-gateway` 8 個資源都是 `IN_SYNC`。整合不支援漂移偵測，以 `get-integrations` 逐項比對：三個整合都是 `AWS_PROXY`、`POST`、payload 2.0、逾時 30000 毫秒、`INTERNET`，URI 都是 Python 函式的 ARN，沒有描述、憑證或參數對應，與 `prod-inventory.md` 及模板一致。
- 從這次匯入起到 6.1 合併前，凍結所有會 bump 後端版號的合併。

### 4.2 匯入後的更新與防誤刪（2026-12-02）

- 匯入後 commit `462112e` 由 `sonnet-xhigh-implementer` 修改：以匯入前的最終模板（`144c40a^`）為基礎，恢復自呼叫的 `:*`、兩份模板的 Outputs 與 export、正式 API 與 stage 的 `Environment` 標籤、整合與呼叫權限的 `Fn::ImportValue`，持有資料的資源恢復 `RetainExceptOnCreate`，路由、整合、Lambda 權限與 Function URL 改用預設刪除行為；Function URL、其兩條權限與 `ANY` 路由的三個資源保留到 4.3。與 `144c40a^` 的差異只剩這些公開入口的資源、參數與條件，以及受管政策只有一項時寫成字串（與現況相同）。`infra/contract/shared` 的測試接受這段過渡並逐項檢查公開入口的屬性，每處都註明 4.3 移除；`uvx cfn-lint infra/*.yaml` 沒有訊息，`infra/contract` 的 `go test -race -count=1 ./...` 全部通過，`apps/backend-go` 的 `TestInfra*` 通過。
- 使用者同意後以 root 刪除 `naver-blog-downloader-async-policy` 的非預設版本 v9～v12（刪除前內容備份在 repo 外），只剩預設的 v13。
- `prod-photo-resources` 的 change set（`PythonImageUri` 與 4.1 相同）：唯一的屬性變更是 `PythonPolicy` 的 `PolicyDocument`，自呼叫的 `Resource` 由單一 ARN 變成含 `:*` 的兩項清單；其餘 8 個資源只有 `DeletionPolicy`（Function URL 與其權限另含 `UpdateReplacePolicy`）的變更，全部 `Replacement: False`。使用者同意後執行，`UPDATE_COMPLETE`，新增 export `prod-PhotoBucketName`、`prod-PythonFunctionArn`。
- `prod-api-gateway` 的 change set：屬性變更只有 `HttpApi` 與 `ApiStage` 的 `Tags` 由無變為 `Environment: prod`；三條路由、三個整合與三個呼叫權限只有刪除政策的變更，函式 ARN 改為 `Fn::ImportValue` 後值相同，沒有被列為屬性變更，呼叫權限沒有替換。使用者同意後執行，`UPDATE_COMPLETE`；兩個 stack 開啟 termination protection（`EnableTerminationProtection` 為 true），`RoleARN` 仍為 `naver-cfn-exec-prod`。
- 驗收：經既有正式 API 網址以 Python 模式提交 1.3 的桌面版文章回傳 202，狀態 completed、23 張，打包完成，ZIP 有 23 個檔案；`POST /api/whatsNew`（`version` 1.4.0、`zh-TW`）回傳 200，含 `onboarding`、`version`、`whatsNew`。函式名稱 `naver-blog-image-downloader` 與 bucket `naver-blog-download-jobs` 未變。更新後兩個 stack 的漂移偵測都是 `IN_SYNC`。
- 政策版本：更新後為 v14（預設）與 v13 兩個版本，CloudFormation 新增版本時沒有刪除上一個版本。`infra/README.md` 的重新匯入注意事項改為實測結果，並在發版檢查清單加入「改到 Python 受管政策前確認版本數」。
- 刪除被拒：部署角色只能經 GitHub OIDC 取得，本機無法實際扮演，改以政策模擬確認 `naver-deploy-prod` 與 `naver-cfn-exec-prod` 對兩個 stack 的 `cloudformation:DeleteStack` 都是 `explicitDeny`；加上 termination protection，刪除在兩層都會被擋下。6.2 驗收 CD 時不另做刪除嘗試。

### 4.3 移除正式環境未使用的公開入口（2026-12-02）

- CloudWatch 近 30 天（2026-11-02～12-02）：Function URL 的 `UrlRequestCount` 與 `Url4xxCount` 都是 0；`ANY /naver-blog-image-downloader` 路由以 `ANY`、`GET`、`POST` 查 `Count` 都是 0，近兩週也沒有這兩個入口的任何指標。對照：`POST /api/photos` 1,371 次、`POST /api/whatsNew` 1 次、stage 總數 2,082 次（其餘是沒有對應路由的請求，例如由 API Gateway 回應的 CORS 預檢）、函式呼叫 1,614 次（多出的是非同步自呼叫）。沒有經由這兩個入口的請求，所以繼續移除。
- 移除用 commit `8c6a6d0` 由 `sonnet-xhigh-implementer` 修改：刪除 Function URL、其兩條權限、`ANY` 路由與其整合和權限，以及過渡用的參數與條件；`api-gateway.yaml`、兩個正式參數檔與既有兩個測試檔都回到與 `144c40a^` 完全相同，`photo-resources.yaml` 只剩受管政策與現況相同的字串寫法。新增 `infra/contract/shared/public_entry_test.go`：`TestSharedTemplatesDefineNoPublicEntryPoints` 以正式與測試參數檔求值兩份共用模板，對實際會建立的資源與模板宣告的全部資源都檢查沒有 `AWS::Lambda::Url`、principal 為 `*` 的 `AWS::Lambda::Permission` 與 `ANY ` 開頭的路由（涵蓋規格情境「Define no public function URL in the templates」）；`TestPublicEntryDetectorFindsKnownPatterns` 以小模板確認偵測函式抓得到這三種寫法、不誤報指定服務的權限與 `POST` 路由。`uvx cfn-lint infra/*.yaml` 沒有訊息，`infra/contract` 的 `go test -race -count=1 ./...` 與 `apps/backend-go` 的 `TestInfra*` 通過。
- 兩個 change set 都只有三個 `Remove`（`prod-photo-resources`：Function URL 與兩條權限；`prod-api-gateway`：`ANY` 路由、整合與呼叫權限），沒有 `Modify` 或 `Add`。使用者同意後執行，兩個 stack 都是 `UPDATE_COMPLETE`。
- 驗收：`naver-prod-deployer` 沒有 `lambda:GetFunctionUrlConfig`，以 `list-function-url-configs` 確認函式沒有任何 Function URL 設定；函式資源政策只剩 `apigateway.amazonaws.com` 呼叫 `/*/*/api/photos` 與 `/*/*/api/whatsNew` 兩條，沒有 principal `*`；`get-routes` 只剩 `POST /api/photos` 與 `POST /api/whatsNew`，整合剩 2 個。經正式 API 網址提交文章回傳 202，狀態 completed、23 張，`/api/whatsNew` 回傳 200，舊的 `ANY` 路徑回傳 404。兩個 stack 的漂移偵測都是 `IN_SYNC`（各 6 個資源）。

### 驗證與程式碼審查的處理（2026-12-02）

- `/spectra-verify` 沒有 Critical；三項警告已修正（`939eca6`）：驗證函式設定的兩個測試補上「Function settings come from the template」範例標註、design 的參數檔數量改為五個環境 stack、Backend Go CI 觸發路徑補上 `infra/photo-resources.yaml` 與 `infra/contract/**`。
- `/spectra-review` 的 W1：Backend CD 的排隊順序取決於 Backend CI 何時跑完，不是 commit 的先後，原本只檢查 tag 是否存在，較舊的 commit 可能在較新版本部署後才執行，或取代較新版本的等待 run。修正為 `build` 與 `deploy` 都要求 `head_sha` 的版號等於 `origin/main` 當下宣告的版號：`build` 在建映像前以 `tomllib` 比對；`deploy` 在取得 AWS 憑證前重新 fetch main、以 `sed` 讀 `[project]` 區段的版號比對（這個 job 不執行語言環境），不相等就失敗、不推送映像也不更新 stack。GNU sed 4.9 實測讀出 `1.6.1`，且不會誤抓其他區段的 `version`。concurrency 註解、design、`infra/README.md` 改為正確說法，較新版本的 run 若被取代而取消要手動重跑。delta spec 的 Backend CD 需求加入這項行為與情境「Do not deploy an outdated commit」，審查譯本已重新寫入。新增 `TestBackendCDRejectsVersionNotDeclaredOnMain`；把 deploy 的檢查暫時移到推送映像之後，測試如預期失敗，還原後通過。
- `/spectra-review` 的 W2：`infra/contract` 根套件的測試沒有在任何 CI 執行。Infra CI 改為 `go test -race . ./account ./workflows`，並加上 `gofmt -l` 與 `go vet`；`infraCIContractPackages` 加入 `.`，新增 `TestInfraCIContractFormatAndVet`；`doc.go` 註明根套件的測試由 Infra CI 執行。
- verify 的文件建議：design 的 ECR 保留規則改為「最近 10 個映像，不分標籤（正式只有 Backend CD 推送）」，並寫明 release job 刻意保留 checkout 憑證以推送 tag。以下三個情境的測試只檢查模板的刪除政策寫法，實際行為依據 CloudFormation 文件，本變更沒有在 AWS 觸發過：「Clean up after a failed creation」（`RetainExceptOnCreate` 在建立失敗回滾時刪除資源）、「Keep production data when a stack is deleted」與「Keep account resources when the account stack is deleted」（`Retain` 在刪除 stack 時保留資源）。
- 留待之後：review 的 S1（`shared` 與 `aiparser` 各有一份約 600 行相同的化簡輔助函式與刪除政策分類表）範圍較大，另開 change 在 02 第二階段之前處理；verify 建議在 6.2 第一次部署測試環境時，確認 change set 只修改兩個受管政策的 `PolicyDocument`（字串寫法）。
- 修正後 `actionlint` 沒有訊息；`infra/contract` 的 `gofmt -l`、`go vet ./...` 沒有訊息，`go test -race -count=1 ./...` 全部通過；`spectra validate` 通過。

### PR #40 第一輪 LKAIKit 審查的處理（2026-12-02）

- 使用者同意後推送分支並開 PR #40，CI 全部通過；LKAIKit 審查結論為 🟡，有 9 項建議修正（分支保護要求解決所有留言才能合併）與 16 項可選優化。使用者選擇修正 9 項 🟡 與幾項小型 🟢，重複的輔助函式與上一輪 S1 一起另開 change。
- workflow 與 CI（`sonnet-xhigh-implementer`）：
  - Backend CI 的 `push` 只保留會影響正式部署的路徑（`apps/backend/**`、兩份共用模板、兩個正式參數檔、workflow 本身），`pull_request` 維持全部路徑。只改一致性檢查或測試參數的合併不再觸發 Backend CD，也就不會因為版號沒有 bump 而失敗。
  - 測試改為分別檢查兩個事件的路徑，並確認根套件的每個 `.go` 都被 `pull_request` 涵蓋。
  - Infra CI 改為 `go test -race ./...`，修改根套件時所有子套件都會重跑。
  - Backend CD 與 Deploy Test 持有 OIDC 權限的 deploy job，docker 子指令只允許 `load`、`image inspect`、`tag`、`push`、`login`，以共用的白名單檢查（含 24 組自我測試）。
  - 一併修正：Backend CD 版號檢查的註解移到檢查步驟上方、過時註解、Backend Go CI 檔頭補上 `api-gateway.yaml` 的原因、steps 為空時改為可讀的失敗訊息而不是 panic。
- 模板與一致性檢查（`sonnet-xhigh-implementer`）：
  - `api-gateway.yaml` 新增 `HasWebOrigin`、`HasCorsOrigin`。沒有固定來源也沒有 `WebOrigin` 時，整個 `CorsConfiguration` 為 `AWS::NoValue`，不再送出 `AllowOrigins: [""]`。以 `naver-prod-deployer` 對 `prod-api-gateway` 建立比對用 change set，結果為「沒有變更」，隨即刪除；測試 stack 已給 `WebOrigin`，求值結果也不變。
  - 政策模擬器遇到 `NotAction`、`NotResource`、`NotPrincipal` 等不支援的鍵時回傳錯誤。
  - `FindInMap` 取到清單或 mapping 時改為遞迴化簡，`shared` 與 `aiparser` 同步修改，並移除 `corsList` 特例。
  - API 模板與參數檔的帳號 ID 檢查改為必要檢查，不再略過。
  - 公開入口偵測會展開 `Principal` 與 `RouteKey` 中所有 `Fn::If` 分支（含巢狀），自我測試加入藏在分支裡的寫法。
  - `AllowedPattern` 以 `^(?:…)$` 錨定比對。
- 主對話補上 design（Backend CI 兩種觸發範圍、Infra CI 執行全部套件、沒有任何 CORS 來源時不設 CORS）與 `prod-inventory.md`（兩列「待決定」註明 4.3 已移除、ingest 已完成）。
- 驗證：`actionlint`、`uvx cfn-lint infra/*.yaml` 沒有訊息；`infra/contract` 的 `gofmt -l` 與 `go vet ./...` 沒有輸出，`go test -race -count=1 ./...` 全部通過；`apps/backend-go` 的 `TestInfra*` 通過；`spectra validate` 通過。
- 先前紀錄中的 `go test -race . ./account ./workflows` 已由本輪的 `./...` 取代。

### PR #40 第二輪 LKAIKit 審查的處理（2026-12-02）

- 推送 `dec67f0` 後 CI 全部通過，第一輪的 9 則留言都已回覆並解決。第二輪審查結論仍為 🟡，只有 1 則新的行內留言：`naver-test-boundary` 只套用在測試 Lambda 的執行角色上，卻含有與測試執行角色相同範圍的 API Gateway 管理權限，比 Lambda 執行時需要的範圍寬。
- 由原實作者（`sonnet-xhigh-implementer`）收窄：邊界只保留 `UseTestBuckets`（S3 四個動作）、`WriteTestLogs`（`CreateLogStream`、`PutLogEvents`）、`InvokeTestFunctions`、`ReadTestSecrets`。移除三段 API Gateway 權限、`DenyProdApi` 與 `logs:CreateLogGroup`（測試的角色政策沒有用到它，日誌群組由模板建立）。邊界不再需要忽略 W3037。測試改名為 `TestPermissionsBoundaryAllowsOnlyTestLambdaRuntimeActions`：結構檢查限定 Allow 只能是 `s3:`、`logs:`、`lambda:InvokeFunction`、`secretsmanager:GetSecretValue`，並以 14 個 API Gateway 案例與 `CreateLogGroup` 確認預設拒絕。模板從 50,234 縮小為 47,212 位元組。`cfn-lint`、`actionlint`、`gofmt`、`go vet`、`go test -race ./...` 都通過。design 與 `infra/README.md` 的邊界說明同步更新。
- 帳戶 stack 的 change set 只有 `TestPermissionsBoundary` 的 `PolicyDocument` 與 `Metadata` 修改（`Replacement: False`），使用者同意後執行，`UPDATE_COMPLETE`。收窄後以測試 API 跑 1.3 的桌面版文章：Python 與 AI 模式都完成並得到 23 張，兩者打包的 ZIP 都有 23 個檔案；Go 日誌顯示 AI 模型呼叫成功、`photo_count` 23，沒有權限被拒。
- 受管政策版本：邊界更新後為 v3（預設）與 v2，v1 已被刪除。CloudFormation 更新受管政策時保留上一個版本、刪除更早的版本，與 4.2 的 v14、v13 一致。`infra/README.md` 原本寫「每次更新版本數多一個」，已改正：由 CloudFormation 管理後版本數維持 2 個，上限只會在 stack 外另外建立版本時碰到。

### PR #40 第三輪 LKAIKit 審查的處理（2026-12-03）

- 推送 `581a015` 後 CI 全部通過；第三輪審查結論仍為 🟡，新增 3 則行內留言。使用者決定：第 2、3 項直接修正，第 1 項先寫明風險，另開 change 處理。
- 第 1 項（測試執行角色可修改其他專案 HTTP API 的子資源，以及帶 `Environment=test` 標籤的 API；本機可用 `naver-test-deployer` 部署未合併的模板，繞過「只執行 main 上審查過的模板」這個前提）：`infra/README.md` 與 design 寫明這是已知、尚未收斂的殘餘風險，並說明以測試 API ID 做允許清單不可行的原因（路由與 API 在同一次建立中產生、ID 不寫進公開 repo）。在後續變更改用專案專屬的標籤鍵、重新設計子資源的限定方式之前，`naver-test-deployer` 只發給帳戶擁有者。
- 第 2 項（測試執行角色改寫 `test-` 角色的政策時，不要求目標角色帶權限邊界）：查證帳戶內只有兩個 `test-` 角色，都帶 `naver-test-boundary`。由原實作者把 `PutRolePolicy`、`DeleteRolePolicy` 拆成 `ChangeBoundedTestRoleInlinePolicies`，並在 `AttachTestManagedPolicies` 加上同一個條件，兩處都要求 `iam:PermissionsBoundary` 等於測試邊界。`UpdateAssumeRolePolicy` 與受管政策版本相關的動作不支援這個條件鍵，所以在 `infra/README.md` 寫明前提「帳戶內不得存在沒有邊界的 `test-` 角色」，並附上檢查方式。新增 12 個政策模擬案例（帶邊界允許；沒有邊界或帶其他邊界時拒絕）。模板 48,135 位元組。帳戶 stack 的 change set 只有 `TestExecutionRole` 的 `Policies` 修改（`Replacement: False`），使用者同意後執行，`UPDATE_COMPLETE`。實際以 IAM 政策模擬確認：目標角色帶測試邊界時，`PutRolePolicy`、`DeleteRolePolicy`，以及附加或移除 `test-` 受管政策都允許；沒有邊界或帶其他邊界時一律拒絕。
- 第 3 項（步驟輸出名稱的檢查只認得 `echo … >> "$GITHUB_OUTPUT"` 一種寫法）：`infra/contract/workflows` 新增共用的 `githubOutputProblems` 與 `requireGitHubOutputAllowlist`。只要 run 中出現 `GITHUB_OUTPUT` 或 `::set-output`，該步驟就必須在 Deploy Test 的允許清單（build/`resolve`→`sha`、deploy/`tag`→`image_tag`、`push_python`／`push_go`→`digest`），並且只能用單行 `echo "<名稱>=…" >> "$GITHUB_OUTPUT"` 寫入；另外檢查整份 workflow 中出現 `GITHUB_OUTPUT` 的位置數量，等於 run 裡寫入它的步驟數，避免經由 `env` 或 `with` 轉手。自我測試 `TestGitHubOutputProblems` 涵蓋審查列出的五種寫法與其他十種繞過寫法。
- 驗證：`actionlint`、`uvx cfn-lint infra/*.yaml` 沒有訊息；`infra/contract` 的 `gofmt -l` 與 `go vet ./...` 沒有輸出，`go test -race -count=1 ./...` 全部通過；`spectra validate` 通過。

### PR #40 第四輪 LKAIKit 審查的處理（2026-12-03）

- 推送 `b5b37c6` 時，GitHub 的 Webhooks 與 Actions 正在發生服務事件（16:26 UTC 起效能下降），CI 延遲約 33 分鐘才開始執行；執行後全部通過。第四輪審查結論為 🟡，新增 2 則行內留言，使用者決定兩項都修。
- Backend CD 的 `concurrency`：它在 job 的 `if` 求值之前就生效，所以 fork 從名為 `main` 的分支發的 PR、手動觸發的 Backend CI、main 上失敗的 CI，即使三個 job 都被略過，也會進入 `backend-cd` group，取代等待中的合法部署。修正為 group 依來源條件決定：與三個 job 的 `if` 相同的四個條件都成立時用 `backend-cd`，否則用 `backend-cd-skipped-<run_id>`，各自成組。新增 `TestBackendCDConcurrencyGroupSeparatesSkippedRuns`，確認 group 的條件與三個 job 的 `if` 是同一組，任一邊單獨修改都會失敗；另有自我測試 `TestBackendCDGroupProblems`（12 個案例）。`actionlint` 接受這個多行寫法，折疊後為單行表達式。design 改寫前後矛盾的 `queue: max` 描述，`infra/README.md` 同步更新。
- 政策模擬的 API Gateway 標籤 ARN：AWS 實際送出的是內層 ARN 經 URL 編碼的格式（`/tags/arn%3A…%2Fapis%2F<id>`）。`apiTag()` 改以 `url.QueryEscape` 產生編碼後的格式，並保留未編碼版本；新增 11 個案例，確認模板的 `/tags/*<ApiId>*` 樣式在兩種寫法下命中結果相同，並以 `TestApiTagArnEncodesTheInnerArn` 固定編碼結果。既有案例的結果都沒有改變，模板不用改。
- 驗證：`actionlint`、`uvx cfn-lint infra/*.yaml` 沒有訊息；`infra/contract` 的 `gofmt -l` 與 `go vet ./...` 沒有輸出，`go test -race -count=1 ./...` 全部通過；`spectra validate` 通過。這輪沒有更新任何 AWS 資源。

### PR #40 第五輪 LKAIKit 審查的處理（2026-12-03）

- 推送 `d4ef5a5` 後 CI 全部通過；第五輪審查結論仍為 🟡，新增 1 則行內留言。依使用者的指示（之後各輪直接修正、推送並解決留言，需要更新 AWS 資源或推翻先前決定時才先詢問），直接處理。
- Deploy Test 會接受只存在於 fork PR 的 commit：本地找不到 ref 時，會以輸入值向 GitHub fetch，GitHub 允許用 SHA 抓取 fork PR 的 commit，未經審查的 Go 程式可能被部署成能讀取測試 Anthropic 金鑰的函式。由 `sonnet-xhigh-implementer` 修正：
  - 移除以輸入值 fetch 與 `FETCH_HEAD` 的後備路徑。
  - 解析出 SHA 後，以 `git for-each-ref --contains "$SHA" refs/remotes/origin refs/tags` 確認可從本 repo 的分支或 tag 到達，否則失敗。
  - `Checkout main` 原本就是 `fetch-depth: 0`，不含 `refs/pull/*`。
  - 新增 `TestDeployTestResolveRejectsCommitsOutsideRepoRefs`，以結構化斷言檢查沒有 fetch、`FETCH_HEAD`，可到達性的範圍、判斷與失敗順序，以及 checkout 的設定。
  - 主對話在暫時的 clone 中實際執行解析步驟：分支名稱、`main`、縮寫 SHA 都能解析；不在任何分支或 tag 上的 commit、格式不符的輸入、不存在的分支都失敗。
  - design 與 `infra/README.md` 同步更新。delta spec 的需求「Test environment deploys on demand」加入「解析出的 commit 必須可從本 repo 的分支或 tag 到達」，新增情境「Reject a commit that exists only on a fork」，審查譯本已重新寫入。
- 總評另指出失敗訊息可能把帳號 ID 印進公開的 CI log：
  - `workflows` 子套件新增 `redactDigits` 等遮蔽函式（自我測試不寫死任何像帳號 ID 的數字），兩個 workflow 的帳號 ID 檢查與其他可能印出 ARN、網址、指令的訊息都先遮蔽，約 31 處。
  - 主對話另把 `aiparser` 中印出 secret 參數預設值的訊息改為只說明有預設值。
  - 其他子套件印出整段模板文字或測試用假帳號的訊息，只在模板被寫入真實帳號 ID 時才會洩漏，留給另開的重構 change 一併處理。
- 驗證：`actionlint`、`uvx cfn-lint infra/*.yaml` 沒有訊息；`infra/contract` 的 `gofmt -l` 與 `go vet ./...` 沒有輸出，`go test -race -count=1 ./...` 全部通過；`spectra validate` 通過。這輪沒有更新任何 AWS 資源。

### PR #40 第六輪 LKAIKit 審查的處理（2026-12-03）

- 推送 `78fabbe` 後 CI 全部通過；第六輪審查結論仍為 🟡，新增 2 則行內留言，都不需要更新 AWS 資源，主對話直接修正。
- 權限邊界的結構檢查只比對服務前綴（`s3:`、`logs:`），攔不住 `s3:PutBucketPolicy`、`logs:DeleteLogGroup` 這類管理動作：改為明確的動作白名單 `boundaryAllowedActions`（`s3:GetObject`、`s3:PutObject`、`s3:AbortMultipartUpload`、`s3:ListBucket`、`logs:CreateLogStream`、`logs:PutLogEvents`、`lambda:InvokeFunction`、`secretsmanager:GetSecretValue`），邊界允許的動作必須和這份清單完全相同。在邊界暫時加入 `s3:PutBucketPolicy`，測試如預期失敗，還原後通過。
- 驗收紀錄寫入了受保護參數 WebOrigin 的實際值：3.1 紀錄中的三處改為「與第一次給定的測試 Web 來源相同」等寫法，不寫出實際值。`infra/README.md` 說明本機預覽固定使用的來源，屬於取得這個值的操作說明，維持不變。
- 驗證：`infra/contract` 的 `gofmt -l` 與 `go vet ./...` 沒有輸出，`go test -race -count=1 ./...` 全部通過；`spectra validate` 通過。

### PR #40 第七輪 LKAIKit 審查的處理（2026-12-03）

- 推送 `3417dc9` 後 CI 全部通過；第七輪審查結論為 🟡，新增 1 則行內留言：`infra/README.md` 的本機建置以整個 `apps/backend` 作為 build context，舊版文件則用 tar 只送出 `Dockerfile requirements.txt src`。本機的 `apps/backend/.env` 確實存在，可能還留著舊的 AWS 金鑰。
- 查證：`apps/backend/Dockerfile` 只 `COPY requirements.txt` 與 `src/`，`.env` 不會進入映像層；在本機啟動 3.1 推送到測試 ECR 的 Python 映像檢查，映像中沒有任何 `.env` 檔，也沒有含 `AWS_SECRET_ACCESS_KEY` 字樣的檔案（只列出檔名與數量，沒有印出內容）。不過程式目錄混進了本機的 `.DS_Store` 與 `__pycache__`，表示 build context 沒有任何過濾。
- 修正：新增白名單式的 `apps/backend/.dockerignore`（先排除 `*`，再只放行 `Dockerfile`、`requirements.txt`、`src/`，並排除 `__pycache__`、`*.pyc`、`.DS_Store`），本機與 CI 的建置都適用。以本機現有映像為基底建一次只複製 build context 的檢查映像：送入的只有 `src/` 的 14 個 `.py` 檔（與本機相同）及兩個建置檔案，沒有 `.env`、`__pycache__`、`.DS_Store`。新增後端單元測試 `tests/test_dockerignore.py`，確認第一條規則是 `*`、放行的項目只有這三個、沒有任何規則放行 `.env`。`infra/README.md` 的本機建置指令旁補上說明。
- 驗證：後端 `python -m unittest discover -s tests` 41 個測試通過，`ruff check` 與 `ruff format --check` 通過；`spectra validate` 通過。這輪沒有更新任何 AWS 資源。

### PR #40 第八輪審查與 6.1 合併（2026-12-03）

- 推送 `1c33a93` 後 CI 全部通過；第八輪 LKAIKit 審查針對 `1c33a93`，結論為 🟢「沒有擋合併的問題」，沒有未解決的留言，11 項檢查全部通過。PR #40 歷經八輪審查，處理過程記錄在前面各輪的段落中。
- 使用者同意後以 squash 合併 PR #40，`main` 上的 commit 為 `95e8f60`，後端版號凍結解除。`main` 上的 Backend CI、Backend Go CI、Infra CI、Web CI 與 Deploy Pages 都成功，Web CD 建立了 `web-v1.7.1`。
- Backend CD 第一次以 OIDC 部署時失敗：build 成功並以 `1.6.1-<commit>` 推送映像到正式 ECR，但 `Update production photo resources stack` 執行 `aws cloudformation deploy` 時，`naver-deploy-prod` 缺少 `cloudformation:GetTemplateSummary`（更新既有 stack 前，以 stack 名稱讀取參數用），在建立 change set 之前就被拒絕。stack 沒有任何變更，也沒有建立 tag。2.5 的紀錄已把「部署角色沒給 `GetTemplateSummary`」列為待實測的假設。
- 修正（分支 `fix/deploy-role-get-template-summary`）：以政策模擬檢查 `aws cloudformation deploy` 用到的動作，只缺 `GetTemplateSummary`（`ValidateTemplate`、`ListChangeSets` 也沒有授權，但用不到）。在 `UseProdStackChangeSets`、`UseTestStackChangeSets` 加入這個動作，範圍維持只限各自環境的 stack；`infra/contract/account` 新增自己環境允許、其他 stack 拒絕的案例，把動作拿掉時有 8 個案例失敗。帳戶 stack 的 change set 只修改兩個部署角色的 `Policies`（`Replacement: False`），使用者同意後執行，`UPDATE_COMPLETE`。
- 只重跑 Backend CD 失敗的 job（第 2 次嘗試）：部署與 release 都成功，建立 `backend-v1.6.1` 的 tag 與 Release。驗收：
  - 正式函式的映像 digest 等於 CD 推送的 digest，記憶體 2048 MB、逾時 120 秒，環境變數只有 `DEBUG_MODE` 與 `S3_BUCKET_NAME`。
  - 兩個正式 stack 都是 `UPDATE_COMPLETE`、termination protection 為 true，漂移偵測 `IN_SYNC`。
  - 經正式 API 以 Python 模式提交 1.3 的桌面版文章，回傳 202，狀態 completed、23 張，打包的 ZIP 有 23 個檔案；`/api/whatsNew` 回傳 200。
- 6.2 待辦：
  - 從 `main` 觸發 Deploy Test，確認測試 stack 更新，並確認 change set 只修改兩個受管政策的寫法。
  - 負向檢查：從功能分支觸發 Deploy Test、功能分支上宣告 `production` 的 workflow，兩者都應被擋下。
  - 確認 Backend CD 的 deploy job log 沒有執行套件安裝。
  - 使用者同意後，停用舊的 CI access key 與 `naver-prod-deployer` 的金鑰，並刪除舊的 repository secrets。

### 6.2 驗收部署流程並停用長期金鑰（2026-12-03）

- PR #41（`8b176d7`，部署角色補上 `GetTemplateSummary`）CI 全部通過，LKAIKit 審查 🟢，使用者同意後以 squash 合併；它只修改帳戶模板與一致性檢查，沒有觸發任何部署。
- Backend CD（`95e8f60` 的 run，第 2 次嘗試）：三個 job 依來源條件執行；deploy 以 OIDC 取得 `naver-deploy-prod`，以 `1.6.1-<commit>` 映像的 digest 與參數檔依序更新兩個正式 stack；release 在同一個 commit 建立 `backend-v1.6.1` 的 tag 與 Release。正式函式設定等於模板值，正式 API 的提交、狀態查詢、打包與 `/api/whatsNew` 都成功（見上一段）。deploy job 實際執行的只有 checkout、確認 commit 位於 main、下載並 `docker load` 映像、比對版號、取得憑證、登入 ECR、推送映像，以及兩次 `aws cloudformation deploy`；log 中沒有 `pip`、`npm`、`pnpm`、`go`、`uv`、`python`、`docker run`／`exec`，也沒有執行 repo 內的腳本。Web CD 通過來源檢查，建立 `web-v1.7.1` 的 tag 與 Release。
- Deploy Test（從 `main` 觸發，輸入 `features/manage-all-environments-with-cloudformation`）：先以沿用前值的方式預覽 change set，確認除了映像之外，只有 `test-photo-resources` 的 `PythonPolicy` 改為字串寫法，`test-api-gateway` 沒有變更。實際執行後只更新 `PythonFunction`、`PythonPolicy` 與 `GoFunction`；CORS 來源與 Go 的 secret ARN 都與第一次給定的值相同；整份 log 中沒有測試 API 的 ID，也沒有 `execute-api` 網址。測試 API 的 Python 與 AI 模式各得到 23 張，打包成功。
- 負向檢查：
  - 以 `gh workflow run deploy-test.yml --ref features/manage-all-environments-with-cloudformation` 觸發：build job 完成，deploy job 在任何步驟之前被擋下（`Branch "features/manage-all-environments-with-cloudformation" is not allowed to deploy to test due to environment protection rules.`）。
  - 在暫時分支 `tmp/verify-production-env-block` 推送一個以 push 觸發、宣告 `production` environment、要求 `id-token: write` 的 workflow：job 一個步驟都沒有執行就被擋下（`Branch "tmp/verify-production-env-block" is not allowed to deploy to production due to environment protection rules.`）。驗收後刪除該分支，workflow 從未進入 main。
- 停用長期金鑰：
  - 查證發現帳戶內只有 `naver-prod-deployer` 與 `naver-test-deployer` 兩個 IAM user，root 有一把 access key。舊 CD 在 12-01 仍成功發布 `backend-v1.6.0`，所以舊 CI 的 `AWS_ACCESS_KEY_ID` 只可能是 root 的金鑰（…OO7K），而它同時也是帳戶擁有者本機 `default` profile 使用的金鑰。design 假設有 CI 專用金鑰，與實際不同。
  - 使用者選擇輪替：建立新的 root 金鑰（…2ENN），只寫進本機 `default` profile，未出現在對話或檔案中；確認可用後，把舊的 root 金鑰 …OO7K 設為 `Inactive`。同一個腳本把 `naver-prod-deployer` 的金鑰 …W5E3 也設為 `Inactive`。兩把金鑰都只停用、不刪除，`~/.aws/credentials` 已先備份。
  - 使用者同意後刪除 6 個 repository secrets（`AWS_ACCESS_KEY_ID`、`AWS_SECRET_ACCESS_KEY`、`AWS_LAMBDA_FUNCTION_NAME`、`S3_BUCKET_NAME`、`AWS_ECR_REPOSITORY_URI`、`AWS_REGION`）。
- 完成條件：`aws iam list-access-keys` 顯示 …OO7K 與 …W5E3 都是 `Inactive`；`gh secret list` 只剩 `LKAI_ANTHROPIC_API_KEY`、`VITE_API_BASE_URL`、`VITE_API_STAGE`，`production`／`test` environment 各有 secret `AWS_ACCOUNT_ID` 與變數 `AWS_REGION`；`git grep -n -E 'AWS_ACCESS_KEY_ID|AWS_SECRET_ACCESS_KEY' -- .github/workflows` 沒有結果；`naver-prod-deployer` 的 profile 已無法通過驗證（`InvalidClientTokenId`）。
- `infra/README.md`：刪除「停用長期金鑰之前的過渡期」一節；「已移除的舊流程」改為已完成的狀態並記錄 root 金鑰的輪替；「本機操作身分」補上 `naver-prod-deployer` 平時停用、root 金鑰只放本機。

### 封存前的驗證（2026-12-03）

- 封存前重跑 `/spectra-verify`：沒有 Critical；19 項任務全部完成，8 項需求都找得到實作；`infra/contract` 的 race 測試、`gofmt`、`go vet`，以及 `apps/backend-go` 的 `TestInfra*` 與 `actionlint` 都通過。
- 依驗證結果修正三項警告與一項建議：
  - `TestDeployTestResolveRejectsCommitsOutsideRepoRefs` 的情境標註改為「Reject a commit that exists only on a fork」。
  - `backend-ai-photo-parser` 的 delta spec 原本寫「The model parameter SHALL …」，但模型已寫在模板，改為描述模板中的模型，審查譯本也重新寫入。
  - design 的刪除政策改寫為與最終模板一致：最終模板一律 `RetainExceptOnCreate`；`Retain` 只用於匯入用的過渡 commit 與 ECR repository。
  - `TestAPIGatewayDeletionPolicyClassification` 補上「Keep production data when a stack is deleted」的標註。
- 另外兩項建議留待之後處理：重複的輔助函式另開 change，Web CD 改為 job 層級權限屬於範圍外。

### PR #42 審查的處理（2026-12-03，封存後補記）

- PR #42（6.2 紀錄與封存）CI 全部通過；LKAIKit 審查為 🟡，有 3 則留言。
- `infra/README.md` 原本把本機長期使用 root access key 寫得像常態：改為「過渡狀態」，說明 root 金鑰無法以政策限縮；並寫明後續變更（與改用專案專屬標籤鍵同一個基礎設施變更）會先改用 IAM Identity Center 或要求 MFA 的管理角色，確認可用後再刪除 root access key。
- 曾放進 GitHub secret 的舊 root 金鑰 …OO7K 原本只停用、沒有刪除，輪替前的備份檔也還留著它的明文：
  - 使用者同意後，以 root 唯讀查詢 CloudTrail（`ap-northeast-1` 與 `us-east-1`，每區最近 50 筆，涵蓋 11-26 至 12-03）。舊金鑰的使用都是本機 AWS CLI 的預期操作（建立兩個 deployer 與其政策、輪替金鑰、政策版本、Lambda 查詢與更新等），以及舊 CD 在 GitHub Actions 的 `GetCallerIdentity` 與 ECR `GetAuthorizationToken`，沒有不明用戶端或非預期的服務。
  - 刪除舊金鑰 …OO7K 與 `~/.aws/credentials` 的輪替前備份檔。root 現在只剩新金鑰 …2ENN，本機 `default` profile 正常。README 已記錄刪除日期。
- 封存時，`backend-ai-photo-parser` 主規格中「Test extraction infrastructure can be provisioned independently」的追蹤區塊被整份換成 01 的清單，Go 讀取 secret 的實作與測試（`secret.go`、`secret_test.go`、`main.go`、`worker.go` 等）失去出處。改為合併封存前（`add-go-agent-photo-parser`）與 01 的清單：`code` 104 個、`tests` 43 個，`source` 同時列出兩個 change。`spectra validate --specs` 的 15 份主規格全部通過。
- 第二輪審查（🟡，1 則）：上述 CloudTrail 只查兩個區域、每區最近 50 筆，不足以支持「只有預期使用」的結論。以 root 補做完整的唯讀排查（不做任何變更）：
  - CloudTrail：以舊金鑰的 `AccessKeyId` 為條件，查詢所有 17 個已啟用區域、完整 90 天（自動分頁）。只有 `ap-northeast-1`（58 筆）與 `us-east-1`（44 筆）共 102 筆，最早一筆在 11-25；用戶端只有本機 AWS CLI 96 筆與 GitHub Actions 6 筆；建立或修改資源的事件（IAM 的 `CreateUser`、`CreatePolicy`、`CreatePolicyVersion`、`DeletePolicyVersion`、`CreateAccessKey`、`AttachUserPolicy`、`AttachRolePolicy`、`PutUserPolicy`，以及 Lambda 的程式與設定更新）都對應到已知的工作。
  - IAM：user 只有兩個 deployer；access key 只有 `naver-test-deployer`（啟用）、`naver-prod-deployer`（停用）與新的 root 金鑰。90 天內建立的 role 只有本變更的四個角色、兩個測試 Lambda 角色，以及另一個專案在 9-28 建立的角色與 IAM Identity Center 的管理員角色（不在這把金鑰的事件中）。OIDC provider 只有既有的 GitHub provider，另有 1 個 Identity Center 的 SAML provider。
  - 費用（9 月起）：只有 `ap-northeast-1` 約 3.55 美元，服務只有 ECR、Secrets Manager 與 S3，沒有其他區域或 EC2 的費用。
  - 結論：沒有發現濫用的跡象。`infra/README.md` 改寫為實際的檢查範圍與限制（資料事件不在 CloudTrail 事件歷史中），並註明帳戶已有 IAM Identity Center 可沿用。GuardDuty 未啟用（會持續收費），留給使用者決定。
- 第三輪審查（🟡，1 則）：root 金鑰放在本機 `default` profile，任何沒有指定 profile 的指令、腳本或第三方工具都會以 root 執行。使用者同意後，把 root 金鑰從 `[default]` 搬到具名 profile `naver-root`（`~/.aws/config` 的區域設定也複製一份），`default` 不再有任何金鑰。過程中先備份 credentials，金鑰內容沒有印出；確認 `naver-root` 的身分是 root、未指定 profile 的指令已取得不到憑證後，刪除暫時備份。`infra/README.md` 改為：root 操作一律明確指定 `--profile naver-root`，`default` 不放金鑰，且不要把 `AWS_PROFILE` 長期設成 `naver-root`。
