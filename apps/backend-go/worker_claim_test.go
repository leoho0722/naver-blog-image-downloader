package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	lambdaapi "github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/aws/smithy-go"
)

// 解析期限測試用的預期值。這些值獨立寫在測試裡，不引用正式程式的常數，正式值被改動時測試才會發現落差。
const (
	// deadlineTestJobLifetime 是測試任務從建立到期限的長度 (8 分鐘)。
	deadlineTestJobLifetime = 8 * time.Minute
	// deadlineTestReserve 是預期保留給 worker 保存結果的時間 (20 秒)。
	deadlineTestReserve = 20 * time.Second
	// deadlineTestEarlyClaim 是「很快就認領」的情境中，認領發生在任務建立後多久 (30 秒)。
	deadlineTestEarlyClaim = 30 * time.Second
	// deadlineTestLateClaim 是「排隊較久才認領」的情境中，認領發生在任務建立後多久 (200 秒)。
	deadlineTestLateClaim = 200 * time.Second
	// deadlineTestCallerTimeout 是「Lambda 期限較早」的情境中，呼叫端 context 的剩餘時間 (1 分鐘)。
	deadlineTestCallerTimeout = time.Minute
	// deadlineTestSlack 是真實時間在測試途中走過的容許誤差 (5 秒)，只用來比對剩餘時間的下限。
	deadlineTestSlack = 5 * time.Second
	// deadlineTestShortRemaining 是「解析途中期限到了」的情境中，認領後距離解析期限的真實時間 (1 秒)。
	deadlineTestShortRemaining = time.Second
	// deadlineTestTooLateBeforeExpiry 是「認領時已沒有解析時間」的情境中，認領發生在任務期限前多久 (10 秒，小於保存結果的預留時間)。
	deadlineTestTooLateBeforeExpiry = 10 * time.Second
)

// countingParser 是只計算被呼叫次數的解析器替身，每次都回傳固定的一張照片結果，
// 用來確認重複的背景事件只會進入解析器一次。
type countingParser struct {
	// calls 記錄 Parse 被呼叫的次數；使用原子計數器，讓同時執行的多個事件也能安全計數。
	calls atomic.Int32
}

// Parse 記錄一次呼叫並回傳固定結果，不連網，也不產生模型用量紀錄。
func (p *countingParser) Parse(_ context.Context, _ string) (JobResult, ParseDiagnostics, error) {
	p.calls.Add(1)
	return JobResult{
		TotalImages:         1,
		SuccessfulDownloads: 1,
		FailureDownloads:    0,
		ImageURLs:           []string{"https://blogfiles.pstatic.net/fixture/parser-substitute.jpg?type=w3840"},
		Errors:              []string{},
		ElapsedTime:         1.25,
	}, ParseDiagnostics{}, nil
}

// waitingParser 是解析器替身：一直等到解析期限到了 (context 結束) 才回傳 context 的錯誤，用來模擬解析途中期限到了。
type waitingParser struct {
	// calls 記錄 Parse 被呼叫的次數。
	calls atomic.Int32
}

// Parse 記錄一次呼叫，等到 context 結束後回傳空結果與 context 的錯誤。
func (p *waitingParser) Parse(ctx context.Context, _ string) (JobResult, ParseDiagnostics, error) {
	p.calls.Add(1)
	<-ctx.Done()
	return JobResult{}, ParseDiagnostics{}, ctx.Err()
}

// workerTwoPhotoResult 是「解析成功、兩張照片」的結果，用來確認 complete 帶的就是解析器回傳的結果。
var workerTwoPhotoResult = JobResult{
	TotalImages:         2,
	SuccessfulDownloads: 2,
	FailureDownloads:    0,
	ImageURLs: []string{
		"https://blogfiles.pstatic.net/fixture/article-photo-a.jpg?type=w3840",
		"https://blogfiles.pstatic.net/fixture/article-photo-b.jpg?type=w3840",
	},
	Errors:      []string{},
	ElapsedTime: 12.5,
}

// requireClaimTokens 確認任務服務替身收到的每一次 claim 都帶指定任務的 ID、同一個小寫 UUID 認領代號與 Lambda request id，
// 並回傳那個認領代號。沒有收到任何 claim 時讓測試失敗。
func requireClaimTokens(t *testing.T, jobService *fakeJobService, jobID string) string {
	t.Helper()
	claims := jobService.CallsOf(JobServiceOperationClaim)
	if len(claims) == 0 {
		t.Fatal("任務服務沒有收到任何 claim")
	}
	token := claims[0].claimToken
	if !lowercaseUUIDPattern.MatchString(token) {
		t.Fatalf("認領代號應是小寫 UUID：%q", token)
	}
	for _, claim := range claims {
		if claim.jobID != jobID || claim.claimToken != token || claim.requestID != workerTestRequestID {
			t.Fatalf("每次 claim 都應帶同一個任務 ID、同一個認領代號與 Lambda request id：%+v", claim)
		}
	}
	return token
}

// workerOutcomeCase 是「Worker outcomes」表的一列：解析器與任務服務的狀況，以及 worker 預期的呼叫與結束方式。
type workerOutcomeCase struct {
	// name 是子測試名稱，描述表中這一列的情況。
	name string
	// newWorker 依這一列的解析器狀況 (就緒、設定永久有誤、讀取 secret 暫時失敗) 組出 worker；解析器的行為 (解析結果或等到期限) 也由它決定。
	newWorker func(t *testing.T, jobService *fakeJobService, logger *slog.Logger) *Worker
	// claimReplies 是任務服務對 claim 的回應，依 claim 的呼叫次序取用；這一列不會呼叫 claim 時留空。
	claimReplies []claimReply
	// wantOperations 是預期任務服務依序收到的操作。
	wantOperations []JobServiceOperation
	// wantComplete 為 true 時，預期最後送 complete 並帶 workerTwoPhotoResult。
	wantComplete bool
	// wantTimedOut 為 true 時，預期最後送 fail 並帶 timed_out，沒有結果。
	wantTimedOut bool
	// wantFailMessage 不是空字串時，預期最後送 fail 並帶只含這一句說明的結果。
	wantFailMessage string
	// wantError 為 true 時，預期 worker 回傳錯誤，讓 Lambda 重送背景事件。
	wantError bool
	// wantSummaryStatus 不是空字串時，預期剛好有一筆任務合計紀錄，狀態是它；空字串代表不應有合計紀錄。
	wantSummaryStatus string
}

// TestWorkerAnswersFromJobServiceResult 逐列驗證「Worker outcomes」表：每一列的解析器狀況、claim 的結果與解析的結果，
// worker 都要做出表中的後續呼叫並以表中的方式結束 (有沒有回傳錯誤)。
// spectra-scenario: backend-ai-photo-parser / Run a worker through the job service / Worker outcomes
func TestWorkerAnswersFromJobServiceResult(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	claimed := claimedJobOf(pending, pending.CreatedAt+30)
	clock := fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}
	// shortDeadlineJob 是認領後解析期限很快就到的任務：認領時的時鐘距離「任務期限減去預留時間」只剩 deadlineTestShortRemaining。
	shortDeadlineJob := claimedJobOf(pending, pending.CreatedAt+30)
	shortDeadlineJob.ExpiresAt = pending.CreatedAt + int64(deadlineTestJobLifetime/time.Second)
	shortDeadlineClock := fixedClock{now: time.Unix(shortDeadlineJob.ExpiresAt, 0).UTC().Add(-deadlineTestReserve - deadlineTestShortRemaining)}
	readyWith := func(parser PhotoParser, workerClock Clock) func(*testing.T, *fakeJobService, *slog.Logger) *Worker {
		return func(_ *testing.T, jobService *fakeJobService, logger *slog.Logger) *Worker {
			return NewWorker(jobService, parser, workerClock, WithWorkerLogger(logger))
		}
	}
	claimOperation := JobServiceOperationClaim
	claimThenComplete := []JobServiceOperation{JobServiceOperationClaim, JobServiceOperationComplete}
	cases := []workerOutcomeCase{
		{name: "ready, claim succeeds, extraction succeeds with 2 photos", newWorker: readyWith(&stateTestParser{result: workerTwoPhotoResult}, clock), claimReplies: []claimReply{claimedReply(claimed)}, wantOperations: claimThenComplete, wantComplete: true, wantSummaryStatus: "completed"},
		{name: "ready, claim succeeds, extraction passes its deadline", newWorker: readyWith(&waitingParser{}, shortDeadlineClock), claimReplies: []claimReply{claimedReply(shortDeadlineJob)}, wantOperations: []JobServiceOperation{JobServiceOperationClaim, JobServiceOperationFail}, wantTimedOut: true, wantSummaryStatus: "failed"},
		{name: "ready, claim returns already_claimed", newWorker: readyWith(&countingParser{}, clock), claimReplies: []claimReply{claimErrorReply(stubRuleError(claimOperation, JobServiceErrorCodeAlreadyClaimed))}, wantOperations: []JobServiceOperation{claimOperation}},
		{name: "ready, claim returns expired", newWorker: readyWith(&countingParser{}, clock), claimReplies: []claimReply{claimErrorReply(stubRuleError(claimOperation, JobServiceErrorCodeExpired))}, wantOperations: []JobServiceOperation{claimOperation}, wantSummaryStatus: "failed"},
		{name: "ready, the claim invocation is throttled", newWorker: readyWith(&countingParser{}, clock), claimReplies: []claimReply{claimErrorReply(stubCallFailure(claimOperation, CallFailureKindThrottled))}, wantOperations: []JobServiceOperation{claimOperation}, wantError: true},
		{name: "ready, claim times out and then succeeds with the same token", newWorker: readyWith(&stateTestParser{result: workerTwoPhotoResult}, clock), claimReplies: []claimReply{claimErrorReply(stubCallFailure(claimOperation, CallFailureKindTimeout)), claimedReply(claimed)}, wantOperations: []JobServiceOperation{claimOperation, claimOperation, JobServiceOperationComplete}, wantComplete: true, wantSummaryStatus: "completed"},
		{name: "ready, claim fails with a function error on both calls with the same token", newWorker: readyWith(&countingParser{}, clock), claimReplies: []claimReply{claimErrorReply(stubCallFailure(claimOperation, CallFailureKindFunctionError))}, wantOperations: []JobServiceOperation{claimOperation, claimOperation}, wantError: true},
		{name: "permanently invalid parser, claim succeeds", newWorker: func(_ *testing.T, jobService *fakeJobService, logger *slog.Logger) *Worker {
			return workerWithProductionParser(jobService, clock, nil, errors.New("缺少 AI 設定"), WithWorkerLogger(logger))
		}, claimReplies: []claimReply{claimedReply(claimed)}, wantOperations: []JobServiceOperation{claimOperation, JobServiceOperationFail}, wantFailMessage: wantParserUnavailableMessage, wantSummaryStatus: "failed"},
		{name: "transient secret read failure, claim is not called", newWorker: func(t *testing.T, jobService *fakeJobService, logger *slog.Logger) *Worker {
			getter := &fakeSecretGetter{err: errors.New(reloadTestThrottledMessage)}
			return newWorkerAfterFailedSecretRead(t, jobService, clock, getter, &countingParser{}, WithWorkerLogger(logger))
		}, wantError: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			logger, logs := newCapturedLogs()
			jobService := newFakeJobService(t)
			jobService.claimReplies = testCase.claimReplies
			worker := testCase.newWorker(t, jobService, logger)

			err := worker.Handle(makeWorkerContext(), workerEventFor(pending.JobID))
			if testCase.wantError != (err != nil) {
				t.Fatalf("worker 結束時有沒有回傳錯誤不符：wantError=%t err=%v", testCase.wantError, err)
			}
			requireOperations(t, jobService, testCase.wantOperations...)
			if len(testCase.wantOperations) > 0 {
				token := requireClaimTokens(t, jobService, pending.JobID)
				for _, call := range jobService.Calls() {
					if call.operation != JobServiceOperationClaim && call.claimToken != token {
						t.Fatalf("寫回結果應帶認領時的同一個認領代號：%+v", call)
					}
				}
			}
			switch {
			case testCase.wantComplete:
				completes := jobService.CallsOf(JobServiceOperationComplete)
				if len(completes) != 1 || completes[0].result == nil || !reflect.DeepEqual(*completes[0].result, workerTwoPhotoResult) {
					t.Fatalf("complete 應帶解析器回傳的兩張照片：%+v", completes)
				}
			case testCase.wantTimedOut:
				fails := jobService.CallsOf(JobServiceOperationFail)
				if len(fails) != 1 || !fails[0].timedOut || fails[0].result != nil {
					t.Fatalf("解析期限到了應送 fail 加 timed_out，不帶結果：%+v", fails)
				}
			case testCase.wantFailMessage != "":
				fails := jobService.CallsOf(JobServiceOperationFail)
				if len(fails) != 1 || fails[0].timedOut || fails[0].result == nil || !reflect.DeepEqual(fails[0].result.Errors, []string{testCase.wantFailMessage}) {
					t.Fatalf("fail 應只帶說明 %q：%+v", testCase.wantFailMessage, fails)
				}
			}
			summaries := recordsWithEvent(logs.records(t), "job_summary")
			if testCase.wantSummaryStatus == "" {
				if len(summaries) != 0 {
					t.Fatalf("這一列不應有任務合計紀錄：%s", logs.text())
				}
			} else {
				requireOneSummary(t, logs, pending.JobID, testCase.wantSummaryStatus)
			}
		})
	}
}

