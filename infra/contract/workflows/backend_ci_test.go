package workflows

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// backendCITemplatesJob 是 Backend CI 檢查 photo-resources 模板的 job 名稱。
const backendCITemplatesJob = "templates"

// backendCILintJob 是 Backend CI 以 Ruff 檢查程式碼風格的 job 名稱，只檢查、不寫入。
const backendCILintJob = "lint"

// backendCILintAutofixJob 是 Backend CI 在 PR 上自動修正 Ruff 問題並推回 PR 分支的 job 名稱，
// 也是整份 workflow 唯一能取得 App 私鑰、以 App 的安裝 token 推送的 job (GITHUB_TOKEN 在整份 workflow 都只能讀取)。
const backendCILintAutofixJob = "lint-autofix"

// backendCITestJob 是 Backend CI 執行 Python 單元測試的 job 名稱。
const backendCITestJob = "test"

// backendCIImageJob 是 Backend CI 只建置 Python 映像、不推送的 job 名稱。
const backendCIImageJob = "image"

// backendCIDockerfile 是 image job 建置映像使用的 Dockerfile，以 repo 根目錄起算，必須和 Backend CD 部署的是同一個。
const backendCIDockerfile = "apps/backend/Dockerfile"

// backendCIBuildDirectory 是 image job 的建置目錄 (docker build 的最後一個參數)，以 repo 根目錄起算。
const backendCIBuildDirectory = "apps/backend"

// backendCIContractPackages 是 Backend CI 模板檢查 job 在 infra/contract 執行 go test 必須依序列出的套件，不多也不少：
// 根套件 (.)、共用模板的一致性檢查 (shared 子套件) 與平台的一致性檢查 (platform 子套件)。
// 根套件放著公開入口偵測、刪除政策分類表等共用函式與它們的自測；Backend CD 只等 Backend CI，
// 這些自測若只剩 Infra CI 會執行，偵測器退化時部署關卡就擋不住，所以 Backend CI 也要執行根套件 (觸發路徑本來就含根套件的檔案)。
// platform 子套件是跨發版線的檢查：它比對 photo-resources 與 AI 解析器、photo-storage 的 export 名稱 (名稱衝突與 API Gateway 的匯入對照)，
// 只改 photo-resources 的 export 時，Backend CD 部署前就會跑到它；Platform CI 與 Backend Go CI 也各自執行同一個套件。
// 其他子套件由 Infra CI 與各自的 CI 負責。
var backendCIContractPackages = []string{".", "./shared", "./platform"}

// backendCISetupUVActionPrefix 是安裝 uv 的 action (astral-sh/setup-uv) 在步驟 uses 的開頭，含 @ 才不會誤認名稱只是前綴相同的其他 action。
const backendCISetupUVActionPrefix = "astral-sh/setup-uv@"

// backendCISetupUVCacheKey 是 setup-uv 控制快取的 with 輸入名稱；lint-autofix 必須明確把它設成 false。
const backendCISetupUVCacheKey = "enable-cache"

// backendCILintFailureClause 是 lint job 最後那個讓 job 失敗的步驟，if 必須剛好是的「Ruff 檢查有問題」條件：
// Ruff 的 lint 檢查或 format 檢查任何一個失敗 (這兩個步驟都設了 continue-on-error，失敗時只留下 outcome)。
const backendCILintFailureClause = "steps.lint_check.outcome == 'failure' || steps.format_check.outcome == 'failure'"

// backendCILintOutputName 是 lint job 宣告、交給 lint-autofix 判斷要不要自動修正的輸出名稱：Ruff 檢查有沒有問題。
// lint-autofix 的 if 以 needs.lint.outputs.issues_found 讀它；輸出若改名而 if 沒跟著改，lint-autofix 會永遠被略過。
const backendCILintOutputName = "issues_found"

// backendCILintOutputExpression 是 lint job 的 outputs.issues_found 必須有的內容 (多餘的空白與換行壓成一個空格之後比對)：
// Ruff 的 lint 檢查或 format 檢查任何一個失敗 (這兩個步驟都設了 continue-on-error，失敗時只留下 outcome)。
const backendCILintOutputExpression = "${{ steps.lint_check.outcome == 'failure' || steps.format_check.outcome == 'failure' }}"

// backendCILintCheckStepID 是 lint job 執行 ruff check (只檢查) 的步驟 id，設了 continue-on-error，輸出與最後的失敗步驟靠它的 outcome 判斷。
const backendCILintCheckStepID = "lint_check"

// backendCIFormatCheckStepID 是 lint job 執行 ruff format --check 的步驟 id，設了 continue-on-error，輸出與最後的失敗步驟靠它的 outcome 判斷。
const backendCIFormatCheckStepID = "format_check"

