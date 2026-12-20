package account

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
	"gopkg.in/yaml.v3"
)

// 規格範例 GIVEN 裡的 GitHub 擁有者與 repository：名稱與數字 ID 都是公開值。
const (
	// githubOwner 是 GitHub 擁有者的名稱。
	githubOwner = "leoho0722"
	// githubOwnerID 是 GitHub 擁有者的數字 ID。
	githubOwnerID = "73574800"
	// githubRepository 是 repository 的名稱。
	githubRepository = "naver-blog-image-downloader"
	// githubRepositoryID 是 repository 的數字 ID。
	githubRepositoryID = "1207857578"
)

// 模擬請求用的測試資源名稱：都以 test- 開頭 (stack 名稱會成為資源名稱的前綴，例如 test-photo-resources)。
const (
	// testFunctionName 是測試 Python 函式的名稱。
	testFunctionName = "test-photo-resources-python-photo-parser"
	// testJobServiceFunctionName 是測試任務服務函式的名稱。
	testJobServiceFunctionName = "test-photo-resources-python-jobs"
	// testBucketName 是測試 bucket 的名稱。
	testBucketName = "test-photo-resources-photobucket-abc123"
	// testRoleName 是測試 Lambda 執行角色的名稱。
	testRoleName = "test-photo-resources-pythonrole-abc123"
	// testPolicyName 是測試客戶受管政策的名稱。
	testPolicyName = "test-photo-resources-pythonpolicy-abc123"
	// testLogGroupName 是測試函式的日誌群組名稱。
	testLogGroupName = "/aws/lambda/" + testFunctionName
	// testSecretName 是測試 Anthropic secret 的名稱 (結尾是 Secrets Manager 自動加上的隨機字尾)。
	testSecretName = "test/ai-photo-parser/anthropic-AbCdEf"
	// testAPIID 是測試 HTTP API 的 ID (測試用的假值，和正式 API ID 不同)。
	testAPIID = "abcdefghij"
	// boundaryPolicyName 是權限邊界政策的名稱。
	boundaryPolicyName = "naver-test-boundary"
)

// 帳戶內其他專案的資源名稱 (x-media-downloader、xmd-github-cd、swiftui-sharing-news-backend)，用來確認角色的範圍不涵蓋它們。
const (
	// otherFunctionName 是其他專案的 Lambda 函式名稱。
	otherFunctionName = "xmd-media-downloader-fetch"
	// otherBucketName 是其他專案的 bucket 名稱。
	otherBucketName = "x-media-downloader-assets"
	// otherRoleName 是其他專案的角色名稱。
	otherRoleName = "xmd-github-cd-role"
	// otherLogGroupName 是其他專案的日誌群組名稱。
	otherLogGroupName = "/aws/lambda/swiftui-sharing-news-backend"
	// otherRepositoryName 是其他專案的 ECR repository 名稱。
	otherRepositoryName = "swiftui-sharing-news-backend"
	// otherSecretName 是其他專案的 secret 名稱。
	otherSecretName = "swiftui-sharing-news-backend/key-AbCdEf"
	// otherAPIID 是其他專案的 HTTP API ID (測試用的假值)。
	otherAPIID = "zzzzzzzzzz"
)

// 模擬請求用的 Go 解析器資源名稱：資源名稱由 stack 名稱組成，正式的 stack 是 prod-ai-parser，測試的 stack 是 test-ai-parser。
const (
	// prodAiParserFunctionName 是正式 Go 函式的名稱。
	prodAiParserFunctionName = "prod-ai-parser-go-photo-parser"
	// prodAiParserRoleName 是正式 Go 函式執行角色的名稱。
	prodAiParserRoleName = "prod-ai-parser-go-photo-parser-role"
	// prodAiParserLogGroupName 是正式 Go 函式的日誌群組名稱。
	prodAiParserLogGroupName = "/aws/lambda/" + prodAiParserFunctionName
	// testAiParserFunctionName 是測試 Go 函式的名稱。
	testAiParserFunctionName = "test-ai-parser-go-photo-parser"
	// testAiParserRoleName 是測試 Go 函式執行角色的名稱。
	testAiParserRoleName = "test-ai-parser-go-photo-parser-role"
	// testAiParserLogGroupName 是測試 Go 函式的日誌群組名稱。
	testAiParserLogGroupName = "/aws/lambda/" + testAiParserFunctionName
	// prodAiParserPrefix 是正式執行角色管理 Go 資源時用的名稱前綴 (不含結尾的萬用字元)。
	prodAiParserPrefix = "prod-ai-parser-"
)

// 模擬請求用的正式打包服務與任務服務資源名稱：資源名稱由 stack 名稱組成，打包服務與任務服務都是 Python 資源 stack (prod-photo-resources) 新增的函式。
const (
	// prodPackagerFunctionName 是正式打包服務函式的名稱。
	prodPackagerFunctionName = "prod-photo-resources-python-packager"
	// prodPackagerRoleName 是正式打包服務函式執行角色的名稱。
	prodPackagerRoleName = "prod-photo-resources-python-packager-role"
	// prodPackagerLogGroupName 是正式打包服務函式的日誌群組名稱。
	prodPackagerLogGroupName = "/aws/lambda/" + prodPackagerFunctionName
	// prodJobServiceFunctionName 是正式任務服務函式的名稱。
	prodJobServiceFunctionName = "prod-photo-resources-python-jobs"
	// prodJobServiceRoleName 是正式任務服務函式執行角色的名稱。
	prodJobServiceRoleName = "prod-photo-resources-python-jobs-role"
	// prodJobServiceLogGroupName 是正式任務服務函式的日誌群組名稱。
	prodJobServiceLogGroupName = "/aws/lambda/" + prodJobServiceFunctionName
	// prodPhotoResourcesPrefix 是正式執行角色管理 Python 資源 stack 新資源時用的名稱前綴 (不含結尾的萬用字元)。
	prodPhotoResourcesPrefix = "prod-photo-resources-"
)

// administratorPolicyArn 是 AWS 受管政策 AdministratorAccess 的 ARN，用來模擬「附加過大的政策」。
var administratorPolicyArn = makeArn("iam", "", "aws", "policy/AdministratorAccess")

// cloudFormationInlineTemplateLimit 是 CloudFormation 直接接收模板內容 (--template-body) 的上限，單位是位元組。
const cloudFormationInlineTemplateLimit = 51200

// immutableSubjectPrefix 組出規格範例的不可變 sub 前綴：repo:<擁有者>@<擁有者 ID>/<repo>@<repo ID>。
func immutableSubjectPrefix() string {
	return "repo:" + githubOwner + "@" + githubOwnerID + "/" + githubRepository + "@" + githubRepositoryID
}

// legacySubjectPrefix 組出舊的預設格式前綴：repo:<擁有者>/<repo> (沒有數字 ID，改名或同名 repo 都可能冒用)。
func legacySubjectPrefix() string {
	return "repo:" + githubOwner + "/" + githubRepository
}

// onlyTrustStatement 回傳角色信任政策唯一的一條 statement；不是剛好一條時讓測試立刻失敗。
func (b *bootstrap) onlyTrustStatement(t *testing.T, roleID string) statement {
	t.Helper()
	statements := b.trustStatements(t, roleID)
	if len(statements) != 1 {
		t.Fatalf("角色 %s 的信任政策必須剛好有一條 statement，實際有 %d 條", roleID, len(statements))
	}
	return statements[0]
}

// allowOnly 只留下 Allow 的 statement，用來確認「沒有任何允許」而不是「被 Deny 擋下」。
func allowOnly(statements []statement) []statement {
	var allows []statement
	for _, candidate := range statements {
		if candidate.Effect == "Allow" {
			allows = append(allows, candidate)
		}
	}
	return allows
}

// TestTemplateDefinesExactlyTheExpectedResources 確認模板剛好有九個預期的資源 (四個角色、一個權限邊界、四個 ECR repository)，
// 沒有多出沒有分類、沒有檢查過權限的資源。
func TestTemplateDefinesExactlyTheExpectedResources(t *testing.T) {
	b := loadBootstrap(t)
	want := map[string]string{
		prodDeployRoleID:          "AWS::IAM::Role",
		testDeployRoleID:          "AWS::IAM::Role",
		prodExecutionRoleID:       "AWS::IAM::Role",
		testExecutionRoleID:       "AWS::IAM::Role",
		permissionsBoundaryID:     "AWS::IAM::ManagedPolicy",
		prodEcrRepositoryID:       "AWS::ECR::Repository",
		prodGoEcrRepositoryID:     "AWS::ECR::Repository",
		testGoEcrRepositoryID:     "AWS::ECR::Repository",
		testPythonEcrRepositoryID: "AWS::ECR::Repository",
	}
	for _, logicalID := range slices.Sorted(maps.Keys(want)) {
		resource, found := b.tpl.Resources[logicalID]
		if !found {
			t.Errorf("模板缺少資源 %s", logicalID)
			continue
		}
		if resource.Type != want[logicalID] {
			t.Errorf("資源 %s 的類型應該是 %s，實際是 %s", logicalID, want[logicalID], resource.Type)
		}
	}
	for _, logicalID := range slices.Sorted(maps.Keys(b.tpl.Resources)) {
		if _, expected := want[logicalID]; !expected {
			t.Errorf("模板多了沒有預期的資源 %s (%s)：新增資源前要先決定它的刪除政策與權限範圍，再更新這項測試", logicalID, b.tpl.Resources[logicalID].Type)
		}
	}
}

// spectra-scenario: infrastructure-environments / Keep account resources when the account stack is deleted
//
// TestKeepAccountResourcesWhenAccountStackIsDeleted 檢查刪除政策分類表：三個 ECR repository (匯入的資源) 是 Retain，
// 角色、權限邊界與正式 Go 的 ECR repository (本 stack 新建的資源) 是 RetainExceptOnCreate，所有資源的 UpdateReplacePolicy 都是 Retain；
// 因此刪除 stack 或替換資源時，角色、邊界、repository 與其中的映像都還在 (新建的資源只有「建立當次失敗回滾」才會被刪除)。
func TestKeepAccountResourcesWhenAccountStackIsDeleted(t *testing.T) {
	b := loadBootstrap(t)
	want := map[string]string{
		prodEcrRepositoryID:       "Retain",
		prodGoEcrRepositoryID:     "RetainExceptOnCreate",
		testGoEcrRepositoryID:     "Retain",
		testPythonEcrRepositoryID: "Retain",
		prodDeployRoleID:          "RetainExceptOnCreate",
		testDeployRoleID:          "RetainExceptOnCreate",
		prodExecutionRoleID:       "RetainExceptOnCreate",
		testExecutionRoleID:       "RetainExceptOnCreate",
		permissionsBoundaryID:     "RetainExceptOnCreate",
	}
	for _, logicalID := range slices.Sorted(maps.Keys(b.tpl.Resources)) {
		resource := b.tpl.Resources[logicalID]
		wantDeletion, classified := want[logicalID]
		if !classified {
			t.Errorf("資源 %s (%s) 不在刪除政策分類表內，請補上分類", logicalID, resource.Type)
			continue
		}
		if resource.DeletionPolicy != wantDeletion {
			t.Errorf("資源 %s 的 DeletionPolicy 應該是 %s，實際是 %q", logicalID, wantDeletion, resource.DeletionPolicy)
		}
		if resource.UpdateReplacePolicy != "Retain" {
			t.Errorf("資源 %s 的 UpdateReplacePolicy 應該是 Retain (替換資源時不能刪掉舊的)，實際是 %q", logicalID, resource.UpdateReplacePolicy)
		}
	}
	for _, logicalID := range []string{prodEcrRepositoryID, prodGoEcrRepositoryID, testGoEcrRepositoryID, testPythonEcrRepositoryID} {
		emptyOnDelete, found := contract.Lookup(b.resource(t, logicalID).Properties, "EmptyOnDelete")
		if found && emptyOnDelete.Value != "false" {
			t.Errorf("ECR repository %s 不能設定 EmptyOnDelete：刪除 stack 時它會連映像一起刪除", logicalID)
		}
	}
}

// spectra-scenario: infrastructure-environments / Trust this repository by its immutable IDs
//
// TestDeploymentRolesTrustTheExistingOidcProvider 檢查模板不定義 OIDC provider，兩個部署角色都以 ${AWS::AccountId} 組成的 ARN
// 參照帳戶內既有的 provider，動作是 sts:AssumeRoleWithWebIdentity，並要求 audience 是 sts.amazonaws.com。
func TestDeploymentRolesTrustTheExistingOidcProvider(t *testing.T) {
	b := loadBootstrap(t)
	for _, logicalID := range slices.Sorted(maps.Keys(b.tpl.Resources)) {
		if resourceType := b.tpl.Resources[logicalID].Type; strings.Contains(resourceType, "OIDCProvider") {
			t.Errorf("模板不能定義 GitHub OIDC provider，資源 %s 的類型是 %s：provider 屬於另一個專案的 stack，這裡只參照它", logicalID, resourceType)
		}
	}

	wantProvider := makeArn("iam", "", testAccount, "oidc-provider/token.actions.githubusercontent.com")
	for _, roleID := range []string{prodDeployRoleID, testDeployRoleID} {
		t.Run(roleID, func(t *testing.T) {
			resource := b.resource(t, roleID)
			list, found := contract.Lookup(resource.Properties, "AssumeRolePolicyDocument", "Statement")
			if !found || list.Kind != yaml.SequenceNode || len(list.Content) != 1 {
				t.Fatalf("角色 %s 的信任政策必須剛好有一條 statement", roleID)
			}
			federated, found := contract.Lookup(list.Content[0], "Principal", "Federated")
			if !found {
				t.Fatalf("角色 %s 的信任政策沒有 Principal.Federated", roleID)
			}
			call, isCall := contract.AsIntrinsic(federated)
			if !isCall || call.Name != "Fn::Sub" || call.Args == nil ||
				!strings.Contains(call.Args.Value, "${AWS::AccountId}") || !strings.Contains(call.Args.Value, "${AWS::Partition}") {
				t.Errorf("角色 %s 的 provider ARN 必須用 !Sub 並以 ${AWS::Partition}、${AWS::AccountId} 組成，不能寫死", roleID)
			}

			trust := b.onlyTrustStatement(t, roleID)
			if trust.Effect != "Allow" {
				t.Errorf("角色 %s 的信任 statement 的 Effect 應該是 Allow，實際是 %q", roleID, trust.Effect)
			}
			if !slices.Equal(trust.Actions, []string{"sts:AssumeRoleWithWebIdentity"}) {
				t.Errorf("角色 %s 的信任動作應該只有 sts:AssumeRoleWithWebIdentity，實際是 %v", roleID, trust.Actions)
			}
			if len(trust.Principals) != 1 || !slices.Equal(trust.Principals["Federated"], []string{wantProvider}) {
				t.Errorf("角色 %s 只能信任帳戶內既有的 GitHub OIDC provider %s，實際的主體是 %v", roleID, wantProvider, trust.Principals)
			}
			if len(trust.Conditions) != 1 || len(trust.Conditions["StringEquals"]) != 2 {
				t.Fatalf("角色 %s 的信任條件必須只有 StringEquals 底下的 aud 與 sub 兩個條件鍵，實際是 %v", roleID, trust.Conditions)
			}
			audience := trust.Conditions["StringEquals"]["token.actions.githubusercontent.com:aud"]
			if !slices.Equal(audience, []string{"sts.amazonaws.com"}) {
				t.Errorf("角色 %s 要求的 audience 應該是 sts.amazonaws.com，實際是 %v", roleID, audience)
			}
		})
	}
}

// subjectCase 是一列「某個 OIDC 身分能不能擔任部署角色」的案例。
type subjectCase struct {
	// name 是案例的說明，同時當作子測試名稱。
	name string
	// subject 是 token 裡的 sub 宣告。
	subject string
	// audience 是 token 裡的 aud 宣告。
	audience string
	// prodAccepts 表示正式部署角色預期接受這個身分。
	prodAccepts bool
	// testAccepts 表示測試部署角色預期接受這個身分。
	testAccepts bool
}

// spectra-scenario: infrastructure-environments / Trust this repository by its immutable IDs / Subjects accepted by the deployment roles
//
// TestDeploymentRolesAcceptOnlyImmutableSubjects 確認參數檔的前綴是不可變格式 (擁有者與 repo 都帶數字 ID)，
// 正式部署角色只接受 <前綴>:environment:production，測試部署角色只接受 <前綴>:environment:test，
// 而且兩者都不接受舊的預設格式 repo:<擁有者>/<repo>:environment:production，也不接受別的環境、分支或其他 repo 的 ID。
func TestDeploymentRolesAcceptOnlyImmutableSubjects(t *testing.T) {
	b := loadBootstrap(t)
	prefix := immutableSubjectPrefix()
	if got := b.param(t, "GitHubSubjectPrefix"); got != prefix {
		t.Fatalf("參數檔的 GitHubSubjectPrefix 應該是 %s，實際是 %s", prefix, got)
	}

	for roleID, environment := range map[string]string{prodDeployRoleID: "production", testDeployRoleID: "test"} {
		trust := b.onlyTrustStatement(t, roleID)
		subjects := trust.Conditions["StringEquals"]["token.actions.githubusercontent.com:sub"]
		if !slices.Equal(subjects, []string{prefix + ":environment:" + environment}) {
			t.Errorf("角色 %s 的 sub 條件應該只有 %s:environment:%s，實際是 %v", roleID, prefix, environment, subjects)
		}
		for operator := range trust.Conditions {
			if operator != "StringEquals" {
				t.Errorf("角色 %s 的信任條件只能用 StringEquals (不用萬用字元)，實際出現 %s", roleID, operator)
			}
		}
	}

	// audience 是 OIDC token 正確的 audience，各案例都帶這個值，只改 sub。
	const audience = "sts.amazonaws.com"
	cases := []subjectCase{
		{name: "正式環境的不可變 sub", subject: prefix + ":environment:production", audience: audience, prodAccepts: true},
		{name: "測試環境的不可變 sub", subject: prefix + ":environment:test", audience: audience, testAccepts: true},
		{name: "正式環境的舊預設格式 sub", subject: legacySubjectPrefix() + ":environment:production", audience: audience},
		{name: "測試環境的舊預設格式 sub", subject: legacySubjectPrefix() + ":environment:test", audience: audience},
		{name: "其他 environment", subject: prefix + ":environment:staging", audience: audience},
		{name: "main 分支但沒有宣告 environment", subject: prefix + ":ref:refs/heads/main", audience: audience},
		{name: "environment 名稱後面多出字元", subject: prefix + ":environment:production:extra", audience: audience},
		{name: "repo ID 不同的同名 repo", subject: "repo:" + githubOwner + "@" + githubOwnerID + "/" + githubRepository + "@1207857579:environment:production", audience: audience},
		{name: "擁有者 ID 不同", subject: "repo:" + githubOwner + "@73574801/" + githubRepository + "@" + githubRepositoryID + ":environment:test", audience: audience},
		{name: "正式環境的 sub 但 audience 不對", subject: prefix + ":environment:production", audience: "https://github.com/" + githubOwner},
		{name: "測試環境的 sub 但 audience 不對", subject: prefix + ":environment:test", audience: "https://github.com/" + githubOwner},
	}
	roles := map[string]string{prodDeployRoleID: "正式部署角色", testDeployRoleID: "測試部署角色"}
	for _, c := range cases {
		for _, roleID := range []string{prodDeployRoleID, testDeployRoleID} {
			t.Run(c.name+"／"+roles[roleID], func(t *testing.T) {
				want := c.prodAccepts
				if roleID == testDeployRoleID {
					want = c.testAccepts
				}
				req := request{
					Action: "sts:AssumeRoleWithWebIdentity",
					Context: requestContext(
						"token.actions.githubusercontent.com:aud", c.audience,
						"token.actions.githubusercontent.com:sub", c.subject,
					),
				}
				got := evaluate(t, b.trustStatements(t, roleID), req).Allowed
				if got != want {
					t.Errorf("角色 %s 面對 sub=%s、aud=%s：預期 accepted=%t，實際 accepted=%t", roleID, c.subject, c.audience, want, got)
				}
			})
		}
	}
}

