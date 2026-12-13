package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/smithy-go"
)

// expectedJobLifetimeSeconds 是規格要求的任務有效秒數（提交後 8 分鐘），
// 測試獨立保存這個數字，不呼叫被測程式的常數計算預期值。
const expectedJobLifetimeSeconds int64 = 480

// TestSubmitCreatesAndDispatchesNewJob 驗證合法請求會建立任務並派送一次：回 202，任務欄位符合共用 fixture，
// 期限是提交後 8 分鐘，派送確認時間被記錄，且派送目標保留 Lambda alias。
// spectra-scenario: backend-ai-photo-parser / Accept an eligible test request
func TestSubmitCreatesAndDispatchesNewJob(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	expected := fixtures["new_pending"]
	store := newMemoryJobStore()
	clock := &advancingClock{now: time.Unix(expected.CreatedAt, 0).UTC()}
	dispatcher := &fakeDispatcher{afterDispatch: func() { clock.Advance(30 * time.Second) }}
	submitter := NewSubmitter(store, dispatcher, clock, readyParser)
	functionARN := "arn:aws:lambda:us-east-1:123456789012:function:agent-parser:staging"

	response := submitter.Handle(makeLambdaContext(functionARN), makeAPIGatewayRequest(expected.JobID, expected.BlogURL))
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("預期回覆 202，實際為 %d：%s", response.StatusCode, response.Body)
	}
	body := decodeAPIResponse(t, response)
	if body.JobID != expected.JobID || body.Status != jobStatusProcessing {
		t.Fatalf("202 回應任務資料錯誤：%+v", body)
	}
	job, _, err := store.Get(context.Background(), expected.JobID)
	if err != nil {
		t.Fatalf("讀回新任務失敗：%v", err)
	}
	if job.BlogURL != expected.BlogURL || job.Parser != jobParserAI || job.ExpiresAt != expected.CreatedAt+expectedJobLifetimeSeconds || job.Result != nil {
		t.Fatalf("新任務與共用 fixture 契約不符：%+v", job)
	}
	if job.CreatedAt != expected.CreatedAt ||
		job.DispatchConfirmedAt == nil || *job.DispatchConfirmedAt != expected.CreatedAt+30 ||
		job.UpdatedAt == nil || *job.UpdatedAt != expected.CreatedAt+30 || job.WorkerClaimedAt != nil {
		t.Fatalf("新任務派送時間欄位錯誤：%+v", job)
	}
	if dispatcher.CallCount() != 1 || dispatcher.events[0].WorkerType != workerTypeAgentPhoto {
		t.Fatalf("背景派送次數或事件錯誤：%+v", dispatcher)
	}
	if dispatcher.arns[0] != functionARN {
		t.Fatalf("派送目標沒有保留 Lambda alias：%q", dispatcher.arns[0])
	}
}

// TestSubmitSetsExpiryEightMinutesAfterSubmission 驗證任務期限是提交時間的整數秒再加 8 分鐘 (480 秒)。
// spectra-scenario: backend-ai-photo-parser / Accept an eligible test request
func TestSubmitSetsExpiryEightMinutesAfterSubmission(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	// 固定時鐘帶有不滿一秒的部分，確認期限以提交的整數秒起算。
	const submittedAtSeconds int64 = 1900000123
	store := newMemoryJobStore()
	dispatcher := &fakeDispatcher{}
	submitter := NewSubmitter(store, dispatcher, fixedClock{now: time.Unix(submittedAtSeconds, 987654321).UTC()}, readyParser)

	response := submitter.Handle(context.Background(), makeAPIGatewayRequest(pending.JobID, pending.BlogURL))
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("預期回覆 202，實際為 %d：%s", response.StatusCode, response.Body)
	}
	job, _, err := store.Get(context.Background(), pending.JobID)
	if err != nil {
		t.Fatalf("讀回新任務失敗：%v", err)
	}
	if job.CreatedAt != submittedAtSeconds || job.ExpiresAt != submittedAtSeconds+expectedJobLifetimeSeconds {
		t.Fatalf("新任務期限應為提交秒數加 %d 秒：created_at=%d expires_at=%d", expectedJobLifetimeSeconds, job.CreatedAt, job.ExpiresAt)
	}
}

// TestSubmitterTreatsTypedNilDependenciesAsUnavailable 驗證傳入帶型別的 nil 儲存與派送器時，提交入口安全地回 503，不會因 nil 指標而當機。
func TestSubmitterTreatsTypedNilDependenciesAsUnavailable(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	var store *memoryJobStore
	var dispatcher *fakeDispatcher
	submitter := NewSubmitter(store, dispatcher, nil, readyParser)
	response := submitter.Handle(context.Background(), makeAPIGatewayRequest(fixtures["new_pending"].JobID, fixtures["new_pending"].BlogURL))
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("帶型別的 nil 提交依賴應安全回覆 503，實際為 %d", response.StatusCode)
	}
}

