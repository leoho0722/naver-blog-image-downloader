package contract

import (
	"fmt"
	"maps"
	"slices"
)

// deletionClass 是資源依「資源的刪除政策與防誤刪」分成的類別。
type deletionClass int

const (
	// deletionKeepData 是持有資料或對外識別的資源：DeletionPolicy 用 RetainExceptOnCreate、UpdateReplacePolicy 用 Retain。
	// 資源被刪除或取代時保留；只有建立它的那次操作失敗回滾時才刪除，所以建立失敗不留殘骸、下次部署可以重建。
	deletionKeepData deletionClass = iota
	// deletionDefault 是可由模板重建的附屬資源，以及即將移除的 AWS::Lambda::Url：不設刪除政策 (或設成預設的 Delete)，
	// 從模板刪掉就會真的從 AWS 移除。
	deletionDefault
)

// deletionRule 是刪除政策分類表的一列：某個資源類型屬於哪一類。
type deletionRule struct {
	// ResourceType 是 CloudFormation 資源類型，例如 AWS::S3::Bucket。
	ResourceType string
	// Class 是這個資源類型所屬的類別。
	Class deletionClass
}

// deletionClassification 是刪除政策分類表，photo-resources、photo-storage、API Gateway、AI 解析器、網站主機、憑證與網站部署權限模板的所有資源都必須落在這張表裡
// (這些模板共用這一張表，只在這裡維護)。
// 新增資源類型時要先決定它屬於哪一類，再把它加進來；沒有分類的資源類型會讓檢查失敗，避免漏掉防誤刪設定。
// AWS::Lambda::Url 列為預設刪除行為：它只會出現在匯入用與匯入後的過渡版本 (之後會被移除)，最終的模板不含這個資源。
// AWS::Lambda::EventInvokeConfig (函式的非同步呼叫設定) 不持有資料也沒有對外識別，列為預設刪除行為：從模板移除時就從函式上移除，回到 Lambda 的預設。
// 網站主機的儲存桶政策、存取控制與 CloudFront Function 和 distribution 一起保留：distribution 保留下來時仍在使用它們，
// CloudFront 會拒絕刪除使用中的存取控制與函式，stack 的刪除會因此失敗；儲存桶政策被刪掉則會讓保留下來的網站讀不到檔案。
var deletionClassification = []deletionRule{
	{"AWS::S3::Bucket", deletionKeepData},
	{"AWS::ApiGatewayV2::Api", deletionKeepData},
	{"AWS::ApiGatewayV2::Stage", deletionKeepData},
	{"AWS::Lambda::Function", deletionKeepData},
	{"AWS::IAM::Role", deletionKeepData},
	{"AWS::IAM::ManagedPolicy", deletionKeepData},
	{"AWS::Logs::LogGroup", deletionKeepData},
	{"AWS::ECR::Repository", deletionKeepData},
	{"AWS::S3::BucketPolicy", deletionKeepData},
	{"AWS::CloudFront::Distribution", deletionKeepData},
	{"AWS::CloudFront::OriginAccessControl", deletionKeepData},
	{"AWS::CloudFront::Function", deletionKeepData},
	{"AWS::CertificateManager::Certificate", deletionKeepData},
	{"AWS::ApiGatewayV2::Route", deletionDefault},
	{"AWS::ApiGatewayV2::Integration", deletionDefault},
	{"AWS::Lambda::Permission", deletionDefault},
	{"AWS::Lambda::EventInvokeConfig", deletionDefault},
	{"AWS::Lambda::Url", deletionDefault},
}

// deletionClassOf 查出資源類型在分類表裡的類別；表裡沒有這個類型時回傳 (0, false)。
func deletionClassOf(resourceType string) (deletionClass, bool) {
	for _, rule := range deletionClassification {
		if rule.ResourceType == resourceType {
			return rule.Class, true
		}
	}
	return 0, false
}

// CheckDeletionPolicies 檢查模板裡「每一個」資源 (不論條件是否成立) 的刪除政策是否符合分類表，回傳所有不符的說明 (依資源邏輯名稱排序)，全部符合時回傳空的結果：
// 持有資料或對外識別的資源是 RetainExceptOnCreate 加上 UpdateReplacePolicy 的 Retain，
// 附屬資源是預設的刪除行為，沒有列在分類表裡的資源類型也算不符。
func CheckDeletionPolicies(tpl *Template) []string {
	var problems []string
	for _, logicalID := range slices.Sorted(maps.Keys(tpl.Resources)) {
		resource := tpl.Resources[logicalID]
		class, classified := deletionClassOf(resource.Type)
		if !classified {
			problems = append(problems, fmt.Sprintf("模板 %s 的資源 %s (類型 %s) 沒有列在刪除政策分類表裡，請先決定它屬於「持有資料的資源」還是「附屬資源」", tpl.Path, logicalID, resource.Type))
			continue
		}
		switch class {
		case deletionKeepData:
			if resource.DeletionPolicy != "RetainExceptOnCreate" {
				problems = append(problems, fmt.Sprintf("資源 %s (類型 %s) 持有資料或對外識別，DeletionPolicy 應為 RetainExceptOnCreate，實際是 %q", logicalID, resource.Type, resource.DeletionPolicy))
			}
			if resource.UpdateReplacePolicy != "Retain" {
				problems = append(problems, fmt.Sprintf("資源 %s (類型 %s) 持有資料或對外識別，UpdateReplacePolicy 應為 Retain，實際是 %q", logicalID, resource.Type, resource.UpdateReplacePolicy))
			}
		case deletionDefault:
			if resource.DeletionPolicy != "" && resource.DeletionPolicy != "Delete" {
				problems = append(problems, fmt.Sprintf("資源 %s (類型 %s) 是可由模板重建的附屬資源，DeletionPolicy 應使用預設的刪除行為，實際是 %q", logicalID, resource.Type, resource.DeletionPolicy))
			}
			if resource.UpdateReplacePolicy != "" && resource.UpdateReplacePolicy != "Delete" {
				problems = append(problems, fmt.Sprintf("資源 %s (類型 %s) 是可由模板重建的附屬資源，UpdateReplacePolicy 應使用預設的刪除行為，實際是 %q", logicalID, resource.Type, resource.UpdateReplacePolicy))
			}
		}
	}
	return problems
}