// TestDuplicateWorkerEventsOnlyEnterParserOnce 驗證兩個相同的背景事件同時到達時，各自以新的認領代號呼叫 claim，
// 任務服務只讓一個事件認領成功 (另一個得到 already_claimed)：只有認領成功的事件啟動解析並送 complete，
// 得到 already_claimed 的事件不送 complete 也不送 fail，兩個事件都正常結束。
// spectra-scenario: backend-ai-photo-parser / Retry after the acceptance response is lost
// spectra-scenario: backend-ai-photo-parser / Retain a published index mapping on worker retry
// spectra-scenario: photo-jobs / Do not extract a job again for a repeated worker event
// spectra-scenario: photo-jobs / Do not extract a job again for a repeated worker event / Repeated worker events
func TestDuplicateWorkerEventsOnlyEnterParserOnce(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	jobService := newFakeJobService(t)
	// 先到的 claim 認領成功，後到的得到 already_claimed。
	jobService.claimReplies = []claimReply{
		claimedReply(claimedJobOf(pending, pending.CreatedAt+30)),
		claimErrorReply(stubRuleError(JobServiceOperationClaim, JobServiceErrorCodeAlreadyClaimed)),
	}
	parser := &countingParser{}
	worker := NewWorker(jobService, parser, fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()})

	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			results <- worker.Handle(makeWorkerContext(), workerEventFor(pending.JobID))
		}()
	}
	close(start)
	var successfulEvents int
	for range 2 {
		err := <-results
		if err != nil {
			t.Fatalf("背景事件處理失敗：%v", err)
		}
		successfulEvents++
	}
	if parser.calls.Load() != 1 || successfulEvents != 2 {
		t.Fatalf("重複背景事件應最多解析一次並成功收斂：calls=%d successful=%d", parser.calls.Load(), successfulEvents)
	}
	claims := jobService.CallsOf(JobServiceOperationClaim)
	if len(claims) != 2 || claims[0].claimToken == claims[1].claimToken {
		t.Fatalf("兩個事件應各自以不同的認領代號呼叫 claim：%+v", claims)
	}
	completes := jobService.CallsOf(JobServiceOperationComplete)
	if len(completes) != 1 || completes[0].claimToken != claims[0].claimToken {
		t.Fatalf("只有認領成功的事件送 complete，並帶它的認領代號：claims=%+v completes=%+v", claims, completes)
	}
	if fails := jobService.CallsOf(JobServiceOperationFail); len(fails) != 0 {
		t.Fatalf("得到 already_claimed 的事件不應送 fail：%+v", fails)
	}
	expectedResult := JobResult{
		TotalImages:         1,
		SuccessfulDownloads: 1,
		FailureDownloads:    0,
		ImageURLs:           []string{"https://blogfiles.pstatic.net/fixture/parser-substitute.jpg?type=w3840"},
		Errors:              []string{},
		ElapsedTime:         1.25,
	}
	if completes[0].result == nil || !reflect.DeepEqual(*completes[0].result, expectedResult) {
		t.Fatalf("解析結果應原樣送出：%+v", completes[0].result)
	}
}

// TestWorkerClaimsWithNewLowercaseTokenAndLambdaRequestID 驗證 worker 每處理一個事件，就產生新的隨機小寫 UUID 認領代號，
// claim 帶任務 ID 與這次 Lambda 呼叫的 request id；同一個任務的兩個事件 (例如 Lambda 重送) 用不同的代號。
// spectra-scenario: backend-ai-photo-parser / Run a worker through the job service
func TestWorkerClaimsWithNewLowercaseTokenAndLambdaRequestID(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	harness := newWorkerHarness(t, &countingParser{}, fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}, claimedJobOf(pending, pending.CreatedAt+30))

	for range 2 {
		if err := harness.handle(pending.JobID); err != nil {
			t.Fatalf("worker 應完成事件：%v", err)
		}
	}
	claims := harness.jobService.CallsOf(JobServiceOperationClaim)
	if len(claims) != 2 {
		t.Fatalf("兩個事件應各呼叫一次 claim：%+v", claims)
	}
	for _, claim := range claims {
		if claim.jobID != pending.JobID || claim.requestID != workerTestRequestID || !lowercaseUUIDPattern.MatchString(claim.claimToken) {
			t.Fatalf("claim 應帶任務 ID、Lambda request id 與小寫 UUID 認領代號：%+v", claim)
		}
	}
	if claims[0].claimToken == claims[1].claimToken {
		t.Fatalf("每個事件都應產生新的認領代號：%q", claims[0].claimToken)
	}
}

// TestWorkerReturnsErrorWithoutLambdaRequestID 驗證背景事件的 context 沒有 Lambda request id 時，worker 回傳 ErrLambdaRequestIDMissing，
// 不呼叫任務服務，也不呼叫解析器。
func TestWorkerReturnsErrorWithoutLambdaRequestID(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	parser := &countingParser{}
	harness := newWorkerHarness(t, parser, fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}, claimedJobOf(pending, pending.CreatedAt+30))

	err := harness.worker.Handle(context.Background(), workerEventFor(pending.JobID))
	if !errors.Is(err, ErrLambdaRequestIDMissing) || harness.jobService.CallCount() != 0 || parser.calls.Load() != 0 {
		t.Fatalf("沒有 Lambda request id 時應回傳錯誤且不呼叫任務服務或解析器：err=%v calls=%d parser=%d", err, harness.jobService.CallCount(), parser.calls.Load())
	}
}

// TestWorkerRepeatsClaimWithSameTokenAfterUnknownOutcome 驗證 claim 的結果不明 (被節流以外的呼叫失敗：逾時、連線錯誤、函式錯誤、
// 回應形狀不對、回應不是 JSON 物件) 時，worker 以同一個認領代號再呼叫一次：再呼叫一次成功就繼續處理並以同一個代號送 complete；
// 再呼叫一次仍失敗就回傳錯誤，讓 Lambda 重送事件，不解析。
// spectra-scenario: backend-ai-photo-parser / Run a worker through the job service
func TestWorkerRepeatsClaimWithSameTokenAfterUnknownOutcome(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	claimed := claimedJobOf(pending, pending.CreatedAt+30)
	kinds := []CallFailureKind{CallFailureKindTimeout, CallFailureKindConnection, CallFailureKindFunctionError, CallFailureKindMalformedResponse, CallFailureKindNotJSONObject}
	for _, kind := range kinds {
		t.Run(string(kind)+" then success", func(t *testing.T) {
			parser := &countingParser{}
			harness := newWorkerHarness(t, parser, fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}, claimed)
			harness.jobService.claimReplies = []claimReply{claimErrorReply(stubCallFailure(JobServiceOperationClaim, kind)), claimedReply(claimed)}

			if err := harness.handle(pending.JobID); err != nil {
				t.Fatalf("再呼叫一次成功就應完成事件：%v", err)
			}
			requireOperations(t, harness.jobService, JobServiceOperationClaim, JobServiceOperationClaim, JobServiceOperationComplete)
			token := requireClaimTokens(t, harness.jobService, pending.JobID)
			if complete := harness.jobService.CallsOf(JobServiceOperationComplete)[0]; complete.claimToken != token {
				t.Fatalf("complete 應帶認領時的同一個認領代號：%+v", complete)
			}
			if parser.calls.Load() != 1 {
				t.Fatalf("認領成功後應解析一次：%d", parser.calls.Load())
			}
		})
		t.Run(string(kind)+" twice", func(t *testing.T) {
			parser := &countingParser{}
			harness := newWorkerHarness(t, parser, fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}, claimed)
			harness.jobService.claimReplies = []claimReply{claimErrorReply(stubCallFailure(JobServiceOperationClaim, kind))}

			err := harness.handle(pending.JobID)
			var callFailure *JobServiceCallFailure
			if !errors.As(err, &callFailure) || callFailure.Kind != kind {
				t.Fatalf("再呼叫一次仍失敗應回傳呼叫失敗的錯誤：%v", err)
			}
			requireOperations(t, harness.jobService, JobServiceOperationClaim, JobServiceOperationClaim)
			requireClaimTokens(t, harness.jobService, pending.JobID)
			if parser.calls.Load() != 0 {
				t.Fatalf("沒有認領成功不可解析：%d", parser.calls.Load())
			}
		})
	}
}

// TestWorkerDoesNotRepeatThrottledClaim 驗證 claim 被節流時 (這次呼叫沒有執行)，worker 不再呼叫第二次，直接回傳錯誤，讓 Lambda 重送事件。
// spectra-scenario: backend-ai-photo-parser / Run a worker through the job service
func TestWorkerDoesNotRepeatThrottledClaim(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	parser := &countingParser{}
	harness := newWorkerHarness(t, parser, fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}, claimedJobOf(pending, pending.CreatedAt+30))
	harness.jobService.claimReplies = []claimReply{claimErrorReply(stubCallFailure(JobServiceOperationClaim, CallFailureKindThrottled))}

	err := harness.handle(pending.JobID)
	var callFailure *JobServiceCallFailure
	if !errors.As(err, &callFailure) || callFailure.Kind != CallFailureKindThrottled {
		t.Fatalf("被節流應回傳錯誤：%v", err)
	}
	requireOperations(t, harness.jobService, JobServiceOperationClaim)
	if parser.calls.Load() != 0 {
		t.Fatalf("被節流不可解析：%d", parser.calls.Load())
	}
}

