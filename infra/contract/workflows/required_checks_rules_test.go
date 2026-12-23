package workflows

import (
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// 這個檔案是「必要檢查 job」的唯一清單：哪些 CI job 的結果會決定部署或合併，只寫在這裡。
// 所有必要檢查共用的看守 (checkout 只取觸發這次 CI 的 commit、checkout 不保存憑證、job 無條件執行) 都從這份清單套用，
// 各 CI 自己的測試檔不再各自呼叫一次。
// 五份 CI 的每一個 job 都必須列在必要檢查或例外其中一張表 (見 TestEveryCIJobIsClassified)，所以新增 job 時不會漏掉看守。

// ciJob 指出一份 CI workflow 裡的一個 job。
type ciJob struct {
	// file 是 workflow 的檔名，例如 backend-ci.yml。
	file string
	// job 是 job 在 jobs 底下的名稱。
	job string
}

// exemptCIJob 是不套用必要檢查看守的 job，連同不套用的理由。
type exemptCIJob struct {
	// ciJob 是這個 job 的位置。
	ciJob
	// reason 是不套用的理由，不能是空字串；TestEveryCIJobIsClassified 會檢查。
	reason string
}

// classifiedCIFiles 是必須逐一分類 job 的 CI workflow：四條發版線的 CI，加上檢查模板、workflow 與看守測試本身的 Infra CI。
var classifiedCIFiles = []string{backendCIFile, backendGoCIFile, platformCIFile, webCIFile, infraCIFile}

// requiredCheckJobs 是必要檢查 job 的唯一清單：這些 job 的結果決定 CD 會不會部署 (Infra CI 沒有 CD，但規則相同)。
var requiredCheckJobs = []ciJob{
	{backendCIFile, backendCITestJob},
	{backendCIFile, backendCITemplatesJob},
	{backendCIFile, backendCIImageJob},
	{backendGoCIFile, backendGoCITestJob},
	{backendGoCIFile, backendGoCIAIParserContractJob},
	{backendGoCIFile, backendGoCIImageJob},
	{platformCIFile, platformCITemplateLintJob},
	{platformCIFile, platformCIContractTestsJob},
	{infraCIFile, "cfn-lint"},
	{infraCIFile, "actionlint"},
	{infraCIFile, "contract-tests"},
}

// exemptCIJobs 是不套用必要檢查看守的 job，各附理由：格式檢查要看 PR 分支自己的 commit，修正 job 要取分支本身並保留推送用的憑證。
var exemptCIJobs = []exemptCIJob{
	{ciJob{webCIFile, webCIBuildAndTestJob}, "checkout 仍指定 PR 分支的 ref，還不是觸發這次 CI 的 commit (issue #196)；改掉之後要移到 requiredCheckJobs"},
	{ciJob{backendCIFile, backendCILintJob}, "檢查的是 lint-autofix 會修改的版本 (PR 分支最新的 commit)，checkout 由 requireCheckoutsPullRequestHead 看守"},
	{ciJob{backendGoCIFile, backendGoCIFormatJob}, "檢查的是 format-autofix 會修改的版本 (PR 分支最新的 commit)，checkout 由 requireCheckoutsPullRequestHead 看守"},
	{ciJob{infraCIFile, infraCIFormatJob}, "檢查的是 format-autofix 會修改的版本 (PR 分支最新的 commit)，checkout 由 requireCheckoutsPullRequestHead 看守"},
	{ciJob{backendCIFile, backendCILintAutofixJob}, "把修正推回 PR 分支：checkout 取分支本身並保留 App token，由 requireCheckoutUsesAppToken 看守"},
	{ciJob{backendGoCIFile, backendGoCIFormatAutofixJob}, "把修正推回 PR 分支：checkout 取分支本身並保留 App token，由 requireCheckoutUsesAppToken 看守"},
	{ciJob{infraCIFile, infraCIFormatAutofixJob}, "把修正推回 PR 分支：checkout 取分支本身並保留 App token，由 requireCheckoutUsesAppToken 看守"},
	{ciJob{webCIFile, webCIFormatAutofixJob}, "把修正推回 PR 分支：checkout 取分支本身並保留 App token，由 requireCheckoutUsesAppToken 看守"},
}

// unclassifiedJobProblems 比對實際存在的 job (actual) 與兩張分類表，回傳所有不符之處 (全部符合時是空清單)：
// 每個實際的 job 都必須剛好出現在一張表的一列；表裡列出的 job 都必須實際存在；例外的 job 都要寫理由。
func unclassifiedJobProblems(actual, required []ciJob, exempt []exemptCIJob) []string {
	// listed 是每個 job 在兩張表合起來出現的次數
	listed := map[ciJob]int{}
	var problems []string
	for _, job := range required {
		listed[job]++
	}
	for _, job := range exempt {
		listed[job.ciJob]++
		if job.reason == "" {
			problems = append(problems, job.file+" 的 job "+job.job+" 列為例外但沒有寫理由")
		}
	}
	// exists 是實際存在的 job
	exists := map[ciJob]bool{}
	for _, job := range actual {
		exists[job] = true
		switch listed[job] {
		case 0:
			problems = append(problems, job.file+" 的 job "+job.job+" 沒有分類：會決定部署或合併的 job 加進 requiredCheckJobs，其他的加進 exemptCIJobs 並寫理由")
		case 1:
		default:
			problems = append(problems, job.file+" 的 job "+job.job+" 重複分類：只能出現在其中一張表的一列")
		}
	}
	for job := range listed {
		if !exists[job] {
			problems = append(problems, job.file+" 沒有 job "+job.job+"：job 改名或移除時，分類表要一起改")
		}
	}
	return problems
}

// TestEveryCIJobIsClassified 確認五份 CI 的每一個 job 都剛好列在 requiredCheckJobs 或 exemptCIJobs 的其中一列，
// 所以新增 job 時一定要先決定它是不是必要檢查，不會漏掉看守。
func TestEveryCIJobIsClassified(t *testing.T) {
	// actual 是五份 CI 實際宣告的 job
	var actual []ciJob
	for _, file := range classifiedCIFiles {
		names, err := loadWorkflowFile(t, file).JobNames()
		if err != nil {
			t.Fatalf("%s 取得 job 清單失敗：%v", file, err)
		}
		for _, name := range names {
			actual = append(actual, ciJob{file, name})
		}
	}
	for _, problem := range unclassifiedJobProblems(actual, requiredCheckJobs, exemptCIJobs) {
		t.Error(problem)
	}
}

// TestRequiredCheckJobs 對 requiredCheckJobs 的每一個 job 套用必要檢查共用的看守：
// checkout 只取觸發這次 CI 的 commit (見 requiredCheckoutProblems)、checkout 不保存憑證 (見 checkoutProblems)，
// job 沒有 if、needs 與 continue-on-error (見 unconditionalCheckProblems；各步驟的部分由各 CI 自己的測試檢查)。
func TestRequiredCheckJobs(t *testing.T) {
	// loaded 是已經載入的 workflow，同一份檔案只載入一次
	loaded := map[string]*contract.Workflow{}
	for _, check := range requiredCheckJobs {
		workflow, ok := loaded[check.file]
		if !ok {
			workflow = loadWorkflowFile(t, check.file)
			loaded[check.file] = workflow
		}
		t.Run(check.file+"/"+check.job, func(t *testing.T) {
			requireCheckoutsUseTriggeringCommit(t, workflow, check.job)
			requireCheckoutsDropCredentials(t, workflow, check.job)
			requireUnconditionalChecks(t, workflow, check.job, mustJob(t, workflow, check.job))
		})
	}
}

// unclassifiedJobCase 是 TestUnclassifiedJobProblems 的一組實際 job、兩張分類表與預期結果。
type unclassifiedJobCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// actual 是實際存在的 job。
	actual []ciJob
	// required 是必要檢查的清單。
	required []ciJob
	// exempt 是例外的清單。
	exempt []exemptCIJob
	// wantProblem 是預期的問題裡必須含有的文字；空字串表示預期通過。
	wantProblem string
}

