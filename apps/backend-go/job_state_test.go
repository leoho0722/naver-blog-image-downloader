package main

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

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

// TestWorkerSendsCompletedResultBeforeDeadline 驗證期限內解析成功時，worker 只解析一次，認領後送一次 complete，
// 帶解析器回傳的完整且保序的結果與認領時的認領代號，不送 fail；送出成功後寫一筆狀態為 completed 的合計紀錄。
// spectra-scenario: backend-ai-photo-parser / Poll an AI job through Python
func TestWorkerSendsCompletedResultBeforeDeadline(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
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
	harness := newWorkerHarness(t, parser, fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}, claimedJobOf(pending, pending.CreatedAt+30))

	err := harness.handle(pending.JobID)
	if err != nil || parser.calls != 1 {
		t.Fatalf("期限內解析應送一次 complete：err=%v calls=%d", err, parser.calls)
	}
	requireOperations(t, harness.jobService, JobServiceOperationClaim, JobServiceOperationComplete)
	token := requireClaimTokens(t, harness.jobService, pending.JobID)
	complete := harness.jobService.CallsOf(JobServiceOperationComplete)[0]
	if complete.claimToken != token || complete.result == nil || !reflect.DeepEqual(*complete.result, expected) {
		t.Fatalf("complete 應帶認領時的認領代號與完整且保序的解析結果：%+v", complete)
	}
	requireOneSummary(t, harness.logs, pending.JobID, "completed")
}

// TestCompletedWorkerRetryPreservesPublishedImageOrder 驗證已完成的任務收到重複的背景事件時，claim 得到 not_processing，
// worker 不重新解析，也不送 complete 或 fail，所以已發布的照片順序維持不變，不寫合計紀錄。
// spectra-scenario: backend-ai-photo-parser / Retain a published index mapping on worker retry
func TestCompletedWorkerRetryPreservesPublishedImageOrder(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	completed := fixtures["completed"]
	completedStatus := jobStatusCompleted
	parser := &stateTestParser{}
	harness := newWorkerHarness(t, parser, fixedClock{now: time.Unix(completed.ExpiresAt+60, 0).UTC()}, completed)
	harness.jobService.claimReplies = []claimReply{claimErrorReply(&JobServiceRuleError{Operation: JobServiceOperationClaim, Code: JobServiceErrorCodeNotProcessing, Status: &completedStatus})}

	err := harness.handle(completed.JobID)
	if err != nil || parser.calls != 0 {
		t.Fatalf("已完成任務重送不得重新解析：err=%v calls=%d", err, parser.calls)
	}
	requireOperations(t, harness.jobService, JobServiceOperationClaim)
	if summaries := recordsWithEvent(harness.logs.records(t), "job_summary"); len(summaries) != 0 {
		t.Fatalf("已完成任務重送不應再寫合計紀錄：%s", harness.logs.text())
	}
}

// TestWorkerSendsParserErrorAsFailedResult 驗證解析器回傳錯誤時，worker 認領後送一次 fail，結果含一則錯誤說明與空的照片清單，
// 不送 complete，事件正常結束。
func TestWorkerSendsParserErrorAsFailedResult(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	parser := &stateTestParser{err: errors.New("無法讀取文章來源")}
	harness := newWorkerHarness(t, parser, fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}, claimedJobOf(pending, pending.CreatedAt+30))

	err := harness.handle(pending.JobID)
	if err != nil || parser.calls != 1 {
		t.Fatalf("解析失敗應送 fail 後完成事件：err=%v calls=%d", err, parser.calls)
	}
	requireOperations(t, harness.jobService, JobServiceOperationClaim, JobServiceOperationFail)
	fail := harness.jobService.CallsOf(JobServiceOperationFail)[0]
	if fail.timedOut || fail.result == nil || len(fail.result.Errors) != 1 || len(fail.result.ImageURLs) != 0 {
		t.Fatalf("解析錯誤應送出只含一則說明、沒有照片的 fail：%+v", fail)
	}
}

// TestS3JobStoreRejectsOversizedJobBeforeSending 驗證解析結果超過 S3 任務文件大小上限時，S3 儲存層在送出前就拒絕，不呼叫 S3。
// S3 任務儲存已經沒有 worker 使用，這個測試隨 S3 任務儲存一起移除 (另一個任務處理)；
// worker 對太大的解析結果的處理，改由 TestWorkerSendsFailWhenCompleteRequestIsLargerThan256KiB 驗證。
func TestS3JobStoreRejectsOversizedJobBeforeSending(t *testing.T) {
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
}