// TestSubmitRejectsSameKeyForDifferentArticle 驗證同一把 Idempotency-Key 用在不同文章時回 409，不派送，也不改動既有任務。
// spectra-scenario: backend-ai-photo-parser / Reject conflicting use of the same request key
func TestSubmitRejectsSameKeyForDifferentArticle(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	existing := fixtures["completed"]
	store := newMemoryJobStore()
	store.Seed(existing)
	dispatcher := &fakeDispatcher{}
	otherURL := "https://m.blog.naver.com/another-user/225000000003"

	response := NewSubmitter(store, dispatcher, fixedClock{now: time.Unix(existing.CreatedAt, 0)}, readyParser).
		Handle(makeLambdaContext("arn:aws:lambda:us-east-1:123456789012:function:agent-parser:staging"), makeAPIGatewayRequest(existing.JobID, otherURL))
	if response.StatusCode != http.StatusConflict {
		t.Fatalf("預期回覆 409，實際為 %d：%s", response.StatusCode, response.Body)
	}
	if body := decodeAPIResponse(t, response); body.Error != wantConflictOtherArticleMessage {
		t.Fatalf("409 應回能照做的白話說明：%+v", body)
	}
	if dispatcher.CallCount() != 0 {
		t.Fatalf("衝突的 Idempotency-Key 不應派送：%d", dispatcher.CallCount())
	}
	job, _, err := store.Get(context.Background(), existing.JobID)
	if err != nil || job.Status != jobStatusCompleted || job.BlogURL != existing.BlogURL {
		t.Fatalf("衝突請求改動了既有任務：job=%+v err=%v", job, err)
	}
}

// TestReplayOfExpiredUnacceptedJobReportsTimeout 驗證處理中、已逾期、沒有派送確認也沒有認領的任務被重送時，
// 回 500 與逾時說明，並以條件寫入把任務保存為 failed (說明與 worker 發現逾期時相同)，不派送；
// 之後再重送，因為任務已是 failed，回同一則說明，不再改寫任務。
// spectra-scenario: backend-ai-photo-parser / Resubmit an expired job that was never accepted
func TestReplayOfExpiredUnacceptedJobReportsTimeout(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	cases := []struct {
		// name 是子測試名稱，說明重送時與期限的關係。
		name string
		// nowAt 是重送時時鐘的時間，單位是 UTC Unix 秒。
		nowAt int64
	}{
		{name: "exactly at the deadline", nowAt: pending.ExpiresAt},
		{name: "after the deadline", nowAt: pending.ExpiresAt + 60},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			logger, logs := newCapturedLogs()
			store := newMemoryJobStore()
			store.Seed(pending)
			dispatcher := &fakeDispatcher{}
			submitter := NewSubmitter(store, dispatcher, fixedClock{now: time.Unix(testCase.nowAt, 0).UTC()}, readyParser, WithSubmitterLogger(logger))
			request := makeAPIGatewayRequest(pending.JobID, pending.BlogURL)

			response := submitter.Handle(context.Background(), request)
			if response.StatusCode != http.StatusInternalServerError {
				t.Fatalf("已逾期且未受理的重送預期回覆 500，實際為 %d：%s", response.StatusCode, response.Body)
			}
			body := decodeAPIResponse(t, response)
			if body.Error != wantExpiredJobMessage || body.JobID != "" || body.Status != "" {
				t.Fatalf("500 應只帶逾時說明：%+v", body)
			}
			requirePlainLanguage(t, response.Body)
			if dispatcher.CallCount() != 0 {
				t.Fatalf("已逾期的任務不可再次派送：%d", dispatcher.CallCount())
			}
			job, etagAfterConverge, err := store.Get(context.Background(), pending.JobID)
			if err != nil || job.Status != jobStatusFailed || job.Result == nil || len(job.Result.Errors) != 1 || job.Result.Errors[0] != wantExpiredJobMessage {
				t.Fatalf("已逾期任務應保存為 failed 並帶逾時說明：job=%+v err=%v", job, err)
			}
			if len(job.Result.ImageURLs) != 0 || job.Result.TotalImages != 0 || job.Result.ElapsedTime != float64(testCase.nowAt-pending.CreatedAt) {
				t.Fatalf("逾時失敗不應有照片，耗時應為建立到現在的秒數：%+v", job.Result)
			}
			if job.UpdatedAt == nil || *job.UpdatedAt != testCase.nowAt || job.DispatchConfirmedAt != nil || job.WorkerClaimedAt != nil || job.CreatedAt != pending.CreatedAt || job.ExpiresAt != pending.ExpiresAt {
				t.Fatalf("收斂只應改狀態、結果與更新時間：%+v", job)
			}
			requireLogRecord(t, logs, map[string]string{"event": "submit_rejected", "reason": "expired_on_replay", "job_id": pending.JobID})
			requireNoSecretsInLogs(t, logs, "blog.naver.com", "https://", pending.BlogURL)

			retry := submitter.Handle(context.Background(), request)
			if retry.StatusCode != http.StatusInternalServerError || decodeAPIResponse(t, retry).Error != wantExpiredJobMessage {
				t.Fatalf("再次重送應得到同一則逾時說明：status=%d body=%s", retry.StatusCode, retry.Body)
			}
			_, etagAfterRetry, err := store.Get(context.Background(), pending.JobID)
			if err != nil || etagAfterRetry != etagAfterConverge || dispatcher.CallCount() != 0 {
				t.Fatalf("已是 failed 的任務重送不可改寫或派送：etag=%q 原 etag=%q calls=%d err=%v", etagAfterRetry, etagAfterConverge, dispatcher.CallCount(), err)
			}
		})
	}
}

