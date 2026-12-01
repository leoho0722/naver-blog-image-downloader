package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambdacontext"
	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	lambdaapi "github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// fixtureCase 是共用 fixture 檔 (ai-photo-jobs.json) 裡的一個案例：案例名稱加上原始的任務 JSON。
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
	path := filepath.Join("..", "backend", "tests", "fixtures", "ai-photo-jobs.json")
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

// storedJob 是記憶體儲存裡的一筆任務，加上它目前的 ETag。
type storedJob struct {
	// job 是任務內容，寫入與讀回時都會深層複製一份，避免與呼叫端共用指標。
	job Job
	// etag 是這筆任務目前的 ETag，每次寫入都會換成新的。
	etag string
}

// memoryJobStore 是 JobRepository 的記憶體替身，模擬 S3 的條件寫入：
// 建立只在任務不存在時成功，更新只在 ETag 相符時成功，每次寫入都換一個新的 ETag。
type memoryJobStore struct {
	// mu 保護 jobs 與 nextTag，讓多個 goroutine 同時操作也安全。
	mu sync.Mutex
	// jobs 以任務 ID 為鍵，保存所有任務與它們目前的 ETag。
	jobs map[string]storedJob
	// nextTag 是最後一次發出的假 ETag 序號，每次寫入遞增。
	nextTag int
}

// newMemoryJobStore 建立空的記憶體儲存。
func newMemoryJobStore() *memoryJobStore {
	return &memoryJobStore{jobs: make(map[string]storedJob)}
}

// CreateIfAbsent 只在任務不存在時建立，已存在就回傳 ErrJobAlreadyExists。
func (s *memoryJobStore) CreateIfAbsent(_ context.Context, job Job) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.jobs[job.JobID]; exists {
		return "", ErrJobAlreadyExists
	}
	etag := s.nextETag()
	s.jobs[job.JobID] = storedJob{job: cloneJob(job), etag: etag}
	return etag, nil
}

// Get 回傳任務的複本與目前的 ETag，找不到回傳 ErrJobNotFound。
func (s *memoryJobStore) Get(_ context.Context, jobID string) (Job, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	stored, exists := s.jobs[jobID]
	if !exists {
		return Job{}, "", ErrJobNotFound
	}
	return cloneJob(stored.job), stored.etag, nil
}

// UpdateIfMatch 只在 ETag 相符時覆寫任務，不符回傳 ErrPrecondition，任務不存在回傳 ErrJobNotFound。
func (s *memoryJobStore) UpdateIfMatch(_ context.Context, job Job, etag string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	stored, exists := s.jobs[job.JobID]
	if !exists {
		return ErrJobNotFound
	}
	if stored.etag != etag {
		return ErrPrecondition
	}
	s.jobs[job.JobID] = storedJob{job: cloneJob(job), etag: s.nextETag()}
	return nil
}

// Seed 直接放入一筆任務 (不經過建立流程)，用來準備測試的起始狀態。
func (s *memoryJobStore) Seed(job Job) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.jobs[job.JobID] = storedJob{job: cloneJob(job), etag: s.nextETag()}
}

// Count 回傳目前儲存的任務數量，用來確認有沒有多建任務。
func (s *memoryJobStore) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.jobs)
}

// nextETag 產生下一個遞增的假 ETag；呼叫時必須已經持有鎖。
func (s *memoryJobStore) nextETag() string {
	s.nextTag++
	return fmt.Sprintf("etag-%d", s.nextTag)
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

// expectedJobLifetimeSeconds 是規格要求的任務有效秒數（提交後 8 分鐘），
// 測試獨立保存這個數字，不呼叫被測程式的常數計算預期值。
const expectedJobLifetimeSeconds int64 = 480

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
	// wantRejectedArticleURLMessage 是規格範例「Show a rejected article URL message」規定的 400 說明文字。
	wantRejectedArticleURLMessage = "請貼上單篇 Naver 部落格文章的網址。"
	// wantServiceBusyMessage 是暫時無法處理時 (503) 預期的說明文字。
	wantServiceBusyMessage = "服務暫時忙碌，請稍後再試一次。"
	// wantConflictOtherJobMessage 是同一把請求鍵已綁定其他任務時 (409) 預期的說明文字。
	wantConflictOtherJobMessage = "這次送出與先前的請求衝突，請重新送出一次。"
	// wantConflictOtherArticleMessage 是同一把請求鍵已用於另一篇文章時 (409) 預期的說明文字。
	wantConflictOtherArticleMessage = "這次送出與先前另一篇文章的請求衝突，請重新送出一次。"
	// wantRequestFormatMessage 是請求的整體格式無法處理時 (400) 預期的說明文字。
	wantRequestFormatMessage = "這次送出的內容無法處理，請重新整理頁面後再試一次。"
	// wantRouteNotFoundMessage 是請求路徑不對時 (404) 預期的說明文字。
	wantRouteNotFoundMessage = "找不到要求的服務，請重新整理頁面後再試一次。"
	// wantMethodNotAllowedMessage 是請求方法不對時 (405) 預期的說明文字。
	wantMethodNotAllowedMessage = "這個操作目前不支援，請重新整理頁面後再試一次。"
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

// faultyJobStore 是會依設定回傳錯誤的儲存替身：沒有指定錯誤的操作都轉給記憶體儲存，
// 用來走過提交入口「暫時讀不到、暫時寫不進去」的各條路徑。
type faultyJobStore struct {
	// delegate 是真正保存任務的記憶體儲存。
	delegate *memoryJobStore
	// createErr 不為 nil 時，CreateIfAbsent 一律回傳這個錯誤，不寫入任何任務。
	createErr error
	// getErr 不為 nil 時，Get 一律回傳這個錯誤。
	getErr error
	// updateErr 不為 nil 時，UpdateIfMatch 一律回傳這個錯誤，不改寫任務。
	updateErr error
	// beforeUpdate 不為 nil 時，每次 UpdateIfMatch 在判斷錯誤與轉給記憶體儲存之前先執行它，
	// 可用來計算條件寫入的次數，或模擬競爭者在這次寫入之前先改了任務 (記憶體儲存的 ETag 因此改變)。
	beforeUpdate func()
}

// CreateIfAbsent 有指定錯誤就回傳它，否則轉給記憶體儲存。
func (s *faultyJobStore) CreateIfAbsent(ctx context.Context, job Job) (string, error) {
	if s.createErr != nil {
		return "", s.createErr
	}
	return s.delegate.CreateIfAbsent(ctx, job)
}

// Get 有指定錯誤就回傳它，否則轉給記憶體儲存。
func (s *faultyJobStore) Get(ctx context.Context, jobID string) (Job, string, error) {
	if s.getErr != nil {
		return Job{}, "", s.getErr
	}
	return s.delegate.Get(ctx, jobID)
}

// UpdateIfMatch 先執行 beforeUpdate (有指定才執行)，再依設定處理：有指定錯誤就回傳它，否則轉給記憶體儲存。
func (s *faultyJobStore) UpdateIfMatch(ctx context.Context, job Job, etag string) error {
	if s.beforeUpdate != nil {
		s.beforeUpdate()
	}
	if s.updateErr != nil {
		return s.updateErr
	}
	return s.delegate.UpdateIfMatch(ctx, job, etag)
}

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

// TestSubmitRejectsWithServiceUnavailableWhenParserNotConfigured 驗證解析器尚未就緒時 (沒有檢查物件、帶型別的 nil、回報未就緒、
// worker 沒有解析器或設定失敗)，提交回 503，不建立任務也不派送。
// spectra-scenario: backend-ai-photo-parser / Reject submissions while the parser is not configured
func TestSubmitRejectsWithServiceUnavailableWhenParserNotConfigured(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	clock := fixedClock{now: time.Unix(pending.CreatedAt, 0).UTC()}
	var missingWorker *Worker
	cases := []struct {
		// name 是子測試名稱，說明這個案例的解析器就緒情境。
		name string
		// readiness 依測試用的儲存，組出提交入口使用的解析器就緒檢查物件；回傳 nil 代表沒有檢查物件。
		readiness func(store JobRepository) ParserReadiness
	}{
		{name: "no readiness check", readiness: func(JobRepository) ParserReadiness { return nil }},
		{name: "typed nil readiness check", readiness: func(JobRepository) ParserReadiness { return missingWorker }},
		{name: "readiness check reports not ready", readiness: func(JobRepository) ParserReadiness { return stubParserReadiness(false) }},
		{name: "worker without parser", readiness: func(store JobRepository) ParserReadiness {
			return NewWorker(store, nil, clock)
		}},
		{name: "worker whose parser setup failed", readiness: func(store JobRepository) ParserReadiness {
			return workerWithProductionParser(store, clock, nil, errors.New("缺少 AI 設定"))
		}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			store := newMemoryJobStore()
			dispatcher := &fakeDispatcher{}
			submitter := NewSubmitter(store, dispatcher, clock, testCase.readiness(store))

			response := submitter.Handle(makeLambdaContext("arn:aws:lambda:us-east-1:123456789012:function:agent-parser:staging"), makeAPIGatewayRequest(pending.JobID, pending.BlogURL))
			if response.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("解析器尚未就緒時預期回覆 503，實際為 %d：%s", response.StatusCode, response.Body)
			}
			body := decodeAPIResponse(t, response)
			if body.Error != wantServiceBusyMessage || body.JobID != "" || body.Status != "" {
				t.Fatalf("503 回應只應帶白話的錯誤說明，不可帶任務資料：%+v", body)
			}
			if store.Count() != 0 || dispatcher.CallCount() != 0 {
				t.Fatalf("解析器尚未就緒時不應建立任務或派送：任務=%d 派送=%d", store.Count(), dispatcher.CallCount())
			}
		})
	}
}

