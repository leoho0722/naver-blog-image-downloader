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

// 這個檔案的測試會真的執行 deploy-component.yml 更新正式 stack 的步驟 (Update production stacks) 的 run 腳本，
// 確認 Platform CD 的三個 stack 實際上依序更新，而且前面的失敗時不會更新後面的。
//
// 為什麼要執行：TestPlatformCDUpdatesStacksInOrder 讀的是腳本的「文字」，只能確認有逐行讀入清單、有 set -euo pipefail、沒有吞掉失敗的寫法，
// 看不出腳本實際跑起來，前面的 stack 失敗時是不是真的停下來、後面的 stack 是不是真的沒有被更新。所以這裡實際在暫存目錄執行腳本，看結束碼與每個 stack 有沒有被更新。
//
// 做法 (和 image_inputs_behavior_test.go 一樣，用同一個 runCommand 與 isolatedEnv)：
//   - 從 deploy-component.yml 的 deploy job 取出更新 stack 的步驟 (含唯一一個 aws cloudformation deploy 的步驟)，寫成檔案，
//     以 GitHub 在步驟沒有寫 shell 時使用的 bash -e 執行；
//   - stacks 輸入使用 Platform CD 呼叫端真正傳入的清單；
//   - 不連 AWS：在暫存目錄放一個假的 aws 指令並排在 PATH 最前面，它只把每次呼叫的 --stack-name 記錄到檔案，
//     指定的 stack 就以結束碼 1 結束，其他 stack 以結束碼 0 結束；
//   - 步驟的 env 鍵必須和 workflow 宣告的剛好相同，之後有人替步驟新增環境變數時，測試會立刻失敗，不會拿缺值的環境變數跑過；
//   - 找不到 bash 時以 t.Skip 寫出原因。
//
// 斷言只看結束碼與假的 aws 被呼叫的 stack 名稱 (依序)，不比對腳本的輸出。

const (
	// fakeAWSCallLogEnv 是假的 aws 指令記錄被呼叫的 stack 名稱所用的檔案路徑，放在環境變數裡，每次呼叫附加一行。
	fakeAWSCallLogEnv = "FAKE_AWS_CALL_LOG"
	// fakeAWSFailStackEnv 是假的 aws 指令要讓哪一個 stack 的更新失敗 (結束碼 1) 的環境變數；空字串代表全部成功。
	fakeAWSFailStackEnv = "FAKE_AWS_FAIL_STACK"
	// fakeAWSScript 是假的 aws 指令的內容：從引數找出 --stack-name 後面的值，附加到記錄檔，
	// 如果它就是要失敗的 stack 就以結束碼 1 結束，否則以結束碼 0 結束。只用 sh 內建的指令，不需要其他外部程式。
	fakeAWSScript = `#!/bin/sh
STACK=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--stack-name" ]; then
    STACK="$2"
  fi
  shift
done
echo "$STACK" >> "$` + fakeAWSCallLogEnv + `"
if [ -n "$` + fakeAWSFailStackEnv + `" ] && [ "$STACK" = "$` + fakeAWSFailStackEnv + `" ]; then
  exit 1
fi
exit 0
`
)

// platformUpdateStepEnvNames 是更新正式 stack 的步驟自己宣告的 env 名稱 (已排序)：
// 清單 STACKS、有映像時才用到的映像位置 IMAGE_URI，以及正式執行角色 EXECUTION_ROLE_ARN。必須和 workflow 宣告的剛好相同。
var platformUpdateStepEnvNames = []string{"EXECUTION_ROLE_ARN", "IMAGE_URI", "STACKS"}

// platformStackUpdateResult 是用假的 aws 執行完更新步驟的結果。
type platformStackUpdateResult struct {
	// ExitCode 是更新步驟的 bash 結束時的結束碼。
	ExitCode int
	// UpdatedStacks 是假的 aws 依序被呼叫的 stack 名稱 (一個 stack 一次)，沒有任何呼叫時是空的。
	UpdatedStacks []string
}

