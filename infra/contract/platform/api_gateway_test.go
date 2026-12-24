package platform

import (
	"maps"
	"net/url"
	"regexp"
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

// fakeWebOrigin 是測試用的假網站來源，只用來確認「有給網頁來源時 API 才設 CORS」，不是真實的網址。
const fakeWebOrigin = "https://web.example.test"

// testStackWebOrigin 是測試環境 stack 實際使用的網頁來源 (本機預覽與開發固定用 4173 連接埠，見 infra/README.md 參數表的 WebOrigin)，
// 用來確認這個最可能被誤傳進正式環境的值，也不會被正式 API 放行。
const testStackWebOrigin = "http://localhost:4173"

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
	// pythonArnExport 是照片函式 (Python) ARN 的 export 名稱接在「<環境>-」之後的部分：照片函式不接任何 API 路由，任何路由都不能匯入它，這裡只用來在失敗訊息提醒原因。
	pythonArnExport = "PythonFunctionArn"
	// goArnExport 是 Go 函式 ARN 的 export 名稱接在「<環境>-」之後的部分。
	goArnExport = "GoFunctionArn"
	// jobServiceArnExport 是任務查詢函式 ARN 的 export 名稱接在「<環境>-」之後的部分。
	jobServiceArnExport = "JobServiceFunctionArn"
	// packagerArnExport 是打包函式 ARN 的 export 名稱接在「<環境>-」之後的部分。
	packagerArnExport = "PackagerFunctionArn"
	// throttleWholeStageCondition 是只在測試環境成立的條件名稱：整個 stage 節流。
	throttleWholeStageCondition = "ThrottleWholeStage"
	// throttleAiRouteCondition 是只在正式環境成立的條件名稱：只對 AI 路由節流，其他路由維持 stage 的預設設定。
	throttleAiRouteCondition = "ThrottleAiRouteOnly"
)

const (
	// throttleRateLimit 是節流每秒允許的請求數：正式對 AI 路由的 RouteSettings 與測試整個 stage 的節流都是這個值。
	throttleRateLimit = "2"
	// throttleBurstLimit 是節流的突發請求數上限：正式對 AI 路由的 RouteSettings 與測試整個 stage 的節流都是這個值。
	throttleBurstLimit = "5"
)

// aiRouteKey 是 AI 路由的 RouteKey (POST 加路徑)，也是正式 stage 的 RouteSettings 用來設定節流的路由鍵。
// 路徑不寫死在這個測試裡，而是取自 Go 處理器原始碼的常數 agentPhotoPath (讀法見 go_handler_path_test.go)：
// 所以 Go 的路徑與模板的 AI 路由對不上時，用到它的檢查會失敗：Platform CI 與 Backend Go CI 都執行這個套件，
// 只改模板的 PR 在 Platform CD 部署 API Gateway 之前、只改 Go 路徑的 PR 在 Backend Go CD 部署 Go 函式之前就會被擋下。
func aiRouteKey(t *testing.T) string {
	t.Helper()
	return "POST " + goHandlerAgentPath(t)
}

const (
	// prodCorsOrigin 是正式 API 長期允許的 CORS 來源：網站自訂網域的來源 (協定加主機，沒有路徑也沒有結尾斜線)，
	// 不是任何來源 (*)，本機開發用的 localhost 也不放行 (本機改連測試 API)；這是公開資訊，所以直接寫在模板。
	prodCorsOrigin = "https://naver-blog.leoho.app"
	// prodCorsTransitionOrigin 是切換網域期間另外允許的舊來源 (GitHub Pages 的預設網域)；網站確認在自訂網域正常之後就移除。
	prodCorsTransitionOrigin = "https://leoho0722.github.io"
	// prodCorsPreflightMethod 是正式 API 的預檢請求使用的 HTTP 方法，必須出現在允許的方法裡。
	prodCorsPreflightMethod = "OPTIONS"
	// prodCorsGetMethod 是正式 API 的任務查詢與打包狀態查詢路由使用的 HTTP 方法，必須出現在允許的方法裡。
	prodCorsGetMethod = "GET"
	// prodCorsPostMethod 是正式 API 的路由使用的 HTTP 方法，必須出現在允許的方法裡。
	prodCorsPostMethod = "POST"
	// prodCorsContentType 是正式 API 在加入 AI 路由之前就允許的請求標頭 (標頭一律小寫)。
	prodCorsContentType = "content-type"
	// prodCorsIdempotencyKey 是 AI 提交會帶的請求標頭，加入 AI 路由時正式 API 才多允許它 (標頭一律小寫)。
	prodCorsIdempotencyKey = "idempotency-key"
)

// apiGatewayStacks 是 api-gateway 在兩個環境的 stack 名稱，多數檢查要對兩個環境各跑一次。
var apiGatewayStacks = []string{apiGatewayStackTest, apiGatewayStackProd}

var (
	// prodCorsOrigins 是正式 API 目前允許的全部來源，順序與模板相同：自訂網域、切換期間的舊來源。
	prodCorsOrigins = []string{prodCorsOrigin, prodCorsTransitionOrigin}
	// prodCorsMethods 是正式 API 允許的方法，順序與模板的 Mappings 相同：GET、POST、OPTIONS。
	prodCorsMethods = []string{prodCorsGetMethod, prodCorsPostMethod, prodCorsPreflightMethod}
	// testCorsMethods 是測試 API 允許的方法，順序與模板的 Mappings 相同：GET、POST。
	testCorsMethods = []string{prodCorsGetMethod, prodCorsPostMethod}
)

// pathParameterPattern 比對路由路徑裡的路徑參數，例如 {job_id}。
var pathParameterPattern = regexp.MustCompile(`\{[^{}]*\}`)

// sourceArnPath 把路由路徑裡的每個路徑參數換成 *，得到呼叫權限的 SourceArn 應該結尾的路徑：
// 例如 /api/jobs/{job_id} 換成 /api/jobs/*。execute-api 的 ARN 用的是實際請求的路徑 (任務識別碼已經填進去)，
// SourceArn 若寫成字面的 {job_id}，API Gateway 就沒有權限呼叫函式。
func sourceArnPath(path string) string {
	return pathParameterPattern.ReplaceAllString(path, "*")
}

// apiRouteRule 是 API 的一條路由，以及它專屬的整合與呼叫權限：每條路由各有自己的整合與權限，不共用。
// 路由、整合與呼叫權限都不帶 Condition：兩個環境一律建立 (由 TestAPIGatewayResourceSet 檢查)。
type apiRouteRule struct {
	// RouteID 是路由資源的邏輯名稱。
	RouteID string
	// IntegrationID 是這條路由專屬的整合資源的邏輯名稱。
	IntegrationID string
	// PermissionID 是這條路由專屬的呼叫權限資源的邏輯名稱。
	PermissionID string
	// RouteKey 是路由的 RouteKey，格式是「方法 路徑」。
	RouteKey string
	// Path 是路由的路徑，以斜線開頭，可以含路徑參數 (例如 {job_id})；呼叫權限的 SourceArn 以它結尾，但路徑參數要換成 * (見 sourceArnPath)。
	Path string
	// FunctionExport 是整合與權限要匯入的函式 ARN 的 export 名稱，接在「<環境>-」之後。
	FunctionExport string
}

var (
	// apiPhotosRoute 是 POST /api/photos：任務服務函式 (一般任務的提交)，兩個環境都有，沒有條件。
	apiPhotosRoute = apiRouteRule{"PhotosRoute", "PhotosIntegration", "PhotosInvokePermission", "POST /api/photos", "/api/photos", jobServiceArnExport}
	// apiJobStatusRoute 是 GET /api/jobs/{job_id}：任務查詢函式，兩個環境都有，沒有條件。
	apiJobStatusRoute = apiRouteRule{"JobStatusRoute", "JobStatusIntegration", "JobStatusInvokePermission", "GET /api/jobs/{job_id}", "/api/jobs/{job_id}", jobServiceArnExport}
	// apiPackageCreateRoute 是 POST /api/packages：打包函式，兩個環境都有，沒有條件。
	apiPackageCreateRoute = apiRouteRule{"PackageCreateRoute", "PackageCreateIntegration", "PackageCreateInvokePermission", "POST /api/packages", "/api/packages", packagerArnExport}
	// apiPackageStatusRoute 是 GET /api/packages/{package_id}：打包函式 (與 POST /api/packages 同一支)，兩個環境都有，沒有條件。
	apiPackageStatusRoute = apiRouteRule{"PackageStatusRoute", "PackageStatusIntegration", "PackageStatusInvokePermission", "GET /api/packages/{package_id}", "/api/packages/{package_id}", packagerArnExport}
)

