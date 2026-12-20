package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	stdhtml "html"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

// cancelingRoundTripper 在收到第一個請求時取消解析期限，模擬驗證中途期限到期。
type cancelingRoundTripper struct {
	// cancel 是取消解析期限用的函式，收到第一個請求時就會呼叫。
	cancel context.CancelFunc
}

// RoundTrip 一收到請求就先取消解析期限，再回傳取消錯誤。
func (transport cancelingRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	transport.cancel()
	if err := request.Context().Err(); err != nil {
		return nil, err
	}
	return nil, context.Canceled
}

// minimalWebPHex 是 1x1 像素的無損（VP8L）WebP 圖片，共 34 個位元組。
// 來源：Google WebP 官方 FAQ「Detecting WebP support」範例中的 lossless 測試圖，
// 原本是 Base64「UklGRhoAAABXRUJQVlA4TA0AAAAvAAAAEAcQERGIiP4HAA==」，這裡轉成十六進位。
// golang.org/x/image/webp 只能解碼、不能編碼，所以測試不能自行產生 WebP 圖片。
const minimalWebPHex = "524946461a000000574542505650384c0d0000002f00000010071011118888fe0700"

// parserWebPResponse 建立回傳 1x1 WebP 圖片的回應。
func parserWebPResponse(t *testing.T) parserHTTPResponse {
	t.Helper()
	data, err := hex.DecodeString(minimalWebPHex)
	if err != nil {
		t.Fatalf("WebP 測試資料格式錯誤：%v", err)
	}
	return parserHTTPResponse{
		status: http.StatusOK,
		header: http.Header{"Content-Type": []string{"image/webp"}},
		body:   data,
	}
}

// TestParserSkipsSelectedPhotoThatRedirectsOutsideAllowlist 驗證選中的照片重新導向到核准清單外時，只略過那一張，
// 且不會對未核准的目的地發出請求；錯誤說明用它在選中照片中的順序表示。
// spectra-scenario: backend-ai-photo-parser / Skip a photo that cannot be verified
func TestParserSkipsSelectedPhotoThatRedirectsOutsideAllowlist(t *testing.T) {
	const (
		// blogID 是這個測試使用的假部落格 ID。
		blogID = "safety-blog"
		// logNo 是這個測試使用的假文章編號。
		logNo = "224238392221"
		// wantTotalImages 是選中的照片總數：1 張通過驗證，加上 1 張因重新導向離開核准清單而被略過的照片。
		wantTotalImages = 2
	)
	redirected := parserImageURL("article/redirect.jpg", "w400", "redirect")
	good400 := parserImageURL("article/redirect-good.jpg", "w400", "redirect-good")
	good3840 := parserImageURL("article/redirect-good.jpg", "w3840", "redirect-good")
	canonicalURL, _, articleResponses := articleWithFrame(t, blogID, logNo, imageArticleBody(redirected, good400))
	imageResponses := map[string]parserHTTPResponse{
		redirected: parserRedirect("https://attacker.example/redirected.png"),
		good400:    parserImageResponse(2, 2),
		good3840:   parserImageResponse(4, 4),
	}
	parser, _, _, imageTransport := newParserTestHarness(selectionAnswer(1, 2), articleResponses, imageResponses)

	result, diagnostics, err := parser.Parse(context.Background(), canonicalURL)
	if err != nil {
		t.Fatalf("重新導向離開核准清單只應略過那一張照片：%v", err)
	}
	requireSameJobResult(t, result, JobResult{
		TotalImages:         wantTotalImages,
		SuccessfulDownloads: 1,
		FailureDownloads:    1,
		ImageURLs:           []string{good3840},
		Errors:              []string{"第 1 張照片無法驗證，已略過。"},
	})
	for _, requestedURL := range imageTransport.requestedURLs() {
		if strings.Contains(requestedURL, "attacker.example") {
			t.Fatalf("不得請求未核准的重新導向目的地：%v", imageTransport.requestedURLs())
		}
	}
	if diagnostics.PhotoCount != 1 || diagnostics.FailedPhotoCount != 1 {
		t.Fatalf("診斷資料應記錄驗證通過與略過的張數：%+v", diagnostics)
	}
}

