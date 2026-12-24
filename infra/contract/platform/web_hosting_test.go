package platform

import (
	"encoding/json"
	"maps"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// 這個檔案檢查網站主機模板 (infra/platform/web-hosting.yaml)：放網站檔案的 S3 儲存桶，以及同時提供網站與 /api 的 CloudFront distribution。
// 網站主機只有正式環境，所以只套用一份參數檔。檢查都只讀檔案、不連線 AWS；實際的回應在建立 stack 之後以 curl 確認。

const (
	// webHostingStack 是網站主機 stack 的名稱，也是它的參數檔檔名 (不含副檔名)。
	webHostingStack = "prod-web-hosting"
	// siteBucketID 是放網站檔案的 S3 儲存桶的邏輯名稱。
	siteBucketID = "SiteBucket"
	// siteBucketPolicyID 是網站儲存桶政策的邏輯名稱。
	siteBucketPolicyID = "SiteBucketPolicy"
	// siteAccessControlID 是 CloudFront 讀取網站儲存桶時使用的存取控制 (origin access control) 的邏輯名稱。
	siteAccessControlID = "SiteOriginAccessControl"
	// pageRouterID 是把頁面路徑對應到 index.html 的 CloudFront Function 的邏輯名稱。
	pageRouterID = "PageRouterFunction"
	// distributionID 是 CloudFront distribution 的邏輯名稱。
	distributionID = "Distribution"
	// certificateArnParameter 是 CloudFront 憑證 ARN 的參數名稱：受保護的值，只在本機第一次建立 stack 時給定。
	certificateArnParameter = "CertificateArn"
	// webDomainName 是正式網站的網域名稱，也是 distribution 唯一的別名。
	webDomainName = "naver-blog.leoho.app"
	// fakeCertificateArn 是測試用的憑證 ARN 替身：帳號欄位刻意不是數字，不會被誤認成真的憑證。
	fakeCertificateArn = "arn:aws:acm:us-east-1:ACCOUNT:certificate/fake"
)

// 以下是 AWS 受管政策的固定 ID，所有 AWS 帳戶都相同 (CloudFront 開發人員指南的受管政策清單)。
const (
	// cachingDisabledPolicyID 是受管快取政策 CachingDisabled (完全不快取) 的 ID。
	cachingDisabledPolicyID = "4135ea2d-6df8-44a3-9df3-4b5a84be39ad"
	// cachingOptimizedPolicyID 是受管快取政策 CachingOptimized (適合靜態檔案) 的 ID。
	cachingOptimizedPolicyID = "658327ea-f89d-4fab-a63d-7e88639e58f6"
	// allViewerExceptHostPolicyID 是受管來源請求政策 AllViewerExceptHostHeader (Host 以外全部轉送) 的 ID。
	allViewerExceptHostPolicyID = "b689b0a8-53d0-40ab-baf2-68738e2966ac"
)

// configurableErrorCodes 是 CloudFront 能設定錯誤回應的所有狀態碼 (CloudFront 開發人員指南「Generate custom error responses」的清單)。
var configurableErrorCodes = []string{"400", "403", "404", "405", "414", "416", "500", "501", "502", "503", "504"}

// webHostingResourceTypes 是網站主機模板的所有資源，不多也不少。
var webHostingResourceTypes = map[string]string{
	siteBucketID:        "AWS::S3::Bucket",
	siteBucketPolicyID:  "AWS::S3::BucketPolicy",
	siteAccessControlID: "AWS::CloudFront::OriginAccessControl",
	pageRouterID:        "AWS::CloudFront::Function",
	distributionID:      "AWS::CloudFront::Distribution",
}

// loadWebHosting 載入網站主機模板並套上正式參數檔，憑證 ARN 以替身值代入。
func loadWebHosting(t *testing.T) *environmentView {
	t.Helper()
	return loadEnvironmentView(t, WebHostingTemplate, webHostingStack, map[string]string{certificateArnParameter: fakeCertificateArn})
}

// distributionConfig 回傳 distribution 的 DistributionConfig 化簡後的內容。
func distributionConfig(t *testing.T) map[string]any {
	t.Helper()
	properties := loadWebHosting(t).properties(t, distributionID)
	return mustObject(t, "DistributionConfig", mustDig(t, "distribution", properties, "DistributionConfig"))
}

// originByID 從 distribution 的來源清單找出指定 ID 的來源；找不到時讓測試立刻失敗。
func originByID(t *testing.T, config map[string]any, id any) map[string]any {
	t.Helper()
	for _, item := range mustList(t, "distribution 的來源", config["Origins"], 2) {
		origin := mustObject(t, "distribution 的來源", item)
		if origin["Id"] == id {
			return origin
		}
	}
	t.Fatalf("distribution 沒有 ID 是 %v 的來源", id)
	return nil
}

// TestWebHostingResourceSet 確認模板剛好只有五個資源、類型正確，而且都沒有條件 (網站主機只有正式環境，沒有環境差異)。
func TestWebHostingResourceSet(t *testing.T) {
	tpl := loadWebHosting(t).Template
	got := make(map[string]string, len(tpl.Resources))
	for logicalID, resource := range tpl.Resources {
		got[logicalID] = resource.Type
		if resource.Condition != "" {
			t.Errorf("資源 %s 不應該有條件，實際是 %s", logicalID, resource.Condition)
		}
	}
	if !maps.Equal(got, webHostingResourceTypes) {
		t.Errorf("模板的資源應為 %v，實際是 %v", webHostingResourceTypes, got)
	}
}

// TestWebHostingParameters 確認模板的參數與正式參數檔：Environment 只接受 prod；憑證 ARN 不回顯、沒有預設值、不在參數檔；
// 參數檔剛好四個值，其中 ApiId 和帳戶基礎參數檔的 ProdApiId 相同。
func TestWebHostingParameters(t *testing.T) {
	view := loadEnvironmentView(t, WebHostingTemplate, webHostingStack, nil)
	requireEqual(t, "模板宣告的參數", slices.Sorted(maps.Keys(view.Template.Parameters)),
		[]string{"ApiId", "ApiStageName", certificateArnParameter, "DomainName", "Environment"})
	requireEqual(t, "Environment 的 AllowedValues", view.Template.Parameters["Environment"].AllowedValues, []string{"prod"})

	certificate := view.Template.Parameters[certificateArnParameter]
	if !certificate.NoEcho {
		t.Errorf("%s 是受保護的值，應該設 NoEcho: true", certificateArnParameter)
	}
	if certificate.Default != nil {
		t.Errorf("%s 不應該有預設值：第一次建立 stack 時必須明確給定", certificateArnParameter)
	}

	accountFile, err := contract.RepoPath("infra/params/naver-account-bootstrap.json")
	if err != nil {
		t.Fatal(err)
	}
	accountParameters, err := contract.LoadParameterFile(accountFile)
	if err != nil {
		t.Fatal(err)
	}
	requireEqual(t, "正式參數檔", view.Given, map[string]string{
		"Environment":  "prod",
		"ApiId":        accountParameters["ProdApiId"],
		"ApiStageName": "default",
		"DomainName":   webDomainName,
	})
}

// spectra-scenario: infrastructure-environments / 依路徑分流
//
// TestWebHostingRoutesByPath 確認 /api/* 轉到正式 API Gateway 的 default stage，不快取，方法、查詢字串與 Host 以外的標頭全部轉送；
// 其他路徑讀網站儲存桶，並且只有網站這一邊掛了把頁面路徑對應到 index.html 的函式。
func TestWebHostingRoutesByPath(t *testing.T) {
	view := loadWebHosting(t)
	config := distributionConfig(t)

	behaviors := mustList(t, "distribution 的路徑規則", config["CacheBehaviors"], 1)
	api := mustObject(t, "/api/* 的規則", behaviors[0])
	requireString(t, "API 規則的 PathPattern", api["PathPattern"], "/api/*")
	requireString(t, "API 規則的快取政策", api["CachePolicyId"], cachingDisabledPolicyID)
	requireString(t, "API 規則的來源請求政策", api["OriginRequestPolicyId"], allViewerExceptHostPolicyID)
	requireString(t, "API 規則的 ViewerProtocolPolicy", api["ViewerProtocolPolicy"], "redirect-to-https")
	requireStrings(t, "API 規則的 AllowedMethods", api["AllowedMethods"], "GET", "HEAD", "OPTIONS", "PUT", "PATCH", "POST", "DELETE")
	requireKeyMissing(t, "API 規則", api, "FunctionAssociations")

	apiOrigin := originByID(t, config, api["TargetOriginId"])
	requireString(t, "API 來源的網域", apiOrigin["DomainName"], view.Given["ApiId"]+".execute-api.${AWS::Region}.${AWS::URLSuffix}")
	requireString(t, "API 來源的 OriginPath", apiOrigin["OriginPath"], "/default")
	requireString(t, "API 來源的連線方式", mustDig(t, "API 來源", apiOrigin, "CustomOriginConfig", "OriginProtocolPolicy"), "https-only")
	requireString(t, "API 來源的回應逾時", mustDig(t, "API 來源", apiOrigin, "CustomOriginConfig", "OriginReadTimeout"), "60")

	site := mustObject(t, "網站的規則", config["DefaultCacheBehavior"])
	requireString(t, "網站規則的快取政策", site["CachePolicyId"], cachingOptimizedPolicyID)
	requireString(t, "網站規則的 ViewerProtocolPolicy", site["ViewerProtocolPolicy"], "redirect-to-https")
	requireStrings(t, "網站規則的 AllowedMethods", site["AllowedMethods"], "GET", "HEAD")
	requireString(t, "網站規則的 Compress", site["Compress"], "true")
	association := mustObject(t, "網站規則的函式", mustList(t, "網站規則的函式", site["FunctionAssociations"], 1)[0])
	requireString(t, "函式的觸發時機", association["EventType"], "viewer-request")
	requireString(t, "函式的 ARN", association["FunctionARN"], "${"+pageRouterID+".FunctionMetadata.FunctionARN}")

	siteOrigin := originByID(t, config, site["TargetOriginId"])
	requireString(t, "網站來源的網域", siteOrigin["DomainName"], "${"+siteBucketID+".RegionalDomainName}")
	requireString(t, "網站來源的存取控制", siteOrigin["OriginAccessControlId"], "${"+siteAccessControlID+".Id}")
	requireString(t, "網站來源的 OriginAccessIdentity", mustDig(t, "網站來源", siteOrigin, "S3OriginConfig", "OriginAccessIdentity"), "")
}

// TestWebHostingConnectionSettings 確認 distribution 的連線設定：別名只有正式網域、TLS 最低 1.2、IPv6、HTTP/2 與 HTTP/3，憑證取自受保護的參數。
func TestWebHostingConnectionSettings(t *testing.T) {
	config := distributionConfig(t)
	requireString(t, "Enabled", config["Enabled"], "true")
	requireStrings(t, "Aliases", config["Aliases"], webDomainName)
	requireString(t, "IPV6Enabled", config["IPV6Enabled"], "true")
	requireString(t, "HttpVersion", config["HttpVersion"], "http2and3")
	requireEqual(t, "ViewerCertificate", config["ViewerCertificate"], map[string]any{
		"AcmCertificateArn":      fakeCertificateArn,
		"MinimumProtocolVersion": "TLSv1.2_2021",
		"SslSupportMethod":       "sni-only",
	})
}

// spectra-scenario: infrastructure-environments / 錯誤回應不快取也不替換
//
// TestWebHostingErrorsAreNeitherCachedNorReplaced 確認 CloudFront 能設定的每個錯誤狀態碼都有一筆設定，
// 而且只有狀態碼與「快取 0 秒」兩個欄位：沒有替代頁面，也沒有改寫狀態碼，API 的錯誤內容才會原樣送回。
func TestWebHostingErrorsAreNeitherCachedNorReplaced(t *testing.T) {
	config := distributionConfig(t)
	var codes []string
	for _, item := range mustList(t, "錯誤回應的設定", config["CustomErrorResponses"], len(configurableErrorCodes)) {
		response := mustObject(t, "錯誤回應的設定", item)
		requireFieldNames(t, "錯誤回應的設定", response, "ErrorCode", "ErrorCachingMinTTL")
		requireString(t, "ErrorCachingMinTTL", response["ErrorCachingMinTTL"], "0")
		code, _ := response["ErrorCode"].(string)
		codes = append(codes, code)
	}
	slices.Sort(codes)
	requireEqual(t, "有設定的錯誤狀態碼", codes, configurableErrorCodes)
}

// spectra-scenario: infrastructure-environments / 不公開網站 bucket
//
// TestWebHostingBucketIsPrivate 確認網站儲存桶封鎖所有公開存取，政策只有兩條允許：同一份模板的 distribution 讀取物件與列出儲存桶
// (能列出，檔案不存在時 S3 才會回 404 而不是 403)；CloudFront 每次讀取都要簽章。
func TestWebHostingBucketIsPrivate(t *testing.T) {
	view := loadWebHosting(t)
	bucket := view.properties(t, siteBucketID)
	requireEqual(t, "公開存取封鎖", bucket["PublicAccessBlockConfiguration"], map[string]any{
		"BlockPublicAcls":       "true",
		"BlockPublicPolicy":     "true",
		"IgnorePublicAcls":      "true",
		"RestrictPublicBuckets": "true",
	})
	requireKeyMissing(t, "網站儲存桶", bucket, "WebsiteConfiguration")
	requireKeyMissing(t, "網站儲存桶", bucket, "BucketName")

	policy := view.properties(t, siteBucketPolicyID)
	requireString(t, "政策套用的儲存桶", policy["Bucket"], "${"+siteBucketID+"}")
	wantStatement := func(sid, action, resource string) map[string]any {
		return map[string]any{
			"Sid":       sid,
			"Effect":    "Allow",
			"Principal": map[string]any{"Service": "cloudfront.amazonaws.com"},
			"Action":    action,
			"Resource":  resource,
			"Condition": map[string]any{"StringEquals": map[string]any{
				"AWS:SourceArn": "arn:${AWS::Partition}:cloudfront::${AWS::AccountId}:distribution/${" + distributionID + "}",
			}},
		}
	}
	requireEqual(t, "儲存桶政策", mustDig(t, "儲存桶政策", policy, "PolicyDocument", "Statement"), []any{
		wantStatement("AllowDistributionToReadFiles", "s3:GetObject", "${"+siteBucketID+".Arn}/*"),
		wantStatement("AllowDistributionToSeeMissingFiles", "s3:ListBucket", "${"+siteBucketID+".Arn}"),
	})

	control := mustObject(t, "存取控制", view.properties(t, siteAccessControlID)["OriginAccessControlConfig"])
	requireString(t, "存取控制的來源類型", control["OriginAccessControlOriginType"], "s3")
	requireString(t, "存取控制的 SigningBehavior", control["SigningBehavior"], "always")
	requireString(t, "存取控制的 SigningProtocol", control["SigningProtocol"], "sigv4")
}

// TestWebHostingKeepsOldFileVersions 確認網站儲存桶開啟版本保留，舊版本 30 天後刪除，而且沒有任何規則會刪除目前的檔案。
func TestWebHostingKeepsOldFileVersions(t *testing.T) {
	bucket := loadWebHosting(t).properties(t, siteBucketID)
	requireString(t, "版本保留", mustDig(t, "網站儲存桶", bucket, "VersioningConfiguration", "Status"), "Enabled")
	rules := mustList(t, "生命週期規則", mustDig(t, "網站儲存桶", bucket, "LifecycleConfiguration", "Rules"), 1)
	requireEqual(t, "生命週期規則", rules[0], map[string]any{
		"Id":                          "clean-up-old-versions",
		"Status":                      "Enabled",
		"NoncurrentVersionExpiration": map[string]any{"NoncurrentDays": "30"},
	})
}

// TestWebHostingNamesAndTagsMatchPermissions 確認資源的名稱與標籤符合執行角色的權限範圍：
// 函式名稱以 prod-web-hosting- 開頭，函式與 distribution 都帶標籤 Component=prod-web-hosting (權限以這個標籤限定，見 infra/web-account-bootstrap.yaml)。
func TestWebHostingNamesAndTagsMatchPermissions(t *testing.T) {
	view := loadWebHosting(t)
	name, _ := view.properties(t, pageRouterID)["Name"].(string)
	if !strings.HasPrefix(name, webHostingStack+"-") {
		t.Errorf("函式名稱應以 %s- 開頭，實際是 %q", webHostingStack, name)
	}
	for _, logicalID := range []string{pageRouterID, distributionID} {
		requireEqual(t, logicalID+" 的標籤", view.properties(t, logicalID)["Tags"], []any{
			map[string]any{"Key": "Component", "Value": webHostingStack},
		})
	}
	requireString(t, "函式的 AutoPublish", view.properties(t, pageRouterID)["AutoPublish"], "true")
}

// TestWebHostingOutputs 確認模板只輸出儲存桶名稱與 distribution 網域，而且都不 export。
func TestWebHostingOutputs(t *testing.T) {
	outputs := loadWebHosting(t).Template.Outputs
	requireEqual(t, "模板的輸出", slices.Sorted(maps.Keys(outputs)), []string{"DistributionDomainName", "SiteBucketName"})
	for name, output := range outputs {
		if output.ExportName != nil {
			t.Errorf("輸出 %s 不應該 export", name)
		}
	}
}

// TestWebHostingDeletionPolicies 確認模板每個資源的刪除政策都符合分類表，而且模板與參數檔沒有帳號 ID。
func TestWebHostingDeletionPolicies(t *testing.T) {
	requireDeletionPolicyClassification(t, loadWebHosting(t).Template)
	requireNoAccountIdentifiers(t, WebHostingTemplate)
	requireNoAccountIdentifiers(t, contract.ParameterFilePath(webHostingStack))
}

// TestPageRouterMapsPagesToIndex 以 Node 實際執行模板裡的函式程式碼，確認路徑的對應：
// 最後一段沒有副檔名的路徑改讀 /index.html，有副檔名的路徑維持原樣，而且請求的其他內容 (查詢字串) 不變。
func TestPageRouterMapsPagesToIndex(t *testing.T) {
	properties := loadWebHosting(t).properties(t, pageRouterID)
	requireString(t, "函式的執行環境", mustDig(t, "函式", properties, "FunctionConfig", "Runtime"), "cloudfront-js-2.0")
	code, isText := properties["FunctionCode"].(string)
	if !isText {
		t.Fatalf("FunctionCode 應為字串，實際是 %s", contract.DescribeValue(properties["FunctionCode"]))
	}

	for path, want := range map[string]string{
		"/":                         "/index.html",
		"/privacy":                  "/index.html",
		"/privacy/":                 "/index.html",
		"/gallery/abc123def456":     "/index.html",
		"/v1.2/page":                "/index.html",
		"/api":                      "/index.html",
		"/index.html":               "/index.html",
		"/missing.js":               "/missing.js",
		"/assets/index-BxY1.css":    "/assets/index-BxY1.css",
		"/.well-known/security.txt": "/.well-known/security.txt",
	} {
		t.Run(path, func(t *testing.T) {
			event, err := json.Marshal(map[string]any{"request": map[string]any{"uri": path, "querystring": map[string]any{"q": map[string]any{"value": "1"}}}})
			if err != nil {
				t.Fatal(err)
			}
			script := code + "\nprocess.stdout.write(JSON.stringify(handler(" + string(event) + ")));"
			output, err := exec.Command("node", "-e", script).CombinedOutput()
			if err != nil {
				t.Fatalf("以 Node 執行函式失敗 (這個測試需要 node)：%v\n%s", err, output)
			}
			var got map[string]any
			if err := json.Unmarshal(output, &got); err != nil {
				t.Fatalf("函式的結果不是 JSON：%v\n%s", err, output)
			}
			requireEqual(t, "函式送往來源的請求", got, map[string]any{
				"uri":         want,
				"querystring": map[string]any{"q": map[string]any{"value": "1"}},
			})
		})
	}
}
