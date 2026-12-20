package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager/types"
	"github.com/aws/smithy-go"
)

// 讀取 secret 測試共用的假資料。金鑰值都是測試用的假字串，不是真實金鑰。
const (
	// testSecretARN 是測試用的 secret ARN，格式仿照真實的 Secrets Manager ARN。
	testSecretARN = "arn:aws:secretsmanager:ap-northeast-1:123456789012:secret:test/ai-photo-parser/anthropic-AbCdEf"
	// testSecretAPIKey 是放在測試 secret 內容裡的假金鑰，用來確認金鑰有從 secret 讀出，也不會外洩。
	testSecretAPIKey = "sk-ant-test-from-secret"
	// testEnvAPIKey 是放在環境變數 ANTHROPIC_API_KEY 的假金鑰，用來確認有 secret 時不會讀它。
	testEnvAPIKey = "sk-ant-test-from-env"
	// testSecretJSON 是格式正確的 secret 內容：金鑰欄位是 testSecretAPIKey，另有一個應被忽略的無關欄位。
	testSecretJSON = `{"ANTHROPIC_API_KEY":"sk-ant-test-from-secret","UNRELATED_FIELD":"ignored"}`
	// testUnrecognizedSecretErrorText 是模擬「沒有 AWS 錯誤代碼的一般錯誤」（例如連線中斷）的錯誤文字，
	// 這類錯誤無法判斷原因，應視為暫時性的讀取失敗。
	testUnrecognizedSecretErrorText = "connection reset by peer"
)

// fakeSecretGetter 是 Secrets Manager 的替身，會記錄每次呼叫的內容，不連線 AWS。
type fakeSecretGetter struct {
	// output 是呼叫時回傳的 secret 讀取結果；為 nil 代表回應是空的。
	output *secretsmanager.GetSecretValueOutput
	// err 是呼叫時回傳的錯誤；為 nil 代表呼叫成功。
	err error
	// blockUntilDone 為 true 時，呼叫會一直等到 context 結束才回傳，用來模擬 Secrets Manager 沒有回應。
	blockUntilDone bool

	// calls 是 GetSecretValue 被呼叫的次數。
	calls int
	// secretIDs 依序記錄每次呼叫收到的 secret ID。
	secretIDs []string
	// hadDeadline 代表有沒有任何一次呼叫的 context 帶有期限。
	hadDeadline bool
	// remaining 是最近一次帶有期限的呼叫，收到期限時距離到期還剩多少時間。
	remaining time.Duration
}

