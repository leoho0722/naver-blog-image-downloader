package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/smithy-go"
)

// submissionTestFunctionARN 是提交測試使用的 Lambda invoked ARN (含 alias)，背景派送必須保留它。
const submissionTestFunctionARN = "arn:aws:lambda:us-east-1:123456789012:function:agent-parser:staging"

// submissionHarness 是提交入口測試共用的一組物件：任務服務替身、派送器替身、擷取紀錄的 logger，以及用它們組成的提交入口。
type submissionHarness struct {
	// jobService 是任務服務替身，測試依需要填入各操作的回應。
	jobService *fakeJobService
	// dispatcher 是派送器替身，預設派送已確認。
	dispatcher *fakeDispatcher
	// logger 是寫進 logs 的 logger；測試要換掉提交入口 (例如換成缺少依賴的) 時，用它讓新的提交入口寫到同一份紀錄。
	logger *slog.Logger
	// logs 擷取提交入口寫出的紀錄。
	logs *capturedLogs
	// submitter 是用上面三個物件組成的提交入口 (解析器永遠就緒)。
	submitter *Submitter
}

// newSubmissionHarness 組出提交測試共用的物件；options 是額外的提交入口設定 (例如縮短整體時間上限)。
func newSubmissionHarness(t *testing.T, options ...SubmitterOption) *submissionHarness {
	t.Helper()
	logger, logs := newCapturedLogs()
	jobService := newFakeJobService(t)
	dispatcher := &fakeDispatcher{}
	allOptions := append([]SubmitterOption{WithSubmitterLogger(logger)}, options...)
	return &submissionHarness{
		jobService: jobService,
		dispatcher: dispatcher,
		logger:     logger,
		logs:       logs,
		submitter:  NewSubmitter(jobService, dispatcher, readyParser, allOptions...),
	}
}

// submit 以指定的任務 ID (Idempotency-Key) 與文章網址送出一次提交，Lambda context 帶著 submissionTestFunctionARN。
func (h *submissionHarness) submit(jobID, blogURL string) events.APIGatewayV2HTTPResponse {
	return h.submitter.Handle(makeLambdaContext(submissionTestFunctionARN), makeAPIGatewayRequest(jobID, blogURL))
}

// requireOperations 確認任務服務替身依序收到的操作剛好是 want；沒有任何呼叫時 want 傳空。
func requireOperations(t *testing.T, jobService *fakeJobService, want ...JobServiceOperation) {
	t.Helper()
	if got := jobService.Operations(); !slices.Equal(got, want) {
		t.Fatalf("任務服務收到的呼叫順序不符：got=%v want=%v", got, want)
	}
}

// requireAcceptedBody 確認 202 回應只帶原任務 ID 與處理中狀態，沒有錯誤說明。
func requireAcceptedBody(t *testing.T, response events.APIGatewayV2HTTPResponse, jobID string) {
	t.Helper()
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("預期回覆 202，實際為 %d：%s", response.StatusCode, response.Body)
	}
	if body := decodeAPIResponse(t, response); body.JobID != jobID || body.Status != jobStatusProcessing || body.Error != "" {
		t.Fatalf("202 回應應只帶原任務 ID 與處理中狀態：%+v", body)
	}
}

// requireErrorBody 確認回應的狀態碼與 error 說明，並確認回應只帶白話說明，沒有任務資料。
func requireErrorBody(t *testing.T, response events.APIGatewayV2HTTPResponse, wantStatus int, wantMessage string) {
	t.Helper()
	if response.StatusCode != wantStatus {
		t.Fatalf("預期回覆 %d，實際為 %d：%s", wantStatus, response.StatusCode, response.Body)
	}
	if body := decodeAPIResponse(t, response); body.Error != wantMessage || body.JobID != "" || body.Status != "" {
		t.Fatalf("回應只應帶白話的錯誤說明 %q：%+v", wantMessage, body)
	}
	requirePlainLanguage(t, response.Body)
}

// TestSubmitCreatesAndDispatchesNewJob 驗證合法請求會經任務服務建立任務、派送一次並確認派送：回 202，
// create 收到正規化後的文章網址與 Idempotency-Key，派送發生在 create 之後、confirm_dispatch 之前，
// 派送目標保留 Lambda alias。
// spectra-scenario: backend-ai-photo-parser / Accept an eligible test request
func TestSubmitCreatesAndDispatchesNewJob(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	expected := fixtures["new_pending"]
	harness := newSubmissionHarness(t)
	harness.jobService.createReplies = []createReply{createdReply(true, JobSubmissionNextDispatch, expected)}
	harness.jobService.confirmDispatchReplies = []dispatchReply{dispatchOutcomeReply(JobSubmissionNextAccepted, fixtures["claimed"])}
	// 派送發生當下，任務服務只應該收過 create，還沒有收到 confirm_dispatch。
	var operationsAtDispatch []JobServiceOperation
	harness.dispatcher.afterDispatch = func() { operationsAtDispatch = harness.jobService.Operations() }

	response := harness.submit(expected.JobID, expected.BlogURL)
	requireAcceptedBody(t, response, expected.JobID)
	requireOperations(t, harness.jobService, JobServiceOperationCreate, JobServiceOperationConfirmDispatch)
	if !slices.Equal(operationsAtDispatch, []JobServiceOperation{JobServiceOperationCreate}) {
		t.Fatalf("應該先 create 再派送，最後才 confirm_dispatch：派送當下的呼叫=%v", operationsAtDispatch)
	}
	create := harness.jobService.CallsOf(JobServiceOperationCreate)[0]
	if create.jobID != expected.JobID || create.blogURL != expected.BlogURL {
		t.Fatalf("create 應帶 Idempotency-Key 與正規化後的文章網址：%+v", create)
	}
	if confirm := harness.jobService.CallsOf(JobServiceOperationConfirmDispatch)[0]; confirm.jobID != expected.JobID {
		t.Fatalf("confirm_dispatch 應帶同一個任務 ID：%+v", confirm)
	}
	if harness.dispatcher.CallCount() != 1 || harness.dispatcher.events[0].WorkerType != workerTypeAgentPhoto || harness.dispatcher.events[0].JobID != expected.JobID {
		t.Fatalf("背景派送次數或事件錯誤：%+v", harness.dispatcher)
	}
	if harness.dispatcher.arns[0] != submissionTestFunctionARN {
		t.Fatalf("派送目標沒有保留 Lambda alias：%q", harness.dispatcher.arns[0])
	}
}

