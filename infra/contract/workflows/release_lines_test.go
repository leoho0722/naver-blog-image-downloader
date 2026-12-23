package workflows

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
	"gopkg.in/yaml.v3"
)

// 這個檔案放「跨發版線」的看守規則：
// 把 Backend、Backend Go、Platform、Web 四條發版線各自的設定整理成一張表 (releaseLines)，
// 再對表裡每兩條線逐對檢查八條規則 (規則的名稱見下面的 releaseLineRule 開頭的常數)。
// 新增一條發版線時，只要在 releaseLines 加一列，不必再為每一對線各寫一份「互不重疊」的測試。
//
// 表裡某個欄位是空的 (例如沒有 AWS 的線沒有區域、沒有映像的線沒有建置目錄)，就略過用到那個欄位的規則。
// 所以四條線的呼叫端欄位 (元件名稱、版號檔、tag 前綴、concurrency group、Release Notes 路徑、CI 路徑、樣本路徑)，
// 以及有 AWS 的三條線的區域與 stack，必須由 TestReleaseLinesTableIsComplete 確認每個欄位真的讀到值，
// 否則讀取失敗的欄位會被當成「這條線沒有」，規則就悄悄失效；
// Web 不碰 AWS，區域、stack 與映像的欄位反過來必須是空的，有值代表讀到了不該讀的輸入。
// 每一條規則都由 TestReleaseLineRulesReportDuplicates 以反例確認它真的會回報問題。
//
// 檔案後半放另一組規則：「Pages 只屬於 Web」的三條 Pages 規則 (規則的名稱見 pagesRule 開頭的常數)。
// 它們不看發版線表，而是掃描整個 .github/workflows/ 底下的每一份 workflow (包含之後新增的檔案)，確認：
// 只有 deploy-pages.yml 使用 actions/deploy-pages、只有它的 job 與 web-cd.yml 呼叫它的 job 宣告 pages: write、只有 web-cd.yml 呼叫 deploy-pages.yml。
// 每一條規則都由 TestReleaseLinesPagesRulesReportViolations 以反例確認它真的會回報問題；
// 規則遇到沒有資料時不會報錯，所以 TestReleaseLinesPagesRuleScanIsComplete 確認掃描真的看到了這三件事的「擁有者」，規則才不會因為沒東西可看而悄悄失效。

const (
	// releaseLineRuleIdentity 是規則 1 的名稱：元件名稱、版號檔、tag 前綴互不相同。
	releaseLineRuleIdentity = "規則 1 (元件名稱、版號檔、tag 前綴互不相同)"
	// releaseLineRuleTagPrefix 是規則 2 的名稱：tag 前綴互不為開頭。
	releaseLineRuleTagPrefix = "規則 2 (tag 前綴互不為開頭)"
	// releaseLineRuleConcurrency 是規則 3 的名稱：concurrency group 互不相同。
	releaseLineRuleConcurrency = "規則 3 (concurrency group 互不相同)"
	// releaseLineRuleRegion 是規則 4 的名稱：有區域的線區域都相同。
	releaseLineRuleRegion = "規則 4 (有區域的線區域都相同)"
	// releaseLineRuleStacks 是規則 5 的名稱：stack 名稱、模板、參數檔互不重複，映像參數名稱不重複。
	releaseLineRuleStacks = "規則 5 (stack 名稱、模板、參數檔互不重複，映像參數名稱不重複)"
	// releaseLineRuleBuild 是規則 6 的名稱：建置目錄互不包含，Dockerfile 與 ECR repository 互不相同。
	releaseLineRuleBuild = "規則 6 (建置目錄互不包含，Dockerfile 與 ECR repository 互不相同)"
	// releaseLineRuleReleaseNotes 是規則 7 的名稱：Release Notes 路徑互不包含。
	releaseLineRuleReleaseNotes = "規則 7 (Release Notes 路徑互不包含)"
	// releaseLineRuleCISamples 是規則 8 的名稱：只屬於一條線的樣本路徑不觸發另一條線的 CI (push)。
	releaseLineRuleCISamples = "規則 8 (只屬於一條線的樣本路徑不觸發另一條線的 CI)"
	// ownSourceSampleName 是為「有建置目錄的線」組樣本路徑時，放在建置目錄底下的檔名：
	// 代表「只改這條線的程式碼」，檔案本身不必真的存在，只用來比對 CI 的 paths 篩選。
	ownSourceSampleName = "sample_source_file.txt"
	// releaseLineWebCDCallJob 是 Web CD 呼叫共用發版流程 (release-component.yml) 的 job 名稱：Web 這一列從它的 with 讀出各項輸入。
	releaseLineWebCDCallJob = "release"
	// releaseLineWebSourceSample 是只屬於 Web 的樣本路徑：Web 原始碼底下的一個檔案，代表「只改 Web 的程式碼」，
	// 不應該觸發 Backend、Backend Go 與 Platform 的 CI，卻必須觸發 Web 自己的 CI。
	releaseLineWebSourceSample = "apps/web/src/App.tsx"
)

// releaseLine 是發版線表的一列，描述一條發版線 (Backend、Backend Go、Platform、Web) 的設定。
// 欄位是空字串或空清單，代表這條線沒有這項設定，用到那個欄位的規則就略過這條線。
type releaseLine struct {
	// Name 是發版線的名稱，只用在失敗訊息與表格的查詢。
	Name string
	// CallerFile 是呼叫端 workflow 的檔名 (例如 backend-cd.yml)，沒有呼叫端的線是空字串。
	CallerFile string
	// ComponentName 是呼叫端傳入的 component_name，Release 標題是「<元件名稱> v<版號>」。
	ComponentName string
	// VersionFile 是呼叫端傳入的 version_file，版號檔的路徑。
	VersionFile string
	// TagPrefix 是呼叫端傳入的 tag_prefix，tag 是「<前綴><版號>」。
	TagPrefix string
	// ConcurrencyGroup 是呼叫端 workflow 層級的 concurrency.group 在「符合來源條件」時使用的 group 字面值 (不含單引號)。
	ConcurrencyGroup string
	// ConcurrencyExpression 是呼叫端 concurrency.group 的完整運算式：
	// 用來確認「不符合來源條件」時的 group 也沒有借用別條線的 group 字面值。
	ConcurrencyExpression string
	// Region 是呼叫端傳入的 aws_region，沒有 AWS 的線是空字串。
	Region string
	// Stacks 是呼叫端傳入的 stacks 解析後的清單 (stack 名稱、模板、參數檔、映像參數名稱)。
	Stacks []productionStack
	// BuildContext 是呼叫端傳入的 build_context，映像的建置目錄；沒有映像的線是空字串。
	BuildContext string
	// Dockerfile 是呼叫端傳入的 dockerfile_path，映像的 Dockerfile 路徑；沒有映像的線是空字串。
	Dockerfile string
	// ECRRepository 是呼叫端傳入的 ecr_repository，映像推送的 ECR repository 名稱；沒有映像的線是空字串。
	ECRRepository string
	// ReleaseNotesPaths 是呼叫端傳入的 release_notes_paths，Release Notes 涵蓋的路徑。
	ReleaseNotesPaths []string
	// CIFile 是這條線的 CI workflow 檔名，沒有 CI 資料的線是空字串。
	CIFile string
	// CIPushPaths 是 CI workflow 在 push 事件上設定的 paths 篩選清單，由 CIFile 讀出。
	CIPushPaths []string
	// OwnPathSamples 是「只屬於這條線」的樣本路徑：只改這些檔案，不應該觸發別條線的 CI。
	OwnPathSamples []string
}

// releaseLines 回傳發版線表，每列一條發版線。
// Backend、Backend Go、Platform、Web 四列的值都從各自的呼叫端 workflow 讀出，不另外寫死；
// Web 不碰 AWS，呼叫端沒有傳 aws_region、stacks、build_context、dockerfile_path、ecr_repository，所以這幾個欄位自然是空的。
func releaseLines(t *testing.T) []releaseLine {
	t.Helper()
	return []releaseLine{
		// Backend 沒有額外的樣本：版號檔、Dockerfile、建置目錄底下的檔案與參數檔已經涵蓋它專屬的路徑。
		// 它的 photo-resources 模板 (infra/photo-resources.yaml) 不列入：Backend Go 的 CI 也監聽它 (一致性測試會讀它)。
		callerReleaseLine(t, "Backend", backendCDFile, backendCDCallJob, backendCIFile, nil),
		// Backend Go 另外列入 AI 解析器模板：Backend 與 Platform 的 CI 都不監聽它。
		callerReleaseLine(t, "Backend Go", backendGoCDFile, backendGoCDCallJob, backendGoCIFile, []string{backendGoTemplate}),
		// Platform 另外列入 photo-storage 模板與兩個測試環境參數檔：只有 Platform CI 監聽它們。
		// API Gateway 模板 (infra/platform/api-gateway.yaml) 不列入：Backend Go 的 CI 也監聽它 (一致性測試會讀它)。
		callerReleaseLine(t, "Platform", platformCDFile, platformCDCallJob, platformCIFile, []string{platformPhotoStorageTemplate, platformPhotoStorageTestParameterFile, platformAPIGatewayTestParameterFile}),
		// Web 另外列入 Web 原始碼底下的一個檔案：版號檔 apps/web/package.json 已經自動列入，這個樣本再涵蓋原始碼。
		// Backend、Backend Go 與 Platform 的 CI 都不監聽 apps/web，Web CI 的 push 路徑則涵蓋它 (完整性測試會確認)。
		callerReleaseLine(t, "Web", webCDFile, releaseLineWebCDCallJob, webCIFile, []string{releaseLineWebSourceSample}),
	}
}

// callerReleaseLine 從一條發版線的呼叫端 workflow (callerFile 裡 job callJob 的 with 與 workflow 層級的 concurrency)
// 與它的 CI workflow (ciFile 的 push 觸發路徑)，讀出表的一列。
// extraSamples 是除了從輸入推得的樣本之外，額外確認「只屬於這條線」的樣本路徑。
// 呼叫的 job 沒有 with 時讓測試立刻失敗，訊息指出是哪一條線讀不到：
// 沒有 with 就讀不到任何輸入，如果放任欄位全部變成空字串，規則會把這條線整列當成「什麼都沒有」而悄悄略過。
func callerReleaseLine(t *testing.T, name, callerFile, callJob, ciFile string, extraSamples []string) releaseLine {
	t.Helper()
	caller := loadWorkflowFile(t, callerFile)
	job := mustJob(t, caller, callJob)
	withNode, hasWith := contract.Lookup(job, "with")
	if !hasWith {
		t.Fatalf("發版線表讀不到發版線 %s 的設定：%s 的 job %s 沒有 with，它必須以 uses 呼叫共用的發版流程，並用 with 傳入 component_name、version_file、tag_prefix 等輸入", nameLabel(name), callerFile, callJob)
	}
	inputs := stringMap(t, withNode, "job "+callJob+" 的 with")

	line := releaseLine{Name: name, CallerFile: callerFile, CIFile: ciFile}
	line.ComponentName = inputs["component_name"]
	line.VersionFile = inputs["version_file"]
	line.TagPrefix = inputs["tag_prefix"]
	if group, ok := textAt(caller.Document, "concurrency", "group"); ok {
		line.ConcurrencyExpression = group
		line.ConcurrencyGroup = qualifiedGroupLiteral(group)
	}
	line.Region = inputs["aws_region"]
	// 有沒有映像由 ecr_repository 判斷：沒有映像的線 (Platform) 的 stacks 不能有映像參數名稱，
	// 格式不符的問題由各條線自己的測試檢查，這裡只取解析出的清單。
	line.Stacks, _ = parseStackLinesWithImage(inputs["stacks"], inputs["ecr_repository"] != "")
	line.BuildContext = inputs["build_context"]
	line.Dockerfile = inputs["dockerfile_path"]
	line.ECRRepository = inputs["ecr_repository"]
	line.ReleaseNotesPaths = inputLines(inputs["release_notes_paths"])
	line.CIPushPaths = triggerPaths(t, loadWorkflowFile(t, ciFile), "push")
	line.OwnPathSamples = ownPathSamples(line, extraSamples)
	return line
}

