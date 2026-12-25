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
	"sync"
	"sync/atomic"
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
//   - 從 deploy-component.yml 的 build job 依步驟名稱取出 run 腳本 (Warn if main's version is unreleased 與 Report skipped release)；
//   - 在 t.TempDir() 建立臨時 git repo：一個當「遠端」(origin)，另一個比照 actions/checkout 以 SHA 加 fetch-depth: 0 取出的做法建立
//     (git init、加入 origin、把所有遠端分支抓成 refs/remotes/origin/* 並抓所有 tag、再以 detached HEAD 切到被檢查的 commit)：
//     只有 origin/* 遠端分支與 tag，沒有任何本機分支 (特別是沒有本機 main)，被檢查的 commit 也可以落後於 origin/main，
//     所以腳本若誤用本機分支 (例如把 origin/main 寫成 main)，或把「到 HEAD 為止」寫成「到 origin/main 為止」，
//     在 GitHub 上會失敗或算出不同的數字，在這個臨時 repo 裡也一樣，測試才抓得到；
//   - 步驟 env 的值由測試直接給定 (${{ }} 運算式只有 GitHub 會展開)，而且 env 的鍵必須和 workflow 步驟宣告的剛好相同，
//     之後有人替步驟新增環境變數時，測試會立刻失敗，不會拿缺值的環境變數跑過；
//   - 以 GitHub 在步驟沒有寫 shell 時使用的 bash -e 執行腳本檔；
//   - 逾時與卡住的處理 (見 runCommand)：每個指令 (git 與 bash) 都加入一個由測試先啟動、不會自己結束的「監督行程」所在的行程群組 (見 process_group_unix_test.go 的 processGroup)，
//     逾時 (scriptTimeout) 時殺掉整個群組，不只殺掉直接啟動的那一個，
//     並限制等待輸出管線的時間 (pipeCloseDelay)，所以子行程留在背景佔住輸出管線時，測試不會一直等到它自己結束；
//     而且不論指令怎麼結束 (結束碼 0、非 0、逾時、等管線逾時、輸出超過上限)，回傳之前都會先終止整個行程群組 (含監督行程) 再回收監督行程，
//     背景子行程與監督行程都不會殘留在測試機器上；
//   - 輸出容量上限 (見 runCommand 與 limitedBuffer)：標準輸出與標準錯誤各自最多收集 outputLimit 個位元組，超過就停止指令 (終止整個行程群組)，
//     並回傳 errOutputTooLarge 讓測試失敗，所以測試不會拿被截斷的內容做判斷，也不會讓一個一直輸出的指令 (例如 yes) 把測試機器的記憶體吃光。
//     這幾件事的平台相依部分與對應的測試在 process_group_unix_test.go (非 unix 的版本在 process_group_other_test.go)，
//     輸出上限本身與平台無關的部分 (limitedBuffer) 由 output_limit_test.go 測試。
//
// 斷言的對象是 GitHub 會解析的 workflow 命令 (::warning::、::notice::，帶參數的 ::warning 參數:: 也算)、填進去的值 (版號、tag、路徑、commit 數)、行數與順序、結束碼，
// 不比對整句措辭，所以句子改寫不會讓測試失敗。唯一的例外是 commit 數：略過說明的「沒有變更」與「有變更」兩個分支沒有其他標記可以分辨，
// 只能取出「<數字> 個 commit」的數字 (見 commitCountPattern)。
// GitHub 對標準輸出與標準錯誤的每一行都會嘗試解析 workflow 命令，所以標準輸出以外，標準錯誤也不能有任何以 :: 開頭的行 (見 requireOutputLines)。
//
// 依賴與隔離：需要 bash 與 git (GitHub 的 ubuntu runner 都有，不需要網路)，找不到時以 t.Skip 寫出原因，不會靜默通過。
// 所有指令都只在 t.TempDir() 底下執行；環境變數不整份繼承，只帶 PATH 與 isolatedEnv 列出的幾個，
// 不讀使用者與系統的 git 設定、不簽章、只用本機路徑 fetch (不連網)，所以不會碰到真正的 repo，結果也不受開發者機器的設定影響。

const (
	// skipStepsJob 是兩個略過步驟所在的 job 名稱。
	skipStepsJob = "build"
	// scriptTimeout 是單一個 git 指令或一次步驟腳本最久可以執行的時間，超過就連同它的子行程一起終止並視為失敗，避免測試卡住。
	scriptTimeout = 60 * time.Second
	// pipeCloseDelay 是 git 指令或步驟腳本已經結束 (或已被終止) 之後，最久再等多久讓輸出管線關閉；超過就強制關閉管線並視為失敗。
	// 正常結束時管線會立刻關閉，用不到這段時間；只有子行程留在背景佔住輸出管線時才會等到它，所以不需要很長。
	pipeCloseDelay = 5 * time.Second
	// outputLimit 是 git 指令或步驟腳本的標準輸出與標準錯誤「各自」最多收集的位元組數 (1 MiB)：超過就停止指令並視為失敗 (見 runCommand)。
	// 正常的 git 指令與步驟腳本只輸出幾行文字，遠小於這個數字；會超過的只有失控的指令 (例如一直輸出的腳本)。
	outputLimit = 1 << 20
	// commandKey 是 GitHub 解析 workflow 命令的標記：一行輸出 (去掉行首空白之後) 以它開頭，runner 就會嘗試把這一行當成 workflow 命令，
	// 標準輸出與標準錯誤都一樣。
	commandKey = "::"
	// commandIndentChars 是 runner 在判斷一行是不是 workflow 命令之前，會先從行首去掉的字元 (空白與 tab)。
	commandIndentChars = " \t"
	// warningCommand 是 warning 命令的名稱：寫成 ::warning::訊息，或帶參數的 ::warning 參數::訊息，GitHub 都會顯示成 warning。
	warningCommand = "warning"
	// noticeCommand 是 notice 命令的名稱：寫成 ::notice::訊息，或帶參數的 ::notice 參數::訊息，GitHub 都會顯示成 notice。
	noticeCommand = "notice"
	// otherLineTagPrefix 是「另一條發版線」的 tag 前綴，用來確認 main 的版號只有別條發版線的 tag 時，仍然要提醒。
	otherLineTagPrefix = "other-line-v"
	// unbornBranch 是臨時 repo 的 clone 在 git init 時的預設分支名稱：刻意不叫 main，而且它是未出生的分支 (沒有 commit)，
	// 之後 checkout --detach 不會讓它變成實際存在的本機分支，clone 裡因此沒有任何本機分支。
	unbornBranch = "unborn-checkout"
	// testGitHubRepository 是模擬 GitHub runner 提供的 GITHUB_REPOSITORY，供 release 步驟組成 API 路徑與 run 網址。
	testGitHubRepository = "owner/repo"
	// testGitHubServerURL 是模擬 GitHub runner 提供的 GITHUB_SERVER_URL，供 release 步驟組成 run 網址。
	testGitHubServerURL = "https://github.com"
	// testGitHubRunID 是模擬 GitHub runner 提供的 GITHUB_RUN_ID，供 release 步驟組成 run 網址。
	testGitHubRunID = "987654321"
	// testGitHubRunURL 是由上面三個模擬 runner 環境變數組出的 run 網址，供行為測試斷言。
	testGitHubRunURL = testGitHubServerURL + "/" + testGitHubRepository + "/actions/runs/" + testGitHubRunID
)

