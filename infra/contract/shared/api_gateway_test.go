package shared

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
	"gopkg.in/yaml.v3"
)

const (
	// apiGatewayStackTest 是測試環境 api-gateway stack 的名稱，也是它的參數檔檔名 (不含副檔名)。
	apiGatewayStackTest = "test-api-gateway"
	// apiGatewayStackProd 是正式環境 api-gateway stack 的名稱，也是它的參數檔檔名 (不含副檔名)。
	apiGatewayStackProd = "prod-api-gateway"
)

const (
	// httpAPIID 是 HTTP API 資源的邏輯名稱。
	httpAPIID = "HttpApi"
	// apiStageID 是 stage 資源的邏輯名稱。
	apiStageID = "ApiStage"
)

const (
	// apiResourceType 是 HTTP API 的 CloudFormation 資源類型。
	apiResourceType = "AWS::ApiGatewayV2::Api"
	// routeResourceType 是 API 路由的 CloudFormation 資源類型。
	routeResourceType = "AWS::ApiGatewayV2::Route"
	// integrationResourceType 是 API 整合的 CloudFormation 資源類型。
	integrationResourceType = "AWS::ApiGatewayV2::Integration"
	// stageResourceType 是 API stage 的 CloudFormation 資源類型。
	stageResourceType = "AWS::ApiGatewayV2::Stage"
	// permissionResourceType 是 Lambda 呼叫權限的 CloudFormation 資源類型。
	permissionResourceType = "AWS::Lambda::Permission"
)

const (
	// prodAPIName 是正式 HTTP API 的名稱 (依 prod-inventory.md)。
	prodAPIName = "naver-blog-image-downloader-API"
	// prodAPIDescription 是正式 HTTP API 的描述 (Lambda 主控台建立觸發器時留下的文字，依 prod-inventory.md)。
	prodAPIDescription = "Created by AWS Lambda"
	// prodStageName 是正式 stage 的名稱 (依 prod-inventory.md)。
	prodStageName = "default"
	// prodStageDescription 是正式 stage 的描述 (依 prod-inventory.md)。
	prodStageDescription = "Created by AWS Lambda"
	// testDerivedAPIName 是測試環境沒給 API 名稱時，由 stack 名稱衍生的 API 名稱，
	// 化簡後 ${AWS::StackName} 仍是佔位符 (部署時才會換成 stack 名稱)。
	testDerivedAPIName = "${AWS::StackName}-http-api"
	// testAPIDescription 是測試 HTTP API 的描述 (依 prod-inventory.md 的測試欄位)。
	testAPIDescription = "Dedicated HTTP API for AI photo parser testing."
	// testStageName 是測試 stage 的名稱：參數檔沒給 stage 名稱時使用環境名稱。
	testStageName = "test"
	// testStageDescription 是測試 stage 的描述。
	testStageDescription = "Automatically deploys test routes."
	// executeAPIArnPrefix 是 execute-api 呼叫來源 ARN 在 API ID 之前的部分，帳號、區域與分區都用佔位符。
	executeAPIArnPrefix = "arn:${AWS::Partition}:execute-api:${AWS::Region}:${AWS::AccountId}:"
	// lambdaInvokeAction 是呼叫權限允許的動作。
	lambdaInvokeAction = "lambda:InvokeFunction"
	// apiGatewayPrincipal 是呼叫權限信任的服務，只有 API Gateway 可以呼叫函式。
	apiGatewayPrincipal = "apigateway.amazonaws.com"
	// aiParserCondition 是只在啟用 AI 解析器時成立的條件名稱，AI 路由、整合與呼叫權限都要帶它。
	aiParserCondition = "AiParserEnabled"
	// whatsNewCondition 是只在有 /api/whatsNew 路由 (正式環境) 時成立的條件名稱。
	whatsNewCondition = "HasWhatsNewRoute"
	// consoleTriggerCondition 是只在 EnableConsoleTriggerRoute 為 true (4.2 到 4.3 之間的正式環境) 時成立的條件名稱，
	// ANY 路由、整合與呼叫權限都要帶它 (過渡，4.3 移除)。
	consoleTriggerCondition = "ConsoleTriggerRouteEnabled"
	// pythonArnExport 是 Python 函式 ARN 的 export 名稱接在「<環境>-」之後的部分。
	pythonArnExport = "PythonFunctionArn"
	// goArnExport 是 Go 函式 ARN 的 export 名稱接在「<環境>-」之後的部分。
	goArnExport = "GoFunctionArn"
)

// apiGatewayStacks 是 api-gateway 在兩個環境的 stack 名稱，多數檢查要對兩個環境各跑一次。
var apiGatewayStacks = []string{apiGatewayStackTest, apiGatewayStackProd}

// apiRouteRule 是 API 的一條路由，以及它專屬的整合與呼叫權限：每條路由各有自己的整合與權限，不共用。
type apiRouteRule struct {
	// RouteID 是路由資源的邏輯名稱。
	RouteID string
	// IntegrationID 是這條路由專屬的整合資源的邏輯名稱。
	IntegrationID string
	// PermissionID 是這條路由專屬的呼叫權限資源的邏輯名稱。
	PermissionID string
	// RouteKey 是路由的 RouteKey，格式是「方法 路徑」。
	RouteKey string
	// Path 是路由的路徑，以斜線開頭，呼叫權限的 SourceArn 以它結尾。
	Path string
	// Condition 是這三個資源都要帶的 Condition 名稱；空字串代表兩個環境都建立、不帶條件。
	Condition string
	// FunctionExport 是整合與權限要匯入的函式 ARN 的 export 名稱，接在「<環境>-」之後。
	FunctionExport string
}

var (
	// apiPhotosRoute 是 POST /api/photos：Python 函式，兩個環境都有。
	apiPhotosRoute = apiRouteRule{"PhotosRoute", "PhotosIntegration", "PhotosInvokePermission", "POST /api/photos", "/api/photos", "", pythonArnExport}
	// apiWhatsNewRoute 是 POST /api/whatsNew：Python 函式，只有正式環境有。
	apiWhatsNewRoute = apiRouteRule{"WhatsNewRoute", "WhatsNewIntegration", "WhatsNewInvokePermission", "POST /api/whatsNew", "/api/whatsNew", whatsNewCondition, pythonArnExport}
	// apiAgentRoute 是 POST /api/photos/agent：Go 函式 (AI 解析器)，只有啟用 AI 解析器的環境有。
	apiAgentRoute = apiRouteRule{"AiAgentRoute", "AiAgentIntegration", "AiAgentInvokePermission", "POST /api/photos/agent", "/api/photos/agent", aiParserCondition, goArnExport}
	// apiConsoleTriggerRoute 是 ANY /naver-blog-image-downloader：Python 函式，Lambda 主控台建立觸發器時留下的路由，
	// 4.2 到 4.3 之間只有正式環境有，也是模板裡唯一不是 POST 的路由。4.3 會把它從模板移除 (連同這條規則與下面的特例)，
	// 並加入「以正式參數檔求值時，模板不含以 ANY 開頭的路由」的檢查。
	apiConsoleTriggerRoute = apiRouteRule{"ConsoleTriggerRoute", "ConsoleTriggerIntegration", "ConsoleTriggerInvokePermission", "ANY /naver-blog-image-downloader", "/naver-blog-image-downloader", consoleTriggerCondition, pythonArnExport}
)

