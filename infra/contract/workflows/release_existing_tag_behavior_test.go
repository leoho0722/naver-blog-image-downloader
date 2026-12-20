package workflows

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// 這個檔案的測試實際執行 release-component.yml 的 Check existing release tag 與 Create release for existing tag 兩個步驟：
//   - 在測試暫存目錄放一個 gh 替身並放在 PATH 最前面，依案例回傳 --include 格式的輸出、結束碼與標準錯誤，並把每次呼叫收到的參數記進檔案；
//   - 涵蓋遠端尚無 tag (state=new)、tag 指向 HEAD 且 Release 不存在 (404 -> state=backfill，含 lightweight 與 annotated tag)、
//     補建 Release 呼叫 gh release create --verify-tag 且不移動 tag、tag 與 Release 皆已存在 (200 -> state=done)、
//     tag 指向其他 commit (失敗並寫出該 commit)、以及 git ls-remote 失敗、gh 回傳非 200/404 狀態碼或輸出缺少狀態列 (失敗並要求 Re-run failed jobs)。

// fakeGHConfig 是測試用 gh 替身的設定：標準輸出、標準錯誤與結束碼。
type fakeGHConfig struct {
	// stdout 是替身寫到標準輸出的全文 (可含 HTTP 狀態列、標頭與 JSON)。
	stdout string
	// stderr 是替身寫到標準錯誤的全文。
	stderr string
	// exitCode 是替身結束時的結束碼。
	exitCode int
}

// fakeGH 在測試暫存目錄建立的 gh 替身，記錄每次呼叫收到的參數供斷言使用。
type fakeGH struct {
	// binDir 是放 gh 執行檔的目錄，執行步驟時放在 PATH 最前面。
	binDir string
	// argsLog 是每次呼叫 gh 時附加參數的記錄檔路徑 (一次呼叫以 ===CALL=== 開頭，後面一行一個參數)。
	argsLog string
}

// newFakeGH 在 t.TempDir() 建立一個可執行的 gh 替身，依 config 輸出並把收到的參數寫入 argsLog。
func newFakeGH(t *testing.T, config fakeGHConfig) fakeGH {
	t.Helper()
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.Mkdir(binDir, 0o755); err != nil {
		t.Fatalf("建立 gh 替身目錄失敗：%v", err)
	}
	stdoutFile := filepath.Join(dir, "stdout.txt")
	stderrFile := filepath.Join(dir, "stderr.txt")
	argsLog := filepath.Join(dir, "args.log")
	if err := os.WriteFile(stdoutFile, []byte(config.stdout), 0o600); err != nil {
		t.Fatalf("寫出 gh 替身標準輸出檔失敗：%v", err)
	}
	if err := os.WriteFile(stderrFile, []byte(config.stderr), 0o600); err != nil {
		t.Fatalf("寫出 gh 替身標準錯誤檔失敗：%v", err)
	}

	script := fmt.Sprintf(`#!/bin/sh
printf '===CALL===\n' >> %q
for arg in "$@"; do
  printf '%%s\n' "$arg" >> %q
done
cat %q
cat %q >&2
exit %d
`, argsLog, argsLog, stdoutFile, stderrFile, config.exitCode)
	ghPath := filepath.Join(binDir, "gh")
	if err := os.WriteFile(ghPath, []byte(script), 0o755); err != nil {
		t.Fatalf("寫出 gh 替身失敗：%v", err)
	}
	return fakeGH{binDir: binDir, argsLog: argsLog}
}

// calls 回傳替身收到的所有呼叫記錄；每次呼叫是一組參數切片。完全沒被呼叫時回傳 nil。
func (g fakeGH) calls(t *testing.T) [][]string {
	t.Helper()
	data, err := os.ReadFile(g.argsLog)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatalf("讀取 gh 替身參數記錄失敗：%v", err)
	}
	var all [][]string
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		if line == "===CALL===" {
			all = append(all, []string{})
			continue
		}
		if len(all) > 0 {
			all[len(all)-1] = append(all[len(all)-1], line)
		}
	}
	return all
}

