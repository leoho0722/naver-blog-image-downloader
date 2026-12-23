package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	lambdaapi "github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/aws/smithy-go"
)

// 任務服務客戶端的基本設定。
const (
	// jobServiceFunctionEnvironmentName 是放任務服務 Lambda 函式 ARN 的環境變數名稱，值由 AI 解析器模板從任務服務的匯出值提供。
	jobServiceFunctionEnvironmentName = "JOB_SERVICE_FUNCTION_NAME"
	// jobServiceCallTimeout 是呼叫任務服務時，每次呼叫最多等待的時間，同步與非同步呼叫共用：
	// 同步呼叫要等任務服務執行完，它自己的執行上限是 10 秒，再留 5 秒給冷啟動，和 Python 的 jobs/client.py 相同；
	// 非同步呼叫只要把事件送進佇列，用同一個上限，連線卡住時才不會一路等到 Lambda 逾時 (worker 只在期限前保留 20 秒寫回結果)。
	// 實際的等待時間取這個值與呼叫端 context 剩餘時間中較短的那一個；非同步呼叫包含 SDK 預設重試的所有嘗試在內，整個呼叫用同一個上限。
	jobServiceCallTimeout = 15 * time.Second
	// logEventJobServiceCall 是每次呼叫任務服務結束時，那一筆紀錄的事件名稱。
	logEventJobServiceCall = "job_service_call"
	// maxErrorCodeLength 是寫進紀錄的 AWS 錯誤代碼長度上限，超過就不記錄，避免把非預期的長文字寫進紀錄。
	maxErrorCodeLength = 64
	// maxAsyncRequestBytes 是非同步呼叫 (complete 與 fail) 請求內容大小的上限 (256 KiB，單位是位元組)，以實際送出的 JSON 計算，
	// 剛好等於上限仍會送出，多一個位元組就不送。取 256 KiB 而不是 AWS 文件新列的較大上限，不依賴較新的上限。
	maxAsyncRequestBytes = 256 << 10
)

// 任務文件的解析器標記與三種狀態字串，沿用 Python 的既有寫法。
const (
	// jobParserAI 是 AI 任務在 parser 欄位的標記，Python 靠它分辨任務來源。
	jobParserAI = "ai"
	// jobStatusProcessing 是任務的「處理中」狀態，代表任務已受理，但還沒有最後結果。
	jobStatusProcessing = "processing"
	// jobStatusCompleted 是任務的「已完成」狀態，代表解析成功，照片清單已保存在結果裡。
	jobStatusCompleted = "completed"
	// jobStatusFailed 是任務的「已失敗」狀態，代表解析失敗、第一次提交的派送被確定拒絕，或任務逾期，原因寫在結果的錯誤說明裡。
	jobStatusFailed = "failed"
)

// JobResult 使用 Python DownloadResult 的既有 JSON 欄位，是任務結束時保存的解析結果。
type JobResult struct {
	// TotalImages 是文章正文裡的照片總數。
	TotalImages int `json:"total_images"`
	// SuccessfulDownloads 是成功擷取的照片數量。
	SuccessfulDownloads int `json:"successful_downloads"`
	// FailureDownloads 是失敗的照片數量，例如無法驗證而被略過的照片。
	FailureDownloads int `json:"failure_downloads"`
	// ImageURLs 是成功擷取的照片網址，依正文中出現的順序排列；沒有照片時固定是空清單，不會是 nil。
	ImageURLs []string `json:"image_urls"`
	// Errors 是給使用者看的白話錯誤說明 (例如被略過的照片、解析失敗、逾時)；沒有錯誤時固定是空清單，不會是 nil。
	Errors []string `json:"errors"`
	// FailureCategory 是失敗的種類，只有文章不存在時才有值 (failureCategoryArticleNotFound)，查詢路由依它回 HTTP 404；空值時 JSON 省略這個欄位。
	FailureCategory string `json:"failure_category,omitempty"`
	// ElapsedTime 是這次解析花費的時間，單位是秒。
	ElapsedTime float64 `json:"elapsed_time"`
}

// normalizeJobResult 確保結果裡的照片清單與錯誤清單不是 nil，寫成 JSON 時固定是 [] 而不是 null，
// Python 與 Web 讀取時才不必特別處理。
func normalizeJobResult(result JobResult) JobResult {
	if result.ImageURLs == nil {
		result.ImageURLs = []string{}
	}
	if result.Errors == nil {
		result.Errors = []string{}
	}
	return result
}

// Job 是 Go 與 Python 共用的任務文件，Go 從任務服務的回應取得，形狀由 contracts/job 固定。
type Job struct {
	// JobID 是任務 ID，直接使用提交時的 Idempotency-Key (小寫 UUID)。
	JobID string `json:"job_id"`
	// Status 是任務狀態，只會是 processing (處理中)、completed (已完成) 或 failed (已失敗)。
	Status string `json:"status"`
	// BlogURL 是正規化後的文章網址，格式是 https://blog.naver.com/{blogId}/{logNo}。
	BlogURL string `json:"blog_url"`
	// Result 是解析結果；nil (寫成 JSON 是 null) 代表還沒有結果，也就是任務仍在處理中。
	Result *JobResult `json:"result"`
	// CreatedAt 是任務建立時間，單位是 UTC Unix 秒。
	CreatedAt int64 `json:"created_at"`
	// UpdatedAt 是任務最後一次更新的時間，單位是 UTC Unix 秒；nil 代表任務建立後還沒有更新過，此時 JSON 會省略這個欄位。
	UpdatedAt *int64 `json:"updated_at,omitempty"`
	// Parser 是解析器標記，AI 任務固定是 jobParserAI ("ai")，Python 靠它分辨任務來源。
	Parser string `json:"parser"`
	// ExpiresAt 是任務期限，單位是 UTC Unix 秒；超過這個時間仍在處理中的任務會被改為 failed。
	ExpiresAt int64 `json:"expires_at"`
	// DispatchConfirmedAt 是背景派送被確認的時間，單位是 UTC Unix 秒；nil 代表尚未確認派送。
	DispatchConfirmedAt *int64 `json:"dispatch_confirmed_at"`
	// WorkerClaimedAt 是 worker 認領任務的時間，單位是 UTC Unix 秒；nil 代表還沒有 worker 認領，尚未開始解析。
	WorkerClaimedAt *int64 `json:"worker_claimed_at"`
}

// validJobStatus 判斷狀態字串是否為已知的三種狀態之一。
func validJobStatus(status string) bool {
	switch status {
	case jobStatusProcessing, jobStatusCompleted, jobStatusFailed:
		return true
	default:
		return false
	}
}