// apiRoutes 是模板擁有的全部路由，不多也不少 (含過渡期間只在正式環境出現的 ANY 路由，4.3 移除)。
var apiRoutes = []apiRouteRule{apiPhotosRoute, apiWhatsNewRoute, apiAgentRoute, apiConsoleTriggerRoute}

// apiGatewayCase 是「同一份模板套上某個環境的參數檔 (再疊上額外的值)」之後，預期建立哪些路由的一個案例。
type apiGatewayCase struct {
	// Name 是案例的說明，也是子測試的名稱。
	Name string
	// Stack 是參數檔所屬的 stack 名稱。
	Stack string
	// Extra 是額外疊在參數檔上的參數值，沒有就是 nil。
	Extra map[string]string
	// Routes 是這個案例預期建立的路由 (含各自的整合與呼叫權限)。
	Routes []apiRouteRule
}

// apiGatewayCases 是各環境與開關組合下預期建立的路由：
// 兩個環境各自的參數檔，再加上兩個把 EnableAiParser 反過來的組合，確認 AI 路由只由這個開關決定；
// 過渡期間 (4.2 到 4.3) 正式參數檔另外開啟 EnableConsoleTriggerRoute，所以正式環境多一條 ANY 路由，
// 最後一個組合把它關掉，確認 ANY 路由只由這個開關決定。4.3 移除 ANY 路由時，要刪掉正式案例裡的它與最後一個組合。
var apiGatewayCases = []apiGatewayCase{
	{"測試環境", apiGatewayStackTest, nil, []apiRouteRule{apiPhotosRoute, apiAgentRoute}},
	{"正式環境", apiGatewayStackProd, nil, []apiRouteRule{apiPhotosRoute, apiWhatsNewRoute, apiConsoleTriggerRoute}},
	{"正式環境改為開啟 AI 解析器", apiGatewayStackProd, map[string]string{"EnableAiParser": "true"}, []apiRouteRule{apiPhotosRoute, apiWhatsNewRoute, apiAgentRoute, apiConsoleTriggerRoute}},
	{"測試環境改為關閉 AI 解析器", apiGatewayStackTest, map[string]string{"EnableAiParser": "false"}, []apiRouteRule{apiPhotosRoute}},
	{"正式環境關閉 ANY 路由", apiGatewayStackProd, map[string]string{"EnableConsoleTriggerRoute": "false"}, []apiRouteRule{apiPhotosRoute, apiWhatsNewRoute}},
}

// resourceIDs 回傳這個案例預期建立的全部資源邏輯名稱 (API、stage 與每條路由的三個資源)，已排序。
func (c apiGatewayCase) resourceIDs() []string {
	ids := []string{httpAPIID, apiStageID}
	for _, rule := range c.Routes {
		ids = append(ids, rule.RouteID, rule.IntegrationID, rule.PermissionID)
	}
	return slices.Sorted(slices.Values(ids))
}

// loadAPIGateway 載入 api-gateway 模板並套上 stackName 的參數檔，extra 是額外疊上去的參數值 (沒有就傳 nil)。
func loadAPIGateway(t *testing.T, stackName string, extra map[string]string) *environmentView {
	t.Helper()
	return loadEnvironmentView(t, APIGatewayTemplate, stackName, extra)
}

// resourceIDsOfType 回傳模板裡 (不論條件是否成立) 指定類型的全部資源邏輯名稱，已排序。
func resourceIDsOfType(tpl *contract.Template, resourceType string) []string {
	var ids []string
	for logicalID, resource := range tpl.Resources {
		if resource.Type == resourceType {
			ids = append(ids, logicalID)
		}
	}
	slices.Sort(ids)
	return ids
}

// requireResourceCondition 確認模板裡某個資源的 Condition 欄位等於 want (空字串代表沒有條件)。
func requireResourceCondition(t *testing.T, view *environmentView, logicalID, want string) {
	t.Helper()
	if got := view.Template.Resources[logicalID].Condition; got != want {
		t.Errorf("%s：資源 %s 的 Condition 應為 %q，實際是 %q", view.Name, logicalID, want, got)
	}
}

// requireImportedFunctionArn 確認資源的某個屬性 (整合的 IntegrationUri 或呼叫權限的 FunctionName)
// 寫成 Fn::ImportValue 加上 !Sub "${Environment}-<exportSuffix>"：以匯入取得函式 ARN，環境名稱不寫死。
func requireImportedFunctionArn(t *testing.T, what string, resource contract.Resource, property, exportSuffix string) {
	t.Helper()
	raw, found := contract.Lookup(resource.Properties, property)
	if !found {
		t.Errorf("%s 沒有 %s", what, property)
		return
	}
	imported, isFunction := contract.AsIntrinsic(raw)
	if !isFunction || imported.Name != "Fn::ImportValue" {
		t.Errorf("%s 的 %s (第 %d 行) 應該寫成 Fn::ImportValue：函式 ARN 一律匯入、不自己組合", what, property, raw.Line)
		return
	}
	name, isFunction := contract.AsIntrinsic(imported.Args)
	if !isFunction || name.Name != "Fn::Sub" || name.Args.Kind != yaml.ScalarNode || name.Args.Value != "${Environment}-"+exportSuffix {
		t.Errorf("%s 的 %s (第 %d 行) 匯入的名稱應該寫成 !Sub \"${Environment}-%s\"", what, property, raw.Line, exportSuffix)
	}
}

// corsList 回傳 API 的 CorsConfiguration 底下某個清單屬性 (AllowMethods 或 AllowHeaders) 實際的內容。
// 模板把它們寫成 Fn::FindInMap，查到的是 Mappings 裡的字串清單；helpers_test.go 的化簡只支援純文字的對照值，
// 遇到清單會得到空字串，所以這裡自己查表。屬性直接寫成清單時也能處理。
func corsList(t *testing.T, view *environmentView, property string) []string {
	t.Helper()
	cors, found := contract.Lookup(view.Active[httpAPIID].Properties, "CorsConfiguration")
	if !found {
		t.Fatalf("%s：API 的 Properties 沒有 CorsConfiguration", view.Name)
	}
	resolved, err := contract.Resolve(cors, view.Conditions)
	if err != nil {
		t.Fatalf("%s：化簡 CorsConfiguration 失敗：%v", view.Name, err)
	}
	node, found := contract.Lookup(resolved, property)
	if !found {
		t.Fatalf("%s：CorsConfiguration 沒有 %s", view.Name, property)
	}

	if lookup, isFunction := contract.AsIntrinsic(node); isFunction && lookup.Name == "Fn::FindInMap" {
		if lookup.Args.Kind != yaml.SequenceNode || len(lookup.Args.Content) != 3 {
			t.Fatalf("%s：CorsConfiguration 的 %s 的 Fn::FindInMap 需要剛好 3 個運算元 (第 %d 行)", view.Name, property, lookup.Args.Line)
		}
		keys := make([]string, 0, len(lookup.Args.Content))
		for _, operand := range lookup.Args.Content {
			rendered, err := view.renderResolved(operand)
			if err != nil {
				t.Fatalf("%s：化簡 CorsConfiguration 的 %s 的 Fn::FindInMap 運算元失敗：%v", view.Name, property, err)
			}
			text, isText := rendered.(string)
			if !isText {
				t.Fatalf("%s：CorsConfiguration 的 %s 的 Fn::FindInMap 運算元必須化簡成字串 (第 %d 行)", view.Name, property, operand.Line)
			}
			keys = append(keys, text)
		}
		mapped, err := view.Template.FindInMap(keys[0], keys[1], keys[2])
		if err != nil {
			t.Fatalf("%s：查 CorsConfiguration 的 %s 對應的 Mappings 失敗：%v", view.Name, property, err)
		}
		return collectStrings(mapped)
	}

	rendered, err := view.renderResolved(node)
	if err != nil {
		t.Fatalf("%s：化簡 CorsConfiguration 的 %s 失敗：%v", view.Name, property, err)
	}
	items, isList := asStringList(rendered)
	if !isList {
		t.Fatalf("%s：CorsConfiguration 的 %s 應為字串清單，實際是 %s", view.Name, property, describeValue(rendered))
	}
	return items
}

