package workflows

import (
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

const (
	// deployTestFile 是測試環境部署 workflow 的檔名。
	deployTestFile = "deploy-test.yml"
	// deployTestEnvironment 是 deploy job 使用的 GitHub environment 名稱，測試部署角色只信任使用它的 job。
	deployTestEnvironment = "test"
	// deployTestDeployRoleName 是 GitHub Actions 以 OIDC 取得的測試部署角色名稱。
	deployTestDeployRoleName = "naver-deploy-test"
	// deployTestExecutionRoleName 是 CloudFormation 更新測試 stack 時使用的測試執行角色名稱。
	deployTestExecutionRoleName = "naver-cfn-exec-test"
	// deployTestPythonRepository 是測試 Python 映像的 ECR repository 名稱，標籤不可變。
	deployTestPythonRepository = "test-python-photo-parser"
	// deployTestGoRepository 是測試 Go 映像的 ECR repository 名稱，標籤不可變。
	deployTestGoRepository = "test-go-agent-photo-parser"
	// deployTestAccountIDExpression 是帳號 ID 的運算式，帳號 ID 只存在 test environment 的 secret。
	deployTestAccountIDExpression = "${{ secrets.AWS_ACCOUNT_ID }}"
	// deployTestRegionExpression 是區域的運算式，區域存在 test environment 的 variable。
	deployTestRegionExpression = "${{ vars.AWS_REGION }}"
	// deployTestInputExpression 是 workflow_dispatch 輸入 ref 的運算式，它只能出現在解析步驟的 env。
	deployTestInputExpression = "${{ inputs.ref }}"
	// deployTestResolvedSHAExpression 是 build job 內取得解析後 commit SHA 的運算式。
	deployTestResolvedSHAExpression = "${{ steps.resolve.outputs.sha }}"
	// deployTestSHAOutput 是 deploy job 取得解析後 commit SHA 的運算式，SHA 由 build job 輸出。
	deployTestSHAOutput = "${{ needs.build.outputs.sha }}"
	// deployTestTagOutput 是 deploy job 內取得映像標籤的運算式，標籤由 tag 步驟輸出。
	deployTestTagOutput = "${{ steps.tag.outputs.image_tag }}"
	// deployTestCandidateDirectory 是 build job 放輸入 commit 的獨立資料夾，只當作 docker build 的來源。
	deployTestCandidateDirectory = "candidate"
	// deployTestImagesArtifact 是 build job 上傳、deploy job 下載的映像 artifact 名稱。
	deployTestImagesArtifact = "test-images"
	// deployTestImagesFile 是 artifact 裡的映像檔名稱 (兩個映像存在同一個 gzip 壓縮的 tar 檔)。
	deployTestImagesFile = "test-images.tar.gz"
	// deployTestImageTagAssignment 是 deploy job 組出映像標籤的指令：commit 前 12 碼、run_id 與 run_attempt。
	deployTestImageTagAssignment = "IMAGE_TAG=${COMMIT_SHA:0:12}-${RUN_ID}-${RUN_ATTEMPT}"
	// deployTestRunIDExpression 是 workflow run 的編號運算式，每次 run 都不同。
	deployTestRunIDExpression = "${{ github.run_id }}"
	// deployTestRunAttemptExpression 是 run 的重試次數運算式，重新執行同一個 run 時會加一。
	deployTestRunAttemptExpression = "${{ github.run_attempt }}"
	// deployTestDescribeStacksQuery 是執行摘要讀取 stack 狀態時唯一允許的 --query 值。
	deployTestDescribeStacksQuery = "Stacks[0].StackStatus"
)

// deployTestJobs 是測試環境部署 workflow 依序擁有的兩個 job，不多也不少。
var deployTestJobs = []string{"build", "deploy"}

// deployTestProtectedParameters 是受保護的參數 (Anthropic secret ARN、測試網頁來源與 test-photo-storage 的測試 bucket 名稱)：
// 只在本機首次建立或匯入 stack 時給定，之後由 aws cloudformation deploy 沿用前值，所以 workflow 與參數檔都不能出現。
// 測試 bucket 名稱一旦被改掉，CloudFormation 會嘗試替換已被匯入的 bucket，更新失敗並回滾。
var deployTestProtectedParameters = []string{"AnthropicSecretArn", "WebOrigin", "PhotoBucketName"}

// deployTestAPIIDFragments 是代表「讀取或洩漏測試 API 識別值或網址」的文字片段 (比對時一律轉成小寫)，
// 整份 workflow 的任何純量文字都不能含有它們。
var deployTestAPIIDFragments = []string{
	"apiid", "api_id", "api-id", "apigateway", "execute-api", "outputkey", "outputvalue", "https://", "http://",
}

// deployTestAllowedAWSCommands 是 workflow 裡 aws 指令唯一允許的子指令：
// 更新 stack、讀取 stack 狀態 (執行摘要) 與讀取剛推送的映像 digest。
var deployTestAllowedAWSCommands = []string{
	"cloudformation deploy",
	"cloudformation describe-stacks",
	"ecr describe-images",
}

// deployTestOutputSteps 是 workflow 裡唯一允許寫入步驟輸出 (GITHUB_OUTPUT) 的步驟，外層的鍵是 job 名稱，內層的鍵是步驟 id，
// 值是該步驟允許寫入的輸出名稱：
// build job 的 resolve 步驟只寫解析後的 commit SHA (sha)，
// deploy job 的 tag 步驟只寫映像標籤 (image_tag)，push_python 與 push_go 步驟各自只寫推送後取得的映像 digest (digest)。
// 不在這份清單內的步驟，run 裡完全不能出現 GITHUB_OUTPUT。
var deployTestOutputSteps = map[string]map[string][]string{
	"build": {
		"resolve": {"sha"},
	},
	"deploy": {
		"tag":         {"image_tag"},
		"push_python": {"digest"},
		"push_go":     {"digest"},
	},
}

// deployTestForbiddenPrograms 是 deploy job 不能執行的程式：套件管理工具、語言執行環境，
// 以及會執行 repo 腳本的 shell 與 make。build job 也不能把它們當作指令的程式執行。
var deployTestForbiddenPrograms = []string{
	"pip", "pip3", "npm", "npx", "pnpm", "yarn", "corepack", "apt", "apt-get", "brew",
	"go", "uv", "uvx", "poetry", "gem", "bundle", "cargo", "make", "python", "python3",
	"node", "bash", "sh", "source",
}

// deployTestAllowedDeployActions 是 deploy job 唯一可以呼叫的 action (以 uses 的開頭比對)：
// 取得模板、下載映像、取得 AWS 權限與登入 ECR，沒有任何安裝套件或執行 repo 程式的 action。
var deployTestAllowedDeployActions = []string{
	"actions/checkout@",
	"actions/download-artifact@",
	"aws-actions/configure-aws-credentials@",
	"aws-actions/amazon-ecr-login@",
}

// deployTestLegacyNames 是舊版 workflow 讀取的長期金鑰名稱，測試部署 workflow 任何地方都不能出現。
var deployTestLegacyNames = []string{
	"AWS_ACCESS_KEY_ID",
	"AWS_SECRET_ACCESS_KEY",
	"aws-access-key-id",
	"aws-secret-access-key",
	"aws-session-token",
}

// deployTestAccountIDDigits 比對一段剛好 12 位的數字，長得像 AWS 帳號 ID。
var deployTestAccountIDDigits = regexp.MustCompile(`\b[0-9]{12}\b`)

// deployTestIAMARNAccount 比對 IAM ARN 裡的帳號欄位 (arn:aws:iam::<帳號>:)，括號是帳號欄位的內容。
var deployTestIAMARNAccount = regexp.MustCompile(`arn:aws:iam::([^:]*):`)

// deployTestCapitalOutputs 比對 CloudFormation 的輸出 (Outputs，開頭大寫)，和 GitHub 的 outputs (小寫) 區分。
var deployTestCapitalOutputs = regexp.MustCompile(`\bOutputs\b`)

// deployTestImage 描述測試環境部署 workflow 建置並推送的一個映像。
type deployTestImage struct {
	// Name 是映像的簡稱 (Python 或 Go)，只用在測試名稱與失敗訊息。
	Name string
	// Repository 是測試 ECR repository 的名稱。
	Repository string
	// RepositoryVariable 是 workflow 層級 env 裡存放 repository 名稱的變數名稱，也是本機映像的名稱。
	RepositoryVariable string
	// Dockerfile 是 Dockerfile 以 repo 根目錄起算的路徑。
	Dockerfile string
	// Context 是 docker build 的建置來源資料夾，以 repo 根目錄起算。
	Context string
	// PushStepID 是 deploy job 推送這個映像並輸出 digest 的步驟 id。
	PushStepID string
}

// deployTestImages 是 workflow 建置並推送的兩個映像，順序就是建置與推送的順序。
var deployTestImages = []deployTestImage{
	{"Python", deployTestPythonRepository, "PYTHON_REPOSITORY", "apps/backend/Dockerfile", "apps/backend", "push_python"},
	{"Go", deployTestGoRepository, "GO_REPOSITORY", "apps/backend-go/Dockerfile", "apps/backend-go", "push_go"},
}

// deployTestStack 描述測試環境部署 workflow 依序更新的一個測試 stack。
type deployTestStack struct {
	// Name 是 stack 名稱。
	Name string
	// Template 是 stack 使用的模板，以 repo 根目錄起算。
	Template string
	// ParameterFile 是 stack 的參數檔，以 repo 根目錄起算。
	ParameterFile string
	// ImageParameter 是 stack 另外接收的映像參數名稱；空字串代表這個 stack 只傳參數檔。
	ImageParameter string
	// RepositoryVariable 是映像所屬 repository 的 workflow env 變數名稱；不接收映像時是空字串。
	RepositoryVariable string
	// PushStepID 是推送映像並輸出 digest 的步驟 id；不接收映像時是空字串。
	PushStepID string
}

// deployTestStacks 是 workflow 更新的四個測試 stack，順序就是更新順序：
// photo-storage 最先 (Python 函式的 stack 會匯入它匯出的儲存桶名稱)，photo-resources 其次，ai-parser 再來，API Gateway 最後 (後面的 stack 會匯入前面 stack 匯出的值)。
// photo-storage 與 API Gateway 都不接收映像，只傳參數檔。
var deployTestStacks = []deployTestStack{
	{"test-photo-storage", "infra/platform/photo-storage.yaml", "infra/params/test-photo-storage.json", "", "", ""},
	{"test-photo-resources", "infra/photo-resources.yaml", "infra/params/test-photo-resources.json", "PythonImageUri", "PYTHON_REPOSITORY", "push_python"},
	{"test-ai-parser", "infra/ai-parser.yaml", "infra/params/test-ai-parser.json", "GoImageUri", "GO_REPOSITORY", "push_go"},
	{"test-api-gateway", "infra/platform/api-gateway.yaml", "infra/params/test-api-gateway.json", "", "", ""},
}

// loadDeployTest 載入測試環境部署 workflow，並解析兩個 job 的步驟 (回傳的 map 以 job 名稱為鍵)。
func loadDeployTest(t *testing.T) (*contract.Workflow, map[string][]stepView) {
	t.Helper()
	workflow := loadWorkflowFile(t, deployTestFile)
	steps := make(map[string][]stepView, len(deployTestJobs))
	for _, name := range deployTestJobs {
		steps[name] = jobSteps(t, mustJob(t, workflow, name), name)
	}
	return workflow, steps
}

// deployTestStepByID 回傳 job 裡指定 id 的步驟，找不到時讓測試立刻失敗。
func deployTestStepByID(t *testing.T, steps []stepView, jobName, id string) stepView {
	t.Helper()
	step, ok := findStep(steps, func(candidate stepView) bool { return candidate.ID == id })
	if !ok {
		t.Fatalf("job %s 沒有 id 為 %s 的步驟", jobName, id)
	}
	return step
}

// deployTestCheckouts 回傳步驟清單裡所有 actions/checkout 的步驟，順序和檔案裡寫的相同。
func deployTestCheckouts(steps []stepView) []stepView {
	var checkouts []stepView
	for _, step := range steps {
		if strings.HasPrefix(step.Uses, "actions/checkout@") {
			checkouts = append(checkouts, step)
		}
	}
	return checkouts
}

// deployTestImageReference 回傳某個映像在 workflow 內的本機名稱寫法：${<repository 變數>}:${LOCAL_IMAGE_TAG}。
func deployTestImageReference(image deployTestImage) string {
	return "${" + image.RepositoryVariable + "}:${LOCAL_IMAGE_TAG}"
}

// deployTestRepositoryURI 回傳 ECR repository URI 的運算式：帳號 ID、區域與 repository 名稱 (取自 workflow 層級的 env 變數)。
func deployTestRepositoryURI(repositoryVariable string) string {
	return deployTestAccountIDExpression + ".dkr.ecr." + deployTestRegionExpression + ".amazonaws.com/${{ env." + repositoryVariable + " }}"
}

// deployTestDigestOutput 回傳某個推送步驟輸出的映像 digest 運算式。
func deployTestDigestOutput(pushStepID string) string {
	return "${{ steps." + pushStepID + ".outputs.digest }}"
}

// deployTestTriggerNames 回傳 on 底下所有觸發事件的名稱：on 是字串、清單或 mapping 三種寫法都攤平成名稱清單。
func deployTestTriggerNames(node *yaml.Node) []string {
	if node == nil {
		return nil
	}
	switch node.Kind {
	case yaml.ScalarNode:
		return []string{node.Value}
	case yaml.SequenceNode:
		names := make([]string, 0, len(node.Content))
		for _, item := range node.Content {
			names = append(names, item.Value)
		}
		return names
	default:
		return mappingKeys(node)
	}
}

// deployTestJobEnvironment 回傳 job 使用的 GitHub environment 名稱，environment 寫成字串或 mapping (name) 兩種寫法都支援；
// job 沒有 environment 時回傳空字串。
func deployTestJobEnvironment(job *yaml.Node) string {
	node, ok := contract.Lookup(job, "environment")
	if !ok {
		return ""
	}
	if text, isText := scalarText(node); isText {
		return text
	}
	name, _ := textAt(node, "name")
	return name
}

// deployTestValuesOfKey 回傳節點底下所有名為 key 的 mapping 鍵所對應的純量值，不論它出現在第幾層；
// 用來不假設 workflow 結構地收集所有 run 指令與 uses 呼叫。
func deployTestValuesOfKey(node *yaml.Node, key string) []string {
	if node == nil {
		return nil
	}
	var values []string
	if node.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(node.Content); i += 2 {
			if node.Content[i].Value == key && node.Content[i+1].Kind == yaml.ScalarNode {
				values = append(values, node.Content[i+1].Value)
			}
		}
	}
	for _, child := range node.Content {
		values = append(values, deployTestValuesOfKey(child, key)...)
	}
	return values
}

