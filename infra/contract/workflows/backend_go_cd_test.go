package workflows

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// Backend Go CD 和 Backend CD 一樣由兩個檔案組成，這個檔案的測試依下面的分工檢查：
//   - backend-go-cd.yml 是呼叫端：只有觸發條件 (workflow_run，接在 Backend Go CI 之後)、workflow 層級的權限與 concurrency、
//     一個帶來源條件的呼叫 job，以及傳入 Go 元件的輸入與 secret。
//   - deploy-component.yml 是被呼叫的 reusable workflow，build 與 deploy 的步驟、輸入、secret 與權限的保護由 deploy_component_test.go 檢查；
//     它的 release job 只剩呼叫 release-component.yml，發版的步驟與接線由 release_component_test.go 檢查；
//     這個檔案只檢查 Go 這一邊傳進去的值、Go 才有的設定 (版號已發布時略過)，以及 Go 與 Python 兩條發版線互不牽動。
//
// 規格 backend-ai-photo-parser 的需求「Go releases deploy production through their own workflow」，
// 四個情境的 workflow 部分分別由下面各測試上方的 spectra-scenario 標註對應。

const (
	// backendGoCDFile 是 Backend Go CD 呼叫端 workflow 的檔名。
	backendGoCDFile = "backend-go-cd.yml"
	// backendGoCDName 是 Backend Go CD 的 workflow 名稱。
	backendGoCDName = "Backend Go CD"
	// backendGoCDCallJob 是呼叫端 workflow 唯一的 job 名稱，這個 job 以 uses 呼叫 reusable workflow。
	backendGoCDCallJob = "backend-go"
	// backendGoCDQualifiedGroup 是合格的 run (符合來源條件) 在 concurrency.group 運算式裡使用的 group 字面值。
	// 它和 Backend CD 的 backend-cd 不同，兩條發版線各自序列化，互不等待。
	backendGoCDQualifiedGroup = "'backend-go-cd'"
	// backendGoComponentName 是呼叫端傳入的元件名稱，Release 標題是「Backend Go v<版號>」。
	backendGoComponentName = "Backend Go"
	// backendGoVersionFile 是 Go 的版號檔，純文字，第一行就是版號。
	backendGoVersionFile = "apps/backend-go/VERSION"
	// backendGoVersionFormat 是呼叫端傳入的版號檔讀取方式：純文字，讀第一行。
	backendGoVersionFormat = "plain-text"
	// backendGoTagPrefix 是 Go 的 tag 前綴，tag 是 backend-go-v<版號>。
	backendGoTagPrefix = "backend-go-v"
	// backendGoDockerfile 是 Go 映像的 Dockerfile。
	backendGoDockerfile = "apps/backend-go/Dockerfile"
	// backendGoBuildContext 是 Go 映像的建置目錄。
	backendGoBuildContext = "apps/backend-go"
	// backendGoRepositoryName 是正式 Go 映像的 ECR repository 名稱，也就是帳戶基礎 stack 參數檔的 ProdGoEcrRepositoryName。
	backendGoRepositoryName = "prod-go-agent-photo-parser"
	// backendGoStackName 是 Backend Go CD 更新的唯一一個正式 stack。
	backendGoStackName = "prod-ai-parser"
	// backendGoTemplate 是 prod-ai-parser 使用的 AI 解析器模板。
	backendGoTemplate = "infra/ai-parser.yaml"
	// backendGoParameterFile 是 prod-ai-parser 的正式參數檔，只有 Environment。
	backendGoParameterFile = "infra/params/prod-ai-parser.json"
	// backendGoImageParameter 是 AI 解析器模板接收 Go 映像位置的參數名稱，不在參數檔裡，部署時另外傳入。
	backendGoImageParameter = "GoImageUri"
	// backendGoSecretParameter 是 AI 解析器模板接收 Anthropic secret ARN 的參數名稱。
	// ARN 含帳號 ID，是受保護值：只在本機第一次建立 stack 時給定，參數檔與 CD 都不放它，之後的更新沿用 stack 上的現值。
	backendGoSecretParameter = "AnthropicSecretArn"
	// backendGoFunctionResource 是 AI 解析器模板裡 Go 函式的邏輯名稱。
	backendGoFunctionResource = "GoFunction"
	// backendGoAccountRepositoryParameter 是帳戶基礎 stack 的參數檔裡，正式 Go ECR repository 名稱的參數名稱。
	backendGoAccountRepositoryParameter = "ProdGoEcrRepositoryName"
)

// backendGoProductionStacks 是 Backend Go CD 更新的 stack 清單：只有 prod-ai-parser 一個，而且它接收 Go 映像參數。
var backendGoProductionStacks = []productionStack{
	{backendGoStackName, backendGoTemplate, backendGoParameterFile, backendGoImageParameter},
}

// backendGoReleaseNotesPaths 是 Go 版本涵蓋的路徑：Go 程式、AI 解析器模板與它的正式參數檔。
var backendGoReleaseNotesPaths = []string{"apps/backend-go", backendGoTemplate, backendGoParameterFile}

// backendGoSkipNoticePaths 是版號已發布而略過時，notice 要逐一註明有沒有變更的路徑：Go 程式、AI 解析器模板與它的正式參數檔，
// 也就是 Go 版本涵蓋的全部路徑 (和 backendGoReleaseNotesPaths 相同)。
// 這三個路徑的變更如果沒有 bump 版號，不會自動部署，所以要在略過的說明裡提醒。
var backendGoSkipNoticePaths = []string{backendGoBuildContext, backendGoTemplate, backendGoParameterFile}

// backendGoImageSourcePaths 是 Backend Go CD 呼叫端傳入的 image_source_paths (design 的表格)，順序固定：
// Dockerfile 以 COPY . . 複製整個 apps/backend-go 後 go build，所以整個資料夾都算映像來源，
// 但測試檔 (*_test.go)、testdata 資料夾與文件 (*.md) 不會進到執行檔，以排除行 (:(exclude) 前綴) 去掉，只改它們不算改到部署內容。
// 日後改 Dockerfile 的複製方式時，這份清單要一起改。
var backendGoImageSourcePaths = []string{
	// 整個 Go 程式的資料夾 (含 Dockerfile、go.mod、go.sum 與 VERSION)
	"apps/backend-go",
	// Go 的測試檔：只在測試時使用，不會進到執行檔
	":(exclude)apps/backend-go/*_test.go",
	// 測試用的資料
	":(exclude)apps/backend-go/testdata",
	// 文件
	":(exclude)apps/backend-go/*.md",
}

// backendGoDeployContentPaths 是 Backend Go CD 的部署內容 (design 的表格)，也就是驗證輸入的步驟輸出的 deploy_content_paths：
// 先是 prod-ai-parser stack 的模板與正式參數檔，再接 backendGoImageSourcePaths。
var backendGoDeployContentPaths = slices.Concat([]string{backendGoTemplate, backendGoParameterFile}, backendGoImageSourcePaths)

// backendGoVersionPattern 比對三段的 semver 版號 (X.Y.Z)，和 reusable workflow 檢查版號的格式相同。
var backendGoVersionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// backendGoArchitectures 是映像的平台 (docker build 的 --platform) 對應 Lambda 函式的架構 (Architectures)。
var backendGoArchitectures = map[string]string{
	"linux/amd64": "x86_64",
	"linux/arm64": "arm64",
}

// loadBackendGoCaller 載入 Backend Go CD 的呼叫端 workflow (backend-go-cd.yml)。
func loadBackendGoCaller(t *testing.T) *contract.Workflow {
	t.Helper()
	return loadWorkflowFile(t, backendGoCDFile)
}

// backendGoCallerInputs 回傳 Backend Go CD 呼叫端傳給 reusable workflow 的輸入 (名稱 -> 值)。
func backendGoCallerInputs(t *testing.T) map[string]string {
	t.Helper()
	job := mustJob(t, loadBackendGoCaller(t), backendGoCDCallJob)
	withNode, _ := contract.Lookup(job, "with")
	return stringMap(t, withNode, "job "+backendGoCDCallJob+" 的 with")
}

// requirePathsExist 確認每個路徑 (以 repo 根目錄起算，檔案或資料夾都可以) 都存在；what 只用在失敗訊息。
func requirePathsExist(t *testing.T, what string, paths []string) {
	t.Helper()
	for _, path := range paths {
		fullPath, err := contract.RepoPath(path)
		if err != nil {
			t.Fatalf("找不到 repo 根目錄：%v", err)
		}
		if _, err := os.Stat(fullPath); err != nil {
			t.Errorf("%s %s 不存在：%v", what, path, err)
		}
	}
}