// GetSecretValue 記錄每次呼叫收到的 secret ID 與期限，再回傳預先準備的結果；
// blockUntilDone 為 true 時會等到 context 結束才回傳。
func (getter *fakeSecretGetter) GetSecretValue(ctx context.Context, params *secretsmanager.GetSecretValueInput, _ ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error) {
	getter.calls++
	if params != nil && params.SecretId != nil {
		getter.secretIDs = append(getter.secretIDs, *params.SecretId)
	}
	if deadline, ok := ctx.Deadline(); ok {
		getter.hadDeadline = true
		getter.remaining = time.Until(deadline)
	}
	if getter.blockUntilDone {
		<-ctx.Done()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return getter.output, getter.err
}

// secretStringOutput 建立內容為文字的 secret 讀取結果。
func secretStringOutput(secretString string) *secretsmanager.GetSecretValueOutput {
	return &secretsmanager.GetSecretValueOutput{SecretString: aws.String(secretString)}
}

// envFrom 用固定的對照表模擬環境變數讀取函式，不使用真正的行程環境。
func envFrom(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

// fixedSecretClient 建立永遠回傳指定替身的 secret 用戶端工廠。
func fixedSecretClient(client secretValueGetter) secretClientFactory {
	return func(context.Context) (secretValueGetter, error) { return client, nil }
}

// unexpectedSecretClient 在被呼叫時讓測試失敗，用來確認沒有設定 secret ARN 時完全不碰 AWS。
func unexpectedSecretClient(t *testing.T) secretClientFactory {
	t.Helper()
	return func(context.Context) (secretValueGetter, error) {
		t.Error("沒有設定 ANTHROPIC_SECRET_ARN 時不應建立 Secrets Manager 用戶端")
		return nil, errors.New("不應被呼叫")
	}
}

// assertSetupError 確認錯誤帶有預期的分類，且錯誤文字不含任何 forbidden 內容。
func assertSetupError(t *testing.T, err error, wantCategory string, forbidden ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("應回傳解析器設定錯誤")
	}
	if got := parserSetupCategory(err); got != wantCategory {
		t.Fatalf("設定錯誤分類不符：got=%q want=%q err=%v", got, wantCategory, err)
	}
	for _, text := range forbidden {
		if text != "" && strings.Contains(err.Error(), text) {
			t.Fatalf("錯誤文字不可含 secret 內容或底層錯誤細節：%q 出現在 %v", text, err)
		}
	}
}

// TestResolveAnthropicAPIKeyReadsSecretJSONField 驗證設定 secret ARN 時，只對該 ARN 讀取一次，
// 並從 JSON 的 ANTHROPIC_API_KEY 欄位取出金鑰；讀取時帶有不超過 5 秒的期限。
func TestResolveAnthropicAPIKeyReadsSecretJSONField(t *testing.T) {
	getter := &fakeSecretGetter{output: secretStringOutput(testSecretJSON)}
	env := envFrom(map[string]string{"ANTHROPIC_SECRET_ARN": testSecretARN})

	apiKey, err := resolveAnthropicAPIKey(context.Background(), env, fixedSecretClient(getter))
	if err != nil {
		t.Fatalf("secret JSON 正確時應成功取得金鑰：%v", err)
	}
	if apiKey != testSecretAPIKey {
		t.Fatalf("應取出 ANTHROPIC_API_KEY 欄位的值：got=%q want=%q", apiKey, testSecretAPIKey)
	}
	if getter.calls != 1 || !slices.Equal(getter.secretIDs, []string{testSecretARN}) {
		t.Fatalf("應只對設定的 secret ARN 讀取一次：calls=%d ids=%v", getter.calls, getter.secretIDs)
	}
	if !getter.hadDeadline || getter.remaining <= 0 || getter.remaining > 5*time.Second {
		t.Fatalf("讀取 secret 必須帶有不超過 5 秒的期限：hadDeadline=%v remaining=%v", getter.hadDeadline, getter.remaining)
	}
}

// TestResolveAnthropicAPIKeyRejectsUnusableSecret 驗證 secret 內容不可用時（欄位缺失、大小寫不同、空白、null、
// 不是字串、不是 JSON 物件、空內容、二進位）回傳 secret_invalid 分類，且錯誤文字不含 secret 內容。
func TestResolveAnthropicAPIKeyRejectsUnusableSecret(t *testing.T) {
	cases := []struct {
		// name 是這個情境的說明，也是子測試的名稱。
		name string
		// output 是替身回傳的 secret 內容。
		output *secretsmanager.GetSecretValueOutput
		// leaked 是不可出現在錯誤文字裡的 secret 內容片段；空字串代表沒有需要檢查的內容。
		leaked string
	}{
		{name: "欄位缺失", output: secretStringOutput(`{"OTHER_FIELD":"leaked-other-value"}`), leaked: "leaked-other-value"},
		{name: "欄位名稱大小寫不同", output: secretStringOutput(`{"anthropic_api_key":"leaked-lowercase-key"}`), leaked: "leaked-lowercase-key"},
		{name: "欄位為空字串", output: secretStringOutput(`{"ANTHROPIC_API_KEY":"","OTHER_FIELD":"leaked-other-value"}`), leaked: "leaked-other-value"},
		{name: "欄位只有空白", output: secretStringOutput(`{"ANTHROPIC_API_KEY":"   ","OTHER_FIELD":"leaked-other-value"}`), leaked: "leaked-other-value"},
		{name: "欄位為 null", output: secretStringOutput(`{"ANTHROPIC_API_KEY":null,"OTHER_FIELD":"leaked-other-value"}`), leaked: "leaked-other-value"},
		{name: "欄位不是字串", output: secretStringOutput(`{"ANTHROPIC_API_KEY":{"nested":"leaked-nested-value"}}`), leaked: "leaked-nested-value"},
		{name: "內容是純文字而不是 JSON", output: secretStringOutput("leaked-plain-text-key"), leaked: "leaked-plain-text-key"},
		{name: "內容是 JSON 陣列", output: secretStringOutput(`["leaked-array-value"]`), leaked: "leaked-array-value"},
		{name: "內容是空字串", output: secretStringOutput(""), leaked: ""},
		{name: "內容是二進位", output: &secretsmanager.GetSecretValueOutput{SecretBinary: []byte("leaked-binary-value")}, leaked: "leaked-binary-value"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			getter := &fakeSecretGetter{output: testCase.output}
			env := envFrom(map[string]string{"ANTHROPIC_SECRET_ARN": testSecretARN})

			apiKey, err := resolveAnthropicAPIKey(context.Background(), env, fixedSecretClient(getter))
			assertSetupError(t, err, "secret_invalid", testCase.leaked)
			if apiKey != "" {
				t.Fatalf("內容不可用時不應回傳任何金鑰：%q", apiKey)
			}
		})
	}
}

