"""擷取測試共用的假 Playwright（Playwright 是擷取時用來開瀏覽器的工具）：取代 extraction.naver 的 sync_playwright，讓測試能直接呼叫 download_images_from_naver_blog，不必真的開瀏覽器。

這個檔案只用標準函式庫，刻意不匯入後端的任何模組；把假的 sync_playwright 換進 extraction.naver 的工作，由各個測試自己用 mock 完成。目前由 test_browser_cleanup.py、test_extraction_result.py 與 test_unavailable_article_flow.py 使用。

頁面上發生的事（請求失敗、收到回應、跳出提示視窗）在 PageBehavior 裡以 FailedRequest、PageResponse 與 PageDialog 描述；
假頁面在「開啟頁面時」或「等待圖片時」把它們換成假的請求、回應或提示視窗，交給擷取程式以 on(...) 登記的處理函式。
和真正的 Playwright 一樣，處理函式拋出的例外會從當下的呼叫（goto 或等待圖片）往外拋。

讀取照片的途中，整個頁面可能被帶到別頁（PageBehavior.page_leaves_to）：讀圖片的框架會被移除，page.frame() 之後找不到它，
而先前拿到的框架物件停在舊網址。離開的時機見 DepartureMoment。

擷取之後要檢查的東西，從 FakeSyncPlaywright 一路往下找：launch_options（啟動參數）、browsers、contexts、pages、dialogs。
"""

import enum
import os
import resource
from collections.abc import Callable
from dataclasses import dataclass
from typing import Any


class FrameKind(enum.Enum):
    """假的請求屬於哪一個框架"""

    # 文章頁面的最上層框架（page.main_frame）
    TOP = "top"
    # 頁面裡的 iframe，例如側欄的小工具
    CHILD = "child"
    # 讀取所屬框架時會拋出例外；真正的 Playwright 在框架還沒建立時就是這樣（例如另開視窗的第一個請求）
    UNREADABLE = "unreadable"


class DepartureMoment(enum.Enum):
    """整個頁面被帶到別頁的時機"""

    # 等圖片元素的期間就離開：等待結束時（不論成功、逾時或出錯），網址已經更新
    DURING_IMAGE_WAIT = "during_image_wait"
    # 等待或查詢圖片元素先出錯，之後的固定等待（page.wait_for_timeout）期間網址才更新；瀏覽器先關閉的話就不會更新
    AFTER_IMAGE_ERROR = "after_image_error"


@dataclass(frozen=True)
class FailedRequest:
    """一個失敗的請求（requestfailed 事件），例如主機被擋下而連不上"""

    # 請求的完整網址
    url: str
    # 是不是載入一份文件的請求（導覽）；圖片、程式這類子資源是 False
    is_navigation: bool = True
    # 發出請求的框架
    frame: FrameKind = FrameKind.TOP


@dataclass(frozen=True)
class PageResponse:
    """收到的一個回應（response 事件）"""

    # 回應的完整網址
    url: str
    # HTTP 狀態碼
    status: int
    # 對應的請求是不是載入一份文件（導覽）
    is_navigation: bool = True
    # 發出請求的框架
    frame: FrameKind = FrameKind.TOP


@dataclass(frozen=True)
class PageDialog:
    """頁面跳出的一個提示視窗（dialog 事件）"""

    # 提示視窗的文字
    message: str


# 頁面上可能發生的事，PageBehavior 用它描述要依序送出哪些事件
PageEvent = FailedRequest | PageResponse | PageDialog


