package workflows

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// 這個檔案的測試會真的執行 deploy-component.yml 與 release-component.yml 裡四個「部署內容」步驟的 run 腳本：
//   - build job 的 Verify deployed content matches main：要部署時，部署內容必須等於 origin/main，不同就失敗 (不建置、不推送映像)；
//   - deploy job 的 Verify deployed content still matches main：取得 AWS 憑證之前再比對一次，兩份 run 腳本逐字相同 (由 TestDeployComponentWorkflowContentChecksAreIdentical 檢查)，
//     所以這裡每一種行為都對兩個步驟各跑一次；
//   - build job 的 Warn if deployed content changed since the release tag：版號已發布而略過時，tag 建在比這次 commit 舊的 commit 上而且部署內容不同，才輸出 warning；
//     tag 已經建在比這次 commit 新的 commit 上時只輸出一般文字，兩個 commit 分岔或比對指令本身失敗時輸出「無法比對」的 warning (比對失敗不能被當成「已包含」)，一律以 0 結束；
//   - release-component.yml (共用的發版流程，由 deploy-component.yml 的 release job 呼叫) 的 Verify deployed content still matches main before release：stack 更新之後、建立 tag 之前，重新取得 origin/main 再判斷：
//     沒有部署內容的路徑、取不到 origin/main 或讀不到它宣告的版號就失敗 (可重跑)；main 宣告的版號和這次部署的版號不同時，看 release 和 deploy 是不是同一次執行：
//     同一次執行 (RUN_ATTEMPT 等於 DEPLOY_RUN_ATTEMPT)，代表 main 已改用新的版號，照常放行 (一行一般文字，以 0 結束，不比對內容)；
//     只重跑了 release (兩個次數不同)，上一次部署之後同一個版號可能已由較新的 commit 部署過，改比對「main 上仍宣告這個版號的最後一個 commit」和這次 commit 的部署內容，不同就失敗；
//     版號相同才比對部署內容，不同就失敗 (不建立 tag 與 Release，不要重跑)，比對指令失敗也失敗；
//     這份腳本的錯誤訊息和上面兩個比對步驟不同 (stack 已經更新)，所以不要求逐字相同。
//
// 為什麼要執行：同資料夾的看守測試讀的是腳本的「文字」，看不出比對的結果實際怎麼走。
// 比對結果被忽略 (例如 || true)、沒有自己重新取得 origin/main、比對了錯的 commit、pathspec 的排除沒有生效，文字檢查都看不出來，
// 這些步驟要輸出什麼完全由比對結果決定，所以改成在臨時 git repo 裡真的跑一次，檢查結束碼、::error::／::warning:: 的行數與列出的檔案。
//
// 做法 (沿用 skip_steps_behavior_test.go 的工具：newRepoFixture、commit、tag、cloneAt、run、requireOutputLines，不重複造輪子)：
//   - 依步驟名稱從 reusable workflow (build 與 deploy 的步驟在 deploy-component.yml，release 的步驟在 release-component.yml) 取出三個步驟，在臨時 repo 的 clone (只有 origin/* 遠端分支與 tag，沒有本機分支，HEAD 是 detached) 裡執行；
//   - 步驟 env 的鍵必須和 workflow 步驟宣告的剛好相同 (見 repoFixture.run)：build 與 deploy 的比對步驟只有 DEPLOY_CONTENT_PATHS (部署內容，多行，每行一個 git pathspec)，
//     略過時的提醒步驟多一個 TAG (已經發布的 tag)，release 的比對步驟多五個：VERSION (這次部署的版號)、VERSION_FILE 與 VERSION_FORMAT (版號檔的路徑與讀取方式)、RUN_ATTEMPT 與 DEPLOY_RUN_ATTEMPT (release 與 deploy 各自的執行次數)；
//   - 部署內容取自 design 的表格 (三條線各自的 *DeployContentPaths)，臨時 repo 的檔案也依各條發版線真實的路徑建立，
//     所以 :(exclude) 排除、* 萬用字元與資料夾的 pathspec 都是照真實設定比對。
//
// 斷言的對象是結束碼、GitHub 會解析的 workflow 命令 (::error::、::warning::) 的行數、列出的檔案與寫出的 tag 名稱，不比對整句措辭：
//   - 內容不同時：剛好一行 ::error:: (或 ::warning::)，接著逐行以一般文字列出不同的檔案，每行去掉前後空白後就是檔案路徑，不多也不少；
//   - 內容相同時：剛好一行一般文字，沒有任何 workflow 命令。
//
// 依賴與隔離同 skip_steps_behavior_test.go：需要 bash 與 git，找不到時以 t.Skip 寫出原因；所有指令都只在 t.TempDir() 底下執行，只用本機路徑 fetch (不連網)。

const (
	// contentPathsEnvName 是三個步驟共同的環境變數：部署內容，多行，每行一個 git pathspec。
	contentPathsEnvName = "DEPLOY_CONTENT_PATHS"
	// contentMainSHAEnvName 是 build 與 deploy 比對步驟的環境變數：版號步驟記下的 main commit SHA。
	contentMainSHAEnvName = "MAIN_SHA"
	// contentTagEnvName 是略過時的提醒步驟的環境變數：已經發布的 tag 名稱 (版號步驟的輸出)。
	contentTagEnvName = "TAG"
	// contentVersionEnvName 是 release 比對步驟的環境變數：這次部署的版號 (deploy job 的輸出 version)。
	contentVersionEnvName = "VERSION"
	// contentVersionFileEnvName 是 release 比對步驟的環境變數：版號檔的路徑 (呼叫端傳入的輸入 version_file)。
	contentVersionFileEnvName = "VERSION_FILE"
	// contentVersionFormatEnvName 是 release 比對步驟的環境變數：版號檔的讀取方式 (呼叫端傳入的輸入 version_format)。
	contentVersionFormatEnvName = "VERSION_FORMAT"
	// contentRunAttemptEnvName 是 release 比對步驟的環境變數：release job 這次是第幾次執行 (github.run_attempt)。
	contentRunAttemptEnvName = "RUN_ATTEMPT"
	// contentDeployRunAttemptEnvName 是 release 比對步驟的環境變數：deploy job 部署時是第幾次執行 (deploy job 的輸出 run_attempt)。
	contentDeployRunAttemptEnvName = "DEPLOY_RUN_ATTEMPT"
	// contentFirstAttempt 是「第一次執行」的次數：release 與 deploy 在同一次執行時，兩個次數都是它；只重跑 release 時，deploy 的次數仍是它。
	contentFirstAttempt = "1"
	// contentRerunAttempt 是「重跑」的次數：只重跑 release 時，release 的次數是它，和 deploy 的次數 (contentFirstAttempt) 不同。
	contentRerunAttempt = "2"
	// contentErrorCommand 是 error 命令的名稱：內容不同時比對步驟輸出的 ::error::，GitHub 會顯示成錯誤。
	contentErrorCommand = "error"
	// contentChangedContent 是「改過」的檔案內容：臨時 repo 的檔案原本都是 version 1，這個內容和它不同。
	contentChangedContent = "version 2\n"
	// contentBackendDockerignore 是 Python 映像的 .dockerignore：它決定 src 底下哪些檔案進入建置目錄，只改它也會改變映像內容，所以算部署內容。
	contentBackendDockerignore = "apps/backend/.dockerignore"
	// contentBackendDockerfileDockerignore 是 Python 映像的 Dockerfile.dockerignore：Docker 在兩者都存在時優先讀取它，目前不存在，新增時算部署內容的變更。
	contentBackendDockerfileDockerignore = "apps/backend/Dockerfile.dockerignore"
	// contentBackendSourceFile 是 Python 程式碼的一個檔案，在部署內容裡。
	contentBackendSourceFile = "apps/backend/src/app.py"
	// contentGoArticleFile 是 Go 程式的一個檔案，在部署內容裡 (不是測試檔、文件或 testdata)。
	contentGoArticleFile = "apps/backend-go/article.go"
	// contentGoArticleTestFile 是 Go 程式的測試檔，不在部署內容裡 (被 *_test.go 的排除行排除)。
	contentGoArticleTestFile = "apps/backend-go/article_test.go"
)

// contentLine 是一條發版線的行為測試資料。
type contentLine struct {
	// name 是子測試名稱。
	name string
	// deployContent 是這條發版線的部署內容 (design 的表格)，也就是步驟 env 的 DEPLOY_CONTENT_PATHS，每個元素是一個 git pathspec。
	deployContent []string
	// versionFile 是版號檔的路徑，newRepo 與 bump 會依版號寫出它。
	versionFile string
	// versionFormat 是版號檔的讀取方式 (呼叫端傳入的 version_format)，release 比對步驟以它決定怎麼讀 origin/main 的版號檔。
	versionFormat string
	// renderVersion 把版號寫成版號檔的完整內容。
	renderVersion func(version string) string
	// files 是 newRepo 建立的檔案 (路徑 -> 內容)：部署內容裡的檔案，加上幾個部署內容之外、容易被誤算進去的檔案 (測試、文件、測試環境的參數檔)。
	files map[string]string
}

// renderPlainVersion 把版號寫成純文字版號檔的內容：第一行就是版號 (Go 的 VERSION 與平台的 VERSION)。
func renderPlainVersion(version string) string {
	return version + "\n"
}

// renderPyprojectVersion 把版號寫成 pyproject.toml 的內容：[project] 區段裡雙引號的 version (Python 的版號檔)。
func renderPyprojectVersion(version string) string {
	return "[project]\nname = \"backend\"\nversion = \"" + version + "\"\n"
}

// contentFiles 把每個路徑都寫成「version 1」的內容，回傳路徑到內容的對照，用來建立臨時 repo 的第一個 commit。
func contentFiles(paths ...string) map[string]string {
	files := make(map[string]string, len(paths))
	for _, path := range paths {
		files[path] = "version 1\n"
	}
	return files
}

var (
	// contentBackend 是 Backend CD 的測試資料。部署內容之外的檔案有：Python 測試、後端的說明文件、測試環境的參數檔，以及一致性檢查 (infra/contract/shared)。
	contentBackend = contentLine{
		name:          "backend",
		deployContent: backendDeployContentPaths,
		versionFile:   "apps/backend/pyproject.toml",
		versionFormat: "pyproject",
		renderVersion: renderPyprojectVersion,
		files: contentFiles(
			"infra/photo-resources.yaml",
			"infra/params/prod-photo-resources.json",
			"apps/backend/Dockerfile",
			contentBackendDockerignore,
			"apps/backend/uv.lock",
			contentBackendSourceFile,
			"apps/backend/tests/test_workers.py",
			"apps/backend/README.md",
			"infra/params/test-photo-resources.json",
			"infra/contract/shared/helpers_test.go",
		),
	}
	// contentBackendGo 是 Backend Go CD 的測試資料。部署內容之外的檔案有：Go 測試檔、說明文件與 testdata 資料夾 (含更深一層的檔案，確認排除不只比對最上層)。
	contentBackendGo = contentLine{
		name:          "backend_go",
		deployContent: backendGoDeployContentPaths,
		versionFile:   "apps/backend-go/VERSION",
		versionFormat: backendGoVersionFormat,
		renderVersion: renderPlainVersion,
		files: contentFiles(
			"infra/ai-parser.yaml",
			"infra/params/prod-ai-parser.json",
			"apps/backend-go/Dockerfile",
			"apps/backend-go/main.go",
			"apps/backend-go/parser.go",
			"apps/backend-go/parser_test.go",
			contentGoArticleFile,
			contentGoArticleTestFile,
			"apps/backend-go/README.md",
			"apps/backend-go/testdata/sample.json",
		),
	}
	// contentPlatform 是 Platform CD 的測試資料 (沒有映像，部署內容只有兩個 stack 的模板與正式參數檔)。
	// 部署內容之外的檔案有：兩個測試環境的參數檔。
	contentPlatform = contentLine{
		name:          "platform",
		deployContent: platformDeployContentPaths,
		versionFile:   platformVersionFile,
		versionFormat: platformVersionFormat,
		renderVersion: renderPlainVersion,
		files: contentFiles(
			platformPhotoStorageTemplate,
			platformPhotoStorageParameterFile,
			platformAPIGatewayTemplate,
			platformAPIGatewayParameterFile,
			platformPhotoStorageTestParameterFile,
			platformAPIGatewayTestParameterFile,
		),
	}
)

