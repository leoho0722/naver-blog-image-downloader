package workflows

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// deploy_pages_test.go 看守部署 GitHub Pages 的 reusable workflow (deploy-pages.yml)：
// 它只能由 Web CD 在版號關卡之後呼叫，不會被 push 或手動執行直接觸發。

const (
	// deployPagesFile 是部署 GitHub Pages 的 reusable workflow 檔名，只由 Web CD (web-cd.yml) 的 pages job 呼叫。
	deployPagesFile = "deploy-pages.yml"
)

const (
	// deployPagesBuildJob 是建置 Pages artifact 的 job 名稱 (job 的 id)。
	deployPagesBuildJob = "build"
	// deployPagesBuildName 是 build job 的 name，也就是 Actions 畫面上顯示的名稱。
	deployPagesBuildName = "Build Pages artifact"
	// deployPagesDeployJob 是部署到 GitHub Pages 的 job 名稱 (job 的 id)，只能在 build 成功之後執行。
	deployPagesDeployJob = "deploy"
	// deployPagesDeployName 是 deploy job 的 name，也就是 Actions 畫面上顯示的名稱。
	deployPagesDeployName = "Deploy to GitHub Pages"
	// deployPagesEnvironmentName 是 deploy job 宣告的 environment 名稱，GitHub Pages 的部署只能經過這個 environment。
	deployPagesEnvironmentName = "github-pages"
	// deployPagesVerifyStepName 是 build job 裡確認 commit 位於 main 的步驟名稱，和 deploy-component.yml 的 build job 的同名步驟逐字相同。
	deployPagesVerifyStepName = "Verify commit is on main"
	// deployPagesRunAttemptOutput 是 run_attempt 輸出的名稱，deploy job 與 workflow_call 都用這個名稱。
	deployPagesRunAttemptOutput = "run_attempt"
	// deployPagesRunAttemptExpression 是 deploy job 輸出 run_attempt 的運算式，取自 github.run_attempt。
	deployPagesRunAttemptExpression = "${{ github.run_attempt }}"
	// deployPagesCallOutputExpression 是 on.workflow_call.outputs.run_attempt 的運算式，取自 deploy job 的輸出。
	deployPagesCallOutputExpression = "${{ jobs.deploy.outputs.run_attempt }}"
	// deployPagesCheckoutAction 是 checkout 步驟使用的 action 名稱，比對時再接上 @ (不含版本號)。
	deployPagesCheckoutAction = "actions/checkout"
	// deployPagesUploadAction 是上傳 Pages artifact 的 action 名稱，比對時再接上 @ (不含版本號)。
	deployPagesUploadAction = "actions/upload-pages-artifact"
	// deployPagesArtifactDir 是組好的 Pages artifact 資料夾，上傳的 path 必須是它，複製出來的 404.html 才會一起上傳。
	deployPagesArtifactDir = "pages-artifact"
	// deployPagesRefuseStepName 是 build 與 deploy 兩個 job 的第一個步驟名稱：版號關卡的判斷來自較早的一次執行時，拒絕建置與部署。
	deployPagesRefuseStepName = "Refuse a version check from an earlier attempt"
	// deployPagesVersionRunAttemptInput 是 on.workflow_call 唯一的輸入名稱：Web CD 的 version job (版號關卡) 是第幾次執行，呼叫端取自 version job 的輸出 run_attempt。
	deployPagesVersionRunAttemptInput = "version_run_attempt"
	// deployPagesVersionRunAttemptExpression 是 Refuse 步驟取得版號關卡執行次數的運算式：取自輸入 version_run_attempt。
	deployPagesVersionRunAttemptExpression = "${{ inputs.version_run_attempt }}"
	// deployPagesVersionRunAttemptEnvName 是 Refuse 步驟放版號關卡執行次數的環境變數名稱。
	deployPagesVersionRunAttemptEnvName = "VERSION_RUN_ATTEMPT"
	// deployPagesRunAttemptEnvName 是 Refuse 步驟放這次執行次數 (github.run_attempt) 的環境變數名稱。
	deployPagesRunAttemptEnvName = "RUN_ATTEMPT"
	// deployPagesRerunAllJobsText 是 Refuse 步驟失敗時，錯誤訊息必須提到的做法：改選 Re-run all jobs。
	deployPagesRerunAllJobsText = "Re-run all jobs"
)

// deployPagesInstallWords 是安裝套件的指令 (pnpm install)，用來找出安裝步驟。
var deployPagesInstallWords = []string{"pnpm", "install"}

// deployPagesBuildWords 是建置網站的指令 (pnpm build)，用來找出建置步驟。
var deployPagesBuildWords = []string{"pnpm", "build"}

// deployPagesAssembleWords 是把 index.html 複製成 404.html 的指令，用來找出組 artifact 的那一步。
var deployPagesAssembleWords = []string{"cp", deployPagesArtifactDir + "/index.html", deployPagesArtifactDir + "/404.html"}

// deployPagesSecretNames 是 workflow_call 宣告的 secret 名稱，已依字母順序排好：建置網站時用的 API 位址與階段。
var deployPagesSecretNames = []string{"VITE_API_BASE_URL", "VITE_API_STAGE"}

// deployPagesBuildPermissions 是 build job 唯一允許的權限：只讀取 repo 內容，以及從 GitHub Packages 安裝套件。
var deployPagesBuildPermissions = map[string]string{"contents": "read", "packages": "read"}

// deployPagesDeployPermissions 是 deploy job 唯一允許的權限：部署 GitHub Pages 與申請 OIDC token。
var deployPagesDeployPermissions = map[string]string{"pages": "write", "id-token": "write"}

// deployPagesRefuseEnv 是 Refuse 步驟的環境變數，剛好這兩個：版號關卡的執行次數取自輸入 version_run_attempt，這次的執行次數取自 github.run_attempt。
var deployPagesRefuseEnv = map[string]string{
	deployPagesVersionRunAttemptEnvName: deployPagesVersionRunAttemptExpression,
	deployPagesRunAttemptEnvName:        deployPagesRunAttemptExpression,
}