@dataclass(frozen=True)
class PageBehavior:
    """擷取測試共用的假頁面行為：假頁面要做出的反應（test_browser_cleanup.py 與 test_extraction_result.py 都用）"""

    # page.goto 要拋出的例外；None 代表正常載入
    goto_error: Exception | None = None
    # 等圖片元素（frame.wait_for_selector）時要拋出的例外；None 代表等待成功
    image_wait_error: Exception | None = None
    # 等待成功後，query_selector_all 要回傳的圖片元素；每個 dict 是一個元素的「屬性名稱 → 屬性值」
    image_elements: tuple[dict[str, str], ...] = ()
    # 查詢圖片元素（query_selector_all）時要拋出的例外，例如框架正好在換頁；None 代表查詢成功
    image_query_error: Exception | None = None
    # 開啟頁面（page.goto）時依序送出的事件；goto_error 也有設定時，先送完事件才拋出例外
    events_on_goto: tuple[PageEvent, ...] = ()
    # 等圖片元素時依序送出的事件；image_wait_error 也有設定時，先送完事件才拋出例外
    events_on_image_wait: tuple[PageEvent, ...] = ()
    # 讀圖片的框架停在哪個網址；None 代表 goto 收到的網址，也就是仍在這篇文章
    frame_url: str | None = None
    # 讀圖片的框架的頁面內容（HTML），frame.content() 會回傳它
    frame_content: str = ""
    # 框架裡符合 img.se-image-resource、但沒有 egjs-visible 標記的圖片元素有幾個
    unmarked_image_count: int = 0
    # 讀取照片的途中，整個頁面被帶到哪個網址；None 代表沒有離開
    page_leaves_to: str | None = None
    # 整個頁面離開的時機，page_leaves_to 有設定時才有作用
    page_leaves_at: DepartureMoment = DepartureMoment.DURING_IMAGE_WAIT
    # 關閉瀏覽器時，讀圖片的框架會不會被移除；移除之後 page.frame() 找不到它，page.url 仍是最上層頁面的網址
    frame_removed_on_close: bool = False


class FakeRequest:
    """假的請求：帶網址、是不是導覽，以及所屬的框架"""

    def __init__(self, event: FailedRequest | PageResponse, frame: Any):
        """依事件的描述建立假請求，frame 是它所屬的假框架；讀不到框架的請求傳 None"""
        # 請求的完整網址
        self.url = event.url
        # 是不是導覽
        self._is_navigation = event.is_navigation
        # 所屬的假框架，None 代表讀取時要拋出例外
        self._frame = frame

    def is_navigation_request(self) -> bool:
        """模擬 request.is_navigation_request()"""
        return self._is_navigation

    @property
    def frame(self) -> Any:
        """模擬 request.frame：回傳所屬的假框架，讀不到框架的請求拋出例外"""
        if self._frame is None:
            raise RuntimeError("Frame for this navigation request is not available")
        return self._frame


class FakeResponse:
    """假的回應：帶網址、狀態碼與對應的請求"""

    def __init__(self, event: PageResponse, request: FakeRequest):
        """依事件的描述建立假回應，request 是對應的假請求"""
        # 回應的完整網址
        self.url = event.url
        # HTTP 狀態碼
        self.status = event.status
        # 對應的假請求
        self.request = request


class FakeDialog:
    """假的提示視窗：帶文字，並記下有沒有被關閉"""

    def __init__(self, message: str):
        """建立還沒被關閉的提示視窗"""
        # 提示視窗的文字
        self.message = message
        # dismiss() 被呼叫的次數；真正的頁面在視窗被關閉之前會停住
        self.dismiss_count = 0

    def dismiss(self) -> None:
        """模擬關閉提示視窗：只記下呼叫次數"""
        self.dismiss_count += 1


