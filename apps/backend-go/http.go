package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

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

// 文章網址整串檢查 (checkBlogURLSpelling) 與主機比對用的固定文字：必要的開頭，以及唯一接受的兩個主機。
const (
	// httpsURLPrefix 是文章網址必須有的開頭 (含 ://)，比對時只有 ASCII 的 A 到 Z 視為與小寫相同。
	httpsURLPrefix = "https://"
	// desktopBlogHost 是桌面版文章的主機，正規化後的網址一律使用它。
	desktopBlogHost = "blog.naver.com"
	// mobileBlogHost 是手機版文章的主機，只接受這種寫法，不會出現在正規化後的網址。
	mobileBlogHost = "m.blog.naver.com"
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
	// requestFormatMessage 是請求的整體格式無法處理時的說明，狀態碼 400；除了文章網址本身不合格 (錯誤代碼 2021、2022) 以外，
	// 提交入口的其他 400 都用它，具體是哪一種問題由訊息後面的錯誤代碼 (見 submissionRejectionMessage) 與紀錄的 detail 說明。
	// 使用者無法自行修正，只能重新整理後再試，所以不可要求使用者換網址。
	requestFormatMessage = "這次送出的內容無法處理，請重新整理頁面後再試一次。"
	// routeNotFoundMessage 是請求的路徑不是受理的路徑時的說明，狀態碼 404。
	routeNotFoundMessage = "找不到要求的服務，請重新整理頁面後再試一次。"
	// methodNotAllowedMessage 是請求的方法不是受理的方法時的說明，狀態碼 405。
	methodNotAllowedMessage = "這個操作目前不支援，請重新整理頁面後再試一次。"
)

// 提交入口回給呼叫端的回應標頭名稱。HTTP 標頭名稱不分大小寫，這裡和 content-type 一樣用小寫。
const (
	// allowHeaderName 是 405 回應列出可用 HTTP 方法的標頭名稱，只有方法不對的回應才帶它。
	allowHeaderName = "allow"
)

// 每個提交的 400 在回應說明後面接的錯誤代碼寫法，以及請求本文裡唯一允許的成員名稱。
const (
	// errorCodeSuffixFormat 是接在說明文字後面的錯誤代碼寫法 (全形括號與冒號)，%d 是錯誤代碼的十進位數值，
	// 例如「這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2015）」。Python 後端的回應用同一種寫法。
	errorCodeSuffixFormat = "（錯誤代碼：%d）"
	// blogURLMemberName 是請求本文裡唯一允許的成員名稱，一律小寫，大小寫不同的名稱 (例如 BLOG_URL) 一律不接受。
	blogURLMemberName = "blog_url"
)

// 提交請求被拒絕 (400) 時，寫進紀錄 detail 欄位的說明。只描述哪一項不合格，不含使用者送來的網址、鍵或本文內容，可以放心寫進紀錄。
const (
	// submitDetailBodySizeInvalid 是本文是空的或超過大小上限時的說明 (不是 base64 的本文、base64 編碼後是空的，或 base64 解碼之後的本文)。
	submitDetailBodySizeInvalid = "請求本文大小錯誤"
	// submitDetailEncodedBodySizeInvalid 是 base64 編碼後的本文超過允許大小時的說明。
	submitDetailEncodedBodySizeInvalid = "請求本文超過允許大小"
	// submitDetailBodyEncodingInvalid 是 base64 的本文無法解開時的說明。
	submitDetailBodyEncodingInvalid = "請求本文編碼格式錯誤"
	// submitDetailBodyFormatInvalid 是本文不是合法的 JSON，或最外層有 blog_url 以外的成員時的說明。
	submitDetailBodyFormatInvalid = "請求本文格式錯誤"
	// submitDetailBodyTrailingData 是第一個 JSON 值後面還有多餘資料時的說明。
	submitDetailBodyTrailingData = "請求本文含有多餘資料"
	// submitDetailTextNotEncodable 是本文裡有無法以 UTF-8 表示的文字 (例如落單的代理字元跳脫) 時的說明。
	submitDetailTextNotEncodable = "請求本文含有無法以 UTF-8 表示的文字"
	// submitDetailBodyNotObject 是本文最外層不是 JSON 物件時的說明。
	submitDetailBodyNotObject = "請求本文最外層不是 JSON 物件"
	// submitDetailMemberNameRepeated 是任何一層物件有重複的成員名稱時的說明。
	submitDetailMemberNameRepeated = "請求本文有重複的成員名稱"
	// submitDetailMemberNameDiffersInCase 是最外層的成員名稱和 blog_url 只差在大小寫時的說明。
	submitDetailMemberNameDiffersInCase = "請求本文的成員名稱和 blog_url 只差在大小寫"
	// submitDetailBlogURLNotString 是 blog_url 的值既不是字串也不是 null 時的說明。
	submitDetailBlogURLNotString = "請求本文的 blog_url 不是字串"
	// submitDetailBlogURLMissing 是請求本文沒有帶 blog_url，或它的值是 null 時的說明。
	submitDetailBlogURLMissing = "請求本文沒有帶 blog_url，或它的值是 null"
	// submitDetailIdempotencyKeyInvalid 是 Idempotency-Key 標頭不是剛好一個，或只有一個但值是空的 (或只有空白) 時的說明。
	submitDetailIdempotencyKeyInvalid = "Idempotency-Key 格式錯誤"
)

// 提交入口寫進結構化紀錄用的事件名稱。欄位 event 讓 CloudWatch Logs Insights 可以直接篩選紀錄種類。
const (
	// logEventSubmitRejected 是提交入口沒有受理請求 (回 4xx 或 503) 時那一筆紀錄的事件名稱；
	// 欄位 reason 說明是哪一種情況，使用者看到的白話說明背後的技術原因由它查證。
	logEventSubmitRejected = "submit_rejected"
)