// deployPagesRefuseCase 是 Refuse 步驟行為測試的一組環境變數與預期結果。
type deployPagesRefuseCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// versionRunAttempt 是環境變數 VERSION_RUN_ATTEMPT 的值，也就是版號關卡 (Web CD 的 version job) 的執行次數。
	versionRunAttempt string
	// runAttempt 是環境變數 RUN_ATTEMPT 的值，也就是這次執行的次數 (github.run_attempt)。
	runAttempt string
	// wantPass 表示預期腳本以結束碼 0 通過；false 表示預期以 ::error:: 失敗並要求改選 Re-run all jobs。
	wantPass bool
}

// deployPagesRefuseCases 是 Refuse 步驟行為測試的案例：兩者相同才通過，不同或空白都失敗。
// 「只重跑失敗的 job」的案例對應 spec 的範例：web-v1.8.3 發布之後，只重跑 web 1.8.2 那次執行失敗的 Pages job，版號關卡仍是第 1 次、這次是第 2 次。
var deployPagesRefuseCases = []deployPagesRefuseCase{
	{"版號關卡與這次都是第 1 次 (第一次執行)", "1", "1", true},
	{"版號關卡與這次都是第 2 次 (重跑全部的 job)", "2", "2", true},
	{"版號關卡是第 1 次、這次是第 2 次 (只重跑失敗的 job)", "1", "2", false},
	{"版號關卡是第 2 次、這次是第 1 次 (兩者不同就失敗，不只擋舊的)", "2", "1", false},
	{"版號關卡的執行次數是空字串 (沒有收到)", "", "1", false},
	{"版號關卡的執行次數只有空白字元", " ", "1", false},
}

// deployPagesLoadSteps 載入 deploy-pages.yml，並解析 build 與 deploy 兩個 job 的步驟 (回傳的 map 以 job 名稱為鍵)。
// job 或步驟的欄位不對時讓測試立刻失敗。
func deployPagesLoadSteps(t *testing.T) (*contract.Workflow, map[string][]stepView) {
	t.Helper()
	workflow := loadWorkflowFile(t, deployPagesFile)
	steps := make(map[string][]stepView, 2)
	for _, name := range []string{deployPagesBuildJob, deployPagesDeployJob} {
		steps[name] = jobSteps(t, mustJob(t, workflow, name), name)
	}
	return workflow, steps
}

// deployPagesStepRunning 回傳第一個執行了 words 開頭指令的步驟 (例如 pnpm install)；找不到時第二個回傳值是 false。
func deployPagesStepRunning(steps []stepView, words ...string) (stepView, bool) {
	return findStep(steps, func(step stepView) bool { return len(findCommands(step.Run, words...)) > 0 })
}

// spectra-scenario: delivery-pipelines / Do not deploy GitHub Pages directly from a push
// TestDeployPagesWorkflowIsOnlyCallable 確認 deploy-pages.yml 只能被 workflow_call 呼叫，不會被任何事件直接觸發：
//   - on 只有 workflow_call，沒有 push 與 workflow_dispatch，所以 push 到 main 不會直接部署 GitHub Pages，手動執行也不行；
//   - workflow 層級與各 job 都沒有 concurrency，序列化由呼叫端 Web CD 負責，兩邊都設會互相卡死；
//   - workflow 層級的 permissions 是 {}，權限由各 job 自己宣告；
//   - job 只有 build 與 deploy 兩個，依序排列，任何新增的 job 都要補上來源條件與測試。
func TestDeployPagesWorkflowIsOnlyCallable(t *testing.T) {
	workflow := loadWorkflowFile(t, deployPagesFile)

	triggers, ok := workflow.Triggers()
	if !ok {
		t.Fatalf("%s 沒有 on 觸發設定", deployPagesFile)
	}
	if keys := mappingKeys(triggers); !slices.Equal(keys, []string{"workflow_call"}) {
		t.Errorf("%s 的 on 只能有 workflow_call，實際的觸發事件是 %q：push 到 main 不能直接部署 GitHub Pages，手動執行 (workflow_dispatch) 也會繞過版號關卡", deployPagesFile, keys)
	}
	if _, has := contract.Lookup(workflow.Document, "concurrency"); has {
		t.Errorf("%s 不能有 workflow 層級的 concurrency：序列化由呼叫端 Web CD 負責，兩邊都設會互相卡死", deployPagesFile)
	}
	grants, present := permissionsOf(t, workflow.Document, deployPagesFile)
	if !present || len(grants) != 0 {
		t.Errorf("%s 的 workflow 層級 permissions 必須是 {} (各 job 自己宣告需要的權限)，實際是 %v (有寫 permissions：%v)", deployPagesFile, grants, present)
	}

	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("取得 %s 的 job 清單失敗：%v", deployPagesFile, err)
	}
	if want := []string{deployPagesBuildJob, deployPagesDeployJob}; !slices.Equal(names, want) {
		t.Errorf("%s 的 job 必須依序是 %q，實際是 %q", deployPagesFile, want, names)
	}
	for _, name := range names {
		if _, has := contract.Lookup(mustJob(t, workflow, name), "concurrency"); has {
			t.Errorf("job %s 不能有自己的 concurrency：序列化要以整個 run 為單位，設在呼叫端 Web CD 的 workflow 層級", name)
		}
	}
}

// TestDeployPagesWorkflowCallInterface 確認 deploy-pages.yml 對呼叫端 Web CD 的介面：
//   - inputs 剛好一個 version_run_attempt，必填、型別是 string、沒有預設值：Web CD 的 version job (版號關卡) 是第幾次執行，呼叫端取自 version job 的輸出 run_attempt；
//     兩個 job 的第一個步驟拿它和這次的 github.run_attempt 比對 (見 TestDeployPagesRefusesVersionCheckFromEarlierAttempt)，網站內容仍然只來自觸發的 commit，呼叫端不能傳入其他參數；
//   - secrets 只有 VITE_API_BASE_URL 與 VITE_API_STAGE，呼叫端必須以同名的 secrets 運算式指名傳入；
//   - outputs 只有 run_attempt，值取自 deploy job 的輸出，Web CD 靠它判斷是不是只重跑了 release。
func TestDeployPagesWorkflowCallInterface(t *testing.T) {
	workflow := loadWorkflowFile(t, deployPagesFile)

	wantInputs := map[string]reusableDeclaration{deployPagesVersionRunAttemptInput: {Required: true, HasDefault: false, Type: "string"}}
	if inputs := workflowCallDeclarations(workflow, "inputs"); !maps.Equal(inputs, wantInputs) {
		t.Errorf("%s 的 on.workflow_call.inputs 必須剛好是 %v (只有必填、沒有預設值的字串輸入 %s)，實際是 %v", deployPagesFile, wantInputs, deployPagesVersionRunAttemptInput, inputs)
	}
	if secrets := slices.Sorted(maps.Keys(workflowCallDeclarations(workflow, "secrets"))); !slices.Equal(secrets, deployPagesSecretNames) {
		t.Errorf("%s 的 on.workflow_call.secrets 必須依序是 %q，實際是 %q", deployPagesFile, deployPagesSecretNames, secrets)
	}
	outputs, _ := contract.Lookup(workflow.Document, "on", "workflow_call", "outputs")
	if got := mappingKeys(outputs); !slices.Equal(got, []string{deployPagesRunAttemptOutput}) {
		t.Errorf("%s 的 on.workflow_call.outputs 必須只有 %s，實際是 %q", deployPagesFile, deployPagesRunAttemptOutput, got)
	}
	if value, _ := textAt(outputs, deployPagesRunAttemptOutput, "value"); value != deployPagesCallOutputExpression {
		t.Errorf("%s 的 on.workflow_call.outputs.%s.value 必須是 %s，實際是 %q", deployPagesFile, deployPagesRunAttemptOutput, deployPagesCallOutputExpression, value)
	}
}

