package workflows

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
	"gopkg.in/yaml.v3"
)

// 這個檔案放各 workflow 測試共用的輔助函式，命名不帶特定 workflow，
// Backend CI／CD、Backend Go CI、Infra CI、Deploy Test 與 Web CD 的測試檔都從這裡取用。
// CI workflow 的結構看守規則 (誰能寫入、checkout 與 uv、自動修正、第三方 action 固定、映像建置)
// 依主題拆到同資料夾的 *_rules_test.go，這裡只留被多個主題共用的解析、讀取與遮蔽函式，
// 以及 CD／部署 workflow 測試用的輔助函式。

// headSHAExpression 是 workflow_run 觸發時「Backend CI 或 Web CI 驗證過的那個 commit」的運算式。
const headSHAExpression = "${{ github.event.workflow_run.head_sha }}"

// mainPushSourceClauses 是 workflow_run 觸發的 CD workflow，每個 job 的 if 都必須有的四個條件：
// 觸發端的 CI 成功、由 push 觸發、來自本 repo (不是 fork)、分支是 main。
var mainPushSourceClauses = []string{
	"github.event.workflow_run.conclusion == 'success'",
	"github.event.workflow_run.event == 'push'",
	"github.event.workflow_run.head_repository.full_name == github.repository",
	"github.event.workflow_run.head_branch == 'main'",
}

// statusFunctions 是會改變 job「前面的 job 失敗就不執行」預設行為的狀態函式；
// 部署與發版的 job 不能使用它們，否則前一個 job 失敗後仍可能繼續往下跑。
var statusFunctions = []string{"always()", "failure()", "cancelled()"}

// shellBoundaries 是 shell 裡分隔兩個指令的符號；切出指令時，這些符號本身也是一個 token。
var shellBoundaries = []string{";", ")", "$(", "&&", "||", "|"}

// shellLeadingKeywords 是可能出現在指令最前面的 shell 關鍵字，切出指令時會先去掉，才能看到真正執行的程式。
var shellLeadingKeywords = []string{"if", "!", "then", "else", "elif", "fi", "while", "do", "done", "{", "}"}

// secretReference 比對運算式裡的 secrets.<名稱>，第一個括號是名稱。
var secretReference = regexp.MustCompile(`secrets\.([A-Za-z0-9_]+)`)

// varReference 比對運算式裡的 vars.<名稱>，第一個括號是名稱。
var varReference = regexp.MustCompile(`\bvars\.([A-Za-z0-9_]+)`)

// shellVariable 比對單純的 shell 變數參照 ($NAME 或 ${NAME})，第一個括號是變數名稱。
var shellVariable = regexp.MustCompile(`^\$\{?([A-Za-z_][A-Za-z0-9_]*)\}?$`)

// longDigitRun 比對 6 位以上的連續數字：AWS 帳號 ID 是 12 位數字，ECR 網址的開頭與 IAM ARN 的帳號欄位也是它。
var longDigitRun = regexp.MustCompile(`[0-9]{6,}`)

// redactDigits 把文字裡 6 位以上的連續數字換成 <連續數字>。
// 失敗訊息可能印出 workflow 裡的 ARN、網址或整段指令，CI 的 log 是公開的，
// 萬一裡面真的寫了帳號 ID，訊息不能把它印出來，所以印出這類內容之前都要先經過這個函式。
func redactDigits(text string) string {
	return longDigitRun.ReplaceAllString(text, "<連續數字>")
}

// redactAll 對清單的每一項套用 redactDigits，回傳新的清單，不改動原本的清單。
func redactAll(values []string) []string {
	redacted := make([]string, 0, len(values))
	for _, value := range values {
		redacted = append(redacted, redactDigits(value))
	}
	return redacted
}

// redactCommand 把一個指令 (token 清單) 以 %q 的樣子轉成文字，並遮蔽其中 6 位以上的連續數字，回傳的文字用 %s 印出。
func redactCommand(command []string) string {
	return redactDigits(fmt.Sprintf("%q", command))
}

// redactCommands 把多個指令以 %q 的樣子轉成文字，並遮蔽其中 6 位以上的連續數字，回傳的文字用 %s 印出。
func redactCommands(commands [][]string) string {
	return redactDigits(fmt.Sprintf("%q", commands))
}

// stepView 是 job 裡一個步驟解析後的樣子。
type stepView struct {
	// Index 是步驟在 job 裡的位置，從 0 開始。
	Index int
	// Name 是步驟的 name，沒有寫時是空字串。
	Name string
	// ID 是步驟的 id，沒有寫時是空字串。
	ID string
	// If 是步驟的 if 條件原文，沒有寫時是空字串 (步驟一律執行，除非前面的步驟失敗)。
	If string
	// Uses 是步驟呼叫的 action (uses)，不是 action 步驟時是空字串。
	Uses string
	// Run 是步驟的 shell 指令 (run)，不是指令步驟時是空字串。
	Run string
	// With 是步驟 with 底下的輸入，沒有寫時是空的 map。
	With map[string]string
	// Env 是步驟 env 底下的環境變數，沒有寫時是空的 map。
	Env map[string]string
	// ContinueOnError 是步驟的 continue-on-error 原文，沒有寫時是空字串。
	ContinueOnError string
	// WorkingDirectory 是步驟的 working-directory，沒有寫時是空字串 (在 repo 根目錄執行)。
	WorkingDirectory string
	// Shell 是步驟自己寫的 shell，沒有寫時是空字串 (沿用 job 或 workflow 層級 defaults.run.shell，兩邊都沒寫就用 GitHub 的預設 bash -e {0})；
	// 步驟實際生效的 shell 要經過 effectiveShell 才知道。
	Shell string
}

// cloudFormationDeploy 是 job 裡的一個 aws cloudformation deploy 指令，連同它所在的步驟。
type cloudFormationDeploy struct {
	// Step 是指令所在的步驟。
	Step stepView
	// Tokens 是指令的 token，第一個是 aws。
	Tokens []string
	// StepCommands 是同一個步驟裡的所有指令，用來找出產生參數檔複本的 jq 指令。
	StepCommands [][]string
}

// loadWorkflowFile 載入 .github/workflows 底下的一份 workflow，失敗時讓測試立刻失敗。
func loadWorkflowFile(t *testing.T, fileName string) *contract.Workflow {
	t.Helper()
	path, err := contract.RepoPath(WorkflowsDir, fileName)
	if err != nil {
		t.Fatalf("找不到 %s 的位置：%v", fileName, err)
	}
	workflow, err := contract.LoadWorkflow(path)
	if err != nil {
		t.Fatalf("載入 %s 失敗：%v", fileName, err)
	}
	return workflow
}

// mustJob 取出指定名稱的 job 節點，找不到時讓測試立刻失敗。
func mustJob(t *testing.T, workflow *contract.Workflow, name string) *yaml.Node {
	t.Helper()
	job, ok := workflow.Job(name)
	if !ok {
		t.Fatalf("%s 沒有名為 %s 的 job", workflow.Path, name)
	}
	return job
}

// scalarText 取出純量節點的文字；節點是 nil 或不是純量時回傳 ("", false)。
func scalarText(node *yaml.Node) (string, bool) {
	if node == nil || node.Kind != yaml.ScalarNode {
		return "", false
	}
	return node.Value, true
}

// textAt 沿著 path 一層一層往下找，回傳最後那個純量的文字；找不到或最後不是純量時回傳 ("", false)。
func textAt(node *yaml.Node, path ...string) (string, bool) {
	found, ok := contract.Lookup(node, path...)
	if !ok {
		return "", false
	}
	return scalarText(found)
}

// mappingKeys 回傳 mapping 節點所有的鍵，順序和檔案裡寫的相同；節點是 nil 或不是 mapping 時回傳 nil。
func mappingKeys(node *yaml.Node) []string {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	keys := make([]string, 0, len(node.Content)/2)
	for i := 0; i+1 < len(node.Content); i += 2 {
		keys = append(keys, node.Content[i].Value)
	}
	return keys
}

// stringMap 把「值都是純量」的 mapping 節點轉成 map；節點是 nil 時回傳空的 map，
// 節點不是 mapping 或有值不是純量時讓測試立刻失敗。where 只用在失敗訊息。
func stringMap(t *testing.T, node *yaml.Node, where string) map[string]string {
	t.Helper()
	result := map[string]string{}
	if node == nil {
		return result
	}
	if node.Kind != yaml.MappingNode {
		t.Fatalf("%s 必須是 mapping (第 %d 行)", where, node.Line)
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		value, ok := scalarText(node.Content[i+1])
		if !ok {
			t.Fatalf("%s 的 %s 必須是單純的文字 (第 %d 行)", where, node.Content[i].Value, node.Content[i+1].Line)
		}
		result[node.Content[i].Value] = value
	}
	return result
}

// stringList 把「項目都是純量」的清單節點轉成字串清單；節點不是清單或有項目不是純量時讓測試立刻失敗。
// where 只用在失敗訊息。
func stringList(t *testing.T, node *yaml.Node, where string) []string {
	t.Helper()
	if node == nil || node.Kind != yaml.SequenceNode {
		t.Fatalf("%s 必須是清單", where)
	}
	items := make([]string, 0, len(node.Content))
	for _, item := range node.Content {
		value, ok := scalarText(item)
		if !ok {
			t.Fatalf("%s 的項目必須是單純的文字 (第 %d 行)", where, item.Line)
		}
		items = append(items, value)
	}
	return items
}

// permissionsOf 回傳 workflow 或 job 的 permissions 設定。
// 沒有 permissions 鍵時 present 為 false；有的話 grants 是「權限名稱 -> 值」，permissions: {} 回傳空的 map。
// permissions 寫成字串 (例如 read-all) 時讓測試立刻失敗，因為本專案一律逐項列出權限。
func permissionsOf(t *testing.T, node *yaml.Node, where string) (grants map[string]string, present bool) {
	t.Helper()
	found, ok := contract.Lookup(node, "permissions")
	if !ok {
		return nil, false
	}
	if found.Kind != yaml.MappingNode {
		t.Fatalf("%s 的 permissions 必須逐項列出權限 (mapping)，不接受 read-all 這類簡寫 (第 %d 行)", where, found.Line)
	}
	return stringMap(t, found, where+" 的 permissions"), true
}

// jobSteps 解析 job 的 steps 清單；沒有 steps 或步驟的欄位型別不對時讓測試立刻失敗。
func jobSteps(t *testing.T, job *yaml.Node, jobName string) []stepView {
	t.Helper()
	stepsNode, ok := contract.Lookup(job, "steps")
	if !ok || stepsNode.Kind != yaml.SequenceNode {
		t.Fatalf("job %s 沒有 steps 清單", jobName)
	}
	steps := make([]stepView, 0, len(stepsNode.Content))
	for index, node := range stepsNode.Content {
		where := fmt.Sprintf("job %s 的第 %d 個步驟", jobName, index+1)
		withNode, _ := contract.Lookup(node, "with")
		envNode, _ := contract.Lookup(node, "env")

		step := stepView{
			Index: index,
			With:  stringMap(t, withNode, where+" 的 with"),
			Env:   stringMap(t, envNode, where+" 的 env"),
		}
		step.Name, _ = textAt(node, "name")
		step.ID, _ = textAt(node, "id")
		step.If, _ = textAt(node, "if")
		step.Uses, _ = textAt(node, "uses")
		step.Run, _ = textAt(node, "run")
		step.ContinueOnError, _ = textAt(node, "continue-on-error")
		step.WorkingDirectory, _ = textAt(node, "working-directory")
		step.Shell, _ = textAt(node, "shell")
		steps = append(steps, step)
	}
	return steps
}

// findStep 回傳第一個符合條件的步驟；找不到時第二個回傳值是 false。
func findStep(steps []stepView, match func(stepView) bool) (stepView, bool) {
	for _, step := range steps {
		if match(step) {
			return step, true
		}
	}
	return stepView{}, false
}

// conditionClauses 把 if 條件以 && 切成一段一段，每段去掉前後空白並把連續的空白壓成一個空格。
// 外層若包著 ${{ }} 會先去掉。
func conditionClauses(expression string) []string {
	expression = strings.TrimSpace(expression)
	expression = strings.TrimSuffix(strings.TrimPrefix(expression, "${{"), "}}")
	parts := strings.Split(expression, "&&")
	clauses := make([]string, 0, len(parts))
	for _, part := range parts {
		clause := strings.Join(strings.Fields(part), " ")
		if clause != "" {
			clauses = append(clauses, clause)
		}
	}
	return clauses
}

// requireMainPushConditions 確認 job 的 if 是以 && 串起來、且包含四個來源條件 (見 mainPushSourceClauses)，
// 並且沒有 || 或會改變預設行為的狀態函式。
func requireMainPushConditions(t *testing.T, workflow *contract.Workflow, jobName string) {
	t.Helper()
	job := mustJob(t, workflow, jobName)
	expression, ok := textAt(job, "if")
	if !ok {
		t.Errorf("job %s 沒有 if 條件，fork 的 pull request 或非 main 的 run 也會執行它", jobName)
		return
	}
	if strings.Contains(expression, "||") {
		t.Errorf("job %s 的 if 含有 ||，來源條件必須全部成立才能執行：%s", jobName, expression)
	}
	clauses := conditionClauses(expression)
	for _, want := range mainPushSourceClauses {
		if !slices.Contains(clauses, want) {
			t.Errorf("job %s 的 if 缺少條件 %q，實際的條件是 %q", jobName, want, clauses)
		}
	}
	for _, function := range statusFunctions {
		if strings.Contains(expression, function) {
			t.Errorf("job %s 的 if 使用了 %s，前一個 job 失敗時它仍可能執行", jobName, function)
		}
	}
}

// requireMainCommitVerified 確認 job 的前兩個步驟是「checkout 觸發的 commit」與「確認它位於 origin/main」：
// checkout 取 workflow_run.head_sha，確認步驟先取得 origin/main，再以 git merge-base --is-ancestor 檢查，
// 檢查失敗時步驟會失敗 (沒有 || true 之類的放行寫法)。
// forbidCredentials 為 true 時，checkout 還必須設 persist-credentials: false；
// 需要用保存的憑證把 tag 推回 GitHub 的 job (例如 release) 傳 false。
func requireMainCommitVerified(t *testing.T, jobName string, steps []stepView, forbidCredentials bool) {
	t.Helper()
	if len(steps) < 2 {
		t.Fatalf("job %s 至少要有 checkout 與確認 main 兩個步驟，實際只有 %d 個", jobName, len(steps))
	}
	checkout, verify := steps[0], steps[1]

	if !strings.HasPrefix(checkout.Uses, "actions/checkout@") {
		t.Errorf("job %s 的第一個步驟必須是 actions/checkout，實際是 %q", jobName, checkout.Uses)
	}
	if checkout.With["ref"] != headSHAExpression {
		t.Errorf("job %s 的 checkout 必須取 %s，實際是 %q", jobName, headSHAExpression, checkout.With["ref"])
	}
	if checkout.With["fetch-depth"] != "0" {
		t.Errorf("job %s 的 checkout 必須取得完整歷史 (fetch-depth: 0)，才能判斷 commit 是否在 main，實際是 %q", jobName, checkout.With["fetch-depth"])
	}
	if forbidCredentials && checkout.With["persist-credentials"] != "false" {
		t.Errorf("job %s 的 checkout 必須設 persist-credentials: false，實際是 %q", jobName, checkout.With["persist-credentials"])
	}
	if checkout.ContinueOnError != "" || verify.ContinueOnError != "" {
		t.Errorf("job %s 的 checkout 與確認 main 的步驟不能設 continue-on-error", jobName)
	}

	if verify.Env["HEAD_SHA"] != headSHAExpression {
		t.Errorf("job %s 確認 main 的步驟必須以 env 傳入 HEAD_SHA=%s，實際是 %q", jobName, headSHAExpression, verify.Env["HEAD_SHA"])
	}
	fetches := findCommands(verify.Run, "git", "fetch")
	if len(fetches) != 1 || !slices.Contains(fetches[0], "origin") || !slices.ContainsFunc(fetches[0], func(token string) bool {
		return strings.Contains(token, "refs/heads/main")
	}) {
		t.Errorf("job %s 確認 main 的步驟必須先以 git fetch 取得 origin 的 main，實際的 git fetch 指令是 %q", jobName, fetches)
	}
	ancestors := findCommands(verify.Run, "git", "merge-base", "--is-ancestor")
	if len(ancestors) != 1 || len(ancestors[0]) < 5 || ancestors[0][3] != "$HEAD_SHA" || ancestors[0][4] != "origin/main" {
		t.Errorf("job %s 確認 main 的步驟必須執行 git merge-base --is-ancestor \"$HEAD_SHA\" origin/main，實際是 %q", jobName, ancestors)
	}
	if fetchIndex, ancestorIndex := commandIndex(verify.Run, "git", "fetch"), commandIndex(verify.Run, "git", "merge-base"); fetchIndex < 0 || ancestorIndex < 0 || fetchIndex > ancestorIndex {
		t.Errorf("job %s 必須先 git fetch 再 git merge-base (fetch 位置 %d，merge-base 位置 %d)", jobName, fetchIndex, ancestorIndex)
	}
	if commandIndex(verify.Run, "true") >= 0 || commandIndex(verify.Run, ":") >= 0 {
		t.Errorf("job %s 確認 main 的步驟不能以 || true 之類的寫法放行", jobName)
	}
	if commandIndex(verify.Run, "exit", "1") < 0 {
		t.Errorf("job %s 確認 main 的步驟在 commit 不在 main 時必須 exit 1", jobName)
	}
}

// shellTokens 把一行 shell 指令切成 token：以空白分隔，單引號與雙引號內的內容算同一個 token (引號本身不留)，
// 引號外的 ;、)、$(、&&、||、| 各自獨立成一個 token。這個切法只為了檢查本專案自己寫的指令，不是完整的 shell 剖析，
// 不處理跳脫字元、heredoc 與引號內的 $(...)。
func shellTokens(line string) []string {
	var tokens []string
	var current strings.Builder
	inToken := false
	var quote rune
	flush := func() {
		if inToken {
			tokens = append(tokens, current.String())
			current.Reset()
			inToken = false
		}
	}

	runes := []rune(line)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		next := rune(0)
		if i+1 < len(runes) {
			next = runes[i+1]
		}
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				current.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
			inToken = true
		case r == ' ' || r == '\t':
			flush()
		case r == ';' || r == ')':
			flush()
			tokens = append(tokens, string(r))
		case r == '$' && next == '(':
			flush()
			tokens = append(tokens, "$(")
			i++
		case r == '&' && next == '&':
			flush()
			tokens = append(tokens, "&&")
			i++
		case r == '|' && next == '|':
			flush()
			tokens = append(tokens, "||")
			i++
		case r == '|':
			flush()
			tokens = append(tokens, "|")
		default:
			current.WriteRune(r)
			inToken = true
		}
	}
	flush()
	return tokens
}

// shellCommands 把一段 run 的內容切成一個個指令，每個指令是一串 token。
// 行尾反斜線接續的行會先接成一行；空白行與 # 開頭的註解行略過；
// 以 ;、)、$(、&&、||、| 為界切開，並去掉指令最前面的 if、! 等關鍵字，所以 if ! grep -q x f 切出來的指令是 grep -q x f。
func shellCommands(run string) [][]string {
	joined := strings.ReplaceAll(run, "\\\n", " ")
	var commands [][]string
	for _, line := range strings.Split(joined, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		var current []string
		finish := func() {
			for len(current) > 0 && slices.Contains(shellLeadingKeywords, current[0]) {
				current = current[1:]
			}
			if len(current) > 0 {
				commands = append(commands, current)
			}
			current = nil
		}
		for _, token := range shellTokens(trimmed) {
			if slices.Contains(shellBoundaries, token) {
				finish()
				continue
			}
			current = append(current, token)
		}
		finish()
	}
	return commands
}

// findCommands 回傳 run 裡所有「以 words 開頭」的指令，例如 findCommands(run, "aws", "ecr", "describe-images")。
func findCommands(run string, words ...string) [][]string {
	var found [][]string
	for _, command := range shellCommands(run) {
		if len(command) >= len(words) && slices.Equal(command[:len(words)], words) {
			found = append(found, command)
		}
	}
	return found
}

// commandIndex 回傳第一個以 words 開頭的指令在 shellCommands(run) 裡的位置，用來比較兩個指令的先後；找不到回傳 -1。
func commandIndex(run string, words ...string) int {
	for index, command := range shellCommands(run) {
		if len(command) >= len(words) && slices.Equal(command[:len(words)], words) {
			return index
		}
	}
	return -1
}

// commandIndexAfter 回傳 shellCommands(run) 裡位置在 after 之後 (不含 after 本身)、第一個以 words 開頭的指令的位置，
// 用來找出某個指令之後緊接著的檢查或 exit；找不到回傳 -1。
func commandIndexAfter(run string, after int, words ...string) int {
	for index, command := range shellCommands(run) {
		if index > after && len(command) >= len(words) && slices.Equal(command[:len(words)], words) {
			return index
		}
	}
	return -1
}

// shellAssignmentValue 回傳 run 裡第一個「單獨一個指令的變數指定」NAME=值 的值 (引號內的內容算同一個 token，引號本身不留)，
// 例如 STACK_PATTERN='^(prod-...)$' 會回傳 ^(prod-...)$；找不到時第二個回傳值是 false。
// 這個切法和 shellCommands 相同，不處理變數展開，只用來取出 workflow 裡寫死的字串。
func shellAssignmentValue(run, name string) (string, bool) {
	for _, command := range shellCommands(run) {
		if len(command) > 0 {
			if value, found := strings.CutPrefix(command[0], name+"="); found {
				return value, true
			}
		}
	}
	return "", false
}

// flagValues 回傳指令中某個選項後面的值：從選項的下一個 token 開始，到下一個以 - 開頭的 token (下一個選項) 之前。
// 指令沒有這個選項時 found 為 false。
func flagValues(command []string, flag string) (values []string, found bool) {
	index := slices.Index(command, flag)
	if index < 0 {
		return nil, false
	}
	for _, token := range command[index+1:] {
		if strings.HasPrefix(token, "-") {
			break
		}
		values = append(values, token)
	}
	return values, true
}

// goTestCommandProblem 檢查 CI 的 go test 指令 (token 切片，含開頭的 go 與 test) 是否逐字等於 go test -race -count=1 <套件…>；
// packages 是預期的套件，一個一個依序列出 (例如根套件 "." 與 "./platform")，指令裡的套件必須和它們完全一樣、順序也相同。
// 符合時回傳空字串，不符合時回傳白話的說明 (含實際的指令與預期的指令)；實際的指令先經過 redactDigits 遮蔽 6 位以上的連續數字，因為說明會印在公開的 CI log 上。
// 一定要逐字比對，不能只確認有 -race：多加 -run、-short 之類的選項，或多列、少列套件，
// 都可能讓測試被篩掉、一個都不執行，CI 卻仍然顯示成功，看起來有檢查、其實什麼都沒檢查。
// -count=1 是必備的：Go 判斷能不能沿用上次的測試結果時，不會重新檢查模組以外的檔案，
// 而契約測試讀的模板、參數檔與 workflow 都在模組之外；CI 以 setup-go 還原快取時，只改模板可能直接顯示 (cached) 的成功結果，新模板沒有真的被檢查。
// -count=2 或其他寫法也不接受 (只認 -count=1)；選項的順序不同也不接受，這樣各 CI 的寫法才會一致。
func goTestCommandProblem(command []string, packages ...string) string {
	// want 是預期的完整指令：go test -race -count=1 後面依序接預期的套件
	want := expectedGoTestTokens(packages...)
	if slices.Equal(command, want) {
		return ""
	}
	return fmt.Sprintf("go test 指令必須逐字等於 %q，實際是 %q：少了 -count=1 會讓 Go 沿用上次的測試結果，多加 -run、-short 等選項，或多列、少列、換順序套件，都可能讓測試被篩掉、一個都不執行，CI 卻仍然顯示成功", strings.Join(want, " "), redactDigits(strings.Join(command, " ")))
}

