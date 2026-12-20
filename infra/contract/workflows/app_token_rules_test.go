package workflows

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// 這個檔案放「App token 步驟」這一類的 CI workflow 檢查規則：
// 會把修正推回 PR 分支的自動修正 job (Backend CI 的 lint-autofix、Backend Go CI、Web CI 與 Infra CI 的 format-autofix)，
// 改用 GitHub App 的安裝 token 推送 (以 actions/create-github-app-token 產生)，推回的 commit 才會像一般推送一樣觸發 CI。
// 這個 token 能做的事必須盡量小：只有目前這個 repo (repositories 限定為這個 repo，也不能設 owner 把 token 導到別的帳號底下的同名 repo) 的 contents 寫入權限、產生它的 action 以 commit SHA 固定、
// job 結束時自動撤銷，而且 App 的識別與私鑰只能取自指定的 repo 變數與 secret。
// 另外，修正 job 的 checkout 必須用這個 token (checkout 的 token 輸入取自 App token 步驟的輸出)，留在 .git/config 的憑證才是 App token，
// 之後的 git push 才會以它推送，推回的 commit 才會觸發 CI。
// 規則只看一個 job 的步驟清單，job 層級與 workflow 層級的 env 不在範圍內。
// 由 Backend CI、Backend Go CI、Web CI 與 Infra CI 的測試，對各自的自動修正 job 呼叫 requireAppTokenStep 與 requireCheckoutUsesAppToken；每條規則都有對應的表格測試。

// appTokenActionPrefix 是產生 GitHub App 安裝 token 的 action 在步驟 uses 的開頭 (含 @，才不會誤認名稱只是前綴相同的其他 action)。
const appTokenActionPrefix = "actions/create-github-app-token@"

// appTokenClientIDExpression 是 App token 步驟的 client-id 必須設的運算式 (多餘的空白與換行壓成一個空格之後比對)：
// 讀 repo 變數 AUTOFIX_APP_CLIENT_ID，Client ID 不是機密，放變數方便查看。
const appTokenClientIDExpression = "${{ vars.AUTOFIX_APP_CLIENT_ID }}"

// appTokenPrivateKeyExpression 是 App token 步驟的 private-key 必須設的運算式 (多餘的空白與換行壓成一個空格之後比對)：
// 讀 secret AUTOFIX_APP_PRIVATE_KEY，App 的私鑰只放在這個 secret。
const appTokenPrivateKeyExpression = "${{ secrets.AUTOFIX_APP_PRIVATE_KEY }}"

// appTokenRepositoriesExpression 是 App token 步驟的 repositories 必須設的運算式 (多餘的空白與換行壓成一個空格之後比對)：
// 只涵蓋目前這個 repo；沒設時 token 會涵蓋 App 安裝到的所有 repo。搭配不設 owner (見 appTokenOwnerInput)，token 才只涵蓋目前這個帳號底下的這個 repo。
const appTokenRepositoriesExpression = "${{ github.event.repository.name }}"

// appTokenContentsInput 是 App token 步驟唯一允許的權限輸入名稱 (小寫)，值必須是 write。
const appTokenContentsInput = "permission-contents"

// appTokenPermissionPrefix 是權限輸入名稱的開頭 (小寫)；App token 步驟只能有 appTokenContentsInput 這一個以它開頭的輸入。
const appTokenPermissionPrefix = "permission-"

// appTokenOwnerInput 是 App token 步驟的 owner 輸入名稱 (小寫)，一律不允許設定：
// 沒設時 token 的擁有者預設是目前這個 repo 的擁有者；設了 owner 之後，token 會對應「owner 底下、名稱同 repositories 的 repo」，
// App 也裝在那個帳號時，token 就會涵蓋別的帳號底下的同名 repo，「token 只涵蓋這個 repo」的規則就守不住。
const appTokenOwnerInput = "owner"

// appTokenAllowedInputs 是 App token 步驟的 with 底下允許的輸入名稱 (小寫)：
// 只有 client-id、private-key、permission-contents、repositories 這四個。
// 不允許 owner (原因見 appTokenOwnerInput，會有專屬的失敗訊息)，其他輸入也一律不允許：它們可能放寬 token 的範圍、改變 token 送往的位置或延長 token 的壽命。
var appTokenAllowedInputs = []string{"client-id", "private-key", appTokenContentsInput, "repositories"}

// appTokenPinReason 是「App token 步驟沒有以 commit SHA 固定」失敗訊息的原因說明。
const appTokenPinReason = "這個步驟拿得到 App 的私鑰，tag 與分支都可以被移動或覆寫，上游被入侵時私鑰就會外洩，攻擊者能用它產生本 repo 的寫入 token；commit SHA 不會被移動"

// checkoutActionName 是 checkout 的 action 名稱 (不含 @ 與版本)：步驟的 uses 指向它，這個步驟就算 checkout 步驟 (見 isCheckoutStep)。
const checkoutActionName = "actions/checkout"

// collapseSpaces 去掉文字前後的空白，並把中間連續的空白 (含換行) 壓成一個空格，比對運算式前先用它處理，多餘的空白與換行不影響結果。
// 運算式裡大括號內沒有空白的寫法 (${{vars.X}}) 不會被補上空白，仍然和 ${{ vars.X }} 不相等，比對時視為不符。
func collapseSpaces(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// usesActionNamed 判斷步驟的 uses 是不是指向 action 這個 action (action 是不含 @ 與版本的名稱，例如 actions/checkout)。
// 比對不分大小寫：GitHub 解析 action 名稱時不分大小寫，只認大小寫相同的寫法的話，換個大小寫就能讓步驟躲過依名稱做的檢查。
// 名稱後面接 @ (版本)、接 / (子目錄) 或什麼都沒接都算；名稱只是前綴相同的其他 action (例如 actions/checkout-extra) 不算。
func usesActionNamed(uses, action string) bool {
	rest, found := strings.CutPrefix(strings.ToLower(uses), strings.ToLower(action))
	return found && (rest == "" || strings.HasPrefix(rest, "@") || strings.HasPrefix(rest, "/"))
}

// isAppTokenStep 判斷一個步驟是不是 App token 步驟：uses 指向 actions/create-github-app-token (比對方式見 usesActionNamed)。
// 不分大小寫，才不會讓換個大小寫的第二個 App token 步驟躲過「剛好一個」的計算；名稱只是前綴相同的其他 action (例如 actions/create-github-app-token-extra) 不算。
func isAppTokenStep(step stepView) bool {
	return usesActionNamed(step.Uses, strings.TrimSuffix(appTokenActionPrefix, "@"))
}

// isCheckoutStep 判斷一個步驟是不是 checkout 步驟：uses 指向 actions/checkout (比對方式見 usesActionNamed)。
// 不分大小寫，才不會讓寫成 Actions/Checkout 的 checkout 躲過「每個 checkout 都要用 App token」的檢查；run 裡提到名稱不算。
func isCheckoutStep(step stepView) bool {
	return usesActionNamed(step.Uses, checkoutActionName)
}

// appTokenStepPositions 回傳步驟清單裡所有 App token 步驟的位置 (從 0 開始)，依清單順序；沒有時是空清單。
func appTokenStepPositions(steps []stepView) []int {
	var positions []int
	for position, step := range steps {
		if isAppTokenStep(step) {
			positions = append(positions, position)
		}
	}
	return positions
}

// findAppTokenStep 回傳步驟清單裡的 App token 步驟 (取得它的 id 與位置)；
// 剛好一個時第二個回傳值是 true，沒有或有兩個以上時回傳 (空的步驟, false)，不去猜是哪一個。
func findAppTokenStep(steps []stepView) (stepView, bool) {
	positions := appTokenStepPositions(steps)
	if len(positions) != 1 {
		return stepView{}, false
	}
	return steps[positions[0]], true
}

// lowercaseInputNames 把步驟 with 底下的輸入名稱全部轉成小寫：GitHub Actions 的輸入名稱不分大小寫，
// PERMISSION-WORKFLOWS 與 permission-workflows 是同一個輸入，比對前必須先轉成小寫，才不會漏掉用大寫寫的輸入。
// 回傳「小寫名稱 -> 值」，以及轉成小寫之後撞名的名稱 (已排序，每個只出現一次)；撞名時 inputs 只留名稱排序在前面的那一個值。
func lowercaseInputNames(with map[string]string) (inputs map[string]string, duplicated []string) {
	inputs = map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(with)) {
		lower := strings.ToLower(name)
		if _, seen := inputs[lower]; seen {
			if !slices.Contains(duplicated, lower) {
				duplicated = append(duplicated, lower)
			}
			continue
		}
		inputs[lower] = with[name]
	}
	return inputs, duplicated
}

