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
)

// 這個檔案放「CD 觸發來源的唯一性」的看守規則：
// GitHub 的 workflow_run.workflows 是用 workflow 的「名稱」比對，不是用檔名。
// 如果另一個 workflow 檔也取了同樣的名稱，它完成時也會觸發那條 CD，等於多了一個不受控的觸發來源；
// 如果 CI 檔改了名稱而 CD 沒跟著改，CD 就再也等不到自己的 CI。
// 這個檔案以發版線表 (releaseLines) 為準，Backend、Backend Go、Platform、Web 四條線都適用，確認：
//   - 每條 CD 的 on.workflow_run.workflows 恰好一個名稱；
//   - 那條線的 CI 檔的生效名稱就是這個名稱；
//   - 整個 .github/workflows/ 底下 (所有 .yml、.yaml 檔)，生效名稱等於這個名稱的檔案只有那條線的 CI 檔。
//
// 生效名稱是 workflow 最上層的 name；沒寫 name (或寫成空的) 時，GitHub 以檔案路徑 (例如 .github/workflows/foo.yml) 當名稱，這裡也這樣處理。
// 比對的邏輯是純函式 ciTriggerNameProblems (輸入是已經讀好的資料，不碰檔案)，TestCITriggerNameProblems 以反例確認它真的會回報問題；
// TestCDTriggerNamesMatchOnlyTheirCI 則掃描真實的 .github/workflows/，把四條線都餵給它。
// 失敗訊息只列檔名與 workflow 名稱，而且都經過 redactDigits。

const (
	// ciTriggerRuleSingleName 是規則 1 的名稱：每條 CD 的 on.workflow_run.workflows 恰好一個名稱。
	ciTriggerRuleSingleName = "CD 觸發規則 1 (on.workflow_run.workflows 恰好一個名稱)"
	// ciTriggerRuleCIName 是規則 2 的名稱：這條線的 CI 檔的生效名稱等於 CD 列的名稱。
	ciTriggerRuleCIName = "CD 觸發規則 2 (CI 檔的生效名稱等於 CD 列的名稱)"
	// ciTriggerRuleOnlyCI 是規則 3 的名稱：生效名稱等於 CD 列的名稱的檔案，只有這條線的 CI 檔。
	ciTriggerRuleOnlyCI = "CD 觸發規則 3 (只有 CI 檔的生效名稱等於 CD 列的名稱)"
)

// ciTriggerLine 是一條發版線的 CD 觸發資料，純函式 ciTriggerNameProblems 的輸入。
type ciTriggerLine struct {
	// Name 是發版線的名稱 (和發版線表的 Name 一樣)，只用在失敗訊息。
	Name string
	// CDFile 是這條線的 CD workflow 檔名 (帶 on.workflow_run 的那一個，例如 backend-cd.yml)。
	CDFile string
	// CIFile 是這條線的 CI workflow 檔名 (發版線表的 CIFile，例如 backend-ci.yml)。
	CIFile string
	// TriggerNames 是 CD 的 on.workflow_run.workflows 列出的名稱，順序和檔案裡寫的相同；沒有列就是空的。
	TriggerNames []string
}

// ciTriggerQuote 把一段文字 (檔名或 workflow 名稱) 加上雙引號，並遮蔽其中 6 位以上的連續數字，回傳的文字用 %s 印出。
// 失敗訊息裡的檔名與 workflow 名稱都要經過它，CI 的 log 是公開的。
func ciTriggerQuote(text string) string {
	return redactDigits(fmt.Sprintf("%q", text))
}

// ciTriggerQuoteAll 把多段文字各自經過 ciTriggerQuote，再以頓號相連 (沒有任何文字時回傳「沒有」)，回傳的文字用 %s 印出。
func ciTriggerQuoteAll(texts []string) string {
	if len(texts) == 0 {
		return "沒有"
	}
	quoted := make([]string, 0, len(texts))
	for _, text := range texts {
		quoted = append(quoted, ciTriggerQuote(text))
	}
	return strings.Join(quoted, "、")
}

