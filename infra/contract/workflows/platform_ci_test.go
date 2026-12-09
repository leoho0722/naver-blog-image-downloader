package workflows

import (
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

const (
	// platformCIFile 是 Platform CI workflow 的檔名。
	platformCIFile = "platform-ci.yml"
	// platformCIName 是 Platform CI 在 name 欄位宣告的名稱；Platform CD 若要以 workflow_run 監聽它，就得寫這個名稱。
	platformCIName = "Platform CI"
	// platformCIBranch 是 push 與 pull_request 觸發的分支，只有 main。
	platformCIBranch = "main"
	// platformCITemplateLintJob 是以鎖定版本的 cfn-lint 檢查平台模板的 job 名稱，只讀取。
	platformCITemplateLintJob = "template-lint"
	// platformCIContractTestsJob 是在 infra/contract 執行平台一致性測試的 job 名稱，只讀取。
	platformCIContractTestsJob = "contract-tests"
	// platformCICfnLintPattern 是 cfn-lint 的檢查範圍，以 repo 根目錄起算的 shell 萬用字元，只涵蓋平台模板 (infra/platform 底下的 YAML)。
	platformCICfnLintPattern = "infra/platform/*.yaml"
	// platformCIContractDirectory 是 Go 模組所在的資料夾，go test 要在這裡執行。
	platformCIContractDirectory = "infra/contract"
	// platformCIContractGoMod 是 infra/contract 的 go.mod，setup-go 的 Go 版本以它為準。
	platformCIContractGoMod = "infra/contract/go.mod"
	// platformCIContractGoSum 是 infra/contract 的 go.sum，setup-go 的快取以它為依據。
	platformCIContractGoSum = "infra/contract/go.sum"
)

// platformCIContractPackages 是 contract-tests 的 go test 必須依序列出的套件，不多也不少：
// 根套件 (.) 與平台的子套件 (./platform)。
// 根套件放著公開入口偵測、刪除政策分類表等共用函式與它們的自測；Platform CD 只等 Platform CI，
// 這些自測若只剩 Infra CI 會執行，偵測器退化時部署關卡就擋不住，所以 Platform CI 也要執行根套件 (觸發路徑本來就含根套件的檔案)。
// 其他子套件由 Backend CI、Backend Go CI 與 Infra CI 負責。
var platformCIContractPackages = []string{".", "./platform"}

// platformCIExpectedPaths 是 Platform CI 的 push 與 pull_request 觸發路徑，必須恰好等於這份清單 (元素與順序都相同)：
// 平台模板與版號檔 (infra/platform 底下的全部，含 VERSION)、API Gateway 的兩個參數檔 (測試與正式)、photo-storage 的兩個參數檔 (測試與正式)、
// 平台的一致性檢查 (infra/contract/platform)、根套件的 Go 檔案與 Go 模組檔，以及 Platform CI 這份 workflow 本身。
var platformCIExpectedPaths = []string{
	"infra/platform/**",
	"infra/params/prod-api-gateway.json",
	"infra/params/test-api-gateway.json",
	"infra/params/prod-photo-storage.json",
	"infra/params/test-photo-storage.json",
	"infra/contract/platform/**",
	"infra/contract/*.go",
	"infra/contract/go.mod",
	"infra/contract/go.sum",
	".github/workflows/platform-ci.yml",
}

// platformCIIncludedSamples 是實際的檔案路徑，變更時一定要觸發 Platform CI：
// 平台模板、版號檔、兩個 API Gateway 參數檔、photo-storage 的模板與兩個參數檔、平台的一致性檢查、根套件與 Go 模組檔。
var platformCIIncludedSamples = []string{
	"infra/platform/api-gateway.yaml",
	"infra/platform/VERSION",
	"infra/platform/photo-storage.yaml",
	"infra/params/prod-api-gateway.json",
	"infra/params/test-api-gateway.json",
	"infra/params/prod-photo-storage.json",
	"infra/params/test-photo-storage.json",
	"infra/contract/platform/api_gateway_test.go",
	"infra/contract/template.go",
	"infra/contract/go.mod",
}

// platformCIExcludedSamples 是實際的檔案路徑，變更時不能觸發 Platform CI：
// photo-resources 與 AI 解析器的模板與參數檔、Backend 共用模板的檢查 (infra/contract/shared)，以及 Python 後端。
var platformCIExcludedSamples = []string{
	"infra/photo-resources.yaml",
	"infra/ai-parser.yaml",
	"infra/params/prod-photo-resources.json",
	"infra/contract/shared/photo_resources_test.go",
	"apps/backend/pyproject.toml",
}

// platformCIReadOnly 是只有讀取權限的設定，workflow 層級與每個 job 的 permissions 都只能是這一組。
var platformCIReadOnly = map[string]string{"contents": "read"}

// platformCIEventList 回傳 on.<event>.<key> 底下的文字清單，例如 on.push.paths；找不到時讓測試立刻失敗。
func platformCIEventList(t *testing.T, workflow *contract.Workflow, event, key string) []string {
	t.Helper()
	triggers, ok := workflow.Triggers()
	if !ok {
		t.Fatalf("%s 沒有 on 觸發設定", workflow.Path)
	}
	node, ok := contract.Lookup(triggers, event, key)
	if !ok {
		t.Fatalf("%s 的 %s 觸發沒有設定 %s", workflow.Path, event, key)
	}
	return stringList(t, node, "on."+event+"."+key)
}

// platformCIJobSteps 回傳 workflow 每個 job 的名稱 (依檔案順序) 與解析後的步驟，步驟以 job 名稱為鍵。
func platformCIJobSteps(t *testing.T, workflow *contract.Workflow) ([]string, map[string][]stepView) {
	t.Helper()
	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("%s 取得 job 清單失敗：%v", workflow.Path, err)
	}
	steps := make(map[string][]stepView, len(names))
	for _, name := range names {
		steps[name] = jobSteps(t, mustJob(t, workflow, name), name)
	}
	return names, steps
}

