package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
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
		// readiness 依測試用的任務服務替身，組出提交入口使用的解析器就緒檢查物件；回傳 nil 代表沒有檢查物件。
		readiness func(jobService JobServiceClient) ParserReadiness
	}{
		{name: "no readiness check", readiness: func(JobServiceClient) ParserReadiness { return nil }},
		{name: "typed nil readiness check", readiness: func(JobServiceClient) ParserReadiness { return missingWorker }},
		{name: "readiness check reports not ready", readiness: func(JobServiceClient) ParserReadiness { return stubParserReadiness(false) }},
		{name: "worker without parser", readiness: func(jobService JobServiceClient) ParserReadiness {
			return NewWorker(jobService, nil, clock)
		}},
		{name: "worker whose parser setup failed", readiness: func(jobService JobServiceClient) ParserReadiness {
			return workerWithProductionParser(jobService, clock, nil, errors.New("缺少 AI 設定"))
		}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			// 提交入口與 worker 共用同一個任務服務替身，正式環境也是同一個客戶端。
			jobService := newFakeJobService(t)
			dispatcher := &fakeDispatcher{}
			submitter := NewSubmitter(jobService, dispatcher, testCase.readiness(jobService))

			response := submitter.Handle(makeLambdaContext("arn:aws:lambda:us-east-1:123456789012:function:agent-parser:staging"), makeAPIGatewayRequest(pending.JobID, pending.BlogURL))
			if response.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("解析器尚未就緒時預期回覆 503，實際為 %d：%s", response.StatusCode, response.Body)
			}
			body := decodeAPIResponse(t, response)
			if body.Error != wantServiceBusyMessage || body.JobID != "" || body.Status != "" {
				t.Fatalf("503 回應只應帶白話的錯誤說明，不可帶任務資料：%+v", body)
			}
			if jobService.CallCount() != 0 || dispatcher.CallCount() != 0 {
				t.Fatalf("解析器尚未就緒時不應呼叫任務服務或派送：任務服務呼叫=%d 派送=%d", jobService.CallCount(), dispatcher.CallCount())
			}
		})
	}
}

// TestSubmitRoutesCleanAndMatchingStagePathsButRejectsOtherPrefixes 驗證路徑處理：沒有前綴、或前綴剛好等於 stage 名稱時受理，
// 其他前綴回 404，不呼叫任務服務也不派送。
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
			harness := newSubmissionHarness(t)
			harness.jobService.createReplies = []createReply{createdReply(true, JobSubmissionNextDispatch, expected)}
			harness.jobService.confirmDispatchReplies = []dispatchReply{dispatchOutcomeReply(JobSubmissionNextAccepted, fixtures["claimed"])}
			request := makeAPIGatewayRequest(expected.JobID, expected.BlogURL)
			request.RawPath = testCase.rawPath
			request.RequestContext.Stage = testCase.stage

			response := harness.submitter.Handle(makeLambdaContext(functionARN), request)
			if response.StatusCode != testCase.wantStatus {
				t.Fatalf("路徑 %q 預期回覆 %d，實際為 %d：%s", testCase.rawPath, testCase.wantStatus, response.StatusCode, response.Body)
			}

			if testCase.wantStatus == http.StatusAccepted {
				body := decodeAPIResponse(t, response)
				if body.JobID != expected.JobID || len(harness.jobService.CallsOf(JobServiceOperationCreate)) != 1 || harness.dispatcher.CallCount() != 1 {
					t.Fatalf("合法路徑未進入 AI 提交：回應=%+v 任務服務呼叫=%v 派送=%d", body, harness.jobService.Operations(), harness.dispatcher.CallCount())
				}
				return
			}

			if harness.jobService.CallCount() != 0 || harness.dispatcher.CallCount() != 0 {
				t.Fatalf("不匹配的 stage 前綴不應呼叫任務服務或派送：任務服務呼叫=%d 派送=%d", harness.jobService.CallCount(), harness.dispatcher.CallCount())
			}
		})
	}
}

// TestSubmitAcceptsAgentRouteUnderStageNamedAPI 驗證 API Gateway 的 stage 取名為 api 時的路徑處理：
// 提交入口先拿原始路徑和 /api/photos/agent 直接比對，所以 /api/photos/agent 不會被誤當成 stage 前綴而裁掉；
// 帶著 stage 前綴的 /api/api/photos/agent 也受理；/photos/agent 兩種都不是，回 404。
// 受理的路徑只呼叫任務服務的 create 與 confirm_dispatch 並派送一次；404 不呼叫任務服務也不派送。
// spectra-scenario: backend-ai-photo-parser / Accept the AI route under a stage named api
// spectra-scenario: backend-ai-photo-parser / Accept the AI route under a stage named api / raw paths under the stage `api`
func TestSubmitAcceptsAgentRouteUnderStageNamedAPI(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	expected := fixtures["new_pending"]
	functionARN := "arn:aws:lambda:us-east-1:123456789012:function:agent-parser:api"
	cases := []struct {
		// name 是子測試名稱，說明這個案例的路徑寫法。
		name string
		// rawPath 是請求的 RawPath；stage 都是 api。
		rawPath string
		// wantStatus 是預期的 HTTP 回應狀態碼。
		wantStatus int
	}{
		{name: "route without the stage prefix", rawPath: "/api/photos/agent", wantStatus: http.StatusAccepted},
		{name: "route with the stage prefix", rawPath: "/api/api/photos/agent", wantStatus: http.StatusAccepted},
		{name: "neither the route nor the route with the stage prefix", rawPath: "/photos/agent", wantStatus: http.StatusNotFound},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			harness := newSubmissionHarness(t)
			harness.jobService.createReplies = []createReply{createdReply(true, JobSubmissionNextDispatch, expected)}
			harness.jobService.confirmDispatchReplies = []dispatchReply{dispatchOutcomeReply(JobSubmissionNextAccepted, fixtures["claimed"])}
			request := makeAPIGatewayRequest(expected.JobID, expected.BlogURL)
			request.RawPath = testCase.rawPath
			request.RequestContext.Stage = "api"

			response := harness.submitter.Handle(makeLambdaContext(functionARN), request)

			if testCase.wantStatus == http.StatusAccepted {
				requireAcceptedBody(t, response, expected.JobID)
				requireOperations(t, harness.jobService, JobServiceOperationCreate, JobServiceOperationConfirmDispatch)
				if len(harness.jobService.CallsOf(JobServiceOperationCreate)) != 1 || harness.dispatcher.CallCount() != 1 {
					t.Fatalf("路徑 %q 應受理並只呼叫一次 create、只派送一次：任務服務呼叫=%v 派送=%d", testCase.rawPath, harness.jobService.Operations(), harness.dispatcher.CallCount())
				}
				return
			}

			requireErrorBody(t, response, testCase.wantStatus, wantRouteNotFoundMessage)
			requireOperations(t, harness.jobService)
			if harness.dispatcher.CallCount() != 0 {
				t.Fatalf("路徑 %q 回 404 時不應派送，實際派送 %d 次", testCase.rawPath, harness.dispatcher.CallCount())
			}
		})
	}
}