// deployTestExecutesProgram 判斷指令 (token 清單) 是否含有套件管理工具、語言執行環境、shell 或以 ./ 開頭的程式。
func deployTestExecutesProgram(command []string) bool {
	for _, token := range command {
		if slices.Contains(deployTestForbiddenPrograms, token) || strings.HasPrefix(token, "./") {
			return true
		}
	}
	return false
}

// deployTestTouchesTestStack 判斷 aws cloudformation 指令的某個 token 是否指向測試 stack：
// stack 名稱以 test- 開頭、測試的參數檔，或把 Environment 設成 test。
func deployTestTouchesTestStack(token string) bool {
	return strings.HasPrefix(token, "test-") ||
		strings.Contains(token, "params/test-") ||
		strings.Contains(token, "Environment=test")
}

const (
	// deployTestTestStackLine 是一行指向測試 stack 與測試參數檔的 stacks 輸入，驗證輸入的格式必須擋下它。
	deployTestTestStackLine = "test-photo-resources|infra/photo-resources.yaml|infra/params/test-photo-resources.json|PythonImageUri"
	// deployTestMixedStackLine 是一行 stack 名稱是正式 stack、參數檔卻是測試參數檔的 stacks 輸入，驗證輸入的格式必須擋下它。
	deployTestMixedStackLine = "prod-photo-resources|infra/photo-resources.yaml|infra/params/test-photo-resources.json|PythonImageUri"
	// deployTestBareStackLine 是一行 stack 名稱沒有 prod- 前綴 (正式參數檔) 的 stacks 輸入，驗證輸入的格式必須擋下它。
	deployTestBareStackLine = "photo-resources|infra/photo-resources.yaml|infra/params/prod-photo-resources.json|PythonImageUri"
	// deployTestProdStackLine 是一行正式 stack 與正式參數檔的 stacks 輸入，驗證輸入的格式必須接受它。
	deployTestProdStackLine = "prod-photo-resources|infra/photo-resources.yaml|infra/params/prod-photo-resources.json|PythonImageUri"
)

// deployTestPatternRequiresProdStacks 判斷驗證 stacks 輸入用的格式 (正規表示式) 是否只接受正式 stack：
// 接受正式 stack 與正式參數檔的那一行，並擋下 stack 是 test- 開頭、沒有 prod- 前綴、參數檔是測試參數檔的各種行；
// 格式不是合法的正規表示式時也算不符合。
func deployTestPatternRequiresProdStacks(pattern string) bool {
	compiled, err := regexp.Compile(pattern)
	if err != nil || !compiled.MatchString(deployTestProdStackLine) {
		return false
	}
	for _, line := range []string{deployTestTestStackLine, deployTestMixedStackLine, deployTestBareStackLine} {
		if compiled.MatchString(line) {
			return false
		}
	}
	return true
}

// deployTestFirstReadVariable 回傳 read 指令 (token 清單) 讀入的第一個變數名稱 (略過 -r、-u 3 這類選項)，沒有時回傳空字串。
func deployTestFirstReadVariable(command []string) string {
	index := slices.Index(command, "read")
	if index < 0 {
		return ""
	}
	for i := index + 1; i < len(command); i++ {
		token := command[i]
		switch {
		case token == "-u":
			// -u 後面接檔案描述元，連同它一起略過
			i++
		case strings.HasPrefix(token, "-"):
			// 其他選項 (例如 -r) 略過
		default:
			return token
		}
	}
	return ""
}

// deployTestCommandStarts 是可能緊接在「一個指令開頭」前面的 token：換行 (deployTestShellTokenStream 以 ; 表示)、then、else、{、do、&&、||。
// 判斷 exit 1 或函式呼叫是不是真的被當成指令執行 (而不是 echo exit 1 這種當成文字的用法) 時使用。
var deployTestCommandStarts = []string{";", "then", "else", "{", "do", "&&", "||"}

// deployTestShellTokenStream 把一段 run 的內容依序切成一串 token (切法與 shellTokens 相同)：
// 行尾反斜線接續的行先接成一行，空白行與 # 開頭的註解行略過，每一行之間補一個 ; (換行等於指令的結尾)。
// 和 shellCommands 不同的是 if、!、then、fi、||、&& 這些關鍵字與符號都保留，
// 才看得出一個比對是 if ! [[ ... ]] (不符才進入分支) 還是 if [[ ... ]] (符合才進入分支)。
func deployTestShellTokenStream(run string) []string {
	joined := strings.ReplaceAll(run, "\\\n", " ")
	var tokens []string
	for _, line := range strings.Split(joined, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		tokens = append(tokens, shellTokens(trimmed)...)
		tokens = append(tokens, ";")
	}
	return tokens
}

// deployTestHasFailureCommand 判斷 token 清單裡有沒有一個「會讓步驟失敗」的指令：exit 1，或呼叫 failing 清單裡的函式 (那些函式的內容會 exit 1)。
// 這個詞必須在指令的開頭 (前一個 token 見 deployTestCommandStarts)，echo exit 1 這種把它當成文字的寫法不算。
func deployTestHasFailureCommand(tokens []string, failing []string) bool {
	for i, token := range tokens {
		if i > 0 && !slices.Contains(deployTestCommandStarts, tokens[i-1]) {
			continue
		}
		if (token == "exit" && i+1 < len(tokens) && tokens[i+1] == "1") || slices.Contains(failing, token) {
			return true
		}
	}
	return false
}

// deployTestFailingFunctions 回傳 token 清單裡以 NAME() { ... } 定義的函式之中，內容會 exit 1 的那些函式名稱
// (函式內容算到第一個單獨的 } 為止)，例如驗證輸入的步驟用 fail_input 印出原因後 exit 1。
func deployTestFailingFunctions(tokens []string) []string {
	var names []string
	for i := 0; i+2 < len(tokens); i++ {
		name, isHeader := strings.CutSuffix(tokens[i], "(")
		if !isHeader || name == "" || tokens[i+1] != ")" || tokens[i+2] != "{" {
			continue
		}
		body := tokens[i+3:]
		if end := slices.Index(body, "}"); end >= 0 {
			body = body[:end]
		}
		if deployTestHasFailureCommand(body, nil) {
			names = append(names, name)
		}
	}
	return names
}

// deployTestMismatchBranchFails 判斷從 matchAt 開始的比對 ([[ 變數 =~ $STACK_PATTERN ]]，共 5 個 token) 在「不符」時是否一定失敗，只認兩種寫法：
//   - if ! [[ ... ]]; then ... fi：then 到 fi 之間有 exit 1 或呼叫會 exit 1 的函式，而且分支裡沒有巢狀的 if、elif 或 else；
//   - [[ ... ]] || exit 1，或 || 後面接會 exit 1 的函式。
//
// 沒有加 ! 的 if [[ ... ]]; then exit 1 是「符合時」才失敗，不算；其他寫法保守地判定為不會失敗。
func deployTestMismatchBranchFails(tokens []string, matchAt int, failing []string) bool {
	// after 是比對結束符號 ]] 後面第一個 token 的位置
	after := matchAt + 5
	if after < len(tokens) && tokens[after] == "||" {
		if matchAt > 0 && tokens[matchAt-1] == "!" {
			return false
		}
		command := tokens[after+1:]
		if end := slices.Index(command, ";"); end >= 0 {
			command = command[:end]
		}
		return deployTestHasFailureCommand(command, failing)
	}
	if matchAt < 2 || tokens[matchAt-2] != "if" || tokens[matchAt-1] != "!" || after+1 >= len(tokens) || tokens[after] != ";" || tokens[after+1] != "then" {
		return false
	}
	branch := tokens[after+2:]
	end := slices.Index(branch, "fi")
	if end < 0 {
		return false
	}
	branch = branch[:end]
	if slices.Contains(branch, "if") || slices.Contains(branch, "elif") || slices.Contains(branch, "else") {
		return false
	}
	return deployTestHasFailureCommand(branch, failing)
}

// deployTestInStacksLoop 判斷從 matchAt 開始的比對是不是在「逐行讀入 stacks 輸入」的迴圈裡，而且比對的變數就是每一圈讀進來的那一行：
// 往前最近的 while，條件是 read 讀入 variable (名稱不含 $)；迴圈結束的 done 後面接 <<< "$STACKS"。
func deployTestInStacksLoop(tokens []string, matchAt int, variable string) bool {
	whileAt := -1
	for i := matchAt - 1; i >= 0 && whileAt < 0; i-- {
		if tokens[i] == "while" {
			whileAt = i
		}
	}
	if whileAt < 0 {
		return false
	}
	// doAt 是 while 條件結束的 do 距離 while 的位置
	doAt := slices.Index(tokens[whileAt:], "do")
	if doAt < 0 || whileAt+doAt > matchAt {
		return false
	}
	if deployTestFirstReadVariable(tokens[whileAt+1:whileAt+doAt]) != variable {
		return false
	}
	// doneAt 是比對之後第一個 done 距離比對的位置
	doneAt := slices.Index(tokens[matchAt:], "done")
	if doneAt < 0 {
		return false
	}
	doneAt += matchAt
	return doneAt+2 < len(tokens) && tokens[doneAt+1] == "<<<" && tokens[doneAt+2] == "$STACKS"
}

// deployTestRejectsUnmatchedStackLines 判斷指定 STACK_PATTERN 的那個步驟是不是真的用它擋下不符的 stacks 輸入，必須同時符合：
//   - 步驟的 env STACKS 是 ${{ inputs.stacks }} (迴圈讀的就是呼叫端傳入的輸入)；
//   - STACK_PATTERN 在步驟裡只指定一次，後面沒有被改寫成寬鬆的格式；
//   - 指定之後有 [[ 變數 =~ $STACK_PATTERN ]] (也接受 ${STACK_PATTERN}；加引號會變成純文字比對，不算)，
//     它在逐行讀入 STACKS 的迴圈裡 (見 deployTestInStacksLoop)，比對的變數就是每一圈讀進來的那一行；
//   - 比對不符時一定失敗 (見 deployTestMismatchBranchFails)：直接 exit 1，或呼叫同一個步驟裡會 exit 1 的函式 (例如 fail_input)。
func deployTestRejectsUnmatchedStackLines(step stepView) bool {
	if step.Env["STACKS"] != "${{ inputs.stacks }}" {
		return false
	}
	for _, quoted := range []string{`"$STACK_PATTERN"`, `"${STACK_PATTERN}"`, `'$STACK_PATTERN'`, `'${STACK_PATTERN}'`} {
		if strings.Contains(step.Run, quoted) {
			return false
		}
	}
	tokens := deployTestShellTokenStream(step.Run)
	// assignedAt 是 STACK_PATTERN= 指定所在的位置，assignments 是指定的次數
	assignedAt, assignments := -1, 0
	for i, token := range tokens {
		if strings.HasPrefix(token, "STACK_PATTERN=") {
			assignedAt = i
			assignments++
		}
	}
	if assignments != 1 {
		return false
	}
	// failing 是這個步驟裡內容會 exit 1 的函式名稱 (例如 fail_input)
	failing := deployTestFailingFunctions(tokens)
	for i := assignedAt + 1; i+4 < len(tokens); i++ {
		// isMatch 表示從位置 i 開始是不是 [[ $變數 =~ $STACK_PATTERN ]] 這 5 個 token
		isMatch := tokens[i] == "[[" && tokens[i+2] == "=~" && tokens[i+4] == "]]" &&
			(tokens[i+3] == "$STACK_PATTERN" || tokens[i+3] == "${STACK_PATTERN}") && strings.HasPrefix(tokens[i+1], "$")
		if !isMatch {
			continue
		}
		// variable 是被比對的變數名稱 (去掉 $ 與大括號)
		variable := strings.Trim(tokens[i+1], "${}")
		if variable != "" && deployTestInStacksLoop(tokens, i, variable) && deployTestMismatchBranchFails(tokens, i, failing) {
			return true
		}
	}
	return false
}

// deployTestValidatedStackVariables 回傳 workflow 裡「可以確認不是測試 stack」的 --stack-name 變數：
// 鍵是步驟的 run 內容，值是變數 (例如 $STACK_NAME)，只有那個步驟裡的 aws cloudformation 指令可以用它指定 stack。
// 必須同時符合，不符合的 workflow 回傳空的 map，它的 --stack-name 若是變數，照舊判定失敗：
//   - workflow 只以 workflow_call 觸發 (任何事件都不能直接執行它，stack 只能由呼叫端以輸入傳入)；
//   - 它有一個步驟驗證輸入，STACK_PATTERN 只接受 prod- 開頭的 stack 與正式參數檔 (見 deployTestPatternRequiresProdStacks)，
//     而且那個步驟真的以 [[ 變數 =~ $STACK_PATTERN ]] 比對 STACKS 的每一行，不符就 exit 1 (見 deployTestRejectsUnmatchedStackLines)；
//   - 變數是同一個步驟以 IFS='|' read ... 與 done 3<<< "$STACKS"，從 env STACKS (${{ inputs.stacks }}) 的第一個欄位讀出來的。
func deployTestValidatedStackVariables(t *testing.T, workflow *contract.Workflow) map[string]string {
	t.Helper()
	validated := map[string]string{}
	triggers, ok := workflow.Triggers()
	if !ok || !slices.Equal(mappingKeys(triggers), []string{"workflow_call"}) {
		return validated
	}
	jobNames, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("取得 %s 的 job 清單失敗：%v", workflow.Path, err)
	}
	var allSteps []stepView
	for _, name := range jobNames {
		job := mustJob(t, workflow, name)
		if _, hasSteps := contract.Lookup(job, "steps"); hasSteps {
			allSteps = append(allSteps, jobSteps(t, job, name)...)
		}
	}

	requiresProd := false
	for _, step := range allSteps {
		pattern, found := shellAssignmentValue(step.Run, "STACK_PATTERN")
		if found && deployTestPatternRequiresProdStacks(pattern) && deployTestRejectsUnmatchedStackLines(step) {
			requiresProd = true
		}
	}
	if !requiresProd {
		return validated
	}
	for _, step := range allSteps {
		if step.Env["STACKS"] != "${{ inputs.stacks }}" || commandIndex(step.Run, "3<<<", "$STACKS") < 0 {
			continue
		}
		reads := findCommands(step.Run, "IFS=|", "read")
		if len(reads) != 1 {
			continue
		}
		if variable := deployTestFirstReadVariable(reads[0]); variable != "" {
			validated[step.Run] = "$" + variable
		}
	}
	return validated
}

