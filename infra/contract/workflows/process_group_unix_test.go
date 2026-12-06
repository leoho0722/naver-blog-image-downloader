//go:build unix

package workflows

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// 這個檔案放 unix (Linux 與 macOS 都是) 才有的行程群組處理，以及確認它真的有用的測試。
// skip_steps_behavior_test.go 的 runCommand 用 isolateProcessGroup 讓 git 與 bash 自成一個行程群組，逾時或輸出超過上限時殺掉整個群組，
// 並用 killProcessGroup 在指令啟動成功之後、回傳之前，不論指令怎麼結束 (結束碼 0、非 0、逾時、等管線逾時、輸出超過上限) 都清掉殘留的行程；
// 這些要用 syscall 的 Setpgid 與 Kill，所以放在 build tag 為 unix 的檔案，非 unix 的版本見 process_group_other_test.go。
// 輸出容量上限 (limitedBuffer) 本身與平台無關，它的單元測試在 output_limit_test.go；
// 這個檔案的 TestScriptRunnerStopsOnOversizedOutput 與 TestScriptRunnerOutputLimitBoundary 則真的執行 bash、yes、head，確認 runCommand 整個流程 (停止指令、分類錯誤) 沒有問題。
//
// 判斷背景行程「已經終止」也有平台差異 (見 processGone)：macOS 看 kill(pid, 0)；Linux 上被終止的孤兒行程在沒有 init 回收的環境
// (例如沒有 init 的容器) 會一直停在殭屍狀態，kill(pid, 0) 仍然成功，所以另外讀 /proc/<pid>/stat，狀態是 Z (殭屍) 也算已終止。

// isolateProcessGroup 讓 cmd 與它啟動的子行程自成一個新的行程群組，並讓逾時或輸出超過上限時終止整個群組 (不只 cmd 本身)。
// 必須在 cmd.Start (或 cmd.Run) 之前呼叫，而且 cmd 要由 exec.CommandContext 建立 (逾時才會呼叫 cmd.Cancel)。
func isolateProcessGroup(cmd *exec.Cmd) {
	// Setpgid 讓 cmd 啟動時另外成立一個行程群組 (群組代號就是 cmd 自己的行程代號)，它啟動的子行程預設留在同一個群組裡。
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Cancel 在 context 結束 (逾時，或輸出超過上限時 runCommand 主動取消) 時由 os/exec 呼叫；預設只殺掉 cmd 本身，這裡改成殺掉整個行程群組。
	// kill 的行程代號寫成負值，代表對整個行程群組送出訊號。
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			// 群組裡已經沒有任何行程 (剛好自己結束了)：回報「行程已經結束」，os/exec 就不會把這件事當成錯誤
			return os.ErrProcessDone
		}
		return err
	}
}

// killProcessGroup 終止 cmd 所在的整個行程群組：runCommand 在 cmd 啟動成功之後、回傳之前一定會呼叫它，
// 不論 cmd 怎麼結束 (結束碼 0、非 0、逾時、等管線逾時、輸出超過上限)，避免它留在背景的子行程殘留；cmd 必須已經啟動過，已經被 Wait 回收也可以。
// 錯誤一律忽略，目的只是確保不留下殘留的行程：
//   - 群組裡已經沒有任何行程時 (cmd 正常結束又沒有留下子行程，這是最常見的情況) kill 會回報 ESRCH (找不到行程)，等於目的已經達成；
//   - 其他錯誤 (例如群組裡有沒有權限終止的行程) 也不處理：這只是測試的善後，不能讓善後的失敗蓋掉指令本身的結果。
//
// 行程群組代號就是 cmd 的行程代號。cmd 被 Wait 回收之後，這個代號會不會已經被系統配給不相干的行程，害這裡誤殺別人？
//   - POSIX (XBD 4.14 Process ID Reuse) 規定：只要還存在一個行程群組的代號等於某個行程代號，
//     系統在那個群組的最後一個成員離開 (3.299 Process Group Lifetime) 之前，就不得把這個行程代號重新配給別的行程。
//     所以真正需要被終止的情況 (cmd 的子行程還留在群組裡) 代號一定還屬於這個群組，不會被重用；
//   - 群組已經空了 (沒有殘留行程) 時，代號才有可能被重用，這時 kill 只有在「新行程剛好拿到同一個代號，而且把自己設成同代號群組的領導者」時才會誤中。
//     要發生得先繞完整個行程代號空間 (Linux 與 macOS 的行程代號都是依序往上配置)，又剛好落在 Wait 回傳到這次 kill 之間的幾微秒內，實務上不會發生，
//     這個殘餘風險接受 (這個步驟本來就會在 ErrWaitDelay 時做同樣的事，不是這次新增的風險)。
func killProcessGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}

