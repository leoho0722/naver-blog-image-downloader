package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambdacontext"
	"github.com/aws/smithy-go"
)

// 提交入口與背景事件共用的基本常數：受理的路徑、事件類型標記、請求大小上限與重試次數。
const (
	// agentPhotoPath 是唯一受理的 API 路徑，其他路徑一律回 404。
	agentPhotoPath = "/api/photos/agent"
	// maxRequestBodyBytes 是請求本文大小上限 (16 KiB，單位是位元組)，避免超大請求拖慢服務。
	maxRequestBodyBytes = 16 << 10
)

// 驗證用的正規表示式：檢查 Idempotency-Key、部落格 ID 與文章編號的寫法。
var (
	// canonicalUUIDPattern 檢查 UUID 的標準 8-4-4-4-12 寫法 (Idempotency-Key 必須是 UUID)，大小寫字母都接受。
	canonicalUUIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	// blogIDPattern 檢查部落格 ID 只含文字、數字、底線與連字號，開頭必須是文字或數字，且最多 64 個字元。
	blogIDPattern = regexp.MustCompile(`^[\pL\pN][\pL\pN_-]{0,63}$`)
	// postIDPattern 檢查文章編號是 1 到 20 位的數字。
	postIDPattern = regexp.MustCompile(`^[0-9]{1,20}$`)
)

// 提交入口直接回給呼叫端的固定說明文字。
// 說明要讓一般使用者看得懂、能照著做，不出現內部用語；技術原因另外寫進結構化紀錄。
const (
	// invalidArticleURLMessage 是文章網址本身不合格 (缺少網址、不是 HTTPS、不支援的主機、不是單篇文章等) 時的說明，狀態碼 400；
	// 使用者換一個網址就能解決，所以只有網址驗證失敗才用它，其他請求格式問題改用 requestFormatMessage。
	// 文字與 Web 規格範例「Show a rejected article URL message」一致。
	invalidArticleURLMessage = "請貼上單篇 Naver 部落格文章的網址。"
	// serviceBusyMessage 是暫時無法處理、稍後重試即可恢復時的說明，狀態碼 503；Web 對 503 會自動重試，最後才顯示它。
	serviceBusyMessage = "服務暫時忙碌，請稍後再試一次。"
	// requestConflictOtherJobMessage 是同一把請求鍵已綁定其他任務時的說明，狀態碼 409。
	requestConflictOtherJobMessage = "這次送出與先前的請求衝突，請重新送出一次。"
	// requestConflictOtherArticleMessage 是同一把請求鍵已用於另一篇文章時的說明，狀態碼 409。
	requestConflictOtherArticleMessage = "這次送出與先前另一篇文章的請求衝突，請重新送出一次。"
	// requestFormatMessage 是請求的整體格式無法處理 (缺少或不是 UUID 的 Idempotency-Key、本文過大、JSON 格式錯誤、
	// 未知欄位、多餘資料、編碼無法解開、事件版本不對) 時的說明，狀態碼 400；
	// 使用者無法自行修正，只能重新整理後再試，所以不可要求使用者換網址。
	requestFormatMessage = "這次送出的內容無法處理，請重新整理頁面後再試一次。"
	// routeNotFoundMessage 是請求的路徑不是受理的路徑時的說明，狀態碼 404。
	routeNotFoundMessage = "找不到要求的服務，請重新整理頁面後再試一次。"
	// methodNotAllowedMessage 是請求的方法不是受理的方法時的說明，狀態碼 405。
	methodNotAllowedMessage = "這個操作目前不支援，請重新整理頁面後再試一次。"
)

// 提交入口寫進結構化紀錄用的事件名稱。欄位 event 讓 CloudWatch Logs Insights 可以直接篩選紀錄種類。
const (
	// logEventSubmitRejected 是提交入口沒有受理請求 (回 4xx 或 503，或重送已逾期未受理的任務而收斂為失敗的 500) 時那一筆紀錄的事件名稱；
	// 欄位 reason 說明是哪一種情況，使用者看到的白話說明背後的技術原因由它查證。
	logEventSubmitRejected = "submit_rejected"
)

