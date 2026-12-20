package aiparser

import (
	"maps"
	"slices"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

const (
	// goEventInvokeConfigID 是 Go 函式的非同步呼叫設定資源的邏輯名稱。
	goEventInvokeConfigID = "GoEventInvokeConfig"
	// eventInvokeConfigType 是 Lambda 非同步呼叫設定的資源類型。
	eventInvokeConfigType = "AWS::Lambda::EventInvokeConfig"
	// submissionLifetimeSourceFile 是 Python 任務規則的原始碼檔案，以 repo 根目錄起算；
	// 它屬於 Python 後端發版線，這個套件只以文字讀它的 submissionLifetimeConstantName 那一行，不執行 Python。
	submissionLifetimeSourceFile = "apps/backend/src/jobs/service.py"
	// submissionLifetimeConstantName 是 submissionLifetimeSourceFile 裡存放「任務從建立起算的期限 (秒)」的常數名稱，AI 任務與一般任務共用。
	submissionLifetimeConstantName = "SUBMISSION_LIFETIME_SECONDS"
	// wantGoMaximumEventAgeInSeconds 是 spec 範例表「Settings per function」最後一列寫的 Go 函式最長保留時間 (化簡後是字串)。
	wantGoMaximumEventAgeInSeconds = "480"
)

// goEventAgeLifetime 描述 Go 函式的非同步呼叫設定，以及它的事件最長保留時間要等於的 Python 期限常數 (任務期限)。
var goEventAgeLifetime = contract.EventAgeLifetime{
	TemplatePath: AIParserTemplate,
	ConfigID:     goEventInvokeConfigID,
	FunctionID:   goFunctionID,
	SourceFile:   submissionLifetimeSourceFile,
	ConstantName: submissionLifetimeConstantName,
}

// spectra-scenario: infrastructure-environments / Declare the settings for every function that receives asynchronous events
// spectra-scenario: infrastructure-environments / Declare the settings for every function that receives asynchronous events / Settings per function
// spectra-scenario: infrastructure-environments / Delete the settings with their template definition
//
// TestAIParserEventInvokeConfigSettings 確認兩個環境的 AI 解析器模板都剛好有一個非同步呼叫設定 (不論條件，模板裡也沒有別的)，
// 以 Ref 指向 Go 函式、套用在 $LATEST、重試 2 次、最長保留 480 秒 (spec 範例表「Settings per function」最後一列)，
// 而且只有這四個屬性 (沒有失敗時的轉送目的地 DestinationConfig)，也沒有條件、刪除政策與取代政策 (從模板移除時就從函式上移除)。
func TestAIParserEventInvokeConfigSettings(t *testing.T) {
	for _, environment := range aiParserEnvironments {
		t.Run(environment, func(t *testing.T) {
			view := loadAIParser(t, environment)

			var declaredIDs []string
			for _, logicalID := range slices.Sorted(maps.Keys(view.Template.Resources)) {
				if view.Template.Resources[logicalID].Type == eventInvokeConfigType {
					declaredIDs = append(declaredIDs, logicalID)
				}
			}
			requireEqual(t, view.Name+" 模板宣告的 "+eventInvokeConfigType, declaredIDs, []string{goEventInvokeConfigID})

			what := view.Name + " 的 " + goEventInvokeConfigID
			resource, active := view.Active[goEventInvokeConfigID]
			if !active {
				t.Fatalf("%s：應該建立非同步呼叫設定 %s (函式 %s)，實際沒有", view.Name, goEventInvokeConfigID, goFunctionID)
			}
			if resource.Condition != "" {
				t.Errorf("%s 不應該有條件 (兩個環境都要建立)，實際是 %q", what, resource.Condition)
			}
			if resource.DeletionPolicy != "" || resource.UpdateReplacePolicy != "" {
				t.Errorf("%s 應使用預設的刪除行為 (不寫 DeletionPolicy 與 UpdateReplacePolicy)，實際是 DeletionPolicy %q、UpdateReplacePolicy %q",
					what, resource.DeletionPolicy, resource.UpdateReplacePolicy)
			}

			properties := view.properties(t, goEventInvokeConfigID)
			requireFieldNames(t, what, properties, "FunctionName", "Qualifier", "MaximumRetryAttempts", "MaximumEventAgeInSeconds")
			// Lambda 函式的 Ref 化簡後寫成 ${邏輯名稱}，代表名稱來自模板裡的 Go 函式，不是寫死的名稱。
			requireString(t, what+" 的 FunctionName", properties["FunctionName"], "${"+goFunctionID+"}")
			requireString(t, what+" 的 Qualifier", properties["Qualifier"], "$LATEST")
			requireString(t, what+" 的 MaximumRetryAttempts", properties["MaximumRetryAttempts"], "2")
			requireString(t, what+" 的 MaximumEventAgeInSeconds", properties["MaximumEventAgeInSeconds"], wantGoMaximumEventAgeInSeconds)
		})
	}
}

// spectra-scenario: infrastructure-environments / Keep the maximum event age equal to the work lifetime
//
// TestAIParserEventAgeMatchesWorkLifetime 讀真實的 apps/backend/src/jobs/service.py 裡的 SUBMISSION_LIFETIME_SECONDS (以文字讀取，不執行 Python)，
// 要求兩個環境的 Go 函式非同步呼叫設定的最長保留時間等於它；不相等時的訊息寫出 Python 檔案、常數、模板與函式。
// 這個檢查由 Backend Go CI 執行，它的觸發路徑不含 Python 原始碼；但同一個常數也決定 photo-resources 兩支函式的保留時間，
// 只改常數時 Backend CI 的 infra/contract/shared 會先失敗，改了常數與 photo-resources 模板時，模板的變更會觸發 Backend Go CI 跑到這裡。
func TestAIParserEventAgeMatchesWorkLifetime(t *testing.T) {
	lifetimeSeconds, err := contract.ReadPythonIntegerConstant(submissionLifetimeSourceFile, submissionLifetimeConstantName, []byte(readRepoText(t, submissionLifetimeSourceFile)))
	if err != nil {
		t.Fatal(err)
	}
	for _, environment := range aiParserEnvironments {
		t.Run(environment, func(t *testing.T) {
			view := loadAIParser(t, environment)
			properties := view.properties(t, goEventInvokeConfigID)
			if err := contract.CheckEventAgeMatchesLifetime(goEventAgeLifetime, lifetimeSeconds, properties["MaximumEventAgeInSeconds"]); err != nil {
				t.Errorf("%s：%v", view.Name, err)
			}
		})
	}
}