// TestDeployPagesBuildJobPermissionsAndCheckout 確認 build job 的名稱、權限與 checkout：
//   - name 是 Build Pages artifact；
//   - 權限只有 contents: read 與 packages: read，沒有任何 write，也沒有 id-token，建置過程拿不到部署相關的權限；
//   - 第一個步驟是 Refuse a version check from an earlier attempt (見 TestDeployPagesRefusesVersionCheckFromEarlierAttempt)，第二個步驟 checkout 的是觸發端 CI 驗證過的 commit (不是 main 最新的 commit)，
//     而且取完整歷史 (fetch-depth: 0)，才能判斷它是否在 main 上；
//   - 緊接在 checkout 之後的步驟確認 commit 位於 main，內容由 requireMainCommitVerified 檢查 (傳入去掉第一個步驟之後的步驟)。
func TestDeployPagesBuildJobPermissionsAndCheckout(t *testing.T) {
	workflow, steps := deployPagesLoadSteps(t)
	build := mustJob(t, workflow, deployPagesBuildJob)

	if name, _ := textAt(build, "name"); name != deployPagesBuildName {
		t.Errorf("build job 的 name 必須是 %s，實際是 %q", deployPagesBuildName, name)
	}
	grants, present := permissionsOf(t, build, "job "+deployPagesBuildJob)
	if !present || !maps.Equal(grants, deployPagesBuildPermissions) {
		t.Errorf("build job 的 permissions 必須只有 %v，實際是 %v (有寫 permissions：%v)", deployPagesBuildPermissions, grants, present)
	}
	buildSteps := steps[deployPagesBuildJob]
	if len(buildSteps) == 0 {
		t.Fatalf("job %s 沒有任何步驟", deployPagesBuildJob)
	}
	// 第一個步驟是 Refuse，不是 checkout，requireMainCommitVerified 只看 checkout 與確認 main 這兩個步驟，所以從第二個步驟開始傳；
	// persist-credentials 由 TestDeployPagesCheckoutKeepsNoCredentials 檢查，這裡傳 false 不重複要求
	requireMainCommitVerified(t, deployPagesBuildJob, buildSteps[1:], false)
}

// TestDeployPagesVerifyCommitIsIdenticalToComponent 確認 build job 的 Verify commit is on main 步驟，和 deploy-component.yml 的 build job 的同名步驟一樣。
// run 腳本逐字相同 (連註解也一樣)，環境變數與 if 也相同：這段腳本決定 commit 是否位於 main，兩份分岔就等於兩套標準。
// 比對的對象直接從 deploy-component.yml 讀出來，腳本內容不寫死在測試裡。
func TestDeployPagesVerifyCommitIsIdenticalToComponent(t *testing.T) {
	_, steps := deployPagesLoadSteps(t)
	_, componentSteps := loadDeployComponentSteps(t)

	pages := mustStepByName(t, steps[deployPagesBuildJob], deployPagesBuildJob, deployPagesVerifyStepName)
	component := mustStepByName(t, componentSteps["build"], "build", deployPagesVerifyStepName)
	if component.Run == "" {
		t.Fatalf("%s 的 build job 裡的 %s 不是 run 步驟，無法拿來比對", backendDeployWorkflowFile, deployPagesVerifyStepName)
	}
	if pages.Run != component.Run {
		t.Errorf("%s 的 build job 與 %s 的 build job 裡的 %s 步驟，run 腳本必須逐字相同 (連註解也一樣)\n%s 的腳本：\n%s\n%s 的腳本：\n%s",
			deployPagesFile, backendDeployWorkflowFile, deployPagesVerifyStepName,
			deployPagesFile, redactDigits(pages.Run), backendDeployWorkflowFile, redactDigits(component.Run))
	}
	if !maps.Equal(pages.Env, component.Env) {
		t.Errorf("%s 的 build job 裡的 %s 步驟，環境變數必須和 %s 相同：實際是 %v，對照的是 %v", deployPagesFile, deployPagesVerifyStepName, backendDeployWorkflowFile, pages.Env, component.Env)
	}
	if pages.If != component.If {
		t.Errorf("%s 的 build job 裡的 %s 步驟，if 必須和 %s 相同：實際是 %q，對照的是 %q", deployPagesFile, deployPagesVerifyStepName, backendDeployWorkflowFile, pages.If, component.If)
	}
}

