package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambdacontext"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	lambdaapi "github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/aws/smithy-go"
)

// 提交入口與背景事件共用的基本常數：受理的路徑、事件類型標記、請求大小上限與重試次數。
const (
	// agentPhotoPath 是唯一受理的 API 路徑，其他路徑一律回 404。
	agentPhotoPath = "/api/photos/agent"
	// workerTypeAgentPhoto 是背景事件的類型標記，worker 靠它認得這是 AI 照片任務。
	workerTypeAgentPhoto = "agent_photo"
	// maxRequestBodyBytes 是請求本文大小上限 (16 KiB，單位是位元組)，避免超大請求拖慢服務。
	maxRequestBodyBytes = 16 << 10
	// maxConditionalWrites 是 S3 條件寫入遇到競爭時，最多重讀並重試的次數。
	maxConditionalWrites = 3
)

// defaultJobLifetime 是 AI 任務從提交起算的有效時間：
// 6 分鐘給解析視窗，再加 2 分鐘給非同步事件排隊，總長須小於 Web 的 10 分鐘輪詢上限。
const defaultJobLifetime = 8 * time.Minute

// 驗證用的正規表示式：檢查 Idempotency-Key、部落格 ID 與文章編號的寫法。
var (
	// canonicalUUIDPattern 檢查 UUID 的標準 8-4-4-4-12 寫法 (Idempotency-Key 必須是 UUID)，大小寫字母都接受。
	canonicalUUIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	// blogIDPattern 檢查部落格 ID 只含文字、數字、底線與連字號，開頭必須是文字或數字，且最多 64 個字元。
	blogIDPattern = regexp.MustCompile(`^[\pL\pN][\pL\pN_-]{0,63}$`)
	// postIDPattern 檢查文章編號是 1 到 20 位的數字。
	postIDPattern = regexp.MustCompile(`^[0-9]{1,20}$`)
)

// AI 解析器相關的錯誤。
var (
	// ErrParserUnavailable 代表 AI 解析器尚未設定或初始化失敗。
	// 遇到它時，worker 不會解析文章，也不會寫入假的成功結果。
	ErrParserUnavailable = errors.New("AI 解析器尚未設定")
)

// 寫進任務結果、會顯示給使用者的固定說明文字。
// 說明要讓一般使用者看得懂、能照著做，不出現內部用語；技術原因另外寫進結構化紀錄。
const (
	// dispatchRejectedMessage 是背景處理被確定拒絕時，保存在任務裡並回給使用者的說明。
	dispatchRejectedMessage = "服務暫時無法開始處理這篇文章，請稍後再重新提交。"
	// parserUnavailableMessage 是 AI 解析功能設定有誤、任務因此失敗時，保存在任務裡的說明。
	parserUnavailableMessage = "服務暫時無法解析這篇文章，請稍後再重新提交。"
	// resultTooLargeMessage 是解析出來的資料太多、無法保存時，保存在任務裡的說明。
	resultTooLargeMessage = "解析出來的照片資料太多，無法保存，請改用照片較少的文章。"
	// expiredJobMessage 是任務逾期而失敗時，保存在任務裡的說明；
	// 內容須與 Python 後端 (job_store/job.py 的 _AI_EXPIRY_ERROR) 完全相同，不論哪一邊先發現逾期，使用者看到的終態都一致。
	expiredJobMessage = "AI 解析逾時，請重新提交文章。"
	// failedJobFallbackMessage 是已失敗任務沒有任何可顯示錯誤時的通用說明。
	failedJobFallbackMessage = "文章解析失敗，請稍後再重新提交。"
)

// 提交入口直接回給呼叫端的固定說明文字。
// 說明要讓一般使用者看得懂、能照著做，不出現內部用語；技術原因另外寫進結構化紀錄。
const (
	// invalidArticleURLMessage 是文章網址本身不合格 (缺少網址、不是 HTTPS、不支援的主機、不是單篇文章等) 時的說明，狀態碼 400；
	// 使用者換一個網址就能解決，所以只有網址驗證失敗才用它，其他請求格式問題改用 requestFormatMessage。
	// 文字與 Web 規格範例「Show a rejected article URL message」一致。
	invalidArticleURLMessage = "請貼上單篇 Naver 部落格文章的網址。"
	// serviceBusyMessage 是暫時無法處理、稍後重試即可恢復時的說明，狀態碼 503；Web 對 503 會自動重試，最後才顯示它。
	serviceBusyMessage = "服務暫時忙碌，請稍後再試一次。"
	// requestConflictOtherJobMessage 是同一把請求鍵已綁定其他任務時的說明，狀態碼 409。
	requestConflictOtherJobMessage = "這次送出與先前的請求衝突，請重新送出一次。"
	// requestConflictOtherArticleMessage 是同一把請求鍵已用於另一篇文章時的說明，狀態碼 409。
	requestConflictOtherArticleMessage = "這次送出與先前另一篇文章的請求衝突，請重新送出一次。"
	// requestFormatMessage 是請求的整體格式無法處理 (缺少或不是 UUID 的 Idempotency-Key、本文過大、JSON 格式錯誤、
	// 未知欄位、多餘資料、編碼無法解開、事件版本不對) 時的說明，狀態碼 400；
	// 使用者無法自行修正，只能重新整理後再試，所以不可要求使用者換網址。
	requestFormatMessage = "這次送出的內容無法處理，請重新整理頁面後再試一次。"
	// routeNotFoundMessage 是請求的路徑不是受理的路徑時的說明，狀態碼 404。
	routeNotFoundMessage = "找不到要求的服務，請重新整理頁面後再試一次。"
	// methodNotAllowedMessage 是請求的方法不是受理的方法時的說明，狀態碼 405。
	methodNotAllowedMessage = "這個操作目前不支援，請重新整理頁面後再試一次。"
)

// 提交入口寫進結構化紀錄用的事件名稱。欄位 event 讓 CloudWatch Logs Insights 可以直接篩選紀錄種類。
const (
	// logEventSubmitRejected 是提交入口沒有受理請求 (回 4xx 或 503，或重送已逾期未受理的任務而收斂為失敗的 500) 時那一筆紀錄的事件名稱；
	// 欄位 reason 說明是哪一種情況，使用者看到的白話說明背後的技術原因由它查證。
	logEventSubmitRejected = "submit_rejected"
	// logEventDispatchFailure 是背景任務派送失敗時那一筆紀錄的事件名稱；欄位 failure_kind 區分確定拒絕與結果不明。
	logEventDispatchFailure = "dispatch_failure"
)