// JobServiceOperation 是任務服務的操作名稱，這裡只列出 Go 會呼叫的六個；沒有宣告的操作不會被送出，也不會被接受。
type JobServiceOperation string

// Go 會呼叫的六個任務服務操作，值與任務服務請求裡的 op 欄位相同。
const (
	// JobServiceOperationCreate 是建立提交的任務；任務已存在時依重送規則回傳下一步。同步呼叫。
	JobServiceOperationCreate JobServiceOperation = "create"
	// JobServiceOperationConfirmDispatch 是記錄背景事件已確認派送。同步呼叫。
	JobServiceOperationConfirmDispatch JobServiceOperation = "confirm_dispatch"
	// JobServiceOperationRejectDispatch 是記錄背景事件被確定拒絕，讓任務改為失敗。同步呼叫。
	JobServiceOperationRejectDispatch JobServiceOperation = "reject_dispatch"
	// JobServiceOperationClaim 是 worker 認領任務，每個任務只能認領一次。同步呼叫。
	JobServiceOperationClaim JobServiceOperation = "claim"
	// JobServiceOperationComplete 是 worker 寫回解析成功的結果。非同步呼叫，呼叫端看不到任務服務的回應。
	JobServiceOperationComplete JobServiceOperation = "complete"
	// JobServiceOperationFail 是 worker 寫回失敗的結果，或回報解析期限已到。非同步呼叫，呼叫端看不到任務服務的回應。
	JobServiceOperationFail JobServiceOperation = "fail"
)

// JobServiceErrorCode 是任務服務回報的規則錯誤代號。只列出這六個操作會回的代號；
// 回應裡出現沒列在這裡的代號 (包含只有 get_packageable 才會回的 not_ready)，客戶端一律當成呼叫失敗，不猜測它的意思。
type JobServiceErrorCode string

// 這六個操作會回的規則錯誤代號，值與任務服務回應裡 error.code 相同。
const (
	// JobServiceErrorCodeNotFound 代表任務不存在。
	JobServiceErrorCodeNotFound JobServiceErrorCode = "not_found"
	// JobServiceErrorCodeMalformed 代表保存的任務資料格式錯誤，任務服務無法判斷是否逾期。
	JobServiceErrorCodeMalformed JobServiceErrorCode = "malformed"
	// JobServiceErrorCodeUnavailable 代表任務服務的條件寫入連續被別人搶先，稍後重送同一個請求有機會成功；是唯一可以重試的代號。
	JobServiceErrorCodeUnavailable JobServiceErrorCode = "unavailable"
	// JobServiceErrorCodeBadRequest 代表任務服務無法辨識這個請求 (欄位缺少或格式不對)，是客戶端與任務服務之間的內部錯誤。
	JobServiceErrorCodeBadRequest JobServiceErrorCode = "bad_request"
	// JobServiceErrorCodeConflict 代表請求與已保存的任務不符，不符的欄位在錯誤的 Field。
	JobServiceErrorCodeConflict JobServiceErrorCode = "conflict"
	// JobServiceErrorCodeNotProcessing 代表任務已經結束 (已完成或已失敗)，已保存的狀態在錯誤的 Status。
	JobServiceErrorCodeNotProcessing JobServiceErrorCode = "not_processing"
	// JobServiceErrorCodeAlreadyClaimed 代表任務已被其他認領代號認領。
	JobServiceErrorCodeAlreadyClaimed JobServiceErrorCode = "already_claimed"
	// JobServiceErrorCodeClaimMismatch 代表寫回結果的認領代號不是認領這個任務的那一個。
	JobServiceErrorCodeClaimMismatch JobServiceErrorCode = "claim_mismatch"
	// JobServiceErrorCodeExpired 代表任務已逾期，任務服務已把它改成逾時失敗。
	JobServiceErrorCodeExpired JobServiceErrorCode = "expired"
)

// JobSubmissionNext 是任務服務告訴提交入口「下一步要做什麼」的值，create、confirm_dispatch、reject_dispatch 的成功回應都會帶。
// 回應裡出現沒列在這裡的值，客戶端一律當成呼叫失敗。
type JobSubmissionNext string

// 下一步的三種值，與任務服務回應裡的 next 欄位相同。
const (
	// JobSubmissionNextDispatch 代表要派送背景事件，只有 create 會回。
	JobSubmissionNextDispatch JobSubmissionNext = "dispatch"
	// JobSubmissionNextAccepted 代表任務已受理，回 202，不必派送。
	JobSubmissionNextAccepted JobSubmissionNext = "accepted"
	// JobSubmissionNextFailed 代表任務已失敗，回 500 與任務裡保存的錯誤說明。
	JobSubmissionNextFailed JobSubmissionNext = "failed"
)

// ConflictField 是 conflict 規則錯誤指出「請求和已保存的任務哪個欄位不符」的值。
// 提交入口依它選擇 409 的說明文字；任務服務之後多回了這裡沒有列出的值時，客戶端原樣保留，提交入口改用通用的 409 說明。
type ConflictField string

// conflict 錯誤會指出的兩個欄位，與任務服務回應裡 error.field 相同。
const (
	// ConflictFieldParser 代表請求的解析器種類和已保存的任務不同。
	ConflictFieldParser ConflictField = "parser"
	// ConflictFieldBlogURL 代表請求的文章網址和已保存的任務不同。
	ConflictFieldBlogURL ConflictField = "blog_url"
)

// CallFailureKind 是呼叫任務服務本身失敗的分類，用來寫進紀錄的 outcome 欄位，也讓呼叫端判斷要不要重試。
// 分類名稱不會和規則錯誤代號重複，所以紀錄的 outcome 只看字串就分得出是哪一種。
type CallFailureKind string

