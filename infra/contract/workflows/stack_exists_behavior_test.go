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

// 這個檔案檢查「部署前先確認 stack 存在」的兩個步驟：deploy-component.yml 的 Check production stacks exist 與
// deploy-test.yml 的 Check test stacks exist。除了位置，也真的執行它們的 run 腳本，
// 確認 stack 不存在、查詢失敗或只有變更集時步驟都會失敗，不會讓後面的 aws cloudformation deploy 建立一個新的 stack。
// aws 以假的取代，不連 AWS；做法和 platform_cd_behavior_test.go 相同。

const (
	// productionStacksCheckStepName 是 deploy-component.yml 確認正式 stack 都存在的步驟名稱。
	productionStacksCheckStepName = "Check production stacks exist"
	// testStacksCheckStepName 是 deploy-test.yml 確認四個測試 stack 都存在的步驟名稱。
	testStacksCheckStepName = "Check test stacks exist"
	// fakeAWSStatusDirEnv 是假的 aws 讀取 stack 狀態的資料夾：每個 stack 一個同名檔案，內容是它的狀態；沒有檔案代表 stack 不存在。
	fakeAWSStatusDirEnv = "FAKE_AWS_STATUS_DIR"
	// fakeAWSDescribeScript 是假的 aws 指令：只接受 cloudformation describe-stacks，其他指令以結束碼 97 結束。
	// 它記錄每次被查詢的 stack 名稱；狀態檔不存在時照真正的 aws 印出錯誤，並以結束碼 254 結束。
	fakeAWSDescribeScript = `#!/bin/sh
if [ "$1 $2" != "cloudformation describe-stacks" ]; then
  exit 97
fi
STACK=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--stack-name" ]; then
    STACK="$2"
  fi
  shift
done
echo "$STACK" >> "$` + fakeAWSCallLogEnv + `"
if [ ! -f "$` + fakeAWSStatusDirEnv + `/$STACK" ]; then
  echo "An error occurred (ValidationError) when calling the DescribeStacks operation: Stack with id $STACK does not exist" >&2
  exit 254
fi
read -r STATUS < "$` + fakeAWSStatusDirEnv + `/$STACK"
echo "$STATUS"
`
)

// runStackExistsStep 在全新的暫存目錄裡，以假的 aws 執行確認 stack 存在的步驟 step。
// stepEnv 是步驟自己的 env (名稱必須和 workflow 宣告的剛好相同)；statuses 是每個存在的 stack 的狀態，不在裡面的 stack 視為不存在。
// 回傳步驟的執行結果，以及假的 aws 依序被查詢的 stack 名稱。
func runStackExistsStep(t *testing.T, bash string, step stepView, stepEnv, statuses map[string]string) (commandOutput, []string) {
	t.Helper()
	if declared, given := slices.Sorted(maps.Keys(step.Env)), slices.Sorted(maps.Keys(stepEnv)); !slices.Equal(declared, given) {
		t.Fatalf("步驟 %q 在 workflow 宣告的 env 是 %q，測試給定的是 %q：兩邊必須剛好相同", step.Name, declared, given)
	}
	root := t.TempDir()
	work, home, bin, statusDir := filepath.Join(root, "work"), filepath.Join(root, "home"), filepath.Join(root, "bin"), filepath.Join(root, "statuses")
	for _, dir := range []string{work, home, bin, statusDir} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatalf("建立 %s 失敗：%v", dir, err)
		}
	}
	for stack, status := range statuses {
		if err := os.WriteFile(filepath.Join(statusDir, stack), []byte(status+"\n"), 0o600); err != nil {
			t.Fatalf("寫出 stack 狀態檔失敗：%v", err)
		}
	}
	if err := os.WriteFile(filepath.Join(bin, "aws"), []byte(fakeAWSDescribeScript), 0o755); err != nil {
		t.Fatalf("寫出假的 aws 失敗：%v", err)
	}
	scriptPath, logPath := filepath.Join(root, "step.sh"), filepath.Join(root, "aws-calls.log")
	if err := os.WriteFile(scriptPath, []byte(step.Run), 0o600); err != nil {
		t.Fatalf("寫出步驟腳本失敗：%v", err)
	}
	scriptEnv := slices.DeleteFunc(isolatedEnv(root, home), func(entry string) bool { return strings.HasPrefix(entry, "PATH=") })
	scriptEnv = append(scriptEnv, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), fakeAWSCallLogEnv+"="+logPath, fakeAWSStatusDirEnv+"="+statusDir)
	for name, value := range stepEnv {
		scriptEnv = append(scriptEnv, name+"="+value)
	}
	output, err := runCommand(t.Context(), defaultCommandLimits, work, scriptEnv, bash, githubDefaultShellFlag, scriptPath)
	if err != nil {
		t.Fatalf("執行 %s 來跑步驟 %q 失敗：%v", bash, step.Name, err)
	}
	content, err := os.ReadFile(logPath)
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("讀取假的 aws 的記錄檔失敗：%v", err)
	}
	return output, inputLines(string(content))
}