// ciTriggerNameProblems 檢查每條線的 CD 觸發來源是不是唯一，回傳所有問題 (每個問題都以違反的規則名稱開頭)，空清單代表沒有問題。
// effectiveNames 是「檔名 -> 生效名稱」的對照，涵蓋 .github/workflows/ 底下所有 .yml、.yaml 檔 (檔名不含資料夾，例如 backend-ci.yml)。
// 對 lines 的每一條線：
//   - 規則 1：TriggerNames 不是恰好一個名稱 (零個或兩個以上) 時回報，這條線不再檢查規則 2 與 3 (觸發來源本身已經不成立)；
//   - 規則 2：CI 檔不在 effectiveNames 裡 (檔案不存在或檔名是空的)，或它的生效名稱不是 CD 列的名稱 (例如 CI 檔改了 name 而 CD 沒跟著改) 時回報；
//   - 規則 3：effectiveNames 裡 CIFile 以外的任何檔案，生效名稱等於 CD 列的名稱時，每個檔案各回報一次 (包含 CD 自己的檔案與別條線的 CI 檔)。
func ciTriggerNameProblems(lines []ciTriggerLine, effectiveNames map[string]string) []string {
	var problems []string
	scannedFiles := slices.Sorted(maps.Keys(effectiveNames))
	for _, line := range lines {
		if len(line.TriggerNames) != 1 {
			problems = append(problems, fmt.Sprintf("%s：%s 的 CD (%s) 的 on.workflow_run.workflows 必須恰好一個名稱，實際有 %d 個 (%s)：沒有名稱就等不到任何 CI，多個名稱則任何一個名稱的 workflow 完成都會觸發這條 CD", ciTriggerRuleSingleName, nameLabel(line.Name), ciTriggerQuote(line.CDFile), len(line.TriggerNames), ciTriggerQuoteAll(line.TriggerNames)))
			continue
		}
		triggerName := line.TriggerNames[0]

		ciName, ciScanned := effectiveNames[line.CIFile]
		switch {
		case !ciScanned:
			problems = append(problems, fmt.Sprintf("%s：%s 的 CI 檔 %s 不在 %s 的掃描結果裡 (檔名是空的或檔案不存在)：CD (%s) 列的名稱 %s 找不到對應的 CI 檔，CD 等不到 CI", ciTriggerRuleCIName, nameLabel(line.Name), ciTriggerQuote(line.CIFile), WorkflowsDir, ciTriggerQuote(line.CDFile), ciTriggerQuote(triggerName)))
		case ciName != triggerName:
			problems = append(problems, fmt.Sprintf("%s：%s 的 CI 檔 %s 的生效名稱是 %s，不是 CD (%s) 列的 %s：CI 檔改了 name 而 CD 沒跟著改，CD 就等不到這條線的 CI (沒寫 name 的 workflow 以檔案路徑當名稱)", ciTriggerRuleCIName, nameLabel(line.Name), ciTriggerQuote(line.CIFile), ciTriggerQuote(ciName), ciTriggerQuote(line.CDFile), ciTriggerQuote(triggerName)))
		}

		for _, file := range scannedFiles {
			if file == line.CIFile || effectiveNames[file] != triggerName {
				continue
			}
			problems = append(problems, fmt.Sprintf("%s：%s 的 CD (%s) 列的名稱 %s 同時也是 %s 的生效名稱，但它不是這條線的 CI 檔 (%s)：%s 完成時也會觸發這條 CD，別的 workflow 不能取同樣的名稱", ciTriggerRuleOnlyCI, nameLabel(line.Name), ciTriggerQuote(line.CDFile), ciTriggerQuote(triggerName), ciTriggerQuote(file), ciTriggerQuote(line.CIFile), ciTriggerQuote(file)))
		}
	}
	return problems
}

