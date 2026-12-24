package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-lambda-go/lambdacontext"
)

// logEventResultTooLarge 是解析結果太大、complete 的請求內容超過非同步呼叫的大小上限而改送失敗時那一筆紀錄的事件名稱；
// 使用者看到的說明不含技術細節，大小上限與照片數量寫在這筆紀錄。
const logEventResultTooLarge = "result_too_large"

// logEventParseFailed 是解析失敗、任務即將改存為失敗時那一筆紀錄的事件名稱；
// 紀錄只帶失敗分類代號，不帶底層錯誤文字，因為錯誤文字可能含網址或遠端回應內容。
const logEventParseFailed = "parse_failed"

// 解析失敗的分類代號，寫進 parse_failed 紀錄的 failure_category 欄位，方便在 CloudWatch Logs Insights 依原因篩選，不會顯示給使用者。
// 只有 failureCategoryArticleNotFound 也寫進任務結果。
const (
	// failureCategoryArticleNotFound 代表文章不存在 (已被刪除、網址已變更，或部落格不存在)。
	// 它也寫進任務結果的 failure_category，查詢路由依它回 HTTP 404；值和 Python 的 JobFailureCategory.ARTICLE_NOT_FOUND 相同，要一起改。
	failureCategoryArticleNotFound = "article_not_found"
	// failureCategoryArticleUnreadable 代表讀不到文章，或讀到的頁面不是預期的那一篇文章。
	failureCategoryArticleUnreadable = "article_unreadable"
	// failureCategoryNoBodyPhoto 代表文章有候選圖片，卻判斷不出哪些是正文照片。
	failureCategoryNoBodyPhoto = "no_body_photo"
	// failureCategoryPhotosUnverifiable 代表選中的照片全部無法驗證、下載，或驗證途中被中止。
	failureCategoryPhotosUnverifiable = "photos_unverifiable"
	// failureCategoryModelUnavailable 代表 AI 解析服務暫時無法完成，例如解析器缺少必要依賴，或模型的回應無法使用。
	failureCategoryModelUnavailable = "model_unavailable"
	// failureCategoryArticleURLInvalid 代表認領回來的任務，文章網址不是正規化的結果，只有任務資料被改壞時才會發生；沒有開始解析。
	failureCategoryArticleURLInvalid = "article_url_invalid"
	// failureCategoryExtractionDeadline 代表解析期限已到，任務以逾時失敗收斂。
	failureCategoryExtractionDeadline = "extraction_deadline"
	// failureCategoryOther 代表其餘沒有對應分類的失敗；這類失敗的原因尚未歸類，值得開發者留意。
	failureCategoryOther = "other"
)

// 解析失敗時保存在任務結果 (errors)、會直接顯示給使用者看的固定說明，依失敗分類各一句。
// 一律是固定的白話句子，不帶入底層錯誤文字、網址、金鑰或任何內部用語，並且告訴使用者下一步可以怎麼做。
const (
	// failureMessageArticleNotFound 是文章不存在時的說明；和 Python 的 ARTICLE_NOT_FOUND_MESSAGE 是同一句，要一起改。
	failureMessageArticleNotFound = "找不到這篇文章，可能已被刪除，或網址有誤。"
	// failureMessageArticleUnreadable 是讀不到文章時的說明。
	failureMessageArticleUnreadable = "無法讀取這篇文章，請確認網址是否正確，或稍後再試。"
	// failureMessageNoBodyPhoto 是找不到正文照片時的說明。
	failureMessageNoBodyPhoto = "這篇文章找不到可下載的照片，請確認網址是否正確。"
	// failureMessagePhotosUnverifiable 是照片全部無法驗證時的說明。
	failureMessagePhotosUnverifiable = "文章中的照片暫時無法下載，請稍後再試。"
	// failureMessageModelUnavailable 是 AI 解析服務暫時無法完成時的說明。
	failureMessageModelUnavailable = "AI 解析服務暫時無法完成，請稍後再試。"
	// failureMessageOther 是其餘沒有對應分類的失敗所用的說明。
	failureMessageOther = "AI 解析失敗，請稍後重新提交文章。"
)