// TestWorkerEndsOrFailsByClaimRuleError 驗證 claim 回規則錯誤時 worker 的處理：already_claimed、not_processing (任何已保存的狀態)、
// not_found 結束且不回傳錯誤，不解析，也不寫回任何結果，不寫合計紀錄；expired 另記一筆狀態為 failed 的合計紀錄；
// 其他代號 (conflict、unavailable、malformed、bad_request、claim_mismatch) 回傳錯誤，讓 Lambda 重送事件，而且不再呼叫第二次。
// spectra-scenario: backend-ai-photo-parser / Run a worker through the job service
func TestWorkerEndsOrFailsByClaimRuleError(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	claim := JobServiceOperationClaim
	completedStatus := "completed"
	failedStatus := "failed"
	cases := []struct {
		// name 是子測試名稱，說明 claim 回的規則錯誤。
		name string
		// err 是任務服務對 claim 回的規則錯誤。
		err error
		// wantError 為 true 時，預期 worker 回傳錯誤。
		wantError bool
		// wantSummary 為 true 時，預期有一筆狀態為 failed 的合計紀錄。
		wantSummary bool
	}{
		{name: "already_claimed", err: stubRuleError(claim, JobServiceErrorCodeAlreadyClaimed)},
		{name: "not_processing completed", err: &JobServiceRuleError{Operation: claim, Code: JobServiceErrorCodeNotProcessing, Status: &completedStatus}},
		{name: "not_processing failed", err: &JobServiceRuleError{Operation: claim, Code: JobServiceErrorCodeNotProcessing, Status: &failedStatus}},
		{name: "not_processing with an unknown status", err: &JobServiceRuleError{Operation: claim, Code: JobServiceErrorCodeNotProcessing}},
		{name: "not_found", err: stubRuleError(claim, JobServiceErrorCodeNotFound)},
		{name: "expired", err: stubRuleError(claim, JobServiceErrorCodeExpired), wantSummary: true},
		{name: "conflict", err: stubConflictError(claim, ConflictFieldParser), wantError: true},
		{name: "unavailable", err: stubRuleError(claim, JobServiceErrorCodeUnavailable), wantError: true},
		{name: "malformed", err: stubRuleError(claim, JobServiceErrorCodeMalformed), wantError: true},
		{name: "bad_request", err: stubRuleError(claim, JobServiceErrorCodeBadRequest), wantError: true},
		{name: "claim_mismatch", err: stubRuleError(claim, JobServiceErrorCodeClaimMismatch), wantError: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			parser := &countingParser{}
			harness := newWorkerHarness(t, parser, fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}, claimedJobOf(pending, pending.CreatedAt+30))
			harness.jobService.claimReplies = []claimReply{claimErrorReply(testCase.err)}

			err := harness.handle(pending.JobID)
			if testCase.wantError != (err != nil) {
				t.Fatalf("worker 結束時有沒有回傳錯誤不符：wantError=%t err=%v", testCase.wantError, err)
			}
			requireOperations(t, harness.jobService, claim)
			if parser.calls.Load() != 0 {
				t.Fatalf("沒有認領成功不可解析：%d", parser.calls.Load())
			}
			summaries := recordsWithEvent(harness.logs.records(t), "job_summary")
			if testCase.wantSummary {
				requireOneSummary(t, harness.logs, pending.JobID, "failed")
			} else if len(summaries) != 0 {
				t.Fatalf("不應有任務合計紀錄：%s", harness.logs.text())
			}
		})
	}
}

// TestWorkerReturnsErrorAndNoSummaryWhenResultCannotBeSent 驗證 complete 或 fail 送出失敗 (被節流、呼叫失敗、規則錯誤) 時，
// worker 回傳錯誤，讓 Lambda 重送事件，而且不寫任務合計紀錄 (合計紀錄只在送出成功之後才寫)。
// spectra-scenario: backend-ai-photo-parser / Run a worker through the job service
func TestWorkerReturnsErrorAndNoSummaryWhenResultCannotBeSent(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	claimed := claimedJobOf(pending, pending.CreatedAt+30)
	clock := fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}
	cases := []struct {
		// name 是子測試名稱，說明哪個寫回操作送出失敗。
		name string
		// parser 是解析器替身，決定 worker 送 complete (成功) 還是 fail (失敗)。
		parser PhotoParser
		// configure 設定任務服務替身寫回操作的失敗。
		configure func(jobService *fakeJobService)
		// wantOperation 是預期送出失敗的寫回操作。
		wantOperation JobServiceOperation
	}{
		{name: "complete is throttled", parser: &countingParser{}, configure: func(jobService *fakeJobService) {
			jobService.completeReplies = []error{stubCallFailure(JobServiceOperationComplete, CallFailureKindThrottled)}
		}, wantOperation: JobServiceOperationComplete},
		{name: "complete fails to invoke", parser: &countingParser{}, configure: func(jobService *fakeJobService) {
			jobService.completeReplies = []error{stubCallFailure(JobServiceOperationComplete, CallFailureKindInvokeError)}
		}, wantOperation: JobServiceOperationComplete},
		{name: "fail after a parse error fails to invoke", parser: errorReturningParser{err: errArticleRead}, configure: func(jobService *fakeJobService) {
			jobService.failReplies = []error{stubCallFailure(JobServiceOperationFail, CallFailureKindConnection)}
		}, wantOperation: JobServiceOperationFail},
		{name: "fail after the deadline fails to invoke", parser: errorReturningParser{err: errExtractionDeadline}, configure: func(jobService *fakeJobService) {
			jobService.failReplies = []error{stubCallFailure(JobServiceOperationFail, CallFailureKindTimeout)}
		}, wantOperation: JobServiceOperationFail},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			harness := newWorkerHarness(t, testCase.parser, clock, claimed)
			testCase.configure(harness.jobService)

			err := harness.handle(pending.JobID)
			var callFailure *JobServiceCallFailure
			if !errors.As(err, &callFailure) || callFailure.Operation != testCase.wantOperation {
				t.Fatalf("送出失敗時 worker 應回傳錯誤：%v", err)
			}
			if summaries := recordsWithEvent(harness.logs.records(t), "job_summary"); len(summaries) != 0 {
				t.Fatalf("送出失敗時不應寫任務合計紀錄：%s", harness.logs.text())
			}
		})
	}
}

// TestWorkerFailsJobWhenClaimedArticleURLIsNotNormalized 驗證認領回來的文章網址不是 NormalizeBlogURL 的結果 (只有資料被改壞時才會發生) 時，
// worker 不解析，送 fail，結果只有通用的失敗說明，不含網址；另寫一筆 error 等級的 parse_failed，分類是 article_url_invalid，紀錄也不含網址。
// spectra-scenario: backend-ai-photo-parser / Run a worker through the job service
// spectra-scenario: backend-ai-photo-parser / Record a claimed job whose article URL is not normalized
func TestWorkerFailsJobWhenClaimedArticleURLIsNotNormalized(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	for _, blogURL := range []string{"https://m.blog.naver.com/fixture-user/225000000001", "https://example.com/not-a-naver-article", ""} {
		t.Run(blogURL, func(t *testing.T) {
			claimed := claimedJobOf(pending, pending.CreatedAt+30)
			claimed.BlogURL = blogURL
			parser := &countingParser{}
			harness := newWorkerHarness(t, parser, fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}, claimed)

			if err := harness.handle(pending.JobID); err != nil {
				t.Fatalf("網址被改壞時 worker 應送 fail 後完成事件：%v", err)
			}
			requireOperations(t, harness.jobService, JobServiceOperationClaim, JobServiceOperationFail)
			fail := harness.jobService.CallsOf(JobServiceOperationFail)[0]
			if parser.calls.Load() != 0 || fail.timedOut || fail.result == nil || !reflect.DeepEqual(fail.result.Errors, []string{wantFailedFallbackMessage}) {
				t.Fatalf("應不解析並送出通用的失敗說明：parser=%d fail=%+v", parser.calls.Load(), fail)
			}
			requireOneParseFailureRecord(t, harness.logs, pending.JobID, "article_url_invalid", "ERROR")
			requireOneSummary(t, harness.logs, pending.JobID, "failed")
			if blogURL != "" {
				requireNoSecretsInLogs(t, harness.logs, blogURL)
			}
		})
	}
}

// eventOperationBody 是送往任務服務的非同步請求內容中，測試用來判斷操作的欄位。
type eventOperationBody struct {
	// Operation 是請求的操作名稱 (JSON 欄位 op)。
	Operation string `json:"op"`
	// Result 是請求帶的結果原文；沒有結果時是空的 (JSON 欄位 result)。
	Result json.RawMessage `json:"result"`
}

// oversizedResultCase 是 256 KiB 分界測試的一列：結果的請求內容比上限多或少幾個位元組，以及預期送出的操作。
type oversizedResultCase struct {
	// name 是子測試名稱。
	name string
	// extraBytes 是 complete 的請求內容比 256 KiB (262144 位元組) 多幾個位元組 (0 代表剛好等於上限)。
	extraBytes int
	// wantOperation 是預期送往任務服務的非同步操作：complete 或 fail。
	wantOperation JobServiceOperation
}

// TestWorkerSendsFailWhenCompleteRequestIsLargerThan256KiB 驗證 complete 的請求內容 (實際送出的 JSON) 剛好 256 KiB 時仍送 complete，
// 多 1 個位元組就改送 fail，說明是 resultTooLargeMessage，並寫一筆 result_too_large 紀錄 (帶任務 ID、照片數量與大小上限)；
// 兩種情況事件都正常結束，任務合計紀錄的狀態分別是 completed 與 failed。這個測試用真正的任務服務客戶端接 Lambda 用戶端替身，
// 才看得到實際送出的請求內容；沒有送出的 complete 記一筆 warn 的 job_service_call，改送的 fail 記一筆 info。
// spectra-scenario: backend-ai-photo-parser / Run a worker through the job service
// spectra-scenario: backend-ai-photo-parser / Record a result too large to send as a warning
func TestWorkerSendsFailWhenCompleteRequestIsLargerThan256KiB(t *testing.T) {
	// maxRequestBytes 是非同步呼叫的請求大小上限 256 KiB，以位元組計。
	const maxRequestBytes = 262144
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	claimed := claimedJobOf(pending, pending.CreatedAt+30)
	claimedJSON, err := json.Marshal(claimed)
	if err != nil {
		t.Fatalf("組出認領回應失敗：%v", err)
	}
	claimResponse := fmt.Sprintf(`{"ok":true,"job":%s}`, claimedJSON)
	// resultWithPadding 組出 worker 會送的結果：一張照片，照片網址帶 padding 個多餘字元，用來調整請求內容的大小。
	resultWithPadding := func(padding int) JobResult {
		photoURL := "https://blogfiles.pstatic.net/" + strings.Repeat("a", padding)
		return JobResult{TotalImages: 1, SuccessfulDownloads: 1, ImageURLs: []string{photoURL}, Errors: []string{}, ElapsedTime: 1}
	}
	// requestSize 算出照片網址帶 padding 個多餘字元時，complete 請求內容的位元組數：認領代號固定是 36 個字元，所以不論實際代號為何，大小都相同。
	requestSize := func(padding int) int {
		encoded, err := json.Marshal(jobServiceCompleteRequest{
			Operation:  JobServiceOperationComplete,
			JobID:      pending.JobID,
			ClaimToken: strings.Repeat("0", 36),
			Result:     normalizeJobResult(resultWithPadding(padding)),
		})
		if err != nil {
			t.Fatalf("計算請求大小失敗：%v", err)
		}
		return len(encoded)
	}
	exactPadding := maxRequestBytes - requestSize(0)
	if requestSize(exactPadding) != maxRequestBytes {
		t.Fatalf("測試的 padding 應讓請求內容剛好是 %d 位元組：%d", maxRequestBytes, requestSize(exactPadding))
	}
	cases := []oversizedResultCase{
		{name: "exactly 256 KiB", extraBytes: 0, wantOperation: JobServiceOperationComplete},
		{name: "one byte over", extraBytes: 1, wantOperation: JobServiceOperationFail},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			parser := &stateTestParser{result: resultWithPadding(exactPadding + testCase.extraBytes)}
			logger, logs := newCapturedLogs()
			lambda := newFakeJobServiceLambda(func(_ context.Context, input *lambdaapi.InvokeInput) (*lambdaapi.InvokeOutput, error) {
				if input.InvocationType == lambdatypes.InvocationTypeEvent {
					return &lambdaapi.InvokeOutput{StatusCode: http.StatusAccepted}, nil
				}
				return &lambdaapi.InvokeOutput{StatusCode: http.StatusOK, Payload: []byte(claimResponse)}, nil
			})
			client, clientErr := NewLambdaJobServiceClient(lambda, testJobServiceFunctionARN, WithJobServiceLogger(logger))
			if clientErr != nil {
				t.Fatalf("建立任務服務客戶端失敗：%v", clientErr)
			}
			worker := NewWorker(client, parser, fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}, WithWorkerLogger(logger))

			if handleErr := worker.Handle(makeWorkerContext(), workerEventFor(pending.JobID)); handleErr != nil {
				t.Fatalf("worker 應正常完成事件：%v", handleErr)
			}
			events := make([]jobServiceInvokeRecord, 0)
			for _, record := range lambda.records {
				if record.input.InvocationType == lambdatypes.InvocationTypeEvent {
					events = append(events, record)
				}
			}
			if len(events) != 1 {
				t.Fatalf("應剛好送出一個非同步請求：%d", len(events))
			}
			var body eventOperationBody
			if decodeErr := json.Unmarshal(events[0].input.Payload, &body); decodeErr != nil {
				t.Fatalf("解析送出的請求失敗：%v", decodeErr)
			}
			if body.Operation != string(testCase.wantOperation) {
				t.Fatalf("送出的操作不符：got=%q want=%q", body.Operation, testCase.wantOperation)
			}
			if testCase.wantOperation == JobServiceOperationComplete {
				if len(events[0].input.Payload) != maxRequestBytes {
					t.Fatalf("complete 的請求內容應剛好等於上限：%d", len(events[0].input.Payload))
				}
				requireOneSummary(t, logs, pending.JobID, "completed")
				if tooLarge := recordsWithEvent(logs.records(t), "result_too_large"); len(tooLarge) != 0 {
					t.Fatalf("剛好等於上限不應寫 result_too_large：%s", logs.text())
				}
				return
			}
			var failed JobResult
			if decodeErr := json.Unmarshal(body.Result, &failed); decodeErr != nil || !reflect.DeepEqual(failed.Errors, []string{wantResultTooLargeMessage}) || len(failed.ImageURLs) != 0 {
				t.Fatalf("fail 應只帶超過大小上限的說明：result=%s err=%v", body.Result, decodeErr)
			}
			requirePlainLanguage(t, failed.Errors[0])
			requireOneSummary(t, logs, pending.JobID, "failed")
			tooLarge := recordsWithEvent(logs.records(t), "result_too_large")
			if len(tooLarge) != 1 || tooLarge[0]["job_id"] != pending.JobID || tooLarge[0]["level"] != "WARN" ||
				numberField(t, tooLarge[0], "image_url_count") != 1 || numberField(t, tooLarge[0], "max_request_bytes") != maxRequestBytes {
				t.Fatalf("應記錄一筆帶任務 ID、照片數量與大小上限的 warn 紀錄：%s", logs.text())
			}
			// 依呼叫順序：認領成功、沒有送出的 complete、改送的 fail
			calls := make([]string, 0)
			for _, record := range recordsWithEvent(logs.records(t), "job_service_call") {
				calls = append(calls, fmt.Sprintf("%v %v %v", record["op"], record["outcome"], record["level"]))
			}
			if want := []string{"claim ok INFO", "complete request_too_large WARN", "fail queued INFO"}; !reflect.DeepEqual(calls, want) {
				t.Fatalf("任務服務呼叫的紀錄不符：got=%v want=%v", calls, want)
			}
			requireNoSecretsInLogs(t, logs, strings.Repeat("a", 64))
		})
	}
}

