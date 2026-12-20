package workflows

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// 這個檔案放「checkout 之前的 run 步驟必須自己指定工作目錄」這一類的 CI workflow 檢查規則：
// 四個自動修正 job (Backend CI 的 lint-autofix、Backend Go CI、Web CI 與 Infra CI 的 format-autofix) 都在 defaults.run.working-directory 指定了子資料夾 (例如 apps/web)，
// 但「檢查 GitHub App 設定」這個 run 步驟排在 checkout 之前，那時這個資料夾還不存在，
// 沒有自己指定工作目錄的話，步驟會因為找不到工作目錄而失敗。
// actionlint 不會抓這種錯，只有修正 job 真的被觸發時才會發現，所以用這條規則在測試階段就擋下來。
// 預設的工作目錄可以寫在 job 層級，也可以寫在 workflow 層級 (套用到所有 job 的 run 步驟)；job 層級有寫時以 job 層級為準，沒寫才用 workflow 層級的，
// 兩邊都要讀，只讀 job 層級的話，把預設工作目錄搬到 workflow 層級之後這條規則就會失效。
// 規則只確認步驟有自己指定工作目錄 (例如 working-directory: .)，不判斷指定的資料夾存不存在。
// Backend CI、Backend Go CI、Web CI 與 Infra CI 共用，規則有對應的表格測試。

// effectiveDefaultWorkingDirectory 決定 job 實際生效的預設工作目錄：
// jobDefault 是 job 層級的 defaults.run.working-directory，workflowDefault 是 workflow 層級的，沒設時都傳空字串。
// job 層級有設 (不是空字串) 就以 job 層級為準，即使 workflow 層級也有設 (job 層級設成 . 就是「這個 job 在 repo 根目錄執行」)；
// job 層級沒設才用 workflow 層級的；兩邊都沒設時回傳空字串，表示沒有預設的工作目錄。
func effectiveDefaultWorkingDirectory(workflowDefault, jobDefault string) string {
	if jobDefault != "" {
		return jobDefault
	}
	return workflowDefault
}

// preCheckoutWorkingDirectoryProblems 檢查一個 job 的步驟，回傳所有不符之處 (全部符合時是空清單)：
// defaultWorkingDirectory 是這個 job 實際生效的預設工作目錄 (job 層級優先、再看 workflow 層級，見 effectiveDefaultWorkingDirectory)，沒設時傳空字串。
// 沒設或是 . (repo 根目錄，一定存在) 時不需要檢查，回傳空清單；
// 有設時，排在第一個 actions/checkout 步驟之前 (沒有 checkout 步驟時就是所有步驟) 的每個 run 步驟都必須自己設 working-directory，
// 因為那時 checkout 還沒把程式碼拿下來，預設的資料夾還不存在。
// 只看 run 步驟：uses 步驟 (呼叫 action) 不受 defaults.run.working-directory 影響，不需要設。
// 判斷 checkout 步驟用 isCheckoutStep；步驟的先後以它在清單裡的位置判斷。
func preCheckoutWorkingDirectoryProblems(steps []stepView, defaultWorkingDirectory string) []string {
	if defaultWorkingDirectory == "" || defaultWorkingDirectory == "." {
		return nil
	}
	var problems []string
	for index, step := range steps {
		if isCheckoutStep(step) {
			break
		}
		if step.Run != "" && step.WorkingDirectory == "" {
			problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 是 run 步驟、排在 checkout 之前，會用 job 預設的工作目錄 %q，但那時這個資料夾還不存在、步驟會失敗；請在這個步驟加上 working-directory (例如 .)", index+1, redactDigits(step.Name), redactDigits(defaultWorkingDirectory)))
		}
	}
	return problems
}

// workflowPreCheckoutWorkingDirectoryProblems 讀出 workflow 裡 jobName 這個 job 實際生效的預設工作目錄與步驟，回傳所有不符之處 (見 preCheckoutWorkingDirectoryProblems)：
// 預設工作目錄取自 job 層級的 defaults.run.working-directory，job 層級沒設時改取 workflow 層級最上層的 defaults.run.working-directory (見 effectiveDefaultWorkingDirectory)，
// 兩邊都沒設時不需要檢查。找不到 job 或步驟的欄位型別不對時讓測試立刻失敗。
func workflowPreCheckoutWorkingDirectoryProblems(t *testing.T, workflow *contract.Workflow, jobName string) []string {
	t.Helper()
	job := mustJob(t, workflow, jobName)
	workflowDefault, _ := textAt(workflow.Document, "defaults", "run", "working-directory")
	jobDefault, _ := textAt(job, "defaults", "run", "working-directory")
	steps := jobSteps(t, job, jobName)
	return preCheckoutWorkingDirectoryProblems(steps, effectiveDefaultWorkingDirectory(workflowDefault, jobDefault))
}

