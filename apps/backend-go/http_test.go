package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"
)

// 規格與設計規定的使用者說明文字。測試獨立保存這些字串，不引用正式程式的常數，正式文字被改動時測試才會發現落差。
const (
	// wantRejectedArticleURLMessage 是規格範例「Show a rejected article URL message」規定的 400 說明文字。
	wantRejectedArticleURLMessage = "請貼上單篇 Naver 部落格文章的網址。"
	// wantConflictOtherJobMessage 是同一把請求鍵已綁定其他任務時 (409) 預期的說明文字。
	wantConflictOtherJobMessage = "這次送出與先前的請求衝突，請重新送出一次。"
	// wantRequestFormatMessage 是請求的整體格式無法處理時 (400) 預期的說明文字。
	wantRequestFormatMessage = "這次送出的內容無法處理，請重新整理頁面後再試一次。"
	// wantRouteNotFoundMessage 是請求路徑不對時 (404) 預期的說明文字。
	wantRouteNotFoundMessage = "找不到要求的服務，請重新整理頁面後再試一次。"
	// wantMethodNotAllowedMessage 是請求方法不對時 (405) 預期的說明文字。
	wantMethodNotAllowedMessage = "這個操作目前不支援，請重新整理頁面後再試一次。"
)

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