// appTokenPinProblems 檢查 App token 步驟的 uses，回傳所有不符之處 (全部符合時是空清單)：
// action 必須完全寫成 actions/create-github-app-token (含大小寫，不能多接子目錄)，
// @ 後面必須是 40 碼小寫十六進位的 commit SHA (用 commitSHAPattern 判斷)；沒有 @、是 tag 或分支、長度不對、含大寫都算問題。
// label 是訊息開頭指出步驟的文字 (第幾個步驟與名稱)。
func appTokenPinProblems(label, uses string) []string {
	var problems []string
	action, ref, hasRef := strings.Cut(uses, "@")
	if want := strings.TrimSuffix(appTokenActionPrefix, "@"); action != want {
		problems = append(problems, fmt.Sprintf("%s 的 uses 寫成 %q，action 必須完全寫成 %s (含大小寫，也不能多接子目錄)：GitHub 對 action 名稱不分大小寫，寫法不一致時，其他規則與人都容易看漏", label, redactDigits(action), want))
	}
	switch {
	case !hasRef:
		problems = append(problems, fmt.Sprintf("%s 沒有寫版本，必須在名稱後面加 @ 與 40 碼小寫十六進位的 commit SHA：%s", label, appTokenPinReason))
	case !commitSHAPattern.MatchString(ref):
		problems = append(problems, fmt.Sprintf("%s 的版本寫成 %q，必須改成 40 碼小寫十六進位的 commit SHA：%s", label, redactDigits(ref), appTokenPinReason))
	}
	return problems
}

// appTokenInputProblems 檢查 App token 步驟 with 底下的輸入 (名稱不分大小寫)，回傳所有不符之處 (全部符合時是空清單)：
//   - client-id 必須是 appTokenClientIDExpression；設了已標為 deprecated 的 app-id 也算問題；
//   - private-key 必須是 appTokenPrivateKeyExpression，訊息不印出它的實際內容 (寫死的私鑰不能被印進公開的 log)；
//   - permission-contents 必須剛好是 write，而且它必須是唯一一個以 permission- 開頭的輸入；
//   - repositories 必須是 appTokenRepositoriesExpression (列多個 repo 或寫死別的名稱都不行)；
//   - 不能設 owner (不論值，連 ${{ github.repository_owner }} 也不行)：沒設時預設是目前這個 repo 的擁有者，設了就能把 token 導到別的帳號底下的同名 repo；
//   - 不能設 skip-token-revoke (不論值)；
//   - 其他不在 appTokenAllowedInputs 內的輸入都算問題；同一個輸入以不同大小寫寫了兩次也算問題。
//
// 三個運算式在壓掉多餘的空白之後逐字比對；label 是訊息開頭指出步驟的文字 (第幾個步驟與名稱)。
func appTokenInputProblems(label string, with map[string]string) []string {
	inputs, duplicated := lowercaseInputNames(with)
	var problems []string

	for _, name := range duplicated {
		problems = append(problems, fmt.Sprintf("%s 的 with 把 %s 以不同的大小寫寫了不只一次：輸入名稱不分大小寫，執行時其中一個會蓋掉另一個，實際用的是哪個值看不出來，必須只寫一次", label, redactDigits(name)))
	}

	// App 的識別：一律以 client-id 提供，取自 repo 變數
	if _, set := inputs["app-id"]; set {
		problems = append(problems, fmt.Sprintf("%s 設了 app-id：它是已標為 deprecated 的舊輸入，App 的識別一律以 client-id 提供 (取自 repo 變數 AUTOFIX_APP_CLIENT_ID)，不能再設 app-id", label))
	}
	clientID, set := inputs["client-id"]
	switch {
	case !set:
		problems = append(problems, fmt.Sprintf("%s 沒有設 client-id：必須設成 %s，App 的識別取自 repo 變數，沒有它就產生不了 token", label, appTokenClientIDExpression))
	case collapseSpaces(clientID) != appTokenClientIDExpression:
		problems = append(problems, fmt.Sprintf("%s 的 client-id 必須是 %s，實際是 %q：Client ID 統一放在 repo 變數；改讀 secret、換成別的變數名稱或寫死都不行，運算式除了多餘的空白之外必須逐字相同", label, appTokenClientIDExpression, redactDigits(collapseSpaces(clientID))))
	}

	// 私鑰：實際內容一律不印出來
	privateKey, set := inputs["private-key"]
	switch {
	case !set:
		problems = append(problems, fmt.Sprintf("%s 沒有設 private-key：必須設成 %s，沒有私鑰就產生不了 token", label, appTokenPrivateKeyExpression))
	case collapseSpaces(privateKey) != appTokenPrivateKeyExpression:
		problems = append(problems, fmt.Sprintf("%s 的 private-key 必須是 %s：App 的私鑰只放在這個 secret，讀別的 secret 或寫死都不行；為避免把可能是私鑰本身的內容印進公開的 log，這裡不印出實際的內容", label, appTokenPrivateKeyExpression))
	}

	// 權限：只有 contents 的寫入，其他權限一律不能要求
	contents, set := inputs[appTokenContentsInput]
	switch {
	case !set:
		problems = append(problems, fmt.Sprintf("%s 沒有設 %s：這個 token 只需要 contents 的寫入權限，必須設成 write；沒有任何 %s* 輸入時，token 會繼承 App 安裝到的全部權限", label, appTokenContentsInput, appTokenPermissionPrefix))
	case contents != "write":
		problems = append(problems, fmt.Sprintf("%s 的 %s 必須是 write，實際是 %q：這個 token 只用來把修正推回 PR 分支，需要寫入 contents，不多也不少；必須逐字寫 write", label, appTokenContentsInput, redactDigits(contents)))
	}
	for _, name := range slices.Sorted(maps.Keys(inputs)) {
		if strings.HasPrefix(name, appTokenPermissionPrefix) && name != appTokenContentsInput {
			problems = append(problems, fmt.Sprintf("%s 設了 %s：%s 必須是唯一的 %s* 輸入，多要求的權限會讓外洩的 token 能做更多事 (例如 workflows 權限能修改 workflow 檔)", label, redactDigits(name), appTokenContentsInput, appTokenPermissionPrefix))
		}
	}

	// 涵蓋範圍：只有目前這個 repo
	repositories, set := inputs["repositories"]
	switch {
	case !set:
		problems = append(problems, fmt.Sprintf("%s 沒有設 repositories：沒設時 token 涵蓋 App 安裝到的所有 repo，必須設成 %s，只涵蓋目前這個 repo", label, appTokenRepositoriesExpression))
	case collapseSpaces(repositories) != appTokenRepositoriesExpression:
		problems = append(problems, fmt.Sprintf("%s 的 repositories 必須是 %s，實際是 %q：只能涵蓋目前這個 repo，列出多個 repo (逗號分隔) 或寫死別的名稱都不行", label, appTokenRepositoriesExpression, redactDigits(collapseSpaces(repositories))))
	}

	// 擁有者：一律不設 owner，沒設時預設是目前這個 repo 的擁有者
	if owner, ownerSet := inputs[appTokenOwnerInput]; ownerSet {
		problems = append(problems, fmt.Sprintf("%s 設了 %s (值是 %q)：沒設時 token 的擁有者預設是目前這個 repo 的擁有者；設了之後，token 會對應「%s 底下、名稱同 repositories 的 repo」，App 也裝在那個帳號時，token 就會涵蓋別的帳號底下的同名 repo，不再只限這個 repo；不論值是什麼都不接受 (連 ${{ github.repository_owner }} 也不必寫，預設就是它)，必須不設 %s", label, appTokenOwnerInput, redactDigits(owner), appTokenOwnerInput, appTokenOwnerInput))
	}

	// 壽命：預設在 job 結束時撤銷 token，一律不設 skip-token-revoke
	if skip, skipSet := inputs["skip-token-revoke"]; skipSet {
		problems = append(problems, fmt.Sprintf("%s 設了 skip-token-revoke (值是 %q)：這個 action 預設會在 job 結束時撤銷 token，讓外洩的 token 很快失效；設了這個輸入就可能讓 token 一直有效，不論值是 true 或 false 都不接受 (預設就是撤銷，不必寫)", label, redactDigits(skip)))
	}

	// 其他輸入 (app-id、owner、skip-token-revoke 與 permission-* 上面已經逐項說明過)
	for _, name := range slices.Sorted(maps.Keys(inputs)) {
		if slices.Contains(appTokenAllowedInputs, name) || name == "app-id" || name == appTokenOwnerInput || name == "skip-token-revoke" || strings.HasPrefix(name, appTokenPermissionPrefix) {
			continue
		}
		problems = append(problems, fmt.Sprintf("%s 的 with 設了未預期的輸入 %q：這個步驟只允許 %s；其他輸入 (例如 github-api-url 會把用私鑰簽出的憑證送到別的網址) 可能放寬 token 的範圍、改變它送往的位置或延長它的壽命", label, redactDigits(name), strings.Join(appTokenAllowedInputs, "、")))
	}
	return problems
}

