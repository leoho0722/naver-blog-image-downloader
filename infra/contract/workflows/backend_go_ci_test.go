package workflows

import (
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

const (
	// backendGoCIFile 是 Backend Go CI workflow 的檔名。
	backendGoCIFile = "backend-go-ci.yml"
	// backendGoCIBranch 是 push 與 pull_request 觸發的分支，只有 main。
	backendGoCIBranch = "main"
	// backendGoCIContractDirectory 是 Go 模組所在的資料夾，AI 解析器的 go test 要在這裡執行。
	backendGoCIContractDirectory = "infra/contract"
	// backendGoCIContractGoMod 是 infra/contract 的 go.mod，setup-go 的 Go 版本以它為準。
	backendGoCIContractGoMod = "infra/contract/go.mod"
	// backendGoCIModuleDirectory 是 Go 後端程式的模組所在的資料夾，test job 的 go test 要在這裡執行 (寫在 job 層級的 defaults.run.working-directory)。
	backendGoCIModuleDirectory = "apps/backend-go"
	// backendGoCIFormatJob 是 Backend Go CI 以 gofmt 檢查格式的 job 名稱，唯讀、不寫入；格式不符時由 format-autofix 修正。
	backendGoCIFormatJob = "format"
	// backendGoCIFormatFailureClause 是 format job 最後那個讓 job 失敗的步驟，if 必須剛好是的「gofmt 檢查有問題」條件：
	// gofmt 檢查的步驟 (id 是 gofmt_check，設了 continue-on-error) 失敗時只留下 outcome。
	backendGoCIFormatFailureClause = "steps.gofmt_check.outcome == 'failure'"
	// backendGoCIFormatOutputName 是 format job 宣告、交給 format-autofix 判斷要不要自動修正的輸出名稱：gofmt 檢查有沒有失敗。
	// format-autofix 的 if 以 needs.format.outputs.format_failed 讀它；輸出若改名而 if 沒跟著改，format-autofix 會永遠被略過。
	backendGoCIFormatOutputName = "format_failed"
	// backendGoCITestJob 是 Backend Go CI 只執行 go vet 與測試的 job 名稱，不再檢查 gofmt (改由 format job 檢查)，不寫入。
	backendGoCITestJob = "test"
	// backendGoCIFormatAutofixJob 是 Backend Go CI 在 PR 上以 gofmt -w 自動修正並推回 PR 分支的 job 名稱，也是整份 workflow 唯一產生 GitHub App token、唯一引用 App 私鑰的 job (GITHUB_TOKEN 在整份 workflow 都只能讀取)。
	backendGoCIFormatAutofixJob = "format-autofix"
	// backendGoCISetupGoActionPrefix 是安裝 Go 的 action (actions/setup-go) 在步驟 uses 的開頭，含 @ 才不會誤認名稱只是前綴相同的其他 action。
	backendGoCISetupGoActionPrefix = "actions/setup-go@"
	// backendGoCISetupGoCacheKey 是 setup-go 控制快取的 with 輸入名稱；format-autofix 必須明確把它設成 false。
	backendGoCISetupGoCacheKey = "cache"
	// backendGoCIAIParserContractJob 是 Backend Go CI 執行 AI 解析器模板一致性測試的 job 名稱。
	backendGoCIAIParserContractJob = "aiparser-contract"
	// backendGoCIImageJob 是 Backend Go CI 只建置 Go 映像、不推送的 job 名稱。
	backendGoCIImageJob = "image"
)

// backendGoCIContractPackages 是 aiparser-contract job 在 infra/contract 執行的 go test 必須依序列出的套件，不多也不少：
// 根套件 (.)、AI 解析器模板的一致性檢查 (aiparser 子套件) 與平台的一致性檢查 (platform 子套件)；其他子套件由 Infra CI 或 Backend CI 負責
// (Infra CI 以 ./... 執行整個模組，所以 ./aiparser 在 infra/** 變更時也會由它重跑)。
// 根套件放著公開入口偵測、刪除政策分類表等共用函式與它們的自測；Backend Go CD 只等 Backend Go CI，
// 這些自測若只剩 Infra CI 會執行，偵測器退化時部署關卡就擋不住，所以 Backend Go CI 也要執行根套件 (觸發路徑本來就含根套件的檔案)。
// platform 子套件是跨發版線的檢查：它比對 AI 解析器與 photo-resources、photo-storage 的 export 名稱，也讀 apps/backend-go/http.go 的 agentPhotoPath 與 API Gateway 的 AI 路由比對，
// 只改 ai-parser 的 export，或只改 Go 的 agentPhotoPath 時，Backend Go CD 部署前就會被擋下；Platform CI 與 Backend CI 也各自執行同一個套件。
var backendGoCIContractPackages = []string{".", "./aiparser", "./platform"}

// backendGoCIModulePackages 是 test job 在 apps/backend-go 執行的 go test 必須列出的套件：只有一個 "./..."，涵蓋 Go 後端整個模組，
// 之後新增套件也會自動被執行；其中的 infra_contract_test.go 會讀模組以外的 infra/platform/api-gateway.yaml 與 infra/photo-resources.yaml，
// 所以也要帶 -count=1，不然 Go 可能沿用上次的測試結果，模板改了也沒有重新檢查。
var backendGoCIModulePackages = []string{"./..."}

// backendGoCIExpectedPaths 是 Backend Go CI 的 push 與 pull_request 觸發路徑，必須恰好等於這份清單 (不含 infra/**)：
// Go 程式 (含版號檔 apps/backend-go/VERSION)、Python 與 Go 共用的任務案例 (contracts/job/)、AI 解析器的模板與兩個環境的參數檔 (測試與正式)、
// Go 一致性測試會讀取的兩份共用模板，以及 infra/contract 與 workflow 本身。
// 正式參數檔 infra/params/prod-ai-parser.json 也要觸發：Backend Go CD 接在這個 workflow 之後，它的變更要先經過 Go 的一致性檢查，
// 也要讓 Backend Go CD 跑起來，才能在版號沒有 bump 時輸出「Go 程式、模板或正式參數檔有變更」的略過說明。
// 兩份共用模板被納入的原因：photo-resources.yaml 含圖片主機清單，infra/platform/api-gateway.yaml 含 AI 路由 (POST /api/photos/agent) 與
// 呼叫 Go 函式的權限路徑，apps/backend-go/infra_contract_test.go 會逐字比對它們與 Go 常數，模板變動時要重跑，避免兩邊悄悄對不上。
var backendGoCIExpectedPaths = []string{
	"apps/backend-go/**",
	"contracts/job/**",
	"infra/ai-parser.yaml",
	"infra/platform/api-gateway.yaml",
	"infra/photo-resources.yaml",
	"infra/params/test-ai-parser.json",
	"infra/params/prod-ai-parser.json",
	"infra/contract/**",
	".github/workflows/backend-go-ci.yml",
}

// backendGoCITriggerSamples 是實際的檔案路徑，變更時 Backend Go CI 必須執行：Python 與 Go 共用的任務案例 (contracts/job/cases.json)，Go 的測試會讀取它。
var backendGoCITriggerSamples = []string{"contracts/job/cases.json"}

// backendGoCIExcludedSamples 是實際的檔案路徑，變更時不能觸發 Backend Go CI：Python 後端，以及其他 infra/ 的模板與參數檔。
// 包括 photo-storage 的模板與正式參數檔（bucket 搬移後 Go 的介面檢查放在 aiparser 測試，Backend Go CI 不監聽 photo-storage）。
var backendGoCIExcludedSamples = []string{
	"apps/backend/src/app.py",
	"infra/account-bootstrap.yaml",
	"infra/params/test-photo-resources.json",
	"infra/params/prod-api-gateway.json",
	"infra/platform/photo-storage.yaml",
	"infra/params/prod-photo-storage.json",
}

// backendGoCIReadOnly 是只有讀取權限的設定，workflow 層級與 aiparser job 的 permissions 都只能是這一組。
var backendGoCIReadOnly = map[string]string{"contents": "read"}

// backendGoCIEventList 回傳 on.<event>.<key> 底下的文字清單，例如 on.push.paths；找不到時讓測試立刻失敗。
func backendGoCIEventList(t *testing.T, workflow *contract.Workflow, event, key string) []string {
	t.Helper()
	triggers, ok := workflow.Triggers()
	if !ok {
		t.Fatalf("%s 沒有 on 觸發設定", workflow.Path)
	}
	node, ok := contract.Lookup(triggers, event, key)
	if !ok {
		t.Fatalf("%s 的 %s 觸發沒有設定 %s", workflow.Path, event, key)
	}
	return stringList(t, node, "on."+event+"."+key)
}

// backendGoCIJobSteps 回傳 workflow 每個 job 的名稱 (依檔案順序) 與解析後的步驟，步驟以 job 名稱為鍵。
func backendGoCIJobSteps(t *testing.T, workflow *contract.Workflow) ([]string, map[string][]stepView) {
	t.Helper()
	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("%s 取得 job 清單失敗：%v", workflow.Path, err)
	}
	steps := make(map[string][]stepView, len(names))
	for _, name := range names {
		steps[name] = jobSteps(t, mustJob(t, workflow, name), name)
	}
	return names, steps
}