// errExtractionDeadline 代表解析期限已到：期限是任務期限扣掉保存結果的預留時間 (或更早的 Lambda 期限)，
// 可能是認領後已經沒有時間開始解析，也可能是解析途中期限到了而被中止。
// worker 看到它就送出 fail 加 timed_out，逾時結果由任務服務寫入，Go 不保留逾時說明的副本；這個錯誤的文字不會顯示給使用者。
var errExtractionDeadline = errors.New("解析期限已到")

// AI 解析器相關的錯誤。
var (
	// ErrParserUnavailable 代表 AI 解析器尚未設定或初始化失敗。
	// 遇到它時，worker 不會解析文章，也不會寫入假的成功結果。
	ErrParserUnavailable = errors.New("AI 解析器尚未設定")
	// ErrLambdaRequestIDMissing 代表背景事件的 context 沒有 Lambda request id：認領任務時一定要帶它，
	// worker 不猜測或自行編一個，直接回傳錯誤，不呼叫任務服務。正式環境的 Lambda 一定有它。
	ErrLambdaRequestIDMissing = errors.New("背景事件缺少 Lambda request id")
)

// PhotoParser 解析一篇文章，結果交給 worker 保存。
type PhotoParser interface {
	// Parse 解析一篇文章 (第二個參數是正規化後的文章網址)，回傳照片結果、診斷資料 (每次模型呼叫的用量與結果分類、
	// 照片挑選來源、模型與規則各自選中的候選編號、照片數量)，以及錯誤。
	// 傳入 context 的期限就是解析必須結束的時間，worker 已經先扣掉保存結果需要的時間；
	// 解析器過了這個時間不能再開始任何模型呼叫，也不必再自行扣除保存結果的預留時間。
	// 解析失敗時回傳錯誤，worker 會把任務保存為 failed；診斷資料不論成功與否都會交給 worker 寫入紀錄，不會寫入任務結果。
	Parse(context.Context, string) (JobResult, ParseDiagnostics, error)
}

// parserLoadFunc 重新建立 AI 解析器。worker 在解析器因暫時性錯誤 (讀取 secret 失敗) 無法使用時，
// 會在冷卻時間過後呼叫它重讀；成功時回傳解析器，失敗時回傳 nil 與帶分類的設定錯誤。
type parserLoadFunc func(context.Context) (PhotoParser, error)

// Clock 提供目前時間。抽成介面，讓測試可以固定或快轉時間，驗證 8 分鐘期限等和時間有關的行為。
type Clock interface {
	// Now 回傳目前時間。正式環境是系統的 UTC 時間，測試可以回傳固定或快轉後的時間。
	Now() time.Time
}

// systemClock 是正式環境使用的時鐘，回傳系統目前的 UTC 時間。
type systemClock struct{}

// Now 回傳系統目前的 UTC 時間。
func (systemClock) Now() time.Time {
	return time.Now().UTC()
}

// Worker 是背景 worker：收到事件後經任務服務認領任務、呼叫解析器、把結果寫回任務服務。
// 每個任務只會被認領一次 (任務服務以認領代號去重)，重複的事件不會重複啟動付費的 AI 解析。
type Worker struct {
	// jobService 是任務服務客戶端，worker 用它認領任務並寫回結果 (complete 與 fail)；nil 代表尚未設定，處理事件時回傳錯誤。
	jobService JobServiceClient
	// parserMu 保護 parser、parserSetupErr 與 nextParserReloadAt。
	// 提交入口與背景事件可能同時檢查解析器是否就緒，重新讀取 secret 時也必須一次只有一個請求在進行，所以讀寫這三個欄位都要先持有它。
	parserMu sync.Mutex
	// parser 是 AI 解析器；nil 代表尚未設定 (或建立失敗)，此時解析器視為尚未就緒。重讀成功後會換成新建立的解析器。
	parser PhotoParser
	// parserSetupErr 保存解析器設定錯誤，用來判斷解析器是否就緒；nil 代表目前沒有設定錯誤。重讀成功後會清除。
	parserSetupErr error
	// loadParser 是解析器因暫時性錯誤無法使用時，用來重新建立解析器的函式；nil 代表不重讀。
	loadParser parserLoadFunc
	// nextParserReloadAt 是下一次允許重新讀取 secret 的時間，為上一次讀取失敗後再加冷卻時間 (secretReadRetryCooldown)；時間以 clock 判斷。
	nextParserReloadAt time.Time
	// clock 提供目前時間，worker 用它算出任務的解析期限 (任務 expires_at 距離現在還有多久)，也用它計算重讀 secret 的冷卻時間。
	clock Clock
	// logger 是輸出結構化紀錄 (模型呼叫、任務合計、設定錯誤分類、解析失敗分類) 的 logger。
	logger *slog.Logger
}

