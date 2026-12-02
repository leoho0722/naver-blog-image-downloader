package contract

import (
	"maps"
	"path/filepath"
	"testing"
)

// parameterFileErrorCase 是 TestLoadParameterFile 失敗情況的一組輸入與預期。
type parameterFileErrorCase struct {
	// name 是子測試名稱。
	name string
	// path 是要載入的參數檔路徑。
	path string
	// wantInError 是錯誤訊息裡必須出現的文字 (未知欄位名稱、重複的鍵名、ParameterKey 或 ParameterValue)。
	wantInError string
}

// TestLoadParameterFile 確認參數檔只接受 [{"ParameterKey": "...", "ParameterValue": "..."}] 這一種格式，
// 其他形狀、未知欄位 (例如 UsePreviousValue)、重複或空的 ParameterKey、缺值或不是字串的 ParameterValue 都會失敗，
// 而不是被默默忽略。
func TestLoadParameterFile(t *testing.T) {
	t.Run("正確的參數檔", func(t *testing.T) {
		got, err := LoadParameterFile(fixturePath("params-valid.json"))
		if err != nil {
			t.Fatalf("載入正確的參數檔不該失敗：%v", err)
		}
		want := map[string]string{
			"Environment":    "test",
			"EnableAiParser": "false",
			"NamePrefix":     "",
		}
		if !maps.Equal(got, want) {
			t.Errorf("參數應為 %v，實際為 %v", want, got)
		}
	})

	t.Run("空清單是合法的", func(t *testing.T) {
		got, err := LoadParameterFile(writeTempFile(t, "empty-list.json", "[]"))
		if err != nil {
			t.Fatalf("空清單不該失敗：%v", err)
		}
		if len(got) != 0 {
			t.Errorf("空清單應得到空的 map，實際為 %v", got)
		}
	})

	cases := []parameterFileErrorCase{
		{"含 UsePreviousValue 欄位", fixturePath("params-use-previous-value.json"), "UsePreviousValue"},
		{"重複的 ParameterKey", fixturePath("params-duplicate-key.json"), "Environment"},
		{"形狀錯誤 (最上層是物件而不是清單)", fixturePath("params-wrong-shape.json"), "ParameterKey"},
		{"含 ResolvedValue 欄位", writeTempFile(t, "resolved.json", `[{"ParameterKey": "A", "ParameterValue": "x", "ResolvedValue": "y"}]`), "ResolvedValue"},
		{"空的 ParameterKey", writeTempFile(t, "empty-key.json", `[{"ParameterKey": "", "ParameterValue": "x"}]`), "ParameterKey"},
		{"缺少 ParameterKey", writeTempFile(t, "no-key.json", `[{"ParameterValue": "x"}]`), "ParameterKey"},
		{"缺少 ParameterValue", writeTempFile(t, "no-value.json", `[{"ParameterKey": "A"}]`), "ParameterValue"},
		{"ParameterValue 不是字串", writeTempFile(t, "bool-value.json", `[{"ParameterKey": "A", "ParameterValue": true}]`), "ParameterValue"},
		{"清單項目不是物件", writeTempFile(t, "string-item.json", `["A=x"]`), "ParameterKey"},
		{"不是合法的 JSON", writeTempFile(t, "broken.json", "not json"), "broken.json"},
		{"檔案不存在", filepath.Join(t.TempDir(), "missing.json"), "missing.json"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := LoadParameterFile(tc.path)
			requireErrorContains(t, err, tc.wantInError)
			if got != nil {
				t.Errorf("出錯時不該回傳參數，實際回傳 %v", got)
			}
		})
	}
}
