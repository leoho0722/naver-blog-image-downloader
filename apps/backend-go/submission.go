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

// 提交入口與背景事件共用的基本常數：受理的路徑、事件類型標記、請求大小上限與重試次數。
const (
	// maxConditionalWrites 是 S3 條件寫入遇到競爭時，最多重讀並重試的次數。
	maxConditionalWrites = 3
)

// defaultJobLifetime 是 AI 任務從提交起算的有效時間：
// 6 分鐘給解析視窗，再加 2 分鐘給非同步事件排隊，總長須小於 Web 的 10 分鐘輪詢上限。
const defaultJobLifetime = 8 * time.Minute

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
	// 內容須與 Python 後端 (jobs/service.py 的 _AI_EXPIRY_ERROR) 完全相同，不論哪一邊先發現逾期，使用者看到的終態都一致。
	expiredJobMessage = "AI 解析逾時，請重新提交文章。"
	// failedJobFallbackMessage 是已失敗任務沒有任何可顯示錯誤時的通用說明。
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

// hasAcceptance 判斷任務是否已被受理：已確認派送 (dispatch_confirmed_at) 或 worker 已認領 (worker_claimed_at)，兩者有一個就算。
// 已受理的任務重送時直接回 202，不會再派送。
func hasAcceptance(job Job) bool {
	return job.DispatchConfirmedAt != nil || job.WorkerClaimedAt != nil
}
