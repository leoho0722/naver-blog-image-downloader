package workflows

import (
	"path/filepath"
	"strings"
	"testing"
)

// 這個檔案的測試實際串起每個部署關卡的「版號步驟」與「內容步驟」(腳本直接取自 deploy-component.yml 與 web-cd.yml，不另寫一份)，
// 把版號步驟寫進 GITHUB_OUTPUT 的 main_sha 傳給內容步驟的 MAIN_SHA，並在兩步之間讓遠端的 main 前進，確認兩步永遠對同一個 main 快照判斷：
//   - 平台只改版號檔：build 的內容步驟仍對版號步驟記下的快照比對而通過；deploy 的版號步驟重新取得 main 後，因版號不符而失敗；
//   - 後端改用新版號又改了部署內容：build 的內容步驟對快照比對而通過 (不會輸出「同一個版號已有較新的部署內容」)；deploy 的版號步驟重新取得 main 後，因版號不符而失敗；
//   - Web 改用新版號又改了部署內容：web-cd.yml version job 的內容步驟對快照比對而通過 (release 的行為由既有的 release 測試涵蓋)；
//   - 內容步驟沒有收到合法的 MAIN_SHA：三個關卡 (build、deploy、Web version) 都以結束碼 1 與一行 ::error:: 失敗，不退回 origin/main。
//
// 斷言的對象是結束碼、GITHUB_OUTPUT 的輸出值與 GitHub 會解析的 workflow 命令 (::error::) 的行數，不比對整句中文措辭。
// 依賴與隔離同 skip_steps_behavior_test.go：需要 bash 與 git，只在 t.TempDir() 底下以本機路徑 fetch。

const (
	// mainSnapshotOutputName 是版號步驟寫進 GITHUB_OUTPUT 的 main 快照輸出名稱。
	mainSnapshotOutputName = "main_sha"
	// mainSnapshotWebSourceFile 是 Web 的原始碼檔案，在 Web 的部署內容裡。
	mainSnapshotWebSourceFile = "apps/web/src/App.tsx"
)

// contentWeb 是 Web CD 的行為測試資料 (整個 apps/web 扣掉測試、說明與範例環境檔，版號檔是 apps/web/package.json)。
var contentWeb = contentLine{
	name:          "web",
	deployContent: webCDDeployContentPaths,
	versionFile:   webCDVersionFile,
	versionFormat: "package-json",
	renderVersion: renderPackageJSONVersion,
	files: contentFiles(
		mainSnapshotWebSourceFile,
		"apps/web/src/__tests__/App.test.tsx",
		"apps/web/CLAUDE.md",
		"apps/web/.env.example",
	),
}

// renderPackageJSONVersion 把版號寫成 apps/web/package.json 的內容：頂層、縮排兩個空白的雙引號 version。
func renderPackageJSONVersion(version string) string {
	return "{\n  \"name\": \"web\",\n  \"version\": \"" + version + "\",\n  \"private\": true\n}\n"
}

// buildVersionStepEnv 組出 deploy-component.yml build job 與 web-cd.yml version job 的版號步驟 (Extract version and check release tag) 需要的 env，
// 鍵和 workflow 步驟宣告的剛好相同。
func buildVersionStepEnv(headSHA string, line contentLine, tagPrefix, onTagExists string) map[string]string {
	return map[string]string{
		"HEAD_SHA":       headSHA,
		"VERSION_FILE":   line.versionFile,
		"VERSION_FORMAT": line.versionFormat,
		"TAG_PREFIX":     tagPrefix,
		"ON_TAG_EXISTS":  onTagExists,
	}
}

// deployVersionStepEnv 組出 deploy-component.yml deploy job 的版號步驟 (Verify version is still declared on main) 需要的 env，
// 鍵和 workflow 步驟宣告的剛好相同。
func deployVersionStepEnv(version string, line contentLine) map[string]string {
	return map[string]string{
		"VERSION":        version,
		"VERSION_FILE":   line.versionFile,
		"VERSION_FORMAT": line.versionFormat,
	}
}

