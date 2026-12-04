package workflows

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
	"gopkg.in/yaml.v3"
)

// 這個檔案放各 workflow 測試共用的輔助函式，命名不帶特定 workflow，
// Backend CI／CD、Backend Go CI、Infra CI、Deploy Test 與 Web CD 的測試檔都從這裡取用。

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

// decimalNumber 比對只由十進位數字組成的文字 (不含正負號與其他字元)；exit 後面的結束碼必須是這種寫法，才算固定的數字。
var decimalNumber = regexp.MustCompile(`^[0-9]+$`)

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
// 名稱以 require 開頭的函式負責載入 workflow 並把問題轉成測試失敗。命名不帶特定 workflow，Backend CI 與 Backend Go CI 共用。

// contentsReadOnly 是 permissions 只有 contents: read 的設定，唯讀的 job 必須剛好是這一組。
var contentsReadOnly = map[string]string{"contents": "read"}

// contentsWriteOnly 是 permissions 只有 contents: write 的設定，可寫入的 job (推送自動修正 commit) 必須剛好是這一組。
var contentsWriteOnly = map[string]string{"contents": "write"}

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

// headCommitRef 是檢查用的 checkout 必須設的 ref (多餘的空白與換行壓成一個空格之後比對)：
// PR 觸發時取 PR 分支最新的 commit，也就是自動修正 job 會修改的版本；push 與手動執行時沒有 PR，退回觸發的 commit。
const headCommitRef = "${{ github.event.pull_request.head.sha || github.sha }}"

// cannotAutofixClause 是「這次不會自動修正」的 if 條件：不是 pull_request 觸發 (push 與手動執行都沒有自動修正)，
// 或是 PR 來自 fork (修正推不回 fork)。檢查 job 最後一個「不會自動修正時失敗」的步驟，if 必須有這一段。
const cannotAutofixClause = "(github.event_name != 'pull_request' || github.event.pull_request.head.repo.full_name != github.repository)"

// registryActionPrefixes 是「登入映像倉庫、取得 AWS 權限或推送映像」的 action (uses 的開頭)；
// 只建置映像的 job 不能使用它們，否則即使 run 裡沒有 docker login 與 docker push，也能經由 action 登入或推送。
var registryActionPrefixes = []string{
	"docker/login-action@",
	"docker/build-push-action@",
	"aws-actions/amazon-ecr-login@",
	"aws-actions/configure-aws-credentials@",
}

// dockerBuildSetting 描述只建置映像的 job，docker build 必須帶的一個選項與它的值。
type dockerBuildSetting struct {
	// Option 是選項名稱，例如 --platform。
	Option string
	// Value 是選項必須有的值，每一次出現的值都必須等於它。
	Value string
	// Reason 是為什麼必須這樣設定，會寫進失敗訊息。
	Reason string
}

// requiredDockerBuildSettings 是只建置映像的 job，docker build 必須帶的三個選項。
// 和 Backend CD 與 Backend Go CD 共用的部署 workflow (deploy-backend-component.yml) 的建置旗標相同，
// 所以 CI 建出來的映像和正式部署的是同一種形式。
var requiredDockerBuildSettings = []dockerBuildSetting{
	{Option: "--provenance", Value: "false", Reason: "Lambda 只接受單一映像，新版 Docker (BuildKit) 預設附加的 provenance 會讓映像變成 manifest list"},
	{Option: "--sbom", Value: "false", Reason: "Lambda 只接受單一映像，新版 Docker (BuildKit) 預設附加的 SBOM 會讓映像變成 manifest list"},
	{Option: "--platform", Value: "linux/amd64", Reason: "必須指定 linux/amd64，才會建出和正式部署相同架構的映像"},
}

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
		problems = append(problems, fmt.Sprintf("concurrency.cancel-in-progress 必須明確寫 false (執行中的自動修正 job 不能被另一個 workflow 的修正 job 取消，否則可能停在推送途中)，實際是 %q", redactDigits(cancelInProgress)))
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

// endsWithExitOne 判斷 run 最後一行 (略過空白行與註解行，反斜線接續的行先接成一行) 是不是單獨一行 exit 1。
// 要求單獨一行是為了排除有條件的寫法 (cmd || exit 1、if 區塊裡的 exit 1) 與 exit 1 後面又接別的指令 (exit 1 || true)，
// 這些寫法都可能讓步驟沒有以非零結束。
func endsWithExitOne(run string) bool {
	lines := strings.Split(strings.ReplaceAll(run, "\\\n", " "), "\n")
	for index := len(lines) - 1; index >= 0; index-- {
		trimmed := strings.TrimSpace(lines[index])
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		return trimmed == "exit 1"
	}
	return false
}

// autofixFallbackProblems 檢查檢查 job 最後一個步驟是不是「不會自動修正時失敗」的步驟，回傳所有不符之處 (全部符合時是空清單)：
// 沒有任何步驟就無從檢查；最後一個步驟的 if 以 && 切開後必須剛好兩段，一段等於 failureClause (檢查有問題，壓空白之後比對)，
// 另一段等於 cannotAutofixClause (PR 以外與 fork 的 PR)；
// run 的最後必須單獨一行 exit 1 (見 endsWithExitOne)，而且不能設 continue-on-error，否則步驟失敗時 job 不會失敗。
func autofixFallbackProblems(steps []stepView, failureClause string) []string {
	if len(steps) == 0 {
		return []string{"沒有任何步驟，找不到最後一個「不會自動修正時失敗」的步驟"}
	}
	last := steps[len(steps)-1]
	var problems []string

	clauses := conditionClauses(last.If)
	wantFailure := strings.Join(strings.Fields(failureClause), " ")
	if !slices.Contains(clauses, wantFailure) {
		problems = append(problems, fmt.Sprintf("最後一個步驟 (%s) 的 if 缺少條件 %q (檢查有問題才需要失敗)，實際的條件是 %q", last.Name, wantFailure, redactAll(clauses)))
	}
	if !slices.Contains(clauses, cannotAutofixClause) {
		problems = append(problems, fmt.Sprintf("最後一個步驟 (%s) 的 if 缺少條件 %q (PR 以外與來自 fork 的 PR 都不會自動修正，兩種情況都要失敗；只排除 push 會讓 fork 的 PR 與手動執行的問題被悄悄放過)，實際的條件是 %q", last.Name, cannotAutofixClause, redactAll(clauses)))
	}
	if len(clauses) != 2 {
		problems = append(problems, fmt.Sprintf("最後一個步驟 (%s) 的 if 必須剛好是兩段以 && 串起來的條件 (檢查有問題，以及不會自動修正)，實際有 %d 段：%q", last.Name, len(clauses), redactAll(clauses)))
	}

	if !endsWithExitOne(last.Run) {
		problems = append(problems, fmt.Sprintf("最後一個步驟 (%s) 的 run 最後必須單獨一行 exit 1，條件成立時它才會讓 job 失敗；沒有的話，不會自動修正的問題會被悄悄放過", last.Name))
	}
	if last.ContinueOnError != "" && last.ContinueOnError != "false" {
		problems = append(problems, fmt.Sprintf("最後一個步驟 (%s) 不能設 continue-on-error (實際是 %q)，否則這個步驟失敗時 job 仍然成功", last.Name, redactDigits(last.ContinueOnError)))
	}
	return problems
}

// requireAutofixFallback 確認 workflow 裡 jobName 這個 job 的最後一個步驟是「不會自動修正時失敗」的步驟 (見 autofixFallbackProblems)；
// failureClause 是檢查有問題的條件，Backend CI 與 Backend Go CI 各自不同。
func requireAutofixFallback(t *testing.T, workflow *contract.Workflow, jobName, failureClause string) {
	t.Helper()
	steps := jobSteps(t, mustJob(t, workflow, jobName), jobName)
	for _, problem := range autofixFallbackProblems(steps, failureClause) {
		t.Errorf("job %s：%s", jobName, problem)
	}
}

// needsOutputConditionProblems 檢查修正 job 的 if 條件原文，回傳所有不符之處 (全部符合時是空清單)：
// 修正 job 靠 needs.<檢查 job>.outputs.<輸出名稱> 判斷檢查有沒有問題；檢查 job 若把輸出改名而沒改修正 job 的 if，
// 那個運算式會變成空字串，條件永遠不成立，修正 job 永遠被略過，其他測試卻都通過。所以規則是：
//   - 必須有 if，而且以 && 切開 (conditionClauses：先去掉外層的 ${{ }}，並把多餘的空白與換行壓成一個空格) 之後，
//     必須有一段剛好等於 needs.<checkJob>.outputs.<outputName> == 'true'
//     (寫成 == true、!= 'false'，或整段被括號與 || 包起來都不算剛好一段)；
//   - outputName 必須是檢查 job 實際宣告的輸出 (declaredOutputs，也就是檢查 job 的 outputs 底下的名稱)，沒有宣告的話運算式一定是空字串。
//
// || 出現在括號外時 (例如 a || b && needs.…) 是否會讓條件被繞過，由 pullRequestOnlyConditionProblems 檢查，這裡不重複。
func needsOutputConditionProblems(expression, checkJob, outputName string, declaredOutputs []string) []string {
	if strings.TrimSpace(expression) == "" {
		return []string{fmt.Sprintf("沒有 if 條件：修正 job 必須依 needs.%s.outputs.%s 判斷檢查有沒有問題，沒有 if 的話，沒有問題時也會執行", checkJob, outputName)}
	}
	var problems []string
	wantClause := fmt.Sprintf("needs.%s.outputs.%s == 'true'", checkJob, outputName)
	if clauses := conditionClauses(expression); !slices.Contains(clauses, wantClause) {
		problems = append(problems, fmt.Sprintf("if 缺少剛好一段 %q (修正 job 靠檢查 job 的輸出判斷要不要執行；寫成 == true、!= 'false'，或整段被括號與 || 包起來都不算)，實際的條件是 %q", wantClause, redactAll(clauses)))
	}
	if !slices.Contains(declaredOutputs, outputName) {
		problems = append(problems, fmt.Sprintf("檢查 job %s 沒有宣告輸出 %q (實際宣告的輸出是 %q)：needs.%s.outputs.%s 會是空字串，if 的條件永遠不成立，修正 job 永遠被略過", checkJob, outputName, redactAll(declaredOutputs), checkJob, outputName))
	}
	return problems
}

// requireNeedsOutputCondition 確認 workflow 裡修正 job (autofixJob) 的 if 接得上檢查 job (checkJob) 的輸出 (見 needsOutputConditionProblems)：
// autofixJob 的 needs 必須含 checkJob，if 必須有剛好一段 needs.<checkJob>.outputs.<outputName> == 'true'，
// 而且 outputName 必須是 checkJob 的 outputs 實際宣告的名稱。
func requireNeedsOutputCondition(t *testing.T, workflow *contract.Workflow, autofixJob, checkJob, outputName string) {
	t.Helper()
	fixNode := mustJob(t, workflow, autofixJob)
	if needs := jobNeeds(t, fixNode, autofixJob); !slices.Contains(needs, checkJob) {
		t.Errorf("job %s 的 needs 必須含 %s (實際是 %q)：if 用的 needs.%s.outputs 只有在 needs 裡的 job 才讀得到", autofixJob, checkJob, needs, checkJob)
	}
	expression, _ := textAt(fixNode, "if")
	outputsNode, _ := contract.Lookup(mustJob(t, workflow, checkJob), "outputs")
	for _, problem := range needsOutputConditionProblems(expression, checkJob, outputName, mappingKeys(outputsNode)) {
		t.Errorf("job %s：%s", autofixJob, problem)
	}
}

