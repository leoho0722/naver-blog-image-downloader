package main

import (
	"net/http"
	"reflect"
	"slices"
	"testing"
	"time"
)

// 「文章不存在」測試共用的網址與預期值。預期值獨立寫在測試裡，不引用正式程式的常數，正式值被改動時測試才會發現落差。
const (
	// missingArticleURL 是任務的文章網址，也是桌面版文章頁。
	missingArticleURL = "https://blog.naver.com/user/12345"
	// missingArticleFrameURL 是桌面版文章頁內嵌的 mainFrame 網址。
	missingArticleFrameURL = "https://blog.naver.com/PostView.naver?blogId=user&logNo=12345"
	// missingArticleMobileURL 是同一篇文章的手機版文章頁。
	missingArticleMobileURL = "https://m.blog.naver.com/user/12345"
	// missingArticleMobileErrorURL 是 Naver 手機版的錯誤頁：文章不存在時，手機版文章頁會轉到這裡，狀態碼是 200。
	missingArticleMobileErrorURL = "https://m.blog.naver.com/MobileErrorView.naver?errorType=noPost&pushNavigation=false"
	// missingArticleOtherURL 是另一篇文章的網址，用來模擬桌面版轉到別篇文章。
	missingArticleOtherURL = "https://blog.naver.com/other/67890"
	// missingArticleHTMLType 是假文章頁使用的 Content-Type。
	missingArticleHTMLType = "text/html; charset=utf-8"
	// missingArticleDesktopWithFrame 是內嵌 mainFrame 的桌面版文章頁。
	missingArticleDesktopWithFrame = `<html><body><iframe id="mainFrame" src="/PostView.naver?blogId=user&amp;logNo=12345"></iframe></body></html>`
	// missingArticleDeletedNotice 是 Naver 以刪除說明取代文章內容的頁面，寫法照抄真實頁面：說明在 script 的 alert 裡。
	missingArticleDeletedNotice = `<html><body><script language="JavaScript" >
        alert("게시물이 삭제되었거나 다른 페이지로 변경되었습니다.");
      location.href = 'https://section.blog.naver.com';
    </script></body></html>`
	// missingArticleWithoutBody 是狀態碼 200、但沒有正文的頁面，例如不公開的文章。
	missingArticleWithoutBody = `<html><body><script>alert("비공개 글 입니다.");</script></body></html>`
	// missingArticleMessage 是文章不存在時，預期保存給使用者看的說明，和 Python 的一般任務是同一句。
	missingArticleMessage = "找不到這篇文章，可能已被刪除，或網址有誤。"
	// missingArticleCategory 是文章不存在時，預期寫進任務結果與紀錄的分類代號。
	missingArticleCategory = "article_not_found"
)

// newMissingArticleWorker 組出處理 missingArticleURL 這篇文章的 worker 與它使用的替身：任務服務、模型，以及文章與圖片兩個請求記錄器。
func newMissingArticleWorker(t *testing.T, articleResponses, imageResponses map[string]parserHTTPResponse) (*workerHarness, *scriptedParserMessages, *parserRoundTripper, *parserRoundTripper, Job) {
	t.Helper()
	pending := loadAIPhotoJobFixtures(t)["new_pending"]
	pending.BlogURL = missingArticleURL
	claimedAt := pending.CreatedAt + 30
	parser, messages, articleTransport, imageTransport := newParserTestHarness(selectionAnswer(1), articleResponses, imageResponses)
	harness := newWorkerHarness(t, parser, fixedClock{now: time.Unix(claimedAt, 0).UTC()}, claimedJobOf(pending, claimedAt))
	return harness, messages, articleTransport, imageTransport, pending
}

