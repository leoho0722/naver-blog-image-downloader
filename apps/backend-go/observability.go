package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// 每次模型呼叫的結果分類。
const (
	// modelOutcomeSuccess 代表模型回應了，而且內容通過 Go 的核對（格式正確，編號都存在且不重複）。
	modelOutcomeSuccess = "success"
	// modelOutcomeAPIError 代表 Anthropic API 回了錯誤（有 HTTP 狀態碼），包含重試用完仍失敗的情況。
	modelOutcomeAPIError = "api_error"
	// modelOutcomeTransportError 代表沒有收到 API 回應，例如連線失敗或解析期限到了。
	modelOutcomeTransportError = "transport_error"
	// modelOutcomeUnverifiable 代表模型有回應，但內容無法使用：格式不符、有不認得或重複的候選編號，
	// 或模型選了空陣列而 SmartEditor 圖片規則選得到照片。
	modelOutcomeUnverifiable = "unverifiable"
)

// 紀錄的事件名稱。欄位 event 讓 CloudWatch Logs Insights 可以直接篩選紀錄種類。
const (
	// logEventModelCall 是每次模型呼叫結束時那一筆紀錄的事件名稱。
	logEventModelCall = "model_call"
	// logEventJobSummary 是任務進入終態時那一筆合計紀錄的事件名稱。
	logEventJobSummary = "job_summary"
	// logEventParserUnavailable 是解析器無法使用時那一筆紀錄的事件名稱；
	// 任務之後會改為失敗（設定本身有誤），或維持處理中等待重送（暫時讀不到金鑰）。
	logEventParserUnavailable = "parser_unavailable"
)

// 解析器無法使用時，紀錄訊息依任務的去向分成兩種。
const (
	// parserUnavailableFailedMessage 是設定本身有誤、任務將改為失敗時的紀錄訊息。這筆紀錄在送出 fail 之前寫，送出失敗時仍留得住原因，
	// 所以說「將」；任務真的改為失敗要看之後的 job_summary。
	parserUnavailableFailedMessage = "AI 解析器無法使用，任務將改為失敗"
	// parserUnavailableRedeliverMessage 是暫時讀不到金鑰、任務維持處理中並等待背景事件重送時的紀錄訊息。
	parserUnavailableRedeliverMessage = "AI 解析器暫時無法使用，任務維持處理中並等待背景事件重送"
)

// ModelTokens 是一次或多次模型呼叫消耗的 token 數量。
type ModelTokens struct {
	// Input 是送給模型的一般輸入 token 數量。
	Input int64
	// Output 是模型回覆的輸出 token 數量。
	Output int64
	// CacheCreation 是寫入提示快取（prompt cache）所消耗的輸入 token 數量。
	CacheCreation int64
	// CacheRead 是從提示快取讀出的輸入 token 數量。
	CacheRead int64
}

// add 回傳兩組 token 用量逐欄相加的結果，不修改原本的值。
func (t ModelTokens) add(other ModelTokens) ModelTokens {
	return ModelTokens{
		Input:         t.Input + other.Input,
		Output:        t.Output + other.Output,
		CacheCreation: t.CacheCreation + other.CacheCreation,
		CacheRead:     t.CacheRead + other.CacheRead,
	}
}

// 照片挑選來源：這篇文章最後驗證並發布的照片，是由誰挑選出來的。
const (
	// selectionSourceModel 代表由模型挑選，包含模型與 SmartEditor 圖片規則都認為沒有正文照片的情況。
	selectionSourceModel = "model"
	// selectionSourceHeuristicFallback 代表改用 SmartEditor 圖片規則挑選：
	// 模型呼叫失敗（含 SDK 重試用盡）、回應無法使用，或候選過多而沒有呼叫模型。
	selectionSourceHeuristicFallback = "heuristic_fallback"
)

