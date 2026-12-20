package workflows

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// 這個檔案放「映像建置」這一類的 CI workflow 檢查規則：
// 只建置映像的 job 權限必須唯讀、不能用 secrets 與 vars、不能登入映像倉庫或推送，
// 而且整個 job 只能有一個 docker build、帶指定的選項。
// Backend CI 與 Backend Go CI 共用，每條規則都有對應的表格測試。

// registryActionPrefixes 是「登入映像倉庫、取得 AWS 權限或推送映像」的 action (uses 的開頭)；
// 只建置映像的 job 不能使用它們，否則即使 run 裡沒有 docker login 與 docker push，也能經由 action 登入或推送。
var registryActionPrefixes = []string{
	"docker/login-action@",
	"docker/build-push-action@",
	"aws-actions/amazon-ecr-login@",
	"aws-actions/configure-aws-credentials@",
}

// dockerBuildSetting 描述只建置映像的 job，docker build 必須帶的一個選項與它的值。
type dockerBuildSetting struct {
	// Option 是選項名稱，例如 --platform。
	Option string
	// Value 是選項必須有的值，每一次出現的值都必須等於它。
	Value string
	// Reason 是為什麼必須這樣設定，會寫進失敗訊息。
	Reason string
}

// requiredDockerBuildSettings 是只建置映像的 job，docker build 必須帶的三個選項。
// 和 Backend CD 與 Backend Go CD 共用的部署 workflow (deploy-component.yml) 的建置旗標相同，
// 所以 CI 建出來的映像和正式部署的是同一種形式。
var requiredDockerBuildSettings = []dockerBuildSetting{
	{Option: "--provenance", Value: "false", Reason: "Lambda 只接受單一映像，新版 Docker (BuildKit) 預設附加的 provenance 會讓映像變成 manifest list"},
	{Option: "--sbom", Value: "false", Reason: "Lambda 只接受單一映像，新版 Docker (BuildKit) 預設附加的 SBOM 會讓映像變成 manifest list"},
	{Option: "--platform", Value: "linux/amd64", Reason: "必須指定 linux/amd64，才會建出和正式部署相同架構的映像"},
}

// optionValues 回傳指令裡所有以 names 其中之一指定的選項值，順序和指令裡寫的相同；沒有時回傳 nil。
// 兩種寫法都認得：選項與值分開 (--platform linux/amd64、-f Dockerfile)，以及以 = 連接 (--platform=linux/amd64)；
// 選項是最後一個 token (後面沒有值) 時，值記為空字串。
// 不處理短選項與值直接黏在一起的寫法 (-fDockerfile) 或多個短選項合併 (-qf)，遇到這類寫法時檢查會失敗 (找不到選項)，不會被放行。
func optionValues(command []string, names ...string) []string {
	var values []string
	for index, token := range command {
		for _, name := range names {
			switch {
			case token == name:
				if index+1 < len(command) {
					values = append(values, command[index+1])
				} else {
					values = append(values, "")
				}
			case strings.HasPrefix(token, name+"="):
				values = append(values, strings.TrimPrefix(token, name+"="))
			}
		}
	}
	return values
}

// dockerInvocations 回傳 run 裡每個 docker 指令從 docker 開始的 token (docker 前面的 sudo 之類不留)，
// 每個指令只看第一個 docker；判斷 docker 的方式與 dockerCommandsOutsideAllowlist 相同 (isDockerProgram)。
func dockerInvocations(run string) [][]string {
	var invocations [][]string
	for _, command := range shellCommands(run) {
		if index := slices.IndexFunc(command, isDockerProgram); index >= 0 {
			invocations = append(invocations, command[index:])
		}
	}
	return invocations
}

// isDockerBuild 判斷一個從 docker 開始的指令是不是 docker build：第一個 token 去掉反引號後，程式名稱 (用 programName，含路徑的寫法 /usr/bin/docker 也認得)
// 必須剛好是 docker，所以名稱只是以 docker 結尾的其他程式 (nvidia-docker、podman-docker) 與 docker-compose 都不算；
// 第二個 token 必須直接是 build，所以 docker buildx build 與先接全域選項的寫法 (docker -H 位址 build) 也不算。
func isDockerBuild(invocation []string) bool {
	return len(invocation) >= 2 && programName(strings.Trim(invocation[0], "`")) == "docker" && invocation[1] == "build"
}

