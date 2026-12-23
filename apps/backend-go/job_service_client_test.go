package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	lambdaapi "github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/aws/smithy-go"
)

// 任務服務客戶端測試共用的固定值。這些值獨立寫在測試裡，不引用正式程式的常數，正式值被改動時測試才會發現落差。
const (
	// testJobServiceFunctionARN 是測試用的任務服務函式 ARN；紀錄與錯誤文字都不可以出現它。
	testJobServiceFunctionARN = "arn:aws:lambda:us-east-1:123456789012:function:test-photo-resources-python-jobs"
	// testJobServiceAccountID 是 testJobServiceFunctionARN 裡的帳號 ID；紀錄與錯誤文字都不可以出現它。
	testJobServiceAccountID = "123456789012"
	// testJobServiceJobID 是共用範例與其他測試使用的任務 ID。
	testJobServiceJobID = "00000000-0000-4000-8000-000000000010"
	// testJobServiceBlogURL 是共用範例使用的文章網址。
	testJobServiceBlogURL = "https://blog.naver.com/fixture-user/225000000010"
	// testJobServiceClaimToken 是共用範例使用的認領代號。
	testJobServiceClaimToken = "00000000-0000-4000-8000-0000000000a1"
	// testJobServiceRequestID 是共用範例使用的 Lambda request id。
	testJobServiceRequestID = "r-2"
	// testJobServiceSecretText 是測試放進任務服務回應與錯誤裡的字串，用來確認回應內容不會跑進紀錄與錯誤文字。
	testJobServiceSecretText = "super-secret-response-body"
)

// jobServiceInvokeRecord 是任務服務替身記錄到的一次 Invoke 呼叫。
type jobServiceInvokeRecord struct {
	// input 是這次 Invoke 收到的輸入。
	input *lambdaapi.InvokeInput
	// retryer 是這次 Invoke 的 SDK 選項所設定的重試方式；沒有設定時為 nil，代表沿用 SDK 預設的重試。
	retryer aws.Retryer
	// deadline 是這次 Invoke 收到的 context 期限；hasDeadline 為 false 時沒有意義。
	deadline time.Time
	// hasDeadline 代表這次 Invoke 收到的 context 有期限。
	hasDeadline bool
}

// jobServiceReplyFunction 決定替身每次收到 Invoke 時要回傳的輸出或錯誤；參數是那次呼叫的 context 與輸入。
type jobServiceReplyFunction func(ctx context.Context, input *lambdaapi.InvokeInput) (*lambdaapi.InvokeOutput, error)

// fakeJobServiceLambda 是 Lambda 用戶端的替身：記錄每次 Invoke 的輸入、重試設定與 context 期限，回傳測試指定的內容。
type fakeJobServiceLambda struct {
	// respond 決定每次 Invoke 要回傳的輸出或錯誤。
	respond jobServiceReplyFunction
	// records 依呼叫順序保存每次 Invoke 的記錄。
	records []jobServiceInvokeRecord
}

// Invoke 記錄這次呼叫，再依 respond 回傳指定的內容。
func (f *fakeJobServiceLambda) Invoke(ctx context.Context, input *lambdaapi.InvokeInput, optionFunctions ...func(*lambdaapi.Options)) (*lambdaapi.InvokeOutput, error) {
	options := lambdaapi.Options{}
	for _, optionFunction := range optionFunctions {
		optionFunction(&options)
	}
	deadline, hasDeadline := ctx.Deadline()
	f.records = append(f.records, jobServiceInvokeRecord{input: input, retryer: options.Retryer, deadline: deadline, hasDeadline: hasDeadline})
	return f.respond(ctx, input)
}

// newFakeJobServiceLambda 建立 Lambda 用戶端替身，每次 Invoke 都依 respond 回應。
func newFakeJobServiceLambda(respond jobServiceReplyFunction) *fakeJobServiceLambda {
	return &fakeJobServiceLambda{respond: respond}
}

// replyWithPayload 回傳固定的狀態碼與內容：同步呼叫是 200 加任務服務的回應，非同步呼叫是 202 加空內容。
func replyWithPayload(statusCode int32, payload string) jobServiceReplyFunction {
	return func(_ context.Context, _ *lambdaapi.InvokeInput) (*lambdaapi.InvokeOutput, error) {
		return &lambdaapi.InvokeOutput{StatusCode: statusCode, Payload: []byte(payload)}, nil
	}
}

// replyWithError 讓每次 Invoke 都回傳指定的錯誤。
func replyWithError(err error) jobServiceReplyFunction {
	return func(_ context.Context, _ *lambdaapi.InvokeInput) (*lambdaapi.InvokeOutput, error) {
		return nil, err
	}
}

// replyWithOutput 讓每次 Invoke 都回傳指定的輸出，沒有錯誤；輸出可以是 nil，用來模擬 SDK 沒有回傳內容。
func replyWithOutput(output *lambdaapi.InvokeOutput) jobServiceReplyFunction {
	return func(_ context.Context, _ *lambdaapi.InvokeInput) (*lambdaapi.InvokeOutput, error) {
		return output, nil
	}
}

// newTestJobServiceClient 建立使用替身的客戶端，並回傳擷取紀錄用的 logger 輸出。
func newTestJobServiceClient(t *testing.T, fake *fakeJobServiceLambda) (*LambdaJobServiceClient, *capturedLogs) {
	t.Helper()
	logger, logs := newCapturedLogs()
	client, err := NewLambdaJobServiceClient(fake, testJobServiceFunctionARN, WithJobServiceLogger(logger))
	if err != nil {
		t.Fatalf("建立任務服務客戶端失敗：%v", err)
	}
	return client, logs
}

// testJobServiceJobJSON 回傳指定狀態的任務文件 JSON，用來組出任務服務的假回應。
func testJobServiceJobJSON(status string) string {
	return fmt.Sprintf(`{"job_id":%q,"status":%q,"blog_url":%q,"result":null,"created_at":1900000000,"parser":"ai","expires_at":1900000480,"dispatch_confirmed_at":null,"worker_claimed_at":null}`, testJobServiceJobID, status, testJobServiceBlogURL)
}

// isAsyncJobServiceOperation 判斷操作是不是非同步呼叫 (complete 與 fail)；非同步呼叫看不到任務服務的回應。
func isAsyncJobServiceOperation(operation JobServiceOperation) bool {
	return operation == JobServiceOperationComplete || operation == JobServiceOperationFail
}

// jobServiceCall 描述客戶端的一種呼叫：呼叫哪個操作、成功時任務服務會回什麼，以及怎麼呼叫客戶端。
type jobServiceCall struct {
	// name 是子測試名稱。
	name string
	// operation 是這個呼叫對應的任務服務操作。
	operation JobServiceOperation
	// reply 是同步呼叫成功時，任務服務回的內容；非同步呼叫沒有回應，為空字串。
	reply string
	// call 以給定的 context 呼叫客戶端，回傳那次呼叫的錯誤。
	call func(ctx context.Context, client *LambdaJobServiceClient) error
}

// newJobServiceCall 建立一筆呼叫描述。
func newJobServiceCall(name string, operation JobServiceOperation, reply string, call func(ctx context.Context, client *LambdaJobServiceClient) error) jobServiceCall {
	return jobServiceCall{name: name, operation: operation, reply: reply, call: call}
}

// allJobServiceCalls 回傳客戶端六個操作的呼叫描述 (fail 有兩種內容，所以共七筆)，輸入都是固定的測試值。
func allJobServiceCalls() []jobServiceCall {
	job := testJobServiceJobJSON("processing")
	createReply := fmt.Sprintf(`{"ok":true,"created":true,"next":"dispatch","job":%s}`, job)
	dispatchReply := fmt.Sprintf(`{"ok":true,"next":"accepted","job":%s}`, job)
	claimReply := fmt.Sprintf(`{"ok":true,"job":%s}`, job)
	result := JobResult{TotalImages: 1, SuccessfulDownloads: 1, ImageURLs: []string{"https://blogfiles.pstatic.net/fixture/a.jpg?type=w3840"}, Errors: []string{}, ElapsedTime: 42.5}
	failedResult := JobResult{Errors: []string{"服務暫時無法解析這篇文章，請稍後再重新提交。"}, ElapsedTime: 3}
	return []jobServiceCall{
		newJobServiceCall("create", JobServiceOperationCreate, createReply, func(ctx context.Context, client *LambdaJobServiceClient) error {
			_, err := client.Create(ctx, testJobServiceJobID, testJobServiceBlogURL)
			return err
		}),
		newJobServiceCall("confirm_dispatch", JobServiceOperationConfirmDispatch, dispatchReply, func(ctx context.Context, client *LambdaJobServiceClient) error {
			_, err := client.ConfirmDispatch(ctx, testJobServiceJobID)
			return err
		}),
		newJobServiceCall("reject_dispatch", JobServiceOperationRejectDispatch, dispatchReply, func(ctx context.Context, client *LambdaJobServiceClient) error {
			_, err := client.RejectDispatch(ctx, testJobServiceJobID)
			return err
		}),
		newJobServiceCall("claim", JobServiceOperationClaim, claimReply, func(ctx context.Context, client *LambdaJobServiceClient) error {
			_, err := client.Claim(ctx, testJobServiceJobID, testJobServiceClaimToken, testJobServiceRequestID)
			return err
		}),
		newJobServiceCall("complete", JobServiceOperationComplete, "", func(ctx context.Context, client *LambdaJobServiceClient) error {
			return client.Complete(ctx, testJobServiceJobID, testJobServiceClaimToken, result)
		}),
		newJobServiceCall("fail_with_result", JobServiceOperationFail, "", func(ctx context.Context, client *LambdaJobServiceClient) error {
			return client.Fail(ctx, testJobServiceJobID, testJobServiceClaimToken, FailureWithResult(failedResult))
		}),
		newJobServiceCall("fail_timed_out", JobServiceOperationFail, "", func(ctx context.Context, client *LambdaJobServiceClient) error {
			return client.Fail(ctx, testJobServiceJobID, testJobServiceClaimToken, FailureTimedOut())
		}),
	}
}

// syncJobServiceCalls 只回傳同步呼叫的描述 (create、confirm_dispatch、reject_dispatch、claim)。
func syncJobServiceCalls() []jobServiceCall {
	var calls []jobServiceCall
	for _, call := range allJobServiceCalls() {
		if !isAsyncJobServiceOperation(call.operation) {
			calls = append(calls, call)
		}
	}
	return calls
}

// replyForCall 回傳呼叫成功時替身應該回的內容：同步呼叫是 200 加任務服務的回應，非同步呼叫是 202。
func replyForCall(call jobServiceCall) jobServiceReplyFunction {
	if isAsyncJobServiceOperation(call.operation) {
		return replyWithPayload(http.StatusAccepted, "")
	}
	return replyWithPayload(http.StatusOK, call.reply)
}

// requireCallFailure 確認錯誤是指定操作與分類的呼叫失敗，並回傳它。
func requireCallFailure(t *testing.T, err error, operation JobServiceOperation, kind CallFailureKind) *JobServiceCallFailure {
	t.Helper()
	var failure *JobServiceCallFailure
	if !errors.As(err, &failure) {
		t.Fatalf("預期呼叫失敗 %s，實際得到：%v", kind, err)
	}
	if failure.Operation != operation || failure.Kind != kind {
		t.Fatalf("呼叫失敗的操作或分類不符：got operation=%s kind=%s want operation=%s kind=%s", failure.Operation, failure.Kind, operation, kind)
	}
	return failure
}

// requireRuleError 確認錯誤是指定操作與代號的規則錯誤，並回傳它。
func requireRuleError(t *testing.T, err error, operation JobServiceOperation, code JobServiceErrorCode) *JobServiceRuleError {
	t.Helper()
	var ruleError *JobServiceRuleError
	if !errors.As(err, &ruleError) {
		t.Fatalf("預期規則錯誤 %s，實際得到：%v", code, err)
	}
	if ruleError.Operation != operation || ruleError.Code != code {
		t.Fatalf("規則錯誤的操作或代號不符：got operation=%s code=%s want operation=%s code=%s", ruleError.Operation, ruleError.Code, operation, code)
	}
	return ruleError
}

