//go:build unix

package workflows

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// 這個檔案的測試會真的執行 deploy-component.yml build job 的 Cross-check pyproject version with tomllib 步驟的 run 腳本，
// 確認「sed 誤讀版號、tomllib 擋下」這件事實際成立。
//
// 為什麼要執行：TestDeployComponentCrossChecksPyprojectVersion 讀的是腳本的「文字」，只能確認有 python3 -I -c、有 exit 1、沒有放行的寫法，
// 看不出腳本實際跑起來，版號檔被 sed 誤讀時是不是真的失敗，工作目錄裡的 tomllib.py 是不是真的不會被載入，其他格式是不是真的不執行 python3。
//
// 做法 (和 platform_cd_behavior_test.go 一樣，用同一個 runCommand 與 isolatedEnv)：
//   - 從 deploy-component.yml 的 build job 依步驟名稱取出 run 腳本，寫成檔案，以 GitHub 對 shell: bash 使用的 bash --noprofile --norc -eo pipefail 執行；
//   - 在全新的暫存目錄裡建立版號檔，腳本以這個暫存目錄當工作目錄 (和 GitHub 在 repo 根目錄執行相同)，不會碰到真正的 repo；
//   - 步驟的 env 鍵必須和 workflow 宣告的剛好相同 (見 pyprojectCrossCheckEnv)，之後有人替步驟新增環境變數時，測試會立刻失敗，不會拿缺值的環境變數跑過；
//   - 步驟拿到的 SED_VERSION 不是測試自己寫的字串：先從版號步驟 (Extract version and check release tag) 取出真正的 read_version 函式，
//     在同一份版號檔上執行，讀到什麼就交給交叉比對步驟，所以「sed 讀到 9.9.9」是實際跑出來的結果，不是假設；
//   - 需要 bash 與有 tomllib 的 python3 (3.11 以上)：本機找不到時以 t.Skip 寫出原因，在 CI (環境變數 CI 有值，GitHub Actions 的 ubuntu-latest 內建 Python 3.12) 找不到時讓測試失敗，不會在 CI 上靜默通過。
//
// 斷言只看結束碼、GitHub 會解析的 workflow 命令 (::error::)、錯誤訊息裡寫出的檔名與版號、記號檔有沒有出現，不比對整句措辭。

const (
	// crossCheckMarkerFile 是工作目錄裡的 tomllib.py 在被載入時寫出的記號檔名稱 (從工作目錄起算)：記號檔出現，就代表 Python 執行了工作目錄裡的 tomllib.py。
	crossCheckMarkerFile = "tomllib-imported-marker"
	// crossCheckShadowModule 是放在工作目錄的 tomllib.py 的內容：被載入時在目前目錄寫出記號檔 crossCheckMarkerFile，之後的讀取不會成功 (它沒有 load)，
	// 所以不只記號檔會出現，步驟也會因為讀不到版號而失敗：-I 少了的時候，兩個現象都會讓行為測試失敗。
	crossCheckShadowModule = "open(\"" + crossCheckMarkerFile + "\", \"w\").write(\"imported\")\n"
	// crossCheckFakePythonMarkerEnv 是假的 python3 記錄「被呼叫過」所用的檔案路徑的環境變數名稱：假的 python3 被呼叫時，把一行文字寫進這個檔案。
	crossCheckFakePythonMarkerEnv = "FAKE_PYTHON_MARKER"
	// crossCheckFakePythonScript 是假的 python3 的內容：被呼叫時寫出記號 (檔案路徑在環境變數 crossCheckFakePythonMarkerEnv)，什麼都不輸出，以結束碼 0 結束。只用 sh 內建的指令。
	crossCheckFakePythonScript = "#!/bin/sh\necho called > \"$" + crossCheckFakePythonMarkerEnv + "\"\nexit 0\n"
	// crossCheckReadVersionScript 是接在 read_version 函式定義後面的指令：以輸入重新導向把版號檔餵給 read_version，輸出它讀到的版號。
	crossCheckReadVersionScript = "\nread_version < \"$VERSION_FILE\"\n"
)

