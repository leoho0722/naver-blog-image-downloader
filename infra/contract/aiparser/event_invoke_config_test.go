package aiparser

import (
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// goEventInvokeConfigID 是 Go 函式的非同步呼叫設定資源的邏輯名稱。
const goEventInvokeConfigID = "GoEventInvokeConfig"

// goEventInvokeConfig 是 AI 解析器模板唯一的非同步呼叫設定 (Go 函式)，保留時間等於任務期限；秒數是 spec 範例表「Settings per function」最後一列寫的。
var goEventInvokeConfig = contract.EventInvokeConfigExpectation{
	Lifetime: contract.EventAgeLifetime{
		TemplatePath: AIParserTemplate,
		ConfigID:     goEventInvokeConfigID,
		FunctionID:   goFunctionID,
		SourceFile:   contract.SubmissionLifetimeSourceFile,
		ConstantName: contract.SubmissionLifetimeConstantName,
	},
	MaximumEventAgeInSeconds: "480",
}

// spectra-scenario: infrastructure-environments / Declare the settings for every function that receives asynchronous events
// spectra-scenario: infrastructure-environments / Declare the settings for every function that receives asynchronous events / Settings per function
// spectra-scenario: infrastructure-environments / Delete the settings with their template definition
//
// TestAIParserEventInvokeConfigSettings 確認兩個環境的 AI 解析器模板都剛好有一個非同步呼叫設定 (goEventInvokeConfig)，
// 指向的函式、版本、重試次數與最長保留時間如 spec 範例表「Settings per function」最後一列，也沒有條件與刪除政策；檢查的規則見 contract.CheckEventInvokeConfigs。
// 根套件的檢查要用它自己的檢視，所以這裡直接以 contract.LoadEnvironmentView 載入，不用這個套件的 loadAIParser。
func TestAIParserEventInvokeConfigSettings(t *testing.T) {
	for _, environment := range aiParserEnvironments {
		t.Run(environment, func(t *testing.T) {
			view, err := contract.LoadEnvironmentView(AIParserTemplate, environment+"-ai-parser", nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, problem := range contract.CheckEventInvokeConfigs(view, []contract.EventInvokeConfigExpectation{goEventInvokeConfig}) {
				t.Error(problem)
			}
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
	lifetimeSeconds, err := contract.ReadRepoPythonIntegerConstant(contract.SubmissionLifetimeSourceFile, contract.SubmissionLifetimeConstantName)
	if err != nil {
		t.Fatal(err)
	}
	for _, environment := range aiParserEnvironments {
		t.Run(environment, func(t *testing.T) {
			view := loadAIParser(t, environment)
			properties := view.properties(t, goEventInvokeConfigID)
			if err := contract.CheckEventAgeMatchesLifetime(goEventInvokeConfig.Lifetime, lifetimeSeconds, properties["MaximumEventAgeInSeconds"]); err != nil {
				t.Errorf("%s：%v", view.Name, err)
			}
		})
	}
}
