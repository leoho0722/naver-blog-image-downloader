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
	"gopkg.in/yaml.v3"
)

// publicEntryFinding 是偵測到的一個公開入口：任何人不需要經過 API Gateway 的設定與驗證就能呼叫函式的資源。
type publicEntryFinding struct {
	// LogicalID 是這個資源的邏輯名稱。
	LogicalID string
	// Reason 是它被視為公開入口的原因，只用在失敗訊息。
	Reason string
}

// literalValues 收集一段屬性節點「可能變成」的全部字面值 (文字)，不看條件的結果：
//   - Fn::If 的兩個分支都要走訪，巢狀的 Fn::If 也一併展開；不論條件在哪個環境成立或不成立，每個分支的值都會被收進來。
//   - 清單逐項走訪；其他的內建函式 (例如參數的 Ref) 與純文字，用 view 依這個環境化簡成文字後收進來。
//
// 這樣就算把公開的值藏在 Fn::If 目前沒被選中的分支，也逃不過檢查。
// Fn::If 的運算元不是剛好 3 個，或化簡失敗 (不支援的內建函式) 時回傳錯誤，不會默默略過。
func literalValues(view *environmentView, node *yaml.Node) ([]string, error) {
	if node == nil {
		return nil, nil
	}
	if in, isFunction := contract.AsIntrinsic(node); isFunction && in.Name == "Fn::If" {
		if in.Args == nil || in.Args.Kind != yaml.SequenceNode || len(in.Args.Content) != 3 {
			return nil, fmt.Errorf("第 %d 行的 Fn::If 需要剛好 3 個運算元 (條件名稱、條件為真時的值、條件為假時的值)", node.Line)
		}
		var values []string
		for _, branch := range in.Args.Content[1:] {
			branchValues, err := literalValues(view, branch)
			if err != nil {
				return nil, err
			}
			values = append(values, branchValues...)
		}
		return values, nil
	}
	if _, isFunction := contract.AsIntrinsic(node); !isFunction && node.Kind == yaml.SequenceNode {
		var values []string
		for _, item := range node.Content {
			itemValues, err := literalValues(view, item)
			if err != nil {
				return nil, err
			}
			values = append(values, itemValues...)
		}
		return values, nil
	}
	rendered, err := view.renderResolved(node)
	if err != nil {
		return nil, fmt.Errorf("化簡第 %d 行的值失敗：%w", node.Line, err)
	}
	// 化簡成 mapping 這類不是文字的結果 (例如 Fn::ImportValue) 不可能是公開入口的字面值，略過。
	values, _ := asStringList(rendered)
	return values, nil
}

// propertyLiterals 收集資源的某個屬性 (例如 Principal、RouteKey) 可能出現的全部字面值，做法見 literalValues。
// 資源沒有 Properties 或沒有這個屬性時回傳空的結果；Properties 不是一般的 mapping (例如整段包在內建函式裡) 時回傳錯誤，
// 因為這樣就無法確認裡面有沒有公開入口。
func propertyLiterals(view *environmentView, logicalID string, resource contract.Resource, property string) ([]string, error) {
	if resource.Properties == nil {
		return nil, nil
	}
	if _, isFunction := contract.AsIntrinsic(resource.Properties); isFunction || resource.Properties.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("資源 %s 的 Properties (第 %d 行) 不是一般的 mapping，無法確認 %s 有沒有公開入口", logicalID, resource.Properties.Line, property)
	}
	value, found := contract.Lookup(resource.Properties, property)
	if !found {
		return nil, nil
	}
	values, err := literalValues(view, value)
	if err != nil {
		return nil, fmt.Errorf("資源 %s 的 %s：%w", logicalID, property, err)
	}
	return values, nil
}

