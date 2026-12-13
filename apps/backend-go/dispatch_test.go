package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	lambdaapi "github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/aws/smithy-go"
)

// TestLambdaServerFaultIsUnknownAndInvokeDoesNotRetry 驗證 Lambda 服務端錯誤視為結果不明：回 503、任務維持處理中；
// Invoke 使用目前的 alias ARN 與非同步模式，且停用 SDK 自動重送。
// spectra-scenario: backend-ai-photo-parser / Keep a throttled dispatch retryable
func TestLambdaServerFaultIsUnknownAndInvokeDoesNotRetry(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	server := lambdaHTTPResponseError(http.StatusInternalServerError, "ServiceException", smithy.FaultServer)
	invoke := &fakeLambdaInvoker{err: server}
	store := newMemoryJobStore()
	functionARN := "arn:aws:lambda:us-east-1:123456789012:function:agent-parser:staging"
	response := NewSubmitter(store, NewLambdaDispatcher(invoke), fixedClock{now: time.Unix(pending.CreatedAt, 0)}, readyParser).
		Handle(makeLambdaContext(functionARN), makeAPIGatewayRequest(pending.JobID, pending.BlogURL))
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("Lambda server fault 應保留為未知結果並回覆 503，實際為 %d", response.StatusCode)
	}
	job, _, err := store.Get(context.Background(), pending.JobID)
	if err != nil || job.Status != jobStatusProcessing || job.Result != nil || job.DispatchConfirmedAt != nil {
		t.Fatalf("Lambda server fault 不得把任務標記 failed：job=%+v err=%v", job, err)
	}
	if invoke.input == nil || aws.ToString(invoke.input.FunctionName) != functionARN || invoke.input.InvocationType != lambdatypes.InvocationTypeEvent {
		t.Fatalf("Invoke 必須使用目前 alias ARN 與非同步模式：%+v", invoke.input)
	}
	if invoke.retryer == nil || invoke.retryer.MaxAttempts() != 1 {
		t.Fatalf("單次 Lambda Invoke 必須停用 SDK 重送：retryer=%T", invoke.retryer)
	}
}

// TestLambdaServerStatusIsUnknown 驗證 Lambda 沒有回傳錯誤、但狀態碼是 500 時，同樣視為結果不明：回 503，任務維持處理中。
// spectra-scenario: backend-ai-photo-parser / Keep a throttled dispatch retryable
func TestLambdaServerStatusIsUnknown(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	invoke := &fakeLambdaInvoker{output: &lambdaapi.InvokeOutput{StatusCode: http.StatusInternalServerError}}
	store := newMemoryJobStore()
	response := NewSubmitter(store, NewLambdaDispatcher(invoke), fixedClock{now: time.Unix(pending.CreatedAt, 0)}, readyParser).
		Handle(makeLambdaContext("arn:aws:lambda:us-east-1:123456789012:function:agent-parser:staging"), makeAPIGatewayRequest(pending.JobID, pending.BlogURL))
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("Lambda server 狀態應保留為未知結果並回覆 503，實際為 %d", response.StatusCode)
	}
	job, _, err := store.Get(context.Background(), pending.JobID)
	if err != nil || job.Status != jobStatusProcessing || job.Result != nil || job.DispatchConfirmedAt != nil {
		t.Fatalf("Lambda server 狀態不得把任務標記 failed：job=%+v err=%v", job, err)
	}
}

// TestLambdaHTTP403IsExplicitDispatchRejection 驗證權限不足 (HTTP 403) 視為確定拒絕：回 500、任務保存為 failed，
// 且 Invoke 停用 SDK 自動重送。
// spectra-scenario: backend-ai-photo-parser / Report a background dispatch failure
func TestLambdaHTTP403IsExplicitDispatchRejection(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	invoke := &fakeLambdaInvoker{err: lambdaHTTPResponseError(http.StatusForbidden, "AccessDeniedException", smithy.FaultUnknown)}
	store := newMemoryJobStore()
	response := NewSubmitter(store, NewLambdaDispatcher(invoke), fixedClock{now: time.Unix(pending.CreatedAt, 0)}, readyParser).
		Handle(makeLambdaContext("arn:aws:lambda:us-east-1:123456789012:function:agent-parser:staging"), makeAPIGatewayRequest(pending.JobID, pending.BlogURL))
	if response.StatusCode != http.StatusInternalServerError {
		t.Fatalf("權限不足（403）應視為明確拒絕並回 500，實際為 %d：%s", response.StatusCode, response.Body)
	}
	job, _, err := store.Get(context.Background(), pending.JobID)
	if err != nil || job.Status != jobStatusFailed || job.Result == nil || len(job.Result.Errors) == 0 {
		t.Fatalf("權限不足（403）應持久化 failed：job=%+v err=%v", job, err)
	}
	if body := decodeAPIResponse(t, response); body.Error != wantDispatchRejectedMessage || body.Error != job.Result.Errors[0] {
		t.Fatalf("500 回應應帶已持久化的白話錯誤說明：%+v", body)
	}
	if job.DispatchConfirmedAt != nil || job.WorkerClaimedAt != nil {
		t.Fatalf("遭拒任務不可標記為已確認或已認領：%+v", job)
	}
	if invoke.retryer == nil || invoke.retryer.MaxAttempts() != 1 {
		t.Fatalf("單次 Lambda Invoke 必須停用 SDK 重送：retryer=%T", invoke.retryer)
	}
}