// ownPathSamples 回傳「只屬於這條線」的樣本路徑：版號檔、Dockerfile、建置目錄底下的一個檔案、每個 stack 的參數檔，再加上 extra。
// stack 的模板不自動列入：有些模板同時被別條線的 CI 監聽 (例如 Backend Go 的一致性測試會讀 photo-resources 與 API Gateway 的模板)，
// 它們不是「只屬於一條線」的路徑，要列入的模板由呼叫端的 extra 明確指定。
func ownPathSamples(line releaseLine, extra []string) []string {
	var samples []string
	for _, path := range []string{line.VersionFile, line.Dockerfile} {
		if path != "" {
			samples = append(samples, path)
		}
	}
	if line.BuildContext != "" {
		sourceSample := line.BuildContext + "/" + ownSourceSampleName
		samples = append(samples, sourceSample)
	}
	for _, stack := range line.Stacks {
		samples = append(samples, stack.ParameterFile)
	}
	return append(samples, extra...)
}

// qualifiedGroupLiteral 從呼叫端 concurrency.group 的運算式取出「符合來源條件」時使用的 group 字面值 (不含單引號)。
// 預期的形式是 ${{ (來源條件) && 'backend-cd' || format('backend-cd-skipped-{0}', github.run_id) }}：
// 以 || 分成兩段，第一段最後一個 && 之後的帶單引號字面值就是要找的 group。
// 運算式的形式不符而取不出來時回傳空字串 (寫法本身的問題由各條線的 ConcurrencyGroup 測試檢查，
// 空字串會讓 TestReleaseLinesTableIsComplete 失敗，不會悄悄略過規則 3)。
func qualifiedGroupLiteral(expression string) string {
	body := strings.TrimSpace(expression)
	body, wrapped := strings.CutPrefix(body, "${{")
	body, wrappedEnd := strings.CutSuffix(body, "}}")
	if !wrapped || !wrappedEnd {
		return ""
	}
	body = strings.Join(strings.Fields(body), " ")
	parts := strings.Split(body, " || ")
	if len(parts) != 2 {
		return ""
	}
	split := strings.LastIndex(parts[0], " && ")
	if split < 0 {
		return ""
	}
	literal := parts[0][split+len(" && "):]
	group, quoted := strings.CutPrefix(literal, "'")
	group, quotedEnd := strings.CutSuffix(group, "'")
	if !quoted || !quotedEnd {
		return ""
	}
	return group
}

// nameLabel 把發版線的名稱加上「」，用在失敗訊息：
// 加上括號才能分辨 Backend 與 Backend Go 這種名稱互相包含的線，測試也用它判斷訊息提到的是哪兩條線。
func nameLabel(name string) string {
	return "「" + name + "」"
}

// duplicateProblem 組出「兩條線的某個欄位值相同」的問題說明，rule 是違反的規則名稱，what 是欄位的白話名稱。
func duplicateProblem(rule string, left, right releaseLine, what, value string) string {
	return fmt.Sprintf("%s：%s 與 %s 的%s都是 %q，不能相同", rule, nameLabel(left.Name), nameLabel(right.Name), what, value)
}

// overlapProblem 組出「兩條線的路徑互相包含」的問題說明，rule 是違反的規則名稱，what 是路徑的白話名稱。
func overlapProblem(rule string, left, right releaseLine, what, leftPath, rightPath string) string {
	return fmt.Sprintf("%s：%s 的%s %q 與 %s 的%s %q 不能互相包含 (相同也算包含)", rule, nameLabel(left.Name), what, leftPath, nameLabel(right.Name), what, rightPath)
}

// pairsOf 對 lines 裡每兩條不同的線呼叫一次 visit，每一對只走一次 (不分先後)。
func pairsOf(lines []releaseLine, visit func(left, right releaseLine)) {
	for i := 0; i < len(lines); i++ {
		for _, right := range lines[i+1:] {
			visit(lines[i], right)
		}
	}
}

// checkIdentityDiffers 檢查規則 1：每兩條線的元件名稱、版號檔、tag 前綴互不相同，任一邊是空字串的欄位略過。
// 回傳所有問題，空清單代表沒有問題。
func checkIdentityDiffers(lines []releaseLine) []string {
	var problems []string
	pairsOf(lines, func(left, right releaseLine) {
		fields := []struct {
			// label 是欄位的白話名稱，只用在失敗訊息。
			label string
			// leftValue 是 left 這條線的值。
			leftValue string
			// rightValue 是 right 這條線的值。
			rightValue string
		}{
			{"元件名稱 (component_name)", left.ComponentName, right.ComponentName},
			{"版號檔 (version_file)", left.VersionFile, right.VersionFile},
			{"tag 前綴 (tag_prefix)", left.TagPrefix, right.TagPrefix},
		}
		for _, field := range fields {
			if field.leftValue != "" && field.leftValue == field.rightValue {
				problems = append(problems, duplicateProblem(releaseLineRuleIdentity, left, right, field.label, field.leftValue))
			}
		}
	})
	return problems
}

// checkTagPrefixesNotNested 檢查規則 2：每兩條線的 tag 前綴互不為開頭 (找上一個 tag 時不會混到對方的 tag)，任一邊是空字串就略過。
// 空字串要先略過：每個字串都以空字串開頭。回傳所有問題，空清單代表沒有問題。
func checkTagPrefixesNotNested(lines []releaseLine) []string {
	var problems []string
	pairsOf(lines, func(left, right releaseLine) {
		if left.TagPrefix == "" || right.TagPrefix == "" {
			return
		}
		if strings.HasPrefix(left.TagPrefix, right.TagPrefix) || strings.HasPrefix(right.TagPrefix, left.TagPrefix) {
			problems = append(problems, fmt.Sprintf("%s：%s 的 tag 前綴 %q 與 %s 的 tag 前綴 %q 不能互為開頭：找上一個 tag 時會混到對方的 tag", releaseLineRuleTagPrefix, nameLabel(left.Name), left.TagPrefix, nameLabel(right.Name), right.TagPrefix))
		}
	})
	return problems
}

// checkConcurrencyGroupsDiffer 檢查規則 3：每兩條線合格的 run 使用的 concurrency group 互不相同，
// 而且任何一條線的 concurrency.group 運算式 (含不合格的 run 使用的那一段) 都沒有用到另一條線的 group 字面值，
// 否則兩條線會共用同一個 group，互相等待或取代部署。任一邊的 group 是空字串就略過。
// 兩項比對都不分大小寫：GitHub 比對 concurrency group 時不分大小寫，backend-cd 與 Backend-CD 是同一個 group。
// 回傳所有問題，空清單代表沒有問題。
func checkConcurrencyGroupsDiffer(lines []releaseLine) []string {
	var problems []string
	pairsOf(lines, func(left, right releaseLine) {
		if left.ConcurrencyGroup == "" || right.ConcurrencyGroup == "" {
			return
		}
		if strings.EqualFold(left.ConcurrencyGroup, right.ConcurrencyGroup) {
			problems = append(problems, fmt.Sprintf("%s：%s 的 concurrency group %q 與 %s 的 %q 相同，不能相同 (GitHub 比對 group 名稱不分大小寫，只差大小寫也是同一個 group)",
				releaseLineRuleConcurrency, nameLabel(left.Name), left.ConcurrencyGroup, nameLabel(right.Name), right.ConcurrencyGroup))
		}
		for _, pair := range [][2]releaseLine{{left, right}, {right, left}} {
			owner, other := pair[0], pair[1]
			literal := "'" + other.ConcurrencyGroup + "'"
			if strings.Contains(strings.ToLower(owner.ConcurrencyExpression), strings.ToLower(literal)) {
				problems = append(problems, fmt.Sprintf("%s：%s 的 concurrency.group 不能使用 %s 的 group %s，實際是 %q", releaseLineRuleConcurrency, nameLabel(owner.Name), nameLabel(other.Name), literal, owner.ConcurrencyExpression))
			}
		}
	})
	return problems
}

// checkRegionsEqual 檢查規則 4：有區域的線，區域都相同，任一邊沒有區域就略過。
// 區域不是機密，但 AWS_REGION 只是 production environment 的變數，呼叫的 job 讀不到，所以每個呼叫端各自直接寫出區域，沒有單一來源：
// 只改了其中一個，另一條線就會把正式環境部署到不同的區域。訊息只列兩條線的名稱，不印區域值 (失敗訊息只列名稱，不印原始值)。回傳所有問題，空清單代表沒有問題。
func checkRegionsEqual(lines []releaseLine) []string {
	var problems []string
	pairsOf(lines, func(left, right releaseLine) {
		if left.Region == "" || right.Region == "" {
			return
		}
		if left.Region != right.Region {
			problems = append(problems, fmt.Sprintf("%s：%s 與 %s 的區域不同，有區域的發版線區域必須相同：區域改了，所有呼叫端 workflow 要一起改", releaseLineRuleRegion, nameLabel(left.Name), nameLabel(right.Name)))
		}
	})
	return problems
}

// checkStacksDiffer 檢查規則 5：兩條線不能更新同一個 stack、部署同一份模板、使用同一個參數檔，也不能使用同名的映像參數 (兩邊都有映像參數時才比對)。
// 回傳所有問題，空清單代表沒有問題。
func checkStacksDiffer(lines []releaseLine) []string {
	var problems []string
	pairsOf(lines, func(left, right releaseLine) {
		for _, leftStack := range left.Stacks {
			for _, rightStack := range right.Stacks {
				if leftStack.Name == rightStack.Name {
					problems = append(problems, duplicateProblem(releaseLineRuleStacks, left, right, "stack 名稱", leftStack.Name))
				}
				if leftStack.Template == rightStack.Template {
					problems = append(problems, duplicateProblem(releaseLineRuleStacks, left, right, "模板", leftStack.Template))
				}
				if leftStack.ParameterFile == rightStack.ParameterFile {
					problems = append(problems, duplicateProblem(releaseLineRuleStacks, left, right, "參數檔", leftStack.ParameterFile))
				}
				if leftStack.GetsImage() && leftStack.ImageParameter == rightStack.ImageParameter {
					problems = append(problems, duplicateProblem(releaseLineRuleStacks, left, right, "映像參數名稱", leftStack.ImageParameter))
				}
			}
		}
	})
	return problems
}