// 提交入口沒有受理請求的原因，寫進紀錄的 reason 欄位 (英文 snake_case，方便篩選)。
const (
	// submitReasonUnsupportedEventVersion 代表事件不是 HTTP API v2 的 2.0 格式。
	submitReasonUnsupportedEventVersion = "unsupported_event_version"
	// submitReasonRouteNotFound 代表請求路徑不是 agentPhotoPath。
	submitReasonRouteNotFound = "route_not_found"
	// submitReasonMethodNotAllowed 代表請求方法不是 POST。
	submitReasonMethodNotAllowed = "method_not_allowed"
	// submitReasonDependencyMissing 代表提交入口缺少儲存、派送器或時鐘，尚未設定完成。
	submitReasonDependencyMissing = "dependency_missing"
	// submitReasonParserNotReady 代表 AI 解析器尚未就緒 (沒有提供檢查、設定有誤或讀取 secret 暫時失敗)。
	submitReasonParserNotReady = "parser_not_ready"
	// submitReasonInvalidRequest 代表請求本文、文章網址或 Idempotency-Key 沒有通過驗證；細節寫在 detail 欄位。
	submitReasonInvalidRequest = "invalid_request"
	// submitReasonKeyBoundToOtherJob 代表同一把 Idempotency-Key 已綁定其他任務，或綁定的不是 AI 任務。
	submitReasonKeyBoundToOtherJob = "key_bound_to_other_job"
	// submitReasonKeyUsedForOtherArticle 代表同一把 Idempotency-Key 已用於另一篇文章。
	submitReasonKeyUsedForOtherArticle = "key_used_for_other_article"
	// submitReasonStoreReadFailed 代表暫時讀不到任務。
	submitReasonStoreReadFailed = "store_read_failed"
	// submitReasonStoreCreateFailed 代表暫時無法建立任務。
	submitReasonStoreCreateFailed = "store_create_failed"
	// submitReasonCreateContention 代表建立任務時反覆遇到競爭，超過重試次數。
	submitReasonCreateContention = "create_contention"
	// submitReasonReplayNotDispatchable 代表重送的任務不在可派送的狀態 (不是處理中也不是失敗，又沒有受理紀錄)，所以不再派送。
	submitReasonReplayNotDispatchable = "replay_not_dispatchable"
	// submitReasonExpiredOnReplay 代表重送時發現任務已逾期，又沒有派送確認也沒有 worker 認領，
	// 已收斂為逾時失敗並回 500；這是正常收斂，不是錯誤。
	submitReasonExpiredOnReplay = "expired_on_replay"
	// submitReasonExpireSaveFailed 代表重送時發現任務已逾期未受理，但暫時無法把它保存為逾時失敗。
	submitReasonExpireSaveFailed = "expire_save_failed"
	// submitReasonExpireContention 代表重送時發現任務已逾期未受理，但把它保存為逾時失敗時反覆遇到競爭，超過重試次數。
	submitReasonExpireContention = "expire_contention"
	// submitReasonConfirmStateChanged 代表派送已確認，但任務已不是處理中 (例如已逾期或已失敗)，需要呼叫端重送。
	submitReasonConfirmStateChanged = "confirm_state_changed"
	// submitReasonConfirmSaveFailed 代表派送已確認，但暫時無法保存確認時間。
	submitReasonConfirmSaveFailed = "confirm_save_failed"
	// submitReasonConfirmContention 代表派送已確認，但保存確認時間時反覆遇到競爭，超過重試次數。
	submitReasonConfirmContention = "confirm_contention"
	// submitReasonRejectionSaveFailed 代表派送被確定拒絕，但任務狀態無法安全更新為失敗。
	submitReasonRejectionSaveFailed = "rejection_save_failed"
	// submitReasonRejectionContention 代表派送被確定拒絕，但把任務更新為失敗時反覆遇到競爭，超過重試次數。
	submitReasonRejectionContention = "rejection_contention"
)

