package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// 解析流程用到的名稱、時間與大小上限。這些上限都是安全邊界：
// 就算文章或圖片主機回傳異常內容，也不會讓解析佔用過多時間、記憶體或模型用量。
const (
	// parserAPIRequestLimit 是單一次 Anthropic API 請求的時間上限（重試時每次請求各自計算）；
	// 整體解析期限另由 parserMaxWindow 控制。
	parserAPIRequestLimit = 30 * time.Second
	// parserHTTPTimeout 是每次讀取 Naver 文章或圖片請求的時間上限。
	parserHTTPTimeout = 15 * time.Second
	// parserMaxWindow 是一次解析從開始到結束最長可用的時間。
	// 任務有效時間（8 分鐘，由任務服務在建立任務時決定）比它多出 2 分鐘，留給非同步事件排隊。
	parserMaxWindow = 6 * time.Minute
	// parserPublishReserve 是解析期限中預留給 worker 保存結果的時間。
	// 解析實際可用的期限是 parserMaxWindow 扣掉它；worker 也會把任務期限 (expires_at) 與 Lambda 期限先扣掉它，再交給解析器。
	parserPublishReserve = 20 * time.Second
	// maxURLLength 是網址允許的最大長度，過長的網址一律不處理。
	maxURLLength = 2048
	// maxRedirects 是單次請求最多可跟隨的重新導向次數，超過就中止。
	maxRedirects = 4
	// imageVerifyWorkers 是同時驗證照片的最大數量，也決定對同一主機保留的閒置連線數。
	imageVerifyWorkers = 4
	// anthropicBaseURL 是正式的 Anthropic API 位址。正式路徑固定使用它，
	// 只有測試會透過 newAnthropicMessages 指向本機伺服器。
	anthropicBaseURL = "https://api.anthropic.com"
	// modelMaxRetries 是每次模型呼叫遇到暫時性錯誤時，SDK 最多額外重試的次數。
	// 重試涵蓋 HTTP 408、409、429、5xx（含 529 overloaded）與連線錯誤；
	// 重試的等待與每次請求都受解析期限限制，期限到了就不會再重試。
	modelMaxRetries = 2
)

// 解析流程的固定錯誤與格式規則。錯誤文字可能會顯示給使用者（寫進任務結果），
// 所以一律是固定說明，不帶入網址、金鑰或遠端回應內容。
var (
	// errUnsafeDestination 代表請求的目的地不在核准清單、或網址不合格。這類請求一律不送出。
	errUnsafeDestination = errors.New("網路目的地不受支援")
	// errRedirectLimit 代表重新導向次數超過 maxRedirects。
	errRedirectLimit = errors.New("重新導向次數超過限制")
	// errImageVerification 代表文章頁面的內容無法解析，所以找不到文章裡的圖片。
	errImageVerification = errors.New("無法驗證文章圖片來源，請稍後重試。")
	// errModelUnavailable 代表 AI 解析暫時無法完成：解析期限到了（含模型呼叫途中期限到了）、解析器缺少必要依賴，或期限設定不合理。
	// 模型呼叫本身失敗不會用到它，那種情況會改用 SmartEditor 圖片規則挑選。
	errModelUnavailable = errors.New("AI 解析服務暫時無法完成，請稍後重試。")
	// errNoVerifiedPhotos 代表選中了照片，但每一張都被略過，沒有任何一張通過驗證。
	errNoVerifiedPhotos = errors.New("文章中的照片全部無法驗證，請稍後重試。")
	// modelNamePattern 是模型名稱的格式：英數字開頭，之後可含英數字、點、底線與連字號，最長 128 字。
	modelNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
)

// 下面兩份主機清單是安全邊界：清單以外的主機一律不會收到請求。
var (
	// approvedArticleHosts 是唯一允許讀取文章的主機，也就是 Naver 部落格的桌面版與手機版。
	// 文章頁、mainFrame 內頁的請求與它們的重新導向，都只能落在這兩個主機。
	approvedArticleHosts = hostSet{"blog.naver.com": {}, "m.blog.naver.com": {}}

	// approvedImageHosts 是唯一允許下載正文照片的 Naver 圖片主機。
	// 環境變數 IMAGE_HOSTS 只能從這份清單挑選，不能新增其他主機。
	// 解析器實際只連到 IMAGE_HOSTS 列出的主機，這些主機一定都在這份清單內。
	approvedImageHosts = hostSet{"postfiles.pstatic.net": {}, "mblogthumb-phinf.pstatic.net": {}, "blogfiles.pstatic.net": {}}
)

