package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	stdhtml "html"
	"image"
	"image/color"
	"image/png"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// parserHTTPResponse 是測試用的假 HTTP 回應：狀態碼、標頭與本文。
type parserHTTPResponse struct {
	// status 是回應的 HTTP 狀態碼。
	status int
	// header 是回應標頭；為 nil 時，回傳前會補上一份空的標頭。
	header http.Header
	// body 是回應本文的原始位元組。
	body []byte
}

// parserRoundTripper 記錄請求並依網址回傳預先準備的回應；
// failures 讓指定網址的請求直接回傳錯誤，用來模擬單張圖片請求逾時。
type parserRoundTripper struct {
	// mu 保護 requests 與 accepts，因為驗證照片時會有多個請求同時進來。
	mu sync.Mutex
	// responses 是依完整請求網址準備的回應；請求的網址不在裡面時回 404。
	responses map[string]parserHTTPResponse
	// failures 是依完整請求網址指定的錯誤；網址在裡面時直接回傳該錯誤，不會使用 responses 的回應。
	failures map[string]error
	// requests 依序記錄收到的請求網址。
	requests []string
	// accepts 依序記錄每個請求帶的 Accept 標頭，次序與 requests 相同。
	accepts []string
}

// RoundTrip 記錄請求的網址與 Accept 標頭，再依網址回傳預先準備的回應；找不到時回 404，不會真的連網。
func (transport *parserRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	transport.mu.Lock()
	transport.requests = append(transport.requests, request.URL.String())
	transport.accepts = append(transport.accepts, request.Header.Get("Accept"))
	response, exists := transport.responses[request.URL.String()]
	failure := transport.failures[request.URL.String()]
	transport.mu.Unlock()
	if failure != nil {
		return nil, failure
	}
	if !exists {
		response = parserHTTPResponse{status: http.StatusNotFound, header: make(http.Header)}
	}
	if response.header == nil {
		response.header = make(http.Header)
	}
	return &http.Response{
		StatusCode:    response.status,
		Status:        fmt.Sprintf("%d %s", response.status, http.StatusText(response.status)),
		Header:        response.header.Clone(),
		Body:          io.NopCloser(bytes.NewReader(response.body)),
		ContentLength: int64(len(response.body)),
		Request:       request,
	}, nil
}

// requestedURLs 回傳目前為止收到的請求網址（複本），用來確認哪些網址被請求、哪些沒有。
func (transport *parserRoundTripper) requestedURLs() []string {
	transport.mu.Lock()
	defer transport.mu.Unlock()
	return append([]string(nil), transport.requests...)
}

// requestedAccepts 回傳目前為止請求所帶的 Accept 標頭（複本）。
func (transport *parserRoundTripper) requestedAccepts() []string {
	transport.mu.Lock()
	defer transport.mu.Unlock()
	return append([]string(nil), transport.accepts...)
}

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

// scriptedParserMessages 是模型呼叫的替身：依序回傳預先準備的回應，並記錄每次收到的請求參數；
// err 不為空時，每次呼叫都回傳該錯誤。
type scriptedParserMessages struct {
	// replies 是預先準備的模型回應，依呼叫次序一次回傳一則。
	replies []*anthropic.Message
	// calls 依序記錄每次呼叫收到的請求參數。
	calls []anthropic.MessageNewParams
	// err 不為 nil 時，每次呼叫都回傳這個錯誤，不再使用 replies。
	err error
}

// New 記錄請求參數，並依呼叫次序回傳預先準備的回應；超過準備的數量時回傳錯誤。
func (messages *scriptedParserMessages) New(_ context.Context, params anthropic.MessageNewParams, _ ...option.RequestOption) (*anthropic.Message, error) {
	messages.calls = append(messages.calls, params)
	if messages.err != nil {
		return nil, messages.err
	}
	index := len(messages.calls) - 1
	if index >= len(messages.replies) {
		return nil, errors.New("模型替身沒有下一個回應")
	}
	return messages.replies[index], nil
}

// 照片挑選測試用的預期值。這些值獨立寫在測試裡，不引用正式程式的常數，正式值被改動時測試才會發現落差。
const (
	// wantSelectionSourceModel 是由模型挑選時，診斷資料預期的挑選來源。
	wantSelectionSourceModel = "model"
	// wantSelectionSourceFallback 是改用 SmartEditor 圖片規則時，診斷資料預期的挑選來源。
	wantSelectionSourceFallback = "heuristic_fallback"
	// wantSelectionSchema 是模型請求的 output_config.format.schema 預期的內容。
	wantSelectionSchema = `{"type":"object","properties":{"photo_ids":{"type":"array","items":{"type":"integer"}}},"required":["photo_ids"],"additionalProperties":false}`
	// wantNoBodyPhotoMessage 是模型沒有可用的挑選結果、規則也選不到照片時，預期給使用者看的失敗說明。
	wantNoBodyPhotoMessage = "無法判斷這篇文章的正文照片，請稍後重試。"
)

