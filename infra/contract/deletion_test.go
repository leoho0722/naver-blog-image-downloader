package contract

import (
	"strings"
	"testing"
)

// TestDeletionClassificationTable 確認分類表本身：持有資料的資源類型與附屬資源類型各自歸對類別，
// 其中 AWS::Lambda::Url (只出現在匯入的過渡版本) 與 AWS::Lambda::EventInvokeConfig (函式的非同步呼叫設定) 要列為預設刪除行為，未知的類型查不到。
// photo-resources、photo-storage、API Gateway、AI 解析器、網站主機、憑證與網站部署權限模板共用這一張分類表，所以只在根套件測一次。
func TestDeletionClassificationTable(t *testing.T) {
	keepData := []string{
		"AWS::S3::Bucket",
		"AWS::ApiGatewayV2::Api",
		"AWS::ApiGatewayV2::Stage",
		"AWS::Lambda::Function",
		"AWS::IAM::Role",
		"AWS::IAM::ManagedPolicy",
		"AWS::Logs::LogGroup",
		"AWS::ECR::Repository",
		"AWS::S3::BucketPolicy",
		"AWS::CloudFront::Distribution",
		"AWS::CloudFront::OriginAccessControl",
		"AWS::CloudFront::Function",
		"AWS::CertificateManager::Certificate",
	}
	defaultDelete := []string{
		"AWS::ApiGatewayV2::Route",
		"AWS::ApiGatewayV2::Integration",
		"AWS::Lambda::Permission",
		"AWS::Lambda::EventInvokeConfig",
		"AWS::Lambda::Url",
	}

	for _, resourceType := range keepData {
		if class, classified := deletionClassOf(resourceType); !classified || class != deletionKeepData {
			t.Errorf("資源類型 %s 應該歸在「持有資料或對外識別」(RetainExceptOnCreate) 這一類", resourceType)
		}
	}
	for _, resourceType := range defaultDelete {
		if class, classified := deletionClassOf(resourceType); !classified || class != deletionDefault {
			t.Errorf("資源類型 %s 應該歸在「預設刪除行為」這一類", resourceType)
		}
	}
	if _, classified := deletionClassOf("AWS::Unknown::Thing"); classified {
		t.Error("分類表不應該認得未知的資源類型")
	}
	if want := len(keepData) + len(defaultDelete); len(deletionClassification) != want {
		t.Errorf("分類表應該有 %d 列，實際有 %d 列；新增或移除分類時，請同步更新這個測試", want, len(deletionClassification))
	}
}

// spectra-scenario: infrastructure-environments / Delete the settings with their template definition
//
// TestCheckDeletionPoliciesForEventInvokeConfig 以內嵌的小模板確認 CheckDeletionPolicies 對函式的非同步呼叫設定 (AWS::Lambda::EventInvokeConfig) 的判斷：
// 沒有 DeletionPolicy (預設的刪除行為) 或明寫 Delete 都沒有問題；DeletionPolicy 寫成 Retain 或 RetainExceptOnCreate 時要回報不符，
// 而且說明要寫出資源名稱、類型與「應使用預設的刪除行為」，讓人知道是哪個設定沒有跟著模板一起刪除。
// (暫存檔的路徑含子測試名稱，所以比對的文字要比「DeletionPolicy」更完整，才不會被路徑誤判成符合。)
func TestCheckDeletionPoliciesForEventInvokeConfig(t *testing.T) {
	cases := []struct {
		// name 是子測試的名稱，失敗時用來分辨是哪一個樣本。
		name string
		// deletionPolicyLine 是樣本資源的 DeletionPolicy 那一行 (含縮排)；空字串代表不寫 DeletionPolicy。
		deletionPolicyLine string
		// wantProblem 代表這個樣本預期被回報不符。
		wantProblem bool
	}{
		{name: "沒有 DeletionPolicy", deletionPolicyLine: "", wantProblem: false},
		{name: "DeletionPolicy 是 Delete", deletionPolicyLine: "    DeletionPolicy: Delete\n", wantProblem: false},
		{name: "DeletionPolicy 是 Retain", deletionPolicyLine: "    DeletionPolicy: Retain\n", wantProblem: true},
		{name: "DeletionPolicy 是 RetainExceptOnCreate", deletionPolicyLine: "    DeletionPolicy: RetainExceptOnCreate\n", wantProblem: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			content := "AWSTemplateFormatVersion: \"2010-09-09\"\n" +
				"Resources:\n" +
				"  SampleEventInvokeConfig:\n" +
				"    Type: AWS::Lambda::EventInvokeConfig\n" +
				tc.deletionPolicyLine +
				"    Properties:\n" +
				"      FunctionName: sample-function\n" +
				"      Qualifier: $LATEST\n" +
				"      MaximumRetryAttempts: 2\n" +
				"      MaximumEventAgeInSeconds: 480\n"
			tpl, err := LoadTemplate(writeTempFile(t, "event-invoke-config.yaml", content))
			if err != nil {
				t.Fatalf("載入樣本模板失敗：%v", err)
			}
			problems := CheckDeletionPolicies(tpl)
			if !tc.wantProblem {
				if len(problems) != 0 {
					t.Errorf("預設刪除行為的非同步呼叫設定不應該被回報，實際回報：%v", problems)
				}
				return
			}
			if len(problems) != 1 {
				t.Fatalf("應該剛好回報一個不符，實際是 %d 個：%v", len(problems), problems)
			}
			for _, part := range []string{"資源 SampleEventInvokeConfig", "類型 AWS::Lambda::EventInvokeConfig", "DeletionPolicy 應使用預設的刪除行為"} {
				if !strings.Contains(problems[0], part) {
					t.Errorf("不符的說明應該寫出 %q，實際是：%s", part, problems[0])
				}
			}
		})
	}
}
