package workflows

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
	"gopkg.in/yaml.v3"
)

// 這個檔案放「誰能寫入、什麼情況下才執行」這一類的 CI workflow 檢查規則：
// 只有一個 job 可以寫入 (而且只在同一個 repo 的 pull_request 執行)，
// 以及 concurrency 的設定 (新的推送取消同一個 PR 舊的 run，兩個自動修正 job 排同一個佇列)。
// Backend CI 與 Backend Go CI 共用，每條規則都有對應的表格測試。

// pullRequestClause 是「只在 pull_request 觸發時執行」的 if 條件；
// 可寫入的 job 的 if 以 && 切開後，必須有這一段。
const pullRequestClause = "github.event_name == 'pull_request'"

// sameRepositoryClause 是「PR 的分支來自本 repo (不是 fork)」的 if 條件；
// fork 的 PR 拿到的是唯讀 token，修正 commit 推不回 fork，所以可寫入的 job 的 if 以 && 切開後，除了 pullRequestClause 也必須有這一段。
const sameRepositoryClause = "github.event.pull_request.head.repo.full_name == github.repository"

// pullRequestConcurrencyGroup 是 Backend CI 與 Backend Go CI 的 concurrency.group 必須有的內容 (多餘的空白與換行壓成一個空格之後比對)：
// pull_request 以 PR 編號放進共用的 group，新的推送才能取消同一個 PR 還在執行的舊 run；
// push 與手動執行以 run_id 各自放進獨立的 group，不會被取消或取代 (CD 只接在成功的 CI 之後，main 上的 run 被取消會讓那個 commit 不部署)。
const pullRequestConcurrencyGroup = "${{ github.event_name == 'pull_request' && format('{0}-pr-{1}', github.workflow, github.event.pull_request.number) || format('{0}-run-{1}', github.workflow, github.run_id) }}"

// autofixQueueGroup 是兩個自動修正 job (Backend CI 的 lint-autofix、Backend Go CI 的 format-autofix) 的 concurrency.group 必須有的內容 (多餘的空白與換行壓成一個空格之後比對)：
// 兩個 job 分屬兩個 workflow、卻推到同一個 PR 分支；concurrency 的 group 在整個 repo 內共用 (不分 workflow)，
// 所以兩邊必須用完全相同的名稱 (以 PR 編號區分不同的 PR)，才會排隊：後執行的那個等前一個結束才 checkout，已包含前一個的修正，推送才不會被拒絕。
// 名稱裡不能放 github.workflow，否則兩個 workflow 的名稱不同，就不會排隊。
const autofixQueueGroup = "autofix-pr-${{ github.event.pull_request.number }}"

// writeGrants 回傳 permissions 裡值是 write 的權限名稱，依名稱排序；沒有時回傳 nil。
func writeGrants(grants map[string]string) []string {
	var names []string
	for _, name := range slices.Sorted(maps.Keys(grants)) {
		if grants[name] == "write" {
			names = append(names, name)
		}
	}
	return names
}

// pullRequestOnlyConditionProblems 檢查可寫入的 job 的 if 條件原文，回傳所有不符之處 (全部符合時是空清單)：
// 必須有 if；以 && 切開後必須有 pullRequestClause 這一段；不能含 || (條件不成立時仍可能執行)；
// 也不能使用 statusFunctions 的 always()、failure()、cancelled() (它們會讓條件被繞過)。
func pullRequestOnlyConditionProblems(expression string) []string {
	if strings.TrimSpace(expression) == "" {
		return []string{"沒有 if 條件，push 到 main 與手動執行時也會執行這個可寫入的 job；它只能在 pull_request 觸發時執行"}
	}
	var problems []string
	if strings.Contains(expression, "||") {
		problems = append(problems, fmt.Sprintf("if 含有 ||，條件不成立時這個可寫入的 job 仍可能執行：%s", redactDigits(expression)))
	}
	if clauses := conditionClauses(expression); !slices.Contains(clauses, pullRequestClause) {
		problems = append(problems, fmt.Sprintf("if 缺少條件 %q (只有 pull_request 觸發時才能執行可寫入的 job)，實際的條件是 %q", pullRequestClause, redactAll(clauses)))
	}
	for _, function := range statusFunctions {
		if strings.Contains(expression, function) {
			problems = append(problems, fmt.Sprintf("if 使用了 %s，它會讓 pull_request 的條件被繞過，這個可寫入的 job 在不是 pull_request 時也可能執行", function))
		}
	}
	return problems
}

