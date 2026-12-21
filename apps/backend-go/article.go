package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

// 解析流程用到的名稱、時間與大小上限。這些上限都是安全邊界：
// 就算文章或圖片主機回傳異常內容，也不會讓解析佔用過多時間、記憶體或模型用量。
const (
	// articleHTMLMaxBytes 是單一文章頁面可讀取的大小上限（4 MiB）。
	articleHTMLMaxBytes = 4 << 20
	// deletedArticleNotice 是 Naver 在文章已刪除或網址已變更時，用來取代文章內容的刪除說明（意思是「文章已刪除或變更為其他頁面」）。
	// 這種頁面的狀態碼是 200，只能靠這句話辨認；不含句點，因為句點不影響意思。和 Python 的 article_page.py 是同一句，要一起改。
	deletedArticleNotice = "게시물이 삭제되었거나 다른 페이지로 변경되었습니다"
)

// 解析流程的固定錯誤與格式規則。錯誤文字可能會顯示給使用者（寫進任務結果），
// 所以一律是固定說明，不帶入網址、金鑰或遠端回應內容。
var (
	// errArticleRead 代表讀不到文章正文，或讀到的頁面不是預期的那一篇文章。
	errArticleRead = errors.New("無法讀取 Naver 文章正文，請稍後重試。")
	// errArticleNotFound 代表文章不存在：讀不到正文，而且 Naver 的回應說明這篇文章已被刪除、網址已變更，或部落格不存在。
	errArticleNotFound = errors.New("找不到這篇 Naver 文章，可能已被刪除，或網址有誤。")
)

// fetchedDocument 是讀回來的一份網頁：本文、Content-Type 標頭，以及跟隨重新導向後的最終網址。
type fetchedDocument struct {
	// body 是網頁本文的原始位元組，大小不超過 articleHTMLMaxBytes。
	body []byte
	// contentType 是回應的 Content-Type 標頭原文，解析 HTML 時用來判斷字元編碼。
	contentType string
	// finalURL 是跟隨重新導向後的最終網址，已確認屬於核准主機。
	finalURL *url.URL
}

// articleCandidates 是讀文章階段的結果：文章裡來自核准圖片主機的候選照片。
type articleCandidates struct {
	// candidates 是依文章順序排列的候選照片，編號從 1 起算；文章讀到了卻沒有任何候選時是空清單（不是 nil）。
	candidates imageCandidates
	// overLimit 為 true 代表候選數量超過 maxImageCandidates。candidates 仍是完整清單，
	// 但這種文章不會交給模型，改用 SmartEditor 圖片規則挑選。
	overLimit bool
}

// readArticleCandidates 取得文章裡的候選照片。先讀桌面版文章頁；找到內嵌的 mainFrame 時改讀該頁面；
// 桌面版讀不到、mainFrame 有問題或找不到正文時，再改讀手機版。
// 每一份頁面（含重新導向後的最終網址）都必須屬於同一篇文章（expected），否則不採用，
// 避免把別篇文章當成這一篇；桌面版最終網址屬於其他文章時直接失敗，不再改讀手機版。
// 讀不到文章正文時回傳 errArticleRead；途中看到文章不存在的證據時改回 errArticleNotFound。
// 證據是桌面版、mainFrame 或手機版對這篇文章回 404，或頁面含有刪除說明，只在讀不到正文時才有作用，不改變讀取的順序與次數。
// 頁面已讀到但無法解析時回傳 errImageVerification。
func (p *NaverPhotoParser) readArticleCandidates(ctx context.Context, canonicalURL string, expected postIdentity) (articleCandidates, error) {
	desktop, desktopErr := p.fetchDocument(ctx, p.articleClient, approvedArticleHosts, canonicalURL)
	// articleMissing 記下途中有沒有看到文章不存在的證據，讀不到正文時才使用。
	articleMissing := isMissingArticleResponse(desktopErr, expected)
	if desktopErr == nil {
		// 桌面版最終網址不是同一篇文章時直接失敗，
		// 不改讀手機版，避免把別的頁面當成這篇文章。
		if !samePostURL(desktop.finalURL, expected) {
			return articleCandidates{}, errArticleRead
		}
		doc, err := parseHTMLDocument(desktop.body, desktop.contentType)
		if err == nil {
			articleMissing = articleMissing || hasDeletedArticleNotice(doc)
			frameURL, hasFrame, frameErr := findMatchingMainFrame(doc, desktop.finalURL, expected)
			// mainFrame 缺少來源、重複或指向其他文章時，不信任這份桌面版頁面，
			// 直接往下改讀手機版；手機版仍須通過同一篇文章的檢查。
			if frameErr == nil {
				if hasFrame {
					frame, frameFetchErr := p.fetchDocument(ctx, p.articleClient, approvedArticleHosts, frameURL.String())
					articleMissing = articleMissing || isMissingArticleResponse(frameFetchErr, expected)
					if frameFetchErr == nil && samePostURL(frame.finalURL, expected) {
						article, readable, hasDeletedNotice, parseErr := p.candidatesFromPage(frame)
						if parseErr != nil {
							return articleCandidates{}, errImageVerification
						}
						if readable {
							return article, nil
						}
						articleMissing = articleMissing || hasDeletedNotice
					}
				} else {
					// 桌面版頁面剛才已經解析成功，直接沿用同一份解析結果，不再解析一次。
					article, readable := candidatesFromDocument(doc, desktop.finalURL, p.imageHosts)
					if readable {
						return article, nil
					}
				}
			}
		}
	}

	mobileURL, err := mobileArticleURL(canonicalURL)
	if err != nil {
		return articleCandidates{}, errArticleRead
	}
	mobile, err := p.fetchDocument(ctx, p.articleClient, approvedArticleHosts, mobileURL)
	articleMissing = articleMissing || isMissingArticleResponse(err, expected)
	if err != nil || !samePostURL(mobile.finalURL, expected) {
		return articleCandidates{}, unreadableArticleError(articleMissing)
	}
	article, readable, hasDeletedNotice, err := p.candidatesFromPage(mobile)
	if err != nil {
		return articleCandidates{}, errImageVerification
	}
	if !readable {
		return articleCandidates{}, unreadableArticleError(articleMissing || hasDeletedNotice)
	}
	return article, nil
}

