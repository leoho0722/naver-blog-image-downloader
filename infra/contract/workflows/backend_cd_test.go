package workflows

import (
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// Backend CD 由兩個檔案組成，這個檔案的測試依下面的分工檢查：
//   - backend-cd.yml 是呼叫端：只有觸發條件 (workflow_run)、workflow 層級的權限與 concurrency、一個帶來源條件的呼叫 job，
//     以及傳入 Python 元件的輸入與 secret。
//   - deploy-component.yml 是被呼叫的 reusable workflow：build、deploy、release 三個 job 與它們的全部步驟都在這裡，
//     Backend Go CD 與 Platform CD (沒有映像) 也呼叫它，所以和元件有關的值 (版號檔、tag 前綴、stack 清單等) 一律由輸入傳入。
//
// 抽出之前 backend-cd.yml 的每一項保護，現在分別由這兩個檔案的測試守住：
// 步驟與 job 的測試檢查 reusable workflow，觸發、來源條件、concurrency、權限與傳入的值的測試檢查呼叫端。

const (
	// backendCDFile 是 Backend CD 呼叫端 workflow 的檔名。
	backendCDFile = "backend-cd.yml"
	// backendDeployWorkflowFile 是被呼叫的 reusable workflow 的檔名，build、deploy、release 三個 job 都在這裡。
	backendDeployWorkflowFile = "deploy-component.yml"
	// backendCDCallJob 是呼叫端 workflow 唯一的 job 名稱，這個 job 以 uses 呼叫 reusable workflow。
	backendCDCallJob = "backend"
	// backendCIFile 是 Backend CI workflow 的檔名，Backend CD 以它的 name 當觸發來源。
	backendCIFile = "backend-ci.yml"
	// backendDeployRoleName 是 GitHub Actions 以 OIDC 取得的正式部署角色名稱。
	backendDeployRoleName = "naver-deploy-prod"
	// backendExecutionRoleName 是 CloudFormation 更新正式 stack 時使用的正式執行角色名稱。
	backendExecutionRoleName = "naver-cfn-exec-prod"
	// backendRepositoryName 是正式 ECR repository 的名稱，呼叫端傳入的 ecr_repository 也是它。
	backendRepositoryName = "naver-blog-image-downloader-lambda"
	// backendRegion 是呼叫端傳入的區域。區域不是機密，而 AWS_REGION 目前只是 production environment 的變數，
	// 呼叫的 job 沒有 environment、讀不到它，所以呼叫端直接寫出這個值。
	backendRegion = "ap-northeast-1"
	// backendAccountIDSecret 是帳號 ID 的 secret 名稱。它只存在 production environment，
	// 三個呼叫端 (Backend CD、Backend Go CD、Platform CD) 都以同名運算式指名傳入，宣告 environment: production 的 deploy job 拿到的是 environment 的值。
	backendAccountIDSecret = "AWS_ACCOUNT_ID"
	// backendAccountIDExpression 是帳號 ID 的運算式，帳號 ID 只存在 production environment 的 secret；
	// 呼叫端傳入 secret 時使用它，deploy job 引用帳號 ID 時也使用它。
	backendAccountIDExpression = "${{ secrets.AWS_ACCOUNT_ID }}"
	// backendRegionExpression 是區域的運算式：區域由呼叫端以輸入傳入，不讀 environment 的變數。
	backendRegionExpression = "${{ inputs.aws_region }}"
	// backendRepositoryURIExpression 是正式 ECR repository URI 的組法：帳號 ID、區域與 repository 名稱。
	backendRepositoryURIExpression = backendAccountIDExpression + ".dkr.ecr." + backendRegionExpression + ".amazonaws.com/${{ env.IMAGE_NAME }}"
	// backendImageTagAssignment 是 build job 組出映像標籤的指令：版號加上 commit 前 12 碼。
	backendImageTagAssignment = "IMAGE_TAG=${VERSION}-${HEAD_SHA:0:12}"
	// backendTagAssignment 是 build job 組出 release tag 名稱的指令：呼叫端傳入的前綴加上版號。
	backendTagAssignment = "TAG=${TAG_PREFIX}${VERSION}"
	// backendImageTagOutput 是 deploy job 取得映像標籤的運算式，標籤由 build job 輸出。
	backendImageTagOutput = "${{ needs.build.outputs.image_tag }}"
	// backendDigestOutput 是 deploy job 取得推送後映像 digest 的運算式。
	backendDigestOutput = "${{ steps.push_image.outputs.digest }}"
	// backendPushStepID 是 deploy job 裡推送映像並輸出 digest 的步驟 id。
	backendPushStepID = "push_image"
	// backendImageParameter 是共用 photo-resources 模板接收映像位置的參數名稱，不在參數檔裡，部署時另外傳入。
	backendImageParameter = "PythonImageUri"
	// backendMainVersionRef 是 origin/main 上版號檔的位置，git show 的參數寫法是 <ref>:<路徑>，路徑來自步驟 env 的 VERSION_FILE。
	backendMainVersionRef = "origin/main:${VERSION_FILE}"
	// backendVersionOutput 是 deploy job 取得這次要部署的版號的運算式，版號由 build job 輸出。
	backendVersionOutput = "${{ needs.build.outputs.version }}"
	// backendSkipClause 是 deploy job 的 if 在四個來源條件之外多的一個條件：版號已發布而略過時，deploy 不執行 (release 依賴 deploy，也跟著略過)。
	backendSkipClause = "needs.build.outputs.skip != 'true'"
	// backendNotSkippedCondition 是「沒有略過」的條件：版號已發布而略過時為 false，build job 的映像步驟只在它成立時執行。
	backendNotSkippedCondition = "steps.version.outputs.skip != 'true'"
	// backendHasImageCondition 是「有映像」的條件：ecr_repository 不是空字串。
	// 驗證輸入的步驟已確認三個映像輸入都填或都不填，所以 ecr_repository 有填就代表有映像；
	// build 與 deploy 兩個 job 的映像步驟都用這個條件，兩個 job 不可能對「有沒有映像」做出不同的判斷。
	backendHasImageCondition = "inputs.ecr_repository != ''"
	// backendSkipStepCondition 是 build job 裡建置、儲存與上傳映像的步驟的 if：
	// 版號已發布而略過時不執行，沒有映像時也不執行 (沒有略過而且有映像才執行)。
	backendSkipStepCondition = backendNotSkippedCondition + " && " + backendHasImageCondition
	// backendSkipReportCondition 是 build job 裡輸出略過說明的步驟，以及略過時提醒 main 版號還沒有 tag 的步驟的 if：只在版號已發布而略過時執行。
	backendSkipReportCondition = "steps.version.outputs.skip == 'true'"
	// backendReportStepName 是 build job 裡「略過時輸出略過說明 (自 tag 以來各路徑有沒有變更)」的步驟名稱。
	backendReportStepName = "Report skipped release"
	// backendWarnStepName 是 build job 裡「略過時，main 宣告的版號還沒有 tag 就輸出 warning」的步驟名稱。
	backendWarnStepName = "Warn if main's version is unreleased"
	// backendReleaseTitle 是 release job 建立 Release 的標題：元件名稱加上版號，元件名稱由呼叫端傳入。
	backendReleaseTitle = "${{ inputs.component_name }} v${{ needs.deploy.outputs.version }}"
	// backendVerifyContentStepName 是 build job 裡「要部署時，部署內容必須等於 origin/main」的步驟名稱，緊接在版號步驟 (Extract version and check release tag) 之後。
	backendVerifyContentStepName = "Verify deployed content matches main"
	// backendVerifyContentAgainStepName 是 deploy job 裡取得 AWS 憑證之前再比對一次部署內容的步驟名稱，緊接在 Verify version is still declared on main 之後。
	backendVerifyContentAgainStepName = "Verify deployed content still matches main"
	// backendWarnContentStepName 是 build job 裡「略過時，部署內容和已發布的 tag 不同就輸出 warning」的步驟名稱，緊接在 Warn if main's version is unreleased 之後。
	backendWarnContentStepName = "Warn if deployed content changed since the release tag"
	// backendVerifyContentBeforeReleaseStepName 是 release job 裡「建立 tag 之前，部署內容必須還是等於 origin/main」的步驟名稱，緊接在 Generate release notes 之後、Create release 之前。
	backendVerifyContentBeforeReleaseStepName = "Verify deployed content still matches main before release"
	// backendGenerateNotesStepName 是 release job 裡產生 Release Notes 的步驟名稱，新的比對步驟排在它之後 (它可能要數分鐘，放在它之後才能把殘留的時間窗縮到最短)。
	backendGenerateNotesStepName = "Generate release notes"
	// backendCreateReleaseStepName 是 release job 裡建立 tag 與 Release 的步驟名稱，新的比對步驟緊接在它的前一步。
	backendCreateReleaseStepName = "Create release"
	// backendContentCheckCondition 是 build job 裡比對部署內容的步驟的 if：版號步驟輸出 skip 是 false (要部署) 時才執行。
	backendContentCheckCondition = "steps.version.outputs.skip == 'false'"
	// backendInputsStepID 是 build job 裡驗證輸入的步驟 (Validate inputs) 的 id：它輸出 deploy_content_paths 給後面的步驟與 job 輸出使用。
	backendInputsStepID = "inputs"
	// backendContentPathsOutput 是驗證輸入的步驟與 build job 的輸出名稱：部署內容，多行，每行一個 git pathspec。
	backendContentPathsOutput = "deploy_content_paths"
	// backendBuildContentPathsExpression 是 build job 的步驟取得部署內容的運算式：取自驗證輸入的步驟的輸出。
	backendBuildContentPathsExpression = "${{ steps.inputs.outputs.deploy_content_paths }}"
	// backendDeployContentPathsExpression 是 deploy job 的步驟取得部署內容的運算式：取自 build job 的輸出。
	backendDeployContentPathsExpression = "${{ needs.build.outputs.deploy_content_paths }}"
	// backendReleaseContentPathsExpression 是 release job 的步驟取得部署內容的運算式：取自 deploy job 的輸出 (deploy job 再轉交 build job 的輸出，release 仍只依賴 deploy)。
	backendReleaseContentPathsExpression = "${{ needs.deploy.outputs.deploy_content_paths }}"
	// backendReleaseVersionExpression 是 release job 的比對步驟取得這次部署的版號的運算式：取自 deploy job 的輸出 version。
	backendReleaseVersionExpression = "${{ needs.deploy.outputs.version }}"
	// backendVersionFileExpression 是步驟取得版號檔路徑的運算式：取自呼叫端傳入的輸入 version_file。
	backendVersionFileExpression = "${{ inputs.version_file }}"
	// backendVersionFormatExpression 是步驟取得版號檔讀取方式的運算式：取自呼叫端傳入的輸入 version_format。
	backendVersionFormatExpression = "${{ inputs.version_format }}"
	// backendRunAttemptOutput 是 deploy job 的輸出名稱：deploy job 部署時是第幾次執行，release 的比對步驟拿它和自己的執行次數比，才分得出同一次執行或只重跑 release。
	backendRunAttemptOutput = "run_attempt"
	// backendRunAttemptExpression 是執行次數的運算式：deploy job 的輸出 run_attempt 取自它，release 的比對步驟自己的 RUN_ATTEMPT 也取自它。
	backendRunAttemptExpression = "${{ github.run_attempt }}"
	// backendDeployRunAttemptExpression 是 release 的比對步驟取得 deploy job 執行次數的運算式：取自 deploy job 的輸出 run_attempt。
	backendDeployRunAttemptExpression = "${{ needs.deploy.outputs.run_attempt }}"
	// backendTagExpression 是略過時的提醒步驟取得已發布 tag 的運算式：取自版號步驟的輸出。
	backendTagExpression = "${{ steps.version.outputs.tag }}"
	// imageSourceExcludePrefix 是 image_source_paths 裡排除一個路徑的前綴 (git pathspec 的排除寫法)。
	imageSourceExcludePrefix = ":(exclude)"
)

// backendCDJobs 是 reusable workflow 依序擁有的三個 job，不多也不少。
var backendCDJobs = []string{"build", "deploy", "release"}

// backendImageInputs 是三個映像相關的輸入：Dockerfile 的路徑、建置目錄與 ECR repository 名稱。
// 三個都是選填 (預設空字串)，必須三個都填 (有映像) 或三個都不填 (沒有映像)。
var backendImageInputs = []string{"dockerfile_path", "build_context", "ecr_repository"}

// backendDeployInputs 是 reusable workflow 的輸入介面：鍵是輸入名稱，值表示是否必填。
// 涵蓋元件名稱、版號檔路徑與讀取方式、tag 前綴、區域、依序更新的 stack 清單、
// Release Notes 路徑、版號已發布時的處理，以及選填的輸入：Dockerfile 與建置目錄、ECR repository (三個映像輸入，都填或都不填)、
// 映像來源 (image_source_paths，有映像時必填、沒有映像時必須留空，由驗證輸入的步驟檢查)
// 與略過時要留意的路徑。Backend Go CD 與其他呼叫端只靠這些輸入呼叫它。
var backendDeployInputs = map[string]bool{
	"component_name":      true,
	"version_file":        true,
	"version_format":      true,
	"tag_prefix":          true,
	"dockerfile_path":     false,
	"build_context":       false,
	"ecr_repository":      false,
	"image_source_paths":  false,
	"aws_region":          true,
	"stacks":              true,
	"release_notes_paths": true,
	"on_tag_exists":       true,
	"skip_notice_paths":   false,
}

// backendSharedParameterFiles 是 photo-resources 模板在正式與測試環境的兩個參數檔，它們變更時都會觸發 Backend CI，也算在後端版本涵蓋的路徑內。
// API Gateway 的參數檔不在這裡，由 Platform CD 部署。
var backendSharedParameterFiles = []string{
	"infra/params/prod-photo-resources.json",
	"infra/params/test-photo-resources.json",
}

// backendSharedTemplates 是 Backend CD 部署的 photo-resources 模板，也是 Backend CI 檢查的模板。
// API Gateway 的模板不在這裡，由 Platform CD 部署、Platform CI 檢查。
var backendSharedTemplates = []string{
	"infra/photo-resources.yaml",
}

// backendSkipNoticePaths 是 Backend CD 版號已發布而略過時，notice 要逐一註明「自該 tag 以來有沒有變更」的三個路徑，順序就是 notice 的順序。
// 它們正是 Backend CD 實際部署的內容：後端程式、photo-resources 模板、photo-resources 的正式參數檔。刻意不含測試環境的參數檔，它由 Deploy Test 或本機部署套用。
// API Gateway 的模板與參數檔不在這裡：它們由 Platform CD 部署，改它們不需要 bump 後端版號。
var backendSkipNoticePaths = []string{
	// apps/backend 是後端 Python 程式的目錄，程式有變更卻沒有 bump 版號，就不會部署。
	"apps/backend",
	// infra/photo-resources.yaml 是 photo-resources stack 的模板，也是 Backend CD 唯一更新的正式 stack 的模板。
	"infra/photo-resources.yaml",
	// infra/params/prod-photo-resources.json 是 photo-resources 正式 stack 的參數檔。
	"infra/params/prod-photo-resources.json",
}

// backendLegacyNames 是舊版 Backend CD 讀取的長期金鑰與 repository secret 名稱，新版 workflow 任何地方都不能再出現。
var backendLegacyNames = []string{
	"AWS_ACCESS_KEY_ID",
	"AWS_SECRET_ACCESS_KEY",
	"AWS_LAMBDA_FUNCTION_NAME",
	"S3_BUCKET_NAME",
	"AWS_ECR_REPOSITORY_URI",
	"aws-access-key-id",
	"aws-secret-access-key",
}

// backendPackageAndScriptTools 是 deploy job 不能執行的程式：套件管理工具、語言執行環境，以及會執行 repo 腳本的 shell 與 make。
var backendPackageAndScriptTools = []string{
	"pip", "pip3", "npm", "npx", "pnpm", "yarn", "corepack", "apt", "apt-get", "brew",
	"go", "uv", "uvx", "poetry", "gem", "bundle", "cargo", "make", "python", "python3",
	"node", "bash", "sh", "source",
}

// backendAllowedDeployActions 是 deploy job 唯一可以呼叫的 action (以 uses 的開頭比對)：
// 取得模板、下載映像、取得 AWS 權限與登入 ECR，沒有任何安裝套件或執行 repo 程式的 action。
var backendAllowedDeployActions = []string{
	"actions/checkout@",
	"actions/download-artifact@",
	"aws-actions/configure-aws-credentials@",
	"aws-actions/amazon-ecr-login@",
}

// backendReleaseSecrets 是 release 撰寫 Release Notes 用的四個金鑰 (lkai 使用：三個 API 金鑰與 Codex 的 access token)，
// 都是選填，只有 release job 讀取；Codex 的 access token 只有在主要供應商沒有回答、而且 fallback 供應商是 codex 時才用得到。
var backendReleaseSecrets = []string{
	"LKAI_ANTHROPIC_API_KEY",
	"LKAI_OPENAI_API_KEY",
	"LKAI_GEMINI_API_KEY",
	"LKAI_CODEX_ACCESS_TOKEN",
}

// backendCallerSecrets 是呼叫端以指名方式傳給 reusable workflow 的 secret，不多也不少：帳號 ID (AWS_ACCOUNT_ID) 加上 release 用的四個金鑰。
// 依 GitHub 文件 (Reuse workflows 的 environment secret 一節)，呼叫端仍須傳入 secret，即使 AWS_ACCOUNT_ID 只存在 production environment 也要以同名運算式指名傳入；
// 宣告 environment: production 的 deploy job 拿到的是 environment 的值。呼叫端沒傳時 secret 會解析為空字串而不報錯。
var backendCallerSecrets = append([]string{backendAccountIDSecret}, backendReleaseSecrets...)

// backendSecretScopes 是 reusable workflow 每個 job 可以引用的 secret 名稱；AWS_ACCOUNT_ID 只有宣告 environment: production 的 deploy job 引用。
var backendSecretScopes = map[string][]string{
	"build":   {},
	"deploy":  {backendAccountIDSecret},
	"release": backendReleaseSecrets,
}

// backendVariableScopes 是 reusable workflow 每個 job 可以讀取的 variable 名稱：三個 job 都不讀取任何 variable。
// 原本 deploy job 讀 production environment 的變數 AWS_REGION，現在區域由呼叫端以輸入傳入 (aws_region)，
// 不依賴被呼叫的 job 是否讀得到 environment 的變數。
var backendVariableScopes = map[string][]string{
	"build":   {},
	"deploy":  {},
	"release": {},
}

// accountIDDigits 比對一段剛好 12 位的數字，長得像 AWS 帳號 ID。
var accountIDDigits = regexp.MustCompile(`\b[0-9]{12}\b`)

// iamARNAccount 比對 IAM ARN 裡的帳號欄位 (arn:aws:iam::<帳號>:)，括號是帳號欄位的內容。
var iamARNAccount = regexp.MustCompile(`arn:aws:iam::([^:]*):`)

// inputReference 比對運算式裡的 inputs.<名稱>，第一個括號是名稱。
var inputReference = regexp.MustCompile(`\binputs\.([A-Za-z0-9_]+)`)

// backendProductionStacks 是 Backend CD 更新的正式 stack，只有 photo-resources 一個，它接收映像參數 (PythonImageUri)。
// photo-storage 與 API Gateway 的 stack 由 Platform CD 更新，不在這裡。
var backendProductionStacks = []productionStack{
	{"prod-photo-resources", "infra/photo-resources.yaml", "infra/params/prod-photo-resources.json", backendImageParameter},
}

// backendImageSourcePaths 是 Backend CD 呼叫端傳入的 image_source_paths (design 的表格)，順序固定：映像建置真正用到的來源，
// 必須和 apps/backend/.dockerignore 放行的檔案一致 (Dockerfile、pyproject.toml、uv.lock 與 src/)，再加上 .dockerignore 本身，日後改 Dockerfile 或 .dockerignore 時要一起改。
var backendImageSourcePaths = []string{
	// Dockerfile 本身
	"apps/backend/Dockerfile",
	// .dockerignore 本身：它決定 src 底下哪些檔案進入建置目錄，只改它也會改變映像內容，所以它也算部署內容
	"apps/backend/.dockerignore",
	// 依賴宣告 (Dockerfile 的 uv sync 依它安裝)
	"apps/backend/pyproject.toml",
	// 依賴的鎖定版本
	"apps/backend/uv.lock",
	// Python 程式碼
	"apps/backend/src",
}

// backendDeployContentPaths 是 Backend CD 的部署內容 (design 的表格)，也就是驗證輸入的步驟輸出的 deploy_content_paths：
// 先是 photo-resources stack 的模板與正式參數檔，再接 backendImageSourcePaths。
var backendDeployContentPaths = slices.Concat([]string{
	// photo-resources 的模板
	"infra/photo-resources.yaml",
	// photo-resources 的正式參數檔
	"infra/params/prod-photo-resources.json",
}, backendImageSourcePaths)

// loadBackendCD 載入 reusable workflow (build、deploy、release 三個 job 都在這裡)，並解析三個 job 的步驟 (回傳的 map 以 job 名稱為鍵)。
func loadBackendCD(t *testing.T) (*contract.Workflow, map[string][]stepView) {
	t.Helper()
	workflow := loadWorkflowFile(t, backendDeployWorkflowFile)
	steps := make(map[string][]stepView, len(backendCDJobs))
	for _, name := range backendCDJobs {
		steps[name] = jobSteps(t, mustJob(t, workflow, name), name)
	}
	return workflow, steps
}

// loadBackendCaller 載入 Backend CD 的呼叫端 workflow (backend-cd.yml)。
func loadBackendCaller(t *testing.T) *contract.Workflow {
	t.Helper()
	return loadWorkflowFile(t, backendCDFile)
}

// backendCallerInputs 回傳呼叫端傳給 reusable workflow 的輸入 (名稱 -> 值)。
func backendCallerInputs(t *testing.T) map[string]string {
	t.Helper()
	job := mustJob(t, loadBackendCaller(t), backendCDCallJob)
	withNode, _ := contract.Lookup(job, "with")
	return stringMap(t, withNode, "job "+backendCDCallJob+" 的 with")
}

// mustStepByID 回傳 job 裡指定 id 的步驟，找不到時讓測試立刻失敗。
func mustStepByID(t *testing.T, steps []stepView, jobName, id string) stepView {
	t.Helper()
	step, ok := findStep(steps, func(candidate stepView) bool { return candidate.ID == id })
	if !ok {
		t.Fatalf("job %s 沒有 id 為 %s 的步驟", jobName, id)
	}
	return step
}

// mustStepByName 回傳 job 裡指定名稱 (name) 的步驟，找不到時讓測試立刻失敗。
func mustStepByName(t *testing.T, steps []stepView, jobName, name string) stepView {
	t.Helper()
	step, ok := findStep(steps, func(candidate stepView) bool { return candidate.Name == name })
	if !ok {
		t.Fatalf("job %s 沒有名稱為 %q 的步驟", jobName, name)
	}
	return step
}

// sourceClauses 回傳 job 的 if 條件切出的條件，去掉「版號已發布而略過」的條件 (backendSkipClause)：
// 剩下的就是要和 concurrency.group 比對的來源條件。
func sourceClauses(expression string) []string {
	return slices.DeleteFunc(conditionClauses(expression), func(clause string) bool {
		return clause == backendSkipClause
	})
}

// TestBackendCDTriggerAndWorkflowSettings 確認 Backend CD 的呼叫端只由 Backend CI 完成後觸發 (workflow_run)，
// workflow 層級不授予任何權限 (permissions: {})，concurrency 設在 workflow 層級而且不取消進行中的 run，
// 並且只有呼叫 reusable workflow 的一個 job (任何新增的 job 都要補上來源條件與測試)。
func TestBackendCDTriggerAndWorkflowSettings(t *testing.T) {
	workflow := loadBackendCaller(t)
	ci := loadWorkflowFile(t, backendCIFile)
	ciName, ok := textAt(ci.Document, "name")
	if !ok {
		t.Fatalf("%s 沒有 name，Backend CD 無法對照觸發來源", backendCIFile)
	}

	triggers, ok := workflow.Triggers()
	if !ok {
		t.Fatalf("%s 沒有 on 觸發設定", backendCDFile)
	}
	if keys := mappingKeys(triggers); !slices.Equal(keys, []string{"workflow_run"}) {
		t.Errorf("Backend CD 只能由 workflow_run 觸發，實際的觸發事件是 %q", keys)
	}
	workflowsNode, _ := contract.Lookup(triggers, "workflow_run", "workflows")
	if got := stringList(t, workflowsNode, "on.workflow_run.workflows"); !slices.Equal(got, []string{ciName}) {
		t.Errorf("Backend CD 必須只由 %q 觸發，實際是 %q", ciName, got)
	}
	typesNode, _ := contract.Lookup(triggers, "workflow_run", "types")
	if got := stringList(t, typesNode, "on.workflow_run.types"); !slices.Equal(got, []string{"completed"}) {
		t.Errorf("on.workflow_run.types 必須是 [completed]，實際是 %q", got)
	}
	branchesNode, _ := contract.Lookup(triggers, "workflow_run", "branches")
	if got := stringList(t, branchesNode, "on.workflow_run.branches"); !slices.Equal(got, []string{"main"}) {
		t.Errorf("on.workflow_run.branches 必須是 [main]，實際是 %q", got)
	}

	grants, present := permissionsOf(t, workflow.Document, backendCDFile)
	if !present || len(grants) != 0 {
		t.Errorf("workflow 層級的 permissions 必須是 {} (不授予任何權限)，實際是 %v (有寫 permissions：%v)", grants, present)
	}

	group, ok := textAt(workflow.Document, "concurrency", "group")
	if !ok || strings.TrimSpace(group) == "" {
		t.Errorf("workflow 層級必須有 concurrency.group，才能把整個 run 序列化")
	}
	if cancel, ok := textAt(workflow.Document, "concurrency", "cancel-in-progress"); !ok || cancel != "false" {
		t.Errorf("concurrency.cancel-in-progress 必須是 false (不取消進行中的部署)，實際是 %q (有設定：%v)", cancel, ok)
	}

	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("取得 job 清單失敗：%v", err)
	}
	if !slices.Equal(names, []string{backendCDCallJob}) {
		t.Errorf("Backend CD 呼叫端的 job 必須只有 %q (呼叫 reusable workflow)，實際是 %q", backendCDCallJob, names)
	}
	for _, name := range names {
		if _, has := contract.Lookup(mustJob(t, workflow, name), "concurrency"); has {
			t.Errorf("job %s 不能有自己的 concurrency：序列化要以整個 run 為單位，設在 workflow 層級", name)
		}
	}
}

