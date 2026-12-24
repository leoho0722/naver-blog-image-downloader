package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	lambdaapi "github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/aws/smithy-go"
)

// 提交入口與背景事件共用的基本常數：受理的路徑、事件類型標記、請求大小上限與重試次數。
const (
	// workerTypeAgentPhoto 是背景事件的類型標記，worker 靠它認得這是 AI 照片任務。
	workerTypeAgentPhoto = "agent_photo"
)

// 提交入口寫進結構化紀錄用的事件名稱。欄位 event 讓 CloudWatch Logs Insights 可以直接篩選紀錄種類。
const (
	// logEventDispatchFailure 是背景任務派送失敗時那一筆紀錄的事件名稱；欄位 failure_kind 區分確定拒絕與結果不明。
	logEventDispatchFailure = "dispatch_failure"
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
	// DispatchFailureKindRejected 代表 Lambda 確定拒絕了這次呼叫 (權限不足、函式不存在、請求無效等)，重試也不會成功：
	// 第一次提交時任務會被標為失敗，重送時任務維持處理中 (先前的派送可能已經送達)。
	DispatchFailureKindRejected DispatchFailureKind = iota + 1
	// DispatchFailureKindOutcomeUnknown 代表無法確定事件有沒有送達 (逾時、限流、服務端錯誤等)，任務維持處理中，等同一把 Idempotency-Key 重送時再派送。
	DispatchFailureKindOutcomeUnknown
)

// DispatchFailure 用型別區分明確拒絕與呼叫結果不明。
type DispatchFailure struct {
	// Kind 是派送失敗的種類：DispatchFailureKindRejected 是確定被拒絕，DispatchFailureKindOutcomeUnknown 是結果不明。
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
	if e.Kind == DispatchFailureKindRejected {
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
// 事件裡不放文章網址，worker 一律向任務服務認領任務並取得任務資料，避免事件內容與任務不一致。
type WorkerEvent struct {
	// WorkerType 標明事件種類，固定是 workerTypeAgentPhoto ("agent_photo")；Lambda 靠 _worker_type 欄位認出這是背景事件。
	WorkerType string `json:"_worker_type"`
	// JobID 指出要處理哪個任務，是小寫 UUID；worker 以它向任務服務認領任務。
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
		return &DispatchFailure{Kind: DispatchFailureKindRejected, Cause: errors.New("Lambda 用戶端未設定")}
	}
	if strings.TrimSpace(invokedFunctionARN) == "" {
		return &DispatchFailure{Kind: DispatchFailureKindRejected, Cause: errors.New("Lambda invoked ARN 不存在")}
	}
	if event.WorkerType != workerTypeAgentPhoto {
		return &DispatchFailure{Kind: DispatchFailureKindRejected, Cause: errors.New("背景事件類型錯誤")}
	}
	payload, err := json.Marshal(event)
	if err != nil {
		return &DispatchFailure{Kind: DispatchFailureKindRejected, Cause: fmt.Errorf("編碼背景事件失敗：%w", err)}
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
			return &DispatchFailure{Kind: DispatchFailureKindRejected, Cause: err}
		}
		return &DispatchFailure{Kind: DispatchFailureKindOutcomeUnknown, Cause: err}
	}
	if output == nil {
		return &DispatchFailure{Kind: DispatchFailureKindOutcomeUnknown, Cause: errors.New("Lambda 沒有回傳派送結果")}
	}
	if output.StatusCode != http.StatusAccepted {
		kind := DispatchFailureKindOutcomeUnknown
		if isDefiniteRejectionStatus(int(output.StatusCode)) {
			kind = DispatchFailureKindRejected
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