// TestLambdaThrottleAndUpdateConflictKeepJobProcessing 驗證限流 (429) 與函式更新中 (409) 視為結果不明：
// 回 503、任務維持處理中而不是 failed，Invoke 停用 SDK 自動重送。
// spectra-scenario: backend-ai-photo-parser / Keep a throttled dispatch retryable
func TestLambdaThrottleAndUpdateConflictKeepJobProcessing(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	cases := []struct {
		// name 是子測試名稱，說明這個案例的 Lambda 錯誤種類。
		name string
		// err 是 Lambda 用戶端要回傳的錯誤。
		err error
	}{
		{name: "throttled generic error", err: lambdaHTTPResponseError(http.StatusTooManyRequests, "TooManyRequestsException", smithy.FaultClient)},
		{name: "throttled typed error", err: lambdaTypedResponseError(http.StatusTooManyRequests, &lambdatypes.TooManyRequestsException{Message: aws.String("Rate Exceeded.")})},
		{name: "update in progress generic error", err: lambdaHTTPResponseError(http.StatusConflict, "ResourceConflictException", smithy.FaultClient)},
		{name: "update in progress typed error", err: lambdaTypedResponseError(http.StatusConflict, &lambdatypes.ResourceConflictException{Message: aws.String("An update is in progress for the function.")})},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			invoke := &fakeLambdaInvoker{err: testCase.err}
			store := newMemoryJobStore()
			response := NewSubmitter(store, NewLambdaDispatcher(invoke), fixedClock{now: time.Unix(pending.CreatedAt, 0)}, readyParser).
				Handle(makeLambdaContext("arn:aws:lambda:us-east-1:123456789012:function:agent-parser:staging"), makeAPIGatewayRequest(pending.JobID, pending.BlogURL))
			if response.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("限流或函式更新中應視為結果不明並回 503，實際為 %d：%s", response.StatusCode, response.Body)
			}
			if body := decodeAPIResponse(t, response); body.Error != wantServiceBusyMessage || body.JobID != "" || body.Status != "" {
				t.Fatalf("503 回應只應帶白話的錯誤說明：%+v", body)
			}
			job, _, err := store.Get(context.Background(), pending.JobID)
			if err != nil || job.Status != jobStatusProcessing || job.Result != nil || job.DispatchConfirmedAt != nil || job.WorkerClaimedAt != nil {
				t.Fatalf("限流或函式更新中不得把任務標記 failed 或已確認：job=%+v err=%v", job, err)
			}
			if invoke.retryer == nil || invoke.retryer.MaxAttempts() != 1 {
				t.Fatalf("單次 Lambda Invoke 必須停用 SDK 重送：retryer=%T", invoke.retryer)
			}
		})
	}
}

