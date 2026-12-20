//go:build unix

package workflows

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// 這個檔案的測試會真的執行 deploy-component.yml 驗證輸入步驟 (Validate inputs) 的 run 腳本，確認三個映像輸入「都填或都不填」的規則實際成立。
//
// 為什麼要執行：TestDeployComponentWorkflowRequiresAllOrNoImageInputs 讀的是腳本的「文字」，只能確認有 for 迴圈、有把 IMAGE_INPUT_COUNT 設成 0、有 -n 判斷，
// 看不出「判斷成立時真的有累加」。累加那一行 (IMAGE_INPUT_COUNT=$((IMAGE_INPUT_COUNT + 1))) 被改成不做事時，文字檢查仍然全部通過，
// 但填寫的數量永遠是 0：有映像的兩條後端發版線會被當成沒有映像，要等到後面檢查 stacks 時才因為「沒有映像卻有 stack 接收映像」失敗，
// 只填一部分的設定錯誤則會直接放行。所以這裡實際在暫存目錄執行腳本，看結束碼與輸出。
//
// 做法 (和 skip_steps_behavior_test.go 一樣，用同一個 runCommand 與 isolatedEnv)：
//   - 從 deploy-component.yml 的 build job 依步驟名稱取出 run 腳本，寫成檔案，以 GitHub 對 shell: bash 使用的 bash --noprofile --norc -eo pipefail 執行；
//   - 在暫存目錄建立腳本會檢查的檔案 (版號檔、Dockerfile、建置目錄、stack 的模板與參數檔)，腳本以它當工作目錄，不會碰到真正的 repo；
//   - 這個步驟需要的環境變數有兩個來源：步驟自己的 env，以及 workflow 層級的 env (三個映像輸入 DOCKERFILE_PATH、BUILD_CONTEXT、IMAGE_NAME 在這裡，
//     沒有映像時是空字串)。${{ }} 運算式只有 GitHub 會展開，所以測試直接給定值；步驟的 env 鍵必須和 workflow 宣告的剛好相同，
//     之後有人替步驟新增環境變數時，測試會立刻失敗，不會拿缺值的環境變數跑過；
//   - 環境變數不整份繼承 (見 isolatedEnv)，這個腳本只用 bash 內建的指令，不需要其他外部程式，也不需要 git 與網路，找不到 bash 時以 t.Skip 寫出原因。
//
// 斷言只看結束碼與兩句關鍵的話 (「三個都填或三個都不填」與「目前只填了 N 個」)，不比對整句措辭。
//
// 同一個步驟還有映像來源 (輸入 image_source_paths) 與部署內容 (輸出 deploy_content_paths) 的規則，也在這裡執行腳本檢查：
//   - 步驟要寫入 GITHUB_OUTPUT：測試給腳本一個暫存檔當 GITHUB_OUTPUT (GitHub 的 runner 也是這樣做)，執行完再讀出來，依 GitHub 的格式解析 (見 parseGitHubOutput)，
//     多行的值是 名稱<<分隔字串、每行一個值、單獨一行的分隔字串；
//   - 映像來源不符規定的各種寫法 (有映像時缺少、沒有映像時有值、路徑不在建置目錄底下、含 ..、只有排除行等) 都要失敗，
//     斷言只看結束碼、剛好一行 ::error::，與那一行寫出輸入名稱 image_source_paths；
//   - 三條發版線 (Backend CD、Backend Go CD、Platform CD) 實際傳入的設定要通過，輸出的 deploy_content_paths 依序剛好是 design 表格列出的路徑：
//     先是 stacks 每一行的模板與參數檔，再接 image_source_paths 的每一行。

const (
	// validateInputsStepName 是 deploy-component.yml 的 build job 裡驗證輸入的步驟名稱。
	validateInputsStepName = "Validate inputs"
	// validateInputsJob 是驗證輸入的步驟所在的 job 名稱。
	validateInputsJob = "build"
	// validateErrorCommand 是 error 命令的名稱：fail_input 印出的 ::error::訊息，GitHub 會顯示成錯誤。
	validateErrorCommand = "error"

	// imageInputsRule 是只填一部分映像輸入時，失敗訊息裡一定要有的句子，說明規則是什麼。
	imageInputsRule = "三個都填或三個都不填"

	// dockerfileEnvName 是 Dockerfile 路徑 (輸入 dockerfile_path) 在腳本裡的環境變數名稱，宣告在 workflow 層級的 env。
	dockerfileEnvName = "DOCKERFILE_PATH"
	// buildContextEnvName 是建置目錄 (輸入 build_context) 在腳本裡的環境變數名稱，宣告在 workflow 層級的 env。
	buildContextEnvName = "BUILD_CONTEXT"
	// imageNameEnvName 是映像名稱 (輸入 ecr_repository) 在腳本裡的環境變數名稱，宣告在 workflow 層級的 env。
	imageNameEnvName = "IMAGE_NAME"

	// imageSourcePathsEnvName 是映像來源 (輸入 image_source_paths) 在腳本裡的環境變數名稱，宣告在驗證輸入步驟自己的 env (沒有映像時是空字串)。
	imageSourcePathsEnvName = "IMAGE_SOURCE_PATHS"
	// imageSourcePathsName 是輸入 image_source_paths 的名稱：映像來源不符規定時，失敗訊息一定要寫出它，讀的人才知道是哪個輸入有問題。
	imageSourcePathsName = "image_source_paths"
	// githubOutputEnvName 是 GitHub 的 runner 給每個步驟的環境變數：它的值是一個檔案的路徑，步驟把輸出寫進這個檔案。
	githubOutputEnvName = "GITHUB_OUTPUT"
	// deployContentPathsOutput 是驗證輸入的步驟寫進 GITHUB_OUTPUT 的輸出名稱：部署內容，多行，每行一個 git pathspec。
	deployContentPathsOutput = "deploy_content_paths"

	// validDockerfile 是合法的 Dockerfile 路徑：符合路徑格式，而且 validateInputsFiles 會在暫存目錄建立這個檔案。
	validDockerfile = "apps/example/Dockerfile"
	// validBuildContext 是合法的建置目錄：符合路徑格式，而且是 validateInputsFiles 裡檔案所在的目錄，所以暫存目錄裡真的有這個目錄。
	validBuildContext = "apps/example"
	// validImageName 是合法的映像名稱 (ECR repository 名稱)：小寫英數字開頭，只含小寫英數字、底線與連字號。
	validImageName = "example-image"
	// validImageSourcePaths 是合法的映像來源：建置目錄底下的 Dockerfile 與 src 目錄，兩行 (有映像時必填)。
	validImageSourcePaths = validBuildContext + "/Dockerfile\n" + validBuildContext + "/src"
)

