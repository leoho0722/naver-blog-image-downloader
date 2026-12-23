package workflows

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
	"gopkg.in/yaml.v3"
)

// 這個檔案的測試檢查 .github/workflows/web-cd.yml，也就是 Web CD 的呼叫端。它和另外三條發版線是同一個形狀：
//   - 只由 Web CI 在 main 完成後觸發 (workflow_run)，workflow 層級 permissions: {}，concurrency 的 group 和 Platform CD 同一個寫法
//     (符合來源條件時是 web-cd，不符合時是 web-cd-skipped-<run_id>)，不取消進行中的 run；
//   - 三個 job 依序是 version、pages、release：
//     version 判斷版號 (步驟逐字沿用 deploy-component.yml build job 的版號關卡，另外加上 Declare deployed content 與 Node.js 的交叉比對)，
//     pages 以 uses 呼叫 deploy-pages.yml 建置並部署 GitHub Pages，release 以 uses 呼叫 release-component.yml 建立 tag 與 Release；
//   - pages 與 release 只在 version 判斷版號還沒有 tag (skip 是 false) 時執行，release 要等 pages 成功才執行。
//
// pages 與 release 所呼叫的 reusable workflow 本身 (介面、步驟與權限) 由 deploy_pages_test.go 與 release_component_test.go 檢查，這裡只檢查 Web CD 傳進去的值；
// 版號關卡的步驟實際怎麼判斷、輸出什麼，由 build job 那一份的行為測試檢查，這裡確認 Web CD 的步驟和它逐字相同 (連註解也一樣)，兩份不會悄悄分岔。
// 看守的是安全邊界：pages 只拿到指名的兩個 secret，release 只拿到指名的四個 LKAI_* secret，workflow 層級不授予任何權限，version 只有唯讀。

const (
	// webCDFile 是 Web CD workflow 的檔名。
	webCDFile = "web-cd.yml"
	// webCIFile 是 Web CI workflow 的檔名，Web CD 以它的 name 當觸發來源。
	webCIFile = "web-ci.yml"
	// webCDVersionFile 是 version job 讀取版號的檔案，以 repo 根目錄起算。
	webCDVersionFile = "apps/web/package.json"
	// webCDVersionJob 是 Web CD 的第一個 job：判斷版號、決定要不要部署與發版。
	webCDVersionJob = "version"
	// webCDPagesJob 是 Web CD 的第二個 job：以 uses 呼叫 deploy-pages.yml，建置並部署 GitHub Pages。
	webCDPagesJob = "pages"
	// webCDReleaseJob 是 Web CD 的第三個 job：以 uses 呼叫 release-component.yml，建立 tag 與 Release。
	webCDReleaseJob = "release"
	// webCDRunsOn 是 version job 的執行環境：ubuntu，不必開 macOS runner 就能判斷版號。
	webCDRunsOn = "ubuntu-latest"
	// webCDSkipClause 是 pages 與 release 的 if 在四個來源條件之外多的條件：version job 判斷 tag 還不存在 (skip 是 false) 才部署與發版。
	webCDSkipClause = "needs.version.outputs.skip == 'false'"
	// webCDVerifyContentCondition 是 Verify deployed content matches main 步驟的 if：版號步驟輸出 skip 是 false (要部署) 時才比對部署內容，和 build job 相同。
	webCDVerifyContentCondition = "steps.version.outputs.skip == 'false'"
	// webCDQualifiedGroup 是合格的 run (符合來源條件) 在 concurrency.group 運算式裡使用的 group 字面值。
	// 它和 Backend CD 的 backend-cd、Backend Go CD 的 backend-go-cd、Platform CD 的 platform-cd 都不同，各條發版線各自序列化，互不等待。
	webCDQualifiedGroup = "'web-cd'"
	// webCDSkippedGroup 是不合格的 run 使用的 group 運算式：帶上 github.run_id，讓每個不合格的 run 各自一組，不會取代任何 run。
	webCDSkippedGroup = "format('web-cd-skipped-{0}', github.run_id)"
	// webCDTagAssignment 是 Extract version and check release tag 步驟組出 tag 名稱的指令：呼叫端傳入的前綴 (web-v) 加上版號，所以 tag 是 web-v<版號>。
	webCDTagAssignment = "TAG=${TAG_PREFIX}${VERSION}"
	// webCDVersionStepID 是版號步驟 (Extract version and check release tag) 的 id：version job 的 skip、tag、version 三個輸出都取自這個步驟。
	webCDVersionStepID = "version"
	// webCDInputsStepID 是 Declare deployed content 步驟的 id：刻意和 deploy-component.yml 驗證輸入的步驟同名 (inputs)，
	// 這樣取用部署內容的步驟，env 的運算式 (steps.inputs.outputs.deploy_content_paths) 才能逐字相同。
	webCDInputsStepID = "inputs"
	// webCDVersionStepExpression 是 version job 的版號步驟輸出版號的運算式 (不含 ${{ }})：Node.js 的交叉比對步驟取它當 sed 讀到的版號。
	webCDVersionStepExpression = "steps.version.outputs.version"
	// webCDCheckoutStepName 是 version job 取出觸發 commit 的步驟名稱，也是 build job 同一個步驟的名稱。
	webCDCheckoutStepName = "Checkout code"
	// webCDVerifyMainStepName 是確認 commit 位於 main 的步驟名稱，也是 build job 同一個步驟的名稱。
	webCDVerifyMainStepName = "Verify commit is on main"
	// webCDDeclareStepName 是 Web 把部署內容寫到輸出 deploy_content_paths 的步驟名稱 (Web 沒有 stacks，所以直接寫死)。
	webCDDeclareStepName = "Declare deployed content"
	// webCDExtractStepName 是讀版號並判斷 tag 是否已存在的步驟名稱，也是 build job 同一個步驟的名稱。
	webCDExtractStepName = "Extract version and check release tag"
	// webCDCrossCheckStepName 是以 Node.js 再讀一次版號、和 sed 讀到的值交叉比對的步驟名稱。
	webCDCrossCheckStepName = "Cross-check web version with Node.js"
	// webCDDeployContentPathsOutput 是 Declare deployed content 步驟與 version job 輸出部署內容的名稱：多行，每行一個 git pathspec。
	webCDDeployContentPathsOutput = "deploy_content_paths"
)

// webCDJobs 是 Web CD 依序擁有的三個 job，不多也不少：version 先判斷版號，pages 部署 GitHub Pages，release 才建立 tag 與 Release。
var webCDJobs = []string{webCDVersionJob, webCDPagesJob, webCDReleaseJob}

// webCDVersionStepNames 是 version job 依序擁有的九個步驟名稱，不多也不少 (design 的步驟 1 到 7，第 7 項包含三個略過時才執行的步驟)。
var webCDVersionStepNames = []string{
	webCDCheckoutStepName,
	webCDVerifyMainStepName,
	webCDDeclareStepName,
	webCDExtractStepName,
	webCDCrossCheckStepName,
	backendVerifyContentStepName,
	backendReportStepName,
	backendWarnStepName,
	backendWarnContentStepName,
}

// webCDVerbatimStepNames 是 Web CD version job 裡必須和 deploy-component.yml build job 的同名步驟逐字相同的六個步驟：
// run 腳本、if、id 與 env 的名稱都相同，env 的值只有取自 deploy-component.yml 輸入的那幾個 (見 webCDLiteralEnv) 改成字面值。
var webCDVerbatimStepNames = []string{
	webCDVerifyMainStepName,
	webCDExtractStepName,
	backendVerifyContentStepName,
	backendReportStepName,
	backendWarnStepName,
	backendWarnContentStepName,
}

// webCDLiteralEnv 是 build job 的步驟 env 取自 deploy-component.yml 輸入 (${{ inputs.* }}) 的那幾個環境變數，在 Web CD 必須寫成的字面值 (design 的「Web 的版號關卡」)：
// Web CD 不是 reusable workflow，沒有 inputs 可以取。其他取自 steps.* 或 github.* 的 env 值，Web CD 必須和 build job 逐字相同。
var webCDLiteralEnv = map[string]string{
	"VERSION_FILE":      webCDVersionFile,
	"VERSION_FORMAT":    "package-json",
	"TAG_PREFIX":        "web-v",
	"ON_TAG_EXISTS":     "skip",
	"SKIP_NOTICE_PATHS": "apps/web",
}

