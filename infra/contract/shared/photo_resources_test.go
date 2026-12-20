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
	// pythonFunctionID 是 Python Lambda 函式資源的邏輯名稱。
	pythonFunctionID = "PythonFunction"
	// pythonRoleID 是 Python 執行角色資源的邏輯名稱。
	pythonRoleID = "PythonRole"
	// pythonPolicyID 是照片函式呼叫任務服務的受管政策資源的邏輯名稱 (正式環境的 PythonPolicyName)：這份政策只有呼叫任務服務一個 statement。
	pythonPolicyID = "PythonPolicy"
	// pythonBasicPolicyID 是寫入日誌用的受管政策資源的邏輯名稱 (正式環境的 PythonBasicExecutionPolicyName)。
	pythonBasicPolicyID = "PythonBasicExecutionPolicy"
	// pythonLogGroupID 是日誌群組資源的邏輯名稱。
	pythonLogGroupID = "PythonLogGroup"
	// packagerFunctionID 是打包服務 Lambda 函式資源的邏輯名稱。
	packagerFunctionID = "PackagerFunction"
	// packagerRoleID 是打包服務執行角色資源的邏輯名稱 (只有一份內嵌政策，沒有受管政策)。
	packagerRoleID = "PackagerRole"
	// packagerLogGroupID 是打包服務日誌群組資源的邏輯名稱。
	packagerLogGroupID = "PackagerLogGroup"
	// jobServiceFunctionID 是任務服務 Lambda 函式資源的邏輯名稱。
	jobServiceFunctionID = "JobServiceFunction"
	// jobServiceRoleID 是任務服務執行角色資源的邏輯名稱 (只有一份內嵌政策，沒有受管政策)。
	jobServiceRoleID = "JobServiceRole"
	// jobServiceLogGroupID 是任務服務日誌群組資源的邏輯名稱。
	jobServiceLogGroupID = "JobServiceLogGroup"
	// photoBucketID 是 photo-storage 模板裡 S3 儲存桶資源的邏輯名稱：這份模板沒有儲存桶，只在對照儲存桶名稱時讀 photo-storage 模板的這個資源。
	photoBucketID = "PhotoBucket"
)

const (
	// prodFunctionName 是正式 Python 函式的名稱 (依 prod-inventory.md)。
	prodFunctionName = "naver-blog-image-downloader"
	// prodRoleName 是正式執行角色的名稱 (依 prod-inventory.md)。
	prodRoleName = "naver-blog-image-downloader-role-cwz6415f"
	// prodRolePath 是正式執行角色與日誌政策的 IAM 路徑 (Lambda 主控台建立的路徑)。
	prodRolePath = "/service-role/"
	// prodPolicyName 是正式照片函式政策 (只有呼叫任務服務的受管政策，名稱沿用原本的名稱) 的名稱 (依 prod-inventory.md)。
	prodPolicyName = "naver-blog-downloader-async-policy"
	// prodBasicExecutionPolicyName 是正式日誌政策的名稱 (Lambda 主控台產生，依 prod-inventory.md)。
	prodBasicExecutionPolicyName = "AWSLambdaBasicExecutionRole-e6407ae6-50c6-45de-9bdf-2ad32963a3e8"
	// prodBucketName 是正式儲存桶的名稱 (依 prod-inventory.md)：儲存桶本身在 photo-storage 模板，
	// 這份模板與它的參數檔都不能出現這個名稱，名稱一律從 photo-storage stack 的 export 匯入。
	prodBucketName = "naver-blog-download-jobs"
	// prodPhotoStorageStack 是正式環境 photo-storage stack 的名稱，也是它的參數檔檔名 (不含副檔名)。
	prodPhotoStorageStack = "prod-photo-storage"
)

const (
	// removedBucketParameter 是曾經用來傳入儲存桶名稱的參數名稱：現在儲存桶名稱一律匯入 <環境>-PhotoBucketName，
	// 模板不能再宣告這個參數，兩個參數檔也不能再給它。
	removedBucketParameter = "PhotoBucketName"
	// bucketExportName 是匯入儲存桶名稱時，export 名稱在模板裡的寫法 (Fn::Sub 的樣板字串)。
	bucketExportName = "${Environment}-PhotoBucketName"
	// bucketOutputName 是 photo-storage 模板輸出儲存桶名稱的輸出名稱，export 名稱就是 bucketExportName。
	bucketOutputName = "PhotoBucketName"
	// bucketArnPrefix 是 S3 儲存桶 ARN 在儲存桶名稱之前的部分，分區用佔位符。
	bucketArnPrefix = "arn:${AWS::Partition}:s3:::"
)

const (
	// testDerivedFunctionName 是測試環境沒給函式名稱時，由 stack 名稱衍生的函式名稱，
	// 化簡後 ${AWS::StackName} 仍是佔位符 (部署時才會換成 stack 名稱)。
	testDerivedFunctionName = "${AWS::StackName}-python-photo-parser"
	// functionArnPrefix 是 Lambda 函式 ARN 在函式名稱之前的部分，帳號、區域與分區都用佔位符。
	functionArnPrefix = "arn:${AWS::Partition}:lambda:${AWS::Region}:${AWS::AccountId}:function:"
	// logGroupArnPrefix 是日誌群組 ARN 在群組名稱之前的部分，帳號、區域與分區都用佔位符。
	logGroupArnPrefix = "arn:${AWS::Partition}:logs:${AWS::Region}:${AWS::AccountId}:log-group:"
	// approvedImageHosts 是核准的圖片主機清單 (三個主機，含 blogfiles.pstatic.net)，
	// 只有打包服務函式以環境變數 IMAGE_HOSTS 取得 (兩個環境一律設定、沒有開關；照片函式與任務服務函式沒有這個變數)，與 Go 程式的核准清單一致。
	approvedImageHosts = "postfiles.pstatic.net,mblogthumb-phinf.pstatic.net,blogfiles.pstatic.net"
)

const (
	// derivedPackagerName 是打包服務函式的名稱，兩個環境都由 stack 名稱衍生，
	// 化簡後 ${AWS::StackName} 仍是佔位符 (部署時才會換成 stack 名稱)。
	derivedPackagerName = "${AWS::StackName}-python-packager"
	// stackNamePlaceholder 是 stack 名稱在化簡後的佔位符，要和 stack 的實際名稱比對時，先換成 stack 名稱。
	stackNamePlaceholder = "${AWS::StackName}"
	// packagerImageCommand 是打包服務函式以 ImageConfig.Command 換入的入口 (映像本身的 ENTRYPOINT 與 CMD 不變)。
	packagerImageCommand = "packager_app.lambda_handler"
	// packagerFunctionNameVariable 是曾經給照片函式取得打包服務函式名稱的環境變數：照片函式不再呼叫打包服務，現在三支函式都不能有這個變數 (測試用它確認沒有函式帶著它)。
	packagerFunctionNameVariable = "PACKAGER_FUNCTION_NAME"
	// packagerOutputName 是模板輸出打包服務函式 ARN 的輸出名稱。
	packagerOutputName = "PackagerFunctionArn"
	// removedPhotoFunctionOutputName 是已移除的輸出名稱：沒有任何 API 路由接照片函式，模板不能再輸出或匯出照片函式的 ARN (<環境>-PythonFunctionArn)。
	removedPhotoFunctionOutputName = "PythonFunctionArn"
	// derivedJobServiceName 是任務服務函式的名稱，兩個環境都由 stack 名稱衍生，
	// 化簡後 ${AWS::StackName} 仍是佔位符 (部署時才會換成 stack 名稱)。
	derivedJobServiceName = "${AWS::StackName}-python-jobs"
	// jobServiceImageCommand 是任務服務函式以 ImageConfig.Command 換入的入口 (映像本身的 ENTRYPOINT 與 CMD 不變)。
	jobServiceImageCommand = "job_service_app.lambda_handler"
	// jobServiceFunctionNameVariable 是打包服務函式與照片函式用來取得任務服務函式名稱的環境變數；任務服務函式本身沒有這個變數。
	jobServiceFunctionNameVariable = "JOB_SERVICE_FUNCTION_NAME"
	// jobServiceOutputName 是模板輸出任務服務函式 ARN 的輸出名稱。
	jobServiceOutputName = "JobServiceFunctionArn"
	// extractionFunctionNameVariable 是任務服務函式用來取得照片函式 (擷取 worker) 名稱的環境變數，只有任務服務函式有這個變數。
	extractionFunctionNameVariable = "EXTRACTION_FUNCTION_NAME"
	// testBoundaryArn 是測試環境角色必須套用的權限邊界 (naver-test-boundary) 的 ARN，帳號與分區用佔位符。
	testBoundaryArn = "arn:${AWS::Partition}:iam::${AWS::AccountId}:policy/naver-test-boundary"
)

const (
	// s3JobsKey 是 s3AccessByResource 結果裡「jobs/* 底下的物件」這一組的鍵。
	s3JobsKey = "jobs/*"
	// s3PackagesKey 是 s3AccessByResource 結果裡「packages/* 底下的物件」這一組的鍵。
	s3PackagesKey = "packages/*"
	// s3BucketKey 是 s3AccessByResource 結果裡「整個儲存桶」(不含物件) 這一組的鍵。
	s3BucketKey = "bucket"
)

// photoResourcesStacks 是 photo-resources 在兩個環境的 stack 名稱，多數檢查要對兩個環境各跑一次。
var photoResourcesStacks = []string{photoResourcesStackTest, photoResourcesStackProd}

// extractionFunctionExampleNames 是 spec 範例表「Photo function named for the job service」的兩列：每個環境的照片函式完整名稱 (把 ${AWS::StackName} 換成 stack 名稱之後)，
// 也就是任務服務的 EXTRACTION_FUNCTION_NAME 與它的 ARN 裡的函式名稱。
var extractionFunctionExampleNames = map[string]string{
	photoResourcesStackTest: "test-photo-resources-python-photo-parser",
	photoResourcesStackProd: "naver-blog-image-downloader",
}

// resourceTypeRule 是「某個邏輯名稱的資源應該是什麼類型」的預期。
type resourceTypeRule struct {
	// LogicalID 是資源的邏輯名稱。
	LogicalID string
	// ResourceType 是資源預期的 CloudFormation 類型。
	ResourceType string
}

// photoResourceTypes 是 photo-resources 在每個環境都會建立的資源，不多也不少 (照片函式、打包服務與任務服務各一組函式、角色與日誌群組，再加兩個受管政策)；它們都是持有資料或對外識別的資源。
// 儲存桶已搬到 photo-storage 模板 (由 infra/contract/platform 檢查)，所以不在這張表裡。
var photoResourceTypes = []resourceTypeRule{
	{pythonFunctionID, "AWS::Lambda::Function"},
	{pythonRoleID, "AWS::IAM::Role"},
	{pythonPolicyID, "AWS::IAM::ManagedPolicy"},
	{pythonBasicPolicyID, "AWS::IAM::ManagedPolicy"},
	{pythonLogGroupID, "AWS::Logs::LogGroup"},
	{packagerFunctionID, "AWS::Lambda::Function"},
	{packagerRoleID, "AWS::IAM::Role"},
	{packagerLogGroupID, "AWS::Logs::LogGroup"},
	{jobServiceFunctionID, "AWS::Lambda::Function"},
	{jobServiceRoleID, "AWS::IAM::Role"},
	{jobServiceLogGroupID, "AWS::Logs::LogGroup"},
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

// importedBucketExport 回傳某個環境匯入的儲存桶名稱 export：<環境>-PhotoBucketName，環境名稱取自 stack 名稱。
func importedBucketExport(stackName string) string {
	return strings.TrimSuffix(stackName, "-photo-resources") + "-PhotoBucketName"
}

// importedBucketName 回傳某個環境的儲存桶名稱，放進 Fn::Sub 變數 (組成 S3 ARN) 時化簡後的樣子：
// ${ImportValue:<環境>-PhotoBucketName} (見 importPlaceholderOpen)。
func importedBucketName(stackName string) string {
	return importPlaceholderOpen + importedBucketExport(stackName) + "}"
}

// functionVariablesFor 回傳 logicalID 這支 Lambda 函式資源的環境變數 (化簡後)。
func functionVariablesFor(t *testing.T, view *environmentView, logicalID string) map[string]any {
	t.Helper()
	variables := mustDig(t, view.Name+" 的函式 "+logicalID, view.properties(t, logicalID), "Environment", "Variables")
	return mustObject(t, view.Name+" 的函式 "+logicalID+" 的環境變數", variables)
}

// functionVariables 回傳 Python 函式 (照片函式) 的環境變數 (化簡後)。
func functionVariables(t *testing.T, view *environmentView) map[string]any {
	t.Helper()
	return functionVariablesFor(t, view, pythonFunctionID)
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

// TestPhotoResourcesResourceSet 確認兩個環境都建立同一組資源：照片函式、打包服務與任務服務各一組函式、角色、日誌群組與非同步呼叫設定，加上兩個受管政策，不多也不少
// (非同步呼叫設定的內容由 TestPhotoResourcesEventInvokeConfigSettings 檢查)；
// 而且模板裡宣告的資源 (不論條件) 沒有任何 AWS::S3::Bucket：儲存桶已搬到 photo-storage 模板，由 infra/contract/platform 檢查。
func TestPhotoResourcesResourceSet(t *testing.T) {
	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)
			// 非同步呼叫設定是附屬資源，不在 photoResourceTypes 裡 (那份清單也被保留正式資料的檢查使用)，這裡另外加進預期的資源。
			wantRules := slices.Clone(photoResourceTypes)
			for _, config := range photoEventInvokeConfigs {
				wantRules = append(wantRules, resourceTypeRule{config.Lifetime.ConfigID, eventInvokeConfigType})
			}
			wantIDs := make([]string, 0, len(wantRules))
			for _, rule := range wantRules {
				wantIDs = append(wantIDs, rule.LogicalID)
				resource, found := view.Active[rule.LogicalID]
				if !found {
					t.Errorf("%s：應該建立資源 %s，實際沒有", stack, rule.LogicalID)
					continue
				}
				if resource.Type != rule.ResourceType {
					t.Errorf("%s：資源 %s 的類型應為 %s，實際是 %s", stack, rule.LogicalID, rule.ResourceType, resource.Type)
				}
			}
			requireEqual(t, stack+" 實際建立的資源", slices.Sorted(maps.Keys(view.Active)), slices.Sorted(slices.Values(wantIDs)))

			// 不論條件是否成立，模板裡都不能有儲存桶：它由 photo-storage 的 stack 管理，同一個儲存桶不能同時屬於兩個 stack。
			for _, logicalID := range slices.Sorted(maps.Keys(view.Template.Resources)) {
				resource := view.Template.Resources[logicalID]
				if resource.Type == "AWS::S3::Bucket" {
					t.Errorf("%s：資源 %s 是 AWS::S3::Bucket：儲存桶已搬到 photo-storage 模板，這份模板不能再定義儲存桶", stack, logicalID)
				}
			}
		})
	}
}

