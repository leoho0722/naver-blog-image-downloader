package workflows

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
	"gopkg.in/yaml.v3"
)

// 這個檔案放「誰能寫入、什麼情況下才執行」這一類的 CI workflow 檢查規則：
// 自動修正 job 改用 GitHub App 的安裝 token 推送，所以 GITHUB_TOKEN 一律只能讀取 (沒有任何 job 以它寫入)，
// App 的私鑰只有指定的自動修正 job 可以引用，而且修正 job 只在同一個 repo 的 pull_request 執行；
// 以及 concurrency 的設定 (新的推送取消同一個 PR 舊的 run，四個自動修正 job 排同一個佇列)。
// Backend CI、Backend Go CI、Web CI 與 Infra CI 共用，每條規則都有對應的表格測試。

// pullRequestClause 是「只在 pull_request 觸發時執行」的 if 條件；
// 可寫入的 job 的 if 以 && 切開後，必須有這一段。
const pullRequestClause = "github.event_name == 'pull_request'"

// sameRepositoryClause 是「PR 的分支來自本 repo (不是 fork)」的 if 條件；
// fork 的 PR 拿不到 App 的私鑰 (GitHub 不會把 secret 交給 fork 的 PR)，修正 commit 推不回 fork，
// 所以可寫入的 job 的 if 以 && 切開後，除了 pullRequestClause 也必須有這一段。
const sameRepositoryClause = "github.event.pull_request.head.repo.full_name == github.repository"

// pullRequestConcurrencyGroup 是 Backend CI 與 Backend Go CI 的 concurrency.group 必須有的內容 (多餘的空白與換行壓成一個空格之後比對)：
// pull_request 以 PR 編號放進共用的 group，新的推送才能取消同一個 PR 還在執行的舊 run；
// push 與手動執行以 run_id 各自放進獨立的 group，不會被取消或取代 (CD 只接在成功的 CI 之後，main 上的 run 被取消會讓那個 commit 不部署)。
const pullRequestConcurrencyGroup = "${{ github.event_name == 'pull_request' && format('{0}-pr-{1}', github.workflow, github.event.pull_request.number) || format('{0}-run-{1}', github.workflow, github.run_id) }}"

// autofixQueueGroup 是四個自動修正 job (Backend CI 的 lint-autofix、Backend Go CI、Web CI 與 Infra CI 的 format-autofix) 的 concurrency.group 必須有的內容 (多餘的空白與換行壓成一個空格之後比對)：
// 四個 job 分屬四個 workflow、卻推到同一個 PR 分支；concurrency 的 group 在整個 repo 內共用 (不分 workflow)，
// 所以四邊必須用完全相同的名稱 (以 PR 編號區分不同的 PR)，才會排隊：後執行的那個等前一個結束才 checkout，已包含前一個的修正，推送才不會被拒絕。
// 名稱裡不能放 github.workflow，否則各個 workflow 的名稱不同，就不會排隊。
const autofixQueueGroup = "autofix-pr-${{ github.event.pull_request.number }}"

// autofixPrivateKeySecret 是 GitHub App 私鑰所在的 secret 名稱 (不含 secrets. 前綴)：
// 有了這把私鑰，就能產生可以推送到本 repo 任何分支的 App token，所以只有指定的自動修正 job 可以引用它。
const autofixPrivateKeySecret = "AUTOFIX_APP_PRIVATE_KEY"

// secretSeparatorPattern 比對 . [ ] 這三個符號和它們前後的空白 (含換行)，第一個括號是符號本身：
// 運算式裡這些符號前後可以有空白 (secrets . NAME 與 secrets.NAME 相同)，比對前先去掉空白，才不會被空白躲過。
var secretSeparatorPattern = regexp.MustCompile(`\s*([.\[\]])\s*`)

// secretIndexLiteralPattern 比對用字串當索引的 secrets 存取 (secrets['NAME'])，第一個括號是名稱；
// 只能用在已轉成小寫、已去掉符號前後空白的文字 (見 normalizeSecretExpression)。
var secretIndexLiteralPattern = regexp.MustCompile(`secrets\[['"]([^'"]*)['"]\]`)

// secretIndexStartPattern 比對所有以中括號存取 secrets 的開頭 (secrets[)；
// 數量比 secretIndexLiteralPattern 的比對次數多，代表有用運算式當索引的動態存取，看不出讀的是哪個 secret。
var secretIndexStartPattern = regexp.MustCompile(`secrets\[`)

// secretAllValuesPattern 比對取出所有 secret 值的寫法 (secrets.*)。
var secretAllValuesPattern = regexp.MustCompile(`secrets\.\*`)

// secretsWordPattern 比對單獨的 secrets 這個詞 (前後以字詞邊界切開，secrets_x 與 mysecrets 不算)。
var secretsWordPattern = regexp.MustCompile(`\bsecrets\b`)

// secretsArgumentPattern 比對把整個 secrets 當成函式參數的寫法：左邊是 ( 或 ,，右邊是 ) 或 ,，例如 toJSON(secrets)、format('{0}', secrets)；
// 不論有沒有包在 ${{ }} 裡都比對，才抓得到省略 ${{ }} 的 if 條件。
var secretsArgumentPattern = regexp.MustCompile(`[(,]\s*secrets\s*[,)]`)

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

// notCancelledClause 是「整個 run 沒有被取消」的 if 條件。自動修正 job 的 if 必須有剛好一段：
// 檢查 job 有格式問題時會失敗，而沒有寫狀態函式的 if 會隱含 success()，前面的 job 失敗就略過，修正 job 永遠不會執行；
// 寫了 !cancelled() 之後，檢查 job 失敗時照樣判斷其他條件，run 被取消時仍不執行。
const notCancelledClause = "!cancelled()"

