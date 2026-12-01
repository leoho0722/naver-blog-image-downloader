package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 這個檔案核對「測試環境的 CloudFormation 模板」與 Go 程式碼之間，各自寫了一份的字面值是否一致，
// 例如路由路徑、stage 名稱、環境變數名稱、模型名稱規則。任何一邊改了、另一邊沒跟著改，這裡就會失敗。
//
// 模板含有 !Ref、!Sub 這類 CloudFormation 專用標籤，一般 YAML 函式庫無法直接解析，
// 所以這裡改用縮排逐行解析，只抽出要比對的值，不依賴模板的其他文字、排列順序或註解。
// 這些測試只讀取檔案文字，不連線 AWS。
//
// 下面各測試註明的「對應情境」都需要真實部署才能完整觀察，這裡只核對兩邊文字的一致性，
// 不代表該情境已被測試涵蓋。

// infraDirectory 是模板所在的資料夾，相對於 Go 測試執行時的目錄 (apps/backend-go)。
const infraDirectory = "../../infra"

// 兩份模板的檔名。
const (
	// apiGatewayTemplateFile 是 API Gateway 模板的檔名，內含路由、呼叫權限與 stage。
	apiGatewayTemplateFile = "test-api-gateway.yaml"
	// photoResourcesTemplateFile 是照片服務資源模板的檔名，內含 S3 儲存桶、兩個 Lambda 函式，以及模型名稱與金鑰 ARN 的參數。
	photoResourcesTemplateFile = "test-photo-resources.yaml"
)

// 以下是模板裡的邏輯名稱 (Logical ID)。模板若改名，測試會用中文訊息指出是哪一項找不到。
const (
	// goRouteID 是 Go 解析器的 API 路由。
	goRouteID = "GoPhotoRoute"
	// pythonRouteID 是 Python 照片服務的 API 路由。
	pythonRouteID = "PythonPhotoRoute"
	// goPermissionID 是允許 API Gateway 呼叫 Go 函式的權限。
	goPermissionID = "GoLambdaInvokePermission"
	// pythonPermissionID 是允許 API Gateway 呼叫 Python 函式的權限。
	pythonPermissionID = "PythonLambdaInvokePermission"
	// stageResourceID 是測試 API 的 stage 資源。
	stageResourceID = "TestApiStage"
	// goFunctionID 是 Go 解析器的 Lambda 函式。
	goFunctionID = "GoPhotoParserFunction"
	// pythonFunctionID 是 Python 照片服務的 Lambda 函式。
	pythonFunctionID = "PythonPhotoFunction"
	// photoBucketID 是兩個函式共用的測試 S3 儲存桶。
	photoBucketID = "TestPhotoBucket"
	// modelParameterID 是設定 Anthropic 模型名稱的模板參數。
	modelParameterID = "TestAnthropicModel"
	// secretARNParameterID 是存放 Anthropic 金鑰的 Secrets Manager secret ARN 參數。
	secretARNParameterID = "TestAnthropicSecretArn"
)

// bucketEnvName 是函式讀取 S3 儲存桶名稱的環境變數；Go 程式 (main.go) 以字面值讀取它，沒有對應常數。
const bucketEnvName = "S3_BUCKET_NAME"

// yamlNode 代表模板中的一段 YAML 區塊 (不含標題那一行)。
type yamlNode struct {
	// path 只用在失敗訊息，標示這段區塊在模板的哪裡 (檔名，或「檔名 的 區塊名稱」)。
	path string
	// lines 是這段區塊的所有原始文字行，包含空白行與整行註解。
	lines []string
}

// yamlEntry 是區塊底下的一個直接子項目。
type yamlEntry struct {
	// key 是子項目的名稱。
	key string
	// value 是寫在同一行的值；若值寫在下面幾行 (例如一整段巢狀內容)，value 為空字串。
	value string
}

