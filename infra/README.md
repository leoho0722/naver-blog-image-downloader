# 測試基礎設施

ECR、Docker Buildx、AWS CLI 與 CloudFormation 命令從 repo 根目錄、同一個具備這些工具並使用核准測試 AWS 身分的 shell 執行。預設可使用主機 shell；若擴充後的 Dev Container 也提供 Docker/Buildx、AWS CLI 與核准測試身分，也可在其中執行。目前 Dev Container 不保證提供 Docker 或 `cfn-lint`。Web build/preview 則在 Dev Container 執行。

測試 stack、ECR repository、secret、Lambda 與 bucket 都要是獨立的測試資源，並位於核准測試 AWS 身分使用的區域。可沿用該身分所在的 AWS 帳號，不需要另外建立帳號；映像 repository 與 CloudFormation stack 必須在同帳號、同區域。不要傳入正式 Lambda ARN、正式 Web origin 或正式 AWS profile。

## 部署順序

依序準備專用測試 ECR 映像與測試 secret、驗證並部署 `test-photo-resources` 基礎 stack，再把基礎 stack 輸出的兩個 Lambda ARN 傳給 `test-api-gateway`。兩個 stack 使用同一個 `TestWebOrigin`；Gateway stage 固定為 `test`。Docker 與 AWS 步驟使用同一個 AWS/Docker shell，讓步驟沿用相同的 region、origin 與映像變數。最後在 Dev Container 取得 Gateway 輸出並執行 Web build/preview。

## 測試 Lambda 與 S3 基礎 stack

### 準備測試帳號、ECR 與 secret

在核准的測試 AWS 身分與目標區域執行，確認目前 AWS 身分；可使用既有帳號，不需要另建 AWS 帳號。不要使用正式身分或正式映像：

```bash
: "${AWS_REGION:?請先設定核准的測試 AWS_REGION}"
aws sts get-caller-identity --region "$AWS_REGION"

AWS_ACCOUNT_ID="$(aws sts get-caller-identity --query Account --output text --region "$AWS_REGION")"
ECR_REGISTRY="${AWS_ACCOUNT_ID}.dkr.ecr.${AWS_REGION}.amazonaws.com"
GO_ECR_REPOSITORY="test-go-agent-photo-parser"
PYTHON_ECR_REPOSITORY="test-python-photo-parser"
IMAGE_TAG="test-$(date -u +%Y%m%dT%H%M%SZ)-$$"

for repository in "$GO_ECR_REPOSITORY" "$PYTHON_ECR_REPOSITORY"; do
  if ! aws ecr describe-repositories \
    --repository-names "$repository" \
    --region "$AWS_REGION" >/dev/null 2>&1; then
    aws ecr create-repository \
      --repository-name "$repository" \
      --image-tag-mutability IMMUTABLE \
      --image-scanning-configuration scanOnPush=true \
      --region "$AWS_REGION"
  fi
done

aws ecr get-login-password --region "$AWS_REGION" \
  | docker login --username AWS --password-stdin "$ECR_REGISTRY"
```

在 Secrets Manager 以核准方式建立測試專用 secret。`test/ai-photo-parser/anthropic` 是建議名稱；若已有備妥的測試 secret，可直接將其 ARN 提供給 `TEST_ANTHROPIC_SECRET_ARN`，不必建立新 secret。SecretString 使用 JSON 格式，頂層欄位名稱為 `ANTHROPIC_API_KEY`。只將實際金鑰存入 Secrets Manager；不要放進 repo、README、CloudFormation 參數或 outputs。

模板只接收 secret 的完整 ARN（含結尾的隨機字尾），金鑰不會出現在 CloudFormation 或 Lambda 函式設定中：

