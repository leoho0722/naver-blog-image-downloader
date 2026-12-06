package workflows

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 這個檔案的測試會真的執行 workflow 步驟裡的 shell 腳本，是 repo 裡第一個執行外部程式的測試。
//
// 為什麼要執行：同資料夾其他測試讀的是腳本的「文字」，只能確認結構沒被改壞 (例如會失敗的指令只寫在 if 的條件裡)，
// 看不到分支實際輸出了什麼：warning 有沒有寫出 main 宣告的版號與缺少的 tag，略過說明替每個路徑算出幾個 commit。
// 這兩個步驟輸出什麼完全由分支決定，所以改成在臨時 git repo 裡真的跑一次，檢查結束碼與輸出。
//
// 做法：
//   - 從 deploy-backend-component.yml 的 build job 依步驟名稱取出 run 腳本 (Warn if main's version is unreleased 與 Report skipped release)；
//   - 在 t.TempDir() 建立臨時 git repo：一個當「遠端」(origin)，另一個是它的 clone，clone 裡有 origin/main 與 tag，
//     和 GitHub 上 checkout 完整歷史之後的樣子相同，clone 檢查的是某個已發布的 commit (detached HEAD)；
//   - 步驟 env 的值由測試直接給定 (${{ }} 運算式只有 GitHub 會展開)，而且 env 的鍵必須和 workflow 步驟宣告的剛好相同，
//     之後有人替步驟新增環境變數時，測試會立刻失敗，不會拿缺值的環境變數跑過；
//   - 以 GitHub 對 shell: bash 使用的 bash --noprofile --norc -eo pipefail 執行腳本檔。
//
// 斷言的對象是 GitHub 會解析的 workflow 命令 (::warning::、::notice::)、填進去的值 (版號、tag、路徑、commit 數)、行數與順序、結束碼，
// 不比對整句措辭，所以句子改寫不會讓測試失敗。唯一的例外是 commit 數：略過說明的「沒有變更」與「有變更」兩個分支沒有其他標記可以分辨，
// 只能取出「<數字> 個 commit」的數字 (見 commitCountPattern)。
//
// 依賴與隔離：需要 bash 與 git (GitHub 的 ubuntu runner 都有，不需要網路)，找不到時以 t.Skip 寫出原因，不會靜默通過。
// 所有指令都只在 t.TempDir() 底下執行；環境變數不整份繼承，只帶 PATH 與 isolatedEnv 列出的幾個，
// 不讀使用者與系統的 git 設定、不簽章、只用本機路徑 clone (不連網)，所以不會碰到真正的 repo，結果也不受開發者機器的設定影響。

const (
	// skipStepsJob 是兩個略過步驟所在的 job 名稱。
	skipStepsJob = "build"
	// reportSkippedStepName 是 build job 裡輸出略過說明的步驟名稱。
	reportSkippedStepName = "Report skipped release"
	// scriptTimeout 是單一個 git 指令或一次步驟腳本最久可以執行的時間，超過就終止並視為失敗，避免測試卡住。
	scriptTimeout = 60 * time.Second
	// warningCommandPrefix 是 GitHub 解析的 warning 命令的開頭，輸出的一行以它開頭才會顯示成 warning。
	warningCommandPrefix = "::warning::"
	// noticeCommandPrefix 是 GitHub 解析的 notice 命令的開頭，輸出的一行以它開頭才會顯示成 notice。
	noticeCommandPrefix = "::notice::"
	// otherLineTagPrefix 是「另一條發版線」的 tag 前綴，用來確認 main 的版號只有別條發版線的 tag 時，仍然要提醒。
	otherLineTagPrefix = "other-line-v"
)

// 以下是 Report skipped release 步驟的測試 repo 用到的固定內容，三個路徑就是 Backend CD 呼叫端傳入的 skip_notice_paths。
const (
	// reportTag 是測試 repo 已經發布的 tag，也是步驟 env 的 TAG。
	reportTag = "backend-v2.0.2"
	// reportBackendDir 是後端程式的目錄，第一個要留意的路徑。
	reportBackendDir = "apps/backend"
	// reportBackendFile 是後端目錄底下的一個程式檔，改它就算改到 reportBackendDir。
	reportBackendFile = "apps/backend/app/main.py"
	// reportTemplate 是 photo-resources 模板，第二個要留意的路徑。
	reportTemplate = "infra/photo-resources.yaml"
	// reportParameterFile 是 photo-resources 的正式參數檔，第三個要留意的路徑。
	reportParameterFile = "infra/params/prod-photo-resources.json"
)

