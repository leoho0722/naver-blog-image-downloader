package workflows

import (
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
	"gopkg.in/yaml.v3"
)

// 這個檔案的測試檢查 .github/workflows/release-component.yml，也就是共用的發版流程 (release job)，
// 以及 deploy-component.yml 的 release job 呼叫它的接線：
//   - release-component.yml 只能被別的 workflow 以 workflow_call 呼叫，只有一個 release job，輸入、secret 與權限都照 design 的「release-component.yml 的介面」；
//   - job 的 if 是四個來源條件 (和 build、deploy 的逐字相同)，runs-on 是 xcode-27；
//   - 步驟依序是 Validate release inputs、Checkout code、Verify commit is on main、Get commits since last release tag、Generate release notes、
//     Verify deployed content still matches main before release、Create release；
//   - Validate release inputs 是新步驟：放在 checkout 之前，只用 bash 3.2 也有的語法，不合格式的輸入讓它失敗，錯誤訊息只列輸入名稱、不含原始值
//     (除了讀腳本的文字，也會真的執行它，確認每一種不合格的輸入都失敗、合格的輸入都通過)；
//   - 其餘六個步驟是從 deploy-component.yml 原樣搬過來的，只有 env 與 with 的來源從 needs.deploy.outputs.* 改成輸入 (inputs.*)；
//     run 腳本是否逐字沒變，由任務 1.3 以 git diff 確認，這裡檢查步驟的位置、env 與 with，腳本的行為由 content_check_behavior_test.go 執行檢查；
//   - deploy-component.yml 的 release job 只剩呼叫：needs: deploy、uses: ./.github/workflows/release-component.yml、
//     if 保留四個來源條件 (和 build 的逐字相同)、with 逐一對應 deploy job 的輸出與 deploy-component.yml 的輸入、
//     四個 LKAI_* secret 以指名方式傳入、permissions 只有 contents: write。
//
// 原本在 deploy_component_test.go 的五個讀 release job 的測試 (名稱不變) 也搬到這裡，改讀 release-component.yml：
// TestBackendCDReleasesOnlyAfterDeploy、TestBackendCDReleaseNotesCoverDeployedPaths、
// TestDeployComponentWorkflowReleaseContentCheckPlacement、...UsesBash32Syntax、...ReadsMainVersion。
// 比對腳本實際怎麼判斷，由 content_check_behavior_test.go 執行腳本檢查。

const (
	// releaseComponentFile 是共用的發版流程 workflow 的檔名，deploy-component.yml 的 release job 以 uses 呼叫它。
	releaseComponentFile = "release-component.yml"
	// releaseComponentJob 是這個檔案唯一的 job 名稱，也是 deploy-component.yml 裡呼叫它的 job 名稱。
	releaseComponentJob = "release"
	// releaseComponentJobName 是 release job 顯示的名稱，搬移前後不變。
	releaseComponentJobName = "Release Notes & GitHub Release"
	// releaseComponentRunner 是 release job 的執行環境：macOS 的 runner，系統內建的 bash 是 3.2 版。
	releaseComponentRunner = "xcode-27"
	// releaseComponentTimeout 是 release job 的逾時分鐘數，搬移前後不變。
	releaseComponentTimeout = "30"
	// releaseComponentValidateStepName 是 release-component.yml 新增的第一個步驟：檢查呼叫端傳入的輸入格式。
	releaseComponentValidateStepName = "Validate release inputs"
	// releaseComponentCheckoutStepName 是取出已部署 commit 的步驟名稱，緊接在 Validate release inputs 之後。
	releaseComponentCheckoutStepName = "Checkout code"
	// releaseComponentVerifyMainStepName 是確認 commit 位於 main 的步驟名稱，緊接在 checkout 之後。
	releaseComponentVerifyMainStepName = "Verify commit is on main"
	// releaseComponentCheckExistingTagStepName 是檢查遠端是否已有這次發版 tag 與 Release 的步驟名稱，緊接在 Verify commit is on main 之後。
	releaseComponentCheckExistingTagStepName = "Check existing release tag"
	// releaseComponentRefuseRerunStepName 是拒絕只重跑 release 的步驟名稱，排在 Check existing release tag 之後、Get commits since last release tag 之前。
	releaseComponentRefuseRerunStepName = "Refuse a re-run of only the release"
	// releaseComponentCommitsStepName 是整理自上一個 tag 以來的 commit 的步驟名稱。
	releaseComponentCommitsStepName = "Get commits since last release tag"
	// releaseComponentCreateExistingReleaseStepName 是 tag 已存在於這次部署 commit、只缺 Release 時補建 Release 的步驟名稱，緊接在 Generate release notes 之後。
	releaseComponentCreateExistingReleaseStepName = "Create release for existing tag"
	// releaseComponentExistingStepID 是 Check existing release tag 步驟的 id，後續步驟的 if 以 steps.existing.outputs.state 判斷路徑。
	releaseComponentExistingStepID = "existing"
	// releaseComponentNotDoneCondition 是 state 不是 done 時執行的條件 (Get commits since last release tag 與 Generate release notes)。
	releaseComponentNotDoneCondition = "steps.existing.outputs.state != 'done'"
	// releaseComponentBackfillCondition 是 state 為 backfill 時執行的條件 (Create release for existing tag)。
	releaseComponentBackfillCondition = "steps.existing.outputs.state == 'backfill'"
	// releaseComponentFullPathCondition 是走完整發版路徑的條件 (state 不是 backfill 也不是 done；空值或未知值一律走完整路徑)。
	releaseComponentFullPathCondition = "steps.existing.outputs.state != 'backfill' && steps.existing.outputs.state != 'done'"
	// releaseComponentGitHubTokenExpression 是步驟透過 GH_TOKEN 讀取預設權限 token 的運算式。
	releaseComponentGitHubTokenExpression = "${{ github.token }}"
	// releaseComponentNameExpression 是步驟取得元件名稱的運算式：取自輸入 component_name。
	releaseComponentNameExpression = "${{ inputs.component_name }}"
	// releaseComponentTagExpression 是 release-component.yml 的步驟取得 tag 的運算式：取自輸入 tag。
	releaseComponentTagExpression = "${{ inputs.tag }}"
	// releaseComponentVersionExpression 是 release-component.yml 的步驟取得版號的運算式：取自輸入 version。
	releaseComponentVersionExpression = "${{ inputs.version }}"
	// releaseComponentTagPrefixExpression 是步驟取得 tag 前綴的運算式：取自輸入 tag_prefix。deploy-component.yml 傳入輸入時也是同名的運算式。
	releaseComponentTagPrefixExpression = "${{ inputs.tag_prefix }}"
	// releaseComponentNotesPathsExpression 是步驟取得 Release Notes 路徑的運算式：取自輸入 release_notes_paths。deploy-component.yml 傳入輸入時也是同名的運算式。
	releaseComponentNotesPathsExpression = "${{ inputs.release_notes_paths }}"
	// releaseComponentContentPathsExpression 是 release-component.yml 的比對步驟取得部署內容的運算式：取自輸入 deploy_content_paths。
	releaseComponentContentPathsExpression = "${{ inputs.deploy_content_paths }}"
	// releaseComponentDeployRunAttemptExpression 是 release-component.yml 的比對步驟取得 deploy job 執行次數的運算式：取自輸入 deploy_run_attempt。
	releaseComponentDeployRunAttemptExpression = "${{ inputs.deploy_run_attempt }}"
	// releaseComponentTitleExpression 是 Create release 步驟的 Release 標題：元件名稱加上版號，兩者都取自輸入。
	releaseComponentTitleExpression = "${{ inputs.component_name }} v${{ inputs.version }}"
	// releaseComponentLeakMarker 是放進不合格輸入的標記字串：錯誤訊息出現它，就代表訊息印出了輸入的原始值。
	releaseComponentLeakMarker = "LEAKMARK7f3a"
)

// releaseComponentStepNames 是 release-component.yml 的 release job 依序擁有的步驟名稱，不多也不少。
var releaseComponentStepNames = []string{
	releaseComponentValidateStepName,
	releaseComponentCheckoutStepName,
	releaseComponentVerifyMainStepName,
	releaseComponentCheckExistingTagStepName,
	releaseComponentRefuseRerunStepName,
	releaseComponentCommitsStepName,
	backendGenerateNotesStepName,
	releaseComponentCreateExistingReleaseStepName,
	backendVerifyContentBeforeReleaseStepName,
	backendCreateReleaseStepName,
}

// releaseComponentStepConditions 是 release-component.yml 的 release job 每個步驟唯一允許的 if 條件 (空字串代表不能寫 if)。
var releaseComponentStepConditions = map[string]string{
	releaseComponentValidateStepName:              "",
	releaseComponentCheckoutStepName:              "",
	releaseComponentVerifyMainStepName:            "",
	releaseComponentCheckExistingTagStepName:      "",
	releaseComponentRefuseRerunStepName:           releaseComponentFullPathCondition,
	releaseComponentCommitsStepName:               releaseComponentNotDoneCondition,
	backendGenerateNotesStepName:                  releaseComponentNotDoneCondition,
	releaseComponentCreateExistingReleaseStepName: releaseComponentBackfillCondition,
	backendVerifyContentBeforeReleaseStepName:     releaseComponentFullPathCondition,
	backendCreateReleaseStepName:                  releaseComponentFullPathCondition,
}

// releaseComponentCallWith 是 deploy-component.yml 的 release job 以 with 傳給 release-component.yml 的九個輸入：鍵是輸入名稱，值是傳入的運算式。
// 前五個取自 deploy-component.yml 自己的輸入 (原本的 workflow 輸入)，後四個取自 deploy job 的輸出：
// tag、version、deploy_content_paths 原樣轉交 build job 的輸出，deploy_run_attempt 是 deploy job 部署時的執行次數 (輸出 run_attempt)。
// 它的鍵也就是 release-component.yml 必須宣告的輸入。
var releaseComponentCallWith = map[string]string{
	"component_name":       "${{ inputs.component_name }}",
	"tag_prefix":           releaseComponentTagPrefixExpression,
	"release_notes_paths":  releaseComponentNotesPathsExpression,
	"version_file":         backendVersionFileExpression,
	"version_format":       backendVersionFormatExpression,
	"tag":                  "${{ needs.deploy.outputs.tag }}",
	"version":              backendReleaseVersionExpression,
	"deploy_content_paths": backendReleaseContentPathsExpression,
	"deploy_run_attempt":   backendDeployRunAttemptExpression,
}

// releaseComponentValidatedInputs 是 Validate release inputs 步驟必須檢查的輸入 (步驟的 env 必須取自這七個輸入)：
// component_name 是英文字母開頭、只有英數字與空白，tag_prefix 是小寫英數字與連字號、以 -v 結尾 (兩者和 deploy-component.yml 的 build job 同一套規則，
// 它們會進到建立 tag 與 Release 的指令裡，而之後的 Web CD 不經過 build job)，version 是 X.Y.Z 三段數字，tag 等於 tag_prefix 加 version，
// version_format 是已知的讀取方式，deploy_content_paths 至少有一行非空白，deploy_run_attempt 是正整數。
var releaseComponentValidatedInputs = []string{
	"component_name",
	"tag",
	"tag_prefix",
	"version",
	"version_format",
	"deploy_content_paths",
	"deploy_run_attempt",
}