// checkBuildsDiffer 檢查規則 6：兩條線的建置目錄不能互相包含 (相同也算；路徑以層級比對，apps/backend 不包含 apps/backend-go)，
// Dockerfile 與 ECR repository 也不能相同。沒有映像的線 (這些欄位是空字串) 略過。
// 回傳所有問題，空清單代表沒有問題。
func checkBuildsDiffer(lines []releaseLine) []string {
	var problems []string
	pairsOf(lines, func(left, right releaseLine) {
		if left.BuildContext != "" && right.BuildContext != "" && (pathContains(left.BuildContext, right.BuildContext) || pathContains(right.BuildContext, left.BuildContext)) {
			problems = append(problems, overlapProblem(releaseLineRuleBuild, left, right, "建置目錄", left.BuildContext, right.BuildContext))
		}
		if left.Dockerfile != "" && left.Dockerfile == right.Dockerfile {
			problems = append(problems, duplicateProblem(releaseLineRuleBuild, left, right, "Dockerfile", left.Dockerfile))
		}
		if left.ECRRepository != "" && left.ECRRepository == right.ECRRepository {
			problems = append(problems, duplicateProblem(releaseLineRuleBuild, left, right, "ECR repository", left.ECRRepository))
		}
	})
	return problems
}

// checkReleaseNotesDiffer 檢查規則 7：兩條線的 Release Notes 路徑不能互相包含 (相同也算；路徑以層級比對，apps/backend 不包含 apps/backend-go)。
// 沒有 Release Notes 路徑的線略過。回傳所有問題，空清單代表沒有問題。
func checkReleaseNotesDiffer(lines []releaseLine) []string {
	var problems []string
	pairsOf(lines, func(left, right releaseLine) {
		for _, leftPath := range left.ReleaseNotesPaths {
			for _, rightPath := range right.ReleaseNotesPaths {
				if pathContains(leftPath, rightPath) || pathContains(rightPath, leftPath) {
					problems = append(problems, overlapProblem(releaseLineRuleReleaseNotes, left, right, "Release Notes 路徑", leftPath, rightPath))
				}
			}
		}
	})
	return problems
}

// checkOwnSamplesStayOutOfOtherCI 檢查規則 8：每條線「只屬於自己」的樣本路徑，不能符合任何一條別條線的 CI 的 push 觸發路徑，
// 否則只改這條線的檔案 (例如只 bump Python 版號)，會讓另一條線的 CI 與 CD 跟著執行。
// 沒有 CI 觸發路徑的線略過。判斷路徑是否符合用 anyGlobMatches (GitHub 的 paths 篩選樣式)。
// 回傳所有問題，空清單代表沒有問題。
func checkOwnSamplesStayOutOfOtherCI(lines []releaseLine) []string {
	var problems []string
	for i, owner := range lines {
		for j, other := range lines {
			if i == j || len(other.CIPushPaths) == 0 {
				continue
			}
			for _, sample := range owner.OwnPathSamples {
				if anyGlobMatches(other.CIPushPaths, sample) {
					problems = append(problems, fmt.Sprintf("%s：%s 專屬的路徑 %s 不能觸發 %s 的 CI (%s 的 push)：只改這條線的檔案，不能牽動另一條發版線", releaseLineRuleCISamples, nameLabel(owner.Name), sample, nameLabel(other.Name), other.CIFile))
				}
			}
		}
	}
	return problems
}

// releaseLineChecks 是八條跨線規則的檢查函式，依規則 1 到 8 的順序；新增規則時加在這裡，並補上反例。
var releaseLineChecks = []func(lines []releaseLine) []string{
	checkIdentityDiffers,
	checkTagPrefixesNotNested,
	checkConcurrencyGroupsDiffer,
	checkRegionsEqual,
	checkStacksDiffer,
	checkBuildsDiffer,
	checkReleaseNotesDiffer,
	checkOwnSamplesStayOutOfOtherCI,
}

// checkReleaseLines 對整張發版線表執行八條規則，回傳所有問題 (每個問題都以違反的規則名稱開頭)，空清單代表沒有問題。
func checkReleaseLines(lines []releaseLine) []string {
	var problems []string
	for _, check := range releaseLineChecks {
		problems = append(problems, check(lines)...)
	}
	return problems
}

// cloneReleaseLines 複製一張發版線表，連每一列裡的清單也複製，讓反例測試可以放心修改複本，不影響原本的表。
func cloneReleaseLines(lines []releaseLine) []releaseLine {
	cloned := make([]releaseLine, 0, len(lines))
	for _, line := range lines {
		line.Stacks = slices.Clone(line.Stacks)
		line.ReleaseNotesPaths = slices.Clone(line.ReleaseNotesPaths)
		line.CIPushPaths = slices.Clone(line.CIPushPaths)
		line.OwnPathSamples = slices.Clone(line.OwnPathSamples)
		cloned = append(cloned, line)
	}
	return cloned
}

// lineNamed 回傳表裡指定名稱的那一列 (可以直接修改)，找不到時讓測試立刻失敗。
func lineNamed(t *testing.T, lines []releaseLine, name string) *releaseLine {
	t.Helper()
	for i := range lines {
		if lines[i].Name == name {
			return &lines[i]
		}
	}
	t.Fatalf("發版線表裡沒有名為 %s 的線", name)
	return nil
}

// hasProblem 判斷問題清單裡是否至少有一個問題，同時包含 wants 的每一段文字。
func hasProblem(problems []string, wants ...string) bool {
	return slices.ContainsFunc(problems, func(problem string) bool {
		for _, want := range wants {
			if !strings.Contains(problem, want) {
				return false
			}
		}
		return true
	})
}

// spectra-scenario: backend-ai-photo-parser / Keep Python and Go releases independent
// spectra-scenario: delivery-pipelines / Release a platform version
// TestReleaseLinesHaveNoCrossLineProblems 確認真實的發版線表通過八條跨線規則：
// 四條發版線的元件名稱、版號檔、tag 前綴互不相同，tag 前綴互不為開頭，concurrency group 互不相同，有區域的線區域都相同，
// 更新的 stack、模板與參數檔沒有重複，建置目錄、Dockerfile 與 ECR repository 不重疊，Release Notes 路徑不重疊，
// 只屬於一條線的路徑不會觸發另一條線的 CI。
func TestReleaseLinesHaveNoCrossLineProblems(t *testing.T) {
	for _, problem := range checkReleaseLines(releaseLines(t)) {
		t.Errorf("%s", problem)
	}
}

// TestReleaseLinesTableIsComplete 確認發版線表真的從呼叫端讀到值：
// 規則遇到空欄位會略過，如果讀取失敗 (例如輸入改名了) 讓欄位變成空的，規則就會悄悄失效，所以這裡要求：
// 表依序是 Backend、Backend Go、Platform、Web 四列；
// 四列 (都有呼叫端 workflow 與 CI) 的呼叫端檔名、元件名稱、版號檔、tag 前綴、concurrency group、Release Notes 路徑、CI 檔名、CI 路徑與樣本路徑都有值；
// 前三列 (有 AWS 的線) 另外要有區域與 stack
// (其中區域非空，取代了原本「三個呼叫端都必須傳入 aws_region」的檢查)；
// 映像的三個欄位 (建置目錄、Dockerfile、ECR repository) 在有 stack 接收映像參數的線一定都有值，沒有的線一定都是空的；
// Web 不碰 AWS，區域、stack、建置目錄、Dockerfile、ECR repository 一定都是空的，版號檔與 tag 前綴是 Web CD 約定的值，
// 專屬的樣本路徑都符合 Web 自己 CI 的 push 觸發路徑 (否則「只改這個檔案」其實不會觸發任何 CI，樣本沒有意義)。
func TestReleaseLinesTableIsComplete(t *testing.T) {
	lines := releaseLines(t)
	wantNames := []string{"Backend", "Backend Go", "Platform", "Web"}
	names := make([]string, 0, len(lines))
	for _, line := range lines {
		names = append(names, line.Name)
	}
	if !slices.Equal(names, wantNames) {
		t.Fatalf("發版線表必須依序是 %q，實際是 %q", wantNames, names)
	}

	// 四條線都有呼叫端 workflow 與 CI，下面這些欄位一定要讀到值
	for _, line := range lines {
		required := []releaseLineFieldCheck{
			{"呼叫端 workflow 檔名", line.CallerFile != ""},
			{"元件名稱 (component_name)", line.ComponentName != ""},
			{"版號檔 (version_file)", line.VersionFile != ""},
			{"tag 前綴 (tag_prefix)", line.TagPrefix != ""},
			{"concurrency group (合格的 run 使用的字面值)", line.ConcurrencyGroup != ""},
			{"concurrency.group 的運算式", line.ConcurrencyExpression != ""},
			{"Release Notes 路徑 (release_notes_paths)", len(line.ReleaseNotesPaths) > 0},
			{"CI workflow 檔名", line.CIFile != ""},
			{"CI 的 push 觸發路徑", len(line.CIPushPaths) > 0},
			{"專屬的樣本路徑", len(line.OwnPathSamples) > 0},
		}
		for _, field := range required {
			if !field.filled {
				t.Errorf("發版線 %s 的%s是空的：規則會把空欄位當成「這條線沒有」而略過，表一定要讀到值", nameLabel(line.Name), field.label)
			}
		}
	}

	// 有 AWS 的三條線 (Backend、Backend Go、Platform) 另外要有區域與 stack，映像的欄位依有沒有映像而定
	for _, line := range lines[:3] {
		awsRequired := []releaseLineFieldCheck{
			{"區域 (aws_region)", line.Region != ""},
			{"stack 清單 (stacks)", len(line.Stacks) > 0},
		}
		for _, field := range awsRequired {
			if !field.filled {
				t.Errorf("發版線 %s 的%s是空的：規則會把空欄位當成「這條線沒有」而略過，表一定要讀到值", nameLabel(line.Name), field.label)
			}
		}

		// hasImageStack 表示這條線有沒有 stack 接收映像參數：有的話映像的三個欄位一定要有值，沒有的話三個欄位一定是空的
		hasImageStack := slices.ContainsFunc(line.Stacks, func(stack productionStack) bool { return stack.GetsImage() })
		imageFields := []struct {
			// label 是映像欄位的白話名稱，只用在失敗訊息。
			label string
			// value 是欄位的值。
			value string
		}{
			{"建置目錄 (build_context)", line.BuildContext},
			{"Dockerfile (dockerfile_path)", line.Dockerfile},
			{"ECR repository (ecr_repository)", line.ECRRepository},
		}
		for _, imageField := range imageFields {
			if hasImageStack && imageField.value == "" {
				t.Errorf("發版線 %s 有 stack 接收映像參數，%s卻是空的：映像的欄位要讀到值，規則 6 才會檢查它", nameLabel(line.Name), imageField.label)
			}
			if !hasImageStack && imageField.value != "" {
				t.Errorf("發版線 %s 沒有 stack 接收映像參數，%s卻有值 %q：沒有映像的線不能有映像的欄位", nameLabel(line.Name), imageField.label, imageField.value)
			}
		}
	}

	// Web 不碰 AWS：下面這些欄位一定是空的，有值代表讀到了不該讀的輸入
	web := lineNamed(t, lines, "Web")
	webMustBeEmpty := []releaseLineFieldCheck{
		{"區域 (aws_region)", web.Region != ""},
		{"stack 清單 (stacks)", len(web.Stacks) > 0},
		{"建置目錄 (build_context)", web.BuildContext != ""},
		{"Dockerfile (dockerfile_path)", web.Dockerfile != ""},
		{"ECR repository (ecr_repository)", web.ECRRepository != ""},
	}
	for _, field := range webMustBeEmpty {
		if field.filled {
			t.Errorf("發版線 %s 不碰 AWS，%s卻有值：Web 的欄位必須是空的，有值代表讀到了不該讀的輸入，規則 4、5、6 會因此誤判", nameLabel(web.Name), field.label)
		}
	}
	if web.TagPrefix != webTagPrefix {
		t.Errorf("Web 的 tag 前綴必須是 %q，實際是 %q", webTagPrefix, web.TagPrefix)
	}
	if web.VersionFile != webCDVersionFile {
		t.Errorf("Web 的版號檔必須是 %q，實際是 %q", webCDVersionFile, web.VersionFile)
	}
	for _, sample := range web.OwnPathSamples {
		if !anyGlobMatches(web.CIPushPaths, sample) {
			t.Errorf("發版線 %s 專屬的樣本路徑 %s 不符合自己的 CI (%s 的 push) 觸發路徑 %q：只改這個檔案不會觸發任何 CI，樣本沒有意義", nameLabel(web.Name), sample, web.CIFile, web.CIPushPaths)
		}
	}
}

