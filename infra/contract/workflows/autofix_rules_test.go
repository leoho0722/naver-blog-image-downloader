package workflows

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// 這個檔案放「自動修正 job 的安全規則」這一類的 CI workflow 檢查規則：
// 檢查 job 最後要有「不會自動修正時失敗」的保險步驟，自動修正 job 的 if 要對得上檢查 job 的輸出，
// 任何步驟都不能帶不安全的修正 (--unsafe-fixes) 與 --config，安裝工具的 action 要明確關閉快取。
// 「先檢查、通過才推送」的規則放在 push_verification_rules_test.go。
// Backend CI、Backend Go CI、Web CI 與 Infra CI 共用，每條規則都有對應的表格測試：
// 「不會自動修正時失敗」的保險步驟、自動修正 job 的 if 對得上檢查 job 的輸出、安裝工具的 action 關閉快取，四個 workflow 都會用到；
// 不帶不安全的修正與 --config 的規則 (requireNoUnsafeFixes) 目前只有 Backend CI 呼叫。

// 以下是「會把修正推回 repo 的自動修正 job」共用的安全規則：先檢查、通過才推送，不帶不安全的修正，不還原快取，
// 第三方 action 以 commit SHA 固定 (另外還有「同一個 action 在各處的版本一致」的檢查)。
// 判斷的部分同樣寫成不需要 *testing.T 的純函式 (回傳問題清單，空清單代表通過)，
// 名稱以 require 開頭的函式負責載入 workflow 並把問題轉成測試失敗。命名不帶特定 workflow，Backend CI、Backend Go CI、Web CI 與 Infra CI 共用。

// cannotAutofixClause 是「這次不會自動修正」的 if 條件：不是 pull_request 觸發 (push 與手動執行都沒有自動修正)，
// 或是 PR 來自 fork (修正推不回 fork)。檢查 job 最後一個「不會自動修正時失敗」的步驟，if 必須有這一段。
const cannotAutofixClause = "(github.event_name != 'pull_request' || github.event.pull_request.head.repo.full_name != github.repository)"

// endsWithExitOne 判斷 run 最後一行 (略過空白行與註解行，反斜線接續的行先接成一行) 是不是單獨一行 exit 1。
// 要求單獨一行是為了排除有條件的寫法 (cmd || exit 1、if 區塊裡的 exit 1) 與 exit 1 後面又接別的指令 (exit 1 || true)，
// 這些寫法都可能讓步驟沒有以非零結束。
func endsWithExitOne(run string) bool {
	lines := strings.Split(strings.ReplaceAll(run, "\\\n", " "), "\n")
	for index := len(lines) - 1; index >= 0; index-- {
		trimmed := strings.TrimSpace(lines[index])
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		return trimmed == "exit 1"
	}
	return false
}

// autofixFallbackProblems 檢查檢查 job 最後一個步驟是不是「不會自動修正時失敗」的步驟，回傳所有不符之處 (全部符合時是空清單)：
// 沒有任何步驟就無從檢查；最後一個步驟的 if 以 && 切開後必須剛好兩段，一段等於 failureClause (檢查有問題，壓空白之後比對)，
// 另一段等於 cannotAutofixClause (PR 以外與 fork 的 PR)；
// run 的最後必須單獨一行 exit 1 (見 endsWithExitOne)，而且不能設 continue-on-error，否則步驟失敗時 job 不會失敗。
func autofixFallbackProblems(steps []stepView, failureClause string) []string {
	if len(steps) == 0 {
		return []string{"沒有任何步驟，找不到最後一個「不會自動修正時失敗」的步驟"}
	}
	last := steps[len(steps)-1]
	var problems []string

	clauses := conditionClauses(last.If)
	wantFailure := strings.Join(strings.Fields(failureClause), " ")
	if !slices.Contains(clauses, wantFailure) {
		problems = append(problems, fmt.Sprintf("最後一個步驟 (%s) 的 if 缺少條件 %q (檢查有問題才需要失敗)，實際的條件是 %q", last.Name, wantFailure, redactAll(clauses)))
	}
	if !slices.Contains(clauses, cannotAutofixClause) {
		problems = append(problems, fmt.Sprintf("最後一個步驟 (%s) 的 if 缺少條件 %q (PR 以外與來自 fork 的 PR 都不會自動修正，兩種情況都要失敗；只排除 push 會讓 fork 的 PR 與手動執行的問題被悄悄放過)，實際的條件是 %q", last.Name, cannotAutofixClause, redactAll(clauses)))
	}
	if len(clauses) != 2 {
		problems = append(problems, fmt.Sprintf("最後一個步驟 (%s) 的 if 必須剛好是兩段以 && 串起來的條件 (檢查有問題，以及不會自動修正)，實際有 %d 段：%q", last.Name, len(clauses), redactAll(clauses)))
	}

	if !endsWithExitOne(last.Run) {
		problems = append(problems, fmt.Sprintf("最後一個步驟 (%s) 的 run 最後必須單獨一行 exit 1，條件成立時它才會讓 job 失敗；沒有的話，不會自動修正的問題會被悄悄放過", last.Name))
	}
	if last.ContinueOnError != "" && last.ContinueOnError != "false" {
		problems = append(problems, fmt.Sprintf("最後一個步驟 (%s) 不能設 continue-on-error (實際是 %q)，否則這個步驟失敗時 job 仍然成功", last.Name, redactDigits(last.ContinueOnError)))
	}
	return problems
}

// requireAutofixFallback 確認 workflow 裡 jobName 這個 job 的最後一個步驟是「不會自動修正時失敗」的步驟 (見 autofixFallbackProblems)；
// failureClause 是檢查有問題的條件，Backend CI 與 Backend Go CI 各自不同。
func requireAutofixFallback(t *testing.T, workflow *contract.Workflow, jobName, failureClause string) {
	t.Helper()
	steps := jobSteps(t, mustJob(t, workflow, jobName), jobName)
	for _, problem := range autofixFallbackProblems(steps, failureClause) {
		t.Errorf("job %s：%s", jobName, problem)
	}
}

// skippableCheckProblems 檢查「結果交給修正 job 與最後失敗步驟判斷」的檢查步驟 (id 是 lint_check、format_check、gofmt_check)，回傳不符之處 (符合時是空清單)：
// 不能有 if。條件不成立時步驟被略過，outcome 是 skipped 而不是 failure，job 的輸出是 false，
// 最後的失敗步驟與修正 job 都不會執行，格式問題就沒有任何地方會回報。訊息不印出 if 的原文。
func skippableCheckProblems(step stepView) []string {
	if step.If == "" {
		return nil
	}
	return []string{fmt.Sprintf("%s 步驟不能有 if：條件不成立時步驟被略過，outcome 是 skipped 而不是 failure，最後的失敗步驟與修正 job 都不會執行", redactDigits(step.ID))}
}