// executeAPIArnParts 是 Lambda 權限 SourceArn 裡，API Gateway 執行資源那一段拆出的三個部分。
type executeAPIArnParts struct {
	// stage 是 API Gateway 的 stage 名稱。
	stage string
	// method 是 HTTP 方法，例如 POST。
	method string
	// path 是路由路徑，開頭帶斜線，例如 /api/photos/agent。
	path string
}

// loadInfraTemplate 讀取 infra 資料夾下的模板，讀不到就讓測試失敗。
func loadInfraTemplate(t *testing.T, fileName string) yamlNode {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(infraDirectory, fileName))
	if err != nil {
		t.Fatalf("無法讀取模板 %s：%v", fileName, err)
	}
	text := strings.ReplaceAll(string(content), "\r\n", "\n")
	return yamlNode{path: fileName, lines: strings.Split(text, "\n")}
}

// indentOf 回傳一行開頭的空白字元數。
func indentOf(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}

// isIgnorableLine 判斷空白行與整行註解，這兩種行不參與縮排判斷。
func isIgnorableLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	return trimmed == "" || strings.HasPrefix(trimmed, "#")
}

// splitKeyValue 把「名稱: 值」拆成名稱與值；只有「名稱:」(後面沒有值) 時，值為空字串。
func splitKeyValue(text string) (key string, value string, ok bool) {
	if key, value, ok = strings.Cut(text, ": "); ok {
		return key, strings.TrimSpace(value), true
	}
	if key, ok = strings.CutSuffix(text, ":"); ok {
		return key, "", true
	}
	return "", "", false
}

// unquoteYAMLScalar 去掉值外層的單引號或雙引號。
// 單引號內連續兩個單引號代表一個單引號；雙引號內的跳脫字元不處理，因為模板的規則字串都用單引號。
func unquoteYAMLScalar(value string) string {
	if len(value) >= 2 {
		first, last := value[0], value[len(value)-1]
		if first == '\'' && last == '\'' {
			return strings.ReplaceAll(value[1:len(value)-1], "''", "'")
		}
		if first == '"' && last == '"' {
			return value[1 : len(value)-1]
		}
	}
	return value
}

// childIndent 找出這個區塊直接子項目的縮排，也就是區塊內最淺的縮排。
func (node yamlNode) childIndent() int {
	indent := -1
	for _, line := range node.lines {
		if isIgnorableLine(line) {
			continue
		}
		if current := indentOf(line); indent == -1 || current < indent {
			indent = current
		}
	}
	return indent
}

// entries 依出現順序回傳這個區塊的所有直接子項目。
func (node yamlNode) entries() []yamlEntry {
	indent := node.childIndent()
	var result []yamlEntry
	for _, line := range node.lines {
		if isIgnorableLine(line) || indentOf(line) != indent {
			continue
		}
		if key, value, ok := splitKeyValue(strings.TrimSpace(line)); ok {
			result = append(result, yamlEntry{key: key, value: value})
		}
	}
	return result
}

// findChild 找出名為 key 的子區塊 (「key:」後面的值寫在下面幾行)，回傳該區塊的內容。
func (node yamlNode) findChild(key string) (yamlNode, bool) {
	indent := node.childIndent()
	for index, line := range node.lines {
		if isIgnorableLine(line) || indentOf(line) != indent || strings.TrimSpace(line) != key+":" {
			continue
		}
		end := index + 1
		for end < len(node.lines) {
			next := node.lines[end]
			if !isIgnorableLine(next) && indentOf(next) <= indent {
				break
			}
			end++
		}
		return yamlNode{path: node.path + " 的 " + key, lines: node.lines[index+1 : end]}, true
	}
	return yamlNode{}, false
}

// findScalar 找出名為 key 的子項目寫在同一行的值。
func (node yamlNode) findScalar(key string) (string, bool) {
	for _, entry := range node.entries() {
		if entry.key == key && entry.value != "" {
			return entry.value, true
		}
	}
	return "", false
}

// hasKey 判斷是否有名為 key 的直接子項目，不論它的值寫在同一行或下面幾行。
func (node yamlNode) hasKey(key string) bool {
	for _, entry := range node.entries() {
		if entry.key == key {
			return true
		}
	}
	return false
}

