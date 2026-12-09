package platform

import (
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
// 這裡只加上接 testing.T 的薄包裝 (properties)，出錯時讓測試立刻失敗。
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
