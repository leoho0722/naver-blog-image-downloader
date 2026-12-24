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

// 這個檔案的測試檢查 .github/workflows/deploy-component.yml 的內容，也就是共用的部署 workflow。
// build、deploy、release 三個 job 與它們的輸入、secret 與權限都在這裡，Backend CD、Backend Go CD 與 Platform CD 都會呼叫它。
// release job 只剩呼叫 release-component.yml (巢狀的 reusable workflow)，發版的步驟都在那個檔案：
// 呼叫的接線、release 的步驟與比對腳本的測試放在 release_component_test.go，這裡的測試只檢查 build 與 deploy 的步驟。
// 呼叫端 backend-cd.yml 的測試仍留在 backend_cd_test.go。

const (
	// backendRegionExpression 是區域的運算式：區域由呼叫端以輸入傳入，不讀 environment 的變數。
	backendRegionExpression = "${{ inputs.aws_region }}"
	// backendRepositoryURIExpression 是正式 ECR repository URI 的組法：帳號 ID、區域與 repository 名稱。
	backendRepositoryURIExpression = backendAccountIDExpression + ".dkr.ecr." + backendRegionExpression + ".amazonaws.com/${{ env.IMAGE_NAME }}"
	// backendImageTagAssignment 是 build job 組出映像標籤的指令：版號加上 commit 前 12 碼。
	backendImageTagAssignment = "IMAGE_TAG=${VERSION}-${HEAD_SHA:0:12}"
	// backendTagAssignment 是 build job 組出 release tag 名稱的指令：呼叫端傳入的前綴加上版號。
	backendTagAssignment = "TAG=${TAG_PREFIX}${VERSION}"
	// backendImageTagOutput 是 deploy job 取得映像標籤的運算式，標籤由 build job 輸出。
	backendImageTagOutput = "${{ needs.build.outputs.image_tag }}"
	// backendDigestOutput 是 deploy job 取得推送後映像 digest 的運算式。
	backendDigestOutput = "${{ steps.push_image.outputs.digest }}"
	// backendVersionOutput 是 deploy job 取得這次要部署的版號的運算式，版號由 build job 輸出。
	backendVersionOutput = "${{ needs.build.outputs.version }}"
	// backendGenerateNotesStepName 是 release-component.yml 的 release job 裡產生 Release Notes 的步驟名稱，新的比對步驟排在它之後 (它可能要數分鐘，放在它之後才能把殘留的時間窗縮到最短)。
	backendGenerateNotesStepName = "Generate release notes"
	// backendCreateReleaseStepName 是 release-component.yml 的 release job 裡建立 tag 與 Release 的步驟名稱，新的比對步驟緊接在它的前一步。
	backendCreateReleaseStepName = "Create release"
	// backendContentCheckCondition 是 build job 裡比對部署內容的步驟的 if：版號步驟輸出 skip 是 false (要部署) 時才執行。
	backendContentCheckCondition = "steps.version.outputs.skip == 'false'"
	// backendInputsStepID 是 build job 裡驗證輸入的步驟 (Validate inputs) 的 id：它輸出 deploy_content_paths 給後面的步驟與 job 輸出使用。
	backendInputsStepID = "inputs"
	// backendContentPathsOutput 是驗證輸入的步驟與 build job 的輸出名稱：部署內容，多行，每行一個 git pathspec。
	backendContentPathsOutput = "deploy_content_paths"
	// backendBuildContentPathsExpression 是 build job 的步驟取得部署內容的運算式：取自驗證輸入的步驟的輸出。
	backendBuildContentPathsExpression = "${{ steps.inputs.outputs.deploy_content_paths }}"
	// backendDeployContentPathsExpression 是 deploy job 的步驟取得部署內容的運算式：取自 build job 的輸出。
	backendDeployContentPathsExpression = "${{ needs.build.outputs.deploy_content_paths }}"
	// backendReleaseContentPathsExpression 是 deploy-component.yml 的 release job 傳給 release-component.yml 的輸入 deploy_content_paths 的運算式：取自 deploy job 的輸出 (deploy job 再轉交 build job 的輸出，release 仍只依賴 deploy)。
	backendReleaseContentPathsExpression = "${{ needs.deploy.outputs.deploy_content_paths }}"
	// backendReleaseVersionExpression 是 deploy-component.yml 的 release job 傳給 release-component.yml 的輸入 version (這次部署的版號) 的運算式：取自 deploy job 的輸出 version。
	backendReleaseVersionExpression = "${{ needs.deploy.outputs.version }}"
	// backendVersionFileExpression 是步驟取得版號檔路徑的運算式：取自輸入 version_file。deploy-component.yml 的 release job 傳給 release-component.yml 時，release-component.yml 的步驟讀取時，都是同名的運算式。
	backendVersionFileExpression = "${{ inputs.version_file }}"
	// backendVersionFormatExpression 是步驟取得版號檔讀取方式的運算式：取自輸入 version_format。deploy-component.yml 的 release job 傳給 release-component.yml 時，release-component.yml 的步驟讀取時，都是同名的運算式。
	backendVersionFormatExpression = "${{ inputs.version_format }}"
	// backendRunAttemptOutput 是 deploy job 的輸出名稱：deploy job 部署時是第幾次執行，release 的比對步驟拿它和自己的執行次數比，才分得出同一次執行或只重跑 release。
	backendRunAttemptOutput = "run_attempt"
	// backendRunAttemptExpression 是執行次數的運算式：deploy job 的輸出 run_attempt 取自它，release 的比對步驟自己的 RUN_ATTEMPT 也取自它。
	backendRunAttemptExpression = "${{ github.run_attempt }}"
	// backendDeployRunAttemptExpression 是 deploy-component.yml 的 release job 傳給 release-component.yml 的輸入 deploy_run_attempt (deploy job 部署時的執行次數) 的運算式：取自 deploy job 的輸出 run_attempt。
	backendDeployRunAttemptExpression = "${{ needs.deploy.outputs.run_attempt }}"
	// backendTagExpression 是略過時的提醒步驟取得已發布 tag 的運算式：取自版號步驟的輸出。
	backendTagExpression = "${{ steps.version.outputs.tag }}"
	// backendMainSHAExpression 是內容步驟取得版號步驟記下的 main 快照 SHA 的運算式：取自同一個 job 的版號步驟輸出。
	backendMainSHAExpression = "${{ steps.version.outputs.main_sha }}"
)

// backendDeployInputs 是 reusable workflow 的輸入介面：鍵是輸入名稱，值表示是否必填。
// 涵蓋元件名稱、版號檔路徑與讀取方式、tag 前綴、區域、依序更新的 stack 清單、
// Release Notes 路徑、版號已發布時的處理，以及選填的輸入：Dockerfile 與建置目錄、ECR repository (三個映像輸入，都填或都不填)、
// 映像來源 (image_source_paths，有映像時必填、沒有映像時必須留空，由驗證輸入的步驟檢查)
// 與略過時要留意的路徑。Backend Go CD 與其他呼叫端只靠這些輸入呼叫它。
var backendDeployInputs = map[string]bool{
	"component_name":      true,
	"version_file":        true,
	"version_format":      true,
	"tag_prefix":          true,
	"dockerfile_path":     false,
	"build_context":       false,
	"ecr_repository":      false,
	"image_source_paths":  false,
	"aws_region":          true,
	"stacks":              true,
	"release_notes_paths": true,
	"on_tag_exists":       true,
	"skip_notice_paths":   false,
}

// backendSharedParameterFiles 是 photo-resources 模板在正式與測試環境的兩個參數檔，它們變更時都會觸發 Backend CI，也算在後端版本涵蓋的路徑內。
// API Gateway 的參數檔不在這裡，由 Platform CD 部署。
var backendSharedParameterFiles = []string{
	"infra/params/prod-photo-resources.json",
	"infra/params/test-photo-resources.json",
}

// backendPackageAndScriptTools 是 deploy job 不能執行的程式：套件管理工具、語言執行環境，以及會執行 repo 腳本的 shell 與 make。
var backendPackageAndScriptTools = []string{
	"pip", "pip3", "npm", "npx", "pnpm", "yarn", "corepack", "apt", "apt-get", "brew",
	"go", "uv", "uvx", "poetry", "gem", "bundle", "cargo", "make", "python", "python3",
	"node", "bash", "sh", "source",
}

// backendAllowedDeployActions 是 deploy job 唯一可以呼叫的 action (以 uses 的開頭比對)：
// 取得模板、下載映像、取得 AWS 權限與登入 ECR，沒有任何安裝套件或執行 repo 程式的 action。
var backendAllowedDeployActions = []string{
	"actions/checkout@",
	"actions/download-artifact@",
	"aws-actions/configure-aws-credentials@",
	"aws-actions/amazon-ecr-login@",
}

// inputReference 比對運算式裡的 inputs.<名稱>，第一個括號是名稱。
var inputReference = regexp.MustCompile(`\binputs\.([A-Za-z0-9_]+)`)

// TestDeployComponentWorkflowIsOnlyCallable 確認被呼叫的 reusable workflow 只能由 workflow_call 觸發 (任何事件都不會直接執行它)，
// workflow 層級不授予任何權限 (permissions: {})，沒有自己的 concurrency (workflow 層級與 job 層級都沒有：
// 序列化只由呼叫端 workflow 層級的 concurrency 負責，兩邊都設會互相卡死)，
// 所有輸入的型別都是字串 (workflow_call 的輸入只能是字串、數字或布林)，
// 而且只有 build、deploy、release 三個 job (任何新增的 job 都要補上來源條件與測試)。
func TestDeployComponentWorkflowIsOnlyCallable(t *testing.T) {
	workflow, _ := loadBackendCD(t)

	triggers, ok := workflow.Triggers()
	if !ok {
		t.Fatalf("%s 沒有 on 觸發設定", backendDeployWorkflowFile)
	}
	if keys := mappingKeys(triggers); !slices.Equal(keys, []string{"workflow_call"}) {
		t.Errorf("reusable workflow 只能由 workflow_call 觸發，實際的觸發事件是 %q", keys)
	}

	grants, present := permissionsOf(t, workflow.Document, backendDeployWorkflowFile)
	if !present || len(grants) != 0 {
		t.Errorf("reusable workflow 層級的 permissions 必須是 {} (各 job 自己宣告需要的權限)，實際是 %v (有寫 permissions：%v)", grants, present)
	}
	if _, has := contract.Lookup(workflow.Document, "concurrency"); has {
		t.Errorf("reusable workflow 不能有 workflow 層級的 concurrency：序列化由呼叫端負責，兩邊都設會互相卡死")
	}

	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("取得 job 清單失敗：%v", err)
	}
	if !slices.Equal(names, backendCDJobs) {
		t.Errorf("reusable workflow 的 job 必須依序是 %q，實際是 %q", backendCDJobs, names)
	}
	for _, name := range names {
		if _, has := contract.Lookup(mustJob(t, workflow, name), "concurrency"); has {
			t.Errorf("job %s 不能有自己的 concurrency：序列化要以整個 run 為單位，設在呼叫端 workflow 層級", name)
		}
	}

	inputs := workflowCallDeclarations(workflow, "inputs")
	for _, name := range slices.Sorted(maps.Keys(inputs)) {
		if inputs[name].Type != "string" {
			t.Errorf("輸入 %s 的 type 必須是 string，實際是 %q", name, inputs[name].Type)
		}
	}
}

// TestDeployComponentWorkflowInterface 確認 reusable workflow 宣告的輸入就是 backendDeployInputs 列出的那些，必填與選填也相同：
// 元件名稱、版號檔路徑與讀取方式、tag 前綴、區域、依序更新的 stack 清單、
// Release Notes 路徑、版號已發布時的處理是必填，Dockerfile 與建置目錄、ECR repository (三個映像輸入)、略過說明路徑是選填 (有預設值)。
// 輸入多了、少了或必填條件變了，所有呼叫端都要跟著改，所以要讓測試失敗。
// 三個映像輸入的預設值與其他細節由 TestDeployComponentWorkflowImageInputsAreOptional 檢查。
func TestDeployComponentWorkflowInterface(t *testing.T) {
	workflow, _ := loadBackendCD(t)
	inputs := workflowCallDeclarations(workflow, "inputs")

	if got, want := slices.Sorted(maps.Keys(inputs)), slices.Sorted(maps.Keys(backendDeployInputs)); !slices.Equal(got, want) {
		t.Errorf("reusable workflow 的輸入必須是 %q，實際是 %q", want, got)
	}
	for _, name := range slices.Sorted(maps.Keys(backendDeployInputs)) {
		declaration, ok := inputs[name]
		if !ok {
			continue
		}
		if declaration.Required != backendDeployInputs[name] {
			t.Errorf("輸入 %s 是否必填：預期 %v，實際 %v", name, backendDeployInputs[name], declaration.Required)
		}
		if !declaration.Required && !declaration.HasDefault {
			t.Errorf("選填的輸入 %s 必須有預設值 (default)", name)
		}
	}
}

// spectra-scenario: delivery-pipelines / Release a platform version
// TestDeployComponentWorkflowImageInputsAreOptional 確認三個映像輸入 (dockerfile_path、build_context、ecr_repository) 都是選填的字串，
// 預設值是空字串 (空字串就代表沒有填)：沒有映像的發版線 (例如只更新 CloudFormation 模板的平台發版線) 可以一個都不傳，
// 它們在 workflow 層級的 env (DOCKERFILE_PATH、BUILD_CONTEXT、IMAGE_NAME) 仍然取自這三個輸入，沒有映像時是空字串。
// 其他輸入的必填與選填由 TestDeployComponentWorkflowInterface 檢查，三個映像輸入「都填或都不填」由 TestDeployComponentWorkflowRequiresAllOrNoImageInputs 檢查。
func TestDeployComponentWorkflowImageInputsAreOptional(t *testing.T) {
	workflow, _ := loadBackendCD(t)
	inputs := workflowCallDeclarations(workflow, "inputs")
	for _, name := range backendImageInputs {
		declaration, ok := inputs[name]
		if !ok {
			t.Errorf("reusable workflow 必須宣告輸入 %s", name)
			continue
		}
		if declaration.Required {
			t.Errorf("輸入 %s 必須是選填 (required: false)：沒有映像的發版線不會傳它", name)
		}
		if declaration.Type != "string" {
			t.Errorf("輸入 %s 的 type 必須是 string，實際是 %q", name, declaration.Type)
		}
		if got, has := textAt(workflow.Document, "on", "workflow_call", "inputs", name, "default"); !has || got != "" {
			t.Errorf("輸入 %s 的預設值必須是空字串 (default: \"\")，空字串代表沒有填，實際是 %q (有預設值：%v)", name, got, has)
		}
	}

	// workflow 層級的 env 取自這三個輸入；沒有映像時它們是空字串
	for envName, wantInput := range map[string]string{
		"IMAGE_NAME":      "ecr_repository",
		"DOCKERFILE_PATH": "dockerfile_path",
		"BUILD_CONTEXT":   "build_context",
	} {
		want := "${{ inputs." + wantInput + " }}"
		if got, _ := textAt(workflow.Document, "env", envName); got != want {
			t.Errorf("workflow 的 %s 必須取自輸入 %s (%s)，實際是 %q", envName, wantInput, want, got)
		}
	}
}

// TestDeployComponentWorkflowDeclaresSecrets 確認 reusable workflow 在 on.workflow_call.secrets 宣告 AWS_ACCOUNT_ID 為必填
// (required: true)：呼叫端沒傳入時，secret 會解析為空字串而不是錯誤，必填才能讓沒傳的呼叫端在被呼叫的 workflow 一開始就失敗；
// required: true 只檢查呼叫端有沒有傳入、不檢查值，值是否正確由 deploy job 的檢查步驟負責 (見 TestBackendCDChecksAccountIDSecret)。
// 另外宣告 release 撰寫 Release Notes 用的四個金鑰 (三個 API 金鑰與 Codex 的 access token，選填，沒有金鑰時 Release Notes 改用 commit 記錄，不能讓發版失敗)，沒有其他 secret。
func TestDeployComponentWorkflowDeclaresSecrets(t *testing.T) {
	workflow, _ := loadBackendCD(t)
	secrets := workflowCallDeclarations(workflow, "secrets")

	if account, ok := secrets[backendAccountIDSecret]; !ok || !account.Required {
		t.Errorf("%s 必須宣告為必填的 secret (required: true)：呼叫端沒傳入時 secret 會是空字串而不報錯，實際是 %+v (有宣告：%v)", backendAccountIDSecret, account, ok)
	}
	for _, name := range backendReleaseSecrets {
		declaration, ok := secrets[name]
		if !ok {
			t.Errorf("reusable workflow 必須宣告 secret %s：release job 要用它撰寫 Release Notes", name)
		} else if declaration.Required {
			t.Errorf("secret %s 必須是選填：沒有金鑰時 Release Notes 改用 commit 記錄，不能讓發版失敗", name)
		}
	}
	if got, want := slices.Sorted(maps.Keys(secrets)), slices.Sorted(slices.Values(backendCallerSecrets)); !slices.Equal(got, want) {
		t.Errorf("reusable workflow 宣告的 secret 必須是 %q，實際是 %q", want, got)
	}
}

// spectra-scenario: infrastructure-environments / Build images without deployment credentials
// TestBackendCDDeployJobRunsNoRepositoryCode 確認持有 id-token 的 deploy job 不安裝套件、不執行該 commit 的腳本：
// 只呼叫白名單內的 action，指令裡沒有套件管理工具、語言執行環境、shell 或 ./ 開頭的程式，也不建置映像，
// 只載入 build job 建好的映像 (docker load)。
func TestBackendCDDeployJobRunsNoRepositoryCode(t *testing.T) {
	_, steps := loadBackendCD(t)
	for _, step := range steps["deploy"] {
		if step.Uses != "" && !slices.ContainsFunc(backendAllowedDeployActions, func(prefix string) bool {
			return strings.HasPrefix(step.Uses, prefix)
		}) {
			t.Errorf("deploy job 的步驟 %q 呼叫了 %s，不在允許的 action 清單 %q 內", step.Name, step.Uses, backendAllowedDeployActions)
		}
		for _, command := range shellCommands(step.Run) {
			for _, token := range command {
				if slices.Contains(backendPackageAndScriptTools, token) || strings.HasPrefix(token, "./") {
					t.Errorf("deploy job 的步驟 %q 執行了 %q：持有 id-token 的 job 不能安裝套件或執行該 commit 的腳本", step.Name, command)
				}
			}
			if len(command) > 1 && command[0] == "docker" && strings.HasPrefix(command[1], "build") {
				t.Errorf("deploy job 的步驟 %q 建置映像 (%q)：映像只能在沒有 AWS 權限的 build job 建置", step.Name, command)
			}
		}
	}

	loadStep, ok := findStep(steps["deploy"], func(step stepView) bool {
		return len(findCommands(step.Run, "docker", "load")) > 0
	})
	if !ok {
		t.Fatalf("deploy job 必須以 docker load 載入 build job 建好的映像")
	}
	download, ok := findStep(steps["deploy"], func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "actions/download-artifact@")
	})
	if !ok || download.Index >= loadStep.Index {
		t.Errorf("deploy job 必須先下載 build job 上傳的映像 artifact，再 docker load")
	}
	if download.With["name"] != "component-image" {
		t.Errorf("deploy job 下載的 artifact 必須和 build job 上傳的同名 (component-image)，實際是 %q", download.With["name"])
	}
}

// TestBackendCDDeployJobDockerCommandsAreAllowlisted 確認持有 id-token 的 deploy job 裡，所有 docker 指令都在白名單內：
// 只能 docker load (載入 build job 建好的映像)、docker image inspect (確認映像存在)、docker tag 與 docker push (推送到正式 ECR)，
// docker login 若有出現也可以；docker run、exec、create、compose 等會執行容器或建置映像的指令一律不行。
// 容器裡的程式能讀到 runner 的 AWS 憑證，所以持有 OIDC 權限的 job 不能執行它們 (比對規則與其他寫法見 requireDockerAllowlist)。
func TestBackendCDDeployJobDockerCommandsAreAllowlisted(t *testing.T) {
	_, steps := loadBackendCD(t)
	requireDockerAllowlist(t, "deploy", steps["deploy"])
}

