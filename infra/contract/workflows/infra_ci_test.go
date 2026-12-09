package workflows

import (
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
	"gopkg.in/yaml.v3"
)

const (
	// infraCIFile 是 Infra CI workflow 的檔名。
	infraCIFile = "infra-ci.yml"
	// infraCIName 是 Infra CI 在 name 欄位宣告的名稱；CD 若要以 workflow_run 監聽它，就得寫這個名稱。
	infraCIName = "Infra CI"
	// infraCIBranch 是 push 與 pull_request 觸發的分支，只有 main。
	infraCIBranch = "main"
	// infraCICfnLintPattern 是 cfn-lint 的檢查範圍，以 repo 根目錄起算的 shell 萬用字元，空白分隔兩組樣式：infra/ 根目錄的模板，以及 infra/platform/ 底下的平台模板。
	infraCICfnLintPattern = "infra/*.yaml infra/platform/*.yaml"
	// infraCIContractDirectory 是 Go 模組所在的資料夾，go test 要在這裡執行。
	infraCIContractDirectory = "infra/contract"
	// infraCIContractGoMod 是 infra/contract 的 go.mod，setup-go 的 Go 版本以它為準。
	infraCIContractGoMod = "infra/contract/go.mod"
)

// infraCIContractPackages 是 Infra CI 的 go test 必須列出的套件，不多也不少：
// 只有一個 "./..."，涵蓋 infra/contract 整個模組 (根套件、shared、aiparser、account、platform 與 workflows 子套件)，
// 之後新增子套件也會自動被執行，不會因為漏列而沒有任何 CI 檢查它。
var infraCIContractPackages = []string{"./..."}

// infraCIRequiredPaths 是 Infra CI 的 push 與 pull_request 觸發路徑都必須包含的樣式：infra/ 與 workflow 檔的任何變更都要檢查。
var infraCIRequiredPaths = []string{"infra/**", ".github/workflows/**"}

// infraCISamplePaths 是實際的檔案路徑，變更時 Infra CI 都必須被觸發：AI 解析器模板、共用的 Go 模組與另一份 workflow 檔。
var infraCISamplePaths = []string{
	"infra/ai-parser.yaml",
	"infra/contract/go.mod",
	".github/workflows/backend-ci.yml",
}

// infraCIAllowedEvents 是 Infra CI 可以使用的觸發事件：push 與 pull_request 必備，workflow_dispatch 可另外加上。
var infraCIAllowedEvents = []string{"push", "pull_request", "workflow_dispatch"}

// infraCIKnownTemplates 是 cfn-lint 必須涵蓋的模板，都在 infra/ 底下，其中包含 AI 解析器模板與平台的 photo-storage 模板。
var infraCIKnownTemplates = []string{
	"infra/account-bootstrap.yaml",
	"infra/ai-parser.yaml",
	"infra/platform/api-gateway.yaml",
	"infra/platform/photo-storage.yaml",
	"infra/photo-resources.yaml",
}

// infraCIReadOnly 是只有讀取權限的設定，workflow 層級與 job 層級的 permissions 都只能是這一組。
var infraCIReadOnly = map[string]string{"contents": "read"}

// infraCICfnLintPin 比對 pip 的版本鎖定寫法 cfn-lint==X.Y.Z，與 Backend CI 的寫法相同。
var infraCICfnLintPin = regexp.MustCompile(`^cfn-lint==[0-9]+\.[0-9]+\.[0-9]+$`)

// infraCIActionlintPin 比對 go install 的版本鎖定寫法 (套件路徑加上 @vX.Y.Z)，確保 actionlint 不會隨著上游新版而改變。
var infraCIActionlintPin = regexp.MustCompile(`^github\.com/rhysd/actionlint/cmd/actionlint@v[0-9]+\.[0-9]+\.[0-9]+$`)

// infraCIJob 是 Infra CI 裡一個 job 的名稱、節點與解析後的步驟。
type infraCIJob struct {
	// Name 是 job 在 jobs 底下的名稱。
	Name string
	// Node 是 job 的 mapping 節點，用來讀取 permissions 等欄位。
	Node *yaml.Node
	// Steps 是 job 裡解析後的步驟，順序和檔案裡寫的相同。
	Steps []stepView
}

