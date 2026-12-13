package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"
)

// logEventResultTooLarge 是解析結果太大、無法保存而改存失敗任務時那一筆紀錄的事件名稱；
// 使用者看到的說明不含技術細節，結果大小的上限與照片數量寫在這筆紀錄。
const logEventResultTooLarge = "result_too_large"

// logEventParseFailed 是解析失敗、任務即將改存為失敗時那一筆紀錄的事件名稱；
// 紀錄只帶失敗分類代號，不帶底層錯誤文字，因為錯誤文字可能含網址或遠端回應內容。
const logEventParseFailed = "parse_failed"

// 解析失敗的分類代號，只寫進 parse_failed 紀錄的 failure_category 欄位，方便在 CloudWatch Logs Insights 依原因篩選，不會顯示給使用者。
const (
	// failureCategoryArticleUnreadable 代表讀不到文章，或讀到的頁面不是預期的那一篇文章。
	failureCategoryArticleUnreadable = "article_unreadable"
	// failureCategoryNoBodyPhoto 代表文章有候選圖片，卻判斷不出哪些是正文照片。
	failureCategoryNoBodyPhoto = "no_body_photo"
	// failureCategoryPhotosUnverifiable 代表選中的照片全部無法驗證、下載，或驗證途中被中止。
	failureCategoryPhotosUnverifiable = "photos_unverifiable"
	// failureCategoryModelUnavailable 代表 AI 解析服務暫時無法完成，例如解析器缺少必要依賴，或模型的回應無法使用。
	failureCategoryModelUnavailable = "model_unavailable"
	// failureCategoryExtractionDeadline 代表解析期限已到，任務以逾時失敗收斂。
	failureCategoryExtractionDeadline = "extraction_deadline"
	// failureCategoryOther 代表其餘沒有對應分類的失敗；這類失敗的原因尚未歸類，值得開發者留意。
	failureCategoryOther = "other"
)

