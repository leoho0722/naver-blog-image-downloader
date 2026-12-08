package contract

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// publicEntrySample 是偵測函式的自我檢查用的小模板，不含任何帳號識別值：
// 一個 Function URL、一條 Principal 為 * 的權限、一條 ANY 路由、一條 $default 路由，以及三個不該被誤判的資源 (指定服務的權限、POST 路由、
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
  DefaultRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      ApiId: some-api
      RouteKey: $default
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

// newPublicEntryView 把一小份模板文字 (不含任何參數) 載入後，建出一個沒有給任何參數值的 EnvironmentView，
// 讓公開入口偵測的自我檢查可以直接餵樣本進去；任何一步失敗都讓測試立刻失敗。
func newPublicEntryView(t *testing.T, content string) *EnvironmentView {
	t.Helper()
	path := writeTempFile(t, "sample.yaml", content)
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
	return &EnvironmentView{
		Name:       "自我檢查用的模板",
		Template:   tpl,
		Given:      map[string]string{},
		Effective:  map[string]string{},
		Conditions: conditions,
		Active:     active,
	}
}

// TestPublicEntryDetectorFindsKnownPatterns 確認偵測函式本身有效：
// Function URL、Principal 為 * 的權限、ANY 路由與 $default 路由都抓得到，指定服務的權限與 POST 路由不會誤報；
// 帶不成立條件的 Function URL 只有「不論條件」的掃描找得到，「實際會建立」的掃描不會列出它；
// Principal 或 RouteKey 寫成 Fn::If 時 (含巢狀)，公開入口藏在目前沒被選中的分支也抓得到，兩個分支都安全的不會誤報。
// photo-resources 與 API Gateway 兩份模板的公開入口檢查共用 FindPublicEntryPoints，所以這個自我檢查只在根套件做一次。
func TestPublicEntryDetectorFindsKnownPatterns(t *testing.T) {
	view := newPublicEntryView(t, publicEntrySample)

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
	requireIDs("實際會建立的資源裡的公開入口", logicalIDs(activeFindings), []string{"AnyRoute", "DefaultRoute", "HiddenAnyRoute", "HiddenNestedPrincipalPermission", "HiddenPrincipalPermission", "PublicPermission", "PublicUrl"})

	// $default 路由的原因說明要提到 $default，讓看到公開入口清單的人知道它是哪一種路由。
	for _, finding := range activeFindings {
		if finding.LogicalID == "DefaultRoute" && !strings.Contains(finding.Reason, "$default") {
			t.Errorf("DefaultRoute 的原因說明要提到 $default，實際是：%s", finding.Reason)
		}
	}

	declaredFindings, err := FindPublicEntryPoints(view, view.Template.Resources)
	if err != nil {
		t.Fatalf("掃描全部宣告的資源失敗：%v", err)
	}
	requireIDs("全部宣告的資源裡的公開入口", logicalIDs(declaredFindings), []string{"AnyRoute", "DefaultRoute", "DormantUrl", "HiddenAnyRoute", "HiddenNestedPrincipalPermission", "HiddenPrincipalPermission", "PublicPermission", "PublicUrl"})
}

// publicEntryUnresolvedHeader 是「無法確認」自我檢查用模板的開頭 (資源段落接在它後面，縮排兩格)：
// 一個永遠不成立的條件 DormantEnabled，讓 Fn::If 可以一個分支寫文字、另一個分支寫 Fn::ImportValue 或動態參照。
const publicEntryUnresolvedHeader = `AWSTemplateFormatVersion: "2010-09-09"
Conditions:
  DormantEnabled: !Equals ["yes", "no"]
Resources:
`