// backendCITriggerPaths 是 Backend CI 的 push 與 pull_request 觸發路徑都必須恰好等於的清單 (元素與順序都相同)：
// 後端程式、Python 與 Go 共用的任務案例 (contracts/job/)、photo-resources 模板與它的兩個參數檔 (正式與測試)、共用模板的一致性檢查 (shared 子套件) 與它依賴的根套件 (*.go、go.mod、go.sum)、cfn-lint 的安裝 action (.github/actions/setup-cfn-lint/**)、workflow 本身，
// 以及 Dev Container 的 Dockerfile (.devcontainer/Dockerfile：它的 uv 映像必須和 apps/backend/Dockerfile 的相同，由 Backend CI 的 Python 測試檢查)。
// 兩個事件監聽同一組路徑：合併到 main 之後 Backend CI 成功會接著觸發 Backend CD，CD 依版號決定部署或略過
// (版號已發布時略過，並以 notice 列出沒有部署的變更)，所以只改一致性檢查或測試環境參數檔的合併，Backend CI 照常執行、Backend CD 成功略過，不必 bump 版號。
// 不含 AI 解析器與 API Gateway 的檔案，見 backendCIExcludedPaths。
var backendCITriggerPaths = []string{
	"apps/backend/**",
	"contracts/job/**",
	"infra/photo-resources.yaml",
	"infra/params/prod-photo-resources.json",
	"infra/params/test-photo-resources.json",
	"infra/contract/shared/**",
	"infra/contract/*.go",
	"infra/contract/go.mod",
	"infra/contract/go.sum",
	".github/workflows/backend-ci.yml",
	".github/actions/setup-cfn-lint/**",
	".devcontainer/Dockerfile",
}

// backendCITriggerSamples 是實際的檔案路徑，push 與 pull_request 的觸發路徑都必須涵蓋它們 (這些檔案變更時 Backend CI 都要執行)：
// 後端檔案 (由萬用字元 apps/backend/** 涵蓋)、Python 與 Go 共用的任務案例 contracts/job/cases.json (由萬用字元 contracts/job/** 涵蓋)、測試環境的 photo-resources 參數檔、共用模板一致性檢查 (shared 子套件) 的兩個檔案，以及根套件的 go.mod 與 go.sum。
// 根套件的 *.go 檔不逐一列出，由測試讀取 infra/contract 資料夾，確認每個 *.go 檔都被涵蓋。
var backendCITriggerSamples = []string{
	"apps/backend/Dockerfile",
	"apps/backend/src/app.py",
	"contracts/job/cases.json",
	"infra/params/test-photo-resources.json",
	"infra/contract/shared/photo_resources_test.go",
	"infra/contract/shared/paths.go",
	"infra/contract/go.mod",
	"infra/contract/go.sum",
}

// backendCIExcludedPaths 是 Backend CI 的 push 與 pull_request 觸發路徑都不能涵蓋的檔案：
// AI 解析器的模板、參數檔與它的一致性檢查只牽動 Go 的部署；平台 (API Gateway) 的模板、版號檔、參數檔與一致性檢查則由 Platform CI 檢查、Platform CD 部署。
// 兩者都不能觸發 Python 的正式部署。
var backendCIExcludedPaths = []string{
	"infra/ai-parser.yaml",
	"infra/params/test-ai-parser.json",
	"infra/params/prod-ai-parser.json",
	"infra/contract/aiparser/ai_parser_test.go",
	"infra/platform/api-gateway.yaml",
	"infra/platform/VERSION",
	"infra/params/prod-api-gateway.json",
	"infra/params/test-api-gateway.json",
	"infra/contract/platform/api_gateway_test.go",
}

// triggerPaths 回傳 workflow 在某個事件 (例如 push、pull_request) 上設定的 paths 篩選清單，沒有設定時讓測試立刻失敗。
func triggerPaths(t *testing.T, workflow *contract.Workflow, event string) []string {
	t.Helper()
	triggers, ok := workflow.Triggers()
	if !ok {
		t.Fatalf("%s 沒有 on 觸發設定", workflow.Path)
	}
	node, ok := contract.Lookup(triggers, event, "paths")
	if !ok {
		t.Fatalf("%s 的 %s 觸發沒有設定 paths", workflow.Path, event)
	}
	return stringList(t, node, "on."+event+".paths")
}

// backendCIPathDifference 比較兩份觸發路徑清單，回傳白話的差異說明；元素與順序都相同時回傳空字串。
// leftName 與 rightName 是兩份清單的稱呼 (例如 push、pull_request)，只用在說明文字裡：
// 依序說明只在 left 有的路徑、只在 right 有的路徑；兩邊的路徑集合相同、但順序或重複的次數不同時，改說明這一點。
func backendCIPathDifference(leftName string, left []string, rightName string, right []string) string {
	if slices.Equal(left, right) {
		return ""
	}
	// onlyLeft 是只在 left 有的路徑
	onlyLeft := slices.DeleteFunc(slices.Clone(left), func(path string) bool { return slices.Contains(right, path) })
	// onlyRight 是只在 right 有的路徑
	onlyRight := slices.DeleteFunc(slices.Clone(right), func(path string) bool { return slices.Contains(left, path) })
	// differences 是要回報的差異說明，依序是只在 left 有的路徑、只在 right 有的路徑
	var differences []string
	if len(onlyLeft) > 0 {
		differences = append(differences, fmt.Sprintf("只在 %s 有 %q", leftName, onlyLeft))
	}
	if len(onlyRight) > 0 {
		differences = append(differences, fmt.Sprintf("只在 %s 有 %q", rightName, onlyRight))
	}
	if len(differences) == 0 {
		differences = append(differences, "兩邊的路徑相同，但順序或重複的次數不同")
	}
	return strings.Join(differences, "；")
}