// child 與 findChild 相同，但找不到時讓測試失敗並說明是哪一段不見了。
func (node yamlNode) child(t *testing.T, key string) yamlNode {
	t.Helper()
	found, ok := node.findChild(key)
	if !ok {
		t.Fatalf("在 %s 找不到「%s」區塊，模板的名稱或結構是否改過？", node.path, key)
	}
	return found
}

// scalar 與 findScalar 相同，但找不到時讓測試失敗並說明是哪一項不見了。
func (node yamlNode) scalar(t *testing.T, key string) string {
	t.Helper()
	value, ok := node.findScalar(key)
	if !ok {
		t.Fatalf("在 %s 找不到「%s」的值，模板的名稱或結構是否改過？", node.path, key)
	}
	return value
}

// resourceProperties 回傳模板中某個資源的 Properties 區塊。
func resourceProperties(t *testing.T, template yamlNode, resourceID string) yamlNode {
	t.Helper()
	return template.child(t, "Resources").child(t, resourceID).child(t, "Properties")
}

// functionEnvironment 回傳某個 Lambda 函式設定的環境變數區塊。
func functionEnvironment(t *testing.T, template yamlNode, functionID string) yamlNode {
	t.Helper()
	return resourceProperties(t, template, functionID).child(t, "Environment").child(t, "Variables")
}

// refTarget 取出「!Ref 名稱」參照的邏輯名稱；值不是這種寫法時回傳 false。
func refTarget(value string) (string, bool) {
	target, ok := strings.CutPrefix(value, "!Ref ")
	target = strings.TrimSpace(target)
	return target, ok && target != ""
}

// splitRouteKey 把「POST /api/photos/agent」拆成 HTTP 方法與路徑，格式不符時讓測試失敗。
func splitRouteKey(t *testing.T, where string, routeKey string) (method string, path string) {
	t.Helper()
	method, path, ok := strings.Cut(unquoteYAMLScalar(routeKey), " ")
	path = strings.TrimSpace(path)
	if !ok || method == "" || !strings.HasPrefix(path, "/") {
		t.Fatalf("%s 的 RouteKey 是 %q，無法拆成「HTTP 方法 /路徑」", where, routeKey)
	}
	return method, path
}

// parseExecuteAPISourceArn 從「!Sub arn:...:${API}/stage/METHOD/路徑」抽出 stage、HTTP 方法與路徑。
// 只取最後一個冒號之後的部分，前面的分區、區域、帳號等樣板變數都不參與比對。
func parseExecuteAPISourceArn(t *testing.T, where string, sourceArn string) executeAPIArnParts {
	t.Helper()
	arn := strings.TrimSpace(strings.TrimPrefix(sourceArn, "!Sub"))
	resource := arn[strings.LastIndex(arn, ":")+1:]
	segments := strings.Split(resource, "/")
	if len(segments) < 4 {
		t.Fatalf("%s 的 SourceArn 是 %q，無法拆出「API/stage/HTTP 方法/路徑」四個部分", where, sourceArn)
	}
	return executeAPIArnParts{
		stage:  segments[1],
		method: segments[2],
		path:   "/" + strings.Join(segments[3:], "/"),
	}
}

// invokePermissionParts 回傳模板中某個 Lambda 權限的 SourceArn 拆解結果。
func invokePermissionParts(t *testing.T, template yamlNode, permissionID string) executeAPIArnParts {
	t.Helper()
	sourceArn := resourceProperties(t, template, permissionID).scalar(t, "SourceArn")
	return parseExecuteAPISourceArn(t, permissionID, sourceArn)
}

// routeParts 回傳模板中某個路由的 HTTP 方法與路徑。
func routeParts(t *testing.T, template yamlNode, routeID string) (method string, path string) {
	t.Helper()
	routeKey := resourceProperties(t, template, routeID).scalar(t, "RouteKey")
	return splitRouteKey(t, routeID, routeKey)
}