// TestSubmitNamesTheAllowedMethodWhenTheMethodIsWrong 驗證方法不對時的回應。以 GET 送出一個合格的請求時，
// 回 405、固定的白話說明與 allow: POST 標頭，不呼叫任務服務也不派送，紀錄照舊寫 method_not_allowed，content-type 也不改變；
// 受理的 202 與路徑不對的 404 都不帶 allow 標頭，因為只有 405 才列出可以用的方法。
// spectra-scenario: backend-ai-photo-parser / Name the allowed method when the method is wrong
func TestSubmitNamesTheAllowedMethodWhenTheMethodIsWrong(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	expected := fixtures["new_pending"]

	t.Run("GET gets 405 that names POST", func(t *testing.T) {
		harness := newSubmissionHarness(t)
		request := makeAPIGatewayRequest(expected.JobID, expected.BlogURL)
		request.RequestContext.HTTP.Method = http.MethodGet

		response := harness.submitter.Handle(makeLambdaContext(submissionTestFunctionARN), request)
		requireErrorBody(t, response, http.StatusMethodNotAllowed, wantMethodNotAllowedMessage)
		if allow := response.Headers["allow"]; allow != http.MethodPost {
			t.Fatalf("405 回應的 allow 標頭應為 POST，實際為 %q", allow)
		}
		// content-type 維持 JSON 的寫法，這次加上 allow 標頭不應該動到它。
		if contentType := response.Headers["content-type"]; contentType != "application/json; charset=utf-8" {
			t.Fatalf("405 回應的 content-type 不應改變，實際為 %q", contentType)
		}
		requireOperations(t, harness.jobService)
		if harness.dispatcher.CallCount() != 0 {
			t.Fatalf("方法不對時不應派送，實際派送 %d 次", harness.dispatcher.CallCount())
		}
		requireLogRecord(t, harness.logs, map[string]string{"event": "submit_rejected", "reason": "method_not_allowed"})
	})

	t.Run("accepted POST has no allow header", func(t *testing.T) {
		harness := newSubmissionHarness(t)
		harness.jobService.createReplies = []createReply{createdReply(true, JobSubmissionNextDispatch, expected)}
		harness.jobService.confirmDispatchReplies = []dispatchReply{dispatchOutcomeReply(JobSubmissionNextAccepted, fixtures["claimed"])}

		response := harness.submit(expected.JobID, expected.BlogURL)
		requireAcceptedBody(t, response, expected.JobID)
		if _, present := response.Headers["allow"]; present {
			t.Fatalf("受理的 202 回應不應帶 allow 標頭：%v", response.Headers)
		}
	})

	t.Run("unknown path gets 404 without allow header", func(t *testing.T) {
		harness := newSubmissionHarness(t)
		request := makeAPIGatewayRequest(expected.JobID, expected.BlogURL)
		request.RawPath = "/api/other"

		response := harness.submitter.Handle(makeLambdaContext(submissionTestFunctionARN), request)
		requireErrorBody(t, response, http.StatusNotFound, wantRouteNotFoundMessage)
		if _, present := response.Headers["allow"]; present {
			t.Fatalf("404 回應不應帶 allow 標頭：%v", response.Headers)
		}
	})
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

// 四種常見的 Naver 分享網址都要正規化成同一個文章網址，並以它呼叫任務服務的 create。
// spectra-scenario: backend-ai-photo-parser / Accept common Naver share URL forms / Normalize supported article URLs
func TestSubmitNormalizesSupportedArticleURLForms(t *testing.T) {
	// jobID 是送出提交時帶的 Idempotency-Key，也就是建立的任務 ID。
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

			pending := loadAIPhotoJobFixtures(t)["new_pending"]
			harness := newSubmissionHarness(t)
			harness.jobService.createReplies = []createReply{createdReply(true, JobSubmissionNextDispatch, pending)}
			harness.jobService.confirmDispatchReplies = []dispatchReply{dispatchOutcomeReply(JobSubmissionNextAccepted, loadAIPhotoJobFixtures(t)["claimed"])}
			response := harness.submitter.Handle(
				makeLambdaContext("arn:aws:lambda:us-east-1:123456789012:function:agent-parser:test"),
				makeAPIGatewayRequest(jobID, testCase.blogURL),
			)
			if response.StatusCode != http.StatusAccepted {
				t.Fatalf("預期回覆 202，實際為 %d：%s", response.StatusCode, response.Body)
			}
			creates := harness.jobService.CallsOf(JobServiceOperationCreate)
			if len(creates) != 1 || creates[0].jobID != jobID || creates[0].blogURL != testCase.wantStored {
				t.Fatalf("create 應收到正規化後的文章網址 %q 與 Idempotency-Key：%+v", testCase.wantStored, creates)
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

// TestNormalizeBlogURLMatchesSharedCases 逐筆讀共用文章網址案例 (contracts/job/blog_urls.json)，比對 NormalizeBlogURL 的結果：
// 案例的 normalized 是網址時，必須回傳同一個正規網址；是 null 時，必須回傳錯誤，而且不能同時回傳網址。
// Python 與 Web 的測試讀同一份檔案，三邊對每個案例得到相同的判斷。
// spectra-scenario: photo-jobs / Every implementation agrees on the shared cases
// spectra-scenario: photo-jobs / Normalize the supported spellings of an article
// spectra-scenario: photo-jobs / Normalize the supported spellings of an article / accepted article URLs
// spectra-scenario: photo-jobs / Reject a URL that is not a single article or uses an unusual spelling
// spectra-scenario: photo-jobs / Reject a URL that is not a single article or uses an unusual spelling / rejected URLs that an implementation accepted before this rule was shared
func TestNormalizeBlogURLMatchesSharedCases(t *testing.T) {
	for index, testCase := range loadSharedBlogURLCases(t) {
		t.Run(fmt.Sprintf("%03d %s", index, testCase.Note), func(t *testing.T) {
			normalized, err := NormalizeBlogURL(testCase.Input)
			if testCase.Normalized == nil {
				if err == nil || normalized != "" {
					t.Fatalf("案例預期被拒絕，實際回傳網址 %q 與錯誤 %v：輸入 %q", normalized, err, testCase.Input)
				}
				return
			}
			if err != nil {
				t.Fatalf("案例預期正規化為 %q，實際被拒絕 (%v)：輸入 %q", *testCase.Normalized, err, testCase.Input)
			}
			if normalized != *testCase.Normalized {
				t.Fatalf("案例預期正規化為 %q，實際為 %q：輸入 %q", *testCase.Normalized, normalized, testCase.Input)
			}
		})
	}
}

// 部落格首頁、缺少或重複的文章參數，以及放寬格式後仍須擋下的主機、通訊協定、連接埠與路徑花招，都回 400 且不呼叫任務服務。
// spectra-scenario: backend-ai-photo-parser / Reject an invalid article URL
func TestSubmitRejectsNonArticleAndUnsafeURLShapesWithBadRequest(t *testing.T) {
	// jobID 是送出提交時帶的 Idempotency-Key，也就是建立的任務 ID。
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
			harness := newSubmissionHarness(t)
			response := harness.submitter.Handle(context.Background(), makeAPIGatewayRequest(jobID, testCase.blogURL))
			if response.StatusCode != http.StatusBadRequest {
				t.Fatalf("網址 %q 預期回覆 400，實際為 %d：%s", testCase.blogURL, response.StatusCode, response.Body)
			}
			// 這些網址都是有帶 blog_url、但 NormalizeBlogURL 不接受，所以代碼是 2022。
			wantMessage := messageWithErrorCode(wantRejectedArticleURLMessage, SubmissionRequestErrorCodeBlogURLInvalid)
			if body := decodeAPIResponse(t, response); body.Error != wantMessage {
				t.Fatalf("網址 %q 的 400 應回白話說明加錯誤代碼 %q：%+v", testCase.blogURL, wantMessage, body)
			}
			if harness.jobService.CallCount() != 0 || harness.dispatcher.CallCount() != 0 {
				t.Fatalf("無效網址不應呼叫任務服務或派送：任務服務呼叫=%d 派送=%d", harness.jobService.CallCount(), harness.dispatcher.CallCount())
			}
		})
	}
}

