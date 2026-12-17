package aiparser

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
	"gopkg.in/yaml.v3"
)

// accountIDLength 是 AWS 帳號 ID 的位數；模板與參數檔裡不可以出現剛好這麼多位的數字。
const accountIDLength = 12

// importPlaceholderOpen 是「匯入其他 stack 的值」(Fn::ImportValue) 放進 Fn::Sub 變數時，化簡後字串裡的寫法開頭：
// 例如匯入 test-JobServiceFunctionArn 會化簡成 ${ImportValue:test-JobServiceFunctionArn}，結尾是右大括號。
const importPlaceholderOpen = "${ImportValue:"

// digitRun 比對一段連續的阿拉伯數字，用來找出長得像帳號 ID 的數字。
var digitRun = regexp.MustCompile(`[0-9]+`)

// subPlaceholder 比對 Fn::Sub 字串裡的 ${...} 佔位符。
var subPlaceholder = regexp.MustCompile(`\$\{[^}]+\}`)

// parameterFilePath 回傳某個 stack 的參數檔，以 repo 根目錄起算的路徑 (infra/params/<stack 名稱>.json)。
func parameterFilePath(stackName string) string {
	return "infra/params/" + stackName + ".json"
}

// environmentView 是「同一份模板套上某個環境的參數值」之後的檢視。
// 同一份模板在不同環境下會有不同的條件結果與屬性，測試都透過這個檢視取得「這個環境實際的樣子」。
type environmentView struct {
	// Name 是這份檢視的名稱，只用在失敗訊息。
	Name string
	// Template 是載入後的模板。
	Template *contract.Template
	// Given 是參數檔 (加上測試額外指定的值) 明確給的參數值。
	Given map[string]string
	// Effective 是每個「有值」的參數的實際值：Given 有的用 Given，沒有就用模板的 Default；兩者都沒有的參數不在裡面。
	Effective map[string]string
	// Conditions 是依 Given 求出的每個條件結果。
	Conditions map[string]bool
	// Active 是條件成立後實際會建立的資源。
	Active map[string]contract.Resource
}

// loadEnvironmentView 載入 templatePath 這份模板 (以 repo 根目錄起算的路徑)，套上 stackName 的參數檔，
// 再疊上 extra (測試要模擬「改成別的環境」或「本機額外傳入的受保護值」時使用，沒有就傳 nil)，求出條件與實際會建立的資源。
// 任何一步失敗都讓測試立刻失敗。
func loadEnvironmentView(t *testing.T, templatePath, stackName string, extra map[string]string) *environmentView {
	t.Helper()

	templateFile, err := contract.RepoPath(templatePath)
	if err != nil {
		t.Fatalf("找不到模板 %s 的位置：%v", templatePath, err)
	}
	tpl, err := contract.LoadTemplate(templateFile)
	if err != nil {
		t.Fatalf("載入模板 %s 失敗：%v", templatePath, err)
	}
	parameterFile, err := contract.RepoPath(parameterFilePath(stackName))
	if err != nil {
		t.Fatalf("找不到 %s 的參數檔位置：%v", stackName, err)
	}
	given, err := contract.LoadParameterFile(parameterFile)
	if err != nil {
		t.Fatalf("讀取 %s 的參數檔失敗：%v", stackName, err)
	}
	maps.Copy(given, extra)

	conditions, err := tpl.EvaluateConditions(given)
	if err != nil {
		t.Fatalf("以 %s 的參數檔求值模板 %s 的條件失敗：%v", stackName, templatePath, err)
	}
	active, err := tpl.ActiveResources(conditions)
	if err != nil {
		t.Fatalf("依 %s 的條件結果篩選模板 %s 的資源失敗：%v", stackName, templatePath, err)
	}

	effective := make(map[string]string, len(tpl.Parameters))
	for name, parameter := range tpl.Parameters {
		if parameter.Default != nil {
			effective[name] = *parameter.Default
		}
	}
	maps.Copy(effective, given)

	return &environmentView{
		Name:       stackName,
		Template:   tpl,
		Given:      given,
		Effective:  effective,
		Conditions: conditions,
		Active:     active,
	}
}

