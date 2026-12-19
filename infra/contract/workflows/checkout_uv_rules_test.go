package workflows

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// 這個檔案放「checkout 與 uv 安裝」這一類的 CI workflow 檢查規則：
// checkout 不能把推送用的 token 留在 .git/config (persist-credentials: false)，
// 自動修正相關的檢查用 checkout 要取 PR 分支最新的 commit，
// 會擋住部署的必要檢查 job 的 checkout 只能取觸發這次 CI 的 commit (不設 repository，ref 不寫或逐字是 ${{ github.sha }})，
// 還有 uv sync 一律帶 --locked，依鎖定檔安裝。
// 各條 CI 共用，每條規則都有對應的表格測試。

// headCommitRef 是檢查用的 checkout 必須設的 ref (多餘的空白與換行壓成一個空格之後比對)：
// PR 觸發時取 PR 分支最新的 commit，也就是自動修正 job 會修改的版本；push 與手動執行時沒有 PR，退回觸發的 commit。
const headCommitRef = "${{ github.event.pull_request.head.sha || github.sha }}"

// checkoutProblems 檢查步驟清單裡的 actions/checkout 步驟，回傳所有不符之處 (全部符合時是空清單)：
// 至少要有一個 checkout，而且每一個都必須設 persist-credentials: false，
// 避免 token 留在 .git/config 裡，被之後安裝與執行的工具讀到。
func checkoutProblems(steps []stepView) []string {
	var problems []string
	checkouts := 0
	for _, step := range steps {
		if !strings.HasPrefix(step.Uses, "actions/checkout@") {
			continue
		}
		checkouts++
		value, set := step.With["persist-credentials"]
		switch {
		case !set:
			problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 的 checkout 沒有設 persist-credentials: false，token 會留在 .git/config 裡，之後安裝與執行的工具都讀得到", step.Index+1, step.Name))
		case value != "false":
			problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 的 checkout 必須設 persist-credentials: false，實際是 %q", step.Index+1, step.Name, redactDigits(value)))
		}
	}
	if checkouts == 0 {
		problems = append(problems, "沒有 checkout 步驟，就讀不到要檢查的程式，掃描範圍不對的話，憑證檢查等於沒有做")
	}
	return problems
}

// requireCheckoutsDropCredentials 確認 workflow 裡 jobName 這個 job 至少有一個 checkout，而且每一個都不保存憑證 (見 checkoutProblems)。
func requireCheckoutsDropCredentials(t *testing.T, workflow *contract.Workflow, jobName string) {
	t.Helper()
	steps := jobSteps(t, mustJob(t, workflow, jobName), jobName)
	for _, problem := range checkoutProblems(steps) {
		t.Errorf("job %s：%s", jobName, problem)
	}
}

// headCheckoutProblems 檢查步驟清單裡的 actions/checkout 步驟，回傳所有不符之處 (全部符合時是空清單)：
// 至少要有一個 checkout；每一個的 with.ref 壓空白之後都必須等於 headCommitRef (PR 分支最新的 commit)；
// 而且不能設 repository。
func headCheckoutProblems(steps []stepView) []string {
	var problems []string
	checkouts := 0
	for _, step := range steps {
		if !strings.HasPrefix(step.Uses, "actions/checkout@") {
			continue
		}
		checkouts++
		ref, hasRef := step.With["ref"]
		switch normalized := strings.Join(strings.Fields(ref), " "); {
		case !hasRef:
			problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 的 checkout 沒有設 ref：PR 觸發時預設取到的是 PR 合併進 main 之後的暫時 commit，不是自動修正會修改的 PR 分支最新 commit，必須設 ref: %s", step.Index+1, step.Name, headCommitRef))
		case normalized != headCommitRef:
			problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 的 checkout 的 ref 必須是 %s：PR 觸發時取 PR 分支最新的 commit，push 與手動執行時退回觸發的 commit；不能用 github.head_ref，它會在本 repo 找同名分支，而 fork 的分支不在本 repo，實際是 %q", step.Index+1, step.Name, headCommitRef, redactDigits(normalized)))
		}
		if repository, set := step.With["repository"]; set {
			problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 的 checkout 不能設 repository，實際是 %q：fork 若是私人 repo，指向 fork 會讀不到；而且本 repo 保留每個 PR 的 head commit (refs/pull/<編號>/head)，fork 的 commit 只用 ref 就取得到", step.Index+1, step.Name, redactDigits(repository)))
		}
	}
	if checkouts == 0 {
		problems = append(problems, "沒有 checkout 步驟，就讀不到要檢查的程式，掃描範圍不對的話，檢查的 commit 是否正確等於沒有做")
	}
	return problems
}

