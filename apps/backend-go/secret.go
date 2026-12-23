package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/smithy-go"
)

// 讀取 Anthropic 金鑰所需的環境變數名稱、secret 欄位名稱、時間上限、重讀冷卻時間與固定錯誤文字。
const (
	// anthropicSecretARNEnvironmentName 是存放 secret ARN 的環境變數名稱。
	// 正式部署的函式設定只有這個 ARN，金鑰本身不放進函式設定。
	anthropicSecretARNEnvironmentName = "ANTHROPIC_SECRET_ARN"
	// anthropicAPIKeyEnvironmentName 是直接存放金鑰的環境變數，只供本機替身測試使用。
	// 只要設有 anthropicSecretARNEnvironmentName，就一律不讀它，讀取 secret 失敗時也不會退回使用它。
	anthropicAPIKeyEnvironmentName = "ANTHROPIC_API_KEY"
	// anthropicAPIKeyField 是 secret 的 JSON 物件裡，存放金鑰的欄位名稱。
	anthropicAPIKeyField = "ANTHROPIC_API_KEY"
	// secretReadTimeout 是每次讀取 secret（初始化與之後的重讀都一樣）的時間上限，避免 Lambda 初始化或請求卡住。
	secretReadTimeout = 5 * time.Second
	// secretReadRetryCooldown 是讀取 secret 暫時失敗後，到下一次允許重新讀取的最短間隔。
	// 冷卻時間內的請求不會再碰 Secrets Manager，避免它暫時故障或限流時被反覆重試而更糟。
	secretReadRetryCooldown = 30 * time.Second
	// secretReadFailedMessage 是暫時讀不到 secret（建立用戶端失敗，或呼叫失敗但不是明確的拒絕）時的固定錯誤文字，
	// 不帶入底層錯誤與 secret 內容，避免金鑰經由錯誤訊息外洩。
	secretReadFailedMessage = "暫時無法讀取 Anthropic 金鑰，可能是逾時或服務忙碌，稍後會再重試。"
	// secretInaccessibleMessage 是 Secrets Manager 明確拒絕讀取（權限不足、找不到 secret、參數或請求有誤、解密失敗）時的固定錯誤文字。
	// 這是設定有誤，不會重試。同樣不帶入底層錯誤與 secret 內容，避免角色名稱、ARN 或金鑰經由錯誤訊息外洩。
	secretInaccessibleMessage = "無法讀取 Anthropic 金鑰：Lambda 角色無法讀取或找不到 ANTHROPIC_SECRET_ARN 指向的 secret，請確認 ARN 正確、secret 存在，且 Lambda 角色有權限讀取並解密它。"
	// secretInvalidMessage 是 secret 內容格式錯誤（不是文字、不是 JSON 物件、欄位缺失或空白）時的固定錯誤文字，
	// 同樣不帶入任何 secret 內容。
	secretInvalidMessage = "Anthropic 金鑰 secret 的內容格式錯誤：必須是 JSON 物件，且 ANTHROPIC_API_KEY 欄位是非空白文字。"
)

// Secrets Manager 在 GetSecretValue 被明確拒絕時回傳的 AWS 錯誤代碼。
// 這些代碼代表設定本身有誤（權限、ARN、請求內容或加密金鑰），重讀不會改變結果，所以歸為永久性錯誤。
// 逾時、限流 (ThrottlingException)、服務端錯誤 (InternalServiceError) 與無法辨識的錯誤不在其中，維持暫時性。
const (
	// secretErrorCodeAccessDenied 代表 Lambda 角色沒有讀取這個 secret 的權限。
	secretErrorCodeAccessDenied = "AccessDeniedException"
	// secretErrorCodeResourceNotFound 代表找不到這個 secret，例如 ARN 指向的 secret 不存在或已刪除。
	secretErrorCodeResourceNotFound = "ResourceNotFoundException"
	// secretErrorCodeInvalidParameter 代表請求的參數有誤，例如 ARN 格式不正確。
	secretErrorCodeInvalidParameter = "InvalidParameterException"
	// secretErrorCodeInvalidRequest 代表請求本身不被接受，例如 secret 已排定刪除而不能讀取。
	secretErrorCodeInvalidRequest = "InvalidRequestException"
	// secretErrorCodeDecryptionFailure 代表 secret 的加密金鑰無法解密，例如 Lambda 角色沒有使用該加密金鑰的權限。
	secretErrorCodeDecryptionFailure = "DecryptionFailure"
)

// secretValueGetter 是讀取 Secrets Manager 內容所需的最小介面。
// 正式環境直接使用 AWS SDK 的用戶端，測試則換成替身，不需要連線 AWS。
type secretValueGetter interface {
	// GetSecretValue 讀取 params 指定的 secret 目前的內容。
	// 成功時回傳 secret 內容；找不到 secret、沒有讀取權限或呼叫逾時等情況，都以錯誤回傳。
	GetSecretValue(ctx context.Context, params *secretsmanager.GetSecretValueInput, optFns ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error)
}

// secretClientFactory 建立讀取 secret 的用戶端。只有確定要讀 secret 時才會呼叫，
// 所以只用環境變數金鑰的本機測試不需要任何 AWS 設定。
type secretClientFactory func(context.Context) (secretValueGetter, error)