// 提交入口沒有受理請求的原因，寫進紀錄的 reason 欄位 (英文 snake_case，方便篩選)。
const (
	// submitReasonUnsupportedEventVersion 代表事件不是 HTTP API v2 的 2.0 格式。
	submitReasonUnsupportedEventVersion = "unsupported_event_version"
	// submitReasonUnreadableEvent 代表事件的欄位型別不對，讀不成 HTTP API v2 的請求；經 API Gateway 不會發生，只有直接呼叫函式才會。
	submitReasonUnreadableEvent = "unreadable_event"
	// submitReasonRouteNotFound 代表請求路徑不是 agentPhotoPath。
	submitReasonRouteNotFound = "route_not_found"
	// submitReasonMethodNotAllowed 代表請求方法不是 POST。
	submitReasonMethodNotAllowed = "method_not_allowed"
	// submitReasonDependencyMissing 代表提交入口缺少任務服務客戶端或派送器，尚未設定完成。
	submitReasonDependencyMissing = "dependency_missing"
	// submitReasonParserNotReady 代表 AI 解析器尚未就緒 (沒有提供檢查、設定有誤或讀取 secret 暫時失敗)。
	submitReasonParserNotReady = "parser_not_ready"
	// submitReasonInvalidRequest 代表請求本文、文章網址或 Idempotency-Key 沒有通過驗證；細節寫在 detail 欄位，
	// 錯誤代碼與它的說明寫在 error_code 與 error_meaning 欄位。
	submitReasonInvalidRequest = "invalid_request"
	// submitReasonUncodedRejection 代表 parseSubmissionRequest 回了沒有 (或不認得) 錯誤代碼的錯誤，這是程式錯誤，不應該發生；
	// 提交入口不猜測代碼，改回可重試的 503，讓問題在紀錄裡浮現而不是被當成請求有問題。
	submitReasonUncodedRejection = "uncoded_rejection"
	// submitReasonKeyBoundToOtherJob 代表同一把 Idempotency-Key 已綁定其他任務 (任務服務回 conflict，不符的欄位是 parser)。
	submitReasonKeyBoundToOtherJob = "key_bound_to_other_job"
	// submitReasonKeyUsedForOtherArticle 代表同一把 Idempotency-Key 已用於另一篇文章 (任務服務回 conflict，不符的欄位是 blog_url)。
	submitReasonKeyUsedForOtherArticle = "key_used_for_other_article"
	// submitReasonKeyConflictUnknownField 代表同一把 Idempotency-Key 和已保存的任務不符，但不符的欄位是 Go 還不認得的值
	// (任務服務比 Go 先上線新的 field)；回 409，不回可重試的 503。
	submitReasonKeyConflictUnknownField = "key_conflict_unknown_field"
	// submitReasonJobServiceRuleError 代表任務服務回了提交入口無法處理的規則錯誤 (conflict 以外的代號，例如 unavailable、
	// not_found、bad_request)；欄位 job_service_operation 是呼叫的操作，job_service_outcome 是錯誤代號。
	submitReasonJobServiceRuleError = "job_service_rule_error"
	// submitReasonJobServiceCallFailed 代表呼叫任務服務本身失敗 (被節流、函式錯誤、逾時、連線錯誤或回應形狀不對)；
	// 欄位 job_service_operation 是呼叫的操作，job_service_outcome 是失敗的分類。
	submitReasonJobServiceCallFailed = "job_service_call_failed"
	// submitReasonJobServiceUnexpectedNext 代表任務服務回的 next 不是這個操作該有的值 (例如確認派送回了要求再派送)，
	// 提交入口不猜測，回可重試的 503；欄位 job_service_operation 是呼叫的操作。
	submitReasonJobServiceUnexpectedNext = "job_service_unexpected_next"
)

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
//   - 400：文章網址不合格 (請使用者換網址)，或事件版本、請求格式、Idempotency-Key 無效 (請使用者重新整理後再試)；
//     每個 400 的 error 都是白話說明加上「（錯誤代碼：N）」，紀錄多帶 error_code 與 error_meaning，代碼定義見 SubmissionRequestErrorCode。
//   - 404、405：API 路徑或 HTTP 方法不對 (不帶錯誤代碼)；405 另外帶 allow 標頭，值是 POST，告訴呼叫端可以用的方法。
//   - 409：同一把 Idempotency-Key 已綁定其他文章或其他任務，或任務服務回報的不符欄位是 Go 還不認得的值。
//   - 503：解析器尚未就緒、暫時無法呼叫任務服務、整體時間用完、派送結果不明，或重送時派送被確定拒絕；可用同一把 Idempotency-Key 重試。
//   - 500：任務已確定失敗 (例如第一次提交的派送被確定拒絕)，回傳已保存的錯誤說明。
//
// 所有回應的 error 都是一般使用者看得懂、能照做的白話說明，不提內部用語；
// 沒有受理的技術原因 (哪一種情況、底層錯誤的分類) 另外寫進結構化紀錄。
func (s *Submitter) Handle(ctx context.Context, request events.APIGatewayV2HTTPRequest) events.APIGatewayV2HTTPResponse {
	if request.Version != "2.0" {
		return s.rejectInvalidRequest(slog.LevelWarn, submitReasonUnsupportedEventVersion, SubmissionRequestErrorCodeEventVersionUnsupported)
	}
	if !matchesAgentPhotoPath(request) {
		return s.reject(slog.LevelInfo, http.StatusNotFound, routeNotFoundMessage, "", submitReasonRouteNotFound)
	}
	if request.RequestContext.HTTP.Method != http.MethodPost {
		// 405 要告訴呼叫端可以用的方法，所以在 reject 的回應上加 allow 標頭；只有這裡帶它，其他回應不變。
		// jsonResponse 一定會建立 Headers 這個 map，所以可以直接寫入。
		response := s.reject(slog.LevelInfo, http.StatusMethodNotAllowed, methodNotAllowedMessage, "", submitReasonMethodNotAllowed)
		response.Headers[allowHeaderName] = http.MethodPost
		return response
	}
	if s == nil || s.jobService == nil || s.dispatcher == nil {
		return s.busy("", submitReasonDependencyMissing)
	}
	if s.parser == nil || !s.parser.ParserReady() {
		return s.busy("", submitReasonParserNotReady)
	}

	input, err := parseSubmissionRequest(request)
	if err != nil {
		code, coded := submissionRequestErrorCodeOf(err)
		if !coded {
			// parseSubmissionRequest 的每個錯誤都帶著代碼，走到這裡代表程式有誤；不猜測代碼，改回可重試的 503，並以 error 等級寫進紀錄。
			return s.reject(slog.LevelError, http.StatusServiceUnavailable, serviceBusyMessage, "", submitReasonUncodedRejection, errorDetailAttrs(err)...)
		}
		// 驗證錯誤的文字只描述哪一項不合格，不含使用者送來的網址或鍵的內容，可以放心寫進紀錄。
		// 紀錄的 reason 與 detail 維持原樣，另外帶錯誤代碼與它的說明；回給使用者的說明依代碼區分，見 submissionRejectionMessage。
		return s.rejectInvalidRequest(slog.LevelInfo, submitReasonInvalidRequest, code, slog.String("detail", err.Error()))
	}
	return s.submit(ctx, input, invokedFunctionARN(ctx))
}