// TestBackendGoCITriggerPaths 確認 Backend Go CI 的 push 與 pull_request 都只在 main 上觸發，
// 觸發路徑恰好是 backendGoCIExpectedPaths，不包含 infra/** 或 Python 後端，但必須涵蓋 backendGoCITriggerSamples (Python 與 Go 共用的任務案例)；路徑裡沒有萬用字元的檔案都真的存在。
func TestBackendGoCITriggerPaths(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	want := slices.Sorted(slices.Values(backendGoCIExpectedPaths))

	for _, event := range []string{"push", "pull_request"} {
		paths := backendGoCIEventList(t, workflow, event, "paths")
		if got := slices.Sorted(slices.Values(paths)); !slices.Equal(got, want) {
			t.Errorf("%s 的觸發路徑必須恰好是 %q，實際是 %q (不能含 infra/**，其他 infra 模板的變更由 Infra CI 負責)", event, want, got)
		}
		branches := backendGoCIEventList(t, workflow, event, "branches")
		if !slices.Equal(branches, []string{backendGoCIBranch}) {
			t.Errorf("%s 觸發的分支必須只有 %s，實際是 %q", event, backendGoCIBranch, branches)
		}
		for _, sample := range backendGoCIExcludedSamples {
			if anyGlobMatches(paths, sample) {
				t.Errorf("%s 的觸發路徑不能涵蓋 %s：這個檔案的變更不需要執行 Go 檢查", event, sample)
			}
		}
		for _, sample := range backendGoCITriggerSamples {
			if !anyGlobMatches(paths, sample) {
				t.Errorf("%s 的觸發路徑沒有涵蓋 %s：這個檔案變更時 Backend Go CI 必須執行，實際的路徑是 %q", event, sample, paths)
			}
		}
	}

	// 觸發路徑裡沒有萬用字元的檔案都要真的存在，避免檔名打錯時觸發條件悄悄失效
	for _, path := range backendGoCIEventList(t, workflow, "push", "paths") {
		if strings.ContainsAny(path, "*?[") {
			continue
		}
		fullPath, err := contract.RepoPath(path)
		if err != nil {
			t.Fatalf("找不到 repo 根目錄：%v", err)
		}
		if _, err := os.Stat(fullPath); err != nil {
			t.Errorf("觸發路徑 %s 指向的檔案不存在：%v", path, err)
		}
	}
}