// TestDeployPagesVerifyCommitRunsBeforeInstall 確認 Verify commit is on main 緊接在 checkout 之後 (build job 的步驟依序是 Refuse、Checkout、Verify，所以是第 3 個步驟)，
// 而且排在安裝套件 (pnpm install) 之前。
// 安裝套件會執行 checkout 下來的 commit 裡的腳本 (套件的安裝腳本)，所以必須先確認這個 commit 位於 main，才能讓它執行任何程式。
func TestDeployPagesVerifyCommitRunsBeforeInstall(t *testing.T) {
	_, steps := deployPagesLoadSteps(t)
	build := steps[deployPagesBuildJob]

	verify := mustStepByName(t, build, deployPagesBuildJob, deployPagesVerifyStepName)
	if verify.Index != 2 {
		t.Errorf("job %s 的 %s 必須緊接在 checkout 之後 (第 3 個步驟：第 1 個是 %s，第 2 個是 checkout)，實際是第 %d 個步驟", deployPagesBuildJob, deployPagesVerifyStepName, deployPagesRefuseStepName, verify.Index+1)
	}
	install, found := deployPagesStepRunning(build, deployPagesInstallWords...)
	if !found {
		t.Fatalf("job %s 沒有執行 pnpm install 的步驟，無法確認 %s 排在安裝套件之前", deployPagesBuildJob, deployPagesVerifyStepName)
	}
	if verify.Index >= install.Index {
		t.Errorf("job %s 的 %s (第 %d 個步驟) 必須排在安裝套件 (第 %d 個步驟) 之前", deployPagesBuildJob, deployPagesVerifyStepName, verify.Index+1, install.Index+1)
	}
}

// TestDeployPagesBuildReadsDeclaredSecrets 確認建置網站的步驟 (pnpm build) 以同名的 secrets 運算式取得 VITE_API_BASE_URL 與 VITE_API_STAGE。
// 宣告了卻沒有傳進建置，建好的網站就讀不到它，宣告與用途要對得上。
func TestDeployPagesBuildReadsDeclaredSecrets(t *testing.T) {
	_, steps := deployPagesLoadSteps(t)
	built, found := deployPagesStepRunning(steps[deployPagesBuildJob], deployPagesBuildWords...)
	if !found {
		t.Fatalf("job %s 沒有執行 pnpm build 的步驟", deployPagesBuildJob)
	}
	for _, name := range deployPagesSecretNames {
		if want := "${{ secrets." + name + " }}"; built.Env[name] != want {
			t.Errorf("建置步驟 (%s) 的環境變數 %s 必須是 %s，實際是 %q：宣告了卻沒有傳進建置，建好的網站就讀不到它", redactDigits(built.Name), name, want, built.Env[name])
		}
	}
}

// deployPagesBasePath 是正式網站的路徑前綴：網站在自訂網域 https://naver-blog.leoho.app 的根目錄。
const deployPagesBasePath = "/"

// spectra-scenario: web-app-foundation / Production build uses root base path
//
// TestDeployPagesBuildUsesRootBasePath 確認建置網站的步驟明確把 VITE_BASE_PATH 設成根目錄。
// 值是別的路徑 (例如 repo 名稱) 時，自訂網域上的 JS 與 CSS 都會是 404，網站只剩空白頁；
// 這裡只檢查 workflow 的設定；建置結果實際引用 /assets/ 沒有自動檢查，切換網域時以人工確認一次。
func TestDeployPagesBuildUsesRootBasePath(t *testing.T) {
	_, steps := deployPagesLoadSteps(t)
	built, found := deployPagesStepRunning(steps[deployPagesBuildJob], deployPagesBuildWords...)
	if !found {
		t.Fatalf("job %s 沒有執行 pnpm build 的步驟", deployPagesBuildJob)
	}
	if got := built.Env["VITE_BASE_PATH"]; got != deployPagesBasePath {
		t.Errorf("建置步驟的 VITE_BASE_PATH 必須是 %q (網站在自訂網域的根目錄)，實際是 %q：路徑不對時，網站的 JS 與 CSS 都會是 404", deployPagesBasePath, got)
	}
}

// deployPagesRequireSettingsStepName 是建置前確認兩個 API 設定都有值的步驟名稱。
const deployPagesRequireSettingsStepName = "Require API settings"

// deployPagesRequireSettingsCase 是 Require API settings 步驟行為測試的一組設定值與預期結果。
type deployPagesRequireSettingsCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// baseURL 是環境變數 VITE_API_BASE_URL 的值。
	baseURL string
	// stage 是環境變數 VITE_API_STAGE 的值。
	stage string
	// wantMissing 是預期列在錯誤訊息裡的缺少名稱；空的表示預期通過。
	wantMissing []string
}

// deployPagesRequireSettingsCases 是 Require API settings 步驟的行為案例：兩個都有值才通過，缺哪個就只列哪個的名稱，只有空白字元也算沒有值。
var deployPagesRequireSettingsCases = []deployPagesRequireSettingsCase{
	{"兩個都有值", "https://api.example.invalid", "prodstage", nil},
	{"缺 API 位址", "", "prodstage", []string{"VITE_API_BASE_URL"}},
	{"缺 stage", "https://api.example.invalid", "", []string{"VITE_API_STAGE"}},
	{"兩個都缺", "", "", []string{"VITE_API_BASE_URL", "VITE_API_STAGE"}},
	{"API 位址只有空白字元", " \t", "prodstage", []string{"VITE_API_BASE_URL"}},
}

// TestDeployPagesRequiresAPISettingsBeforeInstall 確認 build job 在安裝套件之前，以 Require API settings 步驟確認兩個 API 設定都有值。
// workflow_call 的 required: true 只確認呼叫端有傳入這個名稱，repo 的 secret 沒有設定或改名時，傳進來的是空字串；
// 少了這一步，網站會在連不到後端的情況下部署並建立 tag，補設 secret 後重跑又會因 tag 已存在而略過。
// 這一步的環境變數只能是這兩個 secret，而且要排在 Verify commit is on main 之後、安裝套件之前 (在執行任何第三方程式之前就停下)。
func TestDeployPagesRequiresAPISettingsBeforeInstall(t *testing.T) {
	_, steps := deployPagesLoadSteps(t)
	build := steps[deployPagesBuildJob]

	require := mustStepByName(t, build, deployPagesBuildJob, deployPagesRequireSettingsStepName)
	verify := mustStepByName(t, build, deployPagesBuildJob, deployPagesVerifyStepName)
	install, found := deployPagesStepRunning(build, deployPagesInstallWords...)
	if !found {
		t.Fatalf("job %s 沒有執行 pnpm install 的步驟", deployPagesBuildJob)
	}
	if require.Index <= verify.Index || require.Index >= install.Index {
		t.Errorf("job %s 的 %s (第 %d 個步驟) 必須排在 %s (第 %d 個步驟) 之後、安裝套件 (第 %d 個步驟) 之前", deployPagesBuildJob, deployPagesRequireSettingsStepName, require.Index+1, deployPagesVerifyStepName, verify.Index+1, install.Index+1)
	}
	want := map[string]string{}
	for _, name := range deployPagesSecretNames {
		want[name] = "${{ secrets." + name + " }}"
	}
	if !maps.Equal(require.Env, want) {
		t.Errorf("%s 的環境變數必須剛好是 %v，實際是 %v", deployPagesRequireSettingsStepName, want, require.Env)
	}
}