// spectra-scenario: delivery-pipelines / Keep the gate on its snapshot when main bumps only the version file
// spectra-scenario: delivery-pipelines / Keep the gate on its snapshot when main bumps only the version file / A platform bump during the build of platform 1.0.1
// TestMainSnapshotKeepsSnapshotWhenMainBumpsOnlyVersionFile 驗證兩步之間 main 只改版號檔的行為 (Example A platform bump during the build of platform 1.0.1)：
//   - commit A 宣告平台版號 1.0.1，沒有 platform-v1.0.1 tag，build 的版號步驟取得 main (位於 A) 並寫出 main_sha=A；
//   - 兩步之間 commit C 只把 infra/platform/VERSION 改成 1.0.2 合併進遠端 main；
//   - build 的內容步驟以版號步驟輸出的 main_sha 比對 A，通過 (結束碼 0、一行一般文字)；
//   - deploy 的版號步驟重新取得 main (看到 1.0.2) 並因版號不符失敗 (結束碼 1、剛好一行 ::error::，寫出 1.0.1 與 1.0.2，沒有寫出 main_sha)。
func TestMainSnapshotKeepsSnapshotWhenMainBumpsOnlyVersionFile(t *testing.T) {
	tools := requireScriptTools(t)
	_, steps := loadBackendCD(t)
	buildVersion := mustStepByID(t, steps["build"], "build", "version")
	buildContent := mustStepByName(t, steps["build"], "build", backendVerifyContentStepName)
	deployVersion := mustStepByID(t, steps["deploy"], "deploy", "version")

	f, _ := contentPlatform.newRepo(t, tools, "1.0.0")
	a := contentPlatform.bump(f, "1.0.1")
	f.cloneAt(a)

	// build 的版號步驟：取得 main (位於 A) 並記下 main_sha
	versionResult, versionOutputs := f.runWithOutput(buildVersion, buildVersionStepEnv(a, contentPlatform, platformTagPrefix, "skip"))
	requireExitCode(t, versionResult, 0)
	requireNoWorkflowCommands(t, versionResult)
	if versionOutputs["skip"] != "false" || versionOutputs["version"] != "1.0.1" {
		t.Fatalf("build 版號步驟必須輸出 skip=false 與 version=1.0.1，實際輸出：%v", versionOutputs)
	}
	if versionOutputs[mainSnapshotOutputName] != a {
		t.Fatalf("build 版號步驟必須記下當下 main 的 SHA %s，實際是 %q", a, versionOutputs[mainSnapshotOutputName])
	}

	// 兩步之間遠端 main 前進：commit C 只改版號檔成 1.0.2
	contentPlatform.bump(f, "1.0.2")

	// build 的內容步驟：使用版號步驟輸出的 main_sha，不重新 fetch，比對 A 通過
	contentResult := f.run(buildContent, contentVerifyEnv(versionOutputs[mainSnapshotOutputName], contentPlatform.deployContent))
	requireExitCode(t, contentResult, 0)
	requireOnePlainLine(t, contentResult)

	// deploy 的版號步驟：重新取得 main，看到 1.0.2 與這次部署的 1.0.1 不符而失敗
	deployResult, deployOutputs := f.runWithOutput(deployVersion, deployVersionStepEnv(versionOutputs["version"], contentPlatform))
	requireExitCode(t, deployResult, 1)
	requireOutputLines(t, deployResult, contentErrorCommand)
	requireContains(t, deployResult.Stdout[0], "deploy 版號步驟的錯誤", "1.0.1", "1.0.2")
	if got := deployOutputs[mainSnapshotOutputName]; got != "" {
		t.Errorf("deploy 版號步驟失敗時不能輸出 %s，實際是 %q", mainSnapshotOutputName, got)
	}
	if tags := f.git(f.clone, "tag", "--list"); tags != "" {
		t.Errorf("版號與內容步驟不能建立任何 tag，實際有 %q", tags)
	}
}