// infraCIJobs 解析 workflow 裡每一個 job，順序和檔案裡寫的相同；job 沒有 steps 時讓測試立刻失敗。
func infraCIJobs(t *testing.T, workflow *contract.Workflow) []infraCIJob {
	t.Helper()
	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("%s 取得 job 清單失敗：%v", workflow.Path, err)
	}
	jobs := make([]infraCIJob, 0, len(names))
	for _, name := range names {
		node := mustJob(t, workflow, name)
		jobs = append(jobs, infraCIJob{Name: name, Node: node, Steps: jobSteps(t, node, name)})
	}
	return jobs
}

// infraCIJobsRunning 回傳含有以 words 開頭的指令的 job，例如 infraCIJobsRunning(jobs, "cfn-lint")。
func infraCIJobsRunning(jobs []infraCIJob, words ...string) []infraCIJob {
	var matched []infraCIJob
	for _, job := range jobs {
		_, found := findStep(job.Steps, func(step stepView) bool {
			return len(findCommands(step.Run, words...)) > 0
		})
		if found {
			matched = append(matched, job)
		}
	}
	return matched
}

// infraCIEventList 回傳 on.<event>.<key> 底下的文字清單，例如 on.push.paths；找不到時讓測試立刻失敗。
func infraCIEventList(t *testing.T, workflow *contract.Workflow, event, key string) []string {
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

// infraCIWorkflowRunFilter 回傳 workflow 的 workflow_run 觸發所監聽的 workflow 名稱。
// listens 為 false 表示這個 workflow 沒有 workflow_run 觸發；listens 為 true 而 names 是空的，
// 表示 workflow_run 沒有寫 workflows 篩選，會監聽所有 workflow (包含 Infra CI)。
func infraCIWorkflowRunFilter(t *testing.T, workflow *contract.Workflow) (listens bool, names []string) {
	t.Helper()
	triggers, ok := workflow.Triggers()
	if !ok {
		return false, nil
	}
	// on 可以寫成單一事件 (on: workflow_run)、事件清單 (on: [workflow_run]) 或 mapping，三種寫法都要檢查
	switch triggers.Kind {
	case yaml.ScalarNode:
		return triggers.Value == "workflow_run", nil
	case yaml.SequenceNode:
		return slices.Contains(stringList(t, triggers, workflow.Path+" 的 on"), "workflow_run"), nil
	}
	node, ok := contract.Lookup(triggers, "workflow_run")
	if !ok {
		return false, nil
	}
	// workflows 沒有寫、或寫成 null 時，等於沒有篩選，會監聽所有 workflow
	filter, ok := contract.Lookup(node, "workflows")
	if !ok || filter.ShortTag() == "!!null" {
		return true, nil
	}
	if text, isText := scalarText(filter); isText {
		return true, []string{text}
	}
	return true, stringList(t, filter, workflow.Path+" 的 on.workflow_run.workflows")
}

// TestInfraCITriggers 確認 Infra CI 只在 push 與 pull_request 到 main、而且 infra/ 或 workflow 檔有變更時執行，
// 除此之外只允許再加上 workflow_dispatch。
func TestInfraCITriggers(t *testing.T) {
	workflow := loadWorkflowFile(t, infraCIFile)
	triggers, ok := workflow.Triggers()
	if !ok {
		t.Fatalf("%s 沒有 on 觸發設定", workflow.Path)
	}
	events := mappingKeys(triggers)
	for _, event := range events {
		if !slices.Contains(infraCIAllowedEvents, event) {
			t.Errorf("Infra CI 不能有 %s 觸發，只允許 %q", event, infraCIAllowedEvents)
		}
	}

	for _, event := range []string{"push", "pull_request"} {
		if !slices.Contains(events, event) {
			t.Errorf("Infra CI 必須有 %s 觸發", event)
			continue
		}
		branches := infraCIEventList(t, workflow, event, "branches")
		if !slices.Equal(branches, []string{infraCIBranch}) {
			t.Errorf("%s 觸發的分支必須只有 %s，實際是 %q", event, infraCIBranch, branches)
		}
		paths := infraCIEventList(t, workflow, event, "paths")
		for _, required := range infraCIRequiredPaths {
			if !slices.Contains(paths, required) {
				t.Errorf("%s 觸發的 paths 必須包含 %s，實際是 %q", event, required, paths)
			}
		}
		for _, sample := range infraCISamplePaths {
			if !anyGlobMatches(paths, sample) {
				t.Errorf("%s 觸發的 paths 沒有涵蓋 %s：這個檔案變更時 Infra CI 必須執行", event, sample)
			}
		}
	}
}

// TestInfraCIPermissions 確認 Infra CI 的權限只有 contents: read：workflow 層級必須正好是這一組，
// job 若另外宣告 permissions 也只能是這一組，不能給 id-token 或寫入權限。
func TestInfraCIPermissions(t *testing.T) {
	workflow := loadWorkflowFile(t, infraCIFile)
	grants, present := permissionsOf(t, workflow.Document, "Infra CI 的 workflow 層級")
	if !present || !maps.Equal(grants, infraCIReadOnly) {
		t.Errorf("Infra CI 的 workflow 層級 permissions 必須只有 contents: read，實際是 %v (有宣告：%v)", grants, present)
	}
	for _, job := range infraCIJobs(t, workflow) {
		jobGrants, jobPresent := permissionsOf(t, job.Node, "job "+job.Name)
		if jobPresent && !maps.Equal(jobGrants, infraCIReadOnly) {
			t.Errorf("job %s 的 permissions 不能超過 contents: read，實際是 %v", job.Name, jobGrants)
		}
	}
}

// TestInfraCICheckoutsDoNotPersistCredentials 確認每個 job 都有 checkout，而且每個 checkout 都設 persist-credentials: false，
// 避免 token 留在 .git/config 裡，之後的步驟 (包括安裝的工具) 都讀不到它。
func TestInfraCICheckoutsDoNotPersistCredentials(t *testing.T) {
	workflow := loadWorkflowFile(t, infraCIFile)
	for _, job := range infraCIJobs(t, workflow) {
		checkouts := 0
		for _, step := range job.Steps {
			if !strings.HasPrefix(step.Uses, "actions/checkout@") {
				continue
			}
			checkouts++
			if step.With["persist-credentials"] != "false" {
				t.Errorf("job %s 的 checkout (第 %d 個步驟) 必須設 persist-credentials: false，實際是 %q", job.Name, step.Index+1, step.With["persist-credentials"])
			}
		}
		if checkouts == 0 {
			t.Errorf("job %s 沒有 checkout，就讀不到要檢查的檔案", job.Name)
		}
	}
}

// spectra-scenario: delivery-pipelines / Leave the Python production stacks untouched by AI parser template changes
// TestInfraCICfnLintCoversAllTemplates 確認 Infra CI 用鎖定版本的 cfn-lint，在 repo 根目錄檢查 infra/*.yaml 與 infra/platform/*.yaml，
// 所以 AI 解析器模板的變更也會被檢查；這個檢查只讀檔案、不會部署任何東西，Python 正式 stack 不受影響。
// 執行 cfn-lint 的步驟的 run 全文必須逐字等於 cfn-lint 加上 infraCICfnLintPattern (見 requireExactRun)。
// 執行 cfn-lint 的步驟實際的工作目錄必須是 repo 根目錄：以實際生效的值判斷 (步驟自己指定，沒指定時取自 job 層級、再取自 workflow 層級的 defaults.run.working-directory，見 workflowStepWorkingDirectory)。
func TestInfraCICfnLintCoversAllTemplates(t *testing.T) {
	workflow := loadWorkflowFile(t, infraCIFile)
	lintJobs := infraCIJobsRunning(infraCIJobs(t, workflow), "cfn-lint")
	if len(lintJobs) != 1 {
		t.Fatalf("Infra CI 必須剛好有一個 job 執行 cfn-lint，實際有 %d 個", len(lintJobs))
	}
	job := lintJobs[0]

	installStep, ok := findStep(job.Steps, func(step stepView) bool {
		return len(findCommands(step.Run, "pip", "install")) > 0
	})
	if !ok {
		t.Fatalf("job %s 必須以 pip install 安裝 cfn-lint", job.Name)
	}
	installed := findCommands(installStep.Run, "pip", "install")[0]
	if !slices.ContainsFunc(installed, infraCICfnLintPin.MatchString) {
		t.Errorf("cfn-lint 必須鎖定版本 (cfn-lint==X.Y.Z)，實際的安裝指令是 %q", installed)
	}

	lintStep, ok := findStep(job.Steps, func(step stepView) bool {
		return len(findCommands(step.Run, "cfn-lint")) > 0
	})
	if !ok {
		t.Fatalf("job %s 必須執行 cfn-lint", job.Name)
	}
	// Infra CI 沒有 CD，但看守和其他 CI 共用同一套寫法：job 與執行 cfn-lint 的步驟都必須無條件執行
	requireUnconditionalChecks(t, job.Name, job.Node, lintStep)
	// 步驟的 run 全文也必須逐字等於這一行：前面加 exit 0、後面加 || true 或多一行其他指令時，cfn-lint 指令本身仍然對，只有比對 run 全文才抓得到 (見 requireExactRun)
	requireExactRun(t, lintStep, "cfn-lint "+infraCICfnLintPattern)
	if installStep.Index >= lintStep.Index {
		t.Errorf("必須先安裝 cfn-lint (第 %d 個步驟) 再執行它 (第 %d 個步驟)", installStep.Index+1, lintStep.Index+1)
	}
	// 以實際生效的工作目錄判斷 (空字串是 repo 根目錄)：步驟沒寫時會繼承 job 或 workflow 層級的預設，只看步驟自己的欄位會誤判
	requireStepWorkingDirectory(t, workflow, job.Name, lintStep, "cfn-lint (infra/*.yaml 以 repo 根目錄起算)", "")

	lintCommands := findCommands(lintStep.Run, "cfn-lint")
	if len(lintCommands) != 1 {
		t.Fatalf("job %s 必須剛好有一個 cfn-lint 指令，實際有 %d 個", job.Name, len(lintCommands))
	}
	if args := lintCommands[0][1:]; !slices.Equal(args, strings.Fields(infraCICfnLintPattern)) {
		t.Errorf("cfn-lint 的參數必須剛好是 %s (涵蓋 infra/ 根目錄與 infra/platform/ 底下的 YAML 模板)，實際是 %q", infraCICfnLintPattern, args)
	}

	// 逐一確認已知的模板都在這個範圍內，而且確實存在，避免範圍寫錯時檢查悄悄少掉模板
	for _, template := range infraCIKnownTemplates {
		fullPath, err := contract.RepoPath(template)
		if err != nil {
			t.Fatalf("找不到 repo 根目錄：%v", err)
		}
		if _, err := os.Stat(fullPath); err != nil {
			t.Errorf("模板 %s 不存在，無法確認 cfn-lint 會檢查它：%v", template, err)
			continue
		}
		// infraCICfnLintPattern 可能含多組樣式 (以空白分隔)，只要有一組涵蓋這個模板就算涵蓋
		covered := slices.ContainsFunc(strings.Fields(infraCICfnLintPattern), func(pattern string) bool {
			matched, err := path.Match(pattern, template)
			return err == nil && matched
		})
		if !covered {
			t.Errorf("cfn-lint 的範圍 %s 沒有涵蓋模板 %s", infraCICfnLintPattern, template)
		}
	}
}

// cfnLintSource 是 TestCfnLintVersionMatchesAcrossCIs 要比對的一份 CI workflow。
type cfnLintSource struct {
	// name 是 CI 的顯示名稱，只用在失敗訊息。
	name string
	// file 是 workflow 的檔名，位於 .github/workflows 底下。
	file string
}

// cfnLintPinsIn 回傳 workflow 每個 job 的 pip install 指令裡，符合 cfn-lint==X.Y.Z 的參數，依出現順序；找不到時回傳 nil。
func cfnLintPinsIn(t *testing.T, workflow *contract.Workflow) []string {
	t.Helper()
	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("%s 取得 job 清單失敗：%v", workflow.Path, err)
	}
	var pins []string
	for _, name := range names {
		for _, step := range jobSteps(t, mustJob(t, workflow, name), name) {
			for _, command := range findCommands(step.Run, "pip", "install") {
				for _, token := range command {
					if infraCICfnLintPin.MatchString(token) {
						pins = append(pins, token)
					}
				}
			}
		}
	}
	return pins
}

