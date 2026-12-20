package shared

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

const (
	// pythonEventInvokeConfigID 是照片函式 (擷取 worker) 的非同步呼叫設定資源的邏輯名稱。
	pythonEventInvokeConfigID = "PythonEventInvokeConfig"
	// packagerEventInvokeConfigID 是打包服務函式的非同步呼叫設定資源的邏輯名稱。
	packagerEventInvokeConfigID = "PackagerEventInvokeConfig"
	// jobServiceEventInvokeConfigID 是任務服務函式的非同步呼叫設定資源的邏輯名稱。
	jobServiceEventInvokeConfigID = "JobServiceEventInvokeConfig"
	// eventInvokeConfigType 是 Lambda 非同步呼叫設定的資源類型。
	eventInvokeConfigType = "AWS::Lambda::EventInvokeConfig"
	// eventInvokeConfigQualifier 是非同步呼叫設定套用的版本：函式沒有發布版本或別名，所以設定在 $LATEST。
	eventInvokeConfigQualifier = "$LATEST"
	// eventInvokeConfigRetryAttempts 是非同步呼叫設定的重試次數 (化簡後是字串)：維持 Lambda 預設的 2 次。
	eventInvokeConfigRetryAttempts = "2"
	// submissionLifetimeSourceFile 是 Python 任務規則的原始碼檔案，以 repo 根目錄起算；
	// 它屬於 Python 後端發版線，這個套件只以文字讀它的 submissionLifetimeConstantName 那一行，不執行 Python。
	submissionLifetimeSourceFile = "apps/backend/src/jobs/service.py"
	// submissionLifetimeConstantName 是 submissionLifetimeSourceFile 裡存放「任務從建立起算的期限 (秒)」的常數名稱。
	submissionLifetimeConstantName = "SUBMISSION_LIFETIME_SECONDS"
)

// photoEventInvokeConfig 是 photo-resources 的一個非同步呼叫設定的預期。
type photoEventInvokeConfig struct {
	// Lifetime 描述這個設定 (模板、設定與函式的邏輯名稱) 與它的事件最長保留時間要等於的 Python 期限常數。
	Lifetime contract.EventAgeLifetime
	// WantMaximumEventAgeInSeconds 是 spec 範例表「Settings per function」寫的最長保留時間 (化簡後是字串)。
	WantMaximumEventAgeInSeconds string
}

// photoEventInvokeConfigs 是 photo-resources 在每個環境都會建立的三個非同步呼叫設定，順序同 spec 範例表「Settings per function」的前三列：
// 照片函式與任務服務函式處理的是任務，保留時間等於任務期限 SUBMISSION_LIFETIME_SECONDS；打包服務函式處理的是打包，等於打包期限 PACKAGE_LIFETIME_SECONDS。
// 它們是可由模板重建的附屬資源 (預設的刪除行為)，所以不列進 photoResourceTypes：那份清單也被「刪除 stack 時保留正式資料」的檢查使用。
var photoEventInvokeConfigs = []photoEventInvokeConfig{
	{
		Lifetime: contract.EventAgeLifetime{
			TemplatePath: PhotoResourcesTemplate,
			ConfigID:     pythonEventInvokeConfigID,
			FunctionID:   pythonFunctionID,
			SourceFile:   submissionLifetimeSourceFile,
			ConstantName: submissionLifetimeConstantName,
		},
		WantMaximumEventAgeInSeconds: "480",
	},
	{
		Lifetime: contract.EventAgeLifetime{
			TemplatePath: PhotoResourcesTemplate,
			ConfigID:     packagerEventInvokeConfigID,
			FunctionID:   packagerFunctionID,
			SourceFile:   packageLifetimeSourceFile,
			ConstantName: packageLifetimeConstantName,
		},
		WantMaximumEventAgeInSeconds: "180",
	},
	{
		Lifetime: contract.EventAgeLifetime{
			TemplatePath: PhotoResourcesTemplate,
			ConfigID:     jobServiceEventInvokeConfigID,
			FunctionID:   jobServiceFunctionID,
			SourceFile:   submissionLifetimeSourceFile,
			ConstantName: submissionLifetimeConstantName,
		},
		WantMaximumEventAgeInSeconds: "480",
	},
}

// readLifetimeConstant 讀真實的 Python 原始碼 sourceFile，以 contract.ReadPythonIntegerConstant 取出期限常數 constantName 的秒數；
// 檔案讀不到或常數讀不到時讓測試立刻失敗 (錯誤訊息寫明檔案、常數與改法)。
func readLifetimeConstant(t *testing.T, sourceFile, constantName string) int {
	t.Helper()
	seconds, err := contract.ReadPythonIntegerConstant(sourceFile, constantName, []byte(readRepoText(t, sourceFile)))
	if err != nil {
		t.Fatal(err)
	}
	return seconds
}