// TestDeployPagesRequireAPISettingsChecksValues 以 bash 實際執行 Require API settings 步驟的腳本：
// 兩個都有值才以結束碼 0 通過；缺任何一個就以一行 ::error:: 失敗，訊息只列缺少的名稱，而且任何輸出都不能出現設定的值。
func TestDeployPagesRequireAPISettingsChecksValues(t *testing.T) {
	tools := requireScriptTools(t)
	_, steps := deployPagesLoadSteps(t)
	require := mustStepByName(t, steps[deployPagesBuildJob], deployPagesBuildJob, deployPagesRequireSettingsStepName)
	if require.Run == "" {
		t.Fatalf("%s 不是 run 步驟，無法執行它的腳本", deployPagesRequireSettingsStepName)
	}
	for _, c := range deployPagesRequireSettingsCases {
		t.Run(c.name, func(t *testing.T) {
			// 借用 runValidateInputs：它只是在暫存目錄裡以 bash 執行腳本、收集結束碼與輸出，和驗證輸入無關
			result := runValidateInputs(t, tools.bash, require.Run, map[string]string{
				"VITE_API_BASE_URL": c.baseURL,
				"VITE_API_STAGE":    c.stage,
			})
			for _, line := range slices.Concat(result.Stdout, splitLines(result.Stderr)) {
				for _, value := range []string{c.baseURL, c.stage} {
					if strings.TrimSpace(value) != "" && strings.Contains(line, value) {
						t.Errorf("輸出不能出現設定的值 %q，實際的一行是 %q", value, line)
					}
				}
			}
			if len(c.wantMissing) == 0 {
				if result.ExitCode != 0 {
					t.Fatalf("兩個設定都有值，必須以結束碼 0 通過，實際：%s", result)
				}
				return
			}
			if result.ExitCode == 0 {
				t.Fatalf("缺少 %v，必須失敗，實際以結束碼 0 通過：%s", c.wantMissing, result)
			}
			requireOutputLines(t, result, "error")
			for _, name := range deployPagesSecretNames {
				listed := strings.Contains(result.Stdout[0], name)
				if wanted := slices.Contains(c.wantMissing, name); listed != wanted {
					t.Errorf("錯誤訊息列不列出 %s 必須是 %v (只列缺少的名稱)，實際的訊息是 %q", name, wanted, result.Stdout[0])
				}
			}
		})
	}
}

// deployPagesDeployAction 是部署 GitHub Pages 的 action 名稱，比對時再接上 @ (不含版本號)。
const deployPagesDeployAction = "actions/deploy-pages"

// deployPagesArtifactName 是 Pages artifact 的名稱：帶上這次是第幾次執行，「Re-run all jobs」再上傳一次時不會和上一次的同名。
const deployPagesArtifactName = "github-pages-${{ github.run_attempt }}"

// TestDeployPagesArtifactNameIsPerAttempt 確認上傳與部署的 Pages artifact 名稱相同，而且帶執行次數。
// 「Re-run all jobs」沿用同一個 run，build 會再上傳一次 artifact；名稱都是預設的 github-pages 時，
// actions/deploy-pages 會找到兩個同名 artifact 而失敗 (Multiple artifacts named "github-pages" were unexpectedly found)，
// 文件要求的重跑做法就無法部署。名稱帶上 github.run_attempt，每次執行只部署自己上傳的那一份。
// spectra-scenario: delivery-pipelines / Refuse to deploy GitHub Pages with a version check from an earlier attempt
func TestDeployPagesArtifactNameIsPerAttempt(t *testing.T) {
	_, steps := deployPagesLoadSteps(t)

	upload, found := findStep(steps[deployPagesBuildJob], func(step stepView) bool { return strings.HasPrefix(step.Uses, deployPagesUploadAction+"@") })
	if !found {
		t.Fatalf("job %s 沒有上傳 Pages artifact 的步驟 (%s)", deployPagesBuildJob, deployPagesUploadAction)
	}
	deploy, found := findStep(steps[deployPagesDeployJob], func(step stepView) bool { return strings.HasPrefix(step.Uses, deployPagesDeployAction+"@") })
	if !found {
		t.Fatalf("job %s 沒有部署 GitHub Pages 的步驟 (%s)", deployPagesDeployJob, deployPagesDeployAction)
	}
	if got := upload.With["name"]; got != deployPagesArtifactName {
		t.Errorf("上傳 Pages artifact 的 name 必須是 %s (每次執行各用一個名稱)，實際是 %q：沒寫時是預設的 github-pages，Re-run all jobs 會上傳第二份同名的 artifact，部署因找到兩份而失敗", deployPagesArtifactName, got)
	}
	if got := deploy.With["artifact_name"]; got != deployPagesArtifactName {
		t.Errorf("部署 GitHub Pages 的 artifact_name 必須是 %s，和上傳的 name 相同，實際是 %q", deployPagesArtifactName, got)
	}
}