// platformCIJobsRunning 回傳含有以 words 開頭的指令的 job 名稱，依 names 的順序，例如 platformCIJobsRunning(names, steps, "cfn-lint")。
func platformCIJobsRunning(names []string, steps map[string][]stepView, words ...string) []string {
	var matched []string
	for _, name := range names {
		_, found := findStep(steps[name], func(step stepView) bool {
			return len(findCommands(step.Run, words...)) > 0
		})
		if found {
			matched = append(matched, name)
		}
	}
	return matched
}

// TestPlatformCIName 確認 Platform CI 的 name 是 Platform CI：Platform CD 以 workflow_run 監聽它時，就是靠這個名稱指向它。
func TestPlatformCIName(t *testing.T) {
	workflow := loadWorkflowFile(t, platformCIFile)
	if name, _ := textAt(workflow.Document, "name"); name != platformCIName {
		t.Errorf("Platform CI 的 name 必須是 %q (workflow_run 以這個名稱指向它)，實際是 %q", platformCIName, name)
	}
}

// spectra-scenario: delivery-pipelines / Leave the Python release line untouched by API Gateway changes
// TestPlatformCITriggerPaths 確認 Platform CI 的觸發設定：
// 事件只有 push、pull_request 與 workflow_dispatch；push 與 pull_request 都只在 main 上觸發，
// 兩者的觸發路徑都恰好是 platformCIExpectedPaths (元素與順序都相同)；涵蓋的樣本都符合，不涵蓋的樣本都不符合；路徑裡沒有萬用字元的檔案都真的存在。
func TestPlatformCITriggerPaths(t *testing.T) {
	workflow := loadWorkflowFile(t, platformCIFile)
	triggers, ok := workflow.Triggers()
	if !ok {
		t.Fatalf("%s 沒有 on 觸發設定", workflow.Path)
	}
	events := slices.Sorted(slices.Values(mappingKeys(triggers)))
	if want := []string{"pull_request", "push", "workflow_dispatch"}; !slices.Equal(events, want) {
		t.Errorf("Platform CI 的觸發事件必須剛好是 %q，實際是 %q", want, events)
	}

	for _, event := range []string{"push", "pull_request"} {
		paths := platformCIEventList(t, workflow, event, "paths")
		if !slices.Equal(paths, platformCIExpectedPaths) {
			t.Errorf("%s 的觸發路徑必須恰好是 %q (元素與順序都相同)，實際是 %q", event, platformCIExpectedPaths, paths)
		}
		branches := platformCIEventList(t, workflow, event, "branches")
		if !slices.Equal(branches, []string{platformCIBranch}) {
			t.Errorf("%s 觸發的分支必須只有 %s，實際是 %q", event, platformCIBranch, branches)
		}
		for _, sample := range platformCIIncludedSamples {
			if !anyGlobMatches(paths, sample) {
				t.Errorf("%s 的觸發路徑沒有涵蓋 %s：這個檔案變更時 Platform CI 必須執行，實際的路徑是 %q", event, sample, paths)
			}
		}
		for _, sample := range platformCIExcludedSamples {
			if anyGlobMatches(paths, sample) {
				t.Errorf("%s 的觸發路徑不能涵蓋 %s：這個檔案的變更不需要執行平台檢查", event, sample)
			}
		}
	}

	// 觸發路徑裡沒有萬用字元的檔案都要真的存在，避免檔名打錯時觸發條件悄悄失效
	for _, path := range platformCIEventList(t, workflow, "push", "paths") {
		if strings.ContainsAny(path, "*?[") {
			continue
		}
		fullPath, err := contract.RepoPath(path)
		if err != nil {
			t.Fatalf("找不到 repo 根目錄：%v", err)
		}
		if _, err := os.Stat(fullPath); err != nil {
			t.Errorf("觸發路徑 %s 指向的檔案不存在：%v", path, err)
		}
	}
}

