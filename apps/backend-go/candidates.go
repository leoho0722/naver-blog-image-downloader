package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// 收集候選圖片時用到的數量與字數上限。這些上限讓交給模型的資料大小有明確邊界，
// 就算文章的圖片特別多、說明文字特別長，也不會讓模型用量失控。
const (
	// maxImageCandidates 是一篇文章最多可交給模型判斷的候選圖片數量（200 張）。
	// 收集時不限制數量，永遠取得完整清單；候選張數超過這個數字時，由呼叫端（candidatesFromDocument）以張數判斷，
	// 剛好 200 張不算超過，201 張才算；超過之後要怎麼處理（例如改用規則）也由呼叫端決定。
	maxImageCandidates = 200
	// candidateSnippetMaxRunes 是每個候選「前文」與「後文」片段的字數上限（80 字）。
	// 以字元計算，不是位元組，所以中文、韓文不會被切到一半。
	candidateSnippetMaxRunes = 80
	// candidateTextMaxRunes 是圖片的 alt、說明文字、檔名，以及交給模型的 class 的字數上限（200 字），避免單一欄位過長。
	candidateTextMaxRunes = 200
)

// SmartEditor（Naver 新版編輯器）輸出的 class 名稱。
const (
	// smartEditorMainContainerClass 是 SmartEditor 文章正文區的 class。正文區以外（標題封面、作者頭像、推薦文章等）不算正文。
	smartEditorMainContainerClass = "se-main-container"
	// smartEditorImageClass 是 SmartEditor 正文照片的 class；SmartEditor 圖片規則只認有這個 class 的圖片。
	smartEditorImageClass = "se-image-resource"
	// smartEditorComponentClass 是 SmartEditor 每個內容模組最外層都有的 class，模組類型的 class（例如 se-image）緊接在它後面。
	smartEditorComponentClass = "se-component"
	// smartEditorLayoutClassPrefix 是 SmartEditor 版面 class 的開頭（例如 se-l-default），它不是模組類型。
	smartEditorLayoutClassPrefix = "se-l-"
	// smartEditorCaptionClass 是照片說明文字所在元素的 class。
	smartEditorCaptionClass = "se-caption"
	// smartEditorImageGroupItemClass 是多張並排圖片（se-imageGroup）裡每一格的 class。
	smartEditorImageGroupItemClass = "se-imageGroup-item"
)

// errCandidateEncoding 代表無法把候選圖片整理成交給模型的文字。
var errCandidateEncoding = errors.New("無法產生交給 AI 的候選圖片清單。")

// imageCandidate 是文章裡一張「可能是正文照片」的圖片，帶有讓模型判斷用的文字特徵。
// 只有來自核准圖片主機的 HTTPS 圖片才會成為候選；其他圖片不會出現，也不會被請求。
type imageCandidate struct {
	// id 是候選編號，依圖片在文章中的出現順序從 1 起算；模型只用這個編號回報挑選結果。
	id int
	// sourceURL 是已正規化、屬於核准圖片主機的 HTTPS 網址。它只給 Go 之後驗證用，不會原樣交給模型。
	sourceURL string
	// module 是圖片所屬的 SmartEditor 模組類型，例如 se-image、se-imageGroup；找不到所屬模組（例如舊版編輯器）時是空字串。
	module string
	// class 是 img 元素的 class（空白已整理成單一空格）。保留完整內容，SmartEditor 圖片規則才能比對完整的 class 名稱。
	class string
	// alt 是 img 的 alt 文字（空白已整理，最多 candidateTextMaxRunes 字），沒有時是空字串。
	alt string
	// caption 是同一個模組內的照片說明文字（最多 candidateTextMaxRunes 字），沒有時是空字串。
	caption string
	// before 是圖片前面最近的可讀文字（空白已整理，最多 candidateSnippetMaxRunes 字），沒有時是空字串。
	before string
	// after 是圖片後面最近的可讀文字（空白已整理，最多 candidateSnippetMaxRunes 字），沒有時是空字串。
	after string
	// width 是頁面標示的圖片寬度（像素），來自 data-width 或 width 屬性；沒有標示時是 0。
	width int
	// height 是頁面標示的圖片高度（像素），來自 data-height 或 height 屬性；沒有標示時是 0。
	height int
	// inBody 代表圖片位於 SmartEditor 正文區（se-main-container）之內。沒有正文區的頁面，每張候選都是 false。
	inBody bool
}

// imageCandidates 是一篇文章依出現順序排列的候選圖片，編號從 1 起算且連續。
type imageCandidates []imageCandidate