// 提交入口沒有受理請求的原因，寫進紀錄的 reason 欄位 (英文 snake_case，方便篩選)。
const (
	// submitReasonUnsupportedEventVersion 代表事件不是 HTTP API v2 的 2.0 格式。
	submitReasonUnsupportedEventVersion = "unsupported_event_version"
	// submitReasonRouteNotFound 代表請求路徑不是 agentPhotoPath。
	submitReasonRouteNotFound = "route_not_found"
	// submitReasonMethodNotAllowed 代表請求方法不是 POST。
	submitReasonMethodNotAllowed = "method_not_allowed"
	// submitReasonDependencyMissing 代表提交入口缺少儲存、派送器或時鐘，尚未設定完成。
	submitReasonDependencyMissing = "dependency_missing"
	// submitReasonParserNotReady 代表 AI 解析器尚未就緒 (沒有提供檢查、設定有誤或讀取 secret 暫時失敗)。
	submitReasonParserNotReady = "parser_not_ready"
	// submitReasonInvalidRequest 代表請求本文、文章網址或 Idempotency-Key 沒有通過驗證；細節寫在 detail 欄位。
	submitReasonInvalidRequest = "invalid_request"
	// submitReasonKeyBoundToOtherJob 代表同一把 Idempotency-Key 已綁定其他任務，或綁定的不是 AI 任務。
	submitReasonKeyBoundToOtherJob = "key_bound_to_other_job"
	// submitReasonKeyUsedForOtherArticle 代表同一把 Idempotency-Key 已用於另一篇文章。
	submitReasonKeyUsedForOtherArticle = "key_used_for_other_article"
	// submitReasonStoreReadFailed 代表暫時讀不到任務。
	submitReasonStoreReadFailed = "store_read_failed"
	// submitReasonStoreCreateFailed 代表暫時無法建立任務。
	submitReasonStoreCreateFailed = "store_create_failed"
	// submitReasonCreateContention 代表建立任務時反覆遇到競爭，超過重試次數。
	submitReasonCreateContention = "create_contention"
	// submitReasonReplayNotDispatchable 代表重送的任務不在可派送的狀態 (不是處理中也不是失敗，又沒有受理紀錄)，所以不再派送。
	submitReasonReplayNotDispatchable = "replay_not_dispatchable"
	// submitReasonExpiredOnReplay 代表重送時發現任務已逾期，又沒有派送確認也沒有 worker 認領，
	// 已收斂為逾時失敗並回 500；這是正常收斂，不是錯誤。
	submitReasonExpiredOnReplay = "expired_on_replay"
	// submitReasonExpireSaveFailed 代表重送時發現任務已逾期未受理，但暫時無法把它保存為逾時失敗。
	submitReasonExpireSaveFailed = "expire_save_failed"
	// submitReasonExpireContention 代表重送時發現任務已逾期未受理，但把它保存為逾時失敗時反覆遇到競爭，超過重試次數。
	submitReasonExpireContention = "expire_contention"
	// submitReasonConfirmStateChanged 代表派送已確認，但任務已不是處理中 (例如已逾期或已失敗)，需要呼叫端重送。
	submitReasonConfirmStateChanged = "confirm_state_changed"
	// submitReasonConfirmSaveFailed 代表派送已確認，但暫時無法保存確認時間。
	submitReasonConfirmSaveFailed = "confirm_save_failed"
	// submitReasonConfirmContention 代表派送已確認，但保存確認時間時反覆遇到競爭，超過重試次數。
	submitReasonConfirmContention = "confirm_contention"
	// submitReasonRejectionSaveFailed 代表派送被確定拒絕，但任務狀態無法安全更新為失敗。
	submitReasonRejectionSaveFailed = "rejection_save_failed"
	// submitReasonRejectionContention 代表派送被確定拒絕，但把任務更新為失敗時反覆遇到競爭，超過重試次數。
	submitReasonRejectionContention = "rejection_contention"
)

// 派送失敗種類寫進紀錄的 failure_kind 欄位的值。
const (
	// dispatchKindRejected 代表派送被確定拒絕。
	dispatchKindRejected = "rejected"
	// dispatchKindOutcomeUnknown 代表派送結果不明。
	dispatchKindOutcomeUnknown = "outcome_unknown"
)

// DispatchFailureKind 是背景派送失敗的種類，用來區分「確定被拒絕」與「結果不明」兩種處理方式。
type DispatchFailureKind uint8

// 派送失敗的兩種種類。派送「已確認」不是失敗，所以沒有對應的種類。
const (
	// DispatchRejected 代表 Lambda 確定拒絕了這次呼叫 (權限不足、函式不存在、請求無效等)，重試也不會成功，任務會被標為失敗。
	DispatchRejected DispatchFailureKind = iota + 1
	// DispatchOutcomeUnknown 代表無法確定事件有沒有送達 (逾時、限流、服務端錯誤等)，任務維持處理中，等同一把 Idempotency-Key 重送時再派送。
	DispatchOutcomeUnknown
)

// DispatchFailure 用型別區分明確拒絕與呼叫結果不明。
type DispatchFailure struct {
	// Kind 是派送失敗的種類：DispatchRejected 是確定被拒絕，DispatchOutcomeUnknown 是結果不明。
	Kind DispatchFailureKind
	// Cause 是造成派送失敗的底層原始錯誤，可用 errors.Is 與 errors.As 穿過 DispatchFailure 取得；
	// 為 nil 時，Error 會回報「結果不明」。
	Cause error
}

// Error 回傳白話的派送失敗說明：依種類分成「遭拒」與「結果不明」，並附上底層原因。
func (e *DispatchFailure) Error() string {
	if e == nil || e.Cause == nil {
		return "背景任務派送結果不明"
	}
	if e.Kind == DispatchRejected {
		return "背景任務派送遭拒：" + e.Cause.Error()
	}
	return "背景任務派送結果不明：" + e.Cause.Error()
}

// Unwrap 讓 errors.Is 與 errors.As 能穿過 DispatchFailure，找到底層的原始錯誤。
func (e *DispatchFailure) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// WorkerEvent 是提交入口派送給背景 worker 的事件。
// 事件裡不放文章網址，worker 一律回 S3 讀取任務資料，避免事件內容與任務不一致。
type WorkerEvent struct {
	// WorkerType 標明事件種類，固定是 workerTypeAgentPhoto ("agent_photo")；Lambda 靠 _worker_type 欄位認出這是背景事件。
	WorkerType string `json:"_worker_type"`
	// JobID 指出要處理哪個任務，是小寫 UUID；worker 依它回 S3 讀取任務資料。
	JobID string `json:"job_id"`
}

// BackgroundDispatcher 負責把背景事件送出去。抽成介面，讓測試可以用替身，不必真的呼叫 Lambda。
type BackgroundDispatcher interface {
	// Dispatch 把背景事件送出去。第二個參數是目前這次執行的 Lambda invoked ARN (含 alias)，背景事件要送回同一個函式版本。
	// 派送已確認時回傳 nil；失敗時回傳 *DispatchFailure，以 Kind 區分「確定被拒絕」與「結果不明」，其他無法分類的錯誤視同結果不明。
	Dispatch(context.Context, string, WorkerEvent) error
}

