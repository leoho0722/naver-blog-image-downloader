package workflows

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// deploy_web_test.go 看守發布正式網站的 reusable workflow (deploy-web.yml)：
// 它只能由 Web CD 在版號關卡之後呼叫，不會被 push 或手動執行直接觸發；建置與上傳到 S3 分在兩個 job，只有上傳的 job 拿得到 AWS 權限。

const (
	// deployWebFile 是發布正式網站的 reusable workflow 檔名，只由 Web CD (web-cd.yml) 的 site job 呼叫。
	deployWebFile = "deploy-web.yml"
	// deployWebBuildJob 是建置網站的 job 名稱 (job 的 id)。
	deployWebBuildJob = "build"
	// deployWebBuildName 是 build job 的 name，也就是 Actions 畫面上顯示的名稱。
	deployWebBuildName = "Build website"
	// deployWebPublishJob 是把網站上傳到 S3 的 job 名稱 (job 的 id)，只能在 build 成功之後執行。
	deployWebPublishJob = "publish"
	// deployWebPublishName 是 publish job 的 name，也就是 Actions 畫面上顯示的名稱。
	deployWebPublishName = "Publish website to S3"
	// deployWebEnvironmentName 是 publish job 宣告的 environment 名稱：發布角色只信任這個 environment，它也只允許 main 部署。
	deployWebEnvironmentName = "production"
	// deployWebRole 是發布網站使用的 AWS 角色名稱：只能查網站 stack 的輸出與上傳網站檔案。
	deployWebRole = "naver-publish-prod-web"
	// deployWebVerifyStepName 是 build job 裡確認 commit 位於 main 的步驟名稱，和 deploy-component.yml 的 build job 的同名步驟逐字相同。
	deployWebVerifyStepName = "Verify commit is on main"
	// deployWebAccountStepName 是 publish job 確認帳號 ID 的步驟名稱，和 deploy-component.yml 的 publish job 的同名步驟逐字相同。
	deployWebAccountStepName = "Check account ID secret"
	// deployWebCheckOutputStepName 是 build job 檢查建置結果的步驟名稱：不能含有 API Gateway 的網址。
	deployWebCheckOutputStepName = "Refuse API Gateway URLs in the website"
	// deployWebUploadStepName 是 publish job 把網站上傳到 S3 的步驟名稱。
	deployWebUploadStepName = "Upload website to S3"
	// deployWebRunAttemptOutput 是 run_attempt 輸出的名稱，publish job 與 workflow_call 都用這個名稱。
	deployWebRunAttemptOutput = "run_attempt"
	// deployWebRunAttemptExpression 是 publish job 輸出 run_attempt 的運算式，取自 github.run_attempt。
	deployWebRunAttemptExpression = "${{ github.run_attempt }}"
	// deployWebCallOutputExpression 是 on.workflow_call.outputs.run_attempt 的運算式，取自 publish job 的輸出。
	deployWebCallOutputExpression = "${{ jobs.publish.outputs.run_attempt }}"
	// deployWebCheckoutAction 是 checkout 步驟使用的 action 名稱，比對時再接上 @ (不含版本號)。
	deployWebCheckoutAction = "actions/checkout"
	// deployWebUploadAction 是上傳 artifact 的 action 名稱，比對時再接上 @ (不含版本號)。
	deployWebUploadAction = "actions/upload-artifact"
	// deployWebDownloadAction 是下載 artifact 的 action 名稱，比對時再接上 @ (不含版本號)。
	deployWebDownloadAction = "actions/download-artifact"
	// deployWebCredentialsAction 是取得 AWS 憑證的 action 名稱，比對時再接上 @ (不含版本號)。
	deployWebCredentialsAction = "aws-actions/configure-aws-credentials"
	// deployWebArtifactName 是網站 artifact 的名稱：帶上這次是第幾次執行，每次執行只發布自己建置的那一份。
	deployWebArtifactName = "website-${{ github.run_attempt }}"
	// deployWebRefuseStepName 是 build 與 publish 兩個 job 的第一個步驟名稱：版號關卡的判斷來自較早的一次執行時，拒絕建置與部署。
	deployWebRefuseStepName = "Refuse a version check from an earlier attempt"
	// deployWebVersionRunAttemptInput 是 on.workflow_call 唯一的輸入名稱：Web CD 的 version job (版號關卡) 是第幾次執行，呼叫端取自 version job 的輸出 run_attempt。
	deployWebVersionRunAttemptInput = "version_run_attempt"
	// deployWebVersionRunAttemptExpression 是 Refuse 步驟取得版號關卡執行次數的運算式：取自輸入 version_run_attempt。
	deployWebVersionRunAttemptExpression = "${{ inputs.version_run_attempt }}"
	// deployWebVersionRunAttemptEnvName 是 Refuse 步驟放版號關卡執行次數的環境變數名稱。
	deployWebVersionRunAttemptEnvName = "VERSION_RUN_ATTEMPT"
	// deployWebRunAttemptEnvName 是 Refuse 步驟放這次執行次數 (github.run_attempt) 的環境變數名稱。
	deployWebRunAttemptEnvName = "RUN_ATTEMPT"
	// deployWebRerunAllJobsText 是 Refuse 步驟失敗時，錯誤訊息必須提到的做法：改選 Re-run all jobs。
	deployWebRerunAllJobsText = "Re-run all jobs"
)

