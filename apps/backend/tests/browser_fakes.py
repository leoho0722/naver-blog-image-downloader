"""擷取測試共用的假 Playwright（Playwright 是擷取時用來開瀏覽器的工具）：取代 extraction.naver 的 sync_playwright，讓測試能直接呼叫 download_images_from_naver_blog，不必真的開瀏覽器。

這個檔案只用標準函式庫，刻意不匯入後端的任何模組；把假的 sync_playwright 換進 extraction.naver 的工作，由各個測試自己用 mock 完成。目前由 test_browser_cleanup.py 與 test_extraction_result.py 使用。
"""

import os
import resource
from dataclasses import dataclass
from typing import Any


@dataclass(frozen=True)
class PageBehavior:
    """擷取測試共用的假頁面行為：假頁面要做出的反應（test_browser_cleanup.py 與 test_extraction_result.py 都用）"""

    # page.goto 要拋出的例外；None 代表正常載入
    goto_error: Exception | None = None
    # 等圖片元素（frame.wait_for_selector）時要拋出的例外；None 代表等待成功
    image_wait_error: Exception | None = None
    # 等待成功後，query_selector_all 要回傳的圖片元素；每個 dict 是一個元素的「屬性名稱 → 屬性值」
    image_elements: tuple[dict[str, str], ...] = ()


class FakeElement:
    """假的圖片元素：依屬性名稱回傳預先設定的值"""

    def __init__(self, attributes: dict[str, str]):
        """建立假的圖片元素，attributes 是它的屬性名稱與屬性值"""
        # 屬性名稱對應到屬性值，例如 data-lazy-src
        self.attributes = attributes

    def get_attribute(self, name: str, *args: Any, **kwargs: Any) -> str | None:
        """模擬 element.get_attribute：沒有這個屬性時回傳 None；多餘的參數一律接受"""
        return self.attributes.get(name)


class FakeFrame:
    """假的頁面框架（mainFrame）：圖片相關的等待與查詢都在這裡"""

    def __init__(self, behavior: PageBehavior):
        """建立依 behavior 做出反應的假框架"""
        # 這個框架要做出的反應
        self.behavior = behavior

    def wait_for_selector(self, *args: Any, **kwargs: Any) -> None:
        """模擬等待圖片元素出現：設定了錯誤就拋出，沒有設定就直接回傳；多餘的參數一律接受"""
        if self.behavior.image_wait_error is not None:
            raise self.behavior.image_wait_error

    def query_selector_all(self, *args: Any, **kwargs: Any) -> list[FakeElement]:
        """模擬查詢所有圖片元素：回傳設定好的元素，沒設定時是空清單；多餘的參數一律接受"""
        return [FakeElement(attributes) for attributes in self.behavior.image_elements]


class FakePage:
    """假的頁面：載入網址、等待與取得框架都不做真正的事"""

    def __init__(self, behavior: PageBehavior):
        """建立依 behavior 做出反應的假頁面，以及頁面裡唯一的框架"""
        # 這個頁面要做出的反應
        self.behavior = behavior
        # 頁面裡唯一的框架，不論用什麼名稱查都回傳它
        self.main_frame = FakeFrame(behavior)

    def goto(self, *args: Any, **kwargs: Any) -> None:
        """模擬載入網址：設定了錯誤就拋出，沒有設定就直接回傳；多餘的參數一律接受"""
        if self.behavior.goto_error is not None:
            raise self.behavior.goto_error

    def wait_for_timeout(self, *args: Any, **kwargs: Any) -> None:
        """模擬固定等待：不真的等；多餘的參數一律接受"""

    def wait_for_selector(self, *args: Any, **kwargs: Any) -> None:
        """模擬等待頁面上的元素（例如 mainFrame 的 iframe）：一律成功；多餘的參數一律接受"""

    def frame(self, *args: Any, **kwargs: Any) -> FakeFrame:
        """模擬依名稱取得框架：一律回傳同一個假框架；多餘的參數一律接受"""
        return self.main_frame


class FakeBrowserContext:
    """假的瀏覽器環境（browser.new_context 的回傳值）：只負責開出假頁面"""

    def __init__(self, behavior: PageBehavior):
        """建立假的瀏覽器環境，開出的假頁面都依 behavior 做出反應"""
        # 要交給假頁面的反應
        self.behavior = behavior

    def new_page(self, *args: Any, **kwargs: Any) -> FakePage:
        """模擬開新頁面；多餘的參數一律接受"""
        return FakePage(self.behavior)