// TestDeployComponentWorkflowIsOnlyCallable 確認被呼叫的 reusable workflow 只能由 workflow_call 觸發 (任何事件都不會直接執行它)，
// workflow 層級不授予任何權限 (permissions: {})，沒有自己的 concurrency (workflow 層級與 job 層級都沒有：
// 序列化只由呼叫端 workflow 層級的 concurrency 負責，兩邊都設會互相卡死)，
// 所有輸入的型別都是字串 (workflow_call 的輸入只能是字串、數字或布林)，
// 而且只有 build、deploy、release 三個 job (任何新增的 job 都要補上來源條件與測試)。
func TestDeployComponentWorkflowIsOnlyCallable(t *testing.T) {
	workflow, _ := loadBackendCD(t)

	triggers, ok := workflow.Triggers()
	if !ok {
		t.Fatalf("%s 沒有 on 觸發設定", backendDeployWorkflowFile)
	}
	if keys := mappingKeys(triggers); !slices.Equal(keys, []string{"workflow_call"}) {
		t.Errorf("reusable workflow 只能由 workflow_call 觸發，實際的觸發事件是 %q", keys)
	}

	grants, present := permissionsOf(t, workflow.Document, backendDeployWorkflowFile)
	if !present || len(grants) != 0 {
		t.Errorf("reusable workflow 層級的 permissions 必須是 {} (各 job 自己宣告需要的權限)，實際是 %v (有寫 permissions：%v)", grants, present)
	}
	if _, has := contract.Lookup(workflow.Document, "concurrency"); has {
		t.Errorf("reusable workflow 不能有 workflow 層級的 concurrency：序列化由呼叫端負責，兩邊都設會互相卡死")
	}

	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("取得 job 清單失敗：%v", err)
	}
	if !slices.Equal(names, backendCDJobs) {
		t.Errorf("reusable workflow 的 job 必須依序是 %q，實際是 %q", backendCDJobs, names)
	}
	for _, name := range names {
		if _, has := contract.Lookup(mustJob(t, workflow, name), "concurrency"); has {
			t.Errorf("job %s 不能有自己的 concurrency：序列化要以整個 run 為單位，設在呼叫端 workflow 層級", name)
		}
	}

	inputs := workflowCallDeclarations(workflow, "inputs")
	for _, name := range slices.Sorted(maps.Keys(inputs)) {
		if inputs[name].Type != "string" {
			t.Errorf("輸入 %s 的 type 必須是 string，實際是 %q", name, inputs[name].Type)
		}
	}
}

// TestDeployComponentWorkflowInterface 確認 reusable workflow 宣告的輸入就是 backendDeployInputs 列出的那些，必填與選填也相同：
// 元件名稱、版號檔路徑與讀取方式、tag 前綴、區域、依序更新的 stack 清單、
// Release Notes 路徑、版號已發布時的處理是必填，Dockerfile 與建置目錄、ECR repository (三個映像輸入)、略過說明路徑是選填 (有預設值)。
// 輸入多了、少了或必填條件變了，所有呼叫端都要跟著改，所以要讓測試失敗。
// 三個映像輸入的預設值與其他細節由 TestDeployComponentWorkflowImageInputsAreOptional 檢查。
func TestDeployComponentWorkflowInterface(t *testing.T) {
	workflow, _ := loadBackendCD(t)
	inputs := workflowCallDeclarations(workflow, "inputs")

	if got, want := slices.Sorted(maps.Keys(inputs)), slices.Sorted(maps.Keys(backendDeployInputs)); !slices.Equal(got, want) {
		t.Errorf("reusable workflow 的輸入必須是 %q，實際是 %q", want, got)
	}
	for _, name := range slices.Sorted(maps.Keys(backendDeployInputs)) {
		declaration, ok := inputs[name]
		if !ok {
			continue
		}
		if declaration.Required != backendDeployInputs[name] {
			t.Errorf("輸入 %s 是否必填：預期 %v，實際 %v", name, backendDeployInputs[name], declaration.Required)
		}
		if !declaration.Required && !declaration.HasDefault {
			t.Errorf("選填的輸入 %s 必須有預設值 (default)", name)
		}
	}
}

// spectra-scenario: delivery-pipelines / Release a platform version
// TestDeployComponentWorkflowImageInputsAreOptional 確認三個映像輸入 (dockerfile_path、build_context、ecr_repository) 都是選填的字串，
// 預設值是空字串 (空字串就代表沒有填)：沒有映像的發版線 (例如只更新 CloudFormation 模板的平台發版線) 可以一個都不傳，
// 它們在 workflow 層級的 env (DOCKERFILE_PATH、BUILD_CONTEXT、IMAGE_NAME) 仍然取自這三個輸入，沒有映像時是空字串。
// 其他輸入的必填與選填由 TestDeployComponentWorkflowInterface 檢查，三個映像輸入「都填或都不填」由 TestDeployComponentWorkflowRequiresAllOrNoImageInputs 檢查。
func TestDeployComponentWorkflowImageInputsAreOptional(t *testing.T) {
	workflow, _ := loadBackendCD(t)
	inputs := workflowCallDeclarations(workflow, "inputs")
	for _, name := range backendImageInputs {
		declaration, ok := inputs[name]
		if !ok {
			t.Errorf("reusable workflow 必須宣告輸入 %s", name)
			continue
		}
		if declaration.Required {
			t.Errorf("輸入 %s 必須是選填 (required: false)：沒有映像的發版線不會傳它", name)
		}
		if declaration.Type != "string" {
			t.Errorf("輸入 %s 的 type 必須是 string，實際是 %q", name, declaration.Type)
		}
		if got, has := textAt(workflow.Document, "on", "workflow_call", "inputs", name, "default"); !has || got != "" {
			t.Errorf("輸入 %s 的預設值必須是空字串 (default: \"\")，空字串代表沒有填，實際是 %q (有預設值：%v)", name, got, has)
		}
	}

	// workflow 層級的 env 取自這三個輸入；沒有映像時它們是空字串
	for envName, wantInput := range map[string]string{
		"IMAGE_NAME":      "ecr_repository",
		"DOCKERFILE_PATH": "dockerfile_path",
		"BUILD_CONTEXT":   "build_context",
	} {
		want := "${{ inputs." + wantInput + " }}"
		if got, _ := textAt(workflow.Document, "env", envName); got != want {
			t.Errorf("workflow 的 %s 必須取自輸入 %s (%s)，實際是 %q", envName, wantInput, want, got)
		}
	}
}

// requireCallerPassesSecrets 確認呼叫端 workflow 的 jobName 這個呼叫 job 以指名方式傳入 secret (不是 inherit)：
// secrets 的鍵剛好是 backendCallerSecrets (帳號 ID 加四個 LKAI_*)，不多也不少，每個值都是同名的 ${{ secrets.<名稱> }}；
// 而且整份呼叫端 workflow 引用的 secret 名稱也只有這五個，secrets 以外的地方不引用任何 secret。
// 呼叫端沒傳 secret 時，被呼叫的 workflow 讀到的是空字串而不是錯誤，所以這個檢查不能省。
func requireCallerPassesSecrets(t *testing.T, caller *contract.Workflow, jobName string) {
	t.Helper()
	secretsNode, has := contract.Lookup(mustJob(t, caller, jobName), "secrets")
	if !has {
		t.Errorf("%s 的 job %s 必須以指名方式傳入 secret %q，實際沒有 secrets", caller.Path, jobName, backendCallerSecrets)
		return
	}
	passed := stringMap(t, secretsNode, caller.Path+" 的 job "+jobName+" 的 secrets")
	if got, want := slices.Sorted(maps.Keys(passed)), slices.Sorted(slices.Values(backendCallerSecrets)); !slices.Equal(got, want) {
		t.Errorf("%s 的 job %s 必須以指名方式傳入的 secret 剛好是 %q，實際是 %q", caller.Path, jobName, want, got)
	}
	for _, name := range backendCallerSecrets {
		if want := "${{ secrets." + name + " }}"; passed[name] != want {
			t.Errorf("%s 的 job %s 傳入的 secret %s 必須是同名運算式 %s，實際是 %q", caller.Path, jobName, name, want, redactDigits(passed[name]))
		}
	}
	if got, want := referencedNames(secretReference, allTexts(caller.Document)), slices.Sorted(slices.Values(backendCallerSecrets)); !slices.Equal(got, want) {
		t.Errorf("%s 只能在傳入 secret 的地方引用 %q，實際引用了 %q", caller.Path, want, got)
	}
}

// TestDeployComponentWorkflowDeclaresSecrets 確認 reusable workflow 在 on.workflow_call.secrets 宣告 AWS_ACCOUNT_ID 為必填
// (required: true)：呼叫端沒傳入時，secret 會解析為空字串而不是錯誤，必填才能讓沒傳的呼叫端在被呼叫的 workflow 一開始就失敗；
// required: true 只檢查呼叫端有沒有傳入、不檢查值，值是否正確由 deploy job 的檢查步驟負責 (見 TestBackendCDChecksAccountIDSecret)。
// 另外宣告 release 撰寫 Release Notes 用的四個金鑰 (三個 API 金鑰與 Codex 的 access token，選填，沒有金鑰時 Release Notes 改用 commit 記錄，不能讓發版失敗)，沒有其他 secret。
func TestDeployComponentWorkflowDeclaresSecrets(t *testing.T) {
	workflow, _ := loadBackendCD(t)
	secrets := workflowCallDeclarations(workflow, "secrets")

	if account, ok := secrets[backendAccountIDSecret]; !ok || !account.Required {
		t.Errorf("%s 必須宣告為必填的 secret (required: true)：呼叫端沒傳入時 secret 會是空字串而不報錯，實際是 %+v (有宣告：%v)", backendAccountIDSecret, account, ok)
	}
	for _, name := range backendReleaseSecrets {
		declaration, ok := secrets[name]
		if !ok {
			t.Errorf("reusable workflow 必須宣告 secret %s：release job 要用它撰寫 Release Notes", name)
		} else if declaration.Required {
			t.Errorf("secret %s 必須是選填：沒有金鑰時 Release Notes 改用 commit 記錄，不能讓發版失敗", name)
		}
	}
	if got, want := slices.Sorted(maps.Keys(secrets)), slices.Sorted(slices.Values(backendCallerSecrets)); !slices.Equal(got, want) {
		t.Errorf("reusable workflow 宣告的 secret 必須是 %q，實際是 %q", want, got)
	}
}

// TestBackendCDAccountIDComesFromProductionEnvironment 確認帳號 ID 由 production environment 提供，而且呼叫端確實傳入：
//   - reusable workflow 把 AWS_ACCOUNT_ID 宣告為必填，而且只有宣告 environment: production 的 job 引用 secrets.AWS_ACCOUNT_ID
//     (沒有宣告 environment 的 job 拿不到 environment 的值，只會得到空字串)，至少有一個 job 引用它 (deploy)。
//   - Backend CD、Backend Go CD 與 Platform CD 三個呼叫端都以指名方式傳入，secrets 的鍵剛好是 AWS_ACCOUNT_ID 加四個 LKAI_*，值都是同名運算式，不使用 inherit
//     (依 GitHub 文件，呼叫端仍須傳入，即使 secret 只存在 environment 也可以指名傳入)；呼叫的 job 本身不能宣告 environment。
func TestBackendCDAccountIDComesFromProductionEnvironment(t *testing.T) {
	workflow, _ := loadBackendCD(t)
	if account, ok := workflowCallDeclarations(workflow, "secrets")[backendAccountIDSecret]; !ok || !account.Required {
		t.Errorf("%s 必須宣告為必填的 secret (required: true)，否則呼叫端沒傳入時 secret 會是空字串而不報錯，實際是 %+v (有宣告：%v)", backendAccountIDSecret, account, ok)
	}

	referencing := 0
	for _, jobName := range backendCDJobs {
		job := mustJob(t, workflow, jobName)
		if !slices.Contains(referencedNames(secretReference, allTexts(job)), backendAccountIDSecret) {
			continue
		}
		referencing++
		if environment, has := textAt(job, "environment"); !has || environment != "production" {
			t.Errorf("job %s 引用了 secrets.%s，就必須宣告 environment: production (只有宣告 environment 的 job 才拿得到 environment 的值)，實際是 %q (有宣告：%v)", jobName, backendAccountIDSecret, environment, has)
		}
	}
	if referencing == 0 {
		t.Errorf("reusable workflow 沒有任何 job 引用 secrets.%s，檢查等於沒有做", backendAccountIDSecret)
	}

	// callers 是三個呼叫端 workflow 與各自的呼叫 job 名稱，三個都必須傳入帳號 ID
	callers := []struct {
		// workflow 是呼叫端 workflow。
		workflow *contract.Workflow
		// jobName 是呼叫端 workflow 唯一的呼叫 job 名稱。
		jobName string
	}{
		{loadBackendCaller(t), backendCDCallJob},
		{loadBackendGoCaller(t), backendGoCDCallJob},
		{loadPlatformCaller(t), platformCDCallJob},
	}
	for _, caller := range callers {
		requireCallerPassesSecrets(t, caller.workflow, caller.jobName)
		if _, has := contract.Lookup(mustJob(t, caller.workflow, caller.jobName), "environment"); has {
			t.Errorf("%s 的呼叫 job %s 不能宣告 environment：environment 要在被呼叫的 workflow 的 deploy job 宣告", caller.workflow.Path, caller.jobName)
		}
	}
}

// TestBackendCDCallsReusableWorkflow 確認呼叫端的 job 以 ./.github/workflows/deploy-component.yml 呼叫 reusable workflow，
// 而且只是呼叫 (沒有 runs-on、steps 與 environment)；傳入的輸入都是 reusable workflow 宣告過的，必填的輸入都有傳；
// secret 以指名的方式逐一傳入 (不是 inherit)，鍵剛好是 AWS_ACCOUNT_ID 加 release 用的四個 LKAI_* 金鑰，每個都是同名的 ${{ secrets.<名稱> }}
// (帳號 ID 只存在 production environment，仍須由呼叫端傳入，見 TestBackendCDAccountIDComesFromProductionEnvironment)。
func TestBackendCDCallsReusableWorkflow(t *testing.T) {
	caller := loadBackendCaller(t)
	reusable, _ := loadBackendCD(t)
	requireReusableCall(t, caller, backendCDCallJob, backendDeployWorkflowFile, reusable)
	requireCallerPassesSecrets(t, caller, backendCDCallJob)
}

// spectra-scenario: backend-ai-photo-parser / Keep Python and Go releases independent
// TestBackendCDCallerPassesPythonInputs 確認呼叫端以輸入傳給 reusable workflow 的 Python 元件設定：
// 元件名稱 Backend (Release 標題是 Backend v<版號>)、版號檔是 apps/backend/pyproject.toml 並以 pyproject 方式讀取、tag 前綴 backend-v、
// Dockerfile 與建置目錄在 apps/backend、正式 ECR repository、區域，
// 只更新正式的 prod-photo-resources 與它的正式參數檔 (它接收 PythonImageUri)，API Gateway 不在這裡；
// 版號檔、Dockerfile 與建置目錄也都真的存在。
// 版號已發布時的處理由 TestBackendCDSkipsPublishedVersion 檢查。
func TestBackendCDCallerPassesPythonInputs(t *testing.T) {
	inputs := backendCallerInputs(t)

	want := map[string]string{
		"component_name":  "Backend",
		"version_file":    "apps/backend/pyproject.toml",
		"version_format":  "pyproject",
		"tag_prefix":      "backend-v",
		"dockerfile_path": "apps/backend/Dockerfile",
		"build_context":   "apps/backend",
		"ecr_repository":  backendRepositoryName,
		"aws_region":      backendRegion,
	}
	for _, name := range slices.Sorted(maps.Keys(want)) {
		if got := inputs[name]; got != want[name] {
			t.Errorf("呼叫端傳入的輸入 %s 必須是 %q，實際是 %q", name, want[name], got)
		}
	}

	stacks, problems := parseStackLines(inputs["stacks"])
	for _, problem := range problems {
		t.Errorf("呼叫端傳入的 stacks 不符規定：%s", problem)
	}
	if !slices.Equal(stacks, backendProductionStacks) {
		t.Errorf("呼叫端只能更新 %v (只有 photo-resources 一個 stack，它接收映像)，實際傳入的是 %v", backendProductionStacks, stacks)
	}

	for _, path := range []string{want["version_file"], want["dockerfile_path"], want["build_context"]} {
		fullPath, err := contract.RepoPath(path)
		if err != nil {
			t.Fatalf("找不到 repo 根目錄：%v", err)
		}
		if _, err := os.Stat(fullPath); err != nil {
			t.Errorf("呼叫端傳入的路徑 %s 不存在：%v", path, err)
		}
	}
}

// spectra-scenario: backend-ai-photo-parser / Keep Python and Go releases independent
// TestBackendCDLeavesAPIGatewayToPlatformCD 確認 Backend CD 的 stacks、release_notes_paths、skip_notice_paths 三個輸入都不提到 api-gateway：
// API Gateway 的模板與正式參數檔已改由 Platform CD (platform-cd.yml，版號檔 infra/platform/VERSION) 部署，
// 留在 Backend CD 的清單裡，會誤導成「要 bump Python 的版號才會部署 API Gateway」，Python 發版線也不該再碰它。
// 三個輸入的每一行都檢查，任何一行含 api-gateway (不分大小寫) 都會失敗。
func TestBackendCDLeavesAPIGatewayToPlatformCD(t *testing.T) {
	inputs := backendCallerInputs(t)
	for _, name := range []string{"stacks", "release_notes_paths", "skip_notice_paths"} {
		lines := inputLines(inputs[name])
		if len(lines) == 0 {
			t.Errorf("呼叫端缺少輸入 %s，這項檢查等於沒有做", name)
		}
		for _, line := range lines {
			if strings.Contains(strings.ToLower(line), "api-gateway") {
				t.Errorf("Backend CD 的 %s 不能含 api-gateway (%q)：API Gateway 已改由 Platform CD (platform-cd.yml，版號檔 infra/platform/VERSION) 部署，Python 發版線不再管它", name, line)
			}
		}
	}
}

// spectra-scenario: delivery-pipelines / Skip an unchanged backend version
// spectra-scenario: delivery-pipelines / Merge a contract-only change without a version bump
// TestBackendCDSkipsPublishedVersion 確認 Backend CD 呼叫端的「版號已發布時略過」設定 (不是失敗)：
// 呼叫端傳入 on_tag_exists: skip，所以版號已發布時 workflow 仍然成功，不會讓 main 出現紅色結果；
// 略過時 notice 逐一註明的 skip_notice_paths 依序剛好是 backendSkipNoticePaths (Backend CD 實際部署的三個路徑)，
// 每個路徑也都在 release_notes_paths 內，而且不含測試環境的參數檔 (test-photo-resources.json)。
// 略過時 workflow 的步驟接線 (哪些步驟不執行、說明步驟怎麼取用路徑) 由 TestBackendCDReservesSkipForExistingTag 檢查。
func TestBackendCDSkipsPublishedVersion(t *testing.T) {
	inputs := backendCallerInputs(t)
	if got := inputs["on_tag_exists"]; got != "skip" {
		t.Errorf("Backend CD 傳入的 on_tag_exists 必須是 skip：版號已發布時略過並以 notice 列出未部署的變更，不是失敗，實際是 %q", got)
	}

	// 略過說明逐一檢查的路徑：必須依序剛好是 backendSkipNoticePaths (Backend CD 實際部署的三個路徑)，多一個、少一個或順序不同都會失敗
	noticePaths := inputLines(inputs["skip_notice_paths"])
	if !slices.Equal(noticePaths, backendSkipNoticePaths) {
		t.Errorf("呼叫端傳入的 skip_notice_paths 必須依序剛好是 %q (Backend CD 實際部署的三個路徑)，實際是 %q", backendSkipNoticePaths, noticePaths)
	}
	// 每個略過說明留意的路徑也必須在 Release Notes 的路徑內：部署之後它的變更要進入 Release Notes
	releaseNotesPaths := inputLines(inputs["release_notes_paths"])
	for _, path := range noticePaths {
		if !slices.Contains(releaseNotesPaths, path) {
			t.Errorf("略過說明留意的路徑 %s 也必須在 release_notes_paths 內 (%q)：部署之後它的變更要進入 Release Notes", path, releaseNotesPaths)
		}
	}
	// 測試環境的參數檔不能出現在略過說明裡：它由 Deploy Test 或本機部署套用，bump 後端版號也不會部署它
	if slices.Contains(noticePaths, "infra/params/test-photo-resources.json") {
		t.Errorf("skip_notice_paths 不能含測試環境的參數檔 infra/params/test-photo-resources.json：它由 Deploy Test 或本機部署套用，bump 後端版號也不會部署它")
	}
}

// TestBackendCDConcurrencyGroupSeparatesSkippedRuns 確認呼叫端 workflow 層級的 concurrency.group 把不合格的 run 放進各自獨立的 group：
// concurrency 在 job 的 if 判斷之前就生效，如果 fork 的 PR、手動觸發的 Backend CI 或 main 上失敗的 Backend CI (呼叫的 job 都會被略過)
// 也進入共用的 backend-cd group，就會取代正在等待的合法部署。
// 所以 group 必須依來源條件決定：合格的 run 用字面值 backend-cd，不合格的 run 用帶 github.run_id 的 format(...) 各自一組；
// 而且 group 裡的來源條件必須和呼叫端 job 的 if，以及 reusable workflow 三個 job 的 if 是同一組 (順序可以不同；
// deploy 另外多一個「版號已發布而略過」的條件，不算來源條件)。
func TestBackendCDConcurrencyGroupSeparatesSkippedRuns(t *testing.T) {
	caller := loadBackendCaller(t)
	reusable, _ := loadBackendCD(t)
	group, ok := textAt(caller.Document, "concurrency", "group")
	if !ok {
		t.Fatalf("workflow 層級必須有 concurrency.group")
	}

	for _, problem := range backendCDGroupProblems(group, mainPushSourceClauses) {
		t.Errorf("%s", problem)
	}

	// 和每個 job 的 if 比對：group 的條件改了、job 的 if 沒跟著改 (或相反)，合格與不合格的判斷就會不一致
	clauses, _ := backendCDGroupClauses(group)
	if clauses == nil {
		return
	}
	targets := []struct {
		// workflow 是 job 所在的 workflow。
		workflow *contract.Workflow
		// jobName 是 job 的名稱。
		jobName string
	}{
		{caller, backendCDCallJob},
		{reusable, "build"},
		{reusable, "deploy"},
		{reusable, "release"},
	}
	for _, target := range targets {
		expression, has := textAt(mustJob(t, target.workflow, target.jobName), "if")
		if !has {
			t.Errorf("%s 的 job %s 沒有 if 條件，無法和 concurrency.group 的來源條件比對", target.workflow.Path, target.jobName)
			continue
		}
		jobClauses := sourceClauses(expression)
		if !slices.Equal(slices.Sorted(slices.Values(clauses)), slices.Sorted(slices.Values(jobClauses))) {
			t.Errorf("concurrency.group 的來源條件 %q 必須和 %s 的 job %s 的 if 條件 %q 是同一組 (順序不拘)", clauses, target.workflow.Path, target.jobName, jobClauses)
		}
	}
}

// 以下是 concurrency.group 運算式的比對規則。
const (
	// backendCDQualifiedGroup 是合格的 run (符合來源條件) 在 concurrency.group 運算式裡使用的 group 字面值，所有合格的 run 共用它。
	backendCDQualifiedGroup = "'backend-cd'"
	// backendCDSkippedGroupFormat 是不合格的 run 的 group 要使用的運算式開頭：format(...) 帶上 github.run_id，
	// 讓每個不合格的 run 各自一組。
	backendCDSkippedGroupFormat = "format("
)

// backendCDGroupClauses 把 Backend CD 的 concurrency.group 的運算式拆開，回傳「合格條件」切出的條件清單與寫法上的問題；
// 合格的 run 使用的 group 是 backendCDQualifiedGroup，拆解規則見 cdGroupClauses。
func backendCDGroupClauses(expression string) (clauses []string, problems []string) {
	return cdGroupClauses(expression, backendCDQualifiedGroup)
}

// cdGroupClauses 把 CD 呼叫端 workflow 的 concurrency.group 的運算式拆開，回傳「合格條件」切出的條件清單與寫法上的問題。
// 預期的形式是 ${{ (條件 && 條件 ...) && '<合格的 group>' || format('<合格的 group>-skipped-{0}', github.run_id) }} (括號可有可無，
// 空白與換行不拘)：以最外層的 || 分成「合格時」與「不合格時」兩段，合格時那段最後的 && 之後必須是 qualifiedGroup (帶單引號的字面值，
// 例如 'backend-cd' 或 'backend-go-cd')，不合格時那段必須是帶 github.run_id 的 format(...)，而且不能再用 qualifiedGroup。
// 運算式的形式根本不對而無法拆開時，clauses 是 nil。Backend CD 與 Backend Go CD 都以這個函式檢查，兩邊只差合格的 group 名稱。
func cdGroupClauses(expression, qualifiedGroup string) (clauses []string, problems []string) {
	body := strings.TrimSpace(expression)
	body, wrapped := strings.CutPrefix(body, "${{")
	body, wrappedEnd := strings.CutSuffix(body, "}}")
	if !wrapped || !wrappedEnd {
		return nil, []string{fmt.Sprintf("concurrency.group 必須是以 ${{ }} 包住的運算式，固定寫成字串會讓不合格的 run 也進入同一組，取代等待中的合法部署，實際是 %q", expression)}
	}
	body = strings.Join(strings.Fields(body), " ")

	parts := strings.Split(body, " || ")
	if len(parts) != 2 {
		return nil, []string{fmt.Sprintf("concurrency.group 必須是「合格條件 && %s || 不合格時的 group」，以一個 || 分成兩段 (合格條件裡不能有 ||)，實際是 %q", qualifiedGroup, body)}
	}
	qualified, skipped := parts[0], parts[1]
	split := strings.LastIndex(qualified, " && ")
	if split < 0 {
		return nil, []string{fmt.Sprintf("concurrency.group 的合格那一段必須是「合格條件 && %s」，實際是 %q", qualifiedGroup, qualified)}
	}
	condition, group := qualified[:split], qualified[split+len(" && "):]
	if group != qualifiedGroup {
		problems = append(problems, fmt.Sprintf("符合來源條件的 run 必須使用字面值 %s 當 group，實際是 %q", qualifiedGroup, group))
	}
	if strings.HasPrefix(condition, "(") && strings.HasSuffix(condition, ")") {
		condition = condition[1 : len(condition)-1]
	}
	if !strings.HasPrefix(skipped, backendCDSkippedGroupFormat) || !strings.Contains(skipped, "github.run_id") {
		problems = append(problems, fmt.Sprintf("不符合來源條件的 run 必須使用帶 github.run_id 的 format(...) 當 group，才會各自一組、不取代任何 run，實際是 %q", skipped))
	}
	if strings.Contains(skipped, qualifiedGroup) {
		problems = append(problems, fmt.Sprintf("不符合來源條件的 run 不能使用 %s：它們會進入合法部署的 group 並取代等待中的部署，實際是 %q", qualifiedGroup, skipped))
	}
	return conditionClauses(condition), problems
}

// backendCDGroupProblems 檢查 Backend CD 的 concurrency.group 的運算式 (形式見 cdGroupClauses)，
// 並確認合格條件切出的條件，和 want 是同一組 (順序可以不同)；回傳所有不符規定的地方，空清單代表全部符合。
func backendCDGroupProblems(expression string, want []string) []string {
	return cdGroupProblems(expression, backendCDQualifiedGroup, want)
}

