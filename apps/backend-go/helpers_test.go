package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	stdhtml "html"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambdacontext"
	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	lambdaapi "github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// fixtureCase 是共用 fixture 檔 (contracts/job/cases.json) 裡的一個案例：案例名稱加上原始的任務 JSON。
type fixtureCase struct {
	// Case 是案例名稱，例如 new_pending，測試依它取出對應的任務。
	Case string `json:"case"`
	// Job 是這個案例的原始任務 JSON，之後再解析成 Job。
	Job json.RawMessage `json:"job"`
}

// loadAIPhotoJobFixtures 讀取 Go 與 Python 共用的任務 fixture，依案例名稱回傳任務。
// 檔案讀不到、案例名稱空白或重複、缺少必要案例時都讓測試失敗，確保兩邊用的是同一份資料。
func loadAIPhotoJobFixtures(t testing.TB) map[string]Job {
	t.Helper()
	path := filepath.Join("..", "..", "contracts", "job", "cases.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("讀取共用任務 fixture 失敗：%v", err)
	}
	var cases []fixtureCase
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatalf("解析共用任務 fixture 失敗：%v", err)
	}
	fixtures := make(map[string]Job, len(cases))
	for _, item := range cases {
		var job Job
		if err := json.Unmarshal(item.Job, &job); err != nil {
			t.Fatalf("解析 fixture 案例 %q 失敗：%v", item.Case, err)
		}
		if item.Case == "" || fixtures[item.Case].JobID != "" {
			t.Fatalf("fixture 案例名稱空白或重複：%q", item.Case)
		}
		fixtures[item.Case] = job
	}
	for _, name := range []string{"new_pending", "claimed", "completed", "expired_failed", "legacy_completed_without_ai_fields"} {
		if _, ok := fixtures[name]; !ok {
			t.Fatalf("共用 fixture 缺少案例 %q", name)
		}
	}
	return fixtures
}

// sharedBlogURLCase 是共用文章網址案例檔 (contracts/job/blog_urls.json) 裡的一個案例：一個提交的網址，加上它該得到的判斷結果。
type sharedBlogURLCase struct {
	// Input 是要檢查的網址字串，原樣照寫，包含前後空白與控制字元。
	Input string `json:"input"`
	// Normalized 是接受時該得到的正規網址；檔案裡寫 null 代表這個網址該被拒絕，所以用指標，nil 就是拒絕。
	Normalized *string `json:"normalized"`
	// Note 是這筆案例測的規則說明 (英文短句)，測試失敗時用它看出是哪一條規則。
	Note string `json:"note"`
}

// sharedBlogURLCaseFile 是共用文章網址案例檔的整體格式：一個物件，只有一個欄位 cases。
type sharedBlogURLCaseFile struct {
	// Cases 是檔案裡的所有案例，順序與檔案相同。
	Cases []sharedBlogURLCase `json:"cases"`
}

// loadSharedBlogURLCases 讀取 Python、Go 與 Web 共用的文章網址案例，依檔案順序回傳。
// 檔案讀不到、格式不對 (含多餘的欄位或資料)、沒有任何案例、input 或 note 重複，或 note 不是英文短句時都讓測試失敗，確保三邊用的是同一份資料。
func loadSharedBlogURLCases(t testing.TB) []sharedBlogURLCase {
	t.Helper()
	path := filepath.Join("..", "..", "contracts", "job", "blog_urls.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("讀取共用文章網址案例失敗：%v", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var file sharedBlogURLCaseFile
	if err := decoder.Decode(&file); err != nil {
		t.Fatalf("解析共用文章網址案例失敗：%v", err)
	}
	// 檔案只能有一個 JSON 物件，後面不可再接其他資料。
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		t.Fatal("共用文章網址案例檔在 JSON 物件之後還有多餘資料")
	}
	if len(file.Cases) == 0 {
		t.Fatal("共用文章網址案例檔沒有任何案例")
	}
	seen := make(map[string]bool, len(file.Cases))
	seenNotes := make(map[string]bool, len(file.Cases))
	for index, item := range file.Cases {
		if seen[item.Input] {
			t.Fatalf("共用文章網址案例的 input 重複 (第 %d 筆)：%q", index, item.Input)
		}
		seen[item.Input] = true
		// note 是 Web 測試的子測試名稱，重複或空白時看不出是哪一筆失敗；規定用英文短句，所以只能有可顯示的 ASCII 字元。
		if seenNotes[item.Note] {
			t.Fatalf("共用文章網址案例的 note 重複 (第 %d 筆)：%q", index, item.Note)
		}
		seenNotes[item.Note] = true
		if strings.TrimSpace(item.Note) == "" || strings.ContainsFunc(item.Note, func(char rune) bool { return char < ' ' || char > '~' }) {
			t.Fatalf("共用文章網址案例的 note 必須是英文短句 (第 %d 筆)：%q", index, item.Note)
		}
	}
	return file.Cases
}

// cloneJob 深層複製任務，避免測試與儲存共用同一個指標而意外互相改動。
func cloneJob(job Job) Job {
	if job.UpdatedAt != nil {
		value := *job.UpdatedAt
		job.UpdatedAt = &value
	}
	if job.DispatchConfirmedAt != nil {
		value := *job.DispatchConfirmedAt
		job.DispatchConfirmedAt = &value
	}
	if job.WorkerClaimedAt != nil {
		value := *job.WorkerClaimedAt
		job.WorkerClaimedAt = &value
	}
	if job.Result != nil {
		result := *job.Result
		if result.ImageURLs != nil {
			result.ImageURLs = append([]string{}, result.ImageURLs...)
		}
		if result.Errors != nil {
			result.Errors = append([]string{}, result.Errors...)
		}
		job.Result = &result
	}
	return job
}

// fakeDispatcher 是 BackgroundDispatcher 的替身：記錄每次派送的次數、目標 ARN 與事件，
// 可指定要回傳的錯誤，也可指定派送後要執行的動作 (例如快轉時鐘)。
type fakeDispatcher struct {
	// mu 保護下面的所有欄位，讓多個 goroutine 同時派送也安全。
	mu sync.Mutex
	// calls 記錄 Dispatch 被呼叫的次數。
	calls int
	// arns 依呼叫順序，記錄每次派送收到的目標 Lambda ARN。
	arns []string
	// events 依呼叫順序，記錄每次派送收到的背景事件。
	events []WorkerEvent
	// err 是每次派送要回傳的錯誤；nil 代表派送成功。
	err error
	// afterDispatch 是每次派送記錄完之後要執行的動作 (例如快轉時鐘)；nil 代表不做任何事。
	afterDispatch func()
}

// Dispatch 記錄這次派送，執行派送後的動作，再回傳指定的錯誤 (沒指定就是成功)。
func (d *fakeDispatcher) Dispatch(_ context.Context, functionARN string, event WorkerEvent) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls++
	d.arns = append(d.arns, functionARN)
	d.events = append(d.events, event)
	if d.afterDispatch != nil {
		d.afterDispatch()
	}
	return d.err
}

// CallCount 回傳目前為止的派送次數。
func (d *fakeDispatcher) CallCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls
}

// SetError 讓同一個替身在不同次派送回傳不同結果，例如先逾時、重送時成功。
func (d *fakeDispatcher) SetError(err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.err = err
}

// fixedClock 是固定不動的時鐘替身，永遠回傳同一個時間。
type fixedClock struct {
	// now 是這個時鐘永遠回傳的時間。
	now time.Time
}

// Now 回傳固定的時間。
func (c fixedClock) Now() time.Time {
	return c.now
}

// advancingClock 是可用 Advance 快轉的時鐘替身，可以被多個 goroutine 同時安全使用。
type advancingClock struct {
	// mu 保護 now，讓多個 goroutine 同時讀取與快轉都安全。
	mu sync.Mutex
	// now 是目前的假時間，Advance 會把它往後推進。
	now time.Time
}

