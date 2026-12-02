package contract

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// intrinsicCase 是「同一個內建函式的簡寫與長格式寫法」的一組輸入與預期。
type intrinsicCase struct {
	// short 是簡寫標籤的 YAML 寫法。
	short string
	// long 是長格式 (單一鍵 mapping) 的 YAML 寫法。
	long string
	// wantName 是 Intrinsic.Name 應該得到的長格式名稱。
	wantName string
	// wantKind 是 Args 應有的節點種類。
	wantKind yaml.Kind
	// wantItems 是 Args 為清單時應有的項目數；Args 不是清單時為 0。
	wantItems int
	// wantScalar 是 Args 為純量時應有的內容；Args 不是純量時為空字串。
	wantScalar string
}

// intrinsicCases 列出全部 17 個內建函式的簡寫與長格式寫法。
var intrinsicCases = []intrinsicCase{
	{"!Ref Environment", "Ref: Environment", "Ref", yaml.ScalarNode, 0, "Environment"},
	{"!Condition IsProd", "Condition: IsProd", "Condition", yaml.ScalarNode, 0, "IsProd"},
	{"!If [IsProd, a, b]", "Fn::If: [IsProd, a, b]", "Fn::If", yaml.SequenceNode, 3, ""},
	{"!Sub 'hello ${Name}'", "Fn::Sub: 'hello ${Name}'", "Fn::Sub", yaml.ScalarNode, 0, "hello ${Name}"},
	{"!GetAtt Fn.Arn", "Fn::GetAtt: Fn.Arn", "Fn::GetAtt", yaml.ScalarNode, 0, "Fn.Arn"},
	{"!ImportValue shared-Name", "Fn::ImportValue: shared-Name", "Fn::ImportValue", yaml.ScalarNode, 0, "shared-Name"},
	{"!Equals [a, b]", "Fn::Equals: [a, b]", "Fn::Equals", yaml.SequenceNode, 2, ""},
	{"!And [!Condition A, !Condition B]", "Fn::And: [{Condition: A}, {Condition: B}]", "Fn::And", yaml.SequenceNode, 2, ""},
	{"!Or [!Condition A, !Condition B]", "Fn::Or: [{Condition: A}, {Condition: B}]", "Fn::Or", yaml.SequenceNode, 2, ""},
	{"!Not [!Condition A]", "Fn::Not: [{Condition: A}]", "Fn::Not", yaml.SequenceNode, 1, ""},
	{"!Join ['-', [a, b]]", "Fn::Join: ['-', [a, b]]", "Fn::Join", yaml.SequenceNode, 2, ""},
	{"!Select [0, [a, b]]", "Fn::Select: [0, [a, b]]", "Fn::Select", yaml.SequenceNode, 2, ""},
	{"!Split [',', 'a,b']", "Fn::Split: [',', 'a,b']", "Fn::Split", yaml.SequenceNode, 2, ""},
	{"!FindInMap [Map, a, b]", "Fn::FindInMap: [Map, a, b]", "Fn::FindInMap", yaml.SequenceNode, 3, ""},
	{"!Base64 hello", "Fn::Base64: hello", "Fn::Base64", yaml.ScalarNode, 0, "hello"},
	{"!Cidr ['10.0.0.0/16', 6, 8]", "Fn::Cidr: ['10.0.0.0/16', 6, 8]", "Fn::Cidr", yaml.SequenceNode, 3, ""},
	{"!GetAZs ''", "Fn::GetAZs: ''", "Fn::GetAZs", yaml.ScalarNode, 0, ""},
}

// checkIntrinsicForm 確認某一段 YAML 文字經 AsIntrinsic 後，得到 tc 預期的名稱與參數形狀。
func checkIntrinsicForm(t *testing.T, text string, tc intrinsicCase) {
	t.Helper()
	got, ok := AsIntrinsic(parseNode(t, text))
	if !ok {
		t.Fatalf("AsIntrinsic 應認得 %q，實際認不出來", text)
	}
	if got.Name != tc.wantName {
		t.Fatalf("%q 的 Name 應為 %q，實際為 %q", text, tc.wantName, got.Name)
	}
	if got.Args == nil {
		t.Fatalf("%q 的 Args 不該是 nil", text)
	}
	if got.Args.Kind != tc.wantKind {
		t.Fatalf("%q 的 Args 種類應為 %s，實際為 %s", text, kindName(tc.wantKind), kindName(got.Args.Kind))
	}
	switch tc.wantKind {
	case yaml.ScalarNode:
		if got.Args.Value != tc.wantScalar {
			t.Errorf("%q 的 Args 內容應為 %q，實際為 %q", text, tc.wantScalar, got.Args.Value)
		}
	case yaml.SequenceNode:
		if len(got.Args.Content) != tc.wantItems {
			t.Errorf("%q 的 Args 應有 %d 個項目，實際有 %d 個", text, tc.wantItems, len(got.Args.Content))
		}
	}
}