// TestPublicEntryDetectorRejectsUnresolvedValues 確認 Principal 或 RouteKey 化簡後不是文字時，偵測函式回報錯誤而不是略過：
// 值寫成 Fn::ImportValue (簡寫或長格式) 時，真正的值由另一個 stack 決定，這份模板看不到，無法確認有沒有公開入口，
// 所以不能當成沒有公開入口而通過；Fn::If 其中一個分支是 Fn::ImportValue 時 (不論條件選哪一邊) 也一樣。
// 錯誤訊息必須指出是哪個資源的哪個屬性，並說明原因。
func TestPublicEntryDetectorRejectsUnresolvedValues(t *testing.T) {
	cases := []struct {
		// name 是這個樣本的說明，也是子測試的名稱。
		name string
		// resources 是接在 publicEntryUnresolvedHeader 後面的資源段落。
		resources string
		// wantLogicalID 是預期錯誤訊息要指出的資源邏輯名稱。
		wantLogicalID string
		// wantProperty 是預期錯誤訊息要指出的屬性名稱。
		wantProperty string
	}{
		{
			name: "Principal 寫成簡寫 !ImportValue",
			resources: `  ImportedPrincipalPermission:
    Type: AWS::Lambda::Permission
    Properties:
      Action: lambda:InvokeFunction
      FunctionName: some-function
      Principal: !ImportValue some-export
`,
			wantLogicalID: "ImportedPrincipalPermission",
			wantProperty:  "Principal",
		},
		{
			name: "Principal 寫成長格式 Fn::ImportValue",
			resources: `  LongFormPrincipalPermission:
    Type: AWS::Lambda::Permission
    Properties:
      Action: lambda:InvokeFunction
      FunctionName: some-function
      Principal:
        Fn::ImportValue: some-export
`,
			wantLogicalID: "LongFormPrincipalPermission",
			wantProperty:  "Principal",
		},
		{
			name: "RouteKey 寫成簡寫 !ImportValue",
			resources: `  ImportedRouteKeyRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      ApiId: some-api
      RouteKey: !ImportValue some-export
`,
			wantLogicalID: "ImportedRouteKeyRoute",
			wantProperty:  "RouteKey",
		},
		{
			name: "Principal 的 Fn::If 其中一個分支 (條件不成立時選中的那邊) 是 !ImportValue",
			resources: `  IfPrincipalPermission:
    Type: AWS::Lambda::Permission
    Properties:
      Action: lambda:InvokeFunction
      FunctionName: some-function
      Principal: !If [DormantEnabled, apigateway.amazonaws.com, !ImportValue some-export]
`,
			wantLogicalID: "IfPrincipalPermission",
			wantProperty:  "Principal",
		},
		{
			name: "RouteKey 的 Fn::If 其中一個分支 (條件成立時選中的那邊，目前沒被選中) 是 !ImportValue",
			resources: `  IfRouteKeyRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      ApiId: some-api
      RouteKey: !If [DormantEnabled, !ImportValue some-export, "POST /x"]
`,
			wantLogicalID: "IfRouteKeyRoute",
			wantProperty:  "RouteKey",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			view := newPublicEntryView(t, publicEntryUnresolvedHeader+tc.resources)
			findings, err := FindPublicEntryPoints(view, view.Template.Resources)
			requireErrorContains(t, err, "資源 "+tc.wantLogicalID+" 的 "+tc.wantProperty, "化簡後不是文字", "無法確認是不是公開入口")
			if len(findings) != 0 {
				t.Errorf("無法確認時不該同時回傳公開入口清單，實際是：%s", DescribeValue(findings))
			}
		})
	}
}

// TestPublicEntryDetectorIgnoresImportValueInOtherProperties 確認只有 Principal 與 RouteKey 化簡後不是文字才會回報錯誤：
// 其他屬性 (例如 FunctionName、SourceArn、Target) 寫成 Fn::ImportValue 是正常的寫法 (API Gateway 模板就是這樣匯入函式的 ARN)，
// 只要 Principal 與 RouteKey 是文字、不是公開入口，就不能回報錯誤或公開入口。
func TestPublicEntryDetectorIgnoresImportValueInOtherProperties(t *testing.T) {
	resources := `  ImportedFunctionPermission:
    Type: AWS::Lambda::Permission
    Properties:
      Action: lambda:InvokeFunction
      FunctionName: !ImportValue some-export
      Principal: apigateway.amazonaws.com
      SourceArn: !ImportValue another-export
  ImportedTargetRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      ApiId: some-api
      RouteKey: POST /something
      Target: !ImportValue some-export
`
	view := newPublicEntryView(t, publicEntryUnresolvedHeader+resources)
	findings, err := FindPublicEntryPoints(view, view.Template.Resources)
	if err != nil {
		t.Fatalf("其他屬性寫成 Fn::ImportValue 不該回報錯誤：%v", err)
	}
	if len(findings) != 0 {
		t.Errorf("Principal 與 RouteKey 都不是公開入口，不該有任何發現，實際是：%s", DescribeValue(findings))
	}
}

