package workflows

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// 這個檔案放「第三方 action 固定」這一類的 CI workflow 檢查規則：
// 可寫入的 job (permissions 有 write，或讀得到 App 私鑰的 job) 裡，第三方 action 必須以 commit SHA 固定，
// 而且同一個 action 在各處用的版本必須一致。
// Backend CI、Backend Go CI、Web CI 與 Infra CI 共用，每條規則都有對應的表格測試。

// 以下是「可寫入的 job 裡，第三方 action 必須以 commit SHA 固定」與「同一個 action 在各處的版本必須一致」的規則。
// 可寫入的 job (例如自動修正 job) 手上握有能推送的憑證：用 GITHUB_TOKEN 寫入時是刻意保留的 token (存在 .git/config)，
// 用 GitHub App 的安裝 token 推送時，是 checkout 保留的 App token，以及能產生這個 token 的私鑰 (job 引用了私鑰的 secret，GITHUB_TOKEN 本身已降為唯讀)；
// 之後才執行第三方 action。第三方 action 的 tag 與分支可以被移動或覆寫，上游被入侵時，那個步驟就讀得到憑證、能推送到本 repo 的任何分支；commit SHA 不會被移動。
// 同樣寫成不需要 *testing.T 的純函式 (回傳問題清單，空清單代表通過)，名稱以 require 開頭的函式負責載入 workflow 並把問題轉成測試失敗。

// commitSHAPattern 比對 40 碼小寫十六進位的 git commit SHA；整段文字都必須符合，所以 39 碼、41 碼與大寫的十六進位都不算。
var commitSHAPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// dockerDigestPattern 比對固定 docker 映像用的 digest：sha256: 加 64 碼小寫十六進位；整段文字都必須符合。
var dockerDigestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// officialActionPrefix 是 GitHub 官方 action (actions/checkout、actions/setup-go 等) 在步驟 uses 的開頭，這些 action 可以維持版本 tag；
// 含斜線才不會誤認名稱只是前綴相似的第三方 action (例如 actions-xxx/checkout)。
const officialActionPrefix = "actions/"

// localActionPrefix 是 repo 內本地 action 在步驟 uses 的開頭 (例如 ./.github/actions/xxx)；
// 它的內容就在這個 repo 裡、跟著 commit 走，不需要版本。
const localActionPrefix = "./"

// dockerActionPrefix 是直接以 docker 映像當 action 的 uses 開頭 (docker://映像名稱@sha256:...)。
const dockerActionPrefix = "docker://"

// unpinnedActionReason 是「第三方 action 沒有以 commit SHA 固定」失敗訊息共用的原因說明。
const unpinnedActionReason = "tag 與分支都可以被移動或覆寫，上游被入侵時，可寫入的 job (permissions 有 write，或讀得到 App 私鑰) 手上握有寫入用的憑證 (保留在 .git/config 的 token、能產生寫入 token 的私鑰，或以 id-token: write 換到的 AWS 部署權限)，這個步驟就讀得到它、能推送到本 repo 或改動雲端資源；commit SHA 不會被移動"

// isWritableJob 判斷一個 job 是不是「可寫入的 job」：workflowGrants 是 workflow 層級的 permissions，jobGrants 是 job 層級的 (沒寫時傳 nil)，
// readsPrivateKey 表示這個 job 讀不讀得到 App 的私鑰 (見 jobReadsPrivateKey)。
// job 層級有任何一項權限是 write 就算；workflow 層級有任何一項是 write 時，所有 job 都算 (防呆：
// 這代表預設就能寫入，即使某個 job 自己又寫了唯讀的 permissions，也保守地當作可寫入)；
// 讀得到 App 私鑰的 job 也算：GITHUB_TOKEN 降為唯讀之後，自動修正 job 的 permissions 沒有 write，
// 但它拿得到私鑰，就能產生可以推送到本 repo 任何分支的 App token，風險和有 write 權限相同。
func isWritableJob(workflowGrants, jobGrants map[string]string, readsPrivateKey bool) bool {
	return len(writeGrants(workflowGrants)) > 0 || len(writeGrants(jobGrants)) > 0 || readsPrivateKey
}

