package platform

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// 這個檔案檢查照片儲存模板 (infra/platform/photo-storage.yaml)：照片服務使用的 S3 儲存桶。
// 儲存桶屬性的斷言是從 infra/contract/shared 的 photo_resources_test.go 原樣搬來的 (儲存桶原本定義在 photo-resources 模板)，
// 只換載入的模板 (PhotoStorageTemplate) 與參數檔 (<環境>-photo-storage.json)，斷言的內容與期望值都沒有改。
// 檢查都只讀檔案、不連線 AWS。

const (
	// photoStorageStackTest 是測試環境 photo-storage stack 的名稱，也是它的參數檔檔名 (不含副檔名)。
	photoStorageStackTest = "test-photo-storage"
	// photoStorageStackProd 是正式環境 photo-storage stack 的名稱，也是它的參數檔檔名 (不含副檔名)。
	photoStorageStackProd = "prod-photo-storage"
)

const (
	// photoBucketID 是 S3 儲存桶資源的邏輯名稱。
	photoBucketID = "PhotoBucket"
	// photoBucketOutput 是 photo-storage 模板輸出儲存桶名稱的輸出名稱，export 名稱接在「<環境>-」之後也是它。
	photoBucketOutput = "PhotoBucketName"
	// bucketNameParameter 是儲存桶名稱的參數名稱：正式環境由參數檔給值，測試環境不給值 (由 CloudFormation 以 stack 名稱自動產生)。
	bucketNameParameter = "PhotoBucketName"
	// webOriginParameter 是測試用網頁來源的參數名稱：受保護的值，只在本機給定，不寫進參數檔。
	webOriginParameter = "WebOrigin"
	// prodBucketName 是正式儲存桶的名稱 (依 prod-inventory.md)。
	prodBucketName = "naver-blog-download-jobs"
	// removedPackagesCondition 是已移除的條件名稱：它原本讓 packages/ 的到期規則只在測試環境成立，現在兩個環境都有這條規則。
	removedPackagesCondition = "ExpireTemporaryPackages"
)

// photoStorageStacks 是 photo-storage 在兩個環境的 stack 名稱，多數檢查要對兩個環境各跑一次。
var photoStorageStacks = []string{photoStorageStackTest, photoStorageStackProd}

// resourceTypeRule 是「某個邏輯名稱的資源應該是什麼類型」的預期。
type resourceTypeRule struct {
	// LogicalID 是資源的邏輯名稱。
	LogicalID string
	// ResourceType 是資源預期的 CloudFormation 類型。
	ResourceType string
}

// photoStorageResourceTypes 是 photo-storage 在每個環境都會建立的資源，不多也不少；它們都是持有資料的資源。
var photoStorageResourceTypes = []resourceTypeRule{
	{photoBucketID, "AWS::S3::Bucket"},
}