// lambdaInvokeAPI 是派送器需要的最小 Lambda 用戶端介面，只用到 Invoke，測試可換成替身。
type lambdaInvokeAPI interface {
	// Invoke 呼叫一次指定的 Lambda 函式；派送器以非同步方式呼叫，並用選項函式停用 SDK 的自動重試。
	// 成功時回傳 Lambda 的輸出 (狀態碼 202 代表已受理)，失敗時回傳 SDK 的錯誤。
	Invoke(context.Context, *lambdaapi.InvokeInput, ...func(*lambdaapi.Options)) (*lambdaapi.InvokeOutput, error)
}

// LambdaDispatcher 以非同步 Invoke 呼叫目前這個 Lambda 自己，讓背景 worker 在另一次執行中處理任務。
type LambdaDispatcher struct {
	// client 是呼叫 Lambda Invoke 的用戶端；nil 代表未設定，派送時會回報「確定拒絕」。
	client lambdaInvokeAPI
}

// NewLambdaDispatcher 建立派送器。傳入帶型別的 nil 用戶端時一律視為未設定，
// 派送時會回報「確定拒絕」，避免呼叫 nil 指標而當機。
func NewLambdaDispatcher(client lambdaInvokeAPI) *LambdaDispatcher {
	if isNilDependency(client) {
		client = nil
	}
	return &LambdaDispatcher{client: client}
}

// Dispatch 以非同步方式呼叫 Lambda，結果分成三類：
//   - 已確認：Lambda 回 HTTP 202，回傳 nil。
//   - 確定拒絕：權限不足、函式不存在、請求無效或過大等，重試也不會改變結果。
//   - 結果不明：逾時、限流、函式更新中、服務端錯誤，以及任何無法分類的錯誤；事件可能已送達，也可能沒有。
//
// 每次提交只呼叫一次，刻意停用 SDK 的自動重試：要不要重送，交給客戶端以同一把 Idempotency-Key 再提交時決定。
func (d *LambdaDispatcher) Dispatch(ctx context.Context, invokedFunctionARN string, event WorkerEvent) error {
	if d == nil || d.client == nil {
		return &DispatchFailure{Kind: DispatchRejected, Cause: errors.New("Lambda 用戶端未設定")}
	}
	if strings.TrimSpace(invokedFunctionARN) == "" {
		return &DispatchFailure{Kind: DispatchRejected, Cause: errors.New("Lambda invoked ARN 不存在")}
	}
	if event.WorkerType != workerTypeAgentPhoto {
		return &DispatchFailure{Kind: DispatchRejected, Cause: errors.New("背景事件類型錯誤")}
	}
	payload, err := json.Marshal(event)
	if err != nil {
		return &DispatchFailure{Kind: DispatchRejected, Cause: fmt.Errorf("編碼背景事件失敗：%w", err)}
	}
	output, err := d.client.Invoke(ctx, &lambdaapi.InvokeInput{
		FunctionName:   aws.String(invokedFunctionARN),
		InvocationType: lambdatypes.InvocationTypeEvent,
		Payload:        payload,
	}, func(options *lambdaapi.Options) {
		options.Retryer = aws.NopRetryer{}
	})
	if err != nil {
		if isExplicitLambdaRejection(err) {
			return &DispatchFailure{Kind: DispatchRejected, Cause: err}
		}
		return &DispatchFailure{Kind: DispatchOutcomeUnknown, Cause: err}
	}
	if output == nil {
		return &DispatchFailure{Kind: DispatchOutcomeUnknown, Cause: errors.New("Lambda 沒有回傳派送結果")}
	}
	if output.StatusCode != http.StatusAccepted {
		kind := DispatchOutcomeUnknown
		if isDefiniteRejectionStatus(int(output.StatusCode)) {
			kind = DispatchRejected
		}
		return &DispatchFailure{Kind: kind, Cause: fmt.Errorf("Lambda 回傳非接受狀態 %d", output.StatusCode)}
	}
	return nil
}

// definiteRejectionErrorCodes 是「重試也不會改變結果」的 Lambda 錯誤代碼：
// 權限不足、函式不存在、請求內容無效或請求過大。
// 只有在拿不到 HTTP 狀態碼時，才會單靠這份清單判斷。
var definiteRejectionErrorCodes = map[string]struct{}{
	"AccessDeniedException":          {},
	"ResourceNotFoundException":      {},
	"InvalidParameterValueException": {},
	"InvalidRequestContentException": {},
	"RequestTooLargeException":       {},
}

// retryableLambdaErrorCodes 是 Lambda 專屬、過一會兒可能就恢復的錯誤代碼：
// 限流、函式正在更新中、服務端錯誤。
// SDK 內建的限流與逾時代碼清單另外一併參考，不在這裡重複列出。
var retryableLambdaErrorCodes = map[string]struct{}{
	"TooManyRequestsException":  {},
	"ResourceConflictException": {},
	"ServiceException":          {},
}

// isDefiniteRejectionStatus 判斷 HTTP 狀態碼是否為確定拒絕：
// 400（請求無效）、403（權限不足）、404（函式不存在）、413（請求過大）。
// 429（限流）、409（函式更新中）與 5xx 都可能因稍後重試而改變，不算確定拒絕。
func isDefiniteRejectionStatus(statusCode int) bool {
	switch statusCode {
	case http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusRequestEntityTooLarge:
		return true
	default:
		return false
	}
}

// isRetryableLambdaErrorCode 判斷錯誤代碼是否屬於「稍後可能恢復」的暫時性錯誤。
func isRetryableLambdaErrorCode(code string) bool {
	for _, codes := range []map[string]struct{}{
		retryableLambdaErrorCodes,
		retry.DefaultThrottleErrorCodes,
		retry.DefaultRetryableErrorCodes,
	} {
		if _, found := codes[code]; found {
			return true
		}
	}
	return false
}

// isExplicitLambdaRejection 判斷 Lambda 呼叫錯誤是否為「確定拒絕」。
// 判斷只依 SDK 回傳的錯誤代碼與 HTTP 狀態碼，不看錯誤訊息文字；
// 無法判斷的錯誤一律當成結果不明，避免把可能已送達的任務永久標為失敗。
func isExplicitLambdaRejection(err error) bool {
	var apiError smithy.APIError
	hasAPIError := errors.As(err, &apiError)
	var errorCode string
	if hasAPIError {
		errorCode = apiError.ErrorCode()
		// 限流、函式更新中等暫時性錯誤，即使狀態碼落在 4xx 也不算確定拒絕。
		if isRetryableLambdaErrorCode(errorCode) {
			return false
		}
	}

	var responseError httpStatusError
	if errors.As(err, &responseError) {
		return isDefiniteRejectionStatus(responseError.HTTPStatusCode())
	}
	if hasAPIError {
		_, definite := definiteRejectionErrorCodes[errorCode]
		return definite
	}
	return false
}

