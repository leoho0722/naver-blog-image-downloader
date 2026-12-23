package contract

import (
	"strings"
	"testing"
)

// eventInvokeConfigSample 是非同步呼叫設定檢查的樣本模板：一支函式與指向它的設定，內容完全符合預期；
// 各個不符的樣本以取代其中一段文字產生。
const eventInvokeConfigSample = `AWSTemplateFormatVersion: "2010-09-09"
Conditions:
  Always: !Equals [a, a]
  Never: !Equals [a, b]
Resources:
  SampleFunction:
    Type: AWS::Lambda::Function
    Properties:
      Timeout: 120
  SampleEventInvokeConfig:
    Type: AWS::Lambda::EventInvokeConfig
    Properties:
      FunctionName: !Ref SampleFunction
      Qualifier: $LATEST
      MaximumRetryAttempts: 2
      MaximumEventAgeInSeconds: 480
`

// spectra-scenario: infrastructure-environments / Declare the settings for every function that receives asynchronous events
// spectra-scenario: infrastructure-environments / Delete the settings with their template definition
//
// TestCheckEventInvokeConfigs 以內嵌的小模板確認 CheckEventInvokeConfigs：完全符合時沒有問題；
// 設定換成別的資源類型、多了設定、有條件 (不論成不成立)、有刪除政策或取代政策、寫死函式名稱、版本、重試次數或保留時間不對、多了轉送目的地時都要回報，說明要指出是哪裡不符。
func TestCheckEventInvokeConfigs(t *testing.T) {
	// configHeader 是樣本模板裡設定的類型那一行；條件與刪除政策的樣本都接在它後面。
	const configHeader = "    Type: AWS::Lambda::EventInvokeConfig\n"
	cases := []struct {
		// name 是子測試的名稱，失敗時用來分辨是哪一個樣本。
		name string
		// old 是要從樣本模板換掉的文字；空字串代表不換 (整份樣本符合預期)。
		old string
		// new 是換上去的文字。
		new string
		// wantProblems 是預期回報的每個問題各自要包含的文字，依回報的順序；沒有問題時是 nil。
		wantProblems []string
	}{
		{name: "完全符合", old: "", new: "", wantProblems: nil},
		{name: "換成別的資源類型", old: configHeader, new: "    Type: AWS::Lambda::Permission\n", wantProblems: []string{`應剛好是 ["SampleEventInvokeConfig"]，實際是 []`, "的類型應該是 AWS::Lambda::EventInvokeConfig，實際是 AWS::Lambda::Permission"}},
		{name: "多了設定", old: "  SampleFunction:\n", new: "  ExtraEventInvokeConfig:\n" + configHeader + "  SampleFunction:\n", wantProblems: []string{`實際是 ["ExtraEventInvokeConfig" "SampleEventInvokeConfig"]`}},
		{name: "有成立的條件", old: configHeader, new: configHeader + "    Condition: Always\n", wantProblems: []string{`不應該有條件 (兩個環境都要建立)，實際是 "Always"`}},
		{name: "條件不成立，沒有建立", old: configHeader, new: configHeader + "    Condition: Never\n", wantProblems: []string{"應該會建立"}},
		{name: "有刪除政策", old: configHeader, new: configHeader + "    DeletionPolicy: Retain\n", wantProblems: []string{`DeletionPolicy "Retain"`}},
		{name: "有取代政策", old: configHeader, new: configHeader + "    UpdateReplacePolicy: Retain\n", wantProblems: []string{`UpdateReplacePolicy "Retain"`}},
		{name: "函式名稱寫死", old: "!Ref SampleFunction", new: "SampleFunction", wantProblems: []string{`"FunctionName": "SampleFunction"`}},
		{name: "套用在別的版本", old: "$LATEST", new: "live", wantProblems: []string{`"Qualifier": "live"`}},
		{name: "重試次數不對", old: "MaximumRetryAttempts: 2", new: "MaximumRetryAttempts: 0", wantProblems: []string{`"MaximumRetryAttempts": "0"`}},
		{name: "保留時間不對", old: "MaximumEventAgeInSeconds: 480", new: "MaximumEventAgeInSeconds: 180", wantProblems: []string{`"MaximumEventAgeInSeconds": "180"`}},
		{name: "多了轉送目的地", old: "      Qualifier: $LATEST\n", new: "      Qualifier: $LATEST\n      DestinationConfig: {}\n", wantProblems: []string{`"DestinationConfig"`}},
	}
	wants := []EventInvokeConfigExpectation{{
		Lifetime: EventAgeLifetime{
			TemplatePath: "infra/sample.yaml",
			ConfigID:     "SampleEventInvokeConfig",
			FunctionID:   "SampleFunction",
			SourceFile:   SubmissionLifetimeSourceFile,
			ConstantName: SubmissionLifetimeConstantName,
		},
		MaximumEventAgeInSeconds: "480",
	}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			content := eventInvokeConfigSample
			if tc.old != "" {
				if count := strings.Count(content, tc.old); count != 1 {
					t.Fatalf("樣本模板裡要換掉的文字 %q 應該剛好有一處，實際有 %d 處", tc.old, count)
				}
				content = strings.Replace(content, tc.old, tc.new, 1)
			}
			problems := CheckEventInvokeConfigs(newPublicEntryView(t, content), wants)
			if len(problems) != len(tc.wantProblems) {
				t.Fatalf("應該回報 %d 個問題，實際是 %d 個：%q", len(tc.wantProblems), len(problems), problems)
			}
			for index, want := range tc.wantProblems {
				if !strings.Contains(problems[index], want) {
					t.Errorf("第 %d 個問題應該寫出 %q，實際是：%s", index+1, want, problems[index])
				}
			}
		})
	}
}