// TestResolveAnthropicAPIKeyReportsSecretReadFailure 驗證暫時讀不到 secret 時（沒有 AWS 錯誤代碼的一般錯誤、回應為空、
// 建立用戶端失敗、context 已取消、沒有回應而逾時）回傳 secret_read_failed 分類，且不外洩底層錯誤細節或金鑰。
func TestResolveAnthropicAPIKeyReportsSecretReadFailure(t *testing.T) {
	// leakedDetail 是藏在底層錯誤裡的文字，測試要確認它不會出現在回傳的錯誤裡。
	const leakedDetail = "leaked-api-error-detail"
	env := envFrom(map[string]string{"ANTHROPIC_SECRET_ARN": testSecretARN})

	t.Run("GetSecretValue 回傳沒有 AWS 錯誤代碼的一般錯誤", func(t *testing.T) {
		// 替身同時帶有 secret 內容與錯誤，確認發生錯誤時不會使用或外洩內容。
		getter := &fakeSecretGetter{output: secretStringOutput(testSecretJSON), err: errors.New(testUnrecognizedSecretErrorText + ": " + leakedDetail)}

		apiKey, err := resolveAnthropicAPIKey(context.Background(), env, fixedSecretClient(getter))
		assertSetupError(t, err, "secret_read_failed", leakedDetail, testSecretAPIKey)
		if apiKey != "" {
			t.Fatalf("讀取失敗時不應回傳任何金鑰：%q", apiKey)
		}
	})

	t.Run("回應是空的", func(t *testing.T) {
		_, err := resolveAnthropicAPIKey(context.Background(), env, fixedSecretClient(&fakeSecretGetter{}))
		assertSetupError(t, err, "secret_read_failed")
	})

	t.Run("建立用戶端失敗", func(t *testing.T) {
		factory := func(context.Context) (secretValueGetter, error) {
			return nil, errors.New("載入 AWS 設定失敗：" + leakedDetail)
		}

		_, err := resolveAnthropicAPIKey(context.Background(), env, factory)
		assertSetupError(t, err, "secret_read_failed", leakedDetail)
	})

	t.Run("呼叫前 context 已取消", func(t *testing.T) {
		canceled, cancel := context.WithCancel(context.Background())
		cancel()
		getter := &fakeSecretGetter{output: secretStringOutput(testSecretJSON)}

		_, err := resolveAnthropicAPIKey(canceled, env, fixedSecretClient(getter))
		assertSetupError(t, err, "secret_read_failed", testSecretAPIKey)
	})

	t.Run("Secrets Manager 沒有回應時受期限限制", func(t *testing.T) {
		limited, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		getter := &fakeSecretGetter{blockUntilDone: true}

		_, err := resolveAnthropicAPIKey(limited, env, fixedSecretClient(getter))
		assertSetupError(t, err, "secret_read_failed")
		if getter.calls != 1 {
			t.Fatalf("應已呼叫並在期限到時結束：calls=%d", getter.calls)
		}
	})
}

// TestResolveAnthropicAPIKeyClassifiesReadErrorsByAWSErrorCode 驗證 GetSecretValue 失敗時，依 AWS 錯誤代碼分類：
// 權限不足、找不到、參數或請求有誤、解密失敗歸為永久性的 secret_inaccessible；
// 限流、服務端錯誤、無法辨識的代碼、沒有錯誤代碼的一般錯誤與逾時，維持暫時性的 secret_read_failed。
// 錯誤被層層包起來時也要能判斷；兩種分類的錯誤文字都不含 AWS 回傳的說明。
func TestResolveAnthropicAPIKeyClassifiesReadErrorsByAWSErrorCode(t *testing.T) {
	// leakedDetail 是 AWS 錯誤說明裡的文字，測試要確認兩種分類的錯誤文字都不含它。
	const leakedDetail = "leaked-aws-error-detail"
	// awsError 建立帶指定錯誤代碼的 AWS 錯誤，說明文字內含 leakedDetail，用來確認不會外洩。
	awsError := func(code string) error {
		return &smithy.GenericAPIError{Code: code, Message: leakedDetail, Fault: smithy.FaultClient}
	}
	cases := []struct {
		// name 是這個情境的說明，也是子測試的名稱。
		name string
		// err 是替身 GetSecretValue 回傳的錯誤。
		err error
		// wantCategory 是預期的設定錯誤分類。
		wantCategory string
	}{
		{name: "權限不足 AccessDeniedException", err: awsError("AccessDeniedException"), wantCategory: "secret_inaccessible"},
		{name: "找不到 ResourceNotFoundException", err: awsError("ResourceNotFoundException"), wantCategory: "secret_inaccessible"},
		{name: "參數有誤 InvalidParameterException", err: awsError("InvalidParameterException"), wantCategory: "secret_inaccessible"},
		{name: "請求有誤 InvalidRequestException", err: awsError("InvalidRequestException"), wantCategory: "secret_inaccessible"},
		{name: "解密失敗 DecryptionFailure", err: awsError("DecryptionFailure"), wantCategory: "secret_inaccessible"},
		{name: "SDK 的找不到錯誤型別", err: &types.ResourceNotFoundException{Message: aws.String(leakedDetail)}, wantCategory: "secret_inaccessible"},
		{name: "SDK 的解密失敗錯誤型別", err: &types.DecryptionFailure{Message: aws.String(leakedDetail)}, wantCategory: "secret_inaccessible"},
		{name: "被層層包起來的權限不足", err: fmt.Errorf("operation error Secrets Manager: GetSecretValue: %w", fmt.Errorf("https response error: %w", awsError("AccessDeniedException"))), wantCategory: "secret_inaccessible"},
		{name: "限流 ThrottlingException", err: awsError("ThrottlingException"), wantCategory: "secret_read_failed"},
		{name: "SDK 的服務端錯誤型別 InternalServiceError", err: &types.InternalServiceError{Message: aws.String(leakedDetail)}, wantCategory: "secret_read_failed"},
		{name: "無法辨識的錯誤代碼", err: awsError("SomeNewUnrecognizedException"), wantCategory: "secret_read_failed"},
		{name: "沒有錯誤代碼的一般錯誤", err: errors.New(testUnrecognizedSecretErrorText + ": " + leakedDetail), wantCategory: "secret_read_failed"},
		{name: "逾時", err: fmt.Errorf("操作逾時：%w（%s）", context.DeadlineExceeded, leakedDetail), wantCategory: "secret_read_failed"},
	}
	env := envFrom(map[string]string{"ANTHROPIC_SECRET_ARN": testSecretARN})
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			// 替身同時帶有 secret 內容與錯誤，確認發生錯誤時不會使用或外洩內容。
			getter := &fakeSecretGetter{output: secretStringOutput(testSecretJSON), err: testCase.err}

			apiKey, err := resolveAnthropicAPIKey(context.Background(), env, fixedSecretClient(getter))
			assertSetupError(t, err, testCase.wantCategory, leakedDetail, testSecretAPIKey)
			if apiKey != "" {
				t.Fatalf("讀取失敗時不應回傳任何金鑰：%q", apiKey)
			}
			if getter.calls != 1 {
				t.Fatalf("應只讀取一次：calls=%d", getter.calls)
			}
		})
	}
}