// isImageExportOption 判斷 docker build 的一個參數是不是會把映像推送或匯出到別處的選項：
// --push、--output (含 = 連接值的寫法)，以及短選項 -o (含值黏在一起的寫法)。
func isImageExportOption(argument string) bool {
	return argument == "--push" || strings.HasPrefix(argument, "--push=") ||
		argument == "--output" || strings.HasPrefix(argument, "--output=") ||
		(strings.HasPrefix(argument, "-o") && !strings.HasPrefix(argument, "--"))
}

// describeOptionValues 把 optionValues 的結果轉成失敗訊息用的描述：沒有值代表指令沒有帶這個選項，否則列出實際看到的值 (遮蔽 6 位以上的連續數字)。
func describeOptionValues(values []string) string {
	if len(values) == 0 {
		return "沒有帶這個選項"
	}
	return "的值是 " + redactCommand(values)
}

// dockerBuildArgumentProblems 檢查一個 docker build 指令 (arguments 是 build 後面的參數) 的建置參數，回傳所有不符之處：
// requiredDockerBuildSettings 的每個選項都要有而且值正確；-f (或 --file) 必須指定 dockerfile；
// 建置目錄 buildDirectory 必須是最後一個參數；不能帶 --push、--output、-o。stepName 只用在失敗訊息。
func dockerBuildArgumentProblems(stepName string, arguments []string, dockerfile, buildDirectory string) []string {
	var problems []string
	for _, setting := range requiredDockerBuildSettings {
		values := optionValues(arguments, setting.Option)
		if len(values) > 0 && !slices.ContainsFunc(values, func(value string) bool { return value != setting.Value }) {
			continue
		}
		problems = append(problems, fmt.Sprintf("步驟 %q 的 docker build 必須帶 %s=%s (%s)，實際%s", stepName, setting.Option, setting.Value, setting.Reason, describeOptionValues(values)))
	}

	files := optionValues(arguments, "-f", "--file")
	if len(files) == 0 || slices.ContainsFunc(files, func(file string) bool { return file != dockerfile }) {
		problems = append(problems, fmt.Sprintf("步驟 %q 的 docker build 必須以 -f %s 指定 Dockerfile，才會建置到正式部署用的那一個，實際%s", stepName, dockerfile, describeOptionValues(files)))
	}

	switch {
	case len(arguments) == 0:
		problems = append(problems, fmt.Sprintf("步驟 %q 的 docker build 沒有任何參數，必須以 %s 當最後一個參數指定建置目錄", stepName, buildDirectory))
	case arguments[len(arguments)-1] != buildDirectory:
		problems = append(problems, fmt.Sprintf("步驟 %q 的 docker build 必須以 %s 當最後一個參數指定建置目錄，實際的最後一個參數是 %q", stepName, buildDirectory, redactDigits(arguments[len(arguments)-1])))
	}

	for _, argument := range arguments {
		if isImageExportOption(argument) {
			problems = append(problems, fmt.Sprintf("步驟 %q 的 docker build 帶了 %q：它會把建好的映像推送或匯出到別處，這個 job 只能把映像留在 runner 上", stepName, redactDigits(argument)))
		}
	}
	return problems
}