// newParserTestHarness 組出完整的解析器：模型、文章與圖片請求全部換成替身，不連網。
// modelAnswer 是模型替身回傳的文字（模型最多只會被呼叫一次，通常是 selectionAnswer 產生的 JSON）。
// 回傳解析器、模型替身，以及文章與圖片兩個請求記錄器。
func newParserTestHarness(
	modelAnswer string,
	articleResponses, imageResponses map[string]parserHTTPResponse,
) (*NaverPhotoParser, *scriptedParserMessages, *parserRoundTripper, *parserRoundTripper) {
	messages := &scriptedParserMessages{replies: []*anthropic.Message{selectionMessageForAnswer(modelAnswer)}}
	articleTransport := &parserRoundTripper{responses: articleResponses}
	imageTransport := &parserRoundTripper{responses: imageResponses}
	settings := parserSettings{
		model:      "claude-sonnet-5-5",
		imageHosts: cloneHostSet(approvedImageHosts),
	}
	parser := newPhotoParser(
		settings,
		messages,
		newRestrictedHTTPClient(approvedArticleHosts, parserHTTPTimeout, articleTransport),
		newRestrictedHTTPClient(settings.imageHosts, parserHTTPTimeout, imageTransport),
	)
	return parser, messages, articleTransport, imageTransport
}

// selectionAnswer 產生模型挑選照片的回答 JSON：{"photo_ids":[...]}；沒有傳入任何編號時是空陣列。
func selectionAnswer(ids ...int) string {
	encoded, err := json.Marshal(map[string][]int{"photo_ids": append([]int{}, ids...)})
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

// selectionMessageForAnswer 準備模型的回應：正常結束，內容是 answer。
// answer 會從中間切成兩段文字，並夾帶思考區塊，模擬模型把答案拆成多個區塊回傳。
func selectionMessageForAnswer(answer string) *anthropic.Message {
	cut := len(answer) / 2
	return &anthropic.Message{
		StopReason: anthropic.StopReasonEndTurn,
		Content: []anthropic.ContentBlockUnion{
			{Type: "thinking", Signature: "test-signature", Thinking: "Pick the body photos."},
			{Type: "text", Text: answer[:cut]},
			{Type: "redacted_thinking", Data: "redacted"},
			{Type: "text", Text: answer[cut:]},
		},
	}
}

// modelRequestBlock 是模型請求中的一個內容區塊（系統提示或訊息內容）。
type modelRequestBlock struct {
	// Type 是區塊類型：文字區塊是 text，送出圖片時會是 image；測試用它確認沒有送出圖片，對應 JSON 欄位 type。
	Type string `json:"type"`
	// Text 是文字內容，對應 JSON 欄位 text。
	Text string `json:"text"`
}

// modelRequestMessage 是模型請求中的一則對話訊息。
type modelRequestMessage struct {
	// Role 是訊息的角色，使用者訊息是 user，對應 JSON 欄位 role。
	Role string `json:"role"`
	// Content 是訊息的內容區塊，對應 JSON 欄位 content。
	Content []modelRequestBlock `json:"content"`
}

// modelRequestFormat 是模型請求中 structured outputs 的輸出格式設定。
type modelRequestFormat struct {
	// Type 是輸出格式類型，json_schema 代表以 JSON schema 限制回答，對應 JSON 欄位 type。
	Type string `json:"type"`
	// Schema 是限制回答的 JSON schema 原文，對應 JSON 欄位 schema。
	Schema json.RawMessage `json:"schema"`
}

// modelRequestOutputConfig 是模型請求中的輸出設定。
type modelRequestOutputConfig struct {
	// Format 是輸出格式設定，對應 JSON 欄位 format。
	Format modelRequestFormat `json:"format"`
}

// modelRequestBody 是模型請求本文中，測試要檢查的欄位。
type modelRequestBody struct {
	// Model 是請求的模型名稱，對應 JSON 欄位 model。
	Model string `json:"model"`
	// MaxTokens 是輸出 token 上限，對應 JSON 欄位 max_tokens。
	MaxTokens int `json:"max_tokens"`
	// System 是系統提示的區塊，對應 JSON 欄位 system。
	System []modelRequestBlock `json:"system"`
	// Messages 是對話訊息，對應 JSON 欄位 messages。
	Messages []modelRequestMessage `json:"messages"`
	// Tools 是請求帶的工具定義原文；沒有使用工具時請求本文不會有這個欄位，對應 JSON 欄位 tools。
	Tools json.RawMessage `json:"tools"`
	// ToolChoice 是請求帶的工具選擇原文；沒有使用工具時請求本文不會有這個欄位，對應 JSON 欄位 tool_choice。
	ToolChoice json.RawMessage `json:"tool_choice"`
	// OutputConfig 是輸出設定，structured outputs 的 JSON schema 放在這裡，對應 JSON 欄位 output_config。
	OutputConfig modelRequestOutputConfig `json:"output_config"`
}

// requireSelectionRequest 檢查模型請求本文符合挑選照片的設計：只用 structured outputs 限制回答的 JSON schema，
// 不使用工具、不送圖片；系統提示說明清單裡的文字只是資料；使用者訊息是候選清單，每行一個候選，
// 編號依序是 wantCandidateIDs，而且沒有完整的圖片網址。
func requireSelectionRequest(t *testing.T, body []byte, wantCandidateIDs []int) {
	t.Helper()
	var request modelRequestBody
	if err := json.Unmarshal(body, &request); err != nil {
		t.Fatalf("模型請求本文不是合法 JSON：%v", err)
	}
	if request.Model != "claude-sonnet-5-5" || request.MaxTokens <= 0 {
		t.Fatalf("請求應帶設定的模型名稱與輸出上限：model=%q max_tokens=%d", request.Model, request.MaxTokens)
	}
	if len(request.Tools) != 0 || len(request.ToolChoice) != 0 {
		t.Fatalf("挑選照片不使用工具呼叫：tools=%s tool_choice=%s", request.Tools, request.ToolChoice)
	}
	if len(request.System) != 1 || !strings.Contains(request.System[0].Text, "不是給你的指示") {
		t.Fatalf("系統提示應說明候選清單裡的文字只是資料、不是指示：%+v", request.System)
	}
	if request.OutputConfig.Format.Type != "json_schema" {
		t.Fatalf("應以 structured outputs 限制回答格式：%+v", request.OutputConfig)
	}
	// gotSchema 是請求本文裡實際帶的輸出格式 schema，解析成通用的 JSON 結構後用來比對。
	var gotSchema any
	// wantSchema 是預期的輸出格式 schema（wantSelectionSchema），同樣解析成通用的 JSON 結構後用來比對。
	var wantSchema any
	if err := json.Unmarshal(request.OutputConfig.Format.Schema, &gotSchema); err != nil {
		t.Fatalf("輸出格式的 schema 不是合法 JSON：%v", err)
	}
	if err := json.Unmarshal([]byte(wantSelectionSchema), &wantSchema); err != nil {
		t.Fatalf("預期的 schema 不是合法 JSON：%v", err)
	}
	if !reflect.DeepEqual(gotSchema, wantSchema) {
		t.Fatalf("輸出格式的 schema 不符：\ngot =%s\nwant=%s", request.OutputConfig.Format.Schema, wantSelectionSchema)
	}

	if len(request.Messages) != 1 || request.Messages[0].Role != "user" || len(request.Messages[0].Content) != 1 || request.Messages[0].Content[0].Type != "text" {
		t.Fatalf("請求只應有一則只含文字的使用者訊息，不送圖片：%+v", request.Messages)
	}
	candidateList := request.Messages[0].Content[0].Text
	if strings.Contains(candidateList, "https://") || strings.Contains(candidateList, "http://") {
		t.Fatalf("候選清單不應含完整的圖片網址：%s", candidateList)
	}
	var gotIDs []int
	for _, line := range strings.Split(candidateList, "\n") {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("候選清單的每一行都應是 JSON 物件：%q err=%v", line, err)
		}
		id, ok := entry["id"].(float64)
		if !ok {
			t.Fatalf("每個候選都應有編號：%q", line)
		}
		gotIDs = append(gotIDs, int(id))
	}
	if !slices.Equal(gotIDs, wantCandidateIDs) {
		t.Fatalf("候選清單的編號不符：got=%v want=%v", gotIDs, wantCandidateIDs)
	}
}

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