// isNilDependency 判斷依賴是否為 nil，包含「介面裡裝著 nil 指標」這種一般 == nil 判斷不出來的情況，
// 避免等到實際呼叫時才當機。
func isNilDependency(dependency any) bool {
	if dependency == nil {
		return true
	}

	value := reflect.ValueOf(dependency)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Ptr, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

// ParserReadiness 讓提交入口得知 AI 解析器在 Lambda 初始化時是否設定成功。
// 沒有提供這項檢查時，提交入口一律視為解析器尚未就緒，不會默默放行。
type ParserReadiness interface {
	// ParserReady 回報 AI 解析器是否已完成設定。回傳 true 提交入口才會受理請求；
	// 回傳 false 代表解析器缺失或初始化失敗，提交入口會回 503，不建立任務也不派送。
	ParserReady() bool
}

// Submitter 是提交入口，處理 POST /api/photos/agent：驗證請求、以 Idempotency-Key 建立或讀回任務、派送背景事件。
// 同一把 Idempotency-Key 只對應一個任務 (job_id 直接使用該 key)，重複提交不會建立第二個任務。
type Submitter struct {
	// store 是任務儲存，用來建立與讀回任務；nil 代表尚未設定，提交時回 503。
	store JobRepository
	// dispatcher 是背景派送器，負責把背景事件送給 worker；nil 代表尚未設定，提交時回 503。
	dispatcher BackgroundDispatcher
	// clock 提供目前時間，用來計算任務的建立時間、期限與派送確認時間；沒有提供時使用系統時間。
	clock Clock
	// parser 是解析器就緒檢查；nil 代表沒有提供，提交入口一律視為尚未就緒，回 503。
	parser ParserReadiness
	// logger 是輸出結構化紀錄的 logger：回給使用者的說明改成白話後，沒有受理請求的技術原因與派送失敗的細節都寫在這裡。
	logger *slog.Logger
}

// SubmitterOption 調整 Submitter 的選用設定。
type SubmitterOption func(*Submitter)

// WithSubmitterLogger 指定紀錄輸出的 logger。測試用它擷取紀錄，不必修改全域 logger。
func WithSubmitterLogger(logger *slog.Logger) SubmitterOption {
	return func(s *Submitter) {
		if logger != nil {
			s.logger = logger
		}
	}
}

// NewSubmitter 建立提交入口。帶型別的 nil 依賴一律視為未設定，提交時會回 503；沒有提供時鐘時使用系統時間。
// 沒有指定 logger 時，紀錄以 JSON 格式寫到標準輸出，與 worker 的預設相同。
func NewSubmitter(store JobRepository, dispatcher BackgroundDispatcher, clock Clock, parser ParserReadiness, options ...SubmitterOption) *Submitter {
	if isNilDependency(store) {
		store = nil
	}
	if isNilDependency(dispatcher) {
		dispatcher = nil
	}
	if isNilDependency(clock) {
		clock = systemClock{}
	}
	if isNilDependency(parser) {
		parser = nil
	}
	submitter := &Submitter{store: store, dispatcher: dispatcher, clock: clock, parser: parser, logger: newJSONLogger(os.Stdout)}
	for _, apply := range options {
		apply(submitter)
	}
	return submitter
}

// submissionRequest 是請求本文的 JSON 格式，只允許 blog_url 一個欄位。
type submissionRequest struct {
	// BlogURL 是呼叫端要解析的文章網址，尚未正規化，之後由 NormalizeBlogURL 處理。
	BlogURL string `json:"blog_url"`
}

// apiResponse 是回給呼叫端的 JSON 本文：成功時帶 job_id 與 status，失敗時只帶 error 說明。
type apiResponse struct {
	// JobID 是受理的任務 ID，只在成功 (202) 時有值；空字串時 JSON 會省略這個欄位。
	JobID string `json:"job_id,omitempty"`
	// Status 是任務狀態，成功 (202) 時固定是 processing；空字串時 JSON 會省略這個欄位。
	Status string `json:"status,omitempty"`
	// Error 是給呼叫端看的白話錯誤說明，只在失敗時有值；空字串時 JSON 會省略這個欄位。
	Error string `json:"error,omitempty"`
}

// Handle 處理一次提交請求，回應碼的意義如下：
//   - 202：任務已受理 (新建立，或同一把 Idempotency-Key 重送)，回傳 job_id 與 processing。
//   - 400：文章網址不合格 (請使用者換網址)，或請求格式、Idempotency-Key 無效 (請使用者重新整理後再試)。
//   - 404、405：API 路徑或 HTTP 方法不對。
//   - 409：同一把 Idempotency-Key 已綁定其他文章或其他任務。
//   - 503：解析器尚未就緒、暫時無法讀寫 S3，或派送結果不明；可用同一把 Idempotency-Key 重試。
//   - 500：任務已確定失敗 (例如派送被確定拒絕)，回傳已保存的錯誤說明。
//
// 所有回應的 error 都是一般使用者看得懂、能照做的白話說明，不提內部用語；
// 沒有受理的技術原因 (哪一種情況、底層錯誤的分類) 另外寫進結構化紀錄。
func (s *Submitter) Handle(ctx context.Context, request events.APIGatewayV2HTTPRequest) events.APIGatewayV2HTTPResponse {
	if request.Version != "2.0" {
		return s.reject(slog.LevelWarn, http.StatusBadRequest, requestFormatMessage, "", submitReasonUnsupportedEventVersion)
	}
	if requestPathWithoutStage(request) != agentPhotoPath {
		return s.reject(slog.LevelInfo, http.StatusNotFound, routeNotFoundMessage, "", submitReasonRouteNotFound)
	}
	if request.RequestContext.HTTP.Method != http.MethodPost {
		return s.reject(slog.LevelInfo, http.StatusMethodNotAllowed, methodNotAllowedMessage, "", submitReasonMethodNotAllowed)
	}
	if s == nil || s.store == nil || s.dispatcher == nil || s.clock == nil {
		return s.busy("", submitReasonDependencyMissing)
	}
	if s.parser == nil || !s.parser.ParserReady() {
		return s.busy("", submitReasonParserNotReady)
	}

	input, err := parseSubmissionRequest(request)
	if err != nil {
		// 驗證錯誤的文字只描述哪一項不合格，不含使用者送來的網址或鍵的內容，可以放心寫進紀錄。
		// 紀錄的 reason 與 detail 維持原樣；只有回給使用者的說明依錯誤種類區分，見 submissionRejectionMessage。
		return s.reject(slog.LevelInfo, http.StatusBadRequest, submissionRejectionMessage(err), "", submitReasonInvalidRequest, slog.String("detail", err.Error()))
	}
	return s.submit(ctx, input, invokedFunctionARN(ctx))
}

// reject 記錄沒有受理的技術原因，再回傳只帶白話說明的錯誤回應。
// jobID 是已知的任務 ID，還不知道時傳空字串，紀錄就不會有 job_id 欄位。
func (s *Submitter) reject(level slog.Level, status int, message, jobID, reason string, attrs ...slog.Attr) events.APIGatewayV2HTTPResponse {
	s.logRejected(level, status, jobID, reason, attrs...)
	return errorResponse(status, message)
}

// busy 是「暫時無法處理，請稍後再試」的 503 回應，並把技術原因寫進紀錄。Web 對 503 會自動重試。
func (s *Submitter) busy(jobID, reason string, attrs ...slog.Attr) events.APIGatewayV2HTTPResponse {
	return s.reject(slog.LevelWarn, http.StatusServiceUnavailable, serviceBusyMessage, jobID, reason, attrs...)
}

// logRejected 寫入一筆提交入口沒有受理請求的紀錄。
// 只記錄原因分類、狀態碼與底層錯誤的分類，不記錄金鑰、文章網址或任何 secret 內容。
// 提交入口尚未建立 (s 是 nil) 或沒有 logger 時不寫紀錄，避免影響回應。
func (s *Submitter) logRejected(level slog.Level, status int, jobID, reason string, attrs ...slog.Attr) {
	if s == nil || s.logger == nil {
		return
	}
	fields := []slog.Attr{slog.String("event", logEventSubmitRejected)}
	if jobID != "" {
		fields = append(fields, slog.String("job_id", jobID))
	}
	fields = append(fields, slog.Int("http_status", status), slog.String("reason", reason))
	fields = append(fields, attrs...)
	s.logger.LogAttrs(context.Background(), level, "提交入口沒有受理這次請求", fields...)
}

// httpStatusError 是帶有 HTTP 狀態碼的錯誤，AWS SDK 的 HTTP 回應錯誤符合這個介面。
type httpStatusError interface {
	// HTTPStatusCode 回傳這個錯誤所屬的 HTTP 回應狀態碼，用來判斷是不是確定拒絕，也用來寫進紀錄。
	HTTPStatusCode() int
}

// errorDetailAttrs 取出底層錯誤的分類，用來寫進紀錄：Go 的錯誤型別、AWS 的錯誤代碼與 HTTP 狀態碼 (有才寫)。
// 刻意不使用錯誤文字，因為 SDK 的錯誤文字可能含請求位址或回應內容。
func errorDetailAttrs(err error) []slog.Attr {
	if err == nil {
		return nil
	}
	attrs := []slog.Attr{slog.String("error_type", fmt.Sprintf("%T", err))}
	var apiError smithy.APIError
	if errors.As(err, &apiError) {
		attrs = append(attrs, slog.String("error_code", apiError.ErrorCode()))
	}
	var statusError httpStatusError
	if errors.As(err, &statusError) {
		attrs = append(attrs, slog.Int("error_http_status", statusError.HTTPStatusCode()))
	}
	return attrs
}

// logDispatchFailure 寫入一筆背景任務派送失敗的紀錄：確定被拒絕是 error，結果不明是 warn。
// cause 是底層的原始錯誤，只取分類寫進紀錄 (見 errorDetailAttrs)。
func (s *Submitter) logDispatchFailure(level slog.Level, jobID, failureKind string, cause error) {
	if s == nil || s.logger == nil {
		return
	}
	message := "背景任務派送結果不明，任務維持處理中並請呼叫端稍後重試"
	if failureKind == dispatchKindRejected {
		message = "背景任務派送被確定拒絕，任務將保存為失敗"
	}
	fields := []slog.Attr{
		slog.String("event", logEventDispatchFailure),
		slog.String("job_id", jobID),
		slog.String("failure_kind", failureKind),
	}
	fields = append(fields, errorDetailAttrs(cause)...)
	s.logger.LogAttrs(context.Background(), level, message, fields...)
}

// requestPathWithoutStage 只移除與 API Gateway stage 完全相符的路徑節點前綴。
func requestPathWithoutStage(request events.APIGatewayV2HTTPRequest) string {
	path := request.RawPath
	stage := request.RequestContext.Stage
	stagePrefix := "/" + stage
	if stage != "" && strings.HasPrefix(path, stagePrefix+"/") {
		return strings.TrimPrefix(path, stagePrefix)
	}
	return path
}

// parseSubmissionRequest 驗證並解析提交請求：本文大小有上限 (含 base64 編碼的情況)，只允許已知欄位且不得有多餘資料，
// 文章網址必須能正規化，Idempotency-Key 標頭必須剛好一個且是有效的 UUID。
// 成功時回傳正規化後的文章網址與小寫的 UUID。
// 只有文章網址驗證失敗 (含缺少 blog_url) 會回傳 *articleURLError，其他都是請求格式問題，呼叫端靠這個區分要回哪一種說明。
func parseSubmissionRequest(request events.APIGatewayV2HTTPRequest) (submissionInput, error) {
	var bodyReader io.Reader
	// API Gateway 可能把本文以 base64 傳入：編碼後與解碼後的大小都要檢查，兩者都不可超過上限。
	if request.IsBase64Encoded {
		if len(request.Body) == 0 || len(request.Body) > base64.StdEncoding.EncodedLen(maxRequestBodyBytes) {
			return submissionInput{}, errors.New("請求本文超過允許大小")
		}
		decoded, err := base64.StdEncoding.DecodeString(request.Body)
		if err != nil {
			return submissionInput{}, errors.New("請求本文編碼格式錯誤")
		}
		if len(decoded) == 0 || len(decoded) > maxRequestBodyBytes {
			return submissionInput{}, errors.New("請求本文大小錯誤")
		}
		bodyReader = bytes.NewReader(decoded)
	} else {
		if len(request.Body) == 0 || len(request.Body) > maxRequestBodyBytes {
			return submissionInput{}, errors.New("請求本文大小錯誤")
		}
		bodyReader = strings.NewReader(request.Body)
	}
	decoder := json.NewDecoder(bodyReader)
	decoder.DisallowUnknownFields()
	var input submissionRequest
	if err := decoder.Decode(&input); err != nil {
		return submissionInput{}, errors.New("請求本文格式錯誤")
	}
	// 本文只能有一個 JSON 物件，後面不可再接其他資料。
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return submissionInput{}, errors.New("請求本文含有多餘資料")
	}

	blogURL, err := NormalizeBlogURL(input.BlogURL)
	if err != nil {
		return submissionInput{}, &articleURLError{cause: err}
	}
	key, ok := uniqueHeaderValue(request.Headers, "Idempotency-Key")
	if !ok {
		return submissionInput{}, errors.New("Idempotency-Key 格式錯誤")
	}
	jobID, err := normalizeUUID(key)
	if err != nil {
		return submissionInput{}, err
	}
	return submissionInput{BlogURL: blogURL, IdempotencyKey: jobID}, nil
}