// spectra-scenario: backend-ai-photo-parser / Release a new Go version
// spectra-scenario: backend-ai-photo-parser / Skip an unchanged Go version
// TestBackendGoCDTriggerAndWorkflowSettings 確認 Backend Go CD 的呼叫端只由 Backend Go CI 完成後觸發 (workflow_run，不是 Backend CI)，
// 只看 main 分支、只在 completed 時觸發；workflow 層級不授予任何權限 (permissions: {})，
// concurrency 設在 workflow 層級而且不取消進行中的 run，並且只有呼叫 reusable workflow 的一個 job
// (任何新增的 job 都要補上來源條件與測試)。
func TestBackendGoCDTriggerAndWorkflowSettings(t *testing.T) {
	workflow := loadBackendGoCaller(t)
	goCI := loadWorkflowFile(t, backendGoCIFile)
	goCIName, ok := textAt(goCI.Document, "name")
	if !ok {
		t.Fatalf("%s 沒有 name，Backend Go CD 無法對照觸發來源", backendGoCIFile)
	}
	pythonCIName, _ := textAt(loadWorkflowFile(t, backendCIFile).Document, "name")
	if goCIName == pythonCIName {
		t.Errorf("Backend Go CI 與 Backend CI 的 name 都是 %q：Backend Go CD 會分不清觸發來源", goCIName)
	}
	if name, _ := textAt(workflow.Document, "name"); name != backendGoCDName {
		t.Errorf("Backend Go CD 的 name 必須是 %q，實際是 %q", backendGoCDName, name)
	}

	triggers, ok := workflow.Triggers()
	if !ok {
		t.Fatalf("%s 沒有 on 觸發設定", backendGoCDFile)
	}
	if keys := mappingKeys(triggers); !slices.Equal(keys, []string{"workflow_run"}) {
		t.Errorf("Backend Go CD 只能由 workflow_run 觸發，實際的觸發事件是 %q", keys)
	}
	workflowsNode, _ := contract.Lookup(triggers, "workflow_run", "workflows")
	if got := stringList(t, workflowsNode, "on.workflow_run.workflows"); !slices.Equal(got, []string{goCIName}) {
		t.Errorf("Backend Go CD 必須只由 %q 觸發，實際是 %q", goCIName, got)
	}
	typesNode, _ := contract.Lookup(triggers, "workflow_run", "types")
	if got := stringList(t, typesNode, "on.workflow_run.types"); !slices.Equal(got, []string{"completed"}) {
		t.Errorf("on.workflow_run.types 必須是 [completed]，實際是 %q", got)
	}
	branchesNode, _ := contract.Lookup(triggers, "workflow_run", "branches")
	if got := stringList(t, branchesNode, "on.workflow_run.branches"); !slices.Equal(got, []string{"main"}) {
		t.Errorf("on.workflow_run.branches 必須是 [main]，實際是 %q", got)
	}

	grants, present := permissionsOf(t, workflow.Document, backendGoCDFile)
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
	if !slices.Equal(names, []string{backendGoCDCallJob}) {
		t.Errorf("Backend Go CD 呼叫端的 job 必須只有 %q (呼叫 reusable workflow)，實際是 %q", backendGoCDCallJob, names)
	}
	for _, name := range names {
		if _, has := contract.Lookup(mustJob(t, workflow, name), "concurrency"); has {
			t.Errorf("job %s 不能有自己的 concurrency：序列化要以整個 run 為單位，設在 workflow 層級", name)
		}
	}
}

// TestBackendGoCDCallsReusableWorkflow 確認呼叫端的 job 以 ./.github/workflows/deploy-component.yml 呼叫 reusable workflow，
// 而且只是呼叫 (沒有 runs-on、steps 與 environment)；傳入的輸入都是 reusable workflow 宣告過的，必填的輸入都有傳；
// secret 以指名的方式逐一傳入 (不是 inherit)，鍵剛好是 AWS_ACCOUNT_ID 加 release 用的四個 LKAI_* 金鑰，每個都是同名的 ${{ secrets.<名稱> }}
// (帳號 ID 只存在 production environment，仍須由呼叫端傳入，沒傳時被呼叫的 workflow 讀到的是空字串；
// 宣告 environment: production 的 deploy job 拿到的是 environment 的值)，呼叫端也不讀取任何 variable。
func TestBackendGoCDCallsReusableWorkflow(t *testing.T) {
	caller := loadBackendGoCaller(t)
	reusable, _ := loadBackendCD(t)
	requireReusableCall(t, caller, backendGoCDCallJob, backendDeployWorkflowFile, reusable)
	requireCallerPassesSecrets(t, caller, backendGoCDCallJob)

	callerTexts := allTexts(caller.Document)
	if names := referencedNames(varReference, callerTexts); len(names) != 0 {
		t.Errorf("呼叫端不能讀取 variable (呼叫的 job 沒有 environment，讀不到 environment 的變數)，實際讀取了 %q", names)
	}
}

// spectra-scenario: backend-ai-photo-parser / Release a new Go version
// TestBackendGoCDCallerPassesGoInputs 確認呼叫端傳給 reusable workflow 的 Go 元件輸入：
// 元件名稱 Backend Go (Release 標題是 Backend Go v<版號>)、版號檔 apps/backend-go/VERSION 以純文字方式讀取、tag 前綴 backend-go-v、
// Dockerfile 與建置目錄在 apps/backend-go、正式 Go ECR repository、區域、版號已發布時略過 (不是失敗)，
// 只更新 prod-ai-parser 一個 stack (AI 解析器模板與正式參數檔，接收 GoImageUri)，
// Release Notes 涵蓋 Go 程式、AI 解析器模板與它的正式參數檔；而且這些檔案與路徑都真的存在。
func TestBackendGoCDCallerPassesGoInputs(t *testing.T) {
	inputs := backendGoCallerInputs(t)

	want := map[string]string{
		"component_name":  backendGoComponentName,
		"version_file":    backendGoVersionFile,
		"version_format":  backendGoVersionFormat,
		"tag_prefix":      backendGoTagPrefix,
		"dockerfile_path": backendGoDockerfile,
		"build_context":   backendGoBuildContext,
		"ecr_repository":  backendGoRepositoryName,
		"aws_region":      backendRegion,
		"on_tag_exists":   "skip",
	}
	for _, name := range slices.Sorted(maps.Keys(want)) {
		if got := inputs[name]; got != want[name] {
			t.Errorf("呼叫端傳入的輸入 %s 必須是 %q，實際是 %q", name, want[name], got)
		}
	}

	stacks, problems := parseStackLines(inputs["stacks"])
	for _, problem := range problems {
		t.Errorf("呼叫端傳入的 stacks 不符規定：%s", problem)
	}
	if !slices.Equal(stacks, backendGoProductionStacks) {
		t.Errorf("呼叫端必須只更新 %v (AI 解析器模板、正式參數檔與 GoImageUri)，實際傳入的是 %v", backendGoProductionStacks, stacks)
	}

	notes := inputLines(inputs["release_notes_paths"])
	if !slices.Equal(slices.Sorted(slices.Values(notes)), slices.Sorted(slices.Values(backendGoReleaseNotesPaths))) {
		t.Errorf("Release Notes 的路徑必須是 %q (Go 程式、AI 解析器模板與它的正式參數檔)，實際是 %q", backendGoReleaseNotesPaths, notes)
	}

	requirePathsExist(t, "呼叫端傳入的路徑", []string{want["version_file"], want["dockerfile_path"], want["build_context"]})
	requirePathsExist(t, "Release Notes 的路徑", notes)
}

// TestBackendGoCDCallerPassesImageSourcePaths 確認 Backend Go CD 呼叫端傳入的 image_source_paths 依序剛好是 backendGoImageSourcePaths (design 的表格)：
// 整個 apps/backend-go，再以三個排除行去掉測試檔 (*_test.go)、testdata 資料夾與文件 (*.md)，也就是不會進到執行檔的檔案；
// 每一行都在建置目錄 apps/backend-go 底下，沒有萬用字元的路徑真的存在 (規則見 requireImageSourcePaths)。
// 日後改 Dockerfile 的複製方式 (目前是 COPY . .) 時，這份清單要一起改，否則部署內容的比對會誤報或漏報。
func TestBackendGoCDCallerPassesImageSourcePaths(t *testing.T) {
	requireImageSourcePaths(t, "Backend Go CD", backendGoCallerInputs(t), backendGoImageSourcePaths)
}