// spectra-scenario: delivery-pipelines / Leave the Python production stacks untouched by AI parser template changes
// spectra-scenario: delivery-pipelines / Merge a contract-only change without a version bump
// spectra-scenario: delivery-pipelines / Leave the Python release line untouched by API Gateway changes
// TestBackendCITriggerPaths 確認 Backend CI 的 push 與 pull_request 監聽同一組觸發路徑。
// 兩個事件的路徑清單必須完全相同 (元素與順序都一樣，不同時訊息會列出兩邊的差異)，而且都恰好等於 backendCITriggerPaths：
// 後端程式、Python 與 Go 共用的任務案例 (contracts/job/)、photo-resources 模板、測試與正式環境的 photo-resources 參數檔、共用模板的一致性檢查 (shared 子套件) 與它依賴的根套件 (infra/contract/*.go、go.mod、go.sum)、cfn-lint 的安裝 action (.github/actions/setup-cfn-lint/**)、workflow 本身，以及 Dev Container 的 Dockerfile。
// 合併到 main 之後 Backend CI 成功會接著觸發 Backend CD，CD 依版號決定部署或略過 (版號已發布時略過，並以 notice 列出沒有部署的變更)，
// 所以只改共用模板一致性檢查或測試環境參數檔的合併，Backend CI 照常執行、Backend CD 成功略過，不必 bump 版號。
// 兩個事件都必須涵蓋後端檔案、共用的任務案例 (contracts/job/cases.json)、測試環境參數檔、共用模板的一致性檢查，以及 infra/contract 根套件的每個 *.go 檔；
// 而且都不能涵蓋 AI 解析器與 API Gateway 的模板、參數檔與一致性檢查 (AI 解析器只牽動 Go 的部署，API Gateway 由 Platform CI 檢查、Platform CD 部署，都不能觸發 Python 的正式部署)；
// 路徑裡沒有萬用字元的檔案都要真的存在。
func TestBackendCITriggerPaths(t *testing.T) {
	workflow := loadWorkflowFile(t, backendCIFile)
	push := triggerPaths(t, workflow, "push")
	pullRequest := triggerPaths(t, workflow, "pull_request")

	// push 與 pull_request 必須監聽同一組路徑 (元素與順序都相同)，不同時列出兩邊的差異
	if diff := backendCIPathDifference("push", push, "pull_request", pullRequest); diff != "" {
		t.Errorf("push 與 pull_request 的觸發路徑必須完全相同 (元素與順序都一樣)：%s。push 是 %q，pull_request 是 %q", diff, push, pullRequest)
	}

	// 根套件的 Go 檔案不逐一列名：讀取 infra/contract 資料夾，每個 *.go 檔都必須被兩個事件的樣式涵蓋，
	// 之後新增根套件的檔案也會自動被檢查
	contractDirectory, err := contract.RepoPath("infra", "contract")
	if err != nil {
		t.Fatalf("找不到 repo 根目錄：%v", err)
	}
	entries, err := os.ReadDir(contractDirectory)
	if err != nil {
		t.Fatalf("讀取資料夾 %s 失敗：%v", contractDirectory, err)
	}
	var rootGoFiles []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		rootGoFiles = append(rootGoFiles, "infra/contract/"+entry.Name())
	}
	if len(rootGoFiles) == 0 {
		t.Errorf("資料夾 %s 底下沒有任何 .go 檔，掃描範圍不對，這項檢查等於沒有做", contractDirectory)
	}

	for _, event := range []struct {
		// name 是觸發事件的名稱。
		name string
		// paths 是這個事件實際設定的路徑清單。
		paths []string
	}{{"push", push}, {"pull_request", pullRequest}} {
		// 恰好等於預期清單：任何一邊多出或少了路徑都會失敗
		if diff := backendCIPathDifference(event.name, event.paths, "預期清單", backendCITriggerPaths); diff != "" {
			t.Errorf("%s 的觸發路徑必須恰好是 %q (元素與順序都一樣)，差異：%s", event.name, backendCITriggerPaths, diff)
		}
		for _, path := range backendCITriggerSamples {
			if !anyGlobMatches(event.paths, path) {
				t.Errorf("%s 的觸發路徑沒有涵蓋 %s：這個檔案變更時 Backend CI 必須執行，實際的路徑是 %q", event.name, path, event.paths)
			}
		}
		for _, path := range rootGoFiles {
			if !anyGlobMatches(event.paths, path) {
				t.Errorf("%s 的觸發路徑沒有涵蓋根套件的 %s：共用模板的一致性檢查依賴根套件，它變更時 Backend CI 必須執行，實際的路徑是 %q", event.name, path, event.paths)
			}
		}
		// 兩個事件都不能涵蓋 AI 解析器的檔案
		for _, path := range backendCIExcludedPaths {
			if anyGlobMatches(event.paths, path) {
				t.Errorf("%s 的觸發路徑涵蓋了 %s：AI 解析器的變更不能觸發 Backend CI，實際的路徑是 %q", event.name, path, event.paths)
			}
		}
		// 觸發路徑裡寫的每個檔案 (沒有萬用字元的) 都要真的存在，避免檔名打錯時觸發條件悄悄失效
		for _, path := range event.paths {
			if strings.ContainsAny(path, "*?[") {
				continue
			}
			fullPath, err := contract.RepoPath(path)
			if err != nil {
				t.Fatalf("找不到 repo 根目錄：%v", err)
			}
			if _, err := os.Stat(fullPath); err != nil {
				t.Errorf("%s 的觸發路徑 %s 指向的檔案不存在：%v", event.name, path, err)
			}
		}
	}
}

