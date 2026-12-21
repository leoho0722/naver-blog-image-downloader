"""判斷瀏覽器讀到的是不是這篇文章：框架有沒有停在這篇文章，以及 Naver 有沒有說這篇文章不存在

為什麼要判斷：
看不到的文章（已刪除、不公開），Naver 會跳出一個提示視窗，再把文章所在的框架帶到同一個部落格的文章列表。
文章列表裡也有照片，不檢查的話，擷取會把別篇文章的照片當成這篇的結果。

文章不存在的證據有兩種，抽樣中各佔約一半，所以兩種都要看：
- 這篇文章的頁面（桌面版文章頁，或它內嵌的 /PostView.naver）回 HTTP 404。
- 頁面回 HTTP 200，但跳出 Naver 的刪除說明，而且讀圖片的框架已經離開這篇文章，或內容就是刪除說明。
只憑「被帶到哪一頁」不算證據：登入頁、年齡確認頁這類導向也會離開文章，文章其實存在。
只憑「跳出刪除說明」也不算：Playwright 分不出提示視窗是哪個框架跳的，可能是文章裡嵌入的另一篇已刪除的文章。

只匯入標準函式庫與 blog_url，不匯入 playwright，測試可以直接用表格驗證。
"""

from typing import Any

from blog_url import normalize_blog_url

# Naver 對已刪除或網址已變更的文章跳出的說明（意思是「文章已刪除或變更為其他頁面」），不含結尾的句點。
# Naver 改掉這句話時，這類文章會改以「無法讀取這篇文章」結束，不會回傳錯的照片。和 Go 的 deletedArticleNotice 是同一句，要一起改
_DELETED_ARTICLE_NOTICE = "게시물이 삭제되었거나 다른 페이지로 변경되었습니다"


def is_article_url(url: str, blog_url: str) -> bool:
    """判斷網址是不是這篇文章：桌面版、內嵌的 /PostView.naver 與手機版的寫法都算

    Args:
        url (str): 要判斷的網址，例如框架目前的網址
        blog_url (str): 這篇文章的正規網址，由 normalize_blog_url 回傳

    Returns:
        bool: 是同一篇文章時為 True
    """
    return normalize_blog_url(url) == blog_url


class MissingArticleDetector:
    """看著一次擷取裡 Naver 的回應與提示視窗，記下有沒有「這篇文章不存在」的證據"""

    def __init__(self, blog_url: str):
        """建立還沒有任何證據的狀態

        Args:
            blog_url (str): 這篇文章的正規網址，由 normalize_blog_url 回傳
        """
        # 這篇文章的正規網址，用來分辨回應屬於這篇文章，還是頁面裡的其他東西
        self._blog_url = blog_url
        # 有沒有跳出過刪除說明；還不知道說的是不是這篇文章，由 examine 判斷
        self._deleted_notice_shown = False
        # 有沒有文章不存在的證據；一旦有了就不會再變回 False
        self.article_missing = False

    def watch(self, context: Any, page: Any):
        """開始觀察：在開啟文章之前呼叫一次

        呼叫之後，頁面跳出的提示視窗都由這裡關閉：Playwright 只在沒有人處理時才會自動關閉，沒關閉的視窗會讓頁面停住。

        Args:
            context: 文章頁面所在的 Playwright 瀏覽器環境（BrowserContext）
            page: 用來開啟文章的 Playwright 頁面（Page）
        """
        context.on("response", self._record_response)
        page.on("dialog", self._read_and_close_dialog)

    def _record_response(self, response: Any):
        """這篇文章的頁面回 HTTP 404 時記下證據；處理函式的例外會從當下的瀏覽器操作往外拋，所以一律不拋出例外"""
        try:
            if (
                response.status == 404
                and response.request.is_navigation_request()
                and is_article_url(response.url, self._blog_url)
            ):
                self.article_missing = True
        except Exception:
            # 讀不到這個回應就當成沒有證據，不影響擷取
            return

    def _read_and_close_dialog(self, dialog: Any):
        """記下提示視窗的文字是不是刪除說明，並且不論內容都關閉視窗；一律不拋出例外"""
        try:
            if _DELETED_ARTICLE_NOTICE in dialog.message:
                self._deleted_notice_shown = True
        except Exception:
            # 讀不到文字就當成沒有證據，下面仍要關閉視窗
            pass
        try:
            dialog.dismiss()
        except Exception:
            # 頁面或瀏覽器已經關閉，視窗也就不在了
            return

    def examine(self, frame: Any):
        """跳出過刪除說明時，看讀圖片的框架來判斷它說的是不是這篇文章，是就記下證據；讀 article_missing 之前呼叫，不拋出例外

        Naver 關閉說明之後會把框架帶走，所以框架已經離開這篇文章就算；還沒帶走時，框架的內容就是那段說明，也算。
        框架仍是這篇文章的正文時不算，那段說明來自別的框架。

        Args:
            frame: 讀圖片的 Playwright 框架（Frame），沒有 mainFrame 時是頁面本身（Page）
        """
        if not self._deleted_notice_shown:
            return
        try:
            # 還沒載入任何頁面的框架（about:blank）不算離開
            left_article = frame.url.startswith("http") and not is_article_url(frame.url, self._blog_url)
            if left_article or _DELETED_ARTICLE_NOTICE in frame.content():
                self.article_missing = True
        except Exception:
            # 框架正在換頁，讀不到內容：先當成沒有證據，擷取的下一步會再看一次
            return