// TestSubmitterTreatsTypedNilDependenciesAsUnavailable 驗證傳入帶型別的 nil 任務服務客戶端與派送器時，提交入口安全地回 503，不會因 nil 指標而當機。
func TestSubmitterTreatsTypedNilDependenciesAsUnavailable(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	var jobService *fakeJobService
	var dispatcher *fakeDispatcher
	submitter := NewSubmitter(jobService, dispatcher, readyParser)
	response := submitter.Handle(context.Background(), makeAPIGatewayRequest(fixtures["new_pending"].JobID, fixtures["new_pending"].BlogURL))
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("帶型別的 nil 提交依賴應安全回覆 503，實際為 %d", response.StatusCode)
	}
}

// submissionOutcomeCase 是「Submission outcomes」表的一列：任務服務與派送器的結果，以及提交入口預期的呼叫與回應。
type submissionOutcomeCase struct {
	// name 是子測試名稱，描述表中這一列的情況。
	name string
	// create 是任務服務對 create 的回應。
	create createReply
	// dispatchError 是派送器回傳的錯誤；nil 代表派送已確認。
	dispatchError error
	// confirm 是任務服務對 confirm_dispatch 的回應；這一列不會呼叫時留零值。
	confirm dispatchReply
	// reject 是任務服務對 reject_dispatch 的回應；這一列不會呼叫時留零值。
	reject dispatchReply
	// wantStatus 是預期的 HTTP 回應狀態碼。
	wantStatus int
	// wantMessage 是預期回應 error 欄位的內容；202 時為空字串。
	wantMessage string
	// wantDispatches 是預期的背景派送次數。
	wantDispatches int
	// wantOperations 是預期任務服務依序收到的操作。
	wantOperations []JobServiceOperation
}

// TestSubmitAnswersFromJobServiceResult 逐列驗證「Submission outcomes」表：每一列的任務服務結果與派送結果，
// 提交入口都要做出表中的後續呼叫並回應表中的狀態碼與說明。
// spectra-scenario: backend-ai-photo-parser / Answer a submission from the job service result / Submission outcomes
func TestSubmitAnswersFromJobServiceResult(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	claimed := fixtures["claimed"]
	rejectedDispatch := &DispatchFailure{Kind: DispatchFailureKindRejected, Cause: errors.New("權限不足")}
	unknownDispatch := &DispatchFailure{Kind: DispatchFailureKindOutcomeUnknown, Cause: errors.New("回應遺失")}
	createThenConfirm := []JobServiceOperation{JobServiceOperationCreate, JobServiceOperationConfirmDispatch}
	createThenReject := []JobServiceOperation{JobServiceOperationCreate, JobServiceOperationRejectDispatch}
	createOnly := []JobServiceOperation{JobServiceOperationCreate}
	cases := []submissionOutcomeCase{
		{name: "next dispatch, dispatch confirmed, confirm_dispatch returns accepted", create: createdReply(true, JobSubmissionNextDispatch, pending), confirm: dispatchOutcomeReply(JobSubmissionNextAccepted, claimed), wantStatus: http.StatusAccepted, wantDispatches: 1, wantOperations: createThenConfirm},
		{name: "next dispatch, dispatch rejected, reject_dispatch returns failed", create: createdReply(true, JobSubmissionNextDispatch, pending), dispatchError: rejectedDispatch, reject: dispatchOutcomeReply(JobSubmissionNextFailed, failedJobWithMessage(pending, wantDispatchRejectedMessage)), wantStatus: http.StatusInternalServerError, wantMessage: wantDispatchRejectedMessage, wantDispatches: 1, wantOperations: createThenReject},
		{name: "next dispatch for a repeated submission, dispatch rejected", create: createdReply(false, JobSubmissionNextDispatch, pending), dispatchError: rejectedDispatch, wantStatus: http.StatusServiceUnavailable, wantMessage: wantServiceBusyMessage, wantDispatches: 1, wantOperations: createOnly},
		{name: "next dispatch, dispatch outcome unknown", create: createdReply(true, JobSubmissionNextDispatch, pending), dispatchError: unknownDispatch, wantStatus: http.StatusServiceUnavailable, wantMessage: wantServiceBusyMessage, wantDispatches: 1, wantOperations: createOnly},
		{name: "next accepted", create: createdReply(false, JobSubmissionNextAccepted, claimed), wantStatus: http.StatusAccepted, wantOperations: createOnly},
		{name: "next failed with the timeout explanation", create: createdReply(false, JobSubmissionNextFailed, failedJobWithMessage(pending, wantExpiredJobMessage)), wantStatus: http.StatusInternalServerError, wantMessage: wantExpiredJobMessage, wantOperations: createOnly},
		{name: "conflict with field blog_url", create: createErrorReply(stubConflictError(JobServiceOperationCreate, ConflictFieldBlogURL)), wantStatus: http.StatusConflict, wantMessage: wantConflictOtherArticleMessage, wantOperations: createOnly},
		{name: "conflict with a field that Go does not know", create: createErrorReply(stubConflictError(JobServiceOperationCreate, "expires_at")), wantStatus: http.StatusConflict, wantMessage: wantConflictOtherJobMessage, wantOperations: createOnly},
		{name: "unavailable", create: createErrorReply(stubRuleError(JobServiceOperationCreate, JobServiceErrorCodeUnavailable)), wantStatus: http.StatusServiceUnavailable, wantMessage: wantServiceBusyMessage, wantOperations: createOnly},
		{name: "the invocation is throttled", create: createErrorReply(stubCallFailure(JobServiceOperationCreate, CallFailureKindThrottled)), wantStatus: http.StatusServiceUnavailable, wantMessage: wantServiceBusyMessage, wantOperations: createOnly},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			harness := newSubmissionHarness(t)
			harness.jobService.createReplies = []createReply{testCase.create}
			harness.jobService.confirmDispatchReplies = []dispatchReply{testCase.confirm}
			harness.jobService.rejectDispatchReplies = []dispatchReply{testCase.reject}
			harness.dispatcher.err = testCase.dispatchError

			response := harness.submit(pending.JobID, pending.BlogURL)
			if testCase.wantStatus == http.StatusAccepted {
				requireAcceptedBody(t, response, pending.JobID)
			} else {
				requireErrorBody(t, response, testCase.wantStatus, testCase.wantMessage)
			}
			requireOperations(t, harness.jobService, testCase.wantOperations...)
			if harness.dispatcher.CallCount() != testCase.wantDispatches {
				t.Fatalf("背景派送次數不符：got=%d want=%d", harness.dispatcher.CallCount(), testCase.wantDispatches)
			}
		})
	}
}