// ciTriggerEffectiveName 回傳一份 workflow 的生效名稱：最上層的 name；沒寫 name、寫成空字串或 null 時，是檔案路徑 .github/workflows/<檔名>。
// name 不是單純的文字 (例如寫成清單) 時讓測試立刻失敗，因為這樣的 workflow GitHub 也不會接受，名稱無從比對。fileName 只用在路徑與失敗訊息。
func ciTriggerEffectiveName(t *testing.T, workflow *contract.Workflow, fileName string) string {
	t.Helper()
	pathName := WorkflowsDir + "/" + fileName
	nameNode, hasName := contract.Lookup(workflow.Document, "name")
	if !hasName || nameNode.ShortTag() == "!!null" {
		return pathName
	}
	name, isText := scalarText(nameNode)
	if !isText {
		t.Fatalf("%s 的 name 必須是單純的文字 (第 %d 行)", fileName, nameNode.Line)
	}
	if name == "" {
		return pathName
	}
	return name
}

// ciTriggerEffectiveNames 掃描 .github/workflows/ 底下所有 .yml、.yaml 檔 (包含之後新增的檔案，不含子資料夾)，
// 回傳「檔名 -> 生效名稱」的對照；資料夾讀不到、載入失敗或一個檔案都沒有時讓測試立刻失敗 (沒有檔案可看，規則就沒有意義)。
func ciTriggerEffectiveNames(t *testing.T) map[string]string {
	t.Helper()
	directory, err := contract.RepoPath(WorkflowsDir)
	if err != nil {
		t.Fatalf("找不到 workflow 資料夾 %s：%v", WorkflowsDir, err)
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatalf("讀取資料夾 %s 失敗：%v", directory, err)
	}
	effectiveNames := map[string]string{}
	for _, entry := range entries {
		extension := strings.ToLower(filepath.Ext(entry.Name()))
		if entry.IsDir() || (extension != ".yml" && extension != ".yaml") {
			continue
		}
		effectiveNames[entry.Name()] = ciTriggerEffectiveName(t, loadWorkflowFile(t, entry.Name()), entry.Name())
	}
	if len(effectiveNames) == 0 {
		t.Fatalf("資料夾 %s 底下沒有任何 .yml 或 .yaml 檔，CD 觸發來源沒有東西可以檢查", directory)
	}
	return effectiveNames
}

// ciTriggerLines 從發版線表 (releaseLines) 與每條線 CD 的 on.workflow_run.workflows，讀出四條線的 CD 觸發資料。
// CD 的檔名取自發版線表的 CallerFile，CI 的檔名取自 CIFile，不另外寫死一份清單；
// 檔名是空的線不載入 CD (讀不到就維持空清單)，由呼叫端的測試讓它失敗，不會被略過。
func ciTriggerLines(t *testing.T) []ciTriggerLine {
	t.Helper()
	var lines []ciTriggerLine
	for _, release := range releaseLines(t) {
		line := ciTriggerLine{Name: release.Name, CDFile: release.CallerFile, CIFile: release.CIFile}
		if release.CallerFile != "" {
			// 沒有 on.workflow_run 時 TriggerNames 是空的，由規則 1 回報
			_, line.TriggerNames = infraCIWorkflowRunFilter(t, loadWorkflowFile(t, release.CallerFile))
		}
		lines = append(lines, line)
	}
	return lines
}