// cdGroupProblems 檢查 CD 呼叫端的 concurrency.group 的運算式 (形式見 cdGroupClauses，合格的 group 是 qualifiedGroup)，
// 並確認合格條件切出的條件，和 want 是同一組 (順序可以不同)；回傳所有不符規定的地方，空清單代表全部符合。
func cdGroupProblems(expression, qualifiedGroup string, want []string) []string {
	clauses, problems := cdGroupClauses(expression, qualifiedGroup)
	if clauses != nil && !slices.Equal(slices.Sorted(slices.Values(clauses)), slices.Sorted(slices.Values(want))) {
		problems = append(problems, fmt.Sprintf("concurrency.group 的合格條件必須是 %q (順序不拘)，實際是 %q", want, clauses))
	}
	return problems
}

// backendCDGroupCase 是 TestBackendCDGroupProblems 的一個 concurrency.group 運算式與預期結果。
type backendCDGroupCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// expression 是要檢查的 concurrency.group 運算式。
	expression string
	// wantValid 表示這個運算式是否應該完全符合規定 (沒有任何問題)。
	wantValid bool
}

// TestBackendCDGroupProblems 確認 concurrency.group 運算式的比對規則：
// 合格時用字面值 backend-cd、不合格時用帶 github.run_id 的 format(...)、來源條件是 mainPushSourceClauses 那四個 (順序與括號不拘) 才通過；
// 固定字串、少一個條件、多一個條件、不合格時沒有 run_id 或也用 backend-cd、合格時用別的 group，或條件裡有 || 都不通過。
func TestBackendCDGroupProblems(t *testing.T) {
	conditions := strings.Join(mainPushSourceClauses, " && ")
	reversed := slices.Clone(mainPushSourceClauses)
	slices.Reverse(reversed)
	const skipped = "format('backend-cd-skipped-{0}', github.run_id)"

	cases := []backendCDGroupCase{
		{"單行、有括號", "${{ (" + conditions + ") && 'backend-cd' || " + skipped + " }}", true},
		{"多行與多餘的空白", "  ${{\n  (" + strings.Join(mainPushSourceClauses, " &&\n    ") + ")\n  && 'backend-cd'\n  || " + skipped + " }}\n", true},
		{"沒有括號、條件順序顛倒", "${{ " + strings.Join(reversed, " && ") + " && 'backend-cd' || " + skipped + " }}", true},
		{"固定字串", "backend-cd", false},
		{"固定字串包在運算式裡", "${{ 'backend-cd' }}", false},
		{"少一個條件", "${{ (" + strings.Join(mainPushSourceClauses[1:], " && ") + ") && 'backend-cd' || " + skipped + " }}", false},
		{"多一個條件", "${{ (" + conditions + " && github.actor == 'someone') && 'backend-cd' || " + skipped + " }}", false},
		{"不合格時沒有 run_id", "${{ (" + conditions + ") && 'backend-cd' || format('backend-cd-skipped-{0}', github.run_number) }}", false},
		{"不合格時也用 backend-cd", "${{ (" + conditions + ") && 'backend-cd' || 'backend-cd' }}", false},
		{"合格時用別的 group", "${{ (" + conditions + ") && 'backend-cd-other' || " + skipped + " }}", false},
		{"條件裡有 ||", "${{ (" + conditions + " || github.event_name == 'push') && 'backend-cd' || " + skipped + " }}", false},
		{"沒有不合格時的 group", "${{ (" + conditions + ") && 'backend-cd' }}", false},
	}
	for _, c := range cases {
		problems := backendCDGroupProblems(c.expression, mainPushSourceClauses)
		if c.wantValid && len(problems) != 0 {
			t.Errorf("案例「%s」應該完全符合規定，但有問題：%q", c.name, problems)
		}
		if !c.wantValid && len(problems) == 0 {
			t.Errorf("案例「%s」不符合規定，卻沒有被判定失敗：%q", c.name, c.expression)
		}
	}
}

// spectra-scenario: delivery-pipelines / Ignore a fork pull request that passes CI
// TestBackendCDOnlyRunsForMainPushes 確認呼叫端的 job 與 reusable workflow 的每個 job 都帶四個來源條件
// (CI 成功、push 觸發、來自本 repo、分支是 main)，並且 reusable workflow 的每個 job 在 checkout 觸發的 commit 後，先確認它位於 origin/main。
// release 以外的 job 還必須不保存 checkout 的憑證 (release 要用憑證把 tag 推回 GitHub)。
func TestBackendCDOnlyRunsForMainPushes(t *testing.T) {
	caller := loadBackendCaller(t)
	t.Run("呼叫端", func(t *testing.T) {
		requireMainPushConditions(t, caller, backendCDCallJob)
	})

	workflow, steps := loadBackendCD(t)
	for _, jobName := range backendCDJobs {
		t.Run(jobName, func(t *testing.T) {
			requireMainPushConditions(t, workflow, jobName)
			requireMainCommitVerified(t, jobName, steps[jobName], jobName != "release")
		})
	}
}

// spectra-scenario: infrastructure-environments / Build images without deployment credentials
// TestBackendCDSplitsPermissionsByJob 確認 reusable workflow 三個 job 的權限逐層分開：
// build 只有 contents: read，deploy 只有 id-token: write 與 contents: read，release 只有 contents: write；
// 呼叫端的 job 授予的正好是三者的最大權限 (contents: write 與 id-token: write)：權限只能沿呼叫鏈維持或縮小，少了會讓被呼叫的 job 無法啟動，多了就是多授權；
// build 沒有 environment、secret、variable 與任何 AWS 指令，也不呼叫取得 AWS 權限的 action。
func TestBackendCDSplitsPermissionsByJob(t *testing.T) {
	workflow, steps := loadBackendCD(t)
	want := map[string]map[string]string{
		"build":   {"contents": "read"},
		"deploy":  {"id-token": "write", "contents": "read"},
		"release": {"contents": "write"},
	}
	// union 是三個 job 權限的最大值 (同一個權限有 write 就取 write)
	union := map[string]string{}
	for _, jobName := range backendCDJobs {
		grants, present := permissionsOf(t, mustJob(t, workflow, jobName), jobName)
		if !present {
			t.Errorf("job %s 沒有宣告 permissions，會沿用預設權限", jobName)
			continue
		}
		if !maps.Equal(grants, want[jobName]) {
			t.Errorf("job %s 的 permissions 必須是 %v，實際是 %v", jobName, want[jobName], grants)
		}
		for name, level := range grants {
			if level == "write" || union[name] == "" {
				union[name] = level
			}
		}
	}

	callerGrants, present := permissionsOf(t, mustJob(t, loadBackendCaller(t), backendCDCallJob), backendCDCallJob)
	if !present || !maps.Equal(callerGrants, union) {
		t.Errorf("呼叫端 job 的 permissions 必須正好是被呼叫的三個 job 的最大權限 %v，實際是 %v (有寫 permissions：%v)", union, callerGrants, present)
	}

	build := mustJob(t, workflow, "build")
	if _, has := contract.Lookup(build, "environment"); has {
		t.Errorf("build job 不能宣告 environment：只有 deploy job 使用 production environment")
	}
	for _, text := range allTexts(build) {
		if strings.Contains(text, "secrets.") || strings.Contains(text, "vars.") {
			t.Errorf("build job 不能讀取 secret 或 variable，但出現了 %q", redactDigits(text))
		}
	}
	for _, step := range steps["build"] {
		if strings.HasPrefix(step.Uses, "aws-actions/") {
			t.Errorf("build job 不能呼叫 %s：建置過程不能有 AWS 權限", step.Uses)
		}
		for _, command := range shellCommands(step.Run) {
			if command[0] == "aws" || (len(command) > 1 && command[0] == "docker" && (command[1] == "push" || command[1] == "login")) {
				t.Errorf("build job 不能執行 %q：建置過程不推送映像、不連 AWS", command)
			}
		}
	}
}

// spectra-scenario: infrastructure-environments / Build images without deployment credentials
// TestBackendCDDeployJobRunsNoRepositoryCode 確認持有 id-token 的 deploy job 不安裝套件、不執行該 commit 的腳本：
// 只呼叫白名單內的 action，指令裡沒有套件管理工具、語言執行環境、shell 或 ./ 開頭的程式，也不建置映像，
// 只載入 build job 建好的映像 (docker load)。
func TestBackendCDDeployJobRunsNoRepositoryCode(t *testing.T) {
	_, steps := loadBackendCD(t)
	for _, step := range steps["deploy"] {
		if step.Uses != "" && !slices.ContainsFunc(backendAllowedDeployActions, func(prefix string) bool {
			return strings.HasPrefix(step.Uses, prefix)
		}) {
			t.Errorf("deploy job 的步驟 %q 呼叫了 %s，不在允許的 action 清單 %q 內", step.Name, step.Uses, backendAllowedDeployActions)
		}
		for _, command := range shellCommands(step.Run) {
			for _, token := range command {
				if slices.Contains(backendPackageAndScriptTools, token) || strings.HasPrefix(token, "./") {
					t.Errorf("deploy job 的步驟 %q 執行了 %q：持有 id-token 的 job 不能安裝套件或執行該 commit 的腳本", step.Name, command)
				}
			}
			if len(command) > 1 && command[0] == "docker" && strings.HasPrefix(command[1], "build") {
				t.Errorf("deploy job 的步驟 %q 建置映像 (%q)：映像只能在沒有 AWS 權限的 build job 建置", step.Name, command)
			}
		}
	}

	loadStep, ok := findStep(steps["deploy"], func(step stepView) bool {
		return len(findCommands(step.Run, "docker", "load")) > 0
	})
	if !ok {
		t.Fatalf("deploy job 必須以 docker load 載入 build job 建好的映像")
	}
	download, ok := findStep(steps["deploy"], func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "actions/download-artifact@")
	})
	if !ok || download.Index >= loadStep.Index {
		t.Errorf("deploy job 必須先下載 build job 上傳的映像 artifact，再 docker load")
	}
	if download.With["name"] != "component-image" {
		t.Errorf("deploy job 下載的 artifact 必須和 build job 上傳的同名 (component-image)，實際是 %q", download.With["name"])
	}
}

// TestBackendCDDeployJobDockerCommandsAreAllowlisted 確認持有 id-token 的 deploy job 裡，所有 docker 指令都在白名單內：
// 只能 docker load (載入 build job 建好的映像)、docker image inspect (確認映像存在)、docker tag 與 docker push (推送到正式 ECR)，
// docker login 若有出現也可以；docker run、exec、create、compose 等會執行容器或建置映像的指令一律不行。
// 容器裡的程式能讀到 runner 的 AWS 憑證，所以持有 OIDC 權限的 job 不能執行它們 (比對規則與其他寫法見 requireDockerAllowlist)。
func TestBackendCDDeployJobDockerCommandsAreAllowlisted(t *testing.T) {
	_, steps := loadBackendCD(t)
	requireDockerAllowlist(t, "deploy", steps["deploy"])
}

// spectra-scenario: infrastructure-environments / Build images without deployment credentials
// TestBackendCDBuildJobBuildsAndSavesImage 確認 build job 建置單一 manifest 的 linux/amd64 映像
// (關閉 provenance 與 SBOM)，Dockerfile 與建置目錄來自呼叫端傳入的輸入，
// 以 docker save 存成檔案後上傳為只保存 1 天的 artifact，且不推送映像。
func TestBackendCDBuildJobBuildsAndSavesImage(t *testing.T) {
	workflow, steps := loadBackendCD(t)
	if arch, _ := textAt(workflow.Document, "env", "IMAGE_ARCH"); arch != "linux/amd64" {
		t.Errorf("workflow 的 IMAGE_ARCH 必須是 linux/amd64 (Lambda 函式的架構)，實際是 %q", arch)
	}
	if got, _ := textAt(workflow.Document, "env", "DOCKERFILE_PATH"); got != "${{ inputs.dockerfile_path }}" {
		t.Errorf("workflow 的 DOCKERFILE_PATH 必須取自輸入 dockerfile_path，實際是 %q", got)
	}
	if got, _ := textAt(workflow.Document, "env", "BUILD_CONTEXT"); got != "${{ inputs.build_context }}" {
		t.Errorf("workflow 的 BUILD_CONTEXT 必須取自輸入 build_context，實際是 %q", got)
	}

	buildStep, ok := findStep(steps["build"], func(step stepView) bool {
		return len(findCommands(step.Run, "docker", "build")) > 0
	})
	if !ok {
		t.Fatalf("build job 必須以 docker build 建置映像")
	}
	command := findCommands(buildStep.Run, "docker", "build")[0]
	for _, flag := range []string{"--provenance=false", "--sbom=false"} {
		if !slices.Contains(command, flag) {
			t.Errorf("docker build 必須帶 %s：Lambda 不接受 manifest list，實際的指令是 %q", flag, command)
		}
	}
	if platform, found := flagValues(command, "--platform"); !found || !slices.Equal(platform, []string{"$IMAGE_ARCH"}) {
		t.Errorf("docker build 必須以 --platform \"$IMAGE_ARCH\" 指定架構，實際是 %q", platform)
	}
	if dockerfile, found := flagValues(command, "-f"); !found || len(dockerfile) == 0 || dockerfile[0] != "$DOCKERFILE_PATH" {
		t.Errorf("docker build 必須以 -f \"$DOCKERFILE_PATH\" 指定呼叫端傳入的 Dockerfile，實際是 %q", dockerfile)
	}
	if command[len(command)-1] != "$BUILD_CONTEXT" {
		t.Errorf("docker build 的最後一個參數必須是呼叫端傳入的建置目錄 \"$BUILD_CONTEXT\"，實際是 %q", command[len(command)-1])
	}

	saveStep, ok := findStep(steps["build"], func(step stepView) bool {
		return len(findCommands(step.Run, "docker", "save")) > 0
	})
	if !ok || saveStep.Index <= buildStep.Index {
		t.Fatalf("build job 必須在 docker build 之後以 docker save 存成檔案")
	}
	upload, ok := findStep(steps["build"], func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "actions/upload-artifact@")
	})
	if !ok || upload.Index <= saveStep.Index {
		t.Fatalf("build job 必須在 docker save 之後以 actions/upload-artifact 上傳映像檔")
	}
	if upload.With["retention-days"] != "1" {
		t.Errorf("映像 artifact 只在 build 與 deploy 之間傳遞，retention-days 必須是 1，實際是 %q", upload.With["retention-days"])
	}
	if upload.With["name"] != "component-image" {
		t.Errorf("映像 artifact 的名稱必須是 component-image (deploy job 以同名下載)，實際是 %q", upload.With["name"])
	}
}

// spectra-scenario: infrastructure-environments / Deploy production with the production role
// TestBackendCDAssumesProductionRoleThroughOIDC 確認只有 deploy job 取得 AWS 權限，且是以 OIDC 擔任正式部署角色：
// 使用 production environment，角色 ARN 以 AWS_ACCOUNT_ID 組成，區域取自呼叫端傳入的輸入 (aws_region)，遮蔽帳號 ID，沒有任何長期金鑰輸入，
// 並且所有 AWS 與 docker push 指令都在取得權限之後。
func TestBackendCDAssumesProductionRoleThroughOIDC(t *testing.T) {
	workflow, steps := loadBackendCD(t)

	for _, jobName := range backendCDJobs {
		environment, has := textAt(mustJob(t, workflow, jobName), "environment")
		switch {
		case jobName == "deploy" && (!has || environment != "production"):
			t.Errorf("deploy job 必須宣告 environment: production，實際是 %q (有宣告：%v)", environment, has)
		case jobName != "deploy" && has:
			t.Errorf("job %s 不能宣告 environment (%s)：只有 deploy job 使用 production environment", jobName, environment)
		}
	}

	configureCount := 0
	for _, jobName := range backendCDJobs {
		for _, step := range steps[jobName] {
			if !strings.HasPrefix(step.Uses, "aws-actions/configure-aws-credentials@") {
				continue
			}
			configureCount++
			if jobName != "deploy" {
				t.Errorf("job %s 呼叫了 configure-aws-credentials：只有 deploy job 可以取得 AWS 權限", jobName)
			}
		}
	}
	if configureCount != 1 {
		t.Errorf("整個 workflow 必須剛好呼叫一次 configure-aws-credentials，實際有 %d 次", configureCount)
	}

	configure, ok := findStep(steps["deploy"], func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "aws-actions/configure-aws-credentials@")
	})
	if !ok {
		t.Fatalf("deploy job 必須以 configure-aws-credentials 取得 AWS 權限")
	}
	wantRole := "arn:aws:iam::" + backendAccountIDExpression + ":role/" + backendDeployRoleName
	if configure.With["role-to-assume"] != wantRole {
		t.Errorf("role-to-assume 必須是 %s，實際是 %q", wantRole, redactDigits(configure.With["role-to-assume"]))
	}
	if configure.With["aws-region"] != backendRegionExpression {
		t.Errorf("aws-region 必須是 %s，實際是 %q", backendRegionExpression, configure.With["aws-region"])
	}
	if configure.With["mask-aws-account-id"] != "true" {
		t.Errorf("mask-aws-account-id 必須是 true (遮蔽 log 裡的帳號 ID)，實際是 %q", configure.With["mask-aws-account-id"])
	}
	for _, input := range []string{"aws-access-key-id", "aws-secret-access-key", "aws-session-token"} {
		if _, has := configure.With[input]; has {
			t.Errorf("configure-aws-credentials 不能傳入長期金鑰輸入 %s，只能以 OIDC 擔任角色", input)
		}
	}

	for _, step := range steps["deploy"] {
		usesAWS := strings.HasPrefix(step.Uses, "aws-actions/amazon-ecr-login@") ||
			len(findCommands(step.Run, "aws")) > 0 ||
			len(findCommands(step.Run, "docker", "push")) > 0
		// aws 指令可能接在 $( 後面，findCommands 已經以 $( 切開，所以這裡也能看到
		if usesAWS && step.Index <= configure.Index {
			t.Errorf("步驟 %q 使用 AWS，必須在 configure-aws-credentials (第 %d 個步驟) 之後", step.Name, configure.Index+1)
		}
	}
}

// TestBackendCDChecksAccountIDSecret 確認 deploy job 在取得 AWS 憑證之前，先檢查它取得的 AWS_ACCOUNT_ID 是 12 位數字：
// 呼叫端沒有傳入，或 production environment 沒有設定這個 secret 時它會是空字串而不是錯誤 (required: true 只檢查呼叫端有沒有傳入，不檢查值)，
// 不檢查的話角色 ARN 不完整，錯誤很難看出原因。
// 檢查失敗時 exit 1，而且訊息同時說明「呼叫端沒有傳入」與「production environment 沒有設定或內容不正確」兩種原因，不印出帳號 ID。
func TestBackendCDChecksAccountIDSecret(t *testing.T) {
	_, steps := loadBackendCD(t)
	check, ok := findStep(steps["deploy"], func(step stepView) bool {
		return step.Env["AWS_ACCOUNT_ID"] == backendAccountIDExpression
	})
	if !ok {
		t.Fatalf("deploy job 必須有步驟以 env 傳入 AWS_ACCOUNT_ID=%s 並檢查它的格式", backendAccountIDExpression)
	}
	configure, ok := findStep(steps["deploy"], func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "aws-actions/configure-aws-credentials@")
	})
	if !ok || check.Index >= configure.Index {
		t.Errorf("檢查帳號 ID 的步驟 (第 %d 個) 必須在取得 AWS 憑證之前", check.Index+1)
	}
	if commandIndex(check.Run, "[[", "$AWS_ACCOUNT_ID", "=~") < 0 {
		t.Errorf("檢查帳號 ID 的步驟必須以 [[ \"$AWS_ACCOUNT_ID\" =~ ... ]] 比對格式")
	}
	if commandIndex(check.Run, "exit", "1") < 0 {
		t.Errorf("帳號 ID 格式不符時，檢查帳號 ID 的步驟必須 exit 1")
	}
	if commandIndex(check.Run, "true") >= 0 || commandIndex(check.Run, ":") >= 0 {
		t.Errorf("檢查帳號 ID 的步驟不能以 || true 之類的寫法放行")
	}
	for _, command := range findCommands(check.Run, "echo") {
		for _, token := range command {
			if strings.Contains(token, "$AWS_ACCOUNT_ID") || strings.Contains(token, "${AWS_ACCOUNT_ID") {
				t.Errorf("檢查帳號 ID 的步驟不能把帳號 ID 印出來，但指令 %q 展開了它", command)
			}
		}
	}
	// 錯誤訊息要讓人分得出兩種原因：呼叫端沒有傳入 (值為空)，以及 production environment 沒有設定或內容不正確
	for _, reason := range []string{"呼叫端沒有傳入", "production environment 沒有設定"} {
		if !strings.Contains(check.Run, reason) {
			t.Errorf("檢查帳號 ID 的步驟的錯誤訊息必須說明可能的原因「%s」", reason)
		}
	}
}

// TestBackendCDNamesMatchAccountTemplate 確認 workflow 使用的部署角色、執行角色與 ECR repository 名稱，
// 和帳戶基礎模板與它的參數檔定義的一致 (改名時 workflow 會跟著失敗，而不是到部署時才發現)；
// ECR repository 由呼叫端以 ecr_repository 傳入，reusable workflow 以它當映像名稱與推送的 repository。
func TestBackendCDNamesMatchAccountTemplate(t *testing.T) {
	workflow, steps := loadBackendCD(t)

	templatePath, err := contract.RepoPath("infra", "account-bootstrap.yaml")
	if err != nil {
		t.Fatalf("找不到帳戶基礎模板：%v", err)
	}
	template, err := contract.LoadTemplate(templatePath)
	if err != nil {
		t.Fatalf("載入帳戶基礎模板失敗：%v", err)
	}
	for logicalID, want := range map[string]string{
		"ProdDeployRole":    backendDeployRoleName,
		"ProdExecutionRole": backendExecutionRoleName,
	} {
		resource, ok := template.Resources[logicalID]
		if !ok {
			t.Errorf("帳戶基礎模板沒有資源 %s", logicalID)
			continue
		}
		if got, _ := textAt(resource.Properties, "RoleName"); got != want {
			t.Errorf("帳戶基礎模板的 %s 角色名稱是 %q，workflow 使用的是 %q", logicalID, got, want)
		}
	}

	parametersPath, err := contract.RepoPath("infra", "params", "naver-account-bootstrap.json")
	if err != nil {
		t.Fatalf("找不到帳戶基礎模板的參數檔：%v", err)
	}
	parameters, err := contract.LoadParameterFile(parametersPath)
	if err != nil {
		t.Fatalf("讀取帳戶基礎模板的參數檔失敗：%v", err)
	}
	if got := parameters["ProdEcrRepositoryName"]; got != backendRepositoryName {
		t.Errorf("帳戶基礎模板的正式 ECR repository 是 %q，workflow 使用的是 %q", got, backendRepositoryName)
	}
	if got, _ := textAt(workflow.Document, "env", "IMAGE_NAME"); got != "${{ inputs.ecr_repository }}" {
		t.Errorf("workflow 的 IMAGE_NAME 必須取自輸入 ecr_repository (也就是正式 ECR repository 的名稱)，實際是 %q", got)
	}
	if got := backendCallerInputs(t)["ecr_repository"]; got != backendRepositoryName {
		t.Errorf("呼叫端傳入的 ecr_repository 必須是正式 ECR repository %q，實際是 %q", backendRepositoryName, got)
	}

	wantRole := "arn:aws:iam::" + backendAccountIDExpression + ":role/" + backendExecutionRoleName
	for _, deploy := range cloudFormationDeploys(steps["deploy"]) {
		roles, _ := flagValues(deploy.Tokens, "--role-arn")
		if len(roles) != 1 {
			t.Errorf("步驟 %q 的 aws cloudformation deploy 必須剛好有一個 --role-arn，實際是 %q", deploy.Step.Name, redactAll(roles))
			continue
		}
		if got, ok := resolveVariable(roles[0], deploy.Step.Env); !ok || got != wantRole {
			t.Errorf("步驟 %q 的 --role-arn 必須是正式執行角色 %s，實際是 %q", deploy.Step.Name, wantRole, redactDigits(got))
		}
	}
}

// spectra-scenario: delivery-pipelines / Deploy a fix that kept the same version
// TestBackendCDImageTagAndDigest 確認映像標籤是「版號-commit 前 12 碼」(同一版號的不同 commit 不會得到同一個標籤)，
// 推送前先查同一標籤是否已存在 (已存在才沿用它的 digest，只有「找不到映像」才推送，其他錯誤讓 job 失敗)，
// 而且之後更新 stack 用的是推送步驟輸出的 digest。
func TestBackendCDImageTagAndDigest(t *testing.T) {
	workflow, steps := loadBackendCD(t)

	version := mustStepByID(t, steps["build"], "build", "version")
	if version.Env["HEAD_SHA"] != headSHAExpression {
		t.Errorf("組映像標籤的步驟必須以 env 傳入 HEAD_SHA=%s，實際是 %q", headSHAExpression, version.Env["HEAD_SHA"])
	}
	if commandIndex(version.Run, backendImageTagAssignment) < 0 {
		t.Errorf("build job 必須以 %s 組出映像標籤 (版號加上 commit 前 12 碼)", backendImageTagAssignment)
	}
	hasTagOutput := slices.ContainsFunc(findCommands(version.Run, "echo"), func(command []string) bool {
		return slices.Contains(command, "image_tag=${IMAGE_TAG}")
	})
	if !hasTagOutput {
		t.Errorf("build job 必須把映像標籤寫成步驟輸出 image_tag")
	}
	if got, _ := textAt(mustJob(t, workflow, "build"), "outputs", "image_tag"); got != "${{ steps.version.outputs.image_tag }}" {
		t.Errorf("build job 的輸出 image_tag 必須取自版號步驟，實際是 %q", got)
	}

	buildStep, ok := findStep(steps["build"], func(step stepView) bool {
		return len(findCommands(step.Run, "docker", "build")) > 0
	})
	if !ok {
		t.Fatalf("build job 沒有 docker build 步驟")
	}
	if buildStep.Env["IMAGE_TAG"] != "${{ steps.version.outputs.image_tag }}" {
		t.Errorf("docker build 的 IMAGE_TAG 必須取自版號步驟的輸出，實際是 %q", buildStep.Env["IMAGE_TAG"])
	}
	if tag, found := flagValues(findCommands(buildStep.Run, "docker", "build")[0], "-t"); !found || !slices.Equal(tag, []string{"${IMAGE_NAME}:${IMAGE_TAG}"}) {
		t.Errorf("docker build 必須以 -t \"${IMAGE_NAME}:${IMAGE_TAG}\" 標記映像，實際是 %q", tag)
	}

	push := mustStepByID(t, steps["deploy"], "deploy", backendPushStepID)
	if push.Env["IMAGE_TAG"] != backendImageTagOutput {
		t.Errorf("推送步驟的 IMAGE_TAG 必須取自 build job 的輸出 %s，實際是 %q", backendImageTagOutput, push.Env["IMAGE_TAG"])
	}
	if push.Env["REPOSITORY_URI"] != backendRepositoryURIExpression {
		t.Errorf("推送步驟的 REPOSITORY_URI 必須由帳號 ID、區域與 repository 名稱組成：%s，實際是 %q", backendRepositoryURIExpression, redactDigits(push.Env["REPOSITORY_URI"]))
	}

	lookups := findCommands(push.Run, "aws", "ecr", "describe-images")
	if len(lookups) != 2 {
		t.Fatalf("推送步驟必須在推送前查一次、推送後取一次 digest (兩次 aws ecr describe-images)，實際有 %d 次", len(lookups))
	}
	if ids, _ := flagValues(lookups[0], "--image-ids"); !slices.Equal(ids, []string{"imageTag=${IMAGE_TAG}"}) {
		t.Errorf("推送前必須以映像標籤查詢 ECR (--image-ids \"imageTag=${IMAGE_TAG}\")，實際是 %q", ids)
	}
	lookupIndex := commandIndex(push.Run, "aws", "ecr", "describe-images")
	pushIndex := commandIndex(push.Run, "docker", "push")
	tagIndex := commandIndex(push.Run, "docker", "tag")
	if lookupIndex < 0 || pushIndex < 0 || tagIndex < 0 || lookupIndex > tagIndex || tagIndex > pushIndex {
		t.Errorf("推送步驟必須先查詢標籤是否存在 (位置 %d)，再 docker tag (位置 %d) 與 docker push (位置 %d)", lookupIndex, tagIndex, pushIndex)
	}
	notFound := slices.ContainsFunc(findCommands(push.Run, "grep"), func(command []string) bool {
		return slices.Contains(command, "ImageNotFoundException")
	})
	if !notFound {
		t.Errorf("推送步驟只能在 ECR 回報 ImageNotFoundException 時推送新映像，其他查詢錯誤必須讓 job 失敗")
	}
	if pushes := findCommands(push.Run, "docker", "push"); len(pushes) != 1 || !slices.Equal(pushes[0], []string{"docker", "push", "${REPOSITORY_URI}:${IMAGE_TAG}"}) {
		t.Errorf("推送步驟必須只推送一個 ${REPOSITORY_URI}:${IMAGE_TAG}，實際是 %s", redactCommands(pushes))
	}
	hasDigestOutput := slices.ContainsFunc(findCommands(push.Run, "echo"), func(command []string) bool {
		return slices.Contains(command, "digest=${DIGEST}")
	})
	if !hasDigestOutput {
		t.Errorf("推送步驟必須把映像 digest 寫成步驟輸出 digest")
	}

	updateStep, ok := findStep(steps["deploy"], func(step stepView) bool {
		return len(findCommands(step.Run, "aws", "cloudformation", "deploy")) > 0
	})
	if !ok {
		t.Fatalf("deploy job 沒有以 aws cloudformation deploy 更新 stack 的步驟")
	}
	if updateStep.Env["IMAGE_URI"] != backendRepositoryURIExpression+"@"+backendDigestOutput {
		t.Errorf("更新 stack 的映像必須以 digest 指定 (<repository>@<digest>)，實際是 %q", redactDigits(updateStep.Env["IMAGE_URI"]))
	}
	if updateStep.Index <= push.Index {
		t.Errorf("更新 stack 必須在推送映像 (第 %d 個步驟) 之後", push.Index+1)
	}
}

