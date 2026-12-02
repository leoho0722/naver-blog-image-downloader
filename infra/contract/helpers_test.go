package contract

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// testdataDir 是測試樣本所在的資料夾，相對於測試執行時的目錄 (infra/contract)。
const testdataDir = "testdata"

// intrinsicsFixture 是涵蓋各種簡寫標籤、條件與資源寫法的固定樣本檔名。
const intrinsicsFixture = "intrinsics.yaml"

// fixtureConditionNames 是固定樣本 Conditions 區段裡全部九個條件的名稱 (依字母排序)，
// 求值結果必須剛好包含這些名稱，不多也不少。
var fixtureConditionNames = []string{
	"AiParserEnabled",
	"AiParserEnabledBool",
	"DefaultPrefix",
	"IsProd",
	"IsTest",
	"LongRetention",
	"NotProd",
	"ProdOrAiParser",
	"TestWithAiParser",
}

// fixturePath 回傳 testdata 底下某個樣本檔的路徑。
func fixturePath(name string) string {
	return filepath.Join(testdataDir, name)
}

// loadFixtureTemplate 載入固定樣本 intrinsics.yaml，載入失敗時讓測試立刻失敗。
func loadFixtureTemplate(t *testing.T) *Template {
	t.Helper()
	tpl, err := LoadTemplate(fixturePath(intrinsicsFixture))
	if err != nil {
		t.Fatalf("載入樣本 %s 失敗：%v", intrinsicsFixture, err)
	}
	return tpl
}

// parseNode 用 yaml.v3 把一小段 YAML 文字解析成節點 (回傳最上層那個節點，不含 document 外層)，
// 用來臨時建出各種內建函式的寫法；它不經過 LoadTemplate，所以不會檢查標籤或重複鍵。
func parseNode(t *testing.T, text string) *yaml.Node {
	t.Helper()
	var document yaml.Node
	if err := yaml.Unmarshal([]byte(text), &document); err != nil {
		t.Fatalf("測試用的 YAML 文字 %q 不是合法的 YAML：%v", text, err)
	}
	if document.Kind != yaml.DocumentNode || len(document.Content) != 1 {
		t.Fatalf("測試用的 YAML 文字 %q 解析後應該剛好有一個節點，實際是 %s", text, describeNode(&document))
	}
	return document.Content[0]
}

// writeTempFile 在這個測試專屬的暫存資料夾裡建立一個檔案，回傳檔案路徑；測試結束後會自動清除。
func writeTempFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("寫入暫存檔 %s 失敗：%v", path, err)
	}
	return path
}

// requireErrorContains 確認 err 不是 nil，而且錯誤訊息包含每一段指定的文字。
// 只檢查「有錯誤」不夠：函式也可能因為別的原因 (例如還沒實作) 而出錯，
// 所以每個預期失敗的情況都要指定錯誤訊息裡應該出現的名稱，確認是為了預期的原因而失敗。
func requireErrorContains(t *testing.T, err error, wants ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("預期要回傳錯誤 (訊息應包含 %q)，實際沒有錯誤", wants)
	}
	for _, want := range wants {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("錯誤訊息應包含 %q，實際是：%v", want, err)
		}
	}
}

// sortedKeys 回傳 map 全部的鍵並排序，讓測試可以和固定的清單比較。
func sortedKeys[V any](m map[string]V) []string {
	return slices.Sorted(maps.Keys(m))
}

// kindName 把節點種類轉成好讀的名稱，只用在失敗訊息。
func kindName(kind yaml.Kind) string {
	switch kind {
	case yaml.DocumentNode:
		return "DocumentNode"
	case yaml.SequenceNode:
		return "SequenceNode"
	case yaml.MappingNode:
		return "MappingNode"
	case yaml.ScalarNode:
		return "ScalarNode"
	case yaml.AliasNode:
		return "AliasNode"
	}
	return fmt.Sprintf("Kind(%d)", kind)
}

// describeNode 把節點的種類、標籤、內容與行號寫成一段文字，只用在失敗訊息。
func describeNode(node *yaml.Node) string {
	if node == nil {
		return "nil"
	}
	return fmt.Sprintf("{%s tag=%q value=%q line=%d}", kindName(node.Kind), node.Tag, node.Value, node.Line)
}

