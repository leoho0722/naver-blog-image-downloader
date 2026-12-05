package workflows

import (
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

const (
	// webCDSkipTrueLine 是 tag 已存在時，version 步驟輸出 skip=true 的那一行 (去掉前後空白後必須完全相同)。
	webCDSkipTrueLine = `echo "skip=true" >> "$GITHUB_OUTPUT"`
	// webCDSkipFalseLine 是 tag 不存在時，version 步驟輸出 skip=false 的那一行 (去掉前後空白後必須完全相同)。
	webCDSkipFalseLine = `echo "skip=false" >> "$GITHUB_OUTPUT"`
	// webCDFile 是 Web CD workflow 的檔名。
	webCDFile = "web-cd.yml"
	// webCIFile 是 Web CI workflow 的檔名，Web CD 以它的 name 當觸發來源。
	webCIFile = "web-ci.yml"
)

// webCDJobs 是 Web CD 依序擁有的兩個 job，不多也不少：version 先判斷要不要發版，release 才建立 tag 與 Release。
var webCDJobs = []string{"version", "release"}

// loadWebCD 載入 Web CD workflow，並解析兩個 job 的步驟 (回傳的 map 以 job 名稱為鍵)。
func loadWebCD(t *testing.T) (*contract.Workflow, map[string][]stepView) {
	t.Helper()
	workflow := loadWorkflowFile(t, webCDFile)
	steps := make(map[string][]stepView, len(webCDJobs))
	for _, name := range webCDJobs {
		steps[name] = jobSteps(t, mustJob(t, workflow, name), name)
	}
	return workflow, steps
}

// TestWebCDTriggerAndJobs 確認 Web CD 只由 Web CI 完成後觸發 (workflow_run，分支是 main)，
// 而且只有 version 與 release 兩個 job (任何新增的 job 都要補上來源條件與測試)。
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

// spectra-scenario: delivery-pipelines / Ignore a fork pull request that passes CI
// TestWebCDOnlyRunsForMainPushes 確認 Web CD 的 version 與 release 兩個 job 都帶四個來源條件
// (CI 成功、push 觸發、來自本 repo、分支是 main)，並且 checkout 觸發的 commit 後先確認它位於 origin/main。
// forbidCredentials 傳 false，表示不要求 persist-credentials: false：Web CD 的 checkout 原本就保留預設的憑證，
// 這次不改，release 要靠保存的憑證把 tag 推回 GitHub。
func TestWebCDOnlyRunsForMainPushes(t *testing.T) {
	workflow, steps := loadWebCD(t)
	for _, jobName := range webCDJobs {
		t.Run(jobName, func(t *testing.T) {
			requireMainPushConditions(t, workflow, jobName)
			requireMainCommitVerified(t, jobName, steps[jobName], false)
		})
	}
}

const (
	// webCDVersionStepID 是 version job 裡讀取版號、判斷 tag 是否已存在的步驟 id，version job 的三個輸出都取自這個步驟。
	webCDVersionStepID = "version"
	// webCDVersionFile 是 version job 讀取版號的檔案，以 repo 根目錄起算。
	webCDVersionFile = "apps/web/package.json"
	// webCDTagAssignment 是 version job 組出 tag 名稱的指令值：web-v 前綴加上版號。
	webCDTagAssignment = "web-v${VERSION}"
	// webCDSkipClause 是 release job 的 if 在四個來源條件之外多的條件：version job 判斷 tag 還不存在 (skip 是 false) 才發版。
	webCDSkipClause = "needs.version.outputs.skip == 'false'"
	// webCDVerifyStepName 是 release job 裡確認 commit 位於 main 的步驟名稱。
	webCDVerifyStepName = "Verify commit is on main"
	// webCDCreateReleaseAction 是建立 tag 與 Release 用的本地 action。
	webCDCreateReleaseAction = "./.github/actions/create-release"
	// webCDTagOutput 是 release job 取得 tag 名稱的運算式，tag 名稱由 version job 輸出。
	webCDTagOutput = "${{ needs.version.outputs.tag }}"
	// webCDReleaseTitle 是 release job 建立 Release 的標題：Web 加上 version job 輸出的版號。
	webCDReleaseTitle = "Web v${{ needs.version.outputs.version }}"
	// webCDActionTagInput 是 create-release action 內部引用 tag 輸入的運算式。
	webCDActionTagInput = "${{ inputs.tag }}"
)

// webCDTagCheckBlock 從 version 步驟的腳本裡找出判斷 tag 是否已存在的那個 if 區塊，回傳 if 開頭行與 fi 行之間的行 (每行已去掉前後空白)。
// 找不到以 if git rev-parse --verify 開頭、以 ; then 結尾的開頭行，找不到結尾的 fi，或中間又有以 if 開頭的巢狀 if 時，回傳 false。
func webCDTagCheckBlock(run string) ([]string, bool) {
	// lines 是腳本的每一行，已去掉前後空白
	lines := strings.Split(run, "\n")
	// index 是目前處理的行號，從 0 開始
	for index := range lines {
		lines[index] = strings.TrimSpace(lines[index])
	}
	// start 是判斷 tag 的 if 開頭行的行號，找不到時是 -1
	start := slices.IndexFunc(lines, func(line string) bool {
		return strings.HasPrefix(line, "if git rev-parse --verify ") && strings.HasSuffix(line, "; then")
	})
	if start < 0 {
		return nil, false
	}
	// fiOffset 是 if 開頭行之後、第一個內容剛好是 fi 的行，離開頭行隔了幾行；找不到時是 -1
	fiOffset := slices.Index(lines[start+1:], "fi")
	if fiOffset < 0 {
		return nil, false
	}
	// block 是 if 開頭行與 fi 行之間的行
	block := lines[start+1 : start+1+fiOffset]
	// 中間不能再有以 if 或 elif 開頭的行 (巢狀的 if 或多出的分支)，否則分不清 skip 的值屬於哪一支
	if slices.ContainsFunc(block, func(line string) bool {
		return strings.HasPrefix(line, "if ") || strings.HasPrefix(line, "elif ")
	}) {
		return nil, false
	}
	return block, true
}

// webCDStepsUsing 回傳步驟清單裡 uses 以 prefix 開頭的步驟，順序和清單相同；沒有時回傳 nil。
func webCDStepsUsing(steps []stepView, prefix string) []stepView {
	var found []stepView
	for _, step := range steps {
		if strings.HasPrefix(step.Uses, prefix) {
			found = append(found, step)
		}
	}
	return found
}

// webCDActionSteps 載入本地 action (uses: ./.github/actions/<名稱>) 的 action.yml，回傳 composite action 的步驟；
// action.yml 與 workflow 一樣是單一份 YAML mapping，借用 LoadWorkflow 載入 (和 requireActionInputs 的做法相同)。
// 失敗時讓測試立刻失敗。
func webCDActionSteps(t *testing.T, uses string) []stepView {
	t.Helper()
	directory, isLocal := strings.CutPrefix(uses, "./")
	if !isLocal {
		t.Fatalf("%s 不是本地 action，無法載入它的步驟", uses)
	}
	path, err := contract.RepoPath(directory, "action.yml")
	if err != nil {
		t.Fatalf("找不到本地 action %s 的 action.yml：%v", uses, err)
	}
	action, err := contract.LoadWorkflow(path)
	if err != nil {
		t.Fatalf("載入本地 action %s 失敗：%v", uses, err)
	}
	runs, ok := contract.Lookup(action.Document, "runs")
	if !ok {
		t.Fatalf("本地 action %s 沒有 runs 設定", uses)
	}
	return jobSteps(t, runs, uses)
}

// spectra-scenario: delivery-pipelines / Release from a push to main
// TestWebCDReleasesOnTriggeringCommit 確認 Web CD 在 tag 還不存在時，於觸發的那個 commit 上建立 web-v<版號> tag 與 Release，這條鏈的每一環：
//   - version job：tag 名稱是 web-v 加上 apps/web/package.json 的版號；tag 已存在時輸出 skip=true、不存在時輸出 skip=false；
//     skip、tag、version 三個值都由 job outputs 交給 release job。
//   - release job：依賴 version job，而且只在 skip 是 false 時才執行；checkout 的是觸發 CI 驗證過的那個 commit (head_sha，不是別的 ref)，
//     而且只有這一個 checkout；確認 commit 位於 main 的步驟排在建立 tag 之前；
//     最後一個步驟呼叫 create-release，tag 與標題都取自 version job 的輸出。
//   - create-release action：tag 打在目前 checkout 的 commit (git tag 不指定別的 commit)，推送這個 tag，並以同一個 tag 建立 GitHub Release。
//
// 來源條件 (CI 成功、push、本 repo、main) 與「確認 commit 位於 main」的細節由 TestWebCDOnlyRunsForMainPushes 檢查，這裡只檢查發版的接線。
func TestWebCDReleasesOnTriggeringCommit(t *testing.T) {
	workflow, steps := loadWebCD(t)

	// version job：tag 名稱與 skip 的判斷，以及三個輸出
	versionJob := mustJob(t, workflow, "version")
	for _, name := range []string{"skip", "tag", "version"} {
		want := "${{ steps." + webCDVersionStepID + ".outputs." + name + " }}"
		if got, _ := textAt(versionJob, "outputs", name); got != want {
			t.Errorf("version job 的輸出 %s 必須是 %s (交給 release job)，實際是 %q", name, want, got)
		}
	}
	extract := mustStepByID(t, steps["version"], "version", webCDVersionStepID)
	reads := findCommands(extract.Run, "node", "-p")
	if len(reads) != 1 || len(reads[0]) != 3 || !strings.Contains(reads[0][2], webCDVersionFile) || !strings.Contains(reads[0][2], ".version") {
		t.Errorf("version 步驟必須以 node -p 從 %s 讀取 version 欄位，實際讀取版號的指令是 %q", webCDVersionFile, reads)
	}
	if got, found := shellAssignmentValue(extract.Run, "TAG"); !found || got != webCDTagAssignment {
		t.Errorf("version 步驟的 tag 名稱必須是 TAG=%q (web-v 前綴加上版號)，實際是 %q (有指定：%v)", webCDTagAssignment, got, found)
	}
	checks := findCommands(extract.Run, "git", "rev-parse", "--verify")
	if len(checks) != 1 || !slices.Contains(checks[0], "refs/tags/${TAG}") {
		t.Errorf("version 步驟必須以 git rev-parse --verify 判斷 refs/tags/${TAG} 是否已存在，實際的判斷指令是 %q", checks)
	}
	for _, output := range []string{"skip=true", "skip=false", "version=${VERSION}", "tag=${TAG}"} {
		if got := findCommands(extract.Run, "echo", output, ">>", "$GITHUB_OUTPUT"); len(got) != 1 {
			t.Errorf("version 步驟必須剛好有一行 echo \"%s\" >> \"$GITHUB_OUTPUT\"，實際有 %d 行", output, len(got))
		}
	}
	// 判斷 tag 是否存在的 if 區塊：else 之前是 tag 已存在的那一支 (then)，else 之後是 tag 不存在的那一支 (else)，兩支各自輸出的 skip 值都要對
	// block 是 if 開頭行與 fi 行之間的行；找不到這個區塊時 found 為 false
	block, found := webCDTagCheckBlock(extract.Run)
	// elseCount 是區塊裡內容剛好是 else 的行數；找不到區塊時是 0
	elseCount := 0
	for _, line := range block {
		if line == "else" {
			elseCount++
		}
	}
	if !found {
		t.Errorf("version 步驟必須是 if git rev-parse --verify ...; then (tag 已存在) 輸出 skip=true，else (tag 不存在) 輸出 skip=false，fi 結束；找不到這樣的 if 區塊 (缺少 if 開頭行或 fi，或中間又有巢狀的 if 或 elif)")
	} else if elseCount != 1 {
		t.Errorf("version 步驟的 if 區塊必須剛好有一行 else，用來分開 tag 已存在與不存在兩支，實際有 %d 行", elseCount)
	} else {
		// elseAt 是 else 那一行在區塊裡的行號
		elseAt := slices.Index(block, "else")
		// thenText 是 tag 已存在那一支 (else 之前) 的所有行，以換行接起來
		thenText := strings.Join(block[:elseAt], "\n")
		// elseText 是 tag 不存在那一支 (else 之後) 的所有行，以換行接起來
		elseText := strings.Join(block[elseAt+1:], "\n")
		if !slices.Contains(block[:elseAt], webCDSkipTrueLine) {
			t.Errorf("version 步驟的 if 區塊中，tag 已存在 (else 之前) 的那一支必須有一行 %s，實際沒有", webCDSkipTrueLine)
		}
		if strings.Contains(thenText, "skip=false") {
			t.Errorf("version 步驟的 if 區塊中，tag 已存在 (else 之前) 的那一支不能輸出 skip=false，skip 的值可能放到錯的分支")
		}
		if !slices.Contains(block[elseAt+1:], webCDSkipFalseLine) {
			t.Errorf("version 步驟的 if 區塊中，tag 不存在 (else 之後) 的那一支必須有一行 %s，實際沒有", webCDSkipFalseLine)
		}
		if strings.Contains(elseText, "skip=true") {
			t.Errorf("version 步驟的 if 區塊中，tag 不存在 (else 之後) 的那一支不能輸出 skip=true，skip 的值可能放到錯的分支")
		}
	}

	// release job：依賴 version job、只在 tag 不存在時執行
	releaseJob := mustJob(t, workflow, "release")
	if needs := jobNeeds(t, releaseJob, "release"); !slices.Contains(needs, "version") {
		t.Errorf("release job 必須依賴 version job (取得 tag 與 skip)，實際的 needs 是 %q", needs)
	}
	expression, hasCondition := textAt(releaseJob, "if")
	if !hasCondition {
		t.Errorf("release job 沒有 if 條件，tag 已存在時也會再建立一次")
	} else {
		if !slices.Contains(conditionClauses(expression), webCDSkipClause) {
			t.Errorf("release job 的 if 缺少條件 %q (version job 判斷 tag 不存在才發版)，實際的條件是 %q", webCDSkipClause, conditionClauses(expression))
		}
		if strings.Contains(expression, "||") {
			t.Errorf("release job 的 if 含有 ||，skip 的條件可能被繞過：%s", expression)
		}
	}

	// release job：checkout 觸發的 commit，確認在 main 之後才建立 tag 與 Release
	releaseSteps := steps["release"]
	checkouts := webCDStepsUsing(releaseSteps, "actions/checkout@")
	if len(checkouts) != 1 {
		t.Fatalf("release job 必須剛好有一個 actions/checkout (tag 才會打在那個 commit 上)，實際有 %d 個", len(checkouts))
	}
	checkout := checkouts[0]
	if checkout.With["ref"] != headSHAExpression {
		t.Errorf("release job 的 checkout 必須取 %s (觸發的那個 commit)，實際是 %q", headSHAExpression, checkout.With["ref"])
	}
	verify := mustStepByName(t, releaseSteps, "release", webCDVerifyStepName)
	creates := webCDStepsUsing(releaseSteps, webCDCreateReleaseAction)
	if len(creates) != 1 {
		t.Fatalf("release job 必須剛好有一個步驟呼叫 %s 建立 tag 與 Release，實際有 %d 個", webCDCreateReleaseAction, len(creates))
	}
	create := creates[0]
	if checkout.Index >= verify.Index || verify.Index >= create.Index {
		t.Errorf("release job 的步驟順序必須是 checkout (第 %d 個)、確認 commit 位於 main (第 %d 個)、建立 tag 與 Release (第 %d 個)", checkout.Index+1, verify.Index+1, create.Index+1)
	}
	if create.Index != len(releaseSteps)-1 {
		t.Errorf("建立 tag 與 Release 必須是 release job 的最後一個步驟 (第 %d 個)，實際在第 %d 個", len(releaseSteps), create.Index+1)
	}
	requireActionInputs(t, create)
	if create.With["tag"] != webCDTagOutput {
		t.Errorf("建立 Release 的 tag 必須取自 version job 的輸出 %s，實際是 %q", webCDTagOutput, create.With["tag"])
	}
	if create.With["title"] != webCDReleaseTitle {
		t.Errorf("Release 標題必須是 %s (Web 加上 version job 輸出的版號)，實際是 %q", webCDReleaseTitle, create.With["title"])
	}

	// create-release action：tag 打在目前 checkout 的 commit 上，推送後以同一個 tag 建立 Release
	var tagCommands, pushCommands, releaseCommands [][]string
	for _, step := range webCDActionSteps(t, create.Uses) {
		tagCommands = append(tagCommands, findCommands(step.Run, "git", "tag")...)
		pushCommands = append(pushCommands, findCommands(step.Run, "git", "push")...)
		releaseCommands = append(releaseCommands, findCommands(step.Run, "gh", "release", "create")...)
	}
	if wantTag := []string{"git", "tag", webCDActionTagInput}; len(tagCommands) != 1 || !slices.Equal(tagCommands[0], wantTag) {
		t.Errorf("create-release 必須剛好執行一次 %q (不指定別的 commit，tag 才會打在 checkout 的那個 commit 上)，實際是 %q", wantTag, tagCommands)
	}
	if wantPush := []string{"git", "push", "origin", webCDActionTagInput}; len(pushCommands) != 1 || !slices.Equal(pushCommands[0], wantPush) {
		t.Errorf("create-release 必須剛好執行一次 %q (把 tag 推回 GitHub)，實際是 %q", wantPush, pushCommands)
	}
	if len(releaseCommands) != 1 || len(releaseCommands[0]) < 4 || releaseCommands[0][3] != webCDActionTagInput {
		t.Errorf("create-release 必須剛好執行一次 gh release create %s (以同一個 tag 建立 Release)，實際是 %q", webCDActionTagInput, releaseCommands)
	}
}