// requireCors 確認 API 的 CORS 設定剛好是 AllowOrigins、AllowMethods、AllowHeaders 三項 (沒有 MaxAge、ExposeHeaders 等)，
// 而且實際的內容等於 origins、methods 與 headers。
func requireCors(t *testing.T, view *environmentView, origins, methods, headers []string) {
	t.Helper()
	what := view.Name + " 的 CorsConfiguration"
	cors := mustObject(t, what, mustDig(t, view.Name+" 的 API", view.properties(t, httpAPIID), "CorsConfiguration"))
	requireFieldNames(t, what, cors, "AllowHeaders", "AllowMethods", "AllowOrigins")
	requireStrings(t, what+" 的 AllowOrigins", cors["AllowOrigins"], origins...)
	requireEqual(t, what+" 的 AllowMethods", corsList(t, view, "AllowMethods"), methods)
	requireEqual(t, what+" 的 AllowHeaders", corsList(t, view, "AllowHeaders"), headers)
}

// requireAPIConditions 確認 trueNames 列出的條件都有宣告且成立，其餘的條件一律不成立；
// 所以新增條件時要同步更新呼叫端的清單。
func requireAPIConditions(t *testing.T, view *environmentView, trueNames []string) {
	t.Helper()
	for _, name := range trueNames {
		if _, declared := view.Template.Conditions[name]; !declared {
			t.Errorf("%s：模板沒有宣告條件 %s", view.Name, name)
		}
	}
	for name, got := range view.Conditions {
		if want := slices.Contains(trueNames, name); got != want {
			t.Errorf("%s：條件 %s 應為 %t，實際是 %t", view.Name, name, want, got)
		}
	}
}

// TestAPIGatewayResourceSet 確認各環境與開關組合下建立的資源：API、stage 與每條路由的路由、整合、呼叫權限，不多也不少，
// 每個資源的類型符合預期，而且三個路由資源帶的 Condition 符合路由規則。
func TestAPIGatewayResourceSet(t *testing.T) {
	for _, tc := range apiGatewayCases {
		t.Run(tc.Name, func(t *testing.T) {
			view := loadAPIGateway(t, tc.Stack, tc.Extra)
			requireEqual(t, tc.Name+" 實際建立的資源", slices.Sorted(maps.Keys(view.Active)), tc.resourceIDs())

			wantTypes := map[string]string{httpAPIID: apiResourceType, apiStageID: stageResourceType}
			for _, rule := range tc.Routes {
				wantTypes[rule.RouteID] = routeResourceType
				wantTypes[rule.IntegrationID] = integrationResourceType
				wantTypes[rule.PermissionID] = permissionResourceType
				requireResourceCondition(t, view, rule.RouteID, rule.Condition)
				requireResourceCondition(t, view, rule.IntegrationID, rule.Condition)
				requireResourceCondition(t, view, rule.PermissionID, rule.Condition)
			}
			for logicalID, wantType := range wantTypes {
				if resource, found := view.Active[logicalID]; found && resource.Type != wantType {
					t.Errorf("%s：資源 %s 的類型應為 %s，實際是 %s", tc.Name, logicalID, wantType, resource.Type)
				}
			}
			requireResourceCondition(t, view, httpAPIID, "")
			requireResourceCondition(t, view, apiStageID, "")
		})
	}
}

// TestAPIGatewayParametersDeclared 確認模板的關鍵參數：Environment 只接受 test 與 prod、EnableAiParser 沒有預設值
// (每次部署都要明確傳入)、兩個名稱參數預設為空字串 (測試環境由 stack 名稱或環境名稱衍生)、受保護的網頁來源不回顯且預設為空字串；
// 4.2 到 4.3 之間的過渡參數 EnableConsoleTriggerRoute 預設為 false (只有正式參數檔開啟)，4.3 會移除它。
func TestAPIGatewayParametersDeclared(t *testing.T) {
	tpl := loadAPIGateway(t, apiGatewayStackTest, nil).Template

	environment, declared := tpl.Parameters["Environment"]
	if !declared {
		t.Fatal("模板應該宣告參數 Environment")
	}
	requireEqual(t, "Environment 的 AllowedValues", environment.AllowedValues, []string{"test", "prod"})
	if environment.Default != nil {
		t.Errorf("Environment 不應該有預設值 (每次部署都要明確傳入)，實際是 %q", *environment.Default)
	}

	enableAiParser, declared := tpl.Parameters["EnableAiParser"]
	if !declared {
		t.Fatal("模板應該宣告參數 EnableAiParser")
	}
	requireEqual(t, "EnableAiParser 的 AllowedValues", enableAiParser.AllowedValues, []string{"true", "false"})
	if enableAiParser.Default != nil {
		t.Errorf("EnableAiParser 不應該有預設值 (每次部署都要明確傳入)，實際是 %q", *enableAiParser.Default)
	}

	// EnableConsoleTriggerRoute 是 4.2 到 4.3 之間的過渡參數 (4.3 移除)：只有正式參數檔寫 true，
	// 預設為 false，所以測試環境不給值也不會建立 ANY 路由。
	enableConsoleTriggerRoute, declared := tpl.Parameters["EnableConsoleTriggerRoute"]
	if !declared {
		t.Fatal("模板應該宣告參數 EnableConsoleTriggerRoute")
	}
	requireEqual(t, "EnableConsoleTriggerRoute 的 AllowedValues", enableConsoleTriggerRoute.AllowedValues, []string{"true", "false"})
	if enableConsoleTriggerRoute.Default == nil || *enableConsoleTriggerRoute.Default != "false" {
		t.Error("EnableConsoleTriggerRoute 的預設值應為 false (沒有明確開啟的環境不建立 ANY 路由)")
	}

	for _, name := range []string{"ApiName", "StageName"} {
		parameter, declared := tpl.Parameters[name]
		if !declared {
			t.Errorf("模板應該宣告參數 %s", name)
			continue
		}
		if parameter.Default == nil || *parameter.Default != "" {
			t.Errorf("%s 的預設值應為空字串 (測試環境不給值，名稱由衍生而來)", name)
		}
	}

	origin, declared := tpl.Parameters["WebOrigin"]
	if !declared {
		t.Fatal("模板應該宣告參數 WebOrigin")
	}
	if !origin.NoEcho {
		t.Error("WebOrigin 是受保護的值，應該設 NoEcho: true")
	}
	if origin.Default == nil || *origin.Default != "" {
		t.Error("WebOrigin 的預設值應為空字串 (正式環境不給值)")
	}
}