// TestSkippableCheckProblems 確認檢查步驟不能有 if：沒有 if 才通過，限定 PR、限定 push、always() 都不通過。
func TestSkippableCheckProblems(t *testing.T) {
	check := stepView{Name: "Check gofmt", ID: "gofmt_check", Run: "gofmt -l .", ContinueOnError: "true"}
	withIf := func(condition string) []string {
		step := check
		step.If = condition
		return skippableCheckProblems(step)
	}
	expectProblem(t, "沒有 if", withIf(""), "")
	for _, condition := range []string{"github.event_name == 'pull_request'", "github.event_name == 'push'", "always()"} {
		expectProblem(t, "if: "+condition, withIf(condition), "gofmt_check 步驟不能有 if")
	}
}

// isGofmtWriteInvocation 判斷一串 token 是不是會改寫檔案的 gofmt：任何位置有程式名稱剛好是 gofmt 的 token，
// 後面有 -w (Go 的 flag 套件也接受 --w 與 -w=true)；go fmt 等同 gofmt -l -w，也算。
func isGofmtWriteInvocation(tokens []string) bool {
	for index, token := range tokens {
		rest := tokens[index+1:]
		switch programName(token) {
		case "gofmt":
			if slices.ContainsFunc(rest, func(option string) bool {
				name, value, hasValue := strings.Cut(strings.TrimPrefix(option, "-"), "=")
				return (name == "-w" || name == "w") && strings.HasPrefix(option, "-") && (!hasValue || value != "false")
			}) {
				return true
			}
		case "go":
			if len(rest) > 0 && rest[0] == "fmt" {
				return true
			}
		}
	}
	return false
}

// gofmtWriteProblems 檢查 Go 版修正 job 的所有步驟，回傳所有不符之處 (全部符合時是空清單)：
// 跨所有步驟收集會改寫檔案的 gofmt (含引號內的命令替換)，必須剛好一個，而且完整指令就是 gofmt -w .；
// 帶 -s、-r 這類會改到程式內容的選項、只修正部分檔案，或在另一個步驟再寫一次都不行：修正 commit 推回之前沒有人審查。
func gofmtWriteProblems(steps []stepView) []string {
	// writes 是所有步驟裡會改寫檔案的 gofmt 指令，依出現順序
	var writes [][]string
	for _, step := range steps {
		for _, command := range shellCommands(step.Run) {
			if isGofmtWriteInvocation(command) || slices.ContainsFunc(command, func(token string) bool {
				return isGofmtWriteInvocation(quotedSubstitutionCommand(token))
			}) {
				writes = append(writes, command)
			}
		}
	}
	if len(writes) == 1 && slices.Equal(writes[0], []string{"gofmt", "-w", "."}) {
		return nil
	}
	return []string{fmt.Sprintf("整個 job 必須剛好有一個改寫檔案的指令，而且完整指令是 gofmt -w . (不加 -s、-r 這類會改到程式內容的選項，也不在別的步驟再寫一次)，實際有 %d 個：%s", len(writes), redactCommands(writes))}
}

// requireSingleGofmtWrite 確認 workflow 裡 jobName 這個 Go 版修正 job 剛好以一個 gofmt -w . 修正格式 (見 gofmtWriteProblems)。
func requireSingleGofmtWrite(t *testing.T, workflow *contract.Workflow, jobName string) {
	t.Helper()
	for _, problem := range gofmtWriteProblems(jobSteps(t, mustJob(t, workflow, jobName), jobName)) {
		t.Errorf("job %s：%s", jobName, problem)
	}
}

// TestGofmtWriteProblems 確認 Go 版修正 job 只能有一個 gofmt -w .：前後有只列出檔案的 gofmt -l 也通過；
// 沒有寫入指令、第二個步驟又寫一次、同一步驟寫兩次、帶 -s 或 -r、選項寫成 -w=true 或 --w、只修正部分檔案、
// 以 find、xargs 或命令替換呼叫、改用 go fmt 都不通過。
func TestGofmtWriteProblems(t *testing.T) {
	fix := stepView{Name: "Auto-fix gofmt", Run: "gofmt -w ."}
	verify := stepView{Name: "Verify", Run: "unformatted=\"$(gofmt -l .)\""}
	// run 回傳執行指定指令的步驟
	run := func(command string) stepView { return stepView{Name: "Other", Run: command} }
	cases := []stepProblemCase{
		{"剛好一個 gofmt -w .", []stepView{fix, verify}, ""},
		{"-w=false 不會改寫檔案", []stepView{fix, run("gofmt -w=false -l .")}, ""},
		{"沒有寫入指令", []stepView{verify}, "實際有 0 個"},
		{"第二個步驟又寫一次", []stepView{fix, verify, run("gofmt -w ./platform")}, "實際有 2 個"},
		{"同一步驟寫兩次", []stepView{run("gofmt -w .\ngofmt -w ."), verify}, "實際有 2 個"},
		{"帶 -r 改寫程式", []stepView{fix, run("gofmt -r 'a -> b' -w .")}, "實際有 2 個"},
		{"唯一的一個帶 -s", []stepView{run("gofmt -s -w ."), verify}, "完整指令是 gofmt -w ."},
		{"寫成 -w=true", []stepView{fix, run("gofmt -w=true .")}, "實際有 2 個"},
		{"寫成 --w", []stepView{fix, run("gofmt --w .")}, "實際有 2 個"},
		{"只修正部分檔案", []stepView{run("gofmt -w main.go"), verify}, "完整指令是 gofmt -w ."},
		{"以 xargs 呼叫", []stepView{fix, run("find . -name '*.go' | xargs gofmt -w")}, "實際有 2 個"},
		{"引號內的命令替換", []stepView{fix, run("out=\"$(gofmt -w .)\"")}, "實際有 2 個"},
		{"改用 go fmt", []stepView{fix, run("go fmt ./...")}, "實際有 2 個"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, gofmtWriteProblems(c.steps), c.wantProblem)
	}
}

