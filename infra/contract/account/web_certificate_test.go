package account

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// webCertificateStack 是憑證 stack 的名稱，也是它的參數檔檔名 (不含副檔名)。
const webCertificateStack = "prod-web-certificate"

// certificateArnPattern 找出真正的 ACM 憑證 ARN：帳號欄位是 12 位數字，結尾是憑證的 UUID。
var certificateArnPattern = regexp.MustCompile(`arn:aws[a-z-]*:acm:[a-z0-9-]*:[0-9]{12}:certificate/[0-9a-f-]{36}`)

// requireNoWorkflowMentions 確認 .github/workflows 底下沒有任何檔案提到這些文字 (stack 名稱、模板或參數檔的路徑)：
// 沒有提到，就不可能由 CD 部署。一個 workflow 都沒讀到時讓測試失敗，避免檢查空轉。
func requireNoWorkflowMentions(t *testing.T, words ...string) {
	t.Helper()
	directory, err := contract.RepoPath(".github/workflows")
	if err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(directory, "*.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal(".github/workflows 底下沒有任何 workflow，檢查會空轉")
	}
	for _, file := range files {
		content, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, word := range words {
			if strings.Contains(string(content), word) {
				t.Errorf("%s 提到了 %s：它只能由本機部署，不能由 workflow 部署", filepath.Base(file), word)
			}
		}
	}
}

// spectra-scenario: infrastructure-environments / 憑證模板與 CD 分開
//
// TestWebCertificateIsWildcardWithDNSValidation 確認憑證模板只有一張憑證：網域是 *.leoho.app、以 DNS 驗證，
// 沒有其他網域，刪除政策符合分類表，輸出憑證 ARN 但不 export。
func TestWebCertificateIsWildcardWithDNSValidation(t *testing.T) {
	view, err := contract.LoadEnvironmentView(WebCertificateTemplate, webCertificateStack, nil)
	if err != nil {
		t.Fatal(err)
	}
	if names := slices.Collect(maps.Keys(view.Template.Resources)); len(names) != 1 {
		t.Fatalf("憑證模板應該只有一個資源，實際是 %q", names)
	}
	resource := view.Template.Resources["WebCertificate"]
	if resource.Type != "AWS::CertificateManager::Certificate" {
		t.Fatalf("WebCertificate 的類型應為 AWS::CertificateManager::Certificate，實際是 %q", resource.Type)
	}
	properties, err := view.Properties("WebCertificate")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"DomainName": "*.leoho.app", "ValidationMethod": "DNS"}
	if !maps.Equal(properties, want) {
		t.Errorf("憑證的屬性應為 %v，實際是 %v", want, properties)
	}
	for _, problem := range contract.CheckDeletionPolicies(view.Template) {
		t.Error(problem)
	}
	output, found := view.Template.Outputs["CertificateArn"]
	if !found || len(view.Template.Outputs) != 1 {
		t.Fatalf("憑證模板應該只輸出 CertificateArn，實際有 %d 個輸出", len(view.Template.Outputs))
	}
	if output.ExportName != nil {
		t.Error("CertificateArn 不應該 export：使用它的 stack 在另一個區域，匯入不到")
	}
}

// spectra-scenario: infrastructure-environments / 憑證模板與 CD 分開
//
// TestWebCertificateIsNotDeployedByWorkflows 確認沒有任何 workflow 提到憑證 stack 或它的模板。
func TestWebCertificateIsNotDeployedByWorkflows(t *testing.T) {
	requireNoWorkflowMentions(t, webCertificateStack, filepath.Base(WebCertificateTemplate))
}

// spectra-scenario: infrastructure-environments / 憑證模板與 CD 分開
//
// TestNoCertificateArnInRepository 確認 repo 的檔案 (已提交與尚未提交的都算，不含被 .gitignore 忽略的) 沒有真正的憑證 ARN，它含帳號 ID；
// 失敗訊息只寫檔案，不寫出 ARN。
func TestNoCertificateArnInRepository(t *testing.T) {
	root, err := contract.RepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	listed, err := exec.Command("git", "-C", root, "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
	if err != nil {
		t.Fatalf("以 git 列出 repo 的檔案失敗：%v", err)
	}
	scanned := 0
	for _, name := range strings.Split(strings.TrimRight(string(listed), "\x00"), "\x00") {
		path := filepath.Join(root, filepath.FromSlash(name))
		// 已刪除但還沒提交的檔案，以及指向資料夾的符號連結，沒有內容可以檢查
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
			continue
		}
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		scanned++
		if certificateArnPattern.Match(content) {
			t.Errorf("%s 含有憑證 ARN：它含帳號 ID，只能存在 stack 上", name)
		}
	}
	if scanned == 0 {
		t.Fatal("沒有掃描到任何檔案，檢查會空轉")
	}
}