// newRepo 建立臨時 repo 的第一個 commit：寫出 l.files 與依 version 寫出的版號檔，回傳 repo 與這個 commit 的 SHA。
func (l contentLine) newRepo(t *testing.T, tools scriptTools, version string) (*repoFixture, string) {
	t.Helper()
	f := newRepoFixture(t, tools)
	files := maps.Clone(l.files)
	files[l.versionFile] = l.renderVersion(version)
	return f, f.commit("release "+version, files)
}

// bump 在 f 的 main 再建立一個 commit，只把版號檔改成 version，回傳新 commit 的 SHA。
func (l contentLine) bump(f *repoFixture, version string) string {
	return f.commit("bump to "+version, map[string]string{l.versionFile: l.renderVersion(version)})
}

// contentPathsEnv 回傳只帶 DEPLOY_CONTENT_PATHS 的 env：每個 pathspec 一行 (沒有結尾的換行，和 GitHub 把多行輸出展開成環境變數的結果相同)。
func contentPathsEnv(paths []string) map[string]string {
	return map[string]string{contentPathsEnvName: strings.Join(paths, "\n")}
}

// contentVerifyEnv 回傳 build 與 deploy 比對步驟的 env：DEPLOY_CONTENT_PATHS 加上版號步驟記下的 main commit SHA (MAIN_SHA)。
func contentVerifyEnv(mainSHA string, paths []string) map[string]string {
	env := contentPathsEnv(paths)
	env[contentMainSHAEnvName] = mainSHA
	return env
}

// contentWarnEnv 回傳略過時的提醒步驟的 env：已經發布的 tag 加上 DEPLOY_CONTENT_PATHS。
func contentWarnEnv(tag string, paths []string) map[string]string {
	env := contentPathsEnv(paths)
	env[contentTagEnvName] = tag
	return env
}

// contentReleaseEnv 回傳 release 比對步驟的 env：DEPLOY_CONTENT_PATHS，加上這次部署的版號 (VERSION，也就是被檢查的 commit 宣告的版號)，
// 這條發版線的版號檔路徑 (VERSION_FILE) 和讀取方式 (VERSION_FORMAT)，以及 release 與 deploy 的執行次數 (RUN_ATTEMPT 與 DEPLOY_RUN_ATTEMPT)，鍵和 workflow 步驟宣告的剛好相同。
// 兩個執行次數都是第一次：release 和 deploy 在同一次執行，不是只重跑 release。
func contentReleaseEnv(line contentLine, version string, paths []string) map[string]string {
	env := contentPathsEnv(paths)
	env[contentVersionEnvName] = version
	env[contentVersionFileEnvName] = line.versionFile
	env[contentVersionFormatEnvName] = line.versionFormat
	env[contentRunAttemptEnvName] = contentFirstAttempt
	env[contentDeployRunAttemptEnvName] = contentFirstAttempt
	return env
}

// contentReleaseRerunEnv 回傳「只重跑 release」時 release 比對步驟的 env：和 contentReleaseEnv 相同，只有 release 的執行次數改成重跑的次數，deploy 仍是第一次部署的次數。
func contentReleaseRerunEnv(line contentLine, version string, paths []string) map[string]string {
	env := contentReleaseEnv(line, version, paths)
	env[contentRunAttemptEnvName] = contentRerunAttempt
	return env
}

// contentVerifyStep 是兩個比對步驟的其中一個。
type contentVerifyStep struct {
	// job 是步驟所在的 job，也是子測試名稱。
	job string
	// step 是步驟。
	step stepView
}

// loadContentVerifySteps 從 reusable workflow 取出兩個比對步驟：build job 的 Verify deployed content matches main，
// 與 deploy job 的 Verify deployed content still matches main；找不到時讓測試立刻失敗。
func loadContentVerifySteps(t *testing.T) []contentVerifyStep {
	t.Helper()
	_, steps := loadBackendCD(t)
	return []contentVerifyStep{
		{"build", mustStepByName(t, steps["build"], "build", backendVerifyContentStepName)},
		{"deploy", mustStepByName(t, steps["deploy"], "deploy", backendVerifyContentAgainStepName)},
	}
}

// loadContentWarnStep 從 reusable workflow 的 build job 取出略過時的提醒步驟 Warn if deployed content changed since the release tag；找不到時讓測試立刻失敗。
func loadContentWarnStep(t *testing.T) stepView {
	t.Helper()
	_, steps := loadBackendCD(t)
	return mustStepByName(t, steps["build"], "build", backendWarnContentStepName)
}

// loadContentReleaseVerifyStep 從共用的發版流程 release-component.yml 的 release job 取出建立 tag 之前的比對步驟 Verify deployed content still matches main before release；
// 找不到檔案或步驟時讓測試立刻失敗。這個步驟的 env 取自 release-component.yml 的輸入 (inputs.*)，鍵與搬移前相同，所以測試給定的環境變數不變。
func loadContentReleaseVerifyStep(t *testing.T) stepView {
	t.Helper()
	_, steps := loadReleaseComponent(t)
	return mustStepByName(t, steps, releaseComponentJob, backendVerifyContentBeforeReleaseStepName)
}

// requireExitCode 確認腳本以指定的結束碼結束；不是時讓測試立刻失敗 (結束碼不對時，後面對輸出的檢查沒有意義)。
func requireExitCode(t *testing.T, result scriptResult, want int) {
	t.Helper()
	if result.ExitCode != want {
		t.Fatalf("步驟必須以結束碼 %d 結束，實際：%v", want, result)
	}
}

// requireNoCommandLinesOnStderr 確認標準錯誤沒有任何以 :: 開頭的行：GitHub 對標準錯誤的每一行也會解析 workflow 命令，
// 這樣的行會多出一個沒被算進來的 error 或 warning (git 的錯誤訊息以 fatal: 開頭，不受影響)。
func requireNoCommandLinesOnStderr(t *testing.T, result scriptResult) {
	t.Helper()
	for i, line := range splitLines(result.Stderr) {
		if startsWithCommandKey(line) {
			t.Errorf("標準錯誤的第 %d 行以 %s 開頭，GitHub 一樣會把它解析成 workflow 命令，實際是 %q", i+1, commandKey, line)
		}
	}
}

// requireOnePlainLine 確認步驟只輸出一行一般文字 (說明內容相同)：標準輸出剛好一行，而且不是 workflow 命令，標準錯誤也沒有 workflow 命令。
func requireOnePlainLine(t *testing.T, result scriptResult) {
	t.Helper()
	requireNoCommandLinesOnStderr(t, result)
	if len(result.Stdout) != 1 {
		t.Fatalf("內容相同時標準輸出必須剛好一行一般文字，實際有 %d 行：%v", len(result.Stdout), result)
	}
	if startsWithCommandKey(result.Stdout[0]) {
		t.Errorf("內容相同時不能輸出 workflow 命令 (以 %s 開頭的行)，實際是 %q", commandKey, result.Stdout[0])
	}
}

// requireHeadlineAndFiles 確認內容不同時的輸出：標準輸出剛好 1+len(wantFiles) 行，第一行是名稱為 command 的 workflow 命令，
// 接著每一行都是一般文字，去掉前後空白後就是一個不同的檔案路徑；列出的檔案剛好是 wantFiles (不看順序，不多也不少)。
// 回傳第一行 (workflow 命令那一行)，讓呼叫端再檢查它寫出的內容。
func requireHeadlineAndFiles(t *testing.T, result scriptResult, command string, wantFiles []string) string {
	t.Helper()
	requireNoCommandLinesOnStderr(t, result)
	if len(result.Stdout) != 1+len(wantFiles) {
		t.Fatalf("標準輸出必須剛好 %d 行 (一行 ::%s::，再逐行列出 %d 個不同的檔案)，實際有 %d 行：%v", 1+len(wantFiles), command, len(wantFiles), len(result.Stdout), result)
	}
	if name, isCommand := workflowCommandName(result.Stdout[0]); !isCommand || name != command {
		t.Fatalf("標準輸出的第 1 行必須是 %s 命令 (寫成 ::%s::訊息 或 ::%s 參數::訊息)，實際是 %q", command, command, command, result.Stdout[0])
	}
	listed := make([]string, 0, len(wantFiles))
	for i, line := range result.Stdout[1:] {
		if startsWithCommandKey(line) {
			t.Errorf("標準輸出的第 %d 行必須是列出檔案的一般文字，不能是 workflow 命令，實際是 %q", i+2, line)
		}
		listed = append(listed, strings.TrimSpace(line))
	}
	if got, want := slices.Sorted(slices.Values(listed)), slices.Sorted(slices.Values(wantFiles)); !slices.Equal(got, want) {
		t.Errorf("列出的檔案必須剛好是 %q，實際是 %q", want, got)
	}
	return result.Stdout[0]
}

// requireContentMismatch 確認比對步驟在部署內容和 origin/main 不同時失敗：結束碼 1、剛好一行 ::error::，再逐行列出不同的檔案 (剛好是 wantFiles)。
func requireContentMismatch(t *testing.T, result scriptResult, wantFiles []string) {
	t.Helper()
	requireExitCode(t, result, 1)
	requireHeadlineAndFiles(t, result, contentErrorCommand, wantFiles)
}

// requireWarnsAbout 確認略過時的提醒步驟在部署內容和 tag 不同時：結束碼 0 (略過照常成功)、剛好一行 ::warning:: 並寫出 tag 名稱，再逐行列出不同的檔案 (剛好是 wantFiles)。
func requireWarnsAbout(t *testing.T, result scriptResult, tag string, wantFiles []string) {
	t.Helper()
	requireExitCode(t, result, 0)
	headline := requireHeadlineAndFiles(t, result, warningCommand, wantFiles)
	requireContains(t, headline, "warning 的內容", tag)
}

// requireQuiet 確認略過時的提醒步驟在部署內容和 tag 相同時：結束碼 0，只有一行一般文字，沒有任何 workflow 命令。
func requireQuiet(t *testing.T, result scriptResult) {
	t.Helper()
	requireExitCode(t, result, 0)
	requireOnePlainLine(t, result)
}

// requireNoWorkflowCommands 確認步驟的標準輸出與標準錯誤都沒有任何以 :: 開頭的行 (沒有 ::error::、::warning::、::notice:: 這類 workflow 命令)；不檢查有沒有一般文字。
func requireNoWorkflowCommands(t *testing.T, result scriptResult) {
	t.Helper()
	for i, line := range result.Stdout {
		if startsWithCommandKey(line) {
			t.Errorf("標準輸出的第 %d 行以 %s 開頭，這裡不能輸出 workflow 命令，實際是 %q", i+1, commandKey, line)
		}
	}
	requireNoCommandLinesOnStderr(t, result)
}