// TestParserSkipsOnePhotoThatCannotBeVerifiedAndKeepsOthers 驗證單張照片遇到 HTTP 404、尺寸無法驗證，
// 或單張請求逾時（解析期限仍有效）時，只略過那一張，其餘照片照常發布。
// total_images 是選中的照片總數，包含被略過的那一張。
// spectra-scenario: backend-ai-photo-parser / Skip a photo that cannot be verified / Partial verification result
func TestParserSkipsOnePhotoThatCannotBeVerifiedAndKeepsOthers(t *testing.T) {
	const (
		// wantTotalImages 是選中的照片總數：位置 1、2、3 都算，包含被略過的位置 2。
		wantTotalImages = 3
		// wantSuccessfulDownloads 是通過驗證並發布的照片數（位置 1 與 3）。
		wantSuccessfulDownloads = 2
		// wantFailureDownloads 是被略過的照片數（位置 2）。
		wantFailureDownloads = 1
	)
	cases := []struct {
		// name 是這個情境的說明，也是子測試的名稱。
		name string
		// response 是第 2 張照片收到的圖片主機回應；failure 不為 nil 時不會用到。
		response parserHTTPResponse
		// failure 不為 nil 時，第 2 張照片的請求直接回傳這個錯誤，用來模擬請求逾時。
		failure error
	}{
		{name: "圖片主機回 HTTP 404", response: parserResponse(http.StatusNotFound, "text/plain", "not found")},
		{name: "圖片尺寸無法驗證", response: parserResponse(http.StatusOK, "image/png", "這不是圖片內容")},
		{name: "單張圖片請求逾時但解析期限仍有效", failure: context.DeadlineExceeded},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			a400 := parserImageURL("article/skip-a.jpg", "w400", "skip-a")
			a3840 := parserImageURL("article/skip-a.jpg", "w3840", "skip-a")
			b400 := parserImageURL("article/skip-b.jpg", "w400", "skip-b")
			c400 := parserImageURL("article/skip-c.jpg", "w400", "skip-c")
			c3840 := parserImageURL("article/skip-c.jpg", "w3840", "skip-c")
			canonicalURL, _, articleResponses := articleWithFrame(t, "skip-blog", "224238392230", imageArticleBody(a400, b400, c400))
			imageResponses := map[string]parserHTTPResponse{
				a400:  parserImageResponse(2, 2),
				a3840: parserImageResponse(4, 4),
				c400:  parserImageResponse(3, 3),
				c3840: parserImageResponse(5, 5),
			}
			if testCase.failure == nil {
				imageResponses[b400] = testCase.response
			}
			parser, messages, _, imageTransport := newParserTestHarness(selectionAnswer(1, 2, 3), articleResponses, imageResponses)
			if testCase.failure != nil {
				imageTransport.failures = map[string]error{b400: testCase.failure}
			}

			result, _, err := parser.Parse(context.Background(), canonicalURL)
			if err != nil {
				t.Fatalf("第 2 張照片失敗不應讓整篇失敗：%v", err)
			}
			requireSameJobResult(t, result, JobResult{
				TotalImages:         wantTotalImages,
				SuccessfulDownloads: wantSuccessfulDownloads,
				FailureDownloads:    wantFailureDownloads,
				ImageURLs:           []string{a3840, c3840},
				Errors:              []string{"第 2 張照片無法驗證，已略過。"},
			})
			if len(messages.calls) != 1 {
				t.Fatalf("應只呼叫模型一次：calls=%d", len(messages.calls))
			}
		})
	}
}