// submissionRequest 是請求本文的 JSON 格式，只允許 blog_url 一個欄位。
type submissionRequest struct {
	// BlogURL 是呼叫端要解析的文章網址，尚未正規化，之後由 NormalizeBlogURL 處理。
	BlogURL string `json:"blog_url"`
}

// apiResponse 是回給呼叫端的 JSON 本文：成功時帶 job_id 與 status，失敗時只帶 error 說明。
type apiResponse struct {
	// JobID 是受理的任務 ID，只在成功 (202) 時有值；空字串時 JSON 會省略這個欄位。
	JobID string `json:"job_id,omitempty"`
	// Status 是任務狀態，成功 (202) 時固定是 processing；空字串時 JSON 會省略這個欄位。
	Status string `json:"status,omitempty"`
	// Error 是給呼叫端看的白話錯誤說明，只在失敗時有值；空字串時 JSON 會省略這個欄位。
	Error string `json:"error,omitempty"`
}

// Handle 處理一次提交請求，回應碼的意義如下：
//   - 202：任務已受理 (新建立，或同一把 Idempotency-Key 重送)，回傳 job_id 與 processing。
//   - 400：文章網址不合格 (請使用者換網址)，或請求格式、Idempotency-Key 無效 (請使用者重新整理後再試)。
//   - 404、405：API 路徑或 HTTP 方法不對。
//   - 409：同一把 Idempotency-Key 已綁定其他文章或其他任務。
//   - 503：解析器尚未就緒、暫時無法讀寫 S3，或派送結果不明；可用同一把 Idempotency-Key 重試。
//   - 500：任務已確定失敗 (例如派送被確定拒絕)，回傳已保存的錯誤說明。
//
// 所有回應的 error 都是一般使用者看得懂、能照做的白話說明，不提內部用語；
// 沒有受理的技術原因 (哪一種情況、底層錯誤的分類) 另外寫進結構化紀錄。
func (s *Submitter) Handle(ctx context.Context, request events.APIGatewayV2HTTPRequest) events.APIGatewayV2HTTPResponse {
	if request.Version != "2.0" {
		return s.reject(slog.LevelWarn, http.StatusBadRequest, requestFormatMessage, "", submitReasonUnsupportedEventVersion)
	}
	if requestPathWithoutStage(request) != agentPhotoPath {
		return s.reject(slog.LevelInfo, http.StatusNotFound, routeNotFoundMessage, "", submitReasonRouteNotFound)
	}
	if request.RequestContext.HTTP.Method != http.MethodPost {
		return s.reject(slog.LevelInfo, http.StatusMethodNotAllowed, methodNotAllowedMessage, "", submitReasonMethodNotAllowed)
	}
	if s == nil || s.store == nil || s.dispatcher == nil || s.clock == nil {
		return s.busy("", submitReasonDependencyMissing)
	}
	if s.parser == nil || !s.parser.ParserReady() {
		return s.busy("", submitReasonParserNotReady)
	}

	input, err := parseSubmissionRequest(request)
	if err != nil {
		// 驗證錯誤的文字只描述哪一項不合格，不含使用者送來的網址或鍵的內容，可以放心寫進紀錄。
		// 紀錄的 reason 與 detail 維持原樣；只有回給使用者的說明依錯誤種類區分，見 submissionRejectionMessage。
		return s.reject(slog.LevelInfo, http.StatusBadRequest, submissionRejectionMessage(err), "", submitReasonInvalidRequest, slog.String("detail", err.Error()))
	}
	return s.submit(ctx, input, invokedFunctionARN(ctx))
}