// spectra-scenario: delivery-pipelines / Run the cross-line checks in each CI
// spectra-scenario: delivery-pipelines / Run the cross-line checks in each CI / cross-line checks by CI
//
// TestBackendCITemplateChecksJob 確認 Backend CI 的模板檢查 job：
// 只有 contents: read 權限、checkout 不保存憑證、沒有 environment 與 secret；
// 以 cfn-lint 檢查 photo-resources 模板 (而且只檢查它)：執行 cfn-lint 的步驟，run 去掉前後空白、把反斜線續行接回一行之後必須逐字等於 cfn-lint infra/photo-resources.yaml
// (不能在前面加 exit 0 或 set +e、後面加 || true 或 ; true、多一行其他指令；共用的比對規則見 exactRunProblem)，而且實際在 repo 根目錄執行；
// cfn-lint 的安裝方式與版本不在這裡看守，由 TestSetupCfnLintActionPinsOneVersion、TestTemplateLintJobsUseSetupCfnLintAction 與 TestWorkflowsDoNotInstallCfnLintDirectly 負責；
// 並在 infra/contract 目錄執行 go test：整個 job 所有步驟合起來只有一個 go test 指令 (不能在別的步驟另外加一個)，
// 指令與步驟的 run 都逐字等於 go test -race -count=1 . ./shared ./platform
// (不能少掉 -count=1，也不能多加 -run、-short 等選項，套件不能多列、少列或換順序；run 也不能在前面加 exit 0 或 set +e、後面加 || true 或 ; true、多一行其他指令；共用的比對規則見 goTestStepProblems)，Go 版本取自 infra/contract/go.mod；
// go test 所在的 workflow、job 與步驟三層的 env 都不能設 GOFLAGS，job 裡任何步驟的 run 也不能提到它 (見 goFlagsProblems)。
// 兩個步驟的工作目錄都以實際生效的值判斷 (步驟自己指定，沒指定時取自 job 層級、再取自 workflow 層級的 defaults.run.working-directory，見 workflowStepWorkingDirectory)；
// checkout 只取觸發這次 CI 的 commit、不保存憑證，由 required_checks_rules_test.go 的單一清單套用。
func TestBackendCITemplateChecksJob(t *testing.T) {
	workflow := loadWorkflowFile(t, backendCIFile)
	job := mustJob(t, workflow, backendCITemplatesJob)

	grants, present := permissionsOf(t, job, backendCITemplatesJob)
	if !present || !maps.Equal(grants, map[string]string{"contents": "read"}) {
		t.Errorf("模板檢查 job 的 permissions 必須只有 contents: read，實際是 %v (有宣告：%v)", grants, present)
	}
	if _, has := contract.Lookup(job, "environment"); has {
		t.Errorf("模板檢查 job 不能宣告 environment：它不部署任何東西")
	}
	for _, text := range allTexts(job) {
		if strings.Contains(text, "secrets.") || strings.Contains(text, "vars.") {
			t.Errorf("模板檢查 job 不能讀取 secret 或 variable (%q)", text)
		}
	}

	steps := jobSteps(t, job, backendCITemplatesJob)
	checkout, ok := findStep(steps, func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "actions/checkout@")
	})
	if !ok {
		t.Fatalf("模板檢查 job 必須 checkout 程式碼")
	}
	if checkout.With["persist-credentials"] != "false" {
		t.Errorf("模板檢查 job 的 checkout 必須設 persist-credentials: false，實際是 %q", checkout.With["persist-credentials"])
	}

	lintStep, ok := findStep(steps, func(step stepView) bool {
		return len(findCommands(step.Run, "cfn-lint")) > 0
	})
	if !ok {
		t.Fatalf("模板檢查 job 必須執行 cfn-lint")
	}
	// run 必須只有那一個 cfn-lint 指令，逐字等於 cfn-lint 後面依序接 photo-resources 模板：
	// 只看抽出來的指令與參數，看不到前面的 exit 0、後面的 || true 這類 shell 控制流程
	requireExactRun(t, lintStep, "cfn-lint "+strings.Join(backendSharedTemplates, " "))
	// 以實際生效的工作目錄判斷 (空字串是 repo 根目錄)：infra/photo-resources.yaml 以根目錄起算，步驟沒寫時會繼承 job 或 workflow 層級的預設
	requireStepWorkingDirectory(t, workflow, backendCITemplatesJob, lintStep, "cfn-lint (模板路徑以 repo 根目錄起算)", "")
	lintCommands := findCommands(lintStep.Run, "cfn-lint")
	if len(lintCommands) != 1 {
		t.Fatalf("模板檢查 job 必須剛好有一個 cfn-lint 指令，實際有 %d 個", len(lintCommands))
	}
	linted := slices.Sorted(slices.Values(lintCommands[0][1:]))
	if want := slices.Sorted(slices.Values(backendSharedTemplates)); !slices.Equal(linted, want) {
		t.Errorf("cfn-lint 必須剛好檢查 photo-resources 模板 %q，實際檢查的是 %q", want, linted)
	}

	setupGo, ok := findStep(steps, func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "actions/setup-go@")
	})
	if !ok {
		t.Fatalf("模板檢查 job 必須以 actions/setup-go 安裝 Go")
	}
	if setupGo.With["go-version-file"] != "infra/contract/go.mod" {
		t.Errorf("Go 版本必須取自 infra/contract/go.mod，實際是 %q", setupGo.With["go-version-file"])
	}
	// 收集整個 job 所有步驟的 go test，必須剛好一個：不能只看第一個含 go test 的步驟，後面另外多加的 go test 也要被看到
	goTest := requireSingleGoTest(t, backendCITemplatesJob, steps)
	// 模板檢查與契約測試是 Backend CD 部署前的關卡：job 與執行 cfn-lint、go test 的步驟都必須無條件執行，
	// 不能被 if 略過 (例如只在 pull_request 執行、main 的 push 略過)、被 continue-on-error 放行，job 也不能有 needs
	requireUnconditionalChecks(t, workflow, backendCITemplatesJob, job, lintStep, goTest.Step)
	// 以實際生效的工作目錄判斷：步驟沒寫時會繼承 job 或 workflow 層級的預設，只看步驟自己的欄位會誤判
	requireStepWorkingDirectory(t, workflow, backendCITemplatesJob, goTest.Step, "go test", "infra/contract")
	// 指令與步驟的 run 都必須逐字等於 go test -race -count=1 . ./shared ./platform，所以也不會含其他子套件 (./...、./aiparser、./account、./workflows)：
	// 那些子套件由 Infra CI 與各自的 CI 檢查；少掉 ./platform，只改 photo-resources 的 export 時，Backend CD 部署前就不會跑到 platform 的名稱衝突與匯入對照；少掉 -count=1，Go 可能沿用上次的測試結果，模板改了也沒有重新檢查；
	// 少列根套件 (.)，根套件的自測就沒有任何會擋住 Backend CD 的 CI 執行；
	// 多加 -run、-short 等選項，也可能讓測試被篩掉、一個都不執行，CI 卻仍然顯示成功；
	// run 前面加 exit 0 或 set +e、後面加 || true 或 ; true、多一行其他指令，指令本身仍然是對的，但測試沒有真的執行或沒有決定步驟的結果，Backend CD 照樣部署
	requireExactGoTestStep(t, goTest, backendCIContractPackages...)
	// go test 所在的 workflow、job 與步驟三層的 env 都不能設 GOFLAGS，job 裡任何步驟的 run 也不能提到它 (寫進 $GITHUB_ENV 或 go env -w)：
	// Go 會把 GOFLAGS 當成額外的參數，設成 -run=^$ 就是指令與 run 一個字都沒變、卻一個測試都不執行，CI 照樣成功，Backend CD 照樣部署 (共用的規則見 goFlagsProblems)
	requireNoGoFlags(t, workflow, backendCITemplatesJob, job, steps)
	if setupGo.Index >= goTest.Step.Index {
		t.Errorf("必須先安裝 Go (第 %d 個步驟) 再執行 go test (第 %d 個步驟)", setupGo.Index+1, goTest.Step.Index+1)
	}
}

