package main

import (
	"context"
	"encoding/json"
	"errors"
	stdhtml "html"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// 照片挑選測試用的預期值。這些值獨立寫在測試裡，不引用正式程式的常數，正式值被改動時測試才會發現落差。
const (
	// wantNoBodyPhotoMessage 是模型沒有可用的挑選結果、規則也選不到照片時，預期給使用者看的失敗說明。
	wantNoBodyPhotoMessage = "無法判斷這篇文章的正文照片，請稍後重試。"
)

// requireNoProfileRequest 確認沒有任何圖片請求帶到作者頭像的路徑。
func requireNoProfileRequest(t *testing.T, article selectionArticle, requestedURLs []string) {
	t.Helper()
	for _, requestedURL := range requestedURLs {
		if strings.Contains(requestedURL, article.profilePath) {
			t.Fatalf("沒被選中的候選不得發出任何請求：%v", requestedURLs)
		}
	}
}

// TestParserSelectsBodyPhotosFromCandidates 驗證模型挑選候選 1 與 3 後，Go 只驗證這兩個候選並依文章順序發布，
// 候選 2（作者頭像）沒有任何請求；模型只被呼叫一次，請求用 structured outputs、沒有工具與圖片，
// 候選清單帶 3 個候選；挑選來源記為 model。候選 3 不符合 SmartEditor 圖片規則，所以發布 3 號就證明結果來自模型。
// spectra-scenario: backend-ai-photo-parser / Select body photos from the candidates
func TestParserSelectsBodyPhotosFromCandidates(t *testing.T) {
	article := newSelectionArticle(t, "pick-blog", "224238392301", "_photoImage")
	parser, messages, _, imageTransport := newParserTestHarness(selectionAnswer(1, 3), article.articleResponses, article.imageResponses)

	result, diagnostics, err := parser.Parse(context.Background(), article.canonicalURL)
	if err != nil {
		t.Fatalf("模型挑選候選 1 與 3 後應完成解析：%v", err)
	}
	requireSameJobResult(t, result, JobResult{
		TotalImages:         2,
		SuccessfulDownloads: 2,
		FailureDownloads:    0,
		ImageURLs:           []string{article.firstURL, article.thirdURL},
		Errors:              []string{},
	})
	if len(messages.calls) != 1 {
		t.Fatalf("每篇文章只應呼叫模型一次：calls=%d", len(messages.calls))
	}
	requireScriptedSelectionRequest(t, messages.calls[0], []int{1, 2, 3})
	requireNoProfileRequest(t, article, imageTransport.requestedURLs())
	if diagnostics.SelectionSource != wantSelectionSourceModel || diagnostics.PhotoCount != 2 || diagnostics.FailedPhotoCount != 0 {
		t.Fatalf("診斷資料應記錄挑選來源為模型與照片數：%+v", diagnostics)
	}
	if len(diagnostics.Calls) != 1 || diagnostics.Calls[0].Number != 1 || diagnostics.Calls[0].Outcome != "success" {
		t.Fatalf("應有一筆序號 1 的成功呼叫紀錄：%+v", diagnostics.Calls)
	}
}

// TestParserPublishesSelectedPhotosInArticleOrderWhateverOrderTheModelAnswers 驗證模型回答的編號次序顛倒時，
// 選中的候選仍依編號（文章順序）由小到大驗證與發布。
// spectra-scenario: backend-ai-photo-parser / Select body photos from the candidates
func TestParserPublishesSelectedPhotosInArticleOrderWhateverOrderTheModelAnswers(t *testing.T) {
	article := newSelectionArticle(t, "pick-blog", "224238392302", "_photoImage")
	parser, _, _, _ := newParserTestHarness(selectionAnswer(3, 1), article.articleResponses, article.imageResponses)

	result, _, err := parser.Parse(context.Background(), article.canonicalURL)
	if err != nil {
		t.Fatalf("模型回答的編號次序顛倒時仍應完成解析：%v", err)
	}
	if want := []string{article.firstURL, article.thirdURL}; !reflect.DeepEqual(result.ImageURLs, want) {
		t.Fatalf("應依文章順序發布：got=%v want=%v", result.ImageURLs, want)
	}
}

// TestParserPublishesModelSelectionResultOfRealClient 以正式 SDK client 連到本機模擬伺服器，驗證模型回應
// {"photo_ids": [1, 3]} 時，image_urls 有兩筆，第一筆是候選 1 的網址、第二筆是候選 3 的網址；
// 實際送出的請求本文帶 structured outputs 的 schema，沒有工具與圖片。
// spectra-scenario: backend-ai-photo-parser / Select body photos from the candidates / Model selection result
func TestParserPublishesModelSelectionResultOfRealClient(t *testing.T) {
	article := newSelectionArticle(t, "pick-blog", "224238392303", "_photoImage")
	reply := fakeAnthropicAnswerReply(t, `{"photo_ids": [1, 3]}`, fakeAnthropicUsage{input: 339, output: 16})
	server := newFakeAnthropicServer(t, func(int, []byte) fakeAnthropicReply { return reply })
	parser := newRealClientParser(t, server.URL, article.articleResponses, article.imageResponses)

	result, diagnostics, err := parser.Parse(context.Background(), article.canonicalURL)
	if err != nil {
		t.Fatalf("模型回應 photo_ids 為 1 與 3 時應完成解析：%v", err)
	}
	if want := []string{article.firstURL, article.thirdURL}; !reflect.DeepEqual(result.ImageURLs, want) {
		t.Fatalf("image_urls 應有兩筆，候選 1 在前、候選 3 在後：got=%v want=%v", result.ImageURLs, want)
	}
	bodies := server.requestBodies()
	if len(bodies) != 1 {
		t.Fatalf("應只送出一次模型請求：got=%d", len(bodies))
	}
	requireSelectionRequest(t, bodies[0], []int{1, 2, 3})
	wantCalls := []ModelCallRecord{{Number: 1, HTTPAttempts: fakeSingleHTTPAttempt, Outcome: "success", Tokens: ModelTokens{Input: 339, Output: 16}}}
	if !reflect.DeepEqual(diagnostics.Calls, wantCalls) {
		t.Fatalf("呼叫紀錄不符：\ngot =%+v\nwant=%+v", diagnostics.Calls, wantCalls)
	}
}

// TestParserUsesEditorRuleWhenModelFailsAfterRetries 驗證模型一直回 529，SDK 重試 2 次（共 3 次請求）仍失敗時，
// 改用 SmartEditor 圖片規則：只驗證 class 為 se-image-resource 的候選 1 與 3，作者頭像沒有被選中；
// 任務完成，挑選來源記為 heuristic_fallback，呼叫紀錄保留 API 錯誤、狀態碼與含重試的請求次數。
// spectra-scenario: backend-ai-photo-parser / Use the editor rule when the model fails
func TestParserUsesEditorRuleWhenModelFailsAfterRetries(t *testing.T) {
	article := newSelectionArticle(t, "rule-blog", "224238392305", "se-image-resource")
	overloaded := fakeAnthropicErrorReply(t, 529, "overloaded_error", "Overloaded", map[string]string{fakeRetryAfterMsHeader: "0"})
	server := newFakeAnthropicServer(t, func(int, []byte) fakeAnthropicReply { return overloaded })
	parser := newRealClientParser(t, server.URL, article.articleResponses, article.imageResponses)

	result, diagnostics, err := parser.Parse(context.Background(), article.canonicalURL)
	if err != nil {
		t.Fatalf("模型失敗時應改用規則並完成解析：%v", err)
	}
	requireSameJobResult(t, result, JobResult{
		TotalImages:         2,
		SuccessfulDownloads: 2,
		FailureDownloads:    0,
		ImageURLs:           []string{article.firstURL, article.thirdURL},
		Errors:              []string{},
	})
	// 1 次原始請求加上最多 2 次重試，共 3 次。
	if got := len(server.requestBodies()); got != 3 {
		t.Fatalf("最多只能重試 2 次，共 3 次請求：got=%d", got)
	}
	if diagnostics.SelectionSource != wantSelectionSourceFallback {
		t.Fatalf("改用規則時挑選來源應是 heuristic_fallback：%+v", diagnostics)
	}
	wantCalls := []ModelCallRecord{{Number: 1, HTTPAttempts: fakeExhaustedHTTPAttempts, Outcome: "api_error", HTTPStatus: 529, APIErrorType: "overloaded_error"}}
	if !reflect.DeepEqual(diagnostics.Calls, wantCalls) {
		t.Fatalf("重試用完的呼叫應記錄 API 錯誤、狀態碼 529 與含重試的 3 次請求：\ngot =%+v\nwant=%+v", diagnostics.Calls, wantCalls)
	}
}

// TestParserUsesEditorRuleWithoutRetryWhenModelRejectsKey 驗證 401 金鑰錯誤不是暫時性錯誤，只請求一次、不重試，
// 同樣改用 SmartEditor 圖片規則完成任務，並記錄狀態碼 401 與錯誤類型。
func TestParserUsesEditorRuleWithoutRetryWhenModelRejectsKey(t *testing.T) {
	article := newSelectionArticle(t, "rule-blog", "224238392306", "se-image-resource")
	rejected := fakeAnthropicErrorReply(t, 401, "authentication_error", "invalid x-api-key", nil)
	server := newFakeAnthropicServer(t, func(int, []byte) fakeAnthropicReply { return rejected })
	parser := newRealClientParser(t, server.URL, article.articleResponses, article.imageResponses)

	result, diagnostics, err := parser.Parse(context.Background(), article.canonicalURL)
	if err != nil {
		t.Fatalf("金鑰被拒絕時應改用規則並完成解析：%v", err)
	}
	if want := []string{article.firstURL, article.thirdURL}; !reflect.DeepEqual(result.ImageURLs, want) {
		t.Fatalf("應發布規則選中的照片：got=%v want=%v", result.ImageURLs, want)
	}
	if got := len(server.requestBodies()); got != 1 {
		t.Fatalf("401 不是暫時性錯誤，不應重試：requests=%d", got)
	}
	wantCalls := []ModelCallRecord{{Number: 1, HTTPAttempts: fakeSingleHTTPAttempt, Outcome: "api_error", HTTPStatus: 401, APIErrorType: "authentication_error"}}
	if !reflect.DeepEqual(diagnostics.Calls, wantCalls) || diagnostics.SelectionSource != wantSelectionSourceFallback {
		t.Fatalf("應記錄狀態碼 401 與錯誤類型，挑選來源為規則：%+v", diagnostics)
	}
}

// TestParserFailsWhenModelFailsAndEditorRuleSelectsNothing 驗證模型呼叫失敗、文章又是舊版編輯器的結構
// （候選存在，但沒有 se-image-resource 的正文照片）時，規則選不到任何候選，任務以固定的白話說明失敗，
// 沒有任何圖片請求。
func TestParserFailsWhenModelFailsAndEditorRuleSelectsNothing(t *testing.T) {
	first := parserImageURL("article/old-1.jpg", "w400", "old-1")
	second := parserImageURL("article/old-2.jpg", "w400", "old-2")
	body := `<html><body><p>옛날 편집기 본문</p><img class="_photoImage" src="` + stdhtml.EscapeString(first) + `"><img src="` + stdhtml.EscapeString(second) + `"></body></html>`
	canonicalURL, articleResponses := articleWithoutFrame(t, "old-blog", "224238392307", body, http.StatusOK)
	parser, messages, _, imageTransport := newParserTestHarness("", articleResponses, map[string]parserHTTPResponse{})
	messages.err = errors.New("連線被重設")

	result, diagnostics, err := parser.Parse(context.Background(), canonicalURL)
	if !errors.Is(err, errNoBodyPhotoSelected) || err.Error() != wantNoBodyPhotoMessage {
		t.Fatalf("規則也選不到候選時應以固定的白話說明失敗：err=%v", err)
	}
	if len(result.ImageURLs) != 0 || len(imageTransport.requestedURLs()) != 0 {
		t.Fatalf("失敗時不應提供圖片清單，也不應請求圖片：result=%+v requests=%v", result, imageTransport.requestedURLs())
	}
	if diagnostics.SelectionSource != wantSelectionSourceFallback || len(diagnostics.Calls) != 1 || diagnostics.Calls[0].Outcome != "transport_error" {
		t.Fatalf("應記錄連線錯誤與改用規則：%+v", diagnostics)
	}
}

// TestParserTreatsUnusableModelResponseAsFailureAndUsesEditorRule 驗證模型回應無法使用時，改用 SmartEditor 圖片規則：
// 不認得的編號、重複的編號、格式不符的內容、不是正常結束的回應與 code fence 都一樣。
// 規則只選中候選 1（候選 3 不符合規則），所以結果能證明用的是規則；呼叫紀錄記為 unverifiable。
// spectra-scenario: backend-ai-photo-parser / Reject an unknown candidate number
func TestParserTreatsUnusableModelResponseAsFailureAndUsesEditorRule(t *testing.T) {
	cases := []struct {
		// name 是這個情境的說明，也是子測試的名稱。
		name string
		// answer 是模型回應的文字；message 不為 nil 時不使用。
		answer string
		// message 不為 nil 時，直接當作模型的回應（用來模擬停止原因不對或出現工具呼叫）。
		message *anthropic.Message
	}{
		{name: "不認得的候選編號", answer: `{"photo_ids":[1,9]}`},
		{name: "重複的候選編號", answer: `{"photo_ids":[1,1]}`},
		{name: "編號為 0", answer: `{"photo_ids":[0]}`},
		{name: "編號為負數", answer: `{"photo_ids":[-1]}`},
		{name: "編號不是整數", answer: `{"photo_ids":[1,"3"]}`},
		{name: "photo_ids 是 null", answer: `{"photo_ids":null}`},
		{name: "缺少 photo_ids", answer: `{}`},
		{name: "多出未定義的欄位", answer: `{"photo_ids":[1],"image_urls":["https://example.test/a.jpg"]}`},
		{name: "物件後面有多餘文字", answer: `{"photo_ids":[1,3]} 以上是答案`},
		{name: "包在 code fence 裡", answer: "```json\n{\"photo_ids\":[1,3]}\n```"},
		{name: "不是 JSON", answer: "我直接回答。"},
		{name: "只有空白", answer: "  \n "},
		{
			name: "回應被截斷（停止原因不是正常結束）",
			message: &anthropic.Message{
				StopReason: anthropic.StopReasonMaxTokens,
				Content:    []anthropic.ContentBlockUnion{{Type: "text", Text: `{"photo_ids":[1,3]}`}},
			},
		},
		{
			name: "模型拒絕回答",
			message: &anthropic.Message{
				StopReason: anthropic.StopReasonRefusal,
				Content:    []anthropic.ContentBlockUnion{{Type: "text", Text: `{"photo_ids":[1,3]}`}},
			},
		},
		{
			name: "出現工具呼叫",
			message: &anthropic.Message{
				StopReason: anthropic.StopReasonEndTurn,
				Content:    []anthropic.ContentBlockUnion{{Type: "tool_use", ID: "toolu_unexpected", Name: "read_article", Input: json.RawMessage(`{}`)}},
			},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			article := newSelectionArticle(t, "unusable-blog", "224238392310", "_photoImage")
			parser, messages, _, imageTransport := newParserTestHarness(testCase.answer, article.articleResponses, article.imageResponses)
			if testCase.message != nil {
				messages.replies[0] = testCase.message
			}

			result, diagnostics, err := parser.Parse(context.Background(), article.canonicalURL)
			if err != nil {
				t.Fatalf("模型回應無法使用時應改用規則並完成解析：%v", err)
			}
			requireSameJobResult(t, result, JobResult{
				TotalImages:         1,
				SuccessfulDownloads: 1,
				FailureDownloads:    0,
				ImageURLs:           []string{article.firstURL},
				Errors:              []string{},
			})
			if len(messages.calls) != 1 {
				t.Fatalf("模型只應被呼叫一次，不得重送：calls=%d", len(messages.calls))
			}
			if diagnostics.SelectionSource != wantSelectionSourceFallback {
				t.Fatalf("挑選來源應是 heuristic_fallback：%+v", diagnostics)
			}
			if len(diagnostics.Calls) != 1 || diagnostics.Calls[0].Outcome != "unverifiable" {
				t.Fatalf("無法使用的回應應記為 unverifiable：%+v", diagnostics.Calls)
			}
			for _, requestedURL := range imageTransport.requestedURLs() {
				if strings.Contains(requestedURL, "pick-3") || strings.Contains(requestedURL, article.profilePath) {
					t.Fatalf("規則沒有選中的候選不得被請求：%v", imageTransport.requestedURLs())
				}
			}
		})
	}
}