// TestAPIGatewayParameterFiles 確認兩個參數檔：只含模板宣告的參數、不含受保護的網頁來源，
// Environment 與檔名相符，EnableAiParser 測試為 true、正式為 false；
// 正式參數檔寫出盤點到的既有 API 名稱與 stage 名稱，測試參數檔不寫名稱 (由 stack 名稱與環境名稱衍生)。
// 4.2 到 4.3 之間，正式參數檔另外有過渡參數 EnableConsoleTriggerRoute 為 true (保留正式現況的 ANY 路由)，
// 測試參數檔不寫它 (預設 false)；4.3 移除 ANY 路由時，這一行要跟著刪除。
func TestAPIGatewayParameterFiles(t *testing.T) {
	wantValues := map[string][][2]string{
		apiGatewayStackTest: {
			{"Environment", "test"},
			{"EnableAiParser", "true"},
		},
		apiGatewayStackProd: {
			{"Environment", "prod"},
			{"EnableAiParser", "false"},
			{"EnableConsoleTriggerRoute", "true"},
			{"ApiName", prodAPIName},
			{"StageName", prodStageName},
		},
	}

	for _, stack := range apiGatewayStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadAPIGateway(t, stack, nil)
			for name := range view.Given {
				if _, declared := view.Template.Parameters[name]; !declared {
					t.Errorf("%s 的參數檔含有模板沒宣告的參數 %s", stack, name)
				}
			}
			if _, found := view.Given["WebOrigin"]; found {
				t.Errorf("%s 的參數檔不應該含有 WebOrigin：網頁來源是只存在 stack 的受保護值", stack)
			}

			want := wantValues[stack]
			for _, pair := range want {
				got, found := view.Given[pair[0]]
				if !found {
					t.Errorf("%s 的參數檔缺少 %s", stack, pair[0])
					continue
				}
				if got != pair[1] {
					t.Errorf("%s 的參數檔 %s 應為 %q，實際是 %q", stack, pair[0], pair[1], got)
				}
			}
			if len(view.Given) != len(want) {
				t.Errorf("%s 的參數檔應該剛好有 %d 個參數，實際有 %d 個：%q", stack, len(want), len(view.Given), slices.Sorted(maps.Keys(view.Given)))
			}
			if prefix := strings.TrimSuffix(stack, "-api-gateway"); view.Given["Environment"] != prefix {
				t.Errorf("%s 的參數檔 Environment 應與檔名的環境前綴 %q 相同，實際是 %q", stack, prefix, view.Given["Environment"])
			}
		})
	}
}

// TestAPIGatewayConditionsFollowEnvironment 確認每個條件在兩個環境與開關組合下的結果：
// 沒有列在「成立」清單的條件一律必須是不成立，所以新增條件時要同步更新這張表。
// 網頁來源不是任何條件的依據，疊上它不能改變條件的結果。
func TestAPIGatewayConditionsFollowEnvironment(t *testing.T) {
	testTrue := []string{"ThrottleWholeStage", aiParserCondition}
	// consoleTriggerCondition 是 4.2 到 4.3 之間的過渡條件：正式參數檔把 EnableConsoleTriggerRoute 設為 true 才成立，4.3 移除。
	prodTrue := []string{whatsNewCondition, "HasFixedCorsOrigin", "HasApiName", "HasStageName", consoleTriggerCondition}

	requireAPIConditions(t, loadAPIGateway(t, apiGatewayStackTest, nil), testTrue)
	requireAPIConditions(t, loadAPIGateway(t, apiGatewayStackProd, nil), prodTrue)
	requireAPIConditions(t, loadAPIGateway(t, apiGatewayStackTest, map[string]string{"WebOrigin": fakeWebOrigin}), testTrue)
	requireAPIConditions(t, loadAPIGateway(t, apiGatewayStackProd, map[string]string{"EnableAiParser": "true"}), append(slices.Clone(prodTrue), aiParserCondition))
	requireAPIConditions(t, loadAPIGateway(t, apiGatewayStackTest, map[string]string{"EnableAiParser": "false"}), []string{"ThrottleWholeStage"})
	// 過渡期間 (4.2 到 4.3)：正式環境把 EnableConsoleTriggerRoute 改為 false，ANY 路由的條件就不成立，其餘條件不受影響。
	requireAPIConditions(t, loadAPIGateway(t, apiGatewayStackProd, map[string]string{"EnableConsoleTriggerRoute": "false"}), []string{whatsNewCondition, "HasFixedCorsOrigin", "HasApiName", "HasStageName"})
}

// TestAPIGatewayReferenceOnlyFunctionalConditions 確認資源與輸出只引用「以功能命名」的條件：
// 引用的條件都有宣告、條件名稱不含環境名稱 (test、prod)，而且 Fn::Equals 這類比對只寫在 Conditions 區段、不出現在資源裡。
func TestAPIGatewayReferenceOnlyFunctionalConditions(t *testing.T) {
	tpl := loadAPIGateway(t, apiGatewayStackTest, nil).Template

	referenced := make(map[string]bool)
	for logicalID, resource := range tpl.Resources {
		if resource.Condition != "" {
			referenced[resource.Condition] = true
		}
		collectIfConditionNames(resource.Node, referenced)

		functions := make(map[string]bool)
		collectIntrinsicNames(resource.Node, functions)
		for _, comparison := range []string{"Fn::Equals", "Fn::And", "Fn::Or", "Fn::Not", "Condition"} {
			if functions[comparison] {
				t.Errorf("資源 %s 直接使用了 %s：條件的比對只能寫在 Conditions 區段，資源只引用條件名稱", logicalID, comparison)
			}
		}
	}
	for _, output := range tpl.Outputs {
		if output.Condition != "" {
			referenced[output.Condition] = true
		}
		collectIfConditionNames(output.Value, referenced)
	}

	for _, name := range slices.Sorted(maps.Keys(referenced)) {
		if _, declared := tpl.Conditions[name]; !declared {
			t.Errorf("資源或輸出引用了沒有宣告的條件 %s", name)
		}
		lowered := strings.ToLower(name)
		for _, environmentName := range []string{"test", "prod"} {
			if strings.Contains(lowered, environmentName) {
				t.Errorf("條件 %s 的名稱含有環境名稱 %s：條件要以功能命名 (例如 ThrottleWholeStage)，不以環境命名", name, environmentName)
			}
		}
	}
}