// spectra-scenario: infrastructure-environments / Build images without deployment credentials
// TestBackendCDBuildJobBuildsAndSavesImage 確認 build job 建置單一 manifest 的 linux/amd64 映像
// (關閉 provenance 與 SBOM)，Dockerfile 與建置目錄來自呼叫端傳入的輸入，
// 以 docker save 存成檔案後上傳為只保存 1 天的 artifact，且不推送映像。
func TestBackendCDBuildJobBuildsAndSavesImage(t *testing.T) {
	workflow, steps := loadBackendCD(t)
	if arch, _ := textAt(workflow.Document, "env", "IMAGE_ARCH"); arch != "linux/amd64" {
		t.Errorf("workflow 的 IMAGE_ARCH 必須是 linux/amd64 (Lambda 函式的架構)，實際是 %q", arch)
	}
	if got, _ := textAt(workflow.Document, "env", "DOCKERFILE_PATH"); got != "${{ inputs.dockerfile_path }}" {
		t.Errorf("workflow 的 DOCKERFILE_PATH 必須取自輸入 dockerfile_path，實際是 %q", got)
	}
	if got, _ := textAt(workflow.Document, "env", "BUILD_CONTEXT"); got != "${{ inputs.build_context }}" {
		t.Errorf("workflow 的 BUILD_CONTEXT 必須取自輸入 build_context，實際是 %q", got)
	}

	buildStep, ok := findStep(steps["build"], func(step stepView) bool {
		return len(findCommands(step.Run, "docker", "build")) > 0
	})
	if !ok {
		t.Fatalf("build job 必須以 docker build 建置映像")
	}
	command := findCommands(buildStep.Run, "docker", "build")[0]
	for _, flag := range []string{"--provenance=false", "--sbom=false"} {
		if !slices.Contains(command, flag) {
			t.Errorf("docker build 必須帶 %s：Lambda 不接受 manifest list，實際的指令是 %q", flag, command)
		}
	}
	if platform, found := flagValues(command, "--platform"); !found || !slices.Equal(platform, []string{"$IMAGE_ARCH"}) {
		t.Errorf("docker build 必須以 --platform \"$IMAGE_ARCH\" 指定架構，實際是 %q", platform)
	}
	if dockerfile, found := flagValues(command, "-f"); !found || len(dockerfile) == 0 || dockerfile[0] != "$DOCKERFILE_PATH" {
		t.Errorf("docker build 必須以 -f \"$DOCKERFILE_PATH\" 指定呼叫端傳入的 Dockerfile，實際是 %q", dockerfile)
	}
	if command[len(command)-1] != "$BUILD_CONTEXT" {
		t.Errorf("docker build 的最後一個參數必須是呼叫端傳入的建置目錄 \"$BUILD_CONTEXT\"，實際是 %q", command[len(command)-1])
	}

	saveStep, ok := findStep(steps["build"], func(step stepView) bool {
		return len(findCommands(step.Run, "docker", "save")) > 0
	})
	if !ok || saveStep.Index <= buildStep.Index {
		t.Fatalf("build job 必須在 docker build 之後以 docker save 存成檔案")
	}
	upload, ok := findStep(steps["build"], func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "actions/upload-artifact@")
	})
	if !ok || upload.Index <= saveStep.Index {
		t.Fatalf("build job 必須在 docker save 之後以 actions/upload-artifact 上傳映像檔")
	}
	if upload.With["retention-days"] != "1" {
		t.Errorf("映像 artifact 只在 build 與 deploy 之間傳遞，retention-days 必須是 1，實際是 %q", upload.With["retention-days"])
	}
	if upload.With["name"] != "component-image" {
		t.Errorf("映像 artifact 的名稱必須是 component-image (deploy job 以同名下載)，實際是 %q", upload.With["name"])
	}
}

// spectra-scenario: infrastructure-environments / Deploy production with the production role
// TestBackendCDAssumesProductionRoleThroughOIDC 確認只有 deploy job 取得 AWS 權限，且是以 OIDC 擔任正式部署角色：
// 使用 production environment，角色 ARN 以 AWS_ACCOUNT_ID 組成，區域取自呼叫端傳入的輸入 (aws_region)，遮蔽帳號 ID，沒有任何長期金鑰輸入，
// 並且所有 AWS 與 docker push 指令都在取得權限之後。
func TestBackendCDAssumesProductionRoleThroughOIDC(t *testing.T) {
	workflow, steps := loadBackendCD(t)

	for _, jobName := range backendCDJobs {
		environment, has := textAt(mustJob(t, workflow, jobName), "environment")
		switch {
		case jobName == "deploy" && (!has || environment != "production"):
			t.Errorf("deploy job 必須宣告 environment: production，實際是 %q (有宣告：%v)", environment, has)
		case jobName != "deploy" && has:
			t.Errorf("job %s 不能宣告 environment (%s)：只有 deploy job 使用 production environment", jobName, environment)
		}
	}

	configureCount := 0
	for _, jobName := range backendCDJobs {
		for _, step := range steps[jobName] {
			if !strings.HasPrefix(step.Uses, "aws-actions/configure-aws-credentials@") {
				continue
			}
			configureCount++
			if jobName != "deploy" {
				t.Errorf("job %s 呼叫了 configure-aws-credentials：只有 deploy job 可以取得 AWS 權限", jobName)
			}
		}
	}
	if configureCount != 1 {
		t.Errorf("整個 workflow 必須剛好呼叫一次 configure-aws-credentials，實際有 %d 次", configureCount)
	}

	configure, ok := findStep(steps["deploy"], func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "aws-actions/configure-aws-credentials@")
	})
	if !ok {
		t.Fatalf("deploy job 必須以 configure-aws-credentials 取得 AWS 權限")
	}
	wantRole := "arn:aws:iam::" + backendAccountIDExpression + ":role/" + backendDeployRoleName
	if configure.With["role-to-assume"] != wantRole {
		t.Errorf("role-to-assume 必須是 %s，實際是 %q", wantRole, redactDigits(configure.With["role-to-assume"]))
	}
	if configure.With["aws-region"] != backendRegionExpression {
		t.Errorf("aws-region 必須是 %s，實際是 %q", backendRegionExpression, configure.With["aws-region"])
	}
	if configure.With["mask-aws-account-id"] != "true" {
		t.Errorf("mask-aws-account-id 必須是 true (遮蔽 log 裡的帳號 ID)，實際是 %q", configure.With["mask-aws-account-id"])
	}
	for _, input := range []string{"aws-access-key-id", "aws-secret-access-key", "aws-session-token"} {
		if _, has := configure.With[input]; has {
			t.Errorf("configure-aws-credentials 不能傳入長期金鑰輸入 %s，只能以 OIDC 擔任角色", input)
		}
	}

	for _, step := range steps["deploy"] {
		usesAWS := strings.HasPrefix(step.Uses, "aws-actions/amazon-ecr-login@") ||
			len(findCommands(step.Run, "aws")) > 0 ||
			len(findCommands(step.Run, "docker", "push")) > 0
		// aws 指令可能接在 $( 後面，findCommands 已經以 $( 切開，所以這裡也能看到
		if usesAWS && step.Index <= configure.Index {
			t.Errorf("步驟 %q 使用 AWS，必須在 configure-aws-credentials (第 %d 個步驟) 之後", step.Name, configure.Index+1)
		}
	}
}

// TestBackendCDChecksAccountIDSecret 確認 deploy job 在取得 AWS 憑證之前，先檢查它取得的 AWS_ACCOUNT_ID 是 12 位數字：
// 呼叫端沒有傳入，或 production environment 沒有設定這個 secret 時它會是空字串而不是錯誤 (required: true 只檢查呼叫端有沒有傳入，不檢查值)，
// 不檢查的話角色 ARN 不完整，錯誤很難看出原因。
// 檢查失敗時 exit 1，而且訊息同時說明「呼叫端沒有傳入」與「production environment 沒有設定或內容不正確」兩種原因，不印出帳號 ID。
func TestBackendCDChecksAccountIDSecret(t *testing.T) {
	_, steps := loadBackendCD(t)
	check, ok := findStep(steps["deploy"], func(step stepView) bool {
		return step.Env["AWS_ACCOUNT_ID"] == backendAccountIDExpression
	})
	if !ok {
		t.Fatalf("deploy job 必須有步驟以 env 傳入 AWS_ACCOUNT_ID=%s 並檢查它的格式", backendAccountIDExpression)
	}
	configure, ok := findStep(steps["deploy"], func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "aws-actions/configure-aws-credentials@")
	})
	if !ok || check.Index >= configure.Index {
		t.Errorf("檢查帳號 ID 的步驟 (第 %d 個) 必須在取得 AWS 憑證之前", check.Index+1)
	}
	if commandIndex(check.Run, "[[", "$AWS_ACCOUNT_ID", "=~") < 0 {
		t.Errorf("檢查帳號 ID 的步驟必須以 [[ \"$AWS_ACCOUNT_ID\" =~ ... ]] 比對格式")
	}
	if commandIndex(check.Run, "exit", "1") < 0 {
		t.Errorf("帳號 ID 格式不符時，檢查帳號 ID 的步驟必須 exit 1")
	}
	if commandIndex(check.Run, "true") >= 0 || commandIndex(check.Run, ":") >= 0 {
		t.Errorf("檢查帳號 ID 的步驟不能以 || true 之類的寫法放行")
	}
	for _, command := range findCommands(check.Run, "echo") {
		for _, token := range command {
			if strings.Contains(token, "$AWS_ACCOUNT_ID") || strings.Contains(token, "${AWS_ACCOUNT_ID") {
				t.Errorf("檢查帳號 ID 的步驟不能把帳號 ID 印出來，但指令 %q 展開了它", command)
			}
		}
	}
	// 錯誤訊息要讓人分得出兩種原因：呼叫端沒有傳入 (值為空)，以及 production environment 沒有設定或內容不正確
	for _, reason := range []string{"呼叫端沒有傳入", "production environment 沒有設定"} {
		if !strings.Contains(check.Run, reason) {
			t.Errorf("檢查帳號 ID 的步驟的錯誤訊息必須說明可能的原因「%s」", reason)
		}
	}
}

// TestBackendCDNamesMatchAccountTemplate 確認 workflow 使用的部署角色、執行角色與 ECR repository 名稱，
// 和帳戶基礎模板與它的參數檔定義的一致 (改名時 workflow 會跟著失敗，而不是到部署時才發現)；
// ECR repository 由呼叫端以 ecr_repository 傳入，reusable workflow 以它當映像名稱與推送的 repository。
func TestBackendCDNamesMatchAccountTemplate(t *testing.T) {
	workflow, steps := loadBackendCD(t)

	templatePath, err := contract.RepoPath("infra", "account-bootstrap.yaml")
	if err != nil {
		t.Fatalf("找不到帳戶基礎模板：%v", err)
	}
	template, err := contract.LoadTemplate(templatePath)
	if err != nil {
		t.Fatalf("載入帳戶基礎模板失敗：%v", err)
	}
	for logicalID, want := range map[string]string{
		"ProdDeployRole":    backendDeployRoleName,
		"ProdExecutionRole": backendExecutionRoleName,
	} {
		resource, ok := template.Resources[logicalID]
		if !ok {
			t.Errorf("帳戶基礎模板沒有資源 %s", logicalID)
			continue
		}
		if got, _ := textAt(resource.Properties, "RoleName"); got != want {
			t.Errorf("帳戶基礎模板的 %s 角色名稱是 %q，workflow 使用的是 %q", logicalID, got, want)
		}
	}

	parametersPath, err := contract.RepoPath("infra", "params", "naver-account-bootstrap.json")
	if err != nil {
		t.Fatalf("找不到帳戶基礎模板的參數檔：%v", err)
	}
	parameters, err := contract.LoadParameterFile(parametersPath)
	if err != nil {
		t.Fatalf("讀取帳戶基礎模板的參數檔失敗：%v", err)
	}
	if got := parameters["ProdEcrRepositoryName"]; got != backendRepositoryName {
		t.Errorf("帳戶基礎模板的正式 ECR repository 是 %q，workflow 使用的是 %q", got, backendRepositoryName)
	}
	if got, _ := textAt(workflow.Document, "env", "IMAGE_NAME"); got != "${{ inputs.ecr_repository }}" {
		t.Errorf("workflow 的 IMAGE_NAME 必須取自輸入 ecr_repository (也就是正式 ECR repository 的名稱)，實際是 %q", got)
	}
	if got := backendCallerInputs(t)["ecr_repository"]; got != backendRepositoryName {
		t.Errorf("呼叫端傳入的 ecr_repository 必須是正式 ECR repository %q，實際是 %q", backendRepositoryName, got)
	}

	wantRole := "arn:aws:iam::" + backendAccountIDExpression + ":role/" + backendExecutionRoleName
	for _, deploy := range cloudFormationDeploys(steps["deploy"]) {
		roles, _ := flagValues(deploy.Tokens, "--role-arn")
		if len(roles) != 1 {
			t.Errorf("步驟 %q 的 aws cloudformation deploy 必須剛好有一個 --role-arn，實際是 %q", deploy.Step.Name, redactAll(roles))
			continue
		}
		if got, ok := resolveVariable(roles[0], deploy.Step.Env); !ok || got != wantRole {
			t.Errorf("步驟 %q 的 --role-arn 必須是正式執行角色 %s，實際是 %q", deploy.Step.Name, wantRole, redactDigits(got))
		}
	}
}

// spectra-scenario: delivery-pipelines / Deploy a fix that kept the same version
// TestBackendCDImageTagAndDigest 確認映像標籤是「版號-commit 前 12 碼」(同一版號的不同 commit 不會得到同一個標籤)，
// 推送前先查同一標籤是否已存在 (已存在才沿用它的 digest，只有「找不到映像」才推送，其他錯誤讓 job 失敗)，
// 而且之後更新 stack 用的是推送步驟輸出的 digest。
func TestBackendCDImageTagAndDigest(t *testing.T) {
	workflow, steps := loadBackendCD(t)

	version := mustStepByID(t, steps["build"], "build", "version")
	if version.Env["HEAD_SHA"] != headSHAExpression {
		t.Errorf("組映像標籤的步驟必須以 env 傳入 HEAD_SHA=%s，實際是 %q", headSHAExpression, version.Env["HEAD_SHA"])
	}
	if commandIndex(version.Run, backendImageTagAssignment) < 0 {
		t.Errorf("build job 必須以 %s 組出映像標籤 (版號加上 commit 前 12 碼)", backendImageTagAssignment)
	}
	hasTagOutput := slices.ContainsFunc(findCommands(version.Run, "echo"), func(command []string) bool {
		return slices.Contains(command, "image_tag=${IMAGE_TAG}")
	})
	if !hasTagOutput {
		t.Errorf("build job 必須把映像標籤寫成步驟輸出 image_tag")
	}
	if got, _ := textAt(mustJob(t, workflow, "build"), "outputs", "image_tag"); got != "${{ steps.version.outputs.image_tag }}" {
		t.Errorf("build job 的輸出 image_tag 必須取自版號步驟，實際是 %q", got)
	}

	buildStep, ok := findStep(steps["build"], func(step stepView) bool {
		return len(findCommands(step.Run, "docker", "build")) > 0
	})
	if !ok {
		t.Fatalf("build job 沒有 docker build 步驟")
	}
	if buildStep.Env["IMAGE_TAG"] != "${{ steps.version.outputs.image_tag }}" {
		t.Errorf("docker build 的 IMAGE_TAG 必須取自版號步驟的輸出，實際是 %q", buildStep.Env["IMAGE_TAG"])
	}
	if tag, found := flagValues(findCommands(buildStep.Run, "docker", "build")[0], "-t"); !found || !slices.Equal(tag, []string{"${IMAGE_NAME}:${IMAGE_TAG}"}) {
		t.Errorf("docker build 必須以 -t \"${IMAGE_NAME}:${IMAGE_TAG}\" 標記映像，實際是 %q", tag)
	}

	push := mustStepByID(t, steps["deploy"], "deploy", backendPushStepID)
	if push.Env["IMAGE_TAG"] != backendImageTagOutput {
		t.Errorf("推送步驟的 IMAGE_TAG 必須取自 build job 的輸出 %s，實際是 %q", backendImageTagOutput, push.Env["IMAGE_TAG"])
	}
	if push.Env["REPOSITORY_URI"] != backendRepositoryURIExpression {
		t.Errorf("推送步驟的 REPOSITORY_URI 必須由帳號 ID、區域與 repository 名稱組成：%s，實際是 %q", backendRepositoryURIExpression, redactDigits(push.Env["REPOSITORY_URI"]))
	}

	lookups := findCommands(push.Run, "aws", "ecr", "describe-images")
	if len(lookups) != 2 {
		t.Fatalf("推送步驟必須在推送前查一次、推送後取一次 digest (兩次 aws ecr describe-images)，實際有 %d 次", len(lookups))
	}
	if ids, _ := flagValues(lookups[0], "--image-ids"); !slices.Equal(ids, []string{"imageTag=${IMAGE_TAG}"}) {
		t.Errorf("推送前必須以映像標籤查詢 ECR (--image-ids \"imageTag=${IMAGE_TAG}\")，實際是 %q", ids)
	}
	lookupIndex := commandIndex(push.Run, "aws", "ecr", "describe-images")
	pushIndex := commandIndex(push.Run, "docker", "push")
	tagIndex := commandIndex(push.Run, "docker", "tag")
	if lookupIndex < 0 || pushIndex < 0 || tagIndex < 0 || lookupIndex > tagIndex || tagIndex > pushIndex {
		t.Errorf("推送步驟必須先查詢標籤是否存在 (位置 %d)，再 docker tag (位置 %d) 與 docker push (位置 %d)", lookupIndex, tagIndex, pushIndex)
	}
	notFound := slices.ContainsFunc(findCommands(push.Run, "grep"), func(command []string) bool {
		return slices.Contains(command, "ImageNotFoundException")
	})
	if !notFound {
		t.Errorf("推送步驟只能在 ECR 回報 ImageNotFoundException 時推送新映像，其他查詢錯誤必須讓 job 失敗")
	}
	if pushes := findCommands(push.Run, "docker", "push"); len(pushes) != 1 || !slices.Equal(pushes[0], []string{"docker", "push", "${REPOSITORY_URI}:${IMAGE_TAG}"}) {
		t.Errorf("推送步驟必須只推送一個 ${REPOSITORY_URI}:${IMAGE_TAG}，實際是 %s", redactCommands(pushes))
	}
	hasDigestOutput := slices.ContainsFunc(findCommands(push.Run, "echo"), func(command []string) bool {
		return slices.Contains(command, "digest=${DIGEST}")
	})
	if !hasDigestOutput {
		t.Errorf("推送步驟必須把映像 digest 寫成步驟輸出 digest")
	}

	updateStep, ok := findStep(steps["deploy"], func(step stepView) bool {
		return len(findCommands(step.Run, "aws", "cloudformation", "deploy")) > 0
	})
	if !ok {
		t.Fatalf("deploy job 沒有以 aws cloudformation deploy 更新 stack 的步驟")
	}
	if updateStep.Env["IMAGE_URI"] != backendRepositoryURIExpression+"@"+backendDigestOutput {
		t.Errorf("更新 stack 的映像必須以 digest 指定 (<repository>@<digest>)，實際是 %q", redactDigits(updateStep.Env["IMAGE_URI"]))
	}
	if updateStep.Index <= push.Index {
		t.Errorf("更新 stack 必須在推送映像 (第 %d 個步驟) 之後", push.Index+1)
	}
}

// TestDeployComponentWorkflowFailsWhenReleaseTagExistsInFailMode 確認共用的部署 workflow 在 on_tag_exists 是 fail 時，版號對應的 tag (呼叫端傳入的前綴加版號) 已存在就失敗：
// build job 在建置前就失敗，這時 deploy 與 release 都不會執行 (deploy 依賴 build)，所以不會推送映像、不會更新 stack，也不會重複發版。
// fail 是共用 workflow 保留的合法輸入；目前三個呼叫端都傳 skip (見 TestBackendCDSkipsPublishedVersion、TestBackendGoCDSkipsPublishedVersion 與 TestPlatformCDSkipsPublishedVersion)，這個測試守住 fail 模式的行為。
// 版號步驟先檢查 tag、再比對 main 的版號 (先後由 TestBackendGoCDComparesVersionWithMain 固定)，所以 tag 已存在時直接失敗、不再比對版號；
// fail 模式下兩項檢查不論先後都會失敗，差別只在錯誤訊息，沒有保護因此變少 (版號比對的保護由 TestBackendCDRejectsVersionNotDeclaredOnMain 檢查)。
func TestDeployComponentWorkflowFailsWhenReleaseTagExistsInFailMode(t *testing.T) {
	workflow, steps := loadBackendCD(t)

	version := mustStepByID(t, steps["build"], "build", "version")
	if commandIndex(version.Run, backendTagAssignment) < 0 {
		t.Errorf("版號步驟必須以 %s 組出 release tag 名稱 (呼叫端傳入的前綴加版號)", backendTagAssignment)
	}
	if version.Env["TAG_PREFIX"] != "${{ inputs.tag_prefix }}" {
		t.Errorf("版號步驟的 TAG_PREFIX 必須取自輸入 tag_prefix，實際是 %q", version.Env["TAG_PREFIX"])
	}
	if version.Env["ON_TAG_EXISTS"] != "${{ inputs.on_tag_exists }}" {
		t.Errorf("版號步驟的 ON_TAG_EXISTS 必須取自輸入 on_tag_exists，實際是 %q", version.Env["ON_TAG_EXISTS"])
	}
	if fetches := findCommands(version.Run, "git", "fetch"); len(fetches) != 1 {
		t.Errorf("版號步驟必須剛好只有一個 git fetch (同時取得 main 與所有 tag)，實際有 %d 個：%q", len(fetches), fetches)
	}
	fetchIndex := mainAndTagsFetchIndex(version.Run)
	snapshotIndex := mainSnapshotRevParseIndex(version.Run)
	checkIndex := tagCheckRevParseIndex(version.Run)
	showIndex := commandIndex(version.Run, "git", "show", backendMainSnapshotVersionRef)
	if fetchIndex < 0 || snapshotIndex < 0 || checkIndex < 0 || showIndex < 0 ||
		fetchIndex > snapshotIndex || fetchIndex > checkIndex || snapshotIndex > showIndex {
		t.Errorf("版號步驟必須以單一 git fetch 同時取得 main 與 tag (位置 %d)，以 git rev-parse --verify 記下 MAIN_SHA (位置 %d)，在 fetch 之後檢查 tag 是否存在 (refs/tags/ 位置 %d)，並在讀 main 版號 (git show 位置 %d) 之前記下 MAIN_SHA", fetchIndex, snapshotIndex, checkIndex, showIndex)
	}

	// 檢查 tag 的那一行之後、下一個 fi 之前，必須有「on_tag_exists 不是 skip 就 exit 1」，也就是 tag 已存在時步驟失敗
	lines := strings.Split(version.Run, "\n")
	checkLine := -1
	for i, line := range lines {
		if strings.Contains(line, "git rev-parse") && strings.Contains(line, "refs/tags/") {
			checkLine = i
			break
		}
	}
	if checkLine < 0 {
		t.Fatalf("版號步驟沒有以 git rev-parse 檢查 refs/tags/ 是否已有這個 tag")
	}
	guarded, failsWhenTagExists := false, false
	for _, line := range lines[checkLine+1:] {
		trimmed := strings.TrimSpace(line)
		if strings.Contains(trimmed, `"$ON_TAG_EXISTS" != "skip"`) {
			guarded = true
		}
		if trimmed == "fi" {
			break
		}
		if trimmed == "exit 1" {
			failsWhenTagExists = true
		}
	}
	if !guarded || !failsWhenTagExists {
		t.Errorf("tag 已存在而且 on_tag_exists 不是 skip 時版號步驟必須 exit 1 (有判斷 on_tag_exists：%v，有 exit 1：%v)", guarded, failsWhenTagExists)
	}

	buildStep, ok := findStep(steps["build"], func(step stepView) bool {
		return len(findCommands(step.Run, "docker", "build")) > 0
	})
	if !ok || version.Index >= buildStep.Index {
		t.Errorf("版號與 tag 檢查必須在 docker build 之前，tag 已存在時才不會白白建置")
	}

	if needs := jobNeeds(t, mustJob(t, workflow, "deploy"), "deploy"); !slices.Equal(needs, []string{"build"}) {
		t.Errorf("deploy job 必須只依賴 build，實際是 %q：build 失敗時才不會推送映像或更新 stack", needs)
	}
	for _, step := range steps["build"] {
		if step.ContinueOnError != "" {
			t.Errorf("build job 的步驟 %q 設了 continue-on-error：檢查失敗時不能繼續", step.Name)
		}
	}
	if continueOnError, has := textAt(mustJob(t, workflow, "build"), "continue-on-error"); has {
		t.Errorf("build job 設了 continue-on-error (%s)：tag 已存在時 job 必須失敗", continueOnError)
	}
}