// dockerBuildOnlyProblems 檢查「只建置映像、不推送」的 job 的步驟，回傳所有不符之處 (全部符合時是空清單)：
// 不能使用 registryActionPrefixes 的 action；每個 docker 指令的子指令都必須是 build
// (所以 docker push、login、save、run、buildx 都不行)；整個 job 剛好一個 docker build，
// 而且它的參數符合 dockerBuildArgumentProblems 的規定 (dockerfile 是 -f 指定的 Dockerfile，buildDirectory 是建置目錄)。
func dockerBuildOnlyProblems(steps []stepView, dockerfile, buildDirectory string) []string {
	var problems []string
	builds := 0
	for _, step := range steps {
		for _, prefix := range registryActionPrefixes {
			if strings.HasPrefix(step.Uses, prefix) {
				problems = append(problems, fmt.Sprintf("步驟 %q 使用了 %s：這個 job 不登入映像倉庫、不取得 AWS 權限，也不推送映像", step.Name, step.Uses))
			}
		}
		for _, invocation := range dockerInvocations(step.Run) {
			if !isDockerBuild(invocation) {
				problems = append(problems, fmt.Sprintf("步驟 %q 執行了 %s：這個 job 只能建置映像，不能推送、登入、存成檔案或執行容器，docker 指令只能是 docker build (例如推送映像需要 ECR 權限，CI 的 image job 只能建置)", step.Name, redactCommand(invocation)))
				continue
			}
			builds++
			problems = append(problems, dockerBuildArgumentProblems(step.Name, invocation[2:], dockerfile, buildDirectory)...)
		}
	}
	switch {
	case builds == 0:
		problems = append(problems, "沒有任何 docker build 指令：這個 job 必須建置映像，否則等於沒有檢查 Dockerfile 與依賴")
	case builds > 1:
		problems = append(problems, fmt.Sprintf("這個 job 必須剛好有一個 docker build 指令，實際有 %d 個", builds))
	}
	return problems
}

// requireImageBuildOnly 確認 workflow 裡 jobName 這個 job 只建置映像、不推送：
// permissions 剛好是 contents: read (所以沒有 id-token，拿不到 AWS 權限)；沒有 environment；
// job 內任何文字都不引用 secrets. 或 vars.；checkout 不保存憑證 (見 checkoutProblems)；
// 步驟符合 dockerBuildOnlyProblems 的規定 (dockerfile 是 -f 指定的 Dockerfile，buildDirectory 是建置目錄)。
func requireImageBuildOnly(t *testing.T, workflow *contract.Workflow, jobName, dockerfile, buildDirectory string) {
	t.Helper()
	job := mustJob(t, workflow, jobName)

	grants, present := permissionsOf(t, job, "job "+jobName)
	if !present || !maps.Equal(grants, contentsReadOnly) {
		t.Errorf("job %s 的 permissions 必須剛好是 contents: read (沒有 id-token，拿不到 AWS 權限，也不能寫入)，實際是 %v (有宣告：%v)", jobName, grants, present)
	}
	if _, has := contract.Lookup(job, "environment"); has {
		t.Errorf("job %s 不能宣告 environment：它只建置映像，不部署任何東西", jobName)
	}
	for _, text := range allTexts(job) {
		if strings.Contains(text, "secrets.") || strings.Contains(text, "vars.") {
			t.Errorf("job %s 不能讀取 secret 或 variable (%q)：它只建置映像，不需要任何機密或設定值", jobName, redactDigits(text))
		}
	}

	steps := jobSteps(t, job, jobName)
	for _, problem := range checkoutProblems(steps) {
		t.Errorf("job %s：%s", jobName, problem)
	}
	for _, problem := range dockerBuildOnlyProblems(steps, dockerfile, buildDirectory) {
		t.Errorf("job %s：%s", jobName, problem)
	}
}

// optionValuesCase 是 TestOptionValues 的一組指令與預期結果。
type optionValuesCase struct {
	// command 是指令的 token。
	command []string
	// names 是要找的選項名稱。
	names []string
	// want 是預期取得的值。
	want []string
}

// TestOptionValues 確認選項值的取法：選項與值分開寫、以 = 連接兩種寫法都認得，多次出現時依序全部回傳，
// 多個名稱 (-f 與 --file) 一起找；選項在最後面沒有值時回傳空字串；名稱只是前綴相同的其他選項不算，沒有時回傳 nil。
func TestOptionValues(t *testing.T) {
	cases := []optionValuesCase{
		{[]string{"docker", "build", "--platform", "linux/amd64", "."}, []string{"--platform"}, []string{"linux/amd64"}},
		{[]string{"docker", "build", "--platform=linux/arm64", "."}, []string{"--platform"}, []string{"linux/arm64"}},
		{[]string{"--platform", "linux/amd64", "--platform=linux/arm64"}, []string{"--platform"}, []string{"linux/amd64", "linux/arm64"}},
		{[]string{"-f", "a/Dockerfile", "--file=b/Dockerfile", "--file", "c/Dockerfile"}, []string{"-f", "--file"}, []string{"a/Dockerfile", "b/Dockerfile", "c/Dockerfile"}},
		{[]string{"docker", "build", "--platform"}, []string{"--platform"}, []string{""}},
		{[]string{"--platform-extra=1", "--platformx", "linux/arm64"}, []string{"--platform"}, nil},
		{[]string{"docker", "build", "."}, []string{"--platform"}, nil},
		{nil, []string{"--platform"}, nil},
	}
	for _, c := range cases {
		if got := optionValues(c.command, c.names...); !slices.Equal(got, c.want) {
			t.Errorf("optionValues(%q, %q)：預期 %q，實際是 %q", c.command, c.names, c.want, got)
		}
	}
}