// unpinnedActionProblems 檢查步驟清單裡每個步驟的 uses，回傳所有不符之處 (全部符合時是空清單)：
//   - 沒有 uses (只有 run 的步驟)、以 officialActionPrefix 開頭 (GitHub 官方 action)、以 localActionPrefix 開頭 (repo 內的本地 action) 的步驟不檢查；
//   - 其他都算第三方 action：@ 後面的版本必須是 40 碼小寫十六進位的 commit SHA，沒有 @、是 tag (v10.4.2、v10)、分支 (main)、
//     長度不是 40 碼或含大寫都算問題；
//   - docker:// 開頭的映像必須以 @sha256: 加 64 碼小寫十六進位的 digest 固定，只寫 tag 或沒寫版本都算問題。
//
// 第幾個步驟以步驟在清單裡的位置判斷；訊息裡印出的內容都先遮蔽 6 位以上的連續數字 (docker 映像的網址可能含 AWS 帳號 ID)。
func unpinnedActionProblems(steps []stepView) []string {
	var problems []string
	for index, step := range steps {
		uses := step.Uses
		if uses == "" || strings.HasPrefix(uses, officialActionPrefix) || strings.HasPrefix(uses, localActionPrefix) {
			continue
		}

		action, ref, hasRef := strings.Cut(uses, "@")
		wanted, pinned := "40 碼小寫十六進位的 commit SHA", commitSHAPattern.MatchString(ref)
		if strings.HasPrefix(uses, dockerActionPrefix) {
			wanted, pinned = "sha256: 加 64 碼小寫十六進位的 digest", dockerDigestPattern.MatchString(ref)
		}
		if pinned {
			continue
		}

		if !hasRef {
			problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 使用第三方 action %s，沒有寫版本，必須在名稱後面加 @ 與 %s：%s", index+1, step.Name, redactDigits(action), wanted, unpinnedActionReason))
			continue
		}
		problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 使用第三方 action %s，版本寫成 %q，必須改成 %s：%s", index+1, step.Name, redactDigits(action), redactDigits(ref), wanted, unpinnedActionReason))
	}
	return problems
}

// requireWriteJobsPinThirdPartyActions 確認 workflow 裡每個「可寫入的 job」(見 isWritableJob：job 層級或 workflow 層級的 permissions 有 write，
// 或 job 讀得到 App 的私鑰，也就是 job 底下的文字引用了 secret AUTOFIX_APP_PRIVATE_KEY 或整包取用 secrets；workflow 層級讀得到私鑰時所有 job 都算)，
// 它的第三方 action 都以 commit SHA 固定 (見 unpinnedActionProblems)；既沒有 write 也讀不到私鑰的唯讀 job 不檢查。
// 整份 workflow 找不到任何可寫入的 job 時也算失敗，避免掃描範圍不對、檢查等於沒有做。
// 呼叫 repo 內 reusable workflow 的 job (uses 以 localActionPrefix 開頭) 沒有 steps，它呼叫的 workflow 由那個檔案自己的測試檢查，這裡略過；
// 其他沒有 steps 的可寫入 job (例如呼叫別的 repo 的 workflow) 會讓測試立刻失敗，不會悄悄略過。
func requireWriteJobsPinThirdPartyActions(t *testing.T, workflow *contract.Workflow) {
	t.Helper()
	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("%s 取得 job 清單失敗：%v", workflow.Path, err)
	}
	workflowGrants, _ := permissionsOf(t, workflow.Document, workflow.Path+" 的 workflow 層級")

	// workflow 層級 (jobs 以外) 讀得到私鑰時，所有 job 都會拿到，和 workflow 層級有 write 一樣，所有 job 都算可寫入
	workflowReadsKey := jobReadsPrivateKey(workflowLevelTexts(workflow))

	writable := 0
	for _, name := range names {
		job := mustJob(t, workflow, name)
		jobGrants, _ := permissionsOf(t, job, "job "+name)
		if !isWritableJob(workflowGrants, jobGrants, workflowReadsKey || jobReadsPrivateKey(allTexts(job))) {
			continue
		}
		writable++
		if uses, _ := textAt(job, "uses"); strings.HasPrefix(uses, localActionPrefix) {
			continue
		}
		for _, problem := range unpinnedActionProblems(jobSteps(t, job, name)) {
			t.Errorf("job %s：%s", name, problem)
		}
	}
	if writable == 0 {
		t.Errorf("%s 找不到任何可寫入的 job (job 層級或 workflow 層級的 permissions 有 write，或 job 讀得到 App 的私鑰 %s)：掃描範圍不對的話，第三方 action 是否以 commit SHA 固定的檢查等於沒有做", workflow.Path, autofixPrivateKeySecret)
	}
}