const (
	// lingerPidFileEnv 是環境變數的名稱：測試腳本把背景子行程的行程代號寫到這個變數指向的檔案，測試之後用它確認子行程已經被終止。
	lingerPidFileEnv = "CHILD_PID_FILE"
	// lingerTimeout 是測試給指令的逾時上限：要比腳本寫出行程代號所需的時間長很多，又不能讓測試太慢。
	lingerTimeout = 2 * time.Second
	// lingerPipeDelay 是測試給輸出管線的等待上限；刻意比 lingerTimeout 長，確認「指令自己先結束、等管線時才超過逾時」不會被誤認成逾時。
	lingerPipeDelay = 3 * time.Second
	// lingerDeadline 是 runCommand 必須回傳的時限；背景子行程睡 20 秒，沒有修正時 runCommand 會一直等到它睡醒，所以時限要遠小於 20 秒。
	lingerDeadline = 10 * time.Second
	// processGoneTimeout 是終止行程之後，最久等多久讓它從系統消失 (終止訊號送出到行程真的消失之間有一小段時間)。
	processGoneTimeout = 3 * time.Second
	// processGonePoll 是等行程消失的時候，每隔多久檢查一次。
	processGonePoll = 50 * time.Millisecond
	// linuxZombieState 是 Linux 的 /proc/<pid>/stat 裡，殭屍行程 (已經結束、等著被父行程或 init 回收) 的狀態字元 Z。
	linuxZombieState = 'Z'
)

// exitLeavingChildScript 先把睡 20 秒的子行程放到背景 (它繼承了標準輸出與標準錯誤，所以輸出管線會一直開著)，
// 記下它的行程代號，然後 bash 自己立刻以結束碼 0 結束：指令已經結束，只剩子行程佔住輸出管線。
const exitLeavingChildScript = "sleep 20 &\necho $! > \"$" + lingerPidFileEnv + "\"\nexit 0\n"

// exitNonzeroLeavingChildScript 和 exitLeavingChildScript 一樣先把睡 20 秒的子行程放到背景並記下它的行程代號，
// 但 bash 立刻以結束碼 1 結束：指令已經失敗，只剩子行程佔住輸出管線。
// 這種情況 os/exec 回傳的是 ExitError (結束碼 1)，不是 ErrWaitDelay，所以只靠「有沒有回報 ErrWaitDelay」判斷要不要清理的話，子行程會殘留。
const exitNonzeroLeavingChildScript = "sleep 20 &\necho $! > \"$" + lingerPidFileEnv + "\"\nexit 1\n"

// waitingForChildScript 先把睡 20 秒的子行程放到背景 (同樣繼承了標準輸出與標準錯誤)，記下它的行程代號，然後 bash 留著等它：
// 指令還在執行時就超過逾時，必須連同背景的子行程一起終止。
const waitingForChildScript = "sleep 20 &\necho $! > \"$" + lingerPidFileEnv + "\"\nwait\n"

// readChildPid 讀出腳本寫在 path 的背景子行程的行程代號；讀不到或內容不對時讓測試立刻失敗。
func readChildPid(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("讀不到背景子行程的行程代號檔 (腳本可能沒有執行到寫檔的那一行)：%v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 1 {
		t.Fatalf("行程代號檔的內容不是有效的行程代號：%q (%v)", data, err)
	}
	return pid
}

// parseProcStatState 從 Linux 的 /proc/<pid>/stat 內容取出行程的狀態字元 (第三個欄位，例如 R、S、Z)；格式不如預期時 ok 是 false。
// stat 的格式是「行程代號 (行程名稱) 狀態 其他欄位…」，行程名稱放在括號裡，可以含空白、括號，甚至「) Z (」這種字樣，
// 所以不能用空白切開之後取第三個；要從「最後一個 )」之後開始切，狀態就是那之後的第一個欄位。
func parseProcStatState(stat string) (state byte, ok bool) {
	end := strings.LastIndexByte(stat, ')')
	if end < 0 {
		return 0, false
	}
	// fields 是最後一個 ) 之後，以空白切開的欄位 (自然也去掉結尾的換行)；第一個就是狀態
	fields := strings.Fields(stat[end+1:])
	if len(fields) == 0 || len(fields[0]) != 1 {
		return 0, false
	}
	return fields[0][0], true
}