// TestCDTriggerNamesMatchOnlyTheirCI 確認真實的 .github/workflows/ 通過三條 CD 觸發規則：
// Backend、Backend Go、Platform、Web 四條線的 CD 都只列一個名稱，那個名稱就是自己 CI 檔的生效名稱，
// 而且整個資料夾沒有別的檔案取同樣的名稱。
// 規則遇到空資料會略過，所以先確認四條線都有一筆輸入、CD 與 CI 的檔名都有值、而且掃描真的看到了這些檔案，規則才不會因為沒東西可看而悄悄失效。
func TestCDTriggerNamesMatchOnlyTheirCI(t *testing.T) {
	lines := ciTriggerLines(t)
	effectiveNames := ciTriggerEffectiveNames(t)

	wantNames := []string{"Backend", "Backend Go", "Platform", "Web"}
	names := make([]string, 0, len(lines))
	for _, line := range lines {
		names = append(names, line.Name)
	}
	if !slices.Equal(names, wantNames) {
		t.Fatalf("CD 觸發資料必須依序是 %q 四條發版線，實際是 %q", wantNames, names)
	}

	for _, line := range lines {
		files := []struct {
			// label 是檔案的白話名稱，只用在失敗訊息。
			label string
			// name 是檔名。
			name string
		}{
			{"CD workflow 檔名", line.CDFile},
			{"CI workflow 檔名", line.CIFile},
		}
		for _, file := range files {
			if file.name == "" {
				t.Errorf("發版線 %s 的%s是空的：規則會把空欄位當成「這條線沒有」而略過，一定要讀到值", nameLabel(line.Name), file.label)
				continue
			}
			if _, scanned := effectiveNames[file.name]; !scanned {
				t.Errorf("掃描 %s 沒有看到發版線 %s 的%s %s：規則看守的對象不見了，會悄悄失效", WorkflowsDir, nameLabel(line.Name), file.label, ciTriggerQuote(file.name))
			}
		}
	}

	for _, problem := range ciTriggerNameProblems(lines, effectiveNames) {
		t.Errorf("%s", problem)
	}
}

// ciTriggerFixture 回傳合乎規則的合成資料，反例以它為底：
// 四條線各有一個 CD 檔、一個 CI 檔，CD 只列自己 CI 的名稱；effectiveNames 另外有一個與 CD 無關的 workflow (Deploy Component) 與一個沒寫 name 的 workflow (以路徑當名稱)。
// 每次呼叫都回傳全新的資料，反例可以放心修改。
func ciTriggerFixture() ([]ciTriggerLine, map[string]string) {
	lines := []ciTriggerLine{
		{Name: "Backend", CDFile: "backend-cd.yml", CIFile: "backend-ci.yml", TriggerNames: []string{"Backend CI"}},
		{Name: "Backend Go", CDFile: "backend-go-cd.yml", CIFile: "backend-go-ci.yml", TriggerNames: []string{"Backend Go CI"}},
		{Name: "Platform", CDFile: "platform-cd.yml", CIFile: "platform-ci.yml", TriggerNames: []string{"Platform CI"}},
		{Name: "Web", CDFile: "web-cd.yml", CIFile: "web-ci.yml", TriggerNames: []string{"Web CI"}},
	}
	effectiveNames := map[string]string{
		"backend-cd.yml":       "Backend CD",
		"backend-ci.yml":       "Backend CI",
		"backend-go-cd.yml":    "Backend Go CD",
		"backend-go-ci.yml":    "Backend Go CI",
		"platform-cd.yml":      "Platform CD",
		"platform-ci.yml":      "Platform CI",
		"web-cd.yml":           "Web CD",
		"web-ci.yml":           "Web CI",
		"deploy-component.yml": "Deploy Component",
		"unnamed.yml":          WorkflowsDir + "/unnamed.yml",
	}
	return lines, effectiveNames
}

// ciTriggerWant 是反例預期看到的一個問題：問題要提到這條規則的名稱、出問題的那條線，以及指定的檔案。
type ciTriggerWant struct {
	// rule 是預期回報問題的規則名稱 (ciTriggerRule 開頭的常數)。
	rule string
	// file 是問題訊息要提到的檔名 (訊息裡以 ciTriggerQuote 的樣子出現)。
	file string
}

// ciTriggerCase 是 TestCITriggerNameProblems 的一個反例：在合乎規則的合成資料上，替其中一條線放入問題。
type ciTriggerCase struct {
	// name 是案例名稱，只用在測試輸出。
	name string
	// line 是被放入問題的發版線名稱，問題訊息必須指出它，而且不能點名別條線。
	line string
	// mutate 在合成資料上放入問題，lines 與 effectiveNames 都是這個案例專用的複本。
	mutate func(lines []ciTriggerLine, effectiveNames map[string]string)
	// wants 是預期回報的問題，每一個都必須出現。
	wants []ciTriggerWant
}