// articleURLError 代表請求裡的文章網址本身不合格：缺少 blog_url、不是 HTTPS、不支援的主機、不是單篇文章等，
// 也就是 NormalizeBlogURL 驗證失敗。使用者換一個網址就能解決，所以和請求格式問題分開處理。
type articleURLError struct {
	// cause 是 NormalizeBlogURL 回報的具體原因，只描述哪一項不合格，不含使用者送來的網址內容。
	cause error
}

// Error 回傳具體原因的文字，讓紀錄 detail 欄位的內容與沒有包裝時相同。
func (e *articleURLError) Error() string {
	return e.cause.Error()
}

// Unwrap 回傳具體原因，讓 errors.Is 與 errors.As 可以繼續比對底層錯誤。
func (e *articleURLError) Unwrap() error {
	return e.cause
}

// submissionRejectionMessage 依 parseSubmissionRequest 回傳的錯誤，決定要回給使用者的 400 說明：
// 只有文章網址本身不合格時，才請使用者貼上單篇文章的網址 (invalidArticleURLMessage)；
// 其他都是請求格式問題 (Idempotency-Key 缺少或無效、本文過大、JSON 格式錯誤、未知欄位、多餘資料、編碼無法解開)，
// 使用者換網址也沒有用，所以請使用者重新整理頁面後再試 (requestFormatMessage)。
func submissionRejectionMessage(err error) string {
	var urlError *articleURLError
	if errors.As(err, &urlError) {
		return invalidArticleURLMessage
	}
	return requestFormatMessage
}