// publicEntryParameterHeader 是「參數沒有值」自我檢查用模板的開頭 (資源段落接在它後面，縮排兩格)：
// NoValueParam 沒有預設值，參數檔也不會給值，所以這個環境沒有它的值；
// StarParam 沒有預設值，樣本會以參數檔的方式給它 *；
// DefaultStarParam 有預設值 *，但參數檔沒給值時預設值不算數，所以這個環境沒有它的值；
// SafeDefaultParam 有安全的預設值 (固定的帳號 ARN，不是 *)，參數檔沒給值時同樣不算數。這裡刻意不寫 12 位數字的帳號 ID，免得測試檔出現長得像帳號 ID 的數字。
const publicEntryParameterHeader = `AWSTemplateFormatVersion: "2010-09-09"
Parameters:
  NoValueParam:
    Type: String
  StarParam:
    Type: String
  DefaultStarParam:
    Type: String
    Default: "*"
  SafeDefaultParam:
    Type: String
    Default: "arn:aws:iam::example-account:root"
Resources:
`

// applyParameterValues 照 LoadEnvironmentView 的做法，把參數的值放進樣本的 EnvironmentView：
// 先把每個有預設值的參數的預設值放進 Effective，再把 given (相當於參數檔給的值) 同時放進 Given 與 Effective；
// 只有預設值的參數只在 Effective 裡、不會進到 Given，沒有預設值也沒有 given 的參數兩邊都沒有，也就是沒有值。
// 樣本不經過參數檔，所以直接在這裡設定。
func applyParameterValues(view *EnvironmentView, given map[string]string) {
	for name, parameter := range view.Template.Parameters {
		if parameter.Default != nil {
			view.Effective[name] = *parameter.Default
		}
	}
	for name, value := range given {
		view.Given[name] = value
		view.Effective[name] = value
	}
}

// lineNumberOf 回傳 text 裡第一次出現 needle 的那一行的行號 (從 1 開始)；找不到就讓測試立刻失敗。
// 錯誤訊息裡的行號要和樣本文字對得上，所以用這個函式算，不用手數。
func lineNumberOf(t *testing.T, text, needle string) int {
	t.Helper()
	for index, line := range strings.Split(text, "\n") {
		if strings.Contains(line, needle) {
			return index + 1
		}
	}
	t.Fatalf("樣本文字裡找不到 %q", needle)
	return 0
}