// rejectUnreadableEvent 是事件讀不成 HTTP API v2 請求時的 400 回應，由 main.go 的 Lambda 入口呼叫：
// 和其他 400 一樣帶錯誤代碼，並寫一筆 submit_rejected 紀錄；紀錄不含事件內容，也不含解析錯誤的文字。
func (s *Submitter) rejectUnreadableEvent() events.APIGatewayV2HTTPResponse {
	return s.rejectInvalidRequest(slog.LevelWarn, submitReasonUnreadableEvent, SubmissionRequestErrorCodeEventUnreadable)
}

// reject 記錄沒有受理的技術原因，再回傳只帶白話說明的錯誤回應。
// jobID 是已知的任務 ID，還不知道時傳空字串，紀錄就不會有 job_id 欄位。
func (s *Submitter) reject(level slog.Level, status int, message, jobID, reason string, attrs ...slog.Attr) events.APIGatewayV2HTTPResponse {
	s.logRejected(level, status, jobID, reason, attrs...)
	return errorResponse(status, message)
}

// rejectInvalidRequest 是提交入口的 400 回應：回應的說明是依代碼組出的白話說明加上錯誤代碼 (見 submissionRejectionMessage)，
// 紀錄多帶 error_code (JSON 整數) 與 error_meaning (代碼的說明)，其餘欄位和 reject 相同。
// level 是紀錄的等級，reason 是沒有受理的原因分類，code 必須是已定義的錯誤代碼，attrs 是額外的紀錄欄位 (例如 detail)。
func (s *Submitter) rejectInvalidRequest(level slog.Level, reason string, code SubmissionRequestErrorCode, attrs ...slog.Attr) events.APIGatewayV2HTTPResponse {
	fields := make([]slog.Attr, 0, len(attrs)+2)
	fields = append(fields, slog.Int("error_code", int(code)), slog.String("error_meaning", SubmissionRequestErrorMeaning(code)))
	fields = append(fields, attrs...)
	return s.reject(level, http.StatusBadRequest, submissionRejectionMessage(code), "", reason, fields...)
}

// busy 是「暫時無法處理，請稍後再試」的 503 回應，並把技術原因寫進紀錄。Web 對 503 會自動重試。
func (s *Submitter) busy(jobID, reason string, attrs ...slog.Attr) events.APIGatewayV2HTTPResponse {
	return s.reject(slog.LevelWarn, http.StatusServiceUnavailable, serviceBusyMessage, jobID, reason, attrs...)
}

// logRejected 寫入一筆提交入口沒有受理請求的紀錄。
// 只記錄原因分類、狀態碼、錯誤代碼 (400 才有) 與底層錯誤的分類，不記錄金鑰、文章網址、請求本文或任何 secret 內容。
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