// requireTagAlreadyContains 確認略過時的提醒步驟在 tag 已經建在比這次 commit 新的 commit 上時：結束碼 0 (略過照常成功)、沒有任何 workflow 命令 (尤其是 ::warning::)，
// 標準輸出剛好一行一般文字，寫出 tag 名稱並說明 tag 已包含這次 commit 的內容 (只檢查有寫出 tag 名稱與「已包含」，不比對整句措辭)。
func requireTagAlreadyContains(t *testing.T, result scriptResult, tag string) {
	t.Helper()
	requireExitCode(t, result, 0)
	requireNoCommandLinesOnStderr(t, result)
	for i, line := range result.Stdout {
		if startsWithCommandKey(line) {
			t.Errorf("tag 已包含這次 commit 的內容時不能輸出 workflow 命令 (以 %s 開頭的行)，標準輸出的第 %d 行是 %q", commandKey, i+1, line)
		}
	}
	if len(result.Stdout) != 1 {
		t.Fatalf("tag 已包含這次 commit 的內容時標準輸出必須剛好一行一般文字 (寫出 tag 名稱並說明已包含)，實際有 %d 行：%v", len(result.Stdout), result)
	}
	requireContains(t, result.Stdout[0], "說明 tag 已包含這次內容的那一行", tag, "已包含")
}

// spectra-scenario: delivery-pipelines / Do not deploy content that main has replaced under the same version
// spectra-scenario: delivery-pipelines / Do not deploy content that main has replaced under the same version / A parameter fix merged before the platform release
// TestContentVerifyFailsWhenMainReplacedContent 確認 main 上較新的 commit (B) 以同一個版號改了部署內容時，被檢查的 commit (A) 的 run 失敗：
// 結束碼 1、剛好一行 ::error::，再逐行列出 B 改的檔案 (只列部署內容裡的檔案，B 同時改的測試檔不列)；A 的 run 沒有 tag 要建立，由 B 的 run 部署 (B 的 run 內容和 main 相同，步驟通過)。
// 兩個比對步驟 (build 與 deploy) 各跑一次。
// 第一個案例就是 Example A parameter fix merged before the platform release：A 把平台版號改成 1.0.1，B 改 infra/params/prod-api-gateway.json 並維持 1.0.1，沒有任何 platform-v1.0.1 tag，
// 列出的檔案只有 infra/params/prod-api-gateway.json；另外兩個案例確認 Python 與 Go 兩條發版線的 pathspec (排除 Go 的測試檔) 也照樣生效。
// 步驟失敗時 workflow 後面的建置、推送、更新 stack 與建立 tag 都不會執行 (build 失敗時 deploy 與 release 不會執行，deploy 的步驟排在取得 AWS 憑證之前)，這個由 workflow 的看守測試檢查；這裡確認步驟自己不會建立任何 tag。
func TestContentVerifyFailsWhenMainReplacedContent(t *testing.T) {
	tools := requireScriptTools(t)
	verifySteps := loadContentVerifySteps(t)

	// cases 是 B 改了部署內容的幾種情況
	cases := []struct {
		// name 是子測試名稱。
		name string
		// line 是這個案例使用的發版線。
		line contentLine
		// previous 是 A 之前已發布的版號。
		previous string
		// bumped 是 A 宣告的版號，B 維持同一個版號。
		bumped string
		// changed 是 B 改的檔案 (路徑 -> 新內容)。
		changed map[string]string
		// want 是步驟預期列出的檔案：B 改的檔案之中，屬於部署內容的那些。
		want []string
	}{
		{
			name:     "platform_parameter_fix",
			line:     contentPlatform,
			previous: "1.0.0",
			bumped:   "1.0.1",
			changed:  map[string]string{platformAPIGatewayParameterFile: "{\"fixed\": true}\n"},
			want:     []string{platformAPIGatewayParameterFile},
		},
		{
			name:     "backend_template_and_source",
			line:     contentBackend,
			previous: "2.1.7",
			bumped:   "2.1.8",
			changed: map[string]string{
				"infra/photo-resources.yaml":         contentChangedContent,
				"apps/backend/src/app.py":            contentChangedContent,
				"apps/backend/tests/test_workers.py": contentChangedContent,
			},
			want: []string{"infra/photo-resources.yaml", "apps/backend/src/app.py"},
		},
		{
			name:     "go_source_but_not_tests",
			line:     contentBackendGo,
			previous: "1.0.5",
			bumped:   "1.0.6",
			changed: map[string]string{
				"apps/backend-go/parser.go":      contentChangedContent,
				"apps/backend-go/parser_test.go": contentChangedContent,
			},
			want: []string{"apps/backend-go/parser.go"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, verify := range verifySteps {
				t.Run(verify.job, func(t *testing.T) {
					f, _ := c.line.newRepo(t, tools, c.previous)
					a := c.line.bump(f, c.bumped)
					b := f.commit("B: change the deployed content under the same version", c.changed)
					f.cloneAt(a)
					mainSHA := f.git(f.clone, "rev-parse", "--verify", "refs/remotes/origin/main^{commit}")

					// A 的 run：main 上已經有 B，部署內容不同，步驟失敗
					requireContentMismatch(t, f.run(verify.step, contentVerifyEnv(mainSHA, c.line.deployContent)), c.want)
					if tags := f.git(f.clone, "tag", "--list"); tags != "" {
						t.Errorf("比對步驟不能建立任何 tag，實際有 %q", tags)
					}

					// B 的 run：B 就是 main 最新的 commit，部署內容相同，步驟通過
					f.git(f.clone, "checkout", "--quiet", "--detach", b)
					result := f.run(verify.step, contentVerifyEnv(mainSHA, c.line.deployContent))
					requireExitCode(t, result, 0)
					requireOnePlainLine(t, result)
				})
			}
		})
	}
}

// spectra-scenario: delivery-pipelines / Do not deploy content that main has replaced under the same version
// spectra-scenario: delivery-pipelines / Do not deploy content that main has replaced under the same version / A .dockerignore fix merged before the backend release
// TestContentVerifyFailsWhenDockerignoreChanged 確認 Python 的 .dockerignore 也算部署內容：它決定 src 底下哪些檔案進入建置目錄，只改它也會改變映像內容。
// 案例就是 Example A .dockerignore fix merged before the backend release：A 把後端版號改成 2.1.8，B 維持 2.1.8，只改 apps/backend/.dockerignore，沒有任何 backend-v2.1.8 tag；
// A 的 run 失敗：結束碼 1、剛好一行 ::error::，列出的檔案只有 apps/backend/.dockerignore，步驟自己不建立任何 tag；B 的 run 通過 (B 就是 main 最新的 commit)。
// 兩個比對步驟 (build 與 deploy) 各跑一次。
// 這個測試的部署內容取自測試自己定義的 backendDeployContentPaths (design 的表格)，不是讀 workflow；呼叫端實際傳入的 image_source_paths 有沒有 .dockerignore，
// 由 TestBackendCDCallerPassesImageSourcePaths 與 TestDeployComponentValidateInputsPassesReleaseLineSettings 檢查。
func TestContentVerifyFailsWhenDockerignoreChanged(t *testing.T) {
	tools := requireScriptTools(t)
	verifySteps := loadContentVerifySteps(t)

	for _, verify := range verifySteps {
		t.Run(verify.job, func(t *testing.T) {
			f, _ := contentBackend.newRepo(t, tools, "2.1.7")
			a := contentBackend.bump(f, "2.1.8")
			b := f.commit("B: fix the .dockerignore under the same version", map[string]string{contentBackendDockerignore: contentChangedContent})
			f.cloneAt(a)
			mainSHA := f.git(f.clone, "rev-parse", "--verify", "refs/remotes/origin/main^{commit}")

			// A 的 run：main 上已經有 B，部署內容不同，步驟失敗
			requireContentMismatch(t, f.run(verify.step, contentVerifyEnv(mainSHA, contentBackend.deployContent)), []string{contentBackendDockerignore})
			if tags := f.git(f.clone, "tag", "--list"); tags != "" {
				t.Errorf("比對步驟不能建立任何 tag，實際有 %q", tags)
			}

			// B 的 run：B 就是 main 最新的 commit，部署內容相同，步驟通過
			f.git(f.clone, "checkout", "--quiet", "--detach", b)
			result := f.run(verify.step, contentVerifyEnv(mainSHA, contentBackend.deployContent))
			requireExitCode(t, result, 0)
			requireOnePlainLine(t, result)
		})
	}
}

// spectra-scenario: delivery-pipelines / Do not deploy content that main has replaced under the same version
// spectra-scenario: delivery-pipelines / Do not deploy content that main has replaced under the same version / A Dockerfile.dockerignore added before the backend release
// TestContentVerifyFailsWhenDockerfileDockerignoreAdded 確認同一個版號只新增 apps/backend/Dockerfile.dockerignore 時，
// build 與 deploy 兩個比對步驟都失敗並只列出它 (A 的 run 失敗且不建立 tag，B 的 run 通過)：
// 這個檔案原本不存在於 A，但列在 Backend CD 的部署內容裡，新增它就必須被當成部署內容的差異。
func TestContentVerifyFailsWhenDockerfileDockerignoreAdded(t *testing.T) {
	tools := requireScriptTools(t)
	verifySteps := loadContentVerifySteps(t)

	for _, verify := range verifySteps {
		t.Run(verify.job, func(t *testing.T) {
			f, _ := contentBackend.newRepo(t, tools, "2.1.7")
			a := contentBackend.bump(f, "2.1.8")
			b := f.commit("B: add Dockerfile.dockerignore under 2.1.8", map[string]string{
				contentBackendDockerfileDockerignore: "src/ignored.py\n",
			})
			f.cloneAt(a)
			mainSHA := f.git(f.clone, "rev-parse", "--verify", "refs/remotes/origin/main^{commit}")

			// A 的 run：main 上已經有 B (新增 Dockerfile.dockerignore)，部署內容不同，步驟失敗
			requireContentMismatch(t, f.run(verify.step, contentVerifyEnv(mainSHA, contentBackend.deployContent)), []string{contentBackendDockerfileDockerignore})
			if tags := f.git(f.clone, "tag", "--list"); tags != "" {
				t.Errorf("比對步驟不能建立任何 tag，實際有 %q", tags)
			}

			// B 的 run：B 就是 main 最新的 commit，部署內容相同，步驟通過
			f.git(f.clone, "checkout", "--quiet", "--detach", b)
			result := f.run(verify.step, contentVerifyEnv(mainSHA, contentBackend.deployContent))
			requireExitCode(t, result, 0)
			requireOnePlainLine(t, result)
		})
	}
}