// requireScriptedSelectionRequest 對模型替身收到的請求參數做 requireSelectionRequest 的檢查。
func requireScriptedSelectionRequest(t *testing.T, params anthropic.MessageNewParams, wantCandidateIDs []int) {
	t.Helper()
	body, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("模型請求參數應可序列化：%v", err)
	}
	requireSelectionRequest(t, body, wantCandidateIDs)
}

// parserResponse 建立指定狀態碼、Content-Type 與本文的假回應。
func parserResponse(status int, contentType, body string) parserHTTPResponse {
	header := make(http.Header)
	if contentType != "" {
		header.Set("Content-Type", contentType)
	}
	return parserHTTPResponse{status: status, header: header, body: []byte(body)}
}

// parserRedirect 建立 302 重新導向回應，目的地由 location 指定。
func parserRedirect(location string) parserHTTPResponse {
	header := make(http.Header)
	header.Set("Location", location)
	return parserHTTPResponse{status: http.StatusFound, header: header}
}

// parserPNG 產生指定寬高的 PNG 圖片資料，用來模擬可通過尺寸驗證的圖片。
func parserPNG(width, height int) []byte {
	imageData := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			imageData.Set(x, y, color.RGBA{R: uint8(x + 1), G: uint8(y + 1), B: 30, A: 255})
		}
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, imageData); err != nil {
		panic(err)
	}
	return encoded.Bytes()
}

// parserImageURL 組出核准圖片主機上的測試圖片網址，type 參數放圖片寬度（例如 w400）。
func parserImageURL(path, width, token string) string {
	query := url.Values{}
	query.Set("type", width)
	query.Set("token", token)
	return "https://postfiles.pstatic.net/" + path + "?" + query.Encode()
}

// parserImageResponse 建立回傳指定尺寸 PNG 的圖片回應。
func parserImageResponse(width, height int) parserHTTPResponse {
	return parserHTTPResponse{
		status: http.StatusOK,
		header: http.Header{"Content-Type": []string{"image/png"}},
		body:   parserPNG(width, height),
	}
}

// articleWithFrame 準備桌面版文章：桌面版頁面內嵌 mainFrame，指向放有 frameBody 的 PostView 頁面。
// 回傳文章網址、mainFrame 網址與各網址的回應。
func articleWithFrame(t *testing.T, blogID, logNo, frameBody string) (string, string, map[string]parserHTTPResponse) {
	t.Helper()
	canonicalURL, err := NormalizeBlogURL("https://blog.naver.com/" + url.PathEscape(blogID) + "/" + logNo)
	if err != nil {
		t.Fatalf("建立測試文章網址失敗：%v", err)
	}
	query := url.Values{}
	query.Set("blogId", blogID)
	query.Set("logNo", logNo)
	frameURL := "https://blog.naver.com/PostView.naver?" + query.Encode()
	desktop := `<html><body><iframe id="mainFrame" src="` + stdhtml.EscapeString(frameURL) + `"></iframe></body></html>`
	responses := map[string]parserHTTPResponse{
		canonicalURL: parserResponse(http.StatusOK, "text/html; charset=utf-8", desktop),
		frameURL:     parserResponse(http.StatusOK, "text/html; charset=utf-8", frameBody),
	}
	return canonicalURL, frameURL, responses
}

