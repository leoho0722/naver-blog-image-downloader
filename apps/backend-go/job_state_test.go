package main

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

// stateTestStartBeforeExpiry 是測試時鐘開始時比任務期限早多久：保存結果的預留時間 (deadlineTestReserve) 再加 30 秒，
// 讓解析器能在解析期限內啟動；時鐘再快轉同樣的時間，就剛好走到任務期限。
const stateTestStartBeforeExpiry = deadlineTestReserve + 30*time.Second

// stateTestParser 是解析器替身：可預先指定要回傳的結果、診斷資料與錯誤，並記錄被呼叫幾次。
type stateTestParser struct {
	// result 是替身要回傳的解析結果；沒有指定時是零值的空結果。
	result JobResult
	// diagnostics 是替身回傳給 worker 的模型呼叫診斷資料，預設為空。
	diagnostics ParseDiagnostics
	// err 是替身要回傳的解析錯誤；nil 代表解析成功。
	err error
	// calls 記錄 Parse 被呼叫的次數。
	calls int
}

// Parse 計一次呼叫後，回傳預先指定的內容。
func (p *stateTestParser) Parse(context.Context, string) (JobResult, ParseDiagnostics, error) {
	p.calls++
	return p.result, p.diagnostics, p.err
}

// advancingStateClock 是可手動快轉的時鐘替身，用來模擬「解析進行中時間走到期限」。
type advancingStateClock struct {
	// now 是目前的假時間，Advance 會把它往後推進。
	now time.Time
}

// Now 回傳目前的假時間。
func (c *advancingStateClock) Now() time.Time {
	return c.now
}

// Advance 把假時間往後快轉指定的長度。
func (c *advancingStateClock) Advance(duration time.Duration) {
	c.now = c.now.Add(duration)
}

// deadlineAdvancingStateParser 是解析器替身：記錄開始解析的時間，回傳前把時鐘快轉指定的時間，
// 模擬解析在期限前開始、剛好到任務期限才結束。
type deadlineAdvancingStateParser struct {
	// clock 是與 worker 共用的假時鐘，替身在回傳前把它快轉 advance 的時間。
	clock *advancingStateClock
	// advance 是替身在回傳前把假時鐘快轉的時間。
	advance time.Duration
	// result 是替身最後要回傳的成功結果。
	result JobResult
	// calls 記錄 Parse 被呼叫的次數。
	calls int
	// startedAt 是開始解析當下的時間 (UTC Unix 秒)，在時鐘快轉之前記錄。
	startedAt int64
}

// Parse 記錄開始時間、快轉時鐘，再回傳預先指定的成功結果。
func (p *deadlineAdvancingStateParser) Parse(context.Context, string) (JobResult, ParseDiagnostics, error) {
	p.calls++
	p.startedAt = p.clock.Now().UTC().Unix()
	p.clock.Advance(p.advance)
	return p.result, ParseDiagnostics{}, nil
}

// TestWorkerPublishesCompletedResultBeforeDeadline 驗證期限內解析成功時，worker 只解析一次，並完整且保序地保存 completed 結果。
// spectra-scenario: backend-ai-photo-parser / Poll an AI job through Python
func TestWorkerPublishesCompletedResultBeforeDeadline(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	store := newMemoryJobStore()
	store.Seed(pending)
	expected := JobResult{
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
	parser := &stateTestParser{result: expected}
	worker := NewWorker(store, parser, fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()})

	err := worker.Handle(context.Background(), WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: pending.JobID})
	if err != nil || parser.calls != 1 {
		t.Fatalf("期限內解析應發布一次：err=%v calls=%d", err, parser.calls)
	}
	job, _, readErr := store.Get(context.Background(), pending.JobID)
	if readErr != nil || job.Status != jobStatusCompleted || job.Result == nil || !reflect.DeepEqual(*job.Result, expected) {
		t.Fatalf("期限內應保存完整且保序的解析結果：job=%+v err=%v", job, readErr)
	}
}