// collectImageCandidates 走訪已解析好的文章頁面，依出現順序收集全部候選圖片，不限制數量。
// 頁面有 SmartEditor 正文區（se-main-container）時，只收正文區內核准圖片主機的 img（不限 se-image-resource）；
// 沒有正文區時（例如舊版編輯器），改收整頁核准圖片主機的 img。兩種情況都會略過隱藏的內容與 script、style 等非正文內容。
// 圖片來源先取 data-lazy-src，沒有再取 src；來源缺少、非 HTTPS 或主機未核准的圖片不成為候選，也不會被請求。
// 同一個正規化網址重複引用時只保留第一個。
// 沒有任何候選時回傳空清單（不是 nil）。
//
// 呼叫端先用 parseHTMLDocument 把文章解析成節點再傳進來，所以同一份文章只會解析一次，
// 同一個節點之後還可以拿去判斷頁面是否讀得到正文（見 hasReadableArticleBody）。
// 候選是否超過 maxImageCandidates，由呼叫端看回傳清單的張數決定。
func collectImageCandidates(doc *html.Node, articleURL *url.URL, imageHosts hostSet) imageCandidates {
	scan := &candidateScan{
		articleURL: articleURL,
		imageHosts: imageHosts,
		bodyOnly:   hasMainContainer(doc),
		seen:       make(map[string]struct{}),
		candidates: imageCandidates{},
	}
	scan.walk(doc, false)
	return scan.finish()
}

// selectBySmartEditorRule 是 SmartEditor 圖片規則：選出位於正文區、且 img 的 class 含 se-image-resource 的候選，
// 回傳它們的編號，次序與文章中的出現順序相同。沒有任何候選符合時回傳空清單（不是 nil）。
// 沒有正文區的舊版頁面，所有候選的 inBody 都是 false，所以這條規則一張也選不到。
func selectBySmartEditorRule(candidates imageCandidates) []int {
	selected := []int{}
	for _, candidate := range candidates {
		if candidate.inBody && slices.Contains(strings.Fields(candidate.class), smartEditorImageClass) {
			selected = append(selected, candidate.id)
		}
	}
	return selected
}

// modelCandidate 是交給模型看的一張候選圖片，欄位全部是編號與文字特徵。
type modelCandidate struct {
	// ID 是候選編號，模型回報挑選結果時只能使用這些編號，對應 JSON 欄位 id。
	ID int `json:"id"`
	// InBody 代表圖片位於文章正文區，對應 JSON 欄位 in_body。
	InBody bool `json:"in_body"`
	// Module 是圖片所屬的 SmartEditor 模組類型，沒有時省略，對應 JSON 欄位 module。
	Module string `json:"module,omitempty"`
	// Class 是 img 的 class，沒有時省略，對應 JSON 欄位 class。
	Class string `json:"class,omitempty"`
	// Width 是頁面標示的圖片寬度，沒有標示時省略，對應 JSON 欄位 width。
	Width int `json:"width,omitempty"`
	// Height 是頁面標示的圖片高度，沒有標示時省略，對應 JSON 欄位 height。
	Height int `json:"height,omitempty"`
	// Host 是圖片來源的主機名稱，對應 JSON 欄位 host。
	Host string `json:"host,omitempty"`
	// File 是圖片網址路徑最後一段的檔名（已解碼），對應 JSON 欄位 file。
	File string `json:"file,omitempty"`
	// Alt 是 img 的 alt 文字，沒有時省略，對應 JSON 欄位 alt。
	Alt string `json:"alt,omitempty"`
	// Caption 是照片說明文字，沒有時省略，對應 JSON 欄位 caption。
	Caption string `json:"caption,omitempty"`
	// Before 是圖片前面最近的可讀文字，沒有時省略，對應 JSON 欄位 before。
	Before string `json:"before,omitempty"`
	// After 是圖片後面最近的可讀文字，沒有時省略，對應 JSON 欄位 after。
	After string `json:"after,omitempty"`
}