// sameRepositoryConditionProblems 檢查可寫入的 job 的 if 條件原文，回傳不符之處 (符合時是空清單)：
// 以 && 切開後必須有一段剛好等於 sameRepositoryClause；缺少，或寫成 != 都算問題。
// 沒有 if 的情況由 pullRequestOnlyConditionProblems 回報，這裡也會回報缺少這一段條件。
func sameRepositoryConditionProblems(expression string) []string {
	clauses := conditionClauses(expression)
	if slices.Contains(clauses, sameRepositoryClause) {
		return nil
	}
	return []string{fmt.Sprintf("if 缺少條件 %q (fork 的 PR 拿到的是唯讀 token，修正 commit 推不回 fork，只有來自本 repo 的 PR 才能執行可寫入的 job)，實際的條件是 %q", sameRepositoryClause, redactAll(clauses))}
}

// requireOnlyJobCanWrite 確認整份 workflow 只有 writerJob 這一個 job 能寫入：
// workflow 層級不能有任何值為 write 的權限 (所有 job 都會繼承)，其他每個 job 的 permissions 也不能有 write；
// writerJob 的 permissions 必須剛好是 contents: write，而且它的 if 符合 pullRequestOnlyConditionProblems 的規定 (限定 pull_request)，
// 也符合 sameRepositoryConditionProblems 的規定 (PR 來自本 repo)。
func requireOnlyJobCanWrite(t *testing.T, workflow *contract.Workflow, writerJob string) {
	t.Helper()
	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("%s 取得 job 清單失敗：%v", workflow.Path, err)
	}
	if !slices.Contains(names, writerJob) {
		t.Fatalf("%s 沒有名為 %s 的 job，找不到唯一可寫入的 job (現有的 job：%q)", workflow.Path, writerJob, names)
	}

	workflowGrants, _ := permissionsOf(t, workflow.Document, workflow.Path+" 的 workflow 層級")
	for _, name := range writeGrants(workflowGrants) {
		t.Errorf("workflow 層級的 permissions 有 %s: write，所有 job 都會繼承它；預設只能讀取，要寫入的 %s 必須在自己的 job 層級單獨提高", name, writerJob)
	}

	for _, name := range names {
		job := mustJob(t, workflow, name)
		grants, present := permissionsOf(t, job, "job "+name)
		if name != writerJob {
			for _, grantName := range writeGrants(grants) {
				t.Errorf("job %s 的 permissions 有 %s: write：只有 %s 可以寫入，其他 job 不能提高到寫入權限", name, grantName, writerJob)
			}
			continue
		}
		if !present || !maps.Equal(grants, contentsWriteOnly) {
			t.Errorf("job %s 的 permissions 必須剛好是 contents: write (只為了把修正 commit 推回 PR 分支，不多給其他權限)，實際是 %v (有宣告：%v)", name, grants, present)
		}
		expression, _ := textAt(job, "if")
		for _, problem := range pullRequestOnlyConditionProblems(expression) {
			t.Errorf("job %s：%s", name, problem)
		}
		for _, problem := range sameRepositoryConditionProblems(expression) {
			t.Errorf("job %s：%s", name, problem)
		}
	}
}