// buildStepConditionReason 是 build job 的步驟 if 不符規定時，失敗訊息共用的原因說明。
const buildStepConditionReason = "build job 的步驟只有三類可以寫 if，而且依步驟的名稱與內容各有唯一的寫法：映像步驟 (建置、儲存、上傳映像)、略過時才輸出的通知步驟、要部署時才執行的比對部署內容步驟；" +
	"其他步驟 (輸入檢查、版號步驟、版號交叉比對步驟 Cross-check pyproject version with tomllib 等) 不論有沒有略過都必須執行，版號步驟裡 main 版號的比對只在沒有略過時執行，那是步驟內部的判斷，不是步驟的 if"

// buildStepNamedConditions 是 build job 裡依步驟名稱限定 if 的步驟：鍵是步驟名稱，值是該步驟唯一允許的 if。
// 映像步驟不在這裡，它們依內容辨認 (見 isBuildImageStep)；不在這裡、也不是映像步驟的步驟一律不能寫 if。
var buildStepNamedConditions = map[string]string{
	// 略過時輸出略過說明的步驟：只在版號已發布而略過時執行。
	backendReportStepName: backendSkipReportCondition,
	// 略過時提醒 main 宣告的版號還沒有 tag 的步驟：只在版號已發布而略過時執行。
	backendWarnStepName: backendSkipReportCondition,
	// 略過時提醒部署內容和已發布的 tag 不同的步驟：只在版號已發布而略過時執行。
	backendWarnContentStepName: backendSkipReportCondition,
	// 比對部署內容是否等於 origin/main 的步驟：只在沒有略過 (skip 是 false，要部署) 時執行。
	backendVerifyContentStepName: backendContentCheckCondition,
}

// buildStepConditionLabels 是三個允許的 if 在失敗訊息裡的稱呼：鍵是 if 的原文，值是用途與常數名稱。
// 訊息只印這些稱呼，不印 workflow 裡的 if 原文。
var buildStepConditionLabels = map[string]string{
	// 映像步驟的條件：沒有略過而且有映像。
	backendSkipStepCondition: "映像步驟的條件 backendSkipStepCondition",
	// 略過時通知步驟的條件：只在版號已發布而略過時執行。
	backendSkipReportCondition: "略過時通知步驟的條件 backendSkipReportCondition",
	// 比對部署內容步驟的條件：只在要部署時執行。
	backendContentCheckCondition: "比對部署內容步驟的條件 backendContentCheckCondition",
}

// isBuildImageStep 判斷 build job 的一個步驟是不是映像步驟：執行 docker build、執行 docker save，或呼叫 actions/upload-artifact。
// 依步驟的內容辨認，不看名稱，所以改了名稱的映像步驟也一樣要寫映像步驟的條件。
func isBuildImageStep(step stepView) bool {
	return len(findCommands(step.Run, "docker", "build")) > 0 ||
		len(findCommands(step.Run, "docker", "save")) > 0 ||
		strings.HasPrefix(step.Uses, "actions/upload-artifact@")
}

// buildStepAllowedCondition 回傳 build job 的一個步驟唯一允許的 if；空字串表示這個步驟不能寫 if。
// 映像步驟 (見 isBuildImageStep) 是 backendSkipStepCondition；
// 其他步驟依名稱查 buildStepNamedConditions (三個略過時的通知步驟與比對部署內容的步驟)；
// 名稱不在表裡的步驟 (包含輸入檢查、版號步驟與之後新增的步驟) 都是空字串。
func buildStepAllowedCondition(step stepView) string {
	if isBuildImageStep(step) {
		return backendSkipStepCondition
	}
	return buildStepNamedConditions[step.Name]
}

// buildStepConditionLabel 把步驟目前的 if 轉成失敗訊息裡的稱呼：
// 沒有寫是「沒有 if」，是三個允許的條件之一時用 buildStepConditionLabels 的稱呼，
// 其他寫法一律是「不在三個允許條件內的 if (原文不印出)」，不把 workflow 裡的 if 原文放進訊息。
func buildStepConditionLabel(condition string) string {
	if condition == "" {
		return "沒有 if"
	}
	if label, known := buildStepConditionLabels[condition]; known {
		return label
	}
	return "不在三個允許條件內的 if (原文不印出)"
}

// buildStepConditionProblems 檢查 build job 每個步驟的 if，回傳所有不符之處 (全部符合時是空清單)：
// 每個步驟依名稱與內容只有唯一允許的 if (見 buildStepAllowedCondition)，目前的 if 必須逐字等於它：
//   - 映像步驟 (docker build、docker save、actions/upload-artifact)：backendSkipStepCondition；
//   - Report skipped release、Warn if main's version is unreleased、Warn if deployed content changed since the release tag：backendSkipReportCondition；
//   - Verify deployed content matches main：backendContentCheckCondition；
//   - 其他步驟 (包含 Validate inputs、Extract version and check release tag 與之後新增的步驟)：不寫 if。
//
// 規則依步驟名稱限定，不看 if 的值是不是三個允許條件之一：Validate inputs 寫了通知步驟的條件 (略過時才執行) 也算問題，
// 輸入檢查會在略過時被跳過。沒有 if 的其他步驟自然通過，不依賴步驟清單的長度或順序。
// 第幾個步驟以步驟在清單裡的位置判斷；訊息裡印出的步驟名稱先遮蔽 6 位以上的連續數字，if 只印稱呼 (見 buildStepConditionLabel)，不印原文。
func buildStepConditionProblems(steps []stepView) []string {
	var problems []string
	for index, step := range steps {
		allowed := buildStepAllowedCondition(step)
		if step.If == allowed {
			continue
		}

		name := redactDigits(step.Name)
		if name == "" {
			name = "未命名"
		}
		wanted := "不寫 if"
		if allowed != "" {
			wanted = buildStepConditionLabels[allowed]
		}
		problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 現在是「%s」，依步驟的名稱與內容必須是「%s」：%s", index+1, name, buildStepConditionLabel(step.If), wanted, buildStepConditionReason))
	}
	return problems
}

// spectra-scenario: delivery-pipelines / Skip an unchanged backend version
// spectra-scenario: delivery-pipelines / Merge a contract-only change without a version bump
// TestBackendCDReservesSkipForExistingTag 確認 reusable workflow 的「版號已發布時略過」做法 (Backend CD 與 Backend Go CD 都使用)：
// on_tag_exists 是 skip 而且 tag 已存在時，版號步驟輸出 skip=true (預設 false)，build job 把它轉成輸出；
// 建置、儲存與上傳映像的步驟只在 skip 不是 true 而且有映像時執行 (有沒有映像見 TestDeployComponentWorkflowImageStepsNeedImage)，輸出略過說明的步驟只在 skip 是 true 時執行 (說明以 ::notice:: 輸出，
// 並以 git rev-list --count 註明自該 tag 以來指定的路徑有沒有變更)；
// deploy 的 if 在四個來源條件之外多一個「skip 不是 true」的條件，release 依賴 deploy，所以也跟著略過；build 與 release 的 if 沒有這個條件。
// build job 每個步驟的 if 依步驟名稱與內容只有唯一允許的寫法 (見 buildStepConditionProblems，反例由 TestBuildStepConditionProblems 檢查)：
// 映像步驟是 backendSkipStepCondition，三個略過時的通知步驟 (Report skipped release、Warn if main's version is unreleased、Warn if deployed content changed since the release tag) 是 backendSkipReportCondition，
// 比對部署內容的 Verify deployed content matches main 是 steps.version.outputs.skip == 'false' (只在要部署時執行)，其他步驟 (包含 Validate inputs) 不寫 if；
// 比對部署內容的步驟的位置與其他細節由 TestDeployComponentWorkflowContentChecksPlacement 檢查。
func TestBackendCDReservesSkipForExistingTag(t *testing.T) {
	workflow, steps := loadBackendCD(t)
	version := mustStepByID(t, steps["build"], "build", "version")

	falseIndex := commandIndex(version.Run, "SKIP=false")
	checkIndex := tagCheckRevParseIndex(version.Run)
	trueIndex := commandIndex(version.Run, "SKIP=true")
	if falseIndex < 0 || checkIndex < 0 || trueIndex < 0 || falseIndex > checkIndex || checkIndex > trueIndex {
		t.Errorf("版號步驟必須先 SKIP=false (位置 %d)，檢查 tag 是否存在 (refs/tags/ 位置 %d)，已存在而且 on_tag_exists 是 skip 時才 SKIP=true (位置 %d)", falseIndex, checkIndex, trueIndex)
	}
	if !slices.ContainsFunc(findCommands(version.Run, "echo"), func(command []string) bool {
		return slices.Contains(command, "skip=${SKIP}")
	}) {
		t.Errorf("版號步驟必須把 skip 寫成步驟輸出")
	}
	if got, _ := textAt(mustJob(t, workflow, "build"), "outputs", "skip"); got != "${{ steps.version.outputs.skip }}" {
		t.Errorf("build job 的輸出 skip 必須取自版號步驟，實際是 %q", got)
	}

	// 每個步驟的 if 依步驟名稱與內容只有唯一允許的寫法 (映像步驟、三個略過時的通知步驟、比對部署內容的步驟各一種，其他步驟不寫 if)，判斷在 buildStepConditionProblems
	for _, problem := range buildStepConditionProblems(steps["build"]) {
		t.Error(problem)
	}
	report := mustStepByName(t, steps["build"], "build", backendReportStepName)
	if report.If != backendSkipReportCondition {
		t.Errorf("輸出略過說明的步驟的 if 必須是 %q，實際是 %q", backendSkipReportCondition, report.If)
	}
	if report.Env["SKIP_NOTICE_PATHS"] != "${{ inputs.skip_notice_paths }}" {
		t.Errorf("輸出略過說明的步驟的 SKIP_NOTICE_PATHS 必須取自輸入 skip_notice_paths，實際是 %q", report.Env["SKIP_NOTICE_PATHS"])
	}
	if len(findCommands(report.Run, "git", "rev-list", "--count")) != 1 {
		t.Errorf("輸出略過說明的步驟必須以 git rev-list --count 計算自該 tag 以來指定路徑的 commit 數")
	}
	if !slices.ContainsFunc(findCommands(report.Run, "echo"), func(command []string) bool {
		return slices.ContainsFunc(command, func(token string) bool { return strings.HasPrefix(token, "::notice::") })
	}) {
		t.Errorf("輸出略過說明的步驟必須以 ::notice:: 輸出說明")
	}

	for _, jobName := range backendCDJobs {
		expression, _ := textAt(mustJob(t, workflow, jobName), "if")
		hasSkipClause := slices.Contains(conditionClauses(expression), backendSkipClause)
		if want := jobName == "deploy"; hasSkipClause != want {
			t.Errorf("job %s 的 if 是否含有條件 %q：預期 %v，實際 %v", jobName, backendSkipClause, want, hasSkipClause)
		}
	}
	if needs := jobNeeds(t, mustJob(t, workflow, "release"), "release"); !slices.Equal(needs, []string{"deploy"}) {
		t.Errorf("release job 必須只依賴 deploy (deploy 略過時 release 跟著略過)，實際是 %q", needs)
	}
}

// TestBuildStepConditionProblems 確認 build job 每個步驟的 if 依步驟的名稱與內容只有唯一允許的寫法：
//   - 通過：現在 deploy-component.yml build job 的 12 個步驟 (這裡依實際的名稱、順序與 if 模擬；真正的檔案由 TestBackendCDReservesSkipForExistingTag 讀檔後呼叫同一個函式)、
//     多出來的沒有 if 的步驟 (步驟清單的長度與順序不寫死)、沒有任何步驟、沒有名稱而且沒有 if 的步驟；
//   - 不通過：Validate inputs 寫成 if: steps.version.outputs.skip == 'true' (輸入檢查會在略過時被跳過)，
//     Extract version and check release tag 寫成通知步驟的條件 (版號步驟會在要部署時被跳過)，
//     Cross-check pyproject version with tomllib 寫了 if (版號交叉比對步驟略過時也要比對)，通知步驟以外的步驟 (包含沒有名稱的步驟) 套用通知步驟或其他兩種條件，
//     不在三個允許條件內的寫法，三個通知步驟與比對部署內容的步驟少了 if、寫成別的步驟的條件或寫得和允許的條件只差一點，
//     映像步驟 (依內容辨認，改名也一樣) 少了 if、只寫「沒有略過」、或寫成通知步驟的條件。
//
// 訊息指出步驟的位置與名稱 (6 位以上的連續數字先遮蔽)，並以稱呼說明現在與應該的 if，不印出 workflow 裡 if 的原文。
func TestBuildStepConditionProblems(t *testing.T) {
	const (
		// validateStepName 是 build job 驗證輸入的步驟名稱，它不論有沒有略過都必須執行。
		validateStepName = "Validate inputs"
		// versionStepName 是 build job 取得版號並檢查 release tag 的步驟名稱，它不論有沒有略過都必須執行。
		versionStepName = "Extract version and check release tag"
		// crossCheckStepName 是 build job 的版號交叉比對步驟名稱 (緊接在版號步驟之後)，它不論有沒有略過都必須執行，所以不能寫 if。
		crossCheckStepName = pyprojectCrossCheckStepName
		// futureStepName 是模擬「之後才新增的步驟」的名稱，它沒有 if，用來確認步驟清單變長時其他步驟仍自然通過。
		futureStepName = "A step added later"
	)
	// noticeSkippedCondition 是通知步驟的條件原文：只在版號已發布而略過時執行。
	// 設計文件的反例直接寫出這段原文 (Validate inputs 寫成 if: steps.version.outputs.skip == 'true')，這裡確認它和常數 backendSkipReportCondition 一致，常數改了這個測試會提醒。
	noticeSkippedCondition := "steps.version.outputs.skip == 'true'"
	if noticeSkippedCondition != backendSkipReportCondition {
		t.Fatalf("測試用的通知步驟條件必須等於 backendSkipReportCondition，目前不一致：測試是 %q，常數是 %q", noticeSkippedCondition, backendSkipReportCondition)
	}

	// currentBuildSteps 回傳依 deploy-component.yml 現在 build job 的 12 個步驟 (名稱、順序與 if) 模擬的清單；每次呼叫都回傳新的清單，案例修改它時不互相影響。
	currentBuildSteps := func() []stepView {
		return []stepView{
			{Name: "Checkout code", Uses: "actions/checkout@v6"},
			{Name: "Verify commit is on main", Run: "git fetch origin main"},
			{Name: validateStepName, Run: "echo validate"},
			{Name: versionStepName, Run: "echo version"},
			{Name: crossCheckStepName, Run: "echo cross-check"},
			{Name: backendVerifyContentStepName, If: backendContentCheckCondition, Run: "echo verify"},
			{Name: backendReportStepName, If: backendSkipReportCondition, Run: "echo report"},
			{Name: backendWarnStepName, If: backendSkipReportCondition, Run: "echo warn"},
			{Name: backendWarnContentStepName, If: backendSkipReportCondition, Run: "echo warn content"},
			{Name: "Build Docker image", If: backendSkipStepCondition, Run: "docker build --tag image ."},
			{Name: "Save image to a file", If: backendSkipStepCondition, Run: "docker save image --output image.tar"},
			{Name: "Upload image artifact", If: backendSkipStepCondition, Uses: "actions/upload-artifact@v7"},
		}
	}
	// withCondition 回傳模擬的清單，並把指定名稱的步驟的 if 換成 condition；找不到那個步驟時讓測試立刻失敗 (步驟改名時要同步更新這個測試)。
	withCondition := func(name, condition string) []stepView {
		steps := currentBuildSteps()
		for index := range steps {
			if steps[index].Name == name {
				steps[index].If = condition
				return steps
			}
		}
		t.Fatalf("模擬的 build job 步驟裡沒有名為 %q 的步驟", name)
		return nil
	}
	// wantMessage 組出指定步驟的失敗訊息裡「步驟名稱、現在的 if、應該的 if」那一段，案例用它確認訊息說對了三件事。
	wantMessage := func(name, current, wanted string) string {
		return fmt.Sprintf("(%s) 現在是「%s」，依步驟的名稱與內容必須是「%s」", name, current, wanted)
	}

	const (
		// labelSkipStep 是映像步驟的條件在訊息裡的稱呼。
		labelSkipStep = "映像步驟的條件 backendSkipStepCondition"
		// labelSkipReport 是通知步驟的條件在訊息裡的稱呼。
		labelSkipReport = "略過時通知步驟的條件 backendSkipReportCondition"
		// labelContentCheck 是比對部署內容步驟的條件在訊息裡的稱呼。
		labelContentCheck = "比對部署內容步驟的條件 backendContentCheckCondition"
		// labelNoCondition 是沒有 if 在訊息裡的稱呼 (現在沒有寫)。
		labelNoCondition = "沒有 if"
		// labelUnknown 是不在三個允許條件內的 if 在訊息裡的稱呼。
		labelUnknown = "不在三個允許條件內的 if (原文不印出)"
		// labelMustNotWrite 是「不能寫 if」在訊息裡的稱呼 (應該的 if)。
		labelMustNotWrite = "不寫 if"
	)

	cases := []stepProblemCase{
		{"現在 build job 的 12 個步驟全部符合", currentBuildSteps(), ""},
		{"多一個沒有 if 的步驟 (步驟清單長度不固定)", append(currentBuildSteps(), stepView{Name: futureStepName, Run: "echo future"}), ""},
		{"沒有 if 的步驟放在最前面 (順序不固定)", append([]stepView{{Name: futureStepName, Run: "echo future"}}, currentBuildSteps()...), ""},
		{"沒有任何步驟", nil, ""},
		{"沒有名稱而且沒有 if 的步驟", []stepView{{Run: "echo ok"}}, ""},
		{"只有一個映像步驟而且 if 正確", []stepView{{Name: "任意名稱", If: backendSkipStepCondition, Run: "docker build ."}}, ""},

		// 設計文件指定的反例：Validate inputs 與 Extract version and check release tag
		{"Validate inputs 寫 if: steps.version.outputs.skip == 'true'", withCondition(validateStepName, noticeSkippedCondition), wantMessage(validateStepName, labelSkipReport, labelMustNotWrite)},
		{"Extract version and check release tag 寫成通知步驟的條件", withCondition(versionStepName, backendSkipReportCondition), wantMessage(versionStepName, labelSkipReport, labelMustNotWrite)},
		{"Validate inputs 寫成映像步驟的條件", withCondition(validateStepName, backendSkipStepCondition), wantMessage(validateStepName, labelSkipStep, labelMustNotWrite)},
		{"Extract version and check release tag 寫成比對部署內容的條件", withCondition(versionStepName, backendContentCheckCondition), wantMessage(versionStepName, labelContentCheck, labelMustNotWrite)},
		{"Validate inputs 寫了不在清單內的條件", withCondition(validateStepName, "always()"), wantMessage(validateStepName, labelUnknown, labelMustNotWrite)},
		{"Cross-check pyproject version with tomllib 寫成通知步驟的條件 (略過時不比對)", withCondition(crossCheckStepName, backendSkipReportCondition), wantMessage(crossCheckStepName, labelSkipReport, labelMustNotWrite)},
		{"Cross-check pyproject version with tomllib 寫成比對部署內容的條件 (略過時不比對)", withCondition(crossCheckStepName, backendContentCheckCondition), wantMessage(crossCheckStepName, labelContentCheck, labelMustNotWrite)},
		{"第二個步驟有問題時指出位置與名稱", []stepView{{Name: "Checkout code"}, {Name: validateStepName, If: backendSkipReportCondition}}, "第 2 個步驟 (" + validateStepName + ")"},

		// 通知步驟以外的步驟套用通知步驟的條件
		{"Checkout code 套用通知步驟的條件", withCondition("Checkout code", backendSkipReportCondition), wantMessage("Checkout code", labelSkipReport, labelMustNotWrite)},
		{"之後新增的步驟套用通知步驟的條件", append(currentBuildSteps(), stepView{Name: futureStepName, If: backendSkipReportCondition}), wantMessage(futureStepName, labelSkipReport, labelMustNotWrite)},
		{"沒有名稱的步驟寫了 if", []stepView{{Run: "echo ok", If: backendSkipReportCondition}}, wantMessage("未命名", labelSkipReport, labelMustNotWrite)},

		// 三個通知步驟：唯一允許 backendSkipReportCondition
		{"Report skipped release 少了 if", withCondition(backendReportStepName, ""), wantMessage(backendReportStepName, labelNoCondition, labelSkipReport)},
		{"Report skipped release 寫成映像步驟的條件", withCondition(backendReportStepName, backendSkipStepCondition), wantMessage(backendReportStepName, labelSkipStep, labelSkipReport)},
		{"Warn if main's version is unreleased 少了 if", withCondition(backendWarnStepName, ""), wantMessage(backendWarnStepName, labelNoCondition, labelSkipReport)},
		{"Warn if main's version is unreleased 寫成比對部署內容的條件", withCondition(backendWarnStepName, backendContentCheckCondition), wantMessage(backendWarnStepName, labelContentCheck, labelSkipReport)},
		{"Warn if deployed content changed since the release tag 少了 if", withCondition(backendWarnContentStepName, ""), wantMessage(backendWarnContentStepName, labelNoCondition, labelSkipReport)},
		{"Warn if deployed content changed since the release tag 寫了不在清單內的條件", withCondition(backendWarnContentStepName, noticeSkippedCondition+" && always()"), wantMessage(backendWarnContentStepName, labelUnknown, labelSkipReport)},

		// 比對部署內容的步驟：唯一允許 backendContentCheckCondition
		{"Verify deployed content matches main 少了 if", withCondition(backendVerifyContentStepName, ""), wantMessage(backendVerifyContentStepName, labelNoCondition, labelContentCheck)},
		{"Verify deployed content matches main 寫成通知步驟的條件", withCondition(backendVerifyContentStepName, backendSkipReportCondition), wantMessage(backendVerifyContentStepName, labelSkipReport, labelContentCheck)},
		{"Verify deployed content matches main 的條件只差一點", withCondition(backendVerifyContentStepName, backendContentCheckCondition+" || always()"), wantMessage(backendVerifyContentStepName, labelUnknown, labelContentCheck)},

		// 映像步驟：依內容辨認，唯一允許 backendSkipStepCondition
		{"Build Docker image 少了 if", withCondition("Build Docker image", ""), wantMessage("Build Docker image", labelNoCondition, labelSkipStep)},
		{"Save image to a file 只寫沒有略過", withCondition("Save image to a file", backendNotSkippedCondition), wantMessage("Save image to a file", labelUnknown, labelSkipStep)},
		{"Upload image artifact 寫成通知步驟的條件", withCondition("Upload image artifact", backendSkipReportCondition), wantMessage("Upload image artifact", labelSkipReport, labelSkipStep)},
		{"改名的映像步驟 (docker save) 仍要映像步驟的條件", []stepView{{Name: "Package", Run: "docker save image --output image.tar"}}, wantMessage("Package", labelNoCondition, labelSkipStep)},
		{"名稱像通知步驟的映像步驟要映像步驟的條件", []stepView{{Name: backendReportStepName, If: backendSkipReportCondition, Run: "docker build ."}}, wantMessage(backendReportStepName, labelSkipReport, labelSkipStep)},
	}
	for _, c := range cases {
		expectProblem(t, c.name, buildStepConditionProblems(c.steps), c.wantProblem)
	}

	// 每個反例都只有一個步驟有問題：必須剛好回報一個問題，不能多報其他步驟
	for _, c := range cases {
		if c.wantProblem == "" {
			continue
		}
		if problems := buildStepConditionProblems(c.steps); len(problems) != 1 {
			t.Errorf("案例「%s」：只有一個步驟有問題，預期剛好回報一個問題，實際是 %q", c.name, problems)
		}
	}

	// 兩個步驟都有問題時，兩個都要回報
	problems := buildStepConditionProblems(append(withCondition(validateStepName, backendSkipReportCondition), stepView{Name: futureStepName, If: backendSkipReportCondition}))
	if len(problems) != 2 {
		t.Errorf("兩個步驟的 if 都不符時必須回報兩個問題，實際是 %q", problems)
	}

	// 步驟名稱可能含 6 位以上的連續數字 (AWS 帳號 ID)，必須遮蔽；if 的原文也不能出現在訊息裡
	problems = buildStepConditionProblems([]stepView{{Name: "Deploy 123456789012", If: "inputs.account == '987654321098'"}})
	if len(problems) != 1 || strings.Contains(problems[0], "123456789012") || strings.Contains(problems[0], "987654321098") || strings.Contains(problems[0], "inputs.account") {
		t.Errorf("問題訊息不能印出 6 位以上的連續數字，也不能印出 if 的原文，實際的問題是 %q", problems)
	}
}

