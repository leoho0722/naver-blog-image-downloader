package workflows

import (
	"slices"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

const (
	// webCDFile 是 Web CD workflow 的檔名。
	webCDFile = "web-cd.yml"
	// webCIFile 是 Web CI workflow 的檔名，Web CD 以它的 name 當觸發來源。
	webCIFile = "web-ci.yml"
)

// webCDJobs 是 Web CD 依序擁有的兩個 job，不多也不少：version 先判斷要不要發版，release 才建立 tag 與 Release。
var webCDJobs = []string{"version", "release"}

// loadWebCD 載入 Web CD workflow，並解析兩個 job 的步驟 (回傳的 map 以 job 名稱為鍵)。
func loadWebCD(t *testing.T) (*contract.Workflow, map[string][]stepView) {
	t.Helper()
	workflow := loadWorkflowFile(t, webCDFile)
	steps := make(map[string][]stepView, len(webCDJobs))
	for _, name := range webCDJobs {
		steps[name] = jobSteps(t, mustJob(t, workflow, name), name)
	}
	return workflow, steps
}

// TestWebCDTriggerAndJobs 確認 Web CD 只由 Web CI 完成後觸發 (workflow_run，分支是 main)，
// 而且只有 version 與 release 兩個 job (任何新增的 job 都要補上來源條件與測試)。
func TestWebCDTriggerAndJobs(t *testing.T) {
	workflow := loadWorkflowFile(t, webCDFile)
	ci := loadWorkflowFile(t, webCIFile)
	ciName, ok := textAt(ci.Document, "name")
	if !ok {
		t.Fatalf("%s 沒有 name，Web CD 無法對照觸發來源", webCIFile)
	}

	triggers, ok := workflow.Triggers()
	if !ok {
		t.Fatalf("%s 沒有 on 觸發設定", webCDFile)
	}
	if keys := mappingKeys(triggers); !slices.Equal(keys, []string{"workflow_run"}) {
		t.Errorf("Web CD 只能由 workflow_run 觸發，實際的觸發事件是 %q", keys)
	}
	workflowsNode, _ := contract.Lookup(triggers, "workflow_run", "workflows")
	if got := stringList(t, workflowsNode, "on.workflow_run.workflows"); !slices.Equal(got, []string{ciName}) {
		t.Errorf("Web CD 必須只由 %q 觸發，實際是 %q", ciName, got)
	}
	typesNode, _ := contract.Lookup(triggers, "workflow_run", "types")
	if got := stringList(t, typesNode, "on.workflow_run.types"); !slices.Equal(got, []string{"completed"}) {
		t.Errorf("on.workflow_run.types 必須是 [completed]，實際是 %q", got)
	}
	branchesNode, _ := contract.Lookup(triggers, "workflow_run", "branches")
	if got := stringList(t, branchesNode, "on.workflow_run.branches"); !slices.Equal(got, []string{"main"}) {
		t.Errorf("on.workflow_run.branches 必須是 [main]，實際是 %q", got)
	}

	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("取得 job 清單失敗：%v", err)
	}
	if !slices.Equal(names, webCDJobs) {
		t.Errorf("Web CD 的 job 必須依序是 %q，實際是 %q", webCDJobs, names)
	}
}

// spectra-scenario: infrastructure-environments / Ignore a fork pull request that passes CI
// TestWebCDOnlyRunsForMainPushes 確認 Web CD 的 version 與 release 兩個 job 都帶四個來源條件
// (CI 成功、push 觸發、來自本 repo、分支是 main)，並且 checkout 觸發的 commit 後先確認它位於 origin/main。
// forbidCredentials 傳 false，表示不要求 persist-credentials: false：Web CD 的 checkout 原本就保留預設的憑證，
// 這次不改，release 要靠保存的憑證把 tag 推回 GitHub。
func TestWebCDOnlyRunsForMainPushes(t *testing.T) {
	workflow, steps := loadWebCD(t)
	for _, jobName := range webCDJobs {
		t.Run(jobName, func(t *testing.T) {
			requireMainPushConditions(t, workflow, jobName)
			requireMainCommitVerified(t, jobName, steps[jobName], false)
		})
	}
}