// testExecutionCases 列出測試執行角色的模擬請求：測試資源允許，正式資源、部署相關角色與其他專案的資源都拒絕。
func testExecutionCases(t *testing.T, b *bootstrap) []accessCase {
	t.Helper()
	prod := b.prod(t)
	if testAPIID == prod.apiID || otherAPIID == prod.apiID {
		t.Fatalf("測試用的假 API ID 不能和正式 API ID 相同")
	}
	boundary := b.ref(t, permissionsBoundaryID)
	otherBoundary := policyArn("/", "some-other-boundary")
	testRole := roleArn("/", testRoleName)
	testPolicy := policyArn("/", testPolicyName)
	goRepository := repositoryArn(b.param(t, "TestGoEcrRepositoryName"))
	pythonRepository := repositoryArn(b.param(t, "TestPythonEcrRepositoryName"))
	prodGoRepository := repositoryArn(b.param(t, "ProdGoEcrRepositoryName"))
	deployProd := roleArn("/", "naver-deploy-prod")
	deployTest := roleArn("/", "naver-deploy-test")
	execProd := roleArn("/", "naver-cfn-exec-prod")
	execTest := roleArn("/", "naver-cfn-exec-test")
	boundaryPolicy := policyArn("/", boundaryPolicyName)
	envTag := "aws:RequestTag/Environment"
	resourceTag := "aws:ResourceTag/Environment"

	return []accessCase{
		// Lambda 函式：只涵蓋 test- 開頭 (含帶版本的 ARN)。
		wantAllowed("更新測試函式的程式碼", "lambda:UpdateFunctionCode", lambdaArn(testFunctionName)),
		wantAllowed("更新帶版本的測試函式設定", "lambda:UpdateFunctionConfiguration", lambdaArn(testFunctionName+":1")),
		wantAllowed("替測試函式加上 API Gateway 呼叫權限", "lambda:AddPermission", lambdaArn(testFunctionName)),
		wantAllowed("讀取測試函式", "lambda:GetFunction", lambdaArn(testFunctionName)),
		wantImplicitDeny("更新其他專案的函式", "lambda:UpdateFunctionCode", lambdaArn(otherFunctionName)),

		// 建立角色與權限邊界：必須帶 naver-test-boundary，不能移除或換掉。
		wantAllowed("建立測試角色並附上權限邊界", "iam:CreateRole", testRole, "iam:PermissionsBoundary", boundary),
		wantExplicitDeny("建立測試角色但沒有附權限邊界", "iam:CreateRole", testRole),
		wantExplicitDeny("建立測試角色但附上別的邊界", "iam:CreateRole", testRole, "iam:PermissionsBoundary", otherBoundary),
		wantAllowed("設定測試角色的權限邊界為 naver-test-boundary", "iam:PutRolePermissionsBoundary", testRole, "iam:PermissionsBoundary", boundary),
		wantExplicitDeny("把測試角色的權限邊界換成別的政策", "iam:PutRolePermissionsBoundary", testRole, "iam:PermissionsBoundary", otherBoundary),
		wantExplicitDeny("設定權限邊界但沒有指定政策", "iam:PutRolePermissionsBoundary", testRole),
		wantExplicitDeny("移除測試角色的權限邊界", "iam:DeleteRolePermissionsBoundary", testRole),
		wantExplicitDeny("即使帶著正確邊界也不能移除邊界", "iam:DeleteRolePermissionsBoundary", testRole, "iam:PermissionsBoundary", boundary),

		// 測試角色與受管政策：只涵蓋 test- 開頭，附加的政策也只能是 test- 開頭的受管政策。
		wantAllowed("把測試角色交給 Lambda", "iam:PassRole", testRole, "iam:PassedToService", "lambda.amazonaws.com"),
		wantImplicitDeny("把測試角色交給 EC2", "iam:PassRole", testRole, "iam:PassedToService", "ec2.amazonaws.com"),
		wantImplicitDeny("交出測試角色時沒有指定服務", "iam:PassRole", testRole),
		wantAllowed("改寫測試角色的信任政策", "iam:UpdateAssumeRolePolicy", testRole),
		wantAllowed("附加測試受管政策 (目標角色已帶邊界)", "iam:AttachRolePolicy", testRole, "iam:PermissionsBoundary", boundary, "iam:PolicyARN", testPolicy),
		wantImplicitDeny("附加 AdministratorAccess (目標角色已帶邊界)", "iam:AttachRolePolicy", testRole, "iam:PermissionsBoundary", boundary, "iam:PolicyARN", administratorPolicyArn),
		wantImplicitDeny("附加正式受管政策 (目標角色已帶邊界)", "iam:AttachRolePolicy", testRole, "iam:PermissionsBoundary", boundary, "iam:PolicyARN", prod.policyArn()),
		wantImplicitDeny("把權限邊界政策當一般政策附加 (目標角色已帶邊界)", "iam:AttachRolePolicy", testRole, "iam:PermissionsBoundary", boundary, "iam:PolicyARN", boundaryPolicy),
		wantAllowed("建立測試受管政策的新版本", "iam:CreatePolicyVersion", testPolicy),
		wantImplicitDeny("改寫其他專案的角色", "iam:PutRolePolicy", roleArn("/", otherRoleName)),

		// 改寫測試角色的政策 (Put、Delete 內嵌政策與 Attach、Detach 受管政策) 時，目標角色必須已帶 naver-test-boundary：
		// 沒帶邊界或帶別的邊界 (例如帳戶內手動建立、沒有邊界的 test- 角色) 一律預設拒絕。
		// UpdateAssumeRolePolicy 與受管政策的版本動作不支援這個條件，所以前提是帳戶內不得存在沒有邊界的 test- 角色。
		wantAllowed("改寫已帶邊界的測試角色的內嵌政策", "iam:PutRolePolicy", testRole, "iam:PermissionsBoundary", boundary),
		wantAllowed("刪除已帶邊界的測試角色的內嵌政策", "iam:DeleteRolePolicy", testRole, "iam:PermissionsBoundary", boundary),
		wantAllowed("卸除已帶邊界的測試角色的受管政策", "iam:DetachRolePolicy", testRole, "iam:PermissionsBoundary", boundary, "iam:PolicyARN", testPolicy),
		wantImplicitDeny("改寫沒有邊界的測試角色的內嵌政策", "iam:PutRolePolicy", testRole),
		wantImplicitDeny("刪除沒有邊界的測試角色的內嵌政策", "iam:DeleteRolePolicy", testRole),
		wantImplicitDeny("附加測試受管政策到沒有邊界的測試角色", "iam:AttachRolePolicy", testRole, "iam:PolicyARN", testPolicy),
		wantImplicitDeny("卸除沒有邊界的測試角色的受管政策", "iam:DetachRolePolicy", testRole, "iam:PolicyARN", testPolicy),
		wantImplicitDeny("改寫帶別的邊界的測試角色的內嵌政策", "iam:PutRolePolicy", testRole, "iam:PermissionsBoundary", otherBoundary),
		wantImplicitDeny("刪除帶別的邊界的測試角色的內嵌政策", "iam:DeleteRolePolicy", testRole, "iam:PermissionsBoundary", otherBoundary),
		wantImplicitDeny("附加測試受管政策到帶別的邊界的測試角色", "iam:AttachRolePolicy", testRole, "iam:PermissionsBoundary", otherBoundary, "iam:PolicyARN", testPolicy),
		wantImplicitDeny("卸除帶別的邊界的測試角色的受管政策", "iam:DetachRolePolicy", testRole, "iam:PermissionsBoundary", otherBoundary, "iam:PolicyARN", testPolicy),
		wantImplicitDeny("以 AdministratorAccess 當作邊界的角色上改寫內嵌政策", "iam:PutRolePolicy", testRole, "iam:PermissionsBoundary", administratorPolicyArn),

		// S3 bucket：只涵蓋 test- 開頭 bucket 本身，不含物件。
		wantAllowed("更新測試 bucket 的版本控制", "s3:PutBucketVersioning", bucketArn(testBucketName)),
		wantAllowed("讀取測試 bucket 的生命週期設定", "s3:GetLifecycleConfiguration", bucketArn(testBucketName)),
		wantAllowed("刪除測試 bucket", "s3:DeleteBucket", bucketArn(testBucketName)),
		wantImplicitDeny("寫入測試 bucket 的物件", "s3:PutObject", objectArn(testBucketName, "jobs/a.json")),
		wantImplicitDeny("更新其他專案的 bucket", "s3:PutBucketVersioning", bucketArn(otherBucketName)),

		// 日誌群組與 secret。
		wantAllowed("建立測試日誌群組", "logs:CreateLogGroup", logGroupArn(testLogGroupName)),
		wantAllowed("設定測試日誌群組的保留天數", "logs:PutRetentionPolicy", logGroupArn(testLogGroupName)),
		wantAllowed("列出日誌群組", "logs:DescribeLogGroups", logGroupArn("*")),
		wantImplicitDeny("建立其他專案的日誌群組", "logs:CreateLogGroup", logGroupArn(otherLogGroupName)),
		// 匯入與漂移偵測時 CloudFormation 讀取日誌群組 (AWS::Logs::LogGroup 的讀取處理程序) 需要的動作：
		// 資料保護政策可以限定資源，索引政策與資源政策的列表動作不支援資源層級限定，只能用 *。
		wantAllowed("讀取測試日誌群組的資料保護政策", "logs:GetDataProtectionPolicy", logGroupArn(testLogGroupName)),
		wantAllowed("列出日誌群組的索引政策", "logs:DescribeIndexPolicies", "*"),
		wantAllowed("列出日誌群組的資源政策", "logs:DescribeResourcePolicies", "*"),
		wantImplicitDeny("讀取其他專案日誌群組的資料保護政策", "logs:GetDataProtectionPolicy", logGroupArn(otherLogGroupName)),
		wantExplicitDeny("讀取正式日誌群組的資料保護政策", "logs:GetDataProtectionPolicy", prod.logGroupArn()),
		wantAllowed("確認測試 secret 存在", "secretsmanager:DescribeSecret", secretArn(testSecretName)),
		wantImplicitDeny("讀取測試 secret 的內容", "secretsmanager:GetSecretValue", secretArn(testSecretName)),
		wantImplicitDeny("確認其他專案的 secret", "secretsmanager:DescribeSecret", secretArn(otherSecretName)),

		// API Gateway：HTTP API 與 stage 依標籤，路由與整合排除正式 API。
		wantAllowed("建立帶 Environment=test 標籤的 HTTP API", "apigateway:POST", apiArn("/apis"), envTag, "test"),
		wantImplicitDeny("建立沒有標籤的 HTTP API", "apigateway:POST", apiArn("/apis")),
		wantImplicitDeny("建立標籤是 prod 的 HTTP API", "apigateway:POST", apiArn("/apis"), envTag, "prod"),
		wantAllowed("建立帶測試標籤的 stage", "apigateway:POST", apiArn("/apis/"+testAPIID+"/stages"), envTag, "test"),
		wantImplicitDeny("建立沒有標籤的 stage", "apigateway:POST", apiArn("/apis/"+testAPIID+"/stages")),
		wantAllowed("修改帶測試標籤的 HTTP API", "apigateway:PATCH", apiArn("/apis/"+testAPIID), resourceTag, "test"),
		wantImplicitDeny("修改沒有標籤的 HTTP API", "apigateway:PATCH", apiArn("/apis/"+otherAPIID)),
		wantImplicitDeny("修改標籤是 prod 的 HTTP API", "apigateway:PATCH", apiArn("/apis/"+otherAPIID), resourceTag, "prod"),
		wantAllowed("刪除帶測試標籤的 stage", "apigateway:DELETE", apiArn("/apis/"+testAPIID+"/stages/test"), resourceTag, "test"),
		wantImplicitDeny("刪除沒有標籤的 stage", "apigateway:DELETE", apiArn("/apis/"+otherAPIID+"/stages/test")),
		wantAllowed("列出 HTTP API", "apigateway:GET", apiArn("/apis")),
		wantAllowed("建立任一 API 底下的路由", "apigateway:POST", apiArn("/apis/"+testAPIID+"/routes")),
		wantAllowed("刪除路由", "apigateway:DELETE", apiArn("/apis/"+testAPIID+"/routes/r1")),
		wantAllowed("修改整合", "apigateway:PATCH", apiArn("/apis/"+testAPIID+"/integrations/i1")),
		wantAllowed("建立 deployment", "apigateway:POST", apiArn("/apis/"+testAPIID+"/deployments")),
		wantExplicitDeny("修改正式 API (即使帶測試標籤)", "apigateway:PATCH", prod.api(""), resourceTag, "test"),
		wantExplicitDeny("讀取正式 API", "apigateway:GET", prod.api("")),
		wantExplicitDeny("建立正式 API 底下的路由", "apigateway:POST", prod.api("/routes")),
		wantExplicitDeny("刪除正式 API 底下的整合", "apigateway:DELETE", prod.api("/integrations/i1")),
		wantExplicitDeny("建立正式 API 底下的 stage (即使帶測試標籤)", "apigateway:POST", prod.api("/stages"), envTag, "test"),
		wantExplicitDeny("替正式 API 加上 Environment=test 標籤", "apigateway:POST", prod.apiTag(), envTag, "test"),

		// API Gateway 的標籤動作：建立 stage 時 CloudFormation 另外呼叫 TagResource，條件與建立相同；之後的標籤異動要資源已帶測試標籤。
		wantAllowed("建立 stage 時替它加上 Environment=test 標籤", "apigateway:TagResource", apiArn("/apis/"+testAPIID+"/stages"), envTag, "test"),
		wantAllowed("建立 HTTP API 時替它加上 Environment=test 標籤", "apigateway:TagResource", apiArn("/apis"), envTag, "test"),
		wantImplicitDeny("替 stage 加標籤但沒有帶標籤", "apigateway:TagResource", apiArn("/apis/"+testAPIID+"/stages")),
		wantImplicitDeny("替 stage 加標籤但標籤是 prod", "apigateway:TagResource", apiArn("/apis/"+testAPIID+"/stages"), envTag, "prod"),
		wantAllowed("替已帶測試標籤的 stage 加標籤", "apigateway:TagResource", apiArn("/apis/"+testAPIID+"/stages/test"), resourceTag, "test"),
		wantAllowed("替已帶測試標籤的 HTTP API 加標籤", "apigateway:TagResource", apiArn("/apis/"+testAPIID), resourceTag, "test"),
		wantAllowed("移除已帶測試標籤的 stage 的標籤", "apigateway:UntagResource", apiArn("/apis/"+testAPIID+"/stages/test"), resourceTag, "test"),
		wantImplicitDeny("替沒有標籤的 HTTP API 加標籤", "apigateway:TagResource", apiArn("/apis/"+otherAPIID)),
		wantImplicitDeny("替標籤是 prod 的 HTTP API 加標籤", "apigateway:TagResource", apiArn("/apis/"+otherAPIID), resourceTag, "prod"),
		wantImplicitDeny("移除沒有標籤的 HTTP API 的標籤", "apigateway:UntagResource", apiArn("/apis/"+otherAPIID)),
		wantExplicitDeny("替正式 API 加標籤 (即使帶測試標籤)", "apigateway:TagResource", prod.api(""), resourceTag, "test"),
		wantExplicitDeny("替正式 stage 加標籤 (即使帶測試標籤)", "apigateway:TagResource", prod.api("/stages/default"), resourceTag, "test"),
		wantExplicitDeny("建立正式 API 底下的 stage 時加標籤", "apigateway:TagResource", prod.api("/stages"), envTag, "test"),
		wantExplicitDeny("以標籤路徑替正式 API 加標籤", "apigateway:TagResource", prod.apiTag(), envTag, "test"),
		wantExplicitDeny("以未編碼的標籤路徑替正式 API 加標籤", "apigateway:TagResource", prod.apiTagUnencoded(), envTag, "test"),
		wantExplicitDeny("以標籤路徑移除正式 API 的標籤", "apigateway:UntagResource", prod.apiTag(), resourceTag, "test"),
		wantExplicitDeny("以未編碼的標籤路徑移除正式 API 的標籤", "apigateway:UntagResource", prod.apiTagUnencoded(), resourceTag, "test"),
		wantExplicitDeny("移除正式 stage 的標籤", "apigateway:UntagResource", prod.api("/stages/default"), resourceTag, "test"),

		// ECR：只能拉取兩個測試 repository 的映像。
		wantAllowed("拉取測試 Go 映像", "ecr:BatchGetImage", goRepository),
		wantAllowed("拉取測試 Python 映像的 layer", "ecr:GetDownloadUrlForLayer", pythonRepository),
		wantImplicitDeny("推送測試映像", "ecr:PutImage", goRepository),
		wantExplicitDeny("拉取正式映像", "ecr:BatchGetImage", repositoryArn(prod.repository)),
		wantImplicitDeny("拉取其他專案的映像", "ecr:BatchGetImage", repositoryArn(otherRepositoryName)),

		// 明確拒絕正式資源：函式、Lambda 角色、兩個受管政策、bucket 與物件、日誌群組。
		wantExplicitDeny("更新正式函式", "lambda:UpdateFunctionCode", prod.functionArn()),
		wantExplicitDeny("替正式函式加權限 (帶版本的 ARN)", "lambda:AddPermission", lambdaArn(prod.function+":1")),
		wantExplicitDeny("改寫正式 Lambda 角色", "iam:AttachRolePolicy", prod.roleArn(), "iam:PolicyARN", administratorPolicyArn),
		wantExplicitDeny("把正式 Lambda 角色交給 Lambda", "iam:PassRole", prod.roleArn(), "iam:PassedToService", "lambda.amazonaws.com"),
		wantExplicitDeny("改寫正式 S3 權限政策", "iam:CreatePolicyVersion", prod.policyArn()),
		wantExplicitDeny("改寫正式日誌權限政策", "iam:CreatePolicyVersion", prod.basicPolicyArn()),
		wantExplicitDeny("更新正式 bucket 的設定", "s3:PutBucketVersioning", bucketArn(prod.bucket)),
		wantExplicitDeny("寫入正式 bucket 的物件", "s3:PutObject", objectArn(prod.bucket, "jobs/a.json")),
		wantExplicitDeny("修改正式日誌群組", "logs:PutRetentionPolicy", prod.logGroupArn()),

		// 正式 Go 解析器 (prod-ai-parser-*)：測試角色的範圍只有 test- 開頭，本來就碰不到，沒有明確拒絕，由預設拒絕擋下。
		wantImplicitDeny("更新正式 Go 函式", "lambda:UpdateFunctionCode", lambdaArn(prodAiParserFunctionName)),
		wantImplicitDeny("替正式 Go 函式加權限", "lambda:AddPermission", lambdaArn(prodAiParserFunctionName)),
		wantImplicitDeny("把正式 Go 角色交給 Lambda", "iam:PassRole", roleArn("/", prodAiParserRoleName), "iam:PassedToService", "lambda.amazonaws.com"),
		wantImplicitDeny("改寫正式 Go 角色的內嵌政策 (帶邊界)", "iam:PutRolePolicy", roleArn("/", prodAiParserRoleName), "iam:PermissionsBoundary", boundary),
		wantImplicitDeny("修改正式 Go 日誌群組", "logs:PutRetentionPolicy", logGroupArn(prodAiParserLogGroupName)),
		wantImplicitDeny("拉取正式 Go 映像", "ecr:BatchGetImage", prodGoRepository),

		// 正式打包服務 (prod-photo-resources-*)：測試角色的範圍只有 test- 開頭，同樣沒有明確拒絕，由預設拒絕擋下。
		wantImplicitDeny("更新正式打包服務函式", "lambda:UpdateFunctionCode", lambdaArn(prodPackagerFunctionName)),
		wantImplicitDeny("把正式打包服務角色交給 Lambda", "iam:PassRole", roleArn("/", prodPackagerRoleName), "iam:PassedToService", "lambda.amazonaws.com"),
		wantImplicitDeny("改寫正式打包服務角色的內嵌政策 (帶邊界)", "iam:PutRolePolicy", roleArn("/", prodPackagerRoleName), "iam:PermissionsBoundary", boundary),
		wantImplicitDeny("修改正式打包服務日誌群組", "logs:PutRetentionPolicy", logGroupArn(prodPackagerLogGroupName)),

		// 正式任務服務 (prod-photo-resources-*)：同樣不在測試角色的 test- 範圍內，由預設拒絕擋下。
		wantImplicitDeny("更新正式任務服務函式", "lambda:UpdateFunctionCode", lambdaArn(prodJobServiceFunctionName)),
		wantImplicitDeny("把正式任務服務角色交給 Lambda", "iam:PassRole", roleArn("/", prodJobServiceRoleName), "iam:PassedToService", "lambda.amazonaws.com"),
		wantImplicitDeny("改寫正式任務服務角色的內嵌政策 (帶邊界)", "iam:PutRolePolicy", roleArn("/", prodJobServiceRoleName), "iam:PermissionsBoundary", boundary),
		wantImplicitDeny("修改正式任務服務日誌群組", "logs:PutRetentionPolicy", logGroupArn(prodJobServiceLogGroupName)),

		// 明確拒絕修改部署角色、執行角色與權限邊界政策。
		wantExplicitDeny("改寫正式部署角色", "iam:PutRolePolicy", deployProd),
		wantExplicitDeny("改寫測試部署角色的信任政策", "iam:UpdateAssumeRolePolicy", deployTest),
		wantExplicitDeny("改寫正式執行角色", "iam:PutRolePolicy", execProd),
		wantExplicitDeny("改寫測試執行角色自己", "iam:PutRolePolicy", execTest),
		wantExplicitDeny("以權限邊界建立名為 naver-deploy 的角色", "iam:CreateRole", roleArn("/", "naver-deploy-extra"), "iam:PermissionsBoundary", boundary),
		wantExplicitDeny("改寫權限邊界政策", "iam:CreatePolicyVersion", boundaryPolicy),
		wantExplicitDeny("刪除權限邊界政策", "iam:DeletePolicy", boundaryPolicy),
	}
}

