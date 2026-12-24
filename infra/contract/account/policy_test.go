package account

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
	"gopkg.in/yaml.v3"
)

// accountParameterFile 是帳戶基礎模板的參數檔，以 repo 根目錄起算的路徑 (paths.go 只提供模板的路徑)。
const accountParameterFile = "infra/params/naver-account-bootstrap.json"

// 下面三個是模板裡 ${AWS::Partition}、${AWS::Region}、${AWS::AccountId} 在測試中展開成的替身值。
// 刻意不用 aws、ap-northeast-1 或數字帳號：這樣模板若寫死 partition、區域或帳號，展開後的 ARN 就會對不上替身，
// 測試才抓得到；測試程式也因此完全不需要出現任何 12 位數的帳號 ID。
const (
	// testPartition 是 ${AWS::Partition} 的替身值。
	testPartition = "PARTITION"
	// testRegion 是 ${AWS::Region} 的替身值。
	testRegion = "REGION"
	// testAccount 是 ${AWS::AccountId} 的替身值。
	testAccount = "ACCOUNT"
)

// 帳戶基礎模板裡九個資源的邏輯名稱。
const (
	// prodDeployRoleID 是正式部署角色 naver-deploy-prod 的邏輯名稱。
	prodDeployRoleID = "ProdDeployRole"
	// testDeployRoleID 是測試部署角色 naver-deploy-test 的邏輯名稱。
	testDeployRoleID = "TestDeployRole"
	// prodExecutionRoleID 是正式執行角色 naver-cfn-exec-prod 的邏輯名稱。
	prodExecutionRoleID = "ProdExecutionRole"
	// testExecutionRoleID 是測試執行角色 naver-cfn-exec-test 的邏輯名稱。
	testExecutionRoleID = "TestExecutionRole"
	// permissionsBoundaryID 是權限邊界政策 naver-test-boundary 的邏輯名稱。
	permissionsBoundaryID = "TestPermissionsBoundary"
	// prodEcrRepositoryID 是正式 Python 映像 repository 的邏輯名稱。
	prodEcrRepositoryID = "ProdEcrRepository"
	// prodGoEcrRepositoryID 是正式 Go 映像 repository 的邏輯名稱。
	prodGoEcrRepositoryID = "ProdGoEcrRepository"
	// testGoEcrRepositoryID 是測試 Go 映像 repository 的邏輯名稱。
	testGoEcrRepositoryID = "TestGoEcrRepository"
	// testPythonEcrRepositoryID 是測試 Python 映像 repository 的邏輯名稱。
	testPythonEcrRepositoryID = "TestPythonEcrRepository"
)

// bootstrap 是載入後的帳戶層級模板 (帳戶基礎或網站部署權限) 與它的參數檔，測試用它把 !Sub、!Ref、!GetAtt 展開成純文字後再做斷言。
type bootstrap struct {
	// tpl 是解析後的模板，各區段都保留 yaml.Node。
	tpl *contract.Template
	// params 是參數檔的內容 (參數名稱 -> 參數值)。
	params map[string]string
	// templatePath 是模板檔的完整路徑，量檔案大小時使用。
	templatePath string
}

// loadBootstrap 載入帳戶基礎模板與參數檔，載入失敗時讓測試立刻失敗。
func loadBootstrap(t *testing.T) *bootstrap {
	t.Helper()
	return loadBootstrapFiles(t, AccountBootstrapTemplate, accountParameterFile)
}

// loadBootstrapFiles 載入指定的模板與參數檔 (都是以 repo 根目錄起算的路徑)，載入失敗時讓測試立刻失敗；
// 帳戶基礎模板與網站部署權限模板共用同一套展開與政策模擬。
func loadBootstrapFiles(t *testing.T, templateFile, parameterFile string) *bootstrap {
	t.Helper()
	templatePath, err := contract.RepoPath(templateFile)
	if err != nil {
		t.Fatalf("找不到模板 %s 的路徑：%v", templateFile, err)
	}
	tpl, err := contract.LoadTemplate(templatePath)
	if err != nil {
		t.Fatalf("載入模板 %s 失敗：%v", templateFile, err)
	}
	parameterPath, err := contract.RepoPath(parameterFile)
	if err != nil {
		t.Fatalf("找不到參數檔 %s 的路徑：%v", parameterFile, err)
	}
	params, err := contract.LoadParameterFile(parameterPath)
	if err != nil {
		t.Fatalf("載入參數檔 %s 失敗：%v", parameterFile, err)
	}
	return &bootstrap{tpl: tpl, params: params, templatePath: templatePath}
}

// resource 取出一個資源，模板沒有這個資源時讓測試立刻失敗。
func (b *bootstrap) resource(t *testing.T, logicalID string) contract.Resource {
	t.Helper()
	resource, found := b.tpl.Resources[logicalID]
	if !found {
		t.Fatalf("模板沒有資源 %s", logicalID)
	}
	return resource
}

