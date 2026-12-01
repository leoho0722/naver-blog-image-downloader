package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

// capturedLogs 擷取 worker 寫出的 JSON 紀錄，讓測試能檢查欄位與整段輸出。
// 每個測試各自建立，不修改全域 logger，因此不影響平行測試。
type capturedLogs struct {
	// buffer 是 logger 寫入的記憶體緩衝區，保存到目前為止輸出的所有紀錄文字。
	buffer bytes.Buffer
}

// newCapturedLogs 建立寫入記憶體的 JSON logger，並回傳可讀回內容的擷取器。
func newCapturedLogs() (*slog.Logger, *capturedLogs) {
	logs := &capturedLogs{}
	return newJSONLogger(&logs.buffer), logs
}

// text 回傳整段輸出，用來搜尋不該出現的字串。
func (logs *capturedLogs) text() string {
	return logs.buffer.String()
}

// records 把擷取到的輸出解析成一行一筆的 JSON 紀錄；任何一行不是合法 JSON 就讓測試失敗。
func (logs *capturedLogs) records(t *testing.T) []map[string]any {
	t.Helper()
	var records []map[string]any
	for _, line := range strings.Split(logs.buffer.String(), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("紀錄必須是一行一筆的 JSON：%q err=%v", line, err)
		}
		records = append(records, record)
	}
	return records
}

// recordsWithEvent 從紀錄中挑出 event 欄位等於指定值的紀錄。
func recordsWithEvent(records []map[string]any, event string) []map[string]any {
	var matched []map[string]any
	for _, record := range records {
		if record["event"] == event {
			matched = append(matched, record)
		}
	}
	return matched
}

// numberField 讀出紀錄中的數字欄位；欄位不存在或不是數字時讓測試失敗。
func numberField(t *testing.T, record map[string]any, key string) float64 {
	t.Helper()
	value, ok := record[key].(float64)
	if !ok {
		t.Fatalf("紀錄欄位 %q 應為數字：%v", key, record)
	}
	return value
}

// requireNoSecretsInLogs 確認整段輸出沒有出現不該記錄的內容。
func requireNoSecretsInLogs(t *testing.T, logs *capturedLogs, forbidden ...string) {
	t.Helper()
	for _, text := range forbidden {
		if text != "" && strings.Contains(logs.text(), text) {
			t.Fatalf("紀錄不可包含 %q：\n%s", text, logs.text())
		}
	}
}

// requireOneSummary 確認紀錄中恰有一筆合計，且屬於指定任務與終態，並回傳該筆紀錄。
func requireOneSummary(t *testing.T, logs *capturedLogs, jobID, wantStatus string) map[string]any {
	t.Helper()
	summaries := recordsWithEvent(logs.records(t), "job_summary")
	if len(summaries) != 1 {
		t.Fatalf("每個進入終態的任務應恰有一筆合計紀錄：got=%d\n%s", len(summaries), logs.text())
	}
	summary := summaries[0]
	if summary["job_id"] != jobID || summary["terminal_status"] != wantStatus {
		t.Fatalf("合計紀錄的任務或終態不符：%v want job_id=%s terminal_status=%s", summary, jobID, wantStatus)
	}
	return summary
}

// requireSelectionFields 確認任務合計紀錄中的挑選結果欄位：挑選來源，以及模型與規則各自選中的張數、各自多選的張數。
// 四個張數欄位一律會輸出，沒有時必須是 0；wantSource 為空字串代表紀錄不應有 selection_source 欄位。
func requireSelectionFields(t *testing.T, summary map[string]any, wantSource string, wantModelSelected, wantRuleSelected, wantModelOnly, wantRuleOnly float64) {
	t.Helper()
	if wantSource == "" {
		if _, present := summary["selection_source"]; present {
			t.Fatalf("沒有挑選照片時不應輸出 selection_source：%v", summary)
		}
	} else if summary["selection_source"] != wantSource {
		t.Fatalf("合計紀錄的 selection_source 不符：got=%v want=%v", summary["selection_source"], wantSource)
	}
	for key, want := range map[string]float64{
		"model_selected_count": wantModelSelected,
		"rule_selected_count":  wantRuleSelected,
		"model_only_count":     wantModelOnly,
		"rule_only_count":      wantRuleOnly,
	} {
		if numberField(t, summary, key) != want {
			t.Fatalf("合計紀錄的 %s 不符：got=%v want=%v", key, summary[key], want)
		}
	}
}

// TestNewModelCallRecordClassifiesOutcomeAndUsage 驗證 newModelCallRecord 依結果分類：成功帶入 token 用量，
// API 錯誤取得狀態碼與錯誤類型，沒有 API 回應的連線錯誤或期限到期則歸為 transport_error；
// 不論結果分類，實際的 HTTP 請求次數都原樣寫進紀錄。
func TestNewModelCallRecordClassifiesOutcomeAndUsage(t *testing.T) {
	// recordedHTTPAttempts 是傳入 newModelCallRecord 的請求次數，每一種結果分類的紀錄都應原樣帶出。
	const recordedHTTPAttempts = 3
	var apiErr anthropic.Error
	apiErr.StatusCode = 429
	if err := apiErr.UnmarshalJSON([]byte(`{"type":"error","error":{"type":"rate_limit_error","message":"too many"}}`)); err != nil {
		t.Fatalf("建立 API 錯誤失敗：%v", err)
	}
	message := &anthropic.Message{Usage: anthropic.Usage{
		InputTokens:              1001,
		OutputTokens:             22,
		CacheCreationInputTokens: 303,
		CacheReadInputTokens:     44,
	}}

	cases := []struct {
		// name 是這個情境的說明，也是子測試的名稱。
		name string
		// message 是模型回傳的訊息；失敗的情境沒有訊息，為 nil。
		message *anthropic.Message
		// err 是呼叫失敗時的錯誤；成功的情境為 nil。
		err error
		// want 是預期得到的呼叫紀錄。
		want ModelCallRecord
	}{
		{
			name:    "成功回應帶入 token 用量",
			message: message,
			want:    ModelCallRecord{Number: 2, HTTPAttempts: recordedHTTPAttempts, Outcome: "success", Tokens: ModelTokens{Input: 1001, Output: 22, CacheCreation: 303, CacheRead: 44}},
		},
		{
			name: "API 錯誤取得狀態碼與錯誤類型",
			err:  fmt.Errorf("外層說明：%w", &apiErr),
			want: ModelCallRecord{Number: 2, HTTPAttempts: recordedHTTPAttempts, Outcome: "api_error", HTTPStatus: 429, APIErrorType: "rate_limit_error"},
		},
		{
			name: "沒有 API 回應的連線錯誤",
			err:  errors.New("連線被重設"),
			want: ModelCallRecord{Number: 2, HTTPAttempts: recordedHTTPAttempts, Outcome: "transport_error"},
		},
		{
			name: "解析期限到期",
			err:  context.DeadlineExceeded,
			want: ModelCallRecord{Number: 2, HTTPAttempts: recordedHTTPAttempts, Outcome: "transport_error"},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := newModelCallRecord(2, recordedHTTPAttempts, testCase.message, testCase.err); got != testCase.want {
				t.Fatalf("呼叫紀錄不符：\ngot =%+v\nwant=%+v", got, testCase.want)
			}
		})
	}
}