// loadPhotoStorage 載入 photo-storage 模板並套上 stackName 的參數檔，extra 是額外疊上去的參數值 (沒有就傳 nil)。
func loadPhotoStorage(t *testing.T, stackName string, extra map[string]string) *environmentView {
	t.Helper()
	return loadEnvironmentView(t, PhotoStorageTemplate, stackName, extra)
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

// requireCleanUpOldVersionsRule 確認第三條生命週期規則 clean-up-old-versions (清理舊版本與刪除標記)：
// 欄位剛好是 Id、Status、NoncurrentVersionExpiration 與 ExpiredObjectDeleteMarker，
// 物件變成舊版本 1 天後永久刪除 (NoncurrentDays 為 1)，只剩刪除標記的物件把刪除標記也清掉 (ExpiredObjectDeleteMarker 為 true)。
// 沒有 Prefix (規則涵蓋整個儲存桶)，也沒有 ExpirationInDays (不讓目前的版本到期)；欄位剛好等於上面四項，所以這兩項只要出現就會失敗。
func requireCleanUpOldVersionsRule(t *testing.T, what string, rule any) {
	t.Helper()
	fields := mustObject(t, what, rule)
	requireFieldNames(t, what, fields, "ExpiredObjectDeleteMarker", "Id", "NoncurrentVersionExpiration", "Status")
	requireString(t, what+" 的 Id", fields["Id"], "clean-up-old-versions")
	requireString(t, what+" 的 Status", fields["Status"], "Enabled")
	noncurrent := mustObject(t, what+" 的 NoncurrentVersionExpiration", fields["NoncurrentVersionExpiration"])
	requireFieldNames(t, what+" 的 NoncurrentVersionExpiration", noncurrent, "NoncurrentDays")
	requireString(t, what+" 的 NoncurrentDays", noncurrent["NoncurrentDays"], "1")
	requireString(t, what+" 的 ExpiredObjectDeleteMarker", fields["ExpiredObjectDeleteMarker"], "true")
}

// spectra-scenario: infrastructure-environments / Keep the bucket in the photo storage template
//
// TestPhotoStorageResourceSet 確認兩個環境都只建立儲存桶一個資源，不多也不少，而且模板裡宣告的每個資源 (不論條件) 都是 Amazon S3 的資源：
// 類型都以 AWS::S3:: 開頭，不放 Lambda 函式、IAM 角色與政策、日誌群組這類資源 (它們在 photo-resources 與 ai-parser 模板)。
func TestPhotoStorageResourceSet(t *testing.T) {
	for _, stack := range photoStorageStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoStorage(t, stack, nil)
			wantIDs := make([]string, 0, len(photoStorageResourceTypes))
			for _, rule := range photoStorageResourceTypes {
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
			wantSorted := slices.Sorted(slices.Values(wantIDs))
			requireEqual(t, stack+" 實際建立的資源", slices.Sorted(maps.Keys(view.Active)), wantSorted)
			requireEqual(t, stack+" 模板裡的資源", slices.Sorted(maps.Keys(view.Template.Resources)), wantSorted)

			for _, logicalID := range slices.Sorted(maps.Keys(view.Template.Resources)) {
				resource := view.Template.Resources[logicalID]
				if !strings.HasPrefix(resource.Type, "AWS::S3::") {
					t.Errorf("%s：資源 %s 的類型是 %s：照片儲存模板只能放 Amazon S3 的資源 (類型以 AWS::S3:: 開頭)，不能放函式與 IAM 資源", stack, logicalID, resource.Type)
				}
			}
		})
	}
}

