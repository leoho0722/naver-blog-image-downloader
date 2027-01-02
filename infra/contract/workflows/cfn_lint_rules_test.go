package workflows

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// 這個檔案看守 cfn-lint 的安裝方式：版號與 Python 版本只寫在本地 action (.github/actions/setup-cfn-lint/action.yml) 一處，
// Backend CI、Infra CI 與 Platform CI 的模板檢查 job 都用這個 action 安裝，整個 .github/workflows/ 不再有任何步驟自己安裝 cfn-lint。
// 失敗訊息只列 workflow、job 與步驟的名稱 (名稱裡 6 位以上的連續數字會先遮蔽)，不印出指令或 action 的原始內容，
// 避免原始輸入裡的帳號 ID 之類的數字跑進公開的 CI log。
// 各項規則都寫成不需要 *testing.T 的純函式 (回傳問題清單，空清單代表通過)，再由 Test 開頭的函式載入實際的檔案並把問題轉成測試失敗；
// 純函式另外有表格測試，確認它接受正確的寫法、也真的擋得下各種錯誤的寫法。

const (
	// setupCfnLintActionFile 是安裝 cfn-lint 的本地 composite action 的定義檔，以 repo 根目錄起算；cfn-lint 的版號與 Python 版本只寫在這個檔案。
	setupCfnLintActionFile = ".github/actions/setup-cfn-lint/action.yml"
	// localActionsDir 是本地 action 的資料夾，以 repo 根目錄起算；每個子資料夾是一個 action。
	localActionsDir = ".github/actions"
	// setupCfnLintActionUses 是 workflow 步驟 uses 呼叫這個 action 的寫法；本地 action 不帶版本，內容跟著 checkout 出來的 commit 走。
	setupCfnLintActionUses = "./.github/actions/setup-cfn-lint"
	// cfnLintCompositeUsing 是 composite action 在 runs.using 的值：安裝步驟直接寫在 action 裡。
	cfnLintCompositeUsing = "composite"
	// cfnLintSetupPythonPrefix 是安裝 Python 的 action (actions/setup-python) 在步驟 uses 的開頭，含 @ 才不會誤認名稱只是前綴相同的其他 action。
	cfnLintSetupPythonPrefix = "actions/setup-python@"
	// cfnLintCheckoutPrefix 是 checkout 的 action (actions/checkout) 在步驟 uses 的開頭，含 @ 才不會誤認名稱只是前綴相同的其他 action。
	cfnLintCheckoutPrefix = "actions/checkout@"
)

// cfnLintPin 比對 pip 的版本鎖定寫法 cfn-lint==X.Y.Z；整段文字都必須符合。
var cfnLintPin = regexp.MustCompile(`^cfn-lint==[0-9]+\.[0-9]+\.[0-9]+$`)