// TestParseDiagnosticsSumsTokensAndMarksUnverifiable 驗證 token 合計是逐欄相加；
// markLastUnverifiable 只改最近一次呼叫的分類、不改用量，沒有呼叫時也不會新增紀錄。
func TestParseDiagnosticsSumsTokensAndMarksUnverifiable(t *testing.T) {
	diagnostics := ParseDiagnostics{Calls: []ModelCallRecord{
		{Number: 1, Outcome: "success", Tokens: ModelTokens{Input: 1000, Output: 20, CacheCreation: 300, CacheRead: 40}},
		{Number: 2, Outcome: "success", Tokens: ModelTokens{Input: 2500, Output: 8, CacheCreation: 50, CacheRead: 700}},
	}}
	want := ModelTokens{Input: 3500, Output: 28, CacheCreation: 350, CacheRead: 740}
	if got := diagnostics.TotalTokens(); got != want {
		t.Fatalf("token 合計不符：got=%+v want=%+v", got, want)
	}
	if (ParseDiagnostics{}).TotalTokens() != (ModelTokens{}) {
		t.Fatal("沒有任何呼叫時合計應為 0")
	}

	diagnostics.markLastUnverifiable()
	if diagnostics.Calls[0].Outcome != "success" || diagnostics.Calls[1].Outcome != "unverifiable" {
		t.Fatalf("只應把最近一次呼叫改為 unverifiable：%+v", diagnostics.Calls)
	}
	if diagnostics.TotalTokens() != want {
		t.Fatalf("改分類不應改變 token 用量：%+v", diagnostics.TotalTokens())
	}
	var empty ParseDiagnostics
	empty.markLastUnverifiable()
	if len(empty.Calls) != 0 {
		t.Fatalf("沒有呼叫時標記不應新增紀錄：%+v", empty.Calls)
	}
}

// TestCountSelectionDifferences 驗證 countSelectionDifferences 依兩份候選編號清單算出雙方各自多選的張數：
// 兩邊都有選的編號不算差異，次序不同不影響結果，重複的編號只算一次，nil 與空清單都視為沒有選。
func TestCountSelectionDifferences(t *testing.T) {
	cases := []struct {
		// name 是這個情境的說明，也是子測試的名稱。
		name string
		// modelIDs 是模型選中的候選編號。
		modelIDs []int
		// ruleIDs 是 SmartEditor 圖片規則選中的候選編號。
		ruleIDs []int
		// wantModelOnly 是預期「模型有選、規則沒選」的張數。
		wantModelOnly int
		// wantRuleOnly 是預期「規則有選、模型沒選」的張數。
		wantRuleOnly int
	}{
		{name: "雙方完全相同", modelIDs: []int{1, 2, 3}, ruleIDs: []int{1, 2, 3}, wantModelOnly: 0, wantRuleOnly: 0},
		{name: "模型多選一張", modelIDs: []int{1, 2, 3}, ruleIDs: []int{1, 3}, wantModelOnly: 1, wantRuleOnly: 0},
		{name: "規則多選一張", modelIDs: []int{1, 3}, ruleIDs: []int{1, 2, 3}, wantModelOnly: 0, wantRuleOnly: 1},
		{name: "雙方各自多選", modelIDs: []int{1, 2, 3}, ruleIDs: []int{2, 3, 4, 5}, wantModelOnly: 1, wantRuleOnly: 2},
		{name: "改用規則時模型清單是空的", modelIDs: nil, ruleIDs: []int{1, 3}, wantModelOnly: 0, wantRuleOnly: 2},
		{name: "規則沒有選任何一張", modelIDs: []int{4}, ruleIDs: nil, wantModelOnly: 1, wantRuleOnly: 0},
		{name: "雙方都沒有選", modelIDs: []int{}, ruleIDs: []int{}, wantModelOnly: 0, wantRuleOnly: 0},
		{name: "次序不同不影響結果", modelIDs: []int{3, 1, 2}, ruleIDs: []int{1, 2, 3}, wantModelOnly: 0, wantRuleOnly: 0},
		{name: "重複的編號只算一次", modelIDs: []int{7, 7}, ruleIDs: []int{8, 8}, wantModelOnly: 1, wantRuleOnly: 1},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			modelOnly, ruleOnly := countSelectionDifferences(testCase.modelIDs, testCase.ruleIDs)
			if modelOnly != testCase.wantModelOnly || ruleOnly != testCase.wantRuleOnly {
				t.Fatalf("差異張數不符：got=(%d, %d) want=(%d, %d)", modelOnly, ruleOnly, testCase.wantModelOnly, testCase.wantRuleOnly)
			}
		})
	}
}