// TestAsIntrinsicRecognizesEveryName 確認 17 個內建函式的簡寫標籤與長格式都被認得，
// 而且兩種寫法得到同樣的長格式名稱與參數形狀。
func TestAsIntrinsicRecognizesEveryName(t *testing.T) {
	for _, tc := range intrinsicCases {
		t.Run(tc.wantName+" 簡寫", func(t *testing.T) { checkIntrinsicForm(t, tc.short, tc) })
		t.Run(tc.wantName+" 長格式", func(t *testing.T) { checkIntrinsicForm(t, tc.long, tc) })
	}
}

// TestAsIntrinsicArgsDoNotCarryTheTag 確認 Intrinsic.Args 不再帶著簡寫標籤 (標籤已換成 !! 開頭的標準標籤)，
// 所以對 Args 再呼叫 AsIntrinsic 不會又認成同一個函式；同時確認原節點沒有被修改。
func TestAsIntrinsicArgsDoNotCarryTheTag(t *testing.T) {
	for _, tc := range intrinsicCases {
		t.Run(tc.wantName, func(t *testing.T) {
			shortNode := parseNode(t, tc.short)
			wantTag := strings.Fields(tc.short)[0]
			got, ok := AsIntrinsic(shortNode)
			if !ok {
				t.Fatalf("AsIntrinsic 應認得 %q", tc.short)
			}
			if shortNode.Tag != wantTag {
				t.Errorf("AsIntrinsic 不該修改原節點，標籤應仍是 %q，實際為 %q", wantTag, shortNode.Tag)
			}
			if !strings.HasPrefix(got.Args.Tag, "!!") {
				t.Errorf("簡寫 %q 的 Args 標籤應是 !! 開頭的標準標籤，實際為 %q", tc.short, got.Args.Tag)
			}
			if again, isIntrinsic := AsIntrinsic(got.Args); isIntrinsic {
				t.Errorf("簡寫 %q 的 Args 不該又被認成內建函式 %s", tc.short, again.Name)
			}
		})
	}
}

// notIntrinsicCase 是「不該被認成內建函式」的一組輸入。
type notIntrinsicCase struct {
	// name 是子測試名稱。
	name string
	// text 是 YAML 文字。
	text string
}

