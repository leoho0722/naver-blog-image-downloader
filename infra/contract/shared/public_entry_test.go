package shared

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// publicEntryFinding 是偵測到的一個公開入口：任何人不需要經過 API Gateway 的設定與驗證就能呼叫函式的資源。
type publicEntryFinding struct {
	// LogicalID 是這個資源的邏輯名稱。
	LogicalID string
	// Reason 是它被視為公開入口的原因，只用在失敗訊息。
	Reason string
}

// renderedProperties 把資源的 Properties 化簡成一般的 Go 值 (條件與內建函式的處理見 environmentView.render)，
// 回傳其中的欄位；資源沒有 Properties 時回傳空的結果，化簡失敗時回傳錯誤。
func renderedProperties(view *environmentView, logicalID string, resource contract.Resource) (map[string]any, error) {
	value, err := view.render(resource.Properties)
	if err != nil {
		return nil, fmt.Errorf("化簡資源 %s 的 Properties 失敗：%w", logicalID, err)
	}
	fields, _ := value.(map[string]any)
	return fields, nil
}

// findPublicEntryPoints 掃描 resources 裡的資源，回傳其中的公開入口 (依邏輯名稱排序)：
//   - 類型是 AWS::Lambda::Url (Function URL)：函式有了自己的公開網址，繞過 API Gateway。
//   - 類型是 AWS::Lambda::Permission，而且 Principal 是 *：任何人都能呼叫函式。
//   - 類型是 AWS::ApiGatewayV2::Route，而且 RouteKey 以「ANY 」開頭：萬用方法的路由，不屬於本專案設計的 POST 路由。
//
// view 用來化簡資源的 Properties (套用該環境的條件結果)；化簡失敗時回傳錯誤。
func findPublicEntryPoints(view *environmentView, resources map[string]contract.Resource) ([]publicEntryFinding, error) {
	var findings []publicEntryFinding
	for _, logicalID := range slices.Sorted(maps.Keys(resources)) {
		resource := resources[logicalID]
		switch resource.Type {
		case "AWS::Lambda::Url":
			findings = append(findings, publicEntryFinding{logicalID, "類型是 AWS::Lambda::Url (Function URL)"})
		case "AWS::Lambda::Permission":
			fields, err := renderedProperties(view, logicalID, resource)
			if err != nil {
				return nil, err
			}
			if principal, isText := fields["Principal"].(string); isText && principal == "*" {
				findings = append(findings, publicEntryFinding{logicalID, "呼叫權限的 Principal 是 * (任何人都能呼叫函式)"})
			}
		case "AWS::ApiGatewayV2::Route":
			fields, err := renderedProperties(view, logicalID, resource)
			if err != nil {
				return nil, err
			}
			if routeKey, isText := fields["RouteKey"].(string); isText && strings.HasPrefix(routeKey, "ANY ") {
				findings = append(findings, publicEntryFinding{logicalID, fmt.Sprintf("路由 %q 以 ANY 開頭 (萬用方法的路由)", routeKey)})
			}
		}
	}
	return findings, nil
}

