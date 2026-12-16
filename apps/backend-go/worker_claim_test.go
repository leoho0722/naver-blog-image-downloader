package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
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
	// deadlineTestTimeoutMessage 是解析期限到了、任務以逾時失敗收斂時，預期保存給使用者看的說明。
	deadlineTestTimeoutMessage = "AI 解析逾時，請重新提交文章。"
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

// TestDuplicateWorkerEventsOnlyEnterParserOnce 驗證兩個相同的背景事件同時到達時，只有一個能認領任務並啟動解析，
// 兩個事件都正常結束，任務最後是 completed 並保留認領時間。
// spectra-scenario: backend-ai-photo-parser / Retry after the acceptance response is lost
// spectra-scenario: backend-ai-photo-parser / Retain a published index mapping on worker retry
func TestDuplicateWorkerEventsOnlyEnterParserOnce(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	store := newMemoryJobStore()
	store.Seed(pending)
	parser := &countingParser{}
	worker := NewWorker(store, parser, fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()})
	event := WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: pending.JobID}

	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			results <- worker.Handle(context.Background(), event)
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
	job, _, err := store.Get(context.Background(), pending.JobID)
	if err != nil {
		t.Fatalf("讀回認領任務失敗：%v", err)
	}
	expectedResult := &JobResult{
		TotalImages:         1,
		SuccessfulDownloads: 1,
		FailureDownloads:    0,
		ImageURLs:           []string{"https://blogfiles.pstatic.net/fixture/parser-substitute.jpg?type=w3840"},
		Errors:              []string{},
		ElapsedTime:         1.25,
	}
	if job.Status != jobStatusCompleted || !reflect.DeepEqual(job.Result, expectedResult) || job.WorkerClaimedAt == nil {
		t.Fatalf("解析結果未以原欄位寫入完成任務：%+v", job)
	}
}

// TestWorkerWithUnavailableParserFailsJobOnceWithoutClaim 驗證解析器的設定永久有誤 (這裡是模型名稱格式錯誤) 而不可用時，
// worker 把任務一次收斂為 failed 且不認領；給使用者看的說明不含設定錯誤內容，紀錄只留分類；重複的事件不再寫入任務，也不再重複寫紀錄。
// spectra-scenario: backend-ai-photo-parser / Fail a delivered job when the parser is unavailable
func TestWorkerWithUnavailableParserFailsJobOnceWithoutClaim(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	store := newMemoryJobStore()
	store.Seed(pending)
	// 測試用的假金鑰字樣，用來確認設定錯誤的內部內容不會寫進給使用者看的文字。
	const leakedSetupText = "sk-fixture-secret-value"
	handledAt := pending.CreatedAt + 30
	logger, logs := newCapturedLogs()
	permanentErr := newParserSetupError(setupCategoryInvalidModel, "設定錯誤："+leakedSetupText)
	worker := workerWithProductionParser(store, fixedClock{now: time.Unix(handledAt, 0).UTC()}, nil, permanentErr, WithWorkerLogger(logger))
	event := WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: pending.JobID}

	if err := worker.Handle(context.Background(), event); err != nil {
		t.Fatalf("解析器不可用時應把任務收斂為 failed 後完成事件：%v", err)
	}
	job, etagAfterFirst, readErr := store.Get(context.Background(), pending.JobID)
	if readErr != nil || job.Status != jobStatusFailed || job.WorkerClaimedAt != nil || job.Result == nil {
		t.Fatalf("解析器不可用時應保存未認領的 failed 任務：job=%+v err=%v", job, readErr)
	}
	if job.UpdatedAt == nil || *job.UpdatedAt != handledAt {
		t.Fatalf("failed 任務應記錄寫入時間：%+v", job.UpdatedAt)
	}
	result := job.Result
	if len(result.Errors) != 1 || result.Errors[0] == "" || result.ImageURLs == nil || len(result.ImageURLs) != 0 ||
		result.TotalImages != 0 || result.SuccessfulDownloads != 0 || result.FailureDownloads != 0 {
		t.Fatalf("failed 任務應只帶一則說明且不含照片：%+v", result)
	}
	if strings.Contains(result.Errors[0], leakedSetupText) {
		t.Fatalf("給使用者看的錯誤說明不可含設定錯誤內容：%q", result.Errors[0])
	}
	if result.Errors[0] != wantParserUnavailableMessage {
		t.Fatalf("解析器不可用的任務應保存白話說明：預期 %q，實際 %q", wantParserUnavailableMessage, result.Errors[0])
	}
	requirePlainLanguage(t, result.Errors[0])
	// 紀錄只含設定錯誤的分類，不含設定錯誤的內容。
	unavailable := recordsWithEvent(logs.records(t), "parser_unavailable")
	if len(unavailable) == 1 && (unavailable[0]["level"] != "ERROR" || unavailable[0]["msg"] != parserUnavailableFailedMessage) {
		t.Errorf("設定錯誤的紀錄應為 error 且說明任務已改為失敗：level=%v msg=%v", unavailable[0]["level"], unavailable[0]["msg"])
	}
	if len(unavailable) != 1 || unavailable[0]["job_id"] != pending.JobID || unavailable[0]["config_error"] != "invalid_model" {
		t.Fatalf("應記錄一筆帶任務 ID 與設定錯誤分類的紀錄：%s", logs.text())
	}
	requireOneSummary(t, logs, pending.JobID, "failed")
	requireNoSecretsInLogs(t, logs, leakedSetupText)
	recordCount := len(logs.records(t))

	// 重複事件看到終態後不再寫入，S3 ETag 維持不變，也不再重複寫紀錄。
	if err := worker.Handle(context.Background(), event); err != nil {
		t.Fatalf("重複事件應直接完成：%v", err)
	}
	if got := len(logs.records(t)); got != recordCount {
		t.Fatalf("重複事件不應再寫紀錄：before=%d after=%d", recordCount, got)
	}
	_, etagAfterSecond, readErr := store.Get(context.Background(), pending.JobID)
	if readErr != nil || etagAfterSecond != etagAfterFirst {
		t.Fatalf("重複事件不應重寫已 failed 的任務：etag=%q 原 etag=%q err=%v", etagAfterSecond, etagAfterFirst, readErr)
	}
}

