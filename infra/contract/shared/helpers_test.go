package shared

import (
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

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
func (v *environmentView) properties(t *testing.T, logicalID string) map[string]any {
	t.Helper()
	fields, err := v.Properties(logicalID)
	if err != nil {
		t.Fatal(err)
	}
	return fields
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

// parameterPattern 回傳模板參數的 AllowedPattern 編譯後的規則；沒有這項設定或規則寫錯時讓測試立刻失敗。
// 規則會錨定成「整個值都要符合」(包成 ^(?:規則)$ 再編譯)：CloudFormation 比對 AllowedPattern 時整個值都必須符合，
// 直接比對會讓沒寫 ^ 與 $ 的規則誤放行只有一部分符合的值。
func parameterPattern(t *testing.T, tpl *contract.Template, name string) *regexp.Regexp {
	t.Helper()
	node, found := contract.Lookup(tpl.Document, "Parameters", name, "AllowedPattern")
	if !found {
		t.Fatalf("參數 %s 沒有 AllowedPattern", name)
	}
	pattern, err := regexp.Compile("^(?:" + node.Value + ")$")
	if err != nil {
		t.Fatalf("參數 %s 的 AllowedPattern 不是有效的規則：%v", name, err)
	}
	return pattern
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