// 呼叫失敗的分類，每一種都代表「沒有拿到任務服務可以採信的回答」。
const (
	// CallFailureKindThrottled 代表 Lambda 節流了這次呼叫 (HTTP 429)，任務服務沒有執行這個請求。
	CallFailureKindThrottled CallFailureKind = "throttled"
	// CallFailureKindFunctionError 代表任務服務執行失敗 (回應帶 FunctionError，例如函式例外或執行逾時)。
	CallFailureKindFunctionError CallFailureKind = "function_error"
	// CallFailureKindTimeout 代表等不到回應：呼叫端的 context 到期，或網路逾時。任務服務可能已經執行，也可能沒有。
	CallFailureKindTimeout CallFailureKind = "timeout"
	// CallFailureKindCanceled 代表呼叫端的 context 被取消，呼叫沒有完成。任務服務可能已經執行，也可能沒有。
	CallFailureKindCanceled CallFailureKind = "canceled"
	// CallFailureKindConnection 代表沒有收到 Lambda 服務的任何回應，例如連線被拒絕或中斷。任務服務可能已經執行，也可能沒有。
	CallFailureKindConnection CallFailureKind = "connection_error"
	// CallFailureKindInvokeError 代表 Lambda 服務回了其他錯誤，例如沒有呼叫權限、函式不存在或服務暫時錯誤。
	CallFailureKindInvokeError CallFailureKind = "invoke_error"
	// CallFailureKindNotJSONObject 代表任務服務的回應內容不是 JSON 物件 (空白、陣列、字串、null 或不是合法的 JSON)。
	CallFailureKindNotJSONObject CallFailureKind = "not_json_object"
	// CallFailureKindMalformedResponse 代表回應是 JSON 物件，但形狀不是約定的樣子，例如缺少必要欄位、欄位型別不對、
	// next 不認得，或非同步呼叫的狀態碼不是 202。客戶端不猜測，一律當成失敗。
	CallFailureKindMalformedResponse CallFailureKind = "malformed_response"
	// CallFailureKindUnknownErrorCode 代表任務服務回的錯誤代號不在 JobServiceErrorCode 列出的範圍內。
	CallFailureKindUnknownErrorCode CallFailureKind = "unknown_error_code"
	// CallFailureKindRequestNotBuilt 代表客戶端自己組不出請求 (例如結果裡有無法編成 JSON 的數字，或失敗內容沒有指定)，
	// 所以完全沒有呼叫任務服務。
	CallFailureKindRequestNotBuilt CallFailureKind = "request_not_built"
	// CallFailureKindRequestTooLarge 代表非同步呼叫的請求內容超過 maxAsyncRequestBytes (256 KiB)，客戶端不送出它，
	// 所以完全沒有呼叫任務服務；呼叫端 (worker) 看到它要改送內容較小的 fail。
	CallFailureKindRequestTooLarge CallFailureKind = "request_too_large"
)

// 紀錄 outcome 欄位在呼叫成功時的兩個值，以及客戶端無法分類時的一個值；規則錯誤與呼叫失敗則記錄錯誤代號或分類名稱。
const (
	// jobServiceOutcomeOK 代表同步呼叫成功，並且回應形狀正確。
	jobServiceOutcomeOK = "ok"
	// jobServiceOutcomeQueued 代表非同步呼叫已排進佇列；任務服務有沒有寫入，要看任務服務日誌的 job_result_ignored 與 job_result_failed。
	jobServiceOutcomeQueued = "queued"
	// jobServiceOutcomeUnclassified 代表呼叫回了這個檔案沒有預期的錯誤型別。客戶端自己不會產生這種錯誤，出現就代表程式有誤。
	jobServiceOutcomeUnclassified = "unclassified"
)

// 建立任務服務客戶端時可能回傳的錯誤，呼叫端用 errors.Is 判斷是哪一種。
var (
	// ErrJobServiceFunctionRequired 代表沒有提供任務服務函式名稱 (環境變數 JOB_SERVICE_FUNCTION_NAME 沒設定，或只有空白)。
	ErrJobServiceFunctionRequired = errors.New("必須設定 JOB_SERVICE_FUNCTION_NAME")
	// ErrJobServiceLambdaClientRequired 代表建立任務服務客戶端時沒有提供 Lambda 用戶端。
	ErrJobServiceLambdaClientRequired = errors.New("必須提供 Lambda 用戶端")
)

// JobServiceRuleError 是任務服務依規則回的錯誤 (ok 為 false 的回應)，例如任務不存在、已被認領或已逾期。
// 它代表任務服務已經確實處理過這個請求並給了答案；呼叫端用 errors.As 取出後，依 Code 決定下一步。
type JobServiceRuleError struct {
	// Operation 是發生錯誤的操作。
	Operation JobServiceOperation
	// Code 是規則錯誤代號。
	Code JobServiceErrorCode
	// Message 是任務服務附的固定說明，只供除錯與測試比對；Error 方法不會把它放進錯誤文字。
	Message string
	// Retryable 是任務服務標示「稍後重送同一個請求有沒有機會成功」，目前只有 unavailable 是 true。
	Retryable bool
	// Field 是 conflict 錯誤指出不符的欄位，可能是 ConflictField 沒有列出的值；其他代號是空字串。
	Field ConflictField
	// Status 是 not_processing 錯誤帶回的已保存任務狀態；任務服務回 null (保存的狀態不是字串) 時為 nil，其他代號也是 nil。
	Status *string
}

// Error 回傳白話的錯誤說明：只含操作與錯誤代號，不含任務服務回應裡的其他內容。
func (e *JobServiceRuleError) Error() string {
	if e == nil {
		return "任務服務回報規則錯誤"
	}
	return fmt.Sprintf("任務服務回報規則錯誤：操作 %s，代號 %s", e.Operation, e.Code)
}

// JobServiceCallFailure 是呼叫任務服務本身失敗：沒有拿到可以採信的回答，所以不知道任務服務有沒有處理這個請求。
// 錯誤文字只有操作與分類，不含回應內容、函式 ARN 或帳號 ID，也不保留底層錯誤 (SDK 的錯誤文字可能含 ARN)。
type JobServiceCallFailure struct {
	// Operation 是失敗的操作。
	Operation JobServiceOperation
	// Kind 是失敗的分類。
	Kind CallFailureKind
	// ErrorCode 是 Lambda 服務回的 AWS 錯誤代碼 (例如 AccessDeniedException)，只有失敗來自 AWS 的錯誤時才有，其他情況是空字串。
	// 只保留通過字元檢查的代碼，不放錯誤說明。
	ErrorCode string
	// HTTPStatus 是 Lambda 服務回的 HTTP 狀態碼，只有失敗帶有狀態碼時才有，其他情況是 0。
	HTTPStatus int
}

// Error 回傳白話的失敗說明：只含操作與分類，不含底層錯誤的文字。
func (e *JobServiceCallFailure) Error() string {
	if e == nil {
		return "任務服務呼叫失敗"
	}
	return fmt.Sprintf("任務服務呼叫失敗：操作 %s，分類 %s", e.Operation, e.Kind)
}

// CreateResult 是 create 成功的結果。
type CreateResult struct {
	// Created 代表這次呼叫是不是新建了任務；任務原本就存在 (重送) 時為 false。
	Created bool
	// Next 是下一步：派送、已受理或已失敗。
	Next JobSubmissionNext
	// Job 是操作之後保存的任務文件。
	Job Job
}

