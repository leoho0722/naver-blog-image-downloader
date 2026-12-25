package workflows

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// 這個檔案放 Web CI (.github/workflows/web-ci.yml) 的檢查：
// Web CI 分成唯讀的 build-and-test (型別檢查、測試、建置與 Prettier 格式檢查) 與 PR 專用的 format-autofix (自動修正格式並推回 PR 分支)。
// format-autofix 和 Backend CI 的 lint-autofix、Backend Go CI 的 format-autofix 一樣，改用 GitHub App 的安裝 token 推送，
// 推回的 commit 才會像一般推送一樣觸發 PR 上的 workflow；所以這裡套用和後端相同的共用規則
// (permission_rules_test.go、app_token_rules_test.go、autofix_rules_test.go、action_pinning_rules_test.go)，
// 再加上 Web 專屬的兩項檢查：format-autofix 的 actions/setup-node 不能設 cache，以及 build-and-test 的格式檢查步驟與輸出。
// Web CI 的檔名常數 webCIFile 已經由 web_cd_test.go 定義 (Web CD 以它的 name 當觸發來源)，這裡直接使用。
// 檔案後半還有兩組跨 workflow 的檢查：Node 與 pnpm 的版本只寫一處 (apps/web/.node-version 與 package.json 的 packageManager，
// 所有 workflow 的 actions/setup-node 與 pnpm/action-setup 都讀它們)，以及 Web CI 的觸發路徑涵蓋 Web 的每一行部署內容 (webCDDeployContentPaths)。
// 這兩組檢查掃描整個 .github/workflows 資料夾，之後新增的 workflow 也會被檢查，不是寫死的清單。

const (
	// webCIBuildAndTestJob 是 Web CI 建置、測試並檢查 Prettier 格式的 job 名稱，唯讀、不寫入；格式不符時由 format-autofix 修正。
	webCIBuildAndTestJob = "build-and-test"
	// webCIFormatAutofixJob 是 Web CI 在 PR 上以 Prettier 自動修正格式並推回 PR 分支的 job 名稱，
	// 也是整份 workflow 唯一可以引用 GitHub App 私鑰的 job (推送改用 App 的安裝 token，GITHUB_TOKEN 只能讀取)。
	webCIFormatAutofixJob = "format-autofix"
	// webCIFormatCheckStepID 是 build-and-test 執行 pnpm format:check (只檢查) 的步驟 id，
	// 設了 continue-on-error，job 的輸出與最後的失敗步驟靠它的 outcome 判斷。
	webCIFormatCheckStepID = "format_check"
	// webCIFormatFailureClause 是 build-and-test 最後那個讓 job 失敗的步驟，if 必須剛好是的「格式檢查有問題」條件：
	// 格式檢查的步驟 (id 是 format_check，設了 continue-on-error) 失敗時只留下 outcome。
	webCIFormatFailureClause = "steps.format_check.outcome == 'failure'"
	// webCIFormatOutputName 是 build-and-test 宣告、交給 format-autofix 判斷要不要自動修正的輸出名稱：格式檢查有沒有失敗。
	// format-autofix 的 if 以 needs.build-and-test.outputs.format_failed 讀它；輸出若改名而 if 沒跟著改，format-autofix 會永遠被略過。
	webCIFormatOutputName = "format_failed"
	// webCISetupPnpmActionPrefix 是安裝 pnpm 的 action (pnpm/action-setup) 在步驟 uses 的開頭，含 @ 才不會誤認名稱只是前綴相同的其他 action；
	// 它是第三方 action，在可寫入的 job 必須以 commit SHA 固定，而且兩個 job 引用的必須完全相同。
	webCISetupPnpmActionPrefix = "pnpm/action-setup@"
	// webCISetupPnpmCacheKey 是 pnpm/action-setup 控制快取的 with 輸入名稱 (預設就是 false)；format-autofix 必須明確把它設成 false。
	webCISetupPnpmCacheKey = "cache"
	// webCISetupNodeActionPrefix 是安裝 Node.js 的 action (actions/setup-node) 在步驟 uses 的開頭，含 @ 才不會誤認名稱只是前綴相同的其他 action。
	webCISetupNodeActionPrefix = "actions/setup-node@"
	// webCISetupNodePackageManagerCacheKey 是 actions/setup-node 控制「依 package.json 的 packageManager 欄位自動快取」的 with 輸入名稱；
	// format-autofix 必須明確把它設成 false，避免日後 package.json 加了 packageManager 欄位後悄悄開啟快取。
	webCISetupNodePackageManagerCacheKey = "package-manager-cache"
	// webCISetupNodeCacheKey 是 actions/setup-node 指定要快取哪一種套件管理工具 (例如 pnpm) 的 with 輸入名稱；format-autofix 不能設它。
	webCISetupNodeCacheKey = "cache"
)

// setupNodeCacheUnsetProblems 檢查步驟清單裡的 actions/setup-node 步驟，回傳所有不符之處 (全部符合時是空清單)：
// 至少要有一個 uses 指向 actions/setup-node (webCISetupNodeActionPrefix 去掉 @ 之後的名稱) 的步驟，
// 比對方式見 usesActionNamed：不分大小寫 (GitHub 解析 action 名稱時不分大小寫，Actions/Setup-Node@v6 也是同一個 action)，名稱只是前綴相同的其他 action 不算；
// 而且每一個的 with 都不能設 cache：輸入名稱不分大小寫 (CACHE 與 cache 是同一個輸入)，不論值是 pnpm、false 還是運算式都算問題。
// 可寫入、會把修正推回 repo 的 job 不還原快取：快取的內容可能被別的 run 寫入，會影響推回 repo 的修正；
// 關閉快取是 package-manager-cache: false (由 requireSetupCacheDisabled 檢查)，這裡再確認沒有另外設 cache 把快取開回來。
func setupNodeCacheUnsetProblems(steps []stepView) []string {
	action := strings.TrimSuffix(webCISetupNodeActionPrefix, "@")
	var problems []string
	found := 0
	for index, step := range steps {
		if !usesActionNamed(step.Uses, action) {
			continue
		}
		found++
		for _, name := range slices.Sorted(maps.Keys(step.With)) {
			if strings.EqualFold(name, webCISetupNodeCacheKey) {
				problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 的 %s 設了 %s (值是 %q)：可寫入、會把修正推回 repo 的 job 不還原快取，快取內容可能被別的 run 寫入；不要設 %s", index+1, step.Name, action, redactDigits(name), redactDigits(step.With[name]), webCISetupNodeCacheKey))
			}
		}
	}
	if found == 0 {
		problems = append(problems, fmt.Sprintf("沒有使用 %s 的步驟：這個 job 的 %s 不能設 %s，掃描範圍不對的話，這項檢查等於沒有做", action, action, webCISetupNodeCacheKey))
	}
	return problems
}

