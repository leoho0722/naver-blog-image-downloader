package workflows

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// 這個檔案放「先檢查、通過才推送」這一類的 CI workflow 檢查規則：
// 自動修正 job 把修正 commit 推回 PR 分支之前，必須先重新執行檢查 (Ruff 的 lint 與 format、gofmt -l)，
// 檢查沒通過就以非零結束碼停下來，推送不能排在檢查前面，也不能被檢查的失敗略過：
// 修不掉的問題不能被推回 PR 分支 (推回的 commit 雖然會觸發 CI，但那只會讓 PR 多一個必定失敗的 commit)。
// 其他自動修正 job 的安全規則放在 autofix_rules_test.go。
// Backend CI 與 Backend Go CI 共用，每條規則都有對應的表格測試。

// decimalNumber 比對只由十進位數字組成的文字 (不含正負號與其他字元)；exit 後面的結束碼必須是這種寫法，才算固定的數字。
var decimalNumber = regexp.MustCompile(`^[0-9]+$`)

// ruffSubcommandIndex 回傳指令裡「ruff 後面緊接著 subcommand」的 ruff 位置；沒有時回傳 -1。
// ruff 出現在任何位置都會算，所以 uv run --no-sync ruff check . 這種前面帶 uv run 與選項的寫法也認得。
func ruffSubcommandIndex(command []string, subcommand string) int {
	for index := 0; index+1 < len(command); index++ {
		if programName(command[index]) == "ruff" && command[index+1] == subcommand {
			return index
		}
	}
	return -1
}

// isRuffLintCheck 判斷一個指令是不是只檢查、不修正的 ruff check：
// ruff 後面緊接 check，而且指令裡沒有 --fix (含 --fix-only 這類以 --fix 開頭的選項) 與 --exit-zero (有問題也回傳成功，等於沒有檢查)。
func isRuffLintCheck(command []string) bool {
	index := ruffSubcommandIndex(command, "check")
	if index < 0 {
		return false
	}
	return !slices.ContainsFunc(command[index:], func(token string) bool {
		return strings.HasPrefix(token, "--fix") || strings.HasPrefix(token, "--exit-zero")
	})
}

// isRuffFormatCheck 判斷一個指令是不是只檢查格式、不改檔案的 ruff format --check：ruff 後面緊接 format，而且指令裡有 --check。
func isRuffFormatCheck(command []string) bool {
	index := ruffSubcommandIndex(command, "format")
	return index >= 0 && slices.Contains(command[index:], "--check")
}

// isGitPush 判斷一個指令是不是 git push：git 後面緊接 push，git 出現在任何位置都會算 (例如 sudo git push)。
// 只逐詞比對本專案自己寫的指令：git 與 push 之間若夾了全域選項 (git -C 目錄 push) 不會被認出來。
func isGitPush(command []string) bool {
	for index := 0; index+1 < len(command); index++ {
		if programName(command[index]) == "git" && command[index+1] == "push" {
			return true
		}
	}
	return false
}

// isGofmtListInvocation 判斷一串 token 是不是只列出格式不符檔案的 gofmt：程式名稱 (用 programName，含路徑的寫法也認得) 剛好是 gofmt，
// gofmt 後面有單獨的 -l，而且沒有單獨的 -w。-w 會直接改寫檔案，不是檢查，所以 gofmt -w . 與 gofmt -l -w . 都不算；
// 程式名稱只是以 gofmt 開頭的其他程式 (例如 gofmt-extra) 也不算。
func isGofmtListInvocation(tokens []string) bool {
	index := slices.IndexFunc(tokens, func(token string) bool { return programName(token) == "gofmt" })
	if index < 0 {
		return false
	}
	options := tokens[index+1:]
	return slices.Contains(options, "-l") && !slices.Contains(options, "-w")
}

// quotedSubstitutionCommand 回傳 token 裡命令替換 $(...) 的內層指令 (切成 token)；token 不是這種寫法時回傳 nil。
// shellTokens 把引號內的內容當成同一個 token，不處理引號內的 $(...)：Go 版 workflow 的 unformatted="$(gofmt -l .)"
// 切出來只有 unformatted=$(gofmt -l .) 這一個 token，shellCommands 看不到裡面的 gofmt。
// 這裡把 token 裡第一個 $( 之後、結尾的 ) 之前的文字再切一次，讓呼叫端認得出裡面的指令；不改動 shellTokens 與 shellCommands，其他測試共用它們。
// 只處理 $(...) 剛好是 token 結尾的寫法 (NAME=$(...)、整個 token 就是 $(...))，不處理巢狀的 $(...)，
// 也不處理 $(...) 後面還接文字的寫法 (例如 "$(gofmt -l .) 個檔案")。
func quotedSubstitutionCommand(token string) []string {
	start := strings.Index(token, "$(")
	if start < 0 || !strings.HasSuffix(token, ")") {
		return nil
	}
	return shellTokens(token[start+len("$(") : len(token)-len(")")])
}

// isGofmtListCheck 判斷一個指令是不是只列出格式不符檔案的 gofmt -l：指令本身是 gofmt -l (見 isGofmtListInvocation)，
// 或指令的某個 token 是引號內的命令替換，而裡面是 gofmt -l (見 quotedSubstitutionCommand)，
// 所以 gofmt -l .、unformatted="$(gofmt -l .)"、unformatted=$(gofmt -l .)、test -z "$(gofmt -l .)" 都認得；有 -w 的 gofmt 不算。
// 只逐詞比對本專案自己寫的指令：gofmt -l 只負責列出檔案，結束碼一律是 0，是否讓步驟失敗要看後面有沒有檢查列出的結果並 exit 1，這裡不判斷 (由 verificationExitProblems 檢查確認步驟有 exit 非 0)。
func isGofmtListCheck(command []string) bool {
	if isGofmtListInvocation(command) {
		return true
	}
	return slices.ContainsFunc(command, func(token string) bool {
		return isGofmtListInvocation(quotedSubstitutionCommand(token))
	})
}

// pushVerification 描述自動修正 job 在推送之前必須出現的一種檢查；
// 每個 job 檢查的指令不同 (Python 版是 Ruff，Go 版是 gofmt)，所以由呼叫端傳入這個 job 要求的檢查清單 (見 ruffPushVerifications 與 gofmtPushVerifications)。
type pushVerification struct {
	// Name 是這種檢查的名稱，用在失敗訊息，例如 ruff format --check。
	Name string
	// Matches 判斷 shellCommands 切出的一個指令是不是這種檢查。
	Matches func(command []string) bool
	// MissingReason 是整個 job 都沒有這種檢查時，失敗訊息補充的說明：為什麼推送之前一定要先有它。
	MissingReason string
}

// ruffPushVerifications 是 Python 版自動修正 job (Backend CI 的 lint-autofix) 推送之前必須出現的兩種檢查：
// ruff check (只檢查：不帶 --fix 與 --exit-zero) 與 ruff format --check。
var ruffPushVerifications = []pushVerification{
	{Name: "ruff check (只檢查：不帶 --fix 與 --exit-zero)", Matches: isRuffLintCheck, MissingReason: "推送之前必須先確認沒有剩下的 Ruff 問題"},
	{Name: "ruff format --check", Matches: isRuffFormatCheck, MissingReason: "推送之前必須先確認格式沒有剩下的問題"},
}

