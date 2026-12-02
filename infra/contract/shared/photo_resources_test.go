package shared

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
	"gopkg.in/yaml.v3"
)

const (
	// photoResourcesStackTest 是測試環境 photo-resources stack 的名稱，也是它的參數檔檔名 (不含副檔名)。
	photoResourcesStackTest = "test-photo-resources"
	// photoResourcesStackProd 是正式環境 photo-resources stack 的名稱，也是它的參數檔檔名 (不含副檔名)。
	photoResourcesStackProd = "prod-photo-resources"
)

const (
	// photoBucketID 是 S3 儲存桶資源的邏輯名稱。
	photoBucketID = "PhotoBucket"
	// pythonFunctionID 是 Python Lambda 函式資源的邏輯名稱。
	pythonFunctionID = "PythonFunction"
	// pythonRoleID 是 Python 執行角色資源的邏輯名稱。
	pythonRoleID = "PythonRole"
	// pythonPolicyID 是存取 S3 與自呼叫的受管政策資源的邏輯名稱 (正式環境的 PythonPolicyName)。
	pythonPolicyID = "PythonPolicy"
	// pythonBasicPolicyID 是寫入日誌用的受管政策資源的邏輯名稱 (正式環境的 PythonBasicExecutionPolicyName)。
	pythonBasicPolicyID = "PythonBasicExecutionPolicy"
	// pythonLogGroupID 是日誌群組資源的邏輯名稱。
	pythonLogGroupID = "PythonLogGroup"
)

// 以下三個邏輯名稱與一個條件名稱屬於「正式函式現況就有、但本變更決定移除」的公開入口 (Function URL 與它的兩條公開權限)。
// 它們在匯入之後到任務 4.3 之前 (4.2 到 4.3 之間) 只出現在正式環境；4.3 會把它們從模板移除，
// 並加入「以正式參數檔求值時模板不含 AWS::Lambda::Url 與 principal 為 * 的 AWS::Lambda::Permission」的檢查，
// 到時候這裡的常數、photoPublicEntryTypes 與 TestPhotoResourcesPublicFunctionUrl 都要一併刪除。
const (
	// pythonFunctionUrlID 是 Function URL 資源的邏輯名稱 (過渡，4.3 移除)。
	pythonFunctionUrlID = "PythonFunctionUrl"
	// pythonFunctionUrlPublicPermissionID 是 Function URL 第一條公開權限 (lambda:InvokeFunctionUrl) 的邏輯名稱 (過渡，4.3 移除)。
	pythonFunctionUrlPublicPermissionID = "PythonFunctionUrlPublicAccessPermission"
	// pythonFunctionUrlInvokePermissionID 是 Function URL 第二條公開權限 (經由 Function URL 的 lambda:InvokeFunction) 的邏輯名稱 (過渡，4.3 移除)。
	pythonFunctionUrlInvokePermissionID = "PythonFunctionUrlInvokePermission"
	// functionUrlCondition 是只在 EnableFunctionUrl 為 true (4.2 到 4.3 之間的正式環境) 時成立的條件名稱，三個公開入口資源都要帶它。
	functionUrlCondition = "FunctionUrlEnabled"
)

const (
	// prodFunctionName 是正式 Python 函式的名稱 (依 prod-inventory.md)。
	prodFunctionName = "naver-blog-image-downloader"
	// prodRoleName 是正式執行角色的名稱 (依 prod-inventory.md)。
	prodRoleName = "naver-blog-image-downloader-role-cwz6415f"
	// prodRolePath 是正式執行角色與日誌政策的 IAM 路徑 (Lambda 主控台建立的路徑)。
	prodRolePath = "/service-role/"
	// prodPolicyName 是正式存取政策的名稱 (依 prod-inventory.md)。
	prodPolicyName = "naver-blog-downloader-async-policy"
	// prodBasicExecutionPolicyName 是正式日誌政策的名稱 (Lambda 主控台產生，依 prod-inventory.md)。
	prodBasicExecutionPolicyName = "AWSLambdaBasicExecutionRole-e6407ae6-50c6-45de-9bdf-2ad32963a3e8"
	// prodBucketName 是正式儲存桶的名稱 (依 prod-inventory.md)。
	prodBucketName = "naver-blog-download-jobs"
)

const (
	// testDerivedFunctionName 是測試環境沒給函式名稱時，由 stack 名稱衍生的函式名稱，
	// 化簡後 ${AWS::StackName} 仍是佔位符 (部署時才會換成 stack 名稱)。
	testDerivedFunctionName = "${AWS::StackName}-python-photo-parser"
	// functionArnPrefix 是 Lambda 函式 ARN 在函式名稱之前的部分，帳號、區域與分區都用佔位符。
	functionArnPrefix = "arn:${AWS::Partition}:lambda:${AWS::Region}:${AWS::AccountId}:function:"
	// logGroupArnPrefix 是日誌群組 ARN 在群組名稱之前的部分，帳號、區域與分區都用佔位符。
	logGroupArnPrefix = "arn:${AWS::Partition}:logs:${AWS::Region}:${AWS::AccountId}:log-group:"
	// approvedImageHosts 是核准的圖片主機清單，AI 解析器開啟時 Python 函式以環境變數 AI_IMAGE_HOSTS 取得。
	approvedImageHosts = "postfiles.pstatic.net,mblogthumb-phinf.pstatic.net"
	// fakeWebOrigin 是測試用的假網站來源，只用來確認「有給網頁來源時儲存桶才設 CORS」，不是真實的網址。
	fakeWebOrigin = "https://web.example.test"
	// headObjectLintRule 是 cfn-lint 檢查 IAM 動作名稱的規則編號，s3:HeadObject 會觸發它。
	headObjectLintRule = "W3037"
)

// photoResourcesStacks 是 photo-resources 在兩個環境的 stack 名稱，多數檢查要對兩個環境各跑一次。
var photoResourcesStacks = []string{photoResourcesStackTest, photoResourcesStackProd}

// resourceTypeRule 是「某個邏輯名稱的資源應該是什麼類型」的預期。
type resourceTypeRule struct {
	// LogicalID 是資源的邏輯名稱。
	LogicalID string
	// ResourceType 是資源預期的 CloudFormation 類型。
	ResourceType string
}

// photoResourceTypes 是 photo-resources 在每個環境都會建立的資源，不多也不少；它們都是持有資料或對外識別的資源。
var photoResourceTypes = []resourceTypeRule{
	{photoBucketID, "AWS::S3::Bucket"},
	{pythonFunctionID, "AWS::Lambda::Function"},
	{pythonRoleID, "AWS::IAM::Role"},
	{pythonPolicyID, "AWS::IAM::ManagedPolicy"},
	{pythonBasicPolicyID, "AWS::IAM::ManagedPolicy"},
	{pythonLogGroupID, "AWS::Logs::LogGroup"},
}

// photoPublicEntryTypes 是 4.2 到 4.3 之間只在正式環境 (EnableFunctionUrl 為 true) 才會多建立的公開入口資源：
// Function URL 與它的兩條公開權限。它們是預設刪除行為的附屬資源，不在 photoResourceTypes 裡 (那張表只列每個環境都有的六個資源)。
// 4.3 移除這些資源時，連同這張表一起刪除。
var photoPublicEntryTypes = []resourceTypeRule{
	{pythonFunctionUrlID, "AWS::Lambda::Url"},
	{pythonFunctionUrlPublicPermissionID, "AWS::Lambda::Permission"},
	{pythonFunctionUrlInvokePermissionID, "AWS::Lambda::Permission"},
}

// loadPhotoResources 載入 photo-resources 模板並套上 stackName 的參數檔，extra 是額外疊上去的參數值 (沒有就傳 nil)。
func loadPhotoResources(t *testing.T, stackName string, extra map[string]string) *environmentView {
	t.Helper()
	return loadEnvironmentView(t, PhotoResourcesTemplate, stackName, extra)
}

