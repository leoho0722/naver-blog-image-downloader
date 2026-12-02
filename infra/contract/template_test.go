package contract

import (
	"path/filepath"
	"slices"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestLoadTemplatePreservesShortFormTags 是整個模組的第一個測試：
// 確認 yaml.v3 的 Node API 載入模板後，!Ref、!Sub、!GetAtt、!ImportValue、!If、!Equals、!And、!Or、!Not、
// !Condition、!FindInMap、!Join、!Select、!Split 這些簡寫標籤都沒有遺失，
// 而且 AsIntrinsic 能把它們還原成正確的長格式名稱與參數形狀。
// 這個測試通過，代表「用 yaml.v3 的 Node API 讀 CloudFormation 簡寫標籤」這個作法可行。
func TestLoadTemplatePreservesShortFormTags(t *testing.T) {
	tpl := loadFixtureTemplate(t)

	if tpl.Path != fixturePath(intrinsicsFixture) {
		t.Errorf("Path 應為 %q，實際為 %q", fixturePath(intrinsicsFixture), tpl.Path)
	}
	if tpl.Document == nil || tpl.Document.Kind != yaml.MappingNode {
		t.Fatalf("Document 應該是最上層的 mapping 節點，實際是 %s", describeNode(tpl.Document))
	}

	t.Run("Conditions 裡的簡寫標籤", func(t *testing.T) {
		// IsTest: !Equals [!Ref Environment, test]
		equals := mustIntrinsic(t, tpl.Conditions["IsTest"], "Fn::Equals")
		operands := requireSequence(t, equals.Args, 2)
		requireIntrinsicScalar(t, operands[0], "Ref", "Environment")
		requireScalar(t, operands[1], "test")

		// AiParserEnabledBool: !Equals [!Ref EnableAiParser, true]，YAML 的 true 要保留成內容 "true"。
		boolEquals := mustIntrinsic(t, tpl.Conditions["AiParserEnabledBool"], "Fn::Equals")
		boolOperands := requireSequence(t, boolEquals.Args, 2)
		requireIntrinsicScalar(t, boolOperands[0], "Ref", "EnableAiParser")
		requireScalar(t, boolOperands[1], "true")

		// DefaultPrefix: !Equals [demo, !Ref NamePrefix]，字串常值在前、Ref 在後。
		prefixEquals := mustIntrinsic(t, tpl.Conditions["DefaultPrefix"], "Fn::Equals")
		prefixOperands := requireSequence(t, prefixEquals.Args, 2)
		requireScalar(t, prefixOperands[0], "demo")
		requireIntrinsicScalar(t, prefixOperands[1], "Ref", "NamePrefix")

		// TestWithAiParser: !And [!Condition IsTest, !Condition AiParserEnabled]
		andExpr := mustIntrinsic(t, tpl.Conditions["TestWithAiParser"], "Fn::And")
		andOperands := requireSequence(t, andExpr.Args, 2)
		requireIntrinsicScalar(t, andOperands[0], "Condition", "IsTest")
		requireIntrinsicScalar(t, andOperands[1], "Condition", "AiParserEnabled")

		// ProdOrAiParser: !Or [!Condition IsProd, !Condition AiParserEnabled]
		orExpr := mustIntrinsic(t, tpl.Conditions["ProdOrAiParser"], "Fn::Or")
		orOperands := requireSequence(t, orExpr.Args, 2)
		requireIntrinsicScalar(t, orOperands[0], "Condition", "IsProd")
		requireIntrinsicScalar(t, orOperands[1], "Condition", "AiParserEnabled")

		// NotProd: !Not [!Condition IsProd]
		notExpr := mustIntrinsic(t, tpl.Conditions["NotProd"], "Fn::Not")
		notOperands := requireSequence(t, notExpr.Args, 1)
		requireIntrinsicScalar(t, notOperands[0], "Condition", "IsProd")

		// LongRetention: !Equals [!FindInMap [EnvironmentSettings, !Ref Environment, LogRetentionDays], "90"]
		retentionEquals := mustIntrinsic(t, tpl.Conditions["LongRetention"], "Fn::Equals")
		retentionOperands := requireSequence(t, retentionEquals.Args, 2)
		findInMap := mustIntrinsic(t, retentionOperands[0], "Fn::FindInMap")
		findInMapArgs := requireSequence(t, findInMap.Args, 3)
		requireScalar(t, findInMapArgs[0], "EnvironmentSettings")
		requireIntrinsicScalar(t, findInMapArgs[1], "Ref", "Environment")
		requireScalar(t, findInMapArgs[2], "LogRetentionDays")
		requireScalar(t, retentionOperands[1], "90")
	})

	t.Run("Resources 裡的簡寫標籤", func(t *testing.T) {
		bucketProps := tpl.Resources["PhotoBucket"].Properties
		roleProps := tpl.Resources["ParserRole"].Properties
		functionProps := tpl.Resources["ParserFunction"].Properties
		permissionProps := tpl.Resources["ParserPermission"].Properties

		// !Sub 的字串形式。
		requireIntrinsicScalar(t, mustAt(t, bucketProps, "BucketName"), "Fn::Sub", "${NamePrefix}-${Environment}-photos")

		// 清單項目裡的 !Ref。
		tags := requireSequence(t, mustAt(t, bucketProps, "Tags"), 1)
		requireIntrinsicScalar(t, mustAt(t, tags[0], "Value"), "Ref", "Environment")

		// !Join ["-", [!Ref NamePrefix, !Ref Environment, parser]]
		join := mustIntrinsic(t, mustAt(t, roleProps, "RoleName"), "Fn::Join")
		joinArgs := requireSequence(t, join.Args, 2)
		requireScalar(t, joinArgs[0], "-")
		joinParts := requireSequence(t, joinArgs[1], 3)
		requireIntrinsicScalar(t, joinParts[0], "Ref", "NamePrefix")
		requireIntrinsicScalar(t, joinParts[1], "Ref", "Environment")
		requireScalar(t, joinParts[2], "parser")

		// !If [IsTest, !Sub "...", !Ref AWS::NoValue]
		boundary := mustIntrinsic(t, mustAt(t, roleProps, "PermissionsBoundary"), "Fn::If")
		boundaryArgs := requireSequence(t, boundary.Args, 3)
		requireScalar(t, boundaryArgs[0], "IsTest")
		requireIntrinsicScalar(t, boundaryArgs[1], "Fn::Sub", "arn:${AWS::Partition}:iam::${AWS::AccountId}:policy/${NamePrefix}-boundary")
		requireIntrinsicScalar(t, boundaryArgs[2], "Ref", "AWS::NoValue")

		// !Sub 的清單形式：第一項是字串，第二項是變數對照。
		subList := mustIntrinsic(t, mustAt(t, functionProps, "FunctionName"), "Fn::Sub")
		subArgs := requireSequence(t, subList.Args, 2)
		requireScalar(t, subArgs[0], "${NamePrefix}-${Suffix}")
		if subArgs[1].Kind != yaml.MappingNode {
			t.Errorf("Fn::Sub 清單形式的第二項應該是 mapping，實際是 %s", describeNode(subArgs[1]))
		}
		requireScalar(t, mustAt(t, subArgs[1], "Suffix"), "parser")

		// !GetAtt 的點號字串形式，和清單形式指向同一個資源與屬性，GetAttParts 的結果要相同。
		dotted := mustIntrinsic(t, mustAt(t, functionProps, "Role"), "Fn::GetAtt")
		requireScalar(t, dotted.Args, "ParserRole.Arn")
		requireGetAttParts(t, dotted, "ParserRole", "Arn")

		variables := mustAt(t, functionProps, "Environment", "Variables")
		listed := mustIntrinsic(t, mustAt(t, variables, "ROLE_ARN"), "Fn::GetAtt")
		listedArgs := requireSequence(t, listed.Args, 2)
		requireScalar(t, listedArgs[0], "ParserRole")
		requireScalar(t, listedArgs[1], "Arn")
		requireGetAttParts(t, listed, "ParserRole", "Arn")

		bucketArn := mustIntrinsic(t, mustAt(t, variables, "BUCKET_ARN"), "Fn::GetAtt")
		requireGetAttParts(t, bucketArn, "PhotoBucket", "Arn")

		// 長格式 Fn::ImportValue 底下是簡寫 !Sub：!Sub 的標籤也要保留。
		imported := mustIntrinsic(t, mustAt(t, variables, "PHOTO_BUCKET"), "Fn::ImportValue")
		requireIntrinsicScalar(t, imported.Args, "Fn::Sub", "${Environment}-PhotoBucketName")

		// 簡寫 !ImportValue 搭配純文字。
		requireIntrinsicScalar(t, mustAt(t, variables, "LEGACY_BUCKET"), "Fn::ImportValue", "legacy-PhotoBucketName")

		// !Select [0, !Split [",", !Ref NamePrefix]]
		selectExpr := mustIntrinsic(t, mustAt(t, variables, "FIRST_HOST"), "Fn::Select")
		selectArgs := requireSequence(t, selectExpr.Args, 2)
		requireScalar(t, selectArgs[0], "0")
		split := mustIntrinsic(t, selectArgs[1], "Fn::Split")
		splitArgs := requireSequence(t, split.Args, 2)
		requireScalar(t, splitArgs[0], ",")
		requireIntrinsicScalar(t, splitArgs[1], "Ref", "NamePrefix")

		// !Ref 指向參數與資源。
		requireIntrinsicScalar(t, mustAt(t, variables, "SECRET_ARN"), "Ref", "SecretArn")
		requireIntrinsicScalar(t, mustAt(t, permissionProps, "FunctionName"), "Ref", "ParserFunction")

		// !FindInMap [EnvironmentSettings, !Ref Environment, ParserTimeout]
		timeout := mustIntrinsic(t, mustAt(t, functionProps, "Timeout"), "Fn::FindInMap")
		timeoutArgs := requireSequence(t, timeout.Args, 3)
		requireScalar(t, timeoutArgs[0], "EnvironmentSettings")
		requireIntrinsicScalar(t, timeoutArgs[1], "Ref", "Environment")
		requireScalar(t, timeoutArgs[2], "ParserTimeout")
	})

	t.Run("Outputs 裡的簡寫標籤", func(t *testing.T) {
		bucketOutput := tpl.Outputs["PhotoBucketName"]
		requireIntrinsicScalar(t, bucketOutput.Value, "Ref", "PhotoBucket")
		requireIntrinsicScalar(t, bucketOutput.ExportName, "Fn::Sub", "${Environment}-PhotoBucketName")

		arnOutput := tpl.Outputs["ParserFunctionArn"]
		requireGetAttParts(t, mustIntrinsic(t, arnOutput.Value, "Fn::GetAtt"), "ParserFunction", "Arn")
	})
}

// parameterExpectation 是固定樣本裡一個參數解析後的預期內容。
type parameterExpectation struct {
	// name 是參數名稱。
	name string
	// paramType 是 Type 欄位的值。
	paramType string
	// hasDefault 表示模板有寫 Default (寫成空字串也算有寫)。
	hasDefault bool
	// defaultValue 是 Default 的內容；hasDefault 為 false 時不使用。
	defaultValue string
	// allowedValues 是 AllowedValues 清單；模板沒寫時是 nil。
	allowedValues []string
	// noEcho 表示 NoEcho 是否為 true。
	noEcho bool
}

// resourceExpectation 是固定樣本裡一個資源解析後的預期內容。
type resourceExpectation struct {
	// logicalID 是資源的邏輯名稱。
	logicalID string
	// resourceType 是資源類型。
	resourceType string
	// condition 是 Condition 欄位；沒寫時是空字串。
	condition string
	// deletionPolicy 是 DeletionPolicy 欄位；沒寫時是空字串。
	deletionPolicy string
	// updateReplacePolicy 是 UpdateReplacePolicy 欄位；沒寫時是空字串。
	updateReplacePolicy string
	// dependsOn 是 DependsOn 攤平後的清單；沒寫時是 nil。
	dependsOn []string
	// hasMetadata 表示資源有 Metadata 區塊。
	hasMetadata bool
}

// TestLoadTemplateParametersResourcesAndOutputs 確認 Template 的各個欄位 (參數、條件、對照表、資源、輸出)
// 都從固定樣本正確解析出來，包含沒寫與寫成空字串的差別、DependsOn 的兩種寫法、帶 Condition 的輸出。
func TestLoadTemplateParametersResourcesAndOutputs(t *testing.T) {
	tpl := loadFixtureTemplate(t)

	t.Run("Parameters", func(t *testing.T) {
		expectations := []parameterExpectation{
			{"Environment", "String", false, "", []string{"test", "prod"}, false},
			{"EnableAiParser", "String", true, "false", []string{"true", "false"}, false},
			{"NamePrefix", "String", true, "demo", nil, false},
			{"SecretArn", "String", true, "", nil, true},
		}
		if got := sortedKeys(tpl.Parameters); !slices.Equal(got, []string{"EnableAiParser", "Environment", "NamePrefix", "SecretArn"}) {
			t.Fatalf("參數名稱應為 EnableAiParser、Environment、NamePrefix、SecretArn，實際為 %q", got)
		}
		for _, want := range expectations {
			got := tpl.Parameters[want.name]
			if got.Name != want.name {
				t.Errorf("參數 %s 的 Name 應為 %q，實際為 %q", want.name, want.name, got.Name)
			}
			if got.Type != want.paramType {
				t.Errorf("參數 %s 的 Type 應為 %q，實際為 %q", want.name, want.paramType, got.Type)
			}
			switch {
			case want.hasDefault && got.Default == nil:
				t.Errorf("參數 %s 應有預設值 %q，實際是 nil", want.name, want.defaultValue)
			case want.hasDefault && *got.Default != want.defaultValue:
				t.Errorf("參數 %s 的預設值應為 %q，實際為 %q", want.name, want.defaultValue, *got.Default)
			case !want.hasDefault && got.Default != nil:
				t.Errorf("參數 %s 不該有預設值，實際為 %q", want.name, *got.Default)
			}
			if !slices.Equal(got.AllowedValues, want.allowedValues) {
				t.Errorf("參數 %s 的 AllowedValues 應為 %q，實際為 %q", want.name, want.allowedValues, got.AllowedValues)
			}
			if got.NoEcho != want.noEcho {
				t.Errorf("參數 %s 的 NoEcho 應為 %t，實際為 %t", want.name, want.noEcho, got.NoEcho)
			}
		}
	})

	t.Run("Conditions 與 Mappings", func(t *testing.T) {
		if got := sortedKeys(tpl.Conditions); !slices.Equal(got, fixtureConditionNames) {
			t.Errorf("條件名稱應為 %q，實際為 %q", fixtureConditionNames, got)
		}
		if tpl.Mappings == nil || tpl.Mappings.Kind != yaml.MappingNode {
			t.Fatalf("Mappings 應該是 mapping 節點，實際是 %s", describeNode(tpl.Mappings))
		}
		if _, ok := Lookup(tpl.Mappings, "EnvironmentSettings", "prod", "ParserTimeout"); !ok {
			t.Errorf("Mappings 應該含有 EnvironmentSettings.prod.ParserTimeout")
		}
	})

	t.Run("Resources", func(t *testing.T) {
		expectations := []resourceExpectation{
			{"PhotoBucket", "AWS::S3::Bucket", "", "Retain", "Retain", nil, true},
			{"ParserRole", "AWS::IAM::Role", "", "", "", nil, false},
			{"ParserFunction", "AWS::Lambda::Function", "AiParserEnabled", "Delete", "", []string{"ParserRole", "PhotoBucket"}, false},
			{"ParserPermission", "AWS::Lambda::Permission", "TestWithAiParser", "", "", []string{"ParserFunction"}, false},
			{"ProdAlarmTopic", "AWS::SNS::Topic", "IsProd", "Retain", "Retain", nil, false},
		}
		wantIDs := []string{"ParserFunction", "ParserPermission", "ParserRole", "PhotoBucket", "ProdAlarmTopic"}
		if got := sortedKeys(tpl.Resources); !slices.Equal(got, wantIDs) {
			t.Fatalf("資源名稱應為 %q，實際為 %q", wantIDs, got)
		}
		for _, want := range expectations {
			got := tpl.Resources[want.logicalID]
			if got.LogicalID != want.logicalID {
				t.Errorf("資源 %s 的 LogicalID 應為 %q，實際為 %q", want.logicalID, want.logicalID, got.LogicalID)
			}
			if got.Type != want.resourceType {
				t.Errorf("資源 %s 的 Type 應為 %q，實際為 %q", want.logicalID, want.resourceType, got.Type)
			}
			if got.Condition != want.condition {
				t.Errorf("資源 %s 的 Condition 應為 %q，實際為 %q", want.logicalID, want.condition, got.Condition)
			}
			if got.DeletionPolicy != want.deletionPolicy {
				t.Errorf("資源 %s 的 DeletionPolicy 應為 %q，實際為 %q", want.logicalID, want.deletionPolicy, got.DeletionPolicy)
			}
			if got.UpdateReplacePolicy != want.updateReplacePolicy {
				t.Errorf("資源 %s 的 UpdateReplacePolicy 應為 %q，實際為 %q", want.logicalID, want.updateReplacePolicy, got.UpdateReplacePolicy)
			}
			if !slices.Equal(got.DependsOn, want.dependsOn) {
				t.Errorf("資源 %s 的 DependsOn 應為 %q，實際為 %q", want.logicalID, want.dependsOn, got.DependsOn)
			}
			if got.Properties == nil || got.Properties.Kind != yaml.MappingNode {
				t.Errorf("資源 %s 的 Properties 應該是 mapping 節點，實際是 %s", want.logicalID, describeNode(got.Properties))
			}
			if (got.Metadata != nil) != want.hasMetadata {
				t.Errorf("資源 %s 的 Metadata 是否存在應為 %t，實際節點是 %s", want.logicalID, want.hasMetadata, describeNode(got.Metadata))
			}
			if got.Node == nil || got.Node.Kind != yaml.MappingNode {
				t.Errorf("資源 %s 的 Node 應該是 mapping 節點，實際是 %s", want.logicalID, describeNode(got.Node))
			} else {
				requireScalar(t, mustAt(t, got.Node, "Type"), want.resourceType)
			}
		}
	})

	t.Run("Outputs", func(t *testing.T) {
		if got := sortedKeys(tpl.Outputs); !slices.Equal(got, []string{"ParserFunctionArn", "PhotoBucketName"}) {
			t.Fatalf("輸出名稱應為 ParserFunctionArn、PhotoBucketName，實際為 %q", got)
		}

		bucketOutput := tpl.Outputs["PhotoBucketName"]
		if bucketOutput.Name != "PhotoBucketName" {
			t.Errorf("輸出的 Name 應為 PhotoBucketName，實際為 %q", bucketOutput.Name)
		}
		if bucketOutput.Condition != "" {
			t.Errorf("PhotoBucketName 不該有 Condition，實際為 %q", bucketOutput.Condition)
		}
		if bucketOutput.ExportName == nil {
			t.Errorf("PhotoBucketName 應該有 Export 名稱，實際是 nil")
		}

		arnOutput := tpl.Outputs["ParserFunctionArn"]
		if arnOutput.Name != "ParserFunctionArn" {
			t.Errorf("輸出的 Name 應為 ParserFunctionArn，實際為 %q", arnOutput.Name)
		}
		if arnOutput.Condition != "AiParserEnabled" {
			t.Errorf("ParserFunctionArn 的 Condition 應為 AiParserEnabled，實際為 %q", arnOutput.Condition)
		}
		if arnOutput.ExportName != nil {
			t.Errorf("ParserFunctionArn 沒有 Export，ExportName 應為 nil，實際是 %s", describeNode(arnOutput.ExportName))
		}
	})
}

// loadErrorCase 是 TestLoadTemplateRejectsUnknownTagsAndDuplicateKeys 的一組輸入與預期。
type loadErrorCase struct {
	// name 是子測試名稱。
	name string
	// path 是要載入的檔案路徑。
	path string
	// wantInError 是錯誤訊息裡必須出現的文字 (出問題的標籤、鍵名、資源名稱或檔案路徑)。
	wantInError []string
}

// TestLoadTemplateRejectsUnknownTagsAndDuplicateKeys 確認設定錯誤會大聲失敗，不會被默默接受：
// 不在已知清單內的標籤、重複的鍵 (任何層級)、讀不到的檔案、最上層不是 mapping、
// 缺少 Type 的資源，以及不是純文字的 DeletionPolicy。
func TestLoadTemplateRejectsUnknownTagsAndDuplicateKeys(t *testing.T) {
	cases := []loadErrorCase{
		{
			"未知的標籤 !Bogus",
			fixturePath("unknown-tag.yaml"),
			[]string{"!Bogus"},
		},
		{
			"標籤大小寫不同 !ref",
			writeTempFile(t, "lowercase-tag.yaml", "Resources:\n  Bucket:\n    Type: AWS::S3::Bucket\n    Properties:\n      BucketName: !ref Name\n"),
			[]string{"!ref"},
		},
		{
			"未知標籤藏在 Conditions 的運算式裡",
			writeTempFile(t, "nested-tag.yaml", "Conditions:\n  Check: !Equals [!Bogus x, y]\nResources:\n  Bucket:\n    Type: AWS::S3::Bucket\n"),
			[]string{"!Bogus"},
		},
		{
			"最上層重複的鍵",
			fixturePath("duplicate-key-top-level.yaml"),
			[]string{"Resources"},
		},
		{
			"資源屬性裡重複的鍵",
			fixturePath("duplicate-key-nested.yaml"),
			[]string{"BucketName"},
		},
		{
			"flow 寫法的 mapping 裡重複的鍵",
			writeTempFile(t, "flow-duplicate.yaml", "Mappings:\n  Settings: {Dup: 1, Dup: 2}\nResources:\n  Bucket:\n    Type: AWS::S3::Bucket\n"),
			[]string{"Dup"},
		},
		{
			"檔案不存在",
			filepath.Join(t.TempDir(), "missing.yaml"),
			[]string{"missing.yaml"},
		},
		{
			"最上層是清單而不是 mapping",
			writeTempFile(t, "list.yaml", "- a\n- b\n"),
			[]string{"list.yaml"},
		},
		{
			"空檔案",
			writeTempFile(t, "empty.yaml", ""),
			[]string{"empty.yaml"},
		},
		{
			"資源缺少 Type",
			writeTempFile(t, "no-type.yaml", "Resources:\n  Broken:\n    Properties:\n      Name: x\n"),
			[]string{"Broken"},
		},
		{
			"DeletionPolicy 不是純文字",
			writeTempFile(t, "if-policy.yaml", "Conditions:\n  IsProd: !Equals [a, a]\nResources:\n  Bucket:\n    Type: AWS::S3::Bucket\n    DeletionPolicy: !If [IsProd, Retain, Delete]\n"),
			[]string{"Bucket", "DeletionPolicy"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tpl, err := LoadTemplate(tc.path)
			requireErrorContains(t, err, tc.wantInError...)
			if tpl != nil {
				t.Errorf("載入失敗時不該回傳模板物件，實際回傳 %+v", tpl)
			}
		})
	}
}

// TestLoadTemplateAcceptsYAMLStandardTags 確認「!!」開頭的 YAML 標準標籤 (!!str、!!int) 不會被當成未知標籤拒絕。
func TestLoadTemplateAcceptsYAMLStandardTags(t *testing.T) {
	path := writeTempFile(t, "standard-tags.yaml", "Description: !!str 123\nParameters:\n  Count:\n    Type: Number\n    Default: !!int 5\nResources:\n  Bucket:\n    Type: AWS::S3::Bucket\n")

	tpl, err := LoadTemplate(path)
	if err != nil {
		t.Fatalf("含 YAML 標準標籤的模板不該載入失敗：%v", err)
	}
	requireScalar(t, mustAt(t, tpl.Document, "Description"), "123")
	count := tpl.Parameters["Count"]
	if count.Default == nil {
		t.Fatalf("參數 Count 應有預設值 \"5\"，實際是 nil")
	}
	if *count.Default != "5" {
		t.Errorf("參數 Count 的預設值應為 \"5\"，實際為 %q", *count.Default)
	}
}

// findInMapCase 是 TestFindInMap 成功情況的一組輸入與預期。
type findInMapCase struct {
	// name 是子測試名稱。
	name string
	// mapName 是對照表名稱。
	mapName string
	// topKey 是第一層鍵。
	topKey string
	// secondKey 是第二層鍵。
	secondKey string
	// want 是預期找到的純量內容。
	want string
}

// findInMapErrorCase 是 TestFindInMap 失敗情況的一組輸入與預期。
type findInMapErrorCase struct {
	// name 是子測試名稱。
	name string
	// mapName 是對照表名稱。
	mapName string
	// topKey 是第一層鍵。
	topKey string
	// secondKey 是第二層鍵。
	secondKey string
	// wantInError 是錯誤訊息裡必須出現的、找不到的那個名稱。
	wantInError string
}

// TestFindInMap 確認 FindInMap 能依三個名稱取出對照表裡的值，找不到時回傳指出缺少哪個名稱的錯誤。
func TestFindInMap(t *testing.T) {
	tpl := loadFixtureTemplate(t)

	found := []findInMapCase{
		{"test 的日誌保留天數", "EnvironmentSettings", "test", "LogRetentionDays", "7"},
		{"test 的逾時秒數", "EnvironmentSettings", "test", "ParserTimeout", "30"},
		{"prod 的日誌保留天數", "EnvironmentSettings", "prod", "LogRetentionDays", "90"},
		{"prod 的逾時秒數", "EnvironmentSettings", "prod", "ParserTimeout", "60"},
	}
	for _, tc := range found {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tpl.FindInMap(tc.mapName, tc.topKey, tc.secondKey)
			if err != nil {
				t.Fatalf("FindInMap(%q, %q, %q) 不該失敗：%v", tc.mapName, tc.topKey, tc.secondKey, err)
			}
			requireScalar(t, got, tc.want)
		})
	}

	missing := []findInMapErrorCase{
		{"對照表不存在", "NoSuchMap", "test", "LogRetentionDays", "NoSuchMap"},
		{"第一層鍵不存在", "EnvironmentSettings", "staging", "LogRetentionDays", "staging"},
		{"第二層鍵不存在", "EnvironmentSettings", "test", "NoSuchKey", "NoSuchKey"},
	}
	for _, tc := range missing {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tpl.FindInMap(tc.mapName, tc.topKey, tc.secondKey)
			requireErrorContains(t, err, tc.wantInError)
			if got != nil {
				t.Errorf("找不到時不該回傳節點，實際回傳 %s", describeNode(got))
			}
		})
	}

	t.Run("模板沒有 Mappings 區段", func(t *testing.T) {
		path := writeTempFile(t, "no-mappings.yaml", "Resources:\n  Bucket:\n    Type: AWS::S3::Bucket\n")
		noMappings, err := LoadTemplate(path)
		if err != nil {
			t.Fatalf("載入沒有 Mappings 的模板失敗：%v", err)
		}
		if noMappings.Mappings != nil {
			t.Errorf("沒有 Mappings 區段時 Mappings 應為 nil，實際是 %s", describeNode(noMappings.Mappings))
		}
		_, err = noMappings.FindInMap("EnvironmentSettings", "test", "LogRetentionDays")
		requireErrorContains(t, err, "EnvironmentSettings")
	})
}