// TestCfnLintVersionMatchesAcrossCIs 確認 Backend CI、Infra CI 與 Platform CI 的 cfn-lint 版本完全相同：
// 每份 workflow 的 pip install 裡剛好有一個 cfn-lint==X.Y.Z，三者的版本字串要一致。
// 要升級時三處一起改；只改其中一處時，失敗訊息會列出三者的版本，讓人看出差在哪裡。
func TestCfnLintVersionMatchesAcrossCIs(t *testing.T) {
	sources := []cfnLintSource{
		{name: "Backend CI", file: backendCIFile},
		{name: "Infra CI", file: infraCIFile},
		{name: "Platform CI", file: platformCIFile},
	}
	// versions 與 sources 同順序，是每份 workflow 寫的 cfn-lint 版本；沒有剛好一個版本時留空字串
	versions := make([]string, len(sources))
	listing := make([]string, 0, len(sources))
	for i, source := range sources {
		pins := cfnLintPinsIn(t, loadWorkflowFile(t, source.file))
		if len(pins) == 1 {
			versions[i] = pins[0]
		} else {
			t.Errorf("%s (%s) 必須剛好有一個 pip install cfn-lint==X.Y.Z，實際有 %d 個 (%q)", source.name, source.file, len(pins), pins)
		}
		version := versions[i]
		if version == "" {
			version = "沒有唯一的版本"
		}
		listing = append(listing, source.name+"："+version)
	}

	// 只比較找得到版本的 workflow；找不到的那份已經在上面回報過了
	first := ""
	mismatch := false
	for _, version := range versions {
		if version == "" {
			continue
		}
		if first == "" {
			first = version
		} else if version != first {
			mismatch = true
		}
	}
	if mismatch {
		t.Errorf("Backend CI、Infra CI 與 Platform CI 的 cfn-lint 版本必須完全相同，實際是 %s。要升級時三處一起改", strings.Join(listing, "、"))
	}
}

