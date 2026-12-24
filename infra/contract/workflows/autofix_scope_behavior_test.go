//go:build unix

package workflows

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// 這個檔案的測試會真的執行四個自動修正 job 的「確認改動範圍」步驟 (autofixScopeStepName) 的 run 腳本：
// 在臨時的 git repo 裡先模擬修正工具改了哪些檔案，再執行步驟，確認只有預期的檔案會通過並加入 commit，其餘改動都會讓步驟失敗。

// autofixScopeStepName 是四個自動修正 job 推送之前確認改動範圍的步驟名稱。
const autofixScopeStepName = "Verify only expected files changed"

// autofixScopeJob 是一個自動修正 job，以及測試要拿來改的檔案。
type autofixScopeJob struct {
	// workflow 是 workflow 檔名。
	workflow string
	// job 是自動修正 job 的名稱。
	job string
	// directory 是 job 的工作目錄，以 repo 根目錄起算。
	directory string
	// expected 是修正工具會改、可以推回的檔案，以 repo 根目錄起算。
	expected string
	// unexpected 是同一個資料夾裡、不能推回的檔案，以 repo 根目錄起算。
	unexpected string
	// untracked 是沒有加入版控、副檔名卻符合範圍的新檔案，以 repo 根目錄起算。
	untracked string
}

// autofixScopeJobs 是四個自動修正 job。
var autofixScopeJobs = []autofixScopeJob{
	{backendCIFile, backendCILintAutofixJob, "apps/backend", "apps/backend/src/handler.py", "apps/backend/uv.lock", "apps/backend/src/new.py"},
	{backendGoCIFile, backendGoCIFormatAutofixJob, "apps/backend-go", "apps/backend-go/main.go", "apps/backend-go/go.sum", "apps/backend-go/new.go"},
	{infraCIFile, infraCIFormatAutofixJob, "infra/contract", "infra/contract/workflows/a_test.go", "infra/contract/go.sum", "infra/contract/new.go"},
	{webCIFile, webCIFormatAutofixJob, "apps/web", "apps/web/src/main.tsx", "apps/web/pnpm-lock.yaml", "apps/web/src/new.ts"},
}

// autofixScopeCase 是一組模擬的改動與預期結果，對每個修正 job 都執行一次。
type autofixScopeCase struct {
	// name 是子測試名稱，說明改了哪一種檔案。
	name string
	// changed 是改寫 (或新增) 的檔案，以 repo 根目錄起算。
	changed []string
	// removed 是刪除的檔案，以 repo 根目錄起算。
	removed []string
	// wantListed 是步驟失敗時必須列出的檔案，以 repo 根目錄起算；空字串表示步驟預期通過。
	wantListed string
}

// autofixScopeOutsideFile 是四個 job 的工作目錄以外、已在版控裡的檔案，任何修正 job 都不能推回它。
const autofixScopeOutsideFile = "README.md"

// spectra-scenario: delivery-pipelines / 改到預期以外的檔案時不推回
// spectra-scenario: delivery-pipelines / 改到預期以外的檔案時不推回 / 各修正 job 的範圍
// TestAutofixScopeStepRejectsUnexpectedChanges 確認四個自動修正 job 的範圍檢查：
// 沒有任何改動，或只改了預期的檔案時通過，後者會加入 commit；
// 同一個資料夾的其他檔案、工作目錄以外的檔案、新增的檔案，以及預期的檔案被刪除時，都列出檔案並以一行 ::error:: 失敗。
func TestAutofixScopeStepRejectsUnexpectedChanges(t *testing.T) {
	tools := requireScriptTools(t)
	for _, target := range autofixScopeJobs {
		workflow := loadWorkflowFile(t, target.workflow)
		step := mustStepByName(t, jobSteps(t, mustJob(t, workflow, target.job), target.job), target.job, autofixScopeStepName)
		cases := []autofixScopeCase{
			{"no_change", nil, nil, ""},
			{"expected_file", []string{target.expected}, nil, ""},
			{"other_file_in_directory", []string{target.expected, target.unexpected}, nil, target.unexpected},
			{"file_outside_directory", []string{autofixScopeOutsideFile}, nil, autofixScopeOutsideFile},
			{"untracked_file", []string{target.untracked}, nil, target.untracked},
			{"expected_file_removed", nil, []string{target.expected}, target.expected},
		}
		for _, c := range cases {
			t.Run(target.workflow+"/"+c.name, func(t *testing.T) {
				fixture := newRepoFixture(t, tools)
				revision := fixture.commit("base", map[string]string{target.expected: "a\n", target.unexpected: "a\n", autofixScopeOutsideFile: "a\n"})
				fixture.cloneAt(revision)
				for _, path := range c.changed {
					if err := os.WriteFile(filepath.Join(fixture.clone, filepath.FromSlash(path)), []byte("b\n"), 0o644); err != nil {
						t.Fatalf("改寫 %s 失敗：%v", path, err)
					}
				}
				for _, path := range c.removed {
					if err := os.Remove(filepath.Join(fixture.clone, filepath.FromSlash(path))); err != nil {
						t.Fatalf("刪除 %s 失敗：%v", path, err)
					}
				}
				// 步驟在 job 的工作目錄執行，runStep 固定在 repo 根目錄執行，所以先切到工作目錄
				inDirectory := step
				inDirectory.Run = "cd " + target.directory + "\n" + step.Run
				result := fixture.run(inDirectory, map[string]string{})
				if c.wantListed != "" {
					if result.ExitCode == 0 {
						t.Fatalf("步驟必須失敗 (改到了預期以外的檔案)，實際：%v", result)
					}
					// 前面剛好一行列出預期以外的檔案 (改對的檔案不列)，最後一行才是 ::error::，而且只能有這一個 workflow 命令
					commands := slices.DeleteFunc(slices.Clone(result.Stdout), func(line string) bool { return !startsWithCommandKey(line) })
					last := len(result.Stdout) - 1
					if last != 1 || !strings.HasSuffix(result.Stdout[0], " "+c.wantListed) || len(commands) != 1 || !strings.HasPrefix(result.Stdout[last], commandKey+validateErrorCommand+commandKey) {
						t.Errorf("步驟必須先列出預期以外的檔案 (只有 %s)，再以一行 ::%s:: 結束，實際：%v", c.wantListed, validateErrorCommand, result)
					}
					return
				}
				result.requireSuccess(t)
				staged := splitLines(fixture.git(fixture.clone, "diff", "--cached", "--name-only"))
				if !slices.Equal(staged, c.changed) {
					t.Errorf("加入 commit 的檔案必須剛好是 %q，實際是 %q", c.changed, staged)
				}
			})
		}
	}
}