// TestSubmitRejectsSpellingsThatTheWebRejects 驗證規格範例「spellings that Go accepted before the rule was shared」的每一列：
// 這七種寫法在套用共用規則之前，會通過 url.Parse 而被受理；現在經提交入口都回 400 與白話說明 (請貼上單篇文章的網址)，
// 不呼叫任務服務 (不建立任務)，也不派送背景事件。
// spectra-scenario: backend-ai-photo-parser / Reject the spellings that the Web rejects
// spectra-scenario: backend-ai-photo-parser / Reject the spellings that the Web rejects / spellings that Go accepted before the rule was shared
func TestSubmitRejectsSpellingsThatTheWebRejects(t *testing.T) {
	// jobID 是送出提交時帶的 Idempotency-Key，也就是建立的任務 ID。
	const jobID = "00000000-0000-4000-8000-000000000001"
	cases := []struct {
		// name 是子測試名稱，說明這個案例的網址為什麼被拒絕。
		name string
		// blogURL 是請求送出的文章網址，照規格範例的寫法。
		blogURL string
	}{
		{name: "empty port", blogURL: "https://blog.naver.com:/user/12345"},
		{name: "semicolon in the query", blogURL: "https://blog.naver.com/user/12345?a=1;b=2"},
		{name: "malformed percent escape in the query", blogURL: "https://blog.naver.com/user/12345?x=%zz"},
		{name: "query part that does not decode to UTF-8", blogURL: "https://blog.naver.com/user/12345?x=%FF"},
		{name: "backslash in the query", blogURL: "https://blog.naver.com/user/12345?q=a\\"},
		{name: "control character in the fragment", blogURL: "https://blog.naver.com/user/12345#a\x00"},
		{name: "encoded slash in the path", blogURL: "https://blog.naver.com/한글%2F12345"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			harness := newSubmissionHarness(t)
			response := harness.submitter.Handle(context.Background(), makeAPIGatewayRequest(jobID, testCase.blogURL))
			if response.StatusCode != http.StatusBadRequest {
				t.Fatalf("網址 %q 預期回覆 400，實際為 %d：%s", testCase.blogURL, response.StatusCode, response.Body)
			}
			// 七種寫法都是有帶 blog_url、但不合格的網址，所以代碼是 2022。
			wantBody := `{"error":"` + messageWithErrorCode(wantRejectedArticleURLMessage, SubmissionRequestErrorCodeBlogURLInvalid) + `"}`
			if response.Body != wantBody {
				t.Fatalf("網址 %q 的 400 回應本文應與預期相同：預期 %s，實際 %s", testCase.blogURL, wantBody, response.Body)
			}
			if harness.jobService.CallCount() != 0 || harness.dispatcher.CallCount() != 0 {
				t.Fatalf("被拒絕的網址不應呼叫任務服務或派送：任務服務呼叫=%d 派送=%d", harness.jobService.CallCount(), harness.dispatcher.CallCount())
			}
		})
	}
}

// TestSubmitRejectsInvalidRequestWithoutCreatingOrDispatching 驗證缺少網址、非 HTTPS、不支援的主機、不是文章、
// UUID 無效或缺少 Idempotency-Key 時，都回 400，不呼叫任務服務 (不建立任務) 也不派送；
// 網址本身的問題回規格範例的說明加錯誤代碼：{"error":"請貼上單篇 Naver 部落格文章的網址。（錯誤代碼：2022）"}，
// 金鑰的問題不是網址的錯，改回請使用者重新整理頁面的說明 (wantRequestFormatMessage) 加錯誤代碼。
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
		// wantMessage 是預期回應 error 欄位的白話說明 (不含錯誤代碼)；網址問題與金鑰問題的說明不同。
		wantMessage string
		// wantCode 是預期接在說明後面的錯誤代碼。
		wantCode SubmissionRequestErrorCode
	}{
		{name: "missing URL", jobID: valid.JobID, wantMessage: wantRejectedArticleURLMessage, wantCode: SubmissionRequestErrorCodeBlogURLInvalid},
		{name: "missing blog_url field", jobID: valid.JobID, rawBody: `{}`, wantMessage: wantRejectedArticleURLMessage, wantCode: SubmissionRequestErrorCodeBlogURLMissing},
		{name: "non HTTPS", jobID: valid.JobID, blogURL: "http://blog.naver.com/fixture-user/225000000001", wantMessage: wantRejectedArticleURLMessage, wantCode: SubmissionRequestErrorCodeBlogURLInvalid},
		{name: "unsupported host", jobID: valid.JobID, blogURL: "https://example.com/fixture-user/225000000001", wantMessage: wantRejectedArticleURLMessage, wantCode: SubmissionRequestErrorCodeBlogURLInvalid},
		{name: "not an article", jobID: valid.JobID, blogURL: "https://blog.naver.com/fixture-user", wantMessage: wantRejectedArticleURLMessage, wantCode: SubmissionRequestErrorCodeBlogURLInvalid},
		{name: "invalid UUID", jobID: "not-a-uuid", blogURL: valid.BlogURL, wantMessage: wantRequestFormatMessage, wantCode: SubmissionRequestErrorCodeIdempotencyKeyNotUUID},
		{name: "missing key", jobID: valid.JobID, blogURL: valid.BlogURL, omitKey: true, wantMessage: wantRequestFormatMessage, wantCode: SubmissionRequestErrorCodeIdempotencyKeyMissingOrRepeated},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			harness := newSubmissionHarness(t)
			request := makeAPIGatewayRequest(testCase.jobID, testCase.blogURL)
			if testCase.omitKey {
				request.Headers = nil
			}
			if testCase.rawBody != "" {
				request.Body = testCase.rawBody
			}
			response := harness.submitter.Handle(context.Background(), request)
			if response.StatusCode != http.StatusBadRequest {
				t.Fatalf("預期回覆 400，實際為 %d：%s", response.StatusCode, response.Body)
			}
			if wantBody := `{"error":"` + messageWithErrorCode(testCase.wantMessage, testCase.wantCode) + `"}`; response.Body != wantBody {
				t.Fatalf("400 回應本文應與預期相同：預期 %s，實際 %s", wantBody, response.Body)
			}
			if harness.jobService.CallCount() != 0 || harness.dispatcher.CallCount() != 0 {
				t.Fatalf("無效輸入不應呼叫任務服務或派送：任務服務呼叫=%d 派送=%d", harness.jobService.CallCount(), harness.dispatcher.CallCount())
			}
		})
	}
}