// TestSecretInaccessibleIsPermanentSetupError 驗證 secret_inaccessible 是永久性設定錯誤、secret_read_failed 才是暫時性：
// 兩者的錯誤文字固定且彼此不同，而且只有暫時性的會被判斷為值得重讀。
func TestSecretInaccessibleIsPermanentSetupError(t *testing.T) {
	inaccessibleErr := newParserSetupError(setupCategorySecretInaccessible, secretInaccessibleMessage)
	readFailedErr := newParserSetupError(setupCategorySecretReadFailed, secretReadFailedMessage)

	if isTransientParserSetupError(inaccessibleErr) {
		t.Fatal("secret_inaccessible 是永久性設定錯誤，不應視為暫時性")
	}
	if !isTransientParserSetupError(readFailedErr) {
		t.Fatal("secret_read_failed 是暫時性錯誤，應視為值得重讀")
	}
	if inaccessibleErr.Error() == readFailedErr.Error() {
		t.Fatalf("兩種分類的固定錯誤文字應不同，讓營運人員看得出該查權限還是等待恢復：%q", inaccessibleErr.Error())
	}
}

// TestResolveAnthropicAPIKeyPrefersSecretOverEnvironmentKey 驗證金鑰來源的優先順序：有設定 secret ARN 就只用 secret，
// 讀取失敗也不會退回環境變數金鑰；沒設或只有空白時才使用環境變數金鑰，且此時不會建立 secret 用戶端。
func TestResolveAnthropicAPIKeyPrefersSecretOverEnvironmentKey(t *testing.T) {
	cases := []struct {
		// name 是這個情境的說明，也是子測試的名稱。
		name string
		// env 是模擬的環境變數對照表。
		env map[string]string
		// getter 是 secret 用戶端的替身；為 nil 代表不應建立 secret 用戶端。
		getter *fakeSecretGetter
		// wantKey 是預期取得的金鑰；空字串代表預期沒有金鑰。
		wantKey string
		// wantCategory 是預期的設定錯誤分類；空字串代表預期沒有錯誤。
		wantCategory string
		// wantCalls 是預期讀取 secret 的次數。
		wantCalls int
	}{
		{
			name:      "同時設定時使用 secret 的金鑰",
			env:       map[string]string{"ANTHROPIC_SECRET_ARN": testSecretARN, "ANTHROPIC_API_KEY": testEnvAPIKey},
			getter:    &fakeSecretGetter{output: secretStringOutput(testSecretJSON)},
			wantKey:   testSecretAPIKey,
			wantCalls: 1,
		},
		{
			name:      "只設定 secret ARN 時使用 secret 的金鑰",
			env:       map[string]string{"ANTHROPIC_SECRET_ARN": testSecretARN},
			getter:    &fakeSecretGetter{output: secretStringOutput(testSecretJSON)},
			wantKey:   testSecretAPIKey,
			wantCalls: 1,
		},
		{
			name:    "只設定環境變數金鑰時使用它，且不建立 secret 用戶端",
			env:     map[string]string{"ANTHROPIC_API_KEY": testEnvAPIKey},
			wantKey: testEnvAPIKey,
		},
		{
			name:    "secret ARN 只有空白時視為沒設定",
			env:     map[string]string{"ANTHROPIC_SECRET_ARN": "   ", "ANTHROPIC_API_KEY": testEnvAPIKey},
			wantKey: testEnvAPIKey,
		},
		{
			name: "兩者都沒設定時不回傳金鑰也不建立 secret 用戶端",
			env:  map[string]string{},
		},
		{
			name:         "secret 讀取失敗時不會退回環境變數金鑰",
			env:          map[string]string{"ANTHROPIC_SECRET_ARN": testSecretARN, "ANTHROPIC_API_KEY": testEnvAPIKey},
			getter:       &fakeSecretGetter{err: errors.New(testUnrecognizedSecretErrorText)},
			wantCategory: "secret_read_failed",
			wantCalls:    1,
		},
		{
			name:         "secret 讀取被拒絕時也不會退回環境變數金鑰",
			env:          map[string]string{"ANTHROPIC_SECRET_ARN": testSecretARN, "ANTHROPIC_API_KEY": testEnvAPIKey},
			getter:       &fakeSecretGetter{err: &smithy.GenericAPIError{Code: "AccessDeniedException", Message: "not authorized"}},
			wantCategory: "secret_inaccessible",
			wantCalls:    1,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			factory := unexpectedSecretClient(t)
			if testCase.getter != nil {
				factory = fixedSecretClient(testCase.getter)
			}

			apiKey, err := resolveAnthropicAPIKey(context.Background(), envFrom(testCase.env), factory)
			if testCase.wantCategory != "" {
				assertSetupError(t, err, testCase.wantCategory, testEnvAPIKey, testSecretAPIKey)
			} else if err != nil {
				t.Fatalf("不應回傳錯誤：%v", err)
			}
			if apiKey != testCase.wantKey {
				t.Fatalf("金鑰來源不符：got=%q want=%q", apiKey, testCase.wantKey)
			}
			calls := 0
			if testCase.getter != nil {
				calls = testCase.getter.calls
			}
			if calls != testCase.wantCalls {
				t.Fatalf("讀取 secret 的次數不符：got=%d want=%d", calls, testCase.wantCalls)
			}
		})
	}
}