// TestInfraCIActionlintJob 確認 actionlint 以鎖定版本的 go install 安裝，安裝在執行之前，安裝位置也寫進了 $GITHUB_PATH，
// 而且執行時在 repo 根目錄檢查 workflow 檔 (不指定其他資料夾；以實際生效的工作目錄判斷，見 workflowStepWorkingDirectory)。
func TestInfraCIActionlintJob(t *testing.T) {
	workflow := loadWorkflowFile(t, infraCIFile)
	lintJobs := infraCIJobsRunning(infraCIJobs(t, workflow), "actionlint")
	if len(lintJobs) != 1 {
		t.Fatalf("Infra CI 必須剛好有一個 job 執行 actionlint，實際有 %d 個", len(lintJobs))
	}
	job := lintJobs[0]

	installStep, ok := findStep(job.Steps, func(step stepView) bool {
		return slices.ContainsFunc(findCommands(step.Run, "go", "install"), func(command []string) bool {
			return slices.ContainsFunc(command, infraCIActionlintPin.MatchString)
		})
	})
	if !ok {
		t.Fatalf("job %s 必須以 go install 安裝鎖定版本的 actionlint (github.com/rhysd/actionlint/cmd/actionlint@vX.Y.Z)", job.Name)
	}

	setupGo, ok := findStep(job.Steps, func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "actions/setup-go@")
	})
	if !ok {
		t.Fatalf("job %s 必須以 actions/setup-go 安裝 Go，go install 才能執行", job.Name)
	}
	if setupGo.Index >= installStep.Index {
		t.Errorf("必須先安裝 Go (第 %d 個步驟) 再執行 go install (第 %d 個步驟)", setupGo.Index+1, installStep.Index+1)
	}

	runStep, ok := findStep(job.Steps, func(step stepView) bool {
		return len(findCommands(step.Run, "actionlint")) > 0
	})
	if !ok {
		t.Fatalf("job %s 必須執行 actionlint", job.Name)
	}
	if installStep.Index >= runStep.Index {
		t.Errorf("必須先安裝 actionlint (第 %d 個步驟) 再執行它 (第 %d 個步驟)", installStep.Index+1, runStep.Index+1)
	}
	// 以實際生效的工作目錄判斷 (空字串是 repo 根目錄)：步驟沒寫時會繼承 job 或 workflow 層級的預設
	requireStepWorkingDirectory(t, workflow, job.Name, runStep, "actionlint (要在 repo 根目錄才會檢查到 .github/workflows/)", "")
	if runCommands := findCommands(runStep.Run, "actionlint"); len(runCommands) != 1 {
		t.Errorf("actionlint 步驟必須剛好執行一次，實際有 %d 次", len(runCommands))
	}

	// go install 的執行檔要寫進 $GITHUB_PATH，後續的 actionlint 指令才找得到它
	pathStep, ok := findStep(job.Steps, func(step stepView) bool {
		return slices.ContainsFunc(findCommands(step.Run, "echo"), func(command []string) bool {
			return slices.Contains(command, "$GITHUB_PATH")
		})
	})
	if !ok || pathStep.Index < installStep.Index || pathStep.Index >= runStep.Index {
		t.Errorf("job %s 必須在安裝與執行 actionlint 之間，把安裝位置寫進 $GITHUB_PATH", job.Name)
	}
}