// needsOutputConditionProblems 檢查修正 job 的 if 條件原文，回傳所有不符之處 (全部符合時是空清單)：
// 修正 job 靠 needs.<檢查 job>.outputs.<輸出名稱> 判斷檢查有沒有問題；檢查 job 若把輸出改名而沒改修正 job 的 if，
// 那個運算式會變成空字串，條件永遠不成立，修正 job 永遠被略過，其他測試卻都通過。所以規則是：
//   - 必須有 if，而且以 && 切開 (conditionClauses：先去掉外層的 ${{ }}，並把多餘的空白與換行壓成一個空格) 之後，
//     必須有一段剛好等於 needs.<checkJob>.outputs.<outputName> == 'true'
//     (寫成 == true、!= 'false'，或整段被括號與 || 包起來都不算剛好一段)；
//   - outputName 必須是檢查 job 實際宣告的輸出 (declaredOutputs，也就是檢查 job 的 outputs 底下的名稱)，沒有宣告的話運算式一定是空字串。
//
// || 出現在括號外時 (例如 a || b && needs.…) 是否會讓條件被繞過，由 pullRequestOnlyConditionProblems 檢查，這裡不重複。
func needsOutputConditionProblems(expression, checkJob, outputName string, declaredOutputs []string) []string {
	if strings.TrimSpace(expression) == "" {
		return []string{fmt.Sprintf("沒有 if 條件：修正 job 必須依 needs.%s.outputs.%s 判斷檢查有沒有問題，沒有 if 的話，沒有問題時也會執行", checkJob, outputName)}
	}
	var problems []string
	wantClause := fmt.Sprintf("needs.%s.outputs.%s == 'true'", checkJob, outputName)
	if clauses := conditionClauses(expression); !slices.Contains(clauses, wantClause) {
		problems = append(problems, fmt.Sprintf("if 缺少剛好一段 %q (修正 job 靠檢查 job 的輸出判斷要不要執行；寫成 == true、!= 'false'，或整段被括號與 || 包起來都不算)，實際的條件是 %q", wantClause, redactAll(clauses)))
	}
	if !slices.Contains(declaredOutputs, outputName) {
		problems = append(problems, fmt.Sprintf("檢查 job %s 沒有宣告輸出 %q (實際宣告的輸出是 %q)：needs.%s.outputs.%s 會是空字串，if 的條件永遠不成立，修正 job 永遠被略過", checkJob, outputName, redactAll(declaredOutputs), checkJob, outputName))
	}
	return problems
}

// requireNeedsOutputCondition 確認 workflow 裡修正 job (autofixJob) 的 if 接得上檢查 job (checkJob) 的輸出 (見 needsOutputConditionProblems)：
// autofixJob 的 needs 必須含 checkJob，if 必須有剛好一段 needs.<checkJob>.outputs.<outputName> == 'true'，
// 而且 outputName 必須是 checkJob 的 outputs 實際宣告的名稱。
func requireNeedsOutputCondition(t *testing.T, workflow *contract.Workflow, autofixJob, checkJob, outputName string) {
	t.Helper()
	fixNode := mustJob(t, workflow, autofixJob)
	if needs := jobNeeds(t, fixNode, autofixJob); !slices.Contains(needs, checkJob) {
		t.Errorf("job %s 的 needs 必須含 %s (實際是 %q)：if 用的 needs.%s.outputs 只有在 needs 裡的 job 才讀得到", autofixJob, checkJob, needs, checkJob)
	}
	expression, _ := textAt(fixNode, "if")
	outputsNode, _ := contract.Lookup(mustJob(t, workflow, checkJob), "outputs")
	for _, problem := range needsOutputConditionProblems(expression, checkJob, outputName, mappingKeys(outputsNode)) {
		t.Errorf("job %s：%s", autofixJob, problem)
	}
}

// unsafeFixesFlag 是 Ruff 允許套用「不安全的修正」的選項；
// 不安全的修正可能改變程式的行為，自動修正的 job 會把結果直接推回 PR 分支、沒有人審查，所以任何步驟都不能帶它。
const unsafeFixesFlag = "--unsafe-fixes"

// ruffConfigFlag 是 Ruff 從指令列傳入設定的選項 (--config "unsafe-fixes = true" 直接寫入設定值，--config 檔案路徑 指向任何位置的設定檔)；
// 它能打開不安全的修正，或讓 Ruff 改用 apps/backend 以外的設定檔，繞過 pyproject.toml 與設定檔掃描的看守，所以任何步驟都不能帶它。
const ruffConfigFlag = "--config"

// forbiddenRuffFlag 描述一個任何步驟都不能帶的 Ruff 選項，以及它的判斷方式與失敗原因。
type forbiddenRuffFlag struct {
	// Flag 是選項名稱，用在失敗訊息。
	Flag string
	// Matches 判斷一個 token 是不是這個選項。
	Matches func(token string) bool
	// Reason 是為什麼任何步驟都不能帶這個選項，會寫進失敗訊息。
	Reason string
}

// forbiddenRuffFlags 是任何步驟都不能帶的 Ruff 選項：--unsafe-fixes (直接打開不安全的修正) 與 --config (從指令列寫入設定或指向別的設定檔)。
var forbiddenRuffFlags = []forbiddenRuffFlag{
	{
		Flag:    unsafeFixesFlag,
		Matches: isUnsafeFixesToken,
		Reason:  "不安全的修正可能改變程式的行為，而自動修正的 job 會把結果直接推回 PR 分支、沒有人審查，所以任何步驟都不能帶它",
	},
	{
		Flag:    ruffConfigFlag,
		Matches: isRuffConfigToken,
		Reason:  "--config 能直接寫入 unsafe-fixes = true，也能指向 apps/backend 以外 (例如 ../../.github/ruff-ci.toml) 的設定檔，繞過 pyproject.toml 與 apps/backend 底下設定檔掃描 (test_build_config_ruff.py) 的看守；Ruff 設定一律寫在 apps/backend/pyproject.toml，不從指令列另外傳入，所以任何步驟都不能帶它",
	},
}

// isUnsafeFixesToken 判斷一個 token 是不是 --unsafe-fixes：以它開頭都算，所以 --unsafe-fixes=true 之類的寫法也抓得到 (--no-unsafe-fixes 是關閉，不算)。
func isUnsafeFixesToken(token string) bool {
	return strings.HasPrefix(token, unsafeFixesFlag)
}

// isRuffConfigToken 判斷一個 token 是不是 --config：剛好是 --config，或以 --config= 開頭 (--config=unsafe-fixes=true) 才算。
// 只是開頭相同的其他選項 (例如 --config-file) 不算，引號內整段文字的開頭是 --config 加空白 (例如 "--config 會繞過 pyproject.toml") 也不算。
func isRuffConfigToken(token string) bool {
	return token == ruffConfigFlag || strings.HasPrefix(token, ruffConfigFlag+"=")
}

// unsafeFixesProblems 檢查步驟清單，回傳所有帶了 forbiddenRuffFlags 選項 (--unsafe-fixes 與 --config) 的地方 (全部沒有時是空清單)：
// 每個步驟 run 裡的每個指令，以及 with 底下的每個輸入 (例如 ruff 的 action 以 args 傳入選項)，只要有 token 符合其中一個選項就算問題
// (判斷方式見 isUnsafeFixesToken 與 isRuffConfigToken)；同一個指令帶了兩個選項時各回報一個問題。
// 不限定是 ruff 指令：Backend CI 目前沒有任何步驟會合法地用到 --config (uv、cfn-lint、docker、go 都沒有)，整份一律禁止最簡單。
// 引號內的整段文字是一個 token (例如 echo 的說明)，除非整段文字剛好符合選項的寫法，否則不算；註解行不算。
func unsafeFixesProblems(steps []stepView) []string {
	var problems []string
	for index, step := range steps {
		for _, command := range shellCommands(step.Run) {
			for _, flag := range forbiddenRuffFlags {
				if slices.ContainsFunc(command, flag.Matches) {
					problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 執行了 %s，帶了 %s：%s", index+1, step.Name, redactCommand(command), flag.Flag, flag.Reason))
				}
			}
		}
		for _, name := range slices.Sorted(maps.Keys(step.With)) {
			for _, flag := range forbiddenRuffFlags {
				if slices.ContainsFunc(shellTokens(step.With[name]), flag.Matches) {
					problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 的 with.%s 帶了 %s (實際是 %q)：%s", index+1, step.Name, name, flag.Flag, redactDigits(step.With[name]), flag.Reason))
				}
			}
		}
	}
	return problems
}