// spectra-scenario: delivery-pipelines / Release a platform version
// TestBackendCDCallersPassSameRegion 確認 Backend CD、Backend Go CD 與 Platform CD 三個呼叫端傳入的 aws_region 非空而且相同。
// 區域不是機密，但 AWS_REGION 只是 production environment 的變數，呼叫的 job 沒有 environment 讀不到它，
// 所以三個呼叫端 (backend-cd.yml、backend-go-cd.yml、platform-cd.yml) 各自直接寫出區域，沒有單一來源。
// 這個測試就是讓三處不會悄悄分岔：只改了其中一個，另一條發版線就會把正式環境部署到不同的區域，這裡要失敗。
// 任何一個沒傳或是空字串也算失敗，避免「全部都是空的」被誤判成相同。
func TestBackendCDCallersPassSameRegion(t *testing.T) {
	// regions 是三個呼叫端傳入的 aws_region，依序是 Backend CD、Backend Go CD、Platform CD。
	regions := []struct {
		// name 是呼叫端的名稱，只用在失敗訊息。
		name string
		// region 是那個呼叫端傳入的 aws_region。
		region string
	}{
		{"Backend CD", backendCallerInputs(t)["aws_region"]},
		{"Backend Go CD", backendGoCallerInputs(t)["aws_region"]},
		{"Platform CD", platformCallerInputs(t)["aws_region"]},
	}
	for _, entry := range regions {
		if entry.region == "" {
			t.Fatalf("三個呼叫端都必須傳入 aws_region，實際 %s 沒有傳入或是空字串 (三個的值：%v)", entry.name, regions)
		}
	}
	for _, entry := range regions[1:] {
		if entry.region != regions[0].region {
			t.Errorf("三個呼叫端傳入的 aws_region 必須相同：%s 是 %q，%s 是 %q (三個的值：%v)。區域改了要三個 workflow 一起改", regions[0].name, regions[0].region, entry.name, entry.region, regions)
		}
	}
}

// TestBackendGoVersionFile 確認 Go 的版號檔 apps/backend-go/VERSION 是純文字：只有一行，是 X.Y.Z 三段版號，結尾有換行。
// reusable workflow 以 plain-text 的方式讀它的第一行，格式不符時 CD 在建置之前就失敗。
func TestBackendGoVersionFile(t *testing.T) {
	path, err := contract.RepoPath(backendGoVersionFile)
	if err != nil {
		t.Fatalf("找不到版號檔的位置：%v", err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("讀取版號檔 %s 失敗：%v", backendGoVersionFile, err)
	}
	text := string(content)
	version, hasNewline := strings.CutSuffix(text, "\n")
	if !hasNewline {
		t.Errorf("版號檔 %s 的結尾必須有換行，實際的內容是 %q", backendGoVersionFile, text)
	}
	if strings.Contains(version, "\n") {
		t.Errorf("版號檔 %s 只能有一行 (第一行就是版號)，實際的內容是 %q", backendGoVersionFile, text)
	}
	if !backendGoVersionPattern.MatchString(version) {
		t.Errorf("版號檔 %s 的版號必須是 X.Y.Z 三段版號，實際是 %q", backendGoVersionFile, version)
	}
}

// TestBackendGoCDComparesVersionWithMain 確認 Backend Go CD 同樣要求被部署 commit 的 Go 版號等於 origin/main 宣告的版號：
// 呼叫端以 plain-text 讀 apps/backend-go/VERSION，reusable workflow 的 build 與 deploy 兩個 job 都比對 origin/main 的版號，
// 不相等就失敗 (比對的細節由 TestBackendCDRejectsVersionNotDeclaredOnMain 檢查，這裡確認 Go 的讀取方式也被涵蓋)；
// 版號步驟先判斷 tag 是否已存在 (git rev-parse --verify，skip 模式下已存在就設定 SKIP=true)，之後才讀出 main 的版號並比對：
// tag 已存在而略過時不會部署任何東西，所以不比對版號 (先比對會讓沒有 bump 版號的 commit 在 main 剛好有人 bump 時白白失敗，
// 而且看不到略過的 notice)；沒有略過 (要部署) 時比對仍然在任何建置、推送之前，版號不等於 main 宣告的版號時失敗。
// (比對只在沒有略過時執行的結構，由 TestBackendGoCDSkipsPublishedVersion 檢查；fail 模式下 tag 已存在時失敗，
// 由 TestDeployComponentWorkflowFailsWhenReleaseTagExistsInFailMode 檢查，兩項檢查的先後不影響 fail 模式的結果。)
func TestBackendGoCDComparesVersionWithMain(t *testing.T) {
	inputs := backendGoCallerInputs(t)
	if inputs["version_format"] != backendGoVersionFormat || inputs["version_file"] != backendGoVersionFile {
		t.Fatalf("呼叫端必須以 %s 的方式讀取 %s，實際是 %q 與 %q", backendGoVersionFormat, backendGoVersionFile, inputs["version_format"], inputs["version_file"])
	}

	_, steps := loadBackendCD(t)
	for _, jobName := range []string{"build", "deploy"} {
		t.Run(jobName, func(t *testing.T) {
			guard := mainVersionGuard(t, jobName, steps[jobName])
			requireVersionMismatchFails(t, jobName, guard)
		})
	}

	// 版號步驟裡的先後順序：同步 tag、檢查 tag 是否已存在、skip 模式下設定 SKIP=true、讀出 main 的版號、比對
	version := mustStepByID(t, steps["build"], "build", "version")
	fetchIndex := commandIndex(version.Run, "git", "fetch", "--tags")
	checkIndex := commandIndex(version.Run, "git", "rev-parse", "--verify")
	skipIndex := commandIndex(version.Run, "SKIP=true")
	showIndex := commandIndex(version.Run, "git", "show", backendMainVersionRef)
	mismatchIndex := commandIndex(version.Run, "[", "$VERSION", "!=", "$MAIN_VERSION", "]")
	if fetchIndex < 0 || checkIndex < 0 || skipIndex < 0 || showIndex < 0 || mismatchIndex < 0 ||
		fetchIndex > checkIndex || checkIndex > skipIndex || skipIndex > showIndex || showIndex > mismatchIndex {
		t.Errorf("版號步驟必須先同步 tag (git fetch --tags 位置 %d)，檢查 tag 是否已存在 (git rev-parse --verify 位置 %d)，skip 模式下已存在就設定 SKIP=true (位置 %d)，之後才讀出 main 的版號 (git show 位置 %d) 並比對 (位置 %d)：略過時不會部署，不能先比對版號而讓它在略過之前失敗",
			fetchIndex, checkIndex, skipIndex, showIndex, mismatchIndex)
	}

	// 沒有略過 (要部署) 時，比對仍在任何建置、推送之前：build job 的版號步驟排在建置、儲存與上傳映像的步驟之前，
	// deploy job 重新比對的步驟排在推送映像之前 (再配合 deploy 的比對在取得 AWS 憑證之前，失敗時不推送映像也不更新 stack)
	for _, step := range steps["build"] {
		isImageStep := len(findCommands(step.Run, "docker", "build")) > 0 ||
			len(findCommands(step.Run, "docker", "save")) > 0 ||
			strings.HasPrefix(step.Uses, "actions/upload-artifact@")
		if isImageStep && version.Index >= step.Index {
			t.Errorf("build job 的版號步驟 (第 %d 個) 必須在建置與儲存、上傳映像的步驟 %q (第 %d 個) 之前：比對失敗時不能先建置映像", version.Index+1, step.Name, step.Index+1)
		}
	}
	deployGuard := mainVersionGuard(t, "deploy", steps["deploy"])
	push, ok := findStep(steps["deploy"], func(step stepView) bool {
		return len(findCommands(step.Run, "docker", "push")) > 0
	})
	if !ok || deployGuard.Index >= push.Index {
		t.Errorf("deploy job 重新比對 main 版號的步驟 (第 %d 個) 必須在推送映像的步驟 (第 %d 個) 之前", deployGuard.Index+1, push.Index+1)
	}
}

// requireMainComparisonOnlyWhenNotSkipping 確認版號步驟裡「讀出並比對 origin/main 的版號」只在沒有略過 (SKIP 是 false) 時執行：
// 先檢查 tag 是否已存在 (git rev-parse --verify)，skip 模式下已存在就設定 SKIP=true，
// 再進入 if [ "$SKIP" = "false" ] 區塊；讀出 main 版號 (git show) 與比對 $VERSION 和 $MAIN_VERSION 兩個動作都在這個區塊裡面，
// 所以 SKIP=true (tag 已存在而略過) 時不會比對，也就不會在略過不會部署任何東西的情況下失敗。
// 以逐行掃描判斷：註解行與空白行不算，區塊的結尾是往後第一個縮排和 if 那一行相同的 fi。
func requireMainComparisonOnlyWhenNotSkipping(t *testing.T, version stepView) {
	t.Helper()
	lines := strings.Split(version.Run, "\n")
	// checkLine 是檢查 tag 是否已存在的那一行 (git rev-parse 檢查 refs/tags/)，-1 代表找不到
	checkLine := -1
	// skipTrueLine 是設定 SKIP=true 的那一行，-1 代表找不到
	skipTrueLine := -1
	// guardLine 是 if [ "$SKIP" = "false" ] 那一行，也就是「沒有略過才比對」的區塊起點，-1 代表找不到
	guardLine := -1
	// showLine 是以 git show 讀出 main 版號的那一行，-1 代表找不到
	showLine := -1
	// compareLine 是比對 "$VERSION" != "$MAIN_VERSION" 的那一行，-1 代表找不到
	compareLine := -1
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		switch {
		case checkLine < 0 && strings.Contains(trimmed, "git rev-parse") && strings.Contains(trimmed, "refs/tags/"):
			checkLine = i
		case skipTrueLine < 0 && trimmed == "SKIP=true":
			skipTrueLine = i
		case guardLine < 0 && strings.HasPrefix(trimmed, `if [ "$SKIP" = "false" ]`):
			guardLine = i
		case showLine < 0 && strings.Contains(trimmed, "git show") && strings.Contains(trimmed, backendMainVersionRef):
			showLine = i
		case compareLine < 0 && strings.Contains(trimmed, `"$VERSION" != "$MAIN_VERSION"`):
			compareLine = i
		}
	}
	if checkLine < 0 || skipTrueLine < 0 || guardLine < 0 || showLine < 0 || compareLine < 0 {
		t.Fatalf("版號步驟必須有檢查 tag (行 %d)、skip 模式下的 SKIP=true (行 %d)、if [ \"$SKIP\" = \"false\" ] 區塊 (行 %d)、讀出 main 版號的 git show (行 %d) 與版號比對 (行 %d)；-1 代表找不到",
			checkLine, skipTrueLine, guardLine, showLine, compareLine)
	}
	if checkLine > skipTrueLine || skipTrueLine > guardLine {
		t.Errorf("版號步驟必須先檢查 tag (行 %d)，再依 tag 設定 SKIP=true (行 %d)，之後才進入「沒有略過才比對」的區塊 (行 %d)", checkLine, skipTrueLine, guardLine)
	}

	// 區塊的結尾：往後第一個縮排和 if 那一行相同的 fi
	guardText := lines[guardLine]
	indent := guardText[:len(guardText)-len(strings.TrimLeft(guardText, " \t"))]
	endLine := -1
	for i := guardLine + 1; i < len(lines); i++ {
		if strings.TrimRight(lines[i], " \t\r") == indent+"fi" {
			endLine = i
			break
		}
	}
	if endLine < 0 {
		t.Fatalf("版號步驟的 if [ \"$SKIP\" = \"false\" ] 區塊 (行 %d) 找不到結尾的 fi", guardLine)
	}
	if showLine <= guardLine || showLine >= endLine {
		t.Errorf("讀出 main 版號的 git show (行 %d) 必須在 SKIP 是 false 的區塊裡 (行 %d 到 %d)：略過時不需要讀 main 的版號", showLine, guardLine, endLine)
	}
	if compareLine <= guardLine || compareLine >= endLine {
		t.Errorf("版號比對 (行 %d) 必須在 SKIP 是 false 的區塊裡 (行 %d 到 %d)：tag 已存在而略過時不能因為版號不是 main 宣告的版號而失敗", compareLine, guardLine, endLine)
	}
}