// appTokenStepProblems 檢查步驟清單裡的 App token 步驟，回傳所有不符之處 (全部符合時是空清單)：
// 必須剛好一個 uses 指向 actions/create-github-app-token 的步驟 (沒有、兩個以上都算問題，兩個以上時不再逐一檢查內容，改成只留一個之後才會繼續檢查)，
// 而且這個步驟：以 commit SHA 固定 (見 appTokenPinProblems)、有 id (之後 checkout 要以 steps.<id>.outputs.token 取用 token)、
// 沒有設 env (action 會讀 INPUT_ 開頭的環境變數，用 env 就能繞過 with 的所有檢查)、
// with 的輸入符合規定 (見 appTokenInputProblems)。
// 訊息裡印出的內容都先遮蔽 6 位以上的連續數字，private-key 的實際內容完全不印。
func appTokenStepProblems(steps []stepView) []string {
	action := strings.TrimSuffix(appTokenActionPrefix, "@")
	positions := appTokenStepPositions(steps)
	if len(positions) == 0 {
		return []string{fmt.Sprintf("沒有 %s 步驟：修正 job 必須先用它產生 GitHub App 的安裝 token，再用這個 token 推回修正，推回的 commit 才會觸發 CI；沒有這個步驟，就只能用 GITHUB_TOKEN 推送，推回的 commit 不會觸發任何 workflow", action)}
	}
	if len(positions) > 1 {
		places := make([]string, 0, len(positions))
		for _, position := range positions {
			places = append(places, fmt.Sprintf("第 %d 個步驟 (%s)", position+1, redactDigits(steps[position].Name)))
		}
		return []string{fmt.Sprintf("有 %d 個 %s 步驟 (%s)，必須剛好一個：一個 job 只需要產生一次 token，多出來的步驟可能要求更大的權限或涵蓋更多 repo，規則只檢查其中一個的話，其他的就等於沒有被檢查", len(positions), action, strings.Join(places, "、"))}
	}

	position := positions[0]
	step := steps[position]
	label := fmt.Sprintf("第 %d 個步驟 (%s)", position+1, redactDigits(step.Name))

	problems := appTokenPinProblems(label, step.Uses)
	if step.ID == "" {
		problems = append(problems, fmt.Sprintf("%s 沒有 id：之後的 checkout 要以 steps.<id>.outputs.token 取用這個 token，沒有 id 就取不到", label))
	}
	if len(step.Env) > 0 {
		problems = append(problems, fmt.Sprintf("%s 設了 env (%q)：這個 action 會讀 INPUT_ 開頭的環境變數 (例如 INPUT_PERMISSION-WORKFLOWS)，用 env 就能繞過 with 的所有檢查，NODE_OPTIONS 與代理設定也能改變它的行為，所以這個步驟不能設 env", label, redactAll(slices.Sorted(maps.Keys(step.Env)))))
	}
	return append(problems, appTokenInputProblems(label, step.With)...)
}

// requireAppTokenStep 確認 workflow 裡 jobName 這個 job 的步驟清單有剛好一個符合規定的 App token 步驟 (見 appTokenStepProblems)。
func requireAppTokenStep(t *testing.T, workflow *contract.Workflow, jobName string) {
	t.Helper()
	steps := jobSteps(t, mustJob(t, workflow, jobName), jobName)
	for _, problem := range appTokenStepProblems(steps) {
		t.Errorf("job %s：%s", jobName, problem)
	}
}

// appTokenOutputExpression 回傳 App token 步驟 (id 是 stepID) 產生的 token 的運算式 ${{ steps.<id>.outputs.token }}，
// checkout 的 token 輸入必須逐字等於它 (多餘的空白除外)。
func appTokenOutputExpression(stepID string) string {
	return "${{ steps." + stepID + ".outputs.token }}"
}

