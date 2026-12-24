package account

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
	"gopkg.in/yaml.v3"
)

// 這個檔案檢查網站部署權限模板 (infra/web-account-bootstrap.yaml)：附加到正式執行角色的網站政策，以及發布網站檔案的角色。
// 政策的模擬與展開和帳戶基礎模板共用 (policy_test.go)。

const (
	// webAccountParameterFile 是網站部署權限模板的參數檔，以 repo 根目錄起算的路徑。
	webAccountParameterFile = "infra/params/naver-web-account-bootstrap.json"
	// webExecutionPolicyID 是附加到正式執行角色的網站政策的邏輯名稱。
	webExecutionPolicyID = "WebExecutionPolicy"
	// webPublishRoleID 是網站發布角色的邏輯名稱。
	webPublishRoleID = "WebPublishRole"
	// siteBucketName 是模擬請求用的網站 bucket 名稱 (CloudFormation 以 stack 名稱與隨機字尾組成)。
	siteBucketName = "prod-web-hosting-sitebucket-abc123"
	// siteFunctionName 是模擬請求用的網站 CloudFront Function 名稱。
	siteFunctionName = "prod-web-hosting-page-router"
	// componentRequestTag 是「請求要加上的 Component 標籤」的條件鍵。
	componentRequestTag = "aws:RequestTag/Component"
	// componentResourceTag 是「資源上已有的 Component 標籤」的條件鍵。
	componentResourceTag = "aws:ResourceTag/Component"
	// webComponent 是網站 CloudFront 資源的 Component 標籤值。
	webComponent = "prod-web-hosting"
)

// accessControlActions 是 CloudFront 存取控制 (origin access control) 的動作：
// 它的 ARN 只有隨機 ID，也不支援標籤，所以無法限定到網站自己的那一個，只有這些動作可以使用沒有條件的 *。
var accessControlActions = []string{
	"cloudfront:CreateOriginAccessControl",
	"cloudfront:DeleteOriginAccessControl",
	"cloudfront:GetOriginAccessControl",
	"cloudfront:GetOriginAccessControlConfig",
	"cloudfront:UpdateOriginAccessControl",
}

// cloudFrontArn 回傳 CloudFront 資源的 ARN (CloudFront 是全球服務，ARN 沒有區域)。
func cloudFrontArn(resource string) string {
	return makeArn("cloudfront", "", testAccount, resource)
}

// loadWebBootstrap 載入網站部署權限模板與參數檔。
func loadWebBootstrap(t *testing.T) *bootstrap {
	t.Helper()
	return loadBootstrapFiles(t, WebAccountBootstrapTemplate, webAccountParameterFile)
}

// TestWebAccountBootstrapResources 確認模板剛好只有一個政策與一個角色、名稱固定、政策只附加到正式執行角色，
// 刪除政策符合分類表，而且模板可以直接送給 CloudFormation (不超過 51,200 位元組)。
func TestWebAccountBootstrapResources(t *testing.T) {
	b := loadWebBootstrap(t)
	requireStringSet(t, "模板的資源", slices.Collect(maps.Keys(b.tpl.Resources)), []string{webExecutionPolicyID, webPublishRoleID})

	policy := b.resource(t, webExecutionPolicyID)
	if policy.Type != "AWS::IAM::ManagedPolicy" {
		t.Errorf("%s 的類型應為 AWS::IAM::ManagedPolicy，實際是 %s", webExecutionPolicyID, policy.Type)
	}
	if name, err := b.propertyText(policy, "ManagedPolicyName", ""); err != nil || name != "naver-cfn-exec-prod-web" {
		t.Errorf("政策名稱應為 naver-cfn-exec-prod-web，實際是 %q (%v)", name, err)
	}
	roles, found := contract.Lookup(policy.Properties, "Roles")
	if !found {
		t.Fatal("網站政策沒有 Roles：它必須附加到正式執行角色")
	}
	attached, err := b.expandList(roles)
	if err != nil {
		t.Fatal(err)
	}
	requireStringSet(t, "政策附加的角色", attached, []string{"naver-cfn-exec-prod"})

	role := b.resource(t, webPublishRoleID)
	if role.Type != "AWS::IAM::Role" {
		t.Errorf("%s 的類型應為 AWS::IAM::Role，實際是 %s", webPublishRoleID, role.Type)
	}
	if name, err := b.propertyText(role, "RoleName", ""); err != nil || name != "naver-publish-prod-web" {
		t.Errorf("角色名稱應為 naver-publish-prod-web，實際是 %q (%v)", name, err)
	}
	if _, found := contract.Lookup(role.Properties, "ManagedPolicyArns"); found {
		t.Error("發布角色不能附加受管政策：權限只能寫在內嵌政策裡，這裡的檢查才看得到")
	}

	for _, problem := range contract.CheckDeletionPolicies(b.tpl) {
		t.Error(problem)
	}
	info, err := os.Stat(b.templatePath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() > cloudFormationInlineTemplateLimit {
		t.Errorf("模板有 %d 位元組，超過直接送出的上限 %d", info.Size(), cloudFormationInlineTemplateLimit)
	}
}

// requireStringSet 確認兩份清單的內容相同 (不論順序)。
func requireStringSet(t *testing.T, what string, got, want []string) {
	t.Helper()
	got, want = slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))
	if !slices.Equal(got, want) {
		t.Errorf("%s應為 %q，實際是 %q", what, want, got)
	}
}