// TestPhotoStorageParametersDeclared 確認模板的三個參數：Environment 只接受 test 與 prod 而且沒有預設值 (每次部署都要明確傳入)；
// 儲存桶名稱 PhotoBucketName 預設為空字串 (測試環境不給值，由 CloudFormation 自動產生名稱)，樣式接受空字串與 3 到 63 個字元的合法名稱；
// 受保護的網頁來源 WebOrigin 不回顯、預設為空字串，樣式接受空字串、HTTPS 網站來源與本機迴路位址的 HTTP 網站來源，不接受路徑與結尾斜線。
// 這些參數是從 photo-resources 模板原樣搬來的；photo-resources 與 AI 解析器模板現在都沒有 PhotoBucketName 參數，
// 它們改成匯入這份模板匯出的名稱 (見 infra/contract/shared 與 infra/contract/aiparser，以及 exports_test.go 的 TestPhotoStorageExportMatchesBackendImports)。
func TestPhotoStorageParametersDeclared(t *testing.T) {
	tpl := loadPhotoStorage(t, photoStorageStackTest, nil).Template
	requireEqual(t, "模板宣告的參數", slices.Sorted(maps.Keys(tpl.Parameters)), []string{"Environment", bucketNameParameter, webOriginParameter})

	environment := tpl.Parameters["Environment"]
	requireEqual(t, "Environment 的 AllowedValues", environment.AllowedValues, []string{"test", "prod"})
	if environment.Default != nil {
		t.Errorf("Environment 不應該有預設值 (每次部署都要明確傳入)，實際是 %q", *environment.Default)
	}

	bucket := tpl.Parameters[bucketNameParameter]
	if bucket.Default == nil || *bucket.Default != "" {
		t.Errorf("%s 的預設值應為空字串 (測試環境不給名稱，由 CloudFormation 以 stack 名稱自動產生)", bucketNameParameter)
	}
	bucketPattern := parameterPattern(t, tpl, bucketNameParameter)
	for _, valid := range []string{
		// 空字串：測試環境不給名稱。
		"",
		// 正式的儲存桶名稱。
		prodBucketName,
		// 含句點與數字。
		"my.bucket-name1",
		// 長度的下限 (3 個字元) 與上限 (63 個字元)。
		"abc",
		strings.Repeat("a", 63),
	} {
		if !bucketPattern.MatchString(valid) {
			t.Errorf("%s 的 AllowedPattern 應該接受 %q", bucketNameParameter, valid)
		}
	}
	for _, invalid := range []string{
		// 含大寫。
		"Naver-Blog-Download-Jobs",
		// 太短 (2 個字元)。
		"ab",
		// 太長 (64 個字元)。
		strings.Repeat("a", 64),
		// 以連字號開頭。
		"-naver-blog-download-jobs",
		// 以連字號結尾。
		"naver-blog-download-jobs-",
		// 含底線。
		"naver_blog_download_jobs",
		// 含空白。
		"naver blog",
	} {
		if bucketPattern.MatchString(invalid) {
			t.Errorf("%s 的 AllowedPattern 不應該接受 %q", bucketNameParameter, invalid)
		}
	}

	origin := tpl.Parameters[webOriginParameter]
	if !origin.NoEcho {
		t.Errorf("%s 是受保護的值，應該設 NoEcho: true", webOriginParameter)
	}
	if origin.Default == nil || *origin.Default != "" {
		t.Errorf("%s 的預設值應為空字串 (正式環境不給值，儲存桶就不設 CORS)", webOriginParameter)
	}
	originPattern := parameterPattern(t, tpl, webOriginParameter)
	for _, valid := range []string{
		// 空字串：沒有網頁來源，儲存桶不設 CORS。
		"",
		fakeWebOrigin,
		"https://web.example.test:8443",
		testStackWebOrigin,
		"http://127.0.0.1:8080",
		"http://[::1]:3000",
	} {
		if !originPattern.MatchString(valid) {
			t.Errorf("%s 的 AllowedPattern 應該接受 %q", webOriginParameter, valid)
		}
	}
	for _, invalid := range []string{
		// 結尾斜線與路徑。
		fakeWebOrigin + "/",
		fakeWebOrigin + "/path",
		// 非本機的 HTTP 網站。
		"http://web.example.test",
		// 沒有通訊協定。
		"web.example.test",
		// 只有通訊協定。
		"https://",
		// 本機位址帶路徑。
		"http://localhost/path",
		// 任何來源。
		"*",
	} {
		if originPattern.MatchString(invalid) {
			t.Errorf("%s 的 AllowedPattern 不應該接受 %q", webOriginParameter, invalid)
		}
	}
}

// TestPhotoStorageParameterFiles 確認兩個參數檔：只含模板宣告的參數、不含受保護的網頁來源，Environment 與檔名相符；
// 正式參數檔寫出盤點到的既有儲存桶名稱 (匯入接管時名稱必須一致)，測試參數檔只有 Environment (儲存桶名稱由 CloudFormation 產生，只存在 stack)。
func TestPhotoStorageParameterFiles(t *testing.T) {
	prodValues := [][2]string{
		{"Environment", "prod"},
		{bucketNameParameter, prodBucketName},
	}
	testValues := [][2]string{
		{"Environment", "test"},
	}
	wantValues := map[string][][2]string{
		photoStorageStackTest: testValues,
		photoStorageStackProd: prodValues,
	}

	for _, stack := range photoStorageStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoStorage(t, stack, nil)
			for name := range view.Given {
				if _, declared := view.Template.Parameters[name]; !declared {
					t.Errorf("%s 的參數檔含有模板沒宣告的參數 %s", stack, name)
				}
			}
			if _, found := view.Given[webOriginParameter]; found {
				t.Errorf("%s 的參數檔不應該含有 %s：網頁來源是只存在 stack 的受保護值，不寫進 repo", stack, webOriginParameter)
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
			if prefix := strings.TrimSuffix(stack, "-photo-storage"); view.Given["Environment"] != prefix {
				t.Errorf("%s 的參數檔 Environment 應與檔名的環境前綴 %q 相同，實際是 %q", stack, prefix, view.Given["Environment"])
			}
		})
	}
}