// appTokenCheckoutStepProblems 檢查一個 checkout 步驟是不是用 appToken (已確認有 id 的 App token 步驟) 產生的 token，回傳所有不符之處 (全部符合時是空清單)：
//   - 必須排在 App token 步驟之後，排在前面時 checkout 執行時 token 還沒產生；
//   - token 壓掉多餘的空白之後必須等於 ${{ steps.<App token 步驟的 id>.outputs.token }}；沒設 (會用預設的 GITHUB_TOKEN)、改用別的 token、指向別的步驟或同一步驟的其他輸出、寫死都不行；
//   - persist-credentials 沒設或是 true：這個 job 靠 checkout 留在 .git/config 的 App token 推送，憑證不被保存 (false，或任何不是 true 的值) 就推不回去；
//   - 不能設 ssh-key (checkout 會改走 SSH，推送用的是那把金鑰，不是 App token) 與 github-server-url (token 會被送去別的伺服器)；
//   - 不能設 env：checkout 會讀 INPUT_ 開頭的環境變數，沒寫在 with 的輸入可以用 env 補上，等於繞過上面對 with 的檢查；
//   - 輸入名稱不分大小寫，同一個輸入以不同大小寫寫了兩次也算問題。
//
// 訊息裡印出的內容都先遮蔽 6 位以上的連續數字；token 與 ssh-key 實際寫的內容完全不印 (可能是憑證本身，不能被印進公開的 log)。
func appTokenCheckoutStepProblems(appToken, checkout stepView) []string {
	label := fmt.Sprintf("第 %d 個步驟 (%s)", checkout.Index+1, redactDigits(checkout.Name))
	shownWant := redactDigits(appTokenOutputExpression(appToken.ID))
	inputs, duplicated := lowercaseInputNames(checkout.With)
	var problems []string

	// 順序：checkout 執行時，App token 步驟必須已經產生 token
	if checkout.Index < appToken.Index {
		problems = append(problems, fmt.Sprintf("%s 的 checkout 排在 App token 步驟之前 (App token 步驟是第 %d 個步驟)：checkout 執行時 token 還沒產生，%s 的值是空的，checkout 拿不到 App token", label, appToken.Index+1, shownWant))
	}

	// 輸入名稱撞名：只看得到其中一個值，實際用的是哪個不確定
	for _, name := range duplicated {
		problems = append(problems, fmt.Sprintf("%s 的 checkout 的 with 把 %s 以不同的大小寫寫了不只一次：輸入名稱不分大小寫，執行時其中一個會蓋掉另一個，實際用的是哪個值看不出來，必須只寫一次", label, redactDigits(name)))
	}

	// token：必須逐字等於 App token 步驟的輸出，訊息不印出實際寫的內容
	token, set := inputs["token"]
	switch {
	case !set:
		problems = append(problems, fmt.Sprintf("%s 的 checkout 沒有設 token：沒設時 checkout 會用預設的 GITHUB_TOKEN，留在 .git/config 的憑證就不是 App token，之後 git push 推回的 commit 不會觸發任何 workflow；必須設成 %s", label, shownWant))
	case collapseSpaces(token) != appTokenOutputExpression(appToken.ID):
		problems = append(problems, fmt.Sprintf("%s 的 checkout 必須把 token 設成 %s (這個 job 的 App token 步驟的輸出)：改用 secrets.GITHUB_TOKEN 或 github.token、指向別的步驟或同一步驟的其他輸出、後面接備用值 (例如 || secrets.GITHUB_TOKEN)、寫死的字串都不行，留在 .git/config 的憑證就不是 App token；運算式除了多餘的空白之外必須逐字相同；為避免把可能是憑證本身的內容印進公開的 log，這裡不印出實際寫的內容", label, shownWant))
	}

	// 憑證必須留在 .git/config：checkout 只認 true (不分大小寫)，其他值 (false、空字串、0 等) 都不保存憑證
	if persist, persistSet := inputs["persist-credentials"]; persistSet && !strings.EqualFold(strings.TrimSpace(persist), "true") {
		problems = append(problems, fmt.Sprintf("%s 的 checkout 把 persist-credentials 設成 %q：這個 job 要靠 checkout 留在 .git/config 的 App token 推送，設成 false (或其他不是 true 的值，包含空字串，checkout 只認 true) 會讓憑證不被保存，之後的 git push 就推不回去；不必設這個輸入，預設就會保存", label, redactDigits(persist)))
	}

	// 推送與 token 的去向：不能改走 SSH 金鑰，也不能把 token 送去別的伺服器
	if _, sshSet := inputs["ssh-key"]; sshSet {
		problems = append(problems, fmt.Sprintf("%s 的 checkout 設了 ssh-key：設了之後 checkout 改用 SSH 抓取程式碼並把遠端網址改成 SSH，之後的 git push 用的是那把金鑰，不是 App token，App token 等於沒有被用到；必須不設 ssh-key (為避免把金鑰印進公開的 log，這裡不印出它的內容)", label))
	}
	if _, serverSet := inputs["github-server-url"]; serverSet {
		problems = append(problems, fmt.Sprintf("%s 的 checkout 設了 github-server-url：checkout 會把 App token 送到這個網址指定的伺服器，改成別的網址就等於把有寫入權限的 token 交給別人；必須不設它 (預設就是目前這個 GitHub)", label))
	}

	// env：INPUT_ 開頭的環境變數可以補上沒寫在 with 的輸入 (例如 INPUT_SSH-KEY)，繞過上面對 with 的檢查
	if len(checkout.Env) > 0 {
		problems = append(problems, fmt.Sprintf("%s 的 checkout 設了 env (%q)：checkout 會讀 INPUT_ 開頭的環境變數 (例如沒寫在 with 的 INPUT_SSH-KEY 與 INPUT_GITHUB-SERVER-URL)，用 env 就能繞過上面對 with 的檢查，讓 checkout 看起來用 App token、實際改用 SSH 金鑰或把 token 送去別的伺服器，所以 checkout 不能設 env", label, redactAll(slices.Sorted(maps.Keys(checkout.Env)))))
	}
	return problems
}

// appTokenCheckoutProblems 檢查步驟清單裡的 checkout 步驟是不是都用 App token，回傳所有不符之處 (全部符合時是空清單)：
// 先以 findAppTokenStep 取得剛好一個 App token 步驟，找不到 (沒有或有兩個以上，原因由 appTokenStepProblems 回報)，或它沒有 id (組不出期望的運算式) 時，
// 只回報一個問題，不再做其他檢查；
// 接著 job 裡至少要有一個 checkout 步驟 (uses 指向 actions/checkout，不分大小寫，見 isCheckoutStep)，沒有時掃描範圍不對，這個檢查等於沒有做；
// 每一個 checkout 步驟都必須符合 appTokenCheckoutStepProblems 的規定。
func appTokenCheckoutProblems(steps []stepView) []string {
	appToken, found := findAppTokenStep(steps)
	if !found {
		return []string{"找不到剛好一個 actions/create-github-app-token 步驟，就無法確認 checkout 用的 token 是不是它產生的 (是沒有還是有兩個以上，由 App token 步驟的檢查回報)"}
	}
	if appToken.ID == "" {
		return []string{fmt.Sprintf("第 %d 個步驟 (%s) 是 App token 步驟，但它沒有 id：無法組出 checkout 的 token 應有的寫法 steps.<id>.outputs.token，就無法確認 checkout 用的 token 是不是它產生的 (缺 id 也由 App token 步驟的檢查回報)", appToken.Index+1, redactDigits(appToken.Name))}
	}

	var problems []string
	checkouts := 0
	for _, step := range steps {
		if !isCheckoutStep(step) {
			continue
		}
		checkouts++
		problems = append(problems, appTokenCheckoutStepProblems(appToken, step)...)
	}
	if checkouts == 0 {
		problems = append(problems, "沒有 actions/checkout 步驟：這個檢查要確認 checkout 用的是 App token，job 裡沒有 checkout 的話 (掃描範圍不對)，檢查等於沒有做")
	}
	return problems
}

// requireCheckoutUsesAppToken 確認 workflow 裡 jobName 這個 job 的每一個 checkout 都用 App token 步驟產生的 token (見 appTokenCheckoutProblems)。
func requireCheckoutUsesAppToken(t *testing.T, workflow *contract.Workflow, jobName string) {
	t.Helper()
	steps := jobSteps(t, mustJob(t, workflow, jobName), jobName)
	for _, problem := range appTokenCheckoutProblems(steps) {
		t.Errorf("job %s：%s", jobName, problem)
	}
}

