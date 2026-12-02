package contract

import (
	"slices"
	"testing"

	"gopkg.in/yaml.v3"
)

// activeCase 是 TestActiveResourcesAndResolve 裡「依條件過濾資源」的一組輸入與預期。
type activeCase struct {
	// name 是子測試名稱。
	name string
	// params 是求值條件用的參數值。
	params map[string]string
	// wantActive 是預期會建立的資源邏輯名稱 (依字母排序)。
	wantActive []string
}

// evaluateFixture 以指定的參數值求出固定樣本的條件結果，失敗時讓測試立刻失敗。
func evaluateFixture(t *testing.T, tpl *Template, params map[string]string) map[string]bool {
	t.Helper()
	conds, err := tpl.EvaluateConditions(params)
	if err != nil {
		t.Fatalf("EvaluateConditions(%v) 不該失敗：%v", params, err)
	}
	return conds
}

// TestActiveResourcesAndResolve 確認兩件事：
// 一是 ActiveResources 在某組參數下排除條件為 false 的資源；
// 二是 Resolve 選對 Fn::If 的分支、移除 AWS::NoValue (簡寫與長格式都算，mapping 項目與清單項目都算)，
// 其他內建函式保持原樣，而且不修改傳入的原節點。
func TestActiveResourcesAndResolve(t *testing.T) {
	tpl := loadFixtureTemplate(t)

	t.Run("ActiveResources 依條件過濾資源", func(t *testing.T) {
		cases := []activeCase{
			{
				"test 且沒有啟用 AI 解析器",
				map[string]string{"Environment": "test"},
				[]string{"ParserRole", "PhotoBucket"},
			},
			{
				"test 且啟用 AI 解析器",
				map[string]string{"Environment": "test", "EnableAiParser": "true"},
				[]string{"ParserFunction", "ParserPermission", "ParserRole", "PhotoBucket"},
			},
			{
				"prod 且沒有啟用 AI 解析器",
				map[string]string{"Environment": "prod"},
				[]string{"ParserRole", "PhotoBucket", "ProdAlarmTopic"},
			},
			{
				"prod 且啟用 AI 解析器 (ParserPermission 只在 test 才有)",
				map[string]string{"Environment": "prod", "EnableAiParser": "true"},
				[]string{"ParserFunction", "ParserRole", "PhotoBucket", "ProdAlarmTopic"},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				active, err := tpl.ActiveResources(evaluateFixture(t, tpl, tc.params))
				if err != nil {
					t.Fatalf("ActiveResources 不該失敗：%v", err)
				}
				if got := sortedKeys(active); !slices.Equal(got, tc.wantActive) {
					t.Errorf("實際會建立的資源應為 %q，實際為 %q", tc.wantActive, got)
				}
				for id, resource := range active {
					if resource.LogicalID != id {
						t.Errorf("鍵 %s 對應的資源 LogicalID 應相同，實際為 %q", id, resource.LogicalID)
					}
				}
			})
		}
	})

	t.Run("ActiveResources 遇到未知的條件名稱會失敗", func(t *testing.T) {
		conds := evaluateFixture(t, tpl, map[string]string{"Environment": "test"})
		delete(conds, "TestWithAiParser")

		active, err := tpl.ActiveResources(conds)
		requireErrorContains(t, err, "TestWithAiParser")
		if active != nil {
			t.Errorf("出錯時不該回傳資源，實際回傳 %q", sortedKeys(active))
		}
	})

	t.Run("Resolve 在 test 環境選 Fn::If 的第二個分支", func(t *testing.T) {
		conds := evaluateFixture(t, tpl, map[string]string{"Environment": "test"})
		resolved, err := Resolve(tpl.Resources["ParserRole"].Properties, conds)
		if err != nil {
			t.Fatalf("Resolve 不該失敗：%v", err)
		}

		// IsTest 為 true：PermissionsBoundary 選第二項，也就是 !Sub。
		requireIntrinsicScalar(t, mustAt(t, resolved, "PermissionsBoundary"), "Fn::Sub", "arn:${AWS::Partition}:iam::${AWS::AccountId}:policy/${NamePrefix}-boundary")

		// IsProd 為 false：清單裡第二項是 AWS::NoValue，整個項目要被移除，只剩第一項。
		policies := requireSequence(t, mustAt(t, resolved, "ManagedPolicyArns"), 1)
		requireIntrinsicScalar(t, policies[0], "Fn::Sub", "arn:${AWS::Partition}:iam::aws:policy/service-role/AWSLambdaBasicExecutionRole")

		// 長格式的 Ref: AWS::NoValue：整個 MaxSessionDuration 屬性要被移除。
		requireKeyAbsent(t, resolved, "MaxSessionDuration")

		// Description 選到長格式的 Ref: AWS::StackName，它不是 AWS::NoValue，所以保留。
		requireIntrinsicScalar(t, mustAt(t, resolved, "Description"), "Ref", "AWS::StackName")

		// 其他內建函式保持原樣。
		mustIntrinsic(t, mustAt(t, resolved, "RoleName"), "Fn::Join")

		if containsIntrinsic(resolved, "Fn::If") {
			t.Errorf("Resolve 之後不該還有 Fn::If")
		}
		if containsNoValue(resolved) {
			t.Errorf("Resolve 之後不該還有 Ref: AWS::NoValue")
		}
	})

	t.Run("Resolve 在 prod 環境選 Fn::If 的第一個分支", func(t *testing.T) {
		conds := evaluateFixture(t, tpl, map[string]string{"Environment": "prod"})
		resolved, err := Resolve(tpl.Resources["ParserRole"].Properties, conds)
		if err != nil {
			t.Fatalf("Resolve 不該失敗：%v", err)
		}

		// IsTest 為 false：PermissionsBoundary 選到 AWS::NoValue，整個屬性要被移除。
		requireKeyAbsent(t, resolved, "PermissionsBoundary")

		// IsProd 為 true：清單保留兩項，第二項是 !Sub。
		policies := requireSequence(t, mustAt(t, resolved, "ManagedPolicyArns"), 2)
		requireIntrinsicScalar(t, policies[1], "Fn::Sub", "arn:${AWS::Partition}:iam::${AWS::AccountId}:policy/${NamePrefix}-prod-extra")

		// 長格式的 Fn::If 選到第一個分支，各是一般的純量。
		requireScalar(t, mustAt(t, resolved, "MaxSessionDuration"), "7200")
		requireScalar(t, mustAt(t, resolved, "Description"), "正式環境的解析角色")

		if containsIntrinsic(resolved, "Fn::If") {
			t.Errorf("Resolve 之後不該還有 Fn::If")
		}
		if containsNoValue(resolved) {
			t.Errorf("Resolve 之後不該還有 Ref: AWS::NoValue")
		}
	})

	t.Run("沒有 Fn::If 的節點 Resolve 之後內容不變", func(t *testing.T) {
		conds := evaluateFixture(t, tpl, map[string]string{"Environment": "prod", "EnableAiParser": "true"})
		original := tpl.Resources["ParserFunction"].Properties

		resolved, err := Resolve(original, conds)
		if err != nil {
			t.Fatalf("Resolve 不該失敗：%v", err)
		}
		wantYAML, err := yaml.Marshal(original)
		if err != nil {
			t.Fatalf("序列化原節點失敗：%v", err)
		}
		gotYAML, err := yaml.Marshal(resolved)
		if err != nil {
			t.Fatalf("序列化 Resolve 的結果失敗：%v", err)
		}
		if string(gotYAML) != string(wantYAML) {
			t.Errorf("沒有 Fn::If 的節點 Resolve 之後應該不變 (包含簡寫標籤)。\n原本：\n%s\n實際：\n%s", wantYAML, gotYAML)
		}
	})

	t.Run("Resolve 回傳深拷貝，不修改原節點", func(t *testing.T) {
		conds := evaluateFixture(t, tpl, map[string]string{"Environment": "test"})
		original := tpl.Resources["ParserRole"].Properties

		resolved, err := Resolve(original, conds)
		if err != nil {
			t.Fatalf("Resolve 不該失敗：%v", err)
		}
		if resolved == original {
			t.Fatalf("Resolve 應回傳新的節點，實際回傳了同一個節點")
		}

		// 原節點裡的 Fn::If 與 NoValue 都還在。
		mustIntrinsic(t, mustAt(t, original, "PermissionsBoundary"), "Fn::If")
		mustAt(t, original, "MaxSessionDuration")

		// 修改結果不會影響原節點。
		resolved.Content[0].Value = "已被修改"
		if original.Content[0].Value == "已被修改" {
			t.Errorf("修改 Resolve 的結果不該影響原節點")
		}
	})
}