// validateInputsFiles 是暫存目錄裡要建立的檔案 (路徑以 / 分隔、從工作目錄起算 -> 內容)：
// 驗證輸入的步驟會檢查這些檔案存在，只有內容不重要，所以都寫最簡單的內容。
var validateInputsFiles = map[string]string{
	// 版號檔：步驟 env 的 VERSION_FILE 指到它，純文字版號檔的第一行是版號
	"apps/example/VERSION": "1.0.0\n",
	// Dockerfile：有映像時 DOCKERFILE_PATH 指到它，必須是檔案
	validDockerfile: "FROM scratch\n",
	// stack 的模板：stacks 輸入的第二欄指到它
	"infra/example.yaml": "Resources: {}\n",
	// stack 的參數檔：stacks 輸入的第三欄指到它
	"infra/params/prod-example.json": "{}\n",
}

// validateInputsStacks 是一種 stacks 輸入的寫法 (只有一個 stack，模板與參數檔都是 validateInputsFiles 建立的檔案)。
type validateInputsStacks struct {
	// name 是子測試名稱，說明這個 stack 有沒有接收映像。
	name string
	// stacks 是步驟 env 的 STACKS 內容。
	stacks string
}

var (
	// stacksWithImage 是有一個 stack 接收映像參數 (最後一欄寫了參數名稱 ExampleImageUri)：有映像時合法的 stacks。
	stacksWithImage = validateInputsStacks{"stacks_with_image_parameter", "prod-example|infra/example.yaml|infra/params/prod-example.json|ExampleImageUri"}
	// stacksWithoutImage 是沒有任何 stack 接收映像參數 (最後一欄留空，行尾仍保留 |)：沒有映像時合法的 stacks。
	stacksWithoutImage = validateInputsStacks{"stacks_without_image_parameter", "prod-example|infra/example.yaml|infra/params/prod-example.json|"}
)

// validateInputsStepEnv 回傳驗證輸入的步驟自己宣告的 env 該給的值 (環境變數名稱 -> 值)：每個輸入都是合法的值，只有 STACKS 由 stacks 決定。
// 鍵必須和 workflow 步驟宣告的 env 剛好相同，由測試檢查。三個映像輸入不在這裡 (它們宣告在 workflow 層級的 env)，由測試依各個案例另外加上。
func validateInputsStepEnv(stacks string) map[string]string {
	return map[string]string{
		// 元件名稱：英文字母開頭，只含英文字母、數字與空白
		"COMPONENT_NAME": "Example",
		// 版號檔路徑：指到 validateInputsFiles 建立的版號檔
		"VERSION_FILE": "apps/example/VERSION",
		// 版號檔的讀取方式：只能是 pyproject 或 plain-text
		"VERSION_FORMAT": "plain-text",
		// tag 前綴：小寫英文字母開頭、連字號分隔、以 -v 結尾
		"TAG_PREFIX": "example-v",
		// AWS 區域：只比對格式，不會連線
		"REGION": "ap-northeast-1",
		// stack 清單：由呼叫端決定要不要有 stack 接收映像
		"STACKS": stacks,
		// Release Notes 涵蓋的路徑：至少要有一行合法的路徑
		"RELEASE_NOTES_PATHS": "apps/example\n",
		// tag 已存在時的處理：只能是 fail 或 skip
		"ON_TAG_EXISTS": "fail",
		// 略過時要檢查的路徑：選填，可以是空字串
		"SKIP_NOTICE_PATHS": "",
		// 映像來源：沒有映像時必須是空字串，有映像時必填；預設是空字串 (沒有映像)，有映像的案例由測試另外給定
		"IMAGE_SOURCE_PATHS": "",
	}
}

// writeValidateInputsFiles 在 dir 底下建立 validateInputsFiles 列出的檔案，再加上 extra 的檔案 (路徑相同時以 extra 為準；extra 可以是 nil)，需要的子目錄一併建立。
func writeValidateInputsFiles(t *testing.T, dir string, extra map[string]string) {
	t.Helper()
	files := maps.Clone(validateInputsFiles)
	maps.Copy(files, extra)
	for _, path := range slices.Sorted(maps.Keys(files)) {
		// 路徑有些取自呼叫端 workflow 的輸入 (例如 version_file、dockerfile_path)，寫檔前先確認它留在暫存目錄 dir 底下：
		// 往上層移動 (..)、絕對路徑或空字串都直接讓測試失敗，不建立也不覆寫 dir 以外的任何檔案
		if !filepath.IsLocal(filepath.FromSlash(path)) {
			t.Fatalf("測試要建立的檔案 %q 不在暫存目錄底下 (不能是空字串、絕對路徑或往上層移動)，不建立這個檔案", path)
		}
		full := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("建立 %s 的目錄失敗：%v", path, err)
		}
		if err := os.WriteFile(full, []byte(files[path]), 0o644); err != nil {
			t.Fatalf("寫出 %s 失敗：%v", path, err)
		}
	}
}

// runValidateInputs 在全新的暫存目錄裡執行驗證輸入步驟的 run 腳本，env 是這次執行的步驟與 workflow 層級環境變數 (名稱 -> 值)，回傳結束碼與輸出。
// 只看結束碼與輸出的測試用它；要看步驟寫進 GITHUB_OUTPUT 的輸出，或需要額外的檔案時，改用 runValidateInputsWithOutput。
func runValidateInputs(t *testing.T, bash, script string, env map[string]string) scriptResult {
	t.Helper()
	result, _ := runValidateInputsWithOutput(t, bash, script, env, nil)
	return result
}