// TestBackendCINoGitHubTokenWrite 確認整份 Backend CI 沒有任何 job 以 GITHUB_TOKEN 寫入：
// workflow 層級與每個 job (含 lint-autofix) 的 permissions 都沒有 write，而且每個 job 都有明確的 permissions (自己宣告，或由 workflow 層級宣告)。
// 把修正推回 PR 分支的寫入權限改由 GitHub App 的安裝 token 負責：以 GITHUB_TOKEN 推回的 commit 不會觸發 CI，以 App token 推回的才會。
func TestBackendCINoGitHubTokenWrite(t *testing.T) {
	workflow := loadWorkflowFile(t, backendCIFile)
	requireNoGitHubTokenWrite(t, workflow)
}

// TestBackendCIPrivateKeyOnlyInAutofix 確認整份 Backend CI 只有 lint-autofix 這一個 job 引用 App 的私鑰 secret (AUTOFIX_APP_PRIVATE_KEY)：
// workflow 層級與其他 job 都不能引用，任何 job 也不能整包取用 secrets (toJSON(secrets) 之類) 或寫 secrets: inherit。
// 有了私鑰就能產生可以推送到本 repo 任何分支的 App token，所以只有修正 job 拿得到。
func TestBackendCIPrivateKeyOnlyInAutofix(t *testing.T) {
	workflow := loadWorkflowFile(t, backendCIFile)
	requirePrivateKeyOnlyIn(t, workflow, backendCILintAutofixJob)
}

// spectra-scenario: delivery-pipelines / 本 repo 的 PR 格式不符時檢查失敗，修正推回後通過
// spectra-scenario: delivery-pipelines / 本 repo 的 PR 格式不符時檢查失敗，修正推回後通過 / 四個有自動修正的 CI
// TestBackendCIAutofixRunsOnlyForSameRepositoryPullRequests 確認 lint-autofix 的 if 限定 pull_request 與「PR 來自本 repo」：
// 沒有 ||，狀態函式只有一段 !cancelled() (檢查 job 失敗後仍會執行，run 被取消時不執行)，所以 push 到 main 與手動執行時不會推送修正 commit；
// fork 的 PR 拿不到 App 的私鑰 (GitHub 不把 secret 交給 fork 的 PR)，修正推不回 fork，所以也不會嘗試推送，只由 lint job 回報失敗。
func TestBackendCIAutofixRunsOnlyForSameRepositoryPullRequests(t *testing.T) {
	workflow := loadWorkflowFile(t, backendCIFile)
	requireAutofixJobCondition(t, workflow, backendCILintAutofixJob)
}

