package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"reflect"
	"time"

	"github.com/aws/aws-lambda-go/events"
)

// defaultSubmissionTimeLimit 是一次提交從開始到回應的整體時間上限 (25 秒)：
// 比 API Gateway 的 30 秒整合逾時短，用完就回可重試的 503，讓 Web 以同一把 Idempotency-Key 重送。
// 提交裡每次呼叫任務服務，都最多等 15 秒與這個整體上限剩下時間中較短的那一個 (15 秒的那一半由任務服務客戶端處理)。
const defaultSubmissionTimeLimit = 25 * time.Second

// 寫進任務結果、會顯示給使用者的固定說明文字。
// 說明要讓一般使用者看得懂、能照著做，不出現內部用語；技術原因另外寫進結構化紀錄。
const (
	// parserUnavailableMessage 是 AI 解析功能設定有誤、任務因此失敗時，worker 送給任務服務保存的說明。
	parserUnavailableMessage = "服務暫時無法解析這篇文章，請稍後再重新提交。"
	// resultTooLargeMessage 是解析出來的資料太多、complete 的請求內容超過大小上限時，worker 改送給任務服務保存的說明。
	resultTooLargeMessage = "解析出來的照片資料太多，無法保存，請改用照片較少的文章。"
	// failedJobFallbackMessage 是已失敗任務沒有任何可顯示錯誤時的通用說明；
	// worker 認領到的文章網址被改壞、不解析而直接送 fail 時，保存的也是這句。
	failedJobFallbackMessage = "文章解析失敗，請稍後再重新提交。"
)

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