// TestPhotoResourcesParametersDeclared 確認模板的關鍵參數：Environment 只接受 test 與 prod、映像參數沒有預設值
// (每次部署都要明確傳入)；
// 而且沒有 AI 解析器的開關參數 EnableAiParser (打包服務函式的 IMAGE_HOSTS 兩個環境一律設定，見 TestSharedFilesHaveNoAiParserSwitch)，
// 也沒有網頁來源參數 WebOrigin (儲存桶已搬到 photo-storage 模板，CORS 由那份模板設定)，
// 更沒有儲存桶名稱參數 PhotoBucketName (儲存桶名稱由模板匯入，見 TestPhotoResourcesBucketNameComesFromImport)。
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

	if _, declared := tpl.Parameters["EnableAiParser"]; declared {
		t.Error("模板不應該宣告參數 EnableAiParser：AI 解析器沒有開關，打包服務函式在兩個環境一律取得 IMAGE_HOSTS")
	}

	image, declared := tpl.Parameters["PythonImageUri"]
	if !declared {
		t.Fatal("模板應該宣告參數 PythonImageUri")
	}
	if image.Default != nil {
		t.Errorf("PythonImageUri 不應該有預設值 (映像由部署流程每次傳入)，實際是 %q", *image.Default)
	}

	if _, declared := tpl.Parameters["WebOrigin"]; declared {
		t.Error("模板不應該宣告參數 WebOrigin：儲存桶已搬到 photo-storage 模板，網頁來源改由那份模板的參數 WebOrigin 設定")
	}

	if _, declared := tpl.Parameters[removedBucketParameter]; declared {
		t.Errorf("模板不應該宣告參數 %s：儲存桶名稱改由模板匯入 %s，不從參數傳入", removedBucketParameter, bucketExportName)
	}
}

// TestPhotoResourcesParameterFiles 確認兩個參數檔：只含模板宣告的參數、不含映像，
// Environment 與檔名相符，不含已移除的 EnableAiParser，也不含儲存桶名稱 PhotoBucketName (儲存桶名稱由模板匯入)；
// 正式參數檔寫出盤點到的既有名稱，測試參數檔只有 Environment (名稱由 stack 名稱衍生)。
func TestPhotoResourcesParameterFiles(t *testing.T) {
	prodValues := [][2]string{
		{"Environment", "prod"},
		{"PythonFunctionName", prodFunctionName},
		{"PythonRoleName", prodRoleName},
		{"PythonRolePath", prodRolePath},
		{"PythonPolicyName", prodPolicyName},
		{"PythonBasicExecutionPolicyName", prodBasicExecutionPolicyName},
		{"PythonBasicExecutionPolicyPath", prodRolePath},
	}
	testValues := [][2]string{
		{"Environment", "test"},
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
			if _, found := view.Given["PythonImageUri"]; found {
				t.Errorf("%s 的參數檔不應該含有 PythonImageUri：映像由部署流程每次傳入", stack)
			}
			if _, found := view.Given["EnableAiParser"]; found {
				t.Errorf("%s 的參數檔不應該含有 EnableAiParser：AI 解析器的開關已經移除", stack)
			}
			if _, found := view.Given[removedBucketParameter]; found {
				t.Errorf("%s 的參數檔不應該含有 %s：儲存桶名稱由模板匯入 %s，不從參數傳入", stack, removedBucketParameter, bucketExportName)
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
// 沒有列在「成立」清單的條件一律必須是不成立，所以新增條件時要同步更新這張表；
// 另外確認已經不再需要的四個條件 (ExpireTemporaryPackages、HasWebOrigin、HasPhotoBucketName 隨儲存桶搬到 photo-storage；AllowBucketObjectCheck 因為 s3:ListBucket 改成兩個環境都一律加入而不再需要) 已經從這份模板移除。
func TestPhotoResourcesConditionsFollowEnvironment(t *testing.T) {
	testTrue := []string{
		"UsePermissionsBoundary",
		"CleanUpIncompleteUploads",
	}
	prodTrue := []string{
		"AllowLogGroupCreation",
		"HasDebugMode",
		"HasPythonFunctionName",
		"HasPythonRoleName",
		"HasPythonPolicyName",
		"HasPythonBasicExecutionPolicyName",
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

	// 已經沒有資源用到的條件，不能留在這份模板裡 (留著容易被誤以為還有作用)。
	tpl := loadPhotoResources(t, photoResourcesStackTest, nil).Template
	for _, removed := range []string{"ExpireTemporaryPackages", "HasWebOrigin", "HasPhotoBucketName", "AllowBucketObjectCheck"} {
		if _, declared := tpl.Conditions[removed]; declared {
			t.Errorf("模板不應該再宣告條件 %s：它已經不再使用，應該從這份模板移除", removed)
		}
	}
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
		contract.CollectIfConditionNames(resource.Node, referenced)

		functions := make(map[string]bool)
		contract.CollectIntrinsicNames(resource.Node, functions)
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
		contract.CollectIfConditionNames(output.Value, referenced)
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
	allowedVariables := []string{"S3_BUCKET_NAME", "DEBUG_MODE", "IMAGE_HOSTS", jobServiceFunctionNameVariable, extractionFunctionNameVariable}

	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)

			for _, text := range contract.CollectStrings(view.Template.Document) {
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
			if functionCount != 3 {
				t.Errorf("%s：模板應該剛好有 3 個 Lambda 函式 (照片函式、打包服務與任務服務，都是 Python)，實際有 %d 個", stack, functionCount)
			}

			for _, logicalID := range []string{pythonFunctionID, packagerFunctionID, jobServiceFunctionID} {
				for name := range functionVariablesFor(t, view, logicalID) {
					if !slices.Contains(allowedVariables, name) {
						t.Errorf("%s：Python 函式 %s 的環境變數 %s 不在核准的清單 %q 內", stack, logicalID, name, allowedVariables)
					}
				}
			}
		})
	}
}

// spectra-scenario: delivery-pipelines / Release a new backend version / Function settings come from the template
//
// TestPhotoResourcesFunctionEnvironmentVariables 確認照片函式的環境變數，而且不多也不少：
// 兩個環境一律有 JOB_SERVICE_FUNCTION_NAME (值是任務服務函式的 Ref，也就是同一個 stack 的任務服務函式名稱)，正式環境另外有 DEBUG_MODE；
// DEBUG_MODE 測試環境不設定 (Python 以「有值就開啟」判斷，連 "false" 都會開啟)；
// 沒有 S3_BUCKET_NAME (照片函式不讀寫任何 S3 物件，任務一律經任務服務)、PACKAGER_FUNCTION_NAME 與 PACKAGER_FUNCTION_ARN (照片函式不呼叫打包服務)，
// 也沒有 IMAGE_HOSTS：核准的圖片主機清單只有打包服務函式有 (見 TestPackagerServiceDefinedInBothEnvironments 與 TestPackagerFunctionSettings)；
// JOB_SERVICE_FUNCTION_NAME 只出現在打包服務與照片函式，這個規則由 TestJobServiceFunctionNameOnlyOnPackagerAndPhotoFunction 檢查。
func TestPhotoResourcesFunctionEnvironmentVariables(t *testing.T) {
	testView := loadPhotoResources(t, photoResourcesStackTest, nil)
	testVariables := functionVariables(t, testView)
	requireFieldNames(t, "測試環境的環境變數", testVariables, jobServiceFunctionNameVariable)
	requireString(t, "測試環境的 "+jobServiceFunctionNameVariable, testVariables[jobServiceFunctionNameVariable], "${"+jobServiceFunctionID+"}")

	prodView := loadPhotoResources(t, photoResourcesStackProd, nil)
	prodVariables := functionVariables(t, prodView)
	requireFieldNames(t, "正式環境的環境變數", prodVariables, "DEBUG_MODE", jobServiceFunctionNameVariable)
	requireString(t, "正式環境的 "+jobServiceFunctionNameVariable, prodVariables[jobServiceFunctionNameVariable], "${"+jobServiceFunctionID+"}")
	requireString(t, "正式環境的 DEBUG_MODE", prodVariables["DEBUG_MODE"], "true")

	// 下面四個變數在兩個環境都不能出現：上面的「剛好這幾個」已經涵蓋，這裡逐一指名，失敗訊息才看得出是哪個設定被加回來。
	for _, view := range []*environmentView{testView, prodView} {
		variables := functionVariables(t, view)
		for _, name := range []string{"S3_BUCKET_NAME", packagerFunctionNameVariable, "PACKAGER_FUNCTION_ARN", "IMAGE_HOSTS"} {
			requireKeyMissing(t, view.Name+" 的照片函式的環境變數", variables, name)
		}
	}
}

// spectra-scenario: delivery-pipelines / Release a new backend version / Function settings come from the template
//
// TestPhotoResourcesProductionFunction 確認正式函式的每個屬性等於盤點結果 (prod-inventory.md)，且屬性不多也不少。
func TestPhotoResourcesProductionFunction(t *testing.T) {
	view := loadPhotoResources(t, photoResourcesStackProd, nil)
	properties := view.properties(t, pythonFunctionID)
	// what 是失敗訊息裡指出受檢函式的名稱。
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
	// what 是失敗訊息裡指出受檢角色的名稱。
	const what = "正式角色"

	requireFieldNames(t, what, role, "AssumeRolePolicyDocument", "ManagedPolicyArns", "MaxSessionDuration", "Path", "RoleName")
	requireString(t, what+" 的 RoleName", role["RoleName"], prodRoleName)
	requireString(t, what+" 的 Path", role["Path"], prodRolePath)
	requireString(t, what+" 的 MaxSessionDuration", role["MaxSessionDuration"], "3600")
	requireStrings(t, what+" 的 ManagedPolicyArns", role["ManagedPolicyArns"], "${PythonBasicExecutionPolicy}", "${PythonPolicy}")
	requireLambdaTrustOnly(t, what, role["AssumeRolePolicyDocument"])
}

// TestPhotoResourcesProductionLogGroup 確認正式日誌群組等於盤點結果：群組名稱是 /aws/lambda/<函式名稱>，日誌保留 7 天。
// 正式儲存桶的檢查 (版本控制、生命週期、加密、擁有權、公開存取封鎖) 已隨儲存桶搬到 infra/contract/platform 的 TestPhotoStorageProductionBucket。
func TestPhotoResourcesProductionLogGroup(t *testing.T) {
	view := loadPhotoResources(t, photoResourcesStackProd, nil)

	logGroup := view.properties(t, pythonLogGroupID)
	// logWhat 是失敗訊息裡指出受檢日誌群組的名稱。
	const logWhat = "正式日誌群組"
	requireFieldNames(t, logWhat, logGroup, "LogGroupName", "RetentionInDays")
	requireString(t, logWhat+" 的 LogGroupName", logGroup["LogGroupName"], "/aws/lambda/"+prodFunctionName)
	requireString(t, logWhat+" 的 RetentionInDays", logGroup["RetentionInDays"], "7")
}

// spectra-scenario: infrastructure-environments / Grant bucket listing in production without a condition
//
// TestPhotoResourcesProductionPolicies 確認兩個正式受管政策等於盤點結果：名稱、路徑與完整的 statement 清單
// (日誌政策含整個區域的 logs:CreateLogGroup；照片函式政策剛好只有呼叫任務服務一個 statement，沒有任何 S3 動作 (包含整個儲存桶的 s3:ListBucket)，也不能自呼叫或呼叫打包服務，逐項比對見 requirePhotoPolicyAllowsOnlyJobService)；
// 這同時是 spec 情境「Grant bucket listing in production without a condition」的最後一句：照片函式的受管政策沒有任何含 S3 動作的 statement
// (打包服務內嵌政策的 S3BucketObjectCheck 由 TestPackagerRoleInlinePolicy 檢查)。
func TestPhotoResourcesProductionPolicies(t *testing.T) {
	view := loadPhotoResources(t, photoResourcesStackProd, nil)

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
	requireFieldNames(t, "正式照片函式政策", policy, "ManagedPolicyName", "PolicyDocument")
	requireString(t, "正式照片函式政策的名稱", policy["ManagedPolicyName"], prodPolicyName)
	requirePolicyVersion(t, view, pythonPolicyID)
	requirePhotoPolicyAllowsOnlyJobService(t, view, "正式照片函式政策")
}

// TestPhotoResourcesTestEnvironmentResources 確認測試環境的資源：名稱由 stack 名稱衍生 (不寫死)、套用權限邊界、
// 描述 (照片函式只執行擷取 worker)、日誌保留 14 天。
// 測試儲存桶的檢查 (不指定名稱、版本控制不保留、jobs/ 與 packages/ 都到期並清除中斷的上傳、CORS) 已隨儲存桶搬到 infra/contract/platform 的 TestPhotoStorageTestEnvironmentBucket。
func TestPhotoResourcesTestEnvironmentResources(t *testing.T) {
	view := loadPhotoResources(t, photoResourcesStackTest, nil)

	function := view.properties(t, pythonFunctionID)
	// functionWhat 是失敗訊息裡指出受檢函式的名稱。
	const functionWhat = "測試函式"
	requireFieldNames(t, functionWhat, function, "Architectures", "Code", "Description", "Environment", "EphemeralStorage", "FunctionName", "LoggingConfig", "MemorySize", "PackageType", "Role", "Timeout")
	requireString(t, functionWhat+" 的 FunctionName", function["FunctionName"], testDerivedFunctionName)
	requireString(t, functionWhat+" 的 Description", function["Description"], "Dedicated test Python extraction worker.")
	requireString(t, functionWhat+" 的 MemorySize", function["MemorySize"], "2048")
	requireString(t, functionWhat+" 的 Timeout", function["Timeout"], "120")

	role := view.properties(t, pythonRoleID)
	// roleWhat 是失敗訊息裡指出受檢角色的名稱。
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
	requireString(t, "測試照片函式政策的名稱", policy["ManagedPolicyName"], "${AWS::StackName}-python-photo-policy")

	logGroup := view.properties(t, pythonLogGroupID)
	requireString(t, "測試日誌群組的 RetentionInDays", logGroup["RetentionInDays"], "14")
}

// TestPhotoResourcesTestEnvironmentPolicies 確認測試環境兩個受管政策的 statement：
// 日誌政策沒有整個區域的 logs:CreateLogGroup；照片函式政策剛好只有呼叫任務服務一個 statement，沒有任何 S3 動作 (包含整個儲存桶的 s3:ListBucket，也沒有清除中斷上傳的 s3:AbortMultipartUpload)，
// 也不能自呼叫或呼叫打包服務，逐項比對見 requirePhotoPolicyAllowsOnlyJobService。
func TestPhotoResourcesTestEnvironmentPolicies(t *testing.T) {
	view := loadPhotoResources(t, photoResourcesStackTest, nil)

	requirePolicyVersion(t, view, pythonBasicPolicyID)
	requireEqual(t, "測試日誌政策的 statement", view.policyStatements(t, pythonBasicPolicyID), []policyStatement{
		newStatement("", []string{"logs:CreateLogStream", "logs:PutLogEvents"}, []string{logGroupArnPrefix + "/aws/lambda/" + testDerivedFunctionName + ":*"}),
	})

	requirePolicyVersion(t, view, pythonPolicyID)
	requirePhotoPolicyAllowsOnlyJobService(t, view, "測試照片函式政策")
}

// spectra-scenario: infrastructure-environments / Keep the bucket in the photo storage template
//
// TestPhotoResourcesBucketNameComesFromImport 確認模板不定義儲存桶，用到的每個儲存桶名稱都來自匯入：
// 模板裡沒有任何 AWS::S3::Bucket 資源；模板的任何文字只要含 PhotoBucketName，就必須剛好是匯入的名稱 ${Environment}-PhotoBucketName
// (所以沒有 PhotoBucketName 參數，也沒有 Ref 它或 ${PhotoBucketName} 的寫法)，也不含正式儲存桶的名稱 naver-blog-download-jobs；
// 每個含 S3 ARN (s3:::) 的文字都以匯入的 ${BucketName} 組成，並且至少有一個這樣的文字 (避免檢查沒有對象時默默通過)；
// 整份模板匯入的名稱剛好七處 (打包服務函式與任務服務函式各一個 S3_BUCKET_NAME，打包服務角色的內嵌政策三個 S3 權限 (packages/*、中斷上傳清除與儲存桶列舉，沒有 jobs/*)，任務服務角色的內嵌政策兩個 S3 權限 (jobs/* 與儲存桶列舉))，每一處都是 ${Environment}-PhotoBucketName；
// 照片函式一處都沒有：它沒有 S3_BUCKET_NAME，受管政策也沒有任何 S3 權限。
// 兩個環境化簡後的值，由 TestPackagerFunctionSettings、TestJobServiceFunctionSettings 與兩個角色的內嵌政策測試檢查。
func TestPhotoResourcesBucketNameComesFromImport(t *testing.T) {
	tpl := loadPhotoResources(t, photoResourcesStackTest, nil).Template

	for _, logicalID := range slices.Sorted(maps.Keys(tpl.Resources)) {
		if tpl.Resources[logicalID].Type == "AWS::S3::Bucket" {
			t.Errorf("資源 %s 是 AWS::S3::Bucket：儲存桶在 photo-storage 模板，這份模板不能定義儲存桶", logicalID)
		}
	}

	bucketArnCount := 0
	for _, text := range contract.CollectStrings(tpl.Document) {
		if strings.Contains(text, removedBucketParameter) && text != bucketExportName {
			t.Errorf("模板的文字 %q 含有 %s：儲存桶名稱只能匯入 %s，不能是參數、Ref 或寫死的名稱", text, removedBucketParameter, bucketExportName)
		}
		if strings.Contains(text, prodBucketName) {
			t.Errorf("模板含有正式儲存桶的名稱 %q (出現在 %q)：儲存桶名稱只能從 photo-storage stack 匯入", prodBucketName, text)
		}
		if strings.Contains(text, "s3:::") {
			bucketArnCount++
			if !strings.Contains(text, "${BucketName}") {
				t.Errorf("模板的 S3 ARN %q 沒有以匯入的儲存桶名稱 (Fn::Sub 變數 BucketName) 組成", text)
			}
		}
	}
	if bucketArnCount == 0 {
		t.Error("模板裡找不到任何 S3 ARN：打包服務與任務服務角色的 S3 權限應該以 arn:${AWS::Partition}:s3:::${BucketName} 組成，BucketName 由匯入取得")
	}

	var imported []string
	collectImportedNames(tpl.Document, &imported)
	requireEqual(t, "照片服務資源模板匯入的名稱", imported, slices.Repeat([]string{bucketExportName}, 7))
}

// spectra-scenario: infrastructure-environments / Keep the bucket in the photo storage template
//
// TestPhotoResourcesImportedBucketNameIsExportedByPhotoStorage 確認這份模板匯入的儲存桶名稱，有 photo-storage 模板以同一個名稱匯出：
// photo-storage 模板的輸出 PhotoBucketName 寫成 export !Sub "${Environment}-PhotoBucketName"，與這份模板匯入的 ${Environment}-PhotoBucketName 完全相同。
// 任何一邊改了名稱、另一邊沒跟著改，部署時才會失敗，所以在這裡先擋下來；
// 反方向 (photo-storage 匯出的名稱就是 photo-resources 匯入的名稱，AI 解析器不匯入) 由 infra/contract/platform 的 TestPhotoStorageExportMatchesBackendImports 檢查。
func TestPhotoResourcesImportedBucketNameIsExportedByPhotoStorage(t *testing.T) {
	var imported []string
	collectImportedNames(loadPhotoResources(t, photoResourcesStackTest, nil).Template.Document, &imported)
	if len(imported) == 0 {
		t.Fatal("照片服務資源模板應該以 Fn::ImportValue 匯入儲存桶名稱，實際沒有任何匯入")
	}
	for _, name := range imported {
		if name != bucketExportName {
			t.Errorf("照片服務資源模板匯入了 %q，只應該匯入 %q (以 Fn::ImportValue 搭配 Fn::Sub 的寫法)", name, bucketExportName)
		}
	}

	photoStorage := loadEnvironmentView(t, PhotoStorageTemplate, prodPhotoStorageStack, nil).Template
	output, found := photoStorage.Outputs[bucketOutputName]
	if !found {
		t.Fatalf("%s 沒有輸出 %s：照片服務資源模板匯入的儲存桶名稱沒有提供方", PhotoStorageTemplate, bucketOutputName)
	}
	if output.ExportName == nil {
		t.Fatalf("%s 的輸出 %s 沒有 export：照片服務資源模板匯入不到儲存桶名稱", PhotoStorageTemplate, bucketOutputName)
	}
	if in, isFunction := contract.AsIntrinsic(output.ExportName); !isFunction || in.Name != "Fn::Sub" || in.Args.Kind != yaml.ScalarNode || in.Args.Value != bucketExportName {
		t.Errorf("%s 的輸出 %s 的 export 名稱 (第 %d 行) 應該寫成 !Sub %q", PhotoStorageTemplate, bucketOutputName, output.ExportName.Line, bucketExportName)
	}
}

// spectra-scenario: infrastructure-environments / Keep the bucket in the photo storage template / Bucket name in the production function settings
//
// TestPhotoResourcesProductionBucketNameIsImported 確認正式環境函式的儲存桶名稱來自 prod-PhotoBucketName 的匯入：
// 以正式參數檔 prod-photo-resources.json 求值，打包服務函式與任務服務函式的 S3_BUCKET_NAME 都是匯入 prod-PhotoBucketName，
// 照片函式沒有 S3_BUCKET_NAME (它不讀寫任何 S3 物件)，
// 而且正式參數檔 (以及它的文字) 沒有 PhotoBucketName，也沒有正式儲存桶的名稱 naver-blog-download-jobs。
// 匯出 prod-PhotoBucketName 的正式 photo-storage stack，用它的正式參數檔建出的儲存桶就是 naver-blog-download-jobs。
// 這個情境的另一半 (正式 Go 函式與 prod-ai-parser.json) 由 infra/contract/aiparser 的 TestAIParserProductionFunctionHasNoBucket 檢查。
func TestPhotoResourcesProductionBucketNameIsImported(t *testing.T) {
	view := loadPhotoResources(t, photoResourcesStackProd, nil)

	for _, functionID := range []string{packagerFunctionID, jobServiceFunctionID} {
		requireEqual(t, "正式函式 "+functionID+" 的 S3_BUCKET_NAME", functionVariablesFor(t, view, functionID)["S3_BUCKET_NAME"], map[string]any{"Fn::ImportValue": "prod-PhotoBucketName"})
	}
	requireKeyMissing(t, "正式照片函式的環境變數", functionVariables(t, view), "S3_BUCKET_NAME")

	if _, found := view.Given[removedBucketParameter]; found {
		t.Errorf("%s 的參數檔不應該含有 %s：正式的儲存桶名稱由 prod-PhotoBucketName 匯入", view.Name, removedBucketParameter)
	}
	text := readRepoText(t, contract.ParameterFilePath(photoResourcesStackProd))
	for _, forbidden := range []string{removedBucketParameter, prodBucketName} {
		if strings.Contains(text, forbidden) {
			t.Errorf("%s 的參數檔含有 %q：正式的儲存桶名稱只能從 prod-PhotoBucketName 匯入，不寫進參數檔", view.Name, forbidden)
		}
	}

	// 匯出 prod-PhotoBucketName 的 photo-storage stack，正式儲存桶的名稱就是 Python 一直在用的那個。
	bucket := loadEnvironmentView(t, PhotoStorageTemplate, prodPhotoStorageStack, nil).properties(t, photoBucketID)
	requireString(t, "正式 photo-storage 儲存桶的 BucketName", bucket["BucketName"], prodBucketName)
}

// spectra-scenario: backend-api-routes / Grant no What's New access in the templates
//
// TestPhotoResourcesGrantNoWhatsNewAccess 確認測試與正式兩個環境的 Python 執行角色都沒有 What's New 的權限：
// 模板沒有宣告 HasWhatsNewRoute 條件，模板裡的任何文字也都不含 whatsnew；
// 角色沒有內嵌政策，附加的每個受管政策 (日誌政策與照片函式政策) 的每個 statement，
// Sid 不含 whatsnew、資源不指向 whatsnew/ 底下，條件值 (例如 s3:prefix) 也不含 whatsnew (都不分大小寫)。
// 這樣日後有人把這項權限加回模板時，CI 會失敗。
func TestPhotoResourcesGrantNoWhatsNewAccess(t *testing.T) {
	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)
			requireNoWhatsNewInTemplate(t, view)

			// 角色的權限只來自附加的受管政策，不可以另外掛內嵌政策。
			role := view.properties(t, pythonRoleID)
			requireKeyMissing(t, stack+" 的 Python 執行角色", role, "Policies")
			attached, isList := contract.AsStringList(role["ManagedPolicyArns"])
			if !isList || len(attached) == 0 {
				t.Fatalf("%s：Python 執行角色應該附加受管政策，實際是 %s", stack, contract.DescribeValue(role["ManagedPolicyArns"]))
			}

			statementCount := 0
			for _, reference := range attached {
				// 受管政策以 !Ref 附加，化簡後是 ${邏輯名稱}。
				logicalID := strings.TrimSuffix(strings.TrimPrefix(reference, "${"), "}")
				for _, statement := range view.policyStatements(t, logicalID) {
					statementCount++
					if strings.Contains(strings.ToLower(statement.Sid), contract.RetiredWhatsNewWord) {
						t.Errorf("%s：政策 %s 的 statement %q 的 Sid 含有已移除的 What's New", stack, logicalID, statement.Sid)
					}
					for _, resource := range statement.Resources {
						if strings.Contains(strings.ToLower(resource), contract.RetiredWhatsNewWord) {
							t.Errorf("%s：政策 %s 的 statement %q 的資源 %q 指向已移除的 whatsnew/", stack, logicalID, statement.Sid, resource)
						}
					}
					for operator, keys := range statement.Conditions {
						for key, values := range keys {
							for _, value := range values {
								if strings.Contains(strings.ToLower(value), contract.RetiredWhatsNewWord) {
									t.Errorf("%s：政策 %s 的 statement %q 的條件 %s 的 %s 含有已移除的 whatsnew/：%q", stack, logicalID, statement.Sid, operator, key, value)
								}
							}
						}
					}
				}
			}
			if statementCount == 0 {
				t.Errorf("%s：附加的受管政策應該有 statement，實際一個都沒有", stack)
			}
		})
	}
}