// paramValue 取得參數的值：參數檔有就用參數檔的，沒有就用模板的 Default；兩者都沒有時回傳錯誤。
func (b *bootstrap) paramValue(name string) (string, error) {
	if value, found := b.params[name]; found {
		return value, nil
	}
	if parameter, declared := b.tpl.Parameters[name]; declared && parameter.Default != nil {
		return *parameter.Default, nil
	}
	return "", fmt.Errorf("參數 %s 在參數檔沒有值，模板也沒有 Default", name)
}

// param 取得參數的值，取不到時讓測試立刻失敗。
func (b *bootstrap) param(t *testing.T, name string) string {
	t.Helper()
	value, err := b.paramValue(name)
	if err != nil {
		t.Fatalf("%v", err)
	}
	return value
}

// text 把模板節點展開成純文字 (支援純文字、!Sub、!Ref、!GetAtt)，展開失敗時讓測試立刻失敗。
func (b *bootstrap) text(t *testing.T, node *yaml.Node) string {
	t.Helper()
	value, err := b.expand(node)
	if err != nil {
		t.Fatalf("展開模板內容失敗：%v", err)
	}
	return value
}

// attribute 取得資源的屬性 (例如角色的 Arn) 展開後的文字，展開失敗時讓測試立刻失敗。
func (b *bootstrap) attribute(t *testing.T, logicalID, attribute string) string {
	t.Helper()
	value, err := b.expandAttribute(logicalID, attribute)
	if err != nil {
		t.Fatalf("展開 %s.%s 失敗：%v", logicalID, attribute, err)
	}
	return value
}

// ref 取得資源的 Ref 值 (受管政策的 Ref 是它的 ARN) 展開後的文字，展開失敗時讓測試立刻失敗。
func (b *bootstrap) ref(t *testing.T, logicalID string) string {
	t.Helper()
	value, err := b.expandRef(logicalID)
	if err != nil {
		t.Fatalf("展開 Ref %s 失敗：%v", logicalID, err)
	}
	return value
}

// expand 把一個模板節點展開成純文字：純文字直接回傳，!Sub、!Ref、!GetAtt 依測試的替身值展開，其他寫法回傳錯誤。
func (b *bootstrap) expand(node *yaml.Node) (string, error) {
	if node == nil {
		return "", fmt.Errorf("要展開的節點不存在")
	}
	if call, isCall := contract.AsIntrinsic(node); isCall {
		switch call.Name {
		case "Fn::Sub":
			return b.expandSub(call.Args)
		case "Ref":
			if call.Args == nil || call.Args.Kind != yaml.ScalarNode {
				return "", fmt.Errorf("第 %d 行的 Ref 必須指向一個名稱", node.Line)
			}
			return b.expandRef(call.Args.Value)
		case "Fn::GetAtt":
			resource, attribute, err := contract.GetAttParts(call)
			if err != nil {
				return "", err
			}
			return b.expandAttribute(resource, attribute)
		}
		return "", fmt.Errorf("第 %d 行的 %s 不支援展開", node.Line, call.Name)
	}
	if node.Kind != yaml.ScalarNode {
		return "", fmt.Errorf("第 %d 行必須是純文字，或 !Sub、!Ref、!GetAtt", node.Line)
	}
	return node.Value, nil
}

// expandSub 展開 !Sub 的單一字串寫法：把每個 ${名稱} 換成對應的值。
func (b *bootstrap) expandSub(args *yaml.Node) (string, error) {
	if args == nil || args.Kind != yaml.ScalarNode {
		return "", fmt.Errorf("!Sub 只支援單一字串的寫法")
	}
	rest := args.Value
	var out strings.Builder
	for {
		start := strings.Index(rest, "${")
		if start < 0 {
			out.WriteString(rest)
			return out.String(), nil
		}
		length := strings.Index(rest[start:], "}")
		if length < 0 {
			return "", fmt.Errorf("!Sub 的字串 %q 缺少結尾的 }", args.Value)
		}
		out.WriteString(rest[:start])
		value, err := b.expandVariable(rest[start+2 : start+length])
		if err != nil {
			return "", err
		}
		out.WriteString(value)
		rest = rest[start+length+1:]
	}
}

// expandVariable 展開 !Sub 裡的一個變數：虛擬參數用替身值，「資源.屬性」當成 GetAtt，其他當成 Ref。
func (b *bootstrap) expandVariable(name string) (string, error) {
	switch name {
	case "AWS::Partition":
		return testPartition, nil
	case "AWS::Region":
		return testRegion, nil
	case "AWS::AccountId":
		return testAccount, nil
	}
	if resource, attribute, hasDot := strings.Cut(name, "."); hasDot {
		return b.expandAttribute(resource, attribute)
	}
	return b.expandRef(name)
}