// TestSubmitAnswersConflictFromTheFieldThatDiffers 驗證 create 回 conflict 時，依不符的欄位 (field) 決定 409 的說明：
// parser 不同是「這次送出與先前的請求衝突」，blog_url 不同是「這次送出與先前另一篇文章的請求衝突」，Go 不認得的欄位用前一種說明；
// 三種都不派送，也不回可重試的 503，紀錄寫明原因 (綁定其他任務、用於另一篇文章，或不認得的欄位) 與任務 ID；
// 前兩種是使用端的正常情況，等級是 info，不認得的欄位代表 Go 沒有跟上任務服務，等級是 warn。
// spectra-scenario: backend-ai-photo-parser / Reject conflicting use of the same request key
// spectra-scenario: backend-ai-photo-parser / Answer a conflict that names an unknown field
func TestSubmitAnswersConflictFromTheFieldThatDiffers(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	existing := fixtures["completed"]
	otherURL := "https://m.blog.naver.com/another-user/225000000003"
	cases := []struct {
		// name 是子測試名稱，說明不符的欄位。
		name string
		// field 是任務服務回報的不符欄位。
		field ConflictField
		// wantMessage 是預期回應的白話說明。
		wantMessage string
		// wantReason 是預期寫進紀錄的 reason。
		wantReason string
		// wantLevel 是預期的紀錄等級。
		wantLevel string
	}{
		{name: "parser differs", field: ConflictFieldParser, wantMessage: wantConflictOtherJobMessage, wantReason: "key_bound_to_other_job", wantLevel: "INFO"},
		{name: "blog_url differs", field: ConflictFieldBlogURL, wantMessage: wantConflictOtherArticleMessage, wantReason: "key_used_for_other_article", wantLevel: "INFO"},
		{name: "a field that Go does not know differs", field: "expires_at", wantMessage: wantConflictOtherJobMessage, wantReason: "key_conflict_unknown_field", wantLevel: "WARN"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			harness := newSubmissionHarness(t)
			harness.jobService.createReplies = []createReply{createErrorReply(stubConflictError(JobServiceOperationCreate, testCase.field))}

			response := harness.submit(existing.JobID, otherURL)
			requireErrorBody(t, response, http.StatusConflict, testCase.wantMessage)
			requireOperations(t, harness.jobService, JobServiceOperationCreate)
			if harness.dispatcher.CallCount() != 0 {
				t.Fatalf("衝突的 Idempotency-Key 不應派送：%d", harness.dispatcher.CallCount())
			}
			requireLogRecord(t, harness.logs, map[string]string{"event": "submit_rejected", "reason": testCase.wantReason, "job_id": existing.JobID, "level": testCase.wantLevel})
		})
	}
}

// TestReplayOfExpiredUnacceptedJobReportsTimeout 驗證任務服務回報「重送的任務已逾期又沒有受理」(next 是 failed，任務已是帶逾時說明的 failed) 時，
// 提交入口回 500 與逾時說明，不派送；之後再重送，任務服務一樣回 failed，回同一則說明。
// 逾期判斷與保存失敗都由任務服務完成，提交入口只依 next 回應。
// spectra-scenario: backend-ai-photo-parser / Resubmit an expired job that was never accepted
func TestReplayOfExpiredUnacceptedJobReportsTimeout(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	expired := failedJobWithMessage(pending, wantExpiredJobMessage)
	expired.Result.ElapsedTime = float64(pending.ExpiresAt - pending.CreatedAt)
	harness := newSubmissionHarness(t)
	harness.jobService.createReplies = []createReply{createdReply(false, JobSubmissionNextFailed, expired)}

	response := harness.submit(pending.JobID, pending.BlogURL)
	requireErrorBody(t, response, http.StatusInternalServerError, wantExpiredJobMessage)
	if harness.dispatcher.CallCount() != 0 {
		t.Fatalf("已逾期的任務不可再次派送：%d", harness.dispatcher.CallCount())
	}

	retry := harness.submit(pending.JobID, pending.BlogURL)
	requireErrorBody(t, retry, http.StatusInternalServerError, wantExpiredJobMessage)
	requireOperations(t, harness.jobService, JobServiceOperationCreate, JobServiceOperationCreate)
	if harness.dispatcher.CallCount() != 0 {
		t.Fatalf("再次重送也不可派送：%d", harness.dispatcher.CallCount())
	}
}

// TestReplayOfFailedJobReturnsPersistedErrorWithoutRedispatch 驗證重送遇到已失敗的任務：回 500 與任務裡第一則可顯示的錯誤；
// 沒有可顯示錯誤時用通用說明；不派送，也不呼叫 create 以外的操作。
func TestReplayOfFailedJobReturnsPersistedErrorWithoutRedispatch(t *testing.T) {
	// firstDisplayableError 是任務結果裡第一則可顯示的錯誤說明，預期回應會帶這一則。
	const firstDisplayableError = "文章內容無法解析，請改用其他文章。"
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	cases := []struct {
		// name 是子測試名稱，說明這個案例已保存的錯誤內容。
		name string
		// result 是失敗任務裡已保存的結果；nil 代表任務沒有結果。
		result *JobResult
		// wantError 是預期回應帶的錯誤說明。
		wantError string
	}{
		{name: "first displayable error", result: &JobResult{ImageURLs: []string{}, Errors: []string{"", "   ", firstDisplayableError, "第二則錯誤說明"}}, wantError: firstDisplayableError},
		{name: "no errors recorded", result: &JobResult{ImageURLs: []string{}, Errors: []string{}}, wantError: wantFailedFallbackMessage},
		{name: "blank errors only", result: &JobResult{ImageURLs: []string{}, Errors: []string{"", "  "}}, wantError: wantFailedFallbackMessage},
		{name: "no result recorded", result: nil, wantError: wantFailedFallbackMessage},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			failed := cloneJob(pending)
			failed.Status = jobStatusFailed
			failed.Result = testCase.result
			harness := newSubmissionHarness(t)
			harness.jobService.createReplies = []createReply{createdReply(false, JobSubmissionNextFailed, failed)}

			response := harness.submit(failed.JobID, failed.BlogURL)
			requireErrorBody(t, response, http.StatusInternalServerError, testCase.wantError)
			requireOperations(t, harness.jobService, JobServiceOperationCreate)
			if harness.dispatcher.CallCount() != 0 {
				t.Fatalf("已失敗任務的重送不可派送：%d", harness.dispatcher.CallCount())
			}
		})
	}
}

