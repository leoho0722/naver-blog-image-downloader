# 正式環境盤點（2026-12-02）

以 `naver-prod-deployer`（區域 `ap-northeast-1`）唯讀讀取。含識別值的原始輸出存放在 repo 外；本檔以參數名稱代替識別值：`AccountId`（帳號 ID）、`ProdApiId`（正式 HTTP API ID）、`TestApiId`（測試 HTTP API ID）。資源名稱已在 repo 或 Pages 公開，照實記錄。

## 帳戶層級

| 項目 | 現況 | 影響 |
| --- | --- | --- |
| 帳戶內的其他專案 | 另有 `x-media-downloader`、`xmd-github-cd`、`aws-sam-cli-managed-default` 三個 stack，以及 `swiftui-sharing-news-backend` 的 HTTP API、Lambda 與 ECR repository | 帳戶不是本專案專用；部署角色、執行角色與 `naver-prod-deployer` 的範圍都不得涵蓋這些資源 |
| Lambda 並行數 | 帳戶上限 `10`，未保留 `10` | Lambda 一律保留 100 個未保留並行數（AWS 文件「Lambda concurrency」），上限 10 時任何函式都無法設定保留並行數（依文件推論）；10 個並行數由帳戶內所有函式共用 |
| GitHub OIDC provider | 已存在（`token.actions.githubusercontent.com`，audience `sts.amazonaws.com`，無標籤），屬於 stack `xmd-github-cd` 的 `GitHubOidcProvider` | 一個資源只能屬於一個 stack，無法匯入 `naver-account-bootstrap` |
| 信任該 provider 的角色 | 只有 `xmd-github-cd` 的部署角色，使用不可變 `sub` 格式 | 本專案的角色可共用同一個 provider |
| 本 repo 的 OIDC `sub` | `use_immutable_subject: false`，前綴 `repo:leoho0722/naver-blog-image-downloader` | 信任條件目前使用預設格式；改用不可變格式時為 `repo:leoho0722@73574800/naver-blog-image-downloader@1207857578` |
| ECR registry | 掃描 `BASIC`、沒有規則；沒有複寫 | 不需管理 |
| CloudFormation export | 帳戶內沒有任何 export | `<環境>-` 開頭的 export 名稱不會衝突 |

## HTTP API（`prod-api-gateway` 匯入）

| 屬性 | 正式 | 測試（`test-api-gateway`） |
| --- | --- | --- |
| 名稱 | `naver-blog-image-downloader-API` | `test-ai-photo-parser` |
| 描述 | `Created by AWS Lambda` | `Dedicated HTTP API for AI photo parser testing.` |
| CORS（API Gateway 設定） | 來源 `*`；方法 `POST`、`OPTIONS`；標頭 `content-type`；沒有 `MaxAge`、`ExposeHeaders`、`AllowCredentials` | 來源為測試 Web 來源；方法 `POST`；標頭 `content-type`、`idempotency-key` |
| `DisableExecuteApiEndpoint` | `false` | `false` |
| `IpAddressType` | `ipv4` | `ipv4` |
| `RouteSelectionExpression`、`ApiKeySelectionExpression` | 預設值 | 預設值 |
| 標籤 | 無 | 只有 CloudFormation 自動標籤 |
| 自訂網域、VPC link、authorizer、model | 無 | 無 |
| stage | `default`，`AutoDeploy: true`，描述 `Created by AWS Lambda`，`DetailedMetricsEnabled: true`，沒有節流設定、存取 log、stage 變數或標籤 | `test`，`AutoDeploy: true`，`DetailedMetricsEnabled: false`，沒有節流設定 |

正式 API 的 CORS 由 API Gateway 處理。HTTP API 設定 CORS 後，會以設定值回應預檢請求並覆寫後端回傳的 CORS 標頭，所以 Python `response_builder.py` 回傳的 `*` 不是實際生效的來源。

### 路由與整合（正式）

| 路由 | 整合 | 呼叫權限（Lambda 資源政策） |
| --- | --- | --- |
| `POST /api/photos` | 獨立整合 | Sid 為 UUID；principal `apigateway.amazonaws.com`；`AWS:SourceArn` 為 `arn:aws:execute-api:ap-northeast-1:<AccountId>:<ProdApiId>/*/*/api/photos`；沒有 `AWS:SourceAccount` |
| `POST /api/whatsNew` | 獨立整合 | 同上，路徑 `/*/*/api/whatsNew` |
| `ANY /naver-blog-image-downloader` | 獨立整合 | 同上，路徑 `/*/*/naver-blog-image-downloader`；Lambda 主控台建立觸發器時產生，Python 路由沒有此路徑（回 404） |