// 以下是 Backend 的 Report skipped release 步驟的測試 repo 用到的固定內容 (組成 backendReportLine，見 reportLine；Platform 的另外寫在 platformReportLine)。
// 三個要留意的路徑直接取自 backendSkipNoticePaths (Backend CD 呼叫端傳入的 skip_notice_paths，順序相同)，
// 不另外再寫一份，它們的內容與順序由 TestBackendCDSkipsPublishedVersion 檢查。
var (
	// reportBackendDir 是後端程式的目錄，第一個要留意的路徑。
	reportBackendDir = backendSkipNoticePaths[0]
	// reportTemplate 是 photo-resources 模板，第二個要留意的路徑。
	reportTemplate = backendSkipNoticePaths[1]
	// reportParameterFile 是 photo-resources 的正式參數檔，第三個要留意的路徑。
	reportParameterFile = backendSkipNoticePaths[2]
	// reportBackendFile 是後端目錄底下的一個程式檔，改它就算改到 reportBackendDir，所以它必須在 backendSkipNoticePaths[0] 底下。
	reportBackendFile = reportBackendDir + "/app/main.py"
)

// reportTag 是 Backend 的 Report skipped release 步驟的測試 repo 已經發布的 tag，也是步驟 env 的 TAG。
const reportTag = "backend-v2.0.2"

// platformReportTag 是 Platform 的 Report skipped release 步驟的測試 repo 已經發布的 tag (前綴取自 platformTagPrefix，版號 1.0.0)，也是步驟 env 的 TAG。
const platformReportTag = platformTagPrefix + "1.0.0"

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

// commandLimits 是執行一個外部指令時的上限：兩個時間上限，以及輸出的容量上限。
// 三個欄位都要明確給值，沒有「不設上限」的預設：欄位留成零值時，時間欄位會立刻到期 (Timeout) 或一直等下去 (PipeDelay)，輸出容量則是一個位元組都不收 (見 OutputLimit)。
type commandLimits struct {
	// Timeout 是指令最久可以執行的時間，超過就連同它的子行程 (整個行程群組) 一起終止，視為失敗。
	Timeout time.Duration
	// PipeDelay 是指令結束 (或被終止) 之後，最久再等多久讓輸出管線關閉，超過就強制關閉管線，視為失敗。
	// 子行程繼承了標準輸出又一直不結束時，沒有這個上限的話，讀取輸出的動作會一直等下去 (Timeout 管不到：指令本身已經結束了)。
	PipeDelay time.Duration
	// OutputLimit 是標準輸出與標準錯誤「各自」最多收集的位元組數 (兩個串流分開計算，不是加總)：
	// 任何一個串流超過就停止指令 (連同它的子行程一起終止) 並回傳 errOutputTooLarge，視為失敗。
	// 剛好等於上限不算超過。零值代表一個位元組的輸出都不收 (指令一有輸出就算超過)，不是不設上限，免得漏填時悄悄失去保護。
	OutputLimit int
}

// defaultCommandLimits 是 git 與步驟腳本使用的上限。
var defaultCommandLimits = commandLimits{Timeout: scriptTimeout, PipeDelay: pipeCloseDelay, OutputLimit: outputLimit}

// errOutputTooLarge 是指令的標準輸出或標準錯誤超過容量上限時 (見 commandLimits 的 OutputLimit) runCommand 回傳的錯誤所包住的錯誤，
// 呼叫端與測試用 errors.Is 辨認它。這時 commandOutput 只有上限內的內容 (是被截斷的)，不能拿來做判斷。
var errOutputTooLarge = errors.New("輸出超過上限")

// limitedBuffer 是有容量上限的輸出收集器，給 os/exec 收集一個串流 (標準輸出或標準錯誤) 用：
// 只保留最前面 limit 個位元組，之後的內容直接丟掉；第一次有內容被丟掉的時候，呼叫一次 onExceed 通知 runCommand 停止指令。
//
// Write 超過上限之後仍然回報「全部寫入成功」(回傳 len(p) 與 nil)，不回傳錯誤，原因是 os/exec 的做法：
//   - os/exec 為每個串流開一個 goroutine，用 io.Copy 把管線的內容複製到這個 Write，Wait 要等這個 goroutine 結束才回傳；
//   - 如果 Write 回傳錯誤，io.Copy 會立刻停止並關掉管線的讀取端，指令之後再寫就會碰到 SIGPIPE 或寫入失敗，要不要因此結束完全看指令自己 (忽略 SIGPIPE 的指令會繼續空轉)，
//     而且這個錯誤只有在指令自己以結束碼 0 結束時才會被 Wait 回報，其他情況會被省略，不能靠它判斷；
//   - 回傳 nil 的話 goroutine 照常把管線讀到底 (超過的內容直接丟掉，管線不會塞滿而卡住指令)，由 runCommand 在 onExceed 裡取消 context，
//     os/exec 就呼叫 cmd.Cancel 終止整個行程群組，管線隨之關閉 (EOF)，goroutine 自然結束。
//     萬一有行程逃出群組一直佔住管線，os/exec 在 context 到期的那一刻就開始計算 WaitDelay，時間到會強制關閉管線，所以不會卡住。
//
// 兩個串流各有一個 limitedBuffer，各自計算上限；每個 limitedBuffer 由一個 goroutine 寫入、由 runCommand 在 Wait 之後讀取，
// 仍用互斥鎖保護內部狀態，不依賴「Wait 之後才讀」的呼叫順序，也讓它可以被多個 goroutine 同時寫入。
type limitedBuffer struct {
	// limit 是最多保留的位元組數；小於 0 視同 0。
	limit int
	// onExceed 是第一次有內容因為超過上限被丟掉時呼叫的函式，只會呼叫一次，而且不在持有 mu 的時候呼叫 (呼叫它不會造成死結)。
	onExceed func()

	// mu 保護下面兩個欄位。
	mu sync.Mutex
	// data 是已經保留的內容，長度不會超過 limit。
	data bytes.Buffer
	// exceeded 記錄是否已經有內容因為超過上限而被丟掉；一旦為 true 就不會再變回 false。
	exceeded bool
}

// Write 把 p 加進收集器：放得下的部分保留，超過 limit 的部分丟掉並記下「已超過」，第一次超過時呼叫 onExceed。
// 一律回傳 len(p) 與 nil (理由見 limitedBuffer)。
func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	// remaining 是還能保留的位元組數；limit 小於 0 時視同 0，所以不會是負數
	remaining := max(b.limit-b.data.Len(), 0)
	if len(p) <= remaining {
		b.data.Write(p)
		b.mu.Unlock()
		return len(p), nil
	}
	if remaining > 0 {
		b.data.Write(p[:remaining])
	}
	// firstExceed 是這次寫入是不是第一次超過上限，只有第一次才通知 onExceed
	firstExceed := !b.exceeded
	b.exceeded = true
	b.mu.Unlock()

	if firstExceed && b.onExceed != nil {
		b.onExceed()
	}
	return len(p), nil
}

// String 回傳目前保留的內容 (超過上限時只有最前面 limit 個位元組)。
func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.String()
}

// Exceeded 回報是否已經有內容因為超過上限而被丟掉，也就是 String 的內容是被截斷的。
func (b *limitedBuffer) Exceeded() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.exceeded
}

// commandOutput 是一個外部指令跑完的結果 (回傳 error 時是已經收到的部分輸出，見 runCommand)。
type commandOutput struct {
	// ExitCode 是指令結束時的結束碼；被訊號終止時是 -1。
	ExitCode int
	// Stdout 是指令寫到標準輸出的內容；最多 commandLimits 的 OutputLimit 個位元組，超過時 runCommand 會回傳 errOutputTooLarge，這裡就只是被截斷的前半段。
	Stdout string
	// Stderr 是指令寫到標準錯誤的內容；最多 commandLimits 的 OutputLimit 個位元組，超過時的情況同 Stdout。
	Stderr string
	// ProcessGroup 是指令所在的行程群組的代號，也就是 runCommand 替它啟動的監督行程的行程代號 (見 processGroup)；非 unix 沒有行程群組，一律是 0。
	// 只有測試用它確認「指令加入的是監督行程的群組」與「runCommand 回傳後監督行程已經不存在」。
	// runCommand 回傳時監督行程已經終止並回收，這個代號隨時可能被系統配給別的行程，所以不能再對它送出任何訊號 (只能用訊號 0 檢查它還在不在)。
	ProcessGroup int
}