// TestParserCrossChecksEmptyModelSelection 驗證模型沒有選任何候選時，用 SmartEditor 圖片規則交叉核對：
// 規則也選不到任何候選（候選都是貼圖）就以空陣列完成，挑選來源仍是模型，沒有任何圖片請求；
// 規則選得到照片時，視為回應無法使用，改發布規則選中的照片。
// spectra-scenario: backend-ai-photo-parser / Cross-check an empty model selection
func TestParserCrossChecksEmptyModelSelection(t *testing.T) {
	t.Run("the editor rule selects nothing either", func(t *testing.T) {
		sticker1 := parserImageURL("sticker/emoji-1.png", "w100", "emoji-1")
		sticker2 := parserImageURL("sticker/emoji-2.png", "w100", "emoji-2")
		body := `<html><body><div class="se-main-container"><p>본문입니다.</p>` +
			photoTag("se-sticker-image", sticker1) + photoTag("se-sticker-image", sticker2) + `</div></body></html>`
		canonicalURL, _, articleResponses := articleWithFrame(t, "cross-blog", "224238392311", body)
		parser, messages, _, imageTransport := newParserTestHarness(selectionAnswer(), articleResponses, map[string]parserHTTPResponse{})

		result, diagnostics, err := parser.Parse(context.Background(), canonicalURL)
		if err != nil {
			t.Fatalf("模型與規則都認為沒有正文照片時應以空陣列完成：%v", err)
		}
		requireSameJobResult(t, result, JobResult{ImageURLs: []string{}, Errors: []string{}})
		if len(messages.calls) != 1 || len(imageTransport.requestedURLs()) != 0 {
			t.Fatalf("應呼叫模型一次且沒有圖片請求：calls=%d requests=%v", len(messages.calls), imageTransport.requestedURLs())
		}
		if diagnostics.SelectionSource != wantSelectionSourceModel || len(diagnostics.Calls) != 1 || diagnostics.Calls[0].Outcome != "success" {
			t.Fatalf("雙方一致時挑選來源應是模型、呼叫記為成功：%+v", diagnostics)
		}
	})

	t.Run("the editor rule selects photos", func(t *testing.T) {
		article := newSelectionArticle(t, "cross-blog", "224238392312", "se-image-resource")
		parser, _, _, _ := newParserTestHarness(selectionAnswer(), article.articleResponses, article.imageResponses)

		result, diagnostics, err := parser.Parse(context.Background(), article.canonicalURL)
		if err != nil {
			t.Fatalf("規則選得到照片時應改發布規則的結果：%v", err)
		}
		if want := []string{article.firstURL, article.thirdURL}; !reflect.DeepEqual(result.ImageURLs, want) {
			t.Fatalf("應發布規則選中的照片：got=%v want=%v", result.ImageURLs, want)
		}
		if diagnostics.SelectionSource != wantSelectionSourceFallback || len(diagnostics.Calls) != 1 || diagnostics.Calls[0].Outcome != "unverifiable" {
			t.Fatalf("空答案與規則不一致時應視為回應無法使用：%+v", diagnostics)
		}
	})
}