// expectedFunctionName 回傳某個環境的 Python 函式名稱化簡後的樣子：
// 正式是參數檔寫的既有名稱，測試是由 stack 名稱衍生 (${AWS::StackName} 仍是佔位符)。
func expectedFunctionName(stackName string) string {
	if stackName == photoResourcesStackProd {
		return prodFunctionName
	}
	return testDerivedFunctionName
}

// functionVariables 回傳 Python 函式的環境變數 (化簡後)。
func functionVariables(t *testing.T, view *environmentView) map[string]any {
	t.Helper()
	variables := mustDig(t, view.Name+" 的 Python 函式", view.properties(t, pythonFunctionID), "Environment", "Variables")
	return mustObject(t, view.Name+" 的環境變數", variables)
}

// requirePolicyVersion 確認受管政策的 PolicyDocument 版本是 2012-10-17。
func requirePolicyVersion(t *testing.T, view *environmentView, logicalID string) {
	t.Helper()
	version := mustDig(t, view.Name+" 的 "+logicalID, view.properties(t, logicalID), "PolicyDocument", "Version")
	requireString(t, view.Name+" 的 "+logicalID+" 的政策版本", version, "2012-10-17")
}

// requireLambdaTrustOnly 確認角色的信任政策只有一個 statement：允許 lambda.amazonaws.com 擔任這個角色。
func requireLambdaTrustOnly(t *testing.T, what string, document any) {
	t.Helper()
	requireString(t, what+" 的信任政策版本", mustDig(t, what, document, "Version"), "2012-10-17")
	statements := mustList(t, what+" 的信任政策 Statement", mustDig(t, what, document, "Statement"), 1)
	statement := mustObject(t, what+" 的信任政策 statement", statements[0])
	requireFieldNames(t, what+" 的信任政策 statement", statement, "Action", "Effect", "Principal")
	requireString(t, what+" 的信任政策 Effect", statement["Effect"], "Allow")
	requireString(t, what+" 的信任政策 Action", statement["Action"], "sts:AssumeRole")
	requireString(t, what+" 的信任政策 Principal", mustDig(t, what, statement, "Principal", "Service"), "lambda.amazonaws.com")
}

// requireBucketBaseline 確認儲存桶在兩個環境都相同的設定：加密 (含禁止 SSE-C)、擁有權、公開存取封鎖與生命週期的最小物件大小。
func requireBucketBaseline(t *testing.T, what string, properties map[string]any) {
	t.Helper()
	encryptionRules := mustList(t, what+" 的加密規則", mustDig(t, what, properties, "BucketEncryption", "ServerSideEncryptionConfiguration"), 1)
	encryption := mustObject(t, what+" 的加密規則", encryptionRules[0])
	requireFieldNames(t, what+" 的加密規則", encryption, "BlockedEncryptionTypes", "BucketKeyEnabled", "ServerSideEncryptionByDefault")
	requireString(t, what+" 的 BucketKeyEnabled", encryption["BucketKeyEnabled"], "false")
	requireString(t, what+" 的 SSEAlgorithm", mustDig(t, what, encryption, "ServerSideEncryptionByDefault", "SSEAlgorithm"), "AES256")
	requireStrings(t, what+" 的 BlockedEncryptionTypes", mustDig(t, what, encryption, "BlockedEncryptionTypes", "EncryptionType"), "SSE-C")

	ownershipRules := mustList(t, what+" 的擁有權規則", mustDig(t, what, properties, "OwnershipControls", "Rules"), 1)
	requireString(t, what+" 的 ObjectOwnership", mustDig(t, what, ownershipRules[0], "ObjectOwnership"), "BucketOwnerEnforced")

	for _, name := range []string{"BlockPublicAcls", "BlockPublicPolicy", "IgnorePublicAcls", "RestrictPublicBuckets"} {
		requireString(t, what+" 的 "+name, mustDig(t, what, properties, "PublicAccessBlockConfiguration", name), "true")
	}

	minimumSize := mustDig(t, what, properties, "LifecycleConfiguration", "TransitionDefaultMinimumObjectSize")
	requireString(t, what+" 的 TransitionDefaultMinimumObjectSize", minimumSize, "all_storage_classes_128K")
}

// requireLifecycleRule 確認一條生命週期規則：一天後到期，前綴與識別名稱符合預期；
// abortDays 不是空字串時，還要有「中斷的分段上傳在這麼多天後清除」的設定，是空字串時不能有這項設定。
func requireLifecycleRule(t *testing.T, what string, rule any, wantID, wantPrefix, abortDays string) {
	t.Helper()
	fields := mustObject(t, what, rule)
	wantFields := []string{"ExpirationInDays", "Id", "Prefix", "Status"}
	if abortDays != "" {
		wantFields = append(wantFields, "AbortIncompleteMultipartUpload")
	}
	requireFieldNames(t, what, fields, wantFields...)
	requireString(t, what+" 的 Id", fields["Id"], wantID)
	requireString(t, what+" 的 Prefix", fields["Prefix"], wantPrefix)
	requireString(t, what+" 的 Status", fields["Status"], "Enabled")
	requireString(t, what+" 的 ExpirationInDays", fields["ExpirationInDays"], "1")
	if abortDays != "" {
		requireString(t, what+" 的 DaysAfterInitiation", mustDig(t, what, fields, "AbortIncompleteMultipartUpload", "DaysAfterInitiation"), abortDays)
	}
}

// TestPhotoResourcesResourceSet 確認各環境與開關組合下建立的資源：每個環境都有儲存桶、函式、角色、兩個受管政策與日誌群組，
// 不多也不少；過渡期間 (4.2 到 4.3) 正式環境另外多出 Function URL 與它的兩條公開權限，測試環境，
// 以及把 EnableFunctionUrl 改為 false 的正式環境都沒有它們。4.3 移除公開入口後，這個測試只剩前面六個資源。
func TestPhotoResourcesResourceSet(t *testing.T) {
	cases := []struct {
		// name 是案例的說明，也是子測試的名稱。
		name string
		// stack 是參數檔所屬的 stack 名稱。
		stack string
		// extra 是額外疊在參數檔上的參數值，沒有就是 nil。
		extra map[string]string
		// withPublicEntry 表示這個案例是否預期多出公開入口 (Function URL 與它的兩條公開權限)。
		withPublicEntry bool
	}{
		{"測試環境", photoResourcesStackTest, nil, false},
		{"正式環境", photoResourcesStackProd, nil, true},
		{"正式環境關閉 Function URL", photoResourcesStackProd, map[string]string{"EnableFunctionUrl": "false"}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			view := loadPhotoResources(t, tc.stack, tc.extra)
			wantRules := slices.Clone(photoResourceTypes)
			if tc.withPublicEntry {
				wantRules = append(wantRules, photoPublicEntryTypes...)
			}

			wantIDs := make([]string, 0, len(wantRules))
			for _, rule := range wantRules {
				wantIDs = append(wantIDs, rule.LogicalID)
				resource, found := view.Active[rule.LogicalID]
				if !found {
					t.Errorf("%s：應該建立資源 %s，實際沒有", tc.name, rule.LogicalID)
					continue
				}
				if resource.Type != rule.ResourceType {
					t.Errorf("%s：資源 %s 的類型應為 %s，實際是 %s", tc.name, rule.LogicalID, rule.ResourceType, resource.Type)
				}
			}
			requireEqual(t, tc.name+" 實際建立的資源", slices.Sorted(maps.Keys(view.Active)), slices.Sorted(slices.Values(wantIDs)))
		})
	}
}