// TestDeployComponentWorkflowFailsWhenReleaseTagExistsInFailMode 確認共用的部署 workflow 在 on_tag_exists 是 fail 時，版號對應的 tag (呼叫端傳入的前綴加版號) 已存在就失敗：
// build job 在建置前就失敗，這時 deploy 與 release 都不會執行 (deploy 依賴 build)，所以不會推送映像、不會更新 stack，也不會重複發版。
// fail 是共用 workflow 保留的合法輸入；目前三個呼叫端都傳 skip (見 TestBackendCDSkipsPublishedVersion、TestBackendGoCDSkipsPublishedVersion 與 TestPlatformCDSkipsPublishedVersion)，這個測試守住 fail 模式的行為。
// 版號步驟先檢查 tag、再比對 main 的版號 (先後由 TestBackendGoCDComparesVersionWithMain 固定)，所以 tag 已存在時直接失敗、不再比對版號；
// fail 模式下兩項檢查不論先後都會失敗，差別只在錯誤訊息，沒有保護因此變少 (版號比對的保護由 TestBackendCDRejectsVersionNotDeclaredOnMain 檢查)。
func TestDeployComponentWorkflowFailsWhenReleaseTagExistsInFailMode(t *testing.T) {
	workflow, steps := loadBackendCD(t)

	version := mustStepByID(t, steps["build"], "build", "version")
	if commandIndex(version.Run, backendTagAssignment) < 0 {
		t.Errorf("版號步驟必須以 %s 組出 release tag 名稱 (呼叫端傳入的前綴加版號)", backendTagAssignment)
	}
	if version.Env["TAG_PREFIX"] != "${{ inputs.tag_prefix }}" {
		t.Errorf("版號步驟的 TAG_PREFIX 必須取自輸入 tag_prefix，實際是 %q", version.Env["TAG_PREFIX"])
	}
	if version.Env["ON_TAG_EXISTS"] != "${{ inputs.on_tag_exists }}" {
		t.Errorf("版號步驟的 ON_TAG_EXISTS 必須取自輸入 on_tag_exists，實際是 %q", version.Env["ON_TAG_EXISTS"])
	}
	fetchIndex := commandIndex(version.Run, "git", "fetch", "--tags")
	checkIndex := commandIndex(version.Run, "git", "rev-parse", "--verify")
	if fetchIndex < 0 || checkIndex < 0 || fetchIndex > checkIndex {
		t.Errorf("版號步驟必須先 git fetch --tags 同步 remote tag (位置 %d)，再檢查 tag 是否存在 (位置 %d)", fetchIndex, checkIndex)
	}

	// 檢查 tag 的那一行之後、下一個 fi 之前，必須有「on_tag_exists 不是 skip 就 exit 1」，也就是 tag 已存在時步驟失敗
	lines := strings.Split(version.Run, "\n")
	checkLine := -1
	for i, line := range lines {
		if strings.Contains(line, "git rev-parse") && strings.Contains(line, "refs/tags/") {
			checkLine = i
			break
		}
	}
	if checkLine < 0 {
		t.Fatalf("版號步驟沒有以 git rev-parse 檢查 refs/tags/ 是否已有這個 tag")
	}
	guarded, failsWhenTagExists := false, false
	for _, line := range lines[checkLine+1:] {
		trimmed := strings.TrimSpace(line)
		if strings.Contains(trimmed, `"$ON_TAG_EXISTS" != "skip"`) {
			guarded = true
		}
		if trimmed == "fi" {
			break
		}
		if trimmed == "exit 1" {
			failsWhenTagExists = true
		}
	}
	if !guarded || !failsWhenTagExists {
		t.Errorf("tag 已存在而且 on_tag_exists 不是 skip 時版號步驟必須 exit 1 (有判斷 on_tag_exists：%v，有 exit 1：%v)", guarded, failsWhenTagExists)
	}

	buildStep, ok := findStep(steps["build"], func(step stepView) bool {
		return len(findCommands(step.Run, "docker", "build")) > 0
	})
	if !ok || version.Index >= buildStep.Index {
		t.Errorf("版號與 tag 檢查必須在 docker build 之前，tag 已存在時才不會白白建置")
	}

	if needs := jobNeeds(t, mustJob(t, workflow, "deploy"), "deploy"); !slices.Equal(needs, []string{"build"}) {
		t.Errorf("deploy job 必須只依賴 build，實際是 %q：build 失敗時才不會推送映像或更新 stack", needs)
	}
	for _, step := range steps["build"] {
		if step.ContinueOnError != "" {
			t.Errorf("build job 的步驟 %q 設了 continue-on-error：檢查失敗時不能繼續", step.Name)
		}
	}
	if continueOnError, has := textAt(mustJob(t, workflow, "build"), "continue-on-error"); has {
		t.Errorf("build job 設了 continue-on-error (%s)：tag 已存在時 job 必須失敗", continueOnError)
	}
}

// spectra-scenario: delivery-pipelines / Skip an unchanged backend version
// spectra-scenario: delivery-pipelines / Merge a contract-only change without a version bump
// TestBackendCDReservesSkipForExistingTag 確認 reusable workflow 的「版號已發布時略過」做法 (Backend CD 與 Backend Go CD 都使用)：
// on_tag_exists 是 skip 而且 tag 已存在時，版號步驟輸出 skip=true (預設 false)，build job 把它轉成輸出；
// 建置、儲存與上傳映像的步驟只在 skip 不是 true 而且有映像時執行 (有沒有映像見 TestDeployComponentWorkflowImageStepsNeedImage)，輸出略過說明的步驟只在 skip 是 true 時執行 (說明以 ::notice:: 輸出，
// 並以 git rev-list --count 註明自該 tag 以來指定的路徑有沒有變更)；
// deploy 的 if 在四個來源條件之外多一個「skip 不是 true」的條件，release 依賴 deploy，所以也跟著略過；build 與 release 的 if 沒有這個條件。
// build job 裡只有一個步驟的 if 不是上面兩種：比對部署內容的 Verify deployed content matches main，if 是 steps.version.outputs.skip == 'false' (只在要部署時執行)，
// 它的位置與其他細節由 TestDeployComponentWorkflowContentChecksPlacement 檢查。
func TestBackendCDReservesSkipForExistingTag(t *testing.T) {
	workflow, steps := loadBackendCD(t)
	version := mustStepByID(t, steps["build"], "build", "version")

	falseIndex := commandIndex(version.Run, "SKIP=false")
	checkIndex := commandIndex(version.Run, "git", "rev-parse", "--verify")
	trueIndex := commandIndex(version.Run, "SKIP=true")
	if falseIndex < 0 || checkIndex < 0 || trueIndex < 0 || falseIndex > checkIndex || checkIndex > trueIndex {
		t.Errorf("版號步驟必須先 SKIP=false (位置 %d)，檢查 tag 是否存在 (位置 %d)，已存在而且 on_tag_exists 是 skip 時才 SKIP=true (位置 %d)", falseIndex, checkIndex, trueIndex)
	}
	if !slices.ContainsFunc(findCommands(version.Run, "echo"), func(command []string) bool {
		return slices.Contains(command, "skip=${SKIP}")
	}) {
		t.Errorf("版號步驟必須把 skip 寫成步驟輸出")
	}
	if got, _ := textAt(mustJob(t, workflow, "build"), "outputs", "skip"); got != "${{ steps.version.outputs.skip }}" {
		t.Errorf("build job 的輸出 skip 必須取自版號步驟，實際是 %q", got)
	}

	for _, step := range steps["build"] {
		isImageStep := len(findCommands(step.Run, "docker", "build")) > 0 ||
			len(findCommands(step.Run, "docker", "save")) > 0 ||
			strings.HasPrefix(step.Uses, "actions/upload-artifact@")
		if isImageStep && step.If != backendSkipStepCondition {
			t.Errorf("步驟 %q 的 if 必須是 %q (版號已發布而略過時、或沒有映像時不建置、不上傳)，實際是 %q", step.Name, backendSkipStepCondition, step.If)
		}
		// 唯一的例外是比對部署內容的步驟 (Verify deployed content matches main)：它只在沒有略過 (skip 是 false，要部署) 時執行，if 必須逐字是 backendContentCheckCondition
		isContentCheck := step.Name == backendVerifyContentStepName && step.If == backendContentCheckCondition
		if !isImageStep && step.If != "" && step.If != backendSkipReportCondition && !isContentCheck {
			t.Errorf("步驟 %q 有預期之外的 if (%q)：輸入檢查、版號步驟等不能因為略過而不執行 (版號步驟裡 main 版號的比對只在沒有略過時執行，那是步驟內部的判斷，不是步驟的 if；只有比對部署內容的步驟 %q 的 if 是 %q)", step.Name, step.If, backendVerifyContentStepName, backendContentCheckCondition)
		}
	}
	report := mustStepByName(t, steps["build"], "build", backendReportStepName)
	if report.If != backendSkipReportCondition {
		t.Errorf("輸出略過說明的步驟的 if 必須是 %q，實際是 %q", backendSkipReportCondition, report.If)
	}
	if report.Env["SKIP_NOTICE_PATHS"] != "${{ inputs.skip_notice_paths }}" {
		t.Errorf("輸出略過說明的步驟的 SKIP_NOTICE_PATHS 必須取自輸入 skip_notice_paths，實際是 %q", report.Env["SKIP_NOTICE_PATHS"])
	}
	if len(findCommands(report.Run, "git", "rev-list", "--count")) != 1 {
		t.Errorf("輸出略過說明的步驟必須以 git rev-list --count 計算自該 tag 以來指定路徑的 commit 數")
	}
	if !slices.ContainsFunc(findCommands(report.Run, "echo"), func(command []string) bool {
		return slices.ContainsFunc(command, func(token string) bool { return strings.HasPrefix(token, "::notice::") })
	}) {
		t.Errorf("輸出略過說明的步驟必須以 ::notice:: 輸出說明")
	}

	for _, jobName := range backendCDJobs {
		expression, _ := textAt(mustJob(t, workflow, jobName), "if")
		hasSkipClause := slices.Contains(conditionClauses(expression), backendSkipClause)
		if want := jobName == "deploy"; hasSkipClause != want {
			t.Errorf("job %s 的 if 是否含有條件 %q：預期 %v，實際 %v", jobName, backendSkipClause, want, hasSkipClause)
		}
	}
	if needs := jobNeeds(t, mustJob(t, workflow, "release"), "release"); !slices.Equal(needs, []string{"deploy"}) {
		t.Errorf("release job 必須只依賴 deploy (deploy 略過時 release 跟著略過)，實際是 %q", needs)
	}
}

// mainVersionGuard 回傳 job 裡比對 origin/main 版號的步驟，也就是以 git show 讀出 origin/main 上版號檔 (路徑來自 VERSION_FILE) 的那個步驟；
// 找不到時讓測試立刻失敗。步驟必須排在 checkout 與確認 main 兩個步驟之後 (第 3 個以後)，才讀得到已取得的 origin/main。
func mainVersionGuard(t *testing.T, jobName string, steps []stepView) stepView {
	t.Helper()
	guard, ok := findStep(steps, func(step stepView) bool {
		return len(findCommands(step.Run, "git", "show", backendMainVersionRef)) > 0
	})
	if !ok {
		t.Fatalf("job %s 必須有步驟以 git show %s 讀出 main 目前宣告的版號", jobName, backendMainVersionRef)
	}
	if guard.Index < 2 {
		t.Errorf("job %s 比對 main 版號的步驟 (第 %d 個) 必須在 checkout 與確認 main 兩個步驟之後", jobName, guard.Index+1)
	}
	return guard
}

// requireVersionMismatchFails 確認比對步驟在「這次的版號 $VERSION 不等於 main 的版號 $MAIN_VERSION」時會失敗：
// 先讀出 main 的版號再比對，比對失敗的區塊 (到下一個 fi 之前) 先以 ::error:: 說明原因再 exit 1，
// 沒有 || true 之類的放行寫法，步驟也沒有設 continue-on-error。
func requireVersionMismatchFails(t *testing.T, jobName string, guard stepView) {
	t.Helper()
	compare := []string{"[", "$VERSION", "!=", "$MAIN_VERSION", "]"}
	if found := findCommands(guard.Run, compare...); len(found) != 1 {
		t.Fatalf("job %s 的比對步驟必須剛好有一個 [ \"$VERSION\" != \"$MAIN_VERSION\" ] 判斷，實際有 %d 個", jobName, len(found))
	}
	if showIndex, compareIndex := commandIndex(guard.Run, "git", "show", backendMainVersionRef), commandIndex(guard.Run, compare...); showIndex < 0 || showIndex > compareIndex {
		t.Errorf("job %s 必須先讀出 main 的版號 (git show 位置 %d) 再比對 (比對位置 %d)", jobName, showIndex, compareIndex)
	}

	// 比對的那一行之後、下一個 fi 之前，必須有 ::error:: 的說明與 exit 1，也就是版號不符時步驟失敗
	lines := strings.Split(guard.Run, "\n")
	compareLine := -1
	for i, line := range lines {
		if strings.Contains(line, `"$VERSION" != "$MAIN_VERSION"`) {
			compareLine = i
			break
		}
	}
	if compareLine < 0 {
		t.Fatalf("job %s 的比對步驟沒有 \"$VERSION\" != \"$MAIN_VERSION\" 的判斷行", jobName)
	}
	explains, exits := false, false
	for _, line := range lines[compareLine+1:] {
		trimmed := strings.TrimSpace(line)
		if trimmed == "fi" {
			break
		}
		if strings.HasPrefix(trimmed, `echo "::error::`) {
			explains = true
		}
		if trimmed == "exit 1" {
			exits = true
		}
	}
	if !explains || !exits {
		t.Errorf("job %s 版號不符時必須以 ::error:: 說明原因並 exit 1 (有說明：%v，有 exit 1：%v)", jobName, explains, exits)
	}
	if commandIndex(guard.Run, "true") >= 0 || commandIndex(guard.Run, ":") >= 0 {
		t.Errorf("job %s 的比對步驟不能以 || true 之類的寫法放行", jobName)
	}
	if guard.ContinueOnError != "" {
		t.Errorf("job %s 的比對步驟設了 continue-on-error (%s)：版號不符時 job 必須失敗", jobName, guard.ContinueOnError)
	}
	if guard.Env["VERSION_FILE"] != "${{ inputs.version_file }}" || guard.Env["VERSION_FORMAT"] != "${{ inputs.version_format }}" {
		t.Errorf("job %s 的比對步驟必須以 env 傳入呼叫端的輸入 VERSION_FILE=${{ inputs.version_file }} 與 VERSION_FORMAT=${{ inputs.version_format }}，實際是 %q 與 %q", jobName, guard.Env["VERSION_FILE"], guard.Env["VERSION_FORMAT"])
	}
	for _, format := range []string{"pyproject", "plain-text"} {
		if commandIndex(guard.Run, format) < 0 {
			t.Errorf("job %s 的比對步驟必須依 VERSION_FORMAT 處理 %s 這種版號檔 (read_version 的 case 要有 %s 這一個分支)", jobName, format, format)
		}
	}
	if len(findCommands(guard.Run, "sed", "-n", "1p")) != 1 {
		t.Errorf("job %s 的比對步驟讀取純文字版號檔 (plain-text) 必須以 sed -n 1p 讀第一行：head 讀完第一行就結束，上游的 git show 在 pipefail 下可能因管線關閉而失敗", jobName)
	}
}

// spectra-scenario: delivery-pipelines / Do not deploy an outdated commit
//
// TestBackendCDRejectsVersionNotDeclaredOnMain 確認 build 與 deploy 兩個 job 都比對「這次要部署的版號」與「origin/main 目前宣告的版號」，
// 不相等就失敗 (不推送映像、不更新 stack、不建立 tag)：CD run 的排隊順序取決於 Backend CI 跑完的先後而不是 commit 的先後，
// 較舊版號的 commit 可能在較新版號部署完成之後才輪到，沒有這項比對會把正式環境換回舊版。
// 版號檔的路徑與讀取方式來自呼叫端傳入的輸入：
// build 的比對在建置映像之前，讀 main 的版號與讀這次 commit 的版號用同一個函式 (pyproject 以 sed 只讀 [project] 區段的 version，樣式和 deploy 的相同，plain-text 讀第一行，不執行任何語言環境)；
// build 的比對排在 tag 的判斷之後，只在沒有略過 (要部署) 時執行：tag 已存在而且 on_tag_exists 是 skip 時略過，不會部署任何東西，所以不比對
// (這個順序由 TestBackendGoCDComparesVersionWithMain 與 TestBackendGoCDSkipsPublishedVersion 檢查 (Platform CD 由 TestPlatformCDComparesVersionWithMain 與 TestPlatformCDSkipsPublishedVersion 檢查)，三個呼叫端共用同一個版號步驟；fail 模式下 tag 已存在時失敗，由 TestDeployComponentWorkflowFailsWhenReleaseTagExistsInFailMode 檢查)；
// deploy 的比對重新 fetch main，並且排在取得 AWS 憑證之前 (縮小 build 與部署之間 main 又前進的時間窗，失敗時不推送映像也不更新 stack)，
// 而且不執行任何語言環境 (pyproject 以 sed 只讀 [project] 區段，plain-text 讀第一行)。
func TestBackendCDRejectsVersionNotDeclaredOnMain(t *testing.T) {
	_, steps := loadBackendCD(t)

	t.Run("build", func(t *testing.T) {
		guard := mainVersionGuard(t, "build", steps["build"])
		requireVersionMismatchFails(t, "build", guard)

		// 這次 commit 的版號 (VERSION=) 要先取得才能比對
		if assignIndex, compareIndex := commandIndex(guard.Run, "VERSION="), commandIndex(guard.Run, "[", "$VERSION", "!=", "$MAIN_VERSION", "]"); assignIndex < 0 || assignIndex > compareIndex {
			t.Errorf("build job 必須先取得這次 commit 的版號 (VERSION= 位置 %d) 再比對 (比對位置 %d)", assignIndex, compareIndex)
		}
		// 讀 main 版號與讀這次 commit 版號的解析方式相同：兩處都呼叫同一個 read_version 函式
		if reads := findCommands(guard.Run, "read_version"); len(reads) != 2 {
			t.Errorf("build job 的版號步驟必須呼叫 read_version 兩次 (這次 commit 與 main 各一次)，實際有 %d 次", len(reads))
		}
		// 不執行語言環境：pyproject 只以 sed 讀 [project] 區段的 version，樣式和 deploy job 的相同 (四份 read_version 統一用 sed)，
		// 這樣版號檔寫成讀不到的格式 (例如單引號) 時，在建置映像之前就會失敗，不會等到 deploy 才發現
		if pythons := findCommands(guard.Run, "python3"); len(pythons) != 0 {
			t.Errorf("build job 的版號步驟不能執行語言環境 (python3)：版號改以 sed 讀取，和 deploy job 相同，實際有 %q", pythons)
		}
		buildScript := pyprojectSedScript(guard.Run)
		deployScript := pyprojectSedScript(mainVersionGuard(t, "deploy", steps["deploy"]).Run)
		if buildScript == "" || buildScript != deployScript {
			t.Errorf("build job 的版號步驟必須以 sed 只讀 [project] 區段的 version，樣式和 deploy job 的相同 (%q)，實際是 %q", deployScript, buildScript)
		}

		// 比對必須在建置映像之前；build 失敗時 deploy 不會執行，所以也不會推送映像
		buildStep, ok := findStep(steps["build"], func(step stepView) bool {
			return len(findCommands(step.Run, "docker", "build")) > 0
		})
		if !ok || guard.Index >= buildStep.Index {
			t.Errorf("build job 比對 main 版號的步驟 (第 %d 個) 必須在 docker build 之前", guard.Index+1)
		}
	})

	t.Run("deploy", func(t *testing.T) {
		guard := mainVersionGuard(t, "deploy", steps["deploy"])
		requireVersionMismatchFails(t, "deploy", guard)

		if guard.Env["VERSION"] != backendVersionOutput {
			t.Errorf("deploy job 比對步驟的 VERSION 必須取自 build job 的輸出 %s，實際是 %q", backendVersionOutput, guard.Env["VERSION"])
		}
		// main 在 build 之後可能又前進了，所以同一個步驟裡要重新 fetch origin 的 main，再讀版號
		fetches := findCommands(guard.Run, "git", "fetch")
		if len(fetches) != 1 || !slices.Contains(fetches[0], "origin") || !slices.ContainsFunc(fetches[0], func(token string) bool {
			return strings.Contains(token, "refs/heads/main")
		}) {
			t.Errorf("deploy job 比對步驟必須先以 git fetch 重新取得 origin 的 main，實際的 git fetch 指令是 %q", fetches)
		}
		if fetchIndex, showIndex := commandIndex(guard.Run, "git", "fetch"), commandIndex(guard.Run, "git", "show"); fetchIndex < 0 || fetchIndex > showIndex {
			t.Errorf("deploy job 必須先 git fetch (位置 %d) 再 git show (位置 %d)", fetchIndex, showIndex)
		}

		// 不執行語言環境：pyproject 只以 sed 讀 [project] 區段的 version，不用 python3 或 tomllib
		if pythons := findCommands(guard.Run, "python3"); len(pythons) != 0 {
			t.Errorf("deploy job 不能執行語言環境 (python3)：版號改以 sed 讀取，實際有 %q", pythons)
		}
		if !slices.ContainsFunc(findCommands(guard.Run, "sed"), func(command []string) bool {
			return slices.ContainsFunc(command, func(token string) bool {
				return strings.Contains(token, `^\[project\]`) && strings.Contains(token, "version")
			})
		}) {
			t.Errorf("deploy job 必須以 sed 只讀 [project] 區段的 version")
		}
		if reads := findCommands(guard.Run, "read_version"); len(reads) != 1 {
			t.Errorf("deploy job 的比對步驟必須呼叫 read_version 讀出 main 的版號，實際有 %d 次", len(reads))
		}

		// 比對必須在取得 AWS 憑證之前：失敗時不推送映像，也不更新任何 stack
		credentials, ok := findStep(steps["deploy"], func(step stepView) bool {
			return strings.HasPrefix(step.Uses, "aws-actions/configure-aws-credentials@")
		})
		if !ok {
			t.Fatalf("deploy job 沒有 aws-actions/configure-aws-credentials，無法確認比對步驟的位置")
		}
		if guard.Index >= credentials.Index {
			t.Errorf("deploy job 比對 main 版號的步驟 (第 %d 個) 必須在取得 AWS 憑證 (第 %d 個步驟) 之前", guard.Index+1, credentials.Index+1)
		}
	})
}

// deploySedScriptPattern 把四份 read_version 讀 pyproject 版號的 sed 指令稿拆成三段：範圍的起點樣式、範圍的終點樣式，以及範圍內的替換樣式。
// 指令稿的格式是 /起點/,/終點/{s/樣式/\1/p;}，三段樣式都不含 /，所以以 [^/]+ 取出。
var deploySedScriptPattern = regexp.MustCompile(`^/([^/]+)/,/([^/]+)/\{s/([^/]+)/\\1/p;\}$`)

// bareParenthesisPattern 找出基本正規表示式 (sed 使用) 裡沒有跳脫的括號：在 sed 裡它是字面的括號，
// 但轉成 Go 的語法之後會變成分組，意思就變了，所以出現時轉換要失敗，不能默默轉錯。
var bareParenthesisPattern = regexp.MustCompile(`(^|[^\\])[()]`)

// deploySedToRegexp 把 sed 的基本正規表示式轉成 Go 的正規表示式。
// 兩邊的差別只在分組：sed 寫成 \( 與 \)，Go 直接寫 ( 與 )；其餘的語法 (^、*、[^"]、.、\[ 與 \]) 兩邊相同。
// 樣式含有沒有跳脫的括號時回傳錯誤 (見 bareParenthesisPattern)。
func deploySedToRegexp(basic string) (*regexp.Regexp, error) {
	if bareParenthesisPattern.MatchString(basic) {
		return nil, fmt.Errorf("sed 樣式 %q 含有沒有跳脫的括號，這個測試的轉換不支援，請同步更新測試", basic)
	}
	return regexp.Compile(strings.NewReplacer(`\(`, `(`, `\)`, `)`).Replace(basic))
}