// TestReplayOfAcceptedJobReturnsOriginalJobWithoutDispatch 驗證任務服務回報重送的任務已受理 (next 是 accepted，例如 worker 已認領) 時，
// 回 202 與原任務 ID，不派送，也不呼叫 create 以外的操作。
// spectra-scenario: backend-ai-photo-parser / Retry after the acceptance response is lost
func TestReplayOfAcceptedJobReturnsOriginalJobWithoutDispatch(t *testing.T) {
	claimed := loadAIPhotoJobFixtures(t)["claimed"]
	harness := newSubmissionHarness(t)
	harness.jobService.createReplies = []createReply{createdReply(false, JobSubmissionNextAccepted, claimed)}

	response := harness.submit(claimed.JobID, claimed.BlogURL)
	requireAcceptedBody(t, response, claimed.JobID)
	requireOperations(t, harness.jobService, JobServiceOperationCreate)
	if harness.dispatcher.CallCount() != 0 {
		t.Fatalf("已受理任務的重送不可派送：%d", harness.dispatcher.CallCount())
	}
}

// TestReplayOfMissingArticleJobReturnsAcceptedWithoutDispatch 驗證重送文章不存在的任務：worker 認領過，任務服務回報已受理 (next 是 accepted)，
// 就算任務是 failed，提交入口也回 202 與原任務 ID，不派送，也不呼叫 create 以外的操作；用戶端要查詢任務才會得到 404。
// spectra-scenario: photo-jobs / 重送不存在的文章的任務
// spectra-scenario: photo-jobs / 重送不存在的文章的任務 / 重送的路由
func TestReplayOfMissingArticleJobReturnsAcceptedWithoutDispatch(t *testing.T) {
	missing := cloneJob(loadAIPhotoJobFixtures(t)["claimed"])
	missing.Status = jobStatusFailed
	missing.Result = &JobResult{ImageURLs: []string{}, Errors: []string{missingArticleMessage}, FailureCategory: missingArticleCategory}
	harness := newSubmissionHarness(t)
	harness.jobService.createReplies = []createReply{createdReply(false, JobSubmissionNextAccepted, missing)}

	response := harness.submit(missing.JobID, missing.BlogURL)
	requireAcceptedBody(t, response, missing.JobID)
	requireOperations(t, harness.jobService, JobServiceOperationCreate)
	if harness.dispatcher.CallCount() != 0 {
		t.Fatalf("文章不存在的任務重送不可派送：%d", harness.dispatcher.CallCount())
	}
}

// TestRetryAfterLostResponseReturnsOriginalJobWithoutRedispatch 驗證客戶端沒收到第一次回應、改以等價的行動版網址重送時，
// create 收到同一個正規化網址，任務服務回報已受理，提交入口回 202 與原任務 ID，不重複派送。
// spectra-scenario: backend-ai-photo-parser / Retry after the acceptance response is lost
func TestRetryAfterLostResponseReturnsOriginalJobWithoutRedispatch(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	claimed := fixtures["claimed"]
	harness := newSubmissionHarness(t)
	harness.jobService.createReplies = []createReply{
		createdReply(true, JobSubmissionNextDispatch, pending),
		createdReply(false, JobSubmissionNextAccepted, claimed),
	}
	harness.jobService.confirmDispatchReplies = []dispatchReply{dispatchOutcomeReply(JobSubmissionNextAccepted, claimed)}

	requireAcceptedBody(t, harness.submit(pending.JobID, pending.BlogURL), pending.JobID)
	// 模擬客戶端未收到第一次 HTTP 回應，接著以等價的行動版網址重送。
	retryURL := "https://m.blog.naver.com/fixture-user/225000000001/?from=share#photos"
	requireAcceptedBody(t, harness.submit(pending.JobID, retryURL), pending.JobID)

	creates := harness.jobService.CallsOf(JobServiceOperationCreate)
	if len(creates) != 2 || creates[1].jobID != pending.JobID || creates[1].blogURL != pending.BlogURL {
		t.Fatalf("重送的 create 應帶同一把 key 與同一個正規化網址：%+v", creates)
	}
	if harness.dispatcher.CallCount() != 1 {
		t.Fatalf("重送不可重複派送：%d", harness.dispatcher.CallCount())
	}
}

// TestUnknownDispatchOutcomeKeepsJobProcessing 驗證派送結果不明時，提交入口回 503，也不呼叫 confirm_dispatch 或 reject_dispatch (任務維持處理中)；
// 同一把 Idempotency-Key 再次送達時，任務服務回報還要派送 (next 是 dispatch)，就再派送一次，仍不明則再回 503。
// spectra-scenario: backend-ai-photo-parser / Keep a throttled dispatch retryable
func TestUnknownDispatchOutcomeKeepsJobProcessing(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	harness := newSubmissionHarness(t)
	harness.jobService.createReplies = []createReply{
		createdReply(true, JobSubmissionNextDispatch, pending),
		createdReply(false, JobSubmissionNextDispatch, pending),
	}
	harness.dispatcher.err = &DispatchFailure{Kind: DispatchFailureKindOutcomeUnknown, Cause: errors.New("回應遺失")}

	requireErrorBody(t, harness.submit(pending.JobID, pending.BlogURL), http.StatusServiceUnavailable, wantServiceBusyMessage)
	requireOperations(t, harness.jobService, JobServiceOperationCreate)
	requireErrorBody(t, harness.submit(pending.JobID, pending.BlogURL), http.StatusServiceUnavailable, wantServiceBusyMessage)
	requireOperations(t, harness.jobService, JobServiceOperationCreate, JobServiceOperationCreate)
	if harness.dispatcher.CallCount() != 2 {
		t.Fatalf("未知結果重送應重新派送一次：%d", harness.dispatcher.CallCount())
	}
}

