package workflows

import (
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

const (
	// backendGoCIFile 是 Backend Go CI workflow 的檔名。
	backendGoCIFile = "backend-go-ci.yml"
	// backendGoCIBranch 是 push 與 pull_request 觸發的分支，只有 main。
	backendGoCIBranch = "main"
	// backendGoCIContractDirectory 是 Go 模組所在的資料夾，AI 解析器的 go test 要在這裡執行。
	backendGoCIContractDirectory = "infra/contract"
	// backendGoCIContractGoMod 是 infra/contract 的 go.mod，setup-go 的 Go 版本以它為準。
	backendGoCIContractGoMod = "infra/contract/go.mod"
	// backendGoCIAIParserPackage 是這個 workflow 在 infra/contract 執行的子套件，其他子套件由 Infra CI 或 Backend CI 負責
	// (Infra CI 以 ./... 執行整個模組，所以 ./aiparser 在 infra/** 變更時也會由它重跑)。
	backendGoCIAIParserPackage = "./aiparser"
	// backendGoCITestJob 是 Backend Go CI 檢查 gofmt、執行 go vet 與測試的 job 名稱，只檢查、不寫入。
	backendGoCITestJob = "test"
	// backendGoCIFormatAutofixJob 是 Backend Go CI 在 PR 上以 gofmt -w 自動修正並推回 PR 分支的 job 名稱，也是整份 workflow 唯一可寫入的 job。
	backendGoCIFormatAutofixJob = "format-autofix"
	// backendGoCIAIParserContractJob 是 Backend Go CI 執行 AI 解析器模板一致性測試的 job 名稱。
	backendGoCIAIParserContractJob = "aiparser-contract"
	// backendGoCIImageJob 是 Backend Go CI 只建置 Go 映像、不推送的 job 名稱。
	backendGoCIImageJob = "image"
)

// backendGoCIExpectedPaths 是 Backend Go CI 的 push 與 pull_request 觸發路徑，必須恰好等於這份清單 (不含 infra/**)：
// Go 程式 (含版號檔 apps/backend-go/VERSION) 與它的測試資料、AI 解析器的模板與兩個環境的參數檔 (測試與正式)、
// Go 一致性測試會讀取的兩份共用模板，以及 infra/contract 與 workflow 本身。
// 正式參數檔 infra/params/prod-ai-parser.json 也要觸發：Backend Go CD 接在這個 workflow 之後，它的變更要先經過 Go 的一致性檢查，
// 也要讓 Backend Go CD 跑起來，才能在版號沒有 bump 時輸出「Go 程式、模板或正式參數檔有變更」的略過說明。
// 兩份共用模板被納入的原因：photo-resources.yaml 含圖片主機清單，api-gateway.yaml 含 AI 路由 (POST /api/photos/agent) 與
// 呼叫 Go 函式的權限路徑，apps/backend-go/infra_contract_test.go 會逐字比對它們與 Go 常數，模板變動時要重跑，避免兩邊悄悄對不上。
var backendGoCIExpectedPaths = []string{
	"apps/backend-go/**",
	"apps/backend/tests/fixtures/**",
	"infra/ai-parser.yaml",
	"infra/api-gateway.yaml",
	"infra/photo-resources.yaml",
	"infra/params/test-ai-parser.json",
	"infra/params/prod-ai-parser.json",
	"infra/contract/**",
	".github/workflows/backend-go-ci.yml",
}

// backendGoCIExcludedSamples 是實際的檔案路徑，變更時不能觸發 Backend Go CI：Python 後端，以及其他 infra/ 的模板與參數檔。
var backendGoCIExcludedSamples = []string{
	"apps/backend/src/app.py",
	"infra/account-bootstrap.yaml",
	"infra/params/test-photo-resources.json",
	"infra/params/prod-api-gateway.json",
}

// backendGoCIReadOnly 是只有讀取權限的設定，workflow 層級與 aiparser job 的 permissions 都只能是這一組。
var backendGoCIReadOnly = map[string]string{"contents": "read"}

// backendGoCIEventList 回傳 on.<event>.<key> 底下的文字清單，例如 on.push.paths；找不到時讓測試立刻失敗。
func backendGoCIEventList(t *testing.T, workflow *contract.Workflow, event, key string) []string {
	t.Helper()
	triggers, ok := workflow.Triggers()
	if !ok {
		t.Fatalf("%s 沒有 on 觸發設定", workflow.Path)
	}
	node, ok := contract.Lookup(triggers, event, key)
	if !ok {
		t.Fatalf("%s 的 %s 觸發沒有設定 %s", workflow.Path, event, key)
	}
	return stringList(t, node, "on."+event+"."+key)
}

// backendGoCIJobSteps 回傳 workflow 每個 job 的名稱 (依檔案順序) 與解析後的步驟，步驟以 job 名稱為鍵。
func backendGoCIJobSteps(t *testing.T, workflow *contract.Workflow) ([]string, map[string][]stepView) {
	t.Helper()
	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("%s 取得 job 清單失敗：%v", workflow.Path, err)
	}
	steps := make(map[string][]stepView, len(names))
	for _, name := range names {
		steps[name] = jobSteps(t, mustJob(t, workflow, name), name)
	}
	return names, steps
}

