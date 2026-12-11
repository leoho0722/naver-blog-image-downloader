package shared

import (
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
	"gopkg.in/yaml.v3"
)

// importPlaceholderOpen 是「匯入其他 stack 的值」(Fn::ImportValue) 放進 Fn::Sub 變數時，化簡後字串裡的寫法開頭：
// 例如匯入 test-PhotoBucketName 會化簡成 ${ImportValue:test-PhotoBucketName}，結尾是右大括號 (與 infra/contract/aiparser 的寫法相同)。
const importPlaceholderOpen = "${ImportValue:"

// unrecognizedImport 是 collectImportedNames 遇到無法辨認的匯入寫法時，記下的標記文字。
const unrecognizedImport = "(無法辨認的匯入寫法)"

// environmentView 是「同一份模板套上某個環境的參數檔」之後的檢視：
// 求值與化簡的邏輯都在根套件的 contract.EnvironmentView (欄位與 Render 直接沿用)，
// 這裡只加上接 testing.T 的薄包裝 (properties、policyStatements)，出錯時讓測試立刻失敗。
type environmentView struct {
	// EnvironmentView 是根套件求出的檢視，Name、Template、Given、Effective、Conditions、Active 與 Render 都從它而來。
	*contract.EnvironmentView
}

// loadEnvironmentView 載入 templatePath 這份模板 (以 repo 根目錄起算的路徑)，套上 stackName 的參數檔，
// 再疊上 extra (測試要模擬「本機額外傳入的受保護值」時使用，沒有就傳 nil)，求出條件與實際會建立的資源。
// 任何一步失敗都讓測試立刻失敗。
func loadEnvironmentView(t *testing.T, templatePath, stackName string, extra map[string]string) *environmentView {
	t.Helper()
	view, err := contract.LoadEnvironmentView(templatePath, stackName, extra)
	if err != nil {
		t.Fatal(err)
	}
	return &environmentView{EnvironmentView: view}
}

// properties 回傳一個實際會建立的資源，其 Properties 化簡後的樣子 (一個 map)；
// 資源沒有實際建立、沒有 Properties 或化簡失敗時讓測試立刻失敗。
// 化簡前先把 Fn::Sub 變數裡的 Fn::ImportValue 換成 ${ImportValue:名稱} 的純文字 (見 inlineImportedSubVariables)，
// 因為根套件的化簡只接受化簡成字串的 Fn::Sub 變數；S3 權限的 ARN 以匯入的儲存桶名稱組成，才能像其他欄位一樣整段比對。
func (v *environmentView) properties(t *testing.T, logicalID string) map[string]any {
	t.Helper()
	patched := *v.EnvironmentView
	if resource, active := v.Active[logicalID]; active {
		inlined, err := v.inlineImportedSubVariables(resource.Properties)
		if err != nil {
			t.Fatalf("%s：整理資源 %s 的 Properties 失敗：%v", v.Name, logicalID, err)
		}
		resource.Properties = inlined
		patched.Active = map[string]contract.Resource{logicalID: resource}
	}
	fields, err := patched.Properties(logicalID)
	if err != nil {
		t.Fatal(err)
	}
	return fields
}

