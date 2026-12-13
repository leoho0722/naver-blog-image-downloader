package workflows

import (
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
//   - 沒有 inputs，呼叫端不能傳入任何參數，網站內容只來自觸發的 commit；
//   - secrets 只有 VITE_API_BASE_URL 與 VITE_API_STAGE，呼叫端必須以同名的 secrets 運算式指名傳入；
//   - outputs 只有 run_attempt，值取自 deploy job 的輸出，Web CD 靠它判斷是不是只重跑了 release。
func TestDeployPagesWorkflowCallInterface(t *testing.T) {
	workflow := loadWorkflowFile(t, deployPagesFile)

	if inputs := workflowCallDeclarations(workflow, "inputs"); len(inputs) != 0 {
		t.Errorf("%s 不能宣告 inputs (設計規定沒有輸入)，實際宣告了 %q", deployPagesFile, slices.Sorted(maps.Keys(inputs)))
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
//   - 第一個步驟 checkout 的是觸發端 CI 驗證過的 commit (不是 main 最新的 commit)，而且取完整歷史 (fetch-depth: 0)，才能判斷它是否在 main 上；
//   - 緊接在 checkout 之後的步驟確認 commit 位於 main，內容由 requireMainCommitVerified 檢查。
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
	// persist-credentials 由 TestDeployPagesCheckoutKeepsNoCredentials 檢查，這裡傳 false 不重複要求
	requireMainCommitVerified(t, deployPagesBuildJob, steps[deployPagesBuildJob], false)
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

// TestDeployPagesVerifyCommitRunsBeforeInstall 確認 Verify commit is on main 緊接在 checkout 之後 (第 2 個步驟)，而且排在安裝套件 (pnpm install) 之前。
// 安裝套件會執行 checkout 下來的 commit 裡的腳本 (套件的安裝腳本)，所以必須先確認這個 commit 位於 main，才能讓它執行任何程式。
func TestDeployPagesVerifyCommitRunsBeforeInstall(t *testing.T) {
	_, steps := deployPagesLoadSteps(t)
	build := steps[deployPagesBuildJob]

	verify := mustStepByName(t, build, deployPagesBuildJob, deployPagesVerifyStepName)
	if verify.Index != 1 {
		t.Errorf("job %s 的 %s 必須緊接在 checkout 之後 (第 2 個步驟)，實際是第 %d 個步驟", deployPagesBuildJob, deployPagesVerifyStepName, verify.Index+1)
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

// TestDeployPagesDeployJobRunsNoRepositoryCode 是安全看守：deploy job 持有部署 Pages 與申請 OIDC token 的權限，
// 所以它不能 checkout 任何程式碼，也不能有任何 run 步驟 (不執行 shell 指令，包括 repo 裡的腳本)，只用 GitHub 提供的 action 完成部署。
func TestDeployPagesDeployJobRunsNoRepositoryCode(t *testing.T) {
	workflow, steps := deployPagesLoadSteps(t)
	stepsNode, ok := contract.Lookup(mustJob(t, workflow, deployPagesDeployJob), "steps")
	if !ok {
		t.Fatalf("job %s 沒有 steps", deployPagesDeployJob)
	}
	// 直接看步驟的原始節點，連 run 是空字串的寫法也抓得到
	for index, node := range stepsNode.Content {
		if _, has := contract.Lookup(node, "run"); has {
			t.Errorf("job %s 的第 %d 個步驟不能有 run：deploy job 持有部署與 OIDC 權限，不能執行 shell 指令，包括 repo 裡的腳本", deployPagesDeployJob, index+1)
		}
	}
	for _, step := range steps[deployPagesDeployJob] {
		if strings.HasPrefix(step.Uses, deployPagesCheckoutAction+"@") {
			t.Errorf("job %s 的第 %d 個步驟 (%s) 是 checkout：deploy job 不能取得 repo 的程式碼", deployPagesDeployJob, step.Index+1, redactDigits(step.Name))
		}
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