// TestContentVerifyUsesMainSnapshot 單獨確認內容步驟只比對傳入的 MAIN_SHA 快照，自己不重新 fetch main：
//   - 先在 main 指向 A 時建立 clone，把 A 的 SHA 當成 MAIN_SHA 執行內容步驟，結果通過；
//   - 之後 B (同一個版號、改了模板) 合併進遠端 main，再以同一個 MAIN_SHA (A) 執行內容步驟，結果仍通過 (遠端 main 前進不改變同一個快照的判斷)；
//   - 把 clone 更新到包含 B 並傳入 B 的 SHA 當成新的 MAIN_SHA 時，內容步驟失敗並列出 B 改的檔案。
//
// 兩個比對步驟 (build 與 deploy) 各跑一次；由 deploy job 的版號步驟實際重新取得 main 並交給內容步驟的端對端檢查 (情境 Check the content again before deploying)，見 main_snapshot_behavior_test.go 的 TestMainSnapshotDeployGateChecksContentAgainBeforeDeploying。
func TestContentVerifyUsesMainSnapshot(t *testing.T) {
	tools := requireScriptTools(t)
	verifySteps := loadContentVerifySteps(t)

	for _, verify := range verifySteps {
		t.Run(verify.job, func(t *testing.T) {
			f, _ := contentBackend.newRepo(t, tools, "2.1.7")
			a := contentBackend.bump(f, "2.1.8")
			f.cloneAt(a)
			snapshotA := f.git(f.clone, "rev-parse", "--verify", "refs/remotes/origin/main^{commit}")

			// build 通過的時間點：main 就是 A，部署內容相同
			before := f.run(verify.step, contentVerifyEnv(snapshotA, contentBackend.deployContent))
			requireExitCode(t, before, 0)
			requireOnePlainLine(t, before)

			// 之後 B 合併進遠端 main：以同一個 MAIN_SHA (A) 執行，內容步驟不 fetch，結果仍是通過
			f.commit("B: fix the template under the same version", map[string]string{"infra/photo-resources.yaml": contentChangedContent})
			stillOnSnapshot := f.run(verify.step, contentVerifyEnv(snapshotA, contentBackend.deployContent))
			requireExitCode(t, stillOnSnapshot, 0)
			requireOnePlainLine(t, stillOnSnapshot)

			// 下一個關卡 (例如 deploy job 的版號步驟) 重新取得 main 後記下新的 MAIN_SHA (B)，內容步驟比對它時失敗並列出 B 改的檔案
			f.git(f.clone, "fetch", "--no-tags", "origin", "+refs/heads/main:refs/remotes/origin/main")
			snapshotB := f.git(f.clone, "rev-parse", "--verify", "refs/remotes/origin/main^{commit}")
			after := f.run(verify.step, contentVerifyEnv(snapshotB, contentBackend.deployContent))
			requireContentMismatch(t, after, []string{"infra/photo-resources.yaml"})
		})
	}
}

// spectra-scenario: delivery-pipelines / Deploy when only content outside the deployed content changed
// spectra-scenario: delivery-pipelines / Deploy when only content outside the deployed content changed / A Go test change after the Go version bump
// TestContentVerifyIgnoresFilesOutsideDeployedContent 確認 main 上較新的 commit (B) 只改部署內容之外的檔案時，被檢查的 commit (A) 的 run 照樣通過 (結束碼 0、一行一般文字，沒有 ::error::)：
// 第一個案例就是 Example A Go test change after the Go version bump：A 把 Go 版號改成 1.0.6，B 維持 1.0.6，只改 apps/backend-go/parser_test.go 與 apps/backend-go/README.md；
// 其他案例確認 Go 的排除涵蓋 testdata 資料夾與更深一層的測試檔、文件 (:(exclude) 的 * 也比對子資料夾)，Python 與平台的部署內容之外的檔案 (測試、說明文件、測試環境的參數檔、一致性檢查) 也不算。
// 兩個比對步驟 (build 與 deploy) 各跑一次。
func TestContentVerifyIgnoresFilesOutsideDeployedContent(t *testing.T) {
	tools := requireScriptTools(t)
	verifySteps := loadContentVerifySteps(t)

	// cases 是 B 只改部署內容之外的檔案的幾種情況
	cases := []struct {
		// name 是子測試名稱。
		name string
		// line 是這個案例使用的發版線。
		line contentLine
		// previous 是 A 之前已發布的版號。
		previous string
		// bumped 是 A 宣告的版號，B 維持同一個版號。
		bumped string
		// changed 是 B 改的檔案 (路徑 -> 新內容)，都在部署內容之外。
		changed map[string]string
	}{
		{
			name:     "go_test_and_document",
			line:     contentBackendGo,
			previous: "1.0.5",
			bumped:   "1.0.6",
			changed: map[string]string{
				"apps/backend-go/parser_test.go": contentChangedContent,
				"apps/backend-go/README.md":      contentChangedContent,
			},
		},
		{
			name:     "go_testdata_and_nested_files",
			line:     contentBackendGo,
			previous: "1.0.5",
			bumped:   "1.0.6",
			changed: map[string]string{
				"apps/backend-go/testdata/sample.json":    contentChangedContent,
				"apps/backend-go/internal/helper_test.go": contentChangedContent,
				"apps/backend-go/docs/guide.md":           contentChangedContent,
			},
		},
		{
			name:     "backend_tests_documents_and_contract_checks",
			line:     contentBackend,
			previous: "2.1.7",
			bumped:   "2.1.8",
			changed: map[string]string{
				"apps/backend/tests/test_workers.py":     contentChangedContent,
				"apps/backend/README.md":                 contentChangedContent,
				"infra/params/test-photo-resources.json": contentChangedContent,
				"infra/contract/shared/helpers_test.go":  contentChangedContent,
			},
		},
		{
			name:     "platform_test_parameters",
			line:     contentPlatform,
			previous: "1.0.0",
			bumped:   "1.0.1",
			changed: map[string]string{
				platformAPIGatewayTestParameterFile:   contentChangedContent,
				platformPhotoStorageTestParameterFile: contentChangedContent,
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, verify := range verifySteps {
				t.Run(verify.job, func(t *testing.T) {
					f, _ := c.line.newRepo(t, tools, c.previous)
					a := c.line.bump(f, c.bumped)
					f.commit("B: change only files outside the deployed content", c.changed)
					f.cloneAt(a)
					mainSHA := f.git(f.clone, "rev-parse", "--verify", "refs/remotes/origin/main^{commit}")

					result := f.run(verify.step, contentVerifyEnv(mainSHA, c.line.deployContent))
					requireExitCode(t, result, 0)
					requireOnePlainLine(t, result)
				})
			}
		})
	}
}

// TestContentVerifyFailsWhenComparisonFails 確認比對本身失敗或沒有收到合法的 MAIN_SHA 時，比對步驟也失敗，不會放行：
//   - 比對指令失敗 (結束碼不是 0 或 1)：部署內容裡有 git 不認得的 pathspec 寫法 (:(bogus)…，git 結束碼 128)，
//     步驟必須以結束碼 1 結束，標準輸出剛好一行 ::error::，不列檔案 (沒有檔案可列)；
//   - MAIN_SHA 是空的或不是 40 碼小寫十六進位 commit SHA (縮短的 SHA、大寫十六進位、分支名稱 origin/main)：
//     步驟必須以結束碼 1 結束，標準輸出剛好一行 ::error::，不能退回 origin/main 放行。
//
// 兩個比對步驟 (build 與 deploy) 各跑一次。
func TestContentVerifyFailsWhenComparisonFails(t *testing.T) {
	tools := requireScriptTools(t)
	verifySteps := loadContentVerifySteps(t)

	for _, verify := range verifySteps {
		t.Run(verify.job, func(t *testing.T) {
			t.Run("invalid_pathspec", func(t *testing.T) {
				f, a := contentBackend.newRepo(t, tools, "2.1.7")
				f.cloneAt(a)
				mainSHA := f.git(f.clone, "rev-parse", "--verify", "refs/remotes/origin/main^{commit}")

				result := f.run(verify.step, contentVerifyEnv(mainSHA, []string{":(bogus)apps/backend/src"}))
				requireExitCode(t, result, 1)
				requireOutputLines(t, result, contentErrorCommand)
			})
			t.Run("missing_or_invalid_main_sha", func(t *testing.T) {
				f, a := contentBackend.newRepo(t, tools, "2.1.7")
				f.cloneAt(a)
				mainSHA := f.git(f.clone, "rev-parse", "--verify", "refs/remotes/origin/main^{commit}")

				// invalidSHAs 是幾種不合法的 MAIN_SHA：空字串、縮短的 SHA、大寫十六進位與 ref 名稱
				invalidSHAs := []struct {
					// name 是子測試名稱。
					name string
					// value 是傳進 MAIN_SHA 的值。
					value string
				}{
					{"empty", ""},
					{"short_sha", mainSHA[:12]},
					{"uppercase_sha", strings.ToUpper(mainSHA)},
					{"ref_name", "origin/main"},
				}
				for _, c := range invalidSHAs {
					t.Run(c.name, func(t *testing.T) {
						result := f.run(verify.step, contentVerifyEnv(c.value, contentBackend.deployContent))
						requireExitCode(t, result, 1)
						requireOutputLines(t, result, contentErrorCommand)
					})
				}
			})
		})
	}
}

// runWarnAfterRelease 建立「版號已發布、之後又有 commit 改了檔案」的臨時 repo，並執行略過時的提醒步驟：
// 第一個 commit (A) 宣告 version 並打上 tag，第二個 commit (B) 維持同一個版號，改 changed 列出的檔案；
// clone 之後 HEAD 停在 B，也就是「因為 tag 已存在而略過的那個 commit」，origin/main 也是 B。
// 回傳 repo (讓呼叫端接著在同一個 clone 執行別的略過步驟) 與提醒步驟的結果。
func runWarnAfterRelease(t *testing.T, tools scriptTools, step stepView, line contentLine, tag, version string, changed map[string]string) (*repoFixture, scriptResult) {
	t.Helper()
	f, released := line.newRepo(t, tools, version)
	f.tag(tag, released)
	checked := f.commit("B: change files under the same version", changed)
	f.cloneAt(checked)
	return f, f.run(step, contentWarnEnv(tag, line.deployContent))
}

// runSkipReport 在 f 的 clone 裡執行 Report skipped release 步驟 (既有的略過說明)，回傳結果；步驟必須成功。
func runSkipReport(t *testing.T, f *repoFixture, tag string, noticePaths []string) scriptResult {
	t.Helper()
	result := f.run(loadSkipStep(t, backendReportStepName), map[string]string{"TAG": tag, "SKIP_NOTICE_PATHS": strings.Join(noticePaths, "\n") + "\n"})
	result.requireSuccess(t)
	return result
}

// spectra-scenario: delivery-pipelines / Warn when a released version's deployed content changed
// spectra-scenario: delivery-pipelines / Warn when a released version's deployed content changed / A template fix after backend-v2.1.7
// TestContentWarnListsChangedContentAfterRelease 實際執行 Warn if deployed content changed since the release tag 步驟，涵蓋 Example A template fix after backend-v2.1.7：
// backend-v2.1.7 指向 A，B 維持 2.1.7，改了 infra/photo-resources.yaml 與 apps/backend/src/app.py (還有一個 Python 測試檔，不在部署內容裡)；
// 結束碼 0 (略過照常成功)、標準輸出剛好一行 ::warning:: 並寫出 backend-v2.1.7，再逐行列出 infra/photo-resources.yaml 與 apps/backend/src/app.py，測試檔不列。
func TestContentWarnListsChangedContentAfterRelease(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadContentWarnStep(t)

	const tag = "backend-v2.1.7"
	_, result := runWarnAfterRelease(t, tools, step, contentBackend, tag, "2.1.7", map[string]string{
		"infra/photo-resources.yaml":         contentChangedContent,
		"apps/backend/src/app.py":            contentChangedContent,
		"apps/backend/tests/test_workers.py": contentChangedContent,
	})
	requireWarnsAbout(t, result, tag, []string{"infra/photo-resources.yaml", "apps/backend/src/app.py"})
}