// TestLogRecordsUseDocumentedFieldNames 驗證四種紀錄（API 錯誤呼叫、成功呼叫、任務合計、解析器不可用）
// 使用固定的事件名稱、欄位名稱與紀錄層級，沒有值的欄位不會輸出。
func TestLogRecordsUseDocumentedFieldNames(t *testing.T) {
	logger, logs := newCapturedLogs()
	const jobID = "00000000-0000-4000-8000-0000000000aa"
	const (
		// rejectedCallAttempts 是 API 錯誤那筆呼叫紀錄的請求次數（含重試）。
		rejectedCallAttempts = 3
		// succeededCallAttempts 是成功那筆呼叫紀錄的請求次數。
		succeededCallAttempts = 1
	)

	logModelCall(logger, jobID, ModelCallRecord{
		Number: 1, HTTPAttempts: rejectedCallAttempts, Outcome: "api_error", HTTPStatus: 401, APIErrorType: "authentication_error",
	})
	logModelCall(logger, jobID, ModelCallRecord{
		Number: 2, HTTPAttempts: succeededCallAttempts, Outcome: "success", Tokens: ModelTokens{Input: 7, Output: 6, CacheCreation: 5, CacheRead: 4},
	})
	logJobSummary(logger, jobID, "completed", ParseDiagnostics{
		Calls:            []ModelCallRecord{{Number: 1, Tokens: ModelTokens{Input: 7, Output: 6, CacheCreation: 5, CacheRead: 4}}},
		SelectionSource:  "model",
		ModelSelectedIDs: []int{1, 2, 3},
		RuleSelectedIDs:  []int{2, 3, 4, 5},
		PhotoCount:       3,
		FailedPhotoCount: 1,
		Elapsed:          2500 * time.Millisecond,
	})
	logParserUnavailable(logger, jobID, "missing_api_key", false)

	records := logs.records(t)
	if len(records) != 4 {
		t.Fatalf("應寫出四筆紀錄：got=%d\n%s", len(records), logs.text())
	}

	rejected := records[0]
	wantRejected := map[string]any{
		"event": "model_call", "job_id": jobID, "call_number": 1.0, "http_attempts": float64(rejectedCallAttempts), "outcome": "api_error",
		"http_status": 401.0, "api_error_type": "authentication_error",
		"input_tokens": 0.0, "output_tokens": 0.0, "cache_creation_input_tokens": 0.0, "cache_read_input_tokens": 0.0,
		"level": "WARN",
	}
	for key, want := range wantRejected {
		if rejected[key] != want {
			t.Errorf("API 錯誤呼叫紀錄的欄位 %q 不符：got=%v want=%v", key, rejected[key], want)
		}
	}

	succeeded := records[1]
	for key, want := range map[string]any{
		"event": "model_call", "call_number": 2.0, "http_attempts": float64(succeededCallAttempts), "outcome": "success",
		"input_tokens": 7.0, "output_tokens": 6.0, "cache_creation_input_tokens": 5.0, "cache_read_input_tokens": 4.0,
		"level": "INFO",
	} {
		if succeeded[key] != want {
			t.Errorf("成功呼叫紀錄的欄位 %q 不符：got=%v want=%v", key, succeeded[key], want)
		}
	}
	for _, key := range []string{"http_status", "api_error_type"} {
		if _, present := succeeded[key]; present {
			t.Errorf("沒有值時不應輸出欄位 %q：%v", key, succeeded)
		}
	}

	summary := records[2]
	for key, want := range map[string]any{
		"event": "job_summary", "job_id": jobID, "terminal_status": "completed",
		"photo_count": 3.0, "failed_photo_count": 1.0,
		"total_input_tokens": 7.0, "total_output_tokens": 6.0,
		"total_cache_creation_input_tokens": 5.0, "total_cache_read_input_tokens": 4.0,
		"elapsed_seconds": 2.5, "selection_source": "model",
		"model_selected_count": 3.0, "rule_selected_count": 4.0, "model_only_count": 1.0, "rule_only_count": 2.0,
	} {
		if summary[key] != want {
			t.Errorf("合計紀錄的欄位 %q 不符：got=%v want=%v", key, summary[key], want)
		}
	}

	unavailable := records[3]
	for key, want := range map[string]any{
		"event": "parser_unavailable", "job_id": jobID, "config_error": "missing_api_key", "level": "ERROR",
	} {
		if unavailable[key] != want {
			t.Errorf("解析器不可用紀錄的欄位 %q 不符：got=%v want=%v", key, unavailable[key], want)
		}
	}
}

// TestLogJobSummaryOmitsEmptySelectionSourceButAlwaysReportsCounts 驗證沒有挑選照片的任務（例如逾期或設定有誤）：
// 合計紀錄沒有 selection_source 欄位，四個張數欄位仍會輸出且為 0；紀錄不含候選編號本身（沒有清單欄位），
// 只有編號的張數與差異張數。
func TestLogJobSummaryOmitsEmptySelectionSourceButAlwaysReportsCounts(t *testing.T) {
	logger, logs := newCapturedLogs()

	logJobSummary(logger, "job", "failed", ParseDiagnostics{})
	logJobSummary(logger, "job", "completed", ParseDiagnostics{
		SelectionSource:  "heuristic_fallback",
		ModelSelectedIDs: nil,
		RuleSelectedIDs:  []int{4711, 4712},
	})

	summaries := recordsWithEvent(logs.records(t), "job_summary")
	if len(summaries) != 2 {
		t.Fatalf("應寫出兩筆合計紀錄：%s", logs.text())
	}
	requireSelectionFields(t, summaries[0], "", 0, 0, 0, 0)
	requireSelectionFields(t, summaries[1], "heuristic_fallback", 0, 2, 0, 2)
	// 編號清單本身不能出現在紀錄裡：每個欄位的值都必須是單一的文字或數字，不能是清單。
	for _, summary := range summaries {
		for key, value := range summary {
			if _, isList := value.([]any); isList {
				t.Fatalf("合計紀錄只應輸出張數，不應輸出清單欄位 %q：%v", key, summary)
			}
		}
	}
}

// TestLogModelCallReportsZeroHTTPAttempts 驗證沒有送出任何 HTTP 請求（次數為 0）時，呼叫紀錄仍會輸出 http_attempts 欄位，
// 不會因為值為 0 就省略，查詢紀錄時才能分辨「沒有請求」與「沒有這個欄位」。
func TestLogModelCallReportsZeroHTTPAttempts(t *testing.T) {
	logger, logs := newCapturedLogs()

	logModelCall(logger, "job", ModelCallRecord{Number: 1, Outcome: "transport_error"})

	records := recordsWithEvent(logs.records(t), "model_call")
	if len(records) != 1 {
		t.Fatalf("應寫出一筆呼叫紀錄：%s", logs.text())
	}
	if numberField(t, records[0], "http_attempts") != 0 {
		t.Fatalf("請求次數為 0 時仍應輸出 http_attempts 且值為 0：%v", records[0])
	}
}