// 解析失敗時保存在任務結果 (errors)、會直接顯示給使用者看的固定說明，依失敗分類各一句。
// 一律是固定的白話句子，不帶入底層錯誤文字、網址、金鑰或任何內部用語，並且告訴使用者下一步可以怎麼做。
const (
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
// worker 看到它就以逾時失敗收斂任務，保存的是既有的「AI 解析逾時」說明，這個錯誤的文字不會顯示給使用者。
var errExtractionDeadline = errors.New("解析期限已到")

// AI 解析器相關的錯誤。
var (
	// ErrParserUnavailable 代表 AI 解析器尚未設定或初始化失敗。
	// 遇到它時，worker 不會解析文章，也不會寫入假的成功結果。
	ErrParserUnavailable = errors.New("AI 解析器尚未設定")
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

// Worker 是背景 worker：收到事件後認領任務、呼叫解析器、保存結果。
// 每個任務只會被認領一次 (以 ETag 條件寫入 worker_claimed_at)，重複的事件不會重複啟動付費的 AI 解析。
type Worker struct {
	// store 是任務儲存，worker 用它讀取、認領與保存任務。
	store JobRepository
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
	// clock 提供目前時間，worker 用它判斷任務是否已逾期，並記錄認領與更新時間，也用它計算重讀 secret 的冷卻時間。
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
func NewWorker(store JobRepository, parser PhotoParser, clock Clock, options ...WorkerOption) *Worker {
	if clock == nil {
		clock = systemClock{}
	}
	worker := &Worker{store: store, parser: parser, clock: clock, logger: newJSONLogger(os.Stdout)}
	for _, apply := range options {
		apply(worker)
	}
	return worker
}

// NewProductionWorker 建立正式環境的 worker。解析器依環境變數 (ANTHROPIC_SECRET_ARN、ANTHROPIC_MODEL、IMAGE_HOSTS) 在初始化時建立一次。
// 設定有誤時不會讓 Lambda 啟動失敗，而是記下錯誤：之後提交入口回 503，已受理的任務依錯誤種類處理 (見 Handle)。
// 初始化時讀取 secret 暫時失敗的話，冷卻時間 (secretReadRetryCooldown) 過後的下一次請求會重新讀取，成功才建立解析器並快取；
// 永久性的設定錯誤不會重讀。
func NewProductionWorker(store JobRepository, clock Clock) *Worker {
	productionParser, setupErr := NewProductionPhotoParserFromEnv()
	return workerWithProductionParser(store, clock, productionParser, setupErr, WithParserReloader(loadProductionParserFromEnv))
}

// workerWithProductionParser 以已建好的解析器 (或建立失敗時的設定錯誤) 組成 worker。
// 解析器是 nil 時刻意不放進介面，避免「介面裡裝著 nil 指標」被誤認為已設定；測試也能藉此直接傳入設定錯誤。
// 設定錯誤是暫時性錯誤時，冷卻時間從現在起算。
func workerWithProductionParser(store JobRepository, clock Clock, productionParser *NaverPhotoParser, setupErr error, options ...WorkerOption) *Worker {
	var parser PhotoParser
	if productionParser != nil {
		parser = productionParser
	}
	worker := NewWorker(store, parser, clock, options...)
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

// Handle 處理一個背景事件，流程如下：
//   - 驗證事件類型與 job_id，再回 S3 讀回任務。
//   - 任務已經是終態、或已被認領，就直接結束，所以重複的事件是安全的。
//   - 任務超過期限 (提交後 8 分鐘) 時不啟動解析，直接改為 failed。
//   - 解析器因暫時性錯誤 (讀取 secret 失敗) 不可用時，先在冷卻時間過後嘗試重讀；仍不可用就記錄分類、不改寫任務，
//     回傳錯誤讓 Lambda 重送背景事件 (任務維持 processing)。
//   - 解析器因永久性設定錯誤不可用時，把任務改為 failed 並記錄設定錯誤的分類，讓使用者盡快看到原因。
//   - 以 ETag 條件寫入 worker_claimed_at 認領任務，只有認領成功的事件才會呼叫解析器。
//   - 認領後以任務期限扣掉保存結果的預留時間 (parserPublishReserve) 作為解析期限，Lambda 的期限更早時以它為準，見 parseBeforeDeadline。
//   - 解析期限到了就不再開始任何模型呼叫，任務以逾時失敗收斂。
//   - 解析結束後先寫模型呼叫紀錄，再保存結果。
//
// 條件寫入遇到競爭時，最多重讀並重試 maxConditionalWrites 次；仍無法確定結果時回傳錯誤，讓事件可以被重試。
func (w *Worker) Handle(ctx context.Context, event WorkerEvent) error {
	if event.WorkerType != workerTypeAgentPhoto {
		return errors.New("背景事件類型不受支援")
	}
	jobID, err := normalizeUUID(event.JobID)
	if err != nil || jobID != event.JobID {
		return errors.New("背景事件任務 ID 格式錯誤")
	}
	if w == nil || w.store == nil {
		return errors.New("任務儲存尚未設定")
	}
	if w.clock == nil {
		return errors.New("任務時鐘尚未設定")
	}

	// 認領任務：每一輪都重讀任務，依最新狀態決定結束、改為 failed，或以 ETag 條件寫入認領；
	// 條件寫入被別人搶先時 (isJobStateConflict)，進入下一輪重試。
	var claimedJob Job
	var activeParser PhotoParser
	claimed := false
	for attempt := 0; attempt < maxConditionalWrites; attempt++ {
		job, etag, readErr := w.store.Get(ctx, jobID)
		if readErr != nil {
			return fmt.Errorf("讀取背景任務失敗：%w", readErr)
		}
		if job.JobID != jobID || job.Parser != jobParserAI {
			return errors.New("背景任務不是有效的 AI 解析任務")
		}
		if job.Status != jobStatusProcessing {
			return nil
		}
		now := w.clock.Now().UTC().Unix()
		if job.ExpiresAt <= now {
			candidate := expiredJob(job, now)
			updateErr := w.store.UpdateIfMatch(ctx, candidate, etag)
			if updateErr == nil {
				logJobSummary(w.logger, jobID, candidate.Status, ParseDiagnostics{})
				return nil
			}
			if isJobStateConflict(updateErr) {
				continue
			}
			return fmt.Errorf("條件更新逾期任務失敗：%w", updateErr)
		}
		if job.WorkerClaimedAt != nil {
			return nil
		}
		normalizedURL, normalizeErr := NormalizeBlogURL(job.BlogURL)
		if normalizeErr != nil || normalizedURL != job.BlogURL {
			return errors.New("背景任務文章網址格式錯誤")
		}
		parser, setupErr := w.currentParser(ctx)
		if setupErr != nil || isNilDependency(parser) {
			category := parserUnavailableCategory(setupErr)
			if isTransientParserSetupError(setupErr) {
				// 暫時讀不到 secret：任務沒有問題，不改寫任務也不認領，只記錄分類，
				// 並回傳錯誤讓 Lambda 重送背景事件，等 secret 讀取恢復後再處理。
				logParserUnavailable(w.logger, jobID, category, true)
				return fmt.Errorf("%w：暫時無法讀取 Anthropic 金鑰，任務維持處理中，等待背景事件重送", ErrParserUnavailable)
			}
			// 設定本身有誤時，這個任務永遠不會有結果，直接收斂為 failed，讓使用者盡快看到原因。
			candidate := parserUnavailableJob(job, now)
			updateErr := w.store.UpdateIfMatch(ctx, candidate, etag)
			if updateErr == nil {
				logParserUnavailable(w.logger, jobID, category, false)
				logJobSummary(w.logger, jobID, candidate.Status, ParseDiagnostics{})
				return nil
			}
			if isJobStateConflict(updateErr) {
				continue
			}
			return fmt.Errorf("%w：條件更新解析器設定錯誤任務失敗：%w", ErrParserUnavailable, updateErr)
		}
		activeParser = parser

		claimedAt := now
		candidate := job
		candidate.WorkerClaimedAt = &claimedAt
		candidate.UpdatedAt = &claimedAt
		if updateErr := w.store.UpdateIfMatch(ctx, candidate, etag); updateErr == nil {
			claimedJob = candidate
			claimed = true
			break
		} else if !isJobStateConflict(updateErr) {
			return fmt.Errorf("條件認領背景任務失敗：%w", updateErr)
		}
	}
	// 反覆競爭仍沒有認領成功：重讀一次，已有結果或已被別人認領就算完成，其餘回傳錯誤讓事件可以重試。
	if !claimed {
		current, _, readErr := w.store.Get(ctx, jobID)
		if readErr != nil {
			return fmt.Errorf("重讀背景任務認領狀態失敗：%w", readErr)
		}
		if current.Status != jobStatusProcessing {
			return nil
		}
		if current.ExpiresAt <= w.clock.Now().UTC().Unix() {
			return ErrWriteConflict
		}
		if current.WorkerClaimedAt != nil {
			return nil
		}
		return errors.New("背景任務認領發生競爭，未啟動解析")
	}

	result, diagnostics, parseErr := w.parseBeforeDeadline(ctx, activeParser, claimedJob)
	// 模型呼叫的費用在解析結束時就已經發生，所以先寫呼叫紀錄，再嘗試保存任務結果。
	for _, call := range diagnostics.Calls {
		logModelCall(w.logger, claimedJob.JobID, call)
	}
	return w.publishResult(ctx, claimedJob, result, diagnostics, parseErr)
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

// publishResult 保存解析結果。任務因此進入終態時（含發現已有其他寫入者先進入終態），
// 寫入一筆任務合計紀錄。
func (w *Worker) publishResult(ctx context.Context, claimedJob Job, result JobResult, diagnostics ParseDiagnostics, parseErr error) error {
	terminalStatus, err := w.persistResult(ctx, claimedJob, result, parseErr)
	if terminalStatus != "" {
		logJobSummary(w.logger, claimedJob.JobID, terminalStatus, diagnostics)
	}
	return err
}

// persistResult 以條件寫入保存解析結果，回傳任務最後的終態；
// 還無法確定終態（例如儲存失敗、需要重試）時回傳空字串和錯誤。
// 解析失敗時，任務保存的結果改為「只含該分類固定說明的新結果」，完全取代解析器回傳的結果：
// 說明依錯誤類型挑選固定的白話句子 (見 classifyParseFailure)，不含底層錯誤文字；
// 解析器隨失敗一起回傳的錯誤訊息、照片網址與計數都一律捨棄，不論解析器出錯時回傳的是不是空結果 (worker 不依賴解析器守規矩)；
// 底層錯誤只以分類代號寫進 parse_failed 紀錄。
// 解析期限已到 (parseErr 是 errExtractionDeadline) 時，不保存一般的失敗說明，改以逾時失敗收斂，內容與逾期任務完全相同。
func (w *Worker) persistResult(ctx context.Context, claimedJob Job, result JobResult, parseErr error) (string, error) {
	status := jobStatusCompleted
	if parseErr != nil {
		status = jobStatusFailed
		category, message := classifyParseFailure(parseErr)
		// 失敗時不使用解析器回傳的結果：改用只有固定說明的新結果，其餘欄位維持零值 (計數為 0、照片清單為空、耗時為 0)。
		result = JobResult{Errors: []string{message}}
		logParseFailure(w.logger, claimedJob.JobID, category)
	}
	result = normalizeJobResult(result)
	deadlineReached := errors.Is(parseErr, errExtractionDeadline)

	for attempt := 0; attempt < maxConditionalWrites; attempt++ {
		job, etag, readErr := w.store.Get(ctx, claimedJob.JobID)
		if readErr != nil {
			return "", fmt.Errorf("發布解析結果前讀取任務失敗：%w", readErr)
		}
		if job.JobID != claimedJob.JobID || job.Parser != jobParserAI {
			return "", errors.New("發布結果時任務識別資料不符")
		}
		if job.Status != jobStatusProcessing {
			return job.Status, nil
		}
		now := w.clock.Now().UTC().Unix()
		if job.ExpiresAt <= now {
			expired := expiredJob(job, now)
			updateErr := w.store.UpdateIfMatch(ctx, expired, etag)
			if updateErr == nil {
				return expired.Status, nil
			}
			if isJobStateConflict(updateErr) {
				continue
			}
			return "", fmt.Errorf("發布結果時條件更新逾期任務失敗：%w", updateErr)
		}
		if job.WorkerClaimedAt == nil {
			return "", errors.New("發布結果時任務尚未認領")
		}

		candidate := job
		candidate.Status = status
		candidate.Result = &result
		updatedAt := now
		candidate.UpdatedAt = &updatedAt
		if deadlineReached {
			candidate = expiredJob(job, now)
		}
		updateErr := w.store.UpdateIfMatch(ctx, candidate, etag)
		if errors.Is(updateErr, ErrStoredJobTooLarge) {
			candidate = expiredJob(job, now)
			candidate.Result.Errors = []string{resultTooLargeMessage}
			logResultTooLarge(w.logger, job.JobID, len(result.ImageURLs))
			updateErr = w.store.UpdateIfMatch(ctx, candidate, etag)
		}
		if updateErr == nil {
			return candidate.Status, nil
		}
		if isJobStateConflict(updateErr) {
			continue
		}
		return "", fmt.Errorf("條件發布解析結果失敗：%w", updateErr)
	}

	current, _, readErr := w.store.Get(ctx, claimedJob.JobID)
	if readErr != nil {
		return "", fmt.Errorf("重讀解析結果競爭狀態失敗：%w", readErr)
	}
	if current.Status != jobStatusProcessing {
		return current.Status, nil
	}
	return "", ErrWriteConflict
}

// classifyParseFailure 依解析錯誤的類型 (以 errors.Is 判斷，錯誤被包裝過也能辨識)，回傳失敗分類代號與要保存給使用者看的固定說明：
//   - 解析期限已到 (errExtractionDeadline)：沿用逾時說明 (expiredJobMessage)。
//   - 讀不到文章 (errArticleRead)：請使用者確認網址或稍後再試。
//   - 找不到正文照片 (errNoBodyPhotoSelected)：請使用者確認網址。
//   - 照片全部無法驗證 (errNoVerifiedPhotos、errImageVerification、errVerifyTimeout、errUnsafeDestination、errRedirectLimit)：請使用者稍後再試。
//   - 模型或服務暫時無法完成 (errModelUnavailable、errModelResponseUnusable)：請使用者稍後再試。
//   - 其餘錯誤 (含 nil)：只給通用說明。
//
// 回傳的說明一律是固定的常數字串，不含 parseErr 的文字，所以任何底層錯誤 (含網址、金鑰或遠端回應內容) 都不會寫進任務結果，預設分支也一樣。
func classifyParseFailure(parseErr error) (category, message string) {
	switch {
	case errors.Is(parseErr, errExtractionDeadline):
		return failureCategoryExtractionDeadline, expiredJobMessage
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
// 分類為 other (原因尚未歸類) 時等級為 error，其餘已知原因為 warn。沒有 logger 時不寫紀錄。
func logParseFailure(logger *slog.Logger, jobID, category string) {
	if logger == nil {
		return
	}
	level := slog.LevelWarn
	if category == failureCategoryOther {
		level = slog.LevelError
	}
	logger.LogAttrs(context.Background(), level, "AI 解析未能完成，任務將保存為失敗",
		slog.String("event", logEventParseFailed),
		slog.String("job_id", jobID),
		slog.String("failure_category", category),
	)
}

// logResultTooLarge 在解析結果太大、無法保存時寫入一筆 warn 紀錄，記下照片數量與任務文件的大小上限。
// 只記錄數字，不記錄照片網址或任何解析內容。沒有 logger 時不寫紀錄。
func logResultTooLarge(logger *slog.Logger, jobID string, imageCount int) {
	if logger == nil {
		return
	}
	logger.LogAttrs(context.Background(), slog.LevelWarn, "AI 解析結果超過任務文件大小上限，改保存失敗任務",
		slog.String("event", logEventResultTooLarge),
		slog.String("job_id", jobID),
		slog.Int("image_url_count", imageCount),
		slog.Int("max_stored_job_bytes", maxStoredJobBytes),
	)
}

// normalizeJobResult 確保結果裡的照片清單與錯誤清單不是 nil，寫成 JSON 時固定是 [] 而不是 null，
// Python 與 Web 讀取時才不必特別處理。
func normalizeJobResult(result JobResult) JobResult {
	if result.ImageURLs == nil {
		result.ImageURLs = []string{}
	}
	if result.Errors == nil {
		result.Errors = []string{}
	}
	return result
}

// expiredJob 把超過期限的任務改為 failed，並附上給使用者看的「AI 解析逾時」說明 (expiredJobMessage)；ElapsedTime 是從建立到現在的秒數。
// worker 在認領前與保存結果時都可能發現逾期，共用這個函式，確保不論誰先發現，終態都一致；說明文字也與 Python 後端相同。
func expiredJob(job Job, now int64) Job {
	updatedAt := now
	job.Status = jobStatusFailed
	job.UpdatedAt = &updatedAt
	job.Result = &JobResult{
		TotalImages:         0,
		SuccessfulDownloads: 0,
		FailureDownloads:    0,
		ImageURLs:           []string{},
		Errors:              []string{expiredJobMessage},
		ElapsedTime:         float64(max(0, now-job.CreatedAt)),
	}
	return job
}

// parserUnavailableJob 把解析器無法使用的任務改為 failed。
// 錯誤文字是給使用者看的白話說明，不放技術細節或任何金鑰；設定錯誤的分類由呼叫端寫進紀錄 (見 logParserUnavailable)。
func parserUnavailableJob(job Job, now int64) Job {
	updatedAt := now
	job.Status = jobStatusFailed
	job.UpdatedAt = &updatedAt
	job.Result = &JobResult{
		TotalImages:         0,
		SuccessfulDownloads: 0,
		FailureDownloads:    0,
		ImageURLs:           []string{},
		Errors:              []string{parserUnavailableMessage},
		ElapsedTime:         float64(max(0, now-job.CreatedAt)),
	}
	return job
}

// isJobStateConflict 判斷條件寫入失敗是否只是「有人先改了任務」(ETag 不符，或 S3 回報正在競爭)。
// 是的話應該重讀任務再決定下一步，而不是當成錯誤。
func isJobStateConflict(err error) bool {
	return errors.Is(err, ErrPrecondition) || errors.Is(err, ErrWriteConflict)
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