// resolveText 把一段 YAML 文字解析後，以指定的條件結果呼叫 Resolve，回傳化簡後的節點。
func resolveText(t *testing.T, text string, conds map[string]bool) *yaml.Node {
	t.Helper()
	resolved, err := Resolve(parseNode(t, text), conds)
	if err != nil {
		t.Fatalf("Resolve(%q) 不該失敗：%v", text, err)
	}
	return resolved
}

// TestResolveEdgeCases 確認 Resolve 的細節：Fn::If 巢狀、長格式、化簡後的分支裡還有 Fn::If 或 NoValue、
// 清單項目的 NoValue、其他內建函式不動。
func TestResolveEdgeCases(t *testing.T) {
	t.Run("巢狀的 Fn::If", func(t *testing.T) {
		resolved := resolveText(t, "!If [A, !If [B, x, y], z]", map[string]bool{"A": true, "B": false})
		requireScalar(t, resolved, "y")
	})

	t.Run("條件為 false 時選第三項", func(t *testing.T) {
		resolved := resolveText(t, "!If [A, x, y]", map[string]bool{"A": false})
		requireScalar(t, resolved, "y")
	})

	t.Run("長格式的 Fn::If", func(t *testing.T) {
		resolved := resolveText(t, "Fn::If: [A, x, y]\n", map[string]bool{"A": true})
		requireScalar(t, resolved, "x")
	})

	t.Run("被選中的分支裡還有 NoValue", func(t *testing.T) {
		resolved := resolveText(t, "k: !If [A, {inner: !If [B, v, !Ref 'AWS::NoValue']}, w]\n", map[string]bool{"A": true, "B": false})
		inner := mustAt(t, resolved, "k")
		if inner.Kind != yaml.MappingNode || len(inner.Content) != 0 {
			t.Errorf("inner 的值被移除後，k 應該是空的 mapping，實際是 %s", describeNode(inner))
		}
	})

	t.Run("清單裡的 NoValue 整個項目被移除", func(t *testing.T) {
		resolved := resolveText(t, "[a, !Ref 'AWS::NoValue', b]", map[string]bool{})
		items := requireSequence(t, resolved, 2)
		requireScalar(t, items[0], "a")
		requireScalar(t, items[1], "b")
	})

	t.Run("其他內建函式保持原樣", func(t *testing.T) {
		resolved := resolveText(t, "k: !Sub 'x-${Y}'\nm: !Ref Environment\n", map[string]bool{})
		requireIntrinsicScalar(t, mustAt(t, resolved, "k"), "Fn::Sub", "x-${Y}")
		requireIntrinsicScalar(t, mustAt(t, resolved, "m"), "Ref", "Environment")
	})
}