// TestWorkerTellsMissingArticleFromUnreadableOne 逐一驗證 Naver 的各種回應該算「文章不存在」還是「讀不到文章」：
// 不存在時送出的結果帶 failure_category 與固定說明，讀不到時不帶 failure_category；
// 兩種都不呼叫模型、不請求圖片，讀取頁面的順序與次數也和沒有這個判斷時一樣。
// spectra-scenario: backend-ai-photo-parser / 分辨不存在與讀不到
// spectra-scenario: backend-ai-photo-parser / 分辨不存在與讀不到 / 回應與失敗種類
// spectra-scenario: photo-jobs / 兩種任務對不存在的文章有相同的結果
// spectra-scenario: photo-jobs / 兩種任務對不存在的文章有相同的結果 / 不存在的文章
// spectra-scenario: photo-jobs / 其他失敗不當成文章不存在
// spectra-scenario: photo-jobs / 其他失敗不當成文章不存在 / 不算不存在的情況
func TestWorkerTellsMissingArticleFromUnreadableOne(t *testing.T) {
	page := func(status int, body string) parserHTTPResponse {
		return parserResponse(status, missingArticleHTMLType, body)
	}
	cases := []struct {
		// name 是這個情境的說明，也是子測試的名稱。
		name string
		// articleResponses 是各文章頁面的假回應。
		articleResponses map[string]parserHTTPResponse
		// wantRequests 是預期依序請求的文章頁面。
		wantRequests []string
		// wantMissing 為 true 代表預期以「文章不存在」失敗；為 false 代表預期以「讀不到文章」失敗。
		wantMissing bool
	}{
		{
			name: "桌面版有 mainFrame，mainFrame 與手機版都回 404",
			articleResponses: map[string]parserHTTPResponse{
				missingArticleURL:       page(http.StatusOK, missingArticleDesktopWithFrame),
				missingArticleFrameURL:  page(http.StatusNotFound, missingArticleDeletedNotice),
				missingArticleMobileURL: page(http.StatusNotFound, ""),
			},
			wantRequests: []string{missingArticleURL, missingArticleFrameURL, missingArticleMobileURL},
			wantMissing:  true,
		},
		{
			name: "桌面版回 404，手機版轉到錯誤頁",
			articleResponses: map[string]parserHTTPResponse{
				missingArticleURL:            page(http.StatusNotFound, ""),
				missingArticleMobileURL:      parserRedirect(missingArticleMobileErrorURL),
				missingArticleMobileErrorURL: page(http.StatusOK, missingArticleWithoutBody),
			},
			wantRequests: []string{missingArticleURL, missingArticleMobileURL, missingArticleMobileErrorURL},
			wantMissing:  true,
		},
		{
			name: "桌面版回 200 但只有刪除說明，手機版轉到錯誤頁",
			articleResponses: map[string]parserHTTPResponse{
				missingArticleURL:            page(http.StatusOK, missingArticleDeletedNotice),
				missingArticleMobileURL:      parserRedirect(missingArticleMobileErrorURL),
				missingArticleMobileErrorURL: page(http.StatusOK, missingArticleWithoutBody),
			},
			wantRequests: []string{missingArticleURL, missingArticleMobileURL, missingArticleMobileErrorURL},
			wantMissing:  true,
		},
		{
			name: "桌面版有 mainFrame，mainFrame 回 200 但只有刪除說明",
			articleResponses: map[string]parserHTTPResponse{
				missingArticleURL:            page(http.StatusOK, missingArticleDesktopWithFrame),
				missingArticleFrameURL:       page(http.StatusOK, missingArticleDeletedNotice),
				missingArticleMobileURL:      parserRedirect(missingArticleMobileErrorURL),
				missingArticleMobileErrorURL: page(http.StatusOK, missingArticleWithoutBody),
			},
			wantRequests: []string{missingArticleURL, missingArticleFrameURL, missingArticleMobileURL, missingArticleMobileErrorURL},
			wantMissing:  true,
		},
		{
			name: "桌面版回 503，手機版回 200 但只有刪除說明",
			articleResponses: map[string]parserHTTPResponse{
				missingArticleURL:       page(http.StatusServiceUnavailable, ""),
				missingArticleMobileURL: page(http.StatusOK, missingArticleDeletedNotice),
			},
			wantRequests: []string{missingArticleURL, missingArticleMobileURL},
			wantMissing:  true,
		},
		{
			name: "桌面版回 503，手機版回 404",
			articleResponses: map[string]parserHTTPResponse{
				missingArticleURL:       page(http.StatusServiceUnavailable, ""),
				missingArticleMobileURL: page(http.StatusNotFound, ""),
			},
			wantRequests: []string{missingArticleURL, missingArticleMobileURL},
			wantMissing:  true,
		},
		{
			name: "不公開：mainFrame 與手機版都回 200，沒有正文",
			articleResponses: map[string]parserHTTPResponse{
				missingArticleURL:       page(http.StatusOK, missingArticleDesktopWithFrame),
				missingArticleFrameURL:  page(http.StatusOK, missingArticleWithoutBody),
				missingArticleMobileURL: page(http.StatusOK, missingArticleWithoutBody),
			},
			wantRequests: []string{missingArticleURL, missingArticleFrameURL, missingArticleMobileURL},
		},
		{
			name: "桌面版與手機版都回 503",
			articleResponses: map[string]parserHTTPResponse{
				missingArticleURL:       page(http.StatusServiceUnavailable, ""),
				missingArticleMobileURL: page(http.StatusServiceUnavailable, ""),
			},
			wantRequests: []string{missingArticleURL, missingArticleMobileURL},
		},
		{
			name: "桌面版轉到另一篇文章，那一篇回 404",
			articleResponses: map[string]parserHTTPResponse{
				missingArticleURL:       parserRedirect(missingArticleOtherURL),
				missingArticleOtherURL:  page(http.StatusNotFound, ""),
				missingArticleMobileURL: page(http.StatusOK, missingArticleWithoutBody),
			},
			wantRequests: []string{missingArticleURL, missingArticleOtherURL, missingArticleMobileURL},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			harness, messages, articleTransport, imageTransport, pending := newMissingArticleWorker(t, testCase.articleResponses, map[string]parserHTTPResponse{})

			if err := harness.handle(pending.JobID); err != nil {
				t.Fatalf("讀不到文章時 worker 應送 fail 並完成事件：%v", err)
			}

			wantResult := JobResult{ImageURLs: []string{}, Errors: []string{failureTestArticleUnreadableMessage}}
			wantCategory := failureTestCategoryArticleUnreadable
			if testCase.wantMissing {
				wantResult = JobResult{ImageURLs: []string{}, Errors: []string{missingArticleMessage}, FailureCategory: missingArticleCategory}
				wantCategory = missingArticleCategory
			}
			requireOperations(t, harness.jobService, JobServiceOperationClaim, JobServiceOperationFail)
			fail := harness.jobService.CallsOf(JobServiceOperationFail)[0]
			if fail.timedOut || fail.result == nil || !reflect.DeepEqual(normalizeJobResult(*fail.result), wantResult) {
				t.Fatalf("送出的失敗結果不符：預期 %+v，實際 %+v", wantResult, fail.result)
			}
			requireOneParseFailureRecord(t, harness.logs, pending.JobID, wantCategory, "WARN")
			if requested := articleTransport.requestedURLs(); !slices.Equal(requested, testCase.wantRequests) {
				t.Fatalf("讀取頁面的順序與次數不可改變：預期 %v，實際 %v", testCase.wantRequests, requested)
			}
			if len(messages.calls) != 0 || len(imageTransport.requestedURLs()) != 0 {
				t.Fatalf("讀不到文章時不得呼叫模型或請求圖片：modelCalls=%d images=%v", len(messages.calls), imageTransport.requestedURLs())
			}
		})
	}
}