// TestParserSkipsUnusableSourcesBeforeSelectionAndNumbersSkippedPhotosAmongSelected 驗證缺少來源、未核准主機與非 HTTPS 的圖片
// 不成為候選（不交給模型，也不被請求）；重複引用同一張照片只算一個候選；選中的候選中 HTTP 404 的那一張被略過，
// 錯誤說明用它在選中照片中的順序表示。
// spectra-scenario: backend-ai-photo-parser / Skip a photo that cannot be verified
func TestParserSkipsUnusableSourcesBeforeSelectionAndNumbersSkippedPhotosAmongSelected(t *testing.T) {
	// wantTotalImages 是選中的照片總數：3 個候選都被選中，其中 1 張被略過。
	const wantTotalImages = 3
	a400 := parserImageURL("article/mixed-a.jpg", "w400", "mixed-a")
	a3840 := parserImageURL("article/mixed-a.jpg", "w3840", "mixed-a")
	b400 := parserImageURL("article/mixed-b.jpg", "w400", "mixed-b")
	c400 := parserImageURL("article/mixed-c.jpg", "w400", "mixed-c")
	c3840 := parserImageURL("article/mixed-c.jpg", "w3840", "mixed-c")
	insecure := "http://postfiles.pstatic.net/article/mixed-http.jpg?type=w400"
	body := rawPhotoArticleBody(
		rawPhotoTag("data-lazy-src", a400),                   // 候選 1：正常
		rawPhotoTag("src", a400),                             // 重複引用候選 1，不另外成為候選
		rawPhotoTag("", ""),                                  // 缺少來源，不是候選
		rawPhotoTag("src", b400),                             // 候選 2：圖片主機回 404
		rawPhotoTag("src", "https://attacker.example/x.png"), // 主機未核准，不是候選
		rawPhotoTag("src", insecure),                         // 非 HTTPS，不是候選
		rawPhotoTag("data-lazy-src", c400),                   // 候選 3：正常
	)
	canonicalURL, _, articleResponses := articleWithFrame(t, "mixed-blog", "224238392231", body)
	imageResponses := map[string]parserHTTPResponse{
		a400:  parserImageResponse(2, 2),
		a3840: parserImageResponse(4, 4),
		b400:  parserResponse(http.StatusNotFound, "text/plain", "not found"),
		c400:  parserImageResponse(3, 3),
		c3840: parserImageResponse(5, 5),
	}
	parser, messages, _, imageTransport := newParserTestHarness(selectionAnswer(1, 2, 3), articleResponses, imageResponses)

	result, _, err := parser.Parse(context.Background(), canonicalURL)
	if err != nil {
		t.Fatalf("文章可讀取時，單張照片問題不應讓整篇失敗：%v", err)
	}
	requireSameJobResult(t, result, JobResult{
		TotalImages:         wantTotalImages,
		SuccessfulDownloads: 2,
		FailureDownloads:    1,
		ImageURLs:           []string{a3840, c3840},
		Errors:              []string{"第 2 張照片無法驗證，已略過。"},
	})
	if len(messages.calls) != 1 {
		t.Fatalf("應只呼叫模型一次：calls=%d", len(messages.calls))
	}
	requireScriptedSelectionRequest(t, messages.calls[0], []int{1, 2, 3})
	for _, requestedURL := range imageTransport.requestedURLs() {
		if strings.Contains(requestedURL, "attacker.example") || strings.HasPrefix(requestedURL, "http://") {
			t.Fatalf("不得對未核准主機或非 HTTPS 網址發出請求：%v", imageTransport.requestedURLs())
		}
	}
}

// TestParserKeepsBodyPhotoOrderAndDeduplicatesVerifiedVariants 驗證結果保留文章順序、採用較高畫質版本，
// 並依驗證後的網址去除重複照片（同一張照片的不同尺寸引用升級後是同一個網址）；重複引用同一個網址只成為一個候選，
// 正文外的頭像不是候選，也不會被請求。total_images 是去除重複後的照片數。
// spectra-scenario: backend-ai-photo-parser / Keep supported body photos and remove repeated references
func TestParserKeepsBodyPhotoOrderAndDeduplicatesVerifiedVariants(t *testing.T) {
	blogID := strings.Repeat("漢", 20)
	// logNo 是這篇假文章的文章編號。
	const logNo = "224238392216"
	a400 := parserImageURL("article/photo-a.jpg", "w400", "a%2Fb")
	a800 := parserImageURL("article/photo-a.jpg", "w800", "a%2Fb")
	b720 := parserImageURL("article/photo-b.jpg", "w720", "b")
	a3840 := parserImageURL("article/photo-a.jpg", "w3840", "a%2Fb")
	b3840 := parserImageURL("article/photo-b.jpg", "w3840", "b")
	avatar := parserImageURL("profile/avatar.jpg", "w400", "avatar")
	canonicalURL, _, articleResponses := articleWithFrame(t, blogID, logNo, imageArticleBody(a400, b720, a800, a400)+
		`<img class="se-image-resource" src="`+stdhtml.EscapeString(avatar)+`">`)
	imageResponses := map[string]parserHTTPResponse{
		a400:   parserImageResponse(2, 2),
		a800:   parserImageResponse(3, 3),
		a3840:  parserImageResponse(8, 8),
		b720:   parserImageResponse(4, 4),
		b3840:  parserImageResponse(9, 9),
		avatar: parserImageResponse(2, 2),
	}
	// 候選依文章順序是 1（a400）、2（b720）、3（a800）；第二次出現的 a400 與候選 1 同一個網址，不另外成為候選。
	parser, messages, _, imageTransport := newParserTestHarness(selectionAnswer(1, 2, 3), articleResponses, imageResponses)

	result, _, err := parser.Parse(context.Background(), canonicalURL)
	if err != nil {
		t.Fatalf("應以 Go 驗證的來源完成解析：%v", err)
	}
	want := []string{a3840, b3840}
	if !reflect.DeepEqual(result.ImageURLs, want) || result.TotalImages != 2 || result.SuccessfulDownloads != 2 || result.FailureDownloads != 0 || len(result.Errors) != 0 {
		t.Fatalf("應保留文章順序、升級品質並依驗證後網址去重：got=%+v want=%v", result, want)
	}
	if len(messages.calls) != 1 {
		t.Fatalf("應只呼叫模型一次：calls=%d", len(messages.calls))
	}
	requireScriptedSelectionRequest(t, messages.calls[0], []int{1, 2, 3})
	for _, requestedURL := range imageTransport.requestedURLs() {
		if strings.Contains(requestedURL, "profile/avatar.jpg") {
			t.Fatalf("正文外的頭像不可納入文章照片：%v", imageTransport.requestedURLs())
		}
	}
}