// requireSetupNodeCacheUnset 確認 workflow 裡 jobName 這個可寫入的 job，每個 actions/setup-node 步驟都沒有設 cache (見 setupNodeCacheUnsetProblems)。
func requireSetupNodeCacheUnset(t *testing.T, workflow *contract.Workflow, jobName string) {
	t.Helper()
	steps := jobSteps(t, mustJob(t, workflow, jobName), jobName)
	for _, problem := range setupNodeCacheUnsetProblems(steps) {
		t.Errorf("job %s：%s", jobName, problem)
	}
}

// TestWebCINoGitHubTokenWrite 確認整份 Web CI (含 workflow 層級) 沒有任何 job 以 GITHUB_TOKEN 寫入：
// 寫入改由 format-autofix 產生的 GitHub App 安裝 token 負責，GITHUB_TOKEN 只保留 contents: read 與 packages: read
// (安裝 @leoho0722 的套件要讀取 GitHub Packages)；任何 write、不是 read 或 none 的權限值，或沒有宣告 permissions 的 job 都不行。
func TestWebCINoGitHubTokenWrite(t *testing.T) {
	workflow := loadWorkflowFile(t, webCIFile)
	requireNoGitHubTokenWrite(t, workflow)
}

// TestWebCIPrivateKeyOnlyInAutofix 確認整份 Web CI 只有 format-autofix 引用 GitHub App 的私鑰 secret (AUTOFIX_APP_PRIVATE_KEY)：
// workflow 層級與 build-and-test 都不能引用，任何 job 也不能整包取用 secrets 或寫 secrets: inherit。
// 其他 job 拿到私鑰，就能自己產生可以推送到本 repo 任何分支的 App token。
func TestWebCIPrivateKeyOnlyInAutofix(t *testing.T) {
	workflow := loadWorkflowFile(t, webCIFile)
	requirePrivateKeyOnlyIn(t, workflow, webCIFormatAutofixJob)
}

// spectra-scenario: delivery-pipelines / 本 repo 的 PR 格式不符時檢查失敗，修正推回後通過
// spectra-scenario: delivery-pipelines / 本 repo 的 PR 格式不符時檢查失敗，修正推回後通過 / 四個有自動修正的 CI
// TestWebCIAutofixRunsOnlyForSameRepositoryPullRequests 確認 format-autofix 的 if 限定 pull_request 與「PR 來自本 repo」：
// 以 && 切開後有 github.event_name == 'pull_request' 與 github.event.pull_request.head.repo.full_name == github.repository 兩段，
// 沒有 ||，狀態函式只有一段 !cancelled() (檢查 job 失敗後仍會執行，run 被取消時不執行)，所以 push 到 main 與手動執行時不會推送修正 commit，
// fork 的 PR 拿不到 App 的私鑰 (GitHub 不會把 secret 交給 fork 的 PR)，也不會執行這個 job、誤報「沒有設定 secret」。
func TestWebCIAutofixRunsOnlyForSameRepositoryPullRequests(t *testing.T) {
	workflow := loadWorkflowFile(t, webCIFile)
	requireAutofixJobCondition(t, workflow, webCIFormatAutofixJob)
}

// TestWebCIFormatAutofixUsesBuildAndTestOutput 確認 format-autofix 的 if 接得上 build-and-test 的輸出：
// format-autofix 的 needs 含 build-and-test，if 以 && 切開後有剛好一段 needs.build-and-test.outputs.format_failed == 'true'，
// 而且 format_failed 是 build-and-test 的 outputs 實際宣告的名稱。
// 輸出若改名而 if 沒跟著改，needs.build-and-test.outputs.<不存在的名稱> 會是空字串，format-autofix 永遠被略過，其他測試卻都通過。
func TestWebCIFormatAutofixUsesBuildAndTestOutput(t *testing.T) {
	workflow := loadWorkflowFile(t, webCIFile)
	requireNeedsOutputCondition(t, workflow, webCIFormatAutofixJob, webCIBuildAndTestJob, webCIFormatOutputName)
}

// TestWebCIAutofixQueue 確認 format-autofix 的 job 層級 concurrency：group 是 autofix-pr-${{ github.event.pull_request.number }}，
// 和 Backend CI 的 lint-autofix、Backend Go CI 的 format-autofix 完全相同 (不含 github.workflow)，cancel-in-progress 明確寫 false。
// 四個修正 job 分屬四個 workflow、卻推到同一個 PR 分支，用同一個 group 排隊：後執行的等前一個結束才 checkout，已包含前一個的修正，推送才不會被拒絕；
// 排隊時不取消執行中的修正 job，避免四個 workflow 的修正 job 互相取消，導致其中一邊的修正沒有推回。
func TestWebCIAutofixQueue(t *testing.T) {
	workflow := loadWorkflowFile(t, webCIFile)
	requireAutofixQueue(t, workflow, webCIFormatAutofixJob)
}

// spectra-scenario: delivery-pipelines / PR 有新的推送時取消舊的 run
// spectra-scenario: delivery-pipelines / 推送到 main 的 run 不會被取消
// TestWebCIConcurrency 確認 workflow 層級的 concurrency：pull_request 以 PR 編號共用 group 並取消還在執行的舊 run，
// push 與手動執行以 run_id 各自分組，不會被取消 (Web CD 只接在成功的 Web CI 之後，main 上的 run 被取消會讓那個 commit 不部署)。
func TestWebCIConcurrency(t *testing.T) {
	workflow := loadWorkflowFile(t, webCIFile)
	requirePullRequestConcurrency(t, workflow)
}

// TestWebCIFormatAutofixPushesAfterVerification 確認 format-autofix 推送之前先確認只改到預期的檔案 (見 autofixScopeVerification)：
// pnpm format 遇到語法錯誤會直接以非零結束，所以不另外要求再檢查一次格式。
func TestWebCIFormatAutofixPushesAfterVerification(t *testing.T) {
	workflow := loadWorkflowFile(t, webCIFile)
	requirePushAfterVerification(t, workflow, webCIFormatAutofixJob, []pushVerification{autofixScopeVerification})
}

// TestWebCIFormatAutofixAddScope 確認 format-autofix 只把 apps/web/src 底下已在版控裡的檔案加入修正 commit (pnpm format 只改 src)。
func TestWebCIFormatAutofixAddScope(t *testing.T) {
	workflow := loadWorkflowFile(t, webCIFile)
	requireAutofixAddScope(t, workflow, webCIFormatAutofixJob, "apps/web", "src")
}