// ciTriggerCasesFor 回傳針對合成資料裡第 index 條線的所有反例：另一個檔案同名、CI 檔改名、CD 列了不是一個的名稱等。
// 每條線都用同一組反例，確認四條線都真的被檢查。
func ciTriggerCasesFor(index int) []ciTriggerCase {
	baseLines, _ := ciTriggerFixture()
	line := baseLines[index]
	triggerName := line.TriggerNames[0]
	// otherLine 是和這條線不同的另一條線，用來做「CD 接到別條線的 CI」的反例
	otherLine := baseLines[(index+1)%len(baseLines)]

	return []ciTriggerCase{
		{"另一個檔案同名", line.Name,
			func(lines []ciTriggerLine, effectiveNames map[string]string) {
				effectiveNames["rogue.yml"] = triggerName
			},
			[]ciTriggerWant{{ciTriggerRuleOnlyCI, "rogue.yml"}}},
		{"CI 檔以外有兩個檔案同名", line.Name,
			func(lines []ciTriggerLine, effectiveNames map[string]string) {
				effectiveNames["rogue-one.yml"] = triggerName
				effectiveNames["rogue-two.yml"] = triggerName
			},
			[]ciTriggerWant{{ciTriggerRuleOnlyCI, "rogue-one.yml"}, {ciTriggerRuleOnlyCI, "rogue-two.yml"}}},
		{"CD 自己的檔案取了它列的名稱", line.Name,
			func(lines []ciTriggerLine, effectiveNames map[string]string) {
				effectiveNames[line.CDFile] = triggerName
			},
			[]ciTriggerWant{{ciTriggerRuleOnlyCI, line.CDFile}}},
		{"CI 檔改名而且別的檔案取了原本的名稱", line.Name,
			func(lines []ciTriggerLine, effectiveNames map[string]string) {
				effectiveNames[line.CIFile] = "Renamed CI"
				effectiveNames["rogue.yml"] = triggerName
			},
			[]ciTriggerWant{{ciTriggerRuleCIName, line.CIFile}, {ciTriggerRuleOnlyCI, "rogue.yml"}}},
		{"沒寫 name 的檔案以路徑當名稱，CD 列的是那個路徑", line.Name,
			func(lines []ciTriggerLine, effectiveNames map[string]string) {
				effectiveNames["rogue.yml"] = WorkflowsDir + "/rogue.yml"
				lines[index].TriggerNames = []string{WorkflowsDir + "/rogue.yml"}
			},
			[]ciTriggerWant{{ciTriggerRuleCIName, line.CIFile}, {ciTriggerRuleOnlyCI, "rogue.yml"}}},
		{"CD 接到別條線的 CI", line.Name,
			func(lines []ciTriggerLine, effectiveNames map[string]string) {
				lines[index].TriggerNames = slices.Clone(otherLine.TriggerNames)
			},
			[]ciTriggerWant{{ciTriggerRuleCIName, line.CIFile}, {ciTriggerRuleOnlyCI, otherLine.CIFile}}},
		{"CI 檔改名", line.Name,
			func(lines []ciTriggerLine, effectiveNames map[string]string) {
				effectiveNames[line.CIFile] = "Renamed CI"
			},
			[]ciTriggerWant{{ciTriggerRuleCIName, line.CIFile}}},
		{"CI 檔不在掃描結果裡", line.Name,
			func(lines []ciTriggerLine, effectiveNames map[string]string) {
				delete(effectiveNames, line.CIFile)
			},
			[]ciTriggerWant{{ciTriggerRuleCIName, line.CIFile}}},
		{"CI 檔名是空的", line.Name,
			func(lines []ciTriggerLine, effectiveNames map[string]string) {
				lines[index].CIFile = ""
			},
			[]ciTriggerWant{{ciTriggerRuleCIName, ""}}},
		{"CD 列了兩個名稱", line.Name,
			func(lines []ciTriggerLine, effectiveNames map[string]string) {
				lines[index].TriggerNames = []string{triggerName, "Other CI"}
			},
			[]ciTriggerWant{{ciTriggerRuleSingleName, line.CDFile}}},
		{"CD 列了兩個相同的名稱", line.Name,
			func(lines []ciTriggerLine, effectiveNames map[string]string) {
				lines[index].TriggerNames = []string{triggerName, triggerName}
			},
			[]ciTriggerWant{{ciTriggerRuleSingleName, line.CDFile}}},
		{"CD 沒有列任何名稱", line.Name,
			func(lines []ciTriggerLine, effectiveNames map[string]string) {
				lines[index].TriggerNames = nil
			},
			[]ciTriggerWant{{ciTriggerRuleSingleName, line.CDFile}}},
	}
}