// spectra-scenario: delivery-pipelines / Do not deploy an outdated commit
//
// TestBackendCDRejectsVersionNotDeclaredOnMain 確認 build 與 deploy 兩個 job 都比對「這次要部署的版號」與「origin/main 目前宣告的版號」，
// 不相等就失敗 (不推送映像、不更新 stack、不建立 tag)：CD run 的排隊順序取決於 Backend CI 跑完的先後而不是 commit 的先後，
// 較舊版號的 commit 可能在較新版號部署完成之後才輪到，沒有這項比對會把正式環境換回舊版。
// 版號檔的路徑與讀取方式來自呼叫端傳入的輸入：
// build 的比對在建置映像之前，讀 main 的版號與讀這次 commit 的版號用同一個函式 (pyproject 以 sed 只讀 [project] 區段的 version，樣式和 deploy 的相同，plain-text 讀第一行；版號步驟本身不執行任何語言環境，build job 唯一的例外是另一個步驟 Cross-check pyproject version with tomllib 的那一個 python3 -I -c，見 TestDeployComponentCrossChecksPyprojectVersion)；
// build 的比對排在 tag 的判斷之後，只在沒有略過 (要部署) 時執行：tag 已存在而且 on_tag_exists 是 skip 時略過，不會部署任何東西，所以不比對
// (這個順序由 TestBackendGoCDComparesVersionWithMain 與 TestBackendGoCDSkipsPublishedVersion 檢查 (Platform CD 由 TestPlatformCDComparesVersionWithMain 與 TestPlatformCDSkipsPublishedVersion 檢查)，三個呼叫端共用同一個版號步驟；fail 模式下 tag 已存在時失敗，由 TestDeployComponentWorkflowFailsWhenReleaseTagExistsInFailMode 檢查)；
// deploy 的比對重新 fetch main，並且排在取得 AWS 憑證之前 (縮小 build 與部署之間 main 又前進的時間窗，失敗時不推送映像也不更新 stack)，
// 而且不執行任何語言環境 (pyproject 以 sed 只讀 [project] 區段，plain-text 讀第一行)。
func TestBackendCDRejectsVersionNotDeclaredOnMain(t *testing.T) {
	_, steps := loadBackendCD(t)

	t.Run("build", func(t *testing.T) {
		guard := mainVersionGuard(t, "build", steps["build"])
		requireVersionMismatchFails(t, "build", guard)

		// 這次 commit 的版號 (VERSION=) 要先取得才能比對
		if assignIndex, compareIndex := commandIndex(guard.Run, "VERSION="), commandIndex(guard.Run, "[", "$VERSION", "!=", "$MAIN_VERSION", "]"); assignIndex < 0 || assignIndex > compareIndex {
			t.Errorf("build job 必須先取得這次 commit 的版號 (VERSION= 位置 %d) 再比對 (比對位置 %d)", assignIndex, compareIndex)
		}
		// 讀 main 版號與讀這次 commit 版號的解析方式相同：兩處都呼叫同一個 read_version 函式
		if reads := findCommands(guard.Run, "read_version"); len(reads) != 2 {
			t.Errorf("build job 的版號步驟必須呼叫 read_version 兩次 (這次 commit 與 main 各一次)，實際有 %d 次", len(reads))
		}
		// 版號步驟不執行語言環境：pyproject 只以 sed 讀 [project] 區段的 version，樣式和 deploy job 的相同 (四份 read_version 統一用 sed)，
		// 這樣版號檔寫成讀不到的格式 (例如單引號) 時，在建置映像之前就會失敗，不會等到 deploy 才發現。
		// build job 唯一執行語言環境的是另一個步驟 Cross-check pyproject version with tomllib 的那一個 python3 -I -c，不在版號步驟裡
		if pythons := findCommands(guard.Run, "python3"); len(pythons) != 0 {
			t.Errorf("build job 的版號步驟不能執行語言環境 (python3)：版號改以 sed 讀取，和 deploy job 相同 (build job 唯一可以執行 python3 的是步驟 %s 的那一個 python3 -I -c)，實際有 %q", pyprojectCrossCheckStepName, pythons)
		}
		buildScript := pyprojectSedScript(guard.Run)
		deployScript := pyprojectSedScript(mainVersionGuard(t, "deploy", steps["deploy"]).Run)
		if buildScript == "" || buildScript != deployScript {
			t.Errorf("build job 的版號步驟必須以 sed 只讀 [project] 區段的 version，樣式和 deploy job 的相同 (%q)，實際是 %q", deployScript, buildScript)
		}

		// 比對必須在建置映像之前；build 失敗時 deploy 不會執行，所以也不會推送映像
		buildStep, ok := findStep(steps["build"], func(step stepView) bool {
			return len(findCommands(step.Run, "docker", "build")) > 0
		})
		if !ok || guard.Index >= buildStep.Index {
			t.Errorf("build job 比對 main 版號的步驟 (第 %d 個) 必須在 docker build 之前", guard.Index+1)
		}
	})

	t.Run("deploy", func(t *testing.T) {
		guard := mainVersionGuard(t, "deploy", steps["deploy"])
		requireVersionMismatchFails(t, "deploy", guard)

		if guard.ID != "version" {
			t.Errorf("deploy job 比對步驟必須有 id: version (讓下一步的內容比對以 steps.version.outputs.main_sha 取得快照)，實際的 id 是 %q", guard.ID)
		}
		if guard.Env["VERSION"] != backendVersionOutput {
			t.Errorf("deploy job 比對步驟的 VERSION 必須取自 build job 的輸出 %s，實際是 %q", backendVersionOutput, guard.Env["VERSION"])
		}
		// main 在 build 之後可能又前進了，所以同一個步驟裡要重新 fetch origin 的 main、記下 MAIN_SHA，再從同一個快照讀版號
		fetches := findCommands(guard.Run, "git", "fetch")
		if len(fetches) != 1 || !slices.Contains(fetches[0], "origin") || !slices.ContainsFunc(fetches[0], func(token string) bool {
			return strings.Contains(token, "refs/heads/main")
		}) {
			t.Errorf("deploy job 比對步驟必須先以 git fetch 重新取得 origin 的 main，實際的 git fetch 指令是 %q", fetches)
		}
		fetchIndex := commandIndex(guard.Run, "git", "fetch")
		snapshotIndex := mainSnapshotRevParseIndex(guard.Run)
		showIndex := commandIndex(guard.Run, "git", "show", backendMainSnapshotVersionRef)
		if fetchIndex < 0 || snapshotIndex < 0 || showIndex < 0 || fetchIndex > snapshotIndex || snapshotIndex > showIndex {
			t.Errorf("deploy job 必須先 git fetch (位置 %d)，以 git rev-parse --verify 記下 MAIN_SHA (位置 %d)，再以 git show %s 讀版號 (位置 %d)", fetchIndex, snapshotIndex, backendMainSnapshotVersionRef, showIndex)
		}
		hasMainSHAOutput := slices.ContainsFunc(findCommands(guard.Run, "echo"), func(command []string) bool {
			return slices.Contains(command, "main_sha=${MAIN_SHA}")
		})
		if !hasMainSHAOutput || !strings.Contains(guard.Run, "GITHUB_OUTPUT") {
			t.Errorf("deploy job 比對步驟必須在通過後把 main_sha=${MAIN_SHA} 寫進 GITHUB_OUTPUT，交給下一步的內容比對")
		}

		// 不執行語言環境：pyproject 只以 sed 讀 [project] 區段的 version，不用 python3 或 tomllib
		if pythons := findCommands(guard.Run, "python3"); len(pythons) != 0 {
			t.Errorf("deploy job 不能執行語言環境 (python3)：版號改以 sed 讀取，實際有 %q", pythons)
		}
		if !slices.ContainsFunc(findCommands(guard.Run, "sed"), func(command []string) bool {
			return slices.ContainsFunc(command, func(token string) bool {
				return strings.Contains(token, `^\[project\]`) && strings.Contains(token, "version")
			})
		}) {
			t.Errorf("deploy job 必須以 sed 只讀 [project] 區段的 version")
		}
		if reads := findCommands(guard.Run, "read_version"); len(reads) != 1 {
			t.Errorf("deploy job 的比對步驟必須呼叫 read_version 讀出 main 的版號，實際有 %d 次", len(reads))
		}

		// 比對必須在取得 AWS 憑證之前：失敗時不推送映像，也不更新任何 stack
		credentials, ok := findStep(steps["deploy"], func(step stepView) bool {
			return strings.HasPrefix(step.Uses, "aws-actions/configure-aws-credentials@")
		})
		if !ok {
			t.Fatalf("deploy job 沒有 aws-actions/configure-aws-credentials，無法確認比對步驟的位置")
		}
		if guard.Index >= credentials.Index {
			t.Errorf("deploy job 比對 main 版號的步驟 (第 %d 個) 必須在取得 AWS 憑證 (第 %d 個步驟) 之前", guard.Index+1, credentials.Index+1)
		}
	})
}

// TestBackendCDDeploySedReadsPyprojectVersion 確認四份 read_version (build 的版號步驟、略過時輸出 warning 的步驟、deploy 的比對步驟，以及 release-component.yml 的 release 比對步驟) 共用的 sed，
// 讀得到 apps/backend/pyproject.toml 的版號。
// 四份都以 sed 只比對 [project] 區段裡 version = "X.Y.Z" (雙引號) 的那一行，不執行任何語言環境 (deploy job 持有 AWS 憑證，不能執行語言環境；build job 唯一的例外是另一個步驟 Cross-check pyproject version with tomllib 的那一個 python3 -I -c，它不在 read_version 裡)；
// 版號如果改成單引號，或在 [project] 裡寫成別的格式，四份都讀不到版號：build job 在建置映像之前就會失敗，不會等到 deploy 才失敗，這個測試先在 CI 擋下來。
// sed 指令稿不是另外抄一份：測試從四個步驟 (versionReaderSteps) 各取出實際的指令稿 (pyprojectSedScript，找 sed 指令中含有 ^\[project\] 的 token)，
// 要求四份相同 (四份 read_version 逐字相同由 TestDeployComponentWorkflowReadVersionIsIdentical 檢查，這裡再從指令稿確認)，
// 再把樣式從 sed 的基本正規表示式轉成 Go 的正規表示式 (deploySedToRegexp)，對呼叫端傳入的版號檔逐行模擬 sed 的範圍與替換 (deploySedVersions)。
// 要求 [project] 範圍內剛好有一行符合 (沒有或多於一行，都讀不到合法的版號)，而且取出的版號是 X.Y.Z 三段版號。
func TestBackendCDDeploySedReadsPyprojectVersion(t *testing.T) {
	_, steps := loadDeployComponentSteps(t)

	// script 是四份 read_version 共用的 sed 指令稿 (含 ^\[project\] 的那個 token)；四個步驟的指令稿必須相同，以第一份來模擬
	script := ""
	for _, reader := range versionReaderSteps(t, steps) {
		got := pyprojectSedScript(reader.step.Run)
		if got == "" {
			t.Fatalf("%s找不到以 sed 讀 [project] 區段的指令", reader.where)
		}
		if script == "" {
			script = got
		} else if got != script {
			t.Errorf("%s的 sed 指令稿 %q 和其他步驟的 %q 不同：四份 read_version 必須以同一個 sed 樣式讀版號", reader.where, got, script)
		}
	}

	inputs := backendCallerInputs(t)
	if inputs["version_format"] != "pyproject" {
		t.Fatalf("Backend CD 呼叫端的 version_format 必須是 pyproject，實際是 %q", inputs["version_format"])
	}
	versionPath, err := contract.RepoPath(inputs["version_file"])
	if err != nil {
		t.Fatalf("找不到 repo 根目錄：%v", err)
	}
	content, err := os.ReadFile(versionPath)
	if err != nil {
		t.Fatalf("讀不到版號檔 %s：%v", inputs["version_file"], err)
	}

	versions, err := deploySedVersions(script, string(content))
	if err != nil {
		t.Fatalf("%v", err)
	}
	if len(versions) != 1 {
		t.Fatalf("四份 read_version 共用的 sed 在 %s 的 [project] 區段必須剛好讀到一行版號，實際讀到 %d 行 (%q)：版號必須以雙引號書寫，寫成 version = \"X.Y.Z\"，否則 build 的版號步驟、deploy 與 release 的比對步驟都會讀不到版號而失敗", inputs["version_file"], len(versions), versions)
	}
	if !backendGoVersionPattern.MatchString(versions[0]) {
		t.Errorf("四份 read_version 共用的 sed 從 %s 讀到的版號必須是 X.Y.Z 三段版號，實際是 %q", inputs["version_file"], versions[0])
	}
}

const (
	// pyprojectCrossCheckStepName 是 build job 裡以 tomllib 再讀一次 Python 後端的版號，和版號步驟 (以 sed 讀) 讀到的版號交叉比對的步驟名稱，
	// 緊接在版號步驟 (Extract version and check release tag) 之後、比對部署內容的步驟 (Verify deployed content matches main) 之前。
	pyprojectCrossCheckStepName = "Cross-check pyproject version with tomllib"
	// pyprojectCrossCheckVersionExpression 是交叉比對步驟取得 sed 讀到的版號的運算式：取自版號步驟 (id 是 version) 輸出的 version。
	pyprojectCrossCheckVersionExpression = "${{ steps.version.outputs.version }}"
	// pyprojectCrossCheckFormat 是交叉比對步驟唯一會比對的版號檔讀取方式 (呼叫端的輸入 version_format 的值)：其他格式 (例如 plain-text) 印一行說明後成功結束。
	pyprojectCrossCheckFormat = "pyproject"
)

// pyprojectCrossCheckEnv 是交叉比對步驟自己宣告的 env：鍵是環境變數名稱，值是 workflow 裡的運算式。
// 行為測試 (version_cross_check_behavior_test.go) 給步驟的環境變數鍵必須和這裡剛好相同，步驟新增環境變數時兩邊會一起失敗。
var pyprojectCrossCheckEnv = map[string]string{
	// VERSION_FILE 是版號檔的路徑：取自呼叫端的輸入 version_file，和版號步驟用的值相同。
	"VERSION_FILE": backendVersionFileExpression,
	// VERSION_FORMAT 是版號檔的讀取方式：取自呼叫端的輸入 version_format，是 pyproject 才比對。
	"VERSION_FORMAT": backendVersionFormatExpression,
	// SED_VERSION 是版號步驟用 sed 讀到的版號 (已確認是 X.Y.Z 三段版號)，tomllib 讀到的值要和它比對。
	"SED_VERSION": pyprojectCrossCheckVersionExpression,
}