// TestWebCIFormatAutofixUsesAppToken 確認 format-autofix 以 GitHub App 的安裝 token 推送：
// 剛好一個以 commit SHA 固定的 actions/create-github-app-token 步驟 (有 id、沒有 env，client-id、private-key、permission-contents、repositories 都符合規定)，
// 而且 checkout 排在它之後、token 取自它的輸出 (steps.<id>.outputs.token)、不把憑證設成不保存，之後的 git push 才會以 App token 推送，推回的 commit 才會觸發 PR 上的 workflow。
func TestWebCIFormatAutofixUsesAppToken(t *testing.T) {
	workflow := loadWorkflowFile(t, webCIFile)
	requireAppTokenStep(t, workflow, webCIFormatAutofixJob)
	requireCheckoutUsesAppToken(t, workflow, webCIFormatAutofixJob)
}

// TestWebCIFormatAutofixPreCheckoutWorkingDirectory 確認 format-autofix 排在 checkout 之前的 run 步驟 (檢查 GitHub App 設定) 自己指定了工作目錄：
// 這個 job 的 defaults.run.working-directory 是 apps/web，但 checkout 之前這個資料夾還不存在，
// run 步驟沒有自己指定工作目錄 (例如 working-directory: .) 的話，會因為找不到工作目錄而失敗；
// actionlint 不會抓這種錯，只有修正 job 真的被觸發時才會發現。
func TestWebCIFormatAutofixPreCheckoutWorkingDirectory(t *testing.T) {
	workflow := loadWorkflowFile(t, webCIFile)
	requirePreCheckoutWorkingDirectory(t, workflow, webCIFormatAutofixJob)
}

// TestWebCIFormatAutofixCacheDisabled 確認 format-autofix 不還原快取：
// pnpm/action-setup 的 cache 與 actions/setup-node 的 package-manager-cache 都明確寫 false (沒寫就是用預設值，預設可能開啟快取，所以沒寫也算不符)，
// 而且 actions/setup-node 沒有設 cache (見 TestSetupNodeCacheUnsetProblems)。
// 快取的內容可能被別的 run 寫入，可寫入、會把修正推回 repo 的 job 不還原快取。
func TestWebCIFormatAutofixCacheDisabled(t *testing.T) {
	workflow := loadWorkflowFile(t, webCIFile)
	requireSetupCacheDisabled(t, workflow, webCIFormatAutofixJob, webCISetupPnpmActionPrefix, webCISetupPnpmCacheKey)
	requireSetupCacheDisabled(t, workflow, webCIFormatAutofixJob, webCISetupNodeActionPrefix, webCISetupNodePackageManagerCacheKey)
	requireSetupNodeCacheUnset(t, workflow, webCIFormatAutofixJob)
}

// TestWebCIBuildAndTestFormatCheck 確認 build-and-test 的格式檢查是 format-autofix 與最後失敗步驟的依據：
// id 是 format_check 的步驟執行 pnpm format:check 並設 continue-on-error: true (格式不符時先不讓 job 失敗)，
// job 的 outputs.format_failed 是 ${{ steps.format_check.outcome == 'failure' }}，交給 format-autofix 決定要不要修正。
// 這兩處若被改掉，格式不符時 format-autofix 不會被觸發，或 job 在還沒機會自動修正之前就先失敗。
func TestWebCIBuildAndTestFormatCheck(t *testing.T) {
	workflow := loadWorkflowFile(t, webCIFile)
	job := mustJob(t, workflow, webCIBuildAndTestJob)

	steps := jobSteps(t, job, webCIBuildAndTestJob)
	check, ok := findStep(steps, func(step stepView) bool { return step.ID == webCIFormatCheckStepID })
	switch {
	case !ok:
		t.Errorf("job %s 必須有 id 是 %s 的步驟，format-autofix 與最後的失敗步驟都靠它的結果判斷", webCIBuildAndTestJob, webCIFormatCheckStepID)
	case check.ContinueOnError != "true":
		t.Errorf("job %s 的 %s 步驟必須設 continue-on-error: true (格式不符時先不讓 job 失敗，是否失敗由 outputs 與最後一步決定)，實際是 %q", webCIBuildAndTestJob, webCIFormatCheckStepID, redactDigits(check.ContinueOnError))
	}
	for _, problem := range skippableCheckProblems(check) {
		t.Errorf("job %s 的 %s", webCIBuildAndTestJob, problem)
	}
	if ok && !strings.Contains(check.Run, "pnpm format:check") {
		t.Errorf("job %s 的 %s 步驟必須執行 pnpm format:check 列出格式不符的檔案，實際的 run 是 %q", webCIBuildAndTestJob, webCIFormatCheckStepID, redactDigits(check.Run))
	}

	outputs, _ := textAt(job, "outputs", webCIFormatOutputName)
	if want := "${{ " + webCIFormatFailureClause + " }}"; strings.Join(strings.Fields(outputs), " ") != want {
		t.Errorf("job %s 的 outputs.%s 必須是 %s，實際是 %q", webCIBuildAndTestJob, webCIFormatOutputName, want, redactDigits(outputs))
	}
}

// spectra-scenario: delivery-pipelines / 本 repo 的 PR 格式不符時檢查失敗，修正推回後通過
// spectra-scenario: delivery-pipelines / 本 repo 的 PR 格式不符時檢查失敗，修正推回後通過 / 四個有自動修正的 CI
// TestWebCIBuildAndTestFallback 確認 build-and-test 最後一個步驟在格式不符時讓 job 失敗：
// if 剛好只有格式檢查有問題 (steps.format_check.outcome == 'failure') 這個條件，不看觸發方式，
// run 最後單獨一行 exit 1，而且沒有 continue-on-error。
// 不看觸發方式的原因：來自本 repo 的 PR 雖然會自動修正，但修正可能沒有推回，檢查若顯示通過，PR 上就看不出還有格式問題。
func TestWebCIBuildAndTestFallback(t *testing.T) {
	workflow := loadWorkflowFile(t, webCIFile)
	requireAutofixFallback(t, workflow, webCIBuildAndTestJob, webCIFormatFailureClause)
}