// ModelCallRecord 是一次模型呼叫的結果分類與用量。
// 只保存數字與分類，不保存任何模型輸出文字、文章內容、照片網址或金鑰。
type ModelCallRecord struct {
	// Number 是這個任務的第幾次模型呼叫，從 1 起算。每篇文章最多只呼叫模型一次，所以目前一定是 1；
	// 保留這個欄位是為了讓紀錄格式維持不變，之後若有多次呼叫也能依序編號。
	Number int
	// HTTPAttempts 是這次模型呼叫實際送出的 HTTP 請求次數，包含 SDK 因暫時性錯誤自動重試的請求；
	// 第一次請求就成功時為 1，沒有經過 SDK 送出任何請求時為 0。
	HTTPAttempts int
	// Outcome 是結果分類，為 modelOutcome* 常數之一。
	Outcome string
	// HTTPStatus 是 API 回應的 HTTP 狀態碼，沒有收到 API 回應時為 0。
	HTTPStatus int
	// APIErrorType 是 API 回傳的錯誤類型（例如 authentication_error），沒有時為空字串。
	APIErrorType string
	// Tokens 是這次呼叫的 token 用量，沒有收到成功回應時全為 0。
	Tokens ModelTokens
}

// ParseDiagnostics 是 Parse 交給 worker 的診斷資料，只進紀錄，不放進寫回任務服務的任務結果。
type ParseDiagnostics struct {
	// Calls 依呼叫順序保存每次模型呼叫的紀錄；每篇文章最多一筆，沒有呼叫模型時是空的。
	Calls []ModelCallRecord
	// SelectionSource 是照片挑選來源，為 selectionSource* 常數之一；
	// 沒有候選照片（含文章讀不到）或沒走到挑選那一步時是空字串。
	SelectionSource string
	// ModelSelectedIDs 是模型挑選的候選編號（不重複，次序依模型的回答）。
	// 模型沒有給出可用的回答時是空的：沒有呼叫模型（候選過多）、呼叫失敗、回應無法使用、
	// 模型選了空陣列而規則選得到照片；沒有候選照片或沒走到挑選那一步時也是空的。
	// 只進任務合計紀錄的張數與差異張數，不輸出編號本身。
	ModelSelectedIDs []int
	// RuleSelectedIDs 是 SmartEditor 圖片規則選中的候選編號（不重複，依文章順序）。
	// 只在挑選有結果時填入，沒有候選照片或沒走到挑選那一步（例如解析期限已到而沒有開始模型呼叫）時是空的。
	// 只進任務合計紀錄的張數與差異張數，不輸出編號本身。
	RuleSelectedIDs []int
	// PhotoCount 是驗證通過的照片數（只計選中的照片）。
	PhotoCount int
	// FailedPhotoCount 是選中的照片中被略過（無法驗證）的照片數。
	FailedPhotoCount int
	// Elapsed 是這次解析從開始到結束花的時間。
	Elapsed time.Duration
}

// TotalTokens 回傳所有模型呼叫的 token 合計。
func (d ParseDiagnostics) TotalTokens() ModelTokens {
	var total ModelTokens
	for _, call := range d.Calls {
		total = total.add(call.Tokens)
	}
	return total
}

// countSelectionDifferences 比對模型與 SmartEditor 圖片規則各自選中的候選編號，
// 回傳「模型有選、規則沒選」的張數 (modelOnly)，以及「規則有選、模型沒選」的張數 (ruleOnly)。
// 兩邊都有選的編號不算差異；兩份清單裡重複出現的編號只算一次；清單是 nil 或空的都視為沒有選任何候選。
// 改用規則挑選時模型清單是空的，所以 ruleOnly 會等於規則選中的張數。
func countSelectionDifferences(modelIDs, ruleIDs []int) (modelOnly, ruleOnly int) {
	modelSet := make(map[int]struct{}, len(modelIDs))
	for _, id := range modelIDs {
		modelSet[id] = struct{}{}
	}
	ruleSet := make(map[int]struct{}, len(ruleIDs))
	for _, id := range ruleIDs {
		ruleSet[id] = struct{}{}
	}
	for id := range modelSet {
		if _, alsoSelectedByRule := ruleSet[id]; !alsoSelectedByRule {
			modelOnly++
		}
	}
	for id := range ruleSet {
		if _, alsoSelectedByModel := modelSet[id]; !alsoSelectedByModel {
			ruleOnly++
		}
	}
	return modelOnly, ruleOnly
}

// recordModelCall 依呼叫回傳的訊息與錯誤，新增一筆模型呼叫紀錄。
// httpAttempts 是這次呼叫實際送出的 HTTP 請求次數，由 httpAttemptCounter 取得。
func (d *ParseDiagnostics) recordModelCall(number, httpAttempts int, message *anthropic.Message, err error) {
	d.Calls = append(d.Calls, newModelCallRecord(number, httpAttempts, message, err))
}