// spectra-scenario: delivery-pipelines / Refuse a backend version that cannot be read consistently
// TestDeployComponentCrossChecksPyprojectVersion 確認 build job 的 Cross-check pyproject version with tomllib 步驟 (以 Python 內建的 tomllib 再讀一次版號，和版號步驟用 sed 讀到的版號比對)：
//   - 位置緊接在版號步驟 (Extract version and check release tag) 之後，在比對部署內容的步驟 (Verify deployed content matches main) 之前，
//     而且 deploy 與 release 只在 build 成功之後才執行，所以它失敗時不建置映像、不更新 stack、不建立 tag 與 Release
//     (比對部署內容的步驟緊接在它之後，由 TestDeployComponentWorkflowContentChecksPlacement 檢查)；
//   - 是沒有 if、沒有 continue-on-error 的 run 步驟，每次都執行 (略過時也要比對：版號讀錯時，略過的判斷也可能是錯的)，
//     env 剛好是 pyprojectCrossCheckEnv (版號檔與讀取方式取自呼叫端的輸入，sed 讀到的版號取自版號步驟的輸出)；
//   - 只在版號檔的讀取方式是 pyproject 時才執行比對，其他格式在 python3 之前成功結束；
//   - 整個腳本只有一個 python3 -I -c (-I 讓 Python 不從工作目錄載入模組，直接執行引號裡的一小段程式文字，不執行 repo 裡的檔案)，沒有其他 python 呼叫，
//     也沒有套件管理工具與其他語言環境、shell 腳本的呼叫；程式文字裡沒有 $ (不把任何值拼進程式文字)，版號檔的路徑以命令列參數 $VERSION_FILE 傳入；
//   - 腳本裡不展開任何 ${{ }} 運算式，兩個值不同或讀不到時輸出 ::error:: 並 exit 1，沒有 || true 之類的放行寫法。
//
// 腳本實際比對的結果 (相同通過、sed 誤讀時失敗並列出檔名與兩個版號、工作目錄的 tomllib.py 不被載入、其他格式不比對) 由 version_cross_check_behavior_test.go 執行腳本檢查。
func TestDeployComponentCrossChecksPyprojectVersion(t *testing.T) {
	_, steps := loadBackendCD(t)
	build := steps["build"]
	version := mustStepByID(t, build, "build", "version")
	cross := mustStepByName(t, build, "build", pyprojectCrossCheckStepName)
	verify := mustStepByName(t, build, "build", backendVerifyContentStepName)

	if cross.Index != version.Index+1 {
		t.Errorf("%s (第 %d 個步驟) 必須緊接在版號步驟 (第 %d 個步驟) 之後", pyprojectCrossCheckStepName, cross.Index+1, version.Index+1)
	}
	if cross.Index >= verify.Index {
		t.Errorf("%s (第 %d 個步驟) 必須在 %s (第 %d 個步驟) 之前：版號讀錯時不能再比對部署內容、建置映像", pyprojectCrossCheckStepName, cross.Index+1, backendVerifyContentStepName, verify.Index+1)
	}
	if cross.Uses != "" || cross.Run == "" {
		t.Fatalf("步驟 %q 必須是 run 步驟，不能呼叫 action (uses：%q)", cross.Name, cross.Uses)
	}
	if cross.If != "" {
		t.Errorf("步驟 %q 不能有 if (略過時也要比對：版號讀錯時，略過的判斷也可能是錯的)，實際有 if (原文不印出)", cross.Name)
	}
	if cross.ContinueOnError != "" {
		t.Errorf("步驟 %q 不能設 continue-on-error (%s)：兩個值不同時 job 必須失敗", cross.Name, cross.ContinueOnError)
	}
	if !maps.Equal(cross.Env, pyprojectCrossCheckEnv) {
		t.Errorf("步驟 %q 的 env 必須剛好是 %v (版號檔與讀取方式取自呼叫端的輸入，sed 讀到的版號取自版號步驟的輸出)，實際是 %v", cross.Name, pyprojectCrossCheckEnv, cross.Env)
	}
	if strings.Contains(cross.Run, "${{") {
		t.Errorf("步驟 %q 的 run 不能展開 ${{ }} 運算式 (值一律以 env 傳入，不讓運算式的內容變成腳本的一部分)", cross.Name)
	}
	if commandIndex(cross.Run, "set", "-euo", "pipefail") != 0 {
		t.Errorf("步驟 %q 的第一個指令必須是 set -euo pipefail：python3 失敗時整個步驟就失敗", cross.Name)
	}

	// 其他格式在 python3 之前成功結束：先比對讀取方式不是 pyproject，再 exit 0，後面才執行 python3
	pythonIndex := commandIndex(cross.Run, "python3")
	formatIndex := commandIndex(cross.Run, "[", "$VERSION_FORMAT", "!=", pyprojectCrossCheckFormat, "]")
	if formatIndex < 0 || formatIndex > pythonIndex {
		t.Errorf("步驟 %q 必須先確認版號檔的讀取方式是 %s (位置 %d)，才執行 python3 (位置 %d)：其他格式沒有 TOML 可以讀", cross.Name, pyprojectCrossCheckFormat, formatIndex, pythonIndex)
	}
	if exitIndex := commandIndexAfter(cross.Run, formatIndex, "exit", "0"); formatIndex < 0 || exitIndex < 0 || exitIndex > pythonIndex {
		t.Errorf("步驟 %q 在讀取方式不是 %s 時必須 exit 0 (位置 %d)，而且在 python3 (位置 %d) 之前結束", cross.Name, pyprojectCrossCheckFormat, exitIndex, pythonIndex)
	}

	// 只有一個 python3 -I -c，沒有其他 python 呼叫：任何指令的任何一個 token，只要開頭的詞是 python (含帶路徑的 /usr/bin/python3、接在 env 或 bash -c 後面的寫法)，
	// 就算一次 python 呼叫；訊息 (echo 的引號內容) 開頭的詞是 ::error::，不會被算進去
	var pythonCalls [][]string
	for _, command := range shellCommands(cross.Run) {
		for _, token := range command {
			if fields := strings.Fields(token); len(fields) > 0 && strings.HasPrefix(programName(fields[0]), "python") {
				pythonCalls = append(pythonCalls, command)
				break
			}
		}
		for _, token := range command {
			if strings.Contains(token, "PYTHON") {
				t.Errorf("步驟 %q 不能設定 PYTHON* 環境變數 (例如 PYTHONPATH 會改變 Python 載入模組的位置)，實際的指令是 %s", cross.Name, redactCommand(command))
			}
		}
		// python3 以外的套件管理工具、語言環境與 shell 腳本都不能出現：這個步驟不安裝套件，也不執行 repo 裡的檔案
		if program := programName(command[0]); program != "python3" && slices.Contains(backendPackageAndScriptTools, program) {
			t.Errorf("步驟 %q 不能執行 %s：這個步驟不安裝任何套件，也不執行 repo 裡的檔案，唯一的例外是 python3 -I -c，實際的指令是 %s", cross.Name, program, redactCommand(command))
		}
	}
	if len(pythonCalls) != 1 {
		t.Fatalf("步驟 %q 必須剛好有一個 python3 -I -c (沒有其他 python 呼叫)，實際有 %d 個 python 呼叫：%s", cross.Name, len(pythonCalls), redactCommands(pythonCalls))
	}
	call := pythonCalls[0]
	if len(call) < 5 || !slices.Equal(call[:3], []string{"python3", "-I", "-c"}) {
		t.Fatalf("步驟 %q 唯一的 python 呼叫必須是 python3 -I -c <程式文字> $VERSION_FILE (-I 讓 Python 不從工作目錄與使用者目錄載入模組，tomllib.py 這類檔案不會被執行)，實際是 %s", cross.Name, redactCommand(call))
	}
	if !strings.Contains(call[3], "tomllib") {
		t.Errorf("步驟 %q 的程式文字必須以 tomllib 讀版號檔，實際的程式文字是 %q", cross.Name, redactDigits(call[3]))
	}
	if strings.Contains(call[3], "$") {
		t.Errorf("步驟 %q 的程式文字不能含有 $ (不把任何值拼進程式文字，版號檔的路徑以命令列參數傳入)，實際的程式文字是 %q", cross.Name, redactDigits(call[3]))
	}
	if !slices.Equal(call[4:], []string{"$VERSION_FILE"}) {
		t.Errorf("步驟 %q 的 python3 只能收到一個命令列參數 $VERSION_FILE (版號檔的路徑)，實際的參數是 %q", cross.Name, redactAll(call[4:]))
	}

	// 兩個值不同或讀不到時失敗：比對 sed 與 tomllib 的版號，輸出 ::error::，exit 1，沒有放行的寫法
	if commandIndex(cross.Run, "[", "$SED_VERSION", "!=", "$TOMLLIB_VERSION", "]") < 0 {
		t.Errorf("步驟 %q 必須比對 sed 讀到的版號 ($SED_VERSION) 與 tomllib 讀到的版號 ($TOMLLIB_VERSION)", cross.Name)
	}
	if !strings.Contains(cross.Run, "::error::") {
		t.Errorf("步驟 %q 在兩個值不同或 tomllib 讀不到時必須輸出 ::error::", cross.Name)
	}
	if commandIndex(cross.Run, "exit", "1") < 0 {
		t.Errorf("步驟 %q 在兩個值不同或 tomllib 讀不到時必須 exit 1", cross.Name)
	}
	if commandIndex(cross.Run, "true") >= 0 || commandIndex(cross.Run, ":") >= 0 {
		t.Errorf("步驟 %q 不能以 || true 之類的寫法放行", cross.Name)
	}
}

// versionReaderStep 是 reusable workflow 裡定義 read_version 的一個步驟。
type versionReaderStep struct {
	// where 是步驟的位置說明 (哪個 job 的哪個步驟)，只用在失敗訊息。
	where string
	// step 是定義 read_version 的步驟。
	step stepView
}

// versionReaderSteps 回傳各自定義一份 read_version 的四個步驟，順序固定：
// deploy-component.yml 的 build job 的版號步驟 (Extract version and check release tag)、build job 略過時輸出 warning 的步驟 (Warn if main's version is unreleased)、
// deploy job 的比對步驟 (Verify version is still declared on main)，以及 release-component.yml 的 release job 建立 tag 前的比對步驟 (Verify deployed content still matches main before release)。
// 前三個取自傳入的 steps (deploy-component.yml 的 build 與 deploy 兩個 job 的步驟)，第四個另外從 release-component.yml 載入，所以四份分在兩個檔案。
// GitHub Actions 的步驟之間不能共用 shell 函式 (跨檔案的 reusable workflow 更不行)，所以四個步驟各留一份，四份必須逐字相同 (見 TestDeployComponentWorkflowReadVersionIsIdentical)。
func versionReaderSteps(t *testing.T, steps map[string][]stepView) []versionReaderStep {
	t.Helper()
	_, releaseSteps := loadReleaseComponent(t)
	return []versionReaderStep{
		{"build job 的版號步驟", mustStepByID(t, steps["build"], "build", "version")},
		{"build job 的 " + backendWarnStepName + " 步驟", mustStepByName(t, steps["build"], "build", backendWarnStepName)},
		{"deploy job 的比對步驟", mainVersionGuard(t, "deploy", steps["deploy"])},
		{releaseComponentFile + " 的 " + backendVerifyContentBeforeReleaseStepName + " 步驟", mustStepByName(t, releaseSteps, releaseComponentJob, backendVerifyContentBeforeReleaseStepName)},
	}
}

// pyprojectSedScript 回傳 run 裡以 sed 讀 [project] 區段的指令稿 (sed 指令中含有 ^\[project\] 的那個 token)，找不到時回傳空字串。
func pyprojectSedScript(run string) string {
	for _, command := range findCommands(run, "sed") {
		for _, token := range command {
			if strings.Contains(token, `^\[project\]`) {
				return token
			}
		}
	}
	return ""
}

// TestDeployComponentWorkflowReadVersionIsIdentical 確認四份 read_version 逐字相同 (跨檔案比對)：
// deploy-component.yml 的 build 的版號步驟 (Extract version and check release tag)、略過時輸出 warning 的步驟、deploy 的比對步驟 (Verify version is still declared on main)，
// 以及 release-component.yml 的 release 建立 tag 前的比對步驟 (Verify deployed content still matches main before release) 各定義一份。
// GitHub Actions 的步驟之間不能共用 shell 函式 (抽成腳本檔或本機 action 會從被部署的 commit 讀程式；放進環境變數再 eval，
// actionlint、shellcheck 與這裡的測試都看不到函式內容)，所以保留四份，由這個測試綁住：
// 從 read_version() { 到結尾的 }，連裡面的註解都逐字相同；
// 四份 read_version 都不執行語言環境 (沒有 python3 或 tomllib)，只以 sed 讀版號，所以版號檔寫成讀不到的格式 (例如單引號) 時，在建置映像之前就會失敗；
// build job 唯一執行語言環境的是另一個步驟 Cross-check pyproject version with tomllib 的那一個 python3 -I -c，它不在 read_version 裡；
// 四個步驟的 VERSION_FORMAT 都取自呼叫端的輸入 (函式依它決定怎麼讀)。
// sed 的樣式讀不讀得到實際的 pyproject 版號，由 TestBackendCDDeploySedReadsPyprojectVersion 檢查。
func TestDeployComponentWorkflowReadVersionIsIdentical(t *testing.T) {
	_, steps := loadDeployComponentSteps(t)

	// want 是第一份找到的定義全文，後面的定義都和它比對；haveWant 表示已經有了可以比對的定義
	want, haveWant := "", false
	for _, reader := range versionReaderSteps(t, steps) {
		if got := reader.step.Env["VERSION_FORMAT"]; got != "${{ inputs.version_format }}" {
			t.Errorf("%s的 VERSION_FORMAT 必須取自輸入 version_format (read_version 依它決定怎麼讀)，實際是 %q", reader.where, got)
		}
		definition, found := readVersionDefinition(reader.step.Run)
		if !found {
			t.Errorf("%s找不到 read_version 函式的定義 (從 read_version() { 到單獨一行的 })", reader.where)
			continue
		}
		if strings.Contains(definition, "python3") || strings.Contains(definition, "tomllib") {
			t.Errorf("%s的 read_version 不能執行語言環境 (python3、tomllib)：四份都只以 sed 讀版號 (build job 唯一執行語言環境的是另一個步驟 %s 的那一個 python3 -I -c，不在 read_version 裡)，實際的定義是 %q", reader.where, pyprojectCrossCheckStepName, definition)
		}
		if !haveWant {
			want, haveWant = definition, true
		} else if definition != want {
			t.Errorf("%s的 read_version 和其他步驟的不同：四份必須逐字相同 (連註解也一樣)\n實際：\n%s\n其他步驟：\n%s", reader.where, definition, want)
		}
	}
}

// readVersionPackageJSONInputPath 是 package.json 內容在暫存工作目錄裡的檔案路徑 (從工作目錄起算)，read_version 以輸入重新導向讀它。
const readVersionPackageJSONInputPath = "read-version-input/package.json"

// readVersionPackageJSONCase 是 read_version 以 package-json 讀取時的一組 package.json 內容。
type readVersionPackageJSONCase struct {
	// name 是子測試名稱，說明這份 package.json 的 version 是哪一種寫法。
	name string
	// content 是要餵給 read_version 的 package.json 內容，從標準輸入進去。
	content string
	// wantVersion 是讀出的值必須剛好是的版號，只有頂層的三段版號那一種有值；空字串代表這種寫法讀不到合法的版號，只檢查讀出的值不是 X.Y.Z 三段。
	wantVersion string
}

// readVersionPackageJSONCases 是 spec 範例表「Reading the web version」的四種 package.json，內容接近真實的 apps/web/package.json。
// 只有頂層的 "version": "1.8.2", 讀得到 1.8.2；其餘三種 (兩段版號、只在巢狀物件裡、沒有 version) 讀不到，或讀出的值不是三段版號。
var readVersionPackageJSONCases = []readVersionPackageJSONCase{
	{
		name:        "頂層的 version 是三段版號 (讀得到 1.8.2)",
		content:     readVersionPackageJSONFixture("  \"version\": \"1.8.2\",\n", ""),
		wantVersion: "1.8.2",
	},
	{
		name:    "頂層的 version 只有兩段 (1.8)",
		content: readVersionPackageJSONFixture("  \"version\": \"1.8\",\n", ""),
	},
	{
		name:    "version 只出現在巢狀物件裡 (沒有頂層的 version)",
		content: readVersionPackageJSONFixture("", ",\n  \"config\": {\n    \"port\": \"5173\",\n    \"version\": \"1.8.2\"\n  }"),
	},
	{
		name:    "沒有 version 欄位",
		content: readVersionPackageJSONFixture("", ""),
	},
}

// readVersionPackageJSONFixture 組出接近真實 apps/web/package.json 的內容：兩個空白縮排，有 name、scripts，還有巢狀的 dependencies 與 devDependencies。
// topLevel 是頂層的 version 那一行 (含結尾的逗號與換行)，空字串代表沒有頂層的 version；trailing 接在 devDependencies 後面 (開頭要有逗號)，
// 用來放縮排更深的巢狀物件，空字串代表沒有。兩者都放在合法的 JSON 位置，所以組出來的內容仍是合法的 JSON，各案例只有 version 的寫法不同。
func readVersionPackageJSONFixture(topLevel, trailing string) string {
	return `{
  "name": "web",
  "private": true,
` + topLevel + `  "type": "module",
  "scripts": {
    "dev": "vite",
    "build": "tsc -b && vite build",
    "test": "vitest run"
  },
  "dependencies": {
    "react": "^19.2.0",
    "react-dom": "^19.2.0"
  },
  "devDependencies": {
    "typescript": "~5.9.3",
    "vite": "^7.1.0"
  }` + trailing + `
}
`
}

// readVersionPackageJSONDefinition 取出步驟裡 read_version 的定義 (從 read_version() { 到單獨一行的 })，找不到時讓測試立刻失敗，不能略過。
func readVersionPackageJSONDefinition(t *testing.T, reader versionReaderStep) string {
	t.Helper()
	definition, found := readVersionDefinition(reader.step.Run)
	if !found {
		t.Fatalf("%s找不到 read_version 函式的定義 (從 read_version() { 到單獨一行的 })，無法用它讀 package.json 的版號", reader.where)
	}
	return definition
}

// readVersionPackageJSONRun 在 bash 裡執行 read_version 的定義：VERSION_FORMAT 設成 package-json，content 先寫進暫存工作目錄的檔案，
// 再以輸入重新導向 (read_version < 檔案) 餵給 read_version，回傳結束碼與標準輸出。
// content 只會是檔案內容、不會拼進腳本，所以不論 package.json 裡寫了什麼 (例如 repo 實際的 apps/web/package.json)，都不會被 bash 當成指令。
// 這裡借用 runValidateInputsWithOutput 只是因為它會在暫存目錄裡建立檔案、以 bash 執行腳本、收集結束碼與輸出，和驗證輸入無關。
func readVersionPackageJSONRun(t *testing.T, bash, definition, content string) scriptResult {
	t.Helper()
	script := definition + "\nread_version < " + readVersionPackageJSONInputPath + "\n"
	result, _ := runValidateInputsWithOutput(t, bash, script, map[string]string{"VERSION_FORMAT": "package-json"}, map[string]string{readVersionPackageJSONInputPath: content})
	return result
}

// spectra-scenario: delivery-pipelines / Refuse a web version that cannot be read consistently / Reading the web version
// TestReadVersionPackageJSONReadsOnlyTopLevelVersion 實際執行四份 read_version (VERSION_FORMAT 是 package-json，package.json 從標準輸入餵入)，
// 確認只有頂層、縮排兩個空白的 "version" 讀得到版號：頂層的 "version": "1.8.2" 必須讀出剛好一行 1.8.2；
// 其餘三種 (兩段版號、只在巢狀物件裡、沒有 version) 讀出的值都不能是 X.Y.Z 三段，呼叫端的三段版號檢查就會在建置之前失敗。
// 腳本不寫死在測試裡：從每個步驟取出 read_version 的定義逐一執行，所以 sed 的樣式改了，這裡也會跟著檢查。每份 read_version 各一個子測試。
// 讀不到版號時結束碼仍必須是 0：讀不到是交給呼叫端報錯的，不能讓 read_version 本身中斷步驟，錯誤訊息才會是三段版號檢查那一句。
func TestReadVersionPackageJSONReadsOnlyTopLevelVersion(t *testing.T) {
	tools := requireScriptTools(t)
	_, steps := loadDeployComponentSteps(t)
	for _, reader := range versionReaderSteps(t, steps) {
		t.Run(reader.where, func(t *testing.T) {
			definition := readVersionPackageJSONDefinition(t, reader)
			for _, c := range readVersionPackageJSONCases {
				t.Run(c.name, func(t *testing.T) {
					result := readVersionPackageJSONRun(t, tools.bash, definition, c.content)
					if result.ExitCode != 0 {
						t.Fatalf("%s：read_version 必須以結束碼 0 結束，實際結束碼是 %d", c.name, result.ExitCode)
					}
					got := strings.Join(result.Stdout, "\n")
					if c.wantVersion != "" {
						if len(result.Stdout) != 1 || result.Stdout[0] != c.wantVersion {
							t.Errorf("%s：讀到的版號必須剛好是一行 %s，實際讀到 %q", c.name, c.wantVersion, got)
						}
						return
					}
					if backendGoVersionPattern.MatchString(got) {
						t.Errorf("%s：這種寫法讀不到合法的版號，讀出的值不能是 X.Y.Z 三段版號，實際讀到 %q", c.name, got)
					}
				})
			}
		})
	}
}