// spectra-scenario: infrastructure-environments / Keep the test execution role away from production
//
// TestKeepTestExecutionRoleAwayFromProduction 以政策模擬檢查測試執行角色：只能管理 test- 開頭與 test/ 路徑的資源、
// 帶測試標籤的 HTTP API 與 stage、正式 API 以外的路由與整合；建立角色必須附權限邊界，不能刪除或換掉邊界；
// 並明確拒絕正式資源、正式 API、部署角色、執行角色與權限邊界政策，也碰不到帳戶內其他專案的資源。
func TestKeepTestExecutionRoleAwayFromProduction(t *testing.T) {
	b := loadBootstrap(t)
	statements := b.inlineStatements(t, testExecutionRoleID)
	runAccessCases(t, statements, testExecutionCases(t, b))
}

// prodExecutionCases 列出正式執行角色的模擬請求：只涵蓋以參數傳入的正式資源，其他資源一律拒絕。
func prodExecutionCases(t *testing.T, b *bootstrap) []accessCase {
	t.Helper()
	prod := b.prod(t)
	if testAPIID == prod.apiID || otherAPIID == prod.apiID {
		t.Fatalf("測試用的假 API ID 不能和正式 API ID 相同")
	}
	testRole := roleArn("/", testRoleName)
	boundary := b.ref(t, permissionsBoundaryID)
	boundaryPolicy := policyArn("/", boundaryPolicyName)
	prodRepository := repositoryArn(prod.repository)
	testRepository := repositoryArn(b.param(t, "TestGoEcrRepositoryName"))

	return []accessCase{
		// 正式函式：建立、更新、權限、Function URL 的移除與讀取。
		wantAllowed("更新正式函式的程式碼", "lambda:UpdateFunctionCode", prod.functionArn()),
		wantAllowed("更新正式函式的設定", "lambda:UpdateFunctionConfiguration", prod.functionArn()),
		wantAllowed("更新帶版本的正式函式", "lambda:UpdateFunctionConfiguration", lambdaArn(prod.function+":1")),
		wantAllowed("替正式函式加上 API Gateway 呼叫權限", "lambda:AddPermission", prod.functionArn()),
		wantAllowed("移除正式函式的資源政策", "lambda:RemovePermission", prod.functionArn()),
		wantAllowed("移除正式函式的 Function URL", "lambda:DeleteFunctionUrlConfig", prod.functionArn()),
		wantAllowed("讀取正式函式", "lambda:GetFunction", prod.functionArn()),
		wantImplicitDeny("呼叫正式函式", "lambda:InvokeFunction", prod.functionArn()),
		wantImplicitDeny("更新測試函式", "lambda:UpdateFunctionCode", lambdaArn(testFunctionName)),
		wantImplicitDeny("更新其他專案的函式", "lambda:UpdateFunctionCode", lambdaArn(otherFunctionName)),

		// 拉取映像。
		wantAllowed("拉取正式映像", "ecr:BatchGetImage", prodRepository),
		wantAllowed("拉取正式映像的 layer", "ecr:GetDownloadUrlForLayer", prodRepository),
		wantImplicitDeny("推送正式映像", "ecr:PutImage", prodRepository),
		wantImplicitDeny("拉取測試映像", "ecr:BatchGetImage", testRepository),
		wantImplicitDeny("拉取其他專案的映像", "ecr:BatchGetImage", repositoryArn(otherRepositoryName)),

		// 正式 Lambda 角色與兩個受管政策：只涵蓋參數傳入的名稱與路徑。
		wantAllowed("把正式 Lambda 角色交給 Lambda", "iam:PassRole", prod.roleArn(), "iam:PassedToService", "lambda.amazonaws.com"),
		wantImplicitDeny("把正式 Lambda 角色交給 EC2", "iam:PassRole", prod.roleArn(), "iam:PassedToService", "ec2.amazonaws.com"),
		wantAllowed("改寫正式角色的信任政策", "iam:UpdateAssumeRolePolicy", prod.roleArn()),
		wantAllowed("讀取正式角色", "iam:GetRole", prod.roleArn()),
		wantAllowed("附加正式 S3 權限政策", "iam:AttachRolePolicy", prod.roleArn(), "iam:PolicyARN", prod.policyArn()),
		wantAllowed("附加正式日誌權限政策", "iam:AttachRolePolicy", prod.roleArn(), "iam:PolicyARN", prod.basicPolicyArn()),
		wantImplicitDeny("附加 AdministratorAccess", "iam:AttachRolePolicy", prod.roleArn(), "iam:PolicyARN", administratorPolicyArn),
		wantImplicitDeny("附加測試受管政策", "iam:AttachRolePolicy", prod.roleArn(), "iam:PolicyARN", policyArn("/", testPolicyName)),
		wantImplicitDeny("改寫正式角色的內嵌政策", "iam:PutRolePolicy", prod.roleArn()),
		wantImplicitDeny("替正式角色設定權限邊界", "iam:PutRolePermissionsBoundary", prod.roleArn(), "iam:PermissionsBoundary", boundary),
		wantAllowed("建立正式 S3 權限政策的新版本", "iam:CreatePolicyVersion", prod.policyArn()),
		wantAllowed("刪除正式 S3 權限政策的舊版本", "iam:DeletePolicyVersion", prod.policyArn()),
		wantAllowed("建立正式日誌權限政策的新版本", "iam:CreatePolicyVersion", prod.basicPolicyArn()),
		wantImplicitDeny("改寫測試受管政策", "iam:CreatePolicyVersion", policyArn("/", testPolicyName)),
		wantImplicitDeny("改寫其他專案的角色", "iam:UpdateAssumeRolePolicy", roleArn("/", otherRoleName)),
		wantImplicitDeny("改寫測試角色", "iam:UpdateAssumeRolePolicy", testRole),

		// 正式 bucket：只涵蓋 bucket 本身，不能讀寫或刪除物件。
		wantAllowed("更新正式 bucket 的版本控制", "s3:PutBucketVersioning", bucketArn(prod.bucket)),
		wantAllowed("更新正式 bucket 的生命週期", "s3:PutLifecycleConfiguration", bucketArn(prod.bucket)),
		wantAllowed("讀取正式 bucket 的加密設定", "s3:GetEncryptionConfiguration", bucketArn(prod.bucket)),
		wantAllowed("讀取正式 bucket 的版本控制", "s3:GetBucketVersioning", bucketArn(prod.bucket)),
		wantImplicitDeny("讀取正式 bucket 的物件", "s3:GetObject", objectArn(prod.bucket, "jobs/a.json")),
		wantImplicitDeny("寫入正式 bucket 的物件", "s3:PutObject", objectArn(prod.bucket, "jobs/a.json")),
		wantImplicitDeny("刪除正式 bucket 的物件", "s3:DeleteObject", objectArn(prod.bucket, "jobs/a.json")),
		wantImplicitDeny("更新測試 bucket", "s3:PutBucketVersioning", bucketArn(testBucketName)),
		wantImplicitDeny("更新其他專案的 bucket", "s3:PutBucketVersioning", bucketArn(otherBucketName)),

		// 正式日誌群組。
		wantAllowed("設定正式日誌群組的保留天數", "logs:PutRetentionPolicy", prod.logGroupArn()),
		wantAllowed("列出日誌群組", "logs:DescribeLogGroups", logGroupArn("*")),
		wantImplicitDeny("修改測試日誌群組", "logs:PutRetentionPolicy", logGroupArn(testLogGroupName)),
		wantImplicitDeny("修改其他專案的日誌群組", "logs:PutRetentionPolicy", logGroupArn(otherLogGroupName)),
		// 匯入與漂移偵測時 CloudFormation 讀取日誌群組需要的動作 (同測試執行角色的說明)。
		wantAllowed("讀取正式日誌群組的資料保護政策", "logs:GetDataProtectionPolicy", prod.logGroupArn()),
		wantAllowed("列出日誌群組的索引政策", "logs:DescribeIndexPolicies", "*"),
		wantAllowed("列出日誌群組的資源政策", "logs:DescribeResourcePolicies", "*"),
		wantImplicitDeny("讀取測試日誌群組的資料保護政策", "logs:GetDataProtectionPolicy", logGroupArn(testLogGroupName)),
		wantImplicitDeny("讀取其他專案日誌群組的資料保護政策", "logs:GetDataProtectionPolicy", logGroupArn(otherLogGroupName)),

		// 正式 API：只涵蓋參數傳入的 API ID 與它的子資源，不能建立新的 API。
		wantAllowed("修改正式 API", "apigateway:PATCH", prod.api("")),
		wantAllowed("建立正式 API 底下的路由", "apigateway:POST", prod.api("/routes")),
		wantAllowed("刪除正式 API 底下的整合", "apigateway:DELETE", prod.api("/integrations/i1")),
		wantAllowed("修改正式 stage", "apigateway:PATCH", prod.api("/stages/default")),
		wantAllowed("替正式 API 加上標籤", "apigateway:POST", prod.apiTag()),
		wantAllowed("替正式 API 加標籤 (TagResource)", "apigateway:TagResource", prod.api("")),
		wantAllowed("替正式 stage 加標籤 (TagResource)", "apigateway:TagResource", prod.api("/stages/default")),
		wantAllowed("以標籤路徑替正式 API 加標籤 (TagResource)", "apigateway:TagResource", prod.apiTag()),
		// AWS 實際送出的標籤路徑是內層 ARN 編碼後的格式 (apiTag)；未編碼的案例 (apiTagUnencoded) 用來確認模板的樣式不依賴編碼。
		wantAllowed("以未編碼的標籤路徑替正式 API 加標籤 (TagResource)", "apigateway:TagResource", prod.apiTagUnencoded()),
		wantAllowed("以標籤路徑移除正式 API 的標籤 (UntagResource)", "apigateway:UntagResource", prod.apiTag()),
		wantAllowed("以未編碼的標籤路徑移除正式 API 的標籤 (UntagResource)", "apigateway:UntagResource", prod.apiTagUnencoded()),
		wantImplicitDeny("以標籤路徑替其他專案的 API 加標籤", "apigateway:TagResource", apiTagArn(otherAPIID)),
		wantImplicitDeny("以未編碼的標籤路徑替其他專案的 API 加標籤", "apigateway:TagResource", apiTagUnencodedArn(otherAPIID)),
		wantImplicitDeny("以標籤路徑移除其他專案的 API 的標籤", "apigateway:UntagResource", apiTagArn(otherAPIID)),
		wantImplicitDeny("以未編碼的標籤路徑移除其他專案的 API 的標籤", "apigateway:UntagResource", apiTagUnencodedArn(otherAPIID)),
		wantAllowed("移除正式 API 的標籤", "apigateway:UntagResource", prod.api("")),
		wantAllowed("移除正式 stage 的標籤", "apigateway:UntagResource", prod.api("/stages/default")),
		wantImplicitDeny("替其他專案的 API 加標籤", "apigateway:TagResource", apiArn("/apis/"+otherAPIID)),
		wantImplicitDeny("替其他專案的 stage 加標籤", "apigateway:TagResource", apiArn("/apis/"+otherAPIID+"/stages/default")),
		wantImplicitDeny("替測試 API 的 stage 加標籤 (即使帶測試標籤)", "apigateway:TagResource", apiArn("/apis/"+testAPIID+"/stages"), "aws:RequestTag/Environment", "test"),
		wantImplicitDeny("移除其他專案的 API 的標籤", "apigateway:UntagResource", apiArn("/apis/"+otherAPIID)),
		wantImplicitDeny("建立新的 HTTP API", "apigateway:POST", apiArn("/apis")),
		wantImplicitDeny("修改其他專案的 API", "apigateway:PATCH", apiArn("/apis/"+otherAPIID)),
		wantImplicitDeny("修改測試 API (即使帶測試標籤)", "apigateway:PATCH", apiArn("/apis/"+testAPIID), "aws:ResourceTag/Environment", "test"),

		// 明確拒絕修改部署角色、執行角色與權限邊界政策。
		wantExplicitDeny("改寫正式部署角色", "iam:PutRolePolicy", roleArn("/", "naver-deploy-prod")),
		wantExplicitDeny("改寫測試部署角色", "iam:UpdateAssumeRolePolicy", roleArn("/", "naver-deploy-test")),
		wantExplicitDeny("改寫正式執行角色自己", "iam:PutRolePolicy", roleArn("/", "naver-cfn-exec-prod")),
		wantExplicitDeny("改寫測試執行角色", "iam:PutRolePolicy", roleArn("/", "naver-cfn-exec-test")),
		wantExplicitDeny("把正式執行角色交給別人", "iam:PassRole", roleArn("/", "naver-cfn-exec-prod"), "iam:PassedToService", "lambda.amazonaws.com"),
		wantExplicitDeny("改寫權限邊界政策", "iam:CreatePolicyVersion", boundaryPolicy),
		wantExplicitDeny("刪除權限邊界政策", "iam:DeletePolicy", boundaryPolicy),
	}
}

// TestProductionExecutionRoleManagesOnlyParameterizedProductionResources 以政策模擬檢查正式執行角色：
// 只能管理以參數傳入的正式函式、Lambda 角色、兩個受管政策、bucket 本身 (不含物件)、日誌群組與正式 API ID 底下的資源，
// 附加的政策只能是那兩個受管政策，不涵蓋測試資源與帳戶內其他專案的資源，也沒有權限邊界相關的動作。
// 正式 Go 解析器與打包服務以名稱前綴限定的範圍，由 TestProductionExecutionRoleManagesGoParserByPrefix
// 與 TestProductionExecutionRoleManagesPhotoResourcesByPrefix 檢查。
func TestProductionExecutionRoleManagesOnlyParameterizedProductionResources(t *testing.T) {
	b := loadBootstrap(t)
	statements := b.inlineStatements(t, prodExecutionRoleID)
	runAccessCases(t, statements, prodExecutionCases(t, b))
}

