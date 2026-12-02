package workflows

import (
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// backendCITemplatesJob 是 Backend CI 檢查兩份共用模板的 job 名稱。
const backendCITemplatesJob = "templates"

// backendCIRequiredPaths 是 Backend CI 的 push 與 pull_request 觸發路徑必須涵蓋的檔案：
// 後端程式、兩份共用模板、它們的四個參數檔、共用模板的一致性檢查 (shared 子套件) 與它依賴的根套件、workflow 本身。
var backendCIRequiredPaths = []string{
	"apps/backend/Dockerfile",
	"apps/backend/src/app.py",
	"infra/photo-resources.yaml",
	"infra/api-gateway.yaml",
	"infra/params/prod-photo-resources.json",
	"infra/params/prod-api-gateway.json",
	"infra/params/test-photo-resources.json",
	"infra/params/test-api-gateway.json",
	"infra/contract/shared/photo_resources_test.go",
	"infra/contract/shared/paths.go",
	"infra/contract/template.go",
	"infra/contract/go.mod",
	"infra/contract/go.sum",
	".github/workflows/backend-ci.yml",
}

// backendCIExcludedPaths 是 Backend CI 的觸發路徑不能涵蓋的檔案：
// AI 解析器的模板、參數檔與它的一致性檢查只牽動 Go 的部署，不能觸發 Python 的正式部署。
var backendCIExcludedPaths = []string{
	"infra/ai-parser.yaml",
	"infra/params/test-ai-parser.json",
	"infra/params/prod-ai-parser.json",
	"infra/contract/aiparser/ai_parser_test.go",
}

// cfnLintPin 比對 pip 的版本鎖定寫法 cfn-lint==X.Y.Z。
var cfnLintPin = regexp.MustCompile(`^cfn-lint==[0-9]+\.[0-9]+\.[0-9]+$`)

// triggerPaths 回傳 workflow 在某個事件 (例如 push、pull_request) 上設定的 paths 篩選清單，沒有設定時讓測試立刻失敗。
func triggerPaths(t *testing.T, workflow *contract.Workflow, event string) []string {
	t.Helper()
	triggers, ok := workflow.Triggers()
	if !ok {
		t.Fatalf("%s 沒有 on 觸發設定", workflow.Path)
	}
	node, ok := contract.Lookup(triggers, event, "paths")
	if !ok {
		t.Fatalf("%s 的 %s 觸發沒有設定 paths", workflow.Path, event)
	}
	return stringList(t, node, "on."+event+".paths")
}

// spectra-scenario: infrastructure-environments / Leave the Python production stacks untouched by AI parser template changes
// TestBackendCITriggerPaths 確認 Backend CI 的 push 與 pull_request 都在後端程式、兩份共用模板、它們的參數檔、
// 共用模板的一致性檢查 (含它依賴的根套件) 變更時觸發，而且 AI 解析器模板、參數檔與一致性檢查變更時不會觸發。
func TestBackendCITriggerPaths(t *testing.T) {
	workflow := loadWorkflowFile(t, backendCIFile)
	push := triggerPaths(t, workflow, "push")
	pullRequest := triggerPaths(t, workflow, "pull_request")

	if !slices.Equal(slices.Sorted(slices.Values(push)), slices.Sorted(slices.Values(pullRequest))) {
		t.Errorf("push 與 pull_request 的觸發路徑必須相同 (PR 通過的檢查才能代表 main 上的檢查)：push %q，pull_request %q", push, pullRequest)
	}
	for _, event := range []struct {
		name  string
		paths []string
	}{{"push", push}, {"pull_request", pullRequest}} {
		for _, path := range backendCIRequiredPaths {
			if !anyGlobMatches(event.paths, path) {
				t.Errorf("%s 的觸發路徑沒有涵蓋 %s：這個檔案變更時 Backend CI 必須執行，實際的路徑是 %q", event.name, path, event.paths)
			}
		}
		for _, path := range backendCIExcludedPaths {
			if anyGlobMatches(event.paths, path) {
				t.Errorf("%s 的觸發路徑涵蓋了 %s：AI 解析器的變更不能觸發 Backend CI，實際的路徑是 %q", event.name, path, event.paths)
			}
		}
	}

	// 觸發路徑裡寫的每個檔案 (沒有萬用字元的) 都要真的存在，避免檔名打錯時觸發條件悄悄失效
	for _, path := range slices.Concat(push, pullRequest) {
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

// TestBackendCITemplateChecksJob 確認 Backend CI 的模板檢查 job：
// 只有 contents: read 權限、checkout 不保存憑證、沒有 environment 與 secret；
// 以鎖定版本的 cfn-lint 檢查兩份共用模板 (而且只檢查它們)，
// 並在 infra/contract 目錄執行 go test 的 ./shared 子套件，Go 版本取自 infra/contract/go.mod。
func TestBackendCITemplateChecksJob(t *testing.T) {
	workflow := loadWorkflowFile(t, backendCIFile)
	job := mustJob(t, workflow, backendCITemplatesJob)

	grants, present := permissionsOf(t, job, backendCITemplatesJob)
	if !present || !maps.Equal(grants, map[string]string{"contents": "read"}) {
		t.Errorf("模板檢查 job 的 permissions 必須只有 contents: read，實際是 %v (有宣告：%v)", grants, present)
	}
	if _, has := contract.Lookup(job, "environment"); has {
		t.Errorf("模板檢查 job 不能宣告 environment：它不部署任何東西")
	}
	for _, text := range allTexts(job) {
		if strings.Contains(text, "secrets.") || strings.Contains(text, "vars.") {
			t.Errorf("模板檢查 job 不能讀取 secret 或 variable (%q)", text)
		}
	}

	steps := jobSteps(t, job, backendCITemplatesJob)
	checkout, ok := findStep(steps, func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "actions/checkout@")
	})
	if !ok {
		t.Fatalf("模板檢查 job 必須 checkout 程式碼")
	}
	if checkout.With["persist-credentials"] != "false" {
		t.Errorf("模板檢查 job 的 checkout 必須設 persist-credentials: false，實際是 %q", checkout.With["persist-credentials"])
	}

	installStep, ok := findStep(steps, func(step stepView) bool {
		return len(findCommands(step.Run, "pip", "install")) > 0
	})
	if !ok {
		t.Fatalf("模板檢查 job 必須以 pip install 安裝 cfn-lint")
	}
	pinned := slices.ContainsFunc(findCommands(installStep.Run, "pip", "install")[0], func(token string) bool {
		return cfnLintPin.MatchString(token)
	})
	if !pinned {
		t.Errorf("cfn-lint 必須鎖定版本 (cfn-lint==X.Y.Z)，實際的安裝指令是 %q", findCommands(installStep.Run, "pip", "install"))
	}

	lintStep, ok := findStep(steps, func(step stepView) bool {
		return len(findCommands(step.Run, "cfn-lint")) > 0
	})
	if !ok {
		t.Fatalf("模板檢查 job 必須執行 cfn-lint")
	}
	lintCommands := findCommands(lintStep.Run, "cfn-lint")
	if len(lintCommands) != 1 {
		t.Fatalf("模板檢查 job 必須剛好有一個 cfn-lint 指令，實際有 %d 個", len(lintCommands))
	}
	linted := slices.Sorted(slices.Values(lintCommands[0][1:]))
	if want := slices.Sorted(slices.Values(backendSharedTemplates)); !slices.Equal(linted, want) {
		t.Errorf("cfn-lint 必須剛好檢查兩份共用模板 %q，實際檢查的是 %q", want, linted)
	}
	if installStep.Index >= lintStep.Index {
		t.Errorf("必須先安裝 cfn-lint (第 %d 個步驟) 再執行它 (第 %d 個步驟)", installStep.Index+1, lintStep.Index+1)
	}

	setupGo, ok := findStep(steps, func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "actions/setup-go@")
	})
	if !ok {
		t.Fatalf("模板檢查 job 必須以 actions/setup-go 安裝 Go")
	}
	if setupGo.With["go-version-file"] != "infra/contract/go.mod" {
		t.Errorf("Go 版本必須取自 infra/contract/go.mod，實際是 %q", setupGo.With["go-version-file"])
	}
	testStep, ok := findStep(steps, func(step stepView) bool {
		return len(findCommands(step.Run, "go", "test")) > 0
	})
	if !ok {
		t.Fatalf("模板檢查 job 必須執行 go test")
	}
	if testStep.WorkingDirectory != "infra/contract" {
		t.Errorf("go test 必須在 infra/contract 目錄執行，實際是 %q", testStep.WorkingDirectory)
	}
	testCommands := findCommands(testStep.Run, "go", "test")
	if len(testCommands) != 1 {
		t.Fatalf("模板檢查 job 必須剛好有一個 go test 指令，實際有 %d 個", len(testCommands))
	}
	if !slices.Contains(testCommands[0], "./shared") {
		t.Errorf("go test 必須測試 ./shared 子套件，實際的指令是 %q", testCommands[0])
	}
	for _, token := range testCommands[0] {
		if token == "./..." || strings.HasPrefix(token, "./aiparser") || strings.HasPrefix(token, "./account") || strings.HasPrefix(token, "./workflows") {
			t.Errorf("Backend CI 的 go test 只能測試 ./shared，不能含 %s (其他子套件由各自的 CI 檢查)", token)
		}
	}
	if setupGo.Index >= testStep.Index {
		t.Errorf("必須先安裝 Go (第 %d 個步驟) 再執行 go test (第 %d 個步驟)", setupGo.Index+1, testStep.Index+1)
	}
}