// releaseComponentValidInputs 是九個輸入的合法值 (Backend 的例子)，Validate release inputs 的行為測試以它為基底，每次只改掉要測試的輸入。
var releaseComponentValidInputs = map[string]string{
	"component_name":       "Backend",
	"tag_prefix":           "backend-v",
	"release_notes_paths":  "apps/backend\ninfra/photo-resources.yaml",
	"version_file":         "apps/backend/pyproject.toml",
	"version_format":       "pyproject",
	"tag":                  "backend-v1.7.0",
	"version":              "1.7.0",
	"deploy_content_paths": "infra/photo-resources.yaml\ninfra/params/prod-photo-resources.json",
	"deploy_run_attempt":   "1",
}

// releaseComponentInputPattern 比對「整段文字就是一個 ${{ inputs.<名稱> }}」，第一個括號是輸入名稱。
var releaseComponentInputPattern = regexp.MustCompile(`^\$\{\{ inputs\.([A-Za-z0-9_]+) \}\}$`)

// releaseComponentNeedsReference 比對運算式裡的 needs.<job>.：release-component.yml 只有一個 job，沒有 needs，不能引用別的 job 的輸出。
var releaseComponentNeedsReference = regexp.MustCompile(`\bneeds\.[A-Za-z0-9_-]+\.`)

// releaseComponentDeployOutputReference 比對運算式裡的 needs.deploy.outputs.<名稱>，第一個括號是 deploy job 的輸出名稱。
var releaseComponentDeployOutputReference = regexp.MustCompile(`\bneeds\.deploy\.outputs\.([A-Za-z0-9_]+)`)

// releaseComponentBash4Patterns 是 bash 4 以後才有的寫法 (macOS 內建的 bash 是 3.2 版)：
// 用正規表示式比對去掉註解行之後的腳本，補足 commandIndex 只看得到指令開頭的限制。
var releaseComponentBash4Patterns = []struct {
	// pattern 是要找的寫法。
	pattern *regexp.Regexp
	// shown 是顯示在失敗訊息的寫法。
	shown string
}{
	{regexp.MustCompile(`\$\{[A-Za-z_][A-Za-z0-9_]*[,^]`), "${變數,,} 與 ${變數^^} (轉換大小寫)"},
	{regexp.MustCompile(`\[\[\s+-v\s`), "[[ -v 變數 ]]"},
}

// releaseValidInputCase 是 Validate release inputs 的一組合法輸入。
type releaseValidInputCase struct {
	// name 是子測試名稱。
	name string
	// inputs 是這組案例改掉的輸入 (名稱 -> 值)；沒有列出的輸入用 releaseComponentValidInputs 的值，nil 代表全部用預設值。
	inputs map[string]string
}

// releaseComponentValidCases 是 Validate release inputs 必須放行的輸入：四條發版線的 tag 前綴與三種版號檔格式 (pyproject、plain-text、package-json)，部署內容含排除路徑與空白行。
var releaseComponentValidCases = []releaseValidInputCase{
	{"Backend 的預設值", nil},
	{"Backend Go 與純文字版號檔", releaseOverrides("component_name", "Backend Go", "tag_prefix", "backend-go-v", "tag", "backend-go-v10.20.30", "version", "10.20.30", "version_format", "plain-text", "deploy_run_attempt", "3")},
	{"Platform 的部署內容含排除路徑與空白行", releaseOverrides("component_name", "Platform", "tag_prefix", "platform-v", "tag", "platform-v2.0.0", "version", "2.0.0", "version_format", "plain-text", "deploy_content_paths", "infra/photo-storage.yaml\n\n:(exclude)infra/skip.yaml\ninfra/params/prod-photo-storage.json\n")},
	{"Web 的 package-json 版號檔", releaseOverrides("component_name", "Web", "tag_prefix", "web-v", "tag", "web-v1.8.2", "version", "1.8.2", "version_format", "package-json", "version_file", "apps/web/package.json", "release_notes_paths", "apps/web")},
}

// releaseInvalidInputCase 是 Validate release inputs 的一組不合格輸入：只有一個輸入不合格，其餘輸入都是合法值。
type releaseInvalidInputCase struct {
	// name 是子測試名稱，說明這組值哪裡不合格。
	name string
	// input 是被改成不合格值的輸入名稱。
	input string
	// value 是這個輸入不合格的值；值含有 releaseComponentLeakMarker 時，錯誤訊息不能出現這個標記 (代表印出了原始值)。
	value string
	// mention 是錯誤訊息必須提到的名稱 (小寫，不分大小寫比對)：訊息要說明是哪個輸入不合格。
	mention string
}

// releaseComponentInvalidCases 是 Validate release inputs 必須擋下的輸入，涵蓋 design 列出的五條規則，
// 每條規則都有「格式不對」「空白」與「第二行夾帶內容」(能繞過逐行比對的寫法) 這類案例。
var releaseComponentInvalidCases = []releaseInvalidInputCase{
	{"版號多了尾巴", "version", "1.7.0-" + releaseComponentLeakMarker, "version"},
	{"版號只有兩段", "version", "1.7", "version"},
	{"版號帶 v 前綴", "version", "v1.7.0", "version"},
	{"版號是空的", "version", "", "version"},
	{"版號的第二行夾帶內容", "version", "1.7.0\n" + releaseComponentLeakMarker, "version"},
	{"tag 的前綴不對", "tag", "other-v1.7.0-" + releaseComponentLeakMarker, "tag"},
	{"tag 的版號不對", "tag", "backend-v1.7.1", "tag"},
	{"tag 是空的", "tag", "", "tag"},
	{"tag_prefix 和 tag 對不上", "tag_prefix", "wrong-v-" + releaseComponentLeakMarker, "tag"},
	{"component_name 是空的", "component_name", "", "component_name"},
	{"component_name 含引號與命令替換", "component_name", "Backend\" $(echo " + releaseComponentLeakMarker + ")", "component_name"},
	{"component_name 以數字開頭", "component_name", "1Backend", "component_name"},
	{"component_name 的第二行夾帶內容", "component_name", "Backend\n" + releaseComponentLeakMarker, "component_name"},
	{"version_format 不是已知的讀取方式", "version_format", "yaml-" + releaseComponentLeakMarker, "version_format"},
	{"version_format 是空的", "version_format", "", "version_format"},
	{"deploy_content_paths 是空的", "deploy_content_paths", "", "deploy_content_paths"},
	{"deploy_content_paths 只有空白行", "deploy_content_paths", "  \n\t\n   ", "deploy_content_paths"},
	{"deploy_run_attempt 是 0", "deploy_run_attempt", "0", "deploy_run_attempt"},
	{"deploy_run_attempt 不是數字", "deploy_run_attempt", "abc-" + releaseComponentLeakMarker, "deploy_run_attempt"},
	{"deploy_run_attempt 是負數", "deploy_run_attempt", "-1", "deploy_run_attempt"},
	{"deploy_run_attempt 是小數", "deploy_run_attempt", "1.5", "deploy_run_attempt"},
	{"deploy_run_attempt 是空的", "deploy_run_attempt", "", "deploy_run_attempt"},
	{"deploy_run_attempt 的第二行夾帶內容", "deploy_run_attempt", "1\n" + releaseComponentLeakMarker, "deploy_run_attempt"},
}

// releaseOverrides 把成對的「輸入名稱、值」排成 map，給 releaseValidInputCase 的 inputs 用；參數的個數是奇數時，最後一個多出來的名稱會被忽略。
func releaseOverrides(namesAndValues ...string) map[string]string {
	overrides := map[string]string{}
	for index := 0; index+1 < len(namesAndValues); index += 2 {
		overrides[namesAndValues[index]] = namesAndValues[index+1]
	}
	return overrides
}

// releaseComponentInputOf 判斷一段文字是不是剛好一個 ${{ inputs.<名稱> }}，是的話回傳輸入名稱。
func releaseComponentInputOf(expression string) (string, bool) {
	match := releaseComponentInputPattern.FindStringSubmatch(expression)
	if match == nil {
		return "", false
	}
	return match[1], true
}

// loadReleaseComponent 載入共用的發版流程 release-component.yml，並解析 release job 的步驟。
// 檔案還不存在時讓測試立刻失敗，訊息說明缺的是這個 workflow (發版的步驟還沒有獨立出來)。
func loadReleaseComponent(t *testing.T) (*contract.Workflow, []stepView) {
	t.Helper()
	path, err := contract.RepoPath(WorkflowsDir, releaseComponentFile)
	if err != nil {
		t.Fatalf("找不到 %s 的位置：%v", releaseComponentFile, err)
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		t.Fatalf("找不到 %s/%s：發版的步驟必須獨立成這個只能被呼叫的 workflow，deploy-component.yml 的 release job 與之後的 Web CD 都以 uses 呼叫它", WorkflowsDir, releaseComponentFile)
	}
	workflow := loadWorkflowFile(t, releaseComponentFile)
	return workflow, jobSteps(t, mustJob(t, workflow, releaseComponentJob), releaseComponentJob)
}

// loadDeployComponentSteps 載入 deploy-component.yml，並解析 build 與 deploy 兩個 job 的步驟 (回傳的 map 以 job 名稱為鍵)。
// release job 在這個檔案裡只是呼叫 release-component.yml，沒有自己的步驟，所以不解析它。
func loadDeployComponentSteps(t *testing.T) (*contract.Workflow, map[string][]stepView) {
	t.Helper()
	workflow := loadWorkflowFile(t, backendDeployWorkflowFile)
	steps := map[string][]stepView{}
	for _, name := range []string{"build", "deploy"} {
		steps[name] = jobSteps(t, mustJob(t, workflow, name), name)
	}
	return workflow, steps
}

// loadReleaseValidateStep 取出 release-component.yml 的 Validate release inputs 步驟，確認它是 run 步驟 (有腳本可以檢查與執行)；找不到時讓測試立刻失敗。
func loadReleaseValidateStep(t *testing.T) stepView {
	t.Helper()
	_, steps := loadReleaseComponent(t)
	step := mustStepByName(t, steps, releaseComponentJob, releaseComponentValidateStepName)
	if step.Uses != "" || step.Run == "" {
		t.Fatalf("步驟 %q 必須是 run 步驟，不能呼叫 action (uses：%q)", step.Name, step.Uses)
	}
	return step
}