// TestPhotoResourcesLogGroupMatchesFunction 確認兩個環境三支函式 (照片函式、打包服務與任務服務) 的日誌群組名稱都是 /aws/lambda/<函式名稱>，
// 與各自函式的名稱一致，函式的 LoggingConfig 也指向自己的日誌群組，不會指到另外兩支函式的日誌群組 (先建日誌群組，Lambda 才不會自己建一個沒有保留天數的)。
func TestPhotoResourcesLogGroupMatchesFunction(t *testing.T) {
	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)

			pairs := []struct {
				// functionID 是函式資源的邏輯名稱。
				functionID string
				// logGroupID 是這支函式自己的日誌群組資源的邏輯名稱。
				logGroupID string
				// functionName 是這支函式的名稱 (化簡後)，日誌群組的名稱由它組成。
				functionName string
			}{
				{pythonFunctionID, pythonLogGroupID, expectedFunctionName(stack)},
				{packagerFunctionID, packagerLogGroupID, derivedPackagerName},
				{jobServiceFunctionID, jobServiceLogGroupID, derivedJobServiceName},
			}
			for _, pair := range pairs {
				wantName := "/aws/lambda/" + pair.functionName
				requireString(t, stack+" 的日誌群組 "+pair.logGroupID+" 的名稱", view.properties(t, pair.logGroupID)["LogGroupName"], wantName)
				requireString(t, stack+" 的函式 "+pair.functionID+" 的名稱", view.properties(t, pair.functionID)["FunctionName"], pair.functionName)
				requireString(t, stack+" 的函式 "+pair.functionID+" 的 LoggingConfig.LogGroup", mustDig(t, stack, view.properties(t, pair.functionID), "LoggingConfig", "LogGroup"), "${"+pair.logGroupID+"}")
			}
		})
	}
}

// TestPhotoResourcesHasNoLintIgnores 確認模板裡沒有任何資源用到 s3:HeadObject，也沒有任何資源以 Metadata 忽略 cfn-lint 規則：
// 原本只有照片函式的存取政策因為 s3:HeadObject 觸發 cfn-lint 的 W3037 (IAM 動作名稱) 警告而忽略它；
// 照片函式交出 packages/* 權限之後，整份模板沒有任何政策列 s3:HeadObject (打包服務角色不列它，檢查 ZIP 是否存在由 s3:GetObject 授權)，
// 所以不再有任何資源需要忽略規則，日後有人又加回 s3:HeadObject 或悄悄忽略規則，都會在這裡被擋下來。
func TestPhotoResourcesHasNoLintIgnores(t *testing.T) {
	tpl := loadPhotoResources(t, photoResourcesStackProd, nil).Template

	visited := 0
	for _, logicalID := range slices.Sorted(maps.Keys(tpl.Resources)) {
		visited++
		resource := tpl.Resources[logicalID]
		if slices.Contains(contract.CollectStrings(resource.Node), "s3:HeadObject") {
			t.Errorf("資源 %s 用到了 s3:HeadObject：照片函式已經交出 packages/* 的權限，打包服務也不列這個動作 (檢查 ZIP 是否存在由 s3:GetObject 授權)", logicalID)
		}
		if node, found := contract.Lookup(resource.Metadata, "cfn-lint", "config", "ignore_checks"); found {
			t.Errorf("資源 %s 以 Metadata 忽略了 cfn-lint 規則 %q：模板沒有任何資源需要忽略規則", logicalID, contract.CollectStrings(node))
		}
	}
	// 沒有任何資源可以走訪時，上面的檢查會默默通過，所以至少要走訪到模板宣告的資源。
	if visited == 0 {
		t.Error("模板裡找不到任何資源：檢查沒有對象，不能默默通過")
	}
}

// requirePhotoPolicyAllowsOnlyJobService 確認照片函式的受管政策 (PythonPolicy) 剛好只有一個 statement：
// Sid 是 LambdaJobServiceInvoke、Effect 是 Allow、沒有 Condition、動作剛好是 lambda:InvokeFunction，
// 資源剛好是同一個 stack 的任務服務函式的兩個 ARN (不帶版本，以及加上 :* 的形式)。
// 先逐一指出兩種最常見的多餘權限，失敗訊息才一眼看得出原因：任何 S3 動作 (或萬用動作 *)，以及任何不是任務服務函式的資源 (例如照片函式自己、打包服務函式或儲存桶)；
// 最後再以整份 statement 清單的嚴格比對收尾，所以多出任何一個 statement，或 statement 的任何欄位有差異，都會失敗，不是只檢查某個 statement 存在。
// view 是已載入的環境檢視，what 說明這是哪個環境的政策，只用在失敗訊息。
func requirePhotoPolicyAllowsOnlyJobService(t *testing.T, view *environmentView, what string) {
	t.Helper()
	statements := view.policyStatements(t, pythonPolicyID)
	jobServiceArns := []string{functionArnPrefix + derivedJobServiceName, functionArnPrefix + derivedJobServiceName + ":*"}

	for _, statement := range statements {
		for _, action := range statement.Actions {
			if strings.HasPrefix(action, "s3:") || action == "*" {
				t.Errorf("%s：statement %q 多出動作 %s：照片函式不讀寫任何 S3 物件，政策不能有任何 S3 動作或萬用動作", what, statement.Sid, action)
			}
		}
		for _, resource := range statement.Resources {
			if !slices.Contains(jobServiceArns, resource) {
				t.Errorf("%s：statement %q 的資源 %q 不在允許的範圍內：照片函式能呼叫的函式只有任務服務函式 %q", what, statement.Sid, resource, jobServiceArns)
			}
		}
	}

	requireEqual(t, what+" 的 statement", statements, []policyStatement{
		newStatement("LambdaJobServiceInvoke", []string{"lambda:InvokeFunction"}, jobServiceArns),
	})
}