// TestLongFormIntrinsicsAreRecognized 確認長格式 (只有一個鍵、鍵名在已知清單內的 mapping) 被認得，
// 包含固定樣本裡以長格式撰寫的屬性，以及長格式外層搭配簡寫內層；
// 也確認鍵不只一個、未知的 Fn:: 名稱、大小寫不符、一般的 mapping 與純量都不會被誤認。
func TestLongFormIntrinsicsAreRecognized(t *testing.T) {
	tpl := loadFixtureTemplate(t)

	t.Run("樣本裡以長格式撰寫的屬性", func(t *testing.T) {
		roleProps := tpl.Resources["ParserRole"].Properties

		// Description 以 Fn::If 加 Ref 的長格式撰寫。
		description := mustIntrinsic(t, mustAt(t, roleProps, "Description"), "Fn::If")
		descriptionArgs := requireSequence(t, description.Args, 3)
		requireScalar(t, descriptionArgs[0], "IsProd")
		requireScalar(t, descriptionArgs[1], "正式環境的解析角色")
		requireIntrinsicScalar(t, descriptionArgs[2], "Ref", "AWS::StackName")

		// MaxSessionDuration 的 Fn::If 第三項是長格式的 Ref: AWS::NoValue。
		maxSession := mustIntrinsic(t, mustAt(t, roleProps, "MaxSessionDuration"), "Fn::If")
		maxSessionArgs := requireSequence(t, maxSession.Args, 3)
		requireScalar(t, maxSessionArgs[0], "IsProd")
		requireScalar(t, maxSessionArgs[1], "7200")
		requireIntrinsicScalar(t, maxSessionArgs[2], "Ref", "AWS::NoValue")

		// 長格式 Fn::ImportValue 的值是簡寫 !Sub。
		variables := mustAt(t, tpl.Resources["ParserFunction"].Properties, "Environment", "Variables")
		imported := mustIntrinsic(t, mustAt(t, variables, "PHOTO_BUCKET"), "Fn::ImportValue")
		requireIntrinsicScalar(t, imported.Args, "Fn::Sub", "${Environment}-PhotoBucketName")
	})

	t.Run("不是內建函式的節點", func(t *testing.T) {
		cases := []notIntrinsicCase{
			{"鍵不只一個的 mapping", "Fn::If: [a, b, c]\nOther: x\n"},
			{"未知的 Fn:: 名稱", "Fn::Bogus: x\n"},
			{"一般的單鍵 mapping", "Key: value\n"},
			{"鍵名大小寫不符 (ref)", "ref: Environment\n"},
			{"鍵名大小寫不符 (fn::if)", "fn::if: [a, b, c]\n"},
			{"空的 mapping", "{}"},
			{"一般的純量", "hello"},
			{"一般的清單", "[a, b]"},
			{"未知的簡寫標籤", "!Bogus x"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if got, ok := AsIntrinsic(parseNode(t, tc.text)); ok {
					t.Errorf("%q 不該被認成內建函式，實際被認成 %s", tc.text, got.Name)
				}
			})
		}
		if got, ok := AsIntrinsic(nil); ok {
			t.Errorf("nil 節點不該被認成內建函式，實際被認成 %s", got.Name)
		}
	})
}

// getAttCase 是 TestGetAttParts 成功情況的一組輸入與預期。
type getAttCase struct {
	// text 是 Fn::GetAtt 的 YAML 寫法。
	text string
	// wantResource 是預期的資源邏輯名稱。
	wantResource string
	// wantAttribute 是預期的屬性名稱。
	wantAttribute string
}

// getAttErrorCase 是 TestGetAttParts 失敗情況的一組輸入與預期。
type getAttErrorCase struct {
	// name 是子測試名稱。
	name string
	// text 是 YAML 寫法。
	text string
}

// TestGetAttParts 確認 GetAttParts 對字串形式與清單形式回傳相同的結果 (屬性名稱可以含點號)，
// 對格式不對的參數或不是 Fn::GetAtt 的函式回傳錯誤。
func TestGetAttParts(t *testing.T) {
	valid := []getAttCase{
		{"!GetAtt Fn.Arn", "Fn", "Arn"},
		{"!GetAtt [Fn, Arn]", "Fn", "Arn"},
		{"!GetAtt Db.Endpoint.Address", "Db", "Endpoint.Address"},
		{"Fn::GetAtt: [Db, Endpoint.Address]\n", "Db", "Endpoint.Address"},
		{"Fn::GetAtt: Fn.Arn\n", "Fn", "Arn"},
	}
	for _, tc := range valid {
		t.Run(tc.text, func(t *testing.T) {
			in, ok := AsIntrinsic(parseNode(t, tc.text))
			if !ok {
				t.Fatalf("AsIntrinsic 應認得 %q", tc.text)
			}
			requireGetAttParts(t, in, tc.wantResource, tc.wantAttribute)
		})
	}

	invalid := []getAttErrorCase{
		{"字串沒有點號", "!GetAtt NoDot"},
		{"清單有三個項目", "!GetAtt [A, B, C]"},
		{"清單只有一個項目", "!GetAtt [A]"},
		{"清單項目不是字串", "!GetAtt [A, [B]]"},
		{"資源名稱是空的", "!GetAtt .Arn"},
		{"屬性名稱是空的", "!GetAtt Fn."},
		{"不是 Fn::GetAtt", "!Ref Environment"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			in, ok := AsIntrinsic(parseNode(t, tc.text))
			if !ok {
				t.Fatalf("AsIntrinsic 應認得 %q", tc.text)
			}
			resource, attribute, err := GetAttParts(in)
			requireErrorContains(t, err, "Fn::GetAtt")
			if resource != "" || attribute != "" {
				t.Errorf("出錯時應回傳空字串，實際回傳 (%q, %q)", resource, attribute)
			}
		})
	}
}