// TestWorkerStoredErrorMessagesArePlainLanguage 驗證 worker 送給任務服務保存、會顯示給使用者的固定說明 (解析器不可用、結果太大、網址被改壞時的通用說明)，
// 文字符合預期、而且不含任何內部用語；逾時說明由任務服務寫入，worker 不再保留副本。
func TestWorkerStoredErrorMessagesArePlainLanguage(t *testing.T) {
	cases := []struct {
		// name 是子測試名稱，說明這個案例的說明用在哪裡。
		name string
		// got 是 worker 實際使用的說明。
		got string
		// want 是預期保存的說明文字。
		want string
	}{
		{name: "parser unavailable", got: parserUnavailableMessage, want: wantParserUnavailableMessage},
		{name: "result too large", got: resultTooLargeMessage, want: wantResultTooLargeMessage},
		{name: "claimed article URL is not normalized", got: failedJobFallbackMessage, want: wantFailedFallbackMessage},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if testCase.got != testCase.want {
				t.Fatalf("說明文字應符合預期：預期 %q，實際 %q", testCase.want, testCase.got)
			}
			requirePlainLanguage(t, testCase.got)
		})
	}
}

// TestWorkerFailsClaimedJobWhenParserSetupIsPermanentlyInvalid 驗證解析器的設定永久有誤 (這裡是模型名稱格式錯誤) 而不可用時，
// worker 先認領任務，再送 fail 並帶固定的白話說明，不解析；說明不含設定錯誤內容，紀錄只留分類並寫一筆合計紀錄；
// 之後重複的事件 claim 回 not_processing，不再送 fail，也不再寫紀錄。
// spectra-scenario: backend-ai-photo-parser / Fail a delivered job when the parser is unavailable
func TestWorkerFailsClaimedJobWhenParserSetupIsPermanentlyInvalid(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	// 測試用的假金鑰字樣，用來確認設定錯誤的內部內容不會寫進給使用者看的文字。
	const leakedSetupText = "sk-fixture-secret-value"
	failedStatus := "failed"
	logger, logs := newCapturedLogs()
	jobService := newFakeJobService(t)
	jobService.claimReplies = []claimReply{
		claimedReply(claimedJobOf(pending, pending.CreatedAt+30)),
		claimErrorReply(&JobServiceRuleError{Operation: JobServiceOperationClaim, Code: JobServiceErrorCodeNotProcessing, Status: &failedStatus}),
	}
	permanentErr := newParserSetupError(setupCategoryInvalidModel, "設定錯誤："+leakedSetupText)
	worker := workerWithProductionParser(jobService, fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}, nil, permanentErr, WithWorkerLogger(logger))

	if err := worker.Handle(makeWorkerContext(), workerEventFor(pending.JobID)); err != nil {
		t.Fatalf("解析器不可用時應認領任務並送 fail 後完成事件：%v", err)
	}
	requireOperations(t, jobService, JobServiceOperationClaim, JobServiceOperationFail)
	token := requireClaimTokens(t, jobService, pending.JobID)
	fail := jobService.CallsOf(JobServiceOperationFail)[0]
	if fail.claimToken != token || fail.timedOut || fail.result == nil {
		t.Fatalf("fail 應帶認領時的認領代號與結果：%+v", fail)
	}
	result := fail.result
	if len(result.Errors) != 1 || result.TotalImages != 0 || result.SuccessfulDownloads != 0 || result.FailureDownloads != 0 || len(result.ImageURLs) != 0 {
		t.Fatalf("fail 應只帶一則說明且不含照片：%+v", result)
	}
	if strings.Contains(result.Errors[0], leakedSetupText) {
		t.Fatalf("給使用者看的錯誤說明不可含設定錯誤內容：%q", result.Errors[0])
	}
	if result.Errors[0] != wantParserUnavailableMessage {
		t.Fatalf("解析器不可用的任務應送出白話說明：預期 %q，實際 %q", wantParserUnavailableMessage, result.Errors[0])
	}
	requirePlainLanguage(t, result.Errors[0])
	// 紀錄只含設定錯誤的分類，不含設定錯誤的內容。
	unavailable := recordsWithEvent(logs.records(t), "parser_unavailable")
	if len(unavailable) == 1 && (unavailable[0]["level"] != "ERROR" || unavailable[0]["msg"] != parserUnavailableFailedMessage) {
		t.Errorf("設定錯誤的紀錄應為 error 且說明任務將改為失敗：level=%v msg=%v", unavailable[0]["level"], unavailable[0]["msg"])
	}
	if len(unavailable) != 1 || unavailable[0]["job_id"] != pending.JobID || unavailable[0]["config_error"] != "invalid_model" {
		t.Fatalf("應記錄一筆帶任務 ID 與設定錯誤分類的紀錄：%s", logs.text())
	}
	requireOneSummary(t, logs, pending.JobID, "failed")
	requireNoSecretsInLogs(t, logs, leakedSetupText)
	recordCount := len(logs.records(t))

	// 重複事件的 claim 得到 not_processing 就結束：不再送 fail，也不再重複寫紀錄。
	if err := worker.Handle(makeWorkerContext(), workerEventFor(pending.JobID)); err != nil {
		t.Fatalf("重複事件應直接完成：%v", err)
	}
	requireOperations(t, jobService, JobServiceOperationClaim, JobServiceOperationFail, JobServiceOperationClaim)
	if got := len(logs.records(t)); got != recordCount {
		t.Fatalf("重複事件不應再寫紀錄：before=%d after=%d", recordCount, got)
	}
}

// TestWorkerRecordsConfigurationErrorCategoryWhenParserUnavailable 驗證解析器因永久性設定錯誤而不可用時，
// worker 認領任務後送 fail，紀錄會依設定錯誤的種類寫入對應分類 (缺少金鑰、模型名稱格式錯誤、圖片主機未核准、secret 內容格式錯誤、沒有分類、沒有解析器)。
// spectra-scenario: backend-ai-photo-parser / Fail a delivered job when the parser is unavailable
func TestWorkerRecordsConfigurationErrorCategoryWhenParserUnavailable(t *testing.T) {
	_, missingKeyErr := validatePhotoParserSettings("", "claude-sonnet-5-5", "postfiles.pstatic.net")
	_, invalidModelErr := validatePhotoParserSettings("test-key", "invalid model", "postfiles.pstatic.net")
	_, invalidHostsErr := validatePhotoParserSettings("test-key", "claude-sonnet-5-5", "attacker.example")
	secretInvalidErr := newParserSetupError(setupCategorySecretInvalid, secretInvalidMessage)
	cases := []struct {
		// name 是子測試名稱，說明這個案例的設定錯誤情境。
		name string
		// setupErr 是解析器初始化時的設定錯誤；nil 代表沒有設定錯誤。
		setupErr error
		// wantCategory 是預期寫進紀錄 config_error 欄位的設定錯誤分類。
		wantCategory string
	}{
		{name: "缺少金鑰", setupErr: missingKeyErr, wantCategory: "missing_api_key"},
		{name: "模型名稱格式錯誤", setupErr: invalidModelErr, wantCategory: "invalid_model"},
		{name: "圖片主機未核准", setupErr: invalidHostsErr, wantCategory: "invalid_image_hosts"},
		{name: "secret 內容格式錯誤", setupErr: secretInvalidErr, wantCategory: "secret_invalid"},
		{name: "設定錯誤沒有分類", setupErr: errors.New("缺少 AI 設定"), wantCategory: "unknown"},
		{name: "沒有解析器也沒有設定錯誤", setupErr: nil, wantCategory: "parser_missing"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			pending := loadAIPhotoJobFixtures(t)["new_pending"]
			logger, logs := newCapturedLogs()
			jobService := newFakeJobService(t)
			jobService.claimReplies = []claimReply{claimedReply(claimedJobOf(pending, pending.CreatedAt+30))}
			worker := workerWithProductionParser(jobService, fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}, nil, testCase.setupErr, WithWorkerLogger(logger))

			if err := worker.Handle(makeWorkerContext(), workerEventFor(pending.JobID)); err != nil {
				t.Fatalf("解析器不可用時應認領任務並送 fail 後完成事件：%v", err)
			}
			requireOperations(t, jobService, JobServiceOperationClaim, JobServiceOperationFail)
			unavailable := recordsWithEvent(logs.records(t), "parser_unavailable")
			if len(unavailable) != 1 || unavailable[0]["job_id"] != pending.JobID || unavailable[0]["config_error"] != testCase.wantCategory {
				t.Fatalf("紀錄應帶任務 ID 與設定錯誤分類 %q：%s", testCase.wantCategory, logs.text())
			}
		})
	}
}