// hostSet 是主機名稱的集合，用來判斷某個主機是否在核准清單內。
type hostSet map[string]struct{}

// parserSettings 是通過驗證的解析器設定：模型名稱與圖片主機清單。
// 金鑰不保存在這裡，只在建立模型呼叫入口時使用一次。
type parserSettings struct {
	// model 是要呼叫的 Anthropic 模型名稱，已通過 modelNamePattern 的格式檢查。
	model string
	// imageHosts 是允許下載正文照片的圖片主機清單，一定是 approvedImageHosts 的子集，不會是空的。
	imageHosts hostSet
}

// messageCreator 是呼叫模型所需的最小介面。正式環境使用 Anthropic SDK，
// 測試則換成替身，不必連線 API。
type messageCreator interface {
	// New 以 params 向模型送出一次請求，並回傳完整回應。options 可帶入這次呼叫專用的 SDK 選項，例如重試次數與 HTTP 請求次數的計數（見 newHTTPAttemptCounter）。
	// 呼叫失敗（連線錯誤、API 回傳錯誤，或 context 的期限到了、被取消）時回傳錯誤，呼叫端不會使用回應內容。
	New(context.Context, anthropic.MessageNewParams, ...option.RequestOption) (*anthropic.Message, error)
}

// messageCreateFunc 讓單一函式也能當作 messageCreator 使用。
type messageCreateFunc func(context.Context, anthropic.MessageNewParams, ...option.RequestOption) (*anthropic.Message, error)

// New 直接呼叫被包裝的函式，讓 messageCreateFunc 符合 messageCreator。
func (f messageCreateFunc) New(ctx context.Context, params anthropic.MessageNewParams, options ...option.RequestOption) (*anthropic.Message, error) {
	return f(ctx, params, options...)
}

// NaverPhotoParser 先讀文章並收集候選照片，再請模型挑出哪些是正文照片，最後由 Go 驗證選中的照片。
// 文章與圖片各用一個只能連到核准主機的 HTTP 用戶端；模型只能看到候選照片的編號與文字特徵，
// 只能回報要選哪些編號，最後發布的圖片網址一律來自 Go 驗證過的候選。
type NaverPhotoParser struct {
	// model 是要呼叫的 Anthropic 模型名稱，來自通過驗證的 parserSettings。
	model string
	// imageHosts 是允許下載正文照片的圖片主機清單。建立解析器時會複製一份，不會隨原設定變動。
	imageHosts hostSet
	// messages 是呼叫模型的入口。正式環境是 Anthropic SDK，測試則換成替身。
	messages messageCreator
	// articleClient 是讀取 Naver 文章頁面用的 HTTP 用戶端，只能連到 approvedArticleHosts。
	articleClient *http.Client
	// imageClient 是讀取圖片檔頭用的 HTTP 用戶端，只能連到 imageHosts 內的主機。
	imageClient *http.Client
	// maxWindow 是整次解析從開始到結束最長可用的時間，預設為 parserMaxWindow；必須大於 reserve。
	maxWindow time.Duration
	// reserve 是從 maxWindow 中預留給 worker 保存結果的時間，預設為 parserPublishReserve；不可為負數。
	reserve time.Duration
}

// NewPhotoParser 以明確的環境設定建立正式解析器。
// 金鑰、模型名稱與圖片主機任何一項不合格，就回傳帶分類的設定錯誤，不會建立解析器。
// 正式解析器固定連到 anthropicBaseURL；文章與圖片只能連到核准主機。
func NewPhotoParser(apiKey, model, imageHostsCSV string) (*NaverPhotoParser, error) {
	settings, err := validatePhotoParserSettings(apiKey, model, imageHostsCSV)
	if err != nil {
		return nil, err
	}

	return newPhotoParser(settings,
		newAnthropicMessages(strings.TrimSpace(apiKey), anthropicBaseURL),
		newRestrictedHTTPClient(approvedArticleHosts, parserHTTPTimeout, nil),
		newRestrictedHTTPClient(settings.imageHosts, parserHTTPTimeout, nil),
	), nil
}