// TestBackendGoCIWorkflowPermissions 確認 Backend Go CI 的 workflow 層級權限只有 contents: read。
func TestBackendGoCIWorkflowPermissions(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	grants, present := permissionsOf(t, workflow.Document, "Backend Go CI 的 workflow 層級")
	if !present || !maps.Equal(grants, backendGoCIReadOnly) {
		t.Errorf("Backend Go CI 的 workflow 層級 permissions 必須只有 contents: read，實際是 %v (有宣告：%v)", grants, present)
	}
}

// TestBackendGoCIGoTestJobs 確認 Backend Go CI 剛好有兩個 job 執行 go test：test (在 apps/backend-go 測 Go 後端) 與 aiparser-contract (在 infra/contract 測 AI 解析器模板)；
// 其他 job (例如 format、image) 不能另外執行 go test，不然多出來的指令沒有任何檢查看守。
// 兩個 job 各自的 go test 指令由 TestBackendGoCITestJob 與 TestBackendGoCIAIParserContractJob 逐字檢查。
func TestBackendGoCIGoTestJobs(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	names, steps := backendGoCIJobSteps(t, workflow)

	var testJobs []string
	for _, name := range names {
		_, found := findStep(steps[name], func(step stepView) bool {
			return len(findCommands(step.Run, "go", "test")) > 0
		})
		if found {
			testJobs = append(testJobs, name)
		}
	}
	want := []string{backendGoCIAIParserContractJob, backendGoCITestJob}
	if !slices.Equal(slices.Sorted(slices.Values(testJobs)), want) {
		t.Errorf("Backend Go CI 必須剛好有 %q 這兩個 job 執行 go test，實際執行的 job 是 %q", want, testJobs)
	}
}