// concurrencyProblems 檢查 workflow 層級的 concurrency，回傳所有不符之處 (全部符合時是空清單)：
// present 表示有沒有 concurrency；group 是 concurrency.group 的原文，壓空白之後必須等於 pullRequestConcurrencyGroup；
// cancelInProgress 是 concurrency.cancel-in-progress 的原文，必須是 true。沒有 concurrency 時只回報這一項，不再檢查另外兩項。
func concurrencyProblems(group, cancelInProgress string, present bool) []string {
	if !present {
		return []string{"沒有 concurrency：PR 有新的推送時，舊的 run 不會被取消，舊 run 的自動修正 job 推送時可能撞上新的 commit 而被拒絕；必須在 workflow 層級設定 concurrency，PR 以 PR 編號共用 group 並設 cancel-in-progress: true，push 與手動執行以 run_id 各自分組"}
	}
	var problems []string
	if normalized := strings.Join(strings.Fields(group), " "); normalized != pullRequestConcurrencyGroup {
		problems = append(problems, fmt.Sprintf("concurrency.group 必須是 %s：pull_request 以 PR 編號共用 group，新的推送才能取消同一個 PR 的舊 run；push 與手動執行必須以 run_id 各自分組，否則 main 上的 run 可能被取消或被別的 run 取代，Backend CD 與 Backend Go CD 就不會部署那個 commit，實際是 %q", pullRequestConcurrencyGroup, redactDigits(normalized)))
	}
	if cancelInProgress != "true" {
		problems = append(problems, fmt.Sprintf("concurrency.cancel-in-progress 必須是 true (同一個 PR 有新的推送時取消還在執行的舊 run；push 與手動執行各自一個 group，不會被取消)，實際是 %q", redactDigits(cancelInProgress)))
	}
	return problems
}

// requirePullRequestConcurrency 確認 workflow 層級的 concurrency 是 mapping、有 group 與 cancel-in-progress，而且符合 concurrencyProblems 的規定。
// 寫成單一字串的簡寫 (concurrency: 群組名稱) 也算不符，因為簡寫沒有 cancel-in-progress，不會取消舊的 run。
func requirePullRequestConcurrency(t *testing.T, workflow *contract.Workflow) {
	t.Helper()
	node, present := contract.Lookup(workflow.Document, "concurrency")
	if present && node.Kind != yaml.MappingNode {
		t.Errorf("%s 的 concurrency 必須寫成 mapping (有 group 與 cancel-in-progress)，不接受單一字串的簡寫：簡寫沒有 cancel-in-progress，不會取消舊的 run (第 %d 行)", workflow.Path, node.Line)
		return
	}
	group, _ := textAt(node, "group")
	cancelInProgress, _ := textAt(node, "cancel-in-progress")
	for _, problem := range concurrencyProblems(group, cancelInProgress, present) {
		t.Errorf("%s 的 workflow 層級：%s", workflow.Path, problem)
	}
}

// autofixQueueProblems 檢查自動修正 job 層級的 concurrency，回傳所有不符之處 (全部符合時是空清單)：
// present 表示有沒有 concurrency；group 是 concurrency.group 的原文，壓空白之後必須等於 autofixQueueGroup (不能含 github.workflow，兩個 workflow 必須完全相同)；
// cancelInProgress 是 concurrency.cancel-in-progress 的原文，必須是 false (沒寫的空字串也算不符，要明確寫出來)。
// 沒有 concurrency 時只回報這一項，不再檢查另外兩項。
func autofixQueueProblems(group, cancelInProgress string, present bool) []string {
	if !present {
		return []string{fmt.Sprintf("沒有 concurrency：兩個自動修正 job 分屬兩個 workflow、卻推到同一個 PR 分支，沒有排隊時會同時執行，後推的那個會因遠端已有新 commit 而被拒絕；必須在 job 層級設定 concurrency，group 是 %s (兩個 workflow 完全相同)，並明確寫 cancel-in-progress: false", autofixQueueGroup)}
	}
	var problems []string
	if normalized := strings.Join(strings.Fields(group), " "); normalized != autofixQueueGroup {
		problems = append(problems, fmt.Sprintf("concurrency.group 必須是 %s：兩個自動修正 job 分屬兩個 workflow，group 名稱必須完全相同才會排隊 (後執行的等前一個結束才 checkout，已包含前一個的修正)；名稱不能含 github.workflow，否則兩邊的名稱不同、不會排隊，後推的修正 commit 會因遠端已有新 commit 而被拒絕，實際是 %q", autofixQueueGroup, redactDigits(normalized)))
	}
	if cancelInProgress != "false" {
		problems = append(problems, fmt.Sprintf("concurrency.cancel-in-progress 必須明確寫 false (排隊時不取消執行中的自動修正 job，避免兩個 workflow 的修正 job 互相取消，導致其中一邊的修正沒有推回)，實際是 %q", redactDigits(cancelInProgress)))
	}
	return problems
}

