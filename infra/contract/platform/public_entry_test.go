package platform

import (
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// spectra-scenario: infrastructure-environments / Define no public function URL in the templates
//
// TestPlatformTemplatesDefineNoPublicEntryPoints 確認平台資料夾裡 api-gateway 與 photo-storage 兩份模板都沒有公開入口 (網站主機模板沒有 Lambda 與 API 路由，不在這裡檢查)：
// 以正式參數檔求值時 (本變更要求的情境)，實際會建立的資源不含 AWS::Lambda::Url、Principal 為 * 的 AWS::Lambda::Permission，
// 也不含 RouteKey 以「ANY 」開頭或等於 $default 的路由；以測試參數檔求值時也檢查一次。
// 另外不論條件是否成立，模板裡「宣告的」每個資源都檢查一次：不能把公開入口藏在關閉的開關後面再靠參數檔打開。
// Principal 與 RouteKey 寫成 Fn::If 時，每個分支的字面值都一起判斷，不能把公開入口藏在目前沒被選中的分支。
// 偵測的做法在根套件的 contract.FindPublicEntryPoints，它的自我檢查 (TestPublicEntryDetectorFindsKnownPatterns) 也只在根套件做一次。
// 這個檢查是 infra/contract/shared 的 TestSharedTemplatesDefineNoPublicEntryPoints 拆出來的一半，兩邊各自涵蓋自己的模板與參數檔。
func TestPlatformTemplatesDefineNoPublicEntryPoints(t *testing.T) {
	// 平台資料夾的模板，以及套用在它們上的參數檔 (以 stack 名稱表示)，每份模板的正式與測試各一個。
	cases := []struct {
		// template 是模板以 repo 根目錄起算的路徑。
		template string
		// stack 是套用在這份模板上的參數檔所屬的 stack 名稱。
		stack string
	}{
		{APIGatewayTemplate, apiGatewayStackProd},
		{APIGatewayTemplate, apiGatewayStackTest},
		{PhotoStorageTemplate, photoStorageStackProd},
		{PhotoStorageTemplate, photoStorageStackTest},
	}
	for _, tt := range cases {
		t.Run(tt.stack, func(t *testing.T) {
			view := loadEnvironmentView(t, tt.template, tt.stack, nil)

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
					t.Fatalf("%s：掃描%s失敗：%v", tt.stack, scope.name, err)
				}
				for _, finding := range findings {
					t.Errorf("%s：%s裡的資源 %s 是公開入口 (%s)：平台模板不能定義公開的函式入口", tt.stack, scope.name, finding.LogicalID, finding.Reason)
				}
			}
		})
	}
}