// TestPhotoStorageConditionsFollowEnvironment 確認每個條件在兩個環境下的結果：
// 沒有列在「成立」清單的條件一律必須是不成立，所以新增條件時要同步更新這張表。
func TestPhotoStorageConditionsFollowEnvironment(t *testing.T) {
	testTrue := []string{
		"CleanUpIncompleteUploads",
	}
	prodTrue := []string{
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

	requireConditions(t, loadPhotoStorage(t, photoStorageStackTest, nil), testTrue)
	requireConditions(t, loadPhotoStorage(t, photoStorageStackProd, nil), prodTrue)

	// 有給網頁來源時 (本機建立測試 stack 時額外傳入)，HasWebOrigin 才成立。
	withOrigin := loadPhotoStorage(t, photoStorageStackTest, map[string]string{webOriginParameter: fakeWebOrigin})
	requireConditions(t, withOrigin, append(slices.Clone(testTrue), "HasWebOrigin"))

	// packages/ 的到期規則在兩個環境都有，不再由條件決定，所以已移除的條件不能留在模板裡
	// (留著只會讓人誤以為兩個環境的 packages/ 規則還有差異)。
	for _, stack := range photoStorageStacks {
		tpl := loadPhotoStorage(t, stack, nil).Template
		if _, declared := tpl.Conditions[removedPackagesCondition]; declared {
			t.Errorf("%s：模板不應該再宣告條件 %s：packages/ 的到期規則在兩個環境都有，不再由條件決定", stack, removedPackagesCondition)
		}
	}
}

// TestPhotoStorageHasNoMappings 確認兩個環境的模板都沒有 Mappings 區段：
// 兩個環境的版本控制都是 Suspended 並直接寫在儲存桶裡，不再需要以環境為鍵的固定值，
// 所以用來區分兩個環境版本控制的 EnvironmentSettings 已經移除，也不能再放別的對照表。
func TestPhotoStorageHasNoMappings(t *testing.T) {
	for _, stack := range photoStorageStacks {
		t.Run(stack, func(t *testing.T) {
			tpl := loadPhotoStorage(t, stack, nil).Template
			if tpl.Mappings != nil {
				t.Errorf("%s：模板不應該有 Mappings 區段 (第 %d 行)：兩個環境的版本控制相同，不需要以環境為鍵的對照表", stack, tpl.Mappings.Line)
			}
		})
	}
}

// TestPhotoStorageReferenceOnlyFunctionalConditions 確認資源與輸出只引用「以功能命名」的條件：
// 引用的條件都有宣告、條件名稱不含環境名稱 (test、prod)，而且 Fn::Equals 這類比對只寫在 Conditions 區段、不出現在資源裡。
func TestPhotoStorageReferenceOnlyFunctionalConditions(t *testing.T) {
	tpl := loadPhotoStorage(t, photoStorageStackTest, nil).Template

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
				t.Errorf("條件 %s 的名稱含有環境名稱 %s：條件要以功能命名 (例如 ExpireTemporaryPackages)，不以環境命名", name, environmentName)
			}
		}
	}
}