// releaseLineFieldCheck 是 TestReleaseLinesTableIsComplete 對發版線表某個欄位的一項檢查。
type releaseLineFieldCheck struct {
	// label 是欄位的白話名稱，只用在失敗訊息。
	label string
	// filled 表示這個欄位是否有值。
	filled bool
}

// releaseLineCase 是 TestReleaseLineRulesReportDuplicates 的一個反例：在真實表的複本上故意放入重複或互相包含的值，確認指定的規則回報問題。
type releaseLineCase struct {
	// name 是案例名稱，只用在測試輸出。
	name string
	// rule 是這個案例預期回報問題的規則名稱 (releaseLineRule 開頭的常數)。
	rule string
	// check 是那條規則的檢查函式。
	check func(lines []releaseLine) []string
	// mutate 在真實表的複本上，故意把兩條線的值設成重複或互相包含。
	mutate func(t *testing.T, lines []releaseLine)
	// first 是預期出問題的其中一條線的名稱。
	first string
	// second 是預期出問題的另一條線的名稱。
	second string
}

// TestReleaseLineRulesReportDuplicates 對八條規則各用反例確認它真的會回報問題：
// 在真實表的複本上，故意把兩條線的值設成重複或互相包含，確認那條規則 (與整體入口 checkReleaseLines) 都回報問題，
// 而且問題訊息提到那條規則的名稱與兩條線的名稱。區域不同的反例另外確認訊息不印區域值 (見函式末尾)。這是防止規則寫壞 (永遠通過) 的看守。
func TestReleaseLineRulesReportDuplicates(t *testing.T) {
	baseline := releaseLines(t)
	// changePlatformRegion 把 Platform 的區域改成 us-east-1 (真實表的區域不是它)，規則 4 應該回報區域不同。
	changePlatformRegion := func(t *testing.T, lines []releaseLine) {
		lineNamed(t, lines, "Platform").Region = "us-east-1"
	}
	cases := []releaseLineCase{
		{"規則 1：元件名稱相同", releaseLineRuleIdentity, checkIdentityDiffers, func(t *testing.T, lines []releaseLine) {
			lineNamed(t, lines, "Platform").ComponentName = lineNamed(t, lines, "Backend").ComponentName
		}, "Backend", "Platform"},
		{"規則 1：版號檔相同", releaseLineRuleIdentity, checkIdentityDiffers, func(t *testing.T, lines []releaseLine) {
			lineNamed(t, lines, "Backend Go").VersionFile = lineNamed(t, lines, "Backend").VersionFile
		}, "Backend", "Backend Go"},
		{"規則 1：tag 前綴相同", releaseLineRuleIdentity, checkIdentityDiffers, func(t *testing.T, lines []releaseLine) {
			lineNamed(t, lines, "Platform").TagPrefix = lineNamed(t, lines, "Backend Go").TagPrefix
		}, "Backend Go", "Platform"},
		{"規則 1：Web 的 tag 前綴和別條線相同", releaseLineRuleIdentity, checkIdentityDiffers, func(t *testing.T, lines []releaseLine) {
			lineNamed(t, lines, "Web").TagPrefix = lineNamed(t, lines, "Platform").TagPrefix
		}, "Platform", "Web"},
		{"規則 1：Web 的元件名稱和別條線相同", releaseLineRuleIdentity, checkIdentityDiffers, func(t *testing.T, lines []releaseLine) {
			lineNamed(t, lines, "Web").ComponentName = lineNamed(t, lines, "Backend Go").ComponentName
		}, "Backend Go", "Web"},
		{"規則 1：Web 的版號檔和別條線相同", releaseLineRuleIdentity, checkIdentityDiffers, func(t *testing.T, lines []releaseLine) {
			lineNamed(t, lines, "Web").VersionFile = lineNamed(t, lines, "Platform").VersionFile
		}, "Platform", "Web"},

		{"規則 2：Backend 的前綴是 Backend Go 前綴的開頭", releaseLineRuleTagPrefix, checkTagPrefixesNotNested, func(t *testing.T, lines []releaseLine) {
			lineNamed(t, lines, "Backend").TagPrefix = "backend-"
		}, "Backend", "Backend Go"},
		{"規則 2：Web 的前綴以 Platform 的前綴開頭", releaseLineRuleTagPrefix, checkTagPrefixesNotNested, func(t *testing.T, lines []releaseLine) {
			web := lineNamed(t, lines, "Web")
			web.TagPrefix = lineNamed(t, lines, "Platform").TagPrefix + "web"
		}, "Platform", "Web"},

		{"規則 3：合格的 group 相同", releaseLineRuleConcurrency, checkConcurrencyGroupsDiffer, func(t *testing.T, lines []releaseLine) {
			lineNamed(t, lines, "Platform").ConcurrencyGroup = lineNamed(t, lines, "Backend").ConcurrencyGroup
		}, "Backend", "Platform"},
		{"規則 3：合格的 group 只差大小寫", releaseLineRuleConcurrency, checkConcurrencyGroupsDiffer, func(t *testing.T, lines []releaseLine) {
			lineNamed(t, lines, "Platform").ConcurrencyGroup = strings.ToUpper(lineNamed(t, lines, "Backend").ConcurrencyGroup)
		}, "Backend", "Platform"},
		{"規則 3：運算式借用別條線的 group，只差大小寫", releaseLineRuleConcurrency, checkConcurrencyGroupsDiffer, func(t *testing.T, lines []releaseLine) {
			goLine := lineNamed(t, lines, "Backend Go")
			goLine.ConcurrencyExpression += " '" + strings.ToUpper(lineNamed(t, lines, "Backend").ConcurrencyGroup) + "'"
		}, "Backend", "Backend Go"},
		{"規則 3：運算式借用別條線的 group", releaseLineRuleConcurrency, checkConcurrencyGroupsDiffer, func(t *testing.T, lines []releaseLine) {
			borrowed := "'" + lineNamed(t, lines, "Backend").ConcurrencyGroup + "'"
			goLine := lineNamed(t, lines, "Backend Go")
			goLine.ConcurrencyExpression = goLine.ConcurrencyExpression + " " + borrowed
		}, "Backend", "Backend Go"},
		{"規則 3：Web 的合格 group 和別條線相同", releaseLineRuleConcurrency, checkConcurrencyGroupsDiffer, func(t *testing.T, lines []releaseLine) {
			lineNamed(t, lines, "Web").ConcurrencyGroup = lineNamed(t, lines, "Platform").ConcurrencyGroup
		}, "Platform", "Web"},
		{"規則 3：Web 的運算式借用別條線的 group", releaseLineRuleConcurrency, checkConcurrencyGroupsDiffer, func(t *testing.T, lines []releaseLine) {
			borrowed := "'" + lineNamed(t, lines, "Platform").ConcurrencyGroup + "'"
			web := lineNamed(t, lines, "Web")
			web.ConcurrencyExpression = web.ConcurrencyExpression + " " + borrowed
		}, "Platform", "Web"},

		{"規則 4：區域不同", releaseLineRuleRegion, checkRegionsEqual, changePlatformRegion, "Backend", "Platform"},

		{"規則 5：stack 名稱重複", releaseLineRuleStacks, checkStacksDiffer, func(t *testing.T, lines []releaseLine) {
			lineNamed(t, lines, "Backend Go").Stacks[0].Name = lineNamed(t, lines, "Backend").Stacks[0].Name
		}, "Backend", "Backend Go"},
		{"規則 5：模板重複", releaseLineRuleStacks, checkStacksDiffer, func(t *testing.T, lines []releaseLine) {
			lineNamed(t, lines, "Platform").Stacks[0].Template = lineNamed(t, lines, "Backend Go").Stacks[0].Template
		}, "Backend Go", "Platform"},
		{"規則 5：參數檔重複", releaseLineRuleStacks, checkStacksDiffer, func(t *testing.T, lines []releaseLine) {
			lineNamed(t, lines, "Platform").Stacks[0].ParameterFile = lineNamed(t, lines, "Backend").Stacks[0].ParameterFile
		}, "Backend", "Platform"},
		{"規則 5：映像參數名稱重複", releaseLineRuleStacks, checkStacksDiffer, func(t *testing.T, lines []releaseLine) {
			lineNamed(t, lines, "Backend Go").Stacks[0].ImageParameter = lineNamed(t, lines, "Backend").Stacks[0].ImageParameter
		}, "Backend", "Backend Go"},

		{"規則 6：建置目錄相同", releaseLineRuleBuild, checkBuildsDiffer, func(t *testing.T, lines []releaseLine) {
			lineNamed(t, lines, "Backend Go").BuildContext = lineNamed(t, lines, "Backend").BuildContext
		}, "Backend", "Backend Go"},
		{"規則 6：建置目錄包含另一條線的建置目錄", releaseLineRuleBuild, checkBuildsDiffer, func(t *testing.T, lines []releaseLine) {
			nested := lineNamed(t, lines, "Backend").BuildContext + "/nested"
			lineNamed(t, lines, "Backend Go").BuildContext = nested
		}, "Backend", "Backend Go"},
		{"規則 6：Dockerfile 相同", releaseLineRuleBuild, checkBuildsDiffer, func(t *testing.T, lines []releaseLine) {
			lineNamed(t, lines, "Backend Go").Dockerfile = lineNamed(t, lines, "Backend").Dockerfile
		}, "Backend", "Backend Go"},
		{"規則 6：ECR repository 相同", releaseLineRuleBuild, checkBuildsDiffer, func(t *testing.T, lines []releaseLine) {
			lineNamed(t, lines, "Backend Go").ECRRepository = lineNamed(t, lines, "Backend").ECRRepository
		}, "Backend", "Backend Go"},

		{"規則 7：Release Notes 路徑相同", releaseLineRuleReleaseNotes, checkReleaseNotesDiffer, func(t *testing.T, lines []releaseLine) {
			platform := lineNamed(t, lines, "Platform")
			platform.ReleaseNotesPaths = append(platform.ReleaseNotesPaths, lineNamed(t, lines, "Backend").ReleaseNotesPaths[0])
		}, "Backend", "Platform"},
		{"規則 7：Release Notes 路徑包含另一條線的路徑", releaseLineRuleReleaseNotes, checkReleaseNotesDiffer, func(t *testing.T, lines []releaseLine) {
			nested := lineNamed(t, lines, "Backend").ReleaseNotesPaths[0] + "/nested"
			platform := lineNamed(t, lines, "Platform")
			platform.ReleaseNotesPaths = append(platform.ReleaseNotesPaths, nested)
		}, "Backend", "Platform"},
		{"規則 7：Release Notes 路徑被另一條線的路徑包含", releaseLineRuleReleaseNotes, checkReleaseNotesDiffer, func(t *testing.T, lines []releaseLine) {
			goLine := lineNamed(t, lines, "Backend Go")
			goLine.ReleaseNotesPaths = append(goLine.ReleaseNotesPaths, "apps")
		}, "Backend", "Backend Go"},
		{"規則 7：Web 的 Release Notes 路徑和另一條線的路徑相同", releaseLineRuleReleaseNotes, checkReleaseNotesDiffer, func(t *testing.T, lines []releaseLine) {
			web := lineNamed(t, lines, "Web")
			web.ReleaseNotesPaths = append(web.ReleaseNotesPaths, lineNamed(t, lines, "Platform").ReleaseNotesPaths[0])
		}, "Platform", "Web"},
		{"規則 7：Web 的 Release Notes 路徑被另一條線的路徑包含", releaseLineRuleReleaseNotes, checkReleaseNotesDiffer, func(t *testing.T, lines []releaseLine) {
			backend := lineNamed(t, lines, "Backend")
			backend.ReleaseNotesPaths = append(backend.ReleaseNotesPaths, "apps")
		}, "Backend", "Web"},

		{"規則 8：Backend 的樣本路徑觸發 Backend Go 的 CI", releaseLineRuleCISamples, checkOwnSamplesStayOutOfOtherCI, func(t *testing.T, lines []releaseLine) {
			backend := lineNamed(t, lines, "Backend")
			backend.OwnPathSamples = append(backend.OwnPathSamples, "apps/backend-go/main.go")
		}, "Backend", "Backend Go"},
		{"規則 8：Backend Go 的樣本路徑觸發 Backend 的 CI", releaseLineRuleCISamples, checkOwnSamplesStayOutOfOtherCI, func(t *testing.T, lines []releaseLine) {
			goLine := lineNamed(t, lines, "Backend Go")
			goLine.OwnPathSamples = append(goLine.OwnPathSamples, "apps/backend/src/app.py")
		}, "Backend", "Backend Go"},
		{"規則 8：Platform 的樣本路徑觸發 Backend Go 的 CI", releaseLineRuleCISamples, checkOwnSamplesStayOutOfOtherCI, func(t *testing.T, lines []releaseLine) {
			platform := lineNamed(t, lines, "Platform")
			platform.OwnPathSamples = append(platform.OwnPathSamples, "infra/platform/api-gateway.yaml")
		}, "Backend Go", "Platform"},
		{"規則 8：Backend Go 的樣本路徑觸發 Platform 的 CI", releaseLineRuleCISamples, checkOwnSamplesStayOutOfOtherCI, func(t *testing.T, lines []releaseLine) {
			goLine := lineNamed(t, lines, "Backend Go")
			goLine.OwnPathSamples = append(goLine.OwnPathSamples, "infra/platform/VERSION")
		}, "Backend Go", "Platform"},
		{"規則 8：Backend 的樣本路徑觸發 Web 的 CI", releaseLineRuleCISamples, checkOwnSamplesStayOutOfOtherCI, func(t *testing.T, lines []releaseLine) {
			backend := lineNamed(t, lines, "Backend")
			backend.OwnPathSamples = append(backend.OwnPathSamples, "apps/web/src/main.tsx")
		}, "Backend", "Web"},
		{"規則 8：Web 的樣本路徑觸發 Backend Go 的 CI", releaseLineRuleCISamples, checkOwnSamplesStayOutOfOtherCI, func(t *testing.T, lines []releaseLine) {
			web := lineNamed(t, lines, "Web")
			web.OwnPathSamples = append(web.OwnPathSamples, "infra/contract/workflows/web_cd_test.go")
		}, "Backend Go", "Web"},
		{"規則 8：Web 的樣本路徑觸發 Platform 的 CI", releaseLineRuleCISamples, checkOwnSamplesStayOutOfOtherCI, func(t *testing.T, lines []releaseLine) {
			web := lineNamed(t, lines, "Web")
			web.OwnPathSamples = append(web.OwnPathSamples, "infra/platform/VERSION")
		}, "Platform", "Web"},
		{"規則 8：Web 的樣本路徑觸發 Backend 的 CI", releaseLineRuleCISamples, checkOwnSamplesStayOutOfOtherCI, func(t *testing.T, lines []releaseLine) {
			web := lineNamed(t, lines, "Web")
			web.OwnPathSamples = append(web.OwnPathSamples, "contracts/job/sample.json")
		}, "Backend", "Web"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			lines := cloneReleaseLines(baseline)
			c.mutate(t, lines)

			problems := c.check(lines)
			if !hasProblem(problems, c.rule, nameLabel(c.first), nameLabel(c.second)) {
				t.Errorf("反例「%s」應該讓 %s 回報問題，訊息要提到 %s 與 %s，實際的問題是 %q", c.name, c.rule, nameLabel(c.first), nameLabel(c.second), problems)
			}
			if all := checkReleaseLines(lines); !hasProblem(all, c.rule, nameLabel(c.first), nameLabel(c.second)) {
				t.Errorf("反例「%s」也應該讓整體入口 checkReleaseLines 回報同樣的問題，實際的問題是 %q", c.name, all)
			}
		})
	}

	// 區域不同的訊息只列兩條線的名稱，不印區域值 (失敗訊息只列名稱，不印原始值)：
	// 上面的反例把 Platform 的區域改成 us-east-1，訊息裡不能出現這個值；失敗時也不附上問題內容，避免 CI 的 log 印出區域值。
	regionLines := cloneReleaseLines(baseline)
	changePlatformRegion(t, regionLines)
	for _, problem := range checkRegionsEqual(regionLines) {
		if strings.Contains(problem, "us-east-1") {
			t.Errorf("區域不同的問題訊息不能印出區域值 us-east-1，訊息只能列兩條發版線的名稱")
		}
	}
}