// deploymentWorkflowFiles 是直接引用 action、而且持有部署、發版或寫入 repo 權限的 workflow；
// 四份會推回修正的 CI 由各自的測試檢查，各 CD 只呼叫這裡的 deploy-component.yml 與 release-component.yml。
var deploymentWorkflowFiles = []string{backendDeployWorkflowFile, deployTestFile, releaseComponentFile, deployWebFile, "pr-ai-review.yml"}

// TestDeploymentWorkflowsPinThirdPartyActions 確認持有部署、發版或寫入 repo 權限的 job，第三方 action 都以 commit SHA 固定：
// aws-actions/configure-aws-credentials 與 aws-actions/amazon-ecr-login 所在的 deploy job 拿得到 AWS 的部署權限，tag 被移動時，換掉的程式也拿得到。
func TestDeploymentWorkflowsPinThirdPartyActions(t *testing.T) {
	for _, file := range deploymentWorkflowFiles {
		t.Run(file, func(t *testing.T) { requireWriteJobsPinThirdPartyActions(t, loadWorkflowFile(t, file)) })
	}
}

// TestDeploymentAwsActionsSameRef 確認各個部署用的 AWS action 版本相同：
// 升級時一起改，測試環境 (deploy-test.yml) 驗證過的版本才是正式環境 (deploy-component.yml 與發布網站的 deploy-web.yml) 用的版本。
func TestDeploymentAwsActionsSameRef(t *testing.T) {
	// deployJobs 是取得 AWS 權限的 job (workflow 檔名 -> job 名稱)
	deployJobs := map[string]string{backendDeployWorkflowFile: "deploy", deployTestFile: "deploy", deployWebFile: deployWebPublishJob}
	// wantFiles 是每個 action 必須各出現一次的 workflow；網站沒有映像，不登入 ECR
	wantFiles := map[string][]string{
		"aws-actions/configure-aws-credentials": {backendDeployWorkflowFile, deployTestFile, deployWebFile},
		"aws-actions/amazon-ecr-login":          {backendDeployWorkflowFile, deployTestFile},
	}
	for action, files := range wantFiles {
		// usages 是這些 workflow 的部署 job 使用這個 action 的紀錄
		var usages []actionUsage
		for _, file := range files {
			job := deployJobs[file]
			usages = append(usages, actionUsagesIn(file+" 的 "+job, jobSteps(t, mustJob(t, loadWorkflowFile(t, file), job), job), action+"@")...)
		}
		if len(usages) != len(files) {
			t.Errorf("%s 必須在 %q 各出現一次，實際共 %d 次", action, files, len(usages))
		}
		for _, problem := range actionRefMismatchProblems(action, usages) {
			t.Error(problem)
		}
	}
}