// spectra-scenario: infrastructure-environments / Call the job service from the photo function
// spectra-scenario: infrastructure-environments / Refuse other invocations from the photo function
// spectra-scenario: backend-ai-photo-parser / Provision test workers and storage from source control
// spectra-scenario: backend-ai-photo-parser / Limit what the test Python role can invoke
//
// TestPhotoFunctionRoleAllowsOnlyJobServiceInvoke 確認照片函式的執行角色，兩個環境都一樣：
// 權限只來自兩個受管政策 (日誌政策與 PythonPolicy)，沒有內嵌政策；受管政策 PythonPolicy 剛好只有一個 statement (見 requirePhotoPolicyAllowsOnlyJobService)；
// 整個角色 (含日誌政策) 沒有任何 S3 動作，也沒有萬用動作 *；
// 能呼叫的函式剛好一組：同一個 stack 的任務服務函式 (Sid 是 LambdaJobServiceInvoke)，不帶版本與加上 :* 的兩個 ARN 都有，
// 所以呼叫自己、打包服務函式或 Go 函式都會被拒絕；
// lambda:InvokeFunction 不分同步與非同步呼叫，所以呼叫任務服務的兩種方式 (RequestResponse 與 Event) 都被涵蓋。
func TestPhotoFunctionRoleAllowsOnlyJobServiceInvoke(t *testing.T) {
	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)
			what := stack + " 的照片函式角色"
			role := view.properties(t, pythonRoleID)

			// 權限只來自兩個受管政策，沒有內嵌政策。
			requireKeyMissing(t, what, role, "Policies")
			requireStrings(t, what+" 的 ManagedPolicyArns", role["ManagedPolicyArns"], "${"+pythonBasicPolicyID+"}", "${"+pythonPolicyID+"}")
			requirePhotoPolicyAllowsOnlyJobService(t, view, stack+" 的照片函式政策")

			// 整個角色的任何 statement 都沒有 S3 動作，也不能用萬用動作 *。
			statements := view.roleStatements(t, pythonRoleID)
			for _, statement := range statements {
				for _, action := range statement.Actions {
					if strings.HasPrefix(action, "s3:") || action == "*" {
						t.Errorf("%s：statement %q 多出動作 %s：照片函式角色不能有任何 S3 動作或萬用動作", what, statement.Sid, action)
					}
				}
			}

			// 能呼叫的函式剛好一組：任務服務函式的兩個 ARN。
			jobServiceArns := []string{functionArnPrefix + derivedJobServiceName, functionArnPrefix + derivedJobServiceName + ":*"}
			invokable := invokeAccessBySid(t, what, statements)
			requireEqual(t, what+" 能呼叫的函式", invokable, map[string][]string{"LambdaJobServiceInvoke": jobServiceArns})

			// 逐一指名不能呼叫的函式：照片函式自己與打包服務函式，不論帶不帶版本；失敗訊息才看得出是哪一條權限被加回來。
			name := expectedFunctionName(stack)
			refused := map[string][]string{
				"照片函式自己": {functionArnPrefix + name, functionArnPrefix + name + ":*"},
				"打包服務函式": {functionArnPrefix + derivedPackagerName, functionArnPrefix + derivedPackagerName + ":*"},
			}
			for label, arns := range refused {
				for _, arn := range arns {
					for sid, resources := range invokable {
						if slices.Contains(resources, arn) {
							t.Errorf("%s：statement %q 允許呼叫%s (%s)：照片函式只能呼叫任務服務函式", what, sid, label, arn)
						}
					}
				}
			}
		})
	}
}

// spectra-scenario: infrastructure-environments / Self-invoke through a qualified ARN
//
// TestPhotoResourcesSelfInvokeCoversQualifiedArns 確認打包服務函式的角色能自呼叫，而且同時涵蓋不帶版本與帶版本或別名的 ARN：
// 角色裡 Sid 是 LambdaSelfInvoke 的 statement，資源剛好是打包服務函式名稱的兩個 ARN (不帶版本，以及加上 :* 的形式)，
// 所以打包服務以 context.invoked_function_arn (可能是別名或版本的 ARN) 呼叫自己時不會被拒絕；
// 角色能呼叫的函式剛好兩組：自呼叫 (LambdaSelfInvoke) 與同一個 stack 的任務服務函式 (LambdaJobServiceInvoke)，每一組都含兩個 ARN，不能多出別的呼叫權限，也不能用萬用動作 *。
// 照片函式不再自呼叫 (擷取 worker 由任務服務派送)，它的角色只能呼叫任務服務，由 TestPhotoFunctionRoleAllowsOnlyJobServiceInvoke 檢查；
// 打包服務角色的逐項比對由 TestPackagerInvokePermissions 檢查，任務服務角色只能呼叫照片函式則由 TestJobServiceRoleInvokesOnlyExtractionFunction 檢查。
func TestPhotoResourcesSelfInvokeCoversQualifiedArns(t *testing.T) {
	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)

			what := stack + " 的打包服務角色"
			statements := view.roleStatements(t, packagerRoleID)

			// 角色的任何 statement 都不能用萬用的動作 *，否則上面兩組以外的函式也能被呼叫。
			for _, statement := range statements {
				if slices.Contains(statement.Actions, "*") {
					t.Errorf("%s：statement %q 用了萬用的動作 *，打包服務角色能呼叫的函式就不只兩組", what, statement.Sid)
				}
			}

			// 兩組都要有不帶版本的函式 ARN 與 :* 形式的 ARN；剛好兩組，多一組或少一組、或 Sid 重複，比對都會失敗。
			requireEqual(t, what+" 能呼叫的函式", invokeAccessBySid(t, what, statements), map[string][]string{
				"LambdaSelfInvoke":       {functionArnPrefix + derivedPackagerName, functionArnPrefix + derivedPackagerName + ":*"},
				"LambdaJobServiceInvoke": {functionArnPrefix + derivedJobServiceName, functionArnPrefix + derivedJobServiceName + ":*"},
			})
		})
	}
}