// DispatchResult 是 confirm_dispatch 與 reject_dispatch 成功的結果。
type DispatchResult struct {
	// Next 是下一步，只會是已受理或已失敗，不會要求再派送。
	Next JobSubmissionNext
	// Job 是操作之後保存的任務文件。
	Job Job
}

// JobFailure 是 worker 要寫回的失敗內容，必須剛好是下面兩種之一，用 FailureWithResult 或 FailureTimedOut 建立：
// 帶著失敗說明的結果，或「解析期限已到」(由任務服務寫入逾時結果)。零值不是有效的內容，Fail 會拒絕送出。
type JobFailure struct {
	// result 是要寫入的失敗結果；nil 代表這是「解析期限已到」。
	result *JobResult
	// timedOut 代表 worker 的解析期限已到，要由任務服務寫入逾時結果。
	timedOut bool
}

// FailureWithResult 建立帶著失敗說明的失敗內容，說明放在 result 的 Errors。
func FailureWithResult(result JobResult) JobFailure {
	return JobFailure{result: &result}
}

// FailureTimedOut 建立「解析期限已到」的失敗內容，逾時結果由任務服務寫入，Go 不保留逾時說明的副本。
func FailureTimedOut() JobFailure {
	return JobFailure{timedOut: true}
}

// JobServiceClient 是提交入口與背景 worker 存取任務的唯一介面，抽成介面讓測試可以換成任務服務的替身。
// 每個方法失敗時只會回兩種錯誤：*JobServiceRuleError (任務服務依規則回的錯誤) 與 *JobServiceCallFailure (呼叫本身失敗)。
type JobServiceClient interface {
	// Create 建立提交的任務 (parser 固定是 ai)，任務已存在時依重送規則回傳下一步。同步呼叫。
	Create(ctx context.Context, jobID, blogURL string) (CreateResult, error)
	// ConfirmDispatch 記錄背景事件已確認派送。同步呼叫。
	ConfirmDispatch(ctx context.Context, jobID string) (DispatchResult, error)
	// RejectDispatch 記錄背景事件被確定拒絕，任務改為失敗。同步呼叫。
	RejectDispatch(ctx context.Context, jobID string) (DispatchResult, error)
	// Claim 以認領代號與 Lambda request id 認領任務 (parser 固定是 ai)，成功時回傳認領之後保存的任務。同步呼叫。
	Claim(ctx context.Context, jobID, claimToken, requestID string) (Job, error)
	// Complete 寫回解析成功的結果。非同步呼叫，只確認事件已排進佇列，看不到任務服務有沒有寫入。
	// 請求內容 (實際送出的 JSON) 超過 maxAsyncRequestBytes 時不送出，回傳分類為 request_too_large 的呼叫失敗。
	Complete(ctx context.Context, jobID, claimToken string, result JobResult) error
	// Fail 寫回失敗的結果或逾時。非同步呼叫，只確認事件已排進佇列，看不到任務服務有沒有寫入。
	Fail(ctx context.Context, jobID, claimToken string, failure JobFailure) error
}

// 編譯期檢查：LambdaJobServiceClient 必須實作 JobServiceClient 的每個方法。
var _ JobServiceClient = (*LambdaJobServiceClient)(nil)

// LambdaJobServiceClient 以 Lambda Invoke 呼叫任務服務函式：create、confirm_dispatch、reject_dispatch、claim 以同步呼叫，
// 停用 SDK 重試；complete、fail 以非同步呼叫，沿用 SDK 預設的重試。兩種呼叫每次都最多等 15 秒 (非同步包含 SDK 重試在內)，
// 呼叫端 context 剩餘時間更短時以它為準。
type LambdaJobServiceClient struct {
	// client 是呼叫 Lambda Invoke 的用戶端，抽成介面讓測試可以換成替身。
	client lambdaInvokeAPI
	// functionName 是任務服務函式的名稱或 ARN，已去除前後空白且不是空字串。
	functionName string
	// logger 是輸出 job_service_call 紀錄的 logger；預設以 JSON 格式寫到標準輸出。
	logger *slog.Logger
}

// JobServiceClientOption 調整 LambdaJobServiceClient 的選用設定。
type JobServiceClientOption func(*LambdaJobServiceClient)

// WithJobServiceLogger 指定紀錄輸出的 logger。測試用它擷取紀錄，不必修改全域 logger。
func WithJobServiceLogger(logger *slog.Logger) JobServiceClientOption {
	return func(c *LambdaJobServiceClient) {
		if logger != nil {
			c.logger = logger
		}
	}
}

// NewLambdaJobServiceClient 建立任務服務客戶端。函式名稱只有空白或 Lambda 用戶端是 nil (含帶型別的 nil) 時回傳錯誤，
// 呼叫端 (main.go) 依此比照缺少環境變數的處理，不會等到真的呼叫才當機。
func NewLambdaJobServiceClient(client lambdaInvokeAPI, functionName string, options ...JobServiceClientOption) (*LambdaJobServiceClient, error) {
	functionName = strings.TrimSpace(functionName)
	if functionName == "" {
		return nil, ErrJobServiceFunctionRequired
	}
	if isNilDependency(client) {
		return nil, ErrJobServiceLambdaClientRequired
	}
	jobClient := &LambdaJobServiceClient{client: client, functionName: functionName, logger: newJSONLogger(os.Stdout)}
	for _, apply := range options {
		apply(jobClient)
	}
	return jobClient, nil
}

// jobServiceCreateRequest 是 create 的請求內容。
type jobServiceCreateRequest struct {
	// Operation 是操作名稱，固定是 create。
	Operation JobServiceOperation `json:"op"`
	// JobID 是任務 ID，也就是提交的 Idempotency-Key。
	JobID string `json:"job_id"`
	// BlogURL 是正規化後的文章網址。
	BlogURL string `json:"blog_url"`
	// Parser 是解析器種類，固定是 ai。
	Parser string `json:"parser"`
}

// jobServiceDispatchRequest 是 confirm_dispatch 與 reject_dispatch 的請求內容。
type jobServiceDispatchRequest struct {
	// Operation 是操作名稱，confirm_dispatch 或 reject_dispatch。
	Operation JobServiceOperation `json:"op"`
	// JobID 是任務 ID。
	JobID string `json:"job_id"`
}