// TestPublicEntryDetectorRejectsParametersWithoutValue 確認 Principal 或 RouteKey 用到沒有值的參數時回報錯誤：
// 參數檔沒有給值就等於沒有值，不論模板有沒有預設值 (預設值是 * 或安全的帳號 ARN 都一樣)。
// 部署更新既有 stack 時，參數檔沒給的參數會沿用 stack 現有的值，模板的預設值只在第一次建立 stack 時才用到，
// 所以預設值不能代表實際的值，測試無從得知它是不是 *，不能當成沒有公開入口而通過。
// 寫成 Ref (Principal) 與 Fn::Sub (RouteKey) 都要回報；錯誤訊息要指出是哪個資源的哪個屬性、第幾行，以及參數名稱。
func TestPublicEntryDetectorRejectsParametersWithoutValue(t *testing.T) {
	cases := []struct {
		// name 是這個樣本的說明，也是子測試的名稱。
		name string
		// resources 是接在 publicEntryParameterHeader 後面的資源段落。
		resources string
		// valueLine 是樣本文字裡用到沒有值的參數那一行的內容，用來算出預期的行號。
		valueLine string
		// wantLogicalID 是預期錯誤訊息要指出的資源邏輯名稱。
		wantLogicalID string
		// wantProperty 是預期錯誤訊息要指出的屬性名稱。
		wantProperty string
		// wantParameter 是預期錯誤訊息要指出的參數名稱。
		wantParameter string
	}{
		{
			name: "Principal 寫成沒有預設值的參數的 Ref",
			resources: `  NoValuePermission:
    Type: AWS::Lambda::Permission
    Properties:
      Action: lambda:InvokeFunction
      FunctionName: some-function
      Principal: !Ref NoValueParam
`,
			valueLine:     "Principal: !Ref NoValueParam",
			wantLogicalID: "NoValuePermission",
			wantProperty:  "Principal",
			wantParameter: "NoValueParam",
		},
		{
			name: "RouteKey 寫成含沒有預設值的參數的 Fn::Sub",
			resources: `  NoValueRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      ApiId: some-api
      RouteKey: !Sub 'ANY /${NoValueParam}'
`,
			valueLine:     "RouteKey: !Sub 'ANY /${NoValueParam}'",
			wantLogicalID: "NoValueRoute",
			wantProperty:  "RouteKey",
			wantParameter: "NoValueParam",
		},
		{
			name: "Principal 寫成預設值是 * 的參數的 Ref (參數檔沒給值，預設值不算數)",
			resources: `  DefaultStarPermission:
    Type: AWS::Lambda::Permission
    Properties:
      Action: lambda:InvokeFunction
      FunctionName: some-function
      Principal: !Ref DefaultStarParam
`,
			valueLine:     "Principal: !Ref DefaultStarParam",
			wantLogicalID: "DefaultStarPermission",
			wantProperty:  "Principal",
			wantParameter: "DefaultStarParam",
		},
		{
			name: "Principal 寫成預設值是安全的帳號 ARN 的參數的 Ref (參數檔沒給值，預設值不算數)",
			resources: `  SafeDefaultPermission:
    Type: AWS::Lambda::Permission
    Properties:
      Action: lambda:InvokeFunction
      FunctionName: some-function
      Principal: !Ref SafeDefaultParam
`,
			valueLine:     "Principal: !Ref SafeDefaultParam",
			wantLogicalID: "SafeDefaultPermission",
			wantProperty:  "Principal",
			wantParameter: "SafeDefaultParam",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text := publicEntryParameterHeader + tc.resources
			view := newPublicEntryView(t, text)
			applyParameterValues(view, nil)
			if len(view.Given) != 0 {
				t.Fatalf("樣本沒有給任何參數值，參數檔的值 Given 應該是空的 (只有預設值的參數不能進到 Given)，實際是：%s", DescribeValue(view.Given))
			}
			findings, err := FindPublicEntryPoints(view, view.Template.Resources)
			wantLine := lineNumberOf(t, text, tc.valueLine)
			requireErrorContains(t, err, "資源 "+tc.wantLogicalID+" 的 "+tc.wantProperty, fmt.Sprintf("第 %d 行", wantLine), tc.wantParameter, "參數檔沒有給值", "模板預設值不能代表實際值", "請在參數檔明確給值", "無法確認是不是公開入口")
			if len(findings) != 0 {
				t.Errorf("無法確認時不該同時回傳公開入口清單，實際是：%s", DescribeValue(findings))
			}
		})
	}
}

// publicEntrySSMParameterHeader 是「SSM 型別參數」自我檢查用模板的開頭 (資源段落接在它後面，縮排兩格)：
// SsmPrincipalParam 與 SsmRouteParam 的型別都是 AWS::SSM::Parameter::Value<String>，都沒有預設值；
// 參數檔給它們的是 Parameter Store 的鍵 (見測試函式)，而不是實際的 Principal 或 RouteKey。這裡的鍵刻意不寫數字，理由同 publicEntryParameterHeader。
const publicEntrySSMParameterHeader = `AWSTemplateFormatVersion: "2010-09-09"
Parameters:
  SsmPrincipalParam:
    Type: AWS::SSM::Parameter::Value<String>
  SsmRouteParam:
    Type: AWS::SSM::Parameter::Value<String>
Resources:
`

