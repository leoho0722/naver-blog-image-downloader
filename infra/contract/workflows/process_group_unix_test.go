//go:build unix

package workflows

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// 這個檔案放 unix (Linux 與 macOS 都是) 才有的行程群組處理，以及確認它真的有用的測試。
// skip_steps_behavior_test.go 的 runCommand 用 isolateProcessGroup 讓 git 與 bash 自成一個行程群組，逾時時殺掉整個群組，
// 用 killProcessGroup 在指令已經結束、卻有子行程佔住輸出管線時清掉殘留的行程；
// 這些要用 syscall 的 Setpgid 與 Kill，所以放在 build tag 為 unix 的檔案，非 unix 的版本見 process_group_other_test.go。

// isolateProcessGroup 讓 cmd 與它啟動的子行程自成一個新的行程群組，並讓逾時時終止整個群組 (不只 cmd 本身)。
// 必須在 cmd.Start (或 cmd.Run) 之前呼叫，而且 cmd 要由 exec.CommandContext 建立 (逾時才會呼叫 cmd.Cancel)。
func isolateProcessGroup(cmd *exec.Cmd) {
	// Setpgid 讓 cmd 啟動時另外成立一個行程群組 (群組代號就是 cmd 自己的行程代號)，它啟動的子行程預設留在同一個群組裡。
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Cancel 在逾時 (context 到期) 時由 os/exec 呼叫；預設只殺掉 cmd 本身，這裡改成殺掉整個行程群組。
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

// killProcessGroup 終止 cmd 所在的整個行程群組，用在 cmd 已經結束、但它留在背景的子行程還活著的時候；cmd 必須已經啟動過。
// 群組已經不存在也沒關係：目的只是確保不留下殘留的行程，所以不回報錯誤。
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
)

// exitLeavingChildScript 先把睡 20 秒的子行程放到背景 (它繼承了標準輸出與標準錯誤，所以輸出管線會一直開著)，
// 記下它的行程代號，然後 bash 自己立刻以結束碼 0 結束：指令已經結束，只剩子行程佔住輸出管線。
const exitLeavingChildScript = "sleep 20 &\necho $! > \"$" + lingerPidFileEnv + "\"\nexit 0\n"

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

// requireProcessGone 確認行程 pid 已經不存在 (最多等 processGoneTimeout)；還活著時先把它殺掉 (免得留下殘留的行程) 再讓測試失敗。
func requireProcessGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(processGoneTimeout)
	for {
		// 訊號 0 不會真的送出訊號，只檢查行程還在不在：行程已經不存在時回傳 ESRCH
		if err := syscall.Kill(pid, syscall.Signal(0)); errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(processGonePoll)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Errorf("背景子行程 (行程代號 %d) 在 runCommand 回傳之後仍然存在：逾時或殘留時必須終止整個行程群組，只殺掉直接啟動的 bash 不夠", pid)
}

// TestScriptRunnerStopsLingeringChildProcess 確認 runCommand (git 與步驟腳本都靠它執行) 遇到「子行程留在背景佔住輸出管線」時不會一直等下去：
// 腳本把睡 20 秒的子行程放到背景 (它繼承標準輸出與標準錯誤)，runCommand 必須在 lingerDeadline (10 秒) 內回傳、回報正確的原因，
// 而且回傳之後那個子行程已經被終止。分成兩種腳本：
//   - 腳本立刻以結束碼 0 結束，只剩子行程佔住管線：逾時管不到 (指令已經結束了)，只有 WaitDelay 讓 runCommand 在 lingerPipeDelay 之後放棄等管線，
//     回報 exec.ErrWaitDelay，並終止殘留的行程群組。沒有 WaitDelay 時，讀取輸出的動作會一直等到子行程睡醒 (20 秒)，超過時限；
//   - 腳本還在等子行程時就超過逾時 (lingerTimeout)：回報 context.DeadlineExceeded，而且必須連背景的子行程一起終止。
//     只殺掉 bash 的話，子行程仍然活著，行程代號的檢查會失敗 (WaitDelay 只讓 runCommand 比較早回傳，不會替它收尾)。
func TestScriptRunnerStopsLingeringChildProcess(t *testing.T) {
	tools := requireScriptTools(t)

	// cases 是兩種讓輸出管線一直不關閉的腳本
	cases := []struct {
		// name 是子測試名稱。
		name string
		// script 是要執行的 bash 腳本，內容見 exitLeavingChildScript 與 waitingForChildScript。
		script string
		// wantErr 是 runCommand 預期回報的錯誤種類 (用 errors.Is 比對)。
		wantErr error
	}{
		{name: "script-exits-but-child-keeps-pipe-open", script: exitLeavingChildScript, wantErr: exec.ErrWaitDelay},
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
			limits := commandLimits{Timeout: lingerTimeout, PipeDelay: lingerPipeDelay}

			started := time.Now()
			_, err := runCommand(t.Context(), limits, dir, env, tools.bash, "--noprofile", "--norc", "-eo", "pipefail", scriptPath)
			elapsed := time.Since(started)

			// 先取得子行程的行程代號，才能在回傳之後確認它被終止；腳本沒來得及寫出來時 (例如機器太忙) 在這裡就失敗，訊息會說明
			pid := readChildPid(t, pidFile)
			if elapsed >= lingerDeadline {
				t.Errorf("runCommand 花了 %s 才回傳，必須在 %s 內回傳 (逾時 %s、等管線 %s)：背景的子行程佔住輸出管線時不能一直等下去", elapsed, lingerDeadline, lingerTimeout, lingerPipeDelay)
			}
			if !errors.Is(err, c.wantErr) {
				t.Errorf("runCommand 預期回報 %v，實際是：%v", c.wantErr, err)
			}
			requireProcessGone(t, pid)
		})
	}
}
