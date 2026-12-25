package workflows

import (
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// Platform CD 和 Backend CD、Backend Go CD 一樣由兩個檔案組成，這個檔案的測試依下面的分工檢查：
//   - platform-cd.yml 是呼叫端：只有觸發條件 (workflow_run，接在 Platform CI 之後)、workflow 層級的權限與 concurrency、
//     一個帶來源條件的呼叫 job，以及傳入平台元件的輸入與 secret。它不傳三個映像輸入 (dockerfile_path、build_context、ecr_repository)，
//     所以不建置、不載入、不推送任何映像，只依序更新 prod-photo-storage、prod-api-gateway 與 prod-web-hosting 三個 stack。
//   - deploy-component.yml 是被呼叫的 reusable workflow，build 與 deploy 的步驟、輸入、secret 與權限的保護由 deploy_component_test.go 檢查；
//     它的 release job 只剩呼叫 release-component.yml，發版的步驟與接線由 release_component_test.go 檢查；
//     這個檔案只檢查平台這一邊傳進去的值、平台才有的設定 (沒有映像、版號已發布時略過、版號檔放在 infra/platform)；
//     平台與其他發版線的設定互不重疊、互不牽動，由 release_lines_test.go 的發版線表逐對檢查。
//
// 規格 delivery-pipelines 的需求「Platform CD deploys the shared infrastructure through CloudFormation」，
// 各情境的 workflow 部分分別由下面各測試上方的 spectra-scenario 標註對應
// (「Release a platform version」底下的 Example「Take over the imported photo storage stack without changes」需要真實部署才能觀察，沒有測試)。

const (
	// platformCDFile 是 Platform CD 呼叫端 workflow 的檔名。
	platformCDFile = "platform-cd.yml"
	// platformCDName 是 Platform CD 的 workflow 名稱。
	platformCDName = "Platform CD"
	// platformCDCallJob 是呼叫端 workflow 唯一的 job 名稱，這個 job 以 uses 呼叫 reusable workflow。
	platformCDCallJob = "platform"
	// platformCDQualifiedGroup 是合格的 run (符合來源條件) 在 concurrency.group 運算式裡使用的 group 字面值。
	// 它和 Backend CD 的 backend-cd、Backend Go CD 的 backend-go-cd 都不同，三條發版線各自序列化，互不等待。
	platformCDQualifiedGroup = "'platform-cd'"
	// platformComponentName 是呼叫端傳入的元件名稱，Release 標題是「Platform v<版號>」。
	platformComponentName = "Platform"
	// platformVersionFile 是平台的版號檔，純文字，第一行就是版號。
	platformVersionFile = "infra/platform/VERSION"
	// platformVersionFormat 是呼叫端傳入的版號檔讀取方式：純文字，讀第一行，和 Go 的 VERSION 相同。
	platformVersionFormat = "plain-text"
	// platformTagPrefix 是平台的 tag 前綴，tag 是 platform-v<版號>。
	platformTagPrefix = "platform-v"
	// webTagPrefix 是 Web 的 tag 前綴，tag 是 web-v<版號>，由 Web CD 建立 (見 web_cd_test.go 的 webCDTagAssignment)。
	// 這裡只用在發版線表 (release_lines_test.go 的 releaseLines)，確認四條發版線的 tag 前綴互不為開頭。
	webTagPrefix = "web-v"
	// platformPhotoStorageStackName 是 Platform CD 更新的第一個正式 stack：照片儲存桶，Python 函式的 stack 會匯入它匯出的儲存桶名稱。
	platformPhotoStorageStackName = "prod-photo-storage"
	// platformAPIGatewayStackName 是 Platform CD 更新的第二個正式 stack。
	platformAPIGatewayStackName = "prod-api-gateway"
	// platformWebHostingStackName 是 Platform CD 更新的第三個 (最後一個) 正式 stack：網站主機。
	platformWebHostingStackName = "prod-web-hosting"
	// platformTemplateDirectory 是平台模板與版號檔所在的資料夾；Release Notes 與略過說明逐一列出裡面的檔案，不列整個資料夾。
	platformTemplateDirectory = "infra/platform"
	// platformPhotoStorageTemplate 是 prod-photo-storage 使用的照片儲存桶模板。
	platformPhotoStorageTemplate = "infra/platform/photo-storage.yaml"
	// platformPhotoStorageParameterFile 是 prod-photo-storage 的正式參數檔。
	platformPhotoStorageParameterFile = "infra/params/prod-photo-storage.json"
	// platformPhotoStorageTestParameterFile 是測試環境照片儲存桶的參數檔：它在 Release Notes 的路徑內，但不會由 Platform CD 部署，也不在略過說明裡。
	platformPhotoStorageTestParameterFile = "infra/params/test-photo-storage.json"
	// platformAPIGatewayTemplate 是 prod-api-gateway 使用的 API Gateway 模板。
	platformAPIGatewayTemplate = "infra/platform/api-gateway.yaml"
	// platformAPIGatewayParameterFile 是 prod-api-gateway 的正式參數檔。
	platformAPIGatewayParameterFile = "infra/params/prod-api-gateway.json"
	// platformAPIGatewayTestParameterFile 是測試環境 API Gateway 的參數檔：它在 Release Notes 的路徑內，但不會由 Platform CD 部署，也不在略過說明裡。
	platformAPIGatewayTestParameterFile = "infra/params/test-api-gateway.json"
	// platformWebHostingTemplate 是網站主機 stack (prod-web-hosting) 使用的模板。
	platformWebHostingTemplate = "infra/platform/web-hosting.yaml"
	// platformWebHostingParameterFile 是網站主機 stack 的正式參數檔；網站主機沒有測試環境。
	platformWebHostingParameterFile = "infra/params/prod-web-hosting.json"
)

// platformCDProductionStacks 是 Platform CD 更新的 stack 清單，順序就是更新順序：恰好三個，依序是 prod-photo-storage、prod-api-gateway 與 prod-web-hosting，
// 三個都不接收映像參數 (最後一個欄位是空字串)。前面的 stack 更新失敗時，不會更新排在後面的 stack。
var platformCDProductionStacks = []productionStack{
	{platformPhotoStorageStackName, platformPhotoStorageTemplate, platformPhotoStorageParameterFile, ""},
	{platformAPIGatewayStackName, platformAPIGatewayTemplate, platformAPIGatewayParameterFile, ""},
	{platformWebHostingStackName, platformWebHostingTemplate, platformWebHostingParameterFile, ""},
}

// platformCDReleaseNotesPaths 是平台版本涵蓋的路徑：版號檔、三份平台模板、photo-storage 與 API Gateway 的正式與測試參數檔，以及網站主機的正式參數檔。
var platformCDReleaseNotesPaths = []string{
	platformVersionFile,
	platformPhotoStorageTemplate,
	platformPhotoStorageParameterFile,
	platformPhotoStorageTestParameterFile,
	platformAPIGatewayTemplate,
	platformAPIGatewayParameterFile,
	platformAPIGatewayTestParameterFile,
	platformWebHostingTemplate,
	platformWebHostingParameterFile,
}

// platformCDSkipNoticePaths 是版號已發布而略過時，notice 要逐一註明有沒有變更的路徑，順序就是 notice 的順序：
// photo-storage 的模板與正式參數檔、API Gateway 的模板與正式參數檔、網站主機的模板與正式參數檔；逐份列出才看得出是哪個 stack 有變更。
// 刻意不含測試環境的參數檔，它由 Deploy Test 或本機部署套用，bump 平台版號也不會部署它。
var platformCDSkipNoticePaths = []string{
	platformPhotoStorageTemplate,
	platformPhotoStorageParameterFile,
	platformAPIGatewayTemplate,
	platformAPIGatewayParameterFile,
	platformWebHostingTemplate,
	platformWebHostingParameterFile,
}

// platformDeployContentPaths 是 Platform CD 的部署內容 (design 的表格)，也就是驗證輸入的步驟輸出的 deploy_content_paths：
// 沒有映像，所以只有 stacks 每一行的模板與正式參數檔，依 stacks 的順序 (photo-storage、API Gateway、網站主機)。
var platformDeployContentPaths = []string{
	// photo-storage 的模板
	platformPhotoStorageTemplate,
	// photo-storage 的正式參數檔
	platformPhotoStorageParameterFile,
	// API Gateway 的模板
	platformAPIGatewayTemplate,
	// API Gateway 的正式參數檔
	platformAPIGatewayParameterFile,
	// 網站主機的模板
	platformWebHostingTemplate,
	// 網站主機的正式參數檔
	platformWebHostingParameterFile,
}

// platformCDInputNames 是 Platform CD 呼叫端傳給 reusable workflow 的輸入名稱，不多也不少：
// 沒有 dockerfile_path、build_context、ecr_repository 三個映像輸入。
var platformCDInputNames = []string{
	"component_name",
	"version_file",
	"version_format",
	"tag_prefix",
	"aws_region",
	"stacks",
	"release_notes_paths",
	"on_tag_exists",
	"skip_notice_paths",
}

// platformFileSamples 是平台發版線的實際檔案路徑，包括 API Gateway 模板、版號檔、兩個 API Gateway 參數檔，
// 以及 photo-storage 模板與它的兩個參數檔；這些檔案變更時必須觸發 Platform CI，而且都不能觸發 Python 的 Backend CI。
var platformFileSamples = []string{
	platformAPIGatewayTemplate,
	platformVersionFile,
	platformAPIGatewayParameterFile,
	platformAPIGatewayTestParameterFile,
	platformPhotoStorageTemplate,
	platformPhotoStorageParameterFile,
	platformPhotoStorageTestParameterFile,
	platformWebHostingTemplate,
	platformWebHostingParameterFile,
}

// platformVersionPattern 比對三段的 semver 版號 (X.Y.Z)，和 reusable workflow 檢查版號的格式相同。
var platformVersionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// loadPlatformCaller 載入 Platform CD 的呼叫端 workflow (platform-cd.yml)。
func loadPlatformCaller(t *testing.T) *contract.Workflow {
	t.Helper()
	return loadWorkflowFile(t, platformCDFile)
}

// platformCallerInputs 回傳 Platform CD 呼叫端傳給 reusable workflow 的輸入 (名稱 -> 值)。
func platformCallerInputs(t *testing.T) map[string]string {
	t.Helper()
	job := mustJob(t, loadPlatformCaller(t), platformCDCallJob)
	withNode, _ := contract.Lookup(job, "with")
	return stringMap(t, withNode, "job "+platformCDCallJob+" 的 with")
}

// platformPathSamples 把一個路徑 (檔案或資料夾，以 repo 根目錄起算) 換成實際會變動的檔案路徑，用來比對 workflow 的 paths 篩選樣式：
// 路徑是檔案時就是它本身；路徑是資料夾時 (例如 infra/platform)，改以資料夾底下的三個檔案判斷 (模板、版號檔與一個新增的檔案)，
// 因為 paths 篩選的樣式是 infra/platform/** 這類樣式，不會直接符合資料夾本身的路徑，但資料夾底下任何檔案的變更都要能觸發。
func platformPathSamples(t *testing.T, path string) []string {
	t.Helper()
	fullPath, err := contract.RepoPath(path)
	if err != nil {
		t.Fatalf("找不到 repo 根目錄：%v", err)
	}
	if info, err := os.Stat(fullPath); err == nil && info.IsDir() {
		return []string{path + "/api-gateway.yaml", path + "/VERSION", path + "/changed.yaml"}
	}
	return []string{path}
}

// platformImageInputProblems 檢查 Platform CD 的呼叫端有沒有傳入映像相關的輸入，回傳所有問題 (沒有問題時是空清單)；不需要 *testing.T，方便測試直接比對結果。
// 平台沒有映像，所以三個映像輸入 (backendImageInputs) 與 image_source_paths 都不能傳入，依固定順序逐一檢查。
// 訊息只列輸入的名稱，不印它的值：值可能含帳號 ID 或 ECR 網址，而 CI 的 log 是公開的。
func platformImageInputProblems(inputs map[string]string) []string {
	var problems []string
	for _, name := range backendImageInputs {
		if _, given := inputs[name]; given {
			problems = append(problems, fmt.Sprintf("Platform CD 沒有映像，不能傳入映像輸入 %s：三個映像輸入都填或都不填，平台一個都不填", name))
		}
	}
	if _, given := inputs["image_source_paths"]; given {
		problems = append(problems, "Platform CD 沒有映像，不能傳入 image_source_paths：沒有映像時它必須留空")
	}
	return problems
}

// spectra-scenario: delivery-pipelines / Release a platform version
// spectra-scenario: delivery-pipelines / Skip an unchanged platform version
// TestPlatformCDTriggerAndWorkflowSettings 確認 Platform CD 的呼叫端只由 Platform CI 完成後觸發 (workflow_run，不是 Backend CI 或 Backend Go CI)，
// 只看 main 分支、只在 completed 時觸發；workflow 層級不授予任何權限 (permissions: {})，
// concurrency 設在 workflow 層級而且不取消進行中的 run，並且只有呼叫 reusable workflow 的一個 job
// (任何新增的 job 都要補上來源條件與測試)。
func TestPlatformCDTriggerAndWorkflowSettings(t *testing.T) {
	workflow := loadPlatformCaller(t)
	platformCI := loadWorkflowFile(t, platformCIFile)
	platformCIActualName, ok := textAt(platformCI.Document, "name")
	if !ok {
		t.Fatalf("%s 沒有 name，Platform CD 無法對照觸發來源", platformCIFile)
	}
	if platformCIActualName != platformCIName {
		t.Errorf("Platform CI 的 name 必須是 %q (Platform CD 以它當觸發來源)，實際是 %q", platformCIName, platformCIActualName)
	}
	// 三個 CI 的名稱互不相同：名稱相同時 Platform CD 會分不清觸發來源
	for _, other := range []string{backendCIFile, backendGoCIFile} {
		if otherName, _ := textAt(loadWorkflowFile(t, other).Document, "name"); otherName == platformCIActualName {
			t.Errorf("%s 與 Platform CI 的 name 都是 %q：Platform CD 會分不清觸發來源", other, otherName)
		}
	}
	if name, _ := textAt(workflow.Document, "name"); name != platformCDName {
		t.Errorf("Platform CD 的 name 必須是 %q，實際是 %q", platformCDName, name)
	}

	triggers, ok := workflow.Triggers()
	if !ok {
		t.Fatalf("%s 沒有 on 觸發設定", platformCDFile)
	}
	if keys := mappingKeys(triggers); !slices.Equal(keys, []string{"workflow_run"}) {
		t.Errorf("Platform CD 只能由 workflow_run 觸發，實際的觸發事件是 %q", keys)
	}
	workflowsNode, _ := contract.Lookup(triggers, "workflow_run", "workflows")
	if got := stringList(t, workflowsNode, "on.workflow_run.workflows"); !slices.Equal(got, []string{platformCIActualName}) {
		t.Errorf("Platform CD 必須只由 %q 觸發，實際是 %q", platformCIActualName, got)
	}
	typesNode, _ := contract.Lookup(triggers, "workflow_run", "types")
	if got := stringList(t, typesNode, "on.workflow_run.types"); !slices.Equal(got, []string{"completed"}) {
		t.Errorf("on.workflow_run.types 必須是 [completed]，實際是 %q", got)
	}
	branchesNode, _ := contract.Lookup(triggers, "workflow_run", "branches")
	if got := stringList(t, branchesNode, "on.workflow_run.branches"); !slices.Equal(got, []string{"main"}) {
		t.Errorf("on.workflow_run.branches 必須是 [main]，實際是 %q", got)
	}

	grants, present := permissionsOf(t, workflow.Document, platformCDFile)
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
	if !slices.Equal(names, []string{platformCDCallJob}) {
		t.Errorf("Platform CD 呼叫端的 job 必須只有 %q (呼叫 reusable workflow)，實際是 %q", platformCDCallJob, names)
	}
	for _, name := range names {
		if _, has := contract.Lookup(mustJob(t, workflow, name), "concurrency"); has {
			t.Errorf("job %s 不能有自己的 concurrency：序列化要以整個 run 為單位，設在 workflow 層級", name)
		}
	}
}

// TestPlatformCDCallsReusableWorkflow 確認呼叫端的 job 以 ./.github/workflows/deploy-component.yml 呼叫 reusable workflow，
// 而且只是呼叫 (沒有 runs-on、steps 與 environment，所以呼叫端沒有任何 run，也就沒有展開 ${{ }} 的指令)；
// 傳入的輸入都是 reusable workflow 宣告過的，必填的輸入都有傳；
// secret 以指名的方式逐一傳入 (不是 inherit)，鍵剛好是 AWS_ACCOUNT_ID 加 release 用的四個 LKAI_* 金鑰，每個都是同名的 ${{ secrets.<名稱> }}
// (帳號 ID 只存在 production environment，仍須由呼叫端傳入，見 TestBackendCDAccountIDComesFromProductionEnvironment)；
// 呼叫端也不讀取任何 variable，舊版的長期金鑰與 repository secret 名稱不會再出現。
func TestPlatformCDCallsReusableWorkflow(t *testing.T) {
	caller := loadPlatformCaller(t)
	reusable, _ := loadBackendCD(t)
	requireReusableCall(t, caller, platformCDCallJob, backendDeployWorkflowFile, reusable)
	requireCallerPassesSecrets(t, caller, platformCDCallJob)

	callerTexts := allTexts(caller.Document)
	if names := referencedNames(varReference, callerTexts); len(names) != 0 {
		t.Errorf("呼叫端不能讀取 variable (呼叫的 job 沒有 environment，讀不到 environment 的變數)，實際讀取了 %q", names)
	}
	for _, text := range callerTexts {
		for _, name := range backendLegacyNames {
			if strings.Contains(text, name) {
				t.Errorf("%s 不能再出現舊版的長期金鑰或 repository secret %s (出現在 %q)", caller.Path, name, redactDigits(text))
			}
		}
	}
}

// spectra-scenario: delivery-pipelines / Release a platform version
// TestPlatformCDCallerPassesPlatformInputs 確認呼叫端傳給 reusable workflow 的平台元件輸入，輸入的名稱剛好是 platformCDInputNames (不多也不少)：
// 元件名稱 Platform (Release 標題是 Platform v<版號>)、版號檔 infra/platform/VERSION 以純文字方式讀取、tag 前綴 platform-v、區域、
// 版號已發布時略過 (不是失敗)，依序更新 prod-photo-storage、prod-api-gateway 與 prod-web-hosting 三個 stack (各自的模板與正式參數檔，都不接收映像)，
// Release Notes 涵蓋版號檔、三份平台模板、photo-storage 與 API Gateway 的正式與測試參數檔，以及網站主機的正式參數檔 (共九個)；而且這些檔案都真的存在。
// 沒有 dockerfile_path、build_context、ecr_repository 三個映像輸入 (沒有映像，由 TestPlatformCDPassesNoImageInputs 檢查影響)。
func TestPlatformCDCallerPassesPlatformInputs(t *testing.T) {
	inputs := platformCallerInputs(t)

	if got, want := slices.Sorted(maps.Keys(inputs)), slices.Sorted(slices.Values(platformCDInputNames)); !slices.Equal(got, want) {
		t.Errorf("呼叫端傳入的輸入必須剛好是 %q (沒有映像輸入)，實際是 %q", want, got)
	}

	want := map[string]string{
		"component_name": platformComponentName,
		"version_file":   platformVersionFile,
		"version_format": platformVersionFormat,
		"tag_prefix":     platformTagPrefix,
		"aws_region":     backendRegion,
		"on_tag_exists":  "skip",
	}
	for _, name := range slices.Sorted(maps.Keys(want)) {
		if got := inputs[name]; got != want[name] {
			t.Errorf("呼叫端傳入的輸入 %s 必須是 %q，實際是 %q", name, want[name], got)
		}
	}

	stacks, problems := parseStackLinesWithImage(inputs["stacks"], false)
	for _, problem := range problems {
		t.Errorf("呼叫端傳入的 stacks 不符規定：%s", problem)
	}
	if !slices.Equal(stacks, platformCDProductionStacks) {
		t.Errorf("呼叫端必須依序只更新 %v (photo-storage 在前，每個都用自己的模板與正式參數檔，不接收映像)，實際傳入的是 %v", platformCDProductionStacks, stacks)
	}

	notes := inputLines(inputs["release_notes_paths"])
	if !slices.Equal(slices.Sorted(slices.Values(notes)), slices.Sorted(slices.Values(platformCDReleaseNotesPaths))) {
		t.Errorf("Release Notes 的路徑必須是 %q (版號檔、三份平台模板、photo-storage 與 API Gateway 的正式與測試參數檔、網站主機的正式參數檔)，實際是 %q", platformCDReleaseNotesPaths, notes)
	}

	requirePathsExist(t, "呼叫端傳入的路徑", []string{want["version_file"]})
	requirePathsExist(t, "Release Notes 的路徑", notes)
	for _, stack := range stacks {
		requirePathsExist(t, "stack "+stack.Name+" 的檔案", []string{stack.Template, stack.ParameterFile})
	}
}

// spectra-scenario: delivery-pipelines / Release a platform version
// TestPlatformCDPassesNoImageInputs 確認 Platform CD 沒有映像，也就不建置、不載入、不推送任何映像：
// 呼叫端沒有傳 dockerfile_path、build_context、ecr_repository 三個輸入，也沒有傳 image_source_paths (沒有映像時它必須留空)；
// reusable workflow 的這三個輸入預設值都是空字串，空字串就是「沒有填」，
// 而 build job 建置、儲存、上傳映像的步驟，與 deploy job 下載、載入映像、登入 ECR、推送映像的步驟，if 都要求 ecr_repository 不是空字串
// (其他步驟的細節由 TestDeployComponentWorkflowImageStepsNeedImage 檢查，這裡確認 Platform CD 走的是那條「沒有映像」的路)。
func TestPlatformCDPassesNoImageInputs(t *testing.T) {
	inputs := platformCallerInputs(t)
	for _, problem := range platformImageInputProblems(inputs) {
		t.Error(problem)
	}

	reusable, steps := loadBackendCD(t)
	for _, name := range backendImageInputs {
		if got, has := textAt(reusable.Document, "on", "workflow_call", "inputs", name, "default"); !has || got != "" {
			t.Errorf("reusable workflow 的輸入 %s 預設值必須是空字串 (沒有傳入就是沒有映像)，實際是 %q (有預設值：%v)", name, got, has)
		}
	}

	// 和映像有關的步驟：build job 的三個，加上 deploy job 的四個
	var imageSteps []stepView
	for _, name := range []string{"Build Docker image", "Save image to a file", "Upload image artifact"} {
		imageSteps = append(imageSteps, mustStepByName(t, steps["build"], "build", name))
	}
	imageSteps = append(imageSteps, backendImageStepsOf(steps["deploy"])...)
	if len(imageSteps) != 7 {
		t.Errorf("和映像有關的步驟必須有 7 個 (build 的建置、儲存、上傳，deploy 的下載、載入、登入 ECR、推送)，實際找到 %d 個", len(imageSteps))
	}
	for _, step := range imageSteps {
		if !slices.Contains(conditionClauses(step.If), backendHasImageCondition) {
			t.Errorf("步驟 %q 的 if 必須含有 %q：沒有映像 (Platform CD) 時不能執行它，實際是 %q", step.Name, backendHasImageCondition, step.If)
		}
	}
}

// TestPlatformCDDeployContentIsStackFiles 確認 Platform CD 的部署內容只有 stack 的檔案：
// 呼叫端沒有傳 image_source_paths (由 TestPlatformCDPassesNoImageInputs 檢查，這裡不重複回報)，部署內容就只有 stacks 每一行的模板與正式參數檔 (platformDeployContentPaths，由驗證輸入的步驟輸出，
// 實際輸出由 image_inputs_behavior_test.go 執行腳本檢查)；而且 stacks 的模板與正式參數檔剛好就是 platformDeployContentPaths 的內容 (依序)。
func TestPlatformCDDeployContentIsStackFiles(t *testing.T) {
	inputs := platformCallerInputs(t)
	stacks, problems := parseStackLinesWithImage(inputs["stacks"], false)
	for _, problem := range problems {
		t.Errorf("呼叫端傳入的 stacks 不符規定：%s", problem)
	}
	var files []string
	for _, stack := range stacks {
		files = append(files, stack.Template, stack.ParameterFile)
	}
	if !slices.Equal(files, platformDeployContentPaths) {
		t.Errorf("Platform CD 的部署內容必須依序剛好是 stacks 每一行的模板與正式參數檔 %q (design 的表格)，stacks 實際給出 %q", platformDeployContentPaths, files)
	}
}

// TestPlatformImageInputProblems 確認映像輸入檢查的規則：Platform CD 沒有映像，三個映像輸入與 image_source_paths 都不能傳入；
// 傳入時每一個都回報一個問題，順序固定，訊息含輸入名稱，而且不印出輸入的原值 (值可能含帳號 ID 或 ECR 網址，CI 的 log 是公開的)；都沒有傳入時沒有問題。
func TestPlatformImageInputProblems(t *testing.T) {
	// account 是 12 位數字，和 AWS 帳號 ID 同長度；執行時才組出來，原始碼裡不寫看起來像帳號 ID 的數字 (和 TestRedactDigits 相同的做法)
	account := strings.Repeat("7", 12)
	// leaked 是帳號 ID 加上 ECR 網址的值，模擬有人把它誤填進映像相關的輸入
	leaked := account + ".dkr.ecr.us-east-1.amazonaws.com/repo:tag"
	// names 是預期回報的順序：三個映像輸入依 backendImageInputs 的順序，最後是 image_source_paths
	names := []string{"dockerfile_path", "build_context", "ecr_repository", "image_source_paths"}

	// 反例：四個輸入都有值，每一個都要回報一個問題
	problems := platformImageInputProblems(map[string]string{
		"dockerfile_path":    leaked,
		"build_context":      leaked,
		"ecr_repository":     leaked,
		"image_source_paths": leaked,
	})
	if len(problems) != len(names) {
		t.Fatalf("四個映像相關的輸入都有值時，每一個都必須回報一個問題，實際有 %d 個：%q", len(problems), redactAll(problems))
	}
	for index, name := range names {
		if !strings.Contains(problems[index], name) {
			t.Errorf("第 %d 個問題必須含有輸入名稱 %s，實際是 %q", index+1, name, redactDigits(problems[index]))
		}
		if strings.Contains(problems[index], account) || strings.Contains(problems[index], "amazonaws.com") {
			t.Errorf("問題訊息不能印出輸入的原值 (帳號 ID 或 ECR 網址)，實際是 %q", redactDigits(problems[index]))
		}
	}

	// 正例：都沒有傳入時沒有問題
	if problems := platformImageInputProblems(map[string]string{}); len(problems) != 0 {
		t.Errorf("都沒有傳入映像相關的輸入時不該有問題，實際是 %q", redactAll(problems))
	}
}

// TestPlatformCDDoesNotUpdateFunctionStacks 確認 Platform CD 不更新 Python 與 Go 的函式 stack，也不碰函式的映像：
// 呼叫端的任何文字都不含 photo-resources、ai-parser 與兩個函式的映像參數名稱 (PythonImageUri、GoImageUri)，
// stacks 輸入恰好三行，依序是 prod-photo-storage、prod-api-gateway 與 prod-web-hosting，各自使用自己的模板，沒有任何 stack 接收映像參數。
func TestPlatformCDDoesNotUpdateFunctionStacks(t *testing.T) {
	caller := loadPlatformCaller(t)
	for _, text := range allTexts(caller.Document) {
		lowered := strings.ToLower(text)
		for _, forbidden := range []string{"photo-resources", "ai-parser", "aiparser", strings.ToLower(backendImageParameter), strings.ToLower(backendGoImageParameter)} {
			if strings.Contains(lowered, forbidden) {
				t.Errorf("Platform CD 不能提到 %s：平台發版只更新 photo-storage、API Gateway 與網站主機的 stack，但出現了 %q", forbidden, redactDigits(text))
			}
		}
	}

	// wantStacks 是預期的三個 stack，依序是 photo-storage、API Gateway 與網站主機：stack 名稱與各自的模板
	wantStacks := []struct {
		// name 是預期的 stack 名稱。
		name string
		// template 是預期的模板。
		template string
	}{
		{platformPhotoStorageStackName, platformPhotoStorageTemplate},
		{platformAPIGatewayStackName, platformAPIGatewayTemplate},
		{platformWebHostingStackName, platformWebHostingTemplate},
	}
	lines := inputLines(platformCallerInputs(t)["stacks"])
	if len(lines) != len(wantStacks) {
		t.Fatalf("stacks 輸入必須恰好三行 (依序是 %s、%s、%s)，實際有 %d 行：%q", platformPhotoStorageStackName, platformAPIGatewayStackName, platformWebHostingStackName, len(lines), lines)
	}
	stacks, _ := parseStackLinesWithImage(strings.Join(lines, "\n"), false)
	if len(stacks) != len(wantStacks) {
		t.Fatalf("stacks 輸入的三行都必須符合格式，實際解析出 %d 個 stack：%v", len(stacks), stacks)
	}
	for i, want := range wantStacks {
		if stacks[i].Name != want.name {
			t.Errorf("stacks 輸入的第 %d 行必須是 %s，實際是 %s", i+1, want.name, stacks[i].Name)
		}
		if stacks[i].Template != want.template {
			t.Errorf("stack %s 部署的模板必須是 %s，實際是 %s", stacks[i].Name, want.template, stacks[i].Template)
		}
		if stacks[i].GetsImage() {
			t.Errorf("stack %s 不能接收映像參數 (%s)：平台發版沒有映像", stacks[i].Name, stacks[i].ImageParameter)
		}
	}
}

// spectra-scenario: delivery-pipelines / Release a platform version
// TestPlatformCDParameterFileMatchesTemplate 確認 Platform CD 傳入的每個正式參數檔 (photo-storage、API Gateway 與網站主機) 和各自的模板對得上 (比照 TestBackendCDParameterFilesMatchTemplates)：
// 參數檔存在、是正式環境 (Environment 是 prod)、每個參數都是模板宣告過的參數 (CloudFormation 才不會拒絕這次部署)；
// 兩個函式的映像參數 (PythonImageUri、GoImageUri) 不在參數檔裡，模板也沒有宣告它們 (平台的三個 stack 都不接收映像)。
func TestPlatformCDParameterFileMatchesTemplate(t *testing.T) {
	stacks, _ := parseStackLinesWithImage(platformCallerInputs(t)["stacks"], false)
	for _, stack := range stacks {
		t.Run(stack.Name, func(t *testing.T) {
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
				t.Errorf("%s 的 Environment 必須是 prod，實際是 %q：Platform CD 不能把測試環境的參數檔傳給正式 stack", stack.ParameterFile, parameters["Environment"])
			}
			for _, name := range slices.Sorted(maps.Keys(parameters)) {
				if _, declared := template.Parameters[name]; !declared {
					t.Errorf("參數檔 %s 的參數 %s 沒有在模板 %s 宣告，CloudFormation 會拒絕這次部署", stack.ParameterFile, name, stack.Template)
				}
			}
			for _, imageParameter := range []string{backendImageParameter, backendGoImageParameter} {
				if _, inFile := parameters[imageParameter]; inFile {
					t.Errorf("參數檔 %s 不能含有 %s：stack %s 不接收映像", stack.ParameterFile, imageParameter, stack.Name)
				}
				if _, declared := template.Parameters[imageParameter]; declared {
					t.Errorf("模板 %s 不能宣告 %s：Platform CD 沒有映像位置可以傳給它", stack.Template, imageParameter)
				}
			}
		})
	}
}