// requireSameJSON 確認兩段 JSON 解開後內容相同 (不看欄位次序與數字的寫法，例如 3 與 3.0 視為相同)。
func requireSameJSON(t *testing.T, got, want []byte, label string) {
	t.Helper()
	var gotValue any
	if err := json.Unmarshal(got, &gotValue); err != nil {
		t.Fatalf("%s 不是合法的 JSON：%v\n%s", label, err, got)
	}
	var wantValue any
	if err := json.Unmarshal(want, &wantValue); err != nil {
		t.Fatalf("%s 的預期內容不是合法的 JSON：%v\n%s", label, err, want)
	}
	if !reflect.DeepEqual(gotValue, wantValue) {
		t.Fatalf("%s 不符：\ngot =%s\nwant=%s", label, got, want)
	}
}

// sameOptionalString 判斷兩個可為 nil 的字串是否相同：都是 nil，或都不是 nil 而且內容相同。
func sameOptionalString(left, right *string) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

// sharedJobOperationFile 是 contracts/job/operations.json 整個檔案的內容。
type sharedJobOperationFile struct {
	// Examples 是檔案裡所有的範例。
	Examples []sharedJobOperationExample `json:"examples"`
}

// sharedJobOperationExample 是 operations.json 的一個範例；測試只用到下面四個欄位，其餘欄位 (now、stored、stored_after) 是任務服務自己的測試在用。
type sharedJobOperationExample struct {
	// Name 是範例名稱，預期結果以它為鍵。
	Name string `json:"name"`
	// Operation 是操作名稱。
	Operation string `json:"op"`
	// Request 是送進任務服務的請求原文。
	Request json.RawMessage `json:"request"`
	// Response 是任務服務應該回傳的完整內容原文。
	Response json.RawMessage `json:"response"`
}

// sharedJobRequest 是範例 request 裡，客戶端組出請求所需的輸入；沒有用到的欄位是零值。
type sharedJobRequest struct {
	// Operation 是操作名稱。
	Operation string `json:"op"`
	// JobID 是任務 ID。
	JobID string `json:"job_id"`
	// BlogURL 是 create 的文章網址。
	BlogURL string `json:"blog_url"`
	// Parser 是 create 與 claim 的解析器種類；客戶端固定送 ai，這個欄位只供請求比對時看範例寫了什麼。
	Parser string `json:"parser"`
	// ClaimToken 是 claim、complete、fail 的認領代號。
	ClaimToken string `json:"claim_token"`
	// RequestID 是 claim 的 Lambda request id。
	RequestID string `json:"request_id"`
	// Result 是 complete 與 fail 的結果原文；沒有這個欄位時是空的。
	Result json.RawMessage `json:"result"`
	// TimedOut 是 fail 的 timed_out；沒有這個欄位時是 false。
	TimedOut bool `json:"timed_out"`
}

// sharedJobResponseError 是範例 response 失敗時 error 物件裡，測試要核對的兩個欄位。
type sharedJobResponseError struct {
	// Message 是任務服務附的固定說明。
	Message string `json:"message"`
	// Retryable 是任務服務標示的「稍後重送有沒有機會成功」。
	Retryable bool `json:"retryable"`
}

// sharedJobResponse 是範例 response 裡，測試要核對的欄位。
type sharedJobResponse struct {
	// Error 是失敗回應的 error 物件；成功回應沒有這個欄位。
	Error sharedJobResponseError `json:"error"`
	// Job 是成功回應裡操作之後保存的任務文件原文；失敗回應沒有這個欄位。
	Job json.RawMessage `json:"job"`
}

// loadSharedJobOperationExamples 讀取 Python 與 Go 共用的任務服務操作範例；檔案讀不到、格式不對或沒有任何範例時讓測試失敗。
func loadSharedJobOperationExamples(t *testing.T) []sharedJobOperationExample {
	t.Helper()
	path := filepath.Join("..", "..", "contracts", "job", "operations.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("讀取共用的任務服務操作範例失敗：%v", err)
	}
	var file sharedJobOperationFile
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatalf("解析共用的任務服務操作範例失敗：%v", err)
	}
	if len(file.Examples) == 0 {
		t.Fatal("共用的任務服務操作範例不可為空")
	}
	return file.Examples
}

// jobServiceExpectation 是一個共用範例的預期結果：客戶端把範例的 response 解讀成什麼。
// 以範例的 name 為鍵；成功與規則錯誤兩種結果用 ruleCode 區分：ruleCode 不是空字串代表規則錯誤，否則是成功。
type jobServiceExpectation struct {
	// name 是共用範例的名稱。
	name string
	// created 是 create 成功時預期的 created；其他結果為 false。
	created bool
	// next 是 create、confirm_dispatch、reject_dispatch 成功時預期的 next；其他結果為空字串。
	next JobSubmissionNext
	// jobStatus 是成功時，回應裡的任務預期的狀態。
	jobStatus string
	// ruleCode 是規則錯誤時預期的錯誤代號；成功時為空字串。
	ruleCode JobServiceErrorCode
	// ruleField 是 conflict 預期指出的欄位；其他結果為空字串。
	ruleField ConflictField
	// ruleStatus 是 not_processing 預期帶回的已保存狀態；其他結果為 nil。
	ruleStatus *string
	// neverSent 不是空字串時，代表客戶端不會送出這個範例的請求，內容是理由；測試不呼叫客戶端的方法，
	// 但仍把範例的 response 交給解讀函式，並確認客戶端真的組不出這個請求。
	neverSent string
}

// expectCreate 建立 create 成功的預期結果。
func expectCreate(name string, created bool, next JobSubmissionNext, jobStatus string) jobServiceExpectation {
	return jobServiceExpectation{name: name, created: created, next: next, jobStatus: jobStatus}
}

// expectDispatch 建立 confirm_dispatch 或 reject_dispatch 成功的預期結果。
func expectDispatch(name string, next JobSubmissionNext, jobStatus string) jobServiceExpectation {
	return jobServiceExpectation{name: name, next: next, jobStatus: jobStatus}
}

// expectJob 建立 claim、complete、fail 成功的預期結果，這三個操作的回應沒有 next。
func expectJob(name, jobStatus string) jobServiceExpectation {
	return jobServiceExpectation{name: name, jobStatus: jobStatus}
}

// expectRuleError 建立規則錯誤的預期結果，這個代號不帶額外欄位。
func expectRuleError(name string, code JobServiceErrorCode) jobServiceExpectation {
	return jobServiceExpectation{name: name, ruleCode: code}
}

// expectConflict 建立 conflict 規則錯誤的預期結果，field 是預期不符的欄位。
func expectConflict(name string, field ConflictField) jobServiceExpectation {
	return jobServiceExpectation{name: name, ruleCode: JobServiceErrorCodeConflict, ruleField: field}
}

// expectNotProcessing 建立 not_processing 規則錯誤的預期結果，status 是預期帶回的已保存狀態。
func expectNotProcessing(name, status string) jobServiceExpectation {
	return jobServiceExpectation{name: name, ruleCode: JobServiceErrorCodeNotProcessing, ruleStatus: &status}
}

// neverSentBecause 標記客戶端不會送出這個範例的請求，並寫明理由。
func (e jobServiceExpectation) neverSentBecause(reason string) jobServiceExpectation {
	e.neverSent = reason
	return e
}

// sharedJobExampleExpectations 列出 contracts/job/operations.json 每個範例的預期結果。
// operations.json 新增範例時，這裡一定要跟著決定客戶端怎麼解讀它，否則 TestJobServiceClientMatchesSharedExamples 會失敗並列出範例名稱；
// Go 客戶端不會送出的範例 (一般任務與 save_extraction_log 的範例) 不列在這裡，改列在 examplesNotSentByGoClient。
func sharedJobExampleExpectations() []jobServiceExpectation {
	return []jobServiceExpectation{
		expectCreate("create_new_job", true, JobSubmissionNextDispatch, "processing"),
		expectCreate("create_replay_processing", false, JobSubmissionNextDispatch, "processing"),
		expectCreate("create_replay_accepted", false, JobSubmissionNextAccepted, "processing"),
		expectCreate("create_replay_worker_claimed", false, JobSubmissionNextAccepted, "processing"),
		expectCreate("create_replay_completed", false, JobSubmissionNextAccepted, "completed"),
		expectCreate("create_replay_expired", false, JobSubmissionNextFailed, "failed"),
		expectCreate("create_replay_failed", false, JobSubmissionNextFailed, "failed"),
		expectConflict("create_conflict_blog_url", ConflictFieldBlogURL),
		expectConflict("create_conflict_parser", ConflictFieldParser),
		expectRuleError("create_malformed_expires_at", JobServiceErrorCodeMalformed),
		expectDispatch("confirm_dispatch_records_acceptance", JobSubmissionNextAccepted, "processing"),
		expectDispatch("confirm_dispatch_on_worker_claimed", JobSubmissionNextAccepted, "processing"),
		expectDispatch("confirm_dispatch_on_failed", JobSubmissionNextFailed, "failed"),
		expectDispatch("confirm_dispatch_on_expired_unaccepted", JobSubmissionNextAccepted, "processing"),
		expectRuleError("confirm_dispatch_not_found", JobServiceErrorCodeNotFound),
		expectDispatch("reject_dispatch_records_failure", JobSubmissionNextFailed, "failed"),
		expectDispatch("reject_dispatch_on_accepted", JobSubmissionNextAccepted, "processing"),
		expectDispatch("reject_dispatch_on_completed", JobSubmissionNextAccepted, "completed"),
		expectJob("claim_new_job", "processing"),
		expectJob("claim_same_token", "processing"),
		expectRuleError("claim_already_claimed", JobServiceErrorCodeAlreadyClaimed),
		expectNotProcessing("claim_not_processing", "completed"),
		expectRuleError("claim_expired", JobServiceErrorCodeExpired),
		expectJob("complete_stores_result", "completed"),
		expectRuleError("complete_claim_mismatch", JobServiceErrorCodeClaimMismatch),
		expectRuleError("complete_expired", JobServiceErrorCodeExpired),
		expectNotProcessing("complete_not_processing", "completed"),
		expectRuleError("complete_not_found", JobServiceErrorCodeNotFound),
		expectRuleError("complete_bad_request", JobServiceErrorCodeBadRequest).neverSentBecause("客戶端的 Complete 只接受 JobResult，result 是陣列的請求組不出來；這個範例只在確認任務服務對壞請求回 bad_request"),
		expectJob("fail_stores_result", "failed"),
		expectJob("fail_stores_article_not_found", "failed"),
		expectJob("fail_timed_out", "failed"),
	}
}

// examplesNotSentByGoClient 列出 contracts/job/operations.json 裡 Go 客戶端不會送出的範例名稱：
// 這些範例對 Go 沒有意義，所以不需要預期結果，TestJobServiceClientMatchesSharedExamples 也不檢查它們。
// 新增的範例預設都要在 sharedJobExampleExpectations 決定客戶端怎麼解讀，只有確定 Go 客戶端不會送出時才加進這份清單；
// 不依 parser 或 op 自動略過，是因為那樣之後真的需要 Go 處理的範例會被悄悄漏掉。
// 清單裡的名稱如果不在檔案裡 (範例被改名或刪除了)，測試會失敗並列出它，清單才不會留下過期的名稱。
var examplesNotSentByGoClient = []string{
	// 一般任務的建立與認領：Go 只建立與認領 parser 是 ai 的任務，不會送出 parser 是 regular 的請求。
	"create_regular_new",
	"create_regular_replay_expired",
	"create_conflict_regular_on_ai",
	"claim_regular",
	// 保存擷取 log：只有 Python 的擷取 worker 會送 save_extraction_log，Go 沒有這個操作，也沒有對應的常數。
	"save_extraction_log_saved",
	"save_extraction_log_claim_mismatch",
	"save_extraction_log_not_found",
	"save_extraction_log_bad_request",
}