- Go 函式的環境變數只有 `ANTHROPIC_SECRET_ARN`，內容是這個 ARN；沒有 `ANTHROPIC_API_KEY`。
- Go 函式在初始化時，以自己的角色呼叫一次 Secrets Manager `GetSecretValue`，讀取 JSON 欄位 `ANTHROPIC_API_KEY`，只放在該執行環境的記憶體中。讀取最多等待 5 秒；讀不到或內容格式不符，函式會視為解析器設定有誤，AI 提交回 503，已受理的任務改為失敗，紀錄只留下設定錯誤的分類，不含金鑰。
- Go 角色 `GoPhotoParserPolicy` 的 `ReadAnthropicSecret` 只允許對這個 secret ARN 做 `secretsmanager:GetSecretValue`。
- secret 使用 AWS 受管的 `aws/secretsmanager` KMS 金鑰加密時，不需要額外的 KMS 權限。若改用自訂 KMS 金鑰，模板目前沒有包含相關權限，需另外替 Go 角色加上對該金鑰的 `kms:Decrypt`，並確認金鑰政策允許這個角色使用。

在同一個 shell 讀取 secret ARN，並輸入一次供基礎 stack 和 Gateway 共用的實際測試 preview origin：

```bash
TEST_SECRET_NAME="test/ai-photo-parser/anthropic"
if [[ -z "${TEST_ANTHROPIC_SECRET_ARN:-}" ]]; then
  TEST_ANTHROPIC_SECRET_ARN="$(aws secretsmanager describe-secret \
    --secret-id "$TEST_SECRET_NAME" \
    --query ARN \
    --output text \
    --region "$AWS_REGION")"
fi
read -r -p "測試 Web preview origin（不含路徑）：" TEST_WEB_ORIGIN
```

### 建置並上傳固定架構的測試映像

以下 ECR repository 名稱是用途範例，方便辨認測試資源；模板接受任意專用測試 ECR repository 的完整 digest URI，不強制 repository 名稱含 `test`。建置時明確指定 `linux/amd64`，關閉 provenance 與 SBOM，接著以唯一標籤推送。Python 使用既有 `apps/backend/Dockerfile`，函式設定沿用 2048 MB 與 120 秒；Go 使用 `apps/backend-go/Dockerfile`。

```bash
GO_IMAGE_URI_WITH_TAG="${ECR_REGISTRY}/${GO_ECR_REPOSITORY}:${IMAGE_TAG}"
PYTHON_IMAGE_URI_WITH_TAG="${ECR_REGISTRY}/${PYTHON_ECR_REPOSITORY}:${IMAGE_TAG}"

docker buildx build \
  --platform linux/amd64 \
  --provenance=false \
  --sbom=false \
  --tag "$GO_IMAGE_URI_WITH_TAG" \
  --load \
  --file apps/backend-go/Dockerfile \
  apps/backend-go
tar -C apps/backend -cf - Dockerfile requirements.txt src \
  | docker buildx build \
      --platform linux/amd64 \
      --provenance=false \
      --sbom=false \
      --tag "$PYTHON_IMAGE_URI_WITH_TAG" \
      --file Dockerfile \
      --load -

docker push "$GO_IMAGE_URI_WITH_TAG"
docker push "$PYTHON_IMAGE_URI_WITH_TAG"

GO_IMAGE_DIGEST="$(aws ecr describe-images \
  --repository-name "$GO_ECR_REPOSITORY" \
  --image-ids "imageTag=$IMAGE_TAG" \
  --query 'imageDetails[0].imageDigest' \
  --output text \
  --region "$AWS_REGION")"
PYTHON_IMAGE_DIGEST="$(aws ecr describe-images \
  --repository-name "$PYTHON_ECR_REPOSITORY" \
  --image-ids "imageTag=$IMAGE_TAG" \
  --query 'imageDetails[0].imageDigest' \
  --output text \
  --region "$AWS_REGION")"

GO_IMAGE_URI="${ECR_REGISTRY}/${GO_ECR_REPOSITORY}@${GO_IMAGE_DIGEST}"
PYTHON_IMAGE_URI="${ECR_REGISTRY}/${PYTHON_ECR_REPOSITORY}@${PYTHON_IMAGE_DIGEST}"
```