// TestRuntimeHandlerWiresParserSetupFailureIntoSubmitter 驗證正式組裝的處理器，會把 worker 的解析器狀態接給提交入口：
// 解析器設定失敗時提交回 503 且不建立任務，解析器就緒時回 202 並派送。
// spectra-scenario: backend-ai-photo-parser / Reject submissions while the parser is not configured
func TestRuntimeHandlerWiresParserSetupFailureIntoSubmitter(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	clock := fixedClock{now: time.Unix(pending.CreatedAt, 0).UTC()}
	rawRequest, err := json.Marshal(makeAPIGatewayRequest(pending.JobID, pending.BlogURL))
	if err != nil {
		t.Fatalf("編碼提交請求失敗：%v", err)
	}
	cases := []struct {
		// name 是子測試名稱，說明這個案例的解析器狀態。
		name string
		// worker 依測試用的儲存，組出正式組裝時使用的 worker。
		worker func(store JobRepository) *Worker
		// wantStatus 是預期的 HTTP 回應狀態碼。
		wantStatus int
		// wantJobs 是預期儲存裡最後的任務數量；零值代表不應建立任務。
		wantJobs int
		// wantCalls 是預期的背景派送次數；零值代表不應派送。
		wantCalls int
	}{
		{
			name: "parser setup failed",
			worker: func(store JobRepository) *Worker {
				return workerWithProductionParser(store, clock, nil, errors.New("缺少 AI 設定"))
			},
			wantStatus: http.StatusServiceUnavailable,
		},
		{
			name: "parser ready",
			worker: func(store JobRepository) *Worker {
				return NewWorker(store, &countingParser{}, clock)
			},
			wantStatus: http.StatusAccepted,
			wantJobs:   1,
			wantCalls:  1,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			store := newMemoryJobStore()
			dispatcher := &fakeDispatcher{}
			handler := assembleHandler(store, dispatcher, clock, testCase.worker(store))

			result, handleErr := handler.Handle(context.Background(), rawRequest)
			response, ok := result.(events.APIGatewayV2HTTPResponse)
			if handleErr != nil || !ok {
				t.Fatalf("提交事件應回傳 API 回應：result=%T err=%v", result, handleErr)
			}
			if response.StatusCode != testCase.wantStatus {
				t.Fatalf("預期回覆 %d，實際為 %d：%s", testCase.wantStatus, response.StatusCode, response.Body)
			}
			if store.Count() != testCase.wantJobs || dispatcher.CallCount() != testCase.wantCalls {
				t.Fatalf("任務或派送數量不符：任務=%d 派送=%d", store.Count(), dispatcher.CallCount())
			}
		})
	}
}

// TestSubmitRoutesCleanAndMatchingStagePathsButRejectsOtherPrefixes 驗證路徑處理：沒有前綴、或前綴剛好等於 stage 名稱時受理，
// 其他前綴回 404，不建立任務也不派送。
// spectra-scenario: backend-ai-photo-parser / Accept the named test stage route
func TestSubmitRoutesCleanAndMatchingStagePathsButRejectsOtherPrefixes(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	expected := fixtures["new_pending"]
	functionARN := "arn:aws:lambda:us-east-1:123456789012:function:agent-parser:test"
	cases := []struct {
		// name 是子測試名稱，說明這個案例的路徑寫法。
		name string
		// rawPath 是請求的 RawPath，可能帶有 stage 前綴。
		rawPath string
		// stage 是請求的 API Gateway stage 名稱；空字串代表沒有 stage。
		stage string
		// wantStatus 是預期的 HTTP 回應狀態碼。
		wantStatus int
	}{
		{name: "clean path", rawPath: agentPhotoPath, wantStatus: http.StatusAccepted},
		{name: "matching named stage prefix", rawPath: "/test" + agentPhotoPath, stage: "test", wantStatus: http.StatusAccepted},
		{name: "unmatched prefix", rawPath: "/other" + agentPhotoPath, stage: "test", wantStatus: http.StatusNotFound},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			store := newMemoryJobStore()
			dispatcher := &fakeDispatcher{}
			submitter := NewSubmitter(store, dispatcher, fixedClock{now: time.Unix(expected.CreatedAt, 0).UTC()}, readyParser)
			request := makeAPIGatewayRequest(expected.JobID, expected.BlogURL)
			request.RawPath = testCase.rawPath
			request.RequestContext.Stage = testCase.stage

			response := submitter.Handle(makeLambdaContext(functionARN), request)
			if response.StatusCode != testCase.wantStatus {
				t.Fatalf("路徑 %q 預期回覆 %d，實際為 %d：%s", testCase.rawPath, testCase.wantStatus, response.StatusCode, response.Body)
			}

			if testCase.wantStatus == http.StatusAccepted {
				body := decodeAPIResponse(t, response)
				if body.JobID != expected.JobID || store.Count() != 1 || dispatcher.CallCount() != 1 {
					t.Fatalf("合法路徑未進入 AI 提交：回應=%+v 任務=%d 派送=%d", body, store.Count(), dispatcher.CallCount())
				}
				return
			}

			if store.Count() != 0 || dispatcher.CallCount() != 0 {
				t.Fatalf("不匹配的 stage 前綴不應建立任務或派送：任務=%d 派送=%d", store.Count(), dispatcher.CallCount())
			}
		})
	}
}