// TestPublicEntryDetectorRejectsSSMParameterValues 確認型別是 AWS::SSM::Parameter::Value<…> 的參數，就算參數檔給了鍵，也視為沒有值並回報錯誤：
// 參數檔給的是 Parameter Store 的鍵，部署時 CloudFormation 才會換成實際的值，從模板與參數檔無法確認 Principal 或 RouteKey 是不是公開入口，
// 所以不能當成沒有公開入口而通過。寫成 Ref (Principal) 與 Fn::Sub (RouteKey) 都要回報；錯誤訊息要指出是哪個資源的哪個屬性、第幾行、參數名稱，
// 並說明參數的型別是 SSM 與原因，不能只是一般的「參數檔沒有給值」訊息。
func TestPublicEntryDetectorRejectsSSMParameterValues(t *testing.T) {
	cases := []struct {
		// name 是這個樣本的說明，也是子測試的名稱。
		name string
		// resources 是接在 publicEntrySSMParameterHeader 後面的資源段落。
		resources string
		// valueLine 是樣本文字裡用到 SSM 型別參數那一行的內容，用來算出預期的行號。
		valueLine string
		// wantLogicalID 是預期錯誤訊息要指出的資源邏輯名稱。
		wantLogicalID string
		// wantProperty 是預期錯誤訊息要指出的屬性名稱。
		wantProperty string
		// wantParameter 是預期錯誤訊息要指出的參數名稱。
		wantParameter string
	}{
		{
			name: "Principal 寫成 SSM 型別參數的 Ref (參數檔給了鍵)",
			resources: `  SsmPrincipalPermission:
    Type: AWS::Lambda::Permission
    Properties:
      Action: lambda:InvokeFunction
      FunctionName: some-function
      Principal: !Ref SsmPrincipalParam
`,
			valueLine:     "Principal: !Ref SsmPrincipalParam",
			wantLogicalID: "SsmPrincipalPermission",
			wantProperty:  "Principal",
			wantParameter: "SsmPrincipalParam",
		},
		{
			name: "RouteKey 寫成含 SSM 型別參數的 Fn::Sub (參數檔給了鍵)",
			resources: `  SsmRouteRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      ApiId: some-api
      RouteKey: !Sub 'ANY /${SsmRouteParam}'
`,
			valueLine:     "RouteKey: !Sub 'ANY /${SsmRouteParam}'",
			wantLogicalID: "SsmRouteRoute",
			wantProperty:  "RouteKey",
			wantParameter: "SsmRouteParam",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text := publicEntrySSMParameterHeader + tc.resources
			view := newPublicEntryView(t, text)
			// 參數檔給的是 Parameter Store 的鍵 (不是實際的 Principal 或 RouteKey)，樣本直接設定這兩個鍵。
			applyParameterValues(view, map[string]string{"SsmPrincipalParam": "/example/principal", "SsmRouteParam": "/example/route"})
			findings, err := FindPublicEntryPoints(view, view.Template.Resources)
			wantLine := lineNumberOf(t, text, tc.valueLine)
			requireErrorContains(t, err, "資源 "+tc.wantLogicalID+" 的 "+tc.wantProperty, fmt.Sprintf("第 %d 行", wantLine), tc.wantParameter, "AWS::SSM::Parameter::Value<", "Parameter Store 的鍵", "無法確認是不是公開入口")
			// SSM 型別要有自己的說明，不能只是一般的「參數檔沒有給值」訊息。
			if err != nil && strings.Contains(err.Error(), "參數檔沒有給值") {
				t.Errorf("SSM 型別參數的錯誤訊息不該是一般的「參數檔沒有給值」，實際是：%v", err)
			}
			if len(findings) != 0 {
				t.Errorf("無法確認時不該同時回傳公開入口清單，實際是：%s", DescribeValue(findings))
			}
		})
	}
}