// spectra-scenario: delivery-pipelines / Report the newer version instead of replaced content
// spectra-scenario: delivery-pipelines / Report the newer version instead of replaced content / A backend bump to 2.1.9 during the build of 2.1.8
// TestMainSnapshotReportsNewerVersionInsteadOfReplacedContent 驗證兩步之間 main 改用新版號又改了部署內容的行為 (Example A backend bump to 2.1.9 during the build of 2.1.8)：
//   - commit A 宣告後端版號 2.1.8，沒有 backend-v2.1.8 tag，build 的版號步驟取得 main (位於 A) 並寫出 main_sha=A；
//   - 兩步之間 commit C 把版號改成 2.1.9 又改了 apps/backend/src/app.py 合併進遠端 main；
//   - build 的內容步驟以版號步驟輸出的 main_sha 比對 A，通過 (不會以「同一個版號已有較新的部署內容」失敗)；
//   - deploy 的版號步驟重新取得 main (看到 2.1.9) 並因版號不符失敗 (結束碼 1、剛好一行 ::error::，寫出 2.1.8 與 2.1.9，沒有寫出 main_sha)。
func TestMainSnapshotReportsNewerVersionInsteadOfReplacedContent(t *testing.T) {
	tools := requireScriptTools(t)
	_, steps := loadBackendCD(t)
	buildVersion := mustStepByID(t, steps["build"], "build", "version")
	buildContent := mustStepByName(t, steps["build"], "build", backendVerifyContentStepName)
	deployVersion := mustStepByID(t, steps["deploy"], "deploy", "version")

	f, _ := contentBackend.newRepo(t, tools, "2.1.7")
	a := contentBackend.bump(f, "2.1.8")
	f.cloneAt(a)

	// build 的版號步驟：取得 main (位於 A) 並記下 main_sha
	versionResult, versionOutputs := f.runWithOutput(buildVersion, buildVersionStepEnv(a, contentBackend, "backend-v", "skip"))
	requireExitCode(t, versionResult, 0)
	requireNoWorkflowCommands(t, versionResult)
	if versionOutputs["skip"] != "false" || versionOutputs["version"] != "2.1.8" {
		t.Fatalf("build 版號步驟必須輸出 skip=false 與 version=2.1.8，實際輸出：%v", versionOutputs)
	}
	if versionOutputs[mainSnapshotOutputName] != a {
		t.Fatalf("build 版號步驟必須記下當下 main 的 SHA %s，實際是 %q", a, versionOutputs[mainSnapshotOutputName])
	}

	// 兩步之間遠端 main 前進：commit C 改用 2.1.9 又改了 apps/backend/src/app.py
	f.commit("C: bump backend to 2.1.9 and change app.py", map[string]string{
		contentBackend.versionFile: contentBackend.renderVersion("2.1.9"),
		contentBackendSourceFile:   contentChangedContent,
	})

	// build 的內容步驟：使用版號步驟輸出的 main_sha，不重新 fetch，比對 A 通過
	contentResult := f.run(buildContent, contentVerifyEnv(versionOutputs[mainSnapshotOutputName], contentBackend.deployContent))
	requireExitCode(t, contentResult, 0)
	requireOnePlainLine(t, contentResult)

	// deploy 的版號步驟：重新取得 main，看到 2.1.9 與這次部署的 2.1.8 不符而失敗
	deployResult, deployOutputs := f.runWithOutput(deployVersion, deployVersionStepEnv(versionOutputs["version"], contentBackend))
	requireExitCode(t, deployResult, 1)
	requireOutputLines(t, deployResult, contentErrorCommand)
	requireContains(t, deployResult.Stdout[0], "deploy 版號步驟的錯誤", "2.1.8", "2.1.9")
	if got := deployOutputs[mainSnapshotOutputName]; got != "" {
		t.Errorf("deploy 版號步驟失敗時不能輸出 %s，實際是 %q", mainSnapshotOutputName, got)
	}
	if tags := f.git(f.clone, "tag", "--list"); tags != "" {
		t.Errorf("版號與內容步驟不能建立任何 tag，實際有 %q", tags)
	}
}