// TestParserFailsWhenNoBodyPhotoCanBeVerified 驗證選中的照片全部無法驗證時，整篇失敗並回固定的使用者說明，
// 診斷資料記錄略過的張數。
// spectra-scenario: backend-ai-photo-parser / Fail when no body photo can be verified
func TestParserFailsWhenNoBodyPhotoCanBeVerified(t *testing.T) {
	// wantMessage 是照片全部無法驗證時，解析器回傳的錯誤文字（errNoVerifiedPhotos）。
	const wantMessage = "文章中的照片全部無法驗證，請稍後重試。"
	a400 := parserImageURL("article/none-a.jpg", "w400", "none-a")
	b400 := parserImageURL("article/none-b.jpg", "w400", "none-b")
	canonicalURL, _, articleResponses := articleWithFrame(t, "none-blog", "224238392232", imageArticleBody(a400, b400))
	imageResponses := map[string]parserHTTPResponse{
		a400: parserResponse(http.StatusNotFound, "text/plain", "not found"),
		b400: parserResponse(http.StatusNotFound, "text/plain", "not found"),
	}
	parser, messages, _, _ := newParserTestHarness(selectionAnswer(1, 2), articleResponses, imageResponses)

	result, diagnostics, err := parser.Parse(context.Background(), canonicalURL)
	if !errors.Is(err, errNoVerifiedPhotos) || err.Error() != wantMessage {
		t.Fatalf("所有照片都無法驗證時應回使用者可讀的失敗：err=%v", err)
	}
	if len(result.ImageURLs) != 0 || result.SuccessfulDownloads != 0 {
		t.Fatalf("失敗時不應提供圖片清單：%+v", result)
	}
	if len(messages.calls) != 1 || diagnostics.PhotoCount != 0 || diagnostics.FailedPhotoCount != 2 {
		t.Fatalf("應呼叫模型一次並記錄略過的張數：calls=%d diagnostics=%+v", len(messages.calls), diagnostics)
	}
}