// TestCompletedWorkerRetryPreservesPublishedImageOrder 驗證已完成的任務收到重複的背景事件時，不會重新解析，已發布的照片順序維持不變。
// spectra-scenario: backend-ai-photo-parser / Retain a published index mapping on worker retry
func TestCompletedWorkerRetryPreservesPublishedImageOrder(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	completed := fixtures["completed"]
	store := newMemoryJobStore()
	store.Seed(completed)
	parser := &stateTestParser{}
	worker := NewWorker(store, parser, fixedClock{now: time.Unix(completed.ExpiresAt+60, 0).UTC()})

	err := worker.Handle(context.Background(), WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: completed.JobID})
	if err != nil || parser.calls != 0 {
		t.Fatalf("已完成任務重送不得重新解析：err=%v calls=%d", err, parser.calls)
	}
	job, _, readErr := store.Get(context.Background(), completed.JobID)
	if readErr != nil || job.Status != jobStatusCompleted || !reflect.DeepEqual(job.Result, completed.Result) {
		t.Fatalf("重送不得改變已發布的圖片索引順序：job=%+v err=%v", job, readErr)
	}
}

// TestWorkerUsesTerminalWinnerAfterFinalPublishConflict 驗證保存結果時，最後一次條件寫入輸給競爭者 (對方已寫入逾期 failed)，
// worker 採用已保存的終態而不覆蓋它，並且只寫一筆以該終態為準的合計紀錄。
// spectra-scenario: backend-ai-photo-parser / Resolve a race between polling and worker publication
func TestWorkerUsesTerminalWinnerAfterFinalPublishConflict(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	delegate := newMemoryJobStore()
	delegate.Seed(pending)
	clock := &advancingStateClock{now: time.Unix(pending.ExpiresAt, 0).UTC().Add(-stateTestStartBeforeExpiry)}
	winnerResult := JobResult{
		TotalImages: 0, SuccessfulDownloads: 0, FailureDownloads: 0,
		ImageURLs: []string{}, Errors: []string{"Python 狀態查詢已保存逾期失敗。"}, ElapsedTime: 3600,
	}
	store := &finalPublishConflictStore{delegate: delegate, clock: clock, advance: stateTestStartBeforeExpiry, winnerResult: winnerResult}
	parser := &stateTestParser{result: JobResult{
		TotalImages: 1, SuccessfulDownloads: 1, FailureDownloads: 0,
		ImageURLs: []string{"https://blogfiles.pstatic.net/fixture/late-photo.jpg?type=w3840"},
		Errors:    []string{}, ElapsedTime: 60,
	}}
	logger, logs := newCapturedLogs()
	worker := NewWorker(store, parser, clock, WithWorkerLogger(logger))

	err := worker.Handle(context.Background(), WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: pending.JobID})
	if err != nil || parser.calls != 1 {
		t.Fatalf("競爭後應採用已保存終態：err=%v calls=%d", err, parser.calls)
	}
	job, _, readErr := delegate.Get(context.Background(), pending.JobID)
	if readErr != nil || job.Status != jobStatusFailed || job.Result == nil || !reflect.DeepEqual(*job.Result, winnerResult) {
		t.Fatalf("最後一次 CAS 競爭後不得覆蓋 Python 保存的終態：job=%+v err=%v", job, readErr)
	}
	if store.updates != maxConditionalWrites+1 {
		t.Fatalf("測試未抵達最後一次 CAS：updates=%d", store.updates)
	}
	// 終態由 Python 狀態查詢保存，合計紀錄採用實際保存的終態。
	requireOneSummary(t, logs, pending.JobID, "failed")
}

// TestWorkerFinalClaimReadExpiredReturnsRetryableConflict 驗證認領反覆競爭後，最後重讀到的是已逾期但仍在處理中的任務時，
// worker 不啟動解析，回傳可重試的競爭錯誤。
// spectra-scenario: backend-ai-photo-parser / Reject a late worker result without a status poll
func TestWorkerFinalClaimReadExpiredReturnsRetryableConflict(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	delegate := newMemoryJobStore()
	delegate.Seed(pending)
	clock := &advancingStateClock{now: time.Unix(pending.ExpiresAt-1, 0).UTC()}
	store := &finalClaimReadConflictStore{delegate: delegate, clock: clock}
	parser := &stateTestParser{}
	worker := NewWorker(store, parser, clock)

	err := worker.Handle(context.Background(), WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: pending.JobID})
	if !errors.Is(err, ErrWriteConflict) || parser.calls != 0 {
		t.Fatalf("最後重讀仍為逾期 processing 時應要求重試：err=%v calls=%d", err, parser.calls)
	}
	job, _, readErr := delegate.Get(context.Background(), pending.JobID)
	if readErr != nil || job.Status != jobStatusProcessing || job.WorkerClaimedAt == nil {
		t.Fatalf("測試應保留競爭勝方的 processing 認領：job=%+v err=%v", job, readErr)
	}
}