// TestHTTPAttemptCounterCountsEachRequestOfOneCall 驗證計數器每經過一次 HTTP 請求就加一，
// 請求、回應與錯誤都原樣交給下一層與呼叫端，而且不同呼叫各自建立的計數器互不影響。
func TestHTTPAttemptCounterCountsEachRequestOfOneCall(t *testing.T) {
	// requestsOfOneCall 是模擬一次模型呼叫送出的請求數（1 次原本的請求加 2 次重試）。
	const requestsOfOneCall = 3
	counter, _ := newHTTPAttemptCounter()
	otherCounter, _ := newHTTPAttemptCounter()
	if counter.count() != 0 {
		t.Fatalf("尚未送出請求時次數應為 0：%d", counter.count())
	}

	wantResponse := &http.Response{StatusCode: http.StatusOK}
	wantErr := errors.New("連線被重設")
	request, err := http.NewRequest(http.MethodPost, "https://api.example.test/v1/messages", nil)
	if err != nil {
		t.Fatalf("建立測試請求失敗：%v", err)
	}
	for attempt := 1; attempt <= requestsOfOneCall; attempt++ {
		next := func(got *http.Request) (*http.Response, error) {
			if got != request {
				t.Fatalf("middleware 不應替換請求：%p vs %p", got, request)
			}
			// 前兩次模擬連線失敗，最後一次成功，確認計數不受結果影響。
			if attempt < requestsOfOneCall {
				return nil, wantErr
			}
			return wantResponse, nil
		}
		response, failure := counter.middleware(request, next)
		if attempt < requestsOfOneCall && (response != nil || failure != wantErr) {
			t.Fatalf("第 %d 次的錯誤應原樣回傳：response=%v err=%v", attempt, response, failure)
		}
		if attempt == requestsOfOneCall && (response != wantResponse || failure != nil) {
			t.Fatalf("最後一次的回應應原樣回傳：response=%v err=%v", response, failure)
		}
		if counter.count() != attempt {
			t.Fatalf("經過第 %d 次請求後次數應為 %d：got=%d", attempt, attempt, counter.count())
		}
	}
	if otherCounter.count() != 0 {
		t.Fatalf("另一次呼叫的計數器不應被累加：%d", otherCounter.count())
	}
}

// TestLogFunctionsIgnoreMissingLogger 驗證沒有提供 logger（nil）時，各個寫紀錄的函式直接略過，不會出錯。
func TestLogFunctionsIgnoreMissingLogger(t *testing.T) {
	logModelCall(nil, "job", ModelCallRecord{Number: 1, Outcome: "success"})
	logJobSummary(nil, "job", "completed", ParseDiagnostics{})
	logParserUnavailable(nil, "job", "unknown", false)
}

// TestWorkerRecordsOneModelCallAndOneSummaryForCompletedJob 驗證任務完成時，worker 寫出一筆模型呼叫紀錄加一筆合計，
// token 與模型呼叫紀錄一致，且紀錄不含金鑰、照片網址、文章 HTML 或模型輸出文字。
// spectra-scenario: backend-ai-photo-parser / Record token usage for a completed job
func TestWorkerRecordsOneModelCallAndOneSummaryForCompletedJob(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	canonicalURL, articleResponses, imageResponses, wantURLs := twoPhotoArticle(t, "fixture-user", "225000000001")
	if canonicalURL != pending.BlogURL {
		t.Fatalf("測試文章網址應與任務 fixture 相同：%s vs %s", canonicalURL, pending.BlogURL)
	}
	answer := fakeAnthropicAnswerReply(t, fakeCorrectAnswer, fakeAnthropicUsage{input: 2500, output: 8, cacheCreation: 50, cacheRead: 700})
	server := newFakeAnthropicServer(t, func(int, []byte) fakeAnthropicReply { return answer })
	store := newMemoryJobStore()
	store.Seed(pending)
	logger, logs := newCapturedLogs()
	worker := NewWorker(store, newRealClientParser(t, server.URL, articleResponses, imageResponses),
		fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}, WithWorkerLogger(logger))

	if err := worker.Handle(context.Background(), WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: pending.JobID}); err != nil {
		t.Fatalf("worker 應完成事件：%v", err)
	}
	job, _, err := store.Get(context.Background(), pending.JobID)
	if err != nil || job.Status != jobStatusCompleted || job.Result == nil || !reflect.DeepEqual(job.Result.ImageURLs, wantURLs) {
		t.Fatalf("任務應以 Go 驗證的網址完成：job=%+v err=%v", job, err)
	}

	records := logs.records(t)
	if len(records) != 2 {
		t.Fatalf("應有一筆呼叫紀錄與一筆合計紀錄：got=%d\n%s", len(records), logs.text())
	}
	for _, record := range records {
		if record["job_id"] != pending.JobID {
			t.Fatalf("每筆紀錄都應帶任務 ID：%v", record)
		}
	}
	call := records[0]
	if call["event"] != "model_call" || call["outcome"] != "success" {
		t.Fatalf("第 1 筆應是成功的呼叫紀錄：%v", call)
	}
	for key, want := range map[string]float64{
		"call_number": 1, "http_attempts": 1,
		"input_tokens": 2500, "output_tokens": 8, "cache_creation_input_tokens": 50, "cache_read_input_tokens": 700,
	} {
		if numberField(t, call, key) != want {
			t.Fatalf("呼叫紀錄的 %s 不符：got=%v want=%v", key, call[key], want)
		}
	}

	summary := requireOneSummary(t, logs, pending.JobID, "completed")
	if records[1]["event"] != "job_summary" {
		t.Fatalf("合計紀錄應在呼叫紀錄之後：%v", records)
	}
	// 只有一次模型呼叫，所以合計等於這一次的用量。
	for key, want := range map[string]float64{
		"total_input_tokens": 2500, "total_output_tokens": 8,
		"total_cache_creation_input_tokens": 50, "total_cache_read_input_tokens": 700,
		"photo_count": 2, "failed_photo_count": 0,
	} {
		if numberField(t, summary, key) != want {
			t.Fatalf("合計紀錄的 %s 不符：got=%v want=%v", key, summary[key], want)
		}
	}
	// 模型的呼叫成功，挑選來源是模型；兩張照片都是 se-image-resource，模型與規則都選中這兩張，沒有差異。
	requireSelectionFields(t, summary, wantSelectionSourceModel, 2, 2, 0, 0)
	if numberField(t, summary, "elapsed_seconds") < 0 {
		t.Fatalf("解析耗時不可為負：%v", summary)
	}
	// 紀錄不可含金鑰、照片網址、文章 HTML 或模型輸出文字。
	requireNoSecretsInLogs(t, logs, fakeAnthropicTestKey, "postfiles.pstatic.net", "https://", "se-main-container", "photo_ids")
}