// actionUsage 是某個 job 裡一個步驟使用某個 action 的紀錄，用來比對同一個 action 在各處的版本是否一致。
type actionUsage struct {
	// Job 是步驟所在的 job 名稱。
	Job string
	// Number 是步驟在 job 裡的順序，從 1 開始 (第幾個步驟)。
	Number int
	// StepName 是步驟的 name，沒有寫時是空字串。
	StepName string
	// Uses 是步驟 uses 的完整內容 (含 @ 後面的版本，不含行尾的 YAML 註解)。
	Uses string
}

// actionUsagesIn 回傳步驟清單裡 uses 以 actionPrefix 開頭的步驟，依清單順序；jobName 是這份步驟清單所在的 job 名稱。
// actionPrefix 要含 @ (例如 astral-sh/setup-uv@)，才不會誤認名稱只是前綴相同的其他 action；run 裡提到的名稱不算。
func actionUsagesIn(jobName string, steps []stepView, actionPrefix string) []actionUsage {
	var usages []actionUsage
	for index, step := range steps {
		if strings.HasPrefix(step.Uses, actionPrefix) {
			usages = append(usages, actionUsage{Job: jobName, Number: index + 1, StepName: step.Name, Uses: step.Uses})
		}
	}
	return usages
}

// actionRefMismatchProblems 檢查同一個 action (actionName，只用在失敗訊息) 在各處的使用紀錄，回傳不符之處 (全部符合時是空清單)：
// 至少要有一處使用，而且每一處的 uses 都必須完全相同 (版本也一樣)，同一個 job 裡有兩處不同也算；
// 升級時必須一起改，只升級其中一處會讓同一份 workflow 同時存在不同版本的 action。
// 不一致時，訊息依紀錄的順序列出每一處的 job、步驟與 uses (先遮蔽 6 位以上的連續數字)。
func actionRefMismatchProblems(actionName string, usages []actionUsage) []string {
	if len(usages) == 0 {
		return []string{fmt.Sprintf("沒有任何步驟使用 %s：掃描範圍不對的話，各處版本是否一致的檢查等於沒有做", actionName)}
	}
	distinct := map[string]bool{}
	places := make([]string, 0, len(usages))
	for _, usage := range usages {
		distinct[usage.Uses] = true
		places = append(places, fmt.Sprintf("job %s 的第 %d 個步驟 (%s) 是 %q", usage.Job, usage.Number, usage.StepName, redactDigits(usage.Uses)))
	}
	if len(distinct) == 1 {
		return nil
	}
	return []string{fmt.Sprintf("%s 在各處的寫法必須完全相同 (升級時要一起改，只升級其中一處會讓同一份 workflow 同時存在不同版本的 action)，目前有 %d 種不同的寫法：%s", actionName, len(distinct), strings.Join(places, "；"))}
}

// requireSameActionRef 確認 workflow 裡每個 job 的每個 uses 以 actionPrefix 開頭的步驟，uses 都完全相同，而且至少有一處 (見 actionRefMismatchProblems)；
// 沒有 steps 的 job (例如呼叫 reusable workflow 的 job) 略過。actionPrefix 要含 @，例如 astral-sh/setup-uv@。
func requireSameActionRef(t *testing.T, workflow *contract.Workflow, actionPrefix string) {
	t.Helper()
	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("%s 取得 job 清單失敗：%v", workflow.Path, err)
	}
	var usages []actionUsage
	for _, name := range names {
		job := mustJob(t, workflow, name)
		if _, hasSteps := contract.Lookup(job, "steps"); !hasSteps {
			continue
		}
		usages = append(usages, actionUsagesIn(name, jobSteps(t, job, name), actionPrefix)...)
	}
	for _, problem := range actionRefMismatchProblems(strings.TrimSuffix(actionPrefix, "@"), usages) {
		t.Errorf("%s：%s", workflow.Path, problem)
	}
}