// webCDDeployContentPaths 是 Web 的部署內容 (design 的「Web 的部署內容」)，也就是 Declare deployed content 輸出的 deploy_content_paths：
// 四行 git pathspec，整個 apps/web 扣掉不會進到建置結果的測試、說明與範例環境檔。
var webCDDeployContentPaths = []string{
	// 整個 Web 的原始碼目錄 (vite.config.ts、package.json、pnpm-lock.yaml、index.html、public、src 等都會影響建置結果)
	"apps/web",
	// 測試檔都放在這裡，不會進到建置結果
	":(exclude)apps/web/src/__tests__",
	// 給 AI 工具讀的說明文件，不會進到建置結果
	":(exclude)apps/web/CLAUDE.md",
	// 環境變數的範例檔，不會進到建置結果
	":(exclude)apps/web/.env.example",
}

// webCDVersionOutputs 是 version job 的五個輸出 (名稱 -> 運算式)，不多也不少：skip、tag、version 取自版號步驟，部署內容取自 Declare deployed content 步驟，
// run_attempt 是版號關卡這次是第幾次執行 (github.run_attempt)：pages job 把它傳給 deploy-pages.yml，讓它拒絕沿用較早一次執行的版號關卡 (見 webCDPagesCallWith)。
var webCDVersionOutputs = map[string]string{
	"skip":                 "${{ steps.version.outputs.skip }}",
	"tag":                  "${{ steps.version.outputs.tag }}",
	"version":              "${{ steps.version.outputs.version }}",
	"deploy_content_paths": "${{ steps.inputs.outputs.deploy_content_paths }}",
	"run_attempt":          "${{ github.run_attempt }}",
}

// webCDPagesCallWith 是 pages job 以 with 傳給 deploy-pages.yml 的輸入，剛好一個 (鍵是輸入名稱，值是傳入的值)：
// version_run_attempt 取自 version job 的輸出 run_attempt。deploy-pages.yml 的兩個 job 都拿它和自己這次的 github.run_attempt 比對，
// 不同就在建置與部署之前失敗，所以「只重跑失敗的 job」沿用較早一次執行的版號關卡時，不會把網站換成較舊的內容。
var webCDPagesCallWith = map[string]string{
	"version_run_attempt": "${{ needs.version.outputs.run_attempt }}",
}

// webCDPagesPermissions 是 pages job 授予被呼叫的 deploy-pages.yml 的權限，剛好這四個 (權限只能沿呼叫鏈維持或縮小，少了會讓被呼叫的 job 無法啟動，多了就是多授權)：
// contents 與 packages 給建置的 job 讀 repo 與從 GitHub Packages 安裝 LeoKit，pages 與 id-token 給部署的 job。
var webCDPagesPermissions = map[string]string{
	"contents": "read",
	"packages": "read",
	"pages":    "write",
	"id-token": "write",
}

// webCDPagesSecrets 是 pages job 以指名方式傳入 deploy-pages.yml 的兩個 secret：建置網站時要用的 API 位址與 stage。
// 不使用 secrets: inherit，其他 secret (LKAI_* 金鑰、帳號 ID 等) 不會交給建置的程式。
var webCDPagesSecrets = []string{"VITE_API_BASE_URL", "VITE_API_STAGE"}

// webCDReleaseSecrets 是 release job 以指名方式傳入 release-component.yml 的四個 secret：lkai 撰寫 Release Notes 用的金鑰 (三個 API 金鑰與 Codex 的 access token)。
// 不使用 secrets: inherit，建置網站用的 secret 與帳號 ID 不會交給發版流程。
var webCDReleaseSecrets = []string{
	"LKAI_ANTHROPIC_API_KEY",
	"LKAI_OPENAI_API_KEY",
	"LKAI_GEMINI_API_KEY",
	"LKAI_CODEX_ACCESS_TOKEN",
}

// webCDReleaseCallWith 是 release job 以 with 傳給 release-component.yml 的九個輸入 (design 的表)：鍵是輸入名稱，值是傳入的值。
// 元件名稱、tag 前綴、Release Notes 路徑、版號檔與讀取方式是寫死的字面值 (release-component.yml 不檢查後兩者的格式，由這個測試逐值確認)，
// tag、版號與部署內容取自 version job 的輸出，部署時的執行次數取自 pages job 的輸出。
var webCDReleaseCallWith = map[string]string{
	"component_name":       "Web",
	"tag":                  "${{ needs.version.outputs.tag }}",
	"version":              "${{ needs.version.outputs.version }}",
	"tag_prefix":           "web-v",
	"release_notes_paths":  "apps/web",
	"version_file":         webCDVersionFile,
	"version_format":       "package-json",
	"deploy_content_paths": "${{ needs.version.outputs.deploy_content_paths }}",
	"deploy_run_attempt":   "${{ needs.pages.outputs.run_attempt }}",
}

// webCDInstallTools 是 version job 的步驟不能執行的程式：套件管理工具與語言環境的安裝指令。
// version job 只讀 repo、不安裝任何套件，也不執行 repo 裡的程式 (Node.js 的交叉比對是 node -e，不在這份清單內)。
var webCDInstallTools = []string{
	"npm", "npx", "pnpm", "yarn", "corepack", "pip", "pip3", "uv", "uvx", "poetry",
	"apt", "apt-get", "brew", "make", "python", "python3", "cargo", "gem", "bundle",
}

// webCDNodeEvalFlags 是 Node.js 直接執行一段程式文字 (不是執行檔案) 的選項：交叉比對只能用這種寫法，不能執行 repo 裡的檔案。
var webCDNodeEvalFlags = []string{"-e", "--eval", "-p", "--print"}

// webCDInputReference 比對 env 值裡的 inputs.<名稱> 引用 (前面不能是 . 或識別字字元，所以 steps.inputs.outputs 不算)：
// deploy-component.yml 的步驟取自它的輸入，Web CD 沒有這些輸入，必須改寫成字面值。
var webCDInputReference = regexp.MustCompile(`(^|[^.A-Za-z0-9_])inputs\.`)

// webCDProcessExit 比對 node 腳本裡以失敗結束的寫法 process.exit(1)。
var webCDProcessExit = regexp.MustCompile(`process\.exit\(\s*1\s*\)`)

// loadWebCD 載入 Web CD workflow，並解析有自己步驟的 job 的步驟 (回傳的 map 以 job 名稱為鍵)。
// 以 uses 呼叫別的 reusable workflow 的 job (pages 與 release) 沒有 steps，不解析：回傳的 map 沒有它們的鍵，取它們的步驟會得到空的清單。
func loadWebCD(t *testing.T) (*contract.Workflow, map[string][]stepView) {
	t.Helper()
	workflow := loadWorkflowFile(t, webCDFile)
	steps := make(map[string][]stepView, len(webCDJobs))
	for _, name := range webCDJobs {
		job := mustJob(t, workflow, name)
		if _, callsReusable := contract.Lookup(job, "uses"); callsReusable {
			continue
		}
		steps[name] = jobSteps(t, job, name)
	}
	return workflow, steps
}

// webCDBuildSteps 載入 deploy-component.yml 的 build job 的步驟：Web CD 的版號關卡要逐字沿用其中的幾個步驟。
func webCDBuildSteps(t *testing.T) []stepView {
	t.Helper()
	workflow := loadWorkflowFile(t, backendDeployWorkflowFile)
	return jobSteps(t, mustJob(t, workflow, "build"), "build")
}

// webCDWantClauses 回傳 job 的 if 必須剛好是的條件清單 (順序也相同)：四個來源條件，pages 與 release 再多一個「版號還沒有 tag」的條件。
func webCDWantClauses(jobName string) []string {
	clauses := slices.Clone(mainPushSourceClauses)
	if jobName != webCDVersionJob {
		clauses = append(clauses, webCDSkipClause)
	}
	return clauses
}

// webCDSourceClauses 回傳 job 的 if 條件切出的條件，去掉「版號還沒有 tag」的條件 (webCDSkipClause)：剩下的就是要和 concurrency.group 比對的來源條件。
func webCDSourceClauses(expression string) []string {
	return slices.DeleteFunc(conditionClauses(expression), func(clause string) bool {
		return clause == webCDSkipClause
	})
}