// dockerBuildOnlyCase 是 TestDockerBuildOnlyProblems 的一組步驟與預期結果。
type dockerBuildOnlyCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// steps 是 job 的步驟。
	steps []stepView
	// wantProblem 是預期的問題裡必須含有的文字；空字串表示預期通過。
	wantProblem string
}

// dockerBuildStep 回傳只有一個步驟、內容是 run 的步驟清單，讓 TestDockerBuildOnlyProblems 的案例寫得簡短。
func dockerBuildStep(run string) []stepView {
	return []stepView{{Name: "Build image", Run: run}}
}

// TestDockerBuildOnlyProblems 確認「只建置映像、不推送」的規則 (Dockerfile 是 apps/backend/Dockerfile，建置目錄是 apps/backend)：
// 一個帶 --provenance=false、--sbom=false、--platform linux/amd64、-f Dockerfile、以建置目錄結尾的 docker build 才通過
// (反斜線換行、--選項=值、--選項 值兩種寫法與多餘的 -t 都可以)；
// 缺少或寫錯任何一個建置選項、帶 --push、--output、-o、docker 的子指令不是 build (push、login、save、run、buildx build、
// docker-compose、先接全域選項)、兩個 docker build、沒有 docker build、使用登入或推送映像的 action 都不通過。
func TestDockerBuildOnlyProblems(t *testing.T) {
	// dockerfile 是 docker build 的 -f 預期指定的 Dockerfile。
	const dockerfile = "apps/backend/Dockerfile"
	// directory 是 docker build 預期的建置目錄。
	const directory = "apps/backend"
	// canonical 是符合所有規則的標準 docker build 指令。
	const canonical = "docker build \\\n  --provenance=false \\\n  --sbom=false \\\n  --platform linux/amd64 \\\n  -f apps/backend/Dockerfile \\\n  apps/backend"
	cases := []dockerBuildOnlyCase{
		{"正式的寫法 (反斜線換行)", dockerBuildStep(canonical), ""},
		{"全寫在同一行", dockerBuildStep("docker build --provenance=false --sbom=false --platform linux/amd64 -f apps/backend/Dockerfile apps/backend"), ""},
		{"--platform= 連接的寫法", dockerBuildStep("docker build --provenance=false --sbom=false --platform=linux/amd64 -f apps/backend/Dockerfile apps/backend"), ""},
		{"選項與值分開的寫法與 --file", dockerBuildStep("docker build --provenance false --sbom false --platform linux/amd64 --file apps/backend/Dockerfile apps/backend"), ""},
		{"選項順序不同、多一個 -t 標籤", dockerBuildStep("docker build -t backend:ci -f apps/backend/Dockerfile --platform linux/amd64 --sbom=false --provenance=false apps/backend"), ""},
		{"前面有其他指令", dockerBuildStep("set -euo pipefail\n" + canonical), ""},
		{"缺 --sbom=false", dockerBuildStep("docker build --provenance=false --platform linux/amd64 -f apps/backend/Dockerfile apps/backend"), "--sbom=false"},
		{"缺 --provenance=false", dockerBuildStep("docker build --sbom=false --platform linux/amd64 -f apps/backend/Dockerfile apps/backend"), "--provenance=false"},
		{"--sbom=true", dockerBuildStep("docker build --provenance=false --sbom=true --platform linux/amd64 -f apps/backend/Dockerfile apps/backend"), "--sbom=false"},
		{"--provenance=mode=max", dockerBuildStep("docker build --provenance=mode=max --sbom=false --platform linux/amd64 -f apps/backend/Dockerfile apps/backend"), "--provenance=false"},
		{"--platform linux/arm64", dockerBuildStep("docker build --provenance=false --sbom=false --platform linux/arm64 -f apps/backend/Dockerfile apps/backend"), "--platform=linux/amd64"},
		{"沒有 --platform", dockerBuildStep("docker build --provenance=false --sbom=false -f apps/backend/Dockerfile apps/backend"), "--platform=linux/amd64"},
		{"--platform 同時有 amd64 與 arm64", dockerBuildStep("docker build --provenance=false --sbom=false --platform linux/amd64 --platform=linux/arm64 -f apps/backend/Dockerfile apps/backend"), "--platform=linux/amd64"},
		{"-f 指到別的 Dockerfile", dockerBuildStep("docker build --provenance=false --sbom=false --platform linux/amd64 -f apps/backend-go/Dockerfile apps/backend"), "必須以 -f apps/backend/Dockerfile"},
		{"沒有 -f", dockerBuildStep("docker build --provenance=false --sbom=false --platform linux/amd64 apps/backend"), "必須以 -f apps/backend/Dockerfile"},
		{"建置目錄不對", dockerBuildStep("docker build --provenance=false --sbom=false --platform linux/amd64 -f apps/backend/Dockerfile ."), "最後一個參數"},
		{"建置目錄後面還有選項", dockerBuildStep("docker build --provenance=false --sbom=false --platform linux/amd64 -f apps/backend/Dockerfile apps/backend --quiet"), "最後一個參數"},
		{"沒有任何參數", dockerBuildStep("docker build"), "沒有任何參數"},
		{"--push", dockerBuildStep(canonical + " --push"), "--push"},
		{"--push=true", dockerBuildStep("docker build --push=true --provenance=false --sbom=false --platform linux/amd64 -f apps/backend/Dockerfile apps/backend"), "--push=true"},
		{"--output 推到倉庫", dockerBuildStep("docker build --output type=registry --provenance=false --sbom=false --platform linux/amd64 -f apps/backend/Dockerfile apps/backend"), "\"--output\""},
		{"--output= 存成檔案", dockerBuildStep("docker build --output=type=tar,dest=image.tar --provenance=false --sbom=false --platform linux/amd64 -f apps/backend/Dockerfile apps/backend"), "推送或匯出"},
		{"-o 匯出", dockerBuildStep("docker build -o type=local,dest=out --provenance=false --sbom=false --platform linux/amd64 -f apps/backend/Dockerfile apps/backend"), "\"-o\""},
		{"多了 docker push", dockerBuildStep(canonical + "\ndocker push \"$IMAGE\""), "\"docker\" \"push\""},
		{"多了 docker login", dockerBuildStep("docker login --username AWS --password-stdin \"$REGISTRY\"\n" + canonical), "\"docker\" \"login\""},
		{"多了 docker save", dockerBuildStep(canonical + "\ndocker save backend:ci -o image.tar"), "\"docker\" \"save\""},
		{"多了 docker run", dockerBuildStep(canonical + "\ndocker run --rm backend:ci"), "\"docker\" \"run\""},
		{"docker buildx build", dockerBuildStep("docker buildx build --provenance=false --sbom=false --platform linux/amd64 -f apps/backend/Dockerfile apps/backend"), "\"docker\" \"buildx\""},
		{"docker-compose build", dockerBuildStep("docker-compose build"), "\"docker-compose\" \"build\""},
		{"先接全域選項", dockerBuildStep("docker -H tcp://example.invalid:2375 build --provenance=false --sbom=false --platform linux/amd64 -f apps/backend/Dockerfile apps/backend"), "\"-H\""},
		{"以 && 接 docker push", dockerBuildStep(canonical + " && docker push \"$IMAGE\""), "\"docker\" \"push\""},
		{"兩個 docker build", dockerBuildStep(canonical + "\n" + canonical), "剛好有一個 docker build"},
		{"沒有 docker 指令", dockerBuildStep("echo 只是說明"), "沒有任何 docker build"},
		{"docker build 只出現在註解", dockerBuildStep("# docker build ."), "沒有任何 docker build"},
		{"沒有任何步驟", nil, "沒有任何 docker build"},
		{"使用 docker/login-action", append([]stepView{{Name: "Login", Uses: "docker/login-action@v3"}}, dockerBuildStep(canonical)...), "docker/login-action@v3"},
		{"使用 docker/build-push-action", []stepView{{Name: "Build and push", Uses: "docker/build-push-action@v6"}}, "docker/build-push-action@v6"},
		{"使用 amazon-ecr-login", append([]stepView{{Name: "ECR login", Uses: "aws-actions/amazon-ecr-login@v2"}}, dockerBuildStep(canonical)...), "aws-actions/amazon-ecr-login@v2"},
		{"使用 configure-aws-credentials", append([]stepView{{Name: "AWS", Uses: "aws-actions/configure-aws-credentials@v6"}}, dockerBuildStep(canonical)...), "aws-actions/configure-aws-credentials@v6"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, dockerBuildOnlyProblems(c.steps, dockerfile, directory), c.wantProblem)
	}

	// 輔助函式的參數可以指定 Dockerfile 與建置目錄 (Backend Go CI 用同一組輔助函式)：換成 Go 的路徑時，Go 的寫法通過，Python 的寫法不通過
	goBuild := dockerBuildStep("docker build \\\n  --provenance=false \\\n  --sbom=false \\\n  --platform linux/amd64 \\\n  -f apps/backend-go/Dockerfile \\\n  apps/backend-go")
	expectProblem(t, "Go 的路徑通過", dockerBuildOnlyProblems(goBuild, "apps/backend-go/Dockerfile", "apps/backend-go"), "")
	expectProblem(t, "Go 的寫法對 Python 的路徑不通過", dockerBuildOnlyProblems(goBuild, dockerfile, directory), "必須以 -f apps/backend/Dockerfile")

	// 失敗訊息不能印出 6 位以上的連續數字 (例如 ECR 網址裡的帳號 ID)
	account := strings.Repeat("7", 12)
	for _, problem := range dockerBuildOnlyProblems(dockerBuildStep("docker push "+account+".dkr.ecr.ap-northeast-1.amazonaws.com/repo:tag"), dockerfile, directory) {
		if strings.Contains(problem, account) {
			t.Errorf("失敗訊息不能印出帳號 ID：%s", problem)
		}
	}
}