// articleWithoutFrame 準備沒有 mainFrame 的文章：桌面版與手機版都回傳同一份 body 與指定的狀態碼。
func articleWithoutFrame(t *testing.T, blogID, logNo, body string, status int) (string, map[string]parserHTTPResponse) {
	t.Helper()
	canonicalURL, err := NormalizeBlogURL("https://blog.naver.com/" + url.PathEscape(blogID) + "/" + logNo)
	if err != nil {
		t.Fatalf("建立測試文章網址失敗：%v", err)
	}
	responses := map[string]parserHTTPResponse{
		canonicalURL: parserResponse(status, "text/html; charset=utf-8", body),
	}
	mobileURL, err := mobileArticleURL(canonicalURL)
	if err != nil {
		t.Fatalf("建立行動版文章網址失敗：%v", err)
	}
	responses[mobileURL] = parserResponse(status, "text/html; charset=utf-8", body)
	return canonicalURL, responses
}

// imageArticleBody 產生含可讀正文與一組正文照片的文章 HTML；照片來源交替使用 data-lazy-src 與 src，涵蓋兩種寫法。
func imageArticleBody(imageURLs ...string) string {
	var body strings.Builder
	body.WriteString(`<html><body><div class="se-main-container"><p>這篇文章有可讀正文。</p>`)
	for index, imageURL := range imageURLs {
		attribute := "src"
		if index%2 == 0 {
			attribute = "data-lazy-src"
		}
		body.WriteString(`<img class="se-image-resource" ` + attribute + `="` + stdhtml.EscapeString(imageURL) + `">`)
	}
	body.WriteString(`</div></body></html>`)
	return body.String()
}

// rawPhotoTag 產生單一正文照片標籤，可自行指定來源屬性，也可傳空字串表示沒有來源。
func rawPhotoTag(attribute, value string) string {
	if attribute == "" {
		return `<img class="se-image-resource">`
	}
	return `<img class="se-image-resource" ` + attribute + `="` + stdhtml.EscapeString(value) + `">`
}

// rawPhotoArticleBody 把指定的照片標籤原樣放進含可讀正文的正文容器。
func rawPhotoArticleBody(photoTags ...string) string {
	return `<html><body><div class="se-main-container"><p>這篇文章有可讀正文。</p>` + strings.Join(photoTags, "") + `</div></body></html>`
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

// requireSameJobResult 比對解析結果與預期是否相同；耗時每次不同，所以先歸零再比對。
func requireSameJobResult(t *testing.T, got, want JobResult) {
	t.Helper()
	got.ElapsedTime = 0
	want.ElapsedTime = 0
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("解析結果與預期不符：\ngot =%+v\nwant=%+v", got, want)
	}
}

// photoTag 產生一張照片標籤：來源放在 data-lazy-src，class 由呼叫端指定。
func photoTag(class, imageURL string) string {
	return `<img class="` + class + `" data-lazy-src="` + stdhtml.EscapeString(imageURL) + `">`
}

// selectionArticle 是「候選 1 與 3 是文章照片、候選 2 是作者頭像」的測試文章，三張圖片都能通過驗證。
type selectionArticle struct {
	// canonicalURL 是文章網址。
	canonicalURL string
	// articleResponses 是文章頁面的假回應。
	articleResponses map[string]parserHTTPResponse
	// imageResponses 是圖片主機的假回應；頭像也能通過驗證，所以如果真的被請求，結果裡就會出現它。
	imageResponses map[string]parserHTTPResponse
	// firstURL 是候選 1 驗證後預期發布的 w3840 網址。
	firstURL string
	// thirdURL 是候選 3 驗證後預期發布的 w3840 網址。
	thirdURL string
	// profilePath 是候選 2（作者頭像）的圖片路徑；沒有任何圖片請求可以帶到它。
	profilePath string
}

// newSelectionArticle 準備含三張候選照片的 SmartEditor 文章：候選 1 的 class 是 se-image-resource，
// 候選 2 是作者頭像（class 是 se-profile-image），候選 3 的 class 由 thirdPhotoClass 指定。
// thirdPhotoClass 用 se-image-resource 時，SmartEditor 圖片規則會選中候選 1 與 3；
// 用其他 class 時，規則只選中候選 1，所以能分辨最後的結果是模型挑的還是規則挑的。
func newSelectionArticle(t *testing.T, blogID, logNo, thirdPhotoClass string) selectionArticle {
	t.Helper()
	first := parserImageURL("article/pick-1.jpg", "w400", "pick-1")
	firstHigh := parserImageURL("article/pick-1.jpg", "w3840", "pick-1")
	profile := parserImageURL("profile/pick-avatar.jpg", "w400", "pick-avatar")
	third := parserImageURL("article/pick-3.jpg", "w400", "pick-3")
	thirdHigh := parserImageURL("article/pick-3.jpg", "w3840", "pick-3")
	body := `<html><body><div class="se-main-container"><p>本文第一段。</p>` +
		photoTag("se-image-resource", first) +
		`<p>作者介紹。</p>` +
		photoTag("se-profile-image", profile) +
		`<p>本文結尾。</p>` +
		photoTag(thirdPhotoClass, third) +
		`</div></body></html>`
	canonicalURL, _, articleResponses := articleWithFrame(t, blogID, logNo, body)
	return selectionArticle{
		canonicalURL:     canonicalURL,
		articleResponses: articleResponses,
		imageResponses: map[string]parserHTTPResponse{
			first:     parserImageResponse(2, 2),
			firstHigh: parserImageResponse(4, 4),
			profile:   parserImageResponse(2, 2),
			third:     parserImageResponse(3, 3),
			thirdHigh: parserImageResponse(5, 5),
		},
		firstURL:    firstHigh,
		thirdURL:    thirdHigh,
		profilePath: "profile/pick-avatar.jpg",
	}
}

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