// WorkerOption 調整 Worker 的選用設定。
type WorkerOption func(*Worker)

// WithWorkerLogger 指定紀錄輸出的 logger。測試用它擷取紀錄，不必修改全域 logger。
func WithWorkerLogger(logger *slog.Logger) WorkerOption {
	return func(w *Worker) {
		if logger != nil {
			w.logger = logger
		}
	}
}

// WithParserReloader 指定解析器因暫時性錯誤 (讀取 secret 失敗) 無法使用時，用來重新建立解析器的函式。
// 沒有指定時不會重讀：暫時性錯誤會一直維持到執行環境被回收。
func WithParserReloader(load parserLoadFunc) WorkerOption {
	return func(w *Worker) {
		w.loadParser = load
	}
}

// NewWorker 建立 worker。沒有指定 logger 時，紀錄以 JSON 格式寫到標準輸出。
func NewWorker(jobService JobServiceClient, parser PhotoParser, clock Clock, options ...WorkerOption) *Worker {
	if isNilDependency(jobService) {
		jobService = nil
	}
	if clock == nil {
		clock = systemClock{}
	}
	worker := &Worker{jobService: jobService, parser: parser, clock: clock, logger: newJSONLogger(os.Stdout)}
	for _, apply := range options {
		apply(worker)
	}
	return worker
}

// NewProductionWorker 建立正式環境的 worker。解析器依環境變數 (ANTHROPIC_SECRET_ARN、ANTHROPIC_MODEL、IMAGE_HOSTS) 在初始化時建立一次。
// 設定有誤時不會讓 Lambda 啟動失敗，而是記下錯誤：之後提交入口回 503，已受理的任務依錯誤種類處理 (見 Handle)。
// 初始化時讀取 secret 暫時失敗的話，冷卻時間 (secretReadRetryCooldown) 過後的下一次請求會重新讀取，成功才建立解析器並快取；
// 永久性的設定錯誤不會重讀。
func NewProductionWorker(jobService JobServiceClient, clock Clock) *Worker {
	productionParser, setupErr := NewProductionPhotoParserFromEnv()
	return workerWithProductionParser(jobService, clock, productionParser, setupErr, WithParserReloader(loadProductionParserFromEnv))
}

// workerWithProductionParser 以已建好的解析器 (或建立失敗時的設定錯誤) 組成 worker。
// 解析器是 nil 時刻意不放進介面，避免「介面裡裝著 nil 指標」被誤認為已設定；測試也能藉此直接傳入設定錯誤。
// 設定錯誤是暫時性錯誤時，冷卻時間從現在起算。
func workerWithProductionParser(jobService JobServiceClient, clock Clock, productionParser *NaverPhotoParser, setupErr error, options ...WorkerOption) *Worker {
	var parser PhotoParser
	if productionParser != nil {
		parser = productionParser
	}
	worker := NewWorker(jobService, parser, clock, options...)
	worker.parserSetupErr = setupErr
	worker.scheduleParserReload()
	return worker
}

// ParserReady 回報 AI 解析器是否已完成設定。
// 解析器缺失或曾回報設定錯誤，都視為尚未就緒。
// 因暫時性錯誤 (讀取 secret 失敗) 而尚未就緒時，這次檢查會在冷卻時間過後順便重新讀取，所以提交入口的就緒檢查能讓解析器恢復。
// 提交入口的就緒檢查沒有 context，這裡的讀取只受 secretReadTimeout 限制。
func (w *Worker) ParserReady() bool {
	if w == nil {
		return false
	}
	parser, setupErr := w.currentParser(context.Background())
	return setupErr == nil && !isNilDependency(parser)
}

// currentParser 回傳解析器與設定錯誤在這個時間點的狀態。
// 因暫時性錯誤而無法使用且已過冷卻時間時，會先重新讀取再回傳。
// 呼叫端應該用回傳的這一組值做判斷與解析，不要分開讀取欄位，避免中途被另一個請求換掉。
func (w *Worker) currentParser(ctx context.Context) (PhotoParser, error) {
	w.parserMu.Lock()
	defer w.parserMu.Unlock()
	w.reloadParserIfDue(ctx)
	return w.parser, w.parserSetupErr
}