// TestNewProductionPhotoParserReadsKeyFromSecret 驗證從 secret 取得的金鑰會接著走完整的設定檢查：
// 正確時建立解析器；secret 錯誤、金鑰格式不符或模型名稱缺少時回傳對應分類，且錯誤文字不含金鑰內容。
func TestNewProductionPhotoParserReadsKeyFromSecret(t *testing.T) {
	cases := []struct {
		// name 是這個情境的說明，也是子測試的名稱。
		name string
		// model 是環境變數 ANTHROPIC_MODEL 的值。
		model string
		// getter 是 secret 用戶端的替身，決定讀取 secret 的結果。
		getter *fakeSecretGetter
		// forbidden 是不可出現在錯誤文字裡的內容；空字串代表沒有需要檢查的內容。
		forbidden string
		// wantCategory 是預期的設定錯誤分類；空字串代表預期成功建立解析器。
		wantCategory string
	}{
		{name: "secret 正確時建立解析器", model: "claude-sonnet-5-5", getter: &fakeSecretGetter{output: secretStringOutput(testSecretJSON)}},
		{name: "secret 讀取失敗", model: "claude-sonnet-5-5", getter: &fakeSecretGetter{err: errors.New(testUnrecognizedSecretErrorText)}, wantCategory: "secret_read_failed"},
		{name: "secret 讀取被拒絕", model: "claude-sonnet-5-5", getter: &fakeSecretGetter{err: &smithy.GenericAPIError{Code: "AccessDeniedException", Message: "not authorized"}}, wantCategory: "secret_inaccessible"},
		{name: "secret 欄位缺失", model: "claude-sonnet-5-5", getter: &fakeSecretGetter{output: secretStringOutput(`{"OTHER_FIELD":"value"}`)}, wantCategory: "secret_invalid"},
		{name: "secret 的金鑰含換行", model: "claude-sonnet-5-5", getter: &fakeSecretGetter{output: secretStringOutput(`{"ANTHROPIC_API_KEY":"sk-ant-bad\nleaked-tail"}`)}, forbidden: "leaked-tail", wantCategory: "invalid_api_key"},
		{name: "金鑰讀到後仍檢查模型名稱", model: "", getter: &fakeSecretGetter{output: secretStringOutput(testSecretJSON)}, forbidden: testSecretAPIKey, wantCategory: "invalid_model"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			env := envFrom(map[string]string{
				"ANTHROPIC_SECRET_ARN": testSecretARN,
				"ANTHROPIC_MODEL":      testCase.model,
				"IMAGE_HOSTS":          "postfiles.pstatic.net,mblogthumb-phinf.pstatic.net",
			})

			parser, err := newProductionPhotoParser(context.Background(), env, fixedSecretClient(testCase.getter))
			if testCase.wantCategory == "" {
				if err != nil || parser == nil {
					t.Fatalf("secret 正確時應建立解析器：parser=%v err=%v", parser, err)
				}
				if parser.model != "claude-sonnet-5-5" {
					t.Fatalf("解析器應使用設定的模型：%q", parser.model)
				}
				return
			}
			assertSetupError(t, err, testCase.wantCategory, testCase.forbidden)
			if parser != nil {
				t.Fatalf("設定錯誤時不應回傳解析器：%v", parser)
			}
		})
	}
}

// TestNewProductionPhotoParserFromEnvUsesLocalKeyWithoutSecretARN 驗證沒有設定 secret ARN 時，
// NewProductionPhotoParserFromEnv 改用環境變數金鑰建立解析器。
func TestNewProductionPhotoParserFromEnvUsesLocalKeyWithoutSecretARN(t *testing.T) {
	t.Setenv("ANTHROPIC_SECRET_ARN", "")
	t.Setenv("ANTHROPIC_API_KEY", testEnvAPIKey)
	t.Setenv("ANTHROPIC_MODEL", "claude-sonnet-5-5")
	t.Setenv("IMAGE_HOSTS", "postfiles.pstatic.net")

	parser, err := NewProductionPhotoParserFromEnv()
	if err != nil || parser == nil {
		t.Fatalf("沒有設定 secret ARN 時應改用環境變數金鑰建立解析器：parser=%v err=%v", parser, err)
	}
}