// runCommand 在 dir 目錄以 env 當環境變數執行 name，收集標準輸出與標準錯誤，並把整個過程限制在 limits 的時間與輸出容量上限內。
// git 與步驟腳本都透過它執行，所以測試不會因為腳本或子行程卡住而一直等下去，不會被一直輸出的指令把記憶體吃光，也不會在機器上留下殘留的行程：
//   - 指令加入一個由 runCommand 先啟動的監督行程所在的行程群組 (見 processGroup)：逾時 (超過 limits.Timeout) 時殺掉整個群組，不只殺掉直接啟動的 bash 或 git。
//     只殺它一個的話，它啟動的子行程 (例如 sleep) 仍然活著而且佔住輸出管線，讀取輸出的動作會一直等到子行程自己結束。
//     群組的 leader 是監督行程而不是指令自己，原因是群組代號的安全：指令自己當 leader 的話，Wait 回收它之後群組代號 (就是它的行程代號) 就可能被系統重用，
//     之後再對這個代號終止群組可能誤殺別的行程；監督行程在整個過程中都沒有被回收，所以群組代號不會被重用 (細節見 processGroup)；
//   - 設定 WaitDelay：指令已經結束，卻有子行程留在背景佔住輸出管線時，等 limits.PipeDelay 之後強制關閉管線並回傳，不會一直卡住；
//   - 標準輸出與標準錯誤各自最多收集 limits.OutputLimit 個位元組 (見 limitedBuffer，兩個串流分開計算)：任何一個超過就停止指令 (取消 context，
//     os/exec 就呼叫 cmd.Cancel，和逾時一樣終止整個行程群組)，超過的內容丟掉，並回傳包住 errOutputTooLarge 的錯誤。
//     指令一直輸出時沒有這個上限，收集輸出的記憶體會跟著一直長大，直到逾時才停；而且就算上限內的內容看起來正常，被截斷的輸出也不能拿來做判斷，所以超過上限一律是失敗；
//   - 指令結束 (Wait 回傳) 之後，不論它怎麼結束 (結束碼 0、結束碼非 0、逾時、等管線逾時、輸出超過上限)，甚至指令根本沒能啟動，回傳之前一律照這個順序收尾：
//     先終止整個行程群組 (含監督行程)，再回收監督行程 (見 processGroup 的 stop)，最後才分類錯誤並回傳，所以回傳之後不會留下背景子行程，也不會留下監督行程。
//     不能只在「等管線逾時」時才清理：指令以非 0 結束碼結束時，os/exec 回傳的是 *exec.ExitError，不會回傳 exec.ErrWaitDelay
//     (Wait 只有在指令本身沒有錯誤時才會回報等管線逾時，已經有結束碼的錯誤時就把它省略掉)，所以「腳本留下背景子行程之後 exit 1」
//     若靠錯誤種類判斷要不要清理，背景子行程就會一直殘留。指令正常結束、群組裡除了監督行程已經沒有其他行程時，終止群組只會終止監督行程，沒有其他副作用。
//
// 回傳約定：
//   - 指令自己結束 (不論結束碼是多少)：error 是 nil，結束碼放在 ExitCode，非 0 結束碼不算錯誤，由呼叫端判斷。
//     就算它結束之後有子行程佔住輸出管線、等了 limits.PipeDelay 管線才被強制關閉，只要結束碼不是 0，一樣回傳 nil 與它的結束碼
//     (os/exec 這時回傳的是 ExitError，等管線逾時的訊息被省略了，這裡分辨不出來)；呼叫端看結束碼就知道失敗，殘留的行程群組已經被終止；
//   - 被訊號終止，而且不是逾時或輸出超過上限造成的：error 是 nil，ExitCode 是 -1；
//   - error 不是 nil 時，commandOutput 是已經收到的部分輸出 (ExitCode 沒有意義)，原因有四種：
//     輸出超過上限 (error 包住 errOutputTooLarge，標準輸出或標準錯誤有一個超過 limits.OutputLimit，整個行程群組已被終止)，
//     這時 commandOutput 的 Stdout 與 Stderr 是被截斷的 (超過的那個串流剛好是上限的長度)，呼叫端不能拿它們做判斷，只能讓測試失敗並印出來給人看。
//     這個判斷排在其他所有判斷之前：不論指令是被這次停止終止的、剛好自己以任何結束碼結束、或之後才逾時、才等管線逾時，只要有內容被丟掉，輸出就不完整，一律回報這個錯誤，
//     而且這個錯誤不包住 context.DeadlineExceeded (不是逾時)；
//     逾時 (error 包住 context.DeadlineExceeded，指令還在執行時就超過 limits.Timeout，整個行程群組已被終止)；
//     指令以結束碼 0 結束，但它留在背景的子行程一直佔住輸出管線 (error 包住 exec.ErrWaitDelay，管線已被強制關閉，殘留的行程群組也已被終止)；
//     指令無法啟動 (例如找不到執行檔)，或指令之前要先啟動的監督行程無法啟動 (例如找不到 sleep；這時指令根本沒有執行，commandOutput 是空的)。
func runCommand(parent context.Context, limits commandLimits, dir string, env []string, name string, args ...string) (commandOutput, error) {
	// timeoutCtx 到期就是逾時 (也會跟著上層 parent 一起結束)。
	timeoutCtx, cancelTimeout := context.WithTimeout(parent, limits.Timeout)
	defer cancelTimeout()
	// ctx 是真正交給指令的 context，由 timeoutCtx 衍生：逾時時它跟著結束 (Err 是 context.DeadlineExceeded)，
	// 另外輸出超過上限時由 stopCommand 主動把它結束 (Err 是 context.Canceled)，os/exec 看到它結束就呼叫 cmd.Cancel 終止指令。
	ctx, stopCommand := context.WithCancel(timeoutCtx)
	defer stopCommand()

	// group 是這次指令所在行程群組的監督行程 (見 processGroup)，必須在指令之前先啟動，指令才能加入它的群組。
	// 先啟動才能保證群組存在、leader 也還沒被回收；啟動不了就不執行指令 (非 unix 不會失敗)。
	group, err := startProcessGroup()
	if err != nil {
		return commandOutput{}, fmt.Errorf("無法執行 %s：無法先啟動維持行程群組用的監督行程：%w", name, err)
	}
	// 下面 Start 與 Wait 之後會立刻呼叫 group.stop 收尾；這個 defer 只是保險 (例如中途發生 panic 時也不留下監督行程)，
	// stop 只會做一次，重複呼叫不會再送訊號 (已回收的代號可能被重用，再送訊號就可能誤殺，見 processGroup)。
	defer group.stop()

	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	// stdout 與 stderr 各自收集、各自計算上限；超過上限的那一刻呼叫 stopCommand 停止指令 (見 limitedBuffer)
	stdout := &limitedBuffer{limit: limits.OutputLimit, onExceed: stopCommand}
	stderr := &limitedBuffer{limit: limits.OutputLimit, onExceed: stopCommand}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	// 讓指令加入監督行程的群組，並把 cmd.Cancel 換成終止整個群組 (必須在 cmd.Start 之前，也要在下面包 cmd.Cancel 之前)
	group.join(cmd)
	cmd.WaitDelay = limits.PipeDelay

	// canceled 記錄「指令還在執行時 context 就結束了」：os/exec 只有在這種情況才會呼叫 cmd.Cancel，指令先自己結束的話不會呼叫。
	// context 結束的原因有逾時、輸出超過上限 (stopCommand) 與上層 parent 被取消；輸出超過上限由下面最先判斷的 stdout.Exceeded 與 stderr.Exceeded 辨認，不看這個旗標，
	// 所以輪到這個旗標的時候，只剩逾時 (或 parent 被取消) 的可能。
	// 不能改用 ctx.Err() 判斷指令有沒有被終止：指令自己結束之後，等輸出管線的時候 context 也可能到期，那時 ctx.Err() 不是 nil，但指令並沒有被終止過。
	var canceled atomic.Bool
	// terminate 是 cmd.Cancel 原本的做法 (unix 是 group.join 設定的終止整個行程群組，其他平台是 os/exec 預設的殺掉 cmd 本身)，下面包一層只為了記下有被呼叫過。
	terminate := cmd.Cancel
	cmd.Cancel = func() error {
		canceled.Store(true)
		return terminate()
	}

	// 不用 cmd.Run，拆成 Start 與 Wait (Run 就是先 Start 再 Wait)：Start 成功之後才有指令行程可以等；
	// 不論 Start 或 Wait 回傳什麼 (包含各種錯誤)，都一定要接著收尾：先終止整個行程群組，再回收監督行程，最後才分類錯誤。
	// 順序不能換：群組代號就是監督行程的行程代號，要等群組終止之後才能回收監督行程，回收之後就不能再對這個代號送訊號 (見 processGroup)。
	err = cmd.Start()
	if err == nil {
		err = cmd.Wait()
	}
	group.stop()
	output := commandOutput{Stdout: stdout.String(), Stderr: stderr.String(), ProcessGroup: group.id()}

	// 輸出超過上限要最先判斷，排在 err 的任何一種結果之前：
	// 輸出被截斷之後，不論 err 是 nil、結束碼非 0、被這次停止終止 (SIGKILL，Wait 回傳 *exec.ExitError)、等管線逾時或逾時，內容都不完整，
	// 不能讓呼叫端拿它去做判斷；也不能把「因為輸出超過上限而被終止」誤報成逾時 (終止時 canceled 也會是 true)。
	// exceededStreams 是超過上限的串流名稱，兩個都超過時兩個都列出來。
	var exceededStreams []string
	if stdout.Exceeded() {
		exceededStreams = append(exceededStreams, "stdout")
	}
	if stderr.Exceeded() {
		exceededStreams = append(exceededStreams, "stderr")
	}
	if len(exceededStreams) > 0 {
		return output, fmt.Errorf("指令的 %s 超過 %d 位元組的上限，已停止指令；測試不拿被截斷的內容做判斷：%w", strings.Join(exceededStreams, " 與 "), limits.OutputLimit, errOutputTooLarge)
	}

	// 判斷順序 (os/exec 實際回傳什麼，見上面的回傳約定)：
	//   - 指令以結束碼 0 結束、卻有子行程佔住管線：回傳 exec.ErrWaitDelay；
	//   - 指令以非 0 結束碼結束、又有子行程佔住管線：回傳 *exec.ExitError，exec.ErrWaitDelay 被省略；
	//   - 指令被逾時終止：unix 上是被 SIGKILL 殺掉，回傳 *exec.ExitError (結束碼 -1)，所以逾時要排在 ExitError 之前判斷。
	var exitError *exec.ExitError
	switch {
	case err == nil:
		return output, nil
	case errors.Is(err, exec.ErrWaitDelay):
		// 這個判斷必須排在逾時之前：指令自己結束之後才逾時 (等管線的時候 context 到期) 並沒有被終止過，真正的問題是子行程佔住管線。
		// 管線被強制關閉只是讓這裡不再等；留在背景的子行程已經在上面的 group.stop 一併終止。
		return output, fmt.Errorf("指令已經結束，但它留在背景的子行程一直佔住輸出管線，等了 %s 仍然沒有放手，已強制關閉管線並終止殘留的行程群組：%w", limits.PipeDelay, err)
	case canceled.Load():
		return output, fmt.Errorf("指令超過 %s 仍然沒有結束，已連同它的子行程 (整個行程群組) 一起終止：%w", limits.Timeout, ctx.Err())
	case errors.As(err, &exitError):
		// 指令自己結束 (結束碼不是 0；含「結束之後又因為子行程佔住管線而等到 context 到期」，這時沒有被逾時終止，只是結束碼不是 0)，
		// 或被訊號終止 (結束碼 -1)。都不算錯誤，結果放在 ExitCode。
		output.ExitCode = exitError.ExitCode()
		return output, nil
	default:
		return output, fmt.Errorf("無法執行 %s：%w", name, err)
	}
}