// gofmtPushVerifications 是 Go 版自動修正 job (Backend Go CI 的 format-autofix) 推送之前必須出現的檢查：
// gofmt -l (只列出格式不符的檔案：不帶 -w)。
var gofmtPushVerifications = []pushVerification{
	{Name: "gofmt -l (只列出格式不符的檔案：不帶 -w)", Matches: isGofmtListCheck, MissingReason: "推送之前必須先確認沒有剩下的 gofmt 格式問題"},
}

// autofixScopeVerification 是四個自動修正 job 推送之前都必須出現的檢查：git status --porcelain --untracked-files=all 列出整個 repo 的改動
// (含沒有加入版控的檔案)，步驟再以 exit 1 擋下預期以外的檔案。腳本實際擋不擋得下，由 autofix_scope_behavior_test.go 執行確認。
var autofixScopeVerification = pushVerification{
	Name:          "git status --porcelain --untracked-files=all (確認只改到預期的檔案)",
	Matches:       isAutofixScopeCheck,
	MissingReason: "推送之前必須先確認沒有改到預期以外的檔案，修正 commit 推回之前沒有人審查",
}

// isAutofixScopeCheck 判斷一個指令是不是列出整個 repo 改動的 git status：指令本身，或引號內的命令替換 (changes="$(git status ...)")，
// 必須有 --porcelain (格式固定) 與 --untracked-files=all (列出每一個沒有加入版控的檔案)。
func isAutofixScopeCheck(command []string) bool {
	// listsChanges 判斷一串 token 是不是符合條件的 git status
	listsChanges := func(tokens []string) bool {
		return len(tokens) > 2 && programName(tokens[0]) == "git" && tokens[1] == "status" && slices.Contains(tokens, "--porcelain") && slices.Contains(tokens, "--untracked-files=all")
	}
	return listsChanges(command) || slices.ContainsFunc(command, func(token string) bool { return listsChanges(quotedSubstitutionCommand(token)) })
}

// requireAutofixAddScope 確認 workflow 裡 jobName 這個自動修正 job 剛好有一個 git add，而且逐字是 git add -u -- 加上 pathspecs：
// -u 只加入已經在版控裡的檔案，pathspecs 限定種類與資料夾 (相對於 job 的工作目錄)；它必須和 autofixScopeVerification 在同一個步驟，
// 先加入預期的檔案，再看有沒有剩下別的改動。
func requireAutofixAddScope(t *testing.T, workflow *contract.Workflow, jobName, wantDirectory string, pathspecs ...string) {
	t.Helper()
	want := slices.Concat([]string{"git", "add", "-u", "--"}, pathspecs)
	// adds 是整個 job 的 git add 指令
	var adds [][]string
	for _, step := range jobSteps(t, mustJob(t, workflow, jobName), jobName) {
		commands := findCommands(step.Run, "git", "add")
		adds = append(adds, commands...)
		if len(commands) == 0 {
			continue
		}
		requireStepWorkingDirectory(t, workflow, jobName, step, "git add", wantDirectory)
		if !slices.ContainsFunc(shellCommands(step.Run), isAutofixScopeCheck) {
			t.Errorf("job %s 的步驟 %q 執行了 git add，卻沒有在同一個步驟以 %s", jobName, redactDigits(step.Name), autofixScopeVerification.Name)
		}
	}
	if len(adds) != 1 || !slices.Equal(adds[0], want) {
		t.Errorf("job %s 必須剛好有一個 %s，實際是 %s", jobName, redactCommand(want), redactCommands(adds))
	}
}

// pushAfterVerificationProblems 檢查自動修正 job 的步驟，回傳所有不符之處 (全部符合時是空清單)：「先檢查、通過才推送」。
// verifications 是這個 job 推送之前必須出現的檢查 (Python 版是 ruffPushVerifications，Go 版是 gofmtPushVerifications)。
// 先確認再推回，修不掉的問題才不會被推回 PR 分支：推回的 commit 雖然會觸發 CI，但把沒修好的結果推回去，
// 只會讓 PR 多一個必定失敗的 commit，PR 分支最新的內容也被換成那個沒修好的結果。所以規則是：
//   - 必須有執行 git push 的步驟，以及 verifications 的每一種檢查，缺任何一種都算問題；
//   - 每個推送步驟的位置都必須在所有檢查最後出現的位置「之後」，推送與檢查放在同一個步驟也算問題；
//   - 檢查步驟不能設 continue-on-error (否則檢查失敗後步驟仍算成功，後面的推送照樣執行)，也不能有 if (否則條件不成立時檢查被略過，推送照樣執行)；
//   - 推送步驟不能有 if：if: always() 或 failure() 會讓檢查失敗時仍然推送，沒有特殊需要就一律禁止；
//   - 推送步驟也不能設 continue-on-error：推送失敗 (例如遠端已有新 commit 而被拒絕) 會被當成成功，job 顯示通過，修正卻沒有推回去。
//
// 先後以步驟在清單裡的位置判斷 (jobSteps 回傳的清單位置就是步驟在 job 裡的位置)。
// 只逐詞比對本專案自己寫的指令，不處理 || true 或 set +e 這類在步驟內部吞掉失敗的寫法。
func pushAfterVerificationProblems(steps []stepView, verifications []pushVerification) []string {
	var problems []string
	// lastIndexes 的第 i 項是 verifications 第 i 種檢查最後出現的步驟位置，沒有出現過是 -1
	lastIndexes := make([]int, len(verifications))
	for i := range lastIndexes {
		lastIndexes[i] = -1
	}
	var pushes []int
	for index, step := range steps {
		commands := shellCommands(step.Run)
		// checkNames 是這個步驟執行的檢查名稱，不是檢查步驟時是空的
		var checkNames []string
		for i, verification := range verifications {
			if slices.ContainsFunc(commands, verification.Matches) {
				lastIndexes[i] = index
				checkNames = append(checkNames, verification.Name)
			}
		}
		if len(checkNames) > 0 {
			if step.ContinueOnError != "" && step.ContinueOnError != "false" {
				problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 是推送之前的檢查，不能設 continue-on-error (實際是 %q)：檢查失敗後步驟仍會算成功，後面的推送照樣執行，沒通過檢查的修正就被推回 PR 分支；這個步驟執行的檢查：「%s」", index+1, step.Name, redactDigits(step.ContinueOnError), strings.Join(checkNames, "、")))
			}
			if strings.TrimSpace(step.If) != "" {
				problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 是推送之前的檢查，不能有 if (實際是 %q)：條件不成立時檢查會被略過，後面的推送卻照樣執行，沒檢查過的修正就被推回 PR 分支；這個步驟執行的檢查：「%s」", index+1, step.Name, redactDigits(step.If), strings.Join(checkNames, "、")))
			}
		}
		if slices.ContainsFunc(commands, isGitPush) {
			pushes = append(pushes, index)
		}
	}

	if len(pushes) == 0 {
		problems = append(problems, "沒有任何步驟執行 git push：自動修正 job 要把修正推回 PR 分支，掃描範圍不對的話，「先檢查、通過才推送」的檢查等於沒有做")
	}
	for i, verification := range verifications {
		if lastIndexes[i] < 0 {
			problems = append(problems, fmt.Sprintf("沒有任何步驟執行 %s：%s；沒有這項檢查，修不掉的問題也會被推回 PR 分支 (推回的 commit 雖然會觸發 CI，但那只會讓 PR 多一個必定失敗的 commit)", verification.Name, verification.MissingReason))
		}
	}

	// lastCheck 是所有檢查最後出現的步驟位置，推送必須排在它之後；一種檢查都沒出現時是 -1
	lastCheck := -1
	for _, lastIndex := range lastIndexes {
		lastCheck = max(lastCheck, lastIndex)
	}
	for _, index := range pushes {
		push := steps[index]
		if strings.TrimSpace(push.If) != "" {
			problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 執行 git push，不能有 if (實際是 %q)：if: always() 或 failure() 會讓檢查失敗時仍然推送；推送只該在前面所有步驟都成功時才執行，沒有特殊需要就不要寫 if", index+1, push.Name, redactDigits(push.If)))
		}
		if push.ContinueOnError != "" && push.ContinueOnError != "false" {
			problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 執行 git push，不能設 continue-on-error (實際是 %q)：推送失敗 (例如遠端已有新 commit 而被拒絕) 會被當成成功，job 顯示通過，修正卻沒有推回 PR 分支", index+1, push.Name, redactDigits(push.ContinueOnError)))
		}
		if lastCheck >= 0 && index <= lastCheck {
			problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 執行 git push，但最後一次檢查在第 %d 個步驟 (%s)：推送必須排在所有檢查之後 (和檢查放在同一個步驟也不行)。先確認再推回，修不掉的問題才不會被推回 PR 分支：推回的 commit 雖然會觸發 CI，但把沒修好的結果推回去，只會讓 PR 多一個必定失敗的 commit，PR 分支最新的內容也被換成那個沒修好的結果", index+1, push.Name, lastCheck+1, steps[lastCheck].Name))
		}
	}
	return problems
}