// isUVProgram 判斷 token 是不是 uv 本身：含路徑的寫法 (/usr/local/bin/uv) 也算。
func isUVProgram(token string) bool {
	name := token
	if slash := strings.LastIndex(name, "/"); slash >= 0 {
		name = name[slash+1:]
	}
	return name == "uv"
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

// 以下是「會把修正推回 repo 的自動修正 job」共用的安全規則：先檢查、通過才推送，不帶不安全的修正，不還原快取，
// 第三方 action 以 commit SHA 固定 (另外還有「同一個 action 在各處的版本一致」的檢查)。
// 判斷的部分同樣寫成不需要 *testing.T 的純函式 (回傳問題清單，空清單代表通過)，
// 名稱以 require 開頭的函式負責載入 workflow 並把問題轉成測試失敗。命名不帶特定 workflow，Backend CI 與 Backend Go CI 共用。

// unsafeFixesFlag 是 Ruff 允許套用「不安全的修正」的選項；
// 不安全的修正可能改變程式的行為，自動修正的 job 會把結果直接推回 PR 分支、沒有人審查，所以任何步驟都不能帶它。
const unsafeFixesFlag = "--unsafe-fixes"

// programName 回傳指令第一個詞的程式名稱：含路徑的寫法 (.venv/bin/ruff) 只留最後一段 (ruff)。
func programName(token string) string {
	if slash := strings.LastIndex(token, "/"); slash >= 0 {
		return token[slash+1:]
	}
	return token
}

// ruffSubcommandIndex 回傳指令裡「ruff 後面緊接著 subcommand」的 ruff 位置；沒有時回傳 -1。
// ruff 出現在任何位置都會算，所以 uv run --no-sync ruff check . 這種前面帶 uv run 與選項的寫法也認得。
func ruffSubcommandIndex(command []string, subcommand string) int {
	for index := 0; index+1 < len(command); index++ {
		if programName(command[index]) == "ruff" && command[index+1] == subcommand {
			return index
		}
	}
	return -1
}

// isRuffLintCheck 判斷一個指令是不是只檢查、不修正的 ruff check：
// ruff 後面緊接 check，而且指令裡沒有 --fix (含 --fix-only 這類以 --fix 開頭的選項) 與 --exit-zero (有問題也回傳成功，等於沒有檢查)。
func isRuffLintCheck(command []string) bool {
	index := ruffSubcommandIndex(command, "check")
	if index < 0 {
		return false
	}
	return !slices.ContainsFunc(command[index:], func(token string) bool {
		return strings.HasPrefix(token, "--fix") || strings.HasPrefix(token, "--exit-zero")
	})
}

// isRuffFormatCheck 判斷一個指令是不是只檢查格式、不改檔案的 ruff format --check：ruff 後面緊接 format，而且指令裡有 --check。
func isRuffFormatCheck(command []string) bool {
	index := ruffSubcommandIndex(command, "format")
	return index >= 0 && slices.Contains(command[index:], "--check")
}

// isGitPush 判斷一個指令是不是 git push：git 後面緊接 push，git 出現在任何位置都會算 (例如 sudo git push)。
// 只逐詞比對本專案自己寫的指令：git 與 push 之間若夾了全域選項 (git -C 目錄 push) 不會被認出來。
func isGitPush(command []string) bool {
	for index := 0; index+1 < len(command); index++ {
		if programName(command[index]) == "git" && command[index+1] == "push" {
			return true
		}
	}
	return false
}

// isGofmtListInvocation 判斷一串 token 是不是只列出格式不符檔案的 gofmt：程式名稱 (用 programName，含路徑的寫法也認得) 剛好是 gofmt，
// gofmt 後面有單獨的 -l，而且沒有單獨的 -w。-w 會直接改寫檔案，不是檢查，所以 gofmt -w . 與 gofmt -l -w . 都不算；
// 程式名稱只是以 gofmt 開頭的其他程式 (例如 gofmt-extra) 也不算。
func isGofmtListInvocation(tokens []string) bool {
	index := slices.IndexFunc(tokens, func(token string) bool { return programName(token) == "gofmt" })
	if index < 0 {
		return false
	}
	options := tokens[index+1:]
	return slices.Contains(options, "-l") && !slices.Contains(options, "-w")
}

// quotedSubstitutionCommand 回傳 token 裡命令替換 $(...) 的內層指令 (切成 token)；token 不是這種寫法時回傳 nil。
// shellTokens 把引號內的內容當成同一個 token，不處理引號內的 $(...)：Go 版 workflow 的 unformatted="$(gofmt -l .)"
// 切出來只有 unformatted=$(gofmt -l .) 這一個 token，shellCommands 看不到裡面的 gofmt。
// 這裡把 token 裡第一個 $( 之後、結尾的 ) 之前的文字再切一次，讓呼叫端認得出裡面的指令；不改動 shellTokens 與 shellCommands，其他測試共用它們。
// 只處理 $(...) 剛好是 token 結尾的寫法 (NAME=$(...)、整個 token 就是 $(...))，不處理巢狀的 $(...)，
// 也不處理 $(...) 後面還接文字的寫法 (例如 "$(gofmt -l .) 個檔案")。
func quotedSubstitutionCommand(token string) []string {
	start := strings.Index(token, "$(")
	if start < 0 || !strings.HasSuffix(token, ")") {
		return nil
	}
	return shellTokens(token[start+len("$(") : len(token)-len(")")])
}

// isGofmtListCheck 判斷一個指令是不是只列出格式不符檔案的 gofmt -l：指令本身是 gofmt -l (見 isGofmtListInvocation)，
// 或指令的某個 token 是引號內的命令替換，而裡面是 gofmt -l (見 quotedSubstitutionCommand)，
// 所以 gofmt -l .、unformatted="$(gofmt -l .)"、unformatted=$(gofmt -l .)、test -z "$(gofmt -l .)" 都認得；有 -w 的 gofmt 不算。
// 只逐詞比對本專案自己寫的指令：gofmt -l 只負責列出檔案，結束碼一律是 0，是否讓步驟失敗要看後面有沒有檢查列出的結果並 exit 1，這裡不判斷 (由 verificationExitProblems 檢查確認步驟有 exit 非 0)。
func isGofmtListCheck(command []string) bool {
	if isGofmtListInvocation(command) {
		return true
	}
	return slices.ContainsFunc(command, func(token string) bool {
		return isGofmtListInvocation(quotedSubstitutionCommand(token))
	})
}

// pushVerification 描述自動修正 job 在推送之前必須出現的一種檢查；
// 每個 job 檢查的指令不同 (Python 版是 Ruff，Go 版是 gofmt)，所以由呼叫端傳入這個 job 要求的檢查清單 (見 ruffPushVerifications 與 gofmtPushVerifications)。
type pushVerification struct {
	// Name 是這種檢查的名稱，用在失敗訊息，例如 ruff format --check。
	Name string
	// Matches 判斷 shellCommands 切出的一個指令是不是這種檢查。
	Matches func(command []string) bool
	// MissingReason 是整個 job 都沒有這種檢查時，失敗訊息補充的說明：為什麼推送之前一定要先有它。
	MissingReason string
}

// ruffPushVerifications 是 Python 版自動修正 job (Backend CI 的 lint-autofix) 推送之前必須出現的兩種檢查：
// ruff check (只檢查：不帶 --fix 與 --exit-zero) 與 ruff format --check。
var ruffPushVerifications = []pushVerification{
	{Name: "ruff check (只檢查：不帶 --fix 與 --exit-zero)", Matches: isRuffLintCheck, MissingReason: "推送之前必須先確認沒有剩下的 Ruff 問題"},
	{Name: "ruff format --check", Matches: isRuffFormatCheck, MissingReason: "推送之前必須先確認格式沒有剩下的問題"},
}

// gofmtPushVerifications 是 Go 版自動修正 job (Backend Go CI 的 format-autofix) 推送之前必須出現的檢查：
// gofmt -l (只列出格式不符的檔案：不帶 -w)。
var gofmtPushVerifications = []pushVerification{
	{Name: "gofmt -l (只列出格式不符的檔案：不帶 -w)", Matches: isGofmtListCheck, MissingReason: "推送之前必須先確認沒有剩下的 gofmt 格式問題"},
}

// pushAfterVerificationProblems 檢查自動修正 job 的步驟，回傳所有不符之處 (全部符合時是空清單)：「先檢查、通過才推送」。
// verifications 是這個 job 推送之前必須出現的檢查 (Python 版是 ruffPushVerifications，Go 版是 gofmtPushVerifications)。
// 以 GITHUB_TOKEN 推回的 commit 不會觸發 CI；若先推回再檢查失敗，失敗結果會掛在舊的 commit 上，
// PR 最新的 commit 沒有任何檢查，容易被忽略、甚至被合併。所以規則是：
//   - 必須有執行 git push 的步驟，以及 verifications 的每一種檢查，缺任何一種都算問題；
//   - 每個推送步驟的位置都必須在所有檢查最後出現的位置「之後」，推送與檢查放在同一個步驟也算問題；
//   - 檢查步驟不能設 continue-on-error (否則檢查失敗後步驟仍算成功，後面的推送照樣執行)，也不能有 if (否則條件不成立時檢查被略過，推送照樣執行)；
//   - 推送步驟不能有 if：if: always() 或 failure() 會讓檢查失敗時仍然推送，沒有特殊需要就一律禁止；
//   - 推送步驟也不能設 continue-on-error：推送失敗 (例如遠端已有新 commit 而被拒絕) 會被當成成功，job 顯示通過，修正卻沒有推回去。
//
// 先後以步驟在清單裡的位置判斷 (jobSteps 回傳的清單位置就是步驟在 job 裡的位置)。
// 只逐詞比對本專案自己寫的指令，不處理 || true 或 set +e 這類在步驟內部吞掉失敗的寫法。
func pushAfterVerificationProblems(steps []stepView, verifications []pushVerification) []string {
	var problems []string
	// lastIndexes 的第 i 項是 verifications 第 i 種檢查最後出現的步驟位置，沒有出現過是 -1
	lastIndexes := make([]int, len(verifications))
	for i := range lastIndexes {
		lastIndexes[i] = -1
	}
	var pushes []int
	for index, step := range steps {
		commands := shellCommands(step.Run)
		// checkNames 是這個步驟執行的檢查名稱，不是檢查步驟時是空的
		var checkNames []string
		for i, verification := range verifications {
			if slices.ContainsFunc(commands, verification.Matches) {
				lastIndexes[i] = index
				checkNames = append(checkNames, verification.Name)
			}
		}
		if len(checkNames) > 0 {
			if step.ContinueOnError != "" && step.ContinueOnError != "false" {
				problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 是推送之前的檢查，不能設 continue-on-error (實際是 %q)：檢查失敗後步驟仍會算成功，後面的推送照樣執行，沒通過檢查的修正就被推回 PR 分支；這個步驟執行的檢查：「%s」", index+1, step.Name, redactDigits(step.ContinueOnError), strings.Join(checkNames, "、")))
			}
			if strings.TrimSpace(step.If) != "" {
				problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 是推送之前的檢查，不能有 if (實際是 %q)：條件不成立時檢查會被略過，後面的推送卻照樣執行，沒檢查過的修正就被推回 PR 分支；這個步驟執行的檢查：「%s」", index+1, step.Name, redactDigits(step.If), strings.Join(checkNames, "、")))
			}
		}
		if slices.ContainsFunc(commands, isGitPush) {
			pushes = append(pushes, index)
		}
	}

	if len(pushes) == 0 {
		problems = append(problems, "沒有任何步驟執行 git push：自動修正 job 要把修正推回 PR 分支，掃描範圍不對的話，「先檢查、通過才推送」的檢查等於沒有做")
	}
	for i, verification := range verifications {
		if lastIndexes[i] < 0 {
			problems = append(problems, fmt.Sprintf("沒有任何步驟執行 %s：%s；以 GITHUB_TOKEN 推回的 commit 不會觸發 CI，沒有這項檢查，推回之後就沒有任何檢查會看到它", verification.Name, verification.MissingReason))
		}
	}

	// lastCheck 是所有檢查最後出現的步驟位置，推送必須排在它之後；一種檢查都沒出現時是 -1
	lastCheck := -1
	for _, lastIndex := range lastIndexes {
		lastCheck = max(lastCheck, lastIndex)
	}
	for _, index := range pushes {
		push := steps[index]
		if strings.TrimSpace(push.If) != "" {
			problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 執行 git push，不能有 if (實際是 %q)：if: always() 或 failure() 會讓檢查失敗時仍然推送；推送只該在前面所有步驟都成功時才執行，沒有特殊需要就不要寫 if", index+1, push.Name, redactDigits(push.If)))
		}
		if push.ContinueOnError != "" && push.ContinueOnError != "false" {
			problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 執行 git push，不能設 continue-on-error (實際是 %q)：推送失敗 (例如遠端已有新 commit 而被拒絕) 會被當成成功，job 顯示通過，修正卻沒有推回 PR 分支", index+1, push.Name, redactDigits(push.ContinueOnError)))
		}
		if lastCheck >= 0 && index <= lastCheck {
			problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 執行 git push，但最後一次檢查在第 %d 個步驟 (%s)：推送必須排在所有檢查之後 (和檢查放在同一個步驟也不行)。以 GITHUB_TOKEN 推回的 commit 不會觸發 CI，若先推回再檢查失敗，失敗結果會掛在舊的 commit 上，PR 最新的 commit 沒有任何檢查，容易被忽略、甚至被合併", index+1, push.Name, lastCheck+1, steps[lastCheck].Name))
		}
	}
	return problems
}

// isExitNonZero 判斷一個指令是不是 exit 加上固定的非 0 結束碼：剛好兩個 token，第一個是 exit，第二個是 1 到 255 的十進位整數 (exit 1、exit 2 算)。
// exit 0、單獨的 exit (結束碼取自上一個指令，可能是 0)、exit "$status" 與 exit $? 這類不是固定數字的寫法、超出範圍的 exit 256 (結束碼會變成 0)、
// 以及 exit 後面還接別的 token 的寫法都不算。必須是指令的第一個 token，所以引號內的整段文字 (echo "exit 1")、註解行與行尾的註解都不算。
func isExitNonZero(command []string) bool {
	if len(command) != 2 || command[0] != "exit" || !decimalNumber.MatchString(command[1]) {
		return false
	}
	code, err := strconv.Atoi(command[1])
	return err == nil && code >= 1 && code <= 255
}

// verificationExitProblems 檢查自動修正 job 推送之前的確認步驟，回傳所有不符之處 (全部符合時是空清單)：
// 確認步驟 (任何一種 verifications 認得的檢查所在的步驟，認法與 pushAfterVerificationProblems 相同) 至少要有一個指令是 exit 加上固定的非 0 整數 (見 isExitNonZero)；
// 一個確認步驟都沒有時也算問題 (沒有東西可以檢查，掃描範圍不對的話，這項檢查等於沒有做)。
// 本專案的兩個自動修正 job 都靠步驟裡的 exit 1 讓確認失敗：Ruff 的結束碼被 || status=1 收下，gofmt -l 列出不符的檔案時也回傳 0。
// 沒有 exit 非 0，確認失敗時步驟仍算成功，後面的推送照樣執行，沒通過確認的修正就被推回 PR 分支。
// 這個規則只適用於這種靠 exit 擋下推送的寫法；確認指令直接放在步驟裡、自己的結束碼就能讓步驟失敗時，不需要 exit，所以不併入 pushAfterVerificationProblems，由呼叫端決定要不要套用。
// 只逐詞比對本專案自己寫的指令，不判斷 exit 是不是在正確的條件下執行 (例如被 || true 吞掉)。
func verificationExitProblems(steps []stepView, verifications []pushVerification) []string {
	var problems []string
	checkSteps := 0
	for index, step := range steps {
		commands := shellCommands(step.Run)
		// checkNames 是這個步驟執行的檢查名稱，不是檢查步驟時是空的
		var checkNames []string
		for _, verification := range verifications {
			if slices.ContainsFunc(commands, verification.Matches) {
				checkNames = append(checkNames, verification.Name)
			}
		}
		if len(checkNames) == 0 {
			continue
		}
		checkSteps++
		if !slices.ContainsFunc(commands, isExitNonZero) {
			problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 是推送之前的檢查「%s」，但沒有任何指令是 exit 加上固定的非 0 整數 (例如 exit 1)：檢查工具的結束碼在這裡被收下 (例如 || status=1) 或本來就是 0 (例如 gofmt -l 列出檔案時也回傳 0)，沒有 exit 非 0，確認失敗時步驟仍算成功，後面的推送照樣執行，沒通過確認的修正就被推回 PR 分支", index+1, step.Name, strings.Join(checkNames, "、")))
		}
	}
	if checkSteps == 0 {
		problems = append(problems, "沒有任何步驟執行推送之前的檢查，無從檢查確認失敗時步驟會不會以 exit 非 0 結束：掃描範圍不對的話，這項檢查等於沒有做")
	}
	return problems
}

// requirePushAfterVerification 確認 workflow 裡 jobName 這個自動修正 job 先檢查、通過才推送 (見 pushAfterVerificationProblems)，
// 而且確認步驟在確認失敗時會以 exit 非 0 讓步驟失敗 (見 verificationExitProblems)，確認失敗才擋得下後面的推送；
// verifications 是這個 job 推送之前必須出現的檢查，不能是空清單 (沒有指定任何檢查，這項測試就等於沒有做)。
func requirePushAfterVerification(t *testing.T, workflow *contract.Workflow, jobName string, verifications []pushVerification) {
	t.Helper()
	if len(verifications) == 0 {
		t.Fatalf("job %s 沒有指定推送之前必須出現的檢查，「先檢查、通過才推送」的檢查等於沒有做", jobName)
	}
	steps := jobSteps(t, mustJob(t, workflow, jobName), jobName)
	for _, problem := range pushAfterVerificationProblems(steps, verifications) {
		t.Errorf("job %s：%s", jobName, problem)
	}
	for _, problem := range verificationExitProblems(steps, verifications) {
		t.Errorf("job %s：%s", jobName, problem)
	}
}

// isUnsafeFixesToken 判斷一個 token 是不是 --unsafe-fixes：以它開頭都算，所以 --unsafe-fixes=true 之類的寫法也抓得到 (--no-unsafe-fixes 是關閉，不算)。
func isUnsafeFixesToken(token string) bool {
	return strings.HasPrefix(token, unsafeFixesFlag)
}

// unsafeFixesProblems 檢查步驟清單，回傳所有帶了 --unsafe-fixes 的地方 (全部沒有時是空清單)：
// 每個步驟 run 裡的每個指令，以及 with 底下的每個輸入 (例如 ruff 的 action 以 args 傳入選項)，只要有 token 以 --unsafe-fixes 開頭就算問題。
// 引號內的整段文字是一個 token (例如 echo 的說明)，除非整段文字就是以 --unsafe-fixes 開頭，否則不算；註解行不算。
func unsafeFixesProblems(steps []stepView) []string {
	var problems []string
	for index, step := range steps {
		for _, command := range shellCommands(step.Run) {
			if slices.ContainsFunc(command, isUnsafeFixesToken) {
				problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 執行了 %s，帶了 %s：不安全的修正可能改變程式的行為，而自動修正的 job 會把結果直接推回 PR 分支、沒有人審查，所以任何步驟都不能帶它", index+1, step.Name, redactCommand(command), unsafeFixesFlag))
			}
		}
		for _, name := range slices.Sorted(maps.Keys(step.With)) {
			if slices.ContainsFunc(shellTokens(step.With[name]), isUnsafeFixesToken) {
				problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 的 with.%s 帶了 %s (實際是 %q)：不安全的修正可能改變程式的行為，而自動修正的 job 會把結果直接推回 PR 分支、沒有人審查，所以任何步驟都不能帶它", index+1, step.Name, name, unsafeFixesFlag, redactDigits(step.With[name])))
			}
		}
	}
	return problems
}

// requireNoUnsafeFixes 確認 workflow 每個 job 的每個步驟都沒有帶 --unsafe-fixes (見 unsafeFixesProblems)；
// 沒有 steps 的 job (例如呼叫 reusable workflow 的 job) 略過，但整份 workflow 至少要掃到一個步驟，避免掃描範圍不對、檢查等於沒有做。
func requireNoUnsafeFixes(t *testing.T, workflow *contract.Workflow) {
	t.Helper()
	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("%s 取得 job 清單失敗：%v", workflow.Path, err)
	}
	scanned := 0
	for _, name := range names {
		job := mustJob(t, workflow, name)
		if _, hasSteps := contract.Lookup(job, "steps"); !hasSteps {
			continue
		}
		steps := jobSteps(t, job, name)
		scanned += len(steps)
		for _, problem := range unsafeFixesProblems(steps) {
			t.Errorf("job %s：%s", name, problem)
		}
	}
	if scanned == 0 {
		t.Errorf("%s 沒有掃到任何步驟，掃描範圍不對的話，--unsafe-fixes 的檢查等於沒有做", workflow.Path)
	}
}

// setupCacheProblems 檢查步驟清單裡的安裝工具步驟，回傳所有不符之處 (全部符合時是空清單)：
// 至少要有一個 uses 以 actionPrefix 開頭的步驟 (prefix 要含 @，才不會誤認名稱只是前綴相同的其他 action)，
// 而且每一個的 with.<key> 都必須明確寫 false；沒寫 (預設值可能開啟快取) 或寫成其他值 (true、運算式) 都算問題。
// 快取的內容可能被別的 run 寫入，可寫入、會把修正推回 repo 的 job 不還原快取。
func setupCacheProblems(steps []stepView, actionPrefix, key string) []string {
	action := strings.TrimSuffix(actionPrefix, "@")
	var problems []string
	found := 0
	for index, step := range steps {
		if !strings.HasPrefix(step.Uses, actionPrefix) {
			continue
		}
		found++
		value, set := step.With[key]
		switch {
		case !set:
			problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 的 %s 沒有設 %s: false：沒寫就是用預設值，而預設可能開啟快取；快取內容可能被別的 run 寫入，可寫入、會把修正推回 repo 的 job 不還原快取", index+1, step.Name, action, key))
		case value != "false":
			problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 的 %s 必須設 %s: false，實際是 %q：快取內容可能被別的 run 寫入，可寫入、會把修正推回 repo 的 job 不還原快取", index+1, step.Name, action, key, redactDigits(value)))
		}
	}
	if found == 0 {
		problems = append(problems, fmt.Sprintf("沒有使用 %s 的步驟：這個 job 必須明確把 %s 設成 false，掃描範圍不對的話，關閉快取的檢查等於沒有做", action, key))
	}
	return problems
}

// requireSetupCacheDisabled 確認 workflow 裡 jobName 這個可寫入的 job，每個 uses 以 actionPrefix 開頭的步驟都明確把 with.<key> 設成 false (見 setupCacheProblems)。
func requireSetupCacheDisabled(t *testing.T, workflow *contract.Workflow, jobName, actionPrefix, key string) {
	t.Helper()
	steps := jobSteps(t, mustJob(t, workflow, jobName), jobName)
	for _, problem := range setupCacheProblems(steps, actionPrefix, key) {
		t.Errorf("job %s：%s", jobName, problem)
	}
}