// webCDGroupProblems 檢查 Web CD 的 concurrency.group 的運算式，回傳所有不符規定的地方，空清單代表全部符合。
// 規則沿用 Platform CD (見 cdGroupProblems)：合格的 run 用字面值 web-cd，不合格的 run 用帶 github.run_id 的 format(...) 各自一組，
// 合格條件是 mainPushSourceClauses 那四個 (順序不拘)；另外要求不合格時的 group 名稱剛好是 web-cd-skipped-<run_id> (webCDSkippedGroup)。
func webCDGroupProblems(expression string) []string {
	problems := cdGroupProblems(expression, webCDQualifiedGroup, mainPushSourceClauses)
	if !strings.Contains(strings.Join(strings.Fields(expression), " "), webCDSkippedGroup) {
		problems = append(problems, fmt.Sprintf("不符合來源條件的 run 必須使用 %s 當 group (名稱是 web-cd-skipped-<run_id>，每個 run 各自一組)，實際的運算式是 %q", webCDSkippedGroup, expression))
	}
	return problems
}

// webCDFirstDifference 找出兩段腳本第一個不同的行，回傳說明文字 (放進失敗訊息，讓人不必自己對照兩份長腳本)。
func webCDFirstDifference(web, build string) string {
	// webLines 是 Web CD 那份腳本的每一行
	webLines := strings.Split(web, "\n")
	// buildLines 是 build job 那份腳本的每一行
	buildLines := strings.Split(build, "\n")
	for index := 0; index < max(len(webLines), len(buildLines)); index++ {
		if index >= len(webLines) {
			return fmt.Sprintf("Web CD 的腳本在第 %d 行就結束了，build job 的第 %d 行是 %q", index, index+1, buildLines[index])
		}
		if index >= len(buildLines) {
			return fmt.Sprintf("build job 的腳本在第 %d 行就結束了，Web CD 的第 %d 行是 %q", index, index+1, webLines[index])
		}
		if webLines[index] != buildLines[index] {
			return fmt.Sprintf("第 %d 行不同：Web CD 是 %q，build job 是 %q", index+1, webLines[index], buildLines[index])
		}
	}
	return "兩份腳本逐行比對相同"
}

// webCDRequireSameStep 確認 Web CD 的步驟 web 和 deploy-component.yml build job 的同名步驟 build 逐字相同：
// 都是 run 步驟，run 腳本 (連註解也一樣)、if、id、continue-on-error 與 working-directory 完全相同，env 的名稱完全相同；
// env 的值：build job 取自輸入 (inputs.*) 的那幾個必須是 webCDLiteralEnv 規定的字面值，其餘取自 steps.* 或 github.* 的值必須逐字相同。
func webCDRequireSameStep(t *testing.T, web, build stepView) {
	t.Helper()
	if web.Run == "" || web.Uses != "" {
		t.Errorf("步驟 %q 必須是 run 步驟 (和 build job 一樣)，實際的 uses 是 %q", web.Name, web.Uses)
		return
	}
	if web.Run != build.Run {
		t.Errorf("步驟 %q 的 run 腳本必須和 %s 的 build job 逐字相同 (連註解也一樣)：%s", web.Name, backendDeployWorkflowFile, webCDFirstDifference(web.Run, build.Run))
	}
	if web.If != build.If {
		t.Errorf("步驟 %q 的 if 必須和 build job 逐字相同 (%q)，實際是 %q", web.Name, build.If, web.If)
	}
	if web.ID != build.ID {
		t.Errorf("步驟 %q 的 id 必須和 build job 相同 (%q)，實際是 %q", web.Name, build.ID, web.ID)
	}
	if web.ContinueOnError != build.ContinueOnError {
		t.Errorf("步驟 %q 的 continue-on-error 必須和 build job 相同 (%q)，實際是 %q", web.Name, build.ContinueOnError, web.ContinueOnError)
	}
	if web.WorkingDirectory != build.WorkingDirectory {
		t.Errorf("步驟 %q 的 working-directory 必須和 build job 相同 (%q)，實際是 %q", web.Name, build.WorkingDirectory, web.WorkingDirectory)
	}

	if got, want := slices.Sorted(maps.Keys(web.Env)), slices.Sorted(maps.Keys(build.Env)); !slices.Equal(got, want) {
		t.Errorf("步驟 %q 的 env 名稱必須和 build job 完全相同 %q，實際是 %q", web.Name, want, got)
	}
	for _, name := range slices.Sorted(maps.Keys(build.Env)) {
		webValue, has := web.Env[name]
		if !has {
			continue
		}
		buildValue := build.Env[name]
		if !webCDInputReference.MatchString(buildValue) {
			if webValue != buildValue {
				t.Errorf("步驟 %q 的 env %s 必須和 build job 逐字相同 (%q)，實際是 %q", web.Name, name, buildValue, webValue)
			}
			continue
		}
		literal, known := webCDLiteralEnv[name]
		if !known {
			t.Errorf("build job 步驟 %q 的 env %s 取自輸入 (%q)，Web CD 沒有輸入可以取，卻沒有規定要寫成什麼字面值：請把它補進 webCDLiteralEnv", web.Name, name, buildValue)
			continue
		}
		if strings.TrimRight(webValue, "\n") != literal {
			t.Errorf("步驟 %q 的 env %s 必須是字面值 %q (build job 取自輸入)，實際是 %q", web.Name, name, literal, webValue)
		}
	}
}

// webCDNodeEvalCommands 回傳 run 裡以 Node.js 直接執行一段程式文字的指令 (node 加上 webCDNodeEvalFlags 的其中一個選項)。
func webCDNodeEvalCommands(run string) [][]string {
	var found [][]string
	for _, command := range findCommands(run, "node") {
		if slices.ContainsFunc(command[1:], func(token string) bool { return slices.Contains(webCDNodeEvalFlags, token) }) {
			found = append(found, command)
		}
	}
	return found
}

// webCDExitsWithFailure 判斷 run 有沒有以失敗結束的寫法：shell 的 exit 1，或 node 腳本裡的 process.exit(1)。
func webCDExitsWithFailure(run string) bool {
	return commandIndex(run, "exit", "1") >= 0 || webCDProcessExit.MatchString(run)
}

// webCDRequireNamedSecrets 確認呼叫 reusable workflow 的 job 以指名的方式逐一傳入 secret，名稱剛好是 want (不多也不少)，不能用 secrets: inherit。
// 每個 secret 的值是不是同名的 ${{ secrets.<名稱> }}，由 requireReusableCall 檢查。
func webCDRequireNamedSecrets(t *testing.T, job *yaml.Node, jobName string, want []string) {
	t.Helper()
	node, has := contract.Lookup(job, "secrets")
	switch {
	case !has:
		t.Errorf("job %s 必須以指名方式傳入 secret %q，實際沒有 secrets (沒有傳入時，被呼叫的 workflow 讀到的是空字串)", jobName, want)
	case node.Kind != yaml.MappingNode:
		t.Errorf("job %s 的 secrets 必須以指名的方式逐一傳入，不能寫成 %q (例如 inherit)：不能把用不到的 secret 交給被呼叫的 workflow", jobName, node.Value)
	default:
		passed := stringMap(t, node, "job "+jobName+" 的 secrets")
		if got, wantNames := slices.Sorted(maps.Keys(passed)), slices.Sorted(slices.Values(want)); !slices.Equal(got, wantNames) {
			t.Errorf("job %s 以指名方式傳入的 secret 必須剛好是 %q，實際是 %q", jobName, wantNames, got)
		}
	}
}

// webCDRequireCallOnly 確認呼叫 reusable workflow 的 job 只是呼叫：沒有 timeout-minutes 與 continue-on-error
// (執行環境、步驟與 environment 已由 requireReusableCall 檢查，逾時與失敗的處理都在被呼叫的 workflow 裡)。
func webCDRequireCallOnly(t *testing.T, job *yaml.Node, jobName string) {
	t.Helper()
	for _, key := range []string{"timeout-minutes", "continue-on-error"} {
		if _, has := contract.Lookup(job, key); has {
			t.Errorf("job %s 是呼叫 reusable workflow 的 job，不能有 %s：它們由被呼叫的 workflow 決定", jobName, key)
		}
	}
}

