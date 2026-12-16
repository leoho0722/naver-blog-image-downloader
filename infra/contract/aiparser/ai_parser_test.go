package aiparser

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
	"gopkg.in/yaml.v3"
)

// 這個檔案檢查 AI 解析器模板 (infra/ai-parser.yaml) 的結構：資源、參數、條件、角色權限、刪除政策與 stack 之間的介面。
// 模板裡有 Go 程式常數的對應值 (路由路徑、模型名稱規則、環境變數名稱、圖片主機清單)，
// 那些比對放在 apps/backend-go/infra_contract_test.go，這裡不重複。
// 檢查都只讀檔案、不連線 AWS；兩個環境的預期，各自以參數檔為準：
// 測試環境用 test-ai-parser.json，正式環境用 prod-ai-parser.json (兩個檔都只有 Environment 一個公開參數)。
// 儲存桶名稱不是參數：模板以 Fn::ImportValue 匯入照片儲存模板 (infra/platform/photo-storage.yaml) 匯出的 <環境>-PhotoBucketName，
// 所以兩個參數檔都沒有儲存桶名稱，測試環境產生的儲存桶名稱也不會出現在 repo。
// 任務服務函式的 ARN 也不是參數：Go 經任務服務存取任務，模板以 Fn::ImportValue 匯入照片服務資源模板 (infra/photo-resources.yaml)
// 匯出的 <環境>-JobServiceFunctionArn，用在函式的環境變數與角色的呼叫權限。Go 1.0.7 起已不讀寫 S3，
// 儲存桶名稱的匯入與角色的 S3 權限只為部署當下仍在執行的舊程式暫時保留，第二個 PR 移除 (屆時這個檔案的儲存桶檢查改成斷言沒有 S3)。

const (
	// aiParserStack 是測試環境 AI 解析器 stack 的名稱，也是它的參數檔檔名 (不含副檔名)。
	aiParserStack = "test-ai-parser"
	// prodAIParserStack 是正式環境 AI 解析器 stack 的名稱，也是它的參數檔檔名 (不含副檔名)。
	prodAIParserStack = "prod-ai-parser"
	// apiGatewayTemplate 是 API Gateway 模板 (匯入 Go 函式 ARN) 以 repo 根目錄起算的路徑。
	apiGatewayTemplate = "infra/platform/api-gateway.yaml"
	// photoResourcesTemplate 是照片服務資源模板 (匯出任務服務函式 ARN) 以 repo 根目錄起算的路徑。
	photoResourcesTemplate = "infra/photo-resources.yaml"
)

const (
	// goLogGroupID 是 Go 函式日誌群組資源的邏輯名稱。
	goLogGroupID = "GoLogGroup"
	// goRoleID 是 Go 函式執行角色資源的邏輯名稱。
	goRoleID = "GoRole"
	// goFunctionID 是 Go Lambda 函式資源的邏輯名稱。
	goFunctionID = "GoFunction"
	// goRolePolicyName 是 Go 執行角色內嵌政策的名稱。
	goRolePolicyName = "GoPhotoParserPolicy"
	// secretParameterID 是存放 Anthropic secret ARN 的受保護參數名稱。
	secretParameterID = "AnthropicSecretArn"
	// removedBucketParameter 是曾經用來傳入照片儲存桶名稱的參數名稱：現在儲存桶名稱一律匯入 <環境>-PhotoBucketName，
	// 模板不能再宣告這個參數，兩個參數檔也不能再給它。
	removedBucketParameter = "PhotoBucketName"
)

const (
	// goDerivedName 是 Go 函式名稱化簡後的樣子：${AWS::StackName} 仍是佔位符 (部署時才會換成 stack 名稱)。
	goDerivedName = "${AWS::StackName}-go-photo-parser"
	// goRoleDerivedName 是 Go 執行角色名稱化簡後的樣子。
	goRoleDerivedName = goDerivedName + "-role"
	// functionArnPrefix 是 Lambda 函式 ARN 在函式名稱之前的部分，帳號、區域與分區都用佔位符。
	functionArnPrefix = "arn:${AWS::Partition}:lambda:${AWS::Region}:${AWS::AccountId}:function:"
	// logGroupArnPrefix 是日誌群組 ARN 在群組名稱之前的部分，帳號、區域與分區都用佔位符。
	logGroupArnPrefix = "arn:${AWS::Partition}:logs:${AWS::Region}:${AWS::AccountId}:log-group:"
	// boundaryArn 是測試角色的權限邊界政策 ARN，以 AWS::Partition 與 AWS::AccountId 組成。
	boundaryArn = "arn:${AWS::Partition}:iam::${AWS::AccountId}:policy/naver-test-boundary"
	// secretArnPlaceholder 是 Anthropic secret ARN 參數 (沒有值) 化簡後的樣子。
	secretArnPlaceholder = "${AnthropicSecretArn}"
	// bucketExportName 是匯入儲存桶名稱時，export 名稱在模板裡的寫法 (Fn::Sub 的樣板字串)。
	bucketExportName = "${Environment}-PhotoBucketName"
	// prodPhotoBucketName 是正式的照片儲存桶名稱：它寫在正式照片儲存 stack 的參數檔，不寫在這份模板與它的參數檔；
	// 正式 Go 函式匯入的就是這個儲存桶，與 Python 使用同一個。
	prodPhotoBucketName = "naver-blog-download-jobs"
	// prodPhotoStorageStack 是正式環境照片儲存 stack 的名稱，也是它的參數檔檔名 (不含副檔名)。
	prodPhotoStorageStack = "prod-photo-storage"
	// photoBucketID 是照片儲存模板裡 S3 儲存桶資源的邏輯名稱：這份模板沒有儲存桶，只在對照儲存桶名稱時讀照片儲存模板的這個資源。
	photoBucketID = "PhotoBucket"
	// goFunctionExportName 是 Go 函式 ARN 的 export 名稱在模板裡的寫法 (Fn::Sub 的樣板字串)。
	goFunctionExportName = "${Environment}-GoFunctionArn"
	// jobServiceExportName 是任務服務函式 ARN 的 export 名稱在模板裡的寫法 (Fn::Sub 的樣板字串)：照片服務資源模板匯出它，這份模板匯入它。
	jobServiceExportName = "${Environment}-JobServiceFunctionArn"
	// jobServiceOutputName 是照片服務資源模板裡輸出任務服務函式 ARN 的輸出名稱。
	jobServiceOutputName = "JobServiceFunctionArn"
	// jobServiceFunctionEnvironmentVariable 是 Go 函式放任務服務函式 ARN 的環境變數名稱，與 Go 程式讀取的名稱相同 (比對在 apps/backend-go/infra_contract_test.go)。
	jobServiceFunctionEnvironmentVariable = "JOB_SERVICE_FUNCTION_NAME"
	// jobServiceRoleSid 是 Go 執行角色內嵌政策裡，授權呼叫任務服務函式的 statement 的識別名稱。
	jobServiceRoleSid = "InvokeJobService"
)

// aiParserEnvironments 是 AI 解析器模板接受的兩個環境，多數檢查要對兩個環境各跑一次。
var aiParserEnvironments = []string{"test", "prod"}

// resourceTypeRule 是「某個邏輯名稱的資源應該是什麼類型」的預期。
type resourceTypeRule struct {
	// LogicalID 是資源的邏輯名稱。
	LogicalID string
	// ResourceType 是資源預期的 CloudFormation 類型。
	ResourceType string
}