// spectra-scenario: delivery-pipelines / Refuse a web version that cannot be read consistently / Reading the web version
// TestReadVersionPackageJSONReadsRepoWebVersion 用 repo 實際的 apps/web/package.json 執行四份 read_version，確認每一份都讀得到剛好一行 X.Y.Z 三段版號。
// 版號之後會變，所以不寫死數字，只檢查格式；上面的範例表檢查寫法的邊界，這裡確認真正的版號檔確實讀得出來。
func TestReadVersionPackageJSONReadsRepoWebVersion(t *testing.T) {
	tools := requireScriptTools(t)
	_, steps := loadDeployComponentSteps(t)
	path, err := contract.RepoPath(webCDVersionFile)
	if err != nil {
		t.Fatalf("找不到 repo 根目錄：%v", err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("讀不到網頁的版號檔 %s：%v", webCDVersionFile, err)
	}
	for _, reader := range versionReaderSteps(t, steps) {
		t.Run(reader.where, func(t *testing.T) {
			definition := readVersionPackageJSONDefinition(t, reader)
			result := readVersionPackageJSONRun(t, tools.bash, definition, string(content))
			if result.ExitCode != 0 {
				t.Fatalf("%s：read_version 必須以結束碼 0 結束，實際結束碼是 %d", reader.where, result.ExitCode)
			}
			if len(result.Stdout) != 1 || !backendGoVersionPattern.MatchString(result.Stdout[0]) {
				t.Errorf("%s：讀 %s 必須剛好得到一行 X.Y.Z 三段版號，實際讀到 %q", reader.where, webCDVersionFile, strings.Join(result.Stdout, "\n"))
			}
		})
	}
}

// spectra-scenario: delivery-pipelines / Warn after a skipped run replaces a waiting deployment
// spectra-scenario: delivery-pipelines / Stay quiet when the version on main is released
// TestDeployComponentWorkflowWarnsWhenMainVersionUnreleased 確認 build job 在略過時會檢查 main 宣告的版號有沒有 tag，沒有就輸出 warning：
//   - 獨立的步驟 Warn if main's version is unreleased，排在 Report skipped release 之後、建置映像的步驟之前，
//     if 和 Report skipped release 相同 (只在版號已發布而略過時執行)；env 只有 VERSION_FILE、VERSION_FORMAT、TAG_PREFIX，都取自呼叫端的輸入；
//   - 讀的是 origin/main 的同一個版號檔 (git show origin/main:${VERSION_FILE})，以 read_version 讀出，而且要是 X.Y.Z 三段版號；
//   - 比對的是完整的 tag：前綴加 main 的版號 (MAIN_TAG)，以 refs/tags/${MAIN_TAG} 檢查是否存在；
//   - 只有兩種 warning：main 的版號沒有 tag 時，寫出 main 的版號、缺少的 tag 名稱，並請讀的人先等 main 最新 commit 的 CI 與執行中、等待中的 CD run 跑完，
//     再重跑被取消或失敗的 run；讀不到合法版號時，寫出版號檔路徑與「無法確認」；
//   - main 的版號已有 tag 時什麼都不輸出：沒有 tag 的 warning 在「tag 不存在」的區塊裡，整個步驟沒有其他的 echo。
//
// 步驟「結論一律成功」由 TestDeployComponentWorkflowWarnStepNeverFails 檢查；這個看守測試只讀腳本的文字，實際執行腳本的結果 (範例 Main declares 2.0.3 after backend-v2.0.2、已有 tag、讀不到版號) 由 skip_steps_behavior_test.go 的 TestSkipStepWarn* 在臨時 git repo 執行檢查。
func TestDeployComponentWorkflowWarnsWhenMainVersionUnreleased(t *testing.T) {
	_, steps := loadBackendCD(t)
	report := mustStepByName(t, steps["build"], "build", backendReportStepName)
	warn := mustStepByName(t, steps["build"], "build", backendWarnStepName)

	// 位置與條件：Report skipped release 之後，建置、儲存、上傳映像的步驟之前；if 和 Report skipped release 相同
	if warn.Index <= report.Index {
		t.Errorf("%s (第 %d 個步驟) 必須排在 Report skipped release (第 %d 個步驟) 之後", backendWarnStepName, warn.Index+1, report.Index+1)
	}
	for _, step := range steps["build"] {
		isImageStep := len(findCommands(step.Run, "docker", "build")) > 0 ||
			len(findCommands(step.Run, "docker", "save")) > 0 ||
			strings.HasPrefix(step.Uses, "actions/upload-artifact@")
		if isImageStep && warn.Index >= step.Index {
			t.Errorf("%s (第 %d 個步驟) 必須排在映像步驟 %q (第 %d 個步驟) 之前", backendWarnStepName, warn.Index+1, step.Name, step.Index+1)
		}
	}
	if warn.If != backendSkipReportCondition {
		t.Errorf("%s 的 if 必須是 %q (只在版號已發布而略過時執行)，實際是 %q", backendWarnStepName, backendSkipReportCondition, warn.If)
	}
	if warn.Uses != "" || warn.Run == "" {
		t.Fatalf("%s 必須是一個 run 步驟，不能呼叫 action (uses：%q)", backendWarnStepName, warn.Uses)
	}
	wantEnv := map[string]string{
		"VERSION_FILE":   "${{ inputs.version_file }}",
		"VERSION_FORMAT": "${{ inputs.version_format }}",
		"TAG_PREFIX":     "${{ inputs.tag_prefix }}",
	}
	if !maps.Equal(warn.Env, wantEnv) {
		t.Errorf("%s 的 env 必須剛好是 %v (版號檔與 tag 前綴都取自呼叫端的輸入)，實際是 %v", backendWarnStepName, wantEnv, warn.Env)
	}

	// 讀的是 origin/main 的同一個版號檔，版號以 read_version 讀出，tag 以 git rev-parse 檢查
	if shows := findCommands(warn.Run, "git", "show"); len(shows) != 1 || !slices.Equal(shows[0], []string{"git", "show", backendMainVersionRef}) {
		t.Errorf("%s 必須剛好有一個 git show %s 讀出 main 宣告的版號，實際的 git show 指令是 %q", backendWarnStepName, backendMainVersionRef, shows)
	}
	if reads := findCommands(warn.Run, "read_version"); len(reads) != 1 {
		t.Errorf("%s 必須剛好呼叫一次 read_version 讀出 main 的版號，實際有 %d 次", backendWarnStepName, len(reads))
	}
	if checks := findCommands(warn.Run, "git", "rev-parse"); len(checks) != 1 {
		t.Errorf("%s 必須剛好有一個 git rev-parse 檢查 tag 是否存在，實際有 %d 個", backendWarnStepName, len(checks))
	}

	// 流程：main 的版號讀得到而且是三段版號才檢查 tag，否則走 else 輸出「無法確認」；兩個 if 的寫法固定，讓下面的分支判斷有依據
	// mainVersionHeader 是讀取 main 的版號、確認是三段版號的 if 開頭。
	const mainVersionHeader = `if MAIN_VERSION=$(git show "origin/main:${VERSION_FILE}" | read_version) && [[ "$MAIN_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then`
	// missingTagHeader 是確認 main 的版號還沒有 tag 的 if 開頭。
	const missingTagHeader = `if ! git rev-parse --verify --quiet "refs/tags/${MAIN_TAG}" >/dev/null; then`
	versionBlock, outside, found := shellIfBlock(warn.Run, mainVersionHeader)
	if !found {
		t.Fatalf("%s 必須有 %s 的區塊：讀得到而且是三段版號才檢查 tag", backendWarnStepName, mainVersionHeader)
	}
	if echoes := findCommands(strings.Join(outside, "\n"), "echo"); len(echoes) != 0 {
		t.Errorf("%s 在讀版號的區塊之外不能有任何輸出，實際有 %q", backendWarnStepName, echoes)
	}
	// elseAt 是區塊裡 else 那一行的位置：then 的部分在它之前 (版號讀得到)，else 的部分在它之後 (讀不到合法版號)
	elseAt := -1
	for i, line := range versionBlock {
		if strings.TrimSpace(line) == "else" {
			if elseAt >= 0 {
				t.Fatalf("%s 讀版號的區塊只能有一個 else (讀不到合法版號的分支)，沒有 tag 的檢查不能再有 else：有 tag 時不能輸出任何東西", backendWarnStepName)
			}
			elseAt = i
		}
	}
	if elseAt < 0 {
		t.Fatalf("%s 讀版號的區塊必須有 else 分支，讀不到合法版號時輸出「無法確認」的 warning", backendWarnStepName)
	}
	thenPart, elsePart := strings.Join(versionBlock[:elseAt], "\n"), strings.Join(versionBlock[elseAt+1:], "\n")

	// 版號讀得到：tag 名稱是前綴加版號，檢查的是完整的 tag；tag 不存在才輸出 warning，tag 存在時這個分支沒有任何輸出
	if got, _ := shellAssignmentValue(thenPart, "MAIN_TAG"); got != "${TAG_PREFIX}${MAIN_VERSION}" {
		t.Errorf("%s 的 MAIN_TAG 必須是前綴加 main 的版號 ${TAG_PREFIX}${MAIN_VERSION} (和版號步驟組 tag 名稱的方式相同)，實際是 %q", backendWarnStepName, got)
	}
	missingBlock, _, found := shellIfBlock(thenPart, missingTagHeader)
	if !found {
		t.Fatalf("%s 必須有 %s 的區塊：tag 不存在才輸出 warning", backendWarnStepName, missingTagHeader)
	}
	missingEchoes := findCommands(strings.Join(missingBlock, "\n"), "echo")
	if thenEchoes := findCommands(thenPart, "echo"); len(missingEchoes) != 1 || len(thenEchoes) != 1 {
		t.Errorf("main 的版號已有 tag 時不能有任何輸出：版號讀得到的分支只能有「tag 不存在」區塊裡的一個 echo (區塊裡有 %d 個，整個分支有 %d 個)", len(missingEchoes), len(thenEchoes))
	}
	if len(missingEchoes) == 1 {
		message := warningMessage(missingEchoes[0])
		if message == "" {
			t.Errorf("tag 不存在時必須以 echo \"::warning::...\" 輸出一行 warning，實際的指令是 %q", missingEchoes[0])
		}
		// 寫出 main 宣告的版號與缺少的 tag，並請讀的人先排除 CI 還在執行與等待中的 CD run，再重跑被取消或失敗的 run
		for _, phrase := range []string{"${MAIN_VERSION}", "${MAIN_TAG}", "CI 還在執行", "等待中的 CD run", "等它們跑完", "取消或失敗", "重跑"} {
			if !strings.Contains(message, phrase) {
				t.Errorf("main 的版號沒有 tag 的 warning 必須包含 %q，實際是 %q", phrase, message)
			}
		}
	}

	// 讀不到合法版號：只輸出一行 warning，寫出版號檔路徑與「無法確認」
	elseEchoes := findCommands(elsePart, "echo")
	if len(elseEchoes) != 1 {
		t.Fatalf("讀不到合法版號的分支必須剛好有一個 echo 輸出 warning，實際有 %d 個", len(elseEchoes))
	}
	message := warningMessage(elseEchoes[0])
	if message == "" {
		t.Errorf("讀不到合法版號時必須以 echo \"::warning::...\" 輸出一行 warning，實際的指令是 %q", elseEchoes[0])
	}
	for _, phrase := range []string{"${VERSION_FILE}", "無法確認"} {
		if !strings.Contains(message, phrase) {
			t.Errorf("讀不到合法版號的 warning 必須包含 %q，實際是 %q", phrase, message)
		}
	}
}

// warningMessage 回傳 echo 指令輸出的 warning 全文 (以 ::warning:: 開頭的那個 token)；
// 指令不是「echo 加上一個 ::warning:: 開頭的訊息」時回傳空字串。
func warningMessage(command []string) string {
	if len(command) != 2 || command[0] != "echo" || !strings.HasPrefix(command[1], "::warning::") {
		return ""
	}
	return command[1]
}

// spectra-scenario: delivery-pipelines / Warn after a skipped run replaces a waiting deployment
// spectra-scenario: delivery-pipelines / Stay quiet when the version on main is released
// TestDeployComponentWorkflowWarnStepNeverFails 確認 Warn if main's version is unreleased 步驟的結論一律是成功：
// 略過照常成功，不論 main 的版號有沒有 tag、讀不讀得到，這個步驟都只輸出 warning，不會讓 build job 失敗而變成紅色結果。做法是：
//   - 不設 continue-on-error (build job 的看守測試禁止任何步驟設它)，沒有 exit 指令，開頭是 set -euo pipefail (git show 失敗時整條管線失敗，走到 else 的分支)；
//   - 會失敗的指令 (git show、git rev-parse，以及 read_version 的呼叫) 只寫在 if 的條件裡 (見 failingCommandsOutsideIf)：
//     條件裡的指令失敗時 bash 不會因為 set -e 中止步驟，只是走到 else，所以步驟一定以 0 結束。
func TestDeployComponentWorkflowWarnStepNeverFails(t *testing.T) {
	_, steps := loadBackendCD(t)
	warn := mustStepByName(t, steps["build"], "build", backendWarnStepName)

	if warn.ContinueOnError != "" {
		t.Errorf("%s 不能設 continue-on-error (%s)：結論一律成功是靠指令只寫在 if 的條件裡，不是靠它", backendWarnStepName, warn.ContinueOnError)
	}
	if exits := findCommands(warn.Run, "exit"); len(exits) != 0 {
		t.Errorf("%s 不能有 exit 指令 (結論一律成功)，實際有 %q", backendWarnStepName, exits)
	}
	if commandIndex(warn.Run, "set", "-euo", "pipefail") != 0 {
		t.Errorf("%s 的第一個指令必須是 set -euo pipefail：pipefail 讓 git show 失敗時整條管線失敗，走到讀不到版號的 else 分支", backendWarnStepName)
	}
	if problems := failingCommandsOutsideIf(warn.Run); len(problems) != 0 {
		t.Errorf("%s 裡 git show、git rev-parse 與 read_version 的呼叫都只能寫在 if 的條件裡 (同一行以 if 或 elif 開頭，在 ; then 之前)，否則它們失敗時會讓步驟失敗；不合規的行：%q", backendWarnStepName, problems)
	}
}

// spectra-scenario: delivery-pipelines / Release a new backend version
// spectra-scenario: backend-ai-photo-parser / Keep Python and Go releases independent
// TestBackendCDUpdatesProductionStacksInOrder 確認更新正式 stack 的步驟會依呼叫端傳入的清單逐一更新 (目前清單只有 photo-resources 一個)：
// 呼叫端只傳入 prod-photo-resources 與它的正式參數檔 (環境是 prod)，它接收 PythonImageUri；
// reusable workflow 的 deploy job 以一個步驟逐行讀取 stacks 輸入，對每個 stack 以 aws cloudformation deploy 更新：
// 傳入該 stack 的模板與參數檔、CAPABILITY_NAMED_IAM、正式執行角色與 --no-fail-on-empty-changeset，
// 接收映像的 stack 以 jq 把映像參數 (值是以 digest 指定的映像) 補進參數檔的複本，其他 stack 直接傳入 repo 的參數檔，
// 任何一個 stack 失敗整個步驟就失敗，後面的 stack 不會更新。
func TestBackendCDUpdatesProductionStacksInOrder(t *testing.T) {
	_, steps := loadBackendCD(t)
	deploys := cloudFormationDeploys(steps["deploy"])
	if len(deploys) != 1 {
		t.Fatalf("deploy job 必須只有一個 aws cloudformation deploy (放在逐行讀取 stacks 輸入的迴圈裡)，實際有 %d 個", len(deploys))
	}
	deploy := deploys[0]
	step := deploy.Step

	if step.Env["STACKS"] != "${{ inputs.stacks }}" {
		t.Errorf("更新 stack 的步驟必須以 env 傳入 STACKS=${{ inputs.stacks }}，實際是 %q", step.Env["STACKS"])
	}
	if commandIndex(step.Run, "set", "-euo", "pipefail") != 0 {
		t.Errorf("更新 stack 的步驟必須以 set -euo pipefail 開頭：任何一個 stack 失敗整個步驟就失敗，後面的 stack 不會更新")
	}
	// 逐行讀取：欄位依序是 stack 名稱、模板、參數檔、映像參數名稱，以 | 分隔，清單由檔案描述元 3 讀入 (不佔用標準輸入)
	reads := findCommands(step.Run, "IFS=|", "read")
	wantFields := []string{"STACK_NAME", "TEMPLATE_FILE", "PARAMETER_FILE", "IMAGE_PARAMETER"}
	if len(reads) != 1 || len(reads[0]) < len(wantFields) || !slices.Equal(reads[0][len(reads[0])-len(wantFields):], wantFields) {
		t.Errorf("更新 stack 的步驟必須以 IFS='|' read 依序讀出 %q，實際是 %q", wantFields, reads)
	}
	if commandIndex(step.Run, "3<<<", "$STACKS") < 0 {
		t.Errorf("更新 stack 的步驟必須以 done 3<<< \"$STACKS\" 逐行讀取 stacks 輸入")
	}

	for flag, want := range map[string]string{
		"--stack-name":          "$STACK_NAME",
		"--template-file":       "$TEMPLATE_FILE",
		"--capabilities":        "CAPABILITY_NAMED_IAM",
		"--role-arn":            "$EXECUTION_ROLE_ARN",
		"--parameter-overrides": "file://${PARAMETERS_PATH}",
	} {
		if got, _ := flagValues(deploy.Tokens, flag); !slices.Equal(got, []string{want}) {
			t.Errorf("aws cloudformation deploy 的 %s 必須只有一個值 %s (--parameter-overrides 只能傳一個 file:// 參數檔，CLI 只讀第一個值)，實際是 %q", flag, want, got)
		}
	}
	if !slices.Contains(deploy.Tokens, "--no-fail-on-empty-changeset") {
		t.Errorf("aws cloudformation deploy 必須帶 --no-fail-on-empty-changeset：同一個 commit 重跑時沒有變更不算失敗")
	}
	if slices.Contains(deploy.Tokens, "--s3-bucket") {
		t.Errorf("aws cloudformation deploy 不能帶 --s3-bucket：部署角色沒有 S3 權限，模板小於 51200 位元組時不需要它")
	}

	// 參數檔：沒有映像參數的 stack 直接傳 repo 的參數檔；有的以 jq 補上映像參數，寫成複本再傳入
	if commandIndex(step.Run, "PARAMETERS_PATH=$PARAMETER_FILE") < 0 {
		t.Errorf("沒有映像參數的 stack 必須直接傳入清單裡的參數檔 (PARAMETERS_PATH=\"$PARAMETER_FILE\")")
	}
	if commandIndex(step.Run, "PARAMETERS_PATH=$RUNNER_TEMP/${STACK_NAME}.params.json") < 0 {
		t.Errorf("有映像參數的 stack 必須傳入補上映像參數的複本 (PARAMETERS_PATH=\"$RUNNER_TEMP/${STACK_NAME}.params.json\")")
	}
	jqCommands := findCommands(step.Run, "jq")
	if len(jqCommands) != 1 {
		t.Fatalf("更新 stack 的步驟必須剛好有一個 jq 指令 (把映像參數補進參數檔的複本)，實際有 %d 個", len(jqCommands))
	}
	jq := jqCommands[0]
	redirect := slices.Index(jq, ">")
	if len(jq) < 2 || !strings.Contains(jq[1], "ParameterKey: env.IMAGE_PARAMETER") || !strings.Contains(jq[1], "ParameterValue: env.IMAGE_URI") {
		t.Errorf("jq 必須把 ParameterKey (取自 IMAGE_PARAMETER) 與 ParameterValue (取自 IMAGE_URI) 補進參數檔，實際的 jq 指令是 %q", jq)
	}
	if redirect < 0 || !slices.Contains(jq[:redirect], "$PARAMETER_FILE") || redirect+1 >= len(jq) || jq[redirect+1] != "$PARAMETERS_PATH" {
		t.Errorf("jq 必須讀取清單裡的參數檔 $PARAMETER_FILE，並以 > 寫到 $PARAMETERS_PATH (傳給 deploy 的複本)，實際的 jq 指令是 %q", jq)
	}
	exportIndex := commandIndex(step.Run, "export", "IMAGE_PARAMETER")
	guardIndex := commandIndex(step.Run, "[", "-n", "$IMAGE_PARAMETER", "]")
	jqIndex := commandIndex(step.Run, "jq")
	if exportIndex < 0 || guardIndex < 0 || guardIndex > exportIndex || exportIndex > jqIndex {
		t.Errorf("jq 必須只在 stack 有映像參數時執行 (判斷位置 %d)，而且在 export IMAGE_PARAMETER (位置 %d) 之後 (jq 位置 %d)", guardIndex, exportIndex, jqIndex)
	}
	if strings.Contains(step.Run, "PythonImageUri") || strings.Contains(step.Run, "GoImageUri") {
		t.Errorf("映像參數名稱由呼叫端傳入的 stacks 決定，reusable workflow 不能寫死任何元件的映像參數名稱")
	}

	// 呼叫端傳入的清單：只更新 photo-resources 一個正式 stack，它接收映像
	stacks, problems := parseStackLines(backendCallerInputs(t)["stacks"])
	for _, problem := range problems {
		t.Errorf("呼叫端傳入的 stacks 不符規定：%s", problem)
	}
	if !slices.Equal(stacks, backendProductionStacks) {
		t.Errorf("呼叫端只能更新 %v，實際傳入的是 %v", backendProductionStacks, stacks)
	}
}

// spectra-scenario: delivery-pipelines / Release a new backend version / Function settings come from the template
// TestBackendCDChangesNoFunctionSettings 確認 workflow 沒有任何 Lambda 或 IAM 指令：
// 函式的記憶體、逾時與環境變數、執行角色的政策都來自模板，不由 workflow 另外修改。
// workflow 裡的 aws 指令只有 cloudformation deploy、cloudformation describe-stacks (部署前確認 stack 存在) 與 ecr describe-images。
func TestBackendCDChangesNoFunctionSettings(t *testing.T) {
	_, steps := loadBackendCD(t)
	allowed := []string{"cloudformation deploy", "cloudformation describe-stacks", "ecr describe-images"}
	forbiddenWords := []string{
		"update-function-code", "update-function-configuration",
		"create-policy", "create-policy-version", "attach-role-policy", "put-role-policy",
	}
	for _, jobName := range backendCDJobs {
		for _, step := range steps[jobName] {
			if strings.Contains(strings.ToLower(step.Name), "iam policy") {
				t.Errorf("job %s 有步驟 %q：執行角色的政策由模板管理，workflow 不能另外更新 IAM policy", jobName, step.Name)
			}
			for _, command := range shellCommands(step.Run) {
				if command[0] == "aws" {
					subcommand := ""
					if len(command) >= 3 {
						subcommand = command[1] + " " + command[2]
					}
					if !slices.Contains(allowed, subcommand) {
						t.Errorf("job %s 的步驟 %q 執行了 %q：workflow 只能使用 %q", jobName, step.Name, command, allowed)
					}
				}
				for _, token := range command {
					if slices.Contains(forbiddenWords, token) {
						t.Errorf("job %s 的步驟 %q 出現了 %s：函式設定與 IAM 政策只能由模板管理", jobName, step.Name, token)
					}
				}
			}
		}
	}
}

// TestBackendCDShellScriptsDoNotExpandExpressions 確認所有 run 都不直接展開 ${{ }}：
// 運算式的值一律先以 env 傳入，再用 shell 變數取用，避免輸入內容被當成指令執行
// (呼叫端傳入的輸入也一樣，不能直接展開在 run 裡)。
func TestBackendCDShellScriptsDoNotExpandExpressions(t *testing.T) {
	_, steps := loadBackendCD(t)
	for _, jobName := range backendCDJobs {
		for _, step := range steps[jobName] {
			if strings.Contains(step.Run, "${{") {
				t.Errorf("job %s 的步驟 %q 在 run 裡直接展開了 ${{ }}，請改以 env 傳入", jobName, step.Name)
			}
		}
	}
}

// inputPatternCase 是 TestDeployComponentWorkflowValidatesInputs 的一組輸入驗證規則與測試值。
type inputPatternCase struct {
	// name 是 require_match 檢查的輸入名稱 (require_path 裡以 $1 代表)。
	name string
	// accept 是必須通過驗證的值。
	accept []string
	// reject 是必須被擋下的值。
	reject []string
}

// TestDeployComponentWorkflowValidatesInputs 確認 build job 在建置之前就嚴格驗證呼叫端傳入的輸入：
// 驗證步驟排在 checkout 與確認 main 之後、版號步驟之前，格式不符時 exit 1 而且不能放行；
// reusable workflow 宣告的每個輸入都以 ${{ inputs.<名稱> }} 接進這個步驟 (或 workflow 層級的 env)，新增輸入卻漏了驗證會讓測試失敗；
// 每個輸入都有對應的檢查 (路徑、多行路徑、單一值的格式)，而且從 workflow 取出的格式 (正規表示式) 對合法與不合法的值判斷正確
// (三個映像輸入的檢查只在三個都填時執行，放在 if 區塊裡，仍找得到；都填或都不填的規則見 TestDeployComponentWorkflowRequiresAllOrNoImageInputs)；
// stacks 的格式 (STACK_PATTERN) 與測試使用的 stackLinePattern 逐字相同 (模板只能在 infra/ 根目錄或 infra/platform/，見 TestDeployComponentWorkflowStackTemplatePath)。
func TestDeployComponentWorkflowValidatesInputs(t *testing.T) {
	workflow, steps := loadBackendCD(t)
	validate := mustStepByName(t, steps["build"], "build", "Validate inputs")
	version := mustStepByID(t, steps["build"], "build", "version")
	if validate.Index < 2 || validate.Index >= version.Index {
		t.Errorf("驗證輸入的步驟 (第 %d 個) 必須在 checkout 與確認 main 兩個步驟之後、版號步驟 (第 %d 個) 之前", validate.Index+1, version.Index+1)
	}
	buildStep, ok := findStep(steps["build"], func(step stepView) bool {
		return len(findCommands(step.Run, "docker", "build")) > 0
	})
	if !ok || validate.Index >= buildStep.Index {
		t.Errorf("驗證輸入的步驟必須在 docker build 之前：設定錯誤要在建置映像之前就被發現")
	}
	if commandIndex(validate.Run, "set", "-euo", "pipefail") != 0 {
		t.Errorf("驗證輸入的步驟必須以 set -euo pipefail 開頭")
	}
	if commandIndex(validate.Run, "exit", "1") < 0 {
		t.Errorf("輸入不符規定時，驗證輸入的步驟必須 exit 1")
	}
	if commandIndex(validate.Run, "true") >= 0 || commandIndex(validate.Run, ":") >= 0 {
		t.Errorf("驗證輸入的步驟不能以 || true 之類的寫法放行")
	}

	// 每個宣告的輸入都要接進驗證步驟 (或 workflow 層級的 env，由驗證步驟取用)
	envNode, _ := contract.Lookup(workflow.Document, "env")
	texts := append(allTexts(envNode), slices.Collect(maps.Values(validate.Env))...)
	wired := referencedNames(inputReference, texts)
	for _, name := range slices.Sorted(maps.Keys(workflowCallDeclarations(workflow, "inputs"))) {
		if !slices.Contains(wired, name) {
			t.Errorf("輸入 %s 沒有接進驗證輸入的步驟：新增的輸入必須在這裡驗證格式", name)
		}
	}

	// 每個輸入都有對應的檢查
	for _, call := range [][]string{
		{"require_path", "version_file", "$VERSION_FILE"},
		{"require_path", "dockerfile_path", "$DOCKERFILE_PATH"},
		{"require_path", "build_context", "$BUILD_CONTEXT"},
		{"require_path_lines", "release_notes_paths", "$RELEASE_NOTES_PATHS", "yes"},
		{"require_path_lines", "skip_notice_paths", "$SKIP_NOTICE_PATHS", "no"},
	} {
		if commandIndex(validate.Run, call...) < 0 {
			t.Errorf("驗證輸入的步驟缺少檢查 %q", call)
		}
	}

	// 取出單一值的格式，確認合法與不合法的值都判斷正確；require_path 內部的 require_match 以 $1 代表輸入名稱，那是路徑的格式
	patterns := map[string]string{}
	for _, command := range shellCommands(validate.Run) {
		if len(command) == 4 && command[0] == "require_match" {
			patterns[command[1]] = command[3]
		}
	}
	cases := []inputPatternCase{
		{"component_name", []string{"Backend", "Backend Go"}, []string{"", "Backend;", "1Backend", "Backend-Go"}},
		{"version_format", []string{"pyproject", "plain-text"}, []string{"", "toml", "pyproject2", "Pyproject"}},
		{"tag_prefix", []string{"backend-v", "backend-go-v"}, []string{"", "backend", "backend-v1", "Backend-v", "-v"}},
		{"ecr_repository", []string{backendRepositoryName}, []string{"", "Upper", "-name", "a/b", "name:tag"}},
		{"aws_region", []string{backendRegion, "us-east-1"}, []string{"", "AP-NORTHEAST-1", "ap-northeast", "northeast-1"}},
		{"on_tag_exists", []string{"fail", "skip"}, []string{"", "ignore", "failskip", "Fail"}},
		{"$1", []string{"apps/backend/pyproject.toml", "apps/backend-go/VERSION", "infra/params/prod-ai-parser.json"}, []string{"", "/etc/passwd", "-rf", "a b", "a;b", "a$b"}},
	}
	for _, c := range cases {
		pattern, found := patterns[c.name]
		if !found {
			t.Errorf("驗證輸入的步驟缺少對 %s 的 require_match 檢查", c.name)
			continue
		}
		compiled, err := regexp.Compile(pattern)
		if err != nil {
			t.Errorf("%s 的格式 %q 不是合法的正規表示式：%v", c.name, pattern, err)
			continue
		}
		for _, value := range c.accept {
			if !compiled.MatchString(value) {
				t.Errorf("%s 的格式 %q 必須接受 %q", c.name, pattern, value)
			}
		}
		for _, value := range c.reject {
			if compiled.MatchString(value) {
				t.Errorf("%s 的格式 %q 必須擋下 %q", c.name, pattern, value)
			}
		}
	}

	// stacks 的格式與測試使用的格式逐字相同
	stackPattern, _ := shellAssignmentValue(validate.Run, "STACK_PATTERN")
	if stackPattern != stackLinePattern {
		t.Errorf("驗證輸入的步驟的 STACK_PATTERN 必須和測試的 stackLinePattern 逐字相同：\n實際 %q\n預期 %q", stackPattern, stackLinePattern)
	}
}

// shellIfBlock 在 run 裡找出以 header 為開頭那一行的 if 區塊 (header 是 if 那一行去掉前後空白後的完整內容，例如 if [ "$X" -eq 3 ]; then)，
// 回傳區塊裡的每一行 (inside，不含 if 那一行與結尾的 fi) 與區塊以外的每一行 (outside)。
// 區塊的結尾是往後第一個縮排和 if 那一行相同的 fi (縮排比較深的 fi 屬於巢狀的 if)。
// run 裡找不到 header 或找不到結尾的 fi 時 found 是 false。header 在 run 裡出現多次時只取第一次。
func shellIfBlock(run, header string) (inside, outside []string, found bool) {
	lines := strings.Split(run, "\n")
	// start 是 if 那一行的位置，-1 代表找不到
	start := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == header {
			start = i
			break
		}
	}
	if start < 0 {
		return nil, lines, false
	}
	// indent 是 if 那一行的縮排，結尾的 fi 必須有相同的縮排
	indent := lines[start][:len(lines[start])-len(strings.TrimLeft(lines[start], " \t"))]
	for end := start + 1; end < len(lines); end++ {
		if strings.TrimRight(lines[end], " \t\r") == indent+"fi" {
			outside = append(outside, lines[:start]...)
			outside = append(outside, lines[end+1:]...)
			return lines[start+1 : end], outside, true
		}
	}
	return nil, lines, false
}