// findPublicEntryPoints 掃描 resources 裡的資源，回傳其中的公開入口 (依邏輯名稱排序)：
//   - 類型是 AWS::Lambda::Url (Function URL)：函式有了自己的公開網址，繞過 API Gateway。
//   - 類型是 AWS::Lambda::Permission，而且 Principal 是 *：任何人都能呼叫函式。
//   - 類型是 AWS::ApiGatewayV2::Route，而且 RouteKey 以「ANY 」開頭：萬用方法的路由，不屬於本專案設計的 POST 路由。
//
// Principal 與 RouteKey 不是只看「目前這個環境」化簡後的值：屬性寫成 Fn::If 時，每個分支 (含巢狀的 Fn::If) 的字面值都一起判斷，
// 任何一個分支是公開入口就算違規，所以不能把公開入口藏在另一個環境或另一種開關才會選中的分支裡。
// view 用來化簡參數的 Ref 等內建函式；化簡失敗時回傳錯誤。
func findPublicEntryPoints(view *environmentView, resources map[string]contract.Resource) ([]publicEntryFinding, error) {
	var findings []publicEntryFinding
	for _, logicalID := range slices.Sorted(maps.Keys(resources)) {
		resource := resources[logicalID]
		switch resource.Type {
		case "AWS::Lambda::Url":
			findings = append(findings, publicEntryFinding{logicalID, "類型是 AWS::Lambda::Url (Function URL)"})
		case "AWS::Lambda::Permission":
			principals, err := propertyLiterals(view, logicalID, resource, "Principal")
			if err != nil {
				return nil, err
			}
			if slices.Contains(principals, "*") {
				findings = append(findings, publicEntryFinding{logicalID, "呼叫權限的 Principal 是 * (含 Fn::If 各分支的值；任何人都能呼叫函式)"})
			}
		case "AWS::ApiGatewayV2::Route":
			routeKeys, err := propertyLiterals(view, logicalID, resource, "RouteKey")
			if err != nil {
				return nil, err
			}
			for _, routeKey := range routeKeys {
				if strings.HasPrefix(routeKey, "ANY ") {
					findings = append(findings, publicEntryFinding{logicalID, fmt.Sprintf("路由 %q 以 ANY 開頭 (含 Fn::If 各分支的值；萬用方法的路由)", routeKey)})
					break
				}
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
// Principal 與 RouteKey 寫成 Fn::If 時，每個分支的字面值都一起判斷，不能把公開入口藏在目前沒被選中的分支。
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
// 另外有三個把公開入口藏在 Fn::If 沒被選中的分支 (DormantEnabled 永遠不成立，所以目前實際化簡的值都是安全的)：
// HiddenPrincipalPermission (Principal 的真分支是 *)、HiddenNestedPrincipalPermission (藏在巢狀 Fn::If 的分支)、
// HiddenAnyRoute (RouteKey 的真分支是 ANY 路由)；以及兩個分支都安全、不該被誤判的資源 (SafeBranchPermission、SafeBranchRoute)。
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
  HiddenPrincipalPermission:
    Type: AWS::Lambda::Permission
    Properties:
      Action: lambda:InvokeFunction
      FunctionName: some-function
      Principal: !If [DormantEnabled, "*", apigateway.amazonaws.com]
  HiddenNestedPrincipalPermission:
    Type: AWS::Lambda::Permission
    Properties:
      Action: lambda:InvokeFunction
      FunctionName: some-function
      Principal: !If [DormantEnabled, apigateway.amazonaws.com, !If [DormantEnabled, apigateway.amazonaws.com, !If [DormantEnabled, "*", apigateway.amazonaws.com]]]
  HiddenAnyRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      ApiId: some-api
      RouteKey: !If [DormantEnabled, "ANY /x", "POST /x"]
  SafeBranchPermission:
    Type: AWS::Lambda::Permission
    Properties:
      Action: lambda:InvokeFunction
      FunctionName: some-function
      Principal: !If [DormantEnabled, apigateway.amazonaws.com, apigateway.amazonaws.com]
  SafeBranchRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      ApiId: some-api
      RouteKey: !If [DormantEnabled, "POST /x", "POST /y"]
`

// TestPublicEntryDetectorFindsKnownPatterns 確認偵測函式本身有效：
// Function URL、Principal 為 * 的權限與 ANY 路由都抓得到，指定服務的權限與 POST 路由不會誤報；
// 帶不成立條件的 Function URL 只有「不論條件」的掃描找得到，「實際會建立」的掃描不會列出它；
// Principal 或 RouteKey 寫成 Fn::If 時 (含巢狀)，公開入口藏在目前沒被選中的分支也抓得到，兩個分支都安全的不會誤報。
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
	requireEqual(t, "實際會建立的資源裡的公開入口", logicalIDs(activeFindings), []string{"AnyRoute", "HiddenAnyRoute", "HiddenNestedPrincipalPermission", "HiddenPrincipalPermission", "PublicPermission", "PublicUrl"})

	declaredFindings, err := findPublicEntryPoints(view, view.Template.Resources)
	if err != nil {
		t.Fatalf("掃描全部宣告的資源失敗：%v", err)
	}
	requireEqual(t, "全部宣告的資源裡的公開入口", logicalIDs(declaredFindings), []string{"AnyRoute", "DormantUrl", "HiddenAnyRoute", "HiddenNestedPrincipalPermission", "HiddenPrincipalPermission", "PublicPermission", "PublicUrl"})
}