// TestParserUsesEditorRuleWithoutModelWhenCandidatesExceedLimit 驗證候選超過 200 張時不呼叫模型，直接用
// SmartEditor 圖片規則：規則選得到照片就完成並記為 heuristic_fallback，沒被規則選中的候選沒有任何請求；
// 規則選不到任何候選就以固定的白話說明失敗。
func TestParserUsesEditorRuleWithoutModelWhenCandidatesExceedLimit(t *testing.T) {
	// candidateCountAboveLimit 是比候選數量上限（200 張）多一張的候選數。
	const candidateCountAboveLimit = 201

	t.Run("the editor rule selects photos", func(t *testing.T) {
		canonicalURL, articleResponses, imageResponses, wantURLs := manyPhotoArticle(t, "224238392313", candidateCountAboveLimit, 1, candidateCountAboveLimit)
		parser, messages, _, imageTransport := newParserTestHarness(selectionAnswer(1), articleResponses, imageResponses)

		result, diagnostics, err := parser.Parse(context.Background(), canonicalURL)
		if err != nil {
			t.Fatalf("候選過多時應直接用規則完成：%v", err)
		}
		requireSameJobResult(t, result, JobResult{
			TotalImages:         2,
			SuccessfulDownloads: 2,
			FailureDownloads:    0,
			ImageURLs:           wantURLs,
			Errors:              []string{},
		})
		if len(messages.calls) != 0 || len(diagnostics.Calls) != 0 {
			t.Fatalf("候選過多時不應呼叫模型：calls=%d records=%+v", len(messages.calls), diagnostics.Calls)
		}
		if diagnostics.SelectionSource != wantSelectionSourceFallback {
			t.Fatalf("挑選來源應是 heuristic_fallback：%+v", diagnostics)
		}
		// 只有規則選中的兩張各請求原圖與高畫質版本，共 4 次請求。
		if got := len(imageTransport.requestedURLs()); got != 4 {
			t.Fatalf("只應請求規則選中的兩張照片：requests=%d", got)
		}
	})

	t.Run("the editor rule selects nothing", func(t *testing.T) {
		canonicalURL, articleResponses, imageResponses, _ := manyPhotoArticle(t, "224238392314", candidateCountAboveLimit)
		parser, messages, _, imageTransport := newParserTestHarness(selectionAnswer(1), articleResponses, imageResponses)

		_, diagnostics, err := parser.Parse(context.Background(), canonicalURL)
		if !errors.Is(err, errNoBodyPhotoSelected) {
			t.Fatalf("候選過多且規則選不到任何候選時應失敗：%v", err)
		}
		if len(messages.calls) != 0 || len(imageTransport.requestedURLs()) != 0 || diagnostics.SelectionSource != wantSelectionSourceFallback {
			t.Fatalf("不應呼叫模型或請求圖片：calls=%d requests=%v diagnostics=%+v", len(messages.calls), imageTransport.requestedURLs(), diagnostics)
		}
	})
}