// requireAutofixQueue 確認 workflow 裡 jobName 這個自動修正 job 的 job 層級 concurrency 是 mapping、有 group 與 cancel-in-progress，而且符合 autofixQueueProblems 的規定。
// 寫成單一字串的簡寫 (concurrency: 群組名稱) 也算不符，因為簡寫沒有 cancel-in-progress，要求明確寫出 cancel-in-progress: false；
// 這個情況沒辦法用只收三個文字的 autofixQueueProblems 表達，所以由這個函式直接檢查節點的種類。
func requireAutofixQueue(t *testing.T, workflow *contract.Workflow, jobName string) {
	t.Helper()
	job := mustJob(t, workflow, jobName)
	node, present := contract.Lookup(job, "concurrency")
	if present && node.Kind != yaml.MappingNode {
		t.Errorf("job %s 的 concurrency 必須寫成 mapping (有 group 與 cancel-in-progress)，不接受單一字串的簡寫：必須明確寫出 cancel-in-progress: false，才看得出執行中的修正 job 不會被取消 (第 %d 行)", jobName, node.Line)
		return
	}
	group, _ := textAt(node, "group")
	cancelInProgress, _ := textAt(node, "cancel-in-progress")
	for _, problem := range autofixQueueProblems(group, cancelInProgress, present) {
		t.Errorf("job %s：%s", jobName, problem)
	}
}

// pullRequestConditionCase 是 TestPullRequestOnlyConditionProblems 的一組 if 條件與預期結果。
type pullRequestConditionCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// expression 是 if 條件原文。
	expression string
	// wantProblem 是預期的問題裡必須含有的文字；空字串表示預期通過。
	wantProblem string
}

// TestPullRequestOnlyConditionProblems 確認可寫入的 job 的 if 條件規則：以 && 串起來而且有 github.event_name == 'pull_request' 這一段才通過
// (外層的 ${{ }}、多餘的空白與換行不影響)；沒有 if、缺少這一段 (包含寫成 != 或 == 'push')、含有 ||、
// 使用 always()、failure()、cancelled() 都不通過。
func TestPullRequestOnlyConditionProblems(t *testing.T) {
	cases := []pullRequestConditionCase{
		{"PR 加上前一個 job 的輸出", "github.event_name == 'pull_request' && needs.lint.outputs.issues_found == 'true'", ""},
		{"外層包著 ${{ }}", "${{ github.event_name == 'pull_request' && needs.format.outputs.format_failed == 'true' }}", ""},
		{"換行與多餘的空白", "github.event_name  ==  'pull_request' &&\n  needs.lint.outputs.issues_found == 'true'", ""},
		{"只有 PR 條件", "github.event_name == 'pull_request'", ""},
		{"沒有 if", "", "沒有 if 條件"},
		{"只有空白", "   ", "沒有 if 條件"},
		{"限定 push", "github.event_name == 'push' && needs.lint.outputs.issues_found == 'true'", "缺少條件"},
		{"寫成不是 PR", "github.event_name != 'pull_request' && needs.lint.outputs.issues_found == 'true'", "缺少條件"},
		{"完全沒有事件條件", "needs.lint.outputs.issues_found == 'true'", "缺少條件"},
		{"以 || 接上別的條件", "github.event_name == 'pull_request' || needs.lint.outputs.issues_found == 'true'", "含有 ||"},
		{"PR 只是 || 的其中一邊", "github.event_name == 'push' || github.event_name == 'pull_request'", "含有 ||"},
		{"加上 always()", "always() && github.event_name == 'pull_request'", "使用了 always()"},
		{"加上 failure()", "failure() && github.event_name == 'pull_request'", "使用了 failure()"},
		{"加上 cancelled()", "github.event_name == 'pull_request' && cancelled()", "使用了 cancelled()"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, pullRequestOnlyConditionProblems(c.expression), c.wantProblem)
	}
}