// isExitNonZero 判斷一個指令是不是 exit 加上固定的非 0 結束碼：剛好兩個 token，第一個是 exit，第二個是 1 到 255 的十進位整數 (exit 1、exit 2 算)。
// exit 0、單獨的 exit (結束碼取自上一個指令，可能是 0)、exit "$status" 與 exit $? 這類不是固定數字的寫法、超出範圍的 exit 256 (結束碼會變成 0)、
// 以及 exit 後面還接別的 token 的寫法都不算。必須是指令的第一個 token，所以引號內的整段文字 (echo "exit 1")、註解行與行尾的註解都不算。
func isExitNonZero(command []string) bool {
	if len(command) != 2 || command[0] != "exit" || !decimalNumber.MatchString(command[1]) {
		return false
	}
	code, err := strconv.Atoi(command[1])
	return err == nil && code >= 1 && code <= 255
}

// verificationExitProblems 檢查自動修正 job 推送之前的確認步驟，回傳所有不符之處 (全部符合時是空清單)：
// 確認步驟 (任何一種 verifications 認得的檢查所在的步驟，認法與 pushAfterVerificationProblems 相同) 至少要有一個指令是 exit 加上固定的非 0 整數 (見 isExitNonZero)；
// 一個確認步驟都沒有時也算問題 (沒有東西可以檢查，掃描範圍不對的話，這項檢查等於沒有做)。
// 本專案靠步驟裡的 exit 1 讓確認失敗的自動修正 job 有兩個：Backend CI 的 lint-autofix (Ruff 的結束碼被 || status=1 收下)，
// 與 Backend Go CI 的 format-autofix (gofmt -l 列出不符的檔案時也回傳 0)。
// Web CI 的 format-autofix 沒有推送前的確認步驟：pnpm format 遇到語法錯誤會直接以非零結束，所以不套用這條規則。
// 沒有 exit 非 0，確認失敗時步驟仍算成功，後面的推送照樣執行，沒通過確認的修正就被推回 PR 分支。
// 這個規則只適用於這種靠 exit 擋下推送的寫法；確認指令直接放在步驟裡、自己的結束碼就能讓步驟失敗時，不需要 exit，所以不併入 pushAfterVerificationProblems，由呼叫端決定要不要套用。
// 只逐詞比對本專案自己寫的指令，不判斷 exit 是不是在正確的條件下執行 (例如被 || true 吞掉)。
func verificationExitProblems(steps []stepView, verifications []pushVerification) []string {
	var problems []string
	checkSteps := 0
	for index, step := range steps {
		commands := shellCommands(step.Run)
		// checkNames 是這個步驟執行的檢查名稱，不是檢查步驟時是空的
		var checkNames []string
		for _, verification := range verifications {
			if slices.ContainsFunc(commands, verification.Matches) {
				checkNames = append(checkNames, verification.Name)
			}
		}
		if len(checkNames) == 0 {
			continue
		}
		checkSteps++
		if !slices.ContainsFunc(commands, isExitNonZero) {
			problems = append(problems, fmt.Sprintf("第 %d 個步驟 (%s) 是推送之前的檢查「%s」，但沒有任何指令是 exit 加上固定的非 0 整數 (例如 exit 1)：檢查工具的結束碼在這裡被收下 (例如 || status=1) 或本來就是 0 (例如 gofmt -l 列出檔案時也回傳 0)，沒有 exit 非 0，確認失敗時步驟仍算成功，後面的推送照樣執行，沒通過確認的修正就被推回 PR 分支", index+1, step.Name, strings.Join(checkNames, "、")))
		}
	}
	if checkSteps == 0 {
		problems = append(problems, "沒有任何步驟執行推送之前的檢查，無從檢查確認失敗時步驟會不會以 exit 非 0 結束：掃描範圍不對的話，這項檢查等於沒有做")
	}
	return problems
}

// requirePushAfterVerification 確認 workflow 裡 jobName 這個自動修正 job 先檢查、通過才推送 (見 pushAfterVerificationProblems)，
// 而且確認步驟在確認失敗時會以 exit 非 0 讓步驟失敗 (見 verificationExitProblems)，確認失敗才擋得下後面的推送；
// verifications 是這個 job 推送之前必須出現的檢查，不能是空清單 (沒有指定任何檢查，這項測試就等於沒有做)。
func requirePushAfterVerification(t *testing.T, workflow *contract.Workflow, jobName string, verifications []pushVerification) {
	t.Helper()
	if len(verifications) == 0 {
		t.Fatalf("job %s 沒有指定推送之前必須出現的檢查，「先檢查、通過才推送」的檢查等於沒有做", jobName)
	}
	steps := jobSteps(t, mustJob(t, workflow, jobName), jobName)
	for _, problem := range pushAfterVerificationProblems(steps, verifications) {
		t.Errorf("job %s：%s", jobName, problem)
	}
	for _, problem := range verificationExitProblems(steps, verifications) {
		t.Errorf("job %s：%s", jobName, problem)
	}
}