// stageName 回傳模板中測試 API 的 stage 名稱。
func stageName(t *testing.T, template yamlNode) string {
	t.Helper()
	return unquoteYAMLScalar(resourceProperties(t, template, stageResourceID).scalar(t, "StageName"))
}

// 驗證 Go 路由的路徑與 Go 程式處理的路徑 agentPhotoPath 一致，否則請求進得了 API Gateway，卻會被程式回 404。
// 對應情境：Provision test workers and storage from source control (需要真實部署才能完整觀察，這裡只核對文字一致)。
func TestInfraGoRouteKeyMatchesAgentPhotoPath(t *testing.T) {
	template := loadInfraTemplate(t, apiGatewayTemplateFile)

	_, path := routeParts(t, template, goRouteID)

	if path != agentPhotoPath {
		t.Errorf("%s 的 RouteKey 路徑是 %q，但 Go 程式處理的路徑 agentPhotoPath 是 %q，兩邊必須一致", goRouteID, path, agentPhotoPath)
	}
}

// 驗證 Go 函式的呼叫權限所指的 stage 與路徑，和同一份模板的 stage 名稱、Go 路由完全一致，否則 API Gateway 會被拒絕呼叫函式。
// 對應情境：Provision test workers and storage from source control (需要真實部署才能完整觀察，這裡只核對文字一致)。
func TestInfraGoInvokePermissionMatchesStageAndRoute(t *testing.T) {
	template := loadInfraTemplate(t, apiGatewayTemplateFile)

	wantStage := stageName(t, template)
	routeMethod, _ := routeParts(t, template, goRouteID)
	parts := invokePermissionParts(t, template, goPermissionID)

	if parts.stage != wantStage {
		t.Errorf("%s 的 SourceArn stage 是 %q，但 %s 的 StageName 是 %q，兩邊必須一致", goPermissionID, parts.stage, stageResourceID, wantStage)
	}
	if parts.path != agentPhotoPath {
		t.Errorf("%s 的 SourceArn 路徑是 %q，但 Go 程式處理的路徑 agentPhotoPath 是 %q，兩邊必須一致", goPermissionID, parts.path, agentPhotoPath)
	}
	if parts.method != routeMethod {
		t.Errorf("%s 的 SourceArn HTTP 方法是 %q，但 %s 的 RouteKey 方法是 %q，兩邊必須一致", goPermissionID, parts.method, goRouteID, routeMethod)
	}
}

// 驗證 Python 函式的呼叫權限所指的 stage 與路徑，和同一份模板的 stage 名稱、Python 路由完全一致。
// 對應情境：Provision test workers and storage from source control (需要真實部署才能完整觀察，這裡只核對文字一致)。
func TestInfraPythonInvokePermissionMatchesStageAndRoute(t *testing.T) {
	template := loadInfraTemplate(t, apiGatewayTemplateFile)

	wantStage := stageName(t, template)
	routeMethod, routePath := routeParts(t, template, pythonRouteID)
	parts := invokePermissionParts(t, template, pythonPermissionID)

	if parts.stage != wantStage {
		t.Errorf("%s 的 SourceArn stage 是 %q，但 %s 的 StageName 是 %q，兩邊必須一致", pythonPermissionID, parts.stage, stageResourceID, wantStage)
	}
	if parts.path != routePath {
		t.Errorf("%s 的 SourceArn 路徑是 %q，但 %s 的 RouteKey 路徑是 %q，兩邊必須一致", pythonPermissionID, parts.path, pythonRouteID, routePath)
	}
	if parts.method != routeMethod {
		t.Errorf("%s 的 SourceArn HTTP 方法是 %q，但 %s 的 RouteKey 方法是 %q，兩邊必須一致", pythonPermissionID, parts.method, pythonRouteID, routeMethod)
	}
}