// TestPublicEntryDetectorJudgesParametersWithValue 確認參數檔給了值時照常判斷，新規則不會誤報：
// 參數檔給了 * 的參數用在 Principal 時找到公開入口；參數檔給了安全值、蓋過預設值 * 時，用參數檔的值判斷，不是公開入口；
// Principal 含虛擬參數 ${AWS::AccountId} 時不回報錯誤，也不是公開入口。
func TestPublicEntryDetectorJudgesParametersWithValue(t *testing.T) {
	cases := []struct {
		// name 是這個樣本的說明，也是子測試的名稱。
		name string
		// resources 是接在 publicEntryParameterHeader 後面的資源段落。
		resources string
		// given 是參數檔給的值 (沒有就是 nil)，會套用到這個樣本的 EnvironmentView 上。
		given map[string]string
		// wantFindings 是預期找到的公開入口邏輯名稱 (依排序)；沒有公開入口時是 nil。
		wantFindings []string
	}{
		{
			name: "參數檔給了 * 的參數用在 Principal，找到公開入口",
			resources: `  GivenStarPermission:
    Type: AWS::Lambda::Permission
    Properties:
      Action: lambda:InvokeFunction
      FunctionName: some-function
      Principal: !Ref StarParam
`,
			given:        map[string]string{"StarParam": "*"},
			wantFindings: []string{"GivenStarPermission"},
		},
		{
			name: "參數檔給了安全值、蓋過預設值 * 的參數用在 Principal，不是公開入口",
			resources: `  GivenSafePermission:
    Type: AWS::Lambda::Permission
    Properties:
      Action: lambda:InvokeFunction
      FunctionName: some-function
      Principal: !Ref DefaultStarParam
`,
			given: map[string]string{"DefaultStarParam": "apigateway.amazonaws.com"},
		},
		{
			name: "Principal 含虛擬參數 ${AWS::AccountId}，不回報錯誤也不是公開入口",
			resources: `  AccountPermission:
    Type: AWS::Lambda::Permission
    Properties:
      Action: lambda:InvokeFunction
      FunctionName: some-function
      Principal: !Sub 'arn:aws:iam::${AWS::AccountId}:root'
`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			view := newPublicEntryView(t, publicEntryParameterHeader+tc.resources)
			applyParameterValues(view, tc.given)
			findings, err := FindPublicEntryPoints(view, view.Template.Resources)
			if err != nil {
				t.Fatalf("參數有值或是虛擬參數時不該回報錯誤：%v", err)
			}
			got := make([]string, 0, len(findings))
			for _, finding := range findings {
				got = append(got, finding.LogicalID)
			}
			if !slices.Equal(got, tc.wantFindings) {
				t.Errorf("公開入口不符：\n實際：%s\n預期：%s", DescribeValue(got), DescribeValue(tc.wantFindings))
			}
		})
	}
}