// TestWebAccountBootstrapIsNotDeployedByWorkflows 確認沒有任何 workflow 提到這個 stack 或它的模板：權限只由本機部署。
func TestWebAccountBootstrapIsNotDeployedByWorkflows(t *testing.T) {
	requireNoWorkflowMentions(t, "naver-web-account-bootstrap", filepath.Base(WebAccountBootstrapTemplate))
}

// spectra-scenario: infrastructure-environments / 發布角色只能寫入網站檔案
//
// TestWebPublishRoleTrustsProductionOnly 確認發布角色的信任政策和正式部署角色完全相同，
// 而且只接受這個 repository 的 production environment 與 audience sts.amazonaws.com。
func TestWebPublishRoleTrustsProductionOnly(t *testing.T) {
	trust := loadWebBootstrap(t).onlyTrustStatement(t, webPublishRoleID)
	if trust.Effect != "Allow" || !slices.Equal(trust.Actions, []string{"sts:AssumeRoleWithWebIdentity"}) {
		t.Errorf("信任政策應該只允許 sts:AssumeRoleWithWebIdentity，實際是 %s %q", trust.Effect, trust.Actions)
	}
	wantConditions := map[string]map[string][]string{"StringEquals": {
		"token.actions.githubusercontent.com:aud": {"sts.amazonaws.com"},
		"token.actions.githubusercontent.com:sub": {immutableSubjectPrefix() + ":environment:production"},
	}}
	if !maps.EqualFunc(trust.Conditions, wantConditions, func(got, want map[string][]string) bool {
		return maps.EqualFunc(got, want, slices.Equal[[]string])
	}) {
		t.Errorf("信任條件應為 %v，實際是 %v", wantConditions, trust.Conditions)
	}
	deployTrust := loadBootstrap(t).onlyTrustStatement(t, prodDeployRoleID)
	if !maps.EqualFunc(trust.Principals, deployTrust.Principals, slices.Equal[[]string]) {
		t.Errorf("信任的主體應和正式部署角色相同 %v，實際是 %v", deployTrust.Principals, trust.Principals)
	}
}

// spectra-scenario: infrastructure-environments / 發布角色只能寫入網站檔案
//
// TestWebPublishRoleOnlyWritesSiteFiles 確認發布角色允許的動作只有四個，而且只作用在網站的 stack 與 bucket；
// 刪除檔案、改 bucket 設定、改 CloudFront、更新 stack，以及碰其他 bucket 都不允許。
func TestWebPublishRoleOnlyWritesSiteFiles(t *testing.T) {
	statements := loadWebBootstrap(t).inlineStatements(t, webPublishRoleID)
	var actions []string
	for _, candidate := range allowOnly(statements) {
		actions = append(actions, candidate.Actions...)
	}
	requireStringSet(t, "發布角色允許的動作", actions, []string{"cloudformation:DescribeStacks", "s3:GetObject", "s3:ListBucket", "s3:PutObject"})

	runAccessCases(t, statements, []accessCase{
		wantAllowed("讀取網站 stack 的輸出", "cloudformation:DescribeStacks", stackArn("prod-web-hosting")),
		wantAllowed("列出網站 bucket", "s3:ListBucket", bucketArn(siteBucketName)),
		wantAllowed("讀取網站檔案", "s3:GetObject", objectArn(siteBucketName, "index.html")),
		wantAllowed("寫入網站檔案", "s3:PutObject", objectArn(siteBucketName, "assets/index.js")),
		wantImplicitDeny("刪除網站檔案", "s3:DeleteObject", objectArn(siteBucketName, "index.html")),
		wantImplicitDeny("刪除網站檔案的舊版本", "s3:DeleteObjectVersion", objectArn(siteBucketName, "index.html")),
		wantImplicitDeny("修改 bucket 政策", "s3:PutBucketPolicy", bucketArn(siteBucketName)),
		wantImplicitDeny("修改 distribution", "cloudfront:UpdateDistribution", cloudFrontArn("distribution/E1"), componentResourceTag, webComponent),
		wantImplicitDeny("建立變更集", "cloudformation:CreateChangeSet", stackArn("prod-web-hosting")),
		wantImplicitDeny("讀取其他正式 stack", "cloudformation:DescribeStacks", stackArn("prod-api-gateway")),
		wantImplicitDeny("讀取名稱相近的 stack", "cloudformation:DescribeStacks", stackArn("prod-web-hosting-2")),
		wantImplicitDeny("寫入照片 bucket", "s3:PutObject", objectArn("naver-blog-download-jobs", "jobs/a")),
		wantImplicitDeny("列出其他專案的 bucket", "s3:ListBucket", bucketArn(otherBucketName)),
	})
}