// loadCheckExistingTagStep 從 release-component.yml 取出 Check existing release tag 步驟。
func loadCheckExistingTagStep(t *testing.T) stepView {
	t.Helper()
	_, steps := loadReleaseComponent(t)
	return mustStepByName(t, steps, releaseComponentJob, releaseComponentCheckExistingTagStepName)
}

// loadCreateExistingReleaseStep 從 release-component.yml 取出 Create release for existing tag 步驟。
func loadCreateExistingReleaseStep(t *testing.T) stepView {
	t.Helper()
	_, steps := loadReleaseComponent(t)
	return mustStepByName(t, steps, releaseComponentJob, releaseComponentCreateExistingReleaseStepName)
}

// checkExistingTagEnv 組出 Check existing release tag 步驟需要的環境變數。
func checkExistingTagEnv(tag, headSHA string) map[string]string {
	return map[string]string{
		"TAG":      tag,
		"HEAD_SHA": headSHA,
		"GH_TOKEN": "test-token",
	}
}

// createExistingReleaseEnv 組出 Create release for existing tag 步驟需要的環境變數。
func createExistingReleaseEnv(tag, componentName, version string) map[string]string {
	return map[string]string{
		"TAG":            tag,
		"COMPONENT_NAME": componentName,
		"VERSION":        version,
		"GH_TOKEN":       "test-token",
	}
}

// TestReleaseExistingTagReportsNewWhenTagAbsent 確認遠端尚無這次的 tag 時，
// Check existing release tag 輸出 state=new、結束碼 0、沒有 workflow 命令，且不呼叫 gh。
func TestReleaseExistingTagReportsNewWhenTagAbsent(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadCheckExistingTagStep(t)
	gh := newFakeGH(t, fakeGHConfig{exitCode: 99})

	f, a := contentBackend.newRepo(t, tools, "2.1.8")
	f.cloneAt(a)

	result, outputs := f.runWithOutputAndPath(step, checkExistingTagEnv("backend-v2.1.8", a), gh.binDir)
	requireExitCode(t, result, 0)
	requireOnePlainLine(t, result)
	if outputs["state"] != "new" {
		t.Errorf("遠端沒有 tag 時 state 必須是 new，實際是 %q", outputs["state"])
	}
	if calls := gh.calls(t); len(calls) != 0 {
		t.Errorf("遠端沒有 tag 時不能呼叫 gh，實際呼叫了 %q", calls)
	}
}