// 以下是「可寫入的 job 裡，第三方 action 必須以 commit SHA 固定」與「同一個 action 在各處的版本必須一致」的規則。
// 可寫入的 job (例如自動修正 job) 會刻意保留推送用的 token (存在 .git/config)，之後才執行第三方 action；
// 第三方 action 的 tag 與分支可以被移動或覆寫，上游被入侵時，那個步驟就讀得到 token、能推送到本 repo 的任何分支；commit SHA 不會被移動。
// 同樣寫成不需要 *testing.T 的純函式 (回傳問題清單，空清單代表通過)，名稱以 require 開頭的函式負責載入 workflow 並把問題轉成測試失敗。

// commitSHAPattern 比對 40 碼小寫十六進位的 git commit SHA；整段文字都必須符合，所以 39 碼、41 碼與大寫的十六進位都不算。
var commitSHAPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// dockerDigestPattern 比對固定 docker 映像用的 digest：sha256: 加 64 碼小寫十六進位；整段文字都必須符合。
var dockerDigestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// officialActionPrefix 是 GitHub 官方 action (actions/checkout、actions/setup-go 等) 在步驟 uses 的開頭，這些 action 可以維持版本 tag；
// 含斜線才不會誤認名稱只是前綴相似的第三方 action (例如 actions-xxx/checkout)。
const officialActionPrefix = "actions/"

// localActionPrefix 是 repo 內本地 action 在步驟 uses 的開頭 (例如 ./.github/actions/xxx)；
// 它的內容就在這個 repo 裡、跟著 commit 走，不需要版本。
const localActionPrefix = "./"

// dockerActionPrefix 是直接以 docker 映像當 action 的 uses 開頭 (docker://映像名稱@sha256:...)。
const dockerActionPrefix = "docker://"

// unpinnedActionReason 是「第三方 action 沒有以 commit SHA 固定」失敗訊息共用的原因說明。
const unpinnedActionReason = "tag 與分支都可以被移動或覆寫，上游被入侵時，可寫入的 job 保留著推送用的 token，這個步驟就讀得到它、能推送到本 repo 的任何分支；commit SHA 不會被移動"

// isWritableJob 判斷一個 job 是不是「可寫入的 job」：workflowGrants 是 workflow 層級的 permissions，jobGrants 是 job 層級的 (沒寫時傳 nil)。
// job 層級有任何一項權限是 write 就算；workflow 層級有任何一項是 write 時，所有 job 都算 (防呆：
// 這代表預設就能寫入，即使某個 job 自己又寫了唯讀的 permissions，也保守地當作可寫入)。
func isWritableJob(workflowGrants, jobGrants map[string]string) bool {
	return len(writeGrants(workflowGrants)) > 0 || len(writeGrants(jobGrants)) > 0
}

// unpinnedActionProblems 檢查步驟清單裡每個步驟的 uses，回傳所有不符之處 (全部符合時是空清單)：
//   - 沒有 uses (只有 run 的步驟)、以 officialActionPrefix 開頭 (GitHub 官方 action)、以 localActionPrefix 開頭 (repo 內的本地 action) 的步驟不檢查；
//   - 其他都算第三方 action：@ 後面的版本必須是 40 碼小寫十六進位的 commit SHA，沒有 @、是 tag (v10.4.2、v10)、分支 (main)、
//     長度不是 40 碼或含大寫都算問題；
//   - docker:// 開頭的映像必須以 @sha256: 加 64 碼小寫十六進位的 digest 固定，只寫 tag 或沒寫版本都算問題。
//
// 第幾個步驟以步驟在清單裡的位置判斷；訊息裡印出的內容都先遮蔽 6 位以上的連續數字 (docker 映像的網址可能含 AWS 帳號 ID)。
func unpinnedActionProblems(steps []stepView) []string {
	var problems []string
	for index, step := range steps {
		uses := step.Uses
		if uses == "" || strings.HasPrefix(uses, officialActionPrefix) || strings.HasPrefix(uses, localActionPrefix) {
			continue
		}

		action, ref, hasRef := strings.Cut(uses, "@")
		wanted, pinned := "40 碼小寫十六進位的 commit SHA", commitSHAPattern.MatchString(ref)
		if strings.HasPrefix(uses, dockerActionPrefix) {
			wanted, pinned = "sha256: 加 64 碼小寫十六進位的 digest", dockerDigestPattern.MatchString(ref)
		}
		if pinned {
			continue
		}

		if !hasRef {
			problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 使用第三方 action %s，沒有寫版本，必須在名稱後面加 @ 與 %s：%s", index+1, step.Name, redactDigits(action), wanted, unpinnedActionReason))
			continue
		}
		problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 使用第三方 action %s，版本寫成 %q，必須改成 %s：%s", index+1, step.Name, redactDigits(action), redactDigits(ref), wanted, unpinnedActionReason))
	}
	return problems
}

// requireWriteJobsPinThirdPartyActions 確認 workflow 裡每個「可寫入的 job」(見 isWritableJob：job 層級或 workflow 層級的 permissions 有 write)，
// 它的第三方 action 都以 commit SHA 固定 (見 unpinnedActionProblems)；唯讀的 job 不檢查。
// 整份 workflow 找不到任何可寫入的 job 時也算失敗，避免掃描範圍不對、檢查等於沒有做。
// 可寫入的 job 必須有 steps：沒有 steps 的 job (例如呼叫 reusable workflow) 會讓測試立刻失敗，不會悄悄略過。
func requireWriteJobsPinThirdPartyActions(t *testing.T, workflow *contract.Workflow) {
	t.Helper()
	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("%s 取得 job 清單失敗：%v", workflow.Path, err)
	}
	workflowGrants, _ := permissionsOf(t, workflow.Document, workflow.Path+" 的 workflow 層級")

	writable := 0
	for _, name := range names {
		job := mustJob(t, workflow, name)
		jobGrants, _ := permissionsOf(t, job, "job "+name)
		if !isWritableJob(workflowGrants, jobGrants) {
			continue
		}
		writable++
		for _, problem := range unpinnedActionProblems(jobSteps(t, job, name)) {
			t.Errorf("job %s：%s", name, problem)
		}
	}
	if writable == 0 {
		t.Errorf("%s 找不到任何可寫入的 job (job 層級或 workflow 層級的 permissions 有 write)：掃描範圍不對的話，第三方 action 是否以 commit SHA 固定的檢查等於沒有做", workflow.Path)
	}
}

// actionUsage 是某個 job 裡一個步驟使用某個 action 的紀錄，用來比對同一個 action 在各處的版本是否一致。
type actionUsage struct {
	// Job 是步驟所在的 job 名稱。
	Job string
	// Number 是步驟在 job 裡的順序，從 1 開始 (第幾個步驟)。
	Number int
	// StepName 是步驟的 name，沒有寫時是空字串。
	StepName string
	// Uses 是步驟 uses 的完整內容 (含 @ 後面的版本，不含行尾的 YAML 註解)。
	Uses string
}

// actionUsagesIn 回傳步驟清單裡 uses 以 actionPrefix 開頭的步驟，依清單順序；jobName 是這份步驟清單所在的 job 名稱。
// actionPrefix 要含 @ (例如 astral-sh/setup-uv@)，才不會誤認名稱只是前綴相同的其他 action；run 裡提到的名稱不算。
func actionUsagesIn(jobName string, steps []stepView, actionPrefix string) []actionUsage {
	var usages []actionUsage
	for index, step := range steps {
		if strings.HasPrefix(step.Uses, actionPrefix) {
			usages = append(usages, actionUsage{Job: jobName, Number: index + 1, StepName: step.Name, Uses: step.Uses})
		}
	}
	return usages
}

// actionRefMismatchProblems 檢查同一個 action (actionName，只用在失敗訊息) 在各處的使用紀錄，回傳不符之處 (全部符合時是空清單)：
// 至少要有一處使用，而且每一處的 uses 都必須完全相同 (版本也一樣)，同一個 job 裡有兩處不同也算；
// 升級時必須一起改，只升級其中一處會讓同一份 workflow 同時存在不同版本的 action。
// 不一致時，訊息依紀錄的順序列出每一處的 job、步驟與 uses (先遮蔽 6 位以上的連續數字)。
func actionRefMismatchProblems(actionName string, usages []actionUsage) []string {
	if len(usages) == 0 {
		return []string{fmt.Sprintf("沒有任何步驟使用 %s：掃描範圍不對的話，各處版本是否一致的檢查等於沒有做", actionName)}
	}
	distinct := map[string]bool{}
	places := make([]string, 0, len(usages))
	for _, usage := range usages {
		distinct[usage.Uses] = true
		places = append(places, fmt.Sprintf("job %s 的第 %d 個步驟 (%s) 是 %q", usage.Job, usage.Number, usage.StepName, redactDigits(usage.Uses)))
	}
	if len(distinct) == 1 {
		return nil
	}
	return []string{fmt.Sprintf("%s 在各處的寫法必須完全相同 (升級時要一起改，只升級其中一處會讓同一份 workflow 同時存在不同版本的 action)，目前有 %d 種不同的寫法：%s", actionName, len(distinct), strings.Join(places, "；"))}
}

// requireSameActionRef 確認 workflow 裡每個 job 的每個 uses 以 actionPrefix 開頭的步驟，uses 都完全相同，而且至少有一處 (見 actionRefMismatchProblems)；
// 沒有 steps 的 job (例如呼叫 reusable workflow 的 job) 略過。actionPrefix 要含 @，例如 astral-sh/setup-uv@。
func requireSameActionRef(t *testing.T, workflow *contract.Workflow, actionPrefix string) {
	t.Helper()
	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("%s 取得 job 清單失敗：%v", workflow.Path, err)
	}
	var usages []actionUsage
	for _, name := range names {
		job := mustJob(t, workflow, name)
		if _, hasSteps := contract.Lookup(job, "steps"); !hasSteps {
			continue
		}
		usages = append(usages, actionUsagesIn(name, jobSteps(t, job, name), actionPrefix)...)
	}
	for _, problem := range actionRefMismatchProblems(strings.TrimSuffix(actionPrefix, "@"), usages) {
		t.Errorf("%s：%s", workflow.Path, problem)
	}
}

// optionValues 回傳指令裡所有以 names 其中之一指定的選項值，順序和指令裡寫的相同；沒有時回傳 nil。
// 兩種寫法都認得：選項與值分開 (--platform linux/amd64、-f Dockerfile)，以及以 = 連接 (--platform=linux/amd64)；
// 選項是最後一個 token (後面沒有值) 時，值記為空字串。
// 不處理短選項與值直接黏在一起的寫法 (-fDockerfile) 或多個短選項合併 (-qf)，遇到這類寫法時檢查會失敗 (找不到選項)，不會被放行。
func optionValues(command []string, names ...string) []string {
	var values []string
	for index, token := range command {
		for _, name := range names {
			switch {
			case token == name:
				if index+1 < len(command) {
					values = append(values, command[index+1])
				} else {
					values = append(values, "")
				}
			case strings.HasPrefix(token, name+"="):
				values = append(values, strings.TrimPrefix(token, name+"="))
			}
		}
	}
	return values
}

// dockerInvocations 回傳 run 裡每個 docker 指令從 docker 開始的 token (docker 前面的 sudo 之類不留)，
// 每個指令只看第一個 docker；判斷 docker 的方式與 dockerCommandsOutsideAllowlist 相同 (isDockerProgram)。
func dockerInvocations(run string) [][]string {
	var invocations [][]string
	for _, command := range shellCommands(run) {
		if index := slices.IndexFunc(command, isDockerProgram); index >= 0 {
			invocations = append(invocations, command[index:])
		}
	}
	return invocations
}

// isDockerBuild 判斷一個從 docker 開始的指令是不是 docker build：第一個 token 去掉反引號後，程式名稱 (用 programName，含路徑的寫法 /usr/bin/docker 也認得)
// 必須剛好是 docker，所以名稱只是以 docker 結尾的其他程式 (nvidia-docker、podman-docker) 與 docker-compose 都不算；
// 第二個 token 必須直接是 build，所以 docker buildx build 與先接全域選項的寫法 (docker -H 位址 build) 也不算。
func isDockerBuild(invocation []string) bool {
	return len(invocation) >= 2 && programName(strings.Trim(invocation[0], "`")) == "docker" && invocation[1] == "build"
}

// isImageExportOption 判斷 docker build 的一個參數是不是會把映像推送或匯出到別處的選項：
// --push、--output (含 = 連接值的寫法)，以及短選項 -o (含值黏在一起的寫法)。
func isImageExportOption(argument string) bool {
	return argument == "--push" || strings.HasPrefix(argument, "--push=") ||
		argument == "--output" || strings.HasPrefix(argument, "--output=") ||
		(strings.HasPrefix(argument, "-o") && !strings.HasPrefix(argument, "--"))
}

// describeOptionValues 把 optionValues 的結果轉成失敗訊息用的描述：沒有值代表指令沒有帶這個選項，否則列出實際看到的值 (遮蔽 6 位以上的連續數字)。
func describeOptionValues(values []string) string {
	if len(values) == 0 {
		return "沒有帶這個選項"
	}
	return "的值是 " + redactCommand(values)
}

// dockerBuildArgumentProblems 檢查一個 docker build 指令 (arguments 是 build 後面的參數) 的建置參數，回傳所有不符之處：
// requiredDockerBuildSettings 的每個選項都要有而且值正確；-f (或 --file) 必須指定 dockerfile；
// 建置目錄 buildDirectory 必須是最後一個參數；不能帶 --push、--output、-o。stepName 只用在失敗訊息。
func dockerBuildArgumentProblems(stepName string, arguments []string, dockerfile, buildDirectory string) []string {
	var problems []string
	for _, setting := range requiredDockerBuildSettings {
		values := optionValues(arguments, setting.Option)
		if len(values) > 0 && !slices.ContainsFunc(values, func(value string) bool { return value != setting.Value }) {
			continue
		}
		problems = append(problems, fmt.Sprintf("步驟 %q 的 docker build 必須帶 %s=%s (%s)，實際%s", stepName, setting.Option, setting.Value, setting.Reason, describeOptionValues(values)))
	}

	files := optionValues(arguments, "-f", "--file")
	if len(files) == 0 || slices.ContainsFunc(files, func(file string) bool { return file != dockerfile }) {
		problems = append(problems, fmt.Sprintf("步驟 %q 的 docker build 必須以 -f %s 指定 Dockerfile，才會建置到正式部署用的那一個，實際%s", stepName, dockerfile, describeOptionValues(files)))
	}

	switch {
	case len(arguments) == 0:
		problems = append(problems, fmt.Sprintf("步驟 %q 的 docker build 沒有任何參數，必須以 %s 當最後一個參數指定建置目錄", stepName, buildDirectory))
	case arguments[len(arguments)-1] != buildDirectory:
		problems = append(problems, fmt.Sprintf("步驟 %q 的 docker build 必須以 %s 當最後一個參數指定建置目錄，實際的最後一個參數是 %q", stepName, buildDirectory, redactDigits(arguments[len(arguments)-1])))
	}

	for _, argument := range arguments {
		if isImageExportOption(argument) {
			problems = append(problems, fmt.Sprintf("步驟 %q 的 docker build 帶了 %q：它會把建好的映像推送或匯出到別處，這個 job 只能把映像留在 runner 上", stepName, redactDigits(argument)))
		}
	}
	return problems
}

// dockerBuildOnlyProblems 檢查「只建置映像、不推送」的 job 的步驟，回傳所有不符之處 (全部符合時是空清單)：
// 不能使用 registryActionPrefixes 的 action；每個 docker 指令的子指令都必須是 build
// (所以 docker push、login、save、run、buildx 都不行)；整個 job 剛好一個 docker build，
// 而且它的參數符合 dockerBuildArgumentProblems 的規定 (dockerfile 是 -f 指定的 Dockerfile，buildDirectory 是建置目錄)。
func dockerBuildOnlyProblems(steps []stepView, dockerfile, buildDirectory string) []string {
	var problems []string
	builds := 0
	for _, step := range steps {
		for _, prefix := range registryActionPrefixes {
			if strings.HasPrefix(step.Uses, prefix) {
				problems = append(problems, fmt.Sprintf("步驟 %q 使用了 %s：這個 job 不登入映像倉庫、不取得 AWS 權限，也不推送映像", step.Name, step.Uses))
			}
		}
		for _, invocation := range dockerInvocations(step.Run) {
			if !isDockerBuild(invocation) {
				problems = append(problems, fmt.Sprintf("步驟 %q 執行了 %s：這個 job 只能建置映像，不能推送、登入、存成檔案或執行容器，docker 指令只能是 docker build (例如推送映像需要 ECR 權限，CI 的 image job 只能建置)", step.Name, redactCommand(invocation)))
				continue
			}
			builds++
			problems = append(problems, dockerBuildArgumentProblems(step.Name, invocation[2:], dockerfile, buildDirectory)...)
		}
	}
	switch {
	case builds == 0:
		problems = append(problems, "沒有任何 docker build 指令：這個 job 必須建置映像，否則等於沒有檢查 Dockerfile 與依賴")
	case builds > 1:
		problems = append(problems, fmt.Sprintf("這個 job 必須剛好有一個 docker build 指令，實際有 %d 個", builds))
	}
	return problems
}