// TestNormalizeBlogURLCanonicalizesSupportedArticleForms 驗證行動版網址 (含追蹤參數與片段) 與 PostView.naver 網址，
// 都會正規化成共用 fixture 的文章網址。
// spectra-scenario: backend-ai-photo-parser / Accept common Naver share URL forms
func TestNormalizeBlogURLCanonicalizesSupportedArticleForms(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	job := fixtures["new_pending"]
	inputs := []string{
		"https://m.blog.naver.com/fixture-user/225000000001/?from=share#photos",
		"https://blog.naver.com/PostView.naver?blogId=fixture-user&logNo=225000000001&trackingCode=share",
	}
	for _, input := range inputs {
		normalized, err := NormalizeBlogURL(input)
		if err != nil {
			t.Fatalf("有效 Naver 文章網址遭拒 %q：%v", input, err)
		}
		if normalized != job.BlogURL {
			t.Fatalf("網址未正規化至共用任務網址：%q", normalized)
		}
	}
}

// 四種常見的 Naver 分享網址都要正規化成同一個文章網址，並以它建立任務。
// spectra-scenario: backend-ai-photo-parser / Accept common Naver share URL forms / Normalize supported article URLs
func TestSubmitNormalizesSupportedArticleURLForms(t *testing.T) {
	const jobID = "00000000-0000-4000-8000-000000000001"
	cases := []struct {
		// name 是子測試名稱，說明這個案例的網址寫法。
		name string
		// blogURL 是請求送出的文章網址。
		blogURL string
		// wantStored 是預期任務保存的正規化文章網址。
		wantStored string
	}{
		{
			name:       "article path",
			blogURL:    "https://blog.naver.com/user/12345",
			wantStored: "https://blog.naver.com/user/12345",
		},
		{
			name:       "mobile PostView.naver query",
			blogURL:    "https://m.blog.naver.com/PostView.naver?blogId=user&logNo=12345",
			wantStored: "https://blog.naver.com/user/12345",
		},
		{
			name:       "PostView.nhn query",
			blogURL:    "https://blog.naver.com/PostView.nhn?blogId=user&logNo=12345",
			wantStored: "https://blog.naver.com/user/12345",
		},
		{
			name:       "blog ID path with logNo and Redirect query",
			blogURL:    "https://blog.naver.com/user?Redirect=Log&logNo=12345",
			wantStored: "https://blog.naver.com/user/12345",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			normalized, err := NormalizeBlogURL(testCase.blogURL)
			if err != nil {
				t.Fatalf("支援的文章網址遭拒 %q：%v", testCase.blogURL, err)
			}
			if normalized != testCase.wantStored {
				t.Fatalf("網址 %q 預期正規化為 %q，實際為 %q", testCase.blogURL, testCase.wantStored, normalized)
			}

			store := newMemoryJobStore()
			dispatcher := &fakeDispatcher{}
			submitter := NewSubmitter(store, dispatcher, fixedClock{now: time.Unix(1_700_000_000, 0).UTC()}, readyParser)
			response := submitter.Handle(
				makeLambdaContext("arn:aws:lambda:us-east-1:123456789012:function:agent-parser:test"),
				makeAPIGatewayRequest(jobID, testCase.blogURL),
			)
			if response.StatusCode != http.StatusAccepted {
				t.Fatalf("預期回覆 202，實際為 %d：%s", response.StatusCode, response.Body)
			}
			job, _, err := store.Get(context.Background(), jobID)
			if err != nil || job.BlogURL != testCase.wantStored {
				t.Fatalf("任務應保存正規化後的文章網址 %q：job=%+v err=%v", testCase.wantStored, job, err)
			}
		})
	}
}

// 主機可為 blog.naver.com 或 m.blog.naver.com，其他查詢參數與結尾斜線不影響結果。
// spectra-scenario: backend-ai-photo-parser / Accept common Naver share URL forms / Normalize supported article URLs
func TestNormalizeBlogURLAcceptsHostAndQueryVariants(t *testing.T) {
	cases := []struct {
		// name 是子測試名稱，說明這個案例的主機或查詢參數變化。
		name string
		// blogURL 是要正規化的文章網址。
		blogURL string
		// want 是預期正規化後的文章網址。
		want string
	}{
		{name: "mobile host with PostView.nhn", blogURL: "https://m.blog.naver.com/PostView.nhn?blogId=user&logNo=12345", want: "https://blog.naver.com/user/12345"},
		{name: "mobile host with logNo query", blogURL: "https://m.blog.naver.com/user?logNo=12345", want: "https://blog.naver.com/user/12345"},
		{name: "logNo before other query", blogURL: "https://blog.naver.com/user?logNo=12345&Redirect=Log&from=share", want: "https://blog.naver.com/user/12345"},
		{name: "trailing slash with logNo query", blogURL: "https://blog.naver.com/user/?logNo=12345", want: "https://blog.naver.com/user/12345"},
		{name: "PostView.nhn with other query", blogURL: "https://blog.naver.com/PostView.nhn?blogId=user&logNo=12345&Redirect=Log", want: "https://blog.naver.com/user/12345"},
		{name: "blog ID with underscore and hyphen", blogURL: "https://blog.naver.com/my_blog-1?logNo=12345", want: "https://blog.naver.com/my_blog-1/12345"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			normalized, err := NormalizeBlogURL(testCase.blogURL)
			if err != nil {
				t.Fatalf("支援的文章網址遭拒 %q：%v", testCase.blogURL, err)
			}
			if normalized != testCase.want {
				t.Fatalf("網址 %q 預期正規化為 %q，實際為 %q", testCase.blogURL, testCase.want, normalized)
			}
		})
	}
}