// spectra-scenario: delivery-pipelines / Create the missing Release for a tag on the deployed commit
// spectra-scenario: delivery-pipelines / Create the missing Release for a tag on the deployed commit / An annotated release tag created by hand
// TestReleaseExistingTagBackfillsMissingRelease 確認 tag 指向這次部署的 commit (含 lightweight tag 與人工建立的 annotated tag) 且 Release 不存在 (HTTP 404) 時：
//   - Check existing release tag 輸出 state=backfill (即使同版號有較新的 commit B 改了內容也不影響)；
//   - Create release for existing tag 以 --verify-tag、正確的標題與 notes 檔案呼叫 gh release create，且遠端 tag 原地不動。
func TestReleaseExistingTagBackfillsMissingRelease(t *testing.T) {
	tools := requireScriptTools(t)
	checkStep := loadCheckExistingTagStep(t)
	createStep := loadCreateExistingReleaseStep(t)

	// cases 是 lightweight tag 與人工建立的 annotated tag 兩種情況
	cases := []struct {
		// name 是子測試名稱。
		name string
		// line 是使用的發版線。
		line contentLine
		// componentName 是傳入 Create release for existing tag 的元件名稱。
		componentName string
		// version 是版號。
		version string
		// tag 是已存在的 tag 名稱。
		tag string
		// annotated 為 true 時以 git tag -a 建立 annotated tag。
		annotated bool
		// changeAfterTag 為 true 時在 tag 之後以同版號新增改了部署內容的 commit B。
		changeAfterTag bool
	}{
		{
			name:           "lightweight_tag_with_later_same_version_change",
			line:           contentBackend,
			componentName:  "Backend",
			version:        "2.1.8",
			tag:            "backend-v2.1.8",
			annotated:      false,
			changeAfterTag: true,
		},
		{
			name:           "annotated_tag_created_by_hand",
			line:           contentBackendGo,
			componentName:  "Backend Go",
			version:        "1.0.7",
			tag:            "backend-go-v1.0.7",
			annotated:      true,
			changeAfterTag: false,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, a := c.line.newRepo(t, tools, c.version)
			if c.annotated {
				f.annotatedTag(c.tag, a, "manual release tag")
			} else {
				f.tag(c.tag, a)
			}
			tagRefBefore := f.git(f.origin, "rev-parse", "refs/tags/"+c.tag)
			if c.changeAfterTag {
				f.commit("B: change source under the same version", map[string]string{contentBackendSourceFile: contentChangedContent})
			}
			f.cloneAt(a)

			checkGH := newFakeGH(t, fakeGHConfig{
				stdout:   "HTTP/2.0 404 Not Found\r\ncontent-type: application/json\r\n\r\n{\"message\":\"Not Found\"}\n",
				stderr:   "gh: Not Found (HTTP 404)\n",
				exitCode: 1,
			})
			result, outputs := f.runWithOutputAndPath(checkStep, checkExistingTagEnv(c.tag, a), checkGH.binDir)
			requireExitCode(t, result, 0)
			requireOnePlainLine(t, result)
			if outputs["state"] != "backfill" {
				t.Fatalf("tag 指向 HEAD 且 Release 回傳 404 時，state 必須是 backfill，實際是 %q", outputs["state"])
			}
			wantAPICall := []string{"api", "--include", "repos/" + testGitHubRepository + "/releases/tags/" + c.tag}
			if calls := checkGH.calls(t); len(calls) != 1 || !slices.Equal(calls[0], wantAPICall) {
				t.Errorf("Check existing release tag 必須以 %q 查詢 Release，實際是 %q", wantAPICall, calls)
			}

			notesPath := filepath.Join(f.runnerTemp, "release_notes.md")
			if err := os.WriteFile(notesPath, []byte("## 變更\n- 修正\n"), 0o600); err != nil {
				t.Fatalf("寫出暫存 Release Notes 失敗：%v", err)
			}
			createGH := newFakeGH(t, fakeGHConfig{
				stdout:   "https://github.com/owner/repo/releases/tag/" + c.tag + "\n",
				exitCode: 0,
			})
			createResult := f.runWithPath(createStep, createExistingReleaseEnv(c.tag, c.componentName, c.version), createGH.binDir)
			requireExitCode(t, createResult, 0)
			requireNoWorkflowCommands(t, createResult)

			wantCreateCall := []string{
				"release", "create", c.tag,
				"--verify-tag",
				"--title", c.componentName + " v" + c.version,
				"--notes-file", notesPath,
			}
			if calls := createGH.calls(t); len(calls) != 1 || !slices.Equal(calls[0], wantCreateCall) {
				t.Errorf("Create release for existing tag 必須以 %q 補建 Release，實際是 %q", wantCreateCall, calls)
			}

			// 遠端 tag 的物件 SHA 必須維持不變 (沒有移動或重建 tag)
			if tagRefAfter := f.git(f.origin, "rev-parse", "refs/tags/"+c.tag); tagRefAfter != tagRefBefore {
				t.Errorf("補建 Release 不能移動或重建遠端 tag %s：原本 %s，之後 %s", c.tag, tagRefBefore, tagRefAfter)
			}
		})
	}
}