// reject 記錄沒有受理的技術原因，再回傳只帶白話說明的錯誤回應。
// jobID 是已知的任務 ID，還不知道時傳空字串，紀錄就不會有 job_id 欄位。
func (s *Submitter) reject(level slog.Level, status int, message, jobID, reason string, attrs ...slog.Attr) events.APIGatewayV2HTTPResponse {
	s.logRejected(level, status, jobID, reason, attrs...)
	return errorResponse(status, message)
}

// busy 是「暫時無法處理，請稍後再試」的 503 回應，並把技術原因寫進紀錄。Web 對 503 會自動重試。
func (s *Submitter) busy(jobID, reason string, attrs ...slog.Attr) events.APIGatewayV2HTTPResponse {
	return s.reject(slog.LevelWarn, http.StatusServiceUnavailable, serviceBusyMessage, jobID, reason, attrs...)
}

// logRejected 寫入一筆提交入口沒有受理請求的紀錄。
// 只記錄原因分類、狀態碼與底層錯誤的分類，不記錄金鑰、文章網址或任何 secret 內容。
// 提交入口尚未建立 (s 是 nil) 或沒有 logger 時不寫紀錄，避免影響回應。
func (s *Submitter) logRejected(level slog.Level, status int, jobID, reason string, attrs ...slog.Attr) {
	if s == nil || s.logger == nil {
		return
	}
	fields := []slog.Attr{slog.String("event", logEventSubmitRejected)}
	if jobID != "" {
		fields = append(fields, slog.String("job_id", jobID))
	}
	fields = append(fields, slog.Int("http_status", status), slog.String("reason", reason))
	fields = append(fields, attrs...)
	s.logger.LogAttrs(context.Background(), level, "提交入口沒有受理這次請求", fields...)
}

// httpStatusError 是帶有 HTTP 狀態碼的錯誤，AWS SDK 的 HTTP 回應錯誤符合這個介面。
type httpStatusError interface {
	// HTTPStatusCode 回傳這個錯誤所屬的 HTTP 回應狀態碼，用來判斷是不是確定拒絕，也用來寫進紀錄。
	HTTPStatusCode() int
}

// errorDetailAttrs 取出底層錯誤的分類，用來寫進紀錄：Go 的錯誤型別、AWS 的錯誤代碼與 HTTP 狀態碼 (有才寫)。
// 刻意不使用錯誤文字，因為 SDK 的錯誤文字可能含請求位址或回應內容。
func errorDetailAttrs(err error) []slog.Attr {
	if err == nil {
		return nil
	}
	attrs := []slog.Attr{slog.String("error_type", fmt.Sprintf("%T", err))}
	var apiError smithy.APIError
	if errors.As(err, &apiError) {
		attrs = append(attrs, slog.String("error_code", apiError.ErrorCode()))
	}
	var statusError httpStatusError
	if errors.As(err, &statusError) {
		attrs = append(attrs, slog.Int("error_http_status", statusError.HTTPStatusCode()))
	}
	return attrs
}

// requestPathWithoutStage 只移除與 API Gateway stage 完全相符的路徑節點前綴。
func requestPathWithoutStage(request events.APIGatewayV2HTTPRequest) string {
	path := request.RawPath
	stage := request.RequestContext.Stage
	stagePrefix := "/" + stage
	if stage != "" && strings.HasPrefix(path, stagePrefix+"/") {
		return strings.TrimPrefix(path, stagePrefix)
	}
	return path
}