// TestWebCIWriteJobsPinThirdPartyActions 確認 Web CI 每個可寫入的 job (讀得到 App 私鑰的 job，目前只有 format-autofix) 裡的第三方 action 都以 40 碼小寫十六進位的 commit SHA 固定：
// GitHub 官方的 actions/* (checkout、setup-node) 維持版本 tag 即可，repo 內 ./ 開頭的本地 action 不需要版本
// (產生 App token 的 actions/create-github-app-token 雖然屬於官方前綴，但它拿得到 App 的私鑰，這份 workflow 以 commit SHA 固定它，由 requireAppTokenStep 另外要求)。
// format-autofix 的 checkout 刻意保留推送用的 App token (存在 .git/config)，job 也讀得到能產生這個 token 的私鑰，之後才執行第三方 action (pnpm/action-setup)；
// 第三方 action 的 tag 可以被移動或覆寫，上游被入侵時，那個步驟就讀得到憑證、能推送到本 repo 的任何分支，commit SHA 不會被移動。
func TestWebCIWriteJobsPinThirdPartyActions(t *testing.T) {
	workflow := loadWorkflowFile(t, webCIFile)
	requireWriteJobsPinThirdPartyActions(t, workflow)
}

// TestWebCISetupPnpmSameRef 確認 Web CI 各 job (build-and-test、format-autofix) 引用的 pnpm/action-setup 完全相同 (含固定的 commit SHA)：
// 升級時必須一起改，只升級其中一處會讓同一份 workflow 同時存在不同版本的 pnpm/action-setup。
func TestWebCISetupPnpmSameRef(t *testing.T) {
	workflow := loadWorkflowFile(t, webCIFile)
	requireSameActionRef(t, workflow, webCISetupPnpmActionPrefix)
}

// TestSetupNodeCacheUnsetProblems 確認 actions/setup-node 不能設 cache 的規則：
// 每個 actions/setup-node 步驟的 with 都沒有 cache 才通過 (沒有 with、只設 package-manager-cache: false 與其他輸入、前後還有別的步驟、
// action 名稱大小寫不同 (例如 Actions/Setup-Node@v6，GitHub 解析 action 名稱時不分大小寫) 而且沒有設 cache 都可以)；
// 設了 cache: pnpm、設了 cache: false (不論值是什麼，有設就不行)、輸入名稱大小寫不同的 CACHE、兩個步驟只有一個設好、
// action 名稱大小寫不同、又設了 cache (不能因為換個大小寫就躲過檢查)、
// 沒有 actions/setup-node 的步驟 (含名稱只是前綴相同的 action、run 裡提到的名稱、別的 action 設了同名輸入)、完全沒有步驟都不通過。
func TestSetupNodeCacheUnsetProblems(t *testing.T) {
	// nodeOff 是符合規定的 setup-node 步驟：關閉自動快取、保留 GitHub Packages 的設定，沒有設 cache
	nodeOff := stepView{Name: "Setup Node.js", Uses: "actions/setup-node@v6", With: map[string]string{"node-version": "26", "package-manager-cache": "false", "registry-url": "https://npm.pkg.github.com", "scope": "@leoho0722"}}

	// withInputs 回傳 with 換成指定內容的步驟複本，讓每個案例只寫出和正確寫法不同的地方
	withInputs := func(step stepView, inputs map[string]string) stepView {
		step.With = inputs
		return step
	}

	// withUses 回傳 uses 換成指定內容的步驟複本，用來寫出 action 名稱大小寫不同的案例
	withUses := func(step stepView, uses string) stepView {
		step.Uses = uses
		return step
	}

	const (
		// wantCache 是設了 cache 時，說明裡必須出現的文字。
		wantCache = "設了 cache"
		// wantNone 是沒有 setup-node 步驟時，說明裡必須出現的文字。
		wantNone = "沒有使用 actions/setup-node 的步驟"
	)
	cases := []stepProblemCase{
		{"沒有設 cache，只設 package-manager-cache: false", []stepView{nodeOff}, ""},
		{"沒有 with", []stepView{withInputs(nodeOff, nil)}, ""},
		{"前後還有別的步驟", []stepView{{Name: "Checkout code", Uses: "actions/checkout@v6"}, nodeOff, {Name: "Install", Run: "pnpm install --frozen-lockfile --ignore-scripts"}}, ""},
		{"兩個步驟都沒有設 cache", []stepView{nodeOff, nodeOff}, ""},
		{"action 名稱大小寫不同 (Actions/Setup-Node) 而且沒有設 cache", []stepView{withUses(nodeOff, "Actions/Setup-Node@v6")}, ""},

		{"cache: pnpm", []stepView{withInputs(nodeOff, map[string]string{"node-version": "26", "cache": "pnpm"})}, wantCache},
		{"cache: pnpm 加上 cache-dependency-path (舊寫法)", []stepView{withInputs(nodeOff, map[string]string{"node-version": "26", "cache": "pnpm", "cache-dependency-path": "apps/web/pnpm-lock.yaml"})}, wantCache},
		{"cache: false 也不行 (有設就不行)", []stepView{withInputs(nodeOff, map[string]string{"node-version": "26", "cache": "false"})}, wantCache},
		{"cache 是運算式", []stepView{withInputs(nodeOff, map[string]string{"cache": "${{ inputs.cache }}"})}, wantCache},
		{"輸入名稱大小寫不同的 CACHE", []stepView{withInputs(nodeOff, map[string]string{"CACHE": "pnpm"})}, "設了 CACHE"},
		{"兩個步驟只有第二個設了 cache", []stepView{nodeOff, withInputs(nodeOff, map[string]string{"cache": "pnpm"})}, "第 2 個步驟 (Setup Node.js)"},
		{"action 名稱大小寫不同 (Actions/Setup-Node) 而且設了 cache: pnpm", []stepView{withUses(withInputs(nodeOff, map[string]string{"node-version": "26", "cache": "pnpm"}), "Actions/Setup-Node@v6")}, wantCache},
		{"action 名稱全大寫而且設了 cache: false", []stepView{withUses(withInputs(nodeOff, map[string]string{"node-version": "26", "cache": "false"}), "ACTIONS/SETUP-NODE@v6")}, wantCache},

		{"沒有任何步驟", nil, wantNone},
		{"只有其他 action", []stepView{{Name: "Checkout code", Uses: "actions/checkout@v6"}}, wantNone},
		{"名稱只是前綴相同的 action 不算", []stepView{{Name: "Setup Node.js", Uses: "actions/setup-node-extra@v1", With: map[string]string{"node-version": "26"}}}, wantNone},
		{"run 裡提到 action 的名稱不算", []stepView{{Name: "說明", Run: "echo actions/setup-node@v6"}}, wantNone},
		{"別的 action 設了 cache 不算", []stepView{{Name: "Other", Uses: "someone/other-action@v1", With: map[string]string{"cache": "pnpm"}}}, wantNone},
	}
	for _, c := range cases {
		expectProblem(t, c.name, setupNodeCacheUnsetProblems(c.steps), c.wantProblem)
	}

	// 兩個步驟都設了 cache 時，兩個都要回報
	problems := setupNodeCacheUnsetProblems([]stepView{
		withInputs(nodeOff, map[string]string{"cache": "pnpm"}),
		withInputs(nodeOff, map[string]string{"cache": "pnpm"}),
	})
	if len(problems) != 2 {
		t.Errorf("兩個步驟都設了 cache 時必須回報兩個問題，實際是 %q", problems)
	}

	// 失敗訊息不能印出 6 位以上的連續數字 (輸入名稱與值都會印出)
	digits := strings.Repeat("7", 12)
	for _, problem := range setupNodeCacheUnsetProblems([]stepView{withInputs(nodeOff, map[string]string{"cache": digits})}) {
		if strings.Contains(problem, digits) {
			t.Errorf("失敗訊息不能印出 6 位以上的連續數字：%s", problem)
		}
	}
}