// TestPublicEntryDetectorRejectsDynamicReferences 確認 Principal 或 RouteKey 化簡後含有 CloudFormation 動態參照 {{resolve:…}} 時回報錯誤：
// 動態參照部署時才會換成參數儲存區或 Secrets Manager 的值，從模板本身無法確認是不是公開入口，所以不能當成沒有公開入口而通過；
// 寫在 Fn::If 目前沒被選中的分支也一樣。錯誤訊息要指出是哪個資源的哪個屬性、第幾行，並說明原因。
// 最後確認一般文字 (Principal 是服務名稱、RouteKey 是 POST 路由) 照常判斷，不回報錯誤，也不是公開入口。
func TestPublicEntryDetectorRejectsDynamicReferences(t *testing.T) {
	cases := []struct {
		// name 是這個樣本的說明，也是子測試的名稱。
		name string
		// resources 是接在 publicEntryUnresolvedHeader 後面的資源段落。
		resources string
		// valueLine 是樣本文字裡含有動態參照那一行的內容，用來算出預期的行號。
		valueLine string
		// wantLogicalID 是預期錯誤訊息要指出的資源邏輯名稱。
		wantLogicalID string
		// wantProperty 是預期錯誤訊息要指出的屬性名稱。
		wantProperty string
	}{
		{
			name: "Principal 寫成 {{resolve:ssm:…}} 動態參照",
			resources: `  DynamicPrincipalPermission:
    Type: AWS::Lambda::Permission
    Properties:
      Action: lambda:InvokeFunction
      FunctionName: some-function
      Principal: '{{resolve:ssm:/example/principal}}'
`,
			valueLine:     "Principal: '{{resolve:ssm:/example/principal}}'",
			wantLogicalID: "DynamicPrincipalPermission",
			wantProperty:  "Principal",
		},
		{
			name: "RouteKey 寫成含 {{resolve:ssm:…}} 動態參照的 Fn::Sub",
			resources: `  DynamicRouteKeyRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      ApiId: some-api
      RouteKey: !Sub 'ANY /{{resolve:ssm:/example/path}}'
`,
			valueLine:     "RouteKey: !Sub 'ANY /{{resolve:ssm:/example/path}}'",
			wantLogicalID: "DynamicRouteKeyRoute",
			wantProperty:  "RouteKey",
		},
		{
			name: "Principal 的 Fn::If 其中一個分支 (條件成立時選中的那邊，目前沒被選中) 含有動態參照",
			resources: `  DynamicIfPrincipalPermission:
    Type: AWS::Lambda::Permission
    Properties:
      Action: lambda:InvokeFunction
      FunctionName: some-function
      Principal: !If [DormantEnabled, '{{resolve:ssm:/example/principal}}', apigateway.amazonaws.com]
`,
			valueLine:     "Principal: !If [DormantEnabled, '{{resolve:ssm:/example/principal}}', apigateway.amazonaws.com]",
			wantLogicalID: "DynamicIfPrincipalPermission",
			wantProperty:  "Principal",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text := publicEntryUnresolvedHeader + tc.resources
			view := newPublicEntryView(t, text)
			findings, err := FindPublicEntryPoints(view, view.Template.Resources)
			wantLine := lineNumberOf(t, text, tc.valueLine)
			requireErrorContains(t, err, "資源 "+tc.wantLogicalID+" 的 "+tc.wantProperty, fmt.Sprintf("第 %d 行", wantLine), "{{resolve:", "部署時才會換成參數儲存區或 Secrets Manager 的值", "無法確認是不是公開入口")
			if len(findings) != 0 {
				t.Errorf("無法確認時不該同時回傳公開入口清單，實際是：%s", DescribeValue(findings))
			}
		})
	}

	// 一般文字照常判斷：沒有 {{resolve:，不回報錯誤，也不是公開入口。
	plainText := publicEntryUnresolvedHeader + `  PlainPermission:
    Type: AWS::Lambda::Permission
    Properties:
      Action: lambda:InvokeFunction
      FunctionName: some-function
      Principal: apigateway.amazonaws.com
  PlainRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      ApiId: some-api
      RouteKey: POST /something
`
	view := newPublicEntryView(t, plainText)
	findings, err := FindPublicEntryPoints(view, view.Template.Resources)
	if err != nil {
		t.Fatalf("一般文字不該回報動態參照的錯誤：%v", err)
	}
	if len(findings) != 0 {
		t.Errorf("一般文字不是公開入口，不該有任何發現，實際是：%s", DescribeValue(findings))
	}
}

// publicEntryResourceHeader 是「資源的值」自我檢查用模板的開頭 (資源段落接在它後面，縮排兩格)：
// SomeRole 是 AWS::IAM::Role，SomeFunction 是 AWS::Lambda::Function，樣本的 Principal 或 RouteKey 會用 !GetAtt 或 Fn::Sub 裡的 ${…} 參照它們。
// 它們的值部署時才會決定，從模板本身無法確認，所以化簡後留下的 ${…} 不能當成文字判斷。這個模板沒有任何參數，化簡後留下的 ${…} 只會是資源的值或虛擬參數。
const publicEntryResourceHeader = `AWSTemplateFormatVersion: "2010-09-09"
Resources:
  SomeRole:
    Type: AWS::IAM::Role
    Properties:
      AssumeRolePolicyDocument: {}
  SomeFunction:
    Type: AWS::Lambda::Function
    Properties:
      Handler: index.handler
      Role: !GetAtt SomeRole.Arn
`