// TestExplicitDispatchRejectionAsksJobServiceToFailTheJob 驗證派送被確定拒絕時，提交入口呼叫 reject_dispatch (帶同一個任務 ID)，
// 任務服務回 failed 就回 500 與它保存的錯誤說明；回應只帶白話說明，不帶任務資料，也不呼叫 confirm_dispatch。
// 任務服務回 accepted (任務其實已被受理) 則回 202，不把已受理的任務當成失敗。
// spectra-scenario: backend-ai-photo-parser / Report a background dispatch failure
func TestExplicitDispatchRejectionAsksJobServiceToFailTheJob(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	claimed := fixtures["claimed"]
	cases := []struct {
		// name 是子測試名稱，說明 reject_dispatch 的結果。
		name string
		// reject 是任務服務對 reject_dispatch 的回應。
		reject dispatchReply
		// wantStatus 是預期的 HTTP 回應狀態碼。
		wantStatus int
	}{
		{name: "the job service fails the job", reject: dispatchOutcomeReply(JobSubmissionNextFailed, failedJobWithMessage(pending, wantDispatchRejectedMessage)), wantStatus: http.StatusInternalServerError},
		{name: "the job was already accepted", reject: dispatchOutcomeReply(JobSubmissionNextAccepted, claimed), wantStatus: http.StatusAccepted},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			harness := newSubmissionHarness(t)
			harness.jobService.createReplies = []createReply{createdReply(true, JobSubmissionNextDispatch, pending)}
			harness.jobService.rejectDispatchReplies = []dispatchReply{testCase.reject}
			harness.dispatcher.err = &DispatchFailure{Kind: DispatchFailureKindRejected, Cause: errors.New("明確拒絕")}

			response := harness.submit(pending.JobID, pending.BlogURL)
			if testCase.wantStatus == http.StatusAccepted {
				requireAcceptedBody(t, response, pending.JobID)
			} else {
				requireErrorBody(t, response, http.StatusInternalServerError, wantDispatchRejectedMessage)
			}
			requireOperations(t, harness.jobService, JobServiceOperationCreate, JobServiceOperationRejectDispatch)
			if reject := harness.jobService.CallsOf(JobServiceOperationRejectDispatch)[0]; reject.jobID != pending.JobID {
				t.Fatalf("reject_dispatch 應帶同一個任務 ID：%+v", reject)
			}
		})
	}
}

// TestRetryAfterUnknownDispatchRedispatchesSameJob 驗證第一次派送結果不明、以同一把 key 重送並確認派送後：
// 兩次 create 帶同一個任務 ID 與網址，兩次派送的事件與目標相同，第二次派送確認後回 202 與原任務 ID，不建立另一個任務。
// 兩個事件同時到 worker 時只會認領並解析一次，由 worker 的測試涵蓋。
// spectra-scenario: backend-ai-photo-parser / Recover a job whose dispatch outcome was unknown
func TestRetryAfterUnknownDispatchRedispatchesSameJob(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	claimed := fixtures["claimed"]
	harness := newSubmissionHarness(t)
	harness.jobService.createReplies = []createReply{
		createdReply(true, JobSubmissionNextDispatch, pending),
		createdReply(false, JobSubmissionNextDispatch, pending),
	}
	harness.jobService.confirmDispatchReplies = []dispatchReply{dispatchOutcomeReply(JobSubmissionNextAccepted, claimed)}
	harness.dispatcher.err = &DispatchFailure{Kind: DispatchFailureKindOutcomeUnknown, Cause: errors.New("呼叫逾時")}

	requireErrorBody(t, harness.submit(pending.JobID, pending.BlogURL), http.StatusServiceUnavailable, wantServiceBusyMessage)
	requireOperations(t, harness.jobService, JobServiceOperationCreate)

	// 第一次派送的事件沒有送達；客戶端以同一把 key 重送，這次派送成功。
	harness.dispatcher.SetError(nil)
	requireAcceptedBody(t, harness.submit(pending.JobID, pending.BlogURL), pending.JobID)
	requireOperations(t, harness.jobService, JobServiceOperationCreate, JobServiceOperationCreate, JobServiceOperationConfirmDispatch)
	for _, create := range harness.jobService.CallsOf(JobServiceOperationCreate) {
		if create.jobID != pending.JobID || create.blogURL != pending.BlogURL {
			t.Fatalf("兩次 create 都應帶同一個任務 ID 與網址：%+v", create)
		}
	}
	if harness.dispatcher.CallCount() != 2 {
		t.Fatalf("重送應重新派送同一個任務一次，共兩次派送：%d", harness.dispatcher.CallCount())
	}
	for index, event := range harness.dispatcher.events {
		if event.WorkerType != workerTypeAgentPhoto || event.JobID != pending.JobID || harness.dispatcher.arns[index] != submissionTestFunctionARN {
			t.Fatalf("第 %d 次派送的事件或目標不符：event=%+v arn=%q", index+1, event, harness.dispatcher.arns[index])
		}
	}
}