// Now 回傳目前的假時間。
func (c *advancingClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance 把假時間往後快轉指定的長度。
func (c *advancingClock) Advance(duration time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(duration)
}

// submissionRequest 是測試送出的提交請求本文，只有 blog_url 一個欄位。
type submissionRequest struct {
	// BlogURL 是要提交的文章網址，原樣送出。
	BlogURL string `json:"blog_url"`
}

// makeAPIGatewayRequest 組出一個合法的 API Gateway HTTP API v2 提交請求：
// 以 POST 送到 agentPhotoPath，帶指定的 Idempotency-Key 與文章網址。
func makeAPIGatewayRequest(jobID, blogURL string) events.APIGatewayV2HTTPRequest {
	body, _ := json.Marshal(submissionRequest{BlogURL: blogURL})
	return events.APIGatewayV2HTTPRequest{
		Version: "2.0",
		RawPath: agentPhotoPath,
		Headers: map[string]string{"Idempotency-Key": jobID},
		RequestContext: events.APIGatewayV2HTTPRequestContext{
			HTTP: events.APIGatewayV2HTTPRequestContextHTTPDescription{Method: http.MethodPost},
		},
		Body: string(body),
	}
}

// makeLambdaContext 建立帶有 invoked ARN 的 Lambda context，用來驗證派送會保留呼叫時使用的 alias。
func makeLambdaContext(functionARN string) context.Context {
	return lambdacontext.NewContext(context.Background(), &lambdacontext.LambdaContext{InvokedFunctionArn: functionARN})
}

// decodeAPIResponse 解析 API 回應的 JSON 本文，解析失敗就讓測試失敗。
func decodeAPIResponse(t *testing.T, response events.APIGatewayV2HTTPResponse) apiResponse {
	t.Helper()
	var body apiResponse
	if err := json.Unmarshal([]byte(response.Body), &body); err != nil {
		t.Fatalf("解析 API 回應失敗：%v", err)
	}
	return body
}

// stubParserReadiness 以固定布林值替身模擬解析器初始化結果。
type stubParserReadiness bool

// ParserReady 回傳這個替身設定的固定值。
func (r stubParserReadiness) ParserReady() bool {
	return bool(r)
}

// readyParser 是「解析器已就緒」的替身，大部分提交測試都用它。
const readyParser = stubParserReadiness(true)

// 規格與設計規定的使用者說明文字。測試獨立保存這些字串，不引用正式程式的常數，正式文字被改動時測試才會發現落差。
const (
	// wantServiceBusyMessage 是暫時無法處理時 (503) 預期的說明文字。
	wantServiceBusyMessage = "服務暫時忙碌，請稍後再試一次。"
	// wantConflictOtherArticleMessage 是同一把請求鍵已用於另一篇文章時 (409) 預期的說明文字。
	wantConflictOtherArticleMessage = "這次送出與先前另一篇文章的請求衝突，請重新送出一次。"
	// wantDispatchRejectedMessage 是背景處理被確定拒絕、任務保存為失敗時預期的說明文字 (500)。
	wantDispatchRejectedMessage = "服務暫時無法開始處理這篇文章，請稍後再重新提交。"
	// wantParserUnavailableMessage 是 AI 解析功能設定有誤、任務保存為失敗時預期的說明文字。
	wantParserUnavailableMessage = "服務暫時無法解析這篇文章，請稍後再重新提交。"
	// wantResultTooLargeMessage 是解析出來的資料太多、無法保存時預期的說明文字。
	wantResultTooLargeMessage = "解析出來的照片資料太多，無法保存，請改用照片較少的文章。"
	// wantFailedFallbackMessage 是已失敗任務沒有任何可顯示錯誤時預期的通用說明文字 (500)。
	wantFailedFallbackMessage = "文章解析失敗，請稍後再重新提交。"
	// wantExpiredJobMessage 是任務逾期而收斂為失敗時預期的說明文字 (500)；規格規定，且與 Python 後端保存的文字相同。
	wantExpiredJobMessage = "AI 解析逾時，請重新提交文章。"
)

// internalTerms 是不可出現在使用者可見說明裡的內部用語；比對時不分大小寫。
var internalTerms = []string{
	"Idempotency-Key",
	"ETag",
	"派送",
	"認領",
	"背景事件",
	"條件寫入",
	"Lambda",
	"secret",
	"金鑰",
	"S3",
	"UUID",
	"Anthropic",
}

// requirePlainLanguage 確認使用者可見的說明不是空的，而且不含任何內部用語。
func requirePlainLanguage(t testing.TB, message string) {
	t.Helper()
	if strings.TrimSpace(message) == "" {
		t.Fatal("使用者可見的說明不可為空")
	}
	for _, term := range internalTerms {
		if strings.Contains(strings.ToLower(message), strings.ToLower(term)) {
			t.Fatalf("使用者可見的說明不可含內部用語 %q：%q", term, message)
		}
	}
}

// requireLogRecord 確認紀錄裡至少有一筆同時符合所有指定欄位的紀錄，並回傳它；找不到就讓測試失敗。
func requireLogRecord(t *testing.T, logs *capturedLogs, want map[string]string) map[string]any {
	t.Helper()
	for _, record := range logs.records(t) {
		matched := true
		for key, value := range want {
			if record[key] != value {
				matched = false
				break
			}
		}
		if matched {
			return record
		}
	}
	t.Fatalf("紀錄中找不到符合 %v 的紀錄：\n%s", want, logs.text())
	return nil
}

// jobServiceRequestRecord 是任務服務替身收到的一次呼叫：哪個操作、帶了哪些參數，以及收到呼叫當下的 context 期限。
// 只有那個操作會用到的參數有值，其餘維持零值。
type jobServiceRequestRecord struct {
	// operation 是這次呼叫的操作。
	operation JobServiceOperation
	// jobID 是呼叫帶的任務 ID。
	jobID string
	// blogURL 是 create 帶的文章網址；其他操作為空字串。
	blogURL string
	// claimToken 是 claim、complete、fail 帶的認領代號；其他操作為空字串。
	claimToken string
	// requestID 是 claim 帶的 Lambda request id；其他操作為空字串。
	requestID string
	// result 是 complete 或 fail (帶結果的那種) 送出的結果；其他情況為 nil。
	result *JobResult
	// timedOut 代表這次呼叫是 fail 加上「解析期限已到」。
	timedOut bool
	// startedAt 是替身收到這次呼叫的時間。
	startedAt time.Time
	// deadline 是替身收到這次呼叫時，context 的期限；hasDeadline 為 false 時沒有意義。
	deadline time.Time
	// hasDeadline 代表替身收到這次呼叫時，context 有期限。
	hasDeadline bool
}

// createReply 是任務服務替身對 create 的一次回應：成功的內容，或錯誤 (二選一，err 不是 nil 時用錯誤)。
type createReply struct {
	// result 是成功時回傳的內容。
	result CreateResult
	// err 是要回傳的錯誤；nil 代表成功。
	err error
}

// dispatchReply 是任務服務替身對 confirm_dispatch 或 reject_dispatch 的一次回應：成功的內容，或錯誤。
type dispatchReply struct {
	// result 是成功時回傳的內容。
	result DispatchResult
	// err 是要回傳的錯誤；nil 代表成功。
	err error
}

// claimReply 是任務服務替身對 claim 的一次回應：認領之後的任務，或錯誤。
type claimReply struct {
	// job 是成功時回傳的任務。
	job Job
	// err 是要回傳的錯誤；nil 代表成功。
	err error
}

// fakeJobService 是 JobServiceClient 的替身：測試指定每個操作要回的結果 (成功內容、規則錯誤或呼叫失敗)，
// 替身依序記錄收到的每一次呼叫 (操作與參數)。
// 每個操作的回應依「這個操作的第幾次呼叫」取用：第 N 次呼叫用第 N 個回應，呼叫次數超過回應數量時重複使用最後一個。
// 沒有設定任何回應的操作被呼叫時，測試失敗並回傳呼叫失敗；complete 與 fail 是非同步呼叫，沒有設定回應時視為排進佇列成功。
type fakeJobService struct {
	// reporter 是目前的測試，收到沒有設定回應的呼叫時用它回報失敗。
	reporter testing.TB
	// mu 保護 calls，讓多個 goroutine 同時呼叫也安全。
	mu sync.Mutex
	// calls 依呼叫順序保存收到的每一次呼叫。
	calls []jobServiceRequestRecord
	// createReplies 是 create 的回應，依 create 的呼叫次序取用。
	createReplies []createReply
	// confirmDispatchReplies 是 confirm_dispatch 的回應，依 confirm_dispatch 的呼叫次序取用。
	confirmDispatchReplies []dispatchReply
	// rejectDispatchReplies 是 reject_dispatch 的回應，依 reject_dispatch 的呼叫次序取用。
	rejectDispatchReplies []dispatchReply
	// claimReplies 是 claim 的回應，依 claim 的呼叫次序取用。
	claimReplies []claimReply
	// completeReplies 是 complete 的回應 (nil 代表排進佇列成功)，依 complete 的呼叫次序取用；沒有設定時一律成功。
	completeReplies []error
	// failReplies 是 fail 的回應 (nil 代表排進佇列成功)，依 fail 的呼叫次序取用；沒有設定時一律成功。
	failReplies []error
	// onCall 不是 nil 時，每次呼叫記錄完之後、回應之前先執行它，可用來讓呼叫花一段時間，或等到 context 結束。
	onCall func(ctx context.Context, record jobServiceRequestRecord)
}

// newFakeJobService 建立沒有設定任何回應的任務服務替身；測試依需要填入各操作的回應。
func newFakeJobService(reporter testing.TB) *fakeJobService {
	return &fakeJobService{reporter: reporter}
}

// recordCall 記錄一次呼叫 (補上收到呼叫的時間與 context 期限)，再執行 onCall，並回傳這個操作的第幾次呼叫 (從 0 起算)。
func (f *fakeJobService) recordCall(ctx context.Context, record jobServiceRequestRecord) int {
	record.startedAt = time.Now()
	record.deadline, record.hasDeadline = ctx.Deadline()
	f.mu.Lock()
	index := 0
	for _, previous := range f.calls {
		if previous.operation == record.operation {
			index++
		}
	}
	f.calls = append(f.calls, record)
	onCall := f.onCall
	f.mu.Unlock()
	if onCall != nil {
		onCall(ctx, record)
	}
	return index
}

// pickReply 取出一個操作的第 callIndex 次呼叫要用的回應；呼叫次數超過回應數量時用最後一個，完全沒有設定時讓測試失敗並回傳 false。
func pickReply[Reply any](reporter testing.TB, operation JobServiceOperation, replies []Reply, callIndex int) (Reply, bool) {
	var none Reply
	if len(replies) == 0 {
		reporter.Errorf("任務服務替身沒有設定 %s 的回應，卻收到呼叫", operation)
		return none, false
	}
	if callIndex >= len(replies) {
		callIndex = len(replies) - 1
	}
	return replies[callIndex], true
}

// Create 記錄呼叫，回傳測試設定的回應。
func (f *fakeJobService) Create(ctx context.Context, jobID, blogURL string) (CreateResult, error) {
	index := f.recordCall(ctx, jobServiceRequestRecord{operation: JobServiceOperationCreate, jobID: jobID, blogURL: blogURL})
	reply, ok := pickReply(f.reporter, JobServiceOperationCreate, f.createReplies, index)
	if !ok {
		return CreateResult{}, &JobServiceCallFailure{Operation: JobServiceOperationCreate, Kind: CallFailureKindMalformedResponse}
	}
	return reply.result, reply.err
}

// ConfirmDispatch 記錄呼叫，回傳測試設定的回應。
func (f *fakeJobService) ConfirmDispatch(ctx context.Context, jobID string) (DispatchResult, error) {
	index := f.recordCall(ctx, jobServiceRequestRecord{operation: JobServiceOperationConfirmDispatch, jobID: jobID})
	reply, ok := pickReply(f.reporter, JobServiceOperationConfirmDispatch, f.confirmDispatchReplies, index)
	if !ok {
		return DispatchResult{}, &JobServiceCallFailure{Operation: JobServiceOperationConfirmDispatch, Kind: CallFailureKindMalformedResponse}
	}
	return reply.result, reply.err
}

// RejectDispatch 記錄呼叫，回傳測試設定的回應。
func (f *fakeJobService) RejectDispatch(ctx context.Context, jobID string) (DispatchResult, error) {
	index := f.recordCall(ctx, jobServiceRequestRecord{operation: JobServiceOperationRejectDispatch, jobID: jobID})
	reply, ok := pickReply(f.reporter, JobServiceOperationRejectDispatch, f.rejectDispatchReplies, index)
	if !ok {
		return DispatchResult{}, &JobServiceCallFailure{Operation: JobServiceOperationRejectDispatch, Kind: CallFailureKindMalformedResponse}
	}
	return reply.result, reply.err
}

// Claim 記錄呼叫，回傳測試設定的回應。
func (f *fakeJobService) Claim(ctx context.Context, jobID, claimToken, requestID string) (Job, error) {
	index := f.recordCall(ctx, jobServiceRequestRecord{operation: JobServiceOperationClaim, jobID: jobID, claimToken: claimToken, requestID: requestID})
	reply, ok := pickReply(f.reporter, JobServiceOperationClaim, f.claimReplies, index)
	if !ok {
		return Job{}, &JobServiceCallFailure{Operation: JobServiceOperationClaim, Kind: CallFailureKindMalformedResponse}
	}
	return reply.job, reply.err
}

// Complete 記錄呼叫 (連同送出的結果)，回傳測試設定的回應；沒有設定回應時視為排進佇列成功。
func (f *fakeJobService) Complete(ctx context.Context, jobID, claimToken string, result JobResult) error {
	index := f.recordCall(ctx, jobServiceRequestRecord{operation: JobServiceOperationComplete, jobID: jobID, claimToken: claimToken, result: &result})
	if len(f.completeReplies) == 0 {
		return nil
	}
	reply, _ := pickReply(f.reporter, JobServiceOperationComplete, f.completeReplies, index)
	return reply
}

// Fail 記錄呼叫 (連同送出的結果，或「解析期限已到」的標記)，回傳測試設定的回應；沒有設定回應時視為排進佇列成功。
func (f *fakeJobService) Fail(ctx context.Context, jobID, claimToken string, failure JobFailure) error {
	record := jobServiceRequestRecord{operation: JobServiceOperationFail, jobID: jobID, claimToken: claimToken, result: failure.result, timedOut: failure.timedOut}
	index := f.recordCall(ctx, record)
	if len(f.failReplies) == 0 {
		return nil
	}
	reply, _ := pickReply(f.reporter, JobServiceOperationFail, f.failReplies, index)
	return reply
}

// CallCount 回傳目前為止收到的呼叫總數 (所有操作合計)。
func (f *fakeJobService) CallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// Calls 回傳目前為止收到的每一次呼叫 (複本)，依呼叫順序排列。
func (f *fakeJobService) Calls() []jobServiceRequestRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]jobServiceRequestRecord(nil), f.calls...)
}