// parseSubmissionRequest 驗證並解析提交請求：本文大小有上限 (含 base64 編碼的情況)，只允許已知欄位且不得有多餘資料，
// 文章網址必須能正規化，Idempotency-Key 標頭必須剛好一個且是有效的 UUID。
// 成功時回傳正規化後的文章網址與小寫的 UUID。
// 只有文章網址驗證失敗 (含缺少 blog_url) 會回傳 *articleURLError，其他都是請求格式問題，呼叫端靠這個區分要回哪一種說明。
func parseSubmissionRequest(request events.APIGatewayV2HTTPRequest) (submissionInput, error) {
	var bodyReader io.Reader
	// API Gateway 可能把本文以 base64 傳入：編碼後與解碼後的大小都要檢查，兩者都不可超過上限。
	if request.IsBase64Encoded {
		if len(request.Body) == 0 || len(request.Body) > base64.StdEncoding.EncodedLen(maxRequestBodyBytes) {
			return submissionInput{}, errors.New("請求本文超過允許大小")
		}
		decoded, err := base64.StdEncoding.DecodeString(request.Body)
		if err != nil {
			return submissionInput{}, errors.New("請求本文編碼格式錯誤")
		}
		if len(decoded) == 0 || len(decoded) > maxRequestBodyBytes {
			return submissionInput{}, errors.New("請求本文大小錯誤")
		}
		bodyReader = bytes.NewReader(decoded)
	} else {
		if len(request.Body) == 0 || len(request.Body) > maxRequestBodyBytes {
			return submissionInput{}, errors.New("請求本文大小錯誤")
		}
		bodyReader = strings.NewReader(request.Body)
	}
	decoder := json.NewDecoder(bodyReader)
	decoder.DisallowUnknownFields()
	var input submissionRequest
	if err := decoder.Decode(&input); err != nil {
		return submissionInput{}, errors.New("請求本文格式錯誤")
	}
	// 本文只能有一個 JSON 物件，後面不可再接其他資料。
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return submissionInput{}, errors.New("請求本文含有多餘資料")
	}

	blogURL, err := NormalizeBlogURL(input.BlogURL)
	if err != nil {
		return submissionInput{}, &articleURLError{cause: err}
	}
	key, ok := uniqueHeaderValue(request.Headers, "Idempotency-Key")
	if !ok {
		return submissionInput{}, errors.New("Idempotency-Key 格式錯誤")
	}
	jobID, err := normalizeUUID(key)
	if err != nil {
		return submissionInput{}, err
	}
	return submissionInput{BlogURL: blogURL, IdempotencyKey: jobID}, nil
}

// articleURLError 代表請求裡的文章網址本身不合格：缺少 blog_url、不是 HTTPS、不支援的主機、不是單篇文章等，
// 也就是 NormalizeBlogURL 驗證失敗。使用者換一個網址就能解決，所以和請求格式問題分開處理。
type articleURLError struct {
	// cause 是 NormalizeBlogURL 回報的具體原因，只描述哪一項不合格，不含使用者送來的網址內容。
	cause error
}

// Error 回傳具體原因的文字，讓紀錄 detail 欄位的內容與沒有包裝時相同。
func (e *articleURLError) Error() string {
	return e.cause.Error()
}

// Unwrap 回傳具體原因，讓 errors.Is 與 errors.As 可以繼續比對底層錯誤。
func (e *articleURLError) Unwrap() error {
	return e.cause
}

// submissionRejectionMessage 依 parseSubmissionRequest 回傳的錯誤，決定要回給使用者的 400 說明：
// 只有文章網址本身不合格時，才請使用者貼上單篇文章的網址 (invalidArticleURLMessage)；
// 其他都是請求格式問題 (Idempotency-Key 缺少或無效、本文過大、JSON 格式錯誤、未知欄位、多餘資料、編碼無法解開)，
// 使用者換網址也沒有用，所以請使用者重新整理頁面後再試 (requestFormatMessage)。
func submissionRejectionMessage(err error) string {
	var urlError *articleURLError
	if errors.As(err, &urlError) {
		return invalidArticleURLMessage
	}
	return requestFormatMessage
}

// submissionInput 是通過驗證的提交內容。
type submissionInput struct {
	// BlogURL 是正規化後的文章網址，格式是 https://blog.naver.com/{blogId}/{logNo}。
	BlogURL string
	// IdempotencyKey 是小寫 UUID 的 Idempotency-Key，同時也是任務的 job_id。
	IdempotencyKey string
}