// dockerBuildCase 是 TestIsDockerBuild 的一組指令與預期結果。
type dockerBuildCase struct {
	// invocation 是從 docker 開始的指令 token (見 dockerInvocations)。
	invocation []string
	// want 是預期是不是 docker build。
	want bool
}

// TestIsDockerBuild 確認 docker build 的認法：程式名稱 (去掉反引號與路徑) 剛好是 docker，第二個 token 直接是 build 才算；
// 名稱只是以 docker 結尾的其他程式 (nvidia-docker、podman-docker)、docker-compose、
// 子指令不是 build (push、buildx build、先接全域選項)、沒有子指令與空的指令都不算。
func TestIsDockerBuild(t *testing.T) {
	cases := []dockerBuildCase{
		{[]string{"docker", "build", "."}, true},
		{[]string{"docker", "build"}, true},
		{[]string{"/usr/bin/docker", "build", "."}, true},
		{[]string{"`docker", "build", "."}, true},
		{[]string{"`/usr/bin/docker`", "build", "."}, true},

		{[]string{"nvidia-docker", "build", "."}, false},
		{[]string{"podman-docker", "build", "."}, false},
		{[]string{"/usr/bin/nvidia-docker", "build", "."}, false},
		{[]string{"mydocker", "build", "."}, false},
		{[]string{"docker-compose", "build"}, false},
		{[]string{"docker", "push", "image"}, false},
		{[]string{"docker", "buildx", "build", "."}, false},
		{[]string{"docker", "-H", "tcp://example.invalid:2375", "build", "."}, false},
		{[]string{"docker"}, false},
		{nil, false},
	}
	for _, c := range cases {
		if got := isDockerBuild(c.invocation); got != c.want {
			t.Errorf("指令 %q：預期 docker build 的判斷是 %v，實際是 %v", c.invocation, c.want, got)
		}
	}
}