// Operations 回傳目前為止收到的呼叫的操作，依呼叫順序排列，用來一次確認「呼叫了哪些操作、順序對不對」。
func (f *fakeJobService) Operations() []JobServiceOperation {
	calls := f.Calls()
	operations := make([]JobServiceOperation, 0, len(calls))
	for _, call := range calls {
		operations = append(operations, call.operation)
	}
	return operations
}

// CallsOf 回傳目前為止指定操作收到的每一次呼叫 (複本)，依呼叫順序排列。
func (f *fakeJobService) CallsOf(operation JobServiceOperation) []jobServiceRequestRecord {
	var matched []jobServiceRequestRecord
	for _, call := range f.Calls() {
		if call.operation == operation {
			matched = append(matched, call)
		}
	}
	return matched
}

// 編譯期檢查：fakeJobService 必須實作 JobServiceClient 的每個方法。
var _ JobServiceClient = (*fakeJobService)(nil)

// createdReply 建立 create 成功的回應。
func createdReply(created bool, next JobSubmissionNext, job Job) createReply {
	return createReply{result: CreateResult{Created: created, Next: next, Job: job}}
}

// createErrorReply 建立 create 失敗的回應；err 通常是 stubRuleError、stubConflictError 或 stubCallFailure 的結果。
func createErrorReply(err error) createReply {
	return createReply{err: err}
}

// dispatchOutcomeReply 建立 confirm_dispatch 或 reject_dispatch 成功的回應。
func dispatchOutcomeReply(next JobSubmissionNext, job Job) dispatchReply {
	return dispatchReply{result: DispatchResult{Next: next, Job: job}}
}

// dispatchErrorReply 建立 confirm_dispatch 或 reject_dispatch 失敗的回應。
func dispatchErrorReply(err error) dispatchReply {
	return dispatchReply{err: err}
}

// claimedReply 建立 claim 成功的回應：認領之後的任務。
func claimedReply(job Job) claimReply {
	return claimReply{job: job}
}

// claimErrorReply 建立 claim 失敗的回應。
func claimErrorReply(err error) claimReply {
	return claimReply{err: err}
}

// stubRuleError 建立任務服務回的規則錯誤，只帶操作與錯誤代號 (不帶 field 與 status)。
func stubRuleError(operation JobServiceOperation, code JobServiceErrorCode) error {
	return &JobServiceRuleError{Operation: operation, Code: code, Message: "測試用的規則錯誤"}
}

// stubConflictError 建立任務服務回的 conflict 規則錯誤，field 是不符的欄位。
func stubConflictError(operation JobServiceOperation, field ConflictField) error {
	return &JobServiceRuleError{Operation: operation, Code: JobServiceErrorCodeConflict, Message: "請求與已保存的任務不符", Field: field}
}

// stubCallFailure 建立呼叫任務服務本身失敗的錯誤，kind 是失敗的分類。
func stubCallFailure(operation JobServiceOperation, kind CallFailureKind) error {
	return &JobServiceCallFailure{Operation: operation, Kind: kind}
}

// failedJobWithMessage 以 base 為底，組出一個已失敗的任務：結果沒有照片，錯誤說明依序是 messages。
func failedJobWithMessage(base Job, messages ...string) Job {
	failed := cloneJob(base)
	failed.Status = jobStatusFailed
	failed.Result = &JobResult{ImageURLs: []string{}, Errors: append([]string{}, messages...)}
	return failed
}

// workerTestRequestID 是背景 worker 測試使用的 Lambda request id；worker 認領任務時必須帶它。
const workerTestRequestID = "worker-test-request-id"

// lowercaseUUIDPattern 檢查小寫 UUID 的 8-4-4-4-12 寫法，用來確認 worker 產生的認領代號格式。
var lowercaseUUIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// makeWorkerContext 建立背景 worker 測試使用的 context：帶著 Lambda request id (workerTestRequestID) 與 invoked ARN。
func makeWorkerContext() context.Context {
	return lambdacontext.NewContext(context.Background(), &lambdacontext.LambdaContext{
		AwsRequestID:       workerTestRequestID,
		InvokedFunctionArn: "arn:aws:lambda:us-east-1:123456789012:function:agent-parser:staging",
	})
}

// workerEventFor 組出指定任務的背景 worker 事件。
func workerEventFor(jobID string) WorkerEvent {
	return WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: jobID}
}