// 以下是 spec 範例表「pyproject versions」與延伸案例用的 pyproject.toml 內容。
// 每一份都是只有 [project] 區段的最小內容；版號檔的路徑取自 Backend CD 呼叫端的輸入 version_file。
const (
	// crossCheckSamePyproject 是只有一個 version = "3.0.6" 的 [project]：sed 與 tomllib 都讀到 3.0.6，步驟通過。
	crossCheckSamePyproject = "[project]\nname = \"backend\"\nversion = \"3.0.6\"\n"
	// crossCheckMisreadPyproject 是 spec 範例表的第二列：description 是多行字串，其中一行是 version = "9.9.9"，
	// 之後才是真正的 version，等號前是 Tab 而不是空白。sed 只認空白，所以只讀到字串裡的 9.9.9；tomllib 依 TOML 解析，讀到真正的 3.0.6。
	crossCheckMisreadPyproject = "[project]\nname = \"backend\"\ndescription = \"\"\"\nversion = \"9.9.9\"\n\"\"\"\nversion\t= \"3.0.6\"\n"
	// crossCheckUnparsablePyproject 是 sed 讀得到 3.0.6、但 tomllib 解析不了的內容 (description 後面沒有值，不是合法的 TOML)：步驟必須失敗。
	crossCheckUnparsablePyproject = "[project]\nname = \"backend\"\nversion = \"3.0.6\"\ndescription =\n"
	// crossCheckNoVersionPyproject 是 sed 讀得到 3.0.6 (在多行字串裡)、但 tomllib 看不到 project.version 的內容：步驟必須失敗。
	crossCheckNoVersionPyproject = "[project]\nname = \"backend\"\ndescription = \"\"\"\nversion = \"3.0.6\"\n\"\"\"\n"
	// crossCheckLineBreakPyproject 是 sed 讀到 3.0.6 (在多行字串裡)、tomllib 讀到的版號卻含有換行與一段像 workflow 命令的文字的內容：
	// 步驟必須失敗，而且錯誤訊息只能是一行 workflow 命令，不能讓版號裡的換行多出一行 ::notice:: 命令。TOML 裡的 \n 是跳脫寫法，tomllib 會把它還原成真正的換行。
	crossCheckLineBreakPyproject = "[project]\ndescription = \"\"\"\nversion = \"3.0.6\"\n\"\"\"\nversion\t= \"9.9.9\\n::notice::injected\"\n"
	// crossCheckTrailingLineBreakPyproject 是 sed 讀到 3.0.6 (在多行字串裡)、tomllib 讀到的版號是 3.0.6 加上結尾換行的內容：兩個值不同，步驟必須失敗。
	// shell 的 $(...) 會去掉輸出結尾的換行，腳本沒有另外保留的話，兩個值看起來相同而放行。
	crossCheckTrailingLineBreakPyproject = "[project]\ndescription = \"\"\"\nversion = \"3.0.6\"\n\"\"\"\nversion\t= \"3.0.6\\n\"\n"
)

// crossCheckRun 是執行一次腳本需要的設定。
type crossCheckRun struct {
	// script 是要執行的腳本全文：交叉比對步驟的 run，或 read_version 的定義加上讀版號的指令。
	script string
	// env 是腳本的環境變數 (名稱 -> 值)，只有這些再加上 isolatedEnv 的基本環境，不繼承目前行程的環境。
	env map[string]string
	// files 是工作目錄裡要先建立的檔案 (路徑以 / 分隔、從工作目錄起算 -> 內容)，沒有時可以是 nil。
	files map[string]string
	// fakePython 為 true 時，PATH 只有一個目錄，裡面只有假的 python3 (見 crossCheckFakePythonScript)，用來確認腳本有沒有執行 python3。
	fakePython bool
}

// crossCheckOutcome 是執行一次腳本的結果。
type crossCheckOutcome struct {
	// result 是 bash 的結束碼與輸出。
	result scriptResult
	// work 是腳本的工作目錄 (暫存目錄)，測試用它確認記號檔有沒有出現。
	work string
	// fakePythonCalled 表示假的 python3 有沒有被呼叫過；run.fakePython 是 false 時一律是 false。
	fakePythonCalled bool
}