// matchesAgentPhotoPath 判斷這個請求的路徑是不是 AI 提交的路徑 agentPhotoPath。
// 先拿原始路徑直接和 agentPhotoPath 比對，完全相同就受理，不先移除任何 stage 前綴；
// 不相同時才移除與 stage 名稱相符的前綴再比對一次。
// 這樣 stage 取名為 api 時，/api/photos/agent 不會被誤當成 stage 前綴而裁成 /photos/agent，
// 同時 /api/api/photos/agent 仍受理，/photos/agent 仍回 404。
func matchesAgentPhotoPath(request events.APIGatewayV2HTTPRequest) bool {
	if request.RawPath == agentPhotoPath {
		return true
	}
	return requestPathWithoutStage(request) == agentPhotoPath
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

// parseSubmissionRequest 驗證並解析提交請求，成功時回傳正規化後的文章網址與小寫的 UUID。檢查的順序固定，遇到第一個不合格的項目就回傳它的錯誤：
//  1. 本文大小有上限 (含 base64 編碼的情況)，見 readSubmissionBody。
//  2. 本文的第一個 JSON 值、後面不可有多餘資料、不可有落單的代理字元跳脫，見 readFirstJSONValue。
//  3. 逐一讀取整個值的成員，只接受一個小寫的 blog_url，見 inspectSubmissionBody 與 submissionBodyFindings.firstProblem。
//  4. 文章網址必須能正規化 (NormalizeBlogURL)。
//  5. Idempotency-Key 標頭必須剛好一個且是有效的 UUID，見 uniqueHeaderValue 與 normalizeUUID。
//
// 回傳的錯誤一律帶著錯誤代碼 (見 submissionRequestErrorWithCode)：文章網址本身不合格 (含缺少 blog_url) 是 *articleURLError，
// 其他都是 *submissionRequestFormatError；呼叫端用 submissionRequestErrorCodeOf 取出代碼，靠它區分要回哪一種說明。
func parseSubmissionRequest(request events.APIGatewayV2HTTPRequest) (submissionInput, error) {
	bodyReader, err := readSubmissionBody(request)
	if err != nil {
		return submissionInput{}, err
	}
	firstValue, err := readFirstJSONValue(bodyReader)
	if err != nil {
		return submissionInput{}, err
	}
	findings, err := inspectSubmissionBody(firstValue)
	if err != nil {
		return submissionInput{}, err
	}
	if err := findings.firstProblem(); err != nil {
		return submissionInput{}, err
	}

	// 走到這裡，本文已確認只有一個小寫的 blog_url，它的值直接交給 NormalizeBlogURL。
	blogURL, err := NormalizeBlogURL(findings.blogURL)
	if err != nil {
		return submissionInput{}, &articleURLError{code: SubmissionRequestErrorCodeBlogURLInvalid, cause: err}
	}
	key, err := uniqueHeaderValue(request.Headers, "Idempotency-Key")
	if err != nil {
		return submissionInput{}, err
	}
	jobID, err := normalizeUUID(key)
	if err != nil {
		return submissionInput{}, newSubmissionRequestFormatError(SubmissionRequestErrorCodeIdempotencyKeyNotUUID, err.Error())
	}
	return submissionInput{BlogURL: blogURL, IdempotencyKey: jobID}, nil
}

// readSubmissionBody 檢查請求本文的大小，並回傳可以讀取它的 reader。
// API Gateway 可能把本文以 base64 傳入：編碼後與解碼後的大小都要檢查，兩者都不可超過上限；
// 本文是空的是 2001 (BodyMissing)，超過上限是 2002 (BodyTooLarge)，base64 解不開是 2003 (BodyBase64Unusable)。
func readSubmissionBody(request events.APIGatewayV2HTTPRequest) (io.Reader, error) {
	if !request.IsBase64Encoded {
		if len(request.Body) == 0 {
			return nil, newSubmissionRequestFormatError(SubmissionRequestErrorCodeBodyMissing, submitDetailBodySizeInvalid)
		}
		if len(request.Body) > maxRequestBodyBytes {
			return nil, newSubmissionRequestFormatError(SubmissionRequestErrorCodeBodyTooLarge, submitDetailBodySizeInvalid)
		}
		return strings.NewReader(request.Body), nil
	}
	if len(request.Body) == 0 {
		return nil, newSubmissionRequestFormatError(SubmissionRequestErrorCodeBodyMissing, submitDetailBodySizeInvalid)
	}
	if len(request.Body) > base64.StdEncoding.EncodedLen(maxRequestBodyBytes) {
		return nil, newSubmissionRequestFormatError(SubmissionRequestErrorCodeBodyTooLarge, submitDetailEncodedBodySizeInvalid)
	}
	decoded, err := base64.StdEncoding.DecodeString(request.Body)
	if err != nil {
		return nil, newSubmissionRequestFormatError(SubmissionRequestErrorCodeBodyBase64Unusable, submitDetailBodyEncodingInvalid)
	}
	if len(decoded) == 0 {
		return nil, newSubmissionRequestFormatError(SubmissionRequestErrorCodeBodyMissing, submitDetailBodySizeInvalid)
	}
	if len(decoded) > maxRequestBodyBytes {
		return nil, newSubmissionRequestFormatError(SubmissionRequestErrorCodeBodyTooLarge, submitDetailBodySizeInvalid)
	}
	return bytes.NewReader(decoded), nil
}

// readFirstJSONValue 把本文的第一個 JSON 值完整讀出來，依序確認三件事，每一件各有自己的錯誤代碼：
//  1. 讀取第一個值時發生的任何錯誤 (包括 io.EOF，也就是只有空白的本文，與 io.ErrUnexpectedEOF，也就是被截斷的本文) 都是 2011 (BodyNotJSON)。
//  2. 第一個值後面只能有 JSON 空白 (只有空格、\t、\n、\r，json.Decoder 本來就只略過這四個字元)：再讀一次必須剛好是 io.EOF，否則是 2012 (BodyTrailingData)。
//  3. 值裡任何字串 (成員名稱也算) 的 \u 跳脫不可是落單的代理字元，否則是 2017 (TextNotEncodable)；
//     交給標準庫的 IsValid 判斷，它和 Token 用同一套字串規則，不必另外維護一份掃描程式。
//     AllowDuplicateNames(true) 讓重複的成員名稱不算失敗，重複名稱留給 inspectSubmissionBody 回 2014。
func readFirstJSONValue(bodyReader io.Reader) (json.RawMessage, error) {
	decoder := json.NewDecoder(bodyReader)
	var firstValue json.RawMessage
	if err := decoder.Decode(&firstValue); err != nil {
		return nil, newSubmissionRequestFormatError(SubmissionRequestErrorCodeBodyNotJSON, submitDetailBodyFormatInvalid)
	}
	var trailingValue json.RawMessage
	if err := decoder.Decode(&trailingValue); !errors.Is(err, io.EOF) {
		return nil, newSubmissionRequestFormatError(SubmissionRequestErrorCodeBodyTrailingData, submitDetailBodyTrailingData)
	}
	if !firstValue.IsValid(jsontext.AllowDuplicateNames(true)) {
		return nil, newSubmissionRequestFormatError(SubmissionRequestErrorCodeTextNotEncodable, submitDetailTextNotEncodable)
	}
	return firstValue, nil
}

// submissionContainerFrame 是走訪 JSON 值時，一層還沒結束的容器 (物件或陣列) 的狀態。
type submissionContainerFrame struct {
	// isObject 代表這一層是物件；false 代表陣列。
	isObject bool
	// expectingName 代表這一層物件的下一個 token 是成員名稱 (或這一層結束的 })，而不是值；陣列用不到。
	expectingName bool
	// seenNames 是這一層物件已出現的成員名稱，用來找出重複的名稱；陣列沒有它 (nil)。
	// 每一層各自一份，所以陣列裡不同物件的同名成員不算重複。
	seenNames map[string]struct{}
}

// newSubmissionContainerFrame 建立剛開始的一層容器：物件接下來要讀成員名稱，陣列沒有名稱。
func newSubmissionContainerFrame(isObject bool) *submissionContainerFrame {
	frame := &submissionContainerFrame{isObject: isObject, expectingName: isObject}
	if isObject {
		frame.seenNames = make(map[string]struct{})
	}
	return frame
}

// markValueFinished 在一個值 (純量，或剛結束的整個容器) 讀完之後呼叫：
// 目前最內層如果是物件，它的下一個 token 就是下一個成員名稱 (或這一層結束的 })；是陣列或已經沒有容器時什麼都不用做。
func markValueFinished(frames []*submissionContainerFrame) {
	if len(frames) == 0 {
		return
	}
	if parent := frames[len(frames)-1]; parent.isObject {
		parent.expectingName = true
	}
}

// submissionBodyFindings 是走訪完整個 JSON 值之後記下的各類問題，以及 blog_url 的內容。
// 問題出現在本文的哪個位置不影響結果：全部記完才由 firstProblem 依固定順序挑第一個。
type submissionBodyFindings struct {
	// memberNameRepeated 代表任何一層物件有重複的成員名稱 (2014)。
	memberNameRepeated bool
	// memberNotAllowed 代表最外層有 blog_url 以外的成員 (2015)，名稱和 blog_url 只差在大小寫的也算。
	memberNotAllowed bool
	// memberNotAllowedDetail 是 memberNotAllowed 為 true 時紀錄用的說明，由第一個不允許的成員決定；memberNotAllowed 為 false 時沒有意義。
	memberNotAllowedDetail string
	// blogURLNotString 代表最外層 blog_url 的值既不是字串也不是 null (數字、布林、陣列或物件) (2016)。
	blogURLNotString bool
	// blogURLIsString 代表最外層有 blog_url，而且它的值是字串；沒有 blog_url 或值是 null 時是 false (2021)。
	// 另外用布林記錄，不靠 blogURL 是不是空字串判斷，因為空字串是有帶、但不合格 (2022)。
	blogURLIsString bool
	// blogURL 是最外層 blog_url 的字串值，尚未正規化；只有 blogURLIsString 為 true 時才有意義。
	blogURL string
}

// noteMemberNotAllowed 記下最外層有一個 blog_url 以外的成員；紀錄用的說明只由第一個這樣的成員決定。
// 名稱和 blog_url 只差在大小寫的 (例如 BLOG_URL) 用專屬的說明，其他成員沿用「請求本文格式錯誤」。
func (findings *submissionBodyFindings) noteMemberNotAllowed(memberName string) {
	if findings.memberNotAllowed {
		return
	}
	findings.memberNotAllowed = true
	if strings.EqualFold(memberName, blogURLMemberName) {
		findings.memberNotAllowedDetail = submitDetailMemberNameDiffersInCase
		return
	}
	findings.memberNotAllowedDetail = submitDetailBodyFormatInvalid
}

// firstProblem 依固定的順序挑出第一個記下的問題並回傳它的錯誤，全部都沒有問題時回傳 nil。
// 順序是 2014 (重複的名稱)、2015 (blog_url 以外的成員)、2016 (blog_url 不是字串)、2021 (沒有帶 blog_url 或值是 null)；
// 這個順序和 Python 後端相同，見 photo-jobs 規格。blog_url 字串合不合格 (2022) 由呼叫端交給 NormalizeBlogURL 判斷。
func (findings submissionBodyFindings) firstProblem() error {
	switch {
	case findings.memberNameRepeated:
		return newSubmissionRequestFormatError(SubmissionRequestErrorCodeMemberNameRepeated, submitDetailMemberNameRepeated)
	case findings.memberNotAllowed:
		return newSubmissionRequestFormatError(SubmissionRequestErrorCodeMemberNotAllowed, findings.memberNotAllowedDetail)
	case findings.blogURLNotString:
		return newSubmissionRequestFormatError(SubmissionRequestErrorCodeBlogURLNotString, submitDetailBlogURLNotString)
	case !findings.blogURLIsString:
		return &articleURLError{code: SubmissionRequestErrorCodeBlogURLMissing, cause: errors.New(submitDetailBlogURLMissing)}
	}
	return nil
}

// inspectSubmissionBody 對已確認語法正確的第一個 JSON 值，用新的 json.Decoder 的 Token 從頭走到尾，記下各類問題：
//   - 第一個 token 不是 { 就是 2013 (BodyNotObject)，馬上回傳。
//   - 以 frames 堆疊保存每一層容器的狀態，同一層物件的名稱出現第二次就記下 2014；內層物件也要檢查。
//   - 最外層的成員名稱不是逐字的 blog_url (BLOG_URL、Blog_Url 也不是) 就記下 2015。
//   - 最外層 blog_url 的值是字串就取出，null 視同沒有帶，數字、布林、陣列與物件記下 2016。
//   - 只有讀到對應的 } 才算物件結束；Token 回傳任何錯誤 (包括 io.EOF) 都是 2011，不能當成「讀完了」。
//     第一個值的語法已經由 readFirstJSONValue 確認，所以這條規則只是防止寫錯時，把壞掉的本文當成合格。
//
// 讀第一個 token 之前先呼叫 UseNumber：沒有它，Token 會把數字換成浮點數，1e400 這類溢位的數字會回錯誤而被誤判成 2011；
// 開了之後數字以 json.Number 的原文回傳，數字大小不影響結果。
func inspectSubmissionBody(firstValue json.RawMessage) (submissionBodyFindings, error) {
	var findings submissionBodyFindings
	notJSON := func() error {
		return newSubmissionRequestFormatError(SubmissionRequestErrorCodeBodyNotJSON, submitDetailBodyFormatInvalid)
	}

	tokenReader := json.NewDecoder(bytes.NewReader(firstValue))
	tokenReader.UseNumber()
	firstToken, err := tokenReader.Token()
	if err != nil {
		return findings, notJSON()
	}
	if opening, isDelimiter := firstToken.(json.Delim); !isDelimiter || opening != '{' {
		return findings, newSubmissionRequestFormatError(SubmissionRequestErrorCodeBodyNotObject, submitDetailBodyNotObject)
	}

	// frames 是還沒結束的容器，最外層的物件在最底下；全部結束 (讀到最外層對應的 }) 才離開迴圈。
	frames := []*submissionContainerFrame{newSubmissionContainerFrame(true)}
	// topLevelMemberIsBlogURL 代表最外層目前讀到的成員名稱就是 blog_url，接下來的值屬於它。
	topLevelMemberIsBlogURL := false
	for len(frames) > 0 {
		token, err := tokenReader.Token()
		if err != nil {
			return findings, notJSON()
		}
		current := frames[len(frames)-1]

		// 物件裡該讀成員名稱的位置：字串就是名稱。
		if memberName, isString := token.(string); isString && current.isObject && current.expectingName {
			current.expectingName = false
			if _, repeated := current.seenNames[memberName]; repeated {
				findings.memberNameRepeated = true
			}
			current.seenNames[memberName] = struct{}{}
			if len(frames) == 1 {
				topLevelMemberIsBlogURL = memberName == blogURLMemberName
				if !topLevelMemberIsBlogURL {
					findings.noteMemberNotAllowed(memberName)
				}
			}
			continue
		}
		// 物件裡該讀成員名稱的位置，除了名稱就只可能是這一層結束的 }；其他 token 和已確認的語法不一致，不能當成合格。
		if current.isObject && current.expectingName {
			if closing, isDelimiter := token.(json.Delim); !isDelimiter || closing != '}' {
				return findings, notJSON()
			}
		}

		// 走到這裡的 token 是一個值，或是容器的開頭與結尾；最外層的 blog_url 的值就是 len(frames) == 1 時讀到的值。
		isBlogURLValue := len(frames) == 1 && topLevelMemberIsBlogURL
		switch value := token.(type) {
		case json.Delim:
			switch value {
			case '{', '[':
				if isBlogURLValue {
					findings.blogURLNotString = true
				}
				frames = append(frames, newSubmissionContainerFrame(value == '{'))
			case '}', ']':
				// } 只能結束物件、] 只能結束陣列，對不上就是語法和預期不一致。
				if current.isObject != (value == '}') {
					return findings, notJSON()
				}
				frames = frames[:len(frames)-1]
				markValueFinished(frames)
			default:
				return findings, notJSON()
			}
		case string:
			if isBlogURLValue {
				findings.blogURLIsString = true
				findings.blogURL = value
			}
			markValueFinished(frames)
		case nil:
			// null：最外層的 blog_url 是 null 視同沒有帶，不記任何問題，之後由 firstProblem 回 2021。
			markValueFinished(frames)
		default:
			// 數字 (UseNumber 之後是 json.Number) 與布林。
			if isBlogURLValue {
				findings.blogURLNotString = true
			}
			markValueFinished(frames)
		}
	}
	return findings, nil
}

// submissionRequestErrorWithCode 是帶著提交請求錯誤代碼的錯誤共同實作的方法，讓呼叫端用 errors.As 取出代碼；
// *submissionRequestFormatError 與 *articleURLError 都實作它。
type submissionRequestErrorWithCode interface {
	error
	// SubmissionRequestErrorCode 回傳這個錯誤對應的錯誤代碼。
	SubmissionRequestErrorCode() SubmissionRequestErrorCode
}

// submissionRequestErrorCodeOf 取出 parseSubmissionRequest 回傳的錯誤所帶的代碼。
// 只有帶著「已定義」的代碼才算取得：零值、沒有定義的數值 (也就是 SubmissionRequestErrorMeaning 查不到的值)，或不是帶代碼的錯誤，
// 第二個回傳值都是 false，不可把這樣的 400 當成合格的代碼回給使用者。
func submissionRequestErrorCodeOf(err error) (SubmissionRequestErrorCode, bool) {
	var coded submissionRequestErrorWithCode
	if !errors.As(err, &coded) {
		return 0, false
	}
	code := coded.SubmissionRequestErrorCode()
	if _, defined := submissionRequestErrorMeanings[code]; !defined {
		return 0, false
	}
	return code, true
}

// submissionRequestFormatError 代表請求本身的格式有問題 (本文、JSON 內容或 Idempotency-Key)，不是文章網址不合格；
// 使用者換網址也沒有用，只能重新整理頁面後再試。
type submissionRequestFormatError struct {
	// code 是這個問題對應的錯誤代碼，必須是 SubmissionRequestErrorCode 定義過的值。
	code SubmissionRequestErrorCode
	// detail 是寫進紀錄的說明，只描述哪一項不合格，不含使用者送來的網址、鍵或本文內容。
	detail string
}

// newSubmissionRequestFormatError 建立請求格式錯誤，code 是錯誤代碼，detail 是寫進紀錄的說明。
func newSubmissionRequestFormatError(code SubmissionRequestErrorCode, detail string) *submissionRequestFormatError {
	return &submissionRequestFormatError{code: code, detail: detail}
}

// Error 回傳紀錄用的說明，讓紀錄 detail 欄位的內容就是這段文字。
func (e *submissionRequestFormatError) Error() string {
	return e.detail
}

// SubmissionRequestErrorCode 回傳這個錯誤對應的錯誤代碼。
func (e *submissionRequestFormatError) SubmissionRequestErrorCode() SubmissionRequestErrorCode {
	return e.code
}

// articleURLError 代表請求裡的文章網址本身不合格：缺少 blog_url (或值是 null，錯誤代碼 2021)，或有帶但 NormalizeBlogURL 驗證失敗
// (不是 HTTPS、不支援的主機、不是單篇文章、空字串等，錯誤代碼 2022)。使用者換一個網址就能解決，所以和請求格式問題分開處理。
type articleURLError struct {
	// code 是這個問題對應的錯誤代碼：2021 (SubmissionRequestErrorCodeBlogURLMissing) 或 2022 (SubmissionRequestErrorCodeBlogURLInvalid)。
	code SubmissionRequestErrorCode
	// cause 是具體原因 (NormalizeBlogURL 回報的原因，或沒有帶 blog_url 的說明)，只描述哪一項不合格，不含使用者送來的網址內容。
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

// SubmissionRequestErrorCode 回傳這個錯誤對應的錯誤代碼。
func (e *articleURLError) SubmissionRequestErrorCode() SubmissionRequestErrorCode {
	return e.code
}

// submissionRejectionMessage 依錯誤代碼，決定要回給使用者的 400 說明：
// 只有文章網址本身不合格 (2021 沒有帶網址、2022 網址不是單篇文章) 時，才請使用者貼上單篇文章的網址 (invalidArticleURLMessage)；
// 其他都是請求格式問題 (事件版本、本文、JSON 內容、Idempotency-Key)，使用者換網址也沒有用，所以請使用者重新整理頁面後再試 (requestFormatMessage)。
// 說明後面一律接「（錯誤代碼：N）」，N 是代碼的十進位數值，Python 後端的回應用同一種寫法。
func submissionRejectionMessage(code SubmissionRequestErrorCode) string {
	message := requestFormatMessage
	if code == SubmissionRequestErrorCodeBlogURLMissing || code == SubmissionRequestErrorCodeBlogURLInvalid {
		message = invalidArticleURLMessage
	}
	return message + fmt.Sprintf(errorCodeSuffixFormat, int(code))
}

// submissionInput 是通過驗證的提交內容。
type submissionInput struct {
	// BlogURL 是正規化後的文章網址，格式是 https://blog.naver.com/{blogId}/{logNo}。
	BlogURL string
	// IdempotencyKey 是小寫 UUID 的 Idempotency-Key，同時也是任務的 job_id。
	IdempotencyKey string
}

// uniqueHeaderValue 取出指定標頭的值 (名稱不分大小寫，去掉前後空白)。標頭不是剛好一個 (沒有或重複出現) 是 2031
// (IdempotencyKeyMissingOrRepeated)，避免同一個請求帶著兩把不同的 key；剛好一個但值是空的或只有空白是 2032 (IdempotencyKeyNotUUID)，
// 和 Python 一樣把空值交給 UUID 檢查的結果。失敗時回傳的錯誤帶著代碼，成功時回傳去掉前後空白的值。
func uniqueHeaderValue(headers map[string]string, headerName string) (string, error) {
	var value string
	count := 0
	for name, candidate := range headers {
		if strings.EqualFold(name, headerName) {
			count++
			value = strings.TrimSpace(candidate)
		}
	}
	if count != 1 {
		return "", newSubmissionRequestFormatError(SubmissionRequestErrorCodeIdempotencyKeyMissingOrRepeated, submitDetailIdempotencyKeyInvalid)
	}
	if value == "" {
		return "", newSubmissionRequestFormatError(SubmissionRequestErrorCodeIdempotencyKeyNotUUID, submitDetailIdempotencyKeyInvalid)
	}
	return value, nil
}

// serviceBusyResponse 是「暫時無法處理，請稍後再試」的 503 回應，不寫紀錄 (呼叫端已另外記錄原因)。
// 派送結果不明，或重送時派送被確定拒絕，都用它回應：任務維持處理中，不寫入任何狀態。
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
// 讓 job_id 的寫法固定，任務服務要求小寫 UUID，Python 也以它組出任務的存放位置。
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
// 網址不合格時一律回傳空字串加錯誤，任何輸入都不會讓它當機。
//
// 判斷規則的依據是 photo-jobs 規格的「Photo jobs accept only single Naver blog article URLs」，
// Web、Go 與 Python 三邊用同一套規則；共用的測試案例放在 contracts/job/blog_urls.json，三邊的測試都逐筆比對。
// Go 先對去掉前後空白後的整串網址做 checkBlogURLSpelling，擋下 url.Parse 不會擋的寫法
// (空的連接埠、反斜線與控制字元、不完整的百分號編碼、查詢裡的分號、解碼後不是合法 UTF-8 等)，
// 通過後才交給 url.Parse，再依序檢查 HTTPS、主機、帳號與連接埠，最後交給 postIdentityFromArticleURL 判斷是哪一篇文章；
// 那些判斷、檢查的先後與輸出的格式都沒有改變。
func NormalizeBlogURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2048 {
		return "", errors.New("文章網址為空或超過允許長度")
	}
	// 先檢查整串網址，含片段 (#...) 在內：片段雖然不解碼，反斜線、控制字元與不完整的百分號仍然不接受。
	if err := checkBlogURLSpelling(raw); err != nil {
		return "", err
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
	if strings.HasSuffix(host, ".") || (host != desktopBlogHost && host != mobileBlogHost) {
		return "", errors.New("文章網址主機不受支援")
	}
	// 主機、HTTPS、帳號與連接埠都確認過了，其餘「這個網址指的是哪一篇文章」的判斷交給 postIdentityFromArticleURL；
	// 再由它回傳的部落格 ID 與文章編號組出正規網址。
	identity, err := postIdentityFromArticleURL(parsed)
	if err != nil {
		return "", err
	}
	return "https://blog.naver.com/" + url.PathEscape(identity.blogID) + "/" + identity.logNo, nil
}

// postIdentityFromArticleURL 從已經解析好的文章網址，取出部落格 ID 與文章編號；網址不是單篇文章或格式不合格時回傳錯誤。
// 提交入口 (NormalizeBlogURL) 與讀文章時比對最終網址是不是同一篇 (articleIdentityFromURL) 共用這一段判斷，
// 兩邊對「哪些寫法算同一篇文章」的規則才不會各改各的。
// 呼叫端必須傳入非 nil 的網址；這個函式只看路徑與查詢，HTTPS、主機、帳號與連接埠由呼叫端自己先檢查
// (NormalizeBlogURL 在呼叫它之前檢查；讀文章時主機另外由 validateFetchURL 把關)。
// 回傳的錯誤文字只描述哪一項不合格，不含網址內容，文字與提交入口回報的原因一致。
func postIdentityFromArticleURL(parsed *url.URL) (postIdentity, error) {
	escapedPath := strings.ToLower(parsed.EscapedPath())
	if strings.Contains(escapedPath, "%2f") || strings.Contains(escapedPath, "%5c") || strings.Contains(parsed.Path, "\\") {
		return postIdentity{}, errors.New("文章網址路徑格式錯誤")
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
			return postIdentity{}, errors.New("Naver 文章網址缺少文章識別資料")
		}
		blogID, postID = values.Get("blogId"), values.Get("logNo")
	} else {
		path := parsed.Path
		if strings.HasSuffix(path, "/") {
			path = strings.TrimSuffix(path, "/")
		}
		if strings.Contains(path, "//") || !strings.HasPrefix(path, "/") {
			return postIdentity{}, errors.New("文章網址路徑格式錯誤")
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
				return postIdentity{}, errors.New("網址必須指向單篇 Naver Blog 文章")
			}
			blogID, postID = segments[0], values.Get("logNo")
		default:
			return postIdentity{}, errors.New("網址必須指向單篇 Naver Blog 文章")
		}
	}
	if !blogIDPattern.MatchString(blogID) || !postIDPattern.MatchString(postID) || strings.Trim(postID, "0") == "" {
		return postIdentity{}, errors.New("Naver 文章識別資料格式錯誤")
	}
	return postIdentity{blogID: blogID, logNo: postID}, nil
}