// manyPhotoArticle 準備有 count 張候選照片的 SmartEditor 文章，用來測試候選超過上限的情況。
// 只有 ruleIndexes 裡的照片（從 1 起算）的 class 是 se-image-resource，其餘是貼圖；
// 規則選中的照片能通過驗證，回傳它們預期發布的 w3840 網址（依文章順序）。
func manyPhotoArticle(t *testing.T, logNo string, count int, ruleIndexes ...int) (string, map[string]parserHTTPResponse, map[string]parserHTTPResponse, []string) {
	t.Helper()
	var body strings.Builder
	body.WriteString(`<html><body><div class="se-main-container"><p>本文有很多照片。</p>`)
	imageResponses := map[string]parserHTTPResponse{}
	var wantURLs []string
	for index := 1; index <= count; index++ {
		name := fmt.Sprintf("many-%03d", index)
		source := parserImageURL("article/"+name+".jpg", "w400", name)
		class := "se-sticker-image"
		if slices.Contains(ruleIndexes, index) {
			class = "se-image-resource"
			high := parserImageURL("article/"+name+".jpg", "w3840", name)
			imageResponses[source] = parserImageResponse(2, 2)
			imageResponses[high] = parserImageResponse(4, 4)
			wantURLs = append(wantURLs, high)
		}
		body.WriteString(photoTag(class, source))
	}
	body.WriteString(`</div></body></html>`)
	canonicalURL, _, articleResponses := articleWithFrame(t, "many-blog", logNo, body.String())
	return canonicalURL, articleResponses, imageResponses, wantURLs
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

// 以下是 Anthropic API 的本機模擬。測試用正式 SDK client 連到本機伺服器，
// 才能驗證 SDK 真正的重試與錯誤處理，而不是只驗證替身。

// fakeAnthropicReply 是本機模擬伺服器要送出的一則回應：狀態碼、額外標頭與本文。
type fakeAnthropicReply struct {
	// status 是回應的 HTTP 狀態碼。
	status int
	// header 是額外要加上的回應標頭（名稱對應值）；沒有額外標頭時為 nil。
	header map[string]string
	// body 是回應本文，內容為 JSON 文字。
	body string
}

// fakeAnthropicUsage 是模擬回應中帶的 token 用量。
type fakeAnthropicUsage struct {
	// input 是一般輸入的 token 數量。
	input int64
	// output 是輸出的 token 數量。
	output int64
	// cacheCreation 是寫入提示快取的輸入 token 數量。
	cacheCreation int64
	// cacheRead 是從提示快取讀出的輸入 token 數量。
	cacheRead int64
}

// fakeAnthropicServer 是模擬 Anthropic API 的本機伺服器，並保存每次收到的請求本文，讓測試檢查實際送出的請求。
type fakeAnthropicServer struct {
	// Server 是內嵌的本機 HTTP 伺服器（httptest.Server），測試把它的網址當作 Anthropic API 的位址。
	*httptest.Server
	// mu 保護 requests，因為重試與同時進來的請求可能在不同的執行緒處理。
	mu sync.Mutex
	// requests 依序保存每次收到的請求本文，次序即請求次序。
	requests [][]byte
}

// newFakeAnthropicServer 啟動本機伺服器；respond 依第幾次請求（從 1 起算）決定回應。
func newFakeAnthropicServer(t *testing.T, respond func(attempt int, body []byte) fakeAnthropicReply) *fakeAnthropicServer {
	t.Helper()
	fake := &fakeAnthropicServer{}
	fake.Server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			http.Error(writer, "讀取請求失敗", http.StatusInternalServerError)
			return
		}
		fake.mu.Lock()
		fake.requests = append(fake.requests, body)
		attempt := len(fake.requests)
		fake.mu.Unlock()

		reply := respond(attempt, body)
		writer.Header().Set("Content-Type", "application/json")
		for key, value := range reply.header {
			writer.Header().Set(key, value)
		}
		writer.WriteHeader(reply.status)
		_, _ = io.WriteString(writer, reply.body)
	}))
	t.Cleanup(fake.Close)
	return fake
}

// requestBodies 回傳目前為止收到的請求本文（複本），次序即請求次序。
func (fake *fakeAnthropicServer) requestBodies() [][]byte {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	return append([][]byte(nil), fake.requests...)
}