// newAnthropicMessages 以正式 SDK client 建立模型呼叫入口，每次呼叫最多重試 modelMaxRetries 次。
// baseURL 讓測試能把正式 client 指向本機伺服器；正式程式只會傳入 anthropicBaseURL。
func newAnthropicMessages(apiKey, baseURL string) messageCreator {
	apiClient := &http.Client{
		Timeout: parserAPIRequestLimit,
		// 不跟隨重新導向：模型 API 用不到重新導向，遇到時直接當作失敗，不去連其他位址。
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	client := anthropic.NewClient(
		option.WithAPIKey(apiKey),
		option.WithBaseURL(baseURL),
		option.WithMaxRetries(modelMaxRetries),
		option.WithHTTPClient(apiClient),
	)
	return messageCreateFunc(func(ctx context.Context, params anthropic.MessageNewParams, options ...option.RequestOption) (*anthropic.Message, error) {
		return client.Messages.New(ctx, params, options...)
	})
}

// NewProductionPhotoParserFromEnv 從 Lambda 執行環境讀取解析設定。
// 設有 ANTHROPIC_SECRET_ARN 時，會在這次初始化向 Secrets Manager 讀取一次 Anthropic 金鑰；
// 沒設時才讀取 ANTHROPIC_API_KEY 環境變數（供本機替身測試使用）。
// 讀取 secret 暫時失敗時，之後由 worker 在冷卻時間過後以 loadProductionParserFromEnv 重新讀取。
func NewProductionPhotoParserFromEnv() (*NaverPhotoParser, error) {
	return newProductionPhotoParser(context.Background(), os.Getenv, newAWSSecretClient)
}

// loadProductionParserFromEnv 重新依 Lambda 執行環境的設定建立解析器，worker 在讀取 secret 暫時失敗後，
// 會在冷卻時間過後用它重讀。讀取受 ctx 控制，另有 secretReadTimeout 的時間上限；
// 失敗時回傳 nil 與帶分類的設定錯誤，成功才回傳解析器 (回傳介面，失敗時不會留下「裝著 nil 指標」的介面)。
func loadProductionParserFromEnv(ctx context.Context) (PhotoParser, error) {
	productionParser, err := newProductionPhotoParser(ctx, os.Getenv, newAWSSecretClient)
	if err != nil {
		return nil, err
	}
	return productionParser, nil
}

// newProductionPhotoParser 是 NewProductionPhotoParserFromEnv 的實際流程。
// 環境變數與 secret 用戶端都由呼叫端傳入，測試可以換成替身，不必連線 AWS 或改動行程環境。
func newProductionPhotoParser(ctx context.Context, getenv func(string) string, newSecretClient secretClientFactory) (*NaverPhotoParser, error) {
	apiKey, err := resolveAnthropicAPIKey(ctx, getenv, newSecretClient)
	if err != nil {
		return nil, err
	}
	return NewPhotoParser(apiKey, getenv("ANTHROPIC_MODEL"), getenv("IMAGE_HOSTS"))
}

// 解析器設定錯誤的分類。分類只會寫進紀錄，用來快速判斷是哪一項設定有問題，
// 不含任何設定值。
const (
	// setupCategoryMissingAPIKey 代表沒有提供 Anthropic 金鑰（沒設定或只有空白）。
	setupCategoryMissingAPIKey = "missing_api_key"
	// setupCategoryInvalidAPIKey 代表金鑰格式錯誤，例如太長或含有換行、tab。
	setupCategoryInvalidAPIKey = "invalid_api_key"
	// setupCategoryInvalidModel 代表模型名稱缺少，或不符合 modelNamePattern 的格式。
	setupCategoryInvalidModel = "invalid_model"
	// setupCategoryInvalidImageHosts 代表圖片主機清單為空、格式錯誤、重複，或含有不在 approvedImageHosts 的主機。
	setupCategoryInvalidImageHosts = "invalid_image_hosts"
	// setupCategorySecretReadFailed 代表讀取 Secrets Manager 的 secret 暫時失敗（見 secretReadFailedMessage），
	// 例如逾時、被限流、服務端錯誤，或建立用戶端失敗，稍後重讀可能就成功。
	// 這是唯一的暫時性分類：冷卻時間（secretReadRetryCooldown）過後會重新讀取，其他分類都不會重讀。
	setupCategorySecretReadFailed = "secret_read_failed"
	// setupCategorySecretInaccessible 代表 Secrets Manager 明確拒絕這次讀取（見 secretInaccessibleMessage）：
	// 權限不足、找不到 secret、參數或請求有誤，或解密失敗。這是設定本身有誤，重讀也不會改變結果，所以是永久性分類，不會重讀。
	setupCategorySecretInaccessible = "secret_inaccessible"
	// setupCategorySecretInvalid 代表 secret 讀到了，但內容格式錯誤（見 secretInvalidMessage）。
	setupCategorySecretInvalid = "secret_invalid"
	// setupCategoryParserMissing 代表沒有解析器，也沒有任何設定錯誤可以說明原因。
	setupCategoryParserMissing = "parser_missing"
	// setupCategoryUnknown 代表設定錯誤沒有帶分類。
	setupCategoryUnknown = "unknown"
)

// parserSetupError 是帶有分類的解析器設定錯誤。錯誤文字不含金鑰或其他設定值。
type parserSetupError struct {
	// category 是設定錯誤的分類，為 setupCategory* 常數之一，只用在紀錄。
	category string
	// message 是固定的錯誤說明文字，不含金鑰或其他設定值。
	message string
}

// Error 回傳固定的錯誤說明（不含金鑰或設定值），讓 parserSetupError 符合 error 介面。
func (e *parserSetupError) Error() string {
	return e.message
}

// newParserSetupError 建立帶分類的設定錯誤。message 必須是固定文字，不可帶入金鑰或其他設定值。
func newParserSetupError(category, message string) error {
	return &parserSetupError{category: category, message: message}
}

// parserSetupCategory 取出設定錯誤的分類；沒有帶分類的錯誤歸為 setupCategoryUnknown。
func parserSetupCategory(err error) string {
	var setupErr *parserSetupError
	if errors.As(err, &setupErr) {
		return setupErr.category
	}
	return setupCategoryUnknown
}

// isTransientParserSetupError 判斷設定錯誤是不是暫時性的：目前只有暫時讀取 secret 失敗 (secret_read_failed)，
// 例如 Secrets Manager 逾時或限流，稍後重讀可能就成功；worker 因此會等冷卻時間後重讀，並讓背景事件重送。
// 其他分類 (沒有金鑰、模型名稱不合規則、圖片主機錯誤、secret 讀取被拒絕 (secret_inaccessible)、secret 內容格式錯誤等)
// 是設定本身有誤，重讀也不會改變結果，所以回傳 false；沒有錯誤 (nil) 或沒有帶分類的錯誤也回傳 false。
func isTransientParserSetupError(err error) bool {
	return err != nil && parserSetupCategory(err) == setupCategorySecretReadFailed
}

// validatePhotoParserSettings 檢查金鑰、模型名稱與圖片主機清單，任何一項不合格就回傳帶分類的設定錯誤，
// 錯誤文字不含設定值。圖片主機必須來自 approvedImageHosts，不可重複、不可帶連接埠、路徑或萬用字元，
// 所以環境設定無法新增主機。
func validatePhotoParserSettings(apiKey, model, imageHostsCSV string) (parserSettings, error) {
	apiKey = strings.TrimSpace(apiKey)
	model = strings.TrimSpace(model)
	if apiKey == "" {
		return parserSettings{}, newParserSetupError(setupCategoryMissingAPIKey, "AI 解析環境設定缺少 Anthropic 金鑰。")
	}
	if len(apiKey) > 4096 || strings.ContainsAny(apiKey, "\r\n\t") {
		return parserSettings{}, newParserSetupError(setupCategoryInvalidAPIKey, "AI 解析環境設定的 Anthropic 金鑰格式錯誤。")
	}
	if !modelNamePattern.MatchString(model) {
		return parserSettings{}, newParserSetupError(setupCategoryInvalidModel, "AI 解析環境設定的模型名稱缺少或格式錯誤。")
	}

	hosts := strings.Split(imageHostsCSV, ",")
	imageHosts := make(hostSet, len(hosts))
	for _, rawHost := range hosts {
		host := strings.ToLower(strings.TrimSpace(rawHost))
		if host == "" || strings.ContainsAny(host, ":/@*\\") || strings.HasSuffix(host, ".") {
			return parserSettings{}, newParserSetupError(setupCategoryInvalidImageHosts, "IMAGE_HOSTS 必須是核准的 HTTPS 主機清單。")
		}
		if _, approved := approvedImageHosts[host]; !approved {
			return parserSettings{}, newParserSetupError(setupCategoryInvalidImageHosts, "IMAGE_HOSTS 包含未驗證的圖片主機。")
		}
		if _, duplicate := imageHosts[host]; duplicate {
			return parserSettings{}, newParserSetupError(setupCategoryInvalidImageHosts, "IMAGE_HOSTS 不可重複列出圖片主機。")
		}
		imageHosts[host] = struct{}{}
	}
	if len(imageHosts) == 0 {
		return parserSettings{}, newParserSetupError(setupCategoryInvalidImageHosts, "IMAGE_HOSTS 不可為空。")
	}
	return parserSettings{model: model, imageHosts: imageHosts}, nil
}

// newPhotoParser 用已驗證的設定與外部依賴組出解析器。主機清單會複製一份，
// 之後再改設定也不影響已建立的解析器；期限採用預設的 parserMaxWindow 與 parserPublishReserve。
func newPhotoParser(settings parserSettings, messages messageCreator, articleClient, imageClient *http.Client) *NaverPhotoParser {
	return &NaverPhotoParser{
		model:         settings.model,
		imageHosts:    cloneHostSet(settings.imageHosts),
		messages:      messages,
		articleClient: articleClient,
		imageClient:   imageClient,
		maxWindow:     parserMaxWindow,
		reserve:       parserPublishReserve,
	}
}

// cloneHostSet 複製一份主機清單。
func cloneHostSet(source hostSet) hostSet {
	result := make(hostSet, len(source))
	for host := range source {
		result[host] = struct{}{}
	}
	return result
}

// Parse 讀取文章、收集候選照片，請模型挑出正文照片，再由 Go 逐張驗證選中的照片後回傳結果。
// 無論成功或失敗，都會一併回傳模型呼叫的用量與結果分類、照片挑選來源、模型與規則各自選中的候選編號，
// 以及照片數量，交給 worker 寫入紀錄。
func (p *NaverPhotoParser) Parse(ctx context.Context, rawBlogURL string) (JobResult, ParseDiagnostics, error) {
	startedAt := time.Now()
	var diagnostics ParseDiagnostics
	result, err := p.parse(ctx, rawBlogURL, startedAt, &diagnostics)
	diagnostics.Elapsed = time.Since(startedAt)
	return result, diagnostics, err
}

// parse 是 Parse 的實際流程，過程中把模型呼叫、挑選來源、兩邊選中的候選編號與照片數量記進 diagnostics。依序是：
//  1. 讀文章並收集候選照片 (readArticleCandidates)：讀不到就直接失敗，不呼叫模型。
//  2. 文章讀到了、卻沒有任何候選：以空陣列完成，不呼叫模型。
//  3. 挑選照片 (selectPhotos)：每篇最多呼叫模型一次；模型失敗、回應無法使用或候選過多時，改用 SmartEditor 圖片規則。
//  4. 只驗證選中的候選 (verifyPhotos)，沒被選中的候選不會發出任何請求。
//  5. 至少一張通過驗證才算完成；發布的網址一律是 Go 驗證過的網址。
func (p *NaverPhotoParser) parse(ctx context.Context, rawBlogURL string, startedAt time.Time, diagnostics *ParseDiagnostics) (JobResult, error) {
	// 缺少必要依賴時直接失敗，不發出任何請求。
	if p == nil || p.messages == nil || p.articleClient == nil || p.imageClient == nil || len(p.imageHosts) == 0 {
		return JobResult{}, errModelUnavailable
	}
	if ctx == nil {
		return JobResult{}, errModelUnavailable
	}
	parseCtx, cancel, err := p.parseContext(ctx, startedAt)
	if err != nil {
		return JobResult{}, err
	}
	defer cancel()

	canonicalURL, err := NormalizeBlogURL(rawBlogURL)
	if err != nil {
		return JobResult{}, errors.New("Naver 文章網址無效，無法開始解析。")
	}
	identity, ok := articleIdentityFromString(canonicalURL)
	if !ok {
		return JobResult{}, errors.New("Naver 文章網址無法核對文章識別資料。")
	}

	// 先讀文章：文章讀不到時直接失敗，不呼叫模型，所以不會產生任何模型費用。
	article, err := p.readArticleCandidates(parseCtx, canonicalURL, identity)
	if err != nil {
		return JobResult{}, err
	}
	// 文章讀到了、卻沒有任何來自核准主機的圖片：證實沒有正文照片，以空陣列完成，不呼叫模型。
	if len(article.candidates) == 0 {
		return emptyPhotoResult(startedAt), nil
	}

	selected, err := p.selectPhotos(parseCtx, article, diagnostics)
	if err != nil {
		return JobResult{}, err
	}
	// 模型與 SmartEditor 圖片規則都認為沒有正文照片：以空陣列完成。
	if len(selected) == 0 {
		return emptyPhotoResult(startedAt), nil
	}

	// 只驗證選中的候選；位置是它在選中照片中的順序（從 1 起算），略過時的說明用它表示是第幾張。
	sources := make([]articleImageSource, len(selected))
	for index, candidate := range selected {
		sources[index] = articleImageSource{position: index + 1, url: candidate.sourceURL}
	}
	verifiedURLs, skippedPositions, err := p.verifyPhotos(parseCtx, sources)
	if err != nil {
		return JobResult{}, err
	}
	// 文章能讀取時，單張照片的問題只影響那一張；全部都無法驗證才讓整個任務失敗。
	diagnostics.PhotoCount = len(verifiedURLs)
	diagnostics.FailedPhotoCount = len(skippedPositions)
	if len(verifiedURLs) == 0 {
		return JobResult{}, errNoVerifiedPhotos
	}

	// 被略過的照片以它在選中照片中的順序寫進錯誤說明，讓使用者知道是第幾張。
	skipMessages := make([]string, 0, len(skippedPositions))
	for _, position := range skippedPositions {
		skipMessages = append(skipMessages, fmt.Sprintf("第 %d 張照片無法驗證，已略過。", position))
	}
	// total_images 是選中的照片張數（已驗證加略過）；選中的照片若升級後指向同一張圖，只算一張，
	// 這樣 total_images 永遠等於 successful_downloads 加 failure_downloads。
	return JobResult{
		TotalImages:         len(verifiedURLs) + len(skippedPositions),
		SuccessfulDownloads: len(verifiedURLs),
		FailureDownloads:    len(skippedPositions),
		ImageURLs:           verifiedURLs,
		Errors:              skipMessages,
		ElapsedTime:         time.Since(startedAt).Seconds(),
	}, nil
}

// emptyPhotoResult 回傳「文章已讀到、沒有正文照片」的完成結果：照片與錯誤都是空陣列（不是 nil）。
func emptyPhotoResult(startedAt time.Time) JobResult {
	return JobResult{
		TotalImages:         0,
		SuccessfulDownloads: 0,
		FailureDownloads:    0,
		ImageURLs:           []string{},
		Errors:              []string{},
		ElapsedTime:         time.Since(startedAt).Seconds(),
	}
}

// parseContext 建立這次解析專用的期限 context。期限是「開始時間 + maxWindow - reserve」；
// 若呼叫端 (worker) 已有更早的期限，則以呼叫端期限為準。
// worker 在交出 context 前，已經把保存結果需要的預留時間從任務期限與 Lambda 期限扣掉，所以這裡不再重複扣除。
// 呼叫端期限已經到了，或 maxWindow、reserve 設定不合理時，直接回傳錯誤，不開始解析。
func (p *NaverPhotoParser) parseContext(parent context.Context, now time.Time) (context.Context, context.CancelFunc, error) {
	if p.maxWindow <= p.reserve || p.maxWindow <= 0 || p.reserve < 0 {
		return nil, nil, errModelUnavailable
	}
	deadline := now.Add(p.maxWindow - p.reserve)
	if callerDeadline, ok := parent.Deadline(); ok {
		if !callerDeadline.After(now) {
			return nil, nil, errors.New("解析期限已到，無法開始解析，請稍後重試。")
		}
		if callerDeadline.Before(deadline) {
			deadline = callerDeadline
		}
	}
	parseCtx, cancel := context.WithDeadline(parent, deadline)
	return parseCtx, cancel, nil
}

// articleImageSource 是選中的照片中一張要驗證的照片。
type articleImageSource struct {
	// position 是照片在選中照片中的順序，從 1 起算；被略過時，錯誤說明就用它表示是第幾張。
	position int
	// url 是候選照片的來源網址，已正規化、屬於核准圖片主機的 HTTPS 網址。
	url string
}

// normalizeImageSource 把正文中的圖片來源（可能是相對路徑）轉成完整網址並檢查：
// 必須是核准圖片主機上的 HTTPS 網址，去掉網址片段、主機名稱轉小寫，長度不超過 maxURLLength。
// 不符時回傳 errUnsafeDestination，呼叫端不會對它發出請求。
func normalizeImageSource(raw string, base *url.URL, allowed hostSet) (string, error) {
	reference, err := url.Parse(raw)
	if err != nil || base == nil {
		return "", errUnsafeDestination
	}
	target := base.ResolveReference(reference)
	target.Fragment = ""
	if err := validateFetchURL(target, allowed); err != nil {
		return "", err
	}
	target.Scheme = "https"
	target.Host = strings.ToLower(target.Hostname())
	if target.String() == "" || len(target.String()) > maxURLLength {
		return "", errUnsafeDestination
	}
	return target.String(), nil
}

// newRestrictedHTTPClient 建立只能連到 allowed 主機的 HTTP 用戶端（安全邊界）。
// 每次重新導向都會重新檢查目的地，離開核准清單或超過 maxRedirects 次就中止；
// 沒有指定 transport 時使用 newOutboundTransport，連線前會再擋掉非公開網路位址。
func newRestrictedHTTPClient(allowed hostSet, timeout time.Duration, transport http.RoundTripper) *http.Client {
	if transport == nil {
		transport = newOutboundTransport()
	}
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return errRedirectLimit
			}
			request.URL.Fragment = ""
			if validateFetchURL(request.URL, allowed) != nil {
				return errUnsafeDestination
			}
			return nil
		},
	}
}