// requireNoUnsafeFixes 確認 workflow 每個 job 的每個步驟都沒有帶 --unsafe-fixes 或 --config (見 unsafeFixesProblems)；
// 沒有 steps 的 job (例如呼叫 reusable workflow 的 job) 略過，但整份 workflow 至少要掃到一個步驟，避免掃描範圍不對、檢查等於沒有做。
func requireNoUnsafeFixes(t *testing.T, workflow *contract.Workflow) {
	t.Helper()
	names, err := workflow.JobNames()
	if err != nil {
		t.Fatalf("%s 取得 job 清單失敗：%v", workflow.Path, err)
	}
	scanned := 0
	for _, name := range names {
		job := mustJob(t, workflow, name)
		if _, hasSteps := contract.Lookup(job, "steps"); !hasSteps {
			continue
		}
		steps := jobSteps(t, job, name)
		scanned += len(steps)
		for _, problem := range unsafeFixesProblems(steps) {
			t.Errorf("job %s：%s", name, problem)
		}
	}
	if scanned == 0 {
		t.Errorf("%s 沒有掃到任何步驟，掃描範圍不對的話，--unsafe-fixes 與 --config 的檢查等於沒有做", workflow.Path)
	}
}

// setupCacheProblems 檢查步驟清單裡的安裝工具步驟，回傳所有不符之處 (全部符合時是空清單)：
// 至少要有一個 uses 指向 actionPrefix 去掉結尾 @ 之後的名稱的步驟，
// 比對方式見 usesActionNamed：不分大小寫 (GitHub 解析 action 名稱時不分大小寫，Astral-Sh/Setup-UV@v10 也是同一個 action)，名稱只是前綴相同的其他 action 不算；
// 而且每一個的 with.<key> 都必須明確寫 false；沒寫 (預設值可能開啟快取) 或寫成其他值 (true、運算式) 都算問題。
// 快取的內容可能被別的 run 寫入，可寫入、會把修正推回 repo 的 job 不還原快取。
func setupCacheProblems(steps []stepView, actionPrefix, key string) []string {
	action := strings.TrimSuffix(actionPrefix, "@")
	var problems []string
	found := 0
	for index, step := range steps {
		if !usesActionNamed(step.Uses, action) {
			continue
		}
		found++
		value, set := step.With[key]
		switch {
		case !set:
			problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 的 %s 沒有設 %s: false：沒寫就是用預設值，而預設可能開啟快取；快取內容可能被別的 run 寫入，可寫入、會把修正推回 repo 的 job 不還原快取", index+1, step.Name, action, key))
		case value != "false":
			problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 的 %s 必須設 %s: false，實際是 %q：快取內容可能被別的 run 寫入，可寫入、會把修正推回 repo 的 job 不還原快取", index+1, step.Name, action, key, redactDigits(value)))
		}
	}
	if found == 0 {
		problems = append(problems, fmt.Sprintf("沒有使用 %s 的步驟：這個 job 必須明確把 %s 設成 false，掃描範圍不對的話，關閉快取的檢查等於沒有做", action, key))
	}
	return problems
}

// requireSetupCacheDisabled 確認 workflow 裡 jobName 這個可寫入的 job，每個 uses 指向 actionPrefix (去掉結尾 @ 之後的名稱，不分大小寫) 的步驟都明確把 with.<key> 設成 false (見 setupCacheProblems)。
func requireSetupCacheDisabled(t *testing.T, workflow *contract.Workflow, jobName, actionPrefix, key string) {
	t.Helper()
	steps := jobSteps(t, mustJob(t, workflow, jobName), jobName)
	for _, problem := range setupCacheProblems(steps, actionPrefix, key) {
		t.Errorf("job %s：%s", jobName, problem)
	}
}

// autofixFallbackCase 是 TestAutofixFallbackProblems 的一組步驟與預期結果。
type autofixFallbackCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// steps 是檢查 job 的步驟。
	steps []stepView
	// failureClause 是檢查有問題的條件。
	failureClause string
	// wantProblem 是預期的問題裡必須含有的文字；空字串表示預期通過。
	wantProblem string
}

