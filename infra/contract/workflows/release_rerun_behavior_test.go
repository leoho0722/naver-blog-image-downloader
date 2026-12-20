package workflows

import (
	"testing"
)

// 這個檔案的測試實際執行 release-component.yml 的 Refuse a re-run of only the release 步驟 (不需要 gh 替身)：
//   - 只重跑 release (RUN_ATTEMPT 與 DEPLOY_RUN_ATTEMPT 不同) 時，不論 main 有沒有換版號都以結束碼 1 失敗、不建立 tag，
//     輸出一行 ::error:: 寫出部署的 commit、部署的 run 網址、部署是第幾次執行、要求選「Re-run all jobs」，並說明舊版號沒有 tag 是預期的結果；
//   - 和部署在同一次執行 (例如 Re-run all jobs 之後，兩個執行次數相同) 時，以結束碼 0 輸出一行一般文字，不拒絕，接著交給比對步驟檢查。

// loadRefuseRerunStep 從 release-component.yml 取出 Refuse a re-run of only the release 步驟。
func loadRefuseRerunStep(t *testing.T) stepView {
	t.Helper()
	_, steps := loadReleaseComponent(t)
	return mustStepByName(t, steps, releaseComponentJob, releaseComponentRefuseRerunStepName)
}

// refuseRerunEnv 組出 Refuse a re-run of only the release 步驟需要的環境變數。
func refuseRerunEnv(runAttempt, deployRunAttempt, headSHA, tag string) map[string]string {
	return map[string]string{
		contentRunAttemptEnvName:       runAttempt,
		contentDeployRunAttemptEnvName: deployRunAttempt,
		"HEAD_SHA":                     headSHA,
		"TAG":                          tag,
	}
}

// spectra-scenario: delivery-pipelines / Refuse a re-run of only the release
// spectra-scenario: delivery-pipelines / Refuse a re-run of only the release / A backend release that failed while writing the release notes
// spectra-scenario: delivery-pipelines / Refuse a re-run of only the release / Re-run only the web release
// TestReleaseRerunRefusesReleaseOnlyRerun 確認尚無 tag 時只重跑 release (attempt 2，部署是 attempt 1)，
// Backend 與 Web 都在撰寫 Release Notes 之前以結束碼 1 失敗、不建立 tag，
// 剛好一行 ::error:: 寫出部署的 commit、run 網址、部署的執行次數與「Re-run all jobs」。
func TestReleaseRerunRefusesReleaseOnlyRerun(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadRefuseRerunStep(t)

	// cases 是 Backend 與 Web 只重跑 release 的兩個 Example
	cases := []struct {
		// name 是子測試名稱。
		name string
		// tag 是這次發版的 tag。
		tag string
		// versionFile 是版本檔路徑。
		versionFile string
		// versionContent 是版本檔內容。
		versionContent string
	}{
		{
			name:           "backend_failed_while_writing_release_notes",
			tag:            "backend-v2.1.8",
			versionFile:    "apps/backend/pyproject.toml",
			versionContent: renderPyprojectVersion("2.1.8"),
		},
		{
			name:           "web_release_only_rerun",
			tag:            "web-v1.8.2",
			versionFile:    "apps/web/package.json",
			versionContent: "{\n  \"version\": \"1.8.2\"\n}\n",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newRepoFixture(t, tools)
			a := f.commit("A: deploy version", map[string]string{c.versionFile: c.versionContent})
			f.cloneAt(a)

			result := f.run(step, refuseRerunEnv("2", "1", a, c.tag))
			requireExitCode(t, result, 1)
			requireOutputLines(t, result, contentErrorCommand)
			requireContains(t, result.Stdout[0], "拒絕只重跑的錯誤訊息", a, testGitHubRunURL, "第 1 次執行", "Re-run all jobs")
			if tags := f.git(f.clone, "tag", "--list"); tags != "" {
				t.Errorf("拒絕步驟不能建立任何 tag，實際有 %q", tags)
			}
		})
	}
}

// spectra-scenario: delivery-pipelines / Refuse a re-run of only the release after main moved to a newer version
// spectra-scenario: delivery-pipelines / Refuse a re-run of only the release after main moved to a newer version / Re-run only an older Go release after the version moved on
// TestReleaseRerunRefusesAfterMainMovedToNewerVersion 確認同版號的 A、B 先後部署後 C 已將 main 升版到 1.0.8，
// 只重跑 A 或 B 的 release 時一律以結束碼 1 失敗、不建立 tag，且錯誤訊息說明舊版號沒有 tag 是預期的結果。
func TestReleaseRerunRefusesAfterMainMovedToNewerVersion(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadRefuseRerunStep(t)

	// targets 是重跑較舊的 A 與較新的 B 兩種情況
	targets := []struct {
		// name 是子測試名稱。
		name string
		// runB 為 true 時對 B 重跑，false 時對 A 重跑。
		runB bool
	}{
		{"rerun_older_commit_a", false},
		{"rerun_newer_commit_b", true},
	}

	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			f, _ := contentBackendGo.newRepo(t, tools, "1.0.6")
			a := contentBackendGo.bump(f, "1.0.7")
			b := f.commit("B: change Go source under 1.0.7", map[string]string{contentGoArticleFile: contentChangedContent})
			contentBackendGo.bump(f, "1.0.8")

			deployed := a
			if target.runB {
				deployed = b
			}
			f.cloneAt(deployed)

			result := f.run(step, refuseRerunEnv("2", "1", deployed, "backend-go-v1.0.7"))
			requireExitCode(t, result, 1)
			requireOutputLines(t, result, contentErrorCommand)
			requireContains(t, result.Stdout[0], "拒絕只重跑的錯誤訊息", deployed, testGitHubRunURL, "第 1 次執行", "Re-run all jobs", "預期")
			if tags := f.git(f.clone, "tag", "--list"); tags != "" {
				t.Errorf("拒絕步驟不能建立任何 tag，實際有 %q", tags)
			}
		})
	}
}

// spectra-scenario: delivery-pipelines / Release normally in the same attempt as the deployment
// spectra-scenario: delivery-pipelines / Release normally in the same attempt as the deployment / A platform release after re-running all jobs
// TestReleaseRerunAllowsSameAttemptAsDeployment 確認選「Re-run all jobs」之後，部署與 release 都在同一次執行 (都是 attempt 2)：
// 拒絕步驟輸出一行一般文字、以結束碼 0 通過，接著比對步驟在 main 版號與內容都相同時同樣通過。
func TestReleaseRerunAllowsSameAttemptAsDeployment(t *testing.T) {
	tools := requireScriptTools(t)
	refuseStep := loadRefuseRerunStep(t)
	verifyStep := loadContentReleaseVerifyStep(t)

	f, _ := contentPlatform.newRepo(t, tools, "1.0.1")
	a := contentPlatform.bump(f, "1.0.2")
	f.cloneAt(a)

	refuseResult := f.run(refuseStep, refuseRerunEnv("2", "2", a, "platform-v1.0.2"))
	requireExitCode(t, refuseResult, 0)
	requireOnePlainLine(t, refuseResult)

	verifyResult := f.run(verifyStep, contentReleaseEnv(contentPlatform, "1.0.2", contentPlatform.deployContent))
	requireExitCode(t, verifyResult, 0)
	requireOnePlainLine(t, verifyResult)
}