// deployWebInstallWords 是安裝套件的指令 (pnpm install)，用來找出安裝步驟。
var deployWebInstallWords = []string{"pnpm", "install"}

// deployWebBuildWords 是建置網站的指令 (pnpm build)，用來找出建置步驟。
var deployWebBuildWords = []string{"pnpm", "build"}

// deployWebSecretNames 是 workflow_call 宣告的 secret 名稱：只有上傳時用來組出角色 ARN 的帳號 ID。
var deployWebSecretNames = []string{"AWS_ACCOUNT_ID"}

// deployWebBuildPermissions 是 build job 唯一允許的權限：只讀取 repo 內容，以及從 GitHub Packages 安裝套件。
var deployWebBuildPermissions = map[string]string{"contents": "read", "packages": "read"}

// deployWebPublishPermissions 是 publish job 唯一允許的權限：申請 OIDC token 換取 AWS 憑證。
var deployWebPublishPermissions = map[string]string{"id-token": "write"}

// deployWebRefuseEnv 是 Refuse 步驟的環境變數，剛好這兩個：版號關卡的執行次數取自輸入 version_run_attempt，這次的執行次數取自 github.run_attempt。
var deployWebRefuseEnv = map[string]string{
	deployWebVersionRunAttemptEnvName: deployWebVersionRunAttemptExpression,
	deployWebRunAttemptEnvName:        deployWebRunAttemptExpression,
}

// deployWebRefuseCase 是 Refuse 步驟行為測試的一組環境變數與預期結果。
type deployWebRefuseCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// versionRunAttempt 是環境變數 VERSION_RUN_ATTEMPT 的值，也就是版號關卡 (Web CD 的 version job) 的執行次數。
	versionRunAttempt string
	// runAttempt 是環境變數 RUN_ATTEMPT 的值，也就是這次執行的次數 (github.run_attempt)。
	runAttempt string
	// wantPass 表示預期腳本以結束碼 0 通過；false 表示預期以 ::error:: 失敗並要求改選 Re-run all jobs。
	wantPass bool
}

// deployWebRefuseCases 是 Refuse 步驟行為測試的案例：兩者相同才通過，不同或空白都失敗。
// 「只重跑失敗的 job」的案例對應 spec 的範例：web-v1.8.3 發布之後，只重跑 web 1.8.2 那次執行失敗的 publish job，版號關卡仍是第 1 次、這次是第 2 次。
var deployWebRefuseCases = []deployWebRefuseCase{
	{"版號關卡與這次都是第 1 次 (第一次執行)", "1", "1", true},
	{"版號關卡與這次都是第 2 次 (重跑全部的 job)", "2", "2", true},
	{"版號關卡是第 1 次、這次是第 2 次 (只重跑失敗的 job)", "1", "2", false},
	{"版號關卡是第 2 次、這次是第 1 次 (兩者不同就失敗，不只擋舊的)", "2", "1", false},
	{"版號關卡的執行次數是空字串 (沒有收到)", "", "1", false},
	{"版號關卡的執行次數只有空白字元", " ", "1", false},
}

// deployWebLoadSteps 載入 deploy-web.yml，並解析 build 與 publish 兩個 job 的步驟 (回傳的 map 以 job 名稱為鍵)。
// job 或步驟的欄位不對時讓測試立刻失敗。
func deployWebLoadSteps(t *testing.T) (*contract.Workflow, map[string][]stepView) {
	t.Helper()
	workflow := loadWorkflowFile(t, deployWebFile)
	steps := make(map[string][]stepView, 2)
	for _, name := range []string{deployWebBuildJob, deployWebPublishJob} {
		steps[name] = jobSteps(t, mustJob(t, workflow, name), name)
	}
	return workflow, steps
}

// deployWebStepRunning 回傳第一個執行了 words 開頭指令的步驟 (例如 pnpm install)；找不到時第二個回傳值是 false。
func deployWebStepRunning(steps []stepView, words ...string) (stepView, bool) {
	return findStep(steps, func(step stepView) bool { return len(findCommands(step.Run, words...)) > 0 })
}

// spectra-scenario: delivery-pipelines / Do not deploy the website directly from a push
// TestDeployWebWorkflowIsOnlyCallable 確認 deploy-web.yml 只能被 workflow_call 呼叫，不會被任何事件直接觸發：
//   - on 只有 workflow_call，沒有 push 與 workflow_dispatch，所以 push 到 main 不會直接部署網站，手動執行也不行；
//   - workflow 層級與各 job 都沒有 concurrency，序列化由呼叫端 Web CD 負責，兩邊都設會互相卡死；
//   - workflow 層級的 permissions 是 {}，權限由各 job 自己宣告；
//   - job 只有 build 與 publish 兩個，依序排列，任何新增的 job 都要補上來源條件與測試。
func TestDeployWebWorkflowIsOnlyCallable(t *testing.T) {
	workflow := loadWorkflowFile(t, deployWebFile)

	triggers, ok := workflow.Triggers()
	if !ok {
		t.Fatalf("%s 沒有 on 觸發設定", deployWebFile)
	}
	if keys := mappingKeys(triggers); !slices.Equal(keys, []string{"workflow_call"}) {
		t.Errorf("%s 的 on 只能有 workflow_call，實際的觸發事件是 %q：push 到 main 不能直接部署網站，手動執行 (workflow_dispatch) 也會繞過版號關卡", deployWebFile, keys)
	}
	if _, has := contract.Lookup(workflow.Document, "concurrency"); has {
		t.Errorf("%s 不能有 workflow 層級的 concurrency：序列化由呼叫端 Web CD 負責，兩邊都設會互相卡死", deployWebFile)
	}
	grants, present := permissionsOf(t, workflow.Document, deployWebFile)
	if !present || len(grants) != 0 {
		t.Errorf("%s 的 workflow 層級 permissions 必須是 {} (各 job 自己宣告需要的權限)，實際是 %v (有寫 permissions：%v)", deployWebFile, grants, present)
	}

	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("取得 %s 的 job 清單失敗：%v", deployWebFile, err)
	}
	if want := []string{deployWebBuildJob, deployWebPublishJob}; !slices.Equal(names, want) {
		t.Errorf("%s 的 job 必須依序是 %q，實際是 %q", deployWebFile, want, names)
	}
	for _, name := range names {
		if _, has := contract.Lookup(mustJob(t, workflow, name), "concurrency"); has {
			t.Errorf("job %s 不能有自己的 concurrency：序列化要以整個 run 為單位，設在呼叫端 Web CD 的 workflow 層級", name)
		}
	}
}