// submissionInput 是通過驗證的提交內容。
type submissionInput struct {
	// BlogURL 是正規化後的文章網址，格式是 https://blog.naver.com/{blogId}/{logNo}。
	BlogURL string
	// IdempotencyKey 是小寫 UUID 的 Idempotency-Key，同時也是任務的 job_id。
	IdempotencyKey string
}

// uniqueHeaderValue 取出指定標頭的值 (名稱不分大小寫)。標頭重複出現或值是空白時視為無效，
// 避免同一個請求帶著兩把不同的 key。
func uniqueHeaderValue(headers map[string]string, headerName string) (string, bool) {
	var value string
	count := 0
	for name, candidate := range headers {
		if strings.EqualFold(name, headerName) {
			count++
			value = strings.TrimSpace(candidate)
		}
	}
	return value, count == 1 && value != ""
}

// submit 建立新任務。以 S3 條件寫入 (只在不存在時建立) 保證同一把 Idempotency-Key 只會有一個任務，建立成功才派送背景事件。
// key 已經存在或建立時發生競爭，就改走重送流程讀回既有任務；競爭時最多重試 maxConditionalWrites 次。
// 任務期限是提交後 8 分鐘 (defaultJobLifetime)，以 UTC 的 Unix 秒保存。
func (s *Submitter) submit(ctx context.Context, input submissionInput, invokedARN string) events.APIGatewayV2HTTPResponse {
	now := s.clock.Now().UTC().Unix()
	job := Job{
		JobID:               input.IdempotencyKey,
		Status:              jobStatusProcessing,
		BlogURL:             input.BlogURL,
		Result:              nil,
		CreatedAt:           now,
		Parser:              jobParserAI,
		ExpiresAt:           now + int64(defaultJobLifetime/time.Second),
		DispatchConfirmedAt: nil,
		WorkerClaimedAt:     nil,
	}

	for attempt := 0; attempt < maxConditionalWrites; attempt++ {
		etag, err := s.store.CreateIfAbsent(ctx, job)
		if err == nil {
			return s.dispatchJob(ctx, job, etag, invokedARN)
		}
		if errors.Is(err, ErrJobAlreadyExists) {
			return s.handleReplay(ctx, input, invokedARN)
		}
		if errors.Is(err, ErrWriteConflict) {
			// 建立時遇到競爭：重讀看看別人是否已建立同一個任務；還讀不到就再試一次建立。
			existing, existingETag, readErr := s.store.Get(ctx, job.JobID)
			if readErr == nil {
				return s.replayResponse(ctx, existing, existingETag, input.BlogURL, invokedARN)
			}
			if !errors.Is(readErr, ErrJobNotFound) {
				return s.busy(job.JobID, submitReasonStoreReadFailed, errorDetailAttrs(readErr)...)
			}
			continue
		}
		return s.busy(job.JobID, submitReasonStoreCreateFailed, errorDetailAttrs(err)...)
	}
	return s.busy(job.JobID, submitReasonCreateContention)
}

// handleReplay 在 key 已經存在時，讀回既有任務並交給 replayResponse 處理；讀不到時回 503，請呼叫端用同一把 key 重試。
func (s *Submitter) handleReplay(ctx context.Context, input submissionInput, invokedARN string) events.APIGatewayV2HTTPResponse {
	existing, etag, err := s.store.Get(ctx, input.IdempotencyKey)
	if err != nil {
		return s.busy(input.IdempotencyKey, submitReasonStoreReadFailed, errorDetailAttrs(err)...)
	}
	return s.replayResponse(ctx, existing, etag, input.BlogURL, invokedARN)
}

// replayResponse 處理「同一個 Idempotency-Key 再次送達」的請求。
//   - 任務綁定了其他文章或不是 AI 任務：回 409。
//   - 已確認派送或 worker 已認領：回 202 與原任務 ID，不再派送。
//   - 已失敗：回 500 與已保存的錯誤說明。
//   - 處理中、未逾期、尚未確認也沒被認領：重新派送同一個任務，依派送結果回應。
//     重複派送是安全的，worker 以 ETag 條件寫入認領，每個任務最多只會啟動一次付費解析。
//   - 處理中、已逾期、尚未確認也沒被認領：以 ETag 條件寫入與 worker 相同的逾時失敗內容 (expiredJob)，回 500 與逾時說明，不派送。
//     條件寫入輸給別人時重讀任務，依最新狀態重新判斷 (例如已被認領就回 202、已失敗就回 500)；
//     重讀失敗，或競爭超過 maxConditionalWrites 次，回 503，讓呼叫端用同一把 Idempotency-Key 重試。
//   - 其餘情況 (例如狀態不是處理中也不是失敗，又沒有受理紀錄)：回 503，不派送。
//
// 只有「處理中、已逾期、沒有任何受理紀錄」的任務才會被改成失敗；已完成或已受理的任務一律不會被這裡改寫。
func (s *Submitter) replayResponse(ctx context.Context, existing Job, etag, requestedURL, invokedARN string) events.APIGatewayV2HTTPResponse {
	// attempt 是已經嘗試過的條件寫入次數；每次條件寫入輸掉就重讀，再用最新狀態重新判斷一輪。
	for attempt := 0; ; attempt++ {
		if existing.JobID == "" || existing.Parser != jobParserAI {
			return s.reject(slog.LevelInfo, http.StatusConflict, requestConflictOtherJobMessage, existing.JobID, submitReasonKeyBoundToOtherJob)
		}
		existingURL, err := NormalizeBlogURL(existing.BlogURL)
		if err != nil || existingURL != requestedURL {
			return s.reject(slog.LevelInfo, http.StatusConflict, requestConflictOtherArticleMessage, existing.JobID, submitReasonKeyUsedForOtherArticle)
		}
		if hasAcceptance(existing) {
			return acceptedResponse(existing.JobID)
		}
		if existing.Status == jobStatusFailed {
			return failedJobResponse(existing)
		}
		if existing.Status != jobStatusProcessing {
			return s.busy(existing.JobID, submitReasonReplayNotDispatchable)
		}
		now := s.clock.Now().UTC().Unix()
		if existing.ExpiresAt > now {
			return s.dispatchJob(ctx, existing, etag, invokedARN)
		}

		// 走到這裡的任務一定是「處理中、已逾期、沒有派送確認也沒有認領」：沒有人會再處理它，收斂為逾時失敗。
		if attempt >= maxConditionalWrites {
			return s.busy(existing.JobID, submitReasonExpireContention)
		}
		candidate := expiredJob(existing, now)
		updateErr := s.store.UpdateIfMatch(ctx, candidate, etag)
		if updateErr == nil {
			s.logRejected(slog.LevelInfo, http.StatusInternalServerError, existing.JobID, submitReasonExpiredOnReplay)
			return failedJobResponse(candidate)
		}
		if !isJobStateConflict(updateErr) {
			return s.busy(existing.JobID, submitReasonExpireSaveFailed, errorDetailAttrs(updateErr)...)
		}
		current, currentETag, readErr := s.store.Get(ctx, existing.JobID)
		if readErr != nil {
			return s.busy(existing.JobID, submitReasonStoreReadFailed, errorDetailAttrs(readErr)...)
		}
		existing, etag = current, currentETag
	}
}