// releaseValidateEnv 組出執行 Validate release inputs 腳本用的環境變數：步驟的每個 env 都必須直接取自一個輸入 (${{ inputs.<名稱> }})，
// 值取自 overrides (沒有列出的輸入用 releaseComponentValidInputs)。env 不是直接取自輸入，或測試沒有那個輸入的值時，讓測試立刻失敗。
func releaseValidateEnv(t *testing.T, step stepView, overrides map[string]string) map[string]string {
	t.Helper()
	env := map[string]string{}
	for _, key := range slices.Sorted(maps.Keys(step.Env)) {
		input, ok := releaseComponentInputOf(step.Env[key])
		if !ok {
			t.Fatalf("步驟 %q 的 env %s 必須直接取自輸入 (寫成 ${{ inputs.<名稱> }})，實際是 %q", step.Name, key, step.Env[key])
		}
		value, known := releaseComponentValidInputs[input]
		if !known {
			t.Fatalf("步驟 %q 的 env %s 取自輸入 %s，但 release-component.yml 沒有這個輸入 (測試只認得 %q)", step.Name, key, input, slices.Sorted(maps.Keys(releaseComponentValidInputs)))
		}
		if override, has := overrides[input]; has {
			value = override
		}
		env[key] = value
	}
	return env
}

// releaseOutputText 把腳本的標準輸出與標準錯誤接成一段文字，檢查訊息裡有沒有某些內容時用。
func releaseOutputText(result scriptResult) string {
	return strings.Join(result.Stdout, "\n") + "\n" + result.Stderr
}

// releaseErrorLines 回傳腳本輸出 (標準輸出與標準錯誤) 裡的 ::error:: 行：GitHub 對兩邊的每一行都會解析 workflow 命令。
func releaseErrorLines(result scriptResult) []string {
	var lines []string
	for _, line := range slices.Concat(result.Stdout, splitLines(result.Stderr)) {
		if name, isCommand := workflowCommandName(line); isCommand && name == "error" {
			lines = append(lines, line)
		}
	}
	return lines
}