// TestAPIGatewayProductionApi 確認正式 HTTP API 等於盤點結果 (prod-inventory.md)：
// 名稱、描述、IpAddressType、Environment 標籤與 CORS (來源 *、方法 POST 與 OPTIONS、標頭 content-type)，屬性不多也不少；
// 正式的 CORS 來源固定寫在 Mappings，不受網頁來源參數影響。
func TestAPIGatewayProductionApi(t *testing.T) {
	const what = "正式 API"
	view := loadAPIGateway(t, apiGatewayStackProd, nil)
	api := view.properties(t, httpAPIID)

	requireFieldNames(t, what, api, "CorsConfiguration", "Description", "IpAddressType", "Name", "ProtocolType", "Tags")
	requireString(t, what+" 的 Name", api["Name"], prodAPIName)
	requireString(t, what+" 的 ProtocolType", api["ProtocolType"], "HTTP")
	requireString(t, what+" 的 Description", api["Description"], prodAPIDescription)
	requireString(t, what+" 的 IpAddressType", api["IpAddressType"], "ipv4")
	requireEqual(t, what+" 的 Tags", api["Tags"], map[string]any{"Environment": "prod"})
	requireCors(t, view, []string{"*"}, []string{"POST", "OPTIONS"}, []string{"content-type"})

	// 正式環境不使用網頁來源參數：就算額外傳入，CORS 來源仍是固定的 *。
	withOrigin := loadAPIGateway(t, apiGatewayStackProd, map[string]string{"WebOrigin": fakeWebOrigin})
	requireCors(t, withOrigin, []string{"*"}, []string{"POST", "OPTIONS"}, []string{"content-type"})
}

// TestAPIGatewayTestEnvironmentApi 確認測試 HTTP API：名稱由 stack 名稱衍生 (不寫死)、描述、Environment 標籤，
// CORS 的來源取自受保護的網頁來源參數 (不寫在模板)、方法只有 POST、標頭含 idempotency-key。
func TestAPIGatewayTestEnvironmentApi(t *testing.T) {
	const what = "測試 API"
	view := loadAPIGateway(t, apiGatewayStackTest, map[string]string{"WebOrigin": fakeWebOrigin})
	api := view.properties(t, httpAPIID)

	requireFieldNames(t, what, api, "CorsConfiguration", "Description", "IpAddressType", "Name", "ProtocolType", "Tags")
	requireString(t, what+" 的 Name", api["Name"], testDerivedAPIName)
	requireString(t, what+" 的 ProtocolType", api["ProtocolType"], "HTTP")
	requireString(t, what+" 的 Description", api["Description"], testAPIDescription)
	requireString(t, what+" 的 IpAddressType", api["IpAddressType"], "ipv4")
	requireEqual(t, what+" 的 Tags", api["Tags"], map[string]any{"Environment": "test"})
	requireCors(t, view, []string{fakeWebOrigin}, []string{"POST"}, []string{"content-type", "idempotency-key"})

	// 模板本身不能寫出任何網站來源：測試的來源只能來自參數，Mappings 裡測試列的固定來源是空字串。
	testOrigin, err := view.Template.FindInMap("EnvironmentSettings", "test", "CorsAllowOrigin")
	if err != nil {
		t.Fatalf("查測試環境的 CorsAllowOrigin 失敗：%v", err)
	}
	if testOrigin.Value != "" {
		t.Errorf("測試環境的 Mappings 不應該寫固定的 CORS 來源 (來源是受保護的參數)，實際是 %q", testOrigin.Value)
	}
}

// TestAPIGatewayRoutesIntegrationsAndPermissions 確認每條路由、它專屬的整合與呼叫權限，屬性剛好等於預期，不多也不少：
// 整合是 AWS_PROXY、POST、payload 格式 2.0、逾時 30000 毫秒、整合位址是匯入的函式 ARN 本身；
// 呼叫權限的 SourceArn 是「<API>/*/*/<路徑>」而且沒有 SourceAccount (正式現況)；路由的 Target 指向自己的整合，並等呼叫權限建好才建立。
func TestAPIGatewayRoutesIntegrationsAndPermissions(t *testing.T) {
	for _, tc := range apiGatewayCases {
		t.Run(tc.Name, func(t *testing.T) {
			view := loadAPIGateway(t, tc.Stack, tc.Extra)
			environment := view.Effective["Environment"]

			for _, rule := range tc.Routes {
				routeWhat := tc.Name + " 的路由 " + rule.RouteID
				route := view.properties(t, rule.RouteID)
				requireFieldNames(t, routeWhat, route, "ApiId", "RouteKey", "Target")
				requireString(t, routeWhat+" 的 ApiId", route["ApiId"], "${"+httpAPIID+"}")
				requireString(t, routeWhat+" 的 RouteKey", route["RouteKey"], rule.RouteKey)
				requireString(t, routeWhat+" 的 Target", route["Target"], "integrations/${"+rule.IntegrationID+"}")
				requireEqual(t, routeWhat+" 的 DependsOn", view.Active[rule.RouteID].DependsOn, []string{rule.PermissionID})

				integrationWhat := tc.Name + " 的整合 " + rule.IntegrationID
				integration := view.properties(t, rule.IntegrationID)
				requireFieldNames(t, integrationWhat, integration, "ApiId", "IntegrationMethod", "IntegrationType", "IntegrationUri", "PayloadFormatVersion", "TimeoutInMillis")
				requireString(t, integrationWhat+" 的 ApiId", integration["ApiId"], "${"+httpAPIID+"}")
				requireString(t, integrationWhat+" 的 IntegrationType", integration["IntegrationType"], "AWS_PROXY")
				requireString(t, integrationWhat+" 的 IntegrationMethod", integration["IntegrationMethod"], "POST")
				requireString(t, integrationWhat+" 的 PayloadFormatVersion", integration["PayloadFormatVersion"], "2.0")
				requireString(t, integrationWhat+" 的 TimeoutInMillis", integration["TimeoutInMillis"], "30000")
				requireEqual(t, integrationWhat+" 的 IntegrationUri", integration["IntegrationUri"], map[string]any{"Fn::ImportValue": environment + "-" + rule.FunctionExport})
				requireImportedFunctionArn(t, integrationWhat, view.Active[rule.IntegrationID], "IntegrationUri", rule.FunctionExport)

				permissionWhat := tc.Name + " 的呼叫權限 " + rule.PermissionID
				permission := view.properties(t, rule.PermissionID)
				requireFieldNames(t, permissionWhat, permission, "Action", "FunctionName", "Principal", "SourceArn")
				requireString(t, permissionWhat+" 的 Action", permission["Action"], lambdaInvokeAction)
				requireString(t, permissionWhat+" 的 Principal", permission["Principal"], apiGatewayPrincipal)
				requireString(t, permissionWhat+" 的 SourceArn", permission["SourceArn"], executeAPIArnPrefix+"${"+httpAPIID+"}/*/*"+rule.Path)
				requireEqual(t, permissionWhat+" 的 FunctionName", permission["FunctionName"], map[string]any{"Fn::ImportValue": environment + "-" + rule.FunctionExport})
				requireImportedFunctionArn(t, permissionWhat, view.Active[rule.PermissionID], "FunctionName", rule.FunctionExport)
			}
		})
	}
}