// deploySedVersions 模擬四份 read_version 讀 pyproject 版號的 sed 指令稿 (最早是 deploy job 的寫法，現在四份相同)，回傳它會印出的每一行 (也就是每個符合的行取出的版號)。
// sed 的做法是：從符合起點樣式的行 (這裡是 [project]) 開始，到下一個符合終點樣式的行 (任何以 [ 開頭的行) 為止，
// 只對範圍內的行做替換；整行符合替換樣式時，印出括號裡的內容 (\1)。終點樣式從起點的下一行才開始比對，終點那一行仍在範圍內。
// 指令稿的格式不符，或樣式無法轉成 Go 的正規表示式時回傳錯誤。
func deploySedVersions(script, pyproject string) ([]string, error) {
	parts := deploySedScriptPattern.FindStringSubmatch(script)
	if parts == nil {
		return nil, fmt.Errorf("sed 指令稿 %q 不是 /起點/,/終點/{s/樣式/\\1/p;} 的格式，請同步更新這個測試", script)
	}
	// start、end、substitute 依序是範圍的起點、終點與範圍內的替換樣式
	var patterns [3]*regexp.Regexp
	for i := range patterns {
		pattern, err := deploySedToRegexp(parts[i+1])
		if err != nil {
			return nil, err
		}
		patterns[i] = pattern
	}
	start, end, substitute := patterns[0], patterns[1], patterns[2]

	// versions 是 sed 會印出的版號，依出現的順序排列
	var versions []string
	// inRange 表示目前這一行是否在 [project] 範圍內
	inRange := false
	for _, line := range strings.Split(pyproject, "\n") {
		// rangeEnds 表示這一行是範圍的最後一行 (符合終點樣式)，處理完這一行就離開範圍
		rangeEnds := false
		if !inRange {
			inRange = start.MatchString(line)
		} else {
			rangeEnds = end.MatchString(line)
		}
		if inRange {
			if match := substitute.FindStringSubmatch(line); match != nil {
				versions = append(versions, match[1])
			}
		}
		if rangeEnds {
			inRange = false
		}
	}
	return versions, nil
}

// TestBackendCDDeploySedReadsPyprojectVersion 確認四份 read_version (build 的版號步驟、略過時輸出 warning 的步驟、deploy 的比對步驟、release 的比對步驟) 共用的 sed，
// 讀得到 apps/backend/pyproject.toml 的版號。
// 四份都以 sed 只比對 [project] 區段裡 version = "X.Y.Z" (雙引號) 的那一行，不執行任何語言環境 (deploy job 持有 AWS 憑證，不能執行語言環境)；
// 版號如果改成單引號，或在 [project] 裡寫成別的格式，四份都讀不到版號：build job 在建置映像之前就會失敗，不會等到 deploy 才失敗，這個測試先在 CI 擋下來。
// sed 指令稿不是另外抄一份：測試從四個步驟 (versionReaderSteps) 各取出實際的指令稿 (pyprojectSedScript，找 sed 指令中含有 ^\[project\] 的 token)，
// 要求四份相同 (四份 read_version 逐字相同由 TestDeployComponentWorkflowReadVersionIsIdentical 檢查，這裡再從指令稿確認)，
// 再把樣式從 sed 的基本正規表示式轉成 Go 的正規表示式 (deploySedToRegexp)，對呼叫端傳入的版號檔逐行模擬 sed 的範圍與替換 (deploySedVersions)。
// 要求 [project] 範圍內剛好有一行符合 (沒有或多於一行，都讀不到合法的版號)，而且取出的版號是 X.Y.Z 三段版號。
func TestBackendCDDeploySedReadsPyprojectVersion(t *testing.T) {
	_, steps := loadBackendCD(t)

	// script 是四份 read_version 共用的 sed 指令稿 (含 ^\[project\] 的那個 token)；四個步驟的指令稿必須相同，以第一份來模擬
	script := ""
	for _, reader := range versionReaderSteps(t, steps) {
		got := pyprojectSedScript(reader.step.Run)
		if got == "" {
			t.Fatalf("%s找不到以 sed 讀 [project] 區段的指令", reader.where)
		}
		if script == "" {
			script = got
		} else if got != script {
			t.Errorf("%s的 sed 指令稿 %q 和其他步驟的 %q 不同：四份 read_version 必須以同一個 sed 樣式讀版號", reader.where, got, script)
		}
	}

	inputs := backendCallerInputs(t)
	if inputs["version_format"] != "pyproject" {
		t.Fatalf("Backend CD 呼叫端的 version_format 必須是 pyproject，實際是 %q", inputs["version_format"])
	}
	versionPath, err := contract.RepoPath(inputs["version_file"])
	if err != nil {
		t.Fatalf("找不到 repo 根目錄：%v", err)
	}
	content, err := os.ReadFile(versionPath)
	if err != nil {
		t.Fatalf("讀不到版號檔 %s：%v", inputs["version_file"], err)
	}

	versions, err := deploySedVersions(script, string(content))
	if err != nil {
		t.Fatalf("%v", err)
	}
	if len(versions) != 1 {
		t.Fatalf("四份 read_version 共用的 sed 在 %s 的 [project] 區段必須剛好讀到一行版號，實際讀到 %d 行 (%q)：版號必須以雙引號書寫，寫成 version = \"X.Y.Z\"，否則 build 的版號步驟、deploy 與 release 的比對步驟都會讀不到版號而失敗", inputs["version_file"], len(versions), versions)
	}
	if !backendGoVersionPattern.MatchString(versions[0]) {
		t.Errorf("四份 read_version 共用的 sed 從 %s 讀到的版號必須是 X.Y.Z 三段版號，實際是 %q", inputs["version_file"], versions[0])
	}
}

// TestDeploySedVersions 確認模擬四份 read_version 的 sed (deploySedVersions) 本身的行為，
// 讓上面檢查實際 pyproject 的測試有依據：雙引號的版號讀得到 (等號兩邊的空白不拘)，單引號、沒有版號、
// 只出現在 [project] 以外區段的版號都讀不到；指令稿格式不符與樣式含有沒有跳脫的括號時回傳錯誤。
func TestDeploySedVersions(t *testing.T) {
	// script 是和四份 read_version 相同的 sed 指令稿
	script := `/^\[project\]/,/^\[/{s/^version *= *"\([^"]*\)".*/\1/p;}`
	cases := []struct {
		// name 是案例名稱
		name string
		// pyproject 是模擬的 pyproject.toml 內容
		pyproject string
		// want 是 sed 預期印出的版號，沒有任何符合時是 nil
		want []string
	}{
		{"雙引號", "[project]\nname = \"app\"\nversion = \"1.2.3\"\n", []string{"1.2.3"}},
		{"等號旁沒有空白", "[project]\nversion=\"1.2.3\"\n", []string{"1.2.3"}},
		{"單引號讀不到", "[project]\nversion = '1.2.3'\n", nil},
		{"沒有版號", "[project]\nname = \"app\"\n", nil},
		{"版號在別的區段", "[project]\nname = \"app\"\n\n[tool.demo]\nversion = \"9.9.9\"\n", nil},
		{"只取 project 區段", "[tool.demo]\nversion = \"9.9.9\"\n\n[project]\nversion = \"1.2.3\"\n\n[tool.other]\nversion = \"8.8.8\"\n", []string{"1.2.3"}},
		{"縮排的版號讀不到", "[project]\n  version = \"1.2.3\"\n", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := deploySedVersions(script, c.pyproject)
			if err != nil {
				t.Fatalf("不應回傳錯誤：%v", err)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("讀到的版號必須是 %q，實際是 %q", c.want, got)
			}
		})
	}

	// 指令稿格式不符
	if _, err := deploySedVersions("s/a/b/", "[project]\n"); err == nil {
		t.Errorf("指令稿格式不符時必須回傳錯誤")
	}
	// 樣式含有沒有跳脫的括號 (sed 的基本正規表示式裡是字面的括號，轉成 Go 的語法會變成分組)
	if _, err := deploySedVersions(`/^\[project\]/,/^\[/{s/^version (a)/\1/p;}`, "[project]\n"); err == nil {
		t.Errorf("樣式含有沒有跳脫的括號時必須回傳錯誤")
	}
}

// versionReaderStep 是 reusable workflow 裡定義 read_version 的一個步驟。
type versionReaderStep struct {
	// where 是步驟的位置說明 (哪個 job 的哪個步驟)，只用在失敗訊息。
	where string
	// step 是定義 read_version 的步驟。
	step stepView
}

// versionReaderSteps 回傳 reusable workflow 裡各自定義一份 read_version 的四個步驟，順序固定：
// build job 的版號步驟 (Extract version and check release tag)、build job 略過時輸出 warning 的步驟 (Warn if main's version is unreleased)、
// deploy job 的比對步驟 (Verify version is still declared on main)、release job 建立 tag 前的比對步驟 (Verify deployed content still matches main before release)。
// GitHub Actions 的步驟之間不能共用 shell 函式，所以四個步驟各留一份，四份必須逐字相同 (見 TestDeployComponentWorkflowReadVersionIsIdentical)。
func versionReaderSteps(t *testing.T, steps map[string][]stepView) []versionReaderStep {
	t.Helper()
	return []versionReaderStep{
		{"build job 的版號步驟", mustStepByID(t, steps["build"], "build", "version")},
		{"build job 的 " + backendWarnStepName + " 步驟", mustStepByName(t, steps["build"], "build", backendWarnStepName)},
		{"deploy job 的比對步驟", mainVersionGuard(t, "deploy", steps["deploy"])},
		{"release job 的 " + backendVerifyContentBeforeReleaseStepName + " 步驟", mustStepByName(t, steps["release"], "release", backendVerifyContentBeforeReleaseStepName)},
	}
}

// readVersionDefinition 取出 run 裡 read_version 函式定義的全文：從 read_version() { 那一行到下一個單獨一行的 } (含這兩行，行與行之間以換行接起來)。
// run 是 YAML 區塊文字，縮排已被去掉，函式定義寫在最外層，所以標頭與結尾都在最左邊；標頭與結尾行尾的空白不影響判斷，
// 函式裡面的內容則原樣回傳 (包含裡面的註解)，讓四份定義可以逐字比較。
// 找不到定義，或定義沒有結尾時第二個回傳值是 false。
func readVersionDefinition(run string) (string, bool) {
	lines := strings.Split(run, "\n")
	for start, line := range lines {
		if strings.TrimRight(line, " \t\r") != "read_version() {" {
			continue
		}
		for end := start + 1; end < len(lines); end++ {
			if strings.TrimRight(lines[end], " \t\r") == "}" {
				return strings.Join(lines[start:end+1], "\n"), true
			}
		}
		return "", false
	}
	return "", false
}

// pyprojectSedScript 回傳 run 裡以 sed 讀 [project] 區段的指令稿 (sed 指令中含有 ^\[project\] 的那個 token)，找不到時回傳空字串。
func pyprojectSedScript(run string) string {
	for _, command := range findCommands(run, "sed") {
		for _, token := range command {
			if strings.Contains(token, `^\[project\]`) {
				return token
			}
		}
	}
	return ""
}

// hasFailingCommand 判斷一段文字裡有沒有「會失敗的指令」：git show、git rev-parse，或 read_version 的呼叫。
// read_version 函式的定義 (read_version() {) 不算呼叫，切法見 shellCommands。
func hasFailingCommand(text string) bool {
	return len(findCommands(text, "git", "show")) > 0 ||
		len(findCommands(text, "git", "rev-parse")) > 0 ||
		len(findCommands(text, "read_version")) > 0
}

// failingCommandsOutsideIf 回傳 run 裡「會失敗的指令」(見 hasFailingCommand) 沒有只寫在 if 條件裡的那些行 (去掉前後空白)，空清單代表合規。
// 條件裡的指令失敗時，bash 不會因為 set -e 中止步驟，只是走到 else 或略過區塊，所以步驟能保證以 0 結束；
// 寫在條件之外 (單獨一行、區塊裡面) 的失敗指令則會中止步驟。
// 逐行掃描 (行尾反斜線接續的行先接成一行)：read_version 函式的定義、註解行與空白行不算；
// 出現這些指令的那一行必須以 if 或 elif 開頭，而且指令都在這一行的 ; then 之前，也就是都在條件裡；
// 沒有 ; then 的行 (條件拆成多行) 也視為不合規，請把條件寫在同一行。
func failingCommandsOutsideIf(run string) []string {
	// 函式定義裡的指令 (例如 sed) 不在檢查範圍內，先把定義拿掉
	if definition, ok := readVersionDefinition(run); ok {
		run = strings.Replace(run, definition, "", 1)
	}
	var problems []string
	for _, line := range strings.Split(strings.ReplaceAll(run, "\\\n", " "), "\n") {
		trimmed := strings.TrimSpace(line)
		if !hasFailingCommand(trimmed) {
			continue
		}
		_, afterThen, hasThen := strings.Cut(trimmed, "; then")
		isCondition := strings.HasPrefix(trimmed, "if ") || strings.HasPrefix(trimmed, "elif ")
		if !isCondition || !hasThen || hasFailingCommand(afterThen) {
			problems = append(problems, trimmed)
		}
	}
	return problems
}

// TestReadVersionDefinition 確認取出 read_version 函式定義的 readVersionDefinition 本身的行為，
// 讓逐字比對四份定義的測試有依據：取出從標頭到結尾的全文 (含裡面的內容與註解)，找不到標頭或結尾時回報找不到。
func TestReadVersionDefinition(t *testing.T) {
	if got, ok := readVersionDefinition("a\nread_version() {\n  # 註解\n  sed -n 1p\n}\nb"); !ok || got != "read_version() {\n  # 註解\n  sed -n 1p\n}" {
		t.Errorf("必須取出從 read_version() { 到結尾 } 的全文，實際是 %q (找到：%v)", got, ok)
	}
	if _, ok := readVersionDefinition("read_version() {\n  sed -n 1p\n"); ok {
		t.Errorf("定義沒有結尾的 } 時必須回報找不到")
	}
	if _, ok := readVersionDefinition("echo hello\n"); ok {
		t.Errorf("沒有 read_version 定義時必須回報找不到")
	}
}

// TestFailingCommandsOutsideIf 確認檢查「會失敗的指令只寫在 if 條件裡」的 failingCommandsOutsideIf 本身的行為，
// 讓檢查略過警告步驟的測試有依據：寫在 if 或 elif 條件裡 (含命令替換、管線與接續行) 的 git show、git rev-parse、read_version 合規；
// read_version 的定義與註解不算；單獨一行、寫在區塊裡面、寫在同一行 ; then 之後，或以 || 放行的都不合規。
func TestFailingCommandsOutsideIf(t *testing.T) {
	cases := []struct {
		// name 是案例名稱
		name string
		// run 是模擬的步驟腳本
		run string
		// want 是預期回報的不合規行數，0 代表合規
		want int
	}{
		{"git rev-parse 在 if 條件裡", "if ! git rev-parse --verify --quiet \"refs/tags/x\" >/dev/null; then\n  echo hi\nfi", 0},
		{"命令替換與管線在 if 條件裡", "if V=$(git show \"origin/main:f\" | read_version) && [[ \"$V\" =~ ^[0-9]+$ ]]; then\n  echo hi\nfi", 0},
		{"elif 的條件", "if [ -z \"$A\" ]; then\n  echo a\nelif git rev-parse --verify x; then\n  echo b\nfi", 0},
		{"條件以反斜線接續", "if git show \\\n  origin/main:f; then\n  echo hi\nfi", 0},
		{"函式定義與註解不算", "read_version() {\n  sed -n 1p\n}\n# git show origin/main:f | read_version\necho ok", 0},
		{"單獨一行的 git rev-parse", "git rev-parse --verify x", 1},
		{"if 區塊裡面的 git show", "if [ -n \"$A\" ]; then\n  git show origin/main:f\nfi", 1},
		{"同一行 then 之後的 git show", "if [ -n \"$A\" ]; then git show origin/main:f; fi", 1},
		{"單獨一行的 read_version 呼叫", "V=$(read_version < f)", 1},
		{"以 || 放行的 git rev-parse", "git rev-parse --verify x || echo no", 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := failingCommandsOutsideIf(c.run); len(got) != c.want {
				t.Errorf("不合規的行數必須是 %d，實際是 %d (%q)", c.want, len(got), got)
			}
		})
	}
}

// TestDeployComponentWorkflowReadVersionIsIdentical 確認四份 read_version 逐字相同：
// build 的版號步驟 (Extract version and check release tag)、略過時輸出 warning 的步驟、deploy 的比對步驟 (Verify version is still declared on main)、
// release 建立 tag 前的比對步驟 (Verify deployed content still matches main before release) 各定義一份。
// GitHub Actions 的步驟之間不能共用 shell 函式 (抽成腳本檔或本機 action 會從被部署的 commit 讀程式；放進環境變數再 eval，
// actionlint、shellcheck 與這裡的測試都看不到函式內容)，所以保留四份，由這個測試綁住：
// 從 read_version() { 到結尾的 }，連裡面的註解都逐字相同；
// 四份都不執行語言環境 (沒有 python3 或 tomllib)，只以 sed 讀版號，所以版號檔寫成讀不到的格式 (例如單引號) 時，在建置映像之前就會失敗；
// 四個步驟的 VERSION_FORMAT 都取自呼叫端的輸入 (函式依它決定怎麼讀)。
// sed 的樣式讀不讀得到實際的 pyproject 版號，由 TestBackendCDDeploySedReadsPyprojectVersion 檢查。
func TestDeployComponentWorkflowReadVersionIsIdentical(t *testing.T) {
	_, steps := loadBackendCD(t)

	// want 是第一份找到的定義全文，後面的定義都和它比對；haveWant 表示已經有了可以比對的定義
	want, haveWant := "", false
	for _, reader := range versionReaderSteps(t, steps) {
		if got := reader.step.Env["VERSION_FORMAT"]; got != "${{ inputs.version_format }}" {
			t.Errorf("%s的 VERSION_FORMAT 必須取自輸入 version_format (read_version 依它決定怎麼讀)，實際是 %q", reader.where, got)
		}
		definition, found := readVersionDefinition(reader.step.Run)
		if !found {
			t.Errorf("%s找不到 read_version 函式的定義 (從 read_version() { 到單獨一行的 })", reader.where)
			continue
		}
		if strings.Contains(definition, "python3") || strings.Contains(definition, "tomllib") {
			t.Errorf("%s的 read_version 不能執行語言環境 (python3、tomllib)：四份都只以 sed 讀版號，實際的定義是 %q", reader.where, definition)
		}
		if !haveWant {
			want, haveWant = definition, true
		} else if definition != want {
			t.Errorf("%s的 read_version 和其他步驟的不同：四份必須逐字相同 (連註解也一樣)\n實際：\n%s\n其他步驟：\n%s", reader.where, definition, want)
		}
	}
}

// spectra-scenario: delivery-pipelines / Warn after a skipped run replaces a waiting deployment
// spectra-scenario: delivery-pipelines / Stay quiet when the version on main is released
// TestDeployComponentWorkflowWarnsWhenMainVersionUnreleased 確認 build job 在略過時會檢查 main 宣告的版號有沒有 tag，沒有就輸出 warning：
//   - 獨立的步驟 Warn if main's version is unreleased，排在 Report skipped release 之後、建置映像的步驟之前，
//     if 和 Report skipped release 相同 (只在版號已發布而略過時執行)；env 只有 VERSION_FILE、VERSION_FORMAT、TAG_PREFIX，都取自呼叫端的輸入；
//   - 讀的是 origin/main 的同一個版號檔 (git show origin/main:${VERSION_FILE})，以 read_version 讀出，而且要是 X.Y.Z 三段版號；
//   - 比對的是完整的 tag：前綴加 main 的版號 (MAIN_TAG)，以 refs/tags/${MAIN_TAG} 檢查是否存在；
//   - 只有兩種 warning：main 的版號沒有 tag 時，寫出 main 的版號、缺少的 tag 名稱，並請讀的人先等 main 最新 commit 的 CI 與執行中、等待中的 CD run 跑完，
//     再重跑被取消或失敗的 run；讀不到合法版號時，寫出版號檔路徑與「無法確認」；
//   - main 的版號已有 tag 時什麼都不輸出：沒有 tag 的 warning 在「tag 不存在」的區塊裡，整個步驟沒有其他的 echo。
//
// 步驟「結論一律成功」由 TestDeployComponentWorkflowWarnStepNeverFails 檢查；這個看守測試只讀腳本的文字，實際執行腳本的結果 (範例 Main declares 2.0.3 after backend-v2.0.2、已有 tag、讀不到版號) 由 skip_steps_behavior_test.go 的 TestSkipStepWarn* 在臨時 git repo 執行檢查。
func TestDeployComponentWorkflowWarnsWhenMainVersionUnreleased(t *testing.T) {
	_, steps := loadBackendCD(t)
	report := mustStepByName(t, steps["build"], "build", backendReportStepName)
	warn := mustStepByName(t, steps["build"], "build", backendWarnStepName)

	// 位置與條件：Report skipped release 之後，建置、儲存、上傳映像的步驟之前；if 和 Report skipped release 相同
	if warn.Index <= report.Index {
		t.Errorf("%s (第 %d 個步驟) 必須排在 Report skipped release (第 %d 個步驟) 之後", backendWarnStepName, warn.Index+1, report.Index+1)
	}
	for _, step := range steps["build"] {
		isImageStep := len(findCommands(step.Run, "docker", "build")) > 0 ||
			len(findCommands(step.Run, "docker", "save")) > 0 ||
			strings.HasPrefix(step.Uses, "actions/upload-artifact@")
		if isImageStep && warn.Index >= step.Index {
			t.Errorf("%s (第 %d 個步驟) 必須排在映像步驟 %q (第 %d 個步驟) 之前", backendWarnStepName, warn.Index+1, step.Name, step.Index+1)
		}
	}
	if warn.If != backendSkipReportCondition {
		t.Errorf("%s 的 if 必須是 %q (只在版號已發布而略過時執行)，實際是 %q", backendWarnStepName, backendSkipReportCondition, warn.If)
	}
	if warn.Uses != "" || warn.Run == "" {
		t.Fatalf("%s 必須是一個 run 步驟，不能呼叫 action (uses：%q)", backendWarnStepName, warn.Uses)
	}
	wantEnv := map[string]string{
		"VERSION_FILE":   "${{ inputs.version_file }}",
		"VERSION_FORMAT": "${{ inputs.version_format }}",
		"TAG_PREFIX":     "${{ inputs.tag_prefix }}",
	}
	if !maps.Equal(warn.Env, wantEnv) {
		t.Errorf("%s 的 env 必須剛好是 %v (版號檔與 tag 前綴都取自呼叫端的輸入)，實際是 %v", backendWarnStepName, wantEnv, warn.Env)
	}

	// 讀的是 origin/main 的同一個版號檔，版號以 read_version 讀出，tag 以 git rev-parse 檢查
	if shows := findCommands(warn.Run, "git", "show"); len(shows) != 1 || !slices.Equal(shows[0], []string{"git", "show", backendMainVersionRef}) {
		t.Errorf("%s 必須剛好有一個 git show %s 讀出 main 宣告的版號，實際的 git show 指令是 %q", backendWarnStepName, backendMainVersionRef, shows)
	}
	if reads := findCommands(warn.Run, "read_version"); len(reads) != 1 {
		t.Errorf("%s 必須剛好呼叫一次 read_version 讀出 main 的版號，實際有 %d 次", backendWarnStepName, len(reads))
	}
	if checks := findCommands(warn.Run, "git", "rev-parse"); len(checks) != 1 {
		t.Errorf("%s 必須剛好有一個 git rev-parse 檢查 tag 是否存在，實際有 %d 個", backendWarnStepName, len(checks))
	}

	// 流程：main 的版號讀得到而且是三段版號才檢查 tag，否則走 else 輸出「無法確認」；兩個 if 的寫法固定，讓下面的分支判斷有依據
	const mainVersionHeader = `if MAIN_VERSION=$(git show "origin/main:${VERSION_FILE}" | read_version) && [[ "$MAIN_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then`
	const missingTagHeader = `if ! git rev-parse --verify --quiet "refs/tags/${MAIN_TAG}" >/dev/null; then`
	versionBlock, outside, found := shellIfBlock(warn.Run, mainVersionHeader)
	if !found {
		t.Fatalf("%s 必須有 %s 的區塊：讀得到而且是三段版號才檢查 tag", backendWarnStepName, mainVersionHeader)
	}
	if echoes := findCommands(strings.Join(outside, "\n"), "echo"); len(echoes) != 0 {
		t.Errorf("%s 在讀版號的區塊之外不能有任何輸出，實際有 %q", backendWarnStepName, echoes)
	}
	// elseAt 是區塊裡 else 那一行的位置：then 的部分在它之前 (版號讀得到)，else 的部分在它之後 (讀不到合法版號)
	elseAt := -1
	for i, line := range versionBlock {
		if strings.TrimSpace(line) == "else" {
			if elseAt >= 0 {
				t.Fatalf("%s 讀版號的區塊只能有一個 else (讀不到合法版號的分支)，沒有 tag 的檢查不能再有 else：有 tag 時不能輸出任何東西", backendWarnStepName)
			}
			elseAt = i
		}
	}
	if elseAt < 0 {
		t.Fatalf("%s 讀版號的區塊必須有 else 分支，讀不到合法版號時輸出「無法確認」的 warning", backendWarnStepName)
	}
	thenPart, elsePart := strings.Join(versionBlock[:elseAt], "\n"), strings.Join(versionBlock[elseAt+1:], "\n")

	// 版號讀得到：tag 名稱是前綴加版號，檢查的是完整的 tag；tag 不存在才輸出 warning，tag 存在時這個分支沒有任何輸出
	if got, _ := shellAssignmentValue(thenPart, "MAIN_TAG"); got != "${TAG_PREFIX}${MAIN_VERSION}" {
		t.Errorf("%s 的 MAIN_TAG 必須是前綴加 main 的版號 ${TAG_PREFIX}${MAIN_VERSION} (和版號步驟組 tag 名稱的方式相同)，實際是 %q", backendWarnStepName, got)
	}
	missingBlock, _, found := shellIfBlock(thenPart, missingTagHeader)
	if !found {
		t.Fatalf("%s 必須有 %s 的區塊：tag 不存在才輸出 warning", backendWarnStepName, missingTagHeader)
	}
	missingEchoes := findCommands(strings.Join(missingBlock, "\n"), "echo")
	if thenEchoes := findCommands(thenPart, "echo"); len(missingEchoes) != 1 || len(thenEchoes) != 1 {
		t.Errorf("main 的版號已有 tag 時不能有任何輸出：版號讀得到的分支只能有「tag 不存在」區塊裡的一個 echo (區塊裡有 %d 個，整個分支有 %d 個)", len(missingEchoes), len(thenEchoes))
	}
	if len(missingEchoes) == 1 {
		message := warningMessage(missingEchoes[0])
		if message == "" {
			t.Errorf("tag 不存在時必須以 echo \"::warning::...\" 輸出一行 warning，實際的指令是 %q", missingEchoes[0])
		}
		// 寫出 main 宣告的版號與缺少的 tag，並請讀的人先排除 CI 還在執行與等待中的 CD run，再重跑被取消或失敗的 run
		for _, phrase := range []string{"${MAIN_VERSION}", "${MAIN_TAG}", "CI 還在執行", "等待中的 CD run", "等它們跑完", "取消或失敗", "重跑"} {
			if !strings.Contains(message, phrase) {
				t.Errorf("main 的版號沒有 tag 的 warning 必須包含 %q，實際是 %q", phrase, message)
			}
		}
	}

	// 讀不到合法版號：只輸出一行 warning，寫出版號檔路徑與「無法確認」
	elseEchoes := findCommands(elsePart, "echo")
	if len(elseEchoes) != 1 {
		t.Fatalf("讀不到合法版號的分支必須剛好有一個 echo 輸出 warning，實際有 %d 個", len(elseEchoes))
	}
	message := warningMessage(elseEchoes[0])
	if message == "" {
		t.Errorf("讀不到合法版號時必須以 echo \"::warning::...\" 輸出一行 warning，實際的指令是 %q", elseEchoes[0])
	}
	for _, phrase := range []string{"${VERSION_FILE}", "無法確認"} {
		if !strings.Contains(message, phrase) {
			t.Errorf("讀不到合法版號的 warning 必須包含 %q，實際是 %q", phrase, message)
		}
	}
}