// TestPublicEntryDetectorRejectsResourceValues 確認 Principal 或 RouteKey 化簡後留下資源的 ${名稱} 時回報錯誤：
// 資源的 Ref (例如 Fn::Sub 裡的 ${SomeFunction}) 與 Fn::GetAtt (例如 !GetAtt SomeRole.Arn、Fn::Sub 裡的 ${SomeFunction.Arn}) 的值部署時才會決定，
// 從模板本身無法確認是不是公開入口，所以不能當成沒有公開入口而通過；錯誤訊息要指出是哪個資源的哪個屬性、第幾行、${…} 裡的名稱，並說明原因。
// 最後確認虛擬參數 ${AWS::AccountId} 與 Fn::Sub 的跳脫寫法 ${!Literal} 照常判斷、不回報錯誤，也不是公開入口；
// ${!Literal} 在 CloudFormation 裡是字面的 ${Literal}，不是任何資源的值。
func TestPublicEntryDetectorRejectsResourceValues(t *testing.T) {
	cases := []struct {
		// name 是這個樣本的說明，也是子測試的名稱。
		name string
		// resources 是接在 publicEntryResourceHeader 後面的資源段落。
		resources string
		// valueLine 是樣本文字裡用到資源的值那一行的內容，用來算出預期的行號。
		valueLine string
		// wantLogicalID 是預期錯誤訊息要指出的資源邏輯名稱。
		wantLogicalID string
		// wantProperty 是預期錯誤訊息要指出的屬性名稱。
		wantProperty string
		// wantName 是預期錯誤訊息要指出的 ${…} 裡的名稱 (資源名稱，或是資源.屬性)。
		wantName string
	}{
		{
			name: "Principal 寫成 !GetAtt 資源.屬性",
			resources: `  GetAttPermission:
    Type: AWS::Lambda::Permission
    Properties:
      Action: lambda:InvokeFunction
      FunctionName: some-function
      Principal: !GetAtt SomeRole.Arn
`,
			valueLine:     "Principal: !GetAtt SomeRole.Arn",
			wantLogicalID: "GetAttPermission",
			wantProperty:  "Principal",
			wantName:      "SomeRole.Arn",
		},
		{
			name: "RouteKey 寫成 Fn::Sub 裡的資源名稱 (資源的 Ref)",
			resources: `  RefRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      ApiId: some-api
      RouteKey: !Sub 'POST /${SomeFunction}'
`,
			valueLine:     "RouteKey: !Sub 'POST /${SomeFunction}'",
			wantLogicalID: "RefRoute",
			wantProperty:  "RouteKey",
			wantName:      "SomeFunction",
		},
		{
			name: "RouteKey 寫成 Fn::Sub 裡的資源.屬性 (資源的 Fn::GetAtt)",
			resources: `  GetAttRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      ApiId: some-api
      RouteKey: !Sub 'POST /${SomeFunction.Arn}'
`,
			valueLine:     "RouteKey: !Sub 'POST /${SomeFunction.Arn}'",
			wantLogicalID: "GetAttRoute",
			wantProperty:  "RouteKey",
			wantName:      "SomeFunction.Arn",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text := publicEntryResourceHeader + tc.resources
			view := newPublicEntryView(t, text)
			findings, err := FindPublicEntryPoints(view, view.Template.Resources)
			wantLine := lineNumberOf(t, text, tc.valueLine)
			requireErrorContains(t, err, "資源 "+tc.wantLogicalID+" 的 "+tc.wantProperty, fmt.Sprintf("第 %d 行", wantLine), "${"+tc.wantName+"}", "這是其他資源的值", "無法確認是不是公開入口")
			if len(findings) != 0 {
				t.Errorf("無法確認時不該同時回傳公開入口清單，實際是：%s", DescribeValue(findings))
			}
		})
	}

	// 虛擬參數與跳脫寫法照常判斷：不回報錯誤，也不是公開入口。
	okText := publicEntryResourceHeader + `  AccountPermission:
    Type: AWS::Lambda::Permission
    Properties:
      Action: lambda:InvokeFunction
      FunctionName: some-function
      Principal: !Sub '${AWS::AccountId}'
  EscapedRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      ApiId: some-api
      RouteKey: !Sub 'POST /${!Literal}'
`
	okView := newPublicEntryView(t, okText)
	okFindings, err := FindPublicEntryPoints(okView, okView.Template.Resources)
	if err != nil {
		t.Fatalf("虛擬參數與跳脫寫法不該回報錯誤：%v", err)
	}
	if len(okFindings) != 0 {
		t.Errorf("虛擬參數與跳脫寫法都不是公開入口，不該有任何發現，實際是：%s", DescribeValue(okFindings))
	}
}