// TestDeployPagesBuildAssemblesSPAFallback 確認組 artifact 的步驟仍把 index.html 複製成 404.html。
// GitHub Pages 對未匹配的路徑回 404.html，複製之後 React Router 才接得到直接輸入或重新整理的網址。
// 複製必須排在建置 (pnpm build) 之後、上傳之前，而且上傳的資料夾就是 pages-artifact，404.html 才會一起上傳。
func TestDeployPagesBuildAssemblesSPAFallback(t *testing.T) {
	_, steps := deployPagesLoadSteps(t)
	build := steps[deployPagesBuildJob]

	assembled, found := deployPagesStepRunning(build, deployPagesAssembleWords...)
	if !found {
		t.Fatalf("job %s 沒有把 index.html 複製成 404.html 的步驟 (指令 %q)：少了它，直接輸入或重新整理的網址會回 GitHub Pages 的 404 頁", deployPagesBuildJob, deployPagesAssembleWords)
	}
	built, found := deployPagesStepRunning(build, deployPagesBuildWords...)
	if !found {
		t.Fatalf("job %s 沒有執行 pnpm build 的步驟", deployPagesBuildJob)
	}
	upload, found := findStep(build, func(step stepView) bool { return strings.HasPrefix(step.Uses, deployPagesUploadAction+"@") })
	if !found {
		t.Fatalf("job %s 沒有上傳 Pages artifact 的步驟 (%s)", deployPagesBuildJob, deployPagesUploadAction)
	}
	if assembled.Index <= built.Index {
		t.Errorf("複製 404.html 的步驟 (第 %d 個步驟) 必須排在 pnpm build (第 %d 個步驟) 之後，否則還沒有 index.html", assembled.Index+1, built.Index+1)
	}
	if assembled.Index >= upload.Index {
		t.Errorf("複製 404.html 的步驟 (第 %d 個步驟) 必須排在上傳 (第 %d 個步驟) 之前，否則 404.html 不會被上傳", assembled.Index+1, upload.Index+1)
	}
	if got := upload.With["path"]; got != deployPagesArtifactDir {
		t.Errorf("上傳的 path 必須是 %s，也就是複製 404.html 的資料夾，實際是 %q", deployPagesArtifactDir, got)
	}
}

// TestDeployPagesDeployJobSettings 確認 deploy job 的設定：
//   - name 是 Deploy to GitHub Pages；
//   - 權限只有 pages: write 與 id-token: write，部署 Pages 與申請 OIDC token 所需的權限，其他一律沒有；
//   - environment 的 name 是 github-pages；
//   - needs 只有 build，build 失敗就不部署；
//   - 輸出 run_attempt，值是 github.run_attempt，讓 Web CD 判斷是不是只重跑了 release。
func TestDeployPagesDeployJobSettings(t *testing.T) {
	workflow := loadWorkflowFile(t, deployPagesFile)
	deploy := mustJob(t, workflow, deployPagesDeployJob)

	if name, _ := textAt(deploy, "name"); name != deployPagesDeployName {
		t.Errorf("deploy job 的 name 必須是 %s，實際是 %q", deployPagesDeployName, name)
	}
	grants, present := permissionsOf(t, deploy, "job "+deployPagesDeployJob)
	if !present || !maps.Equal(grants, deployPagesDeployPermissions) {
		t.Errorf("deploy job 的 permissions 必須只有 %v，實際是 %v (有寫 permissions：%v)", deployPagesDeployPermissions, grants, present)
	}
	if environment, _ := textAt(deploy, "environment", "name"); environment != deployPagesEnvironmentName {
		t.Errorf("deploy job 的 environment.name 必須是 %s，實際是 %q：GitHub Pages 的部署只能經過這個 environment", deployPagesEnvironmentName, environment)
	}
	if needs := jobNeeds(t, deploy, deployPagesDeployJob); !slices.Equal(needs, []string{deployPagesBuildJob}) {
		t.Errorf("deploy job 必須依賴 %s (build 失敗就不部署)，實際的 needs 是 %q", deployPagesBuildJob, needs)
	}
	if output, _ := textAt(deploy, "outputs", deployPagesRunAttemptOutput); output != deployPagesRunAttemptExpression {
		t.Errorf("deploy job 的輸出 %s 必須是 %s，實際是 %q", deployPagesRunAttemptOutput, deployPagesRunAttemptExpression, output)
	}
}

// TestDeployPagesRefusesVersionCheckFromEarlierAttempt 確認 build 與 deploy 兩個 job 的第一個步驟，都是 Refuse a version check from an earlier attempt：
//   - 是 run 步驟，不能呼叫 action，沒有 if、沒有 continue-on-error，每次都執行，失敗就讓整個 job 失敗 (不建置也不部署)；
//   - env 剛好兩個：VERSION_RUN_ATTEMPT 取自輸入 version_run_attempt (版號關卡是第幾次執行)，RUN_ATTEMPT 取自 github.run_attempt (這次是第幾次執行)；
//     run 裡不直接展開任何 ${{ }} 運算式，值一律以 env 傳入；
//   - 腳本在兩者不同時輸出 ::error:: 並以 exit 1 結束，沒有 || true 之類的放行寫法；
//   - build 與 deploy 兩份 run 逐字相同 (連註解也一樣)：GitHub Actions 的步驟之間不能共用腳本，所以各留一份，改一邊要兩邊一起改。
//
// 兩個 job 都要檢查：只有 deploy 失敗時，「Re-run failed jobs」可能只重跑 deploy、沿用舊的 artifact。
// 腳本實際比較的結果 (相同通過、不同或空白失敗) 由 TestDeployPagesRefuseStepComparesAttempts 執行腳本檢查。
//
// spectra-scenario: delivery-pipelines / Refuse to deploy GitHub Pages with a version check from an earlier attempt
func TestDeployPagesRefusesVersionCheckFromEarlierAttempt(t *testing.T) {
	_, steps := deployPagesLoadSteps(t)

	// refuseSteps 是兩個 job 各自的第一個步驟 (名稱與內容都對的才放進來)，鍵是 job 名稱。
	refuseSteps := make(map[string]stepView, 2)
	for _, jobName := range []string{deployPagesBuildJob, deployPagesDeployJob} {
		jobStepList := steps[jobName]
		if len(jobStepList) == 0 {
			t.Fatalf("job %s 沒有任何步驟", jobName)
		}
		step := jobStepList[0]
		if step.Name != deployPagesRefuseStepName {
			t.Errorf("job %s 的第一個步驟必須是 %s (在 checkout、建置與部署之前先確認版號關卡是這次執行的判斷)，實際是 %q", jobName, deployPagesRefuseStepName, redactDigits(step.Name))
			continue
		}
		if step.Uses != "" || step.Run == "" {
			t.Errorf("job %s 的 %s 必須是 run 步驟，不能呼叫 action (uses：%q)", jobName, deployPagesRefuseStepName, step.Uses)
			continue
		}
		if step.If != "" {
			t.Errorf("job %s 的 %s 不能有 if (每次都要確認)，實際是 %q", jobName, deployPagesRefuseStepName, step.If)
		}
		if step.ContinueOnError != "" {
			t.Errorf("job %s 的 %s 不能設 continue-on-error (%s)：版號關卡不是這次執行的判斷時，job 必須失敗", jobName, deployPagesRefuseStepName, step.ContinueOnError)
		}
		if !maps.Equal(step.Env, deployPagesRefuseEnv) {
			t.Errorf("job %s 的 %s 的 env 必須剛好是 %v，實際是 %v", jobName, deployPagesRefuseStepName, deployPagesRefuseEnv, step.Env)
		}
		if strings.Contains(step.Run, "${{") {
			t.Errorf("job %s 的 %s 的 run 不能展開 ${{ }} 運算式 (值一律以 env 傳入，不讓運算式的內容變成腳本的一部分)", jobName, deployPagesRefuseStepName)
		}
		if !strings.Contains(step.Run, "::error::") {
			t.Errorf("job %s 的 %s 在版號關卡不是這次執行的判斷時，必須輸出 ::error::", jobName, deployPagesRefuseStepName)
		}
		if commandIndex(step.Run, "exit", "1") < 0 {
			t.Errorf("job %s 的 %s 在版號關卡不是這次執行的判斷時，必須以 exit 1 結束", jobName, deployPagesRefuseStepName)
		}
		if commandIndex(step.Run, "true") >= 0 || commandIndex(step.Run, ":") >= 0 {
			t.Errorf("job %s 的 %s 不能以 || true 之類的寫法放行", jobName, deployPagesRefuseStepName)
		}
		refuseSteps[jobName] = step
	}

	build, deploy := refuseSteps[deployPagesBuildJob], refuseSteps[deployPagesDeployJob]
	if len(refuseSteps) == 2 && build.Run != deploy.Run {
		t.Errorf("%s 的 build job 與 deploy job 裡的 %s 步驟，run 腳本必須逐字相同 (連註解也一樣)\nbuild job 的腳本：\n%s\ndeploy job 的腳本：\n%s",
			deployPagesFile, deployPagesRefuseStepName, redactDigits(build.Run), redactDigits(deploy.Run))
	}
}