// shellBlockFails 判斷一段指令 (例如 shellIfBlock 回傳的區塊內容) 有沒有會讓步驟失敗的指令：
// 呼叫 fail_input (驗證輸入的步驟定義的函式，印出原因後 exit 1)，或直接 exit 1。
func shellBlockFails(lines []string) bool {
	run := strings.Join(lines, "\n")
	return len(findCommands(run, "fail_input")) > 0 || commandIndex(run, "exit", "1") >= 0
}

// spectra-scenario: delivery-pipelines / Release a platform version
// TestDeployComponentWorkflowRequiresAllOrNoImageInputs 確認驗證輸入的步驟要求三個映像輸入「都填或都不填」，不放過只填一部分的模糊狀態：
//   - 以 for 迴圈把 $DOCKERFILE_PATH、$BUILD_CONTEXT、$IMAGE_NAME 中不是空字串的 (-n) 算進 IMAGE_INPUT_COUNT (從 0 開始)；
//   - 填寫的數量不是 0 也不是 3 時 (IMAGE_INPUT_COUNT -ne 0 且 -ne 3) 以 fail_input 失敗，而且這個判斷在映像輸入的格式檢查與 stacks 的檢查之前；
//   - 格式檢查 (dockerfile_path、build_context 的路徑格式，ecr_repository 的名稱格式) 與檔案存在檢查 (Dockerfile 是檔案、建置目錄是目錄)
//     只在三個都填時 (IMAGE_INPUT_COUNT -eq 3) 執行，而且都在這個 if 區塊裡，沒有映像時不會對空字串誤判失敗；
//   - 其他輸入 (版號檔、區域、tag 前綴、Release Notes 路徑等) 的檢查不受影響，不論有沒有映像都執行。
//
// 這個測試讀的是腳本的文字，只能確認結構 (有 for 迴圈、有 IMAGE_INPUT_COUNT=0、有 -n 判斷、判斷與檢查的先後順序)，看不出「判斷成立時真的有累加」：
// 累加那一行被改成不做事時，這裡的檢查仍然全部通過。實際執行腳本、確認八種填寫組合的結果的測試是 TestDeployComponentValidateInputsRunsAllOrNoImageInputs
// (image_inputs_behavior_test.go，unix 專用)，兩個測試互補，這個文字檢查保留，在沒有 bash 的環境仍然守住結構。
func TestDeployComponentWorkflowRequiresAllOrNoImageInputs(t *testing.T) {
	_, steps := loadBackendCD(t)
	validate := mustStepByName(t, steps["build"], "build", "Validate inputs")

	// 計算填寫的數量：三個映像輸入逐一檢查是不是空字串
	wantLoop := []string{"for", "IMAGE_INPUT", "in", "$DOCKERFILE_PATH", "$BUILD_CONTEXT", "$IMAGE_NAME"}
	if loops := findCommands(validate.Run, "for"); len(loops) != 1 || !slices.Equal(loops[0], wantLoop) {
		t.Errorf("驗證輸入的步驟必須以一個 for 迴圈走過三個映像輸入 (%q)，實際的 for 指令是 %q", wantLoop, loops)
	}
	countIndex := commandIndex(validate.Run, "IMAGE_INPUT_COUNT=0")
	if countIndex < 0 {
		t.Errorf("驗證輸入的步驟必須先把 IMAGE_INPUT_COUNT 設成 0，再逐一累加填寫的映像輸入")
	}
	if commandIndex(validate.Run, "[", "-n", "$IMAGE_INPUT", "]") < 0 {
		t.Errorf("驗證輸入的步驟必須以 [ -n \"$IMAGE_INPUT\" ] 判斷每個映像輸入有沒有填 (空字串才算沒填)")
	}

	// 只填一部分：數量不是 0 也不是 3 就失敗
	partial := `if [ "$IMAGE_INPUT_COUNT" -ne 0 ] && [ "$IMAGE_INPUT_COUNT" -ne 3 ]; then`
	if body, _, found := shellIfBlock(validate.Run, partial); !found {
		t.Errorf("驗證輸入的步驟必須有 %s 的區塊：填寫的數量只能是 0 或 3", partial)
	} else if !shellBlockFails(body) {
		t.Errorf("填寫的數量不是 0 也不是 3 時，驗證輸入的步驟必須失敗 (fail_input 或 exit 1)，區塊的內容是 %q", body)
	}

	// 三個都填時才檢查格式與檔案存在，而且這些檢查都在 if 區塊裡
	withImage := `if [ "$IMAGE_INPUT_COUNT" -eq 3 ]; then`
	inside, outside, found := shellIfBlock(validate.Run, withImage)
	if !found {
		t.Fatalf("驗證輸入的步驟必須有 %s 的區塊：映像輸入的格式與檔案存在檢查只在三個都填時執行", withImage)
	}
	insideRun, outsideRun := strings.Join(inside, "\n"), strings.Join(outside, "\n")
	for _, call := range [][]string{
		{"require_path", "dockerfile_path", "$DOCKERFILE_PATH"},
		{"require_path", "build_context", "$BUILD_CONTEXT"},
		{"require_match", "ecr_repository", "$IMAGE_NAME"},
		{"[", "!", "-f", "$DOCKERFILE_PATH", "]"},
		{"[", "!", "-d", "$BUILD_CONTEXT", "]"},
	} {
		if commandIndex(insideRun, call...) < 0 {
			t.Errorf("三個映像輸入都填時的區塊必須包含檢查 %q", call)
		}
		if commandIndex(outsideRun, call...) >= 0 {
			t.Errorf("檢查 %q 不能在三個都填的區塊之外：沒有映像時這些輸入是空字串，檢查會誤判失敗", call)
		}
	}
	if countIndex >= 0 && commandIndex(validate.Run, "require_path", "dockerfile_path", "$DOCKERFILE_PATH") < countIndex {
		t.Errorf("映像輸入的檢查必須在計算填寫數量 (IMAGE_INPUT_COUNT=0) 之後")
	}
	if partialAt, withImageAt := strings.Index(validate.Run, partial), strings.Index(validate.Run, withImage); partialAt < 0 || partialAt > withImageAt {
		t.Errorf("「填寫的數量不是 0 也不是 3」的判斷必須在映像輸入的格式與檔案存在檢查之前，這樣只填一部分時先以數量的錯誤訊息失敗")
	}

	// 其他輸入的檢查不受影響：不論有沒有映像都執行 (在映像區塊之外)
	for _, call := range [][]string{
		{"require_path", "version_file", "$VERSION_FILE"},
		{"require_match", "aws_region", "$REGION"},
		{"require_match", "on_tag_exists", "$ON_TAG_EXISTS"},
		{"require_path_lines", "release_notes_paths", "$RELEASE_NOTES_PATHS", "yes"},
		{"[", "!", "-f", "$VERSION_FILE", "]"},
	} {
		if commandIndex(outsideRun, call...) < 0 {
			t.Errorf("檢查 %q 必須在三個都填的區塊之外：版號檔、區域等輸入不論有沒有映像都要檢查", call)
		}
	}
}

// spectra-scenario: delivery-pipelines / Release a platform version
// TestDeployComponentWorkflowMatchesStacksWithImage 確認驗證輸入的步驟把 stacks 接收映像的情形，和「有沒有映像」對上，兩者對不上就在建置之前失敗：
//   - 有映像 (IMAGE_INPUT_COUNT -eq 3) 卻沒有任何 stack 接收映像 (IMAGE_STACK_COUNT -eq 0) 時失敗：建好的映像不會被部署；
//   - 沒有映像 (IMAGE_INPUT_COUNT -eq 0) 卻有 stack 接收映像 (IMAGE_STACK_COUNT -gt 0) 時失敗：沒有映像位置可以傳給它；
//   - 兩項判斷都在逐行檢查 stacks 的迴圈之後 (迴圈結束才知道接收映像的 stack 有幾個)；
//   - 過去不分有沒有映像、一律要求至少一個 stack 接收映像的寫法不能留下，否則沒有映像的發版線永遠通不過驗證。
func TestDeployComponentWorkflowMatchesStacksWithImage(t *testing.T) {
	_, steps := loadBackendCD(t)
	validate := mustStepByName(t, steps["build"], "build", "Validate inputs")

	loopEnd := strings.Index(validate.Run, `done <<< "$STACKS"`)
	if loopEnd < 0 {
		t.Fatalf("驗證輸入的步驟必須以 done <<< \"$STACKS\" 逐行檢查 stacks 輸入")
	}
	for _, guard := range []string{
		`if [ "$IMAGE_INPUT_COUNT" -eq 3 ] && [ "$IMAGE_STACK_COUNT" -eq 0 ]; then`,
		`if [ "$IMAGE_INPUT_COUNT" -eq 0 ] && [ "$IMAGE_STACK_COUNT" -gt 0 ]; then`,
	} {
		body, _, found := shellIfBlock(validate.Run, guard)
		if !found {
			t.Errorf("驗證輸入的步驟必須有 %s 的區塊", guard)
			continue
		}
		if !shellBlockFails(body) {
			t.Errorf("%s 成立時驗證輸入的步驟必須失敗 (fail_input 或 exit 1)，區塊的內容是 %q", guard, body)
		}
		if at := strings.Index(validate.Run, guard); at < loopEnd {
			t.Errorf("%s 必須在逐行檢查 stacks 的迴圈結束之後：迴圈結束才知道接收映像的 stack 有幾個", guard)
		}
	}

	// 不分有沒有映像、一律要求至少一個 stack 接收映像的舊寫法不能回來
	if _, _, found := shellIfBlock(validate.Run, `if [ "$IMAGE_STACK_COUNT" -eq 0 ]; then`); found {
		t.Errorf(`驗證輸入的步驟不能再有 if [ "$IMAGE_STACK_COUNT" -eq 0 ]; then：沒有映像的發版線沒有任何 stack 接收映像，這樣寫會讓它永遠通不過驗證`)
	}
}

// spectra-scenario: delivery-pipelines / Release a platform version
// TestDeployComponentWorkflowStackTemplatePath 確認 stacks 輸入的模板欄位是白名單：只能放在 infra/ 根目錄，或 infra/platform/ (平台發版線的 infra/platform/api-gateway.yaml)，
// 從 workflow 驗證輸入的步驟取出 STACK_PATTERN，
// 接受 infra/x.yaml、infra/platform/x.yaml 與 infra/platform/api-gateway.yaml，
// 不接受 infra/params/、infra/contract/、其他子目錄 (例如 infra/platform-2/)、兩層子目錄 (infra/a/b/x.yaml)、.. (infra/../x.yaml)、含大寫或底線的子目錄、infra/ 之外的路徑；
// stack 必須是 prod- 開頭、參數檔必須是 infra/params/prod-*.json 的規則不變。
// 新增發版線的模板目錄時，要同時改 workflow 的 STACK_PATTERN 與 stackLinePattern (兩者逐字相同)，並在這裡補案例。
// STACK_PATTERN 與測試使用的 stackLinePattern 逐字相同，由 TestDeployComponentWorkflowValidatesInputs 檢查。
func TestDeployComponentWorkflowStackTemplatePath(t *testing.T) {
	_, steps := loadBackendCD(t)
	validate := mustStepByName(t, steps["build"], "build", "Validate inputs")
	pattern, found := shellAssignmentValue(validate.Run, "STACK_PATTERN")
	if !found {
		t.Fatalf("驗證輸入的步驟沒有 STACK_PATTERN")
	}
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		t.Fatalf("STACK_PATTERN %q 不是合法的正規表示式：%v", pattern, err)
	}

	// line 組出一行 stacks 輸入：正式 stack、正式參數檔、不接收映像，模板換成指定的路徑
	line := func(template string) string {
		return "prod-example|" + template + "|infra/params/prod-example.json|"
	}
	for _, template := range []string{
		"infra/photo-resources.yaml",
		"infra/x.yaml",
		"infra/platform/api-gateway.yaml",
		"infra/platform/x.yaml",
	} {
		if !compiled.MatchString(line(template)) {
			t.Errorf("STACK_PATTERN 必須接受模板 %q：模板只能在 infra/ 根目錄或 infra/platform/ 底下", template)
		}
	}
	for _, template := range []string{
		"infra/platform-2/api-gateway.yaml",
		"infra/params/x.yaml",
		"infra/contract/x.yaml",
		"infra/other/x.yaml",
		"infra/a/b/x.yaml",
		"infra/platform/a/x.yaml",
		"infra/../x.yaml",
		"infra/../platform/x.yaml",
		"infra/platform/../x.yaml",
		"infra/./x.yaml",
		"infra/Platform/x.yaml",
		"infra/my_platform/x.yaml",
		"infra//x.yaml",
		"infra/platform/",
		"infra/platform/x.yml",
		"apps/x.yaml",
		"apps/platform/x.yaml",
		"/infra/x.yaml",
		"x.yaml",
	} {
		if compiled.MatchString(line(template)) {
			t.Errorf("STACK_PATTERN 必須擋下模板 %q：模板只能在 infra/ 根目錄或 infra/platform/ 底下，其他子目錄與兩層以上的路徑都不接受", template)
		}
	}

	// 模板以外的欄位規則不變：白名單多收 platform/ 不能連帶放寬 stack 名稱與參數檔
	for _, rejected := range []string{
		"test-example|infra/platform/x.yaml|infra/params/prod-example.json|",
		"example|infra/platform/x.yaml|infra/params/prod-example.json|",
		"prod-example|infra/platform/x.yaml|infra/params/test-example.json|",
		"prod-example|infra/platform/x.yaml|infra/platform/prod-example.json|",
		"prod-example|infra/platform/x.yaml|infra/params/platform/prod-example.json|",
	} {
		if compiled.MatchString(rejected) {
			t.Errorf("STACK_PATTERN 必須擋下 %q：stack 必須是 prod- 開頭，參數檔必須是 infra/params/prod-*.json", rejected)
		}
	}
}

