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
	// infraCIFormatJob 是 Infra CI 以 gofmt 檢查 infra/contract 格式的 job 名稱，唯讀、不寫入；格式不符時由 format-autofix 修正。
	infraCIFormatJob = "format"
	// infraCIFormatAutofixJob 是 Infra CI 在 PR 上以 gofmt -w 自動修正並推回 PR 分支的 job 名稱，
	// 也是整份 workflow 唯一產生 GitHub App token、唯一引用 App 私鑰的 job (GITHUB_TOKEN 在整份 workflow 都只能讀取)。
	infraCIFormatAutofixJob = "format-autofix"
	// infraCIFormatCheckStepID 是 format job 執行 gofmt -l . 的步驟 id，設了 continue-on-error，
	// job 的輸出與最後的失敗步驟靠它的 outcome 判斷。
	infraCIFormatCheckStepID = "gofmt_check"
	// infraCIFormatFailureClause 是 format job 最後一個「不會自動修正時失敗」的步驟，if 必須有的「gofmt 檢查有問題」條件：
	// gofmt 檢查的步驟 (id 是 gofmt_check，設了 continue-on-error) 失敗時只留下 outcome。
	infraCIFormatFailureClause = "steps." + infraCIFormatCheckStepID + ".outcome == 'failure'"
	// infraCIFormatOutputName 是 format job 宣告、交給 format-autofix 判斷要不要自動修正的輸出名稱：gofmt 檢查有沒有失敗。
	// format-autofix 的 if 以 needs.format.outputs.format_failed 讀它；輸出若改名而 if 沒跟著改，format-autofix 會永遠被略過。
	infraCIFormatOutputName = "format_failed"
	// infraCISetupGoActionPrefix 是安裝 Go 的 action (actions/setup-go) 在步驟 uses 的開頭，含 @ 才不會誤認名稱只是前綴相同的其他 action。
	infraCISetupGoActionPrefix = "actions/setup-go@"
	// infraCISetupGoCacheKey 是 setup-go 控制快取的 with 輸入名稱；format 與 format-autofix 都必須明確把它設成 false。
	infraCISetupGoCacheKey = "cache"
	// infraCIAutofixCommitMessage 是 format-autofix 把修正推回 PR 分支時 commit 的訊息，範圍 infra 表示只動 infra/contract。
	infraCIAutofixCommitMessage = "style(infra): 自動修正程式碼格式 (gofmt)"
	// infraCIAutofixCheckoutRef 是 format-autofix 的 checkout 必須設的 ref：取 PR 的分支本身 (不是 PR 合併後的暫時 commit)，修正才推得回 PR 分支。
	infraCIAutofixCheckoutRef = "${{ github.head_ref }}"
)

// infraCIContractPackages 是 Infra CI 的 go test 必須列出的套件，不多也不少：
// 只有一個 "./..."，涵蓋 infra/contract 整個模組 (根套件、shared、aiparser、account、platform 與 workflows 子套件)，
// 之後新增子套件也會自動被執行，不會因為漏列而沒有任何 CI 檢查它。
var infraCIContractPackages = []string{"./..."}

// infraCIRequiredPaths 是 Infra CI 的 push 與 pull_request 觸發路徑都必須包含的樣式：infra/、workflow 檔與 cfn-lint 的安裝 action 的任何變更都要檢查。
var infraCIRequiredPaths = []string{"infra/**", ".github/workflows/**", ".github/actions/setup-cfn-lint/**"}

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

// infraCIRunsGofmtList 判斷步驟的 run 有沒有只列出格式不符檔案的 gofmt -l (不帶 -w)；
// gofmt -l . 與引號內的 unformatted="$(gofmt -l .)" 寫法都認得 (見 isGofmtListCheck)。
func infraCIRunsGofmtList(step stepView) bool {
	return slices.ContainsFunc(shellCommands(step.Run), isGofmtListCheck)
}

// infraCIAddPathspecs 回傳 git add 指令的路徑參數：略過以 - 開頭的選項 (例如 -A)，-- 之後的一律當成路徑。
// command 必須以 git add 開頭 (由 findCommands 取得)。
func infraCIAddPathspecs(command []string) []string {
	var pathspecs []string
	afterDashes := false
	for _, token := range command[2:] {
		switch {
		case afterDashes:
			pathspecs = append(pathspecs, token)
		case token == "--":
			afterDashes = true
		case strings.HasPrefix(token, "-"):
			// 選項不是路徑，略過
		default:
			pathspecs = append(pathspecs, token)
		}
	}
	return pathspecs
}