// TestPhotoResourcesParametersDeclared 確認模板的關鍵參數：Environment 只接受 test 與 prod、EnableAiParser 與映像參數沒有預設值
// (每次部署都要明確傳入)、受保護的網頁來源不回顯且預設為空字串；
// 4.2 到 4.3 之間的過渡參數 EnableFunctionUrl 預設為 false (只有正式參數檔開啟)，4.3 會移除它。
func TestPhotoResourcesParametersDeclared(t *testing.T) {
	tpl := loadPhotoResources(t, photoResourcesStackTest, nil).Template

	environment, declared := tpl.Parameters["Environment"]
	if !declared {
		t.Fatal("模板應該宣告參數 Environment")
	}
	requireEqual(t, "Environment 的 AllowedValues", environment.AllowedValues, []string{"test", "prod"})
	if environment.Default != nil {
		t.Errorf("Environment 不應該有預設值 (每次部署都要明確傳入)，實際是 %q", *environment.Default)
	}

	enableAiParser, declared := tpl.Parameters["EnableAiParser"]
	if !declared {
		t.Fatal("模板應該宣告參數 EnableAiParser")
	}
	requireEqual(t, "EnableAiParser 的 AllowedValues", enableAiParser.AllowedValues, []string{"true", "false"})
	if enableAiParser.Default != nil {
		t.Errorf("EnableAiParser 不應該有預設值 (每次部署都要明確傳入)，實際是 %q", *enableAiParser.Default)
	}

	// EnableFunctionUrl 是 4.2 到 4.3 之間的過渡參數 (4.3 移除)：只有正式參數檔寫 true，
	// 預設為 false，所以測試環境不給值也不會建立公開入口。
	enableFunctionUrl, declared := tpl.Parameters["EnableFunctionUrl"]
	if !declared {
		t.Fatal("模板應該宣告參數 EnableFunctionUrl")
	}
	requireEqual(t, "EnableFunctionUrl 的 AllowedValues", enableFunctionUrl.AllowedValues, []string{"true", "false"})
	if enableFunctionUrl.Default == nil || *enableFunctionUrl.Default != "false" {
		t.Error("EnableFunctionUrl 的預設值應為 false (沒有明確開啟的環境不建立公開入口)")
	}

	image, declared := tpl.Parameters["PythonImageUri"]
	if !declared {
		t.Fatal("模板應該宣告參數 PythonImageUri")
	}
	if image.Default != nil {
		t.Errorf("PythonImageUri 不應該有預設值 (映像由部署流程每次傳入)，實際是 %q", *image.Default)
	}

	origin, declared := tpl.Parameters["WebOrigin"]
	if !declared {
		t.Fatal("模板應該宣告參數 WebOrigin")
	}
	if !origin.NoEcho {
		t.Error("WebOrigin 是受保護的值，應該設 NoEcho: true")
	}
	if origin.Default == nil || *origin.Default != "" {
		t.Error("WebOrigin 的預設值應為空字串 (正式環境不給值，儲存桶就不設 CORS)")
	}
}

// TestPhotoResourcesParameterFiles 確認兩個參數檔：只含模板宣告的參數、不含映像與受保護的值，
// Environment 與檔名相符，EnableAiParser 測試為 true、正式為 false；正式參數檔寫出盤點到的既有名稱，測試參數檔不寫名稱 (由 stack 名稱衍生)。
// 4.2 到 4.3 之間，正式參數檔另外有過渡參數 EnableFunctionUrl 為 true (保留正式現況的 Function URL)，測試參數檔不寫它 (預設 false)；
// 4.3 移除公開入口時，這一行要跟著刪除。
func TestPhotoResourcesParameterFiles(t *testing.T) {
	prodValues := [][2]string{
		{"Environment", "prod"},
		{"EnableAiParser", "false"},
		{"EnableFunctionUrl", "true"},
		{"PythonFunctionName", prodFunctionName},
		{"PythonRoleName", prodRoleName},
		{"PythonRolePath", prodRolePath},
		{"PythonPolicyName", prodPolicyName},
		{"PythonBasicExecutionPolicyName", prodBasicExecutionPolicyName},
		{"PythonBasicExecutionPolicyPath", prodRolePath},
		{"PhotoBucketName", prodBucketName},
	}
	testValues := [][2]string{
		{"Environment", "test"},
		{"EnableAiParser", "true"},
	}
	wantValues := map[string][][2]string{
		photoResourcesStackTest: testValues,
		photoResourcesStackProd: prodValues,
	}

	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)
			for name := range view.Given {
				if _, declared := view.Template.Parameters[name]; !declared {
					t.Errorf("%s 的參數檔含有模板沒宣告的參數 %s", stack, name)
				}
			}
			for _, protected := range []string{"PythonImageUri", "WebOrigin"} {
				if _, found := view.Given[protected]; found {
					t.Errorf("%s 的參數檔不應該含有 %s：映像由部署流程每次傳入，網頁來源是只存在 stack 的受保護值", stack, protected)
				}
			}

			want := wantValues[stack]
			for _, pair := range want {
				got, found := view.Given[pair[0]]
				if !found {
					t.Errorf("%s 的參數檔缺少 %s", stack, pair[0])
					continue
				}
				if got != pair[1] {
					t.Errorf("%s 的參數檔 %s 應為 %q，實際是 %q", stack, pair[0], pair[1], got)
				}
			}
			if len(view.Given) != len(want) {
				t.Errorf("%s 的參數檔應該剛好有 %d 個參數，實際有 %d 個：%q", stack, len(want), len(view.Given), slices.Sorted(maps.Keys(view.Given)))
			}
			if prefix := strings.TrimSuffix(stack, "-photo-resources"); view.Given["Environment"] != prefix {
				t.Errorf("%s 的參數檔 Environment 應與檔名的環境前綴 %q 相同，實際是 %q", stack, prefix, view.Given["Environment"])
			}
		})
	}
}

// TestPhotoResourcesConditionsFollowEnvironment 確認每個條件在兩個環境下的結果：
// 沒有列在「成立」清單的條件一律必須是不成立，所以新增條件時要同步更新這張表。
func TestPhotoResourcesConditionsFollowEnvironment(t *testing.T) {
	testTrue := []string{
		"UsePermissionsBoundary",
		"ExpireTemporaryPackages",
		"CleanUpIncompleteUploads",
		"AllowBucketObjectCheck",
		"AiParserEnabled",
	}
	prodTrue := []string{
		"HasWhatsNewRoute",
		"AllowLogGroupCreation",
		// FunctionUrlEnabled 是 4.2 到 4.3 之間的過渡條件：正式參數檔把 EnableFunctionUrl 設為 true 才成立，4.3 移除。
		functionUrlCondition,
		"HasDebugMode",
		"HasPythonFunctionName",
		"HasPythonRoleName",
		"HasPythonPolicyName",
		"HasPythonBasicExecutionPolicyName",
		"HasPhotoBucketName",
	}

	requireConditions := func(t *testing.T, view *environmentView, trueNames []string) {
		t.Helper()
		for _, name := range trueNames {
			if _, declared := view.Template.Conditions[name]; !declared {
				t.Errorf("%s：模板沒有宣告條件 %s", view.Name, name)
			}
		}
		for name, got := range view.Conditions {
			if want := slices.Contains(trueNames, name); got != want {
				t.Errorf("%s：條件 %s 應為 %t，實際是 %t", view.Name, name, want, got)
			}
		}
	}

	requireConditions(t, loadPhotoResources(t, photoResourcesStackTest, nil), testTrue)
	requireConditions(t, loadPhotoResources(t, photoResourcesStackProd, nil), prodTrue)

	// 過渡期間 (4.2 到 4.3)：正式環境把 EnableFunctionUrl 改為 false，公開入口的條件就不成立，其餘條件不受影響。
	prodWithoutFunctionUrl := slices.DeleteFunc(slices.Clone(prodTrue), func(name string) bool { return name == functionUrlCondition })
	requireConditions(t, loadPhotoResources(t, photoResourcesStackProd, map[string]string{"EnableFunctionUrl": "false"}), prodWithoutFunctionUrl)

	// 有給網頁來源時 (本機建立測試 stack 時額外傳入)，HasWebOrigin 才成立。
	withOrigin := loadPhotoResources(t, photoResourcesStackTest, map[string]string{"WebOrigin": fakeWebOrigin})
	requireConditions(t, withOrigin, append(slices.Clone(testTrue), "HasWebOrigin"))
}