// expectedGoTestTokens 回傳 CI 的 go test 指令預期的 token：go test -race -count=1 後面依序接 packages (預期的套件，一個一個列出)。
// 比對指令的 token (goTestCommandProblem) 與比對步驟的 run 全文 (goTestStepProblems) 都以它為準，兩邊的預期不會各寫一份而漸漸不一致。
func expectedGoTestTokens(packages ...string) []string {
	return append([]string{"go", "test", "-race", "-count=1"}, packages...)
}

// normalizeRun 把步驟的 run 整理成方便逐字比對的樣子，接續的規則和 bash 相同：
// 行尾反斜線接續的行先接回一行，反斜線與換行直接刪除、不補空格，所以續行要靠下一行的縮排或上一行尾端的空白，才會和前一個參數隔開。
// 例如 go test -race -count=1 .\ 接上下一行的 ./platform，bash 收到的是 ../platform，不是 . 與 ./platform 兩個參數。
// 接回後再逐行處理：每一行去掉前後空白，只把空格與 tab 當成分隔、壓成一個空格 (不把不換行空格等其他空白字元當成分隔)，空白行丟掉，最後以換行把各行接起來。
// 所以單行的指令與用反斜線分成好幾行的同一個指令整理出來相同，而 run 裡真的有另一行 (另一個指令或註解) 時，整理出來還是多行，不會被壓成同一行。
// 反斜線後面還有空白不算接續 (shell 也不把它當接續)，不會被接起來。
func normalizeRun(run string) string {
	// lines 是整理後留下的每一行
	var lines []string
	for _, line := range strings.Split(strings.ReplaceAll(run, "\\\n", ""), "\n") {
		// fields 是這一行依空格與 tab 切開的各段，不把其他空白字元 (例如不換行空格) 當成分隔
		if fields := strings.FieldsFunc(line, func(r rune) bool { return r == ' ' || r == '\t' }); len(fields) > 0 {
			lines = append(lines, strings.Join(fields, " "))
		}
	}
	return strings.Join(lines, "\n")
}

// exactRunProblem 檢查步驟的 run 是否逐字等於 expected (整理方式見 normalizeRun)；不需要 *testing.T，方便用表格測試涵蓋接受與拒絕的例子。
// expected 必須是單行的指令，例如 go test -race -count=1 . ./platform 或 cfn-lint infra/platform/*.yaml；
// 符合時回傳空字串，不符合時回傳白話的說明 (含預期與實際的內容，實際的內容會遮蔽 6 位以上的連續數字)。
// 為什麼不能只比對從 run 抽出的指令：那樣看不到指令周圍的 shell 控制流程。
// 在指令前加 exit 0 或 set +e、在後面加 || true 或 ; true、多一行其他指令，指令數量、參數、工作目錄與 if、continue-on-error 的檢查都照樣通過，
// 但檢查沒有真的執行，或執行了卻沒有決定步驟的結果，CI 仍然顯示成功，CD 照樣部署。
func exactRunProblem(run, expected string) string {
	// actual 是整理後的 run
	actual := normalizeRun(run)
	if actual == expected {
		return ""
	}
	return fmt.Sprintf("步驟的 run 必須只有一個指令，逐字等於 %q (行尾反斜線接續的行接回一行、去掉前後空白之後比對)，實際是 %q：指令前面加 exit 0 或 set +e、後面加 || true 或 ; true，或多一行其他指令，都會讓檢查沒有真的執行、或沒有決定步驟的結果，CI 仍然顯示成功，CD 照樣部署", expected, redactDigits(actual))
}

// stepRunProblem 檢查 step 的 run 是否逐字等於 expected (見 exactRunProblem)；符合時回傳空字串，不符合時回傳說明，開頭指出是第幾個步驟、步驟名稱是什麼。
func stepRunProblem(step stepView, expected string) string {
	problem := exactRunProblem(step.Run, expected)
	if problem == "" {
		return ""
	}
	return fmt.Sprintf("第 %d 個步驟 (%s)：%s", step.Index+1, redactDigits(step.Name), problem)
}

// requireExactRun 確認 step 的 run 逐字等於 expected (見 exactRunProblem)；不符合時讓測試失敗並顯示 stepRunProblem 的說明。
// Platform CI 與 Backend CI 的 cfn-lint 步驟用它確認 run 裡只有那一個 cfn-lint 指令。
func requireExactRun(t *testing.T, step stepView, expected string) {
	t.Helper()
	if problem := stepRunProblem(step, expected); problem != "" {
		t.Error(problem)
	}
}

// goTestInvocation 是 job 裡的一個 go test 指令，連同它所在的步驟。
type goTestInvocation struct {
	// Step 是指令所在的步驟，用來檢查它的工作目錄與它排在安裝 Go 之前還是之後。
	Step stepView
	// Command 是指令的 token，第一個是 go、第二個是 test。
	Command []string
}

// collectGoTestCommands 收集一個 job 所有步驟裡的 go test 指令 (依步驟的順序，同一個步驟裡的指令也依出現的順序)，連同各自所在的步驟；一個都沒有時回傳空清單。
// 不能只看第一個含 go test 的步驟：job 裡若另外多了一個 go test (例如排在後面、帶了 -run 篩選或測別的套件)，
// 只看第一個步驟就看不到它，多出來的指令沒有被任何檢查看守。
func collectGoTestCommands(steps []stepView) []goTestInvocation {
	var invocations []goTestInvocation
	for _, step := range steps {
		for _, command := range findCommands(step.Run, "go", "test") {
			invocations = append(invocations, goTestInvocation{Step: step, Command: command})
		}
	}
	return invocations
}

// requireSingleGoTest 確認一個 job 所有步驟 (steps) 合起來剛好只有一個 go test 指令，回傳它連同所在的步驟；
// 沒有或超過一個時讓測試立刻失敗，訊息列出每一個 go test 所在的步驟與指令。jobName 只用在失敗訊息。
// 剛好一個才能讓逐字比對 (requireExactGoTestStep) 涵蓋這個 job 所有的測試。
func requireSingleGoTest(t *testing.T, jobName string, steps []stepView) goTestInvocation {
	t.Helper()
	invocations := collectGoTestCommands(steps)
	if len(invocations) != 1 {
		found := make([]string, 0, len(invocations))
		for _, invocation := range invocations {
			found = append(found, fmt.Sprintf("第 %d 個步驟 (%s) 的 %s", invocation.Step.Index+1, invocation.Step.Name, strings.Join(invocation.Command, " ")))
		}
		t.Fatalf("job %s 的所有步驟合起來必須剛好有一個 go test 指令，實際有 %d 個：%s", jobName, len(invocations), redactDigits(strings.Join(found, "；")))
	}
	return invocations[0]
}

// goTestStepProblems 檢查 job 裡那個 go test 步驟 (requireSingleGoTest 的回傳值)，回傳所有問題 (沒有問題時是空清單)；不需要 *testing.T，方便用表格測試涵蓋通過與不通過的例子。
// 先確認指令本身逐字等於 go test -race -count=1 <套件…> (goTestCommandProblem)，再確認所在步驟的 run 去掉前後空白、把反斜線續行接回一行之後也逐字等於它 (stepRunProblem)：
// 指令本身對，不代表整個步驟就對，指令前加 exit 0、後面加 || true 或 ; true、多一行其他指令時，指令本身仍然是對的，只有檢查 run 全文才抓得到。
// 指令本身就不符時只回報指令的問題：run 一定也不符，再回報一次只是重複同一件事。
// packages 是預期的套件 (依序列出，見 goTestCommandProblem)。
func goTestStepProblems(goTest goTestInvocation, packages ...string) []string {
	if problem := goTestCommandProblem(goTest.Command, packages...); problem != "" {
		return []string{problem}
	}
	if problem := stepRunProblem(goTest.Step, strings.Join(expectedGoTestTokens(packages...), " ")); problem != "" {
		return []string{problem}
	}
	return nil
}

// requireExactGoTestStep 確認 job 裡那個 go test 步驟的指令與 run 全文都逐字等於 go test -race -count=1 <套件…> (見 goTestStepProblems)；
// 不符合時讓測試失敗，每個問題一則訊息。goTest 是 requireSingleGoTest 的回傳值，packages 是預期的套件 (依序列出)。
// Backend CI、Backend Go CI、Platform CI 與 Infra CI 共用這個檢查。
func requireExactGoTestStep(t *testing.T, goTest goTestInvocation, packages ...string) {
	t.Helper()
	for _, problem := range goTestStepProblems(goTest, packages...) {
		t.Error(problem)
	}
}

// goFlagsName 是 Go 會當成額外參數讀取的環境變數名稱。
// Go 只認大小寫完全相同的 GOFLAGS，檢查時為求保險不分大小寫 (見 isGoFlagsName 與 runMentionsGoFlags)，寧可多擋一個不會生效的寫法，也不要漏掉。
const goFlagsName = "GOFLAGS"

// goFlagsExplanation 是 GOFLAGS 相關問題訊息共用的白話說明：為什麼 go test 的指令與 run 全文都逐字比對過了，還要另外看守 GOFLAGS。
const goFlagsExplanation = "Go 會把環境變數 GOFLAGS 當成額外的參數 (例如 -run=^$ 會讓一個測試都不執行)，go test 的指令與 run 一個字都沒變，CI 照樣顯示成功，看起來有檢查、其實什麼都沒檢查"

// goFlagsRunFlattener 把 run 裡「接續行的反斜線與換行」、其餘的反斜線與單雙引號刪掉。
// shell 會把行尾反斜線接續的行接回一行 (中間不補空格)，也會把 GO""FLAGS 這種被引號隔開的名稱當成 GOFLAGS；
// 不先刪掉它們，echo GO\ 換行 FLAGS=... 與 echo "GO""FLAGS=..." 都能繞過「run 提到 GOFLAGS」的檢查。
// 接續行 (反斜線加換行) 要排在單獨的反斜線之前，Replacer 依參數的順序比對。
var goFlagsRunFlattener = strings.NewReplacer("\\\n", "", "\\", "", "\"", "", "'", "")

// envView 是 workflow 或 job 層級的 env 解析後的樣子，只留下檢查 GOFLAGS 需要的資訊。
type envView struct {
	// Names 是 env 底下各個環境變數的名稱，順序和檔案裡寫的相同；沒有 env 或 env 是空的時是空清單。
	Names []string
	// Unreadable 為 true 表示 env 不是逐項列出的 mapping (例如整個 env 寫成 ${{ fromJSON(...) }} 這種運算式)，
	// 檢查看不出裡面有沒有 GOFLAGS，所以一律當成問題。
	Unreadable bool
	// Raw 是 Unreadable 時 env 的原文 (純文字就是它的文字，其他寫法是一句說明)，只用在失敗訊息；Unreadable 為 false 時是空字串。
	Raw string
}

// envViewOf 讀出 owner (workflow 最上層的 mapping 或 job 的 mapping) 底下 env 的樣子。
// 沒有 env，或 env 後面沒有內容 (YAML 的 null) 時，等於沒有設任何環境變數；
// env 是 mapping 時列出所有的名稱 (不看值，值是運算式也一樣)；
// env 是其他寫法 (運算式、清單) 時回傳 Unreadable，由 goFlagsProblems 回報。
// 步驟層級的 env 不經過這裡：jobSteps 載入步驟時就已經要求它是 mapping，不是的話測試立刻失敗。
func envViewOf(owner *yaml.Node) envView {
	node, ok := contract.Lookup(owner, "env")
	if !ok {
		return envView{}
	}
	switch node.Kind {
	case yaml.MappingNode:
		return envView{Names: mappingKeys(node)}
	case yaml.ScalarNode:
		// env: 後面沒有內容或寫成 ~ (YAML 的 null) 時，沒有任何環境變數
		if node.Tag == "!!null" || node.Value == "" {
			return envView{}
		}
		return envView{Unreadable: true, Raw: node.Value}
	default:
		return envView{Unreadable: true, Raw: "(無法辨識的寫法)"}
	}
}

// isGoFlagsName 判斷環境變數名稱是不是 GOFLAGS (不分大小寫)；GOFLAGS_NOTE 這種只是名稱開頭相同的不算。
func isGoFlagsName(name string) bool {
	return strings.EqualFold(name, goFlagsName)
}

// runMentionsGoFlags 判斷步驟的 run 有沒有提到 GOFLAGS (不分大小寫)：
// 把 GOFLAGS=... 寫進 $GITHUB_ENV，或用 go env -w GOFLAGS=... 寫進 Go 的設定檔，都會改變後面 go test 實際收到的參數，兩種寫法都一定會寫出這個名稱。
// 比對前先刪掉接續行與引號 (見 goFlagsRunFlattener)。
// 這只是比對本專案自己寫的指令，不處理以變數拼接出名稱 (例如 GO${PART}FLAGS) 等刻意的混淆。
func runMentionsGoFlags(run string) bool {
	return strings.Contains(strings.ToUpper(goFlagsRunFlattener.Replace(run)), goFlagsName)
}

// goFlagsProblems 檢查一個 go test 所在的 job 有沒有可能被 GOFLAGS 悄悄改掉測試的參數，回傳所有問題 (沒有問題時是空清單)；
// 不需要 *testing.T，方便用表格測試涵蓋通過與不通過的例子。
// 為什麼要另外看守：go test 的指令與 run 全文 (goTestStepProblems) 都逐字比對了，但 Go 會讀環境變數 GOFLAGS 當成額外的參數：
// 在 workflow、job 或步驟的 env 設 GOFLAGS: -run=^$，或在前一個步驟把它寫進 $GITHUB_ENV、用 go env -w GOFLAGS=... 寫進 Go 的設定檔，
// 指令一個字都沒變，卻不會執行任何測試，CI 照樣成功。
// 會回報 (順序固定)：
//   - workflow 層級的 env 有 GOFLAGS，或寫法無法逐項確認 (例如整個 env 是運算式)；
//   - job 層級的 env 有 GOFLAGS，或寫法無法逐項確認；
//   - 依步驟的順序，每個步驟先看 env 有沒有 GOFLAGS，再看 run 有沒有提到 GOFLAGS。
//
// steps 是 go test 所在那個 job 的所有步驟 (不只 go test 那一步，前面任何步驟都可能寫進 $GITHUB_ENV)；
// 其他 job 的環境不會影響這個 job，所以不用傳進來。jobName 只用在訊息，訊息裡的步驟名稱與無法讀取的 env 原文都先經過 redactDigits。
func goFlagsProblems(jobName string, workflowEnv, jobEnv envView, steps []stepView) []string {
	var problems []string
	// checkEnv 檢查一個層級的 env；label 是這個層級在訊息裡的說法
	checkEnv := func(label string, env envView) {
		if env.Unreadable {
			problems = append(problems, fmt.Sprintf("job %s 的 go test 會繼承 %s的 env，它不是逐項列出的環境變數 (%s)，看不出裡面有沒有 GOFLAGS，所以不接受：%s", jobName, label, redactDigits(env.Raw), goFlagsExplanation))
			return
		}
		if slices.ContainsFunc(env.Names, isGoFlagsName) {
			problems = append(problems, fmt.Sprintf("job %s 的 go test 會繼承 %s的 env，那裡設了 GOFLAGS：%s", jobName, label, goFlagsExplanation))
		}
	}
	checkEnv("workflow 層級", workflowEnv)
	checkEnv("job 層級", jobEnv)

	for _, step := range steps {
		// where 是這個步驟在訊息裡的說法：第幾個步驟與步驟名稱
		where := fmt.Sprintf("job %s 的第 %d 個步驟 (%s)", jobName, step.Index+1, redactDigits(step.Name))
		if slices.ContainsFunc(slices.Collect(maps.Keys(step.Env)), isGoFlagsName) {
			problems = append(problems, fmt.Sprintf("%s 的 env 設了 GOFLAGS：%s", where, goFlagsExplanation))
		}
		if runMentionsGoFlags(step.Run) {
			problems = append(problems, fmt.Sprintf("%s 的 run 提到 GOFLAGS：寫進 $GITHUB_ENV 或用 go env -w 設定，都會改變後面 go test 實際收到的參數，所以這個 job 的任何步驟都不能提到 GOFLAGS。%s", where, goFlagsExplanation))
		}
	}
	return problems
}

// requireNoGoFlags 確認 go test 所在的 job 不會被 GOFLAGS 改掉測試的參數 (規則見 goFlagsProblems)；有問題時讓測試失敗，每個問題一則訊息。
// workflow 是 job 所在的 workflow (讀 workflow 層級的 env)，job 是 job 的 mapping 節點 (讀 job 層級的 env)，
// steps 是這個 job 所有解析後的步驟，jobName 只用在訊息。
// Platform CI、Backend CI、Backend Go CI (契約套件與 apps/backend-go 兩個 job) 與 Infra CI 的 go test 看守都呼叫它，
// 放在 requireExactGoTestStep 之後：兩者合起來，指令、run 全文與會改變參數的環境才都有人看守。
func requireNoGoFlags(t *testing.T, workflow *contract.Workflow, jobName string, job *yaml.Node, steps []stepView) {
	t.Helper()
	for _, problem := range goFlagsProblems(jobName, envViewOf(workflow.Document), envViewOf(job), steps) {
		t.Error(problem)
	}
}

// jobGate 是 job 層級三個欄位解析後的樣子。這三個欄位都可能讓整個 job 被略過，或讓 job 失敗時 workflow 仍然成功。
type jobGate struct {
	// If 是 job 的 if 條件原文，沒有寫時是空字串 (job 一律執行，除非它依賴的 job 失敗)。
	If string
	// ContinueOnError 是 job 的 continue-on-error 原文，沒有寫時是空字串。
	ContinueOnError string
	// Needs 是 job 依賴的 job 名稱 (needs 可以寫成單一名稱或清單，這裡一律轉成清單)，沒有寫時是空清單。
	Needs []string
}

// jobGateOf 讀出 job 節點的 if、continue-on-error 與 needs。
// needs 若不是名稱也不是清單 (例如寫成 mapping，GitHub 本來就不接受這種寫法)，會放進一個說明用的項目，讓檢查一定看得到它，不會悄悄漏掉。
func jobGateOf(job *yaml.Node) jobGate {
	var gate jobGate
	gate.If, _ = textAt(job, "if")
	gate.ContinueOnError, _ = textAt(job, "continue-on-error")

	needs, ok := contract.Lookup(job, "needs")
	if !ok {
		return gate
	}
	switch needs.Kind {
	case yaml.ScalarNode:
		// needs: 後面沒有內容 (YAML 的 null) 時值是空字串，等於沒有依賴
		if needs.Value != "" {
			gate.Needs = []string{needs.Value}
		}
	case yaml.SequenceNode:
		for _, item := range needs.Content {
			gate.Needs = append(gate.Needs, item.Value)
		}
	default:
		gate.Needs = []string{"(無法辨識的寫法)"}
	}
	return gate
}

// unconditionalCheckProblems 檢查「必要檢查」的 job 與步驟是不是無條件執行，回傳所有問題 (沒有問題時是空清單)；不需要 *testing.T，方便用表格測試涵蓋通過與不通過的例子。
// gate 是 job 層級的欄位 (jobGateOf)，steps 是要看守的步驟 (例如執行 go test 或 cfn-lint 的那一步)，jobName 只用在訊息；訊息裡的步驟名稱先經過 redactDigits 遮蔽 6 位以上的連續數字。
// workflowDefaultShell 與 jobDefaultShell 是 workflow 層級與 job 層級的 defaults.run.shell，沒設時都傳空字串，用來算出各步驟實際生效的 shell (見 effectiveShell)。
// 會回報：
//   - job 層級的 if：條件不成立時整個 job 被略過；
//   - job 層級的 continue-on-error (不是空字串也不是 false)：job 失敗會被放行；
//   - job 層級的 needs：被依賴的 job 若被略過或失敗被放行，這個 job 也可能被略過，workflow 卻仍然成功，所以必要檢查的 job 不能依賴其他 job；
//   - 指定步驟的 if：條件不成立時 (例如只在 pull_request 執行、main 的 push 略過) 步驟被略過；
//   - 指定步驟的 continue-on-error (不是空字串也不是 false)：步驟失敗會被放行；
//   - 指定步驟實際生效的 shell 不是預設也不是 bash：步驟名義上執行、實際上沒有跑指令 (例如 bash -n {0})，或 run 的內容被別的直譯器解讀 (見 requiredStepShellProblems)。
//
// 為什麼要這麼嚴：Platform CD、Backend CD 與 Backend Go CD 只看各自的 CI 整體結論是不是 success。
// 必要檢查被略過、失敗被放行或根本沒有執行，CI 仍然是 success，CD 就會部署沒有通過檢查的模板。
// Infra CI 沒有 CD，但看守共用同一套寫法，一併套用。
func unconditionalCheckProblems(jobName string, gate jobGate, workflowDefaultShell, jobDefaultShell string, steps ...stepView) []string {
	var problems []string
	if gate.If != "" {
		problems = append(problems, fmt.Sprintf("job %s 有 if 條件 (%s)：條件不成立時整個 job 會被略過，CI 仍會成功，CD 會部署沒有通過檢查的模板", jobName, redactDigits(gate.If)))
	}
	if gate.ContinueOnError != "" && gate.ContinueOnError != "false" {
		problems = append(problems, fmt.Sprintf("job %s 設了 continue-on-error (%s)：job 失敗會被放行，CI 仍會成功，CD 會部署沒有通過檢查的模板", jobName, redactDigits(gate.ContinueOnError)))
	}
	if len(gate.Needs) > 0 {
		problems = append(problems, fmt.Sprintf("job %s 有 needs (%s)：被依賴的 job 被略過或失敗被放行時，這個 job 也可能被略過而 workflow 仍然成功，所以必要檢查的 job 不能依賴其他 job", jobName, redactDigits(strings.Join(gate.Needs, "、"))))
	}
	for _, step := range steps {
		if step.If != "" {
			problems = append(problems, fmt.Sprintf("job %s 的第 %d 個步驟 (%s) 有 if 條件 (%s)：被略過時 CI 仍會成功，CD 會部署沒有通過檢查的模板", jobName, step.Index+1, redactDigits(step.Name), redactDigits(step.If)))
		}
		if step.ContinueOnError != "" && step.ContinueOnError != "false" {
			problems = append(problems, fmt.Sprintf("job %s 的第 %d 個步驟 (%s) 設了 continue-on-error (%s)：步驟失敗會被放行，CI 仍會成功，CD 會部署沒有通過檢查的模板", jobName, step.Index+1, redactDigits(step.Name), redactDigits(step.ContinueOnError)))
		}
	}
	// 實際生效的 shell 只接受預設或 bash 的規則集中在這一行呼叫的函式
	problems = append(problems, requiredStepShellProblems(jobName, workflowDefaultShell, jobDefaultShell, steps)...)
	return problems
}

// githubDefaultShellFlag 是步驟沒有寫 shell 時，GitHub 在 Linux 上執行腳本的 bash 旗標 (bash -e {0})。
// 真的執行步驟腳本的測試都用它，不另外開 pipefail：步驟漏寫 set -o pipefail、管線前段的失敗被吞掉時，測試的結果才會和 GitHub 上相同。
const githubDefaultShellFlag = "-e"