// dispatchJob 派送背景任務，並把結果分成三類處理（新任務與重送共用）：
//   - 已確認：條件寫入確認時間，回 202。
//   - 結果不明（逾時、沒有回應、限流、函式更新中、服務端錯誤，以及任何無法分類的錯誤）：
//     任務維持處理中，回可重試的 503。
//   - 確定拒絕（權限不足、函式不存在、請求無效）：條件寫入 failed，回 500。
func (s *Submitter) dispatchJob(ctx context.Context, job Job, etag, invokedARN string) events.APIGatewayV2HTTPResponse {
	err := s.dispatcher.Dispatch(ctx, invokedARN, WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: job.JobID})
	dispatchReturnedAt := s.clock.Now().UTC().Unix()
	if err == nil {
		return s.confirmDispatch(ctx, job, etag, dispatchReturnedAt)
	}
	// 取出底層的原始錯誤，紀錄只記它的分類；沒有 DispatchFailure 包裝的錯誤視為結果不明。
	cause := err
	rejected := false
	var failure *DispatchFailure
	if errors.As(err, &failure) && failure != nil {
		rejected = failure.Kind == DispatchRejected
		if failure.Cause != nil {
			cause = failure.Cause
		}
	}
	if rejected {
		s.logDispatchFailure(slog.LevelError, job.JobID, dispatchKindRejected, cause)
		return s.persistDispatchFailure(ctx, job, etag, dispatchReturnedAt)
	}
	s.logDispatchFailure(slog.LevelWarn, job.JobID, dispatchKindOutcomeUnknown, cause)
	return serviceBusyResponse()
}

// confirmDispatch 在派送已確認後，以 ETag 條件寫入 dispatch_confirmed_at。
// 遇到競爭時重讀任務：已被確認或認領就直接回 202；任務已不是處理中 (例如已逾期或已失敗) 則回 503，請呼叫端重試。
// 最多嘗試 maxConditionalWrites 次。
func (s *Submitter) confirmDispatch(ctx context.Context, job Job, etag string, now int64) events.APIGatewayV2HTTPResponse {
	confirmedAt := now
	for attempt := 0; attempt < maxConditionalWrites; attempt++ {
		if hasAcceptance(job) {
			return acceptedResponse(job.JobID)
		}
		if job.Status != jobStatusProcessing {
			return s.busy(job.JobID, submitReasonConfirmStateChanged)
		}
		candidate := job
		candidate.DispatchConfirmedAt = &confirmedAt
		candidate.UpdatedAt = &confirmedAt
		err := s.store.UpdateIfMatch(ctx, candidate, etag)
		if err == nil {
			return acceptedResponse(job.JobID)
		}
		current, currentETag, readErr := s.store.Get(ctx, job.JobID)
		if readErr != nil {
			return s.busy(job.JobID, submitReasonStoreReadFailed, errorDetailAttrs(readErr)...)
		}
		if hasAcceptance(current) {
			return acceptedResponse(current.JobID)
		}
		if current.Status != jobStatusProcessing {
			return s.busy(job.JobID, submitReasonConfirmStateChanged)
		}
		if !errors.Is(err, ErrPrecondition) && !errors.Is(err, ErrWriteConflict) {
			return s.busy(job.JobID, submitReasonConfirmSaveFailed, errorDetailAttrs(err)...)
		}
		job, etag = current, currentETag
	}
	// 反覆競爭而來不及保存確認時間：任務仍是處理中，重送時會再次派送，worker 只會認領一次。
	return s.busy(job.JobID, submitReasonConfirmContention)
}

// persistDispatchFailure 在派送被確定拒絕時，以 ETag 條件寫入 failed 與固定的說明文字，並回 500。
// 競爭時若發現任務已被確認或認領，以那個結果為準回 202；已經是 failed 則回既有的錯誤說明。
// 最多嘗試 maxConditionalWrites 次。
func (s *Submitter) persistDispatchFailure(ctx context.Context, job Job, etag string, now int64) events.APIGatewayV2HTTPResponse {
	updatedAt := now
	for attempt := 0; attempt < maxConditionalWrites; attempt++ {
		if hasAcceptance(job) {
			return acceptedResponse(job.JobID)
		}
		candidate := job
		candidate.Status = jobStatusFailed
		candidate.UpdatedAt = &updatedAt
		candidate.Result = &JobResult{
			TotalImages:         0,
			SuccessfulDownloads: 0,
			FailureDownloads:    0,
			ImageURLs:           []string{},
			Errors:              []string{dispatchRejectedMessage},
			ElapsedTime:         0,
		}
		err := s.store.UpdateIfMatch(ctx, candidate, etag)
		if err == nil {
			return failedJobResponse(candidate)
		}
		current, currentETag, readErr := s.store.Get(ctx, job.JobID)
		if readErr != nil {
			return s.busy(job.JobID, submitReasonStoreReadFailed, errorDetailAttrs(readErr)...)
		}
		if hasAcceptance(current) {
			return acceptedResponse(current.JobID)
		}
		if current.Status == jobStatusFailed {
			return failedJobResponse(current)
		}
		if current.Status != jobStatusProcessing || (!errors.Is(err, ErrPrecondition) && !errors.Is(err, ErrWriteConflict)) {
			return s.busy(job.JobID, submitReasonRejectionSaveFailed, errorDetailAttrs(err)...)
		}
		job, etag = current, currentETag
	}
	return s.busy(job.JobID, submitReasonRejectionContention)
}

// serviceBusyResponse 是「暫時無法處理，請稍後再試」的 503 回應，不寫紀錄 (呼叫端已另外記錄原因)。
// 派送結果不明時用它回應：任務維持處理中，不寫入任何狀態。
// 503 是 Web 會自動重試的狀態；同一把 Idempotency-Key 再次送達時，會重新派送同一個任務。
func serviceBusyResponse() events.APIGatewayV2HTTPResponse {
	return errorResponse(http.StatusServiceUnavailable, serviceBusyMessage)
}

