package main

import (
	"context"
	"encoding/json"
	"errors"
	stdhtml "html"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

// scriptedCandidateList 取出模型替身收到的請求中，使用者訊息裡的候選清單文字。
func scriptedCandidateList(t *testing.T, params anthropic.MessageNewParams) string {
	t.Helper()
	body, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("模型請求參數應可序列化：%v", err)
	}
	var request modelRequestBody
	if err := json.Unmarshal(body, &request); err != nil || len(request.Messages) != 1 || len(request.Messages[0].Content) != 1 {
		t.Fatalf("模型請求應只有一則訊息、一個內容區塊：err=%v messages=%+v", err, request.Messages)
	}
	return request.Messages[0].Content[0].Text
}

// TestParserReadsArticleWithoutSmartEditorBody 驗證頁面沒有 SmartEditor 正文區時，改收整頁核准主機的圖片當候選
// （候選不在正文區），未核准主機的圖片不是候選也不會被請求；模型選中兩張後，依文章順序發布。
// spectra-scenario: backend-ai-photo-parser / Read an article without the SmartEditor body
func TestParserReadsArticleWithoutSmartEditorBody(t *testing.T) {
	first := parserImageURL("article/legacy-1.jpg", "w400", "legacy-1")
	firstHigh := parserImageURL("article/legacy-1.jpg", "w3840", "legacy-1")
	second := parserImageURL("article/legacy-2.jpg", "w400", "legacy-2")
	secondHigh := parserImageURL("article/legacy-2.jpg", "w3840", "legacy-2")
	body := `<html><body><p>옛날 편집기 본문</p>` +
		`<img class="_photoImage" src="` + stdhtml.EscapeString(first) + `">` +
		`<p>중간 글</p>` +
		`<img src="https://attacker.example/ad.jpg">` +
		`<img src="` + stdhtml.EscapeString(second) + `"></body></html>`
	canonicalURL, articleResponses := articleWithoutFrame(t, "legacy-blog", "224238392304", body, http.StatusOK)
	imageResponses := map[string]parserHTTPResponse{
		first:      parserImageResponse(2, 2),
		firstHigh:  parserImageResponse(4, 4),
		second:     parserImageResponse(3, 3),
		secondHigh: parserImageResponse(5, 5),
	}
	parser, messages, _, imageTransport := newParserTestHarness(selectionAnswer(1, 2), articleResponses, imageResponses)

	result, diagnostics, err := parser.Parse(context.Background(), canonicalURL)
	if err != nil {
		t.Fatalf("沒有 SmartEditor 正文區的文章也應由模型挑選後完成：%v", err)
	}
	if want := []string{firstHigh, secondHigh}; !reflect.DeepEqual(result.ImageURLs, want) {
		t.Fatalf("應依文章順序發布兩張照片：got=%v want=%v", result.ImageURLs, want)
	}
	if len(messages.calls) != 1 {
		t.Fatalf("應呼叫模型一次：calls=%d", len(messages.calls))
	}
	requireScriptedSelectionRequest(t, messages.calls[0], []int{1, 2})
	if candidateList := scriptedCandidateList(t, messages.calls[0]); strings.Contains(candidateList, `"in_body":true`) || strings.Count(candidateList, `"in_body":false`) != 2 {
		t.Fatalf("沒有正文區時候選都不在正文區：%s", candidateList)
	}
	for _, requestedURL := range imageTransport.requestedURLs() {
		if strings.Contains(requestedURL, "attacker.example") {
			t.Fatalf("未核准主機的圖片不得被請求：%v", imageTransport.requestedURLs())
		}
	}
	if diagnostics.SelectionSource != wantSelectionSourceModel {
		t.Fatalf("挑選來源應是模型：%+v", diagnostics)
	}
}