// gitBaseArgs 是每個 git 指令都帶的全域選項：commit 需要的名字與信箱 (信箱用保留網域 .invalid，不會是真人)，
// 以及 commit 與 tag 都不簽章 (測試 repo 沒有金鑰，tag 一律是 lightweight tag)。
var gitBaseArgs = []string{
	"-c", "user.name=tester",
	"-c", "user.email=tester@example.invalid",
	"-c", "commit.gpgsign=false",
	"-c", "tag.gpgsign=false",
}

// commitCountPattern 取出略過說明裡「<數字> 個 commit」的數字，第一個括號是數字。
// 這是整個檔案裡唯一用到措辭的地方：「路徑沒有變更」與「路徑有變更」兩種輸出沒有其他固定標記可以分辨，
// 只能看有沒有寫出 commit 數；只取「數字加個 commit」，其餘文字怎麼改寫都不影響。
var commitCountPattern = regexp.MustCompile(`([0-9]+) 個 commit`)

// scriptTools 是執行步驟腳本需要的兩個外部程式的路徑。
type scriptTools struct {
	// bash 是 bash 的完整路徑，用來執行步驟腳本。
	bash string
	// git 是 git 的完整路徑，用來建立測試 repo。
	git string
}

// requireScriptTools 找出 bash 與 git 的路徑；任何一個找不到時以 t.Skip 結束測試並寫出原因，不讓測試靜默通過。
func requireScriptTools(t *testing.T) scriptTools {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("找不到 bash，無法執行 workflow 步驟的腳本，略過這個行為測試：%v", err)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skipf("找不到 git，無法建立臨時 repo 來執行 workflow 步驟的腳本，略過這個行為測試：%v", err)
	}
	return scriptTools{bash: bash, git: git}
}

// isolatedEnv 組出執行 git 與步驟腳本用的環境變數，不繼承目前行程的環境，只帶下面幾個：
//   - PATH：讓 git、sed 等指令找得到；
//   - HOME：指到測試的臨時目錄，不會讀到使用者的設定檔；
//   - GIT_CONFIG_NOSYSTEM 與 GIT_CONFIG_GLOBAL：不讀系統與使用者的 git 設定 (例如簽章、hooks、別名)；
//   - LC_ALL=C：語言固定成 C，輸出與排序不隨開發者機器的語系改變 (版號檔只有 ASCII，輸出的中文由 bash 原樣傳出，不受影響)；
//   - GIT_CEILING_DIRECTORIES：git 找 repo 時不往測試根目錄的上層找，萬一臨時目錄裡沒有 repo，也不會誤用外面真正的 repo。
func isolatedEnv(root, home string) []string {
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"LC_ALL=C",
		"GIT_CEILING_DIRECTORIES=" + filepath.Dir(root),
	}
}

// splitLines 把輸出切成一行一項 (去掉結尾的換行)；完全沒有輸出時回傳空的清單。
func splitLines(output string) []string {
	if output == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(output, "\n"), "\n")
}

// scriptResult 是步驟腳本執行完的結果。
type scriptResult struct {
	// ExitCode 是 bash 結束時的結束碼。
	ExitCode int
	// Stdout 是腳本寫到標準輸出的每一行 (GitHub 只從標準輸出解析 workflow 命令)；沒有任何輸出時是空的。
	Stdout []string
	// Stderr 是腳本寫到標準錯誤的全文，只用在失敗訊息，測試不對它斷言 (git 找不到檔案時印出錯誤是正常的)。
	Stderr string
}

// String 把結果寫成一段文字，讓失敗訊息看得到結束碼與兩個輸出。
func (r scriptResult) String() string {
	return fmt.Sprintf("結束碼 %d；標準輸出 %q；標準錯誤 %q", r.ExitCode, r.Stdout, r.Stderr)
}

