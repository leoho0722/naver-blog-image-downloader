package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"
)

// TestRuntimeHandlerWiresParserSetupFailureIntoSubmitter 驗證正式組裝的處理器，會把 worker 的解析器狀態接給提交入口：
// 解析器設定失敗時提交回 503 且不呼叫任務服務，解析器就緒時回 202 並派送 (呼叫 create 與 confirm_dispatch 各一次)。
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
		// worker 依測試用的任務服務替身，組出正式組裝時使用的 worker。
		worker func(jobService JobServiceClient) *Worker
		// wantStatus 是預期的 HTTP 回應狀態碼。
		wantStatus int
		// wantJobServiceCalls 是預期任務服務收到的呼叫總數；零值代表不應呼叫任務服務。
		wantJobServiceCalls int
		// wantCalls 是預期的背景派送次數；零值代表不應派送。
		wantCalls int
	}{
		{
			name: "parser setup failed",
			worker: func(jobService JobServiceClient) *Worker {
				return workerWithProductionParser(jobService, clock, nil, errors.New("缺少 AI 設定"))
			},
			wantStatus: http.StatusServiceUnavailable,
		},
		{
			name: "parser ready",
			worker: func(jobService JobServiceClient) *Worker {
				return NewWorker(jobService, &countingParser{}, clock)
			},
			wantStatus:          http.StatusAccepted,
			wantJobServiceCalls: 2,
			wantCalls:           1,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			// 提交入口與 worker 共用同一個任務服務替身，正式環境也是同一個客戶端。
			jobService := newFakeJobService(t)
			jobService.createReplies = []createReply{createdReply(true, JobSubmissionNextDispatch, pending)}
			jobService.confirmDispatchReplies = []dispatchReply{dispatchOutcomeReply(JobSubmissionNextAccepted, fixtures["claimed"])}
			dispatcher := &fakeDispatcher{}
			handler := assembleHandler(jobService, dispatcher, testCase.worker(jobService))

			result, handleErr := handler.Handle(context.Background(), rawRequest)
			response, ok := result.(events.APIGatewayV2HTTPResponse)
			if handleErr != nil || !ok {
				t.Fatalf("提交事件應回傳 API 回應：result=%T err=%v", result, handleErr)
			}
			if response.StatusCode != testCase.wantStatus {
				t.Fatalf("預期回覆 %d，實際為 %d：%s", testCase.wantStatus, response.StatusCode, response.Body)
			}
			if jobService.CallCount() != testCase.wantJobServiceCalls || dispatcher.CallCount() != testCase.wantCalls {
				t.Fatalf("任務服務呼叫或派送數量不符：任務服務呼叫=%d 派送=%d", jobService.CallCount(), dispatcher.CallCount())
			}
		})
	}
}

// TestLambdaHandlerDirectErrorsUsePlainLanguage 驗證 Lambda 入口自己回的兩種錯誤（提交入口尚未設定、事件讀不成請求格式）
// 也使用白話說明，不提到 HTTP API 版本等內部用語；讀不成請求格式時和其他 400 一樣帶錯誤代碼，並寫一筆 submit_rejected 紀錄，不含事件的內容。
// 提交入口沒有設定任務服務與派送器，所以真的去呼叫它們時測試會當掉。
// spectra-scenario: photo-jobs / Name the reason for an event that is not an API Gateway request
func TestLambdaHandlerDirectErrorsUsePlainLanguage(t *testing.T) {
	logger, logs := newCapturedLogs()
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
		// wantRejected 是預期寫進 submit_rejected 紀錄的欄位；nil 代表這個案例不寫紀錄。
		wantRejected map[string]any
	}{
		{name: "submitter missing", handler: &lambdaHandler{}, raw: `{}`, wantStatus: http.StatusServiceUnavailable, wantMessage: serviceBusyMessage},
		{name: "request unreadable", handler: &lambdaHandler{submitter: &Submitter{logger: logger}}, raw: `{"headers":"private-header-text"}`, wantStatus: http.StatusBadRequest, wantMessage: requestFormatMessage + "（錯誤代碼：2042）",
			wantRejected: map[string]any{"level": "WARN", "http_status": 400.0, "reason": "unreadable_event", "error_code": 2042.0, "error_meaning": "事件不是 API Gateway 的請求格式"}},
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
			if testCase.wantRejected == nil {
				return
			}
			rejected := recordsWithEvent(logs.records(t), "submit_rejected")
			if len(rejected) != 1 {
				t.Fatalf("應寫一筆 submit_rejected：%s", logs.text())
			}
			requireNoSecretsInLogs(t, logs, "private-header-text", "json")
			for key, want := range testCase.wantRejected {
				if rejected[0][key] != want {
					t.Errorf("submit_rejected 的欄位 %q 不符：got=%v want=%v", key, rejected[0][key], want)
				}
			}
		})
	}
}