三個整合的屬性相同：`IntegrationType: AWS_PROXY`、`IntegrationMethod: POST`、`PayloadFormatVersion: 2.0`、`TimeoutInMillis: 30000`、`ConnectionType: INTERNET`，`IntegrationUri` 為函式 ARN 本身（`arn:aws:lambda:ap-northeast-1:<AccountId>:function:naver-blog-image-downloader`，不是 `…/invocations` 形式）。路由都沒有授權、API key、request model 或參數。測試 API 的兩個整合使用 `…/invocations` 形式的 URI，呼叫權限帶 `AWS:SourceAccount` 並限定 stage、方法與路徑。

## Python Lambda（`prod-photo-resources` 匯入）

| 屬性 | 正式 `naver-blog-image-downloader` | 測試 `test-photo-resources-python-photo-parser` |
| --- | --- | --- |
| 封裝、架構 | `Image`、`x86_64` | 相同 |
| 記憶體、逾時 | 2048 MB、120 秒 | 相同 |
| `EphemeralStorage` | 512 MB（預設） | 相同 |
| `ImageConfig` | 無覆寫 | 無覆寫 |
| `LoggingConfig` | `Text`，日誌群組為預設名稱 | 相同 |
| 追蹤、VPC、DLQ、layer、檔案系統、SnapStart | 預設（`PassThrough`、無） | 相同 |
| 遞迴偵測 | `Terminate`（預設） | 相同 |
| 描述 | 空字串 | `Dedicated test Python photo parser and packager.` |
| 環境變數 | `DEBUG_MODE=true`、`S3_BUCKET_NAME=naver-blog-download-jobs` | `AI_IMAGE_HOSTS`、`S3_BUCKET_NAME` |
| 非同步呼叫設定（`EventInvokeConfig`） | 無（預設重試 2 次、事件最長 6 小時） | 無 |
| 保留並行數 | 無 | 無 |
| 版本、alias、事件來源 | 只有 `$LATEST`，沒有 alias 或事件來源 | 相同 |
| Function URL | **有**：`AuthType: NONE`、`InvokeMode: BUFFERED`，CORS 來源 `*`、方法 `POST`、`AllowCredentials: false`；2025-10-24 建立 | 無 |
| Function URL 的資源政策 | `FunctionURLAllowPublicAccess`（`lambda:InvokeFunctionUrl`，條件 `lambda:FunctionUrlAuthType = NONE`）與 `FunctionURLAllowInvokeAction`（`lambda:InvokeFunction`，條件 `lambda:InvokedViaFunctionUrl = true`），principal 皆為 `*` | 無 |
| 目前映像 | 標籤 `1.6.0`，digest `sha256:d15544b44ce1…`（4.1、4.2 的 `PythonImageUri` 以盤點當時的完整 digest 為準，存放在 repo 外） | 以 digest 指定 |

`DEBUG_MODE` 只控制 `helper.py` 是否把 debug 訊息印到 CloudWatch log。Function URL 沒有已知的使用者：公開 Pages 載入的 JS 只呼叫正式 HTTP API，`mobile-v1.6.1` 的設定也是 API Gateway 網址，repo 歷史中沒有出現 `lambda-url`。

## 執行角色與政策（`prod-photo-resources` 匯入）

- 角色 `naver-blog-image-downloader-role-cwz6415f`：路徑 `/service-role/`，信任 `lambda.amazonaws.com`，`MaxSessionDuration` 3600，沒有權限邊界、描述、標籤或內嵌政策。附加兩個客戶受管政策，兩者都只附加在這個角色上：
  1. `AWSLambdaBasicExecutionRole-e6407ae6-50c6-45de-9bdf-2ad32963a3e8`（路徑 `/service-role/`，只有 v1，Lambda 主控台產生）：`logs:CreateLogGroup` 於 `arn:aws:logs:ap-northeast-1:<AccountId>:*`；`logs:CreateLogStream`、`logs:PutLogEvents` 於 `log-group:/aws/lambda/naver-blog-image-downloader:*`。
  2. `naver-blog-downloader-async-policy`（路徑 `/`，預設版本 v13，已有 5 個版本，達到上限）：
     - `S3JobStorage`：`s3:PutObject`、`s3:GetObject` 於 `naver-blog-download-jobs/jobs/*`
     - `S3WhatsNewReadWrite`：`s3:GetObject`、`s3:PutObject` 於 `naver-blog-download-jobs/whatsnew/*`
     - `S3WhatsNewList`：`s3:ListBucket` 於 bucket，條件 `s3:prefix` 符合 `whatsnew/*`
     - `S3PackageStorage`：`s3:PutObject`、`s3:GetObject`、`s3:HeadObject` 於 `naver-blog-download-jobs/packages/*`
     - `LambdaSelfInvoke`：`lambda:InvokeFunction` 只於未帶版本的函式 ARN