// notSentExampleNames 把 Go 客戶端不會送出的範例名稱列表轉成對照表；名稱空白或重複時讓測試失敗。
func notSentExampleNames(t *testing.T, names []string) map[string]bool {
	t.Helper()
	byName := make(map[string]bool, len(names))
	for _, name := range names {
		if name == "" {
			t.Fatal("Go 客戶端不會送出的範例名稱不可為空")
		}
		if byName[name] {
			t.Fatalf("Go 客戶端不會送出的範例名稱重複：%q", name)
		}
		byName[name] = true
	}
	return byName
}

// sharedExampleListing 是共用範例檔和 Go 測試的兩份清單 (預期結果、不會送出的範例名稱) 對照之後的結果；
// 每個欄位都是範例名稱，空的代表沒有問題。
type sharedExampleListing struct {
	// unlisted 是檔案裡有、卻既沒有預期結果、也不在不會送出的清單裡的範例名稱，依檔案順序排列。
	unlisted []string
	// staleExpectations 是有預期結果、檔案裡卻沒有的範例名稱，已排序。
	staleExpectations []string
	// staleNotSent 是在不會送出的清單裡、檔案裡卻沒有的範例名稱，已排序。
	staleNotSent []string
	// listedTwice 是同時有預期結果、又在不會送出的清單裡的範例名稱，已排序；
	// 不會送出的範例沒有被檢查，它的預期結果永遠不會被用到，所以兩邊只能選一個。
	listedTwice []string
}

// compareSharedExampleListing 把檔案裡的範例名稱 (依檔案順序) 和兩份清單對照，找出沒有決定、過期與兩邊都列的名稱。
func compareSharedExampleListing(exampleNames []string, expectations map[string]jobServiceExpectation, notSent map[string]bool) sharedExampleListing {
	inFile := make(map[string]bool, len(exampleNames))
	var listing sharedExampleListing
	for _, name := range exampleNames {
		inFile[name] = true
		if _, hasExpectation := expectations[name]; !hasExpectation && !notSent[name] {
			listing.unlisted = append(listing.unlisted, name)
		}
	}
	for name := range expectations {
		if !inFile[name] {
			listing.staleExpectations = append(listing.staleExpectations, name)
		}
		if notSent[name] {
			listing.listedTwice = append(listing.listedTwice, name)
		}
	}
	for name := range notSent {
		if !inFile[name] {
			listing.staleNotSent = append(listing.staleNotSent, name)
		}
	}
	slices.Sort(listing.staleExpectations)
	slices.Sort(listing.staleNotSent)
	slices.Sort(listing.listedTwice)
	return listing
}

// reportSharedExampleListing 把對照出來的問題一項一項回報給測試，每項都列出範例名稱。
func reportSharedExampleListing(t *testing.T, listing sharedExampleListing) {
	t.Helper()
	if len(listing.unlisted) > 0 {
		t.Errorf("共用範例沒有對應的預期結果，請在 sharedJobExampleExpectations 決定客戶端要怎麼解讀這些範例；確定 Go 客戶端不會送出它們時，才加進 examplesNotSentByGoClient：%s", strings.Join(listing.unlisted, "、"))
	}
	if len(listing.staleExpectations) > 0 {
		t.Errorf("預期結果對應不到共用範例 (範例被改名或刪除了嗎？)：%s", strings.Join(listing.staleExpectations, "、"))
	}
	if len(listing.staleNotSent) > 0 {
		t.Errorf("examplesNotSentByGoClient 裡的名稱不是共用範例 (範例被改名或刪除了嗎？)：%s", strings.Join(listing.staleNotSent, "、"))
	}
	if len(listing.listedTwice) > 0 {
		t.Errorf("這些範例同時有預期結果、又列在 examplesNotSentByGoClient，兩邊只能選一個：%s", strings.Join(listing.listedTwice, "、"))
	}
}

// expectationsByName 把預期結果列表轉成以範例名稱為鍵的對照表；名稱空白或重複時讓測試失敗。
func expectationsByName(t *testing.T, list []jobServiceExpectation) map[string]jobServiceExpectation {
	t.Helper()
	byName := make(map[string]jobServiceExpectation, len(list))
	for _, expectation := range list {
		if expectation.name == "" {
			t.Fatal("預期結果的範例名稱不可為空")
		}
		if _, duplicated := byName[expectation.name]; duplicated {
			t.Fatalf("預期結果的範例名稱重複：%q", expectation.name)
		}
		byName[expectation.name] = expectation
	}
	return byName
}

// TestJobServiceClientMatchesSharedExamples 逐一檢查 contracts/job/operations.json 的每個範例：
// 客戶端以範例 request 裡的輸入組出的請求，必須和範例的 request 相同；範例的 response 交給客戶端解讀後，
// 必須和測試裡以範例名稱為鍵的預期結果相同。範例沒有預期結果、也不在 examplesNotSentByGoClient 時測試失敗並列出名稱；
// 在 examplesNotSentByGoClient 裡的範例 (例如一般任務的範例) 不檢查，也不需要預期結果；清單裡的名稱不是檔案裡的範例時也失敗並列出名稱。
// 六個操作都至少要有一個會檢查的範例。
// spectra-scenario: backend-ai-photo-parser / Check the Go client against the shared examples
// spectra-scenario: backend-ai-photo-parser / Skip the examples that the Go client does not send
func TestJobServiceClientMatchesSharedExamples(t *testing.T) {
	examples := loadSharedJobOperationExamples(t)
	expectations := expectationsByName(t, sharedJobExampleExpectations())
	notSent := notSentExampleNames(t, examplesNotSentByGoClient)

	seen := make(map[string]bool, len(examples))
	exampleNames := make([]string, 0, len(examples))
	coveredOperations := make(map[string]bool)
	for _, example := range examples {
		if seen[example.Name] {
			t.Fatalf("共用範例的名稱重複：%q", example.Name)
		}
		seen[example.Name] = true
		exampleNames = append(exampleNames, example.Name)
		if !notSent[example.Name] {
			coveredOperations[example.Operation] = true
		}
	}
	reportSharedExampleListing(t, compareSharedExampleListing(exampleNames, expectations, notSent))
	for _, operation := range []JobServiceOperation{JobServiceOperationCreate, JobServiceOperationConfirmDispatch, JobServiceOperationRejectDispatch, JobServiceOperationClaim, JobServiceOperationComplete, JobServiceOperationFail} {
		if !coveredOperations[string(operation)] {
			t.Errorf("共用範例沒有操作 %s 的範例", operation)
		}
	}

	for _, example := range examples {
		if notSent[example.Name] {
			continue
		}
		expectation, listed := expectations[example.Name]
		if !listed {
			continue
		}
		t.Run(example.Name, func(t *testing.T) {
			checkSharedJobExample(t, example, expectation)
		})
	}
}

// TestSharedExampleListingNamesEveryProblem 確認對照函式把四種問題都找得出來，並且各自列出名稱：
// 新範例沒有預期結果、也不在不會送出的清單 (unlisted)、預期結果對應不到範例 (staleExpectations)、
// 不會送出的清單裡有檔案沒有的名稱 (staleNotSent)，以及同一個範例兩邊都列 (listedTwice)；
// 另外確認每個範例都決定過之後，沒有任何問題，所以略過清單裡的範例不需要預期結果。
// spectra-scenario: backend-ai-photo-parser / Skip the examples that the Go client does not send
// spectra-scenario: backend-job-service / Make the Go test decide about a new example
func TestSharedExampleListingNamesEveryProblem(t *testing.T) {
	expectations := expectationsByName(t, []jobServiceExpectation{
		expectJob("claim_new_job", "processing"),
		expectJob("renamed_example", "processing"),
		expectJob("listed_twice_example", "processing"),
	})
	notSent := notSentExampleNames(t, []string{"create_regular_new", "claim_regular", "removed_example", "listed_twice_example"})
	exampleNames := []string{"claim_new_job", "create_regular_new", "claim_regular", "save_extraction_log_saved", "listed_twice_example"}

	listing := compareSharedExampleListing(exampleNames, expectations, notSent)

	want := sharedExampleListing{}
	want.unlisted = []string{"save_extraction_log_saved"}
	want.staleExpectations = []string{"renamed_example"}
	want.staleNotSent = []string{"removed_example"}
	want.listedTwice = []string{"listed_twice_example"}
	if !reflect.DeepEqual(listing, want) {
		t.Fatalf("對照結果不符：\ngot =%+v\nwant=%+v", listing, want)
	}

	decided := compareSharedExampleListing(
		[]string{"claim_new_job", "create_regular_new", "claim_regular"},
		expectationsByName(t, []jobServiceExpectation{expectJob("claim_new_job", "processing")}),
		notSentExampleNames(t, []string{"create_regular_new", "claim_regular"}),
	)
	if !reflect.DeepEqual(decided, sharedExampleListing{}) {
		t.Fatalf("每個範例都決定過，不應該有任何問題：%+v", decided)
	}
}

// checkSharedJobExample 檢查一個共用範例：先把範例的 response 交給解讀函式，再 (客戶端組得出請求時) 用客戶端的方法走完整的呼叫，
// 比對送出的請求與範例的 request。
func checkSharedJobExample(t *testing.T, example sharedJobOperationExample, expectation jobServiceExpectation) {
	t.Helper()
	operation := JobServiceOperation(example.Operation)
	var request sharedJobRequest
	if err := json.Unmarshal(example.Request, &request); err != nil {
		t.Fatalf("解析範例的 request 失敗：%v", err)
	}
	if request.Operation != example.Operation {
		t.Fatalf("範例的 op 與 request.op 不同：%q 與 %q", example.Operation, request.Operation)
	}

	// 先直接把範例的 response 交給解讀函式；complete 與 fail 是非同步呼叫，客戶端看不到回應，只能用這個方式確認解讀。
	result, err := interpretResponse(operation, request.JobID, example.Response)
	requireSharedOutcome(t, example, expectation, operation, result, err)

	if expectation.neverSent != "" {
		requireClientCannotBuild(t, operation, request)
		return
	}

	fake := newFakeJobServiceLambda(replyForExample(operation, example.Response))
	client, _ := newTestJobServiceClient(t, fake)
	gotResult, gotError := runClientOperation(t, client, operation, request)
	if isAsyncJobServiceOperation(operation) {
		if gotError != nil {
			t.Fatalf("非同步呼叫排進佇列應該成功：%v", gotError)
		}
	} else {
		requireSharedOutcome(t, example, expectation, operation, gotResult, gotError)
	}

	if len(fake.records) != 1 {
		t.Fatalf("客戶端應該剛好呼叫一次 Invoke：got=%d", len(fake.records))
	}
	record := fake.records[0]
	requireSameJSON(t, record.input.Payload, example.Request, "客戶端送出的請求")
	if aws.ToString(record.input.FunctionName) != testJobServiceFunctionARN {
		t.Fatalf("Invoke 的函式名稱不符：%q", aws.ToString(record.input.FunctionName))
	}
	_, isNop := record.retryer.(aws.NopRetryer)
	if isAsyncJobServiceOperation(operation) {
		if record.input.InvocationType != lambdatypes.InvocationTypeEvent || record.retryer != nil {
			t.Fatalf("非同步呼叫必須用 Event 並沿用 SDK 預設的重試：type=%s retryer=%T", record.input.InvocationType, record.retryer)
		}
	} else if record.input.InvocationType != lambdatypes.InvocationTypeRequestResponse || !isNop {
		t.Fatalf("同步呼叫必須用 RequestResponse 並停用 SDK 重試：type=%s retryer=%T", record.input.InvocationType, record.retryer)
	}
}

// replyForExample 回傳客戶端呼叫範例時替身要回的內容：同步呼叫是 200 加範例的 response，非同步呼叫是 202 加空內容。
func replyForExample(operation JobServiceOperation, response json.RawMessage) jobServiceReplyFunction {
	if isAsyncJobServiceOperation(operation) {
		return replyWithPayload(http.StatusAccepted, "")
	}
	return replyWithPayload(http.StatusOK, string(response))
}