// TestWorkerStoredErrorMessagesArePlainLanguage 驗證 worker 寫進任務、會顯示給使用者的固定說明 (逾期、解析器不可用)，
// 文字符合預期、而且不含任何內部用語；逾期說明也與 Python 後端保存的文字一致。
func TestWorkerStoredErrorMessagesArePlainLanguage(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	cases := []struct {
		// name 是子測試名稱，說明這個案例的任務收斂原因。
		name string
		// job 是依該原因收斂後的任務。
		job Job
		// want 是預期保存的說明文字。
		want string
	}{
		{name: "expired", job: expiredJob(pending, pending.ExpiresAt+1), want: deadlineTestTimeoutMessage},
		{name: "parser unavailable", job: parserUnavailableJob(pending, pending.CreatedAt+30), want: wantParserUnavailableMessage},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if testCase.job.Status != jobStatusFailed || testCase.job.Result == nil || !reflect.DeepEqual(testCase.job.Result.Errors, []string{testCase.want}) {
				t.Fatalf("任務應為 failed 並只帶預期的說明 %q：%+v", testCase.want, testCase.job)
			}
			requirePlainLanguage(t, testCase.job.Result.Errors[0])
		})
	}
}

// TestWorkerRecordsConfigurationErrorCategoryWhenParserUnavailable 驗證解析器因永久性設定錯誤而不可用時，
// 任務收斂為 failed，紀錄會依設定錯誤的種類寫入對應分類 (缺少金鑰、模型名稱格式錯誤、圖片主機未核准、secret 內容格式錯誤、沒有分類、沒有解析器)。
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
			store := newMemoryJobStore()
			store.Seed(pending)
			logger, logs := newCapturedLogs()
			worker := workerWithProductionParser(store, fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}, nil, testCase.setupErr, WithWorkerLogger(logger))

			if err := worker.Handle(context.Background(), WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: pending.JobID}); err != nil {
				t.Fatalf("解析器不可用時應把任務收斂為 failed 後完成事件：%v", err)
			}
			job, _, readErr := store.Get(context.Background(), pending.JobID)
			if readErr != nil || job.Status != jobStatusFailed || job.WorkerClaimedAt != nil {
				t.Fatalf("任務應為未認領的 failed：job=%+v err=%v", job, readErr)
			}
			unavailable := recordsWithEvent(logs.records(t), "parser_unavailable")
			if len(unavailable) != 1 || unavailable[0]["job_id"] != pending.JobID || unavailable[0]["config_error"] != testCase.wantCategory {
				t.Fatalf("紀錄應帶任務 ID 與設定錯誤分類 %q：%s", testCase.wantCategory, logs.text())
			}
		})
	}
}

