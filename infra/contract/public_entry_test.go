package contract

import (
	"slices"
	"testing"
)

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
// photo-resources 與 API Gateway 兩份模板的公開入口檢查共用 FindPublicEntryPoints，所以這個自我檢查只在根套件做一次。
func TestPublicEntryDetectorFindsKnownPatterns(t *testing.T) {
	path := writeTempFile(t, "sample.yaml", publicEntrySample)
	tpl, err := LoadTemplate(path)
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
	view := &EnvironmentView{
		Name:       "自我檢查用的模板",
		Template:   tpl,
		Given:      map[string]string{},
		Effective:  map[string]string{},
		Conditions: conditions,
		Active:     active,
	}

	logicalIDs := func(findings []PublicEntryFinding) []string {
		ids := make([]string, 0, len(findings))
		for _, finding := range findings {
			ids = append(ids, finding.LogicalID)
		}
		return ids
	}
	requireIDs := func(what string, got, want []string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("%s 不符：\n實際：%s\n預期：%s", what, DescribeValue(got), DescribeValue(want))
		}
	}

	activeFindings, err := FindPublicEntryPoints(view, view.Active)
	if err != nil {
		t.Fatalf("掃描實際會建立的資源失敗：%v", err)
	}
	requireIDs("實際會建立的資源裡的公開入口", logicalIDs(activeFindings), []string{"AnyRoute", "HiddenAnyRoute", "HiddenNestedPrincipalPermission", "HiddenPrincipalPermission", "PublicPermission", "PublicUrl"})

	declaredFindings, err := FindPublicEntryPoints(view, view.Template.Resources)
	if err != nil {
		t.Fatalf("掃描全部宣告的資源失敗：%v", err)
	}
	requireIDs("全部宣告的資源裡的公開入口", logicalIDs(declaredFindings), []string{"AnyRoute", "DormantUrl", "HiddenAnyRoute", "HiddenNestedPrincipalPermission", "HiddenPrincipalPermission", "PublicPermission", "PublicUrl"})
}