// requiredStepShell 是必要檢查的步驟除了「不寫 shell」(GitHub 的預設，等於 bash -e {0}) 以外，唯一接受的 shell。
const requiredStepShell = "bash"

// effectiveShell 決定 run 步驟實際生效的 shell，依「步驟自己的 shell → job 層級的 defaults.run.shell → workflow 層級的 defaults.run.shell」的順序，取第一個有寫 (不是空字串) 的：
// workflowDefault 是 workflow 層級的 defaults.run.shell，jobDefault 是 job 層級的，沒設時都傳空字串 (參數的順序與 effectiveDefaultWorkingDirectory 相同)。
// 步驟有寫就以步驟為準，即使 job 或 workflow 層級寫了別的；步驟沒寫時 job 層級優先，job 層級也沒寫才用 workflow 層級的；
// 三處都沒寫時回傳空字串，表示用 GitHub 的預設 (Linux 上等於 bash -e {0})。
func effectiveShell(step stepView, workflowDefault, jobDefault string) string {
	if step.Shell != "" {
		return step.Shell
	}
	if jobDefault != "" {
		return jobDefault
	}
	return workflowDefault
}

// requiredStepShellProblems 檢查必要檢查的步驟實際生效的 shell (見 effectiveShell)，回傳所有不符之處 (全部符合時是空清單)：
// 生效的 shell 只能是空字串 (沒寫，GitHub 的預設 bash -e {0}) 或 requiredStepShell (bash)，其他寫法一律回報，例如 bash -n {0}、sh、pwsh、python。
// 為什麼要擋：看守規則是用 bash 的語意讀 run 的內容 (指令、參數、exit 0、|| true 等)，換成別的直譯器，實際執行的和看守看到的就可能不同，
// 例如 bash -n {0} 只檢查語法、不執行任何指令，步驟顯示成功卻一個指令都沒跑；sh、pwsh、python 同樣是用別的直譯器解讀同一段文字。
// 這些寫法 CI 都仍會成功，CD 照樣部署沒有通過檢查的模板。
// 步驟自己沒寫 shell 時，job 或 workflow 層級的 defaults.run.shell 一樣會生效，所以兩邊都要看。
// steps 是要看守的步驟 (都是 run 步驟)，順序與它們傳進來的順序相同；jobName 只用在訊息；訊息裡的步驟名稱與 shell 的值先經過 redactDigits 遮蔽 6 位以上的連續數字。
func requiredStepShellProblems(jobName string, workflowDefaultShell, jobDefaultShell string, steps []stepView) []string {
	var problems []string
	for _, step := range steps {
		shell := effectiveShell(step, workflowDefaultShell, jobDefaultShell)
		if shell == "" || shell == requiredStepShell {
			continue
		}
		problems = append(problems, fmt.Sprintf("job %s 的第 %d 個步驟 (%s) 生效的 shell 是 %q：必要檢查的步驟只能用預設的 shell (不寫 shell) 或 %s，其他寫法會讓實際執行的和看守看到的 run 內容不同 (例如 bash -n {0} 只檢查語法、不執行任何指令，步驟顯示成功卻沒有跑檢查)，CI 仍會成功，CD 會部署沒有通過檢查的模板；生效的 shell 依序取自步驟自己的 shell、job 層級、workflow 層級的 defaults.run.shell，請移除設定或改成 %s", jobName, step.Index+1, redactDigits(step.Name), redactDigits(shell), requiredStepShell, requiredStepShell))
	}
	return problems
}

// workflowUnconditionalCheckProblems 讀出 workflow 與 job 層級的 defaults.run.shell，再檢查 job 與指定的步驟是不是無條件執行，回傳所有問題 (規則見 unconditionalCheckProblems)：
// workflow 是 job 所在的 workflow (讀最上層的 defaults.run.shell)，job 是 job 的 mapping 節點 (讀 if、continue-on-error、needs 與 job 層級的 defaults.run.shell)，
// steps 是要看守的步驟，jobName 只用在訊息。
func workflowUnconditionalCheckProblems(workflow *contract.Workflow, jobName string, job *yaml.Node, steps ...stepView) []string {
	workflowDefaultShell, _ := textAt(workflow.Document, "defaults", "run", "shell")
	jobDefaultShell, _ := textAt(job, "defaults", "run", "shell")
	return unconditionalCheckProblems(jobName, jobGateOf(job), workflowDefaultShell, jobDefaultShell, steps...)
}

// requireUnconditionalChecks 確認 job 與指定的步驟是無條件執行 (規則見 unconditionalCheckProblems)；有問題時讓測試失敗，每個問題一則訊息。
// workflow 是 job 所在的 workflow (讀 workflow 層級的 defaults.run.shell)，job 是 job 的 mapping 節點，
// steps 是要看守的步驟 (例如執行 go test 或 cfn-lint 的那一步)。
// 步驟實際生效的 shell 以實際生效的值判斷 (見 workflowUnconditionalCheckProblems)：步驟自己指定，沒指定時取自 job 層級、再取自 workflow 層級的 defaults.run.shell。
func requireUnconditionalChecks(t *testing.T, workflow *contract.Workflow, jobName string, job *yaml.Node, steps ...stepView) {
	t.Helper()
	for _, problem := range workflowUnconditionalCheckProblems(workflow, jobName, job, steps...) {
		t.Error(problem)
	}
}

// resolveStepWorkingDirectory 回傳 run 步驟實際的工作目錄：步驟自己有設 working-directory 就用它 (步驟優先，即使 job 的預設設了別的)，
// 沒設時用 defaultDirectory (job 層級優先、再看 workflow 層級的預設，見 effectiveDefaultWorkingDirectory)；
// 兩邊都沒設時是空字串，表示在 repo 根目錄執行。
func resolveStepWorkingDirectory(step stepView, defaultDirectory string) string {
	if step.WorkingDirectory != "" {
		return step.WorkingDirectory
	}
	return defaultDirectory
}

// workflowStepWorkingDirectory 回傳 workflow 裡 jobName 這個 job 的 step 實際的工作目錄：
// 讀出 job 層級與 workflow 層級的 defaults.run.working-directory (job 層級優先，見 effectiveDefaultWorkingDirectory)，再交給 resolveStepWorkingDirectory。
// 找不到 job 時讓測試立刻失敗。
func workflowStepWorkingDirectory(t *testing.T, workflow *contract.Workflow, jobName string, step stepView) string {
	t.Helper()
	job := mustJob(t, workflow, jobName)
	workflowDefault, _ := textAt(workflow.Document, "defaults", "run", "working-directory")
	jobDefault, _ := textAt(job, "defaults", "run", "working-directory")
	return resolveStepWorkingDirectory(step, effectiveDefaultWorkingDirectory(workflowDefault, jobDefault))
}

// directoryText 把工作目錄轉成失敗訊息用的文字：空字串 (沒有設定) 表示在 repo 根目錄執行，寫成「repo 根目錄 (沒有設定 working-directory)」，其他的以 %q 的樣子印出。
func directoryText(directory string) string {
	if directory == "" {
		return "repo 根目錄 (沒有設定 working-directory)"
	}
	return fmt.Sprintf("%q", redactDigits(directory))
}

// requireStepWorkingDirectory 確認 workflow 裡 jobName 這個 job 的 step 實際的工作目錄等於 want (空字串表示 repo 根目錄)；不符合時讓測試失敗。
// 一律以實際生效的值判斷 (見 workflowStepWorkingDirectory)：步驟自己有寫 working-directory 就用它，沒寫時取自 job 層級、再取自 workflow 層級的 defaults.run.working-directory。
// 只看步驟自己的欄位會誤判：步驟沒寫、預設設在 workflow 層級時，指令其實在別的資料夾執行，例如預期在 repo 根目錄展開 infra/platform/*.yaml 的 cfn-lint 變成在 infra 底下找不到檔案。
// what 是這個步驟在做什麼 (例如 go test)，只用在失敗訊息。
func requireStepWorkingDirectory(t *testing.T, workflow *contract.Workflow, jobName string, step stepView, what, want string) {
	t.Helper()
	if directory := workflowStepWorkingDirectory(t, workflow, jobName, step); directory != want {
		t.Errorf("job %s 的 %s 必須在 %s 執行，實際生效的工作目錄是 %s (步驟自己指定，沒指定時取自 job 層級、再取自 workflow 層級的 defaults.run.working-directory)", jobName, what, directoryText(want), directoryText(directory))
	}
}

// allowedDockerCommands 是持有 OIDC 權限 (id-token: write) 的 deploy job 唯一允許的 docker 指令。
// 每一項是 docker 後面必須接的詞 (從子指令開始)：載入 build job 建好的映像 (load)、確認映像存在 (image inspect，
// 不含 image 的其他子指令)、改標籤 (tag)、推送到 ECR (push)，另外 docker login 若有出現也允許。
// 其餘一律不允許，例如 run、exec、create、compose、build、save，避免 deploy job 在持有 AWS 權限時執行容器。
var allowedDockerCommands = [][]string{
	{"load"},
	{"image", "inspect"},
	{"tag"},
	{"push"},
	{"login"},
}

// isDockerProgram 判斷 token 是不是 docker 本身 (或 docker-compose)：含路徑的寫法 (/usr/bin/docker) 與反引號包住的寫法也算。
func isDockerProgram(token string) bool {
	name := strings.Trim(token, "`")
	if slash := strings.LastIndex(name, "/"); slash >= 0 {
		name = name[slash+1:]
	}
	return name == "docker" || name == "docker-compose"
}

// dockerCommandsOutsideAllowlist 回傳 run 裡的 docker 指令總數，以及其中不在白名單 (allowedDockerCommands) 內的指令。
// 指令裡任何位置出現 docker 都會檢查 (例如 sudo docker run)，從 docker 後面的詞開始比對白名單；
// docker 後面沒有詞，或是先接 -H 之類的全域選項 (選項會改變 docker 連到哪個 daemon) 也算不在白名單內。
// 這只是逐詞比對本專案自己寫的指令，不處理變數展開 (例如 $DOCKER run) 與引號內的 $(...)。
func dockerCommandsOutsideAllowlist(run string) (total int, violations [][]string) {
	for _, command := range shellCommands(run) {
		for index, token := range command {
			if !isDockerProgram(token) {
				continue
			}
			total++
			rest := command[index+1:]
			allowed := slices.ContainsFunc(allowedDockerCommands, func(prefix []string) bool {
				return len(rest) >= len(prefix) && slices.Equal(rest[:len(prefix)], prefix)
			})
			if !allowed {
				violations = append(violations, command)
				break
			}
		}
	}
	return total, violations
}

// requireDockerAllowlist 確認 job 每個步驟裡的 docker 指令都在白名單 (allowedDockerCommands) 內，
// 而且整個 job 至少看到一個 docker 指令 (避免掃描範圍不對，檢查等於沒有做)。
func requireDockerAllowlist(t *testing.T, jobName string, steps []stepView) {
	t.Helper()
	total := 0
	for _, step := range steps {
		count, violations := dockerCommandsOutsideAllowlist(step.Run)
		total += count
		for _, command := range violations {
			t.Errorf("job %s 的步驟 %q 執行了 %q：持有 id-token 的 job 只能執行 docker load、docker image inspect、docker tag、docker push (docker login 也可以)，不能執行或建立容器 (run、exec、create、compose)，也不能建置映像", jobName, step.Name, command)
		}
	}
	if total == 0 {
		t.Errorf("job %s 沒有任何 docker 指令：它必須以 docker load 載入映像，掃描範圍不對的話，白名單檢查等於沒有做", jobName)
	}
}

// 以下是「CI workflow 的結構看守」共用的輔助函式：誰能寫入、checkout 是否保存憑證、uv sync 是否鎖定、映像是否只建置不推送。
// 判斷的部分都寫成不需要 *testing.T 的純函式 (回傳問題清單，空清單代表通過)，方便用 table-driven 測試涵蓋通過與不通過的例子；
// 名稱以 require 開頭的函式負責載入 workflow 並把問題轉成測試失敗。命名不帶特定 workflow，Backend CI、Backend Go CI 與 Web CI 共用。

// contentsReadOnly 是 permissions 只有 contents: read 的設定，唯讀的 job 必須剛好是這一組。
var contentsReadOnly = map[string]string{"contents": "read"}

// contentsWriteOnly 是 permissions 只有 contents: write 的設定。
// 實際使用它的是發版流程：release-component.yml 的 release job，以及 deploy-component.yml 裡呼叫它的 release job，
// permissions 都必須剛好是這一組 (建立 tag 與 Release 要寫入，沒有 id-token，見 release_component_test.go)。
// CI workflow 沒有 job 使用它：自動修正 job 改用 GitHub App 的安裝 token 推送，permissions 只留 contents: read；
// 在表格測試裡它則當作「write 權限」的範例：確認 workflow 層級或 job 層級出現 contents: write 時，
// 該 job 會被當成可寫入的 job (第三方 action 必須以 commit SHA 固定)，GITHUB_TOKEN 不得有寫入權限的規則也會回報。
var contentsWriteOnly = map[string]string{"contents": "write"}

// programName 回傳指令第一個詞的程式名稱：含路徑的寫法 (.venv/bin/ruff) 只留最後一段 (ruff)。
func programName(token string) string {
	if slash := strings.LastIndex(token, "/"); slash >= 0 {
		return token[slash+1:]
	}
	return token
}

// githubOutputProblems 檢查 run 裡每一處寫入步驟輸出的地方，回傳「出現 GITHUB_OUTPUT (或已棄用的 ::set-output) 的行數」，
// 以及其中不合規定的行 (前後空白已去掉)。反斜線接續的行會先接成一行再檢查。
// 唯一合規的寫法是單獨一行 echo "<名稱>=<值>" >> "$GITHUB_OUTPUT"，而且名稱在 allowedNames 內。
// 其他任何寫法都不合規，包含 >> 後面沒有空白、printf、{ ...; } 區塊、tee -a、${GITHUB_OUTPUT}、經由變數轉手、
// 一行寫多個指令、名稱來自變數，以及連註解行裡提到 GITHUB_OUTPUT 也算 (要說明請寫在 run 之外的 YAML 註解)。
// 這只是逐行比對本專案自己寫的指令，不處理以字串拼接出變數名稱等刻意的混淆。
func githubOutputProblems(run string, allowedNames []string) (writes int, problems []string) {
	joined := strings.ReplaceAll(run, "\\\n", " ")
	for _, line := range strings.Split(joined, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.Contains(trimmed, "GITHUB_OUTPUT") && !strings.Contains(trimmed, "::set-output") {
			continue
		}
		writes++
		tokens := shellTokens(trimmed)
		if len(tokens) == 4 && tokens[0] == "echo" && tokens[2] == ">>" && tokens[3] == "$GITHUB_OUTPUT" {
			if name, _, hasName := strings.Cut(tokens[1], "="); hasName && slices.Contains(allowedNames, name) {
				continue
			}
		}
		problems = append(problems, trimmed)
	}
	return writes, problems
}

// requireGitHubOutputAllowlist 確認 job 裡只有 allowedByStepID 列出的步驟 (鍵是步驟 id) 寫入步驟輸出，
// 而且每一處寫入都符合 githubOutputProblems 的規則、名稱在該步驟允許的清單內；
// 其他任何出現 GITHUB_OUTPUT 的步驟與寫法都判定失敗，失敗訊息會指出步驟與該行內容。
func requireGitHubOutputAllowlist(t *testing.T, jobName string, steps []stepView, allowedByStepID map[string][]string) {
	t.Helper()
	for _, step := range steps {
		names, allowedStep := allowedByStepID[step.ID]
		writes, problems := githubOutputProblems(step.Run, names)
		if writes == 0 {
			continue
		}
		if !allowedStep {
			t.Errorf("job %s 的步驟 %q (id：%q) 寫入步驟輸出，但它不在允許寫入的步驟清單內 (%q)：%q", jobName, step.Name, step.ID, slices.Sorted(maps.Keys(allowedByStepID)), problems)
			continue
		}
		for _, line := range problems {
			t.Errorf("job %s 的步驟 %q 的這一行不符合步驟輸出的規定：%q；唯一允許的寫法是單獨一行 echo \"<名稱>=<值>\" >> \"$GITHUB_OUTPUT\"，名稱只能是 %q", jobName, step.Name, line, names)
		}
	}
}

// resolveVariable 把 $NAME 或 ${NAME} 形式的 token 換成步驟 env 裡該變數的值；
// token 不是單純的變數參照，或 env 沒有這個變數時回傳 ("", false)。
func resolveVariable(token string, env map[string]string) (string, bool) {
	match := shellVariable.FindStringSubmatch(token)
	if match == nil {
		return "", false
	}
	value, ok := env[match[1]]
	return value, ok
}

// cloudFormationDeploys 回傳步驟清單裡所有 aws cloudformation deploy 指令，順序是步驟先後再加上步驟內的先後。
func cloudFormationDeploys(steps []stepView) []cloudFormationDeploy {
	var deploys []cloudFormationDeploy
	for _, step := range steps {
		if step.Run == "" {
			continue
		}
		for _, command := range findCommands(step.Run, "aws", "cloudformation", "deploy") {
			deploys = append(deploys, cloudFormationDeploy{
				Step:         step,
				Tokens:       command,
				StepCommands: shellCommands(step.Run),
			})
		}
	}
	return deploys
}

// parameterSource 找出一個 aws cloudformation deploy 指令傳入的參數檔，來自 repo 的哪一個檔案 (以 repo 根目錄起算)。
//
// --parameter-overrides 後面必須剛好一個 file:// 路徑：aws CLI 只讀第一個值，
// 後面再接 Key=Value 會被默默忽略，所以不能把參數檔與別的參數分開傳。
// 路徑可以直接指向 infra/params 底下的參數檔，
// 也可以指向同一個步驟裡 jq 以 > 寫出的複本 (複本由 infra/params 的參數檔補上映像參數產生)，這時回傳 jq 讀取的那個參數檔。
func parameterSource(deploy cloudFormationDeploy) (string, error) {
	values, found := flagValues(deploy.Tokens, "--parameter-overrides")
	if !found {
		return "", fmt.Errorf("沒有 --parameter-overrides，部署沒有傳入參數檔")
	}
	if len(values) != 1 {
		return "", fmt.Errorf("--parameter-overrides 必須剛好傳入一個 file:// 參數檔 (CLI 只讀第一個值)，實際有 %d 個值：%q", len(values), values)
	}
	path, isFile := strings.CutPrefix(values[0], "file://")
	if !isFile {
		return "", fmt.Errorf("--parameter-overrides 的值必須是 file:// 開頭的參數檔，實際是 %q", values[0])
	}
	path = strings.ReplaceAll(path, "${RUNNER_TEMP}", "$RUNNER_TEMP")
	if strings.HasPrefix(path, "infra/params/") {
		return path, nil
	}

	for _, command := range deploy.StepCommands {
		if len(command) == 0 || command[0] != "jq" {
			continue
		}
		redirect := slices.Index(command, ">")
		if redirect < 0 || redirect+1 >= len(command) || command[redirect+1] != path {
			continue
		}
		for _, argument := range command[1:redirect] {
			if strings.HasPrefix(argument, "infra/params/") {
				return argument, nil
			}
		}
	}
	return "", fmt.Errorf("參數檔 %s 既不在 infra/params 底下，也不是由 infra/params 的參數檔以 jq 產生的複本", path)
}

// jobNeeds 回傳 job 的 needs 清單，單一字串與清單兩種寫法都攤平成清單；沒有 needs 時回傳 nil。
func jobNeeds(t *testing.T, job *yaml.Node, jobName string) []string {
	t.Helper()
	node, ok := contract.Lookup(job, "needs")
	if !ok {
		return nil
	}
	if text, isText := scalarText(node); isText {
		return []string{text}
	}
	return stringList(t, node, "job "+jobName+" 的 needs")
}

// requireActionInputs 確認呼叫本地 action (uses: ./.github/actions/<名稱>) 的步驟：
// 傳入的每個 with 輸入都是 action.yml 宣告過的輸入，而且每個「必填又沒有預設值」的輸入都有傳。
func requireActionInputs(t *testing.T, step stepView) {
	t.Helper()
	directory, isLocal := strings.CutPrefix(step.Uses, "./")
	if !isLocal {
		t.Errorf("步驟 %q 呼叫的不是本地 action：%s", step.Name, step.Uses)
		return
	}
	path, err := contract.RepoPath(directory, "action.yml")
	if err != nil {
		t.Errorf("找不到本地 action %s 的 action.yml：%v", step.Uses, err)
		return
	}
	// action.yml 與 workflow 一樣是單一份 YAML mapping，借用 LoadWorkflow 載入 (同樣會擋下重複的鍵)。
	action, err := contract.LoadWorkflow(path)
	if err != nil {
		t.Errorf("載入本地 action %s 失敗：%v", step.Uses, err)
		return
	}
	inputs, ok := contract.Lookup(action.Document, "inputs")
	if !ok {
		t.Errorf("本地 action %s 沒有宣告 inputs", step.Uses)
		return
	}

	declared := mappingKeys(inputs)
	for name := range step.With {
		if !slices.Contains(declared, name) {
			t.Errorf("步驟 %q 傳入的輸入 %s 沒有在 %s 宣告", step.Name, name, step.Uses)
		}
	}
	for _, name := range declared {
		required, _ := textAt(inputs, name, "required")
		_, hasDefault := contract.Lookup(inputs, name, "default")
		if required != "true" || hasDefault {
			continue
		}
		if _, given := step.With[name]; !given {
			t.Errorf("步驟 %q 沒有傳入 %s 的必填輸入 %s", step.Name, step.Uses, name)
		}
	}
}

// productionStack 描述 CD 依序更新的一個正式 stack，也就是 reusable workflow 的 stacks 輸入裡的一行。
type productionStack struct {
	// Name 是 stack 名稱。
	Name string
	// Template 是 stack 使用的模板，以 repo 根目錄起算。
	Template string
	// ParameterFile 是 stack 的參數檔，以 repo 根目錄起算。
	ParameterFile string
	// ImageParameter 是 stack 接收映像位置的參數名稱 (例如 PythonImageUri)；不接收映像的 stack 是空字串。
	ImageParameter string
}

// GetsImage 表示這個 stack 是否接收映像參數。
func (stack productionStack) GetsImage() bool {
	return stack.ImageParameter != ""
}

// stackLinePattern 是 reusable workflow 的 stacks 輸入，每一行必須符合的格式，
// 內容和 workflow 驗證輸入的步驟裡的 STACK_PATTERN 完全相同 (有測試逐字比對)：
// <stack 名稱>|<模板>|<參數檔>|<映像參數名稱，沒有就留空>，這四個欄位依序是第 1、2、4、5 組括號 (模板欄位裡的 platform/ 也是一組，是第 3 組，不是 platform/ 時是空的，用不到)。
// stack 必須以 prod- 開頭，模板只能放在 infra/ 根目錄 (例如 infra/x.yaml) 或 infra/platform/ (例如 infra/platform/api-gateway.yaml)，這是白名單：
// 其他子目錄 (例如 infra/params/、infra/contract/) 與兩層以上的路徑都不接受；新增發版線的模板目錄時，要明確改這個格式與它的看守測試。
// 參數檔是 infra/params/ 底下 prod- 開頭的 .json。
const stackLinePattern = `^(prod-[a-z0-9-]+)[|](infra/(platform/)?[A-Za-z0-9._-]+\.yaml)[|](infra/params/prod-[A-Za-z0-9._-]+\.json)[|]([A-Za-z][A-Za-z0-9]*)?$`

// stackLine 是編譯過的 stackLinePattern。
var stackLine = regexp.MustCompile(stackLinePattern)