// spectra-scenario: delivery-pipelines / Succeed without changes when the Release already exists
// TestReleaseExistingTagSucceedsWhenReleaseExists 確認 tag 指向這次部署的 commit 且 Release 已存在 (HTTP 200) 時，
// Check existing release tag 輸出 state=done、結束碼 0、沒有 workflow 命令，且不改動 tag；
// 另含超過 pipe 緩衝區 (>128 KiB) 的大型 200 回應，確認取第一行狀態列不會在 pipefail 下因 SIGPIPE 中止。
func TestReleaseExistingTagSucceedsWhenReleaseExists(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadCheckExistingTagStep(t)

	// cases 是短回應與超過 pipe 緩衝區的大型回應兩種情況
	cases := []struct {
		// name 是子測試名稱。
		name string
		// body 是 HTTP 200 回應的 JSON 本文。
		body string
	}{
		{
			name: "short_response",
			body: "{\"tag_name\":\"backend-v2.1.8\"}\n",
		},
		{
			name: "large_response_over_pipe_buffer",
			body: "{\"tag_name\":\"backend-v2.1.8\",\"body\":\"" + strings.Repeat("a", 150*1024) + "\"}\n",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, a := contentBackend.newRepo(t, tools, "2.1.8")
			f.tag("backend-v2.1.8", a)
			tagBefore := f.git(f.origin, "rev-parse", "refs/tags/backend-v2.1.8")
			f.cloneAt(a)

			gh := newFakeGH(t, fakeGHConfig{
				stdout:   "HTTP/2.0 200 OK\r\ncontent-type: application/json\r\n\r\n" + c.body,
				exitCode: 0,
			})
			result, outputs := f.runWithOutputAndPath(step, checkExistingTagEnv("backend-v2.1.8", a), gh.binDir)
			requireExitCode(t, result, 0)
			requireOnePlainLine(t, result)
			if outputs["state"] != "done" {
				t.Errorf("Release 已存在時 state 必須是 done，實際是 %q", outputs["state"])
			}
			if tagAfter := f.git(f.origin, "rev-parse", "refs/tags/backend-v2.1.8"); tagAfter != tagBefore {
				t.Errorf("Release 已存在時不能改動 tag：原本 %s，之後 %s", tagBefore, tagAfter)
			}
		})
	}
}

// spectra-scenario: delivery-pipelines / Refuse a release tag that points to another commit
// TestReleaseExistingTagRefusesTagOnAnotherCommit 確認遠端 tag 指向其他 commit B (不論 lightweight 或 annotated tag) 時，
// Check existing release tag 以結束碼 1 失敗，輸出一行 ::error:: 並寫出 commit B，不呼叫 gh、不寫出 state，也不改動 tag。
func TestReleaseExistingTagRefusesTagOnAnotherCommit(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadCheckExistingTagStep(t)

	// cases 涵蓋 lightweight 與 annotated tag 指向其他 commit
	cases := []struct {
		// name 是子測試名稱。
		name string
		// annotated 為 true 時建立 annotated tag。
		annotated bool
	}{
		{"lightweight_tag", false},
		{"annotated_tag", true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, a := contentBackend.newRepo(t, tools, "2.1.8")
			b := f.commit("B: another commit under 2.1.8", map[string]string{contentBackendSourceFile: contentChangedContent})
			if c.annotated {
				f.annotatedTag("backend-v2.1.8", b, "annotated on B")
			} else {
				f.tag("backend-v2.1.8", b)
			}
			tagBefore := f.git(f.origin, "rev-parse", "refs/tags/backend-v2.1.8")
			f.cloneAt(a)

			gh := newFakeGH(t, fakeGHConfig{exitCode: 99})
			result, outputs := f.runWithOutputAndPath(step, checkExistingTagEnv("backend-v2.1.8", a), gh.binDir)
			requireExitCode(t, result, 1)
			requireOutputLines(t, result, contentErrorCommand)
			requireContains(t, result.Stdout[0], "拒絕訊息", b)
			if outputs["state"] != "" {
				t.Errorf("拒絕時不能寫出 state 輸出，實際是 %q", outputs["state"])
			}
			if calls := gh.calls(t); len(calls) != 0 {
				t.Errorf("tag 指向其他 commit 時不應呼叫 gh，實際呼叫了 %q", calls)
			}
			if tagAfter := f.git(f.origin, "rev-parse", "refs/tags/backend-v2.1.8"); tagAfter != tagBefore {
				t.Errorf("拒絕時不能改動 tag：原本 %s，之後 %s", tagBefore, tagAfter)
			}
		})
	}
}