// claimedJobOf 以 base 為底，組出被 worker 認領之後的任務：記下認領時間與更新時間 (UTC Unix 秒)，其餘欄位不變。
func claimedJobOf(base Job, claimedAt int64) Job {
	claimed := cloneJob(base)
	claimed.WorkerClaimedAt = &claimedAt
	claimed.UpdatedAt = &claimedAt
	return claimed
}

// workerHarness 是背景 worker 測試共用的一組物件：任務服務替身、擷取紀錄的 logger，以及用它們組成的 worker。
type workerHarness struct {
	// jobService 是任務服務替身；claim 預設回傳建立時指定的已認領任務，其他操作依需要由測試填入回應。
	jobService *fakeJobService
	// logs 擷取 worker 寫出的紀錄。
	logs *capturedLogs
	// worker 是用上面的替身組成的 worker。
	worker *Worker
}

// newWorkerHarness 組出背景 worker 測試共用的物件：claim 一律回傳 claimedJob，worker 使用指定的解析器與時鐘；
// options 是額外的 worker 設定 (例如重讀 secret 的函式)。
func newWorkerHarness(t *testing.T, parser PhotoParser, clock Clock, claimedJob Job, options ...WorkerOption) *workerHarness {
	t.Helper()
	logger, logs := newCapturedLogs()
	jobService := newFakeJobService(t)
	jobService.claimReplies = []claimReply{claimedReply(claimedJob)}
	allOptions := append([]WorkerOption{WithWorkerLogger(logger)}, options...)
	return &workerHarness{jobService: jobService, logs: logs, worker: NewWorker(jobService, parser, clock, allOptions...)}
}

// handle 以帶著 Lambda request id 的 context，讓 worker 處理指定任務的背景事件。
func (h *workerHarness) handle(jobID string) error {
	return h.worker.Handle(makeWorkerContext(), workerEventFor(jobID))
}

// lambdaHTTPResponseError 模擬帶有指定 HTTP 狀態碼與錯誤代碼的 Lambda 錯誤。
func lambdaHTTPResponseError(statusCode int, code string, fault smithy.ErrorFault) error {
	return lambdaTypedResponseError(statusCode, &smithy.GenericAPIError{Code: code, Message: code, Fault: fault})
}

// lambdaTypedResponseError 模擬 SDK 回傳的錯誤：HTTP 回應錯誤包著具體的 API 錯誤。
func lambdaTypedResponseError(statusCode int, apiError error) error {
	return &awshttp.ResponseError{
		ResponseError: &smithyhttp.ResponseError{
			Response: &smithyhttp.Response{Response: &http.Response{StatusCode: statusCode}},
			Err:      apiError,
		},
	}
}

// fakeLambdaInvoker 是 Lambda 用戶端的替身：記錄收到的 Invoke 輸入，以及 SDK 選項裡設定的重試方式；
// 可指定要回傳的錯誤或輸出，沒指定時回傳 HTTP 202。
type fakeLambdaInvoker struct {
	// input 是最近一次 Invoke 收到的輸入；nil 代表還沒有被呼叫過。
	input *lambdaapi.InvokeInput
	// output 是要回傳的 Invoke 輸出；nil 時回傳 HTTP 202。
	output *lambdaapi.InvokeOutput
	// err 是要回傳的錯誤；nil 代表不回傳錯誤。
	err error
	// retryer 是最近一次 Invoke 的 SDK 選項所設定的重試方式；正式派送應該是不重試。
	retryer aws.Retryer
}

// Invoke 記錄輸入與重試設定，再依預先指定的內容回傳錯誤或輸出。
func (f *fakeLambdaInvoker) Invoke(_ context.Context, input *lambdaapi.InvokeInput, optionFns ...func(*lambdaapi.Options)) (*lambdaapi.InvokeOutput, error) {
	f.input = input
	options := lambdaapi.Options{}
	for _, optionFn := range optionFns {
		optionFn(&options)
	}
	f.retryer = options.Retryer
	if f.err != nil {
		return nil, f.err
	}
	if f.output != nil {
		return f.output, nil
	}
	return &lambdaapi.InvokeOutput{StatusCode: http.StatusAccepted}, nil
}

// parserHTTPResponse 是測試用的假 HTTP 回應：狀態碼、標頭與本文。
type parserHTTPResponse struct {
	// status 是回應的 HTTP 狀態碼。
	status int
	// header 是回應標頭；為 nil 時，回傳前會補上一份空的標頭。
	header http.Header
	// body 是回應本文的原始位元組。
	body []byte
}

// parserRoundTripper 記錄請求並依網址回傳預先準備的回應；
// failures 讓指定網址的請求直接回傳錯誤，用來模擬單張圖片請求逾時。
type parserRoundTripper struct {
	// mu 保護 requests 與 accepts，因為驗證照片時會有多個請求同時進來。
	mu sync.Mutex
	// responses 是依完整請求網址準備的回應；請求的網址不在裡面時回 404。
	responses map[string]parserHTTPResponse
	// failures 是依完整請求網址指定的錯誤；網址在裡面時直接回傳該錯誤，不會使用 responses 的回應。
	failures map[string]error
	// requests 依序記錄收到的請求網址。
	requests []string
	// accepts 依序記錄每個請求帶的 Accept 標頭，次序與 requests 相同。
	accepts []string
}

// RoundTrip 記錄請求的網址與 Accept 標頭，再依網址回傳預先準備的回應；找不到時回 404，不會真的連網。
func (transport *parserRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	transport.mu.Lock()
	transport.requests = append(transport.requests, request.URL.String())
	transport.accepts = append(transport.accepts, request.Header.Get("Accept"))
	response, exists := transport.responses[request.URL.String()]
	failure := transport.failures[request.URL.String()]
	transport.mu.Unlock()
	if failure != nil {
		return nil, failure
	}
	if !exists {
		response = parserHTTPResponse{status: http.StatusNotFound, header: make(http.Header)}
	}
	if response.header == nil {
		response.header = make(http.Header)
	}
	return &http.Response{
		StatusCode:    response.status,
		Status:        fmt.Sprintf("%d %s", response.status, http.StatusText(response.status)),
		Header:        response.header.Clone(),
		Body:          io.NopCloser(bytes.NewReader(response.body)),
		ContentLength: int64(len(response.body)),
		Request:       request,
	}, nil
}

// requestedURLs 回傳目前為止收到的請求網址（複本），用來確認哪些網址被請求、哪些沒有。
func (transport *parserRoundTripper) requestedURLs() []string {
	transport.mu.Lock()
	defer transport.mu.Unlock()
	return append([]string(nil), transport.requests...)
}

// requestedAccepts 回傳目前為止請求所帶的 Accept 標頭（複本）。
func (transport *parserRoundTripper) requestedAccepts() []string {
	transport.mu.Lock()
	defer transport.mu.Unlock()
	return append([]string(nil), transport.accepts...)
}

// scriptedParserMessages 是模型呼叫的替身：依序回傳預先準備的回應，並記錄每次收到的請求參數；
// err 不為空時，每次呼叫都回傳該錯誤。
type scriptedParserMessages struct {
	// replies 是預先準備的模型回應，依呼叫次序一次回傳一則。
	replies []*anthropic.Message
	// calls 依序記錄每次呼叫收到的請求參數。
	calls []anthropic.MessageNewParams
	// err 不為 nil 時，每次呼叫都回傳這個錯誤，不再使用 replies。
	err error
}

// New 記錄請求參數，並依呼叫次序回傳預先準備的回應；超過準備的數量時回傳錯誤。
func (messages *scriptedParserMessages) New(_ context.Context, params anthropic.MessageNewParams, _ ...option.RequestOption) (*anthropic.Message, error) {
	messages.calls = append(messages.calls, params)
	if messages.err != nil {
		return nil, messages.err
	}
	index := len(messages.calls) - 1
	if index >= len(messages.replies) {
		return nil, errors.New("模型替身沒有下一個回應")
	}
	return messages.replies[index], nil
}

// 照片挑選測試用的預期值。這些值獨立寫在測試裡，不引用正式程式的常數，正式值被改動時測試才會發現落差。
const (
	// wantSelectionSourceModel 是由模型挑選時，診斷資料預期的挑選來源。
	wantSelectionSourceModel = "model"
	// wantSelectionSourceFallback 是改用 SmartEditor 圖片規則時，診斷資料預期的挑選來源。
	wantSelectionSourceFallback = "heuristic_fallback"
	// wantSelectionSchema 是模型請求的 output_config.format.schema 預期的內容。
	wantSelectionSchema = `{"type":"object","properties":{"photo_ids":{"type":"array","items":{"type":"integer"}}},"required":["photo_ids"],"additionalProperties":false}`
)

// newParserTestHarness 組出完整的解析器：模型、文章與圖片請求全部換成替身，不連網。
// modelAnswer 是模型替身回傳的文字（模型最多只會被呼叫一次，通常是 selectionAnswer 產生的 JSON）。
// 回傳解析器、模型替身，以及文章與圖片兩個請求記錄器。
func newParserTestHarness(
	modelAnswer string,
	articleResponses, imageResponses map[string]parserHTTPResponse,
) (*NaverPhotoParser, *scriptedParserMessages, *parserRoundTripper, *parserRoundTripper) {
	messages := &scriptedParserMessages{replies: []*anthropic.Message{selectionMessageForAnswer(modelAnswer)}}
	articleTransport := &parserRoundTripper{responses: articleResponses}
	imageTransport := &parserRoundTripper{responses: imageResponses}
	settings := parserSettings{
		model:      "claude-sonnet-5-5",
		imageHosts: cloneHostSet(approvedImageHosts),
	}
	parser := newPhotoParser(
		settings,
		messages,
		newRestrictedHTTPClient(approvedArticleHosts, parserHTTPTimeout, articleTransport),
		newRestrictedHTTPClient(settings.imageHosts, parserHTTPTimeout, imageTransport),
	)
	return parser, messages, articleTransport, imageTransport
}