// processIsZombie 判斷行程 pid 是不是殭屍：只有 Linux 讀得到 /proc/<pid>/stat，其他平台一律回傳 false；
// 讀不到檔案 (行程已經不存在，或這個環境沒有掛 /proc) 或格式不如預期時也是 false，由呼叫端改用別的方式判斷 (見 processGone)。
func processIsZombie(pid int) bool {
	if runtime.GOOS != "linux" {
		return false
	}
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}
	state, ok := parseProcStatState(string(data))
	return ok && state == linuxZombieState
}

// processGone 判斷行程 pid 現在是不是已經終止：
//   - 行程已經從系統消失 (訊號 0 回傳 ESRCH)，這是 macOS 唯一的判斷方式；
//   - 或是 Linux 上它停在殭屍狀態 (見 processIsZombie)。被終止的孤兒行程要等 init 回收才會真的消失，
//     沒有 init 回收的環境 (例如沒有 init 的容器) 裡它會一直是殭屍，這時 kill(pid, 0) 仍然成功，只靠它會誤以為行程還活著；
//     殭屍不會再執行任何程式，所以視為已終止。
//
// 讀不到 /proc/<pid>/stat 時不直接當成「已終止」，而是回到訊號 0 的判斷：沒有掛 /proc 的環境裡每個行程都讀不到，
// 直接當成已終止會讓這個檢查對還活著的行程也通過。
func processGone(pid int) bool {
	if processIsZombie(pid) {
		return true
	}
	// 訊號 0 不會真的送出訊號，只檢查行程還在不在：行程已經不存在時回傳 ESRCH
	return errors.Is(syscall.Kill(pid, syscall.Signal(0)), syscall.ESRCH)
}

// requireProcessGone 確認行程 pid 已經終止 (見 processGone，最多等 processGoneTimeout)；還活著時先把它殺掉 (免得留下殘留的行程) 再讓測試失敗。
func requireProcessGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(processGoneTimeout)
	for {
		if processGone(pid) {
			return
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(processGonePoll)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Errorf("背景子行程 (行程代號 %d) 在 runCommand 回傳之後仍然存在：不論指令怎麼結束 (結束碼 0、非 0、逾時) 都必須終止整個行程群組，只殺掉直接啟動的 bash 不夠", pid)
}

// TestParseProcStatState 確認從 /proc/<pid>/stat 取出狀態字元的做法：行程名稱放在括號裡，可以含空白與括號，必須從最後一個 ) 之後解析。
// 這個函式只處理文字，所以在 macOS 上也能跑；實際讀 /proc 的部分 (processIsZombie) 只有 Linux 會用到，這裡確認它的解析沒有被行程名稱騙到。
func TestParseProcStatState(t *testing.T) {
	// cases 是各種 stat 內容與預期取出的狀態
	cases := []struct {
		// name 是子測試名稱。
		name string
		// stat 是 /proc/<pid>/stat 的內容。
		stat string
		// wantState 是預期取出的狀態字元；格式不對時 wantOK 是 false，這個值不看。
		wantState byte
		// wantOK 是預期 parseProcStatState 認得這個格式。
		wantOK bool
	}{
		{name: "zombie", stat: "1234 (sleep) Z 1 1234 1234 0 -1 4228100 0 0\n", wantState: 'Z', wantOK: true},
		{name: "sleeping", stat: "1234 (sleep) S 1 1234 1234 0 -1 4194560 0 0\n", wantState: 'S', wantOK: true},
		{name: "name-with-space", stat: "1234 (my proc) Z 1 1234\n", wantState: 'Z', wantOK: true},
		{name: "name-with-parenthesis", stat: "1234 (a) b) c) R 1 1234\n", wantState: 'R', wantOK: true},
		{name: "name-looks-like-zombie-state", stat: "1234 (evil) Z (x) S 1 1234\n", wantState: 'S', wantOK: true},
		{name: "no-trailing-newline", stat: "1234 (sleep) Z", wantState: 'Z', wantOK: true},
		{name: "empty", stat: ""},
		{name: "no-parenthesis", stat: "1234 sleep Z 1 1234\n"},
		{name: "nothing-after-name", stat: "1234 (sleep)\n"},
		{name: "state-longer-than-one-character", stat: "1234 (sleep) ZZ 1 1234\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			state, ok := parseProcStatState(c.stat)
			if ok != c.wantOK {
				t.Fatalf("parseProcStatState(%q) 的 ok 預期 %v，實際是 %v", c.stat, c.wantOK, ok)
			}
			if ok && state != c.wantState {
				t.Errorf("parseProcStatState(%q) 預期狀態 %q，實際是 %q", c.stat, c.wantState, state)
			}
		})
	}
}