// requirePreCheckoutWorkingDirectory 確認 workflow 裡 jobName 這個 job，排在 checkout 之前的每個 run 步驟都自己指定了工作目錄 (見 preCheckoutWorkingDirectoryProblems)：
// job 的預設工作目錄取自 job 層級或 workflow 層級的 defaults.run.working-directory (job 層級優先)，兩邊都沒設時不需要檢查。
func requirePreCheckoutWorkingDirectory(t *testing.T, workflow *contract.Workflow, jobName string) {
	t.Helper()
	for _, problem := range workflowPreCheckoutWorkingDirectoryProblems(t, workflow, jobName) {
		t.Errorf("job %s：%s", jobName, problem)
	}
}

// workingDirectoryCase 是 TestPreCheckoutWorkingDirectoryProblems 的一組步驟、job 預設的工作目錄與預期結果。
type workingDirectoryCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// steps 是 job 的步驟。
	steps []stepView
	// defaultWorkingDirectory 是 job 實際生效的預設工作目錄 (job 層級優先、再看 workflow 層級)，沒設時是空字串。
	defaultWorkingDirectory string
	// wantProblem 是預期的問題裡必須含有的文字；空字串表示預期通過。
	wantProblem string
	// wantCount 是預期回報的問題數量；預期通過時是 0。
	wantCount int
}

// TestPreCheckoutWorkingDirectoryProblems 確認「checkout 之前的 run 步驟必須自己指定工作目錄」的規則：
// job 沒有預設工作目錄、預設是 . 時一律通過；
// 有預設工作目錄時，checkout 之前的 run 步驟有自己設 working-directory (例如 .)、checkout 之前只有 uses 步驟、
// 沒做事的 job (沒有步驟)、checkout 之後的 run 步驟沒設 (那時資料夾已經存在)，以及不分大小寫寫成 Actions/Checkout 的 checkout 都通過；
// checkout 之前有 run 步驟沒設、完全沒有 checkout 步驟又有 run 步驟沒設都不通過，每個沒設的步驟各回報一個問題。
// 規則只確認有指定工作目錄，指定成別的資料夾也通過。
func TestPreCheckoutWorkingDirectoryProblems(t *testing.T) {
	// 以下的步驟寫法和四份 CI workflow 的修正 job 相同：先檢查 GitHub App 設定 (run)，再 checkout，最後安裝並修正
	checkout := stepView{Name: "Checkout code", Uses: "actions/checkout@v6"}
	setup := stepView{Name: "Create GitHub App token", Uses: "actions/create-github-app-token@v3"}
	check := stepView{Name: "Check GitHub App settings", Run: "echo ok"}
	install := stepView{Name: "Install dependencies", Run: "pnpm install --frozen-lockfile"}

	// withDirectory 回傳指定了 working-directory 的步驟複本，讓每個案例只寫出和正確寫法不同的地方
	withDirectory := func(step stepView, directory string) stepView {
		step.WorkingDirectory = directory
		return step
	}
	// withUses 回傳 uses 換成指定內容的步驟複本
	withUses := func(step stepView, uses string) stepView {
		step.Uses = uses
		return step
	}

	// wantNoDirectory 是 checkout 前的 run 步驟沒有指定工作目錄時，說明裡必須出現的文字。
	const wantNoDirectory = "排在 checkout 之前，會用 job 預設的工作目錄"
	// defaultDirectory 是案例裡 job 預設的工作目錄。
	const defaultDirectory = "apps/web"

	cases := []workingDirectoryCase{
		{"沒有預設工作目錄，run 步驟沒設也通過", []stepView{check, checkout, install}, "", "", 0},
		{"預設工作目錄是 .，run 步驟沒設也通過", []stepView{check, checkout, install}, ".", "", 0},
		{"checkout 前的 run 步驟有設 working-directory: .", []stepView{withDirectory(check, "."), checkout, install}, defaultDirectory, "", 0},
		{"checkout 前的 run 步驟設成別的資料夾 (只確認有指定)", []stepView{withDirectory(check, "scripts"), checkout, install}, defaultDirectory, "", 0},
		{"checkout 前只有 uses 步驟", []stepView{setup, checkout, install}, defaultDirectory, "", 0},
		{"checkout 之後的 run 步驟沒設", []stepView{checkout, install}, defaultDirectory, "", 0},
		{"checkout 前的 run 步驟有設，checkout 之後的沒設", []stepView{withDirectory(check, "."), setup, checkout, install}, defaultDirectory, "", 0},
		{"checkout 寫成不同大小寫仍是 checkout", []stepView{withDirectory(check, "."), withUses(checkout, "Actions/Checkout@v6"), install}, defaultDirectory, "", 0},
		{"沒有任何步驟", nil, defaultDirectory, "", 0},

		{"checkout 前的 run 步驟沒設", []stepView{check, checkout, install}, defaultDirectory, "第 1 個步驟 (Check GitHub App settings)", 1},
		{"uses 步驟之後、checkout 之前的 run 步驟沒設", []stepView{setup, install, checkout}, defaultDirectory, "第 2 個步驟 (Install dependencies)", 1},
		{"完全沒有 checkout，run 步驟沒設", []stepView{setup, check}, defaultDirectory, wantNoDirectory, 1},
		{"完全沒有 checkout，兩個 run 步驟都沒設", []stepView{check, setup, install}, defaultDirectory, wantNoDirectory, 2},
		{"checkout 前有兩個 run 步驟都沒設", []stepView{check, install, checkout}, defaultDirectory, wantNoDirectory, 2},
		{"checkout 前兩個 run 步驟只有第一個設了", []stepView{withDirectory(check, "."), install, checkout}, defaultDirectory, "第 2 個步驟 (Install dependencies)", 1},
		{"run 步驟沒有 name 也要回報", []stepView{{Run: "echo ok"}, checkout}, defaultDirectory, wantNoDirectory, 1},
	}
	for _, c := range cases {
		problems := preCheckoutWorkingDirectoryProblems(c.steps, c.defaultWorkingDirectory)
		expectProblem(t, c.name, problems, c.wantProblem)
		if len(problems) != c.wantCount {
			t.Errorf("案例「%s」：預期有 %d 個問題，實際有 %d 個：%q", c.name, c.wantCount, len(problems), problems)
		}
	}

	// 訊息要指出 job 預設的工作目錄，並說明為什麼這樣不行與怎麼改
	problems := preCheckoutWorkingDirectoryProblems([]stepView{check, checkout, install}, defaultDirectory)
	if len(problems) != 1 || !strings.Contains(problems[0], `"apps/web"`) || !strings.Contains(problems[0], "資料夾還不存在") || !strings.Contains(problems[0], "working-directory") {
		t.Errorf("checkout 前的 run 步驟沒設工作目錄時，必須剛好一個問題，指出 job 預設的工作目錄 (apps/web)、說明那時資料夾還不存在，並提醒加上 working-directory，實際的問題是 %q", problems)
	}

	// 失敗訊息不能印出 6 位以上的連續數字 (步驟名稱與預設工作目錄都來自 workflow，都會印出)
	digits := strings.Repeat("7", 12)
	for _, problem := range preCheckoutWorkingDirectoryProblems([]stepView{{Name: "步驟" + digits, Run: "echo ok"}}, "apps/"+digits) {
		if strings.Contains(problem, digits) {
			t.Errorf("失敗訊息不能印出 6 位以上的連續數字：%s", problem)
		}
	}
}