// TestWorkerFailsJobForPermanentSecretErrorWithoutRereading 驗證 secret 內容格式錯誤這類永久性設定錯誤，
// 即使 worker 有重讀函式、也已經過了冷卻時間，仍不會重讀：任務以條件寫入收斂為 failed，紀錄帶永久性分類。
// spectra-scenario: backend-ai-photo-parser / Fail a delivered job when the parser is unavailable
func TestWorkerFailsJobForPermanentSecretErrorWithoutRereading(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	store := newMemoryJobStore()
	store.Seed(pending)
	getter := &fakeSecretGetter{output: secretStringOutput(`{"OTHER_FIELD":"value"}`)}
	_, setupErr := newProductionPhotoParser(context.Background(), reloadTestEnv(), fixedSecretClient(getter))
	assertSetupError(t, setupErr, "secret_invalid")
	logger, logs := newCapturedLogs()
	clock := &advancingClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}
	loads := 0
	worker := workerWithProductionParser(store, clock, nil, setupErr, WithWorkerLogger(logger),
		WithParserReloader(func(context.Context) (PhotoParser, error) {
			loads++
			return &countingParser{}, nil
		}))
	clock.Advance(reloadTestFarFuture)

	if err := worker.Handle(context.Background(), WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: pending.JobID}); err != nil {
		t.Fatalf("永久性設定錯誤應把任務收斂為 failed 後完成事件：%v", err)
	}
	job, _, readErr := store.Get(context.Background(), pending.JobID)
	if readErr != nil || job.Status != jobStatusFailed || job.WorkerClaimedAt != nil || job.Result == nil {
		t.Fatalf("任務應為未認領的 failed：job=%+v err=%v", job, readErr)
	}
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
// 任務維持 processing 且沒有被改寫或認領、回傳錯誤讓 Lambda 重送、紀錄帶暫時性分類且不含底層錯誤；
// 冷卻時間內重送的事件不會重讀 secret；冷卻時間過後 secret 恢復，重送的事件重讀成功，worker 認領任務並完成解析。
// spectra-scenario: backend-ai-photo-parser / Redeliver a job after a transient secret read failure
func TestWorkerRedeliversJobAfterTransientSecretReadFailure(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	store := newMemoryJobStore()
	store.Seed(pending)
	_, seededETag, err := store.Get(context.Background(), pending.JobID)
	if err != nil {
		t.Fatalf("讀回種子任務失敗：%v", err)
	}
	getter := &fakeSecretGetter{err: errors.New(reloadTestThrottledMessage)}
	clock := &advancingClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}
	logger, logs := newCapturedLogs()
	parser := &countingParser{}
	worker := newWorkerAfterFailedSecretRead(t, store, clock, getter, parser, WithWorkerLogger(logger))
	event := WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: pending.JobID}

	// 第一次送達：secret 仍讀不到，worker 不改寫任務，回傳錯誤讓 Lambda 重送。
	handleErr := worker.Handle(context.Background(), event)
	if !errors.Is(handleErr, ErrParserUnavailable) {
		t.Fatalf("暫時讀不到 secret 時應回傳錯誤，讓 Lambda 重送背景事件：%v", handleErr)
	}
	job, etag, readErr := store.Get(context.Background(), pending.JobID)
	if readErr != nil || job.Status != jobStatusProcessing || job.WorkerClaimedAt != nil || job.Result != nil || etag != seededETag {
		t.Fatalf("任務應維持 processing、未認領且沒有被改寫：job=%+v etag=%q 原 etag=%q err=%v", job, etag, seededETag, readErr)
	}
	unavailable := recordsWithEvent(logs.records(t), "parser_unavailable")
	if len(unavailable) != 1 || unavailable[0]["job_id"] != pending.JobID || unavailable[0]["config_error"] != "secret_read_failed" {
		t.Fatalf("紀錄應帶任務 ID 與暫時性分類 secret_read_failed：%s", logs.text())
	}
	// 任務沒有失敗，紀錄要說明「維持處理中、等待重送」，等級為 warn，不能寫成「已改為失敗」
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
	if err := worker.Handle(context.Background(), event); err != nil {
		t.Fatalf("secret 恢復後重送的事件應正常完成：%v", err)
	}
	if getter.calls != 2 || parser.calls.Load() != 1 {
		t.Fatalf("冷卻時間過後應重讀一次 secret 並解析一次：secret 讀取次數=%d 解析次數=%d", getter.calls, parser.calls.Load())
	}
	job, _, readErr = store.Get(context.Background(), pending.JobID)
	if readErr != nil || job.Status != jobStatusCompleted || job.WorkerClaimedAt == nil {
		t.Fatalf("secret 恢復後任務應完成並已認領：job=%+v err=%v", job, readErr)
	}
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
// 以條件寫入把任務收斂為 failed 且不認領，紀錄帶永久性分類 secret_inaccessible (error 等級)，也不回傳錯誤讓 Lambda 重送；
// 紀錄與任務說明都不含 AWS 回傳的拒絕說明；之後重複送達的事件看到終態就結束，一樣不重讀。
// spectra-scenario: backend-ai-photo-parser / Fail fast when the secret cannot be accessed
func TestWorkerFailsJobWhenSecretAccessDeniedWithoutRereading(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	store := newMemoryJobStore()
	store.Seed(pending)
	getter := &fakeSecretGetter{err: &smithy.GenericAPIError{Code: secretDeniedTestErrorCode, Message: secretDeniedTestErrorMessage, Fault: smithy.FaultClient}}
	recovered := &countingParser{}
	load := secretReadLoader(reloadTestEnv(), getter, recovered)

	// 啟動時的讀取被拒絕：歸為永久性分類，錯誤文字不含 AWS 的拒絕說明。
	_, setupErr := load(context.Background())
	assertSetupError(t, setupErr, secretDeniedTestCategory, secretDeniedTestErrorMessage, secretDeniedTestLeakedRoleName)
	logger, logs := newCapturedLogs()
	clock := &advancingClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}
	worker := workerWithProductionParser(store, clock, nil, setupErr, WithWorkerLogger(logger), WithParserReloader(load))
	if getter.calls != 1 {
		t.Fatalf("啟動時應只讀取一次 secret：secret 讀取次數=%d", getter.calls)
	}

	// 權限已修好、secret 已讀得到，而且冷卻時間也過了：如果被當成暫時性錯誤，這時重讀就會成功。
	getter.err = nil
	getter.output = secretStringOutput(testSecretJSON)
	clock.Advance(reloadTestPastCooldown)

	event := WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: pending.JobID}
	if err := worker.Handle(context.Background(), event); err != nil {
		t.Fatalf("永久性設定錯誤應把任務收斂為 failed 後完成事件，不應讓 Lambda 重送：%v", err)
	}
	job, etagAfterFirst, readErr := store.Get(context.Background(), pending.JobID)
	if readErr != nil || job.Status != jobStatusFailed || job.WorkerClaimedAt != nil || job.Result == nil {
		t.Fatalf("任務應為未認領的 failed：job=%+v err=%v", job, readErr)
	}
	if len(job.Result.Errors) != 1 || job.Result.Errors[0] != wantParserUnavailableMessage {
		t.Fatalf("failed 任務應只帶解析器不可用的白話說明：%+v", job.Result)
	}
	unavailable := recordsWithEvent(logs.records(t), "parser_unavailable")
	if len(unavailable) != 1 || unavailable[0]["job_id"] != pending.JobID || unavailable[0]["config_error"] != secretDeniedTestCategory {
		t.Fatalf("紀錄應帶任務 ID 與永久性分類 %s：%s", secretDeniedTestCategory, logs.text())
	}
	// 任務已改為失敗，紀錄等級為 error，說明任務已改為失敗，不是「等待重送」。
	if unavailable[0]["level"] != "ERROR" || unavailable[0]["msg"] != parserUnavailableFailedMessage {
		t.Fatalf("永久性錯誤的紀錄應為 error 且說明任務已改為失敗：level=%v msg=%v", unavailable[0]["level"], unavailable[0]["msg"])
	}
	requireOneSummary(t, logs, pending.JobID, "failed")
	requireNoSecretsInLogs(t, logs, secretDeniedTestErrorMessage, secretDeniedTestLeakedRoleName, testSecretAPIKey)
	if strings.Contains(job.Result.Errors[0], secretDeniedTestLeakedRoleName) {
		t.Fatalf("給使用者看的錯誤說明不可含 AWS 的拒絕說明：%q", job.Result.Errors[0])
	}
	if getter.calls != 1 || recovered.calls.Load() != 0 {
		t.Fatalf("被拒絕後不應再讀取 secret，也不應啟動解析：secret 讀取次數=%d 解析次數=%d", getter.calls, recovered.calls.Load())
	}
	recordCount := len(logs.records(t))

	// 重複的事件看到終態就結束：不寫入、不寫紀錄、仍不重讀。
	clock.Advance(reloadTestFarFuture)
	if err := worker.Handle(context.Background(), event); err != nil {
		t.Fatalf("重複事件應直接完成：%v", err)
	}
	_, etagAfterSecond, readErr := store.Get(context.Background(), pending.JobID)
	if readErr != nil || etagAfterSecond != etagAfterFirst {
		t.Fatalf("重複事件不應重寫已 failed 的任務：etag=%q 原 etag=%q err=%v", etagAfterSecond, etagAfterFirst, readErr)
	}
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
	// workerStore 只給 worker 建構用 (worker 仍直接讀寫任務儲存)，提交入口經任務服務替身存取任務。
	workerStore := newMemoryJobStore()
	jobService := newFakeJobService(t)
	jobService.createReplies = []createReply{createdReply(true, JobSubmissionNextDispatch, pending)}
	jobService.confirmDispatchReplies = []dispatchReply{dispatchOutcomeReply(JobSubmissionNextAccepted, loadAIPhotoJobFixtures(t)["claimed"])}
	dispatcher := &fakeDispatcher{}
	getter := &fakeSecretGetter{err: errors.New(reloadTestThrottledMessage)}
	worker := newWorkerAfterFailedSecretRead(t, workerStore, clock, getter, &countingParser{})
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
// 即使解析器不可用，worker 也不會覆寫它。
// spectra-scenario: backend-ai-photo-parser / Fail a delivered job when the parser is unavailable
func TestWorkerWithUnavailableParserKeepsTerminalJobs(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	for _, name := range []string{"completed", "expired_failed"} {
		t.Run(name, func(t *testing.T) {
			terminal := fixtures[name]
			store := newMemoryJobStore()
			store.Seed(terminal)
			_, seededETag, err := store.Get(context.Background(), terminal.JobID)
			if err != nil {
				t.Fatalf("讀回種子任務失敗：%v", err)
			}
			worker := workerWithProductionParser(store, fixedClock{now: time.Unix(terminal.CreatedAt+30, 0).UTC()}, nil, errors.New("缺少 AI 設定"))

			if err := worker.Handle(context.Background(), WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: terminal.JobID}); err != nil {
				t.Fatalf("已是終態的任務應直接完成事件：%v", err)
			}
			job, etag, readErr := store.Get(context.Background(), terminal.JobID)
			if readErr != nil || etag != seededETag || !reflect.DeepEqual(job, terminal) {
				t.Fatalf("解析器不可用時不得覆寫終態任務：job=%+v etag=%q 原 etag=%q err=%v", job, etag, seededETag, readErr)
			}
		})
	}
}