// TestWorkerIgnoresMissingEvidenceWhenArticleIsReadable 驗證途中看到文章不存在的證據 (mainFrame 回 404)，
// 但手機版讀得到正文時，任務照常完成並發布照片。
// spectra-scenario: backend-ai-photo-parser / 讀到正文時不看證據
func TestWorkerIgnoresMissingEvidenceWhenArticleIsReadable(t *testing.T) {
	photo := parserImageURL("article/readable.jpg", "w400", "readable")
	photoHigh := parserImageURL("article/readable.jpg", "w3840", "readable")
	harness, _, _, _, pending := newMissingArticleWorker(t,
		map[string]parserHTTPResponse{
			missingArticleURL:       parserResponse(http.StatusOK, missingArticleHTMLType, missingArticleDesktopWithFrame),
			missingArticleFrameURL:  parserResponse(http.StatusNotFound, missingArticleHTMLType, missingArticleDeletedNotice),
			missingArticleMobileURL: parserResponse(http.StatusOK, missingArticleHTMLType, imageArticleBody(photo)),
		},
		map[string]parserHTTPResponse{photo: parserImageResponse(2, 2), photoHigh: parserImageResponse(4, 4)},
	)

	if err := harness.handle(pending.JobID); err != nil {
		t.Fatalf("手機版讀得到正文時 worker 應完成事件：%v", err)
	}

	requireOperations(t, harness.jobService, JobServiceOperationClaim, JobServiceOperationComplete)
	complete := harness.jobService.CallsOf(JobServiceOperationComplete)[0]
	if complete.result == nil || !slices.Equal(complete.result.ImageURLs, []string{photoHigh}) || complete.result.FailureCategory != "" {
		t.Fatalf("應發布手機版正文的照片，而且沒有失敗種類：%+v", complete.result)
	}
}