// runValidateInputsWithOutput 在全新的暫存目錄裡執行驗證輸入步驟的 run 腳本，env 是這次執行的步驟與 workflow 層級環境變數 (名稱 -> 值)，
// extraFiles 是暫存目錄的工作目錄裡除了 validateInputsFiles 之外要多建立的檔案 (路徑以 / 分隔、從工作目錄起算 -> 內容，可以是 nil)；
// 回傳結束碼與輸出，以及步驟寫進 GITHUB_OUTPUT 的原始內容 (沒有寫入時是空字串；要讀出各個輸出的值用 parseGitHubOutput)。
// 暫存目錄裡有 root/work (腳本的工作目錄，有 validateInputsFiles 與 extraFiles 的檔案)、root/home (HOME)、root/github_output (GITHUB_OUTPUT 指到的檔案，一開始是空的)
// 與 root/step.sh (腳本檔，放在工作目錄之外)。
// bash 無法啟動、腳本逾時、結束後留下的子行程一直佔住輸出管線，或輸出超過上限 (輸出被截斷，不能斷言) (見 runCommand) 時，讓測試立刻失敗。
func runValidateInputsWithOutput(t *testing.T, bash, script string, env map[string]string, extraFiles map[string]string) (scriptResult, string) {
	t.Helper()
	root := t.TempDir()
	work, home := filepath.Join(root, "work"), filepath.Join(root, "home")
	for _, dir := range []string{work, home} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatalf("建立 %s 失敗：%v", dir, err)
		}
	}
	writeValidateInputsFiles(t, work, extraFiles)

	scriptPath := filepath.Join(root, "step.sh")
	if err := os.WriteFile(scriptPath, []byte(script), 0o600); err != nil {
		t.Fatalf("寫出步驟腳本失敗：%v", err)
	}
	// outputPath 是 GITHUB_OUTPUT 指到的檔案：和 GitHub 的 runner 一樣，在步驟開始之前就先建立一個空檔案
	outputPath := filepath.Join(root, "github_output")
	if err := os.WriteFile(outputPath, nil, 0o600); err != nil {
		t.Fatalf("建立 GITHUB_OUTPUT 的檔案失敗：%v", err)
	}
	// scriptEnv 是這次執行腳本的完整環境變數：隔離的基本環境、GITHUB_OUTPUT，加上步驟與 workflow 層級的變數
	scriptEnv := append(isolatedEnv(root, home), githubOutputEnvName+"="+outputPath)
	for _, name := range slices.Sorted(maps.Keys(env)) {
		scriptEnv = append(scriptEnv, name+"="+env[name])
	}
	output, err := runCommand(t.Context(), defaultCommandLimits, work, scriptEnv, bash, "--noprofile", "--norc", "-eo", "pipefail", scriptPath)
	if err != nil {
		t.Fatalf("執行 %s 來跑步驟 %q 失敗：%v\n標準輸出：%s\n標準錯誤：%s", bash, validateInputsStepName, err, output.Stdout, output.Stderr)
	}
	written, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatalf("讀取 GITHUB_OUTPUT 的檔案失敗：%v", err)
	}
	return scriptResult{ExitCode: output.ExitCode, Stdout: splitLines(output.Stdout), Stderr: output.Stderr}, string(written)
}

// parseGitHubOutput 把步驟寫進 GITHUB_OUTPUT 的內容解析成「輸出名稱 -> 值」，格式和 GitHub 的 runner 讀取的相同：
//   - 一行 名稱=值：單行的值；
//   - 名稱<<分隔字串，接著每行一個值，直到單獨一行的分隔字串：多行的值，值是這些行以換行接起來 (沒有結尾的換行)。
//
// 一行裡先出現 << 還是 = 決定它是哪一種 (單行的值裡可以有 <<)。格式不符 (沒有 = 也沒有 <<，或多行的值沒有結尾的分隔字串) 時讓測試立刻失敗。
// 同一個名稱寫了多次時，以最後一次為準 (和 GitHub 相同)。
func parseGitHubOutput(t *testing.T, content string) map[string]string {
	t.Helper()
	outputs := map[string]string{}
	lines := splitLines(content)
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		heredoc, equals := strings.Index(line, "<<"), strings.Index(line, "=")
		if heredoc >= 0 && (equals < 0 || heredoc < equals) {
			name, delimiter := line[:heredoc], line[heredoc+2:]
			end := slices.Index(lines[i+1:], delimiter)
			if end < 0 {
				t.Fatalf("GITHUB_OUTPUT 的第 %d 行 (%q) 開始多行的值，卻找不到單獨一行的分隔字串 %q：%q", i+1, line, delimiter, content)
			}
			outputs[name] = strings.Join(lines[i+1:i+1+end], "\n")
			i += end + 1
			continue
		}
		if equals < 0 {
			t.Fatalf("GITHUB_OUTPUT 的第 %d 行 (%q) 不是 名稱=值，也不是 名稱<<分隔字串：%q", i+1, line, content)
		}
		outputs[line[:equals]] = line[equals+1:]
	}
	return outputs
}

// loadValidateInputsStep 載入 deploy-component.yml 驗證輸入的步驟，並確認這個測試給的環境變數和 workflow 宣告的一致，回傳步驟的 run 腳本：
//   - 步驟是 run 步驟 (有腳本可以執行，空腳本會「成功」而且沒有輸出，讓測試空轉)；
//   - 步驟自己宣告的 env 鍵，和 validateInputsStepEnv 給的鍵剛好相同；
//   - workflow 層級的 env 宣告了三個映像輸入的環境變數 (DOCKERFILE_PATH、BUILD_CONTEXT、IMAGE_NAME)，名稱就是這個測試使用的名稱。
func loadValidateInputsStep(t *testing.T) string {
	t.Helper()
	workflow, steps := loadBackendCD(t)
	step := mustStepByName(t, steps[validateInputsJob], validateInputsJob, validateInputsStepName)
	if step.Run == "" {
		t.Fatalf("步驟 %q 必須是 run 步驟 (這個測試要執行它的腳本)，實際沒有 run 腳本", step.Name)
	}
	if given, declared := slices.Sorted(maps.Keys(validateInputsStepEnv(""))), slices.Sorted(maps.Keys(step.Env)); !slices.Equal(given, declared) {
		t.Fatalf("步驟 %q 在 workflow 宣告的 env 是 %q，測試給定的是 %q：兩邊必須剛好相同，否則測試會拿缺值的環境變數執行腳本 (或漏給新增的變數)", step.Name, declared, given)
	}
	envNode, _ := contract.Lookup(workflow.Document, "env")
	workflowEnv := stringMap(t, envNode, "workflow 層級的 env")
	for _, name := range []string{dockerfileEnvName, buildContextEnvName, imageNameEnvName} {
		if _, declared := workflowEnv[name]; !declared {
			t.Fatalf("workflow 層級的 env 必須宣告 %s (驗證輸入的步驟以它取得映像輸入)，實際宣告的是 %q", name, slices.Sorted(maps.Keys(workflowEnv)))
		}
	}
	return step.Run
}