// TestScriptRunnerStopsLingeringChildProcess 確認 runCommand (git 與步驟腳本都靠它執行) 遇到「子行程留在背景佔住輸出管線」時不會一直等下去：
// 腳本把睡 20 秒的子行程放到背景 (它繼承標準輸出與標準錯誤)，runCommand 必須在 lingerDeadline (10 秒) 內回傳、回報正確的結果，
// 而且回傳之後那個子行程已經被終止 (見 processGone)。分成三種腳本：
//   - 腳本立刻以結束碼 0 結束，只剩子行程佔住管線：逾時管不到 (指令已經結束了)，只有 WaitDelay 讓 runCommand 在 lingerPipeDelay 之後放棄等管線，
//     回報 exec.ErrWaitDelay，並終止殘留的行程群組。沒有 WaitDelay 時，讀取輸出的動作會一直等到子行程睡醒 (20 秒)，超過時限；
//   - 腳本立刻以結束碼 1 結束，只剩子行程佔住管線：同樣等 lingerPipeDelay 之後放棄等管線，但 os/exec 這時回傳的是 ExitError，不是 ErrWaitDelay，
//     所以 runCommand 照約定不回報錯誤，結果是結束碼 1 (呼叫端看結束碼就知道失敗)；而且 lingerPipeDelay 比 lingerTimeout 長，
//     等管線的時候 context 已經到期，runCommand 也不能把這個結束碼 1 誤認成逾時。沒有在這種情況終止行程群組時，子行程會一直殘留；
//   - 腳本還在等子行程時就超過逾時 (lingerTimeout)：回報 context.DeadlineExceeded，而且必須連背景的子行程一起終止。
//     只殺掉 bash 的話，子行程仍然活著，行程代號的檢查會失敗 (WaitDelay 只讓 runCommand 比較早回傳，不會替它收尾)。
func TestScriptRunnerStopsLingeringChildProcess(t *testing.T) {
	tools := requireScriptTools(t)

	// cases 是三種讓輸出管線一直不關閉的腳本
	cases := []struct {
		// name 是子測試名稱。
		name string
		// script 是要執行的 bash 腳本，內容見 exitLeavingChildScript、exitNonzeroLeavingChildScript 與 waitingForChildScript。
		script string
		// wantErr 是 runCommand 預期回報的錯誤種類 (用 errors.Is 比對)；nil 代表預期不回報錯誤 (指令自己以非 0 結束碼結束，不算錯誤)，改檢查 wantExitCode。
		wantErr error
		// wantExitCode 是 wantErr 為 nil 時，預期的結束碼 (output.ExitCode)；wantErr 不是 nil 時不看。
		wantExitCode int
	}{
		{name: "script-exits-but-child-keeps-pipe-open", script: exitLeavingChildScript, wantErr: exec.ErrWaitDelay},
		{name: "script-exits-nonzero-and-child-keeps-pipe-open", script: exitNonzeroLeavingChildScript, wantExitCode: 1},
		{name: "script-still-running-at-timeout", script: waitingForChildScript, wantErr: context.DeadlineExceeded},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			pidFile := filepath.Join(dir, "child.pid")
			scriptPath := filepath.Join(dir, "linger.sh")
			if err := os.WriteFile(scriptPath, []byte(c.script), 0o600); err != nil {
				t.Fatalf("寫出測試腳本失敗：%v", err)
			}
			env := append(isolatedEnv(dir, dir), lingerPidFileEnv+"="+pidFile)
			// 這個測試的腳本沒有任何輸出，輸出上限用 git 與步驟腳本一樣的預設值就好 (零值是一個位元組都不收，要明確給值)
			limits := commandLimits{Timeout: lingerTimeout, PipeDelay: lingerPipeDelay, OutputLimit: defaultCommandLimits.OutputLimit}

			started := time.Now()
			output, err := runCommand(t.Context(), limits, dir, env, tools.bash, "--noprofile", "--norc", "-eo", "pipefail", scriptPath)
			elapsed := time.Since(started)

			// 先取得子行程的行程代號，才能在回傳之後確認它被終止；腳本沒來得及寫出來時 (例如機器太忙) 在這裡就失敗，訊息會說明
			pid := readChildPid(t, pidFile)
			if elapsed >= lingerDeadline {
				t.Errorf("runCommand 花了 %s 才回傳，必須在 %s 內回傳 (逾時 %s、等管線 %s)：背景的子行程佔住輸出管線時不能一直等下去", elapsed, lingerDeadline, lingerTimeout, lingerPipeDelay)
			}
			switch {
			case c.wantErr != nil:
				if !errors.Is(err, c.wantErr) {
					t.Errorf("runCommand 預期回報 %v，實際是：%v", c.wantErr, err)
				}
			case err != nil:
				// 指令自己以非 0 結束碼結束不算錯誤；回報了錯誤 (例如被當成逾時) 代表 runCommand 把它分類錯了
				t.Errorf("runCommand 預期不回報錯誤 (指令自己以結束碼 %d 結束)，實際是：%v", c.wantExitCode, err)
			case output.ExitCode != c.wantExitCode:
				t.Errorf("runCommand 預期回傳結束碼 %d，實際是 %d", c.wantExitCode, output.ExitCode)
			}
			requireProcessGone(t, pid)
		})
	}
}