// TestSecretReadFailureMakesWorkerParserUnavailable 驗證讀取 secret 失敗時，worker 視為解析器尚未就緒，
// 並以 secret_read_failed 作為紀錄用的分類。
func TestSecretReadFailureMakesWorkerParserUnavailable(t *testing.T) {
	env := envFrom(map[string]string{
		"ANTHROPIC_SECRET_ARN": testSecretARN,
		"ANTHROPIC_MODEL":      "claude-sonnet-5-5",
		"IMAGE_HOSTS":          "postfiles.pstatic.net",
	})
	getter := &fakeSecretGetter{err: errors.New(testUnrecognizedSecretErrorText)}

	parser, setupErr := newProductionPhotoParser(context.Background(), env, fixedSecretClient(getter))
	worker := workerWithProductionParser(newFakeJobService(t), fixedClock{now: time.Unix(1_700_000_000, 0).UTC()}, parser, setupErr)

	if worker.ParserReady() {
		t.Fatal("讀取 secret 失敗時，worker 應視為解析器尚未就緒")
	}
	_, currentErr := worker.currentParser(context.Background())
	if got := parserUnavailableCategory(currentErr); got != "secret_read_failed" {
		t.Fatalf("紀錄用的分類應為 secret_read_failed：%q", got)
	}
}

// 重新讀取 secret 測試用的預期值。這些值獨立寫在測試裡，不引用正式程式的常數，正式值被改動時測試才會發現落差。
const (
	// reloadTestWithinCooldown 是「冷卻時間內」的情境中，距離上次讀取失敗過了多久 (29 秒，比預期的 30 秒冷卻時間短一點)。
	reloadTestWithinCooldown = 29 * time.Second
	// reloadTestPastCooldown 是「冷卻時間過後」的情境中，距離上次讀取失敗過了多久 (31 秒，比預期的 30 秒冷卻時間長一點)。
	reloadTestPastCooldown = 31 * time.Second
	// reloadTestFarFuture 是「永久性設定錯誤」情境中快轉的時間 (10 分鐘)，遠超過冷卻時間，用來確認永遠不會重讀。
	reloadTestFarFuture = 10 * time.Minute
	// reloadTestConcurrentRequests 是「並行請求」情境同時送出的請求數量。
	reloadTestConcurrentRequests = 8
	// reloadTestWaitLimit 是「並行請求」情境等待第一次讀取開始的時間上限 (5 秒)，避免機制壞掉時測試一直卡住。
	reloadTestWaitLimit = 5 * time.Second
	// reloadTestThrottledMessage 是模擬 Secrets Manager 暫時限流的錯誤文字。
	reloadTestThrottledMessage = "ThrottlingException: Rate exceeded"
)

// gatedSecretGetter 是會停在讀取途中的 secret 替身：讀取一開始就通知測試，等測試放行後才回傳固定內容，
// 並以原子計數器記錄呼叫次數，讓多個 goroutine 同時使用時也能安全計數。
type gatedSecretGetter struct {
	// output 是放行後回傳的 secret 內容。
	output *secretsmanager.GetSecretValueOutput
	// entered 在每次讀取開始時收到一個訊號；容量足夠，不會讓讀取卡住。
	entered chan struct{}
	// release 被關閉後，所有停住的讀取才會回傳。
	release chan struct{}
	// calls 是 GetSecretValue 被呼叫的次數。
	calls atomic.Int32
}

// GetSecretValue 記錄呼叫次數並通知測試讀取已開始，等 release 被關閉後回傳固定內容。
func (getter *gatedSecretGetter) GetSecretValue(_ context.Context, _ *secretsmanager.GetSecretValueInput, _ ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error) {
	getter.calls.Add(1)
	getter.entered <- struct{}{}
	<-getter.release
	return getter.output, nil
}

// reloadTestEnv 回傳重新讀取測試用的環境變數讀取函式：設有 secret ARN，模型名稱與圖片主機都合格。
func reloadTestEnv() func(string) string {
	return envFrom(map[string]string{
		"ANTHROPIC_SECRET_ARN": testSecretARN,
		"ANTHROPIC_MODEL":      "claude-sonnet-5-5",
		"IMAGE_HOSTS":          "postfiles.pstatic.net",
	})
}

// secretReadLoader 建立測試用的重讀函式：每次都真正走 resolveAnthropicAPIKey 讀取 secret (secret 用戶端是替身)，
// 讀取成功才回傳 recovered 指定的解析器 (不連網的替身)，讀取失敗回傳帶分類的設定錯誤。
func secretReadLoader(env func(string) string, client secretValueGetter, recovered PhotoParser) parserLoadFunc {
	return func(ctx context.Context) (PhotoParser, error) {
		if _, err := resolveAnthropicAPIKey(ctx, env, fixedSecretClient(client)); err != nil {
			return nil, err
		}
		return recovered, nil
	}
}