// TestPlatformCDConcurrencyGroupIsIndependent 確認呼叫端 workflow 層級的 concurrency.group 把不合格的 run 放進各自獨立的 group
// (原因與 Backend CD 相同，見 TestBackendCDConcurrencyGroupSeparatesSkippedRuns)：
// 合格的 run 用字面值 platform-cd，不合格的 run 用帶 github.run_id 的 format(...) 各自一組；
// group 裡的來源條件必須和呼叫端 job 的 if，以及 reusable workflow 三個 job 的 if 是同一組 (順序可以不同，deploy 多出的略過條件不算)。
// group 和別條發版線的 group 不同 (各條線各自序列化，不互相等待也不互相取代)，由 release_lines_test.go 的發版線表檢查 (規則 3)。
func TestPlatformCDConcurrencyGroupIsIndependent(t *testing.T) {
	caller := loadPlatformCaller(t)
	reusable, _ := loadBackendCD(t)
	group, ok := textAt(caller.Document, "concurrency", "group")
	if !ok {
		t.Fatalf("workflow 層級必須有 concurrency.group")
	}

	for _, problem := range cdGroupProblems(group, platformCDQualifiedGroup, mainPushSourceClauses) {
		t.Errorf("%s", problem)
	}

	// 和每個 job 的 if 比對：group 的條件改了、job 的 if 沒跟著改 (或相反)，合格與不合格的判斷就會不一致
	clauses, _ := cdGroupClauses(group, platformCDQualifiedGroup)
	if clauses == nil {
		return
	}
	targets := []struct {
		// workflow 是 job 所在的 workflow。
		workflow *contract.Workflow
		// jobName 是 job 的名稱。
		jobName string
	}{
		{caller, platformCDCallJob},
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

// TestPlatformCDGroupProblems 確認 Platform CD 的 concurrency.group 運算式的比對規則 (規則由 Backend CD 共用，只差合格的 group 名稱)：
// 合格時用字面值 platform-cd、不合格時用帶 github.run_id 的 format(...) 才通過；
// 合格時誤用 Backend CD 或 Backend Go CD 的 group (兩條發版線會共用同一個 group)、不合格時也用 platform-cd，或固定字串都不通過。
func TestPlatformCDGroupProblems(t *testing.T) {
	conditions := strings.Join(mainPushSourceClauses, " && ")
	// skipped 是不合格的 run 使用的 concurrency group，帶 github.run_id，每次 run 都不同。
	const skipped = "format('platform-cd-skipped-{0}', github.run_id)"

	cases := []backendCDGroupCase{
		{"平台專屬的 group", "${{ (" + conditions + ") && 'platform-cd' || " + skipped + " }}", true},
		{"誤用 Backend CD 的 group", "${{ (" + conditions + ") && 'backend-cd' || " + skipped + " }}", false},
		{"誤用 Backend Go CD 的 group", "${{ (" + conditions + ") && 'backend-go-cd' || " + skipped + " }}", false},
		{"不合格時也用 platform-cd", "${{ (" + conditions + ") && 'platform-cd' || 'platform-cd' }}", false},
		{"不合格時沒有 run_id", "${{ (" + conditions + ") && 'platform-cd' || format('platform-cd-skipped-{0}', github.run_number) }}", false},
		{"少一個來源條件", "${{ (" + strings.Join(mainPushSourceClauses[1:], " && ") + ") && 'platform-cd' || " + skipped + " }}", false},
		{"固定字串", "platform-cd", false},
	}
	for _, c := range cases {
		problems := cdGroupProblems(c.expression, platformCDQualifiedGroup, mainPushSourceClauses)
		if c.wantValid && len(problems) != 0 {
			t.Errorf("案例「%s」應該完全符合規定，但有問題：%q", c.name, problems)
		}
		if !c.wantValid && len(problems) == 0 {
			t.Errorf("案例「%s」不符合規定，卻沒有被判定失敗：%q", c.name, c.expression)
		}
	}
}

// TestPlatformCDOnlyRunsForMainPushes 確認呼叫端的 job 帶四個來源條件 (CI 成功、push 觸發、來自本 repo、分支是 main)：
// reusable workflow 三個 job 的來源條件與 checkout 後確認位於 origin/main，由 TestBackendCDOnlyRunsForMainPushes 檢查。
func TestPlatformCDOnlyRunsForMainPushes(t *testing.T) {
	requireMainPushConditions(t, loadPlatformCaller(t), platformCDCallJob)
}

// TestPlatformCDGrantsReusableJobPermissions 確認呼叫端 job 授予的權限，剛好是 contents: write 與 id-token: write，
// 也正好是被呼叫的 reusable workflow 三個 job 的最大權限：
// 權限只能沿呼叫鏈維持或縮小，少了會讓被呼叫的 job 無法啟動，多了就是多授權；各 job 的權限分配由 TestBackendCDSplitsPermissionsByJob 檢查。
// workflow 層級不授予任何權限，由 TestPlatformCDTriggerAndWorkflowSettings 檢查。
func TestPlatformCDGrantsReusableJobPermissions(t *testing.T) {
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

	callerGrants, present := permissionsOf(t, mustJob(t, loadPlatformCaller(t), platformCDCallJob), platformCDCallJob)
	if want := map[string]string{"contents": "write", "id-token": "write"}; !present || !maps.Equal(callerGrants, want) {
		t.Errorf("呼叫端 job 的 permissions 必須剛好是 %v (contents: write 給 release 推送 tag 與建立 Release，id-token: write 給 deploy 申請 OIDC token)，實際是 %v (有寫 permissions：%v)", want, callerGrants, present)
	}
	if !maps.Equal(callerGrants, union) {
		t.Errorf("呼叫端 job 的 permissions 必須正好是被呼叫的三個 job 的最大權限 %v，實際是 %v", union, callerGrants)
	}
}

// spectra-scenario: delivery-pipelines / Skip an unchanged platform version
// TestPlatformCDSkipsPublishedVersion 確認 Platform CD 在版號對應的 tag 已存在時略過 (不是失敗)，並註明三份平台模板與三個正式參數檔各自有沒有變更：
// 呼叫端傳入 on_tag_exists: skip 與 skip_notice_paths (依序是 photo-storage 的模板與正式參數檔、API Gateway 的模板與正式參數檔、網站主機的模板與正式參數檔，六者也都在 Release Notes 的路徑內，路徑包含關係以 pathContains 判斷)，
// 而且不含兩個測試環境的參數檔；
// reusable workflow 在 skip 時 deploy 的 if 多一個「skip 不是 true」的條件 (不推送映像、不更新 stack)，
// release 依賴 deploy (也跟著略過)，輸出略過說明的步驟取用呼叫端傳入的路徑 (逐一列出每個路徑的結果，見 TestBackendGoCDReportsEachNoticePath)，
// 略過時另外有「Warn if main's version is unreleased」步驟 (條件與略過說明相同，由 TestDeployComponentWorkflowWarnsWhenMainVersionUnreleased 檢查細節)；
// 版號步驟先判斷 tag 是否已存在，讀出並比對 origin/main 版號的動作只在沒有略過時執行：
// 略過不會部署任何東西，所以不比對版號，沒有 bump 版號的 commit 在 main 剛好有人 bump 時是略過 (有 notice)，不是失敗。
// 路徑的變更都會觸發 Platform CI 由 TestPlatformCIReachesEveryReleasePath 檢查 (沒有觸發就不會有 Platform CD，也就看不到略過說明)。
func TestPlatformCDSkipsPublishedVersion(t *testing.T) {
	inputs := platformCallerInputs(t)
	if inputs["on_tag_exists"] != "skip" {
		t.Errorf("呼叫端傳入的 on_tag_exists 必須是 skip (tag 已存在時略過，不是失敗)，實際是 %q", inputs["on_tag_exists"])
	}

	noticePaths := inputLines(inputs["skip_notice_paths"])
	if !slices.Equal(noticePaths, platformCDSkipNoticePaths) {
		t.Errorf("skip_notice_paths 必須依序是 %q (photo-storage、API Gateway 與網站主機各自的模板與正式參數檔)，實際是 %q", platformCDSkipNoticePaths, noticePaths)
	}
	for _, testParameterFile := range []string{platformPhotoStorageTestParameterFile, platformAPIGatewayTestParameterFile} {
		if slices.Contains(noticePaths, testParameterFile) {
			t.Errorf("skip_notice_paths 不能含測試環境的參數檔 %s：它由 Deploy Test 或本機部署套用，bump 平台版號也不會部署它", testParameterFile)
		}
	}
	notes := inputLines(inputs["release_notes_paths"])
	for _, path := range noticePaths {
		if !slices.ContainsFunc(notes, func(note string) bool { return pathContains(note, path) }) {
			t.Errorf("略過說明留意的路徑 %s 也必須在 Release Notes 的路徑內 (%q)：部署之後它的變更要進入 Release Notes", path, notes)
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
	warn := mustStepByName(t, steps["build"], "build", backendWarnStepName)
	if warn.If != backendSkipReportCondition {
		t.Errorf("%s 步驟的 if 必須是 %q (只在略過時執行)，實際是 %q", backendWarnStepName, backendSkipReportCondition, warn.If)
	}
	deployExpression, _ := textAt(mustJob(t, reusable, "deploy"), "if")
	if !slices.Contains(conditionClauses(deployExpression), backendSkipClause) {
		t.Errorf("deploy job 的 if 必須含有條件 %q (版號已發布而略過時不推送映像、不更新 stack)，實際是 %q", backendSkipClause, deployExpression)
	}
	if needs := jobNeeds(t, mustJob(t, reusable, "release"), "release"); !slices.Equal(needs, []string{"deploy"}) {
		t.Errorf("release job 必須只依賴 deploy (deploy 略過時 release 跟著略過)，實際是 %q", needs)
	}

	// 固定順序：tag 已存在而略過時不比對 main 的版號。版號步驟先檢查 tag，讀出並比對 main 版號的動作在「SKIP 是 false」的區塊裡
	requireMainComparisonOnlyWhenNotSkipping(t, mustStepByID(t, steps["build"], "build", "version"))
}

// TestPlatformCDPathsCoverPlatformDirectory 確認 infra/platform 底下的每個檔案 (「.」開頭的除外) 都列在 Release Notes 的路徑裡，版號檔以外的也都列在略過說明的路徑裡：
// 兩份清單逐一列出檔案，不列整個資料夾，新增模板卻忘了加進清單時，這個測試會失敗。
func TestPlatformCDPathsCoverPlatformDirectory(t *testing.T) {
	directory, err := contract.RepoPath(platformTemplateDirectory)
	if err != nil {
		t.Fatalf("找不到 repo 根目錄：%v", err)
	}
	inputs := platformCallerInputs(t)
	notes, notices := inputLines(inputs["release_notes_paths"]), inputLines(inputs["skip_notice_paths"])
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatalf("讀取 %s 失敗：%v", platformTemplateDirectory, err)
	}
	if len(entries) == 0 {
		t.Fatalf("%s 底下沒有任何檔案，檢查會空轉", platformTemplateDirectory)
	}
	for _, entry := range entries {
		// 「.」開頭的檔案不算：macOS 的 Finder 會留下沒有進版控的 .DS_Store，不應該讓本機的測試失敗
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		path := platformTemplateDirectory + "/" + entry.Name()
		if !slices.Contains(notes, path) {
			t.Errorf("%s 沒有列在 release_notes_paths：它的變更不會進入 Release Notes", path)
		}
		if path != platformVersionFile && !slices.Contains(notices, path) {
			t.Errorf("%s 沒有列在 skip_notice_paths：它有未部署的變更時，略過說明看不出來", path)
		}
	}
}

// spectra-scenario: delivery-pipelines / Release a platform version
// spectra-scenario: delivery-pipelines / Skip an unchanged platform version
// TestPlatformCIReachesEveryReleasePath 確認 Platform CI 的 push 與 pull_request 都涵蓋 Platform CD 關心的每一個路徑：
// Release Notes 與略過說明的每個路徑 (資料夾以底下的檔案判斷)，加上 platformFileSamples 的全部檔案 (API Gateway 模板、版號檔、兩個 API Gateway 參數檔，以及 photo-storage 的模板與兩個參數檔)。
// Platform CD 接在 Platform CI 之後，這些檔案的變更沒有觸發 CI，就不會有 CD：
// 版號 bump 不會部署，模板或參數檔的變更也看不到略過說明。
// (觸發路徑必須恰好等於哪一份清單，由 TestPlatformCITriggerPaths 檢查。)
func TestPlatformCIReachesEveryReleasePath(t *testing.T) {
	platformCI := loadWorkflowFile(t, platformCIFile)
	inputs := platformCallerInputs(t)

	var samples []string
	samples = append(samples, platformFileSamples...)
	for _, path := range slices.Concat(inputLines(inputs["release_notes_paths"]), inputLines(inputs["skip_notice_paths"]), []string{inputs["version_file"]}) {
		samples = append(samples, platformPathSamples(t, path)...)
	}
	for _, event := range []string{"push", "pull_request"} {
		paths := triggerPaths(t, platformCI, event)
		for _, sample := range samples {
			if !anyGlobMatches(paths, sample) {
				t.Errorf("Platform CI 的 %s 觸發路徑 %q 必須涵蓋 %s：它的變更要經過平台的檢查，也要讓 Platform CD 執行", event, paths, sample)
			}
		}
	}
}

// spectra-scenario: delivery-pipelines / Leave the Python release line untouched by API Gateway changes
// spectra-scenario: delivery-pipelines / Leave both function release lines untouched by photo storage changes
// TestPlatformChangesDoNotReachPythonReleaseLine 確認只改平台檔案 (API Gateway 模板、版號檔、兩個參數檔，以及 photo-storage 的模板與參數檔) 不會牽動 Python 發版線：
// Backend CI 的 push 與 pull_request 觸發路徑都不涵蓋這些檔案 (所以 Backend CI 不執行)，
// 而 Backend CD 只接在 Backend CI 之後 (它的 workflow_run 不含 Platform CI)，所以 Backend CD 也不會執行；
// 反過來 Platform CD 也只接在 Platform CI 之後，不會被 Backend CI 或 Backend Go CI 觸發。
// (Platform CI 檢查模板與執行平台檢查的部分，由 TestPlatformCITriggerPaths、TestPlatformCITemplateLintJob 與 TestPlatformCIContractTestsJob 檢查。)
func TestPlatformChangesDoNotReachPythonReleaseLine(t *testing.T) {
	backendCI := loadWorkflowFile(t, backendCIFile)
	for _, event := range []string{"push", "pull_request"} {
		paths := triggerPaths(t, backendCI, event)
		for _, sample := range platformFileSamples {
			if anyGlobMatches(paths, sample) {
				t.Errorf("只改平台的檔案 %s 不能觸發 Backend CI (%s)：Python 發版線不能被 API Gateway 的變更牽動", sample, event)
			}
		}
	}

	backendTriggers, ok := loadBackendCaller(t).Triggers()
	if !ok {
		t.Fatalf("%s 沒有 on 觸發設定", backendCDFile)
	}
	backendListens, _ := contract.Lookup(backendTriggers, "workflow_run", "workflows")
	if got := stringList(t, backendListens, "Backend CD 的 on.workflow_run.workflows"); slices.Contains(got, platformCIName) {
		t.Errorf("Backend CD 不能監聽 %s：平台的變更不能觸發 Python 的部署，實際監聽的是 %q", platformCIName, got)
	}

	platformTriggers, ok := loadPlatformCaller(t).Triggers()
	if !ok {
		t.Fatalf("%s 沒有 on 觸發設定", platformCDFile)
	}
	platformListens, _ := contract.Lookup(platformTriggers, "workflow_run", "workflows")
	got := stringList(t, platformListens, "Platform CD 的 on.workflow_run.workflows")
	for _, other := range []string{backendCIFile, backendGoCIFile} {
		if otherName, _ := textAt(loadWorkflowFile(t, other).Document, "name"); slices.Contains(got, otherName) {
			t.Errorf("Platform CD 不能監聽 %s (%s)：Python 或 Go 的變更不能觸發平台的部署，實際監聽的是 %q", otherName, other, got)
		}
	}
}

// spectra-scenario: delivery-pipelines / Release a platform version
// spectra-scenario: delivery-pipelines / Do not release the platform after a failed stack update
// TestPlatformCDUpdatesStacksInOrder 確認 Platform CD 依序更新 prod-photo-storage、prod-api-gateway 與 prod-web-hosting，而且前面的 stack 失敗時沒有機會更新後面的 stack：
// 呼叫端的 stacks 輸入恰好三行，依序是 prod-photo-storage、prod-api-gateway 與 prod-web-hosting (各自的模板與正式參數檔)，都不接收映像；
// reusable workflow 以同一個步驟依清單的順序逐行更新 (done 3<<< "$STACKS" 讀入清單，迴圈裡只有一個 aws cloudformation deploy)，
// 步驟以 set -euo pipefail 開頭而且沒有 continue-on-error、|| true 之類吞掉失敗的寫法，所以清單裡前面的 stack 更新失敗，整個步驟就失敗，後面的 stack 不會更新；
// release 只依賴 deploy，三個 stack 都更新成功才會建立 tag 與 Release。
// (實際執行更新步驟、確認失敗時不會呼叫後面的 stack，由 TestPlatformCDStopsAfterFailedStackUpdate 檢查。)
func TestPlatformCDUpdatesStacksInOrder(t *testing.T) {
	lines := inputLines(platformCallerInputs(t)["stacks"])
	if len(lines) != 3 {
		t.Fatalf("stacks 輸入必須恰好三行 (依序是 %s、%s、%s)，實際有 %d 行：%q", platformPhotoStorageStackName, platformAPIGatewayStackName, platformWebHostingStackName, len(lines), lines)
	}
	if !strings.HasPrefix(lines[0], platformPhotoStorageStackName+"|") {
		t.Errorf("stacks 輸入的第一行必須是 %s：photo-storage 先更新，Python 函式的 stack 才匯入得到它匯出的儲存桶名稱，實際是 %q", platformPhotoStorageStackName, lines[0])
	}
	if !strings.HasPrefix(lines[1], platformAPIGatewayStackName+"|") {
		t.Errorf("stacks 輸入的第二行必須是 %s：photo-storage 更新成功後才更新 API Gateway，實際是 %q", platformAPIGatewayStackName, lines[1])
	}
	if !strings.HasPrefix(lines[2], platformWebHostingStackName+"|") {
		t.Errorf("stacks 輸入的第三行必須是 %s：API Gateway 更新成功後才更新把 /api/* 轉給它的網站主機，實際是 %q", platformWebHostingStackName, lines[2])
	}
	stacks, problems := parseStackLinesWithImage(strings.Join(lines, "\n"), false)
	for _, problem := range problems {
		t.Errorf("呼叫端傳入的 stacks 不符規定：%s", problem)
	}
	if !slices.Equal(stacks, platformCDProductionStacks) {
		t.Errorf("stacks 輸入必須依序是 %v，實際是 %v", platformCDProductionStacks, stacks)
	}

	// 更新 stack 的步驟：依清單的順序逐行更新，失敗就停
	reusable, steps := loadBackendCD(t)
	deploys := cloudFormationDeploys(steps["deploy"])
	if len(deploys) != 1 {
		t.Fatalf("deploy job 必須只有一個 aws cloudformation deploy (放在逐行讀取 stacks 輸入的迴圈裡)，實際有 %d 個", len(deploys))
	}
	update := deploys[0].Step
	if update.Env["STACKS"] != "${{ inputs.stacks }}" || commandIndex(update.Run, "3<<<", "$STACKS") < 0 {
		t.Errorf("更新 stack 的步驟必須以 done 3<<< \"$STACKS\" 依 stacks 輸入的順序逐行更新 (STACKS 取自 ${{ inputs.stacks }})")
	}
	if commandIndex(update.Run, "set", "-euo", "pipefail") != 0 {
		t.Errorf("更新 stack 的步驟必須以 set -euo pipefail 開頭：前面的 stack 更新失敗時整個步驟失敗，後面的 stack 不會更新")
	}
	if update.ContinueOnError != "" || commandIndex(update.Run, "true") >= 0 || commandIndex(update.Run, ":") >= 0 {
		t.Errorf("更新 stack 的步驟不能以 continue-on-error 或 || true 吞掉失敗：前面的 stack 更新失敗時不能繼續更新後面的 stack")
	}
	if needs := jobNeeds(t, mustJob(t, reusable, "release"), "release"); !slices.Equal(needs, []string{"deploy"}) {
		t.Errorf("release job 必須只依賴 deploy：三個 stack 都更新成功才能建立 tag 與 Release，實際是 %q", needs)
	}
}

// spectra-scenario: delivery-pipelines / Do not release the platform after a failed stack update
// TestPlatformCDReleasesOnlyAfterStackUpdate 確認任何一個平台 stack 更新失敗時 (CloudFormation 回滾)，Platform CD 失敗而且不建立 tag 與 Release：
// 呼叫端只有呼叫 reusable workflow 的一個 job (沒有另一個 job 可以建立 tag 或 Release)，job 沒有 continue-on-error；
// reusable workflow 的 release job 只依賴 deploy，更新 stack 的步驟以 set -euo pipefail 開頭、帶 --role-arn (正式執行角色 naver-cfn-exec-prod)，
// 沒有 continue-on-error 或 || true，取得 AWS 憑證的角色是正式部署角色 naver-deploy-prod，
// 建立 tag 與 Release 是 release-component.yml 的 release job 的最後一個步驟，標題是「Platform v<版號>」
// (各步驟的細節由 TestBackendCDReleasesOnlyAfterDeploy 與 TestBackendCDUpdatesProductionStacksInOrder 檢查，這裡確認 Platform CD 走的是同一條路並沿用這些保護；
// 前面的 stack 失敗時不會更新後面的 stack，由 TestPlatformCDUpdatesStacksInOrder 與 TestPlatformCDStopsAfterFailedStackUpdate 檢查)。
// on_tag_exists 是 skip 只影響「tag 已存在」的情況，不會讓 deploy 失敗被略過。
func TestPlatformCDReleasesOnlyAfterStackUpdate(t *testing.T) {
	caller := loadPlatformCaller(t)
	names, err := caller.JobNames()
	if err != nil {
		t.Fatalf("取得 job 清單失敗：%v", err)
	}
	if !slices.Equal(names, []string{platformCDCallJob}) {
		t.Errorf("呼叫端必須只有 job %q：tag 與 Release 只能由 reusable workflow 的 release job 建立，實際的 job 是 %q", platformCDCallJob, names)
	}
	if value, has := textAt(mustJob(t, caller, platformCDCallJob), "continue-on-error"); has {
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
		t.Errorf("更新 stack 的步驟必須以 set -euo pipefail 開頭：stack 失敗整個步驟就失敗")
	}
	if update.ContinueOnError != "" || commandIndex(update.Run, "true") >= 0 || commandIndex(update.Run, ":") >= 0 {
		t.Errorf("更新 stack 的步驟不能以 continue-on-error 或 || true 吞掉失敗")
	}
	if roles, _ := flagValues(deploys[0].Tokens, "--role-arn"); !slices.Equal(roles, []string{"$EXECUTION_ROLE_ARN"}) {
		t.Errorf("aws cloudformation deploy 必須以 --role-arn \"$EXECUTION_ROLE_ARN\" 經正式執行角色更新，實際是 %q", redactAll(roles))
	}
	if !strings.HasSuffix(update.Env["EXECUTION_ROLE_ARN"], ":role/"+backendExecutionRoleName) {
		t.Errorf("更新 stack 的步驟的 EXECUTION_ROLE_ARN 必須是正式執行角色 %s，實際是 %q", backendExecutionRoleName, redactDigits(update.Env["EXECUTION_ROLE_ARN"]))
	}
	credentials, ok := findStep(steps["deploy"], func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "aws-actions/configure-aws-credentials@")
	})
	if !ok || !strings.HasSuffix(credentials.With["role-to-assume"], ":role/"+backendDeployRoleName) {
		t.Errorf("deploy job 必須以 aws-actions/configure-aws-credentials 擔任正式部署角色 %s", backendDeployRoleName)
	}

	_, releaseSteps := loadReleaseComponent(t)
	create, ok := findStep(releaseSteps, func(step stepView) bool {
		return step.Uses == "./.github/actions/create-release"
	})
	if !ok || create.Index != len(releaseSteps)-1 {
		t.Errorf("建立 tag 與 Release 必須是 release job (%s) 的最後一個步驟", releaseComponentFile)
	}
	if create.With["title"] != releaseComponentTitleExpression {
		t.Errorf("Release 標題必須是 %s (元件名稱取自呼叫端傳入的 %q)，實際是 %q", releaseComponentTitleExpression, platformComponentName, create.With["title"])
	}
	if got := platformCallerInputs(t)["component_name"]; got != platformComponentName {
		t.Errorf("呼叫端傳入的 component_name 必須是 %q (Release 標題是 Platform v<版號>)，實際是 %q", platformComponentName, got)
	}
}

// spectra-scenario: delivery-pipelines / Do not deploy an outdated platform commit
// TestPlatformCDComparesVersionWithMain 確認 Platform CD 同樣要求被部署 commit 的平台版號等於 origin/main 宣告的版號：
// 呼叫端以 plain-text 讀 infra/platform/VERSION，reusable workflow 的 build 與 deploy 兩個 job 都比對 origin/main 的版號，
// 不相等就失敗 (比對的細節由 TestBackendCDRejectsVersionNotDeclaredOnMain 檢查，這裡確認平台的讀取方式也被涵蓋)；
// deploy 只在 build 成功後才執行 (build 失敗時不更新 stack)；
// 版號步驟先判斷 tag 是否已存在 (git rev-parse --verify，skip 模式下已存在就設定 SKIP=true)，之後才讀出 main 的版號並比對
// (只在沒有略過時比對，由 TestPlatformCDSkipsPublishedVersion 檢查)；
// deploy 重新比對的步驟排在取得 AWS 憑證與更新 stack 之前，失敗時不更新 stack。
func TestPlatformCDComparesVersionWithMain(t *testing.T) {
	inputs := platformCallerInputs(t)
	if inputs["version_format"] != platformVersionFormat || inputs["version_file"] != platformVersionFile {
		t.Fatalf("呼叫端必須以 %s 的方式讀取 %s，實際是 %q 與 %q", platformVersionFormat, platformVersionFile, inputs["version_format"], inputs["version_file"])
	}

	reusable, steps := loadBackendCD(t)
	for _, jobName := range []string{"build", "deploy"} {
		t.Run(jobName, func(t *testing.T) {
			guard := mainVersionGuard(t, jobName, steps[jobName])
			requireVersionMismatchFails(t, jobName, guard)
		})
	}
	if needs := jobNeeds(t, mustJob(t, reusable, "deploy"), "deploy"); !slices.Equal(needs, []string{"build"}) {
		t.Errorf("deploy job 必須只依賴 build：build 比對版號失敗時不能更新 stack，實際是 %q", needs)
	}

	// 版號步驟裡的先後順序：以單一 fetch 同時取得 main 與 tag、記下 MAIN_SHA、檢查 tag 是否已存在、skip 模式下設定 SKIP=true、從快照讀出 main 的版號、比對
	version := mustStepByID(t, steps["build"], "build", "version")
	if fetches := findCommands(version.Run, "git", "fetch"); len(fetches) != 1 {
		t.Errorf("版號步驟必須剛好只有一個 git fetch (同時取得 main 與所有 tag)，實際有 %d 個：%q", len(fetches), fetches)
	}
	fetchIndex := mainAndTagsFetchIndex(version.Run)
	snapshotIndex := mainSnapshotRevParseIndex(version.Run)
	checkIndex := tagCheckRevParseIndex(version.Run)
	skipIndex := commandIndex(version.Run, "SKIP=true")
	showIndex := commandIndex(version.Run, "git", "show", backendMainSnapshotVersionRef)
	mismatchIndex := commandIndex(version.Run, "[", "$VERSION", "!=", "$MAIN_VERSION", "]")
	if fetchIndex < 0 || snapshotIndex < 0 || checkIndex < 0 || skipIndex < 0 || showIndex < 0 || mismatchIndex < 0 ||
		fetchIndex > snapshotIndex || fetchIndex > checkIndex || snapshotIndex > showIndex || checkIndex > skipIndex || skipIndex > showIndex || showIndex > mismatchIndex {
		t.Errorf("版號步驟必須以單一 git fetch 同時取得 main 與 tag (位置 %d)，以 git rev-parse --verify 記下 MAIN_SHA (位置 %d)，檢查 tag 是否已存在 (refs/tags/ 位置 %d)，skip 模式下已存在就設定 SKIP=true (位置 %d)，之後才讀出 main 快照的版號 (git show 位置 %d) 並比對 (位置 %d)：略過時不會部署，不能先比對版號而讓它在略過之前失敗",
			fetchIndex, snapshotIndex, checkIndex, skipIndex, showIndex, mismatchIndex)
	}

	// deploy 重新比對 main 版號的步驟，排在取得 AWS 憑證與更新 stack 之前：版號不是 main 宣告的版號時，不會更新任何 stack
	deployGuard := mainVersionGuard(t, "deploy", steps["deploy"])
	credentials, ok := findStep(steps["deploy"], func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "aws-actions/configure-aws-credentials@")
	})
	if !ok || deployGuard.Index >= credentials.Index {
		t.Errorf("deploy job 重新比對 main 版號的步驟 (第 %d 個) 必須在取得 AWS 憑證的步驟之前", deployGuard.Index+1)
	}
	deploys := cloudFormationDeploys(steps["deploy"])
	if len(deploys) != 1 || deployGuard.Index >= deploys[0].Step.Index {
		t.Errorf("deploy job 重新比對 main 版號的步驟 (第 %d 個) 必須在更新 stack 的步驟之前", deployGuard.Index+1)
	}
}