// 以下是 Node 與 pnpm 的版本只寫一處，以及 Web CI 的觸發路徑涵蓋 Web 部署內容的檢查。
// 這些檢查掃描整個 .github/workflows 資料夾，不是寫死的清單，之後新增的 workflow 也會被檢查。

const (
	// webToolNodeVersionFile 是 Web 的 Node 版本檔，以 repo 根目錄起算；內容只有一行主版號，所有 workflow 的 actions/setup-node 都靠它決定版本。
	webToolNodeVersionFile = "apps/web/.node-version"
	// webToolNodeVersionFileInput 是 actions/setup-node 讀取版本檔時用的 with 輸入名稱。
	webToolNodeVersionFileInput = "node-version-file"
	// webToolNodeVersionInput 是 actions/setup-node 直接寫死 Node 版本的 with 輸入名稱，所有 setup-node 步驟都不能設它。
	webToolNodeVersionInput = "node-version"
	// webToolPnpmVersionInput 是 pnpm/action-setup 直接寫死 pnpm 版本的 with 輸入名稱，所有 pnpm/action-setup 步驟都不能設它。
	webToolPnpmVersionInput = "version"
	// webToolPnpmPackageJSONInput 是 pnpm/action-setup 讀取 package.json 的 packageManager 欄位時用的 with 輸入名稱。
	webToolPnpmPackageJSONInput = "package_json_file"
	// webToolPackageManagerKey 是 package.json 頂層記錄套件管理工具與版本的欄位名稱。
	webToolPackageManagerKey = "packageManager"
	// webToolScriptsTestFile 是 github-scripts-test.yml，它測的是 .github/scripts 的 Node 腳本，不跟著 Web 的 Node 版本走，所以不受 Node 版本只寫一處的規則約束。
	webToolScriptsTestFile = "github-scripts-test.yml"
	// webCIReachesExcludePrefix 是部署內容裡排除用的路徑寫法開頭 (:(exclude))，排除的行不會進到建置結果，不需要產生樣本檔案。
	webCIReachesExcludePrefix = ":(exclude)"
)

// webToolMajorVersion 比對一個正整數主版號：只有數字、第一位不是 0，沒有 v 前綴、小數點或前後空白。
var webToolMajorVersion = regexp.MustCompile(`^[1-9][0-9]*$`)

// webToolPackageManagerPattern 比對 packageManager 欄位的值：pnpm 加上三段版號，例如 pnpm@10.1.2，後面不能接雜湊。
var webToolPackageManagerPattern = regexp.MustCompile(`^pnpm@[0-9]+\.[0-9]+\.[0-9]+$`)

// webCIReachesSampleFiles 是部署內容的資料夾底下用來判斷觸發路徑的樣本檔案 (以該資料夾為起點的相對路徑)。
// 一個放在最上層、一個放在子資料夾裡：只涵蓋最上層的寫法 (例如 apps/web/*) 會被看出來，只有涵蓋任意深度的寫法 (例如 apps/web/**) 才會通過。
var webCIReachesSampleFiles = []string{"package.json", "src/changed.tsx"}

// webToolStep 是 workflow 裡的一個 action 步驟，連同它所在的檔名與 job，讓失敗訊息能指出位置。
type webToolStep struct {
	// file 是步驟所在的 workflow 檔名。
	file string
	// job 是步驟所在的 job 名稱。
	job string
	// step 是步驟本身。
	step stepView
}

// where 回傳步驟的位置說明，給失敗訊息用：檔名、job 名稱、第幾個步驟 (從 1 開始) 與步驟名稱。
func (s webToolStep) where() string {
	return fmt.Sprintf("%s 的 job %s 的第 %d 個步驟 (%s)", s.file, redactDigits(s.job), s.step.Index+1, redactDigits(s.step.Name))
}

// webToolReadRepoFile 讀取 repo 根目錄底下的一個檔案 (以根目錄起算的路徑)，找不到或讀不到時讓測試立刻失敗。
func webToolReadRepoFile(t *testing.T, path string) []byte {
	t.Helper()
	full, err := contract.RepoPath(path)
	if err != nil {
		t.Fatalf("找不到 repo 根目錄：%v", err)
	}
	data, err := os.ReadFile(full)
	if err != nil {
		t.Fatalf("讀不到 %s：%v", path, err)
	}
	return data
}

// webToolWorkflowFiles 回傳 .github/workflows 底下每一個 .yml 或 .yaml 檔的檔名 (依檔名排序)。
// 讀不到資料夾，或裡面一個 workflow 都沒有時讓測試立刻失敗，免得檢查什麼都沒掃卻顯示通過。
func webToolWorkflowFiles(t *testing.T) []string {
	t.Helper()
	dir, err := contract.RepoPath(WorkflowsDir)
	if err != nil {
		t.Fatalf("找不到 workflow 資料夾 %s：%v", WorkflowsDir, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("讀取資料夾 %s 失敗：%v", dir, err)
	}
	var files []string
	for _, entry := range entries {
		extension := strings.ToLower(filepath.Ext(entry.Name()))
		if !entry.IsDir() && (extension == ".yml" || extension == ".yaml") {
			files = append(files, entry.Name())
		}
	}
	if len(files) == 0 {
		t.Fatalf("資料夾 %s 底下沒有任何 .yml 或 .yaml 檔，檢查沒有意義", dir)
	}
	return files
}

// webToolActionStepsIn 回傳 workflow 檔 file 每個 job 裡 uses 指向 action 的步驟 (action 是不含版本的名稱，比對方式見 usesActionNamed)，依 job 與步驟的順序排列。
// 沒有 steps 的 job (例如呼叫 reusable workflow 的 job) 略過。
func webToolActionStepsIn(t *testing.T, file, action string) []webToolStep {
	t.Helper()
	workflow := loadWorkflowFile(t, file)
	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("%s 取得 job 清單失敗：%v", file, err)
	}
	var found []webToolStep
	for _, name := range names {
		job := mustJob(t, workflow, name)
		if _, hasSteps := contract.Lookup(job, "steps"); !hasSteps {
			continue
		}
		for _, step := range jobSteps(t, job, name) {
			if usesActionNamed(step.Uses, action) {
				found = append(found, webToolStep{file: file, job: name, step: step})
			}
		}
	}
	return found
}