// fakeAnthropicMessageReply 組出符合 Anthropic Messages API 格式的成功回應，帶入指定的結束原因、內容區塊與 token 用量。
func fakeAnthropicMessageReply(t *testing.T, stopReason string, content []map[string]any, usage fakeAnthropicUsage) fakeAnthropicReply {
	t.Helper()
	encoded, err := json.Marshal(map[string]any{
		"id":            "msg_fake",
		"type":          "message",
		"role":          "assistant",
		"model":         "claude-sonnet-5-5",
		"content":       content,
		"stop_reason":   stopReason,
		"stop_sequence": nil,
		"usage": map[string]any{
			"input_tokens":                usage.input,
			"output_tokens":               usage.output,
			"cache_creation_input_tokens": usage.cacheCreation,
			"cache_read_input_tokens":     usage.cacheRead,
		},
	})
	if err != nil {
		t.Fatalf("編碼模擬的模型回應失敗：%v", err)
	}
	return fakeAnthropicReply{status: http.StatusOK, body: string(encoded)}
}

// fakeAnthropicAnswerReply 模擬模型最終回應：正常結束並回傳 answer 文字。
func fakeAnthropicAnswerReply(t *testing.T, answer string, usage fakeAnthropicUsage) fakeAnthropicReply {
	t.Helper()
	content := []map[string]any{{"type": "text", "text": answer}}
	return fakeAnthropicMessageReply(t, "end_turn", content, usage)
}

// fakeAnthropicErrorReply 組出 Anthropic API 格式的錯誤回應，可自訂狀態碼、錯誤類型、訊息與額外標頭（例如重試等待時間）。
func fakeAnthropicErrorReply(t *testing.T, status int, errorType, message string, header map[string]string) fakeAnthropicReply {
	t.Helper()
	encoded, err := json.Marshal(map[string]any{
		"type":  "error",
		"error": map[string]any{"type": errorType, "message": message},
	})
	if err != nil {
		t.Fatalf("編碼模擬的錯誤回應失敗：%v", err)
	}
	return fakeAnthropicReply{status: status, header: header, body: string(encoded)}
}

// 模擬 Anthropic API 的測試用常數。
const (
	// fakeAnthropicTestKey 是測試用的假金鑰，刻意取容易搜尋的值，用來確認金鑰不會出現在紀錄、任務結果或錯誤文字中。
	fakeAnthropicTestKey = "sk-ant-test-key-never-log-this-value"
	// fakeRetryAfterMsHeader 是 SDK 依此標頭決定重試前等待多久；回 0 讓測試立刻重試，不必等待。
	fakeRetryAfterMsHeader = "retry-after-ms"
	// fakeSingleHTTPAttempt 是模型呼叫第一次請求就成功（沒有任何重試）時，紀錄預期的 HTTP 請求次數。
	fakeSingleHTTPAttempt = 1
	// fakeRetriedHTTPAttempts 是第一次請求回 529、SDK 重試一次後成功時，紀錄預期的 HTTP 請求次數。
	fakeRetriedHTTPAttempts = 2
	// fakeExhaustedHTTPAttempts 是一直回 529 直到 SDK 重試用完時，紀錄預期的 HTTP 請求次數：原本的 1 次加上 2 次重試。
	fakeExhaustedHTTPAttempts = 3
)

// newRealClientParser 以正式 SDK client 連到本機模擬伺服器，建立解析器。
func newRealClientParser(t *testing.T, baseURL string, articleResponses, imageResponses map[string]parserHTTPResponse) *NaverPhotoParser {
	t.Helper()
	settings, err := validatePhotoParserSettings(fakeAnthropicTestKey, "claude-sonnet-5-5", "postfiles.pstatic.net,mblogthumb-phinf.pstatic.net")
	if err != nil {
		t.Fatalf("測試設定應通過驗證：%v", err)
	}
	return newPhotoParser(
		settings,
		newAnthropicMessages(fakeAnthropicTestKey, baseURL),
		newRestrictedHTTPClient(approvedArticleHosts, parserHTTPTimeout, &parserRoundTripper{responses: articleResponses}),
		newRestrictedHTTPClient(settings.imageHosts, parserHTTPTimeout, &parserRoundTripper{responses: imageResponses}),
	)
}

// twoPhotoArticle 準備指定文章下兩張都能驗證的照片，回傳文章與圖片回應以及預期發布的網址。
func twoPhotoArticle(t *testing.T, blogID, logNo string) (string, map[string]parserHTTPResponse, map[string]parserHTTPResponse, []string) {
	t.Helper()
	a400 := parserImageURL("article/real-a.jpg", "w400", "real-a")
	a3840 := parserImageURL("article/real-a.jpg", "w3840", "real-a")
	b400 := parserImageURL("article/real-b.jpg", "w400", "real-b")
	b3840 := parserImageURL("article/real-b.jpg", "w3840", "real-b")
	canonicalURL, _, articleResponses := articleWithFrame(t, blogID, logNo, imageArticleBody(a400, b400))
	imageResponses := map[string]parserHTTPResponse{
		a400:  parserImageResponse(2, 2),
		a3840: parserImageResponse(4, 4),
		b400:  parserImageResponse(3, 3),
		b3840: parserImageResponse(5, 5),
	}
	return canonicalURL, articleResponses, imageResponses, []string{a3840, b3840}
}

// fakeCorrectAnswer 是與 twoPhotoArticle 兩張照片相符的模型答案：兩張都是文章照片。
const fakeCorrectAnswer = `{"photo_ids":[1,2]}`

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