// Submitter 是提交入口，處理 POST /api/photos/agent：驗證請求、經任務服務以 Idempotency-Key 建立或讀回任務、派送背景事件。
// 同一把 Idempotency-Key 只對應一個任務 (job_id 直接使用該 key)，重複提交不會建立第二個任務。
// 受理、期限與重送的判斷都由任務服務負責，提交入口只依任務服務回報的 next 與錯誤代號決定回應。
type Submitter struct {
	// jobService 是任務服務客戶端，用來建立任務與記錄派送結果；nil 代表尚未設定，提交時回 503。
	jobService JobServiceClient
	// dispatcher 是背景派送器，負責把背景事件送給 worker；nil 代表尚未設定，提交時回 503。
	dispatcher BackgroundDispatcher
	// parser 是解析器就緒檢查；nil 代表沒有提供，提交入口一律視為尚未就緒，回 503。
	parser ParserReadiness
	// logger 是輸出結構化紀錄的 logger：回給使用者的說明改成白話後，沒有受理請求的技術原因與派送失敗的細節都寫在這裡。
	logger *slog.Logger
	// submissionTimeLimit 是一次提交的整體時間上限，預設是 defaultSubmissionTimeLimit。
	submissionTimeLimit time.Duration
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

// WithSubmissionTimeLimit 指定一次提交的整體時間上限。測試用它縮短上限，不必真的等 25 秒；零或負數會被忽略。
func WithSubmissionTimeLimit(limit time.Duration) SubmitterOption {
	return func(s *Submitter) {
		if limit > 0 {
			s.submissionTimeLimit = limit
		}
	}
}

// NewSubmitter 建立提交入口。帶型別的 nil 依賴一律視為未設定，提交時會回 503。
// 沒有指定 logger 時，紀錄以 JSON 格式寫到標準輸出，與 worker 的預設相同；沒有指定時間上限時使用 defaultSubmissionTimeLimit。
func NewSubmitter(jobService JobServiceClient, dispatcher BackgroundDispatcher, parser ParserReadiness, options ...SubmitterOption) *Submitter {
	if isNilDependency(jobService) {
		jobService = nil
	}
	if isNilDependency(dispatcher) {
		dispatcher = nil
	}
	if isNilDependency(parser) {
		parser = nil
	}
	submitter := &Submitter{
		jobService:          jobService,
		dispatcher:          dispatcher,
		parser:              parser,
		logger:              newJSONLogger(os.Stdout),
		submissionTimeLimit: defaultSubmissionTimeLimit,
	}
	for _, apply := range options {
		apply(submitter)
	}
	return submitter
}

// logDispatchFailure 寫入一筆背景任務派送失敗的紀錄：確定被拒絕是 error，結果不明是 warn；message 說明任務接下來會怎樣。
// cause 是底層的原始錯誤，只取分類寫進紀錄 (見 errorDetailAttrs)。
func (s *Submitter) logDispatchFailure(level slog.Level, message, jobID, failureKind string, cause error) {
	if s == nil || s.logger == nil {
		return
	}
	fields := []slog.Attr{
		slog.String("event", logEventDispatchFailure),
		slog.String("job_id", jobID),
		slog.String("failure_kind", failureKind),
	}
	fields = append(fields, errorDetailAttrs(cause)...)
	s.logger.LogAttrs(context.Background(), level, message, fields...)
}

// submit 經任務服務的 create 建立任務 (或讀回同一把 Idempotency-Key 的既有任務)，再依它回報的 next 決定回應：
//   - dispatch：派送背景事件，結果交給 dispatchJob 處理 (新任務與還沒受理的重送共用)。
//   - accepted：任務已受理，回 202 與任務 ID，不派送。
//   - failed：任務已失敗 (含任務服務發現逾期未受理而收斂的逾時失敗)，回 500 與已保存的錯誤說明，不派送。
//
// 任務綁定了其他文章或其他解析器時，create 回 conflict，由 field 決定 409 的兩種說明。
// 整個提交 (含後續的派送與任務服務呼叫) 共用同一個時間上限 (submissionTimeLimit)，用完就回可重試的 503。
func (s *Submitter) submit(ctx context.Context, input submissionInput, invokedARN string) events.APIGatewayV2HTTPResponse {
	submitContext, cancel := context.WithTimeout(ctx, s.submissionTimeLimit)
	defer cancel()

	created, err := s.jobService.Create(submitContext, input.IdempotencyKey, input.BlogURL)
	if err != nil {
		return s.answerCreateError(input.IdempotencyKey, err)
	}
	switch created.Next {
	case JobSubmissionNextDispatch:
		return s.dispatchJob(submitContext, input.IdempotencyKey, invokedARN, created.Created)
	case JobSubmissionNextAccepted:
		return acceptedResponse(input.IdempotencyKey)
	case JobSubmissionNextFailed:
		return failedJobResponse(created.Job)
	default:
		return s.busy(input.IdempotencyKey, submitReasonJobServiceUnexpectedNext, slog.String("job_service_operation", string(JobServiceOperationCreate)))
	}
}

// answerCreateError 把 create 回報的錯誤整理成回應：
// conflict 依 field 回 409 說明 (parser 不同是綁定了其他任務，blog_url 不同是用於另一篇文章，不認得的欄位用通用的說明)；
// conflict 用同一把 key 重送也不會成功，所以一律不回可重試的 503。
// 其他代號、被節流、函式錯誤、逾時、連線錯誤與回應形狀不對，一律回可重試的 503。
func (s *Submitter) answerCreateError(jobID string, err error) events.APIGatewayV2HTTPResponse {
	var ruleError *JobServiceRuleError
	if errors.As(err, &ruleError) && ruleError.Code == JobServiceErrorCodeConflict {
		switch ruleError.Field {
		case ConflictFieldParser:
			return s.reject(slog.LevelInfo, http.StatusConflict, requestConflictOtherJobMessage, jobID, submitReasonKeyBoundToOtherJob)
		case ConflictFieldBlogURL:
			return s.reject(slog.LevelInfo, http.StatusConflict, requestConflictOtherArticleMessage, jobID, submitReasonKeyUsedForOtherArticle)
		default:
			// 任務服務比 Go 先上線新的 field 時才會走到這裡，以 warn 記下來，提醒 Go 要跟上
			return s.reject(slog.LevelWarn, http.StatusConflict, requestConflictOtherJobMessage, jobID, submitReasonKeyConflictUnknownField)
		}
	}
	return s.busyFromJobServiceError(JobServiceOperationCreate, jobID, err)
}

// dispatchJob 派送背景任務，並把結果分成三類處理 (新任務與重送共用)：
//   - 已確認：呼叫任務服務的 confirm_dispatch，依它回報的 next 回 202 或 500。
//   - 結果不明 (逾時、沒有回應、限流、函式更新中、服務端錯誤，以及任何無法分類的錯誤)：
//     不呼叫任務服務，任務維持處理中，回可重試的 503。
//   - 確定拒絕 (權限不足、函式不存在、請求無效)：這次才建立的任務呼叫任務服務的 reject_dispatch，依它回報的 next 回 500 或 202；
//     重送 (created 是 false) 比照結果不明，不呼叫任務服務，任務維持處理中，回可重試的 503。
//     重送時先前可能已經派送過，那次的事件可能已經送達 (只是沒記錄到)，這次的拒絕不能證明先前的也沒送達，和 Python 的一般任務相同。
//     第一次的 create 已寫入、但 Go 沒收到回應時，其實還沒派送過，這裡分不出來，也照這個規則處理。
//
// created 是 create 回報的「這次才建立任務」。
func (s *Submitter) dispatchJob(ctx context.Context, jobID, invokedARN string, created bool) events.APIGatewayV2HTTPResponse {
	err := s.dispatcher.Dispatch(ctx, invokedARN, WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: jobID})
	if err == nil {
		confirmed, confirmErr := s.jobService.ConfirmDispatch(ctx, jobID)
		return s.answerDispatchOutcome(JobServiceOperationConfirmDispatch, jobID, confirmed, confirmErr)
	}
	// 取出底層的原始錯誤，紀錄只記它的分類；沒有 DispatchFailure 包裝的錯誤視為結果不明。
	cause := err
	rejected := false
	var failure *DispatchFailure
	if errors.As(err, &failure) && failure != nil {
		rejected = failure.Kind == DispatchFailureKindRejected
		if failure.Cause != nil {
			cause = failure.Cause
		}
	}
	if rejected && !created {
		s.logDispatchFailure(slog.LevelError, "重送時背景任務派送被確定拒絕，先前的派送可能已經送達，任務維持處理中並請呼叫端稍後重試", jobID, dispatchKindRejected, cause)
		return serviceBusyResponse()
	}
	if rejected {
		s.logDispatchFailure(slog.LevelError, "背景任務派送被確定拒絕，任務將保存為失敗", jobID, dispatchKindRejected, cause)
		rejectedOutcome, rejectErr := s.jobService.RejectDispatch(ctx, jobID)
		return s.answerDispatchOutcome(JobServiceOperationRejectDispatch, jobID, rejectedOutcome, rejectErr)
	}
	s.logDispatchFailure(slog.LevelWarn, "背景任務派送結果不明，任務維持處理中並請呼叫端稍後重試", jobID, dispatchKindOutcomeUnknown, cause)
	return serviceBusyResponse()
}