// splitLines 把輸出切成一行一項 (去掉結尾的換行)；完全沒有輸出時回傳空的清單。
func splitLines(output string) []string {
	if output == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(output, "\n"), "\n")
}

// startsWithCommandKey 判斷一行輸出是不是以 :: 開頭 (先去掉行首的空白與 tab，和 GitHub 的 runner 相同)；
// 這樣的行 GitHub 都會嘗試解析成 workflow 命令，不論它出現在標準輸出還是標準錯誤。
func startsWithCommandKey(line string) bool {
	return strings.HasPrefix(strings.TrimLeft(line, commandIndentChars), commandKey)
}

// workflowCommandName 取出一行輸出的 workflow 命令名稱 (例如 warning、notice)；這一行不是 workflow 命令時 isCommand 是 false。
// 兩種形式都算：::名稱::訊息，以及帶參數的 ::名稱 參數::訊息 (像 ::warning title=標題::訊息，GitHub 一樣會顯示成 warning)。
// 不是命令的情況：不以 :: 開頭 (見 startsWithCommandKey)，或找不到結尾的 :: (runner 要求兩個 :: 都在)。
func workflowCommandName(line string) (name string, isCommand bool) {
	rest, found := strings.CutPrefix(strings.TrimLeft(line, commandIndentChars), commandKey)
	if !found {
		return "", false
	}
	header, _, closed := strings.Cut(rest, commandKey)
	if !closed {
		return "", false
	}
	name, _, _ = strings.Cut(header, " ")
	return name, true
}

// scriptResult 是步驟腳本執行完的結果。
type scriptResult struct {
	// ExitCode 是 bash 結束時的結束碼。
	ExitCode int
	// Stdout 是腳本寫到標準輸出的每一行，沒有任何輸出時是空的。
	// GitHub 對標準輸出與標準錯誤的每一行都會嘗試解析 workflow 命令，這裡把兩者分開收集，是為了對標準輸出斷言行數與順序 (見 requireOutputLines)。
	Stdout []string
	// Stderr 是腳本寫到標準錯誤的全文。除了失敗訊息，測試只檢查它沒有以 :: 開頭的行 (見 requireOutputLines)，
	// 其他內容不斷言 (git 找不到檔案時印出的 fatal: 錯誤是正常的)。
	Stderr string
}

// String 把結果寫成一段文字，讓失敗訊息看得到結束碼與兩個輸出。
func (r scriptResult) String() string {
	return fmt.Sprintf("結束碼 %d；標準輸出 %q；標準錯誤 %q", r.ExitCode, r.Stdout, r.Stderr)
}