// expandRef 展開 Ref：虛擬參數用替身值，參數取參數檔的值，受管政策是它的 ARN；其他資源不支援。
func (b *bootstrap) expandRef(name string) (string, error) {
	switch name {
	case "AWS::Partition", "AWS::Region", "AWS::AccountId":
		return b.expandVariable(name)
	}
	if _, declared := b.tpl.Parameters[name]; declared {
		return b.paramValue(name)
	}
	resource, isResource := b.tpl.Resources[name]
	if !isResource {
		return "", fmt.Errorf("Ref 指到不存在的名稱 %s", name)
	}
	if resource.Type != "AWS::IAM::ManagedPolicy" {
		return "", fmt.Errorf("資源 %s (%s) 的 Ref 在測試中不支援展開", name, resource.Type)
	}
	policyName, err := b.propertyText(resource, "ManagedPolicyName", "")
	if err != nil {
		return "", err
	}
	policyPath, err := b.propertyText(resource, "Path", "/")
	if err != nil {
		return "", err
	}
	return makeArn("iam", "", testAccount, "policy"+policyPath+policyName), nil
}

// expandAttribute 展開 GetAtt：支援 IAM 角色的 Arn、ECR repository 的 Arn 與 RepositoryUri。
func (b *bootstrap) expandAttribute(logicalID, attribute string) (string, error) {
	resource, found := b.tpl.Resources[logicalID]
	if !found {
		return "", fmt.Errorf("GetAtt 指到不存在的資源 %s", logicalID)
	}
	switch {
	case resource.Type == "AWS::IAM::Role" && attribute == "Arn":
		roleName, err := b.propertyText(resource, "RoleName", "")
		if err != nil {
			return "", err
		}
		rolePath, err := b.propertyText(resource, "Path", "/")
		if err != nil {
			return "", err
		}
		return makeArn("iam", "", testAccount, "role"+rolePath+roleName), nil
	case resource.Type == "AWS::ECR::Repository" && attribute == "Arn":
		repositoryName, err := b.propertyText(resource, "RepositoryName", "")
		if err != nil {
			return "", err
		}
		return makeArn("ecr", testRegion, testAccount, "repository/"+repositoryName), nil
	case resource.Type == "AWS::ECR::Repository" && attribute == "RepositoryUri":
		repositoryName, err := b.propertyText(resource, "RepositoryName", "")
		if err != nil {
			return "", err
		}
		return testAccount + ".dkr.ecr." + testRegion + ".amazonaws.com/" + repositoryName, nil
	}
	return "", fmt.Errorf("資源 %s (%s) 的屬性 %s 在測試中不支援展開", logicalID, resource.Type, attribute)
}

// propertyText 取得資源的某個屬性展開後的文字；屬性不存在時，fallback 不是空字串就回傳 fallback，否則回傳錯誤。
func (b *bootstrap) propertyText(resource contract.Resource, name, fallback string) (string, error) {
	node, found := contract.Lookup(resource.Properties, name)
	if !found {
		if fallback != "" {
			return fallback, nil
		}
		return "", fmt.Errorf("資源 %s 沒有屬性 %s", resource.LogicalID, name)
	}
	return b.expand(node)
}

// makeArn 用替身值組出 ARN：arn:<partition>:<service>:<region>:<account>:<resource>。
// region 或 account 傳入空字串代表這種服務的 ARN 沒有這一段 (例如 IAM 沒有區域、S3 與 API Gateway 沒有帳號)。
func makeArn(service, region, account, resource string) string {
	return "arn:" + testPartition + ":" + service + ":" + region + ":" + account + ":" + resource
}

// lambdaArn 回傳 Lambda 函式的 ARN (name 可以帶 :版本 或 :別名)。
func lambdaArn(name string) string {
	return makeArn("lambda", testRegion, testAccount, "function:"+name)
}

// roleArn 回傳 IAM 角色的 ARN，path 是角色路徑 (例如 /service-role/)。
func roleArn(path, name string) string {
	return makeArn("iam", "", testAccount, "role"+path+name)
}

// policyArn 回傳客戶受管政策的 ARN，path 是政策路徑。
func policyArn(path, name string) string {
	return makeArn("iam", "", testAccount, "policy"+path+name)
}

// bucketArn 回傳 S3 bucket 本身的 ARN (不含物件)。
func bucketArn(name string) string {
	return makeArn("s3", "", "", name)
}

// objectArn 回傳 S3 物件的 ARN。
func objectArn(bucket, key string) string {
	return bucketArn(bucket + "/" + key)
}

// logGroupArn 回傳 CloudWatch Logs 日誌群組的 ARN (name 可以接 :log-stream:xxx 代表日誌串流)。
func logGroupArn(name string) string {
	return makeArn("logs", testRegion, testAccount, "log-group:"+name)
}

// secretArn 回傳 Secrets Manager secret 的 ARN。
func secretArn(name string) string {
	return makeArn("secretsmanager", testRegion, testAccount, "secret:"+name)
}

// repositoryArn 回傳 ECR repository 的 ARN。
func repositoryArn(name string) string {
	return makeArn("ecr", testRegion, testAccount, "repository/"+name)
}