// pullRequestOnlyConditionProblems 檢查自動修正 job 的 if 條件原文，回傳所有不符之處 (全部符合時是空清單)：
// 必須有 if；以 && 切開後必須有 pullRequestClause 這一段，以及剛好一段 notCancelledClause；不能含 || (條件不成立時仍可能執行)；
// 除了那一段 notCancelledClause，不能使用 statusFunctions 的 always()、failure()、cancelled()
// (always() 在 run 被取消時也會執行；failure() 在檢查 job 成功時不執行；cancelled() 只在被取消時執行)。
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
	// notCancelled 是 !cancelled() 出現的段數，others 是其餘各段接回來的文字，用來找其他狀態函式
	notCancelled := 0
	var others []string
	for _, clause := range conditionClauses(expression) {
		if clause == notCancelledClause {
			notCancelled++
			continue
		}
		others = append(others, clause)
	}
	if notCancelled != 1 {
		problems = append(problems, fmt.Sprintf("if 必須剛好有一段 %s，實際有 %d 段：檢查 job 有格式問題時會失敗，沒有這一段，if 會隱含 success()，修正 job 永遠被略過", notCancelledClause, notCancelled))
	}
	for _, function := range statusFunctions {
		if strings.Contains(strings.Join(others, " && "), function) {
			problems = append(problems, fmt.Sprintf("if 使用了 %s，自動修正 job 只能使用 %s：其他狀態函式會改變它在 run 被取消或檢查成功時要不要執行", function, notCancelledClause))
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
	return []string{fmt.Sprintf("if 缺少條件 %q (fork 的 PR 拿不到 App 的私鑰，GitHub 不會把 secret 交給 fork 的 PR，修正 commit 推不回 fork，只有來自本 repo 的 PR 才能執行可寫入的 job)，實際的條件是 %q", sameRepositoryClause, redactAll(clauses))}
}

// requireAutofixJobCondition 確認 workflow 裡 jobName 這個自動修正 job 的 if 條件符合規定：
// 符合 pullRequestOnlyConditionProblems (限定 pull_request，不含 ||、always() 等會繞過的寫法)，
// 也符合 sameRepositoryConditionProblems (PR 來自本 repo)。
// 這項檢查和 requireNoGitHubTokenWrite (沒有任何 job 以 GITHUB_TOKEN 寫入)、requirePrivateKeyOnlyIn (只有修正 job 引用 App 的私鑰) 各自獨立，哪一項不符就回報哪一項。
func requireAutofixJobCondition(t *testing.T, workflow *contract.Workflow, jobName string) {
	t.Helper()
	job := mustJob(t, workflow, jobName)
	expression, _ := textAt(job, "if")
	for _, problem := range pullRequestOnlyConditionProblems(expression) {
		t.Errorf("job %s：%s", jobName, problem)
	}
	for _, problem := range sameRepositoryConditionProblems(expression) {
		t.Errorf("job %s：%s", jobName, problem)
	}
}

// jobPermissions 是檢查 GITHUB_TOKEN 權限時，一個 job 的名稱與它自己宣告的 permissions。
type jobPermissions struct {
	// Name 是 job 名稱。
	Name string
	// Grants 是 job 層級 permissions 的「權限名稱 -> 值」；沒有宣告時是 nil。
	Grants map[string]string
	// Present 表示 job 有沒有宣告 permissions (寫成空的 permissions: {} 也算有宣告)。
	Present bool
}

// tokenGrantProblems 檢查一份 permissions，回傳所有不符之處 (全部符合時是空清單)：
// 值是 write 的權限算問題 (寫入改由 App token 負責)；值不是 read、none、write 的 (例如大小寫不同的 Write，或運算式) 也算問題，
// 因為看不出它在 GitHub 執行時會不會變成寫入。subject 是訊息開頭指出這份 permissions 的文字。
func tokenGrantProblems(subject string, grants map[string]string) []string {
	var problems []string
	for _, name := range writeGrants(grants) {
		problems = append(problems, fmt.Sprintf("%s 有 %s: write：寫入改由 GitHub App 的安裝 token 負責，GITHUB_TOKEN 只能讀取，不能有任何 write", subject, redactDigits(name)))
	}
	for _, name := range slices.Sorted(maps.Keys(grants)) {
		if value := grants[name]; value != "read" && value != "none" && value != "write" {
			problems = append(problems, fmt.Sprintf("%s 有 %s: %q，不是 read 或 none：無法確認它不會變成寫入，GITHUB_TOKEN 的每一項權限只能是 read 或 none", subject, redactDigits(name), redactDigits(value)))
		}
	}
	return problems
}

// githubTokenWriteProblems 檢查整份 workflow 的 GITHUB_TOKEN 權限，回傳所有不符之處 (全部符合時是空清單)：
// workflowGrants 是 workflow 層級的 permissions，workflowPresent 表示 workflow 層級有沒有宣告；jobs 是每個 job 自己宣告的 permissions。
// 寫入改由 GitHub App 的安裝 token 負責，所以 workflow 層級與任何 job 都不能有 write (見 tokenGrantProblems)，
// 而且每個 job 都要明確宣告 permissions，自己沒宣告時 workflow 層級要有宣告：
// 兩邊都沒宣告時，GITHUB_TOKEN 會套用 repo 設定的預設權限，預設可能含寫入，看 workflow 檔看不出來。
// workflow 層級有 write 時，即使某個 job 自己又降成 read 也照樣回報 (不能依賴 job 層級的降權)。
func githubTokenWriteProblems(workflowGrants map[string]string, workflowPresent bool, jobs []jobPermissions) []string {
	problems := tokenGrantProblems("workflow 層級的 permissions", workflowGrants)
	for _, job := range jobs {
		name := redactDigits(job.Name)
		if !job.Present && !workflowPresent {
			problems = append(problems, fmt.Sprintf("job %s 沒有 permissions，workflow 層級也沒有：GITHUB_TOKEN 會套用 repo 設定的預設權限 (預設可能含寫入)；每個 job 都必須明確宣告 permissions，或由 workflow 層級宣告，只給讀取", name))
		}
		problems = append(problems, tokenGrantProblems(fmt.Sprintf("job %s 的 permissions", name), job.Grants)...)
	}
	return problems
}

// requireNoGitHubTokenWrite 確認整份 workflow 沒有任何 job 以 GITHUB_TOKEN 寫入：
// 載入 workflow 層級與每個 job 的 permissions，必須符合 githubTokenWriteProblems 的規定。
// permissions 寫成 write-all 這類簡寫時，permissionsOf 會讓測試立刻失敗。
func requireNoGitHubTokenWrite(t *testing.T, workflow *contract.Workflow) {
	t.Helper()
	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("%s 取得 job 清單失敗：%v", workflow.Path, err)
	}
	workflowGrants, workflowPresent := permissionsOf(t, workflow.Document, workflow.Path+" 的 workflow 層級")
	jobs := make([]jobPermissions, 0, len(names))
	for _, name := range names {
		grants, present := permissionsOf(t, mustJob(t, workflow, name), "job "+name)
		jobs = append(jobs, jobPermissions{Name: name, Grants: grants, Present: present})
	}
	for _, problem := range githubTokenWriteProblems(workflowGrants, workflowPresent, jobs) {
		t.Errorf("%s：%s", workflow.Path, problem)
	}
}