// TestPhotoResourcesPermissionsBoundary 確認權限邊界只在 UsePermissionsBoundary 成立 (測試環境) 時套用，
// 內容是以 AWS::Partition 與 AWS::AccountId 組成的 naver-test-boundary 政策 ARN；正式環境的角色不設權限邊界。
func TestPhotoResourcesPermissionsBoundary(t *testing.T) {
	testView := loadPhotoResources(t, photoResourcesStackTest, nil)
	if !testView.Conditions["UsePermissionsBoundary"] {
		t.Error("測試環境的條件 UsePermissionsBoundary 應該成立")
	}
	requireString(t, "測試角色的 PermissionsBoundary", testView.properties(t, pythonRoleID)["PermissionsBoundary"], testBoundaryArn)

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

// spectra-scenario: infrastructure-environments / Define the job service in the photo resources template
//
// TestPhotoResourcesExports 確認兩個環境的輸出與 export：剛好只有 PackagerFunctionArn 與 JobServiceFunctionArn 兩個，
// export 名稱以 ${Environment}- 開頭 (其他 stack 以 Fn::ImportValue 匯入，名稱被匯入後不能改)，沒有 Go 函式的 export，也沒有條件；
// 沒有照片函式的輸出 PythonFunctionArn：沒有任何 API 路由接照片函式，平台 1.3.1 起 API Gateway 也不再匯入它，所以模板不能輸出或匯出照片函式的 ARN。
// 原本的輸出 PhotoBucketName 已隨儲存桶搬到 photo-storage 模板，export 名稱不變 (見 infra/contract/platform 的 TestPhotoStorageExports)。
func TestPhotoResourcesExports(t *testing.T) {
	wantOutputs := []struct {
		// name 是輸出名稱。
		name string
		// value 是輸出值化簡後的樣子。
		value string
		// exportSuffix 是 export 名稱接在「<環境>-」之後的部分。
		exportSuffix string
	}{
		{packagerOutputName, "${" + packagerFunctionID + ".Arn}", "PackagerFunctionArn"},
		{jobServiceOutputName, "${" + jobServiceFunctionID + ".Arn}", "JobServiceFunctionArn"},
	}

	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)
			environment := view.Effective["Environment"]
			requireEqual(t, stack+" 的輸出", slices.Sorted(maps.Keys(view.Template.Outputs)), []string{jobServiceOutputName, packagerOutputName})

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

				value, err := view.Render(output.Value)
				if err != nil {
					t.Fatalf("%s：化簡輸出 %s 的值失敗：%v", stack, want.name, err)
				}
				requireString(t, stack+" 的輸出 "+want.name+" 的值", value, want.value)

				exportName, err := view.Render(output.ExportName)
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

			// 照片函式的 ARN 不能以任何名稱輸出或匯出：不論輸出叫什麼，值都不能指向照片函式資源，export 名稱也不能是 <環境>-PythonFunctionArn。
			if _, found := view.Template.Outputs[removedPhotoFunctionOutputName]; found {
				t.Errorf("%s：不應該有輸出 %s：沒有任何 API 路由接照片函式，模板不能再輸出它的 ARN", stack, removedPhotoFunctionOutputName)
			}
			for _, name := range slices.Sorted(maps.Keys(view.Template.Outputs)) {
				output := view.Template.Outputs[name]
				value, err := view.Render(output.Value)
				if err != nil {
					t.Fatalf("%s：化簡輸出 %s 的值失敗：%v", stack, name, err)
				}
				if text, isText := value.(string); isText && strings.Contains(text, "${"+pythonFunctionID) {
					t.Errorf("%s：輸出 %s 的值 %q 指向照片函式 %s：不能輸出照片函式的 ARN", stack, name, text, pythonFunctionID)
				}
				if output.ExportName == nil {
					continue
				}
				exportName, err := view.Render(output.ExportName)
				if err != nil {
					t.Fatalf("%s：化簡輸出 %s 的 export 名稱失敗：%v", stack, name, err)
				}
				if text, isText := exportName.(string); isText && text == environment+"-"+removedPhotoFunctionOutputName {
					t.Errorf("%s：輸出 %s 匯出了 %s：不能匯出照片函式的 ARN", stack, name, text)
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

// TestPhotoResourcesDeletionPolicyClassification 確認模板裡每個資源的刪除政策都符合根套件的分類表 (見 contract.CheckDeletionPolicies)，
// 沒有列在分類表裡的資源類型也算失敗。分類表本身的檢查 (TestDeletionClassificationTable) 四份模板共用，只在根套件做一次。
func TestPhotoResourcesDeletionPolicyClassification(t *testing.T) {
	requireDeletionPolicyClassification(t, loadPhotoResources(t, photoResourcesStackTest, nil).Template)
}

// spectra-scenario: infrastructure-environments / Keep Go resources out of the shared templates
//
// TestSharedFilesHaveNoAiParserSwitch 確認 photo-resources 模板與它的兩個參數檔 (測試與正式) 都沒有 AI 解析器的開關：
// 模板沒有宣告參數 EnableAiParser 與條件 AiParserEnabled，模板的任何地方 (資源、輸出、條件) 都沒有引用它們，
// 參數檔也沒有給 EnableAiParser。打包服務函式的 IMAGE_HOSTS 在兩個環境一律存在
// (存在與屬性由 TestPackagerFunctionSettings 檢查；照片函式沒有 IMAGE_HOSTS，由 TestPackagerServiceDefinedInBothEnvironments 與 TestPhotoResourcesFunctionEnvironmentVariables 檢查；
// AI 路由、整合與呼叫權限由 infra/contract/platform 的 TestAPIGatewayAiResourcesExistInBothEnvironments 檢查)。
// 這個檢查的另一半是 infra/contract/platform 的 TestPlatformFilesHaveNoAiParserSwitch，兩邊各自涵蓋自己的模板與參數檔。
func TestSharedFilesHaveNoAiParserSwitch(t *testing.T) {
	const (
		// switchParameter 是已移除的開關參數名稱。
		switchParameter = "EnableAiParser"
		// switchCondition 是已移除的開關條件名稱。
		switchCondition = "AiParserEnabled"
	)
	views := []*environmentView{
		loadPhotoResources(t, photoResourcesStackTest, nil),
		loadPhotoResources(t, photoResourcesStackProd, nil),
	}
	for _, view := range views {
		t.Run(view.Name, func(t *testing.T) {
			if _, declared := view.Template.Parameters[switchParameter]; declared {
				t.Errorf("%s：模板不應該宣告參數 %s", view.Name, switchParameter)
			}
			if _, declared := view.Template.Conditions[switchCondition]; declared {
				t.Errorf("%s：模板不應該宣告條件 %s", view.Name, switchCondition)
			}
			if _, given := view.Given[switchParameter]; given {
				t.Errorf("%s 的參數檔不應該含有 %s", view.Name, switchParameter)
			}
			for _, text := range contract.CollectStrings(view.Template.Document) {
				if strings.Contains(text, switchParameter) || strings.Contains(text, switchCondition) {
					t.Errorf("%s：模板仍然引用已移除的開關 (出現在 %q)", view.Name, text)
				}
			}
		})
	}
}

// spectra-scenario: infrastructure-environments / Keep account identifiers out of the templates
//
// TestSharedFilesHaveNoAccountIdentifiers 確認 photo-resources 模板與它的兩個參數檔 (測試與正式) 沒有任何 12 位數字：
// 不寫死帳號 ID，也不含帳號 ID 的 ARN，帳號一律用 ${AWS::AccountId} 取得。
// 這個檢查的另一半是 infra/contract/platform 的 TestPlatformFilesHaveNoAccountIdentifiers，兩邊各自涵蓋自己的模板與參數檔。
func TestSharedFilesHaveNoAccountIdentifiers(t *testing.T) {
	// 模板與它的兩個參數檔都必須存在，也必須乾淨：
	// 檔案不存在時 requireNoAccountIdentifiers 會讓測試失敗，不會略過。
	for _, path := range []string{
		PhotoResourcesTemplate,
		contract.ParameterFilePath(photoResourcesStackTest),
		contract.ParameterFilePath(photoResourcesStackProd),
	} {
		t.Run(path, func(t *testing.T) {
			requireNoAccountIdentifiers(t, path)
		})
	}
}

// requireFunctionArnExport 確認模板輸出 outputName 的值是函式 functionID 的 ARN (化簡後是 ${函式.Arn})，
// 而且 export 名稱化簡後等於 wantExport (例如 test-PackagerFunctionArn)。
// stack 是 photo-resources stack 的名稱，只用在失敗訊息；輸出不存在或沒有 export 時讓測試立刻失敗。
func requireFunctionArnExport(t *testing.T, view *environmentView, stack, outputName, functionID, wantExport string) {
	t.Helper()
	output, found := view.Template.Outputs[outputName]
	if !found {
		t.Fatalf("%s：缺少輸出 %s", stack, outputName)
	}
	if output.ExportName == nil {
		t.Fatalf("%s：輸出 %s 沒有 export", stack, outputName)
	}
	value, err := view.Render(output.Value)
	if err != nil {
		t.Fatalf("%s：化簡輸出 %s 的值失敗：%v", stack, outputName, err)
	}
	requireString(t, stack+" 的輸出 "+outputName+" 的值", value, "${"+functionID+".Arn}")
	exportName, err := view.Render(output.ExportName)
	if err != nil {
		t.Fatalf("%s：化簡輸出 %s 的 export 名稱失敗：%v", stack, outputName, err)
	}
	requireString(t, stack+" 的輸出 "+outputName+" 的 export 名稱", exportName, wantExport)
}

// spectra-scenario: infrastructure-environments / Define the packaging service in the photo resources template
// spectra-scenario: infrastructure-environments / Define the packaging service in the photo resources template / Packaging service names per environment
//
// TestPackagerServiceDefinedInBothEnvironments 確認兩個環境的模板都剛好定義三支 Lambda 函式 (照片函式、打包服務函式與任務服務函式)：
// 三支都使用 PythonImageUri 這個映像，打包服務函式與任務服務函式各自以 ImageConfig.Command 換成自己的入口，照片函式沒有 ImageConfig
// (任務服務函式的入口與設定由 TestJobServiceDefinedInBothEnvironments 與 TestJobServiceFunctionSettings 檢查)；
// 打包服務函式的名稱由 stack 名稱衍生 (test-photo-resources-python-packager 與 prod-photo-resources-python-packager)，
// 輸出 PackagerFunctionArn 以 <環境>-PackagerFunctionArn 匯出；
// 只有打包服務函式有核准的圖片主機清單 IMAGE_HOSTS (spec 的「only the packaging service function has IMAGE_HOSTS」)，照片函式與任務服務函式的環境變數都沒有這個鍵。
func TestPackagerServiceDefinedInBothEnvironments(t *testing.T) {
	wantNames := []struct {
		// stack 是 photo-resources stack 的名稱，也是參數檔檔名。
		stack string
		// functionName 是打包服務函式的完整名稱 (把 ${AWS::StackName} 換成 stack 名稱之後)。
		functionName string
		// exportName 是模板輸出打包服務函式 ARN 的 export 名稱。
		exportName string
	}{
		{photoResourcesStackTest, "test-photo-resources-python-packager", "test-PackagerFunctionArn"},
		{photoResourcesStackProd, "prod-photo-resources-python-packager", "prod-PackagerFunctionArn"},
	}

	for _, want := range wantNames {
		t.Run(want.stack, func(t *testing.T) {
			view := loadPhotoResources(t, want.stack, nil)

			// 模板宣告的 Lambda 函式 (不論條件) 與這個環境實際會建立的 Lambda 函式，都剛好是這三支 (依邏輯名稱排序)。
			var declaredFunctions []string
			for _, logicalID := range slices.Sorted(maps.Keys(view.Template.Resources)) {
				if view.Template.Resources[logicalID].Type == "AWS::Lambda::Function" {
					declaredFunctions = append(declaredFunctions, logicalID)
				}
			}
			requireEqual(t, want.stack+" 宣告的 Lambda 函式", declaredFunctions, []string{jobServiceFunctionID, packagerFunctionID, pythonFunctionID})
			var activeFunctions []string
			for _, logicalID := range slices.Sorted(maps.Keys(view.Active)) {
				if view.Active[logicalID].Type == "AWS::Lambda::Function" {
					activeFunctions = append(activeFunctions, logicalID)
				}
			}
			requireEqual(t, want.stack+" 實際建立的 Lambda 函式", activeFunctions, []string{jobServiceFunctionID, packagerFunctionID, pythonFunctionID})

			// 三支函式都用同一個映像參數 PythonImageUri。
			for _, logicalID := range []string{pythonFunctionID, packagerFunctionID, jobServiceFunctionID} {
				imageUri := mustDig(t, want.stack+" 的 "+logicalID, view.properties(t, logicalID), "Code", "ImageUri")
				requireString(t, want.stack+" 的 "+logicalID+" 的 Code.ImageUri", imageUri, "${PythonImageUri}")
			}

			// 照片函式沿用映像本身的入口 (沒有 ImageConfig)，打包服務以 ImageConfig.Command 指定自己的入口 (任務服務的入口由 TestJobServiceDefinedInBothEnvironments 檢查)。
			requireKeyMissing(t, want.stack+" 的照片函式", view.properties(t, pythonFunctionID), "ImageConfig")
			packager := view.properties(t, packagerFunctionID)
			command := mustDig(t, want.stack+" 的打包服務函式", packager, "ImageConfig", "Command")
			requireStrings(t, want.stack+" 的打包服務函式的 ImageConfig.Command", command, packagerImageCommand)

			// 名稱由 stack 名稱衍生，把 stack 名稱代入之後就是範例表裡的名稱。
			requireString(t, want.stack+" 的打包服務函式的 FunctionName", packager["FunctionName"], derivedPackagerName)
			requireString(t, want.stack+" 的打包服務函式代入 stack 名稱之後的名稱", strings.ReplaceAll(derivedPackagerName, stackNamePlaceholder, want.stack), want.functionName)

			// 輸出打包服務函式的 ARN，以 <環境>-PackagerFunctionArn 匯出。
			requireFunctionArnExport(t, view, want.stack, packagerOutputName, packagerFunctionID, want.exportName)

			// 只有打包服務函式有核准的圖片主機清單 IMAGE_HOSTS：打包服務函式一律有，照片函式與任務服務函式的環境變數沒有這個鍵。
			packagerVariables := functionVariablesFor(t, view, packagerFunctionID)
			requireString(t, want.stack+" 的 "+packagerFunctionID+" 的 IMAGE_HOSTS", packagerVariables["IMAGE_HOSTS"], approvedImageHosts)
			requireKeyMissing(t, want.stack+" 的照片函式的環境變數", functionVariablesFor(t, view, pythonFunctionID), "IMAGE_HOSTS")
			requireKeyMissing(t, want.stack+" 的任務服務函式的環境變數", functionVariablesFor(t, view, jobServiceFunctionID), "IMAGE_HOSTS")
		})
	}
}

// spectra-scenario: infrastructure-environments / Define the job service in the photo resources template
// spectra-scenario: backend-image-packaging / Give the packaging service room for a large ZIP
//
// TestPackagerFunctionSettings 確認打包服務函式的每個屬性，且屬性不多也不少：
// 映像、x86_64、記憶體 2048 MB、逾時 120 秒、/tmp 2048 MB、日誌格式 Text 並寫到自己的日誌群組、執行角色是自己的角色；
// 這些設定 (/tmp 除外，它比照片函式大) 與照片函式相同；環境變數的鍵與值：S3_BUCKET_NAME 匯入 <環境>-PhotoBucketName，
// IMAGE_HOSTS 是直接寫在模板的字面值，JOB_SERVICE_FUNCTION_NAME 是任務服務函式的 Ref，DEBUG_MODE 的條件同照片函式 (正式有、測試沒有)。
func TestPackagerFunctionSettings(t *testing.T) {
	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)
			properties := view.properties(t, packagerFunctionID)
			photo := view.properties(t, pythonFunctionID)
			what := stack + " 的打包服務函式"

			requireFieldNames(t, what, properties, "Architectures", "Code", "Environment", "EphemeralStorage", "FunctionName", "ImageConfig", "LoggingConfig", "MemorySize", "PackageType", "Role", "Timeout")
			requireString(t, what+" 的 PackageType", properties["PackageType"], "Image")
			requireStrings(t, what+" 的 Architectures", properties["Architectures"], "x86_64")
			requireString(t, what+" 的 Code.ImageUri", mustDig(t, what, properties, "Code", "ImageUri"), "${PythonImageUri}")
			requireFieldNames(t, what+" 的 ImageConfig", mustObject(t, what+" 的 ImageConfig", properties["ImageConfig"]), "Command")
			requireStrings(t, what+" 的 ImageConfig.Command", mustDig(t, what, properties, "ImageConfig", "Command"), packagerImageCommand)
			requireString(t, what+" 的 MemorySize", properties["MemorySize"], "2048")
			requireString(t, what+" 的 Timeout", properties["Timeout"], "120")
			requireString(t, what+" 的 EphemeralStorage.Size", mustDig(t, what, properties, "EphemeralStorage", "Size"), "2048")
			requireString(t, what+" 的 LoggingConfig.LogFormat", mustDig(t, what, properties, "LoggingConfig", "LogFormat"), "Text")
			requireString(t, what+" 的 LoggingConfig.LogGroup", mustDig(t, what, properties, "LoggingConfig", "LogGroup"), "${"+packagerLogGroupID+"}")
			requireString(t, what+" 的 Role", properties["Role"], "${"+packagerRoleID+".Arn}")

			// 映像、架構、記憶體與逾時的設定與照片函式相同；/tmp 不在這份清單裡，它比照片函式大，由上面的 EphemeralStorage.Size 檢查。
			for _, key := range []string{"Architectures", "Code", "MemorySize", "PackageType", "Timeout"} {
				requireEqual(t, what+" 的 "+key+" (應與照片函式相同)", properties[key], photo[key])
			}

			variables := functionVariablesFor(t, view, packagerFunctionID)
			requireEqual(t, what+" 的 S3_BUCKET_NAME", variables["S3_BUCKET_NAME"], map[string]any{"Fn::ImportValue": importedBucketExport(stack)})
			requireString(t, what+" 的 IMAGE_HOSTS", variables["IMAGE_HOSTS"], approvedImageHosts)
			// JOB_SERVICE_FUNCTION_NAME 是任務服務函式的 Ref，也就是同一個 stack 的任務服務函式名稱 (呼叫權限由 TestPackagerInvokePermissions 檢查)。
			requireString(t, what+" 的 "+jobServiceFunctionNameVariable, variables[jobServiceFunctionNameVariable], "${"+jobServiceFunctionID+"}")
			if stack == photoResourcesStackProd {
				requireFieldNames(t, what+" 的環境變數", variables, "DEBUG_MODE", "IMAGE_HOSTS", jobServiceFunctionNameVariable, "S3_BUCKET_NAME")
				requireString(t, what+" 的 DEBUG_MODE", variables["DEBUG_MODE"], "true")
			} else {
				requireFieldNames(t, what+" 的環境變數", variables, "IMAGE_HOSTS", jobServiceFunctionNameVariable, "S3_BUCKET_NAME")
			}

			// IMAGE_HOSTS 沒有開關：直接寫成純文字字面值，不是 Fn::If 或任何內建函式。
			raw, found := contract.Lookup(view.Template.Resources[packagerFunctionID].Properties, "Environment", "Variables", "IMAGE_HOSTS")
			if !found {
				t.Fatalf("%s：環境變數裡找不到 IMAGE_HOSTS", what)
			}
			if _, isFunction := contract.AsIntrinsic(raw); isFunction || raw.Kind != yaml.ScalarNode {
				t.Errorf("%s的 IMAGE_HOSTS (第 %d 行) 必須直接寫成純文字字面值：它沒有開關，不能用 Fn::If 或任何內建函式", what, raw.Line)
			}

			// DEBUG_MODE 的條件與照片函式相同：寫成 Fn::If 並引用 HasDebugMode。
			debugMode, found := contract.Lookup(view.Template.Resources[packagerFunctionID].Properties, "Environment", "Variables", "DEBUG_MODE")
			if !found {
				t.Fatalf("%s：環境變數裡找不到 DEBUG_MODE 的寫法", what)
			}
			in, isFunction := contract.AsIntrinsic(debugMode)
			if !isFunction || in.Name != "Fn::If" || in.Args.Kind != yaml.SequenceNode || len(in.Args.Content) != 3 || in.Args.Content[0].Value != "HasDebugMode" {
				t.Errorf("%s的 DEBUG_MODE (第 %d 行) 應該寫成 Fn::If，並引用條件 HasDebugMode (與照片函式相同)", what, debugMode.Line)
			}
		})
	}
}

// TestPackagerLogGroup 確認打包服務的日誌群組：群組名稱是 /aws/lambda/<打包服務函式名稱>，保留天數與照片函式的日誌群組相同
// (正式 7 天，測試 14 天)，屬性不多也不少，而且函式的 LoggingConfig 指向它 (先建日誌群組，Lambda 才不會自己建一個沒有保留天數的)。
func TestPackagerLogGroup(t *testing.T) {
	wantRetention := map[string]string{
		photoResourcesStackTest: "14",
		photoResourcesStackProd: "7",
	}
	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)
			logGroup := view.properties(t, packagerLogGroupID)
			// what 是失敗訊息裡指出受檢日誌群組的名稱。
			const what = "打包服務日誌群組"

			requireFieldNames(t, what, logGroup, "LogGroupName", "RetentionInDays")
			requireString(t, what+" 的 LogGroupName", logGroup["LogGroupName"], "/aws/lambda/"+derivedPackagerName)
			requireString(t, what+" 的 RetentionInDays", logGroup["RetentionInDays"], wantRetention[stack])
			requireEqual(t, what+" 的 RetentionInDays (應與照片函式的日誌群組相同)", logGroup["RetentionInDays"], view.properties(t, pythonLogGroupID)["RetentionInDays"])

			// 日誌群組的名稱與打包服務函式的名稱一致。
			requireString(t, what+" 對應的函式名稱", view.properties(t, packagerFunctionID)["FunctionName"], derivedPackagerName)
		})
	}
}

// requireRoleBoundary 確認一個執行角色的權限邊界：測試環境套用 naver-test-boundary，正式環境不套用；
// 而且權限邊界由 UsePermissionsBoundary 條件決定：寫成 Fn::If，引用條件 UsePermissionsBoundary，並有「條件不成立時移除」的第三個運算元。
// stack 是 photo-resources stack 的名稱，roleID 是要檢查的角色資源的邏輯名稱，失敗訊息裡會帶這兩個名稱。
func requireRoleBoundary(t *testing.T, view *environmentView, stack, roleID string) {
	t.Helper()
	properties := view.properties(t, roleID)
	if stack == photoResourcesStackTest {
		requireString(t, stack+" 的角色 "+roleID+" 的 PermissionsBoundary", properties["PermissionsBoundary"], testBoundaryArn)
	} else {
		requireKeyMissing(t, stack+" 的角色 "+roleID, properties, "PermissionsBoundary")
	}

	raw, found := contract.Lookup(view.Template.Resources[roleID].Properties, "PermissionsBoundary")
	if !found {
		t.Fatalf("%s：角色 %s 的 Properties 應該有 PermissionsBoundary (以條件決定要不要套用)", stack, roleID)
	}
	in, isFunction := contract.AsIntrinsic(raw)
	if !isFunction || in.Name != "Fn::If" || in.Args.Kind != yaml.SequenceNode || len(in.Args.Content) != 3 || in.Args.Content[0].Value != "UsePermissionsBoundary" {
		t.Errorf("%s：角色 %s 的 PermissionsBoundary (第 %d 行) 應該寫成 Fn::If，並引用條件 UsePermissionsBoundary", stack, roleID, raw.Line)
	}
}