// TestIsWritableJob 確認「可寫入的 job」的判斷：job 層級有任何一項權限是 write (不只 contents) 就算；
// workflow 層級有任何一項是 write 時所有 job 都算 (即使 job 自己另外寫了唯讀的 permissions)；
// 讀得到 App 私鑰的 job 也算 (即使 permissions 只有 read，GITHUB_TOKEN 降為唯讀後的自動修正 job 就是這樣)；
// 只有 read 與 none、沒有任何權限設定，而且讀不到私鑰的都不算。
func TestIsWritableJob(t *testing.T) {
	cases := []struct {
		// name 是案例名稱，只用在失敗訊息。
		name string
		// workflowGrants 是 workflow 層級的 permissions。
		workflowGrants map[string]string
		// jobGrants 是 job 層級的 permissions，沒寫時是 nil。
		jobGrants map[string]string
		// readsPrivateKey 表示這個 job 讀不讀得到 App 的私鑰。
		readsPrivateKey bool
		// want 是預期這個 job 是否算可寫入。
		want bool
	}{
		{"job 層級的 contents: write", contentsReadOnly, contentsWriteOnly, false, true},
		{"job 層級的其他權限是 write", contentsReadOnly, map[string]string{"id-token": "write"}, false, true},
		{"job 層級 read 與 write 並存", contentsReadOnly, map[string]string{"contents": "read", "pull-requests": "write"}, false, true},
		{"workflow 層級是 write，job 沒有寫 permissions (繼承)", contentsWriteOnly, nil, false, true},
		{"workflow 層級是 write，job 自己寫了唯讀 (保守當作可寫入)", contentsWriteOnly, contentsReadOnly, false, true},
		{"job 只有 read，但讀得到 App 私鑰", contentsReadOnly, contentsReadOnly, true, true},
		{"job 沒有寫 permissions，但讀得到 App 私鑰", contentsReadOnly, nil, true, true},
		{"Web 的修正 job (contents: read、packages: read) 讀得到 App 私鑰", map[string]string{"contents": "read", "packages": "read"}, map[string]string{"contents": "read", "packages": "read"}, true, true},
		{"兩邊都沒有權限設定，但讀得到 App 私鑰", nil, nil, true, true},
		{"job 有 write 又讀得到 App 私鑰", contentsReadOnly, contentsWriteOnly, true, true},
		{"workflow 與 job 都只有 read，讀不到私鑰", contentsReadOnly, contentsReadOnly, false, false},
		{"job 沒有寫 permissions，workflow 層級只有 read", contentsReadOnly, nil, false, false},
		{"job 的權限是 none", contentsReadOnly, map[string]string{"contents": "none"}, false, false},
		{"job 是空的 permissions", contentsReadOnly, map[string]string{}, false, false},
		{"兩邊都沒有權限設定", nil, nil, false, false},
	}
	for _, c := range cases {
		if got := isWritableJob(c.workflowGrants, c.jobGrants, c.readsPrivateKey); got != c.want {
			t.Errorf("案例「%s」：workflow 層級 %v、job 層級 %v、讀得到私鑰 %v，預期可寫入是 %v，實際是 %v", c.name, c.workflowGrants, c.jobGrants, c.readsPrivateKey, c.want, got)
		}
	}
}