// TestWorkerFailsJobForPermanentSecretErrorWithoutRereading 驗證 secret 內容格式錯誤這類永久性設定錯誤，
// 即使 worker 有重讀函式、也已經過了冷卻時間，仍不會重讀：worker 認領任務後送 fail，紀錄帶永久性分類。
// spectra-scenario: backend-ai-photo-parser / Fail a delivered job when the parser is unavailable
func TestWorkerFailsJobForPermanentSecretErrorWithoutRereading(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	getter := &fakeSecretGetter{output: secretStringOutput(`{"OTHER_FIELD":"value"}`)}
	_, setupErr := newProductionPhotoParser(context.Background(), reloadTestEnv(), fixedSecretClient(getter))
	assertSetupError(t, setupErr, "secret_invalid")
	logger, logs := newCapturedLogs()
	jobService := newFakeJobService(t)
	jobService.claimReplies = []claimReply{claimedReply(claimedJobOf(pending, pending.CreatedAt+30))}
	clock := &advancingClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}
	loads := 0
	worker := workerWithProductionParser(jobService, clock, nil, setupErr, WithWorkerLogger(logger),
		WithParserReloader(func(context.Context) (PhotoParser, error) {
			loads++
			return &countingParser{}, nil
		}))
	clock.Advance(reloadTestFarFuture)

	if err := worker.Handle(makeWorkerContext(), workerEventFor(pending.JobID)); err != nil {
		t.Fatalf("永久性設定錯誤應認領任務並送 fail 後完成事件：%v", err)
	}
	requireOperations(t, jobService, JobServiceOperationClaim, JobServiceOperationFail)
	unavailable := recordsWithEvent(logs.records(t), "parser_unavailable")
	if len(unavailable) != 1 || unavailable[0]["job_id"] != pending.JobID || unavailable[0]["config_error"] != "secret_invalid" {
		t.Fatalf("紀錄應帶任務 ID 與永久性設定錯誤分類：%s", logs.text())
	}
	requireOneSummary(t, logs, pending.JobID, "failed")
	if loads != 0 || getter.calls != 1 {
		t.Fatalf("永久性設定錯誤不應重讀：loads=%d secret 讀取次數=%d", loads, getter.calls)
	}
}

// TestWorkerRedeliversJobAfterTransientSecretReadFailure 驗證啟動時讀取 secret 暫時失敗時，收到背景事件的 worker：
// 不呼叫任務服務、回傳錯誤讓 Lambda 重送、紀錄帶暫時性分類且不含底層錯誤；
// 冷卻時間內重送的事件不會重讀 secret；冷卻時間過後 secret 恢復，重送的事件重讀成功，worker 認領任務並完成解析。
// spectra-scenario: backend-ai-photo-parser / Redeliver a job after a transient secret read failure
func TestWorkerRedeliversJobAfterTransientSecretReadFailure(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	jobService := newFakeJobService(t)
	jobService.claimReplies = []claimReply{claimedReply(claimedJobOf(pending, pending.CreatedAt+30))}
	getter := &fakeSecretGetter{err: errors.New(reloadTestThrottledMessage)}
	clock := &advancingClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}
	logger, logs := newCapturedLogs()
	parser := &countingParser{}
	worker := newWorkerAfterFailedSecretRead(t, jobService, clock, getter, parser, WithWorkerLogger(logger))

	// 第一次送達：secret 仍讀不到，worker 不呼叫任務服務，回傳錯誤讓 Lambda 重送。
	handleErr := worker.Handle(makeWorkerContext(), workerEventFor(pending.JobID))
	if !errors.Is(handleErr, ErrParserUnavailable) {
		t.Fatalf("暫時讀不到 secret 時應回傳錯誤，讓 Lambda 重送背景事件：%v", handleErr)
	}
	if jobService.CallCount() != 0 {
		t.Fatalf("暫時讀不到 secret 時不應呼叫任務服務：%v", jobService.Operations())
	}
	unavailable := recordsWithEvent(logs.records(t), "parser_unavailable")
	if len(unavailable) != 1 || unavailable[0]["job_id"] != pending.JobID || unavailable[0]["config_error"] != "secret_read_failed" {
		t.Fatalf("紀錄應帶任務 ID 與暫時性分類 secret_read_failed：%s", logs.text())
	}
	// 任務沒有失敗，紀錄要說明「維持處理中、等待重送」，等級為 warn，不能寫成「將改為失敗」
	if unavailable[0]["level"] != "WARN" || unavailable[0]["msg"] != parserUnavailableRedeliverMessage {
		t.Fatalf("暫時性錯誤的紀錄應為 warn 且說明任務等待重送：level=%v msg=%v", unavailable[0]["level"], unavailable[0]["msg"])
	}
	if summaries := recordsWithEvent(logs.records(t), "job_summary"); len(summaries) != 0 {
		t.Fatalf("任務沒有進入終態，不應寫任務合計紀錄：%s", logs.text())
	}
	requireNoSecretsInLogs(t, logs, reloadTestThrottledMessage, testSecretAPIKey)
	if getter.calls != 1 || parser.calls.Load() != 0 {
		t.Fatalf("冷卻時間內不應重讀 secret，也不應啟動解析：secret 讀取次數=%d 解析次數=%d", getter.calls, parser.calls.Load())
	}

	// 冷卻時間過後 secret 恢復，重送的事件重讀成功，認領任務並完成解析。
	getter.err = nil
	getter.output = secretStringOutput(testSecretJSON)
	clock.Advance(reloadTestPastCooldown)
	if err := worker.Handle(makeWorkerContext(), workerEventFor(pending.JobID)); err != nil {
		t.Fatalf("secret 恢復後重送的事件應正常完成：%v", err)
	}
	if getter.calls != 2 || parser.calls.Load() != 1 {
		t.Fatalf("冷卻時間過後應重讀一次 secret 並解析一次：secret 讀取次數=%d 解析次數=%d", getter.calls, parser.calls.Load())
	}
	requireOperations(t, jobService, JobServiceOperationClaim, JobServiceOperationComplete)
}

// secret 讀取被拒絕測試用的預期值。這些值獨立寫在測試裡，不引用正式程式的常數，正式值被改動時測試才會發現落差。
const (
	// secretDeniedTestErrorCode 是模擬 Secrets Manager 拒絕讀取時回傳的 AWS 錯誤代碼。
	secretDeniedTestErrorCode = "AccessDeniedException"
	// secretDeniedTestLeakedRoleName 是模擬的角色名稱，只出現在 AWS 附帶的拒絕說明裡，紀錄與任務說明都不可出現它。
	secretDeniedTestLeakedRoleName = "leaked-role-name"
	// secretDeniedTestErrorMessage 是模擬 AWS 拒絕讀取時附帶的說明，內含角色名稱，用來確認這些細節不會外洩。
	secretDeniedTestErrorMessage = "User: arn:aws:sts::123456789012:assumed-role/" + secretDeniedTestLeakedRoleName + "/session is not authorized to perform: secretsmanager:GetSecretValue"
	// secretDeniedTestCategory 是預期寫進紀錄 config_error 欄位的永久性設定錯誤分類。
	secretDeniedTestCategory = "secret_inaccessible"
)

// TestWorkerFailsJobWhenSecretAccessDeniedWithoutRereading 驗證啟動時讀取 secret 被拒絕 (權限不足) 時：
// 就算之後 secret 已經讀得到、冷卻時間也已經過了，收到背景事件的 worker 仍不重讀 secret，
// 認領任務後送 fail，紀錄帶永久性分類 secret_inaccessible (error 等級)，也不回傳錯誤讓 Lambda 重送；
// 紀錄與送出的說明都不含 AWS 回傳的拒絕說明；之後重複送達的事件 claim 回 not_processing 就結束，一樣不重讀。
// spectra-scenario: backend-ai-photo-parser / Fail fast when the secret cannot be accessed
func TestWorkerFailsJobWhenSecretAccessDeniedWithoutRereading(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	failedStatus := "failed"
	jobService := newFakeJobService(t)
	jobService.claimReplies = []claimReply{
		claimedReply(claimedJobOf(pending, pending.CreatedAt+30)),
		claimErrorReply(&JobServiceRuleError{Operation: JobServiceOperationClaim, Code: JobServiceErrorCodeNotProcessing, Status: &failedStatus}),
	}
	getter := &fakeSecretGetter{err: &smithy.GenericAPIError{Code: secretDeniedTestErrorCode, Message: secretDeniedTestErrorMessage, Fault: smithy.FaultClient}}
	recovered := &countingParser{}
	load := secretReadLoader(reloadTestEnv(), getter, recovered)

	// 啟動時的讀取被拒絕：歸為永久性分類，錯誤文字不含 AWS 的拒絕說明。
	_, setupErr := load(context.Background())
	assertSetupError(t, setupErr, secretDeniedTestCategory, secretDeniedTestErrorMessage, secretDeniedTestLeakedRoleName)
	logger, logs := newCapturedLogs()
	clock := &advancingClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}
	worker := workerWithProductionParser(jobService, clock, nil, setupErr, WithWorkerLogger(logger), WithParserReloader(load))
	if getter.calls != 1 {
		t.Fatalf("啟動時應只讀取一次 secret：secret 讀取次數=%d", getter.calls)
	}

	// 權限已修好、secret 已讀得到，而且冷卻時間也過了：如果被當成暫時性錯誤，這時重讀就會成功。
	getter.err = nil
	getter.output = secretStringOutput(testSecretJSON)
	clock.Advance(reloadTestPastCooldown)

	if err := worker.Handle(makeWorkerContext(), workerEventFor(pending.JobID)); err != nil {
		t.Fatalf("永久性設定錯誤應認領任務並送 fail 後完成事件，不應讓 Lambda 重送：%v", err)
	}
	requireOperations(t, jobService, JobServiceOperationClaim, JobServiceOperationFail)
	fail := jobService.CallsOf(JobServiceOperationFail)[0]
	if fail.result == nil || len(fail.result.Errors) != 1 || fail.result.Errors[0] != wantParserUnavailableMessage {
		t.Fatalf("fail 應只帶解析器不可用的白話說明：%+v", fail.result)
	}
	unavailable := recordsWithEvent(logs.records(t), "parser_unavailable")
	if len(unavailable) != 1 || unavailable[0]["job_id"] != pending.JobID || unavailable[0]["config_error"] != secretDeniedTestCategory {
		t.Fatalf("紀錄應帶任務 ID 與永久性分類 %s：%s", secretDeniedTestCategory, logs.text())
	}
	// 任務將改為失敗，紀錄等級為 error，說明任務將改為失敗，不是「等待重送」。
	if unavailable[0]["level"] != "ERROR" || unavailable[0]["msg"] != parserUnavailableFailedMessage {
		t.Fatalf("永久性錯誤的紀錄應為 error 且說明任務將改為失敗：level=%v msg=%v", unavailable[0]["level"], unavailable[0]["msg"])
	}
	requireOneSummary(t, logs, pending.JobID, "failed")
	requireNoSecretsInLogs(t, logs, secretDeniedTestErrorMessage, secretDeniedTestLeakedRoleName, testSecretAPIKey)
	if strings.Contains(fail.result.Errors[0], secretDeniedTestLeakedRoleName) {
		t.Fatalf("給使用者看的錯誤說明不可含 AWS 的拒絕說明：%q", fail.result.Errors[0])
	}
	if getter.calls != 1 || recovered.calls.Load() != 0 {
		t.Fatalf("被拒絕後不應再讀取 secret，也不應啟動解析：secret 讀取次數=%d 解析次數=%d", getter.calls, recovered.calls.Load())
	}
	recordCount := len(logs.records(t))

	// 重複的事件 claim 回 not_processing 就結束：不送 fail、不寫紀錄、仍不重讀。
	clock.Advance(reloadTestFarFuture)
	if err := worker.Handle(makeWorkerContext(), workerEventFor(pending.JobID)); err != nil {
		t.Fatalf("重複事件應直接完成：%v", err)
	}
	requireOperations(t, jobService, JobServiceOperationClaim, JobServiceOperationFail, JobServiceOperationClaim)
	if got := len(logs.records(t)); got != recordCount {
		t.Fatalf("重複事件不應再寫紀錄：before=%d after=%d", recordCount, got)
	}
	if getter.calls != 1 {
		t.Fatalf("重複事件不應重讀 secret：secret 讀取次數=%d", getter.calls)
	}
}