// TestPackagerRoleDefinition 確認打包服務的執行角色：名稱是 <stack 名稱>-python-packager-role、路徑 /、只信任 Lambda、
// 只有一份內嵌政策而且沒有附加任何受管政策 (帳戶基礎 stack 不放行新的受管政策)；
// 測試環境三個角色 (照片函式、打包服務與任務服務) 都帶權限邊界 naver-test-boundary，正式環境三個都沒有；
// 三個角色的權限邊界都由 UsePermissionsBoundary 條件決定 (Fn::If，條件不成立時移除)。
func TestPackagerRoleDefinition(t *testing.T) {
	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)
			role := view.properties(t, packagerRoleID)
			// what 是失敗訊息裡指出受檢角色的名稱。
			const what = "打包服務角色"

			if stack == photoResourcesStackTest {
				requireFieldNames(t, what, role, "AssumeRolePolicyDocument", "Path", "PermissionsBoundary", "Policies", "RoleName")
			} else {
				requireFieldNames(t, what, role, "AssumeRolePolicyDocument", "Path", "Policies", "RoleName")
			}
			requireString(t, what+" 的 RoleName", role["RoleName"], derivedPackagerName+"-role")
			requireString(t, what+" 的 Path", role["Path"], "/")
			requireKeyMissing(t, what, role, "ManagedPolicyArns")
			requireLambdaTrustOnly(t, what, role["AssumeRolePolicyDocument"])

			// 只有一份內嵌政策。
			policies := mustList(t, stack+" 的"+what+"內嵌政策", role["Policies"], 1)
			policy := mustObject(t, stack+" 的"+what+"內嵌政策", policies[0])
			requireFieldNames(t, what+"的內嵌政策", policy, "PolicyDocument", "PolicyName")
			requireString(t, what+"的內嵌政策名稱", policy["PolicyName"], derivedPackagerName+"-policy")
			requireString(t, what+"的內嵌政策版本", mustDig(t, what, policy, "PolicyDocument", "Version"), "2012-10-17")

			// 權限邊界：測試環境三個角色都套用 naver-test-boundary，正式環境三個都不套用。
			for _, roleID := range []string{pythonRoleID, packagerRoleID, jobServiceRoleID} {
				requireRoleBoundary(t, view, stack, roleID)
			}
		})
	}
}

// spectra-scenario: infrastructure-environments / Grant bucket listing in production without a condition
//
// TestPackagerRoleInlinePolicy 確認打包服務角色的內嵌政策，每個 statement 逐一比對 (動作與資源都不多不少)：
// 只能寫入自己的日誌群組 (沒有 logs:CreateLogGroup)；packages/* 的 s3:GetObject 與 s3:PutObject
// (不列 s3:HeadObject：檢查 ZIP 是否存在的 HeadObject 由 s3:GetObject 授權)；
// 兩個環境都有整個儲存桶的 s3:ListBucket (statement S3BucketObjectCheck)，測試環境另有 packages/* 的 s3:AbortMultipartUpload；
// 只能呼叫自己 (statement LambdaSelfInvoke) 與同一個 stack 的任務服務函式 (statement LambdaJobServiceInvoke)，兩者都含 :*。
// S3 資源的 ARN 由匯入的 <環境>-PhotoBucketName 組成，沒有 s3:*，也沒有整個儲存桶所有物件的權限。
// 預期清單沒有 S3JobStorage：spec 要求打包服務沒有任何 jobs/* 權限，任務只經任務服務讀取 (逐動作的斷言見 TestPackagerRoleS3Access)。
func TestPackagerRoleInlinePolicy(t *testing.T) {
	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)
			bucketArn := bucketArnPrefix + importedBucketName(stack)

			want := []policyStatement{
				newStatement("WriteOwnLogs", []string{"logs:CreateLogStream", "logs:PutLogEvents"}, []string{logGroupArnPrefix + "/aws/lambda/" + derivedPackagerName + ":*"}),
				newStatement("S3PackageStorage", []string{"s3:GetObject", "s3:PutObject"}, []string{bucketArn + "/packages/*"}),
			}
			if stack == photoResourcesStackTest {
				want = append(want,
					newStatement("S3PackageUploadAbort", []string{"s3:AbortMultipartUpload"}, []string{bucketArn + "/packages/*"}),
				)
			}
			want = append(want,
				newStatement("S3BucketObjectCheck", []string{"s3:ListBucket"}, []string{bucketArn}),
				newStatement("LambdaSelfInvoke", []string{"lambda:InvokeFunction"}, []string{functionArnPrefix + derivedPackagerName, functionArnPrefix + derivedPackagerName + ":*"}),
				newStatement("LambdaJobServiceInvoke", []string{"lambda:InvokeFunction"}, []string{functionArnPrefix + derivedJobServiceName, functionArnPrefix + derivedJobServiceName + ":*"}),
			)

			requireEqual(t, stack+" 的打包服務角色的內嵌政策 statement", view.roleStatements(t, packagerRoleID), want)
		})
	}
}

// s3AccessByResource 把一組 statement 允許的 S3 動作，依動作作用的資源分成三組：
// jobs/* 底下的物件 (鍵 s3JobsKey)、packages/* 底下的物件 (鍵 s3PackagesKey) 與整個儲存桶 (鍵 s3BucketKey)。
// 每一組的動作排序並去除重複，沒有任何動作的組不會出現在結果裡；只看以 s3: 開頭的動作。
// 下列情況都回報錯誤：S3 動作與其他服務的動作混在同一個 statement、Effect 不是 Allow，
// 或資源不是上面三種 (例如整個儲存桶所有物件的 /*，或其他前綴)。
// stack 用來組出這個環境的儲存桶 ARN，what 說明這是哪個角色，只用在失敗訊息。
func s3AccessByResource(t *testing.T, what, stack string, statements []policyStatement) map[string][]string {
	t.Helper()
	bucketArn := bucketArnPrefix + importedBucketName(stack)
	byResource := make(map[string][]string)
	for _, statement := range statements {
		var s3Actions []string
		for _, action := range statement.Actions {
			if strings.HasPrefix(action, "s3:") {
				s3Actions = append(s3Actions, action)
			}
		}
		if len(s3Actions) == 0 {
			continue
		}
		if len(s3Actions) != len(statement.Actions) {
			t.Errorf("%s 的 statement %q 把 S3 動作與其他服務的動作混在一起：%q", what, statement.Sid, statement.Actions)
		}
		if statement.Effect != "Allow" {
			t.Errorf("%s 的 S3 statement %q 的 Effect 應為 Allow，實際是 %q", what, statement.Sid, statement.Effect)
		}
		for _, resource := range statement.Resources {
			var key string
			switch resource {
			case bucketArn + "/jobs/*":
				key = s3JobsKey
			case bucketArn + "/packages/*":
				key = s3PackagesKey
			case bucketArn:
				key = s3BucketKey
			default:
				t.Errorf("%s 的 S3 statement %q 指向不在允許範圍內的資源 %q：只能是 jobs/*、packages/* 或整個儲存桶 %q", what, statement.Sid, resource, bucketArn)
				continue
			}
			byResource[key] = append(byResource[key], s3Actions...)
		}
	}
	for key, actions := range byResource {
		byResource[key] = slices.Compact(slices.Sorted(slices.Values(actions)))
	}
	return byResource
}

// spectra-scenario: infrastructure-environments / Compare the S3 access of the two roles
// spectra-scenario: infrastructure-environments / Compare the S3 access of the two roles / S3 access per role
// spectra-scenario: infrastructure-environments / Compare the S3 access of the job service role
// spectra-scenario: infrastructure-environments / Compare the S3 access of the job service role / S3 access of the job service role
//
// TestPackagerRoleS3Access 以兩個環境的參數檔評估模板，逐項比對三個執行角色 (打包服務、照片函式與任務服務) 允許的 S3 動作 (spec 的兩張 S3 範例表，共六列)：
// 依資源分成 jobs/*、packages/* 與整個儲存桶三組，沒有任何其他資源，也沒有 s3:*。
// 打包服務：兩個環境的 packages/* 都是 GetObject 與 PutObject，沒有 HeadObject；
// 兩個環境都有整個儲存桶的 ListBucket (讓讀不到物件時 S3 回 NoSuchKey，而不是 AccessDenied)，測試環境另有 packages/* 的 AbortMultipartUpload。
// 照片函式：兩個環境都完全沒有任何 S3 動作 (spec 的 S3 表：jobs/*、packages/* 與整個儲存桶都是 none)，結果是空的，沒有任何一組；
// 照片函式不讀寫任何 S3 物件，任務一律經任務服務，所以連整個儲存桶的 ListBucket 也沒有，結果裡不能有 jobs/*、packages/* 或整個儲存桶這三組。
// 任務服務：兩個環境的 jobs/* 都是 GetObject 與 PutObject，完全沒有 packages/* 的權限，整個儲存桶只有 ListBucket。
//
// 打包服務的 jobs/* 在 spec 的 S3 表是 none (正式與測試兩列)：預期的分組裡沒有 jobs/* 這一組，
// 而且對打包服務角色 (roleID 是 packagerRoleID 的兩列) 另外明確斷言「結果裡沒有 jobs/* 這一組」，失敗訊息會直接指出打包服務不該碰 jobs/*。
// 只要打包服務角色的任何 S3 statement 有 jobs/* 的動作，這兩處斷言都會失敗；
// 資源是整個儲存桶所有物件 (/*) 或其他前綴時，s3AccessByResource 本身就會回報錯誤，所以不會用別的寫法繞過。
func TestPackagerRoleS3Access(t *testing.T) {
	wantAccess := []struct {
		// stack 是 photo-resources stack 的名稱。
		stack string
		// roleID 是要檢查的執行角色資源的邏輯名稱。
		roleID string
		// roleName 說明這是哪個環境的哪個角色，只用在失敗訊息。
		roleName string
		// want 是這個角色允許的 S3 動作，依資源分組 (排序，沒有任何動作的組不列)。
		want map[string][]string
	}{
		// 打包服務沒有任何 jobs/* 動作 (spec 的 S3 表：none)。
		{
			photoResourcesStackProd, packagerRoleID, "正式的打包服務角色",
			map[string][]string{
				s3PackagesKey: {"s3:GetObject", "s3:PutObject"},
				s3BucketKey:   {"s3:ListBucket"},
			},
		},
		// 照片函式沒有任何 S3 動作 (spec 的 S3 表：none)。
		{
			photoResourcesStackProd, pythonRoleID, "正式的照片函式角色",
			map[string][]string{},
		},
		// 打包服務沒有任何 jobs/* 動作 (spec 的 S3 表：none)。
		{
			photoResourcesStackTest, packagerRoleID, "測試的打包服務角色",
			map[string][]string{
				s3PackagesKey: {"s3:AbortMultipartUpload", "s3:GetObject", "s3:PutObject"},
				s3BucketKey:   {"s3:ListBucket"},
			},
		},
		// 照片函式沒有任何 S3 動作 (spec 的 S3 表：none)。
		{
			photoResourcesStackTest, pythonRoleID, "測試的照片函式角色",
			map[string][]string{},
		},
		{
			photoResourcesStackProd, jobServiceRoleID, "正式的任務服務角色",
			map[string][]string{
				s3JobsKey:   {"s3:GetObject", "s3:PutObject"},
				s3BucketKey: {"s3:ListBucket"},
			},
		},
		{
			photoResourcesStackTest, jobServiceRoleID, "測試的任務服務角色",
			map[string][]string{
				s3JobsKey:   {"s3:GetObject", "s3:PutObject"},
				s3BucketKey: {"s3:ListBucket"},
			},
		},
	}

	for _, want := range wantAccess {
		t.Run(want.stack+"-"+want.roleID, func(t *testing.T) {
			view := loadPhotoResources(t, want.stack, nil)
			got := s3AccessByResource(t, want.roleName, want.stack, view.roleStatements(t, want.roleID))
			requireEqual(t, want.roleName+" 允許的 S3 動作 (依資源分組)", got, want.want)
			// 打包服務角色：不能有任何 jobs/* 的動作 (任務只經任務服務讀取)，結果裡不能有 jobs/* 這一組。
			if want.roleID == packagerRoleID {
				if actions, hasJobs := got[s3JobsKey]; hasJobs {
					t.Errorf("%s 不應該有任何 jobs/* 的 S3 動作 (打包服務只經任務服務讀取任務)，實際有 %q", want.roleName, actions)
				}
			}
			// 照片函式角色：不能有任何 S3 動作 (照片函式不讀寫任何 S3 物件)，結果必須是空的。
			if want.roleID == pythonRoleID && len(got) != 0 {
				t.Errorf("%s 不應該有任何 S3 動作 (照片函式不讀寫任何 S3 物件，任務一律經任務服務)，實際有 %v", want.roleName, got)
			}
		})
	}
}

// invokeAccessBySid 把一組 statement 裡有 lambda: 開頭動作的 statement，整理成「Sid -> 允許呼叫的函式 ARN」：
// 動作不是剛好 lambda:InvokeFunction、Effect 不是 Allow、沒有 Sid，或 Sid 重複時都回報錯誤。what 說明這是哪個角色，只用在失敗訊息。
func invokeAccessBySid(t *testing.T, what string, statements []policyStatement) map[string][]string {
	t.Helper()
	bySid := make(map[string][]string)
	for _, statement := range statements {
		hasLambdaAction := false
		for _, action := range statement.Actions {
			if strings.HasPrefix(action, "lambda:") {
				hasLambdaAction = true
			}
		}
		if !hasLambdaAction {
			continue
		}
		if !slices.Equal(statement.Actions, []string{"lambda:InvokeFunction"}) {
			t.Errorf("%s 的 statement %q 的 Lambda 動作應該剛好是 lambda:InvokeFunction，實際是 %q", what, statement.Sid, statement.Actions)
		}
		if statement.Effect != "Allow" {
			t.Errorf("%s 的 statement %q 的 Effect 應為 Allow，實際是 %q", what, statement.Sid, statement.Effect)
		}
		if _, seen := bySid[statement.Sid]; seen || statement.Sid == "" {
			t.Errorf("%s 的呼叫權限 statement 的 Sid %q 是空的或重複了", what, statement.Sid)
		}
		bySid[statement.Sid] = statement.Resources
	}
	return bySid
}

