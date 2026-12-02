package contract

import (
	"path/filepath"
	"slices"
	"testing"

	"gopkg.in/yaml.v3"
)

// workflowErrorCase 是 TestLoadWorkflow 失敗情況的一組輸入與預期。
type workflowErrorCase struct {
	// name 是子測試名稱。
	name string
	// path 是要載入的檔案路徑。
	path string
	// wantInError 是錯誤訊息裡必須出現的文字 (檔案路徑或重複的鍵名)。
	wantInError string
}

// noJobsCase 是「沒有可用的 jobs」的一組輸入。
type noJobsCase struct {
	// fileName 是暫存檔的檔名。
	fileName string
	// content 是檔案內容。
	content string
}

// TestLoadWorkflow 確認 workflow 檔案能被載入，並提供依檔案順序的 job 清單、單一 job 節點與頂層 on 觸發設定；
// 也確認重複的鍵、讀不到的檔案、沒有 on、沒有 jobs 等情況不會被默默接受。
func TestLoadWorkflow(t *testing.T) {
	path := fixturePath("workflow-sample.yml")
	workflow, err := LoadWorkflow(path)
	if err != nil {
		t.Fatalf("載入 %s 失敗：%v", path, err)
	}
	if workflow.Path != path {
		t.Errorf("Path 應為 %q，實際為 %q", path, workflow.Path)
	}
	if workflow.Document == nil || workflow.Document.Kind != yaml.MappingNode {
		t.Fatalf("Document 應該是最上層的 mapping 節點，實際是 %s", describeNode(workflow.Document))
	}

	t.Run("JobNames 依檔案裡的順序", func(t *testing.T) {
		got, err := workflow.JobNames()
		if err != nil {
			t.Fatalf("JobNames 不該失敗：%v", err)
		}
		// 樣本刻意把 test 寫在 build 前面；若實作改成依字母排序，結果會變成 build、test。
		if want := []string{"test", "build"}; !slices.Equal(got, want) {
			t.Errorf("job 名稱應為 %q，實際為 %q", want, got)
		}
	})

	t.Run("Job 取出單一 job", func(t *testing.T) {
		build, ok := workflow.Job("build")
		if !ok {
			t.Fatalf("應該找得到 build 這個 job")
		}
		requireScalar(t, mustAt(t, build, "needs"), "test")
		requireScalar(t, mustAt(t, build, "runs-on"), "ubuntu-latest")

		if got, ok := workflow.Job("missing"); ok {
			t.Errorf("不該找得到 missing 這個 job，實際找到 %s", describeNode(got))
		}
	})

	t.Run("Triggers 取出頂層 on", func(t *testing.T) {
		triggers, ok := workflow.Triggers()
		if !ok {
			t.Fatalf("應該找得到頂層 on 的觸發設定")
		}
		branches := requireSequence(t, mustAt(t, triggers, "push", "branches"), 1)
		requireScalar(t, branches[0], "main")
		// workflow_dispatch 沒有內容 (YAML 的 null)，但鍵必須存在。
		mustAt(t, triggers, "workflow_dispatch")
	})

	t.Run("沒有 on 時 Triggers 回傳 false", func(t *testing.T) {
		noTriggers, err := LoadWorkflow(writeTempFile(t, "no-on.yml", "name: X\njobs:\n  a:\n    runs-on: ubuntu-latest\n"))
		if err != nil {
			t.Fatalf("載入失敗：%v", err)
		}
		if got, ok := noTriggers.Triggers(); ok {
			t.Errorf("沒有 on 時應回傳 false，實際回傳 %s", describeNode(got))
		}
		names, err := noTriggers.JobNames()
		if err != nil || !slices.Equal(names, []string{"a"}) {
			t.Errorf("JobNames 應為 [a]，實際為 %q (錯誤：%v)", names, err)
		}
	})

	t.Run("on 可以是單純的字串", func(t *testing.T) {
		stringTrigger, err := LoadWorkflow(writeTempFile(t, "string-on.yml", "on: push\njobs:\n  a:\n    runs-on: ubuntu-latest\n"))
		if err != nil {
			t.Fatalf("載入失敗：%v", err)
		}
		triggers, ok := stringTrigger.Triggers()
		if !ok {
			t.Fatalf("應該找得到頂層 on 的觸發設定")
		}
		requireScalar(t, triggers, "push")
	})

	t.Run("沒有 jobs 或 jobs 不是 mapping 時 JobNames 回傳錯誤", func(t *testing.T) {
		cases := []noJobsCase{
			{"no-jobs.yml", "name: X\non: push\n"},
			{"jobs-as-list.yml", "name: X\non: push\njobs: []\n"},
			{"jobs-as-string.yml", "name: X\non: push\njobs: none\n"},
		}
		for _, tc := range cases {
			loaded, err := LoadWorkflow(writeTempFile(t, tc.fileName, tc.content))
			if err != nil {
				t.Fatalf("載入 %s 失敗：%v", tc.fileName, err)
			}
			names, err := loaded.JobNames()
			requireErrorContains(t, err, "jobs")
			if names != nil {
				t.Errorf("%s 出錯時不該回傳 job 清單，實際回傳 %q", tc.fileName, names)
			}
		}
	})

	errorCases := []workflowErrorCase{
		{"最上層重複的鍵", fixturePath("workflow-duplicate-key.yml"), "permissions"},
		{"檔案不存在", filepath.Join(t.TempDir(), "missing.yml"), "missing.yml"},
		{"最上層是清單而不是 mapping", writeTempFile(t, "list.yml", "- a\n- b\n"), "list.yml"},
		{"空檔案", writeTempFile(t, "empty.yml", ""), "empty.yml"},
	}
	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			loaded, err := LoadWorkflow(tc.path)
			requireErrorContains(t, err, tc.wantInError)
			if loaded != nil {
				t.Errorf("載入失敗時不該回傳 workflow 物件，實際回傳 %+v", loaded)
			}
		})
	}
}

// TestLoadWorkflowRejectsAnchorsAliasesAndMergeKeys 確認 workflow 檔案裡 YAML 的 anchor、alias 與合併鍵 (<<)
// 會被拒絕：yaml.v3 的 Node API 遇到 alias 時，Lookup 只會靜默找不到內容，
// 一致性檢查會因此漏掉被引用的部分 (例如被引用的權限或 runner)，所以載入時就要大聲失敗。
// 同時確認含有多份 YAML 文件的檔案也被拒絕。
func TestLoadWorkflowRejectsAnchorsAliasesAndMergeKeys(t *testing.T) {
	cases := []workflowErrorCase{
		{"anchor 與 alias", fixturePath("workflow-anchor-alias.yml"), "runner"},
		{"合併鍵", fixturePath("workflow-merge-key.yml"), "<<"},
		{"多份 YAML 文件", writeTempFile(t, "multi.yml", "on: push\n---\nname: X\n"), "multi.yml"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			loaded, err := LoadWorkflow(tc.path)
			requireErrorContains(t, err, tc.wantInError)
			if loaded != nil {
				t.Errorf("載入失敗時不該回傳 workflow 物件，實際回傳 %+v", loaded)
			}
		})
	}
}