// aiParserResources 是 AI 解析器模板在每個環境都會建立的資源，不多也不少；它們都是持有資料或對外識別的資源。
var aiParserResources = []resourceTypeRule{
	{goLogGroupID, "AWS::Logs::LogGroup"},
	{goRoleID, "AWS::IAM::Role"},
	{goFunctionID, "AWS::Lambda::Function"},
}

// loadAIParser 載入 AI 解析器模板，套上 environment (test 或 prod) 的參數檔 (<environment>-ai-parser.json)，
// 得到「這個環境實際的樣子」。兩個環境都用自己真實的參數檔，不再把測試參數檔的 Environment 換掉來模擬。
func loadAIParser(t *testing.T, environment string) *environmentView {
	t.Helper()
	view := loadEnvironmentView(t, AIParserTemplate, environment+"-ai-parser", nil)
	view.Name = "ai-parser (Environment=" + environment + ")"
	return view
}

// loadTemplate 載入 repo 裡的一份模板 (路徑以 repo 根目錄起算)，讀不到或解析失敗時讓測試立刻失敗。
func loadTemplate(t *testing.T, relativePath string) *contract.Template {
	t.Helper()
	path, err := contract.RepoPath(relativePath)
	if err != nil {
		t.Fatalf("找不到模板 %s 的位置：%v", relativePath, err)
	}
	tpl, err := contract.LoadTemplate(path)
	if err != nil {
		t.Fatalf("載入模板 %s 失敗：%v", relativePath, err)
	}
	return tpl
}

// environmentVariables 回傳 Go 函式的環境變數 (化簡後)。
func environmentVariables(t *testing.T, view *environmentView) map[string]any {
	t.Helper()
	variables := mustDig(t, view.Name+" 的 Go 函式", view.properties(t, goFunctionID), "Environment", "Variables")
	return mustObject(t, view.Name+" 的環境變數", variables)
}