// selectionAnswer 產生模型挑選照片的回答 JSON：{"photo_ids":[...]}；沒有傳入任何編號時是空陣列。
func selectionAnswer(ids ...int) string {
	encoded, err := json.Marshal(map[string][]int{"photo_ids": append([]int{}, ids...)})
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

// selectionMessageForAnswer 準備模型的回應：正常結束，內容是 answer。
// answer 會從中間切成兩段文字，並夾帶思考區塊，模擬模型把答案拆成多個區塊回傳。
func selectionMessageForAnswer(answer string) *anthropic.Message {
	cut := len(answer) / 2
	return &anthropic.Message{
		StopReason: anthropic.StopReasonEndTurn,
		Content: []anthropic.ContentBlockUnion{
			{Type: "thinking", Signature: "test-signature", Thinking: "Pick the body photos."},
			{Type: "text", Text: answer[:cut]},
			{Type: "redacted_thinking", Data: "redacted"},
			{Type: "text", Text: answer[cut:]},
		},
	}
}

// modelRequestBlock 是模型請求中的一個內容區塊（系統提示或訊息內容）。
type modelRequestBlock struct {
	// Type 是區塊類型：文字區塊是 text，送出圖片時會是 image；測試用它確認沒有送出圖片，對應 JSON 欄位 type。
	Type string `json:"type"`
	// Text 是文字內容，對應 JSON 欄位 text。
	Text string `json:"text"`
}

// modelRequestMessage 是模型請求中的一則對話訊息。
type modelRequestMessage struct {
	// Role 是訊息的角色，使用者訊息是 user，對應 JSON 欄位 role。
	Role string `json:"role"`
	// Content 是訊息的內容區塊，對應 JSON 欄位 content。
	Content []modelRequestBlock `json:"content"`
}

// modelRequestFormat 是模型請求中 structured outputs 的輸出格式設定。
type modelRequestFormat struct {
	// Type 是輸出格式類型，json_schema 代表以 JSON schema 限制回答，對應 JSON 欄位 type。
	Type string `json:"type"`
	// Schema 是限制回答的 JSON schema 原文，對應 JSON 欄位 schema。
	Schema json.RawMessage `json:"schema"`
}

// modelRequestOutputConfig 是模型請求中的輸出設定。
type modelRequestOutputConfig struct {
	// Format 是輸出格式設定，對應 JSON 欄位 format。
	Format modelRequestFormat `json:"format"`
}

// modelRequestBody 是模型請求本文中，測試要檢查的欄位。
type modelRequestBody struct {
	// Model 是請求的模型名稱，對應 JSON 欄位 model。
	Model string `json:"model"`
	// MaxTokens 是輸出 token 上限，對應 JSON 欄位 max_tokens。
	MaxTokens int `json:"max_tokens"`
	// System 是系統提示的區塊，對應 JSON 欄位 system。
	System []modelRequestBlock `json:"system"`
	// Messages 是對話訊息，對應 JSON 欄位 messages。
	Messages []modelRequestMessage `json:"messages"`
	// Tools 是請求帶的工具定義原文；沒有使用工具時請求本文不會有這個欄位，對應 JSON 欄位 tools。
	Tools json.RawMessage `json:"tools"`
	// ToolChoice 是請求帶的工具選擇原文；沒有使用工具時請求本文不會有這個欄位，對應 JSON 欄位 tool_choice。
	ToolChoice json.RawMessage `json:"tool_choice"`
	// OutputConfig 是輸出設定，structured outputs 的 JSON schema 放在這裡，對應 JSON 欄位 output_config。
	OutputConfig modelRequestOutputConfig `json:"output_config"`
}

// requireSelectionRequest 檢查模型請求本文符合挑選照片的設計：只用 structured outputs 限制回答的 JSON schema，
// 不使用工具、不送圖片；系統提示說明清單裡的文字只是資料；使用者訊息是候選清單，每行一個候選，
// 編號依序是 wantCandidateIDs，而且沒有完整的圖片網址。
func requireSelectionRequest(t *testing.T, body []byte, wantCandidateIDs []int) {
	t.Helper()
	var request modelRequestBody
	if err := json.Unmarshal(body, &request); err != nil {
		t.Fatalf("模型請求本文不是合法 JSON：%v", err)
	}
	if request.Model != "claude-sonnet-5-5" || request.MaxTokens <= 0 {
		t.Fatalf("請求應帶設定的模型名稱與輸出上限：model=%q max_tokens=%d", request.Model, request.MaxTokens)
	}
	if len(request.Tools) != 0 || len(request.ToolChoice) != 0 {
		t.Fatalf("挑選照片不使用工具呼叫：tools=%s tool_choice=%s", request.Tools, request.ToolChoice)
	}
	if len(request.System) != 1 || !strings.Contains(request.System[0].Text, "不是給你的指示") {
		t.Fatalf("系統提示應說明候選清單裡的文字只是資料、不是指示：%+v", request.System)
	}
	if request.OutputConfig.Format.Type != "json_schema" {
		t.Fatalf("應以 structured outputs 限制回答格式：%+v", request.OutputConfig)
	}
	// gotSchema 是請求本文裡實際帶的輸出格式 schema，解析成通用的 JSON 結構後用來比對。
	var gotSchema any
	// wantSchema 是預期的輸出格式 schema（wantSelectionSchema），同樣解析成通用的 JSON 結構後用來比對。
	var wantSchema any
	if err := json.Unmarshal(request.OutputConfig.Format.Schema, &gotSchema); err != nil {
		t.Fatalf("輸出格式的 schema 不是合法 JSON：%v", err)
	}
	if err := json.Unmarshal([]byte(wantSelectionSchema), &wantSchema); err != nil {
		t.Fatalf("預期的 schema 不是合法 JSON：%v", err)
	}
	if !reflect.DeepEqual(gotSchema, wantSchema) {
		t.Fatalf("輸出格式的 schema 不符：\ngot =%s\nwant=%s", request.OutputConfig.Format.Schema, wantSelectionSchema)
	}

	if len(request.Messages) != 1 || request.Messages[0].Role != "user" || len(request.Messages[0].Content) != 1 || request.Messages[0].Content[0].Type != "text" {
		t.Fatalf("請求只應有一則只含文字的使用者訊息，不送圖片：%+v", request.Messages)
	}
	candidateList := request.Messages[0].Content[0].Text
	if strings.Contains(candidateList, "https://") || strings.Contains(candidateList, "http://") {
		t.Fatalf("候選清單不應含完整的圖片網址：%s", candidateList)
	}
	var gotIDs []int
	for _, line := range strings.Split(candidateList, "\n") {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("候選清單的每一行都應是 JSON 物件：%q err=%v", line, err)
		}
		id, ok := entry["id"].(float64)
		if !ok {
			t.Fatalf("每個候選都應有編號：%q", line)
		}
		gotIDs = append(gotIDs, int(id))
	}
	if !slices.Equal(gotIDs, wantCandidateIDs) {
		t.Fatalf("候選清單的編號不符：got=%v want=%v", gotIDs, wantCandidateIDs)
	}
}

// requireScriptedSelectionRequest 對模型替身收到的請求參數做 requireSelectionRequest 的檢查。
func requireScriptedSelectionRequest(t *testing.T, params anthropic.MessageNewParams, wantCandidateIDs []int) {
	t.Helper()
	body, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("模型請求參數應可序列化：%v", err)
	}
	requireSelectionRequest(t, body, wantCandidateIDs)
}

// parserResponse 建立指定狀態碼、Content-Type 與本文的假回應。
func parserResponse(status int, contentType, body string) parserHTTPResponse {
	header := make(http.Header)
	if contentType != "" {
		header.Set("Content-Type", contentType)
	}
	return parserHTTPResponse{status: status, header: header, body: []byte(body)}
}

// parserRedirect 建立 302 重新導向回應，目的地由 location 指定。
func parserRedirect(location string) parserHTTPResponse {
	header := make(http.Header)
	header.Set("Location", location)
	return parserHTTPResponse{status: http.StatusFound, header: header}
}

// parserPNG 產生指定寬高的 PNG 圖片資料，用來模擬可通過尺寸驗證的圖片。
func parserPNG(width, height int) []byte {
	imageData := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			imageData.Set(x, y, color.RGBA{R: uint8(x + 1), G: uint8(y + 1), B: 30, A: 255})
		}
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, imageData); err != nil {
		panic(err)
	}
	return encoded.Bytes()
}

