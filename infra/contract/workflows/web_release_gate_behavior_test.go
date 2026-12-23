//go:build unix

package workflows

import "testing"

// 這個檔案真的執行 Web CD version job 的步驟，確認三種情況的結果：新版號、版號已有 tag，以及同一個版號被較新的內容取代。
// version job 失敗或輸出 skip=true 時，建置與部署網站的 pages job、建立 tag 與 Release 的 release job 都不會執行
// (由 TestWebCDPagesJobCallsDeployPages、TestWebCDSkipsPagesAndReleaseWhenVersionIsReleased 與 TestWebCDReleasesAfterPages 檢查)。

// webGateSteps 是 Web CD version job 裡決定要不要部署網站的步驟。
type webGateSteps struct {
	// version 是讀出版號並檢查 tag 是否存在的步驟。
	version stepView
	// content 是比對部署內容和 main 是否相同的步驟。
	content stepView
	// report 是版號已發布而略過時，說明網站有沒有變更的步驟。
	report stepView
	// warn 是版號已發布而略過時，列出還沒部署的檔案的步驟。
	warn stepView
}

// loadWebGateSteps 從 web-cd.yml 的 version job 取出 webGateSteps 的四個步驟；找不到時讓測試立刻失敗。
func loadWebGateSteps(t *testing.T) webGateSteps {
	t.Helper()
	_, steps := loadWebCD(t)
	version := steps[webCDVersionJob]
	return webGateSteps{
		version: mustStepByID(t, version, webCDVersionJob, webCDVersionStepID),
		content: mustStepByName(t, version, webCDVersionJob, backendVerifyContentStepName),
		report:  mustStepByName(t, version, webCDVersionJob, backendReportStepName),
		warn:    mustStepByName(t, version, webCDVersionJob, backendWarnContentStepName),
	}
}

// runWebVersionStep 在 f 的 clone 裡執行版號步驟，被檢查的 commit 是 headSHA；步驟必須成功，而且沒有任何 workflow 命令。回傳步驟寫出的輸出。
func runWebVersionStep(t *testing.T, f *repoFixture, step stepView, headSHA string) map[string]string {
	t.Helper()
	result, outputs := f.runWithOutput(step, buildVersionStepEnv(headSHA, contentWeb, webTagPrefix, "skip"))
	requireExitCode(t, result, 0)
	requireNoWorkflowCommands(t, result)
	return outputs
}

// spectra-scenario: delivery-pipelines / Release a new web version
// spectra-scenario: delivery-pipelines / Release a new web version / Web 1.8.2 after web-v1.8.1
// TestWebReleaseGateAcceptsNewVersion 涵蓋 Example Web 1.8.2 after web-v1.8.1：
// web-v1.8.1 已存在，被檢查的 commit 宣告 1.8.2；版號步驟輸出 skip=false、version=1.8.2 與 tag=web-v1.8.2，內容步驟通過，
// 所以 pages job 會部署網站，release job 以這兩個輸出建立 tag 與 Release。
func TestWebReleaseGateAcceptsNewVersion(t *testing.T) {
	tools := requireScriptTools(t)
	gate := loadWebGateSteps(t)

	f, released := contentWeb.newRepo(t, tools, "1.8.1")
	f.tag(webTagPrefix+"1.8.1", released)
	checked := contentWeb.bump(f, "1.8.2")
	f.cloneAt(checked)

	outputs := runWebVersionStep(t, f, gate.version, checked)
	for name, want := range map[string]string{"skip": "false", "version": "1.8.2", "tag": webTagPrefix + "1.8.2"} {
		  if outputs[name] != want {
			t.Errorf("版號步驟的輸出 %s 必須是 %q，實際是 %q", name, want, outputs[name])
		}
	}
	result := f.run(gate.content, contentVerifyEnv(outputs[mainSnapshotOutputName], contentWeb.deployContent))
	requireExitCode(t, result, 0)
	requireOnePlainLine(t, result)
}