// render 把一段模板節點化簡成一般的 Go 值，讓測試可以直接比對「這個環境實際的屬性」：
// Fn::If 依條件結果換成被選中的分支，Ref: AWS::NoValue 的屬性整個消失 (節點本身就被移除時回傳 nil)；
// 純文字一律是字串 (連 true、數字也是)；清單是 []any，mapping 是 map[string]any；
// 參數的 Ref 與 Fn::FindInMap 換成實際的值 (對照值是清單或 mapping 時，換成化簡後的清單或 mapping)，Fn::Sub 裡的參數與區域變數也換成實際的值；
// 其餘還沒有值的東西 (資源的 Ref 與 Fn::GetAtt、AWS:: 開頭的虛擬參數、沒有值的參數) 寫成 ${名稱} 的樣子，
// 例如 ${GoRole.Arn}、${AWS::StackName}、${GoImageUri}、${AnthropicSecretArn}；
// Fn::ImportValue 化簡成 {"Fn::ImportValue": 化簡後的參數}；
// 放在 Fn::Sub 變數裡的 Fn::ImportValue 則化簡成 ${ImportValue:名稱} 的樣子 (見 importPlaceholderOpen)。
// 遇到不支援的內建函式時回傳錯誤。
func (v *environmentView) render(node *yaml.Node) (any, error) {
	resolved, err := contract.Resolve(node, v.Conditions)
	if err != nil {
		return nil, err
	}
	if resolved == nil {
		return nil, nil
	}
	return v.renderResolved(resolved)
}