// answerDispatchOutcome 依 confirm_dispatch 或 reject_dispatch 的結果回應：
// accepted 回 202 與任務 ID，failed 回 500 與已保存的錯誤說明；呼叫出錯 (任何錯誤代號或呼叫失敗) 回可重試的 503。
// operation 是這次呼叫的操作，只用來寫進紀錄。
func (s *Submitter) answerDispatchOutcome(operation JobServiceOperation, jobID string, outcome DispatchResult, err error) events.APIGatewayV2HTTPResponse {
	if err != nil {
		return s.busyFromJobServiceError(operation, jobID, err)
	}
	switch outcome.Next {
	case JobSubmissionNextAccepted:
		return acceptedResponse(jobID)
	case JobSubmissionNextFailed:
		return failedJobResponse(outcome.Job)
	default:
		return s.busy(jobID, submitReasonJobServiceUnexpectedNext, slog.String("job_service_operation", string(operation)))
	}
}

// busyFromJobServiceError 把任務服務的錯誤整理成可重試的 503，並把技術原因寫進紀錄：
// 紀錄寫明是哪個操作、是規則錯誤 (帶錯誤代號) 還是呼叫失敗 (帶分類名稱)，不寫回應內容、函式 ARN 或帳號 ID。
// 不是這兩種錯誤的錯誤 (客戶端自己不會產生) 當成呼叫失敗，分類記為 jobServiceOutcomeUnclassified。
func (s *Submitter) busyFromJobServiceError(operation JobServiceOperation, jobID string, err error) events.APIGatewayV2HTTPResponse {
	operationAttribute := slog.String("job_service_operation", string(operation))
	var ruleError *JobServiceRuleError
	if errors.As(err, &ruleError) {
		return s.busy(jobID, submitReasonJobServiceRuleError, operationAttribute, slog.String("job_service_outcome", string(ruleError.Code)))
	}
	var callFailure *JobServiceCallFailure
	if errors.As(err, &callFailure) {
		return s.busy(jobID, submitReasonJobServiceCallFailed, operationAttribute, slog.String("job_service_outcome", string(callFailure.Kind)))
	}
	return s.busy(jobID, submitReasonJobServiceCallFailed, operationAttribute, slog.String("job_service_outcome", jobServiceOutcomeUnclassified))
}