// TestSubmitterRetriesSecretReadThroughReadinessCheck 驗證提交入口的就緒檢查會觸發重讀：
// secret 還讀不到時回 503，不呼叫任務服務也不派送；冷卻時間內即使 secret 已恢復也不重讀；
// 冷卻時間過後的下一次提交重讀成功，改為受理 (202) 並派送 (呼叫 create 與 confirm_dispatch 各一次)。
// spectra-scenario: backend-ai-photo-parser / Reject submissions while the parser is not configured
func TestSubmitterRetriesSecretReadThroughReadinessCheck(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	clock := &advancingClock{now: time.Unix(pending.CreatedAt, 0).UTC()}
	jobService := newFakeJobService(t)
	jobService.createReplies = []createReply{createdReply(true, JobSubmissionNextDispatch, pending)}
	jobService.confirmDispatchReplies = []dispatchReply{dispatchOutcomeReply(JobSubmissionNextAccepted, loadAIPhotoJobFixtures(t)["claimed"])}
	dispatcher := &fakeDispatcher{}
	getter := &fakeSecretGetter{err: errors.New(reloadTestThrottledMessage)}
	worker := newWorkerAfterFailedSecretRead(t, jobService, clock, getter, &countingParser{})
	submitter := NewSubmitter(jobService, dispatcher, worker)
	lambdaContext := makeLambdaContext("arn:aws:lambda:us-east-1:123456789012:function:agent-parser:staging")
	request := makeAPIGatewayRequest(pending.JobID, pending.BlogURL)

	// 還讀不到 secret：回 503，不呼叫任務服務也不派送。
	response := submitter.Handle(lambdaContext, request)
	if response.StatusCode != http.StatusServiceUnavailable || jobService.CallCount() != 0 || dispatcher.CallCount() != 0 {
		t.Fatalf("讀不到 secret 時應回 503 且不呼叫任務服務、不派送：status=%d 任務服務呼叫=%d 派送=%d", response.StatusCode, jobService.CallCount(), dispatcher.CallCount())
	}

	// secret 已恢復，但冷卻時間還沒過：仍回 503，不重讀。
	getter.err = nil
	getter.output = secretStringOutput(testSecretJSON)
	clock.Advance(reloadTestWithinCooldown)
	response = submitter.Handle(lambdaContext, request)
	if response.StatusCode != http.StatusServiceUnavailable || getter.calls != 1 {
		t.Fatalf("冷卻時間內應回 503 且不重讀：status=%d secret 讀取次數=%d", response.StatusCode, getter.calls)
	}

	// 冷卻時間過後的下一次提交：重讀成功，受理並派送。
	clock.Advance(reloadTestPastCooldown - reloadTestWithinCooldown)
	response = submitter.Handle(lambdaContext, request)
	if response.StatusCode != http.StatusAccepted || getter.calls != 2 || len(jobService.CallsOf(JobServiceOperationCreate)) != 1 || dispatcher.CallCount() != 1 {
		t.Fatalf("冷卻時間過後應重讀並受理提交：status=%d secret 讀取次數=%d 任務服務呼叫=%v 派送=%d", response.StatusCode, getter.calls, jobService.Operations(), dispatcher.CallCount())
	}
}

// TestWorkerWithUnavailableParserKeepsTerminalJobs 驗證任務已是終態 (已完成、已逾期失敗) 時，
// 即使解析器不可用，worker 認領得到 not_processing 就結束，不送 fail，所以不會覆寫終態的任務。
// spectra-scenario: backend-ai-photo-parser / Fail a delivered job when the parser is unavailable
func TestWorkerWithUnavailableParserKeepsTerminalJobs(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	for _, status := range []string{"completed", "failed"} {
		t.Run(status, func(t *testing.T) {
			jobService := newFakeJobService(t)
			jobService.claimReplies = []claimReply{claimErrorReply(&JobServiceRuleError{Operation: JobServiceOperationClaim, Code: JobServiceErrorCodeNotProcessing, Status: &status})}
			worker := workerWithProductionParser(jobService, fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}, nil, errors.New("缺少 AI 設定"))

			if err := worker.Handle(makeWorkerContext(), workerEventFor(pending.JobID)); err != nil {
				t.Fatalf("已是終態的任務應直接完成事件：%v", err)
			}
			requireOperations(t, jobService, JobServiceOperationClaim)
		})
	}
}

// deadlineRecordingParser 是解析器替身：記錄 Parse 收到的 context 期限與開始解析的真實時間，再回傳固定的一張照片結果，
// 用來確認 worker 交給解析器的期限。
type deadlineRecordingParser struct {
	// deadline 是 Parse 收到的 context 期限；沒有期限時是零值。
	deadline time.Time
	// hasDeadline 記錄 Parse 收到的 context 是否有期限。
	hasDeadline bool
	// startedAt 是 Parse 開始時的真實時間，用來算出期限距離開始解析還有多久。
	startedAt time.Time
}

// Parse 記錄 context 的期限與開始時間，再回傳固定結果，不連網，也不產生模型用量紀錄。
func (p *deadlineRecordingParser) Parse(ctx context.Context, _ string) (JobResult, ParseDiagnostics, error) {
	p.startedAt = time.Now()
	p.deadline, p.hasDeadline = ctx.Deadline()
	return JobResult{
		TotalImages:         1,
		SuccessfulDownloads: 1,
		FailureDownloads:    0,
		ImageURLs:           []string{"https://blogfiles.pstatic.net/fixture/parser-substitute.jpg?type=w3840"},
		Errors:              []string{},
		ElapsedTime:         1.25,
	}, ParseDiagnostics{}, nil
}

// TestWorkerGivesParserDeadlineOfJobExpiryMinusPublishReserve 驗證 worker 交給解析器的期限是「認領回來的任務期限減去保存結果的預留時間」，
// 呼叫端 (Lambda) 的期限更早時，則是「呼叫端期限減去預留時間」；兩者取較早的，且都以 worker 的時鐘計算剩餘時間。
// spectra-scenario: backend-ai-photo-parser / Stop extraction at the job deadline
func TestWorkerGivesParserDeadlineOfJobExpiryMinusPublishReserve(t *testing.T) {
	cases := []struct {
		// name 是子測試名稱，說明哪一個期限比較早。
		name string
		// claimDelay 是認領發生在任務建立後多久，worker 的時鐘固定在這個時間。
		claimDelay time.Duration
		// callerTimeout 是呼叫端 context 的剩餘時間；0 代表呼叫端沒有期限。
		callerTimeout time.Duration
		// wantRemaining 是預期解析器收到的期限，距離開始解析還有多久。
		wantRemaining time.Duration
	}{
		{
			name:          "排隊較久才認領，任務期限比解析窗口早",
			claimDelay:    deadlineTestLateClaim,
			callerTimeout: 0,
			wantRemaining: deadlineTestJobLifetime - deadlineTestReserve - deadlineTestLateClaim,
		},
		{
			name:          "很快就認領，剩餘時間仍超過解析窗口",
			claimDelay:    deadlineTestEarlyClaim,
			callerTimeout: 0,
			wantRemaining: deadlineTestJobLifetime - deadlineTestReserve - deadlineTestEarlyClaim,
		},
		{
			name:          "Lambda 期限比任務期限早",
			claimDelay:    deadlineTestEarlyClaim,
			callerTimeout: deadlineTestCallerTimeout,
			wantRemaining: deadlineTestCallerTimeout - deadlineTestReserve,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			pending := loadAIPhotoJobFixtures(t)["new_pending"]
			pending.ExpiresAt = pending.CreatedAt + int64(deadlineTestJobLifetime/time.Second)
			parser := &deadlineRecordingParser{}
			claimedAt := time.Unix(pending.CreatedAt, 0).UTC().Add(testCase.claimDelay)
			harness := newWorkerHarness(t, parser, fixedClock{now: claimedAt}, claimedJobOf(pending, claimedAt.Unix()))
			ctx := makeWorkerContext()
			if testCase.callerTimeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, testCase.callerTimeout)
				defer cancel()
			}

			if err := harness.worker.Handle(ctx, workerEventFor(pending.JobID)); err != nil {
				t.Fatalf("認領後應正常完成事件：%v", err)
			}
			if !parser.hasDeadline {
				t.Fatal("worker 交給解析器的 context 必須有期限")
			}
			remaining := parser.deadline.Sub(parser.startedAt)
			if remaining > testCase.wantRemaining || remaining <= testCase.wantRemaining-deadlineTestSlack {
				t.Fatalf("解析期限距離開始解析應約為 %v：got=%v", testCase.wantRemaining, remaining)
			}
		})
	}
}

// TestWorkerStopsModelCallsAtJobDeadlineMinusReserve 驗證認領時任務剩餘時間比解析窗口短時，解析期限一到就不再繼續：
// 模型回應拖到解析期限之後才回來，而且回應內容無法使用 (解析器平常會改用 SmartEditor 圖片規則)，
// 這時不退回規則、也不再發出任何請求，worker 送 fail 加 timed_out (逾時結果由任務服務寫入)，不帶任何照片。
// spectra-scenario: backend-ai-photo-parser / Stop extraction at the job deadline
// spectra-scenario: backend-ai-photo-parser / Reject a late worker result without a status poll
func TestWorkerStopsModelCallsAtJobDeadlineMinusReserve(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	pending.ExpiresAt = pending.CreatedAt + int64(deadlineTestJobLifetime/time.Second)
	canonicalURL, articleResponses, imageResponses, _ := twoPhotoArticle(t, "fixture-user", "225000000001")
	if canonicalURL != pending.BlogURL {
		t.Fatalf("測試文章網址應與任務 fixture 相同：%s vs %s", canonicalURL, pending.BlogURL)
	}
	parser, _, _, _ := newParserTestHarness(fakeCorrectAnswer, articleResponses, imageResponses)
	modelCalls := 0
	parser.messages = messageCreateFunc(func(ctx context.Context, _ anthropic.MessageNewParams, _ ...option.RequestOption) (*anthropic.Message, error) {
		modelCalls++
		// 模型回應很慢：等到解析期限到了才回覆，而且回覆的內容無法使用。
		<-ctx.Done()
		return &anthropic.Message{
			StopReason: anthropic.StopReasonEndTurn,
			Content:    []anthropic.ContentBlockUnion{{Type: "text", Text: "我直接回答。"}},
		}, nil
	})
	// 認領時距離任務期限只剩「保存預留時間 + 一小段」，也就是解析期限一小段時間後就到。
	claimedAt := time.Unix(pending.ExpiresAt, 0).UTC().Add(-deadlineTestReserve - deadlineTestShortRemaining)
	harness := newWorkerHarness(t, parser, fixedClock{now: claimedAt}, claimedJobOf(pending, claimedAt.Unix()))

	if err := harness.handle(pending.JobID); err != nil {
		t.Fatalf("解析期限到了，worker 應送 fail 後完成事件：%v", err)
	}
	if modelCalls != 1 {
		t.Fatalf("每篇只應呼叫模型一次，解析期限到了之後也不得再呼叫：calls=%d", modelCalls)
	}
	requireOperations(t, harness.jobService, JobServiceOperationClaim, JobServiceOperationFail)
	if fail := harness.jobService.CallsOf(JobServiceOperationFail)[0]; !fail.timedOut || fail.result != nil {
		t.Fatalf("解析期限到了應送 fail 加 timed_out，不帶結果：%+v", fail)
	}
	requireOneSummary(t, harness.logs, pending.JobID, "failed")
}

