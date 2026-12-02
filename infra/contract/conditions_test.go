package contract

import (
	"strings"
	"testing"
)

// conditionResult 建出「固定樣本九個條件的完整預期結果」：trueNames 列出的條件為 true，其餘都是 false。
// 列了樣本沒有的條件名稱時，預期結果會多出一個鍵，測試會因此失敗，所以打錯字也不會被放過。
func conditionResult(trueNames ...string) map[string]bool {
	result := make(map[string]bool, len(fixtureConditionNames))
	for _, name := range fixtureConditionNames {
		result[name] = false
	}
	for _, name := range trueNames {
		result[name] = true
	}
	return result
}

// evaluateCase 是 TestEvaluateConditions 的一組輸入與預期。
type evaluateCase struct {
	// name 是子測試名稱。
	name string
	// params 是傳給 EvaluateConditions 的參數值。
	params map[string]string
	// want 是預期的完整條件結果 (九個條件各自的 true 或 false)。
	want map[string]bool
}

// TestEvaluateConditions 以多組參數值確認固定樣本九個條件的求值結果，
// 涵蓋 Fn::Equals (字串常值、Ref、YAML 布林 true、FindInMap)、Fn::And、Fn::Or、Fn::Not 與 Condition，
// 以及參數省略時改用 Default。
func TestEvaluateConditions(t *testing.T) {
	tpl := loadFixtureTemplate(t)

	cases := []evaluateCase{
		{
			"test 且啟用 AI 解析器",
			map[string]string{"Environment": "test", "EnableAiParser": "true"},
			conditionResult("AiParserEnabled", "AiParserEnabledBool", "DefaultPrefix", "IsTest", "NotProd", "ProdOrAiParser", "TestWithAiParser"),
		},
		{
			"test 且省略 EnableAiParser (使用預設值 false)",
			map[string]string{"Environment": "test"},
			conditionResult("DefaultPrefix", "IsTest", "NotProd"),
		},
		{
			"prod 且省略 EnableAiParser (使用預設值 false)",
			map[string]string{"Environment": "prod"},
			conditionResult("DefaultPrefix", "IsProd", "LongRetention", "ProdOrAiParser"),
		},
		{
			"prod 且啟用 AI 解析器",
			map[string]string{"Environment": "prod", "EnableAiParser": "true"},
			conditionResult("AiParserEnabled", "AiParserEnabledBool", "DefaultPrefix", "IsProd", "LongRetention", "ProdOrAiParser"),
		},
		{
			"test 且明確指定 false，NamePrefix 改成 other",
			map[string]string{"Environment": "test", "EnableAiParser": "false", "NamePrefix": "other"},
			conditionResult("IsTest", "NotProd"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tpl.EvaluateConditions(tc.params)
			if err != nil {
				t.Fatalf("EvaluateConditions(%v) 不該失敗：%v", tc.params, err)
			}
			if len(got) != len(tc.want) {
				t.Errorf("結果應有 %d 個條件，實際有 %d 個：%v", len(tc.want), len(got), got)
			}
			for _, name := range fixtureConditionNames {
				gotValue, ok := got[name]
				if !ok {
					t.Errorf("結果缺少條件 %s", name)
					continue
				}
				if gotValue != tc.want[name] {
					t.Errorf("條件 %s 應為 %t，實際為 %t", name, tc.want[name], gotValue)
				}
			}
		})
	}
}

// invalidInputCase 是 TestEvaluateConditionsRejectsInvalidInput 的一組輸入與預期。
type invalidInputCase struct {
	// name 是子測試名稱。
	name string
	// path 是要求值的模板檔路徑。
	path string
	// params 是傳給 EvaluateConditions 的參數值。
	params map[string]string
	// wantInError 是錯誤訊息裡必須出現的文字 (出問題的參數值、參數名稱或條件名稱)。
	wantInError []string
}