// TestAPIGatewayRoutesAreSelfConsistent 不看預期的清單，直接從模板的內容確認路由、整合與呼叫權限彼此一致：
// 每條路由只有 POST 方法 (沒有 ANY 這類萬用路由，唯一的特例是 4.2 到 4.3 之間只在正式環境出現的 apiConsoleTriggerRoute，4.3 移除它時也移除特例)、
// Target 指向一個整合、剛好依賴一個呼叫權限；
// 呼叫權限的 SourceArn 以路由的路徑結尾 (stage 與方法用萬用字元)、被授權的函式就是整合指向的函式；
// 每個整合與呼叫權限都只屬於一條路由，不共用，也沒有沒人使用的整合或權限。
func TestAPIGatewayRoutesAreSelfConsistent(t *testing.T) {
	for _, tc := range apiGatewayCases {
		t.Run(tc.Name, func(t *testing.T) {
			view := loadAPIGateway(t, tc.Stack, tc.Extra)
			integrationOwners := make(map[string]string)
			permissionOwners := make(map[string]string)

			for _, routeID := range slices.Sorted(maps.Keys(view.Active)) {
				route := view.Active[routeID]
				if route.Type != routeResourceType {
					continue
				}
				properties := view.properties(t, routeID)

				routeKey, _ := properties["RouteKey"].(string)
				method, path, hasPath := strings.Cut(routeKey, " ")
				// 過渡特例 (4.3 移除)：只有 ConsoleTriggerRoute 這個邏輯名稱、RouteKey 又完全等於預期的 ANY 路由時，才可以不是 POST。
				isConsoleTrigger := routeID == apiConsoleTriggerRoute.RouteID && routeKey == apiConsoleTriggerRoute.RouteKey
				if (method != "POST" && !isConsoleTrigger) || !hasPath || !strings.HasPrefix(path, "/") {
					t.Errorf("%s：路由 %s 的 RouteKey %q 應該是「POST /路徑」，只有 POST 方法，不能是 ANY 這類萬用路由 (唯一的過渡特例是 %s)", tc.Name, routeID, routeKey, apiConsoleTriggerRoute.RouteKey)
					continue
				}

				target, _ := properties["Target"].(string)
				integrationID := strings.TrimSuffix(strings.TrimPrefix(target, "integrations/${"), "}")
				if integration, found := view.Active[integrationID]; !found || integration.Type != integrationResourceType {
					t.Errorf("%s：路由 %s 的 Target %q 沒有指向模板裡實際建立的整合", tc.Name, routeID, target)
					continue
				}

				var permissionIDs []string
				for _, dependency := range route.DependsOn {
					if dependent, found := view.Active[dependency]; found && dependent.Type == permissionResourceType {
						permissionIDs = append(permissionIDs, dependency)
					}
				}
				if len(permissionIDs) != 1 {
					t.Errorf("%s：路由 %s 應該剛好依賴 1 個呼叫權限 (等權限建好才上線)，實際是 %q", tc.Name, routeID, permissionIDs)
					continue
				}
				permissionID := permissionIDs[0]

				integrationUri := view.properties(t, integrationID)["IntegrationUri"]
				permission := view.properties(t, permissionID)
				requireEqual(t, tc.Name+" 的路由 "+routeID+" 的呼叫權限所授權的函式應該就是整合指向的函式", permission["FunctionName"], integrationUri)
				requireString(t, tc.Name+" 的路由 "+routeID+" 的呼叫權限 SourceArn", permission["SourceArn"], executeAPIArnPrefix+"${"+httpAPIID+"}/*/*"+path)

				if owner, used := integrationOwners[integrationID]; used {
					t.Errorf("%s：整合 %s 同時被路由 %s 與 %s 使用，每條路由應該有自己的整合", tc.Name, integrationID, owner, routeID)
				}
				integrationOwners[integrationID] = routeID
				if owner, used := permissionOwners[permissionID]; used {
					t.Errorf("%s：呼叫權限 %s 同時被路由 %s 與 %s 使用，每條路由應該有自己的呼叫權限", tc.Name, permissionID, owner, routeID)
				}
				permissionOwners[permissionID] = routeID
			}

			for _, logicalID := range slices.Sorted(maps.Keys(view.Active)) {
				switch view.Active[logicalID].Type {
				case integrationResourceType:
					if _, used := integrationOwners[logicalID]; !used {
						t.Errorf("%s：整合 %s 沒有任何路由使用", tc.Name, logicalID)
					}
				case permissionResourceType:
					if _, used := permissionOwners[logicalID]; !used {
						t.Errorf("%s：呼叫權限 %s 沒有任何路由使用", tc.Name, logicalID)
					}
				}
			}
		})
	}
}

// TestAPIGatewayProductionStage 確認正式 stage 等於盤點結果：名稱 default、自動部署、描述、開啟詳細指標、
// 沒有節流設定，並帶 Environment 標籤，屬性不多也不少。
func TestAPIGatewayProductionStage(t *testing.T) {
	const what = "正式 stage"
	view := loadAPIGateway(t, apiGatewayStackProd, nil)
	stage := view.properties(t, apiStageID)

	requireFieldNames(t, what, stage, "ApiId", "AutoDeploy", "DefaultRouteSettings", "Description", "StageName", "Tags")
	requireString(t, what+" 的 ApiId", stage["ApiId"], "${"+httpAPIID+"}")
	requireString(t, what+" 的 StageName", stage["StageName"], prodStageName)
	requireString(t, what+" 的 AutoDeploy", stage["AutoDeploy"], "true")
	requireString(t, what+" 的 Description", stage["Description"], prodStageDescription)
	requireEqual(t, what+" 的 Tags", stage["Tags"], map[string]any{"Environment": "prod"})

	settings := mustObject(t, what+" 的 DefaultRouteSettings", stage["DefaultRouteSettings"])
	requireFieldNames(t, what+" 的 DefaultRouteSettings", settings, "DetailedMetricsEnabled")
	requireString(t, what+" 的 DetailedMetricsEnabled", settings["DetailedMetricsEnabled"], "true")
}

// TestAPIGatewayTestEnvironmentStage 確認測試 stage：名稱取自環境名稱 (test)、自動部署、描述、不開詳細指標，
// 整個 stage 節流為每秒 2 個請求、突發 5 個 (寫在模板)，並帶 Environment 標籤。
func TestAPIGatewayTestEnvironmentStage(t *testing.T) {
	const what = "測試 stage"
	view := loadAPIGateway(t, apiGatewayStackTest, nil)
	stage := view.properties(t, apiStageID)

	requireFieldNames(t, what, stage, "ApiId", "AutoDeploy", "DefaultRouteSettings", "Description", "StageName", "Tags")
	requireString(t, what+" 的 ApiId", stage["ApiId"], "${"+httpAPIID+"}")
	requireString(t, what+" 的 StageName", stage["StageName"], testStageName)
	requireString(t, what+" 的 AutoDeploy", stage["AutoDeploy"], "true")
	requireString(t, what+" 的 Description", stage["Description"], testStageDescription)
	requireEqual(t, what+" 的 Tags", stage["Tags"], map[string]any{"Environment": "test"})

	settings := mustObject(t, what+" 的 DefaultRouteSettings", stage["DefaultRouteSettings"])
	requireFieldNames(t, what+" 的 DefaultRouteSettings", settings, "DetailedMetricsEnabled", "ThrottlingBurstLimit", "ThrottlingRateLimit")
	requireString(t, what+" 的 DetailedMetricsEnabled", settings["DetailedMetricsEnabled"], "false")
	requireString(t, what+" 的 ThrottlingRateLimit", settings["ThrottlingRateLimit"], "2")
	requireString(t, what+" 的 ThrottlingBurstLimit", settings["ThrottlingBurstLimit"], "5")
}