// TestPhotoResourcesReferenceOnlyFunctionalConditions 確認資源與輸出只引用「以功能命名」的條件：
// 引用的條件都有宣告、條件名稱不含環境名稱 (test、prod)，而且 Fn::Equals 這類比對只寫在 Conditions 區段、不出現在資源裡。
func TestPhotoResourcesReferenceOnlyFunctionalConditions(t *testing.T) {
	tpl := loadPhotoResources(t, photoResourcesStackTest, nil).Template

	referenced := make(map[string]bool)
	for logicalID, resource := range tpl.Resources {
		if resource.Condition != "" {
			referenced[resource.Condition] = true
		}
		collectIfConditionNames(resource.Node, referenced)

		functions := make(map[string]bool)
		collectIntrinsicNames(resource.Node, functions)
		for _, comparison := range []string{"Fn::Equals", "Fn::And", "Fn::Or", "Fn::Not", "Condition"} {
			if functions[comparison] {
				t.Errorf("資源 %s 直接使用了 %s：條件的比對只能寫在 Conditions 區段，資源只引用條件名稱", logicalID, comparison)
			}
		}
	}
	for _, output := range tpl.Outputs {
		if output.Condition != "" {
			referenced[output.Condition] = true
		}
		collectIfConditionNames(output.Value, referenced)
	}

	for _, name := range slices.Sorted(maps.Keys(referenced)) {
		if _, declared := tpl.Conditions[name]; !declared {
			t.Errorf("資源或輸出引用了沒有宣告的條件 %s", name)
		}
		lowered := strings.ToLower(name)
		for _, environmentName := range []string{"test", "prod"} {
			if strings.Contains(lowered, environmentName) {
				t.Errorf("條件 %s 的名稱含有環境名稱 %s：條件要以功能命名 (例如 UsePermissionsBoundary)，不以環境命名", name, environmentName)
			}
		}
	}
}

// spectra-scenario: infrastructure-environments / Keep Go resources out of the shared templates
func TestPhotoResourcesNoGoResources(t *testing.T) {
	forbiddenWords := []string{"anthropic", "secretsmanager", "go-photo-parser", "gophotoparser", "goimageuri", "gofunction"}
	allowedVariables := []string{"S3_BUCKET_NAME", "DEBUG_MODE", "AI_IMAGE_HOSTS"}

	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)

			for _, text := range collectStrings(view.Template.Document) {
				lowered := strings.ToLower(text)
				for _, word := range forbiddenWords {
					if strings.Contains(lowered, word) {
						t.Errorf("%s：模板含有 %q (出現在 %q)；Go 的函式、角色、日誌群組與 Anthropic secret 權限都不能放進共用模板", stack, word, text)
					}
				}
			}

			functionCount := 0
			for logicalID, resource := range view.Template.Resources {
				if strings.HasPrefix(logicalID, "Go") {
					t.Errorf("%s：資源 %s 看起來是 Go 的資源，不能放進共用模板", stack, logicalID)
				}
				if strings.HasPrefix(resource.Type, "AWS::SecretsManager::") {
					t.Errorf("%s：資源 %s 的類型 %s 與 Anthropic secret 有關，不能放進共用模板", stack, logicalID, resource.Type)
				}
				if resource.Type == "AWS::Lambda::Function" {
					functionCount++
				}
			}
			if functionCount != 1 {
				t.Errorf("%s：模板應該只有 1 個 Lambda 函式 (Python)，實際有 %d 個", stack, functionCount)
			}

			for name := range functionVariables(t, view) {
				if !slices.Contains(allowedVariables, name) {
					t.Errorf("%s：Python 函式的環境變數 %s 不在核准的清單 %q 內", stack, name, allowedVariables)
				}
			}
		})
	}
}

// TestPhotoResourcesFunctionEnvironmentVariables 確認 Python 函式的環境變數：
// 測試環境 (AI 解析器開啟) 有 AI_IMAGE_HOSTS 與 S3_BUCKET_NAME，正式環境 (AI 解析器關閉) 維持現況 DEBUG_MODE 與 S3_BUCKET_NAME；
// AI_IMAGE_HOSTS 只由 EnableAiParser 決定，DEBUG_MODE 測試環境不設定 (Python 以「有值就開啟」判斷，連 "false" 都會開啟)。
func TestPhotoResourcesFunctionEnvironmentVariables(t *testing.T) {
	testVariables := functionVariables(t, loadPhotoResources(t, photoResourcesStackTest, nil))
	requireFieldNames(t, "測試環境的環境變數", testVariables, "AI_IMAGE_HOSTS", "S3_BUCKET_NAME")
	requireString(t, "測試環境的 AI_IMAGE_HOSTS", testVariables["AI_IMAGE_HOSTS"], approvedImageHosts)
	requireString(t, "測試環境的 S3_BUCKET_NAME", testVariables["S3_BUCKET_NAME"], "${PhotoBucket}")

	prodVariables := functionVariables(t, loadPhotoResources(t, photoResourcesStackProd, nil))
	requireFieldNames(t, "正式環境的環境變數", prodVariables, "DEBUG_MODE", "S3_BUCKET_NAME")
	requireString(t, "正式環境的 DEBUG_MODE", prodVariables["DEBUG_MODE"], "true")
	requireString(t, "正式環境的 S3_BUCKET_NAME", prodVariables["S3_BUCKET_NAME"], "${PhotoBucket}")

	prodWithAi := functionVariables(t, loadPhotoResources(t, photoResourcesStackProd, map[string]string{"EnableAiParser": "true"}))
	requireString(t, "正式環境改為開啟 AI 解析器後的 AI_IMAGE_HOSTS", prodWithAi["AI_IMAGE_HOSTS"], approvedImageHosts)

	testWithoutAi := functionVariables(t, loadPhotoResources(t, photoResourcesStackTest, map[string]string{"EnableAiParser": "false"}))
	requireFieldNames(t, "測試環境關閉 AI 解析器後的環境變數", testWithoutAi, "S3_BUCKET_NAME")
}

// TestPhotoResourcesProductionFunction 確認正式函式的每個屬性等於盤點結果 (prod-inventory.md)，且屬性不多也不少。
func TestPhotoResourcesProductionFunction(t *testing.T) {
	view := loadPhotoResources(t, photoResourcesStackProd, nil)
	properties := view.properties(t, pythonFunctionID)
	const what = "正式函式"

	requireFieldNames(t, what, properties, "Architectures", "Code", "Description", "Environment", "EphemeralStorage", "FunctionName", "LoggingConfig", "MemorySize", "PackageType", "Role", "Timeout")
	requireString(t, what+" 的 FunctionName", properties["FunctionName"], prodFunctionName)
	requireString(t, what+" 的 PackageType", properties["PackageType"], "Image")
	requireStrings(t, what+" 的 Architectures", properties["Architectures"], "x86_64")
	requireString(t, what+" 的 Code.ImageUri", mustDig(t, what, properties, "Code", "ImageUri"), "${PythonImageUri}")
	requireString(t, what+" 的 Description", properties["Description"], "")
	requireString(t, what+" 的 MemorySize", properties["MemorySize"], "2048")
	requireString(t, what+" 的 Timeout", properties["Timeout"], "120")
	requireString(t, what+" 的 EphemeralStorage.Size", mustDig(t, what, properties, "EphemeralStorage", "Size"), "512")
	requireString(t, what+" 的 LoggingConfig.LogFormat", mustDig(t, what, properties, "LoggingConfig", "LogFormat"), "Text")
	requireString(t, what+" 的 LoggingConfig.LogGroup", mustDig(t, what, properties, "LoggingConfig", "LogGroup"), "${PythonLogGroup}")
	requireString(t, what+" 的 Role", properties["Role"], "${PythonRole.Arn}")
}