// spectra-scenario: delivery-pipelines / Release a platform version
// TestDeployComponentValidateInputsRunsAllOrNoImageInputs 實際執行驗證輸入的步驟，確認三個映像輸入 (dockerfile_path、build_context、ecr_repository) 要嘛都填 (有映像)，要嘛都不填 (沒有映像)：
// 三個輸入各自「填」或「不填」共八種組合，其餘輸入都給合法的值 (有映像時的 stacks 有一個 stack 接收映像參數，沒有映像時沒有任何 stack 接收映像參數)：
//   - 都不填與都填：腳本以結束碼 0 結束，而且沒有任何 workflow 命令 (沒有 ::error:: 之類的標註)；
//   - 只填一個或兩個 (六種組合)：腳本以非 0 結束碼結束，標準輸出剛好一行 ::error::，寫出「三個都填或三個都不填」與「目前只填了 N 個」(N 是實際填寫的個數)。
//     這六種組合各用兩種 stacks (有 stack 接收映像參數與沒有) 各跑一次：填寫的數量不是 0 也不是 3 時，不論 stacks 怎麼寫都要在這裡失敗，不能靠後面對 stacks 的檢查碰巧擋下。
//
// 子測試名稱列出有填的輸入。累加填寫數量的那一行 (IMAGE_INPUT_COUNT=$((IMAGE_INPUT_COUNT + 1))) 被改成不做事時，填寫的數量永遠是 0：
// 三個都填的案例會因為「沒有映像卻有 stack 接收映像」失敗，只填一部分的六種組合都不會再以「三個都填或三個都不填」失敗，這個測試會失敗。
func TestDeployComponentValidateInputsRunsAllOrNoImageInputs(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("找不到 bash，無法執行 workflow 步驟的腳本，略過這個行為測試：%v", err)
	}
	script := loadValidateInputsStep(t)

	// cases 是三個映像輸入各自填或不填的八種組合
	cases := []struct {
		// name 是子測試名稱，列出有填的輸入 (none 是三個都不填，all_three 是三個都填)。
		name string
		// dockerfile 是 dockerfile_path 有沒有填 (DOCKERFILE_PATH 是合法的路徑，或空字串)。
		dockerfile bool
		// buildContext 是 build_context 有沒有填 (BUILD_CONTEXT 是合法的目錄，或空字串)。
		buildContext bool
		// imageName 是 ecr_repository 有沒有填 (IMAGE_NAME 是合法的名稱，或空字串)。
		imageName bool
		// filled 是這個組合實際填了幾個輸入，也是失敗訊息「目前只填了 N 個」的 N。
		filled int
		// wantSuccess 是腳本預期成功 (都不填或都填) 還是失敗 (只填一或兩個)。
		wantSuccess bool
		// stacks 是這個組合要用的 stacks 寫法：都不填只用沒有 stack 接收映像的寫法，都填只用有的，只填一部分兩種都跑。
		stacks []validateInputsStacks
	}{
		{"none", false, false, false, 0, true, []validateInputsStacks{stacksWithoutImage}},
		{"dockerfile_path", true, false, false, 1, false, []validateInputsStacks{stacksWithImage, stacksWithoutImage}},
		{"build_context", false, true, false, 1, false, []validateInputsStacks{stacksWithImage, stacksWithoutImage}},
		{"ecr_repository", false, false, true, 1, false, []validateInputsStacks{stacksWithImage, stacksWithoutImage}},
		{"dockerfile_path_and_build_context", true, true, false, 2, false, []validateInputsStacks{stacksWithImage, stacksWithoutImage}},
		{"dockerfile_path_and_ecr_repository", true, false, true, 2, false, []validateInputsStacks{stacksWithImage, stacksWithoutImage}},
		{"build_context_and_ecr_repository", false, true, true, 2, false, []validateInputsStacks{stacksWithImage, stacksWithoutImage}},
		{"all_three", true, true, true, 3, true, []validateInputsStacks{stacksWithImage}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// image 是這個組合三個映像輸入的值：有填的是合法的值，沒填的是空字串 (和 GitHub 把沒填的輸入展開成空字串一樣)
			image := map[string]string{dockerfileEnvName: "", buildContextEnvName: "", imageNameEnvName: ""}
			if c.dockerfile {
				image[dockerfileEnvName] = validDockerfile
			}
			if c.buildContext {
				image[buildContextEnvName] = validBuildContext
			}
			if c.imageName {
				image[imageNameEnvName] = validImageName
			}

			for _, variant := range c.stacks {
				t.Run(variant.name, func(t *testing.T) {
					env := validateInputsStepEnv(variant.stacks)
					maps.Copy(env, image)
					if c.filled == 3 {
						// 三個映像輸入都填 (有映像) 時，映像來源也必須填 (規則見 TestDeployComponentValidateInputsRejectsBadImageSourcePaths)；只填一部分時留空，不影響要檢查的數量判斷
						env[imageSourcePathsEnvName] = validImageSourcePaths
					}
					result := runValidateInputs(t, bash, script, env)

					if c.wantSuccess {
						requireValidateInputsPasses(t, result)
					} else {
						requireImageInputsRejected(t, result, c.filled)
					}
				})
			}
		})
	}
}

// requireValidateInputsPasses 確認驗證輸入的步驟通過：結束碼是 0，而且標準輸出與標準錯誤都沒有任何 workflow 命令 (沒有 ::error:: 或其他以 :: 開頭的行)。
func requireValidateInputsPasses(t *testing.T, result scriptResult) {
	t.Helper()
	if result.ExitCode != 0 {
		t.Fatalf("輸入都合法時，驗證輸入的步驟必須以結束碼 0 結束，實際：%v", result)
	}
	for _, line := range append(slices.Clone(result.Stdout), splitLines(result.Stderr)...) {
		if startsWithCommandKey(line) {
			t.Errorf("輸入都合法時，輸出不能有任何 workflow 命令 (以 %s 開頭的行)，實際是 %q", commandKey, line)
		}
	}
}

// requireImageInputsRejected 確認驗證輸入的步驟因為「映像輸入只填了一部分」而失敗：
// 結束碼不是 0、標準輸出剛好一行 ::error:: (沒有別的輸出，代表是在這個判斷就失敗，沒有先因為別的原因失敗)，
// 而且那一行寫出「三個都填或三個都不填」與「目前只填了 filled 個」。
func requireImageInputsRejected(t *testing.T, result scriptResult, filled int) {
	t.Helper()
	if result.ExitCode == 0 {
		t.Fatalf("映像輸入只填了 %d 個 (不是 0 也不是 3) 時，驗證輸入的步驟必須失敗，實際卻以結束碼 0 結束：%v", filled, result)
	}
	requireOutputLines(t, result, validateErrorCommand)
	requireContains(t, result.Stdout[0], "失敗訊息", imageInputsRule, fmt.Sprintf("目前只填了 %d 個", filled))
}

// imageSourceCase 是 image_source_paths 的一組輸入。
type imageSourceCase struct {
	// name 是子測試名稱。
	name string
	// withImage 表示有映像 (三個映像輸入都填、stacks 有一個 stack 接收映像)；false 是沒有映像 (三個都不填、沒有 stack 接收映像)。
	withImage bool
	// paths 是步驟 env 的 IMAGE_SOURCE_PATHS，多行，每行一個 git pathspec。
	paths string
}