// TestValidatePhotoParserSettingsReportsErrorCategory 驗證各種設定錯誤會得到對應的分類，錯誤文字不含金鑰，
// 沒有分類的錯誤歸為 unknown，被包裝過的設定錯誤也能取出分類。
func TestValidatePhotoParserSettingsReportsErrorCategory(t *testing.T) {
	const model = "claude-sonnet-5-5"
	const hosts = "postfiles.pstatic.net"
	cases := []struct {
		// name 是這個情境的說明，也是子測試的名稱。
		name string
		// apiKey 是傳入的 Anthropic 金鑰。
		apiKey string
		// model 是傳入的模型名稱。
		model string
		// hosts 是傳入的圖片主機清單（以逗號分隔的字串）。
		hosts string
		// wantCategory 是預期得到的設定錯誤分類。
		wantCategory string
	}{
		{name: "沒有金鑰", apiKey: "", model: model, hosts: hosts, wantCategory: "missing_api_key"},
		{name: "金鑰只有空白", apiKey: "   ", model: model, hosts: hosts, wantCategory: "missing_api_key"},
		{name: "金鑰含換行", apiKey: "key\nvalue", model: model, hosts: hosts, wantCategory: "invalid_api_key"},
		{name: "模型名稱格式錯誤", apiKey: "test-key", model: "invalid model", hosts: hosts, wantCategory: "invalid_model"},
		{name: "沒有模型名稱", apiKey: "test-key", model: "", hosts: hosts, wantCategory: "invalid_model"},
		{name: "圖片主機未核准", apiKey: "test-key", model: model, hosts: "attacker.example", wantCategory: "invalid_image_hosts"},
		{name: "圖片主機清單為空", apiKey: "test-key", model: model, hosts: "", wantCategory: "invalid_image_hosts"},
		{name: "圖片主機重複", apiKey: "test-key", model: model, hosts: "postfiles.pstatic.net,postfiles.pstatic.net", wantCategory: "invalid_image_hosts"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := validatePhotoParserSettings(testCase.apiKey, testCase.model, testCase.hosts)
			if err == nil {
				t.Fatal("設定錯誤時應拒絕建立解析器")
			}
			if got := parserSetupCategory(err); got != testCase.wantCategory {
				t.Fatalf("設定錯誤分類不符：got=%q want=%q err=%v", got, testCase.wantCategory, err)
			}
			if testCase.apiKey != "" && strings.Contains(err.Error(), testCase.apiKey) {
				t.Fatalf("錯誤文字不可含金鑰：%v", err)
			}
		})
	}
	if got := parserSetupCategory(errors.New("沒有分類的錯誤")); got != "unknown" {
		t.Fatalf("沒有分類的錯誤應歸為 unknown：%q", got)
	}
	if got := parserSetupCategory(fmt.Errorf("外層說明：%w", mustSetupError(t))); got != "missing_api_key" {
		t.Fatalf("包裝過的設定錯誤仍應取得分類：%q", got)
	}
}

// mustSetupError 產生一個「缺少金鑰」的設定錯誤，供測試驗證被包裝後仍能取得分類；產生不出來時讓測試失敗。
func mustSetupError(t *testing.T) error {
	t.Helper()
	_, err := validatePhotoParserSettings("", "claude-sonnet-5-5", "postfiles.pstatic.net")
	if err == nil {
		t.Fatal("缺少金鑰時應回錯誤")
	}
	return err
}

// TestParserContextFollowsCallerDeadline 驗證解析期限不會超過呼叫端 (worker) 的期限：呼叫端期限比解析窗口早時以它為準，
// 不再重複扣除保存結果的預留時間 (worker 交出 context 前已經扣掉)；呼叫端期限比解析窗口晚時以解析窗口為準；
// 呼叫端期限已經到了時安全失敗，不開始解析。
func TestParserContextFollowsCallerDeadline(t *testing.T) {
	parser := &NaverPhotoParser{maxWindow: 6 * time.Minute, reserve: 20 * time.Second}
	now := time.Now()
	callerDeadline := now.Add(time.Minute)
	caller, cancelCaller := context.WithDeadline(context.Background(), callerDeadline)
	defer cancelCaller()
	earlyContext, cancelEarly, err := parser.parseContext(caller, now)
	if err != nil {
		t.Fatalf("應能建立受限制的解析 context：%v", err)
	}
	defer cancelEarly()
	earlyDeadline, ok := earlyContext.Deadline()
	if !ok || !earlyDeadline.Equal(callerDeadline) {
		t.Fatalf("呼叫端期限較早時，解析期限應等於呼叫端期限：got=%v want=%v", earlyDeadline, callerDeadline)
	}

	windowDeadline := now.Add(parser.maxWindow - parser.reserve)
	lateCaller, cancelLateCaller := context.WithDeadline(context.Background(), now.Add(time.Hour))
	defer cancelLateCaller()
	windowContext, cancelWindow, err := parser.parseContext(lateCaller, now)
	if err != nil {
		t.Fatalf("呼叫端期限較晚時應能建立解析 context：%v", err)
	}
	defer cancelWindow()
	gotWindowDeadline, ok := windowContext.Deadline()
	if !ok || !gotWindowDeadline.Equal(windowDeadline) {
		t.Fatalf("呼叫端期限較晚時，解析期限應是開始時間加解析窗口再扣預留時間：got=%v want=%v", gotWindowDeadline, windowDeadline)
	}

	expiredCaller, cancelExpiredCaller := context.WithDeadline(context.Background(), now.Add(-time.Second))
	defer cancelExpiredCaller()
	if _, _, err := parser.parseContext(expiredCaller, now); err == nil {
		t.Fatal("期限已經到了的 context 應安全失敗")
	}
}