// TestPhotoResourcesProductionRole 確認正式執行角色等於盤點結果：名稱、/service-role/ 路徑、工作階段時間、
// 只信任 Lambda、附加兩個受管政策、沒有權限邊界與內嵌政策。
func TestPhotoResourcesProductionRole(t *testing.T) {
	view := loadPhotoResources(t, photoResourcesStackProd, nil)
	role := view.properties(t, pythonRoleID)
	const what = "正式角色"

	requireFieldNames(t, what, role, "AssumeRolePolicyDocument", "ManagedPolicyArns", "MaxSessionDuration", "Path", "RoleName")
	requireString(t, what+" 的 RoleName", role["RoleName"], prodRoleName)
	requireString(t, what+" 的 Path", role["Path"], prodRolePath)
	requireString(t, what+" 的 MaxSessionDuration", role["MaxSessionDuration"], "3600")
	requireStrings(t, what+" 的 ManagedPolicyArns", role["ManagedPolicyArns"], "${PythonBasicExecutionPolicy}", "${PythonPolicy}")
	requireLambdaTrustOnly(t, what, role["AssumeRolePolicyDocument"])
}

// TestPhotoResourcesProductionBucketAndLogGroup 確認正式儲存桶與日誌群組等於盤點結果：
// 版本控制、生命週期只有 jobs/ 一條、加密含禁止 SSE-C、擁有權、公開存取封鎖、沒有 CORS，日誌保留 7 天。
func TestPhotoResourcesProductionBucketAndLogGroup(t *testing.T) {
	view := loadPhotoResources(t, photoResourcesStackProd, nil)

	bucket := view.properties(t, photoBucketID)
	const bucketWhat = "正式儲存桶"
	requireFieldNames(t, bucketWhat, bucket, "BucketEncryption", "BucketName", "LifecycleConfiguration", "OwnershipControls", "PublicAccessBlockConfiguration", "VersioningConfiguration")
	requireString(t, bucketWhat+" 的 BucketName", bucket["BucketName"], prodBucketName)
	requireString(t, bucketWhat+" 的版本控制", mustDig(t, bucketWhat, bucket, "VersioningConfiguration", "Status"), "Enabled")
	requireBucketBaseline(t, bucketWhat, bucket)
	rules := mustList(t, bucketWhat+" 的生命週期規則", mustDig(t, bucketWhat, bucket, "LifecycleConfiguration", "Rules"), 1)
	requireLifecycleRule(t, bucketWhat+" 的生命週期規則", rules[0], "expire-jobs", "jobs/", "")

	logGroup := view.properties(t, pythonLogGroupID)
	const logWhat = "正式日誌群組"
	requireFieldNames(t, logWhat, logGroup, "LogGroupName", "RetentionInDays")
	requireString(t, logWhat+" 的 LogGroupName", logGroup["LogGroupName"], "/aws/lambda/"+prodFunctionName)
	requireString(t, logWhat+" 的 RetentionInDays", logGroup["RetentionInDays"], "7")
}

// TestPhotoResourcesProductionPolicies 確認兩個正式受管政策等於盤點結果：名稱、路徑與完整的 statement 清單
// (含整個區域的 logs:CreateLogGroup、whatsnew/ 權限、s3:HeadObject 與自呼叫)。
func TestPhotoResourcesProductionPolicies(t *testing.T) {
	view := loadPhotoResources(t, photoResourcesStackProd, nil)
	const bucketArn = "${PhotoBucket.Arn}"

	basic := view.properties(t, pythonBasicPolicyID)
	requireFieldNames(t, "正式日誌政策", basic, "ManagedPolicyName", "Path", "PolicyDocument")
	requireString(t, "正式日誌政策的名稱", basic["ManagedPolicyName"], prodBasicExecutionPolicyName)
	requireString(t, "正式日誌政策的路徑", basic["Path"], prodRolePath)
	requirePolicyVersion(t, view, pythonBasicPolicyID)
	requireEqual(t, "正式日誌政策的 statement", view.policyStatements(t, pythonBasicPolicyID), []policyStatement{
		newStatement("", []string{"logs:CreateLogGroup"}, []string{"arn:${AWS::Partition}:logs:${AWS::Region}:${AWS::AccountId}:*"}),
		newStatement("", []string{"logs:CreateLogStream", "logs:PutLogEvents"}, []string{logGroupArnPrefix + "/aws/lambda/" + prodFunctionName + ":*"}),
	})

	policy := view.properties(t, pythonPolicyID)
	requireFieldNames(t, "正式存取政策", policy, "ManagedPolicyName", "PolicyDocument")
	requireString(t, "正式存取政策的名稱", policy["ManagedPolicyName"], prodPolicyName)
	requirePolicyVersion(t, view, pythonPolicyID)
	requireEqual(t, "正式存取政策的 statement", view.policyStatements(t, pythonPolicyID), []policyStatement{
		newStatement("S3JobStorage", []string{"s3:PutObject", "s3:GetObject"}, []string{bucketArn + "/jobs/*"}),
		newStatement("S3WhatsNewReadWrite", []string{"s3:GetObject", "s3:PutObject"}, []string{bucketArn + "/whatsnew/*"}),
		newStatement("S3WhatsNewList", []string{"s3:ListBucket"}, []string{bucketArn}).withCondition("StringLike", "s3:prefix", "whatsnew/*"),
		newStatement("S3PackageStorage", []string{"s3:PutObject", "s3:GetObject", "s3:HeadObject"}, []string{bucketArn + "/packages/*"}),
		newStatement("LambdaSelfInvoke", []string{"lambda:InvokeFunction"}, []string{functionArnPrefix + prodFunctionName, functionArnPrefix + prodFunctionName + ":*"}),
	})
}