// 模擬 Anthropic API 的測試用常數。
const (
	// fakeSingleHTTPAttempt 是模型呼叫第一次請求就成功（沒有任何重試）時，紀錄預期的 HTTP 請求次數。
	fakeSingleHTTPAttempt = 1
	// fakeRetriedHTTPAttempts 是第一次請求回 529、SDK 重試一次後成功時，紀錄預期的 HTTP 請求次數。
	fakeRetriedHTTPAttempts = 2
	// fakeExhaustedHTTPAttempts 是一直回 529 直到 SDK 重試用完時，紀錄預期的 HTTP 請求次數：原本的 1 次加上 2 次重試。
	fakeExhaustedHTTPAttempts = 3
)

// TestParserRetriesOverloadedModelResponse 驗證模型第一次請求收到 529 overloaded 後，SDK 會重試並成功完成解析；
// 只有一次模型呼叫，伺服器共收到 2 次請求，呼叫紀錄的請求次數為 2；請求用 structured outputs。
// spectra-scenario: backend-ai-photo-parser / Retry an overloaded model response
func TestParserRetriesOverloadedModelResponse(t *testing.T) {
	canonicalURL, articleResponses, imageResponses, wantURLs := twoPhotoArticle(t, "retry-blog", "224238392270")
	overloaded := fakeAnthropicErrorReply(t, 529, "overloaded_error", "Overloaded", map[string]string{fakeRetryAfterMsHeader: "0"})
	answer := fakeAnthropicAnswerReply(t, fakeCorrectAnswer, fakeAnthropicUsage{input: 200, output: 20})
	server := newFakeAnthropicServer(t, func(attempt int, _ []byte) fakeAnthropicReply {
		if attempt == 1 {
			return overloaded
		}
		return answer
	})
	parser := newRealClientParser(t, server.URL, articleResponses, imageResponses)

	result, diagnostics, err := parser.Parse(context.Background(), canonicalURL)
	if err != nil {
		t.Fatalf("第一次請求回 529、重試成功後應完成解析：%v", err)
	}
	if !reflect.DeepEqual(result.ImageURLs, wantURLs) {
		t.Fatalf("應發布 Go 驗證的網址：got=%v want=%v", result.ImageURLs, wantURLs)
	}
	bodies := server.requestBodies()
	if len(bodies) != 2 {
		t.Fatalf("應收到 1 次被拒絕與 1 次重試成功，共 2 次請求：got=%d", len(bodies))
	}
	for _, body := range bodies {
		requireSelectionRequest(t, body, []int{1, 2})
	}
	// 只有一次模型呼叫，它含 1 次被拒絕與 1 次重試，共 2 次請求。
	wantCalls := []ModelCallRecord{{Number: 1, HTTPAttempts: fakeRetriedHTTPAttempts, Outcome: "success", Tokens: ModelTokens{Input: 200, Output: 20}}}
	if !reflect.DeepEqual(diagnostics.Calls, wantCalls) || diagnostics.SelectionSource != wantSelectionSourceModel {
		t.Fatalf("重試成功後應只有一筆含 2 次請求的成功紀錄，挑選來源為模型：%+v", diagnostics)
	}
}

