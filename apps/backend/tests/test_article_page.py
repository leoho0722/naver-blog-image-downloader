"""判斷文章在不在、框架是不是仍停在這篇文章：驗證 extraction.article_page 這個模組自己的行為，不開瀏覽器

擷取函式怎麼使用這些判斷（結果、先後順序、不再等待）由 test_extraction_result.py 驗證，
Naver 的頁面實際上怎麼回應由 test_extraction_in_chromium.py 以真實的 Chromium 驗證。
"""

import types
import unittest
from typing import Any

import flow_wiring  # noqa: F401 — 先讓 flow_wiring 設好測試用的環境變數並載入後端，再匯入要測的模組
from browser_fakes import FakeDialog

from extraction.article_page import MissingArticleDetector, is_article_url

# 這次開啟的文章的正規網址
BLOG_URL = "https://blog.naver.com/user/1"
# Naver 對已刪除的文章跳出的說明，完整的一句（意思是「文章已刪除或變更為其他頁面。」）
DELETED_NOTICE = "게시물이 삭제되었거나 다른 페이지로 변경되었습니다."

# 是不是這篇文章的網址：網址、預期結果
ARTICLE_URL_CASES = (
    ("https://blog.naver.com/user/1", True),
    ("https://blog.naver.com/PostView.naver?blogId=user&logNo=1&redirect=Dlog", True),
    ("https://m.blog.naver.com/user/1", True),
    ("https://blog.naver.com/PostList.naver?blogId=user", False),
    ("https://blog.naver.com/user/2", False),
    ("https://blog.naver.com/other/1", False),
    ("https://section.blog.naver.com/", False),
    ("about:blank", False),
    ("chrome-error://chromewebdata/", False),
    ("", False),
)

# 頁面回應算不算文章不存在的證據：說明、網址、狀態碼、是不是導覽、預期結果
RESPONSE_CASES = (
    ("文章頁 404", "https://blog.naver.com/user/1", 404, True, True),
    ("內嵌的文章頁 404", "https://blog.naver.com/PostView.naver?blogId=user&logNo=1", 404, True, True),
    ("文章頁 200", "https://blog.naver.com/user/1", 200, True, False),
    ("文章頁 503", "https://blog.naver.com/user/1", 503, True, False),
    ("同一個部落格的另一篇文章 404", "https://blog.naver.com/user/2", 404, True, False),
    ("另一個部落格的文章 404", "https://blog.naver.com/other/1", 404, True, False),
    ("不是文章的頁面 404", "https://blog.naver.com/NVisitorgp4Ajax.naver?blogId=user", 404, True, False),
    ("網址是這篇文章，但不是載入文件", "https://blog.naver.com/user/1", 404, False, False),
)


# 跳出刪除說明之後，框架的樣子算不算文章不存在的證據：說明、框架的網址、框架的內容、預期結果
NOTICE_FRAME_CASES = (
    ("框架已經被帶到文章列表", "https://blog.naver.com/PostList.naver?blogId=user", "", True),
    ("框架已經被帶到部落格首頁", "https://section.blog.naver.com/", "", True),
    ("框架還在這篇文章，內容就是刪除說明", BLOG_URL, f'<script>alert("{DELETED_NOTICE}")</script>', True),
    ("框架還在這篇文章，內容是正文：說明來自文章裡嵌入的另一篇", BLOG_URL, "<p>正文</p>", False),
    ("框架還沒載入任何頁面", "about:blank", "", False),
)


def watched_detector() -> tuple[MissingArticleDetector, Any, Any]:
    """建立已經開始觀察的判斷物件，回傳它與兩個處理函式（收到回應、跳出提示視窗）"""
    handlers = {}
    target = types.SimpleNamespace(on=handlers.__setitem__)
    detector = MissingArticleDetector(BLOG_URL)
    detector.watch(target, target)
    return detector, handlers["response"], handlers["dialog"]


def page_response(url: str, status: int, is_navigation: bool = True) -> Any:
    """組出假的頁面回應"""
    request = types.SimpleNamespace(is_navigation_request=lambda: is_navigation)
    return types.SimpleNamespace(url=url, status=status, request=request)


def article_frame(url: str, content: str = "") -> Any:
    """組出假的框架：目前的網址與頁面內容"""
    return types.SimpleNamespace(url=url, content=lambda: content)