// TestInfraCIContractTestsJob 確認 Infra CI 在 infra/contract 以 -race 並停用測試結果快取執行 go test：整個 job 所有步驟合起來只有一個 go test 指令 (不能在別的步驟另外加一個)，
// 指令與步驟的 run 都逐字等於 go test -race -count=1 ./... (整個模組，包含根套件與 shared、aiparser、account、platform、workflows 所有子套件；
// 不能少掉 -count=1，也不能多加其他選項；run 去掉前後空白、把反斜線續行接回一行之後也必須逐字等於這行，
// 不能在前面加 exit 0 或 set +e、後面加 || true 或 ; true、多一行其他指令；共用的比對規則見 goTestStepProblems)，
// 它所在步驟實際的工作目錄是 infra/contract (以實際生效的值判斷：步驟自己指定，沒指定時取自 job 層級、再取自 workflow 層級的 defaults.run.working-directory，見 workflowStepWorkingDirectory)，
// Go 版本取自 infra/contract/go.mod，而且安裝 Go 在測試之前；
// go test 所在的 workflow、job 與步驟三層的 env 都不能設 GOFLAGS，job 裡任何步驟的 run 也不能提到它 (見 goFlagsProblems)。
func TestInfraCIContractTestsJob(t *testing.T) {
	workflow := loadWorkflowFile(t, infraCIFile)
	testJobs := infraCIJobsRunning(infraCIJobs(t, workflow), "go", "test")
	if len(testJobs) != 1 {
		t.Fatalf("Infra CI 必須剛好有一個 job 執行 go test，實際有 %d 個", len(testJobs))
	}
	job := testJobs[0]

	setupGo, ok := findStep(job.Steps, func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "actions/setup-go@")
	})
	if !ok {
		t.Fatalf("job %s 必須以 actions/setup-go 安裝 Go", job.Name)
	}
	if setupGo.With["go-version-file"] != infraCIContractGoMod {
		t.Errorf("Go 版本必須取自 %s，實際是 %q", infraCIContractGoMod, setupGo.With["go-version-file"])
	}

	// 收集整個 job 所有步驟的 go test，必須剛好一個：不能只看第一個含 go test 的步驟，後面另外多加的 go test 也要被看到
	goTest := requireSingleGoTest(t, job.Name, job.Steps)
	// Infra CI 沒有 CD，但看守和其他 CI 共用同一套寫法：job 與執行 go test 的步驟都必須無條件執行，不能被 if 略過、被 continue-on-error 放行，job 也不能有 needs
	requireUnconditionalChecks(t, job.Name, job.Node, goTest.Step)
	if setupGo.Index >= goTest.Step.Index {
		t.Errorf("必須先安裝 Go (第 %d 個步驟) 再執行 go test (第 %d 個步驟)", setupGo.Index+1, goTest.Step.Index+1)
	}
	// 以實際生效的工作目錄判斷：步驟沒寫時會繼承 job 或 workflow 層級的預設，只看步驟自己的欄位會誤判
	requireStepWorkingDirectory(t, workflow, job.Name, goTest.Step, "go test", infraCIContractDirectory)
	// 指令與步驟的 run 都必須逐字等於 go test -race -count=1 ./...：
	// 套件必須剛好是 ./...，逐一列出套件 (例如 . ./account ./workflows) 會在新增或漏列子套件時，讓部分子套件沒有任何 CI 重跑；
	// 少掉 -count=1，Go 可能沿用上次的測試結果，模板改了也沒有重新檢查；
	// 多加 -run、-short 等選項也可能讓測試被篩掉、一個都不執行，CI 卻仍然顯示成功；
	// run 前面加 exit 0 或 set +e、後面加 || true 或 ; true、多一行其他指令，指令本身仍然是對的，但測試沒有真的執行或沒有決定步驟的結果
	requireExactGoTestStep(t, goTest, infraCIContractPackages...)
	// go test 所在的 workflow、job 與步驟三層的 env 都不能設 GOFLAGS，job 裡任何步驟的 run 也不能提到它 (寫進 $GITHUB_ENV 或 go env -w)：
	// Go 會把 GOFLAGS 當成額外的參數，設成 -run=^$ 就是指令與 run 一個字都沒變、卻一個測試都不執行，CI 照樣成功 (共用的規則見 goFlagsProblems)
	requireNoGoFlags(t, workflow, job.Name, job.Node, job.Steps)
}