// TestParserSkipsModelForUnreadableArticle 驗證文章讀不到時（頁面讀取失敗、桌面版最終網址屬於其他文章、
// 正文區沒有任何可讀內容）任務失敗，而且沒有任何模型呼叫、模型呼叫紀錄、挑選來源或圖片請求，所以不會產生模型費用。
// spectra-scenario: backend-ai-photo-parser / Skip the model for an unreadable article
func TestParserSkipsModelForUnreadableArticle(t *testing.T) {
	photo := parserImageURL("article/unreadable.jpg", "w400", "unreadable")
	// otherPostURL 是另一篇文章的網址：桌面版文章被重新導向到這裡，代表讀到的不是要解析的那一篇。
	const otherPostURL = "https://blog.naver.com/other-blog/224238399999"
	cases := []struct {
		// name 是這個情境的說明，也是子測試的名稱。
		name string
		// articleResponses 依要解析的文章網址（canonicalURL）產生文章頁面的假回應。
		articleResponses func(canonicalURL string) map[string]parserHTTPResponse
	}{
		{
			name: "頁面讀取失敗",
			articleResponses: func(canonicalURL string) map[string]parserHTTPResponse {
				mobileURL, _ := mobileArticleURL(canonicalURL)
				return map[string]parserHTTPResponse{
					canonicalURL: parserResponse(http.StatusNotFound, "text/html; charset=utf-8", ""),
					mobileURL:    parserResponse(http.StatusNotFound, "text/html; charset=utf-8", ""),
				}
			},
		},
		{
			name: "桌面版最終網址屬於其他文章",
			articleResponses: func(canonicalURL string) map[string]parserHTTPResponse {
				return map[string]parserHTTPResponse{
					canonicalURL: parserRedirect(otherPostURL),
					otherPostURL: parserResponse(http.StatusOK, "text/html; charset=utf-8", imageArticleBody(photo)),
				}
			},
		},
		{
			name: "正文區沒有任何可讀內容",
			articleResponses: func(canonicalURL string) map[string]parserHTTPResponse {
				body := `<html><div class="se-main-container"></div><div class="se-main-container" hidden><p>隱藏內容</p></div></html>`
				mobileURL, _ := mobileArticleURL(canonicalURL)
				return map[string]parserHTTPResponse{
					canonicalURL: parserResponse(http.StatusOK, "text/html; charset=utf-8", body),
					mobileURL:    parserResponse(http.StatusOK, "text/html; charset=utf-8", body),
				}
			},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			canonicalURL, err := NormalizeBlogURL("https://blog.naver.com/unreadable-blog/224238392320")
			if err != nil {
				t.Fatalf("建立測試文章網址失敗：%v", err)
			}
			parser, messages, _, imageTransport := newParserTestHarness(selectionAnswer(1), testCase.articleResponses(canonicalURL), map[string]parserHTTPResponse{photo: parserImageResponse(2, 2)})

			_, diagnostics, err := parser.Parse(context.Background(), canonicalURL)
			if !errors.Is(err, errArticleRead) {
				t.Fatalf("文章讀不到時應失敗：%v", err)
			}
			if len(messages.calls) != 0 || len(diagnostics.Calls) != 0 || diagnostics.SelectionSource != "" || len(imageTransport.requestedURLs()) != 0 {
				t.Fatalf("文章讀不到時不得呼叫模型或請求圖片：calls=%d diagnostics=%+v requests=%v", len(messages.calls), diagnostics, imageTransport.requestedURLs())
			}
		})
	}
}