// TestParserRetryWaitEndsAtParseDeadline 驗證回應要求等很久才能重試時，等待會在解析期限到時結束，不再重試，
// 並記為沒有 API 回應的 transport_error；解析期限已到，所以不退回規則，任務以「模型暫時無法完成」失敗。
func TestParserRetryWaitEndsAtParseDeadline(t *testing.T) {
	canonicalURL, articleResponses, imageResponses, _ := twoPhotoArticle(t, "retry-blog", "224238392273")
	// 回應要求等待一分鐘才重試，但解析期限只有 300 毫秒。
	overloaded := fakeAnthropicErrorReply(t, 529, "overloaded_error", "Overloaded", map[string]string{fakeRetryAfterMsHeader: "60000"})
	server := newFakeAnthropicServer(t, func(int, []byte) fakeAnthropicReply { return overloaded })
	parser := newRealClientParser(t, server.URL, articleResponses, imageResponses)
	parser.maxWindow = 300 * time.Millisecond
	parser.reserve = 0

	_, diagnostics, err := parser.Parse(context.Background(), canonicalURL)
	if !errors.Is(err, errModelUnavailable) {
		t.Fatalf("解析期限到了應回模型暫時無法完成，不得退回規則：%v", err)
	}
	if diagnostics.Elapsed > 30*time.Second {
		t.Fatalf("重試等待不應超過解析期限：elapsed=%v", diagnostics.Elapsed)
	}
	if got := len(server.requestBodies()); got != 1 {
		t.Fatalf("期限到了就不再重試：requests=%d", got)
	}
	if len(diagnostics.Calls) != 1 || diagnostics.Calls[0].Outcome != "transport_error" || diagnostics.Calls[0].HTTPStatus != 0 {
		t.Fatalf("期限到了沒有拿到最終 API 回應，應記為 transport_error：%+v", diagnostics.Calls)
	}
	if diagnostics.Calls[0].HTTPAttempts != fakeSingleHTTPAttempt {
		t.Fatalf("重試等待被期限中斷時，只算已送出的 1 次請求：%+v", diagnostics.Calls[0])
	}
	if diagnostics.SelectionSource != "" {
		t.Fatalf("期限已到時沒有完成任何挑選：%+v", diagnostics)
	}
}

