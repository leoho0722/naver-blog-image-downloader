"""判斷瀏覽器讀到的是不是這篇文章：框架有沒有停在這篇文章，以及 Naver 有沒有說這篇文章不存在

為什麼要判斷：
看不到的文章（已刪除、不公開），Naver 會跳出一個提示視窗，再把文章所在的框架帶到同一個部落格的文章列表。
文章列表裡也有照片，不檢查的話，擷取會把別篇文章的照片當成這篇的結果。

文章不存在的證據有兩種，抽樣中各佔約一半，所以兩種都要看：
- 這篇文章的頁面（桌面版文章頁，或它內嵌的 /PostView.naver）回 HTTP 404。
- 頁面回 HTTP 200，但跳出 Naver 的刪除說明。
只憑「被帶到哪一頁」不算證據：登入頁、年齡確認頁這類導向也會離開文章，文章其實存在。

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
        """提示視窗的文字含有刪除說明時記下證據，並且不論內容都關閉視窗；一律不拋出例外"""
        try:
            if _DELETED_ARTICLE_NOTICE in dialog.message:
                self.article_missing = True
        except Exception:
            # 讀不到文字就當成沒有證據，下面仍要關閉視窗
            pass
        try:
            dialog.dismiss()
        except Exception:
            # 頁面或瀏覽器已經關閉，視窗也就不在了
            return