// spectra-scenario: delivery-pipelines / Run the cross-line checks in each CI
// spectra-scenario: delivery-pipelines / Run the cross-line checks in each CI / cross-line checks by CI
//
// TestBackendGoCIAIParserContractJob 確認 aiparser-contract 這個 job 在 infra/contract 執行 go test，只測根套件 (.)、./aiparser 與 ./platform：
// 這個 job 的權限只有 contents: read、checkout 不保存憑證、Go 版本取自 infra/contract/go.mod，而且安裝 Go 在測試之前；
// 整個 job 所有步驟合起來只有一個 go test 指令 (不能在別的步驟另外加一個)，它所在步驟實際的工作目錄是 infra/contract
// (以實際生效的值判斷：步驟自己指定，沒指定時取自 job 層級、再取自 workflow 層級的 defaults.run.working-directory，見 workflowStepWorkingDirectory)，
// 而且指令與步驟的 run 都逐字等於 go test -race -count=1 . ./aiparser ./platform
// (不能少掉 -count=1，也不能多加 -run、-short 等選項，套件不能多列、少列或換順序；
// run 去掉前後空白、把反斜線續行接回一行之後也必須逐字等於這行，不能在前面加 exit 0 或 set +e、後面加 || true 或 ; true、多一行其他指令；共用的比對規則見 goTestStepProblems)；
// go test 所在的 workflow、job 與步驟三層的 env 都不能設 GOFLAGS，job 裡任何步驟的 run 也不能提到它 (見 goFlagsProblems)；
// checkout 只取觸發這次 CI 的 commit、不保存憑證，由 required_checks_rules_test.go 的單一清單套用。
func TestBackendGoCIAIParserContractJob(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	_, steps := backendGoCIJobSteps(t, workflow)

	jobName := backendGoCIAIParserContractJob
	job := mustJob(t, workflow, jobName)
	own := steps[jobName]

	grants, present := permissionsOf(t, job, "job "+jobName)
	if !present || !maps.Equal(grants, backendGoCIReadOnly) {
		t.Errorf("job %s 的 permissions 必須只有 contents: read，實際是 %v (有宣告：%v)", jobName, grants, present)
	}

	checkouts := 0
	for _, step := range own {
		if !strings.HasPrefix(step.Uses, "actions/checkout@") {
			continue
		}
		checkouts++
		if step.With["persist-credentials"] != "false" {
			t.Errorf("job %s 的 checkout 必須設 persist-credentials: false，實際是 %q", jobName, step.With["persist-credentials"])
		}
	}
	if checkouts == 0 {
		t.Errorf("job %s 沒有 checkout，就讀不到要測試的程式", jobName)
	}

	setupGo, ok := findStep(own, func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "actions/setup-go@")
	})
	if !ok {
		t.Fatalf("job %s 必須以 actions/setup-go 安裝 Go", jobName)
	}
	if setupGo.With["go-version-file"] != backendGoCIContractGoMod {
		t.Errorf("Go 版本必須取自 %s，實際是 %q", backendGoCIContractGoMod, setupGo.With["go-version-file"])
	}

	// 收集整個 job 所有步驟的 go test，必須剛好一個：不能只看第一個含 go test 的步驟，後面另外多加的 go test 也要被看到
	goTest := requireSingleGoTest(t, jobName, own)
	// 契約測試是 Backend Go CD 部署前的關卡：job 與執行 go test 的步驟都必須無條件執行，不能被 if 略過 (例如只在 pull_request 執行、main 的 push 略過)、被 continue-on-error 放行，job 也不能有 needs
	requireUnconditionalChecks(t, workflow, jobName, job, goTest.Step)
	if setupGo.Index >= goTest.Step.Index {
		t.Errorf("必須先安裝 Go (第 %d 個步驟) 再執行 go test (第 %d 個步驟)", setupGo.Index+1, goTest.Step.Index+1)
	}
	// 以實際生效的工作目錄判斷：步驟沒寫時會繼承 job 或 workflow 層級的預設，只看步驟自己的欄位會誤判
	requireStepWorkingDirectory(t, workflow, jobName, goTest.Step, "go test", backendGoCIContractDirectory)
	// 指令與步驟的 run 都必須逐字等於 go test -race -count=1 . ./aiparser ./platform：少掉 ./platform，只改 ai-parser 的 export 或只改 Go 的 agentPhotoPath 時，Backend Go CD 部署前就擋不住；少掉 -count=1，Go 可能沿用上次的測試結果，模板改了也沒有重新檢查；
	// 少列根套件 (.)，根套件的自測就沒有任何會擋住 Backend Go CD 的 CI 執行；
	// 多加 -run、-short 等選項，或多列、少列套件，都可能讓測試被篩掉、一個都不執行，CI 卻仍然顯示成功；
	// run 前面加 exit 0 或 set +e、後面加 || true 或 ; true、多一行其他指令，指令本身仍然是對的，但測試沒有真的執行或沒有決定步驟的結果，Backend Go CD 照樣部署
	requireExactGoTestStep(t, goTest, backendGoCIContractPackages...)
	// go test 所在的 workflow、job 與步驟三層的 env 都不能設 GOFLAGS，job 裡任何步驟的 run 也不能提到它 (寫進 $GITHUB_ENV 或 go env -w)：
	// Go 會把 GOFLAGS 當成額外的參數，設成 -run=^$ 就是指令與 run 一個字都沒變、卻一個測試都不執行，CI 照樣成功，Backend Go CD 照樣部署 (共用的規則見 goFlagsProblems)
	requireNoGoFlags(t, workflow, jobName, job, own)
}