// spectra-scenario: delivery-pipelines / Refuse to deploy GitHub Pages with a version check from an earlier attempt / Re-running only the failed Pages job after web-v1.8.3 was released
// TestDeployPagesRefuseStepComparesAttempts 實際以 bash 執行 Refuse a version check from an earlier attempt 的 run 腳本 (從 workflow 讀出，不寫死在測試裡)，build 與 deploy 兩個 job 各執行一次，
// 確認版號關卡的執行次數 (VERSION_RUN_ATTEMPT) 與這次的執行次數 (RUN_ATTEMPT) 的比較結果 (案例見 deployPagesRefuseCases)：
//   - 兩者相同 (例如都是 1，或重跑全部的 job 時都是 2)：結束碼 0，不輸出任何 workflow 命令 (沒有 ::error::)；
//   - 兩者不同 (只重跑失敗的 job，版號關卡仍是較早一次執行的判斷) 或版號關卡的執行次數是空白：結束碼不是 0，標準輸出剛好一行 ::error::，而且說明要改選 Re-run all jobs。
//
// 需要 bash，找不到時以 t.Skip 寫出原因 (結構檢查見 TestDeployPagesRefusesVersionCheckFromEarlierAttempt，仍會執行)。
func TestDeployPagesRefuseStepComparesAttempts(t *testing.T) {
	tools := requireScriptTools(t)
	_, steps := deployPagesLoadSteps(t)

	for _, jobName := range []string{deployPagesBuildJob, deployPagesDeployJob} {
		refuse := mustStepByName(t, steps[jobName], jobName, deployPagesRefuseStepName)
		if refuse.Run == "" {
			t.Fatalf("job %s 的 %s 不是 run 步驟，無法執行它的腳本", jobName, deployPagesRefuseStepName)
		}
		t.Run(jobName, func(t *testing.T) {
			for _, c := range deployPagesRefuseCases {
				t.Run(c.name, func(t *testing.T) {
					// 借用 runValidateInputs：它只是在暫存目錄裡以 bash 執行腳本、收集結束碼與輸出，和驗證輸入無關
					result := runValidateInputs(t, tools.bash, refuse.Run, map[string]string{
						deployPagesVersionRunAttemptEnvName: c.versionRunAttempt,
						deployPagesRunAttemptEnvName:        c.runAttempt,
					})
					if c.wantPass {
						if result.ExitCode != 0 {
							t.Fatalf("版號關卡的執行次數 %q 等於這次的 %q，必須以結束碼 0 通過，實際：%s", c.versionRunAttempt, c.runAttempt, result)
						}
						for _, line := range slices.Concat(result.Stdout, splitLines(result.Stderr)) {
							if startsWithCommandKey(line) {
								t.Errorf("通過時不能輸出 workflow 命令 (以 %s 開頭的行)，實際是 %q", commandKey, line)
							}
						}
						return
					}
					if result.ExitCode == 0 {
						t.Fatalf("版號關卡的執行次數 %q 和這次的 %q 不同，必須失敗，實際以結束碼 0 通過：%s", c.versionRunAttempt, c.runAttempt, result)
					}
					requireOutputLines(t, result, "error")
					requireContains(t, result.Stdout[0], "失敗時的 ::error:: 訊息", deployPagesRerunAllJobsText)
				})
			}
		})
	}
}

// TestDeployPagesDeployJobRunsNoRepositoryCode 是安全看守：deploy job 持有部署 Pages 與申請 OIDC token 的權限，
// 所以它不能 checkout 任何程式碼，也不能執行 repo 裡的程式。唯一的 run 步驟是第一個步驟 Refuse a version check from an earlier attempt：
// 它只比較兩個以 env 傳入的數字 (版號關卡的執行次數與這次的執行次數)，不讀 repo 的任何檔案；其餘的步驟只能使用 deployPagesAllowedActions 列出的 action。
func TestDeployPagesDeployJobRunsNoRepositoryCode(t *testing.T) {
	workflow, steps := deployPagesLoadSteps(t)
	stepsNode, ok := contract.Lookup(mustJob(t, workflow, deployPagesDeployJob), "steps")
	if !ok {
		t.Fatalf("job %s 沒有 steps", deployPagesDeployJob)
	}
	// 直接看步驟的原始節點，連 run 是空字串的寫法也抓得到
	for index, node := range stepsNode.Content {
		if _, has := contract.Lookup(node, "run"); !has {
			continue
		}
		if name, _ := textAt(node, "name"); index != 0 || name != deployPagesRefuseStepName {
			t.Errorf("job %s 的第 %d 個步驟 (%s) 不能有 run：deploy job 持有部署與 OIDC 權限，不能執行 shell 指令，只有第一個步驟 %s 可以 (它只比較兩個數字，不讀 repo 的檔案)", deployPagesDeployJob, index+1, redactDigits(name), deployPagesRefuseStepName)
		}
	}
	for _, problem := range deployPagesActionProblems(steps[deployPagesDeployJob]) {
		t.Errorf("job %s：%s", deployPagesDeployJob, problem)
	}
}