// TestPhotoResourcesPublicFunctionUrl 確認 4.2 到 4.3 之間只在正式環境出現的公開入口等於盤點結果 (prod-inventory.md)：
// Function URL (沒有驗證、BUFFERED、Cors 來源 *、方法 POST、不帶認證) 與兩條公開權限 (principal 都是 *，
// 一條是 lambda:InvokeFunctionUrl 且驗證類型為 NONE，一條是經由 Function URL 的 lambda:InvokeFunction)，
// 三個資源都帶條件 FunctionUrlEnabled，屬性不多也不少；測試環境沒有它們。
// 4.3 移除公開入口時，這個測試連同這些資源一起刪除，改為「以正式參數檔求值時，模板不含 AWS::Lambda::Url
// 與 principal 為 * 的 AWS::Lambda::Permission」的檢查。
func TestPhotoResourcesPublicFunctionUrl(t *testing.T) {
	view := loadPhotoResources(t, photoResourcesStackProd, nil)

	for _, rule := range photoPublicEntryTypes {
		requireResourceCondition(t, view, rule.LogicalID, functionUrlCondition)
	}

	const urlWhat = "正式 Function URL"
	urlProperties := view.properties(t, pythonFunctionUrlID)
	requireFieldNames(t, urlWhat, urlProperties, "AuthType", "Cors", "InvokeMode", "TargetFunctionArn")
	requireString(t, urlWhat+" 的 AuthType", urlProperties["AuthType"], "NONE")
	requireString(t, urlWhat+" 的 InvokeMode", urlProperties["InvokeMode"], "BUFFERED")
	requireString(t, urlWhat+" 的 TargetFunctionArn", urlProperties["TargetFunctionArn"], "${PythonFunction.Arn}")
	cors := mustObject(t, urlWhat+" 的 Cors", urlProperties["Cors"])
	requireFieldNames(t, urlWhat+" 的 Cors", cors, "AllowCredentials", "AllowMethods", "AllowOrigins")
	requireString(t, urlWhat+" 的 AllowCredentials", cors["AllowCredentials"], "false")
	requireStrings(t, urlWhat+" 的 AllowMethods", cors["AllowMethods"], "POST")
	requireStrings(t, urlWhat+" 的 AllowOrigins", cors["AllowOrigins"], "*")

	const accessWhat = "正式 Function URL 的第一條公開權限"
	access := view.properties(t, pythonFunctionUrlPublicPermissionID)
	requireFieldNames(t, accessWhat, access, "Action", "FunctionName", "FunctionUrlAuthType", "Principal")
	requireString(t, accessWhat+" 的 Action", access["Action"], "lambda:InvokeFunctionUrl")
	requireString(t, accessWhat+" 的 FunctionName", access["FunctionName"], "${PythonFunction.Arn}")
	requireString(t, accessWhat+" 的 Principal", access["Principal"], "*")
	requireString(t, accessWhat+" 的 FunctionUrlAuthType", access["FunctionUrlAuthType"], "NONE")

	const invokeWhat = "正式 Function URL 的第二條公開權限"
	invoke := view.properties(t, pythonFunctionUrlInvokePermissionID)
	requireFieldNames(t, invokeWhat, invoke, "Action", "FunctionName", "InvokedViaFunctionUrl", "Principal")
	requireString(t, invokeWhat+" 的 Action", invoke["Action"], "lambda:InvokeFunction")
	requireString(t, invokeWhat+" 的 FunctionName", invoke["FunctionName"], "${PythonFunction.Arn}")
	requireString(t, invokeWhat+" 的 Principal", invoke["Principal"], "*")
	requireString(t, invokeWhat+" 的 InvokedViaFunctionUrl", invoke["InvokedViaFunctionUrl"], "true")

	// 測試環境沒有公開入口：它們只存在於正式環境，而且很快就會移除。
	testView := loadPhotoResources(t, photoResourcesStackTest, nil)
	for _, rule := range photoPublicEntryTypes {
		if _, created := testView.Active[rule.LogicalID]; created {
			t.Errorf("測試環境不應該建立公開入口資源 %s", rule.LogicalID)
		}
	}
}

// TestPhotoResourcesTestEnvironmentResources 確認測試環境的資源：名稱由 stack 名稱衍生 (不寫死)、套用權限邊界、
// 描述、日誌保留 14 天、AI 相關設定，以及儲存桶 (不指定名稱、版本控制不保留、jobs/ 與 packages/ 都到期並清除中斷的上傳)。
func TestPhotoResourcesTestEnvironmentResources(t *testing.T) {
	view := loadPhotoResources(t, photoResourcesStackTest, nil)

	function := view.properties(t, pythonFunctionID)
	const functionWhat = "測試函式"
	requireFieldNames(t, functionWhat, function, "Architectures", "Code", "Description", "Environment", "EphemeralStorage", "FunctionName", "LoggingConfig", "MemorySize", "PackageType", "Role", "Timeout")
	requireString(t, functionWhat+" 的 FunctionName", function["FunctionName"], testDerivedFunctionName)
	requireString(t, functionWhat+" 的 Description", function["Description"], "Dedicated test Python photo parser and packager.")
	requireString(t, functionWhat+" 的 MemorySize", function["MemorySize"], "2048")
	requireString(t, functionWhat+" 的 Timeout", function["Timeout"], "120")

	role := view.properties(t, pythonRoleID)
	const roleWhat = "測試角色"
	requireFieldNames(t, roleWhat, role, "AssumeRolePolicyDocument", "ManagedPolicyArns", "MaxSessionDuration", "Path", "PermissionsBoundary", "RoleName")
	requireString(t, roleWhat+" 的 RoleName", role["RoleName"], "${AWS::StackName}-python-photo-parser-role")
	requireString(t, roleWhat+" 的 Path", role["Path"], "/")
	requireStrings(t, roleWhat+" 的 ManagedPolicyArns", role["ManagedPolicyArns"], "${PythonBasicExecutionPolicy}", "${PythonPolicy}")
	requireLambdaTrustOnly(t, roleWhat, role["AssumeRolePolicyDocument"])

	basic := view.properties(t, pythonBasicPolicyID)
	requireString(t, "測試日誌政策的名稱", basic["ManagedPolicyName"], "${AWS::StackName}-python-basic-execution-policy")
	requireString(t, "測試日誌政策的路徑", basic["Path"], "/")
	policy := view.properties(t, pythonPolicyID)
	requireString(t, "測試存取政策的名稱", policy["ManagedPolicyName"], "${AWS::StackName}-python-photo-policy")

	logGroup := view.properties(t, pythonLogGroupID)
	requireString(t, "測試日誌群組的 RetentionInDays", logGroup["RetentionInDays"], "14")

	bucket := view.properties(t, photoBucketID)
	const bucketWhat = "測試儲存桶"
	requireFieldNames(t, bucketWhat, bucket, "BucketEncryption", "LifecycleConfiguration", "OwnershipControls", "PublicAccessBlockConfiguration", "VersioningConfiguration")
	requireString(t, bucketWhat+" 的版本控制", mustDig(t, bucketWhat, bucket, "VersioningConfiguration", "Status"), "Suspended")
	requireBucketBaseline(t, bucketWhat, bucket)
	rules := mustList(t, bucketWhat+" 的生命週期規則", mustDig(t, bucketWhat, bucket, "LifecycleConfiguration", "Rules"), 2)
	requireLifecycleRule(t, bucketWhat+" 的 jobs/ 規則", rules[0], "expire-jobs", "jobs/", "1")
	requireLifecycleRule(t, bucketWhat+" 的 packages/ 規則", rules[1], "expire-packages", "packages/", "1")

	// 有給網頁來源 (本機建立 stack 時額外傳入) 才設定 CORS。
	withOrigin := loadPhotoResources(t, photoResourcesStackTest, map[string]string{"WebOrigin": fakeWebOrigin})
	corsBucket := withOrigin.properties(t, photoBucketID)
	requireFieldNames(t, bucketWhat+" (有網頁來源)", corsBucket, "BucketEncryption", "CorsConfiguration", "LifecycleConfiguration", "OwnershipControls", "PublicAccessBlockConfiguration", "VersioningConfiguration")
	corsRules := mustList(t, bucketWhat+" 的 CORS 規則", mustDig(t, bucketWhat, corsBucket, "CorsConfiguration", "CorsRules"), 1)
	corsRule := mustObject(t, bucketWhat+" 的 CORS 規則", corsRules[0])
	requireFieldNames(t, bucketWhat+" 的 CORS 規則", corsRule, "AllowedMethods", "AllowedOrigins", "MaxAge")
	requireStrings(t, bucketWhat+" 的 AllowedOrigins", corsRule["AllowedOrigins"], fakeWebOrigin)
	requireStrings(t, bucketWhat+" 的 AllowedMethods", corsRule["AllowedMethods"], "GET", "HEAD")
	requireString(t, bucketWhat+" 的 MaxAge", corsRule["MaxAge"], "300")
}