// requireSharedOutcome 確認解讀結果與範例的預期結果相同：規則錯誤要比對代號、欄位、已保存狀態、說明與 retryable；
// 成功要比對任務文件、狀態與 next。
func requireSharedOutcome(t *testing.T, example sharedJobOperationExample, expectation jobServiceExpectation, operation JobServiceOperation, result jobServiceResult, err error) {
	t.Helper()
	var want sharedJobResponse
	if err := json.Unmarshal(example.Response, &want); err != nil {
		t.Fatalf("解析範例的 response 失敗：%v", err)
	}
	if expectation.ruleCode != "" {
		ruleError := requireRuleError(t, err, operation, expectation.ruleCode)
		if ruleError.Field != expectation.ruleField || !sameOptionalString(ruleError.Status, expectation.ruleStatus) {
			t.Fatalf("規則錯誤的 field 或 status 不符：got field=%q status=%v want field=%q status=%v", ruleError.Field, ruleError.Status, expectation.ruleField, expectation.ruleStatus)
		}
		if ruleError.Message != want.Error.Message || ruleError.Retryable != want.Error.Retryable {
			t.Fatalf("規則錯誤的 message 或 retryable 與範例不同：got=%+v want=%+v", *ruleError, want.Error)
		}
		return
	}
	if err != nil {
		t.Fatalf("預期成功，實際得到錯誤：%v", err)
	}
	var wantJob Job
	if decodeError := json.Unmarshal(want.Job, &wantJob); decodeError != nil {
		t.Fatalf("解析範例回應裡的任務失敗：%v", decodeError)
	}
	if !reflect.DeepEqual(result.job, wantJob) {
		t.Fatalf("解讀出的任務與範例不同：\ngot =%+v\nwant=%+v", result.job, wantJob)
	}
	if result.job.Status != expectation.jobStatus {
		t.Fatalf("任務狀態不符：got=%q want=%q", result.job.Status, expectation.jobStatus)
	}
	if result.created != expectation.created || result.next != expectation.next {
		t.Fatalf("created 或 next 不符：got created=%t next=%q want created=%t next=%q", result.created, result.next, expectation.created, expectation.next)
	}
}

// requireClientCannotBuild 確認客戶端真的組不出這個範例的請求，讓「客戶端不會送出這種請求」的標記不會過期：
// complete 的 result 不是 JobResult 物件，或 fail 沒有剛好帶 result 與 timed_out 其中一個。
func requireClientCannotBuild(t *testing.T, operation JobServiceOperation, request sharedJobRequest) {
	t.Helper()
	switch operation {
	case JobServiceOperationComplete:
		if _, err := decodeExampleJobResult(request.Result); err == nil {
			t.Fatal("範例標記為客戶端不會送出，但 complete 的 result 其實能轉成 JobResult，請拿掉標記並讓客戶端送出它")
		}
	case JobServiceOperationFail:
		if _, err := exampleJobFailure(request); err == nil {
			t.Fatal("範例標記為客戶端不會送出，但 fail 的內容其實能由客戶端組出，請拿掉標記並讓客戶端送出它")
		}
	default:
		t.Fatalf("只有 complete 與 fail 的範例可以標記為客戶端不會送出，實際是 %s", operation)
	}
}

// decodeExampleJobResult 把範例裡的 result 轉成 JobResult；不是只含 JobResult 欄位的 JSON 物件時回傳錯誤。
func decodeExampleJobResult(raw json.RawMessage) (JobResult, error) {
	var result JobResult
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return JobResult{}, err
	}
	return result, nil
}

// exampleJobFailure 把 fail 範例的輸入轉成客戶端的失敗內容：剛好帶 result 或 timed_out 其中一個時成功，否則回傳錯誤。
func exampleJobFailure(request sharedJobRequest) (JobFailure, error) {
	hasResult := len(request.Result) > 0
	switch {
	case hasResult && !request.TimedOut:
		result, err := decodeExampleJobResult(request.Result)
		if err != nil {
			return JobFailure{}, err
		}
		return FailureWithResult(result), nil
	case !hasResult && request.TimedOut:
		return FailureTimedOut(), nil
	default:
		return JobFailure{}, errors.New("fail 沒有剛好帶 result 或 timed_out 其中一個")
	}
}

// runClientOperation 以範例 request 裡的輸入呼叫客戶端對應的方法，回傳同步呼叫的解讀結果與錯誤；
// 非同步呼叫看不到回應，結果是零值，錯誤是排進佇列時的錯誤。
func runClientOperation(t *testing.T, client *LambdaJobServiceClient, operation JobServiceOperation, request sharedJobRequest) (jobServiceResult, error) {
	t.Helper()
	ctx := context.Background()
	switch operation {
	case JobServiceOperationCreate:
		created, err := client.Create(ctx, request.JobID, request.BlogURL)
		if err != nil {
			return jobServiceResult{}, err
		}
		return jobServiceResult{created: created.Created, next: created.Next, job: created.Job}, nil
	case JobServiceOperationConfirmDispatch:
		confirmed, err := client.ConfirmDispatch(ctx, request.JobID)
		if err != nil {
			return jobServiceResult{}, err
		}
		return jobServiceResult{next: confirmed.Next, job: confirmed.Job}, nil
	case JobServiceOperationRejectDispatch:
		rejected, err := client.RejectDispatch(ctx, request.JobID)
		if err != nil {
			return jobServiceResult{}, err
		}
		return jobServiceResult{next: rejected.Next, job: rejected.Job}, nil
	case JobServiceOperationClaim:
		job, err := client.Claim(ctx, request.JobID, request.ClaimToken, request.RequestID)
		if err != nil {
			return jobServiceResult{}, err
		}
		return jobServiceResult{job: job}, nil
	case JobServiceOperationComplete:
		result, err := decodeExampleJobResult(request.Result)
		if err != nil {
			t.Fatalf("complete 範例的 result 應該能轉成 JobResult：%v", err)
		}
		return jobServiceResult{}, client.Complete(ctx, request.JobID, request.ClaimToken, result)
	case JobServiceOperationFail:
		failure, err := exampleJobFailure(request)
		if err != nil {
			t.Fatalf("fail 範例的內容應該能由客戶端組出：%v", err)
		}
		return jobServiceResult{}, client.Fail(ctx, request.JobID, request.ClaimToken, failure)
	}
	t.Fatalf("範例的操作 %q 不是 Go 會呼叫的六個操作之一", operation)
	return jobServiceResult{}, nil
}

// TestJobServiceClientInvocationModes 確認六個操作的呼叫方式：同步呼叫用 RequestResponse、關閉 SDK 重試 (aws.NopRetryer)、
// 每次最多等 15 秒；非同步呼叫用 Event、沿用 SDK 預設的重試，整個呼叫 (含 SDK 重試) 同樣最多等 15 秒。
// 兩種呼叫在呼叫端 context 剩餘時間更短時，都以呼叫端的期限為準。
func TestJobServiceClientInvocationModes(t *testing.T) {
	for _, call := range allJobServiceCalls() {
		t.Run(call.name, func(t *testing.T) {
			isAsync := isAsyncJobServiceOperation(call.operation)

			fake := newFakeJobServiceLambda(replyForCall(call))
			client, _ := newTestJobServiceClient(t, fake)
			started := time.Now()
			if err := call.call(context.Background(), client); err != nil {
				t.Fatalf("呼叫應該成功：%v", err)
			}
			finished := time.Now()
			if len(fake.records) != 1 {
				t.Fatalf("應該剛好呼叫一次 Invoke：got=%d", len(fake.records))
			}
			record := fake.records[0]
			if aws.ToString(record.input.FunctionName) != testJobServiceFunctionARN {
				t.Fatalf("Invoke 的函式名稱不符：%q", aws.ToString(record.input.FunctionName))
			}
			if isAsync {
				if record.input.InvocationType != lambdatypes.InvocationTypeEvent {
					t.Fatalf("非同步呼叫必須用 Event：%s", record.input.InvocationType)
				}
				if record.retryer != nil {
					t.Fatalf("非同步呼叫必須沿用 SDK 預設的重試，不可指定重試方式：%T", record.retryer)
				}
			} else {
				if record.input.InvocationType != lambdatypes.InvocationTypeRequestResponse {
					t.Fatalf("同步呼叫必須用 RequestResponse：%s", record.input.InvocationType)
				}
				if _, isNop := record.retryer.(aws.NopRetryer); !isNop || record.retryer.MaxAttempts() != 1 {
					t.Fatalf("同步呼叫必須停用 SDK 重試：retryer=%T", record.retryer)
				}
			}
			// 同步與非同步共用同一個 15 秒上限；非同步呼叫的上限涵蓋 SDK 重試的所有嘗試，因為整個 Invoke 用同一個 context。
			if !record.hasDeadline || record.deadline.Before(started.Add(15*time.Second)) || record.deadline.After(finished.Add(15*time.Second)) {
				t.Fatalf("呼叫最多等 15 秒：deadline=%v hasDeadline=%t", record.deadline, record.hasDeadline)
			}

			// 呼叫端剩餘的時間比 15 秒短時，以呼叫端的期限為準。
			shortFake := newFakeJobServiceLambda(replyForCall(call))
			shortClient, _ := newTestJobServiceClient(t, shortFake)
			parent, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			parentDeadline, _ := parent.Deadline()
			if err := call.call(parent, shortClient); err != nil {
				t.Fatalf("呼叫應該成功：%v", err)
			}
			shortRecord := shortFake.records[0]
			if !shortRecord.hasDeadline || !shortRecord.deadline.Equal(parentDeadline) {
				t.Fatalf("呼叫端剩餘時間較短時應以它的期限為準：got=%v want=%v", shortRecord.deadline, parentDeadline)
			}
		})
	}
}

// jobServiceFailureCase 是一種「Lambda Invoke 本身回傳錯誤」的情況，以及客戶端預期的分類。
type jobServiceFailureCase struct {
	// name 是子測試名稱。
	name string
	// err 是 Lambda Invoke 回傳的錯誤。
	err error
	// kind 是預期的呼叫失敗分類。
	kind CallFailureKind
	// errorCode 是預期保留下來的 AWS 錯誤代碼；沒有時是空字串。
	errorCode string
	// httpStatus 是預期保留下來的 HTTP 狀態碼；沒有時是 0。
	httpStatus int
}

// failureCase 建立一筆呼叫失敗的情況。
func failureCase(name string, err error, kind CallFailureKind, errorCode string, httpStatus int) jobServiceFailureCase {
	return jobServiceFailureCase{name: name, err: err, kind: kind, errorCode: errorCode, httpStatus: httpStatus}
}