// reloadParserIfDue 在解析器因暫時性錯誤 (讀取 secret 失敗) 無法使用，且已過冷卻時間時，重新建立解析器：
//   - 成功才保存解析器並清除錯誤，之後不會再重讀。
//   - 失敗時保存新的設定錯誤；仍是暫時性錯誤就重新計算冷卻時間，變成永久性設定錯誤則不會再重讀。
//   - 沒有指定重讀函式、沒有時鐘、不是暫時性錯誤或還在冷卻時間內，都不做任何事。
//   - 重讀函式沒有回傳錯誤、卻也沒有解析器時，視為沒有解析器 (parser_missing)，不再重讀。
//
// 呼叫端必須持有 parserMu：重讀期間其他請求會等待，讀完後直接看到結果，所以同一時間只會有一次讀取。
func (w *Worker) reloadParserIfDue(ctx context.Context) {
	if w.loadParser == nil || w.clock == nil || !isTransientParserSetupError(w.parserSetupErr) {
		return
	}
	if w.clock.Now().Before(w.nextParserReloadAt) {
		return
	}
	loaded, err := w.loadParser(ctx)
	if err == nil && !isNilDependency(loaded) {
		w.parser = loaded
		w.parserSetupErr = nil
		w.nextParserReloadAt = time.Time{}
		return
	}
	w.parserSetupErr = err
	w.scheduleParserReload()
}

// scheduleParserReload 在目前的設定錯誤是暫時性錯誤時，把下一次允許重讀的時間定在現在加冷卻時間；
// 永久性設定錯誤或沒有錯誤時不排程。
// 呼叫端必須持有 parserMu，或是在建立 worker 時 (還沒有其他 goroutine 使用它) 呼叫。
func (w *Worker) scheduleParserReload() {
	if w.clock == nil || !isTransientParserSetupError(w.parserSetupErr) {
		return
	}
	w.nextParserReloadAt = w.clock.Now().Add(secretReadRetryCooldown)
}

// parserUnavailableCategory 回傳解析器無法使用的原因分類，只供紀錄使用；
// 沒有設定錯誤卻沒有解析器時，分類為 parser_missing。
func parserUnavailableCategory(setupErr error) string {
	if setupErr != nil {
		return parserSetupCategory(setupErr)
	}
	return setupCategoryParserMissing
}

// lambdaRequestID 從 Lambda context 取出這次呼叫的 request id；取不到時回傳空字串。
func lambdaRequestID(ctx context.Context) string {
	lambdaContext, ok := lambdacontext.FromContext(ctx)
	if !ok || lambdaContext == nil {
		return ""
	}
	return lambdaContext.AwsRequestID
}

// newClaimToken 產生一個新的隨機認領代號：小寫的 UUID (版本 4)。每次處理背景事件都產生一個新的，
// 所以 Lambda 重送同一個背景事件時代號不同，任務服務會回報已被認領，不會再解析一次。
func newClaimToken() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("產生認領代號失敗：%w", err)
	}
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", raw[0:4], raw[4:6], raw[6:8], raw[8:10], raw[10:16]), nil
}