// imageSourceEnv 回傳映像來源測試的步驟與 workflow 層級環境變數：其餘輸入都是合法的值，
// withImage 是 true 時三個映像輸入都是合法的值、stacks 有一個 stack 接收映像，是 false 時三個映像輸入都是空字串、沒有 stack 接收映像；IMAGE_SOURCE_PATHS 是 paths。
func imageSourceEnv(withImage bool, paths string) map[string]string {
	stacks := stacksWithoutImage
	image := map[string]string{dockerfileEnvName: "", buildContextEnvName: "", imageNameEnvName: ""}
	if withImage {
		stacks = stacksWithImage
		image = map[string]string{dockerfileEnvName: validDockerfile, buildContextEnvName: validBuildContext, imageNameEnvName: validImageName}
	}
	env := validateInputsStepEnv(stacks.stacks)
	maps.Copy(env, image)
	env[imageSourcePathsEnvName] = paths
	return env
}

// requireImageSourcePathsRejected 確認驗證輸入的步驟因為映像來源 (image_source_paths) 不符規定而失敗：
// 結束碼不是 0、標準輸出剛好一行 ::error:: (沒有別的輸出，其餘輸入都是合法的值，所以失敗只可能來自映像來源)，而且那一行寫出輸入名稱 image_source_paths。
func requireImageSourcePathsRejected(t *testing.T, result scriptResult) {
	t.Helper()
	if result.ExitCode == 0 {
		t.Fatalf("映像來源不符規定時，驗證輸入的步驟必須失敗，實際卻以結束碼 0 結束：%v", result)
	}
	requireOutputLines(t, result, validateErrorCommand)
	requireContains(t, result.Stdout[0], "失敗訊息", imageSourcePathsName)
}

// spectra-scenario: delivery-pipelines / Reject image sources outside the build context
// TestDeployComponentValidateInputsRejectsBadImageSourcePaths 實際執行驗證輸入的步驟，確認映像來源 (image_source_paths) 不符規定的各種寫法都在建置之前失敗
// (其餘輸入都給合法的值，建置目錄是 apps/example)：結束碼不是 0、剛好一行 ::error::、那一行寫出輸入名稱 image_source_paths。
// 規則：有映像 (三個映像輸入都填) 時必填，沒有映像時必須留空；每一行是建置目錄本身或它底下的路徑，可以加 :(exclude) 前綴；
// 路徑只能含英數字、.、_、-、/ 與 *，不能含 ..；至少一行沒有 :(exclude)。案例涵蓋：
//   - 有映像時缺少 (空字串，或只有空白行)；
//   - 沒有映像時有值；
//   - 路徑不在建置目錄底下：完全不同的目錄 (spec 的範例 apps/web/src)、名稱以建置目錄開頭的另一個目錄 (apps/example-other)、
//     合法的行裡夾一行不合法的 (每一行都要檢查，不是只看第一行)、排除行指到建置目錄之外；
//   - 含 ..：一開頭就是建置目錄、卻用 .. 跳到別的目錄，以及放在排除行裡；
//   - 只有 :(exclude) 行 (一行或多行)；
//   - 不允許的字元 (空白、分號、命令替換) 與 :(exclude) 以外的 pathspec 寫法 (:(top))。
func TestDeployComponentValidateInputsRejectsBadImageSourcePaths(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("找不到 bash，無法執行 workflow 步驟的腳本，略過這個行為測試：%v", err)
	}
	script := loadValidateInputsStep(t)

	const (
		// root 是建置目錄。
		root = validBuildContext
		// exclude 是排除行的前綴。
		exclude = imageSourceExcludePrefix
	)
	cases := []imageSourceCase{
		{"missing_with_image", true, ""},
		{"blank_lines_only_with_image", true, "\n\n"},
		{"present_without_image", false, root + "/src"},
		{"outside_build_context", true, "apps/web/src"},
		{"sibling_directory_with_same_prefix", true, root + "-other/src"},
		{"outside_line_among_valid_lines", true, root + "/src\napps/web/src"},
		{"exclude_line_outside_build_context", true, root + "/src\n" + exclude + "apps/web/src"},
		{"parent_directory", true, root + "/../web/src"},
		{"parent_directory_among_valid_lines", true, root + "/src\n" + root + "/../web/src"},
		{"parent_directory_in_exclude_line", true, root + "/src\n" + exclude + root + "/../web/src"},
		{"only_exclude_line", true, exclude + root + "/tests"},
		{"only_exclude_lines", true, exclude + root + "/tests\n" + exclude + root + "/docs"},
		{"space_in_path", true, root + "/a b"},
		{"semicolon_in_path", true, root + "/a;b"},
		{"command_substitution_in_path", true, root + "/$(id)"},
		{"other_pathspec_magic", true, ":(top)" + root + "/src"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			requireImageSourcePathsRejected(t, runValidateInputs(t, bash, script, imageSourceEnv(c.withImage, c.paths)))
		})
	}
}

// requireStackImageMismatchRejected 確認驗證輸入的步驟因為映像輸入與 stacks 的映像參數對不上而失敗：
// 結束碼不是 0、標準輸出剛好一行 ::error::，而且那一行寫出 wantMessage (這種不一致的失敗訊息裡一段穩定的文字)。
func requireStackImageMismatchRejected(t *testing.T, result scriptResult, wantMessage string) {
	t.Helper()
	if result.ExitCode == 0 {
		t.Fatalf("映像輸入與 stacks 的映像參數對不上時，驗證輸入的步驟必須失敗，實際卻以結束碼 0 結束：%v", result)
	}
	requireOutputLines(t, result, validateErrorCommand)
	requireContains(t, result.Stdout[0], "失敗訊息", wantMessage)
}

