//go:build unix

package workflows

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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

	// validDockerfile 是合法的 Dockerfile 路徑：符合路徑格式，而且 validateInputsFiles 會在暫存目錄建立這個檔案。
	validDockerfile = "apps/example/Dockerfile"
	// validBuildContext 是合法的建置目錄：符合路徑格式，而且是 validateInputsFiles 裡檔案所在的目錄，所以暫存目錄裡真的有這個目錄。
	validBuildContext = "apps/example"
	// validImageName 是合法的映像名稱 (ECR repository 名稱)：小寫英數字開頭，只含小寫英數字、底線與連字號。
	validImageName = "example-image"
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
	}
}

// writeValidateInputsFiles 在 dir 底下建立 validateInputsFiles 列出的檔案 (需要的子目錄一併建立)。
func writeValidateInputsFiles(t *testing.T, dir string) {
	t.Helper()
	for _, path := range slices.Sorted(maps.Keys(validateInputsFiles)) {
		full := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("建立 %s 的目錄失敗：%v", path, err)
		}
		if err := os.WriteFile(full, []byte(validateInputsFiles[path]), 0o644); err != nil {
			t.Fatalf("寫出 %s 失敗：%v", path, err)
		}
	}
}

// runValidateInputs 在全新的暫存目錄裡執行驗證輸入步驟的 run 腳本，env 是這次執行的步驟與 workflow 層級環境變數 (名稱 -> 值)，回傳結束碼與輸出。
// 暫存目錄裡有 root/work (腳本的工作目錄，有 validateInputsFiles 的檔案)、root/home (HOME) 與 root/step.sh (腳本檔，放在工作目錄之外)。
// bash 無法啟動、腳本逾時、結束後留下的子行程一直佔住輸出管線，或輸出超過上限 (輸出被截斷，不能斷言) (見 runCommand) 時，讓測試立刻失敗。
func runValidateInputs(t *testing.T, bash, script string, env map[string]string) scriptResult {
	t.Helper()
	root := t.TempDir()
	work, home := filepath.Join(root, "work"), filepath.Join(root, "home")
	for _, dir := range []string{work, home} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatalf("建立 %s 失敗：%v", dir, err)
		}
	}
	writeValidateInputsFiles(t, work)

	scriptPath := filepath.Join(root, "step.sh")
	if err := os.WriteFile(scriptPath, []byte(script), 0o600); err != nil {
		t.Fatalf("寫出步驟腳本失敗：%v", err)
	}
	// scriptEnv 是這次執行腳本的完整環境變數：隔離的基本環境加上步驟與 workflow 層級的變數
	scriptEnv := isolatedEnv(root, home)
	for _, name := range slices.Sorted(maps.Keys(env)) {
		scriptEnv = append(scriptEnv, name+"="+env[name])
	}
	output, err := runCommand(t.Context(), defaultCommandLimits, work, scriptEnv, bash, "--noprofile", "--norc", "-eo", "pipefail", scriptPath)
	if err != nil {
		t.Fatalf("執行 %s 來跑步驟 %q 失敗：%v\n標準輸出：%s\n標準錯誤：%s", bash, validateInputsStepName, err, output.Stdout, output.Stderr)
	}
	return scriptResult{ExitCode: output.ExitCode, Stdout: splitLines(output.Stdout), Stderr: output.Stderr}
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

// spectra-scenario: delivery-pipelines / Release the first platform version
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