// Handle 處理一個背景事件，所有任務的讀寫都經任務服務，流程如下：
//   - 驗證事件類型、job_id 與 Lambda request id。
//   - 解析器因暫時性錯誤 (讀取 secret 失敗) 不可用時，先在冷卻時間過後嘗試重讀；仍不可用就記錄分類，
//     回傳錯誤讓 Lambda 重送背景事件，不呼叫任務服務，任務維持處理中。這一步排在認領之前，因為認領之後重送的事件會用新代號，拿不到同一個任務。
//   - 以新的隨機認領代號與 Lambda request id 呼叫任務服務的 claim，只有認領成功的事件才會往下走 (見 claimJob)。
//   - 解析器因永久性設定錯誤不可用時，記錄設定錯誤的分類，送出 fail (說明是 parserUnavailableMessage)，不解析。
//   - 認領回來的文章網址不是 NormalizeBlogURL 的結果 (只有資料被改壞時才會發生) 時，送出 fail，不解析。
//   - 以任務期限扣掉保存結果的預留時間 (parserPublishReserve) 作為解析期限，Lambda 的期限更早時以它為準，見 parseBeforeDeadline。
//   - 解析期限到了就不再開始任何模型呼叫，送出帶 timed_out 的 fail，逾時結果由任務服務寫入。
//   - 解析結束後先寫模型呼叫紀錄，再把結果寫回 (見 publishResult)。
//
// 任務服務被節流、呼叫失敗或回報非預期的錯誤時，回傳錯誤讓 Lambda 重送事件。
func (w *Worker) Handle(ctx context.Context, event WorkerEvent) error {
	if event.WorkerType != workerTypeAgentPhoto {
		return errors.New("背景事件類型不受支援")
	}
	jobID, err := normalizeUUID(event.JobID)
	if err != nil || jobID != event.JobID {
		return errors.New("背景事件任務 ID 格式錯誤")
	}
	if w == nil || w.jobService == nil {
		return errors.New("任務服務客戶端尚未設定")
	}
	if w.clock == nil {
		return errors.New("任務時鐘尚未設定")
	}
	requestID := lambdaRequestID(ctx)
	if requestID == "" {
		return ErrLambdaRequestIDMissing
	}

	// 解析器暫時不能用 (讀取 secret 暫時失敗)：任務沒有問題，不呼叫任務服務，只記錄分類，
	// 並回傳錯誤讓 Lambda 重送背景事件，等 secret 讀取恢復後再處理。
	parser, setupErr := w.currentParser(ctx)
	parserUsable := setupErr == nil && !isNilDependency(parser)
	if !parserUsable && isTransientParserSetupError(setupErr) {
		logParserUnavailable(w.logger, jobID, parserUnavailableCategory(setupErr), true)
		return fmt.Errorf("%w：暫時無法讀取 Anthropic 金鑰，任務維持處理中，等待背景事件重送", ErrParserUnavailable)
	}

	claimToken, err := newClaimToken()
	if err != nil {
		return err
	}
	claimedJob, proceed, err := w.claimJob(ctx, jobID, claimToken, requestID)
	if err != nil || !proceed {
		return err
	}

	if !parserUsable {
		// 設定本身有誤時，這個任務永遠不會有結果，直接寫回失敗，讓使用者盡快看到原因。
		logParserUnavailable(w.logger, jobID, parserUnavailableCategory(setupErr), false)
		return w.sendFailure(ctx, claimedJob, claimToken, FailureWithResult(JobResult{Errors: []string{parserUnavailableMessage}}), ParseDiagnostics{})
	}
	normalizedURL, normalizeErr := NormalizeBlogURL(claimedJob.BlogURL)
	if normalizeErr != nil || normalizedURL != claimedJob.BlogURL {
		// 提交入口只會保存正規化的網址，走到這裡代表任務資料被改壞：不解析，記下分類 (不含網址) 再寫回失敗。
		logParseFailure(w.logger, jobID, failureCategoryArticleURLInvalid)
		return w.sendFailure(ctx, claimedJob, claimToken, FailureWithResult(JobResult{Errors: []string{failedJobFallbackMessage}}), ParseDiagnostics{})
	}

	result, diagnostics, parseErr := w.parseBeforeDeadline(ctx, parser, claimedJob)
	// 模型呼叫的費用在解析結束時就已經發生，所以先寫呼叫紀錄，再嘗試寫回任務結果。
	for _, call := range diagnostics.Calls {
		logModelCall(w.logger, claimedJob.JobID, call)
	}
	return w.publishResult(ctx, claimedJob, claimToken, result, diagnostics, parseErr)
}