// newWorkerAfterFailedSecretRead 組出「啟動時讀取 secret 暫時失敗」的 worker：
// 啟動時的讀取與之後的每次重讀都走 secretReadLoader，讀取恢復後解析器是 recovered。
// 啟動時的讀取沒有失敗，或失敗原因不是 secret_read_failed 時，讓測試失敗。
func newWorkerAfterFailedSecretRead(t *testing.T, jobService JobServiceClient, clock Clock, client secretValueGetter, recovered PhotoParser, options ...WorkerOption) *Worker {
	t.Helper()
	load := secretReadLoader(reloadTestEnv(), client, recovered)
	_, setupErr := load(context.Background())
	if parserSetupCategory(setupErr) != "secret_read_failed" {
		t.Fatalf("啟動時的讀取應以 secret_read_failed 失敗：%v", setupErr)
	}
	return workerWithProductionParser(jobService, clock, nil, setupErr, append(options, WithParserReloader(load))...)
}

// TestWorkerRereadsSecretAfterCooldown 驗證啟動時讀取 secret 暫時失敗後：冷卻時間內的檢查不會重讀，
// 冷卻時間過後的下一次檢查重新讀取，成功才建立解析器並快取，之後不再重讀。
func TestWorkerRereadsSecretAfterCooldown(t *testing.T) {
	getter := &fakeSecretGetter{err: errors.New(reloadTestThrottledMessage)}
	clock := &advancingClock{now: time.Unix(1_700_000_000, 0).UTC()}
	recovered := &countingParser{}
	worker := newWorkerAfterFailedSecretRead(t, newFakeJobService(t), clock, getter, recovered)
	if ready := worker.ParserReady(); ready || getter.calls != 1 {
		t.Fatalf("啟動時讀取失敗，解析器應尚未就緒且只讀取過一次：ready=%v calls=%d", ready, getter.calls)
	}

	// secret 已恢復，但冷卻時間還沒過：不可重讀，解析器仍未就緒。
	getter.err = nil
	getter.output = secretStringOutput(testSecretJSON)
	clock.Advance(reloadTestWithinCooldown)
	if ready := worker.ParserReady(); ready || getter.calls != 1 {
		t.Fatalf("冷卻時間內不應重新讀取 secret：ready=%v calls=%d", ready, getter.calls)
	}

	// 冷卻時間過後的下一次檢查才重讀，成功就建立解析器。
	clock.Advance(reloadTestPastCooldown - reloadTestWithinCooldown)
	if ready := worker.ParserReady(); !ready || getter.calls != 2 {
		t.Fatalf("冷卻時間過後應重讀一次並就緒：ready=%v calls=%d", ready, getter.calls)
	}
	parser, setupErr := worker.currentParser(context.Background())
	if setupErr != nil || parser != PhotoParser(recovered) {
		t.Fatalf("重讀成功後應保存新建立的解析器並清除錯誤：parser=%v err=%v", parser, setupErr)
	}

	// 成功後解析器已快取，不會再讀取 secret。
	clock.Advance(reloadTestFarFuture)
	for range 3 {
		if !worker.ParserReady() {
			t.Fatal("重讀成功後解析器應維持就緒")
		}
	}
	if getter.calls != 2 {
		t.Fatalf("解析器已快取時不應再讀取 secret：calls=%d", getter.calls)
	}
}

// TestWorkerRestartsCooldownAfterFailedReread 驗證冷卻時間過後的重讀仍然失敗時，冷卻時間重新計算：
// 新的冷卻時間內不會再讀取，過了才會讀取下一次。
func TestWorkerRestartsCooldownAfterFailedReread(t *testing.T) {
	getter := &fakeSecretGetter{err: errors.New(reloadTestThrottledMessage)}
	clock := &advancingClock{now: time.Unix(1_700_000_000, 0).UTC()}
	worker := newWorkerAfterFailedSecretRead(t, newFakeJobService(t), clock, getter, &countingParser{})

	clock.Advance(reloadTestPastCooldown)
	if ready := worker.ParserReady(); ready || getter.calls != 2 {
		t.Fatalf("冷卻時間過後應重讀一次，仍失敗時維持未就緒：ready=%v calls=%d", ready, getter.calls)
	}
	clock.Advance(reloadTestWithinCooldown)
	if ready := worker.ParserReady(); ready || getter.calls != 2 {
		t.Fatalf("重讀失敗後的新冷卻時間內不應再讀取：ready=%v calls=%d", ready, getter.calls)
	}
	clock.Advance(reloadTestPastCooldown - reloadTestWithinCooldown)
	if ready := worker.ParserReady(); ready || getter.calls != 3 {
		t.Fatalf("新的冷卻時間過後應再讀取一次：ready=%v calls=%d", ready, getter.calls)
	}
}