// deployTestRequireProductionStacks 確認呼叫 reusable workflow 的 job 傳入的 stacks 輸入 (text) 只更新正式 stack：
// 每一行都符合格式 (parseStackLinesWithImage)，stack 名稱以 prod- 開頭，而且每個欄位 (stack 名稱、模板、參數檔、映像參數名稱) 都不指向測試環境。
// hasImage 表示這個 job 有沒有映像 (有沒有傳 ecr_repository)：有映像時至少要有一個 stack 接收映像參數，沒有映像時不能有任何 stack 接收映像參數
// (例如 Platform CD 的 stack 都不接收映像)。
func deployTestRequireProductionStacks(t *testing.T, workflowName, jobName, text string, hasImage bool) {
	t.Helper()
	stacks, problems := parseStackLinesWithImage(text, hasImage)
	for _, problem := range problems {
		t.Errorf("%s 的 job %s 傳入的 stacks 不符規定：%s", workflowName, jobName, problem)
	}
	for _, stack := range stacks {
		if !strings.HasPrefix(stack.Name, "prod-") {
			t.Errorf("%s 的 job %s 傳入的 stack %s 不是 prod- 開頭：合併到 main 的 workflow 只能更新正式 stack", workflowName, jobName, stack.Name)
		}
		for _, field := range []string{stack.Name, stack.Template, stack.ParameterFile, stack.ImageParameter} {
			if deployTestTouchesTestStack(field) {
				t.Errorf("%s 的 job %s 傳入的 stacks 指向測試環境 (%s)：合併到 main 不能更新測試 stack", workflowName, jobName, redactDigits(field))
			}
		}
	}
}

// deployTestFindDockerBuild 回傳步驟清單裡第一個以 -t 標記為 reference 的 docker build 指令，連同它所在的步驟。
func deployTestFindDockerBuild(steps []stepView, reference string) (stepView, []string, bool) {
	for _, step := range steps {
		for _, command := range findCommands(step.Run, "docker", "build") {
			if tags, _ := flagValues(command, "-t"); slices.Equal(tags, []string{reference}) {
				return step, command, true
			}
		}
	}
	return stepView{}, nil, false
}

// spectra-scenario: infrastructure-environments / Deploy a feature branch to the test environment
// TestDeployTestTriggerAndWorkflowSettings 確認測試環境部署只由 workflow_dispatch (手動) 觸發，而且只接受一個必填的字串輸入 ref
// (要部署的分支或 commit)；workflow 層級不授予任何權限 (permissions: {})，concurrency 設在 workflow 層級而且不取消進行中的 run，
// 並且只有 build 與 deploy 兩個 job，deploy 只依賴 build。
func TestDeployTestTriggerAndWorkflowSettings(t *testing.T) {
	workflow := loadWorkflowFile(t, deployTestFile)

	triggers, ok := workflow.Triggers()
	if !ok {
		t.Fatalf("%s 沒有 on 觸發設定", deployTestFile)
	}
	if names := deployTestTriggerNames(triggers); !slices.Equal(names, []string{"workflow_dispatch"}) {
		t.Errorf("測試環境部署只能由 workflow_dispatch (手動) 觸發，實際的觸發事件是 %q", names)
	}
	inputs, _ := contract.Lookup(triggers, "workflow_dispatch", "inputs")
	if keys := mappingKeys(inputs); !slices.Equal(keys, []string{"ref"}) {
		t.Errorf("workflow_dispatch 必須只有一個輸入 ref (要部署的分支或 commit)，實際的輸入是 %q", keys)
	}
	if required, _ := textAt(triggers, "workflow_dispatch", "inputs", "ref", "required"); required != "true" {
		t.Errorf("輸入 ref 必須是必填 (required: true)，實際是 %q", required)
	}
	if inputType, _ := textAt(triggers, "workflow_dispatch", "inputs", "ref", "type"); inputType != "string" {
		t.Errorf("輸入 ref 的型別必須是 string，實際是 %q", inputType)
	}

	grants, present := permissionsOf(t, workflow.Document, deployTestFile)
	if !present || len(grants) != 0 {
		t.Errorf("workflow 層級的 permissions 必須是 {} (不授予任何權限)，實際是 %v (有寫 permissions：%v)", grants, present)
	}

	group, ok := textAt(workflow.Document, "concurrency", "group")
	if !ok || strings.TrimSpace(group) == "" {
		t.Errorf("workflow 層級必須有 concurrency.group，才能把整個 run 序列化")
	}
	if cancel, ok := textAt(workflow.Document, "concurrency", "cancel-in-progress"); !ok || cancel != "false" {
		t.Errorf("concurrency.cancel-in-progress 必須是 false (不取消進行中的部署)，實際是 %q (有設定：%v)", cancel, ok)
	}

	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("取得 job 清單失敗：%v", err)
	}
	if !slices.Equal(names, deployTestJobs) {
		t.Errorf("測試環境部署的 job 必須依序是 %q，實際是 %q", deployTestJobs, names)
	}
	for _, name := range names {
		if _, has := contract.Lookup(mustJob(t, workflow, name), "concurrency"); has {
			t.Errorf("job %s 不能有自己的 concurrency：序列化要以整個 run 為單位，設在 workflow 層級", name)
		}
	}
	if needs := jobNeeds(t, mustJob(t, workflow, "deploy"), "deploy"); !slices.Equal(needs, []string{"build"}) {
		t.Errorf("deploy job 必須只依賴 build，實際是 %q：build 失敗時才不會推送映像或更新 stack", needs)
	}
}

// spectra-scenario: infrastructure-environments / Leave the test environment unchanged on merge
// TestDeployTestIsNotTriggeredByMerges 確認合併到 main 不會部署測試環境：掃描 .github/workflows 的每一個 workflow，
// 測試環境部署自己只有 workflow_dispatch 一種觸發；其他 workflow 都不使用 test environment、不擔任測試部署角色或測試執行角色、
// 不呼叫測試環境部署 workflow，也沒有任何 aws cloudformation 指令指向測試 stack
// (包含 push 到 main 觸發的 workflow，以及由 CI 完成後觸發的 Backend CD、Backend Go CD、Platform CD 與 Web CD)。
// aws cloudformation 指令的 --stack-name 必須直接寫出名稱 (好確認它不是測試 stack)，只有一種例外：
// 只以 workflow_call 觸發的 reusable workflow，而且它驗證輸入的步驟以格式逐行比對 stacks 輸入、不符就 exit 1，格式要求 stack 名稱以 prod- 開頭，
// 那麼同一個步驟裡從 stacks 輸入讀出來的那個變數可以當 --stack-name (見 deployTestValidatedStackVariables)；
// 其他 workflow 與其他變數一律照舊判定失敗。呼應這個例外，呼叫 reusable workflow 的 job 傳入的 stacks 輸入，
// 每一行都必須是 prod- 開頭的正式 stack，而且沒有任何欄位指向測試環境 (見 deployTestRequireProductionStacks)；
// 有沒有映像依同一個 job 有沒有傳 ecr_repository 決定 (有映像的呼叫端至少有一個 stack 接收映像，沒有映像的 Platform CD 沒有任何 stack 接收映像)。
func TestDeployTestIsNotTriggeredByMerges(t *testing.T) {
	directory, err := contract.RepoPath(WorkflowsDir)
	if err != nil {
		t.Fatalf("找不到 workflow 資料夾 %s：%v", WorkflowsDir, err)
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatalf("讀取資料夾 %s 失敗：%v", directory, err)
	}

	foundDeployTest := false
	for _, entry := range entries {
		extension := strings.ToLower(filepath.Ext(entry.Name()))
		if entry.IsDir() || (extension != ".yml" && extension != ".yaml") {
			continue
		}
		if entry.Name() == deployTestFile {
			foundDeployTest = true
		}
		t.Run(entry.Name(), func(t *testing.T) {
			workflow := loadWorkflowFile(t, entry.Name())
			if entry.Name() == deployTestFile {
				triggers, ok := workflow.Triggers()
				if !ok {
					t.Fatalf("%s 沒有 on 觸發設定", entry.Name())
				}
				if names := deployTestTriggerNames(triggers); !slices.Equal(names, []string{"workflow_dispatch"}) {
					t.Errorf("測試環境部署只能由 workflow_dispatch 觸發，不能由 push 或 workflow_run 觸發，實際的觸發事件是 %q", names)
				}
				return
			}

			jobNames, err := workflow.JobNames()
			if err != nil {
				t.Fatalf("取得 job 清單失敗：%v", err)
			}
			for _, name := range jobNames {
				if environment := deployTestJobEnvironment(mustJob(t, workflow, name)); environment == deployTestEnvironment {
					t.Errorf("job %s 使用了 test environment：只有測試環境部署 workflow 能使用，其他 workflow 不能更新測試環境", name)
				}
			}
			// 呼叫 reusable workflow 的 job 傳入的 stacks 只能是正式 stack
			for _, name := range jobNames {
				stacksNode, hasStacks := contract.Lookup(mustJob(t, workflow, name), "with", "stacks")
				if !hasStacks {
					continue
				}
				text, isText := scalarText(stacksNode)
				if !isText {
					t.Errorf("%s 的 job %s 傳入的 stacks 必須是單純的文字", entry.Name(), name)
					continue
				}
				// 有沒有映像由同一個 job 的 ecr_repository 輸入決定 (非空字串就是有映像)；沒有傳的呼叫端 (例如 Platform CD) 沒有映像
				ecrRepository, _ := textAt(mustJob(t, workflow, name), "with", "ecr_repository")
				deployTestRequireProductionStacks(t, entry.Name(), name, text, ecrRepository != "")
			}
			validatedStackVariables := deployTestValidatedStackVariables(t, workflow)
			for _, text := range allTexts(workflow.Document) {
				for _, roleName := range []string{deployTestDeployRoleName, deployTestExecutionRoleName} {
					if strings.Contains(text, roleName) {
						t.Errorf("%s 提到測試角色 %s (%q)：只有測試環境部署 workflow 能使用測試角色", entry.Name(), roleName, redactDigits(text))
					}
				}
			}
			for _, called := range deployTestValuesOfKey(workflow.Document, "uses") {
				if strings.Contains(called, "deploy-test") {
					t.Errorf("%s 呼叫了測試環境部署 workflow (%s)：測試環境只能手動部署", entry.Name(), called)
				}
			}
			for _, script := range deployTestValuesOfKey(workflow.Document, "run") {
				if strings.Contains(script, "deploy-test") {
					t.Errorf("%s 的指令觸發了測試環境部署 workflow：測試環境只能手動部署", entry.Name())
				}
				for _, command := range findCommands(script, "aws", "cloudformation") {
					stackNames, _ := flagValues(command, "--stack-name")
					for _, stackName := range stackNames {
						if strings.HasPrefix(stackName, "$") && stackName != validatedStackVariables[script] {
							t.Errorf("%s 的 aws cloudformation 指令以變數 %s 指定 stack，無法確認它不是測試 stack，請直接寫出 stack 名稱 (只有驗證過 prod- 前綴、從 stacks 輸入讀出的變數例外)", entry.Name(), stackName)
						}
					}
					for _, token := range command {
						if deployTestTouchesTestStack(token) {
							t.Errorf("%s 的 aws cloudformation 指令指向測試環境 (%s)：合併到 main 不能更新測試 stack", entry.Name(), redactCommand(command))
						}
					}
				}
			}
		})
	}
	if !foundDeployTest {
		t.Errorf("%s 底下沒有 %s，無法確認測試環境部署只由手動觸發", WorkflowsDir, deployTestFile)
	}
}

// TestDeployTestPatternRequiresProdStacks 確認判斷 stacks 輸入格式的規則：只有同時要求 prod- 開頭的 stack 與 prod- 開頭的參數檔才算 (見 stackLinePattern)，
// 允許 test- 的寫法、stack 沒有前綴、參數檔不分環境，或不是合法的正規表示式都不算。
func TestDeployTestPatternRequiresProdStacks(t *testing.T) {
	// patternCase 是一個 stacks 輸入格式的案例。
	type patternCase struct {
		// name 是案例名稱，只用在失敗訊息。
		name string
		// pattern 是要判斷的格式。
		pattern string
		// want 表示預期是否「只接受正式 stack」。
		want bool
	}
	cases := []patternCase{
		{"stackLinePattern", stackLinePattern, true},
		{"stack 允許 prod 或 test", `^((?:prod|test)-[a-z0-9-]+)[|](infra/[A-Za-z0-9._-]+\.yaml)[|](infra/params/(?:prod|test)-[A-Za-z0-9._-]+\.json)[|]([A-Za-z][A-Za-z0-9]*)?$`, false},
		{"stack 沒有前綴", `^([a-z0-9-]+)[|](infra/[A-Za-z0-9._-]+\.yaml)[|](infra/params/prod-[A-Za-z0-9._-]+\.json)[|]([A-Za-z][A-Za-z0-9]*)?$`, false},
		{"參數檔不分環境", `^(prod-[a-z0-9-]+)[|](infra/[A-Za-z0-9._-]+\.yaml)[|](infra/params/[A-Za-z0-9._-]+\.json)[|]([A-Za-z][A-Za-z0-9]*)?$`, false},
		{"什麼都接受", `^.*$`, false},
		{"什麼都不接受", `^$`, false},
		{"不是合法的正規表示式", `^(prod-`, false},
	}
	for _, c := range cases {
		if got := deployTestPatternRequiresProdStacks(c.pattern); got != c.want {
			t.Errorf("案例「%s」：格式只接受正式 stack 的判斷預期 %v，實際是 %v", c.name, c.want, got)
		}
	}

	if got := deployTestFirstReadVariable([]string{"IFS=|", "read", "-r", "-u", "3", "STACK_NAME", "TEMPLATE_FILE"}); got != "STACK_NAME" {
		t.Errorf("read 讀入的第一個變數必須是 STACK_NAME，實際是 %q", got)
	}
	if got := deployTestFirstReadVariable([]string{"read", "-r"}); got != "" {
		t.Errorf("沒有變數時必須回傳空字串，實際是 %q", got)
	}
	if got := deployTestFirstReadVariable([]string{"echo", "STACK_NAME"}); got != "" {
		t.Errorf("不是 read 指令時必須回傳空字串，實際是 %q", got)
	}
}