// TestIsExplicitLambdaRejectionUsesStatusAndCodeNotMessageText 驗證「確定拒絕」的判斷只看 HTTP 狀態碼與錯誤代碼，不看訊息文字；
// 無法判斷的錯誤一律歸為結果不明。
// spectra-scenario: backend-ai-photo-parser / Report a background dispatch failure
// spectra-scenario: backend-ai-photo-parser / Keep a throttled dispatch retryable
func TestIsExplicitLambdaRejectionUsesStatusAndCodeNotMessageText(t *testing.T) {
	cases := []struct {
		// name 是子測試名稱，說明這個案例的錯誤內容。
		name string
		// err 是 Lambda 呼叫回傳的錯誤。
		err error
		// want 是預期是否被判斷為「確定拒絕」；false 代表結果不明。
		want bool
	}{
		// 確定拒絕：HTTP 400、403、404、413。
		{name: "400 invalid parameter", err: lambdaHTTPResponseError(http.StatusBadRequest, "InvalidParameterValueException", smithy.FaultClient), want: true},
		{name: "400 invalid request content", err: lambdaHTTPResponseError(http.StatusBadRequest, "InvalidRequestContentException", smithy.FaultClient), want: true},
		{name: "400 with an unlisted code", err: lambdaHTTPResponseError(http.StatusBadRequest, "SomeFutureValidationException", smithy.FaultClient), want: true},
		{name: "403 access denied", err: lambdaHTTPResponseError(http.StatusForbidden, "AccessDeniedException", smithy.FaultUnknown), want: true},
		{name: "404 function missing", err: lambdaHTTPResponseError(http.StatusNotFound, "ResourceNotFoundException", smithy.FaultClient), want: true},
		{name: "404 typed function missing", err: lambdaTypedResponseError(http.StatusNotFound, &lambdatypes.ResourceNotFoundException{Message: aws.String("Function not found")}), want: true},
		{name: "413 request too large", err: lambdaHTTPResponseError(http.StatusRequestEntityTooLarge, "RequestTooLargeException", smithy.FaultClient), want: true},
		{name: "operation error wrapping 403", err: &smithy.OperationError{ServiceID: "Lambda", OperationName: "Invoke", Err: lambdaHTTPResponseError(http.StatusForbidden, "AccessDeniedException", smithy.FaultUnknown)}, want: true},
		// 沒有 HTTP 狀態碼時，只靠已知的確定拒絕錯誤代碼判斷。
		{name: "code only access denied", err: &smithy.GenericAPIError{Code: "AccessDeniedException", Message: "denied", Fault: smithy.FaultUnknown}, want: true},
		{name: "code only typed function missing", err: &lambdatypes.ResourceNotFoundException{}, want: true},
		{name: "code only typed invalid parameter", err: &lambdatypes.InvalidParameterValueException{}, want: true},
		{name: "code only typed request too large", err: &lambdatypes.RequestTooLargeException{}, want: true},

		// 結果不明：限流、函式更新中、服務端錯誤與其他狀態碼。
		{name: "429 throttled", err: lambdaHTTPResponseError(http.StatusTooManyRequests, "TooManyRequestsException", smithy.FaultClient), want: false},
		{name: "429 typed throttled", err: lambdaTypedResponseError(http.StatusTooManyRequests, &lambdatypes.TooManyRequestsException{}), want: false},
		{name: "409 update conflict", err: lambdaHTTPResponseError(http.StatusConflict, "ResourceConflictException", smithy.FaultClient), want: false},
		{name: "409 typed update conflict", err: lambdaTypedResponseError(http.StatusConflict, &lambdatypes.ResourceConflictException{}), want: false},
		{name: "500 service error", err: lambdaHTTPResponseError(http.StatusInternalServerError, "ServiceException", smithy.FaultServer), want: false},
		{name: "502 bad gateway", err: lambdaHTTPResponseError(http.StatusBadGateway, "EC2UnexpectedException", smithy.FaultServer), want: false},
		{name: "503 unavailable", err: lambdaHTTPResponseError(http.StatusServiceUnavailable, "ServiceUnavailableException", smithy.FaultServer), want: false},
		{name: "504 gateway timeout", err: lambdaHTTPResponseError(http.StatusGatewayTimeout, "GatewayTimeout", smithy.FaultServer), want: false},
		{name: "408 request timeout", err: lambdaHTTPResponseError(http.StatusRequestTimeout, "RequestTimeoutException", smithy.FaultClient), want: false},
		{name: "code only typed throttled", err: &lambdatypes.TooManyRequestsException{}, want: false},
		{name: "code only typed update conflict", err: &lambdatypes.ResourceConflictException{}, want: false},
		{name: "code only typed service error", err: &lambdatypes.ServiceException{}, want: false},
		{name: "client fault with an unknown code and no status", err: &smithy.GenericAPIError{Code: "SomeUnknownCode", Message: "unknown", Fault: smithy.FaultClient}, want: false},
		{name: "status wins over a rejection code", err: lambdaHTTPResponseError(http.StatusInternalServerError, "ResourceNotFoundException", smithy.FaultServer), want: false},
		{name: "throttling code wins over a 400 status", err: lambdaHTTPResponseError(http.StatusBadRequest, "ThrottlingException", smithy.FaultClient), want: false},
		{name: "retryable Lambda code wins over a 403 status", err: lambdaHTTPResponseError(http.StatusForbidden, "TooManyRequestsException", smithy.FaultClient), want: false},
		// 無法判斷的錯誤一律歸為結果不明，也不看錯誤訊息文字。
		{name: "deadline exceeded", err: context.DeadlineExceeded, want: false},
		{name: "canceled", err: &smithy.CanceledError{Err: context.Canceled}, want: false},
		{name: "plain network error", err: errors.New("connection reset by peer"), want: false},
		{name: "message text mentioning access denied", err: errors.New("AccessDeniedException: HTTP 403 ResourceNotFoundException"), want: false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := isExplicitLambdaRejection(testCase.err); got != testCase.want {
				t.Fatalf("確定拒絕判斷錯誤：預期 %v，實際 %v，錯誤：%v", testCase.want, got, testCase.err)
			}
		})
	}
}