// renderResolved 是 render 的遞迴實作，傳入的節點已經用 contract.Resolve 化簡過 (沒有 Fn::If)。
func (v *environmentView) renderResolved(node *yaml.Node) (any, error) {
	if in, isFunction := contract.AsIntrinsic(node); isFunction {
		return v.renderIntrinsic(in)
	}
	switch node.Kind {
	case yaml.ScalarNode:
		return node.Value, nil
	case yaml.SequenceNode:
		items := make([]any, 0, len(node.Content))
		for _, child := range node.Content {
			item, err := v.renderResolved(child)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		return items, nil
	case yaml.MappingNode:
		fields := make(map[string]any, len(node.Content)/2)
		for i := 0; i+1 < len(node.Content); i += 2 {
			value, err := v.renderResolved(node.Content[i+1])
			if err != nil {
				return nil, err
			}
			fields[node.Content[i].Value] = value
		}
		return fields, nil
	}
	return nil, fmt.Errorf("第 %d 行的節點種類不支援化簡", node.Line)
}

// renderIntrinsic 化簡一個內建函式呼叫，支援的函式見 render 的說明。
func (v *environmentView) renderIntrinsic(in contract.Intrinsic) (any, error) {
	switch in.Name {
	case "Ref":
		if in.Args.Kind != yaml.ScalarNode {
			return nil, fmt.Errorf("Ref 的參數必須是名稱 (第 %d 行)", in.Args.Line)
		}
		return v.renderRef(in.Args.Value), nil
	case "Fn::GetAtt":
		resource, attribute, err := contract.GetAttParts(in)
		if err != nil {
			return nil, err
		}
		return "${" + resource + "." + attribute + "}", nil
	case "Fn::Sub":
		return v.renderSub(in.Args)
	case "Fn::FindInMap":
		return v.renderFindInMap(in.Args)
	case "Fn::ImportValue":
		imported, err := v.renderResolved(in.Args)
		if err != nil {
			return nil, err
		}
		return map[string]any{"Fn::ImportValue": imported}, nil
	}
	return nil, fmt.Errorf("化簡不支援內建函式 %s", in.Name)
}

// renderRef 化簡 Ref：有值的參數換成它的實際值，其餘 (虛擬參數、資源、沒有值的參數) 寫成 ${名稱}。
func (v *environmentView) renderRef(name string) string {
	if _, isParameter := v.Template.Parameters[name]; isParameter {
		if value, hasValue := v.Effective[name]; hasValue {
			return value
		}
	}
	return "${" + name + "}"
}

// renderSub 化簡 Fn::Sub：字串與「[字串, 區域變數 mapping]」兩種寫法都支援。
// 區域變數先化簡成字串再代入 (值是 Fn::ImportValue 時，代入 ${ImportValue:名稱})，其次代入有值的參數，其餘的 ${...} 原封不動留著。
func (v *environmentView) renderSub(args *yaml.Node) (any, error) {
	var templateNode *yaml.Node
	variables := make(map[string]string)

	switch args.Kind {
	case yaml.ScalarNode:
		templateNode = args
	case yaml.SequenceNode:
		if len(args.Content) != 2 || args.Content[1].Kind != yaml.MappingNode {
			return nil, fmt.Errorf("Fn::Sub 的清單寫法必須是 [字串, 變數 mapping] (第 %d 行)", args.Line)
		}
		templateNode = args.Content[0]
		definitions := args.Content[1]
		for i := 0; i+1 < len(definitions.Content); i += 2 {
			value, err := v.renderResolved(definitions.Content[i+1])
			if err != nil {
				return nil, err
			}
			text, isText := value.(string)
			if !isText {
				imported, isImport := digValue(value, "Fn::ImportValue")
				importedName, nameIsText := imported.(string)
				if !isImport || !nameIsText {
					return nil, fmt.Errorf("Fn::Sub 的變數 %s 必須化簡成字串或匯入的名稱 (第 %d 行)", definitions.Content[i].Value, definitions.Content[i+1].Line)
				}
				text = importPlaceholderOpen + importedName + "}"
			}
			variables[definitions.Content[i].Value] = text
		}
	default:
		return nil, fmt.Errorf("Fn::Sub 的參數必須是字串或清單 (第 %d 行)", args.Line)
	}
	if templateNode.Kind != yaml.ScalarNode {
		return nil, fmt.Errorf("Fn::Sub 的樣板必須是字串 (第 %d 行)", templateNode.Line)
	}

	return subPlaceholder.ReplaceAllStringFunc(templateNode.Value, func(placeholder string) string {
		name := placeholder[2 : len(placeholder)-1]
		if value, found := variables[name]; found {
			return value
		}
		if _, isParameter := v.Template.Parameters[name]; isParameter {
			if value, hasValue := v.Effective[name]; hasValue {
				return value
			}
		}
		return placeholder
	}), nil
}

// renderFindInMap 化簡 Fn::FindInMap：三個運算元先化簡成字串，再到模板的 Mappings 查值，
// 查到的值依它的形狀化簡：純文字是字串，清單是 []any，mapping 是 map[string]any，
// 所以對照值是字串清單時，呼叫端拿到的就是那份清單 (不會變成空字串)。
func (v *environmentView) renderFindInMap(args *yaml.Node) (any, error) {
	if args.Kind != yaml.SequenceNode || len(args.Content) != 3 {
		return nil, fmt.Errorf("Fn::FindInMap 需要剛好 3 個運算元 (第 %d 行)", args.Line)
	}
	keys := make([]string, 0, len(args.Content))
	for _, operand := range args.Content {
		value, err := v.renderResolved(operand)
		if err != nil {
			return nil, err
		}
		text, isText := value.(string)
		if !isText {
			return nil, fmt.Errorf("Fn::FindInMap 的運算元必須化簡成字串 (第 %d 行)", operand.Line)
		}
		keys = append(keys, text)
	}
	found, err := v.Template.FindInMap(keys[0], keys[1], keys[2])
	if err != nil {
		return nil, err
	}
	return v.renderResolved(found)
}

// properties 回傳一個實際會建立的資源，其 Properties 化簡後的樣子 (一個 map)；
// 資源沒有實際建立、沒有 Properties 或化簡失敗時讓測試立刻失敗。
func (v *environmentView) properties(t *testing.T, logicalID string) map[string]any {
	t.Helper()
	resource, active := v.Active[logicalID]
	if !active {
		t.Fatalf("%s：資源 %s 沒有實際建立 (不在這個環境的資源清單裡)", v.Name, logicalID)
	}
	value, err := v.render(resource.Properties)
	if err != nil {
		t.Fatalf("%s：化簡資源 %s 的 Properties 失敗：%v", v.Name, logicalID, err)
	}
	fields, isObject := value.(map[string]any)
	if !isObject {
		t.Fatalf("%s：資源 %s 的 Properties 化簡後不是 mapping：%s", v.Name, logicalID, describeValue(value))
	}
	return fields
}

// inlinePolicyStatements 回傳角色內嵌政策 (Policies 清單) 裡名為 policyName 的那一份政策：
// 先確認政策文件的版本是 2012-10-17，再整理成 statement 清單，依模板的順序排列。
// 角色沒有這份政策、版本不對或政策文件有問題時讓測試立刻失敗。
func (v *environmentView) inlinePolicyStatements(t *testing.T, roleID, policyName string) []policyStatement {
	t.Helper()
	policies, isList := v.properties(t, roleID)["Policies"].([]any)
	if !isList {
		t.Fatalf("%s：資源 %s 沒有 Policies 清單", v.Name, roleID)
	}
	for _, raw := range policies {
		policy, isObject := raw.(map[string]any)
		if !isObject {
			continue
		}
		if name, _ := policy["PolicyName"].(string); name != policyName {
			continue
		}
		requireString(t, v.Name+" 的 "+roleID+" 內嵌政策的版本", mustDig(t, roleID, policy, "PolicyDocument", "Version"), "2012-10-17")
		statements, err := decodeStatements(policy["PolicyDocument"])
		if err != nil {
			t.Fatalf("%s：解析資源 %s 的內嵌政策 %s 失敗：%v", v.Name, roleID, policyName, err)
		}
		return statements
	}
	t.Fatalf("%s：資源 %s 的 Policies 裡找不到名為 %s 的內嵌政策", v.Name, roleID, policyName)
	return nil
}

// policyStatement 是 IAM 政策文件裡的一個 statement，Action、Resource 與 Condition 的值一律整理成清單，
// 這樣模板寫成單一字串或清單都能和預期的內容比對；Resource 直接匯入其他 stack 的值時，整理成 ${ImportValue:名稱} 的文字 (見 asResourceList)。
type policyStatement struct {
	// Sid 是 statement 的識別名稱；沒有寫時是空字串。
	Sid string
	// Effect 是 Allow 或 Deny。
	Effect string
	// Actions 是 Action 欄位的內容，依模板寫的順序排列。
	Actions []string
	// Resources 是 Resource 欄位的內容，依模板寫的順序排列。
	Resources []string
	// Conditions 是 Condition 欄位的內容：條件運算子 -> 條件鍵 -> 值的清單；沒有 Condition 時是 nil。
	Conditions map[string]map[string][]string
}

// newStatement 建出一個 Effect 為 Allow、沒有 Condition 的預期 statement。
func newStatement(sid string, actions []string, resources []string) policyStatement {
	return policyStatement{Sid: sid, Effect: "Allow", Actions: actions, Resources: resources}
}

// decodeStatements 把化簡後的政策文件 (含 Version 與 Statement) 整理成 statement 清單。
// 文件不是 mapping、沒有 Statement 清單，或 statement 缺少 Action 或 Resource 時回傳錯誤。
func decodeStatements(document any) ([]policyStatement, error) {
	fields, isObject := document.(map[string]any)
	if !isObject {
		return nil, fmt.Errorf("政策文件不是 mapping：%s", describeValue(document))
	}
	rawStatements, isList := fields["Statement"].([]any)
	if !isList {
		return nil, fmt.Errorf("政策文件的 Statement 不是清單：%s", describeValue(fields["Statement"]))
	}

	statements := make([]policyStatement, 0, len(rawStatements))
	for index, raw := range rawStatements {
		item, isItemObject := raw.(map[string]any)
		if !isItemObject {
			return nil, fmt.Errorf("第 %d 個 statement 不是 mapping：%s", index+1, describeValue(raw))
		}

		var statement policyStatement
		statement.Sid, _ = item["Sid"].(string)
		statement.Effect, _ = item["Effect"].(string)
		var ok bool
		if statement.Actions, ok = asStringList(item["Action"]); !ok {
			return nil, fmt.Errorf("第 %d 個 statement 的 Action 不是字串或字串清單：%s", index+1, describeValue(item["Action"]))
		}
		if statement.Resources, ok = asResourceList(item["Resource"]); !ok {
			return nil, fmt.Errorf("第 %d 個 statement 的 Resource 不是字串、字串清單或匯入的值 (Fn::ImportValue)：%s", index+1, describeValue(item["Resource"]))
		}
		if rawCondition, hasCondition := item["Condition"]; hasCondition {
			condition, err := decodeCondition(rawCondition)
			if err != nil {
				return nil, fmt.Errorf("第 %d 個 statement 的 Condition 有問題：%w", index+1, err)
			}
			statement.Conditions = condition
		}
		statements = append(statements, statement)
	}
	return statements, nil
}

// decodeCondition 把化簡後的 Condition 整理成「條件運算子 -> 條件鍵 -> 值的清單」。
func decodeCondition(raw any) (map[string]map[string][]string, error) {
	operators, isObject := raw.(map[string]any)
	if !isObject {
		return nil, fmt.Errorf("Condition 不是 mapping：%s", describeValue(raw))
	}
	condition := make(map[string]map[string][]string, len(operators))
	for operator, rawKeys := range operators {
		keys, isKeysObject := rawKeys.(map[string]any)
		if !isKeysObject {
			return nil, fmt.Errorf("條件運算子 %s 的內容不是 mapping：%s", operator, describeValue(rawKeys))
		}
		condition[operator] = make(map[string][]string, len(keys))
		for key, rawValues := range keys {
			values, isList := asStringList(rawValues)
			if !isList {
				return nil, fmt.Errorf("條件鍵 %s 的值不是字串或字串清單：%s", key, describeValue(rawValues))
			}
			condition[operator][key] = values
		}
	}
	return condition, nil
}

// digValue 沿著 mapping 的鍵一層一層往下找；任何一層找不到，或不是 mapping 時回傳 (nil, false)。
func digValue(value any, path ...string) (any, bool) {
	current := value
	for _, key := range path {
		fields, isObject := current.(map[string]any)
		if !isObject {
			return nil, false
		}
		next, found := fields[key]
		if !found {
			return nil, false
		}
		current = next
	}
	return current, true
}

// mustDig 和 digValue 一樣沿著鍵往下找，但找不到時讓測試立刻失敗；what 說明這個值是什麼，只用在失敗訊息。
func mustDig(t *testing.T, what string, value any, path ...string) any {
	t.Helper()
	found, ok := digValue(value, path...)
	if !ok {
		t.Fatalf("%s：找不到 %s", what, strings.Join(path, "."))
	}
	return found
}

// mustList 確認值是剛好有 wantLen 個項目的清單並回傳項目；不符時讓測試立刻失敗，what 只用在失敗訊息。
func mustList(t *testing.T, what string, value any, wantLen int) []any {
	t.Helper()
	items, isList := value.([]any)
	if !isList {
		t.Fatalf("%s 應為清單，實際是 %s", what, describeValue(value))
	}
	if len(items) != wantLen {
		t.Fatalf("%s 應有 %d 個項目，實際有 %d 個：%s", what, wantLen, len(items), describeValue(value))
	}
	return items
}

// mustObject 確認值是 mapping 並回傳；不是時讓測試立刻失敗，what 只用在失敗訊息。
func mustObject(t *testing.T, what string, value any) map[string]any {
	t.Helper()
	fields, isObject := value.(map[string]any)
	if !isObject {
		t.Fatalf("%s 應為 mapping，實際是 %s", what, describeValue(value))
	}
	return fields
}

// asStringList 把字串、字串清單 ([]any 或 []string) 整理成 []string；單一字串當成只有一個項目的清單。
// 值是別種型別，或清單裡有不是字串的項目時回傳 (nil, false)。
func asStringList(value any) ([]string, bool) {
	switch typed := value.(type) {
	case string:
		return []string{typed}, true
	case []string:
		return typed, true
	case []any:
		items := make([]string, 0, len(typed))
		for _, element := range typed {
			text, isText := element.(string)
			if !isText {
				return nil, false
			}
			items = append(items, text)
		}
		return items, true
	}
	return nil, false
}

// importedValueText 判斷值是不是只含 Fn::ImportValue 一個鍵、值是字串的 mapping (化簡後的 Fn::ImportValue 長這樣，見 renderIntrinsic)；
// 是的話回傳 ${ImportValue:名稱} 的文字 (寫法與放在 Fn::Sub 變數裡的匯入相同，見 importPlaceholderOpen) 與 true，否則回傳 ("", false)。
func importedValueText(value any) (string, bool) {
	fields, isObject := value.(map[string]any)
	if !isObject || len(fields) != 1 {
		return "", false
	}
	name, isText := fields["Fn::ImportValue"].(string)
	if !isText {
		return "", false
	}
	return importPlaceholderOpen + name + "}", true
}

// asResourceList 把 statement 的 Resource 整理成 []string：規則同 asStringList (字串、字串清單，單一字串當成只有一個項目的清單)，
// 另外接受直接匯入其他 stack 的值 (例如任務服務函式的 ARN)：Resource 本身，或清單裡的某個項目，是只含 Fn::ImportValue 一個鍵、值是字串的 mapping 時，
// 轉成 ${ImportValue:名稱} 的文字 (見 importedValueText)。
// 這個寬鬆只給 Resource：Action 與 Condition 仍然只用 asStringList，不接受匯入的值，因為匯入的值只可能是資源的名稱或 ARN。
// 值是別種型別，或清單裡有不是字串也不是匯入的項目時回傳 (nil, false)。
func asResourceList(value any) ([]string, bool) {
	if text, isImport := importedValueText(value); isImport {
		return []string{text}, true
	}
	items, isList := value.([]any)
	if !isList {
		return asStringList(value)
	}
	resources := make([]string, 0, len(items))
	for _, element := range items {
		if text, isImport := importedValueText(element); isImport {
			resources = append(resources, text)
			continue
		}
		text, isText := element.(string)
		if !isText {
			return nil, false
		}
		resources = append(resources, text)
	}
	return resources, true
}

// sortedFieldNames 回傳 mapping 全部的鍵並排序，用來確認屬性「剛好是這幾個，不多也不少」。
func sortedFieldNames(fields map[string]any) []string {
	return slices.Sorted(maps.Keys(fields))
}

// describeValue 把任意值轉成縮排的 JSON 文字，只用在失敗訊息。
func describeValue(value any) string {
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Sprintf("%v", value)
	}
	return string(encoded)
}