// TestSameRepositoryConditionProblems 確認可寫入的 job 的 if 條件必須有「PR 來自本 repo」這一段：
// 以 && 串起來而且有 github.event.pull_request.head.repo.full_name == github.repository 才通過
// (外層的 ${{ }}、多餘的空白與換行不影響，與 pull_request 的條件並存也可以)；
// 沒有 if、缺少這一段 (只有 PR 條件)、寫成 !=、比對成別的 repo、與別的條件擠在同一段 (以 || 接) 都不通過。
func TestSameRepositoryConditionProblems(t *testing.T) {
	cases := []pullRequestConditionCase{
		{"三段條件", "github.event_name == 'pull_request' && github.event.pull_request.head.repo.full_name == github.repository && needs.lint.outputs.issues_found == 'true'", ""},
		{"外層包著 ${{ }}", "${{ github.event_name == 'pull_request' && github.event.pull_request.head.repo.full_name == github.repository && needs.format.outputs.format_failed == 'true' }}", ""},
		{"換行與多餘的空白", "github.event_name == 'pull_request' &&\n  github.event.pull_request.head.repo.full_name  ==  github.repository &&\n  needs.lint.outputs.issues_found == 'true'", ""},
		{"順序不拘", "needs.lint.outputs.issues_found == 'true' && github.event.pull_request.head.repo.full_name == github.repository && github.event_name == 'pull_request'", ""},
		{"沒有 if", "", "缺少條件"},
		{"只有 PR 條件", "github.event_name == 'pull_request'", "缺少條件"},
		{"PR 條件加上前一個 job 的輸出", "github.event_name == 'pull_request' && needs.lint.outputs.issues_found == 'true'", "缺少條件"},
		{"寫成 !=", "github.event_name == 'pull_request' && github.event.pull_request.head.repo.full_name != github.repository && needs.lint.outputs.issues_found == 'true'", "缺少條件"},
		{"比對成別的 repo", "github.event_name == 'pull_request' && github.event.pull_request.head.repo.full_name == 'other/repo'", "缺少條件"},
		{"與別的條件擠在同一段", "github.event_name == 'pull_request' && github.event.pull_request.head.repo.full_name == github.repository || needs.lint.outputs.issues_found == 'true'", "缺少條件"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, sameRepositoryConditionProblems(c.expression), c.wantProblem)
	}
}

// TestWriteGrants 確認只挑出值是 write 的權限 (依名稱排序)：read、none 與沒有權限都不算。
func TestWriteGrants(t *testing.T) {
	cases := []struct {
		// grants 是 permissions 的設定。
		grants map[string]string
		// want 是預期挑出的權限名稱。
		want []string
	}{
		{map[string]string{"contents": "write", "packages": "write", "issues": "read", "actions": "none"}, []string{"contents", "packages"}},
		{map[string]string{"id-token": "write"}, []string{"id-token"}},
		{map[string]string{"contents": "read"}, nil},
		{map[string]string{}, nil},
		{nil, nil},
	}
	for _, c := range cases {
		if got := writeGrants(c.grants); !slices.Equal(got, c.want) {
			t.Errorf("writeGrants(%v)：預期 %q，實際是 %q", c.grants, c.want, got)
		}
	}
}

// concurrencyCase 是 TestConcurrencyProblems 與 TestAutofixQueueProblems 的一組 concurrency 設定與預期結果。
type concurrencyCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// group 是 concurrency.group 的原文。
	group string
	// cancelInProgress 是 concurrency.cancel-in-progress 的原文。
	cancelInProgress string
	// present 表示有沒有 concurrency (TestConcurrencyProblems 指 workflow 層級，TestAutofixQueueProblems 指 job 層級)。
	present bool
	// wantProblem 是預期的問題裡必須含有的文字；空字串表示預期通過。
	wantProblem string
}