// prodAiParserCases 列出正式執行角色對正式 Go 解析器 (stack prod-ai-parser) 的模擬請求：
// 函式、執行角色與日誌群組只涵蓋名稱以 prod-ai-parser- 開頭的資源，
// 其他前綴 (測試、前綴不是 prod-ai-parser- 與 prod-photo-resources- 的其他正式 stack、其他專案) 一律預設拒絕；
// prod-photo-resources- 開頭的資源由 prodPhotoResourcesCases 檢查。
func prodAiParserCases(t *testing.T, b *bootstrap) []accessCase {
	t.Helper()
	prod := b.prod(t)
	goFunction := lambdaArn(prodAiParserFunctionName)
	goRole := roleArn("/", prodAiParserRoleName)
	goLogGroup := logGroupArn(prodAiParserLogGroupName)
	boundary := b.ref(t, permissionsBoundaryID)
	prodGoRepository := repositoryArn(b.param(t, "ProdGoEcrRepositoryName"))
	testGoRepository := repositoryArn(b.param(t, "TestGoEcrRepositoryName"))
	lambdaOnly := "lambda.amazonaws.com"

	return []accessCase{
		// Go 函式：建立、更新、權限 (prod-api-gateway 的 AI 路由會對它加上或移除呼叫權限)、讀取與建立失敗時的回滾刪除。
		wantAllowed("建立正式 Go 函式", "lambda:CreateFunction", goFunction),
		wantAllowed("更新正式 Go 函式的程式碼", "lambda:UpdateFunctionCode", goFunction),
		wantAllowed("更新正式 Go 函式的設定", "lambda:UpdateFunctionConfiguration", goFunction),
		wantAllowed("更新帶版本的正式 Go 函式", "lambda:UpdateFunctionConfiguration", lambdaArn(prodAiParserFunctionName+":1")),
		wantAllowed("替正式 Go 函式加上 API Gateway 呼叫權限", "lambda:AddPermission", goFunction),
		wantAllowed("移除正式 Go 函式的 API Gateway 呼叫權限", "lambda:RemovePermission", goFunction),
		wantAllowed("讀取正式 Go 函式的資源政策", "lambda:GetPolicy", goFunction),
		wantAllowed("替正式 Go 函式加標籤", "lambda:TagResource", goFunction),
		wantAllowed("刪除正式 Go 函式", "lambda:DeleteFunction", goFunction),
		wantImplicitDeny("呼叫正式 Go 函式", "lambda:InvokeFunction", goFunction),
		wantImplicitDeny("替正式 Go 函式建立 Function URL", "lambda:CreateFunctionUrlConfig", goFunction),
		wantImplicitDeny("更新測試 Go 函式", "lambda:UpdateFunctionCode", lambdaArn(testAiParserFunctionName)),
		wantImplicitDeny("更新名稱只到 prod-ai-parser 沒有後面連字號的函式", "lambda:UpdateFunctionCode", lambdaArn("prod-ai-parser")),
		wantImplicitDeny("更新名稱像前綴但多了字元的函式", "lambda:UpdateFunctionCode", lambdaArn("prod-ai-parserx-go-photo-parser")),
		wantImplicitDeny("更新其他前綴的正式函式", "lambda:UpdateFunctionCode", lambdaArn("production-ai-parser-go-photo-parser")),
		// Python 資源 stack (prod-photo-resources) 的函式現在也以前綴放行 (範圍由 prodPhotoResourcesCases 檢查)；前綴以外的其他正式 stack 仍然預設拒絕。
		wantAllowed("更新 Python 資源 stack (prod-photo-resources-*) 的函式", "lambda:UpdateFunctionCode", lambdaArn("prod-photo-resources-python-photo-parser")),
		wantImplicitDeny("更新其他正式 stack (prod-photo-storage) 的函式", "lambda:UpdateFunctionCode", lambdaArn("prod-photo-storage-python-photo-parser")),
		wantImplicitDeny("更新其他正式 stack (prod-api-gateway) 的函式", "lambda:UpdateFunctionCode", lambdaArn("prod-api-gateway-python-handler")),
		wantImplicitDeny("更新其他專案的函式", "lambda:UpdateFunctionCode", lambdaArn(otherFunctionName)),

		// Go 執行角色：建立、信任政策、內嵌政策與讀取，交給 Lambda 要帶 iam:PassedToService；沒有受管政策與權限邊界的動作。
		wantAllowed("建立正式 Go 執行角色", "iam:CreateRole", goRole),
		wantAllowed("改寫正式 Go 執行角色的信任政策", "iam:UpdateAssumeRolePolicy", goRole),
		wantAllowed("改寫正式 Go 執行角色的內嵌政策", "iam:PutRolePolicy", goRole),
		wantAllowed("刪除正式 Go 執行角色的內嵌政策", "iam:DeleteRolePolicy", goRole),
		wantAllowed("替正式 Go 執行角色加標籤", "iam:TagRole", goRole),
		wantAllowed("刪除正式 Go 執行角色", "iam:DeleteRole", goRole),
		wantAllowed("把正式 Go 執行角色交給 Lambda", "iam:PassRole", goRole, "iam:PassedToService", lambdaOnly),
		wantImplicitDeny("把正式 Go 執行角色交給 EC2", "iam:PassRole", goRole, "iam:PassedToService", "ec2.amazonaws.com"),
		wantImplicitDeny("交出正式 Go 執行角色但沒有指定服務", "iam:PassRole", goRole),
		wantImplicitDeny("替正式 Go 執行角色附加 AdministratorAccess", "iam:AttachRolePolicy", goRole, "iam:PolicyARN", administratorPolicyArn),
		wantImplicitDeny("卸除正式 Go 執行角色的受管政策", "iam:DetachRolePolicy", goRole, "iam:PolicyARN", administratorPolicyArn),
		wantImplicitDeny("替正式 Go 執行角色設定權限邊界", "iam:PutRolePermissionsBoundary", goRole, "iam:PermissionsBoundary", boundary),
		wantImplicitDeny("改寫測試 Go 執行角色的內嵌政策", "iam:PutRolePolicy", roleArn("/", testAiParserRoleName)),
		wantImplicitDeny("把測試 Go 執行角色交給 Lambda", "iam:PassRole", roleArn("/", testAiParserRoleName), "iam:PassedToService", lambdaOnly),
		wantImplicitDeny("改寫其他專案的角色", "iam:PutRolePolicy", roleArn("/", otherRoleName)),
		wantImplicitDeny("把其他專案的角色交給 Lambda", "iam:PassRole", roleArn("/", otherRoleName), "iam:PassedToService", lambdaOnly),
		wantImplicitDeny("改寫帶路徑的同名前綴角色", "iam:PutRolePolicy", roleArn("/service-role/", prodAiParserRoleName)),

		// Go 日誌群組：建立、保留天數、標籤與資料保護政策，帶 :* 的日誌群組 ARN 也涵蓋；執行角色本身不寫日誌串流。
		wantAllowed("建立正式 Go 日誌群組", "logs:CreateLogGroup", goLogGroup),
		wantAllowed("建立正式 Go 日誌群組 (帶 :* 的 ARN)", "logs:CreateLogGroup", logGroupArn(prodAiParserLogGroupName+":*")),
		wantAllowed("設定正式 Go 日誌群組的保留天數", "logs:PutRetentionPolicy", goLogGroup),
		wantAllowed("刪除正式 Go 日誌群組", "logs:DeleteLogGroup", goLogGroup),
		wantAllowed("替正式 Go 日誌群組加標籤", "logs:TagResource", goLogGroup),
		wantImplicitDeny("寫入正式 Go 日誌串流", "logs:PutLogEvents", logGroupArn(prodAiParserLogGroupName+":log-stream:s1")),
		wantImplicitDeny("修改測試 Go 日誌群組", "logs:PutRetentionPolicy", logGroupArn(testAiParserLogGroupName)),
		wantImplicitDeny("修改其他專案的日誌群組", "logs:PutRetentionPolicy", logGroupArn(otherLogGroupName)),
		wantImplicitDeny("修改其他前綴的日誌群組", "logs:PutRetentionPolicy", logGroupArn("/aws/lambda/production-ai-parser-go-photo-parser")),

		// Go 映像：只能拉取正式 Go repository，不能推送或改它的 policy，也拿不到測試 repository 的映像。
		wantAllowed("拉取正式 Go 映像", "ecr:BatchGetImage", prodGoRepository),
		wantAllowed("拉取正式 Go 映像的 layer", "ecr:GetDownloadUrlForLayer", prodGoRepository),
		wantImplicitDeny("推送正式 Go 映像", "ecr:PutImage", prodGoRepository),
		wantImplicitDeny("改寫正式 Go repository 的 policy", "ecr:SetRepositoryPolicy", prodGoRepository),
		wantImplicitDeny("拉取測試 Go 映像", "ecr:BatchGetImage", testGoRepository),

		// 既有的 Python 資源仍照原樣被允許 (沒有因為加入 Go 範圍而改變)。
		wantAllowed("更新正式 Python 函式的程式碼", "lambda:UpdateFunctionCode", prod.functionArn()),
		wantAllowed("把正式 Python Lambda 角色交給 Lambda", "iam:PassRole", prod.roleArn(), "iam:PassedToService", lambdaOnly),
		wantAllowed("設定正式 Python 日誌群組的保留天數", "logs:PutRetentionPolicy", prod.logGroupArn()),
	}
}

// TestProductionExecutionRoleManagesGoParserByPrefix 以政策模擬檢查正式執行角色對正式 Go 解析器的範圍：
// 可管理名稱以 prod-ai-parser- 開頭的 Lambda 函式 (含 AddPermission 與 RemovePermission)、執行角色 (含內嵌政策與交給 Lambda)
// 與 /aws/lambda/prod-ai-parser-* 日誌群組，可拉取正式 Go 映像；
// 不涵蓋測試前綴、其他前綴與其他專案的資源，沒有 Function URL、受管政策、權限邊界與呼叫函式的動作。
func TestProductionExecutionRoleManagesGoParserByPrefix(t *testing.T) {
	b := loadBootstrap(t)
	statements := b.inlineStatements(t, prodExecutionRoleID)
	runAccessCases(t, statements, prodAiParserCases(t, b))
}

// prodPhotoResourcesCases 列出正式執行角色對 Python 資源 stack (prod-photo-resources) 新資源的模擬請求，以正式打包服務與正式任務服務為例：
// 函式、執行角色與日誌群組只涵蓋名稱以 prod-photo-resources- 開頭的資源 (比照 Go 解析器的 prod-ai-parser-)，
// 沒有連字號、前綴後面多了字元、前綴不同的名稱 (測試、其他正式 stack、其他專案) 一律預設拒絕。
// 任務服務 (prod-photo-resources-python-jobs) 與打包服務一樣只靠這個前綴放行，帳戶基礎模板不需要為它新增任何範圍。
func prodPhotoResourcesCases(t *testing.T, b *bootstrap) []accessCase {
	t.Helper()
	prod := b.prod(t)
	packagerFunction := lambdaArn(prodPackagerFunctionName)
	packagerRole := roleArn("/", prodPackagerRoleName)
	packagerLogGroup := logGroupArn(prodPackagerLogGroupName)
	jobServiceFunction := lambdaArn(prodJobServiceFunctionName)
	jobServiceRole := roleArn("/", prodJobServiceRoleName)
	jobServiceLogGroup := logGroupArn(prodJobServiceLogGroupName)
	boundary := b.ref(t, permissionsBoundaryID)
	lambdaOnly := "lambda.amazonaws.com"

	return []accessCase{
		// 打包服務函式：建立、更新、權限 (路由對它加上或移除呼叫權限)、讀取與建立失敗時的回滾刪除。
		wantAllowed("建立正式打包服務函式", "lambda:CreateFunction", packagerFunction),
		wantAllowed("更新正式打包服務函式的程式碼", "lambda:UpdateFunctionCode", packagerFunction),
		wantAllowed("更新正式打包服務函式的設定", "lambda:UpdateFunctionConfiguration", packagerFunction),
		wantAllowed("更新帶版本的正式打包服務函式", "lambda:UpdateFunctionConfiguration", lambdaArn(prodPackagerFunctionName+":1")),
		wantAllowed("替正式打包服務函式加上呼叫權限", "lambda:AddPermission", packagerFunction),
		wantAllowed("移除正式打包服務函式的呼叫權限", "lambda:RemovePermission", packagerFunction),
		wantAllowed("設定正式打包服務函式的並行上限", "lambda:PutFunctionConcurrency", packagerFunction),
		wantAllowed("讀取正式打包服務函式", "lambda:GetFunction", packagerFunction),
		wantAllowed("讀取正式打包服務函式的資源政策", "lambda:GetPolicy", packagerFunction),
		wantAllowed("列出正式打包服務函式的標籤", "lambda:ListTags", packagerFunction),
		wantAllowed("替正式打包服務函式加標籤", "lambda:TagResource", packagerFunction),
		wantAllowed("刪除正式打包服務函式", "lambda:DeleteFunction", packagerFunction),
		wantImplicitDeny("呼叫正式打包服務函式", "lambda:InvokeFunction", packagerFunction),
		wantImplicitDeny("替正式打包服務函式建立 Function URL", "lambda:CreateFunctionUrlConfig", packagerFunction),
		wantImplicitDeny("更新測試函式", "lambda:UpdateFunctionCode", lambdaArn(testFunctionName)),
		wantImplicitDeny("更新名稱只到 prod-photo-resources 沒有後面連字號的函式", "lambda:UpdateFunctionCode", lambdaArn("prod-photo-resources")),
		wantImplicitDeny("更新名稱像前綴但多了字元的函式", "lambda:UpdateFunctionCode", lambdaArn("prod-photo-resourcesx-python-packager")),
		wantImplicitDeny("更新其他前綴的正式函式", "lambda:UpdateFunctionCode", lambdaArn("production-photo-resources-python-packager")),
		wantImplicitDeny("更新其他正式 stack 的函式", "lambda:UpdateFunctionCode", lambdaArn("prod-photo-storage-python-packager")),
		wantImplicitDeny("更新其他專案的函式", "lambda:UpdateFunctionCode", lambdaArn(otherFunctionName)),

		// 打包服務執行角色：建立、信任政策、內嵌政策與讀取，交給 Lambda 要帶 iam:PassedToService；沒有受管政策與權限邊界的動作。
		wantAllowed("建立正式打包服務執行角色", "iam:CreateRole", packagerRole),
		wantAllowed("改寫正式打包服務執行角色的信任政策", "iam:UpdateAssumeRolePolicy", packagerRole),
		wantAllowed("改寫正式打包服務執行角色的內嵌政策", "iam:PutRolePolicy", packagerRole),
		wantAllowed("刪除正式打包服務執行角色的內嵌政策", "iam:DeleteRolePolicy", packagerRole),
		wantAllowed("替正式打包服務執行角色加標籤", "iam:TagRole", packagerRole),
		wantAllowed("讀取正式打包服務執行角色", "iam:GetRole", packagerRole),
		wantAllowed("列出正式打包服務執行角色的內嵌政策", "iam:ListRolePolicies", packagerRole),
		wantAllowed("讀取正式打包服務執行角色的內嵌政策", "iam:GetRolePolicy", packagerRole),
		wantAllowed("刪除正式打包服務執行角色", "iam:DeleteRole", packagerRole),
		wantAllowed("把正式打包服務執行角色交給 Lambda", "iam:PassRole", packagerRole, "iam:PassedToService", lambdaOnly),
		wantImplicitDeny("把正式打包服務執行角色交給 EC2", "iam:PassRole", packagerRole, "iam:PassedToService", "ec2.amazonaws.com"),
		wantImplicitDeny("交出正式打包服務執行角色但沒有指定服務", "iam:PassRole", packagerRole),
		wantImplicitDeny("替正式打包服務執行角色附加 AdministratorAccess", "iam:AttachRolePolicy", packagerRole, "iam:PolicyARN", administratorPolicyArn),
		wantImplicitDeny("卸除正式打包服務執行角色的受管政策", "iam:DetachRolePolicy", packagerRole, "iam:PolicyARN", administratorPolicyArn),
		wantImplicitDeny("替正式打包服務執行角色設定權限邊界", "iam:PutRolePermissionsBoundary", packagerRole, "iam:PermissionsBoundary", boundary),
		wantImplicitDeny("改寫測試角色的內嵌政策", "iam:PutRolePolicy", roleArn("/", testRoleName)),
		wantImplicitDeny("把測試角色交給 Lambda", "iam:PassRole", roleArn("/", testRoleName), "iam:PassedToService", lambdaOnly),
		wantImplicitDeny("改寫名稱只到 prod-photo-resources 沒有後面連字號的角色", "iam:PutRolePolicy", roleArn("/", "prod-photo-resources")),
		wantImplicitDeny("把名稱只到 prod-photo-resources 沒有後面連字號的角色交給 Lambda", "iam:PassRole", roleArn("/", "prod-photo-resources"), "iam:PassedToService", lambdaOnly),
		wantImplicitDeny("改寫名稱像前綴但多了字元的角色", "iam:PutRolePolicy", roleArn("/", "prod-photo-resourcesx-python-packager-role")),
		wantImplicitDeny("把名稱像前綴但多了字元的角色交給 Lambda", "iam:PassRole", roleArn("/", "prod-photo-resourcesx-python-packager-role"), "iam:PassedToService", lambdaOnly),
		wantImplicitDeny("改寫帶路徑的同名前綴角色", "iam:PutRolePolicy", roleArn("/service-role/", prodPackagerRoleName)),
		wantImplicitDeny("改寫其他專案的角色", "iam:PutRolePolicy", roleArn("/", otherRoleName)),
		wantImplicitDeny("把其他專案的角色交給 Lambda", "iam:PassRole", roleArn("/", otherRoleName), "iam:PassedToService", lambdaOnly),

		// 受管政策：打包服務的角色只用內嵌政策，所以 prod-photo-resources- 開頭的受管政策沒有任何放行。
		wantImplicitDeny("建立 prod-photo-resources- 開頭的受管政策", "iam:CreatePolicy", policyArn("/", "prod-photo-resources-python-packager-policy")),
		wantImplicitDeny("建立 prod-photo-resources- 開頭的受管政策的新版本", "iam:CreatePolicyVersion", policyArn("/", "prod-photo-resources-python-packager-policy")),

		// 打包服務日誌群組：建立、保留天數、標籤與資料保護政策，帶 :* 的日誌群組 ARN 也涵蓋；執行角色本身不寫日誌串流。
		wantAllowed("建立正式打包服務日誌群組", "logs:CreateLogGroup", packagerLogGroup),
		wantAllowed("建立正式打包服務日誌群組 (帶 :* 的 ARN)", "logs:CreateLogGroup", logGroupArn(prodPackagerLogGroupName+":*")),
		wantAllowed("設定正式打包服務日誌群組的保留天數", "logs:PutRetentionPolicy", packagerLogGroup),
		wantAllowed("刪除正式打包服務日誌群組", "logs:DeleteLogGroup", packagerLogGroup),
		wantAllowed("替正式打包服務日誌群組加標籤", "logs:TagResource", packagerLogGroup),
		wantAllowed("列出正式打包服務日誌群組的標籤", "logs:ListTagsForResource", packagerLogGroup),
		wantAllowed("讀取正式打包服務日誌群組的資料保護政策", "logs:GetDataProtectionPolicy", packagerLogGroup),
		wantImplicitDeny("寫入正式打包服務日誌串流", "logs:PutLogEvents", logGroupArn(prodPackagerLogGroupName+":log-stream:s1")),
		wantImplicitDeny("修改測試日誌群組", "logs:PutRetentionPolicy", logGroupArn(testLogGroupName)),
		wantImplicitDeny("修改名稱只到 prod-photo-resources 沒有後面連字號的日誌群組", "logs:PutRetentionPolicy", logGroupArn("/aws/lambda/prod-photo-resources")),
		wantImplicitDeny("修改名稱像前綴但多了字元的日誌群組", "logs:PutRetentionPolicy", logGroupArn("/aws/lambda/prod-photo-resourcesx-python-packager")),
		wantImplicitDeny("修改其他前綴的日誌群組", "logs:PutRetentionPolicy", logGroupArn("/aws/lambda/production-photo-resources-python-packager")),
		wantImplicitDeny("修改其他專案的日誌群組", "logs:PutRetentionPolicy", logGroupArn(otherLogGroupName)),

		// 任務服務函式 (prod-photo-resources-python-jobs)：只靠前綴放行，與打包服務同一組動作；建立、更新、讀取與建立失敗時的回滾刪除都可以，
		// 任務服務不接 API Gateway 路由，但前綴範圍涵蓋 AddPermission，所以不特別排除。
		wantAllowed("建立正式任務服務函式", "lambda:CreateFunction", jobServiceFunction),
		wantAllowed("更新正式任務服務函式的程式碼", "lambda:UpdateFunctionCode", jobServiceFunction),
		wantAllowed("更新正式任務服務函式的設定", "lambda:UpdateFunctionConfiguration", jobServiceFunction),
		wantAllowed("更新帶版本的正式任務服務函式", "lambda:UpdateFunctionConfiguration", lambdaArn(prodJobServiceFunctionName+":1")),
		wantAllowed("讀取正式任務服務函式", "lambda:GetFunction", jobServiceFunction),
		wantAllowed("替正式任務服務函式加標籤", "lambda:TagResource", jobServiceFunction),
		wantAllowed("刪除正式任務服務函式", "lambda:DeleteFunction", jobServiceFunction),
		wantImplicitDeny("呼叫正式任務服務函式", "lambda:InvokeFunction", jobServiceFunction),
		wantImplicitDeny("替正式任務服務函式建立 Function URL", "lambda:CreateFunctionUrlConfig", jobServiceFunction),
		wantImplicitDeny("更新名稱像任務服務前綴但多了字元的函式", "lambda:UpdateFunctionCode", lambdaArn("prod-photo-resourcesx-python-jobs")),
		wantImplicitDeny("更新其他正式 stack 的任務服務函式", "lambda:UpdateFunctionCode", lambdaArn("prod-photo-storage-python-jobs")),

		// 任務服務執行角色：建立、信任政策、內嵌政策與讀取，交給 Lambda 要帶 iam:PassedToService；沒有受管政策與權限邊界的動作。
		wantAllowed("建立正式任務服務執行角色", "iam:CreateRole", jobServiceRole),
		wantAllowed("改寫正式任務服務執行角色的信任政策", "iam:UpdateAssumeRolePolicy", jobServiceRole),
		wantAllowed("改寫正式任務服務執行角色的內嵌政策", "iam:PutRolePolicy", jobServiceRole),
		wantAllowed("刪除正式任務服務執行角色的內嵌政策", "iam:DeleteRolePolicy", jobServiceRole),
		wantAllowed("替正式任務服務執行角色加標籤", "iam:TagRole", jobServiceRole),
		wantAllowed("讀取正式任務服務執行角色", "iam:GetRole", jobServiceRole),
		wantAllowed("讀取正式任務服務執行角色的內嵌政策", "iam:GetRolePolicy", jobServiceRole),
		wantAllowed("刪除正式任務服務執行角色", "iam:DeleteRole", jobServiceRole),
		wantAllowed("把正式任務服務執行角色交給 Lambda", "iam:PassRole", jobServiceRole, "iam:PassedToService", lambdaOnly),
		wantImplicitDeny("把正式任務服務執行角色交給 EC2", "iam:PassRole", jobServiceRole, "iam:PassedToService", "ec2.amazonaws.com"),
		wantImplicitDeny("交出正式任務服務執行角色但沒有指定服務", "iam:PassRole", jobServiceRole),
		wantImplicitDeny("替正式任務服務執行角色附加 AdministratorAccess", "iam:AttachRolePolicy", jobServiceRole, "iam:PolicyARN", administratorPolicyArn),
		wantImplicitDeny("替正式任務服務執行角色設定權限邊界", "iam:PutRolePermissionsBoundary", jobServiceRole, "iam:PermissionsBoundary", boundary),
		wantImplicitDeny("改寫名稱像前綴但多了字元的任務服務角色", "iam:PutRolePolicy", roleArn("/", "prod-photo-resourcesx-python-jobs-role")),
		wantImplicitDeny("改寫帶路徑的同名前綴任務服務角色", "iam:PutRolePolicy", roleArn("/service-role/", prodJobServiceRoleName)),
		wantImplicitDeny("建立 prod-photo-resources- 開頭的任務服務受管政策", "iam:CreatePolicy", policyArn("/", "prod-photo-resources-python-jobs-policy")),

		// 任務服務日誌群組：建立、保留天數、標籤與資料保護政策，帶 :* 的日誌群組 ARN 也涵蓋；執行角色本身不寫日誌串流。
		wantAllowed("建立正式任務服務日誌群組", "logs:CreateLogGroup", jobServiceLogGroup),
		wantAllowed("建立正式任務服務日誌群組 (帶 :* 的 ARN)", "logs:CreateLogGroup", logGroupArn(prodJobServiceLogGroupName+":*")),
		wantAllowed("設定正式任務服務日誌群組的保留天數", "logs:PutRetentionPolicy", jobServiceLogGroup),
		wantAllowed("刪除正式任務服務日誌群組", "logs:DeleteLogGroup", jobServiceLogGroup),
		wantAllowed("替正式任務服務日誌群組加標籤", "logs:TagResource", jobServiceLogGroup),
		wantImplicitDeny("寫入正式任務服務日誌串流", "logs:PutLogEvents", logGroupArn(prodJobServiceLogGroupName+":log-stream:s1")),
		wantImplicitDeny("修改名稱像前綴但多了字元的任務服務日誌群組", "logs:PutRetentionPolicy", logGroupArn("/aws/lambda/prod-photo-resourcesx-python-jobs")),

		// 既有的 Python 資源仍照原樣被允許 (沒有因為加入前綴範圍而改變)。
		wantAllowed("更新正式 Python 函式的程式碼", "lambda:UpdateFunctionCode", prod.functionArn()),
		wantAllowed("把正式 Python Lambda 角色交給 Lambda", "iam:PassRole", prod.roleArn(), "iam:PassedToService", lambdaOnly),
		wantAllowed("設定正式 Python 日誌群組的保留天數", "logs:PutRetentionPolicy", prod.logGroupArn()),
	}
}