// 逾期未受理任務的收斂寫入輸給競爭者時，重讀任務並依最新狀態回應：
// 已被認領、已確認派送或已完成都回 202，且任務保持競爭者寫入的樣子，不被改成失敗；
// 已被別人保存為失敗，回那則已保存的說明；競爭者只是重存同樣的內容 (仍逾期未受理)，則用新 ETag 再收斂一次。
func TestReplayOfExpiredJobFollowsLatestStateAfterConflict(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	expiredAt := pending.ExpiresAt + 60
	// 競爭者寫入的各種任務狀態，都建立在 pending 之上，任務 ID 與文章網址維持不變。
	claimed := pending
	claimedAt := pending.CreatedAt + 30
	claimed.WorkerClaimedAt = &claimedAt
	claimed.UpdatedAt = &claimedAt
	confirmed := pending
	confirmedAt := pending.CreatedAt + 5
	confirmed.DispatchConfirmedAt = &confirmedAt
	confirmed.UpdatedAt = &confirmedAt
	completed := claimed
	completed.Status = jobStatusCompleted
	completedAt := pending.CreatedAt + 90
	completed.UpdatedAt = &completedAt
	completed.Result = &JobResult{ImageURLs: []string{"https://blogfiles.pstatic.net/fixture/raced-photo.jpg?type=w3840"}, Errors: []string{}, TotalImages: 1, SuccessfulDownloads: 1}
	failedByOther := pending
	failedByOther.Status = jobStatusFailed
	failedAt := expiredAt - 1
	failedByOther.UpdatedAt = &failedAt
	failedByOther.Result = &JobResult{ImageURLs: []string{}, Errors: []string{"其他寫入者保存的失敗說明。"}}

	cases := []struct {
		// name 是子測試名稱，說明競爭者寫入了什麼。
		name string
		// competitor 是競爭者在收斂寫入之前先寫入的任務。
		competitor Job
		// wantStatus 是預期的 HTTP 回應狀態碼。
		wantStatus int
		// wantError 是預期回應 error 欄位的內容；202 時為空字串。
		wantError string
	}{
		{name: "claimed by a worker", competitor: claimed, wantStatus: http.StatusAccepted},
		{name: "dispatch confirmed by another request", competitor: confirmed, wantStatus: http.StatusAccepted},
		{name: "already completed", competitor: completed, wantStatus: http.StatusAccepted},
		{name: "already failed by someone else", competitor: failedByOther, wantStatus: http.StatusInternalServerError, wantError: "其他寫入者保存的失敗說明。"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			delegate := newMemoryJobStore()
			delegate.Seed(pending)
			updateCalls := 0
			store := &faultyJobStore{delegate: delegate}
			store.beforeUpdate = func() {
				updateCalls++
				if updateCalls == 1 {
					delegate.Seed(testCase.competitor)
				}
			}
			dispatcher := &fakeDispatcher{}
			submitter := NewSubmitter(store, dispatcher, fixedClock{now: time.Unix(expiredAt, 0).UTC()}, readyParser)

			response := submitter.Handle(context.Background(), makeAPIGatewayRequest(pending.JobID, pending.BlogURL))
			if response.StatusCode != testCase.wantStatus {
				t.Fatalf("預期回覆 %d，實際為 %d：%s", testCase.wantStatus, response.StatusCode, response.Body)
			}
			body := decodeAPIResponse(t, response)
			if testCase.wantStatus == http.StatusAccepted && (body.JobID != pending.JobID || body.Status != jobStatusProcessing || body.Error != "") {
				t.Fatalf("202 應回傳原任務 ID：%+v", body)
			}
			if testCase.wantStatus == http.StatusInternalServerError && (body.Error != testCase.wantError || body.JobID != "") {
				t.Fatalf("500 應回已保存的失敗說明 %q：%+v", testCase.wantError, body)
			}
			if updateCalls != 1 || dispatcher.CallCount() != 0 {
				t.Fatalf("輸給競爭者後應重讀並依最新狀態回應，不再寫入也不派送：updates=%d calls=%d", updateCalls, dispatcher.CallCount())
			}
			stored, _, err := delegate.Get(context.Background(), pending.JobID)
			if err != nil || !reflect.DeepEqual(stored, cloneJob(testCase.competitor)) {
				t.Fatalf("競爭者寫入的任務 (含受理紀錄與結果) 不可被改動：stored=%+v competitor=%+v err=%v", stored, testCase.competitor, err)
			}
		})
	}

	t.Run("competitor only re-saved the same expired job", func(t *testing.T) {
		delegate := newMemoryJobStore()
		delegate.Seed(pending)
		updateCalls := 0
		store := &faultyJobStore{delegate: delegate}
		store.beforeUpdate = func() {
			updateCalls++
			// 前 maxConditionalWrites-1 次寫入前，競爭者都先重存同樣的內容 (仍逾期未受理)，只換掉 ETag；
			// 最後一次沒人搶，收斂成功。
			if updateCalls < maxConditionalWrites {
				delegate.Seed(pending)
			}
		}
		dispatcher := &fakeDispatcher{}
		submitter := NewSubmitter(store, dispatcher, fixedClock{now: time.Unix(expiredAt, 0).UTC()}, readyParser)

		response := submitter.Handle(context.Background(), makeAPIGatewayRequest(pending.JobID, pending.BlogURL))
		if response.StatusCode != http.StatusInternalServerError || decodeAPIResponse(t, response).Error != wantExpiredJobMessage {
			t.Fatalf("仍逾期未受理時，重試後應收斂為逾時失敗：status=%d body=%s", response.StatusCode, response.Body)
		}
		stored, _, err := delegate.Get(context.Background(), pending.JobID)
		if err != nil || stored.Status != jobStatusFailed || updateCalls != maxConditionalWrites || dispatcher.CallCount() != 0 {
			t.Fatalf("應在最後一次條件寫入成功且不派送：job=%+v updates=%d calls=%d err=%v", stored, updateCalls, dispatcher.CallCount(), err)
		}
	})
}