// webToolAllActionSteps 掃描 .github/workflows 底下每一個 workflow 檔 (skipFiles 裡的檔名除外)，回傳 uses 指向 actionPrefix 的所有步驟。
// actionPrefix 含 @ (例如 webCISetupNodeActionPrefix)，比對時會去掉 @；一個步驟都找不到時讓測試立刻失敗，否則這項檢查等於沒有做。
func webToolAllActionSteps(t *testing.T, actionPrefix string, skipFiles ...string) []webToolStep {
	t.Helper()
	action := strings.TrimSuffix(actionPrefix, "@")
	var found []webToolStep
	for _, file := range webToolWorkflowFiles(t) {
		if slices.Contains(skipFiles, file) {
			continue
		}
		found = append(found, webToolActionStepsIn(t, file, action)...)
	}
	if len(found) == 0 {
		t.Fatalf("掃描 %s 底下的 workflow 時一個 %s 的步驟都沒有找到，掃描範圍不對的話，這項檢查等於沒有做", WorkflowsDir, action)
	}
	return found
}

// webToolInputNames 回傳 with 裡名稱和 name 相同 (不分大小寫) 的所有輸入名稱，依字母順序排列。
// GitHub 的輸入名稱不分大小寫 (NODE-VERSION 與 node-version 是同一個輸入)，只比對大小寫相同的寫法，會讓設定躲過檢查。
func webToolInputNames(with map[string]string, name string) []string {
	var names []string
	for _, key := range slices.Sorted(maps.Keys(with)) {
		if strings.EqualFold(key, name) {
			names = append(names, key)
		}
	}
	return names
}

// webToolSetupNodeProblems 回傳一個 actions/setup-node 步驟不符規定之處 (全部符合時是空清單)：
// 必須用 node-version-file 指向 apps/web/.node-version，而且不能寫 node-version (輸入名稱不分大小寫)，讓 Node 的版本只寫在版本檔這一處。
func webToolSetupNodeProblems(step stepView) []string {
	var problems []string
	for _, name := range webToolInputNames(step.With, webToolNodeVersionInput) {
		problems = append(problems, fmt.Sprintf("設了 %s (值是 %q)：Node 版本只寫在 %s，改用 %s 讀取", name, redactDigits(step.With[name]), webToolNodeVersionFile, webToolNodeVersionFileInput))
	}
	files := webToolInputNames(step.With, webToolNodeVersionFileInput)
	if len(files) == 0 {
		problems = append(problems, fmt.Sprintf("沒有 %s：要用它讀取 %s", webToolNodeVersionFileInput, webToolNodeVersionFile))
	}
	for _, name := range files {
		if step.With[name] != webToolNodeVersionFile {
			problems = append(problems, fmt.Sprintf("%s 必須是 %s，實際是 %q", name, webToolNodeVersionFile, redactDigits(step.With[name])))
		}
	}
	return problems
}

// webToolPnpmProblems 回傳一個 pnpm/action-setup 步驟不符規定之處 (全部符合時是空清單)：
// 不能寫 version (輸入名稱不分大小寫)，而且必須用 package_json_file 指向 apps/web/package.json，讓 pnpm 的版本只寫在 packageManager 這一處。
func webToolPnpmProblems(step stepView) []string {
	var problems []string
	for _, name := range webToolInputNames(step.With, webToolPnpmVersionInput) {
		problems = append(problems, fmt.Sprintf("設了 %s (值是 %q)：pnpm 版本只寫在 %s 的 %s，不能再寫在 workflow", name, redactDigits(step.With[name]), webCDVersionFile, webToolPackageManagerKey))
	}
	files := webToolInputNames(step.With, webToolPnpmPackageJSONInput)
	if len(files) == 0 {
		problems = append(problems, fmt.Sprintf("沒有 %s：要用它讀取 %s 的 %s", webToolPnpmPackageJSONInput, webCDVersionFile, webToolPackageManagerKey))
	}
	for _, name := range files {
		if step.With[name] != webCDVersionFile {
			problems = append(problems, fmt.Sprintf("%s 必須是 %s，實際是 %q", name, webCDVersionFile, redactDigits(step.With[name])))
		}
	}
	return problems
}

// webToolNodeVersionProblem 檢查 .node-version 的內容：去掉結尾的一個換行後，必須剛好是一個正整數主版號 (例如 26)，
// 沒有 v 前綴、沒有小版號 (例如 26.0.0)、沒有其他行或前後空白。符合時回傳空字串，不符時回傳白話的說明。
func webToolNodeVersionProblem(content string) string {
	if webToolMajorVersion.MatchString(strings.TrimSuffix(content, "\n")) {
		return ""
	}
	return fmt.Sprintf("內容必須只有一行主版號 (例如 26，結尾可以有一個換行)，實際是 %q", redactDigits(content))
}

// webToolPackageManagerProblems 檢查 package.json 的內容：以 encoding/json 解析，頂層的 packageManager 必須存在，
// 而且是 pnpm@X.Y.Z (webToolPackageManagerPattern)，不帶 +sha... 之類的雜湊。解析失敗、沒有這個欄位或格式不符時回傳問題，全部符合時回傳空清單。
func webToolPackageManagerProblems(data []byte) []string {
	var manifest map[string]any
	if err := json.Unmarshal(data, &manifest); err != nil {
		return []string{fmt.Sprintf("無法解析為 JSON 物件：%v", err)}
	}
	value, present := manifest[webToolPackageManagerKey]
	if !present {
		return []string{fmt.Sprintf("頂層沒有 %s 欄位，pnpm 的版本就不會只寫在這一處", webToolPackageManagerKey)}
	}
	text, isString := value.(string)
	if !isString || !webToolPackageManagerPattern.MatchString(text) {
		return []string{fmt.Sprintf("%s 必須是 pnpm@X.Y.Z 這種格式 (三段版號，不帶 +sha... 之類的雜湊)，實際是 %q", webToolPackageManagerKey, redactDigits(fmt.Sprint(value)))}
	}
	return nil
}