// TestSubmitExplainsMalformedRequestWithoutBlamingURL 驗證文章網址本身合格、但請求格式有問題時
// (未知欄位、缺少或無效或重複的 Idempotency-Key、本文不是 JSON、後面多了其他資料、base64 無法解開、本文過大)，
// 回 400，說明請使用者重新整理頁面後再試，不要求使用者換網址，說明後面帶各列預期的錯誤代碼，也不呼叫任務服務 (不建立任務)、不派送；
// 紀錄的 reason 仍是 invalid_request，detail 照舊指出是哪一項不合格，另外帶 error_code 與 error_meaning，且紀錄不含文章網址。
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
		// wantCode 是預期接在說明後面、也寫進紀錄 error_code 欄位的錯誤代碼。
		wantCode SubmissionRequestErrorCode
	}{
		{
			name: "unknown body field",
			mutate: func(request *events.APIGatewayV2HTTPRequest) {
				request.Body = `{"blog_url":"` + pending.BlogURL + `","unexpected_field":"value"}`
			},
			wantDetail: "請求本文格式錯誤",
			wantCode:   SubmissionRequestErrorCodeMemberNotAllowed,
		},
		{
			name: "missing key",
			mutate: func(request *events.APIGatewayV2HTTPRequest) {
				request.Headers = nil
			},
			wantDetail: "Idempotency-Key 格式錯誤",
			wantCode:   SubmissionRequestErrorCodeIdempotencyKeyMissingOrRepeated,
		},
		{
			name: "key is not a UUID",
			mutate: func(request *events.APIGatewayV2HTTPRequest) {
				request.Headers = map[string]string{"Idempotency-Key": "not-a-uuid"}
			},
			wantDetail: "UUID 格式錯誤",
			wantCode:   SubmissionRequestErrorCodeIdempotencyKeyNotUUID,
		},
		{
			name: "key header repeated",
			mutate: func(request *events.APIGatewayV2HTTPRequest) {
				request.Headers = map[string]string{"Idempotency-Key": pending.JobID, "idempotency-key": pending.JobID}
			},
			wantDetail: "Idempotency-Key 格式錯誤",
			wantCode:   SubmissionRequestErrorCodeIdempotencyKeyMissingOrRepeated,
		},
		{
			name: "body is not JSON",
			mutate: func(request *events.APIGatewayV2HTTPRequest) {
				request.Body = "this is not json"
			},
			wantDetail: "請求本文格式錯誤",
			wantCode:   SubmissionRequestErrorCodeBodyNotJSON,
		},
		{
			name: "extra data after the JSON object",
			mutate: func(request *events.APIGatewayV2HTTPRequest) {
				request.Body = validBody + ` {"blog_url":"` + pending.BlogURL + `"}`
			},
			wantDetail: "請求本文含有多餘資料",
			wantCode:   SubmissionRequestErrorCodeBodyTrailingData,
		},
		{
			name: "base64 body cannot be decoded",
			mutate: func(request *events.APIGatewayV2HTTPRequest) {
				request.Body = "!!!not-base64!!!"
				request.IsBase64Encoded = true
			},
			wantDetail: "請求本文編碼格式錯誤",
			wantCode:   SubmissionRequestErrorCodeBodyBase64Unusable,
		},
		{
			name: "body over the size limit",
			mutate: func(request *events.APIGatewayV2HTTPRequest) {
				request.Body = strings.Repeat("x", maxRequestBodyBytes+1)
			},
			wantDetail: "請求本文大小錯誤",
			wantCode:   SubmissionRequestErrorCodeBodyTooLarge,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			harness := newSubmissionHarness(t)
			logs := harness.logs
			request := makeAPIGatewayRequest(pending.JobID, pending.BlogURL)
			testCase.mutate(&request)

			response := harness.submitter.Handle(context.Background(), request)
			if response.StatusCode != http.StatusBadRequest {
				t.Fatalf("預期回覆 400，實際為 %d：%s", response.StatusCode, response.Body)
			}
			body := decodeAPIResponse(t, response)
			wantMessage := messageWithErrorCode(wantRequestFormatMessage, testCase.wantCode)
			if body.Error != wantMessage || body.JobID != "" || body.Status != "" {
				t.Fatalf("回應只應帶請使用者重新整理頁面的說明加錯誤代碼 %q：%+v", wantMessage, body)
			}
			// 網址本身沒有問題，說明不可叫使用者換網址，也不可提到網址。
			if strings.Contains(body.Error, "網址") || strings.Contains(strings.ToLower(body.Error), "url") {
				t.Fatalf("請求格式問題的說明不可要求使用者換網址：%q", body.Error)
			}
			requirePlainLanguage(t, response.Body)
			if harness.jobService.CallCount() != 0 || harness.dispatcher.CallCount() != 0 {
				t.Fatalf("請求格式有問題時不應呼叫任務服務或派送：任務服務呼叫=%d 派送=%d", harness.jobService.CallCount(), harness.dispatcher.CallCount())
			}
			// 紀錄的分類不因說明改變：reason 仍是 invalid_request，detail 指出哪一項不合格，另外多了整數的 error_code 與它的說明。
			requireLogRecordWithErrorCode(t, logs, map[string]string{"event": "submit_rejected", "reason": "invalid_request", "detail": testCase.wantDetail}, testCase.wantCode, SubmissionRequestErrorMeaning(testCase.wantCode))
			requireNoSecretsInLogs(t, logs, "blog.naver.com", "https://")
		})
	}
}

// TestSubmitRejectsBodiesThatRepeatOrMisspellBlogURL 驗證規格範例「bodies that Go accepted before the member check」的每一列：
// blog_url 重複 (值不同或值相同)、只差在大小寫的成員名稱，以及最外層是 null 的本文，原本都會被 Go 受理；
// 現在都回 400 與請使用者重新整理頁面的說明，說明後面帶各列的錯誤代碼，紀錄的 reason 是 invalid_request 並帶同一個 error_code，
// 不呼叫任務服務 (不建立任務)，也不派送背景事件。
// spectra-scenario: backend-ai-photo-parser / Reject a body that repeats or misspells blog_url
// spectra-scenario: backend-ai-photo-parser / Reject a body that repeats or misspells blog_url / bodies that Go accepted before the member check
func TestSubmitRejectsBodiesThatRepeatOrMisspellBlogURL(t *testing.T) {
	runSubmissionBodyCases(t, []submissionBodyCase{
		{
			name:     "blog_url repeated with different values",
			body:     `{"blog_url": "https://blog.naver.com/user/12345", "blog_url": "https://blog.naver.com/user/67890"}`,
			wantCode: SubmissionRequestErrorCodeMemberNameRepeated,
		},
		{
			name:     "blog_url repeated with the same value",
			body:     `{"blog_url": "https://blog.naver.com/user/12345", "blog_url": "https://blog.naver.com/user/12345"}`,
			wantCode: SubmissionRequestErrorCodeMemberNameRepeated,
		},
		{
			name:     "only member differs from blog_url in letter case",
			body:     `{"BLOG_URL": "https://blog.naver.com/user/12345"}`,
			wantCode: SubmissionRequestErrorCodeMemberNotAllowed,
		},
		{
			name:     "second member differs from blog_url in letter case",
			body:     `{"blog_url": "https://blog.naver.com/user/12345", "Blog_Url": "https://blog.naver.com/user/12345"}`,
			wantCode: SubmissionRequestErrorCodeMemberNotAllowed,
		},
		{
			name:     "top-level value is null",
			body:     `null`,
			wantCode: SubmissionRequestErrorCodeBodyNotObject,
		},
	})
}