// spectra-scenario: infrastructure-environments / Compare the bucket retention of the two environments
// spectra-scenario: infrastructure-environments / Compare the bucket retention of the two environments / Bucket retention per environment
//
// TestPhotoStorageProductionBucket 確認正式儲存桶只保留暫存資料：
// 版本控制是 Suspended (不保留舊版本)；生命週期剛好三條規則，依序是
// expire-jobs (jobs/ 1 天到期，沒有清除中斷的分段上傳)、expire-packages (packages/ 1 天到期，中斷的分段上傳 1 天後清除)、
// clean-up-old-versions (整個儲存桶：舊版本 1 天後刪除、清掉只剩刪除標記的物件)；
// 另外確認加密含禁止 SSE-C、擁有權、公開存取封鎖、沒有 CORS。
func TestPhotoStorageProductionBucket(t *testing.T) {
	view := loadPhotoStorage(t, photoStorageStackProd, nil)

	bucket := view.properties(t, photoBucketID)
	// bucketWhat 是失敗訊息裡指出受檢儲存桶的名稱。
	const bucketWhat = "正式儲存桶"
	requireFieldNames(t, bucketWhat, bucket, "BucketEncryption", "BucketName", "LifecycleConfiguration", "OwnershipControls", "PublicAccessBlockConfiguration", "VersioningConfiguration")
	requireString(t, bucketWhat+" 的 BucketName", bucket["BucketName"], prodBucketName)
	requireString(t, bucketWhat+" 的版本控制", mustDig(t, bucketWhat, bucket, "VersioningConfiguration", "Status"), "Suspended")
	requireBucketBaseline(t, bucketWhat, bucket)
	rules := mustList(t, bucketWhat+" 的生命週期規則", mustDig(t, bucketWhat, bucket, "LifecycleConfiguration", "Rules"), 3)
	requireLifecycleRule(t, bucketWhat+" 的 jobs/ 規則", rules[0], "expire-jobs", "jobs/", "")
	requireLifecycleRule(t, bucketWhat+" 的 packages/ 規則", rules[1], "expire-packages", "packages/", "1")
	requireCleanUpOldVersionsRule(t, bucketWhat+" 的舊版本清理規則", rules[2])
}

// spectra-scenario: infrastructure-environments / Compare the bucket retention of the two environments
// spectra-scenario: infrastructure-environments / Compare the bucket retention of the two environments / Bucket retention per environment
//
// TestPhotoStorageTestEnvironmentBucket 確認測試環境的儲存桶：
// 不指定名稱 (由 CloudFormation 以 stack 名稱自動產生)、版本控制是 Suspended (與正式環境相同)，
// 生命週期剛好三條規則：jobs/ 與 packages/ 都 1 天到期並清除中斷的上傳 (1 天後)，第三條是清理舊版本與刪除標記的 clean-up-old-versions；
// 沒有給網頁來源時不設 CORS，給了網頁來源才設 CORS。
func TestPhotoStorageTestEnvironmentBucket(t *testing.T) {
	view := loadPhotoStorage(t, photoStorageStackTest, nil)

	bucket := view.properties(t, photoBucketID)
	// bucketWhat 是失敗訊息裡指出受檢儲存桶的名稱。
	const bucketWhat = "測試儲存桶"
	requireFieldNames(t, bucketWhat, bucket, "BucketEncryption", "LifecycleConfiguration", "OwnershipControls", "PublicAccessBlockConfiguration", "VersioningConfiguration")
	requireString(t, bucketWhat+" 的版本控制", mustDig(t, bucketWhat, bucket, "VersioningConfiguration", "Status"), "Suspended")
	requireBucketBaseline(t, bucketWhat, bucket)
	rules := mustList(t, bucketWhat+" 的生命週期規則", mustDig(t, bucketWhat, bucket, "LifecycleConfiguration", "Rules"), 3)
	requireLifecycleRule(t, bucketWhat+" 的 jobs/ 規則", rules[0], "expire-jobs", "jobs/", "1")
	requireLifecycleRule(t, bucketWhat+" 的 packages/ 規則", rules[1], "expire-packages", "packages/", "1")
	requireCleanUpOldVersionsRule(t, bucketWhat+" 的舊版本清理規則", rules[2])

	// 有給網頁來源 (本機建立 stack 時額外傳入) 才設定 CORS。
	withOrigin := loadPhotoStorage(t, photoStorageStackTest, map[string]string{webOriginParameter: fakeWebOrigin})
	corsBucket := withOrigin.properties(t, photoBucketID)
	requireFieldNames(t, bucketWhat+" (有網頁來源)", corsBucket, "BucketEncryption", "CorsConfiguration", "LifecycleConfiguration", "OwnershipControls", "PublicAccessBlockConfiguration", "VersioningConfiguration")
	corsRules := mustList(t, bucketWhat+" 的 CORS 規則", mustDig(t, bucketWhat, corsBucket, "CorsConfiguration", "CorsRules"), 1)
	corsRule := mustObject(t, bucketWhat+" 的 CORS 規則", corsRules[0])
	requireFieldNames(t, bucketWhat+" 的 CORS 規則", corsRule, "AllowedMethods", "AllowedOrigins", "MaxAge")
	requireStrings(t, bucketWhat+" 的 AllowedOrigins", corsRule["AllowedOrigins"], fakeWebOrigin)
	requireStrings(t, bucketWhat+" 的 AllowedMethods", corsRule["AllowedMethods"], "GET", "HEAD")
	requireString(t, bucketWhat+" 的 MaxAge", corsRule["MaxAge"], "300")
}

