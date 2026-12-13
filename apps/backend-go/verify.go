package main

import (
	"context"
	"errors"
	stdimage "image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"

	_ "golang.org/x/image/webp"
)

// 解析流程用到的名稱、時間與大小上限。這些上限都是安全邊界：
// 就算文章或圖片主機回傳異常內容，也不會讓解析佔用過多時間、記憶體或模型用量。
const (
	// imageHeaderMaxBytes 是驗證圖片尺寸時最多讀取的位元組數（1 MiB）。只讀檔頭，不下載整張圖片。
	imageHeaderMaxBytes = 1 << 20
	// maxImageWidth 是圖片寬度上限（30000 像素），超過的圖片視為無法驗證，避免處理異常巨大的圖片。
	maxImageWidth = 30000
	// maxImageHeight 是圖片高度上限（30000 像素），超過的圖片視為無法驗證。
	maxImageHeight = 30000
	// maxImagePixels 是圖片總像素數上限（寬乘高，4 億像素），超過的圖片視為無法驗證。
	maxImagePixels = int64(400_000_000)
)

// 解析流程的固定錯誤與格式規則。錯誤文字可能會顯示給使用者（寫進任務結果），
// 所以一律是固定說明，不帶入網址、金鑰或遠端回應內容。
var (
	// errVerifyTimeout 代表解析期限在驗證照片途中到期或被取消，整個任務因此失敗。
	errVerifyTimeout = errors.New("圖片驗證逾時，請稍後重試。")
	// imageWidthPattern 是圖片網址 type 參數的寬度格式，例如 w400：w 後面接 1 到 5 位數字，首位不為 0。
	imageWidthPattern = regexp.MustCompile(`^w[1-9][0-9]{0,4}$`)
)

// imageDimensions 是一張圖片驗證後的寬、高，以及跟隨重新導向後的最終網址。
type imageDimensions struct {
	// width 是圖片寬度（像素）。
	width int
	// height 是圖片高度（像素）。
	height int
	// final 是跟隨重新導向後的最終網址，已確認屬於核准的圖片主機。
	final *url.URL
}

// verifyPhotos 逐張驗證選中的照片。單張失敗（HTTP 錯誤、尺寸無法驗證、重新導向到未核准目的地、
// 單張請求逾時）只略過那一張，不取消其他照片的驗證；回傳已驗證的圖片網址（依傳入順序排列）與略過的位置。
// 解析期限到期或被取消時，整個驗證視為失敗，不會把來不及驗證的照片當成單張失敗。
func (p *NaverPhotoParser) verifyPhotos(ctx context.Context, sources []articleImageSource) ([]string, []int, error) {
	if len(sources) == 0 {
		return []string{}, []int{}, nil
	}
	// verification 是單張照片的驗證結果：成功時有圖片網址，失敗時有原因。
	type verification struct {
		// imageURL 是驗證成功時最後採用的圖片網址；驗證失敗時沒有意義。
		imageURL string
		// err 是驗證失敗的原因；為 nil 代表驗證成功。
		err error
	}
	// 結果依來源索引存放，所以不論哪個工作者先完成，輸出次序都和傳入的順序一致。
	results := make([]verification, len(sources))
	workerCount := min(imageVerifyWorkers, len(sources))
	jobs := make(chan int)
	var workers sync.WaitGroup
	for range workerCount {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for index := range jobs {
				imageURL, err := p.verifyPhoto(ctx, sources[index].url)
				results[index] = verification{imageURL: imageURL, err: err}
			}
		}()
	}

sendJobs:
	for index := range sources {
		// 期限到期或被取消時，停止派發剩餘的照片。
		select {
		case jobs <- index:
		case <-ctx.Done():
			break sendJobs
		}
	}
	close(jobs)
	workers.Wait()
	// 所有工作者結束後才檢查期限：期限到了代表整體來不及完成，整個驗證失敗，
	// 而不是把來不及驗證的照片當成單張照片的問題略過。
	if ctx.Err() != nil {
		return nil, nil, errVerifyTimeout
	}

	verified := make([]string, 0, len(results))
	skipped := make([]int, 0)
	seenImages := make(map[string]struct{}, len(results))
	for index, result := range results {
		if result.err != nil {
			skipped = append(skipped, sources[index].position)
			continue
		}
		// 不同來源升級後可能指向同一張圖，只保留第一張。
		if _, duplicate := seenImages[result.imageURL]; duplicate {
			continue
		}
		seenImages[result.imageURL] = struct{}{}
		verified = append(verified, result.imageURL)
	}
	return verified, skipped, nil
}

// verifyPhoto 驗證單張照片並回傳最後採用的圖片網址：先確認來源網址的圖片格式與尺寸，再嘗試改用 w3840 的高畫質版本。
// 只有高畫質版本同樣通過驗證、確認與來源是同一張圖（見 sameImageVariant）且像素面積比較大時才採用，
// 否則沿用原始來源。高畫質版本若被導向未核准的目的地，或解析期限已到，整張照片視為驗證失敗。
func (p *NaverPhotoParser) verifyPhoto(ctx context.Context, source string) (string, error) {
	base, err := p.fetchImageDimensions(ctx, source)
	if err != nil {
		return "", err
	}
	selectedURL := source
	if candidate, ok := w3840Candidate(source); ok && candidate != source {
		highQuality, highErr := p.fetchImageDimensions(ctx, candidate)
		if errors.Is(highErr, errUnsafeDestination) || errors.Is(ctx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", errImageVerification
		}
		if highErr == nil && sameImageVariant(base.final, highQuality.final) && pixelArea(highQuality.width, highQuality.height) > pixelArea(base.width, base.height) {
			selectedURL = candidate
		}
	}
	return selectedURL, nil
}

