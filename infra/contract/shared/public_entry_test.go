package shared

import (
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// spectra-scenario: infrastructure-environments / Define no public function URL in the templates
//
// TestSharedTemplatesDefineNoPublicEntryPoints 確認共用的 photo-resources 模板沒有公開入口：
// 以正式參數檔求值時 (本變更要求的情境)，實際會建立的資源不含 AWS::Lambda::Url、Principal 為 * 的 AWS::Lambda::Permission，
// 也不含 RouteKey 以「ANY 」開頭或等於 $default 的路由；以測試參數檔求值時也檢查一次。
// 另外不論條件是否成立，模板裡「宣告的」每個資源都檢查一次：不能把公開入口藏在關閉的開關後面再靠參數檔打開。
// Principal 與 RouteKey 寫成 Fn::If 時，每個分支的字面值都一起判斷，不能把公開入口藏在目前沒被選中的分支。
// 偵測的做法在根套件的 contract.FindPublicEntryPoints，它的自我檢查 (TestPublicEntryDetectorFindsKnownPatterns) 也只在根套件做一次。
// API Gateway 模板的對應檢查是 infra/contract/platform 的 TestPlatformTemplatesDefineNoPublicEntryPoints，兩邊各自涵蓋自己的模板與參數檔。
func TestSharedTemplatesDefineNoPublicEntryPoints(t *testing.T) {
	// 套用在 photo-resources 模板上的參數檔 (以 stack 名稱表示)，正式與測試各一個。
	for _, stack := range []string{photoResourcesStackProd, photoResourcesStackTest} {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)

			scopes := []struct {
				// name 是這次掃描範圍的說明，只用在失敗訊息。
				name string
				// resources 是要掃描的資源。
				resources map[string]contract.Resource
			}{
				{"依參數檔求值後實際會建立的資源", view.Active},
				{"模板宣告的全部資源 (不論條件)", view.Template.Resources},
			}
			for _, scope := range scopes {
				findings, err := contract.FindPublicEntryPoints(view.EnvironmentView, scope.resources)
				if err != nil {
					t.Fatalf("%s：掃描%s失敗：%v", stack, scope.name, err)
				}
				for _, finding := range findings {
					t.Errorf("%s：%s裡的資源 %s 是公開入口 (%s)：共用模板不能定義公開的函式入口", stack, scope.name, finding.LogicalID, finding.Reason)
				}
			}
		})
	}
}
