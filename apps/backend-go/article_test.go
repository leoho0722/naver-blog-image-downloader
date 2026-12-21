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

// TestParserSkipsModelForUnreadableArticle 驗證文章讀不到時（頁面讀取失敗、文章不存在、桌面版最終網址屬於其他文章、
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
		// wantErr 是預期的解析錯誤。
		wantErr error
	}{
		{
			name:    "頁面讀取失敗",
			wantErr: errArticleRead,
			articleResponses: func(canonicalURL string) map[string]parserHTTPResponse {
				mobileURL, _ := mobileArticleURL(canonicalURL)
				return map[string]parserHTTPResponse{
					canonicalURL: parserResponse(http.StatusServiceUnavailable, "text/html; charset=utf-8", ""),
					mobileURL:    parserResponse(http.StatusServiceUnavailable, "text/html; charset=utf-8", ""),
				}
			},
		},
		{
			name:    "文章不存在",
			wantErr: errArticleNotFound,
			articleResponses: func(canonicalURL string) map[string]parserHTTPResponse {
				mobileURL, _ := mobileArticleURL(canonicalURL)
				return map[string]parserHTTPResponse{
					canonicalURL: parserResponse(http.StatusNotFound, "text/html; charset=utf-8", ""),
					mobileURL:    parserResponse(http.StatusNotFound, "text/html; charset=utf-8", ""),
				}
			},
		},
		{
			name:    "桌面版最終網址屬於其他文章",
			wantErr: errArticleRead,
			articleResponses: func(canonicalURL string) map[string]parserHTTPResponse {
				return map[string]parserHTTPResponse{
					canonicalURL: parserRedirect(otherPostURL),
					otherPostURL: parserResponse(http.StatusOK, "text/html; charset=utf-8", imageArticleBody(photo)),
				}
			},
		},
		{
			name:    "正文區沒有任何可讀內容",
			wantErr: errArticleRead,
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
			if !errors.Is(err, testCase.wantErr) {
				t.Fatalf("文章讀不到時應失敗，預期 %v，實際 %v", testCase.wantErr, err)
			}
			if len(messages.calls) != 0 || len(diagnostics.Calls) != 0 || diagnostics.SelectionSource != "" || len(imageTransport.requestedURLs()) != 0 {
				t.Fatalf("文章讀不到時不得呼叫模型或請求圖片：calls=%d diagnostics=%+v requests=%v", len(messages.calls), diagnostics, imageTransport.requestedURLs())
			}
		})
	}
}