// TestWorkerRecordsHTTPAttemptsIncludingSDKRetries 驗證模型呼叫的第一個 HTTP 請求回 529、SDK 重試後成功時，
// 任務照常完成，唯一一筆呼叫紀錄的 http_attempts 為 2（含重試）；整個過程伺服器共收到 2 次請求。
// spectra-scenario: backend-ai-photo-parser / Record retried model requests
func TestWorkerRecordsHTTPAttemptsIncludingSDKRetries(t *testing.T) {
	const (
		// wantRetriedCallAttempts 是模型呼叫預期的請求次數：1 次回 529 的請求，加上 1 次重試成功。
		wantRetriedCallAttempts = 2
		// wantServerRequests 是本機伺服器預期收到的請求總數，等於模型呼叫的請求次數。
		wantServerRequests = 2
	)
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	canonicalURL, articleResponses, imageResponses, wantURLs := twoPhotoArticle(t, "fixture-user", "225000000001")
	if canonicalURL != pending.BlogURL {
		t.Fatalf("測試文章網址應與任務 fixture 相同：%s vs %s", canonicalURL, pending.BlogURL)
	}
	overloaded := fakeAnthropicErrorReply(t, 529, "overloaded_error", "Overloaded", map[string]string{fakeRetryAfterMsHeader: "0"})
	answer := fakeAnthropicAnswerReply(t, fakeCorrectAnswer, fakeAnthropicUsage{input: 200, output: 20})
	server := newFakeAnthropicServer(t, func(attempt int, _ []byte) fakeAnthropicReply {
		if attempt == 1 {
			return overloaded
		}
		return answer
	})
	store := newMemoryJobStore()
	store.Seed(pending)
	logger, logs := newCapturedLogs()
	worker := NewWorker(store, newRealClientParser(t, server.URL, articleResponses, imageResponses),
		fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}, WithWorkerLogger(logger))

	if err := worker.Handle(context.Background(), WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: pending.JobID}); err != nil {
		t.Fatalf("worker 應完成事件：%v", err)
	}
	job, _, err := store.Get(context.Background(), pending.JobID)
	if err != nil || job.Status != jobStatusCompleted || job.Result == nil || !reflect.DeepEqual(job.Result.ImageURLs, wantURLs) {
		t.Fatalf("重試成功後任務應以 Go 驗證的網址完成：job=%+v err=%v", job, err)
	}
	if got := len(server.requestBodies()); got != wantServerRequests {
		t.Fatalf("伺服器應收到 %d 次請求：got=%d", wantServerRequests, got)
	}

	calls := recordsWithEvent(logs.records(t), "model_call")
	if len(calls) != 1 {
		t.Fatalf("每篇只應有一筆呼叫紀錄：%s", logs.text())
	}
	if calls[0]["outcome"] != "success" || numberField(t, calls[0], "call_number") != 1 {
		t.Fatalf("應是序號 1 的成功呼叫紀錄：%v", calls[0])
	}
	if got := numberField(t, calls[0], "http_attempts"); got != wantRetriedCallAttempts {
		t.Fatalf("呼叫紀錄的 http_attempts 不符：got=%v want=%v", got, wantRetriedCallAttempts)
	}
	requireNoSecretsInLogs(t, logs, fakeAnthropicTestKey)
}

// TestWorkerWritesNoModelCallRecordWhenArticleCannotBeRead 驗證文章讀不到時，worker 把任務保存為 failed 並帶白話的讀取失敗說明，
// 模型沒有被呼叫（伺服器沒收到任何請求），紀錄裡沒有模型呼叫紀錄，只有一筆合計紀錄，token 為 0。
// spectra-scenario: backend-ai-photo-parser / Skip the model for an unreadable article
func TestWorkerWritesNoModelCallRecordWhenArticleCannotBeRead(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	canonicalURL, articleResponses := articleWithoutFrame(t, "fixture-user", "225000000001", "", http.StatusNotFound)
	if canonicalURL != pending.BlogURL {
		t.Fatalf("測試文章網址應與任務 fixture 相同：%s vs %s", canonicalURL, pending.BlogURL)
	}
	answer := fakeAnthropicAnswerReply(t, fakeCorrectAnswer, fakeAnthropicUsage{input: 1, output: 1})
	server := newFakeAnthropicServer(t, func(int, []byte) fakeAnthropicReply { return answer })
	store := newMemoryJobStore()
	store.Seed(pending)
	logger, logs := newCapturedLogs()
	worker := NewWorker(store, newRealClientParser(t, server.URL, articleResponses, map[string]parserHTTPResponse{}),
		fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}, WithWorkerLogger(logger))

	if err := worker.Handle(context.Background(), WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: pending.JobID}); err != nil {
		t.Fatalf("文章讀不到時 worker 應保存 failed 並完成事件：%v", err)
	}
	job, _, err := store.Get(context.Background(), pending.JobID)
	if err != nil || job.Status != jobStatusFailed || job.Result == nil {
		t.Fatalf("任務應為 failed：job=%+v err=%v", job, err)
	}
	// 讀不到文章時，任務只保存這個分類的固定說明
	const wantUserMessage = "無法讀取這篇文章，請確認網址是否正確，或稍後再試。"
	if !reflect.DeepEqual(job.Result.Errors, []string{wantUserMessage}) || len(job.Result.ImageURLs) != 0 {
		t.Fatalf("任務應帶白話的讀取失敗說明且不含照片：%+v", job.Result)
	}
	if got := len(server.requestBodies()); got != 0 {
		t.Fatalf("文章讀不到時不得呼叫模型：requests=%d", got)
	}
	if calls := recordsWithEvent(logs.records(t), "model_call"); len(calls) != 0 {
		t.Fatalf("沒有呼叫模型就不該有模型呼叫紀錄：%v", calls)
	}
	summary := requireOneSummary(t, logs, pending.JobID, "failed")
	if numberField(t, summary, "total_input_tokens") != 0 || numberField(t, summary, "total_output_tokens") != 0 {
		t.Fatalf("沒有模型呼叫就沒有 token 用量：%v", summary)
	}
}