// spectra-scenario: delivery-pipelines / Do not deploy GitHub Pages directly from a push
// TestWebCDTriggerAndJobs 確認 Web CD 只由 Web CI 完成後觸發 (workflow_run，分支是 main，沒有 push 與手動觸發，所以 push 到 main 不會直接部署 GitHub Pages)，
// 而且只有 version、pages、release 三個 job，順序也是這樣 (任何新增的 job 都要補上來源條件與測試)。
// 部署 GitHub Pages 的 deploy-pages.yml 本身也只能被呼叫、不能被 push 或手動觸發，那一邊由 deploy_pages_test.go 檢查。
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

// TestWebCDWorkflowSettings 確認 Web CD workflow 層級的設定：不授予任何權限 (permissions: {}，由各 job 只宣告自己需要的權限)，
// concurrency 設在 workflow 層級而且不取消進行中的 run，各 job 沒有自己的 concurrency
// (序列化要以整個 run 為單位；被呼叫的 deploy-pages.yml 與 release-component.yml 也不設，避免兩邊的 group 互相卡死)。
// group 的寫法由 TestWebCDConcurrencyGroupSeparatesSkippedRuns 檢查。
func TestWebCDWorkflowSettings(t *testing.T) {
	workflow := loadWorkflowFile(t, webCDFile)

	grants, present := permissionsOf(t, workflow.Document, webCDFile)
	if !present || len(grants) != 0 {
		t.Errorf("workflow 層級的 permissions 必須是 {} (不授予任何權限)，實際是 %v (有寫 permissions：%v)", grants, present)
	}

	group, ok := textAt(workflow.Document, "concurrency", "group")
	if !ok || strings.TrimSpace(group) == "" {
		t.Errorf("workflow 層級必須有 concurrency.group，才能把整個 run 序列化")
	}
	if cancel, ok := textAt(workflow.Document, "concurrency", "cancel-in-progress"); !ok || cancel != "false" {
		t.Errorf("concurrency.cancel-in-progress 必須是 false (不取消進行中的部署)，實際是 %q (有設定：%v)", cancel, ok)
	}

	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("取得 job 清單失敗：%v", err)
	}
	for _, name := range names {
		if _, has := contract.Lookup(mustJob(t, workflow, name), "concurrency"); has {
			t.Errorf("job %s 不能有自己的 concurrency：序列化要以整個 run 為單位，設在 workflow 層級", name)
		}
	}
}

// TestWebCDConcurrencyGroupSeparatesSkippedRuns 確認 workflow 層級的 concurrency.group 把不合格的 run 放進各自獨立的 group (原因與 Backend CD 相同，
// 見 TestBackendCDConcurrencyGroupSeparatesSkippedRuns)：合格的 run 用字面值 web-cd，不合格的 run 用 format('web-cd-skipped-{0}', github.run_id) 各自一組；
// group 裡的來源條件必須和三個 job 的 if 是同一組 (順序可以不同，pages 與 release 多出的「版號還沒有 tag」條件不算來源條件)。
// group 和別條發版線的 group 不同，由 release_lines_test.go 的發版線表檢查。
func TestWebCDConcurrencyGroupSeparatesSkippedRuns(t *testing.T) {
	workflow := loadWorkflowFile(t, webCDFile)
	group, ok := textAt(workflow.Document, "concurrency", "group")
	if !ok {
		t.Fatalf("workflow 層級必須有 concurrency.group")
	}

	for _, problem := range webCDGroupProblems(group) {
		t.Errorf("%s", problem)
	}

	// 和每個 job 的 if 比對：group 的條件改了、job 的 if 沒跟著改 (或相反)，合格與不合格的判斷就會不一致
	clauses, _ := cdGroupClauses(group, webCDQualifiedGroup)
	if clauses == nil {
		return
	}
	for _, jobName := range webCDJobs {
		expression, has := textAt(mustJob(t, workflow, jobName), "if")
		if !has {
			t.Errorf("%s 的 job %s 沒有 if 條件，無法和 concurrency.group 的來源條件比對", webCDFile, jobName)
			continue
		}
		jobClauses := webCDSourceClauses(expression)
		if !slices.Equal(slices.Sorted(slices.Values(clauses)), slices.Sorted(slices.Values(jobClauses))) {
			t.Errorf("concurrency.group 的來源條件 %q 必須和 %s 的 job %s 的 if 條件 %q 是同一組 (順序不拘)", clauses, webCDFile, jobName, jobClauses)
		}
	}
}

// TestWebCDGroupProblems 確認 Web CD 的 concurrency.group 運算式的比對規則 (規則和 Platform CD 相同，只差合格的 group 名稱，另外要求不合格時的名稱是 web-cd-skipped-<run_id>)：
// 合格時用字面值 web-cd、不合格時用 format('web-cd-skipped-{0}', github.run_id) 才通過；
// 合格時誤用別條發版線的 group (兩條發版線會共用同一個 group)、不合格時也用 web-cd 或沒有 run_id 或名稱不對，或固定字串都不通過。
func TestWebCDGroupProblems(t *testing.T) {
	conditions := strings.Join(mainPushSourceClauses, " && ")

	cases := []backendCDGroupCase{
		{"Web 專屬的 group", "${{ (" + conditions + ") && 'web-cd' || " + webCDSkippedGroup + " }}", true},
		{"多行與多餘的空白", "  ${{\n  (" + strings.Join(mainPushSourceClauses, " &&\n    ") + ")\n  && 'web-cd'\n  || " + webCDSkippedGroup + " }}\n", true},
		{"誤用 Platform CD 的 group", "${{ (" + conditions + ") && 'platform-cd' || " + webCDSkippedGroup + " }}", false},
		{"誤用 Backend CD 的 group", "${{ (" + conditions + ") && 'backend-cd' || " + webCDSkippedGroup + " }}", false},
		{"不合格時也用 web-cd", "${{ (" + conditions + ") && 'web-cd' || 'web-cd' }}", false},
		{"不合格時沒有 run_id", "${{ (" + conditions + ") && 'web-cd' || format('web-cd-skipped-{0}', github.run_number) }}", false},
		{"不合格時的名稱不對", "${{ (" + conditions + ") && 'web-cd' || format('web-cd-other-{0}', github.run_id) }}", false},
		{"少一個來源條件", "${{ (" + strings.Join(mainPushSourceClauses[1:], " && ") + ") && 'web-cd' || " + webCDSkippedGroup + " }}", false},
		{"固定字串", "web-cd", false},
	}
	for _, c := range cases {
		problems := webCDGroupProblems(c.expression)
		if c.wantValid && len(problems) != 0 {
			t.Errorf("案例「%s」應該完全符合規定，但有問題：%q", c.name, problems)
		}
		if !c.wantValid && len(problems) == 0 {
			t.Errorf("案例「%s」不符合規定，卻沒有被判定失敗：%q", c.name, c.expression)
		}
	}
}

// spectra-scenario: delivery-pipelines / Ignore a fork pull request that passes CI
// TestWebCDOnlyRunsForMainPushes 確認 Web CD 的三個 job 的 if 都帶四個來源條件 (CI 成功、push 觸發、來自本 repo、分支是 main)，順序和其他 CD 的 job 逐字相同：
// version 剛好是這四個，pages 與 release 在後面多一個 webCDSkipClause；任何一個 job 的 if 都沒有 || 或 always() 之類會改變預設行為的狀態函式。
// version job 唯一自己 checkout 觸發的 commit，checkout 之後先確認它位於 origin/main，而且不保存憑證 (persist-credentials: false，和 build job 相同，版號關卡用不到憑證)；
// pages 與 release 的 checkout 與確認 main 在被呼叫的 deploy-pages.yml 與 release-component.yml 裡，由各自的測試檢查。
func TestWebCDOnlyRunsForMainPushes(t *testing.T) {
	workflow, steps := loadWebCD(t)
	for _, jobName := range webCDJobs {
		t.Run(jobName, func(t *testing.T) {
			requireMainPushConditions(t, workflow, jobName)
			expression, _ := textAt(mustJob(t, workflow, jobName), "if")
			if got, want := conditionClauses(expression), webCDWantClauses(jobName); !slices.Equal(got, want) {
				t.Errorf("job %s 的 if 條件必須依序剛好是 %q，實際是 %q", jobName, want, got)
			}
		})
	}
	requireMainCommitVerified(t, webCDVersionJob, steps[webCDVersionJob], true)
}