// spectra-scenario: infrastructure-environments / Declare the settings for every function that receives asynchronous events
// spectra-scenario: infrastructure-environments / Declare the settings for every function that receives asynchronous events / Settings per function
// spectra-scenario: infrastructure-environments / Delete the settings with their template definition
//
// TestPhotoResourcesEventInvokeConfigSettings 確認兩個環境的 photo-resources 都剛好有三個非同步呼叫設定，不多也不少 (不論條件，模板裡也沒有別的)，
// 各自以 Ref 指向一支函式、套用在 $LATEST、重試 2 次、最長保留時間如 spec 範例表「Settings per function」，
// 而且只有這四個屬性 (沒有失敗時的轉送目的地 DestinationConfig)，也沒有條件、刪除政策與取代政策 (從模板移除時就從函式上移除)。
func TestPhotoResourcesEventInvokeConfigSettings(t *testing.T) {
	wantIDs := make([]string, 0, len(photoEventInvokeConfigs))
	for _, config := range photoEventInvokeConfigs {
		wantIDs = append(wantIDs, config.Lifetime.ConfigID)
	}
	slices.Sort(wantIDs)

	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)

			// 模板裡宣告的非同步呼叫設定 (不論條件是否成立) 剛好是這三個。
			var declaredIDs []string
			for _, logicalID := range slices.Sorted(maps.Keys(view.Template.Resources)) {
				if view.Template.Resources[logicalID].Type == eventInvokeConfigType {
					declaredIDs = append(declaredIDs, logicalID)
				}
			}
			requireEqual(t, stack+" 模板宣告的 "+eventInvokeConfigType, declaredIDs, wantIDs)

			for _, config := range photoEventInvokeConfigs {
				what := stack + " 的 " + config.Lifetime.ConfigID
				resource, active := view.Active[config.Lifetime.ConfigID]
				if !active {
					t.Errorf("%s：應該建立非同步呼叫設定 %s (函式 %s)，實際沒有", stack, config.Lifetime.ConfigID, config.Lifetime.FunctionID)
					continue
				}
				if resource.Type != eventInvokeConfigType {
					t.Errorf("%s 的類型應為 %s，實際是 %s", what, eventInvokeConfigType, resource.Type)
				}
				if resource.Condition != "" {
					t.Errorf("%s 不應該有條件 (兩個環境都要建立)，實際是 %q", what, resource.Condition)
				}
				if resource.DeletionPolicy != "" || resource.UpdateReplacePolicy != "" {
					t.Errorf("%s 應使用預設的刪除行為 (不寫 DeletionPolicy 與 UpdateReplacePolicy)，實際是 DeletionPolicy %q、UpdateReplacePolicy %q",
						what, resource.DeletionPolicy, resource.UpdateReplacePolicy)
				}

				properties := view.properties(t, config.Lifetime.ConfigID)
				requireFieldNames(t, what, properties, "FunctionName", "Qualifier", "MaximumRetryAttempts", "MaximumEventAgeInSeconds")
				// Lambda 函式的 Ref 化簡後寫成 ${邏輯名稱}，代表名稱來自模板裡的那支函式，不是寫死的名稱。
				requireString(t, what+" 的 FunctionName", properties["FunctionName"], "${"+config.Lifetime.FunctionID+"}")
				requireString(t, what+" 的 Qualifier", properties["Qualifier"], eventInvokeConfigQualifier)
				requireString(t, what+" 的 MaximumRetryAttempts", properties["MaximumRetryAttempts"], eventInvokeConfigRetryAttempts)
				requireString(t, what+" 的 MaximumEventAgeInSeconds", properties["MaximumEventAgeInSeconds"], config.WantMaximumEventAgeInSeconds)
			}
		})
	}
}

// spectra-scenario: infrastructure-environments / Keep the maximum event age equal to the work lifetime
//
// TestPhotoResourcesEventAgeMatchesWorkLifetime 讀真實的 Python 原始碼裡的兩個期限常數 (apps/backend/src/jobs/service.py 的 SUBMISSION_LIFETIME_SECONDS
// 與 apps/backend/src/packager/service.py 的 PACKAGE_LIFETIME_SECONDS，以文字讀取，不執行 Python)，
// 要求兩個環境的三個非同步呼叫設定的最長保留時間都等於各自處理的工作的期限；不相等時的訊息寫出 Python 檔案、常數、模板與函式。
func TestPhotoResourcesEventAgeMatchesWorkLifetime(t *testing.T) {
	lifetimes := map[string]int{
		submissionLifetimeConstantName: readLifetimeConstant(t, submissionLifetimeSourceFile, submissionLifetimeConstantName),
		packageLifetimeConstantName:    readLifetimeConstant(t, packageLifetimeSourceFile, packageLifetimeConstantName),
	}
	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)
			for _, config := range photoEventInvokeConfigs {
				properties := view.properties(t, config.Lifetime.ConfigID)
				lifetimeSeconds := lifetimes[config.Lifetime.ConstantName]
				if err := contract.CheckEventAgeMatchesLifetime(config.Lifetime, lifetimeSeconds, properties["MaximumEventAgeInSeconds"]); err != nil {
					t.Errorf("%s：%v", stack, err)
				}
			}
		})
	}
}