// TestDeployComponentValidateInputsRejectsImageStackMismatch 實際執行驗證輸入的步驟，確認映像輸入與 stacks 的映像參數對得上。兩種對不上的設定都要在建置之前失敗：
//   - 三個映像輸入都填 (有映像，映像來源給合法的值)，卻沒有任何 stack 接收映像參數 (stacks 最後一欄都留空)：建好的映像不會被部署；
//   - 三個映像輸入都不填 (沒有映像，映像來源留空)，卻有 stack 接收映像參數 (stacks 最後一欄有填)：沒有映像可以傳給它。
//
// 其餘輸入都給合法的值，所以失敗只可能來自這個不一致。每個案例都要結束碼非 0、標準輸出剛好一行 ::error::，而且那一行寫出這種不一致的說明；
// 只比對其中一段穩定的文字，不比對整句措辭。三個都填的案例一定要給合法的 IMAGE_SOURCE_PATHS，讓失敗只能來自 stack 不一致：若映像來源不合法，失敗就可能來自映像來源，無法確定測到的是哪一條規則。
func TestDeployComponentValidateInputsRejectsImageStackMismatch(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("找不到 bash，無法執行 workflow 步驟的腳本，略過這個行為測試：%v", err)
	}
	script := loadValidateInputsStep(t)

	// cases 是兩種映像輸入與 stacks 對不上的設定，每個案例的 stacks 都刻意和映像輸入不一致
	cases := []struct {
		// name 是子測試名稱，說明三個映像輸入是填還是不填，以及 stacks 的映像參數哪一邊對不上。
		name string
		// withImage 表示三個映像輸入都填 (有映像)；false 是三個都不填 (沒有映像)。
		withImage bool
		// stacks 是這個案例的 stacks 寫法：有映像時用沒有 stack 接收映像參數的寫法，沒有映像時用有的寫法。
		stacks validateInputsStacks
		// wantMessage 是失敗訊息裡一定要有的一段文字，取自這種不一致各自的說明，只比對這段。
		wantMessage string
	}{
		{"all_three_image_inputs_without_stack_image_parameter", true, stacksWithoutImage, "至少要有一個 stack 接收映像參數"},
		{"no_image_inputs_with_stack_image_parameter", false, stacksWithImage, "不能有 stack 接收映像參數"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// env 是驗證輸入的步驟與 workflow 層級的環境變數：其餘輸入都是合法的值，STACKS 是這個案例的 stacks
			env := validateInputsStepEnv(c.stacks.stacks)
			// image 是三個映像輸入 (workflow 層級的 env)：有映像時都填合法的值，沒有映像時都是空字串
			image := map[string]string{dockerfileEnvName: "", buildContextEnvName: "", imageNameEnvName: ""}
			if c.withImage {
				image = map[string]string{dockerfileEnvName: validDockerfile, buildContextEnvName: validBuildContext, imageNameEnvName: validImageName}
				// 有映像時映像來源給合法的值，好讓失敗只來自 stack 不一致；沒有映像時維持空字串 (validateInputsStepEnv 的預設值)
				env[imageSourcePathsEnvName] = validImageSourcePaths
			}
			maps.Copy(env, image)
			result, _ := runValidateInputsWithOutput(t, bash, script, env, nil)
			requireStackImageMismatchRejected(t, result, c.wantMessage)
		})
	}
}

// requireDeployContentPaths 確認步驟寫進 GITHUB_OUTPUT 的輸出裡有 deploy_content_paths，而且每一行依序剛好是 want (沒有空白行，不多也不少)。
func requireDeployContentPaths(t *testing.T, outputs map[string]string, want []string) {
	t.Helper()
	value, written := outputs[deployContentPathsOutput]
	if !written {
		t.Fatalf("驗證輸入的步驟必須把部署內容寫進 GITHUB_OUTPUT 的輸出 %s，實際寫出的輸出名稱是 %q", deployContentPathsOutput, slices.Sorted(maps.Keys(outputs)))
	}
	if got := splitLines(value); !slices.Equal(got, want) {
		t.Errorf("輸出 %s 的每一行必須依序剛好是 %q，實際是 %q", deployContentPathsOutput, want, got)
	}
}

// TestDeployComponentValidateInputsOutputsDeployContentPaths 實際執行驗證輸入的步驟，確認合法的映像來源通過 (結束碼 0，沒有任何 workflow 命令)，
// 而且步驟把部署內容寫進 GITHUB_OUTPUT 的輸出 deploy_content_paths：先是 stacks 每一行的模板與參數檔，再接 image_source_paths 的每一行 (空白行略過)，順序不變，
// 不多也不少。案例涵蓋：沒有映像 (只有 stacks 的兩個檔案)、建置目錄本身加上帶 * 的排除行、排除行排在前面、有空白行 (YAML 的區塊文字結尾一定有換行)。
func TestDeployComponentValidateInputsOutputsDeployContentPaths(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("找不到 bash，無法執行 workflow 步驟的腳本，略過這個行為測試：%v", err)
	}
	script := loadValidateInputsStep(t)

	const (
		// root 是建置目錄。
		root = validBuildContext
		// exclude 是排除行的前綴。
		exclude = imageSourceExcludePrefix
	)
	// stackFiles 是 stacks (validateInputsStacks) 那一行的模板與參數檔，部署內容一定從它們開始
	stackFiles := []string{"infra/example.yaml", "infra/params/prod-example.json"}
	cases := []struct {
		// name 是子測試名稱。
		name string
		// withImage 表示有映像；false 是沒有映像。
		withImage bool
		// paths 是步驟 env 的 IMAGE_SOURCE_PATHS。
		paths string
		// want 是輸出 deploy_content_paths 預期的每一行。
		want []string
	}{
		{"no_image_has_only_stack_files", false, "", stackFiles},
		{
			"build_context_itself_with_excludes", true,
			root + "\n" + exclude + root + "/*_test.go\n" + exclude + root + "/testdata\n",
			slices.Concat(stackFiles, []string{root, exclude + root + "/*_test.go", exclude + root + "/testdata"}),
		},
		{
			"exclude_line_first", true,
			exclude + root + "/tests\n" + root + "/src",
			slices.Concat(stackFiles, []string{exclude + root + "/tests", root + "/src"}),
		},
		{
			"blank_lines_are_skipped", true,
			"\n" + root + "/Dockerfile\n\n" + root + "/src\n\n",
			slices.Concat(stackFiles, []string{root + "/Dockerfile", root + "/src"}),
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			result, written := runValidateInputsWithOutput(t, bash, script, imageSourceEnv(c.withImage, c.paths), nil)
			requireValidateInputsPasses(t, result)
			requireDeployContentPaths(t, parseGitHubOutput(t, written), c.want)
		})
	}
}

// requireFixedNameRejected 確認驗證輸入的步驟因為違反固定檔名規則而失敗：
// 結束碼不是 0、標準輸出剛好一行 ::error::，而且那一行寫出 wantParts 的每一項 (stack 名稱或輸入名稱、呼叫端傳入的路徑與規則要求的路徑)，不比對整句措辭。
func requireFixedNameRejected(t *testing.T, result scriptResult, wantParts ...string) {
	t.Helper()
	if result.ExitCode == 0 {
		t.Fatalf("違反固定檔名規則時，驗證輸入的步驟必須失敗，實際卻以結束碼 0 結束：%v", result)
	}
	requireOutputLines(t, result, validateErrorCommand)
	requireContains(t, result.Stdout[0], "失敗訊息", wantParts...)
}