// rawEnvironmentVariable 回傳 Go 函式某個環境變數在模板裡的原始節點 (沒有化簡)，用來確認它是字面值還是內建函式。
func rawEnvironmentVariable(t *testing.T, view *environmentView, name string) *yaml.Node {
	t.Helper()
	node, found := contract.Lookup(view.Template.Resources[goFunctionID].Properties, "Environment", "Variables", name)
	if !found {
		t.Fatalf("%s：Go 函式的環境變數裡找不到 %s", view.Name, name)
	}
	return node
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

// requireExportSub 確認輸出的 export 名稱寫成 Fn::Sub 搭配 want 這個樣板字串 (例如 ${Environment}-GoFunctionArn)，
// 而不是寫死環境名稱；what 說明這是哪一個輸出，只用在失敗訊息。
func requireExportSub(t *testing.T, what string, exportName *yaml.Node, want string) {
	t.Helper()
	if exportName == nil {
		t.Errorf("%s 沒有 export", what)
		return
	}
	in, isFunction := contract.AsIntrinsic(exportName)
	if !isFunction || in.Name != "Fn::Sub" || in.Args.Kind != yaml.ScalarNode || in.Args.Value != want {
		t.Errorf("%s 的 export 名稱 (第 %d 行) 應該寫成 !Sub %q", what, exportName.Line, want)
	}
}

// expectedRoleStatements 回傳某個環境的 Go 執行角色內嵌政策應有的 statement，依模板的順序排列：
// 日誌只寫自己的群組、自呼叫含 :* 形式、只呼叫匯入的任務服務函式 (不帶版本與別名)、
// 儲存桶只碰 jobs/ 與列舉 (Go 1.0.7 起不使用，只為部署當下仍在執行的舊程式保留，第二個 PR 移除)、只讀傳入的那一個 secret。
// 任務服務函式的 ARN 來自 <環境>-JobServiceFunctionArn 的匯入，儲存桶名稱來自 <環境>-PhotoBucketName 的匯入。
func expectedRoleStatements(environment string) []policyStatement {
	bucketArn := "arn:${AWS::Partition}:s3:::" + importPlaceholderOpen + environment + "-PhotoBucketName}"
	jobServiceArn := importPlaceholderOpen + environment + "-" + jobServiceOutputName + "}"
	return []policyStatement{
		newStatement("WriteOwnLogs", []string{"logs:CreateLogStream", "logs:PutLogEvents"}, []string{logGroupArnPrefix + "/aws/lambda/" + goDerivedName + ":*"}),
		newStatement("InvokeOwnFunction", []string{"lambda:InvokeFunction"}, []string{functionArnPrefix + goDerivedName, functionArnPrefix + goDerivedName + ":*"}),
		newStatement(jobServiceRoleSid, []string{"lambda:InvokeFunction"}, []string{jobServiceArn}),
		newStatement("ReadAndWriteJobObjects", []string{"s3:GetObject", "s3:PutObject"}, []string{bucketArn + "/jobs/*"}),
		newStatement("CheckJobObjectExistence", []string{"s3:ListBucket"}, []string{bucketArn}),
		newStatement("ReadAnthropicSecret", []string{"secretsmanager:GetSecretValue"}, []string{secretArnPlaceholder}),
	}
}

// substituteStackName 把名稱裡的 ${AWS::StackName} 換成測試 stack 的實際名稱，用來確認部署後實際得到的名稱。
func substituteStackName(name string) string {
	return strings.ReplaceAll(name, "${AWS::StackName}", aiParserStack)
}

// TestAIParserResourceSet 確認兩個環境都建立同一組資源：日誌群組、執行角色與 Go 函式，不多也不少，
// 而且資源都不帶條件 (模板只放 Go 的運算資源，部署這份模板就是要建立它們)。
func TestAIParserResourceSet(t *testing.T) {
	for _, environment := range aiParserEnvironments {
		t.Run(environment, func(t *testing.T) {
			view := loadAIParser(t, environment)
			wantIDs := make([]string, 0, len(aiParserResources))
			for _, rule := range aiParserResources {
				wantIDs = append(wantIDs, rule.LogicalID)
				resource, found := view.Active[rule.LogicalID]
				if !found {
					t.Errorf("%s：應該建立資源 %s，實際沒有", view.Name, rule.LogicalID)
					continue
				}
				if resource.Type != rule.ResourceType {
					t.Errorf("%s：資源 %s 的類型應為 %s，實際是 %s", view.Name, rule.LogicalID, rule.ResourceType, resource.Type)
				}
				if resource.Condition != "" {
					t.Errorf("%s：資源 %s 不應該帶條件，實際是 %q", view.Name, rule.LogicalID, resource.Condition)
				}
			}
			wantSorted := slices.Sorted(slices.Values(wantIDs))
			requireEqual(t, view.Name+" 實際建立的資源", slices.Sorted(maps.Keys(view.Active)), wantSorted)
			requireEqual(t, view.Name+" 模板裡的資源", slices.Sorted(maps.Keys(view.Template.Resources)), wantSorted)
		})
	}
}

// TestAIParserParametersDeclared 確認模板的參數只有三個：Environment 只接受 test 與 prod、Go 映像與 secret ARN 都沒有預設值
// (每次建立都要明確給)、secret ARN 是受保護的值 (不回顯)。模型與圖片主機清單是設計上固定的值，不做成參數；
// 儲存桶名稱也不是參數，所以沒有 PhotoBucketName (見 TestAIParserBucketNameComesFromImport)。
func TestAIParserParametersDeclared(t *testing.T) {
	tpl := loadAIParser(t, "test").Template

	requireEqual(t, "模板宣告的參數", slices.Sorted(maps.Keys(tpl.Parameters)), []string{secretParameterID, "Environment", "GoImageUri"})

	environment := tpl.Parameters["Environment"]
	requireEqual(t, "Environment 的 AllowedValues", environment.AllowedValues, []string{"test", "prod"})
	if environment.Default != nil {
		t.Errorf("Environment 不應該有預設值 (每次部署都要明確傳入)，實際是 %q", *environment.Default)
	}

	image := tpl.Parameters["GoImageUri"]
	if image.Default != nil {
		t.Errorf("GoImageUri 不應該有預設值 (映像由部署流程每次傳入)，實際是 %q", *image.Default)
	}

	secret := tpl.Parameters[secretParameterID]
	if !secret.NoEcho {
		t.Errorf("%s 含帳號 ID，是受保護的值，應該設 NoEcho: true", secretParameterID)
	}
	// 預設值若真的被寫成 secret ARN，就含帳號 ID；CI 的 log 是公開的，所以失敗訊息只說有預設值，不印出內容
	if secret.Default != nil {
		t.Errorf("%s 不應該有預設值，目前有 (長度 %d 個字元，內容不印出，避免帳號 ID 出現在公開的 CI log)", secretParameterID, len(*secret.Default))
	}
}

// TestAIParserParameterPatterns 確認兩個參數的 AllowedPattern：Go 映像必須以 SHA-256 摘要 (digest) 固定版本，
// secret ARN 必須是完整的 Secrets Manager secret ARN；用不是真實帳號的假值試各種合格與不合格的輸入。
func TestAIParserParameterPatterns(t *testing.T) {
	tpl := loadAIParser(t, "test").Template
	fakeAccount := strings.Repeat("0", accountIDLength)
	digest := strings.Repeat("a", 64)

	imagePattern := parameterPattern(t, tpl, "GoImageUri")
	validImage := fakeAccount + ".dkr.ecr.us-east-1.amazonaws.com/test-go-photo-parser@sha256:" + digest
	if !imagePattern.MatchString(validImage) {
		t.Errorf("GoImageUri 的 AllowedPattern 應該接受以摘要固定版本的映像位址 %q", validImage)
	}
	for _, invalid := range []string{
		"",
		fakeAccount + ".dkr.ecr.us-east-1.amazonaws.com/test-go-photo-parser:latest",
		fakeAccount + ".dkr.ecr.us-east-1.amazonaws.com/test-go-photo-parser@sha256:" + digest[:63],
		"example.com/test-go-photo-parser@sha256:" + digest,
	} {
		if imagePattern.MatchString(invalid) {
			t.Errorf("GoImageUri 的 AllowedPattern 不應該接受 %q", invalid)
		}
	}

	secretPattern := parameterPattern(t, tpl, secretParameterID)
	validSecret := "arn:aws:secretsmanager:us-east-1:" + fakeAccount + ":secret:test/anthropic-AbCdEf"
	if !secretPattern.MatchString(validSecret) {
		t.Errorf("%s 的 AllowedPattern 應該接受完整的 secret ARN %q", secretParameterID, validSecret)
	}
	for _, invalid := range []string{
		"",
		"arn:aws:iam::" + fakeAccount + ":role/test-role",
		"arn:aws:secretsmanager:us-east-1:" + fakeAccount + ":secret:",
		validSecret + " ",
	} {
		if secretPattern.MatchString(invalid) {
			t.Errorf("%s 的 AllowedPattern 不應該接受 %q", secretParameterID, invalid)
		}
	}
}

// spectra-scenario: infrastructure-environments / Deploy the test environment from the templates
//
// TestAIParserParameterFile 確認兩個環境的參數檔 (test-ai-parser.json 與 prod-ai-parser.json)：
// 兩個檔都必須存在，各自只有 Environment 一個參數且等於 stack 名稱的環境前綴 (test 或 prod)，
// 不含 Go 映像與 secret ARN (映像由部署流程每次傳入，secret ARN 是只存在 stack 的受保護值)，
// 也不含儲存桶名稱 PhotoBucketName (儲存桶名稱由模板匯入，不從參數傳入)。
// 正式參數檔 prod-ai-parser.json 一定要存在：正式的 Go 發版與上線流程都以它部署 prod-ai-parser
// (取代原本「不應該有正式參數檔」的檢查)。
func TestAIParserParameterFile(t *testing.T) {
	for _, stack := range []string{aiParserStack, prodAIParserStack} {
		t.Run(stack, func(t *testing.T) {
			if !repoFileExists(t, parameterFilePath(stack)) {
				t.Fatalf("缺少 %s 的參數檔 %s：兩個環境的 AI 解析器 stack 都由參數檔部署", stack, parameterFilePath(stack))
			}
			path, err := contract.RepoPath(parameterFilePath(stack))
			if err != nil {
				t.Fatalf("找不到 %s 的參數檔位置：%v", stack, err)
			}
			given, err := contract.LoadParameterFile(path)
			if err != nil {
				t.Fatalf("讀取 %s 的參數檔失敗：%v", stack, err)
			}

			prefix := strings.TrimSuffix(stack, "-ai-parser")
			requireEqual(t, stack+" 參數檔的內容", given, map[string]string{"Environment": prefix})
			for _, name := range []string{"GoImageUri", secretParameterID} {
				if _, found := given[name]; found {
					t.Errorf("%s 的參數檔不應該含有 %s：映像由部署流程每次傳入，secret ARN 是只存在 stack 的受保護值", stack, name)
				}
			}
			if _, found := given[removedBucketParameter]; found {
				t.Errorf("%s 的參數檔不應該含有 %s：儲存桶名稱由模板匯入 %s，不從參數傳入", stack, removedBucketParameter, bucketExportName)
			}
			if given["Environment"] != prefix {
				t.Errorf("%s 的參數檔 Environment 應與 stack 名稱的環境前綴 %q 相同，實際是 %q", stack, prefix, given["Environment"])
			}
		})
	}
}

// TestAIParserConditionsFollowEnvironment 確認每個條件在兩個環境下的結果：
// 沒有列在「成立」清單的條件一律必須是不成立，所以新增條件時要同步更新這張表。
// 兩個環境的差異目前只有「是否套用權限邊界」。
func TestAIParserConditionsFollowEnvironment(t *testing.T) {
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

	requireConditions(t, loadAIParser(t, "test"), []string{"UsePermissionsBoundary"})
	requireConditions(t, loadAIParser(t, "prod"), nil)
}

// TestAIParserReferenceOnlyFunctionalConditions 確認資源與輸出只引用「以功能命名」的條件：
// 引用的條件都有宣告、條件名稱不含環境名稱 (test、prod)，而且 Fn::Equals 這類比對只寫在 Conditions 區段、不出現在資源裡。
func TestAIParserReferenceOnlyFunctionalConditions(t *testing.T) {
	tpl := loadAIParser(t, "test").Template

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

// spectra-scenario: infrastructure-environments / Deploy the test environment from the templates
//
// TestAIParserNamesDerivedFromStackName 確認兩個環境的函式、角色與日誌群組名稱都由 stack 名稱產生 (不寫死環境名稱)，
// 並且測試 stack (test-ai-parser) 得到的名稱都以 test- 開頭 (測試執行角色只管得到 test- 開頭的資源)、
// 沒有超過函式與 IAM 角色名稱 64 個字元的上限。
func TestAIParserNamesDerivedFromStackName(t *testing.T) {
	for _, environment := range aiParserEnvironments {
		t.Run(environment, func(t *testing.T) {
			view := loadAIParser(t, environment)
			requireString(t, view.Name+" 的函式名稱", view.properties(t, goFunctionID)["FunctionName"], goDerivedName)
			requireString(t, view.Name+" 的角色名稱", view.properties(t, goRoleID)["RoleName"], goRoleDerivedName)
			requireString(t, view.Name+" 的日誌群組名稱", view.properties(t, goLogGroupID)["LogGroupName"], "/aws/lambda/"+goDerivedName)
		})
	}

	for _, derived := range []struct {
		// what 說明這是哪一個名稱，只用在失敗訊息。
		what string
		// name 是名稱化簡後的樣子 (含 ${AWS::StackName} 佔位符)。
		name string
		// prefix 是測試 stack 實際得到的名稱必須有的開頭。
		prefix string
	}{
		{"函式名稱", goDerivedName, "test-"},
		{"角色名稱", goRoleDerivedName, "test-"},
		{"日誌群組名稱", "/aws/lambda/" + goDerivedName, "/aws/lambda/test-"},
	} {
		actual := substituteStackName(derived.name)
		if !strings.HasPrefix(actual, derived.prefix) {
			t.Errorf("測試 stack 的%s是 %q，應該以 %q 開頭，否則測試執行角色管不到它", derived.what, actual, derived.prefix)
		}
		if len(actual) > 64 {
			t.Errorf("測試 stack 的%s是 %q，長度 %d 超過 64 個字元的上限", derived.what, actual, len(actual))
		}
	}
}

// TestAIParserFunctionProperties 確認 Go 函式的每個屬性等於測試 Go 函式現況 (prod-inventory.md)，且屬性不多也不少：
// 容器映像、x86_64、2048 MB、360 秒、文字格式日誌並指向模板建立的日誌群組、使用自己的執行角色；
// 整份模板都不設定保留並行數與預先佈建並行數 (帳戶的 Lambda 並行上限只有 10，無法保留)。
func TestAIParserFunctionProperties(t *testing.T) {
	for _, environment := range aiParserEnvironments {
		t.Run(environment, func(t *testing.T) {
			view := loadAIParser(t, environment)
			properties := view.properties(t, goFunctionID)
			what := view.Name + " 的 Go 函式"

			requireFieldNames(t, what, properties, "Architectures", "Code", "Description", "Environment", "FunctionName", "LoggingConfig", "MemorySize", "PackageType", "Role", "Timeout")
			requireKeyMissing(t, what, properties, "ReservedConcurrentExecutions")
			requireString(t, what+" 的 PackageType", properties["PackageType"], "Image")
			requireStrings(t, what+" 的 Architectures", properties["Architectures"], "x86_64")
			requireString(t, what+" 的 Code.ImageUri", mustDig(t, what, properties, "Code", "ImageUri"), "${GoImageUri}")
			requireString(t, what+" 的 MemorySize", properties["MemorySize"], "2048")
			requireString(t, what+" 的 Timeout", properties["Timeout"], "360")
			requireString(t, what+" 的 LoggingConfig.LogFormat", mustDig(t, what, properties, "LoggingConfig", "LogFormat"), "Text")
			requireString(t, what+" 的 LoggingConfig.LogGroup", mustDig(t, what, properties, "LoggingConfig", "LogGroup"), "${"+goLogGroupID+"}")
			requireString(t, what+" 的 Role", properties["Role"], "${"+goRoleID+".Arn}")
			if description, _ := properties["Description"].(string); strings.TrimSpace(description) == "" {
				t.Errorf("%s 的 Description 不應該是空的", what)
			}
		})
	}

	for _, text := range collectStrings(loadAIParser(t, "test").Template.Document) {
		if text == "ReservedConcurrentExecutions" || text == "ProvisionedConcurrencyConfig" {
			t.Errorf("模板含有 %s：不設定保留並行數 (見 design 的「不設定保留並行數」)", text)
		}
	}
}

// spectra-scenario: backend-ai-photo-parser / Provision test workers and storage from source control
//
// TestAIParserFunctionEnvironment 確認 Go 函式的環境變數剛好是五個：
// 任務服務函式的 ARN (JOB_SERVICE_FUNCTION_NAME，匯入 <環境>-JobServiceFunctionArn，Go 經它存取任務)、
// 儲存桶名稱 (匯入 <環境>-PhotoBucketName，與 Python 函式使用同一個儲存桶；Go 1.0.7 起不讀這個變數，只為部署當下仍在執行的舊程式保留，第二個 PR 移除)、
// 圖片主機清單 (IMAGE_HOSTS)、模型名稱與 secret ARN。
func TestAIParserFunctionEnvironment(t *testing.T) {
	for _, environment := range aiParserEnvironments {
		t.Run(environment, func(t *testing.T) {
			view := loadAIParser(t, environment)
			variables := environmentVariables(t, view)

			requireFieldNames(t, view.Name+" 的環境變數", variables, "IMAGE_HOSTS", "ANTHROPIC_MODEL", "ANTHROPIC_SECRET_ARN", "S3_BUCKET_NAME", jobServiceFunctionEnvironmentVariable)
			requireEqual(t, view.Name+" 的 "+jobServiceFunctionEnvironmentVariable, variables[jobServiceFunctionEnvironmentVariable], map[string]any{"Fn::ImportValue": environment + "-" + jobServiceOutputName})
			requireEqual(t, view.Name+" 的 S3_BUCKET_NAME", variables["S3_BUCKET_NAME"], map[string]any{"Fn::ImportValue": environment + "-PhotoBucketName"})
			requireString(t, view.Name+" 的 ANTHROPIC_SECRET_ARN", variables["ANTHROPIC_SECRET_ARN"], secretArnPlaceholder)
		})
	}
}

// spectra-scenario: infrastructure-environments / Keep the bucket in the photo storage template
//
// TestAIParserBucketNameComesFromImport 確認模板不定義儲存桶，用到的每個儲存桶名稱都來自匯入：
// 模板裡沒有任何 AWS::S3::Bucket 資源；模板的任何文字只要含 PhotoBucketName，就必須剛好是匯入的名稱 ${Environment}-PhotoBucketName
// (所以沒有 PhotoBucketName 參數，也沒有 Ref 它或 ${PhotoBucketName} 的寫法)，也不含正式儲存桶的名稱 naver-blog-download-jobs；
// 每個含 S3 ARN (s3:::) 的文字都以匯入的 ${BucketName} 組成，並且至少有一個這樣的文字 (避免檢查沒有對象時默默通過)；
// 只看儲存桶相關的匯入：模板匯入的名稱扣掉任務服務函式 ARN 的匯入 (它不是儲存桶，由 TestAIParserJobServiceComesFromImport 另外檢查) 之後，
// 剩下的剛好三處 (Go 函式的 S3_BUCKET_NAME 與角色的兩個 S3 權限)，每一處都是 ${Environment}-PhotoBucketName，不能再多別的名稱；
// 測試與正式兩個參數檔都沒有 PhotoBucketName，也沒有 S3 ARN 或正式儲存桶的名稱。
// 匯入的名稱有沒有提供方，見 TestAIParserInterfaceMatchesOtherTemplates。
func TestAIParserBucketNameComesFromImport(t *testing.T) {
	tpl := loadAIParser(t, "test").Template

	for _, logicalID := range slices.Sorted(maps.Keys(tpl.Resources)) {
		if tpl.Resources[logicalID].Type == "AWS::S3::Bucket" {
			t.Errorf("資源 %s 是 AWS::S3::Bucket：儲存桶在 photo-storage 模板，AI 解析器模板不能定義儲存桶", logicalID)
		}
	}

	bucketArnCount := 0
	for _, text := range collectStrings(tpl.Document) {
		if strings.Contains(text, removedBucketParameter) && text != bucketExportName {
			t.Errorf("模板的文字 %q 含有 %s：儲存桶名稱只能匯入 %s，不能是參數、Ref 或寫死的名稱", text, removedBucketParameter, bucketExportName)
		}
		if strings.Contains(text, prodPhotoBucketName) {
			t.Errorf("模板含有正式儲存桶的名稱 %q (出現在 %q)：儲存桶名稱只能從 photo-storage stack 匯入", prodPhotoBucketName, text)
		}
		if strings.Contains(text, "s3:::") {
			bucketArnCount++
			if !strings.Contains(text, "${BucketName}") {
				t.Errorf("模板的 S3 ARN %q 沒有以匯入的儲存桶名稱 (Fn::Sub 變數 BucketName) 組成", text)
			}
		}
	}
	if bucketArnCount == 0 {
		t.Error("模板裡找不到任何 S3 ARN：角色的 S3 權限應該以 arn:${AWS::Partition}:s3:::${BucketName} 組成，BucketName 由匯入取得")
	}

	var imported []string
	collectImportedNames(tpl.Document, &imported)
	// 任務服務函式 ARN 的匯入不是儲存桶，先扣掉；剩下的匯入如果不是儲存桶名稱 (例如任務服務的匯入名稱寫錯)，在這裡也會比對失敗。
	bucketImports := slices.DeleteFunc(slices.Clone(imported), func(name string) bool { return name == jobServiceExportName })
	requireEqual(t, "AI 解析器模板匯入的儲存桶名稱", bucketImports, []string{bucketExportName, bucketExportName, bucketExportName})

	for _, stack := range []string{aiParserStack, prodAIParserStack} {
		text := readRepoText(t, parameterFilePath(stack))
		for _, forbidden := range []string{removedBucketParameter, prodPhotoBucketName, "s3:::"} {
			if strings.Contains(text, forbidden) {
				t.Errorf("%s 的參數檔含有 %q：儲存桶名稱只能由模板匯入，不寫進參數檔", stack, forbidden)
			}
		}
	}
}

// spectra-scenario: backend-ai-photo-parser / Provision test workers and storage from source control
//
// TestAIParserJobServiceComesFromImport 確認任務服務函式的 ARN 一律來自匯入：
// 模板匯入 ${Environment}-JobServiceFunctionArn 剛好兩處 (Go 函式的 JOB_SERVICE_FUNCTION_NAME 與角色的 InvokeJobService 呼叫權限)，每一處都是這個名稱；
// 模板的任何文字都不含任務服務函式的名稱 (python-jobs)，也就是不自己用 stack 名稱重新推導 ARN。
// 兩個環境各自求值後的內容，由 TestAIParserFunctionEnvironment 與 TestAIParserRole 確認；
// 參數檔沒有任務服務的值，由 TestAIParserParameterFile 確認 (參數檔只有 Environment)；匯入的名稱有沒有提供方，見 TestAIParserInterfaceMatchesOtherTemplates。
func TestAIParserJobServiceComesFromImport(t *testing.T) {
	tpl := loadAIParser(t, "test").Template

	var imported []string
	collectImportedNames(tpl.Document, &imported)
	jobServiceImports := slices.DeleteFunc(slices.Clone(imported), func(name string) bool { return name != jobServiceExportName })
	requireEqual(t, "AI 解析器模板匯入的任務服務函式 ARN", jobServiceImports, []string{jobServiceExportName, jobServiceExportName})

	for _, text := range collectStrings(tpl.Document) {
		if strings.Contains(text, "python-jobs") {
			t.Errorf("模板的文字 %q 含有任務服務函式的名稱：任務服務函式的 ARN 只能匯入 %s，不能自己用 stack 名稱重新推導", text, jobServiceExportName)
		}
	}
}

// spectra-scenario: infrastructure-environments / Keep the bucket in the photo storage template / Bucket name in the production function settings
// spectra-scenario: backend-ai-photo-parser / Read the production bucket name from the photo storage stack
//
// TestAIParserProductionBucketNameFromPhotoStorage 確認正式 Go 函式的儲存桶名稱來自正式 photo-storage stack 的 export：
// 以正式參數檔 prod-ai-parser.json 求值，S3_BUCKET_NAME 是匯入 prod-PhotoBucketName；
// 角色擁有的每個 S3 權限，資源都只涵蓋這個匯入的儲存桶 (jobs/ 底下的物件，以及整個儲存桶的列舉)，沒有別的 S3 資源；
// 正式參數檔只有 Environment，沒有 PhotoBucketName，也沒有正式儲存桶的名稱 naver-blog-download-jobs；
// 匯出 prod-PhotoBucketName 的正式 photo-storage stack，用它的正式參數檔建出的儲存桶就是 naver-blog-download-jobs (與 Python 函式使用同一個)。
// 這個情境的另一半 (正式 Python 函式與 prod-photo-resources.json) 由 infra/contract/shared 的 TestPhotoResourcesProductionBucketNameIsImported 檢查。
func TestAIParserProductionBucketNameFromPhotoStorage(t *testing.T) {
	view := loadAIParser(t, "prod")

	requireEqual(t, view.Name+" 的 S3_BUCKET_NAME", environmentVariables(t, view)["S3_BUCKET_NAME"], map[string]any{"Fn::ImportValue": "prod-PhotoBucketName"})

	// 角色的 S3 權限：資源只能是匯入的儲存桶本身，或它 jobs/ 底下的物件。
	bucketArn := "arn:${AWS::Partition}:s3:::" + importPlaceholderOpen + "prod-PhotoBucketName}"
	s3Resources := 0
	for _, statement := range view.inlinePolicyStatements(t, goRoleID, goRolePolicyName) {
		if !slices.ContainsFunc(statement.Actions, func(action string) bool { return strings.HasPrefix(action, "s3:") }) {
			continue
		}
		for _, resource := range statement.Resources {
			s3Resources++
			if resource != bucketArn && resource != bucketArn+"/jobs/*" {
				t.Errorf("%s：statement %s 的 S3 資源 %q 超出匯入的儲存桶：只能是 %q 或 %q", view.Name, statement.Sid, resource, bucketArn, bucketArn+"/jobs/*")
			}
		}
	}
	if s3Resources == 0 {
		t.Errorf("%s：角色沒有任何 S3 權限，檢查沒有對象", view.Name)
	}

	requireEqual(t, view.Name+" 的參數檔內容", view.Given, map[string]string{"Environment": "prod"})
	text := readRepoText(t, parameterFilePath(prodAIParserStack))
	for _, forbidden := range []string{removedBucketParameter, prodPhotoBucketName} {
		if strings.Contains(text, forbidden) {
			t.Errorf("%s 含有 %q：正式的儲存桶名稱只能從 prod-PhotoBucketName 匯入，不寫進參數檔", parameterFilePath(prodAIParserStack), forbidden)
		}
	}

	// 匯出 prod-PhotoBucketName 的 photo-storage stack，正式儲存桶的名稱就是 Python 一直在用的那個。
	bucket := loadEnvironmentView(t, PhotoStorageTemplate, prodPhotoStorageStack, nil).properties(t, photoBucketID)
	requireString(t, "正式 photo-storage 儲存桶的 BucketName", bucket["BucketName"], prodPhotoBucketName)
}

// spectra-scenario: infrastructure-environments / Change a fixed value through the template
//
// TestAIParserFixedValuesAreWrittenInTemplate 確認模型名稱與圖片主機清單 (IMAGE_HOSTS) 是直接寫在模板裡的字面值：
// 不是參數、不是內建函式 (Ref、Fn::Sub 等)，也沒有名稱像是模型或主機的參數。
// 因此改了模板裡的模型名稱、部署 stack，函式就用新的模型，不需要手動改任何參數。
// 模型名稱符合 Go 的規則、IMAGE_HOSTS 等於 Go 的核准清單 (三個主機)，由 apps/backend-go 的測試比對。
func TestAIParserFixedValuesAreWrittenInTemplate(t *testing.T) {
	view := loadAIParser(t, "test")

	for _, name := range []string{"ANTHROPIC_MODEL", "IMAGE_HOSTS"} {
		node := rawEnvironmentVariable(t, view, name)
		if _, isFunction := contract.AsIntrinsic(node); isFunction {
			t.Errorf("Go 函式的 %s (第 %d 行) 用了內建函式；它是設計上固定的值，必須直接寫成字面值", name, node.Line)
			continue
		}
		if node.Kind != yaml.ScalarNode || strings.TrimSpace(node.Value) == "" {
			t.Errorf("Go 函式的 %s (第 %d 行) 必須是不為空的純文字字面值", name, node.Line)
		}
	}

	for _, name := range slices.Sorted(maps.Keys(view.Template.Parameters)) {
		lowered := strings.ToLower(name)
		if strings.Contains(lowered, "model") || strings.Contains(lowered, "host") {
			t.Errorf("參數 %s 看起來是模型或圖片主機：這兩項是設計上固定的值，要寫在模板裡，不做成參數", name)
		}
	}
}

// spectra-scenario: backend-ai-photo-parser / Keep the API key out of the function configuration
//
// TestAIParserFunctionConfigHasNoAPIKey 確認 Go 函式的設定只放 secret 的 ARN：ANTHROPIC_SECRET_ARN 是對受保護參數的 Ref，
// 函式設定沒有 ANTHROPIC_API_KEY，整份模板也沒有出現金鑰欄位的名稱；secret ARN 參數設為 NoEcho。
func TestAIParserFunctionConfigHasNoAPIKey(t *testing.T) {
	view := loadAIParser(t, "test")

	raw := rawEnvironmentVariable(t, view, "ANTHROPIC_SECRET_ARN")
	in, isFunction := contract.AsIntrinsic(raw)
	if !isFunction || in.Name != "Ref" || in.Args.Value != secretParameterID {
		t.Errorf("ANTHROPIC_SECRET_ARN (第 %d 行) 應該寫成 !Ref %s", raw.Line, secretParameterID)
	}
	requireKeyMissing(t, "Go 函式的環境變數", environmentVariables(t, view), "ANTHROPIC_API_KEY")

	for _, text := range collectStrings(view.Template.Document) {
		if strings.Contains(text, "ANTHROPIC_API_KEY") {
			t.Errorf("模板含有 %q：金鑰只能存在 Secrets Manager，函式設定與模板都不能出現金鑰欄位", text)
		}
	}
	if !view.Template.Parameters[secretParameterID].NoEcho {
		t.Errorf("%s 應該設 NoEcho: true", secretParameterID)
	}
}

// spectra-scenario: backend-ai-photo-parser / Keep the API key out of the production function configuration
//
// TestAIParserProductionFunctionConfigHasNoAPIKey 確認「正式」Go 函式的設定只放 secret 的 ARN，不放金鑰：
// 以正式參數檔 prod-ai-parser.json 求值，ANTHROPIC_SECRET_ARN 是對受保護參數的 Ref (實際的 ARN 只在本機部署時給定)，
// 函式設定沒有 ANTHROPIC_API_KEY；正式參數檔只有 Environment，沒有 ARN、金鑰欄位名稱或像金鑰的字串 (sk-ant 開頭)，也沒有帳號 ID。
// 正式角色只對傳入的那一個 secret 授權，由 TestAIParserRoleReadsOnlyTheSingleSecret 對兩個環境各檢查一次。
func TestAIParserProductionFunctionConfigHasNoAPIKey(t *testing.T) {
	view := loadAIParser(t, "prod")

	requireEqual(t, view.Name+" 的參數檔內容", view.Given, map[string]string{"Environment": "prod"})

	raw := rawEnvironmentVariable(t, view, "ANTHROPIC_SECRET_ARN")
	in, isFunction := contract.AsIntrinsic(raw)
	if !isFunction || in.Name != "Ref" || in.Args.Value != secretParameterID {
		t.Errorf("正式 Go 函式的 ANTHROPIC_SECRET_ARN (第 %d 行) 應該寫成 !Ref %s", raw.Line, secretParameterID)
	}
	variables := environmentVariables(t, view)
	requireString(t, view.Name+" 的 ANTHROPIC_SECRET_ARN", variables["ANTHROPIC_SECRET_ARN"], secretArnPlaceholder)
	requireKeyMissing(t, view.Name+" 的環境變數", variables, "ANTHROPIC_API_KEY")

	text := readRepoText(t, parameterFilePath(prodAIParserStack))
	for _, forbidden := range []string{"ANTHROPIC_API_KEY", "sk-ant", "arn:"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("%s 含有 %q：正式參數檔只放公開的環境識別，金鑰與 secret ARN 都不能寫進去", parameterFilePath(prodAIParserStack), forbidden)
		}
	}
	if !view.Template.Parameters[secretParameterID].NoEcho {
		t.Errorf("%s 應該設 NoEcho: true", secretParameterID)
	}
}

// spectra-scenario: backend-ai-photo-parser / Provision test workers and storage from source control
//
// TestAIParserRole 確認兩個環境的 Go 執行角色：只信任 Lambda、只有一份內嵌政策且內容與預期的 statement 完全相同、
// 沒有附加受管政策；測試環境另外帶權限邊界，正式環境不帶。
// Go 函式使用自己的角色 (見 TestAIParserFunctionProperties)，儲存桶只碰 jobs/ 與列舉 (只為部署當下仍在執行的舊程式保留，第二個 PR 移除)。
// 另外單獨確認呼叫任務服務的 statement (InvokeJobService) 剛好一個：動作只有 lambda:InvokeFunction，資源只有匯入的任務服務函式 ARN
// (不帶版本與別名，也不含別的函式)，這樣 statement 被加寬時，失敗訊息能直接指出是哪一項。
func TestAIParserRole(t *testing.T) {
	for _, environment := range aiParserEnvironments {
		t.Run(environment, func(t *testing.T) {
			view := loadAIParser(t, environment)
			role := view.properties(t, goRoleID)
			what := view.Name + " 的 Go 角色"

			wantFields := []string{"AssumeRolePolicyDocument", "Policies", "RoleName"}
			if environment == "test" {
				wantFields = append(wantFields, "PermissionsBoundary")
			}
			requireFieldNames(t, what, role, wantFields...)
			requireLambdaTrustOnly(t, what, role["AssumeRolePolicyDocument"])
			mustList(t, what+" 的內嵌政策清單", role["Policies"], 1)
			statements := view.inlinePolicyStatements(t, goRoleID, goRolePolicyName)
			requireEqual(t, what+" 的內嵌政策 statement", statements, expectedRoleStatements(environment))

			var jobServiceStatements []policyStatement
			for _, statement := range statements {
				if statement.Sid == jobServiceRoleSid {
					jobServiceStatements = append(jobServiceStatements, statement)
				}
			}
			if len(jobServiceStatements) != 1 {
				t.Fatalf("%s：statement %s 應該剛好有 1 個，實際有 %d 個", what, jobServiceRoleSid, len(jobServiceStatements))
			}
			requireEqual(t, what+" 的 "+jobServiceRoleSid+" 動作", jobServiceStatements[0].Actions, []string{"lambda:InvokeFunction"})
			requireEqual(t, what+" 的 "+jobServiceRoleSid+" 資源", jobServiceStatements[0].Resources, []string{importPlaceholderOpen + environment + "-" + jobServiceOutputName + "}"})
		})
	}
}

// TestAIParserRoleReadsOnlyTheSingleSecret 確認 Go 角色對 Secrets Manager 只有一項授權：
// 只有 secretsmanager:GetSecretValue 一個動作、資源只有傳入的那一個 secret ARN；
// 角色的所有 statement 都是 Allow、沒有萬用字元動作或萬用字元資源 (單獨的 *)。
func TestAIParserRoleReadsOnlyTheSingleSecret(t *testing.T) {
	for _, environment := range aiParserEnvironments {
		t.Run(environment, func(t *testing.T) {
			view := loadAIParser(t, environment)

			var secretStatements []policyStatement
			for _, statement := range view.inlinePolicyStatements(t, goRoleID, goRolePolicyName) {
				if statement.Effect != "Allow" {
					t.Errorf("%s：statement %s 的 Effect 應為 Allow，實際是 %q", view.Name, statement.Sid, statement.Effect)
				}
				for _, action := range statement.Actions {
					if action == "*" || strings.HasSuffix(action, ":*") {
						t.Errorf("%s：statement %s 的動作 %q 是萬用字元，權限必須逐項列出", view.Name, statement.Sid, action)
					}
				}
				if slices.Contains(statement.Resources, "*") {
					t.Errorf("%s：statement %s 的資源含有萬用字元 *，權限範圍必須限定", view.Name, statement.Sid)
				}
				if slices.ContainsFunc(statement.Actions, func(action string) bool { return strings.HasPrefix(action, "secretsmanager:") }) {
					secretStatements = append(secretStatements, statement)
				}
			}

			if len(secretStatements) != 1 {
				t.Fatalf("%s：Secrets Manager 的 statement 應該剛好有 1 個，實際有 %d 個", view.Name, len(secretStatements))
			}
			requireEqual(t, view.Name+" 的 secret 動作", secretStatements[0].Actions, []string{"secretsmanager:GetSecretValue"})
			requireEqual(t, view.Name+" 的 secret 資源", secretStatements[0].Resources, []string{secretArnPlaceholder})
		})
	}
}

// TestAIParserPermissionsBoundary 確認權限邊界只在 UsePermissionsBoundary 成立 (測試環境) 時套用，
// 內容是以 AWS::Partition 與 AWS::AccountId 組成的 naver-test-boundary 政策 ARN；正式環境的角色不設權限邊界。
func TestAIParserPermissionsBoundary(t *testing.T) {
	testView := loadAIParser(t, "test")
	if !testView.Conditions["UsePermissionsBoundary"] {
		t.Error("測試環境的條件 UsePermissionsBoundary 應該成立")
	}
	requireString(t, "測試角色的 PermissionsBoundary", testView.properties(t, goRoleID)["PermissionsBoundary"], boundaryArn)

	prodView := loadAIParser(t, "prod")
	if prodView.Conditions["UsePermissionsBoundary"] {
		t.Error("正式環境的條件 UsePermissionsBoundary 不應該成立")
	}
	requireKeyMissing(t, "正式角色", prodView.properties(t, goRoleID), "PermissionsBoundary")

	// 權限邊界必須由條件決定：寫成 Fn::If，引用 UsePermissionsBoundary，而且有「條件不成立時移除」的第三個運算元。
	raw, found := contract.Lookup(testView.Template.Resources[goRoleID].Properties, "PermissionsBoundary")
	if !found {
		t.Fatal("角色的 Properties 應該有 PermissionsBoundary")
	}
	in, isFunction := contract.AsIntrinsic(raw)
	if !isFunction || in.Name != "Fn::If" || in.Args.Kind != yaml.SequenceNode || len(in.Args.Content) != 3 || in.Args.Content[0].Value != "UsePermissionsBoundary" {
		t.Errorf("角色的 PermissionsBoundary (第 %d 行) 應該寫成 Fn::If，並引用條件 UsePermissionsBoundary", raw.Line)
	}
}

// TestAIParserLogGroup 確認兩個環境的日誌群組：名稱是 /aws/lambda/<函式名稱> (與函式名稱一致)、保留 14 天，屬性不多也不少。
func TestAIParserLogGroup(t *testing.T) {
	for _, environment := range aiParserEnvironments {
		t.Run(environment, func(t *testing.T) {
			view := loadAIParser(t, environment)
			logGroup := view.properties(t, goLogGroupID)
			what := view.Name + " 的日誌群組"

			requireFieldNames(t, what, logGroup, "LogGroupName", "RetentionInDays")
			requireString(t, what+" 的 LogGroupName", logGroup["LogGroupName"], "/aws/lambda/"+goDerivedName)
			requireString(t, what+" 的 RetentionInDays", logGroup["RetentionInDays"], "14")
		})
	}
}

// spectra-scenario: infrastructure-environments / Deploy the test environment from the templates
//
// TestAIParserExports 確認兩個環境的輸出與 export：只有 GoFunctionArn 一個，值是 Go 函式的 ARN，
// export 名稱以 ${Environment}- 開頭 (api-gateway stack 以 Fn::ImportValue 匯入，名稱被匯入後不能改)，輸出沒有條件。
func TestAIParserExports(t *testing.T) {
	for _, environment := range aiParserEnvironments {
		t.Run(environment, func(t *testing.T) {
			view := loadAIParser(t, environment)
			requireEqual(t, view.Name+" 的輸出", slices.Sorted(maps.Keys(view.Template.Outputs)), []string{"GoFunctionArn"})

			output, found := view.Template.Outputs["GoFunctionArn"]
			if !found {
				t.Fatalf("%s：缺少輸出 GoFunctionArn", view.Name)
			}
			if output.Condition != "" {
				t.Errorf("%s：輸出 GoFunctionArn 不應該有條件，實際是 %q", view.Name, output.Condition)
			}
			if output.ExportName == nil {
				t.Fatalf("%s：輸出 GoFunctionArn 沒有 export", view.Name)
			}

			value, err := view.render(output.Value)
			if err != nil {
				t.Fatalf("%s：化簡輸出 GoFunctionArn 的值失敗：%v", view.Name, err)
			}
			requireString(t, view.Name+" 的輸出 GoFunctionArn 的值", value, "${"+goFunctionID+".Arn}")

			exportName, err := view.render(output.ExportName)
			if err != nil {
				t.Fatalf("%s：化簡輸出 GoFunctionArn 的 export 名稱失敗：%v", view.Name, err)
			}
			requireString(t, view.Name+" 的輸出 GoFunctionArn 的 export 名稱", exportName, environment+"-GoFunctionArn")
			requireExportSub(t, view.Name+" 的輸出 GoFunctionArn", output.ExportName, goFunctionExportName)
		})
	}
}

// spectra-scenario: infrastructure-environments / Deploy the test environment from the templates
// spectra-scenario: infrastructure-environments / Keep the bucket in the photo storage template
//
// TestAIParserInterfaceMatchesOtherTemplates 確認 stack 之間的介面兩端寫得一致：
// 這份模板匯入的名稱只有兩種 (都以 Fn::ImportValue 搭配 Fn::Sub 的寫法)：${Environment}-PhotoBucketName，
// 照片儲存模板 (infra/platform/photo-storage.yaml) 以同一個名稱匯出儲存桶名稱；
// ${Environment}-JobServiceFunctionArn，照片服務資源模板 (infra/photo-resources.yaml) 以同一個名稱匯出任務服務函式的 ARN；
// 這份模板匯出 ${Environment}-GoFunctionArn，api-gateway 模板的 AI 路由整合與呼叫權限都匯入同一個名稱 (且只匯入它)；
// 任何一邊改了名稱、另一邊沒跟著改，部署時才會失敗，所以在這裡先擋下來。
// Backend Go CI 在 infra/photo-resources.yaml 變動時也會執行這個測試，所以只改照片服務資源模板的匯出名稱，也會在 PR 上失敗。
func TestAIParserInterfaceMatchesOtherTemplates(t *testing.T) {
	aiParser := loadAIParser(t, "test").Template

	var imported []string
	collectImportedNames(aiParser.Document, &imported)
	if len(imported) == 0 {
		t.Error("AI 解析器模板應該以 Fn::ImportValue 匯入儲存桶名稱與任務服務函式 ARN，實際沒有任何匯入")
	}
	for _, name := range imported {
		if name != bucketExportName && name != jobServiceExportName {
			t.Errorf("AI 解析器模板匯入了 %q，只應該匯入 %q (儲存桶名稱) 與 %q (任務服務函式 ARN)，且都以 Fn::ImportValue 搭配 Fn::Sub 的寫法", name, bucketExportName, jobServiceExportName)
		}
	}
	if !slices.Contains(imported, jobServiceExportName) {
		t.Errorf("AI 解析器模板沒有匯入 %q：Go 經任務服務存取任務，函式的環境變數與角色的呼叫權限都要用匯入的任務服務函式 ARN", jobServiceExportName)
	}

	photoStorage := loadTemplate(t, PhotoStorageTemplate)
	bucketOutput, found := photoStorage.Outputs["PhotoBucketName"]
	if !found {
		t.Errorf("%s 沒有輸出 PhotoBucketName：AI 解析器模板匯入的儲存桶名稱沒有提供方", PhotoStorageTemplate)
	} else {
		requireExportSub(t, PhotoStorageTemplate+" 的輸出 PhotoBucketName", bucketOutput.ExportName, bucketExportName)
	}

	photoResources := loadTemplate(t, photoResourcesTemplate)
	jobServiceOutput, found := photoResources.Outputs[jobServiceOutputName]
	if !found {
		t.Errorf("%s 沒有輸出 %s：AI 解析器模板匯入的任務服務函式 ARN 沒有提供方", photoResourcesTemplate, jobServiceOutputName)
	} else {
		requireExportSub(t, photoResourcesTemplate+" 的輸出 "+jobServiceOutputName, jobServiceOutput.ExportName, jobServiceExportName)
	}

	requireExportSub(t, "AI 解析器模板的輸出 GoFunctionArn", aiParser.Outputs["GoFunctionArn"].ExportName, goFunctionExportName)

	apiGateway := loadTemplate(t, apiGatewayTemplate)
	for _, logicalID := range []string{"AiAgentIntegration", "AiAgentInvokePermission"} {
		resource, exists := apiGateway.Resources[logicalID]
		if !exists {
			t.Errorf("%s 沒有資源 %s：Go 函式 ARN 沒有匯入方", apiGatewayTemplate, logicalID)
			continue
		}
		var apiImports []string
		collectImportedNames(resource.Node, &apiImports)
		requireEqual(t, apiGatewayTemplate+" 的 "+logicalID+" 匯入的名稱", apiImports, []string{goFunctionExportName})
	}
}

// spectra-scenario: infrastructure-environments / Clean up after a failed creation
//
// TestAIParserCleanUpAfterFailedCreation 確認新建的函式、角色與日誌群組都用 RetainExceptOnCreate 加上 UpdateReplacePolicy 的 Retain：
// 只有「建立這個資源的操作失敗並回滾」時才會被刪除，下次部署可以重新建立；單純的 Retain 會把半成品留下來，下次建立同名資源就會失敗。
func TestAIParserCleanUpAfterFailedCreation(t *testing.T) {
	for _, environment := range aiParserEnvironments {
		t.Run(environment, func(t *testing.T) {
			view := loadAIParser(t, environment)
			for _, rule := range aiParserResources {
				resource, active := view.Active[rule.LogicalID]
				if !active {
					t.Errorf("%s：應該建立資源 %s，實際沒有", view.Name, rule.LogicalID)
					continue
				}
				if resource.DeletionPolicy != "RetainExceptOnCreate" {
					t.Errorf("%s：新建資源 %s (%s) 的 DeletionPolicy 應為 RetainExceptOnCreate，實際是 %q", view.Name, rule.LogicalID, rule.ResourceType, resource.DeletionPolicy)
				}
				if resource.UpdateReplacePolicy != "Retain" {
					t.Errorf("%s：新建資源 %s (%s) 的 UpdateReplacePolicy 應為 Retain，實際是 %q", view.Name, rule.LogicalID, rule.ResourceType, resource.UpdateReplacePolicy)
				}
			}
		})
	}
}

// TestAIParserDeletionPolicyClassification 確認模板裡每個資源的刪除政策都符合根套件的分類表 (見 contract.CheckDeletionPolicies)，
// 沒有列在分類表裡的資源類型也算失敗。分類表本身的檢查 (TestDeletionClassificationTable) 四份模板共用，只在根套件做一次。
func TestAIParserDeletionPolicyClassification(t *testing.T) {
	requireDeletionPolicyClassification(t, loadAIParser(t, "test").Template)
}

// spectra-scenario: infrastructure-environments / Keep account identifiers out of the templates
//
// TestAIParserFilesHaveNoAccountIdentifiers 確認 AI 解析器模板與它的兩個參數檔 (測試與正式) 沒有任何 12 位數字：
// 不寫死帳號 ID，也不含帳號 ID 的 ARN，帳號一律用 ${AWS::AccountId} 取得。
func TestAIParserFilesHaveNoAccountIdentifiers(t *testing.T) {
	for _, path := range []string{
		AIParserTemplate,
		parameterFilePath(aiParserStack),
		parameterFilePath(prodAIParserStack),
	} {
		t.Run(path, func(t *testing.T) {
			requireNoAccountIdentifiers(t, path)
		})
	}
}