// TestAppTokenStepProblems 確認 App token 步驟的規則：
// 剛好一個 actions/create-github-app-token 步驟，以 40 碼小寫十六進位的 commit SHA 固定、有 id、沒有 env，
// with 的 client-id 是 ${{ vars.AUTOFIX_APP_CLIENT_ID }}、private-key 是 ${{ secrets.AUTOFIX_APP_PRIVATE_KEY }}、
// permission-contents 是 write 而且是唯一的 permission-* 輸入、repositories 是 ${{ github.event.repository.name }}、沒有設 owner、沒有設 skip-token-revoke 才通過
// (運算式的多餘空白與換行、輸入名稱的大小寫都不影響)；
// 缺少步驟 (含只有其他 action、名稱只是前綴相同的 action、run 裡提到名稱)、兩個以上的步驟 (含換大小寫躲起來的第二個)、action 寫法大小寫不同或接了子目錄、
// 以 tag 或分支固定、沒有 id、設了 env、缺 permission-contents 或值不是 write、多要求其他權限 (含大寫的輸入名稱)、
// client-id 改讀 secret 或別的變數或寫死或大括號裡沒有空白、設了 app-id、private-key 不是指定的 secret 或寫死、
// 沒有限制 repositories 或列了多個 repo、設了 owner (不論值，含大寫的輸入名稱，設了就能把 token 導到別的帳號底下的同名 repo)、
// 設了 skip-token-revoke (含 false)、設了未預期的輸入 (例如 github-api-url)、同一個輸入以不同大小寫寫兩次都不通過。
func TestAppTokenStepProblems(t *testing.T) {
	sha := strings.Repeat("a", 40)
	if len(sha) != 40 {
		t.Fatalf("測試用的 commit SHA 必須是 40 碼，實際是 %d 碼", len(sha))
	}
	pinned := appTokenActionPrefix + sha
	checkout := stepView{Name: "Checkout code", Uses: "actions/checkout@v6"}

	// goodInputs 回傳符合規定的 with 輸入；每次呼叫都回傳新的 map，案例修改它時才不會影響別的案例
	goodInputs := func() map[string]string {
		return map[string]string{"client-id": appTokenClientIDExpression, "private-key": appTokenPrivateKeyExpression, "permission-contents": "write", "repositories": appTokenRepositoriesExpression}
	}
	// goodStep 回傳符合規定的 App token 步驟，每次呼叫都回傳新的複本
	goodStep := func() stepView {
		return stepView{Name: "Create App token", ID: "app_token", Uses: pinned, With: goodInputs()}
	}
	// withInput 回傳 with 多設 (或改設) 一個輸入的步驟，讓案例只寫出和正確寫法不同的地方
	withInput := func(name, value string) stepView {
		step := goodStep()
		step.With[name] = value
		return step
	}
	// withoutInput 回傳 with 拿掉一個輸入的步驟
	withoutInput := func(name string) stepView {
		step := goodStep()
		delete(step.With, name)
		return step
	}
	// modified 回傳經過 change 修改的步驟，用在 with 以外的欄位 (uses、id、env) 或一次改多個輸入
	modified := func(change func(step *stepView)) stepView {
		step := goodStep()
		change(&step)
		return step
	}

	const (
		// wantMissing 是沒有取得 App token 步驟時，說明裡必須出現的文字。
		wantMissing = "沒有 actions/create-github-app-token 步驟"
		// wantMultiple 是取得 App token 的步驟不只一個時，說明裡必須出現的文字。
		wantMultiple = "必須剛好一個"
		// wantSHA 是 action 沒以 SHA 固定時，說明裡必須出現的文字。
		wantSHA = "必須改成 40 碼小寫十六進位的 commit SHA"
		// wantName 是 action 名稱的大小寫不對或多接了子目錄時，說明裡必須出現的文字。
		wantName = "必須完全寫成 actions/create-github-app-token"
	)
	cases := []stepProblemCase{
		{"正確的 App token 步驟", []stepView{goodStep()}, ""},
		{"前後還有別的步驟，run 裡提到名稱不算", []stepView{checkout, goodStep(), {Name: "說明", Run: "echo actions/create-github-app-token@v3"}}, ""},
		{"client-id 的運算式有多餘的空白與換行", []stepView{withInput("client-id", "${{  vars.AUTOFIX_APP_CLIENT_ID\n  }}")}, ""},
		{"repositories 的運算式有多餘的空白", []stepView{withInput("repositories", "${{   github.event.repository.name   }}")}, ""},
		{"輸入名稱的大小寫不同 (GitHub 不分大小寫)", []stepView{modified(func(step *stepView) {
			step.With = map[string]string{"CLIENT-ID": appTokenClientIDExpression, "Private-Key": appTokenPrivateKeyExpression, "PERMISSION-CONTENTS": "write", "Repositories": appTokenRepositoriesExpression}
		})}, ""},

		{"沒有任何步驟", nil, wantMissing},
		{"只有其他 action", []stepView{checkout}, wantMissing},
		{"run 裡提到名稱不算", []stepView{{Name: "說明", Run: "echo actions/create-github-app-token@v3"}}, wantMissing},
		{"名稱只是前綴相同的 action 不算", []stepView{{Name: "Other", Uses: "actions/create-github-app-token-extra@" + sha, With: goodInputs()}}, wantMissing},
		{"兩個步驟", []stepView{goodStep(), goodStep()}, wantMultiple},
		{"兩個步驟，第二個換大小寫並多要求 workflows 權限", []stepView{goodStep(), {Name: "Create second token", Uses: "Actions/Create-GitHub-App-Token@" + sha, With: map[string]string{"client-id": appTokenClientIDExpression, "private-key": appTokenPrivateKeyExpression, "permission-workflows": "write"}}}, wantMultiple},

		{"action 名稱的大小寫不同", []stepView{modified(func(step *stepView) { step.Uses = "Actions/Create-GitHub-App-Token@" + sha })}, wantName},
		{"action 多接了子目錄", []stepView{modified(func(step *stepView) { step.Uses = "actions/create-github-app-token/sub@" + sha })}, wantName},
		{"以 tag 固定", []stepView{modified(func(step *stepView) { step.Uses = appTokenActionPrefix + "v3" })}, `版本寫成 "v3"`},
		{"以分支固定", []stepView{modified(func(step *stepView) { step.Uses = appTokenActionPrefix + "main" })}, `版本寫成 "main"`},
		{"沒有寫版本", []stepView{modified(func(step *stepView) { step.Uses = "actions/create-github-app-token" })}, "沒有寫版本"},
		{"SHA 只有 39 碼", []stepView{modified(func(step *stepView) { step.Uses = appTokenActionPrefix + sha[:39] })}, wantSHA},
		{"SHA 是大寫", []stepView{modified(func(step *stepView) { step.Uses = appTokenActionPrefix + strings.ToUpper(sha) })}, wantSHA},
		{"SHA 後面還有別的內容", []stepView{modified(func(step *stepView) { step.Uses = appTokenActionPrefix + sha + "@v3" })}, wantSHA},

		{"沒有 id", []stepView{modified(func(step *stepView) { step.ID = "" })}, "沒有 id"},
		{"設了 env", []stepView{modified(func(step *stepView) { step.Env = map[string]string{"INPUT_PERMISSION-WORKFLOWS": "write"} })}, "設了 env"},
		{"沒有 with", []stepView{modified(func(step *stepView) { step.With = nil })}, "沒有設 client-id"},

		{"缺 permission-contents", []stepView{withoutInput("permission-contents")}, "沒有設 permission-contents"},
		{"permission-contents 是 read", []stepView{withInput("permission-contents", "read")}, "permission-contents 必須是 write"},
		{"permission-contents 寫成 Write", []stepView{withInput("permission-contents", "Write")}, "permission-contents 必須是 write"},
		{"permission-contents 是運算式", []stepView{withInput("permission-contents", "${{ inputs.level }}")}, "permission-contents 必須是 write"},
		{"多要求 workflows 權限", []stepView{withInput("permission-workflows", "write")}, "設了 permission-workflows"},
		{"多要求的權限用大寫的輸入名稱", []stepView{withInput("PERMISSION-WORKFLOWS", "write")}, "設了 permission-workflows"},
		{"多要求的權限是 read 也不行", []stepView{withInput("permission-pull-requests", "read")}, "設了 permission-pull-requests"},
		{"只要求別的權限，缺 permission-contents", []stepView{modified(func(step *stepView) {
			delete(step.With, "permission-contents")
			step.With["permission-issues"] = "write"
		})}, "沒有設 permission-contents"},

		{"client-id 改讀 secret", []stepView{withInput("client-id", "${{ secrets.AUTOFIX_APP_CLIENT_ID }}")}, "client-id 必須是"},
		{"client-id 改讀別的變數", []stepView{withInput("client-id", "${{ vars.CLIENT_ID }}")}, "client-id 必須是"},
		{"client-id 的大括號裡沒有空白", []stepView{withInput("client-id", "${{vars.AUTOFIX_APP_CLIENT_ID}}")}, "client-id 必須是"},
		{"client-id 寫死", []stepView{withInput("client-id", "Iv1.0123456789abcdef")}, "client-id 必須是"},
		{"沒有 client-id", []stepView{withoutInput("client-id")}, "沒有設 client-id"},
		{"設了 app-id", []stepView{withInput("app-id", "${{ vars.AUTOFIX_APP_ID }}")}, "設了 app-id"},
		{"只設 app-id，沒有 client-id", []stepView{modified(func(step *stepView) {
			delete(step.With, "client-id")
			step.With["app-id"] = "12345"
		})}, "沒有設 client-id"},

		{"private-key 讀別的 secret", []stepView{withInput("private-key", "${{ secrets.OTHER_PRIVATE_KEY }}")}, "private-key 必須是"},
		{"private-key 寫死", []stepView{withInput("private-key", "-----BEGIN RSA PRIVATE KEY-----")}, "private-key 必須是"},
		{"沒有 private-key", []stepView{withoutInput("private-key")}, "沒有設 private-key"},

		{"沒有限制 repositories", []stepView{withoutInput("repositories")}, "沒有設 repositories"},
		{"repositories 列了多個 repo", []stepView{withInput("repositories", appTokenRepositoriesExpression+",other-repo")}, "repositories 必須是"},
		{"repositories 寫死別的 repo", []stepView{withInput("repositories", "other-repo")}, "repositories 必須是"},

		{"設了 owner: 別的帳號", []stepView{withInput("owner", "other-account")}, "設了 owner"},
		{"owner 用大寫的輸入名稱", []stepView{withInput("OWNER", "other-account")}, "設了 owner"},
		{"owner 是目前 repo 的擁有者也不行", []stepView{withInput("owner", "${{ github.repository_owner }}")}, "設了 owner"},

		{"設了 skip-token-revoke: true", []stepView{withInput("skip-token-revoke", "true")}, "設了 skip-token-revoke"},
		{"設了 skip-token-revoke: false 也不行", []stepView{withInput("skip-token-revoke", "false")}, "設了 skip-token-revoke"},
		{"skip-token-revoke 用大寫的輸入名稱", []stepView{withInput("SKIP-TOKEN-REVOKE", "true")}, "設了 skip-token-revoke"},

		{"設了 github-api-url", []stepView{withInput("github-api-url", "https://example.invalid/api/v3")}, `未預期的輸入 "github-api-url"`},
		{"同一個輸入以不同大小寫寫了兩次", []stepView{withInput("Client-ID", appTokenClientIDExpression)}, "輸入名稱不分大小寫"},
	}
	for _, c := range cases {
		expectProblem(t, c.name, appTokenStepProblems(c.steps), c.wantProblem)
	}

	// 設了 owner 時，必須剛好回報一個問題 (專屬的說明)，不能再多報一個「未預期的輸入」；訊息要看得出是 owner 不被允許，並帶出設定的值
	for _, name := range []string{"owner", "OWNER"} {
		problems := appTokenStepProblems([]stepView{withInput(name, "other-account")})
		if len(problems) != 1 || !strings.Contains(problems[0], "設了 owner") || !strings.Contains(problems[0], `"other-account"`) || !strings.Contains(problems[0], "別的帳號底下的同名 repo") {
			t.Errorf("輸入名稱寫成 %s 時必須剛好一個問題，說明設了 owner、值是 other-account，並指出 token 會涵蓋別的帳號底下的同名 repo，實際是 %q", name, problems)
		}
	}

	// 多個毛病同時出現時，每一個都要回報，而且不多報：tag、沒有 id、設了 skip-token-revoke、多要求 workflows 權限
	broken := modified(func(step *stepView) {
		step.Uses = appTokenActionPrefix + "v3"
		step.ID = ""
		step.With["skip-token-revoke"] = "true"
		step.With["permission-workflows"] = "write"
	})
	problems := appTokenStepProblems([]stepView{broken})
	for _, want := range []string{`版本寫成 "v3"`, "沒有 id", "設了 skip-token-revoke", "設了 permission-workflows"} {
		expectProblem(t, "多個毛病同時出現時也要回報："+want, problems, want)
	}
	if len(problems) != 4 {
		t.Errorf("四個毛病必須剛好回報四個問題，實際是 %q", problems)
	}

	// 兩個以上的步驟時，訊息要列出每一個步驟的位置，才看得出該刪哪一個
	problems = appTokenStepProblems([]stepView{goodStep(), checkout, goodStep()})
	if len(problems) != 1 || !strings.Contains(problems[0], "第 1 個步驟") || !strings.Contains(problems[0], "第 3 個步驟") {
		t.Errorf("兩個 App token 步驟時必須剛好一個問題，並列出第 1 與第 3 個步驟，實際是 %q", problems)
	}

	// 失敗訊息不能印出 6 位以上的連續數字，也不能印出 private-key 寫死的內容 (私鑰不能被印進公開的 log)
	digits := strings.Repeat("7", 12)
	// keyMarker 是寫死在 private-key 的假私鑰開頭，失敗訊息裡不能出現它。
	const keyMarker = "-----BEGIN RSA PRIVATE KEY-----"
	leaky := goodStep()
	leaky.Name = "Create App token " + digits
	leaky.Uses = appTokenActionPrefix + "v" + digits
	leaky.Env = map[string]string{"ENV_" + digits: "x"}
	leaky.With = map[string]string{"client-id": digits, "private-key": keyMarker + digits, "permission-contents": digits, "permission-" + digits: "write", "repositories": digits, "owner": digits, "skip-token-revoke": digits, "app-id": digits, "extra-" + digits: "x"}
	problems = appTokenStepProblems([]stepView{leaky})
	if len(problems) == 0 {
		t.Fatal("故意放進 6 位以上連續數字與寫死私鑰的步驟必須產生問題，否則遮蔽的檢查沒有做")
	}
	for _, problem := range problems {
		if strings.Contains(problem, digits) {
			t.Errorf("失敗訊息不能印出 6 位以上的連續數字：%s", problem)
		}
		if strings.Contains(problem, keyMarker) {
			t.Errorf("失敗訊息不能印出 private-key 寫死的內容：%s", problem)
		}
	}
}