// TestAutofixFallbackProblems 確認檢查 job 最後一個「不會自動修正時失敗」的步驟的規則：
// if 剛好兩段，一段是檢查有問題的條件 (Backend CI 是 Ruff 的兩個步驟，Backend Go CI 是 gofmt)，另一段是 cannotAutofixClause
// (順序、外層的 ${{ }}、多餘的空白與換行不影響)，run 最後單獨一行 exit 1，而且沒有 continue-on-error 才通過；
// 條件只排除 push (舊寫法，fork 的 PR 不會失敗)、缺少或換成別的檢查條件、多一段條件、它不是最後一個步驟、
// 沒有 exit 1 (含 exit 0、exit 1 後面還有指令、有條件的 exit 1)、設了 continue-on-error、完全沒有步驟都不通過。
func TestAutofixFallbackProblems(t *testing.T) {
	// pythonFailure 是 Backend CI 判斷 Ruff 檢查有問題的條件。
	const pythonFailure = "(steps.lint_check.outcome == 'failure' || steps.format_check.outcome == 'failure')"
	// goFailure 是 Backend Go CI 判斷 gofmt 檢查有問題的條件。
	const goFailure = "steps.gofmt_check.outcome == 'failure'"
	// failRun 是失敗步驟正確的 run：印出錯誤後以 exit 1 結束。
	const failRun = "echo \"::error::這次不會自動修正，請修正後重新提交\"\nexit 1"
	pythonFallback := stepView{Name: "Fail if Ruff issues cannot be auto-fixed", If: pythonFailure + " && " + cannotAutofixClause, Run: failRun}
	goFallback := stepView{Name: "Fail if unformatted and cannot be auto-fixed", If: goFailure + " &&\n  " + cannotAutofixClause, Run: failRun}
	check := stepView{Name: "Check gofmt", ID: "gofmt_check", Run: "gofmt -l .", ContinueOnError: "true"}

	// withIf 與 withRun 回傳只改 if 或 run 的失敗步驟複本，讓每個案例只寫出和正確寫法不同的地方
	withIf := func(step stepView, condition string) stepView {
		step.If = condition
		return step
	}
	withRun := func(step stepView, run string) stepView {
		step.Run = run
		return step
	}

	cases := []autofixFallbackCase{
		{"Python：Ruff 檢查失敗的條件", []stepView{check, pythonFallback}, pythonFailure, ""},
		{"Go：gofmt 檢查失敗的條件 (換行與多餘的空白)", []stepView{check, goFallback}, goFailure, ""},
		{"兩段條件順序相反", []stepView{check, withIf(goFallback, cannotAutofixClause+" && "+goFailure)}, goFailure, ""},
		{"外層包著 ${{ }}", []stepView{check, withIf(goFallback, "${{ "+goFailure+" && "+cannotAutofixClause+" }}")}, goFailure, ""},
		{"run 最後有空白行與註解行", []stepView{check, withRun(goFallback, failRun+"\n\n# 以上就是整個步驟\n")}, goFailure, ""},
		{"條件只排除 push (舊寫法)", []stepView{check, withIf(goFallback, goFailure+" && github.event_name != 'pull_request'")}, goFailure, "來自 fork 的 PR 都不會自動修正"},
		{"條件只剩下檢查有問題", []stepView{check, withIf(goFallback, goFailure)}, goFailure, "來自 fork 的 PR 都不會自動修正"},
		{"缺少檢查有問題的條件", []stepView{check, withIf(goFallback, cannotAutofixClause)}, goFailure, "檢查有問題才需要失敗"},
		{"檢查有問題的條件換成別的檢查", []stepView{check, pythonFallback}, goFailure, "檢查有問題才需要失敗"},
		{"沒有 if", []stepView{check, withIf(goFallback, "")}, goFailure, "檢查有問題才需要失敗"},
		{"條件多了一段", []stepView{check, withIf(goFallback, goFailure+" && "+cannotAutofixClause+" && github.run_attempt == '1'")}, goFailure, "剛好是兩段"},
		{"失敗步驟後面還有別的步驟", []stepView{check, goFallback, {Name: "Upload report", Run: "echo done"}}, goFailure, "最後一個步驟 (Upload report)"},
		{"沒有 exit 1", []stepView{check, withRun(goFallback, "echo \"::error::這次不會自動修正\"")}, goFailure, "單獨一行 exit 1"},
		{"exit 0", []stepView{check, withRun(goFallback, "echo \"::error::這次不會自動修正\"\nexit 0")}, goFailure, "單獨一行 exit 1"},
		{"exit 1 後面還有指令", []stepView{check, withRun(goFallback, "exit 1\necho done")}, goFailure, "單獨一行 exit 1"},
		{"exit 1 之後接 || true", []stepView{check, withRun(goFallback, "exit 1 || true")}, goFailure, "單獨一行 exit 1"},
		{"有條件的 exit 1", []stepView{check, withRun(goFallback, "test -f missing || exit 1")}, goFailure, "單獨一行 exit 1"},
		{"exit 1 寫在 if 區塊裡", []stepView{check, withRun(goFallback, "if test -f missing; then\n  exit 1\nfi")}, goFailure, "單獨一行 exit 1"},
		{"不是指令步驟", []stepView{check, {Name: "Fail", If: goFallback.If, Uses: "actions/some-action@v1"}}, goFailure, "單獨一行 exit 1"},
		{"設了 continue-on-error", []stepView{check, {Name: goFallback.Name, If: goFallback.If, Run: failRun, ContinueOnError: "true"}}, goFailure, "不能設 continue-on-error"},
		{"沒有任何步驟", nil, goFailure, "沒有任何步驟"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, autofixFallbackProblems(c.steps, c.failureClause), c.wantProblem)
	}
}

// needsOutputCase 是 TestNeedsOutputConditionProblems 的一組 if 條件、檢查 job 的輸出與預期結果。
type needsOutputCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// expression 是修正 job 的 if 條件原文。
	expression string
	// checkJob 是預期 if 要接上的檢查 job 名稱。
	checkJob string
	// outputName 是預期 if 要用的輸出名稱。
	outputName string
	// declaredOutputs 是檢查 job 實際宣告的輸出名稱。
	declaredOutputs []string
	// wantProblem 是預期的問題裡必須含有的文字；空字串表示預期通過。
	wantProblem string
}