// TestDeployWebWorkflowCallInterface 確認 deploy-web.yml 對呼叫端 Web CD 的介面：
//   - inputs 剛好一個 version_run_attempt，必填、型別是 string、沒有預設值：Web CD 的 version job (版號關卡) 是第幾次執行，呼叫端取自 version job 的輸出 run_attempt；
//     兩個 job 的第一個步驟拿它和這次的 github.run_attempt 比對 (見 TestDeployWebRefusesVersionCheckFromEarlierAttempt)，網站內容仍然只來自觸發的 commit，呼叫端不能傳入其他參數；
//   - secrets 只有 AWS_ACCOUNT_ID，呼叫端必須以同名的 secrets 運算式指名傳入；API 的位址不是秘密，直接寫在 workflow 裡；
//   - outputs 只有 run_attempt，值取自 publish job 的輸出，Web CD 靠它判斷是不是只重跑了 release。
func TestDeployWebWorkflowCallInterface(t *testing.T) {
	workflow := loadWorkflowFile(t, deployWebFile)

	wantInputs := map[string]reusableDeclaration{deployWebVersionRunAttemptInput: {Required: true, HasDefault: false, Type: "string"}}
	if inputs := workflowCallDeclarations(workflow, "inputs"); !maps.Equal(inputs, wantInputs) {
		t.Errorf("%s 的 on.workflow_call.inputs 必須剛好是 %v (只有必填、沒有預設值的字串輸入 %s)，實際是 %v", deployWebFile, wantInputs, deployWebVersionRunAttemptInput, inputs)
	}
	if secrets := slices.Sorted(maps.Keys(workflowCallDeclarations(workflow, "secrets"))); !slices.Equal(secrets, deployWebSecretNames) {
		t.Errorf("%s 的 on.workflow_call.secrets 必須依序是 %q，實際是 %q", deployWebFile, deployWebSecretNames, secrets)
	}
	outputs, _ := contract.Lookup(workflow.Document, "on", "workflow_call", "outputs")
	if got := mappingKeys(outputs); !slices.Equal(got, []string{deployWebRunAttemptOutput}) {
		t.Errorf("%s 的 on.workflow_call.outputs 必須只有 %s，實際是 %q", deployWebFile, deployWebRunAttemptOutput, got)
	}
	if value, _ := textAt(outputs, deployWebRunAttemptOutput, "value"); value != deployWebCallOutputExpression {
		t.Errorf("%s 的 on.workflow_call.outputs.%s.value 必須是 %s，實際是 %q", deployWebFile, deployWebRunAttemptOutput, deployWebCallOutputExpression, value)
	}
}

// TestDeployWebBuildJobPermissionsAndCheckout 確認 build job 的名稱、權限與 checkout：
//   - name 是 Build website；
//   - 權限只有 contents: read 與 packages: read，沒有任何 write，也沒有 id-token，建置過程拿不到部署相關的權限；
//   - 第一個步驟是 Refuse a version check from an earlier attempt (見 TestDeployWebRefusesVersionCheckFromEarlierAttempt)，第二個步驟 checkout 的是觸發端 CI 驗證過的 commit (不是 main 最新的 commit)，
//     而且取完整歷史 (fetch-depth: 0)，才能判斷它是否在 main 上；
//   - 緊接在 checkout 之後的步驟確認 commit 位於 main，內容由 requireMainCommitVerified 檢查 (傳入去掉第一個步驟之後的步驟)。
func TestDeployWebBuildJobPermissionsAndCheckout(t *testing.T) {
	workflow, steps := deployWebLoadSteps(t)
	build := mustJob(t, workflow, deployWebBuildJob)

	if name, _ := textAt(build, "name"); name != deployWebBuildName {
		t.Errorf("build job 的 name 必須是 %s，實際是 %q", deployWebBuildName, name)
	}
	grants, present := permissionsOf(t, build, "job "+deployWebBuildJob)
	if !present || !maps.Equal(grants, deployWebBuildPermissions) {
		t.Errorf("build job 的 permissions 必須只有 %v，實際是 %v (有寫 permissions：%v)", deployWebBuildPermissions, grants, present)
	}
	buildSteps := steps[deployWebBuildJob]
	if len(buildSteps) == 0 {
		t.Fatalf("job %s 沒有任何步驟", deployWebBuildJob)
	}
	// 第一個步驟是 Refuse，不是 checkout，requireMainCommitVerified 只看 checkout 與確認 main 這兩個步驟，所以從第二個步驟開始傳；
	// persist-credentials 由 TestDeployWebCheckoutKeepsNoCredentials 檢查，這裡傳 false 不重複要求
	requireMainCommitVerified(t, deployWebBuildJob, buildSteps[1:], false)
}