// TestParserRecordsModelCallTokensEvenWhenResponseIsUnusable 驗證模型回應能用或不能用，呼叫紀錄都保留 token 用量：
// 能用的記為 success，不認得的編號記為 unverifiable；紀錄序號為 1，token 合計等於這一次呼叫的用量。
func TestParserRecordsModelCallTokensEvenWhenResponseIsUnusable(t *testing.T) {
	usage := anthropic.Usage{InputTokens: 111, OutputTokens: 12, CacheCreationInputTokens: 13, CacheReadInputTokens: 14}
	wantTokens := ModelTokens{Input: 111, Output: 12, CacheCreation: 13, CacheRead: 14}
	cases := []struct {
		// name 是這個情境的說明，也是子測試的名稱。
		name string
		// answer 是模型的回答。
		answer string
		// wantOutcome 是預期的呼叫結果分類。
		wantOutcome string
	}{
		{name: "回應可用", answer: selectionAnswer(1, 3), wantOutcome: "success"},
		{name: "回應有不認得的編號", answer: selectionAnswer(1, 9), wantOutcome: "unverifiable"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			article := newSelectionArticle(t, "usage-blog", "224238392274", "_photoImage")
			parser, messages, _, _ := newParserTestHarness(testCase.answer, article.articleResponses, article.imageResponses)
			messages.replies[0].Usage = usage

			_, diagnostics, err := parser.Parse(context.Background(), article.canonicalURL)
			if err != nil {
				t.Fatalf("應完成解析：%v", err)
			}
			want := []ModelCallRecord{{Number: 1, Outcome: testCase.wantOutcome, Tokens: wantTokens}}
			if !reflect.DeepEqual(diagnostics.Calls, want) {
				t.Fatalf("呼叫紀錄應保留 token 用量：\ngot =%+v\nwant=%+v", diagnostics.Calls, want)
			}
			if diagnostics.TotalTokens() != wantTokens {
				t.Fatalf("token 合計應等於這一次呼叫的用量：%+v", diagnostics.TotalTokens())
			}
		})
	}
}

