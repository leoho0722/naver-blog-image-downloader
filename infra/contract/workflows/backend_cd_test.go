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

// Backend CD 由三個檔案組成，這個檔案的測試依下面的分工檢查呼叫端 backend-cd.yml，以及三個 CD 共用的載入與比對輔助函式：
//   - backend-cd.yml 是呼叫端：只有觸發條件 (workflow_run)、workflow 層級的權限與 concurrency、一個帶來源條件的呼叫 job，
//     以及傳入 Python 元件的輸入與 secret。
//   - deploy-component.yml 是被呼叫的 reusable workflow：build、deploy 兩個 job 與它們的全部步驟、輸入、secret 與權限都在這裡，
//     release job 只剩呼叫 release-component.yml。Backend Go CD 與 Platform CD (沒有映像) 也呼叫它，
//     所以和元件有關的值 (版號檔、tag 前綴、stack 清單等) 一律由輸入傳入。它的測試在 deploy_component_test.go。
//   - release-component.yml 是 deploy-component.yml 巢狀呼叫的發版流程 (release job 的步驟都在這裡)，它的測試在 release_component_test.go。
//
// 抽出之前 backend-cd.yml 的每一項保護，現在分別由這幾個檔案的測試守住：
// 步驟與 job 的測試檢查 reusable workflow，觸發、來源條件、concurrency、權限與傳入的值的測試檢查呼叫端。

const (
	// backendCDFile 是 Backend CD 呼叫端 workflow 的檔名。
	backendCDFile = "backend-cd.yml"
	// backendDeployWorkflowFile 是被呼叫的 reusable workflow 的檔名，build、deploy、release 三個 job 都在這裡 (release 只是呼叫 release-component.yml)。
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
	// backendPushStepID 是 deploy job 裡推送映像並輸出 digest 的步驟 id。
	backendPushStepID = "push_image"
	// backendImageParameter 是共用 photo-resources 模板接收映像位置的參數名稱，不在參數檔裡，部署時另外傳入。
	backendImageParameter = "PythonImageUri"
	// backendMainVersionRef 是 origin/main 上版號檔的位置，git show 的參數寫法是 <ref>:<路徑>，路徑來自步驟 env 的 VERSION_FILE。
	// 保留給略過時的提醒步驟 Warn if main's version is unreleased 使用 (它繼續讀 origin/main，不讀 MAIN_SHA)；
	// build 與 deploy 兩個 job 的版號步驟改讀單一快照，見 backendMainSnapshotVersionRef。
	backendMainVersionRef = "origin/main:${VERSION_FILE}"
	// backendMainSnapshotVersionRef 是版號步驟記下的 main 快照 (MAIN_SHA) 上版號檔的位置，git show 的參數寫法是 <ref>:<路徑>，路徑來自步驟 env 的 VERSION_FILE。
	// 只給 build 與 deploy 兩個 job 的版號步驟使用，和略過時讀 origin/main 的 backendMainVersionRef 分開，兩邊不會混用。
	backendMainSnapshotVersionRef = "${MAIN_SHA}:${VERSION_FILE}"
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
	// backendVerifyContentStepName 是 build job 裡「要部署時，部署內容必須等於 origin/main」的步驟名稱，緊接在以 tomllib 交叉比對版號的步驟 (Cross-check pyproject version with tomllib) 之後。
	backendVerifyContentStepName = "Verify deployed content matches main"
	// backendVerifyContentAgainStepName 是 deploy job 裡取得 AWS 憑證之前再比對一次部署內容的步驟名稱，緊接在 Verify version is still declared on main 之後。
	backendVerifyContentAgainStepName = "Verify deployed content still matches main"
	// backendWarnContentStepName 是 build job 裡「略過時，部署內容和已發布的 tag 不同就輸出 warning」的步驟名稱，緊接在 Warn if main's version is unreleased 之後。
	backendWarnContentStepName = "Warn if deployed content changed since the release tag"
	// backendVerifyContentBeforeReleaseStepName 是 release job 裡「建立 tag 之前，部署內容必須還是等於 origin/main」的步驟名稱，緊接在 Generate release notes 之後、Create release 之前。
	backendVerifyContentBeforeReleaseStepName = "Verify deployed content still matches main before release"
	// imageSourceExcludePrefix 是 image_source_paths 裡排除一個路徑的前綴 (git pathspec 的排除寫法)。
	imageSourceExcludePrefix = ":(exclude)"
)