// TestProductionExecutionRoleManagesPhotoResourcesByPrefix 以政策模擬檢查正式執行角色對 Python 資源 stack 新資源 (打包服務與任務服務) 的範圍：
// 可管理名稱以 prod-photo-resources- 開頭的 Lambda 函式 (含 AddPermission 與 RemovePermission)、執行角色 (含內嵌政策與交給 Lambda)
// 與 /aws/lambda/prod-photo-resources-* 日誌群組，所以正式任務服務 (prod-photo-resources-python-jobs) 的函式、角色與日誌群組不必另外放行；
// 名稱沒有連字號、前綴後面多了字元、前綴不同的資源，以及測試與其他專案的資源都預設拒絕，
// 沒有 Function URL、受管政策、權限邊界與呼叫函式的動作。
func TestProductionExecutionRoleManagesPhotoResourcesByPrefix(t *testing.T) {
	b := loadBootstrap(t)
	statements := b.inlineStatements(t, prodExecutionRoleID)
	runAccessCases(t, statements, prodPhotoResourcesCases(t, b))
}

// mentionsAnyPrefix 判斷資源樣式是否含有任何一個名稱前綴 (比對時去掉結尾的連字號，
// 所以把前綴縮短成沒有連字號的樣式也會被認出來，交給後面的樣式比對擋下)。
func mentionsAnyPrefix(resource string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if strings.Contains(resource, strings.TrimSuffix(prefix, "-")) {
			return true
		}
	}
	return false
}

// prodPrefixedPatterns 回傳一個名稱前綴在正式執行角色裡應有的五種資源樣式：
// 函式、函式帶版本、角色、日誌群組與日誌群組帶串流，都以這個前綴開頭，萬用字元只在前綴之後。
func prodPrefixedPatterns(prefix string) []string {
	return []string{
		lambdaArn(prefix + "*"),
		lambdaArn(prefix + "*:*"),
		roleArn("/", prefix+"*"),
		logGroupArn("/aws/lambda/" + prefix + "*"),
		logGroupArn("/aws/lambda/" + prefix + "*:*"),
	}
}

// TestProductionExecutionRoleUsesPrefixWildcardsOnlyForTwoPrefixes 以結構檢查固定正式執行角色的萬用字元範圍：
// 允許的名稱前綴只有 prod-ai-parser- 與 prod-photo-resources-，含這兩個名稱的資源樣式剛好是各自的函式、函式帶版本、角色、日誌群組與日誌群組帶串流
// 五種樣式 (不能放寬成更短的前綴，也不能多出別的前綴)；
// 既有的 Python 資源仍逐一列名，不用萬用字元，只有帶版本或別名與日誌串流的 :* 結尾，以及 ListLogGroupsAndPolicies 的 * 例外 (API Gateway 由 API ID 限定)；
// 涵蓋這兩個前綴的 Allow 不含 Function URL、附加或卸除政策、權限邊界與呼叫函式的動作。
func TestProductionExecutionRoleUsesPrefixWildcardsOnlyForTwoPrefixes(t *testing.T) {
	b := loadBootstrap(t)
	allowedPrefixes := []string{prodAiParserPrefix, prodPhotoResourcesPrefix}
	forbiddenForPrefixed := []string{"FunctionUrl", "AttachRolePolicy", "DetachRolePolicy", "PermissionsBoundary", "InvokeFunction"}

	var gotPrefixed []string
	for _, allow := range allowOnly(b.inlineStatements(t, prodExecutionRoleID)) {
		touchesPrefixed := false
		for _, resource := range allow.Resources {
			switch {
			case mentionsAnyPrefix(resource, allowedPrefixes):
				touchesPrefixed = true
				if !slices.Contains(gotPrefixed, resource) {
					gotPrefixed = append(gotPrefixed, resource)
				}
			case resource == "*":
				if allow.Sid != "ListLogGroupsAndPolicies" {
					t.Errorf("statement %s 的資源是 *：只有 ListLogGroupsAndPolicies (列表動作不支援資源層級限定) 可以用", allow.Sid)
				}
			case strings.Contains(resource, ":apigateway:"):
				// API Gateway 的範圍由參數傳入的 API ID 限定，樣式由其他案例檢查。
			case strings.Contains(resource, "*"):
				if !strings.HasSuffix(resource, ":*") || strings.Contains(strings.TrimSuffix(resource, ":*"), "*") {
					t.Errorf("statement %s 的資源 %s 使用了萬用字元：只有 prod-ai-parser- 與 prod-photo-resources- 兩個前綴可以用，既有的 Python 資源必須逐一列名，只有帶版本、別名與日誌串流的 :* 結尾可以例外", allow.Sid, resource)
				}
			}
		}
		if !touchesPrefixed {
			continue
		}
		for _, action := range allow.Actions {
			for _, forbidden := range forbiddenForPrefixed {
				if strings.Contains(action, forbidden) {
					t.Errorf("statement %s 涵蓋前綴範圍的資源，卻允許了 %s：前綴範圍不含 Function URL、附加或卸除政策、權限邊界與呼叫函式的動作", allow.Sid, action)
				}
			}
		}
	}

	wantPrefixed := slices.Concat(prodPrefixedPatterns(prodAiParserPrefix), prodPrefixedPatterns(prodPhotoResourcesPrefix))
	if got, want := slices.Sorted(slices.Values(gotPrefixed)), slices.Sorted(slices.Values(wantPrefixed)); !slices.Equal(got, want) {
		t.Errorf("正式執行角色以前綴涵蓋的資源樣式必須剛好是 %q，實際是 %q", want, got)
	}
}

// TestProductionExecutionRoleGrantsPhotoResourcesPrefixOnlyInFourPlaces 確認 prod-photo-resources- 前綴只出現在正式執行角色的四個地方：
// 函式管理 (含帶版本的 :*)、iam:PassRole (只能交給 lambda.amazonaws.com)、角色管理 (含 iam:PutRolePolicy 與 iam:DeleteRolePolicy)、
// 日誌群組管理 (含 :*)，各自涵蓋的資源樣式也剛好是預期的那幾種；
// 部署角色、測試執行角色與權限邊界都不提到這個前綴。
func TestProductionExecutionRoleGrantsPhotoResourcesPrefixOnlyInFourPlaces(t *testing.T) {
	b := loadBootstrap(t)
	marker := strings.TrimSuffix(prodPhotoResourcesPrefix, "-")
	statements := b.inlineStatements(t, prodExecutionRoleID)

	want := map[string][]string{
		"ManageProdPrefixedFunctions": {lambdaArn(prodPhotoResourcesPrefix + "*"), lambdaArn(prodPhotoResourcesPrefix + "*:*")},
		"PassProdRolesToLambda":       {roleArn("/", prodPhotoResourcesPrefix+"*")},
		"ManageProdPrefixedRoles":     {roleArn("/", prodPhotoResourcesPrefix+"*")},
		"ManageProdLogGroup":          {logGroupArn("/aws/lambda/" + prodPhotoResourcesPrefix + "*"), logGroupArn("/aws/lambda/" + prodPhotoResourcesPrefix + "*:*")},
	}
	got := map[string][]string{}
	for _, allow := range allowOnly(statements) {
		for _, resource := range allow.Resources {
			if strings.Contains(resource, marker) {
				got[allow.Sid] = append(got[allow.Sid], resource)
			}
		}
	}
	for _, resources := range got {
		slices.Sort(resources)
	}
	for _, resources := range want {
		slices.Sort(resources)
	}
	if !maps.EqualFunc(got, want, func(left, right []string) bool { return slices.Equal(left, right) }) {
		t.Errorf("%s 前綴只能出現在這四條 statement，且各自的資源樣式必須剛好是 %v，實際是 %v", prodPhotoResourcesPrefix, want, got)
	}

	for _, allow := range allowOnly(statements) {
		switch allow.Sid {
		case "PassProdRolesToLambda":
			if !slices.Equal(allow.Actions, []string{"iam:PassRole"}) {
				t.Errorf("statement %s 的動作必須只有 iam:PassRole，實際是 %v", allow.Sid, allow.Actions)
			}
			if service := allow.Conditions["StringEquals"]["iam:PassedToService"]; len(allow.Conditions) != 1 || len(allow.Conditions["StringEquals"]) != 1 || !slices.Equal(service, []string{"lambda.amazonaws.com"}) {
				t.Errorf("statement %s 只能把角色交給 lambda.amazonaws.com：條件必須剛好是 StringEquals 的 iam:PassedToService，實際是 %v", allow.Sid, allow.Conditions)
			}
		case "ManageProdPrefixedRoles":
			for _, action := range []string{"iam:PutRolePolicy", "iam:DeleteRolePolicy"} {
				if !slices.Contains(allow.Actions, action) {
					t.Errorf("statement %s 必須允許 %s (打包服務的角色只用內嵌政策)", allow.Sid, action)
				}
			}
		}
	}

	others := map[string][]statement{
		prodDeployRoleID:      b.inlineStatements(t, prodDeployRoleID),
		testDeployRoleID:      b.inlineStatements(t, testDeployRoleID),
		testExecutionRoleID:   b.inlineStatements(t, testExecutionRoleID),
		permissionsBoundaryID: b.boundaryStatements(t),
	}
	for _, name := range slices.Sorted(maps.Keys(others)) {
		for _, candidate := range others[name] {
			for _, resource := range candidate.Resources {
				if strings.Contains(resource, marker) {
					t.Errorf("%s 的 statement %s 提到了 %s：這個前綴只放行在正式執行角色，不改部署角色、測試執行角色與權限邊界", name, candidate.Sid, resource)
				}
			}
		}
	}
}

// eventInvokeConfigActions 是 CloudFormation 建立、更新與刪除非同步呼叫設定 (AWS::Lambda::EventInvokeConfig) 時用到的三個寫入動作；
// 讀取用的 lambda:GetFunctionEventInvokeConfig 由執行角色原本的 lambda:Get* 涵蓋，不在這裡檢查。
var eventInvokeConfigActions = []string{
	"lambda:PutFunctionEventInvokeConfig",
	"lambda:UpdateFunctionEventInvokeConfig",
	"lambda:DeleteFunctionEventInvokeConfig",
}

// spectra-scenario: infrastructure-environments / Let each execution role manage the settings of its own environment
// spectra-scenario: infrastructure-environments / Let each execution role manage the settings of its own environment / Requests per execution role
//
// TestExecutionRolesManageEventInvokeConfigInTheirOwnEnvironment 以政策模擬檢查兩個執行角色對非同步呼叫設定的範圍：
// spec 範例表「Requests per execution role」的六列，每一列對 eventInvokeConfigActions 的三個動作各模擬一次。
// 正式執行角色只能管理正式照片函式與 prod-ai-parser-、prod-photo-resources- 開頭的函式，測試執行角色只能管理 test- 開頭的函式，
// 兩者都涵蓋帶限定詞 ($LATEST) 的 ARN，對另一個環境的函式一律預設拒絕。
// 範例表之外另加一列：測試執行角色碰正式照片函式時，被 DenyProdResources 明確拒絕。
func TestExecutionRolesManageEventInvokeConfigInTheirOwnEnvironment(t *testing.T) {
	b := loadBootstrap(t)
	prod := b.prod(t)
	rows := []struct {
		// name 是這一列的說明，和動作名稱一起當作子測試名稱。
		name string
		// roleID 是執行角色在帳戶基礎模板裡的邏輯名稱。
		roleID string
		// functionArn 是請求作用的函式 ARN (可以帶限定詞)。
		functionArn string
		// want 是三個動作預期的結果。
		want outcome
	}{
		// 以下六列對應 spec 範例表 (Requests per execution role) 的六列。
		{"正式執行角色管理正式照片函式", prodExecutionRoleID, prod.functionArn(), outcomeAllowed},
		{"正式執行角色管理帶 $LATEST 的正式打包服務函式", prodExecutionRoleID, lambdaArn(prodPackagerFunctionName + ":$LATEST"), outcomeAllowed},
		{"正式執行角色管理正式 Go 函式", prodExecutionRoleID, lambdaArn(prodAiParserFunctionName), outcomeAllowed},
		{"正式執行角色管理測試任務服務函式", prodExecutionRoleID, lambdaArn(testJobServiceFunctionName), outcomeImplicitDeny},
		{"測試執行角色管理帶 $LATEST 的測試任務服務函式", testExecutionRoleID, lambdaArn(testJobServiceFunctionName + ":$LATEST"), outcomeAllowed},
		{"測試執行角色管理正式任務服務函式", testExecutionRoleID, lambdaArn(prodJobServiceFunctionName), outcomeImplicitDeny},
		// 範例表之外：正式照片函式在測試執行角色的 DenyProdResources 裡，所以是明確拒絕。
		{"測試執行角色管理正式照片函式", testExecutionRoleID, prod.functionArn(), outcomeExplicitDeny},
	}

	cases := map[string][]accessCase{}
	for _, row := range rows {
		for _, action := range eventInvokeConfigActions {
			cases[row.roleID] = append(cases[row.roleID], accessCase{
				name:    row.name + " (" + action + ")",
				request: request{Action: action, Resource: row.functionArn, Context: requestContext()},
				want:    row.want,
			})
		}
	}
	for _, roleID := range []string{prodExecutionRoleID, testExecutionRoleID} {
		t.Run(roleID, func(t *testing.T) {
			runAccessCases(t, b.inlineStatements(t, roleID), cases[roleID])
		})
	}
}

// TestProdGoEcrRepositoryHasItsOwnName 確認正式 Go 映像 repository 的名稱不是 test- 開頭，也不和另外三個 repository 重複
// (名稱寫在參數檔，重複時匯入或建立會失敗，或兩個元件的映像混在同一個 repository)。
func TestProdGoEcrRepositoryHasItsOwnName(t *testing.T) {
	b := loadBootstrap(t)
	name := b.param(t, "ProdGoEcrRepositoryName")
	if strings.HasPrefix(name, "test-") {
		t.Errorf("正式 Go repository 的名稱不能以 test- 開頭 (那是測試資源的前綴)")
	}
	for _, other := range []string{"ProdEcrRepositoryName", "TestGoEcrRepositoryName", "TestPythonEcrRepositoryName"} {
		if name == b.param(t, other) {
			t.Errorf("正式 Go repository 的名稱與參數 %s 重複", other)
		}
	}
}

// deployEnvironment 是一個環境的部署角色檢查範圍。
type deployEnvironment struct {
	// name 是環境的說明，同時當作子測試名稱。
	name string
	// roleID 是這個環境部署角色的邏輯名稱。
	roleID string
	// stackPrefix 是這個環境 stack 名稱的前綴 (prod 或 test)。
	stackPrefix string
	// otherStackPrefix 是另一個環境 stack 名稱的前綴。
	otherStackPrefix string
	// lookalikeStack 是名稱像這個環境前綴、但不是以「前綴加連字號」開頭的 stack，部署角色不能碰它。
	lookalikeStack string
	// executionRoleID 是這個環境執行角色的邏輯名稱。
	executionRoleID string
	// otherExecutionRoleID 是另一個環境執行角色的邏輯名稱。
	otherExecutionRoleID string
	// repositoryIDs 是這個環境 ECR repository 的邏輯名稱。
	repositoryIDs []string
	// otherRepositoryIDs 是另一個環境 ECR repository 的邏輯名稱。
	otherRepositoryIDs []string
}