// warningMessage 回傳 echo 指令輸出的 warning 全文 (以 ::warning:: 開頭的那個 token)；
// 指令不是「echo 加上一個 ::warning:: 開頭的訊息」時回傳空字串。
func warningMessage(command []string) string {
	if len(command) != 2 || command[0] != "echo" || !strings.HasPrefix(command[1], "::warning::") {
		return ""
	}
	return command[1]
}

// spectra-scenario: delivery-pipelines / Warn after a skipped run replaces a waiting deployment
// spectra-scenario: delivery-pipelines / Stay quiet when the version on main is released
// TestDeployComponentWorkflowWarnStepNeverFails 確認 Warn if main's version is unreleased 步驟的結論一律是成功：
// 略過照常成功，不論 main 的版號有沒有 tag、讀不讀得到，這個步驟都只輸出 warning，不會讓 build job 失敗而變成紅色結果。做法是：
//   - 不設 continue-on-error (build job 的看守測試禁止任何步驟設它)，沒有 exit 指令，開頭是 set -euo pipefail (git show 失敗時整條管線失敗，走到 else 的分支)；
//   - 會失敗的指令 (git show、git rev-parse，以及 read_version 的呼叫) 只寫在 if 的條件裡 (見 failingCommandsOutsideIf)：
//     條件裡的指令失敗時 bash 不會因為 set -e 中止步驟，只是走到 else，所以步驟一定以 0 結束。
func TestDeployComponentWorkflowWarnStepNeverFails(t *testing.T) {
	_, steps := loadBackendCD(t)
	warn := mustStepByName(t, steps["build"], "build", backendWarnStepName)

	if warn.ContinueOnError != "" {
		t.Errorf("%s 不能設 continue-on-error (%s)：結論一律成功是靠指令只寫在 if 的條件裡，不是靠它", backendWarnStepName, warn.ContinueOnError)
	}
	if exits := findCommands(warn.Run, "exit"); len(exits) != 0 {
		t.Errorf("%s 不能有 exit 指令 (結論一律成功)，實際有 %q", backendWarnStepName, exits)
	}
	if commandIndex(warn.Run, "set", "-euo", "pipefail") != 0 {
		t.Errorf("%s 的第一個指令必須是 set -euo pipefail：pipefail 讓 git show 失敗時整條管線失敗，走到讀不到版號的 else 分支", backendWarnStepName)
	}
	if problems := failingCommandsOutsideIf(warn.Run); len(problems) != 0 {
		t.Errorf("%s 裡 git show、git rev-parse 與 read_version 的呼叫都只能寫在 if 的條件裡 (同一行以 if 或 elif 開頭，在 ; then 之前)，否則它們失敗時會讓步驟失敗；不合規的行：%q", backendWarnStepName, problems)
	}
}

// spectra-scenario: delivery-pipelines / Release a new backend version
// spectra-scenario: backend-ai-photo-parser / Keep Python and Go releases independent
// TestBackendCDUpdatesProductionStacksInOrder 確認更新正式 stack 的步驟會依呼叫端傳入的清單逐一更新 (目前清單只有 photo-resources 一個)：
// 呼叫端只傳入 prod-photo-resources 與它的正式參數檔 (環境是 prod)，它接收 PythonImageUri；
// reusable workflow 的 deploy job 以一個步驟逐行讀取 stacks 輸入，對每個 stack 以 aws cloudformation deploy 更新：
// 傳入該 stack 的模板與參數檔、CAPABILITY_NAMED_IAM、正式執行角色與 --no-fail-on-empty-changeset，
// 接收映像的 stack 以 jq 把映像參數 (值是以 digest 指定的映像) 補進參數檔的複本，其他 stack 直接傳入 repo 的參數檔，
// 任何一個 stack 失敗整個步驟就失敗，後面的 stack 不會更新。
func TestBackendCDUpdatesProductionStacksInOrder(t *testing.T) {
	_, steps := loadBackendCD(t)
	deploys := cloudFormationDeploys(steps["deploy"])
	if len(deploys) != 1 {
		t.Fatalf("deploy job 必須只有一個 aws cloudformation deploy (放在逐行讀取 stacks 輸入的迴圈裡)，實際有 %d 個", len(deploys))
	}
	deploy := deploys[0]
	step := deploy.Step

	if step.Env["STACKS"] != "${{ inputs.stacks }}" {
		t.Errorf("更新 stack 的步驟必須以 env 傳入 STACKS=${{ inputs.stacks }}，實際是 %q", step.Env["STACKS"])
	}
	if commandIndex(step.Run, "set", "-euo", "pipefail") != 0 {
		t.Errorf("更新 stack 的步驟必須以 set -euo pipefail 開頭：任何一個 stack 失敗整個步驟就失敗，後面的 stack 不會更新")
	}
	// 逐行讀取：欄位依序是 stack 名稱、模板、參數檔、映像參數名稱，以 | 分隔，清單由檔案描述元 3 讀入 (不佔用標準輸入)
	reads := findCommands(step.Run, "IFS=|", "read")
	wantFields := []string{"STACK_NAME", "TEMPLATE_FILE", "PARAMETER_FILE", "IMAGE_PARAMETER"}
	if len(reads) != 1 || len(reads[0]) < len(wantFields) || !slices.Equal(reads[0][len(reads[0])-len(wantFields):], wantFields) {
		t.Errorf("更新 stack 的步驟必須以 IFS='|' read 依序讀出 %q，實際是 %q", wantFields, reads)
	}
	if commandIndex(step.Run, "3<<<", "$STACKS") < 0 {
		t.Errorf("更新 stack 的步驟必須以 done 3<<< \"$STACKS\" 逐行讀取 stacks 輸入")
	}

	for flag, want := range map[string]string{
		"--stack-name":          "$STACK_NAME",
		"--template-file":       "$TEMPLATE_FILE",
		"--capabilities":        "CAPABILITY_NAMED_IAM",
		"--role-arn":            "$EXECUTION_ROLE_ARN",
		"--parameter-overrides": "file://${PARAMETERS_PATH}",
	} {
		if got, _ := flagValues(deploy.Tokens, flag); !slices.Equal(got, []string{want}) {
			t.Errorf("aws cloudformation deploy 的 %s 必須只有一個值 %s (--parameter-overrides 只能傳一個 file:// 參數檔，CLI 只讀第一個值)，實際是 %q", flag, want, got)
		}
	}
	if !slices.Contains(deploy.Tokens, "--no-fail-on-empty-changeset") {
		t.Errorf("aws cloudformation deploy 必須帶 --no-fail-on-empty-changeset：同一個 commit 重跑時沒有變更不算失敗")
	}
	if slices.Contains(deploy.Tokens, "--s3-bucket") {
		t.Errorf("aws cloudformation deploy 不能帶 --s3-bucket：部署角色沒有 S3 權限，模板小於 51200 位元組時不需要它")
	}

	// 參數檔：沒有映像參數的 stack 直接傳 repo 的參數檔；有的以 jq 補上映像參數，寫成複本再傳入
	if commandIndex(step.Run, "PARAMETERS_PATH=$PARAMETER_FILE") < 0 {
		t.Errorf("沒有映像參數的 stack 必須直接傳入清單裡的參數檔 (PARAMETERS_PATH=\"$PARAMETER_FILE\")")
	}
	if commandIndex(step.Run, "PARAMETERS_PATH=$RUNNER_TEMP/${STACK_NAME}.params.json") < 0 {
		t.Errorf("有映像參數的 stack 必須傳入補上映像參數的複本 (PARAMETERS_PATH=\"$RUNNER_TEMP/${STACK_NAME}.params.json\")")
	}
	jqCommands := findCommands(step.Run, "jq")
	if len(jqCommands) != 1 {
		t.Fatalf("更新 stack 的步驟必須剛好有一個 jq 指令 (把映像參數補進參數檔的複本)，實際有 %d 個", len(jqCommands))
	}
	jq := jqCommands[0]
	redirect := slices.Index(jq, ">")
	if len(jq) < 2 || !strings.Contains(jq[1], "ParameterKey: env.IMAGE_PARAMETER") || !strings.Contains(jq[1], "ParameterValue: env.IMAGE_URI") {
		t.Errorf("jq 必須把 ParameterKey (取自 IMAGE_PARAMETER) 與 ParameterValue (取自 IMAGE_URI) 補進參數檔，實際的 jq 指令是 %q", jq)
	}
	if redirect < 0 || !slices.Contains(jq[:redirect], "$PARAMETER_FILE") || redirect+1 >= len(jq) || jq[redirect+1] != "$PARAMETERS_PATH" {
		t.Errorf("jq 必須讀取清單裡的參數檔 $PARAMETER_FILE，並以 > 寫到 $PARAMETERS_PATH (傳給 deploy 的複本)，實際的 jq 指令是 %q", jq)
	}
	exportIndex := commandIndex(step.Run, "export", "IMAGE_PARAMETER")
	guardIndex := commandIndex(step.Run, "[", "-n", "$IMAGE_PARAMETER", "]")
	jqIndex := commandIndex(step.Run, "jq")
	if exportIndex < 0 || guardIndex < 0 || guardIndex > exportIndex || exportIndex > jqIndex {
		t.Errorf("jq 必須只在 stack 有映像參數時執行 (判斷位置 %d)，而且在 export IMAGE_PARAMETER (位置 %d) 之後 (jq 位置 %d)", guardIndex, exportIndex, jqIndex)
	}
	if strings.Contains(step.Run, "PythonImageUri") || strings.Contains(step.Run, "GoImageUri") {
		t.Errorf("映像參數名稱由呼叫端傳入的 stacks 決定，reusable workflow 不能寫死任何元件的映像參數名稱")
	}

	// 呼叫端傳入的清單：只更新 photo-resources 一個正式 stack，它接收映像
	stacks, problems := parseStackLines(backendCallerInputs(t)["stacks"])
	for _, problem := range problems {
		t.Errorf("呼叫端傳入的 stacks 不符規定：%s", problem)
	}
	if !slices.Equal(stacks, backendProductionStacks) {
		t.Errorf("呼叫端只能更新 %v，實際傳入的是 %v", backendProductionStacks, stacks)
	}
}

// TestBackendCDParameterFilesMatchTemplates 確認 Backend CD 傳入的正式參數檔和它的模板對得上：
// 參數檔存在、是正式環境 (Environment 是 prod)、每個參數都是模板宣告過的參數；
// 映像參數 PythonImageUri 只在 photo-resources 模板宣告，而且不在參數檔裡 (部署時才知道映像)。
func TestBackendCDParameterFilesMatchTemplates(t *testing.T) {
	for _, stack := range backendProductionStacks {
		t.Run(stack.Name, func(t *testing.T) {
			parametersPath, err := contract.RepoPath(stack.ParameterFile)
			if err != nil {
				t.Fatalf("找不到參數檔 %s：%v", stack.ParameterFile, err)
			}
			parameters, err := contract.LoadParameterFile(parametersPath)
			if err != nil {
				t.Fatalf("讀取參數檔 %s 失敗：%v", stack.ParameterFile, err)
			}
			templatePath, err := contract.RepoPath(stack.Template)
			if err != nil {
				t.Fatalf("找不到模板 %s：%v", stack.Template, err)
			}
			template, err := contract.LoadTemplate(templatePath)
			if err != nil {
				t.Fatalf("載入模板 %s 失敗：%v", stack.Template, err)
			}

			if parameters["Environment"] != "prod" {
				t.Errorf("%s 的 Environment 必須是 prod，實際是 %q：Backend CD 不能把測試環境的參數檔傳給正式 stack", stack.ParameterFile, parameters["Environment"])
			}
			for _, name := range slices.Sorted(maps.Keys(parameters)) {
				if _, declared := template.Parameters[name]; !declared {
					t.Errorf("參數檔 %s 的參數 %s 沒有在模板 %s 宣告，CloudFormation 會拒絕這次部署", stack.ParameterFile, name, stack.Template)
				}
			}
			if _, inFile := parameters[backendImageParameter]; inFile {
				t.Errorf("參數檔 %s 不能含有 %s：映像位置每次部署都不同，由 workflow 在部署時傳入", stack.ParameterFile, backendImageParameter)
			}
			if _, declared := template.Parameters[backendImageParameter]; declared != stack.GetsImage() {
				t.Errorf("模板 %s 是否宣告 %s：預期 %v，實際 %v", stack.Template, backendImageParameter, stack.GetsImage(), declared)
			}
		})
	}
}

// spectra-scenario: delivery-pipelines / Release a new backend version
// spectra-scenario: delivery-pipelines / Do not release after a failed stack update
// TestBackendCDReleasesOnlyAfterDeploy 確認 release job 只在 deploy 成功後才執行，
// 而且 tag 與 Release 只由 release job 在已部署的 commit 上建立 (沿用本地 action 並傳對輸入，標題是「<呼叫端傳入的元件名稱> v<版號>」)：
// deploy 的任何步驟失敗都會讓 workflow 失敗 (沒有 continue-on-error 或 || true)，所以不會建立 tag 與 Release。
func TestBackendCDReleasesOnlyAfterDeploy(t *testing.T) {
	workflow, steps := loadBackendCD(t)

	if needs := jobNeeds(t, mustJob(t, workflow, "release"), "release"); !slices.Equal(needs, []string{"deploy"}) {
		t.Errorf("release job 必須只依賴 deploy，實際是 %q", needs)
	}
	for _, jobName := range backendCDJobs {
		if value, has := textAt(mustJob(t, workflow, jobName), "continue-on-error"); has {
			t.Errorf("job %s 設了 continue-on-error (%s)：失敗必須讓 workflow 失敗", jobName, value)
		}
		for _, step := range steps[jobName] {
			if step.ContinueOnError != "" {
				t.Errorf("job %s 的步驟 %q 設了 continue-on-error (%s)：失敗必須讓 workflow 失敗", jobName, step.Name, step.ContinueOnError)
			}
		}
	}
	for _, step := range steps["deploy"] {
		if commandIndex(step.Run, "true") >= 0 || commandIndex(step.Run, ":") >= 0 {
			t.Errorf("deploy job 的步驟 %q 以 || true 之類的寫法吞掉失敗：部署失敗時不能繼續發版", step.Name)
		}
	}
	for _, jobName := range []string{"build", "deploy"} {
		for _, step := range steps[jobName] {
			if strings.HasPrefix(step.Uses, "./.github/actions/create-release") {
				t.Errorf("job %s 呼叫了 create-release：tag 與 Release 只能由 release job 建立", jobName)
			}
			if len(findCommands(step.Run, "git", "tag")) > 0 || len(findCommands(step.Run, "git", "push")) > 0 || len(findCommands(step.Run, "gh")) > 0 {
				t.Errorf("job %s 的步驟 %q 建立 tag 或 Release：只能由 release job 在部署成功後建立", jobName, step.Name)
			}
		}
	}

	if outputVersion, _ := textAt(mustJob(t, workflow, "deploy"), "outputs", "version"); outputVersion != "${{ needs.build.outputs.version }}" {
		t.Errorf("deploy job 必須把 build 的版號輸出轉給 release，實際是 %q", outputVersion)
	}
	if outputTag, _ := textAt(mustJob(t, workflow, "deploy"), "outputs", "tag"); outputTag != "${{ needs.build.outputs.tag }}" {
		t.Errorf("deploy job 必須把 build 的 tag 名稱輸出轉給 release，實際是 %q", outputTag)
	}

	releaseSteps := steps["release"]
	notes, ok := findStep(releaseSteps, func(step stepView) bool {
		return step.Uses == "./.github/actions/generate-release-notes"
	})
	if !ok {
		t.Fatalf("release job 必須沿用本地 action generate-release-notes 產生 Release Notes")
	}
	create, ok := findStep(releaseSteps, func(step stepView) bool {
		return step.Uses == "./.github/actions/create-release"
	})
	if !ok {
		t.Fatalf("release job 必須沿用本地 action create-release 建立 tag 與 Release")
	}
	if notes.Index >= create.Index || create.Index != len(releaseSteps)-1 {
		t.Errorf("release job 必須先產生 Release Notes，建立 tag 與 Release 是最後一個步驟")
	}
	for _, step := range []stepView{notes, create} {
		requireActionInputs(t, step)
		if step.With["tag"] != "${{ needs.deploy.outputs.tag }}" {
			t.Errorf("步驟 %q 的 tag 必須取自 deploy job 的輸出，實際是 %q", step.Name, step.With["tag"])
		}
	}
	if create.With["title"] != backendReleaseTitle {
		t.Errorf("Release 標題必須是 %s (元件名稱取自呼叫端的輸入，版號取自 deploy job 的輸出)，實際是 %q", backendReleaseTitle, create.With["title"])
	}
	if got := backendCallerInputs(t)["component_name"]; got != "Backend" {
		t.Errorf("呼叫端傳入的 component_name 必須是 Backend (Release 標題是 Backend v<版號>)，實際是 %q", got)
	}
}

// spectra-scenario: delivery-pipelines / Release a new backend version
// TestBackendCDReleaseNotesCoverDeployedPaths 確認 Release Notes 的 commit 範圍涵蓋這次部署會帶動的所有路徑：
// reusable workflow 以 git log 把呼叫端傳入的路徑 (release_notes_paths，逐行放進陣列) 當範圍，上一個 tag 只在呼叫端傳入的 tag 前綴之中找；
// 呼叫端傳入後端程式、photo-resources 模板與它的兩個參數檔 (正式與測試)，這些路徑都真的存在，而且不含 AI 解析器模板；API Gateway 的檢查見 TestBackendCDLeavesAPIGatewayToPlatformCD。
func TestBackendCDReleaseNotesCoverDeployedPaths(t *testing.T) {
	_, steps := loadBackendCD(t)
	step, ok := findStep(steps["release"], func(candidate stepView) bool {
		return len(findCommands(candidate.Run, "git", "log")) > 0
	})
	if !ok {
		t.Fatalf("release job 必須以 git log 收集上一個 tag 之後的 commit")
	}
	logs := findCommands(step.Run, "git", "log")
	if len(logs) != 1 {
		t.Fatalf("收集 commit 的步驟必須剛好有一個 git log，實際有 %d 個", len(logs))
	}
	separator := slices.Index(logs[0], "--")
	if separator < 0 {
		t.Fatalf("git log 必須以 -- 限定路徑，實際的指令是 %q", logs[0])
	}
	logPaths := logs[0][separator+1:]
	if redirect := slices.Index(logPaths, ">"); redirect >= 0 {
		logPaths = logPaths[:redirect]
	}
	if !slices.Equal(logPaths, []string{"${PATHS[@]}"}) {
		t.Errorf("git log 的路徑必須是 \"${PATHS[@]}\" (呼叫端傳入的路徑)，實際是 %q", logPaths)
	}
	if step.Env["RELEASE_NOTES_PATHS"] != "${{ inputs.release_notes_paths }}" {
		t.Errorf("收集 commit 的步驟必須以 env 傳入 RELEASE_NOTES_PATHS=${{ inputs.release_notes_paths }}，實際是 %q", step.Env["RELEASE_NOTES_PATHS"])
	}
	if step.Env["TAG_PREFIX"] != "${{ inputs.tag_prefix }}" {
		t.Errorf("收集 commit 的步驟必須以 env 傳入 TAG_PREFIX=${{ inputs.tag_prefix }}，實際是 %q", step.Env["TAG_PREFIX"])
	}
	if len(findCommands(step.Run, "git", "tag", "--list", "${TAG_PREFIX}*")) != 1 {
		t.Errorf("找上一個 tag 必須以 git tag --list \"${TAG_PREFIX}*\" 只在同一個元件的 tag 之中找")
	}
	// release 在 macOS runner 執行，內建的 bash 是 3.2 版：不能使用 mapfile 與關聯陣列
	if commandIndex(step.Run, "mapfile") >= 0 || commandIndex(step.Run, "readarray") >= 0 || strings.Contains(step.Run, "declare -A") {
		t.Errorf("release job 在 macOS runner 執行，內建的 bash 是 3.2 版，收集 commit 的步驟不能使用 mapfile、readarray 與關聯陣列")
	}

	paths := inputLines(backendCallerInputs(t)["release_notes_paths"])
	want := append([]string{"apps/backend"}, backendSharedTemplates...)
	want = append(want, backendSharedParameterFiles...)
	for _, path := range want {
		if !slices.Contains(paths, path) {
			t.Errorf("Release Notes 的路徑缺少 %s，實際傳入的路徑是 %q", path, paths)
		}
	}
	for _, path := range paths {
		if strings.Contains(path, "ai-parser") {
			t.Errorf("Release Notes 的路徑不能含 AI 解析器的檔案 (%s)：它不屬於後端 Python 版本", path)
		}
		fullPath, err := contract.RepoPath(path)
		if err != nil {
			t.Fatalf("找不到 repo 根目錄：%v", err)
		}
		if _, err := os.Stat(fullPath); err != nil {
			t.Errorf("Release Notes 的路徑 %s 不存在：%v", path, err)
		}
	}
}

// spectra-scenario: delivery-pipelines / Release a new backend version / Function settings come from the template
// TestBackendCDChangesNoFunctionSettings 確認 workflow 沒有任何 Lambda 或 IAM 指令：
// 函式的記憶體、逾時與環境變數、執行角色的政策都來自模板，不由 workflow 另外修改。
// workflow 裡唯一的 aws 指令只有 cloudformation deploy 與 ecr describe-images。
func TestBackendCDChangesNoFunctionSettings(t *testing.T) {
	_, steps := loadBackendCD(t)
	allowed := []string{"cloudformation deploy", "ecr describe-images"}
	forbiddenWords := []string{
		"update-function-code", "update-function-configuration",
		"create-policy", "create-policy-version", "attach-role-policy", "put-role-policy",
	}
	for _, jobName := range backendCDJobs {
		for _, step := range steps[jobName] {
			if strings.Contains(strings.ToLower(step.Name), "iam policy") {
				t.Errorf("job %s 有步驟 %q：執行角色的政策由模板管理，workflow 不能另外更新 IAM policy", jobName, step.Name)
			}
			for _, command := range shellCommands(step.Run) {
				if command[0] == "aws" {
					subcommand := ""
					if len(command) >= 3 {
						subcommand = command[1] + " " + command[2]
					}
					if !slices.Contains(allowed, subcommand) {
						t.Errorf("job %s 的步驟 %q 執行了 %q：workflow 只能使用 %q", jobName, step.Name, command, allowed)
					}
				}
				for _, token := range command {
					if slices.Contains(forbiddenWords, token) {
						t.Errorf("job %s 的步驟 %q 出現了 %s：函式設定與 IAM 政策只能由模板管理", jobName, step.Name, token)
					}
				}
			}
		}
	}
}

// spectra-scenario: delivery-pipelines / Leave the Python production stacks untouched by AI parser template changes
// spectra-scenario: infrastructure-environments / Keep Go resources out of the shared templates
// TestBackendCDDoesNotDeployAiParser 確認 Backend CD 沒有任何地方使用 AI 解析器模板 (infra/ai-parser.yaml)：
// 呼叫端與 reusable workflow 的任何文字都不含 ai-parser，
// 呼叫端部署的模板只有 photo-resources 模板，更新的 stack 只有一個正式 Python stack (prod-photo-resources)
// (reusable workflow 的部署指令以變數取得模板，部署哪些模板由呼叫端傳入的清單決定)。
func TestBackendCDDoesNotDeployAiParser(t *testing.T) {
	caller := loadBackendCaller(t)
	reusable, _ := loadBackendCD(t)
	for _, workflow := range []*contract.Workflow{caller, reusable} {
		for _, text := range allTexts(workflow.Document) {
			lowered := strings.ToLower(text)
			if strings.Contains(lowered, "ai-parser") || strings.Contains(lowered, "aiparser") {
				t.Errorf("Backend CD 不能使用 AI 解析器模板或 stack，但 %s 出現了 %q", workflow.Path, redactDigits(text))
			}
		}
	}

	stacks, _ := parseStackLines(backendCallerInputs(t)["stacks"])
	for _, stack := range stacks {
		if !slices.Contains(backendSharedTemplates, stack.Template) {
			t.Errorf("呼叫端只能部署 %q，實際傳入的模板是 %q (stack %s)", backendSharedTemplates, stack.Template, stack.Name)
		}
		if !slices.ContainsFunc(backendProductionStacks, func(allowed productionStack) bool { return allowed.Name == stack.Name }) {
			t.Errorf("呼叫端只能更新正式的 photo-resources stack (prod-photo-resources)，實際傳入了 %s", stack.Name)
		}
	}
}

// TestBackendCDSecretsAndVariablesAreScoped 確認 secret 與 variable 的讀取範圍：
// reusable workflow 中，AWS_ACCOUNT_ID 只有 deploy job 讀取，release job 只讀 lkai 的金鑰，build job 什麼都不讀，
// 三個 job 都不讀取任何 variable (區域由呼叫端以輸入傳入，不依賴 environment 的變數)；
// workflow 與 job 層級的 env 不含 secret，舊版讀取的長期金鑰與 repository secret 名稱在兩個 workflow 都不再出現；
// 呼叫端不讀取任何 variable，只讀取指名傳入的五個 secret (AWS_ACCOUNT_ID 加四個 lkai 金鑰)。
func TestBackendCDSecretsAndVariablesAreScoped(t *testing.T) {
	workflow, _ := loadBackendCD(t)

	for _, jobName := range backendCDJobs {
		texts := allTexts(mustJob(t, workflow, jobName))
		for _, name := range referencedNames(secretReference, texts) {
			if !slices.Contains(backendSecretScopes[jobName], name) {
				t.Errorf("job %s 不能讀取 secret %s，它只能讀取 %q", jobName, name, backendSecretScopes[jobName])
			}
		}
		for _, name := range referencedNames(varReference, texts) {
			if !slices.Contains(backendVariableScopes[jobName], name) {
				t.Errorf("job %s 不能讀取 variable %s，它只能讀取 %q", jobName, name, backendVariableScopes[jobName])
			}
		}
		envNode, _ := contract.Lookup(mustJob(t, workflow, jobName), "env")
		for _, text := range allTexts(envNode) {
			if strings.Contains(text, "secrets.") {
				t.Errorf("job %s 的 job 層級 env 不能放 secret (%q)：只在需要的步驟傳入", jobName, redactDigits(text))
			}
		}
	}

	workflowEnv, _ := contract.Lookup(workflow.Document, "env")
	for _, text := range allTexts(workflowEnv) {
		if strings.Contains(text, "secrets.") || strings.Contains(text, "vars.") {
			t.Errorf("workflow 層級的 env 不能讀取 secret 或 variable (%q)", redactDigits(text))
		}
	}

	caller := loadBackendCaller(t)
	callerTexts := allTexts(caller.Document)
	if names := referencedNames(varReference, callerTexts); len(names) != 0 {
		t.Errorf("呼叫端不能讀取 variable (呼叫的 job 沒有 environment，讀不到 environment 的變數)，實際讀取了 %q", names)
	}
	if got, want := referencedNames(secretReference, callerTexts), slices.Sorted(slices.Values(backendCallerSecrets)); !slices.Equal(got, want) {
		t.Errorf("呼叫端只能讀取指名傳入的 secret %q，實際讀取了 %q", want, got)
	}

	for _, each := range []*contract.Workflow{caller, workflow} {
		for _, text := range allTexts(each.Document) {
			for _, name := range backendLegacyNames {
				if strings.Contains(text, name) {
					t.Errorf("%s 不能再出現舊版的長期金鑰或 repository secret %s (出現在 %q)", each.Path, name, redactDigits(text))
				}
			}
		}
	}
}