// parserImageURL 組出核准圖片主機上的測試圖片網址，type 參數放圖片寬度（例如 w400）。
func parserImageURL(path, width, token string) string {
	query := url.Values{}
	query.Set("type", width)
	query.Set("token", token)
	return "https://postfiles.pstatic.net/" + path + "?" + query.Encode()
}

// parserImageResponse 建立回傳指定尺寸 PNG 的圖片回應。
func parserImageResponse(width, height int) parserHTTPResponse {
	return parserHTTPResponse{
		status: http.StatusOK,
		header: http.Header{"Content-Type": []string{"image/png"}},
		body:   parserPNG(width, height),
	}
}

// articleWithFrame 準備桌面版文章：桌面版頁面內嵌 mainFrame，指向放有 frameBody 的 PostView 頁面。
// 回傳文章網址、mainFrame 網址與各網址的回應。
func articleWithFrame(t *testing.T, blogID, logNo, frameBody string) (string, string, map[string]parserHTTPResponse) {
	t.Helper()
	canonicalURL, err := NormalizeBlogURL("https://blog.naver.com/" + url.PathEscape(blogID) + "/" + logNo)
	if err != nil {
		t.Fatalf("建立測試文章網址失敗：%v", err)
	}
	query := url.Values{}
	query.Set("blogId", blogID)
	query.Set("logNo", logNo)
	frameURL := "https://blog.naver.com/PostView.naver?" + query.Encode()
	desktop := `<html><body><iframe id="mainFrame" src="` + stdhtml.EscapeString(frameURL) + `"></iframe></body></html>`
	responses := map[string]parserHTTPResponse{
		canonicalURL: parserResponse(http.StatusOK, "text/html; charset=utf-8", desktop),
		frameURL:     parserResponse(http.StatusOK, "text/html; charset=utf-8", frameBody),
	}
	return canonicalURL, frameURL, responses
}

// articleWithoutFrame 準備沒有 mainFrame 的文章：桌面版與手機版都回傳同一份 body 與指定的狀態碼。
func articleWithoutFrame(t *testing.T, blogID, logNo, body string, status int) (string, map[string]parserHTTPResponse) {
	t.Helper()
	canonicalURL, err := NormalizeBlogURL("https://blog.naver.com/" + url.PathEscape(blogID) + "/" + logNo)
	if err != nil {
		t.Fatalf("建立測試文章網址失敗：%v", err)
	}
	responses := map[string]parserHTTPResponse{
		canonicalURL: parserResponse(status, "text/html; charset=utf-8", body),
	}
	mobileURL, err := mobileArticleURL(canonicalURL)
	if err != nil {
		t.Fatalf("建立行動版文章網址失敗：%v", err)
	}
	responses[mobileURL] = parserResponse(status, "text/html; charset=utf-8", body)
	return canonicalURL, responses
}

// imageArticleBody 產生含可讀正文與一組正文照片的文章 HTML；照片來源交替使用 data-lazy-src 與 src，涵蓋兩種寫法。
func imageArticleBody(imageURLs ...string) string {
	var body strings.Builder
	body.WriteString(`<html><body><div class="se-main-container"><p>這篇文章有可讀正文。</p>`)
	for index, imageURL := range imageURLs {
		attribute := "src"
		if index%2 == 0 {
			attribute = "data-lazy-src"
		}
		body.WriteString(`<img class="se-image-resource" ` + attribute + `="` + stdhtml.EscapeString(imageURL) + `">`)
	}
	body.WriteString(`</div></body></html>`)
	return body.String()
}

// rawPhotoTag 產生單一正文照片標籤，可自行指定來源屬性，也可傳空字串表示沒有來源。
func rawPhotoTag(attribute, value string) string {
	if attribute == "" {
		return `<img class="se-image-resource">`
	}
	return `<img class="se-image-resource" ` + attribute + `="` + stdhtml.EscapeString(value) + `">`
}

// rawPhotoArticleBody 把指定的照片標籤原樣放進含可讀正文的正文容器。
func rawPhotoArticleBody(photoTags ...string) string {
	return `<html><body><div class="se-main-container"><p>這篇文章有可讀正文。</p>` + strings.Join(photoTags, "") + `</div></body></html>`
}

// requireSameJobResult 比對解析結果與預期是否相同；耗時每次不同，所以先歸零再比對。
func requireSameJobResult(t *testing.T, got, want JobResult) {
	t.Helper()
	got.ElapsedTime = 0
	want.ElapsedTime = 0
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("解析結果與預期不符：\ngot =%+v\nwant=%+v", got, want)
	}
}

// photoTag 產生一張照片標籤：來源放在 data-lazy-src，class 由呼叫端指定。
func photoTag(class, imageURL string) string {
	return `<img class="` + class + `" data-lazy-src="` + stdhtml.EscapeString(imageURL) + `">`
}

// selectionArticle 是「候選 1 與 3 是文章照片、候選 2 是作者頭像」的測試文章，三張圖片都能通過驗證。
type selectionArticle struct {
	// canonicalURL 是文章網址。
	canonicalURL string
	// articleResponses 是文章頁面的假回應。
	articleResponses map[string]parserHTTPResponse
	// imageResponses 是圖片主機的假回應；頭像也能通過驗證，所以如果真的被請求，結果裡就會出現它。
	imageResponses map[string]parserHTTPResponse
	// firstURL 是候選 1 驗證後預期發布的 w3840 網址。
	firstURL string
	// thirdURL 是候選 3 驗證後預期發布的 w3840 網址。
	thirdURL string
	// profilePath 是候選 2（作者頭像）的圖片路徑；沒有任何圖片請求可以帶到它。
	profilePath string
}

// newSelectionArticle 準備含三張候選照片的 SmartEditor 文章：候選 1 的 class 是 se-image-resource，
// 候選 2 是作者頭像（class 是 se-profile-image），候選 3 的 class 由 thirdPhotoClass 指定。
// thirdPhotoClass 用 se-image-resource 時，SmartEditor 圖片規則會選中候選 1 與 3；
// 用其他 class 時，規則只選中候選 1，所以能分辨最後的結果是模型挑的還是規則挑的。
func newSelectionArticle(t *testing.T, blogID, logNo, thirdPhotoClass string) selectionArticle {
	t.Helper()
	first := parserImageURL("article/pick-1.jpg", "w400", "pick-1")
	firstHigh := parserImageURL("article/pick-1.jpg", "w3840", "pick-1")
	profile := parserImageURL("profile/pick-avatar.jpg", "w400", "pick-avatar")
	third := parserImageURL("article/pick-3.jpg", "w400", "pick-3")
	thirdHigh := parserImageURL("article/pick-3.jpg", "w3840", "pick-3")
	body := `<html><body><div class="se-main-container"><p>本文第一段。</p>` +
		photoTag("se-image-resource", first) +
		`<p>作者介紹。</p>` +
		photoTag("se-profile-image", profile) +
		`<p>本文結尾。</p>` +
		photoTag(thirdPhotoClass, third) +
		`</div></body></html>`
	canonicalURL, _, articleResponses := articleWithFrame(t, blogID, logNo, body)
	return selectionArticle{
		canonicalURL:     canonicalURL,
		articleResponses: articleResponses,
		imageResponses: map[string]parserHTTPResponse{
			first:     parserImageResponse(2, 2),
			firstHigh: parserImageResponse(4, 4),
			profile:   parserImageResponse(2, 2),
			third:     parserImageResponse(3, 3),
			thirdHigh: parserImageResponse(5, 5),
		},
		firstURL:    firstHigh,
		thirdURL:    thirdHigh,
		profilePath: "profile/pick-avatar.jpg",
	}
}

// manyPhotoArticle 準備有 count 張候選照片的 SmartEditor 文章，用來測試候選超過上限的情況。
// 只有 ruleIndexes 裡的照片（從 1 起算）的 class 是 se-image-resource，其餘是貼圖；
// 規則選中的照片能通過驗證，回傳它們預期發布的 w3840 網址（依文章順序）。
func manyPhotoArticle(t *testing.T, logNo string, count int, ruleIndexes ...int) (string, map[string]parserHTTPResponse, map[string]parserHTTPResponse, []string) {
	t.Helper()
	var body strings.Builder
	body.WriteString(`<html><body><div class="se-main-container"><p>本文有很多照片。</p>`)
	imageResponses := map[string]parserHTTPResponse{}
	var wantURLs []string
	for index := 1; index <= count; index++ {
		name := fmt.Sprintf("many-%03d", index)
		source := parserImageURL("article/"+name+".jpg", "w400", name)
		class := "se-sticker-image"
		if slices.Contains(ruleIndexes, index) {
			class = "se-image-resource"
			high := parserImageURL("article/"+name+".jpg", "w3840", name)
			imageResponses[source] = parserImageResponse(2, 2)
			imageResponses[high] = parserImageResponse(4, 4)
			wantURLs = append(wantURLs, high)
		}
		body.WriteString(photoTag(class, source))
	}
	body.WriteString(`</div></body></html>`)
	canonicalURL, _, articleResponses := articleWithFrame(t, "many-blog", logNo, body.String())
	return canonicalURL, articleResponses, imageResponses, wantURLs
}

// 以下是 Anthropic API 的本機模擬。測試用正式 SDK client 連到本機伺服器，
// 才能驗證 SDK 真正的重試與錯誤處理，而不是只驗證替身。