// TestEvaluateConditionsRejectsInvalidInput 確認不合理的輸入會大聲失敗，而不是默默求出一個答案：
// 模板沒宣告的參數、不在 AllowedValues 內的值 (區分大小寫)、缺值且沒有預設值，以及條件循環參照。
func TestEvaluateConditionsRejectsInvalidInput(t *testing.T) {
	fixture := fixturePath(intrinsicsFixture)

	cases := []invalidInputCase{
		{
			"未宣告的參數",
			fixture,
			map[string]string{"Environment": "test", "Bogus": "x"},
			[]string{"Bogus"},
		},
		{
			"值不在 AllowedValues 內",
			fixture,
			map[string]string{"Environment": "staging"},
			[]string{"staging"},
		},
		{
			"值只有大小寫和 AllowedValues 不同",
			fixture,
			map[string]string{"Environment": "test", "EnableAiParser": "TRUE"},
			[]string{"TRUE"},
		},
		{
			"缺值且沒有預設值 (只給了別的參數)",
			fixture,
			map[string]string{"EnableAiParser": "true"},
			[]string{"Environment"},
		},
		{
			"缺值且沒有預設值 (完全沒給參數)",
			fixture,
			nil,
			[]string{"Environment"},
		},
		{
			"條件循環參照",
			fixturePath("condition-cycle.yaml"),
			map[string]string{"Environment": "test"},
			[]string{"CycleA", "CycleB"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tpl, err := LoadTemplate(tc.path)
			if err != nil {
				t.Fatalf("載入 %s 失敗：%v", tc.path, err)
			}
			got, err := tpl.EvaluateConditions(tc.params)
			requireErrorContains(t, err, tc.wantInError...)
			if got != nil {
				t.Errorf("出錯時不該回傳條件結果，實際回傳 %v", got)
			}
		})
	}
}

// templateWithCondition 把一個條件運算式包成最小的模板：宣告 Environment 參數 (只允許 test 與 prod)，
// 條件名稱固定叫 Check，另有一個名叫 Bucket 的資源；沒有 Mappings 區段。
func templateWithCondition(expr string) string {
	return "Parameters:\n" +
		"  Environment:\n" +
		"    Type: String\n" +
		"    AllowedValues: [test, prod]\n" +
		"Conditions:\n" +
		"  Check: " + expr + "\n" +
		"Resources:\n" +
		"  Bucket:\n" +
		"    Type: AWS::S3::Bucket\n"
}

// evaluateInline 把一個條件運算式包成最小模板後載入，以 Environment=test 求值，回傳求值結果與錯誤。
func evaluateInline(t *testing.T, expr string) (map[string]bool, error) {
	t.Helper()
	path := writeTempFile(t, "inline.yaml", templateWithCondition(expr))
	tpl, err := LoadTemplate(path)
	if err != nil {
		t.Fatalf("載入內嵌模板失敗 (條件運算式 %s)：%v", expr, err)
	}
	return tpl.EvaluateConditions(map[string]string{"Environment": "test"})
}

// invalidExpressionCase 是 TestEvaluateConditionsRejectsInvalidExpressions 的一組輸入與預期。
type invalidExpressionCase struct {
	// name 是子測試名稱。
	name string
	// expr 是條件運算式的 YAML 寫法。
	expr string
	// wantInError 是錯誤訊息裡必須出現的文字 (出問題的函式名稱、參數名稱或條件名稱)。
	wantInError string
}