// effectiveDirectoryCase 是 TestEffectiveDefaultWorkingDirectory 的一組 workflow 層級與 job 層級的預設工作目錄與預期結果。
type effectiveDirectoryCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// workflowDefault 是 workflow 層級的 defaults.run.working-directory，沒設時是空字串。
	workflowDefault string
	// jobDefault 是 job 層級的 defaults.run.working-directory，沒設時是空字串。
	jobDefault string
	// want 是預期實際生效的預設工作目錄；兩邊都沒設時是空字串。
	want string
}

// TestEffectiveDefaultWorkingDirectory 確認「實際生效的預設工作目錄」的決定方式：
// 只有 job 層級有設，用 job 層級的；只有 workflow 層級有設，用 workflow 層級的 (預設工作目錄搬到 workflow 層級之後，規則仍然要檢查得到)；
// 兩邊都有設，以 job 層級為準 (含 job 層級設成 . 的情況，那表示這個 job 在 repo 根目錄執行，不需要檢查)；兩邊都沒設，沒有預設的工作目錄。
// 另外確認只在 workflow 層級設定預設工作目錄時，checkout 之前沒設工作目錄的 run 步驟仍然會被規則抓到。
func TestEffectiveDefaultWorkingDirectory(t *testing.T) {
	cases := []effectiveDirectoryCase{
		{"兩邊都沒設", "", "", ""},
		{"只有 job 層級有設", "", "apps/web", "apps/web"},
		{"只有 workflow 層級有設", "apps/web", "", "apps/web"},
		{"兩邊都有設，以 job 層級為準", "apps/backend", "apps/web", "apps/web"},
		{"兩邊都有設，job 層級設成 . 也以 job 層級為準", "apps/web", ".", "."},
		{"兩邊設成同一個資料夾", "apps/web", "apps/web", "apps/web"},
	}
	for _, c := range cases {
		if got := effectiveDefaultWorkingDirectory(c.workflowDefault, c.jobDefault); got != c.want {
			t.Errorf("案例「%s」：workflow 層級是 %q、job 層級是 %q 時預期 %q，實際是 %q", c.name, c.workflowDefault, c.jobDefault, c.want, got)
		}
	}

	// 只在 workflow 層級設定時，經過 effectiveDefaultWorkingDirectory 之後，checkout 之前沒設工作目錄的 run 步驟仍然要被抓到
	check := stepView{Name: "Check GitHub App settings", Run: "echo ok"}
	checkout := stepView{Name: "Checkout code", Uses: "actions/checkout@v6"}
	problems := preCheckoutWorkingDirectoryProblems([]stepView{check, checkout}, effectiveDefaultWorkingDirectory("apps/web", ""))
	if len(problems) != 1 || !strings.Contains(problems[0], `"apps/web"`) {
		t.Errorf("只在 workflow 層級設定預設工作目錄 (apps/web) 時，checkout 前沒設工作目錄的 run 步驟必須剛好回報一個問題，並指出 apps/web，實際的問題是 %q", problems)
	}
}