// TestPlatformCIJobs 確認 Platform CI 只有兩個 job：template-lint 與 contract-tests。
// 之後若要加 job (例如自動修正)，要先改設計與這個測試，不能悄悄多出一個有寫入能力的 job。
func TestPlatformCIJobs(t *testing.T) {
	workflow := loadWorkflowFile(t, platformCIFile)
	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("%s 取得 job 清單失敗：%v", workflow.Path, err)
	}
	want := []string{platformCITemplateLintJob, platformCIContractTestsJob}
	if !slices.Equal(slices.Sorted(slices.Values(names)), slices.Sorted(slices.Values(want))) {
		t.Errorf("Platform CI 的 job 必須剛好是 %q，實際是 %q", want, names)
	}
}

// TestPlatformCIWorkflowPermissions 確認 Platform CI 的權限：workflow 層級與每個 job 都明確宣告，而且只有 contents: read。
func TestPlatformCIWorkflowPermissions(t *testing.T) {
	workflow := loadWorkflowFile(t, platformCIFile)
	grants, present := permissionsOf(t, workflow.Document, "Platform CI 的 workflow 層級")
	if !present || !maps.Equal(grants, platformCIReadOnly) {
		t.Errorf("Platform CI 的 workflow 層級 permissions 必須只有 contents: read，實際是 %v (有宣告：%v)", grants, present)
	}

	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("%s 取得 job 清單失敗：%v", workflow.Path, err)
	}
	for _, name := range names {
		jobGrants, jobPresent := permissionsOf(t, mustJob(t, workflow, name), "job "+name)
		if !jobPresent || !maps.Equal(jobGrants, platformCIReadOnly) {
			t.Errorf("job %s 的 permissions 必須只有 contents: read，實際是 %v (有宣告：%v)", name, jobGrants, jobPresent)
		}
	}
}

// TestPlatformCICheckoutsDropCredentials 確認兩個 job 都有 checkout，而且每個 checkout 都設 persist-credentials: false：
// 兩個 job 都會安裝工具並執行檢查，不能讓它們讀到 token。
func TestPlatformCICheckoutsDropCredentials(t *testing.T) {
	workflow := loadWorkflowFile(t, platformCIFile)
	for _, jobName := range []string{platformCITemplateLintJob, platformCIContractTestsJob} {
		requireCheckoutsDropCredentials(t, workflow, jobName)
	}
}