// claimJob 以認領代號與 Lambda request id 呼叫任務服務的 claim。回傳認領之後的任務，以及這個事件要不要繼續處理：
//   - 認領成功：回傳任務，繼續處理。
//   - 被節流以外的呼叫失敗 (逾時、連線錯誤、函式錯誤、回應不是 JSON 物件或形狀不對)：結果不明，
//     任務服務可能已經寫入認領才逾時或失敗，所以以同一個認領代號再呼叫一次，同一個代號會得到相同的結果；
//     被節流時這次呼叫沒有執行，直接回傳錯誤，讓 Lambda 重送事件。
//   - already_claimed、not_processing、not_found：任務已被別的事件認領、已經結束或不存在，結束且不回傳錯誤。
//   - expired：任務服務已把任務收斂成逾時失敗，記一筆狀態為 failed 的任務合計紀錄後結束，不回傳錯誤。
//   - 其他代號 (例如 conflict、unavailable)，以及再呼叫一次仍失敗：回傳錯誤，讓 Lambda 重送事件。
func (w *Worker) claimJob(ctx context.Context, jobID, claimToken, requestID string) (Job, bool, error) {
	claimedJob, err := w.jobService.Claim(ctx, jobID, claimToken, requestID)
	if isRepeatableClaimFailure(err) {
		claimedJob, err = w.jobService.Claim(ctx, jobID, claimToken, requestID)
	}
	if err == nil {
		return claimedJob, true, nil
	}
	var ruleError *JobServiceRuleError
	if errors.As(err, &ruleError) {
		switch ruleError.Code {
		case JobServiceErrorCodeAlreadyClaimed, JobServiceErrorCodeNotProcessing, JobServiceErrorCodeNotFound:
			return Job{}, false, nil
		case JobServiceErrorCodeExpired:
			logJobSummary(w.logger, jobID, jobStatusFailed, ParseDiagnostics{})
			return Job{}, false, nil
		}
	}
	return Job{}, false, fmt.Errorf("認領背景任務失敗：%w", err)
}

// isRepeatableClaimFailure 判斷認領的錯誤是不是「呼叫失敗，而且不是被節流」：這種情況不知道任務服務有沒有寫入認領，
// 要以同一個認領代號再呼叫一次。沒有錯誤、任務服務依規則回的錯誤與被節流 (這次呼叫沒有執行) 都不用再呼叫。
func isRepeatableClaimFailure(err error) bool {
	var callFailure *JobServiceCallFailure
	return errors.As(err, &callFailure) && callFailure.Kind != CallFailureKindThrottled
}

// parseBeforeDeadline 在解析期限內呼叫解析器：
//   - 認領後期限已經到了：不呼叫解析器，直接回傳 errExtractionDeadline，所以不會發出任何付費的模型呼叫。
//   - 解析途中期限到了：解析器依 context 中止，不再開始新的模型呼叫；它回傳的錯誤改為 errExtractionDeadline，讓任務以逾時失敗收斂。
//   - 解析途中因其他原因失敗、或在期限前完成：原樣回傳解析器的結果與錯誤。
//
// 解析器已經產生的診斷資料不論結果都會一併回傳，讓已發生的模型呼叫仍會寫進紀錄。
func (w *Worker) parseBeforeDeadline(ctx context.Context, parser PhotoParser, job Job) (JobResult, ParseDiagnostics, error) {
	deadline := w.extractionDeadline(ctx, job)
	if !time.Now().Before(deadline) {
		return JobResult{}, ParseDiagnostics{}, errExtractionDeadline
	}
	parseCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	result, diagnostics, err := parser.Parse(parseCtx, job.BlogURL)
	if err != nil && !time.Now().Before(deadline) {
		err = errExtractionDeadline
	}
	return result, diagnostics, err
}

// extractionDeadline 回傳這個任務的解析必須結束的真實時間點，已經先扣掉保存結果需要的 parserPublishReserve：
//   - 任務期限：任務 expires_at 減去預留時間。任務時間以 worker 的時鐘計算，所以先算出「還剩多久」再換算成真實時間，
//     正式環境與測試用的固定時鐘都能得到正確的剩餘時間。
//   - Lambda 期限：呼叫端 context 有期限時，同樣扣掉預留時間；兩者取較早的。
func (w *Worker) extractionDeadline(ctx context.Context, job Job) time.Time {
	untilJobDeadline := time.Unix(job.ExpiresAt, 0).Add(-parserPublishReserve).Sub(w.clock.Now())
	deadline := time.Now().Add(untilJobDeadline)
	if callerDeadline, ok := ctx.Deadline(); ok {
		reservedDeadline := callerDeadline.Add(-parserPublishReserve)
		if reservedDeadline.Before(deadline) {
			deadline = reservedDeadline
		}
	}
	return deadline
}