// TestInfraCIContractFormatAndVet 確認 Infra CI 執行 go test 的 job 也在 infra/contract 檢查格式與靜態寫法：
// gofmt -l . 有輸出就失敗 (列出檔案後 exit 1)，go vet ./... 檢查整個模組，兩者都在安裝 Go 之後執行，實際的工作目錄都是 infra/contract (以實際生效的值判斷，見 workflowStepWorkingDirectory)。
// 沒有這兩項，根套件與各子套件的格式問題與可疑寫法不會被任何 CI 發現。
func TestInfraCIContractFormatAndVet(t *testing.T) {
	workflow := loadWorkflowFile(t, infraCIFile)
	testJobs := infraCIJobsRunning(infraCIJobs(t, workflow), "go", "test")
	if len(testJobs) != 1 {
		t.Fatalf("Infra CI 必須剛好有一個 job 執行 go test，實際有 %d 個", len(testJobs))
	}
	job := testJobs[0]

	setupGo, ok := findStep(job.Steps, func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "actions/setup-go@")
	})
	if !ok {
		t.Fatalf("job %s 必須以 actions/setup-go 安裝 Go", job.Name)
	}

	// gofmt 的輸出以 "$(gofmt -l .)" 收集，引號內的指令不會被切開，所以直接比對這段文字
	gofmtStep, ok := findStep(job.Steps, func(step stepView) bool {
		return strings.Contains(step.Run, "gofmt -l .")
	})
	if !ok {
		t.Fatalf("job %s 必須以 gofmt -l . 檢查格式", job.Name)
	}
	if setupGo.Index >= gofmtStep.Index {
		t.Errorf("必須先安裝 Go (第 %d 個步驟) 再執行 gofmt (第 %d 個步驟)", setupGo.Index+1, gofmtStep.Index+1)
	}
	// 以實際生效的工作目錄判斷：步驟沒寫時會繼承 job 或 workflow 層級的預設
	requireStepWorkingDirectory(t, workflow, job.Name, gofmtStep, "gofmt", infraCIContractDirectory)
	emptyChecks := findCommands(gofmtStep.Run, "[", "-n", "$unformatted", "]")
	if len(emptyChecks) != 1 {
		t.Errorf("gofmt 步驟必須剛好以 [ -n \"$unformatted\" ] 判斷有沒有未格式化的檔案，實際有 %d 個這樣的判斷", len(emptyChecks))
	}
	if checkIndex, exitIndex := commandIndex(gofmtStep.Run, "[", "-n", "$unformatted", "]"), commandIndex(gofmtStep.Run, "exit", "1"); checkIndex < 0 || exitIndex < checkIndex {
		t.Errorf("gofmt 有輸出時步驟必須 exit 1 (判斷位置 %d，exit 位置 %d)", checkIndex, exitIndex)
	}
	if commandIndex(gofmtStep.Run, "true") >= 0 || commandIndex(gofmtStep.Run, ":") >= 0 {
		t.Errorf("gofmt 步驟不能以 || true 之類的寫法放行")
	}
	if !slices.ContainsFunc(findCommands(gofmtStep.Run, "echo"), func(command []string) bool {
		return slices.ContainsFunc(command, func(token string) bool { return strings.HasPrefix(token, "::error::") })
	}) {
		t.Errorf("gofmt 失敗時必須以 ::error:: 說明原因與修正方式")
	}

	vetStep, ok := findStep(job.Steps, func(step stepView) bool {
		return len(findCommands(step.Run, "go", "vet")) > 0
	})
	if !ok {
		t.Fatalf("job %s 必須執行 go vet", job.Name)
	}
	if setupGo.Index >= vetStep.Index {
		t.Errorf("必須先安裝 Go (第 %d 個步驟) 再執行 go vet (第 %d 個步驟)", setupGo.Index+1, vetStep.Index+1)
	}
	// 以實際生效的工作目錄判斷：步驟沒寫時會繼承 job 或 workflow 層級的預設
	requireStepWorkingDirectory(t, workflow, job.Name, vetStep, "go vet", infraCIContractDirectory)
	vetCommands := findCommands(vetStep.Run, "go", "vet")
	if len(vetCommands) != 1 || !slices.Equal(vetCommands[0], []string{"go", "vet", "./..."}) {
		t.Errorf("go vet 必須剛好執行一次 go vet ./... (涵蓋整個模組)，實際是 %q", vetCommands)
	}
	if vetStep.ContinueOnError != "" || gofmtStep.ContinueOnError != "" {
		t.Errorf("gofmt 與 go vet 步驟不能設 continue-on-error：檢查失敗時 job 必須失敗")
	}
}