// TestDeployTestValidatedStackVariables 確認哪些 workflow 可以用變數指定 --stack-name：
// 真正的 reusable workflow (deploy-component.yml) 只有一個可用的變數 $STACK_NAME，而且只限確認 stack 存在與更新 stack 的兩個步驟；
// 三個呼叫端 (backend-cd.yml、backend-go-cd.yml、platform-cd.yml) 與 Deploy Test 沒有例外；
// 合成的 workflow 只有「只以 workflow_call 觸發」、「驗證輸入的格式只接受正式 stack」、「那個步驟真的用格式逐行比對 stacks 輸入，不符就 exit 1」、
// 「變數由 stacks 輸入讀出」四者都成立才有例外：格式放寬成可接受測試 stack、多了 workflow_dispatch 觸發、沒有驗證輸入的步驟，
// 或是只指定格式卻沒有比對、比對不符時不 exit 1 (或比對沒有取反、比對的不是迴圈讀入的那一行、迴圈讀的不是 stacks 輸入、
// 格式被改寫或被引號包住)，都不給例外；不符時呼叫會 exit 1 的函式 (例如 fail_input) 與 || exit 1 的寫法則和直接 exit 1 一樣給例外。
func TestDeployTestValidatedStackVariables(t *testing.T) {
	reusable := deployTestValidatedStackVariables(t, loadWorkflowFile(t, backendDeployWorkflowFile))
	// 每個可用變數的步驟裡，aws cloudformation 的子指令 (deploy 或 describe-stacks)，排序後比對
	var subcommands []string
	for script, variable := range reusable {
		if variable != "$STACK_NAME" {
			t.Errorf("%s 可用來指定 --stack-name 的變數必須是 $STACK_NAME，實際是 %q", backendDeployWorkflowFile, variable)
		}
		for _, command := range findCommands(script, "aws", "cloudformation") {
			if len(command) < 3 {
				t.Errorf("%s 有一行 aws cloudformation 沒有寫子指令：%q", backendDeployWorkflowFile, command)
				continue
			}
			subcommands = append(subcommands, command[2])
		}
	}
	slices.Sort(subcommands)
	if want := []string{"deploy", "describe-stacks"}; len(reusable) != 2 || !slices.Equal(subcommands, want) {
		t.Errorf("%s 可用變數指定 --stack-name 的步驟必須剛好兩個：確認 stack 存在的 (describe-stacks) 與更新 stack 的 (deploy)，實際有 %d 個步驟，子指令是 %q", backendDeployWorkflowFile, len(reusable), subcommands)
	}
	for _, file := range []string{backendCDFile, backendGoCDFile, platformCDFile, deployTestFile} {
		if got := deployTestValidatedStackVariables(t, loadWorkflowFile(t, file)); len(got) != 0 {
			t.Errorf("%s 不是只以 workflow_call 觸發的 reusable workflow，不能有以變數指定 stack 的例外，實際是 %q", file, got)
		}
	}

	// template 是 workflow 的樣板，TRIGGERS 與 VALIDATE 由各案例換成自己的內容。
	const template = `on:
  TRIGGERS
jobs:
  deploy:
    runs-on: ubuntu-latest
    steps:
      - name: Validate inputs
        env:
          STACKS: ${{ inputs.stacks }}
        run: |
          VALIDATE
      - name: Update stacks
        env:
          STACKS: ${{ inputs.stacks }}
        run: |
          while IFS='|' read -r -u 3 STACK_NAME TEMPLATE_FILE PARAMETER_FILE IMAGE_PARAMETER; do
            aws cloudformation deploy --stack-name "$STACK_NAME"
          done 3<<< "$STACKS"
`
	// validateLines 把驗證輸入步驟 run 內容的每一行接起來，並補上 YAML 區塊文字的縮排 (和 template 裡 VALIDATE 那一行對齊)。
	validateLines := func(lines ...string) string {
		return strings.Join(lines, "\n          ")
	}
	// strictAssign 是指定「只接受正式 stack」格式的那一行。
	strictAssign := "STACK_PATTERN='" + stackLinePattern + "'"
	// looseAssign 是指定「也接受測試 stack」格式的那一行。
	looseAssign := "STACK_PATTERN='^((?:prod|test)-[a-z0-9-]+)[|](infra/[A-Za-z0-9._-]+[.]yaml)[|](infra/params/[A-Za-z0-9._-]+[.]json)[|]([A-Za-z]*)?$'"
	// failFunction 是驗證輸入常見的 fail_input 函式：印出原因後 exit 1。
	failFunction := validateLines("fail_input() {", `  echo "::error::$1"`, "  exit 1", "}")
	// loopOpen 是逐行讀入輸入的迴圈開頭，每一圈把一行讀進變數 LINE。
	loopOpen := "while IFS= read -r LINE; do"
	// loopClose 是迴圈結尾，迴圈讀的輸入是 STACKS。
	loopClose := `done <<< "$STACKS"`
	// loop 組出一段驗證輸入的 run 內容：先指定格式 assign，再逐行讀入輸入，迴圈裡是 check 那幾行，迴圈以 closing 結尾。
	loop := func(assign, closing string, check ...string) string {
		lines := append([]string{assign, loopOpen}, check...)
		return validateLines(append(lines, closing)...)
	}
	// guard 是讀入 STACKS 的 loop：迴圈裡是 check 那幾行。
	guard := func(assign string, check ...string) string {
		return loop(assign, loopClose, check...)
	}
	// exitOnMismatch 是標準的檢查寫法：這一行不符合格式就 exit 1。
	exitOnMismatch := []string{`if ! [[ "$LINE" =~ $STACK_PATTERN ]]; then`, `  echo "格式不符"`, `  exit 1`, `fi`}
	// syntheticCase 是一個自組 workflow 的案例。
	type syntheticCase struct {
		// name 是案例名稱，只用在失敗訊息。
		name string
		// triggers 是 on 底下的觸發設定 (已加好縮排)。
		triggers string
		// validate 是驗證輸入步驟的 run 內容。
		validate string
		// want 表示預期是否有例外。
		want bool
	}
	cases := []syntheticCase{
		{"只有 workflow_call、格式只接受正式 stack、比對不符就 exit 1", "workflow_call:", guard(strictAssign, exitOnMismatch...), true},
		{"比對寫成 ${STACK_PATTERN}", "workflow_call:", guard(strictAssign, `if ! [[ "$LINE" =~ ${STACK_PATTERN} ]]; then`, `  exit 1`, `fi`), true},
		{"不符時呼叫會 exit 1 的函式", "workflow_call:", validateLines(failFunction, guard(strictAssign, `if ! [[ "$LINE" =~ $STACK_PATTERN ]]; then`, `  fail_input "格式不符"`, `fi`)), true},
		{"以 || exit 1 擋下不符的行", "workflow_call:", guard(strictAssign, `[[ "$LINE" =~ $STACK_PATTERN ]] || exit 1`), true},
		{"格式放寬到接受測試 stack", "workflow_call:", guard(looseAssign, exitOnMismatch...), false},
		{"沒有驗證輸入的步驟", "workflow_call:", "echo nothing", false},
		{"多了 workflow_dispatch 觸發", "workflow_call:\n  workflow_dispatch:", guard(strictAssign, exitOnMismatch...), false},
		{"只有 workflow_dispatch 觸發", "workflow_dispatch:", guard(strictAssign, exitOnMismatch...), false},
		{"只指定 STACK_PATTERN 卻沒有比對", "workflow_call:", strictAssign, false},
		{"有比對但不符時不 exit 1", "workflow_call:", guard(strictAssign, `if ! [[ "$LINE" =~ $STACK_PATTERN ]]; then`, `  echo "格式不符"`, `fi`), false},
		{"不符時呼叫沒有 exit 1 的函式", "workflow_call:", validateLines("fail_input() {", `  echo "::error::$1"`, "}", guard(strictAssign, `if ! [[ "$LINE" =~ $STACK_PATTERN ]]; then`, `  fail_input "格式不符"`, `fi`)), false},
		{"符合時才 exit 1 (比對沒有取反)", "workflow_call:", guard(strictAssign, `if [[ "$LINE" =~ $STACK_PATTERN ]]; then`, `  exit 1`, `fi`), false},
		{"比對的變數不是迴圈讀入的那一行", "workflow_call:", guard(strictAssign, `if ! [[ "$OTHER" =~ $STACK_PATTERN ]]; then`, `  exit 1`, `fi`), false},
		{"迴圈讀的不是 stacks 輸入", "workflow_call:", loop(strictAssign, `done <<< "$OTHER_INPUT"`, exitOnMismatch...), false},
		{"比對前格式被改寫成寬鬆的格式", "workflow_call:", guard(strictAssign, `STACK_PATTERN='^.*$'`, `if ! [[ "$LINE" =~ $STACK_PATTERN ]]; then`, `  exit 1`, `fi`), false},
		{"格式被引號包住 (變成純文字比對)", "workflow_call:", guard(strictAssign, `if ! [[ "$LINE" =~ "$STACK_PATTERN" ]]; then`, `  exit 1`, `fi`), false},
	}
	for _, c := range cases {
		content := strings.NewReplacer("TRIGGERS", c.triggers, "VALIDATE", c.validate).Replace(template)
		path := filepath.Join(t.TempDir(), "synthetic.yml")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("寫入合成的 workflow 失敗：%v", err)
		}
		workflow, err := contract.LoadWorkflow(path)
		if err != nil {
			t.Fatalf("案例「%s」載入合成的 workflow 失敗：%v", c.name, err)
		}
		got := deployTestValidatedStackVariables(t, workflow)
		if has := len(got) == 1; has != c.want {
			t.Errorf("案例「%s」：預期有例外 = %v，實際可用的變數是 %q", c.name, c.want, got)
		}
	}
}

// spectra-scenario: infrastructure-environments / Deploy a feature branch to the test environment
// TestDeployTestResolvesInputToCommitSHA 確認輸入的分支或 commit 在 build job 解析成完整的 commit SHA，並傳給 deploy job：
// 先 checkout main (取得本 repo 所有的遠端分支與 tag)，再以 git rev-parse 依序嘗試遠端分支、tag、commit 解析 (只看本地，不向 GitHub 另外抓取，
// 解析出的 commit 必須在本 repo 的分支或 tag 上，見 TestDeployTestResolveRejectsCommitsOutsideRepoRefs)，
// SHA 寫成步驟輸出與 job 輸出，輸入的 commit 以 persist-credentials: false 放進獨立資料夾；
// 輸入只經由解析步驟的 env 進入 shell，不出現在任何其他地方。
func TestDeployTestResolvesInputToCommitSHA(t *testing.T) {
	workflow, steps := loadDeployTest(t)
	build := steps["build"]

	resolve := deployTestStepByID(t, build, "build", "resolve")
	if resolve.Env["INPUT_REF"] != deployTestInputExpression {
		t.Errorf("解析步驟必須以 env 傳入 INPUT_REF=%s，實際是 %q", deployTestInputExpression, resolve.Env["INPUT_REF"])
	}
	revParses := findCommands(resolve.Run, "git", "rev-parse", "--verify")
	if len(revParses) == 0 {
		t.Errorf("解析步驟必須以 git rev-parse --verify 把輸入解析成 commit")
	}
	for _, command := range revParses {
		if !slices.ContainsFunc(command, func(token string) bool { return strings.HasSuffix(token, "^{commit}") }) {
			t.Errorf("git rev-parse 必須以 ^{commit} 確認解析出來的是 commit，實際的指令是 %q", command)
		}
	}
	// 依序嘗試遠端分支、tag、commit (完整或縮寫的 SHA 都靠最後一個解析)：順序固定，同名時分支優先於 tag，tag 優先於 SHA
	loops := findCommands(resolve.Run, "for", "CANDIDATE", "in")
	wantCandidates := []string{"refs/remotes/origin/${INPUT_REF}", "refs/tags/${INPUT_REF}", "${INPUT_REF}"}
	if len(loops) != 1 || !slices.Equal(loops[0][3:], wantCandidates) {
		t.Errorf("解析步驟必須以 for CANDIDATE in 依序嘗試 %q，實際的迴圈是 %q", wantCandidates, loops)
	}
	if !strings.Contains(resolve.Run, "[0-9a-f]{40}") {
		t.Errorf("解析步驟必須確認解析出來的是 40 碼的完整 commit SHA")
	}
	if commandIndex(resolve.Run, "exit", "1") < 0 {
		t.Errorf("輸入解析失敗或格式不符時，解析步驟必須 exit 1")
	}
	hasSHAOutput := slices.ContainsFunc(findCommands(resolve.Run, "echo"), func(command []string) bool {
		return slices.Contains(command, "sha=${SHA}")
	})
	if !hasSHAOutput {
		t.Errorf("解析步驟必須把完整的 commit SHA 寫成步驟輸出 sha")
	}
	if got, _ := textAt(mustJob(t, workflow, "build"), "outputs", "sha"); got != deployTestResolvedSHAExpression {
		t.Errorf("build job 的輸出 sha 必須取自解析步驟 (%s)，實際是 %q", deployTestResolvedSHAExpression, got)
	}
	if outputs, has := contract.Lookup(mustJob(t, workflow, "build"), "outputs"); !has || !slices.Equal(mappingKeys(outputs), []string{"sha"}) {
		t.Errorf("build job 只能輸出 sha，實際的輸出是 %q", mappingKeys(outputs))
	}

	checkouts := deployTestCheckouts(build)
	if len(checkouts) != 2 {
		t.Fatalf("build job 必須剛好有兩個 checkout (main 與輸入的 commit)，實際有 %d 個", len(checkouts))
	}
	mainCheckout, candidateCheckout := checkouts[0], checkouts[1]
	if mainCheckout.With["ref"] != "main" || mainCheckout.With["fetch-depth"] != "0" {
		t.Errorf("第一個 checkout 必須取得 main 與完整歷史 (ref: main、fetch-depth: 0)，實際是 ref %q、fetch-depth %q", mainCheckout.With["ref"], mainCheckout.With["fetch-depth"])
	}
	if mainCheckout.Index >= resolve.Index {
		t.Errorf("checkout main 必須在解析輸入之前，解析才找得到分支與 tag")
	}
	if candidateCheckout.With["ref"] != deployTestResolvedSHAExpression {
		t.Errorf("第二個 checkout 必須取解析出來的 commit SHA (%s)，實際是 %q", deployTestResolvedSHAExpression, candidateCheckout.With["ref"])
	}
	if candidateCheckout.With["path"] != deployTestCandidateDirectory {
		t.Errorf("輸入的 commit 必須放進獨立資料夾 %s，實際的 path 是 %q", deployTestCandidateDirectory, candidateCheckout.With["path"])
	}
	if candidateCheckout.Index <= resolve.Index {
		t.Errorf("checkout 輸入的 commit 必須在解析輸入 (第 %d 個步驟) 之後", resolve.Index+1)
	}
	for _, checkout := range checkouts {
		if checkout.With["persist-credentials"] != "false" {
			t.Errorf("build job 的 checkout (第 %d 個步驟) 必須設 persist-credentials: false，實際是 %q", checkout.Index+1, checkout.With["persist-credentials"])
		}
	}

	tag := deployTestStepByID(t, steps["deploy"], "deploy", "tag")
	if tag.Env["COMMIT_SHA"] != deployTestSHAOutput {
		t.Errorf("deploy job 的 COMMIT_SHA 必須取自 build job 的輸出 %s，實際是 %q", deployTestSHAOutput, tag.Env["COMMIT_SHA"])
	}

	// 輸入 (inputs.) 只能出現在解析步驟的 env：整份文件含 inputs. 的文字數量必須等於 env 裡的數量
	var inputTexts []string
	for _, text := range allTexts(workflow.Document) {
		if strings.Contains(text, "inputs.") {
			inputTexts = append(inputTexts, text)
		}
	}
	var envInputTexts []string
	for _, jobName := range deployTestJobs {
		for _, step := range steps[jobName] {
			for _, value := range step.Env {
				if strings.Contains(value, "inputs.") {
					envInputTexts = append(envInputTexts, value)
				}
			}
		}
	}
	if !slices.Equal(envInputTexts, []string{deployTestInputExpression}) {
		t.Errorf("輸入只能由解析步驟以 env 傳入一次 (%s)，實際 env 裡的輸入運算式是 %q", deployTestInputExpression, envInputTexts)
	}
	if len(inputTexts) != len(envInputTexts) {
		t.Errorf("輸入不能出現在 env 以外的地方 (指令、with、if、名稱、輸出)，實際含 inputs. 的文字是 %q", inputTexts)
	}
}