const (
	// oversizeLimit 是輸出上限測試給指令的上限 (64 KiB)：比 git 與步驟腳本用的 outputLimit (1 MiB) 小很多，指令不用輸出太多就會超過，測試才快。
	oversizeLimit = 64 << 10
	// oversizeTimeout 是輸出上限測試給指令的逾時上限，刻意比 oversizeDeadline 長很多：
	// 測試要確認指令是因為輸出超過上限而被停止，不是一直跑到逾時才被停止 (逾時的錯誤是 context.DeadlineExceeded，不是 errOutputTooLarge)。
	oversizeTimeout = 30 * time.Second
	// oversizePipeDelay 是輸出上限測試給輸出管線的等待上限，同樣比 oversizeDeadline 長：
	// 停止指令時若沒有確實終止整個行程群組，輸出管線會一直開著，要等到這個上限才會被強制關閉，runCommand 就會超過 oversizeDeadline 才回傳，測試跟著失敗。
	oversizePipeDelay = 20 * time.Second
	// oversizeDeadline 是 runCommand 必須回傳的時限：輸出超過上限之後，指令必須很快就被停止，遠小於 oversizeTimeout 與 oversizePipeDelay。
	oversizeDeadline = 10 * time.Second
	// oversizeSafetyBytes 是「快速輸出」腳本最多會輸出的位元組數 (64 MiB，是 oversizeLimit 的 1024 倍)，由腳本裡的 head 限制。
	// 這是給測試自己的安全網：有人拿掉 runCommand 的輸出上限來驗證這個測試時，指令不會真的一路輸出到逾時 (yes 一秒可以輸出上 GB，收集輸出的記憶體會被吃光)，
	// 而是在 64 MiB 之後自己結束，runCommand 回傳 nil，測試以「沒有回報輸出超過上限」失敗。
	oversizeSafetyBytes = 64 << 20
	// trickleScriptLoop 是「慢速輸出」腳本的共同部分：永遠不會自己結束，每圈輸出 4096 個字元 (一個 0 填滿到 4096 位數)，再睡 1 毫秒。
	// 它只有被停止才會結束，用來確認 runCommand 真的會把還在輸出的指令停下來；輸出速度有限 (每秒幾 MB)，
	// 所以就算輸出上限被拿掉，指令跑到逾時 (oversizeTimeout) 為止收集到的輸出也不會大到吃光記憶體。
	trickleScriptLoop = "printf '%04096d' 0"
)

// fastStdoutScript 用 yes 以最快的速度寫出標準輸出，最多 oversizeSafetyBytes 個位元組 (見 oversizeSafetyBytes)；
// 用來確認輸出速度很快、管線隨時是滿的時候，runCommand 仍然能停止指令 (管線的另一端有被讀走，不會卡住指令也不會卡住 runCommand)。
var fastStdoutScript = "yes | head -c " + strconv.Itoa(oversizeSafetyBytes) + "\n"

// fastStderrScript 和 fastStdoutScript 一樣，但寫出的是標準錯誤。
var fastStderrScript = "yes | head -c " + strconv.Itoa(oversizeSafetyBytes) + " >&2\n"