// releaseScriptWithoutComments 回傳腳本去掉整行註解 (去掉前後空白後以 # 開頭) 之後的文字，讓以正規表示式找寫法的檢查不被註解裡的說明誤判。
func releaseScriptWithoutComments(run string) string {
	var kept []string
	for _, line := range strings.Split(run, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

// TestReleaseComponentWorkflowIsOnlyCallable 確認共用的發版流程只能由 workflow_call 觸發 (任何事件都不會直接執行它)，
// workflow 層級不授予任何權限 (permissions: {})，沒有自己的 concurrency (序列化只由呼叫端 workflow 層級的 concurrency 負責，兩邊都設會互相卡死)，
// 而且只有 release 一個 job。
func TestReleaseComponentWorkflowIsOnlyCallable(t *testing.T) {
	workflow, _ := loadReleaseComponent(t)

	triggers, ok := workflow.Triggers()
	if !ok {
		t.Fatalf("%s 沒有 on 觸發設定", releaseComponentFile)
	}
	if keys := mappingKeys(triggers); !slices.Equal(keys, []string{"workflow_call"}) {
		t.Errorf("共用的發版流程只能由 workflow_call 觸發 (不會被其他事件觸發)，實際的觸發事件是 %q", keys)
	}

	grants, present := permissionsOf(t, workflow.Document, releaseComponentFile)
	if !present || len(grants) != 0 {
		t.Errorf("workflow 層級的 permissions 必須是 {} (job 自己宣告需要的權限)，實際是 %v (有寫 permissions：%v)", grants, present)
	}
	if _, has := contract.Lookup(workflow.Document, "concurrency"); has {
		t.Errorf("共用的發版流程不能有 workflow 層級的 concurrency：序列化由呼叫端負責，兩邊都設會互相卡死")
	}

	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("取得 job 清單失敗：%v", err)
	}
	if !slices.Equal(names, []string{releaseComponentJob}) {
		t.Errorf("共用的發版流程的 job 必須只有 %q，實際是 %q", releaseComponentJob, names)
	}
	if _, has := contract.Lookup(mustJob(t, workflow, releaseComponentJob), "concurrency"); has {
		t.Errorf("job %s 不能有自己的 concurrency：序列化要以整個 run 為單位，設在呼叫端 workflow 層級", releaseComponentJob)
	}
}

// TestReleaseComponentWorkflowInterface 確認 release-component.yml 宣告的輸入、secret 與 design 的「release-component.yml 的介面」相同：
//   - 輸入剛好是 releaseComponentCallWith 的九個 (原本的 workflow 輸入五個，加上原本 deploy job 的輸出四個)，
//     都是 type: string、required: true，沒有預設值 (呼叫端一律明確傳入，少傳一個就在呼叫端被擋下，不會悄悄用預設值)；
//   - secret 剛好是 lkai 撰寫 Release Notes 用的四個 LKAI_* 金鑰，都是選填 (沒有金鑰時 Release Notes 改用 commit 記錄，不能讓發版失敗)，
//     沒有 AWS_ACCOUNT_ID 或其他 secret：release 不碰 AWS。
func TestReleaseComponentWorkflowInterface(t *testing.T) {
	workflow, _ := loadReleaseComponent(t)

	inputs := workflowCallDeclarations(workflow, "inputs")
	if got, want := slices.Sorted(maps.Keys(inputs)), slices.Sorted(maps.Keys(releaseComponentCallWith)); !slices.Equal(got, want) {
		t.Errorf("共用的發版流程的輸入必須是 %q，實際是 %q", want, got)
	}
	for _, name := range slices.Sorted(maps.Keys(inputs)) {
		declaration := inputs[name]
		if !declaration.Required {
			t.Errorf("輸入 %s 必須是必填 (required: true)", name)
		}
		if declaration.Type != "string" {
			t.Errorf("輸入 %s 的 type 必須是 string，實際是 %q", name, declaration.Type)
		}
		if declaration.HasDefault {
			t.Errorf("輸入 %s 不能有預設值 (default)：呼叫端必須明確傳入", name)
		}
	}

	secrets := workflowCallDeclarations(workflow, "secrets")
	if got, want := slices.Sorted(maps.Keys(secrets)), slices.Sorted(slices.Values(backendReleaseSecrets)); !slices.Equal(got, want) {
		t.Errorf("共用的發版流程宣告的 secret 必須是 %q，實際是 %q", want, got)
	}
	for _, name := range slices.Sorted(maps.Keys(secrets)) {
		if secrets[name].Required {
			t.Errorf("secret %s 必須是選填：沒有金鑰時 Release Notes 改用 commit 記錄，不能讓發版失敗", name)
		}
	}
}

// TestReleaseComponentWorkflowJobSettings 確認 release job 的設定和搬移前相同：
// 名稱是 Release Notes & GitHub Release，runs-on 是 xcode-27 (macOS)，逾時 30 分鐘，
// permissions 只有 contents: write (建立 tag 與 Release 要寫入，沒有任何 AWS 權限)，
// if 是四個來源條件 (CI 成功、push 觸發、來自本 repo、分支是 main)，而且和 deploy-component.yml 的 build job 的 if 逐字相同
// (不含 deploy 才有的「skip 不是 true」條件：版號已發布而略過時，deploy 不執行，release 依賴 deploy 所以也跟著略過)；
// 沒有 needs (它是獨立的 workflow，部署結果由呼叫端的 needs 保證)、environment 與 continue-on-error。
func TestReleaseComponentWorkflowJobSettings(t *testing.T) {
	workflow, _ := loadReleaseComponent(t)
	job := mustJob(t, workflow, releaseComponentJob)

	if name, _ := textAt(job, "name"); name != releaseComponentJobName {
		t.Errorf("job 的名稱必須是 %q (搬移前後不變)，實際是 %q", releaseComponentJobName, name)
	}
	if runner, _ := textAt(job, "runs-on"); runner != releaseComponentRunner {
		t.Errorf("job 的 runs-on 必須是 %s (macOS，系統內建的 bash 是 3.2 版)，實際是 %q", releaseComponentRunner, runner)
	}
	if timeout, _ := textAt(job, "timeout-minutes"); timeout != releaseComponentTimeout {
		t.Errorf("job 的 timeout-minutes 必須是 %s (搬移前後不變)，實際是 %q", releaseComponentTimeout, timeout)
	}
	grants, present := permissionsOf(t, job, releaseComponentJob)
	if !present || !maps.Equal(grants, contentsWriteOnly) {
		t.Errorf("job 的 permissions 必須只有 %v (建立 tag 與 Release 要寫入，不能有 id-token)，實際是 %v (有寫 permissions：%v)", contentsWriteOnly, grants, present)
	}
	for _, key := range []string{"needs", "environment", "outputs", "continue-on-error"} {
		if _, has := contract.Lookup(job, key); has {
			t.Errorf("job %s 不能有 %s：它是獨立的發版流程，部署成功與否由呼叫端的 needs 保證，也沒有 AWS 權限", releaseComponentJob, key)
		}
	}

	requireMainPushConditions(t, workflow, releaseComponentJob)
	releaseIf, _ := textAt(job, "if")
	if slices.Contains(conditionClauses(releaseIf), backendSkipClause) {
		t.Errorf("job 的 if 不能有條件 %q：那是 deploy job 專用的條件，release 依賴 deploy，deploy 略過時 release 跟著略過", backendSkipClause)
	}
	buildIf, _ := textAt(mustJob(t, loadWorkflowFile(t, backendDeployWorkflowFile), "build"), "if")
	if got, want := conditionClauses(releaseIf), conditionClauses(buildIf); !slices.Equal(got, want) {
		t.Errorf("job 的 if 必須和 %s 的 build job 的 if 逐字相同 (四個來源條件，順序也相同：修改來源條件時，呼叫端與各個 job 的 if 要一起改)：預期 %q，實際 %q", backendDeployWorkflowFile, want, got)
	}
}

// TestReleaseComponentWorkflowStepOrder 確認 release job 的步驟順序與 releaseComponentStepNames 完全相同，不多也不少：
// 輸入檢查在 checkout 之前，檢查既有 tag 在整理 commit 之前，補建 Release 在 Generate release notes 之後、比對步驟之前，建立 tag 與 Release 是最後一個步驟。
func TestReleaseComponentWorkflowStepOrder(t *testing.T) {
	_, steps := loadReleaseComponent(t)

	names := make([]string, 0, len(steps))
	for _, step := range steps {
		names = append(names, step.Name)
	}
	if !slices.Equal(names, releaseComponentStepNames) {
		t.Errorf("release job 的步驟必須依序是 %q，實際是 %q", releaseComponentStepNames, names)
	}
}

// TestReleaseComponentWorkflowStepConditions 確認 release job 每個步驟的 if 剛好符合 design 的表格：
// 空值或未知的 state 一律走完整路徑 (不寫成 == 'new')，沒有寫在表格的步驟不能有 if。
func TestReleaseComponentWorkflowStepConditions(t *testing.T) {
	_, steps := loadReleaseComponent(t)

	for _, step := range steps {
		want, known := releaseComponentStepConditions[step.Name]
		if !known {
			t.Errorf("步驟 %q 不在 releaseComponentStepConditions 表格裡，請同步更新看守測試", step.Name)
			continue
		}
		if step.If != want {
			t.Errorf("步驟 %q 的 if 必須是 %q，實際是 %q", step.Name, want, step.If)
		}
	}
}

// TestReleaseComponentWorkflowGHTokenOnlyInExistingTagSteps 確認 GH_TOKEN 與 github.token 只給 Check existing release tag 與 Create release for existing tag 兩個步驟：
// 其他步驟不需要也不應該拿到 GH_TOKEN。
func TestReleaseComponentWorkflowGHTokenOnlyInExistingTagSteps(t *testing.T) {
	_, steps := loadReleaseComponent(t)

	allowed := map[string]bool{
		releaseComponentCheckExistingTagStepName:      true,
		releaseComponentCreateExistingReleaseStepName: true,
	}
	for _, step := range steps {
		token, hasToken := step.Env["GH_TOKEN"]
		if allowed[step.Name] {
			if token != releaseComponentGitHubTokenExpression {
				t.Errorf("步驟 %q 的 env GH_TOKEN 必須是 %s，實際是 %q", step.Name, releaseComponentGitHubTokenExpression, token)
			}
			continue
		}
		if hasToken {
			t.Errorf("步驟 %q 不能宣告 GH_TOKEN (只有 Check existing release tag 與 Create release for existing tag 需要)", step.Name)
		}
		for key, value := range step.Env {
			if strings.Contains(value, "github.token") {
				t.Errorf("步驟 %q 的 env %s 不能引用 github.token", step.Name, key)
			}
		}
		for key, value := range step.With {
			if strings.Contains(value, "github.token") {
				t.Errorf("步驟 %q 的 with %s 不能引用 github.token", step.Name, key)
			}
		}
		if strings.Contains(step.Run, "GH_TOKEN") {
			t.Errorf("步驟 %q 的 run 不能引用 GH_TOKEN", step.Name)
		}
	}
}

// requireBash32RunStep 確認 release job 的一個 run 步驟只使用 macOS 內建 bash 3.2 也支援的語法，且不使用 jq (減少依賴)。
func requireBash32RunStep(t *testing.T, step stepView, forbidJQ bool) {
	t.Helper()
	if step.Uses != "" || step.Run == "" {
		t.Fatalf("步驟 %q 必須是 run 步驟，不能呼叫 action (uses：%q)", step.Name, step.Uses)
	}
	// forbidden 是 bash 3.2 沒有的指令：每一項是指令開頭的字，與顯示在失敗訊息的寫法
	forbidden := []struct {
		// words 是指令開頭的字。
		words []string
		// shown 是顯示在失敗訊息的寫法。
		shown string
	}{
		{[]string{"mapfile"}, "mapfile"},
		{[]string{"readarray"}, "readarray"},
		{[]string{"declare", "-A"}, "declare -A"},
		{[]string{"typeset", "-A"}, "typeset -A"},
		{[]string{"declare", "-n"}, "declare -n"},
		{[]string{"local", "-n"}, "local -n"},
		{[]string{"coproc"}, "coproc"},
	}
	if forbidJQ {
		forbidden = append(forbidden, struct {
			// words 是要找的指令字詞。
			words []string
			// shown 是失敗訊息裡顯示的寫法。
			shown string
		}{[]string{"jq"}, "jq"})
	}
	for _, syntax := range forbidden {
		if commandIndex(step.Run, syntax.words...) >= 0 {
			t.Errorf("%s 在 macOS runner 執行，不能使用 %s", step.Name, syntax.shown)
		}
	}
	script := releaseScriptWithoutComments(step.Run)
	for _, syntax := range releaseComponentBash4Patterns {
		if syntax.pattern.MatchString(script) {
			t.Errorf("%s 在 macOS runner 執行，內建的 bash 是 3.2 版，不能使用 %s", step.Name, syntax.shown)
		}
	}
}

// TestReleaseComponentExistingTagStepsUseBash32Syntax 確認 Check existing release tag 與 Create release for existing tag 只用 bash 3.2 語法且不使用 jq。
func TestReleaseComponentExistingTagStepsUseBash32Syntax(t *testing.T) {
	_, steps := loadReleaseComponent(t)
	for _, name := range []string{releaseComponentCheckExistingTagStepName, releaseComponentCreateExistingReleaseStepName} {
		requireBash32RunStep(t, mustStepByName(t, steps, releaseComponentJob, name), true)
	}
}

// TestReleaseComponentRefuseRerunStepSettings 確認 Refuse a re-run of only the release 的 env、if、權限與語法符合設計：
//   - env 剛好是 RUN_ATTEMPT、DEPLOY_RUN_ATTEMPT、HEAD_SHA、TAG (run 網址由 runner 提供的環境變數組成，不放進步驟 env，也沒有 GH_TOKEN)；
//   - if 是 releaseComponentFullPathCondition (state 不是 backfill 也不是 done)；
//   - 不呼叫 gh、只用 bash 3.2 語法且不使用 jq。
func TestReleaseComponentRefuseRerunStepSettings(t *testing.T) {
	_, steps := loadReleaseComponent(t)
	step := mustStepByName(t, steps, releaseComponentJob, releaseComponentRefuseRerunStepName)

	if step.If != releaseComponentFullPathCondition {
		t.Errorf("步驟 %q 的 if 必須是 %q，實際是 %q", step.Name, releaseComponentFullPathCondition, step.If)
	}
	wantEnv := map[string]string{
		contentRunAttemptEnvName:       backendRunAttemptExpression,
		contentDeployRunAttemptEnvName: releaseComponentDeployRunAttemptExpression,
		"HEAD_SHA":                     headSHAExpression,
		"TAG":                          releaseComponentTagExpression,
	}
	if !maps.Equal(step.Env, wantEnv) {
		t.Errorf("步驟 %q 的 env 必須剛好是 %v，實際是 %v", step.Name, wantEnv, step.Env)
	}
	if calls := findCommands(step.Run, "gh"); len(calls) != 0 {
		t.Errorf("步驟 %q 不能呼叫 gh，實際呼叫了 %q", step.Name, calls)
	}
	requireBash32RunStep(t, step, true)
}

// TestReleaseComponentWorkflowVerifiesCommitOnMain 確認 Validate release inputs 之後的兩個步驟是「checkout 已部署的 commit」與「確認它位於 origin/main」，
// 寫法和 deploy-component.yml 的三個 job 相同 (checkout 取 workflow_run.head_sha 與完整歷史，確認步驟先 git fetch origin 的 main 再以 git merge-base --is-ancestor 檢查，失敗時 exit 1)；
// 不同的是 release 的 checkout 保留預設的憑證 (沒有 persist-credentials: false)：後面的 create-release 要用它把 tag 推回 GitHub。
func TestReleaseComponentWorkflowVerifiesCommitOnMain(t *testing.T) {
	_, steps := loadReleaseComponent(t)
	if len(steps) < 1 {
		t.Fatalf("release job 沒有任何步驟")
	}
	// 第一個步驟是 Validate release inputs，順序由 TestReleaseComponentWorkflowStepOrder 檢查；這裡從它後面的 checkout 開始比對
	requireMainCommitVerified(t, releaseComponentJob, steps[1:], false)
}

// TestReleaseComponentWorkflowStepsReadInputs 確認搬過來的六個步驟的 env 與 with 只有來源改了：
// 原本取自 deploy job 輸出 (needs.deploy.outputs.*) 的值，現在取自輸入 (inputs.*)；其餘 (checkout 的 with、runner.temp 的路徑、四個 LKAI_* secret) 不變。
// 每個步驟的 env 與 with 的鍵與值都剛好是下面列出的 (不多也不少)：
//   - Checkout code：ref 是 workflow_run.head_sha (tag 建在已部署的那個 commit 上)，fetch-depth 是 0，沒有 persist-credentials；
//   - Verify commit is on main：env 只有 HEAD_SHA；
//   - Get commits since last release tag：env 是 TAG (輸入 tag)、TAG_PREFIX 與 RELEASE_NOTES_PATHS；
//   - Generate release notes：本地 action generate-release-notes，tag 取自輸入 tag，四個金鑰取自同名的 LKAI_* secret；
//   - Create release：本地 action create-release，tag 取自輸入 tag，標題是「<component_name> v<version>」(tag 名稱與 Release 標題搬移前後不變)。
//
// Verify deployed content still matches main before release 的 env 由 TestDeployComponentWorkflowReleaseContentCheckPlacement 檢查。
func TestReleaseComponentWorkflowStepsReadInputs(t *testing.T) {
	_, steps := loadReleaseComponent(t)

	checkout := mustStepByName(t, steps, releaseComponentJob, releaseComponentCheckoutStepName)
	if !strings.HasPrefix(checkout.Uses, "actions/checkout@") {
		t.Errorf("步驟 %q 必須是 actions/checkout，實際是 %q", checkout.Name, checkout.Uses)
	}
	wantCheckout := map[string]string{
		"ref":         headSHAExpression,
		"fetch-depth": "0",
	}
	if !maps.Equal(checkout.With, wantCheckout) {
		t.Errorf("步驟 %q 的 with 必須剛好是 %v (保留預設的憑證，不能有 persist-credentials)，實際是 %v", checkout.Name, wantCheckout, checkout.With)
	}

	verify := mustStepByName(t, steps, releaseComponentJob, releaseComponentVerifyMainStepName)
	if wantEnv := map[string]string{"HEAD_SHA": headSHAExpression}; !maps.Equal(verify.Env, wantEnv) {
		t.Errorf("步驟 %q 的 env 必須剛好是 %v，實際是 %v", verify.Name, wantEnv, verify.Env)
	}

	existing := mustStepByName(t, steps, releaseComponentJob, releaseComponentCheckExistingTagStepName)
	if existing.ID != releaseComponentExistingStepID {
		t.Errorf("步驟 %q 的 id 必須是 %q，實際是 %q", existing.Name, releaseComponentExistingStepID, existing.ID)
	}
	wantExistingEnv := map[string]string{
		"TAG":      releaseComponentTagExpression,
		"HEAD_SHA": headSHAExpression,
		"GH_TOKEN": releaseComponentGitHubTokenExpression,
	}
	if !maps.Equal(existing.Env, wantExistingEnv) {
		t.Errorf("步驟 %q 的 env 必須剛好是 %v，實際是 %v", existing.Name, wantExistingEnv, existing.Env)
	}

	commits := mustStepByName(t, steps, releaseComponentJob, releaseComponentCommitsStepName)
	wantCommitsEnv := map[string]string{
		"TAG":                 releaseComponentTagExpression,
		"TAG_PREFIX":          releaseComponentTagPrefixExpression,
		"RELEASE_NOTES_PATHS": releaseComponentNotesPathsExpression,
	}
	if !maps.Equal(commits.Env, wantCommitsEnv) {
		t.Errorf("步驟 %q 的 env 必須剛好是 %v，實際是 %v", commits.Name, wantCommitsEnv, commits.Env)
	}

	notes := mustStepByName(t, steps, releaseComponentJob, backendGenerateNotesStepName)
	if notes.Uses != "./.github/actions/generate-release-notes" {
		t.Errorf("步驟 %q 必須沿用本地 action generate-release-notes，實際是 %q", notes.Name, notes.Uses)
	}
	wantNotes := map[string]string{
		"tag":                releaseComponentTagExpression,
		"commits_file":       "${{ runner.temp }}/commits.txt",
		"output_file":        "${{ runner.temp }}/release_notes.md",
		"anthropic_api_key":  "${{ secrets.LKAI_ANTHROPIC_API_KEY }}",
		"openai_api_key":     "${{ secrets.LKAI_OPENAI_API_KEY }}",
		"gemini_api_key":     "${{ secrets.LKAI_GEMINI_API_KEY }}",
		"codex_access_token": "${{ secrets.LKAI_CODEX_ACCESS_TOKEN }}",
	}
	if !maps.Equal(notes.With, wantNotes) {
		t.Errorf("步驟 %q 的 with 必須剛好是 %v，實際是 %v", notes.Name, wantNotes, notes.With)
	}

	backfill := mustStepByName(t, steps, releaseComponentJob, releaseComponentCreateExistingReleaseStepName)
	wantBackfillEnv := map[string]string{
		"TAG":            releaseComponentTagExpression,
		"COMPONENT_NAME": releaseComponentNameExpression,
		"VERSION":        releaseComponentVersionExpression,
		"GH_TOKEN":       releaseComponentGitHubTokenExpression,
	}
	if !maps.Equal(backfill.Env, wantBackfillEnv) {
		t.Errorf("步驟 %q 的 env 必須剛好是 %v，實際是 %v", backfill.Name, wantBackfillEnv, backfill.Env)
	}

	create := mustStepByName(t, steps, releaseComponentJob, backendCreateReleaseStepName)
	if create.Uses != "./.github/actions/create-release" {
		t.Errorf("步驟 %q 必須沿用本地 action create-release，實際是 %q", create.Name, create.Uses)
	}
	wantCreate := map[string]string{
		"tag":        releaseComponentTagExpression,
		"title":      releaseComponentTitleExpression,
		"notes_file": "${{ runner.temp }}/release_notes.md",
	}
	if !maps.Equal(create.With, wantCreate) {
		t.Errorf("步驟 %q 的 with 必須剛好是 %v (tag 名稱與 Release 標題搬移前後不變)，實際是 %v", create.Name, wantCreate, create.With)
	}
}

// TestReleaseComponentWorkflowReferencesOnlyItsInterface 確認 release job 引用的輸入、secret 與其他來源都在自己宣告的介面內：
//   - 引用的輸入剛好是宣告的九個：引用沒宣告的輸入會讀到空字串，宣告了卻沒有引用的輸入代表接線漏了；
//   - 引用的 secret 剛好是四個 LKAI_* 金鑰，沒有 AWS_ACCOUNT_ID，也不讀任何 variable；
//   - 不引用 needs.<job>.*：這個 workflow 只有一個 job，部署的結果一律從輸入取得。
func TestReleaseComponentWorkflowReferencesOnlyItsInterface(t *testing.T) {
	workflow, _ := loadReleaseComponent(t)
	texts := allTexts(mustJob(t, workflow, releaseComponentJob))

	declared := slices.Sorted(maps.Keys(workflowCallDeclarations(workflow, "inputs")))
	if got := referencedNames(inputReference, texts); !slices.Equal(got, declared) {
		t.Errorf("release job 引用的輸入必須剛好是宣告的 %q，實際引用了 %q", declared, got)
	}
	if got, want := referencedNames(secretReference, texts), slices.Sorted(slices.Values(backendReleaseSecrets)); !slices.Equal(got, want) {
		t.Errorf("release job 引用的 secret 必須剛好是 %q，實際是 %q", want, got)
	}
	if names := referencedNames(varReference, texts); len(names) != 0 {
		t.Errorf("release job 不能讀取 variable，實際讀取了 %q", names)
	}
	for _, text := range texts {
		if releaseComponentNeedsReference.MatchString(text) {
			t.Errorf("release job 不能引用 needs.<job>.*：它沒有 needs，部署的結果由輸入傳入。出現的位置：%q", redactDigits(text))
		}
	}
}

// TestReleaseComponentWorkflowHasNoAWSAccess 確認 release job 沒有任何 AWS 權限與映像操作：
// 不呼叫 aws-actions 底下的 action (取得憑證或登入 ECR)，步驟的指令沒有 aws 與 docker，job 的 permissions 沒有 id-token (沒有 environment 由 TestReleaseComponentWorkflowJobSettings 檢查)。
// 原本 deploy-component.yml 對所有 job 的步驟做的這類檢查 (只有 deploy job 能取得 AWS 權限)，release 的步驟搬走之後由這個測試接手。
func TestReleaseComponentWorkflowHasNoAWSAccess(t *testing.T) {
	workflow, steps := loadReleaseComponent(t)
	for _, step := range steps {
		if strings.HasPrefix(step.Uses, "aws-actions/") {
			t.Errorf("步驟 %q 呼叫了 %s：release 沒有 AWS 權限，只有 deploy job 可以取得 AWS 權限", step.Name, step.Uses)
		}
		for _, command := range shellCommands(step.Run) {
			if command[0] == "aws" || command[0] == "docker" {
				t.Errorf("步驟 %q 執行了 %s：release 不碰 AWS，也不處理映像", step.Name, redactCommand(command))
			}
		}
	}
	grants, _ := permissionsOf(t, mustJob(t, workflow, releaseComponentJob), releaseComponentJob)
	if _, has := grants["id-token"]; has {
		t.Errorf("release job 不能有 id-token 權限：沒有 id-token 就申請不到 OIDC token，也就拿不到 AWS 權限")
	}
}

// TestReleaseComponentWorkflowShellScriptsDoNotExpandExpressions 確認 release-component.yml 的所有 run 都不直接展開 ${{ }}：
// 運算式的值一律先以 env 傳入，再用 shell 變數取用，避免輸入內容被當成指令執行 (呼叫端傳入的輸入也一樣)。
func TestReleaseComponentWorkflowShellScriptsDoNotExpandExpressions(t *testing.T) {
	_, steps := loadReleaseComponent(t)
	for _, step := range steps {
		if strings.Contains(step.Run, "${{") {
			t.Errorf("步驟 %q 在 run 裡直接展開了 ${{ }}，請改以 env 傳入", step.Name)
		}
	}
}

// TestReleaseComponentValidateInputsPlacement 確認 Validate release inputs 是第一個步驟 (在 checkout 之前：不合格的輸入不會動到任何 tag)，
// 是 run 步驟，沒有 if 與 continue-on-error (一定會執行，失敗就讓整個 job 失敗)，
// 而且 env 的每個值都直接取自一個輸入 (${{ inputs.<名稱> }})，涵蓋要檢查的六個輸入 (tag、tag_prefix、version、version_format、deploy_content_paths、deploy_run_attempt)。
func TestReleaseComponentValidateInputsPlacement(t *testing.T) {
	_, steps := loadReleaseComponent(t)
	step := mustStepByName(t, steps, releaseComponentJob, releaseComponentValidateStepName)

	if step.Index != 0 {
		t.Errorf("%s 必須是第一個步驟 (在 checkout 之前)，實際是第 %d 個", step.Name, step.Index+1)
	}
	if step.Uses != "" || step.Run == "" {
		t.Fatalf("步驟 %q 必須是 run 步驟，不能呼叫 action (uses：%q)", step.Name, step.Uses)
	}
	if step.If != "" {
		t.Errorf("步驟 %q 不能有 if (%q)：輸入檢查一定要執行", step.Name, step.If)
	}
	if step.ContinueOnError != "" {
		t.Errorf("步驟 %q 不能設 continue-on-error (%s)：不合格的輸入必須讓 job 失敗", step.Name, step.ContinueOnError)
	}

	covered := map[string]bool{}
	for _, key := range slices.Sorted(maps.Keys(step.Env)) {
		input, ok := releaseComponentInputOf(step.Env[key])
		if !ok {
			t.Errorf("步驟 %q 的 env %s 必須直接取自輸入 (寫成 ${{ inputs.<名稱> }})，實際是 %q", step.Name, key, step.Env[key])
			continue
		}
		covered[input] = true
	}
	for _, input := range releaseComponentValidatedInputs {
		if !covered[input] {
			t.Errorf("步驟 %q 的 env 必須有一個取自輸入 %s，才檢查得到它", step.Name, input)
		}
	}
}

// TestReleaseComponentValidateInputsUsesBash32Syntax 確認 Validate release inputs 只用 bash 3.2 也有的語法：
// release job 在 macOS runner 執行，系統內建的 bash 是 3.2 版，沒有 mapfile、readarray、關聯陣列 (declare -A、typeset -A)、nameref (declare -n、local -n)、
// coproc、轉換大小寫的 ${變數,,} 與 ${變數^^}，也沒有 [[ -v 變數 ]]；
// 合約測試在 Linux 的 bash 5 執行，行為測試看不出這種差異，所以由這個測試禁止這些寫法 (腳本裡的註解不算)。
func TestReleaseComponentValidateInputsUsesBash32Syntax(t *testing.T) {
	step := loadReleaseValidateStep(t)

	// forbidden 是 bash 3.2 沒有的指令：每一項是指令開頭的字，與顯示在失敗訊息的寫法
	forbidden := []struct {
		// words 是指令開頭的字。
		words []string
		// shown 是顯示在失敗訊息的寫法。
		shown string
	}{
		{[]string{"mapfile"}, "mapfile"},
		{[]string{"readarray"}, "readarray"},
		{[]string{"declare", "-A"}, "declare -A"},
		{[]string{"typeset", "-A"}, "typeset -A"},
		{[]string{"declare", "-n"}, "declare -n"},
		{[]string{"local", "-n"}, "local -n"},
		{[]string{"coproc"}, "coproc"},
	}
	for _, syntax := range forbidden {
		if commandIndex(step.Run, syntax.words...) >= 0 {
			t.Errorf("%s 在 macOS runner 執行，內建的 bash 是 3.2 版，不能使用 %s", step.Name, syntax.shown)
		}
	}
	script := releaseScriptWithoutComments(step.Run)
	for _, syntax := range releaseComponentBash4Patterns {
		if syntax.pattern.MatchString(script) {
			t.Errorf("%s 在 macOS runner 執行，內建的 bash 是 3.2 版，不能使用 %s", step.Name, syntax.shown)
		}
	}
}

// TestReleaseComponentValidateInputsErrorsHideValues 確認 Validate release inputs 的 ::error:: 訊息不引用任何放著輸入值的環境變數：
// 錯誤訊息只列輸入的名稱，不印出輸入的原始值 (比照 #81 的遮蔽方向，輸入來自呼叫端，log 是公開的)。
// 這裡讀腳本的文字，確認每一行 ::error:: 都沒有 $變數 或 ${變數}；訊息實際輸出什麼，由 TestReleaseComponentValidateInputsRejectsInvalidInputs 執行腳本檢查。
func TestReleaseComponentValidateInputsErrorsHideValues(t *testing.T) {
	step := loadReleaseValidateStep(t)

	errorLines := 0
	for _, line := range strings.Split(step.Run, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") || !strings.Contains(line, "::error::") {
			continue
		}
		errorLines++
		for _, key := range slices.Sorted(maps.Keys(step.Env)) {
			if strings.Contains(line, "$"+key) || strings.Contains(line, "${"+key) {
				t.Errorf("%s 的 ::error:: 訊息引用了 $%s (輸入的原始值)：訊息只能列輸入的名稱，不能印出值。出現的那一行：%s", step.Name, key, redactDigits(strings.TrimSpace(line)))
			}
		}
	}
	if errorLines == 0 {
		t.Errorf("%s 必須以 ::error:: 說明是哪個輸入不合格，實際腳本裡沒有任何 ::error:: 行", step.Name)
	}
}