// spectra-scenario: delivery-pipelines / Refuse to deploy GitHub Pages with a version check from an earlier attempt
// TestWebCDVersionJobSettings 確認 version job 的設定：在 ubuntu-latest 執行 (不必開 macOS runner)，permissions 只有 contents: read，不使用 environment，
// 輸出剛好是 webCDVersionOutputs 的五個 (skip、tag、version 取自版號步驟，deploy_content_paths 取自 Declare deployed content 步驟，run_attempt 取自 github.run_attempt)；
// 這個 job 只讀 repo：不引用任何 secret，不安裝套件 (不呼叫 checkout 以外的 action，也不執行套件管理工具)，不執行 repo 裡的程式；
// 唯一的例外是交叉比對步驟的那一個 python3 -I -c，它只執行引號裡的一小段程式文字 (見 TestWebCDCrossChecksVersionWithNode)。
func TestWebCDVersionJobSettings(t *testing.T) {
	workflow, steps := loadWebCD(t)
	job := mustJob(t, workflow, webCDVersionJob)

	if got, _ := textAt(job, "runs-on"); got != webCDRunsOn {
		t.Errorf("version job 的 runs-on 必須是 %s，實際是 %q", webCDRunsOn, got)
	}
	if grants, present := permissionsOf(t, job, webCDVersionJob); !present || !maps.Equal(grants, contentsReadOnly) {
		t.Errorf("version job 的 permissions 必須只有 %v，實際是 %v (有寫 permissions：%v)", contentsReadOnly, grants, present)
	}
	if _, has := contract.Lookup(job, "environment"); has {
		t.Errorf("version job 不能使用 environment：它只判斷版號，不需要任何 environment 的 secret 或保護規則")
	}
	if _, has := contract.Lookup(job, "needs"); has {
		t.Errorf("version job 是第一個 job，不能有 needs")
	}

	outputsNode, _ := contract.Lookup(job, "outputs")
	if got := stringMap(t, outputsNode, "version job 的 outputs"); !maps.Equal(got, webCDVersionOutputs) {
		t.Errorf("version job 的 outputs 必須剛好是 %v，實際是 %v", webCDVersionOutputs, got)
	}

	if secrets := referencedNames(secretReference, allTexts(job)); len(secrets) != 0 {
		t.Errorf("version job 不能引用任何 secret，實際引用了 %q", secrets)
	}
	for _, step := range steps[webCDVersionJob] {
		if step.Uses != "" && !strings.HasPrefix(step.Uses, "actions/checkout@") {
			t.Errorf("version job 的步驟 %q 呼叫了 %s：version job 只能呼叫 actions/checkout，不安裝套件也不執行 repo 的程式", step.Name, step.Uses)
		}
		for _, tool := range webCDInstallTools {
			if tool == "python3" && step.Name == webCDCrossCheckStepName {
				continue
			}
			if commandIndex(step.Run, tool) >= 0 {
				t.Errorf("version job 的步驟 %q 執行了 %s：version job 不安裝任何套件，也不執行 repo 裡的程式", step.Name, tool)
			}
		}
	}
}

// TestWebCDVersionJobStepOrder 確認 version job 的步驟依序剛好是九個 (design 的步驟 1 到 7)：
// Checkout code、Verify commit is on main、Declare deployed content、Extract version and check release tag、Cross-check web version with Node.js、
// Verify deployed content matches main (未略過時)，以及略過時才執行的 Report skipped release、Warn if main's version is unreleased、Warn if deployed content changed since the release tag。
// 順序的意義：先確認 commit 在 main 才宣告部署內容與讀版號，讀完版號立刻交叉比對，通過才比對部署內容；
// 取用 steps.inputs 與 steps.version 輸出的步驟都排在產生它們的步驟之後。
// 三個略過時才執行的步驟排在最後，它們和 Verify deployed content matches main 的條件相反 (skip 是 true 或 false)，只會執行其中一邊。
func TestWebCDVersionJobStepOrder(t *testing.T) {
	_, steps := loadWebCD(t)
	version := steps[webCDVersionJob]

	names := make([]string, 0, len(version))
	for _, step := range version {
		names = append(names, step.Name)
	}
	if !slices.Equal(names, webCDVersionStepNames) {
		t.Errorf("version job 的步驟必須依序是 %q，實際是 %q", webCDVersionStepNames, names)
	}

	// 兩個會被後面步驟引用輸出的步驟，id 必須是約定的值
	if extract := mustStepByName(t, version, webCDVersionJob, webCDExtractStepName); extract.ID != webCDVersionStepID {
		t.Errorf("步驟 %q 的 id 必須是 %s (job 的輸出取自它)，實際是 %q", webCDExtractStepName, webCDVersionStepID, extract.ID)
	}
	if declare := mustStepByName(t, version, webCDVersionJob, webCDDeclareStepName); declare.ID != webCDInputsStepID {
		t.Errorf("步驟 %q 的 id 必須是 %s (部署內容的運算式才會和 build job 逐字相同)，實際是 %q", webCDDeclareStepName, webCDInputsStepID, declare.ID)
	}

	// 部署內容的比對只在要部署時 (skip 是 false) 執行，三個提醒步驟只在略過時 (skip 是 true) 執行
	if verify := mustStepByName(t, version, webCDVersionJob, backendVerifyContentStepName); verify.If != webCDVerifyContentCondition {
		t.Errorf("步驟 %q 的 if 必須是 %q (只在要部署時執行)，實際是 %q", backendVerifyContentStepName, webCDVerifyContentCondition, verify.If)
	}
	for _, name := range []string{backendReportStepName, backendWarnStepName, backendWarnContentStepName} {
		if step := mustStepByName(t, version, webCDVersionJob, name); step.If != backendSkipReportCondition {
			t.Errorf("步驟 %q 的 if 必須是 %q (只在版號已發布而略過時執行)，實際是 %q", name, backendSkipReportCondition, step.If)
		}
	}
}

// spectra-scenario: delivery-pipelines / Do not deploy content that main has replaced under the same version
// spectra-scenario: delivery-pipelines / Warn after a skipped run replaces a waiting deployment
// spectra-scenario: delivery-pipelines / Warn when a released version's deployed content changed
// TestWebCDVersionStepsAreIdentical 確認 version job 的版號關卡逐字沿用 deploy-component.yml build job 的步驟：
//   - Checkout code 呼叫的 action 與 with 和 build job 相同 (取 head_sha、完整歷史、不保存憑證)；
//   - 六個步驟 (webCDVerbatimStepNames)：Verify commit is on main、Extract version and check release tag、Verify deployed content matches main、
//     Report skipped release、Warn if main's version is unreleased、Warn if deployed content changed since the release tag，
//     run 腳本 (連註解也一樣)、if、id 與 env 的名稱都和 build job 的同名步驟逐字相同；
//     env 的值取自輸入的 (版號檔、讀取方式、tag 前綴、tag 已存在時的處理、略過說明的路徑) 是 webCDLiteralEnv 的字面值，其餘逐字相同。
//   - 版號步驟以 TAG_PREFIX 加版號組出 tag，加上 TAG_PREFIX 是 web-v，所以 tag 是 web-v<版號>。
//
// GitHub Actions 的步驟之間不能共用 shell 函式與腳本，Web CD 與 deploy-component.yml 是兩個檔案，所以各留一份，由這個測試綁住：
// 任何一邊改了另一邊沒改就失敗，同一個版號的較舊 commit 先建立 tag、較新修正被略過的處理與提醒訊息才不會分岔。
func TestWebCDVersionStepsAreIdentical(t *testing.T) {
	_, steps := loadWebCD(t)
	version := steps[webCDVersionJob]
	build := webCDBuildSteps(t)

	webCheckout := mustStepByName(t, version, webCDVersionJob, webCDCheckoutStepName)
	buildCheckout := mustStepByName(t, build, "build", webCDCheckoutStepName)
	if webCheckout.Uses != buildCheckout.Uses {
		t.Errorf("步驟 %q 呼叫的 action 必須和 build job 相同 (%s)，實際是 %q", webCDCheckoutStepName, buildCheckout.Uses, webCheckout.Uses)
	}
	if !maps.Equal(webCheckout.With, buildCheckout.With) {
		t.Errorf("步驟 %q 的 with 必須和 build job 相同 %v，實際是 %v", webCDCheckoutStepName, buildCheckout.With, webCheckout.With)
	}

	for _, name := range webCDVerbatimStepNames {
		t.Run(name, func(t *testing.T) {
			webCDRequireSameStep(t, mustStepByName(t, version, webCDVersionJob, name), mustStepByName(t, build, "build", name))
		})
	}

	extract := mustStepByName(t, version, webCDVersionJob, webCDExtractStepName)
	if commandIndex(extract.Run, webCDTagAssignment) < 0 {
		t.Errorf("步驟 %q 必須以 %s 組出 tag 名稱 (前綴加版號)", webCDExtractStepName, webCDTagAssignment)
	}
	if got := extract.Env["TAG_PREFIX"]; got != webCDLiteralEnv["TAG_PREFIX"] {
		t.Errorf("步驟 %q 的 TAG_PREFIX 必須是 %q (tag 是 web-v<版號>)，實際是 %q", webCDExtractStepName, webCDLiteralEnv["TAG_PREFIX"], got)
	}
}