// checkBlogURLSpelling 對去掉前後空白後的整串文章網址，做 url.Parse 不會擋下的檢查，任何一項不合格就回傳錯誤。
// 整串指的是連片段 (#...) 也看；網址依規則切成主機、路徑、查詢與片段，切法和 photo-jobs 規格一致，不先交給 url.Parse：
//   - 主機是 https:// 之後到第一個 /、? 或 # 之前的文字。
//   - 片段是第一個 # 之後的文字。
//   - 查詢是第一個 # 之前、第一個 ? 之後的文字。
//   - 路徑是主機結束處到查詢或片段之前的文字。
//
// 檢查的項目：開頭必須是 https://；整串不能有反斜線與控制字元 (U+0000 到 U+001F、U+007F，U+0080 到 U+009F 不在其中)；
// 每個百分號後面都要接兩個十六進位數字；主機必須完全等於兩個主機之一，所以帳號、連接埠 (含空的連接埠)、
// 百分號與結尾的點都會被擋下；路徑不能有 %2F 或 %5C (大小寫都算)；查詢不能有分號；
// 路徑與查詢的每一段解碼後都必須是合法的 UTF-8，即使那個參數之後不會被讀取。
// 回傳的錯誤只描述哪一項不合格，不含網址內容。
func checkBlogURLSpelling(raw string) error {
	if len(raw) < len(httpsURLPrefix) || lowercaseASCIILetters(raw[:len(httpsURLPrefix)]) != httpsURLPrefix {
		return errors.New("文章網址必須使用 HTTPS")
	}
	// 逐個位元組檢查：多位元組字元的每個位元組都是 0x80 以上，不會被誤判成控制字元或反斜線。
	for index := 0; index < len(raw); index++ {
		character := raw[index]
		if character < 0x20 || character == 0x7f || character == '\\' {
			return errors.New("文章網址不得含有反斜線或控制字元")
		}
		if character != '%' {
			continue
		}
		// 先確認百分號後面還有兩個位元組，才讀取它們，避免網址在百分號處結束時超出範圍。
		if index+2 >= len(raw) || !isHexadecimalDigit(raw[index+1]) || !isHexadecimalDigit(raw[index+2]) {
			return errors.New("文章網址含有不完整的百分號編碼")
		}
	}

	withoutFragment, _, _ := strings.Cut(raw[len(httpsURLPrefix):], "#")
	beforeQuery, query, _ := strings.Cut(withoutFragment, "?")
	host, path := beforeQuery, ""
	if slashIndex := strings.Index(beforeQuery, "/"); slashIndex >= 0 {
		host, path = beforeQuery[:slashIndex], beforeQuery[slashIndex:]
	}

	// 主機必須完全相同，只有 ASCII 的 A 到 Z 視為與小寫相同，其他寫法一律不接受。
	lowercaseHost := lowercaseASCIILetters(host)
	if lowercaseHost != desktopBlogHost && lowercaseHost != mobileBlogHost {
		return errors.New("文章網址主機不受支援")
	}
	// 路徑要照網址原本的寫法檢查：路徑有非 ASCII 字元時，url.Parse 之後的 EscapedPath 會從解碼後的路徑重新編碼，
	// 原本寫的 %2F 已經變成 /，後面的檢查就看不出來。
	lowercasePath := lowercaseASCIILetters(path)
	if strings.Contains(lowercasePath, "%2f") || strings.Contains(lowercasePath, "%5c") {
		return errors.New("文章網址路徑格式錯誤")
	}
	if strings.Contains(query, ";") {
		return errors.New("文章網址的查詢不得含有分號")
	}
	// 路徑只做百分號解碼，加號不變。
	if !decodesToValidUTF8(path, false) {
		return errors.New("文章網址的路徑含有無法解讀的編碼")
	}
	// 查詢以 & 分段，空的段落略過；每一段的名稱與值都要能解碼成合法的 UTF-8，加號先換成空白。
	for _, part := range strings.Split(query, "&") {
		if part == "" {
			continue
		}
		name, value, _ := strings.Cut(part, "=")
		if !decodesToValidUTF8(name, true) || !decodesToValidUTF8(value, true) {
			return errors.New("文章網址的查詢含有無法解讀的編碼")
		}
	}
	return nil
}