// TestNeedsOutputConditionProblems 確認修正 job 的 if 接得上檢查 job 的輸出：
// 以 && 切開 (外層的 ${{ }}、多餘的空白與換行不影響) 之後，必須有一段剛好是 needs.<檢查 job>.outputs.<名稱> == 'true'，
// 而且名稱必須是檢查 job 實際宣告的輸出；輸出名稱打錯 (if 與宣告對不上)、檢查 job 把輸出改名、job 名稱打錯、引用別的 job、
// 寫成 == true、!= 'false'、== 'false'、名稱只是前綴相同、整段被括號與 || 包起來、沒有輸出這一段、沒有 if 都不通過。
func TestNeedsOutputConditionProblems(t *testing.T) {
	const (
		// pythonCondition 是 Backend CI 修正 job 正確的 if 條件。
		pythonCondition = "github.event_name == 'pull_request' &&\n  github.event.pull_request.head.repo.full_name == github.repository &&\n  needs.lint.outputs.issues_found == 'true'"
		// goCondition 是 Backend Go CI 修正 job 正確的 if 條件。
		goCondition = "github.event_name == 'pull_request' &&\n  github.event.pull_request.head.repo.full_name == github.repository &&\n  needs.format.outputs.format_failed == 'true'"
		// wantMissing 是缺少 needs 輸出那一段條件時，說明裡必須出現的文字。
		wantMissing = "缺少剛好一段"
		// wantUndeclared 是引用的輸出在檢查 job 沒有宣告時，說明裡必須出現的文字。
		wantUndeclared = "沒有宣告輸出"
		// wantNoIf 是修正 job 沒有 if 時，說明裡必須出現的文字。
		wantNoIf = "沒有 if 條件"
	)
	declared := []string{"issues_found"}
	cases := []needsOutputCase{
		{"Python 版：PR、本 repo、檢查 job 的輸出三段", pythonCondition, "lint", "issues_found", declared, ""},
		{"Go 版：PR、本 repo、檢查 job 的輸出三段", goCondition, "format", "format_failed", []string{"format_failed"}, ""},
		{"檢查 job 宣告了多個輸出", pythonCondition, "lint", "issues_found", []string{"other", "issues_found"}, ""},
		{"外層包著 ${{ }}", "${{ " + pythonCondition + " }}", "lint", "issues_found", declared, ""},
		{"換行與多餘的空白", "github.event_name  ==  'pull_request'  &&\n\n   needs.lint.outputs.issues_found   ==   'true'", "lint", "issues_found", declared, ""},
		{"只有輸出這一段", "needs.lint.outputs.issues_found == 'true'", "lint", "issues_found", declared, ""},

		{"輸出名稱打錯：宣告是 issues_found，if 寫 ruff_failed", "github.event_name == 'pull_request' && needs.lint.outputs.ruff_failed == 'true'", "lint", "issues_found", declared, wantMissing},
		{"檢查 job 把輸出改名成 ruff_failed，if 沒跟著改", pythonCondition, "lint", "issues_found", []string{"ruff_failed"}, wantUndeclared},
		{"if 與預期的輸出名稱都是 ruff_failed，檢查 job 卻宣告 issues_found", "needs.lint.outputs.ruff_failed == 'true'", "lint", "ruff_failed", declared, wantUndeclared},
		{"檢查 job 沒有宣告任何輸出", pythonCondition, "lint", "issues_found", nil, wantUndeclared},
		{"job 名稱打錯", "github.event_name == 'pull_request' && needs.lintt.outputs.issues_found == 'true'", "lint", "issues_found", declared, wantMissing},
		{"引用別的 job 的同名輸出", "github.event_name == 'pull_request' && needs.format.outputs.issues_found == 'true'", "lint", "issues_found", declared, wantMissing},
		{"輸出名稱只是前綴相同", "needs.lint.outputs.issues_found_extra == 'true'", "lint", "issues_found", declared, wantMissing},
		{"== true 沒有引號", "github.event_name == 'pull_request' && needs.lint.outputs.issues_found == true", "lint", "issues_found", declared, wantMissing},
		{"!= 'false'", "github.event_name == 'pull_request' && needs.lint.outputs.issues_found != 'false'", "lint", "issues_found", declared, wantMissing},
		{"== 'false'", "github.event_name == 'pull_request' && needs.lint.outputs.issues_found == 'false'", "lint", "issues_found", declared, wantMissing},
		{"整段被括號與 || 包起來", "github.event_name == 'pull_request' && (needs.lint.outputs.issues_found == 'true' || true)", "lint", "issues_found", declared, wantMissing},
		{"輸出條件後面以 || 接上別的條件", "needs.lint.outputs.issues_found == 'true' || always()", "lint", "issues_found", declared, wantMissing},
		{"輸出條件只被括號包住也不算剛好一段", "github.event_name == 'pull_request' && (needs.lint.outputs.issues_found == 'true')", "lint", "issues_found", declared, wantMissing},
		{"沒有輸出這一段", "github.event_name == 'pull_request' && github.event.pull_request.head.repo.full_name == github.repository", "lint", "issues_found", declared, wantMissing},

		{"沒有 if", "", "lint", "issues_found", declared, wantNoIf},
		{"if 只有空白與換行", "  \n  ", "lint", "issues_found", declared, wantNoIf},
	}
	for _, c := range cases {
		expectProblem(t, c.name, needsOutputConditionProblems(c.expression, c.checkJob, c.outputName, c.declaredOutputs), c.wantProblem)
	}

	// 兩個毛病同時出現時，兩個都要回報：if 缺少輸出這一段，而且檢查 job 也沒有宣告這個輸出
	problems := needsOutputConditionProblems("needs.lint.outputs.ruff_failed == 'true'", "lint", "issues_found", nil)
	for _, want := range []string{wantMissing, wantUndeclared} {
		expectProblem(t, "兩個毛病同時出現時也要回報："+want, problems, want)
	}

	// 失敗訊息不能印出 6 位以上的連續數字
	digits := strings.Repeat("7", 12)
	for _, problem := range needsOutputConditionProblems("github.repository == '"+digits+"'", "lint", "issues_found", []string{"out_" + digits}) {
		if strings.Contains(problem, digits) {
			t.Errorf("失敗訊息不能印出 6 位以上的連續數字：%s", problem)
		}
	}
}