// parseStackLines 解析「有映像」的發版線 (Backend CD、Backend Go CD) 的 stacks 輸入，
// 規則見 parseStackLinesWithImage (hasImage 是 true)：至少要有一個 stack 接收映像參數。
func parseStackLines(text string) (stacks []productionStack, problems []string) {
	return parseStackLinesWithImage(text, true)
}

// parseStackLinesWithImage 把 stacks 輸入的內容 (一行一個 stack，空白行略過) 解析成 stack 清單，順序和輸入相同，
// 同時回傳所有不符規定的地方 (空清單代表全部符合)：格式不符的行、重複的 stack、參數檔或模板不符命名規則
// (參數檔不是 infra/params/<stack>.json、模板不是 infra/<去掉 prod- 的名稱>.yaml 或 infra/platform/<去掉 prod- 的名稱>.yaml；那一行仍會列進解析出的 stack)、
// 沒有任何 stack，以及接收映像參數的 stack 數量和「有沒有映像」對不上：
// hasImage 是 true (呼叫端傳了三個映像輸入) 時至少要有一個 stack 接收映像參數 (否則建好的映像不會被部署)，
// hasImage 是 false (沒有映像) 時不能有任何 stack 接收映像參數 (沒有映像位置可以傳給它)。
// 規則和 reusable workflow 驗證輸入的步驟相同。
func parseStackLinesWithImage(text string, hasImage bool) (stacks []productionStack, problems []string) {
	seen := map[string]bool{}
	imageStacks := 0
	for _, line := range strings.Split(text, "\n") {
		if line == "" {
			continue
		}
		match := stackLine.FindStringSubmatch(line)
		if match == nil {
			problems = append(problems, fmt.Sprintf("這一行的格式不符，必須是 stack 名稱|模板|參數檔|映像參數名稱 (沒有映像參數就留空)：%q", redactDigits(line)))
			continue
		}
		// 第 3 組括號是模板裡的 platform/，用不到，所以參數檔與映像參數名稱分別是第 4、5 組
		stack := productionStack{Name: match[1], Template: match[2], ParameterFile: match[4], ImageParameter: match[5]}
		if seen[stack.Name] {
			problems = append(problems, fmt.Sprintf("stack %s 重複出現", stack.Name))
		}
		seen[stack.Name] = true
		// 命名規則：每個 stack 的參數檔與模板檔名都由 stack 名稱決定，防止呼叫端改選另一個既有檔案卻逃過部署內容比對
		wantParameterFile := "infra/params/" + stack.Name + ".json"
		if stack.ParameterFile != wantParameterFile {
			problems = append(problems, fmt.Sprintf("stack %s 的參數檔必須是 %s，實際是 %q", stack.Name, wantParameterFile, redactDigits(stack.ParameterFile)))
		}
		wantTemplateName := strings.TrimPrefix(stack.Name, "prod-") + ".yaml"
		wantRootTemplate := "infra/" + wantTemplateName
		wantPlatformTemplate := "infra/platform/" + wantTemplateName
		if stack.Template != wantRootTemplate && stack.Template != wantPlatformTemplate {
			problems = append(problems, fmt.Sprintf("stack %s 的模板必須是 %s 或 %s，實際是 %q", stack.Name, wantRootTemplate, wantPlatformTemplate, redactDigits(stack.Template)))
		}
		if stack.GetsImage() {
			imageStacks++
		}
		stacks = append(stacks, stack)
	}
	switch {
	case len(stacks) == 0:
		problems = append(problems, "至少要有一個 stack")
	case hasImage && imageStacks == 0:
		problems = append(problems, "有映像時至少要有一個 stack 接收映像參數，否則建好的映像不會被部署")
	case !hasImage && imageStacks > 0:
		problems = append(problems, fmt.Sprintf("沒有映像時不能有 stack 接收映像參數，實際有 %d 個", imageStacks))
	}
	return stacks, problems
}