// TestParserDistinguishesReadableEmptyBodyFromUnreadableArticle 驗證「可讀正文但沒有照片」得到空清單，
// 而空容器、隱藏內容或頁面讀取失敗不能當成沒有照片，必須失敗；兩種情況都不呼叫模型。
// 正文裡的圖片都不是核准主機的 HTTPS 圖片時，它們不成為候選，同樣視為沒有正文照片，不會被請求。
// spectra-scenario: backend-ai-photo-parser / Distinguish an empty article from a failed read
func TestParserDistinguishesReadableEmptyBodyFromUnreadableArticle(t *testing.T) {
	t.Run("readable body without photos", func(t *testing.T) {
		const (
			// blogID 是這個子測試使用的假部落格 ID。
			blogID = "empty-blog"
			// logNo 是這個子測試使用的假文章編號。
			logNo = "224238392217"
		)
		body := `<html><div class="se-main-container"><p>本文有文字，但沒有正文照片。</p><script>not readable article content</script></div></html>`
		canonicalURL, articleResponses := articleWithoutFrame(t, blogID, logNo, body, http.StatusOK)
		parser, messages, _, _ := newParserTestHarness(selectionAnswer(), articleResponses, map[string]parserHTTPResponse{})

		result, diagnostics, err := parser.Parse(context.Background(), canonicalURL)
		if err != nil || result.ImageURLs == nil || len(result.ImageURLs) != 0 || result.TotalImages != 0 {
			t.Fatalf("可讀正文證實無圖時應完成空清單：result=%+v err=%v", result, err)
		}
		if len(messages.calls) != 0 || len(diagnostics.Calls) != 0 || diagnostics.SelectionSource != "" {
			t.Fatalf("沒有任何候選時不應呼叫模型：calls=%d diagnostics=%+v", len(messages.calls), diagnostics)
		}
	})

	t.Run("images that cannot become candidates", func(t *testing.T) {
		const (
			// blogID 是這個子測試使用的假部落格 ID。
			blogID = "empty-blog"
			// logNo 是這個子測試使用的假文章編號。
			logNo = "224238392220"
		)
		body := rawPhotoArticleBody(
			rawPhotoTag("", ""),
			rawPhotoTag("src", "https://attacker.example/x.png"),
			rawPhotoTag("src", "http://postfiles.pstatic.net/article/not-https.jpg"),
		)
		canonicalURL, _, articleResponses := articleWithFrame(t, blogID, logNo, body)
		parser, messages, _, imageTransport := newParserTestHarness(selectionAnswer(), articleResponses, map[string]parserHTTPResponse{})

		result, _, err := parser.Parse(context.Background(), canonicalURL)
		if err != nil || result.ImageURLs == nil || len(result.ImageURLs) != 0 || result.TotalImages != 0 {
			t.Fatalf("沒有任何可成為候選的圖片時應完成空清單：result=%+v err=%v", result, err)
		}
		if len(messages.calls) != 0 || len(imageTransport.requestedURLs()) != 0 {
			t.Fatalf("不可用的圖片來源不得交給模型，也不得發出任何圖片請求：calls=%d requests=%v", len(messages.calls), imageTransport.requestedURLs())
		}
	})

	t.Run("empty or hidden container", func(t *testing.T) {
		const (
			// blogID 是這個子測試使用的假部落格 ID。
			blogID = "empty-blog"
			// logNo 是這個子測試使用的假文章編號。
			logNo = "224238392218"
		)
		body := `<html><div class="se-main-container"></div><div class="se-main-container" hidden><p>隱藏內容</p></div><div class="se-main-container"><script>only script text</script></div></html>`
		canonicalURL, articleResponses := articleWithoutFrame(t, blogID, logNo, body, http.StatusOK)
		parser, messages, _, _ := newParserTestHarness(selectionAnswer(), articleResponses, map[string]parserHTTPResponse{})

		_, _, err := parser.Parse(context.Background(), canonicalURL)
		if !errors.Is(err, errArticleRead) || len(messages.calls) != 0 {
			t.Fatalf("空容器或隱藏／程式文字不能證明文章可讀，也不得呼叫模型：err=%v calls=%d", err, len(messages.calls))
		}
	})

	t.Run("page read fails", func(t *testing.T) {
		const (
			// blogID 是這個子測試使用的假部落格 ID。
			blogID = "unreadable-blog"
			// logNo 是這個子測試使用的假文章編號。
			logNo = "224238392219"
		)
		canonicalURL, articleResponses := articleWithoutFrame(t, blogID, logNo, "", http.StatusNotFound)
		parser, messages, _, _ := newParserTestHarness(selectionAnswer(), articleResponses, map[string]parserHTTPResponse{})

		_, _, err := parser.Parse(context.Background(), canonicalURL)
		if !errors.Is(err, errArticleRead) || len(messages.calls) != 0 {
			t.Fatalf("無法讀取文章時不得回空相簿，也不得呼叫模型：err=%v calls=%d", err, len(messages.calls))
		}
	})
}

