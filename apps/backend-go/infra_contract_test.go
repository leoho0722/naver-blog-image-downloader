package main

import (
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// 這個檔案核對「CloudFormation 模板」與 Go 程式碼之間，各自寫了一份的字面值是否一致，
// 例如 AI 路由的路徑、模型名稱的規則、金鑰相關的環境變數名稱、核准的圖片主機清單。
// 任何一邊改了、另一邊沒跟著改，這裡就會失敗。
//
// 這裡只放「Go 常數對模板字面值」的比對；模板本身的結構檢查 (刪除政策分類、export 名稱、Go 角色只對單一 secret 授權、
// 權限邊界等) 在 infra/contract/aiparser (AI 解析器模板)、infra/contract/shared (photo-resources 模板) 與 infra/contract/platform (API Gateway 模板)，由各自的 CI 執行。
// apps/backend-go 是 Lambda 的 package main，不依賴 infra/contract 這個獨立的 Go 模組，
// 所以這裡沿用縮排逐行解析，只抽出要比對的值，不依賴模板的其他文字、排列順序或註解。
// 這些測試只讀取檔案文字，不連線 AWS。
//
// 各測試上方註明的情境，都需要真實部署才能完整觀察；這裡只核對兩邊文字的一致性，
// 不代表該情境已被測試涵蓋。

// infraDirectory 是模板所在的資料夾，相對於 Go 測試執行時的目錄 (apps/backend-go)。
const infraDirectory = "../../infra"

// 三份模板相對於 infra 資料夾的路徑 (API Gateway 模板在子目錄 platform/ 底下，另外兩份在根目錄)。
const (
	// apiGatewayTemplateFile 是 API Gateway 模板相對於 infra 資料夾的路徑 (平台模板放在 platform/ 子目錄)，內含兩個環境共用的路由、整合、呼叫權限與 stage。
	apiGatewayTemplateFile = "platform/api-gateway.yaml"
	// aiParserTemplateFile 是 AI 解析器模板的檔名，內含 Go 函式、執行角色與日誌群組，模型與圖片主機清單直接寫在裡面。
	aiParserTemplateFile = "ai-parser.yaml"
	// photoResourcesTemplateFile 是照片服務資源模板的檔名，內含三支 Python 函式：照片函式、打包服務函式與任務服務函式 (只有打包服務函式帶有圖片主機清單)。
	photoResourcesTemplateFile = "photo-resources.yaml"
)

// 以下是模板裡的邏輯名稱 (Logical ID)。模板若改名，測試會用中文訊息指出是哪一項找不到。
const (
	// aiRouteID 是 API Gateway 模板裡 Go 解析器的 AI 路由。
	aiRouteID = "AiAgentRoute"
	// aiIntegrationID 是 API Gateway 模板裡，把 AI 路由接到 Go 函式的整合。
	aiIntegrationID = "AiAgentIntegration"
	// aiPermissionID 是 API Gateway 模板裡，允許 API Gateway 呼叫 Go 函式的權限。
	aiPermissionID = "AiAgentInvokePermission"
	// goFunctionID 是 AI 解析器模板裡的 Go Lambda 函式。
	goFunctionID = "GoFunction"
	// packagerFunctionID 是照片服務資源模板裡的打包服務 Lambda 函式 (與照片函式同一個映像、換入口)：只有它讀取圖片主機清單 IMAGE_HOSTS，照片函式沒有這個環境變數。
	packagerFunctionID = "PackagerFunction"
	// secretARNParameterID 是 AI 解析器模板裡，存放 Anthropic 金鑰的 Secrets Manager secret ARN 的參數。
	secretARNParameterID = "AnthropicSecretArn"
)

// 以下兩個環境變數名稱沒有對應的 Go 常數，所以在這裡各寫一份：Go 程式 (parser.go) 都是以字面值讀取它們。
const (
	// modelEnvironmentName 是函式讀取 Anthropic 模型名稱的環境變數。
	modelEnvironmentName = "ANTHROPIC_MODEL"
	// imageHostsEnvironmentName 是圖片主機清單 (逗號分隔) 的環境變數名稱：兩份模板的值都必須剛好等於 Go 程式的核准清單 approvedImageHosts (三個主機)。
	imageHostsEnvironmentName = "IMAGE_HOSTS"
)

// jobServiceExportName 是任務服務函式 ARN 的 export 名稱，在 AI 解析器模板裡匯入時的寫法 (Fn::Sub 的樣板字串)：
// 照片服務資源模板匯出它，AI 解析器模板把它放進 Go 函式的環境變數，Go 程式 (job_service_client.go) 讀取那個環境變數呼叫任務服務。
const jobServiceExportName = "${Environment}-JobServiceFunctionArn"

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

// stripTrailingComment 去掉一行 YAML 後面的行尾註解：註解從「空白或 tab 加 #」開始，連同前面多出來的空白與 tab 一起去掉。
// 引號字串裡的 # 不是註解：逐字掃描並記住目前是否在單引號或雙引號裡，只有不在引號裡的「空白或 tab 加 #」才算註解開頭；
// 如果 # 之前有沒有成對的引號 (例如只有開頭的引號)，就當成還在字串裡，保留整行，不會誤刪內容。
// 雙引號字串裡的反斜線會跳脫下一個字元 (例如 \")；單引號字串裡連續兩個單引號代表一個單引號，逐字掃描時會先關閉再開啟，結果相同。
// 整行都是註解的行 (# 在行首或前面只有縮排) 不是這個函式要處理的對象，由 isIgnorableLine 判斷。
func stripTrailingComment(line string) string {
	// quote 是目前所在的引號字元 (單引號或雙引號)，不在引號裡時是 0
	var quote byte
	for index := 0; index < len(line); index++ {
		char := line[index]
		switch {
		case quote != 0:
			if char == '\\' && quote == '"' {
				// 跳過被跳脫的下一個字元
				index++
			} else if char == quote {
				quote = 0
			}
		case char == '\'' || char == '"':
			quote = char
		case char == '#' && index > 0 && (line[index-1] == ' ' || line[index-1] == '\t'):
			return strings.TrimRight(line[:index], " \t")
		}
	}
	return line
}

// removedSwitchNames 是已經從共用模板移除的開關名稱：參數 EnableAiParser 與條件 AiParserEnabled，
// AI 路由在兩個環境一律建立，模板的程式碼裡不能再出現這兩個名稱。
var removedSwitchNames = []string{"EnableAiParser", "AiParserEnabled"}

// removedSwitchesIn 回傳這一行的程式碼部分仍然引用的已移除開關名稱 (依 removedSwitchNames 的順序)，沒有引用時回傳 nil。
// 整行註解與行尾註解 (見 stripTrailingComment) 都不算：說明「原本的開關已移除」的註解可以寫出舊名稱，不會被誤判成還在引用。
func removedSwitchesIn(line string) []string {
	if isIgnorableLine(line) {
		return nil
	}
	code := stripTrailingComment(line)
	var found []string
	for _, name := range removedSwitchNames {
		if strings.Contains(code, name) {
			found = append(found, name)
		}
	}
	return found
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

// findChild 找出名為 key 的子項目底下縮排更深的所有行，回傳這段內容；
// 不論 key 那一行後面有沒有接值：「key:」(值全寫在下面幾行) 與「key: !If」(後面接內建函式與清單) 都算。
func (node yamlNode) findChild(key string) (yamlNode, bool) {
	indent := node.childIndent()
	for index, line := range node.lines {
		if isIgnorableLine(line) || indentOf(line) != indent {
			continue
		}
		if name, _, ok := splitKeyValue(strings.TrimSpace(line)); !ok || name != key {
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

// subTemplateText 取出「!Sub "樣板字串"」寫法的樣板字串 (去掉外層引號)；值不是 !Sub 搭配字串時回傳 false。
func subTemplateText(value string) (string, bool) {
	text, ok := strings.CutPrefix(value, "!Sub ")
	if !ok {
		return "", false
	}
	return unquoteYAMLScalar(strings.TrimSpace(text)), true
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

// routeParts 回傳模板中某個路由的 HTTP 方法與路徑。
func routeParts(t *testing.T, template yamlNode, routeID string) (method string, path string) {
	t.Helper()
	routeKey := resourceProperties(t, template, routeID).scalar(t, "RouteKey")
	return splitRouteKey(t, routeID, routeKey)
}

// invokePermissionPath 從 Lambda 呼叫權限的「!Sub arn:...:${API}/stage/METHOD/路徑」抽出路徑 (開頭帶斜線)。
// 只取最後一個冒號之後的部分，前面的分區、區域、帳號等樣板變數都不參與比對；stage 與 HTTP 方法那兩段可以是萬用字元 *。
func invokePermissionPath(t *testing.T, template yamlNode, permissionID string) string {
	t.Helper()
	sourceArn := resourceProperties(t, template, permissionID).scalar(t, "SourceArn")
	arn := unquoteYAMLScalar(strings.TrimSpace(strings.TrimPrefix(sourceArn, "!Sub")))
	segments := strings.Split(arn[strings.LastIndex(arn, ":")+1:], "/")
	if len(segments) < 4 {
		t.Fatalf("%s 的 SourceArn 是 %q，無法拆出「API/stage/HTTP 方法/路徑」四個部分", permissionID, sourceArn)
	}
	return "/" + strings.Join(segments[3:], "/")
}

// imageHostsValue 取出函式環境變數 environmentName (圖片主機清單的環境變數名稱，也就是 imageHostsEnvironmentName) 在模板裡寫的圖片主機清單 (逗號分隔的字面值)。
// Go 函式與打包服務函式都沒有開關，兩個環境一律設定，所以值必須直接寫在同一行；
// 寫成「!If」或其他內建函式 (代表又有條件才設定) 時讓測試失敗；找不到這個名稱 (被刪掉或只有名稱沒有值) 也讓測試失敗。
func imageHostsValue(t *testing.T, variables yamlNode, environmentName string) string {
	t.Helper()
	value := variables.scalar(t, environmentName)
	if strings.HasPrefix(value, "!") {
		t.Fatalf("%s 的 %s 寫成 %q，必須直接寫成圖片主機清單的字面值：兩個函式都沒有開關，不能用 !If 或其他內建函式", variables.path, environmentName, value)
	}
	return unquoteYAMLScalar(value)
}

// sortedHosts 把逗號分隔的主機清單拆開、去掉前後空白並排序，用來和 Go 的核准清單比對 (不看順序，重複或空白項目會讓兩邊不相等)。
func sortedHosts(csv string) []string {
	hosts := strings.Split(csv, ",")
	for index, host := range hosts {
		hosts[index] = strings.TrimSpace(host)
	}
	slices.Sort(hosts)
	return hosts
}

// TestInfraAIRouteMatchesGoHandler 驗證 API 模板的 AI 路由 (HTTP 方法與路徑)，與 Go 程式受理的方法 (POST) 和路徑 agentPhotoPath 一致，
// 否則請求進得了 API Gateway，卻會被程式回 404 或 405。
// spectra-scenario: backend-ai-photo-parser / Provision test workers and storage from source control
func TestInfraAIRouteMatchesGoHandler(t *testing.T) {
	template := loadInfraTemplate(t, apiGatewayTemplateFile)

	method, path := routeParts(t, template, aiRouteID)

	if path != agentPhotoPath {
		t.Errorf("%s 的 RouteKey 路徑是 %q，但 Go 程式處理的路徑 agentPhotoPath 是 %q，兩邊必須一致", aiRouteID, path, agentPhotoPath)
	}
	if method != http.MethodPost {
		t.Errorf("%s 的 RouteKey 方法是 %q，但 Go 程式只受理 %q，兩邊必須一致", aiRouteID, method, http.MethodPost)
	}
}

// TestInfraAIInvokePermissionMatchesAgentPhotoPath 驗證 API 模板中，允許 API Gateway 呼叫 Go 函式的權限所指的路徑，
// 等於 Go 程式處理的路徑 agentPhotoPath，否則 API Gateway 會被拒絕呼叫函式。
// spectra-scenario: backend-ai-photo-parser / Provision test workers and storage from source control
func TestInfraAIInvokePermissionMatchesAgentPhotoPath(t *testing.T) {
	template := loadInfraTemplate(t, apiGatewayTemplateFile)

	path := invokePermissionPath(t, template, aiPermissionID)

	if path != agentPhotoPath {
		t.Errorf("%s 的 SourceArn 路徑是 %q，但 Go 程式處理的路徑 agentPhotoPath 是 %q，兩邊必須一致", aiPermissionID, path, agentPhotoPath)
	}
}

// TestInfraAIResourcesHaveNoSwitch 驗證 AI 路由沒有關閉的開關：API 模板的 AI 路由、整合與呼叫權限都沒有 Condition
// (兩個環境一律建立)，兩份共用模板 (API 模板與照片服務資源模板) 的有效程式行 (不含整行註解與行尾註解) 也沒有任何地方引用
// 已移除的參數 EnableAiParser 與條件 AiParserEnabled。打包服務函式的 IMAGE_HOSTS 必須是字面值，由 imageHostsValue 檢查。
// 求值後兩個環境實際建立的資源，由 infra/contract/shared 檢查。
// spectra-scenario: infrastructure-environments / Keep Go resources out of the shared templates
func TestInfraAIResourcesHaveNoSwitch(t *testing.T) {
	apiGateway := loadInfraTemplate(t, apiGatewayTemplateFile)
	resources := apiGateway.child(t, "Resources")
	for _, resourceID := range []string{aiRouteID, aiIntegrationID, aiPermissionID} {
		if resources.child(t, resourceID).hasKey("Condition") {
			t.Errorf("%s 的資源 %s 有 Condition：AI 路由、整合與呼叫權限在兩個環境一律建立，不能有開關", apiGatewayTemplateFile, resourceID)
		}
	}

	for _, fileName := range []string{apiGatewayTemplateFile, photoResourcesTemplateFile} {
		template := loadInfraTemplate(t, fileName)
		for _, line := range template.lines {
			for _, removed := range removedSwitchesIn(line) {
				t.Errorf("%s 仍然引用已移除的開關 %s：%q", fileName, removed, strings.TrimSpace(line))
			}
		}
	}
}

// TestRemovedSwitchesIgnoreTrailingComments 驗證檢查舊開關名稱時，整行註解與行尾註解都不算引用，
// 引號字串裡的 # 則不是註解，字串裡的舊名稱仍然算引用：
// 只略過整行註解的話，「Foo: bar  # 原本的 AiParserEnabled 已移除」這種行尾註解會被誤判成還在引用。
func TestRemovedSwitchesIgnoreTrailingComments(t *testing.T) {
	cases := []struct {
		// name 是案例名稱。
		name string
		// line 是模板裡的一行。
		line string
		// want 是預期找到的已移除開關名稱，沒有引用時是 nil。
		want []string
	}{
		{"行尾註解提到舊名稱", "Foo: bar  # 原本的 AiParserEnabled 已移除", nil},
		{"行尾以 tab 接 # 的註解提到舊名稱", "Foo: bar\t# 原本的 AiParserEnabled 已移除", nil},
		{"整行註解提到舊名稱", "    # 原本的 EnableAiParser 已移除", nil},
		{"程式碼引用舊名稱", "Condition: AiParserEnabled", []string{"AiParserEnabled"}},
		{"程式碼引用舊名稱而且有行尾註解", "Default: !Ref EnableAiParser  # 說明", []string{"EnableAiParser"}},
		{"兩個舊名稱都在程式碼裡", "Value: !If [AiParserEnabled, EnableAiParser, x]", []string{"EnableAiParser", "AiParserEnabled"}},
		{"雙引號字串裡的 # 不是註解", `Description: "請見 # AiParserEnabled"`, []string{"AiParserEnabled"}},
		{"單引號字串裡的 # 不是註解，之後的行尾註解才是", `Description: 'a # EnableAiParser'  # AiParserEnabled`, []string{"EnableAiParser"}},
		{"# 前面沒有空白不是註解", "Foo: a#AiParserEnabled", []string{"AiParserEnabled"}},
		{"# 之前有未成對的引號時保留整行", "Foo: it's # AiParserEnabled", []string{"AiParserEnabled"}},
		{"沒有任何舊名稱", "Foo: bar  # 一般的註解", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := removedSwitchesIn(c.line); !slices.Equal(got, c.want) {
				t.Errorf("%q 找到的舊開關必須是 %q，實際是 %q", c.line, c.want, got)
			}
		})
	}
}

// TestInfraGoModelMatchesGoPattern 驗證 AI 解析器模板直接寫在 Go 函式環境變數裡的模型名稱，符合 Go 程式實際用來檢查模型名稱的規則 modelNamePattern，
// 避免有人改了模板裡的模型名稱、部署後才發現程式拒絕它 (函式設定有誤，AI 功能整個無法使用)。
// 模型名稱是設計上固定的值，不再是模板參數，所以這裡比對的是字面值本身。
// spectra-scenario: infrastructure-environments / Change a fixed value through the template
func TestInfraGoModelMatchesGoPattern(t *testing.T) {
	template := loadInfraTemplate(t, aiParserTemplateFile)

	model := unquoteYAMLScalar(functionEnvironment(t, template, goFunctionID).scalar(t, modelEnvironmentName))

	if !modelNamePattern.MatchString(model) {
		t.Errorf("%s 的 %s 是 %q，不符合 Go 程式的 modelNamePattern %q；模型名稱必須直接寫成字面值，並符合這個規則", goFunctionID, modelEnvironmentName, model, modelNamePattern.String())
	}
}

// TestInfraGoFunctionPassesSecretARNAndNoAPIKey 驗證 Go 函式的環境變數只透過 secret ARN 取得金鑰：參照 AnthropicSecretArn 參數的變數名稱，
// 就是 Go 程式讀取 secret ARN 的環境變數名稱 anthropicSecretARNEnvironmentName，而且函式設定裡沒有直接放金鑰的 ANTHROPIC_API_KEY。
// 兩個環境共用同一份 AI 解析器模板，所以這個檢查同時適用正式函式 (正式參數檔求值後的檢查在 infra/contract/aiparser)。
// spectra-scenario: backend-ai-photo-parser / Keep the API key out of the function configuration
// spectra-scenario: backend-ai-photo-parser / Keep the API key out of the production function configuration
func TestInfraGoFunctionPassesSecretARNAndNoAPIKey(t *testing.T) {
	template := loadInfraTemplate(t, aiParserTemplateFile)
	variables := functionEnvironment(t, template, goFunctionID)

	var secretVariables []string
	for _, entry := range variables.entries() {
		if target, ok := refTarget(entry.value); ok && target == secretARNParameterID {
			secretVariables = append(secretVariables, entry.key)
		}
	}

	if len(secretVariables) != 1 {
		t.Fatalf("%s 的環境變數中，參照 %s 的變數有 %d 個 (%v)，應該剛好 1 個，名稱是 %q", goFunctionID, secretARNParameterID, len(secretVariables), secretVariables, anthropicSecretARNEnvironmentName)
	}
	if secretVariables[0] != anthropicSecretARNEnvironmentName {
		t.Errorf("%s 的環境變數中，參照 %s 的變數名稱是 %q，但 Go 程式讀取的名稱 anthropicSecretARNEnvironmentName 是 %q，兩邊必須一致", goFunctionID, secretARNParameterID, secretVariables[0], anthropicSecretARNEnvironmentName)
	}
	if variables.hasKey(anthropicAPIKeyEnvironmentName) {
		t.Errorf("%s 的環境變數不可設定 %s，金鑰只能從 Secrets Manager 讀取", goFunctionID, anthropicAPIKeyEnvironmentName)
	}
}

// TestInfraGoFunctionPassesJobServiceFunctionName 驗證 AI 解析器模板放任務服務函式 ARN 的環境變數名稱，
// 就是 Go 程式讀取任務服務函式的環境變數名稱 jobServiceFunctionEnvironmentName：
// 找出 Go 函式的環境變數中，值是匯入 ${Environment}-JobServiceFunctionArn 的那一個，剛好一個，而且名稱要和 Go 程式讀取的相同。
// 兩邊名稱不一致時，函式部署後讀不到任務服務，提交一律回 503、背景工作一律回錯誤。
// 這裡只核對名稱；匯入的名稱有沒有提供方、角色有沒有呼叫權限，由 infra/contract/aiparser 檢查。
// spectra-scenario: backend-ai-photo-parser / Keep the Go template away from the photo bucket
func TestInfraGoFunctionPassesJobServiceFunctionName(t *testing.T) {
	template := loadInfraTemplate(t, aiParserTemplateFile)
	variables := functionEnvironment(t, template, goFunctionID)

	var jobServiceVariables []string
	for _, entry := range variables.entries() {
		block, found := variables.findChild(entry.key)
		if !found {
			continue
		}
		importValue, found := block.findScalar("Fn::ImportValue")
		if !found {
			continue
		}
		if text, isSub := subTemplateText(importValue); isSub && text == jobServiceExportName {
			jobServiceVariables = append(jobServiceVariables, entry.key)
		}
	}

	if len(jobServiceVariables) != 1 {
		t.Fatalf("%s 的環境變數中，匯入 %s 的變數有 %d 個 (%v)，應該剛好 1 個，名稱是 %q", goFunctionID, jobServiceExportName, len(jobServiceVariables), jobServiceVariables, jobServiceFunctionEnvironmentName)
	}
	if jobServiceVariables[0] != jobServiceFunctionEnvironmentName {
		t.Errorf("%s 的環境變數中，匯入 %s 的變數名稱是 %q，但 Go 程式讀取的名稱 jobServiceFunctionEnvironmentName 是 %q，兩邊必須一致", goFunctionID, jobServiceExportName, jobServiceVariables[0], jobServiceFunctionEnvironmentName)
	}
}

// imageHostsFunctions 是兩份模板裡讀取圖片主機清單的函式：AI 解析器模板的 Go 函式，與照片服務資源模板的打包服務函式。
// 照片服務資源模板的照片函式 (PythonFunction) 沒有 IMAGE_HOSTS (打包都交給打包服務函式)，所以不在這張表裡。
// 圖片主機清單的比對與舊名稱的檢查，都逐一檢查這兩個函式。
var imageHostsFunctions = []struct {
	// templateFile 是要檢查的模板檔名。
	templateFile string
	// functionID 是該模板裡讀取圖片主機清單的函式。
	functionID string
}{
	{aiParserTemplateFile, goFunctionID},
	{photoResourcesTemplateFile, packagerFunctionID},
}

// TestInfraImageHostsMatchGoApprovedList 驗證兩份模板的 IMAGE_HOSTS，都剛好等於 Go 程式的核准清單 approvedImageHosts (三個主機)：
// AI 解析器模板的 Go 函式 (核准清單是 Go 程式唯一允許的主機範圍，模板多一個主機會讓 Go 程式的設定錯誤，少一個則會漏掉主機)，
// 以及照片服務資源模板的打包服務函式 (PackagerFunction，兩個環境一律設定，打包任務會讀取同一份清單；照片函式沒有這個變數)。比對時不看順序，而且值必須是字面值，不能是 !If 等內建函式。
// 同時確認函式的環境變數裡沒有名稱以 IMAGE_HOSTS 結尾、卻不是 IMAGE_HOSTS 的舊名稱。
func TestInfraImageHostsMatchGoApprovedList(t *testing.T) {
	want := slices.Sorted(maps.Keys(approvedImageHosts))

	for _, c := range imageHostsFunctions {
		t.Run(c.templateFile, func(t *testing.T) {
			template := loadInfraTemplate(t, c.templateFile)

			variables := functionEnvironment(t, template, c.functionID)

			hosts := imageHostsValue(t, variables, imageHostsEnvironmentName)

			if got := sortedHosts(hosts); !slices.Equal(got, want) {
				t.Errorf("%s 的 %s 是 %q，但 Go 程式的核准清單 approvedImageHosts 是 %q，兩邊必須一致", c.templateFile, imageHostsEnvironmentName, hosts, want)
			}

			// 圖片主機清單只能用 IMAGE_HOSTS 這個名稱：名稱結尾相同但不完全相同的環境變數 (也就是舊名稱) 一律失敗。
			for _, entry := range variables.entries() {
				if strings.HasSuffix(entry.key, imageHostsEnvironmentName) && entry.key != imageHostsEnvironmentName {
					t.Errorf("%s 有環境變數 %s：圖片主機清單只能用 IMAGE_HOSTS 這個名稱，舊名稱已移除", c.templateFile, entry.key)
				}
			}
		})
	}
}