// decodesToValidUTF8 檢查一段文字做百分號解碼後，是不是合法的 UTF-8；百分號必須已經通過完整性檢查，解碼失敗也算不合法。
// formEncoded 是 true 時，用查詢參數的解碼方式 (application/x-www-form-urlencoded，加號先換成空白)；
// 是 false 時，用路徑的解碼方式 (加號保持原樣)。
func decodesToValidUTF8(component string, formEncoded bool) bool {
	if formEncoded {
		decoded, err := url.QueryUnescape(component)
		return err == nil && utf8.ValidString(decoded)
	}
	decoded, err := url.PathUnescape(component)
	return err == nil && utf8.ValidString(decoded)
}

// lowercaseASCIILetters 只把 ASCII 的 A 到 Z 換成小寫，其他字元 (包含 U+017F 這類看起來像 s 的字元) 原樣保留。
// 和 strings.ToLower 不同：後者連 Kelvin 符號 (U+212A) 這類非 ASCII 字元也會換成 ASCII 字母，不符合規則
// 「只有 ASCII 的 A 到 Z 視為與小寫相同」。
func lowercaseASCIILetters(text string) string {
	lowercase := []byte(text)
	for index, character := range lowercase {
		if 'A' <= character && character <= 'Z' {
			lowercase[index] = character + ('a' - 'A')
		}
	}
	return string(lowercase)
}

// isHexadecimalDigit 回報這個位元組是不是 ASCII 的十六進位數字 (0 到 9、a 到 f、A 到 F)。
func isHexadecimalDigit(character byte) bool {
	return '0' <= character && character <= '9' || 'a' <= character && character <= 'f' || 'A' <= character && character <= 'F'
}