// TestWorkerPersistsFailureWhenSuccessfulParseFinishesAtDeadline 驗證解析在期限前開始、期限到達後才成功返回時，
// worker 不發布照片，改保存帶錯誤說明的 failed，並寫一筆合計紀錄。
// spectra-scenario: backend-ai-photo-parser / Reject a late worker result without a status poll
func TestWorkerPersistsFailureWhenSuccessfulParseFinishesAtDeadline(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	store := newMemoryJobStore()
	store.Seed(pending)
	clock := &advancingStateClock{now: time.Unix(pending.ExpiresAt, 0).UTC().Add(-stateTestStartBeforeExpiry)}
	parser := &deadlineAdvancingStateParser{
		clock:   clock,
		advance: stateTestStartBeforeExpiry,
		result: JobResult{
			TotalImages:         1,
			SuccessfulDownloads: 1,
			FailureDownloads:    0,
			ImageURLs:           []string{"https://blogfiles.pstatic.net/fixture/late-photo.jpg?type=w3840"},
			Errors:              []string{},
			ElapsedTime:         60,
		},
	}
	logger, logs := newCapturedLogs()
	worker := NewWorker(store, parser, clock, WithWorkerLogger(logger))

	err := worker.Handle(context.Background(), WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: pending.JobID})
	if err != nil || parser.calls != 1 {
		t.Fatalf("期限前啟動的成功解析應由 worker 收斂：err=%v calls=%d", err, parser.calls)
	}
	if parser.startedAt >= pending.ExpiresAt || clock.Now().UTC().Unix() < pending.ExpiresAt {
		t.Fatalf("解析應在期限前開始並於期限到達後返回：started=%d now=%d expires=%d", parser.startedAt, clock.Now().UTC().Unix(), pending.ExpiresAt)
	}

	job, _, readErr := store.Get(context.Background(), pending.JobID)
	if readErr != nil || job.Status != jobStatusFailed || job.Result == nil {
		t.Fatalf("期限到達時 worker 應持久化 failed：job=%+v err=%v", job, readErr)
	}
	if len(job.Result.Errors) == 0 || len(job.Result.ImageURLs) != 0 {
		t.Fatalf("逾期結果應保留錯誤且不得發布照片：result=%+v", job.Result)
	}
	requireOneSummary(t, logs, pending.JobID, "failed")
}

// TestWorkerPersistsParserErrorAsFailedResult 驗證解析器回傳錯誤時，worker 把任務保存為 failed，
// 結果含一則錯誤說明與空的照片清單，事件正常結束。
func TestWorkerPersistsParserErrorAsFailedResult(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	store := newMemoryJobStore()
	store.Seed(pending)
	parser := &stateTestParser{err: errors.New("無法讀取文章來源")}
	worker := NewWorker(store, parser, fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()})

	err := worker.Handle(context.Background(), WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: pending.JobID})
	if err != nil || parser.calls != 1 {
		t.Fatalf("解析失敗應持久化後完成事件：err=%v calls=%d", err, parser.calls)
	}
	job, _, readErr := store.Get(context.Background(), pending.JobID)
	if readErr != nil || job.Status != jobStatusFailed || job.Result == nil || len(job.Result.Errors) != 1 || job.Result.ImageURLs == nil {
		t.Fatalf("解析錯誤應保存完整 failed 結果：job=%+v err=%v", job, readErr)
	}
}