// TestJobServiceClientClassifiesInvokeErrors 確認 Lambda Invoke 回傳的各種錯誤 (節流、逾時、取消、Lambda 服務的其他錯誤、連線錯誤)，
// 在六個操作都歸成對應的呼叫失敗分類，保留 AWS 錯誤代碼與 HTTP 狀態碼，而且只呼叫一次 (客戶端自己不重試)。
func TestJobServiceClientClassifiesInvokeErrors(t *testing.T) {
	cases := []jobServiceFailureCase{
		failureCase("節流：TooManyRequestsException", lambdaTypedResponseError(http.StatusTooManyRequests, &lambdatypes.TooManyRequestsException{Message: aws.String("Rate Exceeded.")}), CallFailureKindThrottled, "TooManyRequestsException", http.StatusTooManyRequests),
		failureCase("節流：只有 HTTP 狀態碼 429", lambdaHTTPResponseError(http.StatusTooManyRequests, "SomeNewThrottleCode", smithy.FaultClient), CallFailureKindThrottled, "SomeNewThrottleCode", http.StatusTooManyRequests),
		failureCase("逾時：context 到期", fmt.Errorf("send request failed: %w", context.DeadlineExceeded), CallFailureKindTimeout, "", 0),
		failureCase("逾時：SDK 的讀取逾時", &awshttp.ResponseTimeoutError{TimeoutDur: time.Second}, CallFailureKindTimeout, "", 0),
		failureCase("逾時：服務端回報 RequestTimeout", lambdaHTTPResponseError(http.StatusRequestTimeout, "RequestTimeout", smithy.FaultClient), CallFailureKindTimeout, "RequestTimeout", http.StatusRequestTimeout),
		failureCase("逾時：服務端回報 RequestTimeoutException", lambdaHTTPResponseError(http.StatusRequestTimeout, "RequestTimeoutException", smithy.FaultClient), CallFailureKindTimeout, "RequestTimeoutException", http.StatusRequestTimeout),
		failureCase("取消：context 被取消", fmt.Errorf("send request failed: %w", context.Canceled), CallFailureKindCanceled, "", 0),
		failureCase("取消：SDK 的 CanceledError", &smithy.CanceledError{Err: errors.New("request canceled")}, CallFailureKindCanceled, "", 0),
		failureCase("Lambda 服務錯誤：沒有呼叫權限", lambdaHTTPResponseError(http.StatusForbidden, "AccessDeniedException", smithy.FaultClient), CallFailureKindInvokeError, "AccessDeniedException", http.StatusForbidden),
		failureCase("Lambda 服務錯誤：函式不存在", lambdaHTTPResponseError(http.StatusNotFound, "ResourceNotFoundException", smithy.FaultClient), CallFailureKindInvokeError, "ResourceNotFoundException", http.StatusNotFound),
		failureCase("Lambda 服務錯誤：服務端錯誤", lambdaHTTPResponseError(http.StatusInternalServerError, "ServiceException", smithy.FaultServer), CallFailureKindInvokeError, "ServiceException", http.StatusInternalServerError),
		failureCase("連線錯誤", errors.New("dial tcp 10.0.0.1:443: connect: connection refused"), CallFailureKindConnection, "", 0),
	}
	for _, failure := range cases {
		for _, call := range allJobServiceCalls() {
			t.Run(failure.name+"/"+call.name, func(t *testing.T) {
				fake := newFakeJobServiceLambda(replyWithError(failure.err))
				client, _ := newTestJobServiceClient(t, fake)
				err := call.call(context.Background(), client)
				got := requireCallFailure(t, err, call.operation, failure.kind)
				if got.ErrorCode != failure.errorCode || got.HTTPStatus != failure.httpStatus {
					t.Fatalf("保留下來的錯誤代碼或狀態碼不符：got code=%q status=%d want code=%q status=%d", got.ErrorCode, got.HTTPStatus, failure.errorCode, failure.httpStatus)
				}
				if len(fake.records) != 1 {
					t.Fatalf("客戶端自己不重試，應該剛好呼叫一次 Invoke：got=%d", len(fake.records))
				}
			})
		}
	}
}

// TestJobServiceClientTimesOutWhenContextExpires 確認呼叫端的 context 到期時，客戶端回報逾時：
// Invoke 一直等到 context 結束才回傳錯誤，錯誤即使沒有提到逾時 (只說已取消)，也要以 context 到期為準。
func TestJobServiceClientTimesOutWhenContextExpires(t *testing.T) {
	waits := []jobServiceReplyCase{
		newReplyCase("錯誤包著 context 的逾時", func(ctx context.Context, _ *lambdaapi.InvokeInput) (*lambdaapi.InvokeOutput, error) {
			<-ctx.Done()
			return nil, fmt.Errorf("send request failed: %w", ctx.Err())
		}),
		newReplyCase("錯誤只說已取消", func(ctx context.Context, _ *lambdaapi.InvokeInput) (*lambdaapi.InvokeOutput, error) {
			<-ctx.Done()
			return nil, &smithy.CanceledError{Err: errors.New("request canceled")}
		}),
	}
	for _, wait := range waits {
		for _, call := range allJobServiceCalls() {
			t.Run(wait.name+"/"+call.name, func(t *testing.T) {
				fake := newFakeJobServiceLambda(wait.reply)
				client, logs := newTestJobServiceClient(t, fake)
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
				defer cancel()
				err := call.call(ctx, client)
				requireCallFailure(t, err, call.operation, CallFailureKindTimeout)
				record := requireOneCallRecord(t, logs)
				if record["outcome"] != string(CallFailureKindTimeout) {
					t.Fatalf("紀錄的 outcome 應該是 timeout：%v", record)
				}
			})
		}
	}
}

// jobServiceDoneContextCase 是一種「呼叫端的 context 在呼叫之前就已經結束」的情況。
type jobServiceDoneContextCase struct {
	// name 是子測試名稱。
	name string
	// ctx 是已經結束的 context。
	ctx context.Context
	// kind 是預期的呼叫失敗分類。
	kind CallFailureKind
}

// TestJobServiceClientDoesNotCallWhenContextIsDone 確認呼叫端的 context 已經到期或被取消時，客戶端不送出呼叫，
// 分別回報逾時與取消。
func TestJobServiceClientDoesNotCallWhenContextIsDone(t *testing.T) {
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()
	canceled, cancelCanceled := context.WithCancel(context.Background())
	cancelCanceled()

	cases := []jobServiceDoneContextCase{
		{name: "已到期", ctx: expired, kind: CallFailureKindTimeout},
		{name: "已取消", ctx: canceled, kind: CallFailureKindCanceled},
	}
	for _, scenario := range cases {
		for _, call := range allJobServiceCalls() {
			t.Run(scenario.name+"/"+call.name, func(t *testing.T) {
				fake := newFakeJobServiceLambda(replyForCall(call))
				client, _ := newTestJobServiceClient(t, fake)
				err := call.call(scenario.ctx, client)
				requireCallFailure(t, err, call.operation, scenario.kind)
				if len(fake.records) != 0 {
					t.Fatalf("context 已經結束時不應該送出呼叫：got=%d", len(fake.records))
				}
			})
		}
	}
}

// TestJobServiceClientReportsFunctionError 確認任務服務執行失敗 (回應帶 FunctionError，例如函式例外或執行逾時) 時，
// 四個同步操作都回報 function_error，而且錯誤文字與紀錄不含回應內容。
func TestJobServiceClientReportsFunctionError(t *testing.T) {
	payload := fmt.Sprintf(`{"errorMessage":"Task timed out %s","errorType":"Sandbox.Timedout"}`, testJobServiceSecretText)
	for _, call := range syncJobServiceCalls() {
		t.Run(call.name, func(t *testing.T) {
			output := &lambdaapi.InvokeOutput{StatusCode: http.StatusOK, FunctionError: aws.String("Unhandled"), Payload: []byte(payload)}
			fake := newFakeJobServiceLambda(replyWithOutput(output))
			client, logs := newTestJobServiceClient(t, fake)
			err := call.call(context.Background(), client)
			requireCallFailure(t, err, call.operation, CallFailureKindFunctionError)
			requireNoSecretsInLogs(t, logs, testJobServiceSecretText, "Task timed out")
			if strings.Contains(err.Error(), testJobServiceSecretText) {
				t.Fatalf("錯誤文字不可含回應內容：%v", err)
			}
		})
	}
}

// TestJobServiceClientRejectsResponsesThatAreNotJSONObjects 確認回應不是 JSON 物件 (空白、null、陣列、字串、數字、布林、不合法的 JSON、
// 前後有多餘資料) 時，四個同步操作都回報 not_json_object，而且紀錄與錯誤文字不含回應內容。
func TestJobServiceClientRejectsResponsesThatAreNotJSONObjects(t *testing.T) {
	payloads := []string{
		"",
		"null",
		"[]",
		`"text"`,
		"123",
		"true",
		testJobServiceSecretText,
		`{"ok":true}{"ok":true}`,
	}
	for _, payload := range payloads {
		for _, call := range syncJobServiceCalls() {
			t.Run(fmt.Sprintf("%q/%s", payload, call.name), func(t *testing.T) {
				fake := newFakeJobServiceLambda(replyWithPayload(http.StatusOK, payload))
				client, logs := newTestJobServiceClient(t, fake)
				err := call.call(context.Background(), client)
				requireCallFailure(t, err, call.operation, CallFailureKindNotJSONObject)
				requireNoSecretsInLogs(t, logs, testJobServiceSecretText)
				if strings.Contains(err.Error(), testJobServiceSecretText) {
					t.Fatalf("錯誤文字不可含回應內容：%v", err)
				}
			})
		}
	}
}

// jobServiceShapeCase 是一種「回應是 JSON 物件，但形狀不對」的情況。
type jobServiceShapeCase struct {
	// name 是子測試名稱，說明這個回應哪裡不對。
	name string
	// operation 是這個回應所屬的操作，決定要檢查哪些欄位。
	operation JobServiceOperation
	// payload 是任務服務的回應內容。
	payload string
}

// shapeCase 建立一筆回應形狀不對的情況。
func shapeCase(name string, operation JobServiceOperation, payload string) jobServiceShapeCase {
	return jobServiceShapeCase{name: name, operation: operation, payload: payload}
}

// wrongShapeCases 列出各種形狀不對的回應：ok 缺少或不是布林、成功卻沒有 job 或 job 不對 (含缺少必要欄位或它是 null)、create 的 created 與 next 不對、
// confirm_dispatch 與 reject_dispatch 的 next 不對、失敗卻沒有 error 或 error 的欄位不對、conflict 與 not_processing 缺少必要欄位。
func wrongShapeCases() []jobServiceShapeCase {
	job := testJobServiceJobJSON("processing")
	failure := func(code, extra string) string {
		return fmt.Sprintf(`{"ok":false,"error":{"code":%q,"message":"m","retryable":false%s}}`, code, extra)
	}
	cases := []jobServiceShapeCase{
		shapeCase("ok 不存在", JobServiceOperationClaim, fmt.Sprintf(`{"job":%s}`, job)),
		shapeCase("ok 是字串", JobServiceOperationClaim, fmt.Sprintf(`{"ok":"true","job":%s}`, job)),
		shapeCase("ok 是數字", JobServiceOperationClaim, fmt.Sprintf(`{"ok":1,"job":%s}`, job)),
		shapeCase("ok 是 null", JobServiceOperationClaim, fmt.Sprintf(`{"ok":null,"job":%s}`, job)),
		shapeCase("成功卻沒有 job", JobServiceOperationClaim, `{"ok":true}`),
		shapeCase("job 是 null", JobServiceOperationClaim, `{"ok":true,"job":null}`),
		shapeCase("job 是陣列", JobServiceOperationClaim, `{"ok":true,"job":[]}`),
		shapeCase("job 是字串", JobServiceOperationClaim, `{"ok":true,"job":"job"}`),
		shapeCase("job 不是請求的那個任務", JobServiceOperationClaim, fmt.Sprintf(`{"ok":true,"job":%s}`, strings.Replace(job, testJobServiceJobID, "other", 1))),
		shapeCase("job 的狀態不認得", JobServiceOperationClaim, fmt.Sprintf(`{"ok":true,"job":%s}`, testJobServiceJobJSON("weird"))),
		shapeCase("job 的欄位型別不對", JobServiceOperationClaim, fmt.Sprintf(`{"ok":true,"job":%s}`, strings.Replace(job, `"created_at":1900000000`, `"created_at":"yesterday"`, 1))),
		shapeCase("create 沒有 created", JobServiceOperationCreate, fmt.Sprintf(`{"ok":true,"next":"dispatch","job":%s}`, job)),
		shapeCase("create 的 created 不是布林", JobServiceOperationCreate, fmt.Sprintf(`{"ok":true,"created":"yes","next":"dispatch","job":%s}`, job)),
		shapeCase("create 沒有 next", JobServiceOperationCreate, fmt.Sprintf(`{"ok":true,"created":true,"job":%s}`, job)),
		shapeCase("create 的 next 不認得", JobServiceOperationCreate, fmt.Sprintf(`{"ok":true,"created":true,"next":"retry","job":%s}`, job)),
		shapeCase("create 的 next 不是字串", JobServiceOperationCreate, fmt.Sprintf(`{"ok":true,"created":true,"next":1,"job":%s}`, job)),
		shapeCase("confirm_dispatch 沒有 next", JobServiceOperationConfirmDispatch, fmt.Sprintf(`{"ok":true,"job":%s}`, job)),
		shapeCase("confirm_dispatch 回了 dispatch", JobServiceOperationConfirmDispatch, fmt.Sprintf(`{"ok":true,"next":"dispatch","job":%s}`, job)),
		shapeCase("reject_dispatch 的 next 不認得", JobServiceOperationRejectDispatch, fmt.Sprintf(`{"ok":true,"next":"later","job":%s}`, job)),
		shapeCase("失敗卻沒有 error", JobServiceOperationClaim, `{"ok":false}`),
		shapeCase("error 是 null", JobServiceOperationClaim, `{"ok":false,"error":null}`),
		shapeCase("error 是陣列", JobServiceOperationClaim, `{"ok":false,"error":[]}`),
		shapeCase("error.code 不存在", JobServiceOperationClaim, `{"ok":false,"error":{"message":"m","retryable":false}}`),
		shapeCase("error.code 不是字串", JobServiceOperationClaim, `{"ok":false,"error":{"code":1,"message":"m","retryable":false}}`),
		shapeCase("error.message 不存在", JobServiceOperationClaim, `{"ok":false,"error":{"code":"expired","retryable":false}}`),
		shapeCase("error.message 不是字串", JobServiceOperationClaim, `{"ok":false,"error":{"code":"expired","message":null,"retryable":false}}`),
		shapeCase("error.retryable 不存在", JobServiceOperationClaim, `{"ok":false,"error":{"code":"expired","message":"m"}}`),
		shapeCase("error.retryable 不是布林", JobServiceOperationClaim, `{"ok":false,"error":{"code":"expired","message":"m","retryable":"false"}}`),
		shapeCase("conflict 沒有 field", JobServiceOperationCreate, failure("conflict", "")),
		shapeCase("conflict 的 field 不是字串", JobServiceOperationCreate, failure("conflict", `,"field":1`)),
		shapeCase("not_processing 沒有 status", JobServiceOperationClaim, failure("not_processing", "")),
		shapeCase("not_processing 的 status 是數字", JobServiceOperationClaim, failure("not_processing", `,"status":1`)),
	}
	// 任務文件一定要有的六個欄位逐一拿掉或改成 null：Go 解開後只會得到零值，不能當成成功。
	// 這裡另外列出欄位名稱，不引用 jobRequiredFields，避免清單被改短時測試跟著變少。
	for _, field := range []string{"job_id", "status", "blog_url", "created_at", "parser", "expires_at"} {
		cases = append(cases,
			shapeCase("job 缺少 "+field, JobServiceOperationClaim, fmt.Sprintf(`{"ok":true,"job":%s}`, testJobServiceJobJSONWithField(field, ""))),
			shapeCase("job 的 "+field+" 是 null", JobServiceOperationClaim, fmt.Sprintf(`{"ok":true,"job":%s}`, testJobServiceJobJSONWithField(field, "null"))),
		)
	}
	return cases
}