// TestReleaseLineRulesSkipEmptyFields 確認欄位是空的 (這條線沒有這項設定) 時，規則會略過，不會誤報：
// 兩條什麼都沒有的線沒有問題；其中一條有 tag 前綴、區域、group 而另一條沒有時也沒有問題
// (尤其 tag 前綴不能把空字串當成每個前綴的開頭)。
func TestReleaseLineRulesSkipEmptyFields(t *testing.T) {
	empty := []releaseLine{{Name: "甲"}, {Name: "乙"}}
	if problems := checkReleaseLines(empty); len(problems) != 0 {
		t.Errorf("兩條什麼都沒有的線不該有問題，實際的問題是 %q", problems)
	}

	oneSided := []releaseLine{
		{Name: "甲", TagPrefix: "a-v", ConcurrencyGroup: "a-cd", ConcurrencyExpression: "'a-cd'", Region: "ap-northeast-1", BuildContext: "apps/a", Dockerfile: "apps/a/Dockerfile", ECRRepository: "repo-a"},
		{Name: "乙"},
	}
	if problems := checkReleaseLines(oneSided); len(problems) != 0 {
		t.Errorf("只有一條線有設定時不該有問題，實際的問題是 %q", problems)
	}
}

// TestQualifiedGroupLiteral 確認從 concurrency.group 運算式取出合格 group 字面值的規則：
// 標準寫法 (單行、多行、有沒有括號) 取出不含單引號的字面值；固定字串、沒有 || 、沒有帶單引號的字面值時取不出來 (回傳空字串)。
func TestQualifiedGroupLiteral(t *testing.T) {
	conditions := strings.Join(mainPushSourceClauses, " && ")
	cases := []struct {
		// name 是案例名稱，只用在失敗訊息。
		name string
		// expression 是要解析的 concurrency.group 運算式。
		expression string
		// want 是預期取出的 group 字面值，取不出來時是空字串。
		want string
	}{
		{"單行、有括號", "${{ (" + conditions + ") && 'backend-cd' || format('backend-cd-skipped-{0}', github.run_id) }}", "backend-cd"},
		{"多行與多餘的空白", "  ${{\n  (" + strings.Join(mainPushSourceClauses, " &&\n    ") + ")\n  && 'platform-cd'\n  || format('platform-cd-skipped-{0}', github.run_id) }}\n", "platform-cd"},
		{"固定字串", "backend-cd", ""},
		{"沒有不合格時的 group", "${{ (" + conditions + ") && 'backend-cd' }}", ""},
		{"合格的 group 沒有單引號", "${{ (" + conditions + ") && backend-cd || format('x-{0}', github.run_id) }}", ""},
	}
	for _, c := range cases {
		if got := qualifiedGroupLiteral(c.expression); got != c.want {
			t.Errorf("案例「%s」：預期取出 %q，實際是 %q", c.name, c.want, got)
		}
	}
}