// TestUnsafeFixesProblems 確認 --unsafe-fixes 與 --config 的規則：任何步驟的任何指令，只要有 token 以 --unsafe-fixes 開頭 (含 --unsafe-fixes=true)，
// 或剛好是 --config、以 --config= 開頭 (--config "unsafe-fixes = true"、--config=unsafe-fixes=true、--config ../../.github/ruff-ci.toml) 就不通過，
// 不論它接在 &&、換行、反斜線接續或 if 區塊後面，也不論是 run 的指令或 with 底下的輸入 (例如 action 的 args)；
// 沒帶、--no-unsafe-fixes (關閉)、--config-file 這類只是開頭相同的其他選項、引號內整段說明文字 (提到 --unsafe-fixes 或 --config)、註解行、沒有任何步驟都通過。
func TestUnsafeFixesProblems(t *testing.T) {
	// wantUnsafe 是帶了 --unsafe-fixes 時，說明裡必須出現的文字。
	const wantUnsafe = "--unsafe-fixes"
	// wantConfig 是帶了 --config 時，說明裡必須出現的文字。
	const wantConfig = "帶了 --config"
	cases := []stepProblemCase{
		{"沒有任何步驟", nil, ""},
		{"只帶 --fix 的修正", []stepView{{Name: "Auto-fix with Ruff", Run: "uv run --no-sync ruff check . --fix --exit-zero\nuv run --no-sync ruff format ."}}, ""},
		{"--no-unsafe-fixes 是關閉，不算", []stepView{{Name: "Auto-fix with Ruff", Run: "uv run --no-sync ruff check . --fix --no-unsafe-fixes"}}, ""},
		{"引號內的說明文字不算", []stepView{{Name: "說明", Run: "echo \"不帶 --unsafe-fixes：不安全的修正可能改變程式行為\""}}, ""},
		{"註解行不算", []stepView{{Name: "Auto-fix with Ruff", Run: "# 不要加 --unsafe-fixes\nuv run --no-sync ruff check . --fix"}}, ""},
		{"with 沒有帶", []stepView{{Name: "Ruff", Uses: "astral-sh/ruff-action@v3", With: map[string]string{"args": "check --fix"}}}, ""},
		{"引號內提到 --config 的說明文字不算", []stepView{{Name: "說明", Run: "echo \"不要帶 --config：Ruff 設定一律寫在 pyproject.toml\""}}, ""},
		{"引號內以 --config 開頭的整段說明文字不算", []stepView{{Name: "說明", Run: "echo \"--config 會繞過 pyproject.toml\""}}, ""},
		{"註解行裡的 --config 不算", []stepView{{Name: "Auto-fix with Ruff", Run: "# 不要加 --config\nuv run --no-sync ruff check . --fix"}}, ""},
		{"--config-file 只是開頭相同的其他選項，不算", []stepView{{Name: "Install", Run: "uv sync --locked --config-file uv.toml"}}, ""},
		{"with 的 args 帶 --config-file 不算", []stepView{{Name: "Ruff", Uses: "astral-sh/ruff-action@v3", With: map[string]string{"args": "check --config-file x.toml"}}}, ""},

		{"帶 --unsafe-fixes", []stepView{{Name: "Auto-fix with Ruff", Run: "uv run --no-sync ruff check . --fix --unsafe-fixes"}}, wantUnsafe},
		{"帶 --unsafe-fixes=true", []stepView{{Name: "Auto-fix with Ruff", Run: "uv run --no-sync ruff check . --fix --unsafe-fixes=true"}}, wantUnsafe},
		{"接在 && 後面", []stepView{{Name: "Auto-fix with Ruff", Run: "cd apps/backend && uv run --no-sync ruff check --unsafe-fixes --fix ."}}, wantUnsafe},
		{"反斜線接續的下一行", []stepView{{Name: "Auto-fix with Ruff", Run: "uv run --no-sync ruff check . \\\n  --fix \\\n  --unsafe-fixes"}}, wantUnsafe},
		{"第二行指令", []stepView{{Name: "Auto-fix with Ruff", Run: "uv run --no-sync ruff format .\nuv run --no-sync ruff check . --fix --unsafe-fixes"}}, wantUnsafe},
		{"if 區塊裡", []stepView{{Name: "Auto-fix with Ruff", Run: "if true; then\n  ruff check . --fix --unsafe-fixes\nfi"}}, wantUnsafe},
		{"第二個步驟才帶", []stepView{
			{Name: "Auto-fix with Ruff", Run: "uv run --no-sync ruff check . --fix"},
			{Name: "Second pass", Run: "uv run --no-sync ruff check . --unsafe-fixes"},
		}, "第 2 個步驟 (Second pass)"},
		{"with 的 args 帶 --unsafe-fixes", []stepView{{Name: "Ruff", Uses: "astral-sh/ruff-action@v3", With: map[string]string{"args": "check --fix --unsafe-fixes"}}}, "with.args"},

		{"--config 直接寫入 unsafe-fixes = true", []stepView{{Name: "Auto-fix with Ruff", Run: "uv run --no-sync ruff check . --fix --exit-zero --config \"unsafe-fixes = true\""}}, wantConfig},
		{"--config=unsafe-fixes=true 連接的寫法", []stepView{{Name: "Auto-fix with Ruff", Run: "uv run --no-sync ruff check . --fix --config=unsafe-fixes=true"}}, wantConfig},
		{"--config 指向 apps/backend 以外的設定檔", []stepView{{Name: "Auto-fix with Ruff", Run: "uv run --no-sync ruff check . --fix --config ../../.github/ruff-ci.toml"}}, wantConfig},
		{"--config 放在 ruff format", []stepView{{Name: "Auto-fix with Ruff", Run: "uv run --no-sync ruff format --config ../../.github/ruff-ci.toml ."}}, wantConfig},
		{"--config 接在 && 後面", []stepView{{Name: "Auto-fix with Ruff", Run: "cd apps/backend && uv run --no-sync ruff check --config ../../.github/ruff-ci.toml ."}}, wantConfig},
		{"--config 反斜線接續的下一行", []stepView{{Name: "Auto-fix with Ruff", Run: "uv run --no-sync ruff check . \\\n  --fix \\\n  --config ../../.github/ruff-ci.toml"}}, wantConfig},
		{"--config 在 if 區塊裡", []stepView{{Name: "Auto-fix with Ruff", Run: "if true; then\n  ruff check . --fix --config ../../.github/ruff-ci.toml\nfi"}}, wantConfig},
		{"--config 在第二個步驟", []stepView{
			{Name: "Auto-fix with Ruff", Run: "uv run --no-sync ruff check . --fix"},
			{Name: "Second pass", Run: "uv run --no-sync ruff check . --config ../../.github/ruff-ci.toml"},
		}, "第 2 個步驟 (Second pass)"},
		{"with 的 args 帶 --config", []stepView{{Name: "Ruff", Uses: "astral-sh/ruff-action@v3", With: map[string]string{"args": "check --fix --config ../../.github/ruff-ci.toml"}}}, "with.args 帶了 --config"},
		{"with 的 args 帶 --config=", []stepView{{Name: "Ruff", Uses: "astral-sh/ruff-action@v3", With: map[string]string{"args": "check --fix --config=unsafe-fixes=true"}}}, "with.args 帶了 --config"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, unsafeFixesProblems(c.steps), c.wantProblem)
	}

	// 兩個步驟都帶時，兩個都要回報
	problems := unsafeFixesProblems([]stepView{
		{Name: "First", Run: "ruff check --unsafe-fixes ."},
		{Name: "Second", Run: "ruff check --unsafe-fixes=true ."},
	})
	if len(problems) != 2 {
		t.Errorf("兩個步驟都帶 --unsafe-fixes 時必須回報兩個問題，實際是 %q", problems)
	}

	// 同一個指令同時帶 --unsafe-fixes 與 --config 時，兩個選項各回報一個問題，而且 --config 的訊息要說明為什麼不行
	problems = unsafeFixesProblems([]stepView{{Name: "Auto-fix with Ruff", Run: "uv run --no-sync ruff check . --unsafe-fixes --config ../../.github/ruff-ci.toml"}})
	if len(problems) != 2 {
		t.Errorf("同一個指令同時帶 --unsafe-fixes 與 --config 時必須回報兩個問題，實際是 %q", problems)
	}
	for _, want := range []string{"帶了 --unsafe-fixes", "帶了 --config", "繞過 pyproject.toml", "../../.github/ruff-ci.toml", "不從指令列另外傳入"} {
		expectProblem(t, "同時帶兩個選項時的訊息："+want, problems, want)
	}

	// 失敗訊息不能印出 6 位以上的連續數字 (with 的輸入會整段印出)
	digits := strings.Repeat("7", 12)
	for _, problem := range unsafeFixesProblems([]stepView{{Name: "Ruff", Uses: "astral-sh/ruff-action@v3", With: map[string]string{"args": "check --config /tmp/" + digits + ".toml"}}}) {
		if strings.Contains(problem, digits) {
			t.Errorf("失敗訊息不能印出 6 位以上的連續數字：%s", problem)
		}
	}
}

// setupCacheCase 是 TestSetupCacheProblems 的一組步驟、要檢查的 action 與預期結果。
type setupCacheCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// steps 是可寫入的 job 的步驟。
	steps []stepView
	// actionPrefix 是要檢查的 action，uses 的開頭 (含 @)。
	actionPrefix string
	// key 是控制快取的 with 輸入名稱。
	key string
	// wantProblem 是預期的問題裡必須含有的文字；空字串表示預期通過。
	wantProblem string
}

