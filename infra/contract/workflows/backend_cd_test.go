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

const (
	// backendCDFile 是 Backend CD workflow 的檔名。
	backendCDFile = "backend-cd.yml"
	// backendCIFile 是 Backend CI workflow 的檔名，Backend CD 以它的 name 當觸發來源。
	backendCIFile = "backend-ci.yml"
	// backendDeployRoleName 是 GitHub Actions 以 OIDC 取得的正式部署角色名稱。
	backendDeployRoleName = "naver-deploy-prod"
	// backendExecutionRoleName 是 CloudFormation 更新正式 stack 時使用的正式執行角色名稱。
	backendExecutionRoleName = "naver-cfn-exec-prod"
	// backendRepositoryName 是正式 ECR repository 的名稱，Backend CD 的 IMAGE_NAME 也是它。
	backendRepositoryName = "naver-blog-image-downloader-lambda"
	// backendAccountIDExpression 是帳號 ID 的運算式，帳號 ID 只存在 production environment 的 secret。
	backendAccountIDExpression = "${{ secrets.AWS_ACCOUNT_ID }}"
	// backendRegionExpression 是區域的運算式，區域存在 production environment 的 variable。
	backendRegionExpression = "${{ vars.AWS_REGION }}"
	// backendRepositoryURIExpression 是正式 ECR repository URI 的組法：帳號 ID、區域與 repository 名稱。
	backendRepositoryURIExpression = backendAccountIDExpression + ".dkr.ecr." + backendRegionExpression + ".amazonaws.com/${{ env.IMAGE_NAME }}"
	// backendImageTagAssignment 是 build job 組出映像標籤的指令：版號加上 commit 前 12 碼。
	backendImageTagAssignment = "IMAGE_TAG=${VERSION}-${HEAD_SHA:0:12}"
	// backendImageTagOutput 是 deploy job 取得映像標籤的運算式，標籤由 build job 輸出。
	backendImageTagOutput = "${{ needs.build.outputs.image_tag }}"
	// backendDigestOutput 是 deploy job 取得推送後映像 digest 的運算式。
	backendDigestOutput = "${{ steps.push_image.outputs.digest }}"
	// backendPushStepID 是 deploy job 裡推送映像並輸出 digest 的步驟 id。
	backendPushStepID = "push_image"
	// backendImageParameter 是共用 photo-resources 模板接收映像位置的參數名稱，不在參數檔裡，部署時另外傳入。
	backendImageParameter = "PythonImageUri"
	// backendPyprojectOnMain 是 origin/main 上後端版號檔的位置，git show 的參數寫法是 <ref>:<路徑>。
	backendPyprojectOnMain = "origin/main:apps/backend/pyproject.toml"
	// backendVersionOutput 是 deploy job 取得這次要部署的版號的運算式，版號由 build job 輸出。
	backendVersionOutput = "${{ needs.build.outputs.version }}"
)

// backendCDJobs 是 Backend CD 依序擁有的三個 job，不多也不少。
var backendCDJobs = []string{"build", "deploy", "release"}

// backendSharedParameterFiles 是兩份共用模板在兩個環境的四個參數檔，它們變更時都會觸發 Backend CI，也算在後端版本涵蓋的路徑內。
var backendSharedParameterFiles = []string{
	"infra/params/prod-photo-resources.json",
	"infra/params/prod-api-gateway.json",
	"infra/params/test-photo-resources.json",
	"infra/params/test-api-gateway.json",
}