// TestReplayOfUnconfirmedJobRedispatchesAndClassifiesOutcome 驗證任務服務回報重送的任務還要派送 (created 是 false、next 是 dispatch) 時，
// 提交入口重新派送同一個任務，並沿用同樣的三類結果：已確認呼叫 confirm_dispatch 回 202、結果不明不呼叫任務服務回 503、
// 確定拒絕也不呼叫 reject_dispatch，任務維持處理中，回可重試的 503 (先前的派送可能已經送達)，紀錄照實寫 rejected。
// spectra-scenario: backend-ai-photo-parser / Keep the job when the dispatch of a repeated submission is rejected
// spectra-scenario: backend-ai-photo-parser / Keep a throttled dispatch retryable
func TestReplayOfUnconfirmedJobRedispatchesAndClassifiesOutcome(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	claimed := fixtures["claimed"]
	cases := []struct {
		// name 是子測試名稱，說明這個案例的派送結果。
		name string
		// dispatchError 是派送器要回傳的錯誤；nil 代表派送已確認。
		dispatchError error
		// wantStatus 是預期的 HTTP 回應狀態碼。
		wantStatus int
		// wantOperations 是預期任務服務依序收到的操作。
		wantOperations []JobServiceOperation
	}{
		{name: "confirmed", wantStatus: http.StatusAccepted, wantOperations: []JobServiceOperation{JobServiceOperationCreate, JobServiceOperationConfirmDispatch}},
		{name: "unknown outcome", dispatchError: &DispatchFailure{Kind: DispatchFailureKindOutcomeUnknown, Cause: errors.New("回應遺失")}, wantStatus: http.StatusServiceUnavailable, wantOperations: []JobServiceOperation{JobServiceOperationCreate}},
		{name: "unclassified error is unknown", dispatchError: errors.New("無法分類的錯誤"), wantStatus: http.StatusServiceUnavailable, wantOperations: []JobServiceOperation{JobServiceOperationCreate}},
		{name: "definite rejection", dispatchError: &DispatchFailure{Kind: DispatchFailureKindRejected, Cause: errors.New("權限不足")}, wantStatus: http.StatusServiceUnavailable, wantOperations: []JobServiceOperation{JobServiceOperationCreate}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			harness := newSubmissionHarness(t)
			harness.jobService.createReplies = []createReply{createdReply(false, JobSubmissionNextDispatch, pending)}
			harness.jobService.confirmDispatchReplies = []dispatchReply{dispatchOutcomeReply(JobSubmissionNextAccepted, claimed)}
			harness.dispatcher.err = testCase.dispatchError

			response := harness.submit(pending.JobID, pending.BlogURL)
			switch testCase.wantStatus {
			case http.StatusAccepted:
				requireAcceptedBody(t, response, pending.JobID)
			default:
				requireErrorBody(t, response, http.StatusServiceUnavailable, wantServiceBusyMessage)
			}
			requireOperations(t, harness.jobService, testCase.wantOperations...)
			if harness.dispatcher.CallCount() != 1 || harness.dispatcher.events[0].JobID != pending.JobID || harness.dispatcher.arns[0] != submissionTestFunctionARN {
				t.Fatalf("重送應以目前的 Lambda ARN 重新派送同一個任務一次：calls=%d events=%+v arns=%v", harness.dispatcher.CallCount(), harness.dispatcher.events, harness.dispatcher.arns)
			}
		})
	}
}

// TestRejectedReplayKeepsTheJobAndSucceedsLater 驗證重送時派送被確定拒絕，任務維持處理中：回 503、不呼叫 reject_dispatch，
// 只寫一筆 failure_kind 是 rejected 的 dispatch_failure (error 等級)，訊息不說任務將失敗，也不寫 submit_rejected；
// 同一把 key 再送一次、這次派送成功時，照常確認派送並回 202。
// spectra-scenario: backend-ai-photo-parser / Keep the job when the dispatch of a repeated submission is rejected
func TestRejectedReplayKeepsTheJobAndSucceedsLater(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	harness := newSubmissionHarness(t)
	harness.jobService.createReplies = []createReply{createdReply(false, JobSubmissionNextDispatch, pending)}
	harness.jobService.confirmDispatchReplies = []dispatchReply{dispatchOutcomeReply(JobSubmissionNextAccepted, fixtures["claimed"])}
	harness.dispatcher.err = &DispatchFailure{Kind: DispatchFailureKindRejected, Cause: errors.New("權限不足")}

	requireErrorBody(t, harness.submit(pending.JobID, pending.BlogURL), http.StatusServiceUnavailable, wantServiceBusyMessage)
	requireOperations(t, harness.jobService, JobServiceOperationCreate)
	record := requireLogRecord(t, harness.logs, map[string]string{"event": "dispatch_failure", "job_id": pending.JobID, "failure_kind": "rejected", "level": "ERROR"})
	if message, _ := record["msg"].(string); !strings.Contains(message, "維持處理中") || strings.Contains(message, "保存為失敗") {
		t.Fatalf("訊息應說明任務維持處理中：%q", message)
	}
	if rejected := recordsWithEvent(harness.logs.records(t), "submit_rejected"); len(rejected) != 0 {
		t.Fatalf("派送沒有被確認時只寫 dispatch_failure：%v", rejected)
	}

	harness.dispatcher.err = nil
	requireAcceptedBody(t, harness.submit(pending.JobID, pending.BlogURL), pending.JobID)
	requireOperations(t, harness.jobService, JobServiceOperationCreate, JobServiceOperationCreate, JobServiceOperationConfirmDispatch)
}