// 逾期未受理任務的收斂一直無法完成時回 503 (Web 會自動重試)，任務維持處理中、不派送，
// 並以對應的 reason 寫進紀錄：反覆競爭、重讀失敗、寫入出錯各有各的代號。
func TestReplayOfExpiredJobReturns503WhenConvergenceCannotFinish(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	expiredAt := pending.ExpiresAt + 60
	cases := []struct {
		// name 是子測試名稱，說明收斂為什麼無法完成。
		name string
		// configure 設定儲存替身的故障，並回傳條件寫入次數的計數器。
		configure func(store *faultyJobStore) *int
		// wantReason 是預期寫進紀錄的 reason。
		wantReason string
		// wantUpdates 是預期的條件寫入次數。
		wantUpdates int
	}{
		{
			name: "every conditional write conflicts",
			configure: func(store *faultyJobStore) *int {
				updates := 0
				store.updateErr = ErrPrecondition
				store.beforeUpdate = func() { updates++ }
				return &updates
			},
			wantReason:  "expire_contention",
			wantUpdates: maxConditionalWrites,
		},
		{
			name: "write conflicts with S3 contention",
			configure: func(store *faultyJobStore) *int {
				updates := 0
				store.updateErr = ErrWriteConflict
				store.beforeUpdate = func() { updates++ }
				return &updates
			},
			wantReason:  "expire_contention",
			wantUpdates: maxConditionalWrites,
		},
		{
			name: "the job cannot be read back after a conflict",
			configure: func(store *faultyJobStore) *int {
				updates := 0
				store.updateErr = ErrPrecondition
				store.beforeUpdate = func() {
					updates++
					store.getErr = errors.New("儲存暫時無法讀取")
				}
				return &updates
			},
			wantReason:  "store_read_failed",
			wantUpdates: 1,
		},
		{
			name: "the write fails for another reason",
			configure: func(store *faultyJobStore) *int {
				updates := 0
				store.updateErr = errors.New("儲存暫時無法更新")
				store.beforeUpdate = func() { updates++ }
				return &updates
			},
			wantReason:  "expire_save_failed",
			wantUpdates: 1,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			logger, logs := newCapturedLogs()
			delegate := newMemoryJobStore()
			delegate.Seed(pending)
			_, seededETag, err := delegate.Get(context.Background(), pending.JobID)
			if err != nil {
				t.Fatalf("讀回種子任務失敗：%v", err)
			}
			store := &faultyJobStore{delegate: delegate}
			updates := testCase.configure(store)
			dispatcher := &fakeDispatcher{}
			submitter := NewSubmitter(store, dispatcher, fixedClock{now: time.Unix(expiredAt, 0).UTC()}, readyParser, WithSubmitterLogger(logger))

			response := submitter.Handle(context.Background(), makeAPIGatewayRequest(pending.JobID, pending.BlogURL))
			if response.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("收斂無法完成應回 503，實際為 %d：%s", response.StatusCode, response.Body)
			}
			if body := decodeAPIResponse(t, response); body.Error != wantServiceBusyMessage || body.JobID != "" || body.Status != "" {
				t.Fatalf("503 應只帶白話的忙碌說明：%+v", body)
			}
			requirePlainLanguage(t, response.Body)
			requireLogRecord(t, logs, map[string]string{"event": "submit_rejected", "reason": testCase.wantReason, "job_id": pending.JobID})
			requireNoSecretsInLogs(t, logs, "blog.naver.com", "https://", "儲存暫時")
			if *updates != testCase.wantUpdates || dispatcher.CallCount() != 0 {
				t.Fatalf("條件寫入次數或派送次數不符：updates=%d 預期=%d calls=%d", *updates, testCase.wantUpdates, dispatcher.CallCount())
			}
			stored, etag, err := delegate.Get(context.Background(), pending.JobID)
			if err != nil || etag != seededETag || stored.Status != jobStatusProcessing || stored.Result != nil {
				t.Fatalf("收斂失敗時任務應維持原樣：job=%+v etag=%q 原 etag=%q err=%v", stored, etag, seededETag, err)
			}
		})
	}
}

// 距離期限還差一秒的處理中任務尚未逾期：重送維持原本的行為，重新派送同一個任務並確認，不會被改成失敗。
func TestReplayJustBeforeDeadlineStillRedispatches(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	store := newMemoryJobStore()
	store.Seed(pending)
	dispatcher := &fakeDispatcher{}
	replayAt := pending.ExpiresAt - 1
	submitter := NewSubmitter(store, dispatcher, fixedClock{now: time.Unix(replayAt, 0).UTC()}, readyParser)

	response := submitter.Handle(context.Background(), makeAPIGatewayRequest(pending.JobID, pending.BlogURL))
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("未逾期的重送應照常派送並回 202，實際為 %d：%s", response.StatusCode, response.Body)
	}
	job, _, err := store.Get(context.Background(), pending.JobID)
	if err != nil || job.Status != jobStatusProcessing || job.Result != nil || job.DispatchConfirmedAt == nil || *job.DispatchConfirmedAt != replayAt || dispatcher.CallCount() != 1 {
		t.Fatalf("未逾期的任務不可被改成失敗，且應派送一次並記錄確認時間：job=%+v calls=%d err=%v", job, dispatcher.CallCount(), err)
	}
}