// TestBackendGoCDConcurrencyGroupIsIndependent 確認呼叫端 workflow 層級的 concurrency.group 把不合格的 run 放進各自獨立的 group
// (原因與 Backend CD 相同，見 TestBackendCDConcurrencyGroupSeparatesSkippedRuns)：
// 合格的 run 用字面值 backend-go-cd，不合格的 run 用帶 github.run_id 的 format(...) 各自一組；
// group 裡的來源條件必須和呼叫端 job 的 if，以及 reusable workflow 三個 job 的 if 是同一組 (順序可以不同，deploy 多出的略過條件不算)；
// 而且 group 和 Backend CD 的 backend-cd 不同，兩條發版線各自序列化，不互相等待。
func TestBackendGoCDConcurrencyGroupIsIndependent(t *testing.T) {
	caller := loadBackendGoCaller(t)
	reusable, _ := loadBackendCD(t)
	group, ok := textAt(caller.Document, "concurrency", "group")
	if !ok {
		t.Fatalf("workflow 層級必須有 concurrency.group")
	}

	for _, problem := range cdGroupProblems(group, backendGoCDQualifiedGroup, mainPushSourceClauses) {
		t.Errorf("%s", problem)
	}

	pythonGroup, _ := textAt(loadBackendCaller(t).Document, "concurrency", "group")
	if strings.Contains(group, backendCDQualifiedGroup) {
		t.Errorf("Backend Go CD 的 concurrency.group 不能使用 Backend CD 的 group %s，實際是 %q", backendCDQualifiedGroup, group)
	}
	if strings.Contains(pythonGroup, backendGoCDQualifiedGroup) {
		t.Errorf("Backend CD 的 concurrency.group 不能使用 Backend Go CD 的 group %s，實際是 %q", backendGoCDQualifiedGroup, pythonGroup)
	}

	// 和每個 job 的 if 比對：group 的條件改了、job 的 if 沒跟著改 (或相反)，合格與不合格的判斷就會不一致
	clauses, _ := cdGroupClauses(group, backendGoCDQualifiedGroup)
	if clauses == nil {
		return
	}
	targets := []struct {
		// workflow 是 job 所在的 workflow。
		workflow *contract.Workflow
		// jobName 是 job 的名稱。
		jobName string
	}{
		{caller, backendGoCDCallJob},
		{reusable, "build"},
		{reusable, "deploy"},
		{reusable, "release"},
	}
	for _, target := range targets {
		expression, has := textAt(mustJob(t, target.workflow, target.jobName), "if")
		if !has {
			t.Errorf("%s 的 job %s 沒有 if 條件，無法和 concurrency.group 的來源條件比對", target.workflow.Path, target.jobName)
			continue
		}
		jobClauses := sourceClauses(expression)
		if !slices.Equal(slices.Sorted(slices.Values(clauses)), slices.Sorted(slices.Values(jobClauses))) {
			t.Errorf("concurrency.group 的來源條件 %q 必須和 %s 的 job %s 的 if 條件 %q 是同一組 (順序不拘)", clauses, target.workflow.Path, target.jobName, jobClauses)
		}
	}
}

// TestBackendGoCDGroupProblems 確認 Backend Go CD 的 concurrency.group 運算式的比對規則 (規則由 Backend CD 共用，只差合格的 group 名稱)：
// 合格時用字面值 backend-go-cd、不合格時用帶 github.run_id 的 format(...) 才通過；
// 合格時誤用 Backend CD 的 backend-cd (兩條發版線會共用同一個 group)、不合格時也用 backend-go-cd，或固定字串都不通過。
func TestBackendGoCDGroupProblems(t *testing.T) {
	conditions := strings.Join(mainPushSourceClauses, " && ")
	const skipped = "format('backend-go-cd-skipped-{0}', github.run_id)"

	cases := []backendCDGroupCase{
		{"Go 專屬的 group", "${{ (" + conditions + ") && 'backend-go-cd' || " + skipped + " }}", true},
		{"誤用 Backend CD 的 group", "${{ (" + conditions + ") && 'backend-cd' || " + skipped + " }}", false},
		{"不合格時也用 backend-go-cd", "${{ (" + conditions + ") && 'backend-go-cd' || 'backend-go-cd' }}", false},
		{"不合格時沒有 run_id", "${{ (" + conditions + ") && 'backend-go-cd' || format('backend-go-cd-skipped-{0}', github.run_number) }}", false},
		{"固定字串", "backend-go-cd", false},
	}
	for _, c := range cases {
		problems := cdGroupProblems(c.expression, backendGoCDQualifiedGroup, mainPushSourceClauses)
		if c.wantValid && len(problems) != 0 {
			t.Errorf("案例「%s」應該完全符合規定，但有問題：%q", c.name, problems)
		}
		if !c.wantValid && len(problems) == 0 {
			t.Errorf("案例「%s」不符合規定，卻沒有被判定失敗：%q", c.name, c.expression)
		}
	}
}

// TestBackendGoCDOnlyRunsForMainPushes 確認呼叫端的 job 帶四個來源條件 (CI 成功、push 觸發、來自本 repo、分支是 main)：
// reusable workflow 三個 job 的來源條件與 checkout 後確認位於 origin/main，由 TestBackendCDOnlyRunsForMainPushes 檢查。
func TestBackendGoCDOnlyRunsForMainPushes(t *testing.T) {
	requireMainPushConditions(t, loadBackendGoCaller(t), backendGoCDCallJob)
}