// backendCDJobs 是 reusable workflow 依序擁有的三個 job，不多也不少。
var backendCDJobs = []string{"build", "deploy", "release"}

// backendImageInputs 是三個映像相關的輸入：Dockerfile 的路徑、建置目錄與 ECR repository 名稱。
// 三個都是選填 (預設空字串)，必須三個都填 (有映像) 或三個都不填 (沒有映像)。
var backendImageInputs = []string{"dockerfile_path", "build_context", "ecr_repository"}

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

// backendProductionStacks 是 Backend CD 更新的正式 stack，只有 photo-resources 一個，它接收映像參數 (PythonImageUri)。
// photo-storage 與 API Gateway 的 stack 由 Platform CD 更新，不在這裡。
var backendProductionStacks = []productionStack{
	{"prod-photo-resources", "infra/photo-resources.yaml", "infra/params/prod-photo-resources.json", backendImageParameter},
}

// backendImageSourcePaths 是 Backend CD 呼叫端傳入的 image_source_paths (design 的表格)，順序固定：映像建置真正用到的來源，
// 必須和 apps/backend/.dockerignore 放行的檔案一致 (Dockerfile、pyproject.toml、uv.lock 與 src/)，再加上 .dockerignore 與 Dockerfile.dockerignore
// (後者是 Docker 依 Dockerfile 名稱決定的 ignore 檔，同時存在時優先於 .dockerignore，目前 repo 裡不存在)，日後改 Dockerfile 或 .dockerignore 時要一起改。
var backendImageSourcePaths = []string{
	// Dockerfile 本身
	"apps/backend/Dockerfile",
	// .dockerignore 本身：它決定 src 底下哪些檔案進入建置目錄，只改它也會改變映像內容，所以它也算部署內容
	"apps/backend/.dockerignore",
	// Dockerfile 專屬的 ignore 檔：Docker 在兩者都存在時優先讀取它，目前不存在，新增時必須被視為部署內容的差異
	"apps/backend/Dockerfile.dockerignore",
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

// loadBackendCD 載入 reusable workflow (build、deploy、release 三個 job 都在這裡)，並解析有自己步驟的 job 的步驟 (回傳的 map 以 job 名稱為鍵)。
// 以 uses 呼叫別的 reusable workflow 的 job (release 呼叫 release-component.yml) 沒有 steps，不解析：回傳的 map 沒有它的鍵，
// 取它的步驟會得到空的清單；release 的步驟在 release-component.yml，由 loadReleaseComponent 載入 (見 release_component_test.go)。
func loadBackendCD(t *testing.T) (*contract.Workflow, map[string][]stepView) {
	t.Helper()
	workflow := loadWorkflowFile(t, backendDeployWorkflowFile)
	steps := make(map[string][]stepView, len(backendCDJobs))
	for _, name := range backendCDJobs {
		job := mustJob(t, workflow, name)
		if _, callsReusable := contract.Lookup(job, "uses"); callsReusable {
			continue
		}
		steps[name] = jobSteps(t, job, name)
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
	// skipped 是不合格的 run 使用的 concurrency group，帶 github.run_id，每次 run 都不同。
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
// release 在 deploy-component.yml 只是呼叫 release-component.yml 的 job (只檢查來源條件)，
// checkout 與確認 main 的步驟在 release-component.yml 的 release job，由最後一個子測試檢查
// (它的第一個步驟是 Validate release inputs，所以從第二個步驟開始比對)。
func TestBackendCDOnlyRunsForMainPushes(t *testing.T) {
	caller := loadBackendCaller(t)
	t.Run("呼叫端", func(t *testing.T) {
		requireMainPushConditions(t, caller, backendCDCallJob)
	})

	workflow, steps := loadBackendCD(t)
	for _, jobName := range backendCDJobs {
		t.Run(jobName, func(t *testing.T) {
			requireMainPushConditions(t, workflow, jobName)
			if jobName == "release" {
				return
			}
			requireMainCommitVerified(t, jobName, steps[jobName], true)
		})
	}
	t.Run(releaseComponentFile, func(t *testing.T) {
		releaseWorkflow, releaseSteps := loadReleaseComponent(t)
		requireMainPushConditions(t, releaseWorkflow, releaseComponentJob)
		if len(releaseSteps) < 1 {
			t.Fatalf("%s 的 job %s 沒有任何步驟", releaseComponentFile, releaseComponentJob)
		}
		requireMainCommitVerified(t, releaseComponentJob, releaseSteps[1:], false)
	})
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

// mainAndTagsFetchIndex 回傳 run 裡同時取得 origin 的 main 與所有 tag 的那一個 git fetch 指令的位置 (引數含 origin、refs/heads/main 與 refs/tags/)；找不到回傳 -1。
func mainAndTagsFetchIndex(run string) int {
	for index, command := range shellCommands(run) {
		if len(command) < 2 || command[0] != "git" || command[1] != "fetch" {
			continue
		}
		hasOrigin := slices.Contains(command, "origin")
		hasMainRefspec := slices.ContainsFunc(command, func(token string) bool {
			return strings.Contains(token, "refs/heads/main") && strings.Contains(token, "refs/remotes/origin/main")
		})
		hasTagsRefspec := slices.ContainsFunc(command, func(token string) bool {
			return strings.Contains(token, "refs/tags/")
		})
		if hasOrigin && hasMainRefspec && hasTagsRefspec {
			return index
		}
	}
	return -1
}

// mainSnapshotRevParseIndex 回傳 run 裡以 git rev-parse --verify 記下 origin/main commit SHA (引數含 refs/remotes/origin/main) 的指令位置；找不到回傳 -1。
func mainSnapshotRevParseIndex(run string) int {
	for index, command := range shellCommands(run) {
		if len(command) >= 3 && command[0] == "git" && command[1] == "rev-parse" && command[2] == "--verify" &&
			slices.ContainsFunc(command[3:], func(token string) bool { return strings.Contains(token, "refs/remotes/origin/main") }) {
			return index
		}
	}
	return -1
}

// tagCheckRevParseIndex 回傳 run 裡以 git rev-parse --verify 檢查 tag 是否存在 (引數含 refs/tags/) 的指令位置；找不到回傳 -1。
func tagCheckRevParseIndex(run string) int {
	for index, command := range shellCommands(run) {
		if len(command) >= 3 && command[0] == "git" && command[1] == "rev-parse" && command[2] == "--verify" &&
			slices.ContainsFunc(command[3:], func(token string) bool { return strings.Contains(token, "refs/tags/") }) {
			return index
		}
	}
	return -1
}

// mainVersionGuard 回傳 job 裡比對 main 快照版號的步驟，也就是以 git show 讀出 MAIN_SHA 上版號檔 (路徑來自 VERSION_FILE) 的那個步驟；
// 找不到時讓測試立刻失敗。步驟必須排在 checkout 與確認 main 兩個步驟之後 (第 3 個以後)。
func mainVersionGuard(t *testing.T, jobName string, steps []stepView) stepView {
	t.Helper()
	guard, ok := findStep(steps, func(step stepView) bool {
		return len(findCommands(step.Run, "git", "show", backendMainSnapshotVersionRef)) > 0
	})
	if !ok {
		t.Fatalf("job %s 必須有步驟以 git show %s 讀出 main 快照宣告的版號", jobName, backendMainSnapshotVersionRef)
	}
	if guard.Index < 2 {
		t.Errorf("job %s 比對 main 版號的步驟 (第 %d 個) 必須在 checkout 與確認 main 兩個步驟之後", jobName, guard.Index+1)
	}
	return guard
}

// requireVersionMismatchFails 確認比對步驟在「這次的版號 $VERSION 不等於 main 的版號 $MAIN_VERSION」時會失敗：
// 先讀出 main 快照的版號再比對，比對失敗的區塊 (到下一個 fi 之前) 先以 ::error:: 說明原因再 exit 1，
// 沒有 || true 之類的放行寫法，步驟也沒有設 continue-on-error。
func requireVersionMismatchFails(t *testing.T, jobName string, guard stepView) {
	t.Helper()
	compare := []string{"[", "$VERSION", "!=", "$MAIN_VERSION", "]"}
	if found := findCommands(guard.Run, compare...); len(found) != 1 {
		t.Fatalf("job %s 的比對步驟必須剛好有一個 [ \"$VERSION\" != \"$MAIN_VERSION\" ] 判斷，實際有 %d 個", jobName, len(found))
	}
	if showIndex, compareIndex := commandIndex(guard.Run, "git", "show", backendMainSnapshotVersionRef), commandIndex(guard.Run, compare...); showIndex < 0 || showIndex > compareIndex {
		t.Errorf("job %s 必須先讀出 main 快照的版號 (git show 位置 %d) 再比對 (比對位置 %d)", jobName, showIndex, compareIndex)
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

// requireImageSourcePaths 確認一條有映像的發版線，呼叫端傳入的 image_source_paths 依序剛好是 want (design 的表格)，而且每一行都符合規定：
//   - 至少有一行不是排除行 (沒有 :(exclude) 前綴)；
//   - 每一行 (去掉排除前綴之後) 是建置目錄本身，或它底下的路徑；
//   - 沒有萬用字元的行指到的路徑真的存在 (打錯字時，比對會悄悄漏掉那個路徑，卻沒有任何失敗)，
//     唯一的例外是剛好等於 <dockerfile_path>.dockerignore 的那一行 (Docker 依 Dockerfile 名稱決定的 ignore 檔，平常可以不存在)。
//
// 這些規則在 reusable workflow 的驗證輸入步驟也會檢查 (見 image_inputs_behavior_test.go)，這裡確認的是呼叫端實際傳入的值；line 是發版線的名稱，只用在失敗訊息。
func requireImageSourcePaths(t *testing.T, line string, inputs map[string]string, want []string) {
	t.Helper()
	got := inputLines(inputs["image_source_paths"])
	if !slices.Equal(got, want) {
		t.Errorf("%s 呼叫端傳入的 image_source_paths 必須依序剛好是 %q (design 的表格)，實際是 %q", line, want, got)
	}

	// optionalDockerignore 是唯一可以不存在於 repo 的映像來源：Docker 依 Dockerfile 名稱決定的 <dockerfile_path>.dockerignore
	optionalDockerignore := ""
	if inputs["dockerfile_path"] != "" {
		optionalDockerignore = inputs["dockerfile_path"] + ".dockerignore"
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
		if !strings.Contains(body, "*") && body != optionalDockerignore {
			requirePathsExist(t, line+" 的映像來源", []string{body})
		}
	}
	if included == 0 {
		t.Errorf("%s 的 image_source_paths 至少要有一行不是排除行，實際是 %q", line, got)
	}
}

// TestBackendCDCallerPassesImageSourcePaths 確認 Backend CD 呼叫端傳入的 image_source_paths 依序剛好是 backendImageSourcePaths (design 的表格，共六項)：
// apps/backend/Dockerfile、apps/backend/.dockerignore、apps/backend/Dockerfile.dockerignore、apps/backend/pyproject.toml、apps/backend/uv.lock 與 apps/backend/src，
// 後三項和 apps/backend/.dockerignore 放行的內容一致，.dockerignore 與 Dockerfile.dockerignore 也算 (兩者決定 src 底下哪些檔案進入映像，後者目前不存在)；
// 這些路徑都在建置目錄 apps/backend 底下，除了 apps/backend/Dockerfile.dockerignore 之外都必須存在 (規則見 requireImageSourcePaths)。
// 日後改 Dockerfile 或 .dockerignore 時，這份清單要一起改，否則部署內容的比對會漏掉新增的來源。
func TestBackendCDCallerPassesImageSourcePaths(t *testing.T) {
	requireImageSourcePaths(t, "Backend CD", backendCallerInputs(t), backendImageSourcePaths)
}