// TestAPIGatewayStageDependsOnlyOnUnconditionalRoutes 確認 stage 的 DependsOn 只含沒有條件的路由、而且至少有一條，
// 並且剛好是模板裡全部沒有條件的路由：帶條件的路由 (條件不成立時不存在) 不能被無條件的 stage 依賴，
// 否則 CloudFormation 會以「Unresolved resource dependencies」拒絕模板；至少依賴一條一定存在的路由，stage 建好時才已有路由。
func TestAPIGatewayStageDependsOnlyOnUnconditionalRoutes(t *testing.T) {
	tpl := loadAPIGateway(t, apiGatewayStackTest, nil).Template
	stage := tpl.Resources[apiStageID]

	if len(stage.DependsOn) == 0 {
		t.Error("stage 的 DependsOn 至少要有一條一定會建立的路由，確保 stage 建好時已有路由")
	}
	for _, dependency := range stage.DependsOn {
		resource, found := tpl.Resources[dependency]
		if !found || resource.Type != routeResourceType {
			t.Errorf("stage 的 DependsOn 含有 %s，它不是這份模板定義的路由", dependency)
			continue
		}
		if resource.Condition != "" {
			t.Errorf("stage 的 DependsOn 含有帶條件 %s 的路由 %s：條件不成立時路由不存在，CloudFormation 會拒絕這份模板", resource.Condition, dependency)
		}
	}

	var unconditional []string
	for _, logicalID := range resourceIDsOfType(tpl, routeResourceType) {
		if tpl.Resources[logicalID].Condition == "" {
			unconditional = append(unconditional, logicalID)
		}
	}
	requireEqual(t, "stage 的 DependsOn", slices.Sorted(slices.Values(stage.DependsOn)), unconditional)
}

// spectra-scenario: infrastructure-environments / Keep Go resources out of the shared templates
func TestAPIGatewayAiResourcesOnlyWhenAiParserEnabled(t *testing.T) {
	tpl := loadAPIGateway(t, apiGatewayStackTest, nil).Template

	// 模板本身不含任何 Go 函式、角色、日誌群組或 Anthropic secret 權限：這些屬於 AI 解析器模板。
	for logicalID, resource := range tpl.Resources {
		for _, forbidden := range []string{"AWS::Lambda::Function", "AWS::IAM::", "AWS::Logs::", "AWS::SecretsManager::", "AWS::ECR::"} {
			if strings.HasPrefix(resource.Type, forbidden) {
				t.Errorf("資源 %s 的類型 %s 不能放進 API Gateway 模板：函式、角色、日誌群組與 secret 屬於各自的模板", logicalID, resource.Type)
			}
		}
	}
	for _, text := range collectStrings(tpl.Document) {
		lowered := strings.ToLower(text)
		for _, word := range []string{"anthropic", "secretsmanager"} {
			if strings.Contains(lowered, word) {
				t.Errorf("模板含有 %q (出現在 %q)；Anthropic secret 的權限不能放進 API Gateway 模板", word, text)
			}
		}
	}

	// AI 路由、整合與呼叫權限都要帶 AiParserEnabled 條件；任何會匯入 Go 函式 ARN 的資源也都要帶它。
	for _, logicalID := range []string{apiAgentRoute.RouteID, apiAgentRoute.IntegrationID, apiAgentRoute.PermissionID} {
		resource, found := tpl.Resources[logicalID]
		if !found {
			t.Errorf("模板應該定義 AI 資源 %s", logicalID)
			continue
		}
		if resource.Condition != aiParserCondition {
			t.Errorf("AI 資源 %s 的 Condition 應為 %s，實際是 %q", logicalID, aiParserCondition, resource.Condition)
		}
	}
	for logicalID, resource := range tpl.Resources {
		references := slices.ContainsFunc(collectStrings(resource.Node), func(text string) bool {
			return strings.Contains(text, goArnExport)
		})
		if references && resource.Condition != aiParserCondition {
			t.Errorf("資源 %s 匯入了 Go 函式的 ARN，卻沒有帶 %s 條件，實際是 %q", logicalID, aiParserCondition, resource.Condition)
		}
	}

	// 實際建立與否只由 EnableAiParser 決定。
	for _, tc := range apiGatewayCases {
		t.Run(tc.Name, func(t *testing.T) {
			view := loadAPIGateway(t, tc.Stack, tc.Extra)
			wantAi := view.Effective["EnableAiParser"] == "true"
			if got := view.Conditions[aiParserCondition]; got != wantAi {
				t.Errorf("%s：條件 %s 應為 %t，實際是 %t", tc.Name, aiParserCondition, wantAi, got)
			}
			for _, logicalID := range []string{apiAgentRoute.RouteID, apiAgentRoute.IntegrationID, apiAgentRoute.PermissionID} {
				if _, created := view.Active[logicalID]; created != wantAi {
					t.Errorf("%s：AI 資源 %s 的實際建立與否應為 %t (EnableAiParser 為 %q)，實際是 %t", tc.Name, logicalID, wantAi, view.Effective["EnableAiParser"], created)
				}
			}
		})
	}
}

// collectImportValues 走訪節點底下所有節點，把每個 Fn::ImportValue 呼叫記進 found。
func collectImportValues(node *yaml.Node, found *[]contract.Intrinsic) {
	if node == nil {
		return
	}
	if in, isFunction := contract.AsIntrinsic(node); isFunction && in.Name == "Fn::ImportValue" {
		*found = append(*found, in)
	}
	for _, child := range node.Content {
		collectImportValues(child, found)
	}
}

// TestAPIGatewayImportsFollowNamingRule 確認模板匯入的名稱：每個 Fn::ImportValue 都寫成 !Sub "${Environment}-<函式 ARN 的 export 名稱>"，
// 只匯入 Python 與 Go 兩個函式的 ARN，次數剛好是每條路由的整合與呼叫權限各一次，不自己重新推導函式 ARN。
func TestAPIGatewayImportsFollowNamingRule(t *testing.T) {
	tpl := loadAPIGateway(t, apiGatewayStackTest, nil).Template

	var imports []contract.Intrinsic
	collectImportValues(tpl.Document, &imports)

	got := make(map[string]int)
	for _, imported := range imports {
		name, isFunction := contract.AsIntrinsic(imported.Args)
		if !isFunction || name.Name != "Fn::Sub" || name.Args.Kind != yaml.ScalarNode {
			t.Errorf("Fn::ImportValue (第 %d 行) 的名稱應該寫成 !Sub \"${Environment}-<export 名稱>\"", imported.Args.Line)
			continue
		}
		got[name.Args.Value]++
	}

	want := make(map[string]int)
	for _, rule := range apiRoutes {
		// 每條路由的整合與呼叫權限各匯入一次。
		want["${Environment}-"+rule.FunctionExport] += 2
	}
	requireEqual(t, "模板匯入的名稱與次數", got, want)
}