// 派送結果不明時任務維持處理中；同一把 Idempotency-Key 再次送達會重新派送一次（仍不明則再回 503）。
func TestUnknownDispatchOutcomeKeepsJobProcessing(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	store := newMemoryJobStore()
	dispatcher := &fakeDispatcher{err: &DispatchFailure{Kind: DispatchOutcomeUnknown, Cause: errors.New("回應遺失")}}
	submitter := NewSubmitter(store, dispatcher, fixedClock{now: time.Unix(pending.CreatedAt, 0)}, readyParser)
	request := makeAPIGatewayRequest(pending.JobID, pending.BlogURL)

	response := submitter.Handle(context.Background(), request)
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("未知派送結果預期回覆 503，實際為 %d", response.StatusCode)
	}
	job, _, err := store.Get(context.Background(), pending.JobID)
	if err != nil || job.Status != jobStatusProcessing || job.Result != nil || job.DispatchConfirmedAt != nil {
		t.Fatalf("未知派送結果不得偽裝成已接受或失敗：job=%+v err=%v", job, err)
	}
	response = submitter.Handle(context.Background(), request)
	if response.StatusCode != http.StatusServiceUnavailable || dispatcher.CallCount() != 2 {
		t.Fatalf("未知結果重送應重新派送一次，結果仍不明時回 503：status=%d calls=%d", response.StatusCode, dispatcher.CallCount())
	}
	job, _, err = store.Get(context.Background(), pending.JobID)
	if err != nil || job.Status != jobStatusProcessing || job.Result != nil || job.DispatchConfirmedAt != nil || job.WorkerClaimedAt != nil {
		t.Fatalf("重送後結果仍不明，任務應維持處理中：job=%+v err=%v", job, err)
	}
}

// TestExplicitDispatchRejectionPersistsFailedJob 驗證派送被確定拒絕時，任務保存為 failed 並回 500，
// 回應只帶已保存的錯誤說明，任務也不會被標記為已確認或已認領。
// spectra-scenario: backend-ai-photo-parser / Report a background dispatch failure
func TestExplicitDispatchRejectionPersistsFailedJob(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	store := newMemoryJobStore()
	dispatcher := &fakeDispatcher{err: &DispatchFailure{Kind: DispatchRejected, Cause: errors.New("明確拒絕")}}
	response := NewSubmitter(store, dispatcher, fixedClock{now: time.Unix(pending.CreatedAt, 0)}, readyParser).
		Handle(makeLambdaContext("arn:aws:lambda:us-east-1:123456789012:function:agent-parser:staging"), makeAPIGatewayRequest(pending.JobID, pending.BlogURL))
	if response.StatusCode != http.StatusInternalServerError {
		t.Fatalf("明確派送拒絕應回 500，實際為 %d：%s", response.StatusCode, response.Body)
	}
	job, _, err := store.Get(context.Background(), pending.JobID)
	if err != nil || job.Status != jobStatusFailed || job.Result == nil || len(job.Result.Errors) != 1 {
		t.Fatalf("明確派送拒絕未持久化失敗結果：job=%+v err=%v", job, err)
	}
	if body := decodeAPIResponse(t, response); body.Error != wantDispatchRejectedMessage || body.Error != job.Result.Errors[0] || body.JobID != "" {
		t.Fatalf("500 回應應只帶已持久化的白話錯誤說明：%+v", body)
	}
	if job.DispatchConfirmedAt != nil || job.WorkerClaimedAt != nil {
		t.Fatalf("遭拒任務不可標記為已確認或已認領：%+v", job)
	}
}

// TestRetryAfterLostResponseReturnsOriginalJobWithoutRedispatch 驗證客戶端沒收到第一次回應、改以等價的行動版網址重送時，
// 回 202 與原任務 ID，不重複派送。
// spectra-scenario: backend-ai-photo-parser / Retry after the acceptance response is lost
func TestRetryAfterLostResponseReturnsOriginalJobWithoutRedispatch(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	store := newMemoryJobStore()
	dispatcher := &fakeDispatcher{}
	submitter := NewSubmitter(store, dispatcher, fixedClock{now: time.Unix(pending.CreatedAt, 0)}, readyParser)
	ctx := makeLambdaContext("arn:aws:lambda:us-east-1:123456789012:function:agent-parser:staging")

	firstResponse := submitter.Handle(ctx, makeAPIGatewayRequest(pending.JobID, pending.BlogURL))
	if firstResponse.StatusCode != http.StatusAccepted {
		t.Fatalf("首次提交預期回覆 202，實際為 %d", firstResponse.StatusCode)
	}
	// 模擬客戶端未收到第一次 HTTP 回應，接著以等價的行動版網址重送。
	retryURL := "https://m.blog.naver.com/fixture-user/225000000001/?from=share#photos"
	retryResponse := submitter.Handle(ctx, makeAPIGatewayRequest(pending.JobID, retryURL))
	if retryResponse.StatusCode != http.StatusAccepted {
		t.Fatalf("已接受的重送預期回覆 202，實際為 %d：%s", retryResponse.StatusCode, retryResponse.Body)
	}
	body := decodeAPIResponse(t, retryResponse)
	if body.JobID != pending.JobID || dispatcher.CallCount() != 1 {
		t.Fatalf("重送未回傳原任務或重複派送：body=%+v calls=%d", body, dispatcher.CallCount())
	}
}