// TestWorkerDoesNotStartParserAfterDeadline 驗證任務到達期限後，worker 不啟動解析器，直接把任務改為 failed 且不認領。
// spectra-scenario: backend-ai-photo-parser / Reject a late worker result without a status poll
func TestWorkerDoesNotStartParserAfterDeadline(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	pending.ExpiresAt = pending.CreatedAt + 30
	store := newMemoryJobStore()
	store.Seed(pending)
	parser := &countingParser{}
	worker := NewWorker(store, parser, fixedClock{now: time.Unix(pending.ExpiresAt, 0).UTC()})

	err := worker.Handle(context.Background(), WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: pending.JobID})
	if err != nil || parser.calls.Load() != 0 {
		t.Fatalf("期限到達後不可啟動解析器：err=%v calls=%d", err, parser.calls.Load())
	}
	job, _, readErr := store.Get(context.Background(), pending.JobID)
	if readErr != nil || job.WorkerClaimedAt != nil || job.Status != jobStatusFailed || job.Result == nil || len(job.Result.Errors) != 1 {
		t.Fatalf("無輪詢逾期任務應收斂為 failed：job=%+v err=%v", job, readErr)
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

// TestWorkerGivesParserDeadlineOfJobExpiryMinusPublishReserve 驗證 worker 交給解析器的期限是「任務期限減去保存結果的預留時間」，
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
			store := newMemoryJobStore()
			store.Seed(pending)
			parser := &deadlineRecordingParser{}
			claimedAt := time.Unix(pending.CreatedAt, 0).UTC().Add(testCase.claimDelay)
			worker := NewWorker(store, parser, fixedClock{now: claimedAt})
			ctx := context.Background()
			if testCase.callerTimeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, testCase.callerTimeout)
				defer cancel()
			}

			if err := worker.Handle(ctx, WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: pending.JobID}); err != nil {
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
// 這時不退回規則、也不再發出任何請求，任務保存為 failed 並帶逾時說明，不含任何照片。
// spectra-scenario: backend-ai-photo-parser / Stop extraction at the job deadline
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
	store := newMemoryJobStore()
	store.Seed(pending)
	logger, logs := newCapturedLogs()
	// 認領時距離任務期限只剩「保存預留時間 + 1 秒」，也就是解析期限 1 秒後就到。
	claimedAt := time.Unix(pending.ExpiresAt, 0).UTC().Add(-deadlineTestReserve - deadlineTestShortRemaining)
	worker := NewWorker(store, parser, fixedClock{now: claimedAt}, WithWorkerLogger(logger))

	if err := worker.Handle(context.Background(), WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: pending.JobID}); err != nil {
		t.Fatalf("解析期限到了，worker 應把任務收斂為 failed 後完成事件：%v", err)
	}
	if modelCalls != 1 {
		t.Fatalf("每篇只應呼叫模型一次，解析期限到了之後也不得再呼叫：calls=%d", modelCalls)
	}
	job, _, readErr := store.Get(context.Background(), pending.JobID)
	if readErr != nil || job.Status != jobStatusFailed || job.WorkerClaimedAt == nil || job.Result == nil {
		t.Fatalf("解析期限到了應保存已認領的 failed 任務：job=%+v err=%v", job, readErr)
	}
	wantErrors := []string{deadlineTestTimeoutMessage}
	if !reflect.DeepEqual(job.Result.Errors, wantErrors) || len(job.Result.ImageURLs) != 0 || job.Result.TotalImages != 0 {
		t.Fatalf("應只帶逾時說明且不含照片：result=%+v", job.Result)
	}
	requireOneSummary(t, logs, pending.JobID, "failed")
}