// TestWorkerWithUnavailableParserKeepsTerminalWinnerAfterConflict 驗證解析器不可用而收斂為 failed 時，
// 若寫入因競爭失敗、重讀發現別人已寫入終態，worker 採用該終態且不再寫入。
// spectra-scenario: backend-ai-photo-parser / Fail a delivered job when the parser is unavailable
func TestWorkerWithUnavailableParserKeepsTerminalWinnerAfterConflict(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	delegate := newMemoryJobStore()
	delegate.Seed(pending)
	winnerResult := JobResult{
		TotalImages: 0, SuccessfulDownloads: 0, FailureDownloads: 0,
		ImageURLs: []string{}, Errors: []string{"Python 狀態查詢已保存的失敗結果。"}, ElapsedTime: 31,
	}
	store := &rivalWriteStore{delegate: delegate, rival: func(current Job) Job {
		updatedAt := current.CreatedAt + 31
		current.Status = jobStatusFailed
		current.UpdatedAt = &updatedAt
		current.Result = &winnerResult
		return current
	}}
	worker := workerWithProductionParser(store, fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}, nil, errors.New("缺少 AI 設定"))

	err := worker.Handle(context.Background(), WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: pending.JobID})
	if err != nil {
		t.Fatalf("條件寫入競爭後應重讀並採用已保存終態：%v", err)
	}
	job, _, readErr := delegate.Get(context.Background(), pending.JobID)
	if readErr != nil || job.Status != jobStatusFailed || job.Result == nil || !reflect.DeepEqual(*job.Result, winnerResult) {
		t.Fatalf("競爭勝方的終態不得被覆寫：job=%+v err=%v", job, readErr)
	}
	if store.updates != 1 {
		t.Fatalf("重讀到終態後不應再次寫入：updates=%d", store.updates)
	}
}

// TestWorkerWithUnavailableParserRetriesAfterConflictWhileProcessing 驗證解析器不可用而收斂為 failed 時，
// 若競爭後任務仍在處理中，worker 依新的 ETag 再寫一次。
// spectra-scenario: backend-ai-photo-parser / Fail a delivered job when the parser is unavailable
func TestWorkerWithUnavailableParserRetriesAfterConflictWhileProcessing(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	delegate := newMemoryJobStore()
	delegate.Seed(pending)
	// 競爭勝方只改動更新時間，任務仍在處理中，worker 應依新的 ETag 再寫一次。
	store := &rivalWriteStore{delegate: delegate, rival: func(current Job) Job {
		updatedAt := current.CreatedAt + 20
		current.UpdatedAt = &updatedAt
		return current
	}}
	worker := workerWithProductionParser(store, fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}, nil, errors.New("缺少 AI 設定"))

	err := worker.Handle(context.Background(), WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: pending.JobID})
	if err != nil {
		t.Fatalf("條件寫入競爭後應重讀並完成收斂：%v", err)
	}
	job, _, readErr := delegate.Get(context.Background(), pending.JobID)
	if readErr != nil || job.Status != jobStatusFailed || job.WorkerClaimedAt != nil || job.Result == nil || len(job.Result.Errors) != 1 {
		t.Fatalf("重讀後仍在處理中的任務應收斂為 failed：job=%+v err=%v", job, readErr)
	}
	if store.updates != 2 {
		t.Fatalf("應先遇到一次競爭再成功寫入一次：updates=%d", store.updates)
	}
}

// TestOversizedResultConvergesToReadableFailedJob 驗證解析結果超過 S3 任務文件大小上限時，儲存層在送出前就拒絕，
// worker 改保存小型的 failed 任務，讓 Python 與 Web 仍讀得回來。
func TestOversizedResultConvergesToReadableFailedJob(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	largeJob := pending
	largeJob.Result = &JobResult{ImageURLs: []string{strings.Repeat("x", maxStoredJobBytes)}, Errors: []string{}}
	s3Client := &fakeS3Client{}
	s3Store, err := NewS3JobStore(s3Client, "test-ai-jobs")
	if err != nil {
		t.Fatalf("建立 S3 store 失敗：%v", err)
	}
	if err := s3Store.UpdateIfMatch(context.Background(), largeJob, `"fixture-etag"`); !errors.Is(err, ErrStoredJobTooLarge) || len(s3Client.putInputs) != 0 {
		t.Fatalf("S3 store 應在送出超限寫入前回錯：err=%v puts=%d", err, len(s3Client.putInputs))
	}

	delegate := newMemoryJobStore()
	delegate.Seed(pending)
	store := &boundedStateJobStore{delegate: delegate}
	parser := &stateTestParser{result: *largeJob.Result}
	logger, logs := newCapturedLogs()
	worker := NewWorker(store, parser, fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}, WithWorkerLogger(logger))
	if err := worker.Handle(context.Background(), WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: pending.JobID}); err != nil {
		t.Fatalf("超限結果應收斂成可讀的 failed 任務：%v", err)
	}
	job, _, readErr := delegate.Get(context.Background(), pending.JobID)
	if readErr != nil || job.Status != jobStatusFailed || job.Result == nil || len(job.Result.ImageURLs) != 0 || len(job.Result.Errors) != 1 {
		t.Fatalf("超限解析結果未收斂為小型 failed 文件：job=%+v err=%v", job, readErr)
	}
	// 給使用者看的是白話說明，S3 與大小上限這類技術細節改寫進紀錄。
	if job.Result.Errors[0] != wantResultTooLargeMessage {
		t.Fatalf("超限任務應保存白話說明：預期 %q，實際 %q", wantResultTooLargeMessage, job.Result.Errors[0])
	}
	requirePlainLanguage(t, job.Result.Errors[0])
	tooLarge := recordsWithEvent(logs.records(t), "result_too_large")
	if len(tooLarge) != 1 || tooLarge[0]["job_id"] != pending.JobID || tooLarge[0]["level"] != "WARN" ||
		numberField(t, tooLarge[0], "image_url_count") != 1 || numberField(t, tooLarge[0], "max_stored_job_bytes") != float64(1<<20) {
		t.Fatalf("應記錄一筆帶任務 ID、照片數量與大小上限的 warn 紀錄：%s", logs.text())
	}
	requireNoSecretsInLogs(t, logs, "xxxxxxxx", pending.BlogURL)
	encoded, err := json.Marshal(job)
	if err != nil || len(encoded) > maxStoredJobBytes {
		t.Fatalf("failed 任務仍超過 S3 讀取上限：size=%d err=%v", len(encoded), err)
	}
}