// requireEqual 確認 got 與 want 完全相同 (深層比對)，不同時回報錯誤並印出雙方的內容；what 說明這是什麼，只用在失敗訊息。
func requireEqual(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s 不符：\n實際：%s\n預期：%s", what, describeValue(got), describeValue(want))
	}
}

// requireString 確認 got 是字串而且等於 want，不符時回報錯誤。
func requireString(t *testing.T, what string, got any, want string) {
	t.Helper()
	text, isText := got.(string)
	if !isText {
		t.Errorf("%s 應為字串 %q，實際是 %s", what, want, describeValue(got))
		return
	}
	if text != want {
		t.Errorf("%s 應為 %q，實際是 %q", what, want, text)
	}
}

// requireStrings 確認 got 是字串 (或字串清單) 而且內容與順序都等於 want，不符時回報錯誤。
func requireStrings(t *testing.T, what string, got any, want ...string) {
	t.Helper()
	items, isList := asStringList(got)
	if !isList {
		t.Errorf("%s 應為字串清單 %q，實際是 %s", what, want, describeValue(got))
		return
	}
	if !slices.Equal(items, want) {
		t.Errorf("%s 應為 %q，實際是 %q", what, want, items)
	}
}

// requireFieldNames 確認 mapping 的鍵剛好等於 want (不論順序)，不多也不少，不符時回報錯誤。
func requireFieldNames(t *testing.T, what string, fields map[string]any, want ...string) {
	t.Helper()
	sortedWant := slices.Sorted(slices.Values(want))
	got := sortedFieldNames(fields)
	if !slices.Equal(got, sortedWant) {
		t.Errorf("%s 的屬性應剛好是 %q，實際是 %q", what, sortedWant, got)
	}
}