// spectra-scenario: delivery-pipelines / Leave the Python release line untouched by API Gateway changes
// TestPlatformCITemplateLintJob 確認剛好一個 job (template-lint) 以鎖定版本的 cfn-lint 檢查平台模板：
// 先安裝 Python，再 pip install cfn-lint==X.Y.Z (版本符合 cfnLintPin)，然後在 repo 根目錄執行 cfn-lint infra/platform/*.yaml，參數剛好是這一組；
// 執行 cfn-lint 的步驟，run 去掉前後空白、把反斜線續行接回一行之後必須逐字等於 cfn-lint infra/platform/*.yaml
// (不能在前面加 exit 0 或 set +e、後面加 || true 或 ; true、多一行其他指令，否則檢查沒有真的執行、或沒有決定步驟的結果，CI 仍然顯示成功，Platform CD 照樣部署；共用的比對規則見 exactRunProblem)；
// 步驟實際的工作目錄必須是 repo 根目錄：以實際生效的值判斷 (步驟自己指定，沒指定時取自 job 層級、再取自 workflow 層級的 defaults.run.working-directory，見 workflowStepWorkingDirectory)，
// 所以只在 workflow 層級設了預設目錄也會被抓到；job 另外不能設定 defaults。
func TestPlatformCITemplateLintJob(t *testing.T) {
	workflow := loadWorkflowFile(t, platformCIFile)
	names, steps := platformCIJobSteps(t, workflow)
	if lintJobs := platformCIJobsRunning(names, steps, "cfn-lint"); !slices.Equal(lintJobs, []string{platformCITemplateLintJob}) {
		t.Fatalf("Platform CI 必須剛好有一個 job (%s) 執行 cfn-lint，實際執行的 job 是 %q", platformCITemplateLintJob, lintJobs)
	}
	own := steps[platformCITemplateLintJob]
	job := mustJob(t, workflow, platformCITemplateLintJob)
	if _, has := contract.Lookup(job, "defaults"); has {
		t.Errorf("job %s 不能設定 defaults：cfn-lint 必須在 repo 根目錄執行，預設的工作目錄會改變它的起點", platformCITemplateLintJob)
	}

	setupPython, ok := findStep(own, func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "actions/setup-python@")
	})
	if !ok {
		t.Fatalf("job %s 必須以 actions/setup-python 安裝 Python，pip 才有固定的來源", platformCITemplateLintJob)
	}

	installStep, ok := findStep(own, func(step stepView) bool {
		return len(findCommands(step.Run, "pip", "install")) > 0
	})
	if !ok {
		t.Fatalf("job %s 必須以 pip install 安裝 cfn-lint", platformCITemplateLintJob)
	}
	pinned := slices.ContainsFunc(findCommands(installStep.Run, "pip", "install"), func(command []string) bool {
		return slices.ContainsFunc(command, cfnLintPin.MatchString)
	})
	if !pinned {
		t.Errorf("cfn-lint 必須鎖定版本 (cfn-lint==X.Y.Z)，實際的安裝指令是 %q", findCommands(installStep.Run, "pip", "install"))
	}
	if setupPython.Index >= installStep.Index {
		t.Errorf("必須先安裝 Python (第 %d 個步驟) 再以 pip 安裝 cfn-lint (第 %d 個步驟)", setupPython.Index+1, installStep.Index+1)
	}

	lintStep, ok := findStep(own, func(step stepView) bool {
		return len(findCommands(step.Run, "cfn-lint")) > 0
	})
	if !ok {
		t.Fatalf("job %s 必須執行 cfn-lint", platformCITemplateLintJob)
	}
	// 模板檢查是 Platform CD 部署前的關卡：job 與執行 cfn-lint 的步驟都必須無條件執行，不能被 if 略過、被 continue-on-error 放行，job 也不能有 needs
	requireUnconditionalChecks(t, platformCITemplateLintJob, job, lintStep)
	// run 必須只有那一個 cfn-lint 指令：只看抽出來的指令與參數，看不到前面的 exit 0、後面的 || true 這類 shell 控制流程
	requireExactRun(t, lintStep, "cfn-lint "+platformCICfnLintPattern)
	if installStep.Index >= lintStep.Index {
		t.Errorf("必須先安裝 cfn-lint (第 %d 個步驟) 再執行它 (第 %d 個步驟)", installStep.Index+1, lintStep.Index+1)
	}
	// 以實際生效的工作目錄判斷 (空字串是 repo 根目錄)：步驟沒寫時會繼承 job 或 workflow 層級的預設，只看步驟自己的欄位會誤判
	requireStepWorkingDirectory(t, workflow, platformCITemplateLintJob, lintStep, "cfn-lint (infra/platform/*.yaml 以 repo 根目錄起算)", "")

	lintCommands := findCommands(lintStep.Run, "cfn-lint")
	if len(lintCommands) != 1 {
		t.Fatalf("job %s 必須剛好有一個 cfn-lint 指令，實際有 %d 個", platformCITemplateLintJob, len(lintCommands))
	}
	if args := lintCommands[0][1:]; !slices.Equal(args, []string{platformCICfnLintPattern}) {
		t.Errorf("cfn-lint 的參數必須剛好是 %s (平台模板)，實際是 %q", platformCICfnLintPattern, args)
	}
}

