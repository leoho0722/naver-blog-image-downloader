package workflows

import (
	"fmt"
	"maps"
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

const (
	// webCIBuildAndTestJob 是 Web CI 建置、測試並檢查 Prettier 格式的 job 名稱，唯讀、不寫入；格式不符時由 format-autofix 修正。
	webCIBuildAndTestJob = "build-and-test"
	// webCIFormatAutofixJob 是 Web CI 在 PR 上以 Prettier 自動修正格式並推回 PR 分支的 job 名稱，
	// 也是整份 workflow 唯一可以引用 GitHub App 私鑰的 job (推送改用 App 的安裝 token，GITHUB_TOKEN 只能讀取)。
	webCIFormatAutofixJob = "format-autofix"
	// webCIFormatCheckStepID 是 build-and-test 執行 pnpm format:check (只檢查) 的步驟 id，
	// 設了 continue-on-error，job 的輸出與最後的失敗步驟靠它的 outcome 判斷。
	webCIFormatCheckStepID = "format_check"
	// webCIFormatFailureClause 是 build-and-test 最後一個「不會自動修正時失敗」的步驟，if 必須有的「格式檢查有問題」條件：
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

// TestWebCIAutofixRunsOnlyForSameRepositoryPullRequests 確認 format-autofix 的 if 限定 pull_request 與「PR 來自本 repo」：
// 以 && 切開後有 github.event_name == 'pull_request' 與 github.event.pull_request.head.repo.full_name == github.repository 兩段，
// 沒有 ||，也沒有 always()、failure()、cancelled()，所以 push 到 main 與手動執行時不會推送修正 commit，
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
// 三個修正 job 分屬三個 workflow、卻推到同一個 PR 分支，用同一個 group 排隊：後執行的等前一個結束才 checkout，已包含前一個的修正，推送才不會被拒絕；
// 排隊時不取消執行中的修正 job，避免三個 workflow 的修正 job 互相取消，導致其中一邊的修正沒有推回。
func TestWebCIAutofixQueue(t *testing.T) {
	workflow := loadWorkflowFile(t, webCIFile)
	requireAutofixQueue(t, workflow, webCIFormatAutofixJob)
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
	if ok && !strings.Contains(check.Run, "pnpm format:check") {
		t.Errorf("job %s 的 %s 步驟必須執行 pnpm format:check 列出格式不符的檔案，實際的 run 是 %q", webCIBuildAndTestJob, webCIFormatCheckStepID, redactDigits(check.Run))
	}

	outputs, _ := textAt(job, "outputs", webCIFormatOutputName)
	if want := "${{ " + webCIFormatFailureClause + " }}"; strings.Join(strings.Fields(outputs), " ") != want {
		t.Errorf("job %s 的 outputs.%s 必須是 %s，實際是 %q", webCIBuildAndTestJob, webCIFormatOutputName, want, redactDigits(outputs))
	}
}

// TestWebCIBuildAndTestFallback 確認 build-and-test 最後一個步驟是「不會自動修正時失敗」的步驟：
// if 剛好兩段，一段是格式檢查有問題 (steps.format_check.outcome == 'failure')，另一段是「不是 pull_request 觸發，或 PR 來自 fork」，
// run 最後單獨一行 exit 1，而且沒有 continue-on-error。
// 這兩種情況都不會自動修正：push 與手動執行的 workflow_dispatch 沒有修正 job (若只看 push，手動執行時的問題會被悄悄放過)，
// 來自 fork 的 PR 拿不到 App 的私鑰、修正推不回 fork。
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
		wantCache = "設了 cache"
		wantNone  = "沒有使用 actions/setup-node 的步驟"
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