// spectra-scenario: delivery-pipelines / Stop when the release tag or the Release cannot be checked
// spectra-scenario: delivery-pipelines / Stop when the release tag or the Release cannot be checked / A Release lookup that GitHub rejects
// TestReleaseExistingTagStopsWhenCheckFails 確認讀取遠端 tag 或查詢 Release 失敗時 (任何非 404 的錯誤，包含伺服器錯誤、權限錯誤、缺少狀態列、git ls-remote 失敗)：
// Check existing release tag 以結束碼 1 失敗、輸出一行 ::error::，且不寫出 state (絕不誤判成 404 backfill 或 done)：
//   - Release 讀取失敗 (已確認 tag 指向 HEAD)：要求排除原因後選「Re-run failed jobs」；
//   - 遠端 tag 讀取失敗 (還不確定 tag 存不存在)：同時寫出兩種情況，tag 已存在選「Re-run failed jobs」，tag 不存在改選「Re-run all jobs」。
func TestReleaseExistingTagStopsWhenCheckFails(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadCheckExistingTagStep(t)

	// ghCases 是 tag 已指向 HEAD、但 gh 查詢 Release 失敗的幾種情況
	ghCases := []struct {
		// name 是子測試名稱。
		name string
		// tag 是查詢的 tag 名稱。
		tag string
		// config 是 gh 替身的回傳設定。
		config fakeGHConfig
	}{
		{
			name: "github_server_error_500",
			tag:  "web-v1.8.2",
			config: fakeGHConfig{
				stdout:   "HTTP/2.0 500 Internal Server Error\r\n\r\n{\"message\":\"Server Error\"}\n",
				stderr:   "gh: Internal Server Error (HTTP 500)\n",
				exitCode: 1,
			},
		},
		{
			name: "github_forbidden_403",
			tag:  "web-v1.8.2",
			config: fakeGHConfig{
				stdout:   "HTTP/2.0 403 Forbidden\r\n\r\n{\"message\":\"Forbidden\"}\n",
				stderr:   "gh: Forbidden (HTTP 403)\n",
				exitCode: 1,
			},
		},
		{
			name: "gh_output_missing_status_line",
			tag:  "web-v1.8.2",
			config: fakeGHConfig{
				stdout:   "not-an-http-status-line\n",
				stderr:   "unexpected gh output\n",
				exitCode: 1,
			},
		},
		{
			name: "gh_nonzero_even_with_200_header",
			tag:  "web-v1.8.2",
			config: fakeGHConfig{
				stdout:   "HTTP/2.0 200 OK\r\n\r\n",
				stderr:   "stream interrupted\n",
				exitCode: 1,
			},
		},
	}

	for _, c := range ghCases {
		t.Run(c.name, func(t *testing.T) {
			f, a := contentBackend.newRepo(t, tools, "2.1.8")
			f.tag(c.tag, a)
			f.cloneAt(a)

			gh := newFakeGH(t, c.config)
			result, outputs := f.runWithOutputAndPath(step, checkExistingTagEnv(c.tag, a), gh.binDir)
			requireExitCode(t, result, 1)
			requireOutputLines(t, result, contentErrorCommand)
			requireContains(t, result.Stdout[0], "讀取失敗的錯誤訊息", "Re-run failed jobs")
			if outputs["state"] != "" {
				t.Errorf("無法確認 Release 時不能寫出 state，實際是 %q", outputs["state"])
			}
		})
	}

	t.Run("git_ls_remote_fails", func(t *testing.T) {
		f, a := contentBackend.newRepo(t, tools, "2.1.8")
		f.cloneAt(a)
		f.git(f.clone, "remote", "set-url", "origin", filepath.Join(f.root, "no-such-origin"))

		gh := newFakeGH(t, fakeGHConfig{exitCode: 99})
		result, outputs := f.runWithOutputAndPath(step, checkExistingTagEnv("backend-v2.1.8", a), gh.binDir)
		requireExitCode(t, result, 1)
		requireOutputLines(t, result, contentErrorCommand)
		requireContains(t, result.Stdout[0], "讀取遠端 tag 失敗的錯誤訊息", "Re-run failed jobs", "Re-run all jobs")
		if outputs["state"] != "" {
			t.Errorf("讀取遠端 tag 失敗時不能寫出 state，實際是 %q", outputs["state"])
		}
		if calls := gh.calls(t); len(calls) != 0 {
			t.Errorf("讀取遠端 tag 失敗時不應呼叫 gh，實際呼叫了 %q", calls)
		}
	})
}

