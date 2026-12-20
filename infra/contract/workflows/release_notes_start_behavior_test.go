package workflows

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 這個檔案的測試實際執行 release-component.yml 的 Get commits since last release tag 步驟，
// 確認收集 Release Notes 的起點只從 HEAD 追溯得到的同前綴 tag 之中選 (--merged HEAD)，並排除這次的 tag，
// 避免較新版已發布之後才補發舊版時，選到在 HEAD 之後的 tag 而讓 Release Notes 變成空的。

// loadReleaseCommitsStep 從 release-component.yml 取出 Get commits since last release tag 步驟；找不到時讓測試立刻失敗。
func loadReleaseCommitsStep(t *testing.T) stepView {
	t.Helper()
	_, steps := loadReleaseComponent(t)
	return mustStepByName(t, steps, releaseComponentJob, releaseComponentCommitsStepName)
}

// spectra-scenario: delivery-pipelines / Start the release notes from an older tag when a newer version is already released
// TestReleaseNotesStartFromMergedTagWhenNewerVersionExists 實際執行 Get commits since last release tag：
// backend-go-v1.0.6 指向 A 的祖先，A 宣告 1.0.7 並動到 Release Notes 涵蓋的路徑，之後的 commit 發布了 backend-go-v1.0.8 (A 追溯不到它)；
// 步驟必須跳過 backend-go-v1.0.8、從 backend-go-v1.0.6 起算到 A，把動到 Release Notes 路徑的 commit 寫進 RUNNER_TEMP/commits.txt，
// 不包含 1.0.6 本身、不在路徑內的 commit，也不包含 1.0.8 的 commit。
// 另外確認 backfill 時 (這次的 tag backend-go-v1.0.7 已建在 A 上)，步驟會排除它自己，仍從 backend-go-v1.0.6 起算。
func TestReleaseNotesStartFromMergedTagWhenNewerVersionExists(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadReleaseCommitsStep(t)

	// cases 是沒有這次的 tag (正常補發) 與這次的 tag 已建在 A 上 (補建 Release) 兩種情況
	cases := []struct {
		// name 是子測試名稱。
		name string
		// tagOnA 為 true 時先把這次的 tag 打在 A 上，模擬 backfill 時步驟要排除這次的 tag 本身。
		tagOnA bool
	}{
		{"without_current_tag", false},
		{"with_current_tag_on_head", true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newRepoFixture(t, tools)
			base := f.commit("release 1.0.6", map[string]string{
				"apps/backend-go/VERSION":    "1.0.6\n",
				"apps/backend-go/article.go": "version 1\n",
				"apps/web/README.md":         "web 1\n",
			})
			f.tag("backend-go-v1.0.6", base)
			f.commit("fix(go): 補發 1.0.7 的解析修正", map[string]string{
				"apps/backend-go/VERSION":    "1.0.7\n",
				"apps/backend-go/article.go": "version 2\n",
			})
			a := f.commit("docs(web): 不在 Go Release Notes 路徑內的文件", map[string]string{
				"apps/web/README.md": "web 2\n",
			})
			if c.tagOnA {
				f.tag("backend-go-v1.0.7", a)
			}
			newer := f.commit("feat(go): 1.0.8 的新功能", map[string]string{
				"apps/backend-go/VERSION":    "1.0.8\n",
				"apps/backend-go/article.go": "version 3\n",
			})
			f.tag("backend-go-v1.0.8", newer)
			f.cloneAt(a)

			result := f.run(step, map[string]string{
				"TAG":                 "backend-go-v1.0.7",
				"TAG_PREFIX":          "backend-go-v",
				"RELEASE_NOTES_PATHS": "apps/backend-go\ninfra/ai-parser.yaml\n",
			})
			requireExitCode(t, result, 0)
			requireNoWorkflowCommands(t, result)

			commitsBytes, err := os.ReadFile(filepath.Join(f.runnerTemp, "commits.txt"))
			if err != nil {
				t.Fatalf("讀取 RUNNER_TEMP/commits.txt 失敗：%v", err)
			}
			commits := string(commitsBytes)
			if !strings.Contains(commits, "fix(go): 補發 1.0.7 的解析修正") {
				t.Errorf("commits.txt 必須列出 backend-go-v1.0.6 之後到 A、動到 Go 路徑的 commit，實際是 %q", commits)
			}
			for _, unwanted := range []string{"release 1.0.6", "docs(web): 不在 Go Release Notes 路徑內的文件", "feat(go): 1.0.8 的新功能"} {
				if strings.Contains(commits, unwanted) {
					t.Errorf("commits.txt 不能包含 %q，實際是 %q", unwanted, commits)
				}
			}
		})
	}
}