// repoFixture 是一組臨時 git repo：origin 是「遠端」，clone 是比照 actions/checkout 從它取出的工作目錄，步驟腳本在 clone 裡執行。
type repoFixture struct {
	// t 是建立這組 repo 的測試，失敗訊息與暫存目錄都屬於它。
	t *testing.T
	// tools 是 bash 與 git 的路徑。
	tools scriptTools
	// root 是這組 repo 的根目錄 (t.TempDir())，origin、clone、home、runnerTemp 與腳本檔都放在它底下。
	root string
	// runnerTemp 是模擬 GitHub runner 提供的 RUNNER_TEMP 目錄，供步驟寫出與讀取暫存檔 (例如 commits.txt 與 release_notes.md)。
	runnerTemp string
	// env 是執行 git 與步驟腳本的基本環境變數 (見 isolatedEnv)，步驟自己的 env 另外加上去。
	env []string
	// origin 是「遠端」repo 的目錄，commit 與 tag 都建立在這裡。
	origin string
	// clone 是從 origin 取出的工作目錄，cloneAt 之後才存在；步驟腳本以它當工作目錄。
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
	runnerTemp := filepath.Join(root, "runner-temp")
	if err := os.Mkdir(runnerTemp, 0o755); err != nil {
		t.Fatalf("建立 RUNNER_TEMP 目錄失敗：%v", err)
	}
	f := &repoFixture{
		t:          t,
		tools:      tools,
		root:       root,
		runnerTemp: runnerTemp,
		env: append(isolatedEnv(root, home),
			"RUNNER_TEMP="+runnerTemp,
			"GITHUB_REPOSITORY="+testGitHubRepository,
			"GITHUB_SERVER_URL="+testGitHubServerURL,
			"GITHUB_RUN_ID="+testGitHubRunID,
		),
		origin: filepath.Join(root, "origin"),
		clone:  filepath.Join(root, "clone"),
	}
	if err := os.Mkdir(f.origin, 0o755); err != nil {
		t.Fatalf("建立遠端 repo 的目錄失敗：%v", err)
	}
	f.git(f.origin, "init", "--quiet", "-b", "main")
	return f
}