CloudFormation 參數接受任意 repository 路徑的完整 ECR URI，但必須包含 `@sha256:` digest。部署前確認兩個 URI 都位於目前核准測試帳號與 `$AWS_REGION`，且 repository 及映像都是專用測試資源。

### 驗證與部署基礎 stack

`cfn-lint` 不是目前 Dev Container 保證提供的工具。執行 lint 前，請在 AWS/Docker shell 確認已有可用的 `cfn-lint`，或依團隊核准方式先安裝；以下 AWS CLI 驗證則使用同一個具備核准測試身分的 shell。在 repo 根目錄執行模板檢查：

```bash
cfn-lint --regions "$AWS_REGION" infra/test-photo-resources.yaml
aws cloudformation validate-template \
  --template-body file://infra/test-photo-resources.yaml \
  --region "$AWS_REGION"
```

部署前確認 secret ARN 與映像 URI 都是測試資源。`TestAiImageHosts` 預設為 1.3 驗證的 `postfiles.pstatic.net,mblogthumb-phinf.pstatic.net`；兩個函式共用此值。Go parser 最長視窗為 6 分鐘，Lambda timeout 設為 360 秒，並使用 2048 MB；Python 沿用既有 2048 MB 與 120 秒。角色只建立 stack 自己的 logs、Lambda 自呼叫與同一個 bucket 權限；Go 角色另外只加上讀取 `TestAnthropicSecretArn` 這一個 secret 的權限。部署建立 IAM role，因此使用 `CAPABILITY_IAM`，不需 `CAPABILITY_NAMED_IAM`。部署身分必須能建立或更新 IAM role 與它的 inline policy，才能替 Go 角色加上這項 Secrets Manager 權限；權限不足時 stack 建立或更新會失敗：

| 參數 | 用途 |
| --- | --- |
| `GoImageUri` | 同帳號、同區域專用測試 Go ECR image URI，必須帶 `@sha256:` digest；repository 可使用任意名稱。 |
| `PythonImageUri` | 同帳號、同區域專用測試 Python ECR image URI，必須帶 `@sha256:` digest；repository 可使用任意名稱。 |
| `TestAnthropicSecretArn` | 測試專用 Secrets Manager secret 的完整 ARN；模板把它設為 Go 函式的 `ANTHROPIC_SECRET_ARN`，並只授權 Go 角色讀取這個 secret。函式在執行時讀取 JSON 欄位 `ANTHROPIC_API_KEY`。 |
| `TestAnthropicModel` | Go parser 模型識別碼，預設 `claude-sonnet-5-5`。 |
| `TestAiImageHosts` | 共用安全圖片主機清單，固定為 1.3 驗證的兩個主機。 |
| `TestWebOrigin` | 測試 Web preview 的實際 origin，會同時設定 S3 CORS 並傳給 Gateway。 |

```bash
aws cloudformation deploy \
  --stack-name test-photo-resources \
  --template-file infra/test-photo-resources.yaml \
  --capabilities CAPABILITY_IAM \
  --region "$AWS_REGION" \
  --parameter-overrides \
    GoImageUri="$GO_IMAGE_URI" \
    PythonImageUri="$PYTHON_IMAGE_URI" \
    TestAnthropicSecretArn="$TEST_ANTHROPIC_SECRET_ARN" \
    TestAnthropicModel=claude-sonnet-5-5 \
    TestWebOrigin="$TEST_WEB_ORIGIN"
```

基礎 stack 完成後列出 outputs。它們的名稱與 4.1 Gateway 參數相容：

```bash
aws cloudformation describe-stacks \
  --stack-name test-photo-resources \
  --query 'Stacks[0].Outputs[].[OutputKey,OutputValue]' \
  --output table \
  --region "$AWS_REGION"

GO_LAMBDA_ARN="$(aws cloudformation describe-stacks \
  --stack-name test-photo-resources \
  --query "Stacks[0].Outputs[?OutputKey=='GoLambdaArn'].OutputValue | [0]" \
  --output text \
  --region "$AWS_REGION")"
PYTHON_LAMBDA_ARN="$(aws cloudformation describe-stacks \
  --stack-name test-photo-resources \
  --query "Stacks[0].Outputs[?OutputKey=='PythonLambdaArn'].OutputValue | [0]" \
  --output text \
  --region "$AWS_REGION")"
TEST_BUCKET_NAME="$(aws cloudformation describe-stacks \
  --stack-name test-photo-resources \
  --query "Stacks[0].Outputs[?OutputKey=='TestBucketName'].OutputValue | [0]" \
  --output text \
  --region "$AWS_REGION")"
```