// finalPublishConflictStore 是儲存替身：第一次更新 (認領) 照常成功，之後的發布寫入都回報 ETag 不符；
// 到最後一次寫入前，先替「競爭者」寫入 failed 終態，再回報 ETag 不符，模擬 worker 發布結果時輸給競爭者。
type finalPublishConflictStore struct {
	// delegate 是底層的記憶體儲存，實際保存任務。
	delegate *memoryJobStore
	// clock 是與 worker 共用的假時鐘，最後一次寫入前快轉 advance 的時間，並以快轉後的時間作為競爭者寫入的更新時間。
	clock *advancingStateClock
	// advance 是最後一次寫入前把假時鐘快轉的時間，讓競爭者在任務期限到達時寫入 failed 終態。
	advance time.Duration
	// winnerResult 是「競爭者」寫入 failed 終態時使用的結果。
	winnerResult JobResult
	// updates 記錄 UpdateIfMatch 已被呼叫的次數 (含回報 ETag 不符的)，用來判斷現在是第幾次寫入。
	updates int
}

// CreateIfAbsent 直接轉給底層的記憶體儲存。
func (s *finalPublishConflictStore) CreateIfAbsent(ctx context.Context, job Job) (string, error) {
	return s.delegate.CreateIfAbsent(ctx, job)
}

// Get 直接轉給底層的記憶體儲存。
func (s *finalPublishConflictStore) Get(ctx context.Context, jobID string) (Job, string, error) {
	return s.delegate.Get(ctx, jobID)
}

// UpdateIfMatch 依第幾次更新決定行為：第 1 次照常寫入，之後都回報 ETag 不符，最後一次則先寫入競爭者的終態。
func (s *finalPublishConflictStore) UpdateIfMatch(ctx context.Context, job Job, etag string) error {
	s.updates++
	if s.updates == 1 {
		return s.delegate.UpdateIfMatch(ctx, job, etag)
	}
	if s.updates < maxConditionalWrites+1 {
		return ErrPrecondition
	}

	s.clock.Advance(s.advance)
	winner, winnerETag, err := s.delegate.Get(ctx, job.JobID)
	if err != nil {
		return err
	}
	winner.Status = jobStatusFailed
	winner.Result = &s.winnerResult
	updatedAt := s.clock.Now().UTC().Unix()
	winner.UpdatedAt = &updatedAt
	if err := s.delegate.UpdateIfMatch(ctx, winner, winnerETag); err != nil {
		return err
	}
	return ErrPrecondition
}

// finalClaimReadConflictStore 是儲存替身：所有條件更新都回報 ETag 不符；到第 maxConditionalWrites+1 次讀取時，
// 先替「競爭者」寫入認領並把時鐘走過期限，模擬 worker 認領輸給競爭者，且任務在最後重讀時已逾期。
type finalClaimReadConflictStore struct {
	// delegate 是底層的記憶體儲存，實際保存任務。
	delegate *memoryJobStore
	// clock 是與 worker 共用的假時鐘，最後一次重讀前快轉 1 秒，讓時間剛好走到任務期限。
	clock *advancingStateClock
	// reads 記錄 Get 已被呼叫的次數，用來判斷現在是不是「最後一次重讀」。
	reads int
}