// git 在 dir 目錄執行一個 git 指令 (帶 gitBaseArgs 與隔離的環境)，回傳去掉前後空白的標準輸出；
// 指令失敗 (結束碼不是 0、逾時、卡在輸出管線上，或輸出超過上限 (輸出被截斷，不能拿來用)，見 runCommand) 時讓測試立刻失敗。
// dir 一律是這組 repo 的臨時目錄，絕不是真正的 repo。
func (f *repoFixture) git(dir string, args ...string) string {
	f.t.Helper()
	output, err := runCommand(f.t.Context(), defaultCommandLimits, dir, f.env, f.tools.git, slices.Concat(gitBaseArgs, args)...)
	if err != nil {
		f.t.Fatalf("在 %s 執行 git %s 失敗：%v\n標準輸出：%s\n標準錯誤：%s", dir, strings.Join(args, " "), err, output.Stdout, output.Stderr)
	}
	if output.ExitCode != 0 {
		f.t.Fatalf("在 %s 執行 git %s 失敗：結束碼 %d\n標準輸出：%s\n標準錯誤：%s", dir, strings.Join(args, " "), output.ExitCode, output.Stdout, output.Stderr)
	}
	return strings.TrimSpace(output.Stdout)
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

// annotatedTag 在「遠端」repo 的 revision 打上一個 annotated tag (帶訊息、不簽章)，
// 用來模擬人工建立的 tag，確認 git ls-remote 取 ^{} 解開後的 commit SHA。
func (f *repoFixture) annotatedTag(name, revision, message string) {
	f.t.Helper()
	f.git(f.origin, "tag", "-a", name, "-m", message, revision)
}

// cloneAt 比照 actions/checkout 以 SHA 加 fetch-depth: 0 取出 revision 的做法，在 f.clone 建立工作目錄 (只用本機路徑，不連網)：
// git init 建立空 repo、加入 origin、把所有遠端分支抓成 refs/remotes/origin/* 並抓所有 tag，最後以 detached HEAD 切到 revision。
// 結果只有 origin/* 遠端分支與 tag，沒有任何本機分支 (所以也沒有本機 main)，HEAD 停在 revision，而 revision 可以落後於 origin/main。
// 不能改用 git clone：clone 會留下指向 origin 預設分支的本機 main，腳本誤用 main 時，這個測試就看不出來，但在 GitHub 上會失敗。
func (f *repoFixture) cloneAt(revision string) {
	f.t.Helper()
	f.git(f.root, "init", "--quiet", "-b", unbornBranch, f.clone)
	f.git(f.clone, "remote", "add", "origin", f.origin)
	f.git(f.clone, "fetch", "--quiet", "origin", "+refs/heads/*:refs/remotes/origin/*", "+refs/tags/*:refs/tags/*")
	f.git(f.clone, "checkout", "--quiet", "--detach", revision)

	// 確認真的沒有任何本機分支 (任何一個都不行，尤其是 main)：有人改回 git clone 或多建分支時，立刻讓測試失敗
	if branches := f.git(f.clone, "for-each-ref", "--format=%(refname)", "refs/heads"); branches != "" {
		f.t.Fatalf("clone 不能有任何本機分支 (GitHub 以 SHA 取出時只有 origin/* 與 tag)，實際有：%s", strings.ReplaceAll(branches, "\n", "、"))
	}
}

// envWithPathPrefix 複製 env 並把 pathPrefix 放到 PATH 最前面 (pathPrefix 是空字串時原樣複製)，
// 讓行為測試可以把替身執行檔 (例如 fake gh) 放進測試的暫存目錄而不影響其他測試。
func envWithPathPrefix(env []string, pathPrefix string) []string {
	cloned := slices.Clone(env)
	if pathPrefix == "" {
		return cloned
	}
	for i, entry := range cloned {
		if value, found := strings.CutPrefix(entry, "PATH="); found {
			cloned[i] = "PATH=" + pathPrefix + string(os.PathListSeparator) + value
			return cloned
		}
	}
	return append(cloned, "PATH="+pathPrefix)
}

// runStep 在 clone 裡執行步驟的 run 腳本：env 鍵必須和 workflow 步驟宣告的剛好相同；
// pathPrefix 非空時會放到 PATH 最前面；captureOutput 為 true 時建立空的 GITHUB_OUTPUT 並解析步驟寫入的輸出。
func (f *repoFixture) runStep(step stepView, env map[string]string, pathPrefix string, captureOutput bool) (scriptResult, map[string]string) {
	f.t.Helper()
	if step.Run == "" {
		f.t.Fatalf("步驟 %q 必須是 run 步驟 (這個測試要執行它的腳本)，實際沒有 run 腳本", step.Name)
	}
	if given, declared := slices.Sorted(maps.Keys(env)), slices.Sorted(maps.Keys(step.Env)); !slices.Equal(given, declared) {
		f.t.Fatalf("步驟 %q 在 workflow 宣告的 env 是 %q，測試給定的是 %q：兩邊必須剛好相同，否則測試會拿缺值的環境變數執行腳本 (或漏給新增的變數)", step.Name, declared, given)
	}

	scriptPath := filepath.Join(f.root, "step.sh")
	if err := os.WriteFile(scriptPath, []byte(step.Run), 0o600); err != nil {
		f.t.Fatalf("寫出步驟腳本失敗：%v", err)
	}
	// scriptEnv 是這次執行腳本的完整環境變數：基本環境 (可選 PATH 前綴與 GITHUB_OUTPUT)，加上步驟自己的 env
	scriptEnv := envWithPathPrefix(f.env, pathPrefix)
	var outputPath string
	if captureOutput {
		// outputPath 是 GITHUB_OUTPUT 指到的檔案：和 GitHub 的 runner 一樣，每次執行前先建立一個空檔案
		outputPath = filepath.Join(f.root, "github_output")
		if err := os.WriteFile(outputPath, nil, 0o600); err != nil {
			f.t.Fatalf("建立 GITHUB_OUTPUT 的檔案失敗：%v", err)
		}
		scriptEnv = append(scriptEnv, githubOutputEnvName+"="+outputPath)
	}
	for _, name := range slices.Sorted(maps.Keys(env)) {
		scriptEnv = append(scriptEnv, name+"="+env[name])
	}
	output, err := runCommand(f.t.Context(), defaultCommandLimits, f.clone, scriptEnv, f.tools.bash, githubDefaultShellFlag, scriptPath)
	if err != nil {
		f.t.Fatalf("執行 %s 來跑步驟 %q 失敗：%v\n標準輸出：%s\n標準錯誤：%s", f.tools.bash, step.Name, err, output.Stdout, output.Stderr)
	}
	result := scriptResult{ExitCode: output.ExitCode, Stdout: splitLines(output.Stdout), Stderr: output.Stderr}
	if !captureOutput {
		return result, nil
	}
	written, err := os.ReadFile(outputPath)
	if err != nil {
		f.t.Fatalf("讀取 GITHUB_OUTPUT 的檔案失敗：%v", err)
	}
	return result, parseGitHubOutput(f.t, string(written))
}

// run 在 clone 裡執行步驟的 run 腳本 (詳細說明見 runStep)。
func (f *repoFixture) run(step stepView, env map[string]string) scriptResult {
	f.t.Helper()
	result, _ := f.runStep(step, env, "", false)
	return result
}

// runWithPath 和 run 一樣在 clone 裡執行步驟的 run 腳本，另外把 pathPrefix 放到 PATH 最前面 (供測試放入替身執行檔)。
func (f *repoFixture) runWithPath(step stepView, env map[string]string, pathPrefix string) scriptResult {
	f.t.Helper()
	result, _ := f.runStep(step, env, pathPrefix, false)
	return result
}

// runWithOutput 和 run 一樣在 clone 裡執行步驟的 run 腳本，另外在步驟開始前建立空的 GITHUB_OUTPUT 檔案並加進基本環境
// (不放進步驟 env，所以「env 鍵和步驟宣告的剛好相同」的檢查不變)，執行後以 parseGitHubOutput 回傳步驟寫進 GITHUB_OUTPUT 的輸出。
func (f *repoFixture) runWithOutput(step stepView, env map[string]string) (scriptResult, map[string]string) {
	f.t.Helper()
	return f.runStep(step, env, "", true)
}

// runWithOutputAndPath 和 runWithOutput 一樣建立空的 GITHUB_OUTPUT 並解析輸出，另外把 pathPrefix 放到 PATH 最前面 (供測試放入替身執行檔)。
func (f *repoFixture) runWithOutputAndPath(step stepView, env map[string]string, pathPrefix string) (scriptResult, map[string]string) {
	f.t.Helper()
	return f.runStep(step, env, pathPrefix, true)
}

// loadSkipStep 從 Backend CD 的 reusable workflow 的 build job，依名稱取出一個略過步驟，找不到時讓測試立刻失敗；
// 步驟是不是 run 步驟 (有沒有腳本可以執行) 由 run 檢查。
func loadSkipStep(t *testing.T, name string) stepView {
	t.Helper()
	_, steps := loadBackendCD(t)
	return mustStepByName(t, steps[skipStepsJob], skipStepsJob, name)
}

// requireSuccess 確認腳本以結束碼 0 結束；不是 0 時讓測試立刻失敗 (結束碼不對時，後面對輸出的檢查沒有意義)。
func (r scriptResult) requireSuccess(t *testing.T) {
	t.Helper()
	if r.ExitCode != 0 {
		t.Fatalf("步驟必須以結束碼 0 結束 (略過與提醒都不能讓 run 失敗)，實際：%v", r)
	}
}

// requireOutputLines 確認步驟的輸出裡，GitHub 會解析的 workflow 命令剛好是 commands 依序列出的那些：
//   - 標準錯誤沒有任何以 :: 開頭的行 (GitHub 對標準錯誤的每一行也會解析 workflow 命令，這樣的行會多出一個沒被算進來的 warning 或 notice；
//     git 的錯誤訊息以 fatal: 開頭，不受影響)；
//   - 標準輸出剛好有 len(commands) 行，第 i 行是名稱為 commands[i] 的 workflow 命令 (::名稱::訊息 與帶參數的 ::名稱 參數::訊息 兩種形式都算，見 workflowCommandName)。
//
// 不傳 commands 代表整個步驟沒有任何輸出。標準輸出的行數不對時讓測試立刻失敗，之後可以放心取用 result.Stdout 的各行。
func requireOutputLines(t *testing.T, result scriptResult, commands ...string) {
	t.Helper()
	for i, line := range splitLines(result.Stderr) {
		if startsWithCommandKey(line) {
			t.Errorf("標準錯誤的第 %d 行以 %s 開頭，GitHub 一樣會把它解析成 workflow 命令 (會多出一個沒被算進來的 warning 或 notice)，實際是 %q", i+1, commandKey, line)
		}
	}
	if len(result.Stdout) != len(commands) {
		t.Fatalf("標準輸出必須剛好 %d 行，實際有 %d 行：%v", len(commands), len(result.Stdout), result)
	}
	for i, command := range commands {
		if name, isCommand := workflowCommandName(result.Stdout[i]); !isCommand || name != command {
			t.Errorf("標準輸出的第 %d 行必須是 %s 命令 (寫成 ::%s::訊息 或 ::%s 參數::訊息，GitHub 才會解析成 %s)，實際是 %q", i+1, command, command, command, command, result.Stdout[i])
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

// warnVersionFileKinds 是 Warn 步驟的測試涵蓋的三種版號檔：
// pyproject (Backend CD：apps/backend/pyproject.toml、backend-v，只讀 [project] 區段雙引號的 version)、
// 純文字 (Platform CD：infra/platform/VERSION、platform-v，第一行就是版號)
// 與 package-json (Web CD：apps/web/package.json、web-v，只讀頂層的 version；Web CD 的步驟和這裡執行的逐字相同，見 TestWebCDVersionStepsAreIdentical)。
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
	{
		name:       "package-json",
		path:       "apps/web/package.json",
		format:     "package-json",
		tagPrefix:  "web-v",
		released:   "1.8.2",
		next:       "1.8.3",
		render:     func(version string) string { return "{\n  \"name\": \"web\",\n  \"version\": \"" + version + "\"\n}\n" },
		unreadable: "{\n  \"name\": \"web\",\n  \"version\": \"v1.8.3\"\n}\n",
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
// spectra-scenario: delivery-pipelines / Warn after a skipped run replaces a waiting deployment / Main declares 1.8.3 after web-v1.8.2
// TestSkipStepWarnReportsUnreleasedMainVersion 實際執行 Warn if main's version is unreleased 步驟，確認 main 宣告的版號沒有 tag 時：
// 結束碼 0 (略過照常成功)、標準輸出剛好一行 ::warning::，而且寫出 main 宣告的版號與缺少的 tag (前綴加版號)。
// pyproject 的案例就是 Example Main declares 2.0.3 after backend-v2.0.2 (backend-v2.0.2 存在、main 的 apps/backend/pyproject.toml 宣告 2.0.3、
// 沒有 backend-v2.0.3，檢查宣告 2.0.2 的 commit)；package-json 的案例是 Example Main declares 1.8.3 after web-v1.8.2；
// 純文字的版號檔 (infra/platform/VERSION、platform-v) 也是同樣的結果。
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
					requireOutputLines(t, result, warningCommand)
					requireContains(t, result.Stdout[0], "warning 的內容", kind.next, kind.tagPrefix+kind.next)
				})
			}
		})
	}
}

// spectra-scenario: delivery-pipelines / Stay quiet when the version on main is released
// TestSkipStepWarnStaysQuietWhenMainVersionIsReleased 實際執行 Warn if main's version is unreleased 步驟，確認 main 宣告的版號已經有 tag 時：
// 結束碼 0，而且沒有任何輸出 (略過說明由 Report skipped release 步驟輸出，這個步驟不能再提醒沒有部署的版號)；三種版號檔都涵蓋。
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
// 確認 main 的版號檔讀不出三段版號時 (檔案不存在，或內容不是三段版號：pyproject 用單引號書寫、純文字與 package-json 在版號前多寫 v)：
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
					requireOutputLines(t, result, warningCommand)
					requireContains(t, result.Stdout[0], "warning 的內容", kind.path)
				})
			}
		})
	}
}