// TestBackendGoCDGrantsReusableJobPermissions 確認呼叫端 job 授予的權限，正好是被呼叫的 reusable workflow 三個 job 的最大權限：
// 權限只能沿呼叫鏈維持或縮小，少了會讓被呼叫的 job 無法啟動，多了就是多授權；各 job 的權限分配由 TestBackendCDSplitsPermissionsByJob 檢查。
func TestBackendGoCDGrantsReusableJobPermissions(t *testing.T) {
	reusable, _ := loadBackendCD(t)
	// union 是三個 job 權限的最大值 (同一個權限有 write 就取 write)
	union := map[string]string{}
	for _, jobName := range backendCDJobs {
		grants, _ := permissionsOf(t, mustJob(t, reusable, jobName), jobName)
		for name, level := range grants {
			if level == "write" || union[name] == "" {
				union[name] = level
			}
		}
	}

	callerGrants, present := permissionsOf(t, mustJob(t, loadBackendGoCaller(t), backendGoCDCallJob), backendGoCDCallJob)
	if !present || !maps.Equal(callerGrants, union) {
		t.Errorf("呼叫端 job 的 permissions 必須正好是被呼叫的三個 job 的最大權限 %v，實際是 %v (有寫 permissions：%v)", union, callerGrants, present)
	}
}

// spectra-scenario: backend-ai-photo-parser / Release a new Go version
// TestBackendGoCDRepositoryMatchesAccountTemplate 確認呼叫端傳入的 ecr_repository，
// 就是帳戶基礎 stack 的參數檔裡正式 Go repository 的名稱 (ProdGoEcrRepositoryName)：改名時 workflow 會跟著失敗，而不是到推送映像時才發現；
// 這個名稱和 Python 的正式 repository、兩個測試 repository 都不同 (Go 與 Python 的映像不共用 repository)。
func TestBackendGoCDRepositoryMatchesAccountTemplate(t *testing.T) {
	parametersPath, err := contract.RepoPath("infra", "params", "naver-account-bootstrap.json")
	if err != nil {
		t.Fatalf("找不到帳戶基礎模板的參數檔：%v", err)
	}
	parameters, err := contract.LoadParameterFile(parametersPath)
	if err != nil {
		t.Fatalf("讀取帳戶基礎模板的參數檔失敗：%v", err)
	}

	if got := parameters[backendGoAccountRepositoryParameter]; got != backendGoRepositoryName {
		t.Errorf("帳戶基礎模板的正式 Go ECR repository 是 %q，workflow 使用的是 %q", got, backendGoRepositoryName)
	}
	if got := backendGoCallerInputs(t)["ecr_repository"]; got != backendGoRepositoryName {
		t.Errorf("呼叫端傳入的 ecr_repository 必須是正式 Go ECR repository %q，實際是 %q", backendGoRepositoryName, got)
	}
	for _, other := range []string{"ProdEcrRepositoryName", "TestGoEcrRepositoryName", "TestPythonEcrRepositoryName"} {
		if parameters[other] == backendGoRepositoryName {
			t.Errorf("正式 Go ECR repository %q 不能和帳戶基礎參數檔的 %s 是同一個", backendGoRepositoryName, other)
		}
	}
}

// spectra-scenario: backend-ai-photo-parser / Release a new Go version
// TestBackendGoCDParameterFileKeepsProtectedValue 確認 Backend Go CD 傳入的正式參數檔和 AI 解析器模板對得上，
// 而且 Anthropic secret 的 ARN (AnthropicSecretArn，受保護值) 每次更新都沿用 stack 上的現值：
// 參數檔存在、是正式環境 (Environment 是 prod)、每個參數都是模板宣告過的參數；
// 映像參數 GoImageUri 與 AnthropicSecretArn 都不在參數檔裡 (映像位置每次部署才知道，ARN 含帳號 ID 不能進 repo)；
// 模板宣告了 GoImageUri，也宣告了沒有預設值的 AnthropicSecretArn (沒有預設值，第一次建立 stack 時沒給就會失敗，不會默默用別的值)；
// 呼叫端與 reusable workflow 都不傳入 AnthropicSecretArn，而且 reusable workflow 只以 repo 的參數檔加映像參數更新 stack：
// aws cloudformation deploy 的 --parameter-overrides 沒有列出的模板參數會以 UsePreviousValue 沿用前值，
// 所以只要這幾項成立，每次更新 prod-ai-parser 時 AnthropicSecretArn 都不會被改成預設值或空值。
func TestBackendGoCDParameterFileKeepsProtectedValue(t *testing.T) {
	stack := backendGoProductionStacks[0]
	parametersPath, err := contract.RepoPath(stack.ParameterFile)
	if err != nil {
		t.Fatalf("找不到參數檔 %s：%v", stack.ParameterFile, err)
	}
	parameters, err := contract.LoadParameterFile(parametersPath)
	if err != nil {
		t.Fatalf("讀取參數檔 %s 失敗：%v", stack.ParameterFile, err)
	}
	templatePath, err := contract.RepoPath(stack.Template)
	if err != nil {
		t.Fatalf("找不到模板 %s：%v", stack.Template, err)
	}
	template, err := contract.LoadTemplate(templatePath)
	if err != nil {
		t.Fatalf("載入模板 %s 失敗：%v", stack.Template, err)
	}

	if parameters["Environment"] != "prod" {
		t.Errorf("%s 的 Environment 必須是 prod，實際是 %q：Backend Go CD 不能把測試環境的參數檔傳給正式 stack", stack.ParameterFile, parameters["Environment"])
	}
	for _, name := range slices.Sorted(maps.Keys(parameters)) {
		if _, declared := template.Parameters[name]; !declared {
			t.Errorf("參數檔 %s 的參數 %s 沒有在模板 %s 宣告，CloudFormation 會拒絕這次部署", stack.ParameterFile, name, stack.Template)
		}
	}
	for _, name := range []string{backendGoImageParameter, backendGoSecretParameter} {
		if _, inFile := parameters[name]; inFile {
			t.Errorf("參數檔 %s 不能含有 %s：映像位置由 workflow 在部署時傳入，secret 的 ARN 含帳號 ID 且沿用 stack 上的現值", stack.ParameterFile, name)
		}
	}
	if _, declared := template.Parameters[backendGoImageParameter]; !declared {
		t.Errorf("模板 %s 必須宣告接收 Go 映像位置的參數 %s", stack.Template, backendGoImageParameter)
	}
	secret, declared := template.Parameters[backendGoSecretParameter]
	if !declared {
		t.Errorf("模板 %s 必須宣告 %s：函式要從這個 secret 讀取金鑰", stack.Template, backendGoSecretParameter)
	} else if secret.Default != nil {
		t.Errorf("模板 %s 的 %s 不能有預設值：第一次建立 stack 時沒給值要失敗，而不是默默使用預設值", stack.Template, backendGoSecretParameter)
	}

	// 呼叫端與 reusable workflow 都不傳入 AnthropicSecretArn
	reusable, steps := loadBackendCD(t)
	for _, workflow := range []*contract.Workflow{loadBackendGoCaller(t), reusable} {
		for _, text := range allTexts(workflow.Document) {
			if strings.Contains(text, backendGoSecretParameter) {
				t.Errorf("%s 不能傳入 %s：它是受保護值，只在本機第一次建立 stack 時給定，CD 的更新沿用 stack 上的現值 (出現在 %q)", workflow.Path, backendGoSecretParameter, redactDigits(text))
			}
		}
	}

	// reusable workflow 傳給 cloudformation deploy 的參數，只有 repo 的參數檔加上映像參數 (jq 把映像參數補進參數檔的複本)，沒有其他來源
	deploys := cloudFormationDeploys(steps["deploy"])
	if len(deploys) != 1 {
		t.Fatalf("deploy job 必須只有一個 aws cloudformation deploy，實際有 %d 個", len(deploys))
	}
	deploy := deploys[0]
	if values, _ := flagValues(deploy.Tokens, "--parameter-overrides"); len(values) != 1 || !strings.HasPrefix(values[0], "file://") {
		t.Errorf("aws cloudformation deploy 的 --parameter-overrides 必須只傳一個 file:// 參數檔，實際是 %q", values)
	}
	// 沒有映像參數的 stack 直接傳清單裡的參數檔；有映像參數的 stack 傳 jq 產生的複本，jq 只讀清單裡的參數檔 ($PARAMETER_FILE) 一個輸入
	if commandIndex(deploy.Step.Run, "PARAMETERS_PATH=$PARAMETER_FILE") < 0 {
		t.Errorf("沒有映像參數的 stack 必須直接傳入清單裡的參數檔 (PARAMETERS_PATH=\"$PARAMETER_FILE\")")
	}
	jqCommands := findCommands(deploy.Step.Run, "jq")
	if len(jqCommands) != 1 {
		t.Fatalf("更新 stack 的步驟必須剛好有一個 jq 指令 (把映像參數補進參數檔的複本)，實際有 %d 個", len(jqCommands))
	}
	jq := jqCommands[0]
	redirect := slices.Index(jq, ">")
	if len(jq) != 5 || redirect != 3 || jq[2] != "$PARAMETER_FILE" || jq[4] != "$PARAMETERS_PATH" {
		t.Errorf("jq 只能讀取清單裡的參數檔 $PARAMETER_FILE，並以 > 寫到 $PARAMETERS_PATH，不能再併入其他來源的參數，實際的 jq 指令是 %q", jq)
	}
	if slices.Contains(deploy.Tokens, "--use-previous-value") || slices.Contains(deploy.Tokens, "--no-use-previous-value") {
		t.Errorf("aws cloudformation deploy 不能自己指定是否沿用前值：沒有列出的模板參數由 CLI 自動沿用前值")
	}
}