// mustAt 沿著 mapping 的鍵逐層取出節點，找不到就讓測試立刻失敗。
func mustAt(t *testing.T, node *yaml.Node, path ...string) *yaml.Node {
	t.Helper()
	got, ok := Lookup(node, path...)
	if !ok || got == nil {
		t.Fatalf("在節點 %s 裡找不到路徑 %s", describeNode(node), strings.Join(path, "."))
	}
	return got
}

// requireKeyAbsent 確認 mapping 節點裡沒有指定的鍵。
func requireKeyAbsent(t *testing.T, node *yaml.Node, key string) {
	t.Helper()
	if got, ok := Lookup(node, key); ok {
		t.Errorf("鍵 %s 應該不存在，實際存在：%s", key, describeNode(got))
	}
}

// mustIntrinsic 確認節點是指定名稱的內建函式，並回傳整理後的結果。
func mustIntrinsic(t *testing.T, node *yaml.Node, wantName string) Intrinsic {
	t.Helper()
	if node == nil {
		t.Fatalf("預期節點是 %s，實際是 nil", wantName)
	}
	got, ok := AsIntrinsic(node)
	if !ok {
		t.Fatalf("預期節點是 %s，但 AsIntrinsic 認不出來：%s", wantName, describeNode(node))
	}
	if got.Name != wantName {
		t.Fatalf("內建函式名稱應為 %q，實際為 %q (第 %d 行)", wantName, got.Name, node.Line)
	}
	if got.Args == nil {
		t.Fatalf("%s (第 %d 行) 的 Args 不該是 nil", wantName, node.Line)
	}
	return got
}

// requireIntrinsicScalar 確認節點是指定名稱的內建函式，而且它的參數是內容為 wantArg 的純量節點。
func requireIntrinsicScalar(t *testing.T, node *yaml.Node, wantName, wantArg string) Intrinsic {
	t.Helper()
	got := mustIntrinsic(t, node, wantName)
	requireScalar(t, got.Args, wantArg)
	return got
}

// requireScalar 確認節點是純量節點，而且內容等於 want。
func requireScalar(t *testing.T, node *yaml.Node, want string) {
	t.Helper()
	if node == nil || node.Kind != yaml.ScalarNode {
		t.Fatalf("預期是內容為 %q 的純量節點，實際是 %s", want, describeNode(node))
	}
	if node.Value != want {
		t.Fatalf("純量內容應為 %q，實際為 %q (第 %d 行)", want, node.Value, node.Line)
	}
}

// requireSequence 確認節點是剛好有 wantLen 個項目的清單，並回傳這些項目。
func requireSequence(t *testing.T, node *yaml.Node, wantLen int) []*yaml.Node {
	t.Helper()
	if node == nil || node.Kind != yaml.SequenceNode {
		t.Fatalf("預期是含 %d 個項目的清單，實際是 %s", wantLen, describeNode(node))
	}
	if len(node.Content) != wantLen {
		t.Fatalf("清單 (第 %d 行) 應有 %d 個項目，實際有 %d 個", node.Line, wantLen, len(node.Content))
	}
	return node.Content
}

// requireGetAttParts 確認 GetAttParts 對這個 Fn::GetAtt 回傳預期的資源名稱與屬性名稱。
func requireGetAttParts(t *testing.T, in Intrinsic, wantResource, wantAttribute string) {
	t.Helper()
	resource, attribute, err := GetAttParts(in)
	if err != nil {
		t.Fatalf("GetAttParts 不該失敗：%v", err)
	}
	if resource != wantResource || attribute != wantAttribute {
		t.Fatalf("GetAttParts 應回傳 (%q, %q)，實際是 (%q, %q)", wantResource, wantAttribute, resource, attribute)
	}
}

// containsIntrinsic 走訪節點底下所有節點，判斷是否有任何一個是指定名稱的內建函式。
func containsIntrinsic(node *yaml.Node, name string) bool {
	if node == nil {
		return false
	}
	if got, ok := AsIntrinsic(node); ok && got.Name == name {
		return true
	}
	for _, child := range node.Content {
		if containsIntrinsic(child, name) {
			return true
		}
	}
	return false
}

// containsNoValue 走訪節點底下所有節點，判斷是否還有任何 Ref: AWS::NoValue (簡寫或長格式)。
func containsNoValue(node *yaml.Node) bool {
	if node == nil {
		return false
	}
	if got, ok := AsIntrinsic(node); ok && got.Name == "Ref" && got.Args != nil && got.Args.Value == "AWS::NoValue" {
		return true
	}
	for _, child := range node.Content {
		if containsNoValue(child) {
			return true
		}
	}
	return false
}