// gofmtListCase 是 TestIsGofmtListCheck 的一段 shell 內容與預期結果。
type gofmtListCase struct {
	// run 是步驟的 shell 內容。
	run string
	// want 是預期 shellCommands 切出的指令裡，有沒有任何一個是 gofmt -l 的檢查。
	want bool
}

// TestIsGofmtListCheck 確認 gofmt -l 檢查的認法：程式名稱 (含路徑與 sudo 之類的前綴) 剛好是 gofmt，有 -l，沒有 -w 才算；
// 直接執行、命令替換 (加引號與不加引號的 unformatted=$(gofmt -l .)、test -z "$(gofmt -l .)"、[ -n "$(gofmt -l .)" ]) 與 Go 版 workflow 真正的寫法都認得；
// gofmt -w、gofmt -l -w、命令替換裡的 gofmt -w、沒有 -l (gofmt -d、gofmt .)、名稱不是 gofmt (goimports、gofmt-extra)、
// 引號內的整段文字與註解都不算。
func TestIsGofmtListCheck(t *testing.T) {
	cases := []gofmtListCase{
		{"gofmt -l .", true},
		{"gofmt -l -s .", true},
		{"gofmt -s -l .", true},
		{"/usr/local/go/bin/gofmt -l .", true},
		{"sudo gofmt -l .", true},
		{"unformatted=\"$(gofmt -l .)\"", true},
		{"unformatted=$(gofmt -l .)", true},
		{"unformatted=\"$(/usr/local/go/bin/gofmt -l .)\"", true},
		{"test -z \"$(gofmt -l .)\"", true},
		{"if [ -n \"$(gofmt -l .)\" ]; then exit 1; fi", true},
		{"cd apps/backend-go && gofmt -l .", true},
		{"unformatted=\"$(gofmt -l .)\"\nif [ -n \"$unformatted\" ]; then\n  echo \"$unformatted\"\n  echo \"::error::自動修正後仍有 Go 檔案的格式不符合 gofmt\"\n  exit 1\nfi", true},

		{"gofmt -w .", false},
		{"gofmt -l -w .", false},
		{"gofmt -w -l .", false},
		{"unformatted=\"$(gofmt -w .)\"", false},
		{"unformatted=\"$(gofmt -l -w .)\"", false},
		{"gofmt -d .", false},
		{"gofmt .", false},
		{"gofmt", false},
		{"goimports -l .", false},
		{"gofmt-extra -l .", false},
		{"echo \"gofmt -l .\"", false},
		{"echo \"請執行 $(gofmt -l .) 並修正\"", false},
		{"echo \"$UNFORMATTED\"", false},
		{"# gofmt -l .", false},
		{"", false},
	}
	for _, c := range cases {
		if got := slices.ContainsFunc(shellCommands(c.run), isGofmtListCheck); got != c.want {
			t.Errorf("run %q：預期 gofmt -l 檢查的判斷是 %v，實際是 %v (shellCommands 切出的指令：%s)", c.run, c.want, got, redactCommands(shellCommands(c.run)))
		}
	}

	// 引號內的命令替換只會切成一個 token，shellCommands 不會再拆開它；quotedSubstitutionCommand 負責把裡面的指令切出來
	if got := quotedSubstitutionCommand("unformatted=$(gofmt -l .)"); !slices.Equal(got, []string{"gofmt", "-l", "."}) {
		t.Errorf("unformatted=$(gofmt -l .) 的內層指令必須是 [gofmt -l .]，實際是 %q", got)
	}
	for _, token := range []string{"gofmt -l .", "$(gofmt -l .) 個檔案", "$(gofmt -l .", ""} {
		if got := quotedSubstitutionCommand(token); got != nil {
			t.Errorf("token %q 不是以 ) 結尾的命令替換，內層指令必須是 nil，實際是 %q", token, got)
		}
	}
}

// exitCodeCase 是 TestIsExitNonZero 的一段 shell 內容與預期結果。
type exitCodeCase struct {
	// run 是步驟的 shell 內容。
	run string
	// want 是預期 shellCommands 切出的指令裡，有沒有任何一個是 exit 加上固定的非 0 整數。
	want bool
}

// TestIsExitNonZero 確認 exit 非 0 的認法：exit 後面剛好接 1 到 255 的十進位整數才算 (exit 1、exit 2、exit 255)，
// 不論是單獨一行、if 區塊裡、接在 && 或 || 後面都認得；
// exit 0、單獨的 exit、exit "$status"、exit $?、exit -1、超出範圍的 exit 256、exit 後面還接別的 token、
// 引號內的整段文字、註解行與行尾的註解，以及其他指令 (例如 return 1、false) 都不算。
func TestIsExitNonZero(t *testing.T) {
	cases := []exitCodeCase{
		{"exit 1", true},
		{"exit 2", true},
		{"exit 255", true},
		{"if [ -n \"$unformatted\" ]; then\n  echo \"$unformatted\"\n  exit 1\nfi", true},
		{"if [ \"$status\" -ne 0 ]; then exit 1; fi", true},
		{"[ \"$status\" -eq 0 ] || exit 1", true},
		{"[ \"$status\" -ne 0 ] && exit 1", true},
		{"echo done; exit 1", true},

		{"exit 0", false},
		{"exit", false},
		{"exit \"$status\"", false},
		{"exit $status", false},
		{"exit $?", false},
		{"exit -1", false},
		{"exit 256", false},
		{"exit one", false},
		{"exit 1 2", false},
		{"echo \"exit 1\"", false},
		{"echo 'exit 1'", false},
		{"# exit 1", false},
		{"true # exit 1", false},
		{"return 1", false},
		{"false", false},
		{"", false},
	}
	for _, c := range cases {
		if got := slices.ContainsFunc(shellCommands(c.run), isExitNonZero); got != c.want {
			t.Errorf("run %q：預期 exit 非 0 的判斷是 %v，實際是 %v (shellCommands 切出的指令：%s)", c.run, c.want, got, redactCommands(shellCommands(c.run)))
		}
	}
}

// verificationExitCase 是 TestVerificationExitProblems 的一組步驟、這個 job 要求的檢查與預期結果。
type verificationExitCase struct {
	// name 是案例名稱，只用在失敗訊息。
	name string
	// steps 是自動修正 job 的步驟。
	steps []stepView
	// verifications 是這個 job 推送之前必須出現的檢查 (ruffPushVerifications 或 gofmtPushVerifications)。
	verifications []pushVerification
	// wantProblem 是預期的問題裡必須含有的文字；空字串表示預期通過。
	wantProblem string
}