// reportLine 描述 Report skipped release 步驟的測試 repo 屬於哪一條發版線：已經發布的 tag、呼叫端要留意的路徑，以及發布當時 repo 裡的檔案。
// 兩條發版線 (Backend 與 Platform) 共用同一個步驟與同一種測試 repo，只有這三樣內容不同，所以由 newReportFixture 依它建立測試 repo。
type reportLine struct {
	// tag 是這條發版線已經發布的 tag，也是步驟 env 的 TAG；測試 repo 的第一個 commit 會打上它。
	tag string
	// noticePaths 是這條發版線的呼叫端傳給步驟的 skip_notice_paths (步驟 env 的 SKIP_NOTICE_PATHS 每行一個)，順序就是 notice 的順序。
	// 每個路徑在 releaseFiles 裡都必須有檔案 (路徑本身是檔案，或是它底下有檔案)，newReportFixture 會檢查，免得步驟查的是不存在的路徑而讓測試空轉。
	noticePaths []string
	// releaseFiles 是打上 tag 的第一個 commit 建立的檔案 (路徑 -> 內容)，也就是「已經發布的版本」裡有哪些檔案。
	releaseFiles map[string]string
}

// backendReportLine 是 Backend 發版線的 reportLine：tag 是 reportTag，要留意的路徑是 backendSkipNoticePaths 的三個路徑 (後端目錄、photo-resources 模板與正式參數檔)，
// 發布當時另外有版號檔 apps/backend/pyproject.toml (宣告 2.0.2，步驟不讀它，只讓這個 repo 長得像真的)。
var backendReportLine = reportLine{
	tag:         reportTag,
	noticePaths: backendSkipNoticePaths,
	releaseFiles: map[string]string{
		"apps/backend/pyproject.toml": "[project]\nname = \"backend\"\nversion = \"2.0.2\"\n",
		reportBackendFile:             "version 1\n",
		reportTemplate:                "version 1\n",
		reportParameterFile:           "{}\n",
	},
}

// platformReportLine 是 Platform 發版線的 reportLine：tag 是 platformReportTag，要留意的路徑是 platformCDSkipNoticePaths 的六個路徑
// (photo-storage、API Gateway 與網站主機各自的模板與正式參數檔)；它們的內容與順序由 TestPlatformCDSkipsPublishedVersion 檢查，這裡不另外再寫一份。
// 發布當時有版號檔 infra/platform/VERSION (宣告 1.0.0)、三個平台模板，以及三個正式參數檔。
var platformReportLine = reportLine{
	tag:         platformReportTag,
	noticePaths: platformCDSkipNoticePaths,
	releaseFiles: map[string]string{
		platformVersionFile:               "1.0.0\n",
		platformPhotoStorageTemplate:      "version 1\n",
		platformAPIGatewayTemplate:        "version 1\n",
		platformPhotoStorageParameterFile: "{}\n",
		platformAPIGatewayParameterFile:   "{}\n",
		platformWebHostingTemplate:        "version 1\n",
		platformWebHostingParameterFile:   "{}\n",
	},
}

// reportHistory 描述 Report skipped release 步驟的測試 repo 在發版線的 tag 之後的歷史：被檢查的 commit 是哪一個，以及它之後 origin/main 上還有哪些 commit。
// 兩個欄位都是 commit 的清單，每一個 map (路徑 -> 新內容) 建立一個 commit，依序排列。
type reportHistory struct {
	// commitsAfterTag 是 reportLine 的 tag 之後、一直到被檢查的 commit 為止的 commit；被檢查的 commit 是最後一個，沒有的話就是打上 tag 的那個 commit。
	// clone 之後 HEAD 停在被檢查的 commit，也就是 GitHub 上 actions/checkout 以 SHA 取出的、觸發這次 run 的那個 commit。
	commitsAfterTag []map[string]string
	// commitsAfterChecked 是被檢查的 commit 之後，才合併進 origin/main 的 commit：它們不屬於被檢查的 commit，所以不能被算進「自 tag 以來的變更」；
	// 有的話，clone 之後 origin/main 比 HEAD 新 (GitHub 上常見：CD 開始執行時，main 已經有更新的 commit)，沒有的話兩者相同。
	commitsAfterChecked []map[string]string
}