// TestBackendCILintAutofixUsesAppToken 確認 lint-autofix 以 GitHub App 的安裝 token 推送：
// 有剛好一個以 commit SHA 固定的 actions/create-github-app-token 步驟 (client-id 取自 repo 變數 AUTOFIX_APP_CLIENT_ID、private-key 取自 secret AUTOFIX_APP_PRIVATE_KEY、
// 只要求 permission-contents: write、repositories 只涵蓋目前這個 repo、有 id、沒有 env 與 skip-token-revoke)；
// 而且 checkout 排在它之後、token 取自它的輸出 (steps.<id>.outputs.token)、沒有關掉 persist-credentials：
// 留在 .git/config 的憑證才是 App token，之後的 git push 推回的 commit 才會觸發 CI。
func TestBackendCILintAutofixUsesAppToken(t *testing.T) {
	workflow := loadWorkflowFile(t, backendCIFile)
	requireAppTokenStep(t, workflow, backendCILintAutofixJob)
	requireCheckoutUsesAppToken(t, workflow, backendCILintAutofixJob)
}

// TestBackendCILintAutofixPreCheckoutWorkingDirectory 確認 lint-autofix 排在 checkout 之前的 run 步驟 (檢查 GitHub App 設定) 自己指定了工作目錄：
// 這個 job 的 defaults.run.working-directory 是 apps/backend，但 checkout 之前這個資料夾還不存在，
// run 步驟沒有自己指定工作目錄 (例如 working-directory: .) 的話，會因為找不到工作目錄而失敗；
// actionlint 不會抓這種錯，只有修正 job 真的被觸發時才會發現。
func TestBackendCILintAutofixPreCheckoutWorkingDirectory(t *testing.T) {
	workflow := loadWorkflowFile(t, backendCIFile)
	requirePreCheckoutWorkingDirectory(t, workflow, backendCILintAutofixJob)
}

// TestBackendCIConcurrency 確認 workflow 層級的 concurrency：pull_request 以 PR 編號共用 group 並取消還在執行的舊 run，
// push 與手動執行以 run_id 各自分組，不會被取消 (Backend CD 只接在成功的 Backend CI 之後，main 上的 run 被取消會讓那個 commit 不部署)。
func TestBackendCIConcurrency(t *testing.T) {
	workflow := loadWorkflowFile(t, backendCIFile)
	requirePullRequestConcurrency(t, workflow)
}

// TestBackendCIAutofixQueue 確認 lint-autofix 的 job 層級 concurrency：group 是 autofix-pr-${{ github.event.pull_request.number }}，
// 和 Backend Go CI、Web CI 的 format-autofix 完全相同 (不含 github.workflow)，cancel-in-progress 明確寫 false。
// 四個修正 job (Backend CI 的 lint-autofix、Backend Go CI、Web CI 與 Infra CI 的 format-autofix) 分屬四個 workflow、卻推到同一個 PR 分支，用同一個 group 排隊：
// 後執行的等前一個結束才 checkout，已包含前一個的修正，推送才不會被拒絕；
// 排隊時不取消執行中的修正 job，避免不同 workflow 的修正 job 互相取消，導致其中一邊的修正沒有推回 (git push 在遠端是原子更新，被取消也不會停在一半)。
// GitHub 同一個 group 預設只保留一個等待中的 job，第三個、第四個排進來時，前一個等待中的會被取消；
// 被取消的那個能不能補上，要看執行中的那個修正 job 有沒有把 commit 推回：推回的 commit 會觸發新的 run，由新的 run 重新判斷還有沒有東西要修，這時才補得上；
// 執行中的那個若沒有推回 (例如推回前確認失敗而修不掉、設定檢查失敗或產生 App token 失敗)，就不會有新的 run，被取消的那個沒有人補，
// 它所屬 workflow 的檢查 job 仍是失敗，並留下一個顯示為已取消的修正 job，要等下一次推送或手動重新執行那個 run 才會處理 (這部分是 GitHub 的行為，測試只確認 group 與 cancel-in-progress)。
func TestBackendCIAutofixQueue(t *testing.T) {
	workflow := loadWorkflowFile(t, backendCIFile)
	requireAutofixQueue(t, workflow, backendCILintAutofixJob)
}

// spectra-scenario: delivery-pipelines / 本 repo 的 PR 格式不符時檢查失敗，修正推回後通過
// spectra-scenario: delivery-pipelines / 本 repo 的 PR 格式不符時檢查失敗，修正推回後通過 / 四個有自動修正的 CI
// TestBackendCILintChecksPullRequestHead 確認 lint job 檢查的是自動修正會修改的版本，而且有問題時一律失敗：
// checkout 取 PR 分支最新的 commit (push 與手動執行時是觸發的 commit)、不設 repository (fork 的 commit 由本 repo 的 refs/pull/<編號>/head 取得)；
// 最後一個步驟在 Ruff 檢查有問題時以 exit 1 讓 job 失敗，不分觸發方式：修正沒有推回時，PR 上仍看得到問題。
func TestBackendCILintChecksPullRequestHead(t *testing.T) {
	workflow := loadWorkflowFile(t, backendCIFile)
	requireCheckoutsPullRequestHead(t, workflow, backendCILintJob)
	requireAutofixFallback(t, workflow, backendCILintJob, backendCILintFailureClause)
}