// TestWorkerRecordsRejectedModelCallWithoutLeakingAPIKey 驗證模型 API 拒絕（401）時，worker 改用 SmartEditor 圖片規則，
// 任務仍以 Go 驗證的網址完成；紀錄寫下 api_error 的狀態碼與類型；即使上游錯誤訊息帶回金鑰原文，
// 金鑰也不會進入紀錄或任務結果。
// spectra-scenario: backend-ai-photo-parser / Record the cause of a rejected model call
func TestWorkerRecordsRejectedModelCallWithoutLeakingAPIKey(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	canonicalURL, articleResponses, imageResponses, wantURLs := twoPhotoArticle(t, "fixture-user", "225000000001")
	if canonicalURL != pending.BlogURL {
		t.Fatalf("測試文章網址應與任務 fixture 相同：%s vs %s", canonicalURL, pending.BlogURL)
	}
	// 模擬異常的上游錯誤訊息把金鑰原文帶回來：紀錄與任務結果都不能出現它。
	rejected := fakeAnthropicErrorReply(t, 401, "authentication_error", "invalid x-api-key: "+fakeAnthropicTestKey, nil)
	server := newFakeAnthropicServer(t, func(int, []byte) fakeAnthropicReply { return rejected })
	store := newMemoryJobStore()
	store.Seed(pending)
	logger, logs := newCapturedLogs()
	worker := NewWorker(store, newRealClientParser(t, server.URL, articleResponses, imageResponses),
		fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}, WithWorkerLogger(logger))

	if err := worker.Handle(context.Background(), WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: pending.JobID}); err != nil {
		t.Fatalf("模型拒絕時 worker 應改用規則並完成事件：%v", err)
	}
	job, _, err := store.Get(context.Background(), pending.JobID)
	if err != nil || job.Status != jobStatusCompleted || job.Result == nil || !reflect.DeepEqual(job.Result.ImageURLs, wantURLs) || len(job.Result.Errors) != 0 {
		t.Fatalf("改用規則後任務應以 Go 驗證的網址完成：job=%+v err=%v", job, err)
	}
	storedJob, err := json.Marshal(job)
	if err != nil || strings.Contains(string(storedJob), fakeAnthropicTestKey) {
		t.Fatalf("保存的任務不可含金鑰：err=%v", err)
	}

	calls := recordsWithEvent(logs.records(t), "model_call")
	if len(calls) != 1 {
		t.Fatalf("只應有一筆呼叫紀錄：%v", calls)
	}
	call := calls[0]
	if call["job_id"] != pending.JobID || call["outcome"] != "api_error" || call["call_number"] != 1.0 ||
		call["http_status"] != 401.0 || call["api_error_type"] != "authentication_error" {
		t.Fatalf("呼叫紀錄應含 api_error、狀態碼 401 與錯誤類型：%v", call)
	}
	if call["http_attempts"] != 1.0 {
		t.Fatalf("401 不重試，呼叫紀錄的請求次數應為 1：%v", call)
	}
	summary := requireOneSummary(t, logs, pending.JobID, "completed")
	if numberField(t, summary, "total_input_tokens") != 0 || numberField(t, summary, "total_output_tokens") != 0 {
		t.Fatalf("被拒絕的呼叫沒有 token 用量：%v", summary)
	}
	// 模型被拒絕後改用規則：挑選來源是 heuristic_fallback；模型沒有給出可用回答，所以模型選中 0 張，
	// 規則選中兩張，兩張都算「規則有選、模型沒選」。
	requireSelectionFields(t, summary, wantSelectionSourceFallback, 0, 2, 0, 2)
	requireNoSecretsInLogs(t, logs, fakeAnthropicTestKey, "x-api-key")
}

// TestWorkerSummaryReportsParserObservationsForFailedJob 驗證解析失敗的任務仍會寫出模型呼叫的紀錄（無法使用的回應為 warn），
// 以及帶有照片數、耗時與 token 合計的任務合計紀錄。
func TestWorkerSummaryReportsParserObservationsForFailedJob(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	store := newMemoryJobStore()
	store.Seed(pending)
	parser := &stateTestParser{
		err: errNoVerifiedPhotos,
		diagnostics: ParseDiagnostics{
			Calls: []ModelCallRecord{
				{Number: 1, Outcome: "unverifiable", Tokens: ModelTokens{Input: 1300, Output: 40, CacheCreation: 12, CacheRead: 14}},
			},
			PhotoCount:       0,
			FailedPhotoCount: 3,
			Elapsed:          2500 * time.Millisecond,
		},
	}
	logger, logs := newCapturedLogs()
	worker := NewWorker(store, parser, fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}, WithWorkerLogger(logger))

	if err := worker.Handle(context.Background(), WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: pending.JobID}); err != nil {
		t.Fatalf("解析失敗應保存 failed 並完成事件：%v", err)
	}
	calls := recordsWithEvent(logs.records(t), "model_call")
	if len(calls) != 1 || calls[0]["outcome"] != "unverifiable" || calls[0]["level"] != "WARN" {
		t.Fatalf("應寫出一筆呼叫紀錄，無法使用的回應為 warn：%v", calls)
	}
	summary := requireOneSummary(t, logs, pending.JobID, "failed")
	for key, want := range map[string]float64{
		"photo_count": 0, "failed_photo_count": 3, "elapsed_seconds": 2.5,
		"total_input_tokens": 1300, "total_output_tokens": 40,
		"total_cache_creation_input_tokens": 12, "total_cache_read_input_tokens": 14,
	} {
		if numberField(t, summary, key) != want {
			t.Fatalf("合計紀錄的 %s 不符：got=%v want=%v", key, summary[key], want)
		}
	}
}

// TestWorkerLogsSummaryForJobExpiredBeforeParsing 驗證任務在開始解析前就已逾期時不會啟動解析，
// 仍會寫一筆合計紀錄，且沒有模型呼叫與 token 用量。
func TestWorkerLogsSummaryForJobExpiredBeforeParsing(t *testing.T) {
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	pending.ExpiresAt = pending.CreatedAt + 30
	store := newMemoryJobStore()
	store.Seed(pending)
	parser := &countingParser{}
	logger, logs := newCapturedLogs()
	worker := NewWorker(store, parser, fixedClock{now: time.Unix(pending.ExpiresAt, 0).UTC()}, WithWorkerLogger(logger))

	if err := worker.Handle(context.Background(), WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: pending.JobID}); err != nil || parser.calls.Load() != 0 {
		t.Fatalf("逾期任務不應啟動解析：err=%v calls=%d", err, parser.calls.Load())
	}
	summary := requireOneSummary(t, logs, pending.JobID, "failed")
	if numberField(t, summary, "total_input_tokens") != 0 || len(recordsWithEvent(logs.records(t), "model_call")) != 0 {
		t.Fatalf("沒有解析就不會有模型呼叫與用量：%s", logs.text())
	}
}