// inlineImportedSubVariables 回傳節點的副本 (原本的節點不會被修改)，副本裡每個 Fn::Sub 變數對照中的 Fn::ImportValue，
// 都換成 ${ImportValue:名稱} 的純文字：匯入的名稱先化簡成字串 (例如 !Sub "${Environment}-PhotoBucketName" 化簡成 test-PhotoBucketName)。
// 換成純文字之後，Fn::Sub 就能照常把它代入樣板字串，化簡後的 ARN 例如 arn:${AWS::Partition}:s3:::${ImportValue:test-PhotoBucketName}/jobs/*。
// 匯入的名稱化簡後不是字串時回傳錯誤。
func (v *environmentView) inlineImportedSubVariables(node *yaml.Node) (*yaml.Node, error) {
	if node == nil {
		return nil, nil
	}
	copied := *node
	copied.Content = make([]*yaml.Node, len(node.Content))
	for i, child := range node.Content {
		inlined, err := v.inlineImportedSubVariables(child)
		if err != nil {
			return nil, err
		}
		copied.Content[i] = inlined
	}

	sub, isFunction := contract.AsIntrinsic(&copied)
	if !isFunction || sub.Name != "Fn::Sub" || sub.Args.Kind != yaml.SequenceNode || len(sub.Args.Content) != 2 || sub.Args.Content[1].Kind != yaml.MappingNode {
		return &copied, nil
	}
	// 變數對照是「名稱、值」交錯的清單，值在奇數位置；上面已經是副本，直接換掉不會動到原本的節點。
	variables := sub.Args.Content[1]
	for i := 1; i < len(variables.Content); i += 2 {
		imported, isImport := contract.AsIntrinsic(variables.Content[i])
		if !isImport || imported.Name != "Fn::ImportValue" {
			continue
		}
		name, err := v.Render(imported.Args)
		if err != nil {
			return nil, err
		}
		text, isText := name.(string)
		if !isText {
			return nil, fmt.Errorf("第 %d 行匯入的名稱化簡後不是字串：%s", imported.Args.Line, contract.DescribeValue(name))
		}
		variables.Content[i] = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: importPlaceholderOpen + text + "}", Line: variables.Content[i].Line}
	}
	return &copied, nil
}

// collectImportedNames 走訪節點底下所有節點，把每個 Fn::ImportValue 匯入的 export 名稱 (寫在 Fn::Sub 裡的樣板字串，
// 例如 ${Environment}-PhotoBucketName) 依出現順序加進 names；匯入的寫法不是「Fn::ImportValue 搭配純字串的 Fn::Sub」時，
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

// policyStatements 回傳一個受管政策 (AWS::IAM::ManagedPolicy) 的 PolicyDocument 裡全部的 statement，依模板的順序排列。
func (v *environmentView) policyStatements(t *testing.T, logicalID string) []policyStatement {
	t.Helper()
	document, found := contract.DigValue(v.properties(t, logicalID), "PolicyDocument")
	if !found {
		t.Fatalf("%s：資源 %s 沒有 PolicyDocument", v.Name, logicalID)
	}
	statements, err := decodeStatements(document)
	if err != nil {
		t.Fatalf("%s：解析資源 %s 的政策文件失敗：%v", v.Name, logicalID, err)
	}
	return statements
}

// roleStatements 回傳一個執行角色 (AWS::IAM::Role) 實際擁有的全部 statement：
// 先是附加的受管政策 (ManagedPolicyArns，以 !Ref 附加，依附加的順序)，再是內嵌政策 (Policies，依模板的順序)；
// 每份政策裡的 statement 也依模板的順序排列。角色沒有受管政策或沒有內嵌政策時，那一部分就是空的。
func (v *environmentView) roleStatements(t *testing.T, logicalID string) []policyStatement {
	t.Helper()
	role := v.properties(t, logicalID)
	var statements []policyStatement

	if raw, hasManaged := role["ManagedPolicyArns"]; hasManaged {
		attached, isList := contract.AsStringList(raw)
		if !isList {
			t.Fatalf("%s：角色 %s 的 ManagedPolicyArns 不是字串清單：%s", v.Name, logicalID, contract.DescribeValue(raw))
		}
		for _, reference := range attached {
			// 受管政策以 !Ref 附加，化簡後是 ${邏輯名稱}。
			policyID := strings.TrimSuffix(strings.TrimPrefix(reference, "${"), "}")
			statements = append(statements, v.policyStatements(t, policyID)...)
		}
	}

	if raw, hasInline := role["Policies"]; hasInline {
		policies, isList := raw.([]any)
		if !isList {
			t.Fatalf("%s：角色 %s 的 Policies 不是清單：%s", v.Name, logicalID, contract.DescribeValue(raw))
		}
		for index, rawPolicy := range policies {
			what := fmt.Sprintf("%s 的角色 %s 的第 %d 份內嵌政策", v.Name, logicalID, index+1)
			policy := mustObject(t, what, rawPolicy)
			decoded, err := decodeStatements(mustDig(t, what, policy, "PolicyDocument"))
			if err != nil {
				t.Fatalf("%s：解析政策文件失敗：%v", what, err)
			}
			statements = append(statements, decoded...)
		}
	}
	return statements
}