// uniqueHeaderValue 取出指定標頭的值 (名稱不分大小寫)。標頭重複出現或值是空白時視為無效，
// 避免同一個請求帶著兩把不同的 key。
func uniqueHeaderValue(headers map[string]string, headerName string) (string, bool) {
	var value string
	count := 0
	for name, candidate := range headers {
		if strings.EqualFold(name, headerName) {
			count++
			value = strings.TrimSpace(candidate)
		}
	}
	return value, count == 1 && value != ""
}

// serviceBusyResponse 是「暫時無法處理，請稍後再試」的 503 回應，不寫紀錄 (呼叫端已另外記錄原因)。
// 派送結果不明時用它回應：任務維持處理中，不寫入任何狀態。
// 503 是 Web 會自動重試的狀態；同一把 Idempotency-Key 再次送達時，會重新派送同一個任務。
func serviceBusyResponse() events.APIGatewayV2HTTPResponse {
	return errorResponse(http.StatusServiceUnavailable, serviceBusyMessage)
}

// failedJobResponse 回報已失敗的任務：HTTP 500 加上已保存的錯誤說明。
// 用 500 是因為 Web 會自動重試 502、503、504，但不會重試 500，並會直接顯示 500 回應中的 error。
func failedJobResponse(job Job) events.APIGatewayV2HTTPResponse {
	return errorResponse(http.StatusInternalServerError, failedJobMessage(job))
}

// failedJobMessage 取任務結果中第一則可顯示的錯誤說明；沒有時使用通用說明。
func failedJobMessage(job Job) string {
	if job.Result != nil {
		for _, message := range job.Result.Errors {
			if strings.TrimSpace(message) != "" {
				return message
			}
		}
	}
	return failedJobFallbackMessage
}

// acceptedResponse 回 202 與任務 ID，狀態固定是 processing。
func acceptedResponse(jobID string) events.APIGatewayV2HTTPResponse {
	return jsonResponse(http.StatusAccepted, apiResponse{JobID: jobID, Status: jobStatusProcessing})
}

// errorResponse 組出只帶錯誤說明的 JSON 回應。
func errorResponse(status int, message string) events.APIGatewayV2HTTPResponse {
	return jsonResponse(status, apiResponse{Error: message})
}

// jsonResponse 把回應本文編成 UTF-8 的 JSON，並設定 content-type。
func jsonResponse(status int, body apiResponse) events.APIGatewayV2HTTPResponse {
	encoded, _ := json.Marshal(body)
	return events.APIGatewayV2HTTPResponse{
		StatusCode: status,
		Headers: map[string]string{
			"content-type": "application/json; charset=utf-8",
		},
		Body: string(encoded),
	}
}

// invokedFunctionARN 從 Lambda context 取出這次呼叫使用的函式 ARN (含 alias)，背景派送要靠它呼叫同一個版本。
// 取不到時回傳空字串，派送會被判為確定拒絕。
func invokedFunctionARN(ctx context.Context) string {
	lambdaContext, ok := lambdacontext.FromContext(ctx)
	if !ok || lambdaContext == nil {
		return ""
	}
	return lambdaContext.InvokedFunctionArn
}

// normalizeUUID 驗證 UUID (標準寫法、版本 1 到 8、RFC 變體) 並轉成小寫，
// 讓 job_id 的寫法固定，可以直接當 S3 路徑的一部分。
func normalizeUUID(value string) (string, error) {
	value = strings.TrimSpace(value)
	if !canonicalUUIDPattern.MatchString(value) {
		return "", errors.New("UUID 格式錯誤")
	}
	compact := strings.ReplaceAll(value, "-", "")
	decoded, err := hex.DecodeString(compact)
	if err != nil || len(decoded) != 16 {
		return "", errors.New("UUID 格式錯誤")
	}
	version := decoded[6] >> 4
	if version == 0 || version > 8 || decoded[8]>>6 != 2 {
		return "", errors.New("UUID 版本或變體格式錯誤")
	}
	return strings.ToLower(value), nil
}