// jobServiceClaimRequest 是 claim 的請求內容。
type jobServiceClaimRequest struct {
	// Operation 是操作名稱，固定是 claim。
	Operation JobServiceOperation `json:"op"`
	// JobID 是任務 ID。
	JobID string `json:"job_id"`
	// ClaimToken 是這次認領的代號，worker 每次執行產生一個小寫 UUID。
	ClaimToken string `json:"claim_token"`
	// RequestID 是這次 Lambda 呼叫的 request id，任務服務另外記錄，不當成認領代號。
	RequestID string `json:"request_id"`
	// Parser 是解析器種類，固定是 ai。
	Parser string `json:"parser"`
}

// jobServiceCompleteRequest 是 complete 的請求內容。
type jobServiceCompleteRequest struct {
	// Operation 是操作名稱，固定是 complete。
	Operation JobServiceOperation `json:"op"`
	// JobID 是任務 ID。
	JobID string `json:"job_id"`
	// ClaimToken 是認領任務時使用的認領代號。
	ClaimToken string `json:"claim_token"`
	// Result 是解析成功的結果。
	Result JobResult `json:"result"`
}

// jobServiceFailRequest 是 fail 的請求內容；Result 與 TimedOut 剛好會帶其中一個。
type jobServiceFailRequest struct {
	// Operation 是操作名稱，固定是 fail。
	Operation JobServiceOperation `json:"op"`
	// JobID 是任務 ID。
	JobID string `json:"job_id"`
	// ClaimToken 是認領任務時使用的認領代號。
	ClaimToken string `json:"claim_token"`
	// Result 是失敗的結果與說明；nil 時整個欄位省略 (此時一定是逾時)。
	Result *JobResult `json:"result,omitempty"`
	// TimedOut 為 true 代表解析期限已到，由任務服務寫入逾時結果；false 時整個欄位省略。
	TimedOut bool `json:"timed_out,omitempty"`
}

// Create 以同步呼叫建立提交的任務；parser 固定是 ai。
func (c *LambdaJobServiceClient) Create(ctx context.Context, jobID, blogURL string) (CreateResult, error) {
	request := jobServiceCreateRequest{Operation: JobServiceOperationCreate, JobID: jobID, BlogURL: blogURL, Parser: jobParserAI}
	result, err := c.callSync(ctx, JobServiceOperationCreate, jobID, request)
	if err != nil {
		return CreateResult{}, err
	}
	return CreateResult{Created: result.created, Next: result.next, Job: result.job}, nil
}

// ConfirmDispatch 以同步呼叫記錄背景事件已確認派送。
func (c *LambdaJobServiceClient) ConfirmDispatch(ctx context.Context, jobID string) (DispatchResult, error) {
	return c.callDispatch(ctx, JobServiceOperationConfirmDispatch, jobID)
}

// RejectDispatch 以同步呼叫記錄背景事件被確定拒絕。
func (c *LambdaJobServiceClient) RejectDispatch(ctx context.Context, jobID string) (DispatchResult, error) {
	return c.callDispatch(ctx, JobServiceOperationRejectDispatch, jobID)
}

// callDispatch 是 confirm_dispatch 與 reject_dispatch 共用的流程，兩者只有操作名稱不同。
func (c *LambdaJobServiceClient) callDispatch(ctx context.Context, operation JobServiceOperation, jobID string) (DispatchResult, error) {
	result, err := c.callSync(ctx, operation, jobID, jobServiceDispatchRequest{Operation: operation, JobID: jobID})
	if err != nil {
		return DispatchResult{}, err
	}
	return DispatchResult{Next: result.next, Job: result.job}, nil
}

// Claim 以同步呼叫認領任務；parser 固定是 ai。
func (c *LambdaJobServiceClient) Claim(ctx context.Context, jobID, claimToken, requestID string) (Job, error) {
	request := jobServiceClaimRequest{Operation: JobServiceOperationClaim, JobID: jobID, ClaimToken: claimToken, RequestID: requestID, Parser: jobParserAI}
	result, err := c.callSync(ctx, JobServiceOperationClaim, jobID, request)
	if err != nil {
		return Job{}, err
	}
	return result.job, nil
}

// Complete 以非同步呼叫寫回解析成功的結果。結果裡的 nil 清單會先以 normalizeJobResult 換成空清單，任務裡才不會保存 null。
func (c *LambdaJobServiceClient) Complete(ctx context.Context, jobID, claimToken string, result JobResult) error {
	request := jobServiceCompleteRequest{Operation: JobServiceOperationComplete, JobID: jobID, ClaimToken: claimToken, Result: normalizeJobResult(result)}
	return c.callAsync(ctx, JobServiceOperationComplete, jobID, request)
}

// Fail 以非同步呼叫寫回失敗內容：帶說明的結果，或「解析期限已到」。
// 失敗內容不是 FailureWithResult 或 FailureTimedOut 建立的 (零值或兩種都有) 時不送出，回傳 request_not_built。
func (c *LambdaJobServiceClient) Fail(ctx context.Context, jobID, claimToken string, failure JobFailure) error {
	request := jobServiceFailRequest{Operation: JobServiceOperationFail, JobID: jobID, ClaimToken: claimToken}
	switch {
	case failure.result != nil && !failure.timedOut:
		normalized := normalizeJobResult(*failure.result)
		request.Result = &normalized
	case failure.result == nil && failure.timedOut:
		request.TimedOut = true
	default:
		notBuilt := &JobServiceCallFailure{Operation: JobServiceOperationFail, Kind: CallFailureKindRequestNotBuilt}
		c.logCall(JobServiceOperationFail, jobID, jobServiceOutcomeQueued, "", notBuilt, 0)
		return notBuilt
	}
	return c.callAsync(ctx, JobServiceOperationFail, jobID, request)
}

// callSync 做一次同步呼叫並寫入 job_service_call 紀錄；成功時 outcome 是 ok。
func (c *LambdaJobServiceClient) callSync(ctx context.Context, operation JobServiceOperation, jobID string, request any) (jobServiceResult, error) {
	started := time.Now()
	result, err := c.invokeSync(ctx, operation, jobID, request)
	c.logCall(operation, jobID, jobServiceOutcomeOK, result.next, err, time.Since(started))
	return result, err
}

// callAsync 做一次非同步呼叫並寫入 job_service_call 紀錄；成功時 outcome 是 queued。
func (c *LambdaJobServiceClient) callAsync(ctx context.Context, operation JobServiceOperation, jobID string, request any) error {
	started := time.Now()
	err := c.invokeAsync(ctx, operation, request)
	c.logCall(operation, jobID, jobServiceOutcomeQueued, "", err, time.Since(started))
	return err
}