// TestBackendGoCITestJob 確認 test job 在 apps/backend-go 測 Go 後端：安裝 Go 在測試之前；
// 整個 job 所有步驟合起來只有一個 go test 指令 (不能在別的步驟另外加一個)，它實際的工作目錄是 apps/backend-go
// (這個 job 把工作目錄寫在 job 層級的 defaults.run.working-directory，步驟自己沒寫時就用它；步驟若自己指定了別的資料夾，以步驟為準)，
// 而且指令與步驟的 run 都逐字等於 go test -race -count=1 ./...
// (不能少掉 -count=1：apps/backend-go 的 infra_contract_test.go 會讀模組以外的模板，少了它 Go 可能沿用上次的測試結果；
// 也不能多加 -run、-short 等選項，或改列別的套件；
// run 去掉前後空白、把反斜線續行接回一行之後也必須逐字等於這行，不能在前面加 exit 0 或 set +e、後面加 || true 或 ; true、多一行其他指令；共用的比對規則見 goTestStepProblems)；
// go test 所在的 workflow、job 與步驟三層的 env 都不能設 GOFLAGS，job 裡任何步驟的 run 也不能提到它 (見 goFlagsProblems)；
// checkout 只取觸發這次 CI 的 commit、不保存憑證，由 required_checks_rules_test.go 的單一清單套用。
func TestBackendGoCITestJob(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	_, steps := backendGoCIJobSteps(t, workflow)
	own := steps[backendGoCITestJob]

	setupGo, ok := findStep(own, func(step stepView) bool {
		return strings.HasPrefix(step.Uses, backendGoCISetupGoActionPrefix)
	})
	if !ok {
		t.Fatalf("job %s 必須以 actions/setup-go 安裝 Go", backendGoCITestJob)
	}

	// 收集整個 job 所有步驟的 go test，必須剛好一個
	goTest := requireSingleGoTest(t, backendGoCITestJob, own)
	// Go 後端測試是 Backend Go CD 部署前的關卡：job 與執行 go test 的步驟都必須無條件執行，不能被 if 略過 (例如只在 pull_request 執行、main 的 push 略過)、被 continue-on-error 放行，job 也不能有 needs
	requireUnconditionalChecks(t, workflow, backendGoCITestJob, mustJob(t, workflow, backendGoCITestJob), goTest.Step)
	if setupGo.Index >= goTest.Step.Index {
		t.Errorf("必須先安裝 Go (第 %d 個步驟) 再執行 go test (第 %d 個步驟)", setupGo.Index+1, goTest.Step.Index+1)
	}
	// 以實際生效的工作目錄判斷：步驟自己指定，沒指定時取自 job 層級、再取自 workflow 層級的 defaults.run.working-directory
	requireStepWorkingDirectory(t, workflow, backendGoCITestJob, goTest.Step, "go test", backendGoCIModuleDirectory)
	// 指令與步驟的 run 都必須逐字等於 go test -race -count=1 ./...：少掉 -count=1，Go 可能沿用上次的測試結果，api-gateway.yaml 改了也沒有重新檢查；
	// run 前面加 exit 0 或 set +e、後面加 || true 或 ; true、多一行其他指令，指令本身仍然是對的，但測試沒有真的執行或沒有決定步驟的結果，Backend Go CD 照樣部署
	requireExactGoTestStep(t, goTest, backendGoCIModulePackages...)
	// go test 所在的 workflow、job 與步驟三層的 env 都不能設 GOFLAGS，job 裡任何步驟的 run 也不能提到它 (寫進 $GITHUB_ENV 或 go env -w)：
	// Go 會把 GOFLAGS 當成額外的參數，設成 -run=^$ 就是指令與 run 一個字都沒變、卻一個測試都不執行，CI 照樣成功，Backend Go CD 照樣部署 (共用的規則見 goFlagsProblems)
	requireNoGoFlags(t, workflow, backendGoCITestJob, mustJob(t, workflow, backendGoCITestJob), own)
}

// TestBackendGoCINoTemplateLint 確認 Backend Go CI 沒有對全部模板執行 cfn-lint，全部模板的檢查已移到 Infra CI。
func TestBackendGoCINoTemplateLint(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	names, steps := backendGoCIJobSteps(t, workflow)
	for _, name := range names {
		for _, step := range steps[name] {
			if len(findCommands(step.Run, "cfn-lint")) > 0 {
				t.Errorf("job %s 的步驟 %q 執行了 cfn-lint，全部模板的檢查已移到 Infra CI", name, step.Name)
			}
		}
	}
}

// TestBackendGoCINoGitHubTokenWrite 確認整份 Backend Go CI 沒有任何 job (含 workflow 層級) 以 GITHUB_TOKEN 寫入：
// workflow 層級與每個 job 的 permissions 都沒有 write，每個 job 也都明確宣告 permissions (或由 workflow 層級宣告)，不套用 repo 設定的預設權限 (預設可能含寫入)；
// 寫入改由 format-autofix 產生的 GitHub App 安裝 token 負責，GITHUB_TOKEN 只能讀取。
func TestBackendGoCINoGitHubTokenWrite(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	requireNoGitHubTokenWrite(t, workflow)
}

// TestBackendGoCIPrivateKeyOnlyInAutofix 確認整份 Backend Go CI 只有 format-autofix 引用 GitHub App 的私鑰 secret (AUTOFIX_APP_PRIVATE_KEY)：
// workflow 層級與其他 job 都不能引用它，任何 job 也不能整包或動態取用 secrets、不能寫 secrets: inherit；
// 其他 job 若拿到私鑰，就能自己產生可以推送到本 repo 任何分支的 App token。
func TestBackendGoCIPrivateKeyOnlyInAutofix(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	requirePrivateKeyOnlyIn(t, workflow, backendGoCIFormatAutofixJob)
}

// spectra-scenario: delivery-pipelines / 本 repo 的 PR 格式不符時檢查失敗，修正推回後通過
// spectra-scenario: delivery-pipelines / 本 repo 的 PR 格式不符時檢查失敗，修正推回後通過 / 四個有自動修正的 CI
// TestBackendGoCIAutofixRunsOnlyForSameRepositoryPullRequests 確認 format-autofix 的 if 限定 pull_request 與「PR 來自本 repo」
// (沒有 ||，狀態函式只有一段 !cancelled() (檢查 job 失敗後仍會執行，run 被取消時不執行)，所以 push 到 main 與手動執行時不會推送修正 commit；
// fork 的 PR 拿不到 App 的私鑰，GitHub 不把 secret 交給 fork 的 PR，修正推不回 fork，所以也不會執行)。
func TestBackendGoCIAutofixRunsOnlyForSameRepositoryPullRequests(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	requireAutofixJobCondition(t, workflow, backendGoCIFormatAutofixJob)
}

