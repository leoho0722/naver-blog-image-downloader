package shared

import (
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
)

// jobServiceEventAgeLifetime 描述任務服務函式的非同步呼叫設定，以及它的事件最長保留時間要等於的 Python 期限常數 (任務期限)；
// photoEventInvokeConfigs 與 TestEventAgeLifetimeExamples 的樣本都用它。
var jobServiceEventAgeLifetime = contract.EventAgeLifetime{
	TemplatePath: PhotoResourcesTemplate,
	ConfigID:     jobServiceEventInvokeConfigID,
	FunctionID:   jobServiceFunctionID,
	SourceFile:   contract.SubmissionLifetimeSourceFile,
	ConstantName: contract.SubmissionLifetimeConstantName,
}

// photoEventInvokeConfigs 是 photo-resources 在每個環境都會建立的三個非同步呼叫設定，順序同 spec 範例表「Settings per function」的前三列：
// 照片函式與任務服務函式處理的是任務，保留時間等於任務期限 SUBMISSION_LIFETIME_SECONDS；打包服務函式處理的是打包，等於打包期限 PACKAGE_LIFETIME_SECONDS。
// 它們是可由模板重建的附屬資源 (預設的刪除行為)，所以不列進 photoResourceTypes：那份清單也被「刪除 stack 時保留正式資料」的檢查使用。
var photoEventInvokeConfigs = []contract.EventInvokeConfigExpectation{
	{
		Lifetime: contract.EventAgeLifetime{
			TemplatePath: PhotoResourcesTemplate,
			ConfigID:     pythonEventInvokeConfigID,
			FunctionID:   pythonFunctionID,
			SourceFile:   contract.SubmissionLifetimeSourceFile,
			ConstantName: contract.SubmissionLifetimeConstantName,
		},
		MaximumEventAgeInSeconds: "480",
	},
	{
		Lifetime: contract.EventAgeLifetime{
			TemplatePath: PhotoResourcesTemplate,
			ConfigID:     packagerEventInvokeConfigID,
			FunctionID:   packagerFunctionID,
			SourceFile:   packageLifetimeSourceFile,
			ConstantName: packageLifetimeConstantName,
		},
		MaximumEventAgeInSeconds: "180",
	},
	{
		Lifetime:                 jobServiceEventAgeLifetime,
		MaximumEventAgeInSeconds: "480",
	},
}

// readLifetimeConstant 讀真實的 Python 原始碼 sourceFile，以 contract.ReadRepoPythonIntegerConstant 取出期限常數 constantName 的秒數；
// 檔案讀不到或常數讀不到時讓測試立刻失敗 (錯誤訊息寫明檔案、常數與改法)。
func readLifetimeConstant(t *testing.T, sourceFile, constantName string) int {
	t.Helper()
	seconds, err := contract.ReadRepoPythonIntegerConstant(sourceFile, constantName)
	if err != nil {
		t.Fatal(err)
	}
	return seconds
}

// spectra-scenario: infrastructure-environments / Declare the settings for every function that receives asynchronous events
// spectra-scenario: infrastructure-environments / Declare the settings for every function that receives asynchronous events / Settings per function
// spectra-scenario: infrastructure-environments / Delete the settings with their template definition
//
// TestPhotoResourcesEventInvokeConfigSettings 確認兩個環境的 photo-resources 都剛好有三個非同步呼叫設定 (photoEventInvokeConfigs)，不多也不少，
// 指向的函式、版本、重試次數與最長保留時間如 spec 範例表「Settings per function」，也沒有條件與刪除政策；檢查的規則見 contract.CheckEventInvokeConfigs。
func TestPhotoResourcesEventInvokeConfigSettings(t *testing.T) {
	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)
			for _, problem := range contract.CheckEventInvokeConfigs(view.EnvironmentView, photoEventInvokeConfigs) {
				t.Error(problem)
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
		contract.SubmissionLifetimeConstantName: readLifetimeConstant(t, contract.SubmissionLifetimeSourceFile, contract.SubmissionLifetimeConstantName),
		packageLifetimeConstantName:             readLifetimeConstant(t, packageLifetimeSourceFile, packageLifetimeConstantName),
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
// 每個樣本都走和 TestPhotoResourcesEventAgeMatchesWorkLifetime 相同的順序：先讀常數，讀得到才比較；樣本用任務服務函式的設定 (jobServiceEventAgeLifetime)。
func TestEventAgeLifetimeExamples(t *testing.T) {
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
			wantMessageParts: []string{contract.SubmissionLifetimeSourceFile, contract.SubmissionLifetimeConstantName, PhotoResourcesTemplate, jobServiceFunctionID, "600", "480", "還沒逾期"},
		},
		{
			name:             "期限 300、保留 480 (範例表第三列)：失敗，已經逾期的任務的事件還會留著",
			source:           pythonSource("SUBMISSION_LIFETIME_SECONDS = 300"),
			eventAge:         "480",
			wantFailure:      true,
			wantMessageParts: []string{contract.SubmissionLifetimeSourceFile, contract.SubmissionLifetimeConstantName, PhotoResourcesTemplate, jobServiceFunctionID, "300", "480", "已經逾期"},
		},
		{
			name:             "Python 原始碼沒有那一行、保留 480 (範例表第四列)：讀取失敗，不比較",
			source:           pythonSource("JOB_NOT_FOUND_MESSAGE = \"找不到這個任務\""),
			eventAge:         "480",
			wantFailure:      true,
			wantMessageParts: []string{contract.SubmissionLifetimeSourceFile, contract.SubmissionLifetimeConstantName, "讀不到常數"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lifetimeSeconds, err := contract.ReadPythonIntegerConstant(contract.SubmissionLifetimeSourceFile, contract.SubmissionLifetimeConstantName, []byte(tc.source))
			if err == nil {
				err = contract.CheckEventAgeMatchesLifetime(jobServiceEventAgeLifetime, lifetimeSeconds, tc.eventAge)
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