// TestPhotoResourcesTestEnvironmentPolicies 確認測試環境兩個受管政策的 statement：
// 沒有整個區域的 logs:CreateLogGroup 與 whatsnew/ 權限，另有清除中斷上傳與對整個儲存桶列舉的權限。
func TestPhotoResourcesTestEnvironmentPolicies(t *testing.T) {
	view := loadPhotoResources(t, photoResourcesStackTest, nil)
	const bucketArn = "${PhotoBucket.Arn}"

	requirePolicyVersion(t, view, pythonBasicPolicyID)
	requireEqual(t, "測試日誌政策的 statement", view.policyStatements(t, pythonBasicPolicyID), []policyStatement{
		newStatement("", []string{"logs:CreateLogStream", "logs:PutLogEvents"}, []string{logGroupArnPrefix + "/aws/lambda/" + testDerivedFunctionName + ":*"}),
	})

	requirePolicyVersion(t, view, pythonPolicyID)
	requireEqual(t, "測試存取政策的 statement", view.policyStatements(t, pythonPolicyID), []policyStatement{
		newStatement("S3JobStorage", []string{"s3:PutObject", "s3:GetObject"}, []string{bucketArn + "/jobs/*"}),
		newStatement("S3PackageStorage", []string{"s3:PutObject", "s3:GetObject", "s3:HeadObject"}, []string{bucketArn + "/packages/*"}),
		newStatement("S3PackageUploadAbort", []string{"s3:AbortMultipartUpload"}, []string{bucketArn + "/packages/*"}),
		newStatement("S3BucketObjectCheck", []string{"s3:ListBucket"}, []string{bucketArn}),
		newStatement("LambdaSelfInvoke", []string{"lambda:InvokeFunction"}, []string{functionArnPrefix + testDerivedFunctionName, functionArnPrefix + testDerivedFunctionName + ":*"}),
	})
}

// TestPhotoResourcesLogGroupMatchesFunction 確認兩個環境的日誌群組名稱都是 /aws/lambda/<函式名稱>，
// 與函式的名稱一致，函式的 LoggingConfig 也指向這個日誌群組 (先建日誌群組，Lambda 才不會自己建一個沒有保留天數的)。
func TestPhotoResourcesLogGroupMatchesFunction(t *testing.T) {
	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)
			wantName := "/aws/lambda/" + expectedFunctionName(stack)
			requireString(t, stack+" 的日誌群組名稱", view.properties(t, pythonLogGroupID)["LogGroupName"], wantName)
			requireString(t, stack+" 的函式名稱", view.properties(t, pythonFunctionID)["FunctionName"], expectedFunctionName(stack))
			requireString(t, stack+" 的 LoggingConfig.LogGroup", mustDig(t, stack, view.properties(t, pythonFunctionID), "LoggingConfig", "LogGroup"), "${"+pythonLogGroupID+"}")
		})
	}
}

// TestPhotoResourcesHeadObjectLintIgnore 確認 s3:HeadObject 造成的 cfn-lint 動作名稱警告只在用到它的資源層級忽略：
// 用到 s3:HeadObject 的資源必須以 Metadata 忽略 W3037，沒用到的資源不可以忽略任何規則，而且忽略的只有這一條規則。
func TestPhotoResourcesHeadObjectLintIgnore(t *testing.T) {
	tpl := loadPhotoResources(t, photoResourcesStackProd, nil).Template

	usesHeadObject := 0
	for _, logicalID := range slices.Sorted(maps.Keys(tpl.Resources)) {
		resource := tpl.Resources[logicalID]
		uses := slices.Contains(collectStrings(resource.Node), "s3:HeadObject")
		var ignored []string
		if node, found := contract.Lookup(resource.Metadata, "cfn-lint", "config", "ignore_checks"); found {
			ignored = collectStrings(node)
		}

		switch {
		case uses:
			usesHeadObject++
			requireEqual(t, "資源 "+logicalID+" 忽略的 cfn-lint 規則", ignored, []string{headObjectLintRule})
		case len(ignored) > 0:
			t.Errorf("資源 %s 沒有用到 s3:HeadObject，卻忽略了 cfn-lint 規則 %q：只有用到它的資源可以忽略", logicalID, ignored)
		}
	}
	if usesHeadObject != 1 {
		t.Errorf("模板裡應該剛好有 1 個資源用到 s3:HeadObject (存取政策)，實際有 %d 個", usesHeadObject)
	}
}

// spectra-scenario: infrastructure-environments / Self-invoke through a qualified ARN
func TestPhotoResourcesSelfInvokeCoversQualifiedArns(t *testing.T) {
	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)

			var invokeStatements []policyStatement
			for _, logicalID := range []string{pythonBasicPolicyID, pythonPolicyID} {
				for _, statement := range view.policyStatements(t, logicalID) {
					if slices.Contains(statement.Actions, "lambda:InvokeFunction") {
						invokeStatements = append(invokeStatements, statement)
					}
				}
			}
			if len(invokeStatements) != 1 {
				t.Fatalf("%s：lambda:InvokeFunction 的 statement 應該剛好有 1 個，實際有 %d 個", stack, len(invokeStatements))
			}

			name := expectedFunctionName(stack)
			statement := invokeStatements[0]
			if statement.Effect != "Allow" {
				t.Errorf("%s：自呼叫的 statement 應為 Allow，實際是 %q", stack, statement.Effect)
			}
			requireEqual(t, stack+" 的自呼叫動作", statement.Actions, []string{"lambda:InvokeFunction"})
			// 兩個 ARN 都要有：不帶版本的函式 ARN，以及涵蓋任何版本或別名 (alias) 的 :* 形式。
			requireEqual(t, stack+" 的自呼叫資源", statement.Resources, []string{functionArnPrefix + name, functionArnPrefix + name + ":*"})
		})
	}
}

// TestPhotoResourcesPermissionsBoundary 確認權限邊界只在 UsePermissionsBoundary 成立 (測試環境) 時套用，
// 內容是以 AWS::Partition 與 AWS::AccountId 組成的 naver-test-boundary 政策 ARN；正式環境的角色不設權限邊界。
func TestPhotoResourcesPermissionsBoundary(t *testing.T) {
	const boundaryArn = "arn:${AWS::Partition}:iam::${AWS::AccountId}:policy/naver-test-boundary"

	testView := loadPhotoResources(t, photoResourcesStackTest, nil)
	if !testView.Conditions["UsePermissionsBoundary"] {
		t.Error("測試環境的條件 UsePermissionsBoundary 應該成立")
	}
	requireString(t, "測試角色的 PermissionsBoundary", testView.properties(t, pythonRoleID)["PermissionsBoundary"], boundaryArn)

	prodView := loadPhotoResources(t, photoResourcesStackProd, nil)
	if prodView.Conditions["UsePermissionsBoundary"] {
		t.Error("正式環境的條件 UsePermissionsBoundary 不應該成立")
	}
	requireKeyMissing(t, "正式角色", prodView.properties(t, pythonRoleID), "PermissionsBoundary")

	// 權限邊界必須由條件決定：寫成 Fn::If，引用 UsePermissionsBoundary，而且有「條件不成立時移除」的第三個運算元。
	raw, found := contract.Lookup(testView.Template.Resources[pythonRoleID].Properties, "PermissionsBoundary")
	if !found {
		t.Fatal("角色的 Properties 應該有 PermissionsBoundary")
	}
	in, isFunction := contract.AsIntrinsic(raw)
	if !isFunction || in.Name != "Fn::If" || in.Args.Kind != yaml.SequenceNode || len(in.Args.Content) != 3 || in.Args.Content[0].Value != "UsePermissionsBoundary" {
		t.Errorf("角色的 PermissionsBoundary (第 %d 行) 應該寫成 Fn::If，並引用條件 UsePermissionsBoundary", raw.Line)
	}
}