// differenceArticle 準備一篇有 candidateCount 張候選照片的 SmartEditor 文章，每一張都能通過驗證。
// 只有 modelOnlyPosition 那一張（從 1 起算）的 class 不是 se-image-resource，所以 SmartEditor 圖片規則不會選它；
// 其餘照片的 class 都是 se-image-resource。
// 回傳文章網址、文章與圖片的假回應，以及全部照片預期發布的 w3840 網址（依文章順序）。
func differenceArticle(t *testing.T, blogID, logNo string, candidateCount, modelOnlyPosition int) (string, map[string]parserHTTPResponse, map[string]parserHTTPResponse, []string) {
	t.Helper()
	var body strings.Builder
	body.WriteString(`<html><body><div class="se-main-container"><p>這篇文章有很多張照片。</p>`)
	imageResponses := map[string]parserHTTPResponse{}
	wantURLs := make([]string, 0, candidateCount)
	for position := 1; position <= candidateCount; position++ {
		name := fmt.Sprintf("diff-%02d", position)
		source := parserImageURL("article/"+name+".jpg", "w400", name)
		high := parserImageURL("article/"+name+".jpg", "w3840", name)
		class := "se-image-resource"
		if position == modelOnlyPosition {
			class = "se-sticker-image"
		}
		imageResponses[source] = parserImageResponse(2, 2)
		imageResponses[high] = parserImageResponse(4, 4)
		wantURLs = append(wantURLs, high)
		body.WriteString(photoTag(class, source))
	}
	body.WriteString(`</div></body></html>`)
	canonicalURL, _, articleResponses := articleWithFrame(t, blogID, logNo, body.String())
	return canonicalURL, articleResponses, imageResponses, wantURLs
}

// TestWorkerRecordsSelectionSourceAndDifferences 驗證模型選了 23 張候選、其中 1 張不符合 SmartEditor 圖片規則時，
// worker 以完整流程完成任務（23 張照片都經 Go 驗證後發布），任務合計紀錄寫出挑選來源 model、
// 模型選中 23 張、規則選中 22 張、模型多選 1 張、規則多選 0 張；紀錄不含照片網址與模型輸出文字。
// spectra-scenario: backend-ai-photo-parser / Record the selection source and differences
func TestWorkerRecordsSelectionSourceAndDifferences(t *testing.T) {
	const (
		// candidateCount 是文章裡候選照片的張數，模型全部選中。
		candidateCount = 23
		// modelOnlyPosition 是 class 不是 se-image-resource 的那一張的位置（從 1 起算）：模型選了它，規則沒有選。
		modelOnlyPosition = 12
		// wantModelSelected 是預期的模型選中張數。
		wantModelSelected = 23
		// wantRuleSelected 是預期的規則選中張數：23 張候選扣掉規則不選的那 1 張。
		wantRuleSelected = 22
		// wantModelOnly 是預期的模型多選張數：模型選了、規則沒選的那 1 張。
		wantModelOnly = 1
		// wantRuleOnly 是預期的規則多選張數：規則選中的 22 張，模型全都選了。
		wantRuleOnly = 0
	)
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	canonicalURL, articleResponses, imageResponses, wantURLs := differenceArticle(t, "fixture-user", "225000000001", candidateCount, modelOnlyPosition)
	if canonicalURL != pending.BlogURL {
		t.Fatalf("測試文章網址應與任務 fixture 相同：%s vs %s", canonicalURL, pending.BlogURL)
	}
	// 模型回答全部 23 個候選編號。
	allIDs := make([]int, 0, candidateCount)
	for id := 1; id <= candidateCount; id++ {
		allIDs = append(allIDs, id)
	}
	answer := fakeAnthropicAnswerReply(t, selectionAnswer(allIDs...), fakeAnthropicUsage{input: 4000, output: 90})
	server := newFakeAnthropicServer(t, func(int, []byte) fakeAnthropicReply { return answer })
	store := newMemoryJobStore()
	store.Seed(pending)
	logger, logs := newCapturedLogs()
	worker := NewWorker(store, newRealClientParser(t, server.URL, articleResponses, imageResponses),
		fixedClock{now: time.Unix(pending.CreatedAt+30, 0).UTC()}, WithWorkerLogger(logger))

	if err := worker.Handle(context.Background(), WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: pending.JobID}); err != nil {
		t.Fatalf("worker 應完成事件：%v", err)
	}
	job, _, err := store.Get(context.Background(), pending.JobID)
	if err != nil || job.Status != jobStatusCompleted || job.Result == nil || !reflect.DeepEqual(job.Result.ImageURLs, wantURLs) {
		t.Fatalf("任務應以 Go 驗證的 23 張網址完成：job=%+v err=%v", job, err)
	}

	summary := requireOneSummary(t, logs, pending.JobID, "completed")
	requireSelectionFields(t, summary, wantSelectionSourceModel, wantModelSelected, wantRuleSelected, wantModelOnly, wantRuleOnly)
	if numberField(t, summary, "photo_count") != candidateCount || numberField(t, summary, "failed_photo_count") != 0 {
		t.Fatalf("23 張照片都應通過驗證：%v", summary)
	}
	requireNoSecretsInLogs(t, logs, fakeAnthropicTestKey, "postfiles.pstatic.net", "https://", "photo_ids")
}

// requireSelectionIDs 確認診斷資料中的挑選來源，以及模型與規則各自選中的候選編號（空清單與 nil 視為相同）。
func requireSelectionIDs(t *testing.T, diagnostics ParseDiagnostics, wantSource string, wantModelIDs, wantRuleIDs []int) {
	t.Helper()
	if diagnostics.SelectionSource != wantSource {
		t.Fatalf("挑選來源不符：got=%q want=%q", diagnostics.SelectionSource, wantSource)
	}
	if !slices.Equal(diagnostics.ModelSelectedIDs, wantModelIDs) {
		t.Fatalf("模型選中的候選編號不符：got=%v want=%v", diagnostics.ModelSelectedIDs, wantModelIDs)
	}
	if !slices.Equal(diagnostics.RuleSelectedIDs, wantRuleIDs) {
		t.Fatalf("規則選中的候選編號不符：got=%v want=%v", diagnostics.RuleSelectedIDs, wantRuleIDs)
	}
}