// invokeSync 以 RequestResponse 呼叫任務服務並解讀回應。
// 關閉 SDK 的自動重試 (aws.NopRetryer)，每次最多等 jobServiceCallTimeout，呼叫端 context 剩餘時間更短時以它為準。
// 呼叫端的 context 已經結束時不送出呼叫。
func (c *LambdaJobServiceClient) invokeSync(ctx context.Context, operation JobServiceOperation, jobID string, request any) (jobServiceResult, error) {
	payload, err := json.Marshal(request)
	if err != nil {
		return jobServiceResult{}, &JobServiceCallFailure{Operation: operation, Kind: CallFailureKindRequestNotBuilt}
	}
	if contextError := ctx.Err(); contextError != nil {
		return jobServiceResult{}, classifyInvokeError(operation, contextError, contextError)
	}
	callContext, cancel := context.WithTimeout(ctx, jobServiceCallTimeout)
	defer cancel()
	input := &lambdaapi.InvokeInput{FunctionName: aws.String(c.functionName), InvocationType: lambdatypes.InvocationTypeRequestResponse, Payload: payload}
	output, err := c.client.Invoke(callContext, input, func(options *lambdaapi.Options) {
		options.Retryer = aws.NopRetryer{}
	})
	if err != nil {
		return jobServiceResult{}, classifyInvokeError(operation, err, callContext.Err())
	}
	if output == nil {
		return jobServiceResult{}, malformedResponse(operation)
	}
	if aws.ToString(output.FunctionError) != "" {
		return jobServiceResult{}, &JobServiceCallFailure{Operation: operation, Kind: CallFailureKindFunctionError}
	}
	return interpretResponse(operation, jobID, output.Payload)
}

// invokeAsync 以 Event 呼叫任務服務，沿用 SDK 預設的重試。成功只代表事件已排進佇列 (Lambda 回 HTTP 202)。
// 請求內容超過 maxAsyncRequestBytes 時不送出，回傳 request_too_large。
// 整個 Invoke (含 SDK 重試的所有嘗試) 共用同一個 context，最多等 jobServiceCallTimeout，呼叫端 context 剩餘時間更短時以它為準。
// 呼叫端的 context 已經結束時不送出呼叫。
func (c *LambdaJobServiceClient) invokeAsync(ctx context.Context, operation JobServiceOperation, request any) error {
	payload, err := json.Marshal(request)
	if err != nil {
		return &JobServiceCallFailure{Operation: operation, Kind: CallFailureKindRequestNotBuilt}
	}
	if len(payload) > maxAsyncRequestBytes {
		return &JobServiceCallFailure{Operation: operation, Kind: CallFailureKindRequestTooLarge}
	}
	if contextError := ctx.Err(); contextError != nil {
		return classifyInvokeError(operation, contextError, contextError)
	}
	callContext, cancel := context.WithTimeout(ctx, jobServiceCallTimeout)
	defer cancel()
	input := &lambdaapi.InvokeInput{FunctionName: aws.String(c.functionName), InvocationType: lambdatypes.InvocationTypeEvent, Payload: payload}
	output, err := c.client.Invoke(callContext, input)
	if err != nil {
		return classifyInvokeError(operation, err, callContext.Err())
	}
	if output == nil || output.StatusCode != http.StatusAccepted {
		return malformedResponse(operation)
	}
	return nil
}

// logCall 寫入一筆 job_service_call 紀錄，每次呼叫剛好一筆。
// 欄位：event、op、job_id、outcome、duration_ms。outcome 在成功時是 successOutcome (同步為 ok，非同步為 queued)，
// 規則錯誤時是錯誤代號，呼叫失敗時是分類名稱。create、confirm_dispatch、reject_dispatch 成功時另加 next (任務服務回報的下一步)，
// next 是空字串時不寫這個欄位。呼叫失敗帶有 AWS 錯誤代碼或 HTTP 狀態碼時，另加 error_code 與 error_http_status 兩個欄位。
// 規則錯誤的紀錄等級是 warn，呼叫失敗是 error；只有請求太大而沒有送出 (request_too_large) 是 warn，
// 因為那是客戶端照規則不送出，worker 會改送較小的 fail，不是呼叫出了問題。紀錄不含回應內容、函式 ARN 或帳號 ID。
func (c *LambdaJobServiceClient) logCall(operation JobServiceOperation, jobID, successOutcome string, next JobSubmissionNext, err error, elapsed time.Duration) {
	if c == nil || c.logger == nil {
		return
	}
	level := slog.LevelInfo
	message := "任務服務呼叫完成"
	outcome := successOutcome
	var extra []slog.Attr
	var ruleError *JobServiceRuleError
	var callFailure *JobServiceCallFailure
	switch {
	case err == nil:
		if next != "" {
			extra = append(extra, slog.String("next", string(next)))
		}
	case errors.As(err, &ruleError):
		level = slog.LevelWarn
		message = "任務服務回報規則錯誤"
		outcome = string(ruleError.Code)
	case errors.As(err, &callFailure):
		level = slog.LevelError
		message = "任務服務呼叫失敗"
		outcome = string(callFailure.Kind)
		if callFailure.Kind == CallFailureKindRequestTooLarge {
			level = slog.LevelWarn
			message = "請求內容太大，沒有送出這次任務服務呼叫"
		}
		if callFailure.ErrorCode != "" {
			extra = append(extra, slog.String("error_code", callFailure.ErrorCode))
		}
		if callFailure.HTTPStatus > 0 {
			extra = append(extra, slog.Int("error_http_status", callFailure.HTTPStatus))
		}
	default:
		level = slog.LevelError
		message = "任務服務呼叫失敗"
		outcome = jobServiceOutcomeUnclassified
	}
	attributes := []slog.Attr{
		slog.String("event", logEventJobServiceCall),
		slog.String("op", string(operation)),
		slog.String("job_id", jobID),
		slog.String("outcome", outcome),
		slog.Int64("duration_ms", elapsed.Milliseconds()),
	}
	attributes = append(attributes, extra...)
	c.logger.LogAttrs(context.Background(), level, message, attributes...)
}