// normalizeSecretExpression 把文字轉成小寫，並去掉 . [ ] 前後的空白：
// GitHub 的 context 名稱與 secret 名稱都不分大小寫 (Secrets.autofix_app_private_key 取得的是同一個 secret)，
// 運算式裡這些符號前後也可以有空白 (secrets . NAME)，不先處理，換個寫法就能躲過比對。
func normalizeSecretExpression(text string) string {
	return secretSeparatorPattern.ReplaceAllString(strings.ToLower(text), "$1")
}

// expressionRegions 回傳文字裡每一個 ${{ ... }} 的內容 (不含大括號)，依出現順序；沒有結尾的 }} 時，內容算到文字結束。
func expressionRegions(text string) []string {
	var regions []string
	rest := text
	for {
		start := strings.Index(rest, "${{")
		if start < 0 {
			return regions
		}
		rest = rest[start+len("${{"):]
		end := strings.Index(rest, "}}")
		if end < 0 {
			return append(regions, rest)
		}
		regions = append(regions, rest[:end])
		rest = rest[end+len("}}"):]
	}
}

// exposesWholeSecrets 判斷一段 (已經 normalizeSecretExpression 處理過的) 文字有沒有把整個 secrets 交出去：
//   - 在 ${{ }} 裡單獨寫 secrets (前面不是 . ，後面不是 . 或 [，例如 ${{ secrets }}、${{ toJSON((secrets)) }})；
//   - 不論有沒有 ${{ }}，secrets 本身當成函式的參數 (toJSON(secrets)、format('{0}', secrets))，這樣也抓得到省略 ${{ }} 的 if 條件。
//
// 說明文字裡單純出現 secrets 這個詞 (不在 ${{ }} 裡，也不是函式參數) 不算；steps.secrets.outputs.x 這類屬性名稱 (前面是 .) 也不算。
func exposesWholeSecrets(normalized string) bool {
	if secretsArgumentPattern.MatchString(normalized) {
		return true
	}
	for _, region := range expressionRegions(normalized) {
		for _, location := range secretsWordPattern.FindAllStringIndex(region, -1) {
			if location[0] > 0 && region[location[0]-1] == '.' {
				continue
			}
			if rest := region[location[1]:]; strings.HasPrefix(rest, ".") || strings.HasPrefix(rest, "[") {
				continue
			}
			return true
		}
	}
	return false
}

// privateKeyAccess 檢查一組文字 (workflow 或 job 底下所有純量的文字) 取用私鑰的方式：
// named 表示直接以名稱引用私鑰 (secrets.AUTOFIX_APP_PRIVATE_KEY 或 secrets['AUTOFIX_APP_PRIVATE_KEY']，名稱與 context 都不分大小寫，符號前後可有空白)；
// opaque 表示以看不出讀哪個 secret 的方式取用，一定也包含私鑰：整包取用 (toJSON(secrets)、secrets.*、單獨寫 secrets) 或用運算式當索引 (secrets[format(...)])。
// 文字用 secretReference 取出名稱，所以用 secrets.<名稱> 比對的行為與其他檢查一致；這裡另外處理了中括號、整包、大小寫與空白的寫法。
func privateKeyAccess(texts []string) (named, opaque bool) {
	want := strings.ToLower(autofixPrivateKeySecret)
	for _, text := range texts {
		normalized := normalizeSecretExpression(text)
		for _, match := range secretReference.FindAllStringSubmatch(normalized, -1) {
			named = named || match[1] == want
		}
		literals := secretIndexLiteralPattern.FindAllStringSubmatch(normalized, -1)
		for _, match := range literals {
			named = named || match[1] == want
		}
		dynamic := len(secretIndexStartPattern.FindAllString(normalized, -1)) > len(literals)
		opaque = opaque || dynamic || secretAllValuesPattern.MatchString(normalized) || exposesWholeSecrets(normalized)
	}
	return named, opaque
}

// jobReadsPrivateKey 判斷一組文字 (通常是一個 job 底下所有純量的文字) 讀不讀得到 App 的私鑰：
// 以名稱引用，或以整包、動態的方式取用 secrets (見 privateKeyAccess) 都算。
// 讀得到私鑰的 job 就能自己產生寫入 token，所以和 permissions 有 write 的 job 一樣算可寫入 (見 isWritableJob)。
func jobReadsPrivateKey(texts []string) bool {
	named, opaque := privateKeyAccess(texts)
	return named || opaque
}

// privateKeyJob 是檢查私鑰引用時，一個 job 的內容。
type privateKeyJob struct {
	// Name 是 job 名稱。
	Name string
	// Texts 是 job 底下所有純量的文字 (allTexts 的結果)。
	Texts []string
	// InheritsSecrets 表示 job 層級寫了 secrets: inherit (呼叫 reusable workflow 時把所有 secret 都交給它)。
	InheritsSecrets bool
}