// TestCandidatesFromPageJudgesLimitAndReadabilityFromOneParse 驗證一份頁面只解析一次，就同時得到全部候選、
// 是否超過上限，以及沒有候選時是否讀得到正文：以候選張數判斷超過上限（剛好 200 張不算，201 張才算，而且仍回傳完整清單）；
// 沒有候選時，正文區有可讀文字或任何圖片才算讀得到，空容器、隱藏內容與只有程式文字都算讀不到。
func TestCandidatesFromPageJudgesLimitAndReadabilityFromOneParse(t *testing.T) {
	finalURL, err := url.Parse(candidateTestArticleURL)
	if err != nil {
		t.Fatalf("測試用文章網址無法解析：%v", err)
	}
	parser := &NaverPhotoParser{imageHosts: approvedImageHosts}
	cases := []struct {
		// name 是這個情境的說明，也是子測試的名稱。
		name string
		// body 是頁面的完整 HTML。
		body string
		// wantCount 是預期收集到的候選張數。
		wantCount int
		// wantOverLimit 是預期的 overLimit：候選張數是否超過 maxImageCandidates。
		wantOverLimit bool
		// wantReadable 是預期的第二個回傳值：這份頁面是否讀到了文章正文。
		wantReadable bool
	}{
		{
			name:          "剛好 200 張候選不算超過",
			body:          candidatePageWithImages(candidateExpectedLimit),
			wantCount:     candidateExpectedLimit,
			wantOverLimit: false,
			wantReadable:  true,
		},
		{
			name:          "201 張候選算超過，仍回傳完整清單",
			body:          candidatePageWithImages(candidateExpectedLimit + 1),
			wantCount:     candidateExpectedLimit + 1,
			wantOverLimit: true,
			wantReadable:  true,
		},
		{
			name:         "沒有候選但正文區有可讀文字",
			body:         candidatePage(`<div class="se-main-container"><p>本文有文字，但沒有正文照片。</p></div>`),
			wantReadable: true,
		},
		{
			name:         "沒有候選但正文區有未核准主機的圖片",
			body:         candidatePage(`<div class="se-main-container"><img src="https://attacker.example/x.png"></div>`),
			wantReadable: true,
		},
		{
			name: "空的正文區讀不到正文",
			body: candidatePage(`<div class="se-main-container"></div>`),
		},
		{
			name: "隱藏的正文區與只有程式文字的正文區讀不到正文",
			body: candidatePage(`<div class="se-main-container" hidden><p>隱藏內容</p></div><div class="se-main-container"><script>only script text</script></div>`),
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			article, readable, err := parser.candidatesFromPage(fetchedDocument{
				body:        []byte(testCase.body),
				contentType: "text/html; charset=utf-8",
				finalURL:    finalURL,
			})
			if err != nil {
				t.Fatalf("可解析的頁面不應回傳錯誤：%v", err)
			}
			if readable != testCase.wantReadable {
				t.Errorf("是否讀到正文應為 %v，實際為 %v", testCase.wantReadable, readable)
			}
			if len(article.candidates) != testCase.wantCount || article.overLimit != testCase.wantOverLimit {
				t.Fatalf("候選張數應為 %d、overLimit 應為 %v，實際為 %d、%v", testCase.wantCount, testCase.wantOverLimit, len(article.candidates), article.overLimit)
			}
			requireCandidateIDs(t, article.candidates)
			if readable && article.candidates == nil {
				t.Errorf("讀到正文卻沒有候選時應是空清單，不是 nil")
			}
		})
	}
}