// unreadableArticleError 回傳讀不到正文時的錯誤：途中看到文章不存在的證據時是 errArticleNotFound，否則是 errArticleRead。
func unreadableArticleError(articleMissing bool) error {
	if articleMissing {
		return errArticleNotFound
	}
	return errArticleRead
}

// isMissingArticleResponse 判斷讀取文章頁的錯誤是不是「這篇文章回 404」：狀態碼是 404，而且最終網址仍是預期的那一篇。
// 轉到別篇文章或其他頁面之後的 404，說的不是這篇文章，不算。
func isMissingArticleResponse(fetchErr error, expected postIdentity) bool {
	var statusError *remoteStatusError
	return errors.As(fetchErr, &statusError) &&
		statusError.statusCode == http.StatusNotFound &&
		samePostURL(statusError.finalURL, expected)
}

// hasDeletedArticleNotice 判斷已解析的頁面有沒有 Naver 的刪除說明。Naver 把它放在 script 的 alert 裡，所以連 script 的文字也要看。
func hasDeletedArticleNotice(node *html.Node) bool {
	if node.Type == html.TextNode && strings.Contains(node.Data, deletedArticleNotice) {
		return true
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if hasDeletedArticleNotice(child) {
			return true
		}
	}
	return false
}

// candidatesFromPage 從一份文章頁面收集候選照片，第二個回傳值表示這份頁面是否讀到了文章正文，第三個表示有沒有 Naver 的刪除說明。
// 頁面只解析一次，之後的收集與判斷由 candidatesFromDocument 沿用同一份解析結果。頁面無法解析時回傳錯誤。
func (p *NaverPhotoParser) candidatesFromPage(page fetchedDocument) (articleCandidates, bool, bool, error) {
	doc, err := parseHTMLDocument(page.body, page.contentType)
	if err != nil {
		return articleCandidates{}, false, false, err
	}
	article, readable := candidatesFromDocument(doc, page.finalURL, p.imageHosts)
	return article, readable, hasDeletedArticleNotice(doc), nil
}

// candidatesFromDocument 從已解析好的文章頁面（finalURL 是它跟隨重新導向後的最終網址）收集候選照片，
// 第二個回傳值表示這份頁面是否讀到了文章正文：
// 有任何候選就證明讀到了正文；沒有候選時，要正文區（SmartEditor 的 se-main-container）裡確實有可讀文字或圖片才算讀到，
// 否則回傳 false，讓呼叫端改讀其他頁面，避免把讀不到的頁面當成「沒有正文照片」。
// 候選超過 maxImageCandidates 張時（剛好 200 張不算超過），仍回傳完整清單並標記 overLimit，由呼叫端決定改用規則。
// 收集候選與讀得到正文的判斷共用同一份解析結果，不會重新解析頁面。
func candidatesFromDocument(doc *html.Node, finalURL *url.URL, imageHosts hostSet) (articleCandidates, bool) {
	candidates := collectImageCandidates(doc, finalURL, imageHosts)
	if len(candidates) > 0 {
		return articleCandidates{candidates: candidates, overLimit: len(candidates) > maxImageCandidates}, true
	}
	if !hasReadableArticleBody(doc) {
		return articleCandidates{}, false
	}
	return articleCandidates{candidates: imageCandidates{}}, true
}