// TestWorkerDoesNotStartParserWhenClaimLeavesNoExtractionTime 驗證認領時距離任務期限已不足保存結果的預留時間，
// 也就是解析期限已過，worker 不呼叫解析器，任務保存為已認領的 failed 並帶逾時說明。
// spectra-scenario: backend-ai-photo-parser / Stop extraction at the job deadline
func TestWorkerDoesNotStartParserWhenClaimLeavesNoExtractionTime(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	pending.ExpiresAt = pending.CreatedAt + int64(deadlineTestJobLifetime/time.Second)
	store := newMemoryJobStore()
	store.Seed(pending)
	parser := &countingParser{}
	logger, logs := newCapturedLogs()
	claimedAt := time.Unix(pending.ExpiresAt, 0).UTC().Add(-deadlineTestTooLateBeforeExpiry)
	worker := NewWorker(store, parser, fixedClock{now: claimedAt}, WithWorkerLogger(logger))

	if err := worker.Handle(context.Background(), WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: pending.JobID}); err != nil {
		t.Fatalf("沒有解析時間時 worker 應把任務收斂為 failed 後完成事件：%v", err)
	}
	if parser.calls.Load() != 0 {
		t.Fatalf("解析期限已過時不得呼叫解析器：calls=%d", parser.calls.Load())
	}
	job, _, readErr := store.Get(context.Background(), pending.JobID)
	if readErr != nil || job.Status != jobStatusFailed || job.WorkerClaimedAt == nil || job.Result == nil {
		t.Fatalf("解析期限已過應保存已認領的 failed 任務：job=%+v err=%v", job, readErr)
	}
	wantErrors := []string{deadlineTestTimeoutMessage}
	if !reflect.DeepEqual(job.Result.Errors, wantErrors) || len(job.Result.ImageURLs) != 0 {
		t.Fatalf("應只帶逾時說明且不含照片：result=%+v", job.Result)
	}
	requireOneSummary(t, logs, pending.JobID, "failed")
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