// policyStatement 是 IAM 政策文件裡的一個 statement，Action、Resource 與 Condition 的值一律整理成清單，
// 這樣模板寫成單一字串或清單都能和預期的內容比對。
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

// withCondition 回傳加上一個條件的 statement 複本：operator 是條件運算子 (例如 StringLike)，key 是條件鍵，values 是條件值。
func (s policyStatement) withCondition(operator, key string, values ...string) policyStatement {
	s.Conditions = map[string]map[string][]string{operator: {key: values}}
	return s
}

// decodeStatements 把化簡後的政策文件 (含 Version 與 Statement) 整理成 statement 清單。
// 文件不是 mapping、沒有 Statement 清單，或 statement 缺少 Action 或 Resource 時回傳錯誤。
func decodeStatements(document any) ([]policyStatement, error) {
	fields, isObject := document.(map[string]any)
	if !isObject {
		return nil, fmt.Errorf("政策文件不是 mapping：%s", contract.DescribeValue(document))
	}
	rawStatements, isList := fields["Statement"].([]any)
	if !isList {
		return nil, fmt.Errorf("政策文件的 Statement 不是清單：%s", contract.DescribeValue(fields["Statement"]))
	}

	statements := make([]policyStatement, 0, len(rawStatements))
	for index, raw := range rawStatements {
		item, isItemObject := raw.(map[string]any)
		if !isItemObject {
			return nil, fmt.Errorf("第 %d 個 statement 不是 mapping：%s", index+1, contract.DescribeValue(raw))
		}

		var statement policyStatement
		statement.Sid, _ = item["Sid"].(string)
		statement.Effect, _ = item["Effect"].(string)
		var ok bool
		if statement.Actions, ok = contract.AsStringList(item["Action"]); !ok {
			return nil, fmt.Errorf("第 %d 個 statement 的 Action 不是字串或字串清單：%s", index+1, contract.DescribeValue(item["Action"]))
		}
		if statement.Resources, ok = contract.AsStringList(item["Resource"]); !ok {
			return nil, fmt.Errorf("第 %d 個 statement 的 Resource 不是字串或字串清單：%s", index+1, contract.DescribeValue(item["Resource"]))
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
		return nil, fmt.Errorf("Condition 不是 mapping：%s", contract.DescribeValue(raw))
	}
	condition := make(map[string]map[string][]string, len(operators))
	for operator, rawKeys := range operators {
		keys, isKeysObject := rawKeys.(map[string]any)
		if !isKeysObject {
			return nil, fmt.Errorf("條件運算子 %s 的內容不是 mapping：%s", operator, contract.DescribeValue(rawKeys))
		}
		condition[operator] = make(map[string][]string, len(keys))
		for key, rawValues := range keys {
			values, isList := contract.AsStringList(rawValues)
			if !isList {
				return nil, fmt.Errorf("條件鍵 %s 的值不是字串或字串清單：%s", key, contract.DescribeValue(rawValues))
			}
			condition[operator][key] = values
		}
	}
	return condition, nil
}

// mustDig 沿著鍵往下找 (做法見 contract.DigValue)，但找不到時讓測試立刻失敗；what 說明這個值是什麼，只用在失敗訊息。
func mustDig(t *testing.T, what string, value any, path ...string) any {
	t.Helper()
	found, ok := contract.DigValue(value, path...)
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
		t.Fatalf("%s 應為清單，實際是 %s", what, contract.DescribeValue(value))
	}
	if len(items) != wantLen {
		t.Fatalf("%s 應有 %d 個項目，實際有 %d 個：%s", what, wantLen, len(items), contract.DescribeValue(value))
	}
	return items
}