// spectra-scenario: delivery-pipelines / Keep the released site when the web version is unchanged
// spectra-scenario: delivery-pipelines / Keep the released site when the web version is unchanged / A page change without a bump after web-v1.8.2
// spectra-scenario: delivery-pipelines / Warn when a released version's deployed content changed
// spectra-scenario: delivery-pipelines / Warn when a released version's deployed content changed / A page change without a bump after web-v1.8.2
// TestWebReleaseGateSkipsReleasedVersion 涵蓋兩個 Example A page change without a bump after web-v1.8.2：
// web-v1.8.2 已存在，被檢查的 commit 維持 1.8.2 並改了 apps/web/src/App.tsx；版號步驟成功並輸出 skip=true，所以網站不會部署，也不會建立 tag；
// 略過說明寫出 apps/web 有 1 個 commit 的變更，提醒步驟以一則 warning 指出 web-v1.8.2 並列出 apps/web/src/App.tsx。
func TestWebReleaseGateSkipsReleasedVersion(t *testing.T) {
	tools := requireScriptTools(t)
	gate := loadWebGateSteps(t)

	// tag 是這個情境裡發布 1.8.2 時建立的 release tag
	const tag = webTagPrefix + "1.8.2"
	f, result := runWarnAfterRelease(t, tools, gate.warn, contentWeb, tag, "1.8.2", map[string]string{mainSnapshotWebSourceFile: contentChangedContent})
	requireWarnsAbout(t, result, tag, []string{mainSnapshotWebSourceFile})

	outputs := runWebVersionStep(t, f, gate.version, f.git(f.clone, "rev-parse", "HEAD"))
	if outputs["skip"] != "true" {
		t.Errorf("版號已有 tag 時版號步驟的輸出 skip 必須是 true，實際是 %q", outputs["skip"])
	}
	report := f.run(gate.report, map[string]string{"TAG": tag, "SKIP_NOTICE_PATHS": webCDLiteralEnv["SKIP_NOTICE_PATHS"]})
	requireExitCode(t, report, 0)
	requireSkipReport(t, report, tag, inputLines(webCDLiteralEnv["SKIP_NOTICE_PATHS"]), map[string]int{"apps/web": 1})
	if tags := f.git(f.clone, "tag", "--list"); tags != tag {
		t.Errorf("略過時不能建立任何 tag，clone 裡應該只有 %q，實際是 %q", tag, tags)
	}
}

// spectra-scenario: delivery-pipelines / Do not deploy content that main has replaced under the same version
// spectra-scenario: delivery-pipelines / Do not deploy content that main has replaced under the same version / A page fix merged before the web release
// TestWebReleaseGateFailsWhenMainReplacedPage 涵蓋 Example A page fix merged before the web release：
// commit A 把 Web 版號改成 1.8.2，commit B 維持 1.8.2 並改了 apps/web/src/App.tsx (同時改了一個測試檔)，兩者都在 main，沒有 web-v1.8.2 tag；
// 對 A 執行時版號步驟輸出 skip=false，內容步驟失敗並只列出 apps/web/src/App.tsx，所以網站不會建置，也不會建立 tag。
func TestWebReleaseGateFailsWhenMainReplacedPage(t *testing.T) {
	tools := requireScriptTools(t)
	gate := loadWebGateSteps(t)

	f, _ := contentWeb.newRepo(t, tools, "1.8.1")
	checked := contentWeb.bump(f, "1.8.2")
	f.commit("B: change App.tsx under the same version", map[string]string{
		mainSnapshotWebSourceFile:                contentChangedContent,
		"apps/web/src/__tests__/routes.test.tsx": contentChangedContent,
	})
	f.cloneAt(checked)

	outputs := runWebVersionStep(t, f, gate.version, checked)
	if outputs["skip"] != "false" {
		t.Fatalf("版號還沒有 tag 時版號步驟的輸出 skip 必須是 false，實際是 %q", outputs["skip"])
	}
	requireContentMismatch(t, f.run(gate.content, contentVerifyEnv(outputs[mainSnapshotOutputName], contentWeb.deployContent)), []string{mainSnapshotWebSourceFile})
	if tags := f.git(f.clone, "tag", "--list"); tags != "" {
		t.Errorf("版號與內容步驟不能建立任何 tag，實際有 %q", tags)
	}
}