// spectra-scenario: delivery-pipelines / Keep the Web version job on its snapshot when main moves to a newer version
// spectra-scenario: delivery-pipelines / Keep the Web version job on its snapshot when main moves to a newer version / A web bump to 1.8.3 during the version job of 1.8.2
// TestMainSnapshotKeepsWebVersionJobOnSnapshot 驗證 Web CD version job 兩步之間 main 改用新版號又改了部署內容的行為 (Example A web bump to 1.8.3 during the version job of 1.8.2)：
//   - commit A 宣告 Web 版號 1.8.2，沒有 web-v1.8.2 tag，web-cd.yml version job 的版號步驟取得 main (位於 A) 並寫出 main_sha=A；
//   - 兩步之間 commit C 把 apps/web/package.json 改成 1.8.3 又改了 apps/web/src/App.tsx 合併進遠端 main；
//   - web-cd.yml version job 的內容步驟以版號步驟輸出的 main_sha 比對 A，通過 (結束碼 0、一行一般文字)；
//     後續 release job 看到新版號且與部署同一次執行時替 1.8.2 發版的行為，由既有的 release 測試涵蓋。
func TestMainSnapshotKeepsWebVersionJobOnSnapshot(t *testing.T) {
	tools := requireScriptTools(t)
	_, webSteps := loadWebCD(t)
	webVersion := mustStepByID(t, webSteps[webCDVersionJob], webCDVersionJob, webCDVersionStepID)
	webContent := mustStepByName(t, webSteps[webCDVersionJob], webCDVersionJob, backendVerifyContentStepName)

	f, _ := contentWeb.newRepo(t, tools, "1.8.1")
	a := contentWeb.bump(f, "1.8.2")
	f.cloneAt(a)

	// web-cd.yml version job 的版號步驟：取得 main (位於 A) 並記下 main_sha
	versionResult, versionOutputs := f.runWithOutput(webVersion, buildVersionStepEnv(a, contentWeb, webTagPrefix, "skip"))
	requireExitCode(t, versionResult, 0)
	requireNoWorkflowCommands(t, versionResult)
	if versionOutputs["skip"] != "false" || versionOutputs["version"] != "1.8.2" {
		t.Fatalf("Web 版號步驟必須輸出 skip=false 與 version=1.8.2，實際輸出：%v", versionOutputs)
	}
	if versionOutputs[mainSnapshotOutputName] != a {
		t.Fatalf("Web 版號步驟必須記下當下 main 的 SHA %s，實際是 %q", a, versionOutputs[mainSnapshotOutputName])
	}

	// 兩步之間遠端 main 前進：commit C 改用 1.8.3 又改了 apps/web/src/App.tsx
	f.commit("C: bump web to 1.8.3 and change App.tsx", map[string]string{
		contentWeb.versionFile:    contentWeb.renderVersion("1.8.3"),
		mainSnapshotWebSourceFile: contentChangedContent,
	})

	// web-cd.yml version job 的內容步驟：使用版號步驟輸出的 main_sha，不重新 fetch，比對 A 通過
	contentResult := f.run(webContent, contentVerifyEnv(versionOutputs[mainSnapshotOutputName], contentWeb.deployContent))
	requireExitCode(t, contentResult, 0)
	requireOnePlainLine(t, contentResult)
	if tags := f.git(f.clone, "tag", "--list"); tags != "" {
		t.Errorf("Web 版號與內容步驟不能建立任何 tag，實際有 %q", tags)
	}
}

// spectra-scenario: delivery-pipelines / Fail the content check without a recorded commit
// TestMainSnapshotFailsContentCheckWithoutRecordedCommit 確認三個部署關卡 (deploy-component.yml 的 build、deploy，以及 web-cd.yml 的 version)
// 的內容步驟在沒有收到 MAIN_SHA，或收到的值不是完整 40 碼小寫十六進位 commit SHA 時，都以結束碼 1 與剛好一行 ::error:: 失敗，不退回 origin/main。
func TestMainSnapshotFailsContentCheckWithoutRecordedCommit(t *testing.T) {
	tools := requireScriptTools(t)
	_, steps := loadBackendCD(t)
	_, webSteps := loadWebCD(t)

	// gates 是三個部署關卡的內容步驟與對應的發版線
	gates := []struct {
		// name 是子測試名稱。
		name string
		// step 是內容比對步驟。
		step stepView
		// line 是這條關卡使用的發版線。
		line contentLine
	}{
		{"build", mustStepByName(t, steps["build"], "build", backendVerifyContentStepName), contentBackend},
		{"deploy", mustStepByName(t, steps["deploy"], "deploy", backendVerifyContentAgainStepName), contentBackend},
		{"web_version", mustStepByName(t, webSteps[webCDVersionJob], webCDVersionJob, backendVerifyContentStepName), contentWeb},
	}

	for _, gate := range gates {
		t.Run(gate.name, func(t *testing.T) {
			f, a := gate.line.newRepo(t, tools, "1.0.0")
			f.cloneAt(a)

			// cases 是幾種缺少或格式不符的 MAIN_SHA
			cases := []struct {
				// name 是子測試名稱。
				name string
				// value 是傳進 MAIN_SHA 的值。
				value string
			}{
				{"empty", ""},
				{"short_sha", a[:12]},
				{"uppercase_sha", strings.ToUpper(a)},
				{"ref_name", "origin/main"},
			}
			for _, c := range cases {
				t.Run(c.name, func(t *testing.T) {
					result := f.run(gate.step, contentVerifyEnv(c.value, gate.line.deployContent))
					requireExitCode(t, result, 1)
					requireOutputLines(t, result, contentErrorCommand)
					if tags := f.git(f.clone, "tag", "--list"); tags != "" {
						t.Errorf("內容步驟失敗時不能建立任何 tag，實際有 %q", tags)
					}
				})
			}
		})
	}
}