// mustObject 確認值是 mapping 並回傳；不是時讓測試立刻失敗，what 只用在失敗訊息。
func mustObject(t *testing.T, what string, value any) map[string]any {
	t.Helper()
	fields, isObject := value.(map[string]any)
	if !isObject {
		t.Fatalf("%s 應為 mapping，實際是 %s", what, contract.DescribeValue(value))
	}
	return fields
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

// requireEqual 確認 got 與 want 完全相同 (深層比對)，不同時回報錯誤並印出雙方的內容；what 說明這是什麼，只用在失敗訊息。
func requireEqual(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s 不符：\n實際：%s\n預期：%s", what, contract.DescribeValue(got), contract.DescribeValue(want))
	}
}

// requireString 確認 got 是字串而且等於 want，不符時回報錯誤。
func requireString(t *testing.T, what string, got any, want string) {
	t.Helper()
	text, isText := got.(string)
	if !isText {
		t.Errorf("%s 應為字串 %q，實際是 %s", what, want, contract.DescribeValue(got))
		return
	}
	if text != want {
		t.Errorf("%s 應為 %q，實際是 %q", what, want, text)
	}
}

// requireStrings 確認 got 是字串 (或字串清單) 而且內容與順序都等於 want，不符時回報錯誤。
func requireStrings(t *testing.T, what string, got any, want ...string) {
	t.Helper()
	items, isList := contract.AsStringList(got)
	if !isList {
		t.Errorf("%s 應為字串清單 %q，實際是 %s", what, want, contract.DescribeValue(got))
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
	got := slices.Sorted(maps.Keys(fields))
	if !slices.Equal(got, sortedWant) {
		t.Errorf("%s 的屬性應剛好是 %q，實際是 %q", what, sortedWant, got)
	}
}

// requireKeyMissing 確認 mapping 裡沒有指定的鍵，有的話回報錯誤；what 說明這個 mapping 是什麼。
func requireKeyMissing(t *testing.T, what string, fields map[string]any, key string) {
	t.Helper()
	if value, found := fields[key]; found {
		t.Errorf("%s 不應該有 %s，實際是 %s", what, key, contract.DescribeValue(value))
	}
}

// requireNoWhatsNewInTemplate 確認模板已經沒有 What's New 的痕跡 (偵測的做法與涵蓋範圍見 contract.FindRetiredWhatsNewTraces)，有的話每一處都回報錯誤。
func requireNoWhatsNewInTemplate(t *testing.T, view *environmentView) {
	t.Helper()
	for _, problem := range contract.FindRetiredWhatsNewTraces(view.Template) {
		t.Errorf("%s：%s", view.Name, problem)
	}
}

// requireDeletionPolicyClassification 確認模板裡「每一個」資源 (不論條件是否成立) 的刪除政策都符合根套件的分類表
// (分類表與檢查規則見 contract.CheckDeletionPolicies)，有不符的每一處都回報錯誤。
func requireDeletionPolicyClassification(t *testing.T, tpl *contract.Template) {
	t.Helper()
	for _, problem := range contract.CheckDeletionPolicies(tpl) {
		t.Error(problem)
	}
}

// requireNoAccountIdentifiers 確認 repo 裡的一個檔案 (模板或參數檔，路徑以 repo 根目錄起算) 沒有任何 12 位數字
// (偵測的做法見 contract.CheckNoAccountIdentifiers)；有的話每一處都回報錯誤，讀不到檔案時讓測試立刻失敗。
func requireNoAccountIdentifiers(t *testing.T, relativePath string) {
	t.Helper()
	problems, err := contract.CheckNoAccountIdentifiers(relativePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, problem := range problems {
		t.Error(problem)
	}
}