// newAWSSecretClient 以 Lambda 執行環境的預設 AWS 設定建立 Secrets Manager 用戶端。
func newAWSSecretClient(ctx context.Context) (secretValueGetter, error) {
	awsConfig, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, err
	}
	return secretsmanager.NewFromConfig(awsConfig), nil
}

// resolveAnthropicAPIKey 決定 Anthropic 金鑰的來源，初始化時呼叫一次；
// 讀取 secret 暫時失敗 (secret_read_failed) 時，會在冷卻時間 (secretReadRetryCooldown) 過後的下一次請求再次呼叫，成功後不再呼叫；
// 讀取被明確拒絕 (secret_inaccessible) 是永久性設定錯誤，呼叫端不會再次呼叫。
//   - 設有 ANTHROPIC_SECRET_ARN：只從該 secret 讀取，讀不到就回傳設定錯誤，不會退回環境變數。
//   - 沒設 ANTHROPIC_SECRET_ARN（或只有空白）：讀取 ANTHROPIC_API_KEY 環境變數，供本機替身測試使用。
//
// 讀到的金鑰只存在記憶體中，這裡不會把它寫進任何紀錄或錯誤文字。
func resolveAnthropicAPIKey(ctx context.Context, getenv func(string) string, newClient secretClientFactory) (string, error) {
	secretARN := strings.TrimSpace(getenv(anthropicSecretARNEnvironmentName))
	if secretARN == "" {
		return getenv(anthropicAPIKeyEnvironmentName), nil
	}

	// 建立用戶端與讀取 secret 共用同一個時間上限，避免初始化卡住。
	ctx, cancel := context.WithTimeout(ctx, secretReadTimeout)
	defer cancel()
	if newClient == nil {
		return "", newParserSetupError(setupCategorySecretReadFailed, secretReadFailedMessage)
	}
	client, err := newClient(ctx)
	// 工廠回傳的用戶端是 nil（包含帶型別的 nil）時，也視為讀取失敗，避免後續呼叫出錯。
	if err != nil || isNilDependency(client) {
		return "", newParserSetupError(setupCategorySecretReadFailed, secretReadFailedMessage)
	}
	return readAnthropicAPIKey(ctx, client, secretARN)
}

// readAnthropicAPIKey 以 GetSecretValue 讀取 secret 目前的版本，並取出 JSON 欄位 ANTHROPIC_API_KEY。
// 呼叫被 AWS 明確拒絕 (權限不足、找不到、參數或請求有誤、解密失敗，見 isSecretInaccessibleError) 歸為 secret_inaccessible；
// 其他呼叫失敗 (逾時、限流、服務端錯誤、無法辨識的錯誤) 或回應是空的，歸為 secret_read_failed；
// 內容不是文字、不是 JSON 物件、欄位缺失或空白，歸為 secret_invalid。
func readAnthropicAPIKey(ctx context.Context, client secretValueGetter, secretARN string) (string, error) {
	output, err := client.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: aws.String(secretARN)})
	if err != nil {
		if isSecretInaccessibleError(err) {
			return "", newParserSetupError(setupCategorySecretInaccessible, secretInaccessibleMessage)
		}
		return "", newParserSetupError(setupCategorySecretReadFailed, secretReadFailedMessage)
	}
	if output == nil {
		return "", newParserSetupError(setupCategorySecretReadFailed, secretReadFailedMessage)
	}
	// 只支援文字形式的 secret，二進位內容（SecretBinary）視為格式錯誤。
	if output.SecretString == nil {
		return "", newParserSetupError(setupCategorySecretInvalid, secretInvalidMessage)
	}

	// 這裡刻意先解成一般的鍵值表再逐字比對欄位名稱，
	// 避免 Go 的 JSON 解析把大小寫不同的欄位名稱也當成相同欄位。
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(*output.SecretString), &fields); err != nil {
		return "", newParserSetupError(setupCategorySecretInvalid, secretInvalidMessage)
	}
	rawKey, exists := fields[anthropicAPIKeyField]
	if !exists {
		return "", newParserSetupError(setupCategorySecretInvalid, secretInvalidMessage)
	}
	var apiKey string
	if err := json.Unmarshal(rawKey, &apiKey); err != nil || strings.TrimSpace(apiKey) == "" {
		return "", newParserSetupError(setupCategorySecretInvalid, secretInvalidMessage)
	}
	return apiKey, nil
}

// isSecretInaccessibleError 判斷 GetSecretValue 的錯誤是不是 AWS 明確拒絕這次讀取：
// 錯誤（含被層層包起來的）帶有 AWS 錯誤代碼，且代碼是權限不足、找不到 secret、參數或請求有誤、解密失敗其中之一。
// 這些都是設定有誤，重讀不會改變結果，所以呼叫端視為永久性錯誤。
// 沒有 AWS 錯誤代碼的錯誤（逾時、連線中斷、context 取消）與其他代碼（限流、服務端錯誤、無法辨識的代碼）都回傳 false，維持暫時性。
func isSecretInaccessibleError(err error) bool {
	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.ErrorCode() {
	case secretErrorCodeAccessDenied,
		secretErrorCodeResourceNotFound,
		secretErrorCodeInvalidParameter,
		secretErrorCodeInvalidRequest,
		secretErrorCodeDecryptionFailure:
		return true
	default:
		return false
	}
}