// TestWorkerDoesNotStartParserWhenClaimLeavesNoExtractionTime 驗證認領時距離任務期限已不足保存結果的預留時間，
// 也就是解析期限已過，worker 不呼叫解析器，送 fail 加 timed_out。
// spectra-scenario: backend-ai-photo-parser / Stop extraction at the job deadline
// spectra-scenario: backend-ai-photo-parser / Reject a late worker result without a status poll
func TestWorkerDoesNotStartParserWhenClaimLeavesNoExtractionTime(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	pending.ExpiresAt = pending.CreatedAt + int64(deadlineTestJobLifetime/time.Second)
	parser := &countingParser{}
	claimedAt := time.Unix(pending.ExpiresAt, 0).UTC().Add(-deadlineTestTooLateBeforeExpiry)
	harness := newWorkerHarness(t, parser, fixedClock{now: claimedAt}, claimedJobOf(pending, claimedAt.Unix()))

	if err := harness.handle(pending.JobID); err != nil {
		t.Fatalf("沒有解析時間時 worker 應送 fail 後完成事件：%v", err)
	}
	if parser.calls.Load() != 0 {
		t.Fatalf("解析期限已過時不得呼叫解析器：calls=%d", parser.calls.Load())
	}
	requireOperations(t, harness.jobService, JobServiceOperationClaim, JobServiceOperationFail)
	if fail := harness.jobService.CallsOf(JobServiceOperationFail)[0]; !fail.timedOut || fail.result != nil {
		t.Fatalf("沒有解析時間應送 fail 加 timed_out，不帶結果：%+v", fail)
	}
	requireOneSummary(t, harness.logs, pending.JobID, "failed")
}

// 解析失敗說明測試用的預期值。這些值獨立寫在測試裡，不引用正式程式的常數，正式值被改動時測試才會發現落差。
const (
	// failureTestArticleUnreadableMessage 是讀不到文章時，預期保存給使用者看的說明。
	failureTestArticleUnreadableMessage = "無法讀取這篇文章，請確認網址是否正確，或稍後再試。"
	// failureTestNoBodyPhotoMessage 是找不到正文照片時，預期保存給使用者看的說明。
	failureTestNoBodyPhotoMessage = "這篇文章找不到可下載的照片，請確認網址是否正確。"
	// failureTestPhotosUnverifiableMessage 是照片全部無法驗證時，預期保存給使用者看的說明。
	failureTestPhotosUnverifiableMessage = "文章中的照片暫時無法下載，請稍後再試。"
	// failureTestModelUnavailableMessage 是 AI 解析服務暫時無法完成時，預期保存給使用者看的說明。
	failureTestModelUnavailableMessage = "AI 解析服務暫時無法完成，請稍後再試。"
	// failureTestOtherMessage 是其餘沒有對應分類的失敗，預期保存給使用者看的說明。
	failureTestOtherMessage = "AI 解析失敗，請稍後重新提交文章。"

	// failureTestCategoryArticleUnreadable 是讀不到文章時，預期寫進紀錄 failure_category 欄位的分類代號。
	failureTestCategoryArticleUnreadable = "article_unreadable"
	// failureTestCategoryNoBodyPhoto 是找不到正文照片時，預期的分類代號。
	failureTestCategoryNoBodyPhoto = "no_body_photo"
	// failureTestCategoryPhotosUnverifiable 是照片全部無法驗證時，預期的分類代號。
	failureTestCategoryPhotosUnverifiable = "photos_unverifiable"
	// failureTestCategoryModelUnavailable 是 AI 解析服務暫時無法完成時，預期的分類代號。
	failureTestCategoryModelUnavailable = "model_unavailable"
	// failureTestCategoryExtractionDeadline 是解析期限已到時，預期的分類代號。
	failureTestCategoryExtractionDeadline = "extraction_deadline"
	// failureTestCategoryOther 是其餘沒有對應分類的失敗，預期的分類代號。
	failureTestCategoryOther = "other"

	// failureTestInternalAddress 是模擬的內部網址，只出現在解析錯誤的文字裡，任務說明與紀錄都不可出現它。
	failureTestInternalAddress = "https://internal.example/secret"
	// failureTestInternalHost 是模擬內部網址的主機名稱，同樣不可出現在任務說明與紀錄。
	failureTestInternalHost = "internal.example"
)

// failureTestTechnicalTerms 是使用者可見的失敗說明不可出現的技術用語 (不分大小寫)，
// 補足 requirePlainLanguage 已檢查的內部用語清單。
var failureTestTechnicalTerms = []string{"SDK", "HTTP", "API", "token", "https://"}

// errorReturningParser 是解析器替身，每次 Parse 都回傳指定的錯誤與空的結果，不連網，也不產生模型用量紀錄，
// 用來驗證 worker 依解析錯誤的類型保存失敗說明。
type errorReturningParser struct {
	// err 是每次 Parse 都會回傳的解析錯誤。
	err error
}

// Parse 回傳空結果、空的診斷資料與預先指定的錯誤。
func (p errorReturningParser) Parse(context.Context, string) (JobResult, ParseDiagnostics, error) {
	return JobResult{}, ParseDiagnostics{}, p.err
}

// 解析失敗時一併帶出部分結果的測試用預期值。這些值獨立寫在測試裡，不引用正式程式的常數。
const (
	// failureTestPartialPhotoURL 是替身解析器在出錯的同時回傳的照片網址，失敗的任務不可保留它。
	failureTestPartialPhotoURL = "https://postfiles.pstatic.net/partial.jpg"
	// failureTestPartialErrorMessage 是替身解析器在出錯的同時放進結果的錯誤訊息，含內部網址，失敗的任務不可保留它。
	failureTestPartialErrorMessage = "第 1 張照片無法驗證：" + failureTestInternalAddress
	// failureTestPartialElapsedTime 是替身解析器在出錯的同時回傳的耗時 (秒)，用來確認失敗任務不沿用解析器的耗時。
	failureTestPartialElapsedTime = 9.5
)

// partialResultParser 是解析器替身，每次 Parse 都同時回傳指定的 (部分) 結果與指定的錯誤，不連網，也不產生模型用量紀錄，
// 用來驗證 worker 在解析失敗時不保留解析器隨錯誤一起回傳的結果，不依賴解析器出錯時一定回傳空結果。
type partialResultParser struct {
	// result 是每次 Parse 都會回傳的結果，內容刻意帶有錯誤訊息、照片網址與計數。
	result JobResult
	// err 是每次 Parse 都會回傳的解析錯誤。
	err error
}

// Parse 回傳預先指定的結果、空的診斷資料與預先指定的錯誤。
func (p partialResultParser) Parse(context.Context, string) (JobResult, ParseDiagnostics, error) {
	return p.result, ParseDiagnostics{}, p.err
}

// handleJobWithParseError 讓 worker 認領一個新任務，解析器回傳指定的錯誤 (結果是空的)，並回傳 worker 送出的 fail 與擷取的紀錄。
// 事件沒有正常結束、或沒有剛好送一次 fail 時讓測試失敗。
func handleJobWithParseError(t *testing.T, parseErr error) (jobServiceRequestRecord, *capturedLogs) {
	t.Helper()
	return handleJobWithParser(t, errorReturningParser{err: parseErr})
}

// handleJobWithParser 讓 worker 認領一個新任務，由指定的解析器處理，並回傳 worker 送出的 fail 與擷取的紀錄。
// 事件沒有正常結束、或沒有剛好送一次 fail (而且沒有送 complete) 時讓測試失敗。
func handleJobWithParser(t *testing.T, parser PhotoParser) (jobServiceRequestRecord, *capturedLogs) {
	t.Helper()
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	harness := newWorkerHarness(t, parser, fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}, claimedJobOf(pending, pending.CreatedAt+30))

	if err := harness.handle(pending.JobID); err != nil {
		t.Fatalf("解析失敗時 worker 應送 fail 並完成事件：%v", err)
	}
	fails := harness.jobService.CallsOf(JobServiceOperationFail)
	if len(fails) != 1 || len(harness.jobService.CallsOf(JobServiceOperationComplete)) != 0 {
		t.Fatalf("解析失敗應剛好送一次 fail、不送 complete：%v", harness.jobService.Operations())
	}
	return fails[0], harness.logs
}

// requireOneParseFailureRecord 確認紀錄中恰有一筆解析失敗紀錄，屬於指定任務、帶預期的分類代號與等級，
// 而且只有約定的欄位 (沒有任何會帶入錯誤文字的欄位)，並回傳該筆紀錄。
func requireOneParseFailureRecord(t *testing.T, logs *capturedLogs, jobID, wantCategory, wantLevel string) map[string]any {
	t.Helper()
	failures := recordsWithEvent(logs.records(t), "parse_failed")
	if len(failures) != 1 {
		t.Fatalf("解析失敗應恰有一筆紀錄：got=%d\n%s", len(failures), logs.text())
	}
	failure := failures[0]
	if failure["job_id"] != jobID || failure["failure_category"] != wantCategory || failure["level"] != wantLevel {
		t.Fatalf("解析失敗紀錄的任務、分類或等級不符：%v want job_id=%s failure_category=%s level=%s", failure, jobID, wantCategory, wantLevel)
	}
	for key := range failure {
		switch key {
		case "time", "level", "msg", "event", "job_id", "failure_category":
		default:
			t.Fatalf("解析失敗紀錄不可有約定以外的欄位 %q：%v", key, failure)
		}
	}
	return failure
}

// requireFailRequestWithout 確認 worker 送出的 fail (結果與是否逾時) 轉成 JSON 後，不含任何指定的文字。
func requireFailRequestWithout(t *testing.T, fail jobServiceRequestRecord, forbidden ...string) {
	t.Helper()
	sent, err := json.Marshal(fail.result)
	if err != nil {
		t.Fatalf("fail 的結果轉成 JSON 失敗：%v", err)
	}
	for _, text := range forbidden {
		if text != "" && strings.Contains(string(sent), text) {
			t.Fatalf("送出的 fail 不可包含 %q：%s", text, sent)
		}
	}
}

// requireNoTechnicalTerms 確認使用者可見的失敗說明不含 failureTestTechnicalTerms 列出的技術用語。
func requireNoTechnicalTerms(t *testing.T, message string) {
	t.Helper()
	for _, term := range failureTestTechnicalTerms {
		if strings.Contains(strings.ToLower(message), strings.ToLower(term)) {
			t.Fatalf("使用者可見的說明不可含技術用語 %q：%q", term, message)
		}
	}
}

// TestWorkerKeepsInternalErrorTextOutOfFailedJob 驗證解析器回傳的錯誤文字含內部網址時，
// worker 送出的 fail 只有該失敗分類的固定句子，不含錯誤文字的任何一部分；
// 紀錄也不含內部網址，只帶失敗分類代號 (article_unreadable)，並仍寫出一筆任務合計紀錄。
// spectra-scenario: backend-ai-photo-parser / Keep internal error text out of the job result
func TestWorkerKeepsInternalErrorTextOutOfFailedJob(t *testing.T) {
	parseErr := fmt.Errorf("%w：連線 %s 失敗", errArticleRead, failureTestInternalAddress)

	fail, logs := handleJobWithParseError(t, parseErr)

	wantErrors := []string{failureTestArticleUnreadableMessage}
	if fail.result == nil || !reflect.DeepEqual(fail.result.Errors, wantErrors) || len(fail.result.ImageURLs) != 0 {
		t.Fatalf("送出的說明應只有固定句子且不含照片：預期 %q，實際 %+v", wantErrors, fail.result)
	}
	requireFailRequestWithout(t, fail, failureTestInternalAddress, failureTestInternalHost, parseErr.Error())
	requireNoSecretsInLogs(t, logs, failureTestInternalAddress, failureTestInternalHost, parseErr.Error())
	requireOneParseFailureRecord(t, logs, fail.jobID, failureTestCategoryArticleUnreadable, "WARN")
	requireOneSummary(t, logs, fail.jobID, "failed")
}