// TestReleaseComponentValidateInputsAcceptsValidInputs 實際執行 Validate release inputs 的腳本，確認合格的輸入通過：
// 結束碼 0，而且沒有任何 workflow 命令 (沒有 ::error:: 或 ::warning::)。案例涵蓋 Backend、Backend Go、Platform、Web 四條線的 tag 前綴，
// pyproject、plain-text 與 package-json 三種版號檔格式，兩位數的版號，多次執行的次數，以及含排除路徑與空白行的部署內容。
// 需要 bash，找不到時以 t.Skip 寫出原因。
func TestReleaseComponentValidateInputsAcceptsValidInputs(t *testing.T) {
	step := loadReleaseValidateStep(t)
	tools := requireScriptTools(t)

	for _, c := range releaseComponentValidCases {
		t.Run(c.name, func(t *testing.T) {
			result := runValidateInputs(t, tools.bash, step.Run, releaseValidateEnv(t, step, c.inputs))
			if result.ExitCode != 0 {
				t.Fatalf("合格的輸入必須以結束碼 0 通過，實際：%s", redactDigits(result.String()))
			}
			for _, line := range slices.Concat(result.Stdout, splitLines(result.Stderr)) {
				if startsWithCommandKey(line) {
					t.Errorf("合格的輸入不能輸出 workflow 命令 (以 %s 開頭的行)，實際是 %q", commandKey, line)
				}
			}
		})
	}
}

