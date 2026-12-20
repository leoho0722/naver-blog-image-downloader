package contract

import (
	"fmt"
	"strconv"
)

// EventAgeLifetime 描述一個 Lambda 非同步呼叫設定 (AWS::Lambda::EventInvokeConfig) 的事件最長保留時間，應該等於哪一個 Python 期限常數。
// 欄位只用來組出錯誤訊息，讓不相等時看得出是哪份模板的哪個設定、它指向哪支函式，以及要對照哪個檔案的哪個常數。
type EventAgeLifetime struct {
	// TemplatePath 是模板以 repo 根目錄起算的路徑，例如 infra/photo-resources.yaml。
	TemplatePath string
	// ConfigID 是非同步呼叫設定資源的邏輯名稱，例如 PackagerEventInvokeConfig。
	ConfigID string
	// FunctionID 是這個設定指向的函式資源的邏輯名稱，例如 PackagerFunction。
	FunctionID string
	// SourceFile 是期限常數所在的 Python 原始碼，以 repo 根目錄起算，例如 apps/backend/src/packager/service.py。
	SourceFile string
	// ConstantName 是期限常數的名稱，例如 PACKAGE_LIFETIME_SECONDS。
	ConstantName string
}

// describeConfig 把設定的位置整理成一段文字 (例如「模板 infra/photo-resources.yaml 的 PackagerEventInvokeConfig (函式 PackagerFunction 的非同步呼叫設定)」)，只用在錯誤訊息。
func (lifetime EventAgeLifetime) describeConfig() string {
	return fmt.Sprintf("模板 %s 的 %s (函式 %s 的非同步呼叫設定)", lifetime.TemplatePath, lifetime.ConfigID, lifetime.FunctionID)
}

// CheckEventAgeMatchesLifetime 確認非同步呼叫設定的 MaximumEventAgeInSeconds 等於期限常數的值 lifetimeSeconds (從 Python 原始碼讀到的秒數)。
// eventAge 是模板化簡後的 MaximumEventAgeInSeconds，應為字串形式的整數 (例如 "480")。
//
// 事件在任務或打包建立之後才排進佇列，所以保留時間等於期限時，因為待太久而被丟掉的事件，處理的工作一定已經逾期；
// 保留時間比期限短，會丟掉還沒逾期的工作的事件；比期限長，已經逾期的工作的事件還會留在佇列裡等著被處理。
// eventAge 不是字串形式的整數，或兩個數字不相等時回傳錯誤，訊息寫出 Python 檔案、常數、模板、設定與函式，以及改法；相等時回傳 nil。
func CheckEventAgeMatchesLifetime(lifetime EventAgeLifetime, lifetimeSeconds int, eventAge any) error {
	text, isText := eventAge.(string)
	if !isText {
		return fmt.Errorf("%s 的 MaximumEventAgeInSeconds 化簡後應為字串形式的整數秒數，實際是 %s；它要等於 %s 的 %s (%d 秒)",
			lifetime.describeConfig(), DescribeValue(eventAge), lifetime.SourceFile, lifetime.ConstantName, lifetimeSeconds)
	}
	eventAgeSeconds, err := strconv.Atoi(text)
	if err != nil {
		return fmt.Errorf("%s 的 MaximumEventAgeInSeconds 應為整數秒數，實際是 %q；它要等於 %s 的 %s (%d 秒)",
			lifetime.describeConfig(), text, lifetime.SourceFile, lifetime.ConstantName, lifetimeSeconds)
	}
	if eventAgeSeconds == lifetimeSeconds {
		return nil
	}
	consequence := "還沒逾期的工作的事件會因為待太久而被丟掉"
	comparison := "短"
	if eventAgeSeconds > lifetimeSeconds {
		consequence = "已經逾期的工作的事件還會留在佇列裡等著被處理"
		comparison = "長"
	}
	return fmt.Errorf("%s 的 MaximumEventAgeInSeconds 是 %d 秒，比 %s 的 %s (%d 秒) %s：%s。"+
		"兩個數字要相等：期限改了就把 %s 裡 %s 的 MaximumEventAgeInSeconds 改成同一個數字，期限沒有要改就把模板改回 %d",
		lifetime.describeConfig(), eventAgeSeconds, lifetime.SourceFile, lifetime.ConstantName, lifetimeSeconds, comparison, consequence,
		lifetime.TemplatePath, lifetime.ConfigID, lifetimeSeconds)
}