// TestBackendGoCIFormatAutofixUsesAppToken 確認 format-autofix 以 GitHub App 的安裝 token 推送：
// 剛好一個以 commit SHA 固定的 actions/create-github-app-token 步驟 (client-id 取自變數 AUTOFIX_APP_CLIENT_ID、private-key 取自 secret AUTOFIX_APP_PRIVATE_KEY、
// 只要求 permission-contents: write、repositories 只涵蓋目前這個 repo、沒有 env、不設 skip-token-revoke)，
// 而且每個 checkout 都排在它之後、以它的輸出當 token 且不關掉 persist-credentials，留在 .git/config 的憑證才是 App token，
// 之後的 git push 才會以它推送，推回的 commit 才會像一般推送一樣觸發 CI。
func TestBackendGoCIFormatAutofixUsesAppToken(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	requireAppTokenStep(t, workflow, backendGoCIFormatAutofixJob)
	requireCheckoutUsesAppToken(t, workflow, backendGoCIFormatAutofixJob)
}

// TestBackendGoCIFormatAutofixPreCheckoutWorkingDirectory 確認 format-autofix 排在 checkout 之前的 run 步驟 (檢查 GitHub App 設定) 自己指定了工作目錄：
// 這個 job 的 defaults.run.working-directory 是 apps/backend-go，但 checkout 之前這個資料夾還不存在，
// run 步驟沒有自己指定工作目錄 (例如 working-directory: .) 的話，會因為找不到工作目錄而失敗；
// actionlint 不會抓這種錯，只有修正 job 真的被觸發時才會發現。
func TestBackendGoCIFormatAutofixPreCheckoutWorkingDirectory(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	requirePreCheckoutWorkingDirectory(t, workflow, backendGoCIFormatAutofixJob)
}

// TestBackendGoCIConcurrency 確認 workflow 層級的 concurrency：pull_request 以 PR 編號共用 group 並取消還在執行的舊 run，
// push 與手動執行以 run_id 各自分組，不會被取消 (Backend Go CD 只接在成功的 Backend Go CI 之後，main 上的 run 被取消會讓那個 commit 不部署)。
func TestBackendGoCIConcurrency(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	requirePullRequestConcurrency(t, workflow)
}

// TestBackendGoCIFormatAutofixAddScope 確認 format-autofix 只把 apps/backend-go 底下已在版控裡的 .go 檔加入修正 commit。
func TestBackendGoCIFormatAutofixAddScope(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	requireAutofixAddScope(t, workflow, backendGoCIFormatAutofixJob, "apps/backend-go", "*.go")
}

// TestBackendGoCIAutofixQueue 確認 format-autofix 的 job 層級 concurrency：group 是 autofix-pr-${{ github.event.pull_request.number }}，
// 和 Backend CI 的 lint-autofix、Web CI 的 format-autofix 完全相同 (不含 github.workflow)，cancel-in-progress 明確寫 false。
// 四個修正 job 分屬四個 workflow、卻推到同一個 PR 分支，用同一個 group 排隊：後執行的等前一個結束才 checkout，已包含前一個的修正，推送才不會被拒絕；
// 排隊時不取消執行中的修正 job，避免四個 workflow 的修正 job 互相取消，導致其中一邊的修正沒有推回 (git push 在遠端是原子更新，被取消也不會停在一半)。
func TestBackendGoCIAutofixQueue(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	requireAutofixQueue(t, workflow, backendGoCIFormatAutofixJob)
}