// TestReleaseComponentValidateInputsRejectsInvalidInputs 實際執行 Validate release inputs 的腳本，確認每一種不合格的輸入都被擋下：
// 每個案例只有一個輸入不合格 (版號格式、tag 與 tag_prefix 加 version 不一致、版號檔格式不明、部署內容沒有非空白行、執行次數不是正整數，
// 都含有「空白」與「第二行夾帶內容」的寫法)，腳本必須：
//   - 以非 0 結束碼結束；
//   - 輸出至少一行 ::error::，而且訊息有提到是哪個輸入不合格 (輸入名稱，不分大小寫)；
//   - 錯誤訊息不含輸入的原始值 (值含標記字串 LEAKMARK7f3a 的案例，輸出不能出現這個標記)。
//
// 需要 bash，找不到時以 t.Skip 寫出原因。
func TestReleaseComponentValidateInputsRejectsInvalidInputs(t *testing.T) {
	step := loadReleaseValidateStep(t)
	tools := requireScriptTools(t)

	for _, c := range releaseComponentInvalidCases {
		t.Run(c.name, func(t *testing.T) {
			overrides := map[string]string{c.input: c.value}
			if c.input == "version" {
				// 版號的案例讓 tag 跟著等於「前綴加這個版號」，tag 一致性的檢查就會成立，確認擋下它的是版號格式的檢查本身
				overrides["tag"] = releaseComponentValidInputs["tag_prefix"] + c.value
			}
			env := releaseValidateEnv(t, step, overrides)
			result := runValidateInputs(t, tools.bash, step.Run, env)
			if result.ExitCode == 0 {
				t.Fatalf("輸入 %s 不合格 (%s)，步驟必須失敗 (結束碼不是 0)，實際：%s", c.input, c.name, redactDigits(result.String()))
			}

			errorLines := releaseErrorLines(result)
			if len(errorLines) == 0 {
				t.Errorf("輸入 %s 不合格時必須以 ::error:: 說明，實際沒有任何 ::error:: 行：%s", c.input, redactDigits(result.String()))
			} else if !strings.Contains(strings.ToLower(strings.Join(errorLines, "\n")), c.mention) {
				t.Errorf("輸入 %s 不合格時，::error:: 訊息必須提到 %q (是哪個輸入不合格)，實際是 %q", c.input, c.mention, redactAll(errorLines))
			}
			if strings.Contains(c.value, releaseComponentLeakMarker) && strings.Contains(releaseOutputText(result), releaseComponentLeakMarker) {
				t.Errorf("輸入 %s 不合格時，輸出不能印出輸入的原始值 (出現了標記 %s)，實際是 %s", c.input, releaseComponentLeakMarker, redactDigits(result.String()))
			}
		})
	}
}

// releaseComponentUnsafeTagPrefixes 是 Validate release inputs 必須擋下的 tag 前綴。測試時 tag 一律設成「前綴加版號」，
// 讓「tag 等於 tag_prefix 加 version」這條規則成立，確認是前綴本身的格式檢查擋下它們。
var releaseComponentUnsafeTagPrefixes = []struct {
	// name 是子測試名稱，說明這個前綴哪裡不安全。
	name string
	// prefix 是不合格的 tag 前綴；含有 releaseComponentLeakMarker 時，輸出不能出現這個標記。
	prefix string
}{
	{"前綴是空的 (tag 剛好等於版號，會比對到所有元件的 tag)", ""},
	{"前綴含命令替換", "$(echo " + releaseComponentLeakMarker + ")-v"},
	{"前綴不是以 -v 結尾", "backend-"},
	{"前綴含萬用字元", "back*-v"},
	{"前綴的第二行夾帶內容", "backend-v\n" + releaseComponentLeakMarker + "-v"},
}

// TestReleaseComponentValidateInputsRejectsUnsafeTagPrefix 實際執行 Validate release inputs 的腳本，確認 tag 前綴本身的格式也被檢查：
// tag 前綴會用在找上一個 tag 的萬用比對 (git tag --list "<前綴>*") 與建立 tag 的指令裡，空字串或含特殊字元時，
// 即使 tag 等於前綴加版號，也必須在動到 tag 之前失敗，以 ::error:: 提到 tag_prefix，而且不印出原始值。
//
// 需要 bash，找不到時以 t.Skip 寫出原因。
func TestReleaseComponentValidateInputsRejectsUnsafeTagPrefix(t *testing.T) {
	step := loadReleaseValidateStep(t)
	tools := requireScriptTools(t)
	version := releaseComponentValidInputs["version"]

	for _, c := range releaseComponentUnsafeTagPrefixes {
		t.Run(c.name, func(t *testing.T) {
			env := releaseValidateEnv(t, step, releaseOverrides("tag_prefix", c.prefix, "tag", c.prefix+version))
			result := runValidateInputs(t, tools.bash, step.Run, env)
			if result.ExitCode == 0 {
				t.Fatalf("tag 前綴不合格 (%s)，步驟必須失敗 (結束碼不是 0)，實際：%s", c.name, redactDigits(result.String()))
			}
			errorLines := releaseErrorLines(result)
			if !strings.Contains(strings.ToLower(strings.Join(errorLines, "\n")), "tag_prefix") {
				t.Errorf("tag 前綴不合格時，::error:: 訊息必須提到 tag_prefix，實際是 %q", redactAll(errorLines))
			}
			if strings.Contains(c.prefix, releaseComponentLeakMarker) && strings.Contains(releaseOutputText(result), releaseComponentLeakMarker) {
				t.Errorf("tag 前綴不合格時，輸出不能印出原始值 (出現了標記 %s)，實際是 %s", releaseComponentLeakMarker, redactDigits(result.String()))
			}
		})
	}
}

// TestDeployComponentWorkflowReleaseJobCallsReleaseComponent 確認 deploy-component.yml 的 release job 只剩呼叫共用的發版流程，接線和 design 相同：
//   - needs 只有 deploy (deploy 失敗或略過時 release 不執行)；
//   - if 保留四個來源條件，和 build job 的 if 逐字相同 (呼叫的 job 和被呼叫的 workflow 裡的 job 都要有，修改來源條件時兩邊要一起改)，沒有 deploy 專用的「skip 不是 true」條件；
//   - uses 是 ./.github/workflows/release-component.yml，沒有 runs-on、steps、environment、timeout-minutes 與 continue-on-error (這些都在被呼叫的 workflow 裡)；
//   - with 剛好是 releaseComponentCallWith 的九個：原本的 workflow 輸入五個，原本讀 needs.deploy.outputs.* 的四個 (tag、version、deploy_content_paths，
//     以及 deploy 部署時的執行次數 run_attempt 對應到輸入 deploy_run_attempt)；with 引用的 deploy job 輸出都有宣告，引用的輸入都是 deploy-component.yml 自己宣告的；
//   - secrets 剛好是四個 LKAI_* 以指名方式傳入，每個都是同名的 ${{ secrets.<名稱> }} (不用 inherit：不把 AWS_ACCOUNT_ID 交給 release)；
//   - permissions 只有 contents: write (權限沿呼叫鏈只能維持或縮小，少了會讓被呼叫的 job 無法啟動)。
//
// 不需要 release-component.yml 存在：這個測試只看呼叫的那一邊，和被呼叫的 workflow 介面是否相符由 TestDeployComponentWorkflowReleaseJobMatchesReleaseComponent 檢查。
func TestDeployComponentWorkflowReleaseJobCallsReleaseComponent(t *testing.T) {
	workflow := loadWorkflowFile(t, backendDeployWorkflowFile)
	job := mustJob(t, workflow, releaseComponentJob)

	if needs := jobNeeds(t, job, releaseComponentJob); !slices.Equal(needs, []string{"deploy"}) {
		t.Errorf("release job 必須只依賴 deploy，實際是 %q", needs)
	}
	uses, _ := textAt(job, "uses")
	if want := "./" + WorkflowsDir + "/" + releaseComponentFile; uses != want {
		t.Errorf("release job 必須以 uses: %s 呼叫共用的發版流程，實際是 %q (沒有 uses 代表發版的步驟還留在 %s 裡)", want, uses, backendDeployWorkflowFile)
	}
	requireMainPushConditions(t, workflow, releaseComponentJob)
	releaseIf, _ := textAt(job, "if")
	if slices.Contains(conditionClauses(releaseIf), backendSkipClause) {
		t.Errorf("release job 的 if 不能有條件 %q：那是 deploy job 專用的條件，release 依賴 deploy，deploy 略過時 release 跟著略過", backendSkipClause)
	}
	buildIf, _ := textAt(mustJob(t, workflow, "build"), "if")
	if got, want := conditionClauses(releaseIf), conditionClauses(buildIf); !slices.Equal(got, want) {
		t.Errorf("release job 的 if 必須和 build job 的 if 逐字相同 (四個來源條件，順序也相同)：預期 %q，實際 %q", want, got)
	}
	for _, key := range []string{"runs-on", "steps", "environment", "timeout-minutes", "continue-on-error"} {
		if _, has := contract.Lookup(job, key); has {
			t.Errorf("release job 是呼叫 reusable workflow 的 job，不能有 %s：執行環境與步驟都在 %s 裡", key, releaseComponentFile)
		}
	}

	withNode, _ := contract.Lookup(job, "with")
	given := stringMap(t, withNode, "release job 的 with")
	if got, want := slices.Sorted(maps.Keys(given)), slices.Sorted(maps.Keys(releaseComponentCallWith)); !slices.Equal(got, want) {
		t.Errorf("release job 的 with 必須剛好傳入 %q，實際是 %q", want, got)
	}
	for _, name := range slices.Sorted(maps.Keys(releaseComponentCallWith)) {
		if got, has := given[name]; has && got != releaseComponentCallWith[name] {
			t.Errorf("release job 的 with 的 %s 必須是 %s，實際是 %q", name, releaseComponentCallWith[name], got)
		}
	}
	givenTexts := slices.Collect(maps.Values(given))
	deployOutputs := mappingKeys(mustOutputs(t, workflow, "deploy"))
	for _, name := range referencedNames(releaseComponentDeployOutputReference, givenTexts) {
		if !slices.Contains(deployOutputs, name) {
			t.Errorf("release job 的 with 引用了 deploy job 的輸出 %s，但 deploy job 沒有宣告這個輸出 (已宣告：%q)", name, deployOutputs)
		}
	}
	declaredInputs := workflowCallDeclarations(workflow, "inputs")
	for _, name := range referencedNames(inputReference, givenTexts) {
		if _, declared := declaredInputs[name]; !declared {
			t.Errorf("release job 的 with 引用了輸入 %s，但 %s 沒有宣告這個輸入", name, backendDeployWorkflowFile)
		}
	}

	secretsNode, hasSecrets := contract.Lookup(job, "secrets")
	switch {
	case !hasSecrets:
		t.Errorf("release job 必須以指名方式傳入 secret %q，實際沒有 secrets (沒有傳入時，被呼叫的 workflow 讀到的是空字串)", backendReleaseSecrets)
	case secretsNode.Kind != yaml.MappingNode:
		t.Errorf("release job 的 secrets 必須以指名的方式逐一傳入，不能寫成 %q (例如 inherit)：AWS_ACCOUNT_ID 不能交給 release", secretsNode.Value)
	default:
		passed := stringMap(t, secretsNode, "release job 的 secrets")
		if got, want := slices.Sorted(maps.Keys(passed)), slices.Sorted(slices.Values(backendReleaseSecrets)); !slices.Equal(got, want) {
			t.Errorf("release job 必須以指名方式傳入的 secret 剛好是 %q，實際是 %q", want, got)
		}
		for _, name := range backendReleaseSecrets {
			if want := "${{ secrets." + name + " }}"; passed[name] != want {
				t.Errorf("release job 傳入的 secret %s 必須是同名運算式 %s，實際是 %q", name, want, redactDigits(passed[name]))
			}
		}
	}

	grants, present := permissionsOf(t, job, releaseComponentJob)
	if !present || !maps.Equal(grants, contentsWriteOnly) {
		t.Errorf("release job 的 permissions 必須只有 %v，實際是 %v (有寫 permissions：%v)", contentsWriteOnly, grants, present)
	}
}