// TestDeployWebVerifyCommitIsIdenticalToComponent 確認 build job 的 Verify commit is on main 步驟，和 deploy-component.yml 的 build job 的同名步驟一樣。
// run 腳本逐字相同 (連註解也一樣)，環境變數與 if 也相同：這段腳本決定 commit 是否位於 main，兩份分岔就等於兩套標準。
// 比對的對象直接從 deploy-component.yml 讀出來，腳本內容不寫死在測試裡。
func TestDeployWebVerifyCommitIsIdenticalToComponent(t *testing.T) {
	_, steps := deployWebLoadSteps(t)
	_, componentSteps := loadDeployComponentSteps(t)

	web := mustStepByName(t, steps[deployWebBuildJob], deployWebBuildJob, deployWebVerifyStepName)
	component := mustStepByName(t, componentSteps["build"], "build", deployWebVerifyStepName)
	if component.Run == "" {
		t.Fatalf("%s 的 build job 裡的 %s 不是 run 步驟，無法拿來比對", backendDeployWorkflowFile, deployWebVerifyStepName)
	}
	if web.Run != component.Run {
		t.Errorf("%s 的 build job 與 %s 的 build job 裡的 %s 步驟，run 腳本必須逐字相同 (連註解也一樣)\n%s 的腳本：\n%s\n%s 的腳本：\n%s",
			deployWebFile, backendDeployWorkflowFile, deployWebVerifyStepName,
			deployWebFile, redactDigits(web.Run), backendDeployWorkflowFile, redactDigits(component.Run))
	}
	if !maps.Equal(web.Env, component.Env) {
		t.Errorf("%s 的 build job 裡的 %s 步驟，環境變數必須和 %s 相同：實際是 %v，對照的是 %v", deployWebFile, deployWebVerifyStepName, backendDeployWorkflowFile, web.Env, component.Env)
	}
	if web.If != component.If {
		t.Errorf("%s 的 build job 裡的 %s 步驟，if 必須和 %s 相同：實際是 %q，對照的是 %q", deployWebFile, deployWebVerifyStepName, backendDeployWorkflowFile, web.If, component.If)
	}
}

// TestDeployWebVerifyCommitRunsBeforeInstall 確認 Verify commit is on main 緊接在 checkout 之後 (build job 的步驟依序是 Refuse、Checkout、Verify，所以是第 3 個步驟)，
// 而且排在安裝套件 (pnpm install) 之前。
// 安裝套件會執行 checkout 下來的 commit 裡的腳本 (套件的安裝腳本)，所以必須先確認這個 commit 位於 main，才能讓它執行任何程式。
func TestDeployWebVerifyCommitRunsBeforeInstall(t *testing.T) {
	_, steps := deployWebLoadSteps(t)
	build := steps[deployWebBuildJob]

	verify := mustStepByName(t, build, deployWebBuildJob, deployWebVerifyStepName)
	if verify.Index != 2 {
		t.Errorf("job %s 的 %s 必須緊接在 checkout 之後 (第 3 個步驟：第 1 個是 %s，第 2 個是 checkout)，實際是第 %d 個步驟", deployWebBuildJob, deployWebVerifyStepName, deployWebRefuseStepName, verify.Index+1)
	}
	install, found := deployWebStepRunning(build, deployWebInstallWords...)
	if !found {
		t.Fatalf("job %s 沒有執行 pnpm install 的步驟，無法確認 %s 排在安裝套件之前", deployWebBuildJob, deployWebVerifyStepName)
	}
	if verify.Index >= install.Index {
		t.Errorf("job %s 的 %s (第 %d 個步驟) 必須排在安裝套件 (第 %d 個步驟) 之前", deployWebBuildJob, deployWebVerifyStepName, verify.Index+1, install.Index+1)
	}
}

// deployWebBuildEnv 是建置正式網站的環境變數，剛好這兩個：
// VITE_BASE_PATH 是網站的路徑前綴 (自訂網域的根目錄)，VITE_API_BASE_URL 是 / 代表 API 在網站自己的網域。沒有 VITE_API_STAGE。
var deployWebBuildEnv = map[string]string{"VITE_BASE_PATH": "/", "VITE_API_BASE_URL": "/"}