// TestRetryAfterUnknownDispatchRedispatchesSameJobAndWorkerRunsOnce 驗證第一次派送結果不明、以同一把 key 重送並確認後，
// 任務只多了派送確認時間，建立時間與期限不變；兩個事件同時到 worker 時，只會認領並解析一次。
// spectra-scenario: backend-ai-photo-parser / Recover a job whose dispatch outcome was unknown
// spectra-scenario: backend-ai-photo-parser / Retry after the acceptance response is lost
func TestRetryAfterUnknownDispatchRedispatchesSameJobAndWorkerRunsOnce(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	store := newMemoryJobStore()
	clock := &advancingClock{now: time.Unix(pending.CreatedAt, 0).UTC()}
	dispatcher := &fakeDispatcher{err: &DispatchFailure{Kind: DispatchOutcomeUnknown, Cause: errors.New("呼叫逾時")}}
	submitter := NewSubmitter(store, dispatcher, clock, readyParser)
	functionARN := "arn:aws:lambda:us-east-1:123456789012:function:agent-parser:staging"
	ctx := makeLambdaContext(functionARN)
	request := makeAPIGatewayRequest(pending.JobID, pending.BlogURL)

	firstResponse := submitter.Handle(ctx, request)
	if firstResponse.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("首次派送結果不明應回 503，實際為 %d：%s", firstResponse.StatusCode, firstResponse.Body)
	}
	job, _, err := store.Get(context.Background(), pending.JobID)
	if err != nil || job.Status != jobStatusProcessing || job.DispatchConfirmedAt != nil || job.WorkerClaimedAt != nil {
		t.Fatalf("首次派送結果不明時任務應維持處理中且未確認：job=%+v err=%v", job, err)
	}

	// 第一次派送的事件沒有送達；客戶端以同一把 key 重送，這次派送成功。
	dispatcher.SetError(nil)
	clock.Advance(20 * time.Second)
	retryResponse := submitter.Handle(ctx, request)
	if retryResponse.StatusCode != http.StatusAccepted {
		t.Fatalf("重送且第二次派送確認後應回 202，實際為 %d：%s", retryResponse.StatusCode, retryResponse.Body)
	}
	body := decodeAPIResponse(t, retryResponse)
	if body.JobID != pending.JobID || body.Status != jobStatusProcessing {
		t.Fatalf("重送應回傳原任務 ID：%+v", body)
	}
	if dispatcher.CallCount() != 2 {
		t.Fatalf("重送應重新派送同一個任務一次，共兩次派送：%d", dispatcher.CallCount())
	}
	for index, event := range dispatcher.events {
		if event.WorkerType != workerTypeAgentPhoto || event.JobID != pending.JobID || dispatcher.arns[index] != functionARN {
			t.Fatalf("第 %d 次派送的事件或目標不符：event=%+v arn=%q", index+1, event, dispatcher.arns[index])
		}
	}
	job, _, err = store.Get(context.Background(), pending.JobID)
	if err != nil {
		t.Fatalf("讀回重送後的任務失敗：%v", err)
	}
	if job.Status != jobStatusProcessing || job.DispatchConfirmedAt == nil || *job.DispatchConfirmedAt != pending.CreatedAt+20 || job.WorkerClaimedAt != nil {
		t.Fatalf("重送確認後應只寫入派送確認時間：%+v", job)
	}
	if job.CreatedAt != pending.CreatedAt || job.ExpiresAt != pending.CreatedAt+expectedJobLifetimeSeconds {
		t.Fatalf("重送不可改動建立時間或延長期限：created_at=%d expires_at=%d", job.CreatedAt, job.ExpiresAt)
	}
	if store.Count() != 1 {
		t.Fatalf("重送不可建立另一個任務：%d", store.Count())
	}

	// 兩次派送的事件都送達 worker：只有一個事件認領任務並啟動解析。
	parser := &countingParser{}
	worker := NewWorker(store, parser, fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()})
	start := make(chan struct{})
	results := make(chan error, len(dispatcher.events))
	for _, event := range dispatcher.events {
		go func() {
			<-start
			results <- worker.Handle(context.Background(), event)
		}()
	}
	close(start)
	for range dispatcher.events {
		if handleErr := <-results; handleErr != nil {
			t.Fatalf("背景事件處理失敗：%v", handleErr)
		}
	}
	if parser.calls.Load() != 1 {
		t.Fatalf("兩次派送後 worker 應只認領並解析一次：%d", parser.calls.Load())
	}
	job, _, err = store.Get(context.Background(), pending.JobID)
	if err != nil || job.Status != jobStatusCompleted || job.WorkerClaimedAt == nil || job.DispatchConfirmedAt == nil {
		t.Fatalf("worker 完成後任務應為 completed 並保留派送與認領時間：job=%+v err=%v", job, err)
	}
}