// fetchImageDimensions 讀取圖片檔頭來取得尺寸，最多讀 imageHeaderMaxBytes，不下載整張圖片。
// 請求前、重新導向後與最終網址都必須屬於核准的圖片主機；只接受 JPEG、PNG、GIF、WebP，
// 且寬、高與總像素都不得超過上限。任何一項不符都回傳錯誤，呼叫端會略過這張照片。
func (p *NaverPhotoParser) fetchImageDimensions(ctx context.Context, rawURL string) (imageDimensions, error) {
	if err := validateRawURL(rawURL, p.imageHosts); err != nil {
		return imageDimensions{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return imageDimensions{}, errUnsafeDestination
	}
	// 只列出 Go 能解碼的格式；AVIF 沒有純 Go 解碼器，所以不列入。
	request.Header.Set("Accept", "image/jpeg,image/png,image/gif,image/webp")
	request.Header.Set("User-Agent", parserUserAgent)
	response, err := p.imageClient.Do(request)
	if err != nil {
		if errors.Is(err, errUnsafeDestination) || errors.Is(err, errRedirectLimit) {
			return imageDimensions{}, errUnsafeDestination
		}
		return imageDimensions{}, err
	}
	defer response.Body.Close()
	finalURL := response.Request.URL
	if finalURL == nil {
		finalURL = request.URL
	}
	if validateFetchURL(finalURL, p.imageHosts) != nil {
		return imageDimensions{}, errUnsafeDestination
	}
	if response.StatusCode != http.StatusOK {
		return imageDimensions{}, errors.New("圖片來源無法讀取")
	}
	config, format, err := stdimage.DecodeConfig(io.LimitReader(response.Body, imageHeaderMaxBytes))
	if err != nil || !supportedImageFormat(format) || config.Width <= 0 || config.Height <= 0 || config.Width > maxImageWidth || config.Height > maxImageHeight || pixelArea(config.Width, config.Height) > maxImagePixels {
		return imageDimensions{}, errors.New("圖片尺寸無法驗證")
	}
	return imageDimensions{width: config.Width, height: config.Height, final: cloneURL(finalURL)}, nil
}

// supportedImageFormat 判斷圖片格式是否在支援清單內。AVIF 沒有純 Go 解碼器，所以不支援。
func supportedImageFormat(format string) bool {
	return format == "jpeg" || format == "png" || format == "gif" || format == "webp"
}

// pixelArea 回傳寬乘高的像素數，用 int64 計算，避免大圖相乘時溢位。
func pixelArea(width, height int) int64 {
	return int64(width) * int64(height)
}

// w3840Candidate 依來源網址產生高畫質版本的網址：把 type 參數（例如 w400）換成 w3840。
// 來源沒有恰好一個符合 w<數字> 格式的 type 參數時回傳 false；來源本身已是 w3840 時回傳原網址。
func w3840Candidate(source string) (string, bool) {
	parsed, err := url.Parse(source)
	if err != nil {
		return "", false
	}
	values, err := url.ParseQuery(parsed.RawQuery)
	if err != nil || len(values["type"]) != 1 || !imageWidthPattern.MatchString(values.Get("type")) {
		return "", false
	}
	if values.Get("type") == "w3840" {
		return source, true
	}
	values.Set("type", "w3840")
	parsed.RawQuery = values.Encode()
	return parsed.String(), true
}

// sameImageVariant 確認兩個網址只差在 type 參數：兩者都是 HTTPS、主機與路徑相同，
// 來源與候選的 type 各恰有一個、候選的 type 是 w3840，其餘查詢參數完全一致。
// 用來確認高畫質版本和原始來源是同一張圖。
func sameImageVariant(source, candidate *url.URL) bool {
	if source == nil || candidate == nil || source.Scheme != "https" || candidate.Scheme != "https" ||
		!strings.EqualFold(source.Hostname(), candidate.Hostname()) || source.EscapedPath() != candidate.EscapedPath() {
		return false
	}
	sourceQuery, sourceErr := url.ParseQuery(source.RawQuery)
	candidateQuery, candidateErr := url.ParseQuery(candidate.RawQuery)
	if sourceErr != nil || candidateErr != nil || len(sourceQuery["type"]) != 1 || len(candidateQuery["type"]) != 1 || candidateQuery.Get("type") != "w3840" {
		return false
	}
	sourceQuery.Del("type")
	candidateQuery.Del("type")
	if len(sourceQuery) != len(candidateQuery) {
		return false
	}
	for key, values := range sourceQuery {
		if !stringSlicesEqual(values, candidateQuery[key]) {
			return false
		}
	}
	return true
}