// formatCandidatesForModel 把候選圖片整理成交給模型看的文字：每張候選一行 JSON（JSON Lines），依編號順序排列，
// 沒有候選時回傳空字串。模型能看到的只有編號與文字特徵，不含完整網址，也沒有任何要模型自行連線的指示。
//
// 取捨：網址只放主機名稱與檔名（host、file），不放完整網址。完整網址含很長的雜湊路徑與查詢參數，
// 對判斷是不是正文照片沒有幫助，只會多花 token，也可能誘使模型試圖自己存取；檔名（例如 photo_3.jpg）則常帶有線索。
// 文章裡的文字一律當作 JSON 字串資料放入，其中的引號、換行都會被跳脫，不會變成額外的指示。
// 同樣為了控制用量，class、alt、說明文字與檔名各自最多 candidateTextMaxRunes 字。
func formatCandidatesForModel(candidates imageCandidates) (string, error) {
	var output bytes.Buffer
	encoder := json.NewEncoder(&output)
	// 不把 < > & 跳脫成 < 之類的寫法，讓模型直接讀到原本的文字。
	encoder.SetEscapeHTML(false)
	for _, candidate := range candidates {
		host, file := candidateHostAndFile(candidate.sourceURL)
		entry := modelCandidate{
			ID:      candidate.id,
			InBody:  candidate.inBody,
			Module:  candidate.module,
			Class:   firstRunes(candidate.class, candidateTextMaxRunes),
			Width:   candidate.width,
			Height:  candidate.height,
			Host:    host,
			File:    firstRunes(file, candidateTextMaxRunes),
			Alt:     candidate.alt,
			Caption: candidate.caption,
			Before:  candidate.before,
			After:   candidate.after,
		}
		if err := encoder.Encode(entry); err != nil {
			return "", errCandidateEncoding
		}
	}
	return strings.TrimSuffix(output.String(), "\n"), nil
}

// candidateHostAndFile 從圖片網址取出主機名稱與路徑最後一段的檔名（已解碼）。網址無法解析時兩者都回傳空字串。
func candidateHostAndFile(rawURL string) (string, string) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", ""
	}
	file := path.Base(parsed.Path)
	if file == "/" || file == "." {
		file = ""
	}
	return parsed.Hostname(), file
}

// textFlow 把走訪網頁時遇到的文字接成一段整理過的連續文字：
// 同一個段落內的文字直接相連，段落或區塊之間用單一空格隔開，多餘的空白一律合併。
type textFlow struct {
	// builder 是目前已接好的整理後文字。
	builder strings.Builder
	// pendingSpace 代表下一段文字開頭要補一個空格。空格不會馬上寫入，所以整理後的文字結尾不會有多餘空白。
	pendingSpace bool
}

// addText 把一段網頁文字接在後面。只有空白、標點或零寬字元（沒有任何文字或數字）的內容不算可讀文字，只當作分隔。
func (f *textFlow) addText(data string) {
	if !containsReadableText(data) {
		f.pendingSpace = true
		return
	}
	first, _ := utf8.DecodeRuneInString(data)
	last, _ := utf8.DecodeLastRuneInString(data)
	if unicode.IsSpace(first) {
		f.pendingSpace = true
	}
	if f.pendingSpace && f.builder.Len() > 0 {
		f.builder.WriteByte(' ')
	}
	f.builder.WriteString(strings.Join(strings.Fields(data), " "))
	f.pendingSpace = unicode.IsSpace(last)
}

// breakText 標記一個區塊邊界（例如段落結束或換行），後面接上的文字會與前面隔開。
func (f *textFlow) breakText() {
	f.pendingSpace = true
}

// length 回傳目前已接好的文字長度（位元組）。
func (f *textFlow) length() int {
	return f.builder.Len()
}

// text 回傳目前已接好的文字。
func (f *textFlow) text() string {
	return f.builder.String()
}

// candidateScan 是一次收集候選圖片時的走訪狀態。
type candidateScan struct {
	// articleURL 是文章網址，用來解析相對路徑的圖片來源。
	articleURL *url.URL
	// imageHosts 是允許的圖片主機清單，不在清單內的圖片不成為候選。
	imageHosts hostSet
	// bodyOnly 為 true 代表頁面有正文區，只收正文區內的圖片與文字；為 false 代表整頁都收（舊版編輯器）。
	bodyOnly bool
	// seen 是已收集的正規化網址，用來略過重複引用。
	seen map[string]struct{}
	// candidates 是已收集的候選，依出現順序排列，圖片前後文字還沒填入。
	candidates imageCandidates
	// offsets 與 candidates 一一對應，記錄每張圖片出現時，flow 已接好的文字長度，之後用它切出前後文字。
	offsets []int
	// flow 是範圍內（正文區，或整頁）依序接好的文字。
	flow textFlow
}

// inScope 判斷目前位置是否在收集範圍內：有正文區時必須在正文區內，沒有正文區時整頁都算。
func (s *candidateScan) inScope(insideBody bool) bool {
	return insideBody || !s.bodyOnly
}