// TestBackendCILintJob 確認 lint job 的輸出與步驟，以及 lint-autofix 的 if 接得上它的輸出：
// outputs.issues_found 是 ${{ steps.lint_check.outcome == 'failure' || steps.format_check.outcome == 'failure' }}；
// lint_check 與 format_check 兩個步驟都存在、都設 continue-on-error: true (兩項檢查都執行完，才由最後一步讓 job 失敗)，
// 分別執行只檢查的 ruff check 與 ruff format --check；
// lint-autofix 依賴 lint，而且它的 if 有剛好一段 needs.lint.outputs.issues_found == 'true'：
// 輸出若改名而 if 沒跟著改，needs.lint.outputs.<不存在的名稱> 會是空字串，lint-autofix 永遠被略過，其他測試卻都通過。
func TestBackendCILintJob(t *testing.T) {
	workflow := loadWorkflowFile(t, backendCIFile)
	job := mustJob(t, workflow, backendCILintJob)

	outputs, _ := textAt(job, "outputs", backendCILintOutputName)
	if normalized := strings.Join(strings.Fields(outputs), " "); normalized != backendCILintOutputExpression {
		t.Errorf("job %s 的 outputs.%s 必須是 %s，實際是 %q", backendCILintJob, backendCILintOutputName, backendCILintOutputExpression, redactDigits(normalized))
	}

	steps := jobSteps(t, job, backendCILintJob)
	// requireCheckStep 確認 id 是 id 的步驟存在、設 continue-on-error: true，而且執行 matches 認得的檢查指令 (description 說明是哪一種檢查，只用在失敗訊息)
	requireCheckStep := func(id string, matches func(command []string) bool, description string) {
		t.Helper()
		check, ok := findStep(steps, func(step stepView) bool { return step.ID == id })
		switch {
		case !ok:
			t.Errorf("job %s 必須有 id 是 %s 的步驟，outputs.%s 與最後的失敗步驟都靠它的結果判斷", backendCILintJob, id, backendCILintOutputName)
			return
		case check.ContinueOnError != "true":
			t.Errorf("job %s 的 %s 步驟必須設 continue-on-error: true (兩項檢查都執行完，才由最後一步讓 job 失敗)，實際是 %q", backendCILintJob, id, redactDigits(check.ContinueOnError))
		}
		for _, problem := range skippableCheckProblems(check) {
			t.Errorf("job %s 的 %s", backendCILintJob, problem)
		}
		if !slices.ContainsFunc(shellCommands(check.Run), matches) {
			t.Errorf("job %s 的 %s 步驟必須執行 %s，實際的 run 是 %q", backendCILintJob, id, description, redactDigits(check.Run))
		}
	}
	requireCheckStep(backendCILintCheckStepID, isRuffLintCheck, "ruff check (只檢查：不帶 --fix 與 --exit-zero)")
	requireCheckStep(backendCIFormatCheckStepID, isRuffFormatCheck, "ruff format --check")

	requireNeedsOutputCondition(t, workflow, backendCILintAutofixJob, backendCILintJob, backendCILintOutputName)
}

// TestBackendCICheckoutsDropCredentials 確認 lint、test、image 三個 job 都至少有一個 checkout，而且每個 checkout 都設 persist-credentials: false；
// 這三個 job 會安裝並執行第三方工具 (Ruff、uv 與 Python 套件、docker build)，不能讓它們讀到 token。
// lint-autofix 要用 checkout 保留的 App token 把修正 commit 推回 PR 分支，所以不在這裡檢查 (它的 checkout 由 TestBackendCILintAutofixUsesAppToken 檢查)。
func TestBackendCICheckoutsDropCredentials(t *testing.T) {
	workflow := loadWorkflowFile(t, backendCIFile)
	for _, jobName := range []string{backendCILintJob, backendCITestJob, backendCIImageJob} {
		requireCheckoutsDropCredentials(t, workflow, jobName)
	}
}

// TestBackendCIUVSyncLocked 確認 lint 與 test 兩個 job 都以 --locked 執行 uv sync (uv.lock 過期時直接失敗，不會悄悄裝到別的版本)；
// 另外整份 workflow 出現的每一個 uv sync 都要帶 --locked，包含 lint-autofix。
func TestBackendCIUVSyncLocked(t *testing.T) {
	workflow := loadWorkflowFile(t, backendCIFile)
	for _, jobName := range []string{backendCILintJob, backendCITestJob} {
		requireUVSyncLocked(t, workflow, jobName)
	}
	requireEveryUVSyncLocked(t, workflow)
}

// TestBackendCIImageBuildOnly 確認 image job 只建置映像、不推送：
// permissions 剛好是 contents: read、沒有 environment、沒有 secret 與 variable、checkout 不保存憑證；
// 剛好一個 docker build，帶 --provenance=false、--sbom=false、--platform linux/amd64，以 apps/backend/Dockerfile 建置 apps/backend 目錄，
// 不帶 --push 與 --output；job 裡沒有 docker push、docker login 等其他 docker 指令。
func TestBackendCIImageBuildOnly(t *testing.T) {
	workflow := loadWorkflowFile(t, backendCIFile)
	requireImageBuildOnly(t, workflow, backendCIImageJob, backendCIDockerfile, backendCIBuildDirectory)
}