// TestBackendCDKeepsAccountIdentifiersOut 確認呼叫端與 reusable workflow 都不寫入帳號 ID：
// 沒有 12 位數字，IAM ARN 的帳號欄位一律是 secrets.AWS_ACCOUNT_ID 的運算式。
func TestBackendCDKeepsAccountIdentifiersOut(t *testing.T) {
	reusable, _ := loadBackendCD(t)
	for _, workflow := range []*contract.Workflow{loadBackendCaller(t), reusable} {
		for _, text := range allTexts(workflow.Document) {
			if accountIDDigits.MatchString(text) {
				t.Errorf("%s 不能出現 12 位數字 (可能是帳號 ID，以下內容已遮蔽連續數字，以免公開的 CI log 洩漏)：%q", workflow.Path, redactDigits(text))
			}
			for _, match := range iamARNAccount.FindAllStringSubmatch(text, -1) {
				if match[1] != backendAccountIDExpression {
					t.Errorf("IAM ARN 的帳號欄位必須是 %s，實際是 %q (出現在 %s 的 %q；連續數字已遮蔽，以免公開的 CI log 洩漏)", backendAccountIDExpression, redactDigits(match[1]), workflow.Path, redactDigits(text))
				}
			}
		}
	}
}

// TestBackendCDShellScriptsDoNotExpandExpressions 確認所有 run 都不直接展開 ${{ }}：
// 運算式的值一律先以 env 傳入，再用 shell 變數取用，避免輸入內容被當成指令執行
// (呼叫端傳入的輸入也一樣，不能直接展開在 run 裡)。
func TestBackendCDShellScriptsDoNotExpandExpressions(t *testing.T) {
	_, steps := loadBackendCD(t)
	for _, jobName := range backendCDJobs {
		for _, step := range steps[jobName] {
			if strings.Contains(step.Run, "${{") {
				t.Errorf("job %s 的步驟 %q 在 run 裡直接展開了 ${{ }}，請改以 env 傳入", jobName, step.Name)
			}
		}
	}
}

// inputPatternCase 是 TestDeployComponentWorkflowValidatesInputs 的一組輸入驗證規則與測試值。
type inputPatternCase struct {
	// name 是 require_match 檢查的輸入名稱 (require_path 裡以 $1 代表)。
	name string
	// accept 是必須通過驗證的值。
	accept []string
	// reject 是必須被擋下的值。
	reject []string
}

// TestDeployComponentWorkflowValidatesInputs 確認 build job 在建置之前就嚴格驗證呼叫端傳入的輸入：
// 驗證步驟排在 checkout 與確認 main 之後、版號步驟之前，格式不符時 exit 1 而且不能放行；
// reusable workflow 宣告的每個輸入都以 ${{ inputs.<名稱> }} 接進這個步驟 (或 workflow 層級的 env)，新增輸入卻漏了驗證會讓測試失敗；
// 每個輸入都有對應的檢查 (路徑、多行路徑、單一值的格式)，而且從 workflow 取出的格式 (正規表示式) 對合法與不合法的值判斷正確
// (三個映像輸入的檢查只在三個都填時執行，放在 if 區塊裡，仍找得到；都填或都不填的規則見 TestDeployComponentWorkflowRequiresAllOrNoImageInputs)；
// stacks 的格式 (STACK_PATTERN) 與測試使用的 stackLinePattern 逐字相同 (模板只能在 infra/ 根目錄或 infra/platform/，見 TestDeployComponentWorkflowStackTemplatePath)。
func TestDeployComponentWorkflowValidatesInputs(t *testing.T) {
	workflow, steps := loadBackendCD(t)
	validate := mustStepByName(t, steps["build"], "build", "Validate inputs")
	version := mustStepByID(t, steps["build"], "build", "version")
	if validate.Index < 2 || validate.Index >= version.Index {
		t.Errorf("驗證輸入的步驟 (第 %d 個) 必須在 checkout 與確認 main 兩個步驟之後、版號步驟 (第 %d 個) 之前", validate.Index+1, version.Index+1)
	}
	buildStep, ok := findStep(steps["build"], func(step stepView) bool {
		return len(findCommands(step.Run, "docker", "build")) > 0
	})
	if !ok || validate.Index >= buildStep.Index {
		t.Errorf("驗證輸入的步驟必須在 docker build 之前：設定錯誤要在建置映像之前就被發現")
	}
	if commandIndex(validate.Run, "set", "-euo", "pipefail") != 0 {
		t.Errorf("驗證輸入的步驟必須以 set -euo pipefail 開頭")
	}
	if commandIndex(validate.Run, "exit", "1") < 0 {
		t.Errorf("輸入不符規定時，驗證輸入的步驟必須 exit 1")
	}
	if commandIndex(validate.Run, "true") >= 0 || commandIndex(validate.Run, ":") >= 0 {
		t.Errorf("驗證輸入的步驟不能以 || true 之類的寫法放行")
	}

	// 每個宣告的輸入都要接進驗證步驟 (或 workflow 層級的 env，由驗證步驟取用)
	envNode, _ := contract.Lookup(workflow.Document, "env")
	texts := append(allTexts(envNode), slices.Collect(maps.Values(validate.Env))...)
	wired := referencedNames(inputReference, texts)
	for _, name := range slices.Sorted(maps.Keys(workflowCallDeclarations(workflow, "inputs"))) {
		if !slices.Contains(wired, name) {
			t.Errorf("輸入 %s 沒有接進驗證輸入的步驟：新增的輸入必須在這裡驗證格式", name)
		}
	}

	// 每個輸入都有對應的檢查
	for _, call := range [][]string{
		{"require_path", "version_file", "$VERSION_FILE"},
		{"require_path", "dockerfile_path", "$DOCKERFILE_PATH"},
		{"require_path", "build_context", "$BUILD_CONTEXT"},
		{"require_path_lines", "release_notes_paths", "$RELEASE_NOTES_PATHS", "yes"},
		{"require_path_lines", "skip_notice_paths", "$SKIP_NOTICE_PATHS", "no"},
	} {
		if commandIndex(validate.Run, call...) < 0 {
			t.Errorf("驗證輸入的步驟缺少檢查 %q", call)
		}
	}

	// 取出單一值的格式，確認合法與不合法的值都判斷正確；require_path 內部的 require_match 以 $1 代表輸入名稱，那是路徑的格式
	patterns := map[string]string{}
	for _, command := range shellCommands(validate.Run) {
		if len(command) == 4 && command[0] == "require_match" {
			patterns[command[1]] = command[3]
		}
	}
	cases := []inputPatternCase{
		{"component_name", []string{"Backend", "Backend Go"}, []string{"", "Backend;", "1Backend", "Backend-Go"}},
		{"version_format", []string{"pyproject", "plain-text"}, []string{"", "toml", "pyproject2", "Pyproject"}},
		{"tag_prefix", []string{"backend-v", "backend-go-v"}, []string{"", "backend", "backend-v1", "Backend-v", "-v"}},
		{"ecr_repository", []string{backendRepositoryName}, []string{"", "Upper", "-name", "a/b", "name:tag"}},
		{"aws_region", []string{backendRegion, "us-east-1"}, []string{"", "AP-NORTHEAST-1", "ap-northeast", "northeast-1"}},
		{"on_tag_exists", []string{"fail", "skip"}, []string{"", "ignore", "failskip", "Fail"}},
		{"$1", []string{"apps/backend/pyproject.toml", "apps/backend-go/VERSION", "infra/params/prod-ai-parser.json"}, []string{"", "/etc/passwd", "-rf", "a b", "a;b", "a$b"}},
	}
	for _, c := range cases {
		pattern, found := patterns[c.name]
		if !found {
			t.Errorf("驗證輸入的步驟缺少對 %s 的 require_match 檢查", c.name)
			continue
		}
		compiled, err := regexp.Compile(pattern)
		if err != nil {
			t.Errorf("%s 的格式 %q 不是合法的正規表示式：%v", c.name, pattern, err)
			continue
		}
		for _, value := range c.accept {
			if !compiled.MatchString(value) {
				t.Errorf("%s 的格式 %q 必須接受 %q", c.name, pattern, value)
			}
		}
		for _, value := range c.reject {
			if compiled.MatchString(value) {
				t.Errorf("%s 的格式 %q 必須擋下 %q", c.name, pattern, value)
			}
		}
	}

	// stacks 的格式與測試使用的格式逐字相同
	stackPattern, _ := shellAssignmentValue(validate.Run, "STACK_PATTERN")
	if stackPattern != stackLinePattern {
		t.Errorf("驗證輸入的步驟的 STACK_PATTERN 必須和測試的 stackLinePattern 逐字相同：\n實際 %q\n預期 %q", stackPattern, stackLinePattern)
	}
}

// shellIfBlock 在 run 裡找出以 header 為開頭那一行的 if 區塊 (header 是 if 那一行去掉前後空白後的完整內容，例如 if [ "$X" -eq 3 ]; then)，
// 回傳區塊裡的每一行 (inside，不含 if 那一行與結尾的 fi) 與區塊以外的每一行 (outside)。
// 區塊的結尾是往後第一個縮排和 if 那一行相同的 fi (縮排比較深的 fi 屬於巢狀的 if)。
// run 裡找不到 header 或找不到結尾的 fi 時 found 是 false。header 在 run 裡出現多次時只取第一次。
func shellIfBlock(run, header string) (inside, outside []string, found bool) {
	lines := strings.Split(run, "\n")
	// start 是 if 那一行的位置，-1 代表找不到
	start := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == header {
			start = i
			break
		}
	}
	if start < 0 {
		return nil, lines, false
	}
	// indent 是 if 那一行的縮排，結尾的 fi 必須有相同的縮排
	indent := lines[start][:len(lines[start])-len(strings.TrimLeft(lines[start], " \t"))]
	for end := start + 1; end < len(lines); end++ {
		if strings.TrimRight(lines[end], " \t\r") == indent+"fi" {
			outside = append(outside, lines[:start]...)
			outside = append(outside, lines[end+1:]...)
			return lines[start+1 : end], outside, true
		}
	}
	return nil, lines, false
}

// shellBlockFails 判斷一段指令 (例如 shellIfBlock 回傳的區塊內容) 有沒有會讓步驟失敗的指令：
// 呼叫 fail_input (驗證輸入的步驟定義的函式，印出原因後 exit 1)，或直接 exit 1。
func shellBlockFails(lines []string) bool {
	run := strings.Join(lines, "\n")
	return len(findCommands(run, "fail_input")) > 0 || commandIndex(run, "exit", "1") >= 0
}

// spectra-scenario: delivery-pipelines / Release a platform version
// TestDeployComponentWorkflowRequiresAllOrNoImageInputs 確認驗證輸入的步驟要求三個映像輸入「都填或都不填」，不放過只填一部分的模糊狀態：
//   - 以 for 迴圈把 $DOCKERFILE_PATH、$BUILD_CONTEXT、$IMAGE_NAME 中不是空字串的 (-n) 算進 IMAGE_INPUT_COUNT (從 0 開始)；
//   - 填寫的數量不是 0 也不是 3 時 (IMAGE_INPUT_COUNT -ne 0 且 -ne 3) 以 fail_input 失敗，而且這個判斷在映像輸入的格式檢查與 stacks 的檢查之前；
//   - 格式檢查 (dockerfile_path、build_context 的路徑格式，ecr_repository 的名稱格式) 與檔案存在檢查 (Dockerfile 是檔案、建置目錄是目錄)
//     只在三個都填時 (IMAGE_INPUT_COUNT -eq 3) 執行，而且都在這個 if 區塊裡，沒有映像時不會對空字串誤判失敗；
//   - 其他輸入 (版號檔、區域、tag 前綴、Release Notes 路徑等) 的檢查不受影響，不論有沒有映像都執行。
//
// 這個測試讀的是腳本的文字，只能確認結構 (有 for 迴圈、有 IMAGE_INPUT_COUNT=0、有 -n 判斷、判斷與檢查的先後順序)，看不出「判斷成立時真的有累加」：
// 累加那一行被改成不做事時，這裡的檢查仍然全部通過。實際執行腳本、確認八種填寫組合的結果的測試是 TestDeployComponentValidateInputsRunsAllOrNoImageInputs
// (image_inputs_behavior_test.go，unix 專用)，兩個測試互補，這個文字檢查保留，在沒有 bash 的環境仍然守住結構。
func TestDeployComponentWorkflowRequiresAllOrNoImageInputs(t *testing.T) {
	_, steps := loadBackendCD(t)
	validate := mustStepByName(t, steps["build"], "build", "Validate inputs")

	// 計算填寫的數量：三個映像輸入逐一檢查是不是空字串
	wantLoop := []string{"for", "IMAGE_INPUT", "in", "$DOCKERFILE_PATH", "$BUILD_CONTEXT", "$IMAGE_NAME"}
	if loops := findCommands(validate.Run, "for"); len(loops) != 1 || !slices.Equal(loops[0], wantLoop) {
		t.Errorf("驗證輸入的步驟必須以一個 for 迴圈走過三個映像輸入 (%q)，實際的 for 指令是 %q", wantLoop, loops)
	}
	countIndex := commandIndex(validate.Run, "IMAGE_INPUT_COUNT=0")
	if countIndex < 0 {
		t.Errorf("驗證輸入的步驟必須先把 IMAGE_INPUT_COUNT 設成 0，再逐一累加填寫的映像輸入")
	}
	if commandIndex(validate.Run, "[", "-n", "$IMAGE_INPUT", "]") < 0 {
		t.Errorf("驗證輸入的步驟必須以 [ -n \"$IMAGE_INPUT\" ] 判斷每個映像輸入有沒有填 (空字串才算沒填)")
	}

	// 只填一部分：數量不是 0 也不是 3 就失敗
	partial := `if [ "$IMAGE_INPUT_COUNT" -ne 0 ] && [ "$IMAGE_INPUT_COUNT" -ne 3 ]; then`
	if body, _, found := shellIfBlock(validate.Run, partial); !found {
		t.Errorf("驗證輸入的步驟必須有 %s 的區塊：填寫的數量只能是 0 或 3", partial)
	} else if !shellBlockFails(body) {
		t.Errorf("填寫的數量不是 0 也不是 3 時，驗證輸入的步驟必須失敗 (fail_input 或 exit 1)，區塊的內容是 %q", body)
	}

	// 三個都填時才檢查格式與檔案存在，而且這些檢查都在 if 區塊裡
	withImage := `if [ "$IMAGE_INPUT_COUNT" -eq 3 ]; then`
	inside, outside, found := shellIfBlock(validate.Run, withImage)
	if !found {
		t.Fatalf("驗證輸入的步驟必須有 %s 的區塊：映像輸入的格式與檔案存在檢查只在三個都填時執行", withImage)
	}
	insideRun, outsideRun := strings.Join(inside, "\n"), strings.Join(outside, "\n")
	for _, call := range [][]string{
		{"require_path", "dockerfile_path", "$DOCKERFILE_PATH"},
		{"require_path", "build_context", "$BUILD_CONTEXT"},
		{"require_match", "ecr_repository", "$IMAGE_NAME"},
		{"[", "!", "-f", "$DOCKERFILE_PATH", "]"},
		{"[", "!", "-d", "$BUILD_CONTEXT", "]"},
	} {
		if commandIndex(insideRun, call...) < 0 {
			t.Errorf("三個映像輸入都填時的區塊必須包含檢查 %q", call)
		}
		if commandIndex(outsideRun, call...) >= 0 {
			t.Errorf("檢查 %q 不能在三個都填的區塊之外：沒有映像時這些輸入是空字串，檢查會誤判失敗", call)
		}
	}
	if countIndex >= 0 && commandIndex(validate.Run, "require_path", "dockerfile_path", "$DOCKERFILE_PATH") < countIndex {
		t.Errorf("映像輸入的檢查必須在計算填寫數量 (IMAGE_INPUT_COUNT=0) 之後")
	}
	if partialAt, withImageAt := strings.Index(validate.Run, partial), strings.Index(validate.Run, withImage); partialAt < 0 || partialAt > withImageAt {
		t.Errorf("「填寫的數量不是 0 也不是 3」的判斷必須在映像輸入的格式與檔案存在檢查之前，這樣只填一部分時先以數量的錯誤訊息失敗")
	}

	// 其他輸入的檢查不受影響：不論有沒有映像都執行 (在映像區塊之外)
	for _, call := range [][]string{
		{"require_path", "version_file", "$VERSION_FILE"},
		{"require_match", "aws_region", "$REGION"},
		{"require_match", "on_tag_exists", "$ON_TAG_EXISTS"},
		{"require_path_lines", "release_notes_paths", "$RELEASE_NOTES_PATHS", "yes"},
		{"[", "!", "-f", "$VERSION_FILE", "]"},
	} {
		if commandIndex(outsideRun, call...) < 0 {
			t.Errorf("檢查 %q 必須在三個都填的區塊之外：版號檔、區域等輸入不論有沒有映像都要檢查", call)
		}
	}
}

// spectra-scenario: delivery-pipelines / Release a platform version
// TestDeployComponentWorkflowMatchesStacksWithImage 確認驗證輸入的步驟把 stacks 接收映像的情形，和「有沒有映像」對上，兩者對不上就在建置之前失敗：
//   - 有映像 (IMAGE_INPUT_COUNT -eq 3) 卻沒有任何 stack 接收映像 (IMAGE_STACK_COUNT -eq 0) 時失敗：建好的映像不會被部署；
//   - 沒有映像 (IMAGE_INPUT_COUNT -eq 0) 卻有 stack 接收映像 (IMAGE_STACK_COUNT -gt 0) 時失敗：沒有映像位置可以傳給它；
//   - 兩項判斷都在逐行檢查 stacks 的迴圈之後 (迴圈結束才知道接收映像的 stack 有幾個)；
//   - 過去不分有沒有映像、一律要求至少一個 stack 接收映像的寫法不能留下，否則沒有映像的發版線永遠通不過驗證。
func TestDeployComponentWorkflowMatchesStacksWithImage(t *testing.T) {
	_, steps := loadBackendCD(t)
	validate := mustStepByName(t, steps["build"], "build", "Validate inputs")

	loopEnd := strings.Index(validate.Run, `done <<< "$STACKS"`)
	if loopEnd < 0 {
		t.Fatalf("驗證輸入的步驟必須以 done <<< \"$STACKS\" 逐行檢查 stacks 輸入")
	}
	for _, guard := range []string{
		`if [ "$IMAGE_INPUT_COUNT" -eq 3 ] && [ "$IMAGE_STACK_COUNT" -eq 0 ]; then`,
		`if [ "$IMAGE_INPUT_COUNT" -eq 0 ] && [ "$IMAGE_STACK_COUNT" -gt 0 ]; then`,
	} {
		body, _, found := shellIfBlock(validate.Run, guard)
		if !found {
			t.Errorf("驗證輸入的步驟必須有 %s 的區塊", guard)
			continue
		}
		if !shellBlockFails(body) {
			t.Errorf("%s 成立時驗證輸入的步驟必須失敗 (fail_input 或 exit 1)，區塊的內容是 %q", guard, body)
		}
		if at := strings.Index(validate.Run, guard); at < loopEnd {
			t.Errorf("%s 必須在逐行檢查 stacks 的迴圈結束之後：迴圈結束才知道接收映像的 stack 有幾個", guard)
		}
	}

	// 不分有沒有映像、一律要求至少一個 stack 接收映像的舊寫法不能回來
	if _, _, found := shellIfBlock(validate.Run, `if [ "$IMAGE_STACK_COUNT" -eq 0 ]; then`); found {
		t.Errorf(`驗證輸入的步驟不能再有 if [ "$IMAGE_STACK_COUNT" -eq 0 ]; then：沒有映像的發版線沒有任何 stack 接收映像，這樣寫會讓它永遠通不過驗證`)
	}
}

// spectra-scenario: delivery-pipelines / Release a platform version
// TestDeployComponentWorkflowStackTemplatePath 確認 stacks 輸入的模板欄位是白名單：只能放在 infra/ 根目錄，或 infra/platform/ (平台發版線的 infra/platform/api-gateway.yaml)，
// 從 workflow 驗證輸入的步驟取出 STACK_PATTERN，
// 接受 infra/x.yaml、infra/platform/x.yaml 與 infra/platform/api-gateway.yaml，
// 不接受 infra/params/、infra/contract/、其他子目錄 (例如 infra/platform-2/)、兩層子目錄 (infra/a/b/x.yaml)、.. (infra/../x.yaml)、含大寫或底線的子目錄、infra/ 之外的路徑；
// stack 必須是 prod- 開頭、參數檔必須是 infra/params/prod-*.json 的規則不變。
// 新增發版線的模板目錄時，要同時改 workflow 的 STACK_PATTERN 與 stackLinePattern (兩者逐字相同)，並在這裡補案例。
// STACK_PATTERN 與測試使用的 stackLinePattern 逐字相同，由 TestDeployComponentWorkflowValidatesInputs 檢查。
func TestDeployComponentWorkflowStackTemplatePath(t *testing.T) {
	_, steps := loadBackendCD(t)
	validate := mustStepByName(t, steps["build"], "build", "Validate inputs")
	pattern, found := shellAssignmentValue(validate.Run, "STACK_PATTERN")
	if !found {
		t.Fatalf("驗證輸入的步驟沒有 STACK_PATTERN")
	}
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		t.Fatalf("STACK_PATTERN %q 不是合法的正規表示式：%v", pattern, err)
	}

	// line 組出一行 stacks 輸入：正式 stack、正式參數檔、不接收映像，模板換成指定的路徑
	line := func(template string) string {
		return "prod-example|" + template + "|infra/params/prod-example.json|"
	}
	for _, template := range []string{
		"infra/photo-resources.yaml",
		"infra/x.yaml",
		"infra/platform/api-gateway.yaml",
		"infra/platform/x.yaml",
	} {
		if !compiled.MatchString(line(template)) {
			t.Errorf("STACK_PATTERN 必須接受模板 %q：模板只能在 infra/ 根目錄或 infra/platform/ 底下", template)
		}
	}
	for _, template := range []string{
		"infra/platform-2/api-gateway.yaml",
		"infra/params/x.yaml",
		"infra/contract/x.yaml",
		"infra/other/x.yaml",
		"infra/a/b/x.yaml",
		"infra/platform/a/x.yaml",
		"infra/../x.yaml",
		"infra/../platform/x.yaml",
		"infra/platform/../x.yaml",
		"infra/./x.yaml",
		"infra/Platform/x.yaml",
		"infra/my_platform/x.yaml",
		"infra//x.yaml",
		"infra/platform/",
		"infra/platform/x.yml",
		"apps/x.yaml",
		"apps/platform/x.yaml",
		"/infra/x.yaml",
		"x.yaml",
	} {
		if compiled.MatchString(line(template)) {
			t.Errorf("STACK_PATTERN 必須擋下模板 %q：模板只能在 infra/ 根目錄或 infra/platform/ 底下，其他子目錄與兩層以上的路徑都不接受", template)
		}
	}

	// 模板以外的欄位規則不變：白名單多收 platform/ 不能連帶放寬 stack 名稱與參數檔
	for _, rejected := range []string{
		"test-example|infra/platform/x.yaml|infra/params/prod-example.json|",
		"example|infra/platform/x.yaml|infra/params/prod-example.json|",
		"prod-example|infra/platform/x.yaml|infra/params/test-example.json|",
		"prod-example|infra/platform/x.yaml|infra/platform/prod-example.json|",
		"prod-example|infra/platform/x.yaml|infra/params/platform/prod-example.json|",
	} {
		if compiled.MatchString(rejected) {
			t.Errorf("STACK_PATTERN 必須擋下 %q：stack 必須是 prod- 開頭，參數檔必須是 infra/params/prod-*.json", rejected)
		}
	}
}

// backendJobNames 是 reusable workflow 三個 job 的 name：job 的 id 與名稱固定不變，沒有映像時兩個後端與其他呼叫端看到的 run 都和現在相同。
var backendJobNames = map[string]string{
	"build":   "Build image",
	"deploy":  "Deploy to production",
	"release": "Release Notes & GitHub Release",
}

// backendImageStepsOf 回傳 job 的步驟之中和映像有關的那些 (以步驟做的事判斷，不只看名稱)：
// 下載映像 artifact、以 docker load 載入映像、登入 ECR、推送映像 (docker push，或帶推送步驟 id 的步驟)。
func backendImageStepsOf(steps []stepView) []stepView {
	var found []stepView
	for _, step := range steps {
		if strings.HasPrefix(step.Uses, "actions/download-artifact@") ||
			strings.HasPrefix(step.Uses, "aws-actions/amazon-ecr-login@") ||
			step.ID == backendPushStepID ||
			len(findCommands(step.Run, "docker", "load")) > 0 ||
			len(findCommands(step.Run, "docker", "push")) > 0 {
			found = append(found, step)
		}
	}
	return found
}