// stackArn 回傳 CloudFormation stack 的 ARN (stack ID 部分用固定的假值)。
func stackArn(name string) string {
	return makeArn("cloudformation", testRegion, testAccount, "stack/"+name+"/00000000-0000-0000-0000-000000000000")
}

// apiArn 回傳 API Gateway 資源的 ARN，path 是 /apis/... 或 /tags/... 這種路徑 (API Gateway 的 ARN 沒有帳號)。
func apiArn(path string) string {
	return makeArn("apigateway", testRegion, "", path)
}

// apiTagArn 回傳 API Gateway TagResource 授權時使用的標籤路徑資源 ARN：
// arn:<partition>:apigateway:<region>::/tags/<URL 編碼後的被標記資源 ARN>，內層 ARN 的 : 與 / 會被編碼成 %3A 與 %2F。
// AWS 實際送出的是編碼後的 ARN，所以測試以它為主。
// 編碼用 url.QueryEscape：url.PathEscape 不會編碼 :，只編碼 /，和 AWS 的格式不同 (QueryEscape 也會編碼 :)。
func apiTagArn(apiID string) string {
	return apiArn("/tags/" + url.QueryEscape(apiArn("/apis/"+apiID)))
}

// apiTagUnencodedArn 回傳內層 ARN 沒有編碼的標籤路徑資源 ARN (arn:...::/tags/arn:...::/apis/<id>)。
// AWS 不會這樣送出，這個寫法只用來確認模板的樣式 (/tags/*<API ID>*) 在編碼與未編碼兩種寫法下結果相同，不依賴編碼。
func apiTagUnencodedArn(apiID string) string {
	return apiArn("/tags/" + apiArn("/apis/"+apiID))
}

// statement 是 IAM 政策裡的一條 statement，!Sub、!Ref、!GetAtt 都已經展開成純文字。
type statement struct {
	// Sid 是 statement 的識別名稱，沒有寫時是空字串。
	Sid string
	// Effect 是 Allow 或 Deny。
	Effect string
	// Principals 是 Principal 欄位：鍵是主體種類 (Service、Federated)，值是主體清單；沒有 Principal 時是 nil。
	Principals map[string][]string
	// Actions 是 Action 欄位展開後的清單 (單一字串也整理成清單)。
	Actions []string
	// Resources 是 Resource 欄位展開後的清單；沒有 Resource 欄位 (例如信任政策) 時是空的，代表不限資源。
	Resources []string
	// Conditions 是 Condition 欄位：第一層的鍵是條件運算子 (例如 StringEquals)，第二層的鍵是條件鍵，值是比對的值清單。
	Conditions map[string]map[string][]string
}

// expandList 把「單一值或清單」的欄位展開成純文字清單。
func (b *bootstrap) expandList(node *yaml.Node) ([]string, error) {
	if _, isCall := contract.AsIntrinsic(node); !isCall && node.Kind == yaml.SequenceNode {
		values := make([]string, 0, len(node.Content))
		for _, item := range node.Content {
			value, err := b.expand(item)
			if err != nil {
				return nil, err
			}
			values = append(values, value)
		}
		return values, nil
	}
	value, err := b.expand(node)
	if err != nil {
		return nil, err
	}
	return []string{value}, nil
}

// parseStatements 解析政策文件 (含 Statement 清單的 mapping) 裡的所有 statement。
func (b *bootstrap) parseStatements(document *yaml.Node) ([]statement, error) {
	list, found := contract.Lookup(document, "Statement")
	if !found || list.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("政策文件缺少 Statement 清單")
	}
	statements := make([]statement, 0, len(list.Content))
	for _, item := range list.Content {
		parsed, err := b.parseStatement(item)
		if err != nil {
			return nil, err
		}
		statements = append(statements, parsed)
	}
	return statements, nil
}

// supportedStatementKeys 是政策模擬器看得懂的 statement 鍵：只有這六個鍵會被解析並納入評估。
// 其他的鍵 (例如 NotAction、NotResource、NotPrincipal) 模擬器不會評估，如果默默忽略，
// 政策的實際效果就和測試以為的不一樣，所以 parseStatement 遇到這些鍵一律回傳錯誤。
var supportedStatementKeys = []string{"Sid", "Effect", "Action", "Resource", "Principal", "Condition"}

