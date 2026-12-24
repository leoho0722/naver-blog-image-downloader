package contract

import "testing"

// TestActionMatchesService 確認 ActionMatchesService 不分大小寫、認得萬用字元，也不會把其他服務的動作當成這個服務的。
func TestActionMatchesService(t *testing.T) {
	cases := []struct {
		// action 是 IAM 政策裡的動作。
		action string
		// service 是要檢查的服務前綴。
		service string
		// want 表示預期是否涵蓋這個服務的動作。
		want bool
	}{
		{"s3:GetObject", "s3", true},
		{"S3:GetObject", "s3", true},
		{"s3:*", "s3", true},
		{"s3*", "s3", true},
		{"s*", "s3", true},
		{"*", "s3", true},
		{"?3:GetObject", "s3", true},
		{"lambda:*", "lambda", true},
		{"s3express:CreateSession", "s3", false},
		{"s3-object-lambda:*", "s3", false},
		{"secretsmanager:*", "s3", false},
		{"secretsmanager:GetSecretValue", "s3", false},
		{"logs:PutLogEvents", "s3", false},
		{"", "s3", false},
	}
	for _, tc := range cases {
		if got := ActionMatchesService(tc.action, tc.service); got != tc.want {
			t.Errorf("動作 %q 是否涵蓋 %s：預期 %v，實際是 %v", tc.action, tc.service, tc.want, got)
		}
	}
}