// cancelAfterResponseRoundTripper 先向底層替身取得回應，在回傳回應之前取消解析期限，
// 模擬文章剛讀完的同一刻解析期限到了。
type cancelAfterResponseRoundTripper struct {
	// inner 是實際提供回應的替身傳輸層。
	inner http.RoundTripper
	// cancel 是取消解析期限用的函式，底層回應準備好之後呼叫。
	cancel context.CancelFunc
}

// RoundTrip 向底層替身取得回應，再取消解析期限，最後把回應原樣回傳。
func (transport cancelAfterResponseRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := transport.inner.RoundTrip(request)
	transport.cancel()
	return response, err
}

// TestParserDoesNotStartModelCallAfterParseDeadline 驗證文章已讀完、也有候選，但解析期限剛好到了時，
// 不會送出模型呼叫，直接以「模型暫時無法完成」失敗，沒有模型呼叫紀錄也沒有圖片請求。
// spectra-scenario: backend-ai-photo-parser / Stop extraction at the job deadline
func TestParserDoesNotStartModelCallAfterParseDeadline(t *testing.T) {
	const (
		// blogID 是這個測試使用的假部落格 ID。
		blogID = "deadline-final-blog"
		// logNo 是這個測試使用的假文章編號。
		logNo = "224238392295"
	)
	a400 := parserImageURL("article/final-a.jpg", "w400", "final-a")
	canonicalURL, articleResponses := articleWithoutFrame(t, blogID, logNo, imageArticleBody(a400), http.StatusOK)
	parser, messages, _, imageTransport := newParserTestHarness(selectionAnswer(1), articleResponses, map[string]parserHTTPResponse{a400: parserImageResponse(2, 2)})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	parser.articleClient = newRestrictedHTTPClient(approvedArticleHosts, parserHTTPTimeout, cancelAfterResponseRoundTripper{
		inner:  &parserRoundTripper{responses: articleResponses},
		cancel: cancel,
	})

	result, diagnostics, err := parser.Parse(ctx, canonicalURL)
	if !errors.Is(err, errModelUnavailable) || len(messages.calls) != 0 {
		t.Fatalf("文章讀完時解析期限已到，不得送出模型呼叫：err=%v calls=%d", err, len(messages.calls))
	}
	if len(result.ImageURLs) != 0 || len(diagnostics.Calls) != 0 || len(imageTransport.requestedURLs()) != 0 {
		t.Fatalf("不應提供結果、呼叫紀錄或圖片請求：result=%+v calls=%+v requests=%v", result, diagnostics.Calls, imageTransport.requestedURLs())
	}
}