// spectra-scenario: delivery-pipelines / Leave the Python release line untouched by API Gateway changes
// TestPlatformCIContractTestsJob 確認剛好一個 job (contract-tests) 在 infra/contract 以 -race 並停用測試結果快取執行 go test，只測根套件 (.) 與 ./platform：
// 安裝 Go 在測試之前；Go 版本取自 infra/contract/go.mod，快取依據是 infra/contract/go.sum；
// 整個 job 所有步驟合起來只有一個 go test 指令 (不能在別的步驟另外加一個)，它所在步驟實際的工作目錄是 infra/contract
// (以實際生效的值判斷：步驟自己指定，沒指定時取自 job 層級、再取自 workflow 層級的 defaults.run.working-directory，見 workflowStepWorkingDirectory)，
// 而且指令與步驟的 run 都逐字等於 go test -race -count=1 . ./platform
// (不能少掉 -count=1，也不能多加 -run、-short 等選項，套件不能多列、少列或換順序；
// run 去掉前後空白、把反斜線續行接回一行之後也必須逐字等於這行，不能在前面加 exit 0 或 set +e、後面加 || true 或 ; true、多一行其他指令；共用的比對規則見 goTestStepProblems)；
// go test 所在的 workflow、job 與步驟三層的 env 都不能設 GOFLAGS，job 裡任何步驟的 run 也不能提到它 (見 goFlagsProblems)。
func TestPlatformCIContractTestsJob(t *testing.T) {
	workflow := loadWorkflowFile(t, platformCIFile)
	names, steps := platformCIJobSteps(t, workflow)
	if testJobs := platformCIJobsRunning(names, steps, "go", "test"); !slices.Equal(testJobs, []string{platformCIContractTestsJob}) {
		t.Fatalf("Platform CI 必須剛好有一個 job (%s) 執行 go test，實際執行的 job 是 %q", platformCIContractTestsJob, testJobs)
	}
	own := steps[platformCIContractTestsJob]

	setupGo, ok := findStep(own, func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "actions/setup-go@")
	})
	if !ok {
		t.Fatalf("job %s 必須以 actions/setup-go 安裝 Go", platformCIContractTestsJob)
	}
	if setupGo.With["go-version-file"] != platformCIContractGoMod {
		t.Errorf("Go 版本必須取自 %s，實際是 %q", platformCIContractGoMod, setupGo.With["go-version-file"])
	}
	if setupGo.With["cache-dependency-path"] != platformCIContractGoSum {
		t.Errorf("Go 的快取依據必須是 %s，實際是 %q", platformCIContractGoSum, setupGo.With["cache-dependency-path"])
	}

	// 收集整個 job 所有步驟的 go test，必須剛好一個：不能只看第一個含 go test 的步驟，後面另外多加的 go test 也要被看到
	goTest := requireSingleGoTest(t, platformCIContractTestsJob, own)
	// 契約測試是 Platform CD 部署前的關卡：job 與執行 go test 的步驟都必須無條件執行，不能被 if 略過 (例如只在 pull_request 執行、main 的 push 略過)、被 continue-on-error 放行，job 也不能有 needs
	requireUnconditionalChecks(t, platformCIContractTestsJob, mustJob(t, workflow, platformCIContractTestsJob), goTest.Step)
	if setupGo.Index >= goTest.Step.Index {
		t.Errorf("必須先安裝 Go (第 %d 個步驟) 再執行 go test (第 %d 個步驟)", setupGo.Index+1, goTest.Step.Index+1)
	}
	// 以實際生效的工作目錄判斷：步驟沒寫時會繼承 job 或 workflow 層級的預設，只看步驟自己的欄位會誤判
	requireStepWorkingDirectory(t, workflow, platformCIContractTestsJob, goTest.Step, "go test", platformCIContractDirectory)
	// 指令與步驟的 run 都必須逐字等於 go test -race -count=1 . ./platform：少掉 -count=1，Go 可能沿用上次的測試結果，模板改了也沒有重新檢查；
	// 少列根套件 (.)，根套件的自測就沒有任何會擋住 Platform CD 的 CI 執行；
	// 多加 -run、-short 等選項，或多列、少列套件，都可能讓測試被篩掉、一個都不執行，CI 卻仍然顯示成功；
	// run 前面加 exit 0 或 set +e、後面加 || true 或 ; true、多一行其他指令，指令本身仍然是對的，但測試沒有真的執行或沒有決定步驟的結果，Platform CD 照樣部署
	requireExactGoTestStep(t, goTest, platformCIContractPackages...)
	// go test 所在的 workflow、job 與步驟三層的 env 都不能設 GOFLAGS，job 裡任何步驟的 run 也不能提到它 (寫進 $GITHUB_ENV 或 go env -w)：
	// Go 會把 GOFLAGS 當成額外的參數，設成 -run=^$ 就是指令與 run 一個字都沒變、卻一個測試都不執行，CI 照樣成功，Platform CD 照樣部署 (共用的規則見 goFlagsProblems)
	requireNoGoFlags(t, workflow, platformCIContractTestsJob, mustJob(t, workflow, platformCIContractTestsJob), own)
}