// inputLines 把多行的輸入拆成一行一項，空白行略過 (和 reusable workflow 的處理相同)。
func inputLines(text string) []string {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// reusableDeclaration 是 reusable workflow 在 on.workflow_call 宣告的一個輸入或 secret。
type reusableDeclaration struct {
	// Required 表示是否必填 (required: true)。
	Required bool
	// HasDefault 表示有沒有預設值 (default)。
	HasDefault bool
	// Type 是輸入的型別 (type)；secret 沒有型別，是空字串。
	Type string
}

// workflowCallDeclarations 回傳 reusable workflow 在 on.workflow_call 底下宣告的輸入 (kind 傳 inputs) 或 secret (kind 傳 secrets)，
// 鍵是名稱。沒有宣告時回傳空的 map。
func workflowCallDeclarations(reusable *contract.Workflow, kind string) map[string]reusableDeclaration {
	declarations := map[string]reusableDeclaration{}
	node, ok := contract.Lookup(reusable.Document, "on", "workflow_call", kind)
	if !ok {
		return declarations
	}
	for _, name := range mappingKeys(node) {
		required, _ := textAt(node, name, "required")
		typeName, _ := textAt(node, name, "type")
		_, hasDefault := contract.Lookup(node, name, "default")
		declarations[name] = reusableDeclaration{Required: required == "true", HasDefault: hasDefault, Type: typeName}
	}
	return declarations
}

// requireReusableCall 確認呼叫端的 job 以 uses 呼叫同一個 repo 的 reusable workflow (./.github/workflows/<檔名>)，而且只是「呼叫」：
// job 沒有 runs-on、steps，也沒有 environment (呼叫的 job 不能使用 environment)。
// with 傳入的每個輸入都是 reusable workflow 在 on.workflow_call 宣告過的，每個「必填又沒有預設值」的輸入都有傳；
// secret 以指名的方式逐一傳入 (不是 inherit)，每個都是宣告過的 secret、值是同名的 ${{ secrets.<名稱> }}，每個必填的 secret 都有傳。
// 回傳 with 傳入的輸入 (名稱 -> 值)，讓呼叫端的測試再確認各輸入的值。
func requireReusableCall(t *testing.T, caller *contract.Workflow, jobName, reusableFile string, reusable *contract.Workflow) map[string]string {
	t.Helper()
	job := mustJob(t, caller, jobName)

	uses, _ := textAt(job, "uses")
	if want := "./" + WorkflowsDir + "/" + reusableFile; uses != want {
		t.Errorf("job %s 必須以 uses: %s 呼叫同一個 repo 的 reusable workflow，實際是 %q", jobName, want, uses)
	}
	for _, key := range []string{"runs-on", "steps", "environment"} {
		if _, has := contract.Lookup(job, key); has {
			t.Errorf("job %s 是呼叫 reusable workflow 的 job，不能有 %s：執行環境與步驟都在被呼叫的 workflow 裡，呼叫的 job 也不能使用 environment", jobName, key)
		}
	}

	inputs := workflowCallDeclarations(reusable, "inputs")
	withNode, _ := contract.Lookup(job, "with")
	given := stringMap(t, withNode, "job "+jobName+" 的 with")
	for _, name := range slices.Sorted(maps.Keys(given)) {
		if _, declared := inputs[name]; !declared {
			t.Errorf("job %s 傳入的輸入 %s 沒有在 %s 的 on.workflow_call.inputs 宣告", jobName, name, reusableFile)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(inputs)) {
		if _, isGiven := given[name]; !isGiven && inputs[name].Required && !inputs[name].HasDefault {
			t.Errorf("job %s 沒有傳入 %s 的必填輸入 %s", jobName, reusableFile, name)
		}
	}

	secrets := workflowCallDeclarations(reusable, "secrets")
	passed := map[string]string{}
	secretsNode, hasSecrets := contract.Lookup(job, "secrets")
	switch {
	case !hasSecrets:
		// 沒有傳入任何 secret，下面會檢查必填的 secret 是不是都有傳
	case secretsNode.Kind != yaml.MappingNode:
		t.Errorf("job %s 的 secrets 必須以指名的方式逐一傳入，不能寫成 %q (例如 inherit)", jobName, secretsNode.Value)
	default:
		passed = stringMap(t, secretsNode, "job "+jobName+" 的 secrets")
	}
	for _, name := range slices.Sorted(maps.Keys(passed)) {
		if _, declared := secrets[name]; !declared {
			t.Errorf("job %s 傳入的 secret %s 沒有在 %s 的 on.workflow_call.secrets 宣告", jobName, name, reusableFile)
		}
		if want := "${{ secrets." + name + " }}"; passed[name] != want {
			t.Errorf("job %s 傳入的 secret %s 必須是 %s (同名的 secret)，實際是 %q", jobName, name, want, redactDigits(passed[name]))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(secrets)) {
		if _, isPassed := passed[name]; !isPassed && secrets[name].Required {
			t.Errorf("job %s 沒有傳入 %s 的必填 secret %s：沒有傳入時，被呼叫的 workflow 讀到的是空字串", jobName, reusableFile, name)
		}
	}
	return given
}

// stackLinesCase 是 TestParseStackLines 的一組 stacks 輸入與預期結果。
type stackLinesCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// text 是 stacks 輸入的內容。
	text string
	// wantStacks 是預期解析出的 stack 數量。
	wantStacks int
	// wantValid 表示這份輸入是否應該完全符合規定 (沒有任何問題)。
	wantValid bool
}

// TestParseStackLines 確認 stacks 輸入的格式規則：每行 <stack 名稱>|<模板>|<參數檔>|<映像參數名稱>，
// stack 必須以 prod- 開頭、模板只能在 infra/ 根目錄或 infra/platform/ (白名單)、
// 參數檔是 infra/params/prod-*.json、映像參數名稱可以留空 (行尾仍要有 |)；
// 空白行略過，行首有空白、少一個欄位、重複的 stack、沒有任何 stack 都不符合規定；
// 模板在 infra/params/、infra/contract/ 或其他子目錄底下、含 ..、含大寫或底線也不符合規定。
// 接收映像的 stack 數量取決於有沒有映像：有映像 (parseStackLines) 時沒有任何 stack 接收映像不符合規定，
// 沒有映像 (parseStackLinesWithImage 的 hasImage 是 false) 時有任何 stack 接收映像不符合規定。
func TestParseStackLines(t *testing.T) {
	// photo 是一行 photo-resources 的 stack (正式參數檔、接收映像)，格式是「stack|模板|參數檔|映像參數」。
	const photo = "prod-photo-resources|infra/photo-resources.yaml|infra/params/prod-photo-resources.json|PythonImageUri"
	// gateway 是一行 api-gateway 的 stack (正式參數檔、不接收映像)，最後一欄是空的。
	const gateway = "prod-api-gateway|infra/platform/api-gateway.yaml|infra/params/prod-api-gateway.json|"
	// photoWithTemplate 組出一行 photo-resources 的 stack (正式參數檔、接收映像)，模板換成指定的路徑。
	photoWithTemplate := func(template string) string {
		return "prod-photo-resources|" + template + "|infra/params/prod-photo-resources.json|PythonImageUri"
	}
	cases := []stackLinesCase{
		{"兩個 stack", photo + "\n" + gateway + "\n", 2, true},
		{"沒有結尾換行、中間有空白行", photo + "\n\n" + gateway, 2, true},
		{"只有一個 stack 而且接收映像", photo, 1, true},
		{"沒有任何 stack", "\n\n", 0, false},
		{"沒有任何 stack 接收映像", gateway, 1, false},
		{"少最後一個 |", strings.TrimSuffix(gateway, "|"), 0, false},
		{"stack 不是 prod- 開頭", "test-photo-resources|infra/photo-resources.yaml|infra/params/prod-photo-resources.json|PythonImageUri", 0, false},
		{"stack 名稱含大寫", "prod-Photo|infra/photo-resources.yaml|infra/params/prod-photo-resources.json|PythonImageUri", 0, false},
		{"模板不在 infra 底下", "prod-photo-resources|apps/photo-resources.yaml|infra/params/prod-photo-resources.json|PythonImageUri", 0, false},
		{"參數檔不是正式環境的", "prod-photo-resources|infra/photo-resources.yaml|infra/params/test-photo-resources.json|PythonImageUri", 0, false},
		{"映像參數名稱以數字開頭", "prod-photo-resources|infra/photo-resources.yaml|infra/params/prod-photo-resources.json|1Image", 0, false},
		{"行首有空白", " " + photo, 0, false},
		{"重複的 stack", photo + "\n" + photo, 2, false},
		{"模板在白名單子目錄 infra/platform/", photoWithTemplate("infra/platform/photo-resources.yaml"), 1, true},
		{"模板在 infra/platform/ 底下的 x.yaml (stack 名稱相符)", "prod-x|infra/platform/x.yaml|infra/params/prod-x.json|PythonImageUri", 1, true},
		{"改選另一個既有參數檔", "prod-photo-resources|infra/photo-resources.yaml|infra/params/prod-ai-parser.json|PythonImageUri", 1, false},
		{"模板檔名和 stack 名稱不符", photoWithTemplate("infra/platform/x.yaml"), 1, false},
		{"子目錄 platform-2 不在白名單 (只認 platform)", photoWithTemplate("infra/platform-2/photo-resources.yaml"), 0, false},
		{"模板在 infra/params/ 底下 (參數檔目錄)", photoWithTemplate("infra/params/x.yaml"), 0, false},
		{"模板在 infra/contract/ 底下", photoWithTemplate("infra/contract/x.yaml"), 0, false},
		{"模板在其他子目錄 infra/other/ 底下", photoWithTemplate("infra/other/x.yaml"), 0, false},
		{"模板在兩層子目錄", photoWithTemplate("infra/a/b/photo-resources.yaml"), 0, false},
		{"模板含 ..", photoWithTemplate("infra/../photo-resources.yaml"), 0, false},
		{"子目錄是 ..", photoWithTemplate("infra/../platform/photo-resources.yaml"), 0, false},
		{"子目錄是 .", photoWithTemplate("infra/./photo-resources.yaml"), 0, false},
		{"子目錄含大寫", photoWithTemplate("infra/Platform/photo-resources.yaml"), 0, false},
		{"子目錄含底線", photoWithTemplate("infra/my_platform/photo-resources.yaml"), 0, false},
		{"子目錄是空的 (兩個斜線)", photoWithTemplate("infra//photo-resources.yaml"), 0, false},
		{"子目錄不在 infra 底下", photoWithTemplate("apps/platform/photo-resources.yaml"), 0, false},
	}
	for _, c := range cases {
		stacks, problems := parseStackLines(c.text)
		if len(stacks) != c.wantStacks {
			t.Errorf("案例「%s」：預期解析出 %d 個 stack，實際是 %d 個", c.name, c.wantStacks, len(stacks))
		}
		if valid := len(problems) == 0; valid != c.wantValid {
			t.Errorf("案例「%s」：預期符合規定 = %v，實際的問題是 %q", c.name, c.wantValid, problems)
		}
	}

	// 沒有映像的發版線 (hasImage 是 false)：沒有任何 stack 接收映像才符合規定；gateway 的模板在白名單子目錄 infra/platform/
	// platformExtra 是另一個不接收映像的 stack (名稱與 gateway 不同，檔名符合命名規則)，用來組出「兩個 stack 都不接收映像」的案例。
	const platformExtra = "prod-extra|infra/platform/extra.yaml|infra/params/prod-extra.json|"
	noImageCases := []stackLinesCase{
		{"沒有映像，只有一個不接收映像的 stack (模板在 infra/platform/)", gateway, 1, true},
		{"沒有映像，模板在 infra/platform/ 底下的 x.yaml", "prod-x|infra/platform/x.yaml|infra/params/prod-x.json|", 1, true},
		{"沒有映像，兩個都不接收映像的 stack", gateway + "\n" + platformExtra, 2, true},
		{"沒有映像，改選另一個既有參數檔", "prod-api-gateway|infra/platform/api-gateway.yaml|infra/params/prod-photo-storage.json|", 1, false},
		{"沒有映像，模板檔名和 stack 名稱不符", "prod-photo-storage|infra/platform/api-gateway.yaml|infra/params/prod-photo-storage.json|", 1, false},
		{"沒有映像，卻有 stack 接收映像", photo, 1, false},
		{"沒有映像，一個接收映像、一個不接收", photo + "\n" + gateway, 2, false},
		{"沒有映像，沒有任何 stack", "\n\n", 0, false},
		{"沒有映像，模板在 infra 根目錄", "prod-x|infra/x.yaml|infra/params/prod-x.json|", 1, true},
		{"沒有映像，兩層子目錄的模板", "prod-api-gateway|infra/a/b/api-gateway.yaml|infra/params/prod-api-gateway.json|", 0, false},
	}
	for _, c := range noImageCases {
		stacks, problems := parseStackLinesWithImage(c.text, false)
		if len(stacks) != c.wantStacks {
			t.Errorf("案例「%s」：預期解析出 %d 個 stack，實際是 %d 個", c.name, c.wantStacks, len(stacks))
		}
		if valid := len(problems) == 0; valid != c.wantValid {
			t.Errorf("案例「%s」：預期符合規定 = %v，實際的問題是 %q", c.name, c.wantValid, problems)
		}
	}
	// 有映像時，同樣只有不接收映像的 stack 不符合規定 (平台那一行放進有映像的發版線會被擋下)
	if _, problems := parseStackLines(gateway); len(problems) == 0 {
		t.Errorf("有映像時，沒有任何 stack 接收映像必須不符合規定：%q", gateway)
	}
	// 違反命名規則時，回報的問題必須寫出規則要求的路徑
	if _, problems := parseStackLines("prod-photo-resources|infra/photo-resources.yaml|infra/params/prod-ai-parser.json|PythonImageUri"); len(problems) != 1 || !strings.Contains(problems[0], "infra/params/prod-photo-resources.json") {
		t.Errorf("參數檔違反命名規則時必須回報要求路徑 infra/params/prod-photo-resources.json，實際是 %q", problems)
	}
	if _, problems := parseStackLinesWithImage("prod-photo-storage|infra/platform/api-gateway.yaml|infra/params/prod-photo-storage.json|", false); len(problems) != 1 || !strings.Contains(problems[0], "infra/platform/photo-storage.yaml") {
		t.Errorf("模板違反命名規則時必須回報要求路徑 infra/platform/photo-storage.yaml，實際是 %q", problems)
	}

	stacks, _ := parseStackLines(photo + "\n" + gateway + "\n")
	want := []productionStack{
		{"prod-photo-resources", "infra/photo-resources.yaml", "infra/params/prod-photo-resources.json", "PythonImageUri"},
		{"prod-api-gateway", "infra/platform/api-gateway.yaml", "infra/params/prod-api-gateway.json", ""},
	}
	if !slices.Equal(stacks, want) {
		t.Errorf("解析出的 stack 不符：實際 %v，預期 %v", stacks, want)
	}
	// 模板在 infra/platform/ 底下時，模板欄位是完整的路徑 (含 platform/)，參數檔與映像參數名稱不會因為多了 platform/ 這一組括號而錯位
	subdirectoryStacks, _ := parseStackLinesWithImage(photoWithTemplate("infra/platform/photo-resources.yaml")+"\n"+gateway, true)
	wantSubdirectory := []productionStack{
		{"prod-photo-resources", "infra/platform/photo-resources.yaml", "infra/params/prod-photo-resources.json", "PythonImageUri"},
		{"prod-api-gateway", "infra/platform/api-gateway.yaml", "infra/params/prod-api-gateway.json", ""},
	}
	if !slices.Equal(subdirectoryStacks, wantSubdirectory) {
		t.Errorf("模板在子目錄時解析出的 stack 不符：實際 %v，預期 %v", subdirectoryStacks, wantSubdirectory)
	}
	if lines := inputLines("a\n\nb\n"); !slices.Equal(lines, []string{"a", "b"}) {
		t.Errorf("inputLines 必須略過空白行，實際是 %q", lines)
	}
}

// TestShellAssignmentValue 確認取出變數指定值的規則：單引號與雙引號內的內容算值 (引號不留，內容裡的 | 與括號不切開指令)，
// 名稱必須完全相同 (VERSION 不會取到 MAIN_VERSION)，註解行與其他指令不算，找不到時回傳 false。
func TestShellAssignmentValue(t *testing.T) {
	run := strings.Join([]string{
		"# STACK_PATTERN='不是指定，只是註解'",
		"MAIN_VERSION=1.0.0",
		"STACK_PATTERN='^(a|b)[|]c$'",
		`NAME="two words"`,
		"echo STACK_PATTERN=ignored",
	}, "\n")

	cases := []struct {
		// name 是要取值的變數名稱。
		name string
		// want 是預期的值。
		want string
		// wantFound 表示預期是否找得到。
		wantFound bool
	}{
		{"STACK_PATTERN", "^(a|b)[|]c$", true},
		{"NAME", "two words", true},
		{"MAIN_VERSION", "1.0.0", true},
		{"VERSION", "", false},
		{"MISSING", "", false},
	}
	for _, c := range cases {
		got, found := shellAssignmentValue(run, c.name)
		if got != c.want || found != c.wantFound {
			t.Errorf("shellAssignmentValue(%q)：預期 (%q, %v)，實際是 (%q, %v)", c.name, c.want, c.wantFound, got, found)
		}
	}
}

// allTexts 回傳節點底下所有純量的文字 (mapping 的鍵與值、清單的項目都算)，順序和檔案裡寫的相同。
func allTexts(node *yaml.Node) []string {
	if node == nil {
		return nil
	}
	var texts []string
	if node.Kind == yaml.ScalarNode {
		texts = append(texts, node.Value)
	}
	for _, child := range node.Content {
		texts = append(texts, allTexts(child)...)
	}
	return texts
}

// referencedNames 回傳 texts 裡所有被 pattern 比對到的名稱 (pattern 的第一個括號)，去除重複並排序。
func referencedNames(pattern *regexp.Regexp, texts []string) []string {
	seen := map[string]bool{}
	for _, text := range texts {
		for _, match := range pattern.FindAllStringSubmatch(text, -1) {
			seen[match[1]] = true
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

// githubGlobMatches 判斷 GitHub Actions 的 paths 篩選樣式是否符合某個檔案路徑 (以 repo 根目錄起算)：
// * 符合同一層內的任意字元 (不含斜線)，** 符合任意層，? 符合單一字元 (不含斜線)。
// 不支援 ! 開頭的排除樣式與 [] 字元集合，本專案的 workflow 沒有使用。
func githubGlobMatches(pattern, path string) bool {
	var expression strings.Builder
	expression.WriteString("^")
	for i := 0; i < len(pattern); i++ {
		switch {
		case strings.HasPrefix(pattern[i:], "**/"):
			expression.WriteString("(?:.*/)?")
			i += 2
		case strings.HasPrefix(pattern[i:], "**"):
			expression.WriteString(".*")
			i++
		case pattern[i] == '*':
			expression.WriteString("[^/]*")
		case pattern[i] == '?':
			expression.WriteString("[^/]")
		default:
			expression.WriteString(regexp.QuoteMeta(string(pattern[i])))
		}
	}
	expression.WriteString("$")
	matched, err := regexp.MatchString(expression.String(), path)
	return err == nil && matched
}

// anyGlobMatches 判斷 patterns 裡是否至少有一個樣式符合這個路徑。
func anyGlobMatches(patterns []string, path string) bool {
	return slices.ContainsFunc(patterns, func(pattern string) bool {
		return githubGlobMatches(pattern, path)
	})
}

// TestShellCommands 確認 shell 指令的切法：註解行略過、反斜線接續的行接起來、
// 指令以 ;、)、$( 為界切開、開頭的 if 與 ! 去掉、引號內的內容是同一個 token。
func TestShellCommands(t *testing.T) {
	run := strings.Join([]string{
		"# 註解行會被略過",
		"set -euo pipefail",
		"if DIGEST=$(aws ecr describe-images \\",
		"  --repository-name \"$NAME\" 2>\"$ERR\"); then",
		"  docker push \"$URI\"",
		"fi",
		"if ! grep -q 'Not Found' \"$ERR\"; then",
		"  exit 1",
		"fi",
		"jq '. + [1]' a.json > \"$TMP/b.json\"",
	}, "\n")
	want := [][]string{
		{"set", "-euo", "pipefail"},
		{"DIGEST="},
		{"aws", "ecr", "describe-images", "--repository-name", "$NAME", "2>$ERR"},
		{"docker", "push", "$URI"},
		{"grep", "-q", "Not Found", "$ERR"},
		{"exit", "1"},
		{"jq", ". + [1]", "a.json", ">", "$TMP/b.json"},
	}

	got := shellCommands(run)
	if !slices.EqualFunc(got, want, func(a, b []string) bool { return slices.Equal(a, b) }) {
		t.Errorf("shellCommands 切出的指令不符：\n實際 %q\n預期 %q", got, want)
	}

	if index := commandIndex(run, "docker", "push"); index != 3 {
		t.Errorf("docker push 應該是第 4 個指令 (位置 3)，實際位置是 %d", index)
	}
	if index := commandIndex(run, "docker", "pull"); index != -1 {
		t.Errorf("沒有 docker pull，位置應為 -1，實際是 %d", index)
	}
	if index := commandIndexAfter(run, 3, "exit", "1"); index != 5 {
		t.Errorf("位置 3 之後的第一個 exit 1 應該在位置 5，實際位置是 %d", index)
	}
	if index := commandIndexAfter(run, 5, "exit", "1"); index != -1 {
		t.Errorf("位置 5 之後沒有 exit 1，位置應為 -1，實際是 %d", index)
	}

	values, found := flagValues(got[2], "--repository-name")
	if !found || !slices.Equal(values, []string{"$NAME", "2>$ERR"}) {
		t.Errorf("flagValues 取到的值不符：%q (found=%v)", values, found)
	}
	if _, found := flagValues(got[2], "--query"); found {
		t.Errorf("沒有 --query 選項，flagValues 不該回報找到")
	}
}

// dockerAllowlistCase 是 TestDockerCommandsOutsideAllowlist 的一組 shell 內容與預期結果。
type dockerAllowlistCase struct {
	// run 是要檢查的 shell 內容。
	run string
	// wantTotal 是預期看到的 docker 指令總數。
	wantTotal int
	// wantViolations 是預期不在白名單內的指令 (每個指令是一串 token)，沒有時是 nil。
	wantViolations [][]string
}

// TestDockerCommandsOutsideAllowlist 確認 docker 白名單的比對規則：load、image inspect、tag、push、login 放行，
// run、exec、create、compose、build、save、image 的其他子指令、沒有子指令、先接全域選項的寫法一律不放行；
// 前面加 sudo、帶路徑、接在 $( 後面、以 && 接在別的指令後面的 docker 也會被檢查；引號內的文字與註解行不算指令。
func TestDockerCommandsOutsideAllowlist(t *testing.T) {
	cases := []dockerAllowlistCase{
		{"docker load --input \"$FILE\"", 1, nil},
		{"docker image inspect \"$IMAGE\" > /dev/null", 1, nil},
		{"if ! docker image inspect \"$IMAGE\"; then\n  exit 1\nfi", 1, nil},
		{"docker tag \"$LOCAL\" \"$REMOTE\"", 1, nil},
		{"docker push \"$REMOTE\"", 1, nil},
		{"docker login --username AWS --password-stdin \"$REGISTRY\"", 1, nil},
		{"docker run --rm busybox", 1, [][]string{{"docker", "run", "--rm", "busybox"}}},
		{"docker exec app ls", 1, [][]string{{"docker", "exec", "app", "ls"}}},
		{"docker create busybox", 1, [][]string{{"docker", "create", "busybox"}}},
		{"docker compose up", 1, [][]string{{"docker", "compose", "up"}}},
		{"docker-compose up", 1, [][]string{{"docker-compose", "up"}}},
		{"docker build .", 1, [][]string{{"docker", "build", "."}}},
		{"docker save app", 1, [][]string{{"docker", "save", "app"}}},
		{"docker image ls", 1, [][]string{{"docker", "image", "ls"}}},
		{"docker image", 1, [][]string{{"docker", "image"}}},
		{"docker", 1, [][]string{{"docker"}}},
		{"docker -H tcp://example.invalid:2375 load --input f", 1, [][]string{{"docker", "-H", "tcp://example.invalid:2375", "load", "--input", "f"}}},
		{"sudo docker run busybox", 1, [][]string{{"sudo", "docker", "run", "busybox"}}},
		{"/usr/bin/docker run busybox", 1, [][]string{{"/usr/bin/docker", "run", "busybox"}}},
		{"RESULT=$(docker run busybox)", 1, [][]string{{"docker", "run", "busybox"}}},
		{"docker save app | gzip > out.tar.gz", 1, [][]string{{"docker", "save", "app"}}},
		{"docker push \"$REMOTE\" && docker run busybox", 2, [][]string{{"docker", "run", "busybox"}}},
		{"echo \"docker run is not allowed\"", 0, nil},
		{"# docker run busybox", 0, nil},
	}
	for _, c := range cases {
		total, violations := dockerCommandsOutsideAllowlist(c.run)
		if total != c.wantTotal {
			t.Errorf("run %q：預期看到 %d 個 docker 指令，實際是 %d 個", c.run, c.wantTotal, total)
		}
		if !slices.EqualFunc(violations, c.wantViolations, func(a, b []string) bool { return slices.Equal(a, b) }) {
			t.Errorf("run %q：不在白名單內的指令不符：\n實際 %q\n預期 %q", c.run, violations, c.wantViolations)
		}
	}

	// 整個 job 的檢查：白名單內的指令通過 (這個檢查會在 job 沒有任何 docker 指令時失敗，所以這裡也確認它看得到指令)
	total, violations := dockerCommandsOutsideAllowlist("docker load --input \"$F\"\ndocker image inspect \"$I\" > /dev/null\ndocker tag a b\ndocker push b")
	if total != 4 || len(violations) != 0 {
		t.Errorf("deploy job 實際會用到的四種 docker 指令都必須通過白名單：看到 %d 個指令，不在白名單內的有 %q", total, violations)
	}
}

// expectProblem 確認一組問題清單符合預期：wantProblem 是空字串時，清單必須是空的 (全部通過)；
// 否則清單裡至少要有一項含有 wantProblem 這段文字。name 是案例名稱，只用在失敗訊息。
func expectProblem(t *testing.T, name string, problems []string, wantProblem string) {
	t.Helper()
	if wantProblem == "" {
		if len(problems) != 0 {
			t.Errorf("案例「%s」：預期全部通過，實際的問題是 %q", name, problems)
		}
		return
	}
	if !slices.ContainsFunc(problems, func(problem string) bool { return strings.Contains(problem, wantProblem) }) {
		t.Errorf("案例「%s」：預期有含「%s」的問題，實際的問題是 %q", name, wantProblem, problems)
	}
}

// stepProblemCase 是 TestPushAfterVerificationProblems 與 TestUnsafeFixesProblems 的一組步驟與預期結果。
type stepProblemCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// steps 是自動修正 job 的步驟。
	steps []stepView
	// wantProblem 是預期的問題裡必須含有的文字；空字串表示預期通過。
	wantProblem string
}

// redactCase 是 TestRedactDigits 的一組原文與遮蔽後的預期結果。
type redactCase struct {
	// text 是原文。
	text string
	// want 是遮蔽 6 位以上連續數字後的預期結果。
	want string
}

// TestRedactDigits 確認失敗訊息用的遮蔽函式：6 位以上的連續數字 (帳號 ID、ECR 網址開頭、IAM ARN 的帳號欄位) 換成 <連續數字>，
// 5 位以下的數字、版號與 ${{ secrets.AWS_ACCOUNT_ID }} 這類運算式不受影響。
// 測試用的「帳號 ID」在執行時才組出來，原始碼裡不寫任何看起來像帳號 ID 的數字。
func TestRedactDigits(t *testing.T) {
	digits := strings.Repeat("7", 12)
	cases := []redactCase{
		{"arn:aws:iam::" + digits + ":role/x", "arn:aws:iam::<連續數字>:role/x"},
		{digits + ".dkr.ecr.ap-northeast-1.amazonaws.com/repo", "<連續數字>.dkr.ecr.ap-northeast-1.amazonaws.com/repo"},
		{"帳號 " + digits + " 與 " + digits + strings.Repeat("7", 3), "帳號 <連續數字> 與 <連續數字>"},
		{"連續 5 位 12345，版號 1.6.2", "連續 5 位 12345，版號 1.6.2"},
		{"連續 6 位 " + strings.Repeat("7", 6), "連續 6 位 <連續數字>"},
		{"arn:aws:iam::${{ secrets.AWS_ACCOUNT_ID }}:role/x", "arn:aws:iam::${{ secrets.AWS_ACCOUNT_ID }}:role/x"},
	}
	for _, c := range cases {
		if got := redactDigits(c.text); got != c.want {
			t.Errorf("redactDigits(%q)：預期 %q，實際是 %q", c.text, c.want, got)
		}
	}

	command := []string{"aws", "--role-arn", "arn:aws:iam::" + digits + ":role/x"}
	if got := redactCommand(command); strings.Contains(got, digits) || !strings.Contains(got, "<連續數字>") {
		t.Errorf("redactCommand 必須遮蔽指令裡的連續數字，實際是 %s", got)
	}
	if got := redactCommands([][]string{command}); strings.Contains(got, digits) || !strings.Contains(got, "<連續數字>") {
		t.Errorf("redactCommands 必須遮蔽指令裡的連續數字，實際是 %s", got)
	}
	got := redactAll([]string{digits, "abc"})
	if !slices.Equal(got, []string{"<連續數字>", "abc"}) {
		t.Errorf("redactAll 必須對每一項遮蔽連續數字，實際是 %q", got)
	}
}

// githubOutputCase 是 TestGitHubOutputProblems 的一組 shell 內容與預期結果。
type githubOutputCase struct {
	// run 是要檢查的 shell 內容。
	run string
	// wantWrites 是預期看到的「出現 GITHUB_OUTPUT 或 ::set-output」的行數。
	wantWrites int
	// wantProblems 是預期不合規的行 (前後空白已去掉)，全部合規時是 nil。
	wantProblems []string
}

// TestGitHubOutputProblems 確認步驟輸出寫法的比對規則 (允許的名稱是 digest 與 image_tag)：
// 單獨一行的 echo "<允許的名稱>=<值>" >> "$GITHUB_OUTPUT" 通過 (含反斜線接續的行)；
// >> 後面沒有空白、printf、{ ...; } 區塊、tee -a、${GITHUB_OUTPUT}、不在允許清單的名稱、名稱來自變數、
// 一行寫多個指令、cat 檔案進去、經由變數轉手、註解行提到 GITHUB_OUTPUT、已棄用的 ::set-output，全部判定失敗。
func TestGitHubOutputProblems(t *testing.T) {
	allowed := []string{"digest", "image_tag"}
	cases := []githubOutputCase{
		// 合規的寫法
		{"echo \"digest=${DIGEST}\" >> \"$GITHUB_OUTPUT\"", 1, nil},
		{"set -euo pipefail\n  echo \"image_tag=${IMAGE_TAG}\" >> \"$GITHUB_OUTPUT\"\nexit 0", 1, nil},
		{"echo \"digest=${DIGEST}\" \\\n  >> \"$GITHUB_OUTPUT\"", 1, nil},
		{"echo \"digest=${DIGEST}\" >> \"$GITHUB_OUTPUT\"\necho \"image_tag=${IMAGE_TAG}\" >> \"$GITHUB_OUTPUT\"", 2, nil},
		{"echo \"沒有寫入步驟輸出\"", 0, nil},
		// 五種會被舊檢查略過的寫法
		{"echo \"digest=${DIGEST}\" >>\"$GITHUB_OUTPUT\"", 1, []string{"echo \"digest=${DIGEST}\" >>\"$GITHUB_OUTPUT\""}},
		{"printf 'digest=%s\\n' \"$DIGEST\" >> \"$GITHUB_OUTPUT\"", 1, []string{"printf 'digest=%s\\n' \"$DIGEST\" >> \"$GITHUB_OUTPUT\""}},
		{"{\n  echo \"digest=${DIGEST}\"\n  echo \"image_tag=${IMAGE_TAG}\"\n} >> \"$GITHUB_OUTPUT\"", 1, []string{"} >> \"$GITHUB_OUTPUT\""}},
		{"echo \"digest=${DIGEST}\" | tee -a \"$GITHUB_OUTPUT\"", 1, []string{"echo \"digest=${DIGEST}\" | tee -a \"$GITHUB_OUTPUT\""}},
		{"echo \"digest=${DIGEST}\" >> \"${GITHUB_OUTPUT}\"", 1, []string{"echo \"digest=${DIGEST}\" >> \"${GITHUB_OUTPUT}\""}},
		// 其他不合規的寫法
		{"echo \"api_id=${API_ID}\" >> \"$GITHUB_OUTPUT\"", 1, []string{"echo \"api_id=${API_ID}\" >> \"$GITHUB_OUTPUT\""}},
		{"echo \"${KEY}=${VALUE}\" >> \"$GITHUB_OUTPUT\"", 1, []string{"echo \"${KEY}=${VALUE}\" >> \"$GITHUB_OUTPUT\""}},
		{"echo \"digest\" >> \"$GITHUB_OUTPUT\"", 1, []string{"echo \"digest\" >> \"$GITHUB_OUTPUT\""}},
		{"echo -e \"digest=1\" >> \"$GITHUB_OUTPUT\"", 1, []string{"echo -e \"digest=1\" >> \"$GITHUB_OUTPUT\""}},
		{"echo \"digest=1\" >> \"$GITHUB_OUTPUT\"; echo \"api_id=2\" >> \"$GITHUB_OUTPUT\"", 1, []string{"echo \"digest=1\" >> \"$GITHUB_OUTPUT\"; echo \"api_id=2\" >> \"$GITHUB_OUTPUT\""}},
		{"cat result.txt >> \"$GITHUB_OUTPUT\"", 1, []string{"cat result.txt >> \"$GITHUB_OUTPUT\""}},
		{"OUT=\"$GITHUB_OUTPUT\"\necho \"digest=1\" >> \"$OUT\"", 1, []string{"OUT=\"$GITHUB_OUTPUT\""}},
		{"# 寫入 $GITHUB_OUTPUT", 1, []string{"# 寫入 $GITHUB_OUTPUT"}},
		{"echo \"::set-output name=digest::${DIGEST}\"", 1, []string{"echo \"::set-output name=digest::${DIGEST}\""}},
		{"echo \"digest=1\nfoo=2\" >> \"$GITHUB_OUTPUT\"", 1, []string{"foo=2\" >> \"$GITHUB_OUTPUT\""}},
	}
	for _, c := range cases {
		writes, problems := githubOutputProblems(c.run, allowed)
		if writes != c.wantWrites {
			t.Errorf("run %q：預期有 %d 行寫入步驟輸出，實際是 %d 行", c.run, c.wantWrites, writes)
		}
		if !slices.Equal(problems, c.wantProblems) {
			t.Errorf("run %q：不合規的行不符：\n實際 %q\n預期 %q", c.run, problems, c.wantProblems)
		}
	}

	// 步驟層級：不在允許清單的步驟只要寫入步驟輸出就失敗，在清單內的步驟只能寫自己的名稱
	if _, problems := githubOutputProblems("echo \"digest=1\" >> \"$GITHUB_OUTPUT\"", nil); len(problems) != 1 {
		t.Errorf("沒有任何允許名稱時，任何寫入步驟輸出的行都必須失敗，實際不合規的行是 %q", problems)
	}
	if _, problems := githubOutputProblems("echo \"image_tag=1\" >> \"$GITHUB_OUTPUT\"", []string{"digest"}); len(problems) != 1 {
		t.Errorf("名稱不在該步驟允許的清單 (只有 digest) 時必須失敗，實際不合規的行是 %q", problems)
	}
}

// TestConditionClauses 確認 if 條件以 && 切開、空白被壓平、外層的 ${{ }} 被去掉。
func TestConditionClauses(t *testing.T) {
	got := conditionClauses("  a.b  ==  'x' &&\n  c.d == 'y'  ")
	if want := []string{"a.b == 'x'", "c.d == 'y'"}; !slices.Equal(got, want) {
		t.Errorf("條件切出的結果不符：實際 %q，預期 %q", got, want)
	}
	got = conditionClauses("${{ a == 'x' && b == 'y' }}")
	if want := []string{"a == 'x'", "b == 'y'"}; !slices.Equal(got, want) {
		t.Errorf("含 ${{ }} 的條件切出的結果不符：實際 %q，預期 %q", got, want)
	}
}

// globCase 是 TestGitHubGlobMatches 的一組樣式、路徑與預期結果。
type globCase struct {
	// pattern 是 paths 篩選用的 glob 樣式。
	pattern string
	// path 是要比對的檔案路徑。
	path string
	// want 是預期是否符合。
	want bool
}

// TestGitHubGlobMatches 確認 paths 篩選樣式的比對規則：* 不跨資料夾，** 跨資料夾，? 是單一字元，其餘字元照字面比對。
func TestGitHubGlobMatches(t *testing.T) {
	cases := []globCase{
		{"apps/backend/**", "apps/backend/src/app.py", true},
		{"apps/backend/**", "apps/backend-go/main.go", false},
		{"infra/**", "infra/ai-parser.yaml", true},
		{"infra/photo-resources.yaml", "infra/photo-resources.yaml", true},
		{"infra/photo-resources.yaml", "infra/ai-parser.yaml", false},
		{"infra/photo-resources.yaml", "infra/photo-resourcesxyaml", false},
		{"infra/contract/*.go", "infra/contract/conditions.go", true},
		{"infra/contract/*.go", "infra/contract/shared/helpers_test.go", false},
		{"**/*.md", "docs/a/b.md", true},
		{"**/*.md", "a.md", true},
		{"a?c", "abc", true},
		{"a?c", "a/c", false},
	}
	for _, c := range cases {
		if got := githubGlobMatches(c.pattern, c.path); got != c.want {
			t.Errorf("樣式 %q 比對 %q：預期 %v，實際 %v", c.pattern, c.path, c.want, got)
		}
	}
	if !anyGlobMatches([]string{"a/*", "b/**"}, "b/c/d") {
		t.Errorf("anyGlobMatches 應該在任一樣式符合時回傳 true")
	}
	if anyGlobMatches([]string{"a/*", "b/**"}, "c/d") {
		t.Errorf("anyGlobMatches 在沒有任何樣式符合時應回傳 false")
	}
}

// goTestCommandCase 是 TestGoTestCommandProblem 的一組說明、workflow 裡的 run 內容、預期的套件與預期結果。
type goTestCommandCase struct {
	// name 是案例說明，只用在失敗訊息。
	name string
	// run 是 workflow 步驟的 run 內容，裡面必須剛好有一個 go test 指令；測試會用 findCommands 切出指令，和各 CI 的看守測試取得指令的方式相同。
	run string
	// packages 是預期的套件 (依序列出)，也就是傳給 goTestCommandProblem 的第二個起的參數。
	packages []string
	// wantAccepted 是預期指令是否被接受 (逐字等於 go test -race -count=1 <套件…>)。
	wantAccepted bool
}

// TestGoTestCommandProblem 確認 go test 指令的逐字比對：
// 只有 go test -race -count=1 <預期的套件，依序> 被接受，涵蓋單一套件、根套件加子套件 (. ./platform) 與整個模組 (./...)；
// 少了 -count=1，寫成 -count=2 或把 -count 的值寫成分開的 token，多加 -run=^$ (一個測試都不執行)、-short、-v，把 -run 的值寫成分開的 token，
// 少了 -race，少列根套件 (.)，多列套件，套件順序不同，套件與預期不同，沒有套件，選項順序不同，一律拒絕。
// 拒絕時的說明必須含實際的指令與預期的指令，失敗訊息才看得出是哪一個；實際的指令含 6 位以上的連續數字時，說明只能顯示遮蔽後的 <連續數字>，不印出原值 (這種情況在表格之後另外檢查)。
func TestGoTestCommandProblem(t *testing.T) {
	// withRoot 是根套件加上一個子套件的預期套件清單 (根套件是 infra/contract 的最上層，寫成 .)
	withRoot := []string{".", "./platform"}
	cases := []goTestCommandCase{
		// 接受的寫法：單一套件
		{"平台的子套件", "go test -race -count=1 ./platform", []string{"./platform"}, true},
		{"共用模板的子套件", "go test -race -count=1 ./shared", []string{"./shared"}, true},
		{"AI 解析器的子套件", "go test -race -count=1 ./aiparser", []string{"./aiparser"}, true},
		{"整個模組", "go test -race -count=1 ./...", []string{"./..."}, true},
		{"行尾反斜線接續的寫法，切出來的指令相同", "go test -race -count=1 \\\n  ./platform", []string{"./platform"}, true},
		// 接受的寫法：多個套件，依序列出
		{"根套件加平台的子套件", "go test -race -count=1 . ./platform", withRoot, true},
		{"根套件加共用模板的子套件", "go test -race -count=1 . ./shared", []string{".", "./shared"}, true},
		{"根套件加 AI 解析器的子套件", "go test -race -count=1 . ./aiparser", []string{".", "./aiparser"}, true},
		{"多個套件的行尾反斜線接續寫法", "go test -race -count=1 \\\n  . \\\n  ./platform", withRoot, true},
		// -count 不對
		{"少了 -count=1：Go 會沿用上次的測試結果", "go test -race ./platform", []string{"./platform"}, false},
		{"根套件加子套件，少了 -count=1", "go test -race . ./platform", withRoot, false},
		{"-count=2：不是 -count=1", "go test -race -count=2 . ./platform", withRoot, false},
		{"-count=0：也是不接受的寫法", "go test -race -count=0 . ./platform", withRoot, false},
		{"-count 的值寫成分開的 token", "go test -race -count 1 . ./platform", withRoot, false},
		// 加上其他選項
		{"加上 -run=^$：一個測試都不執行", "go test -race -count=1 -run=^$ . ./platform", withRoot, false},
		{"-run 的值寫成分開的 token", "go test -race -count=1 -run '^$' . ./platform", withRoot, false},
		{"加上 -short：略過耗時的測試", "go test -race -count=1 -short . ./platform", withRoot, false},
		{"加上 -v", "go test -race -count=1 -v ./platform", []string{"./platform"}, false},
		// 套件不對
		{"少列 . (根套件)", "go test -race -count=1 ./platform", withRoot, false},
		{"多列一個套件", "go test -race -count=1 . ./platform ./shared", withRoot, false},
		{"單一套件的預期卻多列一個", "go test -race -count=1 ./platform ./shared", []string{"./platform"}, false},
		{"套件順序不同", "go test -race -count=1 ./platform .", withRoot, false},
		{"套件與預期不同", "go test -race -count=1 . ./shared", withRoot, false},
		{"預期整個模組卻只測一個子套件", "go test -race -count=1 ./platform", []string{"./..."}, false},
		{"預期整個模組卻只列根套件與一個子套件", "go test -race -count=1 . ./platform", []string{"./..."}, false},
		{"預期子套件卻測整個模組", "go test -race -count=1 ./...", []string{"./platform"}, false},
		{"沒有套件", "go test -race -count=1", withRoot, false},
		// 少了 -race 或順序不同
		{"少了 -race", "go test -count=1 . ./platform", withRoot, false},
		{"-race 與 -count=1 的順序不同", "go test -count=1 -race . ./platform", withRoot, false},
		{"選項與套件的順序不同", "go test -count=1 ./platform -race", []string{"./platform"}, false},
	}
	for _, c := range cases {
		commands := findCommands(c.run, "go", "test")
		if len(commands) != 1 {
			t.Errorf("案例「%s」：run %q 必須剛好有一個 go test 指令，實際有 %d 個", c.name, c.run, len(commands))
			continue
		}
		problem := goTestCommandProblem(commands[0], c.packages...)
		if accepted := problem == ""; accepted != c.wantAccepted {
			t.Errorf("案例「%s」：run %q 對套件 %q 預期被接受是 %v，實際的說明是 %q", c.name, c.run, c.packages, c.wantAccepted, problem)
			continue
		}
		// 拒絕時的說明必須含實際的指令與預期的指令，看失敗訊息就知道差在哪裡
		if !c.wantAccepted {
			actual := strings.Join(commands[0], " ")
			if want := "go test -race -count=1 " + strings.Join(c.packages, " "); !strings.Contains(problem, actual) || !strings.Contains(problem, want) {
				t.Errorf("案例「%s」：拒絕的說明必須同時含實際的指令 %q 與預期的指令 %q，實際的說明是 %q", c.name, actual, want, problem)
			}
		}
	}

	// digits 是 12 位數字，和 AWS 帳號 ID 的長度相同；實際的指令帶了它，說明必須是拒絕的，而且不能印出原值 (CI 的 log 是公開的)
	digits := "123456789012"
	// withDigits 是參數含 digits 的 go test 指令，預期的套件是整個模組
	withDigits := []string{"go", "test", "-race", "-count=1", "./" + digits}
	// digitsProblem 是拒絕 withDigits 時的說明；被接受時是空字串
	digitsProblem := goTestCommandProblem(withDigits, "./...")
	if digitsProblem == "" {
		t.Errorf("指令的參數含 12 位數字時必須被拒絕，實際卻被接受了")
		return
	}
	if strings.Contains(digitsProblem, digits) {
		t.Errorf("拒絕的說明不能印出 12 位數字的原值 (CI 的 log 是公開的)，實際的說明是 %q", digitsProblem)
	}
	if !strings.Contains(digitsProblem, "<連續數字>") {
		t.Errorf("拒絕的說明應該以 <連續數字> 取代 12 位數字，實際的說明是 %q", digitsProblem)
	}
}

// exactRunCase 是 TestExactRunProblem 的一組說明、步驟的 run、預期的指令與預期結果。
type exactRunCase struct {
	// name 是案例說明，只用在失敗訊息。
	name string
	// run 是 workflow 步驟的 run 內容原文 (含換行與行尾的反斜線)。
	run string
	// expected 是預期的指令，也就是傳給 exactRunProblem 的第二個參數。
	expected string
	// wantAccepted 是預期 run 是否被接受 (去掉前後空白、把反斜線續行接回一行之後逐字等於 expected)。
	wantAccepted bool
	// wantActual 是預期被拒絕時，說明裡「實際是」後面整理過的 run 內容 (以 %q 印出的樣子比對)；被接受的案例是空字串，不檢查。
	wantActual string
}

// TestExactRunProblem 確認步驟 run 的逐字比對 (去掉前後空白、把反斜線續行接回一行之後必須等於預期的指令)：
// 接受單行 (含前後空白、結尾換行、前後的空白行、行內多個空白與 tab) 與反斜線續行寫法 (續行有縮排，或前一行尾端有空白隔開參數，都接受)，go test 與 cfn-lint 兩種指令都涵蓋；
// 拒絕指令前面加 exit 0 (分行或以 ; 接在同一行)、後面加 || true 或 ; true (含接在續行之後)、多一行其他指令 (前面或後面)、以 set +e 開頭、
// 前面多一行註解、反斜線後面還有空白 (不算續行)、反斜線緊接著前一個字且下一行沒有縮排 (接回後黏成另一個參數，例如 . 接上 ./platform 變成 ../platform)、
// 以不換行空格 (U+00A0) 分隔的指令、空的 run，以及指令本身和預期不同 (少了 -count=1、cfn-lint 多一個檔案)。
// 拒絕時的說明必須含預期的指令與整理後實際的內容，失敗訊息才看得出差在哪裡，而且不能印出 6 位以上的連續數字。
func TestExactRunProblem(t *testing.T) {
	// goTestRun 是 Platform CI 契約測試步驟預期的 run
	const goTestRun = "go test -race -count=1 . ./platform"
	// cfnLintRun 是 Platform CI 模板檢查步驟預期的 run
	const cfnLintRun = "cfn-lint infra/platform/*.yaml"

	cases := []exactRunCase{
		// 接受：單行
		{"單行", goTestRun, goTestRun, true, ""},
		{"YAML 區塊文字結尾多一個換行", goTestRun + "\n", goTestRun, true, ""},
		{"前後有空白", "  " + goTestRun + "  \n", goTestRun, true, ""},
		{"前後有空白行", "\n\n" + goTestRun + "\n\n", goTestRun, true, ""},
		{"行內有多個空白與 tab", "go  test\t-race -count=1   . ./platform", goTestRun, true, ""},
		{"cfn-lint 單行", cfnLintRun, cfnLintRun, true, ""},
		// 接受：反斜線續行
		{"反斜線續行，後面的行有縮排", "go test -race -count=1 \\\n  . ./platform\n", goTestRun, true, ""},
		{"每個參數都以反斜線續行", "go test \\\n  -race \\\n  -count=1 \\\n  . \\\n  ./platform\n", goTestRun, true, ""},
		{"cfn-lint 兩組樣式以反斜線續行", "cfn-lint \\\n  infra/*.yaml \\\n  infra/platform/*.yaml", "cfn-lint infra/*.yaml infra/platform/*.yaml", true, ""},
		// 接受：反斜線續行的縮排用 tab，或前一行尾端有空白、續行沒有縮排，都是正常的寫法
		{"反斜線續行，後面的行以 tab 縮排", "go test -race -count=1 \\\n\t. ./platform\n", goTestRun, true, ""},
		{"反斜線續行沒有縮排，但反斜線前有空白", "go test -race -count=1 \\\n. ./platform", goTestRun, true, ""},
		// 拒絕：前面加 exit 0 或 set +e
		{"前面加 exit 0 (分成兩行)", "exit 0\n" + goTestRun, goTestRun, false, "exit 0\n" + goTestRun},
		{"前面加 exit 0 (以 ; 接在同一行)", "exit 0; " + goTestRun, goTestRun, false, "exit 0; " + goTestRun},
		{"以 set +e 開頭", "set +e\n" + goTestRun, goTestRun, false, "set +e\n" + goTestRun},
		// 拒絕：後面加 || true 或 ; true
		{"後面加 || true", goTestRun + " || true", goTestRun, false, goTestRun + " || true"},
		{"後面加 ; true", goTestRun + "; true", goTestRun, false, goTestRun + "; true"},
		{"以反斜線續行接上 || true", goTestRun + " \\\n  || true", goTestRun, false, goTestRun + " || true"},
		// 拒絕：多一行其他指令或註解
		{"後面多一行其他指令", goTestRun + "\necho done\n", goTestRun, false, goTestRun + "\necho done"},
		{"前面多一行其他指令", "echo start\n" + goTestRun, goTestRun, false, "echo start\n" + goTestRun},
		{"前面多一行註解", "# 先跑測試\n" + goTestRun, goTestRun, false, "# 先跑測試\n" + goTestRun},
		{"反斜線後面還有空白不算續行", "go test -race -count=1 \\ \n. ./platform", goTestRun, false, "go test -race -count=1 \\\n. ./platform"},
		{"run 是空的", "", goTestRun, false, ""},
		// 拒絕：續行接回後黏成另一個參數，或分隔的不是空格與 tab
		{"反斜線緊接著 . 且下一行沒有縮排 (bash 會收到 ../platform)", "go test -race -count=1 .\\\n./platform", goTestRun, false, "go test -race -count=1 ../platform"},
		// 每個空格都換成不換行空格 (U+00A0)，bash 不把它當成分隔，整段指令會是一個參數；這裡用 rune 轉換寫出，原始碼裡不放不可見的字元
		{"以不換行空格 (U+00A0) 分隔的指令", strings.ReplaceAll(goTestRun, " ", string(rune(0xa0))), goTestRun, false, strings.ReplaceAll(goTestRun, " ", string(rune(0xa0)))},
		// 拒絕：指令本身和預期不同
		{"少了 -count=1", "go test -race . ./platform", goTestRun, false, "go test -race . ./platform"},
		{"cfn-lint 後面加 || true", cfnLintRun + " || true", cfnLintRun, false, cfnLintRun + " || true"},
		{"cfn-lint 前面加 exit 0", "exit 0\n" + cfnLintRun, cfnLintRun, false, "exit 0\n" + cfnLintRun},
		{"cfn-lint 多檢查一組樣式", cfnLintRun + " infra/*.yaml", cfnLintRun, false, cfnLintRun + " infra/*.yaml"},
	}
	for _, c := range cases {
		problem := exactRunProblem(c.run, c.expected)
		if accepted := problem == ""; accepted != c.wantAccepted {
			t.Errorf("案例「%s」：run %q 對預期的指令 %q 預期被接受是 %v，實際的說明是 %q", c.name, c.run, c.expected, c.wantAccepted, problem)
			continue
		}
		if c.wantAccepted {
			continue
		}
		// 拒絕時的說明必須含預期的指令與整理後實際的內容
		for _, want := range []string{fmt.Sprintf("%q", c.expected), fmt.Sprintf("%q", c.wantActual)} {
			if !strings.Contains(problem, want) {
				t.Errorf("案例「%s」：拒絕的說明必須含 %s，實際的說明是 %q", c.name, want, problem)
			}
		}
	}

	// 說明不能印出 6 位以上的連續數字 (run 來自 workflow，CI 的 log 是公開的)
	digits := strings.Repeat("7", 12)
	if problem := exactRunProblem("aws sts get-caller-identity --account "+digits, goTestRun); problem == "" || strings.Contains(problem, digits) {
		t.Errorf("run 含 6 位以上的連續數字時必須被拒絕，而且說明不能印出它，實際的說明是 %q", problem)
	}
}

// goTestStepCase 是 TestGoTestStepProblems 的一組說明、go test 步驟的 run、預期的套件與預期結果。
type goTestStepCase struct {
	// name 是案例說明，只用在失敗訊息。
	name string
	// run 是 go test 所在步驟的 run 內容原文；裡面必須剛好有一個 go test 指令，測試會用 collectGoTestCommands 取得指令，和各 CI 的看守測試取得指令的方式相同。
	run string
	// packages 是預期的套件 (依序列出)，也就是傳給 goTestStepProblems 的第二個起的參數。
	packages []string
	// wantProblem 是預期的問題裡必須含有的文字；空字串表示預期通過。
	wantProblem string
	// wantCount 是預期回報的問題數量；預期通過時是 0。
	wantCount int
}

// TestGoTestStepProblems 確認 go test 步驟的檢查同時看指令與 run 全文：
// 指令與 run 都逐字等於 go test -race -count=1 <套件…> (單行、反斜線續行) 時通過；
// 指令本身是對的，但 run 前面加 exit 0 或 set +e、後面加 || true 或 ; true、多一行其他指令時，只有 run 全文的檢查抓得到，說明要指出第幾個步驟與實際的 run；
// 指令本身就不符時只回報指令的問題 (run 一定也不符，不重複回報)。
func TestGoTestStepProblems(t *testing.T) {
	// withRoot 是根套件加上一個子套件的預期套件清單
	withRoot := []string{".", "./platform"}
	// goTestRun 是 withRoot 對應的 run
	const goTestRun = "go test -race -count=1 . ./platform"
	// wantRunProblem 是 run 全文不符時說明開頭的固定文字 (步驟位置與說明的開頭)
	const wantRunProblem = "第 2 個步驟 (Run platform contract tests)：步驟的 run 必須只有一個指令"

	cases := []goTestStepCase{
		{"單行", goTestRun, withRoot, "", 0},
		{"反斜線續行", "go test -race -count=1 \\\n  . \\\n  ./platform\n", withRoot, "", 0},
		{"指令對，但前面加 exit 0", "exit 0\n" + goTestRun, withRoot, wantRunProblem, 1},
		{"指令對，但說明含實際的 run", "exit 0\n" + goTestRun, withRoot, "exit 0\\ngo test", 1},
		{"指令對，但以 set +e 開頭", "set +e\n" + goTestRun, withRoot, wantRunProblem, 1},
		{"指令對，但後面加 || true", goTestRun + " || true", withRoot, wantRunProblem, 1},
		{"指令對，但後面加 ; true", goTestRun + "; true", withRoot, wantRunProblem, 1},
		{"指令對，但後面多一行其他指令", goTestRun + "\necho done", withRoot, wantRunProblem, 1},
		{"指令少了 -count=1，只回報指令的問題", "go test -race . ./platform", withRoot, "go test 指令必須逐字等於", 1},
		{"指令少了 -count=1 又加 exit 0，仍只回報指令的問題", "exit 0\ngo test -race . ./platform", withRoot, "go test 指令必須逐字等於", 1},
		{"預期的套件不同", goTestRun, []string{"./..."}, "go test 指令必須逐字等於", 1},
	}
	for _, c := range cases {
		// step 是 go test 所在的步驟，排在第 2 個 (Index 從 0 開始)
		step := stepView{Index: 1, Name: "Run platform contract tests", Run: c.run}
		invocations := collectGoTestCommands([]stepView{step})
		if len(invocations) != 1 {
			t.Errorf("案例「%s」：run %q 必須剛好有一個 go test 指令，實際有 %d 個", c.name, c.run, len(invocations))
			continue
		}
		problems := goTestStepProblems(invocations[0], c.packages...)
		expectProblem(t, c.name, problems, c.wantProblem)
		if len(problems) != c.wantCount {
			t.Errorf("案例「%s」：預期有 %d 個問題，實際有 %d 個：%q", c.name, c.wantCount, len(problems), problems)
		}
	}
}

// envViewCase 是 TestEnvViewOf 的一組 workflow 或 job 的 YAML 與預期讀出的 env。
type envViewCase struct {
	// name 是案例說明，只用在失敗訊息。
	name string
	// owner 是 workflow 最上層或 job 的 mapping 內容 (YAML 文字)。
	owner string
	// want 是預期讀出的 env。
	want envView
}

// TestEnvViewOf 確認從 workflow 或 job 的節點讀出 env：
// 沒有 env、env 是空的 mapping、env 後面沒有內容或寫成 ~ 時都沒有任何環境變數；
// env 是 mapping 時依檔案裡的順序列出名稱 (值是運算式也照列)；
// 整個 env 寫成運算式或清單時回傳 Unreadable 與原文，讓 goFlagsProblems 看得到它；
// 只有步驟底下有 env 時，job 層級仍然沒有 env (步驟自己的 env 不算 job 層級)。
func TestEnvViewOf(t *testing.T) {
	cases := []envViewCase{
		{"沒有 env", "runs-on: ubuntu-latest\n", envView{}},
		{"env 是空的 mapping", "env: {}\nruns-on: ubuntu-latest\n", envView{}},
		{"env 後面沒有內容", "env:\nruns-on: ubuntu-latest\n", envView{}},
		{"env 寫成 ~", "env: ~\nruns-on: ubuntu-latest\n", envView{}},
		{"env 逐項列出", "env:\n  CI: \"true\"\n  GOFLAGS: -run=^$\nruns-on: ubuntu-latest\n", envView{Names: []string{"CI", "GOFLAGS"}}},
		{"環境變數的值是運算式，名稱仍列出", "env:\n  EXTRA: ${{ vars.EXTRA }}\nruns-on: ubuntu-latest\n", envView{Names: []string{"EXTRA"}}},
		{"整個 env 是運算式", "env: ${{ fromJSON(vars.EXTRA_ENV) }}\nruns-on: ubuntu-latest\n", envView{Unreadable: true, Raw: "${{ fromJSON(vars.EXTRA_ENV) }}"}},
		{"env 是清單 (無法辨識的寫法)", "env:\n  - GOFLAGS=-run=^$\nruns-on: ubuntu-latest\n", envView{Unreadable: true, Raw: "(無法辨識的寫法)"}},
		{"只有步驟有 env，job 層級是空的", "runs-on: ubuntu-latest\nsteps:\n  - run: echo ok\n    env:\n      GOFLAGS: -run=^$\n", envView{}},
	}
	for _, c := range cases {
		var document yaml.Node
		if err := yaml.Unmarshal([]byte(c.owner), &document); err != nil {
			t.Fatalf("案例「%s」解析 YAML 失敗：%v", c.name, err)
		}
		if document.Kind != yaml.DocumentNode || len(document.Content) != 1 {
			t.Fatalf("案例「%s」的 YAML 必須是單一份文件", c.name)
		}
		got := envViewOf(document.Content[0])
		if !slices.Equal(got.Names, c.want.Names) || got.Unreadable != c.want.Unreadable || got.Raw != c.want.Raw {
			t.Errorf("案例「%s」：預期讀出 %+v，實際是 %+v", c.name, c.want, got)
		}
	}
}

// goFlagsCase 是 TestGoFlagsProblems 的一組各層級的 env、job 的步驟與預期結果。
type goFlagsCase struct {
	// name 是案例說明，只用在失敗訊息。
	name string
	// workflowEnv 是 workflow 層級的 env。
	workflowEnv envView
	// jobEnv 是 job 層級的 env。
	jobEnv envView
	// steps 是 go test 所在那個 job 的所有步驟。
	steps []stepView
	// wantProblems 是預期依序回報的問題各自必須含有的文字，問題的數量也必須剛好相同；預期通過時是 nil。
	// 回報的順序固定：workflow 層級的 env、job 層級的 env，然後依步驟的順序，每個步驟先 env 再 run。
	wantProblems []string
}

// TestGoFlagsProblems 確認 go test 所在的 job 不會被 GOFLAGS 改掉測試的參數：
// 三層 (workflow、job、步驟) 的 env 都沒有 GOFLAGS，而且所有步驟的 run 都沒提到它時通過
// (只提到別的 Go 環境變數，或 env 名稱只是開頭像 GOFLAGS_NOTE 的，都不算)；
// workflow、job、go test 步驟與另一個步驟各自的 env 設了 GOFLAGS: -run=^$ 都要回報，env 的鍵寫成小寫的 goflags 也要回報；
// 前一個步驟以 echo "GOFLAGS=-run=^$" >> "$GITHUB_ENV" 或 go env -w GOFLAGS=-run=^$ 寫入也要回報，
// run 裡 GOFLAGS 被引號隔開 (GO""FLAGS) 或被反斜線續行隔開、寫成小寫時同樣要回報；
// workflow 或 job 層級的 env 整個是運算式 (看不出有沒有 GOFLAGS) 要回報；
// 同時有多個問題時依 workflow、job、步驟的順序全部回報；訊息裡的步驟名稱與無法讀取的 env 原文要遮蔽 6 位以上的連續數字。
func TestGoFlagsProblems(t *testing.T) {
	// setup 與 goTest 是 job 的兩個步驟 (設定 Go、執行 go test)，都沒有碰 GOFLAGS，各案例只改它們和正確寫法不同的地方
	setup := stepView{Index: 0, Name: "Set up Go", Uses: "actions/setup-go@v6"}
	goTest := stepView{Index: 1, Name: "Run tests", Run: "go test -race -count=1 . ./platform"}
	// withEnv 與 withRun 回傳只改步驟 env 或 run 的步驟複本；withEnv 把 name 這個環境變數設成 -run=^$
	withEnv := func(step stepView, name string) stepView {
		step.Env = map[string]string{name: "-run=^$"}
		return step
	}
	withRun := func(step stepView, run string) stepView {
		step.Run = run
		return step
	}
	// plainEnv 是沒有 GOFLAGS 的 workflow 或 job 層級 env；goFlagsEnv 是有 GOFLAGS 的
	plainEnv := envView{Names: []string{"CI", "TZ"}}
	goFlagsEnv := envView{Names: []string{"CI", "GOFLAGS"}}
	// expressionEnv 是整個寫成運算式、看不出裡面有什麼的 env
	expressionEnv := envView{Unreadable: true, Raw: "${{ fromJSON(vars.EXTRA_ENV) }}"}
	// digits 在執行時才組出 12 位數字，原始碼裡不寫任何看起來像帳號 ID 的數字
	digits := strings.Repeat("7", 12)

	cases := []goFlagsCase{
		// 通過
		{"三層都沒有 env", envView{}, envView{}, []stepView{setup, goTest}, nil},
		{"三層都有 env，但都沒有 GOFLAGS", plainEnv, plainEnv, []stepView{withEnv(setup, "CGO_ENABLED"), withEnv(goTest, "GOCACHE")}, nil},
		{"步驟 env 的名稱只是開頭像 GOFLAGS (GOFLAGS_NOTE) 不算", envView{}, envView{}, []stepView{withEnv(setup, "GOFLAGS_NOTE"), goTest}, nil},
		{"run 只提到別的 Go 環境變數 (GOTOOLCHAIN) 不算", envView{}, envView{}, []stepView{withRun(setup, "go env -w GOTOOLCHAIN=local"), goTest}, nil},

		// 各層級的 env 設了 GOFLAGS
		{"workflow 層級的 env 設了 GOFLAGS", goFlagsEnv, envView{}, []stepView{setup, goTest}, []string{"繼承 workflow 層級的 env，那裡設了 GOFLAGS"}},
		{"job 層級的 env 設了 GOFLAGS", envView{}, goFlagsEnv, []stepView{setup, goTest}, []string{"繼承 job 層級的 env，那裡設了 GOFLAGS"}},
		{"go test 步驟的 env 設了 GOFLAGS", envView{}, envView{}, []stepView{setup, withEnv(goTest, "GOFLAGS")}, []string{"第 2 個步驟 (Run tests) 的 env 設了 GOFLAGS"}},
		{"另一個步驟的 env 設了 GOFLAGS", envView{}, envView{}, []stepView{withEnv(setup, "GOFLAGS"), goTest}, []string{"第 1 個步驟 (Set up Go) 的 env 設了 GOFLAGS"}},
		{"步驟 env 的鍵寫成小寫 goflags", envView{}, envView{}, []stepView{withEnv(setup, "goflags"), goTest}, []string{"第 1 個步驟 (Set up Go) 的 env 設了 GOFLAGS"}},
		{"job 層級 env 的鍵寫成小寫 goflags", envView{}, envView{Names: []string{"goflags"}}, []stepView{setup, goTest}, []string{"繼承 job 層級的 env，那裡設了 GOFLAGS"}},

		// 前一個步驟在 run 裡寫入 GOFLAGS
		{"前一個步驟寫進 $GITHUB_ENV", envView{}, envView{}, []stepView{withRun(setup, "echo \"GOFLAGS=-run=^$\" >> \"$GITHUB_ENV\"\n"), goTest}, []string{"第 1 個步驟 (Set up Go) 的 run 提到 GOFLAGS"}},
		{"前一個步驟用 go env -w 寫進 Go 的設定檔", envView{}, envView{}, []stepView{withRun(setup, "go env -w GOFLAGS=-run=^$"), goTest}, []string{"第 1 個步驟 (Set up Go) 的 run 提到 GOFLAGS"}},
		{"GOFLAGS 被引號隔開 (GO\"\"FLAGS)", envView{}, envView{}, []stepView{withRun(setup, "echo \"GO\"\"FLAGS=-run=^$\" >> \"$GITHUB_ENV\"\n"), goTest}, []string{"第 1 個步驟 (Set up Go) 的 run 提到 GOFLAGS"}},
		{"GOFLAGS 被反斜線續行隔開", envView{}, envView{}, []stepView{withRun(setup, "echo GO\\\nFLAGS=-run=^$ >> \"$GITHUB_ENV\"\n"), goTest}, []string{"第 1 個步驟 (Set up Go) 的 run 提到 GOFLAGS"}},
		{"run 裡的名稱寫成小寫 goflags", envView{}, envView{}, []stepView{withRun(setup, "go env -w goflags=-run=^$"), goTest}, []string{"第 1 個步驟 (Set up Go) 的 run 提到 GOFLAGS"}},
		{"go test 那一步自己的 run 以 GOFLAGS=... 開頭", envView{}, envView{}, []stepView{setup, withRun(goTest, "GOFLAGS=-run=^$ go test -race -count=1 . ./platform")}, []string{"第 2 個步驟 (Run tests) 的 run 提到 GOFLAGS"}},

		// 看不出有沒有 GOFLAGS
		{"workflow 層級的 env 整個是運算式", expressionEnv, envView{}, []stepView{setup, goTest}, []string{"繼承 workflow 層級的 env，它不是逐項列出的環境變數"}},
		{"job 層級的 env 整個是運算式", envView{}, expressionEnv, []stepView{setup, goTest}, []string{"繼承 job 層級的 env，它不是逐項列出的環境變數"}},
		{"說明含看不出有沒有 GOFLAGS", expressionEnv, envView{}, []stepView{setup, goTest}, []string{"看不出裡面有沒有 GOFLAGS"}},

		// 同時有多個問題
		{
			"四個地方都有，依 workflow、job、步驟的順序全部回報",
			goFlagsEnv, goFlagsEnv,
			[]stepView{withEnv(setup, "GOFLAGS"), withRun(goTest, "GOFLAGS=-run=^$ go test -race -count=1 . ./platform")},
			[]string{"繼承 workflow 層級的 env", "繼承 job 層級的 env", "第 1 個步驟 (Set up Go) 的 env 設了 GOFLAGS", "第 2 個步驟 (Run tests) 的 run 提到 GOFLAGS"},
		},
		{
			"同一個步驟的 env 與 run 都有，先回報 env 再回報 run",
			envView{}, envView{},
			[]stepView{withRun(withEnv(setup, "GOFLAGS"), "go env -w GOFLAGS=-run=^$"), goTest},
			[]string{"第 1 個步驟 (Set up Go) 的 env 設了 GOFLAGS", "第 1 個步驟 (Set up Go) 的 run 提到 GOFLAGS"},
		},

		// 遮蔽 6 位以上的連續數字
		{"步驟名稱含連續數字會被遮蔽", envView{}, envView{}, []stepView{withEnv(stepView{Index: 0, Name: "Account " + digits}, "GOFLAGS"), goTest}, []string{"Account <連續數字>"}},
		{"無法讀取的 env 原文含連續數字會被遮蔽", envView{Unreadable: true, Raw: "${{ fromJSON('" + digits + "') }}"}, envView{}, []stepView{setup, goTest}, []string{"<連續數字>"}},
	}
	for _, c := range cases {
		problems := goFlagsProblems("test", c.workflowEnv, c.jobEnv, c.steps)
		if len(problems) != len(c.wantProblems) {
			t.Errorf("案例「%s」：預期有 %d 個問題，實際有 %d 個：%q", c.name, len(c.wantProblems), len(problems), redactAll(problems))
			continue
		}
		for index, want := range c.wantProblems {
			if !strings.Contains(problems[index], want) {
				t.Errorf("案例「%s」：第 %d 個問題預期含有「%s」，實際是 %q", c.name, index+1, want, redactDigits(problems[index]))
			}
		}
		for _, problem := range problems {
			if !strings.Contains(problem, "job test") {
				t.Errorf("案例「%s」：問題必須指出是哪個 job，實際是 %q", c.name, redactDigits(problem))
			}
			if longDigitRun.MatchString(problem) {
				t.Errorf("案例「%s」：問題不能印出 6 位以上的連續數字：%s", c.name, redactDigits(problem))
			}
		}
	}
}

// goFlagsWorkflowCase 是 TestGoFlagsProblemsFromWorkflow 的一組各處的 YAML 寫法與預期結果。
type goFlagsWorkflowCase struct {
	// name 是案例說明，只用在失敗訊息。
	name string
	// workflowEnv 是合成的 workflow 最上層的 env 區塊 (YAML 文字，縮排 0)；空字串表示不寫。
	workflowEnv string
	// jobEnv 是 test job 底下的 env 區塊 (YAML 文字，縮排 4)；空字串表示不寫。
	jobEnv string
	// extraStep 是插在「Set up Go」與「Run tests」之間的一個步驟 (YAML 文字，縮排 6)；空字串表示不插。
	extraStep string
	// wantProblems 是預期依序回報的問題各自必須含有的文字，問題的數量也必須剛好相同；預期通過時是 nil。
	wantProblems []string
}

// TestGoFlagsProblemsFromWorkflow 確認從真正的 workflow YAML 讀出各層級的 env 與步驟 (envViewOf 加 jobSteps)，再交給 goFlagsProblems 的整個流程：
// 合成的 workflow 有 test 與 other 兩個 job，other 的 job 層級 env 一直設了 GOFLAGS，但只有 go test 所在的 test job 會被檢查，所以不影響結果 (其他 job 的環境不會影響 test)；
// test job 三層都沒寫時通過；workflow 層級、job 層級、另一個步驟的 env 設了 GOFLAGS，
// 前一個步驟以 echo "GOFLAGS=-run=^$" >> "$GITHUB_ENV" 或 go env -w GOFLAGS=-run=^$ 寫入，以及 workflow 或 job 層級的 env 整個是運算式時，都要回報。
func TestGoFlagsProblemsFromWorkflow(t *testing.T) {
	cases := []goFlagsWorkflowCase{
		{"三層都沒寫", "", "", "", nil},
		{"workflow 層級的 env 設了 GOFLAGS", "env:\n  GOFLAGS: -run=^$\n", "", "", []string{"繼承 workflow 層級的 env，那裡設了 GOFLAGS"}},
		{"job 層級的 env 設了 GOFLAGS", "", "    env:\n      GOFLAGS: -run=^$\n", "", []string{"繼承 job 層級的 env，那裡設了 GOFLAGS"}},
		{"另一個步驟的 env 設了 GOFLAGS", "", "", "      - name: Prepare\n        run: echo ok\n        env:\n          GOFLAGS: -run=^$\n", []string{"第 2 個步驟 (Prepare) 的 env 設了 GOFLAGS"}},
		{"前一個步驟寫進 $GITHUB_ENV", "", "", "      - name: Skip all tests\n        run: |\n          echo \"GOFLAGS=-run=^$\" >> \"$GITHUB_ENV\"\n", []string{"第 2 個步驟 (Skip all tests) 的 run 提到 GOFLAGS"}},
		{"前一個步驟用 go env -w", "", "", "      - name: Skip all tests\n        run: go env -w GOFLAGS=-run=^$\n", []string{"第 2 個步驟 (Skip all tests) 的 run 提到 GOFLAGS"}},
		{"workflow 層級的 env 整個是運算式", "env: ${{ fromJSON(vars.EXTRA_ENV) }}\n", "", "", []string{"繼承 workflow 層級的 env，它不是逐項列出的環境變數"}},
		{"job 層級的 env 整個是運算式", "", "    env: ${{ fromJSON(vars.EXTRA_ENV) }}\n", "", []string{"繼承 job 層級的 env，它不是逐項列出的環境變數"}},
		{
			"三處都有，依順序全部回報",
			"env:\n  GOFLAGS: -run=^$\n",
			"    env:\n      GOFLAGS: -run=^$\n",
			"      - name: Skip all tests\n        run: go env -w GOFLAGS=-run=^$\n",
			[]string{"繼承 workflow 層級的 env", "繼承 job 層級的 env", "第 2 個步驟 (Skip all tests) 的 run 提到 GOFLAGS"},
		},
	}
	for _, c := range cases {
		content := "name: synthetic\n" +
			"on: push\n" +
			c.workflowEnv +
			"jobs:\n" +
			"  test:\n" +
			"    runs-on: ubuntu-latest\n" +
			c.jobEnv +
			"    steps:\n" +
			"      - name: Set up Go\n" +
			"        uses: actions/setup-go@v6\n" +
			c.extraStep +
			"      - name: Run tests\n" +
			"        run: go test -race -count=1 . ./platform\n" +
			"  other:\n" +
			"    runs-on: ubuntu-latest\n" +
			"    env:\n" +
			"      GOFLAGS: -run=^$\n" +
			"    steps:\n" +
			"      - run: echo ok\n"
		workflow := loadSyntheticWorkflow(t, content)
		job := mustJob(t, workflow, "test")
		problems := goFlagsProblems("test", envViewOf(workflow.Document), envViewOf(job), jobSteps(t, job, "test"))
		if len(problems) != len(c.wantProblems) {
			t.Errorf("案例「%s」：預期有 %d 個問題，實際有 %d 個：%q", c.name, len(c.wantProblems), len(problems), redactAll(problems))
			continue
		}
		for index, want := range c.wantProblems {
			if !strings.Contains(problems[index], want) {
				t.Errorf("案例「%s」：第 %d 個問題預期含有「%s」，實際是 %q", c.name, index+1, want, redactDigits(problems[index]))
			}
		}
	}
}

// goTestCollectCase 是 TestCollectGoTestCommands 的一組說明、job 的步驟與預期收集到的 go test 指令 (依序，每個指令連同所在步驟的名稱)。
type goTestCollectCase struct {
	// name 是案例說明，只用在失敗訊息。
	name string
	// steps 是 job 的步驟，順序就是步驟的先後。
	steps []stepView
	// wantCommands 是預期依序收集到的 go test 指令，每個以空白接成一個字串；一個都沒有時是空清單。
	wantCommands []string
	// wantSteps 是預期依序收集到的指令各自所在步驟的名稱，長度和 wantCommands 相同。
	wantSteps []string
}

// TestCollectGoTestCommands 確認收集整個 job 所有步驟的 go test 指令：
// 每個步驟的每個 go test 都收集，連同所在的步驟與依出現的順序；
// 只看第一個步驟的話會漏掉後面多加的 go test，所以兩個步驟各有一個、同一個步驟有兩個 (分行或以 && 接起來) 時都要收集到；
// go vet、註解掉的 go test、字串裡的 go test 與 uses 步驟不算；cd 之後以 && 接著的 go test 算。
func TestCollectGoTestCommands(t *testing.T) {
	setup := stepView{Index: 0, Name: "Set up Go", Uses: "actions/setup-go@v6"}
	cases := []goTestCollectCase{
		{"沒有任何步驟", nil, nil, nil},
		{"只有 uses 步驟", []stepView{setup}, nil, nil},
		{"只有 go vet", []stepView{setup, {Index: 1, Name: "Go vet", Run: "go vet ./..."}}, nil, nil},
		{
			"一個步驟一個 go test",
			[]stepView{setup, {Index: 1, Name: "Run tests", Run: "go test -race -count=1 ./..."}},
			[]string{"go test -race -count=1 ./..."},
			[]string{"Run tests"},
		},
		{
			"兩個步驟各有一個 go test：只看第一個步驟會漏掉後面那個",
			[]stepView{
				setup,
				{Index: 1, Name: "Run tests", Run: "go test -race -count=1 . ./platform"},
				{Index: 2, Name: "Run extra tests", Run: "go test -race -count=1 ./shared"},
			},
			[]string{"go test -race -count=1 . ./platform", "go test -race -count=1 ./shared"},
			[]string{"Run tests", "Run extra tests"},
		},
		{
			"同一個步驟分行寫兩個 go test",
			[]stepView{setup, {Index: 1, Name: "Run tests", Run: "go test -race -count=1 .\ngo test -race -count=1 ./platform"}},
			[]string{"go test -race -count=1 .", "go test -race -count=1 ./platform"},
			[]string{"Run tests", "Run tests"},
		},
		{
			"同一行以 && 接兩個 go test",
			[]stepView{setup, {Index: 1, Name: "Run tests", Run: "go test -race -count=1 . && go test -race -count=1 ./platform"}},
			[]string{"go test -race -count=1 .", "go test -race -count=1 ./platform"},
			[]string{"Run tests", "Run tests"},
		},
		{
			"go vet 與 go test 在同一個步驟，只收集 go test",
			[]stepView{setup, {Index: 1, Name: "Vet and test", Run: "go vet ./...\ngo test -race -count=1 ./..."}},
			[]string{"go test -race -count=1 ./..."},
			[]string{"Vet and test"},
		},
		{
			"cd 之後以 && 接著的 go test 也算",
			[]stepView{setup, {Index: 1, Name: "Run tests", Run: "cd infra/contract && go test -race -count=1 ./..."}},
			[]string{"go test -race -count=1 ./..."},
			[]string{"Run tests"},
		},
		{
			"註解掉的 go test 與字串裡的 go test 不算",
			[]stepView{setup, {Index: 1, Name: "Notes", Run: "# go test -race ./...\necho \"go test -race ./...\""}},
			nil,
			nil,
		},
	}
	for _, c := range cases {
		invocations := collectGoTestCommands(c.steps)
		if len(invocations) != len(c.wantCommands) {
			t.Errorf("案例「%s」：預期收集到 %d 個 go test，實際有 %d 個：%v", c.name, len(c.wantCommands), len(invocations), invocations)
			continue
		}
		for index, invocation := range invocations {
			if got := strings.Join(invocation.Command, " "); got != c.wantCommands[index] {
				t.Errorf("案例「%s」：第 %d 個 go test 預期是 %q，實際是 %q", c.name, index+1, c.wantCommands[index], got)
			}
			if invocation.Step.Name != c.wantSteps[index] {
				t.Errorf("案例「%s」：第 %d 個 go test 預期在步驟 %q，實際在 %q", c.name, index+1, c.wantSteps[index], invocation.Step.Name)
			}
		}
	}
}

// stepDirectoryCase 是 TestResolveStepWorkingDirectory 的一組步驟自己的工作目錄、job 預設的工作目錄與預期結果。
type stepDirectoryCase struct {
	// name 是案例說明，只用在失敗訊息。
	name string
	// stepDirectory 是步驟自己的 working-directory，沒設時是空字串。
	stepDirectory string
	// defaultDirectory 是 job 實際生效的預設工作目錄 (job 層級優先、再看 workflow 層級)，沒設時是空字串。
	defaultDirectory string
	// want 是預期步驟實際的工作目錄；兩邊都沒設時是空字串，表示在 repo 根目錄執行。
	want string
}

// TestResolveStepWorkingDirectory 確認步驟實際工作目錄的決定方式：
// 步驟自己有設就用它 (即使 job 的預設設了別的，含步驟設成 . 的情況)；步驟沒設才用 job 的預設；兩邊都沒設就是空字串 (repo 根目錄)。
// 這是為了 Backend Go CI 對 apps/backend-go 的測試 job：它的工作目錄寫在 job 層級的 defaults.run.working-directory，步驟本身沒有寫。
func TestResolveStepWorkingDirectory(t *testing.T) {
	cases := []stepDirectoryCase{
		{"兩邊都沒設", "", "", ""},
		{"只有步驟設了", "infra/contract", "", "infra/contract"},
		{"只有 job 預設設了", "", "apps/backend-go", "apps/backend-go"},
		{"兩邊都設了，以步驟為準", "infra/contract", "apps/backend-go", "infra/contract"},
		{"步驟設成 . 覆蓋 job 的預設", ".", "apps/backend-go", "."},
	}
	for _, c := range cases {
		if got := resolveStepWorkingDirectory(stepView{WorkingDirectory: c.stepDirectory}, c.defaultDirectory); got != c.want {
			t.Errorf("案例「%s」：步驟的工作目錄是 %q、job 預設是 %q 時預期 %q，實際是 %q", c.name, c.stepDirectory, c.defaultDirectory, c.want, got)
		}
	}
}

// loadSyntheticWorkflow 把 content (workflow 的 YAML 文字) 寫進暫存資料夾再以 contract.LoadWorkflow 載入，載入失敗時讓測試立刻失敗；
// 用來在測試裡合成各種寫法的 workflow，不必依賴 .github/workflows 底下的實際檔案。
func loadSyntheticWorkflow(t *testing.T, content string) *contract.Workflow {
	t.Helper()
	path := filepath.Join(t.TempDir(), "synthetic.yml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("寫入合成的 workflow 失敗：%v", err)
	}
	workflow, err := contract.LoadWorkflow(path)
	if err != nil {
		t.Fatalf("載入合成的 workflow 失敗：%v", err)
	}
	return workflow
}

// workflowDirectoryCase 是 TestWorkflowStepWorkingDirectory 的一組各層級的工作目錄寫法與預期結果。
type workflowDirectoryCase struct {
	// name 是案例說明，只用在失敗訊息。
	name string
	// workflowDirectory 是合成的 workflow 最上層 defaults.run.working-directory，空字串表示不寫 defaults。
	workflowDirectory string
	// jobDirectory 是合成的 job 底下 defaults.run.working-directory，空字串表示不寫 defaults。
	jobDirectory string
	// stepDirectory 是合成的步驟自己的 working-directory，空字串表示步驟不寫。
	stepDirectory string
	// want 是預期這個步驟實際的工作目錄；三處都沒寫時是空字串，表示在 repo 根目錄執行。
	want string
}

// TestWorkflowStepWorkingDirectory 確認 workflowStepWorkingDirectory 真的從 workflow 檔案的三個地方讀出實際的工作目錄：
// 載入合成的 workflow (一個 job、一個 run 步驟)，三處都沒寫時是 repo 根目錄 (空字串)；
// 步驟與 job 都沒寫、只有 workflow 層級設了預設目錄時，步驟實際的工作目錄就是那個預設目錄
// (CI 看守若只看步驟自己的欄位，會誤判成在 repo 根目錄)；只有 job 層級設了時用 job 層級的；
// workflow 與 job 層級都設了以 job 層級為準 (含 job 層級設成 . 覆蓋 workflow 層級的情況)；步驟自己設了一律以步驟為準。
func TestWorkflowStepWorkingDirectory(t *testing.T) {
	// defaultsBlock 回傳縮排為 indent 的 defaults.run.working-directory 區塊 (YAML 文字)；directory 是空字串時回傳空字串 (不寫 defaults)
	defaultsBlock := func(indent, directory string) string {
		if directory == "" {
			return ""
		}
		return indent + "defaults:\n" + indent + "  run:\n" + indent + "    working-directory: " + directory + "\n"
	}

	cases := []workflowDirectoryCase{
		{"三處都沒寫", "", "", "", ""},
		{"步驟與 job 都沒寫，只有 workflow 層級設了預設目錄", "infra", "", "", "infra"},
		{"步驟與 workflow 層級都沒寫，只有 job 層級設了預設目錄", "", "apps/backend-go", "", "apps/backend-go"},
		{"workflow 與 job 層級都設了，以 job 層級為準", "infra", "apps/backend-go", "", "apps/backend-go"},
		{"workflow 層級設了 infra，job 層級設成 . 覆蓋它", "infra", ".", "", "."},
		{"只有 workflow 層級設了預設目錄，步驟自己設了別的，以步驟為準", "infra", "", "infra/contract", "infra/contract"},
		{"三處都設了，以步驟為準", "infra", "apps/backend-go", "infra/contract", "infra/contract"},
		{"只有步驟自己設了", "", "", "infra/contract", "infra/contract"},
	}
	for _, c := range cases {
		// stepDirectoryLine 是步驟自己的 working-directory 那一行 (YAML 文字)；步驟不寫時是空字串
		stepDirectoryLine := ""
		if c.stepDirectory != "" {
			stepDirectoryLine = "        working-directory: " + c.stepDirectory + "\n"
		}
		content := "name: synthetic\n" +
			"on: push\n" +
			defaultsBlock("", c.workflowDirectory) +
			"jobs:\n" +
			"  check:\n" +
			"    runs-on: ubuntu-latest\n" +
			defaultsBlock("    ", c.jobDirectory) +
			"    steps:\n" +
			"      - name: Run check\n" +
			stepDirectoryLine +
			"        run: echo ok\n"
		workflow := loadSyntheticWorkflow(t, content)
		steps := jobSteps(t, mustJob(t, workflow, "check"), "check")
		if len(steps) != 1 {
			t.Fatalf("案例「%s」：合成的 job 必須剛好有一個步驟，實際有 %d 個", c.name, len(steps))
		}
		if got := workflowStepWorkingDirectory(t, workflow, "check", steps[0]); got != c.want {
			t.Errorf("案例「%s」：workflow 層級是 %q、job 層級是 %q、步驟自己是 %q 時預期 %q，實際是 %q", c.name, c.workflowDirectory, c.jobDirectory, c.stepDirectory, c.want, got)
		}
	}
}

// unconditionalCheckCase 是 TestUnconditionalCheckProblems 的一組 job 層級欄位、要看守的步驟與預期結果。
type unconditionalCheckCase struct {
	// name 是案例說明，只用在失敗訊息。
	name string
	// gate 是 job 層級的 if、continue-on-error 與 needs。
	gate jobGate
	// steps 是要看守的步驟，只有它們會被檢查；沒有被指定的步驟不會傳進來。
	steps []stepView
	// wantProblems 是預期依序回報的問題各自必須含有的文字，問題的數量也必須剛好相同；預期通過時是 nil。
	// 回報的順序固定：job 的 if、job 的 continue-on-error、job 的 needs，然後依步驟的順序，每個步驟先 if 再 continue-on-error，最後依步驟的順序回報生效的 shell 不符的步驟。
	// 這個表格的案例都沒有設定 shell (預設 shell 的案例見 TestEffectiveShell)。
	wantProblems []string
}

// TestUnconditionalCheckProblems 確認「必要檢查要無條件執行」的共用規則：
// job 與指定步驟都沒有 if、continue-on-error、needs 時通過 (continue-on-error: false 與空的 needs 清單視為沒有設定)；
// 步驟 if: github.event_name == 'pull_request'、步驟 continue-on-error: true、job 層級的 if、job 層級的 continue-on-error、job 有 needs，
// 以及 continue-on-error 寫成運算式與同時有多個問題時，都要回報，而且訊息指出 job 名稱、步驟名稱與問題；步驟名稱含 6 位以上的連續數字時，訊息只顯示遮蔽後的名稱。
func TestUnconditionalCheckProblems(t *testing.T) {
	// goTest 與 lint 是兩個要看守的步驟，各案例只改它們和正確寫法不同的地方
	goTest := stepView{Index: 1, Name: "Run platform contract tests", Run: "go test -race -count=1 . ./platform"}
	lint := stepView{Index: 3, Name: "Lint platform templates", Run: "cfn-lint infra/platform/*.yaml"}
	// withIf 與 withContinueOnError 回傳只改 if 或 continue-on-error 的步驟複本
	withIf := func(step stepView, value string) stepView {
		step.If = value
		return step
	}
	withContinueOnError := func(step stepView, value string) stepView {
		step.ContinueOnError = value
		return step
	}
	// digits 在執行時才組出 12 位數字，原始碼裡不寫任何看起來像帳號 ID 的數字
	digits := strings.Repeat("7", 12)
	// deploy 的步驟名稱含 12 位數字 (和 AWS 帳號 ID 同長度)，用來確認步驟名稱印在訊息裡之前會被遮蔽
	deploy := stepView{Index: 1, Name: "Deploy to " + digits, Run: "aws sts get-caller-identity"}

	cases := []unconditionalCheckCase{
		// 通過
		{"都沒有 if、continue-on-error、needs", jobGate{}, []stepView{goTest, lint}, nil},
		{"沒有指定任何步驟，job 也沒有問題", jobGate{}, nil, nil},
		{"步驟的 continue-on-error: false 視為沒有設定", jobGate{}, []stepView{withContinueOnError(goTest, "false")}, nil},
		{"job 的 continue-on-error: false 視為沒有設定", jobGate{ContinueOnError: "false"}, []stepView{goTest}, nil},
		{"needs 是空清單，等於沒有依賴", jobGate{Needs: []string{}}, []stepView{goTest}, nil},
		// 五種反例
		{
			"步驟 if: github.event_name == 'pull_request'",
			jobGate{},
			[]stepView{withIf(goTest, "github.event_name == 'pull_request'")},
			[]string{"job contract-tests 的第 2 個步驟 (Run platform contract tests) 有 if 條件 (github.event_name == 'pull_request')"},
		},
		{
			"步驟 continue-on-error: true",
			jobGate{},
			[]stepView{withContinueOnError(goTest, "true")},
			[]string{"job contract-tests 的第 2 個步驟 (Run platform contract tests) 設了 continue-on-error (true)"},
		},
		{
			"job 層級的 if",
			jobGate{If: "github.event_name == 'pull_request'"},
			[]stepView{goTest},
			[]string{"job contract-tests 有 if 條件 (github.event_name == 'pull_request')"},
		},
		{
			"job 層級的 continue-on-error: true",
			jobGate{ContinueOnError: "true"},
			[]stepView{goTest},
			[]string{"job contract-tests 設了 continue-on-error (true)"},
		},
		{
			"job 有 needs：單一名稱",
			jobGate{Needs: []string{"template-lint"}},
			[]stepView{goTest},
			[]string{"job contract-tests 有 needs (template-lint)"},
		},
		// 其他寫法與組合
		{
			"job 有 needs：清單",
			jobGate{Needs: []string{"template-lint", "format"}},
			[]stepView{goTest},
			[]string{"job contract-tests 有 needs (template-lint、format)"},
		},
		{
			"步驟的 continue-on-error 是運算式",
			jobGate{},
			[]stepView{withContinueOnError(goTest, "${{ github.event_name == 'push' }}")},
			[]string{"設了 continue-on-error (${{ github.event_name == 'push' }})"},
		},
		{
			"job 的 continue-on-error 是運算式",
			jobGate{ContinueOnError: "${{ github.event_name == 'push' }}"},
			[]stepView{goTest},
			[]string{"job contract-tests 設了 continue-on-error (${{ github.event_name == 'push' }})"},
		},
		{
			"if 寫成 false 也算有 if (一樣會讓步驟被略過)",
			jobGate{},
			[]stepView{withIf(goTest, "false")},
			[]string{"有 if 條件 (false)"},
		},
		{
			"兩個要看守的步驟只有第二個有問題，指出的是第二個步驟",
			jobGate{},
			[]stepView{goTest, withContinueOnError(lint, "true")},
			[]string{"第 4 個步驟 (Lint platform templates) 設了 continue-on-error (true)"},
		},
		{
			"同時有多個問題時全部回報，順序固定",
			jobGate{If: "github.ref == 'refs/heads/main'", ContinueOnError: "true", Needs: []string{"format"}},
			[]stepView{withContinueOnError(withIf(goTest, "always()"), "true"), withIf(lint, "github.event_name == 'pull_request'")},
			[]string{
				"job contract-tests 有 if 條件 (github.ref == 'refs/heads/main')",
				"job contract-tests 設了 continue-on-error (true)",
				"job contract-tests 有 needs (format)",
				"第 2 個步驟 (Run platform contract tests) 有 if 條件 (always())",
				"第 2 個步驟 (Run platform contract tests) 設了 continue-on-error (true)",
				"第 4 個步驟 (Lint platform templates) 有 if 條件 (github.event_name == 'pull_request')",
			},
		},
		{
			"條件裡的 6 位以上連續數字會被遮蔽",
			jobGate{},
			[]stepView{withIf(goTest, "github.repository_id == "+digits)},
			[]string{"有 if 條件 (github.repository_id == <連續數字>)"},
		},
		{
			"步驟名稱含 6 位以上連續數字：訊息只顯示遮蔽後的名稱",
			jobGate{},
			[]stepView{withIf(deploy, "github.event_name == 'pull_request'")},
			[]string{"job contract-tests 的第 2 個步驟 (Deploy to <連續數字>) 有 if 條件 (github.event_name == 'pull_request')"},
		},
	}
	for _, c := range cases {
		problems := unconditionalCheckProblems("contract-tests", c.gate, "", "", c.steps...)
		if len(problems) != len(c.wantProblems) {
			t.Errorf("案例「%s」：預期有 %d 個問題，實際有 %d 個：%q", c.name, len(c.wantProblems), len(problems), problems)
			continue
		}
		for index, want := range c.wantProblems {
			if !strings.Contains(problems[index], want) {
				t.Errorf("案例「%s」：第 %d 個問題必須含有「%s」，實際是「%s」", c.name, index+1, want, problems[index])
			}
			if strings.Contains(problems[index], digits) {
				t.Errorf("案例「%s」：問題訊息不能印出 6 位以上的連續數字，實際是「%s」", c.name, problems[index])
			}
		}
	}
}

// effectiveShellCase 是 TestEffectiveShell 第一段的一組三個層級的 shell 與預期結果。
type effectiveShellCase struct {
	// name 是案例說明，只用在失敗訊息。
	name string
	// workflowDefault 是 workflow 層級的 defaults.run.shell，沒設時是空字串。
	workflowDefault string
	// jobDefault 是 job 層級的 defaults.run.shell，沒設時是空字串。
	jobDefault string
	// stepShell 是步驟自己的 shell，沒設時是空字串。
	stepShell string
	// want 是預期實際生效的 shell；三處都沒設時是空字串 (GitHub 的預設)。
	want string
}

// requiredShellCase 是 TestEffectiveShell 第二段的一組 job 層級欄位、兩個層級的預設 shell、要看守的步驟與預期結果。
type requiredShellCase struct {
	// name 是案例說明，只用在失敗訊息。
	name string
	// gate 是 job 層級的 if、continue-on-error 與 needs。
	gate jobGate
	// workflowDefault 是 workflow 層級的 defaults.run.shell，沒設時是空字串。
	workflowDefault string
	// jobDefault 是 job 層級的 defaults.run.shell，沒設時是空字串。
	jobDefault string
	// steps 是要看守的步驟 (各自的 Shell 是步驟自己寫的 shell)。
	steps []stepView
	// wantProblems 是預期依序回報的問題各自必須含有的文字，問題的數量也必須剛好相同；預期通過時是 nil。
	wantProblems []string
}

// yamlShellCase 是 TestEffectiveShell 第三段的一組合成 workflow 三個位置的 shell 與預期結果。
type yamlShellCase struct {
	// name 是案例說明，只用在失敗訊息。
	name string
	// workflowShell 是合成的 workflow 最上層 defaults.run.shell，空字串表示不寫。
	workflowShell string
	// jobShell 是合成的 job 底下 defaults.run.shell，空字串表示不寫。
	jobShell string
	// stepShell 是合成的步驟自己的 shell，空字串表示不寫。
	stepShell string
	// wantShell 是預期被回報的生效 shell；空字串表示預期通過。
	wantShell string
}

// TestEffectiveShell 確認必要檢查的步驟「實際生效的 shell 只接受預設或 bash」的規則，分三段：
//  1. effectiveShell 決定實際生效的 shell：三處都沒寫是空字串；只有一處寫就用那一處；
//     步驟自己寫的優先於 job 層級的 defaults.run.shell，job 層級的優先於 workflow 層級的 defaults.run.shell
//     (workflow 層級設 sh 時 job 層級設 bash 可以覆寫，job 層級設 bash 時步驟設 pwsh 又覆寫回 pwsh)。
//  2. 經過 unconditionalCheckProblems：必要步驟生效的 shell 是 bash -n {0}、sh、pwsh、python 時各回報一個問題，訊息指出 job 名稱、步驟位置、步驟名稱與生效的 shell
//     (步驟自己沒寫 shell，但 job 或 workflow 層級的 defaults.run.shell 是 sh 也要回報)；
//     不寫 shell 與 bash (含被步驟或 job 層級覆寫成 bash) 通過；有多個問題時順序固定，步驟名稱與 shell 的值裡 6 位以上的連續數字會被遮蔽。
//  3. 載入合成的 workflow，確認 jobSteps 讀得到步驟的 shell、workflowUnconditionalCheckProblems 讀得到 job 與 workflow 兩個層級的 defaults.run.shell。
func TestEffectiveShell(t *testing.T) {
	// 第一段：實際生效的 shell
	effectiveCases := []effectiveShellCase{
		{"三層都沒寫", "", "", "", ""},
		{"只有 workflow 層級設 sh", "sh", "", "", "sh"},
		{"只有 job 層級設 pwsh", "", "pwsh", "", "pwsh"},
		{"只有步驟設 python", "", "", "python", "python"},
		{"job 層級設 bash，覆寫 workflow 層級的 sh", "sh", "bash", "", "bash"},
		{"步驟設 pwsh，覆寫 job 層級的 bash", "", "bash", "pwsh", "pwsh"},
		{"步驟設 bash，覆寫 workflow 層級的 sh (job 層級沒寫)", "sh", "", "bash", "bash"},
		{"三層都設，以步驟為準", "sh", "bash", "pwsh", "pwsh"},
		{"workflow 與 job 層級都設，步驟沒寫，以 job 層級為準", "bash", "sh", "", "sh"},
		{"workflow 與 job 層級設成同一個 shell", "bash", "bash", "", "bash"},
		{"shell 含空白與 {0} 時原文照傳", "", "", "bash -n {0}", "bash -n {0}"},
	}
	for _, c := range effectiveCases {
		if got := effectiveShell(stepView{Shell: c.stepShell}, c.workflowDefault, c.jobDefault); got != c.want {
			t.Errorf("案例「%s」：workflow 層級是 %q、job 層級是 %q、步驟自己是 %q 時預期 %q，實際是 %q", c.name, c.workflowDefault, c.jobDefault, c.stepShell, c.want, got)
		}
	}

	// 第二段：必要步驟生效的 shell 不是預設也不是 bash 就回報。
	// goTest 與 lint 是兩個要看守的步驟 (位置與名稱和 TestUnconditionalCheckProblems 相同)，各案例只改它們和正確寫法不同的地方
	goTest := stepView{Index: 1, Name: "Run platform contract tests", Run: "go test -race -count=1 . ./platform"}
	lint := stepView{Index: 3, Name: "Lint platform templates", Run: "cfn-lint infra/platform/*.yaml"}
	// withShell 回傳只改步驟自己的 shell 的步驟複本
	withShell := func(step stepView, shell string) stepView {
		step.Shell = shell
		return step
	}
	// withIf 回傳只改 if 的步驟複本
	withIf := func(step stepView, value string) stepView {
		step.If = value
		return step
	}
	// wantShell 回傳預期的問題裡必須含有的文字：指出 job 名稱、步驟位置、步驟名稱與生效的 shell
	wantShell := func(step stepView, shell string) string {
		return fmt.Sprintf("job contract-tests 的第 %d 個步驟 (%s) 生效的 shell 是 %q", step.Index+1, step.Name, shell)
	}
	// digits 在執行時才組出 12 位數字，原始碼裡不寫任何看起來像帳號 ID 的數字
	digits := strings.Repeat("7", 12)
	// deploy 的步驟名稱含 12 位數字 (和 AWS 帳號 ID 同長度)，用來確認步驟名稱與 shell 的值印在訊息裡之前會被遮蔽
	deploy := stepView{Index: 1, Name: "Deploy to " + digits, Run: "aws sts get-caller-identity"}

	requiredCases := []requiredShellCase{
		// 通過
		{"三處都沒寫 shell", jobGate{}, "", "", []stepView{goTest, lint}, nil},
		{"步驟自己寫 bash", jobGate{}, "", "", []stepView{withShell(goTest, "bash")}, nil},
		{"job 層級寫 bash", jobGate{}, "", "bash", []stepView{goTest}, nil},
		{"workflow 層級寫 bash", jobGate{}, "bash", "", []stepView{goTest}, nil},
		{"workflow 層級寫 sh，job 層級寫 bash 覆寫", jobGate{}, "sh", "bash", []stepView{goTest}, nil},
		{"workflow 層級寫 pwsh，步驟自己寫 bash 覆寫", jobGate{}, "pwsh", "", []stepView{withShell(goTest, "bash")}, nil},
		{"沒有指定任何步驟，預設 shell 不符也沒有問題", jobGate{}, "sh", "pwsh", nil, nil},
		// 步驟自己寫的 shell 不符
		{"步驟自己寫 bash -n {0}", jobGate{}, "", "", []stepView{withShell(goTest, "bash -n {0}")}, []string{wantShell(goTest, "bash -n {0}")}},
		{"步驟自己寫 sh", jobGate{}, "", "", []stepView{withShell(goTest, "sh")}, []string{wantShell(goTest, "sh")}},
		{"步驟自己寫 pwsh", jobGate{}, "", "", []stepView{withShell(goTest, "pwsh")}, []string{wantShell(goTest, "pwsh")}},
		{"步驟自己寫 python", jobGate{}, "", "", []stepView{withShell(goTest, "python")}, []string{wantShell(goTest, "python")}},
		{"步驟自己寫 pwsh，覆寫 job 層級的 bash", jobGate{}, "", "bash", []stepView{withShell(goTest, "pwsh")}, []string{wantShell(goTest, "pwsh")}},
		// 步驟自己沒寫，shell 取自 job 或 workflow 層級的 defaults.run.shell
		{"步驟沒寫，job 層級寫 sh", jobGate{}, "", "sh", []stepView{goTest}, []string{wantShell(goTest, "sh")}},
		{"步驟沒寫，workflow 層級寫 sh", jobGate{}, "sh", "", []stepView{goTest}, []string{wantShell(goTest, "sh")}},
		{"步驟沒寫，job 層級寫 bash -n {0}", jobGate{}, "", "bash -n {0}", []stepView{goTest}, []string{wantShell(goTest, "bash -n {0}")}},
		{"步驟沒寫，workflow 層級寫 python", jobGate{}, "python", "", []stepView{goTest}, []string{wantShell(goTest, "python")}},
		{"步驟沒寫，job 層級寫 pwsh 覆寫 workflow 層級的 bash", jobGate{}, "bash", "pwsh", []stepView{goTest}, []string{wantShell(goTest, "pwsh")}},
		// 多個步驟與多個問題
		{"兩個步驟只有第二個不符，指出的是第二個步驟", jobGate{}, "", "", []stepView{goTest, withShell(lint, "sh")}, []string{wantShell(lint, "sh")}},
		{"兩個步驟都繼承 job 層級的 sh，各回報一個，順序與步驟相同", jobGate{}, "", "sh", []stepView{goTest, lint}, []string{wantShell(goTest, "sh"), wantShell(lint, "sh")}},
		{
			"和其他問題同時有時全部回報，shell 的問題排在最後",
			jobGate{If: "github.event_name == 'pull_request'"},
			"",
			"sh",
			[]stepView{withIf(goTest, "always()")},
			[]string{
				"job contract-tests 有 if 條件 (github.event_name == 'pull_request')",
				"第 2 個步驟 (Run platform contract tests) 有 if 條件 (always())",
				wantShell(goTest, "sh"),
			},
		},
		// 遮蔽
		{
			"步驟名稱與 shell 的值含 6 位以上連續數字：訊息只顯示遮蔽後的內容",
			jobGate{},
			"",
			"",
			[]stepView{withShell(deploy, "sh "+digits)},
			[]string{`job contract-tests 的第 2 個步驟 (Deploy to <連續數字>) 生效的 shell 是 "sh <連續數字>"`},
		},
	}
	for _, c := range requiredCases {
		problems := unconditionalCheckProblems("contract-tests", c.gate, c.workflowDefault, c.jobDefault, c.steps...)
		if len(problems) != len(c.wantProblems) {
			t.Errorf("案例「%s」：預期有 %d 個問題，實際有 %d 個：%q", c.name, len(c.wantProblems), len(problems), problems)
			continue
		}
		for index, want := range c.wantProblems {
			if !strings.Contains(problems[index], want) {
				t.Errorf("案例「%s」：第 %d 個問題必須含有「%s」，實際是「%s」", c.name, index+1, want, problems[index])
			}
			if strings.Contains(problems[index], digits) {
				t.Errorf("案例「%s」：問題訊息不能印出 6 位以上的連續數字，實際是「%s」", c.name, problems[index])
			}
		}
	}

	// 第三段：載入合成的 workflow，確認三個位置的 shell 都讀得到
	// shellBlock 回傳縮排為 indent 的 defaults.run.shell 區塊 (YAML 文字)；shell 是空字串時回傳空字串 (不寫 defaults)
	shellBlock := func(indent, shell string) string {
		if shell == "" {
			return ""
		}
		return indent + "defaults:\n" + indent + "  run:\n" + indent + `    shell: "` + shell + "\"\n"
	}
	yamlCases := []yamlShellCase{
		{"三處都沒寫", "", "", "", ""},
		{"只有 workflow 層級寫 sh", "sh", "", "", "sh"},
		{"只有 job 層級寫 sh", "", "sh", "", "sh"},
		{"只有步驟寫 pwsh", "", "", "pwsh", "pwsh"},
		{"步驟寫 bash -n {0}", "", "", "bash -n {0}", "bash -n {0}"},
		{"workflow 層級寫 sh，job 層級寫 bash 覆寫", "sh", "bash", "", ""},
		{"job 層級寫 bash，步驟寫 pwsh 覆寫", "", "bash", "pwsh", "pwsh"},
		{"workflow 層級寫 pwsh，步驟寫 bash 覆寫", "pwsh", "", "bash", ""},
		{"只有 workflow 層級寫 bash", "bash", "", "", ""},
	}
	for _, c := range yamlCases {
		// stepShellLine 是步驟自己的 shell 那一行 (YAML 文字)；步驟不寫時是空字串
		stepShellLine := ""
		if c.stepShell != "" {
			stepShellLine = `        shell: "` + c.stepShell + "\"\n"
		}
		content := "name: synthetic\n" +
			"on: push\n" +
			shellBlock("", c.workflowShell) +
			"jobs:\n" +
			"  check:\n" +
			"    runs-on: ubuntu-latest\n" +
			shellBlock("    ", c.jobShell) +
			"    steps:\n" +
			"      - name: Run check\n" +
			stepShellLine +
			"        run: echo ok\n"
		workflow := loadSyntheticWorkflow(t, content)
		job := mustJob(t, workflow, "check")
		steps := jobSteps(t, job, "check")
		if len(steps) != 1 {
			t.Fatalf("案例「%s」：合成的 job 必須剛好有一個步驟，實際有 %d 個", c.name, len(steps))
		}
		if steps[0].Shell != c.stepShell {
			t.Errorf("案例「%s」：jobSteps 必須讀出步驟自己的 shell %q，實際是 %q", c.name, c.stepShell, steps[0].Shell)
		}
		problems := workflowUnconditionalCheckProblems(workflow, "check", job, steps...)
		if c.wantShell == "" {
			if len(problems) != 0 {
				t.Errorf("案例「%s」：預期全部通過，實際的問題是 %q", c.name, problems)
			}
			continue
		}
		if want := fmt.Sprintf("生效的 shell 是 %q", c.wantShell); len(problems) != 1 || !strings.Contains(problems[0], want) {
			t.Errorf("案例「%s」：預期剛好一個含「%s」的問題，實際的問題是 %q", c.name, want, problems)
		}
	}
}

// jobGateCase 是 TestJobGateOf 的一組 job 的 YAML 內容與預期讀出的欄位。
type jobGateCase struct {
	// name 是案例說明，只用在失敗訊息。
	name string
	// job 是 job 底下那個 mapping 的 YAML 文字 (不含 job 名稱那一層)。
	job string
	// want 是預期讀出的 if、continue-on-error 與 needs。
	want jobGate
}

// TestJobGateOf 確認從 job 節點讀出 if、continue-on-error 與 needs：
// 都沒寫時是空值；needs 可以是單一名稱或清單 (空清單與沒有內容都等於沒有依賴)；
// continue-on-error 的布林與運算式都以原文讀出；多行的 if 保留原文；needs 寫成無法辨識的結構時仍會留下一個項目，讓檢查看得到。
func TestJobGateOf(t *testing.T) {
	cases := []jobGateCase{
		{"都沒寫", "runs-on: ubuntu-latest\nsteps: []\n", jobGate{}},
		{"if", "if: github.event_name == 'pull_request'\nruns-on: ubuntu-latest\n", jobGate{If: "github.event_name == 'pull_request'"}},
		{"多行的 if (folded)", "if: >-\n  github.event_name == 'pull_request' &&\n  github.ref == 'refs/heads/main'\nruns-on: ubuntu-latest\n", jobGate{If: "github.event_name == 'pull_request' && github.ref == 'refs/heads/main'"}},
		{"continue-on-error: true", "continue-on-error: true\nruns-on: ubuntu-latest\n", jobGate{ContinueOnError: "true"}},
		{"continue-on-error: false", "continue-on-error: false\nruns-on: ubuntu-latest\n", jobGate{ContinueOnError: "false"}},
		{"continue-on-error 是運算式", "continue-on-error: ${{ github.event_name == 'push' }}\nruns-on: ubuntu-latest\n", jobGate{ContinueOnError: "${{ github.event_name == 'push' }}"}},
		{"needs 是單一名稱", "needs: lint\nruns-on: ubuntu-latest\n", jobGate{Needs: []string{"lint"}}},
		{"needs 是清單", "needs: [lint, format]\nruns-on: ubuntu-latest\n", jobGate{Needs: []string{"lint", "format"}}},
		{"needs 是逐行的清單", "needs:\n  - lint\n  - format\nruns-on: ubuntu-latest\n", jobGate{Needs: []string{"lint", "format"}}},
		{"needs 是空清單", "needs: []\nruns-on: ubuntu-latest\n", jobGate{}},
		{"needs 後面沒有內容", "needs:\nruns-on: ubuntu-latest\n", jobGate{}},
		{"needs 是 mapping (無法辨識的寫法)", "needs:\n  lint: true\nruns-on: ubuntu-latest\n", jobGate{Needs: []string{"(無法辨識的寫法)"}}},
		{"三個欄位都有", "if: always()\ncontinue-on-error: true\nneeds: lint\nruns-on: ubuntu-latest\n", jobGate{If: "always()", ContinueOnError: "true", Needs: []string{"lint"}}},
		{"只有步驟有 if 與 continue-on-error 時，job 層級是空值", "runs-on: ubuntu-latest\nsteps:\n  - run: echo ok\n    if: always()\n    continue-on-error: true\n", jobGate{}},
	}
	for _, c := range cases {
		var document yaml.Node
		if err := yaml.Unmarshal([]byte(c.job), &document); err != nil {
			t.Fatalf("案例「%s」解析 YAML 失敗：%v", c.name, err)
		}
		if document.Kind != yaml.DocumentNode || len(document.Content) != 1 {
			t.Fatalf("案例「%s」的 YAML 必須是單一份文件", c.name)
		}
		got := jobGateOf(document.Content[0])
		if got.If != c.want.If || got.ContinueOnError != c.want.ContinueOnError || !slices.Equal(got.Needs, c.want.Needs) {
			t.Errorf("案例「%s」：預期讀出 %+v，實際是 %+v", c.name, c.want, got)
		}
	}
}