// testJobServiceJobJSONWithField 以處理中的測試任務為底，把指定欄位換成給定的原始 JSON 值；value 是空字串時拿掉這個欄位。
func testJobServiceJobJSONWithField(field, value string) string {
	var document map[string]json.RawMessage
	if err := json.Unmarshal([]byte(testJobServiceJobJSON("processing")), &document); err != nil {
		panic(err)
	}
	if value == "" {
		delete(document, field)
	} else {
		document[field] = json.RawMessage(value)
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

// TestJobServiceClientRejectsWrongShapes 確認回應形狀只要有一處不對，就是 malformed_response 的呼叫失敗，不猜測、不補預設值：
// 先直接交給解讀函式，再讓同步操作經客戶端走一遍。
func TestJobServiceClientRejectsWrongShapes(t *testing.T) {
	for _, shape := range wrongShapeCases() {
		t.Run(shape.name, func(t *testing.T) {
			_, err := interpretResponse(shape.operation, testJobServiceJobID, []byte(shape.payload))
			requireCallFailure(t, err, shape.operation, CallFailureKindMalformedResponse)
		})
	}
	t.Run("經客戶端呼叫", func(t *testing.T) {
		for _, call := range syncJobServiceCalls() {
			fake := newFakeJobServiceLambda(replyWithPayload(http.StatusOK, `{"ok":true}`))
			client, logs := newTestJobServiceClient(t, fake)
			err := call.call(context.Background(), client)
			requireCallFailure(t, err, call.operation, CallFailureKindMalformedResponse)
			record := requireOneCallRecord(t, logs)
			if record["outcome"] != string(CallFailureKindMalformedResponse) {
				t.Fatalf("紀錄的 outcome 應該是 malformed_response：%v", record)
			}
		}
	})
	t.Run("沒有輸出內容", func(t *testing.T) {
		fake := newFakeJobServiceLambda(replyWithOutput(nil))
		client, _ := newTestJobServiceClient(t, fake)
		_, err := client.Claim(context.Background(), testJobServiceJobID, testJobServiceClaimToken, testJobServiceRequestID)
		requireCallFailure(t, err, JobServiceOperationClaim, CallFailureKindMalformedResponse)
	})
}

// TestJobServiceClientRejectsUnknownErrorCodes 確認任務服務回了沒有列出的錯誤代號時，一律當成 unknown_error_code 的呼叫失敗：
// 包含全新的代號、只有 get_packageable 才會回的 not_ready、空字串與大小寫不同的寫法；紀錄不記這個代號的文字。
func TestJobServiceClientRejectsUnknownErrorCodes(t *testing.T) {
	for _, code := range []string{"zzz_new_code", "not_ready", "", "Conflict", "invalid"} {
		t.Run(fmt.Sprintf("%q", code), func(t *testing.T) {
			payload := fmt.Sprintf(`{"ok":false,"error":{"code":%q,"message":"m","retryable":false}}`, code)
			fake := newFakeJobServiceLambda(replyWithPayload(http.StatusOK, payload))
			client, logs := newTestJobServiceClient(t, fake)
			_, err := client.Claim(context.Background(), testJobServiceJobID, testJobServiceClaimToken, testJobServiceRequestID)
			requireCallFailure(t, err, JobServiceOperationClaim, CallFailureKindUnknownErrorCode)
			record := requireOneCallRecord(t, logs)
			if record["outcome"] != string(CallFailureKindUnknownErrorCode) {
				t.Fatalf("紀錄的 outcome 應該是 unknown_error_code：%v", record)
			}
			requireNoSecretsInLogs(t, logs, code)
		})
	}
}

// TestJobServiceClientKeepsRuleErrorDetails 確認規則錯誤保留任務服務帶的額外資訊：
// not_processing 的 status 可以是字串或 null (null 解成 nil)，unavailable 的 retryable 是 true，錯誤文字不含任務服務附的說明。
func TestJobServiceClientKeepsRuleErrorDetails(t *testing.T) {
	failedStatus := "failed"
	weirdStatus := "weird"
	checkStatus := func(t *testing.T, statusField string, want *string) {
		t.Helper()
		payload := fmt.Sprintf(`{"ok":false,"error":{"code":"not_processing","message":%q,"retryable":false,%s}}`, testJobServiceSecretText, statusField)
		fake := newFakeJobServiceLambda(replyWithPayload(http.StatusOK, payload))
		client, logs := newTestJobServiceClient(t, fake)
		_, err := client.Claim(context.Background(), testJobServiceJobID, testJobServiceClaimToken, testJobServiceRequestID)
		ruleError := requireRuleError(t, err, JobServiceOperationClaim, JobServiceErrorCodeNotProcessing)
		if !sameOptionalString(ruleError.Status, want) {
			t.Fatalf("status 不符：got=%v want=%v", ruleError.Status, want)
		}
		if ruleError.Message != testJobServiceSecretText {
			t.Fatalf("規則錯誤應該保留任務服務的說明：%q", ruleError.Message)
		}
		if strings.Contains(err.Error(), testJobServiceSecretText) {
			t.Fatalf("錯誤文字不可含任務服務附的說明：%v", err)
		}
		requireNoSecretsInLogs(t, logs, testJobServiceSecretText)
	}
	t.Run("status 是 null", func(t *testing.T) {
		checkStatus(t, `"status":null`, nil)
	})
	t.Run("status 是 failed", func(t *testing.T) {
		checkStatus(t, `"status":"failed"`, &failedStatus)
	})
	t.Run("status 是不認得的字串", func(t *testing.T) {
		checkStatus(t, `"status":"weird"`, &weirdStatus)
	})
	t.Run("unavailable 可以重試", func(t *testing.T) {
		payload := `{"ok":false,"error":{"code":"unavailable","message":"任務狀態更新發生競爭，請稍後重試。","retryable":true}}`
		fake := newFakeJobServiceLambda(replyWithPayload(http.StatusOK, payload))
		client, _ := newTestJobServiceClient(t, fake)
		_, err := client.Create(context.Background(), testJobServiceJobID, testJobServiceBlogURL)
		ruleError := requireRuleError(t, err, JobServiceOperationCreate, JobServiceErrorCodeUnavailable)
		if !ruleError.Retryable {
			t.Fatal("unavailable 的 retryable 應該是 true")
		}
	})
}

// TestJobServiceClientBuildsAsyncRequests 確認 complete 與 fail 的請求內容：結果裡的 nil 清單會變成空陣列、
// fail 剛好帶 result 或 timed_out 其中一個；組不出請求時 (結果含無法編成 JSON 的數字，或失敗內容沒有指定) 不送出呼叫。
func TestJobServiceClientBuildsAsyncRequests(t *testing.T) {
	t.Run("complete 的空清單是陣列", func(t *testing.T) {
		fake := newFakeJobServiceLambda(replyWithPayload(http.StatusAccepted, ""))
		client, _ := newTestJobServiceClient(t, fake)
		if err := client.Complete(context.Background(), testJobServiceJobID, testJobServiceClaimToken, JobResult{}); err != nil {
			t.Fatalf("呼叫應該成功：%v", err)
		}
		want := fmt.Sprintf(`{"op":"complete","job_id":%q,"claim_token":%q,"result":{"total_images":0,"successful_downloads":0,"failure_downloads":0,"image_urls":[],"errors":[],"elapsed_time":0}}`, testJobServiceJobID, testJobServiceClaimToken)
		requireSameJSON(t, fake.records[0].input.Payload, []byte(want), "complete 的請求")
	})
	t.Run("fail 只帶 timed_out", func(t *testing.T) {
		fake := newFakeJobServiceLambda(replyWithPayload(http.StatusAccepted, ""))
		client, _ := newTestJobServiceClient(t, fake)
		if err := client.Fail(context.Background(), testJobServiceJobID, testJobServiceClaimToken, FailureTimedOut()); err != nil {
			t.Fatalf("呼叫應該成功：%v", err)
		}
		want := fmt.Sprintf(`{"op":"fail","job_id":%q,"claim_token":%q,"timed_out":true}`, testJobServiceJobID, testJobServiceClaimToken)
		requireSameJSON(t, fake.records[0].input.Payload, []byte(want), "fail 逾時的請求")
	})
	t.Run("fail 只帶 result", func(t *testing.T) {
		fake := newFakeJobServiceLambda(replyWithPayload(http.StatusAccepted, ""))
		client, _ := newTestJobServiceClient(t, fake)
		failure := FailureWithResult(JobResult{Errors: []string{"文章解析失敗，請稍後再重新提交。"}})
		if err := client.Fail(context.Background(), testJobServiceJobID, testJobServiceClaimToken, failure); err != nil {
			t.Fatalf("呼叫應該成功：%v", err)
		}
		want := fmt.Sprintf(`{"op":"fail","job_id":%q,"claim_token":%q,"result":{"total_images":0,"successful_downloads":0,"failure_downloads":0,"image_urls":[],"errors":["文章解析失敗，請稍後再重新提交。"],"elapsed_time":0}}`, testJobServiceJobID, testJobServiceClaimToken)
		requireSameJSON(t, fake.records[0].input.Payload, []byte(want), "fail 失敗的請求")
	})

	notBuilt := []jobServiceCall{
		newJobServiceCall("complete 的結果含無法編成 JSON 的數字", JobServiceOperationComplete, "", func(ctx context.Context, client *LambdaJobServiceClient) error {
			return client.Complete(ctx, testJobServiceJobID, testJobServiceClaimToken, JobResult{ElapsedTime: math.NaN()})
		}),
		newJobServiceCall("fail 沒有指定內容", JobServiceOperationFail, "", func(ctx context.Context, client *LambdaJobServiceClient) error {
			return client.Fail(ctx, testJobServiceJobID, testJobServiceClaimToken, JobFailure{})
		}),
		newJobServiceCall("fail 同時指定結果與逾時", JobServiceOperationFail, "", func(ctx context.Context, client *LambdaJobServiceClient) error {
			return client.Fail(ctx, testJobServiceJobID, testJobServiceClaimToken, JobFailure{result: &JobResult{}, timedOut: true})
		}),
	}
	for _, scenario := range notBuilt {
		t.Run(scenario.name, func(t *testing.T) {
			fake := newFakeJobServiceLambda(replyWithPayload(http.StatusAccepted, ""))
			client, logs := newTestJobServiceClient(t, fake)
			err := scenario.call(context.Background(), client)
			requireCallFailure(t, err, scenario.operation, CallFailureKindRequestNotBuilt)
			if len(fake.records) != 0 {
				t.Fatalf("組不出請求時不應該送出呼叫：got=%d", len(fake.records))
			}
			record := requireOneCallRecord(t, logs)
			if record["outcome"] != string(CallFailureKindRequestNotBuilt) {
				t.Fatalf("紀錄的 outcome 應該是 request_not_built：%v", record)
			}
		})
	}
}

// TestJobServiceClientLimitsAsyncRequestsTo256KiB 確認非同步呼叫的請求內容以實際送出的 JSON 計算：
// 剛好 256 KiB (262144 位元組) 仍送出，多一個位元組就不送出，回傳 request_too_large，並寫一筆 outcome 是 request_too_large 的紀錄；
// complete 與 fail 都適用同一個上限，同步呼叫不受這個上限影響。
func TestJobServiceClientLimitsAsyncRequestsTo256KiB(t *testing.T) {
	// maxRequestBytes 是非同步呼叫的請求大小上限 256 KiB，以位元組計。
	const maxRequestBytes = 262144
	// resultWithPadding 組出一張照片、照片網址多帶 padding 個字元的結果，用來調整請求內容的大小。
	resultWithPadding := func(padding int) JobResult {
		return JobResult{ImageURLs: []string{"https://blogfiles.pstatic.net/" + strings.Repeat("a", padding)}}
	}
	// completeSize 算出 complete 請求內容的位元組數。
	completeSize := func(padding int) int {
		encoded, err := json.Marshal(jobServiceCompleteRequest{
			Operation:  JobServiceOperationComplete,
			JobID:      testJobServiceJobID,
			ClaimToken: testJobServiceClaimToken,
			Result:     normalizeJobResult(resultWithPadding(padding)),
		})
		if err != nil {
			t.Fatalf("計算請求大小失敗：%v", err)
		}
		return len(encoded)
	}
	// failSize 算出 fail 請求內容的位元組數。
	failSize := func(padding int) int {
		result := normalizeJobResult(resultWithPadding(padding))
		encoded, err := json.Marshal(jobServiceFailRequest{
			Operation:  JobServiceOperationFail,
			JobID:      testJobServiceJobID,
			ClaimToken: testJobServiceClaimToken,
			Result:     &result,
		})
		if err != nil {
			t.Fatalf("計算請求大小失敗：%v", err)
		}
		return len(encoded)
	}
	completeExactPadding := maxRequestBytes - completeSize(0)
	failExactPadding := maxRequestBytes - failSize(0)
	if completeSize(completeExactPadding) != maxRequestBytes || failSize(failExactPadding) != maxRequestBytes {
		t.Fatalf("測試的 padding 應讓請求內容剛好是 %d 位元組：complete=%d fail=%d", maxRequestBytes, completeSize(completeExactPadding), failSize(failExactPadding))
	}

	scenarios := []struct {
		// name 是子測試名稱。
		name string
		// operation 是這個呼叫對應的任務服務操作。
		operation JobServiceOperation
		// call 以指定的照片網址多餘字元數呼叫客戶端，回傳那次呼叫的錯誤。
		call func(client *LambdaJobServiceClient, padding int) error
		// exactPadding 是讓請求內容剛好等於上限的多餘字元數。
		exactPadding int
	}{
		{
			name:      "complete",
			operation: JobServiceOperationComplete,
			call: func(client *LambdaJobServiceClient, padding int) error {
				return client.Complete(context.Background(), testJobServiceJobID, testJobServiceClaimToken, resultWithPadding(padding))
			},
			exactPadding: completeExactPadding,
		},
		{
			name:      "fail",
			operation: JobServiceOperationFail,
			call: func(client *LambdaJobServiceClient, padding int) error {
				return client.Fail(context.Background(), testJobServiceJobID, testJobServiceClaimToken, FailureWithResult(resultWithPadding(padding)))
			},
			exactPadding: failExactPadding,
		},
	}
	for _, scenario := range scenarios {
		t.Run(scenario.name+" 剛好等於上限仍送出", func(t *testing.T) {
			fake := newFakeJobServiceLambda(replyWithPayload(http.StatusAccepted, ""))
			client, logs := newTestJobServiceClient(t, fake)
			if err := scenario.call(client, scenario.exactPadding); err != nil {
				t.Fatalf("剛好等於上限應該送出：%v", err)
			}
			if len(fake.records) != 1 || len(fake.records[0].input.Payload) != maxRequestBytes {
				t.Fatalf("應該送出一次，內容剛好 %d 位元組：records=%d", maxRequestBytes, len(fake.records))
			}
			requireCallRecord(t, requireOneCallRecord(t, logs), scenario.operation, "queued", "INFO")
		})
		t.Run(scenario.name+" 多一個位元組不送出", func(t *testing.T) {
			fake := newFakeJobServiceLambda(replyWithPayload(http.StatusAccepted, ""))
			client, logs := newTestJobServiceClient(t, fake)
			err := scenario.call(client, scenario.exactPadding+1)
			requireCallFailure(t, err, scenario.operation, CallFailureKindRequestTooLarge)
			if len(fake.records) != 0 {
				t.Fatalf("超過上限不應該送出呼叫：got=%d", len(fake.records))
			}
			requireCallRecord(t, requireOneCallRecord(t, logs), scenario.operation, string(CallFailureKindRequestTooLarge), "WARN")
		})
	}

	t.Run("同步呼叫不受這個上限影響", func(t *testing.T) {
		created := fmt.Sprintf(`{"ok":true,"created":true,"next":"dispatch","job":%s}`, testJobServiceJobJSON("processing"))
		fake := newFakeJobServiceLambda(replyWithPayload(http.StatusOK, created))
		client, _ := newTestJobServiceClient(t, fake)
		if _, err := client.Create(context.Background(), testJobServiceJobID, "https://blog.naver.com/"+strings.Repeat("a", maxRequestBytes)); err != nil {
			t.Fatalf("同步呼叫不受非同步的大小上限影響，應該成功：%v", err)
		}
		if len(fake.records) != 1 || len(fake.records[0].input.Payload) <= maxRequestBytes {
			t.Fatalf("同步呼叫應該送出一次，而且請求內容真的超過非同步的上限：records=%d", len(fake.records))
		}
	})
}

// TestJobServiceClientRejectsUnexpectedAsyncStatus 確認非同步呼叫成功時 Lambda 必須回 HTTP 202；其他狀態碼或沒有輸出內容，都當成呼叫失敗。
func TestJobServiceClientRejectsUnexpectedAsyncStatus(t *testing.T) {
	outputs := []jobServiceOutputCase{
		newOutputCase("狀態碼 200", &lambdaapi.InvokeOutput{StatusCode: http.StatusOK}),
		newOutputCase("狀態碼 500", &lambdaapi.InvokeOutput{StatusCode: http.StatusInternalServerError}),
		newOutputCase("沒有輸出內容", nil),
	}
	for _, scenario := range outputs {
		t.Run(scenario.name, func(t *testing.T) {
			fake := newFakeJobServiceLambda(replyWithOutput(scenario.output))
			client, _ := newTestJobServiceClient(t, fake)
			err := client.Complete(context.Background(), testJobServiceJobID, testJobServiceClaimToken, JobResult{})
			requireCallFailure(t, err, JobServiceOperationComplete, CallFailureKindMalformedResponse)
		})
	}
}

// jobServiceOutputCase 是一種「Lambda Invoke 沒有回錯誤，但輸出不是預期的樣子」的情況。
type jobServiceOutputCase struct {
	// name 是子測試名稱。
	name string
	// output 是 Invoke 回傳的輸出；nil 代表 SDK 沒有回傳內容。
	output *lambdaapi.InvokeOutput
}

// newOutputCase 建立一筆輸出不是預期樣子的情況。
func newOutputCase(name string, output *lambdaapi.InvokeOutput) jobServiceOutputCase {
	return jobServiceOutputCase{name: name, output: output}
}

// requireOneCallRecord 確認紀錄裡剛好有一筆 job_service_call，並回傳它。
func requireOneCallRecord(t *testing.T, logs *capturedLogs) map[string]any {
	t.Helper()
	records := recordsWithEvent(logs.records(t), "job_service_call")
	if len(records) != 1 {
		t.Fatalf("每次呼叫應該剛好印一行 job_service_call：got=%d\n%s", len(records), logs.text())
	}
	return records[0]
}

// requireCallRecord 確認一筆 job_service_call 紀錄的欄位：op、job_id、outcome 與等級，duration_ms 是不小於 0 的數字，
// 而且除了 time、level、msg、event 與 extraKeys 指定的欄位之外，不可以有其他欄位。
func requireCallRecord(t *testing.T, record map[string]any, operation JobServiceOperation, outcome, level string, extraKeys ...string) {
	t.Helper()
	if record["event"] != "job_service_call" || record["op"] != string(operation) || record["job_id"] != testJobServiceJobID || record["outcome"] != outcome || record["level"] != level {
		t.Fatalf("紀錄的欄位不符：%v want operation=%s job_id=%s outcome=%s level=%s", record, operation, testJobServiceJobID, outcome, level)
	}
	if duration := numberField(t, record, "duration_ms"); duration < 0 {
		t.Fatalf("duration_ms 不可為負數：%v", record)
	}
	allowed := append([]string{"time", "level", "msg", "event", "op", "job_id", "outcome", "duration_ms"}, extraKeys...)
	for key := range record {
		if !slices.Contains(allowed, key) {
			t.Fatalf("紀錄有不該出現的欄位 %q：%v", key, record)
		}
	}
}

// TestJobServiceClientRecordsTheReportedNextStep 逐列驗證「Reported next steps」表：create、confirm_dispatch 與 reject_dispatch 成功時，
// 那次呼叫的 job_service_call 帶任務服務回報的 next；claim 沒有下一步，紀錄就沒有這個欄位。
// spectra-scenario: backend-ai-photo-parser / Record the next step the job service reported
// spectra-scenario: backend-ai-photo-parser / Record the next step the job service reported / Reported next steps
func TestJobServiceClientRecordsTheReportedNextStep(t *testing.T) {
	job := testJobServiceJobJSON("processing")
	cases := []struct {
		// operation 是這一列呼叫的操作，也是子測試名稱的開頭。
		operation JobServiceOperation
		// response 是任務服務的成功回應。
		response string
		// wantNext 是預期紀錄帶的 next；空字串代表紀錄不能有這個欄位。
		wantNext string
	}{
		{operation: JobServiceOperationCreate, response: fmt.Sprintf(`{"ok":true,"created":true,"next":"dispatch","job":%s}`, job), wantNext: "dispatch"},
		{operation: JobServiceOperationCreate, response: fmt.Sprintf(`{"ok":true,"created":false,"next":"failed","job":%s}`, job), wantNext: "failed"},
		{operation: JobServiceOperationConfirmDispatch, response: fmt.Sprintf(`{"ok":true,"next":"accepted","job":%s}`, job), wantNext: "accepted"},
		{operation: JobServiceOperationRejectDispatch, response: fmt.Sprintf(`{"ok":true,"next":"failed","job":%s}`, job), wantNext: "failed"},
		{operation: JobServiceOperationClaim, response: fmt.Sprintf(`{"ok":true,"job":%s}`, job)},
	}
	calls := make(map[JobServiceOperation]jobServiceCall)
	for _, call := range allJobServiceCalls() {
		calls[call.operation] = call
	}
	for _, testCase := range cases {
		t.Run(string(testCase.operation)+" "+testCase.wantNext, func(t *testing.T) {
			client, logs := newTestJobServiceClient(t, newFakeJobServiceLambda(replyWithPayload(http.StatusOK, testCase.response)))
			if err := calls[testCase.operation].call(context.Background(), client); err != nil {
				t.Fatalf("呼叫應該成功：%v", err)
			}
			record := requireOneCallRecord(t, logs)
			if testCase.wantNext == "" {
				requireCallRecord(t, record, testCase.operation, "ok", "INFO")
				return
			}
			requireCallRecord(t, record, testCase.operation, "ok", "INFO", "next")
			if record["next"] != testCase.wantNext {
				t.Fatalf("紀錄應帶任務服務回報的 next：got=%v want=%s", record["next"], testCase.wantNext)
			}
		})
	}
}

// TestJobServiceClientWritesOneCallRecord 確認每次呼叫剛好印一行 job_service_call：
// 同步成功記 ok、非同步記 queued、規則錯誤記錯誤代號、呼叫失敗記分類名稱 (成功時的 next 由 TestJobServiceClientRecordsTheReportedNextStep 檢查)；
// 呼叫失敗帶有 AWS 錯誤代碼與 HTTP 狀態碼時另加兩個欄位；紀錄不含回應內容、認領代號、文章網址、函式 ARN 與帳號 ID。
func TestJobServiceClientWritesOneCallRecord(t *testing.T) {
	forbidden := []string{testJobServiceBlogURL, testJobServiceClaimToken, testJobServiceFunctionARN, testJobServiceAccountID, "請求與已保存的任務不符"}

	t.Run("同步呼叫成功記 ok", func(t *testing.T) {
		claim := fmt.Sprintf(`{"ok":true,"job":%s}`, testJobServiceJobJSON("processing"))
		fake := newFakeJobServiceLambda(replyWithPayload(http.StatusOK, claim))
		client, logs := newTestJobServiceClient(t, fake)
		if _, err := client.Claim(context.Background(), testJobServiceJobID, testJobServiceClaimToken, testJobServiceRequestID); err != nil {
			t.Fatalf("呼叫應該成功：%v", err)
		}
		requireCallRecord(t, requireOneCallRecord(t, logs), JobServiceOperationClaim, "ok", "INFO")
		requireNoSecretsInLogs(t, logs, forbidden...)
	})
	t.Run("非同步呼叫記 queued", func(t *testing.T) {
		fake := newFakeJobServiceLambda(replyWithPayload(http.StatusAccepted, ""))
		client, logs := newTestJobServiceClient(t, fake)
		if err := client.Complete(context.Background(), testJobServiceJobID, testJobServiceClaimToken, JobResult{}); err != nil {
			t.Fatalf("呼叫應該成功：%v", err)
		}
		requireCallRecord(t, requireOneCallRecord(t, logs), JobServiceOperationComplete, "queued", "INFO")
		requireNoSecretsInLogs(t, logs, forbidden...)
	})
	t.Run("規則錯誤記錯誤代號", func(t *testing.T) {
		payload := `{"ok":false,"error":{"code":"conflict","message":"請求與已保存的任務不符","retryable":false,"field":"parser"}}`
		fake := newFakeJobServiceLambda(replyWithPayload(http.StatusOK, payload))
		client, logs := newTestJobServiceClient(t, fake)
		_, err := client.Create(context.Background(), testJobServiceJobID, testJobServiceBlogURL)
		requireRuleError(t, err, JobServiceOperationCreate, JobServiceErrorCodeConflict)
		requireCallRecord(t, requireOneCallRecord(t, logs), JobServiceOperationCreate, "conflict", "WARN")
		requireNoSecretsInLogs(t, logs, forbidden...)
	})
	t.Run("呼叫失敗記分類名稱並帶 AWS 錯誤代碼與狀態碼", func(t *testing.T) {
		throttled := lambdaTypedResponseError(http.StatusTooManyRequests, &lambdatypes.TooManyRequestsException{Message: aws.String("Rate Exceeded.")})
		fake := newFakeJobServiceLambda(replyWithError(throttled))
		client, logs := newTestJobServiceClient(t, fake)
		_, err := client.ConfirmDispatch(context.Background(), testJobServiceJobID)
		requireCallFailure(t, err, JobServiceOperationConfirmDispatch, CallFailureKindThrottled)
		record := requireOneCallRecord(t, logs)
		requireCallRecord(t, record, JobServiceOperationConfirmDispatch, "throttled", "ERROR", "error_code", "error_http_status")
		if record["error_code"] != "TooManyRequestsException" || numberField(t, record, "error_http_status") != http.StatusTooManyRequests {
			t.Fatalf("紀錄應該帶 AWS 錯誤代碼與 HTTP 狀態碼：%v", record)
		}
		requireNoSecretsInLogs(t, logs, forbidden...)
	})
	t.Run("沒有 AWS 錯誤的呼叫失敗只有基本欄位", func(t *testing.T) {
		fake := newFakeJobServiceLambda(replyWithError(errors.New("dial tcp: connection refused")))
		client, logs := newTestJobServiceClient(t, fake)
		_, err := client.RejectDispatch(context.Background(), testJobServiceJobID)
		requireCallFailure(t, err, JobServiceOperationRejectDispatch, CallFailureKindConnection)
		requireCallRecord(t, requireOneCallRecord(t, logs), JobServiceOperationRejectDispatch, "connection_error", "ERROR")
	})
}

// jobServiceReplyCase 是一種有名字的替身回應，用在需要列出多種回應或錯誤的測試。
type jobServiceReplyCase struct {
	// name 是子測試名稱。
	name string
	// reply 決定替身回傳的內容或錯誤。
	reply jobServiceReplyFunction
}

// newReplyCase 建立一筆有名字的替身回應。
func newReplyCase(name string, reply jobServiceReplyFunction) jobServiceReplyCase {
	return jobServiceReplyCase{name: name, reply: reply}
}

// TestJobServiceClientKeepsUnknownConflictField 確認 conflict 的 field 是 Go 還不認得的值時，仍然是規則錯誤 (不是呼叫失敗)，
// 欄位原樣保留，由提交入口決定怎麼回答；conflict 重送也不會成功，不能當成可以重試的呼叫失敗。
// spectra-scenario: backend-ai-photo-parser / Answer a conflict that names an unknown field
func TestJobServiceClientKeepsUnknownConflictField(t *testing.T) {
	payload := `{"ok":false,"error":{"code":"conflict","message":"請求與已保存的任務不符","retryable":false,"field":"expires_at"}}`
	client, logs := newTestJobServiceClient(t, newFakeJobServiceLambda(replyWithPayload(http.StatusOK, payload)))
	_, err := client.Create(context.Background(), testJobServiceJobID, testJobServiceBlogURL)
	ruleError := requireRuleError(t, err, JobServiceOperationCreate, JobServiceErrorCodeConflict)
	if ruleError.Field != "expires_at" {
		t.Fatalf("不認得的欄位應原樣保留：%q", ruleError.Field)
	}
	requireCallRecord(t, requireOneCallRecord(t, logs), JobServiceOperationCreate, "conflict", "WARN")
}

// TestJobServiceClientKeepsSensitiveTextOutOfErrorsAndLogs 確認任務服務或 Lambda 回傳的內容 (含函式 ARN、帳號 ID 與其他回應文字) 不會出現在
// 客戶端回傳的錯誤文字與紀錄裡，而且客戶端不保留底層錯誤 (errors.Unwrap 取不到它)。
func TestJobServiceClientKeepsSensitiveTextOutOfErrorsAndLogs(t *testing.T) {
	leaking := fmt.Sprintf("User: arn:aws:sts::%s:assumed-role/test/session is not authorized to perform: lambda:InvokeFunction on resource: %s %s", testJobServiceAccountID, testJobServiceFunctionARN, testJobServiceSecretText)
	accessDenied := lambdaTypedResponseError(http.StatusForbidden, &smithy.GenericAPIError{Code: "AccessDeniedException", Message: leaking, Fault: smithy.FaultClient})
	functionError := &lambdaapi.InvokeOutput{StatusCode: http.StatusOK, FunctionError: aws.String("Unhandled"), Payload: []byte(fmt.Sprintf(`{"errorMessage":%q}`, leaking))}
	cases := []jobServiceReplyCase{
		newReplyCase("Lambda 服務回的錯誤", replyWithError(accessDenied)),
		newReplyCase("函式執行失敗", replyWithOutput(functionError)),
		newReplyCase("回應不是 JSON 物件", replyWithPayload(http.StatusOK, leaking)),
		newReplyCase("回應形狀不對", replyWithPayload(http.StatusOK, fmt.Sprintf(`{"ok":true,"detail":%q}`, leaking))),
		newReplyCase("規則錯誤的說明含敏感文字", replyWithPayload(http.StatusOK, fmt.Sprintf(`{"ok":false,"error":{"code":"expired","message":%q,"retryable":false}}`, leaking))),
	}
	for _, scenario := range cases {
		t.Run(scenario.name, func(t *testing.T) {
			fake := newFakeJobServiceLambda(scenario.reply)
			client, logs := newTestJobServiceClient(t, fake)
			_, err := client.Claim(context.Background(), testJobServiceJobID, testJobServiceClaimToken, testJobServiceRequestID)
			if err == nil {
				t.Fatal("預期呼叫失敗")
			}
			for _, text := range []string{testJobServiceFunctionARN, testJobServiceAccountID, testJobServiceSecretText} {
				if strings.Contains(err.Error(), text) {
					t.Fatalf("錯誤文字不可含 %q：%v", text, err)
				}
				requireNoSecretsInLogs(t, logs, text)
			}
			if errors.Unwrap(err) != nil {
				t.Fatalf("客戶端不應該保留底層錯誤：%v", errors.Unwrap(err))
			}
		})
	}
}

// TestNewLambdaJobServiceClientValidatesInputs 確認建立客戶端時：函式名稱空白回 ErrJobServiceFunctionRequired；
// Lambda 用戶端是 nil (含帶型別的 nil) 回 ErrJobServiceLambdaClientRequired；函式名稱前後的空白會去掉。
func TestNewLambdaJobServiceClientValidatesInputs(t *testing.T) {
	fake := newFakeJobServiceLambda(replyWithPayload(http.StatusAccepted, ""))
	var typedNil *fakeJobServiceLambda

	for _, name := range []string{"", "   ", "\t\n"} {
		if _, err := NewLambdaJobServiceClient(fake, name); !errors.Is(err, ErrJobServiceFunctionRequired) {
			t.Fatalf("函式名稱 %q 應該回 ErrJobServiceFunctionRequired：%v", name, err)
		}
	}
	if _, err := NewLambdaJobServiceClient(nil, testJobServiceFunctionARN); !errors.Is(err, ErrJobServiceLambdaClientRequired) {
		t.Fatalf("nil 的 Lambda 用戶端應該回 ErrJobServiceLambdaClientRequired：%v", err)
	}
	if _, err := NewLambdaJobServiceClient(typedNil, testJobServiceFunctionARN); !errors.Is(err, ErrJobServiceLambdaClientRequired) {
		t.Fatalf("帶型別的 nil 應該回 ErrJobServiceLambdaClientRequired：%v", err)
	}

	client, err := NewLambdaJobServiceClient(fake, "  "+testJobServiceFunctionARN+"\n")
	if err != nil {
		t.Fatalf("建立客戶端失敗：%v", err)
	}
	if err := client.Complete(context.Background(), testJobServiceJobID, testJobServiceClaimToken, JobResult{}); err != nil {
		t.Fatalf("呼叫應該成功：%v", err)
	}
	if len(fake.records) != 1 || aws.ToString(fake.records[0].input.FunctionName) != testJobServiceFunctionARN {
		t.Fatalf("函式名稱前後的空白應該去掉：%+v", fake.records)
	}
}