// parseStatement 解析一條 statement。
// statement 含有不在 supportedStatementKeys 裡的鍵 (例如 NotAction) 時回傳錯誤，錯誤訊息會指出鍵名與 Sid。
func (b *bootstrap) parseStatement(node *yaml.Node) (statement, error) {
	var parsed statement
	if node.Kind != yaml.MappingNode {
		return parsed, fmt.Errorf("第 %d 行的 statement 必須是 mapping", node.Line)
	}
	if sidNode, found := contract.Lookup(node, "Sid"); found {
		sid, err := b.expand(sidNode)
		if err != nil {
			return parsed, err
		}
		parsed.Sid = sid
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if key := node.Content[i].Value; !slices.Contains(supportedStatementKeys, key) {
			return parsed, fmt.Errorf("第 %d 行的 statement (Sid %q) 含有測試不支援的鍵 %s：政策模擬器只評估 %s，其他的鍵會被默默忽略，請先在 policy_test.go 補上模擬",
				node.Content[i].Line, parsed.Sid, key, strings.Join(supportedStatementKeys, "、"))
		}
	}
	effectNode, found := contract.Lookup(node, "Effect")
	if !found {
		return parsed, fmt.Errorf("第 %d 行的 statement 缺少 Effect", node.Line)
	}
	effect, err := b.expand(effectNode)
	if err != nil {
		return parsed, err
	}
	parsed.Effect = effect
	if actionNode, hasAction := contract.Lookup(node, "Action"); hasAction {
		if parsed.Actions, err = b.expandList(actionNode); err != nil {
			return parsed, err
		}
	}
	if resourceNode, hasResource := contract.Lookup(node, "Resource"); hasResource {
		if parsed.Resources, err = b.expandList(resourceNode); err != nil {
			return parsed, err
		}
	}
	if principalNode, hasPrincipal := contract.Lookup(node, "Principal"); hasPrincipal {
		if parsed.Principals, err = b.parseNamedLists(principalNode); err != nil {
			return parsed, err
		}
	}
	if conditionNode, hasCondition := contract.Lookup(node, "Condition"); hasCondition {
		if parsed.Conditions, err = b.parseConditions(conditionNode); err != nil {
			return parsed, err
		}
	}
	return parsed, nil
}

// parseNamedLists 解析「鍵 -> 單一值或清單」的 mapping (Principal 與條件的第二層都是這種形狀)。
func (b *bootstrap) parseNamedLists(node *yaml.Node) (map[string][]string, error) {
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("第 %d 行必須是 mapping", node.Line)
	}
	result := make(map[string][]string, len(node.Content)/2)
	for i := 0; i+1 < len(node.Content); i += 2 {
		values, err := b.expandList(node.Content[i+1])
		if err != nil {
			return nil, err
		}
		result[node.Content[i].Value] = values
	}
	return result, nil
}

// parseConditions 解析 Condition 欄位：運算子 -> 條件鍵 -> 比對的值清單。
func (b *bootstrap) parseConditions(node *yaml.Node) (map[string]map[string][]string, error) {
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("第 %d 行的 Condition 必須是 mapping", node.Line)
	}
	result := make(map[string]map[string][]string, len(node.Content)/2)
	for i := 0; i+1 < len(node.Content); i += 2 {
		keys, err := b.parseNamedLists(node.Content[i+1])
		if err != nil {
			return nil, err
		}
		result[node.Content[i].Value] = keys
	}
	return result, nil
}

// documentStatements 解析資源屬性路徑指到的政策文件裡所有的 statement，失敗時讓測試立刻失敗。
func (b *bootstrap) documentStatements(t *testing.T, logicalID string, path ...string) []statement {
	t.Helper()
	resource := b.resource(t, logicalID)
	document, found := contract.Lookup(resource.Properties, path...)
	if !found {
		t.Fatalf("資源 %s 沒有屬性 %s", logicalID, strings.Join(path, "."))
	}
	statements, err := b.parseStatements(document)
	if err != nil {
		t.Fatalf("解析資源 %s 的 %s 失敗：%v", logicalID, strings.Join(path, "."), err)
	}
	return statements
}

// inlineStatements 回傳角色所有內嵌政策 (Policies) 的 statement，全部攤平成同一份清單。
func (b *bootstrap) inlineStatements(t *testing.T, logicalID string) []statement {
	t.Helper()
	resource := b.resource(t, logicalID)
	policies, found := contract.Lookup(resource.Properties, "Policies")
	if !found || policies.Kind != yaml.SequenceNode || len(policies.Content) == 0 {
		t.Fatalf("資源 %s 沒有內嵌政策 Policies", logicalID)
	}
	var all []statement
	for _, policy := range policies.Content {
		document, hasDocument := contract.Lookup(policy, "PolicyDocument")
		if !hasDocument {
			t.Fatalf("資源 %s 有一個內嵌政策沒有 PolicyDocument (第 %d 行)", logicalID, policy.Line)
		}
		parsed, err := b.parseStatements(document)
		if err != nil {
			t.Fatalf("解析資源 %s 的內嵌政策失敗：%v", logicalID, err)
		}
		all = append(all, parsed...)
	}
	return all
}

// trustStatements 回傳角色信任政策 (AssumeRolePolicyDocument) 的 statement。
func (b *bootstrap) trustStatements(t *testing.T, logicalID string) []statement {
	t.Helper()
	return b.documentStatements(t, logicalID, "AssumeRolePolicyDocument")
}

// boundaryStatements 回傳權限邊界政策的 statement。
func (b *bootstrap) boundaryStatements(t *testing.T) []statement {
	t.Helper()
	return b.documentStatements(t, permissionsBoundaryID, "PolicyDocument")
}