// TestFindAppTokenStep 確認取得 App token 步驟的函式：剛好一個時回傳它 (含它在清單裡的位置與 id)，
// 換大小寫的寫法也找得到 (不能躲過計算)；沒有，或有兩個以上時回傳 false，不去猜是哪一個。
func TestFindAppTokenStep(t *testing.T) {
	// sha 是測試用的 40 碼 commit SHA。
	const sha = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	if len(sha) != 40 {
		t.Fatalf("測試用的 commit SHA 必須是 40 碼，實際是 %d 碼", len(sha))
	}
	checkout := stepView{Index: 0, Name: "Checkout code", Uses: "actions/checkout@v6"}
	token := stepView{Index: 1, Name: "Create App token", ID: "app_token", Uses: appTokenActionPrefix + sha}
	other := stepView{Index: 2, Name: "說明", Run: "echo actions/create-github-app-token@v3"}

	found, ok := findAppTokenStep([]stepView{checkout, token, other})
	if !ok || found.ID != "app_token" || found.Index != 1 {
		t.Errorf("剛好一個 App token 步驟時必須回傳它 (位置 1、id app_token)，實際是 %+v (找到：%v)", found, ok)
	}

	renamed := token
	renamed.Uses = "Actions/Create-GitHub-App-Token@" + sha
	if found, ok := findAppTokenStep([]stepView{checkout, renamed}); !ok || found.ID != "app_token" {
		t.Errorf("大小寫不同的寫法也必須找得到，實際是 %+v (找到：%v)", found, ok)
	}

	second := token
	second.Index = 3
	second.ID = "second_token"
	cases := []struct {
		// name 是案例名稱，只用在失敗訊息。
		name string
		// steps 是 job 的步驟。
		steps []stepView
	}{
		{"沒有任何步驟", nil},
		{"只有其他步驟", []stepView{checkout, other}},
		{"有兩個 App token 步驟", []stepView{checkout, token, other, second}},
	}
	for _, c := range cases {
		if found, ok := findAppTokenStep(c.steps); ok {
			t.Errorf("案例「%s」：必須回傳 false，實際找到 %+v", c.name, found)
		}
	}
}