// spectra-scenario: infrastructure-environments / Keep the maximum event age equal to the work lifetime
// spectra-scenario: infrastructure-environments / Keep the maximum event age equal to the work lifetime / lifetime and event age
//
// TestEventAgeLifetimeExamples 以內嵌的 Python 原始碼與最長保留時間，確認 spec 範例表「lifetime and event age」的四列，不必改真正的檔案：
// 期限 480 對保留 480 通過、600 對 480 失敗、300 對 480 失敗、Python 原始碼沒有那一行則讀取失敗 (不拿來比較)；
// 失敗訊息都要寫出 Python 檔案與常數，比較失敗時還要寫出模板與函式。
// 每個樣本都走和 TestPhotoResourcesEventAgeMatchesWorkLifetime 相同的順序：先讀常數，讀得到才比較；樣本用任務服務函式的設定。
func TestEventAgeLifetimeExamples(t *testing.T) {
	jobService := photoEventInvokeConfigs[2].Lifetime
	if jobService.ConfigID != jobServiceEventInvokeConfigID {
		t.Fatalf("photoEventInvokeConfigs 的第三列應該是 %s，實際是 %s", jobServiceEventInvokeConfigID, jobService.ConfigID)
	}
	cases := []struct {
		// name 是子測試的名稱，失敗時用來分辨是哪一個樣本。
		name string
		// source 是樣本的 Python 原始碼。
		source string
		// eventAge 是樣本的 MaximumEventAgeInSeconds (模板化簡後是字串)。
		eventAge string
		// wantFailure 代表這個樣本預期失敗 (讀不到常數，或兩個數字不相等)。
		wantFailure bool
		// wantMessageParts 是預期失敗時，錯誤訊息必須包含的文字；預期通過時不使用。
		wantMessageParts []string
	}{
		{
			name:             "期限 480、保留 480 (範例表第一列)：通過",
			source:           pythonSource("SUBMISSION_LIFETIME_SECONDS = 480"),
			eventAge:         "480",
			wantFailure:      false,
			wantMessageParts: nil,
		},
		{
			name:             "期限 600、保留 480 (範例表第二列)：失敗，還沒逾期的任務的事件會被丟掉",
			source:           pythonSource("SUBMISSION_LIFETIME_SECONDS = 600"),
			eventAge:         "480",
			wantFailure:      true,
			wantMessageParts: []string{submissionLifetimeSourceFile, submissionLifetimeConstantName, PhotoResourcesTemplate, jobServiceFunctionID, "600", "480", "還沒逾期"},
		},
		{
			name:             "期限 300、保留 480 (範例表第三列)：失敗，已經逾期的任務的事件還會留著",
			source:           pythonSource("SUBMISSION_LIFETIME_SECONDS = 300"),
			eventAge:         "480",
			wantFailure:      true,
			wantMessageParts: []string{submissionLifetimeSourceFile, submissionLifetimeConstantName, PhotoResourcesTemplate, jobServiceFunctionID, "300", "480", "已經逾期"},
		},
		{
			name:             "Python 原始碼沒有那一行、保留 480 (範例表第四列)：讀取失敗，不比較",
			source:           pythonSource("JOB_NOT_FOUND_MESSAGE = \"找不到這個任務\""),
			eventAge:         "480",
			wantFailure:      true,
			wantMessageParts: []string{submissionLifetimeSourceFile, submissionLifetimeConstantName, "讀不到常數"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lifetimeSeconds, err := contract.ReadPythonIntegerConstant(submissionLifetimeSourceFile, submissionLifetimeConstantName, []byte(tc.source))
			if err == nil {
				err = contract.CheckEventAgeMatchesLifetime(jobService, lifetimeSeconds, tc.eventAge)
			}
			if !tc.wantFailure {
				if err != nil {
					t.Fatalf("應該通過，卻失敗：%v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("應該失敗，卻通過 (讀到的期限是 %d 秒，保留時間是 %s 秒)", lifetimeSeconds, tc.eventAge)
			}
			for _, part := range tc.wantMessageParts {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("失敗訊息應該寫出 %q，實際是：%v", part, err)
				}
			}
		})
	}
}