// spectra-scenario: backend-ai-photo-parser / Skip an unchanged Go version
// spectra-scenario: backend-ai-photo-parser / Report unreleased Go source changes
// TestBackendGoCDSkipsPublishedVersion 確認 Backend Go CD 在版號對應的 tag 已存在時略過 (不是失敗)，並註明 Go 程式、AI 解析器模板或正式參數檔有沒有變更：
// 呼叫端傳入 on_tag_exists: skip 與 skip_notice_paths (Go 程式、AI 解析器模板與它的正式參數檔，三者也都在 Release Notes 的路徑內)，
// 這三個路徑的變更都會觸發 Backend Go CI (否則 Backend Go CD 不會執行，也就沒有 notice)；
// reusable workflow 在 skip 時不建置、不上傳映像，deploy 的 if 多一個「skip 不是 true」的條件 (不推送映像、不更新 stack)，
// release 依賴 deploy (也跟著略過)，輸出略過說明的步驟取用呼叫端傳入的路徑 (逐一列出每個路徑的結果，見 TestBackendGoCDReportsEachNoticePath)；
// 版號步驟先判斷 tag 是否已存在，讀出並比對 origin/main 版號的動作只在沒有略過時執行：
// 略過不會部署任何東西，所以不比對版號，沒有 bump 版號的 commit 在 main 剛好有人 bump 時是略過 (有 notice)，不是失敗。
func TestBackendGoCDSkipsPublishedVersion(t *testing.T) {
	inputs := backendGoCallerInputs(t)
	if inputs["on_tag_exists"] != "skip" {
		t.Errorf("呼叫端傳入的 on_tag_exists 必須是 skip (tag 已存在時略過，不是失敗)，實際是 %q", inputs["on_tag_exists"])
	}

	noticePaths := inputLines(inputs["skip_notice_paths"])
	if !slices.Equal(slices.Sorted(slices.Values(noticePaths)), slices.Sorted(slices.Values(backendGoSkipNoticePaths))) {
		t.Errorf("skip_notice_paths 必須是 %q (Go 程式、AI 解析器模板與它的正式參數檔)，實際是 %q", backendGoSkipNoticePaths, noticePaths)
	}
	notes := inputLines(inputs["release_notes_paths"])
	goCI := loadWorkflowFile(t, backendGoCIFile)
	for _, path := range noticePaths {
		if !slices.Contains(notes, path) {
			t.Errorf("略過說明留意的路徑 %s 也必須在 Release Notes 的路徑內 (%q)：部署之後它的變更要進入 Release Notes", path, notes)
		}
		// 路徑是資料夾 (例如 Go 程式 apps/backend-go) 時，改以資料夾底下的一個檔案判斷：Backend Go CI 的觸發樣式是 apps/backend-go/** 這類樣式，
		// 不會直接符合資料夾本身的路徑，但資料夾底下任何檔案的變更都要能觸發
		sample := path
		if fullPath, err := contract.RepoPath(path); err != nil {
			t.Fatalf("找不到 repo 根目錄：%v", err)
		} else if info, err := os.Stat(fullPath); err == nil && info.IsDir() {
			sample = path + "/changed.go"
		}
		if !anyGlobMatches(triggerPaths(t, goCI, "push"), sample) {
			t.Errorf("%s 的變更 (例如 %s) 必須觸發 Backend Go CI (push)：沒有觸發就不會有 Backend Go CD，也就看不到略過說明", path, sample)
		}
	}
	requirePathsExist(t, "略過說明留意的路徑", noticePaths)

	reusable, steps := loadBackendCD(t)
	report := mustStepByName(t, steps["build"], "build", backendReportStepName)
	if report.If != backendSkipReportCondition {
		t.Errorf("輸出略過說明的步驟的 if 必須是 %q，實際是 %q", backendSkipReportCondition, report.If)
	}
	if report.Env["SKIP_NOTICE_PATHS"] != "${{ inputs.skip_notice_paths }}" {
		t.Errorf("輸出略過說明的步驟的 SKIP_NOTICE_PATHS 必須取自輸入 skip_notice_paths，實際是 %q", report.Env["SKIP_NOTICE_PATHS"])
	}
	for _, step := range steps["build"] {
		isImageStep := len(findCommands(step.Run, "docker", "build")) > 0 ||
			len(findCommands(step.Run, "docker", "save")) > 0 ||
			strings.HasPrefix(step.Uses, "actions/upload-artifact@")
		if isImageStep && step.If != backendSkipStepCondition {
			t.Errorf("步驟 %q 的 if 必須是 %q (版號已發布而略過時不建置、不上傳映像)，實際是 %q", step.Name, backendSkipStepCondition, step.If)
		}
	}
	deployExpression, _ := textAt(mustJob(t, reusable, "deploy"), "if")
	if !slices.Contains(conditionClauses(deployExpression), backendSkipClause) {
		t.Errorf("deploy job 的 if 必須含有條件 %q (版號已發布而略過時不推送映像、不更新 stack)，實際是 %q", backendSkipClause, deployExpression)
	}
	if needs := jobNeeds(t, mustJob(t, reusable, "release"), "release"); !slices.Equal(needs, []string{"deploy"}) {
		t.Errorf("release job 必須只依賴 deploy (deploy 略過時 release 跟著略過)，實際是 %q", needs)
	}

	// 固定順序：tag 已存在而略過時不比對 main 的版號。版號步驟先檢查 tag，讀出並比對 main 版號的動作在「SKIP 是 false」的區塊裡；
	// 改回先比對版號，會讓沒有 bump 版號的 commit 在 main 剛好有人 bump 時失敗，而不是略過並輸出 notice
	requireMainComparisonOnlyWhenNotSkipping(t, mustStepByID(t, steps["build"], "build", "version"))
}

// spectra-scenario: backend-ai-photo-parser / Skip an unchanged Go version
// spectra-scenario: backend-ai-photo-parser / Report unreleased Go source changes
// TestBackendGoCDReportsEachNoticePath 確認輸出略過說明的步驟「逐一」檢查並列出每個路徑，而不是把所有路徑合併成一次查詢：
// 合併之後只知道「有變更」，讀的人分不出是 Go 程式、模板還是正式參數檔有變更，Report unreleased Go source changes 與 Skip an unchanged Go version
// 兩個情境要求的說明 (Go 程式變更與模板變更各自被點名) 就做不到。固定的寫法是：
//   - 以 for 迴圈走過 PATHS 陣列，每次一個路徑 (CHECKED_PATH)；
//   - 只有一個 git rev-list --count，而且它在迴圈裡、只帶一個路徑 (不帶整個 PATHS 陣列)；
//   - 沒有變更與有變更兩種輸出的 ::notice:: 都帶著 CHECKED_PATH，說明裡一定看得到是哪個路徑。
func TestBackendGoCDReportsEachNoticePath(t *testing.T) {
	_, steps := loadBackendCD(t)
	report := mustStepByName(t, steps["build"], "build", backendReportStepName)

	loops := findCommands(report.Run, "for")
	wantLoop := []string{"for", "CHECKED_PATH", "in", "${PATHS[@]}"}
	if len(loops) != 1 || !slices.Equal(loops[0], wantLoop) {
		t.Fatalf("輸出略過說明的步驟必須有一個 for 迴圈逐一走過 PATHS 陣列 (%q)，實際的 for 指令是 %q", wantLoop, loops)
	}

	counts := findCommands(report.Run, "git", "rev-list", "--count")
	if len(counts) != 1 {
		t.Fatalf("輸出略過說明的步驟必須剛好有一個 git rev-list --count (放在迴圈裡，每個路徑查一次)，實際有 %d 個", len(counts))
	}
	wantCount := []string{"git", "rev-list", "--count", "${TAG}..HEAD", "--", "${CHECKED_PATH}"}
	if !slices.Equal(counts[0], wantCount) {
		t.Errorf("git rev-list --count 每次只能帶迴圈目前的一個路徑 (%q)，不能把整個 PATHS 陣列一起帶入，實際是 %q", wantCount, counts[0])
	}
	if loopIndex, countIndex := commandIndex(report.Run, "for"), commandIndex(report.Run, "git", "rev-list", "--count"); loopIndex < 0 || countIndex < loopIndex {
		t.Errorf("git rev-list --count 必須在 for 迴圈之內 (for 位置 %d，rev-list 位置 %d)", loopIndex, countIndex)
	}

	// 兩個結果 (沒有變更、有變更) 的 notice 都要帶著迴圈的路徑
	pathNotices := 0
	for _, command := range findCommands(report.Run, "echo") {
		if slices.ContainsFunc(command, func(token string) bool {
			return strings.HasPrefix(token, "::notice::") && strings.Contains(token, "${CHECKED_PATH}")
		}) {
			pathNotices++
		}
	}
	if pathNotices != 2 {
		t.Errorf("沒有變更與有變更兩種結果的 ::notice:: 都必須帶著 ${CHECKED_PATH} (共 2 個 echo)，實際有 %d 個", pathNotices)
	}
}