// backendSharedTemplates 是 Backend CD 部署的兩份共用模板，也是 Backend CI 檢查的兩份模板。
var backendSharedTemplates = []string{
	"infra/photo-resources.yaml",
	"infra/api-gateway.yaml",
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

// backendSecretScopes 是每個 job 可以讀取的 secret 名稱；AWS_ACCOUNT_ID 只有 deploy job 讀得到 (production environment 的 secret)。
var backendSecretScopes = map[string][]string{
	"build":   {},
	"deploy":  {"AWS_ACCOUNT_ID"},
	"release": {"LKAI_ANTHROPIC_API_KEY", "LKAI_OPENAI_API_KEY", "LKAI_GEMINI_API_KEY"},
}

// backendVariableScopes 是每個 job 可以讀取的 variable 名稱；AWS_REGION 只有 deploy job 讀得到 (production environment 的 variable)。
var backendVariableScopes = map[string][]string{
	"build":   {},
	"deploy":  {"AWS_REGION"},
	"release": {},
}

// accountIDDigits 比對一段剛好 12 位的數字，長得像 AWS 帳號 ID。
var accountIDDigits = regexp.MustCompile(`\b[0-9]{12}\b`)

// iamARNAccount 比對 IAM ARN 裡的帳號欄位 (arn:aws:iam::<帳號>:)，括號是帳號欄位的內容。
var iamARNAccount = regexp.MustCompile(`arn:aws:iam::([^:]*):`)

// productionStack 描述 Backend CD 依序更新的一個正式 stack。
type productionStack struct {
	// Name 是 stack 名稱。
	Name string
	// Template 是 stack 使用的模板，以 repo 根目錄起算。
	Template string
	// ParameterFile 是 stack 的參數檔，以 repo 根目錄起算。
	ParameterFile string
	// GetsImage 表示這個 stack 是否接收映像參數 PythonImageUri。
	GetsImage bool
}

// backendProductionStacks 是 Backend CD 更新的兩個正式 stack，順序就是更新順序：photo-resources 先，API Gateway 後
// (API Gateway 以匯入的方式取得函式 ARN，所以函式 stack 要先更新)。
var backendProductionStacks = []productionStack{
	{"prod-photo-resources", "infra/photo-resources.yaml", "infra/params/prod-photo-resources.json", true},
	{"prod-api-gateway", "infra/api-gateway.yaml", "infra/params/prod-api-gateway.json", false},
}

// loadBackendCD 載入 Backend CD workflow，並解析三個 job 的步驟 (回傳的 map 以 job 名稱為鍵)。
func loadBackendCD(t *testing.T) (*contract.Workflow, map[string][]stepView) {
	t.Helper()
	workflow := loadWorkflowFile(t, backendCDFile)
	steps := make(map[string][]stepView, len(backendCDJobs))
	for _, name := range backendCDJobs {
		steps[name] = jobSteps(t, mustJob(t, workflow, name), name)
	}
	return workflow, steps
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

// TestBackendCDTriggerAndWorkflowSettings 確認 Backend CD 只由 Backend CI 完成後觸發 (workflow_run)，
// workflow 層級不授予任何權限 (permissions: {})，concurrency 設在 workflow 層級而且不取消進行中的 run，
// 並且只有 build、deploy、release 三個 job (任何新增的 job 都要補上來源條件與測試)。
func TestBackendCDTriggerAndWorkflowSettings(t *testing.T) {
	workflow := loadWorkflowFile(t, backendCDFile)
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
	if !slices.Equal(names, backendCDJobs) {
		t.Errorf("Backend CD 的 job 必須依序是 %q，實際是 %q", backendCDJobs, names)
	}
	for _, name := range names {
		if _, has := contract.Lookup(mustJob(t, workflow, name), "concurrency"); has {
			t.Errorf("job %s 不能有自己的 concurrency：序列化要以整個 run 為單位，設在 workflow 層級", name)
		}
	}
}

const (
	// backendCDQualifiedGroup 是合格的 run (符合來源條件) 在 concurrency.group 運算式裡使用的 group 字面值，所有合格的 run 共用它。
	backendCDQualifiedGroup = "'backend-cd'"
	// backendCDSkippedGroupFormat 是不合格的 run 的 group 要使用的運算式開頭：format(...) 帶上 github.run_id，
	// 讓每個不合格的 run 各自一組。
	backendCDSkippedGroupFormat = "format("
)

// backendCDGroupClauses 把 concurrency.group 的運算式拆開，回傳「合格條件」切出的條件清單與寫法上的問題。
// 預期的形式是 ${{ (條件 && 條件 ...) && 'backend-cd' || format('backend-cd-skipped-{0}', github.run_id) }} (括號可有可無，
// 空白與換行不拘)：以最外層的 || 分成「合格時」與「不合格時」兩段，合格時那段最後的 && 之後必須是 'backend-cd' 字面值，
// 不合格時那段必須是帶 github.run_id 的 format(...)，而且不能再用 'backend-cd'。
// 運算式的形式根本不對而無法拆開時，clauses 是 nil。
func backendCDGroupClauses(expression string) (clauses []string, problems []string) {
	body := strings.TrimSpace(expression)
	body, wrapped := strings.CutPrefix(body, "${{")
	body, wrappedEnd := strings.CutSuffix(body, "}}")
	if !wrapped || !wrappedEnd {
		return nil, []string{fmt.Sprintf("concurrency.group 必須是以 ${{ }} 包住的運算式，固定寫成字串會讓不合格的 run 也進入同一組，取代等待中的合法部署，實際是 %q", expression)}
	}
	body = strings.Join(strings.Fields(body), " ")

	parts := strings.Split(body, " || ")
	if len(parts) != 2 {
		return nil, []string{fmt.Sprintf("concurrency.group 必須是「合格條件 && 'backend-cd' || 不合格時的 group」，以一個 || 分成兩段 (合格條件裡不能有 ||)，實際是 %q", body)}
	}
	qualified, skipped := parts[0], parts[1]
	split := strings.LastIndex(qualified, " && ")
	if split < 0 {
		return nil, []string{fmt.Sprintf("concurrency.group 的合格那一段必須是「合格條件 && 'backend-cd'」，實際是 %q", qualified)}
	}
	condition, qualifiedGroup := qualified[:split], qualified[split+len(" && "):]
	if qualifiedGroup != backendCDQualifiedGroup {
		problems = append(problems, fmt.Sprintf("符合來源條件的 run 必須使用字面值 %s 當 group，實際是 %q", backendCDQualifiedGroup, qualifiedGroup))
	}
	if strings.HasPrefix(condition, "(") && strings.HasSuffix(condition, ")") {
		condition = condition[1 : len(condition)-1]
	}
	if !strings.HasPrefix(skipped, backendCDSkippedGroupFormat) || !strings.Contains(skipped, "github.run_id") {
		problems = append(problems, fmt.Sprintf("不符合來源條件的 run 必須使用帶 github.run_id 的 format(...) 當 group，才會各自一組、不取代任何 run，實際是 %q", skipped))
	}
	if strings.Contains(skipped, backendCDQualifiedGroup) {
		problems = append(problems, fmt.Sprintf("不符合來源條件的 run 不能使用 %s：它們會進入合法部署的 group 並取代等待中的部署，實際是 %q", backendCDQualifiedGroup, skipped))
	}
	return conditionClauses(condition), problems
}

// backendCDGroupProblems 檢查 concurrency.group 的運算式 (形式見 backendCDGroupClauses)，
// 並確認合格條件切出的條件，和 want 是同一組 (順序可以不同)；回傳所有不符規定的地方，空清單代表全部符合。
func backendCDGroupProblems(expression string, want []string) []string {
	clauses, problems := backendCDGroupClauses(expression)
	if clauses != nil && !slices.Equal(slices.Sorted(slices.Values(clauses)), slices.Sorted(slices.Values(want))) {
		problems = append(problems, fmt.Sprintf("concurrency.group 的合格條件必須是 %q (順序不拘)，實際是 %q", want, clauses))
	}
	return problems
}

// TestBackendCDConcurrencyGroupSeparatesSkippedRuns 確認 workflow 層級的 concurrency.group 把不合格的 run 放進各自獨立的 group：
// concurrency 在 job 的 if 判斷之前就生效，如果 fork 的 PR、手動觸發的 Backend CI 或 main 上失敗的 Backend CI (三個 job 都會被略過)
// 也進入共用的 backend-cd group，就會取代正在等待的合法部署。
// 所以 group 必須依來源條件決定：合格的 run 用字面值 backend-cd，不合格的 run 用帶 github.run_id 的 format(...) 各自一組；
// 而且 group 裡的來源條件必須和 build、deploy、release 三個 job 的 if 是同一組 (順序可以不同)。
func TestBackendCDConcurrencyGroupSeparatesSkippedRuns(t *testing.T) {
	workflow, _ := loadBackendCD(t)
	group, ok := textAt(workflow.Document, "concurrency", "group")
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
	for _, jobName := range backendCDJobs {
		expression, has := textAt(mustJob(t, workflow, jobName), "if")
		if !has {
			t.Errorf("job %s 沒有 if 條件，無法和 concurrency.group 的來源條件比對", jobName)
			continue
		}
		jobClauses := conditionClauses(expression)
		if !slices.Equal(slices.Sorted(slices.Values(clauses)), slices.Sorted(slices.Values(jobClauses))) {
			t.Errorf("concurrency.group 的來源條件 %q 必須和 job %s 的 if 條件 %q 是同一組 (順序不拘)", clauses, jobName, jobClauses)
		}
	}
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

// spectra-scenario: infrastructure-environments / Ignore a fork pull request that passes CI
// TestBackendCDOnlyRunsForMainPushes 確認 Backend CD 的每個 job 都帶四個來源條件
// (CI 成功、push 觸發、來自本 repo、分支是 main)，並且 checkout 觸發的 commit 後先確認它位於 origin/main。
// release 以外的 job 還必須不保存 checkout 的憑證 (release 要用憑證把 tag 推回 GitHub)。
func TestBackendCDOnlyRunsForMainPushes(t *testing.T) {
	workflow, steps := loadBackendCD(t)
	for _, jobName := range backendCDJobs {
		t.Run(jobName, func(t *testing.T) {
			requireMainPushConditions(t, workflow, jobName)
			requireMainCommitVerified(t, jobName, steps[jobName], jobName != "release")
		})
	}
}

// spectra-scenario: infrastructure-environments / Build images without deployment credentials
// TestBackendCDSplitsPermissionsByJob 確認三個 job 的權限逐層分開：
// build 只有 contents: read，deploy 只有 id-token: write 與 contents: read，release 只有 contents: write；
// build 沒有 environment、secret、variable 與任何 AWS 指令，也不呼叫取得 AWS 權限的 action。
func TestBackendCDSplitsPermissionsByJob(t *testing.T) {
	workflow, steps := loadBackendCD(t)
	want := map[string]map[string]string{
		"build":   {"contents": "read"},
		"deploy":  {"id-token": "write", "contents": "read"},
		"release": {"contents": "write"},
	}
	for _, jobName := range backendCDJobs {
		grants, present := permissionsOf(t, mustJob(t, workflow, jobName), jobName)
		if !present {
			t.Errorf("job %s 沒有宣告 permissions，會沿用預設權限", jobName)
			continue
		}
		if !maps.Equal(grants, want[jobName]) {
			t.Errorf("job %s 的 permissions 必須是 %v，實際是 %v", jobName, want[jobName], grants)
		}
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
	if download.With["name"] != "backend-image" {
		t.Errorf("deploy job 下載的 artifact 必須和 build job 上傳的同名 (backend-image)，實際是 %q", download.With["name"])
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
// (關閉 provenance 與 SBOM)，以 docker save 存成檔案後上傳為只保存 1 天的 artifact，且不推送映像。
func TestBackendCDBuildJobBuildsAndSavesImage(t *testing.T) {
	workflow, steps := loadBackendCD(t)
	if arch, _ := textAt(workflow.Document, "env", "IMAGE_ARCH"); arch != "linux/amd64" {
		t.Errorf("workflow 的 IMAGE_ARCH 必須是 linux/amd64 (Lambda 函式的架構)，實際是 %q", arch)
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
	if upload.With["name"] != "backend-image" {
		t.Errorf("映像 artifact 的名稱必須是 backend-image (deploy job 以同名下載)，實際是 %q", upload.With["name"])
	}
}

// spectra-scenario: infrastructure-environments / Deploy production with the production role
// TestBackendCDAssumesProductionRoleThroughOIDC 確認只有 deploy job 取得 AWS 權限，且是以 OIDC 擔任正式部署角色：
// 使用 production environment，角色 ARN 以 AWS_ACCOUNT_ID 組成，遮蔽帳號 ID，沒有任何長期金鑰輸入，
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

// TestBackendCDNamesMatchAccountTemplate 確認 workflow 使用的部署角色、執行角色與 ECR repository 名稱，
// 和帳戶基礎模板與它的參數檔定義的一致 (改名時 workflow 會跟著失敗，而不是到部署時才發現)。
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
	if got, _ := textAt(workflow.Document, "env", "IMAGE_NAME"); got != backendRepositoryName {
		t.Errorf("workflow 的 IMAGE_NAME 必須是正式 ECR repository %q，實際是 %q", backendRepositoryName, got)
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

// spectra-scenario: infrastructure-environments / Deploy a fix that kept the same version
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

	photoStep, ok := findStep(steps["deploy"], func(step stepView) bool {
		return strings.Contains(step.Run, "--stack-name prod-photo-resources")
	})
	if !ok {
		t.Fatalf("deploy job 沒有更新 prod-photo-resources 的步驟")
	}
	if photoStep.Env["IMAGE_URI"] != backendRepositoryURIExpression+"@"+backendDigestOutput {
		t.Errorf("更新 photo-resources 的映像必須以 digest 指定 (<repository>@<digest>)，實際是 %q", redactDigits(photoStep.Env["IMAGE_URI"]))
	}
	if photoStep.Index <= push.Index {
		t.Errorf("更新 stack 必須在推送映像 (第 %d 個步驟) 之後", push.Index+1)
	}
}

// spectra-scenario: infrastructure-environments / Fail on an unchanged backend version
// TestBackendCDFailsWhenReleaseTagExists 確認版號對應的 backend-v tag 已存在時，build job 在建置前就失敗：
// 這時 deploy 與 release 都不會執行 (deploy 依賴 build)，所以不會推送映像、不會更新 stack，也不會重複發版。
func TestBackendCDFailsWhenReleaseTagExists(t *testing.T) {
	workflow, steps := loadBackendCD(t)

	version := mustStepByID(t, steps["build"], "build", "version")
	if commandIndex(version.Run, "TAG=backend-v${VERSION}") < 0 {
		t.Errorf("版號步驟必須以 TAG=backend-v${VERSION} 組出 release tag 名稱")
	}
	fetchIndex := commandIndex(version.Run, "git", "fetch", "--tags")
	checkIndex := commandIndex(version.Run, "git", "rev-parse", "--verify")
	if fetchIndex < 0 || checkIndex < 0 || fetchIndex > checkIndex {
		t.Errorf("版號步驟必須先 git fetch --tags 同步 remote tag (位置 %d)，再檢查 tag 是否存在 (位置 %d)", fetchIndex, checkIndex)
	}

	// 檢查 tag 的那一行之後、下一個 fi 之前，必須有 exit 1，也就是 tag 已存在時步驟失敗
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
	failsWhenTagExists := false
	for _, line := range lines[checkLine+1:] {
		trimmed := strings.TrimSpace(line)
		if trimmed == "fi" {
			break
		}
		if trimmed == "exit 1" {
			failsWhenTagExists = true
		}
	}
	if !failsWhenTagExists {
		t.Errorf("tag 已存在時版號步驟必須 exit 1")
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

// mainVersionGuard 回傳 job 裡比對 origin/main 版號的步驟，也就是以 git show 讀出 origin/main 上後端版號檔的那個步驟；
// 找不到時讓測試立刻失敗。步驟必須排在 checkout 與確認 main 兩個步驟之後 (第 3 個以後)，才讀得到已取得的 origin/main。
func mainVersionGuard(t *testing.T, jobName string, steps []stepView) stepView {
	t.Helper()
	guard, ok := findStep(steps, func(step stepView) bool {
		return len(findCommands(step.Run, "git", "show", backendPyprojectOnMain)) > 0
	})
	if !ok {
		t.Fatalf("job %s 必須有步驟以 git show %s 讀出 main 目前宣告的版號", jobName, backendPyprojectOnMain)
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
	if showIndex, compareIndex := commandIndex(guard.Run, "git", "show", backendPyprojectOnMain), commandIndex(guard.Run, compare...); showIndex < 0 || showIndex > compareIndex {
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
}

// spectra-scenario: infrastructure-environments / Do not deploy an outdated commit
//
// TestBackendCDRejectsVersionNotDeclaredOnMain 確認 build 與 deploy 兩個 job 都比對「這次要部署的版號」與「origin/main 目前宣告的版號」，
// 不相等就失敗 (不推送映像、不更新 stack、不建立 tag)：CD run 的排隊順序取決於 Backend CI 跑完的先後而不是 commit 的先後，
// 較舊版號的 commit 可能在較新版號部署完成之後才輪到，沒有這項比對會把正式環境換回舊版。
// build 的比對在建置映像之前，讀版號的方式與讀這次 commit 版號的方式相同 (python3 tomllib)；
// deploy 的比對重新 fetch main，並且排在取得 AWS 憑證之前 (縮小 build 與部署之間 main 又前進的時間窗，失敗時不推送映像也不更新 stack)。
func TestBackendCDRejectsVersionNotDeclaredOnMain(t *testing.T) {
	_, steps := loadBackendCD(t)

	t.Run("build", func(t *testing.T) {
		guard := mainVersionGuard(t, "build", steps["build"])
		requireVersionMismatchFails(t, "build", guard)

		// 這次 commit 的版號 (VERSION=) 要先取得才能比對
		if assignIndex, compareIndex := commandIndex(guard.Run, "VERSION="), commandIndex(guard.Run, "[", "$VERSION", "!=", "$MAIN_VERSION", "]"); assignIndex < 0 || assignIndex > compareIndex {
			t.Errorf("build job 必須先取得這次 commit 的版號 (VERSION= 位置 %d) 再比對 (比對位置 %d)", assignIndex, compareIndex)
		}
		// 讀 main 版號與讀這次 commit 版號的解析方式相同：兩個 python3 指令都以 tomllib 讀 ['project']['version']
		pythons := findCommands(guard.Run, "python3")
		if len(pythons) != 2 {
			t.Errorf("build job 的版號步驟必須剛好有兩個 python3 指令 (這次 commit 與 main 各一個)，實際有 %d 個", len(pythons))
		}
		for _, command := range pythons {
			if !slices.ContainsFunc(command, func(token string) bool {
				return strings.Contains(token, "tomllib") && strings.Contains(token, "['project']['version']")
			}) {
				t.Errorf("build job 必須以 tomllib 讀出 ['project']['version']，實際的指令是 %q", command)
			}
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

// spectra-scenario: infrastructure-environments / Release a new backend version
// TestBackendCDUpdatesProductionStacksInOrder 確認 deploy job 依序以 aws cloudformation deploy 更新 prod-photo-resources 與
// prod-api-gateway：每次都傳入該 stack 的參數檔 (環境是 prod)、CAPABILITY_NAMED_IAM、正式執行角色與
// --no-fail-on-empty-changeset，只有 photo-resources 另外接收以 digest 指定的映像。
func TestBackendCDUpdatesProductionStacksInOrder(t *testing.T) {
	_, steps := loadBackendCD(t)
	deploys := cloudFormationDeploys(steps["deploy"])
	if len(deploys) != len(backendProductionStacks) {
		t.Fatalf("deploy job 必須有 %d 個 aws cloudformation deploy，實際有 %d 個", len(backendProductionStacks), len(deploys))
	}
	if deploys[0].Step.Index >= deploys[1].Step.Index {
		t.Errorf("兩個 stack 必須分在兩個步驟，並依序更新：先 photo-resources，後 API Gateway")
	}

	for i, want := range backendProductionStacks {
		deploy := deploys[i]
		t.Run(want.Name, func(t *testing.T) {
			if got, _ := flagValues(deploy.Tokens, "--stack-name"); !slices.Equal(got, []string{want.Name}) {
				t.Errorf("第 %d 個部署的 --stack-name 必須是 %s，實際是 %q", i+1, want.Name, got)
			}
			if got, _ := flagValues(deploy.Tokens, "--template-file"); !slices.Equal(got, []string{want.Template}) {
				t.Errorf("%s 的 --template-file 必須是 %s，實際是 %q", want.Name, want.Template, got)
			}
			source, err := parameterSource(deploy)
			if err != nil {
				t.Errorf("%s 的參數檔不符：%v", want.Name, err)
			} else if source != want.ParameterFile {
				t.Errorf("%s 必須傳入參數檔 %s，實際傳入的是 %s", want.Name, want.ParameterFile, source)
			}
			if got, _ := flagValues(deploy.Tokens, "--capabilities"); !slices.Equal(got, []string{"CAPABILITY_NAMED_IAM"}) {
				t.Errorf("%s 的 --capabilities 必須是 CAPABILITY_NAMED_IAM，實際是 %q", want.Name, got)
			}
			if !slices.Contains(deploy.Tokens, "--no-fail-on-empty-changeset") {
				t.Errorf("%s 必須帶 --no-fail-on-empty-changeset：同一個 commit 重跑時沒有變更不算失敗", want.Name)
			}
			if slices.Contains(deploy.Tokens, "--s3-bucket") {
				t.Errorf("%s 不能帶 --s3-bucket：部署角色沒有 S3 權限，模板小於 51200 位元組時不需要它", want.Name)
			}

			hasImageParameter := strings.Contains(deploy.Step.Run, backendImageParameter)
			if hasImageParameter != want.GetsImage {
				t.Errorf("%s 是否傳入映像參數 %s：預期 %v，實際 %v", want.Name, backendImageParameter, want.GetsImage, hasImageParameter)
			}
			if want.GetsImage {
				jqCommands := findCommands(deploy.Step.Run, "jq")
				if len(jqCommands) != 1 || len(jqCommands[0]) < 2 ||
					!strings.Contains(jqCommands[0][1], backendImageParameter) || !strings.Contains(jqCommands[0][1], "env.IMAGE_URI") {
					t.Errorf("%s 必須以 jq 把 %s 補進參數檔的複本 (值取自 IMAGE_URI)，實際的 jq 指令是 %q", want.Name, backendImageParameter, jqCommands)
				}
			} else if _, has := deploy.Step.Env["IMAGE_URI"]; has {
				t.Errorf("%s 不接收映像，步驟不能有 IMAGE_URI", want.Name)
			}
		})
	}
}

// TestBackendCDParameterFilesMatchTemplates 確認 Backend CD 傳入的兩個參數檔和它們的模板對得上：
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
			if _, declared := template.Parameters[backendImageParameter]; declared != stack.GetsImage {
				t.Errorf("模板 %s 是否宣告 %s：預期 %v，實際 %v", stack.Template, backendImageParameter, stack.GetsImage, declared)
			}
		})
	}
}

// spectra-scenario: infrastructure-environments / Release a new backend version
// spectra-scenario: infrastructure-environments / Do not release after a failed stack update
// TestBackendCDReleasesOnlyAfterDeploy 確認 release job 只在 deploy 成功後才執行，
// 而且 tag 與 Release 只由 release job 在已部署的 commit 上建立 (沿用本地 action 並傳對輸入)：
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
	if create.With["title"] != "Backend v${{ needs.deploy.outputs.version }}" {
		t.Errorf("Release 標題必須是 Backend v<版號>，版號取自 deploy job 的輸出，實際是 %q", create.With["title"])
	}
}

// spectra-scenario: infrastructure-environments / Release a new backend version
// TestBackendCDReleaseNotesCoverDeployedPaths 確認 Release Notes 的 commit 範圍涵蓋這次部署會帶動的所有路徑：
// 後端程式、兩份共用模板與它們的四個參數檔，這些路徑都真的存在，而且不含 AI 解析器模板。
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
	paths := logs[0][separator+1:]
	if redirect := slices.Index(paths, ">"); redirect >= 0 {
		paths = paths[:redirect]
	}

	want := append([]string{"apps/backend"}, backendSharedTemplates...)
	want = append(want, backendSharedParameterFiles...)
	for _, path := range want {
		if !slices.Contains(paths, path) {
			t.Errorf("Release Notes 的 git log 缺少路徑 %s，實際的路徑是 %q", path, paths)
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

// spectra-scenario: infrastructure-environments / Release a new backend version / Function settings come from the template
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

// spectra-scenario: infrastructure-environments / Leave the Python production stacks untouched by AI parser template changes
// spectra-scenario: infrastructure-environments / Keep Go resources out of the shared templates
// TestBackendCDDoesNotDeployAiParser 確認 Backend CD 沒有任何地方使用 AI 解析器模板 (infra/ai-parser.yaml)：
// workflow 的任何文字都不含 ai-parser，部署的模板只有兩份共用模板，更新的 stack 只有兩個正式 Python stack。
func TestBackendCDDoesNotDeployAiParser(t *testing.T) {
	workflow, steps := loadBackendCD(t)
	for _, text := range allTexts(workflow.Document) {
		lowered := strings.ToLower(text)
		if strings.Contains(lowered, "ai-parser") || strings.Contains(lowered, "aiparser") {
			t.Errorf("Backend CD 不能使用 AI 解析器模板或 stack，但出現了 %q", redactDigits(text))
		}
	}
	for _, deploy := range cloudFormationDeploys(steps["deploy"]) {
		templates, _ := flagValues(deploy.Tokens, "--template-file")
		if len(templates) != 1 || !slices.Contains(backendSharedTemplates, templates[0]) {
			t.Errorf("aws cloudformation deploy 只能部署 %q，實際的 --template-file 是 %q", backendSharedTemplates, templates)
		}
	}
}

// TestBackendCDSecretsAndVariablesAreScoped 確認 secret 與 variable 的讀取範圍：
// AWS_ACCOUNT_ID 與 AWS_REGION 只有 deploy job 讀取 (它們是 production environment 的值，其他 job 讀不到)，
// release job 只讀 lkai 的金鑰，build job 什麼都不讀；workflow 與 job 層級的 env 不含 secret，
// 舊版讀取的長期金鑰與 repository secret 名稱不再出現。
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

	for _, text := range allTexts(workflow.Document) {
		for _, name := range backendLegacyNames {
			if strings.Contains(text, name) {
				t.Errorf("workflow 不能再出現舊版的長期金鑰或 repository secret %s (出現在 %q)", name, redactDigits(text))
			}
		}
	}
}

// TestBackendCDKeepsAccountIdentifiersOut 確認 workflow 不寫入帳號 ID：
// 沒有 12 位數字，IAM ARN 的帳號欄位一律是 secrets.AWS_ACCOUNT_ID 的運算式。
func TestBackendCDKeepsAccountIdentifiersOut(t *testing.T) {
	workflow := loadWorkflowFile(t, backendCDFile)
	for _, text := range allTexts(workflow.Document) {
		if accountIDDigits.MatchString(text) {
			t.Errorf("workflow 不能出現 12 位數字 (可能是帳號 ID，以下內容已遮蔽連續數字，以免公開的 CI log 洩漏)：%q", redactDigits(text))
		}
		for _, match := range iamARNAccount.FindAllStringSubmatch(text, -1) {
			if match[1] != backendAccountIDExpression {
				t.Errorf("IAM ARN 的帳號欄位必須是 %s，實際是 %q (出現在 %q；連續數字已遮蔽，以免公開的 CI log 洩漏)", backendAccountIDExpression, redactDigits(match[1]), redactDigits(text))
			}
		}
	}
}

// TestBackendCDShellScriptsDoNotExpandExpressions 確認所有 run 都不直接展開 ${{ }}：
// 運算式的值一律先以 env 傳入，再用 shell 變數取用，避免輸入內容被當成指令執行。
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