// newReportFixture 建立 Report skipped release 步驟的測試 repo：第一個 commit 建立 line.releaseFiles 的檔案 (line.noticePaths 的每個路徑底下都有檔案)，
// 並打上 line.tag；接著依 history 建立 commit，clone 之後 HEAD 停在被檢查的 commit (見 reportHistory)。
// line.noticePaths 有任何一個路徑在 line.releaseFiles 裡找不到檔案時讓測試立刻失敗：步驟查的路徑在 repo 裡不存在的話，「沒有變更」是理所當然，測試就失去意義。
func newReportFixture(t *testing.T, tools scriptTools, line reportLine, history reportHistory) *repoFixture {
	t.Helper()
	for _, noticePath := range line.noticePaths {
		// covered 記錄 releaseFiles 有沒有檔案在這個路徑上或它底下
		covered := false
		for releaseFile := range line.releaseFiles {
			if releaseFile == noticePath || strings.HasPrefix(releaseFile, noticePath+"/") {
				covered = true
				break
			}
		}
		if !covered {
			t.Fatalf("要留意的路徑 %s 在發布時的檔案 %q 裡找不到 (路徑本身或它底下都沒有檔案)，測試 repo 沒有這個路徑，「沒有變更」就不代表什麼", noticePath, slices.Sorted(maps.Keys(line.releaseFiles)))
		}
	}

	f := newRepoFixture(t, tools)
	// checked 是被檢查的 commit，先是打上 line.tag 的 commit，之後被 history.commitsAfterTag 的最後一個 commit 取代
	checked := f.commit("release "+line.tag, line.releaseFiles)
	f.tag(line.tag, checked)
	for i, files := range history.commitsAfterTag {
		checked = f.commit(fmt.Sprintf("change %d after the tag", i+1), files)
	}
	for i, files := range history.commitsAfterChecked {
		f.commit(fmt.Sprintf("change %d after the checked commit", i+1), files)
	}
	f.cloneAt(checked)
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
	requireOutputLines(t, result, slices.Repeat([]string{noticeCommand}, len(paths)+1)...)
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
// 這個 Example 的前提只有「tag 之後一個 commit 改了模板」，所以 origin/main 在被檢查的 commit 之後沒有多的 commit (不像 TestSkipStepReportCountsCommitsPerPath)。
func TestSkipStepReportMarksChangedPaths(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadSkipStep(t, backendReportStepName)

	// noticePaths 是呼叫端真正傳入的 skip_notice_paths；測試 repo 的檔案取自 backendSkipNoticePaths 的三個路徑，
	// 所以呼叫端傳入的內容與順序必須和它相同，否則步驟檢查的路徑和測試 repo 對不起來 (這裡先失敗，免得後面的失敗訊息讓人看不懂)
	noticePaths := backendCallerInputs(t)["skip_notice_paths"]
	if got := inputLines(noticePaths); !slices.Equal(got, backendSkipNoticePaths) {
		t.Fatalf("Backend CD 呼叫端傳入的 skip_notice_paths 是 %q，這個測試的 repo 是依 backendSkipNoticePaths (%q) 建立的，兩邊必須相同", got, backendSkipNoticePaths)
	}

	f := newReportFixture(t, tools, backendReportLine, reportHistory{
		commitsAfterTag: []map[string]string{{reportTemplate: "version 2\n"}},
	})
	result := f.run(step, map[string]string{"TAG": reportTag, "SKIP_NOTICE_PATHS": noticePaths})

	result.requireSuccess(t)
	requireSkipReport(t, result, reportTag, inputLines(noticePaths), map[string]int{reportTemplate: 1})
}

// spectra-scenario: delivery-pipelines / Skip an unchanged backend version
// TestSkipStepReportCountsCommitsPerPath 實際執行 Report skipped release 步驟，確認每個路徑各自計算自 tag 以來動到它的 commit 數：
// tag 之後 apps/backend 有 2 個 commit、infra/photo-resources.yaml 有 1 個 (其中一個 commit 同時改了這兩個路徑，兩邊各算一次)，
// 另外還有一個只改無關檔案的 commit，不能被算進任何路徑。
// 被檢查的 commit 之後，origin/main 還有一個只改 infra/params/prod-photo-resources.json 的 commit (HEAD 比 origin/main 舊，沒有本機 main)：
// 它不屬於被檢查的 commit，所以這個參數檔預期沒有變更 (0 個 commit)；計數的終點若不是 HEAD (改成 origin/main 會多算 1 個，改成本機 main 會因為沒有這個分支而失敗)，結果就和預期不同。
// 計數範圍被改壞 (例如不限定路徑、改成數整段歷史而不是 tag 之後、把三個路徑合併成一次查詢) 時，數字也都會和這裡的預期不同。
func TestSkipStepReportCountsCommitsPerPath(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadSkipStep(t, backendReportStepName)

	f := newReportFixture(t, tools, backendReportLine, reportHistory{
		commitsAfterTag: []map[string]string{
			{reportBackendFile: "version 2\n"},
			{reportBackendFile: "version 3\n", reportTemplate: "version 2\n"},
			{"README.md": "與三個路徑無關的變更\n", "infra/params/test-photo-resources.json": "{}\n"},
		},
		commitsAfterChecked: []map[string]string{
			{reportParameterFile: "{\"changed\": \"after the checked commit\"}\n"},
		},
	})
	result := f.run(step, map[string]string{"TAG": reportTag, "SKIP_NOTICE_PATHS": strings.Join(backendSkipNoticePaths, "\n") + "\n"})

	result.requireSuccess(t)
	requireSkipReport(t, result, reportTag, backendSkipNoticePaths, map[string]int{reportBackendDir: 2, reportTemplate: 1})
}

// spectra-scenario: delivery-pipelines / Skip an unchanged backend version
// TestSkipStepReportCountsParameterFileChange 實際執行 Report skipped release 步驟，補上「正式參數檔真的有變更」的情況：
// reportTag 之後只有一個 commit 改了正式參數檔 infra/params/prod-photo-resources.json (reportParameterFile)，
// 要求報告裡這個路徑回報 1 個 commit，apps/backend 與 infra/photo-resources.yaml 回報沒有變更，結束碼 0 (見 requireSkipReport)。
// 既有的 TestSkipStepReportCountsCommitsPerPath 裡參數檔的變更在被檢查的 commit 之後、預期 0，只能確認「不算進來」，
// 確認不了「真的有變更時算得出來」，所以由這個測試補上。
// 抓得到的改壞：(1) 報告步驟查詢的路徑改成固定的錯誤路徑，每個路徑都查同一個不存在的路徑；(2) 讓參數檔永遠回報沒有變更。
// 這兩種情況下參數檔那一行只會寫「沒有變更」、讀不到 1 個 commit，測試失敗。
func TestSkipStepReportCountsParameterFileChange(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadSkipStep(t, backendReportStepName)

	f := newReportFixture(t, tools, backendReportLine, reportHistory{
		commitsAfterTag: []map[string]string{
			{reportParameterFile: "{\"changed\": \"after the tag\"}\n"},
		},
	})
	result := f.run(step, map[string]string{"TAG": reportTag, "SKIP_NOTICE_PATHS": strings.Join(backendSkipNoticePaths, "\n") + "\n"})

	result.requireSuccess(t)
	requireSkipReport(t, result, reportTag, backendSkipNoticePaths, map[string]int{reportParameterFile: 1})
}

// spectra-scenario: delivery-pipelines / Skip an unchanged platform version
// spectra-scenario: delivery-pipelines / Skip an unchanged platform version / 逐份說明 platform-v1.0.0 之後哪個檔案有變更
// TestSkipStepReportTellsPlatformFilesApart 實際執行 Report skipped release 步驟，涵蓋 Skip an unchanged platform version 的 notice 部分：
// platformReportTag (platform-v1.0.0) 之後只有一個 commit 改了一個檔案，六個路徑 (三份平台模板與三個正式參數檔) 各試一次。
// SKIP_NOTICE_PATHS 取自 Platform CD 呼叫端真正傳入的 skip_notice_paths 輸入，結束碼 0；
// 依序輸出一行含 platform-v1.0.0 的 ::notice::，接著六個路徑各一行 ::notice::，只有被改的那個路徑寫出 1 個 commit，其他五個都沒有變更：
// 看 notice 就分得出是哪一份模板或參數檔有還沒部署的變更。
// 抓得到的改壞：步驟查詢的路徑錯了，或 Platform CD 傳入的 skip_notice_paths 少了、多了、順序不同，或改回整個 infra/platform 資料夾。
func TestSkipStepReportTellsPlatformFilesApart(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadSkipStep(t, backendReportStepName)

	// noticePaths 是呼叫端真正傳入的 skip_notice_paths；測試 repo 的檔案取自 platformCDSkipNoticePaths 的六個路徑，
	// 所以呼叫端傳入的內容與順序必須和它相同，否則步驟檢查的路徑和測試 repo 對不起來 (這裡先失敗，免得後面的失敗訊息讓人看不懂)
	noticePaths := platformCallerInputs(t)["skip_notice_paths"]
	if got := inputLines(noticePaths); !slices.Equal(got, platformCDSkipNoticePaths) {
		t.Fatalf("Platform CD 呼叫端傳入的 skip_notice_paths 是 %q，這個測試的 repo 是依 platformCDSkipNoticePaths (%q) 建立的，兩邊必須相同", got, platformCDSkipNoticePaths)
	}

	for _, changed := range platformCDSkipNoticePaths {
		t.Run(changed, func(t *testing.T) {
			f := newReportFixture(t, tools, platformReportLine, reportHistory{
				commitsAfterTag: []map[string]string{{changed: "changed after the tag\n"}},
			})
			result := f.run(step, map[string]string{"TAG": platformReportTag, "SKIP_NOTICE_PATHS": noticePaths})

			result.requireSuccess(t)
			requireSkipReport(t, result, platformReportTag, inputLines(noticePaths), map[string]int{changed: 1})
		})
	}
}

// TestSkipStepReportWithoutPaths 實際執行 Report skipped release 步驟，確認呼叫端沒有指定要留意的路徑 (SKIP_NOTICE_PATHS 是空白) 時：
// 結束碼 0、標準輸出只有一行含 tag 的 ::notice::，不逐一列出路徑 (skip_notice_paths 是選填的輸入，沒傳時就是空白)。
// 這是步驟的另一個分支，spec 沒有對應的 Scenario，所以沒有 spectra-scenario 標註。
func TestSkipStepReportWithoutPaths(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadSkipStep(t, backendReportStepName)

	f := newReportFixture(t, tools, backendReportLine, reportHistory{
		commitsAfterTag: []map[string]string{{reportTemplate: "version 2\n"}},
	})
	result := f.run(step, map[string]string{"TAG": reportTag, "SKIP_NOTICE_PATHS": ""})

	result.requireSuccess(t)
	requireOutputLines(t, result, noticeCommand)
	requireContains(t, result.Stdout[0], "唯一的一行 notice", reportTag)
}