// deployPagesAllowedActions 是 deploy job 唯一可以使用的 action (不含 @ 與版本)：讀取 Pages 設定與部署 artifact，都由 GitHub 官方提供。
var deployPagesAllowedActions = []string{"actions/configure-pages", "actions/deploy-pages"}

// deployPagesActionProblems 檢查 deploy job 的步驟使用的 action，回傳所有不符之處 (全部符合時是空清單)：
// 每個有 uses 的步驟，action 名稱 (@ 之前) 都必須剛好在 deployPagesAllowedActions 裡；比對不分大小寫，因為 GitHub 解析 action 名稱時不分大小寫。
// 用白名單而不是逐一禁止：這個 job 持有 pages: write 與 id-token: write，新加入的任何 action 都拿得到這兩個權限，必須先有人決定能不能用。
// 沒有 uses 的步驟 (run) 由 TestDeployPagesDeployJobRunsNoRepositoryCode 檢查。
func deployPagesActionProblems(steps []stepView) []string {
	var problems []string
	for index, step := range steps {
		if step.Uses == "" {
			continue
		}
		action, _, _ := strings.Cut(step.Uses, "@")
		if !slices.ContainsFunc(deployPagesAllowedActions, func(allowed string) bool { return strings.EqualFold(action, allowed) }) {
			problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 使用了 %s：這個 job 持有部署 Pages 與申請 OIDC token 的權限，只能使用 %q", index+1, redactDigits(step.Name), redactDigits(action), deployPagesAllowedActions))
		}
	}
	return problems
}

// TestDeployPagesActionProblems 確認 deploy job 的 action 白名單：只有 actions/configure-pages 與 actions/deploy-pages (不分大小寫) 通過；
// 第三方 action、checkout、repo 內的本地 action、名稱只是前綴相同的 action 與白名單 action 的子目錄都不通過。
func TestDeployPagesActionProblems(t *testing.T) {
	refuse := stepView{Name: deployPagesRefuseStepName, Run: "exit 1"}
	configure := stepView{Name: "Setup Pages", Uses: "actions/configure-pages@v6"}
	deploy := stepView{Name: "Deploy", Uses: "actions/deploy-pages@v5"}
	cases := []stepProblemCase{
		{"目前的步驟", []stepView{refuse, configure, deploy}, ""},
		{"大小寫不同仍是同一個 action", []stepView{refuse, configure, {Name: "Deploy", Uses: "Actions/Deploy-Pages@v5"}}, ""},
		{"第三方 action", []stepView{refuse, configure, {Name: "Notify", Uses: "someone/notify@v1"}, deploy}, "第 3 個步驟 (Notify)"},
		{"以 SHA 固定的第三方 action 也不行", []stepView{refuse, {Name: "Notify", Uses: "someone/notify@" + strings.Repeat("a", 40)}, deploy}, "someone/notify"},
		{"checkout", []stepView{refuse, {Name: "Checkout", Uses: "actions/checkout@v6"}, deploy}, "actions/checkout"},
		{"repo 內的本地 action", []stepView{refuse, {Name: "Local", Uses: "./.github/actions/setup-lkai"}, deploy}, "./.github/actions/setup-lkai"},
		{"名稱只是前綴相同", []stepView{refuse, {Name: "Deploy", Uses: "actions/deploy-pages-extra@v1"}}, "actions/deploy-pages-extra"},
		{"白名單 action 的子目錄", []stepView{refuse, {Name: "Deploy", Uses: "actions/deploy-pages/sub@v5"}}, "actions/deploy-pages/sub"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, deployPagesActionProblems(c.steps), c.wantProblem)
	}
}

// TestDeployPagesCheckoutKeepsNoCredentials 是安全看守：build job 的 checkout 必須設 persist-credentials: false，
// 讓 .git/config 裡沒有 token，之後安裝套件與建置的腳本讀不到任何憑證 (repo 是公開的，沒有憑證也能匿名 fetch origin/main)。
func TestDeployPagesCheckoutKeepsNoCredentials(t *testing.T) {
	_, steps := deployPagesLoadSteps(t)

	checkouts := 0
	for _, step := range steps[deployPagesBuildJob] {
		if !strings.HasPrefix(step.Uses, deployPagesCheckoutAction+"@") {
			continue
		}
		checkouts++
		if got := step.With["persist-credentials"]; got != "false" {
			t.Errorf("job %s 的 checkout (第 %d 個步驟) 必須設 persist-credentials: false，實際是 %q：保存的憑證會寫進 .git/config，安裝套件的腳本就讀得到", deployPagesBuildJob, step.Index+1, got)
		}
	}
	if checkouts == 0 {
		t.Fatalf("job %s 沒有 checkout 步驟", deployPagesBuildJob)
	}
}

// TestDeployPagesSourceConditions 確認兩個 job 的 if 都是四個來源條件，內容和順序與其他 CD 的 job 相同 (見 mainPushSourceClauses)：
// CI 成功、由 push 觸發、來自本 repo (不是 fork)、分支是 main。只有這四個，不能有 || 或 always() 之類會放行的寫法，
// 否則 fork 的 pull request 或非 main 的 run 就能把網站換掉。
func TestDeployPagesSourceConditions(t *testing.T) {
	workflow := loadWorkflowFile(t, deployPagesFile)
	for _, jobName := range []string{deployPagesBuildJob, deployPagesDeployJob} {
		t.Run(jobName, func(t *testing.T) {
			requireMainPushConditions(t, workflow, jobName)
			expression, _ := textAt(mustJob(t, workflow, jobName), "if")
			if clauses := conditionClauses(expression); !slices.Equal(clauses, mainPushSourceClauses) {
				t.Errorf("job %s 的 if 必須依序是四個來源條件 %q，實際是 %q", jobName, mainPushSourceClauses, clauses)
			}
		})
	}
}