// TestIsCheckoutStep 確認判斷 checkout 步驟的函式：uses 指向 actions/checkout 才算，不分大小寫，
// 名稱後面接 @ (版本)、接 / (子目錄) 或什麼都沒接都算；名稱只是前綴相同的其他 action、本地 action、其他官方 action 與沒有 uses 的步驟都不算。
func TestIsCheckoutStep(t *testing.T) {
	cases := []struct {
		// name 是案例名稱，只用在失敗訊息。
		name string
		// uses 是步驟的 uses。
		uses string
		// want 是預期 isCheckoutStep 的結果。
		want bool
	}{
		{"以 tag 固定", "actions/checkout@v6", true},
		{"以 commit SHA 固定", "actions/checkout@" + strings.Repeat("c", 40), true},
		{"沒有寫版本", "actions/checkout", true},
		{"接了子目錄", "actions/checkout/sub@v6", true},
		{"名稱的大小寫不同", "Actions/Checkout@v6", true},
		{"名稱全部大寫，沒有寫版本", "ACTIONS/CHECKOUT", true},
		{"名稱只是前綴相同的其他 action", "actions/checkout-extra@v1", false},
		{"名稱後面直接接其他文字", "actions/checkoutx", false},
		{"本地 action", "./.github/actions/checkout", false},
		{"其他官方 action", "actions/create-github-app-token@v3", false},
		{"沒有 uses", "", false},
	}
	for _, c := range cases {
		if got := isCheckoutStep(stepView{Uses: c.uses}); got != c.want {
			t.Errorf("案例「%s」：uses 是 %q 時預期 %v，實際是 %v", c.name, c.uses, c.want, got)
		}
	}
	if isCheckoutStep(stepView{Name: "說明", Run: "echo actions/checkout@v6"}) {
		t.Error("run 裡提到 actions/checkout 的名稱不算 checkout 步驟")
	}
}