// TestMainSnapshotVersionStepOutputsMainSHAWhenSkipped 確認版號已發布而略過 (skip=true) 時，
// build job 與 Web CD version job 的版號步驟仍輸出 main_sha (當下 main 的完整 SHA)。
func TestMainSnapshotVersionStepOutputsMainSHAWhenSkipped(t *testing.T) {
	tools := requireScriptTools(t)
	_, steps := loadBackendCD(t)
	_, webSteps := loadWebCD(t)

	cases := []struct {
		// name 是子測試名稱。
		name string
		// step 是版號步驟。
		step stepView
		// line 是使用的發版線。
		line contentLine
		// tagPrefix 是 tag 前綴。
		tagPrefix string
	}{
		{"build", mustStepByID(t, steps["build"], "build", "version"), contentPlatform, platformTagPrefix},
		{"web_version", mustStepByID(t, webSteps[webCDVersionJob], webCDVersionJob, webCDVersionStepID), contentWeb, webTagPrefix},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, a := c.line.newRepo(t, tools, "1.0.0")
			f.tag(c.tagPrefix+"1.0.0", a)
			f.cloneAt(a)

			result, outputs := f.runWithOutput(c.step, buildVersionStepEnv(a, c.line, c.tagPrefix, "skip"))
			requireExitCode(t, result, 0)
			requireNoWorkflowCommands(t, result)
			if outputs["skip"] != "true" {
				t.Fatalf("tag 已存在且 on_tag_exists 是 skip 時必須輸出 skip=true，實際輸出：%v", outputs)
			}
			if outputs[mainSnapshotOutputName] != a {
				t.Errorf("略過時版號步驟仍必須輸出 %s=%s，實際是 %q", mainSnapshotOutputName, a, outputs[mainSnapshotOutputName])
			}
		})
	}
}

// spectra-scenario: delivery-pipelines / Check the content again before deploying
// TestMainSnapshotDeployGateChecksContentAgainBeforeDeploying 端對端驗證 deploy job 在取得 AWS 憑證前的複查：
//   - build 通過時 main 指向 A (後端 2.1.8)，build 的版號步驟與內容步驟都通過；
//   - 在 deploy 重新取得 main 之前，同一個版號 (2.1.8) 但改了 infra/photo-resources.yaml 的 commit B 合併進遠端 main；
//   - deploy job 真正的版號步驟 (Verify version is still declared on main) 重新取得 main，看到版號仍是 2.1.8 而通過並輸出 main_sha=B；
//   - deploy job 的內容步驟 (Verify deployed content still matches main) 接下這個 main_sha=B 比對 A，失敗並列出 infra/photo-resources.yaml，不建立任何 tag。
func TestMainSnapshotDeployGateChecksContentAgainBeforeDeploying(t *testing.T) {
	tools := requireScriptTools(t)
	_, steps := loadBackendCD(t)
	buildVersion := mustStepByID(t, steps["build"], "build", "version")
	buildContent := mustStepByName(t, steps["build"], "build", backendVerifyContentStepName)
	deployVersion := mustStepByID(t, steps["deploy"], "deploy", "version")
	deployContent := mustStepByName(t, steps["deploy"], "deploy", backendVerifyContentAgainStepName)

	f, _ := contentBackend.newRepo(t, tools, "2.1.7")
	a := contentBackend.bump(f, "2.1.8")
	f.cloneAt(a)

	// build 關卡：main 指向 A，版號與內容都通過
	buildVersionResult, buildVersionOutputs := f.runWithOutput(buildVersion, buildVersionStepEnv(a, contentBackend, "backend-v", "skip"))
	requireExitCode(t, buildVersionResult, 0)
	requireNoWorkflowCommands(t, buildVersionResult)
	if buildVersionOutputs["skip"] != "false" || buildVersionOutputs["version"] != "2.1.8" || buildVersionOutputs[mainSnapshotOutputName] != a {
		t.Fatalf("build 版號步驟必須輸出 skip=false、version=2.1.8 與 main_sha=%s，實際輸出：%v", a, buildVersionOutputs)
	}
	buildContentResult := f.run(buildContent, contentVerifyEnv(buildVersionOutputs[mainSnapshotOutputName], contentBackend.deployContent))
	requireExitCode(t, buildContentResult, 0)
	requireOnePlainLine(t, buildContentResult)

	// deploy 重新取得 main 之前：同版號、改了模板的 commit B 合併進遠端 main
	b := f.commit("B: fix photo-resources template under 2.1.8", map[string]string{
		"infra/photo-resources.yaml": contentChangedContent,
	})

	// deploy 版號步驟重新取得 main (看到 B，仍是 2.1.8) 並輸出 main_sha=B，再交給 deploy 內容步驟比對失敗
	deployVersionResult, deployVersionOutputs := f.runWithOutput(deployVersion, deployVersionStepEnv(buildVersionOutputs["version"], contentBackend))
	requireExitCode(t, deployVersionResult, 0)
	requireOnePlainLine(t, deployVersionResult)
	if deployVersionOutputs[mainSnapshotOutputName] != b {
		t.Fatalf("deploy 版號步驟重新取得 main 後必須輸出新的 %s=%s，實際是 %q", mainSnapshotOutputName, b, deployVersionOutputs[mainSnapshotOutputName])
	}
	deployContentResult := f.run(deployContent, contentVerifyEnv(deployVersionOutputs[mainSnapshotOutputName], contentBackend.deployContent))
	requireContentMismatch(t, deployContentResult, []string{"infra/photo-resources.yaml"})
	if tags := f.git(f.clone, "tag", "--list"); tags != "" {
		t.Errorf("deploy 複查失敗時不能建立任何 tag，實際有 %q", tags)
	}
}