- 測試角色使用內嵌政策（路徑 `/`），自呼叫已涵蓋 `:*`，另有 `packages/` 的 `s3:AbortMultipartUpload` 與不帶條件的 `s3:ListBucket`。

受管政策已有 5 個版本：之後以 CloudFormation 更新 `naver-blog-downloader-async-policy`（4.2 加入 `:*`）前，要確認 CloudFormation 能否在版本達上限時建立新版本，必要時先刪除非預設的舊版本。

## S3 bucket `naver-blog-download-jobs`（`prod-photo-resources` 匯入）

| 屬性 | 正式 | 測試 bucket |
| --- | --- | --- |
| 版本控制 | **`Enabled`** | 未啟用 |
| 生命週期 | 只有 `expire-jobs`：`jobs/` 1 天到期；沒有 `packages/` 規則、沒有舊版本到期、沒有中斷上傳清除；`TransitionDefaultMinimumObjectSize: all_storage_classes_128K` | `jobs/`、`packages/` 各 1 天到期，並在 1 天後清除中斷的分段上傳 |
| CORS | 無 | `GET`、`HEAD`，來源為測試 Web 來源，`MaxAgeSeconds: 300` |
| 公開存取封鎖 | 四項皆 `true` | 相同 |
| 加密 | `AES256`，`BucketKeyEnabled: false`，`BlockedEncryptionTypes: [SSE-C]` | 相同 |
| 擁有權 | `BucketOwnerEnforced` | 相同 |
| bucket 政策、標籤、通知、存取 log、網站、加速、物件鎖定、複寫、分層、指標、清單、分析 | 皆無 | 只有 CloudFormation 自動標籤 |

正式 bucket 開啟版本控制，但生命週期沒有舊版本到期：`jobs/` 到期只產生刪除標記，舊版本與 `packages/` 的 ZIP 會一直保留。這是既有狀況，本變更依「如實重現」不調整，另行追蹤。

## 日誌群組 `/aws/lambda/naver-blog-image-downloader`

保留 7 天（測試 14 天），`STANDARD`，沒有 KMS、資料保護或刪除保護。

## ECR repository（`naver-account-bootstrap` 匯入）

| repository | 標籤可變性 | 推送時掃描 | 加密 | repository policy | 生命週期 | 映像數 |
| --- | --- | --- | --- | --- | --- | --- |
| `naver-blog-image-downloader-lambda` | `MUTABLE` | `false` | `AES256` | Lambda 自動產生（見下） | 無 | 64（53 個有標籤） |
| `test-go-agent-photo-parser` | `IMMUTABLE` | `true` | `AES256` | 同上 | 無 | 5 |
| `test-python-photo-parser` | `IMMUTABLE` | `true` | `AES256` | 同上 | 無 | 3 |

三個 repository 的 policy 相同（`Version: 2008-10-17`）：Sid `LambdaECRImageRetrievalPolicy`，principal `lambda.amazonaws.com`，動作 `ecr:BatchGetImage`、`ecr:GetDownloadUrlForLayer`、`ecr:SetRepositoryPolicy`、`ecr:DeleteRepositoryPolicy`、`ecr:GetRepositoryPolicy`，條件 `aws:sourceArn` 符合 `arn:aws:lambda:ap-northeast-1:<AccountId>:function:*`。都沒有標籤。正式映像標籤目前為版號（例如 `1.6.0`、`1.5.1`），另有未帶標籤的映像。套用「保留最近 10 個發版映像」的生命週期後，較舊的映像會被刪除。

## 正式與測試的結構差異