// TestAppTokenCheckoutProblems 確認「checkout 使用 App token」的規則：
// 有剛好一個有 id 的 App token 步驟，job 至少有一個 checkout (uses 不分大小寫)，而且每一個 checkout 都排在 App token 步驟之後，
// token 壓掉多餘空白之後等於 ${{ steps.<id>.outputs.token }}，沒有把 persist-credentials 設成 true 以外的值，也沒有設 ssh-key、github-server-url 或 env 才通過
// (運算式的多餘空白與換行、輸入名稱的大小寫、persist-credentials 寫成 True、uses 的大小寫不同都不影響)；
// 沒有 App token 步驟 (含有兩個以上)、App token 步驟沒有 id、沒有 checkout (含 run 裡提到名稱、名稱只是前綴相同的 action)、
// checkout 排在 App token 步驟之前、沒設 token、token 改用 GITHUB_TOKEN 或指向別的步驟或同一步驟的其他輸出或後面接備用值或寫死、
// 兩個 checkout 其中一個沒用 App token、uses 大小寫不同的 checkout 沒用 App token、persist-credentials 不是 true (含 false、空字串、0)、
// 設了 ssh-key、github-server-url 或 env、同一個輸入以不同大小寫寫兩次都不通過。
// 每個只有單一毛病的案例必須剛好回報一個問題。
func TestAppTokenCheckoutProblems(t *testing.T) {
	sha := strings.Repeat("c", 40)
	pinned := appTokenActionPrefix + sha
	wantToken := appTokenOutputExpression("app_token")
	githubToken := "${{ secrets.GITHUB_TOKEN }}"

	// appToken 是正確的 App token 步驟 (id 是 app_token)；規則只看它的位置、id 與 uses，不看它的 with
	appToken := stepView{Name: "Create App token", ID: "app_token", Uses: pinned}
	// noID 是沒有 id 的 App token 步驟
	noID := stepView{Name: "Create App token", Uses: pinned}
	// script 是一般的指令步驟，放在 App token 步驟與 checkout 之間或之後
	script := stepView{Name: "安裝與修正", Run: "uv sync --locked"}
	// mention 是 run 裡提到 checkout 名稱的步驟，它不是 checkout
	mention := stepView{Name: "說明", Run: "echo actions/checkout@v6"}
	// lookalike 是名稱只是前綴相同的其他 action，它不是 checkout
	lookalike := stepView{Name: "Other", Uses: "actions/checkout-extra@v1"}

	// goodInputs 回傳符合規定的 checkout with 輸入；每次呼叫都回傳新的 map，案例修改它時才不會影響別的案例
	goodInputs := func() map[string]string {
		return map[string]string{"ref": "${{ github.event.pull_request.head.ref }}", "token": wantToken}
	}
	// checkoutWith 回傳 with 是 inputs 的 checkout 步驟
	checkoutWith := func(inputs map[string]string) stepView {
		return stepView{Name: "Checkout code", Uses: "actions/checkout@v6", With: inputs}
	}
	// goodCheckout 回傳符合規定的 checkout 步驟，每次呼叫都回傳新的複本
	goodCheckout := func() stepView {
		return checkoutWith(goodInputs())
	}
	// withInput 回傳 with 多設 (或改設) 一個輸入的 checkout 步驟，讓案例只寫出和正確寫法不同的地方
	withInput := func(name, value string) stepView {
		inputs := goodInputs()
		inputs[name] = value
		return checkoutWith(inputs)
	}
	// withoutInput 回傳 with 拿掉一個輸入的 checkout 步驟
	withoutInput := func(name string) stepView {
		inputs := goodInputs()
		delete(inputs, name)
		return checkoutWith(inputs)
	}
	// numbered 依步驟在清單裡的順序填入 Index (從 0 開始)，和 jobSteps 解析 workflow 的結果一致，規則以 Index 比較步驟的先後
	numbered := func(steps ...stepView) []stepView {
		for position := range steps {
			steps[position].Index = position
		}
		return steps
	}

	// wantNoAppToken 是找不到剛好一個 App token 步驟時的問題
	const wantNoAppToken = "找不到剛好一個 actions/create-github-app-token 步驟"
	// wantNoID 是 App token 步驟沒有 id 時的問題
	const wantNoID = "但它沒有 id"
	// wantNoCheckout 是 job 裡沒有 checkout 步驟時的問題
	const wantNoCheckout = "沒有 actions/checkout 步驟"
	// wantOrder 是 checkout 排在 App token 步驟之前時的問題
	const wantOrder = "排在 App token 步驟之前"
	// wantNoToken 是 checkout 沒有設 token 時的問題
	const wantNoToken = "沒有設 token"
	// wantWrongToken 是 checkout 的 token 不是 App token 步驟的輸出時的問題
	const wantWrongToken = "必須把 token 設成"
	// wantPersist 是 persist-credentials 不是 true 時的問題
	const wantPersist = "persist-credentials"
	// wantSSHKey 是 checkout 設了 ssh-key 時的問題
	const wantSSHKey = "設了 ssh-key"
	// wantServerURL 是 checkout 設了 github-server-url 時的問題
	const wantServerURL = "設了 github-server-url"
	// wantEnv 是 checkout 設了 env 時的問題
	const wantEnv = "設了 env"
	// wantDuplicate 是同一個輸入以不同大小寫寫了兩次時的問題
	const wantDuplicate = "輸入名稱不分大小寫"

	cases := []stepProblemCase{
		{"正確：App token 步驟之後的 checkout 用它的輸出", numbered(appToken, goodCheckout(), script), ""},
		{"App token 步驟前面還有別的步驟", numbered(script, appToken, goodCheckout()), ""},
		{"token 的運算式有多餘的空白與換行", numbered(appToken, withInput("token", "${{  steps.app_token.outputs.token\n  }}")), ""},
		{"輸入名稱的大小寫不同 (GitHub 不分大小寫)", numbered(appToken, checkoutWith(map[string]string{"REF": "main", "Token": wantToken})), ""},
		{"persist-credentials 寫成 True (大小寫不影響)", numbered(appToken, withInput("persist-credentials", "True")), ""},
		{"兩個 checkout 都用 App token", numbered(appToken, goodCheckout(), script, goodCheckout()), ""},
		{"uses 的大小寫不同，也用 App token", numbered(appToken, stepView{Name: "Checkout code", Uses: "Actions/Checkout@v6", With: map[string]string{"token": wantToken}}), ""},
		{"另有名稱只是前綴相同的 action，它不算 checkout", numbered(appToken, goodCheckout(), lookalike), ""},

		{"沒有任何步驟", nil, wantNoAppToken},
		{"沒有 App token 步驟", numbered(goodCheckout()), wantNoAppToken},
		{"沒有 App token 步驟，checkout 也沒設 token，只回報找不到", numbered(withoutInput("token")), wantNoAppToken},
		{"有兩個 App token 步驟", numbered(appToken, goodCheckout(), appToken), wantNoAppToken},
		{"App token 步驟沒有 id", numbered(noID, goodCheckout()), wantNoID},
		{"App token 步驟沒有 id，checkout 也沒設 token，只回報沒有 id", numbered(noID, withoutInput("token")), wantNoID},

		{"沒有 checkout 步驟", numbered(appToken, script), wantNoCheckout},
		{"run 裡提到 checkout 不算", numbered(appToken, mention), wantNoCheckout},
		{"名稱只是前綴相同的 action 不算 checkout", numbered(appToken, lookalike), wantNoCheckout},

		{"App token 步驟排在 checkout 之後", numbered(goodCheckout(), appToken), wantOrder},
		{"兩個 checkout，只有第一個排在 App token 步驟之前", numbered(goodCheckout(), appToken, goodCheckout()), "第 1 個步驟 (Checkout code) 的 checkout 排在 App token 步驟之前"},

		{"checkout 沒有設 token", numbered(appToken, withoutInput("token")), wantNoToken},
		{"checkout 沒有 with", numbered(appToken, checkoutWith(nil)), wantNoToken},
		{"token 改用 secrets.GITHUB_TOKEN", numbered(appToken, withInput("token", githubToken)), wantWrongToken},
		{"token 改用 github.token", numbered(appToken, withInput("token", "${{ github.token }}")), wantWrongToken},
		{"token 指向別的步驟", numbered(appToken, withInput("token", "${{ steps.other_token.outputs.token }}")), wantWrongToken},
		{"token 指向同一步驟的其他輸出", numbered(appToken, withInput("token", "${{ steps.app_token.outputs.installation-id }}")), wantWrongToken},
		{"token 的大括號裡沒有空白", numbered(appToken, withInput("token", "${{steps.app_token.outputs.token}}")), wantWrongToken},
		{"token 後面接備用值", numbered(appToken, withInput("token", "${{ steps.app_token.outputs.token || secrets.GITHUB_TOKEN }}")), wantWrongToken},
		{"token 寫死", numbered(appToken, withInput("token", "ghp_0123456789abcdef")), wantWrongToken},
		{"token 是空字串", numbered(appToken, withInput("token", "")), wantWrongToken},
		{"兩個 checkout，第二個沒用 App token", numbered(appToken, goodCheckout(), script, withInput("token", githubToken)), "第 4 個步驟 (Checkout code) 的 checkout 必須把 token 設成"},

		{"uses 的大小寫不同，而且沒用 App token", numbered(appToken, stepView{Name: "Checkout code", Uses: "Actions/Checkout@v6", With: map[string]string{"token": githubToken}}), wantWrongToken},
		{"uses 全部大寫、沒有寫版本，而且沒設 token", numbered(appToken, stepView{Name: "Checkout code", Uses: "ACTIONS/CHECKOUT"}), wantNoToken},
		{"uses 接了子目錄，而且沒設 token", numbered(appToken, stepView{Name: "Checkout code", Uses: "actions/checkout/sub@v6"}), wantNoToken},

		{"persist-credentials: false", numbered(appToken, withInput("persist-credentials", "false")), wantPersist},
		{"persist-credentials: FALSE (大小寫不同)", numbered(appToken, withInput("persist-credentials", "FALSE")), wantPersist},
		{"persist-credentials 用大寫的輸入名稱", numbered(appToken, withInput("PERSIST-CREDENTIALS", "false")), wantPersist},
		{"persist-credentials 是空字串 (checkout 只認 true)", numbered(appToken, withInput("persist-credentials", "")), wantPersist},
		{"persist-credentials 是 0 (checkout 只認 true)", numbered(appToken, withInput("persist-credentials", "0")), wantPersist},

		{"設了 ssh-key", numbered(appToken, withInput("ssh-key", "${{ secrets.DEPLOY_KEY }}")), wantSSHKey},
		{"ssh-key 用大寫的輸入名稱", numbered(appToken, withInput("SSH-KEY", "x")), wantSSHKey},
		{"設了 github-server-url", numbered(appToken, withInput("github-server-url", "https://example.invalid")), wantServerURL},
		{"設了 env", numbered(appToken, stepView{Name: "Checkout code", Uses: "actions/checkout@v6", With: goodInputs(), Env: map[string]string{"INPUT_SSH-KEY": "x"}}), wantEnv},
		{"token 以不同的大小寫寫了兩次，其中一個是 App token", numbered(appToken, checkoutWith(map[string]string{"TOKEN": wantToken, "token": githubToken})), wantDuplicate},
	}
	for _, c := range cases {
		problems := appTokenCheckoutProblems(c.steps)
		expectProblem(t, c.name, problems, c.wantProblem)
		if c.wantProblem != "" && len(problems) != 1 {
			t.Errorf("案例「%s」：這個案例只有一個毛病，必須剛好回報一個問題，實際是 %q", c.name, problems)
		}
	}

	// 多個毛病同時出現時，每一個都要回報，而且不多報：
	// 排在 App token 步驟之前、沒設 token、persist-credentials 是 false、設了 ssh-key、設了 github-server-url、設了 env
	broken := stepView{
		Name: "Checkout code",
		Uses: "actions/checkout@v6",
		With: map[string]string{"persist-credentials": "false", "ssh-key": "x", "github-server-url": "https://example.invalid"},
		Env:  map[string]string{"A": "b"},
	}
	problems := appTokenCheckoutProblems(numbered(broken, appToken))
	for _, want := range []string{wantOrder, wantNoToken, wantPersist, wantSSHKey, wantServerURL, wantEnv} {
		expectProblem(t, "多個毛病同時出現時也要回報："+want, problems, want)
	}
	if len(problems) != 6 {
		t.Errorf("六個毛病必須剛好回報六個問題，實際是 %q", problems)
	}

	// checkout 排在 App token 步驟之前時，訊息要同時指出 checkout 與 App token 步驟的位置，才看得出該調整哪一個
	problems = appTokenCheckoutProblems(numbered(goodCheckout(), appToken))
	if len(problems) != 1 || !strings.Contains(problems[0], "第 1 個步驟") || !strings.Contains(problems[0], "App token 步驟是第 2 個步驟") {
		t.Errorf("checkout 排在 App token 步驟之前時必須剛好一個問題，並指出 checkout 是第 1 個步驟、App token 步驟是第 2 個步驟，實際是 %q", problems)
	}

	// 失敗訊息不能印出 6 位以上的連續數字，也不能印出 token 與 ssh-key 寫死的內容 (可能是憑證本身，不能被印進公開的 log)
	digits := strings.Repeat("7", 12)
	// keyMarker 是寫死在 ssh-key 的假私鑰開頭，失敗訊息裡不能出現它。
	const keyMarker = "-----BEGIN OPENSSH PRIVATE KEY-----"
	// tokenMarker 是寫死在 token 的假 token，失敗訊息裡不能出現它。
	const tokenMarker = "ghp_hardcoded_token_marker"
	leakyToken := stepView{Name: "Create App token " + digits, ID: "app_" + digits, Uses: pinned}
	leaky := stepView{
		Name: "Checkout " + digits,
		Uses: "actions/checkout@v6",
		With: map[string]string{"token": tokenMarker + digits, "persist-credentials": digits, "ssh-key": keyMarker + digits, "github-server-url": "https://" + digits + ".example.invalid", "Extra-" + digits: "x", "extra-" + digits: "y"},
		Env:  map[string]string{"ENV_" + digits: "x"},
	}
	problems = appTokenCheckoutProblems(numbered(leaky, leakyToken))
	if len(problems) == 0 {
		t.Fatal("故意放進 6 位以上連續數字與寫死 token、ssh-key 的步驟必須產生問題，否則遮蔽的檢查沒有做")
	}
	for _, problem := range problems {
		if strings.Contains(problem, digits) {
			t.Errorf("失敗訊息不能印出 6 位以上的連續數字：%s", problem)
		}
		if strings.Contains(problem, keyMarker) {
			t.Errorf("失敗訊息不能印出 ssh-key 寫死的內容：%s", problem)
		}
		if strings.Contains(problem, tokenMarker) {
			t.Errorf("失敗訊息不能印出 token 寫死的內容：%s", problem)
		}
	}
}