// classifyInvokeError 把 Lambda Invoke 回傳的錯誤分類成呼叫失敗，只依錯誤的型別、AWS 錯誤代碼與 HTTP 狀態碼判斷，不看錯誤文字。
// 判斷順序：節流、逾時 (含 context 到期)、取消、Lambda 服務回的其他錯誤、其餘一律視為連線錯誤。
// callContextError 是這次呼叫的 context 在失敗後的狀態，SDK 有時只回「已取消」而沒有提到逾時，所以要一起看。
// 回傳的失敗不保留底層錯誤。
func classifyInvokeError(operation JobServiceOperation, err, callContextError error) *JobServiceCallFailure {
	failure := &JobServiceCallFailure{Operation: operation}
	var apiError smithy.APIError
	hasAPIError := errors.As(err, &apiError)
	rawErrorCode := ""
	if hasAPIError {
		rawErrorCode = apiError.ErrorCode()
		failure.ErrorCode = safeErrorCode(rawErrorCode)
	}
	var statusError httpStatusError
	if errors.As(err, &statusError) {
		failure.HTTPStatus = statusError.HTTPStatusCode()
	}
	switch {
	case isThrottleFailure(rawErrorCode, failure.HTTPStatus):
		failure.Kind = CallFailureKindThrottled
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(callContextError, context.DeadlineExceeded) || isTimeoutError(err) || isTimeoutErrorCode(rawErrorCode):
		failure.Kind = CallFailureKindTimeout
	case errors.Is(err, context.Canceled) || errors.Is(callContextError, context.Canceled) || isCanceledError(err):
		failure.Kind = CallFailureKindCanceled
	case hasAPIError:
		failure.Kind = CallFailureKindInvokeError
	default:
		failure.Kind = CallFailureKindConnection
	}
	return failure
}

// isThrottleFailure 判斷錯誤是不是節流：AWS 錯誤代碼屬於 SDK 認定的節流代碼 (含 TooManyRequestsException)，或 HTTP 狀態碼是 429。
func isThrottleFailure(errorCode string, httpStatus int) bool {
	if _, throttled := retry.DefaultThrottleErrorCodes[errorCode]; throttled {
		return true
	}
	return httpStatus == http.StatusTooManyRequests
}

// isTimeoutErrorCode 判斷 AWS 錯誤代碼是不是服務端回報的逾時，只有 RequestTimeout 與 RequestTimeoutException 兩個。
// 代碼直接列在這裡，不借用 SDK 的 retry.DefaultRetryableErrorCodes：那份清單的意思是「可以重試」，SDK 之後加入別的代碼時，不能跟著被當成逾時。
func isTimeoutErrorCode(errorCode string) bool {
	switch errorCode {
	case "RequestTimeout", "RequestTimeoutException":
		return true
	default:
		return false
	}
}

// isTimeoutError 判斷錯誤鏈裡有沒有「回報自己是逾時」的錯誤，例如網路逾時與 SDK 的讀取逾時。
func isTimeoutError(err error) bool {
	var timeoutError interface {
		// Timeout 回報這個錯誤是不是逾時。
		Timeout() bool
	}
	return errors.As(err, &timeoutError) && timeoutError.Timeout()
}

// isCanceledError 判斷錯誤鏈裡有沒有 SDK 的「已取消」錯誤。
func isCanceledError(err error) bool {
	var canceledError interface {
		// CanceledError 回報這個錯誤是不是 SDK 的「已取消」。
		CanceledError() bool
	}
	return errors.As(err, &canceledError) && canceledError.CanceledError()
}

// safeErrorCode 只放行看起來像 AWS 錯誤代碼的字串 (英數字、底線、句點、連字號，不超過 maxErrorCodeLength 個字元)，
// 其他一律回傳空字串，避免把非預期的文字 (例如帶 ARN 的說明) 寫進紀錄。
func safeErrorCode(code string) string {
	if code == "" || len(code) > maxErrorCodeLength {
		return ""
	}
	for _, char := range code {
		isLetter := (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z')
		isDigit := char >= '0' && char <= '9'
		if !isLetter && !isDigit && char != '_' && char != '.' && char != '-' {
			return ""
		}
	}
	return code
}

// malformedResponse 建立「回應形狀不對」的呼叫失敗。
func malformedResponse(operation JobServiceOperation) *JobServiceCallFailure {
	return &JobServiceCallFailure{Operation: operation, Kind: CallFailureKindMalformedResponse}
}

// jobServiceResult 是成功回應解讀後的內容，由各操作的方法取出自己需要的欄位。
type jobServiceResult struct {
	// created 是 create 回應的 created 欄位；其他操作沒有這個欄位，為 false。
	created bool
	// next 是 create、confirm_dispatch、reject_dispatch 回應的 next 欄位；其他操作沒有這個欄位，為空字串。
	next JobSubmissionNext
	// job 是回應裡操作之後保存的任務文件。
	job Job
}

// interpretResponse 把任務服務回傳的內容解讀成成功結果、*JobServiceRuleError 或 *JobServiceCallFailure。
// 回應必須是 JSON 物件，ok 必須是布林；形狀只要有一處不對就是呼叫失敗，不猜測、不補預設值，回應裡多出的欄位則忽略。
// jobID 是請求的任務 ID，成功回應裡的任務必須是同一個。
func interpretResponse(operation JobServiceOperation, jobID string, payload []byte) (jobServiceResult, error) {
	object, isObject := parseJSONObject(payload)
	if !isObject {
		return jobServiceResult{}, &JobServiceCallFailure{Operation: operation, Kind: CallFailureKindNotJSONObject}
	}
	succeeded, hasOK := object.boolField("ok")
	if !hasOK {
		return jobServiceResult{}, malformedResponse(operation)
	}
	if !succeeded {
		return jobServiceResult{}, interpretRuleError(operation, object)
	}
	return interpretSuccess(operation, jobID, object)
}

// interpretRuleError 解讀 ok 為 false 的回應：error 必須是物件，code 與 message 必須是字串，retryable 必須是布林，
// 代號必須是 JobServiceErrorCode 列出的其中一個；conflict 還必須帶字串的 field (不認得的值原樣保留)，not_processing 還必須帶 status (字串或 null)。
func interpretRuleError(operation JobServiceOperation, object jsonObject) error {
	detail, hasError := object.objectField("error")
	if !hasError {
		return malformedResponse(operation)
	}
	codeText, hasCode := detail.stringField("code")
	message, hasMessage := detail.stringField("message")
	retryable, hasRetryable := detail.boolField("retryable")
	if !hasCode || !hasMessage || !hasRetryable {
		return malformedResponse(operation)
	}
	code, known := parseJobServiceErrorCode(codeText)
	if !known {
		return &JobServiceCallFailure{Operation: operation, Kind: CallFailureKindUnknownErrorCode}
	}
	ruleError := &JobServiceRuleError{Operation: operation, Code: code, Message: message, Retryable: retryable}
	switch code {
	case JobServiceErrorCodeConflict:
		field, hasField := detail.stringField("field")
		if !hasField {
			return malformedResponse(operation)
		}
		ruleError.Field = ConflictField(field)
	case JobServiceErrorCodeNotProcessing:
		status, hasStatus := detail.nullableStringField("status")
		if !hasStatus {
			return malformedResponse(operation)
		}
		ruleError.Status = status
	}
	return ruleError
}

// interpretSuccess 解讀 ok 為 true 的回應：job 必須是物件、能解成 Job、任務 ID 與請求相同、狀態是三種已知狀態之一；
// create 還必須帶布林的 created 與認得的 next；confirm_dispatch 與 reject_dispatch 還必須帶 accepted 或 failed 的 next。
func interpretSuccess(operation JobServiceOperation, jobID string, object jsonObject) (jobServiceResult, error) {
	job, hasJob := object.jobField("job")
	if !hasJob || job.JobID != jobID || !validJobStatus(job.Status) {
		return jobServiceResult{}, malformedResponse(operation)
	}
	result := jobServiceResult{job: job}
	switch operation {
	case JobServiceOperationCreate:
		created, hasCreated := object.boolField("created")
		next, hasNext := object.nextField()
		if !hasCreated || !hasNext {
			return jobServiceResult{}, malformedResponse(operation)
		}
		result.created = created
		result.next = next
	case JobServiceOperationConfirmDispatch, JobServiceOperationRejectDispatch:
		next, hasNext := object.nextField()
		if !hasNext || next == JobSubmissionNextDispatch {
			return jobServiceResult{}, malformedResponse(operation)
		}
		result.next = next
	case JobServiceOperationClaim, JobServiceOperationComplete, JobServiceOperationFail:
	default:
		return jobServiceResult{}, malformedResponse(operation)
	}
	return result, nil
}

// parseJobServiceErrorCode 把回應裡的錯誤代號文字對應到 JobServiceErrorCode；不在列出的範圍內時第二個回傳值為 false。
func parseJobServiceErrorCode(text string) (JobServiceErrorCode, bool) {
	code := JobServiceErrorCode(text)
	switch code {
	case JobServiceErrorCodeNotFound, JobServiceErrorCodeMalformed, JobServiceErrorCodeUnavailable, JobServiceErrorCodeBadRequest, JobServiceErrorCodeConflict,
		JobServiceErrorCodeNotProcessing, JobServiceErrorCodeAlreadyClaimed, JobServiceErrorCodeClaimMismatch, JobServiceErrorCodeExpired:
		return code, true
	default:
		return "", false
	}
}

// parseJobSubmissionNext 把回應裡的 next 文字對應到 JobSubmissionNext；不認得時第二個回傳值為 false。
func parseJobSubmissionNext(text string) (JobSubmissionNext, bool) {
	next := JobSubmissionNext(text)
	switch next {
	case JobSubmissionNextDispatch, JobSubmissionNextAccepted, JobSubmissionNextFailed:
		return next, true
	default:
		return "", false
	}
}

// jsonObject 是只解開第一層的 JSON 物件：每個欄位保留原始內容，由各個 xxxField 方法依需要的型別嚴格解讀。
// 不直接解成結構，是因為要分辨「欄位不存在」「欄位是 null」「欄位型別不對」三種情況，結構的零值都分不出來。
type jsonObject map[string]json.RawMessage

// parseJSONObject 把內容解成 JSON 物件。內容不是合法的 JSON、不是物件 (陣列、字串、數字、布林、null)，或前後有多餘的資料時，
// 第二個回傳值為 false。
func parseJSONObject(raw []byte) (jsonObject, bool) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return nil, false
	}
	return jsonObject(object), true
}