// CreateIfAbsent 直接轉給底層的記憶體儲存。
func (s *finalClaimReadConflictStore) CreateIfAbsent(ctx context.Context, job Job) (string, error) {
	return s.delegate.CreateIfAbsent(ctx, job)
}

// Get 在最後一次重讀前，先替競爭者寫入認領並快轉時鐘，再回傳任務。
func (s *finalClaimReadConflictStore) Get(ctx context.Context, jobID string) (Job, string, error) {
	s.reads++
	if s.reads == maxConditionalWrites+1 {
		job, etag, err := s.delegate.Get(ctx, jobID)
		if err != nil {
			return Job{}, "", err
		}
		claimedAt := job.ExpiresAt
		job.WorkerClaimedAt = &claimedAt
		job.UpdatedAt = &claimedAt
		if err := s.delegate.UpdateIfMatch(ctx, job, etag); err != nil {
			return Job{}, "", err
		}
		s.clock.Advance(time.Second)
	}
	return s.delegate.Get(ctx, jobID)
}

// UpdateIfMatch 一律回報 ETag 不符，讓 worker 的每一次認領都輸給競爭者。
func (s *finalClaimReadConflictStore) UpdateIfMatch(context.Context, Job, string) error {
	return ErrPrecondition
}

// boundedStateJobStore 是儲存替身：更新前套用和正式 S3 儲存相同的大小上限，用來驗證超大結果會被收斂成小型的 failed 任務。
type boundedStateJobStore struct {
	// delegate 是底層的記憶體儲存，通過大小檢查的寫入才會交給它保存。
	delegate *memoryJobStore
}

// CreateIfAbsent 直接轉給底層的記憶體儲存。
func (s *boundedStateJobStore) CreateIfAbsent(ctx context.Context, job Job) (string, error) {
	return s.delegate.CreateIfAbsent(ctx, job)
}

// Get 直接轉給底層的記憶體儲存。
func (s *boundedStateJobStore) Get(ctx context.Context, jobID string) (Job, string, error) {
	return s.delegate.Get(ctx, jobID)
}

// UpdateIfMatch 先檢查任務編碼後是否超過大小上限，超過就回傳錯誤，沒超過才寫入底層儲存。
func (s *boundedStateJobStore) UpdateIfMatch(ctx context.Context, job Job, etag string) error {
	if _, err := marshalStoredJob(job); err != nil {
		return err
	}
	return s.delegate.UpdateIfMatch(ctx, job, etag)
}

// rivalWriteStore 在第一次條件寫入前先讓另一個寫入者改動任務，模擬 S3 ETag 競爭。
// 第一次寫入因此使用過期的 ETag 而被拒絕，之後的寫入照常轉給底層儲存。
type rivalWriteStore struct {
	// delegate 是底層的記憶體儲存，實際保存任務。
	delegate *memoryJobStore
	// rival 模擬另一個寫入者：收到目前的任務，回傳競爭者要寫入的版本。
	rival func(Job) Job
	// updates 記錄 UpdateIfMatch 已被呼叫的次數；第 1 次呼叫時會先套用競爭者的改動。
	updates int
}

// CreateIfAbsent 直接轉給底層的記憶體儲存。
func (s *rivalWriteStore) CreateIfAbsent(ctx context.Context, job Job) (string, error) {
	return s.delegate.CreateIfAbsent(ctx, job)
}

// Get 直接轉給底層的記憶體儲存。
func (s *rivalWriteStore) Get(ctx context.Context, jobID string) (Job, string, error) {
	return s.delegate.Get(ctx, jobID)
}

// UpdateIfMatch 在第一次寫入前先套用競爭者的改動 (ETag 隨之改變)，所以第一次寫入會因 ETag 過期而被拒絕；之後照常寫入。
func (s *rivalWriteStore) UpdateIfMatch(ctx context.Context, job Job, etag string) error {
	s.updates++
	if s.updates == 1 {
		current, currentETag, err := s.delegate.Get(ctx, job.JobID)
		if err != nil {
			return err
		}
		if err := s.delegate.UpdateIfMatch(ctx, s.rival(current), currentETag); err != nil {
			return err
		}
	}
	return s.delegate.UpdateIfMatch(ctx, job, etag)
}