// remoteStatusError 代表核准主機回了 HTTP 200 以外的狀態碼。呼叫端用它分辨「不存在」（404）與其他讀不到的情況。
type remoteStatusError struct {
	// statusCode 是回應的 HTTP 狀態碼。
	statusCode int
	// finalURL 是跟隨重新導向後的最終網址，已確認屬於核准主機。
	finalURL *url.URL
}

// Error 回傳固定說明，不帶入網址，避免網址隨錯誤文字流進紀錄或任務結果。
func (e *remoteStatusError) Error() string {
	return "遠端內容無法讀取"
}

// fetchBoundedResponse 以 GET 讀取一個核准主機上的網址，並限制大小。請求前與最終網址都要通過主機檢查；
// 只接受 HTTP 200，其他狀態碼回傳 *remoteStatusError（帶狀態碼與最終網址）；宣告或實際內容超過 maxBytes 時失敗。
// 回傳本文、最終網址與 Content-Type。
// htmlRequest 為 true 時會帶 HTML 的 Accept 標頭。
func fetchBoundedResponse(ctx context.Context, client *http.Client, allowed hostSet, rawURL string, maxBytes int64, htmlRequest bool) ([]byte, *url.URL, string, error) {
	if client == nil || validateRawURL(rawURL, allowed) != nil {
		return nil, nil, "", errUnsafeDestination
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, nil, "", errUnsafeDestination
	}
	request.Header.Set("User-Agent", parserUserAgent)
	if htmlRequest {
		request.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.5")
	}
	response, err := client.Do(request)
	if err != nil {
		if errors.Is(err, errUnsafeDestination) || errors.Is(err, errRedirectLimit) {
			return nil, nil, "", errUnsafeDestination
		}
		return nil, nil, "", err
	}
	defer response.Body.Close()
	finalURL := response.Request.URL
	if finalURL == nil {
		finalURL = request.URL
	}
	if validateFetchURL(finalURL, allowed) != nil {
		return nil, nil, "", errUnsafeDestination
	}
	if response.StatusCode != http.StatusOK {
		return nil, nil, "", &remoteStatusError{statusCode: response.StatusCode, finalURL: cloneURL(finalURL)}
	}
	if response.ContentLength > maxBytes {
		return nil, nil, "", errors.New("遠端內容無法讀取")
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxBytes+1))
	if err != nil || int64(len(body)) > maxBytes {
		return nil, nil, "", errors.New("遠端內容超過允許大小")
	}
	return body, cloneURL(finalURL), response.Header.Get("Content-Type"), nil
}