// repoFixture 是一組臨時 git repo：origin 是「遠端」，clone 是它的 clone，步驟腳本在 clone 裡執行。
type repoFixture struct {
	// t 是建立這組 repo 的測試，失敗訊息與暫存目錄都屬於它。
	t *testing.T
	// tools 是 bash 與 git 的路徑。
	tools scriptTools
	// root 是這組 repo 的根目錄 (t.TempDir())，origin、clone、home 與腳本檔都放在它底下。
	root string
	// env 是執行 git 與步驟腳本的基本環境變數 (見 isolatedEnv)，步驟自己的 env 另外加上去。
	env []string
	// origin 是「遠端」repo 的目錄，commit 與 tag 都建立在這裡。
	origin string
	// clone 是 origin 的 clone 的目錄，cloneAt 之後才存在；步驟腳本以它當工作目錄。
	clone string
}

// newRepoFixture 在 t.TempDir() 建立一個空的「遠端」repo (分支 main)；clone 要等 commit 與 tag 都建好之後再由 cloneAt 建立。
func newRepoFixture(t *testing.T, tools scriptTools) *repoFixture {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	if err := os.Mkdir(home, 0o755); err != nil {
		t.Fatalf("建立 HOME 目錄失敗：%v", err)
	}
	f := &repoFixture{
		t:      t,
		tools:  tools,
		root:   root,
		env:    isolatedEnv(root, home),
		origin: filepath.Join(root, "origin"),
		clone:  filepath.Join(root, "clone"),
	}
	if err := os.Mkdir(f.origin, 0o755); err != nil {
		t.Fatalf("建立遠端 repo 的目錄失敗：%v", err)
	}
	f.git(f.origin, "init", "--quiet", "-b", "main")
	return f
}

// git 在 dir 目錄執行一個 git 指令 (帶 gitBaseArgs 與隔離的環境)，回傳去掉前後空白的標準輸出；指令失敗時讓測試立刻失敗。
// dir 一律是這組 repo 的臨時目錄，絕不是真正的 repo。
func (f *repoFixture) git(dir string, args ...string) string {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(f.t.Context(), scriptTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, f.tools.git, slices.Concat(gitBaseArgs, args)...)
	cmd.Dir = dir
	cmd.Env = f.env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		f.t.Fatalf("在 %s 執行 git %s 失敗：%v\n標準輸出：%s\n標準錯誤：%s", dir, strings.Join(args, " "), err, stdout.String(), stderr.String())
	}
	return strings.TrimSpace(stdout.String())
}