// deployTestForbiddenResolveGit 是解析步驟不能執行的 git 子指令：它們會向遠端另外取得輸入指定的內容，
// 解析步驟只能使用 checkout 已經取得的遠端分支、tag 與 commit。
var deployTestForbiddenResolveGit = []string{"fetch", "pull", "ls-remote"}

// spectra-scenario: infrastructure-environments / Reject a commit that exists only on a fork
//
// TestDeployTestResolveRejectsCommitsOutsideRepoRefs 確認測試環境部署只接受本 repo 分支或 tag 上的 commit：
// GitHub 允許用 SHA 抓取 fork 的 pull request 裡的 commit，若解析步驟以輸入向 GitHub 另外抓取，未經審查的 Go 程式就能被部署，
// 成為能讀取測試用 Anthropic secret 的函式。所以這個測試確認三件事。
// 第一，解析步驟沒有 git fetch、git pull、git ls-remote，也沒有使用 FETCH_HEAD，只看 checkout 已經取得的內容。
// 第二，解析出 SHA 之後，以 git for-each-ref --contains "$SHA" 在 refs/remotes/origin 與 refs/tags 底下找包含它的 ref
// (不含 fork 或 pull request 的 ref)，沒有輸出就印出 ::error:: 並 exit 1，而且這個確認在寫出步驟輸出 sha 之前。
// 第三，解析之前的 checkout 以 fetch-depth: 0 取得 main 與所有遠端分支、tag 的完整歷史，沒有關掉 tag 的抓取。
func TestDeployTestResolveRejectsCommitsOutsideRepoRefs(t *testing.T) {
	_, steps := loadDeployTest(t)
	build := steps["build"]
	resolve := deployTestStepByID(t, build, "build", "resolve")

	// 1. 不以輸入向遠端另外取得內容
	for _, command := range shellCommands(resolve.Run) {
		if command[0] == "git" && len(command) > 1 && slices.Contains(deployTestForbiddenResolveGit, command[1]) {
			t.Errorf("解析步驟不能執行 %q：只能使用 checkout 已經取得的遠端分支、tag 與 commit，不能以輸入向 GitHub 另外抓取 (fork 的 pull request 裡的 commit 可以用 SHA 抓到)", command)
		}
		if slices.ContainsFunc(command, func(token string) bool { return strings.Contains(token, "FETCH_HEAD") }) {
			t.Errorf("解析步驟不能使用 FETCH_HEAD (%q)：它代表剛從遠端抓回來的內容，不能當作要部署的 commit", command)
		}
	}

	// 2. 確認 commit 在本 repo 的分支或 tag 上：for-each-ref 的輸出存進變數，變數是空的就失敗
	reachIndex := commandIndex(resolve.Run, "git", "for-each-ref")
	if reachIndex < 0 {
		t.Fatalf("解析步驟必須以 git for-each-ref --contains 確認 commit 位於本 repo 的分支或 tag 上")
	}
	if n := len(findCommands(resolve.Run, "git", "for-each-ref")); n != 1 {
		t.Fatalf("解析步驟必須剛好有一個 git for-each-ref，實際有 %d 個", n)
	}
	commands := shellCommands(resolve.Run)
	reach := commands[reachIndex]
	contained, hasContains := flagValues(reach, "--contains")
	if !hasContains || len(contained) < 1 || contained[0] != "$SHA" {
		t.Fatalf("git for-each-ref 必須以 --contains \"$SHA\" 找出包含解析出的 commit 的 ref，實際的指令是 %q", reach)
	}
	patterns := contained[1:]
	for _, want := range []string{"refs/remotes/origin", "refs/tags"} {
		if !slices.Contains(patterns, want) {
			t.Errorf("git for-each-ref 必須在 %s 底下找 (本 repo 的分支與 tag)，實際的範圍是 %q", want, patterns)
		}
	}
	for _, pattern := range patterns {
		if pattern != "refs/remotes/origin" && pattern != "refs/tags" {
			t.Errorf("git for-each-ref 只能在 refs/remotes/origin 與 refs/tags 底下找，不能含 %q (fork 或 pull request 的 ref 不算)", pattern)
		}
	}

	// 指令的輸出必須存進變數 (指令前一個指令是 NAME= 的賦值)，之後以 [ -z "$NAME" ] 判斷，沒有輸出就 ::error:: 並 exit 1
	if reachIndex == 0 || len(commands[reachIndex-1]) != 1 || !strings.HasSuffix(commands[reachIndex-1][0], "=") {
		t.Fatalf("git for-each-ref 的輸出必須存進變數 (NAME=$(git for-each-ref ...))，才能判斷有沒有輸出")
	}
	variable := strings.TrimSuffix(commands[reachIndex-1][0], "=")
	checkIndex := commandIndexAfter(resolve.Run, reachIndex, "[", "-z", "$"+variable, "]")
	if checkIndex < 0 {
		t.Fatalf("解析步驟必須在 git for-each-ref 之後以 [ -z \"$%s\" ] 判斷有沒有輸出", variable)
	}
	exitIndex := commandIndexAfter(resolve.Run, checkIndex, "exit", "1")
	if exitIndex < 0 {
		t.Fatalf("沒有輸出 (commit 不在本 repo 的分支或 tag 上) 時，解析步驟必須 exit 1")
	}
	if errorIndex := commandIndexAfter(resolve.Run, checkIndex, "echo"); errorIndex < 0 || errorIndex > exitIndex ||
		!slices.ContainsFunc(commands[errorIndex], func(token string) bool { return strings.HasPrefix(token, "::error::") }) {
		t.Errorf("確認失敗時，解析步驟必須先以 ::error:: 說明原因 (只能部署本 repo 分支或 tag 上的 commit) 再 exit 1")
	}
	// 判斷必須在 SHA 解析出來之後、寫出步驟輸出之前，才擋得住所有解析出來的 commit
	if resolveIndex := commandIndex(resolve.Run, "git", "rev-parse", "--verify"); resolveIndex < 0 || resolveIndex > reachIndex {
		t.Errorf("必須先以 git rev-parse 解析出 SHA (位置 %d)，再確認它位於本 repo 的分支或 tag 上 (位置 %d)", resolveIndex, reachIndex)
	}
	if outputIndex := commandIndex(resolve.Run, "echo", "sha=${SHA}"); outputIndex < 0 || outputIndex < exitIndex {
		t.Errorf("必須先確認 commit 位於本 repo 的分支或 tag 上 (位置 %d) 才能寫出步驟輸出 sha (位置 %d)", exitIndex, outputIndex)
	}

	// 3. 解析之前的 checkout 取得 main 與所有遠端分支、tag 的完整歷史
	checkouts := deployTestCheckouts(build)
	if len(checkouts) == 0 || checkouts[0].Index >= resolve.Index {
		t.Fatalf("解析步驟之前必須先 checkout main")
	}
	mainCheckout := checkouts[0]
	if mainCheckout.With["ref"] != "main" {
		t.Errorf("解析之前的 checkout 必須取 main，實際的 ref 是 %q", mainCheckout.With["ref"])
	}
	if mainCheckout.With["fetch-depth"] != "0" {
		t.Errorf("解析之前的 checkout 必須設 fetch-depth: 0：只有完整歷史才會取得所有遠端分支與 tag，確認 commit 位於它們之上才有依據，實際是 %q", mainCheckout.With["fetch-depth"])
	}
	if value, has := mainCheckout.With["fetch-tags"]; has && value != "true" {
		t.Errorf("解析之前的 checkout 不能關掉 tag 的抓取 (fetch-tags: %s)：tag 也是可以部署的來源", value)
	}
}

// spectra-scenario: infrastructure-environments / Build images without deployment credentials
// TestDeployTestSplitsPermissionsByJob 確認兩個 job 的權限分開：build 只有 contents: read，deploy 只有 id-token: write 與 contents: read；
// build 沒有 environment、secret、variable 與任何 AWS 指令，不呼叫取得 AWS 權限的 action，不用本地 action，
// 所有 checkout 都不保存憑證，而且不把輸入 commit 裡的程式當作指令執行。
func TestDeployTestSplitsPermissionsByJob(t *testing.T) {
	workflow, steps := loadDeployTest(t)
	want := map[string]map[string]string{
		"build":  {"contents": "read"},
		"deploy": {"id-token": "write", "contents": "read"},
	}
	for _, jobName := range deployTestJobs {
		grants, present := permissionsOf(t, mustJob(t, workflow, jobName), jobName)
		if !present {
			t.Errorf("job %s 沒有宣告 permissions，會沿用預設權限", jobName)
			continue
		}
		if !maps.Equal(grants, want[jobName]) {
			t.Errorf("job %s 的 permissions 必須是 %v，實際是 %v", jobName, want[jobName], grants)
		}
		for _, checkout := range deployTestCheckouts(steps[jobName]) {
			if checkout.With["persist-credentials"] != "false" {
				t.Errorf("job %s 的 checkout (第 %d 個步驟) 必須設 persist-credentials: false，實際是 %q", jobName, checkout.Index+1, checkout.With["persist-credentials"])
			}
		}
	}

	build := mustJob(t, workflow, "build")
	if environment := deployTestJobEnvironment(build); environment != "" {
		t.Errorf("build job 不能宣告 environment (%s)：只有 deploy job 使用 test environment", environment)
	}
	for _, text := range allTexts(build) {
		if strings.Contains(text, "secrets.") || strings.Contains(text, "vars.") {
			t.Errorf("build job 不能讀取 secret 或 variable，但出現了 %q", redactDigits(text))
		}
	}
	for _, step := range steps["build"] {
		if strings.HasPrefix(step.Uses, "aws-actions/") {
			t.Errorf("build job 不能呼叫 %s：建置過程不能有 AWS 權限", step.Uses)
		}
		if strings.HasPrefix(step.Uses, "./") {
			t.Errorf("build job 不能呼叫本地 action %s：輸入的 commit 裡的 action 不能在 build job 執行", step.Uses)
		}
		for _, command := range shellCommands(step.Run) {
			if command[0] == "aws" || (len(command) > 1 && command[0] == "docker" && (command[1] == "push" || command[1] == "login")) {
				t.Errorf("build job 不能執行 %q：建置過程不推送映像、不連 AWS", command)
			}
			if deployTestExecutesProgram(command[:1]) || strings.HasPrefix(command[0], deployTestCandidateDirectory+"/") {
				t.Errorf("build job 的步驟 %q 執行了 %q：不能執行輸入 commit 裡的腳本，也不能安裝套件", step.Name, command)
			}
		}
	}
	for _, text := range allTexts(build) {
		if strings.Contains(strings.ToLower(text), "run_attempt") {
			t.Errorf("build job 不能使用 run_attempt (%q)：映像標籤在 deploy job 組成，只重跑 deploy 時才不會得到重複的標籤", text)
		}
	}
}