// requireCheckoutsPullRequestHead 確認 workflow 裡 jobName 這個 job 至少有一個 checkout，而且每一個都取 PR 分支最新的 commit、不設 repository (見 headCheckoutProblems)。
func requireCheckoutsPullRequestHead(t *testing.T, workflow *contract.Workflow, jobName string) {
	t.Helper()
	steps := jobSteps(t, mustJob(t, workflow, jobName), jobName)
	for _, problem := range headCheckoutProblems(steps) {
		t.Errorf("job %s：%s", jobName, problem)
	}
}

// triggeringCommitRef 是必要檢查的 checkout 唯一可以明寫的 ref (逐字比對，不壓空白)：
// 它就是觸發這次 CI 的 commit；PR 觸發時是 PR 合併進目標分支之後的暫時 commit，push 與手動執行時是推送或選定的那個 commit。
// 不寫 ref 時 actions/checkout 的預設值也是同一個 commit，所以「不寫」與「寫這一行」等價。
const triggeringCommitRef = "${{ github.sha }}"

// requiredCheckoutProblems 檢查步驟清單裡的 actions/checkout 步驟，回傳所有不符之處 (全部符合時是空清單)：
// 至少要有一個 checkout；每一個都不能設 repository，ref 只能不寫，或逐字等於 triggeringCommitRef。
// 必要檢查 (會擋住部署的 CI job) 要測的是觸發這次 CI 的 commit：checkout 改取別的版本，CI 通過就不代表觸發的 commit 通過。
// 不接受 headCommitRef：它在 PR 上取的是 PR 分支自己的最新 commit，不是 CI 該測的合併結果；只接受兩種寫法，看守最簡單。
// 問題訊息只寫步驟位置與名稱 (名稱經過 redactDigits)，不印 ref 與 repository 的值。
func requiredCheckoutProblems(steps []stepView) []string {
	var problems []string
	checkouts := 0
	for _, step := range steps {
		if !strings.HasPrefix(step.Uses, "actions/checkout@") {
			continue
		}
		checkouts++
		if ref, set := step.With["ref"]; set && ref != triggeringCommitRef {
			problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 的 checkout 的 ref 只能不寫，或逐字是 %s：必要檢查要測觸發這次 CI 的 commit，設了別的 ref 就會改測別的版本，CI 通過不代表觸發的 commit 通過 (為避免把值印進記錄，這裡不列出實際的 ref)", step.Index+1, redactDigits(step.Name), triggeringCommitRef))
		}
		if _, set := step.With["repository"]; set {
			problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 的 checkout 不能設 repository：必要檢查要測本 repo 觸發這次 CI 的 commit，指向別的 repo 就會改測別處的程式，CI 通過不代表觸發的 commit 通過 (為避免把值印進記錄，這裡不列出實際的 repository)", step.Index+1, redactDigits(step.Name)))
		}
	}
	if checkouts == 0 {
		problems = append(problems, "沒有 checkout 步驟，就讀不到要檢查的程式，掃描範圍不對的話，檢查的 commit 是否正確等於沒有做")
	}
	return problems
}

// requireCheckoutsUseTriggeringCommit 確認 workflow 裡 jobName 這個 job 至少有一個 checkout，而且每一個都只取觸發這次 CI 的 commit：
// 不設 repository，ref 不寫或逐字是 triggeringCommitRef (見 requiredCheckoutProblems)。只套用在會擋住部署的必要檢查 job 上。
func requireCheckoutsUseTriggeringCommit(t *testing.T, workflow *contract.Workflow, jobName string) {
	t.Helper()
	steps := jobSteps(t, mustJob(t, workflow, jobName), jobName)
	for _, problem := range requiredCheckoutProblems(steps) {
		t.Errorf("job %s：%s", jobName, problem)
	}
}