class FakeBrowser:
    """假的瀏覽器：記錄 close 被呼叫的次數"""

    def __init__(self, behavior: PageBehavior):
        """建立還沒被關閉過的假瀏覽器"""
        # 要交給假瀏覽器環境的反應
        self.behavior = behavior
        # browser.close() 被呼叫的次數
        self.close_count = 0

    def new_context(self, *args: Any, **kwargs: Any) -> FakeBrowserContext:
        """模擬建立瀏覽器環境；多餘的參數一律接受"""
        return FakeBrowserContext(self.behavior)

    def close(self, *args: Any, **kwargs: Any) -> None:
        """模擬關閉瀏覽器：只記下呼叫次數；多餘的參數一律接受"""
        self.close_count += 1


class FakeChromium:
    """假的 playwright.chromium：每次 launch 都產生一個假瀏覽器並記下來"""

    def __init__(self, behavior: PageBehavior, browsers: list[FakeBrowser]):
        """建立假的 chromium，之後啟動的每個假瀏覽器都記進 browsers"""
        # 要交給假瀏覽器的反應
        self.behavior = behavior
        # 與假 sync_playwright 共用的清單：每啟動一個瀏覽器就加進去，測試靠它檢查每個瀏覽器的關閉次數
        self.browsers = browsers

    def launch(self, *args: Any, **kwargs: Any) -> FakeBrowser:
        """模擬啟動瀏覽器；多餘的參數一律接受"""
        browser = FakeBrowser(self.behavior)
        self.browsers.append(browser)
        return browser


class FakePlaywright:
    """假的 playwright 物件（with sync_playwright() as p 的 p）：只提供 chromium"""

    def __init__(self, behavior: PageBehavior, browsers: list[FakeBrowser]):
        """建立只帶假 chromium 的 playwright 物件，啟動的假瀏覽器都記進 browsers"""
        # 假的 chromium，啟動的瀏覽器都記在 browsers 裡
        self.chromium = FakeChromium(behavior, browsers)


class FakeSyncPlaywright:
    """假的 sync_playwright：取代擷取模組裡的同名函式，記錄 driver 啟動當下的環境與每個瀏覽器的關閉次數

    真正的 driver 在進入 with 區塊時才啟動並繼承環境變數與資源上限，
    所以這裡也在 __enter__ 記錄當下的 TMPDIR 與 core 檔案大小的上限（RLIMIT_CORE）。
    """

    def __init__(self, behavior: PageBehavior):
        """建立假的 sync_playwright，各項啟動當下的紀錄一開始都是空的"""
        # 假頁面要做出的反應
        self.behavior = behavior
        # 依序記下每次進入（driver 啟動）當下的 TMPDIR 環境變數；沒有設定時是 None
        self.tmpdir_at_start: list[str | None] = []
        # 依序記下每次進入當下，TMPDIR 指的路徑是不是已經存在的目錄
        self.tmpdir_was_directory_at_start: list[bool] = []
        # 依序記下每次進入當下，core 檔案大小上限（RLIMIT_CORE）的（soft limit, hard limit）
        self.core_limit_at_start: list[tuple[int, int]] = []
        # 擷取過程中啟動的所有假瀏覽器
        self.browsers: list[FakeBrowser] = []

    def __call__(self, *args: Any, **kwargs: Any) -> "FakeSyncPlaywright":
        """模擬呼叫 sync_playwright()：回傳自己，讓它當 context manager 使用"""
        return self

    def __enter__(self) -> FakePlaywright:
        """進入 with 區塊：記下當下的 TMPDIR、它是不是已存在的目錄，以及 core 檔案大小的上限，回傳假的 playwright"""
        self.core_limit_at_start.append(resource.getrlimit(resource.RLIMIT_CORE))
        tmpdir = os.environ.get("TMPDIR")
        self.tmpdir_at_start.append(tmpdir)
        self.tmpdir_was_directory_at_start.append(tmpdir is not None and os.path.isdir(tmpdir))
        return FakePlaywright(self.behavior, self.browsers)

    def __exit__(self, *exc_info: Any) -> None:
        """離開 with 區塊：不吞掉例外（回傳 None）"""