// requireStackCheckBeforeChanges 確認步驟 check 排在取得 AWS 憑證之後，登入 ECR、推送映像與更新任何 stack 之前，而且沒有 if，不會被略過。
func requireStackCheckBeforeChanges(t *testing.T, steps []stepView, check stepView) {
	t.Helper()
	if check.If != "" {
		t.Errorf("步驟 %q 不能有 if (實際是 %q)：略過它就可能建立新的 stack", check.Name, check.If)
	}
	configure, found := findStep(steps, func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "aws-actions/configure-aws-credentials@")
	})
	if !found || configure.Index > check.Index {
		t.Errorf("步驟 %q 必須在取得 AWS 憑證之後", check.Name)
	}
	for _, step := range steps {
		changes := strings.HasPrefix(step.Uses, "aws-actions/amazon-ecr-login@") ||
			len(findCommands(step.Run, "docker", "push")) > 0 || len(findCommands(step.Run, "aws", "cloudformation", "deploy")) > 0
		if changes && step.Index < check.Index {
			t.Errorf("步驟 %q 會登入 ECR、推送映像或更新 stack，必須在 %q 之後", step.Name, check.Name)
		}
	}
}

// stackExistsCase 是「部署前確認 stack 存在」的一組 stack 狀態與預期結果，正式與測試部署的測試共用。
type stackExistsCase struct {
	// name 是子測試名稱。
	name string
	// statuses 是存在的 stack 與它的狀態；不在裡面的 stack 視為不存在。
	statuses map[string]string
	// wantQueried 是預期依序查詢的 stack。
	wantQueried []string
	// wantRejected 是預期讓步驟失敗的 stack；空字串代表預期步驟成功。
	wantRejected string
}

// requireStackExistsResult 執行確認 stack 存在的步驟 check，確認結果和案例 c 相同：
// 預期成功時結束碼是 0、沒有錯誤訊息；預期失敗時結束碼不是 0，而且剛好一行錯誤訊息指出是哪個 stack。
func requireStackExistsResult(t *testing.T, bash string, check stepView, stepEnv map[string]string, c stackExistsCase) {
	t.Helper()
	output, queried := runStackExistsStep(t, bash, check, stepEnv, c.statuses)
	if !slices.Equal(queried, c.wantQueried) {
		t.Errorf("依序查詢的 stack 必須是 %q，實際是 %q", c.wantQueried, queried)
	}
	// messages 是步驟印出的 workflow 錯誤訊息，每則一行
	var messages []string
	for _, line := range strings.Split(string(output.Stdout), "\n") {
		if strings.HasPrefix(line, "::error::") {
			messages = append(messages, line)
		}
	}
	if c.wantRejected == "" {
		if output.ExitCode != 0 || len(messages) != 0 {
			t.Errorf("stack 都存在時步驟必須成功，實際的結束碼是 %d，錯誤訊息是 %q", output.ExitCode, messages)
		}
		return
	}
	if output.ExitCode == 0 {
		t.Errorf("%s 不能部署時步驟必須失敗，實際卻成功", c.wantRejected)
	}
	if len(messages) != 1 || !strings.Contains(messages[0], c.wantRejected) {
		t.Errorf("必須剛好有一行錯誤訊息，而且指出 %s，實際是 %q", c.wantRejected, messages)
	}
}