// TestSubmitRejectsBodiesThatEndBeforeTheirJSONValueIsComplete 驗證本文在第一個 JSON 值寫完之前就結束的五種情況
// (少了結尾的大括號、只有開頭的大括號、只有空白、停在小數點後的數字、停在指數正負號後的數字)，一律回 400 與錯誤代碼 2011，
// 不呼叫任務服務，也不派送背景事件。
// spectra-scenario: backend-ai-photo-parser / Reject a body that ends before its JSON value is complete
// spectra-scenario: backend-ai-photo-parser / Reject a body that ends before its JSON value is complete / incomplete bodies
func TestSubmitRejectsBodiesThatEndBeforeTheirJSONValueIsComplete(t *testing.T) {
	runSubmissionBodyCases(t, []submissionBodyCase{
		{
			name:     "closing brace is missing",
			body:     `{"blog_url": "https://blog.naver.com/user/12345"`,
			wantCode: SubmissionRequestErrorCodeBodyNotJSON,
		},
		{
			name:     "only the opening brace",
			body:     `{`,
			wantCode: SubmissionRequestErrorCodeBodyNotJSON,
		},
		{
			name:     "only whitespace",
			body:     `   `,
			wantCode: SubmissionRequestErrorCodeBodyNotJSON,
		},
		{
			name:     "number cut off after its decimal point",
			body:     `1.`,
			wantCode: SubmissionRequestErrorCodeBodyNotJSON,
		},
		{
			name:     "number cut off after the sign of its exponent",
			body:     `1e+`,
			wantCode: SubmissionRequestErrorCodeBodyNotJSON,
		},
	})
}

// TestSubmitClassifiesNumbersOfAnySizeByWhereTheySit 驗證數字的大小不影響分類：不管數字大到浮點數放不下 (1e400、1e9999999999999999999、
// 5000 位的整數)，都依它所在的位置分類，不會被誤判成 JSON 格式錯誤 (2011)：最外層是數字是 2013，blog_url 的值是數字是 2016，
// 其他成員的值是數字是 2015。Go 讀 token 時先呼叫 UseNumber，數字才會以原文回傳；少了它，這些列都會變成 2011 而失敗。
// spectra-scenario: backend-ai-photo-parser / Classify a number of any size by where it sits
// spectra-scenario: backend-ai-photo-parser / Classify a number of any size by where it sits / numbers too large for a floating-point value
func TestSubmitClassifiesNumbersOfAnySizeByWhereTheySit(t *testing.T) {
	runSubmissionBodyCases(t, []submissionBodyCase{
		{
			name:     "top-level number too large for a floating-point value",
			body:     `1e400`,
			wantCode: SubmissionRequestErrorCodeBodyNotObject,
		},
		{
			name:     "blog_url holds a number too large for a floating-point value",
			body:     `{"blog_url": 1e400}`,
			wantCode: SubmissionRequestErrorCodeBlogURLNotString,
		},
		{
			name:     "other member holds a number too large for a floating-point value",
			body:     `{"x": 1e400}`,
			wantCode: SubmissionRequestErrorCodeMemberNotAllowed,
		},
		{
			name:     "blog_url holds a number whose exponent is too large for a decimal",
			body:     `{"blog_url": 1e9999999999999999999}`,
			wantCode: SubmissionRequestErrorCodeBlogURLNotString,
		},
		{
			name:     "other member holds a number whose exponent is too large for a decimal",
			body:     `{"x": 1e9999999999999999999}`,
			wantCode: SubmissionRequestErrorCodeMemberNotAllowed,
		},
		{
			name:     "blog_url holds an integer of 5000 digits",
			body:     `{"blog_url": ` + strings.Repeat("9", 5000) + `}`,
			wantCode: SubmissionRequestErrorCodeBlogURLNotString,
		},
	})
}

// TestSubmitRejectsLoneSurrogateEscapeInArticleURL 驗證文章網址的查詢或片段裡有落單的代理字元跳脫 (\ud800 是這六個字元的 JSON 跳脫文字，
// 不是真正的字元) 時，回 400 與錯誤代碼 2017，說明是請使用者重新整理頁面，而不是請他換網址；不呼叫任務服務，也不派送背景事件。
// spectra-scenario: backend-ai-photo-parser / Reject a lone surrogate escape in the article URL
func TestSubmitRejectsLoneSurrogateEscapeInArticleURL(t *testing.T) {
	runSubmissionBodyCases(t, []submissionBodyCase{
		{
			name:     "lone surrogate escape in the query",
			body:     `{"blog_url": "https://blog.naver.com/user/12345?x=\ud800"}`,
			wantCode: SubmissionRequestErrorCodeTextNotEncodable,
		},
		{
			name:     "lone surrogate escape in the fragment",
			body:     `{"blog_url": "https://blog.naver.com/user/12345#\ud800"}`,
			wantCode: SubmissionRequestErrorCodeTextNotEncodable,
		},
	})
}

// TestSubmitTreatsNullBlogURLAsMissingArticleURL 驗證 blog_url 的值是 JSON null 時，視同沒有帶文章網址：
// 回 400 與文章網址的說明「請貼上單篇 Naver 部落格文章的網址。（錯誤代碼：2021）」，不呼叫任務服務，也不派送背景事件。
// spectra-scenario: backend-ai-photo-parser / Treat a null blog_url as a missing article URL
func TestSubmitTreatsNullBlogURLAsMissingArticleURL(t *testing.T) {
	harness := newSubmissionHarness(t)
	request := makeSubmissionRequestWithBody(`{"blog_url": null}`, map[string]string{"Idempotency-Key": submissionTestIdempotencyKey})

	response := harness.submitter.Handle(context.Background(), request)

	requireSubmissionRejection(t, harness, response, "invalid_request", SubmissionRequestErrorCodeBlogURLMissing, SubmissionRequestErrorMeaning(SubmissionRequestErrorCodeBlogURLMissing))
	if wantBody := `{"error":"請貼上單篇 Naver 部落格文章的網址。（錯誤代碼：2021）"}`; response.Body != wantBody {
		t.Fatalf("null 的 blog_url 應回文章網址的說明加 2021：預期 %s，實際 %s", wantBody, response.Body)
	}
}

// TestSubmitExplainsBodiesOfTheWrongShapeWithoutBlamingTheURL 驗證本文的形狀不對時，回請使用者重新整理頁面的說明，不請使用者換網址，
// 說明後面帶各列的錯誤代碼：最外層是陣列、字串或數字是 2013，blog_url 的值是數字、布林、陣列或物件是 2016；
// 不呼叫任務服務，也不派送背景事件。
// spectra-scenario: backend-ai-photo-parser / Explain a malformed request without blaming the URL
func TestSubmitExplainsBodiesOfTheWrongShapeWithoutBlamingTheURL(t *testing.T) {
	runSubmissionBodyCases(t, []submissionBodyCase{
		{name: "top-level array", body: `[]`, wantCode: SubmissionRequestErrorCodeBodyNotObject},
		{name: "top-level string", body: `"text"`, wantCode: SubmissionRequestErrorCodeBodyNotObject},
		{name: "top-level number", body: `123`, wantCode: SubmissionRequestErrorCodeBodyNotObject},
		{name: "blog_url holds a number", body: `{"blog_url":123}`, wantCode: SubmissionRequestErrorCodeBlogURLNotString},
		{name: "blog_url holds a boolean", body: `{"blog_url":true}`, wantCode: SubmissionRequestErrorCodeBlogURLNotString},
		{name: "blog_url holds an array", body: `{"blog_url":["https://blog.naver.com/user/12345"]}`, wantCode: SubmissionRequestErrorCodeBlogURLNotString},
		{name: "blog_url holds an object", body: `{"blog_url":{"a":1}}`, wantCode: SubmissionRequestErrorCodeBlogURLNotString},
	})
}