// fakeAnthropicReply 是本機模擬伺服器要送出的一則回應：狀態碼、額外標頭與本文。
type fakeAnthropicReply struct {
	// status 是回應的 HTTP 狀態碼。
	status int
	// header 是額外要加上的回應標頭（名稱對應值）；沒有額外標頭時為 nil。
	header map[string]string
	// body 是回應本文，內容為 JSON 文字。
	body string
}

// fakeAnthropicUsage 是模擬回應中帶的 token 用量。
type fakeAnthropicUsage struct {
	// input 是一般輸入的 token 數量。
	input int64
	// output 是輸出的 token 數量。
	output int64
	// cacheCreation 是寫入提示快取的輸入 token 數量。
	cacheCreation int64
	// cacheRead 是從提示快取讀出的輸入 token 數量。
	cacheRead int64
}

// fakeAnthropicServer 是模擬 Anthropic API 的本機伺服器，並保存每次收到的請求本文，讓測試檢查實際送出的請求。
type fakeAnthropicServer struct {
	// Server 是內嵌的本機 HTTP 伺服器（httptest.Server），測試把它的網址當作 Anthropic API 的位址。
	*httptest.Server
	// mu 保護 requests，因為重試與同時進來的請求可能在不同的執行緒處理。
	mu sync.Mutex
	// requests 依序保存每次收到的請求本文，次序即請求次序。
	requests [][]byte
}

// newFakeAnthropicServer 啟動本機伺服器；respond 依第幾次請求（從 1 起算）決定回應。
func newFakeAnthropicServer(t *testing.T, respond func(attempt int, body []byte) fakeAnthropicReply) *fakeAnthropicServer {
	t.Helper()
	fake := &fakeAnthropicServer{}
	fake.Server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			http.Error(writer, "讀取請求失敗", http.StatusInternalServerError)
			return
		}
		fake.mu.Lock()
		fake.requests = append(fake.requests, body)
		attempt := len(fake.requests)
		fake.mu.Unlock()

		reply := respond(attempt, body)
		writer.Header().Set("Content-Type", "application/json")
		for key, value := range reply.header {
			writer.Header().Set(key, value)
		}
		writer.WriteHeader(reply.status)
		_, _ = io.WriteString(writer, reply.body)
	}))
	t.Cleanup(fake.Close)
	return fake
}

// requestBodies 回傳目前為止收到的請求本文（複本），次序即請求次序。
func (fake *fakeAnthropicServer) requestBodies() [][]byte {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	return append([][]byte(nil), fake.requests...)
}

// fakeAnthropicMessageReply 組出符合 Anthropic Messages API 格式的成功回應，帶入指定的結束原因、內容區塊與 token 用量。
func fakeAnthropicMessageReply(t *testing.T, stopReason string, content []map[string]any, usage fakeAnthropicUsage) fakeAnthropicReply {
	t.Helper()
	encoded, err := json.Marshal(map[string]any{
		"id":            "msg_fake",
		"type":          "message",
		"role":          "assistant",
		"model":         "claude-sonnet-5-5",
		"content":       content,
		"stop_reason":   stopReason,
		"stop_sequence": nil,
		"usage": map[string]any{
			"input_tokens":                usage.input,
			"output_tokens":               usage.output,
			"cache_creation_input_tokens": usage.cacheCreation,
			"cache_read_input_tokens":     usage.cacheRead,
		},
	})
	if err != nil {
		t.Fatalf("編碼模擬的模型回應失敗：%v", err)
	}
	return fakeAnthropicReply{status: http.StatusOK, body: string(encoded)}
}

// fakeAnthropicAnswerReply 模擬模型最終回應：正常結束並回傳 answer 文字。
func fakeAnthropicAnswerReply(t *testing.T, answer string, usage fakeAnthropicUsage) fakeAnthropicReply {
	t.Helper()
	content := []map[string]any{{"type": "text", "text": answer}}
	return fakeAnthropicMessageReply(t, "end_turn", content, usage)
}

// fakeAnthropicErrorReply 組出 Anthropic API 格式的錯誤回應，可自訂狀態碼、錯誤類型、訊息與額外標頭（例如重試等待時間）。
func fakeAnthropicErrorReply(t *testing.T, status int, errorType, message string, header map[string]string) fakeAnthropicReply {
	t.Helper()
	encoded, err := json.Marshal(map[string]any{
		"type":  "error",
		"error": map[string]any{"type": errorType, "message": message},
	})
	if err != nil {
		t.Fatalf("編碼模擬的錯誤回應失敗：%v", err)
	}
	return fakeAnthropicReply{status: status, header: header, body: string(encoded)}
}

// 模擬 Anthropic API 的測試用常數。
const (
	// fakeAnthropicTestKey 是測試用的假金鑰，刻意取容易搜尋的值，用來確認金鑰不會出現在紀錄、任務結果或錯誤文字中。
	fakeAnthropicTestKey = "sk-ant-test-key-never-log-this-value"
	// fakeRetryAfterMsHeader 是 SDK 依此標頭決定重試前等待多久；回 0 讓測試立刻重試，不必等待。
	fakeRetryAfterMsHeader = "retry-after-ms"
)

// newRealClientParser 以正式 SDK client 連到本機模擬伺服器，建立解析器。
func newRealClientParser(t *testing.T, baseURL string, articleResponses, imageResponses map[string]parserHTTPResponse) *NaverPhotoParser {
	t.Helper()
	settings, err := validatePhotoParserSettings(fakeAnthropicTestKey, "claude-sonnet-5-5", "postfiles.pstatic.net,mblogthumb-phinf.pstatic.net")
	if err != nil {
		t.Fatalf("測試設定應通過驗證：%v", err)
	}
	return newPhotoParser(
		settings,
		newAnthropicMessages(fakeAnthropicTestKey, baseURL),
		newRestrictedHTTPClient(approvedArticleHosts, parserHTTPTimeout, &parserRoundTripper{responses: articleResponses}),
		newRestrictedHTTPClient(settings.imageHosts, parserHTTPTimeout, &parserRoundTripper{responses: imageResponses}),
	)
}

// twoPhotoArticle 準備指定文章下兩張都能驗證的照片，回傳文章與圖片回應以及預期發布的網址。
func twoPhotoArticle(t *testing.T, blogID, logNo string) (string, map[string]parserHTTPResponse, map[string]parserHTTPResponse, []string) {
	t.Helper()
	a400 := parserImageURL("article/real-a.jpg", "w400", "real-a")
	a3840 := parserImageURL("article/real-a.jpg", "w3840", "real-a")
	b400 := parserImageURL("article/real-b.jpg", "w400", "real-b")
	b3840 := parserImageURL("article/real-b.jpg", "w3840", "real-b")
	canonicalURL, _, articleResponses := articleWithFrame(t, blogID, logNo, imageArticleBody(a400, b400))
	imageResponses := map[string]parserHTTPResponse{
		a400:  parserImageResponse(2, 2),
		a3840: parserImageResponse(4, 4),
		b400:  parserImageResponse(3, 3),
		b3840: parserImageResponse(5, 5),
	}
	return canonicalURL, articleResponses, imageResponses, []string{a3840, b3840}
}

// fakeCorrectAnswer 是與 twoPhotoArticle 兩張照片相符的模型答案：兩張都是文章照片。
const fakeCorrectAnswer = `{"photo_ids":[1,2]}`

// sharedSubmissionRequestErrorCode 是共用提交錯誤代碼檔 (contracts/job/submission_request_errors.json) 的 codes 裡的一筆：代碼的數值、成員名稱與說明。
type sharedSubmissionRequestErrorCode struct {
	// Value 是代碼的數值，例如 2015，對應 JSON 欄位 value。
	Value int `json:"value"`
	// Name 是成員名稱，寫法是大寫底線，例如 MEMBER_NOT_ALLOWED，對應 JSON 欄位 name。
	Name string `json:"name"`
	// Meaning 是代碼的說明文字，要和正式程式的對照表逐字相同，對應 JSON 欄位 meaning。
	Meaning string `json:"meaning"`
}

// sharedSubmissionRequestCase 是共用提交錯誤代碼檔的 cases 裡的一個案例：送進提交入口的請求，加上它該得到的錯誤代碼。
type sharedSubmissionRequestCase struct {
	// Name 是案例名稱，失敗時用來指出是哪一筆，對應 JSON 欄位 name。
	Name string `json:"name"`
	// Body 是請求本文的原文，包含空白與跳脫字元，要原樣送出，對應 JSON 欄位 body。
	Body string `json:"body"`
	// Headers 是請求標頭，沒有標頭的案例是空物件，對應 JSON 欄位 headers。
	Headers map[string]string `json:"headers"`
	// ErrorCode 是這筆請求該得到的錯誤代碼數值，必須是 codes 裡的一個數值，對應 JSON 欄位 error_code。
	ErrorCode int `json:"error_code"`
}