// trickleStdoutScript 是永遠不會自己結束的慢速腳本 (見 trickleScriptLoop)，寫出標準輸出。
const trickleStdoutScript = "while :; do " + trickleScriptLoop + "; sleep 0.001; done\n"

// trickleStderrScript 和 trickleStdoutScript 一樣，但寫出的是標準錯誤。
const trickleStderrScript = "while :; do " + trickleScriptLoop + " >&2; sleep 0.001; done\n"

// requireCommands 確認 names 列出的外部程式都找得到；任何一個找不到時以 t.Skip 結束測試並寫出原因，不讓測試靜默通過。
func requireCommands(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("找不到 %s，無法執行這個測試用的腳本，略過這個行為測試：%v", name, err)
		}
	}
}

// runBashScript 把 script 寫成檔案，用和步驟腳本相同的方式 (bash --noprofile --norc -eo pipefail) 在臨時目錄裡以 limits 的上限執行，回傳 runCommand 的結果。
func runBashScript(t *testing.T, tools scriptTools, limits commandLimits, script string) (commandOutput, error) {
	t.Helper()
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "output.sh")
	if err := os.WriteFile(scriptPath, []byte(script), 0o600); err != nil {
		t.Fatalf("寫出測試腳本失敗：%v", err)
	}
	return runCommand(t.Context(), limits, dir, isolatedEnv(dir, dir), tools.bash, "--noprofile", "--norc", "-eo", "pipefail", scriptPath)
}

// TestScriptRunnerStopsOnOversizedOutput 確認 runCommand 遇到一直輸出的指令時，會在輸出超過上限的時候把它停下來，不會一路收集到逾時 (記憶體也會跟著一直長大)：
// 腳本持續寫出標準輸出或標準錯誤，runCommand 必須在 oversizeDeadline (10 秒) 內回傳 (逾時是 30 秒、等管線是 20 秒，都比時限長很多)、
// 回報包住 errOutputTooLarge 的錯誤而且不是逾時 (不包住 context.DeadlineExceeded)，
// 超過上限的那個串流只保留剛好上限長度的內容 (被截斷)，另一個串流沒有輸出。分成兩種輸出方式、各寫到標準輸出與標準錯誤：
//   - 快速 (yes)：輸出速度極快、管線隨時是滿的，確認 runCommand 讀走並丟掉超過的內容，沒有卡住指令也沒有卡住自己；
//   - 慢速 (每圈 4 KiB 再睡 1 毫秒的無窮迴圈)：不會自己結束，確認指令是被 runCommand 停止的。
//
// 沒有輸出上限時：快速腳本輸出到 oversizeSafetyBytes 就自己結束，runCommand 回傳 nil；慢速腳本一直跑到逾時，runCommand 回傳逾時的錯誤，兩者都讓這個測試失敗。
func TestScriptRunnerStopsOnOversizedOutput(t *testing.T) {
	tools := requireScriptTools(t)
	requireCommands(t, "yes", "head", "sleep")

	// cases 是四種一直輸出的腳本
	cases := []struct {
		// name 是子測試名稱。
		name string
		// script 是要執行的 bash 腳本。
		script string
		// onStderr 表示腳本寫的是標準錯誤；false 是標準輸出。
		onStderr bool
	}{
		{name: "stdout-fast", script: fastStdoutScript},
		{name: "stderr-fast", script: fastStderrScript, onStderr: true},
		{name: "stdout-trickle", script: trickleStdoutScript},
		{name: "stderr-trickle", script: trickleStderrScript, onStderr: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			limits := commandLimits{Timeout: oversizeTimeout, PipeDelay: oversizePipeDelay, OutputLimit: oversizeLimit}

			started := time.Now()
			output, err := runBashScript(t, tools, limits, c.script)
			elapsed := time.Since(started)

			if elapsed >= oversizeDeadline {
				t.Errorf("runCommand 花了 %s 才回傳，必須在 %s 內回傳 (逾時 %s、等管線 %s)：輸出超過上限之後必須馬上停止指令", elapsed, oversizeDeadline, oversizeTimeout, oversizePipeDelay)
			}
			if !errors.Is(err, errOutputTooLarge) {
				t.Errorf("runCommand 預期回報輸出超過上限 (%v)，實際是：%v", errOutputTooLarge, err)
			}
			if errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("輸出超過上限被停止不是逾時，錯誤不能包住 %v，實際是：%v", context.DeadlineExceeded, err)
			}

			// wantStdoutLen 與 wantStderrLen 是兩個串流預期保留的長度：超過上限的那個剛好是上限，另一個沒有輸出
			wantStdoutLen, wantStderrLen := oversizeLimit, 0
			if c.onStderr {
				wantStdoutLen, wantStderrLen = 0, oversizeLimit
			}
			if len(output.Stdout) != wantStdoutLen || len(output.Stderr) != wantStderrLen {
				t.Errorf("標準輸出與標準錯誤預期保留 %d 與 %d 個位元組，實際是 %d 與 %d", wantStdoutLen, wantStderrLen, len(output.Stdout), len(output.Stderr))
			}
		})
	}
}