// spectra-scenario: web-app-foundation / Production build uses root base path
//
// TestDeployWebBuildUsesSiteDomain 確認建置網站的步驟明確設定根目錄的路徑前綴，並讓 API 請求送到網站自己的網域。
// 路徑前綴是別的值時，網站的 JS 與 CSS 都會是 404；API 位址是別的值時，請求會跨網域而被 CORS 擋下。
// 兩個值都不是秘密，所以 build job 不引用任何 secret：安裝套件與建置時會執行第三方的程式，拿到的東西越少越好。
func TestDeployWebBuildUsesSiteDomain(t *testing.T) {
	workflow, steps := deployWebLoadSteps(t)
	built, found := deployWebStepRunning(steps[deployWebBuildJob], deployWebBuildWords...)
	if !found {
		t.Fatalf("job %s 沒有執行 pnpm build 的步驟", deployWebBuildJob)
	}
	if !maps.Equal(built.Env, deployWebBuildEnv) {
		t.Errorf("建置步驟的環境變數必須剛好是 %v，實際是 %v", deployWebBuildEnv, built.Env)
	}
	if secrets := referencedNames(secretReference, allTexts(mustJob(t, workflow, deployWebBuildJob))); len(secrets) != 0 {
		t.Errorf("job %s 不能引用任何 secret，實際引用了 %q", deployWebBuildJob, secrets)
	}
}

// deployWebOutputCase 是檢查建置結果的一組檔案與預期結果。
type deployWebOutputCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// files 是建置結果的檔案 (以 dist 起算的路徑 -> 內容)。
	files map[string]string
	// wantFile 是預期列在錯誤訊息裡的檔案；空字串表示預期通過。
	wantFile string
}

// spectra-scenario: web-app-foundation / 建置結果不含 API Gateway 網址
// TestDeployWebRefusesAPIGatewayURL 確認建置之後、上傳 artifact 之前，會檢查建置結果不含 API Gateway 的網址，並以 bash 實際執行檢查的腳本：
// 任何檔案 (包含子資料夾) 含有 execute-api 就失敗，訊息列出檔名但不印出網址；沒有建置結果時也失敗，不會當成通過。
func TestDeployWebRefusesAPIGatewayURL(t *testing.T) {
	tools := requireScriptTools(t)
	_, steps := deployWebLoadSteps(t)
	build := steps[deployWebBuildJob]
	check := mustStepByName(t, build, deployWebBuildJob, deployWebCheckOutputStepName)
	built, _ := deployWebStepRunning(build, deployWebBuildWords...)
	upload, found := findStep(build, func(step stepView) bool { return strings.HasPrefix(step.Uses, deployWebUploadAction+"@") })
	if !found || check.Index <= built.Index || check.Index >= upload.Index {
		t.Errorf("步驟 %q 必須排在 pnpm build 之後、上傳 artifact 之前", deployWebCheckOutputStepName)
	}
	if check.If != "" || check.ContinueOnError != "" {
		t.Errorf("步驟 %q 不能有 if (%q) 或 continue-on-error (%q)，否則檢查可能被略過", deployWebCheckOutputStepName, check.If, check.ContinueOnError)
	}

	// leaked 是不該出現在網站裡的 API Gateway 網址
	const leaked = "https://abc123.execute-api.ap-northeast-1.amazonaws.com"
	cases := []deployWebOutputCase{
		{"沒有 API Gateway 網址", map[string]string{"index.html": "<html></html>", "assets/app.js": `fetch("/api/photos")`}, ""},
		{"JS 含有 API Gateway 網址", map[string]string{"index.html": "<html></html>", "assets/app.js": leaked}, "assets/app.js"},
		{"HTML 含有 API Gateway 網址", map[string]string{"index.html": leaked, "assets/app.js": ""}, "index.html"},
		{"沒有建置結果", nil, "dist"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := map[string]string{}
			for name, content := range c.files {
				files["apps/web/dist/"+name] = content
			}
			result, _ := runValidateInputsWithOutput(t, tools.bash, check.Run, nil, files)
			if c.wantFile == "" {
				if result.ExitCode != 0 {
					t.Fatalf("建置結果沒有 API Gateway 網址，必須通過，實際：%s", result)
				}
				return
			}
			if result.ExitCode == 0 {
				t.Fatalf("必須失敗，實際以結束碼 0 通過：%s", result)
			}
			requireOutputLines(t, result, "error")
			requireContains(t, result.Stdout[0], "失敗時的 ::error:: 訊息", c.wantFile)
			if output := strings.Join(result.Stdout, "\n") + result.Stderr; strings.Contains(output, "abc123") {
				t.Errorf("輸出不能出現 API Gateway 的網址，實際是 %q", output)
			}
		})
	}
}

// TestDeployWebArtifactNameIsPerAttempt 確認 publish 下載的就是同一次執行建置的 artifact：上傳與下載的名稱相同，而且帶執行次數。
// 「Re-run all jobs」沿用同一個 run，build 會再上傳一次；名稱帶上 github.run_attempt，每次執行只發布自己建置的那一份。
// spectra-scenario: delivery-pipelines / Refuse to deploy the website with a version check from an earlier attempt
func TestDeployWebArtifactNameIsPerAttempt(t *testing.T) {
	_, steps := deployWebLoadSteps(t)

	upload, found := findStep(steps[deployWebBuildJob], func(step stepView) bool { return strings.HasPrefix(step.Uses, deployWebUploadAction+"@") })
	if !found {
		t.Fatalf("job %s 沒有上傳 artifact 的步驟 (%s)", deployWebBuildJob, deployWebUploadAction)
	}
	download, found := findStep(steps[deployWebPublishJob], func(step stepView) bool { return strings.HasPrefix(step.Uses, deployWebDownloadAction+"@") })
	if !found {
		t.Fatalf("job %s 沒有下載 artifact 的步驟 (%s)", deployWebPublishJob, deployWebDownloadAction)
	}
	for _, step := range []stepView{upload, download} {
		if got := step.With["name"]; got != deployWebArtifactName {
			t.Errorf("步驟 %q 的 name 必須是 %s，實際是 %q", step.Name, deployWebArtifactName, got)
		}
	}
	if got := upload.With["path"]; got != "apps/web/dist" {
		t.Errorf("上傳的 path 必須是建置結果 apps/web/dist，實際是 %q", got)
	}
	if got := upload.With["if-no-files-found"]; got != "error" {
		t.Errorf("上傳 artifact 找不到檔案時必須失敗 (if-no-files-found: error)，實際是 %q", got)
	}
	// 指定 run-id、repository 或 github-token 就能下載別的 run 的檔案
	if len(download.With) != 2 || download.With["path"] != "${{ runner.temp }}/website" {
		t.Errorf("下載 artifact 只能指定 name 與 path (${{ runner.temp }}/website)，實際是 %v", download.With)
	}
}

