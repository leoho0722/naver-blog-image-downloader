//go:build unix

package workflows

import (
	"os"
	"os/exec"
	"slices"
	"testing"
)

// 這個檔案的測試會真的執行 web-cd.yml version job 的 Cross-check web version with Node.js 步驟的 run 腳本，
// 確認 package.json 頂層的 version 重複、sed 與 Node.js 讀到的值不同、版號結尾有換行時都會失敗。
// 做法和 version_cross_check_behavior_test.go 相同：先以版號步驟真正的 read_version 讀出 sed 的版號，再交給這個步驟；
// 需要 bash、python3 與 node：本機找不到時略過，在 CI (環境變數 CI 有值) 找不到時讓測試失敗。

// webCrossCheckCase 是一份 package.json 的內容與預期結果。
type webCrossCheckCase struct {
	// name 是子測試名稱，說明 version 是哪一種寫法。
	name string
	// packageJSON 是 apps/web/package.json 的內容。
	packageJSON string
	// wantSedVersion 是版號步驟的 read_version 必須讀到的版號。
	wantSedVersion string
	// wantPass 表示步驟預期通過；false 表示預期以 ::error:: 失敗。
	wantPass bool
	// wantMessageValues 是預期失敗時，錯誤訊息裡除了檔名之外還必須寫出的值；通過時沒有。
	wantMessageValues []string
}

// webCrossCheckCases 是步驟的案例：spec 範例表「Reading the web version」裡這個步驟判斷的三列，加上延伸案例 (其他列由版號步驟的測試涵蓋，見 deploy_component_test.go)。
var webCrossCheckCases = []webCrossCheckCase{
	{"same_version", "{\n  \"name\": \"web\",\n  \"version\": \"1.8.2\"\n}\n", "1.8.2", true, nil},
	{"nested_version_is_not_counted", "{\n  \"version\": \"1.8.2\",\n  \"engines\": {\n    \"version\": \"9.9.9\"\n  }\n}\n", "1.8.2", true, nil},
	{"different_versions", "{\n  \"version\": \"1.8.2\",\n  \"version\":\"9.9.9\"\n}\n", "1.8.2", false, []string{"2 個"}},
	{"duplicate_before_the_readable_one", "{\n  \"version\":\"9.9.9\",\n  \"version\": \"1.8.2\"\n}\n", "1.8.2", false, []string{"2 個"}},
	{"duplicate_with_an_escaped_name", "{\n  \"\\u0076ersion\": \"9.9.9\",\n  \"version\": \"1.8.2\"\n}\n", "1.8.2", false, []string{"2 個"}},
	{"readable_version_only_in_a_nested_object", "{\n\"version\": \"9.9.9\",\n\"nested\": {\n  \"version\": \"1.8.2\"\n}\n}\n", "1.8.2", false, []string{"「1.8.2」", "「9.9.9」"}},
	{"version_ends_with_a_line_break", "{\n\"version\": \"1.8.2\\n\",\n\"nested\": {\n  \"version\": \"1.8.2\"\n}\n}\n", "1.8.2", false, []string{"「1.8.2」", "「1.8.2?」"}},
	{"not_json", "{\n  \"version\": \"1.8.2\",\n}\n", "1.8.2", false, nil},
}

// requireWebCrossCheckTools 確認測試機有 python3 與 node；缺少時在 CI 讓測試失敗，在本機略過並寫出缺了哪一個。
func requireWebCrossCheckTools(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"python3", "node"} {
		if _, err := exec.LookPath(tool); err != nil {
			if os.Getenv("CI") != "" {
				t.Fatalf("CI 上的測試機必須有 %s (ubuntu-latest 內建)：%v", tool, err)
			}
			t.Skipf("找不到 %s，無法執行 %s 步驟的腳本，略過這個行為測試", tool, webCDCrossCheckStepName)
		}
	}
}

// spectra-scenario: delivery-pipelines / Refuse a web version that cannot be read consistently
// spectra-scenario: delivery-pipelines / Refuse a web version that cannot be read consistently / Reading the web version
// TestWebCDCrossCheckRejectsInconsistentVersion 實際執行 Cross-check web version with Node.js 步驟：
// 頂層剛好一個 version、而且 sed 與 Node.js 讀到的值相同才通過；重複、值不同、結尾有換行、不是合法的 JSON 都以一行 ::error:: 失敗並寫出檔名。
func TestWebCDCrossCheckRejectsInconsistentVersion(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("找不到 bash，無法執行 workflow 步驟的腳本，略過這個行為測試：%v", err)
	}
	requireWebCrossCheckTools(t)

	_, steps := loadWebCD(t)
	step := mustStepByName(t, steps[webCDVersionJob], webCDVersionJob, webCDCrossCheckStepName)
	readVersion, found := readVersionDefinition(mustStepByName(t, steps[webCDVersionJob], webCDVersionJob, webCDExtractStepName).Run)
	if !found {
		t.Fatalf("version job 的版號步驟找不到 read_version 函式的定義，無法確認 sed 讀到什麼")
	}
	for _, c := range webCrossCheckCases {
		t.Run(c.name, func(t *testing.T) {
			files := map[string]string{webCDVersionFile: c.packageJSON}
			read := runCrossCheck(t, bash, crossCheckRun{
				script: readVersion + crossCheckReadVersionScript,
				env:    map[string]string{"VERSION_FILE": webCDVersionFile, "VERSION_FORMAT": "package-json"},
				files:  files,
			})
			if read.result.ExitCode != 0 || !slices.Equal(read.result.Stdout, []string{c.wantSedVersion}) {
				t.Fatalf("版號步驟的 read_version 必須剛好讀到一行 %s，實際：%v", c.wantSedVersion, read.result)
			}
			outcome := runCrossCheckStep(t, bash, step, map[string]string{"SED_VERSION": c.wantSedVersion}, files, false)
			if c.wantPass {
				requireCrossCheckPasses(t, outcome.result)
				return
			}
			requireCrossCheckFails(t, outcome.result, slices.Concat([]string{webCDVersionFile}, c.wantMessageValues)...)
		})
	}
}