// spectra-scenario: delivery-pipelines / Release a platform version
// TestDeployComponentWorkflowImageStepsNeedImage 確認沒有映像時不建置、不傳遞、不推送任何映像，其餘步驟照常執行：
//   - build job 的 Build Docker image、Save image to a file、Upload image artifact，if 同時要求「沒有略過」與「有映像」(ecr_repository 不是空字串)；
//     這三個步驟的 if 逐字等於 backendSkipStepCondition，那個逐字比對在 TestBackendCDReservesSkipForExistingTag，這裡只確認兩個條件都含有、而且沒有 ||；
//   - deploy job 的 Download image artifact、Load built image、Login to Amazon ECR、Push image to ECR，if 逐字等於 backendHasImageCondition
//     (和 build job 的逐字比對一樣)，多加任何文字 (例如 && false、|| 或 always()) 都會被擋下，沒有映像時這四個步驟都不執行；
//   - deploy job 其他的步驟 (含 Verify version is still declared on main、Verify deployed content still matches main、Check account ID secret、Configure AWS credentials、Update production stacks) 沒有 if，
//     不論有沒有映像都執行：版號關卡、帳號 ID 檢查、OIDC 與更新 stack 不能因為沒有映像而被略過；
//   - 三個 job 的 if 沒有映像條件 (沒有映像時 job 仍要執行)，job 的名稱不變 (Build image、Deploy to production、Release Notes & GitHub Release)。
func TestDeployComponentWorkflowImageStepsNeedImage(t *testing.T) {
	workflow, steps := loadBackendCD(t)

	// build job：建置、存檔、上傳要求沒有略過而且有映像
	for _, name := range []string{"Build Docker image", "Save image to a file", "Upload image artifact"} {
		step := mustStepByName(t, steps["build"], "build", name)
		clauses := conditionClauses(step.If)
		if !slices.Contains(clauses, backendNotSkippedCondition) {
			t.Errorf("build job 的步驟 %q 的 if 必須含有 %q (版號已發布而略過時不執行)，實際是 %q", name, backendNotSkippedCondition, step.If)
		}
		if !slices.Contains(clauses, backendHasImageCondition) {
			t.Errorf("build job 的步驟 %q 的 if 必須含有 %q (沒有映像時不執行)，實際是 %q", name, backendHasImageCondition, step.If)
		}
		if strings.Contains(step.If, "||") {
			t.Errorf("build job 的步驟 %q 的 if 不能有 ||：兩個條件必須同時成立才建置，實際是 %q", name, step.If)
		}
	}

	// deploy job：和映像有關的四個步驟的 if 逐字等於 backendHasImageCondition，其他步驟沒有 if
	imageSteps := backendImageStepsOf(steps["deploy"])
	wantNames := []string{"Download image artifact", "Load built image", "Login to Amazon ECR", "Push image to ECR"}
	gotNames := make([]string, 0, len(imageSteps))
	for _, step := range imageSteps {
		gotNames = append(gotNames, step.Name)
	}
	if !slices.Equal(gotNames, wantNames) {
		t.Errorf("deploy job 和映像有關的步驟必須依序是 %q，實際是 %q", wantNames, gotNames)
	}
	for _, step := range imageSteps {
		// 逐字比對已經排除 ||、狀態函式與其他條件，所以只需要這一個檢查
		if step.If != backendHasImageCondition {
			t.Errorf("deploy job 的步驟 %q 的 if 必須逐字是 %q (沒有映像時不下載、不載入、不登入 ECR、不推送)，實際是 %q", step.Name, backendHasImageCondition, step.If)
		}
	}
	for _, step := range steps["deploy"] {
		if slices.ContainsFunc(imageSteps, func(imageStep stepView) bool { return imageStep.Index == step.Index }) {
			continue
		}
		if step.If != "" {
			t.Errorf("deploy job 的步驟 %q 不能有 if (%q)：不論有沒有映像都要執行", step.Name, step.If)
		}
	}
	// 明確點名不論有沒有映像都要執行的步驟，確認它們還在 (改名或刪除時要同步更新這個測試)
	for _, name := range []string{"Verify commit is on main", "Verify version is still declared on main", backendVerifyContentAgainStepName, "Check account ID secret", "Configure AWS credentials", "Update production stacks"} {
		mustStepByName(t, steps["deploy"], "deploy", name)
	}

	// job 層級的 if 沒有映像條件，job 名稱不變
	for _, jobName := range backendCDJobs {
		job := mustJob(t, workflow, jobName)
		if expression, _ := textAt(job, "if"); strings.Contains(expression, "ecr_repository") {
			t.Errorf("job %s 的 if 不能依映像判斷 (%q)：沒有映像時它仍要執行", jobName, expression)
		}
		if name, _ := textAt(job, "name"); name != backendJobNames[jobName] {
			t.Errorf("job %s 的名稱必須是 %q (名稱不隨有沒有映像而改變)，實際是 %q", jobName, backendJobNames[jobName], name)
		}
	}
}

// requireImageSourcePaths 確認一條有映像的發版線，呼叫端傳入的 image_source_paths 依序剛好是 want (design 的表格)，而且每一行都符合規定：
//   - 至少有一行不是排除行 (沒有 :(exclude) 前綴)；
//   - 每一行 (去掉排除前綴之後) 是建置目錄本身，或它底下的路徑；
//   - 沒有萬用字元的行指到的路徑真的存在 (打錯字時，比對會悄悄漏掉那個路徑，卻沒有任何失敗)。
//
// 這些規則在 reusable workflow 的驗證輸入步驟也會檢查 (見 image_inputs_behavior_test.go)，這裡確認的是呼叫端實際傳入的值；line 是發版線的名稱，只用在失敗訊息。
func requireImageSourcePaths(t *testing.T, line string, inputs map[string]string, want []string) {
	t.Helper()
	got := inputLines(inputs["image_source_paths"])
	if !slices.Equal(got, want) {
		t.Errorf("%s 呼叫端傳入的 image_source_paths 必須依序剛好是 %q (design 的表格)，實際是 %q", line, want, got)
	}

	// included 是不是排除行的行數
	included := 0
	for _, path := range got {
		body, excluded := strings.CutPrefix(path, imageSourceExcludePrefix)
		if !excluded {
			included++
		}
		if !pathContains(inputs["build_context"], body) {
			t.Errorf("%s 的映像來源 %q 必須是建置目錄 %s 本身或它底下的路徑", line, path, inputs["build_context"])
		}
		if !strings.Contains(body, "*") {
			requirePathsExist(t, line+" 的映像來源", []string{body})
		}
	}
	if included == 0 {
		t.Errorf("%s 的 image_source_paths 至少要有一行不是排除行，實際是 %q", line, got)
	}
}

// TestBackendCDCallerPassesImageSourcePaths 確認 Backend CD 呼叫端傳入的 image_source_paths 依序剛好是 backendImageSourcePaths (design 的表格)：
// apps/backend/Dockerfile、apps/backend/.dockerignore、apps/backend/pyproject.toml、apps/backend/uv.lock 與 apps/backend/src，
// 後三項和 apps/backend/.dockerignore 放行的內容一致，.dockerignore 本身也算 (只改它也會改變映像內容)；
// 這些路徑都在建置目錄 apps/backend 底下而且真的存在 (規則見 requireImageSourcePaths)。
// 日後改 Dockerfile 或 .dockerignore 時，這份清單要一起改，否則部署內容的比對會漏掉新增的來源。
func TestBackendCDCallerPassesImageSourcePaths(t *testing.T) {
	requireImageSourcePaths(t, "Backend CD", backendCallerInputs(t), backendImageSourcePaths)
}

// TestDeployComponentWorkflowDeclaresImageSourcePaths 確認 reusable workflow 的新輸入 image_source_paths 與它的接線：
//   - 輸入是選填的字串，預設值是空字串 (沒有映像的發版線不傳，必填與預設值的一般檢查見 TestDeployComponentWorkflowInterface)；
//   - 驗證輸入的步驟 (Validate inputs) 有 id inputs，它的 env 的 IMAGE_SOURCE_PATHS 取自這個輸入；
//   - build job 的輸出 deploy_content_paths 取自驗證輸入步驟的同名輸出，deploy job 才拿得到 (步驟實際寫出什麼，由 image_inputs_behavior_test.go 執行腳本檢查)。
func TestDeployComponentWorkflowDeclaresImageSourcePaths(t *testing.T) {
	workflow, steps := loadBackendCD(t)

	declaration, ok := workflowCallDeclarations(workflow, "inputs")["image_source_paths"]
	if !ok {
		t.Fatalf("reusable workflow 必須宣告輸入 image_source_paths")
	}
	if declaration.Required {
		t.Errorf("輸入 image_source_paths 必須是選填 (required: false)：沒有映像的發版線不會傳它")
	}
	if declaration.Type != "string" {
		t.Errorf("輸入 image_source_paths 的 type 必須是 string，實際是 %q", declaration.Type)
	}
	if got, has := textAt(workflow.Document, "on", "workflow_call", "inputs", "image_source_paths", "default"); !has || got != "" {
		t.Errorf("輸入 image_source_paths 的預設值必須是空字串 (default: \"\")，空字串代表沒有填，實際是 %q (有預設值：%v)", got, has)
	}

	validate := mustStepByName(t, steps["build"], "build", "Validate inputs")
	if validate.ID != backendInputsStepID {
		t.Errorf("驗證輸入的步驟必須有 id: %s (build job 的輸出 %s 取自它)，實際的 id 是 %q", backendInputsStepID, backendContentPathsOutput, validate.ID)
	}
	if got := validate.Env["IMAGE_SOURCE_PATHS"]; got != "${{ inputs.image_source_paths }}" {
		t.Errorf("驗證輸入的步驟的 IMAGE_SOURCE_PATHS 必須取自輸入 image_source_paths，實際是 %q", got)
	}
	if got, _ := textAt(mustJob(t, workflow, "build"), "outputs", backendContentPathsOutput); got != backendBuildContentPathsExpression {
		t.Errorf("build job 的輸出 %s 必須是 %s (取自驗證輸入的步驟)，實際是 %q", backendContentPathsOutput, backendBuildContentPathsExpression, got)
	}
}

// requireContentCheckStep 確認一個部署內容步驟 (job 是 jobName) 是 run 步驟、沒有 continue-on-error、if 逐字等於 wantIf (空字串代表沒有 if)，
// 而且 env 的鍵與值剛好是 wantEnv (不多也不少)。
func requireContentCheckStep(t *testing.T, jobName string, step stepView, wantIf string, wantEnv map[string]string) {
	t.Helper()
	if step.Uses != "" || step.Run == "" {
		t.Fatalf("job %s 的步驟 %q 必須是 run 步驟，不能呼叫 action (uses：%q)", jobName, step.Name, step.Uses)
	}
	if step.If != wantIf {
		t.Errorf("job %s 的步驟 %q 的 if 必須是 %q，實際是 %q", jobName, step.Name, wantIf, step.If)
	}
	if !maps.Equal(step.Env, wantEnv) {
		t.Errorf("job %s 的步驟 %q 的 env 必須剛好是 %v，實際是 %v", jobName, step.Name, wantEnv, step.Env)
	}
	if step.ContinueOnError != "" {
		t.Errorf("job %s 的步驟 %q 不能設 continue-on-error (%s)", jobName, step.Name, step.ContinueOnError)
	}
}

// TestDeployComponentWorkflowContentChecksPlacement 確認三個部署內容步驟的位置、條件與環境變數：
//   - build job 的 Verify deployed content matches main 緊接在版號步驟 (Extract version and check release tag) 之後，if 是 steps.version.outputs.skip == 'false'
//     (只在要部署時執行)，env 只有 DEPLOY_CONTENT_PATHS，取自驗證輸入的步驟 (steps.inputs.outputs.deploy_content_paths)；
//   - build job 的 Warn if deployed content changed since the release tag 緊接在 Warn if main's version is unreleased 之後，if 和略過說明相同 (steps.version.outputs.skip == 'true')，
//     env 只有 TAG (版號步驟輸出的 tag) 與 DEPLOY_CONTENT_PATHS；
//   - deploy job 的 Verify deployed content still matches main 緊接在 Verify version is still declared on main 之後 (取得 AWS 憑證之前)，沒有 if，
//     env 只有 DEPLOY_CONTENT_PATHS，取自 build job 的輸出 (needs.build.outputs.deploy_content_paths)。
//
// env 的鍵與運算式固定下來，行為測試 (content_check_behavior_test.go) 給步驟的環境變數才和 workflow 宣告的剛好相同。
func TestDeployComponentWorkflowContentChecksPlacement(t *testing.T) {
	_, steps := loadBackendCD(t)
	build, deploy := steps["build"], steps["deploy"]

	version := mustStepByID(t, build, "build", "version")
	verify := mustStepByName(t, build, "build", backendVerifyContentStepName)
	if verify.Index != version.Index+1 {
		t.Errorf("%s (第 %d 個步驟) 必須緊接在版號步驟 (第 %d 個步驟) 之後", backendVerifyContentStepName, verify.Index+1, version.Index+1)
	}
	requireContentCheckStep(t, "build", verify, backendContentCheckCondition, map[string]string{contentPathsEnvName: backendBuildContentPathsExpression})

	warnMain := mustStepByName(t, build, "build", backendWarnStepName)
	warn := mustStepByName(t, build, "build", backendWarnContentStepName)
	if warn.Index != warnMain.Index+1 {
		t.Errorf("%s (第 %d 個步驟) 必須緊接在 %s (第 %d 個步驟) 之後", backendWarnContentStepName, warn.Index+1, backendWarnStepName, warnMain.Index+1)
	}
	requireContentCheckStep(t, "build", warn, backendSkipReportCondition, map[string]string{
		contentTagEnvName:   backendTagExpression,
		contentPathsEnvName: backendBuildContentPathsExpression,
	})

	guard := mainVersionGuard(t, "deploy", deploy)
	again := mustStepByName(t, deploy, "deploy", backendVerifyContentAgainStepName)
	if again.Index != guard.Index+1 {
		t.Errorf("%s (第 %d 個步驟) 必須緊接在 Verify version is still declared on main (第 %d 個步驟) 之後", backendVerifyContentAgainStepName, again.Index+1, guard.Index+1)
	}
	requireContentCheckStep(t, "deploy", again, "", map[string]string{contentPathsEnvName: backendDeployContentPathsExpression})
	credentials, ok := findStep(deploy, func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "aws-actions/configure-aws-credentials@")
	})
	if !ok || again.Index >= credentials.Index {
		t.Errorf("%s (第 %d 個步驟) 必須在取得 AWS 憑證之前：內容不同時不推送映像、不更新 stack", backendVerifyContentAgainStepName, again.Index+1)
	}
}

// TestDeployComponentWorkflowContentChecksAreIdentical 確認 build job 的 Verify deployed content matches main 與 deploy job 的 Verify deployed content still matches main 兩份 run 腳本逐字相同
// (連註解也一樣)：GitHub Actions 的步驟之間不能共用 shell 函式，所以各留一份，由這個測試綁住，兩份不會悄悄分岔
// (和四份 read_version 的做法相同，見 TestDeployComponentWorkflowReadVersionIsIdentical)。
func TestDeployComponentWorkflowContentChecksAreIdentical(t *testing.T) {
	_, steps := loadBackendCD(t)
	build := mustStepByName(t, steps["build"], "build", backendVerifyContentStepName)
	deploy := mustStepByName(t, steps["deploy"], "deploy", backendVerifyContentAgainStepName)

	if build.Run == "" {
		t.Fatalf("%s 必須是 run 步驟", backendVerifyContentStepName)
	}
	if build.Run != deploy.Run {
		t.Errorf("%s (build job) 與 %s (deploy job) 的 run 腳本必須逐字相同 (連註解也一樣)\nbuild job：\n%s\ndeploy job：\n%s", backendVerifyContentStepName, backendVerifyContentAgainStepName, build.Run, deploy.Run)
	}
}

// TestDeployComponentWorkflowContentVerificationFails 確認兩個比對步驟 (build 與 deploy) 的寫法會在內容不同時真的讓步驟失敗，沒有放行的寫法：
//   - 自己以 git fetch 取得 origin 的 main (只有一個 git fetch，在比對之前)，不依賴前面步驟取得的結果；
//   - 以 git diff --quiet origin/main HEAD -- <部署內容> 比對，只有一個；
//   - 有 exit 1，沒有 || true 之類的寫法，也沒有 continue-on-error。
//
// 內容不同時的輸出、比對指令失敗時的處理等實際行為，由 content_check_behavior_test.go 執行腳本檢查。
func TestDeployComponentWorkflowContentVerificationFails(t *testing.T) {
	_, steps := loadBackendCD(t)

	// checked 是兩個比對步驟：所在的 job 與步驟名稱
	checked := []struct {
		// job 是步驟所在的 job，也是子測試名稱。
		job string
		// name 是步驟名稱。
		name string
	}{
		{"build", backendVerifyContentStepName},
		{"deploy", backendVerifyContentAgainStepName},
	}
	for _, c := range checked {
		t.Run(c.job, func(t *testing.T) {
			step := mustStepByName(t, steps[c.job], c.job, c.name)
			if step.ContinueOnError != "" {
				t.Errorf("%s 不能設 continue-on-error (%s)：內容不同時 job 必須失敗", c.name, step.ContinueOnError)
			}
			if commandIndex(step.Run, "exit", "1") < 0 {
				t.Errorf("%s 在內容不同時必須 exit 1", c.name)
			}
			if commandIndex(step.Run, "true") >= 0 || commandIndex(step.Run, ":") >= 0 {
				t.Errorf("%s 不能以 || true 之類的寫法放行", c.name)
			}

			fetches := findCommands(step.Run, "git", "fetch")
			if len(fetches) != 1 || !slices.Contains(fetches[0], "origin") || !slices.ContainsFunc(fetches[0], func(token string) bool {
				return strings.Contains(token, "refs/heads/main")
			}) {
				t.Errorf("%s 必須自己以 git fetch 取得 origin 的 main (剛好一個)，實際的 git fetch 指令是 %q", c.name, fetches)
			}
			wantDiff := []string{"git", "diff", "--quiet", "origin/main", "HEAD", "--"}
			diffs := findCommands(step.Run, "git", "diff", "--quiet")
			if len(diffs) != 1 || len(diffs[0]) <= len(wantDiff) || !slices.Equal(diffs[0][:len(wantDiff)], wantDiff) {
				t.Errorf("%s 必須剛好有一個 %s <部署內容> 的比對，實際的 git diff --quiet 指令是 %q", c.name, strings.Join(wantDiff, " "), diffs)
			}
			if fetchIndex, diffIndex := commandIndex(step.Run, "git", "fetch"), commandIndex(step.Run, "git", "diff"); fetchIndex < 0 || fetchIndex > diffIndex {
				t.Errorf("%s 必須先 git fetch (位置 %d) 再比對 (git diff 位置 %d)", c.name, fetchIndex, diffIndex)
			}
		})
	}
}

// TestDeployComponentWorkflowContentWarningNeverFails 確認略過時的提醒步驟 Warn if deployed content changed since the release tag 的結論一律是成功：
// 略過照常成功，部署內容有沒有變更、比對成不成功，這個步驟都只輸出 warning，不會讓 build job 失敗而變成紅色結果。
//   - 不設 continue-on-error (結論一律成功是靠指令只寫在 if 的條件裡，不是靠它)，沒有 exit 1 (或任何非 0 的 exit)；
//   - 以 git diff --quiet "refs/tags/${TAG}" HEAD -- <部署內容> 比對 (剛好一個)：比對的是被檢查的 commit (HEAD) 與 tag，不是 origin/main。
//
// 比對失敗時的實際結論 (結束碼 0、輸出一行 warning) 由 content_check_behavior_test.go 的 TestContentWarnNeverFails 執行腳本檢查。
func TestDeployComponentWorkflowContentWarningNeverFails(t *testing.T) {
	_, steps := loadBackendCD(t)
	warn := mustStepByName(t, steps["build"], "build", backendWarnContentStepName)

	if warn.ContinueOnError != "" {
		t.Errorf("%s 不能設 continue-on-error (%s)：結論一律成功是靠指令只寫在 if 的條件裡，不是靠它", backendWarnContentStepName, warn.ContinueOnError)
	}
	if commandIndex(warn.Run, "exit", "1") >= 0 {
		t.Errorf("%s 不能有 exit 1 (結論一律成功)", backendWarnContentStepName)
	}
	for _, command := range findCommands(warn.Run, "exit") {
		if !slices.Equal(command, []string{"exit", "0"}) {
			t.Errorf("%s 的 exit 只能是 exit 0 (結論一律成功)，實際有 %q", backendWarnContentStepName, command)
		}
	}

	wantDiff := []string{"git", "diff", "--quiet", "refs/tags/${TAG}", "HEAD", "--"}
	diffs := findCommands(warn.Run, "git", "diff", "--quiet")
	if len(diffs) != 1 || len(diffs[0]) <= len(wantDiff) || !slices.Equal(diffs[0][:len(wantDiff)], wantDiff) {
		t.Errorf("%s 必須剛好有一個 %s <部署內容> 的比對 (被檢查的 commit 與 tag 比對，不是 origin/main)，實際的 git diff --quiet 指令是 %q", backendWarnContentStepName, strings.Join(wantDiff, " "), diffs)
	}
}

// spectra-scenario: delivery-pipelines / Do not create the release when main changed during the deployment
// TestDeployComponentWorkflowReleaseContentCheckPlacement 確認 release job 的比對步驟 Verify deployed content still matches main before release 的位置、環境變數與資料來源：
//   - 緊接在 Generate release notes 之後、Create release 之前 (產生 Release Notes 可能要數分鐘，放在它之後才能把建立 tag 前的時間窗縮到最短；
//     Create release 仍是 release job 的最後一個步驟，由 TestBackendCDReleasesOnlyAfterDeploy 檢查)；
//   - 是 run 步驟，沒有 if (deploy 略過時整個 release job 就不執行)，沒有 continue-on-error，env 剛好六個：
//     DEPLOY_CONTENT_PATHS 取自 deploy job 的輸出 (needs.deploy.outputs.deploy_content_paths)，
//     VERSION 是這次部署的版號 (needs.deploy.outputs.version)，VERSION_FILE 與 VERSION_FORMAT 是呼叫端傳入的版號檔路徑與讀取方式 (inputs.version_file、inputs.version_format)，
//     步驟靠後三個讀出 origin/main 宣告的版號，和這次部署的版號比對；
//     RUN_ATTEMPT 是 release job 這次的執行次數 (github.run_attempt)，DEPLOY_RUN_ATTEMPT 是 deploy job 部署時的執行次數 (needs.deploy.outputs.run_attempt)，
//     兩個不同代表只重跑了 release，main 的版號不同時不能直接放行 (見 TestDeployComponentWorkflowReleaseContentCheckReadsVersionTwice 與行為測試)；
//   - deploy job 的輸出 deploy_content_paths 是 needs.build.outputs.deploy_content_paths (轉交 build job 的輸出)，輸出 run_attempt 是 github.run_attempt，release 的 needs 仍只有 deploy。
//
// env 的鍵與運算式固定下來，行為測試 (content_check_behavior_test.go) 給步驟的環境變數才和 workflow 宣告的剛好相同。
func TestDeployComponentWorkflowReleaseContentCheckPlacement(t *testing.T) {
	workflow, steps := loadBackendCD(t)
	release := steps["release"]

	notes := mustStepByName(t, release, "release", backendGenerateNotesStepName)
	check := mustStepByName(t, release, "release", backendVerifyContentBeforeReleaseStepName)
	create := mustStepByName(t, release, "release", backendCreateReleaseStepName)
	if check.Index != notes.Index+1 {
		t.Errorf("%s (第 %d 個步驟) 必須緊接在 %s (第 %d 個步驟) 之後", backendVerifyContentBeforeReleaseStepName, check.Index+1, backendGenerateNotesStepName, notes.Index+1)
	}
	if create.Index != check.Index+1 {
		t.Errorf("%s (第 %d 個步驟) 必須緊接在 %s (第 %d 個步驟) 之後：比對之後不能再有別的步驟拉長時間窗", backendCreateReleaseStepName, create.Index+1, backendVerifyContentBeforeReleaseStepName, check.Index+1)
	}
	requireContentCheckStep(t, "release", check, "", map[string]string{
		contentPathsEnvName:            backendReleaseContentPathsExpression,
		contentVersionEnvName:          backendReleaseVersionExpression,
		contentVersionFileEnvName:      backendVersionFileExpression,
		contentVersionFormatEnvName:    backendVersionFormatExpression,
		contentRunAttemptEnvName:       backendRunAttemptExpression,
		contentDeployRunAttemptEnvName: backendDeployRunAttemptExpression,
	})

	if got, _ := textAt(mustJob(t, workflow, "deploy"), "outputs", backendContentPathsOutput); got != backendDeployContentPathsExpression {
		t.Errorf("deploy job 的輸出 %s 必須是 %s (轉交 build job 的輸出，release job 才讀得到)，實際是 %q", backendContentPathsOutput, backendDeployContentPathsExpression, got)
	}
	if got, _ := textAt(mustJob(t, workflow, "deploy"), "outputs", backendRunAttemptOutput); got != backendRunAttemptExpression {
		t.Errorf("deploy job 的輸出 %s 必須是 %s (部署時是第幾次執行，release 才分得出同一次執行或只重跑 release)，實際是 %q", backendRunAttemptOutput, backendRunAttemptExpression, got)
	}
	if needs := jobNeeds(t, mustJob(t, workflow, "release"), "release"); !slices.Equal(needs, []string{"deploy"}) {
		t.Errorf("release job 必須只依賴 deploy (部署內容經 deploy job 的輸出轉交)，實際是 %q", needs)
	}
}

// TestDeployComponentWorkflowReleaseContentCheckUsesBash32Syntax 確認 release job 的比對步驟只用 bash 3.2 也有的語法：
// release job 在 macOS runner 執行，系統內建的 bash 是 3.2 版，沒有 mapfile、readarray、關聯陣列 (declare -A) 與 nameref (local -n)；
// 合約測試在 Linux 的 bash 5 執行，行為測試看不出這種差異，所以由這個測試禁止這四種寫法 (腳本裡的註解不算)。
func TestDeployComponentWorkflowReleaseContentCheckUsesBash32Syntax(t *testing.T) {
	_, steps := loadBackendCD(t)
	check := mustStepByName(t, steps["release"], "release", backendVerifyContentBeforeReleaseStepName)

	// forbidden 是 bash 3.2 沒有的寫法：每一項是指令開頭的字，與顯示在失敗訊息的寫法
	forbidden := []struct {
		// words 是指令開頭的字。
		words []string
		// shown 是顯示在失敗訊息的寫法。
		shown string
	}{
		{[]string{"mapfile"}, "mapfile"},
		{[]string{"readarray"}, "readarray"},
		{[]string{"declare", "-A"}, "declare -A"},
		{[]string{"local", "-n"}, "local -n"},
	}
	for _, syntax := range forbidden {
		if commandIndex(check.Run, syntax.words...) >= 0 {
			t.Errorf("%s 在 macOS runner 執行，內建的 bash 是 3.2 版，不能使用 %s", backendVerifyContentBeforeReleaseStepName, syntax.shown)
		}
	}
}

// spectra-scenario: delivery-pipelines / Release the deployed version when main moved to a newer version
// spectra-scenario: delivery-pipelines / Do not release a superseded commit when only the release is re-run
// TestDeployComponentWorkflowReleaseContentCheckReadsVersionTwice 確認 release job 的比對步驟 Verify deployed content still matches main before release 以 read_version 讀版號，而且剛好呼叫兩次，兩處的用途不同：
//   - 第一處讀 origin/main 宣告的版號 (和 deploy job 的比對步驟相同)，拿它和這次部署的版號比對；
//   - 第二處在只重跑 release 而且 main 的版號不同時，逐一讀 HEAD 之後每個 commit 宣告的版號，找出仍宣告這次版號的最後一個 commit (在迴圈裡，原始碼只有一處)。
//
// 這次部署的版號直接取自 env 的 VERSION (deploy job 的輸出)，不需要再讀自己的版號檔，所以和 build job 的版號步驟 (讀這次 commit 與 main，也是兩次，用途不同) 不是同一回事；
// 呼叫的 read_version 是步驟自己定義的那一份，四份定義逐字相同由 TestDeployComponentWorkflowReadVersionIsIdentical 檢查，sed 的樣式讀不讀得到實際的版號由 TestBackendCDDeploySedReadsPyprojectVersion 檢查。
func TestDeployComponentWorkflowReleaseContentCheckReadsVersionTwice(t *testing.T) {
	_, steps := loadBackendCD(t)
	check := mustStepByName(t, steps["release"], "release", backendVerifyContentBeforeReleaseStepName)

	if reads := findCommands(check.Run, "read_version"); len(reads) != 2 {
		t.Errorf("%s 必須剛好呼叫兩次 read_version (讀 main 的版號一次，只重跑 release 時逐一讀之後的 commit 的版號一次)，實際有 %d 次", backendVerifyContentBeforeReleaseStepName, len(reads))
	}
}