// apiAgentRoute 回傳 AI 路由：POST 加上 Go 處理器的路徑 (目前是 /api/photos/agent)，接 Go 函式 (AI 解析器)，兩個環境都有，沒有條件 (沒有關閉 AI 路由的開關)。
// 路由鍵 (aiRouteKey) 與呼叫權限的路徑都取自 Go 處理器原始碼的常數 agentPhotoPath，不寫死；讀不到時測試在這裡失敗。
func apiAgentRoute(t *testing.T) apiRouteRule {
	t.Helper()
	return apiRouteRule{"AiAgentRoute", "AiAgentIntegration", "AiAgentInvokePermission", aiRouteKey(t), goHandlerAgentPath(t), goArnExport}
}

// apiRoutes 回傳模板擁有的全部路由，不多也不少；其中的 AI 路由要讀 Go 處理器的路徑，讀不到時測試在這裡失敗。
func apiRoutes(t *testing.T) []apiRouteRule {
	t.Helper()
	return []apiRouteRule{apiPhotosRoute, apiAgentRoute(t), apiJobStatusRoute, apiPackageCreateRoute, apiPackageStatusRoute}
}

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

// apiGatewayCases 回傳各環境下預期建立的路由：兩個環境各自的參數檔都有模板擁有的全部路由 (沒有任何開關，取代原本「把開關反過來」的組合)，
// 再加上兩個額外給了網頁來源 (受保護的參數) 的組合，確認路由的建立只由環境決定，不受任何其他參數影響。
func apiGatewayCases(t *testing.T) []apiGatewayCase {
	t.Helper()
	routes := apiRoutes(t)
	return []apiGatewayCase{
		{"測試環境", apiGatewayStackTest, nil, routes},
		{"正式環境", apiGatewayStackProd, nil, routes},
		{"測試環境有網頁來源", apiGatewayStackTest, map[string]string{"WebOrigin": fakeWebOrigin}, routes},
		{"正式環境有網頁來源 (正式不使用)", apiGatewayStackProd, map[string]string{"WebOrigin": fakeWebOrigin}, routes},
	}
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

// requireCors 確認 API 的 CORS 設定剛好是 AllowOrigins、AllowMethods、AllowHeaders 三項 (沒有 MaxAge、ExposeHeaders 等)，
// 而且實際的內容等於 origins、methods 與 headers。
// 方法與標頭在模板裡是 Fn::FindInMap，查到的是 Mappings 裡的字串清單，化簡後就是清單，直接比對即可。
func requireCors(t *testing.T, view *environmentView, origins, methods, headers []string) {
	t.Helper()
	what := view.Name + " 的 CorsConfiguration"
	cors := mustObject(t, what, mustDig(t, view.Name+" 的 API", view.properties(t, httpAPIID), "CorsConfiguration"))
	requireFieldNames(t, what, cors, "AllowHeaders", "AllowMethods", "AllowOrigins")
	requireStrings(t, what+" 的 AllowOrigins", cors["AllowOrigins"], origins...)
	requireStrings(t, what+" 的 AllowMethods", cors["AllowMethods"], methods...)
	requireStrings(t, what+" 的 AllowHeaders", cors["AllowHeaders"], headers...)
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

// TestAPIGatewayResourceSet 確認各環境下建立的資源：API、stage 與每條路由的路由、整合、呼叫權限，不多也不少，
// 每個資源的類型符合預期，而且路由、整合與呼叫權限都沒有 Condition。
func TestAPIGatewayResourceSet(t *testing.T) {
	for _, tc := range apiGatewayCases(t) {
		t.Run(tc.Name, func(t *testing.T) {
			view := loadAPIGateway(t, tc.Stack, tc.Extra)
			requireEqual(t, tc.Name+" 實際建立的資源", slices.Sorted(maps.Keys(view.Active)), tc.resourceIDs())

			wantTypes := map[string]string{httpAPIID: apiResourceType, apiStageID: stageResourceType}
			for _, rule := range tc.Routes {
				wantTypes[rule.RouteID] = routeResourceType
				wantTypes[rule.IntegrationID] = integrationResourceType
				wantTypes[rule.PermissionID] = permissionResourceType
				requireResourceCondition(t, view, rule.RouteID, "")
				requireResourceCondition(t, view, rule.IntegrationID, "")
				requireResourceCondition(t, view, rule.PermissionID, "")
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

// TestAPIGatewayParametersDeclared 確認模板的關鍵參數：Environment 只接受 test 與 prod 且沒有預設值 (每次部署都要明確傳入)、
// 兩個名稱參數預設為空字串 (測試環境由 stack 名稱或環境名稱衍生)、受保護的網頁來源不回顯且預設為空字串；
// 而且沒有 AI 解析器的開關參數 EnableAiParser (AI 路由兩個環境一律建立，見 TestPlatformFilesHaveNoAiParserSwitch)。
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

	if _, declared := tpl.Parameters["EnableAiParser"]; declared {
		t.Error("模板不應該宣告參數 EnableAiParser：AI 路由沒有開關，兩個環境一律建立")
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
// Environment 與檔名相符，不含已移除的 EnableAiParser；
// 正式參數檔寫出盤點到的既有 API 名稱與 stage 名稱，測試參數檔不寫名稱 (由 stack 名稱與環境名稱衍生)。
func TestAPIGatewayParameterFiles(t *testing.T) {
	wantValues := map[string][][2]string{
		apiGatewayStackTest: {
			{"Environment", "test"},
		},
		apiGatewayStackProd: {
			{"Environment", "prod"},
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
			if _, found := view.Given["EnableAiParser"]; found {
				t.Errorf("%s 的參數檔不應該含有 EnableAiParser：AI 解析器的開關已經移除", stack)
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

// TestAPIGatewayConditionsFollowEnvironment 確認每個條件在兩個環境下的結果 (測試是整個 stage 節流、正式只對 AI 路由節流)：
// 沒有列在「成立」清單的條件一律必須是不成立，所以新增條件時要同步更新這張表。
// 網頁來源只影響兩個 CORS 相關的條件：HasWebOrigin (有給網頁來源就成立) 與 HasCorsOrigin (有固定來源或有網頁來源就成立)；
// 沒給網頁來源的測試環境這兩個條件都不成立，其餘條件不受網頁來源影響。
func TestAPIGatewayConditionsFollowEnvironment(t *testing.T) {
	testTrue := []string{throttleWholeStageCondition}
	prodTrue := []string{throttleAiRouteCondition, "HasFixedCorsOrigin", "HasCorsOrigin", "HasApiName", "HasStageName"}

	requireAPIConditions(t, loadAPIGateway(t, apiGatewayStackTest, nil), testTrue)
	requireAPIConditions(t, loadAPIGateway(t, apiGatewayStackProd, nil), prodTrue)
	requireAPIConditions(t, loadAPIGateway(t, apiGatewayStackTest, map[string]string{"WebOrigin": ""}), testTrue)
	requireAPIConditions(t, loadAPIGateway(t, apiGatewayStackTest, map[string]string{"WebOrigin": fakeWebOrigin}), append(slices.Clone(testTrue), "HasWebOrigin", "HasCorsOrigin"))
	requireAPIConditions(t, loadAPIGateway(t, apiGatewayStackProd, map[string]string{"WebOrigin": fakeWebOrigin}), append(slices.Clone(prodTrue), "HasWebOrigin"))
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
		contract.CollectIfConditionNames(resource.Node, referenced)

		functions := make(map[string]bool)
		contract.CollectIntrinsicNames(resource.Node, functions)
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
		contract.CollectIfConditionNames(output.Value, referenced)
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
// 名稱、描述、IpAddressType、Environment 標籤與 CORS (來源只有自訂網域與切換期間的舊來源、方法 GET、POST 與 OPTIONS、標頭 content-type 與 idempotency-key)，屬性不多也不少；
// 正式的 CORS 來源固定寫在 Mappings，不受網頁來源參數影響：就算額外傳入網頁來源，來源仍然只有 prodCorsOrigins。
// 標頭的 idempotency-key 是加入 AI 路由時才多允許的 (見 TestAPIGatewayProductionCorsAnswersAiPreflight)，
// 來源是限縮正式 CORS 時才從任何來源改成只有網站自己的來源 (見 TestAPIGatewayProductionCorsRefusesOtherOrigins)，其餘都是盤點結果。
func TestAPIGatewayProductionApi(t *testing.T) {
	// what 是失敗訊息裡指出受檢資源的名稱。
	const what = "正式 API"
	view := loadAPIGateway(t, apiGatewayStackProd, nil)
	api := view.properties(t, httpAPIID)

	requireFieldNames(t, what, api, "CorsConfiguration", "Description", "IpAddressType", "Name", "ProtocolType", "Tags")
	requireString(t, what+" 的 Name", api["Name"], prodAPIName)
	requireString(t, what+" 的 ProtocolType", api["ProtocolType"], "HTTP")
	requireString(t, what+" 的 Description", api["Description"], prodAPIDescription)
	requireString(t, what+" 的 IpAddressType", api["IpAddressType"], "ipv4")
	requireEqual(t, what+" 的 Tags", api["Tags"], map[string]any{"Environment": "prod"})
	requireCors(t, view, prodCorsOrigins, prodCorsMethods, []string{prodCorsContentType, prodCorsIdempotencyKey})

	// 正式環境不使用網頁來源參數：就算額外傳入，CORS 來源仍是固定的 prodCorsOrigins。
	withOrigin := loadAPIGateway(t, apiGatewayStackProd, map[string]string{"WebOrigin": fakeWebOrigin})
	requireCors(t, withOrigin, prodCorsOrigins, prodCorsMethods, []string{prodCorsContentType, prodCorsIdempotencyKey})
}

// TestAPIGatewayTestEnvironmentApi 確認測試 HTTP API：名稱由 stack 名稱衍生 (不寫死)、描述、Environment 標籤，
// CORS 的來源取自受保護的網頁來源參數 (不寫在模板)、方法是 GET 與 POST (GET 給任務查詢與打包狀態查詢)、標頭含 idempotency-key。
func TestAPIGatewayTestEnvironmentApi(t *testing.T) {
	// what 是失敗訊息裡指出受檢資源的名稱。
	const what = "測試 API"
	view := loadAPIGateway(t, apiGatewayStackTest, map[string]string{"WebOrigin": fakeWebOrigin})
	api := view.properties(t, httpAPIID)

	requireFieldNames(t, what, api, "CorsConfiguration", "Description", "IpAddressType", "Name", "ProtocolType", "Tags")
	requireString(t, what+" 的 Name", api["Name"], testDerivedAPIName)
	requireString(t, what+" 的 ProtocolType", api["ProtocolType"], "HTTP")
	requireString(t, what+" 的 Description", api["Description"], testAPIDescription)
	requireString(t, what+" 的 IpAddressType", api["IpAddressType"], "ipv4")
	requireEqual(t, what+" 的 Tags", api["Tags"], map[string]any{"Environment": "test"})
	requireCors(t, view, []string{fakeWebOrigin}, testCorsMethods, []string{"content-type", "idempotency-key"})

	// 模板本身不能寫出任何網站來源：測試的來源只能來自參數，Mappings 裡測試列的兩個固定來源都是空字串。
	for _, key := range []string{"CorsAllowOrigin", "CorsTransitionOrigin"} {
		testOrigin, err := view.Template.FindInMap("EnvironmentSettings", "test", key)
		if err != nil {
			t.Fatalf("查測試環境的 %s 失敗：%v", key, err)
		}
		if testOrigin.Kind != yaml.ScalarNode {
			t.Fatalf("測試環境的 Mappings 的 %s 應為純文字 (空字串)，實際是別種寫法 (第 %d 行)", key, testOrigin.Line)
		}
		if testOrigin.Value != "" {
			t.Errorf("測試環境的 Mappings 的 %s 不應該寫固定的 CORS 來源 (來源是受保護的參數)，實際是 %q", key, testOrigin.Value)
		}
	}
}

// TestAPIGatewayOmitsCorsWithoutWebOrigin 確認測試 API 的 CORS 只在有給網頁來源時才設定：
// 沒給網頁來源 (不傳，或傳空字串) 時，API 的屬性裡沒有 CorsConfiguration，不會送出內容是空字串的來源；
// 給了網頁來源時，AllowOrigins 剛好只有那個來源；正式環境有固定來源，沒給網頁來源也照樣設定 CORS。
func TestAPIGatewayOmitsCorsWithoutWebOrigin(t *testing.T) {
	// what 是失敗訊息裡指出受檢資源的名稱。
	const what = "測試 API"
	withoutOrigin := []struct {
		// name 是案例的說明，也是子測試的名稱。
		name string
		// extra 是額外疊在測試參數檔上的參數值。
		extra map[string]string
	}{
		{"沒有傳入網頁來源", nil},
		{"網頁來源是空字串", map[string]string{"WebOrigin": ""}},
	}
	for _, tc := range withoutOrigin {
		t.Run(tc.name, func(t *testing.T) {
			view := loadAPIGateway(t, apiGatewayStackTest, tc.extra)
			api := view.properties(t, httpAPIID)
			requireFieldNames(t, what, api, "Description", "IpAddressType", "Name", "ProtocolType", "Tags")
			requireKeyMissing(t, what, api, "CorsConfiguration")
		})
	}

	t.Run("有網頁來源", func(t *testing.T) {
		view := loadAPIGateway(t, apiGatewayStackTest, map[string]string{"WebOrigin": fakeWebOrigin})
		requireCors(t, view, []string{fakeWebOrigin}, testCorsMethods, []string{"content-type", "idempotency-key"})
	})

	t.Run("正式環境沒有網頁來源", func(t *testing.T) {
		view := loadAPIGateway(t, apiGatewayStackProd, nil)
		requireCors(t, view, prodCorsOrigins, prodCorsMethods, []string{prodCorsContentType, prodCorsIdempotencyKey})
	})
}

// spectra-scenario: backend-ai-photo-parser / Answer the AI preflight in production
// spectra-scenario: backend-ai-photo-parser / Answer the AI preflight in production / Preflight response headers
//
// TestAPIGatewayProductionCorsAnswersAiPreflight 確認正式 API 由 API Gateway 的 CORS 設定回應 AI 路由的預檢：
// 允許的來源只有自訂網域與切換期間的舊來源 (prodCorsOrigins)、方法 GET、OPTIONS 與 POST、
// 請求標頭 content-type 與 idempotency-key (瀏覽器預檢要求 Content-Type 與 Idempotency-Key 時才會得到允許)；
// 模板沒有任何 OPTIONS 或 ANY 路由 (不論條件是否成立都檢查每一條路由，包含任務查詢與打包的路由)，所以預檢由 API Gateway 直接回應、不會交給 Go 函式，
// Go 也不需要輸出 CORS 標頭。預檢實際回傳 HTTP 204 與標頭是 API Gateway 的行為，需要真實部署才能觀察，
// 這裡只檢查模板設定的來源、方法與標頭。
func TestAPIGatewayProductionCorsAnswersAiPreflight(t *testing.T) {
	view := loadAPIGateway(t, apiGatewayStackProd, nil)
	requireCors(t, view, prodCorsOrigins, prodCorsMethods, []string{prodCorsContentType, prodCorsIdempotencyKey})

	// 預檢針對的 AI 路由實際存在：預檢的路徑對得到一條路由 (只是預檢本身不會進到它)。
	if _, created := view.Active[apiAgentRoute(t).RouteID]; !created {
		t.Errorf("正式環境應該建立 AI 路由 %s", apiAgentRoute(t).RouteID)
	}

	// 兩個環境共用同一份模板；每一條路由 (不論有沒有條件) 的方法都不能是 OPTIONS 或 ANY，否則預檢會被路由接走、不再由 CORS 設定回應。
	routeIDs := resourceIDsOfType(view.Template, routeResourceType)
	if len(routeIDs) == 0 {
		t.Fatal("模板應該定義路由")
	}
	for _, logicalID := range routeIDs {
		raw, found := contract.Lookup(view.Template.Resources[logicalID].Properties, "RouteKey")
		if !found {
			t.Errorf("路由 %s 沒有 RouteKey", logicalID)
			continue
		}
		method, _, _ := strings.Cut(raw.Value, " ")
		if method == prodCorsPreflightMethod || method == "ANY" {
			t.Errorf("路由 %s 的 RouteKey (第 %d 行) 方法是 %q：不能有 OPTIONS 或 ANY 路由，預檢要由 API Gateway 的 CORS 設定回應、不呼叫 Go 函式", logicalID, raw.Line, method)
		}
	}
}

// spectra-scenario: backend-ai-photo-parser / Apply the GitHub Pages origin to the Python routes
// spectra-scenario: backend-ai-photo-parser / Allow GitHub Pages to read the resource routes
//
// TestAPIGatewayProductionCorsCoversPythonRoutes 確認提交路由、AI 路由、任務查詢路由與打包路由允許相同的 CORS：CORS 是整個 API 的設定、不分路由，
// 所以提交路由 (POST /api/photos，任務服務)、AI 路由 (POST /api/photos/agent)、任務查詢路由 (GET /api/jobs/{job_id}) 與兩條打包路由
// (POST /api/packages、GET /api/packages/{package_id}) 允許的來源 (只有 prodCorsOrigins)、方法與標頭都相同；
// 這些路由在正式環境都有建立；CorsConfiguration 的欄位剛好只有來源、方法、標頭三項 (沒有 MaxAge、ExposeHeaders、AllowCredentials 等)，
// 來源剛好等於 prodCorsOrigins、方法剛好是 GET、POST 與 OPTIONS、標頭剛好是 content-type 與 idempotency-key。
// 瀏覽器不預檢的簡單 GET 請求 (沒有自訂標頭) 是否拿到 access-control-allow-origin 是 API Gateway 的行為，需要真實部署才能觀察，
// 這裡只檢查模板設定的來源。
func TestAPIGatewayProductionCorsCoversPythonRoutes(t *testing.T) {
	// what 是失敗訊息裡指出受檢設定的名稱。
	const what = "正式 API 的 CorsConfiguration"
	view := loadAPIGateway(t, apiGatewayStackProd, nil)
	cors := mustObject(t, what, mustDig(t, "正式 API", view.properties(t, httpAPIID), "CorsConfiguration"))

	requireFieldNames(t, what, cors, "AllowHeaders", "AllowMethods", "AllowOrigins")
	requireStrings(t, what+" 的 AllowOrigins (只能是自訂網域與切換期間的舊來源)", cors["AllowOrigins"], prodCorsOrigins...)
	requireStrings(t, what+" 的 AllowMethods", cors["AllowMethods"], prodCorsMethods...)
	requireStrings(t, what+" 的 AllowHeaders", cors["AllowHeaders"], prodCorsContentType, prodCorsIdempotencyKey)

	// CORS 設在整個 API 上，所以每一條路由都套用同一份設定：這裡確認模板擁有的全部路由在正式環境都實際建立。
	for _, rule := range apiRoutes(t) {
		if _, created := view.Active[rule.RouteID]; !created {
			t.Errorf("正式環境應該建立路由 %s (%s)，它才會套用整個 API 的 CORS 設定", rule.RouteKey, rule.RouteID)
		}
	}
}

// spectra-scenario: backend-ai-photo-parser / Refuse other origins in production
// spectra-scenario: backend-ai-photo-parser / Refuse other origins in production / Origins the production API refuses
//
// TestAPIGatewayProductionCorsRefusesOtherOrigins 確認正式 API 的 CORS 設定只放行自訂網域與切換期間的舊來源，沒有留下放行其他來源的空隙：
// Mappings 的兩個正式固定來源 (CorsAllowOrigin、CorsTransitionOrigin) 都必須是純文字，而且是瀏覽器會送出的那種來源 (由 browserOriginProblem 檢查：
// 不含 *、以小寫的 https:// 開頭、主機全小寫、沒有帳號密碼、連接埠、路徑、結尾斜線、問號或井號；
// 瀏覽器送出的來源只有協定加主機，多任何一個字元就永遠對不上)，而且分別剛好等於 prodCorsOrigin 與 prodCorsTransitionOrigin；
// 正式 HttpApi 的 CorsConfiguration.AllowOrigins 剛好只有這兩個元素，
// 而且 spec 範例列出的其他來源 (http://localhost:5173、http://localhost:4173、https://other.example) 逐一確認不在清單裡；
// 沒有傳入網頁來源、額外傳入假的網頁來源、額外傳入測試環境實際的網頁來源 (網頁來源是測試用的受保護參數，正式不使用)，結果都一樣。
// 實際上「這些來源的預檢拿不到 access-control-allow-origin」是 API Gateway 的行為，需要真實部署才能觀察，這裡只檢查模板的設定。
func TestAPIGatewayProductionCorsRefusesOtherOrigins(t *testing.T) {
	// why 是來源檢查失敗時共用的原因說明，讓看到失敗訊息的人知道為什麼不能放寬。
	const why = "正式 API 只能允許自訂網域與切換期間的舊來源，不能是 *、http:// 或帶連接埠、路徑、結尾斜線、問號、井號的來源：任何網站都能借訪客的瀏覽器呼叫並讀取結果，寫錯格式則會擋掉自己的網站"

	// 第一部分：Mappings 的正式固定來源，直接檢查模板裡寫的文字 (還沒經過任何化簡)。
	view := loadAPIGateway(t, apiGatewayStackProd, nil)
	fixedOrigins := []struct {
		// key 是 Mappings 裡的鍵。
		key string
		// want 是這個鍵應有的來源。
		want string
	}{
		{"CorsAllowOrigin", prodCorsOrigin},
		{"CorsTransitionOrigin", prodCorsTransitionOrigin},
	}
	for _, fixed := range fixedOrigins {
		// mappingWhat 是這個固定來源在失敗訊息裡的名稱。
		mappingWhat := "Mappings 的正式 " + fixed.key
		fixedOrigin, err := view.Template.FindInMap("EnvironmentSettings", "prod", fixed.key)
		if err != nil {
			t.Fatalf("查正式環境的 %s 失敗：%v", fixed.key, err)
		}
		if fixedOrigin.Kind != yaml.ScalarNode {
			t.Fatalf("%s 應為純文字，實際是別種寫法 (第 %d 行)：%s", mappingWhat, fixedOrigin.Line, why)
		}
		origin := fixedOrigin.Value
		if problem := browserOriginProblem(origin); problem != "" {
			t.Errorf("%s %q (第 %d 行) 不是瀏覽器會送出的來源，%s：%s", mappingWhat, origin, fixedOrigin.Line, problem, why)
		}
		if origin != fixed.want {
			t.Errorf("%s 應為 %q，實際是 %q：%s", mappingWhat, fixed.want, origin, why)
		}
	}

	// 第二部分：套用參數後實際送給 API Gateway 的 AllowOrigins，沒傳網頁來源與額外傳入網頁來源都要是同一組來源，
	// 而且 spec 範例列出的來源都不在清單裡。

	// refusedOrigins 是 spec 範例「Origins the production API refuses」列出的來源，正式 API 的 AllowOrigins 都不能包含它們。
	refusedOrigins := []string{
		// 本機執行 pnpm dev 時的預設連接埠。
		"http://localhost:5173",
		// 本機預覽與開發固定使用的連接埠；本機改連測試 API，正式 API 不放行。
		"http://localhost:4173",
		// 第三方網站。
		"https://other.example",
	}
	cases := []struct {
		// name 是案例的說明，也是子測試的名稱。
		name string
		// extra 是額外疊在正式參數檔上的參數值，沒有就是 nil。
		extra map[string]string
	}{
		{"沒有傳入網頁來源", nil},
		{"額外傳入網頁來源 (正式不使用)", map[string]string{"WebOrigin": fakeWebOrigin}},
		{"額外傳入測試環境的網頁來源 (正式不使用)", map[string]string{"WebOrigin": testStackWebOrigin}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			caseView := loadAPIGateway(t, apiGatewayStackProd, tc.extra)
			// what 是失敗訊息裡指出受檢設定的名稱。
			const what = "正式 API 的 CorsConfiguration"
			cors := mustObject(t, what, mustDig(t, "正式 API", caseView.properties(t, httpAPIID), "CorsConfiguration"))

			origins, isList := contract.AsStringList(cors["AllowOrigins"])
			if !isList {
				t.Fatalf("%s 的 AllowOrigins 應為字串清單，實際是 %s：%s", what, contract.DescribeValue(cors["AllowOrigins"]), why)
			}
			if len(origins) != len(prodCorsOrigins) {
				t.Errorf("%s 的 AllowOrigins 應該剛好有 %d 個來源，實際有 %d 個：%q：%s", what, len(prodCorsOrigins), len(origins), origins, why)
			}
			requireStrings(t, what+" 的 AllowOrigins ("+why+")", cors["AllowOrigins"], prodCorsOrigins...)
			for _, refused := range refusedOrigins {
				if slices.Contains(origins, refused) {
					t.Errorf("%s 的 AllowOrigins 不能包含 %q (案例：%s)：%s", what, refused, tc.name, why)
				}
			}
		})
	}
}

// browserOriginProblem 檢查 origin 是不是瀏覽器會送出的那種來源，也就是剛好「https:// 加主機」，後面沒有別的字元。
// 合格時回傳空字串；不合格時回傳一段白話的原因。正式網站用的是 HTTPS 的預設連接埠，瀏覽器送出的 Origin 標頭只有協定加主機，
// 不會寫出 :443，所以模板裡多一個連接埠、斜線、路徑、問號、井號、大寫字母或帳號密碼，正式網站的請求就永遠對不上而被擋下。
// 這個檢查不依賴 prodCorsOrigin：模板與常數被一起改錯時，它仍然會失敗。
func browserOriginProblem(origin string) string {
	if strings.Contains(origin, "*") {
		return "不能含有 *：* 代表任何網站都能呼叫"
	}
	if !strings.HasPrefix(origin, "https://") {
		return "必須以小寫的 https:// 開頭：正式網站只用 HTTPS"
	}
	parsed, err := url.Parse(origin)
	if err != nil {
		return "不是合法的網址：" + err.Error()
	}
	if parsed.User != nil {
		return "不能帶帳號密碼"
	}
	// 以 Hostname() 判斷：只寫了連接埠 (例如 https://:443) 時 Host 不是空的，但主機名稱是空的。
	if parsed.Hostname() == "" {
		return "缺少主機名稱"
	}
	// Host 是「主機加連接埠」，Hostname() 只有主機；兩者不同代表帶了連接埠 (包括冒號後面沒寫數字的空連接埠)。
	// 以方括號寫的 IPv6 位址也會在這裡被擋下，正式來源是網域名稱，不會用到。
	if parsed.Host != parsed.Hostname() {
		return "不能帶連接埠：正式網站用 HTTPS 的預設連接埠，瀏覽器送出的來源不會寫出 :443，寫上連接埠就永遠對不上"
	}
	if parsed.Host != strings.ToLower(parsed.Host) {
		return "主機名稱必須全小寫：瀏覽器送出的來源一律是小寫"
	}
	if parsed.Path != "" || parsed.RawPath != "" {
		return "不能有路徑或結尾斜線"
	}
	if parsed.RawQuery != "" || parsed.ForceQuery {
		return "不能有問號或查詢字串"
	}
	if parsed.Fragment != "" || parsed.RawFragment != "" {
		return "不能有井號或片段"
	}
	// 上面各項都通過後，整串還必須剛好等於「https:// 加主機」：只有井號這類被解析丟掉的字元，靠這一條擋下。
	if origin != "https://"+parsed.Host {
		return "只能是 https:// 加主機，後面不能再接任何字元"
	}
	return ""
}

// TestBrowserOriginProblem 是 browserOriginProblem 本身的測試：自訂網域與 GitHub Pages 的來源要合格，
// 瀏覽器不會送出的各種寫法都要被判定不合格，確保模板與 prodCorsOrigin 被一起改錯時，格式檢查仍然會失敗。
func TestBrowserOriginProblem(t *testing.T) {
	cases := []struct {
		// name 是案例的說明，也是子測試的名稱。
		name string
		// origin 是要檢查的來源字串。
		origin string
		// wantReason 是不合格的原因要含有的文字；空字串代表這個來源應該合格 (回傳空字串)。
		wantReason string
	}{
		{"自訂網域的來源", "https://naver-blog.leoho.app", ""},
		{"GitHub Pages 的來源", "https://leoho0722.github.io", ""},
		{"任何來源", "*", "不能含有 *"},
		{"空字串", "", "必須以小寫的 https:// 開頭"},
		{"只有協定沒有主機", "https://", "缺少主機名稱"},
		{"不是 HTTPS", "http://leoho0722.github.io", "必須以小寫的 https:// 開頭"},
		{"結尾斜線", "https://leoho0722.github.io/", "不能有路徑或結尾斜線"},
		{"帶路徑", "https://leoho0722.github.io/naver-blog-image-downloader", "不能有路徑或結尾斜線"},
		{"帶查詢字串", "https://leoho0722.github.io?x", "不能有問號或查詢字串"},
		{"只有問號", "https://leoho0722.github.io?", "不能有問號或查詢字串"},
		{"只有井號", "https://leoho0722.github.io#", "後面不能再接任何字元"},
		{"帶片段", "https://leoho0722.github.io#top", "不能有井號或片段"},
		{"不是合法的網址", "https://leoho0722.github.io:abc", "不是合法的網址"},
		{"主機有大寫", "https://LeoHo0722.github.io", "主機名稱必須全小寫"},
		{"協定是大寫", "HTTPS://leoho0722.github.io", "必須以小寫的 https:// 開頭"},
		{"帶帳號", "https://user@leoho0722.github.io", "不能帶帳號密碼"},
		{"帶預設連接埠", "https://leoho0722.github.io:443", "不能帶連接埠"},
		{"空連接埠", "https://leoho0722.github.io:", "不能帶連接埠"},
		{"只有連接埠沒有主機", "https://:443", "缺少主機名稱"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			problem := browserOriginProblem(tc.origin)
			if tc.wantReason == "" && problem != "" {
				t.Errorf("%q 應該是合格的來源，卻被判定不合格：%s", tc.origin, problem)
			}
			if tc.wantReason != "" && problem == "" {
				t.Errorf("%q 不是瀏覽器會送出的來源，應該被判定不合格，卻通過了檢查", tc.origin)
			}
			// 原因也要對：確認擋下它的是預期的那一條規則，不是別條規則剛好也擋得到
			if problem != "" && !strings.Contains(problem, tc.wantReason) {
				t.Errorf("%q 被判定不合格的原因應該含有「%s」，實際是：%s", tc.origin, tc.wantReason, problem)
			}
		})
	}
}

// spectra-scenario: delivery-pipelines / Stop a platform release whose AI route no longer matches the Go handler
// spectra-scenario: delivery-pipelines / Stop a Go release whose handler path no longer matches the AI route
//
// TestAPIGatewayRoutesIntegrationsAndPermissions 確認每條路由、它專屬的整合與呼叫權限，屬性剛好等於預期，不多也不少：
// 整合是 AWS_PROXY、POST、payload 格式 2.0、逾時 30000 毫秒、整合位址是匯入的函式 ARN 本身；
// 呼叫權限的 SourceArn 是「<API>/*/*/<路徑>」而且沒有 SourceAccount (正式現況)，路徑裡的路徑參數 (例如 {job_id}) 要寫成 *；
// 路由的 Target 指向自己的整合，並等呼叫權限建好才建立。
// AI 路由的路由鍵 (POST 加路徑) 與呼叫權限的路徑用的是 Go 處理器原始碼裡 agentPhotoPath 的值 (見 go_handler_path_test.go)，不是寫死的字串：
// 所以只改模板的 AI 路由 (平台發版線)，或只改 Go 的 agentPhotoPath (Go 發版線)，兩邊對不上時這個測試都會失敗，擋在部署之前。
func TestAPIGatewayRoutesIntegrationsAndPermissions(t *testing.T) {
	for _, tc := range apiGatewayCases(t) {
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
				requireString(t, permissionWhat+" 的 SourceArn", permission["SourceArn"], executeAPIArnPrefix+"${"+httpAPIID+"}/*/*"+sourceArnPath(rule.Path))
				requireEqual(t, permissionWhat+" 的 FunctionName", permission["FunctionName"], map[string]any{"Fn::ImportValue": environment + "-" + rule.FunctionExport})
				requireImportedFunctionArn(t, permissionWhat, view.Active[rule.PermissionID], "FunctionName", rule.FunctionExport)
			}
		})
	}
}

// TestAPIGatewayPhotosIntegrationWaitsForInvokePermission 確認 POST /api/photos 的整合依賴它自己的呼叫權限，兩個環境都一樣：
// 呼叫權限的 FunctionName 改成任務服務後會被取代，新的權限先建立、舊的權限在 stack 更新完成後的清理階段才刪除，
// 所以整合必須等新權限建好才切換；少了這個依賴，兩者沒有先後順序，整合可能先指向還沒有呼叫權限的任務服務，請求會失敗幾秒。
func TestAPIGatewayPhotosIntegrationWaitsForInvokePermission(t *testing.T) {
	for _, tc := range apiGatewayCases(t) {
		t.Run(tc.Name, func(t *testing.T) {
			view := loadAPIGateway(t, tc.Stack, tc.Extra)
			dependsOn := view.Active[apiPhotosRoute.IntegrationID].DependsOn
			if !slices.Contains(dependsOn, apiPhotosRoute.PermissionID) {
				t.Errorf("%s 的整合 %s 的 DependsOn 是 %q，缺少呼叫權限 %s：少了這個依賴，切換時整合可能先指向還沒有呼叫權限的任務服務，請求會失敗幾秒", tc.Name, apiPhotosRoute.IntegrationID, dependsOn, apiPhotosRoute.PermissionID)
			}
		})
	}
}

// spectra-scenario: infrastructure-environments / Route the resource routes to their services
// spectra-scenario: infrastructure-environments / Route the resource routes to their services / Resource routes per environment
// spectra-scenario: infrastructure-environments / Deploy the test environment from the templates
//
// TestAPIGatewayResourceRoutesPerEnvironment 照 spec 範例表逐列確認提交路由 POST /api/photos、任務查詢路由與兩條打包路由在兩個環境的接法：
// 每一列的路由都有自己的整合與呼叫權限 (名稱依操作命名，不依資源命名)，整合與呼叫權限匯入的 export 名稱帶著環境前綴 (例如 test-JobServiceFunctionArn)，
// 呼叫權限的 SourceArn 以 spec 列出的路徑結尾，路徑參數寫成 * (例如 /*/*/api/jobs/*)，不是字面的 {job_id}；
// 路由也依賴自己的呼叫權限，而且 stage 依賴這條路由。
// 表裡的值全部寫死 (不是從 apiRoutes 推出來)，所以模板與 apiRoutes 被一起改錯時，這個測試仍然會失敗。
func TestAPIGatewayResourceRoutesPerEnvironment(t *testing.T) {
	cases := []struct {
		// stack 是參數檔所屬的 stack 名稱。
		stack string
		// routeKey 是路由的 RouteKey。
		routeKey string
		// routeID 是路由資源的邏輯名稱。
		routeID string
		// integrationID 是這條路由專屬的整合資源的邏輯名稱。
		integrationID string
		// permissionID 是這條路由專屬的呼叫權限資源的邏輯名稱。
		permissionID string
		// functionExport 是整合與呼叫權限匯入的完整 export 名稱 (含環境前綴)。
		functionExport string
		// sourceArnPath 是呼叫權限的 SourceArn 在 API ID 之後的部分。
		sourceArnPath string
	}{
		{apiGatewayStackTest, "POST /api/photos", "PhotosRoute", "PhotosIntegration", "PhotosInvokePermission", "test-JobServiceFunctionArn", "/*/*/api/photos"},
		{apiGatewayStackTest, "GET /api/jobs/{job_id}", "JobStatusRoute", "JobStatusIntegration", "JobStatusInvokePermission", "test-JobServiceFunctionArn", "/*/*/api/jobs/*"},
		{apiGatewayStackTest, "POST /api/packages", "PackageCreateRoute", "PackageCreateIntegration", "PackageCreateInvokePermission", "test-PackagerFunctionArn", "/*/*/api/packages"},
		{apiGatewayStackTest, "GET /api/packages/{package_id}", "PackageStatusRoute", "PackageStatusIntegration", "PackageStatusInvokePermission", "test-PackagerFunctionArn", "/*/*/api/packages/*"},
		{apiGatewayStackProd, "POST /api/photos", "PhotosRoute", "PhotosIntegration", "PhotosInvokePermission", "prod-JobServiceFunctionArn", "/*/*/api/photos"},
		{apiGatewayStackProd, "GET /api/jobs/{job_id}", "JobStatusRoute", "JobStatusIntegration", "JobStatusInvokePermission", "prod-JobServiceFunctionArn", "/*/*/api/jobs/*"},
		{apiGatewayStackProd, "POST /api/packages", "PackageCreateRoute", "PackageCreateIntegration", "PackageCreateInvokePermission", "prod-PackagerFunctionArn", "/*/*/api/packages"},
		{apiGatewayStackProd, "GET /api/packages/{package_id}", "PackageStatusRoute", "PackageStatusIntegration", "PackageStatusInvokePermission", "prod-PackagerFunctionArn", "/*/*/api/packages/*"},
	}
	for _, tc := range cases {
		t.Run(tc.stack+" "+tc.routeKey, func(t *testing.T) {
			view := loadAPIGateway(t, tc.stack, nil)

			route := view.properties(t, tc.routeID)
			requireString(t, tc.routeID+" 的 RouteKey", route["RouteKey"], tc.routeKey)
			requireString(t, tc.routeID+" 的 Target", route["Target"], "integrations/${"+tc.integrationID+"}")
			requireEqual(t, tc.routeID+" 的 DependsOn", view.Active[tc.routeID].DependsOn, []string{tc.permissionID})
			if !slices.Contains(view.Active[apiStageID].DependsOn, tc.routeID) {
				t.Errorf("stage 的 DependsOn %q 應該含有路由 %s", view.Active[apiStageID].DependsOn, tc.routeID)
			}

			integration := view.properties(t, tc.integrationID)
			requireEqual(t, tc.integrationID+" 的 IntegrationUri", integration["IntegrationUri"], map[string]any{"Fn::ImportValue": tc.functionExport})

			permission := view.properties(t, tc.permissionID)
			requireEqual(t, tc.permissionID+" 的 FunctionName", permission["FunctionName"], map[string]any{"Fn::ImportValue": tc.functionExport})
			requireString(t, tc.permissionID+" 的 SourceArn", permission["SourceArn"], executeAPIArnPrefix+"${"+httpAPIID+"}"+tc.sourceArnPath)
		})
	}
}

// TestAPIGatewayRoutesAreSelfConsistent 不看預期的清單，直接從模板的內容確認路由、整合與呼叫權限彼此一致：
// 每條路由的方法只能是 GET 或 POST (沒有 ANY 或 $default 這類萬用路由)、Target 指向一個整合、剛好依賴一個呼叫權限；
// 呼叫權限的 SourceArn 以路由的路徑結尾 (stage 與方法用萬用字元，路徑裡的 {...} 路徑參數要換成 *，字面寫 {job_id} 會讓 API Gateway 沒有權限呼叫函式)、被授權的函式就是整合指向的函式；
// 每個整合與呼叫權限都只屬於一條路由，不共用，也沒有沒人使用的整合或權限。
func TestAPIGatewayRoutesAreSelfConsistent(t *testing.T) {
	for _, tc := range apiGatewayCases(t) {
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
				if (method != "GET" && method != "POST") || !hasPath || !strings.HasPrefix(path, "/") {
					t.Errorf("%s：路由 %s 的 RouteKey %q 應該是「GET /路徑」或「POST /路徑」，方法只能是 GET 或 POST，不能是 ANY 或 $default 這類萬用路由", tc.Name, routeID, routeKey)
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
				requireString(t, tc.Name+" 的路由 "+routeID+" 的呼叫權限 SourceArn", permission["SourceArn"], executeAPIArnPrefix+"${"+httpAPIID+"}/*/*"+sourceArnPath(path))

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

// TestAPIGatewayProductionStage 確認正式 stage 等於盤點結果加上 AI 路由的節流：名稱 default、自動部署、描述、
// stage 預設設定只有開啟詳細指標 (沒有預設節流)，並帶 Environment 標籤，屬性不多也不少；
// 多出來的只有 RouteSettings 一項，內容見 TestAPIGatewayThrottlesOnlyTheAiRoute。
func TestAPIGatewayProductionStage(t *testing.T) {
	// what 是失敗訊息裡指出受檢 stage 的名稱。
	const what = "正式 stage"
	view := loadAPIGateway(t, apiGatewayStackProd, nil)
	stage := view.properties(t, apiStageID)

	requireFieldNames(t, what, stage, "ApiId", "AutoDeploy", "DefaultRouteSettings", "Description", "RouteSettings", "StageName", "Tags")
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
// 整個 stage 節流為每秒 2 個請求、突發 5 個 (寫在模板)，並帶 Environment 標籤；
// 屬性不多也不少，所以沒有 RouteSettings (測試維持整個 stage 節流，不另外對個別路由設定)。
func TestAPIGatewayTestEnvironmentStage(t *testing.T) {
	// what 是失敗訊息裡指出受檢 stage 的名稱。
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

// spectra-scenario: backend-ai-photo-parser / Throttle only the AI route
//
// TestAPIGatewayThrottlesOnlyTheAiRoute 確認節流只落在 AI 路由，不擋到提交路由 (POST /api/photos)：
// 正式 stage 的 RouteSettings 剛好只有 AI 路由的路由鍵一項，內容是每秒 2 個請求、突發 5 個 (寫在模板)，
// 路由鍵對得到模板實際建立的 AI 路由、不是提交路由，stage 也依賴這條路由 (路由先存在才能對它設定節流)；
// 正式 stage 的預設設定仍然只有詳細指標、沒有節流 (其他路由維持原本沒有節流的現況)；
// 測試 stage 沒有 RouteSettings，仍然是整個 stage 節流每秒 2 個請求、突發 5 個；
// 兩個節流條件各自只在一個環境成立。
// 超過限制的請求收到 HTTP 429 是 API Gateway 的行為，需要真實部署才能觀察，這裡只檢查模板。
func TestAPIGatewayThrottlesOnlyTheAiRoute(t *testing.T) {
	// prodWhat 是失敗訊息裡指出正式 stage 的名稱。
	const prodWhat = "正式 stage"
	prodView := loadAPIGateway(t, apiGatewayStackProd, nil)
	prodStage := prodView.properties(t, apiStageID)

	routeSettings := mustObject(t, prodWhat+" 的 RouteSettings", prodStage["RouteSettings"])
	requireFieldNames(t, prodWhat+" 的 RouteSettings", routeSettings, aiRouteKey(t))
	aiSettings := mustObject(t, prodWhat+" 對 AI 路由的設定", routeSettings[aiRouteKey(t)])
	requireFieldNames(t, prodWhat+" 對 AI 路由的設定", aiSettings, "DetailedMetricsEnabled", "ThrottlingBurstLimit", "ThrottlingRateLimit")
	// AI 路由的詳細指標必須與 stage 預設相同：路由層級沒寫到的項目不一定沿用預設，所以明確寫出並比對。
	requireString(t, prodWhat+" 對 AI 路由的 DetailedMetricsEnabled", aiSettings["DetailedMetricsEnabled"], "true")
	requireString(t, prodWhat+" 對 AI 路由的 ThrottlingRateLimit", aiSettings["ThrottlingRateLimit"], throttleRateLimit)
	requireString(t, prodWhat+" 對 AI 路由的 ThrottlingBurstLimit", aiSettings["ThrottlingBurstLimit"], throttleBurstLimit)

	// 路由鍵必須是模板實際建立的路由，而且 AI 路由的路由鍵對到 AI 路由、提交路由沒有被設定節流。
	routeIDByKey := make(map[string]string)
	for logicalID, resource := range prodView.Active {
		if resource.Type == routeResourceType {
			routeKey, _ := prodView.properties(t, logicalID)["RouteKey"].(string)
			routeIDByKey[routeKey] = logicalID
		}
	}
	for routeKey := range routeSettings {
		if _, exists := routeIDByKey[routeKey]; !exists {
			t.Errorf("%s 的 RouteSettings 的路由鍵 %q 不是模板建立的任何路由", prodWhat, routeKey)
		}
	}
	requireString(t, prodWhat+" 的 AI 路由鍵對到的路由", routeIDByKey[aiRouteKey(t)], apiAgentRoute(t).RouteID)
	if _, throttled := routeSettings[apiPhotosRoute.RouteKey]; throttled {
		t.Errorf("%s 不應該對提交路由 %s 設定節流：節流只限制 AI 路由", prodWhat, apiPhotosRoute.RouteKey)
	}
	if !slices.Contains(prodView.Active[apiStageID].DependsOn, apiAgentRoute(t).RouteID) {
		t.Errorf("%s 的 DependsOn %q 應該含有 AI 路由 %s：路由先建立，stage 才能對它設定節流", prodWhat, prodView.Active[apiStageID].DependsOn, apiAgentRoute(t).RouteID)
	}

	// 其他路由的節流不變：正式 stage 的預設設定仍然只有詳細指標，沒有節流。
	defaults := mustObject(t, prodWhat+" 的 DefaultRouteSettings", prodStage["DefaultRouteSettings"])
	requireFieldNames(t, prodWhat+" 的 DefaultRouteSettings", defaults, "DetailedMetricsEnabled")
	requireString(t, prodWhat+" 的 DetailedMetricsEnabled", defaults["DetailedMetricsEnabled"], "true")

	// 測試環境：沒有 RouteSettings，維持整個 stage 節流。
	const testWhat = "測試 stage"
	testView := loadAPIGateway(t, apiGatewayStackTest, nil)
	testStage := testView.properties(t, apiStageID)
	requireKeyMissing(t, testWhat, testStage, "RouteSettings")
	testDefaults := mustObject(t, testWhat+" 的 DefaultRouteSettings", testStage["DefaultRouteSettings"])
	requireString(t, testWhat+" 的 ThrottlingRateLimit", testDefaults["ThrottlingRateLimit"], throttleRateLimit)
	requireString(t, testWhat+" 的 ThrottlingBurstLimit", testDefaults["ThrottlingBurstLimit"], throttleBurstLimit)

	// 兩個節流條件各自只在一個環境成立。
	if !prodView.Conditions[throttleAiRouteCondition] || prodView.Conditions[throttleWholeStageCondition] {
		t.Errorf("正式環境應該只有條件 %s 成立 (只對 AI 路由節流)，實際：%s=%t、%s=%t", throttleAiRouteCondition, throttleAiRouteCondition, prodView.Conditions[throttleAiRouteCondition], throttleWholeStageCondition, prodView.Conditions[throttleWholeStageCondition])
	}
	if testView.Conditions[throttleAiRouteCondition] || !testView.Conditions[throttleWholeStageCondition] {
		t.Errorf("測試環境應該只有條件 %s 成立 (整個 stage 節流)，實際：%s=%t、%s=%t", throttleWholeStageCondition, throttleAiRouteCondition, testView.Conditions[throttleAiRouteCondition], throttleWholeStageCondition, testView.Conditions[throttleWholeStageCondition])
	}
}

// TestAPIGatewayStageDependsOnlyOnUnconditionalRoutes 確認 stage 的 DependsOn 只含沒有條件的路由、而且至少有一條，
// 並且剛好是模板裡全部沒有條件的路由，其中一定有 apiRoutes 列出的每一條路由 (提交路由、AI 路由、任務查詢路由與兩條打包路由)：帶條件的路由 (條件不成立時不存在) 不能被無條件的 stage 依賴，
// 否則 CloudFormation 會以「Unresolved resource dependencies」拒絕模板；至少依賴一條一定存在的路由，stage 建好時才已有路由；
// 依賴 AI 路由，是因為正式 stage 要對它設定節流 (RouteSettings)，路由必須先建立。
// AI 路由、任務查詢路由與兩條打包路由都沒有條件 (沒有關閉它們的開關)，所以 stage 可以直接依賴它們。
func TestAPIGatewayStageDependsOnlyOnUnconditionalRoutes(t *testing.T) {
	tpl := loadAPIGateway(t, apiGatewayStackTest, nil).Template
	stage := tpl.Resources[apiStageID]

	if len(stage.DependsOn) == 0 {
		t.Error("stage 的 DependsOn 至少要有一條一定會建立的路由，確保 stage 建好時已有路由")
	}
	for _, rule := range apiRoutes(t) {
		if !slices.Contains(stage.DependsOn, rule.RouteID) {
			t.Errorf("stage 的 DependsOn %q 應該含有路由 %s", stage.DependsOn, rule.RouteID)
		}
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
//
// TestAPIGatewayAiResourcesExistInBothEnvironments 確認 API Gateway 模板與 Go 資源的分工，以及 AI 資源沒有開關：
// 模板本身不含任何 Go 函式、角色、日誌群組或 Anthropic secret 權限 (這些屬於 AI 解析器模板)；
// AI 路由、整合與呼叫權限都沒有 Condition，任何會匯入 Go 函式 ARN 的資源也沒有，
// 所以兩個環境 (含額外給了網頁來源的組合) 實際建立的資源都有這三個，不再有「把開關反過來就沒有 AI 路由」的組合。
// 「Backend CD 的任何步驟都不部署 AI 解析器模板」由 infra/contract/workflows 檢查，不在這份模板的範圍。
func TestAPIGatewayAiResourcesExistInBothEnvironments(t *testing.T) {
	tpl := loadAPIGateway(t, apiGatewayStackTest, nil).Template

	// 模板本身不含任何 Go 函式、角色、日誌群組或 Anthropic secret 權限：這些屬於 AI 解析器模板。
	for logicalID, resource := range tpl.Resources {
		for _, forbidden := range []string{"AWS::Lambda::Function", "AWS::IAM::", "AWS::Logs::", "AWS::SecretsManager::", "AWS::ECR::"} {
			if strings.HasPrefix(resource.Type, forbidden) {
				t.Errorf("資源 %s 的類型 %s 不能放進 API Gateway 模板：函式、角色、日誌群組與 secret 屬於各自的模板", logicalID, resource.Type)
			}
		}
	}
	for _, text := range contract.CollectStrings(tpl.Document) {
		lowered := strings.ToLower(text)
		for _, word := range []string{"anthropic", "secretsmanager"} {
			if strings.Contains(lowered, word) {
				t.Errorf("模板含有 %q (出現在 %q)；Anthropic secret 的權限不能放進 API Gateway 模板", word, text)
			}
		}
	}

	// AI 路由、整合與呼叫權限都不帶 Condition；任何會匯入 Go 函式 ARN 的資源也都不帶。
	aiResourceIDs := []string{apiAgentRoute(t).RouteID, apiAgentRoute(t).IntegrationID, apiAgentRoute(t).PermissionID}
	for _, logicalID := range aiResourceIDs {
		resource, found := tpl.Resources[logicalID]
		if !found {
			t.Errorf("模板應該定義 AI 資源 %s", logicalID)
			continue
		}
		if resource.Condition != "" {
			t.Errorf("AI 資源 %s 不應該有 Condition (沒有關閉 AI 路由的開關)，實際是 %q", logicalID, resource.Condition)
		}
	}
	for logicalID, resource := range tpl.Resources {
		references := slices.ContainsFunc(contract.CollectStrings(resource.Node), func(text string) bool {
			return strings.Contains(text, goArnExport)
		})
		if references && resource.Condition != "" {
			t.Errorf("資源 %s 匯入了 Go 函式的 ARN，卻帶了條件 %s：AI 路由沒有開關，匯入 Go 函式 ARN 的資源不能有條件", logicalID, resource.Condition)
		}
	}

	// 兩個環境實際都會建立這三個資源。
	for _, tc := range apiGatewayCases(t) {
		t.Run(tc.Name, func(t *testing.T) {
			view := loadAPIGateway(t, tc.Stack, tc.Extra)
			for _, logicalID := range aiResourceIDs {
				if _, created := view.Active[logicalID]; !created {
					t.Errorf("%s：AI 資源 %s 應該實際建立 (兩個環境都有)，實際沒有", tc.Name, logicalID)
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
// 只匯入任務服務函式、打包函式與 Go 函式三個函式的 ARN (不再匯入 Python 照片函式)，次數剛好是每條路由的整合與呼叫權限各一次，不自己重新推導函式 ARN。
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
	for _, rule := range apiRoutes(t) {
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
	if want := len(apiRoutes(t))*2 + 1; checked != want {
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
				value, err := view.Render(output.Value)
				if err != nil {
					t.Fatalf("%s：化簡輸出 %s 的值失敗：%v", stack, want.name, err)
				}
				requireString(t, stack+" 的輸出 "+want.name+" 的值", value, want.value)
			}
		})
	}
}

// spectra-scenario: infrastructure-environments / Keep production data when a stack is deleted
//
// TestAPIGatewayDeletionPolicyClassification 確認模板裡每個資源的刪除政策都符合根套件的分類表 (見 contract.CheckDeletionPolicies)：
// API 與 stage 是 RetainExceptOnCreate 加上 UpdateReplacePolicy 的 Retain，路由、整合與呼叫權限是預設的刪除行為。
// 分類表本身的檢查 (TestDeletionClassificationTable) 四份模板共用，只在根套件做一次。
func TestAPIGatewayDeletionPolicyClassification(t *testing.T) {
	requireDeletionPolicyClassification(t, loadAPIGateway(t, apiGatewayStackTest, nil).Template)
}

// spectra-scenario: infrastructure-environments / Remove a route with its template definition
func TestAPIGatewayRouteRemovedWithItsDefinition(t *testing.T) {
	tpl := loadAPIGateway(t, apiGatewayStackTest, nil).Template

	seen := make(map[string]bool)
	for _, rule := range apiRoutes(t) {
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

// spectra-scenario: backend-api-routes / Define no What's New route in the templates
//
// TestAPIGatewayHasNoWhatsNewRoute 確認 API 模板已經沒有 What's New 路由，以測試與正式兩份參數檔各求值一次：
// 實際建立的每條路由，RouteKey 都不含 /api/whatsNew (不分大小寫)，而且至少有一條路由 (避免空轉就通過)；
// 模板沒有宣告 HasWhatsNewRoute 條件，模板裡的任何文字 (資源名稱、路由鍵、呼叫權限的來源等，不含 YAML 註解) 也都不含 whatsnew。
// 這樣日後有人把這條路由加回模板時，CI 會失敗。
func TestAPIGatewayHasNoWhatsNewRoute(t *testing.T) {
	for _, stack := range apiGatewayStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadAPIGateway(t, stack, nil)
			requireNoWhatsNewInTemplate(t, view)

			routeCount := 0
			for _, logicalID := range slices.Sorted(maps.Keys(view.Active)) {
				if view.Active[logicalID].Type != routeResourceType {
					continue
				}
				routeCount++
				routeKey, _ := view.properties(t, logicalID)["RouteKey"].(string)
				if strings.Contains(strings.ToLower(routeKey), "/api/"+contract.RetiredWhatsNewWord) {
					t.Errorf("%s：路由 %s 的 RouteKey %q 含有已移除的 /api/whatsNew", stack, logicalID, routeKey)
				}
			}
			if routeCount == 0 {
				t.Errorf("%s：模板應該建立路由，實際一條都沒有", stack)
			}
		})
	}
}

// spectra-scenario: infrastructure-environments / Keep Go resources out of the shared templates
//
// TestPlatformFilesHaveNoAiParserSwitch 確認 API Gateway 模板與它的兩個參數檔 (測試與正式) 都沒有 AI 解析器的開關：
// 模板沒有宣告參數 EnableAiParser 與條件 AiParserEnabled，模板的任何地方 (資源、輸出、條件) 都沒有引用它們，
// 參數檔也沒有給 EnableAiParser。AI 路由、整合與呼叫權限在兩個環境一律存在
// (各自的存在與屬性，由 TestAPIGatewayAiResourcesExistInBothEnvironments 檢查)。
// 這個檢查是 infra/contract/shared 的 TestSharedFilesHaveNoAiParserSwitch 拆出來的一半，兩邊各自涵蓋自己的模板與參數檔。
func TestPlatformFilesHaveNoAiParserSwitch(t *testing.T) {
	const (
		// switchParameter 是已移除的開關參數名稱。
		switchParameter = "EnableAiParser"
		// switchCondition 是已移除的開關條件名稱。
		switchCondition = "AiParserEnabled"
	)
	views := []*environmentView{
		loadAPIGateway(t, apiGatewayStackTest, nil),
		loadAPIGateway(t, apiGatewayStackProd, nil),
	}
	for _, view := range views {
		t.Run(view.Name, func(t *testing.T) {
			if _, declared := view.Template.Parameters[switchParameter]; declared {
				t.Errorf("%s：模板不應該宣告參數 %s", view.Name, switchParameter)
			}
			if _, declared := view.Template.Conditions[switchCondition]; declared {
				t.Errorf("%s：模板不應該宣告條件 %s", view.Name, switchCondition)
			}
			if _, given := view.Given[switchParameter]; given {
				t.Errorf("%s 的參數檔不應該含有 %s", view.Name, switchParameter)
			}
			for _, text := range contract.CollectStrings(view.Template.Document) {
				if strings.Contains(text, switchParameter) || strings.Contains(text, switchCondition) {
					t.Errorf("%s：模板仍然引用已移除的開關 (出現在 %q)", view.Name, text)
				}
			}
		})
	}
}

// spectra-scenario: infrastructure-environments / Keep account identifiers out of the templates
//
// TestPlatformFilesHaveNoAccountIdentifiers 確認 API Gateway 模板與它的兩個參數檔 (測試與正式) 沒有任何 12 位數字：
// 不寫死帳號 ID，也不含帳號 ID 的 ARN，帳號一律用 ${AWS::AccountId} 取得。
// 這個檢查是 infra/contract/shared 的 TestSharedFilesHaveNoAccountIdentifiers 拆出來的一半，兩邊各自涵蓋自己的模板與參數檔。
func TestPlatformFilesHaveNoAccountIdentifiers(t *testing.T) {
	// 模板與它的兩個參數檔都必須存在，也必須乾淨：
	// 檔案不存在時 requireNoAccountIdentifiers 會讓測試失敗，不會略過。
	for _, path := range []string{
		APIGatewayTemplate,
		contract.ParameterFilePath(apiGatewayStackTest),
		contract.ParameterFilePath(apiGatewayStackProd),
	} {
		t.Run(path, func(t *testing.T) {
			requireNoAccountIdentifiers(t, path)
		})
	}
}