// TestStackTemplatesHaveUniqueNamesAcrossDirectories 確認 repo 的兩個模板目錄 (infra/ 與 infra/platform/) 沒有同名的 .yaml 模板：
// 每個 stack 的模板檔名固定是 stack 名稱去掉 prod- 再加 .yaml，若兩個目錄都有同名模板，Validate inputs 會拒絕部署，這裡在 PR 階段就先擋下。
func TestStackTemplatesHaveUniqueNamesAcrossDirectories(t *testing.T) {
	// readYAMLNames 列出指定資料夾下所有直接子檔案裡以 .yaml 結尾的檔名集合。
	readYAMLNames := func(relativeDirectory string) map[string]bool {
		fullDirectory, err := contract.RepoPath(relativeDirectory)
		if err != nil {
			t.Fatalf("找不到 repo 根目錄：%v", err)
		}
		entries, err := os.ReadDir(fullDirectory)
		if err != nil {
			t.Fatalf("讀取資料夾 %s 失敗：%v", relativeDirectory, err)
		}
		names := map[string]bool{}
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".yaml") {
				names[entry.Name()] = true
			}
		}
		if len(names) == 0 {
			t.Fatalf("資料夾 %s 裡沒有任何 .yaml 模板，這項檢查等於沒有做", relativeDirectory)
		}
		return names
	}

	rootTemplates := readYAMLNames("infra")
	platformTemplates := readYAMLNames("infra/platform")
	for _, name := range slices.Sorted(maps.Keys(rootTemplates)) {
		if platformTemplates[name] {
			t.Errorf("模板檔名 %s 同時存在於 infra/%s 與 infra/platform/%s：兩個模板目錄不能有同名模板", name, name, name)
		}
	}
}

// backendJobNames 是 reusable workflow 三個 job 的 name：job 的 id 與名稱固定不變，沒有映像時兩個後端與其他呼叫端看到的 run 都和現在相同。
var backendJobNames = map[string]string{
	"build":   "Build image",
	"deploy":  "Deploy to production",
	"release": "Release Notes & GitHub Release",
}

// spectra-scenario: delivery-pipelines / Release a platform version
// TestDeployComponentWorkflowImageStepsNeedImage 確認沒有映像時不建置、不傳遞、不推送任何映像，其餘步驟照常執行：
//   - build job 的 Build Docker image、Save image to a file、Upload image artifact，if 同時要求「沒有略過」與「有映像」(ecr_repository 不是空字串)；
//     這三個步驟的 if 逐字等於 backendSkipStepCondition，那個逐字比對在 TestBackendCDReservesSkipForExistingTag，這裡只確認兩個條件都含有、而且沒有 ||；
//   - deploy job 的 Download image artifact、Load built image、Login to Amazon ECR、Push image to ECR，if 逐字等於 backendHasImageCondition
//     (和 build job 的逐字比對一樣)，多加任何文字 (例如 && false、|| 或 always()) 都會被擋下，沒有映像時這四個步驟都不執行；
//   - deploy job 其他的步驟 (含 Verify version is still declared on main、Verify deployed content still matches main、Check account ID secret、Configure AWS credentials、Update production stacks) 沒有 if，
//     不論有沒有映像都執行：版號關卡、帳號 ID 檢查、OIDC 與更新 stack 不能因為沒有映像而被略過；
//   - 三個 job 的 if 沒有映像條件 (沒有映像時 job 仍要執行)，job 的名稱不變 (Build image、Deploy to production、Release Notes & GitHub Release)。
func TestDeployComponentWorkflowImageStepsNeedImage(t *testing.T) {
	workflow, steps := loadBackendCD(t)

	// build job：建置、存檔、上傳要求沒有略過而且有映像
	for _, name := range []string{"Build Docker image", "Save image to a file", "Upload image artifact"} {
		step := mustStepByName(t, steps["build"], "build", name)
		clauses := conditionClauses(step.If)
		if !slices.Contains(clauses, backendNotSkippedCondition) {
			t.Errorf("build job 的步驟 %q 的 if 必須含有 %q (版號已發布而略過時不執行)，實際是 %q", name, backendNotSkippedCondition, step.If)
		}
		if !slices.Contains(clauses, backendHasImageCondition) {
			t.Errorf("build job 的步驟 %q 的 if 必須含有 %q (沒有映像時不執行)，實際是 %q", name, backendHasImageCondition, step.If)
		}
		if strings.Contains(step.If, "||") {
			t.Errorf("build job 的步驟 %q 的 if 不能有 ||：兩個條件必須同時成立才建置，實際是 %q", name, step.If)
		}
	}

	// deploy job：和映像有關的四個步驟的 if 逐字等於 backendHasImageCondition，其他步驟沒有 if
	imageSteps := backendImageStepsOf(steps["deploy"])
	wantNames := []string{"Download image artifact", "Load built image", "Login to Amazon ECR", "Push image to ECR"}
	gotNames := make([]string, 0, len(imageSteps))
	for _, step := range imageSteps {
		gotNames = append(gotNames, step.Name)
	}
	if !slices.Equal(gotNames, wantNames) {
		t.Errorf("deploy job 和映像有關的步驟必須依序是 %q，實際是 %q", wantNames, gotNames)
	}
	for _, step := range imageSteps {
		// 逐字比對已經排除 ||、狀態函式與其他條件，所以只需要這一個檢查
		if step.If != backendHasImageCondition {
			t.Errorf("deploy job 的步驟 %q 的 if 必須逐字是 %q (沒有映像時不下載、不載入、不登入 ECR、不推送)，實際是 %q", step.Name, backendHasImageCondition, step.If)
		}
	}
	for _, step := range steps["deploy"] {
		if slices.ContainsFunc(imageSteps, func(imageStep stepView) bool { return imageStep.Index == step.Index }) {
			continue
		}
		if step.If != "" {
			t.Errorf("deploy job 的步驟 %q 不能有 if (%q)：不論有沒有映像都要執行", step.Name, step.If)
		}
	}
	// 明確點名不論有沒有映像都要執行的步驟，確認它們還在 (改名或刪除時要同步更新這個測試)
	for _, name := range []string{"Verify commit is on main", "Verify version is still declared on main", backendVerifyContentAgainStepName, "Check account ID secret", "Configure AWS credentials", "Update production stacks"} {
		mustStepByName(t, steps["deploy"], "deploy", name)
	}

	// job 層級的 if 沒有映像條件，job 名稱不變
	for _, jobName := range backendCDJobs {
		job := mustJob(t, workflow, jobName)
		if expression, _ := textAt(job, "if"); strings.Contains(expression, "ecr_repository") {
			t.Errorf("job %s 的 if 不能依映像判斷 (%q)：沒有映像時它仍要執行", jobName, expression)
		}
		name, hasName := textAt(job, "name")
		// release job 只剩呼叫 release-component.yml：呼叫的 job 可以不寫 name (Actions 畫面顯示 job 的 id)；
		// 有寫就必須維持原本的名稱。被呼叫的 workflow 裡的 job 名稱由 TestReleaseComponentWorkflowJobSettings 檢查。
		if jobName == releaseComponentJob && !hasName {
			continue
		}
		if name != backendJobNames[jobName] {
			t.Errorf("job %s 的名稱必須是 %q (名稱不隨有沒有映像而改變)，實際是 %q", jobName, backendJobNames[jobName], name)
		}
	}
}

// TestDeployComponentWorkflowDeclaresImageSourcePaths 確認 reusable workflow 的新輸入 image_source_paths 與它的接線：
//   - 輸入是選填的字串，預設值是空字串 (沒有映像的發版線不傳，必填與預設值的一般檢查見 TestDeployComponentWorkflowInterface)；
//   - 驗證輸入的步驟 (Validate inputs) 有 id inputs，它的 env 的 IMAGE_SOURCE_PATHS 取自這個輸入；
//   - build job 的輸出 deploy_content_paths 取自驗證輸入步驟的同名輸出，deploy job 才拿得到 (步驟實際寫出什麼，由 image_inputs_behavior_test.go 執行腳本檢查)。
func TestDeployComponentWorkflowDeclaresImageSourcePaths(t *testing.T) {
	workflow, steps := loadBackendCD(t)

	declaration, ok := workflowCallDeclarations(workflow, "inputs")["image_source_paths"]
	if !ok {
		t.Fatalf("reusable workflow 必須宣告輸入 image_source_paths")
	}
	if declaration.Required {
		t.Errorf("輸入 image_source_paths 必須是選填 (required: false)：沒有映像的發版線不會傳它")
	}
	if declaration.Type != "string" {
		t.Errorf("輸入 image_source_paths 的 type 必須是 string，實際是 %q", declaration.Type)
	}
	if got, has := textAt(workflow.Document, "on", "workflow_call", "inputs", "image_source_paths", "default"); !has || got != "" {
		t.Errorf("輸入 image_source_paths 的預設值必須是空字串 (default: \"\")，空字串代表沒有填，實際是 %q (有預設值：%v)", got, has)
	}

	validate := mustStepByName(t, steps["build"], "build", "Validate inputs")
	if validate.ID != backendInputsStepID {
		t.Errorf("驗證輸入的步驟必須有 id: %s (build job 的輸出 %s 取自它)，實際的 id 是 %q", backendInputsStepID, backendContentPathsOutput, validate.ID)
	}
	if got := validate.Env["IMAGE_SOURCE_PATHS"]; got != "${{ inputs.image_source_paths }}" {
		t.Errorf("驗證輸入的步驟的 IMAGE_SOURCE_PATHS 必須取自輸入 image_source_paths，實際是 %q", got)
	}
	if got, _ := textAt(mustJob(t, workflow, "build"), "outputs", backendContentPathsOutput); got != backendBuildContentPathsExpression {
		t.Errorf("build job 的輸出 %s 必須是 %s (取自驗證輸入的步驟)，實際是 %q", backendContentPathsOutput, backendBuildContentPathsExpression, got)
	}
}

// requireContentCheckStep 確認一個部署內容步驟 (job 是 jobName) 是 run 步驟、沒有 continue-on-error、if 逐字等於 wantIf (空字串代表沒有 if)，
// 而且 env 的鍵與值剛好是 wantEnv (不多也不少)。
func requireContentCheckStep(t *testing.T, jobName string, step stepView, wantIf string, wantEnv map[string]string) {
	t.Helper()
	if step.Uses != "" || step.Run == "" {
		t.Fatalf("job %s 的步驟 %q 必須是 run 步驟，不能呼叫 action (uses：%q)", jobName, step.Name, step.Uses)
	}
	if step.If != wantIf {
		t.Errorf("job %s 的步驟 %q 的 if 必須是 %q，實際是 %q", jobName, step.Name, wantIf, step.If)
	}
	if !maps.Equal(step.Env, wantEnv) {
		t.Errorf("job %s 的步驟 %q 的 env 必須剛好是 %v，實際是 %v", jobName, step.Name, wantEnv, step.Env)
	}
	if step.ContinueOnError != "" {
		t.Errorf("job %s 的步驟 %q 不能設 continue-on-error (%s)", jobName, step.Name, step.ContinueOnError)
	}
}

// TestDeployComponentWorkflowContentChecksPlacement 確認三個部署內容步驟的位置、條件與環境變數：
//   - build job 的 Verify deployed content matches main 緊接在版號交叉比對步驟 (Cross-check pyproject version with tomllib) 之後 (交叉比對步驟緊接在版號步驟 Extract version and check release tag 之後，
//     見 TestDeployComponentCrossChecksPyprojectVersion)，if 是 steps.version.outputs.skip == 'false'
//     (只在要部署時執行)，env 只有 DEPLOY_CONTENT_PATHS (取自驗證輸入的步驟 steps.inputs.outputs.deploy_content_paths) 與 MAIN_SHA (取自版號步驟 steps.version.outputs.main_sha)；
//   - build job 的 Warn if deployed content changed since the release tag 緊接在 Warn if main's version is unreleased 之後，if 和略過說明相同 (steps.version.outputs.skip == 'true')，
//     env 只有 TAG (版號步驟輸出的 tag) 與 DEPLOY_CONTENT_PATHS；
//   - deploy job 的 Verify deployed content still matches main 緊接在 Verify version is still declared on main 之後 (取得 AWS 憑證之前)，沒有 if，
//     env 只有 DEPLOY_CONTENT_PATHS (取自 build job 的輸出 needs.build.outputs.deploy_content_paths) 與 MAIN_SHA (取自同一個 job 的版號步驟 steps.version.outputs.main_sha)。
//
// env 的鍵與運算式固定下來，行為測試 (content_check_behavior_test.go) 給步驟的環境變數才和 workflow 宣告的剛好相同。
func TestDeployComponentWorkflowContentChecksPlacement(t *testing.T) {
	_, steps := loadBackendCD(t)
	build, deploy := steps["build"], steps["deploy"]

	crossCheck := mustStepByName(t, build, "build", pyprojectCrossCheckStepName)
	verify := mustStepByName(t, build, "build", backendVerifyContentStepName)
	if verify.Index != crossCheck.Index+1 {
		t.Errorf("%s (第 %d 個步驟) 必須緊接在版號交叉比對步驟 %s (第 %d 個步驟) 之後 (交叉比對步驟緊接在版號步驟之後)", backendVerifyContentStepName, verify.Index+1, pyprojectCrossCheckStepName, crossCheck.Index+1)
	}
	requireContentCheckStep(t, "build", verify, backendContentCheckCondition, map[string]string{
		contentPathsEnvName:   backendBuildContentPathsExpression,
		contentMainSHAEnvName: backendMainSHAExpression,
	})

	warnMain := mustStepByName(t, build, "build", backendWarnStepName)
	warn := mustStepByName(t, build, "build", backendWarnContentStepName)
	if warn.Index != warnMain.Index+1 {
		t.Errorf("%s (第 %d 個步驟) 必須緊接在 %s (第 %d 個步驟) 之後", backendWarnContentStepName, warn.Index+1, backendWarnStepName, warnMain.Index+1)
	}
	requireContentCheckStep(t, "build", warn, backendSkipReportCondition, map[string]string{
		contentTagEnvName:   backendTagExpression,
		contentPathsEnvName: backendBuildContentPathsExpression,
	})

	guard := mainVersionGuard(t, "deploy", deploy)
	again := mustStepByName(t, deploy, "deploy", backendVerifyContentAgainStepName)
	if again.Index != guard.Index+1 {
		t.Errorf("%s (第 %d 個步驟) 必須緊接在 Verify version is still declared on main (第 %d 個步驟) 之後", backendVerifyContentAgainStepName, again.Index+1, guard.Index+1)
	}
	requireContentCheckStep(t, "deploy", again, "", map[string]string{
		contentPathsEnvName:   backendDeployContentPathsExpression,
		contentMainSHAEnvName: backendMainSHAExpression,
	})
	credentials, ok := findStep(deploy, func(step stepView) bool {
		return strings.HasPrefix(step.Uses, "aws-actions/configure-aws-credentials@")
	})
	if !ok || again.Index >= credentials.Index {
		t.Errorf("%s (第 %d 個步驟) 必須在取得 AWS 憑證之前：內容不同時不推送映像、不更新 stack", backendVerifyContentAgainStepName, again.Index+1)
	}
}

// TestDeployComponentWorkflowContentChecksAreIdentical 確認 build job 的 Verify deployed content matches main 與 deploy job 的 Verify deployed content still matches main 兩份 run 腳本逐字相同
// (連註解也一樣)：GitHub Actions 的步驟之間不能共用 shell 函式，所以各留一份，由這個測試綁住，兩份不會悄悄分岔
// (和四份 read_version 的做法相同，見 TestDeployComponentWorkflowReadVersionIsIdentical)。
func TestDeployComponentWorkflowContentChecksAreIdentical(t *testing.T) {
	_, steps := loadBackendCD(t)
	build := mustStepByName(t, steps["build"], "build", backendVerifyContentStepName)
	deploy := mustStepByName(t, steps["deploy"], "deploy", backendVerifyContentAgainStepName)

	if build.Run == "" {
		t.Fatalf("%s 必須是 run 步驟", backendVerifyContentStepName)
	}
	if build.Run != deploy.Run {
		t.Errorf("%s (build job) 與 %s (deploy job) 的 run 腳本必須逐字相同 (連註解也一樣)\nbuild job：\n%s\ndeploy job：\n%s", backendVerifyContentStepName, backendVerifyContentAgainStepName, build.Run, deploy.Run)
	}
}

// TestDeployComponentWorkflowContentVerificationFails 確認三個內容比對步驟 (deploy-component.yml 的 build、deploy，以及 web-cd.yml 的 version) 都對同一個 main 快照判斷，並在內容不同或沒有收到 SHA 時真的讓步驟失敗：
//   - 沒有任何 git fetch (不再重新取得 main，只比對版號步驟記下的快照)；
//   - env 的 MAIN_SHA 取自同一個 job 的版號步驟輸出 (${{ steps.version.outputs.main_sha }})；
//   - 在 git diff 之前先驗證 MAIN_SHA 的格式 ([[ "$MAIN_SHA" =~ ... ]])；
//   - 以 git diff --quiet "$MAIN_SHA" HEAD -- <部署內容> 比對，只有一個；
//   - 有 exit 1，沒有 || true 之類的寫法，也沒有 continue-on-error。
//
// 內容不同時的輸出、沒有收到 SHA 與比對指令失敗時的處理等實際行為，由 content_check_behavior_test.go 與 main_snapshot_behavior_test.go 執行腳本檢查。
func TestDeployComponentWorkflowContentVerificationFails(t *testing.T) {
	_, steps := loadBackendCD(t)
	_, webSteps := loadWebCD(t)

	// checked 是三個關卡的內容比對步驟：子測試名稱與步驟本身
	checked := []struct {
		// label 是子測試名稱。
		label string
		// step 是內容比對步驟。
		step stepView
	}{
		{"build", mustStepByName(t, steps["build"], "build", backendVerifyContentStepName)},
		{"deploy", mustStepByName(t, steps["deploy"], "deploy", backendVerifyContentAgainStepName)},
		{"web_version", mustStepByName(t, webSteps[webCDVersionJob], webCDVersionJob, backendVerifyContentStepName)},
	}
	for _, c := range checked {
		t.Run(c.label, func(t *testing.T) {
			step := c.step
			if step.ContinueOnError != "" {
				t.Errorf("%s 不能設 continue-on-error (%s)：內容不同時 job 必須失敗", step.Name, step.ContinueOnError)
			}
			if commandIndex(step.Run, "exit", "1") < 0 {
				t.Errorf("%s 在內容不同時必須 exit 1", step.Name)
			}
			if commandIndex(step.Run, "true") >= 0 || commandIndex(step.Run, ":") >= 0 {
				t.Errorf("%s 不能以 || true 之類的寫法放行", step.Name)
			}
			if got := step.Env[contentMainSHAEnvName]; got != backendMainSHAExpression {
				t.Errorf("%s 的 env %s 必須取自同一個 job 的版號步驟輸出 %s，實際是 %q", step.Name, contentMainSHAEnvName, backendMainSHAExpression, got)
			}
			if fetches := findCommands(step.Run, "git", "fetch"); len(fetches) != 0 {
				t.Errorf("%s 不能再執行 git fetch (必須沿用版號步驟記下的 main 快照)，實際的 git fetch 指令是 %q", step.Name, fetches)
			}
			shaCheckIndex := commandIndex(step.Run, "[[", "$MAIN_SHA", "=~")
			diffIndex := commandIndex(step.Run, "git", "diff", "--quiet")
			if shaCheckIndex < 0 || diffIndex < 0 || shaCheckIndex > diffIndex {
				t.Errorf("%s 必須在比對之前先檢查 MAIN_SHA 的格式 (位置 %d，git diff 位置 %d)", step.Name, shaCheckIndex, diffIndex)
			}
			wantDiff := []string{"git", "diff", "--quiet", "$MAIN_SHA", "HEAD", "--"}
			diffs := findCommands(step.Run, "git", "diff", "--quiet")
			if len(diffs) != 1 || len(diffs[0]) <= len(wantDiff) || !slices.Equal(diffs[0][:len(wantDiff)], wantDiff) {
				t.Errorf("%s 必須剛好有一個 %s <部署內容> 的比對，實際的 git diff --quiet 指令是 %q", step.Name, strings.Join(wantDiff, " "), diffs)
			}
		})
	}
}

// TestDeployComponentWorkflowContentWarningNeverFails 確認略過時的提醒步驟 Warn if deployed content changed since the release tag 的結論一律是成功：
// 略過照常成功，部署內容有沒有變更、比對成不成功，這個步驟都只輸出 warning，不會讓 build job 失敗而變成紅色結果。
//   - 不設 continue-on-error (結論一律成功是靠指令只寫在 if 的條件裡，不是靠它)，沒有 exit 1 (或任何非 0 的 exit)；
//   - 以 git diff --quiet "refs/tags/${TAG}" HEAD -- <部署內容> 比對 (剛好一個)：比對的是被檢查的 commit (HEAD) 與 tag，不是 origin/main。
//
// 比對失敗時的實際結論 (結束碼 0、輸出一行 warning) 由 content_check_behavior_test.go 的 TestContentWarnNeverFails 執行腳本檢查。
func TestDeployComponentWorkflowContentWarningNeverFails(t *testing.T) {
	_, steps := loadBackendCD(t)
	warn := mustStepByName(t, steps["build"], "build", backendWarnContentStepName)

	if warn.ContinueOnError != "" {
		t.Errorf("%s 不能設 continue-on-error (%s)：結論一律成功是靠指令只寫在 if 的條件裡，不是靠它", backendWarnContentStepName, warn.ContinueOnError)
	}
	if commandIndex(warn.Run, "exit", "1") >= 0 {
		t.Errorf("%s 不能有 exit 1 (結論一律成功)", backendWarnContentStepName)
	}
	for _, command := range findCommands(warn.Run, "exit") {
		if !slices.Equal(command, []string{"exit", "0"}) {
			t.Errorf("%s 的 exit 只能是 exit 0 (結論一律成功)，實際有 %q", backendWarnContentStepName, command)
		}
	}

	wantDiff := []string{"git", "diff", "--quiet", "refs/tags/${TAG}", "HEAD", "--"}
	diffs := findCommands(warn.Run, "git", "diff", "--quiet")
	if len(diffs) != 1 || len(diffs[0]) <= len(wantDiff) || !slices.Equal(diffs[0][:len(wantDiff)], wantDiff) {
		t.Errorf("%s 必須剛好有一個 %s <部署內容> 的比對 (被檢查的 commit 與 tag 比對，不是 origin/main)，實際的 git diff --quiet 指令是 %q", backendWarnContentStepName, strings.Join(wantDiff, " "), diffs)
	}
}