// markLastUnverifiable 把最近一次呼叫改為「回應無法使用」。
// 呼叫本身成功、用量照舊保留，只是內容沒有通過 Go 的核對。
func (d *ParseDiagnostics) markLastUnverifiable() {
	if len(d.Calls) == 0 {
		return
	}
	d.Calls[len(d.Calls)-1].Outcome = modelOutcomeUnverifiable
}

// newModelCallRecord 依 SDK 回傳的結果分類：
// API 回了錯誤（有狀態碼）是 api_error，其他呼叫失敗是 transport_error，成功時帶入 token 用量。
// 只取狀態碼與錯誤類型，不使用錯誤文字，因為 SDK 的錯誤文字含請求網址與回應內容。
// httpAttempts 是這次呼叫實際送出的 HTTP 請求次數（含 SDK 重試），原樣寫進紀錄。
func newModelCallRecord(number, httpAttempts int, message *anthropic.Message, err error) ModelCallRecord {
	record := ModelCallRecord{Number: number, HTTPAttempts: httpAttempts, Outcome: modelOutcomeSuccess}
	if err != nil {
		var apiErr *anthropic.Error
		if errors.As(err, &apiErr) {
			record.Outcome = modelOutcomeAPIError
			record.HTTPStatus = apiErr.StatusCode
			record.APIErrorType = string(apiErr.Type())
		} else {
			record.Outcome = modelOutcomeTransportError
		}
		return record
	}
	if message != nil {
		record.Tokens = ModelTokens{
			Input:         message.Usage.InputTokens,
			Output:        message.Usage.OutputTokens,
			CacheCreation: message.Usage.CacheCreationInputTokens,
			CacheRead:     message.Usage.CacheReadInputTokens,
		}
	}
	return record
}

// httpAttemptCounter 計算一次模型呼叫實際送出了幾次 HTTP 請求，包含 SDK 因暫時性錯誤自動重試的請求。
// 每次模型呼叫各自建立一個，不會跨呼叫累加。
type httpAttemptCounter struct {
	// attempts 是目前為止送出的 HTTP 請求次數。同一次呼叫的重試是依序發生的；
	// 這裡仍用 atomic 讀寫，之後 SDK 的行為改變時也不會發生資料競爭。
	attempts atomic.Int64
}

// newHTTPAttemptCounter 建立一個新的請求次數計數器，並回傳要帶進這次模型呼叫的 SDK 選項。
// 這個選項是 SDK middleware：SDK 每送出一次 HTTP 請求（含每一次重試）都會經過它一次，所以計數就是實際的請求次數。
// 呼叫端不論用哪一種方式呼叫模型，只要每次呼叫都建立一組、把選項一起傳給 SDK，呼叫結束後用 count 讀出次數即可。
func newHTTPAttemptCounter() (*httpAttemptCounter, option.RequestOption) {
	counter := &httpAttemptCounter{}
	return counter, option.WithMiddleware(counter.middleware)
}

// middleware 在每次 HTTP 請求送出前把次數加一，再交給下一層繼續送出；不修改請求，也不修改回應或錯誤。
func (c *httpAttemptCounter) middleware(request *http.Request, next option.MiddlewareNext) (*http.Response, error) {
	c.attempts.Add(1)
	return next(request)
}

// count 回傳目前為止實際送出的 HTTP 請求次數；沒有送出任何請求時為 0。
func (c *httpAttemptCounter) count() int {
	return int(c.attempts.Load())
}

// newJSONLogger 建立輸出 JSON 的 logger，每筆紀錄一行。正式環境寫到標準輸出，CloudWatch 會收集。
func newJSONLogger(output io.Writer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(output, nil))
}