// TestWebToolSetupNodeReadsNodeVersionFile 確認除了 github-scripts-test.yml 以外，所有 workflow 的每個 actions/setup-node 步驟都用 node-version-file 讀 apps/web/.node-version，而且不寫 node-version。
// 為什麼：Node 的版本只寫在版本檔一處，升級時只改那個檔案，不會有某個 workflow 還停在舊版本。
// github-scripts-test.yml 測的是 .github/scripts 的 Node 腳本，不跟著 Web 的版本走，所以例外；其他 workflow (含之後新增的) 都要照規定寫。
func TestWebToolSetupNodeReadsNodeVersionFile(t *testing.T) {
	for _, found := range webToolAllActionSteps(t, webCISetupNodeActionPrefix, webToolScriptsTestFile) {
		for _, problem := range webToolSetupNodeProblems(found.step) {
			t.Errorf("%s：%s", found.where(), problem)
		}
	}
}

// TestWebToolSetupPnpmReadsPackageJSON 確認所有 workflow 的每個 pnpm/action-setup 步驟都不寫 version，改用 package_json_file: apps/web/package.json 讀 packageManager。
// 為什麼：pnpm 的版本只寫在 package.json 一處，升級時不會有某個 workflow 還停在舊版 pnpm。這項檢查沒有例外，掃描整個資料夾。
func TestWebToolSetupPnpmReadsPackageJSON(t *testing.T) {
	for _, found := range webToolAllActionSteps(t, webCISetupPnpmActionPrefix) {
		for _, problem := range webToolPnpmProblems(found.step) {
			t.Errorf("%s：%s", found.where(), problem)
		}
	}
}

// TestWebToolNodeVersionFile 確認 apps/web/.node-version 只有一行主版號 (見 webToolNodeVersionProblem)。
// 為什麼：所有 workflow 的 setup-node 都讀這個檔案決定 Node 版本，寫成 v26、26.0.0 或多了一行，setup-node 就會讀到不是預期的版本。
func TestWebToolNodeVersionFile(t *testing.T) {
	content := string(webToolReadRepoFile(t, webToolNodeVersionFile))
	if problem := webToolNodeVersionProblem(content); problem != "" {
		t.Errorf("%s %s", webToolNodeVersionFile, problem)
	}
}

// TestWebToolPackageManagerField 確認 apps/web/package.json 的頂層 packageManager 是 pnpm@X.Y.Z (見 webToolPackageManagerProblems)。
// 為什麼：pnpm/action-setup 改由這個欄位讀版本，pnpm 本身也會依它切換版本；欄位格式錯了，pnpm 的版本就讀不到，或不再只寫在一處。
func TestWebToolPackageManagerField(t *testing.T) {
	for _, problem := range webToolPackageManagerProblems(webToolReadRepoFile(t, webCDVersionFile)) {
		t.Errorf("%s：%s", webCDVersionFile, problem)
	}
}

// webCIReachesSamplesFor 把部署內容的一行 (資料夾或檔案，以 repo 根目錄起算) 換成實際會變動的檔案路徑，用來比對觸發路徑。
// 路徑是資料夾時 (例如 apps/web) 改用底下的 webCIReachesSampleFiles；路徑是檔案時就是它本身。路徑不存在時讓測試立刻失敗，不能略過。
func webCIReachesSamplesFor(t *testing.T, path string) []string {
	t.Helper()
	full, err := contract.RepoPath(path)
	if err != nil {
		t.Fatalf("找不到 repo 根目錄：%v", err)
	}
	info, err := os.Stat(full)
	if err != nil {
		t.Fatalf("部署內容的 %s 不存在：%v", path, err)
	}
	if !info.IsDir() {
		return []string{path}
	}
	samples := make([]string, 0, len(webCIReachesSampleFiles))
	for _, name := range webCIReachesSampleFiles {
		samples = append(samples, path+"/"+name)
	}
	return samples
}

// spectra-scenario: delivery-pipelines / Release a new web version
// TestWebCIReachesEveryDeployContentPath 確認 Web CI 的 push 與 pull_request 觸發路徑都涵蓋 Web 部署內容 (webCDDeployContentPaths) 的每一行，寫法比照 TestPlatformCIReachesEveryReleasePath。
// 為什麼：Web CD 接在 Web CI 之後，部署內容一改卻沒有觸發 Web CI，就不會有 Web CD，新的網站版本不會發布。
// 資料夾 (apps/web) 以底下的樣本檔案判斷 (最上層與子資料夾各一個)；以 :(exclude) 開頭的排除行不用判斷。
func TestWebCIReachesEveryDeployContentPath(t *testing.T) {
	workflow := loadWorkflowFile(t, webCIFile)

	var samples []string
	for _, line := range webCDDeployContentPaths {
		if strings.HasPrefix(line, webCIReachesExcludePrefix) {
			continue
		}
		samples = append(samples, webCIReachesSamplesFor(t, line)...)
	}
	if len(samples) == 0 {
		t.Fatal("Web 部署內容 webCDDeployContentPaths 沒有任何需要判斷的路徑，檢查沒有意義")
	}
	for _, event := range []string{"push", "pull_request"} {
		paths := triggerPaths(t, workflow, event)
		for _, sample := range samples {
			if !anyGlobMatches(paths, sample) {
				t.Errorf("Web CI 的 %s 觸發路徑 %q 必須涵蓋 %s：它是 Web 的部署內容，變更時 Web CD 才會執行", event, paths, sample)
			}
		}
	}
}

// TestWebToolNodeVersionProblem 確認 .node-version 的格式檢查：只有一行主版號能通過 (結尾可以有一個換行，也可以沒有)。
// 空白、v 前綴、小版號、前導的 0、多出的空行或第二行都要回報。
func TestWebToolNodeVersionProblem(t *testing.T) {
	cases := []struct {
		// name 是案例名稱，只用在失敗訊息。
		name string
		// content 是檔案內容。
		content string
		// wantOK 表示預期通過。
		wantOK bool
	}{
		{"一行主版號加上結尾換行", "26\n", true},
		{"一行主版號沒有結尾換行", "26", true},
		{"空檔案", "", false},
		{"只有換行", "\n", false},
		{"v 前綴", "v26\n", false},
		{"帶小版號", "26.0.0\n", false},
		{"只有一個小數點", "26.1\n", false},
		{"前導的 0", "026\n", false},
		{"前面有空白", " 26\n", false},
		{"後面有空白", "26 \n", false},
		{"結尾多一個空行", "26\n\n", false},
		{"有第二行", "26\n27\n", false},
	}
	for _, c := range cases {
		problem := webToolNodeVersionProblem(c.content)
		if (problem == "") != c.wantOK {
			t.Errorf("案例「%s」：預期是否通過為 %v，實際的問題是 %q", c.name, c.wantOK, problem)
		}
	}
}