// 重送遇到處理中、未逾期、沒有派送確認也沒有認領的任務時，重新派送同一個任務，
// 並沿用同樣的三類結果：已確認回 202、結果不明回 503 且任務維持處理中、確定拒絕持久化 failed 並回 500。
func TestReplayOfUnconfirmedJobRedispatchesAndClassifiesOutcome(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	cases := []struct {
		// name 是子測試名稱，說明這個案例的派送結果。
		name string
		// dispatchErr 是派送器要回傳的錯誤；nil 代表派送已確認。
		dispatchErr error
		// wantStatus 是預期的 HTTP 回應狀態碼。
		wantStatus int
		// wantJobStatus 是預期重送後任務的狀態。
		wantJobStatus string
		// wantConfirmed 代表預期任務是否已記錄派送確認時間。
		wantConfirmed bool
	}{
		{name: "confirmed", wantStatus: http.StatusAccepted, wantJobStatus: jobStatusProcessing, wantConfirmed: true},
		{name: "unknown outcome", dispatchErr: &DispatchFailure{Kind: DispatchOutcomeUnknown, Cause: errors.New("回應遺失")}, wantStatus: http.StatusServiceUnavailable, wantJobStatus: jobStatusProcessing},
		{name: "unclassified error is unknown", dispatchErr: errors.New("無法分類的錯誤"), wantStatus: http.StatusServiceUnavailable, wantJobStatus: jobStatusProcessing},
		{name: "definite rejection", dispatchErr: &DispatchFailure{Kind: DispatchRejected, Cause: errors.New("權限不足")}, wantStatus: http.StatusInternalServerError, wantJobStatus: jobStatusFailed},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			store := newMemoryJobStore()
			store.Seed(pending)
			dispatcher := &fakeDispatcher{err: testCase.dispatchErr}
			replayAt := pending.CreatedAt + 10
			submitter := NewSubmitter(store, dispatcher, fixedClock{now: time.Unix(replayAt, 0).UTC()}, readyParser)
			functionARN := "arn:aws:lambda:us-east-1:123456789012:function:agent-parser:staging"

			response := submitter.Handle(makeLambdaContext(functionARN), makeAPIGatewayRequest(pending.JobID, pending.BlogURL))
			if response.StatusCode != testCase.wantStatus {
				t.Fatalf("預期回覆 %d，實際為 %d：%s", testCase.wantStatus, response.StatusCode, response.Body)
			}
			if dispatcher.CallCount() != 1 || dispatcher.events[0].JobID != pending.JobID || dispatcher.arns[0] != functionARN {
				t.Fatalf("重送應以目前的 Lambda ARN 重新派送同一個任務一次：calls=%d events=%+v arns=%v", dispatcher.CallCount(), dispatcher.events, dispatcher.arns)
			}
			job, _, err := store.Get(context.Background(), pending.JobID)
			if err != nil || job.Status != testCase.wantJobStatus || job.WorkerClaimedAt != nil {
				t.Fatalf("重送後任務狀態不符：job=%+v err=%v", job, err)
			}
			if testCase.wantConfirmed != (job.DispatchConfirmedAt != nil) || (testCase.wantConfirmed && *job.DispatchConfirmedAt != replayAt) {
				t.Fatalf("派送確認時間不符：confirmed=%v job=%+v", testCase.wantConfirmed, job)
			}
			body := decodeAPIResponse(t, response)
			switch testCase.wantStatus {
			case http.StatusAccepted:
				if body.JobID != pending.JobID || body.Status != jobStatusProcessing {
					t.Fatalf("202 應回傳原任務 ID：%+v", body)
				}
			case http.StatusInternalServerError:
				if job.Result == nil || len(job.Result.Errors) != 1 || body.Error != wantDispatchRejectedMessage || body.Error != job.Result.Errors[0] {
					t.Fatalf("500 應回傳已持久化的白話錯誤說明：body=%+v job=%+v", body, job)
				}
			case http.StatusServiceUnavailable:
				if body.Error != wantServiceBusyMessage || job.Result != nil {
					t.Fatalf("503 應只帶白話的錯誤說明且任務不寫入結果：body=%+v job=%+v", body, job)
				}
			}
		})
	}
}

// TestReplayOfClaimedJobReturnsOriginalJobWithoutDispatch 驗證 worker 已認領的任務被重送時，回 202 與原任務 ID，不派送，也不改寫任務。
// spectra-scenario: backend-ai-photo-parser / Retry after the acceptance response is lost
func TestReplayOfClaimedJobReturnsOriginalJobWithoutDispatch(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	claimed := fixtures["claimed"]
	store := newMemoryJobStore()
	store.Seed(claimed)
	_, seededETag, err := store.Get(context.Background(), claimed.JobID)
	if err != nil {
		t.Fatalf("讀回種子任務失敗：%v", err)
	}
	dispatcher := &fakeDispatcher{}
	submitter := NewSubmitter(store, dispatcher, fixedClock{now: time.Unix(claimed.CreatedAt+60, 0).UTC()}, readyParser)

	response := submitter.Handle(context.Background(), makeAPIGatewayRequest(claimed.JobID, claimed.BlogURL))
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("已被認領的任務重送應回 202，實際為 %d：%s", response.StatusCode, response.Body)
	}
	if body := decodeAPIResponse(t, response); body.JobID != claimed.JobID || body.Status != jobStatusProcessing {
		t.Fatalf("重送應回傳原任務 ID：%+v", body)
	}
	_, etag, err := store.Get(context.Background(), claimed.JobID)
	if err != nil || etag != seededETag || dispatcher.CallCount() != 0 {
		t.Fatalf("已認領任務的重送不可派送或改寫任務：calls=%d etag=%q 原 etag=%q err=%v", dispatcher.CallCount(), etag, seededETag, err)
	}
}

// 重送遇到已失敗的任務：回 500 與已持久化的第一則可顯示錯誤；沒有可顯示錯誤時用通用說明。
// 不派送，也不改寫任務。
func TestReplayOfFailedJobReturnsPersistedErrorWithoutRedispatch(t *testing.T) {
	// firstDisplayableError 是任務結果裡第一則可顯示的錯誤說明，預期回應會帶這一則。
	const firstDisplayableError = "文章內容無法解析，請改用其他文章。"
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	cases := []struct {
		// name 是子測試名稱，說明這個案例已保存的錯誤內容。
		name string
		// result 是失敗任務裡已保存的結果；nil 代表任務沒有結果。
		result *JobResult
		// wantError 是預期回應帶的錯誤說明。
		wantError string
	}{
		{
			name:      "first displayable error",
			result:    &JobResult{ImageURLs: []string{}, Errors: []string{"", "   ", firstDisplayableError, "第二則錯誤說明"}},
			wantError: firstDisplayableError,
		},
		{name: "no errors recorded", result: &JobResult{ImageURLs: []string{}, Errors: []string{}}, wantError: wantFailedFallbackMessage},
		{name: "blank errors only", result: &JobResult{ImageURLs: []string{}, Errors: []string{"", "  "}}, wantError: wantFailedFallbackMessage},
		{name: "no result recorded", result: nil, wantError: wantFailedFallbackMessage},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			failed := pending
			failed.Status = jobStatusFailed
			failed.Result = testCase.result
			failedAt := pending.CreatedAt + 5
			failed.UpdatedAt = &failedAt
			store := newMemoryJobStore()
			store.Seed(failed)
			_, seededETag, err := store.Get(context.Background(), failed.JobID)
			if err != nil {
				t.Fatalf("讀回種子任務失敗：%v", err)
			}
			dispatcher := &fakeDispatcher{}
			submitter := NewSubmitter(store, dispatcher, fixedClock{now: time.Unix(pending.CreatedAt+10, 0).UTC()}, readyParser)

			response := submitter.Handle(context.Background(), makeAPIGatewayRequest(failed.JobID, failed.BlogURL))
			if response.StatusCode != http.StatusInternalServerError {
				t.Fatalf("已失敗任務的重送應回 500，實際為 %d：%s", response.StatusCode, response.Body)
			}
			if body := decodeAPIResponse(t, response); body.Error != testCase.wantError || body.JobID != "" || body.Status != "" {
				t.Fatalf("500 應只帶已持久化的錯誤說明：%+v", body)
			}
			_, etag, err := store.Get(context.Background(), failed.JobID)
			if err != nil || etag != seededETag || dispatcher.CallCount() != 0 {
				t.Fatalf("已失敗任務的重送不可派送或改寫任務：calls=%d etag=%q 原 etag=%q err=%v", dispatcher.CallCount(), etag, seededETag, err)
			}
		})
	}
}