class FakeEventTarget:
    """能以 on(<事件>, 處理函式) 登記處理函式的假物件，瀏覽器環境與頁面共用"""

    def __init__(self):
        """建立還沒登記任何處理函式的狀態"""
        # 事件名稱對應到依序登記的處理函式
        self._handlers: dict[str, list[Callable[[Any], Any]]] = {}

    def on(self, event: str, handler: Callable[[Any], Any]) -> None:
        """模擬登記事件的處理函式"""
        self._handlers.setdefault(event, []).append(handler)

    def emit(self, event: str, payload: Any) -> None:
        """把事件交給每個登記過的處理函式，依登記的順序呼叫"""
        for handler in self._handlers.get(event, []):
            handler(payload)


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

    def __init__(self, behavior: PageBehavior, page: "FakePage"):
        """建立依 behavior 做出反應的假框架，page 是它所在的假頁面"""
        # 這個框架要做出的反應
        self.behavior = behavior
        # 所在的假頁面，等圖片時的事件由它送出
        self._page = page
        # 框架目前的網址；假頁面開啟網址時才設定
        self.url = "about:blank"
        # 等待圖片元素的次數，測試用它確認擷取有沒有開始等圖片
        self.image_wait_count = 0
        # 讀取框架內容（content()）的次數：真正的瀏覽器讀內容沒有逾時，測試用它確認擷取沒有在不該讀的時候讀
        self.content_read_count = 0

    def wait_for_selector(self, *args: Any, **kwargs: Any) -> None:
        """模擬等待圖片元素出現：先送出安排好的事件，設定了錯誤就拋出，沒有設定就直接回傳；多餘的參數一律接受"""
        self.image_wait_count += 1
        self._page.emit_page_events(self.behavior.events_on_image_wait)
        self._page.leave_at(DepartureMoment.DURING_IMAGE_WAIT)
        if self.behavior.image_wait_error is not None:
            self._page.image_error_raised = True
            raise self.behavior.image_wait_error

    def query_selector_all(self, selector: str, *args: Any, **kwargs: Any) -> list[FakeElement]:
        """模擬查詢圖片元素：設定了錯誤就拋出，否則回傳設定好的元素，沒設定時是空清單；多餘的參數一律接受

        選擇器排除 egjs-visible 標記時，回傳的是沒有標記的圖片元素（數量由 unmarked_image_count 決定）。
        """
        if self.behavior.image_query_error is not None:
            self._page.image_error_raised = True
            raise self.behavior.image_query_error
        if ":not(.egjs-visible)" in selector:
            return [FakeElement({}) for _ in range(self.behavior.unmarked_image_count)]
        return [FakeElement(attributes) for attributes in self.behavior.image_elements]

    def content(self) -> str:
        """模擬讀取框架的頁面內容：記下次數，回傳設定好的 HTML"""
        self.content_read_count += 1
        return self.behavior.frame_content