// TestUnpinnedActionProblems 確認可寫入的 job 的第三方 action 必須以 commit SHA 固定：
// @ 後面是 40 碼小寫十六進位才通過 (子目錄的 action 也一樣)；GitHub 官方的 actions/ 開頭 (版本 tag 即可)、repo 內 ./ 開頭的本地 action、
// 沒有 uses 的步驟 (run 裡提到的名稱不算)、沒有任何步驟，以及以 sha256: digest 固定的 docker:// 映像都通過；
// tag (v10.4.2)、大版本 tag (v10)、分支 (main)、39 碼或 41 碼、大寫十六進位、含非十六進位字元、沒有 @、@ 後面是空的、
// 名稱只是前綴相似的 actions-xxx/ 與 my-actions/ (不是官方)、docker:// 映像沒有 digest 或 digest 不完整都不通過。
func TestUnpinnedActionProblems(t *testing.T) {
	// sha 是測試用的 40 碼 commit SHA，代表以 SHA 固定的正確寫法。
	const sha = "36300bab3f61b84e19f32b6bd26b7897f3c7e951"
	if len(sha) != 40 {
		t.Fatalf("測試用的 commit SHA 必須是 40 碼，實際是 %d 碼", len(sha))
	}
	digest := "sha256:" + strings.Repeat("0123456789abcdef", 4)
	upperDigest := "sha256:" + strings.Repeat("0123456789ABCDEF", 4)

	const (
		// wantSHA 是第三方 action 沒以 SHA 固定時，說明裡必須出現的文字。
		wantSHA = "必須改成 40 碼小寫十六進位的 commit SHA"
		// wantNoRef 是 uses 沒寫 @ 版本時，說明裡必須出現的文字。
		wantNoRef = "沒有寫版本"
		// wantDigest 是 docker:// 映像沒有完整 digest 時，說明裡必須出現的文字。
		wantDigest = "sha256: 加 64 碼小寫十六進位的 digest"
	)
	cases := []stepProblemCase{
		{"第三方 action 以 40 碼 SHA 固定", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv@" + sha}}, ""},
		{"子目錄的 action 以 SHA 固定", []stepView{{Name: "Set up", Uses: "owner/repo/sub/dir@" + sha}}, ""},
		{"GitHub 官方 action 維持版本 tag", []stepView{
			{Name: "Checkout code", Uses: "actions/checkout@v6"},
			{Name: "Set up Go", Uses: "actions/setup-go@v6"},
		}, ""},
		{"repo 內的本地 action 不需要版本", []stepView{{Name: "Local", Uses: "./.github/actions/setup"}}, ""},
		{"只有 run 的步驟，run 裡提到名稱不算", []stepView{{Name: "說明", Run: "echo astral-sh/setup-uv@v10.4.2"}}, ""},
		{"沒有任何步驟", nil, ""},
		{"docker 映像以 digest 固定", []stepView{{Name: "Image", Uses: "docker://ghcr.io/owner/image@" + digest}}, ""},
		{"官方、本地與 SHA 固定的第三方混用", []stepView{
			{Name: "Checkout code", Uses: "actions/checkout@v6"},
			{Name: "Set up uv", Uses: "astral-sh/setup-uv@" + sha},
			{Name: "Local", Uses: "./.github/actions/setup"},
		}, ""},

		{"tag", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv@v10.4.2"}}, `版本寫成 "v10.4.2"`},
		{"大版本 tag", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv@v10"}}, `版本寫成 "v10"`},
		{"分支名稱", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv@main"}}, `版本寫成 "main"`},
		{"39 碼十六進位", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv@" + sha[:39]}}, wantSHA},
		{"41 碼十六進位", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv@" + sha + "0"}}, wantSHA},
		{"大寫十六進位", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv@" + strings.ToUpper(sha)}}, wantSHA},
		{"含非十六進位字元", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv@" + sha[:39] + "g"}}, wantSHA},
		{"沒有 @", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv"}}, wantNoRef},
		{"@ 後面是空的", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv@"}}, `版本寫成 ""`},
		{"SHA 後面還有別的內容", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv@" + sha + "@v10.4.2"}}, wantSHA},
		{"前綴相似的 actions-xxx 不算官方", []stepView{{Name: "Checkout code", Uses: "actions-xxx/checkout@v6"}}, "使用第三方 action actions-xxx/checkout"},
		{"名稱以 actions 結尾的其他組織不算官方", []stepView{{Name: "Checkout code", Uses: "my-actions/checkout@v1"}}, "使用第三方 action my-actions/checkout"},
		{"docker 映像只寫 tag", []stepView{{Name: "Image", Uses: "docker://alpine:3.20"}}, wantDigest},
		{"docker 映像的 digest 不完整", []stepView{{Name: "Image", Uses: "docker://alpine@sha256:abcd"}}, wantDigest},
		{"docker 映像的 digest 是大寫", []stepView{{Name: "Image", Uses: "docker://alpine@" + upperDigest}}, wantDigest},
		{"docker 映像寫 40 碼 SHA 不算 digest", []stepView{{Name: "Image", Uses: "docker://alpine@" + sha}}, wantDigest},
		{"第二個步驟才有問題，指出步驟的位置與名稱", []stepView{
			{Name: "Checkout code", Uses: "actions/checkout@v6"},
			{Name: "Set up uv", Uses: "astral-sh/setup-uv@v10.4.2"},
		}, "第 2 個步驟 (Set up uv)"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, unpinnedActionProblems(c.steps), c.wantProblem)
	}

	// 兩個步驟都沒有固定時，兩個都要回報
	problems := unpinnedActionProblems([]stepView{
		{Name: "Set up uv", Uses: "astral-sh/setup-uv@v10.4.2"},
		{Name: "Set up other", Uses: "owner/other@main"},
	})
	if len(problems) != 2 {
		t.Errorf("兩個第三方 action 都沒有固定時必須回報兩個問題，實際是 %q", problems)
	}

	// 訊息可能印出 docker 映像的網址，6 位以上的連續數字 (AWS 帳號 ID) 必須遮蔽
	problems = unpinnedActionProblems([]stepView{{Name: "Image", Uses: "docker://123456789012.dkr.ecr.ap-northeast-1.amazonaws.com/image:latest"}})
	if len(problems) != 1 || strings.Contains(problems[0], "123456789012") {
		t.Errorf("問題訊息不能印出 6 位以上的連續數字，實際的問題是 %q", problems)
	}
}

// TestActionUsagesIn 確認只挑出 uses 以指定前綴 (含 @) 開頭的步驟，依清單順序，並記下 job 名稱、步驟順序 (從 1 開始) 與 uses 的完整內容；
// 名稱只是前綴相同的其他 action (setup-uv-extra)、run 裡提到的名稱、官方 action 都不算，沒有符合的步驟或沒有任何步驟時是空清單。
func TestActionUsagesIn(t *testing.T) {
	// prefix 是要挑出的 action 名稱前綴 (含 @)。
	const prefix = "astral-sh/setup-uv@"
	steps := []stepView{
		{Name: "Checkout code", Uses: "actions/checkout@v6"},
		{Name: "Set up uv", Uses: "astral-sh/setup-uv@36300bab3f61b84e19f32b6bd26b7897f3c7e951"},
		{Name: "Other", Uses: "astral-sh/setup-uv-extra@v1"},
		{Name: "說明", Run: "echo astral-sh/setup-uv@v10"},
		{Name: "Set up uv again", Uses: "astral-sh/setup-uv@v10.4.2"},
	}
	want := []actionUsage{
		{Job: "lint", Number: 2, StepName: "Set up uv", Uses: "astral-sh/setup-uv@36300bab3f61b84e19f32b6bd26b7897f3c7e951"},
		{Job: "lint", Number: 5, StepName: "Set up uv again", Uses: "astral-sh/setup-uv@v10.4.2"},
	}
	if got := actionUsagesIn("lint", steps, prefix); !slices.Equal(got, want) {
		t.Errorf("必須剛好挑出第 2 與第 5 個步驟：預期 %v，實際是 %v", want, got)
	}
	if got := actionUsagesIn("test", steps[:1], prefix); len(got) != 0 {
		t.Errorf("沒有符合的步驟時必須是空清單，實際是 %v", got)
	}
	if got := actionUsagesIn("test", nil, prefix); len(got) != 0 {
		t.Errorf("沒有任何步驟時必須是空清單，實際是 %v", got)
	}
}

// actionRefCase 是 TestActionRefMismatchProblems 的一組使用紀錄與預期結果。
type actionRefCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// usages 是同一個 action 在各處的使用紀錄。
	usages []actionUsage
	// wantProblem 是預期的問題裡必須含有的文字；空字串表示預期通過。
	wantProblem string
}

// TestActionRefMismatchProblems 確認同一個 action 在各處的版本必須完全相同：每一處的 uses 都相同才通過 (三處相同、只有一處、同一個 job 兩處相同都可以)；
// 其中一處不同 (例如 lint-autofix 改回 tag)、只有 SHA 不同、只差大小寫、各處都不同、同一個 job 兩處不同、完全沒有使用 (掃描範圍不對) 都不通過；
// 不一致時訊息要列出每一處的 job 名稱。
func TestActionRefMismatchProblems(t *testing.T) {
	const (
		// pinned 是以 SHA 固定的寫法，代表各處一致時的正確寫法。
		pinned = "astral-sh/setup-uv@36300bab3f61b84e19f32b6bd26b7897f3c7e951"
		// otherPinned 是以另一個 SHA 固定的寫法，用在只有 SHA 不同的案例。
		otherPinned = "astral-sh/setup-uv@4f1b3a9d8c2e7a6b5d4c3b2a1f0e9d8c7b6a5f4e"
		// tagged 是以版本 tag 引用的寫法，用在有一處改回 tag 的案例。
		tagged = "astral-sh/setup-uv@v10.4.2"
		// wantTwo 是出現兩種寫法時，說明裡必須出現的文字。
		wantTwo = "目前有 2 種不同的寫法"
	)
	// use 回傳指定 job 與步驟順序的使用紀錄，步驟名稱一律是 Set up uv，讓每個案例只寫出 job、順序與 uses
	use := func(job string, number int, uses string) actionUsage {
		return actionUsage{Job: job, Number: number, StepName: "Set up uv", Uses: uses}
	}

	cases := []actionRefCase{
		{"三處完全相同", []actionUsage{use("lint", 3, pinned), use("lint-autofix", 3, pinned), use("test", 3, pinned)}, ""},
		{"只有一處", []actionUsage{use("lint", 3, pinned)}, ""},
		{"同一個 job 兩處相同", []actionUsage{use("lint", 3, pinned), use("lint", 6, pinned)}, ""},

		{"lint-autofix 改回 tag", []actionUsage{use("lint", 3, pinned), use("lint-autofix", 3, tagged), use("test", 3, pinned)}, `job lint-autofix 的第 3 個步驟 (Set up uv) 是 "astral-sh/setup-uv@v10.4.2"`},
		{"只有 lint 換成另一個 SHA", []actionUsage{use("lint", 3, otherPinned), use("lint-autofix", 3, pinned), use("test", 3, pinned)}, wantTwo},
		{"只有 test 不同", []actionUsage{use("lint", 3, pinned), use("lint-autofix", 3, pinned), use("test", 3, tagged)}, wantTwo},
		{"只差大小寫", []actionUsage{use("lint", 3, pinned), use("test", 3, strings.ToUpper(pinned))}, wantTwo},
		{"同一個 job 兩處不同", []actionUsage{use("lint", 3, pinned), use("lint", 6, tagged)}, wantTwo},
		{"各處都不同", []actionUsage{use("lint", 3, pinned), use("lint-autofix", 3, otherPinned), use("test", 3, tagged)}, "目前有 3 種不同的寫法"},
		{"完全沒有使用", nil, "沒有任何步驟使用 astral-sh/setup-uv"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, actionRefMismatchProblems("astral-sh/setup-uv", c.usages), c.wantProblem)
	}

	// 不一致時，每一處的 job 名稱都要列在同一則訊息裡，才看得出該改哪裡
	problems := actionRefMismatchProblems("astral-sh/setup-uv", []actionUsage{use("lint", 3, pinned), use("lint-autofix", 3, tagged), use("test", 3, pinned)})
	if len(problems) != 1 {
		t.Fatalf("不一致時必須剛好一個問題，實際是 %q", problems)
	}
	for _, job := range []string{"job lint ", "job lint-autofix ", "job test "} {
		if !strings.Contains(problems[0], job) {
			t.Errorf("不一致的訊息必須列出每一處 (含 %q)，實際的訊息是 %q", job, problems[0])
		}
	}
}