// existingStateClausePattern 只比對 steps.existing.outputs.state 的 == 與 != 單引號字串比較，不支援其他寫法。
var existingStateClausePattern = regexp.MustCompile(`^steps\.existing\.outputs\.state\s*(==|!=)\s*'([a-z]+)'$`)

// evaluateExistingStateIf 依 Check existing release tag 實際輸出的 state，計算 release job 後續步驟的 if：
// 空字串回傳 true；否則只能是由 && 串起來的 steps.existing.outputs.state == '...' 或 != '...'，遇到其他寫法立刻讓測試失敗。
func evaluateExistingStateIf(t *testing.T, expression, state string) bool {
	t.Helper()
	trimmed := strings.TrimSpace(expression)
	if trimmed == "" {
		return true
	}
	if strings.Contains(trimmed, "||") {
		t.Fatalf("release job 步驟的 if 出現不支援的 ||：%q", expression)
	}
	for _, rawClause := range strings.Split(trimmed, "&&") {
		clause := strings.TrimSpace(rawClause)
		match := existingStateClausePattern.FindStringSubmatch(clause)
		if match == nil {
			t.Fatalf("release job 步驟的 if 出現不支援的條件 %q (完整運算式：%q)", clause, expression)
		}
		operator, want := match[1], match[2]
		switch operator {
		case "==":
			if state != want {
				return false
			}
		case "!=":
			if state == want {
				return false
			}
		default:
			t.Fatalf("不支援的運算子 %q", operator)
		}
	}
	return true
}