// TestSetupCacheProblems 確認可寫入的 job 關閉快取的規則 (setup-uv 的 enable-cache、setup-go 的 cache)：
// 每個符合的 action 步驟都明確寫 false 才通過 (action 名稱大小寫不同，例如 Astral-Sh/Setup-UV@v10.4.2，只要設對了一樣通過)；
// 沒有 with、with 沒有這個輸入 (沒寫就是預設值)、寫 true、寫 auto、寫運算式、
// 兩個步驟只有一個設好、action 名稱大小寫不同、又設了不允許的值 (不能因為換個大小寫就躲過檢查)、
// 沒有那個 action 的步驟 (含名稱只是前綴相同的 action、run 裡提到的名稱、別的 action 設了同名輸入)、
// 輸入名稱不對 (setup-go 寫 enable-cache) 都不通過。
func TestSetupCacheProblems(t *testing.T) {
	const (
		// uvPrefix 是 setup-uv 的 action 名稱前綴 (含 @)。
		uvPrefix = "astral-sh/setup-uv@"
		// uvKey 是 setup-uv 開關快取的輸入名稱。
		uvKey = "enable-cache"
		// goPrefix 是 setup-go 的 action 名稱前綴 (含 @)。
		goPrefix = "actions/setup-go@"
		// goKey 是 setup-go 開關快取的輸入名稱。
		goKey = "cache"
	)
	uvOff := stepView{Name: "Set up uv", Uses: "astral-sh/setup-uv@v10.4.2", With: map[string]string{"working-directory": "apps/backend", "enable-cache": "false"}}
	goOff := stepView{Name: "Set up Go", Uses: "actions/setup-go@v6", With: map[string]string{"go-version-file": "apps/backend-go/go.mod", "cache": "false"}}

	// withInputs 回傳 with 換成指定內容的步驟複本，讓每個案例只寫出和正確寫法不同的地方
	withInputs := func(step stepView, inputs map[string]string) stepView {
		step.With = inputs
		return step
	}

	// withUses 回傳 uses 換成指定內容的步驟複本，用來寫出 action 名稱大小寫不同的案例
	withUses := func(step stepView, uses string) stepView {
		step.Uses = uses
		return step
	}

	cases := []setupCacheCase{
		{"setup-uv 的 enable-cache: false", []stepView{uvOff}, uvPrefix, uvKey, ""},
		{"setup-go 的 cache: false", []stepView{goOff}, goPrefix, goKey, ""},
		{"action 名稱大小寫不同的 setup-uv，enable-cache: false", []stepView{withUses(uvOff, "Astral-Sh/Setup-UV@v10.4.2")}, uvPrefix, uvKey, ""},
		{"action 名稱大小寫不同的 setup-go，cache: false", []stepView{withUses(goOff, "Actions/Setup-Go@v6")}, goPrefix, goKey, ""},
		{"前後還有別的步驟", []stepView{{Name: "Checkout code", Uses: "actions/checkout@v6"}, uvOff, {Name: "Install", Run: "uv sync --locked"}}, uvPrefix, uvKey, ""},
		{"兩個 setup-uv 都設 false", []stepView{uvOff, uvOff}, uvPrefix, uvKey, ""},

		{"setup-uv 的 with 沒有 enable-cache", []stepView{withInputs(uvOff, map[string]string{"working-directory": "apps/backend"})}, uvPrefix, uvKey, "沒有設 enable-cache: false"},
		{"setup-uv 沒有 with", []stepView{withInputs(uvOff, nil)}, uvPrefix, uvKey, "沒有設 enable-cache: false"},
		{"setup-go 的 with 沒有 cache", []stepView{withInputs(goOff, map[string]string{"go-version-file": "apps/backend-go/go.mod"})}, goPrefix, goKey, "沒有設 cache: false"},
		{"setup-uv 的 enable-cache: true", []stepView{withInputs(uvOff, map[string]string{"enable-cache": "true"})}, uvPrefix, uvKey, "實際是 \"true\""},
		{"setup-go 的 cache: true", []stepView{withInputs(goOff, map[string]string{"cache": "true"})}, goPrefix, goKey, "實際是 \"true\""},
		{"setup-uv 的 enable-cache: auto", []stepView{withInputs(uvOff, map[string]string{"enable-cache": "auto"})}, uvPrefix, uvKey, "實際是 \"auto\""},
		{"enable-cache 是運算式", []stepView{withInputs(uvOff, map[string]string{"enable-cache": "${{ inputs.cache }}"})}, uvPrefix, uvKey, "必須設 enable-cache: false"},
		{"enable-cache 是空字串", []stepView{withInputs(uvOff, map[string]string{"enable-cache": ""})}, uvPrefix, uvKey, "必須設 enable-cache: false"},
		{"兩個 setup-uv 只有第一個設 false", []stepView{uvOff, withInputs(uvOff, map[string]string{})}, uvPrefix, uvKey, "第 2 個步驟 (Set up uv)"},
		{"action 名稱大小寫不同的 setup-uv，enable-cache: true", []stepView{withUses(withInputs(uvOff, map[string]string{"enable-cache": "true"}), "Astral-Sh/Setup-UV@v10.4.2")}, uvPrefix, uvKey, "實際是 \"true\""},
		{"action 名稱全大寫的 setup-uv，沒有 enable-cache", []stepView{withUses(withInputs(uvOff, map[string]string{"working-directory": "apps/backend"}), "ASTRAL-SH/SETUP-UV@v10.4.2")}, uvPrefix, uvKey, "沒有設 enable-cache: false"},
		{"action 名稱大小寫不同的 setup-go，沒有 cache", []stepView{withUses(withInputs(goOff, map[string]string{"go-version-file": "apps/backend-go/go.mod"}), "Actions/Setup-Go@v6")}, goPrefix, goKey, "沒有設 cache: false"},

		{"沒有任何步驟", nil, uvPrefix, uvKey, "沒有使用 astral-sh/setup-uv 的步驟"},
		{"只有其他 action", []stepView{goOff}, uvPrefix, uvKey, "沒有使用 astral-sh/setup-uv 的步驟"},
		{"別的 action 設了同名輸入不算", []stepView{{Name: "Other", Uses: "someone/other-action@v1", With: map[string]string{"enable-cache": "false"}}}, uvPrefix, uvKey, "沒有使用 astral-sh/setup-uv 的步驟"},
		{"名稱只是前綴相同的 action 不算", []stepView{{Name: "Set up uv", Uses: "astral-sh/setup-uv-extra@v1", With: map[string]string{"enable-cache": "false"}}}, uvPrefix, uvKey, "沒有使用 astral-sh/setup-uv 的步驟"},
		{"run 裡提到 action 的名稱不算", []stepView{{Name: "說明", Run: "echo astral-sh/setup-uv@v10"}}, uvPrefix, uvKey, "沒有使用 astral-sh/setup-uv 的步驟"},
		{"setup-go 只設了 enable-cache，沒有 cache", []stepView{withInputs(goOff, map[string]string{"enable-cache": "false"})}, goPrefix, goKey, "沒有設 cache: false"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, setupCacheProblems(c.steps, c.actionPrefix, c.key), c.wantProblem)
	}
}