// failedJobResponse 回報已失敗的任務：HTTP 500 加上已保存的錯誤說明。
// 用 500 是因為 Web 會自動重試 502、503、504，但不會重試 500，並會直接顯示 500 回應中的 error。
func failedJobResponse(job Job) events.APIGatewayV2HTTPResponse {
	return errorResponse(http.StatusInternalServerError, failedJobMessage(job))
}

// failedJobMessage 取任務結果中第一則可顯示的錯誤說明；沒有時使用通用說明。
func failedJobMessage(job Job) string {
	if job.Result != nil {
		for _, message := range job.Result.Errors {
			if strings.TrimSpace(message) != "" {
				return message
			}
		}
	}
	return failedJobFallbackMessage
}

// hasAcceptance 判斷任務是否已被受理：已確認派送 (dispatch_confirmed_at) 或 worker 已認領 (worker_claimed_at)，兩者有一個就算。
// 已受理的任務重送時直接回 202，不會再派送。
func hasAcceptance(job Job) bool {
	return job.DispatchConfirmedAt != nil || job.WorkerClaimedAt != nil
}

// acceptedResponse 回 202 與任務 ID，狀態固定是 processing。
func acceptedResponse(jobID string) events.APIGatewayV2HTTPResponse {
	return jsonResponse(http.StatusAccepted, apiResponse{JobID: jobID, Status: jobStatusProcessing})
}

// errorResponse 組出只帶錯誤說明的 JSON 回應。
func errorResponse(status int, message string) events.APIGatewayV2HTTPResponse {
	return jsonResponse(status, apiResponse{Error: message})
}

// jsonResponse 把回應本文編成 UTF-8 的 JSON，並設定 content-type。
func jsonResponse(status int, body apiResponse) events.APIGatewayV2HTTPResponse {
	encoded, _ := json.Marshal(body)
	return events.APIGatewayV2HTTPResponse{
		StatusCode: status,
		Headers: map[string]string{
			"content-type": "application/json; charset=utf-8",
		},
		Body: string(encoded),
	}
}

// invokedFunctionARN 從 Lambda context 取出這次呼叫使用的函式 ARN (含 alias)，背景派送要靠它呼叫同一個版本。
// 取不到時回傳空字串，派送會被判為確定拒絕。
func invokedFunctionARN(ctx context.Context) string {
	lambdaContext, ok := lambdacontext.FromContext(ctx)
	if !ok || lambdaContext == nil {
		return ""
	}
	return lambdaContext.InvokedFunctionArn
}

// normalizeUUID 驗證 UUID (標準寫法、版本 1 到 8、RFC 變體) 並轉成小寫，
// 讓 job_id 的寫法固定，可以直接當 S3 路徑的一部分。
func normalizeUUID(value string) (string, error) {
	value = strings.TrimSpace(value)
	if !canonicalUUIDPattern.MatchString(value) {
		return "", errors.New("UUID 格式錯誤")
	}
	compact := strings.ReplaceAll(value, "-", "")
	decoded, err := hex.DecodeString(compact)
	if err != nil || len(decoded) != 16 {
		return "", errors.New("UUID 格式錯誤")
	}
	version := decoded[6] >> 4
	if version == 0 || version > 8 || decoded[8]>>6 != 2 {
		return "", errors.New("UUID 版本或變體格式錯誤")
	}
	return strings.ToLower(value), nil
}

// NormalizeBlogURL 把各種 Naver 單篇文章網址，正規化成 https://blog.naver.com/{blogId}/{logNo}。
// 只接受 HTTPS、blog.naver.com 或 m.blog.naver.com 主機，不含帳號密碼與連接埠；
// 追蹤參數與片段 (#...) 不參與比對，所以同一篇文章的不同寫法會得到同一個結果。
func NormalizeBlogURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2048 {
		return "", errors.New("文章網址為空或超過允許長度")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("文章網址格式錯誤")
	}
	if !strings.EqualFold(parsed.Scheme, "https") || parsed.Opaque != "" || parsed.Host == "" || parsed.User != nil {
		return "", errors.New("文章網址必須使用 HTTPS")
	}
	if parsed.Port() != "" || strings.Contains(parsed.Host, "%") {
		return "", errors.New("文章網址不得指定連接埠或編碼主機名稱")
	}
	host := strings.ToLower(parsed.Hostname())
	if strings.HasSuffix(host, ".") || (host != "blog.naver.com" && host != "m.blog.naver.com") {
		return "", errors.New("文章網址主機不受支援")
	}
	escapedPath := strings.ToLower(parsed.EscapedPath())
	if strings.Contains(escapedPath, "%2f") || strings.Contains(escapedPath, "%5c") || strings.Contains(parsed.Path, "\\") {
		return "", errors.New("文章網址路徑格式錯誤")
	}

	// 支援四種單篇文章網址，都會經過下方同一套 blogId 與 logNo 字元驗證：
	//   - /{blogId}/{logNo}
	//   - /PostView.naver?blogId=…&logNo=…
	//   - /PostView.nhn?blogId=…&logNo=…
	//   - /{blogId}?logNo=…（其他查詢參數如 Redirect=Log 一律忽略）
	var (
		// blogID 是從網址取出的部落格 ID。
		blogID string
		// postID 是從網址取出的文章編號（網址參數名稱為 logNo）。
		postID string
	)
	if parsed.Path == "/PostView.naver" || parsed.Path == "/PostView.nhn" {
		values, err := url.ParseQuery(parsed.RawQuery)
		if err != nil || len(values["blogId"]) != 1 || len(values["logNo"]) != 1 {
			return "", errors.New("Naver 文章網址缺少文章識別資料")
		}
		blogID, postID = values.Get("blogId"), values.Get("logNo")
	} else {
		path := parsed.Path
		if strings.HasSuffix(path, "/") {
			path = strings.TrimSuffix(path, "/")
		}
		if strings.Contains(path, "//") || !strings.HasPrefix(path, "/") {
			return "", errors.New("文章網址路徑格式錯誤")
		}
		segments := strings.Split(strings.TrimPrefix(path, "/"), "/")
		switch len(segments) {
		case 2:
			blogID, postID = segments[0], segments[1]
		case 1:
			// 只有一段路徑時，必須用 logNo 查詢參數指出文章；
			// 沒有或重複 logNo 就是部落格首頁，不是單篇文章。
			values, err := url.ParseQuery(parsed.RawQuery)
			if err != nil || len(values["logNo"]) != 1 {
				return "", errors.New("網址必須指向單篇 Naver Blog 文章")
			}
			blogID, postID = segments[0], values.Get("logNo")
		default:
			return "", errors.New("網址必須指向單篇 Naver Blog 文章")
		}
	}
	if !blogIDPattern.MatchString(blogID) || !postIDPattern.MatchString(postID) || strings.Trim(postID, "0") == "" {
		return "", errors.New("Naver 文章識別資料格式錯誤")
	}
	return "https://blog.naver.com/" + url.PathEscape(blogID) + "/" + postID, nil
}