// webCDRunDeclareScript 在全新的暫存目錄裡以 bash 執行 Declare deployed content 的 run 腳本 (沒有 env、不需要 repo 的任何檔案)，
// 回傳結束碼與輸出，以及步驟寫進 GITHUB_OUTPUT 的原始內容。沿用 runCommand 的逾時與輸出上限；bash 無法啟動、腳本逾時或輸出超過上限時讓測試立刻失敗。
func webCDRunDeclareScript(t *testing.T, bash, script string) (scriptResult, string) {
	t.Helper()
	root := t.TempDir()
	work, home := filepath.Join(root, "work"), filepath.Join(root, "home")
	for _, dir := range []string{work, home} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatalf("建立 %s 失敗：%v", dir, err)
		}
	}
	scriptPath := filepath.Join(root, "step.sh")
	if err := os.WriteFile(scriptPath, []byte(script), 0o600); err != nil {
		t.Fatalf("寫出步驟腳本失敗：%v", err)
	}
	// outputPath 是 GITHUB_OUTPUT 指到的檔案：和 GitHub 的 runner 一樣，在步驟開始之前就先建立一個空檔案
	outputPath := filepath.Join(root, "github_output")
	if err := os.WriteFile(outputPath, nil, 0o600); err != nil {
		t.Fatalf("建立 GITHUB_OUTPUT 的檔案失敗：%v", err)
	}
	env := append(isolatedEnv(root, home), "GITHUB_OUTPUT="+outputPath)
	output, err := runCommand(t.Context(), defaultCommandLimits, work, env, bash, "--noprofile", "--norc", "-eo", "pipefail", scriptPath)
	if err != nil {
		t.Fatalf("執行 %s 來跑步驟 %q 失敗：%v\n標準輸出：%s\n標準錯誤：%s", bash, webCDDeclareStepName, err, output.Stdout, output.Stderr)
	}
	written, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatalf("讀取 GITHUB_OUTPUT 的檔案失敗：%v", err)
	}
	return scriptResult{ExitCode: output.ExitCode, Stdout: splitLines(output.Stdout), Stderr: output.Stderr}, string(written)
}

// spectra-scenario: delivery-pipelines / Deploy when only content outside the deployed content changed / A web test change after the web version bump
// TestWebCDDeclaresDeployedContent 確認 Declare deployed content 步驟：id 是 inputs，是沒有 if、沒有 env 的 run 步驟 (部署內容寫死在腳本裡，不取自任何輸入或 secret)，
// 而且真的執行它的腳本，GITHUB_OUTPUT 只寫出一個輸出 deploy_content_paths，每一行依序剛好是 webCDDeployContentPaths 的四行 git pathspec：
// 整個 apps/web，扣掉 src/__tests__、CLAUDE.md 與 .env.example (所以只改測試與說明文件的 commit 不算部署內容的變更)。
// 輸出的值交給 version job 的輸出與後面三個部署內容步驟的 env，由 TestWebCDVersionJobSettings 與 TestWebCDVersionStepsAreIdentical 檢查。
// 找不到 bash 時略過腳本的執行 (和其他行為測試相同)，步驟的結構檢查仍會執行。
func TestWebCDDeclaresDeployedContent(t *testing.T) {
	_, steps := loadWebCD(t)
	declare := mustStepByName(t, steps[webCDVersionJob], webCDVersionJob, webCDDeclareStepName)

	if declare.Uses != "" || declare.Run == "" {
		t.Fatalf("步驟 %q 必須是 run 步驟，不能呼叫 action (uses：%q)", declare.Name, declare.Uses)
	}
	if declare.ID != webCDInputsStepID {
		t.Errorf("步驟 %q 的 id 必須是 %s，實際是 %q", declare.Name, webCDInputsStepID, declare.ID)
	}
	if declare.If != "" {
		t.Errorf("步驟 %q 不能有 if (每次都要宣告部署內容)，實際是 %q", declare.Name, declare.If)
	}
	if len(declare.Env) != 0 {
		t.Errorf("步驟 %q 不能有 env (部署內容寫死在腳本裡)，實際有 %v", declare.Name, declare.Env)
	}
	if declare.ContinueOnError != "" {
		t.Errorf("步驟 %q 不能設 continue-on-error (%s)", declare.Name, declare.ContinueOnError)
	}

	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("找不到 bash，無法執行 workflow 步驟的腳本，略過這個行為測試：%v", err)
	}
	result, written := webCDRunDeclareScript(t, bash, declare.Run)
	if result.ExitCode != 0 {
		t.Fatalf("步驟 %q 的腳本必須以結束碼 0 結束，實際：%v", declare.Name, result)
	}
	for _, line := range append(slices.Clone(result.Stdout), splitLines(result.Stderr)...) {
		if startsWithCommandKey(line) {
			t.Errorf("步驟 %q 不能輸出任何 workflow 命令 (以 %s 開頭的行)，實際是 %q", declare.Name, commandKey, line)
		}
	}
	outputs := parseGitHubOutput(t, written)
	value, has := outputs[webCDDeployContentPathsOutput]
	if !has {
		t.Fatalf("步驟 %q 必須把部署內容寫進 GITHUB_OUTPUT 的輸出 %s，實際寫出的輸出名稱是 %q", declare.Name, webCDDeployContentPathsOutput, slices.Sorted(maps.Keys(outputs)))
	}
	if got := splitLines(value); !slices.Equal(got, webCDDeployContentPaths) {
		t.Errorf("輸出 %s 的每一行必須依序剛好是 %q，實際是 %q", webCDDeployContentPathsOutput, webCDDeployContentPaths, got)
	}
	if len(outputs) != 1 {
		t.Errorf("步驟 %q 只能寫出輸出 %s，實際寫出的輸出名稱是 %q", declare.Name, webCDDeployContentPathsOutput, slices.Sorted(maps.Keys(outputs)))
	}
}