// repositoryStatements 回傳 ECR repository policy 的 statement。
func (b *bootstrap) repositoryStatements(t *testing.T, logicalID string) []statement {
	t.Helper()
	return b.documentStatements(t, logicalID, "RepositoryPolicyText")
}

// request 是模擬的一次 IAM 請求。
type request struct {
	// Action 是呼叫的動作，例如 lambda:UpdateFunctionCode。
	Action string
	// Resource 是動作作用的資源 ARN；信任政策沒有資源，傳入空字串即可。
	Resource string
	// Context 是請求帶的條件鍵：鍵一律是小寫，沒出現的鍵代表請求沒有帶這個條件鍵。
	Context map[string]string
}

// requestContext 把「鍵、值、鍵、值…」的參數整理成請求的條件鍵 (鍵轉成小寫，IAM 的條件鍵不分大小寫)。
func requestContext(pairs ...string) map[string]string {
	context := make(map[string]string, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		context[strings.ToLower(pairs[i])] = pairs[i+1]
	}
	return context
}

// decision 是政策模擬的結果。
type decision struct {
	// Allowed 表示有 Allow statement 命中，而且沒有 Deny statement 命中。
	Allowed bool
	// ExplicitDeny 表示有 Deny statement 命中 (明確拒絕，優先於任何 Allow)。
	ExplicitDeny bool
	// MatchedSid 是決定結果的 statement 的 Sid：明確拒絕時是第一個命中的 Deny，允許時是第一個命中的 Allow。
	MatchedSid string
}

// evaluate 依 IAM 的規則評估一次請求：任何命中的 Deny 都優先拒絕，其次要有命中的 Allow 才允許，否則預設拒絕。
// 政策模擬遇到不支援的條件運算子時讓測試立刻失敗，而不是默默當成不成立。
func evaluate(t *testing.T, statements []statement, req request) decision {
	t.Helper()
	var result decision
	for _, candidate := range statements {
		matched, err := candidate.matches(req)
		if err != nil {
			t.Fatalf("模擬政策失敗：%v", err)
		}
		if !matched {
			continue
		}
		if candidate.Effect == "Deny" {
			return decision{ExplicitDeny: true, MatchedSid: candidate.Sid}
		}
		if !result.Allowed {
			result = decision{Allowed: true, MatchedSid: candidate.Sid}
		}
	}
	return result
}

// matches 判斷一條 statement 是否命中這次請求：動作、資源與全部條件都符合才算命中。
// Effect 不是 Allow 或 Deny 時回傳錯誤。
func (s statement) matches(req request) (bool, error) {
	if s.Effect != "Allow" && s.Effect != "Deny" {
		return false, fmt.Errorf("statement %q 的 Effect %q 不是 Allow 或 Deny", s.Sid, s.Effect)
	}
	actionMatched := false
	for _, pattern := range s.Actions {
		if wildcardMatch(strings.ToLower(pattern), strings.ToLower(req.Action)) {
			actionMatched = true
			break
		}
	}
	if !actionMatched {
		return false, nil
	}
	if len(s.Resources) > 0 && !matchesAnyPattern(s.Resources, req.Resource) {
		return false, nil
	}
	for operator, keys := range s.Conditions {
		for key, values := range keys {
			holds, err := conditionHolds(operator, key, values, req.Context)
			if err != nil {
				return false, err
			}
			if !holds {
				return false, nil
			}
		}
	}
	return true, nil
}

// conditionHolds 判斷一個條件是否成立。支援 String 與 Arn 的等於、不等於、符合、不符合 (Arn 的比對和 String 相同，允許萬用字元)；
// 請求沒有帶這個條件鍵時：一般運算子不成立，帶 Not 的運算子成立 (這是 IAM 的規則)。
func conditionHolds(operator, key string, values []string, context map[string]string) (bool, error) {
	actual, present := context[strings.ToLower(key)]
	switch operator {
	case "StringEquals":
		return present && slices.Contains(values, actual), nil
	case "StringNotEquals":
		return !present || !slices.Contains(values, actual), nil
	case "StringLike", "ArnLike", "ArnEquals":
		return present && matchesAnyPattern(values, actual), nil
	case "StringNotLike", "ArnNotLike", "ArnNotEquals":
		return !present || !matchesAnyPattern(values, actual), nil
	}
	return false, fmt.Errorf("測試的政策模擬器不支援條件運算子 %s (條件鍵 %s)，請先在 policy_test.go 補上模擬", operator, key)
}

// matchesAnyPattern 判斷 value 是否符合其中任何一個含萬用字元的樣式。
func matchesAnyPattern(patterns []string, value string) bool {
	for _, pattern := range patterns {
		if wildcardMatch(pattern, value) {
			return true
		}
	}
	return false
}