// TestBackendCILintAutofixPushesAfterVerification 確認 lint-autofix 先檢查、通過才推送：
// 含 git push 的步驟排在執行 ruff check 與 ruff format --check (ruffPushVerifications) 的步驟之後，這些檢查步驟沒有 continue-on-error 與 if，推送步驟沒有 if 與 continue-on-error。
// 先確認再推回，修不掉的問題才不會被推回 PR 分支 (推回的 commit 雖然會觸發 CI，但把沒修好的結果推回去，只會讓 PR 多一個必定失敗的 commit)；
// 檢查失敗時推送也不能執行 (檢查不能 continue-on-error，推送不能用 always() 或 failure() 之類的 if)；
// 推送本身也不能 continue-on-error，否則推送失敗會被當成成功，job 顯示通過，修正卻沒有推回 PR 分支；
// 另外確認步驟必須有 exit 加上固定的非 0 整數 (例如 exit 1)：Ruff 的結束碼被 || status=1 收下，只靠 exit 1 才會讓確認失敗的步驟失敗、擋下後面的推送。
func TestBackendCILintAutofixPushesAfterVerification(t *testing.T) {
	workflow := loadWorkflowFile(t, backendCIFile)
	requirePushAfterVerification(t, workflow, backendCILintAutofixJob, append(slices.Clone(ruffPushVerifications), autofixScopeVerification))
}

// TestBackendCILintAutofixAddScope 確認 lint-autofix 只把 apps/backend 底下已在版控裡的 .py 檔加入修正 commit (repo 裡沒有 .pyi 與 .ipynb；樣式比對不到任何檔案時 git add 會失敗，所以不先列出)。
func TestBackendCILintAutofixAddScope(t *testing.T) {
	workflow := loadWorkflowFile(t, backendCIFile)
	requireAutofixAddScope(t, workflow, backendCILintAutofixJob, "apps/backend", "*.py")
}

// TestBackendCINoUnsafeFixes 確認整份 Backend CI 沒有任何步驟的指令帶 --unsafe-fixes (含 --unsafe-fixes=true 之類的寫法)，也沒有帶 --config (含 --config=...)：
// 不安全的修正可能改變程式的行為，而 lint-autofix 會把修正結果自動推回 PR 分支、沒有人審查；
// --config 能直接寫入 unsafe-fixes = true，或指向 apps/backend 以外的設定檔，繞過 pyproject.toml 與 test_build_config_ruff.py 的看守，
// Ruff 設定一律寫在 apps/backend/pyproject.toml，不從指令列另外傳入。
func TestBackendCINoUnsafeFixes(t *testing.T) {
	workflow := loadWorkflowFile(t, backendCIFile)
	requireNoUnsafeFixes(t, workflow)
}

// TestBackendCILintAutofixCacheDisabled 確認 lint-autofix 的 astral-sh/setup-uv 步驟明確寫 enable-cache: false：
// 快取的內容可能被別的 run 寫入，可寫入、會把修正推回 repo 的 job 不還原快取；沒寫就是用預設值，預設可能開啟快取，所以沒寫也算不符。
func TestBackendCILintAutofixCacheDisabled(t *testing.T) {
	workflow := loadWorkflowFile(t, backendCIFile)
	requireSetupCacheDisabled(t, workflow, backendCILintAutofixJob, backendCISetupUVActionPrefix, backendCISetupUVCacheKey)
}

// TestBackendCIWriteJobsPinThirdPartyActions 確認 Backend CI 每個可寫入的 job (目前只有 lint-autofix) 裡的第三方 action 都以 40 碼小寫十六進位的 commit SHA 固定：
// lint-autofix 的 permissions 只有 contents: read，但它讀得到 App 的私鑰、能產生寫入 token，所以也算可寫入；
// GitHub 官方的 actions/* (checkout、setup-go 等) 維持版本 tag，repo 內 ./ 開頭的本地 action 不需要版本
// (產生 App token 的 actions/create-github-app-token 雖然屬於官方前綴，這份 workflow 仍以 commit SHA 固定它，由 App token 步驟的規則檢查)。
// lint-autofix 的 checkout 刻意保留推送用的 App token (存在 .git/config)，之後才執行第三方 action (astral-sh/setup-uv)；
// 第三方 action 的 tag 可以被移動或覆寫，上游被入侵時，那個步驟就讀得到 token、能推送到本 repo 的任何分支，commit SHA 不會被移動。
func TestBackendCIWriteJobsPinThirdPartyActions(t *testing.T) {
	workflow := loadWorkflowFile(t, backendCIFile)
	requireWriteJobsPinThirdPartyActions(t, workflow)
}

// TestBackendCISetupUVSameRef 確認 Backend CI 各 job (lint、lint-autofix、test) 引用的 astral-sh/setup-uv 完全相同 (含固定的 commit SHA)：
// 升級時必須一起改，只升級其中一處會讓同一份 workflow 同時存在不同版本的 setup-uv。
func TestBackendCISetupUVSameRef(t *testing.T) {
	workflow := loadWorkflowFile(t, backendCIFile)
	requireSameActionRef(t, workflow, backendCISetupUVActionPrefix)
}