// spectra-scenario: infrastructure-environments / Define no public function URL in the templates
//
// TestSharedTemplatesDefineNoPublicEntryPoints 確認兩份共用模板 (photo-resources 與 api-gateway) 沒有公開入口：
// 以正式參數檔求值時 (本變更要求的情境)，實際會建立的資源不含 AWS::Lambda::Url、Principal 為 * 的 AWS::Lambda::Permission，
// 也不含 RouteKey 以「ANY 」開頭的路由；以測試參數檔求值時也檢查一次。
// 另外不論條件是否成立，模板裡「宣告的」每個資源都檢查一次：不能把公開入口藏在關閉的開關後面再靠參數檔打開。
func TestSharedTemplatesDefineNoPublicEntryPoints(t *testing.T) {
	templates := []struct {
		// path 是共用模板以 repo 根目錄起算的路徑。
		path string
		// stacks 是套用在這份模板上的參數檔 (以 stack 名稱表示)，正式與測試各一個。
		stacks []string
	}{
		{PhotoResourcesTemplate, []string{photoResourcesStackProd, photoResourcesStackTest}},
		{APIGatewayTemplate, []string{apiGatewayStackProd, apiGatewayStackTest}},
	}

	for _, template := range templates {
		for _, stack := range template.stacks {
			t.Run(stack, func(t *testing.T) {
				view := loadEnvironmentView(t, template.path, stack, nil)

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
					findings, err := findPublicEntryPoints(view, scope.resources)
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
}

// publicEntrySample 是偵測函式的自我檢查用的小模板，不含任何帳號識別值：
// 一個 Function URL、一條 Principal 為 * 的權限、一條 ANY 路由，以及三個不該被誤判的資源 (指定服務的權限、POST 路由、
// 另一條只授權給 API Gateway 的權限)；DormantUrl 帶一個永遠不成立的條件，只有「不論條件」的掃描找得到它。
const publicEntrySample = `AWSTemplateFormatVersion: "2010-09-09"
Conditions:
  DormantEnabled: !Equals ["yes", "no"]
Resources:
  PublicUrl:
    Type: AWS::Lambda::Url
    Properties:
      AuthType: NONE
      TargetFunctionArn: some-function
  PublicPermission:
    Type: AWS::Lambda::Permission
    Properties:
      Action: lambda:InvokeFunctionUrl
      FunctionName: some-function
      Principal: "*"
  ServicePermission:
    Type: AWS::Lambda::Permission
    Properties:
      Action: lambda:InvokeFunction
      FunctionName: some-function
      Principal: apigateway.amazonaws.com
  AnyRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      ApiId: some-api
      RouteKey: ANY /something
  PostRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      ApiId: some-api
      RouteKey: POST /something
  DormantUrl:
    Type: AWS::Lambda::Url
    Condition: DormantEnabled
    Properties:
      AuthType: NONE
      TargetFunctionArn: some-function
`

// TestPublicEntryDetectorFindsKnownPatterns 確認偵測函式本身有效：
// Function URL、Principal 為 * 的權限與 ANY 路由都抓得到，指定服務的權限與 POST 路由不會誤報；
// 帶不成立條件的 Function URL 只有「不論條件」的掃描找得到，「實際會建立」的掃描不會列出它。
func TestPublicEntryDetectorFindsKnownPatterns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sample.yaml")
	if err := os.WriteFile(path, []byte(publicEntrySample), 0o600); err != nil {
		t.Fatalf("寫入自我檢查用的模板失敗：%v", err)
	}
	tpl, err := contract.LoadTemplate(path)
	if err != nil {
		t.Fatalf("載入自我檢查用的模板失敗：%v", err)
	}
	conditions, err := tpl.EvaluateConditions(map[string]string{})
	if err != nil {
		t.Fatalf("求值自我檢查用模板的條件失敗：%v", err)
	}
	active, err := tpl.ActiveResources(conditions)
	if err != nil {
		t.Fatalf("篩選自我檢查用模板的資源失敗：%v", err)
	}
	view := &environmentView{
		Name:       "自我檢查用的模板",
		Template:   tpl,
		Given:      map[string]string{},
		Effective:  map[string]string{},
		Conditions: conditions,
		Active:     active,
	}

	logicalIDs := func(findings []publicEntryFinding) []string {
		ids := make([]string, 0, len(findings))
		for _, finding := range findings {
			ids = append(ids, finding.LogicalID)
		}
		return ids
	}

	activeFindings, err := findPublicEntryPoints(view, view.Active)
	if err != nil {
		t.Fatalf("掃描實際會建立的資源失敗：%v", err)
	}
	requireEqual(t, "實際會建立的資源裡的公開入口", logicalIDs(activeFindings), []string{"AnyRoute", "PublicPermission", "PublicUrl"})

	declaredFindings, err := findPublicEntryPoints(view, view.Template.Resources)
	if err != nil {
		t.Fatalf("掃描全部宣告的資源失敗：%v", err)
	}
	requireEqual(t, "全部宣告的資源裡的公開入口", logicalIDs(declaredFindings), []string{"AnyRoute", "DormantUrl", "PublicPermission", "PublicUrl"})
}