// TestWebToolPackageManagerProblems 確認 packageManager 的格式檢查：pnpm@X.Y.Z 能通過，而且只看頂層的欄位，巢狀的同名欄位不算。
// 缺欄位、不是 pnpm、版號段數不對、帶雜湊、不是字串、JSON 解析失敗都要回報。
func TestWebToolPackageManagerProblems(t *testing.T) {
	cases := []struct {
		// name 是案例名稱，只用在失敗訊息。
		name string
		// content 是 package.json 的內容。
		content string
		// wantProblem 是預期的問題裡必須含有的文字；空字串表示預期通過。
		wantProblem string
	}{
		{"頂層有 pnpm@X.Y.Z", `{"name": "web", "packageManager": "pnpm@10.1.2"}`, ""},
		{"沒有 packageManager", `{"name": "web"}`, "沒有 packageManager"},
		{"只有巢狀的 packageManager 不算", `{"dependencies": {"packageManager": "pnpm@10.1.2"}}`, "沒有 packageManager"},
		{"不是 pnpm", `{"packageManager": "npm@10.1.2"}`, "必須是 pnpm@X.Y.Z"},
		{"只有兩段版號", `{"packageManager": "pnpm@10.1"}`, "必須是 pnpm@X.Y.Z"},
		{"帶 +sha 雜湊", `{"packageManager": "pnpm@10.1.2+sha512.abc"}`, "必須是 pnpm@X.Y.Z"},
		{"不是字串", `{"packageManager": 10}`, "必須是 pnpm@X.Y.Z"},
		{"不是 JSON", `not json`, "無法解析為 JSON"},
		{"頂層是陣列", `["pnpm@10.1.2"]`, "無法解析為 JSON"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, webToolPackageManagerProblems([]byte(c.content)), c.wantProblem)
	}
}

// TestWebToolStepProblems 確認 setup-node 與 pnpm/action-setup 步驟的檢查：正確的寫法通過；寫死版本、少了讀版本檔的輸入、讀錯檔案，
// 以及輸入名稱大小寫不同的寫死版本 (NODE-VERSION、VERSION) 都要回報，不能因為換個大小寫就躲過。
func TestWebToolStepProblems(t *testing.T) {
	nodeCases := []struct {
		// name 是案例名稱，只用在失敗訊息。
		name string
		// with 是 setup-node 步驟的 with。
		with map[string]string
		// wantProblem 是預期的問題裡必須含有的文字；空字串表示預期通過。
		wantProblem string
	}{
		{"用 node-version-file 讀版本檔，其他輸入照舊", map[string]string{"node-version-file": webToolNodeVersionFile, "cache": "pnpm", "registry-url": "https://npm.pkg.github.com"}, ""},
		{"輸入名稱大小寫不同的 NODE-VERSION-FILE 也算", map[string]string{"NODE-VERSION-FILE": webToolNodeVersionFile}, ""},
		{"寫死 node-version", map[string]string{"node-version": "26", "node-version-file": webToolNodeVersionFile}, "設了 node-version"},
		{"寫死的 NODE-VERSION 大小寫不同也算", map[string]string{"NODE-VERSION": "26", "node-version-file": webToolNodeVersionFile}, "設了 NODE-VERSION"},
		{"只寫 node-version，沒有版本檔", map[string]string{"node-version": "26"}, "沒有 node-version-file"},
		{"沒有 with", nil, "沒有 node-version-file"},
		{"版本檔指向別的檔案", map[string]string{"node-version-file": ".nvmrc"}, "必須是 apps/web/.node-version"},
		{"版本檔路徑多了 ./", map[string]string{"node-version-file": "./apps/web/.node-version"}, "必須是 apps/web/.node-version"},
	}
	for _, c := range nodeCases {
		expectProblem(t, "setup-node："+c.name, webToolSetupNodeProblems(stepView{Name: "Setup Node.js", Uses: "actions/setup-node@v6", With: c.with}), c.wantProblem)
	}

	pnpmCases := []struct {
		// name 是案例名稱，只用在失敗訊息。
		name string
		// with 是 pnpm/action-setup 步驟的 with。
		with map[string]string
		// wantProblem 是預期的問題裡必須含有的文字；空字串表示預期通過。
		wantProblem string
	}{
		{"用 package_json_file 讀 package.json，其他輸入照舊", map[string]string{"package_json_file": webCDVersionFile, "cache": "false"}, ""},
		{"寫死 version", map[string]string{"version": "10", "package_json_file": webCDVersionFile}, "設了 version"},
		{"寫死的 VERSION 大小寫不同也算", map[string]string{"VERSION": "10", "package_json_file": webCDVersionFile}, "設了 VERSION"},
		{"沒有 package_json_file", map[string]string{"cache": "false"}, "沒有 package_json_file"},
		{"讀的檔案不對", map[string]string{"package_json_file": "package.json"}, "必須是 apps/web/package.json"},
	}
	for _, c := range pnpmCases {
		expectProblem(t, "pnpm/action-setup："+c.name, webToolPnpmProblems(stepView{Name: "Setup pnpm", Uses: "pnpm/action-setup@v5", With: c.with}), c.wantProblem)
	}
}

// TestWebCIUsesProductionAPISetting 確認 Web CI 的測試與建置使用和正式建置相同的 API 設定：
// VITE_API_BASE_URL 是 / (API 在網站自己的網域)，沒有 VITE_API_STAGE。值不是秘密，直接寫在 workflow，
// 所以 build-and-test 不引用任何 secret，來自 fork 的 PR 也能用同樣的設定檢查。
func TestWebCIUsesProductionAPISetting(t *testing.T) {
	workflow := loadWorkflowFile(t, webCIFile)
	// jobName 是唯讀的檢查 job
	const jobName = "build-and-test"
	job := mustJob(t, workflow, jobName)
	want := map[string]string{"VITE_API_BASE_URL": deployWebBuildEnv["VITE_API_BASE_URL"]}
	for _, words := range [][]string{{"pnpm", "test"}, {"pnpm", "build"}} {
		step, found := findStep(jobSteps(t, job, jobName), func(step stepView) bool { return len(findCommands(step.Run, words...)) > 0 })
		if !found {
			t.Errorf("job %s 沒有執行 %q 的步驟", jobName, words)
			continue
		}
		if !maps.Equal(step.Env, want) {
			t.Errorf("步驟 %q 的環境變數必須剛好是 %v，實際是 %v", step.Name, want, step.Env)
		}
	}
	if secrets := referencedNames(secretReference, allTexts(job)); len(secrets) != 0 {
		t.Errorf("job %s 不能引用任何 secret，實際引用了 %q", jobName, secrets)
	}
}