// logModelCall 寫入一次模型呼叫的紀錄。成功為 info，其他結果為 warn。
func logModelCall(logger *slog.Logger, jobID string, call ModelCallRecord) {
	if logger == nil {
		return
	}
	level := slog.LevelInfo
	message := "AI 模型呼叫完成"
	if call.Outcome != modelOutcomeSuccess {
		level = slog.LevelWarn
		message = "AI 模型呼叫未能取得可使用的回應"
	}
	attrs := []slog.Attr{
		slog.String("event", logEventModelCall),
		slog.String("job_id", jobID),
		slog.Int("call_number", call.Number),
		slog.Int("http_attempts", call.HTTPAttempts),
		slog.String("outcome", call.Outcome),
	}
	if call.HTTPStatus > 0 {
		attrs = append(attrs, slog.Int("http_status", call.HTTPStatus))
	}
	if call.APIErrorType != "" {
		attrs = append(attrs, slog.String("api_error_type", call.APIErrorType))
	}
	attrs = append(attrs,
		slog.Int64("input_tokens", call.Tokens.Input),
		slog.Int64("output_tokens", call.Tokens.Output),
		slog.Int64("cache_creation_input_tokens", call.Tokens.CacheCreation),
		slog.Int64("cache_read_input_tokens", call.Tokens.CacheRead),
	)
	logger.LogAttrs(context.Background(), level, message, attrs...)
}

// logJobSummary 在任務進入終態時寫入一筆合計。token 合計以 total_ 開頭，避免和單次呼叫的欄位混淆。
// 挑選結果的欄位用來比較模型與 SmartEditor 圖片規則：
//   - selection_source：照片挑選來源 (model 或 heuristic_fallback)，沒有挑選照片 (例如逾期、設定有誤、文章讀不到) 時不輸出。
//   - model_selected_count、rule_selected_count：模型與規則各自選中的張數，一律輸出，沒有時為 0。
//   - model_only_count、rule_only_count：模型有選而規則沒選、規則有選而模型沒選的張數，一律輸出，沒有時為 0。
//
// 只記錄數字與分類，不記錄候選編號本身、照片網址或模型輸出文字。
func logJobSummary(logger *slog.Logger, jobID, terminalStatus string, diagnostics ParseDiagnostics) {
	if logger == nil {
		return
	}
	total := diagnostics.TotalTokens()
	modelOnly, ruleOnly := countSelectionDifferences(diagnostics.ModelSelectedIDs, diagnostics.RuleSelectedIDs)
	attrs := []slog.Attr{
		slog.String("event", logEventJobSummary),
		slog.String("job_id", jobID),
		slog.String("terminal_status", terminalStatus),
		slog.Int("photo_count", diagnostics.PhotoCount),
		slog.Int("failed_photo_count", diagnostics.FailedPhotoCount),
		slog.Int64("total_input_tokens", total.Input),
		slog.Int64("total_output_tokens", total.Output),
		slog.Int64("total_cache_creation_input_tokens", total.CacheCreation),
		slog.Int64("total_cache_read_input_tokens", total.CacheRead),
		slog.Float64("elapsed_seconds", diagnostics.Elapsed.Seconds()),
	}
	if diagnostics.SelectionSource != "" {
		attrs = append(attrs, slog.String("selection_source", diagnostics.SelectionSource))
	}
	attrs = append(attrs,
		slog.Int("model_selected_count", len(diagnostics.ModelSelectedIDs)),
		slog.Int("rule_selected_count", len(diagnostics.RuleSelectedIDs)),
		slog.Int("model_only_count", modelOnly),
		slog.Int("rule_only_count", ruleOnly),
	)
	logger.LogAttrs(context.Background(), slog.LevelInfo, "AI 解析任務已進入終態", attrs...)
}

// logParserUnavailable 在解析器無法使用時，記錄設定錯誤的分類。
// willRedeliver 為 true 代表暫時性問題：任務維持處理中、等待 Lambda 重送背景事件，紀錄等級為 warn；
// 為 false 代表設定本身有誤、任務將改為失敗，紀錄等級為 error；這時在送出 fail 之前寫，送出失敗時仍查得到原因。
// 只記錄分類，不記錄錯誤文字，避免設定內容出現在紀錄裡。
func logParserUnavailable(logger *slog.Logger, jobID, category string, willRedeliver bool) {
	if logger == nil {
		return
	}
	level := slog.LevelError
	message := parserUnavailableFailedMessage
	if willRedeliver {
		level = slog.LevelWarn
		message = parserUnavailableRedeliverMessage
	}
	logger.LogAttrs(context.Background(), level, message,
		slog.String("event", logEventParserUnavailable),
		slog.String("job_id", jobID),
		slog.String("config_error", category),
	)
}