class FakePage(FakeEventTarget):
    """假的頁面：載入網址、等待與取得框架都不做真正的事，只送出 PageBehavior 安排好的事件"""

    def __init__(self, behavior: PageBehavior, context: "FakeBrowserContext"):
        """建立依 behavior 做出反應的假頁面，以及它的兩個框架；context 是開出這個頁面的假瀏覽器環境"""
        super().__init__()
        # 這個頁面要做出的反應
        self.behavior = behavior
        # 開出這個頁面的假瀏覽器環境：和真正的 Playwright 一樣，頁面的請求與回應事件也會送到那裡
        self._context = context
        # 最上層框架，和真正的 page.main_frame 相同；事件用它標示「請求來自最上層框架」
        self.main_frame = FakeFrame(behavior, self)
        # 文章內容所在的 iframe（名稱是 mainFrame），不論用什麼名稱查都回傳它；被移除之後這個物件還在，網址停在舊值
        self.article_frame = FakeFrame(behavior, self)
        # 上面那個 iframe 是不是已經從頁面移除；移除之後 frame() 找不到它
        self.article_frame_removed = False
        # 等待或查詢圖片元素是不是已經出過錯，用來決定頁面何時離開（DepartureMoment.AFTER_IMAGE_ERROR）
        self.image_error_raised = False
        # 圖片出過錯之後，每次固定等待要求的毫秒數，依呼叫的順序
        self.waits_after_image_error: list[float] = []
        # 瀏覽器是不是已經關閉：關閉之後網址不會再更新
        self.closed = False
        # 依序跳出過的提示視窗，測試用它檢查每一個都有關閉
        self.dialogs: list[FakeDialog] = []
        # 依序開啟過的網址，測試用它確認瀏覽器開啟的就是呼叫端交來的網址
        self.opened_urls: list[str] = []

    def emit_page_events(self, events: tuple[PageEvent, ...]) -> None:
        """依序把描述換成假的請求、回應或提示視窗，交給登記在頁面與瀏覽器環境的處理函式"""
        frames = {FrameKind.TOP: self.main_frame, FrameKind.CHILD: self.article_frame, FrameKind.UNREADABLE: None}
        for event in events:
            if isinstance(event, PageDialog):
                dialog = FakeDialog(event.message)
                self.dialogs.append(dialog)
                name, payload = "dialog", dialog
            else:
                request = FakeRequest(event, frames[event.frame])
                if isinstance(event, PageResponse):
                    name, payload = "response", FakeResponse(event, request)
                else:
                    name, payload = "requestfailed", request
            self.emit(name, payload)
            self._context.emit(name, payload)

    def goto(self, url: str, *args: Any, **kwargs: Any) -> None:
        """模擬載入網址：記下網址，框架停在設定好的網址並送出安排好的事件，設定了錯誤就拋出，沒有設定就直接回傳；多餘的參數一律接受"""
        self.opened_urls.append(url)
        self.main_frame.url = url
        self.article_frame.url = url if self.behavior.frame_url is None else self.behavior.frame_url
        self.emit_page_events(self.behavior.events_on_goto)
        if self.behavior.goto_error is not None:
            raise self.behavior.goto_error

    @property
    def url(self) -> str:
        """模擬 page.url：最上層框架目前的網址"""
        return self.main_frame.url

    def content(self) -> str:
        """模擬 page.content()：文章都在 iframe 裡，最上層頁面沒有可以判斷的內容，所以是空的"""
        return ""

    def leave_at(self, moment: DepartureMoment) -> None:
        """到了這個時機，而且設定的就是在這時離開：最上層頁面換成新的網址，讀圖片的框架被移除

        Args:
            moment: 目前是哪一個時機
        """
        if self.behavior.page_leaves_to is not None and self.behavior.page_leaves_at is moment:
            self.main_frame.url = self.behavior.page_leaves_to
            self.article_frame_removed = True

    def close_with_browser(self) -> None:
        """瀏覽器關閉時由它呼叫：頁面跟著關閉，設定了 frame_removed_on_close 時移除讀圖片的框架"""
        self.closed = True
        if self.behavior.frame_removed_on_close:
            self.article_frame_removed = True

    def wait_for_timeout(self, timeout: float) -> None:
        """模擬固定等待：不真的等；圖片出過錯之後的等待會記下毫秒數，並讓延後離開的頁面更新網址；瀏覽器關閉之後呼叫會拋出例外

        Args:
            timeout: 要等的毫秒數
        """
        if self.closed:
            raise RuntimeError("Target page, context or browser has been closed")
        if self.image_error_raised:
            self.waits_after_image_error.append(timeout)
            self.leave_at(DepartureMoment.AFTER_IMAGE_ERROR)

    def wait_for_selector(self, *args: Any, **kwargs: Any) -> None:
        """模擬等待頁面上的元素（例如 mainFrame 的 iframe）：一律成功；多餘的參數一律接受"""

    def frame(self, *args: Any, **kwargs: Any) -> FakeFrame | None:
        """模擬依名稱取得框架：回傳文章內容所在的假框架，已經被移除時是 None；多餘的參數一律接受"""
        return None if self.article_frame_removed else self.article_frame


class FakeBrowserContext(FakeEventTarget):
    """假的瀏覽器環境（browser.new_context 的回傳值）：開出假頁面，並接收頁面的事件"""

    def __init__(self, behavior: PageBehavior):
        """建立假的瀏覽器環境，開出的假頁面都依 behavior 做出反應"""
        super().__init__()
        # 要交給假頁面的反應
        self.behavior = behavior
        # 開出的所有假頁面
        self.pages: list[FakePage] = []

    def new_page(self, *args: Any, **kwargs: Any) -> FakePage:
        """模擬開新頁面；多餘的參數一律接受"""
        page = FakePage(self.behavior, self)
        self.pages.append(page)
        return page