// TestCITriggerNameProblems 對 CD 觸發規則用反例確認它真的會回報問題：
// 在合乎規則的合成資料上，替四條線 (Backend、Backend Go、Platform、Web) 各放入同一組反例，
// 反例涵蓋另一個檔案同名 (一個、兩個、CD 自己的檔案)、CI 檔改名 (含別的檔案取走原本的名稱)、沒寫 name 的檔案以路徑當名稱、CD 接到別條線的 CI、CI 檔不存在或檔名是空的、CD 列了兩個名稱或沒有名稱。
// 每個反例都確認問題訊息提到規則名稱、那條線與出問題的檔案，而且每個問題都只點名這條線 (不牽連別條線)。這是防止規則寫壞 (永遠通過) 的看守。
func TestCITriggerNameProblems(t *testing.T) {
	baseLines, baseNames := ciTriggerFixture()
	if problems := ciTriggerNameProblems(baseLines, baseNames); len(problems) != 0 {
		t.Fatalf("反例的底 (合乎規則的合成資料) 本身不該有問題，實際的問題是 %q", problems)
	}

	for index, baseLine := range baseLines {
		for _, c := range ciTriggerCasesFor(index) {
			t.Run(baseLine.Name+"："+c.name, func(t *testing.T) {
				lines, effectiveNames := ciTriggerFixture()
				c.mutate(lines, effectiveNames)

				problems := ciTriggerNameProblems(lines, effectiveNames)
				for _, want := range c.wants {
					if !hasProblem(problems, want.rule, nameLabel(c.line), ciTriggerQuote(want.file)) {
						t.Errorf("反例「%s」應該回報 %s，訊息要提到 %s 與檔案 %s，實際的問題是 %q", c.name, want.rule, nameLabel(c.line), ciTriggerQuote(want.file), problems)
					}
				}
				for _, problem := range problems {
					if !strings.Contains(problem, nameLabel(c.line)) {
						t.Errorf("反例「%s」只動了 %s，問題卻沒有指向它 (牽連了別條線)：%s", c.name, nameLabel(c.line), problem)
					}
				}
			})
		}
	}
}

// TestCITriggerNameProblemsAcceptIntendedShape 確認 CD 觸發規則不會誤報：
// 合乎規則的合成資料沒有問題；CI 檔沒寫 name (生效名稱是檔案路徑) 而 CD 列的就是那個路徑也沒有問題；
// 別的 workflow 名稱只是和 CD 列的名稱前綴相同或大小寫不同 (GitHub 的比對要完全一致) 也沒有問題；
// 完全沒有發版線時沒有東西可以檢查，不會報錯 (真實檢查由 TestCDTriggerNamesMatchOnlyTheirCI 先確認四條線都有輸入)。
func TestCITriggerNameProblemsAcceptIntendedShape(t *testing.T) {
	cases := []struct {
		// name 是案例名稱，只用在測試輸出。
		name string
		// mutate 在合成資料上做不構成問題的調整，回傳要檢查的發版線 (可以是原本的 lines，也可以是別的清單)。
		mutate func(lines []ciTriggerLine, effectiveNames map[string]string) []ciTriggerLine
	}{
		{"合乎規則的樣子", func(lines []ciTriggerLine, effectiveNames map[string]string) []ciTriggerLine {
			return lines
		}},
		{"CI 檔沒寫 name，CD 列的是它的路徑", func(lines []ciTriggerLine, effectiveNames map[string]string) []ciTriggerLine {
			effectiveNames[lines[0].CIFile] = WorkflowsDir + "/" + lines[0].CIFile
			lines[0].TriggerNames = []string{WorkflowsDir + "/" + lines[0].CIFile}
			return lines
		}},
		{"別的 workflow 名稱只是前綴相同", func(lines []ciTriggerLine, effectiveNames map[string]string) []ciTriggerLine {
			effectiveNames["extra.yml"] = "Backend CI Extra"
			return lines
		}},
		{"別的 workflow 名稱只是大小寫不同", func(lines []ciTriggerLine, effectiveNames map[string]string) []ciTriggerLine {
			effectiveNames["extra.yml"] = "backend ci"
			return lines
		}},
		{"沒有任何發版線", func(lines []ciTriggerLine, effectiveNames map[string]string) []ciTriggerLine {
			return nil
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			lines, effectiveNames := ciTriggerFixture()
			lines = c.mutate(lines, effectiveNames)
			if problems := ciTriggerNameProblems(lines, effectiveNames); len(problems) != 0 {
				t.Errorf("案例「%s」不該有問題，實際的問題是 %q", c.name, problems)
			}
		})
	}
}