// Lambda 沒有回傳錯誤、但狀態碼不是 202 時，同樣只有 400、403、404、413 算確定拒絕。
// spectra-scenario: backend-ai-photo-parser / Report a background dispatch failure
// spectra-scenario: backend-ai-photo-parser / Keep a throttled dispatch retryable
func TestLambdaDispatcherClassifiesNonAcceptedStatusCodes(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	event := WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: fixtures["new_pending"].JobID}
	cases := []struct {
		// statusCode 是 Lambda 沒有回傳錯誤時，輸出裡的 HTTP 狀態碼。
		statusCode int
		// want 是預期的派送失敗種類。
		want DispatchFailureKind
	}{
		{statusCode: http.StatusBadRequest, want: DispatchRejected},
		{statusCode: http.StatusForbidden, want: DispatchRejected},
		{statusCode: http.StatusNotFound, want: DispatchRejected},
		{statusCode: http.StatusRequestEntityTooLarge, want: DispatchRejected},
		{statusCode: http.StatusConflict, want: DispatchOutcomeUnknown},
		{statusCode: http.StatusTooManyRequests, want: DispatchOutcomeUnknown},
		{statusCode: http.StatusInternalServerError, want: DispatchOutcomeUnknown},
		{statusCode: http.StatusBadGateway, want: DispatchOutcomeUnknown},
		{statusCode: http.StatusOK, want: DispatchOutcomeUnknown},
	}
	for _, testCase := range cases {
		t.Run(fmt.Sprintf("status %d", testCase.statusCode), func(t *testing.T) {
			invoke := &fakeLambdaInvoker{output: &lambdaapi.InvokeOutput{StatusCode: int32(testCase.statusCode)}}
			err := NewLambdaDispatcher(invoke).Dispatch(context.Background(), "arn:aws:lambda:us-east-1:123456789012:function:agent-parser:staging", event)
			var failure *DispatchFailure
			if !errors.As(err, &failure) || failure.Kind != testCase.want {
				t.Fatalf("狀態碼 %d 的派送分類錯誤：預期 %d，實際錯誤 %v", testCase.statusCode, testCase.want, err)
			}
		})
	}
}

// TestDispatchFailureLogRecordsErrorCategoryOnly 驗證 Lambda 拒絕派送時，紀錄帶出錯誤代碼與 HTTP 狀態碼這兩項分類，
// 讓工程師能查證原因；回給使用者的說明改成白話後仍然看得到技術細節，但紀錄不含函式 ARN 與底層錯誤文字。
// spectra-scenario: backend-ai-photo-parser / Report a background dispatch failure
func TestDispatchFailureLogRecordsErrorCategoryOnly(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	functionARN := "arn:aws:lambda:us-east-1:123456789012:function:agent-parser:staging"
	logger, logs := newCapturedLogs()
	invoke := &fakeLambdaInvoker{err: lambdaHTTPResponseError(http.StatusForbidden, "AccessDeniedException", smithy.FaultUnknown)}
	submitter := NewSubmitter(newMemoryJobStore(), NewLambdaDispatcher(invoke), fixedClock{now: time.Unix(pending.CreatedAt, 0).UTC()}, readyParser, WithSubmitterLogger(logger))

	response := submitter.Handle(makeLambdaContext(functionARN), makeAPIGatewayRequest(pending.JobID, pending.BlogURL))
	if response.StatusCode != http.StatusInternalServerError {
		t.Fatalf("權限不足應回 500，實際為 %d：%s", response.StatusCode, response.Body)
	}
	record := requireLogRecord(t, logs, map[string]string{
		"event":        "dispatch_failure",
		"job_id":       pending.JobID,
		"failure_kind": "rejected",
		"error_code":   "AccessDeniedException",
	})
	if record["level"] != "ERROR" || numberField(t, record, "error_http_status") != http.StatusForbidden {
		t.Fatalf("確定拒絕應為 error 等級並帶 HTTP 狀態碼 403：%v", record)
	}
	requireNoSecretsInLogs(t, logs, functionARN, pending.BlogURL)
}