// spectra-scenario: infrastructure-environments / Build images without deployment credentials
// TestDeployTestBuildJobBuildsAndSavesImages 確認 build job 以輸入的 commit 建置 Go 與 Python 兩個單一 manifest 的 linux/amd64 映像
// (關閉 provenance 與 SBOM、Dockerfile 與建置來源都在獨立資料夾內)，以 docker save 存成同一個檔案後上傳為只保存 1 天的 artifact，
// 且不推送映像。
func TestDeployTestBuildJobBuildsAndSavesImages(t *testing.T) {
	workflow, steps := loadDeployTest(t)
	build := steps["build"]

	if arch, _ := textAt(workflow.Document, "env", "IMAGE_ARCH"); arch != "linux/amd64" {
		t.Errorf("workflow 的 IMAGE_ARCH 必須是 linux/amd64 (Lambda 函式的架構)，實際是 %q", arch)
	}
	if localTag, _ := textAt(workflow.Document, "env", "LOCAL_IMAGE_TAG"); localTag == "" {
		t.Errorf("workflow 必須以 env LOCAL_IMAGE_TAG 指定映像在 build 與 deploy 之間傳遞的本機標籤")
	}

	lastBuildIndex := -1
	for _, image := range deployTestImages {
		t.Run(image.Name, func(t *testing.T) {
			reference := deployTestImageReference(image)
			step, command, found := deployTestFindDockerBuild(build, reference)
			if !found {
				t.Fatalf("build job 必須以 -t \"%s\" 建置 %s 映像", reference, image.Name)
			}
			lastBuildIndex = max(lastBuildIndex, step.Index)

			for _, flag := range []string{"--provenance=false", "--sbom=false"} {
				if !slices.Contains(command, flag) {
					t.Errorf("%s 映像的 docker build 必須帶 %s：Lambda 不接受 manifest list，實際的指令是 %q", image.Name, flag, command)
				}
			}
			if platform, hasPlatform := flagValues(command, "--platform"); !hasPlatform || !slices.Equal(platform, []string{"$IMAGE_ARCH"}) {
				t.Errorf("%s 映像的 docker build 必須以 --platform \"$IMAGE_ARCH\" 指定架構，實際是 %q", image.Name, platform)
			}
			wantFile := deployTestCandidateDirectory + "/" + image.Dockerfile
			wantContext := deployTestCandidateDirectory + "/" + image.Context
			if files, _ := flagValues(command, "-f"); !slices.Equal(files, []string{wantFile, wantContext}) {
				t.Errorf("%s 映像的 docker build 必須以 -f %s 指定 Dockerfile 並以 %s 當建置來源 (都在輸入 commit 的資料夾內)，實際是 %q", image.Name, wantFile, wantContext, files)
			}
			for _, path := range []string{image.Dockerfile, image.Context} {
				fullPath, err := contract.RepoPath(path)
				if err != nil {
					t.Fatalf("找不到 repo 根目錄：%v", err)
				}
				if _, err := os.Stat(fullPath); err != nil {
					t.Errorf("%s 映像使用的路徑 %s 不存在：%v", image.Name, path, err)
				}
			}
		})
	}

	saveStep, ok := findStep(build, func(step stepView) bool {
		return len(findCommands(step.Run, "docker", "save")) > 0
	})
	if !ok || saveStep.Index <= lastBuildIndex {
		t.Fatalf("build job 必須在兩個 docker build 之後以 docker save 存成檔案")
	}
	saveCommand := findCommands(saveStep.Run, "docker", "save")[0]
	for _, image := range deployTestImages {
		if reference := deployTestImageReference(image); !slices.Contains(saveCommand, reference) {
			t.Errorf("docker save 必須包含 %s 映像 (%s)，實際的指令是 %q", image.Name, reference, saveCommand)
		}
	}
	if !strings.Contains(saveStep.Run, "$RUNNER_TEMP/"+deployTestImagesFile) {
		t.Errorf("docker save 必須把映像存成 $RUNNER_TEMP/%s", deployTestImagesFile)
	}

	upload, ok := findStep(build, func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "actions/upload-artifact@")
	})
	if !ok || upload.Index <= saveStep.Index {
		t.Fatalf("build job 必須在 docker save 之後以 actions/upload-artifact 上傳映像檔")
	}
	if upload.With["name"] != deployTestImagesArtifact {
		t.Errorf("映像 artifact 的名稱必須是 %s (deploy job 以同名下載)，實際是 %q", deployTestImagesArtifact, upload.With["name"])
	}
	if wantPath := "${{ runner.temp }}/" + deployTestImagesFile; upload.With["path"] != wantPath {
		t.Errorf("映像 artifact 的 path 必須是 %s，實際是 %q", wantPath, upload.With["path"])
	}
	if upload.With["retention-days"] != "1" {
		t.Errorf("映像 artifact 只在 build 與 deploy 之間傳遞，retention-days 必須是 1，實際是 %q", upload.With["retention-days"])
	}
	for _, step := range build {
		for _, command := range findCommands(step.Run, "docker", "push") {
			t.Errorf("build job 不能推送映像 (%q)：推送只能在 deploy job 進行", command)
		}
	}
}

// spectra-scenario: infrastructure-environments / Build images without deployment credentials
// TestDeployTestDeployJobRunsNoRepositoryCode 確認持有 id-token 的 deploy job 不安裝套件、不執行輸入 commit 的腳本：
// 使用 test environment，只呼叫白名單內的 action，指令裡沒有套件管理工具、語言執行環境、shell 或 ./ 開頭的程式，也不建置映像，
// checkout 的是 main，只載入 build job 建好的映像 (下載同名 artifact 後 docker load)。
func TestDeployTestDeployJobRunsNoRepositoryCode(t *testing.T) {
	workflow, steps := loadDeployTest(t)
	deploy := steps["deploy"]

	if environment := deployTestJobEnvironment(mustJob(t, workflow, "deploy")); environment != deployTestEnvironment {
		t.Errorf("deploy job 必須宣告 environment: %s，實際是 %q", deployTestEnvironment, environment)
	}
	for _, step := range deploy {
		if step.Uses != "" && !slices.ContainsFunc(deployTestAllowedDeployActions, func(prefix string) bool {
			return strings.HasPrefix(step.Uses, prefix)
		}) {
			t.Errorf("deploy job 的步驟 %q 呼叫了 %s，不在允許的 action 清單 %q 內", step.Name, step.Uses, deployTestAllowedDeployActions)
		}
		for _, command := range shellCommands(step.Run) {
			if deployTestExecutesProgram(command) {
				t.Errorf("deploy job 的步驟 %q 執行了 %q：持有 id-token 的 job 不能安裝套件或執行輸入 commit 的腳本", step.Name, command)
			}
			if len(command) > 1 && command[0] == "docker" && strings.HasPrefix(command[1], "build") {
				t.Errorf("deploy job 的步驟 %q 建置映像 (%q)：映像只能在沒有 AWS 權限的 build job 建置", step.Name, command)
			}
		}
	}

	checkouts := deployTestCheckouts(deploy)
	if len(checkouts) != 1 || checkouts[0].Index != 0 {
		t.Fatalf("deploy job 必須只在第一個步驟 checkout (取得 main 的模板與參數檔)，實際有 %d 個 checkout", len(checkouts))
	}
	if checkouts[0].With["ref"] != "main" {
		t.Errorf("deploy job 的 checkout 必須取 main 的模板與參數檔，實際的 ref 是 %q", checkouts[0].With["ref"])
	}

	loadStep, ok := findStep(deploy, func(step stepView) bool {
		return len(findCommands(step.Run, "docker", "load")) > 0
	})
	if !ok {
		t.Fatalf("deploy job 必須以 docker load 載入 build job 建好的映像")
	}
	download, ok := findStep(deploy, func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "actions/download-artifact@")
	})
	if !ok || download.Index >= loadStep.Index {
		t.Fatalf("deploy job 必須先下載 build job 上傳的映像 artifact，再 docker load")
	}
	if download.With["name"] != deployTestImagesArtifact {
		t.Errorf("deploy job 下載的 artifact 必須和 build job 上傳的同名 (%s)，實際是 %q", deployTestImagesArtifact, download.With["name"])
	}
	if wantPath := "${{ runner.temp }}/" + deployTestImagesArtifact; download.With["path"] != wantPath {
		t.Errorf("deploy job 下載 artifact 的 path 必須是 %s，實際是 %q", wantPath, download.With["path"])
	}
	loadCommand := findCommands(loadStep.Run, "docker", "load")[0]
	wantInput := "$RUNNER_TEMP/" + deployTestImagesArtifact + "/" + deployTestImagesFile
	if input, _ := flagValues(loadCommand, "--input"); !slices.Equal(input, []string{wantInput}) {
		t.Errorf("docker load 必須載入下載的映像檔 (--input %s)，實際是 %q", wantInput, input)
	}
	for _, image := range deployTestImages {
		reference := deployTestImageReference(image)
		inspected := slices.ContainsFunc(findCommands(loadStep.Run, "docker", "image", "inspect"), func(command []string) bool {
			return slices.Contains(command, reference)
		})
		if !inspected {
			t.Errorf("載入映像後必須以 docker image inspect 確認 %s 映像 (%s) 存在", image.Name, reference)
		}
	}
}

// TestDeployTestDeployJobDockerCommandsAreAllowlisted 確認持有 id-token 的 deploy job 裡，所有 docker 指令都在白名單內：
// 只能 docker load (載入 build job 建好的映像)、docker image inspect (確認映像存在)、docker tag 與 docker push (推送到測試 ECR)，
// docker login 若有出現也可以；docker run、exec、create、compose 等會執行容器或建置映像的指令一律不行。
// 容器裡的程式能讀到 runner 的 AWS 憑證，所以持有 OIDC 權限的 job 不能執行它們 (比對規則與其他寫法見 requireDockerAllowlist)。
func TestDeployTestDeployJobDockerCommandsAreAllowlisted(t *testing.T) {
	_, steps := loadDeployTest(t)
	requireDockerAllowlist(t, "deploy", steps["deploy"])
}

// TestDeployTestAssumesTestRoleThroughOIDC 確認只有 deploy job 取得 AWS 權限，且是以 OIDC 擔任測試部署角色：
// 角色 ARN 以 AWS_ACCOUNT_ID 組成，遮蔽帳號 ID，沒有任何長期金鑰輸入，
// 並且所有 AWS、docker push 與 ECR 登入都在取得權限之後。
func TestDeployTestAssumesTestRoleThroughOIDC(t *testing.T) {
	workflow, steps := loadDeployTest(t)

	if environment := deployTestJobEnvironment(mustJob(t, workflow, "build")); environment != "" {
		t.Errorf("build job 不能宣告 environment (%s)：只有 deploy job 使用 test environment", environment)
	}

	configureCount := 0
	for _, jobName := range deployTestJobs {
		for _, step := range steps[jobName] {
			if !strings.HasPrefix(step.Uses, "aws-actions/configure-aws-credentials@") {
				continue
			}
			configureCount++
			if jobName != "deploy" {
				t.Errorf("job %s 呼叫了 configure-aws-credentials：只有 deploy job 可以取得 AWS 權限", jobName)
			}
		}
	}
	if configureCount != 1 {
		t.Errorf("整個 workflow 必須剛好呼叫一次 configure-aws-credentials，實際有 %d 次", configureCount)
	}

	configure, ok := findStep(steps["deploy"], func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "aws-actions/configure-aws-credentials@")
	})
	if !ok {
		t.Fatalf("deploy job 必須以 configure-aws-credentials 取得 AWS 權限")
	}
	wantRole := "arn:aws:iam::" + deployTestAccountIDExpression + ":role/" + deployTestDeployRoleName
	if configure.With["role-to-assume"] != wantRole {
		t.Errorf("role-to-assume 必須是 %s，實際是 %q", wantRole, redactDigits(configure.With["role-to-assume"]))
	}
	if configure.With["aws-region"] != deployTestRegionExpression {
		t.Errorf("aws-region 必須是 %s，實際是 %q", deployTestRegionExpression, configure.With["aws-region"])
	}
	if configure.With["mask-aws-account-id"] != "true" {
		t.Errorf("mask-aws-account-id 必須是 true (遮蔽 log 裡的帳號 ID)，實際是 %q", configure.With["mask-aws-account-id"])
	}
	for _, input := range []string{"aws-access-key-id", "aws-secret-access-key", "aws-session-token"} {
		if _, has := configure.With[input]; has {
			t.Errorf("configure-aws-credentials 不能傳入長期金鑰輸入 %s，只能以 OIDC 擔任角色", input)
		}
	}

	for _, step := range steps["deploy"] {
		usesAWS := strings.HasPrefix(step.Uses, "aws-actions/amazon-ecr-login@") ||
			len(findCommands(step.Run, "aws")) > 0 ||
			len(findCommands(step.Run, "docker", "push")) > 0
		if usesAWS && step.Index <= configure.Index {
			t.Errorf("步驟 %q 使用 AWS，必須在 configure-aws-credentials (第 %d 個步驟) 之後", step.Name, configure.Index+1)
		}
	}
}

// TestDeployTestNamesMatchAccountTemplate 確認 workflow 使用的測試部署角色、測試執行角色與兩個測試 ECR repository 名稱，
// 和帳戶基礎模板與它的參數檔定義的一致 (改名時 workflow 會跟著失敗，而不是到部署時才發現)。
func TestDeployTestNamesMatchAccountTemplate(t *testing.T) {
	workflow, steps := loadDeployTest(t)

	templatePath, err := contract.RepoPath("infra", "account-bootstrap.yaml")
	if err != nil {
		t.Fatalf("找不到帳戶基礎模板：%v", err)
	}
	template, err := contract.LoadTemplate(templatePath)
	if err != nil {
		t.Fatalf("載入帳戶基礎模板失敗：%v", err)
	}
	for logicalID, want := range map[string]string{
		"TestDeployRole":    deployTestDeployRoleName,
		"TestExecutionRole": deployTestExecutionRoleName,
	} {
		resource, ok := template.Resources[logicalID]
		if !ok {
			t.Errorf("帳戶基礎模板沒有資源 %s", logicalID)
			continue
		}
		if got, _ := textAt(resource.Properties, "RoleName"); got != want {
			t.Errorf("帳戶基礎模板的 %s 角色名稱是 %q，workflow 使用的是 %q", logicalID, got, want)
		}
	}

	parametersPath, err := contract.RepoPath("infra", "params", "naver-account-bootstrap.json")
	if err != nil {
		t.Fatalf("找不到帳戶基礎模板的參數檔：%v", err)
	}
	parameters, err := contract.LoadParameterFile(parametersPath)
	if err != nil {
		t.Fatalf("讀取帳戶基礎模板的參數檔失敗：%v", err)
	}
	if got := parameters["TestPythonEcrRepositoryName"]; got != deployTestPythonRepository {
		t.Errorf("帳戶基礎模板的測試 Python ECR repository 是 %q，workflow 使用的是 %q", got, deployTestPythonRepository)
	}
	if got := parameters["TestGoEcrRepositoryName"]; got != deployTestGoRepository {
		t.Errorf("帳戶基礎模板的測試 Go ECR repository 是 %q，workflow 使用的是 %q", got, deployTestGoRepository)
	}
	for _, image := range deployTestImages {
		if got, _ := textAt(workflow.Document, "env", image.RepositoryVariable); got != image.Repository {
			t.Errorf("workflow 的 %s 必須是測試 ECR repository %q，實際是 %q", image.RepositoryVariable, image.Repository, got)
		}
	}

	wantRole := "arn:aws:iam::" + deployTestAccountIDExpression + ":role/" + deployTestExecutionRoleName
	for _, deploy := range cloudFormationDeploys(steps["deploy"]) {
		roles, _ := flagValues(deploy.Tokens, "--role-arn")
		if len(roles) != 1 {
			t.Errorf("步驟 %q 的 aws cloudformation deploy 必須剛好有一個 --role-arn，實際是 %q", deploy.Step.Name, redactAll(roles))
			continue
		}
		if got, ok := resolveVariable(roles[0], deploy.Step.Env); !ok || got != wantRole {
			t.Errorf("步驟 %q 的 --role-arn 必須是測試執行角色 %s，實際是 %q", deploy.Step.Name, wantRole, redactDigits(got))
		}
	}
}