// spectra-scenario: delivery-pipelines / 本 repo 的 PR 格式不符時檢查失敗，修正推回後通過
// spectra-scenario: delivery-pipelines / 本 repo 的 PR 格式不符時檢查失敗，修正推回後通過 / 四個有自動修正的 CI
// TestBackendGoCIFormatJob 確認 format job 是唯讀的 gofmt 檢查：
// permissions 剛好是 contents: read、checkout 不保存憑證、取 PR 分支最新的 commit (不設 repository)；
// id 是 gofmt_check 的步驟執行 gofmt -l . 並設 continue-on-error: true (格式不符時先不讓 job 失敗)，
// job 的 outputs.format_failed 是這個步驟有沒有失敗，交給 format-autofix 決定要不要修正；
// 最後一個步驟在 gofmt 檢查失敗、而且不是 pull_request 觸發或 PR 來自 fork 時，以 exit 1 讓 job 失敗。
func TestBackendGoCIFormatJob(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	job := mustJob(t, workflow, backendGoCIFormatJob)

	grants, present := permissionsOf(t, job, "job "+backendGoCIFormatJob)
	if !present || !maps.Equal(grants, contentsReadOnly) {
		t.Errorf("job %s 的 permissions 必須剛好是 contents: read (只檢查格式，不寫入)，實際是 %v (有宣告：%v)", backendGoCIFormatJob, grants, present)
	}
	requireCheckoutsDropCredentials(t, workflow, backendGoCIFormatJob)
	requireCheckoutsPullRequestHead(t, workflow, backendGoCIFormatJob)

	steps := jobSteps(t, job, backendGoCIFormatJob)
	check, ok := findStep(steps, func(step stepView) bool { return step.ID == "gofmt_check" })
	switch {
	case !ok:
		t.Errorf("job %s 必須有 id 是 gofmt_check 的步驟，format-autofix 與最後的失敗步驟都靠它的結果判斷", backendGoCIFormatJob)
	case check.ContinueOnError != "true":
		t.Errorf("job %s 的 gofmt_check 步驟必須設 continue-on-error: true (格式不符時先不讓 job 失敗，是否失敗由 outputs 與最後一步決定)，實際是 %q", backendGoCIFormatJob, check.ContinueOnError)
	}
	for _, problem := range skippableCheckProblems(check) {
		t.Errorf("job %s 的 %s", backendGoCIFormatJob, problem)
	}
	// gofmt -l . 寫在引號內的 $(...) 裡，shellCommands 不處理，所以直接比對步驟的文字
	if ok && !strings.Contains(check.Run, "gofmt -l .") {
		t.Errorf("job %s 的 gofmt_check 步驟必須執行 gofmt -l . 列出格式不符的檔案，實際的 run 是 %q", backendGoCIFormatJob, check.Run)
	}

	outputs, _ := textAt(job, "outputs", "format_failed")
	if want := "${{ steps.gofmt_check.outcome == 'failure' }}"; strings.Join(strings.Fields(outputs), " ") != want {
		t.Errorf("job %s 的 outputs.format_failed 必須是 %s，實際是 %q", backendGoCIFormatJob, want, redactDigits(outputs))
	}

	requireAutofixFallback(t, workflow, backendGoCIFormatJob, backendGoCIFormatFailureClause)
}

// TestBackendGoCIFormatAutofixUsesFormatOutput 確認 format-autofix 的 if 接得上 format job 的輸出：
// if 以 && 切開後有剛好一段 needs.format.outputs.format_failed == 'true'，而且 format_failed 是 format job 的 outputs 實際宣告的名稱。
// 輸出若改名而 if 沒跟著改，needs.format.outputs.<不存在的名稱> 會是空字串，format-autofix 永遠被略過，其他測試卻都通過。
// format job 本身的輸出與步驟由 TestBackendGoCIFormatJob 檢查，這裡不重複。
func TestBackendGoCIFormatAutofixUsesFormatOutput(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	requireNeedsOutputCondition(t, workflow, backendGoCIFormatAutofixJob, backendGoCIFormatJob, backendGoCIFormatOutputName)
}

// TestBackendGoCIFormatAutofixNeedsFormat 確認 format-autofix 剛好只依賴 format：
// 不依賴 test，所以 go vet 或測試失敗時，gofmt 的問題仍會被自動修正，不必等到測試修好才處理格式。
func TestBackendGoCIFormatAutofixNeedsFormat(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	job := mustJob(t, workflow, backendGoCIFormatAutofixJob)
	if needs := jobNeeds(t, job, backendGoCIFormatAutofixJob); !slices.Equal(needs, []string{backendGoCIFormatJob}) {
		t.Errorf("job %s 的 needs 必須剛好是 [%s] (不依賴 test，測試失敗時仍要修正格式)，實際是 %q", backendGoCIFormatAutofixJob, backendGoCIFormatJob, needs)
	}
}

// TestBackendGoCIFormatAutofixPushesAfterVerification 確認 format-autofix 先確認、通過才推送：
// 含 git push 的步驟排在執行 gofmt -l (只列出格式不符的檔案，不帶 -w，見 gofmtPushVerifications) 的步驟之後，
// 這個確認步驟沒有 continue-on-error 與 if，推送步驟沒有 if 與 continue-on-error。
// 先確認再推回，沒修好的結果就不會被推回 PR 分支，PR 上不會多出一個仍有格式問題的修正 commit；
// 確認失敗時推送也不能執行 (確認不能 continue-on-error，推送不能用 always() 或 failure() 之類的 if)；
// 推送本身也不能 continue-on-error，否則推送失敗會被當成成功，job 顯示通過，修正卻沒有推回 PR 分支；
// 另外確認步驟必須有 exit 加上固定的非 0 整數 (例如 exit 1)：gofmt -l 列出不符的檔案時結束碼也是 0，只靠 exit 1 才會讓確認失敗的步驟失敗、擋下後面的推送。
func TestBackendGoCIFormatAutofixPushesAfterVerification(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	requirePushAfterVerification(t, workflow, backendGoCIFormatAutofixJob, append(slices.Clone(gofmtPushVerifications), autofixScopeVerification))
}