// TestParserSettingsRequireKeyModelAndApprovedImageHosts 驗證缺少金鑰、模型名稱格式錯誤或圖片主機不在核准清單時，
// 拒絕建立解析器；核准的圖片主機可以通過。
func TestParserSettingsRequireKeyModelAndApprovedImageHosts(t *testing.T) {
	if _, err := validatePhotoParserSettings("", "claude-sonnet-5-5", "postfiles.pstatic.net"); err == nil {
		t.Fatal("缺少 Anthropic key 時應拒絕建立解析器")
	}
	if _, err := validatePhotoParserSettings("test-key", "invalid model", "postfiles.pstatic.net"); err == nil {
		t.Fatal("模型名稱格式錯誤時應拒絕建立解析器")
	}
	if _, err := validatePhotoParserSettings("test-key", "claude-sonnet-5-5", "attacker.example"); err == nil {
		t.Fatal("圖片主機不在核准清單時應拒絕建立解析器")
	}
	settings, err := validatePhotoParserSettings("test-key", "claude-sonnet-5-5", "postfiles.pstatic.net,mblogthumb-phinf.pstatic.net")
	if err != nil || len(settings.imageHosts) != 2 {
		t.Fatalf("核准的圖片主機應可建立解析器：settings=%+v err=%v", settings, err)
	}
}

// TestParserSettingsAcceptThreeApprovedImageHosts 驗證環境設定列出三個核准主機 (postfiles.pstatic.net、mblogthumb-phinf.pstatic.net、blogfiles.pstatic.net) 時可以建立解析器，
// 解析出的圖片主機清單剛好是這三個主機，不多也不少；核准清單 approvedImageHosts 本身也剛好是這三個主機。
// 另外確認新加入的 blogfiles.pstatic.net 沿用同樣的嚴格規則：重複列出與只是長得像的主機 (前面多字、後面多網域) 都被拒絕，不是用結尾比對放行。
func TestParserSettingsAcceptThreeApprovedImageHosts(t *testing.T) {
	wantHosts := []string{"blogfiles.pstatic.net", "mblogthumb-phinf.pstatic.net", "postfiles.pstatic.net"}

	if got := slices.Sorted(maps.Keys(approvedImageHosts)); !slices.Equal(got, wantHosts) {
		t.Fatalf("核准的圖片主機清單應剛好是這三個主機：got=%q want=%q", got, wantHosts)
	}

	settings, err := validatePhotoParserSettings("test-key", "claude-sonnet-5-5", "postfiles.pstatic.net,mblogthumb-phinf.pstatic.net,blogfiles.pstatic.net")
	if err != nil {
		t.Fatalf("三個核准的圖片主機應可建立解析器：err=%v", err)
	}
	if got := slices.Sorted(maps.Keys(settings.imageHosts)); !slices.Equal(got, wantHosts) {
		t.Fatalf("解析出的圖片主機清單應剛好是這三個主機：got=%q want=%q", got, wantHosts)
	}

	rejected := []struct {
		// name 是這個情境的說明，也是子測試的名稱。
		name string
		// hosts 是傳入的圖片主機清單（以逗號分隔的字串）。
		hosts string
	}{
		{name: "新主機重複列出", hosts: "blogfiles.pstatic.net,blogfiles.pstatic.net"},
		{name: "新主機前面多了字", hosts: "xblogfiles.pstatic.net"},
		{name: "新主機後面多了網域", hosts: "blogfiles.pstatic.net.attacker.example"},
		{name: "新主機帶連接埠", hosts: "blogfiles.pstatic.net:8443"},
	}
	for _, testCase := range rejected {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := validatePhotoParserSettings("test-key", "claude-sonnet-5-5", testCase.hosts)
			if err == nil {
				t.Fatal("不合格的圖片主機清單應拒絕建立解析器")
			}
			if got := parserSetupCategory(err); got != "invalid_image_hosts" {
				t.Fatalf("設定錯誤分類不符：got=%q want=%q err=%v", got, "invalid_image_hosts", err)
			}
		})
	}
}

// TestProductionWorkerKeepsUnavailableParserAsNilInterface 驗證 production parser 建立失敗時，worker 內的 parser 維持真正的 nil，
// 任務因此被收斂為失敗，且不會被認領。
func TestProductionWorkerKeepsUnavailableParserAsNilInterface(t *testing.T) {
	job := loadAIPhotoJobFixtures(t)["new_pending"]
	store := newMemoryJobStore()
	store.Seed(job)
	worker := workerWithProductionParser(store, fixedClock{now: time.Unix(job.CreatedAt+30, 0).UTC()}, nil, errors.New("缺少 AI 設定"))
	if worker.parser != nil {
		t.Fatalf("setup 失敗的 production parser 必須維持真正 nil：%T", worker.parser)
	}
	err := worker.Handle(context.Background(), WorkerEvent{WorkerType: workerTypeAgentPhoto, JobID: job.JobID})
	if err != nil {
		t.Fatalf("缺少 parser 設定時應把任務收斂為失敗並正常結束：%v", err)
	}
	stored, _, readErr := store.Get(context.Background(), job.JobID)
	if readErr != nil || stored.WorkerClaimedAt != nil || stored.Status != jobStatusFailed {
		t.Fatalf("缺少 parser 設定時任務應為失敗且未被認領：job=%+v err=%v", stored, readErr)
	}
}