// TestSubmitAgreesWithSharedSubmissionRequestCases 讀共用提交錯誤代碼檔 (contracts/job/submission_request_errors.json) 的每一筆案例，
// 原樣把本文與標頭送進提交入口 (事件版本 2.0、不是 base64)，確認回 400、說明是依案例的錯誤代碼組出的白話說明加「（錯誤代碼：N）」
// (2021 與 2022 是文章網址的說明，其他是請求格式的說明)，紀錄的 submit_rejected 帶同一個 error_code 與 codes 裡的 error_meaning，
// 沒有呼叫任務服務也沒有派送。Python 的測試讀同一份檔案，兩個後端對每一筆案例得到相同的代碼；Go 的結果和案例不同，就是 Go 要修，不要改案例。
// spectra-scenario: photo-jobs / Every implementation agrees on the shared submission cases
// spectra-scenario: photo-jobs / Name the reason for each rejected submission
// spectra-scenario: photo-jobs / Pick the first problem in the fixed order
// spectra-scenario: photo-jobs / Read a number cut off before its digits as malformed JSON
// spectra-scenario: photo-jobs / Name the reason for each rejected submission / requests and their codes
// spectra-scenario: photo-jobs / Pick the first problem in the fixed order / requests with several problems
// spectra-scenario: photo-jobs / Read a number cut off before its digits as malformed JSON / numbers at the top level
func TestSubmitAgreesWithSharedSubmissionRequestCases(t *testing.T) {
	shared := loadSharedSubmissionRequestErrors(t)
	// meanings 是共用檔 codes 的「數值 → 說明」，紀錄的 error_meaning 要和它逐字相同。
	meanings := make(map[int]string, len(shared.Codes))
	for _, code := range shared.Codes {
		meanings[code.Value] = code.Meaning
	}
	for _, item := range shared.Cases {
		t.Run(item.Name, func(t *testing.T) {
			harness := newSubmissionHarness(t)
			request := makeSubmissionRequestWithBody(item.Body, item.Headers)

			response := harness.submitter.Handle(context.Background(), request)

			requireSubmissionRejection(t, harness, response, "invalid_request", SubmissionRequestErrorCode(item.ErrorCode), meanings[item.ErrorCode])
		})
	}
}

// TestSubmissionRequestErrorCodeOfRequiresADefinedCode 驗證 submissionRequestErrorCodeOf 只在錯誤帶著「已定義」的代碼時才算取得：
// 不帶代碼的一般錯誤、代碼是零值、代碼沒有定義，都不算 (第二個回傳值是 false)，包在別的錯誤裡的代碼仍然取得得到。
func TestSubmissionRequestErrorCodeOfRequiresADefinedCode(t *testing.T) {
	cases := []struct {
		// name 是子測試名稱，說明這個案例的錯誤。
		name string
		// err 是要取出代碼的錯誤。
		err error
		// wantCode 是預期取得的代碼；沒有取得時是零值。
		wantCode SubmissionRequestErrorCode
		// wantFound 是預期的第二個回傳值：有沒有取得已定義的代碼。
		wantFound bool
	}{
		{name: "plain error without a code", err: errors.New("沒有代碼的錯誤"), wantCode: 0, wantFound: false},
		{name: "nil error", err: nil, wantCode: 0, wantFound: false},
		{name: "format error with the zero code", err: newSubmissionRequestFormatError(0, "零值"), wantCode: 0, wantFound: false},
		{name: "format error with an undefined code", err: newSubmissionRequestFormatError(2000, "沒有定義"), wantCode: 0, wantFound: false},
		{name: "format error with a defined code", err: newSubmissionRequestFormatError(SubmissionRequestErrorCodeBodyNotJSON, "已定義"), wantCode: SubmissionRequestErrorCodeBodyNotJSON, wantFound: true},
		{name: "article URL error with a defined code", err: &articleURLError{code: SubmissionRequestErrorCodeBlogURLInvalid, cause: errors.New("原因")}, wantCode: SubmissionRequestErrorCodeBlogURLInvalid, wantFound: true},
		{name: "article URL error with the zero code", err: &articleURLError{cause: errors.New("原因")}, wantCode: 0, wantFound: false},
		{name: "defined code wrapped in another error", err: fmt.Errorf("外層：%w", newSubmissionRequestFormatError(SubmissionRequestErrorCodeBodyTooLarge, "已定義")), wantCode: SubmissionRequestErrorCodeBodyTooLarge, wantFound: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			code, found := submissionRequestErrorCodeOf(testCase.err)
			if found != testCase.wantFound || code != testCase.wantCode {
				t.Fatalf("預期取得 %d (取得=%t)，實際為 %d (取得=%t)", int(testCase.wantCode), testCase.wantFound, int(code), found)
			}
		})
	}
}

// TestParseSubmissionRejectsOversizedBodies 驗證超過本文大小上限的請求 (一般本文、base64 編碼後過大、解碼後過大) 都會被拒絕，
// 而且錯誤代碼都是 2002 (本文超過 16384 位元組)。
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
			_, err := parseSubmissionRequest(request)
			if err == nil {
				t.Fatal("超過本文上限的請求應遭拒")
			}
			if code, found := submissionRequestErrorCodeOf(err); !found || code != SubmissionRequestErrorCodeBodyTooLarge {
				t.Fatalf("超過本文上限的請求預期錯誤代碼 2002，實際為 %d (取得=%t)：%v", int(code), found, err)
			}
		})
	}
}