// resolveErrorCase 是 TestResolveRejectsInvalidIf 的一組輸入與預期。
type resolveErrorCase struct {
	// name 是子測試名稱。
	name string
	// text 是 YAML 文字。
	text string
	// wantInError 是錯誤訊息裡必須出現的文字 (函式名稱或條件名稱)。
	wantInError string
}

// TestResolveRejectsInvalidIf 確認 Fn::If 寫錯 (運算元個數不對、條件名稱不是純文字) 或引用不存在的條件時回傳錯誤。
func TestResolveRejectsInvalidIf(t *testing.T) {
	cases := []resolveErrorCase{
		{"只有兩個運算元", "!If [A, x]", "Fn::If"},
		{"有四個運算元", "!If [A, x, y, z]", "Fn::If"},
		{"條件名稱不是純文字", "!If [[A], x, y]", "Fn::If"},
		{"引用不存在的條件", "!If [NoSuchCondition, x, y]", "NoSuchCondition"},
		{"藏在 mapping 深處的未知條件", "a:\n  b:\n    - !If [NoSuchCondition, x, y]\n", "NoSuchCondition"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resolved, err := Resolve(parseNode(t, tc.text), map[string]bool{"A": true})
			requireErrorContains(t, err, tc.wantInError)
			if resolved != nil {
				t.Errorf("出錯時不該回傳節點，實際回傳 %s", describeNode(resolved))
			}
		})
	}
}

// lookupSample 是 TestLookup 用的 YAML 文字。
const lookupSample = "a:\n  b:\n    c: value\n  list: [x, y]\nd: !Ref Foo\n"

// TestLookup 確認 Lookup 沿著 mapping 的鍵逐層往下找：找得到、找不到、不能鑽進清單、
// 沒給路徑時回傳節點本身、傳入 nil 時回傳 false。
func TestLookup(t *testing.T) {
	root := parseNode(t, lookupSample)

	t.Run("逐層往下找到純量", func(t *testing.T) {
		requireScalar(t, mustAt(t, root, "a", "b", "c"), "value")
	})

	t.Run("找到清單", func(t *testing.T) {
		requireSequence(t, mustAt(t, root, "a", "list"), 2)
	})

	t.Run("找到帶簡寫標籤的值", func(t *testing.T) {
		requireIntrinsicScalar(t, mustAt(t, root, "d"), "Ref", "Foo")
	})

	t.Run("沒給路徑時回傳節點本身", func(t *testing.T) {
		got, ok := Lookup(root)
		if !ok || got != root {
			t.Errorf("沒給路徑時應回傳節點本身，實際是 (%s, %t)", describeNode(got), ok)
		}
	})

	t.Run("找不到的情況", func(t *testing.T) {
		cases := [][]string{
			{"missing"},
			{"a", "missing"},
			{"a", "b", "c", "deeper"},
			{"a", "list", "x"},
		}
		for _, path := range cases {
			if got, ok := Lookup(root, path...); ok {
				t.Errorf("路徑 %q 應該找不到，實際找到 %s", path, describeNode(got))
			}
		}
		if got, ok := Lookup(nil, "a"); ok {
			t.Errorf("傳入 nil 時應該找不到，實際找到 %s", describeNode(got))
		}
	})
}
