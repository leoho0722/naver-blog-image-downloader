//go:build !unix

package workflows

import "os/exec"

// 這個檔案是非 unix (例如 Windows) 的版本：沒有 Setpgid 與對整個行程群組送訊號的 kill，所以不處理行程群組，也不啟動監督行程。
// 逾時或輸出超過上限時只終止直接啟動的 bash 或 git (os/exec 的預設做法)，仍靠 runCommand 設定的 WaitDelay 限制等待輸出管線的時間，不會一直卡住。
// runCommand 不論指令怎麼結束 (結束碼 0、非 0、逾時、等管線逾時、輸出超過上限) 都會在回傳前呼叫 processGroup 的 stop，這裡的版本什麼都不做，所以不會多終止任何行程。
// 驗證行程群組與監督行程的測試要用 unix 的 syscall，所以只在 process_group_unix_test.go 裡。

// processGroup 在非 unix 是一個空的型別，只讓 runCommand 兩個平台都能編譯 (見檔案開頭的說明)。
type processGroup struct{}

// startProcessGroup 在非 unix 不啟動任何行程，永遠成功。
func startProcessGroup() (*processGroup, error) { return &processGroup{}, nil }

// id 在非 unix 沒有行程群組，回傳 0。
func (g *processGroup) id() int { return 0 }

// join 在非 unix 不做任何事 (見檔案開頭的說明)：cmd 維持 os/exec 的預設做法。
func (g *processGroup) join(cmd *exec.Cmd) {}

// stop 在非 unix 不做任何事 (見檔案開頭的說明)。
func (g *processGroup) stop() {}