// TestBackendGoCIFormatAutofixWritesOnce 確認 format-autofix 整個 job 剛好以一個 gofmt -w . 修正格式，而且在 apps/backend-go 執行：
// 帶 -s、-r 或在別的步驟再寫一次，都可能改到程式內容，而修正 commit 推回之前沒有人審查。
func TestBackendGoCIFormatAutofixWritesOnce(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	requireSingleGofmtWrite(t, workflow, backendGoCIFormatAutofixJob)
	fix, ok := findStep(jobSteps(t, mustJob(t, workflow, backendGoCIFormatAutofixJob), backendGoCIFormatAutofixJob), func(step stepView) bool {
		return len(findCommands(step.Run, "gofmt", "-w")) > 0
	})
	if ok {
		requireStepWorkingDirectory(t, workflow, backendGoCIFormatAutofixJob, fix, "gofmt -w", backendGoCIModuleDirectory)
	}
}

// TestBackendGoCITestJobSkipsGofmt 確認 test job 只執行 go vet 與測試，不再檢查 gofmt (改由 format job 檢查)：
// 沒有任何步驟的 run 提到 gofmt，也沒有 outputs (outputs 是為了把 gofmt 的結果交給 format-autofix，現在在 format job)。
func TestBackendGoCITestJobSkipsGofmt(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	job := mustJob(t, workflow, backendGoCITestJob)
	for _, step := range jobSteps(t, job, backendGoCITestJob) {
		// 直接找文字，不用 findCommands：gofmt 常寫在引號內的 $(...) 裡，findCommands 看不到
		if strings.Contains(step.Run, "gofmt") {
			t.Errorf("job %s 的步驟 %q 執行了 gofmt：test job 只執行 go vet 與測試，格式檢查由 %s job 負責", backendGoCITestJob, step.Name, backendGoCIFormatJob)
		}
	}
	if _, has := contract.Lookup(job, "outputs"); has {
		t.Errorf("job %s 不能有 outputs：gofmt 的結果由 %s job 的 outputs 交給 %s", backendGoCITestJob, backendGoCIFormatJob, backendGoCIFormatAutofixJob)
	}
}

// TestBackendGoCICheckoutsDropCredentials 確認 format、test、aiparser-contract、image 四個 job 都至少有一個 checkout，而且每個 checkout 都設 persist-credentials: false；
// 這四個 job 會安裝 Go、下載 Go 模組、執行 gofmt、測試或 docker build，不能讓它們讀到 token。
// format-autofix 要用保留在 .git/config 的 App token 把修正 commit 推回 PR 分支，所以不在這裡檢查 (它的 checkout 由 TestBackendGoCIFormatAutofixUsesAppToken 檢查，必須使用 App token)。
func TestBackendGoCICheckoutsDropCredentials(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	for _, jobName := range []string{backendGoCIFormatJob, backendGoCITestJob, backendGoCIAIParserContractJob, backendGoCIImageJob} {
		requireCheckoutsDropCredentials(t, workflow, jobName)
	}
}

// TestBackendGoCIImageBuildOnly 確認 image job 只建置 Go 映像、不推送：
// permissions 剛好是 contents: read、沒有 environment、沒有 secret 與 variable、checkout 不保存憑證；
// 剛好一個 docker build，帶 --provenance=false、--sbom=false、--platform linux/amd64，以 apps/backend-go/Dockerfile 建置 apps/backend-go 目錄，
// 不帶 --push 與 --output；job 裡沒有 docker push、docker login 等其他 docker 指令。
func TestBackendGoCIImageBuildOnly(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	requireImageBuildOnly(t, workflow, backendGoCIImageJob, backendGoDockerfile, backendGoBuildContext)
}

// TestBackendGoCIFormatAutofixCacheDisabled 確認 format-autofix 的 actions/setup-go 步驟明確寫 cache: false：
// 快取的內容可能被別的 run 寫入，讀得到 App 私鑰、會把修正推回 repo 的 job 不還原快取；沒寫就是用預設值，預設可能開啟快取，所以沒寫也算不符。
func TestBackendGoCIFormatAutofixCacheDisabled(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	requireSetupCacheDisabled(t, workflow, backendGoCIFormatAutofixJob, backendGoCISetupGoActionPrefix, backendGoCISetupGoCacheKey)
}

// TestBackendGoCIWriteJobsPinThirdPartyActions 確認 Backend Go CI 每個可寫入的 job (permissions 有 write，或讀得到 App 私鑰；目前只有 format-autofix) 裡的第三方 action 都以 40 碼小寫十六進位的 commit SHA 固定：
// GitHub 官方的 actions/* (checkout、setup-go) 維持版本 tag，repo 內 ./ 開頭的本地 action 不需要版本。
// format-autofix 的 checkout 刻意保留推送用的 App token，job 也讀得到 App 的私鑰，之後若加進第三方 action，tag 被移動或覆寫時，那個步驟就讀得到它們；commit SHA 不會被移動。
// 目前這個 job 只用 GitHub 官方的 action，所以必須通過；之後新增第三方 action 時，這個測試會要求改用 SHA。
// (actions/create-github-app-token 雖然屬於官方前綴，仍以 commit SHA 固定，由 TestBackendGoCIFormatAutofixUsesAppToken 檢查。)
func TestBackendGoCIWriteJobsPinThirdPartyActions(t *testing.T) {
	workflow := loadWorkflowFile(t, backendGoCIFile)
	requireWriteJobsPinThirdPartyActions(t, workflow)
}