// spectra-scenario: backend-ai-photo-parser / Skip an unchanged Go version
// spectra-scenario: backend-ai-photo-parser / Report unreleased Go source changes
// spectra-scenario: backend-ai-photo-parser / Release a new Go version
// TestBackendGoCIReachesEveryReleasePath 確認 Backend Go CI 的 push 與 pull_request 都涵蓋 Backend Go CD 關心的每一個路徑：
// Go 程式、版號檔、Dockerfile、AI 解析器模板與它的正式參數檔。
// Backend Go CD 接在 Backend Go CI 之後，這些檔案的變更沒有觸發 CI，就不會有 CD：
// 版號 bump 不會部署，模板或參數檔的變更也看不到略過說明。
// (觸發路徑必須恰好等於哪一份清單，由 TestBackendGoCITriggerPaths 檢查。)
func TestBackendGoCIReachesEveryReleasePath(t *testing.T) {
	goCI := loadWorkflowFile(t, backendGoCIFile)
	samples := []string{
		backendGoVersionFile,
		backendGoDockerfile,
		"apps/backend-go/main.go",
		backendGoTemplate,
		backendGoParameterFile,
	}
	for _, event := range []string{"push", "pull_request"} {
		paths := triggerPaths(t, goCI, event)
		for _, sample := range samples {
			if !anyGlobMatches(paths, sample) {
				t.Errorf("Backend Go CI 的 %s 觸發路徑 %q 必須涵蓋 %s：它的變更要經過 Go 的檢查，也要讓 Backend Go CD 執行", event, paths, sample)
			}
		}
	}
}

// spectra-scenario: backend-ai-photo-parser / Keep Python and Go releases independent
// TestBackendGoCDIsIndependentFromBackendCD 確認 Go 與 Python 兩條發版線的設定互不重疊：
// 元件名稱、版號檔、tag 前綴、Dockerfile 與建置目錄、ECR repository 都不同，tag 前綴與建置目錄也不是另一邊的開頭 (找上一個 tag 與收集 commit 時不會混到對方)；
// 更新的 stack、模板與參數檔沒有交集；Release Notes 的路徑也沒有交集；
// 兩邊的 workflow 各自接在自己的 CI 之後，concurrency 的 group 不同 (見 TestBackendGoCDConcurrencyGroupIsIndependent)。
func TestBackendGoCDIsIndependentFromBackendCD(t *testing.T) {
	goInputs := backendGoCallerInputs(t)
	pythonInputs := backendCallerInputs(t)

	for _, name := range []string{"component_name", "version_file", "tag_prefix", "dockerfile_path", "build_context", "ecr_repository"} {
		if goInputs[name] == pythonInputs[name] {
			t.Errorf("Go 與 Python 的輸入 %s 不能相同，實際都是 %q", name, goInputs[name])
		}
	}
	if strings.HasPrefix(goInputs["tag_prefix"], pythonInputs["tag_prefix"]) || strings.HasPrefix(pythonInputs["tag_prefix"], goInputs["tag_prefix"]) {
		t.Errorf("Go 與 Python 的 tag 前綴 (%q、%q) 不能互為開頭：找上一個 tag 時會混到對方的 tag", goInputs["tag_prefix"], pythonInputs["tag_prefix"])
	}
	if pathContains(goInputs["build_context"], pythonInputs["build_context"]) || pathContains(pythonInputs["build_context"], goInputs["build_context"]) {
		t.Errorf("Go 與 Python 的建置目錄 (%q、%q) 不能互相包含", goInputs["build_context"], pythonInputs["build_context"])
	}

	goStacks, _ := parseStackLines(goInputs["stacks"])
	pythonStacks, _ := parseStackLines(pythonInputs["stacks"])
	for _, goStack := range goStacks {
		for _, pythonStack := range pythonStacks {
			if goStack.Name == pythonStack.Name {
				t.Errorf("Go 與 Python 不能更新同一個 stack：%s", goStack.Name)
			}
			if goStack.Template == pythonStack.Template {
				t.Errorf("Go 與 Python 不能部署同一份模板：%s", goStack.Template)
			}
			if goStack.ParameterFile == pythonStack.ParameterFile {
				t.Errorf("Go 與 Python 不能使用同一個參數檔：%s", goStack.ParameterFile)
			}
			if goStack.GetsImage() && goStack.ImageParameter == pythonStack.ImageParameter {
				t.Errorf("Go 與 Python 的映像參數名稱不能相同：%s", goStack.ImageParameter)
			}
		}
	}

	pythonNotes := inputLines(pythonInputs["release_notes_paths"])
	for _, goPath := range inputLines(goInputs["release_notes_paths"]) {
		for _, pythonPath := range pythonNotes {
			if pathContains(goPath, pythonPath) || pathContains(pythonPath, goPath) {
				t.Errorf("Go 與 Python 的 Release Notes 路徑不能互相包含：%s 與 %s", goPath, pythonPath)
			}
		}
	}

	// 版號與發版範圍互不牽動：Python 的版號與後端程式變更不觸發 Backend Go CI，Go 的版號、程式與 AI 解析器檔案變更不觸發 Backend CI
	goCI := loadWorkflowFile(t, backendGoCIFile)
	pythonCI := loadWorkflowFile(t, backendCIFile)
	goPush := triggerPaths(t, goCI, "push")
	pythonPush := triggerPaths(t, pythonCI, "push")
	for _, sample := range []string{"apps/backend/pyproject.toml", "apps/backend/src/app.py", "infra/params/prod-photo-resources.json", "infra/params/prod-api-gateway.json"} {
		if anyGlobMatches(goPush, sample) {
			t.Errorf("只改 Python 的檔案 %s 不能觸發 Backend Go CI (push)：Python 發版不能重新部署 Go", sample)
		}
	}
	for _, sample := range []string{backendGoVersionFile, backendGoDockerfile, "apps/backend-go/parser.go", backendGoTemplate, backendGoParameterFile} {
		if anyGlobMatches(pythonPush, sample) {
			t.Errorf("只改 Go 的檔案 %s 不能觸發 Backend CI (push)：Go 發版不能牽動 Python 的正式部署", sample)
		}
	}
}

// pathContains 判斷 parent 路徑是否等於 child 或包含 child (以路徑層級比對，apps/backend 不包含 apps/backend-go)。
func pathContains(parent, child string) bool {
	parent = filepath.ToSlash(filepath.Clean(parent))
	child = filepath.ToSlash(filepath.Clean(child))
	return child == parent || strings.HasPrefix(child, parent+"/")
}

// spectra-scenario: backend-ai-photo-parser / Keep Python and Go releases independent
// TestBackendGoCDOnlyUpdatesAiParserStack 確認 Backend Go CD 只更新 AI 解析器的 stack：
// 呼叫端的 stacks 只有 prod-ai-parser，使用 AI 解析器模板，不使用兩份共用模板；
// 呼叫端沒有任何文字提到 photo-resources、api-gateway 或 Python 的映像參數 (Go 發版不能更新正式的 photo resources 與 API Gateway stack)。
// 反方向 (Backend CD 不部署 AI 解析器) 由 TestBackendCDDoesNotDeployAiParser 檢查。
func TestBackendGoCDOnlyUpdatesAiParserStack(t *testing.T) {
	caller := loadBackendGoCaller(t)
	stacks, _ := parseStackLines(backendGoCallerInputs(t)["stacks"])
	if len(stacks) != 1 || stacks[0].Name != backendGoStackName {
		t.Errorf("呼叫端只能更新 %s 一個 stack，實際傳入的是 %v", backendGoStackName, stacks)
	}
	for _, stack := range stacks {
		if slices.Contains(backendSharedTemplates, stack.Template) {
			t.Errorf("Go 發版不能部署共用模板 %s (stack %s)", stack.Template, stack.Name)
		}
		if stack.Template != backendGoTemplate {
			t.Errorf("呼叫端部署的模板必須是 %s，實際是 %s (stack %s)", backendGoTemplate, stack.Template, stack.Name)
		}
	}

	for _, text := range allTexts(caller.Document) {
		lowered := strings.ToLower(text)
		for _, forbidden := range []string{"photo-resources", "api-gateway", strings.ToLower(backendImageParameter)} {
			if strings.Contains(lowered, forbidden) {
				t.Errorf("Backend Go CD 不能提到 %s：Go 發版只更新 AI 解析器的 stack，但出現了 %q", forbidden, redactDigits(text))
			}
		}
	}
}