// privateKeyReferenceProblems 檢查誰引用了 App 的私鑰，回傳所有不符之處 (全部符合時是空清單)：
// workflowTexts 是 workflow 層級 (jobs 以外的部分，例如 workflow 層級的 env) 底下所有純量的文字，jobs 是每個 job 的內容，allowedJob 是唯一可以引用私鑰的自動修正 job。
//   - workflow 層級不能引用私鑰：所有 job 都會拿到 workflow 層級的設定；
//   - allowedJob 以外的 job 不能引用私鑰；
//   - 任何 job (包括 allowedJob) 與 workflow 層級都不能整包或動態取用 secrets (toJSON(secrets)、secrets.*、secrets[運算式])，
//     這會把包含私鑰在內的所有 secret 一起交出去；
//   - 任何 job 都不能寫 secrets: inherit，呼叫的 reusable workflow 會拿到所有 secret。
//
// 訊息不印出文字的內容，只印 job 名稱 (先遮蔽 6 位以上的連續數字) 與私鑰的 secret 名稱。
func privateKeyReferenceProblems(workflowTexts []string, jobs []privateKeyJob, allowedJob string) []string {
	var problems []string

	named, opaque := privateKeyAccess(workflowTexts)
	if named {
		problems = append(problems, fmt.Sprintf("workflow 層級 (job 以外的設定，例如 env) 引用了私鑰 secret %s：workflow 層級的設定所有 job 都會拿到，只有 %s 可以引用私鑰", autofixPrivateKeySecret, redactDigits(allowedJob)))
	}
	if opaque {
		problems = append(problems, fmt.Sprintf("workflow 層級 (job 以外的設定，例如 env) 以整包或動態的方式取用 secrets (toJSON(secrets)、secrets.*、單獨寫 secrets、secrets[運算式])：會把包含私鑰 %s 在內的所有 secret 交給所有 job，不能這樣寫", autofixPrivateKeySecret))
	}

	for _, job := range jobs {
		name := redactDigits(job.Name)
		named, opaque := privateKeyAccess(job.Texts)
		if named && job.Name != allowedJob {
			problems = append(problems, fmt.Sprintf("job %s 引用了私鑰 secret %s：只有 %s 可以引用私鑰；其他 job 拿到私鑰，就能自己產生可以推送到本 repo 任何分支的 App token", name, autofixPrivateKeySecret, redactDigits(allowedJob)))
		}
		if opaque {
			problems = append(problems, fmt.Sprintf("job %s 以整包或動態的方式取用 secrets (toJSON(secrets)、secrets.*、單獨寫 secrets、secrets[運算式])：會把包含私鑰 %s 在內的所有 secret 一起交出去，任何 job 都不能這樣寫，包括 %s", name, autofixPrivateKeySecret, redactDigits(allowedJob)))
		}
		if job.InheritsSecrets {
			problems = append(problems, fmt.Sprintf("job %s 寫了 secrets: inherit：呼叫的 reusable workflow 會拿到所有 secret，包含私鑰 %s，任何 job 都不能這樣寫，要用到 secret 時只能逐一指定", name, autofixPrivateKeySecret))
		}
	}
	return problems
}

// workflowLevelTexts 回傳 workflow 層級所有純量的文字：最上層除了 jobs 以外的所有鍵與值 (例如 workflow 層級的 env、concurrency、run-name)，
// 這些設定所有 job 都會用到；各個 job 底下的文字不算，由各個 job 自己另外檢查。
func workflowLevelTexts(workflow *contract.Workflow) []string {
	var texts []string
	document := workflow.Document
	for i := 0; i+1 < len(document.Content); i += 2 {
		if document.Content[i].Value == "jobs" {
			continue
		}
		texts = append(texts, allTexts(document.Content[i])...)
		texts = append(texts, allTexts(document.Content[i+1])...)
	}
	return texts
}