// TestUnclassifiedJobProblems 確認分類表的規則：每個 job 剛好分類一次才通過；
// 沒有分類、兩張表都有、同一張表重複、表裡的 job 不存在、例外沒有寫理由都不通過。
func TestUnclassifiedJobProblems(t *testing.T) {
	build, fix := ciJob{"a-ci.yml", "build"}, ciJob{"a-ci.yml", "fix"}
	exemptFix := exemptCIJob{fix, "推回修正"}
	cases := []unclassifiedJobCase{
		{"每個 job 剛好分類一次", []ciJob{build, fix}, []ciJob{build}, []exemptCIJob{exemptFix}, ""},
		{"新增的 job 沒有分類", []ciJob{build, fix, {"a-ci.yml", "extra"}}, []ciJob{build}, []exemptCIJob{exemptFix}, "job extra 沒有分類"},
		{"同名 job 在別的檔案不算", []ciJob{build, {"b-ci.yml", "build"}}, []ciJob{build}, nil, "b-ci.yml 的 job build 沒有分類"},
		{"兩張表都有", []ciJob{build, fix}, []ciJob{build, fix}, []exemptCIJob{exemptFix}, "job fix 重複分類"},
		{"同一張表重複", []ciJob{build}, []ciJob{build, build}, nil, "job build 重複分類"},
		{"表裡的 job 已經不存在", []ciJob{build}, []ciJob{build}, []exemptCIJob{exemptFix}, "沒有 job fix"},
		{"例外沒有寫理由", []ciJob{build, fix}, []ciJob{build}, []exemptCIJob{{fix, ""}}, "沒有寫理由"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, unclassifiedJobProblems(c.actual, c.required, c.exempt), c.wantProblem)
	}
}