// TestSubmitErrorResponsesUsePlainLanguage 走過提交入口的各條錯誤路徑 (400、404、405、409 兩種、503 各種、500)，
// 確認每個回應的 error 都是預期的白話說明 (400 的說明後面帶錯誤代碼)，不含 Idempotency-Key、ETag、派送、Lambda、金鑰等內部用語，
// 400 的 submit_rejected 紀錄多帶整數的 error_code 與 error_meaning，其他狀態碼的 submit_rejected 紀錄不帶這兩個欄位，
// 而技術原因 (情況分類、任務服務的操作與錯誤代號或失敗分類、底層錯誤的分類) 都寫進結構化紀錄，且紀錄不含文章網址。
func TestSubmitErrorResponsesUsePlainLanguage(t *testing.T) {
	fixtures := loadAIPhotoJobFixtures(t)
	pending := fixtures["new_pending"]
	completed := fixtures["completed"]
	legacy := fixtures["legacy_completed_without_ai_fields"]
	otherURL := "https://blog.naver.com/another-user/225000000003"
	create := JobServiceOperationCreate
	confirm := JobServiceOperationConfirmDispatch
	reject := JobServiceOperationRejectDispatch
	rejectedDispatch := &DispatchFailure{Kind: DispatchFailureKindRejected, Cause: errors.New("權限不足")}
	unknownDispatch := &DispatchFailure{Kind: DispatchFailureKindOutcomeUnknown, Cause: errors.New("回應遺失")}
	// withCreate 讓任務服務替身對 create 回指定的回應，並回傳一般的提交請求。
	withCreate := func(harness *submissionHarness, reply createReply) events.APIGatewayV2HTTPRequest {
		harness.jobService.createReplies = []createReply{reply}
		return makeAPIGatewayRequest(pending.JobID, pending.BlogURL)
	}

	cases := []struct {
		// name 是子測試名稱，說明這個案例走的錯誤路徑。
		name string
		// build 設定提交測試用的物件 (可以換掉提交入口、指定任務服務與派送器的回應)，並回傳要送出的請求。
		build func(harness *submissionHarness) events.APIGatewayV2HTTPRequest
		// wantStatus 是預期的 HTTP 回應狀態碼。
		wantStatus int
		// wantMessage 是預期回應 error 欄位的完整說明；400 的說明已含接在後面的「（錯誤代碼：N）」。
		wantMessage string
		// wantErrorCode 是 400 預期寫進紀錄 error_code 欄位 (整數) 的錯誤代碼；只有 400 的案例才設，其他案例維持零值，代表紀錄不帶 error_code 與 error_meaning。
		wantErrorCode SubmissionRequestErrorCode
		// wantLog 是紀錄裡必須有一筆同時符合的欄位；技術原因靠它查證。
		wantLog map[string]string
	}{
		{
			name: "article URL is not a single article",
			build: func(harness *submissionHarness) events.APIGatewayV2HTTPRequest {
				return makeAPIGatewayRequest(pending.JobID, "https://blog.naver.com/fixture-user")
			},
			wantStatus:    http.StatusBadRequest,
			wantMessage:   messageWithErrorCode(wantRejectedArticleURLMessage, SubmissionRequestErrorCodeBlogURLInvalid),
			wantErrorCode: SubmissionRequestErrorCodeBlogURLInvalid,
			wantLog:       map[string]string{"event": "submit_rejected", "reason": "invalid_request"},
		},
		{
			name: "idempotency key is malformed",
			build: func(harness *submissionHarness) events.APIGatewayV2HTTPRequest {
				return makeAPIGatewayRequest("not-a-uuid", pending.BlogURL)
			},
			// 金鑰有問題不是網址的錯，所以回請使用者重新整理頁面的說明，而不是請他換網址。
			wantStatus:    http.StatusBadRequest,
			wantMessage:   messageWithErrorCode(wantRequestFormatMessage, SubmissionRequestErrorCodeIdempotencyKeyNotUUID),
			wantErrorCode: SubmissionRequestErrorCodeIdempotencyKeyNotUUID,
			wantLog:       map[string]string{"event": "submit_rejected", "reason": "invalid_request"},
		},
		{
			name: "event is not HTTP API v2",
			build: func(harness *submissionHarness) events.APIGatewayV2HTTPRequest {
				request := makeAPIGatewayRequest(pending.JobID, pending.BlogURL)
				request.Version = "1.0"
				return request
			},
			wantStatus:    http.StatusBadRequest,
			wantMessage:   messageWithErrorCode(wantRequestFormatMessage, SubmissionRequestErrorCodeEventVersionUnsupported),
			wantErrorCode: SubmissionRequestErrorCodeEventVersionUnsupported,
			wantLog:       map[string]string{"event": "submit_rejected", "reason": "unsupported_event_version"},
		},
		{
			name: "unknown path",
			build: func(harness *submissionHarness) events.APIGatewayV2HTTPRequest {
				request := makeAPIGatewayRequest(pending.JobID, pending.BlogURL)
				request.RawPath = "/api/other"
				return request
			},
			wantStatus:  http.StatusNotFound,
			wantMessage: wantRouteNotFoundMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "route_not_found"},
		},
		{
			name: "method is not POST",
			build: func(harness *submissionHarness) events.APIGatewayV2HTTPRequest {
				request := makeAPIGatewayRequest(pending.JobID, pending.BlogURL)
				request.RequestContext.HTTP.Method = http.MethodGet
				return request
			},
			wantStatus:  http.StatusMethodNotAllowed,
			wantMessage: wantMethodNotAllowedMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "method_not_allowed"},
		},
		{
			name: "dependency missing",
			build: func(harness *submissionHarness) events.APIGatewayV2HTTPRequest {
				harness.submitter = NewSubmitter(nil, &fakeDispatcher{}, readyParser, WithSubmitterLogger(harness.logger))
				return makeAPIGatewayRequest(pending.JobID, pending.BlogURL)
			},
			wantStatus:  http.StatusServiceUnavailable,
			wantMessage: wantServiceBusyMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "dependency_missing"},
		},
		{
			name: "parser not ready",
			build: func(harness *submissionHarness) events.APIGatewayV2HTTPRequest {
				harness.submitter = NewSubmitter(harness.jobService, harness.dispatcher, stubParserReadiness(false), WithSubmitterLogger(harness.logger))
				return makeAPIGatewayRequest(pending.JobID, pending.BlogURL)
			},
			wantStatus:  http.StatusServiceUnavailable,
			wantMessage: wantServiceBusyMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "parser_not_ready"},
		},
		{
			name: "key already bound to another job",
			build: func(harness *submissionHarness) events.APIGatewayV2HTTPRequest {
				harness.jobService.createReplies = []createReply{createErrorReply(stubConflictError(create, ConflictFieldParser))}
				return makeAPIGatewayRequest(legacy.JobID, legacy.BlogURL)
			},
			wantStatus:  http.StatusConflict,
			wantMessage: wantConflictOtherJobMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "key_bound_to_other_job", "job_id": legacy.JobID},
		},
		{
			name: "key already used for another article",
			build: func(harness *submissionHarness) events.APIGatewayV2HTTPRequest {
				harness.jobService.createReplies = []createReply{createErrorReply(stubConflictError(create, ConflictFieldBlogURL))}
				return makeAPIGatewayRequest(completed.JobID, otherURL)
			},
			wantStatus:  http.StatusConflict,
			wantMessage: wantConflictOtherArticleMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "key_used_for_other_article", "job_id": completed.JobID},
		},
		{
			name: "job service reports a rule error on create",
			build: func(harness *submissionHarness) events.APIGatewayV2HTTPRequest {
				return withCreate(harness, createErrorReply(stubRuleError(create, JobServiceErrorCodeUnavailable)))
			},
			wantStatus:  http.StatusServiceUnavailable,
			wantMessage: wantServiceBusyMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "job_service_rule_error", "job_id": pending.JobID, "job_service_operation": "create", "job_service_outcome": "unavailable"},
		},
		{
			name: "job service call is throttled on create",
			build: func(harness *submissionHarness) events.APIGatewayV2HTTPRequest {
				return withCreate(harness, createErrorReply(stubCallFailure(create, CallFailureKindThrottled)))
			},
			wantStatus:  http.StatusServiceUnavailable,
			wantMessage: wantServiceBusyMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "job_service_call_failed", "job_id": pending.JobID, "job_service_operation": "create", "job_service_outcome": "throttled"},
		},
		{
			name: "job service response has the wrong shape",
			build: func(harness *submissionHarness) events.APIGatewayV2HTTPRequest {
				return withCreate(harness, createErrorReply(stubCallFailure(create, CallFailureKindMalformedResponse)))
			},
			wantStatus:  http.StatusServiceUnavailable,
			wantMessage: wantServiceBusyMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "job_service_call_failed", "job_id": pending.JobID, "job_service_operation": "create", "job_service_outcome": "malformed_response"},
		},
		{
			name: "job service answers create with an unexpected next",
			build: func(harness *submissionHarness) events.APIGatewayV2HTTPRequest {
				return withCreate(harness, createdReply(false, JobSubmissionNext("retry"), pending))
			},
			wantStatus:  http.StatusServiceUnavailable,
			wantMessage: wantServiceBusyMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "job_service_unexpected_next", "job_id": pending.JobID, "job_service_operation": "create"},
		},
		{
			name: "replay of an expired job that was never accepted",
			build: func(harness *submissionHarness) events.APIGatewayV2HTTPRequest {
				return withCreate(harness, createdReply(false, JobSubmissionNextFailed, failedJobWithMessage(pending, wantExpiredJobMessage)))
			},
			wantStatus:  http.StatusInternalServerError,
			wantMessage: wantExpiredJobMessage,
		},
		{
			name: "dispatch outcome unknown",
			build: func(harness *submissionHarness) events.APIGatewayV2HTTPRequest {
				harness.dispatcher.err = unknownDispatch
				return withCreate(harness, createdReply(true, JobSubmissionNextDispatch, pending))
			},
			wantStatus:  http.StatusServiceUnavailable,
			wantMessage: wantServiceBusyMessage,
			wantLog:     map[string]string{"event": "dispatch_failure", "failure_kind": "outcome_unknown", "job_id": pending.JobID},
		},
		{
			name: "dispatch confirmed but the job service cannot record it",
			build: func(harness *submissionHarness) events.APIGatewayV2HTTPRequest {
				harness.jobService.confirmDispatchReplies = []dispatchReply{dispatchErrorReply(stubCallFailure(confirm, CallFailureKindTimeout))}
				return withCreate(harness, createdReply(true, JobSubmissionNextDispatch, pending))
			},
			wantStatus:  http.StatusServiceUnavailable,
			wantMessage: wantServiceBusyMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "job_service_call_failed", "job_id": pending.JobID, "job_service_operation": "confirm_dispatch", "job_service_outcome": "timeout"},
		},
		{
			name: "dispatch confirmed but the job had already failed",
			build: func(harness *submissionHarness) events.APIGatewayV2HTTPRequest {
				harness.jobService.confirmDispatchReplies = []dispatchReply{dispatchOutcomeReply(JobSubmissionNextFailed, failedJobWithMessage(pending, "其他寫入者保存的失敗說明。"))}
				return withCreate(harness, createdReply(true, JobSubmissionNextDispatch, pending))
			},
			wantStatus:  http.StatusInternalServerError,
			wantMessage: "其他寫入者保存的失敗說明。",
		},
		{
			name: "dispatch rejected and the failure is saved",
			build: func(harness *submissionHarness) events.APIGatewayV2HTTPRequest {
				harness.dispatcher.err = rejectedDispatch
				harness.jobService.rejectDispatchReplies = []dispatchReply{dispatchOutcomeReply(JobSubmissionNextFailed, failedJobWithMessage(pending, wantDispatchRejectedMessage))}
				return withCreate(harness, createdReply(true, JobSubmissionNextDispatch, pending))
			},
			wantStatus:  http.StatusInternalServerError,
			wantMessage: wantDispatchRejectedMessage,
			wantLog:     map[string]string{"event": "dispatch_failure", "failure_kind": "rejected", "job_id": pending.JobID},
		},
		{
			name: "dispatch rejected but the job service cannot record it",
			build: func(harness *submissionHarness) events.APIGatewayV2HTTPRequest {
				harness.dispatcher.err = rejectedDispatch
				harness.jobService.rejectDispatchReplies = []dispatchReply{dispatchErrorReply(stubRuleError(reject, JobServiceErrorCodeUnavailable))}
				return withCreate(harness, createdReply(true, JobSubmissionNextDispatch, pending))
			},
			wantStatus:  http.StatusServiceUnavailable,
			wantMessage: wantServiceBusyMessage,
			wantLog:     map[string]string{"event": "submit_rejected", "reason": "job_service_rule_error", "job_id": pending.JobID, "job_service_operation": "reject_dispatch", "job_service_outcome": "unavailable"},
		},
		{
			name: "replay of a failed job without any saved message",
			build: func(harness *submissionHarness) events.APIGatewayV2HTTPRequest {
				failed := cloneJob(pending)
				failed.Status = jobStatusFailed
				failed.Result = nil
				return withCreate(harness, createdReply(false, JobSubmissionNextFailed, failed))
			},
			wantStatus:  http.StatusInternalServerError,
			wantMessage: wantFailedFallbackMessage,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			harness := newSubmissionHarness(t)
			request := testCase.build(harness)

			response := harness.submitter.Handle(makeLambdaContext("arn:aws:lambda:us-east-1:123456789012:function:agent-parser:staging"), request)
			if response.StatusCode != testCase.wantStatus {
				t.Fatalf("預期回覆 %d，實際為 %d：%s", testCase.wantStatus, response.StatusCode, response.Body)
			}
			body := decodeAPIResponse(t, response)
			if body.Error != testCase.wantMessage || body.JobID != "" || body.Status != "" {
				t.Fatalf("回應只應帶白話的錯誤說明 %q：%+v", testCase.wantMessage, body)
			}
			requirePlainLanguage(t, response.Body)
			if (testCase.wantStatus == http.StatusBadRequest) != (testCase.wantErrorCode != 0) {
				t.Fatalf("測試資料有誤：只有 400 的案例要指定預期的錯誤代碼：狀態碼 %d、錯誤代碼 %d", testCase.wantStatus, int(testCase.wantErrorCode))
			}
			if testCase.wantErrorCode != 0 {
				// 每個 400 的紀錄多帶整數的 error_code 與它的說明。
				requireLogRecordWithErrorCode(t, harness.logs, testCase.wantLog, testCase.wantErrorCode, SubmissionRequestErrorMeaning(testCase.wantErrorCode))
			} else if testCase.wantLog != nil {
				record := requireLogRecord(t, harness.logs, testCase.wantLog)
				// 404、405、409、503 的 submit_rejected 紀錄不帶 error_code 與 error_meaning。
				if record["event"] == "submit_rejected" {
					if _, present := record["error_code"]; present {
						t.Fatalf("400 以外的 submit_rejected 紀錄不應帶 error_code：%v", record)
					}
					if _, present := record["error_meaning"]; present {
						t.Fatalf("400 以外的 submit_rejected 紀錄不應帶 error_meaning：%v", record)
					}
				}
			}
			// 紀錄可以有任務 ID、任務服務的操作與錯誤分類，但不可有文章網址、函式 ARN 或底層錯誤文字。
			requireNoSecretsInLogs(t, harness.logs, "blog.naver.com", "https://", "arn:aws", "權限不足", "回應遺失", "測試用的規則錯誤")
		})
	}
}