// deployEnvironments 列出兩個環境的部署角色檢查範圍。
func deployEnvironments() []deployEnvironment {
	return []deployEnvironment{
		{
			name: "正式部署角色", roleID: prodDeployRoleID, stackPrefix: "prod", otherStackPrefix: "test", lookalikeStack: "production-photo-resources",
			executionRoleID: prodExecutionRoleID, otherExecutionRoleID: testExecutionRoleID,
			repositoryIDs: []string{prodEcrRepositoryID, prodGoEcrRepositoryID}, otherRepositoryIDs: []string{testGoEcrRepositoryID, testPythonEcrRepositoryID},
		},
		{
			name: "測試部署角色", roleID: testDeployRoleID, stackPrefix: "test", otherStackPrefix: "prod", lookalikeStack: "testing-photo-resources",
			executionRoleID: testExecutionRoleID, otherExecutionRoleID: prodExecutionRoleID,
			repositoryIDs: []string{testGoEcrRepositoryID, testPythonEcrRepositoryID}, otherRepositoryIDs: []string{prodEcrRepositoryID, prodGoEcrRepositoryID},
		},
	}
}

// deployCases 列出一個部署角色的模擬請求：只能操作自己環境前綴的 stack、自己環境的 repository 與執行角色。
func deployCases(t *testing.T, b *bootstrap, env deployEnvironment) []accessCase {
	t.Helper()
	ownExecution := b.attribute(t, env.executionRoleID, "Arn")
	otherExecution := b.attribute(t, env.otherExecutionRoleID, "Arn")
	var cases []accessCase

	for _, suffix := range []string{"photo-resources", "photo-storage", "ai-parser", "api-gateway"} {
		stack := stackArn(env.stackPrefix + "-" + suffix)
		cases = append(cases,
			wantAllowed("建立 "+env.stackPrefix+"-"+suffix+" 的變更集 (帶自己環境的執行角色)", "cloudformation:CreateChangeSet", stack, "cloudformation:RoleArn", ownExecution),
			wantImplicitDeny("建立 "+env.stackPrefix+"-"+suffix+" 的變更集但沒有指定執行角色", "cloudformation:CreateChangeSet", stack),
			wantImplicitDeny("建立 "+env.stackPrefix+"-"+suffix+" 的變更集但指定別的環境的執行角色", "cloudformation:CreateChangeSet", stack, "cloudformation:RoleArn", otherExecution),
			wantAllowed("執行 "+env.stackPrefix+"-"+suffix+" 的變更集", "cloudformation:ExecuteChangeSet", stack),
			wantAllowed("查看 "+env.stackPrefix+"-"+suffix+" 的變更集", "cloudformation:DescribeChangeSet", stack),
			wantAllowed("刪除 "+env.stackPrefix+"-"+suffix+" 的變更集", "cloudformation:DeleteChangeSet", stack),
			wantAllowed("查看 "+env.stackPrefix+"-"+suffix+" 的狀態", "cloudformation:DescribeStacks", stack),
			wantAllowed("查看 "+env.stackPrefix+"-"+suffix+" 的事件", "cloudformation:DescribeStackEvents", stack),
			// aws cloudformation deploy 更新既有 stack 前，會以 stack 名稱呼叫 GetTemplateSummary 讀取參數；
			// 2026-12-03 第一次以 OIDC 部署時缺少這個權限而失敗，所以在這裡固定下來。
			wantAllowed("讀取 "+env.stackPrefix+"-"+suffix+" 的模板摘要", "cloudformation:GetTemplateSummary", stack),
			wantImplicitDeny("不經變更集直接更新 "+env.stackPrefix+"-"+suffix, "cloudformation:UpdateStack", stack),
			wantImplicitDeny("不經變更集直接建立 "+env.stackPrefix+"-"+suffix, "cloudformation:CreateStack", stack),
			wantImplicitDeny("關閉 "+env.stackPrefix+"-"+suffix+" 的 termination protection", "cloudformation:UpdateTerminationProtection", stack),
		)
	}

	for _, name := range []string{env.otherStackPrefix + "-photo-resources", "naver-account-bootstrap", env.lookalikeStack, "x-media-downloader"} {
		stack := stackArn(name)
		cases = append(cases,
			wantImplicitDeny("執行 "+name+" 的變更集", "cloudformation:ExecuteChangeSet", stack),
			wantImplicitDeny("查看 "+name+" 的狀態", "cloudformation:DescribeStacks", stack),
			wantImplicitDeny("讀取 "+name+" 的模板摘要", "cloudformation:GetTemplateSummary", stack),
			wantImplicitDeny("建立 "+name+" 的變更集 (帶自己環境的執行角色)", "cloudformation:CreateChangeSet", stack, "cloudformation:RoleArn", ownExecution),
		)
	}

	cases = append(cases, wantAllowed("取得 ECR 授權權杖", "ecr:GetAuthorizationToken", "*"))
	for _, logicalID := range env.repositoryIDs {
		repository := b.attribute(t, logicalID, "Arn")
		for _, action := range []string{"ecr:BatchCheckLayerAvailability", "ecr:InitiateLayerUpload", "ecr:UploadLayerPart", "ecr:CompleteLayerUpload", "ecr:PutImage", "ecr:DescribeImages"} {
			cases = append(cases, wantAllowed("推送映像："+logicalID+" 的 "+action, action, repository))
		}
		for _, action := range []string{"ecr:BatchDeleteImage", "ecr:DeleteRepository", "ecr:SetRepositoryPolicy", "ecr:PutLifecyclePolicy", "ecr:PutImageTagMutability"} {
			cases = append(cases, wantImplicitDeny("不能管理 repository："+logicalID+" 的 "+action, action, repository))
		}
	}
	for _, logicalID := range env.otherRepositoryIDs {
		cases = append(cases, wantImplicitDeny("不能推送另一個環境的映像："+logicalID, "ecr:PutImage", b.attribute(t, logicalID, "Arn")))
	}
	cases = append(cases, wantImplicitDeny("不能推送其他專案的映像", "ecr:PutImage", repositoryArn(otherRepositoryName)))

	cases = append(cases,
		wantAllowed("把自己環境的執行角色交給 CloudFormation", "iam:PassRole", ownExecution, "iam:PassedToService", "cloudformation.amazonaws.com"),
		wantImplicitDeny("把自己環境的執行角色交給 Lambda", "iam:PassRole", ownExecution, "iam:PassedToService", "lambda.amazonaws.com"),
		wantImplicitDeny("交出自己環境的執行角色但沒有指定服務", "iam:PassRole", ownExecution),
		wantImplicitDeny("把另一個環境的執行角色交給 CloudFormation", "iam:PassRole", otherExecution, "iam:PassedToService", "cloudformation.amazonaws.com"),
		wantImplicitDeny("把部署角色交給 CloudFormation", "iam:PassRole", roleArn("/", "naver-deploy-prod"), "iam:PassedToService", "cloudformation.amazonaws.com"),
		wantImplicitDeny("把其他專案的角色交給 CloudFormation", "iam:PassRole", roleArn("/", otherRoleName), "iam:PassedToService", "cloudformation.amazonaws.com"),

		// 部署角色本身不能建立或修改任何資源。
		wantImplicitDeny("直接更新 Lambda 函式", "lambda:UpdateFunctionCode", lambdaArn(testFunctionName)),
		wantImplicitDeny("直接寫入 S3 物件", "s3:PutObject", objectArn(testBucketName, "a")),
		wantImplicitDeny("直接建立角色", "iam:CreateRole", roleArn("/", testRoleName)),
		wantImplicitDeny("直接附加政策", "iam:AttachRolePolicy", roleArn("/", testRoleName), "iam:PolicyARN", administratorPolicyArn),
	)
	return cases
}

// TestDeploymentRolesAreLimitedToTheirOwnEnvironment 以政策模擬檢查兩個部署角色：
// 只能操作自己環境前綴的 stack (建立變更集必須指定自己環境的執行角色)、推送自己環境的 ECR repository、
// 把自己環境的執行角色交給 CloudFormation；碰不到另一個環境、naver-account-bootstrap 與其他專案的資源，
// 也不能直接建立或修改資源。
func TestDeploymentRolesAreLimitedToTheirOwnEnvironment(t *testing.T) {
	b := loadBootstrap(t)
	for _, env := range deployEnvironments() {
		t.Run(env.name, func(t *testing.T) {
			runAccessCases(t, b.inlineStatements(t, env.roleID), deployCases(t, b, env))
		})
	}
}

// TestDeploymentRolesGrantOnlyDeploymentActions 確認兩個部署角色的 Allow 只有 CloudFormation、ECR 與 iam:PassRole 的明確動作，
// 沒有任何萬用字元動作 (例如 cloudformation:*)，避免日後不小心把權限放寬。
func TestDeploymentRolesGrantOnlyDeploymentActions(t *testing.T) {
	b := loadBootstrap(t)
	for _, roleID := range []string{prodDeployRoleID, testDeployRoleID} {
		for _, allow := range allowOnly(b.inlineStatements(t, roleID)) {
			for _, action := range allow.Actions {
				if strings.Contains(action, "*") {
					t.Errorf("角色 %s 的 statement %s 使用了萬用字元動作 %s，部署角色只能列出明確的動作", roleID, allow.Sid, action)
				}
				if !strings.HasPrefix(action, "cloudformation:") && !strings.HasPrefix(action, "ecr:") && action != "iam:PassRole" {
					t.Errorf("角色 %s 的 statement %s 允許了部署角色不該有的動作 %s", roleID, allow.Sid, action)
				}
			}
		}
	}
}

// spectra-scenario: infrastructure-environments / Block deletion of a production stack
//
// TestRolesCannotDeleteAnyStack 檢查四個角色 (兩個部署角色與兩個執行角色) 的權限：
// 沒有任何 Allow 允許 cloudformation:DeleteStack，並有明確的 Deny 擋下刪除 stack 的動作，也不能關閉 termination protection；
// 因此部署角色刪不掉正式 stack，正式 stack 只能由先關閉 termination protection 的操作者刪除。
func TestRolesCannotDeleteAnyStack(t *testing.T) {
	b := loadBootstrap(t)
	stacks := []string{"prod-photo-resources", "prod-photo-storage", "prod-ai-parser", "prod-api-gateway", "naver-account-bootstrap", "test-photo-resources", "test-photo-storage", "test-ai-parser", "test-api-gateway"}
	for _, roleID := range []string{prodDeployRoleID, testDeployRoleID, prodExecutionRoleID, testExecutionRoleID} {
		statements := b.inlineStatements(t, roleID)
		for _, stack := range stacks {
			t.Run(roleID+"／"+stack, func(t *testing.T) {
				for _, action := range []string{"cloudformation:DeleteStack", "cloudformation:DeleteStackInstances", "cloudformation:DeleteStackSet"} {
					req := request{Action: action, Resource: stackArn(stack)}
					if got := evaluate(t, statements, req); !got.ExplicitDeny {
						t.Errorf("角色 %s 必須明確拒絕 %s 作用在 stack %s，實際結果：允許=%t", roleID, action, stack, got.Allowed)
					}
					if got := evaluate(t, allowOnly(statements), req); got.Allowed {
						t.Errorf("角色 %s 的 Allow statement %q 允許了 %s：任何角色都不能有刪除 stack 的權限", roleID, got.MatchedSid, action)
					}
				}
				req := request{Action: "cloudformation:UpdateTerminationProtection", Resource: stackArn(stack)}
				if got := evaluate(t, statements, req); got.Allowed {
					t.Errorf("角色 %s 不能關閉 stack %s 的 termination protection，卻被 %q 允許", roleID, stack, got.MatchedSid)
				}
			})
		}
	}
}

// TestExecutionRolesHaveReadAccessForCloudFormation 確認兩個執行角色具備 CloudFormation 處理資源需要的讀取權限
// (Lambda、IAM、S3、日誌群組與 API Gateway 的 Get、List、Describe)，以及拉取自己環境映像的 ECR 權限，
// 但沒有推送映像的權限。
func TestExecutionRolesHaveReadAccessForCloudFormation(t *testing.T) {
	b := loadBootstrap(t)
	prod := b.prod(t)
	testRole := roleArn("/", testRoleName)
	testPolicy := policyArn("/", testPolicyName)
	goRepository := repositoryArn(b.param(t, "TestGoEcrRepositoryName"))
	prodRepository := repositoryArn(prod.repository)
	prodGoRepository := repositoryArn(b.param(t, "ProdGoEcrRepositoryName"))

	t.Run("正式執行角色", func(t *testing.T) {
		runAccessCases(t, b.inlineStatements(t, prodExecutionRoleID), []accessCase{
			wantAllowed("讀取正式函式", "lambda:GetFunction", prod.functionArn()),
			wantAllowed("讀取正式函式的資源政策", "lambda:GetPolicy", prod.functionArn()),
			wantAllowed("列出正式函式的標籤", "lambda:ListTags", prod.functionArn()),
			wantAllowed("讀取正式函式的 Function URL 設定", "lambda:GetFunctionUrlConfig", prod.functionArn()),
			wantAllowed("讀取正式角色", "iam:GetRole", prod.roleArn()),
			wantAllowed("列出正式角色附加的政策", "iam:ListAttachedRolePolicies", prod.roleArn()),
			wantAllowed("讀取正式受管政策", "iam:GetPolicy", prod.policyArn()),
			wantAllowed("讀取正式受管政策的版本", "iam:GetPolicyVersion", prod.policyArn()),
			wantAllowed("列出正式受管政策的版本", "iam:ListPolicyVersions", prod.basicPolicyArn()),
			wantAllowed("讀取正式 bucket 的 CORS", "s3:GetBucketCORS", bucketArn(prod.bucket)),
			wantAllowed("列出正式 bucket", "s3:ListBucket", bucketArn(prod.bucket)),
			wantAllowed("列出日誌群組", "logs:DescribeLogGroups", logGroupArn("*")),
			wantAllowed("列出正式日誌群組的標籤", "logs:ListTagsForResource", prod.logGroupArn()),
			wantAllowed("讀取正式日誌群組的資料保護政策", "logs:GetDataProtectionPolicy", prod.logGroupArn()),
			wantAllowed("列出日誌群組的索引政策", "logs:DescribeIndexPolicies", "*"),
			wantAllowed("列出日誌群組的資源政策", "logs:DescribeResourcePolicies", "*"),
			wantImplicitDeny("讀取其他專案日誌群組的資料保護政策", "logs:GetDataProtectionPolicy", logGroupArn(otherLogGroupName)),
			wantAllowed("讀取正式 API", "apigateway:GET", prod.api("")),
			wantAllowed("讀取正式 API 的路由", "apigateway:GET", prod.api("/routes")),
			wantAllowed("拉取正式映像", "ecr:BatchGetImage", prodRepository),
			wantImplicitDeny("推送正式映像", "ecr:InitiateLayerUpload", prodRepository),

			// 正式 Go 解析器 (prod-ai-parser-*) 的讀取：CloudFormation 的 Lambda、IAM 與日誌群組讀取處理程序，以及拉取 Go 映像。
			wantAllowed("讀取正式 Go 函式", "lambda:GetFunction", lambdaArn(prodAiParserFunctionName)),
			wantAllowed("讀取正式 Go 函式的資源政策", "lambda:GetPolicy", lambdaArn(prodAiParserFunctionName)),
			wantAllowed("列出正式 Go 函式的標籤", "lambda:ListTags", lambdaArn(prodAiParserFunctionName)),
			wantAllowed("讀取正式 Go 角色", "iam:GetRole", roleArn("/", prodAiParserRoleName)),
			wantAllowed("列出正式 Go 角色的內嵌政策", "iam:ListRolePolicies", roleArn("/", prodAiParserRoleName)),
			wantAllowed("讀取正式 Go 角色的內嵌政策", "iam:GetRolePolicy", roleArn("/", prodAiParserRoleName)),
			wantAllowed("列出正式 Go 角色附加的政策", "iam:ListAttachedRolePolicies", roleArn("/", prodAiParserRoleName)),
			wantAllowed("列出正式 Go 日誌群組的標籤", "logs:ListTagsForResource", logGroupArn(prodAiParserLogGroupName)),
			wantAllowed("讀取正式 Go 日誌群組的資料保護政策", "logs:GetDataProtectionPolicy", logGroupArn(prodAiParserLogGroupName)),
			wantAllowed("拉取正式 Go 映像", "ecr:BatchGetImage", prodGoRepository),
			wantImplicitDeny("推送正式 Go 映像", "ecr:InitiateLayerUpload", prodGoRepository),
			wantImplicitDeny("讀取測試 Go 函式", "lambda:GetFunction", lambdaArn(testAiParserFunctionName)),
			wantImplicitDeny("讀取測試 Go 角色", "iam:GetRole", roleArn("/", testAiParserRoleName)),
		})
	})
	t.Run("測試執行角色", func(t *testing.T) {
		runAccessCases(t, b.inlineStatements(t, testExecutionRoleID), []accessCase{
			wantAllowed("讀取測試函式", "lambda:GetFunction", lambdaArn(testFunctionName)),
			wantAllowed("讀取測試函式的資源政策", "lambda:GetPolicy", lambdaArn(testFunctionName)),
			wantAllowed("列出測試函式的標籤", "lambda:ListTags", lambdaArn(testFunctionName)),
			wantAllowed("讀取測試角色", "iam:GetRole", testRole),
			wantAllowed("列出測試角色附加的政策", "iam:ListAttachedRolePolicies", testRole),
			wantAllowed("列出測試角色的內嵌政策", "iam:ListRolePolicies", testRole),
			wantAllowed("讀取測試受管政策", "iam:GetPolicy", testPolicy),
			wantAllowed("列出測試受管政策的版本", "iam:ListPolicyVersions", testPolicy),
			wantAllowed("讀取測試 bucket 的 CORS", "s3:GetBucketCORS", bucketArn(testBucketName)),
			wantAllowed("列出測試 bucket", "s3:ListBucket", bucketArn(testBucketName)),
			wantAllowed("列出日誌群組", "logs:DescribeLogGroups", logGroupArn("*")),
			wantAllowed("列出測試日誌群組的標籤", "logs:ListTagsForResource", logGroupArn(testLogGroupName)),
			wantAllowed("讀取測試日誌群組的資料保護政策", "logs:GetDataProtectionPolicy", logGroupArn(testLogGroupName)),
			wantAllowed("列出日誌群組的索引政策", "logs:DescribeIndexPolicies", "*"),
			wantAllowed("列出日誌群組的資源政策", "logs:DescribeResourcePolicies", "*"),
			wantImplicitDeny("讀取其他專案日誌群組的資料保護政策", "logs:GetDataProtectionPolicy", logGroupArn(otherLogGroupName)),
			wantAllowed("列出 HTTP API", "apigateway:GET", apiArn("/apis")),
			wantAllowed("讀取帶測試標籤的 HTTP API", "apigateway:GET", apiArn("/apis/"+testAPIID), "aws:ResourceTag/Environment", "test"),
			wantAllowed("讀取路由", "apigateway:GET", apiArn("/apis/"+testAPIID+"/routes/r1")),
			wantAllowed("拉取測試映像", "ecr:BatchGetImage", goRepository),
			wantImplicitDeny("推送測試映像", "ecr:InitiateLayerUpload", goRepository),
		})
	})
}

// boundaryAllowedActions 是權限邊界唯一允許的動作清單，也就是測試 Lambda 執行時真正需要的動作：
// 讀寫與列出測試 bucket 的物件、清除未完成的分段上傳、寫入自己的日誌串流、自呼叫，以及讀取測試 secret。
var boundaryAllowedActions = []string{
	"s3:GetObject",
	"s3:PutObject",
	"s3:AbortMultipartUpload",
	"s3:ListBucket",
	"logs:CreateLogStream",
	"logs:PutLogEvents",
	"lambda:InvokeFunction",
	"secretsmanager:GetSecretValue",
}