### 核對實際基礎資源

先確認兩個函式的名稱、角色、架構、記憶體、timeout、映像 URI 與環境變數。Go 函式只顯示 `ANTHROPIC_SECRET_ARN`（secret 的 ARN，不是金鑰）；查詢只挑選需要的欄位，不輸出整份 Lambda 環境設定：

```bash
aws lambda get-function \
  --function-name "$GO_LAMBDA_ARN" \
  --query '{FunctionName:Configuration.FunctionName,FunctionArn:Configuration.FunctionArn,Role:Configuration.Role,Architectures:Configuration.Architectures,MemorySize:Configuration.MemorySize,Timeout:Configuration.Timeout,ImageUri:Code.ImageUri,S3_BUCKET_NAME:Configuration.Environment.Variables.S3_BUCKET_NAME,AI_IMAGE_HOSTS:Configuration.Environment.Variables.AI_IMAGE_HOSTS,ANTHROPIC_MODEL:Configuration.Environment.Variables.ANTHROPIC_MODEL,ANTHROPIC_SECRET_ARN:Configuration.Environment.Variables.ANTHROPIC_SECRET_ARN}' \
  --output json \
  --region "$AWS_REGION"
aws lambda get-function \
  --function-name "$PYTHON_LAMBDA_ARN" \
  --query '{FunctionName:Configuration.FunctionName,FunctionArn:Configuration.FunctionArn,Role:Configuration.Role,Architectures:Configuration.Architectures,MemorySize:Configuration.MemorySize,Timeout:Configuration.Timeout,ImageUri:Code.ImageUri,S3_BUCKET_NAME:Configuration.Environment.Variables.S3_BUCKET_NAME,AI_IMAGE_HOSTS:Configuration.Environment.Variables.AI_IMAGE_HOSTS}' \
  --output json \
  --region "$AWS_REGION"
```

另外只列出 Go 函式環境變數的名稱（不含值），確認清單有 `ANTHROPIC_SECRET_ARN`，且沒有 `ANTHROPIC_API_KEY`：

```bash
aws lambda get-function-configuration \
  --function-name "$GO_LAMBDA_ARN" \
  --query 'keys(Environment.Variables)' \
  --output json \
  --region "$AWS_REGION"
```

`Role` ARN 可用來取得各自限定的 inline policy；兩份 policy 名稱分別為 `GoPhotoParserPolicy` 和 `PythonPhotoPolicy`。Go 僅讀寫 `jobs/*`，另有 Sid 為 `ReadAnthropicSecret` 的一條 `secretsmanager:GetSecretValue`，資源只有 `TestAnthropicSecretArn` 這一個 secret；Python 讀寫 `jobs/*`、`packages/*` 並可中止 `packages/*` multipart upload，沒有 Secrets Manager 權限。兩者各自對共用 bucket ARN 有 `s3:ListBucket`，使缺少的 job key 回 404；Lambda 自呼叫只允許自己的函式未限定 ARN 與 `:*` ARN。