// validateRawURL 先檢查網址字串的長度與格式，再交給 validateFetchURL 檢查是否為核准的目的地。
func validateRawURL(raw string, allowed hostSet) error {
	if raw == "" || len(raw) > maxURLLength {
		return errUnsafeDestination
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return errUnsafeDestination
	}
	return validateFetchURL(parsed, allowed)
}

// validateFetchURL 是對外請求的目的地檢查（安全邊界）：必須是 HTTPS、沒有使用者資訊與連接埠，
// 主機名稱在 allowed 清單內，路徑沒有反斜線或控制字元，整體長度不超過 maxURLLength。
// 任何一項不符都回傳 errUnsafeDestination。
func validateFetchURL(parsed *url.URL, allowed hostSet) error {
	if parsed == nil || !strings.EqualFold(parsed.Scheme, "https") || parsed.Opaque != "" || parsed.Host == "" || parsed.User != nil || parsed.Port() != "" {
		return errUnsafeDestination
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" || strings.HasSuffix(host, ".") || strings.ContainsAny(host, "%\\") {
		return errUnsafeDestination
	}
	if _, ok := allowed[host]; !ok {
		return errUnsafeDestination
	}
	if strings.ContainsAny(parsed.Path, "\\\r\n\x00") || len(parsed.String()) > maxURLLength {
		return errUnsafeDestination
	}
	return nil
}