// handleJobWithParseError 讓 worker 認領一個新任務，解析器回傳指定的錯誤 (結果是空的)，並回傳事件處理後讀回的 failed 任務與擷取的紀錄。
// 事件沒有正常結束、或任務不是已認領的 failed 時讓測試失敗。
func handleJobWithParseError(t *testing.T, parseErr error) (Job, *capturedLogs) {
	t.Helper()
	return handleJobWithParser(t, errorReturningParser{err: parseErr})
}

// handleJobWithParser 讓 worker 認領一個新任務，由指定的解析器處理，並回傳事件處理後讀回的 failed 任務與擷取的紀錄。
// 事件沒有正常結束、或任務不是已認領的 failed 時讓測試失敗。
func handleJobWithParser(t *testing.T, parser PhotoParser) (Job, *capturedLogs) {
	t.Helper()
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	store := newMemoryJobStore()
	store.Seed(pending)
	logger, logs := newCapturedLogs()
	worker := NewWorker(store, parser, fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}, WithWorkerLogger(logger))

	if err := worker.Handle(context.Background(), WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: pending.JobID}); err != nil {
		t.Fatalf("解析失敗時 worker 應把任務保存為 failed 並完成事件：%v", err)
	}
	job, _, readErr := store.Get(context.Background(), pending.JobID)
	if readErr != nil || job.Status != jobStatusFailed || job.WorkerClaimedAt == nil || job.Result == nil {
		t.Fatalf("解析失敗應保存已認領的 failed 任務：job=%+v err=%v", job, readErr)
	}
	return job, logs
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