// TestBackendGoCITriggerPaths 確認 Backend Go CI 的 push 與 pull_request 都只在 main 上觸發，
// 觸發路徑恰好是 backendGoCIExpectedPaths，不包含 infra/** 或 Python 後端；路徑裡沒有萬用字元的檔案都真的存在。
func TestBackendGoCITriggerPaths(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	want := slices.Sorted(slices.Values(backendGoCIExpectedPaths))

	for _, event := range []string{"push", "pull_request"} {
		paths := backendGoCIEventList(t, workflow, event, "paths")
		if got := slices.Sorted(slices.Values(paths)); !slices.Equal(got, want) {
			t.Errorf("%s 的觸發路徑必須恰好是 %q，實際是 %q (不能含 infra/**，其他 infra 模板的變更由 Infra CI 負責)", event, want, got)
		}
		branches := backendGoCIEventList(t, workflow, event, "branches")
		if !slices.Equal(branches, []string{backendGoCIBranch}) {
			t.Errorf("%s 觸發的分支必須只有 %s，實際是 %q", event, backendGoCIBranch, branches)
		}
		for _, sample := range backendGoCIExcludedSamples {
			if anyGlobMatches(paths, sample) {
				t.Errorf("%s 的觸發路徑不能涵蓋 %s：這個檔案的變更不需要執行 Go 檢查", event, sample)
			}
		}
	}

	// 觸發路徑裡沒有萬用字元的檔案都要真的存在，避免檔名打錯時觸發條件悄悄失效
	for _, path := range backendGoCIEventList(t, workflow, "push", "paths") {
		if strings.ContainsAny(path, "*?[") {
			continue
		}
		fullPath, err := contract.RepoPath(path)
		if err != nil {
			t.Fatalf("找不到 repo 根目錄：%v", err)
		}
		if _, err := os.Stat(fullPath); err != nil {
			t.Errorf("觸發路徑 %s 指向的檔案不存在：%v", path, err)
		}
	}
}

// TestBackendGoCIWorkflowPermissions 確認 Backend Go CI 的 workflow 層級權限只有 contents: read。
func TestBackendGoCIWorkflowPermissions(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	grants, present := permissionsOf(t, workflow.Document, "Backend Go CI 的 workflow 層級")
	if !present || !maps.Equal(grants, backendGoCIReadOnly) {
		t.Errorf("Backend Go CI 的 workflow 層級 permissions 必須只有 contents: read，實際是 %v (有宣告：%v)", grants, present)
	}
}