// requireKeyMissing 確認 mapping 裡沒有指定的鍵，有的話回報錯誤；what 說明這個 mapping 是什麼。
func requireKeyMissing(t *testing.T, what string, fields map[string]any, key string) {
	t.Helper()
	if value, found := fields[key]; found {
		t.Errorf("%s 不應該有 %s，實際是 %s", what, key, describeValue(value))
	}
}

// collectStrings 回傳節點底下所有純量節點的文字 (含 mapping 的鍵)，不含 YAML 註解；
// 用來掃描模板裡有沒有不該出現的字樣。
func collectStrings(node *yaml.Node) []string {
	if node == nil {
		return nil
	}
	var texts []string
	if node.Kind == yaml.ScalarNode {
		texts = append(texts, node.Value)
	}
	for _, child := range node.Content {
		texts = append(texts, collectStrings(child)...)
	}
	return texts
}

// collectIntrinsicNames 走訪節點底下所有節點，把出現過的內建函式長格式名稱 (例如 Fn::If、Ref) 記進 names。
func collectIntrinsicNames(node *yaml.Node, names map[string]bool) {
	if node == nil {
		return
	}
	if in, isFunction := contract.AsIntrinsic(node); isFunction {
		names[in.Name] = true
	}
	for _, child := range node.Content {
		collectIntrinsicNames(child, names)
	}
}