// TestVerificationExitProblems 確認「確認步驟必須 exit 非 0」的規則：
// 確認步驟 (Ruff 版是執行 ruff check 或 ruff format --check 的步驟，Go 版是執行 gofmt -l 的步驟) 至少要有一個指令是 exit 加上固定的非 0 整數才通過
// (exit 1、exit 2、接在 || 或 && 後面的 exit 1 都可以；Ruff 版與 Go 版的真實寫法都通過)；
// 沒有 exit、exit 0、單獨的 exit、exit "$status"、只寫在引號內或註解裡的 exit 1 都不通過；
// 其他步驟 (例如修正步驟) 沒有 exit 不影響，其他步驟的 exit 1 也不能代替確認步驟自己的 exit；
// 有兩個確認步驟時每個都要有，沒有任何確認步驟也不通過。
func TestVerificationExitProblems(t *testing.T) {
	// wantNoExit 是確認步驟沒有以非 0 結束的指令時，說明裡必須出現的文字。
	const wantNoExit = "沒有任何指令是 exit 加上固定的非 0 整數"
	// wantNoCheckStep 是沒有任何確認步驟時，說明裡必須出現的文字。
	const wantNoCheckStep = "沒有任何步驟執行推送之前的檢查"

	// 以下的步驟寫法和 backend-ci.yml 的 lint-autofix 與 backend-go-ci.yml 的 format-autofix 相同
	fix := stepView{Name: "Auto-fix with Ruff", Run: "uv run --no-sync ruff check . --fix --exit-zero\nuv run --no-sync ruff format ."}
	verify := stepView{Name: "Verify no remaining Ruff issues", Run: "status=0\nuv run --no-sync ruff check . || status=1\nuv run --no-sync ruff format --check . || status=1\nif [ \"$status\" -ne 0 ]; then\n  echo \"::error::自動修正後仍有 Ruff 修不掉的問題，這次不推回任何修正\"\n  exit 1\nfi"}
	goFix := stepView{Name: "Auto-fix gofmt", Run: "gofmt -w ."}
	goVerify := stepView{Name: "Verify no remaining gofmt issues", Run: "unformatted=\"$(gofmt -l .)\"\nif [ -n \"$unformatted\" ]; then\n  echo \"$unformatted\"\n  echo \"::error::自動修正後仍有 Go 檔案的格式不符合 gofmt，這次不推回任何修正\"\n  exit 1\nfi"}
	push := stepView{Name: "Commit and push fixes", Run: "git push"}

	// withRun 回傳只改 run 的步驟複本，讓每個案例只寫出和正確寫法不同的地方
	withRun := func(step stepView, run string) stepView {
		step.Run = run
		return step
	}
	// ruffNoExit 與 goNoExit 是把真實寫法的 exit 1 拿掉的確認步驟
	ruffNoExit := withRun(verify, "status=0\nuv run --no-sync ruff check . || status=1\nuv run --no-sync ruff format --check . || status=1\nif [ \"$status\" -ne 0 ]; then\n  echo \"::error::自動修正後仍有 Ruff 修不掉的問題\"\nfi")
	goNoExit := withRun(goVerify, "unformatted=\"$(gofmt -l .)\"\nif [ -n \"$unformatted\" ]; then\n  echo \"$unformatted\"\n  echo \"::error::自動修正後仍有 Go 檔案的格式不符合 gofmt\"\nfi")

	cases := []verificationExitCase{
		{"Ruff：真實寫法 (|| status=1 加 exit 1)", []stepView{fix, verify, push}, ruffPushVerifications, ""},
		{"Go：真實寫法 (gofmt -l 加 exit 1)", []stepView{goFix, goVerify, push}, gofmtPushVerifications, ""},
		{"Ruff：exit 2", []stepView{fix, withRun(verify, "uv run --no-sync ruff check . || exit 2\nuv run --no-sync ruff format --check . || exit 2"), push}, ruffPushVerifications, ""},
		{"Go：[ -z \"$(gofmt -l .)\" ] || exit 1", []stepView{goFix, withRun(goVerify, "[ -z \"$(gofmt -l .)\" ] || exit 1"), push}, gofmtPushVerifications, ""},
		{"Go：unformatted=$(gofmt -l .) 不加引號", []stepView{goFix, withRun(goVerify, "unformatted=$(gofmt -l .)\n[ -n \"$unformatted\" ] && exit 1"), push}, gofmtPushVerifications, ""},
		{"修正步驟沒有 exit 不影響", []stepView{withRun(fix, "uv run --no-sync ruff check . --fix --exit-zero"), verify, push}, ruffPushVerifications, ""},
		{"兩個確認步驟都有 exit", []stepView{
			withRun(verify, "uv run --no-sync ruff check . || exit 1"),
			withRun(verify, "uv run --no-sync ruff format --check . || exit 1"),
			push,
		}, ruffPushVerifications, ""},

		{"Ruff：拿掉 exit 1", []stepView{fix, ruffNoExit, push}, ruffPushVerifications, wantNoExit},
		{"Go：拿掉 exit 1", []stepView{goFix, goNoExit, push}, gofmtPushVerifications, wantNoExit},
		{"Ruff：有 exit 1，後面又多一個 exit 0 仍通過", []stepView{fix, withRun(verify, verify.Run+"\nexit 0"), push}, ruffPushVerifications, ""},
		{"Ruff：只有 exit 0", []stepView{fix, withRun(ruffNoExit, ruffNoExit.Run+"\nexit 0"), push}, ruffPushVerifications, wantNoExit},
		{"Go：只有 exit 0", []stepView{goFix, withRun(goNoExit, goNoExit.Run+"\nexit 0"), push}, gofmtPushVerifications, wantNoExit},
		{"Go：單獨的 exit", []stepView{goFix, withRun(goNoExit, goNoExit.Run+"\nexit"), push}, gofmtPushVerifications, wantNoExit},
		{"Ruff：exit \"$status\"", []stepView{fix, withRun(ruffNoExit, ruffNoExit.Run+"\nexit \"$status\""), push}, ruffPushVerifications, wantNoExit},
		{"Go：exit $?", []stepView{goFix, withRun(goNoExit, goNoExit.Run+"\nexit $?"), push}, gofmtPushVerifications, wantNoExit},
		{"Ruff：exit 1 只寫在引號內", []stepView{fix, withRun(ruffNoExit, ruffNoExit.Run+"\necho \"exit 1\""), push}, ruffPushVerifications, wantNoExit},
		{"Go：exit 1 只寫在引號內", []stepView{goFix, withRun(goNoExit, goNoExit.Run+"\necho 'exit 1'"), push}, gofmtPushVerifications, wantNoExit},
		{"Ruff：exit 1 只寫在註解裡", []stepView{fix, withRun(ruffNoExit, ruffNoExit.Run+"\n# exit 1"), push}, ruffPushVerifications, wantNoExit},
		{"Go：exit 1 只寫在行尾註解裡", []stepView{goFix, withRun(goNoExit, goNoExit.Run+"\ntrue # exit 1"), push}, gofmtPushVerifications, wantNoExit},
		{"其他步驟的 exit 1 不能代替確認步驟自己的 exit", []stepView{withRun(fix, "exit 1"), ruffNoExit, push}, ruffPushVerifications, wantNoExit},
		{"兩個確認步驟只有第一個有 exit", []stepView{
			withRun(verify, "uv run --no-sync ruff check . || exit 1"),
			withRun(verify, "uv run --no-sync ruff format --check ."),
			push,
		}, ruffPushVerifications, "第 2 個步驟 (Verify no remaining Ruff issues)"},

		{"Go：沒有任何確認步驟", []stepView{goFix, push}, gofmtPushVerifications, wantNoCheckStep},
		{"Ruff 版要求的檢查，Go 版的確認步驟不算", []stepView{goFix, goVerify, push}, ruffPushVerifications, wantNoCheckStep},
		{"沒有任何步驟", nil, gofmtPushVerifications, wantNoCheckStep},
	}
	for _, c := range cases {
		expectProblem(t, c.name, verificationExitProblems(c.steps, c.verifications), c.wantProblem)
	}

	// 沒有 exit 非 0 時，訊息要指出是哪個步驟、哪一種檢查，並說明為什麼這樣不行
	problems := verificationExitProblems([]stepView{goFix, goNoExit, push}, gofmtPushVerifications)
	if len(problems) != 1 || !strings.Contains(problems[0], "第 2 個步驟 (Verify no remaining gofmt issues)") || !strings.Contains(problems[0], "gofmt -l") || !strings.Contains(problems[0], "後面的推送照樣執行") {
		t.Errorf("Go：確認步驟沒有 exit 非 0 時，必須剛好一個問題，指出確認步驟 (第 2 個步驟) 與檢查 (gofmt -l)，並說明後面的推送照樣執行，實際的問題是 %q", problems)
	}

	// 真實寫法一個問題也不能有
	if problems := verificationExitProblems([]stepView{fix, verify, push}, ruffPushVerifications); len(problems) != 0 {
		t.Errorf("Ruff：真實寫法不能有任何問題，實際是 %q", problems)
	}
}