// spectra-scenario: infrastructure-environments / Attach API resources only to the template's own API
func TestAPIGatewayAttachesOnlyToOwnApi(t *testing.T) {
	tpl := loadAPIGateway(t, apiGatewayStackTest, nil).Template

	apiIDs := resourceIDsOfType(tpl, apiResourceType)
	if len(apiIDs) != 1 {
		t.Fatalf("模板應該剛好定義 1 個 HTTP API，實際有 %d 個：%q", len(apiIDs), apiIDs)
	}

	checked := 0
	for _, logicalID := range slices.Sorted(maps.Keys(tpl.Resources)) {
		resource := tpl.Resources[logicalID]
		if resource.Type != routeResourceType && resource.Type != integrationResourceType && resource.Type != stageResourceType {
			continue
		}
		checked++

		raw, found := contract.Lookup(resource.Properties, "ApiId")
		if !found {
			t.Errorf("資源 %s (類型 %s) 沒有 ApiId", logicalID, resource.Type)
			continue
		}
		ref, isFunction := contract.AsIntrinsic(raw)
		if !isFunction || ref.Name != "Ref" || ref.Args.Kind != yaml.ScalarNode {
			t.Errorf("資源 %s (類型 %s) 的 ApiId (第 %d 行) 必須寫成 !Ref 指向同一份模板的 HTTP API", logicalID, resource.Type, raw.Line)
			continue
		}
		if target, exists := tpl.Resources[ref.Args.Value]; !exists || target.Type != apiResourceType {
			t.Errorf("資源 %s (類型 %s) 的 ApiId 指向 %q，它不是這份模板定義的 HTTP API", logicalID, resource.Type, ref.Args.Value)
		}
	}

	// 每條路由有路由與整合兩個資源，再加上 stage；檢查的資源數不到這個數字，代表有資源漏檢查。
	if want := len(apiRoutes)*2 + 1; checked != want {
		t.Errorf("應該檢查 %d 個路由、整合與 stage 資源，實際檢查了 %d 個", want, checked)
	}
}

// TestAPIGatewayOutputsAreNotExported 確認兩個環境的輸出只有 API ID 與 stage 名稱，而且都不 export 也沒有條件：
// 沒有其他 stack 匯入它們，也不讓測試 API 的 ID 經過其他 stack。
func TestAPIGatewayOutputsAreNotExported(t *testing.T) {
	wantOutputs := []struct {
		// name 是輸出名稱。
		name string
		// value 是輸出值化簡後的樣子。
		value string
	}{
		{"ApiId", "${HttpApi}"},
		{"StageName", "${ApiStage}"},
	}

	for _, stack := range apiGatewayStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadAPIGateway(t, stack, nil)
			requireEqual(t, stack+" 的輸出", slices.Sorted(maps.Keys(view.Template.Outputs)), []string{"ApiId", "StageName"})

			for _, want := range wantOutputs {
				output, found := view.Template.Outputs[want.name]
				if !found {
					t.Errorf("%s：缺少輸出 %s", stack, want.name)
					continue
				}
				if output.Condition != "" {
					t.Errorf("%s：輸出 %s 不應該有條件，實際是 %q", stack, want.name, output.Condition)
				}
				if output.ExportName != nil {
					t.Errorf("%s：輸出 %s 不應該 export (沒有匯入方，也不讓測試 API ID 經過其他 stack)", stack, want.name)
				}
				value, err := view.render(output.Value)
				if err != nil {
					t.Fatalf("%s：化簡輸出 %s 的值失敗：%v", stack, want.name, err)
				}
				requireString(t, stack+" 的輸出 "+want.name+" 的值", value, want.value)
			}
		})
	}
}

// TestAPIGatewayDeletionPolicyClassification 確認模板裡每個資源的刪除政策都符合分類表 (見 helpers_test.go 的 deletionClassification)：
// API 與 stage 是 RetainExceptOnCreate 加上 UpdateReplacePolicy 的 Retain，路由、整合與呼叫權限是預設的刪除行為。
func TestAPIGatewayDeletionPolicyClassification(t *testing.T) {
	requireDeletionPolicyClassification(t, loadAPIGateway(t, apiGatewayStackTest, nil).Template)
}

// spectra-scenario: infrastructure-environments / Remove a route with its template definition
func TestAPIGatewayRouteRemovedWithItsDefinition(t *testing.T) {
	tpl := loadAPIGateway(t, apiGatewayStackTest, nil).Template

	seen := make(map[string]bool)
	for _, rule := range apiRoutes {
		wantTypes := []struct {
			// logicalID 是資源的邏輯名稱。
			logicalID string
			// resourceType 是資源預期的類型。
			resourceType string
		}{
			{rule.RouteID, routeResourceType},
			{rule.IntegrationID, integrationResourceType},
			{rule.PermissionID, permissionResourceType},
		}
		for _, want := range wantTypes {
			resource, found := tpl.Resources[want.logicalID]
			if !found {
				t.Errorf("路由 %s 應該有資源 %s", rule.RouteKey, want.logicalID)
				continue
			}
			if resource.Type != want.resourceType {
				t.Errorf("資源 %s 的類型應為 %s，實際是 %s", want.logicalID, want.resourceType, resource.Type)
			}
			// 預設的刪除行為：從模板刪掉路由後更新 stack，路由、整合與呼叫權限都會真的從 AWS 移除，不會留下舊的授權。
			if resource.DeletionPolicy != "" && resource.DeletionPolicy != "Delete" {
				t.Errorf("資源 %s 的 DeletionPolicy 應使用預設的刪除行為，實際是 %q：路由從模板刪掉後必須從 AWS 移除", want.logicalID, resource.DeletionPolicy)
			}
			if resource.UpdateReplacePolicy != "" && resource.UpdateReplacePolicy != "Delete" {
				t.Errorf("資源 %s 的 UpdateReplacePolicy 應使用預設的刪除行為，實際是 %q", want.logicalID, resource.UpdateReplacePolicy)
			}
			// 每條路由有自己專屬的三個資源，沒有和其他路由共用，刪掉一條路由不會影響另一條。
			if seen[want.logicalID] {
				t.Errorf("資源 %s 被多條路由共用，每條路由應該有自己的路由、整合與呼叫權限", want.logicalID)
			}
			seen[want.logicalID] = true
		}
	}

	// 模板裡的路由、整合與呼叫權限不多於預期的清單：沒有不屬於任何路由規則的資源。
	for _, resourceType := range []string{routeResourceType, integrationResourceType, permissionResourceType} {
		for _, logicalID := range resourceIDsOfType(tpl, resourceType) {
			if !seen[logicalID] {
				t.Errorf("資源 %s (類型 %s) 不屬於任何預期的路由，新增路由時請同步更新這個測試", logicalID, resourceType)
			}
		}
	}
}