// walk 依文件順序走訪節點。隱藏的內容、script、style、template、noscript 與 head 連同底下的子節點整段略過；
// 遇到正文區就把 insideBody 設為 true；遇到 img 時收集候選；範圍內的文字依序接進 flow。
func (s *candidateScan) walk(node *html.Node, insideBody bool) {
	if node.Type == html.TextNode {
		if s.inScope(insideBody) {
			s.flow.addText(node.Data)
		}
		return
	}
	if node.Type == html.ElementNode {
		if isHiddenHTMLContent(node) || isNonReadableHTMLContent(node) || strings.EqualFold(node.Data, "head") {
			return
		}
		if hasClass(node, smartEditorMainContainerClass) {
			insideBody = true
		}
		if strings.EqualFold(node.Data, "img") {
			// 圖片本身是文字的分界：它前面與後面的文字分開計算。
			s.flow.breakText()
			if s.inScope(insideBody) {
				s.addImage(node, insideBody)
			}
			return
		}
		if !isInlineElement(node.Data) {
			s.flow.breakText()
		}
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		s.walk(child, insideBody)
	}
	if node.Type == html.ElementNode && !isInlineElement(node.Data) {
		s.flow.breakText()
	}
}

// addImage 檢查一個 img 元素，符合條件時加入候選。
// 來源缺少、不是核准圖片主機上的 HTTPS 網址、或已收集過同一個正規化網址的圖片，都直接略過。
func (s *candidateScan) addImage(img *html.Node, insideBody bool) {
	source := strings.TrimSpace(attributeValue(img, "data-lazy-src"))
	if source == "" {
		source = strings.TrimSpace(attributeValue(img, "src"))
	}
	if source == "" {
		return
	}
	normalized, err := normalizeImageSource(source, s.articleURL, s.imageHosts)
	if err != nil {
		return
	}
	if _, duplicate := s.seen[normalized]; duplicate {
		return
	}
	s.seen[normalized] = struct{}{}

	module := ""
	caption := ""
	if component := nearestComponent(img); component != nil {
		module = smartEditorModuleType(component)
		caption = firstRunes(imageCaption(img, component), candidateTextMaxRunes)
	}
	s.candidates = append(s.candidates, imageCandidate{
		id:        len(s.candidates) + 1,
		sourceURL: normalized,
		module:    module,
		class:     collapseSpaces(attributeValue(img, "class")),
		alt:       firstRunes(collapseSpaces(attributeValue(img, "alt")), candidateTextMaxRunes),
		caption:   caption,
		width:     declaredDimension(img, "data-width", "width"),
		height:    declaredDimension(img, "data-height", "height"),
		inBody:    insideBody,
	})
	s.offsets = append(s.offsets, s.flow.length())
}

// finish 在走訪結束後，依每張圖片出現的位置，從整段文字切出它前面與後面最近的文字，填進候選並回傳。
// 切出來的文字先去掉開頭與結尾的空白再計算字數，所以 80 字全部是真正的文字，不會被分隔用的空格佔掉。
func (s *candidateScan) finish() imageCandidates {
	stream := s.flow.text()
	for index := range s.candidates {
		offset := s.offsets[index]
		s.candidates[index].before = lastRunes(strings.TrimSpace(stream[:offset]), candidateSnippetMaxRunes)
		s.candidates[index].after = firstRunes(strings.TrimSpace(stream[offset:]), candidateSnippetMaxRunes)
	}
	return s.candidates
}

// hasMainContainer 判斷頁面是否有（沒被隱藏的）SmartEditor 正文區。隱藏與非正文內容的判斷與收集圖片時一致。
func hasMainContainer(node *html.Node) bool {
	if node.Type == html.ElementNode {
		if isHiddenHTMLContent(node) || isNonReadableHTMLContent(node) {
			return false
		}
		if hasClass(node, smartEditorMainContainerClass) {
			return true
		}
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if hasMainContainer(child) {
			return true
		}
	}
	return false
}

// nearestComponent 往上找最近的 SmartEditor 內容模組（class 含 se-component）；找不到時回傳 nil。
func nearestComponent(node *html.Node) *html.Node {
	for ancestor := node.Parent; ancestor != nil; ancestor = ancestor.Parent {
		if ancestor.Type == html.ElementNode && hasClass(ancestor, smartEditorComponentClass) {
			return ancestor
		}
	}
	return nil
}