// 部落格首頁、缺少或重複的文章參數，以及放寬格式後仍須擋下的主機、通訊協定、連接埠與路徑花招，都回 400 且不建立任務。
// spectra-scenario: backend-ai-photo-parser / Reject an invalid article URL
func TestSubmitRejectsNonArticleAndUnsafeURLShapesWithBadRequest(t *testing.T) {
	const jobID = "00000000-0000-4000-8000-000000000001"
	cases := []struct {
		// name 是子測試名稱，說明這個案例為什麼不是合法的單篇文章網址。
		name string
		// blogURL 是應該被拒絕的文章網址。
		blogURL string
	}{
		{name: "blog home", blogURL: "https://blog.naver.com/user"},
		{name: "mobile blog home", blogURL: "https://m.blog.naver.com/user"},
		{name: "blog home with trailing slash", blogURL: "https://blog.naver.com/user/"},
		{name: "blog home with other query only", blogURL: "https://blog.naver.com/user?Redirect=Log"},
		{name: "logNo query without value", blogURL: "https://blog.naver.com/user?logNo="},
		{name: "repeated logNo query", blogURL: "https://blog.naver.com/user?logNo=12345&logNo=12346"},
		{name: "non numeric logNo query", blogURL: "https://blog.naver.com/user?logNo=abc"},
		{name: "all zero logNo query", blogURL: "https://blog.naver.com/user?logNo=000"},
		{name: "PostView.nhn without logNo", blogURL: "https://blog.naver.com/PostView.nhn?blogId=user"},
		{name: "PostView.nhn without blogId", blogURL: "https://blog.naver.com/PostView.nhn?logNo=12345"},
		{name: "PostView.nhn repeated blogId", blogURL: "https://blog.naver.com/PostView.nhn?blogId=user&blogId=other&logNo=12345"},
		{name: "PostView.nhn repeated logNo", blogURL: "https://blog.naver.com/PostView.nhn?blogId=user&logNo=12345&logNo=12346"},
		{name: "PostView.naver repeated logNo", blogURL: "https://blog.naver.com/PostView.naver?blogId=user&logNo=12345&logNo=12346"},
		{name: "PostView.nhn is not a blog ID", blogURL: "https://blog.naver.com/PostView.nhn/?logNo=12345"},
		{name: "extra path segment", blogURL: "https://blog.naver.com/user/12345/extra"},
		{name: "unsupported host with logNo query", blogURL: "https://example.com/user?logNo=12345"},
		{name: "lookalike host with logNo query", blogURL: "https://blog.naver.com.example.com/user?logNo=12345"},
		{name: "unsupported host with PostView.nhn", blogURL: "https://example.com/PostView.nhn?blogId=user&logNo=12345"},
		{name: "non HTTPS with logNo query", blogURL: "http://blog.naver.com/user?logNo=12345"},
		{name: "port with logNo query", blogURL: "https://blog.naver.com:8443/user?logNo=12345"},
		{name: "encoded slash in blog ID", blogURL: "https://blog.naver.com/user%2F12345?logNo=12345"},
		{name: "path traversal as blog ID", blogURL: "https://blog.naver.com/..?logNo=12345"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			store := newMemoryJobStore()
			dispatcher := &fakeDispatcher{}
			submitter := NewSubmitter(store, dispatcher, fixedClock{now: time.Unix(1_700_000_000, 0).UTC()}, readyParser)
			response := submitter.Handle(context.Background(), makeAPIGatewayRequest(jobID, testCase.blogURL))
			if response.StatusCode != http.StatusBadRequest {
				t.Fatalf("網址 %q 預期回覆 400，實際為 %d：%s", testCase.blogURL, response.StatusCode, response.Body)
			}
			if body := decodeAPIResponse(t, response); body.Error != wantRejectedArticleURLMessage {
				t.Fatalf("網址 %q 的 400 應回白話說明：%+v", testCase.blogURL, body)
			}
			if store.Count() != 0 || dispatcher.CallCount() != 0 {
				t.Fatalf("無效網址不應建立任務或派送：任務=%d 派送=%d", store.Count(), dispatcher.CallCount())
			}
		})
	}
}

// TestSubmitRejectsInvalidRequestWithoutCreatingOrDispatching 驗證缺少網址、非 HTTPS、不支援的主機、不是文章、
// UUID 無效或缺少 Idempotency-Key 時，都回 400，不建立任務也不派送；
// 網址本身的問題回規格範例的說明：{"error":"請貼上單篇 Naver 部落格文章的網址。"}，
// 金鑰的問題不是網址的錯，改回請使用者重新整理頁面的說明 (wantRequestFormatMessage)。
// spectra-scenario: backend-ai-photo-parser / Reject an invalid article URL
// spectra-scenario: web-blog-input / Display the server's error message / Show a rejected article URL message
func TestSubmitRejectsInvalidRequestWithoutCreatingOrDispatching(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	valid := fixtures["new_pending"]
	cases := []struct {
		// name 是子測試名稱，說明這個案例的無效輸入。
		name string
		// jobID 是請求 Idempotency-Key 標頭的值。
		jobID string
		// blogURL 是請求本文裡的文章網址；空字串代表沒有提供網址。
		blogURL string
		// omitKey 為 true 時，請求完全不帶 Idempotency-Key 標頭。
		omitKey bool
		// rawBody 不是空字串時，直接取代請求本文 (blogURL 就不再使用)，用來送出缺少 blog_url 欄位的有效 JSON。
		rawBody string
		// wantMessage 是預期回應 error 欄位的白話說明；網址問題與金鑰問題的說明不同。
		wantMessage string
	}{
		{name: "missing URL", jobID: valid.JobID, wantMessage: wantRejectedArticleURLMessage},
		{name: "missing blog_url field", jobID: valid.JobID, rawBody: `{}`, wantMessage: wantRejectedArticleURLMessage},
		{name: "non HTTPS", jobID: valid.JobID, blogURL: "http://blog.naver.com/fixture-user/225000000001", wantMessage: wantRejectedArticleURLMessage},
		{name: "unsupported host", jobID: valid.JobID, blogURL: "https://example.com/fixture-user/225000000001", wantMessage: wantRejectedArticleURLMessage},
		{name: "not an article", jobID: valid.JobID, blogURL: "https://blog.naver.com/fixture-user", wantMessage: wantRejectedArticleURLMessage},
		{name: "invalid UUID", jobID: "not-a-uuid", blogURL: valid.BlogURL, wantMessage: wantRequestFormatMessage},
		{name: "missing key", jobID: valid.JobID, blogURL: valid.BlogURL, omitKey: true, wantMessage: wantRequestFormatMessage},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			store := newMemoryJobStore()
			dispatcher := &fakeDispatcher{}
			request := makeAPIGatewayRequest(testCase.jobID, testCase.blogURL)
			if testCase.omitKey {
				request.Headers = nil
			}
			if testCase.rawBody != "" {
				request.Body = testCase.rawBody
			}
			response := NewSubmitter(store, dispatcher, fixedClock{now: time.Unix(valid.CreatedAt, 0)}, readyParser).Handle(context.Background(), request)
			if response.StatusCode != http.StatusBadRequest {
				t.Fatalf("預期回覆 400，實際為 %d：%s", response.StatusCode, response.Body)
			}
			if wantBody := `{"error":"` + testCase.wantMessage + `"}`; response.Body != wantBody {
				t.Fatalf("400 回應本文應與預期相同：預期 %s，實際 %s", wantBody, response.Body)
			}
			if store.Count() != 0 || dispatcher.CallCount() != 0 {
				t.Fatalf("無效輸入不應建立任務或派送：任務=%d 派送=%d", store.Count(), dispatcher.CallCount())
			}
		})
	}
}