// spectra-scenario: delivery-pipelines / Refuse a web version that cannot be read consistently
// TestWebCDCrossChecksVersionWithNode 確認 Cross-check web version with Node.js 步驟：
//   - 位置在版號步驟 (Extract version and check release tag) 之後、部署內容的比對之前，而且 pages 只在 version job 成功之後才建置 (見 TestWebCDPagesJobCallsDeployPages)，所以它失敗時不建置網站；
//   - 是沒有 if、沒有 continue-on-error 的 run 步驟，每次都執行；
//   - 只用一個 node -e (直接執行一段程式文字，不執行 repo 裡的檔案) 讀 apps/web/package.json 的 version，env 取版號步驟輸出的版號 (sed 讀到的值) 來比對，
//     腳本裡不展開任何 ${{ }} 運算式；
//   - 兩個值不同時輸出 ::error:: 並以失敗結束 (exit 1 或 process.exit(1))，沒有 || true 之類的放行寫法。
//
// 腳本實際比對的結果 (相同通過、不同失敗並列出兩個值與檔名) 不在這裡執行。
func TestWebCDCrossChecksVersionWithNode(t *testing.T) {
	_, steps := loadWebCD(t)
	version := steps[webCDVersionJob]
	extract := mustStepByName(t, version, webCDVersionJob, webCDExtractStepName)
	cross := mustStepByName(t, version, webCDVersionJob, webCDCrossCheckStepName)
	verify := mustStepByName(t, version, webCDVersionJob, backendVerifyContentStepName)

	if cross.Index <= extract.Index || cross.Index >= verify.Index {
		t.Errorf("%s (第 %d 個步驟) 必須在 %s (第 %d 個步驟) 之後、%s (第 %d 個步驟) 之前", webCDCrossCheckStepName, cross.Index+1, webCDExtractStepName, extract.Index+1, backendVerifyContentStepName, verify.Index+1)
	}
	if cross.Uses != "" || cross.Run == "" {
		t.Fatalf("步驟 %q 必須是 run 步驟，不能呼叫 action (uses：%q)", cross.Name, cross.Uses)
	}
	if cross.If != "" {
		t.Errorf("步驟 %q 不能有 if (每次都要交叉比對)，實際是 %q", cross.Name, cross.If)
	}
	if cross.ContinueOnError != "" {
		t.Errorf("步驟 %q 不能設 continue-on-error (%s)：兩個值不同時 job 必須失敗", cross.Name, cross.ContinueOnError)
	}

	if nodes, evals := findCommands(cross.Run, "node"), webCDNodeEvalCommands(cross.Run); len(nodes) != 1 || len(evals) != 1 {
		t.Errorf("步驟 %q 必須剛好有一個 node -e 指令 (直接執行一段程式文字，不執行 repo 裡的檔案)，實際的 node 指令是 %q，其中 node -e 是 %q", cross.Name, nodes, evals)
	}
	// 數頂層的 version 有幾個時，唯一可以執行的是 python3 -I -c (-I 讓 Python 不從工作目錄載入模組)，檔名以參數傳入
	if pythons := findCommands(cross.Run, "python3"); len(pythons) != 1 || len(findCommands(cross.Run, "python3", "-I", "-c")) != 1 || pythons[0][len(pythons[0])-1] != webCDVersionFile {
		t.Errorf("步驟 %q 必須剛好有一個 python3 -I -c <程式文字> %s (數頂層的 version 有幾個)，實際的 python3 指令是 %q", cross.Name, webCDVersionFile, pythons)
	}
	if mentionsFile := strings.Contains(cross.Run, webCDVersionFile) || slices.Contains(slices.Collect(maps.Values(cross.Env)), webCDVersionFile); !mentionsFile {
		t.Errorf("步驟 %q 必須讀 %s 的 version (run 或 env 要寫出這個檔名)", cross.Name, webCDVersionFile)
	}
	if readsExtracted := slices.ContainsFunc(slices.Collect(maps.Values(cross.Env)), func(value string) bool {
		return strings.Contains(value, webCDVersionStepExpression)
	}); !readsExtracted {
		t.Errorf("步驟 %q 的 env 必須取版號步驟輸出的版號 (${{ %s }})，才能和 Node.js 讀到的值比對，實際的 env 是 %v", cross.Name, webCDVersionStepExpression, cross.Env)
	}
	if strings.Contains(cross.Run, "${{") {
		t.Errorf("步驟 %q 的 run 不能展開 ${{ }} 運算式 (值一律以 env 傳入，不讓運算式的內容變成腳本的一部分)", cross.Name)
	}
	if !strings.Contains(cross.Run, "::error::") {
		t.Errorf("步驟 %q 在兩個值不同時必須輸出 ::error::", cross.Name)
	}
	if !webCDExitsWithFailure(cross.Run) {
		t.Errorf("步驟 %q 在兩個值不同時必須以失敗結束 (exit 1 或 process.exit(1))", cross.Name)
	}
	if commandIndex(cross.Run, "true") >= 0 || commandIndex(cross.Run, ":") >= 0 {
		t.Errorf("步驟 %q 不能以 || true 之類的寫法放行", cross.Name)
	}
}

// spectra-scenario: delivery-pipelines / Keep the released site when the web version is unchanged
// TestWebCDSkipsPagesAndReleaseWhenVersionIsReleased 確認版號已有 tag 時，Web CD 成功結束而且不建置、不部署、不建立 tag 或 Release：
// version job 的 skip 輸出取自版號步驟 (tag 已存在時版號步驟輸出 skip=true，on_tag_exists 是 skip 所以不失敗)，
// pages 與 release 的 if 都帶 webCDSkipClause (skip 是 false 才執行)，沒有 || 可以繞過；版號步驟的 ON_TAG_EXISTS 是 skip。
func TestWebCDSkipsPagesAndReleaseWhenVersionIsReleased(t *testing.T) {
	workflow, steps := loadWebCD(t)

	if got, _ := textAt(mustJob(t, workflow, webCDVersionJob), "outputs", "skip"); got != webCDVersionOutputs["skip"] {
		t.Errorf("version job 的輸出 skip 必須是 %s (取自版號步驟)，實際是 %q", webCDVersionOutputs["skip"], got)
	}
	extract := mustStepByName(t, steps[webCDVersionJob], webCDVersionJob, webCDExtractStepName)
	if got := extract.Env["ON_TAG_EXISTS"]; got != webCDLiteralEnv["ON_TAG_EXISTS"] {
		t.Errorf("步驟 %q 的 ON_TAG_EXISTS 必須是 %q (tag 已存在時略過而不是失敗)，實際是 %q", webCDExtractStepName, webCDLiteralEnv["ON_TAG_EXISTS"], got)
	}
	for _, jobName := range []string{webCDPagesJob, webCDReleaseJob} {
		expression, has := textAt(mustJob(t, workflow, jobName), "if")
		if !has {
			t.Errorf("job %s 沒有 if 條件，tag 已存在時也會建置、部署或發版", jobName)
			continue
		}
		if !slices.Contains(conditionClauses(expression), webCDSkipClause) {
			t.Errorf("job %s 的 if 缺少條件 %q (version job 判斷 tag 不存在才執行)，實際的條件是 %q", jobName, webCDSkipClause, conditionClauses(expression))
		}
		if strings.Contains(expression, "||") {
			t.Errorf("job %s 的 if 含有 ||，skip 的條件可能被繞過：%s", jobName, expression)
		}
	}
}

// spectra-scenario: delivery-pipelines / Release a new web version
// spectra-scenario: delivery-pipelines / Refuse a web version that cannot be read consistently
// spectra-scenario: delivery-pipelines / Refuse to deploy GitHub Pages with a version check from an earlier attempt
// TestWebCDPagesJobCallsDeployPages 確認 pages job 以 ./.github/workflows/deploy-pages.yml 呼叫部署 GitHub Pages 的 reusable workflow，而且只是呼叫：
//   - 只依賴 version job (版號讀不出來、Node.js 比對不同或 tag 已存在時，version 失敗或 skip 是 true，pages 不會建置網站)；
//   - 沒有 runs-on、steps、environment、timeout-minutes 與 continue-on-error；with 剛好是 webCDPagesCallWith 的一個輸入 version_run_attempt (取自 version job 的輸出 run_attempt，
//     deploy-pages.yml 用它拒絕沿用較早一次執行的版號關卡)，而且是 deploy-pages.yml 宣告過的必填輸入；
//   - permissions 剛好是 webCDPagesPermissions 的四個 (contents: read、packages: read、pages: write、id-token: write)，
//     這是被呼叫的 build 與 deploy 兩個 job 需要的最大權限，權限只能沿呼叫鏈維持或縮小；
//   - secret 以指名方式逐一傳入，剛好是 VITE_API_BASE_URL 與 VITE_API_STAGE，每個都是同名的 ${{ secrets.<名稱> }}，不使用 secrets: inherit，
//     而且 job 沒有引用其他 secret (LKAI_* 金鑰與帳號 ID 不會交給建置網站的程式)。
//
// deploy-pages.yml 的介面、觸發、步驟與各 job 的權限不在這裡檢查，由 deploy_pages_test.go 檢查。
func TestWebCDPagesJobCallsDeployPages(t *testing.T) {
	workflow := loadWorkflowFile(t, webCDFile)
	pages := loadWorkflowFile(t, deployPagesFile)
	job := mustJob(t, workflow, webCDPagesJob)

	given := requireReusableCall(t, workflow, webCDPagesJob, deployPagesFile, pages)
	if !maps.Equal(given, webCDPagesCallWith) {
		t.Errorf("pages job 的 with 必須剛好是 %v (版號關卡這次是第幾次執行，取自 version job 的輸出；deploy-pages.yml 拿它和自己這次的執行次數比對，不同就不建置也不部署)，實際是 %v", webCDPagesCallWith, given)
	}
	webCDRequireCallOnly(t, job, webCDPagesJob)

	if needs := jobNeeds(t, job, webCDPagesJob); !slices.Equal(needs, []string{webCDVersionJob}) {
		t.Errorf("pages job 必須只依賴 %s (取得 skip，版號關卡失敗時不建置)，實際的 needs 是 %q", webCDVersionJob, needs)
	}
	if grants, present := permissionsOf(t, job, webCDPagesJob); !present || !maps.Equal(grants, webCDPagesPermissions) {
		t.Errorf("pages job 的 permissions 必須剛好是 %v (被呼叫的 build 與 deploy 兩個 job 需要的最大權限)，實際是 %v (有寫 permissions：%v)", webCDPagesPermissions, grants, present)
	}
	webCDRequireNamedSecrets(t, job, webCDPagesJob, webCDPagesSecrets)
}