// TestDeployWebPublishJobSettings 確認 publish job 的設定：
//   - name 是 Publish website to S3；
//   - 權限只有 id-token: write，用來換取 AWS 憑證，其他一律沒有；
//   - environment 是 production，發布角色只信任它；
//   - needs 只有 build，build 失敗就不發布；
//   - 輸出 run_attempt，值是 github.run_attempt，讓 Web CD 判斷是不是只重跑了 release。
func TestDeployWebPublishJobSettings(t *testing.T) {
	workflow := loadWorkflowFile(t, deployWebFile)
	publish := mustJob(t, workflow, deployWebPublishJob)

	if name, _ := textAt(publish, "name"); name != deployWebPublishName {
		t.Errorf("publish job 的 name 必須是 %s，實際是 %q", deployWebPublishName, name)
	}
	grants, present := permissionsOf(t, publish, "job "+deployWebPublishJob)
	if !present || !maps.Equal(grants, deployWebPublishPermissions) {
		t.Errorf("publish job 的 permissions 必須只有 %v，實際是 %v (有寫 permissions：%v)", deployWebPublishPermissions, grants, present)
	}
	if environment, _ := textAt(publish, "environment"); environment != deployWebEnvironmentName {
		t.Errorf("publish job 的 environment 必須是 %s，實際是 %q：發布角色只信任這個 environment", deployWebEnvironmentName, environment)
	}
	if needs := jobNeeds(t, publish, deployWebPublishJob); !slices.Equal(needs, []string{deployWebBuildJob}) {
		t.Errorf("publish job 必須依賴 %s (build 失敗就不部署)，實際的 needs 是 %q", deployWebBuildJob, needs)
	}
	if output, _ := textAt(publish, "outputs", deployWebRunAttemptOutput); output != deployWebRunAttemptExpression {
		t.Errorf("publish job 的輸出 %s 必須是 %s，實際是 %q", deployWebRunAttemptOutput, deployWebRunAttemptExpression, output)
	}
}

// TestDeployWebRefusesVersionCheckFromEarlierAttempt 確認 build 與 publish 兩個 job 的第一個步驟，都是 Refuse a version check from an earlier attempt：
//   - 是 run 步驟，不能呼叫 action，沒有 if、沒有 continue-on-error，每次都執行，失敗就讓整個 job 失敗 (不建置也不部署)；
//   - env 剛好兩個：VERSION_RUN_ATTEMPT 取自輸入 version_run_attempt (版號關卡是第幾次執行)，RUN_ATTEMPT 取自 github.run_attempt (這次是第幾次執行)；
//     run 裡不直接展開任何 ${{ }} 運算式，值一律以 env 傳入；
//   - 腳本在兩者不同時輸出 ::error:: 並以 exit 1 結束，沒有 || true 之類的放行寫法；
//   - build 與 publish 兩份 run 逐字相同 (連註解也一樣)：GitHub Actions 的步驟之間不能共用腳本，所以各留一份，改一邊要兩邊一起改。
//
// 兩個 job 都要檢查：只有 publish 失敗時，「Re-run failed jobs」可能只重跑 publish、沿用舊的 artifact。
// 腳本實際比較的結果 (相同通過、不同或空白失敗) 由 TestDeployWebRefuseStepComparesAttempts 執行腳本檢查。
//
// spectra-scenario: delivery-pipelines / Refuse to deploy the website with a version check from an earlier attempt
func TestDeployWebRefusesVersionCheckFromEarlierAttempt(t *testing.T) {
	_, steps := deployWebLoadSteps(t)

	// refuseSteps 是兩個 job 各自的第一個步驟 (名稱與內容都對的才放進來)，鍵是 job 名稱。
	refuseSteps := make(map[string]stepView, 2)
	for _, jobName := range []string{deployWebBuildJob, deployWebPublishJob} {
		jobStepList := steps[jobName]
		if len(jobStepList) == 0 {
			t.Fatalf("job %s 沒有任何步驟", jobName)
		}
		step := jobStepList[0]
		if step.Name != deployWebRefuseStepName {
			t.Errorf("job %s 的第一個步驟必須是 %s (在 checkout、建置與部署之前先確認版號關卡是這次執行的判斷)，實際是 %q", jobName, deployWebRefuseStepName, redactDigits(step.Name))
			continue
		}
		if step.Uses != "" || step.Run == "" {
			t.Errorf("job %s 的 %s 必須是 run 步驟，不能呼叫 action (uses：%q)", jobName, deployWebRefuseStepName, step.Uses)
			continue
		}
		if step.If != "" {
			t.Errorf("job %s 的 %s 不能有 if (每次都要確認)，實際是 %q", jobName, deployWebRefuseStepName, step.If)
		}
		if step.ContinueOnError != "" {
			t.Errorf("job %s 的 %s 不能設 continue-on-error (%s)：版號關卡不是這次執行的判斷時，job 必須失敗", jobName, deployWebRefuseStepName, step.ContinueOnError)
		}
		if !maps.Equal(step.Env, deployWebRefuseEnv) {
			t.Errorf("job %s 的 %s 的 env 必須剛好是 %v，實際是 %v", jobName, deployWebRefuseStepName, deployWebRefuseEnv, step.Env)
		}
		if strings.Contains(step.Run, "${{") {
			t.Errorf("job %s 的 %s 的 run 不能展開 ${{ }} 運算式 (值一律以 env 傳入，不讓運算式的內容變成腳本的一部分)", jobName, deployWebRefuseStepName)
		}
		if !strings.Contains(step.Run, "::error::") {
			t.Errorf("job %s 的 %s 在版號關卡不是這次執行的判斷時，必須輸出 ::error::", jobName, deployWebRefuseStepName)
		}
		if commandIndex(step.Run, "exit", "1") < 0 {
			t.Errorf("job %s 的 %s 在版號關卡不是這次執行的判斷時，必須以 exit 1 結束", jobName, deployWebRefuseStepName)
		}
		if commandIndex(step.Run, "true") >= 0 || commandIndex(step.Run, ":") >= 0 {
			t.Errorf("job %s 的 %s 不能以 || true 之類的寫法放行", jobName, deployWebRefuseStepName)
		}
		refuseSteps[jobName] = step
	}

	build, publish := refuseSteps[deployWebBuildJob], refuseSteps[deployWebPublishJob]
	if len(refuseSteps) == 2 && build.Run != publish.Run {
		t.Errorf("%s 的 build job 與 publish job 裡的 %s 步驟，run 腳本必須逐字相同 (連註解也一樣)\nbuild job 的腳本：\n%s\npublish job 的腳本：\n%s",
			deployWebFile, deployWebRefuseStepName, redactDigits(build.Run), redactDigits(publish.Run))
	}
}