// TestParserReadsMobilePageWhenDesktopFrameDoesNotMatch 驗證桌面版 mainFrame 指向其他文章、重複或缺少來源時，
// 改讀手機版，且不會讀取不符的 mainFrame。
// spectra-scenario: backend-ai-photo-parser / Read the mobile page when the desktop frame does not match
func TestParserReadsMobilePageWhenDesktopFrameDoesNotMatch(t *testing.T) {
	const (
		// blogID 是這個測試使用的假部落格 ID。
		blogID = "mobile-blog"
		// logNo 是這個測試使用的假文章編號。
		logNo = "224238392240"
	)
	const otherPostFrame = "https://blog.naver.com/PostView.naver?blogId=other-blog&logNo=224238399999"
	const ownFrame = "https://blog.naver.com/PostView.naver?blogId=mobile-blog&logNo=224238392240"
	cases := []struct {
		// name 是這個情境的說明，也是子測試的名稱。
		name string
		// desktopBody 是桌面版文章頁回傳的 HTML 本文。
		desktopBody string
		// forbiddenURL 是不符的 mainFrame 網址，測試要確認它沒有被請求。
		forbiddenURL string
	}{
		{
			name:         "mainFrame 指向其他文章",
			desktopBody:  `<html><body><iframe id="mainFrame" src="` + stdhtml.EscapeString(otherPostFrame) + `"></iframe></body></html>`,
			forbiddenURL: otherPostFrame,
		},
		{
			name:         "mainFrame 重複",
			desktopBody:  `<html><body><iframe id="mainFrame" src="` + stdhtml.EscapeString(ownFrame) + `"></iframe><iframe name="mainFrame" src="` + stdhtml.EscapeString(ownFrame) + `"></iframe></body></html>`,
			forbiddenURL: ownFrame,
		},
		{
			name:         "mainFrame 缺少來源",
			desktopBody:  `<html><body><iframe id="mainFrame"></iframe></body></html>`,
			forbiddenURL: ownFrame,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			a400 := parserImageURL("article/mobile-a.jpg", "w400", "mobile-a")
			a3840 := parserImageURL("article/mobile-a.jpg", "w3840", "mobile-a")
			b400 := parserImageURL("article/mobile-b.jpg", "w400", "mobile-b")
			b3840 := parserImageURL("article/mobile-b.jpg", "w3840", "mobile-b")
			canonicalURL, err := NormalizeBlogURL("https://blog.naver.com/" + blogID + "/" + logNo)
			if err != nil {
				t.Fatalf("建立測試文章網址失敗：%v", err)
			}
			const mobileURL = "https://m.blog.naver.com/mobile-blog/224238392240"
			articleResponses := map[string]parserHTTPResponse{
				canonicalURL:          parserResponse(http.StatusOK, "text/html; charset=utf-8", testCase.desktopBody),
				mobileURL:             parserResponse(http.StatusOK, "text/html; charset=utf-8", imageArticleBody(a400, b400)),
				testCase.forbiddenURL: parserResponse(http.StatusOK, "text/html; charset=utf-8", imageArticleBody("https://attacker.example/decoy.png")),
			}
			imageResponses := map[string]parserHTTPResponse{
				a400:  parserImageResponse(2, 2),
				a3840: parserImageResponse(4, 4),
				b400:  parserImageResponse(3, 3),
				b3840: parserImageResponse(5, 5),
			}
			parser, _, articleTransport, _ := newParserTestHarness(selectionAnswer(1, 2), articleResponses, imageResponses)

			result, _, err := parser.Parse(context.Background(), canonicalURL)
			if err != nil {
				t.Fatalf("桌面版 mainFrame 不符時應改讀手機版：%v", err)
			}
			requireSameJobResult(t, result, JobResult{
				TotalImages:         2,
				SuccessfulDownloads: 2,
				FailureDownloads:    0,
				ImageURLs:           []string{a3840, b3840},
				Errors:              []string{},
			})
			requested := articleTransport.requestedURLs()
			if !slices.Contains(requested, mobileURL) || slices.Contains(requested, testCase.forbiddenURL) {
				t.Fatalf("應讀取手機版，且不得讀取不符的 mainFrame：%v", requested)
			}
		})
	}
}