// requireInfraCIFormatSetupGo 確認 workflow 裡 jobName 這個 job (format 或 format-autofix) 有 actions/setup-go 步驟：
// 每一個的 go-version-file 都是 infra/contract/go.mod (Go 版本和其他 job 一致)，
// 而且排在第一個 checkout 之後 (go.mod 要先拿下來才讀得到)、第一個提到 gofmt 的步驟之前 (gofmt 要先安裝 Go 才有)。
func requireInfraCIFormatSetupGo(t *testing.T, workflow *contract.Workflow, jobName string) {
	t.Helper()
	steps := jobSteps(t, mustJob(t, workflow, jobName), jobName)
	checkout, hasCheckout := findStep(steps, isCheckoutStep)
	gofmtStep, hasGofmt := findStep(steps, func(step stepView) bool { return strings.Contains(step.Run, "gofmt") })
	action := strings.TrimSuffix(infraCISetupGoActionPrefix, "@")

	found := 0
	for _, step := range steps {
		if !usesActionNamed(step.Uses, action) {
			continue
		}
		found++
		if got := step.With["go-version-file"]; got != infraCIContractGoMod {
			t.Errorf("job %s 的 %s (第 %d 個步驟) 的 Go 版本必須取自 %s，實際是 %q", jobName, action, step.Index+1, infraCIContractGoMod, redactDigits(got))
		}
		if hasCheckout && step.Index < checkout.Index {
			t.Errorf("job %s 的 %s (第 %d 個步驟) 必須排在 checkout (第 %d 個步驟) 之後：go.mod 要先拿下來才讀得到 Go 版本", jobName, action, step.Index+1, checkout.Index+1)
		}
		if hasGofmt && step.Index > gofmtStep.Index {
			t.Errorf("job %s 的 %s (第 %d 個步驟) 必須排在第一個執行 gofmt 的步驟 (第 %d 個步驟) 之前", jobName, action, step.Index+1, gofmtStep.Index+1)
		}
	}
	if found == 0 {
		t.Errorf("job %s 必須以 %s 安裝 Go，沒有 Go 就沒有 gofmt 可以執行", jobName, action)
	}
}

// requireInfraCIGofmtCheckStep 確認 format job 的 gofmt 檢查步驟 (id 是 gofmt_check)：
// 設 continue-on-error: true (格式不符時先不讓 job 失敗，是否失敗由 outputs 與最後一步決定)，在 infra/contract 執行 gofmt -l .；
// 而且格式不符時真的會失敗：gofmt -l 列出檔案時結束碼仍是 0，所以必須以 [ -n "$unformatted" ] 判斷有沒有輸出，有輸出就 exit 1，
// 不能以 || true 或 : 之類的寫法放行，也要以 ::error:: 說明原因。
// 步驟若不會失敗，outcome 永遠不是 failure，format-autofix 與最後的失敗步驟都不會被觸發，格式問題會被悄悄放過。
func requireInfraCIGofmtCheckStep(t *testing.T, workflow *contract.Workflow, jobName string, check stepView) {
	t.Helper()
	if check.ContinueOnError != "true" {
		t.Errorf("job %s 的 %s 步驟必須設 continue-on-error: true (格式不符時先不讓 job 失敗，是否失敗由 outputs 與最後一步決定)，實際是 %q", jobName, infraCIFormatCheckStepID, redactDigits(check.ContinueOnError))
	}
	if !infraCIRunsGofmtList(check) {
		t.Errorf("job %s 的 %s 步驟必須執行 gofmt -l . 列出格式不符的檔案 (不帶 -w)", jobName, infraCIFormatCheckStepID)
	}
	// 以實際生效的工作目錄判斷：步驟沒寫時會繼承 job 或 workflow 層級的預設
	requireStepWorkingDirectory(t, workflow, jobName, check, "gofmt -l .", infraCIContractDirectory)

	if emptyChecks := findCommands(check.Run, "[", "-n", "$unformatted", "]"); len(emptyChecks) != 1 {
		t.Errorf("job %s 的 %s 步驟必須剛好以 [ -n \"$unformatted\" ] 判斷有沒有未格式化的檔案，實際有 %d 個這樣的判斷", jobName, infraCIFormatCheckStepID, len(emptyChecks))
	}
	if checkIndex, exitIndex := commandIndex(check.Run, "[", "-n", "$unformatted", "]"), commandIndex(check.Run, "exit", "1"); checkIndex < 0 || exitIndex < checkIndex {
		t.Errorf("job %s 的 %s 步驟在 gofmt 有輸出時必須 exit 1 (判斷位置 %d，exit 位置 %d)", jobName, infraCIFormatCheckStepID, checkIndex, exitIndex)
	}
	if commandIndex(check.Run, "true") >= 0 || commandIndex(check.Run, ":") >= 0 {
		t.Errorf("job %s 的 %s 步驟不能以 || true 之類的寫法放行", jobName, infraCIFormatCheckStepID)
	}
	if !slices.ContainsFunc(findCommands(check.Run, "echo"), func(command []string) bool {
		return slices.ContainsFunc(command, func(token string) bool { return strings.HasPrefix(token, "::error::") })
	}) {
		t.Errorf("job %s 的 %s 步驟在格式不符時必須以 ::error:: 說明原因", jobName, infraCIFormatCheckStepID)
	}
}