// hasReadableArticleBody 判斷已解析的頁面是否讀到了文章正文：SmartEditor 的正文區（se-main-container）裡，
// 要有使用者看得到的可讀文字或圖片。隱藏的內容與 script、style 等非正文內容不算，空的正文區也不算。
// 只有在頁面沒有任何候選照片時才需要用它，用來分辨「文章沒有正文照片」與「根本沒讀到文章」；
// 它直接使用收集候選時解析好的節點，不會再解析一次頁面。
func hasReadableArticleBody(doc *html.Node) bool {
	var walk func(node *html.Node, insideBody bool) bool
	walk = func(node *html.Node, insideBody bool) bool {
		if node.Type == html.ElementNode && (isHiddenHTMLContent(node) || isNonReadableHTMLContent(node)) {
			return false
		}
		if node.Type == html.ElementNode && hasClass(node, smartEditorMainContainerClass) {
			insideBody = true
		}
		if insideBody {
			if node.Type == html.TextNode && containsReadableText(node.Data) {
				return true
			}
			if node.Type == html.ElementNode && strings.EqualFold(node.Data, "img") {
				return true
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if walk(child, insideBody) {
				return true
			}
		}
		return false
	}
	return walk(doc, false)
}

// mobileArticleURL 把 blog.naver.com 的文章網址換成 m.blog.naver.com 的手機版網址；
// 不是 blog.naver.com 的網址會回傳錯誤。
func mobileArticleURL(canonicalURL string) (string, error) {
	parsed, err := url.Parse(canonicalURL)
	if err != nil || parsed.Hostname() != "blog.naver.com" {
		return "", errArticleRead
	}
	parsed.Host = "m.blog.naver.com"
	return parsed.String(), nil
}

// fetchDocument 以指定的用戶端與允許主機讀取一份網頁，大小上限為 articleHTMLMaxBytes。
func (p *NaverPhotoParser) fetchDocument(ctx context.Context, client *http.Client, allowed hostSet, rawURL string) (fetchedDocument, error) {
	body, finalURL, contentType, err := fetchBoundedResponse(ctx, client, allowed, rawURL, articleHTMLMaxBytes, true)
	if err != nil {
		return fetchedDocument{}, err
	}
	return fetchedDocument{body: body, contentType: contentType, finalURL: finalURL}, nil
}

// parseHTMLDocument 依 Content-Type（必要時也看頁面內容）判斷字元編碼並轉成 UTF-8，再解析 HTML。
func parseHTMLDocument(body []byte, contentType string) (*html.Node, error) {
	reader, err := charset.NewReader(bytes.NewReader(body), contentType)
	if err != nil {
		return nil, err
	}
	return html.Parse(reader)
}

// findMatchingMainFrame 在桌面版頁面中找出 id 或 name 為 mainFrame 的 iframe，回傳它指向的文章頁面網址。
// 沒有 mainFrame 時回傳 (nil, false, nil)；mainFrame 重複、缺少 src、不是核准主機上的 /PostView.naver，
// 或指向其他文章時回傳錯誤，呼叫端會因此不信任這份桌面版頁面。
func findMatchingMainFrame(doc *html.Node, base *url.URL, expected postIdentity) (*url.URL, bool, error) {
	var frame *url.URL
	var walk func(*html.Node) error
	walk = func(node *html.Node) error {
		if node.Type == html.ElementNode && node.Data == "iframe" &&
			(hasAttribute(node, "id", "mainFrame") || hasAttribute(node, "name", "mainFrame")) {
			if frame != nil {
				return errArticleRead
			}
			src := strings.TrimSpace(attributeValue(node, "src"))
			if src == "" {
				return errArticleRead
			}
			reference, err := url.Parse(src)
			if err != nil {
				return errArticleRead
			}
			target := base.ResolveReference(reference)
			target.Fragment = ""
			if validateFetchURL(target, approvedArticleHosts) != nil || target.Path != "/PostView.naver" || !samePostURL(target, expected) {
				return errArticleRead
			}
			frame = target
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if err := walk(child); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(doc); err != nil {
		return nil, false, err
	}
	return frame, frame != nil, nil
}

// postIdentity 是一篇文章的識別資料：部落格 ID 與文章編號（logNo），用來確認讀到的頁面是同一篇文章。
type postIdentity struct {
	// blogID 是部落格 ID，格式符合 blogIDPattern。
	blogID string
	// logNo 是文章編號，格式符合 postIDPattern，而且不會全為 0。
	logNo string
}

// articleIdentityFromString 從網址字串取出文章識別資料；網址無法解析或格式不符時，第二個回傳值為 false。
func articleIdentityFromString(rawURL string) (postIdentity, bool) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return postIdentity{}, false
	}
	return articleIdentityFromURL(parsed)
}

// articleIdentityFromURL 從文章網址取出識別資料，判斷規則與提交入口完全相同，直接呼叫 http.go 的 postIdentityFromArticleURL，
// 支援提交入口接受的四種單篇文章寫法：
// /<blogId>/<logNo>、/PostView.naver?blogId=...&logNo=...、/PostView.nhn?blogId=...&logNo=...，
// 以及 /<blogId>?logNo=...（其他查詢參數忽略）。
// 欄位格式必須符合 blogIDPattern 與 postIDPattern，且文章編號不可全為 0；路徑不得含 %2F、%5C 或反斜線。
// 網址是 nil 或不符合任何一種寫法時回傳 false，不回報具體原因。
// 這裡只看路徑與查詢，不檢查主機：呼叫端自己確認網址來自核准的主機
// (讀文章時由 validateFetchURL 把關；內嵌的 mainFrame 另外要求路徑完全是 /PostView.naver，見 findMatchingMainFrame)。
func articleIdentityFromURL(parsed *url.URL) (postIdentity, bool) {
	if parsed == nil {
		return postIdentity{}, false
	}
	identity, err := postIdentityFromArticleURL(parsed)
	if err != nil {
		return postIdentity{}, false
	}
	return identity, true
}

// samePostURL 判斷網址是否指向預期的那一篇文章。
func samePostURL(parsed *url.URL, expected postIdentity) bool {
	identity, ok := articleIdentityFromURL(parsed)
	return ok && identity == expected
}

// hasAttribute 判斷節點的指定屬性值是否等於 value（不分大小寫，忽略前後空白）。
func hasAttribute(node *html.Node, name, value string) bool {
	return strings.EqualFold(strings.TrimSpace(attributeValue(node, name)), value)
}

// attributeValue 回傳節點指定屬性的值（屬性名稱不分大小寫），沒有這個屬性時回傳空字串。
func attributeValue(node *html.Node, name string) string {
	for _, attribute := range node.Attr {
		if strings.EqualFold(attribute.Key, name) {
			return attribute.Val
		}
	}
	return ""
}

// hasClass 判斷節點的 class 屬性是否包含指定的 class 名稱（以空白分隔，比對整個名稱）。
func hasClass(node *html.Node, expected string) bool {
	for _, attribute := range node.Attr {
		if !strings.EqualFold(attribute.Key, "class") {
			continue
		}
		for _, className := range strings.Fields(attribute.Val) {
			if className == expected {
				return true
			}
		}
	}
	return false
}

// isHiddenHTMLContent 判斷節點是否被標示為隱藏：有 hidden 屬性、aria-hidden 為 true，
// 或行內樣式含 display:none、visibility:hidden。隱藏的內容不算文章正文。
func isHiddenHTMLContent(node *html.Node) bool {
	if hasHTMLAttribute(node, "hidden") || strings.EqualFold(strings.TrimSpace(attributeValue(node, "aria-hidden")), "true") {
		return true
	}
	style := strings.ToLower(strings.Join(strings.Fields(attributeValue(node, "style")), ""))
	return strings.Contains(style, "display:none") || strings.Contains(style, "visibility:hidden")
}

// hasHTMLAttribute 判斷節點是否有指定的屬性，不論屬性有沒有值。
func hasHTMLAttribute(node *html.Node, name string) bool {
	for _, attribute := range node.Attr {
		if strings.EqualFold(attribute.Key, name) {
			return true
		}
	}
	return false
}

// isNonReadableHTMLContent 判斷節點是不是 script、style、template、noscript，這些不是使用者看得到的正文。
func isNonReadableHTMLContent(node *html.Node) bool {
	switch strings.ToLower(node.Data) {
	case "script", "style", "template", "noscript":
		return true
	default:
		return false
	}
}

// containsReadableText 判斷字串是否含有任何文字或數字，只有空白或標點不算可讀正文。
func containsReadableText(value string) bool {
	for _, character := range value {
		if unicode.IsLetter(character) || unicode.IsNumber(character) {
			return true
		}
	}
	return false
}