// spectra-scenario: delivery-pipelines / Warn when a released version's deployed content changed
// spectra-scenario: delivery-pipelines / Warn when a released version's deployed content changed / A Dockerfile.dockerignore added after backend-v2.1.7
// TestContentWarnListsDockerfileDockerignoreAddedAfterRelease 實際執行 Warn if deployed content changed since the release tag 步驟，
// 涵蓋 Example A Dockerfile.dockerignore added after backend-v2.1.7：
// backend-v2.1.7 指向沒有 Dockerfile.dockerignore 的 A，B 維持 2.1.7 且只新增 apps/backend/Dockerfile.dockerignore；
// 結束碼 0 (略過照常成功)、剛好一行 ::warning:: 並寫出 backend-v2.1.7，再只列出 apps/backend/Dockerfile.dockerignore。
func TestContentWarnListsDockerfileDockerignoreAddedAfterRelease(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadContentWarnStep(t)

	const tag = "backend-v2.1.7"
	_, result := runWarnAfterRelease(t, tools, step, contentBackend, tag, "2.1.7", map[string]string{
		contentBackendDockerfileDockerignore: "src/ignored.py\n",
	})
	requireWarnsAbout(t, result, tag, []string{contentBackendDockerfileDockerignore})
}

// spectra-scenario: delivery-pipelines / Stay quiet when only content outside the deployed content changed after a release
// spectra-scenario: delivery-pipelines / Stay quiet when only content outside the deployed content changed after a release / A Python test change after backend-v2.1.7
// TestContentWarnStaysQuietForFilesOutsideDeployedContent 實際執行 Warn if deployed content changed since the release tag 步驟，涵蓋 Example A Python test change after backend-v2.1.7：
// backend-v2.1.7 指向 A，B 維持 2.1.7，只改 apps/backend/tests/test_workers.py；結束碼 0，標準輸出只有一行一般文字，沒有任何 workflow 命令 (不輸出 warning)。
func TestContentWarnStaysQuietForFilesOutsideDeployedContent(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadContentWarnStep(t)

	_, result := runWarnAfterRelease(t, tools, step, contentBackend, "backend-v2.1.7", "2.1.7", map[string]string{
		"apps/backend/tests/test_workers.py": contentChangedContent,
	})
	requireQuiet(t, result)
}

// spectra-scenario: delivery-pipelines / Skip an unchanged backend version
// spectra-scenario: delivery-pipelines / Skip an unchanged backend version / Template changed after backend-v2.0.2
// TestContentWarnForSkippedBackendVersion 以略過步驟實際執行 Example Template changed after backend-v2.0.2：
// apps/backend/pyproject.toml 宣告 2.0.2，backend-v2.0.2 存在，tag 之後有一個 commit 改了 infra/photo-resources.yaml；
// 既有的 Report skipped release 步驟照舊輸出 notice (模板有 1 個 commit 的變更，另外兩個路徑沒有變更，而且沒有任何 warning)，
// 新的提醒步驟結束碼 0、輸出一行 ::warning:: 並寫出 backend-v2.0.2，再列出 infra/photo-resources.yaml。
func TestContentWarnForSkippedBackendVersion(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadContentWarnStep(t)

	const tag = "backend-v2.0.2"
	f, result := runWarnAfterRelease(t, tools, step, contentBackend, tag, "2.0.2", map[string]string{
		reportTemplate: contentChangedContent,
	})
	requireWarnsAbout(t, result, tag, []string{reportTemplate})
	requireSkipReport(t, runSkipReport(t, f, tag, backendSkipNoticePaths), tag, backendSkipNoticePaths, map[string]int{reportTemplate: 1})
}

// spectra-scenario: delivery-pipelines / Merge a contract-only change without a version bump
// TestContentWarnStaysQuietForContractOnlyChange 實際執行 Warn if deployed content changed since the release tag 步驟：
// 後端版號已經有 tag，之後的 commit 只改了 infra/contract/shared 底下的一致性檢查，沒有 bump 版號；
// 結束碼 0，標準輸出只有一行一般文字，沒有任何 workflow 命令 (不輸出部署內容有變更的 warning)。
func TestContentWarnStaysQuietForContractOnlyChange(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadContentWarnStep(t)

	_, result := runWarnAfterRelease(t, tools, step, contentBackend, "backend-v2.1.7", "2.1.7", map[string]string{
		"infra/contract/shared/helpers_test.go": contentChangedContent,
	})
	requireQuiet(t, result)
}

// spectra-scenario: delivery-pipelines / Skip an unchanged platform version
// TestContentWarnForSkippedPlatformVersion 以略過步驟實際執行「平台版號已經有 platform-v tag，之後的 commit 只改了 infra/params/prod-api-gateway.json」：
// 既有的 Report skipped release 步驟照舊輸出 notice (只有 infra/params/prod-api-gateway.json 有 1 個 commit 的變更，infra/platform 與 infra/params/prod-photo-storage.json 沒有變更)，
// 新的提醒步驟結束碼 0、輸出一行 ::warning:: 並寫出 platform-v1.0.0，再列出 infra/params/prod-api-gateway.json。
func TestContentWarnForSkippedPlatformVersion(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadContentWarnStep(t)

	const tag = "platform-v1.0.0"
	f, result := runWarnAfterRelease(t, tools, step, contentPlatform, tag, "1.0.0", map[string]string{
		platformAPIGatewayParameterFile: contentChangedContent,
	})
	requireWarnsAbout(t, result, tag, []string{platformAPIGatewayParameterFile})
	requireSkipReport(t, runSkipReport(t, f, tag, platformCDSkipNoticePaths), tag, platformCDSkipNoticePaths, map[string]int{platformAPIGatewayParameterFile: 1})
}

// spectra-scenario: backend-ai-photo-parser / Skip an unchanged Go version
// TestContentWarnForSkippedGoVersion 以略過步驟實際執行「Go 版號已經有 backend-go-v tag，之後的 commit 只改了 AI 解析器模板 infra/ai-parser.yaml」：
// 既有的 Report skipped release 步驟照舊輸出 notice (模板有 1 個 commit 的變更，Go 程式與正式參數檔沒有變更)，
// 新的提醒步驟結束碼 0、輸出一行 ::warning:: 並寫出 backend-go-v1.0.5，再列出 infra/ai-parser.yaml。
func TestContentWarnForSkippedGoVersion(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadContentWarnStep(t)

	const tag = "backend-go-v1.0.5"
	f, result := runWarnAfterRelease(t, tools, step, contentBackendGo, tag, "1.0.5", map[string]string{
		backendGoTemplate: contentChangedContent,
	})
	requireWarnsAbout(t, result, tag, []string{backendGoTemplate})
	requireSkipReport(t, runSkipReport(t, f, tag, backendGoSkipNoticePaths), tag, backendGoSkipNoticePaths, map[string]int{backendGoTemplate: 1})
}

// TestContentWarnFollowsGoContentRules 確認 Go 的部署內容規則 (整個 apps/backend-go，排除 *_test.go、testdata 資料夾與 *.md) 套用在略過時的提醒步驟：
// 改了 Go 程式 (parser.go) 要警告並只列它；只改測試檔、文件與 testdata (含更深一層的檔案) 不警告。
// 這一項沒有對應的 spec 情境 (Skip an unchanged Go version 只涵蓋 AI 解析器模板)，是同一條規則在 Go 發版線的另外兩種情況。
func TestContentWarnFollowsGoContentRules(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadContentWarnStep(t)

	const tag = "backend-go-v1.0.5"
	t.Run("source_change_warns", func(t *testing.T) {
		_, result := runWarnAfterRelease(t, tools, step, contentBackendGo, tag, "1.0.5", map[string]string{
			"apps/backend-go/parser.go":      contentChangedContent,
			"apps/backend-go/parser_test.go": contentChangedContent,
		})
		requireWarnsAbout(t, result, tag, []string{"apps/backend-go/parser.go"})
	})
	t.Run("tests_documents_and_testdata_stay_quiet", func(t *testing.T) {
		_, result := runWarnAfterRelease(t, tools, step, contentBackendGo, tag, "1.0.5", map[string]string{
			"apps/backend-go/parser_test.go":          contentChangedContent,
			"apps/backend-go/README.md":               contentChangedContent,
			"apps/backend-go/testdata/sample.json":    contentChangedContent,
			"apps/backend-go/internal/helper_test.go": contentChangedContent,
			"apps/backend-go/docs/guide.md":           contentChangedContent,
		})
		requireQuiet(t, result)
	})
}

// spectra-scenario: delivery-pipelines / Stay quiet when the version on main is released
// TestContentWarnStaysQuietWhenMainVersionIsReleased 以兩個略過時的提醒步驟實際執行情境 Stay quiet when the version on main is released：
// 平台版號 1.0.0 已經有 tag，被略過的 commit (B) 只改了測試環境的參數檔 (部署內容和 tag 所在的 commit 相同)，
// 而且 main 最新的 commit 宣告的版號 1.0.1 也已經有 tag；
// Warn if main's version is unreleased 沒有任何輸出 (既有的行為)，Warn if deployed content changed since the release tag 只有一行一般文字，沒有任何 warning。
func TestContentWarnStaysQuietWhenMainVersionIsReleased(t *testing.T) {
	tools := requireScriptTools(t)
	contentWarn := loadContentWarnStep(t)
	mainWarn := loadSkipStep(t, backendWarnStepName)

	f, released := contentPlatform.newRepo(t, tools, "1.0.0")
	f.tag(platformTagPrefix+"1.0.0", released)
	checked := f.commit("B: change only a test parameter file", map[string]string{platformAPIGatewayTestParameterFile: contentChangedContent})
	next := contentPlatform.bump(f, "1.0.1")
	f.tag(platformTagPrefix+"1.0.1", next)
	f.cloneAt(checked)

	mainResult := f.run(mainWarn, map[string]string{
		"VERSION_FILE":   platformVersionFile,
		"VERSION_FORMAT": platformVersionFormat,
		"TAG_PREFIX":     platformTagPrefix,
	})
	mainResult.requireSuccess(t)
	requireOutputLines(t, mainResult)

	requireQuiet(t, f.run(contentWarn, contentWarnEnv(platformTagPrefix+"1.0.0", contentPlatform.deployContent)))
}

// TestContentWarnComparesVerifiedCommitNotMain 確認略過時的提醒步驟比對的是「被檢查的 commit (HEAD)」和 tag，不是 origin/main：
// 被檢查的 commit (B) 的部署內容和 tag 相同，B 之後 main 上才有 commit (C) 改了部署內容 (clone 的 HEAD 比 origin/main 舊)，
// C 不屬於 B，所以不能算進 B 的 run 的警告 (C 自己的 run 會警告)；結束碼 0，只有一行一般文字。
// 比對的終點若是 origin/main，或不是明確的 HEAD，這裡就會輸出 warning 而失敗。這一項沒有對應的 spec 情境，是 design 的比對規則。
func TestContentWarnComparesVerifiedCommitNotMain(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadContentWarnStep(t)

	const tag = "backend-v2.1.7"
	f, released := contentBackend.newRepo(t, tools, "2.1.7")
	f.tag(tag, released)
	checked := f.commit("B: change only a test file", map[string]string{"apps/backend/tests/test_workers.py": contentChangedContent})
	f.commit("C: change the template after the checked commit", map[string]string{"infra/photo-resources.yaml": contentChangedContent})
	f.cloneAt(checked)

	requireQuiet(t, f.run(step, contentWarnEnv(tag, contentBackend.deployContent)))
}