// TestEvaluateConditionsRejectsInvalidExpressions 確認各種不合法或不支援的條件運算式都會回傳錯誤，
// 而不是被當成 false 或略過：運算元個數不對、Equals 的運算元種類不支援、Ref 指到虛擬參數／未宣告的參數／資源、
// 引用不存在的條件、條件引用自己、FindInMap 找不到對照表、不支援的函式。
func TestEvaluateConditionsRejectsInvalidExpressions(t *testing.T) {
	cases := []invalidExpressionCase{
		{"Equals 只有一個運算元", "!Equals [!Ref Environment]", "Fn::Equals"},
		{"Equals 有三個運算元", "!Equals [a, b, c]", "Fn::Equals"},
		{"Equals 的運算元是 Join", "!Equals [!Join ['-', [a, b]], a-b]", "Fn::Join"},
		{"Equals 的運算元是 Sub", "!Equals [!Sub 'x-${Environment}', x-test]", "Fn::Sub"},
		{"Equals 的運算元是清單", "!Equals [[a], a]", "Fn::Equals"},
		{"Ref 指到虛擬參數", "!Equals [!Ref 'AWS::Region', us-east-1]", "AWS::Region"},
		{"Ref 指到未宣告的參數", "!Equals [!Ref NoSuchParam, a]", "NoSuchParam"},
		{"Ref 指到資源而不是參數", "!Equals [!Ref Bucket, a]", "Bucket"},
		{"引用不存在的條件", "!And [!Condition Missing, !Equals [a, a]]", "Missing"},
		{"條件引用自己", "!Not [!Condition Check]", "Check"},
		{"Or 只有一個運算元", "!Or [!Equals [a, a]]", "Fn::Or"},
		{"Not 有兩個運算元", "!Not [!Equals [a, a], !Equals [a, a]]", "Fn::Not"},
		{"FindInMap 找不到對照表", "!Equals [!FindInMap [NoSuchMap, test, Key], a]", "NoSuchMap"},
		{"不支援的函式當作條件", "!Join ['-', [a, b]]", "Fn::Join"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := evaluateInline(t, tc.expr)
			requireErrorContains(t, err, tc.wantInError)
			if got != nil {
				t.Errorf("出錯時不該回傳條件結果，實際回傳 %v", got)
			}
		})
	}
}

// equalsOperands 產生 n 個以逗號分隔的運算元 (每個都是會得到 true 的 !Equals [a, a])。
func equalsOperands(n int) string {
	return strings.TrimSuffix(strings.Repeat("!Equals [a, a], ", n), ", ")
}

// operandCountCase 是 TestEvaluateConditionsOperandCounts 的一組輸入與預期。
type operandCountCase struct {
	// name 是子測試名稱。
	name string
	// expr 是條件運算式的 YAML 寫法。
	expr string
	// wantInError 是預期的錯誤訊息文字 (函式名稱)；空字串表示應該求值成功且結果為 true。
	wantInError string
}

// TestEvaluateConditionsOperandCounts 確認 Fn::And 與 Fn::Or 接受 2 到 10 個運算元、Fn::Not 剛好 1 個，
// 數量剛好在界線上 (2、10、1) 要成功，超出一個 (1、11、2) 要失敗。
func TestEvaluateConditionsOperandCounts(t *testing.T) {
	cases := []operandCountCase{
		{"And 2 個運算元", "!And [" + equalsOperands(2) + "]", ""},
		{"And 10 個運算元", "!And [" + equalsOperands(10) + "]", ""},
		{"And 1 個運算元", "!And [" + equalsOperands(1) + "]", "Fn::And"},
		{"And 11 個運算元", "!And [" + equalsOperands(11) + "]", "Fn::And"},
		{"Or 2 個運算元", "!Or [" + equalsOperands(2) + "]", ""},
		{"Or 10 個運算元", "!Or [" + equalsOperands(10) + "]", ""},
		{"Or 1 個運算元", "!Or [" + equalsOperands(1) + "]", "Fn::Or"},
		{"Or 11 個運算元", "!Or [" + equalsOperands(11) + "]", "Fn::Or"},
		{"Not 1 個運算元", "!Not [!Equals [a, b]]", ""},
		{"Not 2 個運算元", "!Not [" + equalsOperands(2) + "]", "Fn::Not"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := evaluateInline(t, tc.expr)
			if tc.wantInError != "" {
				requireErrorContains(t, err, tc.wantInError)
				return
			}
			if err != nil {
				t.Fatalf("條件運算式 %s 不該失敗：%v", tc.expr, err)
			}
			if value, ok := got["Check"]; !ok || !value {
				t.Errorf("條件 Check 應為 true，實際結果是 %v", got)
			}
		})
	}
}