// spectra-scenario: infrastructure-environments / 執行角色不能讀寫網站檔案
//
// TestWebExecutionPolicyScope 逐一模擬執行角色的請求：能管理網站的 bucket 本身、函式、distribution 與存取控制；
// 不能讀寫 bucket 裡的物件，也不能碰其他專案的 bucket、函式，以及沒有網站標籤的 distribution。
func TestWebExecutionPolicyScope(t *testing.T) {
	statements := loadWebBootstrap(t).documentStatements(t, webExecutionPolicyID, "PolicyDocument")
	distribution := cloudFrontArn("distribution/E1")
	accessControl := cloudFrontArn("origin-access-control/E2")
	siteFunction := cloudFrontArn("function/" + siteFunctionName)
	otherFunction := cloudFrontArn("function/" + otherFunctionName)
	runAccessCases(t, statements, []accessCase{
		wantAllowed("建立網站 bucket", "s3:CreateBucket", bucketArn(siteBucketName)),
		wantAllowed("設定網站 bucket 的政策", "s3:PutBucketPolicy", bucketArn(siteBucketName)),
		wantAllowed("讀取網站 bucket 的政策", "s3:GetBucketPolicy", bucketArn(siteBucketName)),
		wantAllowed("設定網站 bucket 的生命週期", "s3:PutLifecycleConfiguration", bucketArn(siteBucketName)),
		wantAllowed("設定網站 bucket 的版本保留", "s3:PutBucketVersioning", bucketArn(siteBucketName)),
		wantImplicitDeny("讀取網站檔案", "s3:GetObject", objectArn(siteBucketName, "index.html")),
		wantImplicitDeny("寫入網站檔案", "s3:PutObject", objectArn(siteBucketName, "index.html")),
		wantImplicitDeny("刪除網站檔案", "s3:DeleteObject", objectArn(siteBucketName, "index.html")),
		wantImplicitDeny("修改其他專案的 bucket", "s3:PutBucketPolicy", bucketArn(otherBucketName)),
		wantImplicitDeny("修改照片 bucket 的政策", "s3:PutBucketPolicy", bucketArn("naver-blog-download-jobs")),

		wantAllowed("建立帶標籤的函式", "cloudfront:CreateFunction", siteFunction, componentRequestTag, webComponent),
		wantImplicitDeny("建立沒有標籤的函式", "cloudfront:CreateFunction", siteFunction),
		wantAllowed("發布網站函式", "cloudfront:PublishFunction", siteFunction),
		wantAllowed("替網站函式加標籤", "cloudfront:TagResource", siteFunction),
		wantImplicitDeny("修改其他專案的函式", "cloudfront:UpdateFunction", otherFunction),
		wantImplicitDeny("替其他專案的函式加標籤", "cloudfront:TagResource", otherFunction, componentRequestTag, webComponent),

		wantAllowed("建立帶標籤的 distribution", "cloudfront:CreateDistribution", "*", componentRequestTag, webComponent),
		wantAllowed("建立 distribution 時加標籤", "cloudfront:TagResource", distribution, componentRequestTag, webComponent),
		wantImplicitDeny("建立沒有標籤的 distribution", "cloudfront:CreateDistribution", "*"),
		wantAllowed("更新網站的 distribution", "cloudfront:UpdateDistribution", distribution, componentResourceTag, webComponent),
		wantAllowed("讀取網站的 distribution", "cloudfront:GetDistribution", distribution, componentResourceTag, webComponent),
		wantImplicitDeny("更新沒有標籤的 distribution", "cloudfront:UpdateDistribution", distribution),
		wantImplicitDeny("刪除其他專案的 distribution", "cloudfront:DeleteDistribution", distribution, componentResourceTag, "other"),
		wantImplicitDeny("替 distribution 加別的標籤值", "cloudfront:TagResource", distribution, componentRequestTag, "other"),

		wantAllowed("建立存取控制", "cloudfront:CreateOriginAccessControl", "*"),
		wantAllowed("更新存取控制", "cloudfront:UpdateOriginAccessControl", accessControl),

		wantImplicitDeny("修改 IAM 角色", "iam:PutRolePolicy", roleArn("/", "naver-publish-prod-web")),
		wantImplicitDeny("刪除 stack", "cloudformation:DeleteStack", stackArn("prod-web-hosting")),
	})
}

