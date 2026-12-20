package contract

import "testing"

// sampleEventAgeLifetime 是樣本測試用的非同步呼叫設定描述，對應 photo-resources 的任務服務函式。
var sampleEventAgeLifetime = EventAgeLifetime{
	TemplatePath: "infra/photo-resources.yaml",
	ConfigID:     "JobServiceEventInvokeConfig",
	FunctionID:   "JobServiceFunction",
	SourceFile:   "apps/backend/src/jobs/service.py",
	ConstantName: "SUBMISSION_LIFETIME_SECONDS",
}

// spectra-scenario: infrastructure-environments / Keep the maximum event age equal to the work lifetime
//
// TestCheckEventAgeMatchesLifetime 確認 CheckEventAgeMatchesLifetime：保留時間等於期限才通過；
// 比期限短、比期限長、不是字串 (沒有這個屬性、型別是整數或 mapping)、不是整數的字串都要失敗，
// 失敗訊息一定寫出 Python 檔案、常數、模板、設定與函式；不相等時還要寫出兩個數字與會發生什麼事。
func TestCheckEventAgeMatchesLifetime(t *testing.T) {
	cases := []struct {
		// name 是子測試的名稱，失敗時用來分辨是哪一個樣本。
		name string
		// lifetimeSeconds 是樣本的期限常數秒數。
		lifetimeSeconds int
		// eventAge 是樣本的 MaximumEventAgeInSeconds (模板化簡後的樣子)。
		eventAge any
		// wantFailure 代表這個樣本預期失敗。
		wantFailure bool
		// wantMessageParts 是預期失敗時，除了檔案、常數、模板、設定與函式之外，錯誤訊息還必須包含的文字；預期通過時不使用。
		wantMessageParts []string
	}{
		{name: "期限 480、保留 480：通過", lifetimeSeconds: 480, eventAge: "480", wantFailure: false, wantMessageParts: nil},
		{name: "期限 180、保留 180：通過", lifetimeSeconds: 180, eventAge: "180", wantFailure: false, wantMessageParts: nil},
		{name: "期限 600、保留 480：保留時間太短", lifetimeSeconds: 600, eventAge: "480", wantFailure: true, wantMessageParts: []string{"480 秒", "600 秒", "還沒逾期的工作的事件"}},
		{name: "期限 300、保留 480：保留時間太長", lifetimeSeconds: 300, eventAge: "480", wantFailure: true, wantMessageParts: []string{"480 秒", "300 秒", "已經逾期的工作的事件"}},
		{name: "期限 480、保留 479：差一秒也失敗", lifetimeSeconds: 480, eventAge: "479", wantFailure: true, wantMessageParts: []string{"479 秒", "480 秒"}},
		{name: "沒有這個屬性 (nil)", lifetimeSeconds: 480, eventAge: nil, wantFailure: true, wantMessageParts: []string{"MaximumEventAgeInSeconds", "480 秒"}},
		{name: "型別是整數而不是字串", lifetimeSeconds: 480, eventAge: 480, wantFailure: true, wantMessageParts: []string{"字串形式的整數秒數"}},
		{name: "型別是 mapping", lifetimeSeconds: 480, eventAge: map[string]any{"Ref": "EventAge"}, wantFailure: true, wantMessageParts: []string{"字串形式的整數秒數"}},
		{name: "不是數字的字串", lifetimeSeconds: 480, eventAge: "abc", wantFailure: true, wantMessageParts: []string{"應為整數秒數", "\"abc\""}},
		{name: "小數", lifetimeSeconds: 480, eventAge: "480.0", wantFailure: true, wantMessageParts: []string{"應為整數秒數", "\"480.0\""}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckEventAgeMatchesLifetime(sampleEventAgeLifetime, tc.lifetimeSeconds, tc.eventAge)
			if !tc.wantFailure {
				if err != nil {
					t.Fatalf("應該通過，卻失敗：%v", err)
				}
				return
			}
			wants := append([]string{
				"apps/backend/src/jobs/service.py",
				"SUBMISSION_LIFETIME_SECONDS",
				"infra/photo-resources.yaml",
				"JobServiceEventInvokeConfig",
				"JobServiceFunction",
			}, tc.wantMessageParts...)
			requireErrorContains(t, err, wants...)
		})
	}
}