// spectra-scenario: infrastructure-environments / Self-invoke through a qualified ARN
// spectra-scenario: infrastructure-environments / Refuse other invocations from the photo function
// spectra-scenario: infrastructure-environments / Call the job service from the photo function
// spectra-scenario: infrastructure-environments / Call the job service from the packaging service
// spectra-scenario: infrastructure-environments / Let the job service invoke only the extraction worker
//
// TestPackagerInvokePermissions 逐項比對三個執行角色可以呼叫的函式 (每一項都含不帶版本的 ARN 與帶版本或別名的 :* ARN)：
// 打包服務角色只能呼叫自己 (自呼叫，打包 worker 用) 與同一個 stack 的任務服務函式 (Sid 是 LambdaJobServiceInvoke)，不能呼叫照片函式或 Go 函式；
// 照片函式角色只能呼叫同一個 stack 的任務服務函式 (Sid 是 LambdaJobServiceInvoke)，不能呼叫自己、打包服務函式或其他函式 (例如 Go 函式)，完整的逐項檢查見 TestPhotoFunctionRoleAllowsOnlyJobServiceInvoke；
// 任務服務角色只能呼叫同一個 stack 的照片函式 (Sid 是 LambdaExtractionInvoke，更完整的檢查見 TestJobServiceRoleInvokesOnlyExtractionFunction)；
// 另外確認照片函式沒有 PACKAGER_FUNCTION_NAME (它不呼叫打包服務)，照片函式與打包服務函式的 JOB_SERVICE_FUNCTION_NAME 都是任務服務函式的 Ref，
// 而被呼叫的函式名稱就是政策允許呼叫的名稱。
func TestPackagerInvokePermissions(t *testing.T) {
	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)
			photoName := expectedFunctionName(stack)

			// 打包服務角色的資源是剛好四個 ARN：自己與任務服務各兩個，所以呼叫照片函式或 Go 函式都會被拒絕。
			requireEqual(t, stack+" 的打包服務角色可以呼叫的函式",
				invokeAccessBySid(t, stack+" 的打包服務角色", view.roleStatements(t, packagerRoleID)),
				map[string][]string{
					"LambdaSelfInvoke":       {functionArnPrefix + derivedPackagerName, functionArnPrefix + derivedPackagerName + ":*"},
					"LambdaJobServiceInvoke": {functionArnPrefix + derivedJobServiceName, functionArnPrefix + derivedJobServiceName + ":*"},
				})

			// 照片函式角色的資源是剛好兩個 ARN：任務服務的兩個，所以呼叫自己、打包服務或其他函式 (例如 Go 函式) 都會被拒絕。
			requireEqual(t, stack+" 的照片函式角色可以呼叫的函式",
				invokeAccessBySid(t, stack+" 的照片函式角色", view.roleStatements(t, pythonRoleID)),
				map[string][]string{
					"LambdaJobServiceInvoke": {functionArnPrefix + derivedJobServiceName, functionArnPrefix + derivedJobServiceName + ":*"},
				})

			// 任務服務角色只有一個呼叫函式的 statement (Sid 是 LambdaExtractionInvoke)：只能呼叫同一個 stack 的照片函式，兩個 ARN 都要有；不能呼叫打包服務或 Go 函式。
			requireEqual(t, stack+" 的任務服務角色可以呼叫的函式",
				invokeAccessBySid(t, stack+" 的任務服務角色", view.roleStatements(t, jobServiceRoleID)),
				map[string][]string{
					"LambdaExtractionInvoke": {functionArnPrefix + photoName, functionArnPrefix + photoName + ":*"},
				})

			// 照片函式不呼叫打包服務，所以沒有打包服務函式名稱的環境變數；打包服務函式的名稱由 stack 名稱衍生，只有它自己的角色能呼叫它 (自呼叫)。
			requireKeyMissing(t, stack+" 的照片函式的環境變數", functionVariables(t, view), packagerFunctionNameVariable)
			requireString(t, stack+" 的打包服務函式的名稱", view.properties(t, packagerFunctionID)["FunctionName"], derivedPackagerName)

			// 照片函式用環境變數取得任務服務的名稱 (Ref 任務服務函式)，這個名稱就是上面政策允許呼叫的名稱。
			requireString(t, stack+" 的照片函式的 "+jobServiceFunctionNameVariable, functionVariables(t, view)[jobServiceFunctionNameVariable], "${"+jobServiceFunctionID+"}")

			// 打包服務用環境變數取得任務服務的名稱 (Ref 任務服務函式)，這個名稱就是打包服務角色的政策允許呼叫的名稱。
			requireString(t, stack+" 的打包服務函式的 "+jobServiceFunctionNameVariable, functionVariablesFor(t, view, packagerFunctionID)[jobServiceFunctionNameVariable], "${"+jobServiceFunctionID+"}")
			requireString(t, stack+" 的任務服務函式的名稱", view.properties(t, jobServiceFunctionID)["FunctionName"], derivedJobServiceName)
		})
	}
}

// requireOnlyLogWriteActions 確認一組 statement 沒有寫入日誌 (logs:CreateLogStream 與 logs:PutLogEvents) 以外的日誌動作，
// 例如 logs:CreateLogGroup：日誌群組由模板建立，角色只需要寫入自己的日誌群組。what 說明這是哪個角色，只用在失敗訊息。
func requireOnlyLogWriteActions(t *testing.T, what string, statements []policyStatement) {
	t.Helper()
	for _, statement := range statements {
		for _, action := range statement.Actions {
			if strings.HasPrefix(action, "logs:") && action != "logs:CreateLogStream" && action != "logs:PutLogEvents" {
				t.Errorf("%s不應該有日誌動作 %s (statement %q)：日誌群組由模板建立，角色只需要寫入自己的日誌群組", what, action, statement.Sid)
			}
		}
	}
}

// spectra-scenario: infrastructure-environments / Limit the job service role to its own logs
//
// TestPackagerRoleWritesOnlyOwnLogGroup 確認三個執行角色寫日誌的範圍：
// 每個角色寫入日誌 (logs:CreateLogStream 與 logs:PutLogEvents) 的 statement 剛好一個，而且只有自己的日誌群組：
// 打包服務角色是 /aws/lambda/<打包服務函式名稱>，照片函式角色是 /aws/lambda/<照片函式名稱>，任務服務角色是 /aws/lambda/<任務服務函式名稱>；
// 打包服務角色與任務服務角色沒有其他任何日誌權限 (例如 logs:CreateLogGroup，日誌群組由模板建立)。
func TestPackagerRoleWritesOnlyOwnLogGroup(t *testing.T) {
	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)

			roles := []struct {
				// roleID 是要檢查的執行角色資源的邏輯名稱。
				roleID string
				// roleName 說明這是哪個角色，只用在失敗訊息。
				roleName string
				// functionName 是這個角色所屬函式的名稱 (化簡後)，日誌群組的名稱由它組成。
				functionName string
			}{
				{packagerRoleID, stack + " 的打包服務角色", derivedPackagerName},
				{pythonRoleID, stack + " 的照片函式角色", expectedFunctionName(stack)},
				{jobServiceRoleID, stack + " 的任務服務角色", derivedJobServiceName},
			}
			for _, role := range roles {
				statements := view.roleStatements(t, role.roleID)

				var writes []policyStatement
				for _, statement := range statements {
					if slices.Contains(statement.Actions, "logs:CreateLogStream") || slices.Contains(statement.Actions, "logs:PutLogEvents") {
						writes = append(writes, statement)
					}
				}
				if len(writes) != 1 {
					t.Errorf("%s：寫入日誌的 statement 應該剛好有 1 個，實際有 %d 個", role.roleName, len(writes))
					continue
				}
				if writes[0].Effect != "Allow" {
					t.Errorf("%s：寫入日誌的 statement 應為 Allow，實際是 %q", role.roleName, writes[0].Effect)
				}
				requireEqual(t, role.roleName+" 寫入日誌的動作", writes[0].Actions, []string{"logs:CreateLogStream", "logs:PutLogEvents"})
				requireEqual(t, role.roleName+" 可以寫入的日誌群組", writes[0].Resources, []string{logGroupArnPrefix + "/aws/lambda/" + role.functionName + ":*"})
			}

			// 打包服務角色與任務服務角色沒有寫入日誌以外的日誌權限。
			requireOnlyLogWriteActions(t, stack+" 的打包服務角色", view.roleStatements(t, packagerRoleID))
			requireOnlyLogWriteActions(t, stack+" 的任務服務角色", view.roleStatements(t, jobServiceRoleID))
		})
	}
}

// spectra-scenario: infrastructure-environments / Define the job service in the photo resources template
// spectra-scenario: infrastructure-environments / Define the job service in the photo resources template / Job service names per environment
//
// TestJobServiceDefinedInBothEnvironments 確認兩個環境的任務服務函式 (對應 spec 範例表「Job service names per environment」的兩列)：
// 函式名稱、執行角色名稱與日誌群組名稱都由 stack 名稱衍生 (test-photo-resources-python-jobs、test-photo-resources-python-jobs-role 與 /aws/lambda/test-photo-resources-python-jobs，正式環境同理)，
// 輸出 JobServiceFunctionArn 以 <環境>-JobServiceFunctionArn 匯出；
// 以 ImageConfig.Command 換成任務服務的入口 (照片函式沒有 ImageConfig)，
// 環境變數沒有 IMAGE_HOSTS 與 PACKAGER_FUNCTION_NAME，S3_BUCKET_NAME 匯入 <環境>-PhotoBucketName，函式的 LoggingConfig 指向自己的日誌群組。
// 三支函式的總數與共用映像由 TestPackagerServiceDefinedInBothEnvironments 檢查，函式的每個屬性由 TestJobServiceFunctionSettings 檢查。
func TestJobServiceDefinedInBothEnvironments(t *testing.T) {
	wantNames := []struct {
		// stack 是 photo-resources stack 的名稱，也是參數檔檔名。
		stack string
		// functionName 是任務服務函式的完整名稱 (把 ${AWS::StackName} 換成 stack 名稱之後)。
		functionName string
		// roleName 是任務服務執行角色的完整名稱 (把 ${AWS::StackName} 換成 stack 名稱之後)。
		roleName string
		// logGroupName 是任務服務日誌群組的完整名稱 (把 ${AWS::StackName} 換成 stack 名稱之後)。
		logGroupName string
		// exportName 是模板輸出任務服務函式 ARN 的 export 名稱。
		exportName string
	}{
		{photoResourcesStackTest, "test-photo-resources-python-jobs", "test-photo-resources-python-jobs-role", "/aws/lambda/test-photo-resources-python-jobs", "test-JobServiceFunctionArn"},
		{photoResourcesStackProd, "prod-photo-resources-python-jobs", "prod-photo-resources-python-jobs-role", "/aws/lambda/prod-photo-resources-python-jobs", "prod-JobServiceFunctionArn"},
	}

	for _, want := range wantNames {
		t.Run(want.stack, func(t *testing.T) {
			view := loadPhotoResources(t, want.stack, nil)
			jobService := view.properties(t, jobServiceFunctionID)
			what := want.stack + " 的任務服務函式"

			// 名稱由 stack 名稱衍生，把 stack 名稱代入之後就是範例表裡的名稱。
			requireString(t, what+" 的 FunctionName", jobService["FunctionName"], derivedJobServiceName)
			requireString(t, what+"代入 stack 名稱之後的名稱", strings.ReplaceAll(derivedJobServiceName, stackNamePlaceholder, want.stack), want.functionName)
			requireString(t, want.stack+" 的任務服務角色的 RoleName", view.properties(t, jobServiceRoleID)["RoleName"], derivedJobServiceName+"-role")
			requireString(t, want.stack+" 的任務服務角色代入 stack 名稱之後的名稱", strings.ReplaceAll(derivedJobServiceName+"-role", stackNamePlaceholder, want.stack), want.roleName)
			requireString(t, want.stack+" 的任務服務日誌群組的 LogGroupName", view.properties(t, jobServiceLogGroupID)["LogGroupName"], "/aws/lambda/"+derivedJobServiceName)
			requireString(t, want.stack+" 的任務服務日誌群組代入 stack 名稱之後的名稱", strings.ReplaceAll("/aws/lambda/"+derivedJobServiceName, stackNamePlaceholder, want.stack), want.logGroupName)
			requireString(t, what+" 的 LoggingConfig.LogGroup", mustDig(t, what, jobService, "LoggingConfig", "LogGroup"), "${"+jobServiceLogGroupID+"}")

			// 只有打包服務與任務服務換入口：任務服務以 ImageConfig.Command 指定自己的入口，照片函式沒有 ImageConfig。
			requireKeyMissing(t, want.stack+" 的照片函式", view.properties(t, pythonFunctionID), "ImageConfig")
			requireStrings(t, what+" 的 ImageConfig.Command", mustDig(t, what, jobService, "ImageConfig", "Command"), jobServiceImageCommand)

			// 環境變數：沒有圖片主機清單與打包服務的名稱，S3_BUCKET_NAME 匯入 <環境>-PhotoBucketName。
			variables := functionVariablesFor(t, view, jobServiceFunctionID)
			requireKeyMissing(t, what+"的環境變數", variables, "IMAGE_HOSTS")
			requireKeyMissing(t, what+"的環境變數", variables, packagerFunctionNameVariable)
			requireEqual(t, what+" 的 S3_BUCKET_NAME", variables["S3_BUCKET_NAME"], map[string]any{"Fn::ImportValue": importedBucketExport(want.stack)})

			// 打包服務函式的 JOB_SERVICE_FUNCTION_NAME 是任務服務函式的 Ref，也就是上面這個函式名稱。
			requireString(t, want.stack+" 的打包服務函式的 "+jobServiceFunctionNameVariable, functionVariablesFor(t, view, packagerFunctionID)[jobServiceFunctionNameVariable], "${"+jobServiceFunctionID+"}")

			// 輸出任務服務函式的 ARN，以 <環境>-JobServiceFunctionArn 匯出。
			requireFunctionArnExport(t, view, want.stack, jobServiceOutputName, jobServiceFunctionID, want.exportName)
		})
	}
}

// spectra-scenario: infrastructure-environments / Define the job service in the photo resources template
//
// TestJobServiceFunctionSettings 確認任務服務函式的每個屬性，且屬性不多也不少：
// 映像、x86_64、記憶體 1024 MB、逾時 10 秒、/tmp 512 MB、日誌格式 Text 並寫到自己的日誌群組、執行角色是自己的角色；
// 映像、架構、/tmp 與套件型態與照片函式相同，記憶體比打包服務的 2048 MB 小，逾時比打包服務的 120 秒短；
// 環境變數的鍵與值：S3_BUCKET_NAME 匯入 <環境>-PhotoBucketName，EXTRACTION_FUNCTION_NAME 是照片函式的名稱 (正式與測試各自的名稱見 extractionFunctionExampleNames)，
// DEBUG_MODE 的條件同照片函式 (正式有、測試沒有)，沒有 IMAGE_HOSTS、PACKAGER_FUNCTION_NAME 與 JOB_SERVICE_FUNCTION_NAME。
func TestJobServiceFunctionSettings(t *testing.T) {
	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)
			properties := view.properties(t, jobServiceFunctionID)
			photo := view.properties(t, pythonFunctionID)
			what := stack + " 的任務服務函式"

			requireFieldNames(t, what, properties, "Architectures", "Code", "Environment", "EphemeralStorage", "FunctionName", "ImageConfig", "LoggingConfig", "MemorySize", "PackageType", "Role", "Timeout")
			requireString(t, what+" 的 PackageType", properties["PackageType"], "Image")
			requireStrings(t, what+" 的 Architectures", properties["Architectures"], "x86_64")
			requireString(t, what+" 的 Code.ImageUri", mustDig(t, what, properties, "Code", "ImageUri"), "${PythonImageUri}")
			requireFieldNames(t, what+" 的 ImageConfig", mustObject(t, what+" 的 ImageConfig", properties["ImageConfig"]), "Command")
			requireStrings(t, what+" 的 ImageConfig.Command", mustDig(t, what, properties, "ImageConfig", "Command"), jobServiceImageCommand)
			requireString(t, what+" 的 MemorySize", properties["MemorySize"], "1024")
			requireString(t, what+" 的 Timeout", properties["Timeout"], "10")
			requireString(t, what+" 的 EphemeralStorage.Size", mustDig(t, what, properties, "EphemeralStorage", "Size"), "512")
			requireString(t, what+" 的 LoggingConfig.LogFormat", mustDig(t, what, properties, "LoggingConfig", "LogFormat"), "Text")
			requireString(t, what+" 的 LoggingConfig.LogGroup", mustDig(t, what, properties, "LoggingConfig", "LogGroup"), "${"+jobServiceLogGroupID+"}")
			requireString(t, what+" 的 Role", properties["Role"], "${"+jobServiceRoleID+".Arn}")

			// 映像、架構、/tmp 與套件型態的設定與照片函式相同。
			for _, key := range []string{"Architectures", "Code", "EphemeralStorage", "PackageType"} {
				requireEqual(t, what+" 的 "+key+" (應與照片函式相同)", properties[key], photo[key])
			}

			// 任務服務不處理圖片，記憶體比打包服務小；逾時也比打包服務短 (設計的 10 秒比呼叫端 25 秒的讀取逾時更短)。
			packager := view.properties(t, packagerFunctionID)
			if properties["MemorySize"] == packager["MemorySize"] || properties["Timeout"] == packager["Timeout"] {
				t.Errorf("%s 的記憶體 (%v) 與逾時 (%v) 應該都和打包服務函式 (%v 與 %v) 不同：任務服務不處理圖片，用比較小的記憶體與較短的逾時", what, properties["MemorySize"], properties["Timeout"], packager["MemorySize"], packager["Timeout"])
			}

			variables := functionVariablesFor(t, view, jobServiceFunctionID)
			requireEqual(t, what+" 的 S3_BUCKET_NAME", variables["S3_BUCKET_NAME"], map[string]any{"Fn::ImportValue": importedBucketExport(stack)})
			// EXTRACTION_FUNCTION_NAME 的值是照片函式的名稱 (化簡後仍有 ${AWS::StackName} 佔位符)；代入 stack 名稱後就是範例表裡的名稱。
			requireString(t, what+" 的 "+extractionFunctionNameVariable, variables[extractionFunctionNameVariable], expectedFunctionName(stack))
			requireString(t, what+" 的 "+extractionFunctionNameVariable+" (代入 stack 名稱之後)", strings.ReplaceAll(expectedFunctionName(stack), stackNamePlaceholder, stack), extractionFunctionExampleNames[stack])
			if stack == photoResourcesStackProd {
				requireFieldNames(t, what+" 的環境變數", variables, "DEBUG_MODE", extractionFunctionNameVariable, "S3_BUCKET_NAME")
				requireString(t, what+" 的 DEBUG_MODE", variables["DEBUG_MODE"], "true")
			} else {
				requireFieldNames(t, what+" 的環境變數", variables, extractionFunctionNameVariable, "S3_BUCKET_NAME")
			}

			// DEBUG_MODE 的條件與照片函式相同：寫成 Fn::If 並引用 HasDebugMode。
			debugMode, found := contract.Lookup(view.Template.Resources[jobServiceFunctionID].Properties, "Environment", "Variables", "DEBUG_MODE")
			if !found {
				t.Fatalf("%s：環境變數裡找不到 DEBUG_MODE 的寫法", what)
			}
			in, isFunction := contract.AsIntrinsic(debugMode)
			if !isFunction || in.Name != "Fn::If" || in.Args.Kind != yaml.SequenceNode || len(in.Args.Content) != 3 || in.Args.Content[0].Value != "HasDebugMode" {
				t.Errorf("%s的 DEBUG_MODE (第 %d 行) 應該寫成 Fn::If，並引用條件 HasDebugMode (與照片函式相同)", what, debugMode.Line)
			}
		})
	}
}