// spectra-scenario: backend-ai-photo-parser / Do not release Go after a failed stack update
// TestBackendGoCDReleasesOnlyAfterStackUpdate 確認 prod-ai-parser 更新失敗時 (CloudFormation 回滾)，Backend Go CD 失敗而且不建立 tag 與 Release：
// 呼叫端只有呼叫 reusable workflow 的一個 job (沒有另一個 job 可以建立 tag 或 Release)，job 沒有 continue-on-error；
// reusable workflow 的 release job 只依賴 deploy，更新 stack 的步驟以 set -euo pipefail 開頭、帶 --role-arn (正式執行角色)，
// 沒有 continue-on-error 或 || true，建立 tag 與 Release 是 release-component.yml 的 release job 的最後一個步驟
// (各步驟的細節由 TestBackendCDReleasesOnlyAfterDeploy 與 TestBackendCDUpdatesProductionStacksInOrder 檢查)。
// on_tag_exists 是 skip 只影響「tag 已存在」的情況，不會讓 deploy 失敗被略過。
func TestBackendGoCDReleasesOnlyAfterStackUpdate(t *testing.T) {
	caller := loadBackendGoCaller(t)
	names, err := caller.JobNames()
	if err != nil {
		t.Fatalf("取得 job 清單失敗：%v", err)
	}
	if !slices.Equal(names, []string{backendGoCDCallJob}) {
		t.Errorf("呼叫端必須只有 job %q：tag 與 Release 只能由 reusable workflow 的 release job 建立，實際的 job 是 %q", backendGoCDCallJob, names)
	}
	if value, has := textAt(mustJob(t, caller, backendGoCDCallJob), "continue-on-error"); has {
		t.Errorf("呼叫端的 job 設了 continue-on-error (%s)：stack 更新失敗時 workflow 必須失敗", value)
	}

	reusable, steps := loadBackendCD(t)
	if needs := jobNeeds(t, mustJob(t, reusable, "release"), "release"); !slices.Equal(needs, []string{"deploy"}) {
		t.Errorf("release job 必須只依賴 deploy，實際是 %q", needs)
	}
	deploys := cloudFormationDeploys(steps["deploy"])
	if len(deploys) != 1 {
		t.Fatalf("deploy job 必須只有一個 aws cloudformation deploy，實際有 %d 個", len(deploys))
	}
	update := deploys[0].Step
	if commandIndex(update.Run, "set", "-euo", "pipefail") != 0 {
		t.Errorf("更新 stack 的步驟必須以 set -euo pipefail 開頭：任何一個 stack 失敗整個步驟就失敗")
	}
	if update.ContinueOnError != "" || commandIndex(update.Run, "true") >= 0 || commandIndex(update.Run, ":") >= 0 {
		t.Errorf("更新 stack 的步驟不能以 continue-on-error 或 || true 吞掉失敗")
	}
	if roles, _ := flagValues(deploys[0].Tokens, "--role-arn"); !slices.Equal(roles, []string{"$EXECUTION_ROLE_ARN"}) {
		t.Errorf("aws cloudformation deploy 必須以 --role-arn \"$EXECUTION_ROLE_ARN\" 經正式執行角色更新，實際是 %q", redactAll(roles))
	}

	_, releaseSteps := loadReleaseComponent(t)
	create, ok := findStep(releaseSteps, func(step stepView) bool {
		return step.Uses == "./.github/actions/create-release"
	})
	if !ok || create.Index != len(releaseSteps)-1 {
		t.Errorf("建立 tag 與 Release 必須是 release job (%s) 的最後一個步驟", releaseComponentFile)
	}
	if create.With["title"] != releaseComponentTitleExpression {
		t.Errorf("Release 標題必須是 %s (元件名稱取自呼叫端傳入的 %q)，實際是 %q", releaseComponentTitleExpression, backendGoComponentName, create.With["title"])
	}
	if got := backendGoCallerInputs(t)["component_name"]; got != backendGoComponentName {
		t.Errorf("呼叫端傳入的 component_name 必須是 %q (Release 標題是 Backend Go v<版號>)，實際是 %q", backendGoComponentName, got)
	}
}

// TestBackendGoDockerfileMatchesImageBuild 確認 Go 的 Dockerfile 適合 reusable workflow 的建置方式：
// reusable workflow 以 --platform "$IMAGE_ARCH" (linux/amd64)、關閉 provenance 與 SBOM 建置，建置目錄是 apps/backend-go；
// Dockerfile 以 BuildKit 的 TARGETARCH 決定 Go 執行檔的架構 (所以 --platform 會決定執行檔架構)，
// 最後一個階段是 Lambda 的 provided:al2023 基底映像，執行檔放在 ${LAMBDA_TASK_ROOT}/bootstrap；
// 映像平台對應的 Lambda 架構，和 AI 解析器模板裡 Go 函式的 Architectures 一致 (linux/amd64 對應 x86_64)。
func TestBackendGoDockerfileMatchesImageBuild(t *testing.T) {
	reusable, _ := loadBackendCD(t)
	platform, _ := textAt(reusable.Document, "env", "IMAGE_ARCH")
	wantArchitecture, known := backendGoArchitectures[platform]
	if !known {
		t.Fatalf("reusable workflow 的 IMAGE_ARCH 是 %q，不在已知的平台 %v 內", platform, slices.Sorted(maps.Keys(backendGoArchitectures)))
	}

	templatePath, err := contract.RepoPath(backendGoTemplate)
	if err != nil {
		t.Fatalf("找不到模板 %s：%v", backendGoTemplate, err)
	}
	template, err := contract.LoadTemplate(templatePath)
	if err != nil {
		t.Fatalf("載入模板 %s 失敗：%v", backendGoTemplate, err)
	}
	function, ok := template.Resources[backendGoFunctionResource]
	if !ok {
		t.Fatalf("模板 %s 沒有資源 %s", backendGoTemplate, backendGoFunctionResource)
	}
	architecturesNode, ok := contract.Lookup(function.Properties, "Architectures")
	if !ok {
		t.Fatalf("模板 %s 的 %s 沒有 Architectures：映像的平台 %s 必須對得上函式的架構", backendGoTemplate, backendGoFunctionResource, platform)
	}
	if got := stringList(t, architecturesNode, backendGoFunctionResource+" 的 Architectures"); !slices.Equal(got, []string{wantArchitecture}) {
		t.Errorf("函式的 Architectures 必須是 [%s] (對應映像平台 %s)，實際是 %q", wantArchitecture, platform, got)
	}

	dockerfilePath, err := contract.RepoPath(backendGoDockerfile)
	if err != nil {
		t.Fatalf("找不到 Dockerfile 的位置：%v", err)
	}
	content, err := os.ReadFile(dockerfilePath)
	if err != nil {
		t.Fatalf("讀取 %s 失敗：%v", backendGoDockerfile, err)
	}
	dockerfile := string(content)
	if !strings.Contains(dockerfile, "GOARCH=${TARGETARCH}") {
		t.Errorf("%s 必須以 GOARCH=${TARGETARCH} 建置執行檔：執行檔的架構要跟著 docker build 的 --platform 走", backendGoDockerfile)
	}
	var fromLines []string
	for _, line := range strings.Split(dockerfile, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "FROM ") {
			fromLines = append(fromLines, strings.TrimSpace(line))
		}
	}
	if len(fromLines) == 0 || !strings.HasPrefix(fromLines[len(fromLines)-1], "FROM public.ecr.aws/lambda/provided:al2023") {
		t.Errorf("%s 的最後一個階段必須是 Lambda 的 provided:al2023 基底映像，實際的 FROM 是 %q", backendGoDockerfile, fromLines)
	}
	if !strings.Contains(dockerfile, "${LAMBDA_TASK_ROOT}/bootstrap") {
		t.Errorf("%s 必須把執行檔放在 ${LAMBDA_TASK_ROOT}/bootstrap", backendGoDockerfile)
	}
}

// TestBackendGoCDKeepsAccountIdentifiersOut 確認呼叫端不寫入帳號 ID 或任何 ARN：
// 沒有 12 位數字，也沒有 arn: 開頭的文字 (角色 ARN 由被呼叫的 reusable workflow 以 secrets.AWS_ACCOUNT_ID 組成)。
func TestBackendGoCDKeepsAccountIdentifiersOut(t *testing.T) {
	caller := loadBackendGoCaller(t)
	for _, text := range allTexts(caller.Document) {
		if accountIDDigits.MatchString(text) {
			t.Errorf("%s 不能出現 12 位數字 (可能是帳號 ID，以下內容已遮蔽連續數字，以免公開的 CI log 洩漏)：%q", caller.Path, redactDigits(text))
		}
		if strings.Contains(text, "arn:") {
			t.Errorf("%s 不能寫入 ARN (可能含帳號 ID)，實際出現在 %q", caller.Path, redactDigits(text))
		}
	}
}
