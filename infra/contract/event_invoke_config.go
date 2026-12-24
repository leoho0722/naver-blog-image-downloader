package contract

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
)

const (
	// EventInvokeConfigType 是 Lambda 非同步呼叫設定的資源類型。
	EventInvokeConfigType = "AWS::Lambda::EventInvokeConfig"
	// SubmissionLifetimeSourceFile 是 Python 任務規則的原始碼檔案，以 repo 根目錄起算；
	// 它屬於 Python 後端發版線，合約測試只以文字讀它的 SubmissionLifetimeConstantName 那一行，不執行 Python。
	SubmissionLifetimeSourceFile = "apps/backend/src/jobs/service.py"
	// SubmissionLifetimeConstantName 是 SubmissionLifetimeSourceFile 裡存放「任務從建立起算的期限 (秒)」的常數名稱，AI 任務與一般任務共用。
	SubmissionLifetimeConstantName = "SUBMISSION_LIFETIME_SECONDS"
	// eventInvokeConfigQualifier 是非同步呼叫設定套用的版本：函式沒有發布版本或別名，所以設定在 $LATEST。
	eventInvokeConfigQualifier = "$LATEST"
	// eventInvokeConfigRetryAttempts 是非同步呼叫設定的重試次數 (化簡後是字串)：維持 Lambda 預設的 2 次。
	eventInvokeConfigRetryAttempts = "2"
)

// EventInvokeConfigExpectation 是模板裡一個非同步呼叫設定的預期。
type EventInvokeConfigExpectation struct {
	// Lifetime 描述這個設定 (模板、設定與函式的邏輯名稱) 與它的事件最長保留時間要等於的 Python 期限常數。
	Lifetime EventAgeLifetime
	// MaximumEventAgeInSeconds 是 spec 範例表「Settings per function」寫的最長保留時間 (化簡後是字串，例如 "480")。
	MaximumEventAgeInSeconds string
}

// CheckEventInvokeConfigs 檢查一份模板在某個環境的非同步呼叫設定是否剛好是 wants 列的那幾個，回傳所有不符的說明，全部符合時回傳空的結果：
//   - 模板宣告的設定 (不論條件是否成立) 剛好是這幾個，不多也不少，而且這個環境都會建立。
//   - 每個設定都沒有條件，也沒有 DeletionPolicy 與 UpdateReplacePolicy (從模板移除時就從函式上移除)。
//   - 每個設定剛好有四個屬性：以 Ref 指向預期的函式、套用在 $LATEST、重試 2 次、最長保留時間是預期的秒數；
//     所以沒有失敗時的轉送目的地 (DestinationConfig)。
//
// photo-resources 與 AI 解析器兩份模板共用這個檢查，由 shared 與 aiparser 各自傳入自己的檢視與預期。
func CheckEventInvokeConfigs(view *EnvironmentView, wants []EventInvokeConfigExpectation) []string {
	var problems []string

	var declaredIDs []string
	for _, logicalID := range slices.Sorted(maps.Keys(view.Template.Resources)) {
		if view.Template.Resources[logicalID].Type == EventInvokeConfigType {
			declaredIDs = append(declaredIDs, logicalID)
		}
	}
	wantIDs := make([]string, 0, len(wants))
	for _, want := range wants {
		wantIDs = append(wantIDs, want.Lifetime.ConfigID)
	}
	slices.Sort(wantIDs)
	if !slices.Equal(declaredIDs, wantIDs) {
		problems = append(problems, fmt.Sprintf("%s：模板宣告的 %s 應剛好是 %q，實際是 %q", view.Name, EventInvokeConfigType, wantIDs, declaredIDs))
	}

	for _, want := range wants {
		what := view.Name + "：" + want.Lifetime.describeConfig()
		resource, active := view.Active[want.Lifetime.ConfigID]
		if !active {
			problems = append(problems, fmt.Sprintf("%s 應該會建立，類型是 %s，實際沒有", what, EventInvokeConfigType))
			continue
		}
		if resource.Type != EventInvokeConfigType {
			problems = append(problems, fmt.Sprintf("%s 的類型應該是 %s，實際是 %s", what, EventInvokeConfigType, resource.Type))
			continue
		}
		if resource.Condition != "" {
			problems = append(problems, fmt.Sprintf("%s 不應該有條件 (兩個環境都要建立)，實際是 %q", what, resource.Condition))
		}
		if resource.DeletionPolicy != "" || resource.UpdateReplacePolicy != "" {
			problems = append(problems, fmt.Sprintf("%s 應使用預設的刪除行為 (不寫 DeletionPolicy 與 UpdateReplacePolicy)，實際是 DeletionPolicy %q、UpdateReplacePolicy %q",
				what, resource.DeletionPolicy, resource.UpdateReplacePolicy))
		}
		properties, err := view.Properties(want.Lifetime.ConfigID)
		if err != nil {
			problems = append(problems, err.Error())
			continue
		}
		wantProperties := map[string]any{
			// Lambda 函式的 Ref 化簡後寫成 ${邏輯名稱}，代表名稱來自模板裡的那支函式，不是寫死的名稱。
			"FunctionName":             "${" + want.Lifetime.FunctionID + "}",
			"Qualifier":                eventInvokeConfigQualifier,
			"MaximumRetryAttempts":     eventInvokeConfigRetryAttempts,
			"MaximumEventAgeInSeconds": want.MaximumEventAgeInSeconds,
		}
		if !reflect.DeepEqual(properties, wantProperties) {
			problems = append(problems, fmt.Sprintf("%s 的屬性不符：\n實際：%s\n預期：%s", what, DescribeValue(properties), DescribeValue(wantProperties)))
		}
	}
	return problems
}