// TestPermissionsBoundaryAllowsOnlyTestLambdaRuntimeActions 檢查權限邊界政策：
// 本身是獨立的客戶受管政策 naver-test-boundary，只涵蓋測試 Lambda 執行時需要的權限
// (test- 開頭的 bucket 物件、函式自呼叫、test/ 底下的 secret、/aws/lambda/test-* 日誌串流的寫入)；
// 不含 API Gateway (管理 API 的權限只在測試執行角色上)、日誌群組的建立與任何 IAM、sts 權限。
func TestPermissionsBoundaryAllowsOnlyTestLambdaRuntimeActions(t *testing.T) {
	b := loadBootstrap(t)
	prod := b.prod(t)
	resource := b.resource(t, permissionsBoundaryID)
	name, found := contract.Lookup(resource.Properties, "ManagedPolicyName")
	if !found || b.text(t, name) != boundaryPolicyName {
		t.Errorf("權限邊界政策的 ManagedPolicyName 必須是 %s", boundaryPolicyName)
	}
	for _, attached := range []string{"Roles", "Users", "Groups", "Path"} {
		if _, found := contract.Lookup(resource.Properties, attached); found {
			t.Errorf("權限邊界政策不能設定 %s：它必須是不附加到任何身分、路徑為預設值 / 的獨立政策，執行角色才能以 policy/%s 的 ARN 參照它", attached, boundaryPolicyName)
		}
	}
	if got, want := b.ref(t, permissionsBoundaryID), policyArn("/", boundaryPolicyName); got != want {
		t.Errorf("權限邊界政策的 ARN 應該是 %s，實際是 %s", want, got)
	}

	// 結構檢查：邊界允許的動作必須「剛好」是 boundaryAllowedActions 這份清單，不多也不少。
	// 只比對服務前綴的話，有人在邊界加入 s3:PutBucketPolicy、logs:DeleteLogGroup 這類管理動作也不會失敗，
	// 所以逐一比對明確的動作名稱；要增加動作時，必須同時修改這份清單並說明測試 Lambda 為什麼需要它。
	statements := b.boundaryStatements(t)
	var gotActions []string
	for _, allow := range allowOnly(statements) {
		for _, action := range allow.Actions {
			if strings.Contains(action, "*") {
				t.Errorf("權限邊界的 statement %s 使用了萬用字元動作 %s，邊界只能列出明確的動作", allow.Sid, action)
			}
			if !slices.Contains(gotActions, action) {
				gotActions = append(gotActions, action)
			}
		}
	}
	if got, want := slices.Sorted(slices.Values(gotActions)), slices.Sorted(slices.Values(boundaryAllowedActions)); !slices.Equal(got, want) {
		t.Errorf("權限邊界允許的動作必須剛好是測試 Lambda 執行時需要的 %q，實際是 %q", want, got)
	}

	requestTag := "aws:RequestTag/Environment"
	resourceTag := "aws:ResourceTag/Environment"
	runAccessCases(t, statements, []accessCase{
		wantAllowed("讀取測試 bucket 的物件", "s3:GetObject", objectArn(testBucketName, "jobs/a.json")),
		wantAllowed("寫入測試 bucket 的物件", "s3:PutObject", objectArn(testBucketName, "jobs/a.json")),
		wantAllowed("清除測試 bucket 未完成的分段上傳", "s3:AbortMultipartUpload", objectArn(testBucketName, "packages/a.zip")),
		wantAllowed("列出測試 bucket", "s3:ListBucket", bucketArn(testBucketName)),
		wantAllowed("測試函式自呼叫", "lambda:InvokeFunction", lambdaArn(testFunctionName)),
		wantAllowed("測試函式以帶版本的 ARN 自呼叫", "lambda:InvokeFunction", lambdaArn(testFunctionName+":1")),
		wantAllowed("寫入測試函式的日誌串流", "logs:PutLogEvents", logGroupArn(testLogGroupName+":log-stream:s1")),
		wantAllowed("建立測試函式的日誌串流", "logs:CreateLogStream", logGroupArn(testLogGroupName+":log-stream:s1")),
		wantAllowed("讀取測試 secret", "secretsmanager:GetSecretValue", secretArn(testSecretName)),

		wantImplicitDeny("讀取正式 bucket 的物件", "s3:GetObject", objectArn(prod.bucket, "jobs/a.json")),
		wantImplicitDeny("寫入其他專案的 bucket", "s3:PutObject", objectArn(otherBucketName, "a")),
		wantImplicitDeny("呼叫正式函式", "lambda:InvokeFunction", prod.functionArn()),
		wantImplicitDeny("呼叫其他專案的函式", "lambda:InvokeFunction", lambdaArn(otherFunctionName)),
		wantImplicitDeny("更新測試函式的程式碼", "lambda:UpdateFunctionCode", lambdaArn(testFunctionName)),
		wantImplicitDeny("寫入正式日誌群組", "logs:PutLogEvents", logGroupArn("/aws/lambda/"+prod.function+":log-stream:s1")),
		wantImplicitDeny("寫入其他專案的日誌群組", "logs:PutLogEvents", logGroupArn(otherLogGroupName+":log-stream:s1")),
		wantImplicitDeny("讀取其他專案的 secret", "secretsmanager:GetSecretValue", secretArn(otherSecretName)),
		wantImplicitDeny("讀取 test/ 以外的 secret", "secretsmanager:GetSecretValue", secretArn("prod/anthropic-AbCdEf")),
		wantImplicitDeny("建立角色", "iam:CreateRole", roleArn("/", testRoleName)),
		wantImplicitDeny("交出角色", "iam:PassRole", roleArn("/", testRoleName)),
		wantImplicitDeny("附加政策", "iam:AttachRolePolicy", roleArn("/", testRoleName)),
		wantImplicitDeny("擔任其他角色", "sts:AssumeRole", roleArn("/", "naver-deploy-prod")),
		wantImplicitDeny("操作 CloudFormation", "cloudformation:UpdateStack", stackArn("test-photo-resources")),
		wantImplicitDeny("操作 ECR", "ecr:PutImage", repositoryArn(b.param(t, "TestGoEcrRepositoryName"))),

		// 日誌群組由模板建立，測試 Lambda 的角色不需要也不能建立日誌群組。
		wantImplicitDeny("建立測試函式的日誌群組", "logs:CreateLogGroup", logGroupArn(testLogGroupName)),
		wantImplicitDeny("建立整個區域的日誌群組", "logs:CreateLogGroup", logGroupArn("*")),

		// API Gateway：邊界完全沒有這類權限 (管理 API 的權限只在測試執行角色上)，所有請求都是預設拒絕。
		wantImplicitDeny("建立帶 Environment=test 標籤的 HTTP API", "apigateway:POST", apiArn("/apis"), requestTag, "test"),
		wantImplicitDeny("建立沒有標籤的 HTTP API", "apigateway:POST", apiArn("/apis")),
		wantImplicitDeny("管理帶測試標籤的 HTTP API", "apigateway:PATCH", apiArn("/apis/"+testAPIID), resourceTag, "test"),
		wantImplicitDeny("讀取帶測試標籤的 HTTP API", "apigateway:GET", apiArn("/apis/"+testAPIID), resourceTag, "test"),
		wantImplicitDeny("建立帶測試標籤的 stage", "apigateway:POST", apiArn("/apis/"+testAPIID+"/stages"), requestTag, "test"),
		wantImplicitDeny("替 stage 加標籤", "apigateway:TagResource", apiArn("/apis/"+testAPIID+"/stages"), requestTag, "test"),
		wantImplicitDeny("替已帶測試標籤的 stage 加標籤", "apigateway:TagResource", apiArn("/apis/"+testAPIID+"/stages/test"), resourceTag, "test"),
		wantImplicitDeny("移除 stage 的標籤", "apigateway:UntagResource", apiArn("/apis/"+testAPIID+"/stages/test"), resourceTag, "test"),
		wantImplicitDeny("修改其他 API 的路由", "apigateway:POST", apiArn("/apis/"+otherAPIID+"/routes")),
		wantImplicitDeny("修改其他 API 的整合", "apigateway:PATCH", apiArn("/apis/"+otherAPIID+"/integrations/i1")),
		wantImplicitDeny("建立其他 API 的 deployment", "apigateway:POST", apiArn("/apis/"+otherAPIID+"/deployments")),
		wantImplicitDeny("修改正式 API (即使帶測試標籤)", "apigateway:PATCH", prod.api(""), resourceTag, "test"),
		wantImplicitDeny("建立正式 API 底下的路由", "apigateway:POST", prod.api("/routes")),
		wantImplicitDeny("替正式 API 加標籤", "apigateway:TagResource", prod.apiTag(), requestTag, "test"),
		wantImplicitDeny("以未編碼的標籤路徑替正式 API 加標籤", "apigateway:TagResource", prod.apiTagUnencoded(), requestTag, "test"),
	})
}

// repositoryExpectation 是一個 ECR repository 預期的設定 (盤點結果)。
type repositoryExpectation struct {
	// logicalID 是 repository 的邏輯名稱。
	logicalID string
	// nameParameter 是提供 repository 名稱的參數。
	nameParameter string
	// mutability 是標籤可變性 MUTABLE 或 IMMUTABLE。
	mutability string
	// scanOnPush 是推送時是否掃描，寫成 true 或 false。
	scanOnPush string
	// policyVersion 是 repository policy 的 Version：匯入的 repository 照盤點是 2008-10-17，新建的正式 Go repository 用目前的 2012-10-17。
	policyVersion string
}

// lifecyclePolicy 是 ECR 生命週期政策 JSON 的結構。
type lifecyclePolicy struct {
	// Rules 是規則清單。
	Rules []lifecycleRule `json:"rules"`
}

// lifecycleRule 是生命週期政策的一條規則。
type lifecycleRule struct {
	// RulePriority 是規則的優先順序，數字小的先評估。
	RulePriority int `json:"rulePriority"`
	// Description 是規則的說明。
	Description string `json:"description"`
	// Selection 是規則選取映像的條件。
	Selection lifecycleSelection `json:"selection"`
	// Action 是符合條件的映像要做的動作。
	Action lifecycleAction `json:"action"`
}

// lifecycleSelection 是生命週期規則選取映像的條件。
type lifecycleSelection struct {
	// TagStatus 是依標籤篩選的方式：tagged、untagged 或 any。
	TagStatus string `json:"tagStatus"`
	// TagPrefixList 是依標籤前綴篩選時的前綴清單。
	TagPrefixList []string `json:"tagPrefixList"`
	// TagPatternList 是依標籤樣式篩選時的樣式清單。
	TagPatternList []string `json:"tagPatternList"`
	// CountType 是計數方式，例如 imageCountMoreThan。
	CountType string `json:"countType"`
	// CountNumber 是計數的數量。
	CountNumber int `json:"countNumber"`
	// CountUnit 是依天數計數時的單位。
	CountUnit string `json:"countUnit"`
}

// lifecycleAction 是生命週期規則的動作。
type lifecycleAction struct {
	// Type 是動作類型，目前只有 expire。
	Type string `json:"type"`
}

// TestEcrRepositoriesMatchInventory 檢查三個匯入的 ECR repository 等於 prod-inventory.md 的盤點結果
// (名稱來自參數、標籤可變性、掃描、加密與 Lambda 自動產生的 repository policy)，
// 新建的正式 Go repository 比照測試 Go repository (標籤不可變、推送時掃描、同樣的 policy 與加密)，只有 policy 的 Version 用目前的 2012-10-17；
// 四個 repository 的生命週期都只保留最近 10 個映像：規則不依標籤篩選，所以正式的 <版號>-<commit> 與測試的 <commit>-<run_id>-<attempt> 標籤都適用。
func TestEcrRepositoriesMatchInventory(t *testing.T) {
	b := loadBootstrap(t)
	expectations := []repositoryExpectation{
		{logicalID: prodEcrRepositoryID, nameParameter: "ProdEcrRepositoryName", mutability: "MUTABLE", scanOnPush: "false", policyVersion: "2008-10-17"},
		{logicalID: prodGoEcrRepositoryID, nameParameter: "ProdGoEcrRepositoryName", mutability: "IMMUTABLE", scanOnPush: "true", policyVersion: "2012-10-17"},
		{logicalID: testGoEcrRepositoryID, nameParameter: "TestGoEcrRepositoryName", mutability: "IMMUTABLE", scanOnPush: "true", policyVersion: "2008-10-17"},
		{logicalID: testPythonEcrRepositoryID, nameParameter: "TestPythonEcrRepositoryName", mutability: "IMMUTABLE", scanOnPush: "true", policyVersion: "2008-10-17"},
	}
	for _, want := range expectations {
		t.Run(want.logicalID, func(t *testing.T) {
			resource := b.resource(t, want.logicalID)
			nameNode, _ := contract.Lookup(resource.Properties, "RepositoryName")
			if call, isCall := contract.AsIntrinsic(nameNode); !isCall || call.Name != "Ref" || call.Args == nil || call.Args.Value != want.nameParameter {
				t.Errorf("repository 的名稱必須是 !Ref %s (名稱寫在參數檔)", want.nameParameter)
			}
			scalar := func(path ...string) string {
				node, found := contract.Lookup(resource.Properties, path...)
				if !found {
					t.Errorf("repository %s 沒有屬性 %s", want.logicalID, strings.Join(path, "."))
					return ""
				}
				return b.text(t, node)
			}
			if got := scalar("ImageTagMutability"); got != want.mutability {
				t.Errorf("標籤可變性應該是 %s，實際是 %q", want.mutability, got)
			}
			if got := scalar("ImageScanningConfiguration", "ScanOnPush"); got != want.scanOnPush {
				t.Errorf("推送時掃描應該是 %s，實際是 %q", want.scanOnPush, got)
			}
			if got := scalar("EncryptionConfiguration", "EncryptionType"); got != "AES256" {
				t.Errorf("加密應該是 AES256，實際是 %q", got)
			}

			policyNode, _ := contract.Lookup(resource.Properties, "RepositoryPolicyText", "Version")
			if policyNode == nil || policyNode.Value != want.policyVersion {
				t.Errorf("repository policy 的 Version 應該是 %s (匯入的 repository 是 Lambda 自動產生的 2008-10-17，新建的是 2012-10-17)", want.policyVersion)
			}
			statements := b.repositoryStatements(t, want.logicalID)
			if len(statements) != 1 {
				t.Fatalf("repository policy 必須剛好有一條 statement，實際有 %d 條", len(statements))
			}
			policy := statements[0]
			wantActions := []string{"ecr:BatchGetImage", "ecr:DeleteRepositoryPolicy", "ecr:GetDownloadUrlForLayer", "ecr:GetRepositoryPolicy", "ecr:SetRepositoryPolicy"}
			gotActions := slices.Sorted(slices.Values(policy.Actions))
			if policy.Sid != "LambdaECRImageRetrievalPolicy" || policy.Effect != "Allow" || !slices.Equal(gotActions, wantActions) {
				t.Errorf("repository policy 的 Sid、Effect 與動作必須等於盤點結果 (LambdaECRImageRetrievalPolicy、Allow、%v)，實際是 %q、%q、%v", wantActions, policy.Sid, policy.Effect, gotActions)
			}
			if len(policy.Principals) != 1 || !slices.Equal(policy.Principals["Service"], []string{"lambda.amazonaws.com"}) {
				t.Errorf("repository policy 的主體必須只有 Service lambda.amazonaws.com，實際是 %v", policy.Principals)
			}
			wantSource := makeArn("lambda", testRegion, testAccount, "function:*")
			if len(policy.Conditions) != 1 || len(policy.Conditions["StringLike"]) != 1 || !slices.Equal(policy.Conditions["StringLike"]["aws:sourceArn"], []string{wantSource}) {
				t.Errorf("repository policy 的條件必須是 StringLike aws:sourceArn = %s，實際是 %v", wantSource, policy.Conditions)
			}

			lifecycleNode, found := contract.Lookup(resource.Properties, "LifecyclePolicy", "LifecyclePolicyText")
			if !found {
				t.Fatalf("repository 沒有生命週期政策 LifecyclePolicy.LifecyclePolicyText")
			}
			decoder := json.NewDecoder(strings.NewReader(b.text(t, lifecycleNode)))
			decoder.DisallowUnknownFields()
			var lifecycle lifecyclePolicy
			if err := decoder.Decode(&lifecycle); err != nil {
				t.Fatalf("生命週期政策不是預期的 JSON 結構：%v", err)
			}
			if len(lifecycle.Rules) != 1 {
				t.Fatalf("生命週期政策必須剛好有一條規則，實際有 %d 條", len(lifecycle.Rules))
			}
			rule := lifecycle.Rules[0]
			if rule.RulePriority != 1 || rule.Action.Type != "expire" {
				t.Errorf("生命週期規則的優先順序應該是 1、動作應該是 expire，實際是 %d、%q", rule.RulePriority, rule.Action.Type)
			}
			selection := rule.Selection
			if selection.TagStatus != "any" || len(selection.TagPrefixList) != 0 || len(selection.TagPatternList) != 0 {
				t.Errorf("生命週期規則必須用 tagStatus any 且不依標籤篩選，才適用 <版號>-<commit> 與 <commit>-<run_id>-<attempt> 兩種標籤；實際是 %+v", selection)
			}
			if selection.CountType != "imageCountMoreThan" || selection.CountNumber != 10 || selection.CountUnit != "" {
				t.Errorf("生命週期規則必須是 imageCountMoreThan 10 (保留最近 10 個映像)，實際是 %+v", selection)
			}
		})
	}
}

// expectedOutput 是一個預期的輸出：它的值必須是某個資源的 GetAtt。
type expectedOutput struct {
	// logicalID 是輸出取值的資源邏輯名稱。
	logicalID string
	// attribute 是輸出取值的屬性，例如 Arn 或 RepositoryUri。
	attribute string
}