// collectIfConditionNames 走訪節點底下所有節點，把每個 Fn::If 引用的條件名稱 (第一個運算元) 記進 names。
func collectIfConditionNames(node *yaml.Node, names map[string]bool) {
	if node == nil {
		return
	}
	if in, isFunction := contract.AsIntrinsic(node); isFunction && in.Name == "Fn::If" {
		if in.Args.Kind == yaml.SequenceNode && len(in.Args.Content) > 0 {
			names[in.Args.Content[0].Value] = true
		}
	}
	for _, child := range node.Content {
		collectIfConditionNames(child, names)
	}
}

// collectImportedNames 走訪節點底下所有節點，把每個 Fn::ImportValue 匯入的 export 名稱 (寫在 Fn::Sub 裡的樣板字串，
// 例如 ${Environment}-JobServiceFunctionArn) 依出現順序加進 names；匯入的寫法不是「Fn::ImportValue 搭配純字串的 Fn::Sub」時，
// 記下 unrecognizedImport，讓測試能指出這種不合規定的寫法。
func collectImportedNames(node *yaml.Node, names *[]string) {
	if node == nil {
		return
	}
	if in, isFunction := contract.AsIntrinsic(node); isFunction && in.Name == "Fn::ImportValue" {
		if sub, isSub := contract.AsIntrinsic(in.Args); isSub && sub.Name == "Fn::Sub" && sub.Args.Kind == yaml.ScalarNode {
			*names = append(*names, sub.Args.Value)
		} else {
			*names = append(*names, unrecognizedImport)
		}
	}
	for _, child := range node.Content {
		collectImportedNames(child, names)
	}
}