// TestContentWarnNeverFails 確認略過時的提醒步驟即使比對失敗也只輸出 warning，結論一律是成功 (略過不能讓 run 失敗)，這一項沒有對應的 spec 情境，是 design 的 Behavior：
//   - 比對指令失敗 (部署內容裡有 git 不認得的 pathspec 寫法，git 結束碼 128)；
//   - tag 不存在 (git 找不到 refs/tags/<tag>，結束碼 128)。
//
// 兩種情況都要求結束碼 0，標準輸出剛好一行 ::warning::，沒有 ::error::，也不列檔案。
func TestContentWarnNeverFails(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadContentWarnStep(t)

	// cases 是比對失敗的兩種情況
	cases := []struct {
		// name 是子測試名稱。
		name string
		// tag 是步驟 env 的 TAG。
		tag string
		// paths 是步驟 env 的 DEPLOY_CONTENT_PATHS。
		paths []string
	}{
		{"invalid_pathspec", "backend-v2.1.7", []string{":(bogus)infra/photo-resources.yaml"}},
		{"tag_does_not_exist", "backend-v9.9.9", contentBackend.deployContent},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, released := contentBackend.newRepo(t, tools, "2.1.7")
			f.tag("backend-v2.1.7", released)
			checked := f.commit("B: change the template", map[string]string{"infra/photo-resources.yaml": contentChangedContent})
			f.cloneAt(checked)

			result := f.run(step, contentWarnEnv(c.tag, c.paths))
			requireExitCode(t, result, 0)
			requireOutputLines(t, result, warningCommand)
		})
	}
}

// spectra-scenario: delivery-pipelines / Stay quiet when the release tag is on a newer commit
// spectra-scenario: delivery-pipelines / Stay quiet when the release tag is on a newer commit / An older commit skipped after backend-v2.1.8 was created on a newer commit
// TestContentWarnStaysQuietWhenTagIsOnNewerCommit 實際執行 Warn if deployed content changed since the release tag 步驟，涵蓋 Example An older commit skipped after backend-v2.1.8 was created on a newer commit：
// A 把後端版號改成 2.1.8，B (在 A 之後) 維持 2.1.8 並改了 apps/backend/src/app.py，B 的 run 先部署並把 backend-v2.1.8 建在 B；
// 被略過的是較舊的 A (clone 的 HEAD 是 A)：A 的內容已經包含在 tag 所在的 B 裡，沒有還沒部署的變更，
// 所以結束碼 0、沒有任何 ::warning::，標準輸出只有一行一般文字，寫出 backend-v2.1.8 並說明已包含 (不能叫維運者再 bump 一次版號)。
func TestContentWarnStaysQuietWhenTagIsOnNewerCommit(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadContentWarnStep(t)

	const tag = "backend-v2.1.8"
	f, _ := contentBackend.newRepo(t, tools, "2.1.7")
	a := contentBackend.bump(f, "2.1.8")
	b := f.commit("B: change the source under the same version", map[string]string{contentBackendSourceFile: contentChangedContent})
	f.tag(tag, b)
	f.cloneAt(a)

	requireTagAlreadyContains(t, f.run(step, contentWarnEnv(tag, contentBackend.deployContent)), tag)
}

// TestContentWarnReportsUndeterminableWhenTagDiverges 確認 tag 所在的 commit 和被檢查的 commit (HEAD) 分岔時，提醒步驟說不出「哪邊比較新」：
// 兩個 commit 都不是對方的祖先，而且部署內容不同；結束碼 0 (略過照常成功)，標準輸出剛好一行 ::warning::，寫出「無法比對」，不列檔案。
// 做法：第一個 commit (P) 之後，從 P 另開一個分支，在上面建立改了版號與 apps/backend/src/app.py 的 commit (D) 並把 backend-v2.1.8 打在 D，
// 再回到 main 建立 A (版號也是 2.1.8，沒有改 app.py)，最後刪掉那個分支 (D 只靠 tag 留著)；clone 的 HEAD 是 A。
// 這一項沒有對應的 spec 情境，是 design 的 Behavior (兩個 commit 分岔或找不到 tag)。
func TestContentWarnReportsUndeterminableWhenTagDiverges(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadContentWarnStep(t)

	const tag = "backend-v2.1.8"
	f, _ := contentBackend.newRepo(t, tools, "2.1.7")
	f.git(f.origin, "checkout", "--quiet", "-b", "side")
	d := f.commit("D: release 2.1.8 with a source change on a side branch", map[string]string{
		contentBackend.versionFile: contentBackend.renderVersion("2.1.8"),
		contentBackendSourceFile:   contentChangedContent,
	})
	f.tag(tag, d)
	f.git(f.origin, "checkout", "--quiet", "main")
	a := contentBackend.bump(f, "2.1.8")
	f.git(f.origin, "branch", "--quiet", "-D", "side")
	f.cloneAt(a)

	// 確認兩個 commit 真的分岔：它們的共同祖先既不是 A 也不是 D (準備的資料不對時，測試要立刻失敗，不能拿錯的情況去斷言)
	if base := f.git(f.origin, "merge-base", a, d); base == a || base == d {
		t.Fatalf("準備的資料不對：A (%s) 與 D (%s) 必須分岔 (不能有一個是另一個的祖先)，實際的共同祖先是 %s", a, d, base)
	}

	result := f.run(step, contentWarnEnv(tag, contentBackend.deployContent))
	requireExitCode(t, result, 0)
	requireOutputLines(t, result, warningCommand)
	requireContains(t, result.Stdout[0], "warning 的內容", "無法比對")
}

// TestContentWarnReportsUndeterminableWhenComparisonFailsOnTaggedCommit 確認比對指令本身失敗時，略過時的提醒步驟只說「無法比對」，不會把失敗當成「tag 已包含這次的內容」：
// tag 就建在被檢查的 commit (HEAD) 上，所以 HEAD 是 tag 所在 commit 的祖先 (自己也算)；部署內容裡有 git 不認得的 pathspec 寫法 (:(bogus)…，git 結束碼 128)，
// 比對指令失敗，這時沒有任何內容可以比，不能因為 HEAD 是 tag 的祖先就說「已包含」。
// 結束碼 0 (略過照常成功)，標準輸出剛好一行 ::warning::，寫出「無法比對」，輸出裡沒有「已包含」。
// 這一項沒有對應的 spec 情境，是 design 的 Behavior (比對指令失敗時輸出「無法比對」的 warning，不判斷先後)。
func TestContentWarnReportsUndeterminableWhenComparisonFailsOnTaggedCommit(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadContentWarnStep(t)

	const tag = "backend-v2.1.7"
	f, released := contentBackend.newRepo(t, tools, "2.1.7")
	f.tag(tag, released)
	f.cloneAt(released)

	result := f.run(step, contentWarnEnv(tag, []string{":(bogus)infra/photo-resources.yaml"}))
	requireExitCode(t, result, 0)
	requireOutputLines(t, result, warningCommand)
	requireContains(t, result.Stdout[0], "warning 的內容", "無法比對")
	if output := strings.Join(result.Stdout, "\n") + "\n" + result.Stderr; strings.Contains(output, "已包含") {
		t.Errorf("比對指令失敗時不能說 tag 「已包含」這次的內容 (沒有比對出任何結果)，實際輸出：%v", result)
	}
}

// spectra-scenario: delivery-pipelines / Warn when a released version's deployed content changed
// spectra-scenario: delivery-pipelines / Warn when a released version's deployed content changed / A fix merged after the last check before the release tag
// TestContentWarnListsFixMergedAfterLastCheckBeforeReleaseTag 實際執行 Warn if deployed content changed since the release tag 步驟，涵蓋 Example A fix merged after the last check before the release tag：
// A 把 Go 版號改成 1.0.7，A 的 release 在最後一次取得 main 時還沒有 B，所以 backend-go-v1.0.7 建在 A；B 之後才合併，維持 1.0.7 並改了 apps/backend-go/article.go。
// B 的 run 看到 tag 就略過 (clone 的 HEAD 是 B，tag 所在的 A 是 B 的祖先，tag 比較舊)：結束碼 0、剛好一行 ::warning:: 寫出 backend-go-v1.0.7，再列出 apps/backend-go/article.go，
// 維運者看得到這個還沒部署的修正，再 bump 一次版號即可部署。
func TestContentWarnListsFixMergedAfterLastCheckBeforeReleaseTag(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadContentWarnStep(t)

	const tag = "backend-go-v1.0.7"
	f, _ := contentBackendGo.newRepo(t, tools, "1.0.6")
	a := contentBackendGo.bump(f, "1.0.7")
	f.tag(tag, a)
	b := f.commit("B: change the Go source under the same version, merged after the last check before the tag", map[string]string{contentGoArticleFile: contentChangedContent})
	f.cloneAt(b)

	requireWarnsAbout(t, f.run(step, contentWarnEnv(tag, contentBackendGo.deployContent)), tag, []string{contentGoArticleFile})
}

// contentReleaseLine 是 release 比對步驟的一條發版線案例的共同欄位：發版線與 A 之前已發布的版號、A 宣告的版號。
type contentReleaseLine struct {
	// name 是子測試名稱。
	name string
	// line 是這個案例使用的發版線。
	line contentLine
	// previous 是 A 之前已發布的版號。
	previous string
	// bumped 是 A 宣告的版號，也是 release 比對步驟的 VERSION (這次部署的版號)；沒有特別說明時，B 維持同一個版號。
	bumped string
}

// contentReleaseLines 是 release 比對步驟要涵蓋的三條發版線：Python、Go 與平台。
var contentReleaseLines = []contentReleaseLine{
	{"backend", contentBackend, "2.1.7", "2.1.8"},
	{"backend_go", contentBackendGo, "1.0.6", "1.0.7"},
	{"platform", contentPlatform, "1.0.0", "1.0.1"},
}

// TestContentReleaseVerifyPassesWhenContentMatchesMain 實際執行 release job 的 Verify deployed content still matches main before release 步驟：
// A 是 main 最新的 commit (版號和部署內容都和 origin/main 相同)，三條發版線都以結束碼 0 結束，標準輸出剛好一行一般文字，沒有任何 workflow 命令；接著 release job 才建立 tag 與 Release。
// 步驟的 env 帶這次部署的版號 (VERSION，也就是 A 宣告的版號) 與這條發版線的版號檔路徑與讀取方式 (見 contentReleaseEnv)。
// 這一項沒有單獨的 spec 情境，是 design 的 Behavior (版號相同而且內容相同：輸出一行一般文字，以 0 結束)。
func TestContentReleaseVerifyPassesWhenContentMatchesMain(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadContentReleaseVerifyStep(t)

	for _, c := range contentReleaseLines {
		t.Run(c.name, func(t *testing.T) {
			f, _ := c.line.newRepo(t, tools, c.previous)
			a := c.line.bump(f, c.bumped)
			f.cloneAt(a)

			result := f.run(step, contentReleaseEnv(c.line, c.bumped, c.line.deployContent))
			requireExitCode(t, result, 0)
			requireOnePlainLine(t, result)
		})
	}
}