// spectra-scenario: delivery-pipelines / Release a new web version
// spectra-scenario: delivery-pipelines / Do not release after a failed GitHub Pages deployment
// spectra-scenario: delivery-pipelines / Release from a push to main
// TestWebCDReleasesAfterPages 確認 tag 與 Release 只在 GitHub Pages 部署成功之後才建立：
// release job 依賴 version 與 pages 兩個 job (pages 失敗或被略過時 release 不會執行)，if 沒有 always()、failure()、cancelled() 這類會繞過「前一個 job 失敗就不執行」的狀態函式，
// 也沒有 || 可以繞過條件；pages job 的 if 也一樣。tag 與版號取自 version job 的輸出，所以 tag 打在 version job 讀到的版號上 (web-v<版號>，見 TestWebCDVersionStepsAreIdentical)；
// 建立 tag 與 Release 的步驟在 release-component.yml，release job 只傳入這些值 (見 TestWebCDReleaseJobCallsReleaseComponent)。
func TestWebCDReleasesAfterPages(t *testing.T) {
	workflow := loadWorkflowFile(t, webCDFile)

	release := mustJob(t, workflow, webCDReleaseJob)
	if got, want := slices.Sorted(slices.Values(jobNeeds(t, release, webCDReleaseJob))), []string{webCDPagesJob, webCDVersionJob}; !slices.Equal(got, want) {
		t.Errorf("release job 必須依賴 %q (pages 成功之後才建立 tag 與 Release)，實際的 needs 是 %q", want, got)
	}
	for _, jobName := range []string{webCDPagesJob, webCDReleaseJob} {
		expression, _ := textAt(mustJob(t, workflow, jobName), "if")
		for _, function := range statusFunctions {
			if strings.Contains(expression, function) {
				t.Errorf("job %s 的 if 使用了 %s：前一個 job 失敗時它仍可能執行，GitHub Pages 部署失敗後還是會建立 tag 與 Release", jobName, function)
			}
		}
		if strings.Contains(expression, "||") {
			t.Errorf("job %s 的 if 含有 ||，條件可能被繞過：%s", jobName, expression)
		}
	}
}

// spectra-scenario: delivery-pipelines / Release from a push to main
// spectra-scenario: delivery-pipelines / Do not create the release when main changed during the deployment / A page fix merged during the GitHub Pages deployment
// TestWebCDReleaseJobCallsReleaseComponent 確認 release job 以 ./.github/workflows/release-component.yml 呼叫共用的發版流程，而且只是呼叫：
//   - 沒有 runs-on、steps、environment、timeout-minutes 與 continue-on-error；Web CD 不再直接使用 ./.github/actions 底下的本地 action (發版的步驟都在 release-component.yml)；
//   - with 剛好是 webCDReleaseCallWith 的九個輸入，逐值比對 design 的表：component_name 是 Web、tag_prefix 是 web-v、release_notes_paths 是 apps/web、
//     version_file 是 apps/web/package.json、version_format 是 package-json (release-component.yml 不檢查後兩者與 release_notes_paths 的格式，由這裡確認)，
//     tag、version、deploy_content_paths 取自 version job 的輸出，deploy_run_attempt 取自 pages job 的輸出 run_attempt
//     (只重跑 release 時，發版流程靠它判斷同一版號之後有沒有較新的部署)；
//   - secret 以指名方式逐一傳入，剛好是四個 LKAI_*，每個都是同名的 ${{ secrets.<名稱> }}，不使用 secrets: inherit，
//     而且 job 沒有引用其他 secret (建置網站用的 VITE_* secret 不會交給發版流程)；
//   - permissions 只有 contents: write (推送 tag 與建立 Release)，沒有 id-token。
func TestWebCDReleaseJobCallsReleaseComponent(t *testing.T) {
	workflow := loadWorkflowFile(t, webCDFile)
	releaseWorkflow := loadWorkflowFile(t, releaseComponentFile)
	job := mustJob(t, workflow, webCDReleaseJob)

	given := requireReusableCall(t, workflow, webCDReleaseJob, releaseComponentFile, releaseWorkflow)
	webCDRequireCallOnly(t, job, webCDReleaseJob)
	for _, text := range allTexts(workflow.Document) {
		if strings.Contains(text, "./.github/actions/") {
			t.Errorf("Web CD 不能再直接使用本地 action (%s)：建立 tag 與 Release 的步驟都在 %s", text, releaseComponentFile)
		}
	}

	if got, want := slices.Sorted(maps.Keys(given)), slices.Sorted(maps.Keys(webCDReleaseCallWith)); !slices.Equal(got, want) {
		t.Errorf("release job 的 with 必須剛好傳入 %q，實際是 %q", want, got)
	}
	for _, name := range slices.Sorted(maps.Keys(webCDReleaseCallWith)) {
		got, has := given[name]
		if !has {
			continue
		}
		// 多行的區塊文字結尾會多一個換行，不影響每行一個路徑的意思
		if strings.TrimRight(got, "\n") != webCDReleaseCallWith[name] {
			t.Errorf("release job 的 with 的 %s 必須是 %s，實際是 %q", name, webCDReleaseCallWith[name], got)
		}
	}

	webCDRequireNamedSecrets(t, job, webCDReleaseJob, webCDReleaseSecrets)
	if grants, present := permissionsOf(t, job, webCDReleaseJob); !present || !maps.Equal(grants, contentsWriteOnly) {
		t.Errorf("release job 的 permissions 必須只有 %v，實際是 %v (有寫 permissions：%v)", contentsWriteOnly, grants, present)
	}
}

// TestWebCDJobsUseOnlyTheirOwnSecrets 確認每個 job 引用的 secret 剛好是自己需要的 (最小權限)：
// version 不引用任何 secret，pages 只引用 VITE_API_BASE_URL 與 VITE_API_STAGE，release 只引用四個 LKAI_*；
// 整個 workflow 沒有 secrets: inherit。這是安全看守：建置網站的程式拿不到發版金鑰，發版流程拿不到建置用的 secret，版號關卡拿不到任何 secret。
func TestWebCDJobsUseOnlyTheirOwnSecrets(t *testing.T) {
	workflow := loadWorkflowFile(t, webCDFile)
	// allowed 是每個 job 可以引用的 secret 名稱
	allowed := map[string][]string{
		webCDVersionJob: nil,
		webCDPagesJob:   webCDPagesSecrets,
		webCDReleaseJob: webCDReleaseSecrets,
	}
	for _, jobName := range webCDJobs {
		got := referencedNames(secretReference, allTexts(mustJob(t, workflow, jobName)))
		if want := slices.Sorted(slices.Values(allowed[jobName])); !slices.Equal(got, want) {
			t.Errorf("job %s 引用的 secret 必須剛好是 %q，實際是 %q", jobName, want, got)
		}
	}
	for _, text := range allTexts(workflow.Document) {
		if text == "inherit" {
			t.Errorf("Web CD 不能使用 secrets: inherit：每個被呼叫的 workflow 只能拿到指名傳入的 secret")
		}
	}
}