// spectra-scenario: delivery-pipelines / Refuse to deploy the website with a version check from an earlier attempt / Re-running only the failed publish job after web-v1.8.3 was released
// TestDeployWebRefuseStepComparesAttempts 實際以 bash 執行 Refuse a version check from an earlier attempt 的 run 腳本 (從 workflow 讀出，不寫死在測試裡)，build 與 publish 兩個 job 各執行一次，
// 確認版號關卡的執行次數 (VERSION_RUN_ATTEMPT) 與這次的執行次數 (RUN_ATTEMPT) 的比較結果 (案例見 deployWebRefuseCases)：
//   - 兩者相同 (例如都是 1，或重跑全部的 job 時都是 2)：結束碼 0，不輸出任何 workflow 命令 (沒有 ::error::)；
//   - 兩者不同 (只重跑失敗的 job，版號關卡仍是較早一次執行的判斷) 或版號關卡的執行次數是空白：結束碼不是 0，標準輸出剛好一行 ::error::，而且說明要改選 Re-run all jobs。
//
// 需要 bash，找不到時以 t.Skip 寫出原因 (結構檢查見 TestDeployWebRefusesVersionCheckFromEarlierAttempt，仍會執行)。
func TestDeployWebRefuseStepComparesAttempts(t *testing.T) {
	tools := requireScriptTools(t)
	_, steps := deployWebLoadSteps(t)

	for _, jobName := range []string{deployWebBuildJob, deployWebPublishJob} {
		refuse := mustStepByName(t, steps[jobName], jobName, deployWebRefuseStepName)
		if refuse.Run == "" {
			t.Fatalf("job %s 的 %s 不是 run 步驟，無法執行它的腳本", jobName, deployWebRefuseStepName)
		}
		t.Run(jobName, func(t *testing.T) {
			for _, c := range deployWebRefuseCases {
				t.Run(c.name, func(t *testing.T) {
					// 借用 runValidateInputs：它只是在暫存目錄裡以 bash 執行腳本、收集結束碼與輸出，和驗證輸入無關
					result := runValidateInputs(t, tools.bash, refuse.Run, map[string]string{
						deployWebVersionRunAttemptEnvName: c.versionRunAttempt,
						deployWebRunAttemptEnvName:        c.runAttempt,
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
					requireContains(t, result.Stdout[0], "失敗時的 ::error:: 訊息", deployWebRerunAllJobsText)
				})
			}
		})
	}
}

// deployWebPublishStepNames 是 publish job 依序擁有的步驟名稱，不多也不少。
var deployWebPublishStepNames = []string{
	deployWebRefuseStepName,
	deployWebAccountStepName,
	"Download website artifact",
	"Configure AWS credentials",
	deployWebUploadStepName,
}

// deployWebAllowedActions 是 publish job 唯一可以使用的 action (不含 @ 與版本)：下載 artifact 與取得 AWS 憑證。
var deployWebAllowedActions = []string{deployWebDownloadAction, deployWebCredentialsAction}

// TestDeployWebPublishJobRunsNoRepositoryCode 是安全看守：publish job 拿得到 AWS 憑證，所以步驟剛好是 deployWebPublishStepNames，
// 不 checkout、不安裝套件，只能使用 deployWebAllowedActions 的 action；run 步驟只執行寫在 workflow 裡的指令，不執行下載下來的任何檔案。
func TestDeployWebPublishJobRunsNoRepositoryCode(t *testing.T) {
	_, steps := deployWebLoadSteps(t)
	var names []string
	for _, step := range steps[deployWebPublishJob] {
		names = append(names, step.Name)
		if step.If != "" || step.ContinueOnError != "" {
			t.Errorf("步驟 %q 不能有 if (%q) 或 continue-on-error (%q)", step.Name, step.If, step.ContinueOnError)
		}
		if action, _, _ := strings.Cut(step.Uses, "@"); step.Uses != "" && !slices.Contains(deployWebAllowedActions, action) {
			t.Errorf("步驟 %q 使用了 %s：publish job 拿得到 AWS 憑證，只能使用 %q", step.Name, action, deployWebAllowedActions)
		}
		for _, program := range []string{"node", "npm", "npx", "pnpm", "python", "python3", "bash", "sh", "source", "eval"} {
			if len(findCommands(step.Run, program)) > 0 {
				t.Errorf("步驟 %q 執行了 %s：publish job 不能執行 repo 或 artifact 裡的程式", step.Name, program)
			}
		}
	}
	if !slices.Equal(names, deployWebPublishStepNames) {
		t.Errorf("publish job 的步驟必須依序是 %q，實際是 %q", deployWebPublishStepNames, names)
	}
}

// TestDeployWebUsesPublishRole 確認 publish job 只以發布角色 naver-publish-prod-web 取得 AWS 憑證，區域和其他正式部署相同，log 遮蔽帳號 ID；
// 取得憑證之前先確認帳號 ID，腳本和 deploy-component.yml 的同名步驟逐字相同。
func TestDeployWebUsesPublishRole(t *testing.T) {
	_, steps := deployWebLoadSteps(t)
	configure := mustStepByName(t, steps[deployWebPublishJob], deployWebPublishJob, "Configure AWS credentials")
	want := map[string]string{
		"role-to-assume":      "arn:aws:iam::${{ secrets.AWS_ACCOUNT_ID }}:role/" + deployWebRole,
		"aws-region":          backendRegion,
		"mask-aws-account-id": "true",
	}
	if !maps.Equal(configure.With, want) {
		t.Errorf("取得 AWS 憑證的設定必須剛好是 %v，實際是 %v", want, configure.With)
	}

	_, componentSteps := loadDeployComponentSteps(t)
	account := mustStepByName(t, steps[deployWebPublishJob], deployWebPublishJob, deployWebAccountStepName)
	component := mustStepByName(t, componentSteps["deploy"], "deploy", deployWebAccountStepName)
	if component.Run == "" || account.Run != component.Run || !maps.Equal(account.Env, component.Env) {
		t.Errorf("步驟 %q 的腳本與環境變數必須和 %s 的同名步驟逐字相同", deployWebAccountStepName, backendDeployWorkflowFile)
	}
}

// TestDeployWebCheckoutKeepsNoCredentials 是安全看守：build job 的 checkout 必須設 persist-credentials: false，
// 讓 .git/config 裡沒有 token，之後安裝套件與建置的腳本讀不到任何憑證 (repo 是公開的，沒有憑證也能匿名 fetch origin/main)。
func TestDeployWebCheckoutKeepsNoCredentials(t *testing.T) {
	_, steps := deployWebLoadSteps(t)

	checkouts := 0
	for _, step := range steps[deployWebBuildJob] {
		if !strings.HasPrefix(step.Uses, deployWebCheckoutAction+"@") {
			continue
		}
		checkouts++
		if got := step.With["persist-credentials"]; got != "false" {
			t.Errorf("job %s 的 checkout (第 %d 個步驟) 必須設 persist-credentials: false，實際是 %q：保存的憑證會寫進 .git/config，安裝套件的腳本就讀得到", deployWebBuildJob, step.Index+1, got)
		}
	}
	if checkouts == 0 {
		t.Fatalf("job %s 沒有 checkout 步驟", deployWebBuildJob)
	}
}

// TestDeployWebSourceConditions 確認兩個 job 的 if 都是四個來源條件，內容和順序與其他 CD 的 job 相同 (見 mainPushSourceClauses)：
// CI 成功、由 push 觸發、來自本 repo (不是 fork)、分支是 main。只有這四個，不能有 || 或 always() 之類會放行的寫法，
// 否則 fork 的 pull request 或非 main 的 run 就能把網站換掉。
func TestDeployWebSourceConditions(t *testing.T) {
	workflow := loadWorkflowFile(t, deployWebFile)
	for _, jobName := range []string{deployWebBuildJob, deployWebPublishJob} {
		t.Run(jobName, func(t *testing.T) {
			requireMainPushConditions(t, workflow, jobName)
			expression, _ := textAt(mustJob(t, workflow, jobName), "if")
			if clauses := conditionClauses(expression); !slices.Equal(clauses, mainPushSourceClauses) {
				t.Errorf("job %s 的 if 必須依序是四個來源條件 %q，實際是 %q", jobName, mainPushSourceClauses, clauses)
			}
		})
	}
}