// requirePrivateKeyOnlyIn 確認整份 workflow 只有 autofixJob 這個自動修正 job 引用 App 的私鑰 secret (autofixPrivateKeySecret)：
// 載入 workflow 層級 (jobs 以外的所有設定) 與每個 job 底下所有純量的文字，必須符合 privateKeyReferenceProblems 的規定；
// 找不到 autofixJob 時讓測試立刻失敗，避免名稱寫錯、檢查等於沒有做。
func requirePrivateKeyOnlyIn(t *testing.T, workflow *contract.Workflow, autofixJob string) {
	t.Helper()
	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("%s 取得 job 清單失敗：%v", workflow.Path, err)
	}
	if !slices.Contains(names, autofixJob) {
		t.Fatalf("%s 沒有名為 %s 的 job，找不到唯一可以引用私鑰的自動修正 job (現有的 job：%q)", workflow.Path, autofixJob, names)
	}

	jobs := make([]privateKeyJob, 0, len(names))
	for _, name := range names {
		job := mustJob(t, workflow, name)
		secretsValue, _ := textAt(job, "secrets")
		jobs = append(jobs, privateKeyJob{
			Name:            name,
			Texts:           allTexts(job),
			InheritsSecrets: strings.EqualFold(strings.TrimSpace(secretsValue), "inherit"),
		})
	}
	for _, problem := range privateKeyReferenceProblems(workflowLevelTexts(workflow), jobs, autofixJob) {
		t.Errorf("%s：%s", workflow.Path, problem)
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
		problems = append(problems, fmt.Sprintf("concurrency.group 必須是 %s：pull_request 以 PR 編號共用 group，新的推送才能取消同一個 PR 的舊 run；push 與手動執行必須以 run_id 各自分組，否則 main 上的 run 可能被取消或被別的 run 取代，Backend CD、Backend Go CD、Platform CD 與 Web CD 就不會部署那個 commit，實際是 %q", pullRequestConcurrencyGroup, redactDigits(normalized)))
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
// present 表示有沒有 concurrency；group 是 concurrency.group 的原文，壓空白之後必須等於 autofixQueueGroup (不能含 github.workflow，四個 workflow 必須完全相同)；
// cancelInProgress 是 concurrency.cancel-in-progress 的原文，必須是 false (沒寫的空字串也算不符，要明確寫出來)。
// 沒有 concurrency 時只回報這一項，不再檢查另外兩項。
func autofixQueueProblems(group, cancelInProgress string, present bool) []string {
	if !present {
		return []string{fmt.Sprintf("沒有 concurrency：四個自動修正 job 分屬四個 workflow、卻推到同一個 PR 分支，沒有排隊時會同時執行，後推的那個會因遠端已有新 commit 而被拒絕；必須在 job 層級設定 concurrency，group 是 %s (四個 workflow 完全相同)，並明確寫 cancel-in-progress: false", autofixQueueGroup)}
	}
	var problems []string
	if normalized := strings.Join(strings.Fields(group), " "); normalized != autofixQueueGroup {
		problems = append(problems, fmt.Sprintf("concurrency.group 必須是 %s：四個自動修正 job 分屬四個 workflow，group 名稱必須完全相同才會排隊 (後執行的等前一個結束才 checkout，已包含前一個的修正)；名稱不能含 github.workflow，否則各個 workflow 的名稱不同、不會排隊，後推的修正 commit 會因遠端已有新 commit 而被拒絕，實際是 %q", autofixQueueGroup, redactDigits(normalized)))
	}
	if cancelInProgress != "false" {
		problems = append(problems, fmt.Sprintf("concurrency.cancel-in-progress 必須明確寫 false (排隊時不取消執行中的自動修正 job，避免四個 workflow 的修正 job 互相取消，導致其中一邊的修正沒有推回)，實際是 %q", redactDigits(cancelInProgress)))
	}
	return problems
}

// requireAutofixQueue 確認 workflow 裡 jobName 這個自動修正 job 的 job 層級 concurrency 是 mapping、有 group 與 cancel-in-progress，而且符合 autofixQueueProblems 的規定
// (Backend CI 的 lint-autofix、Backend Go CI、Web CI 與 Infra CI 的 format-autofix 四個修正 job 都套用)。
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
// (外層的 ${{ }}、多餘的空白與換行不影響)，而且剛好有一段 !cancelled()；沒有 if、缺少任何一段 (包含寫成 != 或 == 'push')、含有 ||、
// 使用 always()、failure()、cancelled() 都不通過。
func TestPullRequestOnlyConditionProblems(t *testing.T) {
	cases := []pullRequestConditionCase{
		{"PR 加上前一個 job 的輸出", "!cancelled() && github.event_name == 'pull_request' && needs.lint.outputs.issues_found == 'true'", ""},
		{"外層包著 ${{ }}", "${{ !cancelled() && github.event_name == 'pull_request' && needs.format.outputs.format_failed == 'true' }}", ""},
		{"換行與多餘的空白", "!cancelled() &&\n  github.event_name  ==  'pull_request' &&\n  needs.lint.outputs.issues_found == 'true'", ""},
		{"順序不拘", "github.event_name == 'pull_request' && !cancelled()", ""},
		{"沒有 if", "", "沒有 if 條件"},
		{"只有空白", "   ", "沒有 if 條件"},
		{"缺少 !cancelled()", "github.event_name == 'pull_request' && needs.lint.outputs.issues_found == 'true'", "剛好有一段 !cancelled()"},
		{"!cancelled() 寫了兩次", "!cancelled() && github.event_name == 'pull_request' && !cancelled()", "剛好有一段 !cancelled()"},
		{"限定 push", "!cancelled() && github.event_name == 'push' && needs.lint.outputs.issues_found == 'true'", "缺少條件"},
		{"寫成不是 PR", "!cancelled() && github.event_name != 'pull_request' && needs.lint.outputs.issues_found == 'true'", "缺少條件"},
		{"完全沒有事件條件", "!cancelled() && needs.lint.outputs.issues_found == 'true'", "缺少條件"},
		{"以 || 接上別的條件", "!cancelled() && github.event_name == 'pull_request' || needs.lint.outputs.issues_found == 'true'", "含有 ||"},
		{"PR 只是 || 的其中一邊", "github.event_name == 'push' || github.event_name == 'pull_request'", "含有 ||"},
		{"!cancelled() 只是 || 的其中一邊", "!cancelled() || always() && github.event_name == 'pull_request'", "使用了 always()"},
		{"加上 always()", "always() && github.event_name == 'pull_request'", "使用了 always()"},
		{"同時有 !cancelled() 與 failure()", "!cancelled() && failure() && github.event_name == 'pull_request'", "使用了 failure()"},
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

// TestAutofixQueueProblems 確認四個自動修正 job 排隊用的 concurrency 規則：group 壓空白之後必須剛好等於 autofixQueueGroup
// (不能含 github.workflow，四個 workflow 必須完全相同)，而且 cancel-in-progress 必須明確寫 false 才通過；
// 多餘的空白與換行不影響；沒有 concurrency、group 含 github.workflow (各邊名稱不同、不會排隊)、group 少了 PR 編號 (所有 PR 的修正都排在一起)、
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

// githubTokenWriteCase 是 TestGitHubTokenWriteProblems 的一組 permissions 設定與預期結果。
type githubTokenWriteCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// workflowGrants 是 workflow 層級的 permissions。
	workflowGrants map[string]string
	// workflowPresent 表示 workflow 層級有沒有宣告 permissions。
	workflowPresent bool
	// jobs 是每個 job 自己宣告的 permissions。
	jobs []jobPermissions
	// wantProblem 是預期的問題裡必須含有的文字；空字串表示預期通過。
	wantProblem string
}

// TestGitHubTokenWriteProblems 確認 GITHUB_TOKEN 不能寫入的規則：
// workflow 層級與每個 job 的權限都只有 read 或 none 才通過 (Web 的修正 job 是 contents: read 加 packages: read、
// workflow 層級有宣告而 job 沒宣告 (繼承)、workflow 層級沒宣告但每個 job 都自己宣告、空的 permissions 都可以)；
// 某個 job 有 write (contents 或其他權限)、workflow 層級有 write (即使 job 自己降成 read 也一樣)、
// 權限值不是 read 或 none (大小寫不同的 Write、運算式)、job 與 workflow 層級都沒有宣告 permissions (會套用 repo 的預設權限) 都不通過。
func TestGitHubTokenWriteProblems(t *testing.T) {
	readPackages := map[string]string{"contents": "read", "packages": "read"}
	cases := []githubTokenWriteCase{
		{"workflow 層級與每個 job 都只有 read", contentsReadOnly, true, []jobPermissions{{"lint", contentsReadOnly, true}, {"lint-autofix", contentsReadOnly, true}, {"test", contentsReadOnly, true}}, ""},
		{"Web 的修正 job 是 contents: read 加 packages: read", readPackages, true, []jobPermissions{{"build-and-test", nil, false}, {"format-autofix", readPackages, true}}, ""},
		{"workflow 層級有宣告，job 沒有宣告 (繼承唯讀)", contentsReadOnly, true, []jobPermissions{{"lint", nil, false}}, ""},
		{"workflow 層級沒有宣告，每個 job 都自己宣告唯讀", nil, false, []jobPermissions{{"lint", contentsReadOnly, true}, {"test", contentsReadOnly, true}}, ""},
		{"權限是 none 與空的 permissions", contentsReadOnly, true, []jobPermissions{{"lint", map[string]string{"contents": "none"}, true}, {"test", map[string]string{}, true}}, ""},
		{"workflow 層級是空的 permissions，job 沒有宣告", map[string]string{}, true, []jobPermissions{{"lint", nil, false}}, ""},

		{"修正 job 仍是 contents: write", contentsReadOnly, true, []jobPermissions{{"lint", contentsReadOnly, true}, {"lint-autofix", contentsWriteOnly, true}}, "job lint-autofix 的 permissions 有 contents: write"},
		{"某個 job 的其他權限是 write", contentsReadOnly, true, []jobPermissions{{"image", map[string]string{"contents": "read", "packages": "write"}, true}}, "job image 的 permissions 有 packages: write"},
		{"id-token: write 也不行", contentsReadOnly, true, []jobPermissions{{"deploy", map[string]string{"id-token": "write"}, true}}, "job deploy 的 permissions 有 id-token: write"},
		{"workflow 層級有 write", contentsWriteOnly, true, []jobPermissions{{"lint", nil, false}}, "workflow 層級的 permissions 有 contents: write"},
		{"workflow 層級有 write，job 自己降成 read 也要回報", contentsWriteOnly, true, []jobPermissions{{"lint", contentsReadOnly, true}}, "workflow 層級的 permissions 有 contents: write"},
		{"workflow 層級的其他權限是 write", map[string]string{"contents": "read", "packages": "write"}, true, nil, "workflow 層級的 permissions 有 packages: write"},
		{"job 的權限值寫成大小寫不同的 Write", contentsReadOnly, true, []jobPermissions{{"lint", map[string]string{"contents": "Write"}, true}}, `job lint 的 permissions 有 contents: "Write"，不是 read 或 none`},
		{"job 的權限值是運算式", contentsReadOnly, true, []jobPermissions{{"lint", map[string]string{"contents": "${{ inputs.level }}"}, true}}, "不是 read 或 none"},
		{"workflow 層級的權限值寫成大小寫不同的 Write", map[string]string{"contents": "Write"}, true, nil, `workflow 層級的 permissions 有 contents: "Write"，不是 read 或 none`},
		{"job 與 workflow 層級都沒有宣告 permissions", nil, false, []jobPermissions{{"lint", contentsReadOnly, true}, {"test", nil, false}}, "job test 沒有 permissions，workflow 層級也沒有"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, githubTokenWriteProblems(c.workflowGrants, c.workflowPresent, c.jobs), c.wantProblem)
	}

	// 每一處 write 都要各自回報，不多報也不少報：workflow 層級 1 個、lint 1 個、image 2 個 (test 只有 read)
	problems := githubTokenWriteProblems(contentsWriteOnly, true, []jobPermissions{
		{"lint", contentsWriteOnly, true},
		{"image", map[string]string{"contents": "read", "packages": "write", "id-token": "write"}, true},
		{"test", contentsReadOnly, true},
	})
	if len(problems) != 4 {
		t.Errorf("workflow 層級與兩個 job 共四處 write，必須剛好回報四個問題，實際是 %q", problems)
	}

	// 訊息會印出 job 名稱與權限名稱，6 位以上的連續數字必須遮蔽
	digits := strings.Repeat("7", 12)
	problems = githubTokenWriteProblems(nil, false, []jobPermissions{
		{"job" + digits, nil, false},
		{"other" + digits, map[string]string{"packages-" + digits: "write", "contents": "x" + digits}, true},
	})
	if len(problems) != 3 {
		t.Errorf("沒有宣告、write、不認得的值各一個，必須剛好回報三個問題，實際是 %q", problems)
	}
	for _, problem := range problems {
		if strings.Contains(problem, digits) {
			t.Errorf("失敗訊息不能印出 6 位以上的連續數字：%s", problem)
		}
	}
}

// privateKeyCase 是 TestPrivateKeyReferenceProblems 的一組 workflow 層級文字、各個 job 的內容與預期結果。
type privateKeyCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// workflowTexts 是 workflow 層級 (jobs 以外的部分) 底下所有純量的文字。
	workflowTexts []string
	// jobs 是每個 job 的內容。
	jobs []privateKeyJob
	// wantProblem 是預期的問題裡必須含有的文字；空字串表示預期通過。
	wantProblem string
}

// TestPrivateKeyReferenceProblems 確認只有指定的修正 job 可以引用 App 私鑰的規則：
// 只有修正 job 引用 (含和空字串比較、中括號、大小寫不同、符號前後有空白的寫法) 才通過；
// 別的 secret、名稱只是前綴相同的 secret、說明文字或步驟 id 提到 secrets 這個詞都不算引用；
// 修正 job 以外的 job 引用 (各種寫法，含沒有 ${{ }} 的 if 條件)、workflow 層級 (例如 env) 引用、
// 任何 job 或 workflow 層級整包取用 secrets (toJSON(secrets)、format 的參數、單獨寫、括號包起來、secrets.*、用運算式當索引的動態取用，修正 job 也一樣)、
// 任何 job 寫 secrets: inherit 都不通過。
func TestPrivateKeyReferenceProblems(t *testing.T) {
	// key 是以名稱引用私鑰的寫法。
	const key = "${{ secrets.AUTOFIX_APP_PRIVATE_KEY }}"
	// keyCheck 是確認私鑰不是空字串的寫法，也算以名稱引用。
	const keyCheck = "${{ secrets.AUTOFIX_APP_PRIVATE_KEY != '' }}"
	// autofix 是唯一可以引用私鑰的修正 job 名稱。
	const autofix = "lint-autofix"
	// wantWorkflowNamed 是 workflow 層級以名稱引用私鑰時，說明裡必須出現的文字。
	const wantWorkflowNamed = "workflow 層級 (job 以外的設定，例如 env) 引用了私鑰"
	// wantWorkflowWhole 是 workflow 層級整包或動態取用 secrets 時，說明裡必須出現的文字。
	const wantWorkflowWhole = "workflow 層級 (job 以外的設定，例如 env) 以整包或動態"
	// wantLintNamed 是 job lint 以名稱引用私鑰時，說明裡必須出現的文字。
	const wantLintNamed = "job lint 引用了私鑰"
	// wantLintWhole 是 job lint 整包或動態取用 secrets 時，說明裡必須出現的文字。
	const wantLintWhole = "job lint 以整包或動態"
	// wantAutofixWhole 是修正 job 整包或動態取用 secrets 時，說明裡必須出現的文字。
	const wantAutofixWhole = "job lint-autofix 以整包或動態"
	// wantLintInherit 是 job lint 寫了 secrets: inherit 時，說明裡必須出現的文字。
	const wantLintInherit = "job lint 寫了 secrets: inherit"
	// wantAutofixInherit 是修正 job 寫了 secrets: inherit 時，說明裡必須出現的文字。
	const wantAutofixInherit = "job lint-autofix 寫了 secrets: inherit"

	// job 回傳指定名稱與文字的 job 內容，讓每個案例只寫出名稱與文字
	job := func(name string, texts ...string) privateKeyJob {
		return privateKeyJob{Name: name, Texts: texts}
	}

	cases := []privateKeyCase{
		{"只有修正 job 引用，含和空字串比較", nil, []privateKeyJob{job("lint", "uv run ruff check ."), job(autofix, key, keyCheck, "${{ vars.AUTOFIX_APP_CLIENT_ID }}"), job("test", "uv run pytest")}, ""},
		{"沒有任何 job 引用", nil, []privateKeyJob{job("lint", "ruff"), job(autofix, "ruff format")}, ""},
		{"其他 job 與 workflow 層級只引用別的 secret", []string{"${{ secrets.WORKFLOW_LEVEL }}"}, []privateKeyJob{job("test", "${{ secrets.VITE_API_BASE_URL }}", "${{ secrets['VITE_API_STAGE'] }}"), job(autofix, key)}, ""},
		{"名稱只是前綴相同的 secret 不算", nil, []privateKeyJob{job("test", "${{ secrets.AUTOFIX_APP_PRIVATE_KEY_2 }}", "${{ secrets['AUTOFIX_APP_PRIVATE_KEY_OLD'] }}")}, ""},
		{"說明文字與步驟 id 提到 secrets 這個詞不算", nil, []privateKeyJob{job("lint", "檢查 secrets 是否設定", "缺少 secrets 時請到 Settings 設定", "${{ steps.secrets.outputs.ok }}", "${{ steps.secrets-check.outcome }}", "${{ needs.secrets_job.outputs.ok }}")}, ""},
		{"修正 job 用中括號、大小寫不同與有空白的寫法", nil, []privateKeyJob{job(autofix, "${{ secrets['AUTOFIX_APP_PRIVATE_KEY'] }}", "${{ Secrets.autofix_app_private_key }}", "${{ secrets . AUTOFIX_APP_PRIVATE_KEY }}")}, ""},

		{"其他 job 引用", nil, []privateKeyJob{job("lint", key), job(autofix, key)}, wantLintNamed},
		{"其他 job 與空字串比較也算引用", nil, []privateKeyJob{job("lint", keyCheck), job(autofix, key)}, wantLintNamed},
		{"其他 job 用中括號", nil, []privateKeyJob{job("lint", "${{ secrets['AUTOFIX_APP_PRIVATE_KEY'] }}"), job(autofix, key)}, wantLintNamed},
		{"其他 job 用大小寫不同的寫法", nil, []privateKeyJob{job("lint", "${{ Secrets.autofix_app_private_key }}"), job(autofix, key)}, wantLintNamed},
		{"其他 job 的運算式有空白與換行", nil, []privateKeyJob{job("lint", "${{ secrets .\n  AUTOFIX_APP_PRIVATE_KEY }}"), job(autofix, key)}, wantLintNamed},
		{"其他 job 的中括號前後有空白", nil, []privateKeyJob{job("lint", "${{ secrets [ 'AUTOFIX_APP_PRIVATE_KEY' ] }}"), job(autofix, key)}, wantLintNamed},
		{"其他 job 的 if 條件沒有 ${{ }}", nil, []privateKeyJob{job("lint", "secrets.AUTOFIX_APP_PRIVATE_KEY != ''"), job(autofix, key)}, wantLintNamed},
		{"workflow 層級的 env 引用", []string{key}, []privateKeyJob{job("lint", "ruff"), job(autofix, key)}, wantWorkflowNamed},
		{"workflow 層級用中括號", []string{"${{ secrets['AUTOFIX_APP_PRIVATE_KEY'] }}"}, []privateKeyJob{job(autofix, key)}, wantWorkflowNamed},

		{"workflow 層級整包取用", []string{"${{ toJSON(secrets) }}"}, []privateKeyJob{job(autofix, key)}, wantWorkflowWhole},
		{"其他 job 整包取用 toJSON(secrets)", nil, []privateKeyJob{job("lint", "${{ toJSON(secrets) }}"), job(autofix, key)}, wantLintWhole},
		{"其他 job 的 if 條件沒有 ${{ }} 也抓得到整包取用", nil, []privateKeyJob{job("lint", "toJSON(secrets) != ''"), job(autofix, key)}, wantLintWhole},
		{"修正 job 也不能整包取用", nil, []privateKeyJob{job("lint", "ruff"), job(autofix, key, "${{ toJSON(secrets) }}")}, wantAutofixWhole},
		{"整包取用包在 format 裡當參數", nil, []privateKeyJob{job("lint", "${{ format('{0}', secrets) }}"), job(autofix, key)}, wantLintWhole},
		{"單獨寫 ${{ secrets }}", nil, []privateKeyJob{job("lint", "${{ secrets }}"), job(autofix, key)}, wantLintWhole},
		{"整包取用被括號包起來", nil, []privateKeyJob{job("lint", "${{ toJSON((secrets)) }}"), job(autofix, key)}, wantLintWhole},
		{"整包取用的大小寫不同", nil, []privateKeyJob{job("lint", "${{ toJSON(SECRETS) }}"), job(autofix, key)}, wantLintWhole},
		{"用 secrets.* 取出所有值", nil, []privateKeyJob{job("lint", "${{ join(secrets.*, ',') }}"), job(autofix, key)}, wantLintWhole},
		{"用運算式當索引的動態取用", nil, []privateKeyJob{job("lint", "${{ secrets[format('AUTOFIX_{0}', 'APP_PRIVATE_KEY')] }}"), job(autofix, key)}, wantLintWhole},

		{"其他 job 寫 secrets: inherit", nil, []privateKeyJob{{Name: "lint", Texts: []string{"inherit"}, InheritsSecrets: true}, job(autofix, key)}, wantLintInherit},
		{"修正 job 也不能寫 secrets: inherit", nil, []privateKeyJob{job("lint", "ruff"), {Name: autofix, Texts: []string{key}, InheritsSecrets: true}}, wantAutofixInherit},
	}
	for _, c := range cases {
		expectProblem(t, c.name, privateKeyReferenceProblems(c.workflowTexts, c.jobs, autofix), c.wantProblem)
	}

	// 同時有多個毛病時每一個都要回報，不多報：workflow 層級的引用與整包取用 (2 個)、lint 的引用、整包取用與 secrets: inherit (3 個)
	whole := "${{ toJSON(secrets) }}"
	problems := privateKeyReferenceProblems([]string{key, whole}, []privateKeyJob{{Name: "lint", Texts: []string{key, whole}, InheritsSecrets: true}, job(autofix, key)}, autofix)
	if len(problems) != 5 {
		t.Errorf("兩處毛病加三處毛病，必須剛好回報五個問題，實際是 %q", problems)
	}

	// 訊息會印出 job 名稱，6 位以上的連續數字必須遮蔽
	digits := strings.Repeat("7", 12)
	problems = privateKeyReferenceProblems(nil, []privateKeyJob{{Name: "job" + digits, Texts: []string{key, whole}, InheritsSecrets: true}, job("autofix"+digits, key)}, "autofix"+digits)
	if len(problems) != 3 {
		t.Errorf("引用、整包取用與 secrets: inherit 各一個，必須剛好回報三個問題，實際是 %q", problems)
	}
	for _, problem := range problems {
		if strings.Contains(problem, digits) {
			t.Errorf("失敗訊息不能印出 6 位以上的連續數字：%s", problem)
		}
	}
}

// TestPrivateKeyAccess 確認取用私鑰的方式的判斷：
// 以名稱引用 (secrets.NAME、secrets['NAME']，名稱與 context 不分大小寫、符號前後可有空白、可以是省略 ${{ }} 的 if 條件) 是 named；
// 整包取用 (toJSON(secrets)、單獨寫 secrets、secrets.*) 與用運算式當索引的動態取用是 opaque；
// 別的 secret、名稱只是前綴相同的 secret、說明文字提到 secrets 這個詞都不算；jobReadsPrivateKey 是 named 或 opaque 其中之一。
func TestPrivateKeyAccess(t *testing.T) {
	// key 是以名稱引用私鑰的標準寫法。
	const key = "${{ secrets.AUTOFIX_APP_PRIVATE_KEY }}"
	cases := []struct {
		// name 是案例名稱，只用在失敗訊息。
		name string
		// texts 是要檢查的文字。
		texts []string
		// wantNamed 是預期有沒有以名稱引用私鑰。
		wantNamed bool
		// wantOpaque 是預期有沒有以整包或動態的方式取用。
		wantOpaque bool
	}{
		{"沒有任何文字", nil, false, false},
		{"以名稱引用", []string{key}, true, false},
		{"與空字串比較", []string{"${{ secrets.AUTOFIX_APP_PRIVATE_KEY != '' }}"}, true, false},
		{"中括號", []string{"${{ secrets['AUTOFIX_APP_PRIVATE_KEY'] }}"}, true, false},
		{"大小寫不同", []string{"${{ SECRETS.autofix_app_private_key }}"}, true, false},
		{"點的前後有空白與換行", []string{"${{ secrets\n  .\n  AUTOFIX_APP_PRIVATE_KEY }}"}, true, false},
		{"中括號的前後有空白", []string{"${{ secrets [ 'AUTOFIX_APP_PRIVATE_KEY' ] }}"}, true, false},
		{"省略 ${{ }} 的 if 條件", []string{"secrets.AUTOFIX_APP_PRIVATE_KEY != ''"}, true, false},
		{"多段文字只有第二段引用", []string{"echo hi", key}, true, false},
		{"別的 secret", []string{"${{ secrets.OTHER }}", "${{ secrets['OTHER'] }}"}, false, false},
		{"名稱只是前綴相同的 secret", []string{"${{ secrets.AUTOFIX_APP_PRIVATE_KEY_2 }}"}, false, false},
		{"說明文字提到 secrets 這個詞", []string{"檢查 secrets 是否設定"}, false, false},
		{"toJSON(secrets)", []string{"${{ toJSON(secrets) }}"}, false, true},
		{"單獨寫 secrets", []string{"${{ secrets }}"}, false, true},
		{"secrets.*", []string{"${{ join(secrets.*, ',') }}"}, false, true},
		{"用運算式當索引", []string{"${{ secrets[inputs.name] }}"}, false, true},
		{"名稱與整包取用都有", []string{key, "${{ toJSON(secrets) }}"}, true, true},
	}
	for _, c := range cases {
		named, opaque := privateKeyAccess(c.texts)
		if named != c.wantNamed || opaque != c.wantOpaque {
			t.Errorf("案例「%s」：預期 (以名稱引用 %v、整包或動態 %v)，實際是 (%v、%v)", c.name, c.wantNamed, c.wantOpaque, named, opaque)
		}
		if got, want := jobReadsPrivateKey(c.texts), c.wantNamed || c.wantOpaque; got != want {
			t.Errorf("案例「%s」：jobReadsPrivateKey 預期 %v，實際是 %v", c.name, want, got)
		}
	}
}