// sharedSubmissionRequestErrorFile 是共用提交錯誤代碼檔的整體格式：一個物件，只有 codes 與 cases 兩個欄位。
type sharedSubmissionRequestErrorFile struct {
	// Codes 是所有錯誤代碼，Go 與 Python 的正式程式都必須和它逐一相同。
	Codes []sharedSubmissionRequestErrorCode `json:"codes"`
	// Cases 是送進提交入口的請求案例，之後會逐筆送進 Submitter.Handle 比對錯誤代碼。
	Cases []sharedSubmissionRequestCase `json:"cases"`
}

// loadSharedSubmissionRequestErrors 讀取 Go 與 Python 共用的提交錯誤代碼檔，依檔案順序回傳代碼與案例。
// 檔案讀不到、格式不對（含多餘的欄位或資料）、codes 或 cases 是空的、codes 的數值或名稱重複、cases 的 name 空白或重複，
// 或 cases 的 error_code 不在 codes 裡，都讓測試失敗，確保兩邊用的是同一份資料。錯誤訊息裡的「第幾筆」從 1 起算。
func loadSharedSubmissionRequestErrors(t testing.TB) sharedSubmissionRequestErrorFile {
	t.Helper()
	path := filepath.Join("..", "..", "contracts", "job", "submission_request_errors.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("讀取共用提交錯誤代碼檔失敗：%v", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var file sharedSubmissionRequestErrorFile
	if err := decoder.Decode(&file); err != nil {
		t.Fatalf("解析共用提交錯誤代碼檔失敗：%v", err)
	}
	// 檔案只能有一個 JSON 物件，後面不可再接其他資料。
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		t.Fatal("共用提交錯誤代碼檔在 JSON 物件之後還有多餘的資料")
	}
	if len(file.Codes) == 0 {
		t.Fatal("共用提交錯誤代碼檔沒有任何 codes")
	}
	if len(file.Cases) == 0 {
		t.Fatal("共用提交錯誤代碼檔沒有任何 cases")
	}
	codeValues := make(map[int]bool, len(file.Codes))
	codeNames := make(map[string]bool, len(file.Codes))
	for index, code := range file.Codes {
		if codeValues[code.Value] {
			t.Fatalf("共用提交錯誤代碼的數值重複（第 %d 筆，名稱 %s）：%d", index+1, code.Name, code.Value)
		}
		if codeNames[code.Name] {
			t.Fatalf("共用提交錯誤代碼的名稱重複（第 %d 筆）：%s", index+1, code.Name)
		}
		codeValues[code.Value] = true
		codeNames[code.Name] = true
	}
	caseNames := make(map[string]bool, len(file.Cases))
	for index, item := range file.Cases {
		if strings.TrimSpace(item.Name) == "" {
			t.Fatalf("共用提交錯誤代碼的案例名稱是空白（第 %d 筆）", index+1)
		}
		if caseNames[item.Name] {
			t.Fatalf("共用提交錯誤代碼的案例名稱重複（第 %d 筆）：%q", index+1, item.Name)
		}
		caseNames[item.Name] = true
		if !codeValues[item.ErrorCode] {
			t.Fatalf("共用提交錯誤代碼的案例 %q（第 %d 筆）的 error_code %d 不在 codes 裡", item.Name, index+1, item.ErrorCode)
		}
	}
	return file
}

// submissionTestIdempotencyKey 是提交測試用的合格 Idempotency-Key，和共用提交錯誤代碼檔 (contracts/job/submission_request_errors.json) 的案例用同一把。
const submissionTestIdempotencyKey = "00000000-0000-4000-8000-000000000011"

// makeSubmissionRequestWithBody 組出一個 POST 到 agentPhotoPath 的提交請求：事件版本 2.0、不是 base64，
// 本文與標頭照指定的原樣放進去，不經過 JSON 編碼，所以可以送出壞掉的本文。
func makeSubmissionRequestWithBody(body string, headers map[string]string) events.APIGatewayV2HTTPRequest {
	return events.APIGatewayV2HTTPRequest{
		Version: "2.0",
		RawPath: agentPhotoPath,
		Headers: headers,
		RequestContext: events.APIGatewayV2HTTPRequestContext{
			HTTP: events.APIGatewayV2HTTPRequestContextHTTPDescription{Method: http.MethodPost},
		},
		Body: body,
	}
}

// messageWithErrorCode 組出 400 回應預期的完整說明：固定說明加上「（錯誤代碼：N）」。
// 寫法獨立保存在測試裡，不呼叫正式程式的函式，兩邊對不上時測試才會發現。
func messageWithErrorCode(message string, code SubmissionRequestErrorCode) string {
	return fmt.Sprintf("%s（錯誤代碼：%d）", message, int(code))
}

// wantRejectionMessage 依錯誤代碼組出預期的 400 說明：2021 與 2022 是文章網址的說明，其他都是請求格式的說明，後面都接錯誤代碼。
// 這個判斷獨立寫在測試裡，不呼叫正式程式的 submissionRejectionMessage。
func wantRejectionMessage(code SubmissionRequestErrorCode) string {
	if code == SubmissionRequestErrorCodeBlogURLMissing || code == SubmissionRequestErrorCodeBlogURLInvalid {
		return messageWithErrorCode(wantRejectedArticleURLMessage, code)
	}
	return messageWithErrorCode(wantRequestFormatMessage, code)
}

// requireLogRecordWithErrorCode 確認紀錄裡至少有一筆同時符合 want 的所有字串欄位的紀錄，而且它的 error_code 是 JSON 整數 wantCode、
// error_meaning 等於 wantMeaning，並回傳它；找不到就讓測試失敗。error_code 若被寫成字串，不算符合。
func requireLogRecordWithErrorCode(t *testing.T, logs *capturedLogs, want map[string]string, wantCode SubmissionRequestErrorCode, wantMeaning string) map[string]any {
	t.Helper()
	for _, record := range logs.records(t) {
		matched := true
		for key, value := range want {
			if record[key] != value {
				matched = false
				break
			}
		}
		if !matched {
			continue
		}
		number, isNumber := record["error_code"].(float64)
		if !isNumber || number != float64(wantCode) || record["error_meaning"] != wantMeaning {
			continue
		}
		return record
	}
	t.Fatalf("紀錄中找不到符合 %v、error_code=%d、error_meaning=%q 的紀錄：\n%s", want, int(wantCode), wantMeaning, logs.text())
	return nil
}

// requireSubmissionRejection 確認提交入口對這次請求回了帶錯誤代碼的 400：
// 狀態碼是 400、回應本文剛好是依代碼組出的說明 (不帶任務資料)、沒有呼叫任務服務也沒有派送、
// 紀錄剛好有一筆 submit_rejected，它的 reason 等於 wantReason、error_code 是整數 wantCode、error_meaning 等於 wantMeaning，
// 而且整段紀錄不含文章網址的內容。
func requireSubmissionRejection(t *testing.T, harness *submissionHarness, response events.APIGatewayV2HTTPResponse, wantReason string, wantCode SubmissionRequestErrorCode, wantMeaning string) {
	t.Helper()
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("預期回覆 400，實際為 %d：%s", response.StatusCode, response.Body)
	}
	if wantBody := `{"error":"` + wantRejectionMessage(wantCode) + `"}`; response.Body != wantBody {
		t.Fatalf("400 回應本文應與預期相同：預期 %s，實際 %s", wantBody, response.Body)
	}
	requirePlainLanguage(t, response.Body)
	if harness.jobService.CallCount() != 0 || harness.dispatcher.CallCount() != 0 {
		t.Fatalf("被拒絕的請求不應呼叫任務服務或派送：任務服務呼叫=%d 派送=%d", harness.jobService.CallCount(), harness.dispatcher.CallCount())
	}
	requireLogRecordWithErrorCode(t, harness.logs, map[string]string{"event": "submit_rejected", "reason": wantReason}, wantCode, wantMeaning)
	if rejected := recordsWithEvent(harness.logs.records(t), "submit_rejected"); len(rejected) != 1 {
		t.Fatalf("每個 400 應剛好有一筆 submit_rejected 紀錄，實際有 %d 筆：\n%s", len(rejected), harness.logs.text())
	}
	requireNoSecretsInLogs(t, harness.logs, "blog.naver.com", "https://", "ud800")
}

// submissionBodyCase 是只改請求本文的提交測試案例：送出本文，預期回 400 加上指定的錯誤代碼。標頭是合格的 Idempotency-Key。
type submissionBodyCase struct {
	// name 是子測試名稱，說明這個案例的本文。
	name string
	// body 是請求本文的原文，原樣送出。
	body string
	// wantCode 是預期的錯誤代碼。
	wantCode SubmissionRequestErrorCode
}

// runSubmissionBodyCases 逐一把案例的本文送進提交入口，每個案例都確認 400、帶代碼的說明、紀錄的 reason (invalid_request)、
// error_code 與 error_meaning，並確認沒有呼叫任務服務也沒有派送。
func runSubmissionBodyCases(t *testing.T, cases []submissionBodyCase) {
	t.Helper()
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			harness := newSubmissionHarness(t)
			request := makeSubmissionRequestWithBody(testCase.body, map[string]string{"Idempotency-Key": submissionTestIdempotencyKey})
			response := harness.submitter.Handle(context.Background(), request)
			requireSubmissionRejection(t, harness, response, "invalid_request", testCase.wantCode, SubmissionRequestErrorMeaning(testCase.wantCode))
		})
	}
}