// publishResult 把解析結果寫回任務服務，依結果決定送哪一個操作：
//   - 解析期限已到 (parseErr 是 errExtractionDeadline)：寫一筆 parse_failed 紀錄 (分類 extraction_deadline)，
//     送 fail 加 timed_out，逾時結果由任務服務寫入；解析器隨期限一起回傳的結果一律捨棄。
//   - 解析失敗：寫一筆 parse_failed 紀錄，送 fail，結果只含該分類固定說明的新結果 (見 classifyParseFailure)，
//     完全取代解析器回傳的結果：不含底層錯誤文字、照片網址與計數，不論解析器出錯時回傳的是不是空結果。
//     只有文章不存在時，結果另外帶 failure_category，查詢路由依它回 HTTP 404。
//   - 解析成功：送 complete。
//   - complete 的請求內容超過非同步呼叫的大小上限 (maxAsyncRequestBytes，剛好等於上限仍照送) 時，客戶端不會送出它，
//     這裡改送 fail，說明是 resultTooLargeMessage，並寫一筆 result_too_large 紀錄。
//
// 任務合計紀錄在 complete 或 fail 送出成功之後才寫，狀態是送出的狀態；送出失敗時回傳錯誤 (讓 Lambda 重送事件)，不寫合計紀錄。
func (w *Worker) publishResult(ctx context.Context, claimedJob Job, claimToken string, result JobResult, diagnostics ParseDiagnostics, parseErr error) error {
	switch {
	case errors.Is(parseErr, errExtractionDeadline):
		logParseFailure(w.logger, claimedJob.JobID, failureCategoryExtractionDeadline)
		return w.sendFailure(ctx, claimedJob, claimToken, FailureTimedOut(), diagnostics)
	case parseErr != nil:
		category, message := classifyParseFailure(parseErr)
		logParseFailure(w.logger, claimedJob.JobID, category)
		failedResult := JobResult{Errors: []string{message}}
		if category == failureCategoryArticleNotFound {
			failedResult.FailureCategory = category
		}
		return w.sendFailure(ctx, claimedJob, claimToken, FailureWithResult(failedResult), diagnostics)
	}

	result = normalizeJobResult(result)
	err := w.jobService.Complete(ctx, claimedJob.JobID, claimToken, result)
	var callFailure *JobServiceCallFailure
	if errors.As(err, &callFailure) && callFailure.Kind == CallFailureKindRequestTooLarge {
		logResultTooLarge(w.logger, claimedJob.JobID, len(result.ImageURLs))
		return w.sendFailure(ctx, claimedJob, claimToken, FailureWithResult(JobResult{Errors: []string{resultTooLargeMessage}}), diagnostics)
	}
	if err != nil {
		return fmt.Errorf("寫回解析結果失敗：%w", err)
	}
	logJobSummary(w.logger, claimedJob.JobID, jobStatusCompleted, diagnostics)
	return nil
}

// sendFailure 把失敗內容送給任務服務 (fail)；送出成功才寫一筆狀態為 failed 的任務合計紀錄，送出失敗時回傳錯誤、不寫合計紀錄。
func (w *Worker) sendFailure(ctx context.Context, claimedJob Job, claimToken string, failure JobFailure, diagnostics ParseDiagnostics) error {
	if err := w.jobService.Fail(ctx, claimedJob.JobID, claimToken, failure); err != nil {
		return fmt.Errorf("寫回失敗結果失敗：%w", err)
	}
	logJobSummary(w.logger, claimedJob.JobID, jobStatusFailed, diagnostics)
	return nil
}

