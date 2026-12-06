//go:build !unix

package workflows

import "os/exec"

// 這個檔案是非 unix (例如 Windows) 的版本：沒有 Setpgid 與對整個行程群組送訊號的 kill，所以不處理行程群組。
// 逾時時只終止直接啟動的 bash 或 git (os/exec 的預設做法)，仍靠 runCommand 設定的 WaitDelay 限制等待輸出管線的時間，不會一直卡住。
// 驗證行程群組有被終止的測試要用 unix 的 syscall，所以只在 process_group_unix_test.go 裡。

// isolateProcessGroup 在非 unix 不做任何事 (見檔案開頭的說明)。
func isolateProcessGroup(cmd *exec.Cmd) {}

// killProcessGroup 在非 unix 不做任何事 (見檔案開頭的說明)。
func killProcessGroup(cmd *exec.Cmd) {}