// TestSubmitExplainsMalformedRequestWithoutBlamingURL 驗證文章網址本身合格、但請求格式有問題時
// (未知欄位、缺少或無效或重複的 Idempotency-Key、本文不是 JSON、後面多了其他資料、base64 無法解開、本文過大)，
// 回 400，說明請使用者重新整理頁面後再試，不要求使用者換網址，也不建立任務、不派送；
// 紀錄的 reason 仍是 invalid_request，detail 照舊指出是哪一項不合格，且紀錄不含文章網址。
// spectra-scenario: backend-ai-photo-parser / Explain a malformed request without blaming the URL
func TestSubmitExplainsMalformedRequestWithoutBlamingURL(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	// validBody 是只含合格文章網址的請求本文，部分案例在它後面加東西來製造格式問題。
	validBody := `{"blog_url":"` + pending.BlogURL + `"}`
	cases := []struct {
		// name 是子測試名稱，說明這個案例的格式問題。
		name string
		// mutate 把一個完全合法的請求改成有格式問題的請求。
		mutate func(request *events.APIGatewayV2HTTPRequest)
		// wantDetail 是紀錄 detail 欄位預期的內容，指出是哪一項不合格。
		wantDetail string
	}{
		{
			name: "unknown body field",
			mutate: func(request *events.APIGatewayV2HTTPRequest) {
				request.Body = `{"blog_url":"` + pending.BlogURL + `","unexpected_field":"value"}`
			},
			wantDetail: "請求本文格式錯誤",
		},
		{
			name: "missing key",
			mutate: func(request *events.APIGatewayV2HTTPRequest) {
				request.Headers = nil
			},
			wantDetail: "Idempotency-Key 格式錯誤",
		},
		{
			name: "key is not a UUID",
			mutate: func(request *events.APIGatewayV2HTTPRequest) {
				request.Headers = map[string]string{"Idempotency-Key": "not-a-uuid"}
			},
			wantDetail: "UUID 格式錯誤",
		},
		{
			name: "key header repeated",
			mutate: func(request *events.APIGatewayV2HTTPRequest) {
				request.Headers = map[string]string{"Idempotency-Key": pending.JobID, "idempotency-key": pending.JobID}
			},
			wantDetail: "Idempotency-Key 格式錯誤",
		},
		{
			name: "body is not JSON",
			mutate: func(request *events.APIGatewayV2HTTPRequest) {
				request.Body = "this is not json"
			},
			wantDetail: "請求本文格式錯誤",
		},
		{
			name: "extra data after the JSON object",
			mutate: func(request *events.APIGatewayV2HTTPRequest) {
				request.Body = validBody + ` {"blog_url":"` + pending.BlogURL + `"}`
			},
			wantDetail: "請求本文含有多餘資料",
		},
		{
			name: "base64 body cannot be decoded",
			mutate: func(request *events.APIGatewayV2HTTPRequest) {
				request.Body = "!!!not-base64!!!"
				request.IsBase64Encoded = true
			},
			wantDetail: "請求本文編碼格式錯誤",
		},
		{
			name: "body over the size limit",
			mutate: func(request *events.APIGatewayV2HTTPRequest) {
				request.Body = strings.Repeat("x", maxRequestBodyBytes+1)
			},
			wantDetail: "請求本文大小錯誤",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			logger, logs := newCapturedLogs()
			store := newMemoryJobStore()
			dispatcher := &fakeDispatcher{}
			submitter := NewSubmitter(store, dispatcher, fixedClock{now: time.Unix(pending.CreatedAt, 0).UTC()}, readyParser, WithSubmitterLogger(logger))
			request := makeAPIGatewayRequest(pending.JobID, pending.BlogURL)
			testCase.mutate(&request)

			response := submitter.Handle(context.Background(), request)
			if response.StatusCode != http.StatusBadRequest {
				t.Fatalf("預期回覆 400，實際為 %d：%s", response.StatusCode, response.Body)
			}
			body := decodeAPIResponse(t, response)
			if body.Error != wantRequestFormatMessage || body.JobID != "" || body.Status != "" {
				t.Fatalf("回應只應帶請使用者重新整理頁面的說明 %q：%+v", wantRequestFormatMessage, body)
			}
			// 網址本身沒有問題，說明不可叫使用者換網址，也不可提到網址。
			if strings.Contains(body.Error, "網址") || strings.Contains(strings.ToLower(body.Error), "url") {
				t.Fatalf("請求格式問題的說明不可要求使用者換網址：%q", body.Error)
			}
			requirePlainLanguage(t, response.Body)
			if store.Count() != 0 || dispatcher.CallCount() != 0 {
				t.Fatalf("請求格式有問題時不應建立任務或派送：任務=%d 派送=%d", store.Count(), dispatcher.CallCount())
			}
			// 紀錄的分類不因說明改變：reason 仍是 invalid_request，detail 指出哪一項不合格。
			requireLogRecord(t, logs, map[string]string{"event": "submit_rejected", "reason": "invalid_request", "detail": testCase.wantDetail})
			requireNoSecretsInLogs(t, logs, "blog.naver.com", "https://")
		})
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

// TestParseSubmissionRejectsOversizedBodies 驗證超過本文大小上限的請求 (一般本文、base64 編碼後過大、解碼後過大) 都會被拒絕。
func TestParseSubmissionRejectsOversizedBodies(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	valid := fixtures["new_pending"]
	cases := []struct {
		// name 是子測試名稱，說明這個案例超過上限的方式。
		name string
		// body 是請求本文 (已是 base64 編碼時為編碼後的文字)。
		body string
		// isBase64Encoded 代表本文是否以 base64 編碼傳入。
		isBase64Encoded bool
	}{
		{name: "plain body over limit", body: strings.Repeat("x", maxRequestBodyBytes+1)},
		{name: "encoded body over limit", body: strings.Repeat("A", base64.StdEncoding.EncodedLen(maxRequestBodyBytes)+4), isBase64Encoded: true},
		{name: "decoded body over limit", body: base64.StdEncoding.EncodeToString(make([]byte, maxRequestBodyBytes+1)), isBase64Encoded: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			request := makeAPIGatewayRequest(valid.JobID, valid.BlogURL)
			request.Body = testCase.body
			request.IsBase64Encoded = testCase.isBase64Encoded
			if _, err := parseSubmissionRequest(request); err == nil {
				t.Fatal("超過本文上限的請求應遭拒")
			}
		})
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

// TestSubmitErrorResponsesUsePlainLanguage 走過提交入口的各條錯誤路徑 (400、404、405、409 兩種、503 各種、500)，
// 確認每個回應的 error 都是預期的白話說明，不含 Idempotency-Key、ETag、派送、Lambda、金鑰等內部用語，
// 而技術原因 (情況分類、底層錯誤的分類) 都寫進結構化紀錄，且紀錄不含文章網址。
func TestSubmitErrorResponsesUsePlainLanguage(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	completed := fixtures["completed"]
	legacy := fixtures["legacy_completed_without_ai_fields"]
	otherURL := "https://blog.naver.com/another-user/225000000003"
	clock := fixedClock{now: time.Unix(pending.CreatedAt, 0).UTC()}
	rejectedDispatch := &DispatchFailure{Kind: DispatchRejected, Cause: errors.New("權限不足")}
	unknownDispatch := &DispatchFailure{Kind: DispatchOutcomeUnknown, Cause: errors.New("回應遺失")}
	// failedCopy 是 pending 任務被別人改成失敗後的樣子，用來模擬「派送確認時任務狀態已被改掉」。
	failedCopy := pending
	failedCopy.Status = jobStatusFailed
	failedCopy.Result = &JobResult{ImageURLs: []string{}, Errors: []string{"其他寫入者保存的失敗說明。"}}

	cases := []struct {
		// name 是子測試名稱，說明這個案例走的錯誤路徑。
		name string
		// build 依擷取紀錄的 logger，組出提交入口與要送出的請求。
		build func(logger *slog.Logger) (*Submitter, events.APIGatewayV2HTTPRequest)
		// wantStatus 是預期的 HTTP 回應狀態碼。
		wantStatus int
		// wantMessage 是預期回應 error 欄位的白話說明。
		wantMessage string
		// wantLog 是紀錄裡必須有一筆同時符合的欄位；技術原因靠它查證。
		wantLog map[string]string
	}{
		{
			name: "article URL is not a single article",
			build: func(logger *slog.Logger) (*Submitter, events.APIGatewayV2HTTPRequest) {
				submitter := NewSubmitter(newMemoryJobStore(), &fakeDispatcher{}, clock, readyParser, WithSubmitterLogger(logger))
				return submitter, makeAPIGatewayRequest(pending.JobID, "https://blog.naver.com/fixture-user")
			},
			wantStatus:  http.StatusBadRequest,
			wantMessage: wantRejectedArticleURLMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "invalid_request"},
		},
		{
			name: "idempotency key is malformed",
			build: func(logger *slog.Logger) (*Submitter, events.APIGatewayV2HTTPRequest) {
				submitter := NewSubmitter(newMemoryJobStore(), &fakeDispatcher{}, clock, readyParser, WithSubmitterLogger(logger))
				return submitter, makeAPIGatewayRequest("not-a-uuid", pending.BlogURL)
			},
			// 金鑰有問題不是網址的錯，所以回請使用者重新整理頁面的說明，而不是請他換網址。
			wantStatus:  http.StatusBadRequest,
			wantMessage: wantRequestFormatMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "invalid_request"},
		},
		{
			name: "event is not HTTP API v2",
			build: func(logger *slog.Logger) (*Submitter, events.APIGatewayV2HTTPRequest) {
				submitter := NewSubmitter(newMemoryJobStore(), &fakeDispatcher{}, clock, readyParser, WithSubmitterLogger(logger))
				request := makeAPIGatewayRequest(pending.JobID, pending.BlogURL)
				request.Version = "1.0"
				return submitter, request
			},
			wantStatus:  http.StatusBadRequest,
			wantMessage: wantRequestFormatMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "unsupported_event_version"},
		},
		{
			name: "unknown path",
			build: func(logger *slog.Logger) (*Submitter, events.APIGatewayV2HTTPRequest) {
				submitter := NewSubmitter(newMemoryJobStore(), &fakeDispatcher{}, clock, readyParser, WithSubmitterLogger(logger))
				request := makeAPIGatewayRequest(pending.JobID, pending.BlogURL)
				request.RawPath = "/api/other"
				return submitter, request
			},
			wantStatus:  http.StatusNotFound,
			wantMessage: wantRouteNotFoundMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "route_not_found"},
		},
		{
			name: "method is not POST",
			build: func(logger *slog.Logger) (*Submitter, events.APIGatewayV2HTTPRequest) {
				submitter := NewSubmitter(newMemoryJobStore(), &fakeDispatcher{}, clock, readyParser, WithSubmitterLogger(logger))
				request := makeAPIGatewayRequest(pending.JobID, pending.BlogURL)
				request.RequestContext.HTTP.Method = http.MethodGet
				return submitter, request
			},
			wantStatus:  http.StatusMethodNotAllowed,
			wantMessage: wantMethodNotAllowedMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "method_not_allowed"},
		},
		{
			name: "dependency missing",
			build: func(logger *slog.Logger) (*Submitter, events.APIGatewayV2HTTPRequest) {
				submitter := NewSubmitter(nil, &fakeDispatcher{}, clock, readyParser, WithSubmitterLogger(logger))
				return submitter, makeAPIGatewayRequest(pending.JobID, pending.BlogURL)
			},
			wantStatus:  http.StatusServiceUnavailable,
			wantMessage: wantServiceBusyMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "dependency_missing"},
		},
		{
			name: "parser not ready",
			build: func(logger *slog.Logger) (*Submitter, events.APIGatewayV2HTTPRequest) {
				submitter := NewSubmitter(newMemoryJobStore(), &fakeDispatcher{}, clock, stubParserReadiness(false), WithSubmitterLogger(logger))
				return submitter, makeAPIGatewayRequest(pending.JobID, pending.BlogURL)
			},
			wantStatus:  http.StatusServiceUnavailable,
			wantMessage: wantServiceBusyMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "parser_not_ready"},
		},
		{
			name: "key already bound to another job",
			build: func(logger *slog.Logger) (*Submitter, events.APIGatewayV2HTTPRequest) {
				store := newMemoryJobStore()
				store.Seed(legacy)
				submitter := NewSubmitter(store, &fakeDispatcher{}, clock, readyParser, WithSubmitterLogger(logger))
				return submitter, makeAPIGatewayRequest(legacy.JobID, legacy.BlogURL)
			},
			wantStatus:  http.StatusConflict,
			wantMessage: wantConflictOtherJobMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "key_bound_to_other_job", "job_id": legacy.JobID},
		},
		{
			name: "key already used for another article",
			build: func(logger *slog.Logger) (*Submitter, events.APIGatewayV2HTTPRequest) {
				store := newMemoryJobStore()
				store.Seed(completed)
				submitter := NewSubmitter(store, &fakeDispatcher{}, clock, readyParser, WithSubmitterLogger(logger))
				return submitter, makeAPIGatewayRequest(completed.JobID, otherURL)
			},
			wantStatus:  http.StatusConflict,
			wantMessage: wantConflictOtherArticleMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "key_used_for_other_article", "job_id": completed.JobID},
		},
		{
			name: "store cannot read the existing job",
			build: func(logger *slog.Logger) (*Submitter, events.APIGatewayV2HTTPRequest) {
				delegate := newMemoryJobStore()
				delegate.Seed(pending)
				store := &faultyJobStore{delegate: delegate, getErr: errors.New("儲存暫時無法讀取")}
				submitter := NewSubmitter(store, &fakeDispatcher{}, clock, readyParser, WithSubmitterLogger(logger))
				return submitter, makeAPIGatewayRequest(pending.JobID, pending.BlogURL)
			},
			wantStatus:  http.StatusServiceUnavailable,
			wantMessage: wantServiceBusyMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "store_read_failed", "error_type": "*errors.errorString"},
		},
		{
			name: "store cannot create the job",
			build: func(logger *slog.Logger) (*Submitter, events.APIGatewayV2HTTPRequest) {
				store := &faultyJobStore{delegate: newMemoryJobStore(), createErr: errors.New("儲存暫時無法寫入")}
				submitter := NewSubmitter(store, &fakeDispatcher{}, clock, readyParser, WithSubmitterLogger(logger))
				return submitter, makeAPIGatewayRequest(pending.JobID, pending.BlogURL)
			},
			wantStatus:  http.StatusServiceUnavailable,
			wantMessage: wantServiceBusyMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "store_create_failed"},
		},
		{
			name: "creation keeps racing",
			build: func(logger *slog.Logger) (*Submitter, events.APIGatewayV2HTTPRequest) {
				store := &faultyJobStore{delegate: newMemoryJobStore(), createErr: ErrWriteConflict}
				submitter := NewSubmitter(store, &fakeDispatcher{}, clock, readyParser, WithSubmitterLogger(logger))
				return submitter, makeAPIGatewayRequest(pending.JobID, pending.BlogURL)
			},
			wantStatus:  http.StatusServiceUnavailable,
			wantMessage: wantServiceBusyMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "create_contention"},
		},
		{
			name: "replay of an expired job that was never accepted",
			build: func(logger *slog.Logger) (*Submitter, events.APIGatewayV2HTTPRequest) {
				store := newMemoryJobStore()
				store.Seed(pending)
				submitter := NewSubmitter(store, &fakeDispatcher{}, fixedClock{now: time.Unix(pending.ExpiresAt, 0).UTC()}, readyParser, WithSubmitterLogger(logger))
				return submitter, makeAPIGatewayRequest(pending.JobID, pending.BlogURL)
			},
			wantStatus:  http.StatusInternalServerError,
			wantMessage: wantExpiredJobMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "expired_on_replay", "job_id": pending.JobID},
		},
		{
			name: "replay of a job in an unexpected state without any acceptance record",
			build: func(logger *slog.Logger) (*Submitter, events.APIGatewayV2HTTPRequest) {
				odd := pending
				odd.Status = jobStatusCompleted
				odd.Result = &JobResult{ImageURLs: []string{}, Errors: []string{}}
				store := newMemoryJobStore()
				store.Seed(odd)
				submitter := NewSubmitter(store, &fakeDispatcher{}, clock, readyParser, WithSubmitterLogger(logger))
				return submitter, makeAPIGatewayRequest(odd.JobID, odd.BlogURL)
			},
			wantStatus:  http.StatusServiceUnavailable,
			wantMessage: wantServiceBusyMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "replay_not_dispatchable", "job_id": pending.JobID},
		},
		{
			name: "dispatch outcome unknown",
			build: func(logger *slog.Logger) (*Submitter, events.APIGatewayV2HTTPRequest) {
				submitter := NewSubmitter(newMemoryJobStore(), &fakeDispatcher{err: unknownDispatch}, clock, readyParser, WithSubmitterLogger(logger))
				return submitter, makeAPIGatewayRequest(pending.JobID, pending.BlogURL)
			},
			wantStatus:  http.StatusServiceUnavailable,
			wantMessage: wantServiceBusyMessage,
			wantLog:     map[string]string{"event": "dispatch_failure", "failure_kind": "outcome_unknown", "job_id": pending.JobID},
		},
		{
			name: "dispatch confirmed but the job changed state",
			build: func(logger *slog.Logger) (*Submitter, events.APIGatewayV2HTTPRequest) {
				store := newMemoryJobStore()
				dispatcher := &fakeDispatcher{afterDispatch: func() { store.Seed(failedCopy) }}
				submitter := NewSubmitter(store, dispatcher, clock, readyParser, WithSubmitterLogger(logger))
				return submitter, makeAPIGatewayRequest(pending.JobID, pending.BlogURL)
			},
			wantStatus:  http.StatusServiceUnavailable,
			wantMessage: wantServiceBusyMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "confirm_state_changed"},
		},
		{
			name: "dispatch confirmed but the confirmation cannot be saved",
			build: func(logger *slog.Logger) (*Submitter, events.APIGatewayV2HTTPRequest) {
				store := &faultyJobStore{delegate: newMemoryJobStore(), updateErr: errors.New("儲存暫時無法更新")}
				submitter := NewSubmitter(store, &fakeDispatcher{}, clock, readyParser, WithSubmitterLogger(logger))
				return submitter, makeAPIGatewayRequest(pending.JobID, pending.BlogURL)
			},
			wantStatus:  http.StatusServiceUnavailable,
			wantMessage: wantServiceBusyMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "confirm_save_failed"},
		},
		{
			name: "dispatch confirmed but saving keeps racing",
			build: func(logger *slog.Logger) (*Submitter, events.APIGatewayV2HTTPRequest) {
				store := &faultyJobStore{delegate: newMemoryJobStore(), updateErr: ErrPrecondition}
				submitter := NewSubmitter(store, &fakeDispatcher{}, clock, readyParser, WithSubmitterLogger(logger))
				return submitter, makeAPIGatewayRequest(pending.JobID, pending.BlogURL)
			},
			wantStatus:  http.StatusServiceUnavailable,
			wantMessage: wantServiceBusyMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "confirm_contention"},
		},
		{
			name: "dispatch confirmed but the job cannot be read back",
			build: func(logger *slog.Logger) (*Submitter, events.APIGatewayV2HTTPRequest) {
				store := &faultyJobStore{delegate: newMemoryJobStore(), updateErr: ErrPrecondition, getErr: errors.New("儲存暫時無法讀取")}
				submitter := NewSubmitter(store, &fakeDispatcher{}, clock, readyParser, WithSubmitterLogger(logger))
				return submitter, makeAPIGatewayRequest(pending.JobID, pending.BlogURL)
			},
			wantStatus:  http.StatusServiceUnavailable,
			wantMessage: wantServiceBusyMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "store_read_failed"},
		},
		{
			name: "dispatch rejected and the failure is saved",
			build: func(logger *slog.Logger) (*Submitter, events.APIGatewayV2HTTPRequest) {
				submitter := NewSubmitter(newMemoryJobStore(), &fakeDispatcher{err: rejectedDispatch}, clock, readyParser, WithSubmitterLogger(logger))
				return submitter, makeAPIGatewayRequest(pending.JobID, pending.BlogURL)
			},
			wantStatus:  http.StatusInternalServerError,
			wantMessage: wantDispatchRejectedMessage,
			wantLog:     map[string]string{"event": "dispatch_failure", "failure_kind": "rejected", "job_id": pending.JobID},
		},
		{
			name: "dispatch rejected but the failure cannot be saved",
			build: func(logger *slog.Logger) (*Submitter, events.APIGatewayV2HTTPRequest) {
				store := &faultyJobStore{delegate: newMemoryJobStore(), updateErr: errors.New("儲存暫時無法更新")}
				submitter := NewSubmitter(store, &fakeDispatcher{err: rejectedDispatch}, clock, readyParser, WithSubmitterLogger(logger))
				return submitter, makeAPIGatewayRequest(pending.JobID, pending.BlogURL)
			},
			wantStatus:  http.StatusServiceUnavailable,
			wantMessage: wantServiceBusyMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "rejection_save_failed"},
		},
		{
			name: "dispatch rejected but saving keeps racing",
			build: func(logger *slog.Logger) (*Submitter, events.APIGatewayV2HTTPRequest) {
				store := &faultyJobStore{delegate: newMemoryJobStore(), updateErr: ErrPrecondition}
				submitter := NewSubmitter(store, &fakeDispatcher{err: rejectedDispatch}, clock, readyParser, WithSubmitterLogger(logger))
				return submitter, makeAPIGatewayRequest(pending.JobID, pending.BlogURL)
			},
			wantStatus:  http.StatusServiceUnavailable,
			wantMessage: wantServiceBusyMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "rejection_contention"},
		},
		{
			name: "replay of a failed job without any saved message",
			build: func(logger *slog.Logger) (*Submitter, events.APIGatewayV2HTTPRequest) {
				failed := pending
				failed.Status = jobStatusFailed
				failed.Result = nil
				store := newMemoryJobStore()
				store.Seed(failed)
				submitter := NewSubmitter(store, &fakeDispatcher{}, clock, readyParser, WithSubmitterLogger(logger))
				return submitter, makeAPIGatewayRequest(failed.JobID, failed.BlogURL)
			},
			wantStatus:  http.StatusInternalServerError,
			wantMessage: wantFailedFallbackMessage,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			logger, logs := newCapturedLogs()
			submitter, request := testCase.build(logger)

			response := submitter.Handle(makeLambdaContext("arn:aws:lambda:us-east-1:123456789012:function:agent-parser:staging"), request)
			if response.StatusCode != testCase.wantStatus {
				t.Fatalf("預期回覆 %d，實際為 %d：%s", testCase.wantStatus, response.StatusCode, response.Body)
			}
			body := decodeAPIResponse(t, response)
			if body.Error != testCase.wantMessage || body.JobID != "" || body.Status != "" {
				t.Fatalf("回應只應帶白話的錯誤說明 %q：%+v", testCase.wantMessage, body)
			}
			requirePlainLanguage(t, response.Body)
			if testCase.wantLog != nil {
				requireLogRecord(t, logs, testCase.wantLog)
			}
			// 紀錄可以有任務 ID 與錯誤分類，但不可有文章網址、函式 ARN 或底層錯誤文字。
			requireNoSecretsInLogs(t, logs, "blog.naver.com", "https://", "arn:aws", "權限不足", "回應遺失", "儲存暫時")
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

// fakeS3Client 是 S3 用戶端的替身：只記錄 PutObject 收到的輸入，並回傳固定的 ETag。
type fakeS3Client struct {
	// putInputs 依呼叫順序，記錄每次 PutObject 收到的輸入。
	putInputs []*s3.PutObjectInput
}

// PutObject 記錄收到的輸入，並回傳固定的 ETag。
func (f *fakeS3Client) PutObject(_ context.Context, input *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	f.putInputs = append(f.putInputs, input)
	return &s3.PutObjectOutput{ETag: aws.String(`"fixture-etag"`)}, nil
}

// GetObject 回傳內容為空物件的固定回應與固定的 ETag。
func (f *fakeS3Client) GetObject(_ context.Context, _ *s3.GetObjectInput, _ ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	return &s3.GetObjectOutput{Body: io.NopCloser(bytes.NewReader([]byte("{}"))), ETag: aws.String(`"fixture-etag"`)}, nil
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

// TestLambdaHandlerDirectErrorsUsePlainLanguage 驗證 Lambda 入口自己回的兩種錯誤（提交入口尚未設定、請求格式無法解讀）
// 也使用白話說明，不提到 HTTP API 版本等內部用語。
func TestLambdaHandlerDirectErrorsUsePlainLanguage(t *testing.T) {
	cases := []struct {
		// name 是子測試名稱，說明這個案例的情況。
		name string
		// handler 是要測試的 Lambda 入口。
		handler *lambdaHandler
		// raw 是送進入口的原始事件。
		raw string
		// wantStatus 是預期的 HTTP 回應狀態碼。
		wantStatus int
		// wantMessage 是預期的錯誤說明。
		wantMessage string
	}{
		{name: "submitter missing", handler: &lambdaHandler{}, raw: `{}`, wantStatus: http.StatusServiceUnavailable, wantMessage: serviceBusyMessage},
		{name: "request unreadable", handler: &lambdaHandler{submitter: &Submitter{}}, raw: `{"headers":"x"}`, wantStatus: http.StatusBadRequest, wantMessage: requestFormatMessage},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			result, err := testCase.handler.Handle(context.Background(), json.RawMessage(testCase.raw))
			if err != nil {
				t.Fatalf("入口應回 HTTP 錯誤回應而不是 Lambda 錯誤：%v", err)
			}
			response, ok := result.(events.APIGatewayV2HTTPResponse)
			if !ok {
				t.Fatalf("回應型別不符：%T", result)
			}
			var body apiResponse
			if decodeErr := json.Unmarshal([]byte(response.Body), &body); decodeErr != nil {
				t.Fatalf("回應本文不是 JSON：%v", decodeErr)
			}
			if response.StatusCode != testCase.wantStatus || body.Error != testCase.wantMessage {
				t.Fatalf("狀態碼或說明不符：got=%d %q want=%d %q", response.StatusCode, body.Error, testCase.wantStatus, testCase.wantMessage)
			}
			requirePlainLanguage(t, response.Body)
		})
	}
}