// spectra-scenario: delivery-pipelines / Create the missing Release for a tag on the deployed commit
// spectra-scenario: delivery-pipelines / Create the missing Release for a tag on the deployed commit / A Release that failed after its tag was pushed
// TestReleaseExistingTagBackfillSkipsRefuseStepOnReleaseOnlyRerun 依 release-component.yml 的實際步驟順序模擬發版流程：
//   - backfill：tag backend-v2.1.8 已建在 A、B 維持 2.1.8 改了 apps/backend/src/app.py、Release 不存在 (404)，只重跑 release (RUN_ATTEMPT=2、DEPLOY_RUN_ATTEMPT=1)；
//     Check existing release tag 實際輸出 state=backfill，接著依步驟順序計算每個後續步驟的 if 並實際執行符合條件的 shell 步驟：
//     Refuse a re-run of only the release、Verify deployed content still matches main before release 與 Create release 都被略過，
//     Get commits since last release tag、Generate release notes 與 Create release for existing tag 執行，且後者以 --verify-tag 補建 Release，tag 仍指向 A；
//   - done：Release 已存在 (200) 時，Check existing release tag 輸出 state=done，後續所有步驟都被略過；
//   - new (只重跑 release)：尚無 tag 時 state=new，Refuse a re-run of only the release 排在 Get commits since last release tag 與 Generate release notes 之前執行並失敗。
func TestReleaseExistingTagBackfillSkipsRefuseStepOnReleaseOnlyRerun(t *testing.T) {
	tools := requireScriptTools(t)
	_, steps := loadReleaseComponent(t)

	// startIndex 是 Check existing release tag 在 release job 步驟清單裡的位置
	startIndex := mustStepByName(t, steps, releaseComponentJob, releaseComponentCheckExistingTagStepName).Index

	t.Run("backfill_skips_refuse_and_content_check", func(t *testing.T) {
		f, prev := contentBackend.newRepo(t, tools, "2.1.7")
		f.tag("backend-v2.1.7", prev)
		a := contentBackend.bump(f, "2.1.8")
		f.tag("backend-v2.1.8", a)
		tagBefore := f.git(f.origin, "rev-parse", "refs/tags/backend-v2.1.8")
		f.commit("B: change backend source under 2.1.8", map[string]string{contentBackendSourceFile: contentChangedContent})
		f.cloneAt(a)

		checkGH := newFakeGH(t, fakeGHConfig{
			stdout:   "HTTP/2.0 404 Not Found\r\ncontent-type: application/json\r\n\r\n{\"message\":\"Not Found\"}\n",
			stderr:   "gh: Not Found (HTTP 404)\n",
			exitCode: 1,
		})
		createGH := newFakeGH(t, fakeGHConfig{
			stdout:   "https://github.com/owner/repo/releases/tag/backend-v2.1.8\n",
			exitCode: 0,
		})

		checkResult, outputs := f.runWithOutputAndPath(steps[startIndex], checkExistingTagEnv("backend-v2.1.8", a), checkGH.binDir)
		requireExitCode(t, checkResult, 0)
		state := outputs["state"]
		if state != "backfill" {
			t.Fatalf("預期 state=backfill，實際是 %q", state)
		}

		var ran []string
		for _, step := range steps[startIndex+1:] {
			if !evaluateExistingStateIf(t, step.If, state) {
				continue
			}
			ran = append(ran, step.Name)
			switch step.Name {
			case releaseComponentCommitsStepName:
				result := f.run(step, map[string]string{
					"TAG":                 "backend-v2.1.8",
					"TAG_PREFIX":          "backend-v",
					"RELEASE_NOTES_PATHS": "apps/backend\ninfra/photo-resources.yaml\n",
				})
				requireExitCode(t, result, 0)
			case backendGenerateNotesStepName:
				notesPath := filepath.Join(f.runnerTemp, "release_notes.md")
				if err := os.WriteFile(notesPath, []byte("## Backend v2.1.8\n"), 0o600); err != nil {
					t.Fatalf("寫出模擬的 Release Notes 失敗：%v", err)
				}
			case releaseComponentCreateExistingReleaseStepName:
				result := f.runWithPath(step, createExistingReleaseEnv("backend-v2.1.8", "Backend", "2.1.8"), createGH.binDir)
				requireExitCode(t, result, 0)
			case releaseComponentRefuseRerunStepName:
				result := f.run(step, refuseRerunEnv("2", "1", a, "backend-v2.1.8"))
				t.Fatalf("backfill 路徑不能執行拒絕步驟，卻執行了並回傳：%v", result)
			default:
				t.Fatalf("backfill 路徑不應執行步驟 %q", step.Name)
			}
		}

		wantRan := []string{
			releaseComponentCommitsStepName,
			backendGenerateNotesStepName,
			releaseComponentCreateExistingReleaseStepName,
		}
		if !slices.Equal(ran, wantRan) {
			t.Errorf("backfill 路徑實際執行的後續步驟必須是 %q，實際是 %q", wantRan, ran)
		}
		wantCreateCall := []string{
			"release", "create", "backend-v2.1.8",
			"--verify-tag",
			"--title", "Backend v2.1.8",
			"--notes-file", filepath.Join(f.runnerTemp, "release_notes.md"),
		}
		if calls := createGH.calls(t); len(calls) != 1 || !slices.Equal(calls[0], wantCreateCall) {
			t.Errorf("Create release for existing tag 必須以 %q 補建 Release，實際是 %q", wantCreateCall, calls)
		}
		if tagAfter := f.git(f.origin, "rev-parse", "refs/tags/backend-v2.1.8"); tagAfter != tagBefore {
			t.Errorf("backfill 不能移動遠端 tag：原本 %s，之後 %s", tagBefore, tagAfter)
		}
	})

	t.Run("done_skips_all_remaining_steps", func(t *testing.T) {
		f, a := contentBackend.newRepo(t, tools, "2.1.8")
		f.tag("backend-v2.1.8", a)
		f.cloneAt(a)

		checkGH := newFakeGH(t, fakeGHConfig{
			stdout:   "HTTP/2.0 200 OK\r\ncontent-type: application/json\r\n\r\n{\"tag_name\":\"backend-v2.1.8\"}\n",
			exitCode: 0,
		})
		checkResult, outputs := f.runWithOutputAndPath(steps[startIndex], checkExistingTagEnv("backend-v2.1.8", a), checkGH.binDir)
		requireExitCode(t, checkResult, 0)
		state := outputs["state"]
		if state != "done" {
			t.Fatalf("預期 state=done，實際是 %q", state)
		}

		var ran []string
		for _, step := range steps[startIndex+1:] {
			if evaluateExistingStateIf(t, step.If, state) {
				ran = append(ran, step.Name)
			}
		}
		if len(ran) != 0 {
			t.Errorf("state=done 時後續步驟必須全部略過，實際執行了 %q", ran)
		}
	})

	t.Run("new_runs_refuse_before_release_notes", func(t *testing.T) {
		f, a := contentBackend.newRepo(t, tools, "2.1.8")
		f.cloneAt(a)

		checkGH := newFakeGH(t, fakeGHConfig{exitCode: 99})
		checkResult, outputs := f.runWithOutputAndPath(steps[startIndex], checkExistingTagEnv("backend-v2.1.8", a), checkGH.binDir)
		requireExitCode(t, checkResult, 0)
		state := outputs["state"]
		if state != "new" {
			t.Fatalf("預期 state=new，實際是 %q", state)
		}

		var ran []string
		for _, step := range steps[startIndex+1:] {
			if !evaluateExistingStateIf(t, step.If, state) {
				continue
			}
			ran = append(ran, step.Name)
			if step.Name == releaseComponentRefuseRerunStepName {
				result := f.run(step, refuseRerunEnv("2", "1", a, "backend-v2.1.8"))
				requireExitCode(t, result, 1)
				requireOutputLines(t, result, contentErrorCommand)
				break
			}
		}
		if want := []string{releaseComponentRefuseRerunStepName}; !slices.Equal(ran, want) {
			t.Errorf("尚無 tag 且只重跑 release 時必須先在拒絕步驟停止 (不跑到撰寫 Release Notes)，實際執行了 %q", ran)
		}
	})

	t.Run("empty_or_unknown_state_takes_full_path", func(t *testing.T) {
		for _, state := range []string{"", "unknown"} {
			var ran []string
			for _, step := range steps[startIndex+1:] {
				if evaluateExistingStateIf(t, step.If, state) {
					ran = append(ran, step.Name)
				}
			}
			want := []string{
				releaseComponentRefuseRerunStepName,
				releaseComponentCommitsStepName,
				backendGenerateNotesStepName,
				backendVerifyContentBeforeReleaseStepName,
				backendCreateReleaseStepName,
			}
			if !slices.Equal(ran, want) {
				t.Errorf("state=%q 時必須走嚴格的完整路徑 %q，實際是 %q", state, want, ran)
			}
		}
	})
}