// TestParserFailsWhenArticleUrlBelongsToAnotherPost 驗證桌面版或手機版重新導向後的最終網址屬於其他文章時整篇失敗；
// 桌面版的情況下不會改讀手機版，也不會請求圖片。
// spectra-scenario: backend-ai-photo-parser / Distinguish an empty article from a failed read
func TestParserFailsWhenArticleUrlBelongsToAnotherPost(t *testing.T) {
	const otherPostURL = "https://blog.naver.com/other-blog/224238399999"
	const mobileURL = "https://m.blog.naver.com/redirect-blog/224238392241"
	photo := parserImageURL("article/redirect-post.jpg", "w400", "redirect-post")

	t.Run("desktop final url is another post", func(t *testing.T) {
		canonicalURL, err := NormalizeBlogURL("https://blog.naver.com/redirect-blog/224238392241")
		if err != nil {
			t.Fatalf("建立測試文章網址失敗：%v", err)
		}
		articleResponses := map[string]parserHTTPResponse{
			canonicalURL: parserRedirect(otherPostURL),
			otherPostURL: parserResponse(http.StatusOK, "text/html; charset=utf-8", imageArticleBody(photo)),
			mobileURL:    parserResponse(http.StatusOK, "text/html; charset=utf-8", imageArticleBody(photo)),
		}
		parser, messages, articleTransport, imageTransport := newParserTestHarness(selectionAnswer(1), articleResponses, map[string]parserHTTPResponse{photo: parserImageResponse(2, 2)})

		_, _, err = parser.Parse(context.Background(), canonicalURL)
		if !errors.Is(err, errArticleRead) {
			t.Fatalf("桌面版最終網址屬於其他文章時必須直接失敗：%v", err)
		}
		if slices.Contains(articleTransport.requestedURLs(), mobileURL) || len(imageTransport.requestedURLs()) != 0 || len(messages.calls) != 0 {
			t.Fatalf("不得改讀手機版、請求圖片或呼叫模型：articles=%v images=%v modelCalls=%d", articleTransport.requestedURLs(), imageTransport.requestedURLs(), len(messages.calls))
		}
	})

	t.Run("mobile final url is another post", func(t *testing.T) {
		canonicalURL, err := NormalizeBlogURL("https://blog.naver.com/redirect-blog/224238392241")
		if err != nil {
			t.Fatalf("建立測試文章網址失敗：%v", err)
		}
		articleResponses := map[string]parserHTTPResponse{
			canonicalURL: parserResponse(http.StatusOK, "text/html; charset=utf-8", `<html><body><iframe id="mainFrame"></iframe></body></html>`),
			mobileURL:    parserRedirect("https://m.blog.naver.com/other-blog/224238399999"),
			"https://m.blog.naver.com/other-blog/224238399999": parserResponse(http.StatusOK, "text/html; charset=utf-8", imageArticleBody(photo)),
		}
		parser, messages, _, imageTransport := newParserTestHarness(selectionAnswer(1), articleResponses, map[string]parserHTTPResponse{photo: parserImageResponse(2, 2)})

		_, _, err = parser.Parse(context.Background(), canonicalURL)
		if !errors.Is(err, errArticleRead) || len(imageTransport.requestedURLs()) != 0 || len(messages.calls) != 0 {
			t.Fatalf("手機版最終網址屬於其他文章時仍須失敗，且不得請求圖片或呼叫模型：err=%v images=%v modelCalls=%d", err, imageTransport.requestedURLs(), len(messages.calls))
		}
	})
}