// runCrossCheck 在全新的暫存目錄裡以 bash 執行 run.script，回傳結束碼、輸出、工作目錄，以及假的 python3 有沒有被呼叫。
// 暫存目錄裡有 root/work (腳本的工作目錄，有 run.files 的檔案)、root/home (HOME)、root/bin (放假的 python3，只有 run.fakePython 時才建立)，
// 以及 root/step.sh (腳本檔，放在工作目錄之外)。
// 檔案的路徑有些取自呼叫端 workflow 的輸入，寫檔前先確認它留在工作目錄底下：往上層移動 (..)、絕對路徑或空字串都直接讓測試失敗。
// bash 無法啟動、腳本逾時、結束後留下的子行程一直佔住輸出管線，或輸出超過上限 (輸出被截斷，不能斷言) (見 runCommand) 時，讓測試立刻失敗。
func runCrossCheck(t *testing.T, bash string, run crossCheckRun) crossCheckOutcome {
	t.Helper()
	root := t.TempDir()
	work, home := filepath.Join(root, "work"), filepath.Join(root, "home")
	for _, dir := range []string{work, home} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatalf("建立 %s 失敗：%v", dir, err)
		}
	}
	writeCrossCheckFiles(t, work, run.files)

	scriptPath := filepath.Join(root, "step.sh")
	if err := os.WriteFile(scriptPath, []byte(run.script), 0o600); err != nil {
		t.Fatalf("寫出步驟腳本失敗：%v", err)
	}

	// scriptEnv 是這次執行腳本的完整環境變數：隔離的基本環境，加上呼叫端給的變數；需要假的 python3 時，PATH 只有放它的 bin 目錄
	scriptEnv := isolatedEnv(root, home)
	fakeMarker := filepath.Join(root, "python3-called")
	if run.fakePython {
		bin := filepath.Join(root, "bin")
		if err := os.Mkdir(bin, 0o755); err != nil {
			t.Fatalf("建立 %s 失敗：%v", bin, err)
		}
		// 假的 python3 必須有執行權限
		if err := os.WriteFile(filepath.Join(bin, "python3"), []byte(crossCheckFakePythonScript), 0o755); err != nil {
			t.Fatalf("寫出假的 python3 失敗：%v", err)
		}
		scriptEnv = slices.DeleteFunc(scriptEnv, func(entry string) bool { return strings.HasPrefix(entry, "PATH=") })
		// PATH 只有放假的 python3 的目錄，不接測試機原本的 PATH：腳本改成呼叫 python、python3.12 或其他外部指令時，會因找不到指令而失敗，
		// 不會悄悄用到測試機上真正的 Python，讓「假的 python3 沒有被呼叫」誤判成「沒有執行 Python」
		scriptEnv = append(scriptEnv, "PATH="+bin, crossCheckFakePythonMarkerEnv+"="+fakeMarker)
	}
	for _, name := range slices.Sorted(maps.Keys(run.env)) {
		scriptEnv = append(scriptEnv, name+"="+run.env[name])
	}

	output, err := runCommand(t.Context(), defaultCommandLimits, work, scriptEnv, bash, "--noprofile", "--norc", "-eo", "pipefail", scriptPath)
	if err != nil {
		t.Fatalf("執行 %s 失敗：%v\n標準輸出：%s\n標準錯誤：%s", bash, err, output.Stdout, output.Stderr)
	}

	outcome := crossCheckOutcome{
		result: scriptResult{ExitCode: output.ExitCode, Stdout: splitLines(output.Stdout), Stderr: output.Stderr},
		work:   work,
	}
	if run.fakePython {
		_, statErr := os.Stat(fakeMarker)
		switch {
		case statErr == nil:
			outcome.fakePythonCalled = true
		case !os.IsNotExist(statErr):
			t.Fatalf("檢查假的 python3 的記號檔失敗：%v", statErr)
		}
	}
	return outcome
}