// TestLoadTemplateRejectsAnchorsAliasesAndMergeKeys 確認 YAML 的 anchor、alias 與合併鍵 (<<) 會被拒絕。
// CloudFormation 不支援這些寫法；而 yaml.v3 的 Node API 遇到 alias 時，Lookup 只會靜默找不到內容，
// 一致性檢查會因此漏掉被引用的部分，所以載入時就要大聲失敗。
// 同時確認含有多份 YAML 文件，或使用非文字的鍵 (複雜的鍵) 的檔案也被拒絕。
func TestLoadTemplateRejectsAnchorsAliasesAndMergeKeys(t *testing.T) {
	cases := []loadErrorCase{
		{
			"anchor 與 alias",
			fixturePath("template-anchor-alias.yaml"),
			[]string{"common-name"},
		},
		{
			"合併鍵",
			fixturePath("template-merge-key.yaml"),
			[]string{"<<"},
		},
		{
			"合併鍵搭配 anchor 與 alias",
			writeTempFile(t, "merge-alias.yaml", "Mappings:\n  Base: &base {a: 1}\n  Derived:\n    <<: *base\n"),
			[]string{"base"},
		},
		{
			"多份 YAML 文件",
			writeTempFile(t, "multi.yaml", "Resources: {}\n---\nOutputs: {}\n"),
			[]string{"multi.yaml"},
		},
		{
			"鍵不是單純的文字",
			writeTempFile(t, "complex-key.yaml", "? [a, b]\n: value\n"),
			[]string{"complex-key.yaml"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tpl, err := LoadTemplate(tc.path)
			requireErrorContains(t, err, tc.wantInError...)
			if tpl != nil {
				t.Errorf("載入失敗時不該回傳模板物件，實際回傳 %+v", tpl)
			}
		})
	}
}