// NormalizeBlogURL 把各種 Naver 單篇文章網址，正規化成 https://blog.naver.com/{blogId}/{logNo}。
// 只接受 HTTPS、blog.naver.com 或 m.blog.naver.com 主機，不含帳號密碼與連接埠；
// 追蹤參數與片段 (#...) 不參與比對，所以同一篇文章的不同寫法會得到同一個結果。
func NormalizeBlogURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2048 {
		return "", errors.New("文章網址為空或超過允許長度")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("文章網址格式錯誤")
	}
	if !strings.EqualFold(parsed.Scheme, "https") || parsed.Opaque != "" || parsed.Host == "" || parsed.User != nil {
		return "", errors.New("文章網址必須使用 HTTPS")
	}
	if parsed.Port() != "" || strings.Contains(parsed.Host, "%") {
		return "", errors.New("文章網址不得指定連接埠或編碼主機名稱")
	}
	host := strings.ToLower(parsed.Hostname())
	if strings.HasSuffix(host, ".") || (host != "blog.naver.com" && host != "m.blog.naver.com") {
		return "", errors.New("文章網址主機不受支援")
	}
	escapedPath := strings.ToLower(parsed.EscapedPath())
	if strings.Contains(escapedPath, "%2f") || strings.Contains(escapedPath, "%5c") || strings.Contains(parsed.Path, "\\") {
		return "", errors.New("文章網址路徑格式錯誤")
	}

	// 支援四種單篇文章網址，都會經過下方同一套 blogId 與 logNo 字元驗證：
	//   - /{blogId}/{logNo}
	//   - /PostView.naver?blogId=…&logNo=…
	//   - /PostView.nhn?blogId=…&logNo=…
	//   - /{blogId}?logNo=…（其他查詢參數如 Redirect=Log 一律忽略）
	var (
		// blogID 是從網址取出的部落格 ID。
		blogID string
		// postID 是從網址取出的文章編號（網址參數名稱為 logNo）。
		postID string
	)
	if parsed.Path == "/PostView.naver" || parsed.Path == "/PostView.nhn" {
		values, err := url.ParseQuery(parsed.RawQuery)
		if err != nil || len(values["blogId"]) != 1 || len(values["logNo"]) != 1 {
			return "", errors.New("Naver 文章網址缺少文章識別資料")
		}
		blogID, postID = values.Get("blogId"), values.Get("logNo")
	} else {
		path := parsed.Path
		if strings.HasSuffix(path, "/") {
			path = strings.TrimSuffix(path, "/")
		}
		if strings.Contains(path, "//") || !strings.HasPrefix(path, "/") {
			return "", errors.New("文章網址路徑格式錯誤")
		}
		segments := strings.Split(strings.TrimPrefix(path, "/"), "/")
		switch len(segments) {
		case 2:
			blogID, postID = segments[0], segments[1]
		case 1:
			// 只有一段路徑時，必須用 logNo 查詢參數指出文章；
			// 沒有或重複 logNo 就是部落格首頁，不是單篇文章。
			values, err := url.ParseQuery(parsed.RawQuery)
			if err != nil || len(values["logNo"]) != 1 {
				return "", errors.New("網址必須指向單篇 Naver Blog 文章")
			}
			blogID, postID = segments[0], values.Get("logNo")
		default:
			return "", errors.New("網址必須指向單篇 Naver Blog 文章")
		}
	}
	if !blogIDPattern.MatchString(blogID) || !postIDPattern.MatchString(postID) || strings.Trim(postID, "0") == "" {
		return "", errors.New("Naver 文章識別資料格式錯誤")
	}
	return "https://blog.naver.com/" + url.PathEscape(blogID) + "/" + postID, nil
}