// requireImageBuildOnly 確認 workflow 裡 jobName 這個 job 只建置映像、不推送：
// permissions 剛好是 contents: read (所以沒有 id-token，拿不到 AWS 權限)；沒有 environment；
// job 內任何文字都不引用 secrets. 或 vars.；checkout 不保存憑證 (見 checkoutProblems)；
// 步驟符合 dockerBuildOnlyProblems 的規定 (dockerfile 是 -f 指定的 Dockerfile，buildDirectory 是建置目錄)。
func requireImageBuildOnly(t *testing.T, workflow *contract.Workflow, jobName, dockerfile, buildDirectory string) {
	t.Helper()
	job := mustJob(t, workflow, jobName)

	grants, present := permissionsOf(t, job, "job "+jobName)
	if !present || !maps.Equal(grants, contentsReadOnly) {
		t.Errorf("job %s 的 permissions 必須剛好是 contents: read (沒有 id-token，拿不到 AWS 權限，也不能寫入)，實際是 %v (有宣告：%v)", jobName, grants, present)
	}
	if _, has := contract.Lookup(job, "environment"); has {
		t.Errorf("job %s 不能宣告 environment：它只建置映像，不部署任何東西", jobName)
	}
	for _, text := range allTexts(job) {
		if strings.Contains(text, "secrets.") || strings.Contains(text, "vars.") {
			t.Errorf("job %s 不能讀取 secret 或 variable (%q)：它只建置映像，不需要任何機密或設定值", jobName, redactDigits(text))
		}
	}

	steps := jobSteps(t, job, jobName)
	for _, problem := range checkoutProblems(steps) {
		t.Errorf("job %s：%s", jobName, problem)
	}
	for _, problem := range dockerBuildOnlyProblems(steps, dockerfile, buildDirectory) {
		t.Errorf("job %s：%s", jobName, problem)
	}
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
// <stack 名稱>|<模板>|<參數檔>|<映像參數名稱，沒有就留空>，括號依序是這四個欄位。
// stack 必須以 prod- 開頭，模板在 infra/ 底下，參數檔是 infra/params/ 底下 prod- 開頭的 .json。
const stackLinePattern = `^(prod-[a-z0-9-]+)[|](infra/[A-Za-z0-9._-]+\.yaml)[|](infra/params/prod-[A-Za-z0-9._-]+\.json)[|]([A-Za-z][A-Za-z0-9]*)?$`

// stackLine 是編譯過的 stackLinePattern。
var stackLine = regexp.MustCompile(stackLinePattern)

// parseStackLines 把 stacks 輸入的內容 (一行一個 stack，空白行略過) 解析成 stack 清單，順序和輸入相同，
// 同時回傳所有不符規定的地方 (空清單代表全部符合)：格式不符的行、重複的 stack、
// 沒有任何 stack，以及沒有任何 stack 接收映像參數 (建好的映像不會被部署)。
// 規則和 reusable workflow 驗證輸入的步驟相同。
func parseStackLines(text string) (stacks []productionStack, problems []string) {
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
		stack := productionStack{Name: match[1], Template: match[2], ParameterFile: match[3], ImageParameter: match[4]}
		if seen[stack.Name] {
			problems = append(problems, fmt.Sprintf("stack %s 重複出現", stack.Name))
		}
		seen[stack.Name] = true
		if stack.GetsImage() {
			imageStacks++
		}
		stacks = append(stacks, stack)
	}
	if len(stacks) == 0 {
		problems = append(problems, "至少要有一個 stack")
	} else if imageStacks == 0 {
		problems = append(problems, "至少要有一個 stack 接收映像參數，否則建好的映像不會被部署")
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
// stack 必須以 prod- 開頭、模板在 infra/ 底下、參數檔是 infra/params/prod-*.json、映像參數名稱可以留空 (行尾仍要有 |)；
// 空白行略過，行首有空白、少一個欄位、重複的 stack、沒有任何 stack、沒有任何 stack 接收映像都不符合規定。
func TestParseStackLines(t *testing.T) {
	const photo = "prod-photo-resources|infra/photo-resources.yaml|infra/params/prod-photo-resources.json|PythonImageUri"
	const gateway = "prod-api-gateway|infra/api-gateway.yaml|infra/params/prod-api-gateway.json|"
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

	stacks, _ := parseStackLines(photo + "\n" + gateway + "\n")
	want := []productionStack{
		{"prod-photo-resources", "infra/photo-resources.yaml", "infra/params/prod-photo-resources.json", "PythonImageUri"},
		{"prod-api-gateway", "infra/api-gateway.yaml", "infra/params/prod-api-gateway.json", ""},
	}
	if !slices.Equal(stacks, want) {
		t.Errorf("解析出的 stack 不符：實際 %v，預期 %v", stacks, want)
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

// autofixFallbackCase 是 TestAutofixFallbackProblems 的一組步驟與預期結果。
type autofixFallbackCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// steps 是檢查 job 的步驟。
	steps []stepView
	// failureClause 是檢查有問題的條件。
	failureClause string
	// wantProblem 是預期的問題裡必須含有的文字；空字串表示預期通過。
	wantProblem string
}

// TestAutofixFallbackProblems 確認檢查 job 最後一個「不會自動修正時失敗」的步驟的規則：
// if 剛好兩段，一段是檢查有問題的條件 (Backend CI 是 Ruff 的兩個步驟，Backend Go CI 是 gofmt)，另一段是 cannotAutofixClause
// (順序、外層的 ${{ }}、多餘的空白與換行不影響)，run 最後單獨一行 exit 1，而且沒有 continue-on-error 才通過；
// 條件只排除 push (舊寫法，fork 的 PR 不會失敗)、缺少或換成別的檢查條件、多一段條件、它不是最後一個步驟、
// 沒有 exit 1 (含 exit 0、exit 1 後面還有指令、有條件的 exit 1)、設了 continue-on-error、完全沒有步驟都不通過。
func TestAutofixFallbackProblems(t *testing.T) {
	const pythonFailure = "(steps.lint_check.outcome == 'failure' || steps.format_check.outcome == 'failure')"
	const goFailure = "steps.gofmt_check.outcome == 'failure'"
	const failRun = "echo \"::error::這次不會自動修正，請修正後重新提交\"\nexit 1"
	pythonFallback := stepView{Name: "Fail if Ruff issues cannot be auto-fixed", If: pythonFailure + " && " + cannotAutofixClause, Run: failRun}
	goFallback := stepView{Name: "Fail if unformatted and cannot be auto-fixed", If: goFailure + " &&\n  " + cannotAutofixClause, Run: failRun}
	check := stepView{Name: "Check gofmt", ID: "gofmt_check", Run: "gofmt -l .", ContinueOnError: "true"}

	// withIf 與 withRun 回傳只改 if 或 run 的失敗步驟複本，讓每個案例只寫出和正確寫法不同的地方
	withIf := func(step stepView, condition string) stepView {
		step.If = condition
		return step
	}
	withRun := func(step stepView, run string) stepView {
		step.Run = run
		return step
	}

	cases := []autofixFallbackCase{
		{"Python：Ruff 檢查失敗的條件", []stepView{check, pythonFallback}, pythonFailure, ""},
		{"Go：gofmt 檢查失敗的條件 (換行與多餘的空白)", []stepView{check, goFallback}, goFailure, ""},
		{"兩段條件順序相反", []stepView{check, withIf(goFallback, cannotAutofixClause+" && "+goFailure)}, goFailure, ""},
		{"外層包著 ${{ }}", []stepView{check, withIf(goFallback, "${{ "+goFailure+" && "+cannotAutofixClause+" }}")}, goFailure, ""},
		{"run 最後有空白行與註解行", []stepView{check, withRun(goFallback, failRun+"\n\n# 以上就是整個步驟\n")}, goFailure, ""},
		{"條件只排除 push (舊寫法)", []stepView{check, withIf(goFallback, goFailure+" && github.event_name != 'pull_request'")}, goFailure, "來自 fork 的 PR 都不會自動修正"},
		{"條件只剩下檢查有問題", []stepView{check, withIf(goFallback, goFailure)}, goFailure, "來自 fork 的 PR 都不會自動修正"},
		{"缺少檢查有問題的條件", []stepView{check, withIf(goFallback, cannotAutofixClause)}, goFailure, "檢查有問題才需要失敗"},
		{"檢查有問題的條件換成別的檢查", []stepView{check, pythonFallback}, goFailure, "檢查有問題才需要失敗"},
		{"沒有 if", []stepView{check, withIf(goFallback, "")}, goFailure, "檢查有問題才需要失敗"},
		{"條件多了一段", []stepView{check, withIf(goFallback, goFailure+" && "+cannotAutofixClause+" && github.run_attempt == '1'")}, goFailure, "剛好是兩段"},
		{"失敗步驟後面還有別的步驟", []stepView{check, goFallback, {Name: "Upload report", Run: "echo done"}}, goFailure, "最後一個步驟 (Upload report)"},
		{"沒有 exit 1", []stepView{check, withRun(goFallback, "echo \"::error::這次不會自動修正\"")}, goFailure, "單獨一行 exit 1"},
		{"exit 0", []stepView{check, withRun(goFallback, "echo \"::error::這次不會自動修正\"\nexit 0")}, goFailure, "單獨一行 exit 1"},
		{"exit 1 後面還有指令", []stepView{check, withRun(goFallback, "exit 1\necho done")}, goFailure, "單獨一行 exit 1"},
		{"exit 1 之後接 || true", []stepView{check, withRun(goFallback, "exit 1 || true")}, goFailure, "單獨一行 exit 1"},
		{"有條件的 exit 1", []stepView{check, withRun(goFallback, "test -f missing || exit 1")}, goFailure, "單獨一行 exit 1"},
		{"exit 1 寫在 if 區塊裡", []stepView{check, withRun(goFallback, "if test -f missing; then\n  exit 1\nfi")}, goFailure, "單獨一行 exit 1"},
		{"不是指令步驟", []stepView{check, {Name: "Fail", If: goFallback.If, Uses: "actions/some-action@v1"}}, goFailure, "單獨一行 exit 1"},
		{"設了 continue-on-error", []stepView{check, {Name: goFallback.Name, If: goFallback.If, Run: failRun, ContinueOnError: "true"}}, goFailure, "不能設 continue-on-error"},
		{"沒有任何步驟", nil, goFailure, "沒有任何步驟"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, autofixFallbackProblems(c.steps, c.failureClause), c.wantProblem)
	}
}

// needsOutputCase 是 TestNeedsOutputConditionProblems 的一組 if 條件、檢查 job 的輸出與預期結果。
type needsOutputCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// expression 是修正 job 的 if 條件原文。
	expression string
	// checkJob 是預期 if 要接上的檢查 job 名稱。
	checkJob string
	// outputName 是預期 if 要用的輸出名稱。
	outputName string
	// declaredOutputs 是檢查 job 實際宣告的輸出名稱。
	declaredOutputs []string
	// wantProblem 是預期的問題裡必須含有的文字；空字串表示預期通過。
	wantProblem string
}

// TestNeedsOutputConditionProblems 確認修正 job 的 if 接得上檢查 job 的輸出：
// 以 && 切開 (外層的 ${{ }}、多餘的空白與換行不影響) 之後，必須有一段剛好是 needs.<檢查 job>.outputs.<名稱> == 'true'，
// 而且名稱必須是檢查 job 實際宣告的輸出；輸出名稱打錯 (if 與宣告對不上)、檢查 job 把輸出改名、job 名稱打錯、引用別的 job、
// 寫成 == true、!= 'false'、== 'false'、名稱只是前綴相同、整段被括號與 || 包起來、沒有輸出這一段、沒有 if 都不通過。
func TestNeedsOutputConditionProblems(t *testing.T) {
	const (
		pythonCondition = "github.event_name == 'pull_request' &&\n  github.event.pull_request.head.repo.full_name == github.repository &&\n  needs.lint.outputs.issues_found == 'true'"
		goCondition     = "github.event_name == 'pull_request' &&\n  github.event.pull_request.head.repo.full_name == github.repository &&\n  needs.format.outputs.format_failed == 'true'"
		wantMissing     = "缺少剛好一段"
		wantUndeclared  = "沒有宣告輸出"
		wantNoIf        = "沒有 if 條件"
	)
	declared := []string{"issues_found"}
	cases := []needsOutputCase{
		{"Python 版：PR、本 repo、檢查 job 的輸出三段", pythonCondition, "lint", "issues_found", declared, ""},
		{"Go 版：PR、本 repo、檢查 job 的輸出三段", goCondition, "format", "format_failed", []string{"format_failed"}, ""},
		{"檢查 job 宣告了多個輸出", pythonCondition, "lint", "issues_found", []string{"other", "issues_found"}, ""},
		{"外層包著 ${{ }}", "${{ " + pythonCondition + " }}", "lint", "issues_found", declared, ""},
		{"換行與多餘的空白", "github.event_name  ==  'pull_request'  &&\n\n   needs.lint.outputs.issues_found   ==   'true'", "lint", "issues_found", declared, ""},
		{"只有輸出這一段", "needs.lint.outputs.issues_found == 'true'", "lint", "issues_found", declared, ""},

		{"輸出名稱打錯：宣告是 issues_found，if 寫 ruff_failed", "github.event_name == 'pull_request' && needs.lint.outputs.ruff_failed == 'true'", "lint", "issues_found", declared, wantMissing},
		{"檢查 job 把輸出改名成 ruff_failed，if 沒跟著改", pythonCondition, "lint", "issues_found", []string{"ruff_failed"}, wantUndeclared},
		{"if 與預期的輸出名稱都是 ruff_failed，檢查 job 卻宣告 issues_found", "needs.lint.outputs.ruff_failed == 'true'", "lint", "ruff_failed", declared, wantUndeclared},
		{"檢查 job 沒有宣告任何輸出", pythonCondition, "lint", "issues_found", nil, wantUndeclared},
		{"job 名稱打錯", "github.event_name == 'pull_request' && needs.lintt.outputs.issues_found == 'true'", "lint", "issues_found", declared, wantMissing},
		{"引用別的 job 的同名輸出", "github.event_name == 'pull_request' && needs.format.outputs.issues_found == 'true'", "lint", "issues_found", declared, wantMissing},
		{"輸出名稱只是前綴相同", "needs.lint.outputs.issues_found_extra == 'true'", "lint", "issues_found", declared, wantMissing},
		{"== true 沒有引號", "github.event_name == 'pull_request' && needs.lint.outputs.issues_found == true", "lint", "issues_found", declared, wantMissing},
		{"!= 'false'", "github.event_name == 'pull_request' && needs.lint.outputs.issues_found != 'false'", "lint", "issues_found", declared, wantMissing},
		{"== 'false'", "github.event_name == 'pull_request' && needs.lint.outputs.issues_found == 'false'", "lint", "issues_found", declared, wantMissing},
		{"整段被括號與 || 包起來", "github.event_name == 'pull_request' && (needs.lint.outputs.issues_found == 'true' || true)", "lint", "issues_found", declared, wantMissing},
		{"輸出條件後面以 || 接上別的條件", "needs.lint.outputs.issues_found == 'true' || always()", "lint", "issues_found", declared, wantMissing},
		{"輸出條件只被括號包住也不算剛好一段", "github.event_name == 'pull_request' && (needs.lint.outputs.issues_found == 'true')", "lint", "issues_found", declared, wantMissing},
		{"沒有輸出這一段", "github.event_name == 'pull_request' && github.event.pull_request.head.repo.full_name == github.repository", "lint", "issues_found", declared, wantMissing},

		{"沒有 if", "", "lint", "issues_found", declared, wantNoIf},
		{"if 只有空白與換行", "  \n  ", "lint", "issues_found", declared, wantNoIf},
	}
	for _, c := range cases {
		expectProblem(t, c.name, needsOutputConditionProblems(c.expression, c.checkJob, c.outputName, c.declaredOutputs), c.wantProblem)
	}

	// 兩個毛病同時出現時，兩個都要回報：if 缺少輸出這一段，而且檢查 job 也沒有宣告這個輸出
	problems := needsOutputConditionProblems("needs.lint.outputs.ruff_failed == 'true'", "lint", "issues_found", nil)
	for _, want := range []string{wantMissing, wantUndeclared} {
		expectProblem(t, "兩個毛病同時出現時也要回報："+want, problems, want)
	}

	// 失敗訊息不能印出 6 位以上的連續數字
	digits := strings.Repeat("7", 12)
	for _, problem := range needsOutputConditionProblems("github.repository == '"+digits+"'", "lint", "issues_found", []string{"out_" + digits}) {
		if strings.Contains(problem, digits) {
			t.Errorf("失敗訊息不能印出 6 位以上的連續數字：%s", problem)
		}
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

// gofmtListCase 是 TestIsGofmtListCheck 的一段 shell 內容與預期結果。
type gofmtListCase struct {
	// run 是步驟的 shell 內容。
	run string
	// want 是預期 shellCommands 切出的指令裡，有沒有任何一個是 gofmt -l 的檢查。
	want bool
}

// TestIsGofmtListCheck 確認 gofmt -l 檢查的認法：程式名稱 (含路徑與 sudo 之類的前綴) 剛好是 gofmt，有 -l，沒有 -w 才算；
// 直接執行、命令替換 (加引號與不加引號的 unformatted=$(gofmt -l .)、test -z "$(gofmt -l .)"、[ -n "$(gofmt -l .)" ]) 與 Go 版 workflow 真正的寫法都認得；
// gofmt -w、gofmt -l -w、命令替換裡的 gofmt -w、沒有 -l (gofmt -d、gofmt .)、名稱不是 gofmt (goimports、gofmt-extra)、
// 引號內的整段文字與註解都不算。
func TestIsGofmtListCheck(t *testing.T) {
	cases := []gofmtListCase{
		{"gofmt -l .", true},
		{"gofmt -l -s .", true},
		{"gofmt -s -l .", true},
		{"/usr/local/go/bin/gofmt -l .", true},
		{"sudo gofmt -l .", true},
		{"unformatted=\"$(gofmt -l .)\"", true},
		{"unformatted=$(gofmt -l .)", true},
		{"unformatted=\"$(/usr/local/go/bin/gofmt -l .)\"", true},
		{"test -z \"$(gofmt -l .)\"", true},
		{"if [ -n \"$(gofmt -l .)\" ]; then exit 1; fi", true},
		{"cd apps/backend-go && gofmt -l .", true},
		{"unformatted=\"$(gofmt -l .)\"\nif [ -n \"$unformatted\" ]; then\n  echo \"$unformatted\"\n  echo \"::error::自動修正後仍有 Go 檔案的格式不符合 gofmt\"\n  exit 1\nfi", true},

		{"gofmt -w .", false},
		{"gofmt -l -w .", false},
		{"gofmt -w -l .", false},
		{"unformatted=\"$(gofmt -w .)\"", false},
		{"unformatted=\"$(gofmt -l -w .)\"", false},
		{"gofmt -d .", false},
		{"gofmt .", false},
		{"gofmt", false},
		{"goimports -l .", false},
		{"gofmt-extra -l .", false},
		{"echo \"gofmt -l .\"", false},
		{"echo \"請執行 $(gofmt -l .) 並修正\"", false},
		{"echo \"$UNFORMATTED\"", false},
		{"# gofmt -l .", false},
		{"", false},
	}
	for _, c := range cases {
		if got := slices.ContainsFunc(shellCommands(c.run), isGofmtListCheck); got != c.want {
			t.Errorf("run %q：預期 gofmt -l 檢查的判斷是 %v，實際是 %v (shellCommands 切出的指令：%s)", c.run, c.want, got, redactCommands(shellCommands(c.run)))
		}
	}

	// 引號內的命令替換只會切成一個 token，shellCommands 不會再拆開它；quotedSubstitutionCommand 負責把裡面的指令切出來
	if got := quotedSubstitutionCommand("unformatted=$(gofmt -l .)"); !slices.Equal(got, []string{"gofmt", "-l", "."}) {
		t.Errorf("unformatted=$(gofmt -l .) 的內層指令必須是 [gofmt -l .]，實際是 %q", got)
	}
	for _, token := range []string{"gofmt -l .", "$(gofmt -l .) 個檔案", "$(gofmt -l .", ""} {
		if got := quotedSubstitutionCommand(token); got != nil {
			t.Errorf("token %q 不是以 ) 結尾的命令替換，內層指令必須是 nil，實際是 %q", token, got)
		}
	}
}

// exitCodeCase 是 TestIsExitNonZero 的一段 shell 內容與預期結果。
type exitCodeCase struct {
	// run 是步驟的 shell 內容。
	run string
	// want 是預期 shellCommands 切出的指令裡，有沒有任何一個是 exit 加上固定的非 0 整數。
	want bool
}

// TestIsExitNonZero 確認 exit 非 0 的認法：exit 後面剛好接 1 到 255 的十進位整數才算 (exit 1、exit 2、exit 255)，
// 不論是單獨一行、if 區塊裡、接在 && 或 || 後面都認得；
// exit 0、單獨的 exit、exit "$status"、exit $?、exit -1、超出範圍的 exit 256、exit 後面還接別的 token、
// 引號內的整段文字、註解行與行尾的註解，以及其他指令 (例如 return 1、false) 都不算。
func TestIsExitNonZero(t *testing.T) {
	cases := []exitCodeCase{
		{"exit 1", true},
		{"exit 2", true},
		{"exit 255", true},
		{"if [ -n \"$unformatted\" ]; then\n  echo \"$unformatted\"\n  exit 1\nfi", true},
		{"if [ \"$status\" -ne 0 ]; then exit 1; fi", true},
		{"[ \"$status\" -eq 0 ] || exit 1", true},
		{"[ \"$status\" -ne 0 ] && exit 1", true},
		{"echo done; exit 1", true},

		{"exit 0", false},
		{"exit", false},
		{"exit \"$status\"", false},
		{"exit $status", false},
		{"exit $?", false},
		{"exit -1", false},
		{"exit 256", false},
		{"exit one", false},
		{"exit 1 2", false},
		{"echo \"exit 1\"", false},
		{"echo 'exit 1'", false},
		{"# exit 1", false},
		{"true # exit 1", false},
		{"return 1", false},
		{"false", false},
		{"", false},
	}
	for _, c := range cases {
		if got := slices.ContainsFunc(shellCommands(c.run), isExitNonZero); got != c.want {
			t.Errorf("run %q：預期 exit 非 0 的判斷是 %v，實際是 %v (shellCommands 切出的指令：%s)", c.run, c.want, got, redactCommands(shellCommands(c.run)))
		}
	}
}

// verificationExitCase 是 TestVerificationExitProblems 的一組步驟、這個 job 要求的檢查與預期結果。
type verificationExitCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// steps 是自動修正 job 的步驟。
	steps []stepView
	// verifications 是這個 job 推送之前必須出現的檢查 (ruffPushVerifications 或 gofmtPushVerifications)。
	verifications []pushVerification
	// wantProblem 是預期的問題裡必須含有的文字；空字串表示預期通過。
	wantProblem string
}

// TestVerificationExitProblems 確認「確認步驟必須 exit 非 0」的規則：
// 確認步驟 (Ruff 版是執行 ruff check 或 ruff format --check 的步驟，Go 版是執行 gofmt -l 的步驟) 至少要有一個指令是 exit 加上固定的非 0 整數才通過
// (exit 1、exit 2、接在 || 或 && 後面的 exit 1 都可以；Ruff 版與 Go 版的真實寫法都通過)；
// 沒有 exit、exit 0、單獨的 exit、exit "$status"、只寫在引號內或註解裡的 exit 1 都不通過；
// 其他步驟 (例如修正步驟) 沒有 exit 不影響，其他步驟的 exit 1 也不能代替確認步驟自己的 exit；
// 有兩個確認步驟時每個都要有，沒有任何確認步驟也不通過。
func TestVerificationExitProblems(t *testing.T) {
	const wantNoExit = "沒有任何指令是 exit 加上固定的非 0 整數"
	const wantNoCheckStep = "沒有任何步驟執行推送之前的檢查"

	// 以下的步驟寫法和 backend-ci.yml 的 lint-autofix 與 backend-go-ci.yml 的 format-autofix 相同
	fix := stepView{Name: "Auto-fix with Ruff", Run: "uv run --no-sync ruff check . --fix --exit-zero\nuv run --no-sync ruff format ."}
	verify := stepView{Name: "Verify no remaining Ruff issues", Run: "status=0\nuv run --no-sync ruff check . || status=1\nuv run --no-sync ruff format --check . || status=1\nif [ \"$status\" -ne 0 ]; then\n  echo \"::error::自動修正後仍有 Ruff 修不掉的問題，這次不推回任何修正\"\n  exit 1\nfi"}
	goFix := stepView{Name: "Auto-fix gofmt", Run: "gofmt -w ."}
	goVerify := stepView{Name: "Verify no remaining gofmt issues", Run: "unformatted=\"$(gofmt -l .)\"\nif [ -n \"$unformatted\" ]; then\n  echo \"$unformatted\"\n  echo \"::error::自動修正後仍有 Go 檔案的格式不符合 gofmt，這次不推回任何修正\"\n  exit 1\nfi"}
	push := stepView{Name: "Commit and push fixes", Run: "git push"}

	// withRun 回傳只改 run 的步驟複本，讓每個案例只寫出和正確寫法不同的地方
	withRun := func(step stepView, run string) stepView {
		step.Run = run
		return step
	}
	// ruffNoExit 與 goNoExit 是把真實寫法的 exit 1 拿掉的確認步驟
	ruffNoExit := withRun(verify, "status=0\nuv run --no-sync ruff check . || status=1\nuv run --no-sync ruff format --check . || status=1\nif [ \"$status\" -ne 0 ]; then\n  echo \"::error::自動修正後仍有 Ruff 修不掉的問題\"\nfi")
	goNoExit := withRun(goVerify, "unformatted=\"$(gofmt -l .)\"\nif [ -n \"$unformatted\" ]; then\n  echo \"$unformatted\"\n  echo \"::error::自動修正後仍有 Go 檔案的格式不符合 gofmt\"\nfi")

	cases := []verificationExitCase{
		{"Ruff：真實寫法 (|| status=1 加 exit 1)", []stepView{fix, verify, push}, ruffPushVerifications, ""},
		{"Go：真實寫法 (gofmt -l 加 exit 1)", []stepView{goFix, goVerify, push}, gofmtPushVerifications, ""},
		{"Ruff：exit 2", []stepView{fix, withRun(verify, "uv run --no-sync ruff check . || exit 2\nuv run --no-sync ruff format --check . || exit 2"), push}, ruffPushVerifications, ""},
		{"Go：[ -z \"$(gofmt -l .)\" ] || exit 1", []stepView{goFix, withRun(goVerify, "[ -z \"$(gofmt -l .)\" ] || exit 1"), push}, gofmtPushVerifications, ""},
		{"Go：unformatted=$(gofmt -l .) 不加引號", []stepView{goFix, withRun(goVerify, "unformatted=$(gofmt -l .)\n[ -n \"$unformatted\" ] && exit 1"), push}, gofmtPushVerifications, ""},
		{"修正步驟沒有 exit 不影響", []stepView{withRun(fix, "uv run --no-sync ruff check . --fix --exit-zero"), verify, push}, ruffPushVerifications, ""},
		{"兩個確認步驟都有 exit", []stepView{
			withRun(verify, "uv run --no-sync ruff check . || exit 1"),
			withRun(verify, "uv run --no-sync ruff format --check . || exit 1"),
			push,
		}, ruffPushVerifications, ""},

		{"Ruff：拿掉 exit 1", []stepView{fix, ruffNoExit, push}, ruffPushVerifications, wantNoExit},
		{"Go：拿掉 exit 1", []stepView{goFix, goNoExit, push}, gofmtPushVerifications, wantNoExit},
		{"Ruff：有 exit 1，後面又多一個 exit 0 仍通過", []stepView{fix, withRun(verify, verify.Run+"\nexit 0"), push}, ruffPushVerifications, ""},
		{"Ruff：只有 exit 0", []stepView{fix, withRun(ruffNoExit, ruffNoExit.Run+"\nexit 0"), push}, ruffPushVerifications, wantNoExit},
		{"Go：只有 exit 0", []stepView{goFix, withRun(goNoExit, goNoExit.Run+"\nexit 0"), push}, gofmtPushVerifications, wantNoExit},
		{"Go：單獨的 exit", []stepView{goFix, withRun(goNoExit, goNoExit.Run+"\nexit"), push}, gofmtPushVerifications, wantNoExit},
		{"Ruff：exit \"$status\"", []stepView{fix, withRun(ruffNoExit, ruffNoExit.Run+"\nexit \"$status\""), push}, ruffPushVerifications, wantNoExit},
		{"Go：exit $?", []stepView{goFix, withRun(goNoExit, goNoExit.Run+"\nexit $?"), push}, gofmtPushVerifications, wantNoExit},
		{"Ruff：exit 1 只寫在引號內", []stepView{fix, withRun(ruffNoExit, ruffNoExit.Run+"\necho \"exit 1\""), push}, ruffPushVerifications, wantNoExit},
		{"Go：exit 1 只寫在引號內", []stepView{goFix, withRun(goNoExit, goNoExit.Run+"\necho 'exit 1'"), push}, gofmtPushVerifications, wantNoExit},
		{"Ruff：exit 1 只寫在註解裡", []stepView{fix, withRun(ruffNoExit, ruffNoExit.Run+"\n# exit 1"), push}, ruffPushVerifications, wantNoExit},
		{"Go：exit 1 只寫在行尾註解裡", []stepView{goFix, withRun(goNoExit, goNoExit.Run+"\ntrue # exit 1"), push}, gofmtPushVerifications, wantNoExit},
		{"其他步驟的 exit 1 不能代替確認步驟自己的 exit", []stepView{withRun(fix, "exit 1"), ruffNoExit, push}, ruffPushVerifications, wantNoExit},
		{"兩個確認步驟只有第一個有 exit", []stepView{
			withRun(verify, "uv run --no-sync ruff check . || exit 1"),
			withRun(verify, "uv run --no-sync ruff format --check ."),
			push,
		}, ruffPushVerifications, "第 2 個步驟 (Verify no remaining Ruff issues)"},

		{"Go：沒有任何確認步驟", []stepView{goFix, push}, gofmtPushVerifications, wantNoCheckStep},
		{"Ruff 版要求的檢查，Go 版的確認步驟不算", []stepView{goFix, goVerify, push}, ruffPushVerifications, wantNoCheckStep},
		{"沒有任何步驟", nil, gofmtPushVerifications, wantNoCheckStep},
	}
	for _, c := range cases {
		expectProblem(t, c.name, verificationExitProblems(c.steps, c.verifications), c.wantProblem)
	}

	// 沒有 exit 非 0 時，訊息要指出是哪個步驟、哪一種檢查，並說明為什麼這樣不行
	problems := verificationExitProblems([]stepView{goFix, goNoExit, push}, gofmtPushVerifications)
	if len(problems) != 1 || !strings.Contains(problems[0], "第 2 個步驟 (Verify no remaining gofmt issues)") || !strings.Contains(problems[0], "gofmt -l") || !strings.Contains(problems[0], "後面的推送照樣執行") {
		t.Errorf("Go：確認步驟沒有 exit 非 0 時，必須剛好一個問題，指出確認步驟 (第 2 個步驟) 與檢查 (gofmt -l)，並說明後面的推送照樣執行，實際的問題是 %q", problems)
	}

	// 真實寫法一個問題也不能有
	if problems := verificationExitProblems([]stepView{fix, verify, push}, ruffPushVerifications); len(problems) != 0 {
		t.Errorf("Ruff：真實寫法不能有任何問題，實際是 %q", problems)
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

// TestPushAfterVerificationProblems 確認「先檢查、通過才推送」的規則，檢查的指令由呼叫端依 job 指定 (Ruff 版與 gofmt 版各有一組案例)：
// Ruff 版要有 ruff check (不帶 --fix 與 --exit-zero) 與 ruff format --check 兩種檢查，Go 版要有 gofmt -l (不帶 -w)，
// 推送排在它們最後出現的位置之後，檢查步驟沒有 continue-on-error (明確寫 false 可以) 與 if，
// 推送步驟沒有 if 與 continue-on-error 才通過 (多種檢查放在同一個步驟或分開的步驟都可以)；
// 推送在檢查之前或中間、和檢查放在同一個步驟、其中一個推送步驟在檢查之前、缺少任何一種檢查 (修正指令、沒帶 --check 的 ruff format 與 gofmt -w 都不算檢查，
// 別的 job 的檢查也不能代替)、檢查步驟設 continue-on-error: true 或運算式、檢查步驟有 if、
// 推送步驟有 if (always()、failure()、success() 與一般條件都不行)、推送步驟設 continue-on-error: true 或運算式 (推送失敗會被當成成功)、
// 沒有推送 (引號內與註解裡的 git push 不算)、沒有任何步驟都不通過。
func TestPushAfterVerificationProblems(t *testing.T) {
	fix := stepView{Name: "Auto-fix with Ruff", Run: "uv run --no-sync ruff check . --fix --exit-zero\nuv run --no-sync ruff format ."}
	verify := stepView{Name: "Verify no remaining Ruff issues", Run: "status=0\nuv run --no-sync ruff check . || status=1\nuv run --no-sync ruff format --check . || status=1\nif [ \"$status\" -ne 0 ]; then\n  echo \"::error::自動修正後仍有 Ruff 修不掉的問題，這次不推回任何修正\"\n  exit 1\nfi"}
	lintCheck := stepView{Name: "Ruff lint check", Run: "uv run --no-sync ruff check ."}
	formatCheck := stepView{Name: "Ruff format check", Run: "uv run --no-sync ruff format --check ."}
	push := stepView{Name: "Commit and push fixes", Run: "git config user.name \"github-actions[bot]\"\ngit add -A -- .\ngit diff --cached --quiet || git commit -m \"style: 自動修正程式碼風格 (Ruff)\"\ngit push"}
	report := stepView{Name: "Print summary", Run: "echo done"}

	// 以下是 Go 版 (format-autofix) 的步驟，寫法和 backend-go-ci.yml 的 format-autofix 相同
	goFix := stepView{Name: "Auto-fix gofmt", Run: "gofmt -w ."}
	goVerify := stepView{Name: "Verify no remaining gofmt issues", Run: "unformatted=\"$(gofmt -l .)\"\nif [ -n \"$unformatted\" ]; then\n  echo \"$unformatted\"\n  echo \"::error::自動修正後仍有 Go 檔案的格式不符合 gofmt，這次不推回任何修正\"\n  exit 1\nfi"}
	goPush := stepView{Name: "Commit and push fixes", Run: "git config user.name \"github-actions[bot]\"\ngit add -A -- .\ngit diff --cached --quiet || git commit -m \"style: 自動修正程式碼風格 (gofmt)\"\ngit push"}

	// withContinueOnError、withIf 與 withRun 回傳只改 continue-on-error、if 或 run 的步驟複本，讓每個案例只寫出和正確寫法不同的地方
	withContinueOnError := func(step stepView, value string) stepView {
		step.ContinueOnError = value
		return step
	}
	withIf := func(step stepView, condition string) stepView {
		step.If = condition
		return step
	}
	withRun := func(step stepView, run string) stepView {
		step.Run = run
		return step
	}

	const (
		wantOrder         = "推送必須排在所有檢查之後"
		wantNoPush        = "沒有任何步驟執行 git push"
		wantNoLint        = "沒有任何步驟執行 ruff check"
		wantNoFormat      = "沒有任何步驟執行 ruff format --check"
		wantNoGofmt       = "沒有任何步驟執行 gofmt -l"
		wantCheckContinue = "是推送之前的檢查，不能設 continue-on-error"
		wantCheckIf       = "是推送之前的檢查，不能有 if"
		wantPushContinue  = "執行 git push，不能設 continue-on-error"
		wantPushIf        = "執行 git push，不能有 if"
		wantPushIfReason  = "if: always() 或 failure()"
	)

	// Ruff 版：要求 ruff check 與 ruff format --check 兩種檢查
	ruffCases := []stepProblemCase{
		{"修正、一個步驟做兩項檢查、推送", []stepView{fix, verify, push}, ""},
		{"兩項檢查分成兩個步驟，推送在最後", []stepView{fix, lintCheck, formatCheck, push}, ""},
		{"檢查與推送之間還有別的步驟", []stepView{fix, verify, report, push}, ""},
		{"檢查設 continue-on-error: false", []stepView{fix, withContinueOnError(verify, "false"), push}, ""},
		{"推送設 continue-on-error: false", []stepView{fix, verify, withContinueOnError(push, "false")}, ""},
		{"uv run 不帶 --no-sync 與帶路徑的 ruff", []stepView{
			withRun(lintCheck, "uv run ruff check ."),
			withRun(formatCheck, ".venv/bin/ruff format --check ."),
			push,
		}, ""},
		{"git push 帶遠端與分支", []stepView{fix, verify, withRun(push, "git push origin HEAD:refs/heads/fix")}, ""},

		{"推送在檢查之前", []stepView{fix, push, verify}, wantOrder},
		{"推送夾在兩項檢查中間", []stepView{lintCheck, push, formatCheck}, wantOrder},
		{"檢查、推送、再檢查", []stepView{verify, push, verify}, wantOrder},
		{"兩個推送步驟，其中一個在檢查之前", []stepView{push, verify, push}, wantOrder},
		{"推送與檢查在同一個步驟", []stepView{fix, withRun(verify, verify.Run+"\ngit push")}, wantOrder},
		{"推送是第一個步驟", []stepView{push, verify}, wantOrder},

		{"只有 ruff check，沒有 ruff format --check", []stepView{fix, lintCheck, push}, wantNoFormat},
		{"只有 ruff format --check，沒有 ruff check", []stepView{fix, formatCheck, push}, wantNoLint},
		{"修正指令不算檢查", []stepView{fix, push}, wantNoLint},
		{"修正指令不算 format 檢查", []stepView{fix, push}, wantNoFormat},
		{"ruff format 沒有 --check 不算檢查", []stepView{lintCheck, withRun(formatCheck, "uv run --no-sync ruff format ."), push}, wantNoFormat},
		{"ruff check 帶 --fix 不算檢查", []stepView{withRun(lintCheck, "uv run --no-sync ruff check . --fix"), formatCheck, push}, wantNoLint},
		{"ruff check 帶 --fix-only 不算檢查", []stepView{withRun(lintCheck, "uv run --no-sync ruff check . --fix-only"), formatCheck, push}, wantNoLint},
		{"ruff check 帶 --exit-zero 不算檢查", []stepView{withRun(lintCheck, "uv run --no-sync ruff check . --exit-zero"), formatCheck, push}, wantNoLint},
		{"檢查寫在引號內不算", []stepView{lintCheck, withRun(formatCheck, "echo \"uv run ruff format --check .\""), push}, wantNoFormat},
		{"Go 版的 gofmt -l 不能代替 ruff check", []stepView{goFix, goVerify, goPush}, wantNoLint},
		{"Go 版的 gofmt -l 不能代替 ruff format --check", []stepView{goFix, goVerify, goPush}, wantNoFormat},

		{"檢查設 continue-on-error: true", []stepView{fix, withContinueOnError(verify, "true"), push}, wantCheckContinue},
		{"檢查的 continue-on-error 是運算式", []stepView{fix, withContinueOnError(verify, "${{ github.event_name == 'push' }}"), push}, wantCheckContinue},
		{"分開的兩個檢查步驟，format 檢查設 continue-on-error: true", []stepView{fix, lintCheck, withContinueOnError(formatCheck, "true"), push}, wantCheckContinue},
		{"分開的兩個檢查步驟，lint 檢查設 continue-on-error: true", []stepView{fix, withContinueOnError(lintCheck, "true"), formatCheck, push}, wantCheckContinue},
		{"檢查步驟有 if", []stepView{fix, withIf(verify, "github.event_name == 'pull_request'"), push}, wantCheckIf},
		{"檢查步驟的 if 是 false", []stepView{fix, withIf(verify, "${{ false }}"), push}, wantCheckIf},

		{"推送有 if: always()", []stepView{fix, verify, withIf(push, "always()")}, wantPushIf},
		{"推送有 if: failure()", []stepView{fix, verify, withIf(push, "failure()")}, wantPushIf},
		{"推送有 if: success()", []stepView{fix, verify, withIf(push, "success()")}, wantPushIf},
		{"推送有一般條件的 if", []stepView{fix, verify, withIf(push, "github.event_name == 'pull_request'")}, wantPushIf},
		{"推送的 if 寫在 ${{ }} 裡", []stepView{fix, verify, withIf(push, "${{ always() }}")}, wantPushIfReason},

		{"推送設 continue-on-error: true", []stepView{fix, verify, withContinueOnError(push, "true")}, wantPushContinue},
		{"推送的 continue-on-error 是運算式", []stepView{fix, verify, withContinueOnError(push, "${{ github.event_name == 'pull_request' }}")}, wantPushContinue},

		{"沒有推送步驟", []stepView{fix, verify}, wantNoPush},
		{"只有 echo 與註解提到 git push", []stepView{fix, verify, withRun(report, "echo \"git push\"\n# git push")}, wantNoPush},
		{"git commit 不算推送", []stepView{fix, verify, withRun(push, "git commit -m style")}, wantNoPush},
		{"沒有任何步驟", nil, wantNoPush},
	}
	for _, c := range ruffCases {
		expectProblem(t, c.name, pushAfterVerificationProblems(c.steps, ruffPushVerifications), c.wantProblem)
	}

	// Go 版：只要求 gofmt -l 一種檢查 (見 gofmtPushVerifications)；其餘規則 (順序、continue-on-error、if) 與 Ruff 版相同
	gofmtCases := []stepProblemCase{
		{"Go：修正、確認、推送", []stepView{goFix, goVerify, goPush}, ""},
		{"Go：確認與推送之間還有別的步驟", []stepView{goFix, goVerify, report, goPush}, ""},
		{"Go：確認寫成不加引號的 unformatted=$(gofmt -l .)", []stepView{goFix, withRun(goVerify, "unformatted=$(gofmt -l .)\n[ -z \"$unformatted\" ] || exit 1"), goPush}, ""},
		{"Go：確認寫成 test -z \"$(gofmt -l .)\"", []stepView{goFix, withRun(goVerify, "test -z \"$(gofmt -l .)\""), goPush}, ""},
		{"Go：直接執行 gofmt -l .", []stepView{goFix, withRun(goVerify, "gofmt -l ."), goPush}, ""},
		{"Go：帶路徑的 gofmt 與 -s", []stepView{goFix, withRun(goVerify, "/usr/local/go/bin/gofmt -l -s ."), goPush}, ""},
		{"Go：確認設 continue-on-error: false", []stepView{goFix, withContinueOnError(goVerify, "false"), goPush}, ""},
		{"Go：推送設 continue-on-error: false", []stepView{goFix, goVerify, withContinueOnError(goPush, "false")}, ""},

		{"Go：推送在 gofmt -l 之前", []stepView{goFix, goPush, goVerify}, wantOrder},
		{"Go：推送是第一個步驟", []stepView{goPush, goVerify}, wantOrder},
		{"Go：推送與 gofmt -l 在同一個步驟", []stepView{goFix, withRun(goVerify, goVerify.Run+"\ngit push")}, wantOrder},
		{"Go：兩個推送步驟，其中一個在 gofmt -l 之前", []stepView{goPush, goVerify, goPush}, wantOrder},

		{"Go：gofmt -w 不算檢查", []stepView{goFix, goPush}, wantNoGofmt},
		{"Go：gofmt -l -w 會改寫檔案，不算檢查", []stepView{goFix, withRun(goVerify, "gofmt -l -w ."), goPush}, wantNoGofmt},
		{"Go：命令替換裡的 gofmt -w 不算檢查", []stepView{goFix, withRun(goVerify, "unformatted=\"$(gofmt -w .)\""), goPush}, wantNoGofmt},
		{"Go：沒有 gofmt -l 的步驟", []stepView{goFix, report, goPush}, wantNoGofmt},
		{"Go：gofmt -l 寫在引號內不算", []stepView{goFix, withRun(goVerify, "echo \"gofmt -l .\""), goPush}, wantNoGofmt},
		{"Go：只寫在註解裡的 gofmt -l 不算", []stepView{goFix, withRun(goVerify, "# gofmt -l ."), goPush}, wantNoGofmt},
		{"Go：Ruff 版的檢查不能代替 gofmt -l", []stepView{fix, verify, push}, wantNoGofmt},

		{"Go：gofmt -l 步驟設 continue-on-error: true", []stepView{goFix, withContinueOnError(goVerify, "true"), goPush}, wantCheckContinue},
		{"Go：gofmt -l 步驟的 continue-on-error 是運算式", []stepView{goFix, withContinueOnError(goVerify, "${{ github.event_name == 'push' }}"), goPush}, wantCheckContinue},
		{"Go：gofmt -l 步驟有 if", []stepView{goFix, withIf(goVerify, "github.event_name == 'pull_request'"), goPush}, wantCheckIf},

		{"Go：推送有 if: always()", []stepView{goFix, goVerify, withIf(goPush, "always()")}, wantPushIf},
		{"Go：推送設 continue-on-error: true", []stepView{goFix, goVerify, withContinueOnError(goPush, "true")}, wantPushContinue},

		{"Go：沒有推送步驟", []stepView{goFix, goVerify}, wantNoPush},
		{"Go：沒有任何步驟", nil, wantNoPush},
	}
	for _, c := range gofmtCases {
		expectProblem(t, c.name, pushAfterVerificationProblems(c.steps, gofmtPushVerifications), c.wantProblem)
	}

	// 沒有任何步驟時，缺少的東西 (推送與每一種檢查) 都要各自回報
	problems := pushAfterVerificationProblems(nil, ruffPushVerifications)
	for _, want := range []string{wantNoPush, wantNoLint, wantNoFormat} {
		expectProblem(t, "沒有任何步驟時也要回報："+want, problems, want)
	}
	problems = pushAfterVerificationProblems(nil, gofmtPushVerifications)
	for _, want := range []string{wantNoPush, wantNoGofmt} {
		expectProblem(t, "Go：沒有任何步驟時也要回報："+want, problems, want)
	}

	// 失敗訊息要指出是哪個步驟：推送在檢查之前時，訊息要有推送與檢查各自的步驟名稱與位置 (Ruff 版與 Go 版都一樣)
	problems = pushAfterVerificationProblems([]stepView{fix, push, verify}, ruffPushVerifications)
	if len(problems) != 1 || !strings.Contains(problems[0], "第 2 個步驟 (Commit and push fixes)") || !strings.Contains(problems[0], "第 3 個步驟 (Verify no remaining Ruff issues)") {
		t.Errorf("推送在檢查之前時，必須剛好一個問題，並指出推送 (第 2 個步驟) 與最後的檢查 (第 3 個步驟)，實際的問題是 %q", problems)
	}
	problems = pushAfterVerificationProblems([]stepView{goFix, goPush, goVerify}, gofmtPushVerifications)
	if len(problems) != 1 || !strings.Contains(problems[0], "第 2 個步驟 (Commit and push fixes)") || !strings.Contains(problems[0], "第 3 個步驟 (Verify no remaining gofmt issues)") {
		t.Errorf("Go：推送在 gofmt -l 之前時，必須剛好一個問題，並指出推送 (第 2 個步驟) 與最後的檢查 (第 3 個步驟)，實際的問題是 %q", problems)
	}

	// 推送步驟設 continue-on-error: true 時，必須剛好一個問題，而且指的是推送步驟 (第 3 個步驟，不是檢查步驟)，並說明推送失敗會被當成成功
	expectPushContinueProblem := func(name string, steps []stepView, verifications []pushVerification) {
		t.Helper()
		problems := pushAfterVerificationProblems(steps, verifications)
		if len(problems) != 1 || !strings.Contains(problems[0], "第 3 個步驟 (Commit and push fixes)") || !strings.Contains(problems[0], wantPushContinue) || !strings.Contains(problems[0], "被當成成功") {
			t.Errorf("%s：推送步驟設 continue-on-error: true 時，必須剛好一個問題，指出推送步驟 (第 3 個步驟) 並說明推送失敗會被當成成功，實際的問題是 %q", name, problems)
		}
	}
	expectPushContinueProblem("Ruff 版", []stepView{fix, verify, withContinueOnError(push, "true")}, ruffPushVerifications)
	expectPushContinueProblem("Go 版", []stepView{goFix, goVerify, withContinueOnError(goPush, "true")}, gofmtPushVerifications)

	// 一個步驟做兩種檢查又設 continue-on-error: true 時，訊息要列出這個步驟執行的兩種檢查
	problems = pushAfterVerificationProblems([]stepView{fix, withContinueOnError(verify, "true"), push}, ruffPushVerifications)
	if len(problems) != 1 || !strings.Contains(problems[0], "ruff check (只檢查：不帶 --fix 與 --exit-zero)") || !strings.Contains(problems[0], "ruff format --check") {
		t.Errorf("一個步驟做兩種檢查又設 continue-on-error: true 時，必須剛好一個問題，並列出兩種檢查的名稱，實際的問題是 %q", problems)
	}

	// 檢查與推送都設好時，一個問題也不能有
	if problems := pushAfterVerificationProblems([]stepView{fix, verify, push}, ruffPushVerifications); len(problems) != 0 {
		t.Errorf("正確的寫法 (修正、檢查、推送) 不能有任何問題，實際是 %q", problems)
	}
	if problems := pushAfterVerificationProblems([]stepView{goFix, goVerify, goPush}, gofmtPushVerifications); len(problems) != 0 {
		t.Errorf("Go：正確的寫法 (gofmt -w、gofmt -l、推送) 不能有任何問題，實際是 %q", problems)
	}
}

// TestUnsafeFixesProblems 確認 --unsafe-fixes 的規則：任何步驟的任何指令，只要有 token 以 --unsafe-fixes 開頭 (含 --unsafe-fixes=true) 就不通過，
// 不論它接在 &&、換行、反斜線接續或 if 區塊後面，也不論是 run 的指令或 with 底下的輸入 (例如 action 的 args)；
// 沒帶、--no-unsafe-fixes (關閉)、引號內整段說明文字、註解行、沒有任何步驟都通過。
func TestUnsafeFixesProblems(t *testing.T) {
	const wantUnsafe = "--unsafe-fixes"
	cases := []stepProblemCase{
		{"沒有任何步驟", nil, ""},
		{"只帶 --fix 的修正", []stepView{{Name: "Auto-fix with Ruff", Run: "uv run --no-sync ruff check . --fix --exit-zero\nuv run --no-sync ruff format ."}}, ""},
		{"--no-unsafe-fixes 是關閉，不算", []stepView{{Name: "Auto-fix with Ruff", Run: "uv run --no-sync ruff check . --fix --no-unsafe-fixes"}}, ""},
		{"引號內的說明文字不算", []stepView{{Name: "說明", Run: "echo \"不帶 --unsafe-fixes：不安全的修正可能改變程式行為\""}}, ""},
		{"註解行不算", []stepView{{Name: "Auto-fix with Ruff", Run: "# 不要加 --unsafe-fixes\nuv run --no-sync ruff check . --fix"}}, ""},
		{"with 沒有帶", []stepView{{Name: "Ruff", Uses: "astral-sh/ruff-action@v3", With: map[string]string{"args": "check --fix"}}}, ""},

		{"帶 --unsafe-fixes", []stepView{{Name: "Auto-fix with Ruff", Run: "uv run --no-sync ruff check . --fix --unsafe-fixes"}}, wantUnsafe},
		{"帶 --unsafe-fixes=true", []stepView{{Name: "Auto-fix with Ruff", Run: "uv run --no-sync ruff check . --fix --unsafe-fixes=true"}}, wantUnsafe},
		{"接在 && 後面", []stepView{{Name: "Auto-fix with Ruff", Run: "cd apps/backend && uv run --no-sync ruff check --unsafe-fixes --fix ."}}, wantUnsafe},
		{"反斜線接續的下一行", []stepView{{Name: "Auto-fix with Ruff", Run: "uv run --no-sync ruff check . \\\n  --fix \\\n  --unsafe-fixes"}}, wantUnsafe},
		{"第二行指令", []stepView{{Name: "Auto-fix with Ruff", Run: "uv run --no-sync ruff format .\nuv run --no-sync ruff check . --fix --unsafe-fixes"}}, wantUnsafe},
		{"if 區塊裡", []stepView{{Name: "Auto-fix with Ruff", Run: "if true; then\n  ruff check . --fix --unsafe-fixes\nfi"}}, wantUnsafe},
		{"第二個步驟才帶", []stepView{
			{Name: "Auto-fix with Ruff", Run: "uv run --no-sync ruff check . --fix"},
			{Name: "Second pass", Run: "uv run --no-sync ruff check . --unsafe-fixes"},
		}, "第 2 個步驟 (Second pass)"},
		{"with 的 args 帶 --unsafe-fixes", []stepView{{Name: "Ruff", Uses: "astral-sh/ruff-action@v3", With: map[string]string{"args": "check --fix --unsafe-fixes"}}}, "with.args"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, unsafeFixesProblems(c.steps), c.wantProblem)
	}

	// 兩個步驟都帶時，兩個都要回報
	problems := unsafeFixesProblems([]stepView{
		{Name: "First", Run: "ruff check --unsafe-fixes ."},
		{Name: "Second", Run: "ruff check --unsafe-fixes=true ."},
	})
	if len(problems) != 2 {
		t.Errorf("兩個步驟都帶 --unsafe-fixes 時必須回報兩個問題，實際是 %q", problems)
	}
}

// setupCacheCase 是 TestSetupCacheProblems 的一組步驟、要檢查的 action 與預期結果。
type setupCacheCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// steps 是可寫入的 job 的步驟。
	steps []stepView
	// actionPrefix 是要檢查的 action，uses 的開頭 (含 @)。
	actionPrefix string
	// key 是控制快取的 with 輸入名稱。
	key string
	// wantProblem 是預期的問題裡必須含有的文字；空字串表示預期通過。
	wantProblem string
}

// TestSetupCacheProblems 確認可寫入的 job 關閉快取的規則 (setup-uv 的 enable-cache、setup-go 的 cache)：
// 每個符合的 action 步驟都明確寫 false 才通過；沒有 with、with 沒有這個輸入 (沒寫就是預設值)、寫 true、寫 auto、寫運算式、
// 兩個步驟只有一個設好、沒有那個 action 的步驟 (含名稱只是前綴相同的 action、run 裡提到的名稱、別的 action 設了同名輸入)、
// 輸入名稱不對 (setup-go 寫 enable-cache) 都不通過。
func TestSetupCacheProblems(t *testing.T) {
	const (
		uvPrefix = "astral-sh/setup-uv@"
		uvKey    = "enable-cache"
		goPrefix = "actions/setup-go@"
		goKey    = "cache"
	)
	uvOff := stepView{Name: "Set up uv", Uses: "astral-sh/setup-uv@v10.4.2", With: map[string]string{"working-directory": "apps/backend", "enable-cache": "false"}}
	goOff := stepView{Name: "Set up Go", Uses: "actions/setup-go@v6", With: map[string]string{"go-version-file": "apps/backend-go/go.mod", "cache": "false"}}

	// withInputs 回傳 with 換成指定內容的步驟複本，讓每個案例只寫出和正確寫法不同的地方
	withInputs := func(step stepView, inputs map[string]string) stepView {
		step.With = inputs
		return step
	}

	cases := []setupCacheCase{
		{"setup-uv 的 enable-cache: false", []stepView{uvOff}, uvPrefix, uvKey, ""},
		{"setup-go 的 cache: false", []stepView{goOff}, goPrefix, goKey, ""},
		{"前後還有別的步驟", []stepView{{Name: "Checkout code", Uses: "actions/checkout@v6"}, uvOff, {Name: "Install", Run: "uv sync --locked"}}, uvPrefix, uvKey, ""},
		{"兩個 setup-uv 都設 false", []stepView{uvOff, uvOff}, uvPrefix, uvKey, ""},

		{"setup-uv 的 with 沒有 enable-cache", []stepView{withInputs(uvOff, map[string]string{"working-directory": "apps/backend"})}, uvPrefix, uvKey, "沒有設 enable-cache: false"},
		{"setup-uv 沒有 with", []stepView{withInputs(uvOff, nil)}, uvPrefix, uvKey, "沒有設 enable-cache: false"},
		{"setup-go 的 with 沒有 cache", []stepView{withInputs(goOff, map[string]string{"go-version-file": "apps/backend-go/go.mod"})}, goPrefix, goKey, "沒有設 cache: false"},
		{"setup-uv 的 enable-cache: true", []stepView{withInputs(uvOff, map[string]string{"enable-cache": "true"})}, uvPrefix, uvKey, "實際是 \"true\""},
		{"setup-go 的 cache: true", []stepView{withInputs(goOff, map[string]string{"cache": "true"})}, goPrefix, goKey, "實際是 \"true\""},
		{"setup-uv 的 enable-cache: auto", []stepView{withInputs(uvOff, map[string]string{"enable-cache": "auto"})}, uvPrefix, uvKey, "實際是 \"auto\""},
		{"enable-cache 是運算式", []stepView{withInputs(uvOff, map[string]string{"enable-cache": "${{ inputs.cache }}"})}, uvPrefix, uvKey, "必須設 enable-cache: false"},
		{"enable-cache 是空字串", []stepView{withInputs(uvOff, map[string]string{"enable-cache": ""})}, uvPrefix, uvKey, "必須設 enable-cache: false"},
		{"兩個 setup-uv 只有第一個設 false", []stepView{uvOff, withInputs(uvOff, map[string]string{})}, uvPrefix, uvKey, "第 2 個步驟 (Set up uv)"},

		{"沒有任何步驟", nil, uvPrefix, uvKey, "沒有使用 astral-sh/setup-uv 的步驟"},
		{"只有其他 action", []stepView{goOff}, uvPrefix, uvKey, "沒有使用 astral-sh/setup-uv 的步驟"},
		{"別的 action 設了同名輸入不算", []stepView{{Name: "Other", Uses: "someone/other-action@v1", With: map[string]string{"enable-cache": "false"}}}, uvPrefix, uvKey, "沒有使用 astral-sh/setup-uv 的步驟"},
		{"名稱只是前綴相同的 action 不算", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv-extra@v1", With: map[string]string{"enable-cache": "false"}}}, uvPrefix, uvKey, "沒有使用 astral-sh/setup-uv 的步驟"},
		{"run 裡提到 action 的名稱不算", []stepView{{Name: "說明", Run: "echo astral-sh/setup-uv@v10"}}, uvPrefix, uvKey, "沒有使用 astral-sh/setup-uv 的步驟"},
		{"setup-go 只設了 enable-cache，沒有 cache", []stepView{withInputs(goOff, map[string]string{"enable-cache": "false"})}, goPrefix, goKey, "沒有設 cache: false"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, setupCacheProblems(c.steps, c.actionPrefix, c.key), c.wantProblem)
	}
}

// TestIsWritableJob 確認「可寫入的 job」的判斷：job 層級有任何一項權限是 write (不只 contents) 就算；
// workflow 層級有任何一項是 write 時所有 job 都算 (即使 job 自己另外寫了唯讀的 permissions)；
// 只有 read 與 none、沒有任何權限設定都不算。
func TestIsWritableJob(t *testing.T) {
	cases := []struct {
		// name 是案例名稱，只用在失敗訊息。
		name string
		// workflowGrants 是 workflow 層級的 permissions。
		workflowGrants map[string]string
		// jobGrants 是 job 層級的 permissions，沒寫時是 nil。
		jobGrants map[string]string
		// want 是預期這個 job 是否算可寫入。
		want bool
	}{
		{"job 層級的 contents: write", contentsReadOnly, contentsWriteOnly, true},
		{"job 層級的其他權限是 write", contentsReadOnly, map[string]string{"id-token": "write"}, true},
		{"job 層級 read 與 write 並存", contentsReadOnly, map[string]string{"contents": "read", "pull-requests": "write"}, true},
		{"workflow 層級是 write，job 沒有寫 permissions (繼承)", contentsWriteOnly, nil, true},
		{"workflow 層級是 write，job 自己寫了唯讀 (保守當作可寫入)", contentsWriteOnly, contentsReadOnly, true},
		{"workflow 與 job 都只有 read", contentsReadOnly, contentsReadOnly, false},
		{"job 沒有寫 permissions，workflow 層級只有 read", contentsReadOnly, nil, false},
		{"job 的權限是 none", contentsReadOnly, map[string]string{"contents": "none"}, false},
		{"job 是空的 permissions", contentsReadOnly, map[string]string{}, false},
		{"兩邊都沒有權限設定", nil, nil, false},
	}
	for _, c := range cases {
		if got := isWritableJob(c.workflowGrants, c.jobGrants); got != c.want {
			t.Errorf("案例「%s」：workflow 層級 %v、job 層級 %v，預期可寫入是 %v，實際是 %v", c.name, c.workflowGrants, c.jobGrants, c.want, got)
		}
	}
}

// TestUnpinnedActionProblems 確認可寫入的 job 的第三方 action 必須以 commit SHA 固定：
// @ 後面是 40 碼小寫十六進位才通過 (子目錄的 action 也一樣)；GitHub 官方的 actions/ 開頭 (版本 tag 即可)、repo 內 ./ 開頭的本地 action、
// 沒有 uses 的步驟 (run 裡提到的名稱不算)、沒有任何步驟，以及以 sha256: digest 固定的 docker:// 映像都通過；
// tag (v10.4.2)、大版本 tag (v10)、分支 (main)、39 碼或 41 碼、大寫十六進位、含非十六進位字元、沒有 @、@ 後面是空的、
// 名稱只是前綴相似的 actions-xxx/ 與 my-actions/ (不是官方)、docker:// 映像沒有 digest 或 digest 不完整都不通過。
func TestUnpinnedActionProblems(t *testing.T) {
	const sha = "36300bab3f61b84e19f32b6bd26b7897f3c7e951"
	if len(sha) != 40 {
		t.Fatalf("測試用的 commit SHA 必須是 40 碼，實際是 %d 碼", len(sha))
	}
	digest := "sha256:" + strings.Repeat("0123456789abcdef", 4)
	upperDigest := "sha256:" + strings.Repeat("0123456789ABCDEF", 4)

	const (
		wantSHA    = "必須改成 40 碼小寫十六進位的 commit SHA"
		wantNoRef  = "沒有寫版本"
		wantDigest = "sha256: 加 64 碼小寫十六進位的 digest"
	)
	cases := []stepProblemCase{
		{"第三方 action 以 40 碼 SHA 固定", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv@" + sha}}, ""},
		{"子目錄的 action 以 SHA 固定", []stepView{{Name: "Set up", Uses: "owner/repo/sub/dir@" + sha}}, ""},
		{"GitHub 官方 action 維持版本 tag", []stepView{
			{Name: "Checkout code", Uses: "actions/checkout@v6"},
			{Name: "Set up Go", Uses: "actions/setup-go@v6"},
		}, ""},
		{"repo 內的本地 action 不需要版本", []stepView{{Name: "Local", Uses: "./.github/actions/setup"}}, ""},
		{"只有 run 的步驟，run 裡提到名稱不算", []stepView{{Name: "說明", Run: "echo astral-sh/setup-uv@v10.4.2"}}, ""},
		{"沒有任何步驟", nil, ""},
		{"docker 映像以 digest 固定", []stepView{{Name: "Image", Uses: "docker://ghcr.io/owner/image@" + digest}}, ""},
		{"官方、本地與 SHA 固定的第三方混用", []stepView{
			{Name: "Checkout code", Uses: "actions/checkout@v6"},
			{Name: "Set up uv", Uses: "astral-sh/setup-uv@" + sha},
			{Name: "Local", Uses: "./.github/actions/setup"},
		}, ""},

		{"tag", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv@v10.4.2"}}, `版本寫成 "v10.4.2"`},
		{"大版本 tag", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv@v10"}}, `版本寫成 "v10"`},
		{"分支名稱", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv@main"}}, `版本寫成 "main"`},
		{"39 碼十六進位", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv@" + sha[:39]}}, wantSHA},
		{"41 碼十六進位", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv@" + sha + "0"}}, wantSHA},
		{"大寫十六進位", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv@" + strings.ToUpper(sha)}}, wantSHA},
		{"含非十六進位字元", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv@" + sha[:39] + "g"}}, wantSHA},
		{"沒有 @", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv"}}, wantNoRef},
		{"@ 後面是空的", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv@"}}, `版本寫成 ""`},
		{"SHA 後面還有別的內容", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv@" + sha + "@v10.4.2"}}, wantSHA},
		{"前綴相似的 actions-xxx 不算官方", []stepView{{Name: "Checkout code", Uses: "actions-xxx/checkout@v6"}}, "使用第三方 action actions-xxx/checkout"},
		{"名稱以 actions 結尾的其他組織不算官方", []stepView{{Name: "Checkout code", Uses: "my-actions/checkout@v1"}}, "使用第三方 action my-actions/checkout"},
		{"docker 映像只寫 tag", []stepView{{Name: "Image", Uses: "docker://alpine:3.20"}}, wantDigest},
		{"docker 映像的 digest 不完整", []stepView{{Name: "Image", Uses: "docker://alpine@sha256:abcd"}}, wantDigest},
		{"docker 映像的 digest 是大寫", []stepView{{Name: "Image", Uses: "docker://alpine@" + upperDigest}}, wantDigest},
		{"docker 映像寫 40 碼 SHA 不算 digest", []stepView{{Name: "Image", Uses: "docker://alpine@" + sha}}, wantDigest},
		{"第二個步驟才有問題，指出步驟的位置與名稱", []stepView{
			{Name: "Checkout code", Uses: "actions/checkout@v6"},
			{Name: "Set up uv", Uses: "astral-sh/setup-uv@v10.4.2"},
		}, "第 2 個步驟 (Set up uv)"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, unpinnedActionProblems(c.steps), c.wantProblem)
	}

	// 兩個步驟都沒有固定時，兩個都要回報
	problems := unpinnedActionProblems([]stepView{
		{Name: "Set up uv", Uses: "astral-sh/setup-uv@v10.4.2"},
		{Name: "Set up other", Uses: "owner/other@main"},
	})
	if len(problems) != 2 {
		t.Errorf("兩個第三方 action 都沒有固定時必須回報兩個問題，實際是 %q", problems)
	}

	// 訊息可能印出 docker 映像的網址，6 位以上的連續數字 (AWS 帳號 ID) 必須遮蔽
	problems = unpinnedActionProblems([]stepView{{Name: "Image", Uses: "docker://123456789012.dkr.ecr.ap-northeast-1.amazonaws.com/image:latest"}})
	if len(problems) != 1 || strings.Contains(problems[0], "123456789012") {
		t.Errorf("問題訊息不能印出 6 位以上的連續數字，實際的問題是 %q", problems)
	}
}

// TestActionUsagesIn 確認只挑出 uses 以指定前綴 (含 @) 開頭的步驟，依清單順序，並記下 job 名稱、步驟順序 (從 1 開始) 與 uses 的完整內容；
// 名稱只是前綴相同的其他 action (setup-uv-extra)、run 裡提到的名稱、官方 action 都不算，沒有符合的步驟或沒有任何步驟時是空清單。
func TestActionUsagesIn(t *testing.T) {
	const prefix = "astral-sh/setup-uv@"
	steps := []stepView{
		{Name: "Checkout code", Uses: "actions/checkout@v6"},
		{Name: "Set up uv", Uses: "astral-sh/setup-uv@36300bab3f61b84e19f32b6bd26b7897f3c7e951"},
		{Name: "Other", Uses: "astral-sh/setup-uv-extra@v1"},
		{Name: "說明", Run: "echo astral-sh/setup-uv@v10"},
		{Name: "Set up uv again", Uses: "astral-sh/setup-uv@v10.4.2"},
	}
	want := []actionUsage{
		{Job: "lint", Number: 2, StepName: "Set up uv", Uses: "astral-sh/setup-uv@36300bab3f61b84e19f32b6bd26b7897f3c7e951"},
		{Job: "lint", Number: 5, StepName: "Set up uv again", Uses: "astral-sh/setup-uv@v10.4.2"},
	}
	if got := actionUsagesIn("lint", steps, prefix); !slices.Equal(got, want) {
		t.Errorf("必須剛好挑出第 2 與第 5 個步驟：預期 %v，實際是 %v", want, got)
	}
	if got := actionUsagesIn("test", steps[:1], prefix); len(got) != 0 {
		t.Errorf("沒有符合的步驟時必須是空清單，實際是 %v", got)
	}
	if got := actionUsagesIn("test", nil, prefix); len(got) != 0 {
		t.Errorf("沒有任何步驟時必須是空清單，實際是 %v", got)
	}
}

// actionRefCase 是 TestActionRefMismatchProblems 的一組使用紀錄與預期結果。
type actionRefCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// usages 是同一個 action 在各處的使用紀錄。
	usages []actionUsage
	// wantProblem 是預期的問題裡必須含有的文字；空字串表示預期通過。
	wantProblem string
}

// TestActionRefMismatchProblems 確認同一個 action 在各處的版本必須完全相同：每一處的 uses 都相同才通過 (三處相同、只有一處、同一個 job 兩處相同都可以)；
// 其中一處不同 (例如 lint-autofix 改回 tag)、只有 SHA 不同、只差大小寫、各處都不同、同一個 job 兩處不同、完全沒有使用 (掃描範圍不對) 都不通過；
// 不一致時訊息要列出每一處的 job 名稱。
func TestActionRefMismatchProblems(t *testing.T) {
	const (
		pinned      = "astral-sh/setup-uv@36300bab3f61b84e19f32b6bd26b7897f3c7e951"
		otherPinned = "astral-sh/setup-uv@4f1b3a9d8c2e7a6b5d4c3b2a1f0e9d8c7b6a5f4e"
		tagged      = "astral-sh/setup-uv@v10.4.2"
		wantTwo     = "目前有 2 種不同的寫法"
	)
	// use 回傳指定 job 與步驟順序的使用紀錄，步驟名稱一律是 Set up uv，讓每個案例只寫出 job、順序與 uses
	use := func(job string, number int, uses string) actionUsage {
		return actionUsage{Job: job, Number: number, StepName: "Set up uv", Uses: uses}
	}

	cases := []actionRefCase{
		{"三處完全相同", []actionUsage{use("lint", 3, pinned), use("lint-autofix", 3, pinned), use("test", 3, pinned)}, ""},
		{"只有一處", []actionUsage{use("lint", 3, pinned)}, ""},
		{"同一個 job 兩處相同", []actionUsage{use("lint", 3, pinned), use("lint", 6, pinned)}, ""},

		{"lint-autofix 改回 tag", []actionUsage{use("lint", 3, pinned), use("lint-autofix", 3, tagged), use("test", 3, pinned)}, `job lint-autofix 的第 3 個步驟 (Set up uv) 是 "astral-sh/setup-uv@v10.4.2"`},
		{"只有 lint 換成另一個 SHA", []actionUsage{use("lint", 3, otherPinned), use("lint-autofix", 3, pinned), use("test", 3, pinned)}, wantTwo},
		{"只有 test 不同", []actionUsage{use("lint", 3, pinned), use("lint-autofix", 3, pinned), use("test", 3, tagged)}, wantTwo},
		{"只差大小寫", []actionUsage{use("lint", 3, pinned), use("test", 3, strings.ToUpper(pinned))}, wantTwo},
		{"同一個 job 兩處不同", []actionUsage{use("lint", 3, pinned), use("lint", 6, tagged)}, wantTwo},
		{"各處都不同", []actionUsage{use("lint", 3, pinned), use("lint-autofix", 3, otherPinned), use("test", 3, tagged)}, "目前有 3 種不同的寫法"},
		{"完全沒有使用", nil, "沒有任何步驟使用 astral-sh/setup-uv"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, actionRefMismatchProblems("astral-sh/setup-uv", c.usages), c.wantProblem)
	}

	// 不一致時，每一處的 job 名稱都要列在同一則訊息裡，才看得出該改哪裡
	problems := actionRefMismatchProblems("astral-sh/setup-uv", []actionUsage{use("lint", 3, pinned), use("lint-autofix", 3, tagged), use("test", 3, pinned)})
	if len(problems) != 1 {
		t.Fatalf("不一致時必須剛好一個問題，實際是 %q", problems)
	}
	for _, job := range []string{"job lint ", "job lint-autofix ", "job test "} {
		if !strings.Contains(problems[0], job) {
			t.Errorf("不一致的訊息必須列出每一處 (含 %q)，實際的訊息是 %q", job, problems[0])
		}
	}
}

// optionValuesCase 是 TestOptionValues 的一組指令與預期結果。
type optionValuesCase struct {
	// command 是指令的 token。
	command []string
	// names 是要找的選項名稱。
	names []string
	// want 是預期取得的值。
	want []string
}

// TestOptionValues 確認選項值的取法：選項與值分開寫、以 = 連接兩種寫法都認得，多次出現時依序全部回傳，
// 多個名稱 (-f 與 --file) 一起找；選項在最後面沒有值時回傳空字串；名稱只是前綴相同的其他選項不算，沒有時回傳 nil。
func TestOptionValues(t *testing.T) {
	cases := []optionValuesCase{
		{[]string{"docker", "build", "--platform", "linux/amd64", "."}, []string{"--platform"}, []string{"linux/amd64"}},
		{[]string{"docker", "build", "--platform=linux/arm64", "."}, []string{"--platform"}, []string{"linux/arm64"}},
		{[]string{"--platform", "linux/amd64", "--platform=linux/arm64"}, []string{"--platform"}, []string{"linux/amd64", "linux/arm64"}},
		{[]string{"-f", "a/Dockerfile", "--file=b/Dockerfile", "--file", "c/Dockerfile"}, []string{"-f", "--file"}, []string{"a/Dockerfile", "b/Dockerfile", "c/Dockerfile"}},
		{[]string{"docker", "build", "--platform"}, []string{"--platform"}, []string{""}},
		{[]string{"--platform-extra=1", "--platformx", "linux/arm64"}, []string{"--platform"}, nil},
		{[]string{"docker", "build", "."}, []string{"--platform"}, nil},
		{nil, []string{"--platform"}, nil},
	}
	for _, c := range cases {
		if got := optionValues(c.command, c.names...); !slices.Equal(got, c.want) {
			t.Errorf("optionValues(%q, %q)：預期 %q，實際是 %q", c.command, c.names, c.want, got)
		}
	}
}

// dockerBuildOnlyCase 是 TestDockerBuildOnlyProblems 的一組步驟與預期結果。
type dockerBuildOnlyCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// steps 是 job 的步驟。
	steps []stepView
	// wantProblem 是預期的問題裡必須含有的文字；空字串表示預期通過。
	wantProblem string
}

// dockerBuildStep 回傳只有一個步驟、內容是 run 的步驟清單，讓 TestDockerBuildOnlyProblems 的案例寫得簡短。
func dockerBuildStep(run string) []stepView {
	return []stepView{{Name: "Build image", Run: run}}
}

// TestDockerBuildOnlyProblems 確認「只建置映像、不推送」的規則 (Dockerfile 是 apps/backend/Dockerfile，建置目錄是 apps/backend)：
// 一個帶 --provenance=false、--sbom=false、--platform linux/amd64、-f Dockerfile、以建置目錄結尾的 docker build 才通過
// (反斜線換行、--選項=值、--選項 值兩種寫法與多餘的 -t 都可以)；
// 缺少或寫錯任何一個建置選項、帶 --push、--output、-o、docker 的子指令不是 build (push、login、save、run、buildx build、
// docker-compose、先接全域選項)、兩個 docker build、沒有 docker build、使用登入或推送映像的 action 都不通過。
func TestDockerBuildOnlyProblems(t *testing.T) {
	const dockerfile = "apps/backend/Dockerfile"
	const directory = "apps/backend"
	const canonical = "docker build \\\n  --provenance=false \\\n  --sbom=false \\\n  --platform linux/amd64 \\\n  -f apps/backend/Dockerfile \\\n  apps/backend"
	cases := []dockerBuildOnlyCase{
		{"正式的寫法 (反斜線換行)", dockerBuildStep(canonical), ""},
		{"全寫在同一行", dockerBuildStep("docker build --provenance=false --sbom=false --platform linux/amd64 -f apps/backend/Dockerfile apps/backend"), ""},
		{"--platform= 連接的寫法", dockerBuildStep("docker build --provenance=false --sbom=false --platform=linux/amd64 -f apps/backend/Dockerfile apps/backend"), ""},
		{"選項與值分開的寫法與 --file", dockerBuildStep("docker build --provenance false --sbom false --platform linux/amd64 --file apps/backend/Dockerfile apps/backend"), ""},
		{"選項順序不同、多一個 -t 標籤", dockerBuildStep("docker build -t backend:ci -f apps/backend/Dockerfile --platform linux/amd64 --sbom=false --provenance=false apps/backend"), ""},
		{"前面有其他指令", dockerBuildStep("set -euo pipefail\n" + canonical), ""},
		{"缺 --sbom=false", dockerBuildStep("docker build --provenance=false --platform linux/amd64 -f apps/backend/Dockerfile apps/backend"), "--sbom=false"},
		{"缺 --provenance=false", dockerBuildStep("docker build --sbom=false --platform linux/amd64 -f apps/backend/Dockerfile apps/backend"), "--provenance=false"},
		{"--sbom=true", dockerBuildStep("docker build --provenance=false --sbom=true --platform linux/amd64 -f apps/backend/Dockerfile apps/backend"), "--sbom=false"},
		{"--provenance=mode=max", dockerBuildStep("docker build --provenance=mode=max --sbom=false --platform linux/amd64 -f apps/backend/Dockerfile apps/backend"), "--provenance=false"},
		{"--platform linux/arm64", dockerBuildStep("docker build --provenance=false --sbom=false --platform linux/arm64 -f apps/backend/Dockerfile apps/backend"), "--platform=linux/amd64"},
		{"沒有 --platform", dockerBuildStep("docker build --provenance=false --sbom=false -f apps/backend/Dockerfile apps/backend"), "--platform=linux/amd64"},
		{"--platform 同時有 amd64 與 arm64", dockerBuildStep("docker build --provenance=false --sbom=false --platform linux/amd64 --platform=linux/arm64 -f apps/backend/Dockerfile apps/backend"), "--platform=linux/amd64"},
		{"-f 指到別的 Dockerfile", dockerBuildStep("docker build --provenance=false --sbom=false --platform linux/amd64 -f apps/backend-go/Dockerfile apps/backend"), "必須以 -f apps/backend/Dockerfile"},
		{"沒有 -f", dockerBuildStep("docker build --provenance=false --sbom=false --platform linux/amd64 apps/backend"), "必須以 -f apps/backend/Dockerfile"},
		{"建置目錄不對", dockerBuildStep("docker build --provenance=false --sbom=false --platform linux/amd64 -f apps/backend/Dockerfile ."), "最後一個參數"},
		{"建置目錄後面還有選項", dockerBuildStep("docker build --provenance=false --sbom=false --platform linux/amd64 -f apps/backend/Dockerfile apps/backend --quiet"), "最後一個參數"},
		{"沒有任何參數", dockerBuildStep("docker build"), "沒有任何參數"},
		{"--push", dockerBuildStep(canonical + " --push"), "--push"},
		{"--push=true", dockerBuildStep("docker build --push=true --provenance=false --sbom=false --platform linux/amd64 -f apps/backend/Dockerfile apps/backend"), "--push=true"},
		{"--output 推到倉庫", dockerBuildStep("docker build --output type=registry --provenance=false --sbom=false --platform linux/amd64 -f apps/backend/Dockerfile apps/backend"), "\"--output\""},
		{"--output= 存成檔案", dockerBuildStep("docker build --output=type=tar,dest=image.tar --provenance=false --sbom=false --platform linux/amd64 -f apps/backend/Dockerfile apps/backend"), "推送或匯出"},
		{"-o 匯出", dockerBuildStep("docker build -o type=local,dest=out --provenance=false --sbom=false --platform linux/amd64 -f apps/backend/Dockerfile apps/backend"), "\"-o\""},
		{"多了 docker push", dockerBuildStep(canonical + "\ndocker push \"$IMAGE\""), "\"docker\" \"push\""},
		{"多了 docker login", dockerBuildStep("docker login --username AWS --password-stdin \"$REGISTRY\"\n" + canonical), "\"docker\" \"login\""},
		{"多了 docker save", dockerBuildStep(canonical + "\ndocker save backend:ci -o image.tar"), "\"docker\" \"save\""},
		{"多了 docker run", dockerBuildStep(canonical + "\ndocker run --rm backend:ci"), "\"docker\" \"run\""},
		{"docker buildx build", dockerBuildStep("docker buildx build --provenance=false --sbom=false --platform linux/amd64 -f apps/backend/Dockerfile apps/backend"), "\"docker\" \"buildx\""},
		{"docker-compose build", dockerBuildStep("docker-compose build"), "\"docker-compose\" \"build\""},
		{"先接全域選項", dockerBuildStep("docker -H tcp://example.invalid:2375 build --provenance=false --sbom=false --platform linux/amd64 -f apps/backend/Dockerfile apps/backend"), "\"-H\""},
		{"以 && 接 docker push", dockerBuildStep(canonical + " && docker push \"$IMAGE\""), "\"docker\" \"push\""},
		{"兩個 docker build", dockerBuildStep(canonical + "\n" + canonical), "剛好有一個 docker build"},
		{"沒有 docker 指令", dockerBuildStep("echo 只是說明"), "沒有任何 docker build"},
		{"docker build 只出現在註解", dockerBuildStep("# docker build ."), "沒有任何 docker build"},
		{"沒有任何步驟", nil, "沒有任何 docker build"},
		{"使用 docker/login-action", append([]stepView{{Name: "Login", Uses: "docker/login-action@v3"}}, dockerBuildStep(canonical)...), "docker/login-action@v3"},
		{"使用 docker/build-push-action", []stepView{{Name: "Build and push", Uses: "docker/build-push-action@v6"}}, "docker/build-push-action@v6"},
		{"使用 amazon-ecr-login", append([]stepView{{Name: "ECR login", Uses: "aws-actions/amazon-ecr-login@v2"}}, dockerBuildStep(canonical)...), "aws-actions/amazon-ecr-login@v2"},
		{"使用 configure-aws-credentials", append([]stepView{{Name: "AWS", Uses: "aws-actions/configure-aws-credentials@v6"}}, dockerBuildStep(canonical)...), "aws-actions/configure-aws-credentials@v6"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, dockerBuildOnlyProblems(c.steps, dockerfile, directory), c.wantProblem)
	}

	// 輔助函式的參數可以指定 Dockerfile 與建置目錄 (Backend Go CI 用同一組輔助函式)：換成 Go 的路徑時，Go 的寫法通過，Python 的寫法不通過
	goBuild := dockerBuildStep("docker build \\\n  --provenance=false \\\n  --sbom=false \\\n  --platform linux/amd64 \\\n  -f apps/backend-go/Dockerfile \\\n  apps/backend-go")
	expectProblem(t, "Go 的路徑通過", dockerBuildOnlyProblems(goBuild, "apps/backend-go/Dockerfile", "apps/backend-go"), "")
	expectProblem(t, "Go 的寫法對 Python 的路徑不通過", dockerBuildOnlyProblems(goBuild, dockerfile, directory), "必須以 -f apps/backend/Dockerfile")

	// 失敗訊息不能印出 6 位以上的連續數字 (例如 ECR 網址裡的帳號 ID)
	account := strings.Repeat("7", 12)
	for _, problem := range dockerBuildOnlyProblems(dockerBuildStep("docker push "+account+".dkr.ecr.ap-northeast-1.amazonaws.com/repo:tag"), dockerfile, directory) {
		if strings.Contains(problem, account) {
			t.Errorf("失敗訊息不能印出帳號 ID：%s", problem)
		}
	}
}

// dockerBuildCase 是 TestIsDockerBuild 的一組指令與預期結果。
type dockerBuildCase struct {
	// invocation 是從 docker 開始的指令 token (見 dockerInvocations)。
	invocation []string
	// want 是預期是不是 docker build。
	want bool
}

// TestIsDockerBuild 確認 docker build 的認法：程式名稱 (去掉反引號與路徑) 剛好是 docker，第二個 token 直接是 build 才算；
// 名稱只是以 docker 結尾的其他程式 (nvidia-docker、podman-docker)、docker-compose、
// 子指令不是 build (push、buildx build、先接全域選項)、沒有子指令與空的指令都不算。
func TestIsDockerBuild(t *testing.T) {
	cases := []dockerBuildCase{
		{[]string{"docker", "build", "."}, true},
		{[]string{"docker", "build"}, true},
		{[]string{"/usr/bin/docker", "build", "."}, true},
		{[]string{"`docker", "build", "."}, true},
		{[]string{"`/usr/bin/docker`", "build", "."}, true},

		{[]string{"nvidia-docker", "build", "."}, false},
		{[]string{"podman-docker", "build", "."}, false},
		{[]string{"/usr/bin/nvidia-docker", "build", "."}, false},
		{[]string{"mydocker", "build", "."}, false},
		{[]string{"docker-compose", "build"}, false},
		{[]string{"docker", "push", "image"}, false},
		{[]string{"docker", "buildx", "build", "."}, false},
		{[]string{"docker", "-H", "tcp://example.invalid:2375", "build", "."}, false},
		{[]string{"docker"}, false},
		{nil, false},
	}
	for _, c := range cases {
		if got := isDockerBuild(c.invocation); got != c.want {
			t.Errorf("指令 %q：預期 docker build 的判斷是 %v，實際是 %v", c.invocation, c.want, got)
		}
	}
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