// TestBackendGoCIAIParserContractJob 確認剛好有一個 job 在 infra/contract 執行 go test -race ./aiparser，
// 這個 job 的權限只有 contents: read、checkout 不保存憑證、Go 版本取自 infra/contract/go.mod，而且安裝 Go 在測試之前。
func TestBackendGoCIAIParserContractJob(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	names, steps := backendGoCIJobSteps(t, workflow)

	var matching []string
	for _, name := range names {
		_, found := findStep(steps[name], func(step stepView) bool {
			return slices.ContainsFunc(findCommands(step.Run, "go", "test"), func(command []string) bool {
				return slices.Contains(command, backendGoCIAIParserPackage)
			})
		})
		if found {
			matching = append(matching, name)
		}
	}
	if len(matching) != 1 {
		t.Fatalf("Backend Go CI 必須剛好有一個 job 執行 go test %s，實際有 %d 個 (%q)", backendGoCIAIParserPackage, len(matching), matching)
	}
	jobName := matching[0]
	job := mustJob(t, workflow, jobName)
	own := steps[jobName]

	grants, present := permissionsOf(t, job, "job "+jobName)
	if !present || !maps.Equal(grants, backendGoCIReadOnly) {
		t.Errorf("job %s 的 permissions 必須只有 contents: read，實際是 %v (有宣告：%v)", jobName, grants, present)
	}

	checkouts := 0
	for _, step := range own {
		if !strings.HasPrefix(step.Uses, "actions/checkout@") {
			continue
		}
		checkouts++
		if step.With["persist-credentials"] != "false" {
			t.Errorf("job %s 的 checkout 必須設 persist-credentials: false，實際是 %q", jobName, step.With["persist-credentials"])
		}
	}
	if checkouts == 0 {
		t.Errorf("job %s 沒有 checkout，就讀不到要測試的程式", jobName)
	}

	setupGo, ok := findStep(own, func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "actions/setup-go@")
	})
	if !ok {
		t.Fatalf("job %s 必須以 actions/setup-go 安裝 Go", jobName)
	}
	if setupGo.With["go-version-file"] != backendGoCIContractGoMod {
		t.Errorf("Go 版本必須取自 %s，實際是 %q", backendGoCIContractGoMod, setupGo.With["go-version-file"])
	}

	testStep, ok := findStep(own, func(step stepView) bool {
		return len(findCommands(step.Run, "go", "test")) > 0
	})
	if !ok {
		t.Fatalf("job %s 必須執行 go test", jobName)
	}
	if setupGo.Index >= testStep.Index {
		t.Errorf("必須先安裝 Go (第 %d 個步驟) 再執行 go test (第 %d 個步驟)", setupGo.Index+1, testStep.Index+1)
	}
	if testStep.WorkingDirectory != backendGoCIContractDirectory {
		t.Errorf("go test 必須在 %s 目錄執行，實際是 %q", backendGoCIContractDirectory, testStep.WorkingDirectory)
	}

	testCommands := findCommands(testStep.Run, "go", "test")
	if len(testCommands) != 1 {
		t.Fatalf("job %s 必須剛好有一個 go test 指令，實際有 %d 個", jobName, len(testCommands))
	}
	command := testCommands[0]
	if !slices.Contains(command, "-race") {
		t.Errorf("go test 必須加上 -race，實際的指令是 %q", command)
	}
	var packages []string
	for _, token := range command {
		if strings.HasPrefix(token, "./") {
			packages = append(packages, token)
		}
	}
	if !slices.Equal(packages, []string{backendGoCIAIParserPackage}) {
		t.Errorf("go test 必須剛好測試 %s，實際是 %q", backendGoCIAIParserPackage, packages)
	}
}

// TestBackendGoCINoTemplateLint 確認 Backend Go CI 沒有對全部模板執行 cfn-lint，全部模板的檢查已移到 Infra CI。
func TestBackendGoCINoTemplateLint(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	names, steps := backendGoCIJobSteps(t, workflow)
	for _, name := range names {
		for _, step := range steps[name] {
			if len(findCommands(step.Run, "cfn-lint")) > 0 {
				t.Errorf("job %s 的步驟 %q 執行了 cfn-lint，全部模板的檢查已移到 Infra CI", name, step.Name)
			}
		}
	}
}

// TestBackendGoCIOnlyFormatAutofixJobCanWrite 確認整份 Backend Go CI 只有 format-autofix 這一個 job 能寫入：
// workflow 層級與其他 job 的 permissions 都沒有 write；format-autofix 的 permissions 剛好是 contents: write，
// 而且它的 if 限定 pull_request (沒有 ||，也沒有 always()、failure()、cancelled()，所以 push 到 main 與手動執行時不會推送修正 commit)。
func TestBackendGoCIOnlyFormatAutofixJobCanWrite(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	requireOnlyJobCanWrite(t, workflow, backendGoCIFormatAutofixJob)
}

// TestBackendGoCICheckoutsDropCredentials 確認 test、aiparser-contract、image 三個 job 都至少有一個 checkout，而且每個 checkout 都設 persist-credentials: false；
// 這三個 job 會下載 Go 模組、執行測試或 docker build，不能讓它們讀到 token。
// format-autofix 要用保留的憑證把修正 commit 推回 PR 分支，所以不在這裡檢查。
func TestBackendGoCICheckoutsDropCredentials(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	for _, jobName := range []string{backendGoCITestJob, backendGoCIAIParserContractJob, backendGoCIImageJob} {
		requireCheckoutsDropCredentials(t, workflow, jobName)
	}
}

// TestBackendGoCIImageBuildOnly 確認 image job 只建置 Go 映像、不推送：
// permissions 剛好是 contents: read、沒有 environment、沒有 secret 與 variable、checkout 不保存憑證；
// 剛好一個 docker build，帶 --provenance=false、--sbom=false、--platform linux/amd64，以 apps/backend-go/Dockerfile 建置 apps/backend-go 目錄，
// 不帶 --push 與 --output；job 裡沒有 docker push、docker login 等其他 docker 指令。
func TestBackendGoCIImageBuildOnly(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	requireImageBuildOnly(t, workflow, backendGoCIImageJob, backendGoDockerfile, backendGoBuildContext)
}