// 派送被確定拒絕而持久化 failed 之後，同一把 key 重送得到同一則錯誤說明，不再派送。
func TestReplayAfterDefiniteRejectionReturnsSamePersistedError(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	store := newMemoryJobStore()
	invoke := &fakeLambdaInvoker{err: lambdaHTTPResponseError(http.StatusForbidden, "AccessDeniedException", smithy.FaultUnknown)}
	submitter := NewSubmitter(store, NewLambdaDispatcher(invoke), fixedClock{now: time.Unix(pending.CreatedAt, 0).UTC()}, readyParser)
	ctx := makeLambdaContext("arn:aws:lambda:us-east-1:123456789012:function:agent-parser:staging")
	request := makeAPIGatewayRequest(pending.JobID, pending.BlogURL)

	firstResponse := submitter.Handle(ctx, request)
	if firstResponse.StatusCode != http.StatusInternalServerError {
		t.Fatalf("首次派送遭拒應回 500，實際為 %d：%s", firstResponse.StatusCode, firstResponse.Body)
	}
	_, etagAfterFirst, err := store.Get(context.Background(), pending.JobID)
	if err != nil {
		t.Fatalf("讀回失敗任務失敗：%v", err)
	}
	invoke.input = nil

	retryResponse := submitter.Handle(ctx, request)
	if retryResponse.StatusCode != http.StatusInternalServerError {
		t.Fatalf("重送遇到已失敗任務應回 500，實際為 %d：%s", retryResponse.StatusCode, retryResponse.Body)
	}
	firstBody, retryBody := decodeAPIResponse(t, firstResponse), decodeAPIResponse(t, retryResponse)
	if firstBody.Error == "" || retryBody.Error != firstBody.Error {
		t.Fatalf("重送應回傳與首次相同的已持久化錯誤：first=%+v retry=%+v", firstBody, retryBody)
	}
	_, etagAfterRetry, err := store.Get(context.Background(), pending.JobID)
	if err != nil || etagAfterRetry != etagAfterFirst || invoke.input != nil {
		t.Fatalf("已失敗任務的重送不可再次呼叫 Lambda 或改寫任務：invoked=%v etag=%q 原 etag=%q err=%v", invoke.input != nil, etagAfterRetry, etagAfterFirst, err)
	}
}

// TestS3JobStoreRequiresExplicitBucketName 驗證沒有設定儲存桶名稱 (只有空白) 時，建立任務儲存會回傳 ErrS3BucketRequired，
// 而不是退回使用預設儲存桶。
func TestS3JobStoreRequiresExplicitBucketName(t *testing.T) {
	_, err := NewS3JobStore(&fakeS3Client{}, "  ")
	if !errors.Is(err, ErrS3BucketRequired) {
		t.Fatalf("缺少 S3_BUCKET_NAME 應安全回錯，實際錯誤為 %v", err)
	}
}

// TestS3JobStoreUsesNativeCreateAndUpdateConditions 驗證任務儲存建立時使用 S3 原生的 If-None-Match 條件、
// 更新時使用 If-Match ETag，且物件 key 是 jobs/{job_id}/{job_id}_results.json。
func TestS3JobStoreUsesNativeCreateAndUpdateConditions(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	client := &fakeS3Client{}
	store, err := NewS3JobStore(client, "test-ai-jobs")
	if err != nil {
		t.Fatalf("建立 S3 store 失敗：%v", err)
	}
	job := fixtures["new_pending"]
	etag, err := store.CreateIfAbsent(context.Background(), job)
	if err != nil {
		t.Fatalf("建立 fixture 任務失敗：%v", err)
	}
	if len(client.putInputs) != 1 || aws.ToString(client.putInputs[0].IfNoneMatch) != "*" {
		t.Fatalf("建立任務應使用 S3 If-None-Match 條件：%+v", client.putInputs)
	}
	expectedKey := fmt.Sprintf("jobs/%s/%s_results.json", job.JobID, job.JobID)
	if aws.ToString(client.putInputs[0].Key) != expectedKey {
		t.Fatalf("S3 任務 key 錯誤：%q", aws.ToString(client.putInputs[0].Key))
	}
	confirmedAt := job.CreatedAt + 10
	job.DispatchConfirmedAt = &confirmedAt
	job.UpdatedAt = &confirmedAt
	if err := store.UpdateIfMatch(context.Background(), job, etag); err != nil {
		t.Fatalf("條件更新 fixture 任務失敗：%v", err)
	}
	update := client.putInputs[1]
	if aws.ToString(update.IfMatch) != `"fixture-etag"` || update.IfNoneMatch != nil {
		t.Fatalf("更新任務應使用原生 If-Match ETag：%+v", update)
	}
}