// spectra-scenario: infrastructure-environments / Define the job service in the photo resources template
// spectra-scenario: infrastructure-environments / Call the job service from the photo function
//
// TestJobServiceFunctionNameOnlyOnPackagerAndPhotoFunction 確認環境變數 JOB_SERVICE_FUNCTION_NAME 只出現在打包服務函式與照片函式 (spec 的「no other function SHALL receive that variable」，照片函式例外，因為它要呼叫任務服務)：
// 打包服務函式與照片函式的值都是任務服務函式的 Ref (也就是同一個 stack 的任務服務函式名稱)；
// 任務服務函式自己的環境變數沒有這個鍵；整份模板除了打包服務函式與照片函式之外，任何資源的任何地方都不出現這個變數名稱。
func TestJobServiceFunctionNameOnlyOnPackagerAndPhotoFunction(t *testing.T) {
	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)

			requireString(t, stack+" 的打包服務函式的 "+jobServiceFunctionNameVariable, functionVariablesFor(t, view, packagerFunctionID)[jobServiceFunctionNameVariable], "${"+jobServiceFunctionID+"}")
			requireString(t, stack+" 的照片函式的 "+jobServiceFunctionNameVariable, functionVariablesFor(t, view, pythonFunctionID)[jobServiceFunctionNameVariable], "${"+jobServiceFunctionID+"}")
			requireKeyMissing(t, stack+" 的任務服務函式的環境變數", functionVariablesFor(t, view, jobServiceFunctionID), jobServiceFunctionNameVariable)

			for _, logicalID := range slices.Sorted(maps.Keys(view.Template.Resources)) {
				if logicalID == packagerFunctionID || logicalID == pythonFunctionID {
					continue
				}
				if slices.Contains(contract.CollectStrings(view.Template.Resources[logicalID].Node), jobServiceFunctionNameVariable) {
					t.Errorf("%s：資源 %s 含有 %s：這個環境變數只有打包服務函式 %s 與照片函式 %s 可以有", stack, logicalID, jobServiceFunctionNameVariable, packagerFunctionID, pythonFunctionID)
				}
			}
		})
	}
}

// spectra-scenario: infrastructure-environments / Define the job service in the photo resources template
//
// TestJobServiceLogGroup 確認任務服務的日誌群組：群組名稱是 /aws/lambda/<任務服務函式名稱>，保留天數與照片函式的日誌群組相同
// (正式 7 天，測試 14 天)，屬性不多也不少，而且函式的 LoggingConfig 指向它 (先建日誌群組，Lambda 才不會自己建一個沒有保留天數的)。
func TestJobServiceLogGroup(t *testing.T) {
	wantRetention := map[string]string{
		photoResourcesStackTest: "14",
		photoResourcesStackProd: "7",
	}
	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)
			logGroup := view.properties(t, jobServiceLogGroupID)
			// what 是失敗訊息裡指出受檢日誌群組的名稱。
			const what = "任務服務日誌群組"

			requireFieldNames(t, what, logGroup, "LogGroupName", "RetentionInDays")
			requireString(t, what+" 的 LogGroupName", logGroup["LogGroupName"], "/aws/lambda/"+derivedJobServiceName)
			requireString(t, what+" 的 RetentionInDays", logGroup["RetentionInDays"], wantRetention[stack])
			requireEqual(t, what+" 的 RetentionInDays (應與照片函式的日誌群組相同)", logGroup["RetentionInDays"], view.properties(t, pythonLogGroupID)["RetentionInDays"])

			// 日誌群組的名稱與任務服務函式的名稱一致，函式的 LoggingConfig 指向它。
			requireString(t, what+" 對應的函式名稱", view.properties(t, jobServiceFunctionID)["FunctionName"], derivedJobServiceName)
			requireString(t, what+" 對應的函式的 LoggingConfig.LogGroup", mustDig(t, stack, view.properties(t, jobServiceFunctionID), "LoggingConfig", "LogGroup"), "${"+jobServiceLogGroupID+"}")
		})
	}
}

// spectra-scenario: infrastructure-environments / Limit the job service role to its own logs
//
// TestJobServiceRoleDefinition 確認任務服務的執行角色：名稱是 <stack 名稱>-python-jobs-role、路徑 /、只信任 Lambda、
// 只有一份內嵌政策而且沒有附加任何受管政策 (帳戶基礎 stack 不放行新的受管政策)；
// 只有測試環境帶權限邊界 naver-test-boundary，正式環境沒有；權限邊界由 UsePermissionsBoundary 條件決定 (Fn::If，條件不成立時移除)。
func TestJobServiceRoleDefinition(t *testing.T) {
	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)
			role := view.properties(t, jobServiceRoleID)
			// what 是失敗訊息裡指出受檢角色的名稱。
			const what = "任務服務角色"

			if stack == photoResourcesStackTest {
				requireFieldNames(t, what, role, "AssumeRolePolicyDocument", "Path", "PermissionsBoundary", "Policies", "RoleName")
			} else {
				requireFieldNames(t, what, role, "AssumeRolePolicyDocument", "Path", "Policies", "RoleName")
			}
			requireString(t, what+" 的 RoleName", role["RoleName"], derivedJobServiceName+"-role")
			requireString(t, what+" 的 Path", role["Path"], "/")
			requireKeyMissing(t, what, role, "ManagedPolicyArns")
			requireLambdaTrustOnly(t, what, role["AssumeRolePolicyDocument"])

			// 只有一份內嵌政策。
			policies := mustList(t, stack+" 的"+what+"內嵌政策", role["Policies"], 1)
			policy := mustObject(t, stack+" 的"+what+"內嵌政策", policies[0])
			requireFieldNames(t, what+"的內嵌政策", policy, "PolicyDocument", "PolicyName")
			requireString(t, what+"的內嵌政策名稱", policy["PolicyName"], derivedJobServiceName+"-policy")
			requireString(t, what+"的內嵌政策版本", mustDig(t, what, policy, "PolicyDocument", "Version"), "2012-10-17")

			// 權限邊界：只有測試環境套用 naver-test-boundary，由 UsePermissionsBoundary 條件決定。
			requireRoleBoundary(t, view, stack, jobServiceRoleID)
		})
	}
}

// spectra-scenario: infrastructure-environments / Limit the job service role to its own logs
// spectra-scenario: infrastructure-environments / Compare the S3 access of the job service role
// spectra-scenario: infrastructure-environments / Let the job service invoke only the extraction worker
//
// TestJobServiceRoleInlinePolicy 確認任務服務角色的內嵌政策，每個 statement 逐一比對 (動作與資源都不多不少)，剛好四個：
// 只能寫入自己的日誌群組 (沒有 logs:CreateLogGroup)；jobs/* 的 s3:GetObject 與 s3:PutObject；整個儲存桶的 s3:ListBucket (statement S3BucketObjectCheck，沒有任何 Condition)；
// 只能呼叫同一個 stack 的照片函式 (statement LambdaExtractionInvoke，資源是照片函式的兩個 ARN，詳見 TestJobServiceRoleInvokesOnlyExtractionFunction)。
// 沒有 packages/* 的任何權限，唯一的 lambda: 動作就是 LambdaExtractionInvoke。S3 資源的 ARN 由匯入的 <環境>-PhotoBucketName 組成。
func TestJobServiceRoleInlinePolicy(t *testing.T) {
	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)
			bucketArn := bucketArnPrefix + importedBucketName(stack)

			want := []policyStatement{
				newStatement("WriteOwnLogs", []string{"logs:CreateLogStream", "logs:PutLogEvents"}, []string{logGroupArnPrefix + "/aws/lambda/" + derivedJobServiceName + ":*"}),
				newStatement("S3JobStorage", []string{"s3:GetObject", "s3:PutObject"}, []string{bucketArn + "/jobs/*"}),
				newStatement("S3BucketObjectCheck", []string{"s3:ListBucket"}, []string{bucketArn}),
				newStatement("LambdaExtractionInvoke", []string{"lambda:InvokeFunction"}, []string{functionArnPrefix + expectedFunctionName(stack), functionArnPrefix + expectedFunctionName(stack) + ":*"}),
			}

			requireEqual(t, stack+" 的任務服務角色的內嵌政策 statement", view.roleStatements(t, jobServiceRoleID), want)
		})
	}
}

// requireNoReferenceToPhotoFunction 確認 node 底下沒有用 Ref 或 Fn::GetAtt 指向照片函式資源，也沒有 Fn::Sub 的變數 ${PythonFunction} 或 ${PythonFunction.…} 指向它；
// 有的話每一處都回報錯誤，並列出行號。任務服務的名稱與 ARN 只靠照片函式的名稱組成，照片函式之後就能以 Ref 取得任務服務，兩支函式不會互相依賴。
// what 說明這是哪個資源或屬性，只用在失敗訊息。
func requireNoReferenceToPhotoFunction(t *testing.T, what string, node *yaml.Node) {
	t.Helper()
	var walk func(current *yaml.Node)
	walk = func(current *yaml.Node) {
		if current == nil {
			return
		}
		if in, isFunction := contract.AsIntrinsic(current); isFunction {
			if in.Name == "Ref" && in.Args.Kind == yaml.ScalarNode && in.Args.Value == pythonFunctionID {
				t.Errorf("%s 第 %d 行用 Ref 指向照片函式 %s：任務服務要用函式名稱組出 ARN，不能引用照片函式的資源", what, current.Line, pythonFunctionID)
			}
			if in.Name == "Fn::GetAtt" {
				if resource, _, err := contract.GetAttParts(in); err == nil && resource == pythonFunctionID {
					t.Errorf("%s 第 %d 行用 Fn::GetAtt 指向照片函式 %s：任務服務要用函式名稱組出 ARN，不能引用照片函式的資源", what, current.Line, pythonFunctionID)
				}
			}
		}
		for _, child := range current.Content {
			walk(child)
		}
	}
	walk(node)
	for _, text := range contract.CollectStrings(node) {
		if strings.Contains(text, "${"+pythonFunctionID+"}") || strings.Contains(text, "${"+pythonFunctionID+".") {
			t.Errorf("%s 的文字 %q 用 Fn::Sub 的變數指向照片函式 %s：任務服務要用函式名稱組出 ARN", what, text, pythonFunctionID)
		}
	}
}

// spectra-scenario: infrastructure-environments / Let the job service invoke only the extraction worker
// spectra-scenario: infrastructure-environments / Let the job service invoke only the extraction worker / Photo function named for the job service
// spectra-scenario: infrastructure-environments / Refuse other invocations from the job service
//
// TestJobServiceRoleInvokesOnlyExtractionFunction 確認任務服務角色只能呼叫同一個 stack 的照片函式 (擷取 worker，程式以非同步方式派送)，兩個參數檔都檢查：
// 角色裡能呼叫 Lambda 的 statement (動作含 lambda: 或是 *) 剛好一個，就是 LambdaExtractionInvoke：動作剛好是 lambda:InvokeFunction、Effect 是 Allow、沒有 Condition，
// 資源剛好是照片函式名稱的兩個 ARN (不帶版本，以及加上 :* 的形式)；名稱代入 stack 名稱後就是範例表的名稱 (測試 test-photo-resources-python-photo-parser，正式 naver-blog-image-downloader)。
// 其他 statement 不能指向 Lambda 函式的 ARN，所以打包服務與 Go 函式都不在允許的範圍內 (Refuse other invocations from the job service)。
// 角色與 EXTRACTION_FUNCTION_NAME 都不能用 Ref 或 Fn::GetAtt 指向照片函式資源，見 requireNoReferenceToPhotoFunction。
func TestJobServiceRoleInvokesOnlyExtractionFunction(t *testing.T) {
	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)
			what := stack + " 的任務服務角色"
			name := expectedFunctionName(stack)

			var invokeStatements []policyStatement
			for _, statement := range view.roleStatements(t, jobServiceRoleID) {
				if statement.Sid != "LambdaExtractionInvoke" {
					for _, resource := range statement.Resources {
						if strings.Contains(resource, ":lambda:") {
							t.Errorf("%s：statement %q 的資源 %s 指向 Lambda 函式：任務服務只能呼叫照片函式 (LambdaExtractionInvoke)", what, statement.Sid, resource)
						}
					}
				}
				for _, action := range statement.Actions {
					if strings.HasPrefix(action, "lambda:") || action == "*" {
						invokeStatements = append(invokeStatements, statement)
						break
					}
				}
			}
			if len(invokeStatements) != 1 {
				t.Fatalf("%s：能呼叫 Lambda 的 statement 應該剛好有 1 個 (LambdaExtractionInvoke)，實際有 %d 個", what, len(invokeStatements))
			}
			requireEqual(t, what+" 的呼叫權限", invokeStatements[0], newStatement("LambdaExtractionInvoke", []string{"lambda:InvokeFunction"}, []string{functionArnPrefix + name, functionArnPrefix + name + ":*"}))
			requireString(t, what+" 的照片函式名稱 (代入 stack 名稱之後)", strings.ReplaceAll(name, stackNamePlaceholder, stack), extractionFunctionExampleNames[stack])

			// 角色與環境變數 EXTRACTION_FUNCTION_NAME 都不能引用照片函式的資源。
			requireNoReferenceToPhotoFunction(t, what, view.Template.Resources[jobServiceRoleID].Node)
			variable, found := contract.Lookup(view.Template.Resources[jobServiceFunctionID].Properties, "Environment", "Variables", extractionFunctionNameVariable)
			if !found {
				t.Fatalf("%s：任務服務函式的環境變數裡找不到 %s", stack, extractionFunctionNameVariable)
			}
			requireNoReferenceToPhotoFunction(t, stack+" 的任務服務函式的 "+extractionFunctionNameVariable, variable)
		})
	}
}