// wildcardMatch 判斷 value 是否符合 IAM 風格的樣式：* 代表任意長度 (含空字串、含斜線)，? 代表剛好一個字元，其餘逐字比對。
func wildcardMatch(pattern, value string) bool {
	patternIndex, valueIndex := 0, 0
	starIndex, starValueIndex := -1, 0
	for valueIndex < len(value) {
		switch {
		case patternIndex < len(pattern) && pattern[patternIndex] == '*':
			starIndex = patternIndex
			starValueIndex = valueIndex
			patternIndex++
		case patternIndex < len(pattern) && (pattern[patternIndex] == '?' || pattern[patternIndex] == value[valueIndex]):
			patternIndex++
			valueIndex++
		case starIndex >= 0:
			starValueIndex++
			valueIndex = starValueIndex
			patternIndex = starIndex + 1
		default:
			return false
		}
	}
	for patternIndex < len(pattern) && pattern[patternIndex] == '*' {
		patternIndex++
	}
	return patternIndex == len(pattern)
}

// outcome 是一次模擬請求預期的結果。
type outcome int

const (
	// outcomeAllowed 表示請求被允許。
	outcomeAllowed outcome = iota
	// outcomeImplicitDeny 表示沒有任何 statement 允許，請求被預設拒絕。
	outcomeImplicitDeny
	// outcomeExplicitDeny 表示請求被明確的 Deny statement 擋下。
	outcomeExplicitDeny
)

// String 回傳結果的中文說明，只用在失敗訊息。
func (o outcome) String() string {
	switch o {
	case outcomeAllowed:
		return "允許"
	case outcomeImplicitDeny:
		return "預設拒絕 (沒有任何 statement 允許)"
	case outcomeExplicitDeny:
		return "明確拒絕"
	}
	return fmt.Sprintf("outcome(%d)", int(o))
}

// accessCase 是一列「請求與預期結果」的案例。
type accessCase struct {
	// name 是案例的說明，同時當作子測試名稱。
	name string
	// request 是模擬的請求。
	request request
	// want 是預期的結果。
	want outcome
}

// wantAllowed 建立一列預期「允許」的案例；pairs 是請求帶的條件鍵與值 (鍵、值、鍵、值…)。
func wantAllowed(name, action, resource string, pairs ...string) accessCase {
	return accessCase{name: name, request: request{Action: action, Resource: resource, Context: requestContext(pairs...)}, want: outcomeAllowed}
}

// wantImplicitDeny 建立一列預期「預設拒絕」(沒有任何 statement 允許) 的案例。
func wantImplicitDeny(name, action, resource string, pairs ...string) accessCase {
	return accessCase{name: name, request: request{Action: action, Resource: resource, Context: requestContext(pairs...)}, want: outcomeImplicitDeny}
}

// wantExplicitDeny 建立一列預期「被明確的 Deny 擋下」的案例。
func wantExplicitDeny(name, action, resource string, pairs ...string) accessCase {
	return accessCase{name: name, request: request{Action: action, Resource: resource, Context: requestContext(pairs...)}, want: outcomeExplicitDeny}
}

// runAccessCases 對同一份 statement 逐列模擬請求，結果和預期不同時各自回報失敗。
func runAccessCases(t *testing.T, statements []statement, cases []accessCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := evaluate(t, statements, c.request)
			actual := outcomeImplicitDeny
			switch {
			case got.ExplicitDeny:
				actual = outcomeExplicitDeny
			case got.Allowed:
				actual = outcomeAllowed
			}
			if actual != c.want {
				t.Errorf("%s：動作 %s 作用在 %s，預期 %s，實際 %s (命中的 statement：%q)",
					c.name, c.request.Action, c.request.Resource, c.want, actual, got.MatchedSid)
			}
		})
	}
}

// prodNames 是參數檔裡的正式資源名稱，建立請求時使用。
type prodNames struct {
	// function 是正式 Python Lambda 函式名稱。
	function string
	// rolePath 是正式 Lambda 執行角色的路徑。
	rolePath string
	// roleName 是正式 Lambda 執行角色的名稱。
	roleName string
	// policyPath 是 S3 與自呼叫權限政策的路徑。
	policyPath string
	// policyName 是 S3 與自呼叫權限政策的名稱。
	policyName string
	// basicPolicyPath 是日誌權限政策的路徑。
	basicPolicyPath string
	// basicPolicyName 是日誌權限政策的名稱。
	basicPolicyName string
	// bucket 是正式 S3 bucket 名稱。
	bucket string
	// apiID 是正式 HTTP API 的 ID。
	apiID string
	// repository 是正式 ECR repository 名稱。
	repository string
}

// prod 從參數檔取出正式資源名稱。
func (b *bootstrap) prod(t *testing.T) prodNames {
	t.Helper()
	return prodNames{
		function:        b.param(t, "ProdPythonFunctionName"),
		rolePath:        b.param(t, "ProdPythonRolePath"),
		roleName:        b.param(t, "ProdPythonRoleName"),
		policyPath:      b.param(t, "ProdPythonPolicyPath"),
		policyName:      b.param(t, "ProdPythonPolicyName"),
		basicPolicyPath: b.param(t, "ProdPythonBasicExecutionPolicyPath"),
		basicPolicyName: b.param(t, "ProdPythonBasicExecutionPolicyName"),
		bucket:          b.param(t, "ProdPhotoBucketName"),
		apiID:           b.param(t, "ProdApiId"),
		repository:      b.param(t, "ProdEcrRepositoryName"),
	}
}