// writeCrossCheckFiles 在 dir 底下建立 files 列出的檔案 (路徑以 / 分隔、從 dir 起算 -> 內容)，需要的子目錄一併建立；files 可以是 nil。
// 路徑必須留在 dir 底下 (不能是空字串、絕對路徑或往上層移動)，否則讓測試立刻失敗，不建立也不覆寫 dir 以外的任何檔案。
func writeCrossCheckFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for _, path := range slices.Sorted(maps.Keys(files)) {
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

// runCrossCheckStep 在暫存目錄裡執行交叉比對步驟的 run 腳本，env 是步驟的環境變數 (名稱 -> 值)，鍵必須和 workflow 步驟宣告的 env 剛好相同；
// 步驟不是 run 步驟 (沒有腳本，空腳本會「成功」而且沒有輸出，讓測試空轉) 或 env 的鍵不同時，讓測試立刻失敗。
func runCrossCheckStep(t *testing.T, bash string, step stepView, env, files map[string]string, fakePython bool) crossCheckOutcome {
	t.Helper()
	if step.Run == "" {
		t.Fatalf("步驟 %q 必須是 run 步驟 (這個測試要執行它的腳本)，實際沒有 run 腳本", step.Name)
	}
	if given, declared := slices.Sorted(maps.Keys(env)), slices.Sorted(maps.Keys(step.Env)); !slices.Equal(given, declared) {
		t.Fatalf("步驟 %q 在 workflow 宣告的 env 是 %q，測試給定的是 %q：兩邊必須剛好相同，否則測試會拿缺值的環境變數執行腳本 (或漏給新增的變數)", step.Name, declared, given)
	}
	return runCrossCheck(t, bash, crossCheckRun{script: step.Run, env: env, files: files, fakePython: fakePython})
}

// requireTomllibPython 確認測試機有 python3，而且它載得進標準函式庫的 tomllib (Python 3.11 以上才有)，回傳 python3 的完整路徑。
// 以 -I 探測，和步驟使用 python3 的方式相同。
// 找不到或沒有 tomllib 時：在 CI (環境變數 CI 有值) 讓測試失敗，因為 GitHub 的 ubuntu-latest 內建 Python 3.12，找不到代表環境壞了，不能靜默通過；
// 在本機以 t.Skip 寫出原因，開發者的機器可能只有舊版 Python。
func requireTomllibPython(t *testing.T) string {
	t.Helper()
	problem := ""
	python, err := exec.LookPath("python3")
	if err != nil {
		problem = "找不到 python3"
	} else {
		root := t.TempDir()
		output, runErr := runCommand(t.Context(), defaultCommandLimits, root, isolatedEnv(root, root), python, "-I", "-c", "import tomllib")
		switch {
		case runErr != nil:
			t.Fatalf("執行 %s 來確認 tomllib 失敗：%v", python, runErr)
		case output.ExitCode != 0:
			problem = python + " 載不進 tomllib (Python 3.11 以上才有)"
		}
	}
	if problem == "" {
		return python
	}
	if os.Getenv("CI") != "" {
		t.Fatalf("CI 上的測試機必須有可用的 python3 與 tomllib (ubuntu-latest 內建 Python 3.12)，實際：%s", problem)
	}
	t.Skipf("%s，無法執行 Cross-check pyproject version with tomllib 步驟的腳本，略過這個行為測試", problem)
	return ""
}

// requireCrossCheckPasses 確認步驟以結束碼 0 結束，而且標準輸出與標準錯誤都沒有任何以 :: 開頭的行 (GitHub 會把這樣的行解析成 workflow 命令，通過時不能有 ::error:: 之類的標註)。
// 不是 0 時讓測試立刻失敗 (結束碼不對時，後面對輸出的檢查沒有意義)。
func requireCrossCheckPasses(t *testing.T, result scriptResult) {
	t.Helper()
	if result.ExitCode != 0 {
		t.Fatalf("步驟必須以結束碼 0 結束，實際：%v", result)
	}
	for _, line := range append(slices.Clone(result.Stdout), splitLines(result.Stderr)...) {
		if startsWithCommandKey(line) {
			t.Errorf("步驟通過時不能輸出任何 workflow 命令 (以 %s 開頭的行)，實際是 %q", commandKey, line)
		}
	}
}

// requireCrossCheckFails 確認步驟以非 0 的結束碼結束，標準輸出剛好一行 workflow 命令而且是 ::error::，而且那一行寫出 values 的每一個值 (版號檔路徑與版號)。
// 結束碼是 0 時讓測試立刻失敗 (步驟該擋下卻放行了)。
func requireCrossCheckFails(t *testing.T, result scriptResult, values ...string) {
	t.Helper()
	if result.ExitCode == 0 {
		t.Fatalf("步驟必須以非 0 的結束碼結束 (擋下版號讀不一致)，實際：%v", result)
	}
	requireOutputLines(t, result, validateErrorCommand)
	requireContains(t, result.Stdout[0], "失敗訊息", values...)
}

// crossCheckPyprojectCase 是 spec 範例表「pyproject versions」與延伸案例的一組版號檔內容。
type crossCheckPyprojectCase struct {
	// name 是子測試名稱，說明 [project] 是哪一種寫法。
	name string
	// pyproject 是版號檔的內容。
	pyproject string
	// wantSedVersion 是版號步驟的 read_version 必須讀到的版號：先確認 sed 真的讀到這個值，再把它交給交叉比對步驟。
	wantSedVersion string
	// wantPass 表示 tomllib 讀到的版號和 sed 讀到的相同，步驟預期通過；false 表示預期以 ::error:: 失敗。
	wantPass bool
	// wantMessageValues 是預期失敗時，錯誤訊息裡除了版號檔路徑之外還必須寫出的值 (版號)；通過時沒有。
	wantMessageValues []string
}

// crossCheckPyprojectCases 是步驟的 pyproject 案例：spec 範例表的兩列 (相同版號通過，sed 誤讀時失敗並寫出檔名與兩個版號)，
// 加上延伸案例 (tomllib 解析不了、tomllib 看不到 project.version、tomllib 讀到的版號中間含換行時錯誤訊息仍只有一行 workflow 命令、版號只有結尾多一個換行)。
var crossCheckPyprojectCases = []crossCheckPyprojectCase{
	{"same_version", crossCheckSamePyproject, "3.0.6", true, nil},
	{"sed_misreads_a_version_inside_a_multiline_string", crossCheckMisreadPyproject, "9.9.9", false, []string{"9.9.9", "3.0.6"}},
	{"tomllib_cannot_parse_the_file", crossCheckUnparsablePyproject, "3.0.6", false, []string{"3.0.6"}},
	{"tomllib_finds_no_project_version", crossCheckNoVersionPyproject, "3.0.6", false, []string{"3.0.6"}},
	{"tomllib_version_contains_a_line_break", crossCheckLineBreakPyproject, "3.0.6", false, []string{"3.0.6", "9.9.9"}},
	{"tomllib_version_ends_with_a_line_break", crossCheckTrailingLineBreakPyproject, "3.0.6", false, []string{"「3.0.6」", "「3.0.6?」"}},
}

// spectra-scenario: delivery-pipelines / Refuse a backend version that cannot be read consistently
// spectra-scenario: delivery-pipelines / Refuse a backend version that cannot be read consistently / pyproject versions
// spectra-scenario: delivery-pipelines / Ignore a tomllib module in the working directory
// spectra-scenario: delivery-pipelines / Skip the cross-check for plain-text version files
// TestDeployComponentCrossCheckRejectsMisreadPyprojectVersion 實際執行 Cross-check pyproject version with tomllib 步驟 (build job，緊接在版號步驟之後)，確認：
//   - pyproject_versions：每個案例都先以版號步驟真正的 read_version 在同一份版號檔上讀出 sed 的版號 (必須剛好是案例預期的值)，再把它當成版號步驟的輸出交給交叉比對步驟：
//     相同版號 (spec 範例表第一列) 通過，結束碼 0 而且沒有 workflow 命令；
//     sed 誤讀 (spec 範例表第二列：多行字串裡有 version = "9.9.9"，真正的 version 之前是 Tab) 時，sed 讀到 9.9.9、tomllib 讀到 3.0.6，步驟以非 0 結束碼失敗，
//     標準輸出剛好一行 ::error::，寫出版號檔路徑 (取自 Backend CD 呼叫端的輸入) 與兩個版號；
//     延伸案例：tomllib 解析不了、看不到 project.version 時一樣失敗，並寫出版號檔路徑與 sed 讀到的版號；tomllib 讀到的版號含換行時，錯誤訊息仍只有一行 workflow 命令；
//   - tomllib_module_in_working_directory：工作目錄放一個 tomllib.py (被載入時會寫出記號檔)，步驟仍通過，記號檔不存在 (-I 讓 Python 不從工作目錄載入模組)；
//     同一個工作目錄以不加 -I 的 python3 -c 載入 tomllib 時，記號檔會出現 (控制組，確認這個檢查真的偵測得到載入)；
//   - not_pyproject：版號檔的讀取方式是 plain-text (Platform CD 的 infra/platform/VERSION) 或 package-json 時，步驟成功結束而且沒有執行 python3
//     (PATH 只有會寫記號的假 python3，記號沒有出現)；控制組：同一個假 python3 在 pyproject 時會被呼叫。
//
// 步驟還不存在時 (加步驟之前)，mustStepByName 找不到它，整個測試立刻失敗，sed 誤讀的失敗案例沒有任何步驟會擋下；
// 把步驟的 python3 -I -c 暫時改成 python3 -c，tomllib_module_in_working_directory 就會失敗 (工作目錄的 tomllib.py 被載入，記號檔出現，步驟也因為讀不到版號而失敗)。
func TestDeployComponentCrossCheckRejectsMisreadPyprojectVersion(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("找不到 bash，無法執行 workflow 步驟的腳本，略過這個行為測試：%v", err)
	}
	python := requireTomllibPython(t)

	_, steps := loadBackendCD(t)
	step := mustStepByName(t, steps["build"], "build", pyprojectCrossCheckStepName)
	versionStep := mustStepByID(t, steps["build"], "build", "version")
	readVersion, found := readVersionDefinition(versionStep.Run)
	if !found {
		t.Fatalf("build job 的版號步驟找不到 read_version 函式的定義 (從 read_version() { 到單獨一行的 })，無法確認 sed 讀到什麼")
	}
	inputs := backendCallerInputs(t)
	if inputs["version_format"] != pyprojectCrossCheckFormat {
		t.Fatalf("Backend CD 呼叫端的 version_format 必須是 %s，實際是 %q", pyprojectCrossCheckFormat, inputs["version_format"])
	}
	versionFile := inputs["version_file"]

	// stepEnv 回傳交叉比對步驟的 env：版號檔的路徑與讀取方式，加上 sed 讀到的版號
	stepEnv := func(file, format, sedVersion string) map[string]string {
		return map[string]string{"VERSION_FILE": file, "VERSION_FORMAT": format, "SED_VERSION": sedVersion}
	}

	t.Run("pyproject_versions", func(t *testing.T) {
		for _, c := range crossCheckPyprojectCases {
			t.Run(c.name, func(t *testing.T) {
				files := map[string]string{versionFile: c.pyproject}

				// 先以版號步驟真正的 read_version 讀出 sed 的版號：這一步證明案例確實是「sed 讀到這個值」，不是測試自己假設的
				read := runCrossCheck(t, bash, crossCheckRun{
					script: readVersion + crossCheckReadVersionScript,
					env:    map[string]string{"VERSION_FILE": versionFile, "VERSION_FORMAT": pyprojectCrossCheckFormat},
					files:  files,
				})
				if read.result.ExitCode != 0 || len(read.result.Stdout) != 1 || read.result.Stdout[0] != c.wantSedVersion {
					t.Fatalf("版號步驟的 read_version 必須剛好讀到一行 %s，實際：%v", c.wantSedVersion, read.result)
				}

				outcome := runCrossCheckStep(t, bash, step, stepEnv(versionFile, pyprojectCrossCheckFormat, read.result.Stdout[0]), files, false)
				if c.wantPass {
					requireCrossCheckPasses(t, outcome.result)
					return
				}
				requireCrossCheckFails(t, outcome.result, slices.Concat([]string{versionFile}, c.wantMessageValues)...)
			})
		}
	})

	t.Run("tomllib_module_in_working_directory", func(t *testing.T) {
		files := map[string]string{
			// 版號檔：sed 與 tomllib 讀到的都是 3.0.6，只有 tomllib.py 會讓步驟失敗
			versionFile: crossCheckSamePyproject,
			// 工作目錄裡的 tomllib.py：被載入時寫出記號檔
			"tomllib.py": crossCheckShadowModule,
		}
		outcome := runCrossCheckStep(t, bash, step, stepEnv(versionFile, pyprojectCrossCheckFormat, "3.0.6"), files, false)
		requireCrossCheckPasses(t, outcome.result)
		if _, err := os.Stat(filepath.Join(outcome.work, crossCheckMarkerFile)); !os.IsNotExist(err) {
			t.Errorf("工作目錄的 tomllib.py 被載入了 (記號檔 %s 出現，檢查錯誤：%v)：步驟必須以 python3 -I -c 執行，不從工作目錄載入模組", crossCheckMarkerFile, err)
		}

		// 控制組：同一個工作目錄以不加 -I 的 python3 -c 載入 tomllib，tomllib.py 會被執行，記號檔出現。
		// 這確認上面「記號檔不存在」真的是 -I 的效果，而不是這個測試的環境載入不了工作目錄的模組
		control := t.TempDir()
		writeCrossCheckFiles(t, control, map[string]string{"tomllib.py": crossCheckShadowModule})
		output, err := runCommand(t.Context(), defaultCommandLimits, control, isolatedEnv(control, control), python, "-c", "import tomllib")
		if err != nil {
			t.Fatalf("執行 %s 來做控制組失敗：%v", python, err)
		}
		if output.ExitCode != 0 {
			t.Fatalf("控制組的 python3 -c \"import tomllib\" 必須成功 (載入的是工作目錄的 tomllib.py)，實際結束碼 %d，標準錯誤：%s", output.ExitCode, output.Stderr)
		}
		if _, err := os.Stat(filepath.Join(control, crossCheckMarkerFile)); err != nil {
			t.Fatalf("控制組：不加 -I 的 python3 -c 應該會載入工作目錄的 tomllib.py 並寫出記號檔 %s，實際沒有 (%v)：這個測試偵測不到 tomllib.py 被載入", crossCheckMarkerFile, err)
		}
	})

	t.Run("not_pyproject", func(t *testing.T) {
		platformInputs := platformCallerInputs(t)
		cases := []struct {
			// name 是子測試名稱，說明是哪一種讀取方式的版號檔。
			name string
			// file 是版號檔的路徑 (步驟 env 的 VERSION_FILE)。
			file string
			// format 是版號檔的讀取方式 (步驟 env 的 VERSION_FORMAT)，不是 pyproject。
			format string
			// content 是版號檔的內容。
			content string
			// version 是版號步驟讀到的版號 (步驟 env 的 SED_VERSION)。
			version string
		}{
			{"plain_text", platformInputs["version_file"], platformInputs["version_format"], "1.0.0\n", "1.0.0"},
			{"package_json", webCDVersionFile, "package-json", "{\n  \"name\": \"web\",\n  \"version\": \"1.8.2\"\n}\n", "1.8.2"},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				if c.format == pyprojectCrossCheckFormat {
					t.Fatalf("這個案例的讀取方式必須不是 %s，實際是 %q", pyprojectCrossCheckFormat, c.format)
				}
				outcome := runCrossCheckStep(t, bash, step, stepEnv(c.file, c.format, c.version), map[string]string{c.file: c.content}, true)
				requireCrossCheckPasses(t, outcome.result)
				if outcome.fakePythonCalled {
					t.Errorf("版號檔的讀取方式是 %s 時，步驟不能執行 python3 (不比對)", c.format)
				}
			})
		}

		// 控制組：同一個假的 python3，在讀取方式是 pyproject 時會被呼叫。這確認上面「沒有執行 python3」是步驟沒有執行，不是假的 python3 沒有生效
		outcome := runCrossCheckStep(t, bash, step, stepEnv(versionFile, pyprojectCrossCheckFormat, "3.0.6"), map[string]string{versionFile: crossCheckSamePyproject}, true)
		if !outcome.fakePythonCalled {
			t.Errorf("控制組：版號檔的讀取方式是 %s 時，步驟必須執行 python3 (PATH 只有假的 python3)，實際沒有被呼叫：這個測試偵測不到 python3 被執行", pyprojectCrossCheckFormat)
		}
	})
}