// TestPushAfterVerificationProblems 確認「先檢查、通過才推送」的規則，檢查的指令由呼叫端依 job 指定 (Ruff 版與 gofmt 版各有一組案例)：
// Ruff 版要有 ruff check (不帶 --fix 與 --exit-zero) 與 ruff format --check 兩種檢查，Go 版要有 gofmt -l (不帶 -w)，
// 推送排在它們最後出現的位置之後，檢查步驟沒有 continue-on-error (明確寫 false 可以) 與 if，
// 推送步驟沒有 if 與 continue-on-error 才通過 (多種檢查放在同一個步驟或分開的步驟都可以)；
// 推送在檢查之前或中間、和檢查放在同一個步驟、其中一個推送步驟在檢查之前、缺少任何一種檢查 (修正指令、沒帶 --check 的 ruff format 與 gofmt -w 都不算檢查，
// 別的 job 的檢查也不能代替)、檢查步驟設 continue-on-error: true 或運算式、檢查步驟有 if、
// 推送步驟有 if (always()、failure()、success() 與一般條件都不行)、推送步驟設 continue-on-error: true 或運算式 (推送失敗會被當成成功)、
// 沒有推送 (引號內與註解裡的 git push 不算)、沒有任何步驟都不通過。
func TestPushAfterVerificationProblems(t *testing.T) {
	fix := stepView{Name: "Auto-fix with Ruff", Run: "uv run --no-sync ruff check . --fix --exit-zero\nuv run --no-sync ruff format ."}
	verify := stepView{Name: "Verify no remaining Ruff issues", Run: "status=0\nuv run --no-sync ruff check . || status=1\nuv run --no-sync ruff format --check . || status=1\nif [ \"$status\" -ne 0 ]; then\n  echo \"::error::自動修正後仍有 Ruff 修不掉的問題，這次不推回任何修正\"\n  exit 1\nfi"}
	lintCheck := stepView{Name: "Ruff lint check", Run: "uv run --no-sync ruff check ."}
	formatCheck := stepView{Name: "Ruff format check", Run: "uv run --no-sync ruff format --check ."}
	push := stepView{Name: "Commit and push fixes", Run: "git config user.name \"github-actions[bot]\"\ngit add -A -- .\ngit diff --cached --quiet || git commit -m \"style: 自動修正程式碼風格 (Ruff)\"\ngit push"}
	report := stepView{Name: "Print summary", Run: "echo done"}

	// 以下是 Go 版 (format-autofix) 的步驟，寫法和 backend-go-ci.yml 的 format-autofix 相同
	goFix := stepView{Name: "Auto-fix gofmt", Run: "gofmt -w ."}
	goVerify := stepView{Name: "Verify no remaining gofmt issues", Run: "unformatted=\"$(gofmt -l .)\"\nif [ -n \"$unformatted\" ]; then\n  echo \"$unformatted\"\n  echo \"::error::自動修正後仍有 Go 檔案的格式不符合 gofmt，這次不推回任何修正\"\n  exit 1\nfi"}
	goPush := stepView{Name: "Commit and push fixes", Run: "git config user.name \"github-actions[bot]\"\ngit add -A -- .\ngit diff --cached --quiet || git commit -m \"style: 自動修正程式碼風格 (gofmt)\"\ngit push"}

	// withContinueOnError、withIf 與 withRun 回傳只改 continue-on-error、if 或 run 的步驟複本，讓每個案例只寫出和正確寫法不同的地方
	withContinueOnError := func(step stepView, value string) stepView {
		step.ContinueOnError = value
		return step
	}
	withIf := func(step stepView, condition string) stepView {
		step.If = condition
		return step
	}
	withRun := func(step stepView, run string) stepView {
		step.Run = run
		return step
	}

	const (
		// wantOrder 是推送排在檢查之前時，說明裡必須出現的文字。
		wantOrder = "推送必須排在所有檢查之後"
		// wantNoPush 是沒有推送步驟時，說明裡必須出現的文字。
		wantNoPush = "沒有任何步驟執行 git push"
		// wantNoLint 是沒有 ruff check 步驟時，說明裡必須出現的文字。
		wantNoLint = "沒有任何步驟執行 ruff check"
		// wantNoFormat 是沒有 ruff format --check 步驟時，說明裡必須出現的文字。
		wantNoFormat = "沒有任何步驟執行 ruff format --check"
		// wantNoGofmt 是沒有 gofmt -l 步驟時，說明裡必須出現的文字。
		wantNoGofmt = "沒有任何步驟執行 gofmt -l"
		// wantCheckContinue 是檢查步驟設了 continue-on-error 時，說明裡必須出現的文字。
		wantCheckContinue = "是推送之前的檢查，不能設 continue-on-error"
		// wantCheckIf 是檢查步驟有 if 時，說明裡必須出現的文字。
		wantCheckIf = "是推送之前的檢查，不能有 if"
		// wantPushContinue 是推送步驟設了 continue-on-error 時，說明裡必須出現的文字。
		wantPushContinue = "執行 git push，不能設 continue-on-error"
		// wantPushIf 是推送步驟有 if 時，說明裡必須出現的文字。
		wantPushIf = "執行 git push，不能有 if"
		// wantPushIfReason 是推送步驟的 if 寫在 ${{ }} 裡時，說明裡必須出現的文字。
		wantPushIfReason = "if: always() 或 failure()"
	)

	// Ruff 版：要求 ruff check 與 ruff format --check 兩種檢查
	ruffCases := []stepProblemCase{
		{"修正、一個步驟做兩項檢查、推送", []stepView{fix, verify, push}, ""},
		{"兩項檢查分成兩個步驟，推送在最後", []stepView{fix, lintCheck, formatCheck, push}, ""},
		{"檢查與推送之間還有別的步驟", []stepView{fix, verify, report, push}, ""},
		{"檢查設 continue-on-error: false", []stepView{fix, withContinueOnError(verify, "false"), push}, ""},
		{"推送設 continue-on-error: false", []stepView{fix, verify, withContinueOnError(push, "false")}, ""},
		{"uv run 不帶 --no-sync 與帶路徑的 ruff", []stepView{
			withRun(lintCheck, "uv run ruff check ."),
			withRun(formatCheck, ".venv/bin/ruff format --check ."),
			push,
		}, ""},
		{"git push 帶遠端與分支", []stepView{fix, verify, withRun(push, "git push origin HEAD:refs/heads/fix")}, ""},

		{"推送在檢查之前", []stepView{fix, push, verify}, wantOrder},
		{"推送夾在兩項檢查中間", []stepView{lintCheck, push, formatCheck}, wantOrder},
		{"檢查、推送、再檢查", []stepView{verify, push, verify}, wantOrder},
		{"兩個推送步驟，其中一個在檢查之前", []stepView{push, verify, push}, wantOrder},
		{"推送與檢查在同一個步驟", []stepView{fix, withRun(verify, verify.Run+"\ngit push")}, wantOrder},
		{"推送是第一個步驟", []stepView{push, verify}, wantOrder},

		{"只有 ruff check，沒有 ruff format --check", []stepView{fix, lintCheck, push}, wantNoFormat},
		{"只有 ruff format --check，沒有 ruff check", []stepView{fix, formatCheck, push}, wantNoLint},
		{"修正指令不算檢查", []stepView{fix, push}, wantNoLint},
		{"修正指令不算 format 檢查", []stepView{fix, push}, wantNoFormat},
		{"ruff format 沒有 --check 不算檢查", []stepView{lintCheck, withRun(formatCheck, "uv run --no-sync ruff format ."), push}, wantNoFormat},
		{"ruff check 帶 --fix 不算檢查", []stepView{withRun(lintCheck, "uv run --no-sync ruff check . --fix"), formatCheck, push}, wantNoLint},
		{"ruff check 帶 --fix-only 不算檢查", []stepView{withRun(lintCheck, "uv run --no-sync ruff check . --fix-only"), formatCheck, push}, wantNoLint},
		{"ruff check 帶 --exit-zero 不算檢查", []stepView{withRun(lintCheck, "uv run --no-sync ruff check . --exit-zero"), formatCheck, push}, wantNoLint},
		{"檢查寫在引號內不算", []stepView{lintCheck, withRun(formatCheck, "echo \"uv run ruff format --check .\""), push}, wantNoFormat},
		{"Go 版的 gofmt -l 不能代替 ruff check", []stepView{goFix, goVerify, goPush}, wantNoLint},
		{"Go 版的 gofmt -l 不能代替 ruff format --check", []stepView{goFix, goVerify, goPush}, wantNoFormat},

		{"檢查設 continue-on-error: true", []stepView{fix, withContinueOnError(verify, "true"), push}, wantCheckContinue},
		{"檢查的 continue-on-error 是運算式", []stepView{fix, withContinueOnError(verify, "${{ github.event_name == 'push' }}"), push}, wantCheckContinue},
		{"分開的兩個檢查步驟，format 檢查設 continue-on-error: true", []stepView{fix, lintCheck, withContinueOnError(formatCheck, "true"), push}, wantCheckContinue},
		{"分開的兩個檢查步驟，lint 檢查設 continue-on-error: true", []stepView{fix, withContinueOnError(lintCheck, "true"), formatCheck, push}, wantCheckContinue},
		{"檢查步驟有 if", []stepView{fix, withIf(verify, "github.event_name == 'pull_request'"), push}, wantCheckIf},
		{"檢查步驟的 if 是 false", []stepView{fix, withIf(verify, "${{ false }}"), push}, wantCheckIf},

		{"推送有 if: always()", []stepView{fix, verify, withIf(push, "always()")}, wantPushIf},
		{"推送有 if: failure()", []stepView{fix, verify, withIf(push, "failure()")}, wantPushIf},
		{"推送有 if: success()", []stepView{fix, verify, withIf(push, "success()")}, wantPushIf},
		{"推送有一般條件的 if", []stepView{fix, verify, withIf(push, "github.event_name == 'pull_request'")}, wantPushIf},
		{"推送的 if 寫在 ${{ }} 裡", []stepView{fix, verify, withIf(push, "${{ always() }}")}, wantPushIfReason},

		{"推送設 continue-on-error: true", []stepView{fix, verify, withContinueOnError(push, "true")}, wantPushContinue},
		{"推送的 continue-on-error 是運算式", []stepView{fix, verify, withContinueOnError(push, "${{ github.event_name == 'pull_request' }}")}, wantPushContinue},

		{"沒有推送步驟", []stepView{fix, verify}, wantNoPush},
		{"只有 echo 與註解提到 git push", []stepView{fix, verify, withRun(report, "echo \"git push\"\n# git push")}, wantNoPush},
		{"git commit 不算推送", []stepView{fix, verify, withRun(push, "git commit -m style")}, wantNoPush},
		{"沒有任何步驟", nil, wantNoPush},
	}
	for _, c := range ruffCases {
		expectProblem(t, c.name, pushAfterVerificationProblems(c.steps, ruffPushVerifications), c.wantProblem)
	}

	// Go 版：只要求 gofmt -l 一種檢查 (見 gofmtPushVerifications)；其餘規則 (順序、continue-on-error、if) 與 Ruff 版相同
	gofmtCases := []stepProblemCase{
		{"Go：修正、確認、推送", []stepView{goFix, goVerify, goPush}, ""},
		{"Go：確認與推送之間還有別的步驟", []stepView{goFix, goVerify, report, goPush}, ""},
		{"Go：確認寫成不加引號的 unformatted=$(gofmt -l .)", []stepView{goFix, withRun(goVerify, "unformatted=$(gofmt -l .)\n[ -z \"$unformatted\" ] || exit 1"), goPush}, ""},
		{"Go：確認寫成 test -z \"$(gofmt -l .)\"", []stepView{goFix, withRun(goVerify, "test -z \"$(gofmt -l .)\""), goPush}, ""},
		{"Go：直接執行 gofmt -l .", []stepView{goFix, withRun(goVerify, "gofmt -l ."), goPush}, ""},
		{"Go：帶路徑的 gofmt 與 -s", []stepView{goFix, withRun(goVerify, "/usr/local/go/bin/gofmt -l -s ."), goPush}, ""},
		{"Go：確認設 continue-on-error: false", []stepView{goFix, withContinueOnError(goVerify, "false"), goPush}, ""},
		{"Go：推送設 continue-on-error: false", []stepView{goFix, goVerify, withContinueOnError(goPush, "false")}, ""},

		{"Go：推送在 gofmt -l 之前", []stepView{goFix, goPush, goVerify}, wantOrder},
		{"Go：推送是第一個步驟", []stepView{goPush, goVerify}, wantOrder},
		{"Go：推送與 gofmt -l 在同一個步驟", []stepView{goFix, withRun(goVerify, goVerify.Run+"\ngit push")}, wantOrder},
		{"Go：兩個推送步驟，其中一個在 gofmt -l 之前", []stepView{goPush, goVerify, goPush}, wantOrder},

		{"Go：gofmt -w 不算檢查", []stepView{goFix, goPush}, wantNoGofmt},
		{"Go：gofmt -l -w 會改寫檔案，不算檢查", []stepView{goFix, withRun(goVerify, "gofmt -l -w ."), goPush}, wantNoGofmt},
		{"Go：命令替換裡的 gofmt -w 不算檢查", []stepView{goFix, withRun(goVerify, "unformatted=\"$(gofmt -w .)\""), goPush}, wantNoGofmt},
		{"Go：沒有 gofmt -l 的步驟", []stepView{goFix, report, goPush}, wantNoGofmt},
		{"Go：gofmt -l 寫在引號內不算", []stepView{goFix, withRun(goVerify, "echo \"gofmt -l .\""), goPush}, wantNoGofmt},
		{"Go：只寫在註解裡的 gofmt -l 不算", []stepView{goFix, withRun(goVerify, "# gofmt -l ."), goPush}, wantNoGofmt},
		{"Go：Ruff 版的檢查不能代替 gofmt -l", []stepView{fix, verify, push}, wantNoGofmt},

		{"Go：gofmt -l 步驟設 continue-on-error: true", []stepView{goFix, withContinueOnError(goVerify, "true"), goPush}, wantCheckContinue},
		{"Go：gofmt -l 步驟的 continue-on-error 是運算式", []stepView{goFix, withContinueOnError(goVerify, "${{ github.event_name == 'push' }}"), goPush}, wantCheckContinue},
		{"Go：gofmt -l 步驟有 if", []stepView{goFix, withIf(goVerify, "github.event_name == 'pull_request'"), goPush}, wantCheckIf},

		{"Go：推送有 if: always()", []stepView{goFix, goVerify, withIf(goPush, "always()")}, wantPushIf},
		{"Go：推送設 continue-on-error: true", []stepView{goFix, goVerify, withContinueOnError(goPush, "true")}, wantPushContinue},

		{"Go：沒有推送步驟", []stepView{goFix, goVerify}, wantNoPush},
		{"Go：沒有任何步驟", nil, wantNoPush},
	}
	for _, c := range gofmtCases {
		expectProblem(t, c.name, pushAfterVerificationProblems(c.steps, gofmtPushVerifications), c.wantProblem)
	}

	// 沒有任何步驟時，缺少的東西 (推送與每一種檢查) 都要各自回報
	problems := pushAfterVerificationProblems(nil, ruffPushVerifications)
	for _, want := range []string{wantNoPush, wantNoLint, wantNoFormat} {
		expectProblem(t, "沒有任何步驟時也要回報："+want, problems, want)
	}
	problems = pushAfterVerificationProblems(nil, gofmtPushVerifications)
	for _, want := range []string{wantNoPush, wantNoGofmt} {
		expectProblem(t, "Go：沒有任何步驟時也要回報："+want, problems, want)
	}

	// 失敗訊息要指出是哪個步驟：推送在檢查之前時，訊息要有推送與檢查各自的步驟名稱與位置 (Ruff 版與 Go 版都一樣)
	problems = pushAfterVerificationProblems([]stepView{fix, push, verify}, ruffPushVerifications)
	if len(problems) != 1 || !strings.Contains(problems[0], "第 2 個步驟 (Commit and push fixes)") || !strings.Contains(problems[0], "第 3 個步驟 (Verify no remaining Ruff issues)") {
		t.Errorf("推送在檢查之前時，必須剛好一個問題，並指出推送 (第 2 個步驟) 與最後的檢查 (第 3 個步驟)，實際的問題是 %q", problems)
	}
	problems = pushAfterVerificationProblems([]stepView{goFix, goPush, goVerify}, gofmtPushVerifications)
	if len(problems) != 1 || !strings.Contains(problems[0], "第 2 個步驟 (Commit and push fixes)") || !strings.Contains(problems[0], "第 3 個步驟 (Verify no remaining gofmt issues)") {
		t.Errorf("Go：推送在 gofmt -l 之前時，必須剛好一個問題，並指出推送 (第 2 個步驟) 與最後的檢查 (第 3 個步驟)，實際的問題是 %q", problems)
	}

	// 推送步驟設 continue-on-error: true 時，必須剛好一個問題，而且指的是推送步驟 (第 3 個步驟，不是檢查步驟)，並說明推送失敗會被當成成功
	expectPushContinueProblem := func(name string, steps []stepView, verifications []pushVerification) {
		t.Helper()
		problems := pushAfterVerificationProblems(steps, verifications)
		if len(problems) != 1 || !strings.Contains(problems[0], "第 3 個步驟 (Commit and push fixes)") || !strings.Contains(problems[0], wantPushContinue) || !strings.Contains(problems[0], "被當成成功") {
			t.Errorf("%s：推送步驟設 continue-on-error: true 時，必須剛好一個問題，指出推送步驟 (第 3 個步驟) 並說明推送失敗會被當成成功，實際的問題是 %q", name, problems)
		}
	}
	expectPushContinueProblem("Ruff 版", []stepView{fix, verify, withContinueOnError(push, "true")}, ruffPushVerifications)
	expectPushContinueProblem("Go 版", []stepView{goFix, goVerify, withContinueOnError(goPush, "true")}, gofmtPushVerifications)

	// 一個步驟做兩種檢查又設 continue-on-error: true 時，訊息要列出這個步驟執行的兩種檢查
	problems = pushAfterVerificationProblems([]stepView{fix, withContinueOnError(verify, "true"), push}, ruffPushVerifications)
	if len(problems) != 1 || !strings.Contains(problems[0], "ruff check (只檢查：不帶 --fix 與 --exit-zero)") || !strings.Contains(problems[0], "ruff format --check") {
		t.Errorf("一個步驟做兩種檢查又設 continue-on-error: true 時，必須剛好一個問題，並列出兩種檢查的名稱，實際的問題是 %q", problems)
	}

	// 檢查與推送都設好時，一個問題也不能有
	if problems := pushAfterVerificationProblems([]stepView{fix, verify, push}, ruffPushVerifications); len(problems) != 0 {
		t.Errorf("正確的寫法 (修正、檢查、推送) 不能有任何問題，實際是 %q", problems)
	}
	if problems := pushAfterVerificationProblems([]stepView{goFix, goVerify, goPush}, gofmtPushVerifications); len(problems) != 0 {
		t.Errorf("Go：正確的寫法 (gofmt -w、gofmt -l、推送) 不能有任何問題，實際是 %q", problems)
	}
}