class BrokenDialog:
    """讀文字或關閉時都會拋出例外的提示視窗，模擬頁面已經關閉"""

    def __init__(self):
        """建立還沒被要求關閉的提示視窗"""
        # dismiss() 被呼叫的次數
        self.dismiss_count = 0

    @property
    def message(self) -> str:
        """讀文字時拋出例外"""
        raise RuntimeError("Target closed")

    def dismiss(self):
        """記下呼叫次數之後拋出例外"""
        self.dismiss_count += 1
        raise RuntimeError("Target closed")


class ArticlePageTest(unittest.TestCase):
    """框架是不是仍停在這篇文章，以及哪些訊號算文章不存在的證據"""

    def test_recognize_the_urls_of_the_same_article(self):
        """桌面版、內嵌的 PostView 與手機版都算同一篇文章；文章列表、別篇文章與錯誤頁都不算"""
        for url, expected in ARTICLE_URL_CASES:
            with self.subTest(url=url):
                self.assertIs(is_article_url(url, BLOG_URL), expected)

    def test_count_only_a_404_of_this_article_as_evidence(self):
        """只有這篇文章的文件回 404 才算證據；其他文章、其他頁面、其他狀態碼與子資源都不算"""
        for name, url, status, is_navigation, expected in RESPONSE_CASES:
            with self.subTest(name=name):
                detector, handle_response, _ = watched_detector()

                handle_response(page_response(url, status, is_navigation))

                self.assertIs(detector.article_missing, expected)

    def test_close_every_dialog_and_read_the_deleted_notice(self):
        """每個提示視窗都關閉一次；框架離開文章時，只有刪除說明算證據，不公開的說明與其他文字不算"""
        for message, expected in ((DELETED_NOTICE, True), ("비공개 글 입니다.", False), ("", False)):
            with self.subTest(message=message):
                detector, _, handle_dialog = watched_detector()
                dialog = FakeDialog(message)

                handle_dialog(dialog)
                self.assertFalse(detector.article_missing, "還沒看過框架之前，提示視窗不能單獨當成證據")
                detector.examine(article_frame("https://blog.naver.com/PostList.naver?blogId=user"))

                self.assertEqual(dialog.dismiss_count, 1)
                self.assertIs(detector.article_missing, expected)

    def test_count_the_notice_only_when_it_is_about_this_article(self):
        """提示視窗分不出是哪個框架跳的，所以要看讀圖片的框架：已經離開文章，或內容就是刪除說明，才算這篇文章的證據"""
        for name, url, content, expected in NOTICE_FRAME_CASES:
            with self.subTest(name=name):
                detector, _, handle_dialog = watched_detector()
                handle_dialog(FakeDialog(DELETED_NOTICE))

                detector.examine(article_frame(url, content))

                self.assertIs(detector.article_missing, expected)

    def test_ignore_the_frame_when_no_notice_was_shown(self):
        """沒有跳出過刪除說明時，框架離開文章不算證據：登入頁、年齡確認頁也會離開文章"""
        detector, _, _ = watched_detector()

        detector.examine(article_frame("https://nid.naver.com/nidlogin.login", DELETED_NOTICE))

        self.assertFalse(detector.article_missing)

    def test_keep_the_evidence_when_later_signals_are_normal(self):
        """已經有證據之後，再收到正常的回應或其他提示視窗，不會把判斷改回來"""
        detector, handle_response, handle_dialog = watched_detector()

        handle_response(page_response(BLOG_URL, 404))
        handle_response(page_response(BLOG_URL, 200))
        handle_dialog(FakeDialog("비공개 글 입니다."))

        self.assertTrue(detector.article_missing)

    def test_never_raise_from_a_handler(self):
        """讀取回應或提示視窗時的例外不往外拋，仍然嘗試關閉視窗，也不當成證據"""
        detector, handle_response, handle_dialog = watched_detector()
        dialog = BrokenDialog()

        handle_response(types.SimpleNamespace())
        handle_dialog(dialog)
        self.assertEqual(dialog.dismiss_count, 1)

        def broken_content() -> str:
            """模擬框架正在換頁，讀不到內容"""
            raise RuntimeError("Unable to retrieve content because the page is navigating")

        handle_dialog(FakeDialog(DELETED_NOTICE))
        detector.examine(types.SimpleNamespace(url=BLOG_URL, content=broken_content))
        self.assertFalse(detector.article_missing)


if __name__ == "__main__":
    unittest.main()