const (
	// pagesRuleDeployActionName 是部署 GitHub Pages 的官方 action 名稱 (不含 @ 與版本)，比對方式見 usesActionNamed。
	pagesRuleDeployActionName = "actions/deploy-pages"
	// pagesRulePermissionName 是 permissions 裡部署 GitHub Pages 需要的權限名稱。
	pagesRulePermissionName = "pages"
	// pagesRuleWriteValue 是 permissions 裡的寫入權限，pages: write 讓 job 可以部署 GitHub Pages。
	pagesRuleWriteValue = "write"
	// pagesRuleWriteAll 是 permissions 的簡寫：所有權限都是 write，當然也包含 pages。
	pagesRuleWriteAll = "write-all"
	// pagesRuleDeployAction 是 Pages 規則 1 的名稱：只有 deploy-pages.yml 使用 actions/deploy-pages。
	pagesRuleDeployAction = "Pages 規則 1 (只有 " + deployPagesFile + " 使用 " + pagesRuleDeployActionName + ")"
	// pagesRuleWritePermission 是 Pages 規則 2 的名稱：只有 deploy-pages.yml 的 job，以及 web-cd.yml 裡呼叫它的 job 宣告 pages: write。
	pagesRuleWritePermission = "Pages 規則 2 (只有 " + deployPagesFile + " 的 job 與 " + webCDFile + " 呼叫它的 job 宣告 pages: write)"
	// pagesRuleCaller 是 Pages 規則 3 的名稱：只有 web-cd.yml 呼叫 deploy-pages.yml。
	pagesRuleCaller = "Pages 規則 3 (只有 " + webCDFile + " 呼叫 " + deployPagesFile + ")"
)

// pagesRuleFile 是 Pages 規則要檢查的一份 workflow。
type pagesRuleFile struct {
	// Name 是 workflow 的檔名 (例如 web-cd.yml)，不含資料夾。
	Name string
	// Workflow 是載入後的 workflow。
	Workflow *contract.Workflow
}

// pagesRuleJob 是一份 workflow 裡的一個 job。
type pagesRuleJob struct {
	// Name 是 job 的名稱 (jobs 底下的鍵)。
	Name string
	// Node 是 job 的節點。
	Node *yaml.Node
}

// pagesRuleGrant 是一個 permissions 設定授予 pages 寫入權限的方式。
type pagesRuleGrant struct {
	// Description 是授予方式的白話說明，用在失敗訊息。
	Description string
	// Explicit 為 true 表示是逐項寫出的 pages: write；write-all 這類簡寫與看不出內容的寫法是 false，不管在哪裡都不接受。
	Explicit bool
}

// pagesRuleValues 回傳 mapping 節點裡鍵名等於 key 的每個值節點 (鍵名不分大小寫，所以大小寫不同的寫法也找得到)；節點是 nil 或不是 mapping 時回傳 nil。
// 只看這一層，不往下找。
func pagesRuleValues(node *yaml.Node, key string) []*yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	var values []*yaml.Node
	for i := 0; i+1 < len(node.Content); i += 2 {
		if strings.EqualFold(node.Content[i].Value, key) {
			values = append(values, node.Content[i+1])
		}
	}
	return values
}

// pagesRuleUsesValues 回傳節點底下所有 uses 的文字 (job 層級呼叫 reusable workflow 與步驟層級使用 action 都算，任何一層都找)，順序和檔案裡寫的相同。
// 載入 workflow 時已經拒絕 anchor、alias 與合併鍵，所以逐層往下走就看得到全部的內容。
func pagesRuleUsesValues(node *yaml.Node) []string {
	if node == nil {
		return nil
	}
	var uses []string
	for _, value := range pagesRuleValues(node, "uses") {
		if text, isText := scalarText(value); isText {
			uses = append(uses, strings.TrimSpace(text))
		}
	}
	for _, child := range node.Content {
		uses = append(uses, pagesRuleUsesValues(child)...)
	}
	return uses
}

// pagesRuleCallsDeployPages 判斷 uses 是不是在呼叫 deploy-pages.yml 這個 reusable workflow：
// 去掉 @ 後面的版本之後，路徑以 .github/workflows/deploy-pages.yml 結尾 (./.github/workflows/… 與含 repo 名稱的寫法都算)，不分大小寫。
// 檔名只是前綴相同的其他 workflow (例如 deploy-pages-preview.yml) 不算。
func pagesRuleCallsDeployPages(uses string) bool {
	path, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(uses)), "@")
	return strings.HasSuffix(path, strings.ToLower(WorkflowsDir+"/"+deployPagesFile))
}

// pagesRuleJobs 回傳一份 workflow 的所有 job，順序和檔案裡寫的相同；沒有 jobs 時回傳 nil。
func pagesRuleJobs(workflow *contract.Workflow) []pagesRuleJob {
	var jobs []pagesRuleJob
	for _, jobsNode := range pagesRuleValues(workflow.Document, "jobs") {
		if jobsNode.Kind != yaml.MappingNode {
			continue
		}
		for i := 0; i+1 < len(jobsNode.Content); i += 2 {
			jobs = append(jobs, pagesRuleJob{Name: jobsNode.Content[i].Value, Node: jobsNode.Content[i+1]})
		}
	}
	return jobs
}

// pagesRuleJobCallsDeployPages 判斷一個 job 是不是以 uses 呼叫 deploy-pages.yml (只看 job 自己的 uses，不看步驟)。
func pagesRuleJobCallsDeployPages(job *yaml.Node) bool {
	for _, value := range pagesRuleValues(job, "uses") {
		if text, isText := scalarText(value); isText && pagesRuleCallsDeployPages(text) {
			return true
		}
	}
	return false
}

// pagesRuleGrants 回傳 owner (workflow 最上層或一個 job 的節點) 的 permissions 授予 pages 寫入權限的方式，沒有授予時回傳 nil。
// 會算進去的寫法：
//   - 逐項寫出 pages: write (鍵名與值都不分大小寫)；
//   - permissions: write-all：所有權限都是 write，也包含 pages，這就是「偷偷拿到 pages: write」最容易被忽略的寫法；
//   - 看不出內容的寫法 (permissions 不是 mapping 也不是文字，或 pages 的值不是單純的文字)：一律當成有授予，和 GOFLAGS 的看守一樣寧可多擋；
//
// read-all、{}、pages: read、沒有寫 permissions 都不算 (沒有寫 permissions 時的預設權限由 repo 設定決定，不在 workflow 檔裡，這條規則看不到)。
func pagesRuleGrants(owner *yaml.Node) []pagesRuleGrant {
	var grants []pagesRuleGrant
	for _, node := range pagesRuleValues(owner, "permissions") {
		switch node.Kind {
		case yaml.ScalarNode:
			if strings.EqualFold(strings.TrimSpace(node.Value), pagesRuleWriteAll) {
				grants = append(grants, pagesRuleGrant{Description: "permissions: " + pagesRuleWriteAll + " (所有權限都是 write，包含 pages)"})
			}
		case yaml.MappingNode:
			for _, value := range pagesRuleValues(node, pagesRulePermissionName) {
				text, isText := scalarText(value)
				switch {
				case !isText:
					grants = append(grants, pagesRuleGrant{Description: "pages 的值不是單純的文字 (看不出是不是 write)"})
				case strings.EqualFold(strings.TrimSpace(text), pagesRuleWriteValue):
					grants = append(grants, pagesRuleGrant{Description: "pages: write", Explicit: true})
				}
			}
		default:
			grants = append(grants, pagesRuleGrant{Description: "permissions 的寫法無法逐項確認 (不是 mapping 也不是單純的文字)"})
		}
	}
	return grants
}

// pagesRuleMayHoldPagesWrite 判斷檔名是 fileName 的 workflow 裡的 job，可不可以逐項寫出 pages: write：
// deploy-pages.yml 自己的 job 可以 (真正部署的 job 在這裡)；
// web-cd.yml 裡「以 uses 呼叫 deploy-pages.yml」的 job 也可以，因為呼叫的 job 授予的權限是被呼叫的 workflow 各 job 能拿到的上限，
// 不授予 pages: write，deploy-pages.yml 的部署 job 就拿不到；其他檔案與 web-cd.yml 的其他 job (version、release 等) 都不行。
func pagesRuleMayHoldPagesWrite(fileName string, job pagesRuleJob) bool {
	return fileName == deployPagesFile || (fileName == webCDFile && pagesRuleJobCallsDeployPages(job.Node))
}

// pagesRuleCheckDeployAction 檢查 Pages 規則 1：整個 .github/workflows/ 只有 deploy-pages.yml 使用 actions/deploy-pages。
// 其他 workflow 用它部署，就能不經過 Web CD 的版號關卡把網站換成任意內容。回傳所有問題，空清單代表沒有問題。
func pagesRuleCheckDeployAction(files []pagesRuleFile) []string {
	var problems []string
	for _, file := range files {
		if file.Name == deployPagesFile {
			continue
		}
		for _, uses := range pagesRuleUsesValues(file.Workflow.Document) {
			if usesActionNamed(uses, pagesRuleDeployActionName) {
				problems = append(problems, fmt.Sprintf("%s：%s 使用了 %s (uses: %s)：只有 %s 能部署 GitHub Pages，其他 workflow 使用它，就能不經過 Web CD 的版號關卡把網站換成任意內容", pagesRuleDeployAction, file.Name, pagesRuleDeployActionName, redactDigits(uses), deployPagesFile))
			}
		}
	}
	return problems
}

// pagesRuleCheckWritePermission 檢查 Pages 規則 2：只有 deploy-pages.yml 的 job，以及 web-cd.yml 裡呼叫它的 job 宣告 pages: write (見 pagesRuleMayHoldPagesWrite)。
// 每份 workflow 都要看兩個層級：
//   - workflow 層級的 permissions 授予 pages: write，所有 job 都會拿到，包含會執行第三方套件安裝腳本的 job，任何檔案 (包含 deploy-pages.yml) 都不行；
//   - job 層級的 permissions 授予 pages: write，只有可以的 job 逐項寫出才接受；permissions: write-all 這類簡寫 (也包含 pages) 在哪裡都不接受。
//
// 回傳所有問題，空清單代表沒有問題。
func pagesRuleCheckWritePermission(files []pagesRuleFile) []string {
	var problems []string
	for _, file := range files {
		for _, grant := range pagesRuleGrants(file.Workflow.Document) {
			problems = append(problems, fmt.Sprintf("%s：%s 在 workflow 層級授予了 %s：這會讓整份 workflow 的每個 job 都拿到部署 GitHub Pages 的權限，必須改成只在需要的 job 逐項宣告", pagesRuleWritePermission, file.Name, grant.Description))
		}
		for _, job := range pagesRuleJobs(file.Workflow) {
			for _, grant := range pagesRuleGrants(job.Node) {
				if grant.Explicit && pagesRuleMayHoldPagesWrite(file.Name, job) {
					continue
				}
				problems = append(problems, fmt.Sprintf("%s：%s 的 job %s 授予了 %s：只有 %s 的 job，以及 %s 裡呼叫 %s 的 job 可以逐項寫出 pages: write，其他 job 不行，write-all 這類簡寫也不接受", pagesRuleWritePermission, file.Name, job.Name, grant.Description, deployPagesFile, webCDFile, deployPagesFile))
			}
		}
	}
	return problems
}