// mustOutputs 回傳 workflow 裡指定 job 的 outputs 節點；job 沒有宣告 outputs 時讓測試立刻失敗。
func mustOutputs(t *testing.T, workflow *contract.Workflow, jobName string) *yaml.Node {
	t.Helper()
	outputs, ok := contract.Lookup(mustJob(t, workflow, jobName), "outputs")
	if !ok {
		t.Fatalf("%s 的 job %s 沒有宣告 outputs", workflow.Path, jobName)
	}
	return outputs
}

// TestDeployComponentWorkflowReleaseJobMatchesReleaseComponent 確認 deploy-component.yml 的 release job 的呼叫和 release-component.yml 宣告的介面相符
// (actionlint 也會檢查這件事，這裡在合約測試就先擋下)：uses 指向存在的 release-component.yml，
// with 傳入的每個輸入都是它宣告過的，它宣告的九個必填輸入都有傳 (一個不多、一個不少)；
// secrets 傳入的每個都是它宣告過的，值是同名的 ${{ secrets.<名稱> }}；呼叫的 job 沒有 runs-on、steps 與 environment。
func TestDeployComponentWorkflowReleaseJobMatchesReleaseComponent(t *testing.T) {
	release, _ := loadReleaseComponent(t)
	workflow := loadWorkflowFile(t, backendDeployWorkflowFile)

	given := requireReusableCall(t, workflow, releaseComponentJob, releaseComponentFile, release)
	declared := slices.Sorted(maps.Keys(workflowCallDeclarations(release, "inputs")))
	if got := slices.Sorted(maps.Keys(given)); !slices.Equal(got, declared) {
		t.Errorf("release job 的 with 必須剛好傳入 %s 宣告的輸入 %q，實際是 %q", releaseComponentFile, declared, got)
	}
}

// spectra-scenario: delivery-pipelines / Release a new backend version
// spectra-scenario: delivery-pipelines / Do not release after a failed stack update
// TestBackendCDReleasesOnlyAfterDeploy 確認 release job 只在 deploy 成功後才執行，
// 而且 tag 與 Release 只由 release job 在已部署的 commit 上建立 (沿用本地 action 並傳對輸入，標題是「<呼叫端傳入的元件名稱> v<版號>」)：
// deploy-component.yml 的 release job 只依賴 deploy (呼叫 release-component.yml)，deploy 的任何步驟失敗都會讓 workflow 失敗
// (沒有 continue-on-error 或 || true)，所以不會建立 tag 與 Release；build 與 deploy 的步驟都不建立 tag 或 Release。
// release-component.yml 的步驟先產生 Release Notes，建立 tag 與 Release 是最後一個步驟，tag 與標題取自輸入。
func TestBackendCDReleasesOnlyAfterDeploy(t *testing.T) {
	workflow, steps := loadDeployComponentSteps(t)
	releaseWorkflow, releaseSteps := loadReleaseComponent(t)

	if needs := jobNeeds(t, mustJob(t, workflow, "release"), "release"); !slices.Equal(needs, []string{"deploy"}) {
		t.Errorf("release job 必須只依賴 deploy，實際是 %q", needs)
	}
	for _, jobName := range backendCDJobs {
		if value, has := textAt(mustJob(t, workflow, jobName), "continue-on-error"); has {
			t.Errorf("job %s 設了 continue-on-error (%s)：失敗必須讓 workflow 失敗", jobName, value)
		}
		for _, step := range steps[jobName] {
			if step.ContinueOnError != "" {
				t.Errorf("job %s 的步驟 %q 設了 continue-on-error (%s)：失敗必須讓 workflow 失敗", jobName, step.Name, step.ContinueOnError)
			}
		}
	}
	if value, has := textAt(mustJob(t, releaseWorkflow, releaseComponentJob), "continue-on-error"); has {
		t.Errorf("%s 的 job %s 設了 continue-on-error (%s)：失敗必須讓 workflow 失敗", releaseComponentFile, releaseComponentJob, value)
	}
	for _, step := range releaseSteps {
		if step.ContinueOnError != "" {
			t.Errorf("%s 的步驟 %q 設了 continue-on-error (%s)：失敗必須讓 workflow 失敗", releaseComponentFile, step.Name, step.ContinueOnError)
		}
	}
	for _, step := range steps["deploy"] {
		if commandIndex(step.Run, "true") >= 0 || commandIndex(step.Run, ":") >= 0 {
			t.Errorf("deploy job 的步驟 %q 以 || true 之類的寫法吞掉失敗：部署失敗時不能繼續發版", step.Name)
		}
	}
	for _, jobName := range []string{"build", "deploy"} {
		for _, step := range steps[jobName] {
			if strings.HasPrefix(step.Uses, "./.github/actions/create-release") {
				t.Errorf("job %s 呼叫了 create-release：tag 與 Release 只能由 release job 建立", jobName)
			}
			if len(findCommands(step.Run, "git", "tag")) > 0 || len(findCommands(step.Run, "git", "push")) > 0 || len(findCommands(step.Run, "gh")) > 0 {
				t.Errorf("job %s 的步驟 %q 建立 tag 或 Release：只能由 release job 在部署成功後建立", jobName, step.Name)
			}
		}
	}

	if outputVersion, _ := textAt(mustJob(t, workflow, "deploy"), "outputs", "version"); outputVersion != "${{ needs.build.outputs.version }}" {
		t.Errorf("deploy job 必須把 build 的版號輸出轉給 release，實際是 %q", outputVersion)
	}
	if outputTag, _ := textAt(mustJob(t, workflow, "deploy"), "outputs", "tag"); outputTag != "${{ needs.build.outputs.tag }}" {
		t.Errorf("deploy job 必須把 build 的 tag 名稱輸出轉給 release，實際是 %q", outputTag)
	}

	notes, ok := findStep(releaseSteps, func(step stepView) bool {
		return step.Uses == "./.github/actions/generate-release-notes"
	})
	if !ok {
		t.Fatalf("release job 必須沿用本地 action generate-release-notes 產生 Release Notes")
	}
	create, ok := findStep(releaseSteps, func(step stepView) bool {
		return step.Uses == "./.github/actions/create-release"
	})
	if !ok {
		t.Fatalf("release job 必須沿用本地 action create-release 建立 tag 與 Release")
	}
	if notes.Index >= create.Index || create.Index != len(releaseSteps)-1 {
		t.Errorf("release job 必須先產生 Release Notes，建立 tag 與 Release 是最後一個步驟")
	}
	for _, step := range []stepView{notes, create} {
		requireActionInputs(t, step)
		if step.With["tag"] != releaseComponentTagExpression {
			t.Errorf("步驟 %q 的 tag 必須取自輸入 tag (%s)，實際是 %q", step.Name, releaseComponentTagExpression, step.With["tag"])
		}
	}
	if create.With["title"] != releaseComponentTitleExpression {
		t.Errorf("Release 標題必須是 %s (元件名稱與版號都取自輸入)，實際是 %q", releaseComponentTitleExpression, create.With["title"])
	}
	if got := backendCallerInputs(t)["component_name"]; got != "Backend" {
		t.Errorf("呼叫端傳入的 component_name 必須是 Backend (Release 標題是 Backend v<版號>)，實際是 %q", got)
	}
}