// spectra-scenario: infrastructure-environments / Deploy a feature branch to the test environment
// TestDeployTestImageTagsAreUniquePerRun 確認映像標籤是「commit 前 12 碼-run_id-run_attempt」(在 deploy job 組成，
// 同一個 commit 重新部署或同一個 run 重跑都不會得到重複的標籤)，兩個映像各自推送到自己的測試 repository
// (只推送這個唯一標籤，不推 latest)，並把推送後取得的 digest 寫成步驟輸出。
func TestDeployTestImageTagsAreUniquePerRun(t *testing.T) {
	_, steps := loadDeployTest(t)
	deploy := steps["deploy"]

	tag := deployTestStepByID(t, deploy, "deploy", "tag")
	if tag.Env["COMMIT_SHA"] != deployTestSHAOutput {
		t.Errorf("組標籤的步驟必須以 env 傳入 COMMIT_SHA=%s，實際是 %q", deployTestSHAOutput, tag.Env["COMMIT_SHA"])
	}
	if tag.Env["RUN_ID"] != deployTestRunIDExpression {
		t.Errorf("組標籤的步驟必須以 env 傳入 RUN_ID=%s，實際是 %q", deployTestRunIDExpression, tag.Env["RUN_ID"])
	}
	if tag.Env["RUN_ATTEMPT"] != deployTestRunAttemptExpression {
		t.Errorf("組標籤的步驟必須以 env 傳入 RUN_ATTEMPT=%s，實際是 %q", deployTestRunAttemptExpression, tag.Env["RUN_ATTEMPT"])
	}
	if commandIndex(tag.Run, deployTestImageTagAssignment) < 0 {
		t.Errorf("deploy job 必須以 %s 組出映像標籤 (commit 前 12 碼、run_id 與 run_attempt)", deployTestImageTagAssignment)
	}
	hasTagOutput := slices.ContainsFunc(findCommands(tag.Run, "echo"), func(command []string) bool {
		return slices.Contains(command, "image_tag=${IMAGE_TAG}")
	})
	if !hasTagOutput {
		t.Errorf("組標籤的步驟必須把映像標籤寫成步驟輸出 image_tag")
	}

	for _, image := range deployTestImages {
		t.Run(image.Name, func(t *testing.T) {
			push := deployTestStepByID(t, deploy, "deploy", image.PushStepID)
			if push.Index <= tag.Index {
				t.Errorf("推送 %s 映像必須在組出標籤 (第 %d 個步驟) 之後", image.Name, tag.Index+1)
			}
			if push.Env["IMAGE_NAME"] != "${{ env."+image.RepositoryVariable+" }}" {
				t.Errorf("推送步驟的 IMAGE_NAME 必須取自 workflow 的 %s，實際是 %q", image.RepositoryVariable, push.Env["IMAGE_NAME"])
			}
			if push.Env["IMAGE_TAG"] != deployTestTagOutput {
				t.Errorf("推送步驟的 IMAGE_TAG 必須取自組標籤步驟的輸出 %s，實際是 %q", deployTestTagOutput, push.Env["IMAGE_TAG"])
			}
			if wantURI := deployTestRepositoryURI(image.RepositoryVariable); push.Env["REPOSITORY_URI"] != wantURI {
				t.Errorf("推送步驟的 REPOSITORY_URI 必須由帳號 ID、區域與 repository 名稱組成：%s，實際是 %q", wantURI, redactDigits(push.Env["REPOSITORY_URI"]))
			}

			tags := findCommands(push.Run, "docker", "tag")
			wantTag := []string{"docker", "tag", "${IMAGE_NAME}:${LOCAL_IMAGE_TAG}", "${REPOSITORY_URI}:${IMAGE_TAG}"}
			if len(tags) != 1 || !slices.Equal(tags[0], wantTag) {
				t.Errorf("推送步驟必須只 docker tag 一次，把本機映像標成唯一標籤：%q，實際是 %q", wantTag, tags)
			}
			pushes := findCommands(push.Run, "docker", "push")
			wantPush := []string{"docker", "push", "${REPOSITORY_URI}:${IMAGE_TAG}"}
			if len(pushes) != 1 || !slices.Equal(pushes[0], wantPush) {
				t.Errorf("推送步驟必須只推送一個唯一標籤：%q，實際是 %q", wantPush, pushes)
			}
			if strings.Contains(strings.ToLower(push.Run), "latest") {
				t.Errorf("推送步驟不能使用 latest 標籤：測試 repository 的標籤不可變，只能推送唯一標籤")
			}

			lookups := findCommands(push.Run, "aws", "ecr", "describe-images")
			if len(lookups) != 1 {
				t.Fatalf("推送步驟必須在推送後以一次 aws ecr describe-images 取得 digest，實際有 %d 次", len(lookups))
			}
			if names, _ := flagValues(lookups[0], "--repository-name"); !slices.Equal(names, []string{"$IMAGE_NAME"}) {
				t.Errorf("查詢 digest 必須指定這個映像的 repository (--repository-name \"$IMAGE_NAME\")，實際是 %q", names)
			}
			if ids, _ := flagValues(lookups[0], "--image-ids"); !slices.Equal(ids, []string{"imageTag=${IMAGE_TAG}"}) {
				t.Errorf("查詢 digest 必須以映像標籤查詢 (--image-ids \"imageTag=${IMAGE_TAG}\")，實際是 %q", ids)
			}
			tagIndex := commandIndex(push.Run, "docker", "tag")
			pushIndex := commandIndex(push.Run, "docker", "push")
			lookupIndex := commandIndex(push.Run, "aws", "ecr", "describe-images")
			if tagIndex < 0 || pushIndex < 0 || lookupIndex < 0 || tagIndex > pushIndex || pushIndex > lookupIndex {
				t.Errorf("推送步驟必須先 docker tag (位置 %d)、再 docker push (位置 %d)、最後取得 digest (位置 %d)", tagIndex, pushIndex, lookupIndex)
			}
			if !strings.Contains(push.Run, "sha256:[0-9a-f]{64}") {
				t.Errorf("推送步驟必須確認取得的 digest 格式 (sha256: 加 64 位十六進位)")
			}
			hasDigestOutput := slices.ContainsFunc(findCommands(push.Run, "echo"), func(command []string) bool {
				return slices.Contains(command, "digest=${DIGEST}")
			})
			if !hasDigestOutput {
				t.Errorf("推送步驟必須把映像 digest 寫成步驟輸出 digest")
			}
		})
	}
}

// spectra-scenario: infrastructure-environments / Deploy a feature branch to the test environment
// spectra-scenario: infrastructure-environments / Deploy a feature branch to the test environment / Order of the test stack updates
// TestDeployTestUpdatesTestStacksInOrder 確認 deploy job 依序以 aws cloudformation deploy 更新 test-photo-storage、test-photo-resources、
// test-ai-parser 與 test-api-gateway：每次都傳入該 stack 的參數檔 (環境是 test)、CAPABILITY_NAMED_IAM、測試執行角色與
// --no-fail-on-empty-changeset；除參數檔外只傳映像參數 (photo-resources 傳 Python 映像、ai-parser 傳 Go 映像，都以 digest 指定，
// photo-storage 與 API Gateway 不傳)，而且更新發生在映像推送之後；
// photo-storage 在四個之中最先更新 (Python 函式的 stack 會匯入它匯出的儲存桶名稱)。
func TestDeployTestUpdatesTestStacksInOrder(t *testing.T) {
	_, steps := loadDeployTest(t)
	deploys := cloudFormationDeploys(steps["deploy"])
	if len(deploys) != len(deployTestStacks) {
		t.Fatalf("deploy job 必須有 %d 個 aws cloudformation deploy，實際有 %d 個", len(deployTestStacks), len(deploys))
	}
	wantRole := "arn:aws:iam::" + deployTestAccountIDExpression + ":role/" + deployTestExecutionRoleName

	for i, want := range deployTestStacks {
		deploy := deploys[i]
		t.Run(want.Name, func(t *testing.T) {
			if i > 0 && deploys[i-1].Step.Index >= deploy.Step.Index {
				t.Errorf("四個 stack 必須分在四個步驟，並依序更新 (%s 必須在 %s 之後)", want.Name, deployTestStacks[i-1].Name)
			}
			if got, _ := flagValues(deploy.Tokens, "--stack-name"); !slices.Equal(got, []string{want.Name}) {
				t.Errorf("第 %d 個部署的 --stack-name 必須是 %s，實際是 %q", i+1, want.Name, got)
			}
			if got, _ := flagValues(deploy.Tokens, "--template-file"); !slices.Equal(got, []string{want.Template}) {
				t.Errorf("%s 的 --template-file 必須是 %s (main 上的模板)，實際是 %q", want.Name, want.Template, got)
			}
			source, err := parameterSource(deploy)
			if err != nil {
				t.Errorf("%s 的參數檔不符：%v", want.Name, err)
			} else if source != want.ParameterFile {
				t.Errorf("%s 必須傳入參數檔 %s，實際傳入的是 %s", want.Name, want.ParameterFile, source)
			}
			if got, _ := flagValues(deploy.Tokens, "--capabilities"); !slices.Equal(got, []string{"CAPABILITY_NAMED_IAM"}) {
				t.Errorf("%s 的 --capabilities 必須是 CAPABILITY_NAMED_IAM，實際是 %q", want.Name, got)
			}
			roles, _ := flagValues(deploy.Tokens, "--role-arn")
			if len(roles) != 1 {
				t.Errorf("%s 的 aws cloudformation deploy 必須剛好有一個 --role-arn，實際是 %q", want.Name, redactAll(roles))
			} else if got, ok := resolveVariable(roles[0], deploy.Step.Env); !ok || got != wantRole {
				t.Errorf("%s 的 --role-arn 必須是測試執行角色 %s，實際是 %q", want.Name, wantRole, redactDigits(got))
			}
			if !slices.Contains(deploy.Tokens, "--no-fail-on-empty-changeset") {
				t.Errorf("%s 必須帶 --no-fail-on-empty-changeset：同一個 commit 重跑時沒有變更不算失敗", want.Name)
			}
			if slices.Contains(deploy.Tokens, "--s3-bucket") {
				t.Errorf("%s 不能帶 --s3-bucket：部署角色沒有 S3 權限，模板小於 51200 位元組時不需要它", want.Name)
			}

			// 映像參數只能傳給對應的 stack：別的 stack 的映像參數不能出現在這個步驟
			for _, other := range deployTestStacks {
				if other.ImageParameter != "" && other.ImageParameter != want.ImageParameter && strings.Contains(deploy.Step.Run, other.ImageParameter) {
					t.Errorf("%s 不能傳入 %s：它只屬於 %s", want.Name, other.ImageParameter, other.Name)
				}
			}
			if want.ImageParameter == "" {
				if len(findCommands(deploy.Step.Run, "jq")) != 0 {
					t.Errorf("%s 只傳參數檔，不能再以 jq 改寫參數檔", want.Name)
				}
				if _, has := deploy.Step.Env["IMAGE_URI"]; has {
					t.Errorf("%s 不接收映像，步驟不能有 IMAGE_URI", want.Name)
				}
				return
			}

			jqCommands := findCommands(deploy.Step.Run, "jq")
			if len(jqCommands) != 1 || len(jqCommands[0]) < 2 ||
				!strings.Contains(jqCommands[0][1], want.ImageParameter) ||
				!strings.Contains(jqCommands[0][1], "env.IMAGE_URI") ||
				strings.Count(jqCommands[0][1], "ParameterKey") != 1 {
				t.Errorf("%s 必須以 jq 只把 %s 補進參數檔的複本 (值取自 IMAGE_URI)，實際的 jq 指令是 %q", want.Name, want.ImageParameter, jqCommands)
			}
			wantURI := deployTestRepositoryURI(want.RepositoryVariable) + "@" + deployTestDigestOutput(want.PushStepID)
			if deploy.Step.Env["IMAGE_URI"] != wantURI {
				t.Errorf("%s 的映像必須以 digest 指定 (<repository>@<digest>，digest 取自推送步驟的輸出)：%s，實際是 %q", want.Name, wantURI, redactDigits(deploy.Step.Env["IMAGE_URI"]))
			}
			push := deployTestStepByID(t, steps["deploy"], "deploy", want.PushStepID)
			if deploy.Step.Index <= push.Index {
				t.Errorf("更新 %s 必須在推送映像 (第 %d 個步驟) 之後", want.Name, push.Index+1)
			}
		})
	}
}

// TestDeployTestParameterFilesMatchTemplates 確認 workflow 傳入的四個參數檔和它們的模板對得上：
// 參數檔存在、是測試環境 (Environment 是 test)、每個參數都是模板宣告過的參數；
// 映像參數在模板宣告而且不在參數檔裡 (部署時才知道映像)；受保護的參數不在參數檔裡；
// 模板每個沒有預設值的參數，都由參數檔、映像參數或「沿用 stack 前值」的受保護參數提供，不會因缺值讓部署失敗。
func TestDeployTestParameterFilesMatchTemplates(t *testing.T) {
	for _, stack := range deployTestStacks {
		t.Run(stack.Name, func(t *testing.T) {
			parametersPath, err := contract.RepoPath(stack.ParameterFile)
			if err != nil {
				t.Fatalf("找不到參數檔 %s：%v", stack.ParameterFile, err)
			}
			parameters, err := contract.LoadParameterFile(parametersPath)
			if err != nil {
				t.Fatalf("讀取參數檔 %s 失敗：%v", stack.ParameterFile, err)
			}
			templatePath, err := contract.RepoPath(stack.Template)
			if err != nil {
				t.Fatalf("找不到模板 %s：%v", stack.Template, err)
			}
			template, err := contract.LoadTemplate(templatePath)
			if err != nil {
				t.Fatalf("載入模板 %s 失敗：%v", stack.Template, err)
			}

			if parameters["Environment"] != "test" {
				t.Errorf("%s 的 Environment 必須是 test，實際是 %q：測試環境部署不能傳入正式環境的參數檔", stack.ParameterFile, parameters["Environment"])
			}
			for _, name := range slices.Sorted(maps.Keys(parameters)) {
				if _, declared := template.Parameters[name]; !declared {
					t.Errorf("參數檔 %s 的參數 %s 沒有在模板 %s 宣告，CloudFormation 會拒絕這次部署", stack.ParameterFile, name, stack.Template)
				}
			}
			for _, protected := range deployTestProtectedParameters {
				if _, inFile := parameters[protected]; inFile {
					t.Errorf("參數檔 %s 不能含有受保護的參數 %s：它只在本機首次建立 stack 時給定，之後由 stack 沿用前值", stack.ParameterFile, protected)
				}
			}
			if stack.ImageParameter != "" {
				if _, inFile := parameters[stack.ImageParameter]; inFile {
					t.Errorf("參數檔 %s 不能含有 %s：映像位置每次部署都不同，由 workflow 在部署時傳入", stack.ParameterFile, stack.ImageParameter)
				}
				if _, declared := template.Parameters[stack.ImageParameter]; !declared {
					t.Errorf("模板 %s 沒有宣告映像參數 %s", stack.Template, stack.ImageParameter)
				}
			}
			for _, name := range slices.Sorted(maps.Keys(template.Parameters)) {
				if template.Parameters[name].Default != nil {
					continue
				}
				_, inFile := parameters[name]
				if !inFile && name != stack.ImageParameter && !slices.Contains(deployTestProtectedParameters, name) {
					t.Errorf("模板 %s 的參數 %s 沒有預設值，但參數檔、映像參數與受保護參數都沒有提供它，部署會失敗", stack.Template, name)
				}
			}
		})
	}
}