// spectra-scenario: delivery-pipelines / Do not create the release when main changed during the deployment
// spectra-scenario: delivery-pipelines / Do not create the release when main changed during the deployment / A Go fix merged during the stack update
// TestContentReleaseVerifyFailsWhenMainChangedDuringDeployment 實際執行 release job 的 Verify deployed content still matches main before release 步驟：
// A 的部署通過了兩次比對並更新了 stack，之後、release job 建立 tag 之前，main 上才合併了 B (同一個版號、不同的部署內容)，
// 所以 release job 的 HEAD 是 A，origin/main 是 B；步驟必須失敗：結束碼 1、剛好一行 ::error::，再逐行列出 B 改的檔案 (只列部署內容裡的檔案，B 同時改的測試檔不列)，
// 步驟自己不建立任何 tag；B 的 run 之後執行時 B 就是 main 最新的 commit，部署內容相同，步驟通過。
// 第一個案例就是 Example A Go fix merged during the stack update：A 把 Go 版號改成 1.0.7，B 維持 1.0.7，只改 apps/backend-go/article.go，
// 沒有任何 backend-go-v1.0.7 tag，列出的檔案只有 apps/backend-go/article.go；其他案例確認 Python、只新增 apps/backend/Dockerfile.dockerignore 與平台發版線也照樣生效。
func TestContentReleaseVerifyFailsWhenMainChangedDuringDeployment(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadContentReleaseVerifyStep(t)

	// cases 是 B 改了部署內容的幾種情況
	cases := []struct {
		// name 是子測試名稱。
		name string
		// release 是這個案例使用的發版線與版號。
		release contentReleaseLine
		// changed 是 B 改的檔案 (路徑 -> 新內容)。
		changed map[string]string
		// want 是步驟預期列出的檔案：B 改的檔案之中，屬於部署內容的那些。
		want []string
	}{
		{
			name:    "go_fix_during_stack_update",
			release: contentReleaseLines[1],
			changed: map[string]string{contentGoArticleFile: contentChangedContent},
			want:    []string{contentGoArticleFile},
		},
		{
			name:    "backend_template_and_source",
			release: contentReleaseLines[0],
			changed: map[string]string{
				"infra/photo-resources.yaml":         contentChangedContent,
				contentBackendSourceFile:             contentChangedContent,
				"apps/backend/tests/test_workers.py": contentChangedContent,
			},
			want: []string{"infra/photo-resources.yaml", contentBackendSourceFile},
		},
		{
			name:    "backend_dockerfile_dockerignore_added",
			release: contentReleaseLines[0],
			changed: map[string]string{
				contentBackendDockerfileDockerignore: "src/ignored.py\n",
			},
			want: []string{contentBackendDockerfileDockerignore},
		},
		{
			name:    "platform_parameter_fix",
			release: contentReleaseLines[2],
			changed: map[string]string{platformAPIGatewayParameterFile: "{\"fixed\": true}\n"},
			want:    []string{platformAPIGatewayParameterFile},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			line := c.release.line
			env := contentReleaseEnv(line, c.release.bumped, line.deployContent)
			f, _ := line.newRepo(t, tools, c.release.previous)
			a := line.bump(f, c.release.bumped)
			b := f.commit("B: change the deployed content under the same version", c.changed)
			f.cloneAt(a)

			// A 的 release job：main 上已經有 B (版號相同)，部署內容不同，步驟失敗，不能繼續建立 tag
			requireContentMismatch(t, f.run(step, env), c.want)
			if tags := f.git(f.clone, "tag", "--list"); tags != "" {
				t.Errorf("比對步驟不能建立任何 tag，實際有 %q", tags)
			}

			// B 的 release job：B 就是 main 最新的 commit，部署內容相同，步驟通過
			f.git(f.clone, "checkout", "--quiet", "--detach", b)
			result := f.run(step, env)
			requireExitCode(t, result, 0)
			requireOnePlainLine(t, result)
		})
	}
}

// spectra-scenario: delivery-pipelines / Release the deployed version when main moved to a newer version
// spectra-scenario: delivery-pipelines / Release the deployed version when main moved to a newer version / A Go version bump merged during the stack update
// TestContentReleaseVerifyPassesWhenMainMovedToNewerVersion 實際執行 release job 的 Verify deployed content still matches main before release 步驟，涵蓋 Example A Go version bump merged during the stack update：
// A 把 Go 版號改成 1.0.7 並完成部署，之後、release job 取得 main 之前，main 上才合併了 B：B 把版號改成 1.0.8，同時改了 apps/backend-go/article.go；
// clone 是在 B 合併之前建立的 (HEAD 是 A，clone 裡的 origin/main 還是 A)，所以步驟必須自己重新取得 origin/main 才看得到 B。
// main 宣告的版號 (1.0.8) 和這次部署的版號 (VERSION=1.0.7) 不同：這次部署的內容已經在正式環境，較新的版號由 B 自己的 run 部署，
// 所以步驟照常放行：結束碼 0、沒有任何 workflow 命令 (不是 ::error::)、標準輸出剛好一行一般文字，寫出 main 宣告的版號 1.0.8，而且不比對部署內容 (B 改了部署內容，仍然放行)，
// 接著 release job 才在 A 上建立 backend-go-v1.0.7 的 tag 與 Release；步驟自己不建立任何 tag。另外兩個案例確認 Python 與平台兩條發版線也照樣放行。
func TestContentReleaseVerifyPassesWhenMainMovedToNewerVersion(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadContentReleaseVerifyStep(t)

	// cases 是 main 改用較新版號的幾種情況
	cases := []struct {
		// name 是子測試名稱。
		name string
		// release 是這個案例使用的發版線與版號 (bumped 是 A 的版號，也就是這次部署的版號)。
		release contentReleaseLine
		// next 是 B 宣告的較新版號，步驟必須把它寫出來。
		next string
		// changed 是 B 同時改的部署內容裡的一個檔案 (部署內容不同也不影響結果)。
		changed string
	}{
		{"go_version_bump_during_stack_update", contentReleaseLines[1], "1.0.8", contentGoArticleFile},
		{"backend_version_bump", contentReleaseLines[0], "2.1.9", contentBackendSourceFile},
		{"platform_version_bump", contentReleaseLines[2], "1.0.2", platformAPIGatewayParameterFile},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			line := c.release.line
			f, _ := line.newRepo(t, tools, c.release.previous)
			a := line.bump(f, c.release.bumped)
			f.cloneAt(a)
			// B 在 clone 建立之後才合併進 main：同時改版號與部署內容
			f.commit("B: bump the version and change the deployed content", map[string]string{
				line.versionFile: line.renderVersion(c.next),
				c.changed:        contentChangedContent,
			})

			result := f.run(step, contentReleaseEnv(line, c.release.bumped, line.deployContent))
			requireExitCode(t, result, 0)
			requireOnePlainLine(t, result)
			requireContains(t, result.Stdout[0], "說明 main 已改用較新版號的那一行", c.next)
			if tags := f.git(f.clone, "tag", "--list"); tags != "" {
				t.Errorf("比對步驟不能建立任何 tag (tag 由後面的 Create release 建立)，實際有 %q", tags)
			}
		})
	}
}

// contentRerunHistory 建立 Go 發版線「A、B 宣告同一個版號、C 改用新版號」的歷史，回傳 repo，clone 的 HEAD 是 A 或 B：
// 第一個 commit 宣告 1.0.6；A 把版號改成 1.0.7；B 維持 1.0.7，改了 apps/backend-go/article.go；C 把版號改成 1.0.8 (只改版號)。
// clone 在 HEAD 要停的 commit 建好之後，後面的 commit 才合併進 main，所以步驟必須自己重新取得 origin/main 才看得到它們。
// clonesAtB 是 true 時 HEAD 是 B，false 時 HEAD 是 A。
func contentRerunHistory(t *testing.T, tools scriptTools, clonesAtB bool) *repoFixture {
	t.Helper()
	f, _ := contentBackendGo.newRepo(t, tools, "1.0.6")
	a := contentBackendGo.bump(f, "1.0.7")
	if !clonesAtB {
		f.cloneAt(a)
	}
	b := f.commit("B: change the Go source under the same version", map[string]string{contentGoArticleFile: contentChangedContent})
	if clonesAtB {
		f.cloneAt(b)
	}
	contentBackendGo.bump(f, "1.0.8")
	return f
}

// spectra-scenario: delivery-pipelines / Do not release a superseded commit when only the release is re-run
// spectra-scenario: delivery-pipelines / Do not release a superseded commit when only the release is re-run / Re-run an older Go release after the version moved on
// TestContentReleaseVerifyChecksLastSameVersionCommitWhenOnlyReleaseIsRerun 實際執行 release job 的 Verify deployed content still matches main before release 步驟，涵蓋 Example Re-run an older Go release after the version moved on：
// A、B 都宣告 apps/backend-go/VERSION 1.0.7，B 改了 apps/backend-go/article.go，A 與 B 的部署都更新了 stack，兩個 release 都沒有建立 tag，C 之後把版號改成 1.0.8；
// 這時只重跑 release (RUN_ATTEMPT 是 2，DEPLOY_RUN_ATTEMPT 是 1)：main 的版號 (1.0.8) 和這次部署的版號 (1.0.7) 不同，但不能直接放行，
// 因為上一次部署之後，同一個版號可能已經由較新的 commit 部署過，這次的 commit 不一定是這個版號最後一次部署的。
// 步驟改成比對「main 上仍宣告 1.0.7 的最後一個 commit (B)」和 HEAD 的部署內容：
//   - HEAD 是 A：和 B 的部署內容不同，結束碼 1、剛好一行 ::error::，列出 apps/backend-go/article.go，不建立 tag；
//   - HEAD 是 B：B 就是仍宣告 1.0.7 的最後一個 commit，部署內容相同，結束碼 0，沒有任何 workflow 命令，接著 release job 才在 B 上建立 tag。
func TestContentReleaseVerifyChecksLastSameVersionCommitWhenOnlyReleaseIsRerun(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadContentReleaseVerifyStep(t)
	env := contentReleaseRerunEnv(contentBackendGo, "1.0.7", contentBackendGo.deployContent)

	t.Run("head_is_a", func(t *testing.T) {
		f := contentRerunHistory(t, tools, false)

		requireContentMismatch(t, f.run(step, env), []string{contentGoArticleFile})
		if tags := f.git(f.clone, "tag", "--list"); tags != "" {
			t.Errorf("比對步驟不能建立任何 tag，實際有 %q", tags)
		}
	})
	t.Run("head_is_b", func(t *testing.T) {
		f := contentRerunHistory(t, tools, true)

		result := f.run(step, env)
		requireExitCode(t, result, 0)
		requireNoWorkflowCommands(t, result)
	})
}

// TestContentReleaseVerifyPassesWhenOnlyReleaseIsRerunWithoutLaterFix 確認只重跑 release 時，main 改用新版號之後沒有「同一個版號的內容修正」，照常放行：
// A 宣告 1.0.7 並完成部署 (release 沒有建立 tag)，之後 main 上只有 C：把版號改成 1.0.8，同時改了 apps/backend-go/article.go (屬於 1.0.8 的內容，不是 1.0.7 的修正)；
// 只重跑 release (RUN_ATTEMPT 是 2，DEPLOY_RUN_ATTEMPT 是 1)，HEAD 是 A：main 上沒有任何仍宣告 1.0.7 的 commit，比對的對象就是 HEAD 自己，部署內容相同，
// 結束碼 0，沒有任何 workflow 命令，接著 release job 才在 A 上建立 tag；步驟必須自己重新取得 origin/main，C 是 clone 建好之後才合併的。
// 這一項沒有對應的 spec 情境，是 design 的 Behavior (只重跑 release：沒有仍宣告這個版號的後續 commit 時，比對 HEAD 自己)。
func TestContentReleaseVerifyPassesWhenOnlyReleaseIsRerunWithoutLaterFix(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadContentReleaseVerifyStep(t)

	f, _ := contentBackendGo.newRepo(t, tools, "1.0.6")
	a := contentBackendGo.bump(f, "1.0.7")
	f.cloneAt(a)
	f.commit("C: bump the version and change the Go source", map[string]string{
		contentBackendGo.versionFile: contentBackendGo.renderVersion("1.0.8"),
		contentGoArticleFile:         contentChangedContent,
	})

	result := f.run(step, contentReleaseRerunEnv(contentBackendGo, "1.0.7", contentBackendGo.deployContent))
	requireExitCode(t, result, 0)
	requireNoWorkflowCommands(t, result)
}