// TestWorkerNeverRereadsPermanentSetupErrors 驗證永久性的設定錯誤 (沒有金鑰、模型名稱錯誤、圖片主機錯誤、secret 內容格式錯誤)
// 不會觸發重讀：就算快轉超過冷卻時間，重讀函式也一次都不會被呼叫，解析器維持未就緒並保留原本的分類。
func TestWorkerNeverRereadsPermanentSetupErrors(t *testing.T) {
	cases := []struct {
		// name 是這個情境的說明，也是子測試的名稱。
		name string
		// env 是模擬的環境變數對照表。
		env map[string]string
		// secretOutput 是 secret 用戶端替身回傳的內容；為 nil 代表不應建立 secret 用戶端。
		secretOutput *secretsmanager.GetSecretValueOutput
		// wantCategory 是預期的設定錯誤分類。
		wantCategory string
	}{
		{
			name:         "沒有金鑰",
			env:          map[string]string{"ANTHROPIC_MODEL": "claude-sonnet-5-5", "IMAGE_HOSTS": "postfiles.pstatic.net"},
			wantCategory: "missing_api_key",
		},
		{
			name:         "模型名稱格式錯誤",
			env:          map[string]string{"ANTHROPIC_SECRET_ARN": testSecretARN, "ANTHROPIC_MODEL": "invalid model", "IMAGE_HOSTS": "postfiles.pstatic.net"},
			secretOutput: secretStringOutput(testSecretJSON),
			wantCategory: "invalid_model",
		},
		{
			name:         "圖片主機未核准",
			env:          map[string]string{"ANTHROPIC_SECRET_ARN": testSecretARN, "ANTHROPIC_MODEL": "claude-sonnet-5-5", "IMAGE_HOSTS": "attacker.example"},
			secretOutput: secretStringOutput(testSecretJSON),
			wantCategory: "invalid_image_hosts",
		},
		{
			name:         "secret 內容格式錯誤",
			env:          map[string]string{"ANTHROPIC_SECRET_ARN": testSecretARN, "ANTHROPIC_MODEL": "claude-sonnet-5-5", "IMAGE_HOSTS": "postfiles.pstatic.net"},
			secretOutput: secretStringOutput(`{"OTHER_FIELD":"value"}`),
			wantCategory: "secret_invalid",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			factory := unexpectedSecretClient(t)
			if testCase.secretOutput != nil {
				factory = fixedSecretClient(&fakeSecretGetter{output: testCase.secretOutput})
			}
			_, setupErr := newProductionPhotoParser(context.Background(), envFrom(testCase.env), factory)
			assertSetupError(t, setupErr, testCase.wantCategory)

			loads := 0
			clock := &advancingClock{now: time.Unix(1_700_000_000, 0).UTC()}
			worker := workerWithProductionParser(newFakeJobService(t), clock, nil, setupErr,
				WithParserReloader(func(context.Context) (PhotoParser, error) {
					loads++
					return &countingParser{}, nil
				}))

			clock.Advance(reloadTestFarFuture)
			for range 3 {
				if worker.ParserReady() {
					t.Fatal("永久性設定錯誤不可因為時間過去而變成就緒")
				}
			}
			if loads != 0 {
				t.Fatalf("永久性設定錯誤不應重新讀取：loads=%d", loads)
			}
			_, currentErr := worker.currentParser(context.Background())
			if got := parserUnavailableCategory(currentErr); got != testCase.wantCategory {
				t.Fatalf("永久性設定錯誤的分類不應改變：got=%q want=%q", got, testCase.wantCategory)
			}
		})
	}
}

// TestWorkerReadsSecretOnceForConcurrentRequests 驗證冷卻時間過後，多個請求同時檢查解析器是否就緒時，
// 只會有一個請求去讀取 secret，其他請求等它結束後直接看到結果；全部請求都看到解析器已就緒。
func TestWorkerReadsSecretOnceForConcurrentRequests(t *testing.T) {
	getter := &gatedSecretGetter{
		output:  secretStringOutput(testSecretJSON),
		entered: make(chan struct{}, reloadTestConcurrentRequests),
		release: make(chan struct{}),
	}
	clock := &advancingClock{now: time.Unix(1_700_000_000, 0).UTC()}
	transientErr := newParserSetupError(setupCategorySecretReadFailed, secretReadFailedMessage)
	worker := workerWithProductionParser(newFakeJobService(t), clock, nil, transientErr,
		WithParserReloader(secretReadLoader(reloadTestEnv(), getter, &countingParser{})))
	clock.Advance(reloadTestPastCooldown)

	var started sync.WaitGroup
	var finished sync.WaitGroup
	ready := make([]bool, reloadTestConcurrentRequests)
	for index := range reloadTestConcurrentRequests {
		started.Add(1)
		finished.Add(1)
		go func() {
			defer finished.Done()
			started.Done()
			ready[index] = worker.ParserReady()
		}()
	}
	started.Wait()
	select {
	case <-getter.entered:
	case <-time.After(reloadTestWaitLimit):
		t.Fatal("冷卻時間過後應有請求開始讀取 secret")
	}
	close(getter.release)
	finished.Wait()

	if calls := getter.calls.Load(); calls != 1 {
		t.Fatalf("同時發生的請求只應讀取一次 secret：calls=%d", calls)
	}
	for index, isReady := range ready {
		if !isReady {
			t.Fatalf("讀取成功後，第 %d 個請求應看到解析器已就緒", index)
		}
	}
}