// spectra-scenario: infrastructure-environments / Keep the bucket in the photo storage template
//
// TestPhotoStorageExports 確認兩個環境的輸出與 export：只有 PhotoBucketName 一個，值是儲存桶的 Ref，
// export 名稱是 ${Environment}-PhotoBucketName (其他 stack 以 Fn::ImportValue 匯入，名稱被匯入後不能改)，而且沒有條件。
// 這個輸出與 export 名稱和搬移之前 photo-resources 模板輸出的完全相同，已經存在的匯入方不受影響。
func TestPhotoStorageExports(t *testing.T) {
	wantOutputs := []struct {
		// name 是輸出名稱。
		name string
		// value 是輸出值化簡後的樣子。
		value string
		// exportSuffix 是 export 名稱接在「<環境>-」之後的部分。
		exportSuffix string
	}{
		{photoBucketOutput, "${PhotoBucket}", "PhotoBucketName"},
	}

	for _, stack := range photoStorageStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoStorage(t, stack, nil)
			environment := view.Effective["Environment"]
			requireEqual(t, stack+" 的輸出", slices.Sorted(maps.Keys(view.Template.Outputs)), []string{photoBucketOutput})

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
		})
	}
}

// spectra-scenario: infrastructure-environments / Keep production data when a stack is deleted
func TestPhotoStorageKeepProductionDataOnStackDelete(t *testing.T) {
	view := loadPhotoStorage(t, photoStorageStackProd, nil)
	for _, rule := range photoStorageResourceTypes {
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
func TestPhotoStorageCleanUpAfterFailedCreation(t *testing.T) {
	for _, stack := range photoStorageStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoStorage(t, stack, nil)
			for _, rule := range photoStorageResourceTypes {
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

// spectra-scenario: infrastructure-environments / Keep production data when a stack is deleted
//
// TestPhotoStorageDeletionPolicyClassification 確認模板裡每個資源的刪除政策都符合根套件的分類表 (見 contract.CheckDeletionPolicies)：
// 儲存桶是 RetainExceptOnCreate 加上 UpdateReplacePolicy 的 Retain，沒有列在分類表裡的資源類型也算失敗。
// 分類表本身的檢查 (TestDeletionClassificationTable) 四份模板共用，只在根套件做一次。
func TestPhotoStorageDeletionPolicyClassification(t *testing.T) {
	requireDeletionPolicyClassification(t, loadPhotoStorage(t, photoStorageStackTest, nil).Template)
}

// spectra-scenario: infrastructure-environments / Keep account identifiers out of the templates
//
// TestPhotoStorageFilesHaveNoAccountIdentifiers 確認照片儲存模板與它的兩個參數檔 (測試與正式) 沒有任何 12 位數字：
// 不寫死帳號 ID，也不含帳號 ID 的 ARN，帳號一律用 ${AWS::AccountId} 取得。
// 其他模板的對應檢查是 TestPlatformFilesHaveNoAccountIdentifiers (API Gateway) 與 infra/contract/shared 的 TestSharedFilesHaveNoAccountIdentifiers (photo-resources)，各自涵蓋自己的模板與參數檔。
func TestPhotoStorageFilesHaveNoAccountIdentifiers(t *testing.T) {
	// 模板與它的兩個參數檔都必須存在，也必須乾淨：
	// 檔案不存在時 requireNoAccountIdentifiers 會讓測試失敗，不會略過。
	for _, path := range []string{
		PhotoStorageTemplate,
		contract.ParameterFilePath(photoStorageStackTest),
		contract.ParameterFilePath(photoStorageStackProd),
	} {
		t.Run(path, func(t *testing.T) {
			requireNoAccountIdentifiers(t, path)
		})
	}
}