// runPlatformStackUpdate 在全新的暫存目錄裡，以假的 aws 執行更新正式 stack 的步驟，stacks 是 stacks 輸入的內容，
// failStack 是要讓更新失敗的 stack 名稱 (空字串代表全部成功)。
// bash 無法啟動、腳本逾時、結束後留下的子行程一直佔住輸出管線，或輸出超過上限 (見 runCommand) 時，讓測試立刻失敗。
func runPlatformStackUpdate(t *testing.T, bash string, step stepView, stacks, failStack string) platformStackUpdateResult {
	t.Helper()
	if step.Run == "" {
		t.Fatalf("步驟 %q 必須是 run 步驟 (這個測試要執行它的腳本)，實際沒有 run 腳本", step.Name)
	}
	if declared := slices.Sorted(maps.Keys(step.Env)); !slices.Equal(declared, platformUpdateStepEnvNames) {
		t.Fatalf("步驟 %q 在 workflow 宣告的 env 是 %q，測試給定的是 %q：兩邊必須剛好相同，否則測試會拿缺值的環境變數執行腳本 (或漏給新增的變數)", step.Name, declared, platformUpdateStepEnvNames)
	}

	// root 底下有 work (腳本的工作目錄)、home (HOME)、bin (放假的 aws)、runner-temp (RUNNER_TEMP)，以及步驟腳本與 aws 呼叫的記錄檔
	root := t.TempDir()
	work, home, bin, runnerTemp := filepath.Join(root, "work"), filepath.Join(root, "home"), filepath.Join(root, "bin"), filepath.Join(root, "runner-temp")
	for _, dir := range []string{work, home, bin, runnerTemp} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatalf("建立 %s 失敗：%v", dir, err)
		}
	}
	// 假的 aws 必須有執行權限
	if err := os.WriteFile(filepath.Join(bin, "aws"), []byte(fakeAWSScript), 0o755); err != nil {
		t.Fatalf("寫出假的 aws 失敗：%v", err)
	}
	scriptPath := filepath.Join(root, "step.sh")
	if err := os.WriteFile(scriptPath, []byte(step.Run), 0o600); err != nil {
		t.Fatalf("寫出步驟腳本失敗：%v", err)
	}
	logPath := filepath.Join(root, "aws-calls.log")

	// scriptEnv 是這次執行腳本的完整環境變數：隔離的基本環境 (PATH 改成假的 aws 排最前面)，加上步驟的 env 與假的 aws 需要的變數
	scriptEnv := slices.DeleteFunc(isolatedEnv(root, home), func(entry string) bool { return strings.HasPrefix(entry, "PATH=") })
	scriptEnv = append(scriptEnv,
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"RUNNER_TEMP="+runnerTemp,
		// 清單：Platform CD 呼叫端真正傳入的 stacks
		"STACKS="+stacks,
		// 映像位置：平台沒有映像，用不到，給空字串
		"IMAGE_URI=",
		// 執行角色：假的 aws 不會用它，給一個不是 ARN 的占位字串
		"EXECUTION_ROLE_ARN=example-execution-role",
		fakeAWSCallLogEnv+"="+logPath,
		fakeAWSFailStackEnv+"="+failStack,
	)
	output, err := runCommand(t.Context(), defaultCommandLimits, work, scriptEnv, bash, githubDefaultShellFlag, scriptPath)
	if err != nil {
		t.Fatalf("執行 %s 來跑步驟 %q 失敗：%v\n標準輸出：%s\n標準錯誤：%s", bash, step.Name, err, output.Stdout, output.Stderr)
	}

	// 沒有任何呼叫時記錄檔不存在，視為沒有更新任何 stack
	var updated []string
	if content, err := os.ReadFile(logPath); err == nil {
		updated = inputLines(string(content))
	} else if !os.IsNotExist(err) {
		t.Fatalf("讀取假的 aws 的記錄檔失敗：%v", err)
	}
	return platformStackUpdateResult{ExitCode: output.ExitCode, UpdatedStacks: updated}
}

// spectra-scenario: delivery-pipelines / Release a platform version
// spectra-scenario: delivery-pipelines / Do not release the platform after a failed stack update
// TestPlatformCDStopsAfterFailedStackUpdate 實際執行更新正式 stack 的步驟 (stacks 輸入取自 Platform CD 呼叫端，aws 以假的取代)，確認：
//   - 三個 stack 都成功：步驟以結束碼 0 結束，依序更新 prod-photo-storage、prod-api-gateway 與 prod-web-hosting；
//   - photo-storage 更新失敗：步驟以非 0 結束碼結束，只更新了 prod-photo-storage，另外兩個完全沒有被更新；
//   - API Gateway 更新失敗：步驟以非 0 結束碼結束，photo-storage 已更新、API Gateway 有嘗試更新，網站主機完全沒有被更新；
//   - 網站主機更新失敗：步驟以非 0 結束碼結束，三個都有嘗試更新 (整個步驟失敗，release job 因此不會執行)。
//
// 步驟失敗時 release job 不會執行 (release 只依賴 deploy)，由 TestPlatformCDUpdatesStacksInOrder 檢查。
func TestPlatformCDStopsAfterFailedStackUpdate(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("找不到 bash，無法執行 workflow 步驟的腳本，略過這個行為測試：%v", err)
	}
	_, steps := loadBackendCD(t)
	deploys := cloudFormationDeploys(steps["deploy"])
	if len(deploys) != 1 {
		t.Fatalf("deploy job 必須只有一個 aws cloudformation deploy (放在逐行讀取 stacks 輸入的迴圈裡)，實際有 %d 個", len(deploys))
	}
	update := deploys[0].Step
	stacks := platformCallerInputs(t)["stacks"]

	// 預期的更新順序：Platform CD 的三個 stack 名稱
	wantOrder := []string{platformPhotoStorageStackName, platformAPIGatewayStackName, platformWebHostingStackName}
	cases := []struct {
		// name 是子測試名稱，說明哪一個 stack 失敗。
		name string
		// failStack 是要讓更新失敗的 stack 名稱，空字串代表全部成功。
		failStack string
		// wantSuccess 表示預期步驟是否成功 (結束碼 0)。
		wantSuccess bool
		// wantUpdated 是預期假的 aws 依序被呼叫的 stack 名稱。
		wantUpdated []string
	}{
		{"all_succeed", "", true, wantOrder},
		{"photo_storage_fails", platformPhotoStorageStackName, false, []string{platformPhotoStorageStackName}},
		{"api_gateway_fails", platformAPIGatewayStackName, false, wantOrder[:2]},
		{"web_hosting_fails", platformWebHostingStackName, false, wantOrder},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			result := runPlatformStackUpdate(t, bash, update, stacks, c.failStack)
			// wantExit 是預期結束碼的說明，只用在失敗訊息
			wantExit := "不是 0 (失敗)"
			if c.wantSuccess {
				wantExit = "是 0 (成功)"
			}
			if succeeded := result.ExitCode == 0; succeeded != c.wantSuccess {
				t.Errorf("更新步驟的結束碼預期%s，實際是 %d", wantExit, result.ExitCode)
			}
			if !slices.Equal(result.UpdatedStacks, c.wantUpdated) {
				t.Errorf("依序更新的 stack 必須是 %q，實際是 %q", c.wantUpdated, result.UpdatedStacks)
			}
		})
	}
}