// unrecognizedImport 是 collectImportedNames 遇到無法辨認的匯入寫法時，記下的標記文字。
const unrecognizedImport = "(無法辨認的匯入寫法)"

// requireDeletionPolicyClassification 確認模板裡「每一個」資源 (不論條件是否成立) 的刪除政策都符合根套件的分類表
// (分類表與檢查規則見 contract.CheckDeletionPolicies，photo-resources、photo-storage、API Gateway 與 AI 解析器四份模板共用)，有不符的每一處都回報錯誤。
func requireDeletionPolicyClassification(t *testing.T, tpl *contract.Template) {
	t.Helper()
	for _, problem := range contract.CheckDeletionPolicies(tpl) {
		t.Error(problem)
	}
}

// readRepoText 讀取 repo 裡的一個文字檔 (路徑以 repo 根目錄起算)，讀不到時讓測試立刻失敗。
func readRepoText(t *testing.T, relativePath string) string {
	t.Helper()
	path, err := contract.RepoPath(relativePath)
	if err != nil {
		t.Fatalf("找不到 %s 的位置：%v", relativePath, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("讀取 %s 失敗：%v", relativePath, err)
	}
	return string(data)
}

// repoFileExists 判斷 repo 裡的一個檔案是否存在 (路徑以 repo 根目錄起算)。
func repoFileExists(t *testing.T, relativePath string) bool {
	t.Helper()
	path, err := contract.RepoPath(relativePath)
	if err != nil {
		t.Fatalf("找不到 %s 的位置：%v", relativePath, err)
	}
	_, err = os.Stat(path)
	return err == nil
}

// accountIDLines 回傳文字裡每一個「剛好 12 位的連續數字」所在的行號 (從 1 開始)。
// 只回傳行號、不回傳數字本身，這樣失敗訊息印在公開的 CI log 時也不會洩漏疑似的帳號 ID。
func accountIDLines(text string) []int {
	var lines []int
	for _, span := range digitRun.FindAllStringIndex(text, -1) {
		if span[1]-span[0] == accountIDLength {
			lines = append(lines, 1+strings.Count(text[:span[0]], "\n"))
		}
	}
	return lines
}

// requireNoAccountIdentifiers 確認 repo 裡的一個檔案 (模板或參數檔，路徑以 repo 根目錄起算) 沒有任何 12 位數字。
// 帳號 ID 與含帳號 ID 的 ARN 都會被這個檢查抓到；帳號一律要用 ${AWS::AccountId} 取得。
func requireNoAccountIdentifiers(t *testing.T, relativePath string) {
	t.Helper()
	for _, line := range accountIDLines(readRepoText(t, relativePath)) {
		t.Errorf("%s 第 %d 行含有 12 位數字，看起來像 AWS 帳號 ID (內容不顯示，以免洩漏)；帳號一律用 ${AWS::AccountId} 取得，不可寫死", relativePath, line)
	}
}