// TestParserDistinguishesReadableEmptyBodyFromUnreadableArticle 驗證「可讀正文但沒有照片」得到空清單，
// 而空容器、隱藏內容、頁面讀取失敗或文章不存在不能當成沒有照片，必須失敗；兩種情況都不呼叫模型。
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
		canonicalURL, articleResponses := articleWithoutFrame(t, blogID, logNo, "", http.StatusServiceUnavailable)
		parser, messages, _, _ := newParserTestHarness(selectionAnswer(), articleResponses, map[string]parserHTTPResponse{})

		_, _, err := parser.Parse(context.Background(), canonicalURL)
		if !errors.Is(err, errArticleRead) || len(messages.calls) != 0 {
			t.Fatalf("無法讀取文章時不得回空相簿，也不得呼叫模型：err=%v calls=%d", err, len(messages.calls))
		}
	})

	t.Run("article does not exist", func(t *testing.T) {
		const (
			// blogID 是這個子測試使用的假部落格 ID。
			blogID = "missing-blog"
			// logNo 是這個子測試使用的假文章編號。
			logNo = "224238392219"
		)
		canonicalURL, articleResponses := articleWithoutFrame(t, blogID, logNo, "", http.StatusNotFound)
		parser, messages, _, _ := newParserTestHarness(selectionAnswer(), articleResponses, map[string]parserHTTPResponse{})

		_, _, err := parser.Parse(context.Background(), canonicalURL)
		if !errors.Is(err, errArticleNotFound) || len(messages.calls) != 0 {
			t.Fatalf("文章不存在時不得回空相簿，也不得呼叫模型：err=%v calls=%d", err, len(messages.calls))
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
			article, readable, _, err := parser.candidatesFromPage(fetchedDocument{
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
	// otherPostFrame 是指向另一篇文章（other-blog）的 mainFrame 來源，用在 mainFrame 不符的情況。
	const otherPostFrame = "https://blog.naver.com/PostView.naver?blogId=other-blog&logNo=224238399999"
	// ownFrame 是指向同一篇文章的 mainFrame 來源，用在 mainFrame 重複與缺少來源的情況。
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
			// mobileURL 是同一篇文章的手機版網址，桌面版的 mainFrame 不符時改讀這裡。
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
	// otherPostURL 是桌面版轉址過去的另一篇文章的網址。
	const otherPostURL = "https://blog.naver.com/other-blog/224238399999"
	// mobileURL 是原文章的手機版網址；轉到別篇時不應改讀它。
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

// TestParserFollowsDesktopRedirectToAnotherFormOfTheSameArticle 驗證桌面版文章頁重新導向後，最終網址若是同一篇文章的另一種寫法，
// 就照常讀那一頁並發布照片，不會改讀手機版；最終網址若屬於其他文章（文章編號不同，或部落格不同），
// 任務直接失敗，不讀手機版、不請求圖片，也不呼叫模型。
// 每一頁（含手機版）都是可讀的文章、都有一張正文照片：如果失敗的情況改讀了手機版，就會讀到照片而讓測試發現。
// spectra-scenario: backend-ai-photo-parser / Follow a desktop redirect to another form of the same article
// spectra-scenario: backend-ai-photo-parser / Follow a desktop redirect to another form of the same article / desktop final URLs after a redirect
func TestParserFollowsDesktopRedirectToAnotherFormOfTheSameArticle(t *testing.T) {
	const (
		// articleURL 是要解析的文章網址（桌面版寫法）。
		articleURL = "https://blog.naver.com/user/12345"
		// mobileURL 是同一篇文章的手機版網址；桌面版讀得到或判定是其他文章時，都不應該請求它。
		mobileURL = "https://m.blog.naver.com/user/12345"
	)
	cases := []struct {
		// name 是這個情境的說明，也是子測試的名稱。
		name string
		// finalDesktopURL 是桌面版文章頁重新導向後的最終網址。
		finalDesktopURL string
		// wantPublished 為 true 代表預期讀得到那一頁並發布照片；為 false 代表預期任務失敗。
		wantPublished bool
	}{
		{
			name:            "轉到 PostView.nhn 的同一篇",
			finalDesktopURL: "https://blog.naver.com/PostView.nhn?blogId=user&logNo=12345",
			wantPublished:   true,
		},
		{
			name:            "轉到帶 Redirect=Log 與 logNo 的同一篇",
			finalDesktopURL: "https://blog.naver.com/user?Redirect=Log&logNo=12345",
			wantPublished:   true,
		},
		{
			name:            "轉到 PostView.naver 的同一篇",
			finalDesktopURL: "https://blog.naver.com/PostView.naver?blogId=user&logNo=12345",
			wantPublished:   true,
		},
		{
			name:            "轉到 PostView.nhn 但文章編號不同",
			finalDesktopURL: "https://blog.naver.com/PostView.nhn?blogId=user&logNo=67890",
			wantPublished:   false,
		},
		{
			name:            "轉到其他部落格的同編號文章",
			finalDesktopURL: "https://blog.naver.com/other?logNo=12345",
			wantPublished:   false,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			photo := parserImageURL("article/desktop-form.jpg", "w400", "desktop-form")
			photoHigh := parserImageURL("article/desktop-form.jpg", "w3840", "desktop-form")
			articleResponses := map[string]parserHTTPResponse{
				articleURL:               parserRedirect(testCase.finalDesktopURL),
				testCase.finalDesktopURL: parserResponse(http.StatusOK, "text/html; charset=utf-8", imageArticleBody(photo)),
				mobileURL:                parserResponse(http.StatusOK, "text/html; charset=utf-8", imageArticleBody(photo)),
			}
			imageResponses := map[string]parserHTTPResponse{
				photo:     parserImageResponse(2, 2),
				photoHigh: parserImageResponse(4, 4),
			}
			parser, messages, articleTransport, imageTransport := newParserTestHarness(selectionAnswer(1), articleResponses, imageResponses)

			result, _, err := parser.Parse(context.Background(), articleURL)

			requested := articleTransport.requestedURLs()
			if slices.Contains(requested, mobileURL) {
				t.Fatalf("桌面版最終網址不論是不是同一篇，都不得改讀手機版：%v", requested)
			}
			if !testCase.wantPublished {
				if !errors.Is(err, errArticleRead) {
					t.Fatalf("桌面版最終網址屬於其他文章時必須直接失敗：%v", err)
				}
				if len(messages.calls) != 0 || len(imageTransport.requestedURLs()) != 0 {
					t.Fatalf("失敗時不得呼叫模型或請求圖片：modelCalls=%d images=%v", len(messages.calls), imageTransport.requestedURLs())
				}
				return
			}
			if err != nil {
				t.Fatalf("桌面版最終網址是同一篇文章的另一種寫法時應讀得到並完成：%v", err)
			}
			requireSameJobResult(t, result, JobResult{
				TotalImages:         1,
				SuccessfulDownloads: 1,
				FailureDownloads:    0,
				ImageURLs:           []string{photoHigh},
				Errors:              []string{},
			})
			if !slices.Contains(requested, testCase.finalDesktopURL) || len(messages.calls) != 1 {
				t.Fatalf("應讀取重新導向後的最終網址並呼叫模型一次：articles=%v modelCalls=%d", requested, len(messages.calls))
			}
		})
	}
}

// TestParserFollowsMobileRedirectToAnotherFormOfTheSameArticle 驗證桌面版的 mainFrame 指向其他文章而改讀手機版，
// 手機版又重新導向到同一篇文章的另一種寫法（PostView.nhn）時，照常讀那一頁並發布照片；
// 不符的 mainFrame 不會被請求。
// spectra-scenario: backend-ai-photo-parser / Follow a mobile redirect to another form of the same article
func TestParserFollowsMobileRedirectToAnotherFormOfTheSameArticle(t *testing.T) {
	const (
		// articleURL 是要解析的文章網址（桌面版寫法）。
		articleURL = "https://blog.naver.com/user/12345"
		// mobileURL 是同一篇文章的手機版網址，會重新導向到 mobileFinalURL。
		mobileURL = "https://m.blog.naver.com/user/12345"
		// mobileFinalURL 是手機版重新導向後的最終網址，是同一篇文章的 PostView.nhn 寫法。
		mobileFinalURL = "https://m.blog.naver.com/PostView.nhn?blogId=user&logNo=12345"
		// otherPostFrame 是桌面版 mainFrame 指向的其他文章；它不符，所以不可被請求。
		otherPostFrame = "https://blog.naver.com/PostView.naver?blogId=other&logNo=67890"
	)
	photo := parserImageURL("article/mobile-form.jpg", "w400", "mobile-form")
	photoHigh := parserImageURL("article/mobile-form.jpg", "w3840", "mobile-form")
	desktopBody := `<html><body><iframe id="mainFrame" src="` + stdhtml.EscapeString(otherPostFrame) + `"></iframe></body></html>`
	articleResponses := map[string]parserHTTPResponse{
		articleURL:     parserResponse(http.StatusOK, "text/html; charset=utf-8", desktopBody),
		mobileURL:      parserRedirect(mobileFinalURL),
		mobileFinalURL: parserResponse(http.StatusOK, "text/html; charset=utf-8", imageArticleBody(photo)),
		otherPostFrame: parserResponse(http.StatusOK, "text/html; charset=utf-8", imageArticleBody("https://attacker.example/decoy.png")),
	}
	imageResponses := map[string]parserHTTPResponse{
		photo:     parserImageResponse(2, 2),
		photoHigh: parserImageResponse(4, 4),
	}
	parser, messages, articleTransport, _ := newParserTestHarness(selectionAnswer(1), articleResponses, imageResponses)

	result, _, err := parser.Parse(context.Background(), articleURL)
	if err != nil {
		t.Fatalf("手機版重新導向到同一篇文章的另一種寫法時應讀得到並完成：%v", err)
	}
	requireSameJobResult(t, result, JobResult{
		TotalImages:         1,
		SuccessfulDownloads: 1,
		FailureDownloads:    0,
		ImageURLs:           []string{photoHigh},
		Errors:              []string{},
	})
	requested := articleTransport.requestedURLs()
	if !slices.Contains(requested, mobileURL) || !slices.Contains(requested, mobileFinalURL) || slices.Contains(requested, otherPostFrame) {
		t.Fatalf("應讀取手機版與它重新導向後的最終網址，且不得讀取不符的 mainFrame：%v", requested)
	}
	if len(messages.calls) != 1 {
		t.Fatalf("應呼叫模型一次：calls=%d", len(messages.calls))
	}
}

// TestParserReadsOnlyPostViewNaverFrame 驗證桌面版 mainFrame 指向同一篇文章，但來源是 /PostView.nhn 而不是 /PostView.naver 時，
// 不請求那個 frame，改讀手機版並發布手機版的照片。這是原本就有的行為：內嵌頁只認 /PostView.naver 一種寫法，
// 讀文章的最終網址判斷放寬成認得四種寫法之後，這一點仍然要維持不變。
// spectra-scenario: backend-ai-photo-parser / Read only a PostView.naver frame
func TestParserReadsOnlyPostViewNaverFrame(t *testing.T) {
	const (
		// articleURL 是要解析的文章網址（桌面版寫法）。
		articleURL = "https://blog.naver.com/user/12345"
		// mobileURL 是同一篇文章的手機版網址，桌面版的 mainFrame 不被採用後改讀它。
		mobileURL = "https://m.blog.naver.com/user/12345"
		// nhnFrame 是桌面版 mainFrame 的來源：同一篇文章，但路徑是 /PostView.nhn；它不可被請求。
		nhnFrame = "https://blog.naver.com/PostView.nhn?blogId=user&logNo=12345"
	)
	mobilePhoto := parserImageURL("article/frame-mobile.jpg", "w400", "frame-mobile")
	mobilePhotoHigh := parserImageURL("article/frame-mobile.jpg", "w3840", "frame-mobile")
	framePhoto := parserImageURL("article/frame-nhn.jpg", "w400", "frame-nhn")
	framePhotoHigh := parserImageURL("article/frame-nhn.jpg", "w3840", "frame-nhn")
	desktopBody := `<html><body><iframe id="mainFrame" src="` + stdhtml.EscapeString(nhnFrame) + `"></iframe></body></html>`
	articleResponses := map[string]parserHTTPResponse{
		articleURL: parserResponse(http.StatusOK, "text/html; charset=utf-8", desktopBody),
		mobileURL:  parserResponse(http.StatusOK, "text/html; charset=utf-8", imageArticleBody(mobilePhoto)),
		// frame 頁也是可讀的同一篇文章且照片能通過驗證：如果它真的被讀了，發布的就會是它的照片而不是手機版的照片。
		nhnFrame: parserResponse(http.StatusOK, "text/html; charset=utf-8", imageArticleBody(framePhoto)),
	}
	imageResponses := map[string]parserHTTPResponse{
		mobilePhoto:     parserImageResponse(2, 2),
		mobilePhotoHigh: parserImageResponse(4, 4),
		framePhoto:      parserImageResponse(3, 3),
		framePhotoHigh:  parserImageResponse(5, 5),
	}
	parser, messages, articleTransport, _ := newParserTestHarness(selectionAnswer(1), articleResponses, imageResponses)

	result, _, err := parser.Parse(context.Background(), articleURL)
	if err != nil {
		t.Fatalf("mainFrame 來源不是 /PostView.naver 時應改讀手機版並完成：%v", err)
	}
	requireSameJobResult(t, result, JobResult{
		TotalImages:         1,
		SuccessfulDownloads: 1,
		FailureDownloads:    0,
		ImageURLs:           []string{mobilePhotoHigh},
		Errors:              []string{},
	})
	requested := articleTransport.requestedURLs()
	if !slices.Contains(requested, mobileURL) || slices.Contains(requested, nhnFrame) {
		t.Fatalf("應讀取手機版，且不得請求 /PostView.nhn 的 mainFrame：%v", requested)
	}
	if len(messages.calls) != 1 {
		t.Fatalf("應呼叫模型一次：calls=%d", len(messages.calls))
	}
}

// TestArticleIdentityFromURLRecognizesEveryFormOfTheSameArticle 直接驗證 articleIdentityFromURL 認得提交入口接受的四種單篇文章寫法
// （/{blogId}/{logNo}、/PostView.naver、/PostView.nhn、/{blogId}?logNo=…，其他查詢參數忽略），桌面版與手機版主機都一樣：
// 同一篇文章的各種寫法得到相同的識別資料、不同篇得到不同的識別資料，路徑含 %2F 或 %5C、查詢裡重複 logNo 等不是單篇文章的寫法則回傳 false。
func TestArticleIdentityFromURLRecognizesEveryFormOfTheSameArticle(t *testing.T) {
	cases := []struct {
		// name 是這個情境的說明，也是子測試的名稱。
		name string
		// rawURL 是要判斷的最終網址。
		rawURL string
		// wantIdentity 是預期取得的識別資料；wantOK 為 false 時不比對。
		wantIdentity postIdentity
		// wantOK 是預期的第二個回傳值：這個網址是否被認成單篇文章。
		wantOK bool
	}{
		{
			name:         "桌面版 /{blogId}/{logNo}",
			rawURL:       "https://blog.naver.com/user/12345",
			wantIdentity: postIdentity{blogID: "user", logNo: "12345"},
			wantOK:       true,
		},
		{
			name:         "桌面版 /PostView.naver",
			rawURL:       "https://blog.naver.com/PostView.naver?blogId=user&logNo=12345",
			wantIdentity: postIdentity{blogID: "user", logNo: "12345"},
			wantOK:       true,
		},
		{
			name:         "桌面版 /PostView.nhn",
			rawURL:       "https://blog.naver.com/PostView.nhn?blogId=user&logNo=12345",
			wantIdentity: postIdentity{blogID: "user", logNo: "12345"},
			wantOK:       true,
		},
		{
			name:         "桌面版 /{blogId}?logNo=，其他查詢參數忽略",
			rawURL:       "https://blog.naver.com/user?Redirect=Log&logNo=12345",
			wantIdentity: postIdentity{blogID: "user", logNo: "12345"},
			wantOK:       true,
		},
		{
			name:         "手機版 /{blogId}/{logNo}",
			rawURL:       "https://m.blog.naver.com/user/12345",
			wantIdentity: postIdentity{blogID: "user", logNo: "12345"},
			wantOK:       true,
		},
		{
			name:         "手機版 /PostView.naver",
			rawURL:       "https://m.blog.naver.com/PostView.naver?blogId=user&logNo=12345",
			wantIdentity: postIdentity{blogID: "user", logNo: "12345"},
			wantOK:       true,
		},
		{
			name:         "手機版 /PostView.nhn",
			rawURL:       "https://m.blog.naver.com/PostView.nhn?blogId=user&logNo=12345",
			wantIdentity: postIdentity{blogID: "user", logNo: "12345"},
			wantOK:       true,
		},
		{
			name:         "手機版 /{blogId}?logNo=",
			rawURL:       "https://m.blog.naver.com/user?logNo=12345",
			wantIdentity: postIdentity{blogID: "user", logNo: "12345"},
			wantOK:       true,
		},
		{
			name:         "不同篇：/{blogId}/{logNo} 的文章編號不同",
			rawURL:       "https://blog.naver.com/user/67890",
			wantIdentity: postIdentity{blogID: "user", logNo: "67890"},
			wantOK:       true,
		},
		{
			name:         "不同篇：/PostView.nhn 的文章編號不同",
			rawURL:       "https://blog.naver.com/PostView.nhn?blogId=user&logNo=67890",
			wantIdentity: postIdentity{blogID: "user", logNo: "67890"},
			wantOK:       true,
		},
		{
			name:         "不同篇：/PostView.naver 的部落格不同",
			rawURL:       "https://blog.naver.com/PostView.naver?blogId=other&logNo=12345",
			wantIdentity: postIdentity{blogID: "other", logNo: "12345"},
			wantOK:       true,
		},
		{
			name:         "不同篇：/{blogId}?logNo= 的部落格不同",
			rawURL:       "https://blog.naver.com/other?logNo=12345",
			wantIdentity: postIdentity{blogID: "other", logNo: "12345"},
			wantOK:       true,
		},
		{
			name:   "路徑含 %2F",
			rawURL: "https://blog.naver.com/user%2F12345",
		},
		{
			name:   "路徑含小寫 %2f",
			rawURL: "https://blog.naver.com/user%2f12345",
		},
		{
			name:   "路徑含 %5C",
			rawURL: "https://blog.naver.com/user%5C12345",
		},
		{
			name:   "/{blogId}?logNo= 的 logNo 重複",
			rawURL: "https://blog.naver.com/user?logNo=12345&logNo=67890",
		},
		{
			name:   "/PostView.nhn 的 logNo 重複",
			rawURL: "https://blog.naver.com/PostView.nhn?blogId=user&logNo=12345&logNo=67890",
		},
		{
			name:   "部落格首頁沒有 logNo",
			rawURL: "https://blog.naver.com/user",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			parsed, err := url.Parse(testCase.rawURL)
			if err != nil {
				t.Fatalf("測試用的網址無法解析：%v", err)
			}
			identity, ok := articleIdentityFromURL(parsed)
			if ok != testCase.wantOK {
				t.Fatalf("是否認成單篇文章應為 %v，實際為 %v（identity=%+v）", testCase.wantOK, ok, identity)
			}
			if !ok {
				return
			}
			if identity != testCase.wantIdentity {
				t.Fatalf("識別資料不符：got=%+v want=%+v", identity, testCase.wantIdentity)
			}
		})
	}
}