// TestDispatchOutcomeAnswersFollowTheJobService 驗證派送之後呼叫的 confirm_dispatch 與 reject_dispatch，提交入口都依任務服務的回應處理：
// next 是 failed 就回 500 與已保存的錯誤 (確認派送讀到沒有受理紀錄的 failed 也一樣)；next 是 accepted 回 202；
// 任何錯誤代號、被節流、逾時、函式錯誤或連線錯誤都回可重試的 503，紀錄寫明操作與原因 (規則錯誤記代號，呼叫失敗記分類)。
func TestDispatchOutcomeAnswersFollowTheJobService(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	claimed := fixtures["claimed"]
	failedMessage := "其他寫入者保存的失敗說明。"
	failed := failedJobWithMessage(pending, failedMessage)
	confirm := JobServiceOperationConfirmDispatch
	reject := JobServiceOperationRejectDispatch
	rejectedDispatch := &DispatchFailure{Kind: DispatchFailureKindRejected, Cause: errors.New("權限不足")}
	cases := []struct {
		// name 是子測試名稱，說明這個案例的派送結果與任務服務的回應。
		name string
		// dispatchError 是派送器要回傳的錯誤；nil 代表派送已確認 (之後呼叫 confirm_dispatch)，否則是確定拒絕 (之後呼叫 reject_dispatch)。
		dispatchError error
		// reply 是任務服務對 confirm_dispatch 或 reject_dispatch 的回應。
		reply dispatchReply
		// wantStatus 是預期的 HTTP 回應狀態碼。
		wantStatus int
		// wantMessage 是預期回應 error 欄位的內容；202 時為空字串。
		wantMessage string
		// wantOperation 是預期寫進紀錄的操作；回 202 或 500 時為空字串，不查紀錄。
		wantOperation JobServiceOperation
		// wantOutcome 是預期寫進紀錄的 job_service_outcome；回 202 或 500 時為空字串。
		wantOutcome string
		// wantReason 是預期寫進紀錄的 reason；回 202 或 500 時為空字串。
		wantReason string
	}{
		{name: "confirm_dispatch reads a failed job without acceptance records", reply: dispatchOutcomeReply(JobSubmissionNextFailed, failed), wantStatus: http.StatusInternalServerError, wantMessage: failedMessage},
		{name: "confirm_dispatch reports the job missing", reply: dispatchErrorReply(stubRuleError(confirm, JobServiceErrorCodeNotFound)), wantStatus: http.StatusServiceUnavailable, wantMessage: wantServiceBusyMessage, wantOperation: confirm, wantOutcome: "not_found", wantReason: "job_service_rule_error"},
		{name: "confirm_dispatch is unavailable", reply: dispatchErrorReply(stubRuleError(confirm, JobServiceErrorCodeUnavailable)), wantStatus: http.StatusServiceUnavailable, wantMessage: wantServiceBusyMessage, wantOperation: confirm, wantOutcome: "unavailable", wantReason: "job_service_rule_error"},
		{name: "confirm_dispatch times out", reply: dispatchErrorReply(stubCallFailure(confirm, CallFailureKindTimeout)), wantStatus: http.StatusServiceUnavailable, wantMessage: wantServiceBusyMessage, wantOperation: confirm, wantOutcome: "timeout", wantReason: "job_service_call_failed"},
		{name: "confirm_dispatch hits a function error", reply: dispatchErrorReply(stubCallFailure(confirm, CallFailureKindFunctionError)), wantStatus: http.StatusServiceUnavailable, wantMessage: wantServiceBusyMessage, wantOperation: confirm, wantOutcome: "function_error", wantReason: "job_service_call_failed"},
		{name: "confirm_dispatch answers with an unexpected next", reply: dispatchOutcomeReply(JobSubmissionNextDispatch, pending), wantStatus: http.StatusServiceUnavailable, wantMessage: wantServiceBusyMessage, wantOperation: confirm, wantReason: "job_service_unexpected_next"},
		{name: "reject_dispatch finds the job already accepted", dispatchError: rejectedDispatch, reply: dispatchOutcomeReply(JobSubmissionNextAccepted, claimed), wantStatus: http.StatusAccepted},
		{name: "reject_dispatch is throttled", dispatchError: rejectedDispatch, reply: dispatchErrorReply(stubCallFailure(reject, CallFailureKindThrottled)), wantStatus: http.StatusServiceUnavailable, wantMessage: wantServiceBusyMessage, wantOperation: reject, wantOutcome: "throttled", wantReason: "job_service_call_failed"},
		{name: "reject_dispatch reports a bad request", dispatchError: rejectedDispatch, reply: dispatchErrorReply(stubRuleError(reject, JobServiceErrorCodeBadRequest)), wantStatus: http.StatusServiceUnavailable, wantMessage: wantServiceBusyMessage, wantOperation: reject, wantOutcome: "bad_request", wantReason: "job_service_rule_error"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			harness := newSubmissionHarness(t)
			harness.jobService.createReplies = []createReply{createdReply(true, JobSubmissionNextDispatch, pending)}
			harness.jobService.confirmDispatchReplies = []dispatchReply{testCase.reply}
			harness.jobService.rejectDispatchReplies = []dispatchReply{testCase.reply}
			harness.dispatcher.err = testCase.dispatchError

			response := harness.submit(pending.JobID, pending.BlogURL)
			if testCase.wantStatus == http.StatusAccepted {
				requireAcceptedBody(t, response, pending.JobID)
			} else {
				requireErrorBody(t, response, testCase.wantStatus, testCase.wantMessage)
			}
			if testCase.wantReason != "" {
				want := map[string]string{"event": "submit_rejected", "reason": testCase.wantReason, "job_id": pending.JobID, "job_service_operation": string(testCase.wantOperation)}
				if testCase.wantOutcome != "" {
					want["job_service_outcome"] = testCase.wantOutcome
				}
				requireLogRecord(t, harness.logs, want)
				requireNoSecretsInLogs(t, harness.logs, "blog.naver.com", "https://", "arn:aws", "權限不足", "測試用的規則錯誤")
			}
		})
	}
}

// TestReplayAfterDefiniteRejectionReturnsSamePersistedError 驗證派送被確定拒絕、任務服務把任務改成 failed 之後，
// 同一把 key 重送，任務服務回報 failed，提交入口回同一則錯誤說明，不再呼叫 Lambda 派送。
func TestReplayAfterDefiniteRejectionReturnsSamePersistedError(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	failed := failedJobWithMessage(pending, wantDispatchRejectedMessage)
	invoke := &fakeLambdaInvoker{err: lambdaHTTPResponseError(http.StatusForbidden, "AccessDeniedException", smithy.FaultUnknown)}
	jobService := newFakeJobService(t)
	jobService.createReplies = []createReply{
		createdReply(true, JobSubmissionNextDispatch, pending),
		createdReply(false, JobSubmissionNextFailed, failed),
	}
	jobService.rejectDispatchReplies = []dispatchReply{dispatchOutcomeReply(JobSubmissionNextFailed, failed)}
	submitter := NewSubmitter(jobService, NewLambdaDispatcher(invoke), readyParser)
	ctx := makeLambdaContext(submissionTestFunctionARN)
	request := makeAPIGatewayRequest(pending.JobID, pending.BlogURL)

	firstResponse := submitter.Handle(ctx, request)
	requireErrorBody(t, firstResponse, http.StatusInternalServerError, wantDispatchRejectedMessage)
	invoke.input = nil

	retryResponse := submitter.Handle(ctx, request)
	requireErrorBody(t, retryResponse, http.StatusInternalServerError, wantDispatchRejectedMessage)
	if invoke.input != nil {
		t.Fatalf("已失敗任務的重送不可再次呼叫 Lambda：%+v", invoke.input)
	}
	requireOperations(t, jobService, JobServiceOperationCreate, JobServiceOperationRejectDispatch, JobServiceOperationCreate)
}