// smartEditorModuleType 回傳內容模組的類型，也就是 class 清單中 se-component 之外、第一個以 se- 開頭的名稱
// （版面 class se-l-* 不算），例如 se-image、se-imageGroup、se-text；沒有時回傳空字串。
func smartEditorModuleType(component *html.Node) string {
	for _, className := range strings.Fields(attributeValue(component, "class")) {
		if className == smartEditorComponentClass || strings.HasPrefix(className, smartEditorLayoutClassPrefix) {
			continue
		}
		if strings.HasPrefix(className, "se-") {
			return className
		}
	}
	return ""
}

// imageCaption 找出圖片的說明文字，沒有時回傳空字串。
// 圖片在多張並排的格子（se-imageGroup-item）裡時，先找該格自己的說明；找不到再找整個模組中不屬於任何格子的說明。
func imageCaption(img, component *html.Node) string {
	for ancestor := img.Parent; ancestor != nil && ancestor != component; ancestor = ancestor.Parent {
		if ancestor.Type == html.ElementNode && hasClass(ancestor, smartEditorImageGroupItemClass) {
			if caption := findCaption(ancestor, false); caption != nil {
				return visibleText(caption)
			}
			break
		}
	}
	if caption := findCaption(component, true); caption != nil {
		return visibleText(caption)
	}
	return ""
}

// findCaption 在 root 底下依文件順序找第一個說明文字元素（class 含 se-caption），找不到回傳 nil。
// skipGroupItems 為 true 時不進入多張並排的格子，避免拿到其他格子的說明。隱藏與非正文內容會被略過。
func findCaption(root *html.Node, skipGroupItems bool) *html.Node {
	for child := root.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.ElementNode || isHiddenHTMLContent(child) || isNonReadableHTMLContent(child) {
			continue
		}
		if hasClass(child, smartEditorCaptionClass) {
			return child
		}
		if skipGroupItems && hasClass(child, smartEditorImageGroupItemClass) {
			continue
		}
		if found := findCaption(child, skipGroupItems); found != nil {
			return found
		}
	}
	return nil
}

// visibleText 回傳節點底下使用者看得到的文字，空白已整理；隱藏的內容與 script、style 等非正文內容不會被計入。
func visibleText(node *html.Node) string {
	var flow textFlow
	var walk func(*html.Node)
	walk = func(current *html.Node) {
		if current.Type == html.TextNode {
			flow.addText(current.Data)
			return
		}
		if current.Type == html.ElementNode {
			if isHiddenHTMLContent(current) || isNonReadableHTMLContent(current) {
				return
			}
			if !isInlineElement(current.Data) {
				flow.breakText()
			}
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
		if current.Type == html.ElementNode && !isInlineElement(current.Data) {
			flow.breakText()
		}
	}
	walk(node)
	return flow.text()
}

// isInlineElement 判斷元素是否是行內元素（例如 span、b、a）。行內元素裡的文字與前後文字直接相連，
// 其他元素（段落、區塊、換行等）則會把前後文字分開。
func isInlineElement(name string) bool {
	switch strings.ToLower(name) {
	case "a", "abbr", "b", "bdi", "bdo", "big", "cite", "code", "del", "dfn", "em", "font", "i", "ins", "kbd",
		"label", "mark", "q", "s", "samp", "small", "span", "strike", "strong", "sub", "sup", "time", "tt", "u", "var", "wbr":
		return true
	default:
		return false
	}
}

// declaredDimension 依序讀取指定屬性中第一個合理的標示尺寸（正整數，可帶 px 結尾）；都沒有時回傳 0。
func declaredDimension(node *html.Node, names ...string) int {
	for _, name := range names {
		value := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(attributeValue(node, name))), "px")
		if number, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && number > 0 {
			return number
		}
	}
	return 0
}

// collapseSpaces 去掉前後空白，並把中間連續的空白（含換行）合併成單一空格。
func collapseSpaces(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

// firstRunes 回傳字串開頭最多 limit 個字元（不是位元組），並去掉前後空白。
func firstRunes(value string, limit int) string {
	end := 0
	for count := 0; count < limit && end < len(value); count++ {
		_, size := utf8.DecodeRuneInString(value[end:])
		end += size
	}
	return strings.TrimSpace(value[:end])
}

// lastRunes 回傳字串結尾最多 limit 個字元（不是位元組），並去掉前後空白。
func lastRunes(value string, limit int) string {
	start := len(value)
	for count := 0; count < limit && start > 0; count++ {
		_, size := utf8.DecodeLastRuneInString(value[:start])
		start -= size
	}
	return strings.TrimSpace(value[start:])
}