// boolField 讀出欄位的布林值。欄位不存在、是 null 或不是 true／false 時，第二個回傳值為 false。
func (o jsonObject) boolField(key string) (bool, bool) {
	raw, present := o[key]
	if !present {
		return false, false
	}
	switch string(bytes.TrimSpace(raw)) {
	case "true":
		return true, true
	case "false":
		return false, true
	default:
		return false, false
	}
}

// stringField 讀出欄位的字串值。欄位不存在、是 null 或不是字串時，第二個回傳值為 false。
func (o jsonObject) stringField(key string) (string, bool) {
	raw, present := o[key]
	if !present || !isJSONString(raw) {
		return "", false
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false
	}
	return value, true
}

// nullableStringField 讀出欄位的字串值，欄位是 null 時回傳 nil。欄位不存在，或不是字串也不是 null 時，第二個回傳值為 false。
func (o jsonObject) nullableStringField(key string) (*string, bool) {
	raw, present := o[key]
	if !present {
		return nil, false
	}
	if string(bytes.TrimSpace(raw)) == "null" {
		return nil, true
	}
	value, ok := o.stringField(key)
	if !ok {
		return nil, false
	}
	return &value, true
}

// objectField 讀出欄位的物件值。欄位不存在、是 null 或不是物件時，第二個回傳值為 false。
func (o jsonObject) objectField(key string) (jsonObject, bool) {
	raw, present := o[key]
	if !present {
		return nil, false
	}
	return parseJSONObject(raw)
}

// jobRequiredFields 是任務文件一定要有、而且不能是 null 的欄位。缺少任何一個時，Go 解開後只會得到零值
// (例如期限變成 0、網址變成空字串)，worker 會把它誤判成逾時或網址錯誤而送出失敗，所以一律算回應形狀不對。
var jobRequiredFields = []string{"job_id", "status", "blog_url", "created_at", "parser", "expires_at"}

// jobField 讀出欄位的任務文件。欄位不存在、不是物件、缺少 jobRequiredFields 的任何一個或它是 null，
// 或內容不能解成 Job (例如欄位型別不對) 時，第二個回傳值為 false；任務文件裡 Job 沒有的欄位 (例如認領代號) 直接忽略。
func (o jsonObject) jobField(key string) (Job, bool) {
	raw, present := o[key]
	if !present {
		return Job{}, false
	}
	document, isObject := parseJSONObject(raw)
	if !isObject {
		return Job{}, false
	}
	for _, field := range jobRequiredFields {
		value, hasField := document[field]
		if !hasField || string(bytes.TrimSpace(value)) == "null" {
			return Job{}, false
		}
	}
	var job Job
	if err := json.Unmarshal(raw, &job); err != nil {
		return Job{}, false
	}
	return job, true
}

// nextField 讀出 next 欄位並對應到 JobSubmissionNext。欄位不存在、不是字串，或值不認得時，第二個回傳值為 false。
func (o jsonObject) nextField() (JobSubmissionNext, bool) {
	text, ok := o.stringField("next")
	if !ok {
		return "", false
	}
	return parseJobSubmissionNext(text)
}

// isJSONString 判斷原始 JSON 內容是不是字串 (以雙引號開頭)；null 與其他型別都不是。
func isJSONString(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == '"'
}