// spectra-scenario: delivery-pipelines / Release the deployed version when main moved to a newer version
// TestContentReleaseVerifyPassesInSameAttemptWhenMainMovedPastSameVersionFix 確認 release 和 deploy 在同一次執行 (RUN_ATTEMPT 與 DEPLOY_RUN_ATTEMPT 都是 1) 時，
// 就算 main 上有同一個版號的內容修正 (B)，之後版號又改成 1.0.8 (C)，仍然照常放行：
// 歷史和 TestContentReleaseVerifyChecksLastSameVersionCommitWhenOnlyReleaseIsRerun 相同，HEAD 是 A，環境變數只有執行次數不同。
// 同一條發版線的 run 在 concurrency group 裡依序執行，這次的部署到 release 之間不會有別的 run 更新 stack，這次就是 1.0.7 最後一次部署，
// 所以結束碼 0、沒有 ::error::、標準輸出剛好一行一般文字，寫出 main 宣告的版號 1.0.8，不比對內容；接著 release job 才在 A 上建立 tag。
func TestContentReleaseVerifyPassesInSameAttemptWhenMainMovedPastSameVersionFix(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadContentReleaseVerifyStep(t)

	f := contentRerunHistory(t, tools, false)

	result := f.run(step, contentReleaseEnv(contentBackendGo, "1.0.7", contentBackendGo.deployContent))
	requireExitCode(t, result, 0)
	requireOnePlainLine(t, result)
	requireContains(t, result.Stdout[0], "說明 main 已改用較新版號的那一行", "1.0.8")
}

// spectra-scenario: delivery-pipelines / Do not create the release when main changed during the deployment
// TestContentReleaseVerifyFetchesMainItself 確認 release job 的比對步驟自己重新取得 origin/main，不依賴前面的步驟取得的結果：
// release job 的 Verify commit is on main 步驟早就取得過 origin/main，之後 Generate release notes 要數分鐘，這段時間 main 可能已經前進。
// 臨時 repo 的 clone 是在 B 合併進 main 之前建立的 (比對通過，版號與部署內容都相同)，之後 B (同一個版號、不同的部署內容) 才合併進 main，clone 裡的 origin/main 還是舊的；
// 同一個步驟再跑一次必須失敗：結束碼 1、剛好一行 ::error::，列出 B 改的檔案。沒有重新 fetch 的腳本會拿舊的 origin/main 比對，結果仍然是通過，這個測試會失敗。
func TestContentReleaseVerifyFetchesMainItself(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadContentReleaseVerifyStep(t)

	env := contentReleaseEnv(contentBackendGo, "1.0.7", contentBackendGo.deployContent)
	f, _ := contentBackendGo.newRepo(t, tools, "1.0.6")
	a := contentBackendGo.bump(f, "1.0.7")
	f.cloneAt(a)

	// 比對通過的時間點：main 就是 A，版號與部署內容都相同
	before := f.run(step, env)
	requireExitCode(t, before, 0)
	requireOnePlainLine(t, before)

	// 之後 B 合併進 main：clone 還沒有取得它
	f.commit("B: fix the Go source under the same version", map[string]string{contentGoArticleFile: contentChangedContent})
	after := f.run(step, env)
	requireContentMismatch(t, after, []string{contentGoArticleFile})
}

// TestContentReleaseVerifyIgnoresFilesOutsideDeployedContent 確認 main 上較新的 commit (B) 只改部署內容之外的檔案時，release job 的比對步驟照樣通過 (結束碼 0，一行一般文字，沒有 ::error::)，
// 才會繼續建立 tag 與 Release：只改測試、文件或測試環境參數檔，正式環境的內容沒有落後。
// 第一個案例是 A bump apps/backend-go/VERSION 到 1.0.7，B 維持 1.0.7，只改 apps/backend-go/article_test.go；
// 另外兩個案例確認 Python (測試與說明文件) 與平台 (測試環境的參數檔) 的部署內容之外的檔案也不算。
// 這一項沒有單獨的 spec 情境，是 design 的 Behavior (版號相同，只改部署內容之外的檔案時比對相同)。
func TestContentReleaseVerifyIgnoresFilesOutsideDeployedContent(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadContentReleaseVerifyStep(t)

	// cases 是 B 只改部署內容之外的檔案的幾種情況
	cases := []struct {
		// name 是子測試名稱。
		name string
		// release 是這個案例使用的發版線與版號。
		release contentReleaseLine
		// changed 是 B 改的檔案 (路徑 -> 新內容)，都在部署內容之外。
		changed map[string]string
	}{
		{
			name:    "go_test_file",
			release: contentReleaseLines[1],
			changed: map[string]string{contentGoArticleTestFile: contentChangedContent},
		},
		{
			name:    "backend_tests_and_documents",
			release: contentReleaseLines[0],
			changed: map[string]string{
				"apps/backend/tests/test_workers.py": contentChangedContent,
				"apps/backend/README.md":             contentChangedContent,
			},
		},
		{
			name:    "platform_test_parameters",
			release: contentReleaseLines[2],
			changed: map[string]string{
				platformAPIGatewayTestParameterFile:   contentChangedContent,
				platformPhotoStorageTestParameterFile: contentChangedContent,
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			line := c.release.line
			f, _ := line.newRepo(t, tools, c.release.previous)
			a := line.bump(f, c.release.bumped)
			f.commit("B: change only files outside the deployed content", c.changed)
			f.cloneAt(a)

			result := f.run(step, contentReleaseEnv(line, c.release.bumped, line.deployContent))
			requireExitCode(t, result, 0)
			requireOnePlainLine(t, result)
		})
	}
}

// TestContentReleaseVerifyFailsWhenMainVersionIsUnreadable 確認 origin/main 的版號檔讀不到三段版號時，release job 的比對步驟失敗 (這一項沒有對應的 spec 情境，是 design 的 Behavior)：
// 讀不到版號就不知道 main 是不是改用了新的版號，不能放行也不能比對內容；結束碼 1，標準輸出剛好一行 ::error::，不列檔案 (這個失敗可以排除原因後重跑)。
// 臨時 repo 的 clone 是在 B 合併之前建立的，步驟必須自己重新取得 origin/main 才看得到 B 把版號檔改壞；VERSION 是 A 宣告的版號。四個案例：
//   - Go 的 VERSION 第一行改成 not-a-version；
//   - Python 的 pyproject.toml 把 version 改成單引號 (版號必須以雙引號書寫，單引號讀不到)；
//   - 平台的 VERSION 寫成 v1.0.2 (多了 v，不是 X.Y.Z 三段)；
//   - Go 的 VERSION 被 main 刪掉 (git 讀不到這個檔案)。
func TestContentReleaseVerifyFailsWhenMainVersionIsUnreadable(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadContentReleaseVerifyStep(t)

	// cases 是 main 上版號檔讀不到版號的幾種情況
	cases := []struct {
		// name 是子測試名稱。
		name string
		// release 是這個案例使用的發版線與版號 (bumped 是 A 的版號，也就是這次部署的版號)。
		release contentReleaseLine
		// content 是 B 把版號檔改成的內容；deleted 是 true 時不使用。
		content string
		// deleted 表示 B 把版號檔刪掉，而不是改內容。
		deleted bool
	}{
		{name: "go_not_a_version", release: contentReleaseLines[1], content: "not-a-version\n"},
		{name: "backend_single_quoted_version", release: contentReleaseLines[0], content: "[project]\nname = \"backend\"\nversion = '2.1.9'\n"},
		{name: "platform_v_prefix", release: contentReleaseLines[2], content: "v1.0.2\n"},
		{name: "go_version_file_deleted", release: contentReleaseLines[1], deleted: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			line := c.release.line
			f, _ := line.newRepo(t, tools, c.release.previous)
			a := line.bump(f, c.release.bumped)
			f.cloneAt(a)
			// B 在 clone 建立之後才合併進 main：把版號檔改壞或刪掉
			if c.deleted {
				f.commit("B: delete the version file", nil, line.versionFile)
			} else {
				f.commit("B: break the version file", map[string]string{line.versionFile: c.content})
			}

			result := f.run(step, contentReleaseEnv(line, c.release.bumped, line.deployContent))
			requireExitCode(t, result, 1)
			requireOutputLines(t, result, contentErrorCommand)
		})
	}
}

// TestContentReleaseVerifyFailsWhenComparisonFails 確認 release job 的比對步驟在無法比對時也失敗，不會放行去建立 tag (這一項沒有對應的 spec 情境，是 design 的 Behavior)：
//   - 取得 origin/main 失敗：clone 的 origin 指向不存在的位置，步驟必須以結束碼 1 結束，標準輸出剛好一行 ::error::，不能拿 clone 裡舊的 origin/main 比對之後放行；
//   - 比對指令失敗 (結束碼不是 0 或 1)：部署內容裡有 git 不認得的 pathspec 寫法 (:(bogus)…，git 結束碼 128)，步驟必須以結束碼 1 結束，標準輸出剛好一行 ::error::，不列檔案；
//   - 沒有部署內容的路徑 (DEPLOY_CONTENT_PATHS 是空字串)：不能拿「沒有路徑」去比對 (沒有 pathspec 的比對會變成整棵樹，結果沒有意義)，同樣以結束碼 1 結束，剛好一行 ::error::。
//
// 每一種情況都確認標準錯誤沒有任何以 :: 開頭的行 (GitHub 對標準錯誤的每一行也會解析 workflow 命令，例如 set -x 印出的指令)。
func TestContentReleaseVerifyFailsWhenComparisonFails(t *testing.T) {
	tools := requireScriptTools(t)
	step := loadContentReleaseVerifyStep(t)

	t.Run("fetch_fails", func(t *testing.T) {
		f, a := contentBackendGo.newRepo(t, tools, "1.0.7")
		f.cloneAt(a)
		f.git(f.clone, "remote", "set-url", "origin", filepath.Join(f.root, "no-such-origin"))

		result := f.run(step, contentReleaseEnv(contentBackendGo, "1.0.7", contentBackendGo.deployContent))
		requireExitCode(t, result, 1)
		requireOutputLines(t, result, contentErrorCommand)
	})
	t.Run("invalid_pathspec", func(t *testing.T) {
		f, a := contentBackendGo.newRepo(t, tools, "1.0.7")
		f.cloneAt(a)

		result := f.run(step, contentReleaseEnv(contentBackendGo, "1.0.7", []string{":(bogus)apps/backend-go"}))
		requireExitCode(t, result, 1)
		requireOutputLines(t, result, contentErrorCommand)
	})
	t.Run("no_content_paths", func(t *testing.T) {
		f, a := contentBackendGo.newRepo(t, tools, "1.0.7")
		f.cloneAt(a)

		result := f.run(step, contentReleaseEnv(contentBackendGo, "1.0.7", nil))
		requireExitCode(t, result, 1)
		requireOutputLines(t, result, contentErrorCommand)
	})
}