class FakeBrowser:
    """假的瀏覽器：記錄 close 被呼叫的次數"""

    def __init__(self, behavior: PageBehavior):
        """建立還沒被關閉過的假瀏覽器"""
        # 要交給假瀏覽器環境的反應
        self.behavior = behavior
        # browser.close() 被呼叫的次數
        self.close_count = 0
        # 建立的所有假瀏覽器環境
        self.contexts: list[FakeBrowserContext] = []

    def new_context(self, *args: Any, **kwargs: Any) -> FakeBrowserContext:
        """模擬建立瀏覽器環境；多餘的參數一律接受"""
        context = FakeBrowserContext(self.behavior)
        self.contexts.append(context)
        return context

    def close(self, *args: Any, **kwargs: Any) -> None:
        """模擬關閉瀏覽器：記下呼叫次數，並讓開出的頁面跟著關閉；多餘的參數一律接受"""
        self.close_count += 1
        for context in self.contexts:
            for page in context.pages:
                page.close_with_browser()


class FakeChromium:
    """假的 playwright.chromium：每次 launch 都產生一個假瀏覽器並記下來"""

    def __init__(self, behavior: PageBehavior, browsers: list[FakeBrowser], launch_options: list[dict[str, Any]]):
        """建立假的 chromium，之後啟動的每個假瀏覽器都記進 browsers，收到的參數都記進 launch_options"""
        # 要交給假瀏覽器的反應
        self.behavior = behavior
        # 與假 sync_playwright 共用的清單：每啟動一個瀏覽器就加進去，測試靠它檢查每個瀏覽器的關閉次數
        self.browsers = browsers
        # 與假 sync_playwright 共用的清單：每次 launch 收到的具名參數，測試靠它檢查瀏覽器的啟動參數
        self.launch_options = launch_options

    def launch(self, **options: Any) -> FakeBrowser:
        """模擬啟動瀏覽器，並記下收到的具名參數（真正的 launch 也只接受具名參數）"""
        self.launch_options.append(options)
        browser = FakeBrowser(self.behavior)
        self.browsers.append(browser)
        return browser


class FakePlaywright:
    """假的 playwright 物件（with sync_playwright() as p 的 p）：只提供 chromium"""

    def __init__(self, behavior: PageBehavior, browsers: list[FakeBrowser], launch_options: list[dict[str, Any]]):
        """建立只帶假 chromium 的 playwright 物件，啟動的假瀏覽器記進 browsers，啟動參數記進 launch_options"""
        # 假的 chromium，啟動的瀏覽器記在 browsers 裡，每次啟動收到的參數記在 launch_options 裡
        self.chromium = FakeChromium(behavior, browsers, launch_options)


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
        # 依序記下每次啟動瀏覽器（chromium.launch）收到的具名參數，例如 args 與 headless
        self.launch_options: list[dict[str, Any]] = []

    @property
    def only_page(self) -> FakePage:
        """這次擷取開出的唯一一個假頁面；不是剛好一個時拋出 ValueError，測試不會不小心看錯頁面"""
        (page,) = [page for browser in self.browsers for context in browser.contexts for page in context.pages]
        return page

    def __call__(self, *args: Any, **kwargs: Any) -> "FakeSyncPlaywright":
        """模擬呼叫 sync_playwright()：回傳自己，讓它當 context manager 使用"""
        return self

    def __enter__(self) -> FakePlaywright:
        """進入 with 區塊：記下當下的 TMPDIR、它是不是已存在的目錄，以及 core 檔案大小的上限，回傳假的 playwright"""
        self.core_limit_at_start.append(resource.getrlimit(resource.RLIMIT_CORE))
        tmpdir = os.environ.get("TMPDIR")
        self.tmpdir_at_start.append(tmpdir)
        self.tmpdir_was_directory_at_start.append(tmpdir is not None and os.path.isdir(tmpdir))
        return FakePlaywright(self.behavior, self.browsers, self.launch_options)

    def __exit__(self, *exc_info: Any) -> None:
        """離開 with 區塊：不吞掉例外（回傳 None）"""