// spectra-scenario: delivery-pipelines / 正式 stack 不存在時不部署
// spectra-scenario: delivery-pipelines / 正式 stack 不存在時不部署 / photo storage stack 的狀態
// TestDeployComponentWorkflowRequiresExistingStacks 確認三條後端發版線共用的 deploy job 在登入 ECR、推送映像與更新任何 stack 之前，
// 先確認清單裡的每個正式 stack 都存在：全部存在時成功；任何一個不存在、讀不到狀態，或只有變更集 (REVIEW_IN_PROGRESS) 時失敗。
// 清單使用 Platform CD 呼叫端真正傳入的三個 stack。步驟失敗時 deploy job 失敗，release job 就不會建立 tag 與 Release。
func TestDeployComponentWorkflowRequiresExistingStacks(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("找不到 bash，無法執行 workflow 步驟的腳本，略過這個行為測試：%v", err)
	}
	_, steps := loadBackendCD(t)
	check := mustStepByName(t, steps["deploy"], "deploy", productionStacksCheckStepName)
	requireStackCheckBeforeChanges(t, steps["deploy"], check)

	// 三個 stack 的名稱，依清單的順序
	storage, gateway, hosting := platformPhotoStorageStackName, platformAPIGatewayStackName, platformWebHostingStackName
	// statuses 回傳指定 photo-storage 狀態、另外兩個 stack 都存在時的狀態
	statuses := func(storageStatus string) map[string]string {
		return map[string]string{storage: storageStatus, gateway: "UPDATE_COMPLETE", hosting: "CREATE_COMPLETE"}
	}
	cases := []stackExistsCase{
		{"all_exist", statuses("UPDATE_COMPLETE"), []string{storage, gateway, hosting}, ""},
		{"photo_storage_was_imported", statuses("IMPORT_COMPLETE"), []string{storage, gateway, hosting}, ""},
		{"photo_storage_missing", map[string]string{gateway: "UPDATE_COMPLETE", hosting: "CREATE_COMPLETE"}, []string{storage}, storage},
		{"photo_storage_only_has_change_set", statuses("REVIEW_IN_PROGRESS"), []string{storage}, storage},
		{"photo_storage_status_is_empty", statuses(""), []string{storage}, storage},
		{"photo_storage_has_no_status", statuses("None"), []string{storage}, storage},
		{"api_gateway_missing", map[string]string{storage: "UPDATE_COMPLETE", hosting: "CREATE_COMPLETE"}, []string{storage, gateway}, gateway},
		{"web_hosting_missing", map[string]string{storage: "UPDATE_COMPLETE", gateway: "UPDATE_COMPLETE"}, []string{storage, gateway, hosting}, hosting},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			requireStackExistsResult(t, bash, check, map[string]string{"STACKS": platformCallerInputs(t)["stacks"]}, c)
		})
	}
}

// spectra-scenario: infrastructure-environments / 測試 stack 不存在時停止
// spectra-scenario: infrastructure-environments / 測試 stack 不存在時停止 / 測試 stack 的狀態
// TestDeployTestRequiresExistingStacks 確認 Deploy Test 在登入 ECR、推送映像與更新任何 stack 之前，先確認四個測試 stack 都存在：
// 全部存在時成功；任何一個不存在，或只有變更集 (REVIEW_IN_PROGRESS) 時失敗，不會建立沒有 CORS 的空 bucket 或新 API。
func TestDeployTestRequiresExistingStacks(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("找不到 bash，無法執行 workflow 步驟的腳本，略過這個行為測試：%v", err)
	}
	_, steps := loadDeployTest(t)
	check := mustStepByName(t, steps["deploy"], "deploy", testStacksCheckStepName)
	requireStackCheckBeforeChanges(t, steps["deploy"], check)

	// names 是四個測試 stack 的名稱，順序和更新的順序相同
	var names []string
	for _, stack := range deployTestStacks {
		names = append(names, stack.Name)
	}
	// existing 回傳四個 stack 都存在時的狀態，每次都是新的 map，案例可以各自修改
	existing := func() map[string]string {
		statuses := map[string]string{}
		for _, name := range names {
			statuses[name] = "UPDATE_COMPLETE"
		}
		return statuses
	}
	cases := []stackExistsCase{{"all_exist", existing(), names, ""}}
	for index, name := range names {
		missing := existing()
		delete(missing, name)
		cases = append(cases, stackExistsCase{name + "_missing", missing, names[:index+1], name})
	}
	onlyChangeSet := existing()
	onlyChangeSet[names[0]] = "REVIEW_IN_PROGRESS"
	cases = append(cases, stackExistsCase{names[0] + "_only_has_change_set", onlyChangeSet, names[:1], names[0]})
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			requireStackExistsResult(t, bash, check, nil, c)
		})
	}
}