// TestParserFailsWholeJobWhenDeadlineExpiresDuringPhotoVerification 驗證驗證照片途中解析期限到期時，整個任務失敗（errVerifyTimeout），
// 而不是把來不及驗證的照片當成單張照片略過。
func TestParserFailsWholeJobWhenDeadlineExpiresDuringPhotoVerification(t *testing.T) {
	a400 := parserImageURL("article/deadline-a.jpg", "w400", "deadline-a")
	b400 := parserImageURL("article/deadline-b.jpg", "w400", "deadline-b")
	canonicalURL, _, articleResponses := articleWithFrame(t, "deadline-blog", "224238392234", imageArticleBody(a400, b400))
	parser, _, _, _ := newParserTestHarness(selectionAnswer(1, 2), articleResponses, map[string]parserHTTPResponse{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	parser.imageClient = newRestrictedHTTPClient(parser.imageHosts, parserHTTPTimeout, cancelingRoundTripper{cancel: cancel})

	result, _, err := parser.Parse(ctx, canonicalURL)
	if !errors.Is(err, errVerifyTimeout) || errors.Is(err, errNoVerifiedPhotos) {
		t.Fatalf("解析期限到期應讓整個任務失敗，不能當成單張照片略過：err=%v", err)
	}
	if len(result.ImageURLs) != 0 {
		t.Fatalf("期限到期後不應提供結果：result=%+v", result)
	}
}

// TestParserVerifiesWebPPhotoDimensions 驗證 WebP 圖片能通過尺寸驗證，且圖片請求的 Accept 只列 Go 能解碼的四種格式。
// spectra-scenario: backend-ai-photo-parser / Verify a WebP photo
func TestParserVerifiesWebPPhotoDimensions(t *testing.T) {
	webpURL := parserImageURL("article/photo.webp", "w400", "webp")
	canonicalURL, _, articleResponses := articleWithFrame(t, "webp-blog", "224238392250", imageArticleBody(webpURL))
	imageResponses := map[string]parserHTTPResponse{webpURL: parserWebPResponse(t)}
	parser, _, _, imageTransport := newParserTestHarness(selectionAnswer(1), articleResponses, imageResponses)

	result, _, err := parser.Parse(context.Background(), canonicalURL)
	if err != nil {
		t.Fatalf("WebP 圖片應通過尺寸驗證：%v", err)
	}
	requireSameJobResult(t, result, JobResult{
		TotalImages:         1,
		SuccessfulDownloads: 1,
		FailureDownloads:    0,
		ImageURLs:           []string{webpURL},
		Errors:              []string{},
	})
	accepts := imageTransport.requestedAccepts()
	if len(accepts) == 0 {
		t.Fatal("應至少送出一個圖片請求")
	}
	for _, accept := range accepts {
		if accept != "image/jpeg,image/png,image/gif,image/webp" {
			t.Fatalf("圖片請求的 Accept 只能列 Go 能解碼的四種格式：%q", accept)
		}
	}
}

// TestSupportedImageFormatAcceptsWebPButNotAVIF 驗證支援清單包含 jpeg、png、gif、webp，不包含 avif 等其他格式。
func TestSupportedImageFormatAcceptsWebPButNotAVIF(t *testing.T) {
	for _, format := range []string{"jpeg", "png", "gif", "webp"} {
		if !supportedImageFormat(format) {
			t.Errorf("應支援 %s 圖片格式", format)
		}
	}
	for _, format := range []string{"avif", "bmp", "svg", ""} {
		if supportedImageFormat(format) {
			t.Errorf("不應支援 %q 圖片格式", format)
		}
	}
}

// TestParserVerifiesEveryPhotoTheModelSelectsBelowCandidateLimit 驗證模型選中的照片沒有任意的張數上限：
// 65 張照片（低於候選上限 200 張）都會被驗證並依文章順序發布，只受大小與時間限制約束。
func TestParserVerifiesEveryPhotoTheModelSelectsBelowCandidateLimit(t *testing.T) {
	// photoCount 是測試文章裡的照片張數。
	const photoCount = 65
	sources := make([]string, photoCount)
	ids := make([]int, photoCount)
	imageResponses := make(map[string]parserHTTPResponse, photoCount)
	for index := range sources {
		sources[index] = parserImageURL(fmt.Sprintf("article/limit-%02d.jpg", index), "w400", fmt.Sprintf("limit-%02d", index))
		ids[index] = index + 1
		imageResponses[sources[index]] = parserImageResponse(2, 2)
	}
	canonicalURL, _, articleResponses := articleWithFrame(t, "limit-blog", "224238392223", imageArticleBody(sources...))
	parser, _, _, _ := newParserTestHarness(selectionAnswer(ids...), articleResponses, imageResponses)

	result, _, err := parser.Parse(context.Background(), canonicalURL)
	if err != nil {
		t.Fatalf("大小和時間限制內的照片不得受任意張數上限拒絕：%v", err)
	}
	// 高畫質版本的請求回 404，所以每張都沿用原始來源。
	if !reflect.DeepEqual(result.ImageURLs, sources) || result.TotalImages != photoCount || result.SuccessfulDownloads != photoCount {
		t.Fatalf("65 張照片都應依文章順序發布：got=%d total=%d", len(result.ImageURLs), result.TotalImages)
	}
}