// TestParserDoesNotUseEditorRuleWhenDeadlinePassesDuringModelCall 驗證模型呼叫途中解析期限到了而失敗時，
// 不退回 SmartEditor 圖片規則（驗證也已經沒有時間），任務以「模型暫時無法完成」失敗，沒有任何圖片請求；
// 已送出的模型呼叫仍記為 transport_error。
// spectra-scenario: backend-ai-photo-parser / Stop extraction at the job deadline
func TestParserDoesNotUseEditorRuleWhenDeadlinePassesDuringModelCall(t *testing.T) {
	article := newSelectionArticle(t, "deadline-model-blog", "224238392296", "se-image-resource")
	parser, _, _, imageTransport := newParserTestHarness("", article.articleResponses, article.imageResponses)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	modelRequests := 0
	parser.messages = messageCreateFunc(func(context.Context, anthropic.MessageNewParams, ...option.RequestOption) (*anthropic.Message, error) {
		modelRequests++
		// 模型呼叫途中解析期限到了。
		cancel()
		return nil, context.Canceled
	})

	result, diagnostics, err := parser.Parse(ctx, article.canonicalURL)
	if !errors.Is(err, errModelUnavailable) || modelRequests != 1 {
		t.Fatalf("期限到了不得退回規則：err=%v requests=%d", err, modelRequests)
	}
	if len(result.ImageURLs) != 0 || len(imageTransport.requestedURLs()) != 0 {
		t.Fatalf("不應提供結果或請求圖片：result=%+v requests=%v", result, imageTransport.requestedURLs())
	}
	if len(diagnostics.Calls) != 1 || diagnostics.Calls[0].Outcome != "transport_error" || diagnostics.SelectionSource != "" {
		t.Fatalf("已送出的模型呼叫應記為 transport_error，且沒有挑選來源：%+v", diagnostics)
	}
}