// writeFile 在「遠端」repo 寫出一個檔案 (需要的子目錄一併建立)，path 以 / 分隔、從 repo 根目錄起算。
func (f *repoFixture) writeFile(path, content string) {
	f.t.Helper()
	full := filepath.Join(f.origin, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		f.t.Fatalf("建立 %s 的目錄失敗：%v", path, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		f.t.Fatalf("寫出 %s 失敗：%v", path, err)
	}
}

// commit 在「遠端」repo 的 main 建立一個 commit：先寫出 files (路徑 -> 內容)，再刪除 removals 列出的檔案，
// 然後把這些變更一起提交，回傳新 commit 的完整 SHA。
func (f *repoFixture) commit(message string, files map[string]string, removals ...string) string {
	f.t.Helper()
	for _, path := range slices.Sorted(maps.Keys(files)) {
		f.writeFile(path, files[path])
	}
	for _, path := range removals {
		if err := os.Remove(filepath.Join(f.origin, filepath.FromSlash(path))); err != nil {
			f.t.Fatalf("刪除 %s 失敗：%v", path, err)
		}
	}
	f.git(f.origin, "add", "--all")
	f.git(f.origin, "commit", "--quiet", "--message", message)
	return f.git(f.origin, "rev-parse", "HEAD")
}

// tag 在「遠端」repo 的 revision 打上一個 lightweight tag (沒有訊息、不簽章)。
func (f *repoFixture) tag(name, revision string) {
	f.t.Helper()
	f.git(f.origin, "tag", name, revision)
}

// cloneAt 把「遠端」repo clone 到 f.clone (只用本機路徑，不連網；clone 之後就有 origin/main 與所有 tag)，
// 再以 detached HEAD 切到 revision，樣子和 GitHub 上 checkout 觸發 run 的那個 commit 相同。
func (f *repoFixture) cloneAt(revision string) {
	f.t.Helper()
	f.git(f.root, "clone", "--quiet", f.origin, f.clone)
	f.git(f.clone, "checkout", "--quiet", "--detach", revision)
}

// run 在 clone 裡執行步驟的 run 腳本：env 是測試給定的步驟環境變數，鍵必須和 workflow 步驟宣告的 env 剛好相同；
// 腳本寫成檔案 (放在 clone 之外，不會變成 repo 的內容)，以 bash --noprofile --norc -eo pipefail 執行，
// 和 GitHub 對 shell: bash 的作法相同。回傳結束碼與輸出；bash 無法啟動時讓測試立刻失敗。
func (f *repoFixture) run(step stepView, env map[string]string) scriptResult {
	f.t.Helper()
	if step.Run == "" {
		f.t.Fatalf("步驟 %q 沒有 run 腳本，無法執行", step.Name)
	}
	if given, declared := slices.Sorted(maps.Keys(env)), slices.Sorted(maps.Keys(step.Env)); !slices.Equal(given, declared) {
		f.t.Fatalf("步驟 %q 在 workflow 宣告的 env 是 %q，測試給定的是 %q：兩邊必須剛好相同，否則測試會拿缺值的環境變數執行腳本 (或漏給新增的變數)", step.Name, declared, given)
	}

	scriptPath := filepath.Join(f.root, "step.sh")
	if err := os.WriteFile(scriptPath, []byte(step.Run), 0o600); err != nil {
		f.t.Fatalf("寫出步驟腳本失敗：%v", err)
	}
	ctx, cancel := context.WithTimeout(f.t.Context(), scriptTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, f.tools.bash, "--noprofile", "--norc", "-eo", "pipefail", scriptPath)
	cmd.Dir = f.clone
	cmd.Env = slices.Clone(f.env)
	for _, name := range slices.Sorted(maps.Keys(env)) {
		cmd.Env = append(cmd.Env, name+"="+env[name])
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	result := scriptResult{}
	err := cmd.Run()
	var exitError *exec.ExitError
	switch {
	case err == nil:
		// 結束碼 0
	case errors.As(err, &exitError):
		result.ExitCode = exitError.ExitCode()
	default:
		f.t.Fatalf("無法執行 %s 來跑步驟 %q：%v", f.tools.bash, step.Name, err)
	}
	result.Stdout = splitLines(stdout.String())
	result.Stderr = stderr.String()
	return result
}

// loadSkipStep 從 Backend CD 的 reusable workflow 的 build job，依名稱取出一個略過步驟，找不到或不是 run 步驟時讓測試立刻失敗。
func loadSkipStep(t *testing.T, name string) stepView {
	t.Helper()
	_, steps := loadBackendCD(t)
	step := mustStepByName(t, steps[skipStepsJob], skipStepsJob, name)
	if step.Run == "" {
		t.Fatalf("job %s 的步驟 %q 必須是 run 步驟 (這個測試要執行它的腳本)", skipStepsJob, name)
	}
	return step
}

// requireSuccess 確認腳本以結束碼 0 結束；不是 0 時讓測試立刻失敗 (結束碼不對時，後面對輸出的檢查沒有意義)。
func (r scriptResult) requireSuccess(t *testing.T) {
	t.Helper()
	if r.ExitCode != 0 {
		t.Fatalf("步驟必須以結束碼 0 結束 (略過與提醒都不能讓 run 失敗)，實際：%v", r)
	}
}

// requireOutputLines 確認標準輸出剛好有 len(prefixes) 行，而且第 i 行以 prefixes[i] 開頭 (workflow 命令)；
// 不傳 prefixes 代表整個步驟沒有任何輸出。行數不對時讓測試立刻失敗，之後可以放心取用 result.Stdout 的各行。
func requireOutputLines(t *testing.T, result scriptResult, prefixes ...string) {
	t.Helper()
	if len(result.Stdout) != len(prefixes) {
		t.Fatalf("標準輸出必須剛好 %d 行，實際有 %d 行：%v", len(prefixes), len(result.Stdout), result)
	}
	for i, prefix := range prefixes {
		if !strings.HasPrefix(result.Stdout[i], prefix) {
			t.Errorf("標準輸出的第 %d 行必須以 %s 開頭 (GitHub 才會解析成 workflow 命令)，實際是 %q", i+1, prefix, result.Stdout[i])
		}
	}
}

// requireContains 確認一行輸出把每個 values 都寫了出來；subject 說明是哪一行，只用在失敗訊息。
func requireContains(t *testing.T, line, subject string, values ...string) {
	t.Helper()
	for _, value := range values {
		if !strings.Contains(line, value) {
			t.Errorf("%s必須寫出 %q，實際是 %q", subject, value, line)
		}
	}
}

// versionFileKind 描述一種版號檔，以及測試用的兩個版號：已發布的版號與 main 上較新的版號。
type versionFileKind struct {
	// name 是子測試名稱，也是版號檔的種類。
	name string
	// path 是版號檔的路徑 (步驟 env 的 VERSION_FILE)。
	path string
	// format 是版號檔的讀取方式 (步驟 env 的 VERSION_FORMAT)。
	format string
	// tagPrefix 是這條發版線的 tag 前綴 (步驟 env 的 TAG_PREFIX)。
	tagPrefix string
	// released 是已發布的版號：有 tag，也是被檢查的 commit 宣告的版號。
	released string
	// next 是 main 上較新的版號。
	next string
	// render 把一個版號寫成這種版號檔的完整內容。
	render func(version string) string
	// unreadable 是這種版號檔裡「不是三段版號」的內容，步驟讀不出版號。
	unreadable string
}

// warnVersionFileKinds 是 Warn 步驟的測試涵蓋的兩種版號檔：
// pyproject (Backend CD：apps/backend/pyproject.toml、backend-v，只讀 [project] 區段雙引號的 version)
// 與純文字 (Platform CD：infra/platform/VERSION、platform-v，第一行就是版號)。
var warnVersionFileKinds = []versionFileKind{
	{
		name:       "pyproject",
		path:       "apps/backend/pyproject.toml",
		format:     "pyproject",
		tagPrefix:  "backend-v",
		released:   "2.0.2",
		next:       "2.0.3",
		render:     func(version string) string { return "[project]\nname = \"backend\"\nversion = \"" + version + "\"\n" },
		unreadable: "[project]\nname = \"backend\"\nversion = '2.0.3'\n",
	},
	{
		name:       "plain-text",
		path:       platformVersionFile,
		format:     platformVersionFormat,
		tagPrefix:  platformTagPrefix,
		released:   "1.0.0",
		next:       "1.0.1",
		render:     func(version string) string { return version + "\n" },
		unreadable: "v1.0.1\n",
	},
}

// stepEnv 回傳 Warn 步驟的 env：版號檔路徑、讀取方式與 tag 前綴。
func (k versionFileKind) stepEnv() map[string]string {
	return map[string]string{
		"VERSION_FILE":   k.path,
		"VERSION_FORMAT": k.format,
		"TAG_PREFIX":     k.tagPrefix,
	}
}

// mainChange 是「已發布的 commit 之後，main 上的版號檔變成什麼樣子」。
type mainChange int

const (
	// mainDeclaresUntaggedVersion 是 main 宣告了較新的版號，而且沒有任何 tag。
	mainDeclaresUntaggedVersion mainChange = iota
	// mainDeclaresTaggedVersion 是 main 宣告了較新的版號，而且這條發版線已經有它的 tag。
	mainDeclaresTaggedVersion
	// mainDeclaresVersionWithOtherLineTag 是 main 宣告了較新的版號，只有另一條發版線有同版號的 tag (前綴不同)，這條發版線沒有。
	mainDeclaresVersionWithOtherLineTag
	// mainDeletesVersionFile 是 main 把版號檔刪掉了。
	mainDeletesVersionFile
	// mainDeclaresUnreadableVersion 是 main 的版號檔不是三段版號 (內容見 versionFileKind 的 unreadable)。
	mainDeclaresUnreadableVersion
)

// newWarnFixture 建立 Warn 步驟的測試 repo：第一個 commit 宣告已發布的版號並打上它的 tag (前綴加版號)，
// 第二個 commit (main 的最新 commit) 依 change 改變版號檔，clone 之後檢查的是第一個 commit (detached HEAD)，
// 也就是「宣告已發布版號、因而被略過的那個 commit」。
func newWarnFixture(t *testing.T, tools scriptTools, kind versionFileKind, change mainChange) *repoFixture {
	t.Helper()
	f := newRepoFixture(t, tools)
	released := f.commit("release "+kind.released, map[string]string{kind.path: kind.render(kind.released)})
	f.tag(kind.tagPrefix+kind.released, released)

	switch change {
	case mainDeclaresUntaggedVersion:
		f.commit("bump to "+kind.next, map[string]string{kind.path: kind.render(kind.next)})
	case mainDeclaresTaggedVersion:
		tip := f.commit("bump to "+kind.next, map[string]string{kind.path: kind.render(kind.next)})
		f.tag(kind.tagPrefix+kind.next, tip)
	case mainDeclaresVersionWithOtherLineTag:
		tip := f.commit("bump to "+kind.next, map[string]string{kind.path: kind.render(kind.next)})
		f.tag(otherLineTagPrefix+kind.next, tip)
	case mainDeletesVersionFile:
		f.commit("delete the version file", nil, kind.path)
	case mainDeclaresUnreadableVersion:
		f.commit("write an unreadable version", map[string]string{kind.path: kind.unreadable})
	default:
		t.Fatalf("不認識的 main 變更：%d", change)
	}
	f.cloneAt(released)
	return f
}

// spectra-scenario: delivery-pipelines / Warn after a skipped run replaces a waiting deployment
// spectra-scenario: delivery-pipelines / Warn after a skipped run replaces a waiting deployment / Main declares 2.0.3 after backend-v2.0.2
// TestSkipStepWarnReportsUnreleasedMainVersion 實際執行 Warn if main's version is unreleased 步驟，確認 main 宣告的版號沒有 tag 時：
// 結束碼 0 (略過照常成功)、標準輸出剛好一行 ::warning::，而且寫出 main 宣告的版號與缺少的 tag (前綴加版號)。
// pyproject 的案例就是 Example Main declares 2.0.3 after backend-v2.0.2 (backend-v2.0.2 存在、main 的 apps/backend/pyproject.toml 宣告 2.0.3、
// 沒有 backend-v2.0.3，檢查宣告 2.0.2 的 commit)；純文字的版號檔 (infra/platform/VERSION、platform-v) 也是同樣的結果。
// 另外確認只有「另一條發版線」有同版號的 tag 時仍然要提醒：比對的是完整的 tag (同一個前綴)，不是只看版號。
func TestSkipStepWarnReportsUnreleasedMainVersion(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadSkipStep(t, backendWarnStepName)

	// cases 是 main 宣告的版號沒有這條發版線的 tag 的兩種情況
	cases := []struct {
		// name 是子測試名稱。
		name string
		// change 是 main 的版號檔變成什麼樣子。
		change mainChange
	}{
		{"untagged", mainDeclaresUntaggedVersion},
		{"only-other-line-tag", mainDeclaresVersionWithOtherLineTag},
	}
	for _, kind := range warnVersionFileKinds {
		t.Run(kind.name, func(t *testing.T) {
			for _, c := range cases {
				t.Run(c.name, func(t *testing.T) {
					f := newWarnFixture(t, tools, kind, c.change)
					result := f.run(step, kind.stepEnv())

					result.requireSuccess(t)
					requireOutputLines(t, result, warningCommandPrefix)
					requireContains(t, result.Stdout[0], "warning 的內容", kind.next, kind.tagPrefix+kind.next)
				})
			}
		})
	}
}

// spectra-scenario: delivery-pipelines / Stay quiet when the version on main is released
// TestSkipStepWarnStaysQuietWhenMainVersionIsReleased 實際執行 Warn if main's version is unreleased 步驟，確認 main 宣告的版號已經有 tag 時：
// 結束碼 0，而且沒有任何輸出 (略過說明由 Report skipped release 步驟輸出，這個步驟不能再提醒沒有部署的版號)；pyproject 與純文字兩種版號檔都涵蓋。
func TestSkipStepWarnStaysQuietWhenMainVersionIsReleased(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadSkipStep(t, backendWarnStepName)

	for _, kind := range warnVersionFileKinds {
		t.Run(kind.name, func(t *testing.T) {
			f := newWarnFixture(t, tools, kind, mainDeclaresTaggedVersion)
			result := f.run(step, kind.stepEnv())

			result.requireSuccess(t)
			requireOutputLines(t, result)
		})
	}
}

// spectra-scenario: delivery-pipelines / Warn when the version on main cannot be read
// TestSkipStepWarnReportsUnreadableMainVersion 實際執行 Warn if main's version is unreleased 步驟，
// 確認 main 的版號檔讀不出三段版號時 (檔案不存在，或內容不是三段版號：pyproject 用單引號書寫、純文字寫成 v1.0.1)：
// 結束碼 0 (略過照常成功)、標準輸出剛好一行 ::warning::，而且寫出版號檔的路徑。
func TestSkipStepWarnReportsUnreadableMainVersion(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadSkipStep(t, backendWarnStepName)

	// cases 是 main 的版號檔讀不出三段版號的兩種情況
	cases := []struct {
		// name 是子測試名稱。
		name string
		// change 是 main 的版號檔變成什麼樣子。
		change mainChange
	}{
		{"missing-file", mainDeletesVersionFile},
		{"not-three-part", mainDeclaresUnreadableVersion},
	}
	for _, kind := range warnVersionFileKinds {
		t.Run(kind.name, func(t *testing.T) {
			for _, c := range cases {
				t.Run(c.name, func(t *testing.T) {
					f := newWarnFixture(t, tools, kind, c.change)
					result := f.run(step, kind.stepEnv())

					result.requireSuccess(t)
					requireOutputLines(t, result, warningCommandPrefix)
					requireContains(t, result.Stdout[0], "warning 的內容", kind.path)
				})
			}
		})
	}
}

// newReportFixture 建立 Report skipped release 步驟的測試 repo：第一個 commit 建立三個要留意的路徑底下的檔案 (reportBackendFile 在 reportBackendDir 底下)，
// 並打上 reportTag；之後 commitsAfterTag 的每一個 map (路徑 -> 新內容) 各建立一個 commit；clone 之後 HEAD 停在最後一個 commit。
func newReportFixture(t *testing.T, tools scriptTools, commitsAfterTag ...map[string]string) *repoFixture {
	t.Helper()
	f := newRepoFixture(t, tools)
	head := f.commit("release 2.0.2", map[string]string{
		"apps/backend/pyproject.toml": "[project]\nname = \"backend\"\nversion = \"2.0.2\"\n",
		reportBackendFile:             "version 1\n",
		reportTemplate:                "version 1\n",
		reportParameterFile:           "{}\n",
	})
	f.tag(reportTag, head)
	for i, files := range commitsAfterTag {
		head = f.commit(fmt.Sprintf("change %d after the tag", i+1), files)
	}
	f.cloneAt(head)
	return f
}

// reportedCommitCount 取出一行略過說明裡的 commit 數 (見 commitCountPattern)；沒有寫出 commit 數時 found 是 false。
func reportedCommitCount(t *testing.T, line string) (count int, found bool) {
	t.Helper()
	match := commitCountPattern.FindStringSubmatch(line)
	if match == nil {
		return 0, false
	}
	parsed, err := strconv.Atoi(match[1])
	if err != nil {
		t.Fatalf("無法把 %q 讀成 commit 數 (整行：%q)：%v", match[1], line, err)
	}
	return parsed, true
}

// requireSkipReport 確認 Report skipped release 步驟的輸出：
// 剛好 1+len(paths) 行，每一行都是 ::notice::；第 1 行寫出已經發布的 tag，
// 接著依 paths 的順序，每個路徑各一行：寫出 tag 與自己的路徑 (不寫別的路徑)，commit 數等於 wantCommits[路徑]；
// wantCommits 沒有列出的路徑預期沒有變更：那一行不寫 commit 數 (寫 0 也算沒有變更)。
func requireSkipReport(t *testing.T, result scriptResult, tag string, paths []string, wantCommits map[string]int) {
	t.Helper()
	requireOutputLines(t, result, slices.Repeat([]string{noticeCommandPrefix}, len(paths)+1)...)
	requireContains(t, result.Stdout[0], "第 1 行 (說明已經發布)", tag)

	for i, path := range paths {
		line := result.Stdout[i+1]
		// subject 說明這一行是哪個路徑的說明，只用在失敗訊息
		subject := fmt.Sprintf("第 %d 行 (%s 的說明)", i+2, path)
		requireContains(t, line, subject, tag, path)
		for _, other := range paths {
			if other != path && strings.Contains(line, other) {
				t.Errorf("%s只能寫出自己的路徑，卻也寫出 %s：%q", subject, other, line)
			}
		}

		count, found := reportedCommitCount(t, line)
		if want := wantCommits[path]; want == 0 {
			if found && count != 0 {
				t.Errorf("%s預期沒有變更，卻寫出 %d 個 commit：%q", subject, count, line)
			}
		} else if !found || count != want {
			t.Errorf("%s預期寫出 %d 個 commit，實際讀到 %d (有寫出 commit 數：%v)：%q", subject, want, count, found, line)
		}
	}
}

// spectra-scenario: delivery-pipelines / Skip an unchanged backend version / Template changed after backend-v2.0.2
// TestSkipStepReportMarksChangedPaths 實際執行 Report skipped release 步驟，涵蓋 Example Template changed after backend-v2.0.2：
// backend-v2.0.2 之後只有一個 commit 改了 infra/photo-resources.yaml，SKIP_NOTICE_PATHS 取自 Backend CD 呼叫端真正傳入的 skip_notice_paths 輸入 (三個路徑)，
// 結束碼 0；依序輸出一行含 backend-v2.0.2 的 ::notice::，接著三個路徑各一行 ::notice::，
// 只有 infra/photo-resources.yaml 那一行寫出 1 個 commit，apps/backend 與 infra/params/prod-photo-resources.json 沒有變更。
func TestSkipStepReportMarksChangedPaths(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadSkipStep(t, reportSkippedStepName)

	// noticePaths 是呼叫端真正傳入的 skip_notice_paths，測試 repo 的檔案依這三個路徑建立，所以順序與內容都必須相同
	noticePaths := backendCallerInputs(t)["skip_notice_paths"]
	if got, want := inputLines(noticePaths), []string{reportBackendDir, reportTemplate, reportParameterFile}; !slices.Equal(got, want) {
		t.Fatalf("Backend CD 呼叫端傳入的 skip_notice_paths 是 %q，這個測試的 repo 是依 %q 建立的，兩邊必須相同", got, want)
	}

	f := newReportFixture(t, tools, map[string]string{reportTemplate: "version 2\n"})
	result := f.run(step, map[string]string{"TAG": reportTag, "SKIP_NOTICE_PATHS": noticePaths})

	result.requireSuccess(t)
	requireSkipReport(t, result, reportTag, inputLines(noticePaths), map[string]int{reportTemplate: 1})
}

// spectra-scenario: delivery-pipelines / Skip an unchanged backend version
// TestSkipStepReportCountsCommitsPerPath 實際執行 Report skipped release 步驟，確認每個路徑各自計算自 tag 以來動到它的 commit 數：
// tag 之後 apps/backend 有 2 個 commit、infra/photo-resources.yaml 有 1 個 (其中一個 commit 同時改了這兩個路徑，兩邊各算一次)、
// infra/params/prod-photo-resources.json 沒有，另外還有一個只改無關檔案的 commit，不能被算進任何路徑。
// 計數範圍被改壞 (例如不限定路徑、改成數整段歷史而不是 tag 之後、把三個路徑合併成一次查詢) 時，數字都會和這裡的預期不同。
func TestSkipStepReportCountsCommitsPerPath(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadSkipStep(t, reportSkippedStepName)

	f := newReportFixture(t, tools,
		map[string]string{reportBackendFile: "version 2\n"},
		map[string]string{reportBackendFile: "version 3\n", reportTemplate: "version 2\n"},
		map[string]string{"README.md": "與三個路徑無關的變更\n", "infra/params/test-photo-resources.json": "{}\n"},
	)
	paths := []string{reportBackendDir, reportTemplate, reportParameterFile}
	result := f.run(step, map[string]string{"TAG": reportTag, "SKIP_NOTICE_PATHS": strings.Join(paths, "\n") + "\n"})

	result.requireSuccess(t)
	requireSkipReport(t, result, reportTag, paths, map[string]int{reportBackendDir: 2, reportTemplate: 1})
}

// TestSkipStepReportWithoutPaths 實際執行 Report skipped release 步驟，確認呼叫端沒有指定要留意的路徑 (SKIP_NOTICE_PATHS 是空白) 時：
// 結束碼 0、標準輸出只有一行含 tag 的 ::notice::，不逐一列出路徑 (skip_notice_paths 是選填的輸入，沒傳時就是空白)。
// 這是步驟的另一個分支，spec 沒有對應的 Scenario，所以沒有 spectra-scenario 標註。
func TestSkipStepReportWithoutPaths(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadSkipStep(t, reportSkippedStepName)

	f := newReportFixture(t, tools, map[string]string{reportTemplate: "version 2\n"})
	result := f.run(step, map[string]string{"TAG": reportTag, "SKIP_NOTICE_PATHS": ""})

	result.requireSuccess(t)
	requireOutputLines(t, result, noticeCommandPrefix)
	requireContains(t, result.Stdout[0], "唯一的一行 notice", reportTag)
}
