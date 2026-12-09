package contract

import "testing"

// TestDeletionClassificationTable 確認分類表本身：持有資料的資源類型與附屬資源類型各自歸對類別，
// 其中 AWS::Lambda::Url (只出現在匯入的過渡版本) 要列為預設刪除行為，未知的類型查不到。
// photo-resources、photo-storage、API Gateway 與 AI 解析器四份模板共用這一張分類表，所以只在根套件測一次。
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
	}
	defaultDelete := []string{
		"AWS::ApiGatewayV2::Route",
		"AWS::ApiGatewayV2::Integration",
		"AWS::Lambda::Permission",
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