// TestSubmitBoundsEveryJobServiceCallByTheOverallTimeLimit 驗證提交整體以 25 秒為上限：任務服務的每次呼叫都拿到有期限的 context，
// 期限不晚於提交開始起算的 25 秒；Lambda 剩餘時間比 25 秒短時，以 Lambda 的期限為準。
// 每次呼叫取 15 秒與剩下時間的較小者，15 秒那一半由任務服務客戶端處理，見 job_service_client_test.go。
// spectra-scenario: backend-ai-photo-parser / Answer a submission from the job service result
func TestSubmitBoundsEveryJobServiceCallByTheOverallTimeLimit(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	claimed := fixtures["claimed"]
	t.Run("default limit is 25 seconds", func(t *testing.T) {
		harness := newSubmissionHarness(t)
		started := time.Now()
		harness.jobService.createReplies = []createReply{createdReply(true, JobSubmissionNextDispatch, pending)}
		harness.jobService.confirmDispatchReplies = []dispatchReply{dispatchOutcomeReply(JobSubmissionNextAccepted, claimed)}

		requireAcceptedBody(t, harness.submit(pending.JobID, pending.BlogURL), pending.JobID)
		finished := time.Now()
		// 期限是「提交開始的時間 + 25 秒」，提交開始一定在 started 與 finished 之間，所以機器再慢，期限也一定落在這個範圍。
		for _, call := range harness.jobService.Calls() {
			if !call.hasDeadline || call.deadline.Before(started.Add(25*time.Second)) || call.deadline.After(finished.Add(25*time.Second)) {
				t.Fatalf("%s 的期限應是提交開始起算的 25 秒：deadline=%v started=%v finished=%v", call.operation, call.deadline, started, finished)
			}
		}
	})
	t.Run("a shorter Lambda deadline wins", func(t *testing.T) {
		harness := newSubmissionHarness(t)
		harness.jobService.createReplies = []createReply{createdReply(true, JobSubmissionNextDispatch, pending)}
		harness.jobService.confirmDispatchReplies = []dispatchReply{dispatchOutcomeReply(JobSubmissionNextAccepted, claimed)}
		ctx, cancel := context.WithTimeout(makeLambdaContext(submissionTestFunctionARN), 10*time.Second)
		defer cancel()
		lambdaDeadline, _ := ctx.Deadline()

		requireAcceptedBody(t, harness.submitter.Handle(ctx, makeAPIGatewayRequest(pending.JobID, pending.BlogURL)), pending.JobID)
		for _, call := range harness.jobService.Calls() {
			if !call.hasDeadline || !call.deadline.Equal(lambdaDeadline) {
				t.Fatalf("%s 的期限應是 Lambda 的期限：got=%v want=%v", call.operation, call.deadline, lambdaDeadline)
			}
		}
	})
}

// TestSubmitGivesLaterCallsOnlyTheRemainingTime 驗證第一個呼叫用掉大部分時間時，下一個呼叫拿到的期限沒有超過剩下的時間：
// 兩個呼叫共用同一個整體期限，第二個呼叫收到呼叫時，距離期限最多只剩「整體上限減去第一個呼叫花掉的時間」。
// 整個測試在 testing/synctest 的假時鐘裡執行：等待不花真實時間，經過的時間也不受機器快慢影響，所以剩下的時間可以比對到剛好相等。
// spectra-scenario: backend-ai-photo-parser / Answer a submission from the job service result
func TestSubmitGivesLaterCallsOnlyTheRemainingTime(t *testing.T) {
	const (
		// overallLimit 是整體時間上限，和正式的預設值相同。
		overallLimit = 25 * time.Second
		// firstCallDuration 是第一個呼叫 (create) 在假時鐘上花掉的時間。
		firstCallDuration = 14 * time.Second
	)
	synctest.Test(t, func(t *testing.T) {
		fixtures := loadAIPhotoJobFixtures(t)
		pending := fixtures["new_pending"]
		harness := newSubmissionHarness(t)
		harness.jobService.createReplies = []createReply{createdReply(true, JobSubmissionNextDispatch, pending)}
		harness.jobService.confirmDispatchReplies = []dispatchReply{dispatchOutcomeReply(JobSubmissionNextAccepted, fixtures["claimed"])}
		harness.jobService.onCall = func(_ context.Context, record jobServiceRequestRecord) {
			if record.operation == JobServiceOperationCreate {
				time.Sleep(firstCallDuration)
			}
		}

		requireAcceptedBody(t, harness.submit(pending.JobID, pending.BlogURL), pending.JobID)
		create := harness.jobService.CallsOf(JobServiceOperationCreate)[0]
		confirm := harness.jobService.CallsOf(JobServiceOperationConfirmDispatch)[0]
		if !create.hasDeadline || !confirm.hasDeadline || !confirm.deadline.Equal(create.deadline) {
			t.Fatalf("兩個呼叫應共用同一個整體期限：create=%v confirm=%v", create.deadline, confirm.deadline)
		}
		if remaining := confirm.deadline.Sub(confirm.startedAt); remaining != overallLimit-firstCallDuration {
			t.Fatalf("第二個呼叫拿到的期限應剛好是剩下的時間：剩餘 %v，預期 %v", remaining, overallLimit-firstCallDuration)
		}
	})
}

// TestSubmitReturnsRetryable503WhenTheOverallLimitRunsOut 驗證整體時間用完時 (任務服務的呼叫一直等到期限才回逾時)，
// 提交入口回可重試的 503，不派送，紀錄寫明是呼叫失敗與逾時分類，讓 Web 以同一把 key 重送。
// spectra-scenario: backend-ai-photo-parser / Answer a submission from the job service result
func TestSubmitReturnsRetryable503WhenTheOverallLimitRunsOut(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	harness := newSubmissionHarness(t, WithSubmissionTimeLimit(50*time.Millisecond))
	harness.jobService.createReplies = []createReply{createErrorReply(stubCallFailure(JobServiceOperationCreate, CallFailureKindTimeout))}
	// 模擬任務服務一直沒有回應：呼叫等到整體上限用完才結束。
	harness.jobService.onCall = func(ctx context.Context, _ jobServiceRequestRecord) { <-ctx.Done() }

	response := harness.submit(pending.JobID, pending.BlogURL)
	requireErrorBody(t, response, http.StatusServiceUnavailable, wantServiceBusyMessage)
	requireOperations(t, harness.jobService, JobServiceOperationCreate)
	if harness.dispatcher.CallCount() != 0 {
		t.Fatalf("時間用完時不可派送：%d", harness.dispatcher.CallCount())
	}
	requireLogRecord(t, harness.logs, map[string]string{"event": "submit_rejected", "reason": "job_service_call_failed", "job_id": pending.JobID, "job_service_operation": "create", "job_service_outcome": "timeout"})
}