// TestPlatformCIConcurrency 確認 workflow 層級的 concurrency 比照 Backend Go CI：
// PR 以編號共用 group 並取消還在執行的舊 run；push 與手動執行以 run_id 各自分組，不會被取消 (Platform CD 只接在成功的 Platform CI 之後)。
func TestPlatformCIConcurrency(t *testing.T) {
	workflow := loadWorkflowFile(t, platformCIFile)
	requirePullRequestConcurrency(t, workflow)
}

// TestPlatformCIHasNoWriteOrDeployment 確認 Platform CI 只檢查、不部署，也拿不到任何寫入或 AWS 的能力：
// 沒有 job 宣告 environment (部署用的保護規則與 secrets 都掛在 environment 上)，沒有 job 呼叫其他 workflow，
// 沒有 aws 指令、沒有 git push，也沒有取得 AWS 或 GitHub App 憑證的 action；
// 整份 workflow 沒有 id-token 權限 (不能向 AWS 換取角色)，也沒有任何 secrets 的引用 (包括整包取用與省略 ${{ }} 的寫法)。
func TestPlatformCIHasNoWriteOrDeployment(t *testing.T) {
	workflow := loadWorkflowFile(t, platformCIFile)
	names, steps := platformCIJobSteps(t, workflow)
	for _, name := range names {
		job := mustJob(t, workflow, name)
		if _, has := contract.Lookup(job, "environment"); has {
			t.Errorf("job %s 宣告了 environment：Platform CI 不部署，不能使用 environment", name)
		}
		if _, has := contract.Lookup(job, "uses"); has {
			t.Errorf("job %s 呼叫了其他 workflow：Platform CI 不能借用其他 workflow 的權限或部署", name)
		}
		for _, step := range steps[name] {
			if len(findCommands(step.Run, "aws")) > 0 {
				t.Errorf("job %s 的步驟 %q 執行了 aws 指令：Platform CI 只讀取，不碰 AWS", name, step.Name)
			}
			if len(findCommands(step.Run, "git", "push")) > 0 {
				t.Errorf("job %s 的步驟 %q 執行了 git push：Platform CI 只讀取，不推送任何 commit", name, step.Name)
			}
			if strings.HasPrefix(step.Uses, "aws-actions/") || strings.HasPrefix(step.Uses, "actions/create-github-app-token@") {
				t.Errorf("job %s 的步驟 %q 使用了 %s：這類 action 會取得 AWS 或 GitHub App 的憑證，Platform CI 不需要", name, step.Name, step.Uses)
			}
		}
	}

	// 整份 workflow 的每一段文字，包括鍵的名稱 (例如 permissions 底下的 id-token，或 job 層級的 secrets:)
	texts := allTexts(workflow.Document)
	for _, text := range texts {
		if strings.Contains(text, "id-token") {
			t.Errorf("Platform CI 不能有 id-token 權限：它是用來向 AWS 換取角色的，Platform CI 不需要")
		}
		if secretsWordPattern.MatchString(normalizeSecretExpression(text)) {
			t.Errorf("Platform CI 不能提到 secrets：這份 workflow 不需要任何 secret，也不能整包取用")
		}
	}
	if referenced := referencedNames(secretReference, texts); len(referenced) > 0 {
		t.Errorf("Platform CI 不能引用 secrets，實際引用了 %q", referenced)
	}
}