// TestScriptRunnerOutputLimitBoundary 確認輸出上限的邊界與計算方式：
//   - 標準輸出與標準錯誤各自計算，不是加總：兩個串流都剛好寫滿上限 (加起來是兩倍) 時不算超過，內容完整保留，結束碼照常回傳；
//   - 只多一個位元組就算超過：指令寫完之後自己以結束碼 0 結束，runCommand 仍然回報包住 errOutputTooLarge 的錯誤
//     (輸出已經被截斷，不能拿去做判斷)，錯誤指出是哪一個串流超過，超過的串流只保留上限長度的內容。
func TestScriptRunnerOutputLimitBoundary(t *testing.T) {
	tools := requireScriptTools(t)
	requireCommands(t, "head")

	// writeZeros 回傳一行寫出 count 個位元組 (全是 0) 的指令：onStdout 是 true 時寫到標準輸出，否則寫到標準錯誤
	writeZeros := func(count int, onStdout bool) string {
		command := "head -c " + strconv.Itoa(count) + " /dev/zero"
		if !onStdout {
			command += " >&2"
		}
		return command + "\n"
	}

	// cases 是各種寫入量與預期的結果
	cases := []struct {
		// name 是子測試名稱。
		name string
		// script 是要執行的 bash 腳本。
		script string
		// wantStream 是預期超過上限的串流名稱 (出現在錯誤訊息裡)；空字串代表預期沒有超過、不回報錯誤。
		wantStream string
		// wantStdoutLen 是預期保留的標準輸出長度。
		wantStdoutLen int
		// wantStderrLen 是預期保留的標準錯誤長度。
		wantStderrLen int
	}{
		{
			name:          "both-streams-exactly-at-limit",
			script:        writeZeros(oversizeLimit, true) + writeZeros(oversizeLimit, false),
			wantStdoutLen: oversizeLimit,
			wantStderrLen: oversizeLimit,
		},
		{
			name:          "stdout-one-byte-over",
			script:        writeZeros(oversizeLimit+1, true),
			wantStream:    "stdout",
			wantStdoutLen: oversizeLimit,
		},
		{
			name:          "stderr-one-byte-over",
			script:        writeZeros(oversizeLimit+1, false),
			wantStream:    "stderr",
			wantStderrLen: oversizeLimit,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			limits := commandLimits{Timeout: oversizeTimeout, PipeDelay: oversizePipeDelay, OutputLimit: oversizeLimit}

			output, err := runBashScript(t, tools, limits, c.script)

			if c.wantStream == "" {
				if err != nil {
					t.Errorf("兩個串流都沒有超過上限，runCommand 預期不回報錯誤，實際是：%v", err)
				}
				if output.ExitCode != 0 {
					t.Errorf("腳本以結束碼 0 結束，runCommand 預期回傳結束碼 0，實際是 %d", output.ExitCode)
				}
			} else {
				if !errors.Is(err, errOutputTooLarge) {
					t.Errorf("runCommand 預期回報輸出超過上限 (%v)，實際是：%v", errOutputTooLarge, err)
				} else if !strings.Contains(err.Error(), c.wantStream) {
					t.Errorf("錯誤訊息必須指出超過上限的是 %s，實際是：%v", c.wantStream, err)
				}
			}
			if len(output.Stdout) != c.wantStdoutLen || len(output.Stderr) != c.wantStderrLen {
				t.Errorf("標準輸出與標準錯誤預期保留 %d 與 %d 個位元組，實際是 %d 與 %d", c.wantStdoutLen, c.wantStderrLen, len(output.Stdout), len(output.Stderr))
			}
		})
	}
}