```bash
GO_ROLE_ARN="$(aws lambda get-function-configuration \
  --function-name "$GO_LAMBDA_ARN" \
  --query Role \
  --output text \
  --region "$AWS_REGION")"
PYTHON_ROLE_ARN="$(aws lambda get-function-configuration \
  --function-name "$PYTHON_LAMBDA_ARN" \
  --query Role \
  --output text \
  --region "$AWS_REGION")"
aws iam get-role-policy \
  --role-name "${GO_ROLE_ARN##*/}" \
  --policy-name GoPhotoParserPolicy \
  --query PolicyDocument \
  --output json
aws iam get-role-policy \
  --role-name "${PYTHON_ROLE_ARN##*/}" \
  --policy-name PythonPhotoPolicy \
  --query PolicyDocument \
  --output json

aws s3api get-public-access-block --bucket "$TEST_BUCKET_NAME" --region "$AWS_REGION"
aws s3api get-bucket-cors --bucket "$TEST_BUCKET_NAME" --region "$AWS_REGION"
aws s3api get-bucket-lifecycle-configuration --bucket "$TEST_BUCKET_NAME" --region "$AWS_REGION"
aws logs describe-log-groups \
  --log-group-name-prefix "/aws/lambda/test-photo-resources-go-photo-parser" \
  --query 'logGroups[].[logGroupName,retentionInDays]' \
  --output table \
  --region "$AWS_REGION"
aws logs describe-log-groups \
  --log-group-name-prefix "/aws/lambda/test-photo-resources-python-photo-parser" \
  --query 'logGroups[].[logGroupName,retentionInDays]' \
  --output table \
  --region "$AWS_REGION"
```

### 輪替 Anthropic 金鑰

輪替時直接為同一個 secret 寫入新版本，不必更換 ARN，也不必重新部署 stack。以下指令先以不顯示的方式讀入新金鑰，避免它留在 shell 歷史紀錄（需要 `jq`）：

```bash
read -r -s -p "新的 Anthropic 金鑰：" NEW_ANTHROPIC_API_KEY; echo
aws secretsmanager put-secret-value \
  --secret-id "$TEST_ANTHROPIC_SECRET_ARN" \
  --secret-string "$(jq -cn --arg key "$NEW_ANTHROPIC_API_KEY" '{ANTHROPIC_API_KEY: $key}')" \
  --region "$AWS_REGION"
unset NEW_ANTHROPIC_API_KEY
```

Go 函式只在初始化時讀取一次，所以新建立的執行環境會讀到新值；已經在執行的環境仍使用記憶體中的舊金鑰，直到 Lambda 回收它。因此確認新值生效前，先不要撤銷舊金鑰。

## 測試 API Gateway

`test-api-gateway.yaml` 建立新的 HTTP API 和固定名稱 `test` 的自動部署 stage，不會匯入或修改正式 API。HTTP API 依路徑分流：Go 處理 AI 提交，Python 處理既有解析、狀態查詢與打包。API 的原生 CORS 設定會回應預檢請求，不需新增 `OPTIONS` route。

部署 Gateway 前，先依任務 4.4 建立 `test-photo-resources` 基礎 stack，並確認其中的兩個 Lambda 與共用 bucket 都是測試資源。基礎 stack 提供 `GoLambdaArn`、`PythonLambdaArn` 和 `TestBucketName` outputs；Gateway 只接收兩個 Lambda ARN，bucket 由基礎 stack 供兩個函式共用。

在 repo 根目錄驗證 Gateway 模板：

```bash
cfn-lint --regions "$AWS_REGION" infra/test-api-gateway.yaml
aws cloudformation validate-template \
  --template-body file://infra/test-api-gateway.yaml \
  --region "$AWS_REGION"
```

### Gateway 參數

| 參數 | 用途 |
| --- | --- |
| `GoLambdaArn` | 任務 4.4 測試基礎 stack 的 Go Lambda ARN，接受未限定 ARN 或 alias ARN。 |
| `PythonLambdaArn` | 任務 4.4 測試基礎 stack 的 Python Lambda ARN，接受未限定 ARN 或 alias ARN。 |
| `TestWebOrigin` | 測試 Web preview 的實際 origin，不含路徑或結尾斜線。遠端來源使用 HTTPS；HTTP 僅接受本機 loopback。 |

CORS 僅允許 `TestWebOrigin`、`POST`、`Content-Type` 和 `Idempotency-Key`。模板不建立 `OPTIONS` route；HTTP API 會使用這項 CORS 設定處理瀏覽器預檢。

### 部署測試 Gateway