// TestParserRecordsCandidateNumbersSelectedByModelAndRule 驗證解析器在各種挑選情況下，把模型與 SmartEditor 圖片規則
// 各自選中的候選編號寫進診斷資料：模型的回答可用時兩邊都記；改用規則（呼叫失敗、回應無法使用、空答案與規則不一致、
// 候選過多）時只記規則、模型清單是空的；沒有候選照片時兩邊都是空的，也沒有挑選來源。
func TestParserRecordsCandidateNumbersSelectedByModelAndRule(t *testing.T) {
	t.Run("the model selects one more photo than the rule", func(t *testing.T) {
		article := newSelectionArticle(t, "diag-blog", "224238392401", "_photoImage")
		parser, _, _, _ := newParserTestHarness(selectionAnswer(1, 3), article.articleResponses, article.imageResponses)

		_, diagnostics, err := parser.Parse(context.Background(), article.canonicalURL)
		if err != nil {
			t.Fatalf("應完成解析：%v", err)
		}
		requireSelectionIDs(t, diagnostics, "model", []int{1, 3}, []int{1})
	})

	t.Run("the model and the rule select the same photos", func(t *testing.T) {
		article := newSelectionArticle(t, "diag-blog", "224238392402", "se-image-resource")
		parser, _, _, _ := newParserTestHarness(selectionAnswer(1, 3), article.articleResponses, article.imageResponses)

		_, diagnostics, err := parser.Parse(context.Background(), article.canonicalURL)
		if err != nil {
			t.Fatalf("應完成解析：%v", err)
		}
		requireSelectionIDs(t, diagnostics, "model", []int{1, 3}, []int{1, 3})
	})

	t.Run("the model response is unusable", func(t *testing.T) {
		article := newSelectionArticle(t, "diag-blog", "224238392403", "se-image-resource")
		parser, _, _, _ := newParserTestHarness(`{"photo_ids":[1,9]}`, article.articleResponses, article.imageResponses)

		_, diagnostics, err := parser.Parse(context.Background(), article.canonicalURL)
		if err != nil {
			t.Fatalf("回應無法使用時應改用規則完成解析：%v", err)
		}
		requireSelectionIDs(t, diagnostics, "heuristic_fallback", nil, []int{1, 3})
	})

	t.Run("the model call fails", func(t *testing.T) {
		article := newSelectionArticle(t, "diag-blog", "224238392404", "se-image-resource")
		parser, messages, _, _ := newParserTestHarness("", article.articleResponses, article.imageResponses)
		messages.err = errors.New("連線被重設")

		_, diagnostics, err := parser.Parse(context.Background(), article.canonicalURL)
		if err != nil {
			t.Fatalf("模型呼叫失敗時應改用規則完成解析：%v", err)
		}
		requireSelectionIDs(t, diagnostics, "heuristic_fallback", nil, []int{1, 3})
	})

	t.Run("the model selects nothing and the rule selects nothing either", func(t *testing.T) {
		sticker := parserImageURL("sticker/diag-emoji.png", "w100", "diag-emoji")
		body := `<html><body><div class="se-main-container"><p>본문입니다.</p>` + photoTag("se-sticker-image", sticker) + `</div></body></html>`
		canonicalURL, _, articleResponses := articleWithFrame(t, "diag-blog", "224238392405", body)
		parser, _, _, _ := newParserTestHarness(selectionAnswer(), articleResponses, map[string]parserHTTPResponse{})

		_, diagnostics, err := parser.Parse(context.Background(), canonicalURL)
		if err != nil {
			t.Fatalf("雙方都認為沒有正文照片時應以空陣列完成：%v", err)
		}
		requireSelectionIDs(t, diagnostics, "model", nil, nil)
	})

	t.Run("the model selects nothing but the rule selects photos", func(t *testing.T) {
		article := newSelectionArticle(t, "diag-blog", "224238392406", "se-image-resource")
		parser, _, _, _ := newParserTestHarness(selectionAnswer(), article.articleResponses, article.imageResponses)

		_, diagnostics, err := parser.Parse(context.Background(), article.canonicalURL)
		if err != nil {
			t.Fatalf("空答案與規則不一致時應改用規則完成解析：%v", err)
		}
		requireSelectionIDs(t, diagnostics, "heuristic_fallback", nil, []int{1, 3})
	})

	t.Run("there are too many candidates for the model", func(t *testing.T) {
		// candidateCountAboveLimit 是比候選數量上限（200 張）多一張的候選數；規則選中第 1 張與最後一張。
		const candidateCountAboveLimit = 201
		canonicalURL, articleResponses, imageResponses, _ := manyPhotoArticle(t, "224238392407", candidateCountAboveLimit, 1, candidateCountAboveLimit)
		parser, messages, _, _ := newParserTestHarness(selectionAnswer(1), articleResponses, imageResponses)

		_, diagnostics, err := parser.Parse(context.Background(), canonicalURL)
		if err != nil {
			t.Fatalf("候選過多時應直接用規則完成解析：%v", err)
		}
		if len(messages.calls) != 0 {
			t.Fatalf("候選過多時不應呼叫模型：calls=%d", len(messages.calls))
		}
		requireSelectionIDs(t, diagnostics, "heuristic_fallback", nil, []int{1, 201})
	})

	t.Run("the article has no candidate", func(t *testing.T) {
		body := `<html><body><div class="se-main-container"><p>這篇文章沒有照片。</p></div></body></html>`
		canonicalURL, _, articleResponses := articleWithFrame(t, "diag-blog", "224238392408", body)
		parser, messages, _, _ := newParserTestHarness(selectionAnswer(), articleResponses, map[string]parserHTTPResponse{})

		_, diagnostics, err := parser.Parse(context.Background(), canonicalURL)
		if err != nil {
			t.Fatalf("沒有候選照片時應以空陣列完成：%v", err)
		}
		if len(messages.calls) != 0 {
			t.Fatalf("沒有候選照片時不應呼叫模型：calls=%d", len(messages.calls))
		}
		requireSelectionIDs(t, diagnostics, "", nil, nil)
	})
}