// TestOutputsExposeRolesAndRepositories 確認模板輸出四個角色的 ARN 與四個 ECR repository 的網址，輸出的值都是對應資源的 GetAtt。
func TestOutputsExposeRolesAndRepositories(t *testing.T) {
	b := loadBootstrap(t)
	want := map[string]expectedOutput{
		"ProdDeployRoleArn":          {logicalID: prodDeployRoleID, attribute: "Arn"},
		"TestDeployRoleArn":          {logicalID: testDeployRoleID, attribute: "Arn"},
		"ProdExecutionRoleArn":       {logicalID: prodExecutionRoleID, attribute: "Arn"},
		"TestExecutionRoleArn":       {logicalID: testExecutionRoleID, attribute: "Arn"},
		"ProdEcrRepositoryUri":       {logicalID: prodEcrRepositoryID, attribute: "RepositoryUri"},
		"ProdGoEcrRepositoryUri":     {logicalID: prodGoEcrRepositoryID, attribute: "RepositoryUri"},
		"TestGoEcrRepositoryUri":     {logicalID: testGoEcrRepositoryID, attribute: "RepositoryUri"},
		"TestPythonEcrRepositoryUri": {logicalID: testPythonEcrRepositoryID, attribute: "RepositoryUri"},
	}
	for _, name := range slices.Sorted(maps.Keys(want)) {
		output, found := b.tpl.Outputs[name]
		if !found {
			t.Errorf("模板缺少輸出 %s", name)
			continue
		}
		call, isCall := contract.AsIntrinsic(output.Value)
		if !isCall || call.Name != "Fn::GetAtt" {
			t.Errorf("輸出 %s 的值必須是 !GetAtt", name)
			continue
		}
		resource, attribute, err := contract.GetAttParts(call)
		if err != nil {
			t.Errorf("輸出 %s 的 GetAtt 寫法有誤：%v", name, err)
			continue
		}
		if resource != want[name].logicalID || attribute != want[name].attribute {
			t.Errorf("輸出 %s 應該是 %s.%s，實際是 %s.%s", name, want[name].logicalID, want[name].attribute, resource, attribute)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(b.tpl.Outputs)) {
		if _, expected := want[name]; !expected {
			t.Errorf("模板多了沒有預期的輸出 %s", name)
		}
	}
}

// compileAllowedPattern 把參數的 AllowedPattern 編譯成正規表示式，而且錨定成「整個值都要符合」：
// CloudFormation 比對 AllowedPattern 時，整個值都必須符合規則，不是只要其中一段符合；
// 直接用 regexp.MatchString 會讓沒寫 ^ 與 $ 的規則誤放行只有一部分符合的值，所以包成 ^(?:規則)$ 再編譯。
// 規則本身有 | 時，外面的 (?:) 讓兩端的錨點套用在整個選擇上。規則寫錯時回傳編譯錯誤。
func compileAllowedPattern(pattern string) (*regexp.Regexp, error) {
	return regexp.Compile("^(?:" + pattern + ")$")
}

// TestAllowedPatternMatchesWholeValue 確認 compileAllowedPattern 編譯出來的規則要整個值都符合才算符合：
// 沒寫 ^ 與 $ 的規則，只有一部分符合的值不會放行；有 | 的規則兩端的選擇都要整個符合；本來就寫了 ^ 與 $ 的規則行為不變。
func TestAllowedPatternMatchesWholeValue(t *testing.T) {
	cases := []struct {
		// name 是案例的說明，同時當作子測試名稱。
		name string
		// pattern 是 AllowedPattern 的內容。
		pattern string
		// value 是要比對的值。
		value string
		// want 是預期的比對結果。
		want bool
	}{
		{"沒錨點的規則：整個值符合", "[a-z]+", "abc", true},
		{"沒錨點的規則：前面多出不符合的字元", "[a-z]+", "1abc", false},
		{"沒錨點的規則：後面多出不符合的字元", "[a-z]+", "abc!", false},
		{"含 | 的規則：左邊的選擇整個符合", "abc|xyz", "abc", true},
		{"含 | 的規則：右邊的選擇只有一部分符合", "abc|xyz", "xyzw", false},
		{"本來就有錨點的規則：符合", "^[0-9]{3}$", "123", true},
		{"本來就有錨點的規則：不符合", "^[0-9]{3}$", "1234", false},
		{"允許空字串的規則：空字串符合", "^$|^[a-z]+$", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pattern, err := compileAllowedPattern(c.pattern)
			if err != nil {
				t.Fatalf("規則 %q 編譯失敗：%v", c.pattern, err)
			}
			if got := pattern.MatchString(c.value); got != c.want {
				t.Errorf("規則 %q 比對 %q 應為 %t，實際是 %t", c.pattern, c.value, c.want, got)
			}
		})
	}
}

// TestParameterFileMatchesTemplateParameters 確認參數檔提供模板宣告的每個參數、沒有多出未宣告的參數，
// 每個值都符合該參數的 AllowedPattern 且不含萬用字元 (名稱會組成 IAM 的資源 ARN，帶入 * 會讓權限範圍變大)。
// 失敗訊息只指出參數名稱，不印出值 (正式 API ID 不在訊息中出現)。
func TestParameterFileMatchesTemplateParameters(t *testing.T) {
	b := loadBootstrap(t)
	declared := slices.Sorted(maps.Keys(b.tpl.Parameters))
	for _, name := range declared {
		if _, provided := b.params[name]; !provided {
			t.Errorf("參數檔缺少模板宣告的參數 %s (每次部署都要明確傳入參數檔)", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(b.params)) {
		if _, isDeclared := b.tpl.Parameters[name]; !isDeclared {
			t.Errorf("參數檔有模板沒有宣告的參數 %s", name)
		}
	}
	for _, name := range declared {
		value, provided := b.params[name]
		if !provided {
			continue
		}
		patternNode, found := contract.Lookup(b.tpl.Document, "Parameters", name, "AllowedPattern")
		if !found {
			t.Errorf("參數 %s 沒有 AllowedPattern：名稱類的參數必須限制可用字元", name)
			continue
		}
		pattern, err := compileAllowedPattern(patternNode.Value)
		if err != nil {
			t.Errorf("參數 %s 的 AllowedPattern 不是合法的正規表示式：%v", name, err)
			continue
		}
		if !pattern.MatchString(value) {
			t.Errorf("參數檔裡參數 %s 的值不符合它的 AllowedPattern (值不顯示在訊息中)", name)
		}
		if strings.ContainsAny(value, "*?") {
			t.Errorf("參數檔裡參數 %s 的值含有萬用字元 * 或 ?，會讓 IAM 的資源範圍變大", name)
		}
	}
}

// TestParameterFileMatchesProductionInventory 確認參數檔裡的公開名稱等於 prod-inventory.md 的盤點結果。
// 正式 API ID 不在這裡比對 (值只由 AllowedPattern 檢查，避免寫進測試程式)。
func TestParameterFileMatchesProductionInventory(t *testing.T) {
	b := loadBootstrap(t)
	want := map[string]string{
		"GitHubSubjectPrefix":                immutableSubjectPrefix(),
		"ProdPythonFunctionName":             "naver-blog-image-downloader",
		"ProdPythonRoleName":                 "naver-blog-image-downloader-role-cwz6415f",
		"ProdPythonRolePath":                 "/service-role/",
		"ProdPythonPolicyName":               "naver-blog-downloader-async-policy",
		"ProdPythonPolicyPath":               "/",
		"ProdPythonBasicExecutionPolicyName": "AWSLambdaBasicExecutionRole-e6407ae6-50c6-45de-9bdf-2ad32963a3e8",
		"ProdPythonBasicExecutionPolicyPath": "/service-role/",
		"ProdPhotoBucketName":                "naver-blog-download-jobs",
		"ProdEcrRepositoryName":              "naver-blog-image-downloader-lambda",
		"ProdGoEcrRepositoryName":            "prod-go-agent-photo-parser",
		"TestGoEcrRepositoryName":            "test-go-agent-photo-parser",
		"TestPythonEcrRepositoryName":        "test-python-photo-parser",
	}
	for _, name := range slices.Sorted(maps.Keys(want)) {
		if got := b.params[name]; got != want[name] {
			t.Errorf("參數檔的 %s 應該是 %q，實際是 %q", name, want[name], got)
		}
	}
}

// TestTemplateFitsInlineTemplateLimit 確認模板檔案不超過 51,200 位元組：
// aws cloudformation deploy 在沒有指定 --s3-bucket 時把模板直接送給 CloudFormation，超過這個上限會失敗；
// 註解與中文字 (一個字三個位元組) 都算在內，加註解前要先看還剩多少空間。
func TestTemplateFitsInlineTemplateLimit(t *testing.T) {
	b := loadBootstrap(t)
	info, err := os.Stat(b.templatePath)
	if err != nil {
		t.Fatalf("讀取模板檔案資訊失敗：%v", err)
	}
	if info.Size() > cloudFormationInlineTemplateLimit {
		t.Errorf("模板檔案有 %d 位元組，超過 CloudFormation 直接接收模板的上限 %d 位元組，請精簡註解或改用 --s3-bucket", info.Size(), cloudFormationInlineTemplateLimit)
	}
}

// TestIamDescriptionsOnlyUseCharactersIamAccepts 確認送到 IAM 的 Description (角色與受管政策)
// 只含 IAM 接受的字元：Tab、換行、空白到 ~ 的 ASCII，以及 Latin-1 的 ¡ 到 ÿ。
// 中文字不被接受 (cfn-lint 規則 E3031，部署時也會失敗)，所以 Description 用英文，中文說明寫成 YAML 註解。
func TestIamDescriptionsOnlyUseCharactersIamAccepts(t *testing.T) {
	b := loadBootstrap(t)
	for _, logicalID := range slices.Sorted(maps.Keys(b.tpl.Resources)) {
		resource := b.tpl.Resources[logicalID]
		if !strings.HasPrefix(resource.Type, "AWS::IAM::") {
			continue
		}
		node, found := contract.Lookup(resource.Properties, "Description")
		if !found {
			continue
		}
		for _, character := range b.text(t, node) {
			accepted := character == '\t' || character == '\n' || character == '\r' ||
				(character >= 0x20 && character <= 0x7E) || (character >= 0xA1 && character <= 0xFF)
			if !accepted {
				t.Errorf("資源 %s 的 Description 含有 IAM 不接受的字元 %q：請改用英文，中文說明寫成 YAML 註解", logicalID, character)
				break
			}
		}
	}
}

// TestLintIgnoresAreLimitedToKnownCases 確認以資源層級 Metadata 忽略 cfn-lint 規則的地方只有已知的幾處：
// 三個匯入的 ECR repository 只能忽略 W2511 (repository policy 的 Version 是盤點到的舊版本 2008-10-17，匯入必須照實重現)，
// 兩個執行角色只能忽略 W3037 (cfn-lint 的動作清單沒有 apigateway:TagResource 與 apigateway:UntagResource，
// 但 AWS 實際的授權錯誤使用這個動作名稱)；新建的正式 Go repository 用 2012-10-17，不忽略任何規則；
// 權限邊界已沒有 apigateway 動作，不再忽略 W3037，其他資源也不得忽略任何規則。
func TestLintIgnoresAreLimitedToKnownCases(t *testing.T) {
	b := loadBootstrap(t)
	want := map[string][]string{
		prodEcrRepositoryID:       {"W2511"},
		testGoEcrRepositoryID:     {"W2511"},
		testPythonEcrRepositoryID: {"W2511"},
		prodExecutionRoleID:       {"W3037"},
		testExecutionRoleID:       {"W3037"},
	}
	for _, logicalID := range slices.Sorted(maps.Keys(b.tpl.Resources)) {
		resource := b.tpl.Resources[logicalID]
		ignored, found := contract.Lookup(resource.Metadata, "cfn-lint", "config", "ignore_checks")
		wantRules, listed := want[logicalID]
		if !listed {
			if found {
				t.Errorf("資源 %s 不能忽略 cfn-lint 的規則：只有三個匯入的 ECR repository 與兩個執行角色有已知的理由可以忽略", logicalID)
			}
			continue
		}
		if !found || ignored.Kind != yaml.SequenceNode {
			t.Errorf("資源 %s 必須以 Metadata 的 cfn-lint ignore_checks 忽略 %v", logicalID, wantRules)
			continue
		}
		var rules []string
		for _, item := range ignored.Content {
			rules = append(rules, item.Value)
		}
		if !slices.Equal(rules, wantRules) {
			t.Errorf("資源 %s 只能忽略 %v，實際忽略 %v", logicalID, wantRules, rules)
		}
	}
}

// TestIgnoredW3037OnlyHidesTagActionNames 確認忽略 W3037 (IAM 動作名稱不在 cfn-lint 清單) 的兩個資源
// (正式與測試執行角色)，政策裡所有 apigateway 動作只能是 cfn-lint 清單內的 GET、POST、PUT、PATCH、DELETE、萬用的 apigateway:*，
// 或 cfn-lint 清單沒有的 apigateway:TagResource 與 apigateway:UntagResource，避免忽略這條規則後藏住拼錯的動作名稱。
func TestIgnoredW3037OnlyHidesTagActionNames(t *testing.T) {
	b := loadBootstrap(t)
	known := []string{"apigateway:GET", "apigateway:POST", "apigateway:PUT", "apigateway:PATCH", "apigateway:DELETE", "apigateway:*"}
	tagActions := []string{"apigateway:TagResource", "apigateway:UntagResource"}
	statementsByResource := map[string][]statement{
		prodExecutionRoleID: b.inlineStatements(t, prodExecutionRoleID),
		testExecutionRoleID: b.inlineStatements(t, testExecutionRoleID),
	}
	for _, logicalID := range slices.Sorted(maps.Keys(statementsByResource)) {
		for _, candidate := range statementsByResource[logicalID] {
			for _, action := range candidate.Actions {
				if !strings.HasPrefix(strings.ToLower(action), "apigateway:") {
					continue
				}
				if !slices.Contains(known, action) && !slices.Contains(tagActions, action) {
					t.Errorf("資源 %s 的 statement %s 使用了 apigateway 動作 %s：這個資源忽略了 W3037，動作名稱不在清單內時只允許 TagResource 與 UntagResource，請確認是否拼錯", logicalID, candidate.Sid, action)
				}
			}
		}
	}
}

// TestApiTagArnEncodesTheInnerArn 確認標籤路徑的內層 ARN 真的被編碼：: 變成 %3A、/ 變成 %2F，外層維持 arn:...::/tags/ 的樣子，
// 與 AWS 實際送出的資源格式一致；未編碼版本則保持原樣。避免日後有人把編碼換成不會編碼 : 的做法 (例如 url.PathEscape)，
// 讓測試又離真實格式更遠。
func TestApiTagArnEncodesTheInnerArn(t *testing.T) {
	// apiID 是假的 API ID，用來組出標籤 ARN。
	const apiID = "abcdefghij"
	wantEncoded := "arn:" + testPartition + ":apigateway:" + testRegion + "::/tags/arn%3A" + testPartition +
		"%3Aapigateway%3A" + testRegion + "%3A%3A%2Fapis%2F" + apiID
	if got := apiTagArn(apiID); got != wantEncoded {
		t.Errorf("編碼後的標籤路徑應該是 %s，實際是 %s", wantEncoded, got)
	}
	wantPlain := "arn:" + testPartition + ":apigateway:" + testRegion + "::/tags/arn:" + testPartition +
		":apigateway:" + testRegion + "::/apis/" + apiID
	if got := apiTagUnencodedArn(apiID); got != wantPlain {
		t.Errorf("未編碼的標籤路徑應該是 %s，實際是 %s", wantPlain, got)
	}
}

// collectScalars 把節點底下所有純量節點 (含 !Sub 的字串) 依序收集到 out。
func collectScalars(node *yaml.Node, out *[]*yaml.Node) {
	if node.Kind == yaml.ScalarNode {
		*out = append(*out, node)
	}
	for _, child := range node.Content {
		collectScalars(child, out)
	}
}

// arnProblem 檢查展開後的 ARN 是否都用虛擬參數組成：partition 必須是 ${AWS::Partition} 的替身，
// region 只能是空的 (IAM、S3 等沒有區域) 或 ${AWS::Region} 的替身，帳號只能是空的 (S3、API Gateway 沒有帳號) 或 ${AWS::AccountId} 的替身。
// 沒有問題時回傳空字串。
func arnProblem(arn string) string {
	parts := strings.SplitN(arn, ":", 6)
	if len(parts) != 6 {
		return fmt.Sprintf("%s 不是 6 段的 ARN", arn)
	}
	if parts[1] != testPartition {
		return fmt.Sprintf("%s 的 partition 不是 ${AWS::Partition}，換成其他 partition (例如 aws-cn) 就會失效", arn)
	}
	if parts[3] != "" && parts[3] != testRegion {
		return fmt.Sprintf("%s 的區域不是 ${AWS::Region}", arn)
	}
	if parts[4] != "" && parts[4] != testAccount {
		return fmt.Sprintf("%s 的帳號不是 ${AWS::AccountId}", arn)
	}
	return ""
}

// allStatements 收集模板裡所有政策的 statement：四個角色的信任政策與內嵌政策、權限邊界與四個 repository policy。
func (b *bootstrap) allStatements(t *testing.T) []statement {
	t.Helper()
	var all []statement
	for _, roleID := range []string{prodDeployRoleID, testDeployRoleID, prodExecutionRoleID, testExecutionRoleID} {
		all = append(all, b.trustStatements(t, roleID)...)
		all = append(all, b.inlineStatements(t, roleID)...)
	}
	all = append(all, b.boundaryStatements(t)...)
	for _, repositoryID := range []string{prodEcrRepositoryID, prodGoEcrRepositoryID, testGoEcrRepositoryID, testPythonEcrRepositoryID} {
		all = append(all, b.repositoryStatements(t, repositoryID)...)
	}
	return all
}

// spectra-scenario: infrastructure-environments / Keep account identifiers out of the templates
//
// TestArnsAreBuiltFromPseudoParameters 確認模板裡每個 ARN 都以 ${AWS::Partition}、${AWS::Region}、${AWS::AccountId} 組成，
// 不寫死 partition、區域或帳號：先檢查模板所有純文字裡出現 arn: 的地方，再檢查所有政策展開後的 ARN 各段。
func TestArnsAreBuiltFromPseudoParameters(t *testing.T) {
	b := loadBootstrap(t)

	var scalars []*yaml.Node
	collectScalars(b.tpl.Document, &scalars)
	arnLiterals := regexp.MustCompile(`arn:`)
	for _, scalar := range scalars {
		for _, location := range arnLiterals.FindAllStringIndex(scalar.Value, -1) {
			if !strings.HasPrefix(scalar.Value[location[1]:], "${AWS::Partition}:") {
				t.Errorf("第 %d 行的 ARN 必須以 arn:${AWS::Partition}: 開頭，不能寫死 partition", scalar.Line)
			}
		}
	}

	checked := 0
	for _, candidate := range b.allStatements(t) {
		values := slices.Clone(candidate.Resources)
		for _, principals := range candidate.Principals {
			values = append(values, principals...)
		}
		for _, keys := range candidate.Conditions {
			for _, conditionValues := range keys {
				values = append(values, conditionValues...)
			}
		}
		for _, value := range values {
			if !strings.HasPrefix(value, "arn:") {
				continue
			}
			checked++
			if problem := arnProblem(value); problem != "" {
				t.Errorf("statement %q：%s", candidate.Sid, problem)
			}
		}
	}
	if checked == 0 {
		t.Errorf("沒有檢查到任何 ARN，這項檢查沒有意義")
	}
}

// TestArnProblemDetectsHardCodedFields 確認 ARN 檢查本身有效：寫死的 partition、區域與數字帳號都會被抓到，用虛擬參數組成的 ARN 不會誤報。
func TestArnProblemDetectsHardCodedFields(t *testing.T) {
	digits := strings.Repeat("5", 12)
	cases := []struct {
		// arn 是要檢查的 ARN。
		arn string
		// wantProblem 表示預期檢查要回報問題。
		wantProblem bool
	}{
		{arn: makeArn("iam", "", testAccount, "role/x"), wantProblem: false},
		{arn: makeArn("lambda", testRegion, testAccount, "function:x"), wantProblem: false},
		{arn: makeArn("s3", "", "", "bucket"), wantProblem: false},
		{arn: makeArn("apigateway", testRegion, "", "/apis/x"), wantProblem: false},
		{arn: "arn:aws:iam::" + testAccount + ":role/x", wantProblem: true},
		{arn: makeArn("lambda", "ap-northeast-1", testAccount, "function:x"), wantProblem: true},
		{arn: makeArn("iam", "", digits, "role/x"), wantProblem: true},
		{arn: "arn:" + testPartition + ":iam", wantProblem: true},
	}
	for _, c := range cases {
		if got := arnProblem(c.arn) != ""; got != c.wantProblem {
			t.Errorf("ARN %q：預期回報問題=%t，實際=%t", c.arn, c.wantProblem, got)
		}
	}
}
