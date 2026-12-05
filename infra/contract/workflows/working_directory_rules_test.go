package workflows

import (
	"fmt"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// 這個檔案放「checkout 之前的 run 步驟必須自己指定工作目錄」這一類的 CI workflow 檢查規則：
// 三個自動修正 job (Backend CI 的 lint-autofix、Backend Go CI 與 Web CI 的 format-autofix) 都在 defaults.run.working-directory 指定了子資料夾 (例如 apps/web)，
// 但「檢查 GitHub App 設定」這個 run 步驟排在 checkout 之前，那時這個資料夾還不存在，
// 沒有自己指定工作目錄的話，步驟會因為找不到工作目錄而失敗。
// actionlint 不會抓這種錯，只有修正 job 真的被觸發時才會發現，所以用這條規則在測試階段就擋下來。
// 規則只確認步驟有自己指定工作目錄 (例如 working-directory: .)，不判斷指定的資料夾存不存在。
// Backend CI、Backend Go CI 與 Web CI 共用，規則有對應的表格測試。

// preCheckoutWorkingDirectoryProblems 檢查一個 job 的步驟，回傳所有不符之處 (全部符合時是空清單)：
// defaultWorkingDirectory 是這個 job 的 defaults.run.working-directory，沒設時傳空字串。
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

// requirePreCheckoutWorkingDirectory 確認 workflow 裡 jobName 這個 job，排在 checkout 之前的每個 run 步驟都自己指定了工作目錄 (見 preCheckoutWorkingDirectoryProblems)：
// job 的預設工作目錄取自 defaults.run.working-directory，沒設時不需要檢查。
func requirePreCheckoutWorkingDirectory(t *testing.T, workflow *contract.Workflow, jobName string) {
	t.Helper()
	job := mustJob(t, workflow, jobName)
	defaultWorkingDirectory, _ := textAt(job, "defaults", "run", "working-directory")
	steps := jobSteps(t, job, jobName)
	for _, problem := range preCheckoutWorkingDirectoryProblems(steps, defaultWorkingDirectory) {
		t.Errorf("job %s：%s", jobName, problem)
	}
}

// workingDirectoryCase 是 TestPreCheckoutWorkingDirectoryProblems 的一組步驟、job 預設的工作目錄與預期結果。
type workingDirectoryCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// steps 是 job 的步驟。
	steps []stepView
	// defaultWorkingDirectory 是 job 的 defaults.run.working-directory，沒設時是空字串。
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
	// 以下的步驟寫法和三份 CI workflow 的修正 job 相同：先檢查 GitHub App 設定 (run)，再 checkout，最後安裝並修正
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

	const wantNoDirectory = "排在 checkout 之前，會用 job 預設的工作目錄"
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