先確認任務 4.4 的輸出名稱和值；此基礎 stack 必須先部署完成：

```bash
aws cloudformation describe-stacks \
  --stack-name test-photo-resources \
  --query 'Stacks[0].Outputs[].[OutputKey,OutputValue]' \
  --output table \
  --region "$AWS_REGION"
```

preview 固定使用 4173 port，`TEST_WEB_ORIGIN` 必須和瀏覽器網址的 origin 完全相同，且不含路徑。沿用部署基礎 stack 時輸入的同一個 `$TEST_WEB_ORIGIN`；若在新 shell 執行，先設定成完全相同的值。再取得基礎 stack 的兩個函式 ARN，部署 Gateway 的參數名稱與基礎 stack outputs 相同：

```bash
: "${TEST_WEB_ORIGIN:?請設定與基礎 stack 相同的測試 Web origin}"
GO_LAMBDA_ARN="$(aws cloudformation describe-stacks \
  --stack-name test-photo-resources \
  --query "Stacks[0].Outputs[?OutputKey=='GoLambdaArn'].OutputValue | [0]" \
  --output text \
  --region "$AWS_REGION")"
PYTHON_LAMBDA_ARN="$(aws cloudformation describe-stacks \
  --stack-name test-photo-resources \
  --query "Stacks[0].Outputs[?OutputKey=='PythonLambdaArn'].OutputValue | [0]" \
  --output text \
  --region "$AWS_REGION")"

aws cloudformation deploy \
  --stack-name test-api-gateway \
  --template-file infra/test-api-gateway.yaml \
  --region "$AWS_REGION" \
  --parameter-overrides \
    GoLambdaArn="$GO_LAMBDA_ARN" \
    PythonLambdaArn="$PYTHON_LAMBDA_ARN" \
    TestWebOrigin="$TEST_WEB_ORIGIN"
```

部署前請核對兩個 ARN 都來自 `test-photo-resources`，並且和 Gateway 位於同一測試帳號及區域。若 preview origin 改變，需以新的 `TestWebOrigin` 更新測試 Gateway stack。

### 使用 Gateway 輸出啟動 Web preview

在 AWS/Docker shell 取得 `TestApiBaseUrl` 與 `TestApiStage`。`TestApiBaseUrl` 不含 stage；`TestApiStage` 的值為 `test`。將這兩個非敏感輸出值帶到 Dev Container 的 Web 終端機，再執行 build/preview。Web 的 API client 會把 `VITE_API_BASE_URL` 和 `VITE_API_STAGE` 組合成實際請求網址。

```bash
TEST_API_BASE_URL="$(aws cloudformation describe-stacks \
  --stack-name test-api-gateway \
  --query "Stacks[0].Outputs[?OutputKey=='TestApiBaseUrl'].OutputValue | [0]" \
  --output text \
  --region "$AWS_REGION")"
TEST_API_STAGE="$(aws cloudformation describe-stacks \
  --stack-name test-api-gateway \
  --query "Stacks[0].Outputs[?OutputKey=='TestApiStage'].OutputValue | [0]" \
  --output text \
  --region "$AWS_REGION")"
printf 'TestApiBaseUrl=%s\nTestApiStage=%s\n' "$TEST_API_BASE_URL" "$TEST_API_STAGE"
```

在 Dev Container 的終端機貼入上一步列出的實際輸出值，並確認瀏覽器使用的 preview origin 和部署時的 `TestWebOrigin` 完全相同：

```bash
read -r -p "TestApiBaseUrl：" VITE_API_BASE_URL
read -r -p "TestApiStage：" VITE_API_STAGE
export VITE_API_BASE_URL VITE_API_STAGE
export VITE_ENABLE_AI_PHOTO_PARSER=true
cd apps/web
pnpm build
pnpm preview --host 0.0.0.0 --port 4173 --strictPort
```

Vite 會在 build 時讀取這三個環境變數。開啟 preview 後，確認瀏覽器所見的 origin 與 Gateway 的 `TestWebOrigin` 完全相同。