// TestDeployTestKeepsProtectedValuesOut 確認 workflow 的任何地方都不提到受保護的參數 (Anthropic secret ARN、測試網頁來源與測試 bucket 名稱)：
// 它們不放進 GitHub 或 repo，部署時不傳入，由 aws cloudformation deploy 沿用 stack 既有的值。
func TestDeployTestKeepsProtectedValuesOut(t *testing.T) {
	workflow := loadWorkflowFile(t, deployTestFile)
	for _, text := range allTexts(workflow.Document) {
		for _, name := range deployTestProtectedParameters {
			if strings.Contains(text, name) {
				t.Errorf("workflow 不能提到受保護的參數 %s (出現在 %q)：部署時不傳入，沿用 stack 前值", name, redactDigits(text))
			}
		}
	}
}

// spectra-scenario: infrastructure-environments / Deploy a feature branch to the test environment
// spectra-scenario: infrastructure-environments / Deploy a feature branch to the test environment / Order of the test stack updates
// TestDeployTestDoesNotReadTestAPIID 確認測試 API 的識別值與網址不經過 workflow：
// 整份 workflow 沒有任何和 API ID、API Gateway 或 stack 輸出有關的文字，aws 指令只有更新 stack、讀取 stack 狀態與讀取映像 digest，
// 讀取 stack 狀態時只查 StackStatus，步驟輸出只由 deployTestOutputSteps 列出的步驟、以唯一允許的 echo 寫法寫入 commit SHA、映像標籤與映像 digest
// (任何其他出現 GITHUB_OUTPUT 的寫法都判定失敗)，job 輸出只有 commit SHA，沒有寫入 GITHUB_ENV；
// 執行摘要是最後一個步驟，只寫 commit SHA、兩個映像的 digest 與四個 stack 的狀態 (依更新的順序列出 test-photo-storage、test-photo-resources、test-ai-parser、test-api-gateway)。
func TestDeployTestDoesNotReadTestAPIID(t *testing.T) {
	workflow, steps := loadDeployTest(t)

	for _, text := range allTexts(workflow.Document) {
		lowered := strings.ToLower(text)
		for _, fragment := range deployTestAPIIDFragments {
			if strings.Contains(lowered, fragment) {
				t.Errorf("workflow 不能出現 %q (%q)：測試 API 的識別值與網址不能經過 workflow", fragment, redactDigits(text))
			}
		}
		if deployTestCapitalOutputs.MatchString(text) {
			t.Errorf("workflow 不能讀取 CloudFormation 的輸出 (Outputs)，但出現了 %q", redactDigits(text))
		}
	}

	describeCount := 0
	for _, jobName := range deployTestJobs {
		for _, step := range steps[jobName] {
			if strings.Contains(step.Run, "GITHUB_ENV") {
				t.Errorf("job %s 的步驟 %q 寫入 GITHUB_ENV：不能把值放進後續步驟的環境變數", jobName, step.Name)
			}
			for _, command := range shellCommands(step.Run) {
				if command[0] == "aws" {
					subcommand := ""
					if len(command) >= 3 {
						subcommand = command[1] + " " + command[2]
					}
					if !slices.Contains(deployTestAllowedAWSCommands, subcommand) {
						t.Errorf("job %s 的步驟 %q 執行了 %q：workflow 只能使用 %q", jobName, step.Name, command, deployTestAllowedAWSCommands)
					}
					if subcommand == "cloudformation describe-stacks" {
						describeCount++
						if query, found := flagValues(command, "--query"); !found || !slices.Equal(query, []string{deployTestDescribeStacksQuery}) {
							t.Errorf("讀取 stack 狀態只能查 %s (--query)，實際是 %q", deployTestDescribeStacksQuery, query)
						}
					}
				}
			}
		}
	}

	// 步驟輸出：只有白名單內的步驟 (deployTestOutputSteps) 能寫入，而且每一處寫入都必須是
	// echo "<該步驟允許的名稱>=<值>" >> "$GITHUB_OUTPUT"；其他任何出現 GITHUB_OUTPUT 的寫法 (>> 後面沒有空白、printf、
	// { ...; } 區塊、tee -a、${GITHUB_OUTPUT}、經由變數轉手等) 一律失敗，不會被略過
	for _, jobName := range deployTestJobs {
		requireGitHubOutputAllowlist(t, jobName, steps[jobName], deployTestOutputSteps[jobName])
	}
	// GITHUB_OUTPUT 只能出現在步驟的 run 裡：出現在 env、with 或其他欄位時，就可能被轉手後寫入，所以整份文件裡含它的文字數量，
	// 必須等於 run 裡含它的步驟數量
	documentMentions := 0
	for _, text := range allTexts(workflow.Document) {
		if strings.Contains(text, "GITHUB_OUTPUT") {
			documentMentions++
		}
	}
	runMentions := 0
	for _, jobName := range deployTestJobs {
		for _, step := range steps[jobName] {
			if strings.Contains(step.Run, "GITHUB_OUTPUT") {
				runMentions++
			}
		}
	}
	if documentMentions != runMentions {
		t.Errorf("GITHUB_OUTPUT 只能出現在步驟的 run 裡 (共 %d 個步驟)，整份 workflow 卻有 %d 處文字含有它", runMentions, documentMentions)
	}

	if describeCount != 2 {
		t.Errorf("workflow 必須剛好有兩個 aws cloudformation describe-stacks (部署前確認四個測試 stack 存在、執行摘要讀取 stack 狀態)，實際有 %d 個", describeCount)
	}
	if outputs, has := contract.Lookup(mustJob(t, workflow, "deploy"), "outputs"); has {
		t.Errorf("deploy job 不能有 job 輸出，實際的輸出是 %q", mappingKeys(outputs))
	}

	deploy := steps["deploy"]
	// 先確認 deploy job 有步驟，才能取最後一個；沒有步驟時直接給可讀的訊息，不讓測試因索引超出範圍而 panic
	if len(deploy) == 0 {
		t.Fatalf("deploy job 沒有任何步驟：最後一個步驟必須寫入執行摘要 (GITHUB_STEP_SUMMARY)")
	}
	summary := deploy[len(deploy)-1]
	for _, step := range deploy {
		if step.Index != summary.Index && strings.Contains(step.Run, "GITHUB_STEP_SUMMARY") {
			t.Errorf("步驟 %q 寫入執行摘要：摘要只能由最後一個步驟寫入", step.Name)
		}
	}
	if !strings.Contains(summary.Run, "GITHUB_STEP_SUMMARY") {
		t.Fatalf("deploy job 的最後一個步驟必須寫入執行摘要 (GITHUB_STEP_SUMMARY)")
	}
	wantEnv := map[string]string{
		"COMMIT_SHA":    deployTestSHAOutput,
		"PYTHON_DIGEST": deployTestDigestOutput("push_python"),
		"GO_DIGEST":     deployTestDigestOutput("push_go"),
	}
	if !maps.Equal(summary.Env, wantEnv) {
		t.Errorf("執行摘要只能取得 commit SHA 與兩個映像的 digest，env 必須是 %v，實際是 %v", wantEnv, summary.Env)
	}
	for _, name := range slices.Sorted(maps.Keys(wantEnv)) {
		if !strings.Contains(summary.Run, "${"+name+"}") {
			t.Errorf("執行摘要必須寫出 %s", name)
		}
	}
	if !strings.Contains(summary.Run, "${STATUS}") {
		t.Errorf("執行摘要必須寫出每個 stack 的狀態")
	}

	stackNames := make([]string, 0, len(deployTestStacks))
	for _, stack := range deployTestStacks {
		stackNames = append(stackNames, stack.Name)
	}
	loops := findCommands(summary.Run, "for")
	if len(loops) != 1 || len(loops[0]) < 4 || !slices.Equal(loops[0][3:], stackNames) {
		t.Errorf("執行摘要必須依序讀取 %q 的狀態 (for ... in 清單)，實際的迴圈是 %q", stackNames, loops)
	}
	describes := findCommands(summary.Run, "aws", "cloudformation", "describe-stacks")
	if len(describes) != 1 {
		t.Fatalf("執行摘要必須剛好有一個 aws cloudformation describe-stacks，實際有 %d 個", len(describes))
	}
	if names, _ := flagValues(describes[0], "--stack-name"); !slices.Equal(names, []string{"$STACK"}) {
		t.Errorf("執行摘要必須對迴圈變數指定 stack (--stack-name \"$STACK\")，實際是 %q", names)
	}
}

// TestDeployTestSecretsAndVariablesAreScoped 確認 secret 與 variable 的讀取範圍：
// AWS_ACCOUNT_ID 與 AWS_REGION 只有 deploy job 讀取 (它們是 test environment 的值，其他 job 讀不到)，build job 什麼都不讀；
// workflow 與 job 層級的 env 不含 secret 或 variable，舊版讀取的長期金鑰名稱不再出現。
func TestDeployTestSecretsAndVariablesAreScoped(t *testing.T) {
	workflow := loadWorkflowFile(t, deployTestFile)
	wantSecrets := map[string][]string{"build": {}, "deploy": {"AWS_ACCOUNT_ID"}}
	wantVariables := map[string][]string{"build": {}, "deploy": {"AWS_REGION"}}

	for _, jobName := range deployTestJobs {
		job := mustJob(t, workflow, jobName)
		texts := allTexts(job)
		for _, name := range referencedNames(secretReference, texts) {
			if !slices.Contains(wantSecrets[jobName], name) {
				t.Errorf("job %s 不能讀取 secret %s，它只能讀取 %q", jobName, name, wantSecrets[jobName])
			}
		}
		for _, name := range referencedNames(varReference, texts) {
			if !slices.Contains(wantVariables[jobName], name) {
				t.Errorf("job %s 不能讀取 variable %s，它只能讀取 %q", jobName, name, wantVariables[jobName])
			}
		}
		envNode, _ := contract.Lookup(job, "env")
		for _, text := range allTexts(envNode) {
			if strings.Contains(text, "secrets.") || strings.Contains(text, "vars.") {
				t.Errorf("job %s 的 job 層級 env 不能放 secret 或 variable (%q)：只在需要的步驟傳入", jobName, redactDigits(text))
			}
		}
	}
	if names := referencedNames(secretReference, allTexts(mustJob(t, workflow, "deploy"))); !slices.Equal(names, []string{"AWS_ACCOUNT_ID"}) {
		t.Errorf("deploy job 必須以 secret AWS_ACCOUNT_ID 組成角色與 ECR 位址，實際讀取的 secret 是 %q", names)
	}

	workflowEnv, _ := contract.Lookup(workflow.Document, "env")
	for _, text := range allTexts(workflowEnv) {
		if strings.Contains(text, "secrets.") || strings.Contains(text, "vars.") {
			t.Errorf("workflow 層級的 env 不能讀取 secret 或 variable (%q)", redactDigits(text))
		}
	}
	for _, text := range allTexts(workflow.Document) {
		for _, name := range deployTestLegacyNames {
			if strings.Contains(text, name) {
				t.Errorf("workflow 不能出現長期金鑰名稱 %s (出現在 %q)", name, redactDigits(text))
			}
		}
	}
}

// TestDeployTestKeepsAccountIdentifiersOut 確認 workflow 不寫入帳號 ID：
// 沒有 12 位數字，IAM ARN 的帳號欄位一律是 secrets.AWS_ACCOUNT_ID 的運算式。
func TestDeployTestKeepsAccountIdentifiersOut(t *testing.T) {
	workflow := loadWorkflowFile(t, deployTestFile)
	for _, text := range allTexts(workflow.Document) {
		if deployTestAccountIDDigits.MatchString(text) {
			t.Errorf("workflow 不能出現 12 位數字 (可能是帳號 ID，以下內容已遮蔽連續數字，以免公開的 CI log 洩漏)：%q", redactDigits(text))
		}
		for _, match := range deployTestIAMARNAccount.FindAllStringSubmatch(text, -1) {
			if match[1] != deployTestAccountIDExpression {
				t.Errorf("IAM ARN 的帳號欄位必須是 %s，實際是 %q (出現在 %q；連續數字已遮蔽，以免公開的 CI log 洩漏)", deployTestAccountIDExpression, redactDigits(match[1]), redactDigits(text))
			}
		}
	}
}

// TestDeployTestShellScriptsDoNotExpandExpressions 確認所有 run 都不直接展開 ${{ }}：
// 運算式的值 (尤其是操作者輸入的分支或 commit) 一律先以 env 傳入，再用 shell 變數取用，避免輸入內容被當成指令執行。
func TestDeployTestShellScriptsDoNotExpandExpressions(t *testing.T) {
	_, steps := loadDeployTest(t)
	for _, jobName := range deployTestJobs {
		for _, step := range steps[jobName] {
			if strings.Contains(step.Run, "${{") {
				t.Errorf("job %s 的步驟 %q 在 run 裡直接展開了 ${{ }}，請改以 env 傳入", jobName, step.Name)
			}
		}
	}
}

// TestDeployTestFailuresStopTheRun 確認任何一個步驟失敗都會讓 workflow 失敗：
// job 與步驟都沒有 continue-on-error，指令也沒有以 || true 之類的寫法吞掉失敗，
// 所以輸入解析、映像建置、推送或任何一個 stack 更新失敗時，後面的步驟都不會執行。
func TestDeployTestFailuresStopTheRun(t *testing.T) {
	workflow, steps := loadDeployTest(t)
	for _, jobName := range deployTestJobs {
		if value, has := textAt(mustJob(t, workflow, jobName), "continue-on-error"); has {
			t.Errorf("job %s 設了 continue-on-error (%s)：失敗必須讓 workflow 失敗", jobName, value)
		}
		for _, step := range steps[jobName] {
			if step.ContinueOnError != "" {
				t.Errorf("job %s 的步驟 %q 設了 continue-on-error (%s)：失敗必須讓 workflow 失敗", jobName, step.Name, step.ContinueOnError)
			}
			if commandIndex(step.Run, "true") >= 0 || commandIndex(step.Run, ":") >= 0 {
				t.Errorf("job %s 的步驟 %q 以 || true 之類的寫法吞掉失敗：失敗時不能繼續", jobName, step.Name)
			}
		}
	}
}