// pagesRuleCheckCaller 檢查 Pages 規則 3：整個 .github/workflows/ 只有 web-cd.yml 呼叫 deploy-pages.yml (判斷方式見 pagesRuleCallsDeployPages)。
// 其他 workflow 呼叫它，就能不經過 Web CD 的版號關卡部署網站。回傳所有問題，空清單代表沒有問題。
func pagesRuleCheckCaller(files []pagesRuleFile) []string {
	var problems []string
	for _, file := range files {
		if file.Name == webCDFile {
			continue
		}
		for _, uses := range pagesRuleUsesValues(file.Workflow.Document) {
			if pagesRuleCallsDeployPages(uses) {
				problems = append(problems, fmt.Sprintf("%s：%s 呼叫了 %s (uses: %s)：只有 %s 能呼叫它，其他 workflow 呼叫它，就能不經過 Web CD 的版號關卡部署網站", pagesRuleCaller, file.Name, deployPagesFile, redactDigits(uses), webCDFile))
			}
		}
	}
	return problems
}

// pagesRuleChecks 是三條 Pages 規則的檢查函式，依規則 1 到 3 的順序；新增規則時加在這裡，並補上反例。
var pagesRuleChecks = []func(files []pagesRuleFile) []string{
	pagesRuleCheckDeployAction,
	pagesRuleCheckWritePermission,
	pagesRuleCheckCaller,
}

// pagesRuleCheckAll 對一組 workflow 執行三條 Pages 規則，回傳所有問題 (每個問題都以違反的規則名稱開頭)，空清單代表沒有問題。
func pagesRuleCheckAll(files []pagesRuleFile) []string {
	var problems []string
	for _, check := range pagesRuleChecks {
		problems = append(problems, check(files)...)
	}
	return problems
}

// pagesRuleLoadRepository 載入 .github/workflows/ 底下每一個 .yml／.yaml 檔 (依檔名排序)，包含之後新增的檔案；
// 資料夾讀不到、載入失敗或一個檔案都沒有時讓測試立刻失敗 (沒有檔案可看，規則就沒有意義)。
func pagesRuleLoadRepository(t *testing.T) []pagesRuleFile {
	t.Helper()
	directory, err := contract.RepoPath(WorkflowsDir)
	if err != nil {
		t.Fatalf("找不到 workflow 資料夾 %s：%v", WorkflowsDir, err)
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatalf("讀取資料夾 %s 失敗：%v", directory, err)
	}
	var files []pagesRuleFile
	for _, entry := range entries {
		extension := strings.ToLower(filepath.Ext(entry.Name()))
		if entry.IsDir() || (extension != ".yml" && extension != ".yaml") {
			continue
		}
		files = append(files, pagesRuleFile{Name: entry.Name(), Workflow: loadWorkflowFile(t, entry.Name())})
	}
	if len(files) == 0 {
		t.Fatalf("資料夾 %s 底下沒有任何 .yml 或 .yaml 檔，Pages 規則沒有東西可以檢查", directory)
	}
	return files
}

// spectra-scenario: delivery-pipelines / Do not deploy GitHub Pages directly from a push
// TestReleaseLinesPagesRulesHoldInRepository 確認真實的 .github/workflows/ 通過三條 Pages 規則：
// 只有 deploy-pages.yml 使用 actions/deploy-pages、只有它的 job 與 web-cd.yml 呼叫它的 job 宣告 pages: write、只有 web-cd.yml 呼叫 deploy-pages.yml。
func TestReleaseLinesPagesRulesHoldInRepository(t *testing.T) {
	for _, problem := range pagesRuleCheckAll(pagesRuleLoadRepository(t)) {
		t.Errorf("%s", problem)
	}
}

// TestReleaseLinesPagesRuleScanIsComplete 確認三條 Pages 規則真的看得到它們要看守的對象：
// 規則遇到沒有資料時不會報錯，如果掃描沒看到 (例如 deploy-pages.yml 改了部署的方式、檔名或呼叫端不見了)，規則就會因為沒東西可看而永遠通過。所以這裡要求：
// 掃描看得到 deploy-pages.yml 與 web-cd.yml；deploy-pages.yml 真的使用 actions/deploy-pages、
// 它至少有一個 job 逐項寫出 pages: write；web-cd.yml 真的有 job 以 uses 呼叫 deploy-pages.yml。
func TestReleaseLinesPagesRuleScanIsComplete(t *testing.T) {
	files := pagesRuleLoadRepository(t)
	fileNamed := func(name string) pagesRuleFile {
		t.Helper()
		for _, file := range files {
			if file.Name == name {
				return file
			}
		}
		t.Fatalf("掃描 %s 沒有看到 %s：Pages 規則看守的對象不見了，規則會因為沒東西可看而悄悄失效", WorkflowsDir, name)
		return pagesRuleFile{}
	}
	deployPages := fileNamed(deployPagesFile)
	webCD := fileNamed(webCDFile)

	usesDeployAction := slices.ContainsFunc(pagesRuleUsesValues(deployPages.Workflow.Document), func(uses string) bool {
		return usesActionNamed(uses, pagesRuleDeployActionName)
	})
	if !usesDeployAction {
		t.Errorf("%s 沒有任何步驟使用 %s：規則 1 看不到它要看守的對象，會悄悄失效 (部署的方式改了，規則也要跟著改)", deployPagesFile, pagesRuleDeployActionName)
	}

	hasExplicitWrite := slices.ContainsFunc(pagesRuleJobs(deployPages.Workflow), func(job pagesRuleJob) bool {
		return slices.ContainsFunc(pagesRuleGrants(job.Node), func(grant pagesRuleGrant) bool { return grant.Explicit })
	})
	if !hasExplicitWrite {
		t.Errorf("%s 沒有任何 job 逐項寫出 pages: write：規則 2 看不到它要看守的對象，會悄悄失效 (真正部署的 job 一定要有這個權限)", deployPagesFile)
	}

	if !slices.ContainsFunc(pagesRuleUsesValues(webCD.Workflow.Document), pagesRuleCallsDeployPages) {
		t.Errorf("%s 沒有任何 job 以 uses 呼叫 %s：規則 3 看不到它要看守的對象，會悄悄失效 (Web CD 的 pages job 要呼叫它)", webCDFile, deployPagesFile)
	}
}

// pagesRuleYAML 把每一行接成一份 workflow 文字 (以換行相連，結尾補一個換行)。縮排要自己寫在每一行裡。
func pagesRuleYAML(lines ...string) string {
	return strings.Join(lines, "\n") + "\n"
}

// pagesRuleSneakyWorkflow 組出只有一個 job (名稱 sneaky) 的 workflow 文字，用來合成反例：
// workflowLines 放在 workflow 層級 (on 之後、jobs 之前，沒有就傳 nil)，jobLines 是 job 底下的內容 (每行要自己寫四個空白的縮排)。
func pagesRuleSneakyWorkflow(workflowLines []string, jobLines ...string) string {
	lines := []string{"on: push"}
	lines = append(lines, workflowLines...)
	lines = append(lines, "jobs:", "  sneaky:")
	lines = append(lines, jobLines...)
	return pagesRuleYAML(lines...)
}

// pagesRuleBaseTexts 回傳「合乎規則的樣子」的合成 workflow (檔名 -> 文字)：
// deploy-pages.yml 的部署 job 使用 actions/deploy-pages、逐項寫出 pages: write；
// web-cd.yml 的 pages job 呼叫 deploy-pages.yml 並授予 pages: write，version 與 release job 沒有；
// backend-cd.yml 沒有任何 Pages 的東西。反例以這組為底，只換掉一份檔案。
func pagesRuleBaseTexts() map[string]string {
	return map[string]string{
		deployPagesFile: pagesRuleYAML(
			"on:",
			"  workflow_call:",
			"permissions: {}",
			"jobs:",
			"  build:",
			"    runs-on: ubuntu-latest",
			"    permissions:",
			"      contents: read",
			"    steps:",
			"      - uses: actions/checkout@v6",
			"  deploy:",
			"    needs: build",
			"    runs-on: ubuntu-latest",
			"    permissions:",
			"      pages: write",
			"      id-token: write",
			"    steps:",
			"      - uses: actions/deploy-pages@v5",
		),
		webCDFile: pagesRuleYAML(
			"on:",
			"  workflow_run:",
			"    workflows: [Web CI]",
			"permissions: {}",
			"jobs:",
			"  version:",
			"    runs-on: ubuntu-latest",
			"    permissions:",
			"      contents: read",
			"    steps:",
			"      - uses: actions/checkout@v6",
			"  pages:",
			"    needs: version",
			"    permissions:",
			"      contents: read",
			"      pages: write",
			"      id-token: write",
			"    uses: ./.github/workflows/deploy-pages.yml",
			"  release:",
			"    needs: [version, pages]",
			"    permissions:",
			"      contents: write",
			"    uses: ./.github/workflows/release-component.yml",
		),
		"backend-cd.yml": pagesRuleYAML(
			"on:",
			"  workflow_run:",
			"    workflows: [Backend CI]",
			"permissions: {}",
			"jobs:",
			"  backend:",
			"    permissions:",
			"      contents: write",
			"      id-token: write",
			"    uses: ./.github/workflows/deploy-component.yml",
		),
	}
}

// pagesRuleSyntheticFiles 以 pagesRuleBaseTexts 為底，套用 overrides (檔名 -> 文字，同名的取代、沒有的新增)，
// 載入成可以檢查的 workflow 清單 (依檔名排序)；載入失敗時讓測試立刻失敗。
func pagesRuleSyntheticFiles(t *testing.T, overrides map[string]string) []pagesRuleFile {
	t.Helper()
	texts := pagesRuleBaseTexts()
	maps.Copy(texts, overrides)
	files := make([]pagesRuleFile, 0, len(texts))
	for _, name := range slices.Sorted(maps.Keys(texts)) {
		files = append(files, pagesRuleFile{Name: name, Workflow: loadSyntheticWorkflow(t, texts[name])})
	}
	return files
}

// pagesRuleProblemStart 組出問題訊息的開頭：規則名稱、全形冒號、檔名與一個空白，測試用它確認「問題指出的是這條規則、這份檔案」。
// 規則 1 到 3 的訊息都是這個格式，說明文字裡另外提到的檔名 (例如 web-cd.yml) 不會被誤認成出問題的檔案。
func pagesRuleProblemStart(rule, file string) string {
	return rule + "：" + file + " "
}

// pagesRuleCase 是 TestReleaseLinesPagesRulesReportViolations 的一個反例：把一份 workflow 換成違反規則的內容，確認指定的規則回報問題。
type pagesRuleCase struct {
	// name 是案例名稱，只用在測試輸出。
	name string
	// rule 是這個案例預期回報問題的規則名稱 (pagesRule 開頭的常數)。
	rule string
	// check 是那條規則的檢查函式。
	check func(files []pagesRuleFile) []string
	// file 是被換成反例內容的 workflow 檔名，也是預期問題訊息指出的檔案。
	file string
	// content 是 file 換成的 workflow 文字。
	content string
}