// TestInfraCINoWorkflowListensToInfraCI 確認 Infra CI 的 name 是 Infra CI，而且 .github/workflows/ 底下沒有任何 workflow
// 以 workflow_run 監聽它。CD 若以 workflow_run 監聽 Infra CI，Infra CI 完成後就會觸發部署，這不是 Infra CI 該做的事。
func TestInfraCINoWorkflowListensToInfraCI(t *testing.T) {
	infra := loadWorkflowFile(t, infraCIFile)
	if name, _ := textAt(infra.Document, "name"); name != infraCIName {
		t.Errorf("Infra CI 的 name 必須是 %q (workflow_run 以這個名稱指向它)，實際是 %q", infraCIName, name)
	}

	dir, err := contract.RepoPath(WorkflowsDir)
	if err != nil {
		t.Fatalf("找不到 workflow 資料夾 %s：%v", WorkflowsDir, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("讀取資料夾 %s 失敗：%v", dir, err)
	}

	var scanned []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		extension := strings.ToLower(filepath.Ext(entry.Name()))
		if extension != ".yml" && extension != ".yaml" {
			continue
		}
		scanned = append(scanned, entry.Name())

		workflow, err := contract.LoadWorkflow(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatalf("載入 %s 失敗：%v", entry.Name(), err)
		}
		listens, names := infraCIWorkflowRunFilter(t, workflow)
		if !listens {
			continue
		}
		if len(names) == 0 {
			t.Errorf("%s 以 workflow_run 監聽但沒有寫 workflows 篩選，等於監聽所有 workflow (包含 %s)", entry.Name(), infraCIName)
			continue
		}
		if slices.Contains(names, infraCIName) {
			t.Errorf("%s 以 workflow_run 監聽 %s：Infra CI 不接任何 CD，不能被 workflow_run 觸發", entry.Name(), infraCIName)
		}
	}
	if !slices.Contains(scanned, infraCIFile) {
		t.Errorf("掃描 %s 時沒有看到 %s 本身，掃描範圍不對，這項檢查等於沒有做", dir, infraCIFile)
	}
}