// spectra-scenario: delivery-pipelines / Reject a stack that switches to another existing parameter file
// TestDeployComponentValidateInputsRejectsSwitchedParameterFile 確認 stack 改選另一個既有的正式參數檔時，Validate inputs 在建置之前失敗，
// 錯誤是一行 ::error::，寫出 stack 名稱、呼叫端傳入的參數檔與規則要求的參數檔路徑。
func TestDeployComponentValidateInputsRejectsSwitchedParameterFile(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("找不到 bash，無法執行 workflow 步驟的腳本，略過這個行為測試：%v", err)
	}
	script := loadValidateInputsStep(t)

	const (
		// stackName 是測試使用的正式 stack 名稱。
		stackName = "prod-photo-resources"
		// passedParameterFile 是呼叫端改選的另一個既有正式參數檔。
		passedParameterFile = "infra/params/prod-ai-parser.json"
		// wantParameterFile 是命名規則要求 stackName 使用的正式參數檔。
		wantParameterFile = "infra/params/prod-photo-resources.json"
	)
	env := validateInputsStepEnv(stackName + "|infra/photo-resources.yaml|" + passedParameterFile + "|PythonImageUri")
	maps.Copy(env, map[string]string{
		dockerfileEnvName:       validDockerfile,
		buildContextEnvName:     validBuildContext,
		imageNameEnvName:        validImageName,
		imageSourcePathsEnvName: validImageSourcePaths,
	})
	extraFiles := map[string]string{
		"infra/photo-resources.yaml": "Resources: {}\n",
		wantParameterFile:            "{}\n",
		passedParameterFile:          "{}\n",
	}
	result, _ := runValidateInputsWithOutput(t, bash, script, env, extraFiles)
	// stackName 前後加上空白區隔字元，避免它被 wantParameterFile (infra/params/prod-photo-resources.json) 的子字串滿足
	requireFixedNameRejected(t, result, " "+stackName+" ", passedParameterFile, wantParameterFile)
}

// spectra-scenario: delivery-pipelines / Reject a template that does not match the stack name
// TestDeployComponentValidateInputsRejectsMismatchedTemplate 確認 stack 改選另一個與 stack 名稱不符的既有模板時，Validate inputs 在建置與取得 AWS 憑證之前失敗，
// 錯誤是一行 ::error::，寫出 stack 名稱、呼叫端傳入的模板與規則要求的模板路徑。
func TestDeployComponentValidateInputsRejectsMismatchedTemplate(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("找不到 bash，無法執行 workflow 步驟的腳本，略過這個行為測試：%v", err)
	}
	script := loadValidateInputsStep(t)

	const (
		// stackName 是測試使用的平台正式 stack 名稱。
		stackName = "prod-photo-storage"
		// passedTemplate 是呼叫端改選、檔名和 stackName 不符的既有模板。
		passedTemplate = "infra/platform/api-gateway.yaml"
		// wantTemplate 是命名規則要求 stackName 在 infra/platform/ 使用的模板。
		wantTemplate = "infra/platform/photo-storage.yaml"
		// parameterFile 是 stackName 對應的正式參數檔。
		parameterFile = "infra/params/prod-photo-storage.json"
	)
	env := validateInputsStepEnv(stackName + "|" + passedTemplate + "|" + parameterFile + "|")
	maps.Copy(env, map[string]string{
		dockerfileEnvName:   "",
		buildContextEnvName: "",
		imageNameEnvName:    "",
	})
	extraFiles := map[string]string{
		passedTemplate: "Resources: {}\n",
		wantTemplate:   "Resources: {}\n",
		parameterFile:  "{}\n",
	}
	result, _ := runValidateInputsWithOutput(t, bash, script, env, extraFiles)
	requireFixedNameRejected(t, result, stackName, passedTemplate, wantTemplate)
}

// spectra-scenario: delivery-pipelines / Reject a template name found in both template directories
// TestDeployComponentValidateInputsRejectsDuplicateTemplateName 確認同一個模板檔名同時存在於 infra/ 與 infra/platform/ 時，
// Validate inputs 在建置與取得 AWS 憑證之前失敗，錯誤是一行 ::error::，同時寫出兩個目錄的模板路徑。
func TestDeployComponentValidateInputsRejectsDuplicateTemplateName(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("找不到 bash，無法執行 workflow 步驟的腳本，略過這個行為測試：%v", err)
	}
	script := loadValidateInputsStep(t)

	const (
		// stackName 是測試使用的平台正式 stack 名稱。
		stackName = "prod-photo-storage"
		// rootTemplate 是放在 infra/ 根目錄的同名模板。
		rootTemplate = "infra/photo-storage.yaml"
		// platformTemplate 是放在 infra/platform/ 的同名模板。
		platformTemplate = "infra/platform/photo-storage.yaml"
		// parameterFile 是 stackName 對應的正式參數檔。
		parameterFile = "infra/params/prod-photo-storage.json"
	)
	env := validateInputsStepEnv(stackName + "|" + platformTemplate + "|" + parameterFile + "|")
	maps.Copy(env, map[string]string{
		dockerfileEnvName:   "",
		buildContextEnvName: "",
		imageNameEnvName:    "",
	})
	extraFiles := map[string]string{
		rootTemplate:     "Resources: {}\n",
		platformTemplate: "Resources: {}\n",
		parameterFile:    "{}\n",
	}
	result, _ := runValidateInputsWithOutput(t, bash, script, env, extraFiles)
	requireFixedNameRejected(t, result, stackName, rootTemplate, platformTemplate)
}