| 項目 | 正式 | 測試 | 建議的模板處理方式（2.2～2.5 實作時確認） |
| --- | --- | --- | --- |
| API CORS | 來源 `*`，方法含 `OPTIONS`，標頭只有 `content-type` | 測試 Web 來源，方法 `POST`，標頭含 `idempotency-key` | 兩個環境都由 API Gateway 處理，值依環境而定 |
| stage 名稱、描述、詳細指標 | `default`、`Created by AWS Lambda`、開啟 | `test`、自訂描述、關閉 | 依環境的 `Mappings` |
| `/api/whatsNew` 路由 | 有 | 無 | 以功能命名的條件 |
| `ANY /naver-blog-image-downloader` 路由 | 有 | 無 | 盤點時待決定；後來決定接管後移除，4.3 已移除（見 design「移除正式環境未使用的公開入口」） |
| `/api/photos/agent` 路由 | 無 | 有 | `AiParserEnabled` |
| 整合 URI 形式 | 函式 ARN | `…/invocations` | 統一用函式 ARN（測試重建時改變） |
| 呼叫權限 | 每條路由一個，`/*/*/<路徑>`，無 `SourceAccount` | 限定 stage、方法、路徑並帶 `SourceAccount` | 匯入時如實重現，之後的收斂另行決定 |
| Function URL 與其兩條權限 | 有 | 無 | 盤點時待決定；後來決定接管後移除，4.3 已移除（見 design「移除正式環境未使用的公開入口」） |
| 角色路徑 | `/service-role/` | `/` | 正式名稱參數與路徑依環境 |
| 角色政策 | 兩個客戶受管政策 | 內嵌政策 | 兩個環境都改用受管政策；測試重建時改變 |
| `CreateLogGroup` 權限 | 有（整個區域） | 無 | 依功能命名的條件 |
| `whatsnew/` 權限 | 有 | 無 | `HasWhatsNewRoute` |
| 測試專用 S3 權限 | 無 | `AbortMultipartUpload`、`ListBucket` | 依功能命名的條件 |
| 自呼叫 `:*` | 無（4.2 加入） | 有 | 匯入後兩個環境相同 |
| Python 環境變數 | `DEBUG_MODE=true` | `AI_IMAGE_HOSTS` | `DEBUG_MODE` 依環境的 `Mappings`；`AI_IMAGE_HOSTS` 依 `AiParserEnabled` |
| 函式描述 | 空字串 | 自訂描述 | 依環境的 `Mappings` |
| 日誌保留 | 7 天 | 14 天 | 依環境的 `Mappings` |
| bucket 版本控制 | 開啟 | 關閉 | 依環境的 `Mappings` |
| 生命週期 | 只有 `jobs/` | `jobs/`、`packages/` 與中斷上傳清除 | 依功能命名的條件 |
| bucket CORS | 無 | 測試 Web 來源 | 依環境 |
| ECR 標籤可變性與掃描 | `MUTABLE`、不掃描 | `IMMUTABLE`、掃描 | 帳戶基礎 stack 的參數或每個 repository 各自寫出 |

## 與 design 假設不同的項目

以下項目推翻或修正了 design 的前提，需要以 `/spectra-ingest` 更新 design、規格與 tasks 後，再進行 2.2 以後的任務（2026-12-02 已完成 ingest，見 tasks.md 的「依 1.2 盤點更新 artifact」）：

1. GitHub OIDC provider 屬於 `xmd-github-cd`，無法依 design 匯入 `naver-account-bootstrap`。
2. 帳戶 Lambda 並行上限為 10，Go 函式的保留並行數 2 無法設定，規格「Test environment deploys on demand」要求的保留並行數無法達成。
3. 正式 API 的 CORS 由 API Gateway 處理，`CorsByApiGateway` 條件的前提不成立。
4. 正式環境另有 `ANY /naver-blog-image-downloader` 路由與公開的 Function URL，design 沒有涵蓋。
5. 正式角色附加兩個受管政策、路徑為 `/service-role/`，design 的參數只涵蓋一個受管政策。
6. 正式 bucket 開啟版本控制，且環境變數有 `DEBUG_MODE`。

## 2.2～2.5 要對齊的屬性

- **2.2 `infra/photo-resources.yaml`**：函式的封裝、架構、記憶體、逾時、`EphemeralStorage`、`LoggingConfig`、空描述與環境變數（含 `DEBUG_MODE`）；Function URL 與其權限（依決定）；角色名稱與 `/service-role/` 路徑、信任政策、`MaxSessionDuration`；兩個受管政策的名稱、路徑與完整動作清單（含 `CreateLogGroup` 與 `s3:HeadObject`）；bucket 的版本控制、生命週期（含 `TransitionDefaultMinimumObjectSize`）、公開存取封鎖、加密（含 `BlockedEncryptionTypes`，需確認 CloudFormation 是否支援）、擁有權；日誌群組保留 7 天。
- **2.3 `infra/api-gateway.yaml`**：API 名稱、描述、CORS、`IpAddressType`；三條正式路由與各自的整合（`AWS_PROXY`、`POST`、`2.0`、30000 毫秒、函式 ARN 形式的 URI）；三個呼叫權限的 `SourceArn` 形式；stage `default` 的 `AutoDeploy`、描述與 `DetailedMetricsEnabled`。
- **2.4 `infra/ai-parser.yaml`**：測試 Go 函式現況為 2048 MB、360 秒、`x86_64`、日誌保留 14 天、環境變數 `AI_IMAGE_HOSTS`、`ANTHROPIC_MODEL`（`claude-sonnet-5-5`）、`ANTHROPIC_SECRET_ARN`、`S3_BUCKET_NAME`；保留並行數依決定。
- **2.5 `infra/account-bootstrap.yaml`**：三個 ECR repository 的標籤可變性、掃描、加密與 repository policy；OIDC provider 依決定；部署角色的信任條件依 `sub` 格式的決定。