// TestPlatformVersionFile 確認平台的版號檔 infra/platform/VERSION 是純文字：只有一行，是 X.Y.Z 三段版號，結尾有換行 (比照 Go 的 TestBackendGoVersionFile)。
// reusable workflow 以 plain-text 的方式讀它的第一行，格式不符時 CD 在建置之前就失敗。
func TestPlatformVersionFile(t *testing.T) {
	path, err := contract.RepoPath(platformVersionFile)
	if err != nil {
		t.Fatalf("找不到版號檔的位置：%v", err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("讀取版號檔 %s 失敗：%v", platformVersionFile, err)
	}
	text := string(content)
	version, hasNewline := strings.CutSuffix(text, "\n")
	if !hasNewline {
		t.Errorf("版號檔 %s 的結尾必須有換行，實際的內容是 %q", platformVersionFile, text)
	}
	if strings.Contains(version, "\n") {
		t.Errorf("版號檔 %s 只能有一行 (第一行就是版號)，實際的內容是 %q", platformVersionFile, text)
	}
	if !platformVersionPattern.MatchString(version) {
		t.Errorf("版號檔 %s 的版號必須是 X.Y.Z 三段版號，實際是 %q", platformVersionFile, version)
	}
}

// TestPlatformCDKeepsAccountIdentifiersOut 確認呼叫端不寫入帳號 ID 或任何 ARN：
// 沒有 12 位數字，也沒有 arn: 開頭的文字 (角色 ARN 由被呼叫的 reusable workflow 以 secrets.AWS_ACCOUNT_ID 組成)。
func TestPlatformCDKeepsAccountIdentifiersOut(t *testing.T) {
	caller := loadPlatformCaller(t)
	for _, text := range allTexts(caller.Document) {
		if accountIDDigits.MatchString(text) {
			t.Errorf("%s 不能出現 12 位數字 (可能是帳號 ID，以下內容已遮蔽連續數字，以免公開的 CI log 洩漏)：%q", caller.Path, redactDigits(text))
		}
		if strings.Contains(text, "arn:") {
			t.Errorf("%s 不能寫入 ARN (可能含帳號 ID)，實際出現在 %q", caller.Path, redactDigits(text))
		}
	}
}