// TestConcurrencyProblems 確認 concurrency 的規則：group 壓空白之後必須剛好等於 pullRequestConcurrencyGroup
// (PR 以 PR 編號共用 group，push 與手動執行以 run_id 各自分組)，而且 cancel-in-progress 必須是 true 才通過；
// 多餘的空白與換行不影響；沒有 concurrency、group 只用 workflow 與 ref、run_id 被換成 ref、
// PR 那一邊也用 run_id (PR 不共用 group，舊 run 不會被取消)、cancel-in-progress 是 false 或空字串都不通過。
func TestConcurrencyProblems(t *testing.T) {
	cases := []concurrencyCase{
		{"正確的 group 與 cancel-in-progress", pullRequestConcurrencyGroup, "true", true, ""},
		{"多餘的空白與換行", "  ${{ github.event_name == 'pull_request'\n    &&  format('{0}-pr-{1}', github.workflow, github.event.pull_request.number)\n    || format('{0}-run-{1}', github.workflow, github.run_id) }}\n", "true", true, ""},
		{"沒有 concurrency", "", "", false, "沒有 concurrency"},
		{"group 只用 workflow 與 ref", "${{ github.workflow }}-${{ github.ref }}", "true", true, "concurrency.group 必須是"},
		{"push 與手動執行的 run_id 被換成 ref", strings.Replace(pullRequestConcurrencyGroup, "github.run_id", "github.ref", 1), "true", true, "concurrency.group 必須是"},
		{"PR 那一邊也用 run_id", strings.Replace(pullRequestConcurrencyGroup, "github.event.pull_request.number", "github.run_id", 1), "true", true, "concurrency.group 必須是"},
		{"沒有 group", "", "true", true, "concurrency.group 必須是"},
		{"cancel-in-progress 是 false", pullRequestConcurrencyGroup, "false", true, "cancel-in-progress 必須是 true"},
		{"cancel-in-progress 是空字串", pullRequestConcurrencyGroup, "", true, "cancel-in-progress 必須是 true"},
		{"cancel-in-progress 是運算式", pullRequestConcurrencyGroup, "${{ github.event_name == 'pull_request' }}", true, "cancel-in-progress 必須是 true"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, concurrencyProblems(c.group, c.cancelInProgress, c.present), c.wantProblem)
	}
}

// TestAutofixQueueProblems 確認兩個自動修正 job 排隊用的 concurrency 規則：group 壓空白之後必須剛好等於 autofixQueueGroup
// (不能含 github.workflow，兩個 workflow 必須完全相同)，而且 cancel-in-progress 必須明確寫 false 才通過；
// 多餘的空白與換行不影響；沒有 concurrency、group 含 github.workflow (兩邊名稱不同、不會排隊)、group 少了 PR 編號 (所有 PR 的修正都排在一起)、
// group 用了 workflow 層級那個 (含 github.workflow 與 run_id) 的運算式、沒有 group、cancel-in-progress 是 true 或沒寫 (空字串) 都不通過。
// 寫成單一字串的簡寫無法用這張表格表達，由 requireAutofixQueue 檢查節點的種類。
func TestAutofixQueueProblems(t *testing.T) {
	cases := []concurrencyCase{
		{"正確的 group 與 cancel-in-progress", autofixQueueGroup, "false", true, ""},
		{"多餘的空白與換行", "  autofix-pr-${{  github.event.pull_request.number\n    }}\n", "false", true, ""},
		{"沒有 concurrency", "", "", false, "沒有 concurrency"},
		{"group 含 github.workflow", "autofix-${{ github.workflow }}-pr-${{ github.event.pull_request.number }}", "false", true, "concurrency.group 必須是"},
		{"group 以 github.workflow 開頭", "${{ github.workflow }}-autofix-pr-${{ github.event.pull_request.number }}", "false", true, "concurrency.group 必須是"},
		{"group 少了 PR 編號", "autofix-pr", "false", true, "concurrency.group 必須是"},
		{"group 的前綴不同", "autofix-${{ github.event.pull_request.number }}", "false", true, "concurrency.group 必須是"},
		{"group 用了 workflow 層級的運算式", pullRequestConcurrencyGroup, "false", true, "concurrency.group 必須是"},
		{"沒有 group", "", "false", true, "concurrency.group 必須是"},
		{"cancel-in-progress 是 true", autofixQueueGroup, "true", true, "cancel-in-progress 必須明確寫 false"},
		{"cancel-in-progress 沒寫", autofixQueueGroup, "", true, "cancel-in-progress 必須明確寫 false"},
		{"cancel-in-progress 是運算式", autofixQueueGroup, "${{ github.event_name == 'pull_request' }}", true, "cancel-in-progress 必須明確寫 false"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, autofixQueueProblems(c.group, c.cancelInProgress, c.present), c.wantProblem)
	}
}