// pythonRequirement 拆出套件參數開頭的套件名稱 (第 1 組)：名稱後面可以什麼都沒有，或接版本條件、額外選項、網址與環境條件
// (cfn-lint==1.61.0、cfn-lint>=1、cfn-lint[graph]、cfn-lint @ 網址、cfn-lint; python_version > "3")；整段文字都必須符合。
// 含斜線的檔名與路徑 (例如 infra/photo-resources.yaml) 不會符合。
var pythonRequirement = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]*)\s*([=<>~!@;\[].*)?$`)

// pythonNameSeparators 比對 Python 套件名稱裡視為相同的分隔字元 (連續的 -、_、.)。
var pythonNameSeparators = regexp.MustCompile(`[-_.]+`)

// pipProgram 比對 pip 的程式名稱：pip、pip3、pip3.12。
var pipProgram = regexp.MustCompile(`^pip[0-9.]*$`)

// acquiringSubcommands 是安裝或取得套件的子命令：pip 的 install、download、wheel，pipx 的 install、run、inject、upgrade，
// uv 的 tool install、tool run、tool upgrade、pip install、add、run，以及 brew、apt-get 等工具的 install。
// 其中 run 只有 pipx 與 uv 會順便取得套件，別的程式 (npm run、make run、docker run) 只是執行，見 acquiresCfnLint。
// 查詢用的 show、list、freeze 與移除用的 uninstall 不在裡面。
var acquiringSubcommands = []string{"install", "download", "wheel", "inject", "upgrade", "add", "run"}

// isCfnLintRequirement 判斷一個參數是不是指向 cfn-lint 這個套件。
// 名稱依 Python 套件名稱的規則 (PEP 503) 正規化後比對：不分大小寫，連續的 -、_、. 視為同一個字元，所以 cfn_lint、CFN-Lint 與 cfn.lint 都是同一個套件。
func isCfnLintRequirement(token string) bool {
	match := pythonRequirement.FindStringSubmatch(token)
	return match != nil && pythonNameSeparators.ReplaceAllString(strings.ToLower(match[1]), "-") == "cfn-lint"
}

// acquiresCfnLint 判斷一個指令是不是安裝或取得 cfn-lint：先有安裝或取得套件的子命令 (acquiringSubcommands，或程式就是 uvx)，後面才有指向 cfn-lint 的參數。
// 子命令 run 前面要有 pipx 或 uv 才算；其他子命令不分程式，寧可多報也不漏掉沒列到的安裝工具。
// 查詢 (pip show cfn-lint、command -v cfn-lint) 與執行 cfn-lint 本身都不算。
func acquiresCfnLint(command []string) bool {
	acquiring := false
	// runAcquires 表示前面出現過 pipx 或 uv，後面的 run 會取得套件
	runAcquires := false
	for index, token := range command {
		if acquiring && isCfnLintRequirement(token) {
			return true
		}
		program := programName(token)
		if program == "uvx" || (index > 0 && slices.Contains(acquiringSubcommands, token) && (token != "run" || runAcquires)) {
			acquiring = true
		}
		if program == "pipx" || program == "uv" {
			runAcquires = true
		}
	}
	return false
}

// isPythonPackageInstall 判斷一個指令是不是以 pip、pipx、uv 或 uvx 安裝、取得 Python 套件 (不分哪個套件)；
// 程式可以出現在任何位置，所以 python -m pip install 與 .venv/bin/pip install 都算。
func isPythonPackageInstall(command []string) bool {
	for index, token := range command {
		program := programName(token)
		if program == "uvx" {
			return true
		}
		if (pipProgram.MatchString(program) || program == "pipx" || program == "uv") && slices.ContainsFunc(command[index+1:], func(option string) bool {
			return slices.Contains(acquiringSubcommands, option)
		}) {
			return true
		}
	}
	return false
}

// cfnLintCI 是一份要用 setup-cfn-lint action 安裝 cfn-lint 的 CI workflow。
type cfnLintCI struct {
	// name 是 CI 的顯示名稱，只用在失敗訊息。
	name string
	// file 是 workflow 的檔名，位於 .github/workflows 底下。
	file string
}

// cfnLintCIs 是會以 cfn-lint 檢查模板的三份 CI workflow，每一份剛好有一個 job 執行 cfn-lint。
var cfnLintCIs = []cfnLintCI{
	{name: "Backend CI", file: backendCIFile},
	{name: "Infra CI", file: infraCIFile},
	{name: "Platform CI", file: platformCIFile},
}

// cfnLintJob 是 workflow 裡一個執行 cfn-lint 的 job。
type cfnLintJob struct {
	// name 是 job 在 jobs 底下的名稱。
	name string
	// steps 是 job 解析後的步驟，順序和檔案裡寫的相同。
	steps []stepView
}

// numberedSteps 依清單的順序填上每個步驟的 Index (從 0 開始)，讓合成的步驟和 jobSteps 解析出來的一樣有位置；
// 回傳新的清單，不改動傳入的步驟。
func numberedSteps(steps ...stepView) []stepView {
	// numbered 是複製出來、填好 Index 的步驟清單
	numbered := slices.Clone(steps)
	for index := range numbered {
		numbered[index].Index = index
	}
	return numbered
}

// cfnLintActionProblems 檢查 setup-cfn-lint action 的內容，回傳所有不符之處 (全部符合時是空清單)：
//   - runs.using 必須是 composite；
//   - 所有步驟合起來必須剛好有一個安裝套件的指令 (見 isPythonPackageInstall)，而且它的參數剛好有一個 cfn-lint 套件，寫成 cfn-lint==X.Y.Z (鎖定版本)；
//   - 必須剛好有一個 actions/setup-python 步驟，以 python-version 指定 Python 版本，而且排在 pip install 之前 (pip 才有固定的來源)。
//
// using 是 action 的 runs.using，steps 是 composite action 的步驟。
// 訊息只列步驟的位置與名稱 (名稱先遮蔽 6 位以上的連續數字)，不印出指令的原始內容。
func cfnLintActionProblems(using string, steps []stepView) []string {
	var problems []string
	if using != cfnLintCompositeUsing {
		problems = append(problems, fmt.Sprintf("runs.using 必須是 %s (安裝步驟直接寫在 action 裡)", cfnLintCompositeUsing))
	}

	// installSteps 是含有安裝套件指令的步驟，順序和 action 裡寫的相同
	var installSteps []stepView
	// installCommands 是 action 所有步驟裡安裝套件的指令，順序和 action 裡寫的相同 (同一個步驟可以有好幾個)
	var installCommands [][]string
	for _, step := range steps {
		// commands 是這個步驟裡安裝或取得套件的指令，辨識方式和 workflow 端的 cfnLintInstallProblems 相同，python -m pip install 這類寫法也算
		var commands [][]string
		for _, command := range shellCommands(step.Run) {
			if isPythonPackageInstall(command) || acquiresCfnLint(command) {
				commands = append(commands, command)
			}
		}
		if len(commands) > 0 {
			installSteps = append(installSteps, step)
			installCommands = append(installCommands, commands...)
		}
	}
	if len(installCommands) != 1 {
		problems = append(problems, fmt.Sprintf("必須剛好有一個安裝套件的指令，實際有 %d 個 (cfn-lint 只在這個 action 安裝一次)", len(installCommands)))
	} else {
		// packageArguments 是這個安裝指令裡指向 cfn-lint 套件的參數個數
		packageArguments := 0
		// pinnedArguments 是其中寫成 cfn-lint==X.Y.Z 的個數
		pinnedArguments := 0
		for _, token := range installCommands[0] {
			if isCfnLintRequirement(token) {
				packageArguments++
			}
			if cfnLintPin.MatchString(token) {
				pinnedArguments++
			}
		}
		if packageArguments != 1 || pinnedArguments != 1 {
			problems = append(problems, fmt.Sprintf("安裝指令必須剛好鎖定一個 cfn-lint==X.Y.Z 版本，實際有 %d 個 cfn-lint 參數，其中 %d 個鎖定了版本", packageArguments, pinnedArguments))
		}
	}

	// pythonSteps 是 uses 以 actions/setup-python@ 開頭的步驟，順序和 action 裡寫的相同
	var pythonSteps []stepView
	for _, step := range steps {
		if strings.HasPrefix(step.Uses, cfnLintSetupPythonPrefix) {
			pythonSteps = append(pythonSteps, step)
		}
	}
	if len(pythonSteps) != 1 {
		problems = append(problems, fmt.Sprintf("必須剛好有一個 actions/setup-python 步驟，實際有 %d 個 (Python 版本也集中在這個 action)", len(pythonSteps)))
		return problems
	}
	// python 是唯一的 actions/setup-python 步驟
	python := pythonSteps[0]
	if python.With["python-version"] == "" {
		problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 的 actions/setup-python 必須以 python-version 指定 Python 版本", python.Index+1, redactDigits(python.Name)))
	}
	if len(installSteps) > 0 && python.Index >= installSteps[0].Index {
		problems = append(problems, fmt.Sprintf("必須先安裝 Python (第 %d 個步驟) 再以 pip 安裝 cfn-lint (第 %d 個步驟)", python.Index+1, installSteps[0].Index+1))
	}
	return problems
}

// cfnLintActionUseProblems 檢查一個執行 cfn-lint 的 job 的步驟，回傳所有不符之處 (全部符合時是空清單)：
// 必須有 checkout 步驟與執行 cfn-lint 的步驟，而且剛好有一個步驟 uses 是 setup-cfn-lint action (寫法逐字等於 setupCfnLintActionUses)，
// 順序是 checkout、action、cfn-lint：本地 action 的檔案要 checkout 之後才讀得到，cfn-lint 要先安裝才能執行。
// 訊息只列步驟的位置與名稱 (名稱先遮蔽 6 位以上的連續數字)，不印出指令的原始內容。
func cfnLintActionUseProblems(steps []stepView) []string {
	var problems []string
	checkout, hasCheckout := findStep(steps, func(step stepView) bool {
		return strings.HasPrefix(step.Uses, cfnLintCheckoutPrefix)
	})
	if !hasCheckout {
		problems = append(problems, "沒有 checkout 步驟：本地 action 的檔案要 checkout 之後才讀得到")
	}
	lint, hasLint := findStep(steps, func(step stepView) bool {
		return len(findCommands(step.Run, "cfn-lint")) > 0
	})
	if !hasLint {
		problems = append(problems, "沒有執行 cfn-lint 的步驟")
	}

	// actionSteps 是 uses 剛好是 setup-cfn-lint action 的步驟，順序和 job 裡寫的相同
	var actionSteps []stepView
	for _, step := range steps {
		if step.Uses == setupCfnLintActionUses {
			actionSteps = append(actionSteps, step)
		}
	}
	switch len(actionSteps) {
	case 0:
		problems = append(problems, fmt.Sprintf("必須有一個步驟使用 %s 安裝 cfn-lint (版號只寫在這個 action)，實際沒有", setupCfnLintActionUses))
	case 1:
		// action 是唯一使用 setup-cfn-lint action 的步驟
		action := actionSteps[0]
		if hasCheckout && checkout.Index >= action.Index {
			problems = append(problems, fmt.Sprintf("必須先 checkout (第 %d 個步驟，%s) 再使用 %s (第 %d 個步驟，%s)：本地 action 的檔案要 checkout 之後才讀得到", checkout.Index+1, redactDigits(checkout.Name), setupCfnLintActionUses, action.Index+1, redactDigits(action.Name)))
		}
		if hasLint && action.Index >= lint.Index {
			problems = append(problems, fmt.Sprintf("必須先使用 %s (第 %d 個步驟，%s) 再執行 cfn-lint (第 %d 個步驟，%s)", setupCfnLintActionUses, action.Index+1, redactDigits(action.Name), lint.Index+1, redactDigits(lint.Name)))
		}
	default:
		problems = append(problems, fmt.Sprintf("只能有一個步驟使用 %s，實際有 %d 個", setupCfnLintActionUses, len(actionSteps)))
	}
	return problems
}

// cfnLintInstallProblems 檢查一個 job 的步驟有沒有自己安裝 cfn-lint，回傳所有不符之處 (全部符合時是空清單)：
//   - 任何步驟的 run 裡，有指令安裝或取得 cfn-lint (見 acquiresCfnLint)，例如 pip install、pip3 install、python -m pip install、pipx install、uv tool install；
//     執行 cfn-lint 本身，以及 pip show cfn-lint、command -v cfn-lint 這類查詢不算；
//   - job 有執行 cfn-lint 時，不能再有 actions/setup-python 步驟：Python 由 setup-cfn-lint action 安裝。沒有執行 cfn-lint 的 job 不受限制。
//
// 訊息只列步驟的位置與名稱 (名稱先遮蔽 6 位以上的連續數字)，不印出指令的原始內容；同一個步驟只回報一次。
func cfnLintInstallProblems(steps []stepView) []string {
	var problems []string
	// runsCfnLint 表示這個 job 有沒有步驟執行 cfn-lint
	runsCfnLint := false
	for _, step := range steps {
		if len(findCommands(step.Run, "cfn-lint")) > 0 {
			runsCfnLint = true
		}
		for _, command := range shellCommands(step.Run) {
			if acquiresCfnLint(command) {
				problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 以指令安裝或取得 cfn-lint：cfn-lint 只能由 %s 安裝，版號才只寫在一處", step.Index+1, redactDigits(step.Name), setupCfnLintActionUses))
				break
			}
		}
	}
	if !runsCfnLint {
		return problems
	}
	for _, step := range steps {
		if strings.HasPrefix(step.Uses, cfnLintSetupPythonPrefix) {
			problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 在執行 cfn-lint 的 job 裡自己安裝 Python：Python 由 %s 安裝，各 workflow 不再各寫一份", step.Index+1, redactDigits(step.Name), setupCfnLintActionUses))
		}
	}
	return problems
}

// cfnLintJobsIn 回傳 workflow 裡執行 cfn-lint 指令的 job，順序和檔案裡寫的相同；
// 沒有 steps 的 job (例如呼叫 reusable workflow 的 job) 略過。
func cfnLintJobsIn(t *testing.T, workflow *contract.Workflow) []cfnLintJob {
	t.Helper()
	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("%s 取得 job 清單失敗：%v", workflow.Path, err)
	}
	// jobs 是執行 cfn-lint 的 job
	var jobs []cfnLintJob
	for _, name := range names {
		job := mustJob(t, workflow, name)
		if _, hasSteps := contract.Lookup(job, "steps"); !hasSteps {
			continue
		}
		steps := jobSteps(t, job, name)
		if _, runs := findStep(steps, func(step stepView) bool { return len(findCommands(step.Run, "cfn-lint")) > 0 }); runs {
			jobs = append(jobs, cfnLintJob{name: name, steps: steps})
		}
	}
	return jobs
}

// TestCompositeActionsDoNotInstallCfnLint 確認 .github/actions/ 底下除了 setup-cfn-lint 以外的 composite action 都沒有自己安裝 cfn-lint
// (規則和 workflow 相同，見 cfnLintInstallProblems)：workflow 不寫安裝指令，改寫在別的本地 action 裡，一樣會出現第二個版號。
// 掃描時沒有看到 setup-cfn-lint 本身，代表掃描範圍不對，也算失敗。
func TestCompositeActionsDoNotInstallCfnLint(t *testing.T) {
	directory, err := contract.RepoPath(localActionsDir)
	if err != nil {
		t.Fatalf("找不到 repo 根目錄：%v", err)
	}
	// files 是每個本地 action 的定義檔 (action.yml 或 action.yaml)
	var files []string
	for _, name := range []string{"action.yml", "action.yaml"} {
		matches, err := filepath.Glob(filepath.Join(directory, "*", name))
		if err != nil {
			t.Fatalf("搜尋 %s 的本地 action 失敗：%v", localActionsDir, err)
		}
		files = append(files, matches...)
	}
	setup, err := contract.RepoPath(setupCfnLintActionFile)
	if err != nil {
		t.Fatalf("找不到 repo 根目錄：%v", err)
	}
	if !slices.Contains(files, setup) {
		t.Errorf("掃描 %s 時沒有看到 %s，掃描範圍不對，這項檢查等於沒有做", localActionsDir, setupCfnLintActionFile)
	}
	for _, file := range files {
		if file == setup {
			continue
		}
		action, err := contract.LoadWorkflow(file)
		if err != nil {
			t.Fatalf("載入本地 action %s 失敗：%v", file, err)
		}
		runs, _ := contract.Lookup(action.Document, "runs")
		if using, _ := textAt(runs, "using"); using != cfnLintCompositeUsing {
			continue
		}
		name := filepath.Base(filepath.Dir(file))
		for _, problem := range cfnLintInstallProblems(jobSteps(t, runs, name)) {
			t.Errorf("本地 action %s：%s", name, problem)
		}
	}
}

// loadSetupCfnLintAction 載入 setup-cfn-lint action 的定義檔，回傳它的 runs.using 與 composite action 的步驟；
// action.yml 與 workflow 一樣是單一份 YAML mapping，借用 LoadWorkflow 載入 (同樣會擋下重複的鍵)。
// 檔案不存在時讓測試立刻失敗，並說明三個 CI 的 cfn-lint 版號與 Python 版本必須集中在這個 action。
func loadSetupCfnLintAction(t *testing.T) (using string, steps []stepView) {
	t.Helper()
	path, err := contract.RepoPath(setupCfnLintActionFile)
	if err != nil {
		t.Fatalf("找不到 repo 根目錄：%v", err)
	}
	action, err := contract.LoadWorkflow(path)
	if errors.Is(err, os.ErrNotExist) {
		t.Fatalf("本地 action %s 不存在：cfn-lint 的版號與 Python 版本必須集中寫在這個 action，三個 CI 的模板檢查 job 才能共用", setupCfnLintActionFile)
	}
	if err != nil {
		t.Fatalf("載入本地 action %s 失敗：%v", setupCfnLintActionFile, err)
	}
	runs, ok := contract.Lookup(action.Document, "runs")
	if !ok {
		t.Fatalf("本地 action %s 沒有 runs 設定", setupCfnLintActionFile)
	}
	using, _ = textAt(runs, "using")
	return using, jobSteps(t, runs, setupCfnLintActionFile)
}

// TestSetupCfnLintActionPinsOneVersion 確認 .github/actions/setup-cfn-lint/action.yml 是 cfn-lint 版號與 Python 版本唯一寫的地方：
// 它是 composite action；所有步驟合起來剛好有一個安裝套件的指令，參數剛好有一個 cfn-lint==X.Y.Z (鎖定版本)；
// 剛好有一個 actions/setup-python 步驟，以 python-version 指定版本，而且排在 pip install 之前 (規則見 cfnLintActionProblems)。
func TestSetupCfnLintActionPinsOneVersion(t *testing.T) {
	using, steps := loadSetupCfnLintAction(t)
	for _, problem := range cfnLintActionProblems(using, steps) {
		t.Errorf("本地 action %s：%s", setupCfnLintActionFile, problem)
	}
}

// TestTemplateLintJobsUseSetupCfnLintAction 確認 Backend CI、Infra CI 與 Platform CI 都剛好有一個 job 執行 cfn-lint (模板檢查 job)，
// 而且那個 job 在 checkout 之後、執行 cfn-lint 之前，剛好有一個步驟使用 ./.github/actions/setup-cfn-lint (規則見 cfnLintActionUseProblems)。
// 三份 CI 各自檢查，其中一份有問題時另外兩份照樣回報。
func TestTemplateLintJobsUseSetupCfnLintAction(t *testing.T) {
	for _, ci := range cfnLintCIs {
		jobs := cfnLintJobsIn(t, loadWorkflowFile(t, ci.file))
		if len(jobs) != 1 {
			t.Errorf("%s (%s) 必須剛好有一個 job 執行 cfn-lint，實際有 %d 個", ci.name, ci.file, len(jobs))
			continue
		}
		for _, problem := range cfnLintActionUseProblems(jobs[0].steps) {
			t.Errorf("%s (%s) 的 job %s：%s", ci.name, ci.file, redactDigits(jobs[0].name), problem)
		}
	}
}

// TestWorkflowsDoNotInstallCfnLintDirectly 確認 .github/workflows/ 底下每一份 workflow 的每個 job 都沒有自己安裝 cfn-lint：
// 沒有步驟以 pip install 之類的指令安裝或取得 cfn-lint，執行 cfn-lint 的 job 也沒有自己的 actions/setup-python 步驟 (規則見 cfnLintInstallProblems)。
// 三份 CI 的 workflow 檔都必須在掃描範圍內，掃描範圍不對的話，這項檢查等於沒有做。
func TestWorkflowsDoNotInstallCfnLintDirectly(t *testing.T) {
	directory, err := contract.RepoPath(WorkflowsDir)
	if err != nil {
		t.Fatalf("找不到 workflow 資料夾 %s：%v", WorkflowsDir, err)
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatalf("讀取資料夾 %s 失敗：%v", directory, err)
	}

	// scanned 是實際掃描過的 workflow 檔名
	var scanned []string
	for _, entry := range entries {
		extension := strings.ToLower(filepath.Ext(entry.Name()))
		if entry.IsDir() || (extension != ".yml" && extension != ".yaml") {
			continue
		}
		scanned = append(scanned, entry.Name())

		workflow := loadWorkflowFile(t, entry.Name())
		names, err := workflow.JobNames()
		if err != nil {
			t.Fatalf("%s 取得 job 清單失敗：%v", entry.Name(), err)
		}
		for _, name := range names {
			job := mustJob(t, workflow, name)
			if _, hasSteps := contract.Lookup(job, "steps"); !hasSteps {
				continue
			}
			for _, problem := range cfnLintInstallProblems(jobSteps(t, job, name)) {
				t.Errorf("%s 的 job %s：%s", entry.Name(), redactDigits(name), problem)
			}
		}
	}
	for _, ci := range cfnLintCIs {
		if !slices.Contains(scanned, ci.file) {
			t.Errorf("掃描 %s 時沒有看到 %s (%s)，掃描範圍不對，這項檢查等於沒有做", WorkflowsDir, ci.file, ci.name)
		}
	}
}

// cfnLintActionCase 是 TestCfnLintActionProblems 的一組 action 內容與預期結果。
type cfnLintActionCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// using 是 action 的 runs.using。
	using string
	// steps 是 composite action 的步驟。
	steps []stepView
	// wantProblem 是預期的問題裡必須含有的文字；空字串表示預期通過。
	wantProblem string
}

// TestCfnLintActionProblems 確認 setup-cfn-lint action 的規則：
// composite、剛好一個安裝套件的指令、參數剛好一個 cfn-lint==X.Y.Z、剛好一個有 python-version 的 actions/setup-python 且排在 pip install 之前才通過；
// runs.using 不是 composite、沒有或有多個安裝套件的指令 (含同一個步驟裡寫兩個)、沒有鎖定版本 (沒寫版本、>=、~=、v 開頭的版本、少一段)、
// 鎖定了兩個版本、沒有或有多個 actions/setup-python、沒有指定 python-version、setup-python 排在 pip install 之後都不通過。
// 失敗訊息不能印出步驟的原始指令，步驟名稱裡 6 位以上的連續數字也要遮蔽。
func TestCfnLintActionProblems(t *testing.T) {
	// python 是設定 Python 3.12 的步驟
	python := stepView{Name: "Set up Python", Uses: "actions/setup-python@v6", With: map[string]string{"python-version": "3.12"}}
	// install 是鎖定 cfn-lint 版本的 pip install 步驟
	install := stepView{Name: "Install cfn-lint", Run: `pip install "cfn-lint==1.61.0"`}

	cases := []cfnLintActionCase{
		{"先安裝 Python 再 pip install 鎖定版本的 cfn-lint", "composite", numberedSteps(python, install), ""},

		{"runs.using 不是 composite", "node20", numberedSteps(python, install), "runs.using 必須是 composite"},
		{"沒有 pip install", "composite", numberedSteps(python), "必須剛好有一個安裝套件的指令，實際有 0 個"},
		{"兩個步驟各有一個 pip install", "composite", numberedSteps(python, install, install), "必須剛好有一個安裝套件的指令，實際有 2 個"},
		{"同一個步驟寫了兩個 pip install", "composite", numberedSteps(python, stepView{Name: "Install", Run: "pip install \"cfn-lint==1.61.0\"\npip install yamllint"}), "必須剛好有一個安裝套件的指令，實際有 2 個"},
		{"再以 python -m pip install 升級一次", "composite", numberedSteps(python, install, stepView{Name: "Upgrade", Run: "python -m pip install --upgrade cfn-lint"}), "必須剛好有一個安裝套件的指令，實際有 2 個"},
		{"再以 uv tool install 裝一次", "composite", numberedSteps(python, install, stepView{Name: "Other", Run: "uv tool install cfn_lint"}), "必須剛好有一個安裝套件的指令，實際有 2 個"},
		{"沒有寫版本", "composite", numberedSteps(python, stepView{Name: "Install", Run: "pip install cfn-lint"}), "必須剛好鎖定一個 cfn-lint==X.Y.Z 版本，實際有 1 個 cfn-lint 參數，其中 0 個鎖定了版本"},
		{"用 >= 而不是 ==", "composite", numberedSteps(python, stepView{Name: "Install", Run: `pip install "cfn-lint>=1.61.0"`}), "必須剛好鎖定一個 cfn-lint==X.Y.Z 版本"},
		{"用 ~= 而不是 ==", "composite", numberedSteps(python, stepView{Name: "Install", Run: `pip install "cfn-lint~=1.61.0"`}), "必須剛好鎖定一個 cfn-lint==X.Y.Z 版本"},
		{"版本以 v 開頭", "composite", numberedSteps(python, stepView{Name: "Install", Run: `pip install "cfn-lint==v1.61.0"`}), "必須剛好鎖定一個 cfn-lint==X.Y.Z 版本"},
		{"版本少一段", "composite", numberedSteps(python, stepView{Name: "Install", Run: `pip install "cfn-lint==1.61"`}), "必須剛好鎖定一個 cfn-lint==X.Y.Z 版本"},
		{"pip install 沒有 cfn-lint", "composite", numberedSteps(python, stepView{Name: "Install", Run: "pip install yamllint"}), "必須剛好鎖定一個 cfn-lint==X.Y.Z 版本，實際有 0 個 cfn-lint 參數"},
		{"同一個 pip install 鎖定兩個版本", "composite", numberedSteps(python, stepView{Name: "Install", Run: `pip install "cfn-lint==1.61.0" "cfn-lint==1.60.0"`}), "必須剛好鎖定一個 cfn-lint==X.Y.Z 版本，實際有 2 個 cfn-lint 參數，其中 2 個鎖定了版本"},
		{"鎖定版本之外又多一個沒鎖定的 cfn-lint", "composite", numberedSteps(python, stepView{Name: "Install", Run: `pip install "cfn-lint==1.61.0" cfn-lint`}), "必須剛好鎖定一個 cfn-lint==X.Y.Z 版本，實際有 2 個 cfn-lint 參數，其中 1 個鎖定了版本"},
		{"沒有 actions/setup-python", "composite", numberedSteps(install), "必須剛好有一個 actions/setup-python 步驟，實際有 0 個"},
		{"兩個 actions/setup-python", "composite", numberedSteps(python, python, install), "必須剛好有一個 actions/setup-python 步驟，實際有 2 個"},
		{"actions/setup-python 沒有指定 python-version", "composite", numberedSteps(stepView{Name: "Set up Python", Uses: "actions/setup-python@v6"}, install), "第 1 個步驟 (Set up Python) 的 actions/setup-python 必須以 python-version 指定 Python 版本"},
		{"setup-python 排在 pip install 之後", "composite", numberedSteps(install, python), "必須先安裝 Python (第 2 個步驟) 再以 pip 安裝 cfn-lint (第 1 個步驟)"},
		{"名稱只是前綴相似的 actions/setup-python-extra 不算", "composite", numberedSteps(stepView{Name: "Set up Python", Uses: "actions/setup-python-extra@v1", With: map[string]string{"python-version": "3.12"}}, install), "必須剛好有一個 actions/setup-python 步驟，實際有 0 個"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, cfnLintActionProblems(c.using, c.steps), c.wantProblem)
	}

	// 訊息不能印出步驟的原始指令，也不能印出步驟名稱裡 6 位以上的連續數字 (帳號 ID)
	digits := strings.Repeat("7", 12)
	problems := cfnLintActionProblems("composite", numberedSteps(
		stepView{Name: "Set up Python " + digits, Uses: "actions/setup-python@v6"},
		stepView{Name: "Install " + digits, Run: "pip install cfn-lint secret-token-xyz"},
	))
	if len(problems) == 0 {
		t.Fatalf("沒有鎖定版本又沒有指定 python-version 時必須回報問題")
	}
	for _, problem := range problems {
		if strings.Contains(problem, "secret-token-xyz") || strings.Contains(problem, digits) {
			t.Errorf("問題訊息不能印出指令的原始內容或 6 位以上的連續數字，實際的問題是 %q", problem)
		}
	}
}

// TestCfnLintActionUseProblems 確認模板檢查 job 使用 setup-cfn-lint action 的規則：
// 順序是 checkout、使用 action、執行 cfn-lint，而且 action 剛好用一次才通過 (cfn-lint 步驟前後有其他步驟也可以)；
// 沒有使用 action (含使用別的本地 action、uses 多寫了版本)、使用兩次、排在 checkout 之前、排在 cfn-lint 之後、沒有 checkout、沒有執行 cfn-lint 的步驟都不通過。
// 失敗訊息裡步驟名稱的 6 位以上的連續數字要遮蔽。
func TestCfnLintActionUseProblems(t *testing.T) {
	// checkout 是 checkout 步驟
	checkout := stepView{Name: "Checkout code", Uses: "actions/checkout@v6"}
	// useAction 是使用 setup-cfn-lint action 的步驟
	useAction := stepView{Name: "Set up cfn-lint", Uses: setupCfnLintActionUses}
	// lint 是執行 cfn-lint 的步驟
	lint := stepView{Name: "Lint all templates", Run: "cfn-lint infra/*.yaml infra/platform/*.yaml"}

	cases := []stepProblemCase{
		{"checkout、使用 action、cfn-lint 依序", numberedSteps(checkout, useAction, lint), ""},
		{"前後還有其他步驟", numberedSteps(stepView{Name: "Prepare", Run: "echo ready"}, checkout, stepView{Name: "Other", Run: "echo other"}, useAction, lint, stepView{Name: "Report", Run: "echo done"}), ""},

		{"沒有使用 action", numberedSteps(checkout, lint), "必須有一個步驟使用 " + setupCfnLintActionUses + " 安裝 cfn-lint"},
		{"使用的是別的本地 action", numberedSteps(checkout, stepView{Name: "Create release", Uses: "./.github/actions/create-release"}, lint), "必須有一個步驟使用 " + setupCfnLintActionUses},
		{"uses 後面多寫了版本", numberedSteps(checkout, stepView{Name: "Set up cfn-lint", Uses: setupCfnLintActionUses + "@v1"}, lint), "必須有一個步驟使用 " + setupCfnLintActionUses},
		{"使用兩次", numberedSteps(checkout, useAction, useAction, lint), "只能有一個步驟使用 " + setupCfnLintActionUses + "，實際有 2 個"},
		{"排在 checkout 之前", numberedSteps(useAction, checkout, lint), "必須先 checkout (第 2 個步驟，Checkout code) 再使用 " + setupCfnLintActionUses + " (第 1 個步驟，Set up cfn-lint)"},
		{"排在 cfn-lint 之後", numberedSteps(checkout, lint, useAction), "必須先使用 " + setupCfnLintActionUses + " (第 3 個步驟，Set up cfn-lint) 再執行 cfn-lint (第 2 個步驟，Lint all templates)"},
		{"沒有 checkout", numberedSteps(useAction, lint), "沒有 checkout 步驟"},
		{"沒有執行 cfn-lint 的步驟", numberedSteps(checkout, useAction), "沒有執行 cfn-lint 的步驟"},
		{"名稱只是前綴相似的 checkout 不算", numberedSteps(stepView{Name: "Checkout code", Uses: "actions/checkout-extra@v1"}, useAction, lint), "沒有 checkout 步驟"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, cfnLintActionUseProblems(c.steps), c.wantProblem)
	}

	// 訊息裡步驟名稱的 6 位以上的連續數字 (帳號 ID) 必須遮蔽
	digits := strings.Repeat("7", 12)
	problems := cfnLintActionUseProblems(numberedSteps(
		stepView{Name: "Checkout " + digits, Uses: "actions/checkout@v6"},
		stepView{Name: "Lint " + digits, Run: "cfn-lint infra/*.yaml"},
		stepView{Name: "Set up " + digits, Uses: setupCfnLintActionUses},
	))
	if len(problems) == 0 {
		t.Fatalf("action 排在 cfn-lint 之後時必須回報問題")
	}
	for _, problem := range problems {
		if strings.Contains(problem, digits) {
			t.Errorf("問題訊息不能印出 6 位以上的連續數字，實際的問題是 %q", problem)
		}
	}
}

// TestCfnLintInstallProblems 確認 job 不能自己安裝 cfn-lint 的規則：
// 只執行 cfn-lint (含 npm run、docker run 這類只是執行的 run)、使用本地 action、pip install 其他套件，以及沒有執行 cfn-lint 的 job 裡有 actions/setup-python 都通過；
// pip install、pip3 install、python -m pip install、pipx install、uv tool install 安裝 cfn-lint (含沒鎖定版本、反斜線續行、接在 && 後面)，
// 以及執行 cfn-lint 的 job 裡有 actions/setup-python 都不通過。
// 失敗訊息不能印出步驟的原始指令，步驟名稱裡 6 位以上的連續數字也要遮蔽。
func TestCfnLintInstallProblems(t *testing.T) {
	// checkout 是 checkout 步驟
	checkout := stepView{Name: "Checkout code", Uses: "actions/checkout@v6"}
	// useAction 是使用 setup-cfn-lint action 的步驟
	useAction := stepView{Name: "Set up cfn-lint", Uses: setupCfnLintActionUses}
	// python 是設定 Python 3.12 的步驟
	python := stepView{Name: "Set up Python", Uses: "actions/setup-python@v6", With: map[string]string{"python-version": "3.12"}}
	// lint 是執行 cfn-lint 的步驟
	lint := stepView{Name: "Lint all templates", Run: "cfn-lint infra/*.yaml infra/platform/*.yaml"}
	// installStep 回傳一個名為 Install cfn-lint、執行 run 的步驟
	installStep := func(run string) stepView {
		return stepView{Name: "Install cfn-lint", Run: run}
	}

	const (
		// wantInstall 是「以指令安裝或取得 cfn-lint」的問題裡必須有的文字。
		wantInstall = "以指令安裝或取得 cfn-lint"
		// wantPython 是「執行 cfn-lint 的 job 自己安裝 Python」的問題裡必須有的文字。
		wantPython = "在執行 cfn-lint 的 job 裡自己安裝 Python"
	)
	cases := []stepProblemCase{
		{"使用本地 action 再執行 cfn-lint", numberedSteps(checkout, useAction, lint), ""},
		{"只執行 cfn-lint", numberedSteps(checkout, lint), ""},
		{"pip install 其他套件", numberedSteps(checkout, installStep("pip install yamllint"), useAction, lint), ""},
		{"模板檔名裡有 cfn-lint 字樣不算安裝", numberedSteps(checkout, stepView{Name: "Show", Run: "cat infra/cfn-lint.yaml"}, useAction, lint), ""},
		{"查詢 pip show 不算安裝", numberedSteps(checkout, useAction, stepView{Name: "Show", Run: "pip show cfn-lint"}, lint), ""},
		{"查詢 command -v 不算安裝", numberedSteps(checkout, useAction, stepView{Name: "Show", Run: "command -v cfn-lint && cfn-lint --version"}, lint), ""},
		{"pip uninstall 不算安裝", numberedSteps(checkout, useAction, stepView{Name: "Remove", Run: "pip uninstall -y cfn-lint"}), ""},
		{"名稱只是前綴相同的套件", numberedSteps(checkout, installStep("pip install cfn-lint-extra"), useAction, lint), ""},
		{"npm run 只是執行，不算安裝", numberedSteps(checkout, useAction, stepView{Name: "Lint", Run: "npm run cfn-lint"}), ""},
		{"docker run 只是執行，不算安裝", numberedSteps(checkout, useAction, stepView{Name: "Lint", Run: "docker run --rm tools cfn-lint infra/*.yaml"}), ""},
		{"沒有執行 cfn-lint 的 job 可以有 actions/setup-python", numberedSteps(checkout, python, stepView{Name: "Run script", Run: "python script.py"}), ""},

		{"pip install 鎖定版本", numberedSteps(checkout, installStep(`pip install "cfn-lint==1.61.0"`), lint), wantInstall},
		{"pip install 沒有鎖定版本", numberedSteps(checkout, installStep("pip install cfn-lint"), lint), wantInstall},
		{"pip3 install", numberedSteps(checkout, installStep("pip3 install cfn-lint==1.61.0"), lint), wantInstall},
		{"python -m pip install", numberedSteps(checkout, installStep(`python -m pip install "cfn-lint==1.61.0"`), lint), wantInstall},
		{"名稱寫成 cfn_lint", numberedSteps(checkout, installStep("pip install cfn_lint==1.61.0"), lint), wantInstall},
		{"名稱寫成 CFN-Lint", numberedSteps(checkout, installStep("python3 -m pip install --upgrade CFN-Lint"), lint), wantInstall},
		{"pip download", numberedSteps(checkout, installStep("pip download cfn-lint"), lint), wantInstall},
		{"uvx", numberedSteps(checkout, installStep("uvx cfn-lint infra/*.yaml")), wantInstall},
		{"uv run --with", numberedSteps(checkout, installStep("uv run --with cfn-lint==1.61.0 cfn-lint infra/*.yaml")), wantInstall},
		{"pipx run", numberedSteps(checkout, installStep("pipx run cfn-lint infra/*.yaml")), wantInstall},
		{"brew install", numberedSteps(checkout, installStep("brew install cfn-lint"), lint), wantInstall},
		{"pipx install", numberedSteps(checkout, installStep("pipx install cfn-lint"), lint), wantInstall},
		{"uv tool install", numberedSteps(checkout, installStep("uv tool install cfn-lint==1.61.0"), lint), wantInstall},
		{"cfn-lint 帶額外選項 (extras)", numberedSteps(checkout, installStep(`pip install "cfn-lint[graph]==1.61.0"`), lint), wantInstall},
		{"反斜線續行", numberedSteps(checkout, installStep("pip install \\\n  \"cfn-lint==1.61.0\""), lint), wantInstall},
		{"接在 && 後面", numberedSteps(checkout, installStep(`python -m venv .venv && .venv/bin/pip install "cfn-lint==1.61.0"`), lint), wantInstall},
		{"還沒有 cfn-lint 的 job 也一樣不能安裝", numberedSteps(checkout, installStep("pip install cfn-lint")), wantInstall},
		{"執行 cfn-lint 的 job 自己有 actions/setup-python", numberedSteps(checkout, python, useAction, lint), wantPython},
		{"第二個步驟才有問題，指出步驟的位置與名稱", numberedSteps(checkout, installStep("pip install cfn-lint"), lint), "第 2 個步驟 (Install cfn-lint)"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, cfnLintInstallProblems(c.steps), c.wantProblem)
	}

	// 同一個步驟有好幾個安裝指令時只回報一次
	problems := cfnLintInstallProblems(numberedSteps(checkout, installStep("pip install cfn-lint\npip3 install cfn-lint==1.61.0"), lint))
	if len(problems) != 1 {
		t.Errorf("同一個步驟有兩個安裝指令時只能回報一個問題，實際的問題是 %q", problems)
	}

	// 訊息不能印出步驟的原始指令，也不能印出步驟名稱裡 6 位以上的連續數字 (帳號 ID)
	digits := strings.Repeat("7", 12)
	problems = cfnLintInstallProblems(numberedSteps(
		checkout,
		stepView{Name: "Install " + digits, Run: "pip install cfn-lint secret-token-xyz"},
		stepView{Name: "Set up Python " + digits, Uses: "actions/setup-python@v6"},
		lint,
	))
	if len(problems) != 2 {
		t.Fatalf("自己安裝 cfn-lint 又自己安裝 Python 時必須回報兩個問題，實際的問題是 %q", problems)
	}
	for _, problem := range problems {
		if strings.Contains(problem, "secret-token-xyz") || strings.Contains(problem, digits) {
			t.Errorf("問題訊息不能印出指令的原始內容或 6 位以上的連續數字，實際的問題是 %q", problem)
		}
	}
}