// isUVProgram 判斷 token 是不是 uv 本身：含路徑的寫法 (/usr/local/bin/uv) 也算。
func isUVProgram(token string) bool {
	return programName(token) == "uv"
}

// uvSyncProblems 檢查步驟清單裡所有的 uv sync 指令，回傳指令總數，以及沒有帶 --locked 的問題清單 (全部符合時是空清單)。
// 指令裡任何位置出現 uv 後面緊接 sync 都會算 (例如 sudo uv sync)；uv run --no-sync 與 uv pip sync 不算 uv sync。
// 只逐詞比對本專案自己寫的指令：uv 與 sync 之間若夾了全域選項 (uv --quiet sync) 不會被認出來。
func uvSyncProblems(steps []stepView) (total int, problems []string) {
	for _, step := range steps {
		for _, command := range shellCommands(step.Run) {
			for index := 0; index+1 < len(command); index++ {
				if !isUVProgram(command[index]) || command[index+1] != "sync" {
					continue
				}
				total++
				if !slices.Contains(command[index:], "--locked") {
					problems = append(problems, fmt.Sprintf("步驟 %q 執行了 %s，沒有帶 --locked：uv.lock 過期時不會失敗，CI 會悄悄裝到和鎖定檔不同的版本", step.Name, redactCommand(command[index:])))
				}
				break
			}
		}
	}
	return total, problems
}

// requireUVSyncLocked 確認 workflow 裡 jobName 這個 job 至少有一個 uv sync 指令，而且每一個都帶 --locked (見 uvSyncProblems)。
func requireUVSyncLocked(t *testing.T, workflow *contract.Workflow, jobName string) {
	t.Helper()
	total, problems := uvSyncProblems(jobSteps(t, mustJob(t, workflow, jobName), jobName))
	if total == 0 {
		t.Errorf("job %s 沒有任何 uv sync 指令：它必須以 uv sync --locked 安裝鎖定的依賴，掃描範圍不對的話，鎖定檢查等於沒有做", jobName)
	}
	for _, problem := range problems {
		t.Errorf("job %s：%s", jobName, problem)
	}
}

// requireEveryUVSyncLocked 確認 workflow 裡每個 job 出現的每一個 uv sync 指令都帶 --locked；
// 和 requireUVSyncLocked 不同，不要求每個 job 都有 uv sync (沒有 steps 的 job，例如呼叫 reusable workflow 的 job 略過)。
func requireEveryUVSyncLocked(t *testing.T, workflow *contract.Workflow) {
	t.Helper()
	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("%s 取得 job 清單失敗：%v", workflow.Path, err)
	}
	for _, name := range names {
		job := mustJob(t, workflow, name)
		if _, hasSteps := contract.Lookup(job, "steps"); !hasSteps {
			continue
		}
		_, problems := uvSyncProblems(jobSteps(t, job, name))
		for _, problem := range problems {
			t.Errorf("job %s：%s", name, problem)
		}
	}
}

// checkoutCase 是 TestCheckoutProblems 的一組步驟與預期結果。
type checkoutCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// steps 是 job 的步驟。
	steps []stepView
	// wantProblem 是預期的問題裡必須含有的文字；空字串表示預期通過。
	wantProblem string
}