// TestInfraCITriggers 確認 Infra CI 只在 push 與 pull_request 到 main、而且 infra/、workflow 檔或 cfn-lint 的安裝 action 有變更時執行，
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

// TestInfraCICheckoutsDoNotPersistCredentials 確認除了 format-autofix 以外的每個 job 都有 checkout，而且每個 checkout 都設 persist-credentials: false，
// 避免 token 留在 .git/config 裡，之後的步驟 (包括安裝的工具) 都讀不到它。
// format-autofix 要靠 checkout 留在 .git/config 的 App token 把修正推回 PR 分支，所以不在這裡檢查：
// 它的 checkout 由 TestInfraCIFormatAutofixUsesAppToken 檢查，必須使用 App token 而且不能關掉保存憑證。
func TestInfraCICheckoutsDoNotPersistCredentials(t *testing.T) {
	workflow := loadWorkflowFile(t, infraCIFile)
	for _, job := range infraCIJobs(t, workflow) {
		if job.Name == infraCIFormatAutofixJob {
			continue
		}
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
// TestInfraCICfnLintCoversAllTemplates 確認 Infra CI 用 cfn-lint，在 repo 根目錄檢查 infra/*.yaml 與 infra/platform/*.yaml，
// 所以 AI 解析器模板的變更也會被檢查；這個檢查只讀檔案、不會部署任何東西，Python 正式 stack 不受影響。
// cfn-lint 的安裝方式與版本不在這裡看守，由 TestSetupCfnLintActionPinsOneVersion、TestTemplateLintJobsUseSetupCfnLintAction 與 TestWorkflowsDoNotInstallCfnLintDirectly 負責。
// 執行 cfn-lint 的步驟的 run 全文必須逐字等於 cfn-lint 加上 infraCICfnLintPattern (見 requireExactRun)。
// 執行 cfn-lint 的步驟實際的工作目錄必須是 repo 根目錄：以實際生效的值判斷 (步驟自己指定，沒指定時取自 job 層級、再取自 workflow 層級的 defaults.run.working-directory，見 workflowStepWorkingDirectory)。
// checkout 只能取觸發這次 CI 的 commit：不設 repository，ref 不寫或逐字是 ${{ github.sha }} (見 requiredCheckoutProblems)。
func TestInfraCICfnLintCoversAllTemplates(t *testing.T) {
	workflow := loadWorkflowFile(t, infraCIFile)
	lintJobs := infraCIJobsRunning(infraCIJobs(t, workflow), "cfn-lint")
	if len(lintJobs) != 1 {
		t.Fatalf("Infra CI 必須剛好有一個 job 執行 cfn-lint，實際有 %d 個", len(lintJobs))
	}
	job := lintJobs[0]
	// 模板檢查是必要檢查：checkout 改取別的版本，CI 通過就不代表觸發的 commit 通過
	requireCheckoutsUseTriggeringCommit(t, workflow, job.Name)

	lintStep, ok := findStep(job.Steps, func(step stepView) bool {
		return len(findCommands(step.Run, "cfn-lint")) > 0
	})
	if !ok {
		t.Fatalf("job %s 必須執行 cfn-lint", job.Name)
	}
	// Infra CI 沒有 CD，但看守和其他 CI 共用同一套寫法：job 與執行 cfn-lint 的步驟都必須無條件執行
	requireUnconditionalChecks(t, workflow, job.Name, job.Node, lintStep)
	// 步驟的 run 全文也必須逐字等於這一行：前面加 exit 0、後面加 || true 或多一行其他指令時，cfn-lint 指令本身仍然對，只有比對 run 全文才抓得到 (見 requireExactRun)
	requireExactRun(t, lintStep, "cfn-lint "+infraCICfnLintPattern)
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
// go test 所在的 workflow、job 與步驟三層的 env 都不能設 GOFLAGS，job 裡任何步驟的 run 也不能提到它 (見 goFlagsProblems)；
// checkout 只能取觸發這次 CI 的 commit：不設 repository，ref 不寫或逐字是 ${{ github.sha }} (見 requiredCheckoutProblems)。
func TestInfraCIContractTestsJob(t *testing.T) {
	workflow := loadWorkflowFile(t, infraCIFile)
	testJobs := infraCIJobsRunning(infraCIJobs(t, workflow), "go", "test")
	if len(testJobs) != 1 {
		t.Fatalf("Infra CI 必須剛好有一個 job 執行 go test，實際有 %d 個", len(testJobs))
	}
	job := testJobs[0]
	// 契約測試是必要檢查：checkout 改取別的版本，CI 通過就不代表觸發的 commit 通過
	requireCheckoutsUseTriggeringCommit(t, workflow, job.Name)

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
	requireUnconditionalChecks(t, workflow, job.Name, job.Node, goTest.Step)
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

// TestInfraCIContractVet 確認 Infra CI 執行 go test 的 job 也在 infra/contract 檢查靜態寫法：
// go vet ./... 檢查整個模組，在安裝 Go 之後執行，實際的工作目錄是 infra/contract (以實際生效的值判斷，見 workflowStepWorkingDirectory)，而且不能設 continue-on-error。
// 沒有這項，根套件與各子套件的可疑寫法不會被任何 CI 發現。
// 格式 (gofmt) 不在這個 job 檢查，改由獨立的 format job 負責，見 TestInfraCIFormatJob 與 TestInfraCIContractTestsJobSkipsGofmt。
func TestInfraCIContractVet(t *testing.T) {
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
	if vetStep.ContinueOnError != "" {
		t.Errorf("go vet 步驟不能設 continue-on-error：檢查失敗時 job 必須失敗")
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

// 以下是 format 與 format-autofix 兩個 job 的檢查。
// Infra CI 比照 Backend Go CI 分成唯讀的 format (gofmt 檢查) 與 PR 專用的 format-autofix (gofmt -w 後推回 PR 分支)，
// 所以這裡呼叫和另外三個 CI 相同的共用規則 (autofix_rules_test.go、push_verification_rules_test.go、app_token_rules_test.go、
// permission_rules_test.go、action_pinning_rules_test.go、working_directory_rules_test.go)，
// 再加上 infra/contract 專屬的檢查：工作目錄、Go 版本檔、修正 commit 的訊息與範圍。

// TestInfraCIFormatJob 確認 format job 是唯讀的 gofmt 檢查：
// permissions 剛好是 contents: read、checkout 不保存憑證、取 PR 分支最新的 commit (不設 repository)，
// Go 版本取自 infra/contract/go.mod 而且安裝在 gofmt 之前；
// id 是 gofmt_check 的步驟在 infra/contract 執行 gofmt -l . 並設 continue-on-error: true (格式不符時先不讓 job 失敗)，格式不符時仍會以 exit 1 結束 (見 requireInfraCIGofmtCheckStep)；
// job 的 outputs.format_failed 是這個步驟有沒有失敗，交給 format-autofix 決定要不要修正。
// 「不會自動修正時失敗」的最後一步由 TestInfraCIFormatFallback 檢查。
func TestInfraCIFormatJob(t *testing.T) {
	workflow := loadWorkflowFile(t, infraCIFile)
	job := mustJob(t, workflow, infraCIFormatJob)

	grants, present := permissionsOf(t, job, "job "+infraCIFormatJob)
	if !present || !maps.Equal(grants, infraCIReadOnly) {
		t.Errorf("job %s 的 permissions 必須剛好是 contents: read (只檢查格式，不寫入)，實際是 %v (有宣告：%v)", infraCIFormatJob, grants, present)
	}
	requireCheckoutsDropCredentials(t, workflow, infraCIFormatJob)
	requireCheckoutsPullRequestHead(t, workflow, infraCIFormatJob)
	requireInfraCIFormatSetupGo(t, workflow, infraCIFormatJob)

	steps := jobSteps(t, job, infraCIFormatJob)
	check, ok := findStep(steps, func(step stepView) bool { return step.ID == infraCIFormatCheckStepID })
	if !ok {
		t.Errorf("job %s 必須有 id 是 %s 的步驟，format-autofix 與最後的失敗步驟都靠它的結果判斷", infraCIFormatJob, infraCIFormatCheckStepID)
	} else {
		requireInfraCIGofmtCheckStep(t, workflow, infraCIFormatJob, check)
	}

	outputs, _ := textAt(job, "outputs", infraCIFormatOutputName)
	if want := "${{ " + infraCIFormatFailureClause + " }}"; strings.Join(strings.Fields(outputs), " ") != want {
		t.Errorf("job %s 的 outputs.%s 必須是 %s，實際是 %q", infraCIFormatJob, infraCIFormatOutputName, want, redactDigits(outputs))
	}
}

// TestInfraCIFormatFallback 確認 format job 最後一個步驟是「不會自動修正時失敗」的步驟：
// if 剛好兩段，一段是 gofmt 檢查有問題 (steps.gofmt_check.outcome == 'failure')，另一段是「不是 pull_request 觸發，或 PR 來自 fork」，
// run 最後單獨一行 exit 1，而且沒有 continue-on-error。
// 這兩種情況都不會自動修正：push 與手動執行的 workflow_dispatch 沒有修正 job (若只看 push，手動執行時的問題會被悄悄放過)，
// 來自 fork 的 PR 拿不到 App 的私鑰、修正推不回 fork。
func TestInfraCIFormatFallback(t *testing.T) {
	workflow := loadWorkflowFile(t, infraCIFile)
	requireAutofixFallback(t, workflow, infraCIFormatJob, infraCIFormatFailureClause)
}

// TestInfraCIFormatAutofixUsesFormatOutput 確認 format-autofix 的 if 接得上 format job 的輸出：
// if 以 && 切開後有剛好一段 needs.format.outputs.format_failed == 'true'，而且 format_failed 是 format job 的 outputs 實際宣告的名稱。
// 輸出若改名而 if 沒跟著改，needs.format.outputs.<不存在的名稱> 會是空字串，format-autofix 永遠被略過，其他測試卻都通過。
func TestInfraCIFormatAutofixUsesFormatOutput(t *testing.T) {
	workflow := loadWorkflowFile(t, infraCIFile)
	requireNeedsOutputCondition(t, workflow, infraCIFormatAutofixJob, infraCIFormatJob, infraCIFormatOutputName)
}

// TestInfraCIFormatAutofixNeedsFormat 確認 format-autofix 剛好只依賴 format：
// 不依賴 cfn-lint、actionlint 與 contract-tests，所以模板檢查或測試失敗時，gofmt 的問題仍會被自動修正，不必等到別的檢查修好才處理格式。
func TestInfraCIFormatAutofixNeedsFormat(t *testing.T) {
	workflow := loadWorkflowFile(t, infraCIFile)
	job := mustJob(t, workflow, infraCIFormatAutofixJob)
	if needs := jobNeeds(t, job, infraCIFormatAutofixJob); !slices.Equal(needs, []string{infraCIFormatJob}) {
		t.Errorf("job %s 的 needs 必須剛好是 [%s] (不依賴其他檢查，其他檢查失敗時仍要修正格式)，實際是 %q", infraCIFormatAutofixJob, infraCIFormatJob, needs)
	}
}

// TestInfraCIAutofixRunsOnlyForSameRepositoryPullRequests 確認 format-autofix 的 if 限定 pull_request 與「PR 來自本 repo」
// (沒有 ||，也沒有 always()、failure()、cancelled()，所以 push 到 main 與手動執行時不會推送修正 commit；
// fork 的 PR 拿不到 App 的私鑰，GitHub 不把 secret 交給 fork 的 PR，修正推不回 fork，所以也不會執行、誤報「沒有設定 secret」)。
func TestInfraCIAutofixRunsOnlyForSameRepositoryPullRequests(t *testing.T) {
	workflow := loadWorkflowFile(t, infraCIFile)
	requireAutofixJobCondition(t, workflow, infraCIFormatAutofixJob)
}

// TestInfraCIFormatAutofixUsesAppToken 確認 format-autofix 以 GitHub App 的安裝 token 推送：
// 剛好一個以 commit SHA 固定的 actions/create-github-app-token 步驟 (client-id 取自變數 AUTOFIX_APP_CLIENT_ID、private-key 取自 secret AUTOFIX_APP_PRIVATE_KEY、
// 只要求 permission-contents: write、repositories 只涵蓋目前這個 repo、沒有 env)，
// 而且每個 checkout 都排在它之後、以它的輸出當 token 且不關掉 persist-credentials，留在 .git/config 的憑證才是 App token，
// 之後的 git push 才會以它推送，推回的 commit 才會像一般推送一樣觸發 CI。
func TestInfraCIFormatAutofixUsesAppToken(t *testing.T) {
	workflow := loadWorkflowFile(t, infraCIFile)
	requireAppTokenStep(t, workflow, infraCIFormatAutofixJob)
	requireCheckoutUsesAppToken(t, workflow, infraCIFormatAutofixJob)
}

// TestInfraCIFormatAutofixPreCheckoutWorkingDirectory 確認 format-autofix 排在 checkout 之前的 run 步驟 (檢查 GitHub App 設定) 自己指定了工作目錄：
// 這個 job 若在 defaults.run.working-directory 指定 infra/contract，checkout 之前這個資料夾還不存在，
// run 步驟沒有自己指定工作目錄 (例如 working-directory: .) 的話，會因為找不到工作目錄而失敗；
// actionlint 不會抓這種錯，只有修正 job 真的被觸發時才會發現。
func TestInfraCIFormatAutofixPreCheckoutWorkingDirectory(t *testing.T) {
	workflow := loadWorkflowFile(t, infraCIFile)
	requirePreCheckoutWorkingDirectory(t, workflow, infraCIFormatAutofixJob)
}

// TestInfraCIFormatAutofixPushesAfterVerification 確認 format-autofix 先確認、通過才推送：
// 含 git push 的步驟排在執行 gofmt -l (只列出格式不符的檔案，不帶 -w，見 gofmtPushVerifications) 的步驟之後，
// 這個確認步驟沒有 continue-on-error 與 if，推送步驟沒有 if 與 continue-on-error，而且確認步驟有 exit 加上固定的非 0 整數。
// 先確認再推回，沒修好的結果就不會被推回 PR 分支；gofmt -l 列出不符的檔案時結束碼也是 0，只靠 exit 1 才會讓確認失敗的步驟失敗、擋下後面的推送。
func TestInfraCIFormatAutofixPushesAfterVerification(t *testing.T) {
	workflow := loadWorkflowFile(t, infraCIFile)
	requirePushAfterVerification(t, workflow, infraCIFormatAutofixJob, gofmtPushVerifications)
}

// TestInfraCIFormatAutofixRunsGofmtInContract 確認 format-autofix 只用 gofmt 修正 infra/contract 的格式：
// 剛好有一個 gofmt -w . 的修正指令，以及一個排在它之後、另外的步驟執行 gofmt -l 確認 (兩者實際的工作目錄都是 infra/contract，
// 在別的資料夾執行會修正或確認到不相干的檔案，或什麼都沒做卻通過)，Go 版本取自 infra/contract/go.mod；
// 整個 job 不執行 go 與 goimports：go generate、go fix、go mod tidy 這類指令會改到程式的內容，而修正 commit 推回之前沒有人審查。
func TestInfraCIFormatAutofixRunsGofmtInContract(t *testing.T) {
	workflow := loadWorkflowFile(t, infraCIFile)
	job := mustJob(t, workflow, infraCIFormatAutofixJob)
	steps := jobSteps(t, job, infraCIFormatAutofixJob)
	requireInfraCIFormatSetupGo(t, workflow, infraCIFormatAutofixJob)

	fixStep, hasFix := findStep(steps, func(step stepView) bool { return len(findCommands(step.Run, "gofmt", "-w")) > 0 })
	verifyStep, hasVerify := findStep(steps, infraCIRunsGofmtList)
	if !hasFix {
		t.Errorf("job %s 必須有執行 gofmt -w . 的步驟，沒有的話格式不符的檔案不會被修正", infraCIFormatAutofixJob)
	} else {
		fixCommands := findCommands(fixStep.Run, "gofmt", "-w")
		if len(fixCommands) != 1 || !slices.Equal(fixCommands[0], []string{"gofmt", "-w", "."}) {
			t.Errorf("job %s 的修正步驟 %q 必須剛好執行一次 gofmt -w . (只修正格式，不加 -s、-r 這類會改到程式內容的選項)，實際是 %s", infraCIFormatAutofixJob, redactDigits(fixStep.Name), redactCommands(fixCommands))
		}
		requireStepWorkingDirectory(t, workflow, infraCIFormatAutofixJob, fixStep, "gofmt -w", infraCIContractDirectory)
	}
	if !hasVerify {
		t.Errorf("job %s 必須有執行 gofmt -l 的確認步驟，推送之前要先確認沒有剩下的格式問題", infraCIFormatAutofixJob)
	} else {
		requireStepWorkingDirectory(t, workflow, infraCIFormatAutofixJob, verifyStep, "gofmt -l (推送前的確認)", infraCIContractDirectory)
	}
	if hasFix && hasVerify && fixStep.Index >= verifyStep.Index {
		t.Errorf("job %s 的 gofmt -w (第 %d 個步驟) 必須排在另一個步驟的 gofmt -l 確認 (第 %d 個步驟) 之前：確認要確認修正之後的結果", infraCIFormatAutofixJob, fixStep.Index+1, verifyStep.Index+1)
	}

	for _, step := range steps {
		for _, command := range shellCommands(step.Run) {
			if program := programName(command[0]); program == "go" || program == "goimports" {
				t.Errorf("job %s 的步驟 %q 執行了 %s：format-autofix 只能以 gofmt -w . 修正格式，go generate、go fix、go mod tidy、goimports 這類指令會改到程式的內容", infraCIFormatAutofixJob, redactDigits(step.Name), program)
			}
		}
	}
}

// TestInfraCIFormatAutofixCommit 確認 format-autofix 推回 PR 分支的修正 commit：
// 每個 checkout 都以 ${{ github.head_ref }} 取 PR 的分支本身 (預設會取到 PR 合併後的暫時 commit，沒有分支可以推)；
// 整個 job 剛好一個 git commit，訊息是 style(infra): 自動修正程式碼格式 (gofmt)；
// 每個 git add 的範圍都只有 infra/contract (步驟的工作目錄加上路徑參數之後剛好是 infra/contract，不會把別處的變更一起 commit)，而且至少有一個 git add。
// 修正 commit 只改 infra/contract 底下的 Go 檔、不含 workflow 檔，GitHub App 沒有 Workflows 權限也推得動。
func TestInfraCIFormatAutofixCommit(t *testing.T) {
	workflow := loadWorkflowFile(t, infraCIFile)
	job := mustJob(t, workflow, infraCIFormatAutofixJob)
	steps := jobSteps(t, job, infraCIFormatAutofixJob)

	for _, step := range steps {
		if !isCheckoutStep(step) {
			continue
		}
		if ref := collapseSpaces(step.With["ref"]); ref != infraCIAutofixCheckoutRef {
			t.Errorf("job %s 的 checkout (第 %d 個步驟) 的 ref 必須是 %s (取 PR 的分支本身，修正才推得回去)，實際是 %q", infraCIFormatAutofixJob, step.Index+1, infraCIAutofixCheckoutRef, redactDigits(ref))
		}
	}

	var commits [][]string
	adds := 0
	for _, step := range steps {
		commits = append(commits, findCommands(step.Run, "git", "commit")...)
		for _, add := range findCommands(step.Run, "git", "add") {
			adds++
			directory := workflowStepWorkingDirectory(t, workflow, infraCIFormatAutofixJob, step)
			pathspecs := infraCIAddPathspecs(add)
			if len(pathspecs) != 1 || path.Clean(path.Join(directory, pathspecs[0])) != infraCIContractDirectory {
				t.Errorf("job %s 的步驟 %q 的 git add 範圍必須剛好是 %s (工作目錄 %s 加上路徑參數 %q)，才不會把別處的變更一起 commit", infraCIFormatAutofixJob, redactDigits(step.Name), infraCIContractDirectory, directoryText(directory), redactAll(pathspecs))
			}
		}
	}
	if adds == 0 {
		t.Errorf("job %s 必須有 git add 把 %s 底下的修正加入 commit，沒有的話修正不會被 commit", infraCIFormatAutofixJob, infraCIContractDirectory)
	}
	if len(commits) != 1 {
		t.Errorf("job %s 必須剛好有一個 git commit，實際有 %d 個", infraCIFormatAutofixJob, len(commits))
		return
	}
	if messages, _ := flagValues(commits[0], "-m"); !slices.Equal(messages, []string{infraCIAutofixCommitMessage}) {
		t.Errorf("job %s 的 git commit 訊息必須是 %q，實際是 %q", infraCIFormatAutofixJob, infraCIAutofixCommitMessage, redactAll(messages))
	}
}

// TestInfraCIFormatCacheDisabled 確認 format 與 format-autofix 的 actions/setup-go 步驟都明確寫 cache: false：
// gofmt 不需要下載任何 Go 模組，用不到快取；format-autofix 是會把修正推回 repo 的 job，快取的內容可能被別的 run 寫入，所以不還原快取。
// 沒寫就是用預設值，預設可能開啟快取，所以沒寫也算不符。
func TestInfraCIFormatCacheDisabled(t *testing.T) {
	workflow := loadWorkflowFile(t, infraCIFile)
	for _, jobName := range []string{infraCIFormatJob, infraCIFormatAutofixJob} {
		requireSetupCacheDisabled(t, workflow, jobName, infraCISetupGoActionPrefix, infraCISetupGoCacheKey)
	}
}

// TestInfraCIAutofixQueue 確認 format-autofix 的 job 層級 concurrency：group 是 autofix-pr-${{ github.event.pull_request.number }}，
// 和 Backend CI 的 lint-autofix、Backend Go CI 與 Web CI 的 format-autofix 完全相同 (不含 github.workflow)，cancel-in-progress 明確寫 false。
// 四個修正 job 分屬四個 workflow、卻推到同一個 PR 分支，用同一個 group 排隊：後執行的等前一個結束才 checkout，已包含前一個的修正，推送才不會被拒絕；
// 排隊時不取消執行中的修正 job，避免四個 workflow 的修正 job 互相取消，導致其中一邊的修正沒有推回 (git push 在遠端是原子更新，被取消也不會停在一半)。
func TestInfraCIAutofixQueue(t *testing.T) {
	workflow := loadWorkflowFile(t, infraCIFile)
	requireAutofixQueue(t, workflow, infraCIFormatAutofixJob)
}

// TestInfraCIPrivateKeyOnlyInAutofix 確認整份 Infra CI 只有 format-autofix 引用 GitHub App 的私鑰 secret (AUTOFIX_APP_PRIVATE_KEY)：
// workflow 層級與其他 job 都不能引用它，任何 job 也不能整包或動態取用 secrets、不能寫 secrets: inherit；
// 其他 job 若拿到私鑰，就能自己產生可以推送到本 repo 任何分支的 App token。
func TestInfraCIPrivateKeyOnlyInAutofix(t *testing.T) {
	workflow := loadWorkflowFile(t, infraCIFile)
	requirePrivateKeyOnlyIn(t, workflow, infraCIFormatAutofixJob)
}

// TestInfraCINoGitHubTokenWrite 確認整份 Infra CI 沒有任何 job (含 workflow 層級) 以 GITHUB_TOKEN 寫入：
// workflow 層級與每個 job 的 permissions 都沒有 write，每個 job 也都明確宣告 permissions (或由 workflow 層級宣告)，不套用 repo 設定的預設權限 (預設可能含寫入)；
// 寫入改由 format-autofix 產生的 GitHub App 安裝 token 負責，GITHUB_TOKEN 只能讀取。
// 另外 format 與 format-autofix 都必須自己宣告 permissions: contents: read：新增的修正 job 不能因為沒寫而悄悄套用預設權限。
func TestInfraCINoGitHubTokenWrite(t *testing.T) {
	workflow := loadWorkflowFile(t, infraCIFile)
	requireNoGitHubTokenWrite(t, workflow)
	for _, jobName := range []string{infraCIFormatJob, infraCIFormatAutofixJob} {
		grants, present := permissionsOf(t, mustJob(t, workflow, jobName), "job "+jobName)
		if !present || !maps.Equal(grants, infraCIReadOnly) {
			t.Errorf("job %s 的 permissions 必須剛好是 contents: read (GITHUB_TOKEN 只能讀取，寫入由 App token 負責)，實際是 %v (有宣告：%v)", jobName, grants, present)
		}
	}
}

// TestInfraCIWriteJobsPinThirdPartyActions 確認 Infra CI 每個可寫入的 job (permissions 有 write，或讀得到 App 私鑰；目前只有 format-autofix) 裡的第三方 action 都以 40 碼小寫十六進位的 commit SHA 固定：
// GitHub 官方的 actions/* (checkout、setup-go) 維持版本 tag，repo 內 ./ 開頭的本地 action 不需要版本。
// format-autofix 的 checkout 刻意保留推送用的 App token，job 也讀得到 App 的私鑰，之後若加進第三方 action，tag 被移動或覆寫時，那個步驟就讀得到它們；commit SHA 不會被移動。
// (actions/create-github-app-token 雖然屬於官方前綴，仍以 commit SHA 固定，由 TestInfraCIFormatAutofixUsesAppToken 檢查。)
// 整份 workflow 找不到任何可寫入的 job 時也算失敗，所以 format-autofix 不存在時這項測試也會失敗。
func TestInfraCIWriteJobsPinThirdPartyActions(t *testing.T) {
	workflow := loadWorkflowFile(t, infraCIFile)
	requireWriteJobsPinThirdPartyActions(t, workflow)
}

// TestInfraCIContractTestsJobSkipsGofmt 確認執行 go test 的 job (Infra Contract Tests) 只執行 go vet 與測試，不再檢查 gofmt (改由 format job 檢查)：
// 沒有任何步驟的 run 提到 gofmt，也沒有 outputs (outputs 是為了把 gofmt 的結果交給修正 job，現在在 format job)。
// 格式檢查若同時留在這個 job，格式不符時這個 job 會直接失敗，修正 job 修好之後推回的 commit 要等下一輪才會通過，而且和 format job 重複。
func TestInfraCIContractTestsJobSkipsGofmt(t *testing.T) {
	workflow := loadWorkflowFile(t, infraCIFile)
	testJobs := infraCIJobsRunning(infraCIJobs(t, workflow), "go", "test")
	if len(testJobs) != 1 {
		t.Fatalf("Infra CI 必須剛好有一個 job 執行 go test，實際有 %d 個", len(testJobs))
	}
	job := testJobs[0]
	for _, step := range job.Steps {
		// 直接找文字，不用 findCommands：gofmt 常寫在引號內的 $(...) 裡，findCommands 看不到
		if strings.Contains(step.Run, "gofmt") {
			t.Errorf("job %s 的步驟 %q 執行了 gofmt：這個 job 只執行 go vet 與測試，格式檢查由 %s job 負責", job.Name, redactDigits(step.Name), infraCIFormatJob)
		}
	}
	if _, has := contract.Lookup(job.Node, "outputs"); has {
		t.Errorf("job %s 不能有 outputs：gofmt 的結果由 %s job 的 outputs 交給 %s", job.Name, infraCIFormatJob, infraCIFormatAutofixJob)
	}
}