// spectra-scenario: delivery-pipelines / Reject another Dockerfile in the build context
// TestDeployComponentValidateInputsRejectsAlternateDockerfile 確認有映像的發版線把 dockerfile_path 改指到建置目錄裡另一個既有的 Dockerfile 時，
// Validate inputs 在建置之前失敗，錯誤是一行 ::error::，寫出輸入名稱 dockerfile_path、呼叫端傳入的路徑與規則要求的 <build_context>/Dockerfile。
func TestDeployComponentValidateInputsRejectsAlternateDockerfile(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("找不到 bash，無法執行 workflow 步驟的腳本，略過這個行為測試：%v", err)
	}
	script := loadValidateInputsStep(t)

	const (
		// buildContext 是測試使用的建置目錄。
		buildContext = "apps/backend"
		// passedDockerfile 是呼叫端改選的另一個既有 Dockerfile (不能以 wantDockerfile 為前綴，避免單靠傳入路徑就滿足要求路徑的斷言)。
		passedDockerfile = "apps/backend/alt.Dockerfile"
		// wantDockerfile 是命名規則要求 buildContext 使用的 Dockerfile。
		wantDockerfile = "apps/backend/Dockerfile"
	)
	env := validateInputsStepEnv("prod-photo-resources|infra/photo-resources.yaml|infra/params/prod-photo-resources.json|PythonImageUri")
	maps.Copy(env, map[string]string{
		dockerfileEnvName:       passedDockerfile,
		buildContextEnvName:     buildContext,
		imageNameEnvName:        validImageName,
		imageSourcePathsEnvName: wantDockerfile + "\n" + buildContext + "/src",
	})
	extraFiles := map[string]string{
		wantDockerfile:                           "FROM scratch\n",
		passedDockerfile:                         "FROM scratch\n",
		"infra/photo-resources.yaml":             "Resources: {}\n",
		"infra/params/prod-photo-resources.json": "{}\n",
	}
	result, _ := runValidateInputsWithOutput(t, bash, script, env, extraFiles)
	requireFixedNameRejected(t, result, "dockerfile_path", passedDockerfile, wantDockerfile)
}

// callerInputEnvNames 是 reusable workflow 的輸入名稱對應到驗證輸入的步驟讀取的環境變數名稱：
// 九個輸入在步驟自己的 env，三個映像輸入在 workflow 層級的 env，映像來源也在步驟自己的 env。
var callerInputEnvNames = map[string]string{
	// 元件名稱
	"component_name": "COMPONENT_NAME",
	// 版號檔的路徑
	"version_file": "VERSION_FILE",
	// 版號檔的讀取方式
	"version_format": "VERSION_FORMAT",
	// tag 前綴
	"tag_prefix": "TAG_PREFIX",
	// AWS 區域
	"aws_region": "REGION",
	// stack 清單
	"stacks": "STACKS",
	// Release Notes 涵蓋的路徑
	"release_notes_paths": "RELEASE_NOTES_PATHS",
	// tag 已存在時的處理
	"on_tag_exists": "ON_TAG_EXISTS",
	// 略過時要檢查的路徑
	"skip_notice_paths": "SKIP_NOTICE_PATHS",
	// Dockerfile 路徑 (workflow 層級的 env)
	"dockerfile_path": dockerfileEnvName,
	// 建置目錄 (workflow 層級的 env)
	"build_context": buildContextEnvName,
	// ECR repository 名稱 (workflow 層級的 env)
	"ecr_repository": imageNameEnvName,
	// 映像來源
	"image_source_paths": imageSourcePathsEnvName,
}

// callerValidateEnv 把呼叫端實際傳入的輸入 (名稱 -> 值，沒傳的輸入不在裡面) 轉成驗證輸入的步驟的環境變數：
// 沒傳的輸入是空字串，和 GitHub 把沒傳的選填字串輸入展開成預設值 (空字串) 一樣。
func callerValidateEnv(inputs map[string]string) map[string]string {
	env := make(map[string]string, len(callerInputEnvNames))
	for input, envName := range callerInputEnvNames {
		env[envName] = inputs[input]
	}
	return env
}

// callerValidateFiles 回傳呼叫端實際傳入的設定要通過驗證輸入的步驟所需的檔案 (路徑 -> 內容)：版號檔、Dockerfile 與建置目錄 (有映像時)、
// 以及 stacks 每一行的模板與參數檔，內容都只是佔位用的文字，步驟只檢查它們存在。
func callerValidateFiles(t *testing.T, inputs map[string]string) map[string]string {
	t.Helper()
	files := map[string]string{inputs["version_file"]: "1.0.0\n"}
	if inputs["dockerfile_path"] != "" {
		// Dockerfile 固定是建置目錄底下的 Dockerfile，寫出它時建置目錄會一併建立
		files[inputs["dockerfile_path"]] = "FROM scratch\n"
	}
	stacks, problems := parseStackLinesWithImage(inputs["stacks"], inputs["ecr_repository"] != "")
	for _, problem := range problems {
		t.Fatalf("呼叫端傳入的 stacks 不符規定：%s", problem)
	}
	for _, stack := range stacks {
		files[stack.Template] = "Resources: {}\n"
		files[stack.ParameterFile] = "{}\n"
	}
	return files
}

// spectra-scenario: delivery-pipelines / Accept the current release lines
// TestDeployComponentValidateInputsPassesReleaseLineSettings 實際執行驗證輸入的步驟，確認三條發版線實際傳入的設定 (取自三個呼叫端 workflow 的 with) 都能通過，
// 而且輸出的 deploy_content_paths 依序剛好是 design 表格列出的部署內容：
//   - Backend CD：photo-resources 的模板與正式參數檔，再接 apps/backend 的 Dockerfile、.dockerignore、Dockerfile.dockerignore、pyproject.toml、uv.lock 與 src；
//   - Backend Go CD：AI 解析器的模板與正式參數檔，再接 apps/backend-go 與三個排除行 (*_test.go、testdata、*.md)；
//   - Platform CD：沒有映像，只有 photo-storage 與 API Gateway 的模板與正式參數檔 (依 stacks 的順序，photo-storage 在前)。
//
// 這個測試同時確認驗證輸入的規則接受呼叫端真正傳入的寫法 (含 :(exclude) 前綴與 * 萬用字元)，不會讓部署在 CD 才因為驗證失敗而中止。
func TestDeployComponentValidateInputsPassesReleaseLineSettings(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("找不到 bash，無法執行 workflow 步驟的腳本，略過這個行為測試：%v", err)
	}
	script := loadValidateInputsStep(t)

	// lines 是三條發版線：呼叫端實際傳入的輸入，與 design 表格的部署內容
	lines := []struct {
		// name 是子測試名稱。
		name string
		// inputs 是呼叫端傳給 reusable workflow 的輸入 (名稱 -> 值)。
		inputs map[string]string
		// want 是輸出 deploy_content_paths 預期的每一行。
		want []string
	}{
		{"backend", backendCallerInputs(t), backendDeployContentPaths},
		{"backend_go", backendGoCallerInputs(t), backendGoDeployContentPaths},
		{"platform", platformCallerInputs(t), platformDeployContentPaths},
	}
	for _, line := range lines {
		t.Run(line.name, func(t *testing.T) {
			result, written := runValidateInputsWithOutput(t, bash, script, callerValidateEnv(line.inputs), callerValidateFiles(t, line.inputs))
			requireValidateInputsPasses(t, result)
			requireDeployContentPaths(t, parseGitHubOutput(t, written), line.want)
		})
	}
}