// TestCITriggerNameProblemsRedactDigits 確認問題訊息裡的檔名與 workflow 名稱都經過 redactDigits：
// CD 列的名稱、CI 檔的生效名稱與別的檔案同名時印出的名稱，只要含 6 位以上的連續數字，訊息裡都只能出現 <連續數字>，不能出現原本的數字。
func TestCITriggerNameProblemsRedactDigits(t *testing.T) {
	// digitRun 是 12 位的連續數字，問題訊息裡不能出現它。
	const digitRun = "123456789012"
	lines, effectiveNames := ciTriggerFixture()
	// 第一條線：CD 列了兩個名稱，名稱含連續數字 (規則 1)
	lines[0].TriggerNames = []string{"Release " + digitRun, "Other " + digitRun}
	// 第二條線：CD 列的名稱含連續數字，CI 檔改名、另一個檔案取走原本的名稱 (規則 2 與規則 3)
	lines[1].TriggerNames = []string{"Release " + digitRun}
	effectiveNames[lines[1].CIFile] = "Renamed " + digitRun
	effectiveNames["rogue.yml"] = "Release " + digitRun

	problems := ciTriggerNameProblems(lines, effectiveNames)
	for _, rule := range []string{ciTriggerRuleSingleName, ciTriggerRuleCIName, ciTriggerRuleOnlyCI} {
		if !hasProblem(problems, rule, "<連續數字>") {
			t.Errorf("%s 的問題訊息必須把名稱裡的連續數字換成 <連續數字>，實際的問題數是 %d", rule, len(problems))
		}
	}
	for _, problem := range problems {
		if strings.Contains(problem, digitRun) {
			t.Errorf("問題訊息不能印出名稱裡的連續數字，必須經過 redactDigits")
		}
	}
}

// TestCITriggerEffectiveName 確認生效名稱的取法：
// 有 name 就是 name 的文字；沒寫 name、name 是空字串或 null 時，是檔案路徑 .github/workflows/<檔名>。
func TestCITriggerEffectiveName(t *testing.T) {
	cases := []struct {
		// name 是案例名稱，只用在失敗訊息。
		name string
		// content 是 workflow 的 YAML 文字。
		content string
		// want 是預期的生效名稱。
		want string
	}{
		{"有 name", "name: Sample CI\non: push\n", "Sample CI"},
		{"有 name，帶引號", "name: \"Sample CI\"\non: push\n", "Sample CI"},
		{"沒寫 name", "on: push\n", WorkflowsDir + "/sample.yml"},
		{"name 是空字串", "name: \"\"\non: push\n", WorkflowsDir + "/sample.yml"},
		{"name 是 null", "name:\non: push\n", WorkflowsDir + "/sample.yml"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			workflow := loadSyntheticWorkflow(t, c.content)
			if got := ciTriggerEffectiveName(t, workflow, "sample.yml"); got != c.want {
				t.Errorf("案例「%s」：預期生效名稱 %q，實際是 %q", c.name, c.want, got)
			}
		})
	}
}