// spectra-scenario: infrastructure-environments / 執行角色不能讀寫網站檔案
//
// TestWebExecutionPolicyWildcardsAreJustified 確認網站政策的每一條 statement 都是 Allow、動作不含萬用字元的 cloudfront:*；
// S3 的資源只有 prod-web-hosting- 開頭的 bucket 本身；CloudFront 的資源沒有以名稱限定時，必須有 Component 標籤條件，
// 只有不支援名稱與標籤的存取控制例外，而且模板要在那條 statement 上方以註解寫明原因。
func TestWebExecutionPolicyWildcardsAreJustified(t *testing.T) {
	b := loadWebBootstrap(t)
	statements := b.documentStatements(t, webExecutionPolicyID, "PolicyDocument")
	list, _ := contract.Lookup(b.resource(t, webExecutionPolicyID).Properties, "PolicyDocument", "Statement")
	for index, candidate := range statements {
		if candidate.Effect != "Allow" {
			t.Errorf("statement %s 的 Effect 應為 Allow，實際是 %s", candidate.Sid, candidate.Effect)
		}
		service, _, _ := strings.Cut(candidate.Actions[0], ":")
		for _, action := range candidate.Actions {
			if !strings.HasPrefix(action, service+":") {
				t.Errorf("statement %s 混用了不同服務的動作：%q", candidate.Sid, candidate.Actions)
			}
			if service == "cloudfront" && strings.Contains(action, "*") {
				t.Errorf("statement %s 的 CloudFront 動作要逐一列出，不能用萬用字元：%s", candidate.Sid, action)
			}
		}
		switch service {
		case "s3":
			requireStringSet(t, candidate.Sid+" 的資源", candidate.Resources, []string{bucketArn("prod-web-hosting-*")})
		case "cloudfront":
			if slices.Equal(candidate.Resources, []string{cloudFrontArn("function/prod-web-hosting-*")}) {
				continue
			}
			if hasComponentCondition(candidate) {
				continue
			}
			for _, action := range candidate.Actions {
				if !slices.Contains(accessControlActions, action) {
					t.Errorf("statement %s 的 %s 沒有以名稱或標籤限定範圍", candidate.Sid, action)
				}
			}
			if comment := statementComment(list.Content[index]); !strings.Contains(comment, "不支援標籤") {
				t.Errorf("statement %s 使用沒有條件的 *，上方的註解要寫明原因 (不支援標籤)，實際是 %q", candidate.Sid, comment)
			}
		default:
			t.Errorf("statement %s 含有 S3 與 CloudFront 以外的服務 %s", candidate.Sid, service)
		}
	}
}

// hasComponentCondition 判斷 statement 是否以 StringEquals 要求網站的 Component 標籤 (請求要加上的，或資源上已有的)。
func hasComponentCondition(candidate statement) bool {
	conditions := candidate.Conditions["StringEquals"]
	return slices.Equal(conditions[componentRequestTag], []string{webComponent}) ||
		slices.Equal(conditions[componentResourceTag], []string{webComponent})
}

// statementComment 回傳 statement 上方的註解 (YAML 解析後可能掛在 mapping 節點或它的第一個鍵上)。
func statementComment(node *yaml.Node) string {
	comment := node.HeadComment
	if len(node.Content) > 0 {
		comment += node.Content[0].HeadComment
	}
	return comment
}
