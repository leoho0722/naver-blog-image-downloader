package workflows

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
	"gopkg.in/yaml.v3"
)

// 這個檔案的測試實際執行 release-component.yml 的 Generate release notes 步驟，確認 Release Notes 直接列出 commit 記錄；
// 另外確認四條發版線都不把 secret 交給發版流程。

// requireNoSecretsPassed 確認呼叫發版流程的 job 不傳入 (包含 secrets: inherit)，也不引用任何 secret；label 是失敗訊息裡顯示的 job 名稱。
func requireNoSecretsPassed(t *testing.T, job *yaml.Node, label string) {
	t.Helper()
	if _, has := contract.Lookup(job, "secrets"); has {
		t.Errorf("%s 不能有 secrets：發版不需要金鑰，帳號 ID 也不能交給發版流程", label)
	}
	if names := referencedNames(secretReference, allTexts(job)); len(names) != 0 {
		t.Errorf("%s 不能引用任何 secret，實際引用了 %q", label, names)
	}
}

// loadReleaseNotesStep 從 release-component.yml 取出 Generate release notes 步驟；找不到時讓測試立刻失敗。
func loadReleaseNotesStep(t *testing.T) stepView {
	t.Helper()
	_, steps := loadReleaseComponent(t)
	return mustStepByName(t, steps, releaseComponentJob, backendGenerateNotesStepName)
}

// spectra-scenario: delivery-pipelines / 以 commit 記錄產生 Release Notes
// spectra-scenario: delivery-pipelines / 以 commit 記錄產生 Release Notes / 兩個 commit
// TestReleaseNotesListCommits 確認內容依序是標題、空行與 commit 清單，清單的文字原封不動，
// 而且不把 commit 標題印到 log (標題裡的文字可能被當成 workflow 指令)。
func TestReleaseNotesListCommits(t *testing.T) {
	tools := requireScriptTools(t)
	// cases 是一般的 commit 清單，以及標題含有 shell 與 workflow 指令寫法的清單
	cases := []struct {
		// name 是子測試名稱。
		name string
		// commits 是上一個步驟寫好的 commit 清單。
		commits string
	}{
		{"two_commits", "- fix(web): 修正下載按鈕 (abc1234)\n- feat(web): 新增預覽 (def5678)"},
		{"special_characters", "- fix: 處理 $(whoami)、`id` 與 %s\\n (abc1234)\n::error::不是指令 (def5678)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newRepoFixture(t, tools)
			f.cloneAt(f.commit("fix(web): 修正下載按鈕", map[string]string{"apps/web/README.md": "web\n"}))
			if err := os.WriteFile(filepath.Join(f.runnerTemp, "commits.txt"), []byte(c.commits), 0o600); err != nil {
				t.Fatalf("寫入 commits.txt 失敗：%v", err)
			}
			result := f.run(loadReleaseNotesStep(t), nil)
			requireExitCode(t, result, 0)
			requireNoWorkflowCommands(t, result)

			notes, err := os.ReadFile(filepath.Join(f.runnerTemp, "release_notes.md"))
			if err != nil {
				t.Fatalf("讀取 release_notes.md 失敗：%v", err)
			}
			if want := "## 變更記錄\n\n" + c.commits; string(notes) != want {
				t.Errorf("Release Notes 必須是 %q，實際是 %q", want, notes)
			}
		})
	}
}

// spectra-scenario: delivery-pipelines / 無法取得 commit 清單時不發版
// TestReleaseNotesFailWithoutCommits 確認沒有 commit 清單時步驟失敗；
// 後面建立 tag 與 Release 的步驟都沒有 always() 之類的條件 (見 TestReleaseComponentWorkflowStepConditions)，所以會跟著不執行。
func TestReleaseNotesFailWithoutCommits(t *testing.T) {
	f := newRepoFixture(t, requireScriptTools(t))
	f.cloneAt(f.commit("fix(web): 修正下載按鈕", map[string]string{"apps/web/README.md": "web\n"}))
	requireExitCode(t, f.run(loadReleaseNotesStep(t), nil), 1)
}

// spectra-scenario: delivery-pipelines / 發版流程不接收 secret
// TestReleaseFlowReceivesNoSecrets 確認發版流程沒有宣告或引用 secret，兩個呼叫端 (三條後端線共用的 deploy-component.yml，以及 Web CD) 也都不傳入。
func TestReleaseFlowReceivesNoSecrets(t *testing.T) {
	workflow, _ := loadReleaseComponent(t)
	if secrets := workflowCallDeclarations(workflow, "secrets"); len(secrets) != 0 {
		t.Errorf("%s 不能宣告任何 secret，實際宣告了 %d 個", releaseComponentFile, len(secrets))
	}
	requireNoSecretsPassed(t, mustJob(t, workflow, releaseComponentJob), releaseComponentFile+" 的 release job")
	requireNoSecretsPassed(t, mustJob(t, loadWorkflowFile(t, backendDeployWorkflowFile), releaseComponentJob), backendDeployWorkflowFile+" 的 release job")
	requireNoSecretsPassed(t, mustJob(t, loadWorkflowFile(t, webCDFile), webCDReleaseJob), webCDFile+" 的 release job")
}