// workflowDefaultsCase 是 TestWorkflowPreCheckoutWorkingDirectoryProblems 的一組預設工作目錄寫法與預期結果。
type workflowDefaultsCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// workflowDirectory 是合成的 workflow 最上層 defaults.run.working-directory，空字串表示不寫 defaults。
	workflowDirectory string
	// jobDirectory 是合成的 job 底下 defaults.run.working-directory，空字串表示不寫 defaults。
	jobDirectory string
	// wantCount 是預期回報的問題數量；預期通過時是 0。
	wantCount int
}

// TestWorkflowPreCheckoutWorkingDirectoryProblems 確認規則真的從 workflow 檔案的兩個層級讀預設工作目錄：
// 載入合成的 workflow (一個 job，checkout 之前有一個沒設 working-directory 的 run 步驟)，
// 只在 job 層級或只在 workflow 層級設定了子資料夾時都要回報一個問題；
// 兩邊都沒設、或 job 層級設成 . (覆蓋 workflow 層級的設定) 時通過。
func TestWorkflowPreCheckoutWorkingDirectoryProblems(t *testing.T) {
	// defaultsBlock 回傳縮排為 indent 的 defaults.run.working-directory 區塊 (YAML 文字)；directory 是空字串時回傳空字串 (不寫 defaults)
	defaultsBlock := func(indent, directory string) string {
		if directory == "" {
			return ""
		}
		return indent + "defaults:\n" + indent + "  run:\n" + indent + "    working-directory: " + directory + "\n"
	}

	cases := []workflowDefaultsCase{
		{"兩邊都沒設", "", "", 0},
		{"只有 job 層級設了子資料夾", "", "apps/web", 1},
		{"只有 workflow 層級設了子資料夾", "apps/web", "", 1},
		{"兩邊都設了子資料夾，以 job 層級為準", "apps/backend", "apps/web", 1},
		{"workflow 層級設了子資料夾，job 層級設成 . 覆蓋它", "apps/web", ".", 0},
		{"只有 workflow 層級設成 .", ".", "", 0},
	}
	for _, c := range cases {
		content := "name: synthetic\n" +
			"on: push\n" +
			defaultsBlock("", c.workflowDirectory) +
			"jobs:\n" +
			"  fix:\n" +
			"    runs-on: ubuntu-latest\n" +
			defaultsBlock("    ", c.jobDirectory) +
			"    steps:\n" +
			"      - name: Check GitHub App settings\n" +
			"        run: echo ok\n" +
			"      - name: Checkout code\n" +
			"        uses: actions/checkout@v6\n"
		path := filepath.Join(t.TempDir(), "synthetic.yml")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("寫入合成的 workflow 失敗：%v", err)
		}
		workflow, err := contract.LoadWorkflow(path)
		if err != nil {
			t.Fatalf("案例「%s」載入合成的 workflow 失敗：%v", c.name, err)
		}
		problems := workflowPreCheckoutWorkingDirectoryProblems(t, workflow, "fix")
		if len(problems) != c.wantCount {
			t.Errorf("案例「%s」：預期有 %d 個問題，實際有 %d 個：%q", c.name, c.wantCount, len(problems), problems)
		}
	}
}