// TestPhotoResourcesExports 確認兩個環境的輸出與 export：只有 PhotoBucketName 與 PythonFunctionArn 兩個，
// export 名稱以 ${Environment}- 開頭 (其他 stack 以 Fn::ImportValue 匯入，名稱被匯入後不能改)，沒有 Go 函式的 export，也沒有條件。
func TestPhotoResourcesExports(t *testing.T) {
	wantOutputs := []struct {
		// name 是輸出名稱。
		name string
		// value 是輸出值化簡後的樣子。
		value string
		// exportSuffix 是 export 名稱接在「<環境>-」之後的部分。
		exportSuffix string
	}{
		{"PhotoBucketName", "${PhotoBucket}", "PhotoBucketName"},
		{"PythonFunctionArn", "${PythonFunction.Arn}", "PythonFunctionArn"},
	}

	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)
			environment := view.Effective["Environment"]
			requireEqual(t, stack+" 的輸出", slices.Sorted(maps.Keys(view.Template.Outputs)), []string{"PhotoBucketName", "PythonFunctionArn"})

			for _, want := range wantOutputs {
				output, found := view.Template.Outputs[want.name]
				if !found {
					t.Errorf("%s：缺少輸出 %s", stack, want.name)
					continue
				}
				if output.Condition != "" {
					t.Errorf("%s：輸出 %s 不應該有條件，實際是 %q", stack, want.name, output.Condition)
				}
				if output.ExportName == nil {
					t.Errorf("%s：輸出 %s 沒有 export", stack, want.name)
					continue
				}

				value, err := view.render(output.Value)
				if err != nil {
					t.Fatalf("%s：化簡輸出 %s 的值失敗：%v", stack, want.name, err)
				}
				requireString(t, stack+" 的輸出 "+want.name+" 的值", value, want.value)

				exportName, err := view.render(output.ExportName)
				if err != nil {
					t.Fatalf("%s：化簡輸出 %s 的 export 名稱失敗：%v", stack, want.name, err)
				}
				requireString(t, stack+" 的輸出 "+want.name+" 的 export 名稱", exportName, environment+"-"+want.exportSuffix)

				// export 名稱要用 Fn::Sub 與 ${Environment} 組成，不能寫死環境名稱。
				in, isFunction := contract.AsIntrinsic(output.ExportName)
				if !isFunction || in.Name != "Fn::Sub" || in.Args.Value != "${Environment}-"+want.exportSuffix {
					t.Errorf("%s：輸出 %s 的 export 名稱應該寫成 !Sub \"${Environment}-%s\"", stack, want.name, want.exportSuffix)
				}
			}
		})
	}
}

// spectra-scenario: infrastructure-environments / Keep production data when a stack is deleted
func TestPhotoResourcesKeepProductionDataOnStackDelete(t *testing.T) {
	view := loadPhotoResources(t, photoResourcesStackProd, nil)
	for _, rule := range photoResourceTypes {
		resource, active := view.Active[rule.LogicalID]
		if !active {
			t.Errorf("正式環境應該建立資源 %s，實際沒有", rule.LogicalID)
			continue
		}
		// stack 被刪除時要保留：Retain 或 RetainExceptOnCreate 都會保留既有的資源 (後者只在建立當次回滾時才刪除)。
		if resource.DeletionPolicy != "Retain" && resource.DeletionPolicy != "RetainExceptOnCreate" {
			t.Errorf("正式資源 %s (%s) 的 DeletionPolicy 應為 Retain 或 RetainExceptOnCreate，實際是 %q：刪除 stack 時不能刪掉正式資料", rule.LogicalID, rule.ResourceType, resource.DeletionPolicy)
		}
		// 資源被取代時也要保留舊的實體資源。
		if resource.UpdateReplacePolicy != "Retain" {
			t.Errorf("正式資源 %s (%s) 的 UpdateReplacePolicy 應為 Retain，實際是 %q", rule.LogicalID, rule.ResourceType, resource.UpdateReplacePolicy)
		}
	}
}

// spectra-scenario: infrastructure-environments / Clean up after a failed creation
func TestPhotoResourcesCleanUpAfterFailedCreation(t *testing.T) {
	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)
			for _, rule := range photoResourceTypes {
				resource, active := view.Active[rule.LogicalID]
				if !active {
					t.Errorf("%s：應該建立資源 %s，實際沒有", stack, rule.LogicalID)
					continue
				}
				// 只有 RetainExceptOnCreate 會在「建立這個資源的操作失敗並回滾」時刪除它，下次部署才能重建；
				// 單純的 Retain 會把半成品留下來，下次建立同名資源就會失敗。
				if resource.DeletionPolicy != "RetainExceptOnCreate" {
					t.Errorf("%s：新建資源 %s (%s) 的 DeletionPolicy 應為 RetainExceptOnCreate，實際是 %q", stack, rule.LogicalID, rule.ResourceType, resource.DeletionPolicy)
				}
			}
		})
	}
}

// TestPhotoResourcesDeletionPolicyClassification 確認模板裡每個資源的刪除政策都符合分類表 (見 helpers_test.go 的 deletionClassification)，
// 沒有列在分類表裡的資源類型也算失敗。
func TestPhotoResourcesDeletionPolicyClassification(t *testing.T) {
	requireDeletionPolicyClassification(t, loadPhotoResources(t, photoResourcesStackTest, nil).Template)
}

// TestDeletionClassificationTable 確認分類表本身：持有資料的資源類型與附屬資源類型各自歸對類別，
// 其中 AWS::Lambda::Url (只出現在匯入的過渡版本) 要列為預設刪除行為，未知的類型查不到。
func TestDeletionClassificationTable(t *testing.T) {
	keepData := []string{
		"AWS::S3::Bucket",
		"AWS::ApiGatewayV2::Api",
		"AWS::ApiGatewayV2::Stage",
		"AWS::Lambda::Function",
		"AWS::IAM::Role",
		"AWS::IAM::ManagedPolicy",
		"AWS::Logs::LogGroup",
		"AWS::ECR::Repository",
	}
	defaultDelete := []string{
		"AWS::ApiGatewayV2::Route",
		"AWS::ApiGatewayV2::Integration",
		"AWS::Lambda::Permission",
		"AWS::Lambda::Url",
	}

	for _, resourceType := range keepData {
		if class, classified := deletionClassOf(resourceType); !classified || class != deletionKeepData {
			t.Errorf("資源類型 %s 應該歸在「持有資料或對外識別」(RetainExceptOnCreate) 這一類", resourceType)
		}
	}
	for _, resourceType := range defaultDelete {
		if class, classified := deletionClassOf(resourceType); !classified || class != deletionDefault {
			t.Errorf("資源類型 %s 應該歸在「預設刪除行為」這一類", resourceType)
		}
	}
	if _, classified := deletionClassOf("AWS::Unknown::Thing"); classified {
		t.Error("分類表不應該認得未知的資源類型")
	}
	if want := len(keepData) + len(defaultDelete); len(deletionClassification) != want {
		t.Errorf("分類表應該有 %d 列，實際有 %d 列；新增或移除分類時，請同步更新這個測試", want, len(deletionClassification))
	}
}

// spectra-scenario: infrastructure-environments / Keep account identifiers out of the templates
func TestSharedFilesHaveNoAccountIdentifiers(t *testing.T) {
	// photo-resources 的模板與兩個參數檔必須存在，也必須乾淨。
	for _, path := range []string{
		PhotoResourcesTemplate,
		parameterFilePath(photoResourcesStackTest),
		parameterFilePath(photoResourcesStackProd),
	} {
		t.Run(path, func(t *testing.T) {
			requireNoAccountIdentifiers(t, path)
		})
	}

	// 另一份共用模板 (API Gateway) 與它的參數檔由別的任務建立，已經存在時一併檢查。
	for _, path := range []string{
		APIGatewayTemplate,
		parameterFilePath("test-api-gateway"),
		parameterFilePath("prod-api-gateway"),
	} {
		t.Run(path, func(t *testing.T) {
			if !repoFileExists(t, path) {
				t.Skipf("%s 還不存在，略過", path)
			}
			requireNoAccountIdentifiers(t, path)
		})
	}
}