// cloneURL 複製網址物件，避免多處共用同一個指標而被意外修改。
func cloneURL(source *url.URL) *url.URL {
	if source == nil {
		return nil
	}
	copyURL := *source
	return &copyURL
}

// newOutboundTransport 建立正式環境用的對外連線設定（安全邊界）：不使用代理，
// 連線前自己解析網域，只要有任何一個解析結果不是公開網路位址（見 isPublicAddress）就拒絕連線，
// 避免文章或重新導向把請求帶到內部網路；TLS 最低 1.2，並限制各種逾時與回應標頭大小。
func newOutboundTransport() *http.Transport {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 15 * time.Second}
	return &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, errUnsafeDestination
			}
			// 自己先解析網域並檢查所有結果，只要有一個不是公開位址就拒絕；
			// 之後直接連已檢查過的 IP，不讓系統再解析一次。
			addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil || len(addresses) == 0 {
				return nil, errUnsafeDestination
			}
			for _, address := range addresses {
				if !isPublicAddress(address.IP) {
					return nil, errUnsafeDestination
				}
			}
			var lastErr error
			for _, address := range addresses {
				connection, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(address.IP.String(), port))
				if dialErr == nil {
					return connection, nil
				}
				lastErr = dialErr
			}
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, errUnsafeDestination
		},
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
		ForceAttemptHTTP2:      true,
		MaxIdleConns:           16,
		MaxIdleConnsPerHost:    imageVerifyWorkers,
		IdleConnTimeout:        30 * time.Second,
		TLSHandshakeTimeout:    5 * time.Second,
		ResponseHeaderTimeout:  8 * time.Second,
		ExpectContinueTimeout:  time.Second,
		MaxResponseHeaderBytes: 64 << 10,
	}
}

// isPublicAddress 判斷 IP 是否為公開網路上的位址：私有網段、本機（loopback）、連結本地、多點傳播與未指定的位址都不是。
func isPublicAddress(ip net.IP) bool {
	return ip != nil && ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !ip.IsLinkLocalMulticast() && !ip.IsMulticast() && !ip.IsUnspecified()
}

// parserUserAgent 是讀取文章與圖片時送出的 User-Agent。
const parserUserAgent = "Mozilla/5.0 (compatible; NaverPhotoParser/1.0)"