// 驗證 Go 與 Python 兩個函式的 S3_BUCKET_NAME 都參照同一個 TestPhotoBucket，且這個儲存桶資源確實存在於模板中。
// 對應情境：Provision test workers and storage from source control、Test extraction and packaging stay in the test environment
// (需要真實部署才能完整觀察，這裡只核對文字一致)。
func TestInfraFunctionsShareTestPhotoBucket(t *testing.T) {
	template := loadInfraTemplate(t, photoResourcesTemplateFile)

	if _, ok := template.child(t, "Resources").findChild(photoBucketID); !ok {
		t.Errorf("在 %s 的 Resources 找不到儲存桶資源 %s，兩個函式的 %s 會參照到不存在的資源", photoResourcesTemplateFile, photoBucketID, bucketEnvName)
	}

	for _, functionID := range []string{goFunctionID, pythonFunctionID} {
		t.Run(functionID, func(t *testing.T) {
			value := functionEnvironment(t, template, functionID).scalar(t, bucketEnvName)

			target, ok := refTarget(value)
			if !ok || target != photoBucketID {
				t.Errorf("%s 的 %s 是 %q，應該是「!Ref %s」", functionID, bucketEnvName, value, photoBucketID)
			}
		})
	}
}

// 驗證模板對 Anthropic 模型名稱的允許規則 (AllowedPattern)，和 Go 程式實際用來檢查模型名稱的規則 modelNamePattern 完全相同，
// 避免模板放行的名稱被程式拒絕，或程式放行的名稱被模板擋下。
// 對應需求：Test extraction infrastructure can be provisioned independently 中「模型參數只接受 Go 解析器接受的名稱」，
// 這裡只核對兩邊的規則文字一致。
func TestInfraAnthropicModelPatternMatchesGoPattern(t *testing.T) {
	template := loadInfraTemplate(t, photoResourcesTemplateFile)

	rawPattern := template.child(t, "Parameters").child(t, modelParameterID).scalar(t, "AllowedPattern")
	pattern := unquoteYAMLScalar(rawPattern)

	if pattern != modelNamePattern.String() {
		t.Errorf("%s 的 AllowedPattern 是 %q，但 Go 程式的 modelNamePattern 是 %q，兩邊必須一致", modelParameterID, pattern, modelNamePattern.String())
	}
}

// 驗證 Go 函式的環境變數只透過 secret ARN 取得金鑰：參照 TestAnthropicSecretArn 的變數名稱，
// 就是 Go 程式讀取 secret ARN 的環境變數名稱 anthropicSecretARNEnv，而且函式設定裡沒有直接放金鑰的 ANTHROPIC_API_KEY。
// 對應情境：Keep the API key out of the function configuration、Rotate the API key without redeploying
// (需要真實部署才能完整觀察，這裡只核對文字一致)。
func TestInfraGoFunctionPassesSecretARNAndNoAPIKey(t *testing.T) {
	template := loadInfraTemplate(t, photoResourcesTemplateFile)
	variables := functionEnvironment(t, template, goFunctionID)

	var secretVariables []string
	for _, entry := range variables.entries() {
		if target, ok := refTarget(entry.value); ok && target == secretARNParameterID {
			secretVariables = append(secretVariables, entry.key)
		}
	}

	if len(secretVariables) != 1 {
		t.Fatalf("%s 的環境變數中，參照 %s 的變數有 %d 個 (%v)，應該剛好 1 個，名稱是 %q", goFunctionID, secretARNParameterID, len(secretVariables), secretVariables, anthropicSecretARNEnv)
	}
	if secretVariables[0] != anthropicSecretARNEnv {
		t.Errorf("%s 的環境變數中，參照 %s 的變數名稱是 %q，但 Go 程式讀取的名稱 anthropicSecretARNEnv 是 %q，兩邊必須一致", goFunctionID, secretARNParameterID, secretVariables[0], anthropicSecretARNEnv)
	}
	if variables.hasKey(anthropicAPIKeyEnv) {
		t.Errorf("%s 的環境變數不可設定 %s，金鑰只能從 Secrets Manager 讀取", goFunctionID, anthropicAPIKeyEnv)
	}
}