// functionArn 回傳正式函式的 ARN。
func (p prodNames) functionArn() string {
	return lambdaArn(p.function)
}

// roleArn 回傳正式 Lambda 執行角色的 ARN。
func (p prodNames) roleArn() string {
	return roleArn(p.rolePath, p.roleName)
}

// policyArn 回傳 S3 與自呼叫權限政策的 ARN。
func (p prodNames) policyArn() string {
	return policyArn(p.policyPath, p.policyName)
}

// basicPolicyArn 回傳日誌權限政策的 ARN。
func (p prodNames) basicPolicyArn() string {
	return policyArn(p.basicPolicyPath, p.basicPolicyName)
}

// logGroupArn 回傳正式日誌群組的 ARN。
func (p prodNames) logGroupArn() string {
	return logGroupArn("/aws/lambda/" + p.function)
}

// api 回傳正式 HTTP API 底下某個路徑的 API Gateway ARN，sub 是 API 之後的路徑，例如 /routes/abc；傳入空字串代表 API 本身。
func (p prodNames) api(sub string) string {
	return apiArn("/apis/" + p.apiID + sub)
}

// apiTag 回傳正式 HTTP API 的標籤路徑 (TagResource 使用的資源) 的 ARN，內層 ARN 已編碼，格式同 AWS 實際送出的資源。
func (p prodNames) apiTag() string {
	return apiTagArn(p.apiID)
}

// apiTagUnencoded 回傳正式 HTTP API 的標籤路徑的 ARN，但內層 ARN 沒有編碼，用來確認模板的樣式不依賴編碼。
func (p prodNames) apiTagUnencoded() string {
	return apiTagUnencodedArn(p.apiID)
}

// TestParseStatementRejectsUnsupportedKeys 確認政策模擬器不會默默忽略不認得的 statement 鍵：
// 含有 NotAction、NotResource、NotPrincipal 的 statement 都會被拒絕，錯誤訊息要指出鍵名與 Sid；
// 只含支援的鍵 (Sid、Effect、Action、Resource、Principal、Condition) 的 statement 照常解析。
func TestParseStatementRejectsUnsupportedKeys(t *testing.T) {
	cases := []struct {
		// name 是案例的說明，同時當作子測試名稱。
		name string
		// source 是這個案例的 statement，寫成 YAML 文字。
		source string
		// sid 是 statement 的 Sid，被拒絕時錯誤訊息必須包含它。
		sid string
		// wantKey 是預期被拒絕的鍵名；空字串代表預期解析成功。
		wantKey string
	}{
		{
			name:   "只含支援的鍵時照常解析",
			source: "Sid: AllowReadObject\nEffect: Allow\nAction: s3:GetObject\nResource: some-resource\n",
			sid:    "AllowReadObject",
		},
		{
			name:    "含 NotAction 的 statement 被拒絕",
			source:  "Sid: DenyAllButRead\nEffect: Deny\nNotAction: s3:GetObject\nResource: some-resource\n",
			sid:     "DenyAllButRead",
			wantKey: "NotAction",
		},
		{
			name:    "含 NotResource 的 statement 被拒絕",
			source:  "Sid: AllowOutsideBucket\nEffect: Allow\nAction: s3:GetObject\nNotResource: some-resource\n",
			sid:     "AllowOutsideBucket",
			wantKey: "NotResource",
		},
		{
			name:    "含 NotPrincipal 的 statement 被拒絕",
			source:  "Sid: TrustEveryoneElse\nEffect: Allow\nAction: sts:AssumeRole\nNotPrincipal:\n  Service: lambda.amazonaws.com\n",
			sid:     "TrustEveryoneElse",
			wantKey: "NotPrincipal",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var document yaml.Node
			if err := yaml.Unmarshal([]byte(c.source), &document); err != nil {
				t.Fatalf("解析案例的 YAML 失敗：%v", err)
			}
			if len(document.Content) != 1 {
				t.Fatalf("案例的 YAML 應該剛好有一個最上層節點，實際有 %d 個", len(document.Content))
			}

			parsed, err := (&bootstrap{}).parseStatement(document.Content[0])
			if c.wantKey == "" {
				if err != nil {
					t.Errorf("只含支援的鍵的 statement 不該被拒絕：%v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("含有 %s 的 statement 應該被拒絕，實際解析成功 (Sid %q)", c.wantKey, parsed.Sid)
			}
			for _, want := range []string{c.wantKey, c.sid} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("錯誤訊息應該指出 %q，實際是：%v", want, err)
				}
			}
		})
	}
}