// TestReleaseLinesPagesRulesReportViolations 對三條 Pages 規則各用反例確認它真的會回報問題：
// 在合乎規則的合成 workflow 上，把一份檔案換成違反規則的內容 (別的 workflow 偷偷部署 Pages、拿到 pages: write 或呼叫 deploy-pages.yml)，
// 確認那條規則 (與整體入口 pagesRuleCheckAll) 都回報問題，訊息指出規則名稱與出問題的檔案。這是防止規則寫壞 (永遠通過) 的看守。
// pages: write 的反例涵蓋 workflow 層級與 job 層級的 permissions、permissions: write-all、大小寫不同的寫法與看不出內容的寫法。
func TestReleaseLinesPagesRulesReportViolations(t *testing.T) {
	if problems := pagesRuleCheckAll(pagesRuleSyntheticFiles(t, nil)); len(problems) != 0 {
		t.Fatalf("反例的底 (合乎規則的合成 workflow) 本身不該有問題，實際的問題是 %q", problems)
	}

	// 沒有 pages 權限、不呼叫任何 Pages 相關東西的普通 job 內容，反例裡不是重點的 job 用它
	plainJob := []string{"    runs-on: ubuntu-latest", "    steps:", "      - run: echo hello"}
	// 呼叫 deploy-pages.yml 的 job 內容
	callPagesJob := []string{"    uses: ./.github/workflows/deploy-pages.yml"}
	// 呼叫 release-component.yml 的 job 內容
	callReleaseJob := []string{"    uses: ./.github/workflows/release-component.yml"}
	// withJob 回傳在 job 內容前面加上 permissions 設定的內容
	withJob := func(permissions []string, job []string) []string {
		return append(slices.Clone(permissions), job...)
	}
	// pagesWrite 是 job 層級逐項寫出 pages: write 的 permissions 內容
	pagesWrite := []string{"    permissions:", "      pages: write"}

	cases := []pagesRuleCase{
		{"規則 1：別的 workflow 的步驟使用 actions/deploy-pages", pagesRuleDeployAction, pagesRuleCheckDeployAction, "backend-cd.yml",
			pagesRuleSneakyWorkflow(nil, "    runs-on: ubuntu-latest", "    steps:", "      - uses: actions/deploy-pages@v5")},
		{"規則 1：以 commit SHA 固定的 actions/deploy-pages 也算", pagesRuleDeployAction, pagesRuleCheckDeployAction, "backend-go-cd.yml",
			pagesRuleSneakyWorkflow(nil, "    runs-on: ubuntu-latest", "    steps:", "      - uses: actions/deploy-pages@a1b2c3d4e5f6a7b8c9d0a1b2c3d4e5f6a7b8c9d0")},
		{"規則 1：大小寫不同的 Actions/Deploy-Pages 也算", pagesRuleDeployAction, pagesRuleCheckDeployAction, "platform-cd.yml",
			pagesRuleSneakyWorkflow(nil, "    runs-on: ubuntu-latest", "    steps:", "      - uses: Actions/Deploy-Pages@v5")},
		{"規則 1：web-cd.yml 只能呼叫 deploy-pages.yml，不能自己使用 actions/deploy-pages", pagesRuleDeployAction, pagesRuleCheckDeployAction, webCDFile,
			pagesRuleSneakyWorkflow(nil, "    runs-on: ubuntu-latest", "    steps:", "      - uses: actions/deploy-pages@v5")},

		{"規則 2：別的 workflow 的 job 宣告 pages: write", pagesRuleWritePermission, pagesRuleCheckWritePermission, "backend-cd.yml",
			pagesRuleSneakyWorkflow(nil, withJob(pagesWrite, plainJob)...)},
		{"規則 2：別的 workflow 在 workflow 層級宣告 pages: write", pagesRuleWritePermission, pagesRuleCheckWritePermission, "backend-cd.yml",
			pagesRuleSneakyWorkflow([]string{"permissions:", "  pages: write"}, plainJob...)},
		{"規則 2：別的 workflow 呼叫 deploy-pages.yml 的 job 宣告 pages: write 也不行", pagesRuleWritePermission, pagesRuleCheckWritePermission, "backend-cd.yml",
			pagesRuleSneakyWorkflow(nil, withJob(pagesWrite, callPagesJob)...)},
		{"規則 2：web-cd.yml 在 workflow 層級宣告 pages: write (即使有 job 呼叫 deploy-pages.yml)", pagesRuleWritePermission, pagesRuleCheckWritePermission, webCDFile,
			pagesRuleSneakyWorkflow([]string{"permissions:", "  pages: write"}, callPagesJob...)},
		{"規則 2：web-cd.yml 不是呼叫 deploy-pages.yml 的 job 宣告 pages: write", pagesRuleWritePermission, pagesRuleCheckWritePermission, webCDFile,
			pagesRuleSneakyWorkflow(nil, withJob(pagesWrite, callReleaseJob)...)},
		{"規則 2：deploy-pages.yml 在 workflow 層級宣告 pages: write (所有 job 都會拿到)", pagesRuleWritePermission, pagesRuleCheckWritePermission, deployPagesFile,
			pagesRuleSneakyWorkflow([]string{"permissions:", "  pages: write"}, plainJob...)},
		{"規則 2：別的 workflow 的 job 用 permissions: write-all", pagesRuleWritePermission, pagesRuleCheckWritePermission, "backend-cd.yml",
			pagesRuleSneakyWorkflow(nil, withJob([]string{"    permissions: write-all"}, plainJob)...)},
		{"規則 2：別的 workflow 在 workflow 層級用 permissions: write-all", pagesRuleWritePermission, pagesRuleCheckWritePermission, "backend-cd.yml",
			pagesRuleSneakyWorkflow([]string{"permissions: write-all"}, plainJob...)},
		{"規則 2：web-cd.yml 呼叫 deploy-pages.yml 的 job 用 write-all 也不接受", pagesRuleWritePermission, pagesRuleCheckWritePermission, webCDFile,
			pagesRuleSneakyWorkflow(nil, withJob([]string{"    permissions: write-all"}, callPagesJob)...)},
		{"規則 2：deploy-pages.yml 的 job 用 write-all 也不接受", pagesRuleWritePermission, pagesRuleCheckWritePermission, deployPagesFile,
			pagesRuleSneakyWorkflow(nil, withJob([]string{"    permissions: write-all"}, plainJob)...)},
		{"規則 2：大小寫不同的 Pages: Write 也算", pagesRuleWritePermission, pagesRuleCheckWritePermission, "platform-cd.yml",
			pagesRuleSneakyWorkflow(nil, withJob([]string{"    permissions:", "      Pages: Write"}, plainJob)...)},
		{"規則 2：permissions 寫成清單，看不出內容", pagesRuleWritePermission, pagesRuleCheckWritePermission, "backend-go-cd.yml",
			pagesRuleSneakyWorkflow(nil, withJob([]string{"    permissions: [pages]"}, plainJob)...)},

		{"規則 3：別的 workflow 呼叫 deploy-pages.yml", pagesRuleCaller, pagesRuleCheckCaller, "backend-cd.yml",
			pagesRuleSneakyWorkflow(nil, callPagesJob...)},
		{"規則 3：含 repo 名稱與版本的寫法也算", pagesRuleCaller, pagesRuleCheckCaller, "platform-cd.yml",
			pagesRuleSneakyWorkflow(nil, "    uses: leoho0722/naver-blog-image-downloader/.github/workflows/deploy-pages.yml@main")},
		{"規則 3：大小寫不同的路徑也算", pagesRuleCaller, pagesRuleCheckCaller, "backend-go-cd.yml",
			pagesRuleSneakyWorkflow(nil, "    uses: ./.GitHub/Workflows/Deploy-Pages.yml")},
		{"規則 3：deploy-pages.yml 自己呼叫自己也不行", pagesRuleCaller, pagesRuleCheckCaller, deployPagesFile,
			pagesRuleSneakyWorkflow(nil, callPagesJob...)},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := pagesRuleSyntheticFiles(t, map[string]string{c.file: c.content})
			want := pagesRuleProblemStart(c.rule, c.file)

			problems := c.check(files)
			if !hasProblem(problems, want) {
				t.Errorf("反例「%s」應該讓 %s 回報問題，訊息要以 %q 開頭，實際的問題是 %q", c.name, c.rule, want, problems)
			}
			if all := pagesRuleCheckAll(files); !hasProblem(all, want) {
				t.Errorf("反例「%s」也應該讓整體入口 pagesRuleCheckAll 回報同樣的問題，實際的問題是 %q", c.name, all)
			}
		})
	}
}

// pagesRuleAcceptCase 是 TestReleaseLinesPagesRulesAcceptIntendedShape 的一個案例：換掉一份 workflow 之後，三條規則都不該回報問題。
type pagesRuleAcceptCase struct {
	// name 是案例名稱，只用在測試輸出。
	name string
	// overrides 是要換掉或新增的 workflow (檔名 -> 文字)；nil 表示不換，直接用合乎規則的樣子。
	overrides map[string]string
}

// TestReleaseLinesPagesRulesAcceptIntendedShape 確認三條 Pages 規則不會誤報：
// 合乎規則的樣子 (deploy-pages.yml 的部署 job 與 web-cd.yml 呼叫它的 job 各自逐項寫出 pages: write) 沒有問題；
// 其他 workflow 只讀 pages、用 read-all、permissions 是空的，或使用名稱與路徑只是前綴相同的其他 action 與 workflow，也沒有問題；
// 完全沒有 permissions 與 jobs 的 workflow 略過，不會報錯 (與發版線的規則遇到空欄位時略過一致)。
func TestReleaseLinesPagesRulesAcceptIntendedShape(t *testing.T) {
	cases := []pagesRuleAcceptCase{
		{"合乎規則的樣子", nil},
		{"其他 workflow 的 job 只讀 pages", map[string]string{"backend-cd.yml": pagesRuleSneakyWorkflow(nil, "    permissions:", "      pages: read", "    uses: ./.github/workflows/deploy-component.yml")}},
		{"其他 workflow 的 job 用 read-all", map[string]string{"backend-cd.yml": pagesRuleSneakyWorkflow(nil, "    permissions: read-all", "    uses: ./.github/workflows/deploy-component.yml")}},
		{"其他 workflow 的 permissions 是空的", map[string]string{"backend-cd.yml": pagesRuleSneakyWorkflow([]string{"permissions: {}"}, "    uses: ./.github/workflows/deploy-component.yml")}},
		{"名稱只是前綴相同的其他 action", map[string]string{"backend-cd.yml": pagesRuleSneakyWorkflow(nil, "    runs-on: ubuntu-latest", "    steps:", "      - uses: actions/deploy-pages-extra@v1")}},
		{"檔名只是前綴相同的其他 reusable workflow", map[string]string{"backend-cd.yml": pagesRuleSneakyWorkflow(nil, "    uses: ./.github/workflows/deploy-pages-preview.yml")}},
		{"沒有 permissions 也沒有 jobs 的 workflow", map[string]string{"backend-cd.yml": pagesRuleYAML("on: push")}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := pagesRuleSyntheticFiles(t, c.overrides)
			if problems := pagesRuleCheckAll(files); len(problems) != 0 {
				t.Errorf("案例「%s」不該有問題，實際的問題是 %q", c.name, problems)
			}
		})
	}
}
