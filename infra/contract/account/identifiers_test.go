package account

import (
        "os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// accountIDPattern 找出單獨的 12 位數數字 (前後不是數字)：AWS 帳號 ID 就是 12 位數，ECR 網址的開頭也是它。
var accountIDPattern = regexp.MustCompile(`(?:^|[^0-9])[0-9]{12}(?:[^0-9]|$)`)

// accountArnPattern 找出帳號欄位是 12 位數數字的 ARN，也就是「含帳號 ID 的 ARN」。
var accountArnPattern = regexp.MustCompile(`arn:\S*:[0-9]{12}(?:[^0-9]|$)`)

// findAccountIdentifiers 回傳一行文字裡找到的帳號識別值種類 (只回傳種類，不回傳值本身，避免失敗訊息洩漏帳號 ID)。
func findAccountIdentifiers(line string) []string {
	var problems []string
	if accountIDPattern.MatchString(line) {
		problems = append(problems, "12 位數數字")
	}
	if accountArnPattern.MatchString(line) {
		problems = append(problems, "含帳號 ID 的 ARN")
	}
	return problems
}

// platformTemplateSample 是平台發版線目錄 infra/platform 底下的一份模板 (API Gateway)，
// 帳號識別值的掃描用它確認掃描範圍有涵蓋 infra/platform 子目錄。
const platformTemplateSample = "infra/platform/api-gateway.yaml"

// scannedFiles 列出目前要掃描的檔案：infra 根目錄與平台發版線目錄 infra/platform 底下所有的 .yaml 與 .yml 模板，
// 以及 infra/params 底下所有的 .json 參數檔。
// 用檔案清單而不是寫死四份模板，所以任務還沒全部完成時也能掃描當下存在的檔案，之後新增的模板與參數檔會自動納入。
// 不用遞迴掃描整個 infra：infra/contract/testdata 放的是檢查工具自己的測試樣本，不是部署用的模板。
func scannedFiles(t *testing.T) []string {
	t.Helper()
	root, err := contract.RepoRoot()
	if err != nil {
		t.Fatalf("找不到 repo 根目錄：%v", err)
	}
	var files []string
	for _, pattern := range []string{"infra/*.yaml", "infra/*.yml", "infra/platform/*.yaml", "infra/platform/*.yml", "infra/params/*.json"} {
		matches, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(pattern)))
		if err != nil {
			t.Fatalf("列出檔案 %s 失敗：%v", pattern, err)
		}
		files = append(files, matches...)
	}
	slices.Sort(files)
	return files
}

// spectra-scenario: infrastructure-environments / Keep account identifiers out of the templates
//
// TestNoAccountIdentifiersInTemplatesAndParameterFiles 掃描 infra 底下當下所有的模板與參數檔，
// 確認沒有 12 位數的帳號 ID，也沒有含帳號 ID 的 ARN；帳號只能經由 ${AWS::AccountId} 取得。
// 失敗訊息只指出檔案與行號，不印出找到的內容。
func TestNoAccountIdentifiersInTemplatesAndParameterFiles(t *testing.T) {
	root, err := contract.RepoRoot()
	if err != nil {
		t.Fatalf("找不到 repo 根目錄：%v", err)
	}
	files := scannedFiles(t)

	templatePath, err := contract.RepoPath(AccountBootstrapTemplate)
	if err != nil {
		t.Fatalf("找不到帳戶基礎模板的路徑：%v", err)
	}
	parameterPath, err := contract.RepoPath(accountParameterFile)
	if err != nil {
		t.Fatalf("找不到帳戶基礎參數檔的路徑：%v", err)
	}
	for _, required := range []string{templatePath, parameterPath} {
		if !slices.Contains(files, required) {
			t.Errorf("掃描清單沒有包含 %s，這項檢查沒有涵蓋到帳戶基礎模板與參數檔", required)
		}
	}
	// 平台發版線的模板放在 infra/platform 子目錄，確認掃描範圍沒有漏掉它
	platformTemplatePath, err := contract.RepoPath(platformTemplateSample)
	if err != nil {
		t.Fatalf("找不到平台模板的路徑：%v", err)
	}
	if !slices.Contains(files, platformTemplatePath) {
		t.Errorf("掃描清單沒有包含 %s，這項檢查沒有涵蓋到 infra/platform 底下的平台模板", platformTemplateSample)
	}

	for _, file := range files {
		relative, err := filepath.Rel(root, file)
		if err != nil {
			relative = file
		}
		data, err := os.ReadFile(file)
		if err != nil {
			t.Errorf("讀取 %s 失敗：%v", relative, err)
			continue
		}
		for index, line := range strings.Split(string(data), "\n") {
			for _, problem := range findAccountIdentifiers(line) {
				t.Errorf("%s 第 %d 行含有%s：請改用 ${AWS::AccountId} 組成，不要把帳號 ID 寫進 repo", relative, index+1, problem)
			}
		}
	}
}

// TestAccountIdentifierDetectorFindsKnownPatterns 確認偵測函式本身有效：
// 12 位數數字、含帳號 ID 的 ARN 與 ECR 網址都抓得到，用 ${AWS::AccountId} 組成的 ARN、11 位或 13 位的數字與正規表示式文字不會誤報。
// 測試用的數字以 strings.Repeat 組出，不是任何真實帳號。
func TestAccountIdentifierDetectorFindsKnownPatterns(t *testing.T) {
	digits := strings.Repeat("3", 12)
	cases := []struct {
		// name 是案例的說明，同時當作子測試名稱。
		name string
		// line 是要掃描的一行文字。
		line string
		// want 是預期找到的識別值種類。
		want []string
	}{
		{name: "單獨的 12 位數數字", line: "AccountId: " + digits, want: []string{"12 位數數字"}},
		{name: "含帳號 ID 的 ARN", line: "arn:aws:iam::" + digits + ":role/x", want: []string{"12 位數數字", "含帳號 ID 的 ARN"}},
		{name: "partition 用虛擬參數但帳號寫死的 ARN", line: "arn:${AWS::Partition}:iam::" + digits + ":role/x", want: []string{"12 位數數字", "含帳號 ID 的 ARN"}},
		{name: "ECR 網址", line: digits + ".dkr.ecr.ap-northeast-1.amazonaws.com/repo", want: []string{"12 位數數字"}},
		{name: "以連字號接在後面", line: "id=" + digits + "-suffix", want: []string{"12 位數數字"}},
		{name: "用虛擬參數組成的 ARN", line: "arn:${AWS::Partition}:iam::${AWS::AccountId}:role/x", want: nil},
		{name: "11 位數數字", line: "n=" + strings.Repeat("3", 11), want: nil},
		{name: "13 位數數字", line: "n=" + strings.Repeat("3", 13), want: nil},
		{name: "正規表示式文字", line: `AllowedPattern: '^[0-9]{12}\.dkr'`, want: nil},
		{name: "含英文字母的十六進位文字", line: "id: 2ad32963a3e8", want: nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := findAccountIdentifiers(c.line)
			if !slices.Equal(got, c.want) {
				t.Errorf("預期找到 %v，實際找到 %v", c.want, got)
			}
		})
	}
}