// TestMainSnapshotVersionStepFailsWhenFetchFails 確認三個版號步驟 (deploy-component.yml 的 build、deploy 與 web-cd.yml 的 version)
// 在連不到 origin、無法取得最新 main 時都必須失敗 (結束碼非 0)，而且不能寫出 main_sha 放行後續部署。
func TestMainSnapshotVersionStepFailsWhenFetchFails(t *testing.T) {
	tools := requireScriptTools(t)
	_, steps := loadBackendCD(t)
	_, webSteps := loadWebCD(t)

	// cases 是三個負責取得 main 的版號步驟與各自的執行設定
	cases := []struct {
		// name 是子測試名稱。
		name string
		// step 是版號步驟。
		step stepView
		// line 是使用的發版線。
		line contentLine
		// makeEnv 依被檢查的 commit SHA 與版號組出這個步驟需要的 env。
		makeEnv func(headSHA, version string) map[string]string
	}{
		{
			name: "build",
			step: mustStepByID(t, steps["build"], "build", "version"),
			line: contentBackend,
			makeEnv: func(headSHA, _ string) map[string]string {
				return buildVersionStepEnv(headSHA, contentBackend, "backend-v", "skip")
			},
		},
		{
			name: "deploy",
			step: mustStepByID(t, steps["deploy"], "deploy", "version"),
			line: contentBackend,
			makeEnv: func(_, version string) map[string]string {
				return deployVersionStepEnv(version, contentBackend)
			},
		},
		{
			name: "web_version",
			step: mustStepByID(t, webSteps[webCDVersionJob], webCDVersionJob, webCDVersionStepID),
			line: contentWeb,
			makeEnv: func(headSHA, _ string) map[string]string {
				return buildVersionStepEnv(headSHA, contentWeb, webTagPrefix, "skip")
			},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, a := c.line.newRepo(t, tools, "2.1.8")
			f.cloneAt(a)
			f.git(f.clone, "remote", "set-url", "origin", filepath.Join(f.root, "no-such-origin"))

			result, outputs := f.runWithOutput(c.step, c.makeEnv(a, "2.1.8"))
			if result.ExitCode == 0 {
				t.Fatalf("連不到 origin、無法取得 main 時步驟必須失敗 (結束碼不是 0)，實際卻以結束碼 0 結束：%v", result)
			}
			if got := outputs[mainSnapshotOutputName]; got != "" {
				t.Errorf("取得 main 失敗時不能輸出 %s，實際是 %q", mainSnapshotOutputName, got)
			}
			if tags := f.git(f.clone, "tag", "--list"); tags != "" {
				t.Errorf("取得 main 失敗時不能建立任何 tag，實際有 %q", tags)
			}
		})
	}
}