// TestCheckoutProblems 確認 checkout 的規則：至少一個 checkout，而且每一個都設 persist-credentials: false 才通過；
// 沒有設、設成 true、設成運算式、兩個 checkout 只有一個設好、完全沒有 checkout (含只有其他 action) 都不通過。
func TestCheckoutProblems(t *testing.T) {
	keep := map[string]string{"persist-credentials": "false"}
	cases := []checkoutCase{
		{"一個 checkout 不保存憑證", []stepView{{Name: "Checkout code", Uses: "actions/checkout@v6", With: keep}}, ""},
		{"兩個 checkout 都不保存憑證，還有別的步驟", []stepView{
			{Name: "Checkout code", Uses: "actions/checkout@v6", With: keep},
			{Name: "Set up uv", Uses: "astral-sh/setup-uv@v10.4.2"},
			{Name: "Checkout other", Uses: "actions/checkout@v6", With: keep},
		}, ""},
		{"checkout 沒有 with", []stepView{{Name: "Checkout code", Uses: "actions/checkout@v6"}}, "沒有設 persist-credentials: false"},
		{"with 沒有 persist-credentials", []stepView{{Name: "Checkout code", Uses: "actions/checkout@v6", With: map[string]string{"ref": "main"}}}, "沒有設 persist-credentials: false"},
		{"persist-credentials 設成 true", []stepView{{Name: "Checkout code", Uses: "actions/checkout@v6", With: map[string]string{"persist-credentials": "true"}}}, "實際是 \"true\""},
		{"persist-credentials 是運算式", []stepView{{Name: "Checkout code", Uses: "actions/checkout@v6", With: map[string]string{"persist-credentials": "${{ inputs.keep }}"}}}, "必須設 persist-credentials: false"},
		{"第二個 checkout 保存憑證", []stepView{
			{Name: "Checkout code", Uses: "actions/checkout@v6", With: keep},
			{Name: "Checkout other", Uses: "actions/checkout@v6"},
		}, "Checkout other"},
		{"沒有任何步驟", nil, "沒有 checkout 步驟"},
		{"只有其他 action", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv@v10.4.2", With: keep}}, "沒有 checkout 步驟"},
		{"run 裡提到 actions/checkout 不算", []stepView{{Name: "說明", Run: "echo actions/checkout@v6"}}, "沒有 checkout 步驟"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, checkoutProblems(c.steps), c.wantProblem)
	}
}

// TestHeadCheckoutProblems 確認檢查用的 checkout 的規則：至少一個 checkout，每一個的 ref 壓空白之後都必須等於 headCommitRef
// (PR 分支最新的 commit)，而且不能設 repository 才通過；
// 沒有任何 checkout (含只有其他 action、run 裡提到 actions/checkout)、ref 是 github.head_ref 或 github.head_ref || github.ref_name
// (fork 的分支不在本 repo)、只取 github.sha (PR 觸發時取不到 PR 分支)、沒有 ref、多設 repository、
// 兩個 checkout 只有一個設對都不通過。
func TestHeadCheckoutProblems(t *testing.T) {
	head := map[string]string{"ref": headCommitRef, "persist-credentials": "false"}
	cases := []checkoutCase{
		{"一個 checkout 取 PR 分支最新的 commit", []stepView{{Name: "Checkout code", Uses: "actions/checkout@v6", With: head}}, ""},
		{"ref 換行與多餘的空白", []stepView{{Name: "Checkout code", Uses: "actions/checkout@v6", With: map[string]string{"ref": "${{ github.event.pull_request.head.sha  ||\n  github.sha }}"}}}, ""},
		{"兩個 checkout 都設對，還有別的步驟", []stepView{
			{Name: "Checkout code", Uses: "actions/checkout@v6", With: head},
			{Name: "Set up uv", Uses: "astral-sh/setup-uv@v10.4.2"},
			{Name: "Checkout other", Uses: "actions/checkout@v6", With: head},
		}, ""},
		{"沒有任何步驟", nil, "沒有 checkout 步驟"},
		{"只有其他 action", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv@v10.4.2", With: head}}, "沒有 checkout 步驟"},
		{"run 裡提到 actions/checkout 不算", []stepView{{Name: "說明", Run: "echo actions/checkout@v6"}}, "沒有 checkout 步驟"},
		{"ref 是 github.head_ref", []stepView{{Name: "Checkout code", Uses: "actions/checkout@v6", With: map[string]string{"ref": "${{ github.head_ref }}"}}}, "不能用 github.head_ref"},
		{"ref 是 github.head_ref || github.ref_name", []stepView{{Name: "Checkout code", Uses: "actions/checkout@v6", With: map[string]string{"ref": "${{ github.head_ref || github.ref_name }}"}}}, "不能用 github.head_ref"},
		{"ref 只有 github.sha", []stepView{{Name: "Checkout code", Uses: "actions/checkout@v6", With: map[string]string{"ref": "${{ github.sha }}"}}}, "的 ref 必須是"},
		{"with 沒有 ref", []stepView{{Name: "Checkout code", Uses: "actions/checkout@v6", With: map[string]string{"persist-credentials": "false"}}}, "沒有設 ref"},
		{"checkout 沒有 with", []stepView{{Name: "Checkout code", Uses: "actions/checkout@v6"}}, "沒有設 ref"},
		{"多設了 repository", []stepView{{Name: "Checkout code", Uses: "actions/checkout@v6", With: map[string]string{"ref": headCommitRef, "repository": "${{ github.event.pull_request.head.repo.full_name }}"}}}, "不能設 repository"},
		{"第二個 checkout 的 ref 不對", []stepView{
			{Name: "Checkout code", Uses: "actions/checkout@v6", With: head},
			{Name: "Checkout other", Uses: "actions/checkout@v6", With: map[string]string{"ref": "${{ github.head_ref }}"}},
		}, "(Checkout other)"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, headCheckoutProblems(c.steps), c.wantProblem)
	}
}

// requiredCheckoutCase 是 TestRequiredCheckoutProblems 的一組步驟與預期結果。
type requiredCheckoutCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// steps 是 job 的步驟。
	steps []stepView
	// wantProblems 是預期回報的問題總數；0 表示預期通過。
	wantProblems int
	// wantText 是預期的問題裡必須含有的文字；空字串表示不檢查 (預期通過的案例也是空字串)。
	wantText string
	// forbiddenTexts 是任何一則問題都不能含有的文字：設定的 ref 與 repository 的值，確認訊息沒有把值印出來。
	forbiddenTexts []string
}

// TestRequiredCheckoutProblems 確認必要檢查的 checkout 的規則：至少一個 checkout，每一個都不能設 repository，
// ref 只能不寫或逐字是 ${{ github.sha }} (觸發這次 CI 的 commit)，其餘都不通過；問題訊息要指出步驟位置與名稱，而且不印 ref 與 repository 的值。
// 反例有：ref 是分支名稱 (main)、ref 是 github.head_ref、ref 是 headCommitRef (PR 分支最新的 commit，必要檢查不接受)、
// ref 只差空白或換行 (不壓空白，逐字比對)、設了 repository、兩項都不符 (回報兩個問題)、第二個 checkout 不符、完全沒有 checkout (含只有其他 action、run 裡提到 actions/checkout)；
// 正例有：with 沒有 ref、with 只有 persist-credentials、checkout 沒有 with、ref 逐字是 ${{ github.sha }}、兩個 checkout 都設對；
// 另外其他 action (非 checkout) 設了 ref 與 repository 不算。
func TestRequiredCheckoutProblems(t *testing.T) {
	// 以下幾個值是反例的 ref 與 repository，也是 forbiddenTexts 要確認「沒被印出來」的內容
	const (
		// distinctiveRef 是特別挑過的 ref：含 12 位連續數字，不會撞到訊息裡的說明文字，印出來就一定看得到。
		distinctiveRef = "refs/heads/release-123456789012"
		// pullRequestHeadRepository 是 PR 來源 repo 的運算式，常見於把 checkout 指向 fork 的寫法。
		pullRequestHeadRepository = "${{ github.event.pull_request.head.repo.full_name }}"
	)
	checkout := func(name string, with map[string]string) stepView {
		return stepView{Name: name, Uses: "actions/checkout@v6", With: with}
	}
	cases := []requiredCheckoutCase{
		// 正例
		{"with 沒有 ref", []stepView{checkout("Checkout code", map[string]string{"persist-credentials": "false"})}, 0, "", nil},
		{"checkout 沒有 with", []stepView{checkout("Checkout code", nil)}, 0, "", nil},
		{"ref 逐字是 github.sha", []stepView{checkout("Checkout code", map[string]string{"ref": triggeringCommitRef, "persist-credentials": "false"})}, 0, "", nil},
		{"兩個 checkout 都設對，還有別的步驟", []stepView{
			checkout("Checkout code", map[string]string{"ref": triggeringCommitRef}),
			{Name: "Set up uv", Uses: "astral-sh/setup-uv@v10.4.2"},
			checkout("Checkout other", map[string]string{"persist-credentials": "false"}),
		}, 0, "", nil},
		{"其他 action 設了 ref 與 repository 不算", []stepView{
			checkout("Checkout code", map[string]string{"persist-credentials": "false"}),
			{Name: "Other action", Uses: "example/other@v1", With: map[string]string{"ref": distinctiveRef, "repository": pullRequestHeadRepository}},
		}, 0, "", nil},

		// 反例：ref 與 repository
		{"ref 是分支名稱 main", []stepView{checkout("Checkout code", map[string]string{"ref": "main"})}, 1, "第 1 個步驟 (Checkout code) 的 checkout 的 ref 只能不寫", []string{"main"}},
		{"ref 是 github.head_ref", []stepView{checkout("Checkout code", map[string]string{"ref": "${{ github.head_ref }}"})}, 1, "第 1 個步驟 (Checkout code) 的 checkout 的 ref 只能不寫", []string{"head_ref"}},
		{"ref 是 headCommitRef (PR 分支最新的 commit，必要檢查不接受)", []stepView{checkout("Checkout code", map[string]string{"ref": headCommitRef})}, 1, "第 1 個步驟 (Checkout code) 的 checkout 的 ref 只能不寫", []string{"pull_request", "head.sha"}},
		{"ref 只差空白 (不壓空白，逐字比對)", []stepView{checkout("Checkout code", map[string]string{"ref": "${{  github.sha }}"})}, 1, "的 ref 只能不寫", []string{"${{  github.sha }}"}},
		{"ref 尾端多一個換行", []stepView{checkout("Checkout code", map[string]string{"ref": triggeringCommitRef + "\n"})}, 1, "的 ref 只能不寫", nil},
		{"ref 是空字串", []stepView{checkout("Checkout code", map[string]string{"ref": ""})}, 1, "的 ref 只能不寫", nil},
		{"ref 含連續數字，值不能被印出來", []stepView{checkout("Checkout code", map[string]string{"ref": distinctiveRef})}, 1, "的 ref 只能不寫", []string{distinctiveRef, "123456789012", "release-"}},
		{"設了 repository", []stepView{checkout("Checkout code", map[string]string{"repository": pullRequestHeadRepository})}, 1, "第 1 個步驟 (Checkout code) 的 checkout 不能設 repository", []string{"pull_request", "full_name"}},
		{"repository 是空字串", []stepView{checkout("Checkout code", map[string]string{"repository": ""})}, 1, "不能設 repository", nil},
		{"ref 與 repository 都不符，各回報一個問題", []stepView{checkout("Checkout code", map[string]string{"ref": distinctiveRef, "repository": pullRequestHeadRepository})}, 2, "不能設 repository", []string{distinctiveRef, "123456789012", "pull_request"}},
		{"第二個 checkout 不符", []stepView{
			checkout("Checkout code", map[string]string{"ref": triggeringCommitRef}),
			{Index: 1, Name: "Checkout other", Uses: "actions/checkout@v6", With: map[string]string{"ref": "${{ github.head_ref }}"}},
		}, 1, "第 2 個步驟 (Checkout other)", []string{"head_ref"}},

		// 反例：沒有 checkout
		{"沒有任何步驟", nil, 1, "沒有 checkout 步驟", nil},
		{"只有其他 action", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv@v10.4.2", With: map[string]string{"ref": triggeringCommitRef}}}, 1, "沒有 checkout 步驟", nil},
		{"run 裡提到 actions/checkout 不算", []stepView{{Name: "說明", Run: "echo actions/checkout@v6"}}, 1, "沒有 checkout 步驟", nil},
	}
	for _, c := range cases {
		problems := requiredCheckoutProblems(c.steps)
		if len(problems) != c.wantProblems {
			t.Errorf("案例「%s」：預期 %d 個問題，實際是 %d 個 (%q)", c.name, c.wantProblems, len(problems), problems)
		}
		if c.wantText != "" {
			expectProblem(t, c.name, problems, c.wantText)
		}
		for _, problem := range problems {
			for _, forbidden := range c.forbiddenTexts {
				if strings.Contains(problem, forbidden) {
					t.Errorf("案例「%s」：問題訊息不能印出 ref 或 repository 的值，但含有 %q：%q", c.name, forbidden, problem)
				}
			}
		}
	}

	// 步驟名稱含 6 位以上的連續數字時要遮蔽，而且步驟位置仍然是看得到的
	problems := requiredCheckoutProblems([]stepView{{Index: 3, Name: "Checkout 123456789012", Uses: "actions/checkout@v6", With: map[string]string{"ref": "main"}}})
	if len(problems) != 1 || !strings.Contains(problems[0], "第 4 個步驟 (Checkout <連續數字>)") || strings.Contains(problems[0], "123456789012") {
		t.Errorf("步驟名稱裡的連續數字必須被遮蔽，並且指出是第 4 個步驟：實際的問題是 %q", problems)
	}
}

// uvSyncCase 是 TestUVSyncProblems 的一段 shell 內容與預期結果。
type uvSyncCase struct {
	// run 是步驟的 shell 內容。
	run string
	// wantTotal 是預期看到的 uv sync 指令總數。
	wantTotal int
	// wantProblems 是預期沒有帶 --locked 的指令數量。
	wantProblems int
}

// TestUVSyncProblems 確認 uv sync 的規則：每一個 uv sync 都要帶 --locked (位置不拘)；
// 沒有帶、只帶 --frozen 或 --no-locked 不算；前面加 sudo、帶路徑、接在 && 後面的 uv sync 也會被檢查；
// uv run --no-sync、uv pip sync、引號內的文字與註解行都不算 uv sync。
func TestUVSyncProblems(t *testing.T) {
	cases := []uvSyncCase{
		{"uv sync --locked --only-dev", 1, 0},
		{"uv sync --locked", 1, 0},
		{"uv sync --only-dev --locked", 1, 0},
		{"cd apps/backend && uv sync --locked", 1, 0},
		{"uv sync", 1, 1},
		{"uv sync --only-dev", 1, 1},
		{"uv sync --frozen", 1, 1},
		{"uv sync --no-locked", 1, 1},
		{"uv sync --locked\nuv sync", 2, 1},
		{"uv sync --locked\nuv sync --locked --only-dev", 2, 0},
		{"sudo /usr/local/bin/uv sync", 1, 1},
		{"if ! uv sync; then exit 1; fi", 1, 1},
		{"uv run --no-sync ruff check .", 0, 0},
		{"uv pip sync requirements.txt", 0, 0},
		{"echo \"uv sync\"", 0, 0},
		{"# uv sync", 0, 0},
		{"", 0, 0},
	}
	for _, c := range cases {
		total, problems := uvSyncProblems([]stepView{{Name: "Install", Run: c.run}})
		if total != c.wantTotal || len(problems) != c.wantProblems {
			t.Errorf("run %q：預期 %d 個 uv sync、%d 個沒帶 --locked，實際是 %d 個、%d 個 (%q)", c.run, c.wantTotal, c.wantProblems, total, len(problems), problems)
		}
	}

	// 跨步驟的總數：每個步驟的 uv sync 都要算進去，問題訊息要指出是哪個步驟
	total, problems := uvSyncProblems([]stepView{
		{Name: "Install Ruff", Run: "uv sync --locked --only-dev"},
		{Name: "Install dependencies", Run: "uv sync"},
	})
	if total != 2 || len(problems) != 1 || !strings.Contains(problems[0], "Install dependencies") {
		t.Errorf("跨步驟的檢查必須看到 2 個 uv sync，並指出沒帶 --locked 的步驟 (Install dependencies)：看到 %d 個，問題是 %q", total, problems)
	}
}