// classifyParseFailure 依解析錯誤的類型 (以 errors.Is 判斷，錯誤被包裝過也能辨識)，回傳失敗分類代號與要保存給使用者看的固定說明：
//   - 文章不存在 (errArticleNotFound)：告訴使用者文章可能已被刪除，或網址有誤。
//   - 讀不到文章 (errArticleRead)：請使用者確認網址或稍後再試。
//   - 找不到正文照片 (errNoBodyPhotoSelected)：請使用者確認網址。
//   - 照片全部無法驗證 (errNoVerifiedPhotos、errImageVerification、errVerifyTimeout、errUnsafeDestination、errRedirectLimit)：請使用者稍後再試。
//   - 模型或服務暫時無法完成 (errModelUnavailable、errModelResponseUnusable)：請使用者稍後再試。
//   - 其餘錯誤 (含 nil)：只給通用說明。
//
// 解析期限已到 (errExtractionDeadline) 不在這裡處理：逾時說明由任務服務寫入，worker 改送帶 timed_out 的 fail，見 publishResult。
//
// 回傳的說明一律是固定的常數字串，不含 parseErr 的文字，所以任何底層錯誤 (含網址、金鑰或遠端回應內容) 都不會寫進任務結果，預設分支也一樣。
func classifyParseFailure(parseErr error) (category, message string) {
	switch {
	case errors.Is(parseErr, errArticleNotFound):
		return failureCategoryArticleNotFound, failureMessageArticleNotFound
	case errors.Is(parseErr, errArticleRead):
		return failureCategoryArticleUnreadable, failureMessageArticleUnreadable
	case errors.Is(parseErr, errNoBodyPhotoSelected):
		return failureCategoryNoBodyPhoto, failureMessageNoBodyPhoto
	case errors.Is(parseErr, errNoVerifiedPhotos),
		errors.Is(parseErr, errImageVerification),
		errors.Is(parseErr, errVerifyTimeout),
		errors.Is(parseErr, errUnsafeDestination),
		errors.Is(parseErr, errRedirectLimit):
		return failureCategoryPhotosUnverifiable, failureMessagePhotosUnverifiable
	case errors.Is(parseErr, errModelUnavailable),
		errors.Is(parseErr, errModelResponseUnusable):
		return failureCategoryModelUnavailable, failureMessageModelUnavailable
	default:
		return failureCategoryOther, failureMessageOther
	}
}

// logParseFailure 在解析失敗、任務即將改存為失敗時寫入一筆紀錄，帶任務 ID 與失敗分類代號 (failure_category)。
// 只記錄分類代號，不記錄底層錯誤文字，避免網址、金鑰或遠端回應內容出現在紀錄裡。
// 分類為 other (原因尚未歸類) 或 article_url_invalid (任務資料被改壞) 時等級為 error，都需要開發者查；其餘已知原因為 warn。沒有 logger 時不寫紀錄。
func logParseFailure(logger *slog.Logger, jobID, category string) {
	if logger == nil {
		return
	}
	level := slog.LevelWarn
	if category == failureCategoryOther || category == failureCategoryArticleURLInvalid {
		level = slog.LevelError
	}
	logger.LogAttrs(context.Background(), level, "AI 解析未能完成，任務將保存為失敗",
		slog.String("event", logEventParseFailed),
		slog.String("job_id", jobID),
		slog.String("failure_category", category),
	)
}

// logResultTooLarge 在解析結果太大、complete 的請求內容超過非同步呼叫的大小上限時寫入一筆 warn 紀錄，記下照片數量與大小上限。
// 只記錄數字，不記錄照片網址或任何解析內容。沒有 logger 時不寫紀錄。
func logResultTooLarge(logger *slog.Logger, jobID string, imageCount int) {
	if logger == nil {
		return
	}
	logger.LogAttrs(context.Background(), slog.LevelWarn, "AI 解析結果超過非同步呼叫的大小上限，改送失敗",
		slog.String("event", logEventResultTooLarge),
		slog.String("job_id", jobID),
		slog.Int("image_url_count", imageCount),
		slog.Int("max_request_bytes", maxAsyncRequestBytes),
	)
}

// workerEventFromJSON 判斷 Lambda 收到的原始事件是不是背景 worker 事件：有 _worker_type 欄位就是，並回傳解析出的事件；
// 沒有就是 API Gateway 的請求，第二個回傳值為 false。JSON 本身損毀時回傳錯誤。
func workerEventFromJSON(raw []byte) (WorkerEvent, bool, error) {
	var marker struct {
		// WorkerType 是事件裡的 _worker_type 欄位；有值就代表這是背景 worker 事件，沒有值就是 API Gateway 的請求。
		WorkerType string `json:"_worker_type"`
	}
	if err := json.Unmarshal(raw, &marker); err != nil {
		return WorkerEvent{}, false, err
	}
	if strings.TrimSpace(marker.WorkerType) == "" {
		return WorkerEvent{}, false, nil
	}
	var event WorkerEvent
	if err := json.Unmarshal(raw, &event); err != nil {
		return WorkerEvent{}, true, err
	}
	return event, true, nil
}