// spectra-scenario: delivery-pipelines / Release a new backend version
// TestBackendCDReleaseNotesCoverDeployedPaths 確認 Release Notes 的 commit 範圍涵蓋這次部署會帶動的所有路徑：
// release-component.yml 以 git log 把呼叫端傳入的路徑 (release_notes_paths，逐行放進陣列) 當範圍，上一個 tag 只在呼叫端傳入的 tag 前綴之中找；
// 呼叫端傳入後端程式、photo-resources 模板與它的兩個參數檔 (正式與測試)，這些路徑都真的存在，而且不含 AI 解析器模板；API Gateway 的檢查見 TestBackendCDLeavesAPIGatewayToPlatformCD。
func TestBackendCDReleaseNotesCoverDeployedPaths(t *testing.T) {
	_, steps := loadReleaseComponent(t)
	step, ok := findStep(steps, func(candidate stepView) bool {
		return len(findCommands(candidate.Run, "git", "log")) > 0
	})
	if !ok {
		t.Fatalf("release job 必須以 git log 收集上一個 tag 之後的 commit")
	}
	logs := findCommands(step.Run, "git", "log")
	if len(logs) != 1 {
		t.Fatalf("收集 commit 的步驟必須剛好有一個 git log，實際有 %d 個", len(logs))
	}
	separator := slices.Index(logs[0], "--")
	if separator < 0 {
		t.Fatalf("git log 必須以 -- 限定路徑，實際的指令是 %q", logs[0])
	}
	logPaths := logs[0][separator+1:]
	if redirect := slices.Index(logPaths, ">"); redirect >= 0 {
		logPaths = logPaths[:redirect]
	}
	if !slices.Equal(logPaths, []string{"${PATHS[@]}"}) {
		t.Errorf("git log 的路徑必須是 \"${PATHS[@]}\" (呼叫端傳入的路徑)，實際是 %q", logPaths)
	}
	if step.Env["RELEASE_NOTES_PATHS"] != "${{ inputs.release_notes_paths }}" {
		t.Errorf("收集 commit 的步驟必須以 env 傳入 RELEASE_NOTES_PATHS=${{ inputs.release_notes_paths }}，實際是 %q", step.Env["RELEASE_NOTES_PATHS"])
	}
	if step.Env["TAG_PREFIX"] != "${{ inputs.tag_prefix }}" {
		t.Errorf("收集 commit 的步驟必須以 env 傳入 TAG_PREFIX=${{ inputs.tag_prefix }}，實際是 %q", step.Env["TAG_PREFIX"])
	}
	if len(findCommands(step.Run, "git", "tag", "--list", "${TAG_PREFIX}*")) != 1 {
		t.Errorf("找上一個 tag 必須以 git tag --list \"${TAG_PREFIX}*\" 只在同一個元件的 tag 之中找")
	}
	// release 在 macOS runner 執行，內建的 bash 是 3.2 版：不能使用 mapfile 與關聯陣列
	if commandIndex(step.Run, "mapfile") >= 0 || commandIndex(step.Run, "readarray") >= 0 || strings.Contains(step.Run, "declare -A") {
		t.Errorf("release job 在 macOS runner 執行，內建的 bash 是 3.2 版，收集 commit 的步驟不能使用 mapfile、readarray 與關聯陣列")
	}

	paths := inputLines(backendCallerInputs(t)["release_notes_paths"])
	want := append([]string{"apps/backend"}, backendSharedTemplates...)
	want = append(want, backendSharedParameterFiles...)
	for _, path := range want {
		if !slices.Contains(paths, path) {
			t.Errorf("Release Notes 的路徑缺少 %s，實際傳入的路徑是 %q", path, paths)
		}
	}
	for _, path := range paths {
		if strings.Contains(path, "ai-parser") {
			t.Errorf("Release Notes 的路徑不能含 AI 解析器的檔案 (%s)：它不屬於後端 Python 版本", path)
		}
		fullPath, err := contract.RepoPath(path)
		if err != nil {
			t.Fatalf("找不到 repo 根目錄：%v", err)
		}
		if _, err := os.Stat(fullPath); err != nil {
			t.Errorf("Release Notes 的路徑 %s 不存在：%v", path, err)
		}
	}
}

// spectra-scenario: delivery-pipelines / Do not create the release when main changed during the deployment
// TestDeployComponentWorkflowReleaseContentCheckPlacement 確認 release 的比對步驟 Verify deployed content still matches main before release 的位置、環境變數與資料來源：
//   - 在 release-component.yml 裡緊接在 Generate release notes 之後、Create release 之前 (產生 Release Notes 可能要數分鐘，放在它之後才能把建立 tag 前的時間窗縮到最短；
//     Create release 仍是 release job 的最後一個步驟，由 TestBackendCDReleasesOnlyAfterDeploy 檢查)；
//   - 是 run 步驟，if 是 releaseComponentFullPathCondition，沒有 continue-on-error，env 剛好四個：
//     DEPLOY_CONTENT_PATHS 取自輸入 deploy_content_paths (呼叫端把 deploy job 的輸出轉交過來)，
//     VERSION 是輸入 version (這次部署的版號)，VERSION_FILE 與 VERSION_FORMAT 取自輸入 version_file 與 version_format (版號檔的路徑與讀取方式)；
//     只重跑 release 的判斷已移至前面的 Refuse a re-run of only the release 步驟，這個步驟不再需要執行次數；
//   - deploy-component.yml 的 deploy job 的輸出 deploy_content_paths 是 needs.build.outputs.deploy_content_paths (轉交 build job 的輸出)，輸出 run_attempt 是 github.run_attempt，
//     release job 的 needs 仍只有 deploy，with 把這些輸出對應到 release-component.yml 的輸入 (見 TestDeployComponentWorkflowReleaseJobCallsReleaseComponent)。
//
// env 的鍵與運算式固定下來，行為測試 (content_check_behavior_test.go) 給步驟的環境變數才和 workflow 宣告的剛好相同。
func TestDeployComponentWorkflowReleaseContentCheckPlacement(t *testing.T) {
	_, release := loadReleaseComponent(t)
	workflow := loadWorkflowFile(t, backendDeployWorkflowFile)

	notes := mustStepByName(t, release, releaseComponentJob, backendGenerateNotesStepName)
	backfill := mustStepByName(t, release, releaseComponentJob, releaseComponentCreateExistingReleaseStepName)
	check := mustStepByName(t, release, releaseComponentJob, backendVerifyContentBeforeReleaseStepName)
	create := mustStepByName(t, release, releaseComponentJob, backendCreateReleaseStepName)
	if backfill.Index != notes.Index+1 || check.Index != backfill.Index+1 {
		t.Errorf("%s (第 %d 個步驟) 前面只能隔著 %s (第 %d 個步驟) 緊接在 %s (第 %d 個步驟) 之後", backendVerifyContentBeforeReleaseStepName, check.Index+1, releaseComponentCreateExistingReleaseStepName, backfill.Index+1, backendGenerateNotesStepName, notes.Index+1)
	}
	if create.Index != check.Index+1 {
		t.Errorf("%s (第 %d 個步驟) 必須緊接在 %s (第 %d 個步驟) 之後：比對之後不能再有別的步驟拉長時間窗", backendCreateReleaseStepName, create.Index+1, backendVerifyContentBeforeReleaseStepName, check.Index+1)
	}
	requireContentCheckStep(t, releaseComponentJob, check, releaseComponentFullPathCondition, map[string]string{
		contentPathsEnvName:         releaseComponentContentPathsExpression,
		contentVersionEnvName:       releaseComponentVersionExpression,
		contentVersionFileEnvName:   backendVersionFileExpression,
		contentVersionFormatEnvName: backendVersionFormatExpression,
	})

	if got, _ := textAt(mustJob(t, workflow, "deploy"), "outputs", backendContentPathsOutput); got != backendDeployContentPathsExpression {
		t.Errorf("deploy job 的輸出 %s 必須是 %s (轉交 build job 的輸出，release job 才讀得到)，實際是 %q", backendContentPathsOutput, backendDeployContentPathsExpression, got)
	}
	if got, _ := textAt(mustJob(t, workflow, "deploy"), "outputs", backendRunAttemptOutput); got != backendRunAttemptExpression {
		t.Errorf("deploy job 的輸出 %s 必須是 %s (部署時是第幾次執行，release 才分得出同一次執行或只重跑 release)，實際是 %q", backendRunAttemptOutput, backendRunAttemptExpression, got)
	}
	if needs := jobNeeds(t, mustJob(t, workflow, "release"), "release"); !slices.Equal(needs, []string{"deploy"}) {
		t.Errorf("release job 必須只依賴 deploy (部署內容經 deploy job 的輸出轉交)，實際是 %q", needs)
	}
}

// TestDeployComponentWorkflowReleaseContentCheckUsesBash32Syntax 確認 release job 的比對步驟只用 bash 3.2 也有的語法：
// release job 在 macOS runner 執行，系統內建的 bash 是 3.2 版，沒有 mapfile、readarray、關聯陣列 (declare -A) 與 nameref (local -n)；
// 合約測試在 Linux 的 bash 5 執行，行為測試看不出這種差異，所以由這個測試禁止這四種寫法 (腳本裡的註解不算)。
func TestDeployComponentWorkflowReleaseContentCheckUsesBash32Syntax(t *testing.T) {
	_, steps := loadReleaseComponent(t)
	check := mustStepByName(t, steps, releaseComponentJob, backendVerifyContentBeforeReleaseStepName)

	// forbidden 是 bash 3.2 沒有的寫法：每一項是指令開頭的字，與顯示在失敗訊息的寫法
	forbidden := []struct {
		// words 是指令開頭的字。
		words []string
		// shown 是顯示在失敗訊息的寫法。
		shown string
	}{
		{[]string{"mapfile"}, "mapfile"},
		{[]string{"readarray"}, "readarray"},
		{[]string{"declare", "-A"}, "declare -A"},
		{[]string{"local", "-n"}, "local -n"},
	}
	for _, syntax := range forbidden {
		if commandIndex(check.Run, syntax.words...) >= 0 {
			t.Errorf("%s 在 macOS runner 執行，內建的 bash 是 3.2 版，不能使用 %s", backendVerifyContentBeforeReleaseStepName, syntax.shown)
		}
	}
}

// spectra-scenario: delivery-pipelines / Release the deployed version when main moved to a newer version
// TestDeployComponentWorkflowReleaseContentCheckReadsMainVersion 確認 release job 的比對步驟 Verify deployed content still matches main before release 只以 read_version 讀一次 origin/main 宣告的版號，
// 不再以 git rev-list 掃描 HEAD..origin/main 歷史 (只重跑 release 已由前面的 Refuse a re-run of only the release 步驟擋下)。
// 這次部署的版號直接取自 env 的 VERSION (輸入 version)，不需要再讀自己的版號檔；
// 呼叫的 read_version 是步驟自己定義的那一份，四份定義逐字相同由 TestDeployComponentWorkflowReadVersionIsIdentical 檢查，
// sed 的樣式讀不讀得到實際的版號由 TestBackendCDDeploySedReadsPyprojectVersion 檢查。
func TestDeployComponentWorkflowReleaseContentCheckReadsMainVersion(t *testing.T) {
	_, steps := loadReleaseComponent(t)
	check := mustStepByName(t, steps, releaseComponentJob, backendVerifyContentBeforeReleaseStepName)

	if reads := findCommands(check.Run, "read_version"); len(reads) != 1 {
		t.Errorf("%s 必須剛好呼叫一次 read_version (讀 origin/main 的版號)，實際有 %d 次", backendVerifyContentBeforeReleaseStepName, len(reads))
	}
	if revLists := findCommands(check.Run, "git", "rev-list"); len(revLists) != 0 {
		t.Errorf("%s 不能再以 git rev-list 掃描歷史，實際有 %q", backendVerifyContentBeforeReleaseStepName, revLists)
	}
}