// TestWorkerStoresFixedExplanationForEachFailureCategory 逐一驗證每種解析錯誤 (直接回傳或被包裝過) 對應的固定說明與分類代號：
// 送出的說明只有該類的固定句子、是白話且不含技術用語，送出的 fail 與紀錄都不含錯誤文字；
// 沒有對應分類的錯誤也只給通用說明，紀錄等級為 error；解析期限已到改送 fail 加 timed_out，不帶說明，紀錄分類是 extraction_deadline。
// spectra-scenario: backend-ai-photo-parser / Keep internal error text out of the job result
func TestWorkerStoresFixedExplanationForEachFailureCategory(t *testing.T) {
	cases := []struct {
		// name 是子測試名稱，說明這個案例的錯誤類型。
		name string
		// parseErr 是解析器回傳的錯誤，文字刻意含內部網址或底層細節。
		parseErr error
		// wantMessage 是預期送出的說明；解析期限已到時為空字串。
		wantMessage string
		// wantTimedOut 為 true 時，預期送出的是 fail 加 timed_out (沒有說明)。
		wantTimedOut bool
		// wantResultCategory 是預期寫進任務結果的 failure_category；只有文章不存在時有值。
		wantResultCategory string
		// wantCategory 是預期寫進紀錄 failure_category 欄位的分類代號。
		wantCategory string
		// wantLevel 是預期的紀錄等級。
		wantLevel string
	}{
		{name: "讀不到文章", parseErr: errArticleRead, wantMessage: failureTestArticleUnreadableMessage, wantCategory: failureTestCategoryArticleUnreadable, wantLevel: "WARN"},
		{name: "讀不到文章且錯誤被包裝", parseErr: fmt.Errorf("讀取 %s 失敗：%w", failureTestInternalAddress, errArticleRead), wantMessage: failureTestArticleUnreadableMessage, wantCategory: failureTestCategoryArticleUnreadable, wantLevel: "WARN"},
		{name: "文章不存在", parseErr: errArticleNotFound, wantMessage: missingArticleMessage, wantResultCategory: missingArticleCategory, wantCategory: missingArticleCategory, wantLevel: "WARN"},
		{name: "文章不存在且錯誤被包裝", parseErr: fmt.Errorf("讀取 %s 失敗：%w", failureTestInternalAddress, errArticleNotFound), wantMessage: missingArticleMessage, wantResultCategory: missingArticleCategory, wantCategory: missingArticleCategory, wantLevel: "WARN"},
		{name: "找不到正文照片", parseErr: errNoBodyPhotoSelected, wantMessage: failureTestNoBodyPhotoMessage, wantCategory: failureTestCategoryNoBodyPhoto, wantLevel: "WARN"},
		{name: "找不到正文照片且錯誤被包裝", parseErr: fmt.Errorf("挑選 %s 失敗：%w", failureTestInternalAddress, errNoBodyPhotoSelected), wantMessage: failureTestNoBodyPhotoMessage, wantCategory: failureTestCategoryNoBodyPhoto, wantLevel: "WARN"},
		{name: "照片全部無法驗證", parseErr: errNoVerifiedPhotos, wantMessage: failureTestPhotosUnverifiableMessage, wantCategory: failureTestCategoryPhotosUnverifiable, wantLevel: "WARN"},
		{name: "無法驗證圖片來源", parseErr: errImageVerification, wantMessage: failureTestPhotosUnverifiableMessage, wantCategory: failureTestCategoryPhotosUnverifiable, wantLevel: "WARN"},
		{name: "圖片驗證逾時", parseErr: errVerifyTimeout, wantMessage: failureTestPhotosUnverifiableMessage, wantCategory: failureTestCategoryPhotosUnverifiable, wantLevel: "WARN"},
		{name: "圖片目的地不受支援", parseErr: errUnsafeDestination, wantMessage: failureTestPhotosUnverifiableMessage, wantCategory: failureTestCategoryPhotosUnverifiable, wantLevel: "WARN"},
		{name: "重新導向次數超過限制", parseErr: errRedirectLimit, wantMessage: failureTestPhotosUnverifiableMessage, wantCategory: failureTestCategoryPhotosUnverifiable, wantLevel: "WARN"},
		{name: "照片無法驗證且錯誤被包裝", parseErr: fmt.Errorf("驗證 %s 失敗：%w", failureTestInternalAddress, errVerifyTimeout), wantMessage: failureTestPhotosUnverifiableMessage, wantCategory: failureTestCategoryPhotosUnverifiable, wantLevel: "WARN"},
		{name: "模型或服務暫時無法完成", parseErr: errModelUnavailable, wantMessage: failureTestModelUnavailableMessage, wantCategory: failureTestCategoryModelUnavailable, wantLevel: "WARN"},
		{name: "模型回應無法使用", parseErr: errModelResponseUnusable, wantMessage: failureTestModelUnavailableMessage, wantCategory: failureTestCategoryModelUnavailable, wantLevel: "WARN"},
		{name: "模型無法完成且錯誤被包裝", parseErr: fmt.Errorf("呼叫 %s 失敗：%w", failureTestInternalAddress, errModelUnavailable), wantMessage: failureTestModelUnavailableMessage, wantCategory: failureTestCategoryModelUnavailable, wantLevel: "WARN"},
		{name: "其他錯誤文字含內部網址", parseErr: errors.New("連線 " + failureTestInternalAddress + " 失敗"), wantMessage: failureTestOtherMessage, wantCategory: failureTestCategoryOther, wantLevel: "ERROR"},
		{name: "其他錯誤且被包裝", parseErr: fmt.Errorf("讀取 %s 失敗：%w", failureTestInternalAddress, errors.New("底層連線錯誤")), wantMessage: failureTestOtherMessage, wantCategory: failureTestCategoryOther, wantLevel: "ERROR"},
		{name: "標準函式庫的逾時錯誤沒有對應分類", parseErr: context.DeadlineExceeded, wantMessage: failureTestOtherMessage, wantCategory: failureTestCategoryOther, wantLevel: "ERROR"},
		{name: "解析期限已到", parseErr: errExtractionDeadline, wantTimedOut: true, wantCategory: failureTestCategoryExtractionDeadline, wantLevel: "WARN"},
		{name: "解析期限已到且錯誤被包裝", parseErr: fmt.Errorf("驗證 %s 途中：%w", failureTestInternalAddress, errExtractionDeadline), wantTimedOut: true, wantCategory: failureTestCategoryExtractionDeadline, wantLevel: "WARN"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			fail, logs := handleJobWithParseError(t, testCase.parseErr)

			if testCase.wantTimedOut {
				if !fail.timedOut || fail.result != nil {
					t.Fatalf("解析期限已到應送 fail 加 timed_out，不帶說明：%+v", fail)
				}
			} else {
				wantErrors := []string{testCase.wantMessage}
				if fail.timedOut || fail.result == nil || !reflect.DeepEqual(fail.result.Errors, wantErrors) || len(fail.result.ImageURLs) != 0 {
					t.Fatalf("送出的說明應只有該類的固定句子且不含照片：預期 %q，實際 %+v", wantErrors, fail)
				}
				if fail.result.FailureCategory != testCase.wantResultCategory {
					t.Fatalf("任務結果的 failure_category 不符：預期 %q，實際 %q", testCase.wantResultCategory, fail.result.FailureCategory)
				}
				requirePlainLanguage(t, fail.result.Errors[0])
				requireNoTechnicalTerms(t, fail.result.Errors[0])
			}
			requireFailRequestWithout(t, fail, testCase.parseErr.Error(), failureTestInternalAddress, failureTestInternalHost)
			requireNoSecretsInLogs(t, logs, testCase.parseErr.Error(), failureTestInternalAddress, failureTestInternalHost)
			requireOneParseFailureRecord(t, logs, fail.jobID, testCase.wantCategory, testCase.wantLevel)
			requireOneSummary(t, logs, fail.jobID, "failed")
		})
	}
}

// TestWorkerDiscardsPartialResultOfFailedParse 驗證解析器在出錯的同時回傳了部分結果 (含內部網址的錯誤訊息、一個照片網址與計數) 時，
// worker 送出的結果被只含該分類固定說明的新結果完全取代：說明只有固定句子、照片清單為空、計數與耗時為零，
// 送出的 fail 與紀錄都不含內部網址、照片網址與解析器回傳的錯誤訊息；解析期限已到時改送 fail 加 timed_out，同樣沒有照片網址。
// spectra-scenario: backend-ai-photo-parser / Discard the partial result of a failed parse
func TestWorkerDiscardsPartialResultOfFailedParse(t *testing.T) {
	cases := []struct {
		// name 是子測試名稱，說明這個案例的錯誤類型。
		name string
		// parseErr 是解析器回傳的錯誤，文字刻意含內部網址。
		parseErr error
		// wantMessage 是預期送出的說明；解析期限已到時為空字串。
		wantMessage string
		// wantTimedOut 為 true 時，預期送出的是 fail 加 timed_out (沒有結果)。
		wantTimedOut bool
		// wantCategory 是預期寫進紀錄 failure_category 欄位的分類代號。
		wantCategory string
		// wantLevel 是預期的紀錄等級。
		wantLevel string
	}{
		{name: "照片全部無法驗證且錯誤被包裝", parseErr: fmt.Errorf("驗證 %s 失敗：%w", failureTestInternalAddress, errNoVerifiedPhotos), wantMessage: failureTestPhotosUnverifiableMessage, wantCategory: failureTestCategoryPhotosUnverifiable, wantLevel: "WARN"},
		{name: "讀不到文章且錯誤被包裝", parseErr: fmt.Errorf("讀取 %s 失敗：%w", failureTestInternalAddress, errArticleRead), wantMessage: failureTestArticleUnreadableMessage, wantCategory: failureTestCategoryArticleUnreadable, wantLevel: "WARN"},
		{name: "沒有對應分類的其他錯誤", parseErr: errors.New("連線 " + failureTestInternalAddress + " 失敗"), wantMessage: failureTestOtherMessage, wantCategory: failureTestCategoryOther, wantLevel: "ERROR"},
		{name: "解析期限已到且帶出部分結果", parseErr: fmt.Errorf("驗證 %s 途中：%w", failureTestInternalAddress, errExtractionDeadline), wantTimedOut: true, wantCategory: failureTestCategoryExtractionDeadline, wantLevel: "WARN"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			parser := partialResultParser{
				result: JobResult{
					TotalImages:         3,
					SuccessfulDownloads: 1,
					FailureDownloads:    2,
					ImageURLs:           []string{failureTestPartialPhotoURL},
					Errors:              []string{failureTestPartialErrorMessage},
					ElapsedTime:         failureTestPartialElapsedTime,
				},
				err: testCase.parseErr,
			}

			fail, logs := handleJobWithParser(t, parser)

			if testCase.wantTimedOut {
				if !fail.timedOut || fail.result != nil {
					t.Fatalf("解析期限已到應送 fail 加 timed_out，不帶解析器回傳的結果：%+v", fail)
				}
			} else {
				wantResult := JobResult{ImageURLs: []string{}, Errors: []string{testCase.wantMessage}}
				if fail.timedOut || fail.result == nil || !reflect.DeepEqual(normalizeJobResult(*fail.result), wantResult) {
					t.Fatalf("失敗應只送出固定說明，不保留解析器回傳的結果：預期 %+v，實際 %+v", wantResult, fail.result)
				}
			}
			forbidden := []string{
				failureTestPartialPhotoURL,
				failureTestPartialErrorMessage,
				failureTestInternalAddress,
				failureTestInternalHost,
				testCase.parseErr.Error(),
			}
			requireFailRequestWithout(t, fail, forbidden...)
			requireNoSecretsInLogs(t, logs, forbidden...)
			requireOneParseFailureRecord(t, logs, fail.jobID, testCase.wantCategory, testCase.wantLevel)
			requireOneSummary(t, logs, fail.jobID, "failed")
		})
	}
}