// requireStoredJobWithout 確認任務存成 JSON 後不含任何指定的文字。
func requireStoredJobWithout(t *testing.T, job Job, forbidden ...string) {
	t.Helper()
	stored, err := json.Marshal(job)
	if err != nil {
		t.Fatalf("任務轉成 JSON 失敗：%v", err)
	}
	for _, text := range forbidden {
		if text != "" && strings.Contains(string(stored), text) {
			t.Fatalf("保存的任務不可包含 %q：%s", text, stored)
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
// 任務結果的說明只有該失敗分類的固定句子，不含錯誤文字的任何一部分；
// 紀錄也不含內部網址，只帶失敗分類代號 (article_unreadable)，並仍寫出一筆任務合計紀錄。
// spectra-scenario: backend-ai-photo-parser / Keep internal error text out of the job result
func TestWorkerKeepsInternalErrorTextOutOfFailedJob(t *testing.T) {
	parseErr := fmt.Errorf("%w：連線 %s 失敗", errArticleRead, failureTestInternalAddress)

	job, logs := handleJobWithParseError(t, parseErr)

	wantErrors := []string{failureTestArticleUnreadableMessage}
	if !reflect.DeepEqual(job.Result.Errors, wantErrors) || len(job.Result.ImageURLs) != 0 {
		t.Fatalf("任務說明應只有固定句子且不含照片：預期 %q，實際 %+v", wantErrors, job.Result)
	}
	requireStoredJobWithout(t, job, failureTestInternalAddress, failureTestInternalHost, parseErr.Error())
	requireNoSecretsInLogs(t, logs, failureTestInternalAddress, failureTestInternalHost, parseErr.Error())
	requireOneParseFailureRecord(t, logs, job.JobID, failureTestCategoryArticleUnreadable, "WARN")
	requireOneSummary(t, logs, job.JobID, "failed")
}

// TestWorkerStoresFixedExplanationForEachFailureCategory 逐一驗證每種解析錯誤 (直接回傳或被包裝過) 對應的固定說明與分類代號：
// 任務說明只有該類的固定句子、是白話且不含技術用語，保存的任務與紀錄都不含錯誤文字；
// 沒有對應分類的錯誤也只給通用說明，紀錄等級為 error；解析期限已到仍以逾時說明收斂。
// spectra-scenario: backend-ai-photo-parser / Keep internal error text out of the job result
func TestWorkerStoresFixedExplanationForEachFailureCategory(t *testing.T) {
	cases := []struct {
		// name 是子測試名稱，說明這個案例的錯誤類型。
		name string
		// parseErr 是解析器回傳的錯誤，文字刻意含內部網址或底層細節。
		parseErr error
		// wantMessage 是預期保存給使用者看的說明。
		wantMessage string
		// wantCategory 是預期寫進紀錄 failure_category 欄位的分類代號。
		wantCategory string
		// wantLevel 是預期的紀錄等級。
		wantLevel string
	}{
		{
			name:         "讀不到文章",
			parseErr:     errArticleRead,
			wantMessage:  failureTestArticleUnreadableMessage,
			wantCategory: failureTestCategoryArticleUnreadable,
			wantLevel:    "WARN",
		},
		{
			name:         "讀不到文章且錯誤被包裝",
			parseErr:     fmt.Errorf("讀取 %s 失敗：%w", failureTestInternalAddress, errArticleRead),
			wantMessage:  failureTestArticleUnreadableMessage,
			wantCategory: failureTestCategoryArticleUnreadable,
			wantLevel:    "WARN",
		},
		{
			name:         "找不到正文照片",
			parseErr:     errNoBodyPhotoSelected,
			wantMessage:  failureTestNoBodyPhotoMessage,
			wantCategory: failureTestCategoryNoBodyPhoto,
			wantLevel:    "WARN",
		},
		{
			name:         "找不到正文照片且錯誤被包裝",
			parseErr:     fmt.Errorf("挑選 %s 失敗：%w", failureTestInternalAddress, errNoBodyPhotoSelected),
			wantMessage:  failureTestNoBodyPhotoMessage,
			wantCategory: failureTestCategoryNoBodyPhoto,
			wantLevel:    "WARN",
		},
		{
			name:         "照片全部無法驗證",
			parseErr:     errNoVerifiedPhotos,
			wantMessage:  failureTestPhotosUnverifiableMessage,
			wantCategory: failureTestCategoryPhotosUnverifiable,
			wantLevel:    "WARN",
		},
		{
			name:         "無法驗證圖片來源",
			parseErr:     errImageVerification,
			wantMessage:  failureTestPhotosUnverifiableMessage,
			wantCategory: failureTestCategoryPhotosUnverifiable,
			wantLevel:    "WARN",
		},
		{
			name:         "圖片驗證逾時",
			parseErr:     errVerifyTimeout,
			wantMessage:  failureTestPhotosUnverifiableMessage,
			wantCategory: failureTestCategoryPhotosUnverifiable,
			wantLevel:    "WARN",
		},
		{
			name:         "圖片目的地不受支援",
			parseErr:     errUnsafeDestination,
			wantMessage:  failureTestPhotosUnverifiableMessage,
			wantCategory: failureTestCategoryPhotosUnverifiable,
			wantLevel:    "WARN",
		},
		{
			name:         "重新導向次數超過限制",
			parseErr:     errRedirectLimit,
			wantMessage:  failureTestPhotosUnverifiableMessage,
			wantCategory: failureTestCategoryPhotosUnverifiable,
			wantLevel:    "WARN",
		},
		{
			name:         "照片無法驗證且錯誤被包裝",
			parseErr:     fmt.Errorf("驗證 %s 失敗：%w", failureTestInternalAddress, errVerifyTimeout),
			wantMessage:  failureTestPhotosUnverifiableMessage,
			wantCategory: failureTestCategoryPhotosUnverifiable,
			wantLevel:    "WARN",
		},
		{
			name:         "模型或服務暫時無法完成",
			parseErr:     errModelUnavailable,
			wantMessage:  failureTestModelUnavailableMessage,
			wantCategory: failureTestCategoryModelUnavailable,
			wantLevel:    "WARN",
		},
		{
			name:         "模型回應無法使用",
			parseErr:     errModelResponseUnusable,
			wantMessage:  failureTestModelUnavailableMessage,
			wantCategory: failureTestCategoryModelUnavailable,
			wantLevel:    "WARN",
		},
		{
			name:         "模型無法完成且錯誤被包裝",
			parseErr:     fmt.Errorf("呼叫 %s 失敗：%w", failureTestInternalAddress, errModelUnavailable),
			wantMessage:  failureTestModelUnavailableMessage,
			wantCategory: failureTestCategoryModelUnavailable,
			wantLevel:    "WARN",
		},
		{
			name:         "其他錯誤文字含內部網址",
			parseErr:     errors.New("連線 " + failureTestInternalAddress + " 失敗"),
			wantMessage:  failureTestOtherMessage,
			wantCategory: failureTestCategoryOther,
			wantLevel:    "ERROR",
		},
		{
			name:         "其他錯誤且被包裝",
			parseErr:     fmt.Errorf("讀取 %s 失敗：%w", failureTestInternalAddress, errors.New("底層連線錯誤")),
			wantMessage:  failureTestOtherMessage,
			wantCategory: failureTestCategoryOther,
			wantLevel:    "ERROR",
		},
		{
			name:         "標準函式庫的逾時錯誤沒有對應分類",
			parseErr:     context.DeadlineExceeded,
			wantMessage:  failureTestOtherMessage,
			wantCategory: failureTestCategoryOther,
			wantLevel:    "ERROR",
		},
		{
			name:         "解析期限已到",
			parseErr:     errExtractionDeadline,
			wantMessage:  deadlineTestTimeoutMessage,
			wantCategory: failureTestCategoryExtractionDeadline,
			wantLevel:    "WARN",
		},
		{
			name:         "解析期限已到且錯誤被包裝",
			parseErr:     fmt.Errorf("驗證 %s 途中：%w", failureTestInternalAddress, errExtractionDeadline),
			wantMessage:  deadlineTestTimeoutMessage,
			wantCategory: failureTestCategoryExtractionDeadline,
			wantLevel:    "WARN",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			job, logs := handleJobWithParseError(t, testCase.parseErr)

			wantErrors := []string{testCase.wantMessage}
			if !reflect.DeepEqual(job.Result.Errors, wantErrors) || len(job.Result.ImageURLs) != 0 {
				t.Fatalf("任務說明應只有該類的固定句子且不含照片：預期 %q，實際 %+v", wantErrors, job.Result)
			}
			requirePlainLanguage(t, job.Result.Errors[0])
			requireNoTechnicalTerms(t, job.Result.Errors[0])
			requireStoredJobWithout(t, job, testCase.parseErr.Error(), failureTestInternalAddress, failureTestInternalHost)
			requireNoSecretsInLogs(t, logs, testCase.parseErr.Error(), failureTestInternalAddress, failureTestInternalHost)
			requireOneParseFailureRecord(t, logs, job.JobID, testCase.wantCategory, testCase.wantLevel)
			requireOneSummary(t, logs, job.JobID, "failed")
		})
	}
}

// TestWorkerDiscardsPartialResultOfFailedParse 驗證解析器在出錯的同時回傳了部分結果 (含內部網址的錯誤訊息、一個照片網址與計數) 時，
// 任務結果被只含該分類固定說明的新結果完全取代：說明只有固定句子、照片清單為空、計數與耗時為零，
// 保存的任務與紀錄都不含內部網址、照片網址與解析器回傳的錯誤訊息；解析期限已到時仍以逾時說明收斂，也沒有照片網址。
// spectra-scenario: backend-ai-photo-parser / Discard the partial result of a failed parse
func TestWorkerDiscardsPartialResultOfFailedParse(t *testing.T) {
	cases := []struct {
		// name 是子測試名稱，說明這個案例的錯誤類型。
		name string
		// parseErr 是解析器回傳的錯誤，文字刻意含內部網址。
		parseErr error
		// wantMessage 是預期保存給使用者看的說明。
		wantMessage string
		// wantCategory 是預期寫進紀錄 failure_category 欄位的分類代號。
		wantCategory string
		// wantLevel 是預期的紀錄等級。
		wantLevel string
		// wantElapsedSinceCreation 為 true 時，預期耗時是任務建立到收斂的秒數 (逾時收斂與逾期任務相同)；為 false 時預期耗時為 0。
		wantElapsedSinceCreation bool
	}{
		{
			name:         "照片全部無法驗證且錯誤被包裝",
			parseErr:     fmt.Errorf("驗證 %s 失敗：%w", failureTestInternalAddress, errNoVerifiedPhotos),
			wantMessage:  failureTestPhotosUnverifiableMessage,
			wantCategory: failureTestCategoryPhotosUnverifiable,
			wantLevel:    "WARN",
		},
		{
			name:         "讀不到文章且錯誤被包裝",
			parseErr:     fmt.Errorf("讀取 %s 失敗：%w", failureTestInternalAddress, errArticleRead),
			wantMessage:  failureTestArticleUnreadableMessage,
			wantCategory: failureTestCategoryArticleUnreadable,
			wantLevel:    "WARN",
		},
		{
			name:         "沒有對應分類的其他錯誤",
			parseErr:     errors.New("連線 " + failureTestInternalAddress + " 失敗"),
			wantMessage:  failureTestOtherMessage,
			wantCategory: failureTestCategoryOther,
			wantLevel:    "ERROR",
		},
		{
			name:                     "解析期限已到且帶出部分結果",
			parseErr:                 fmt.Errorf("驗證 %s 途中：%w", failureTestInternalAddress, errExtractionDeadline),
			wantMessage:              deadlineTestTimeoutMessage,
			wantCategory:             failureTestCategoryExtractionDeadline,
			wantLevel:                "WARN",
			wantElapsedSinceCreation: true,
		},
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

			job, logs := handleJobWithParser(t, parser)

			wantResult := &JobResult{
				TotalImages:         0,
				SuccessfulDownloads: 0,
				FailureDownloads:    0,
				ImageURLs:           []string{},
				Errors:              []string{testCase.wantMessage},
				ElapsedTime:         0,
			}
			if testCase.wantElapsedSinceCreation {
				if job.UpdatedAt == nil {
					t.Fatalf("逾時收斂的任務應有更新時間：%+v", job)
				}
				wantResult.ElapsedTime = float64(*job.UpdatedAt - job.CreatedAt)
			}
			if !reflect.DeepEqual(job.Result, wantResult) {
				t.Fatalf("失敗任務應只保存固定說明，不保留解析器回傳的結果：預期 %+v，實際 %+v", wantResult, job.Result)
			}
			if job.Result.ElapsedTime == failureTestPartialElapsedTime {
				t.Fatalf("失敗任務不可沿用解析器回傳的耗時：%+v", job.Result)
			}
			forbidden := []string{
				failureTestPartialPhotoURL,
				failureTestPartialErrorMessage,
				failureTestInternalAddress,
				failureTestInternalHost,
				testCase.parseErr.Error(),
			}
			requireStoredJobWithout(t, job, forbidden...)
			requireNoSecretsInLogs(t, logs, forbidden...)
			requireOneParseFailureRecord(t, logs, job.JobID, testCase.wantCategory, testCase.wantLevel)
			requireOneSummary(t, logs, job.JobID, "failed")
		})
	}
}
