"""擷取 worker 不留下瀏覽器檔案與行程的測試：驗證 spec backend-photo-extraction 的
「Extraction worker leaves no browser files or processes behind」。

分三組：
- 瀏覽器在每條路徑都會關閉：用假的 sync_playwright 直接呼叫 download_images_from_naver_blog，
  檢查瀏覽器只關閉一次、專用暫存目錄已刪除、driver 啟動當下的 TMPDIR 是專用目錄，結束後 TMPDIR 已還原；
  另外檢查 driver 啟動當下 core 檔案大小的 soft limit 是 0（瀏覽器當掉也不寫 core dump），結束後已還原
- 開啟文章頁面不記網址：同樣用假的 sync_playwright 直接呼叫 download_images_from_naver_blog，
  驗證 spec backend-photo-extraction 的「The extraction worker does not record the article URL」：
  開著 DEBUG_MODE，擷取 log 與標準輸出都不含文章網址，照片網址照常記錄
- 清理與資源紀錄：經由 app.lambda_handler 送進擷取 worker 事件（擷取函式照舊換成替身），
  檢查開始前就刪掉上次留下的檔案與行程、不在 Lambda 裡就不停止任何行程、
  只在 Lambda 裡刪除系統暫存目錄的 core 檔，以及開始與結束各印一行資源紀錄

不碰真的行程與真的 /tmp：/proc 換成暫存目錄做的假目錄，停止行程的函式換成替身，系統暫存目錄換成測試自己的暫存目錄。
"""

import contextlib
import importlib
import io
import json
import os
import resource
import shutil
import tempfile
import unittest
from dataclasses import dataclass
from pathlib import Path
from typing import Any
from unittest import mock

from flow_fakes import event_json_lines, freeze_time
from flow_wiring import install_backend_fakes

import helper

# 擷取模組要在 flow_wiring 匯入之後才取得：flow_wiring 經由 app 載入它，這裡只是取同一個模組，不會重複註冊 worker
naver_module = importlib.import_module("extraction.naver")

# 測試用的部落格文章網址
BLOG_URL = "https://blog.naver.com/user/1"
# 擷取替身回報的圖片網址：只放一個，worker 的流程測試不在乎內容
IMAGE_URL = "https://postfiles.pstatic.net/blog/1.jpg?type=w3840"
# 清理測試使用的任務 ID
JOB_ID = "cleanup-job"
# 固定時鐘的時間（UTC 秒），也是任務文件的 created_at
NOW = 1_700_000_000
# 一般任務的有效秒數：任務文件的 expires_at 是 created_at 再加這麼多秒
JOB_LIFETIME_SECONDS = 300
# 專用暫存目錄的名稱：位於系統暫存目錄底下
DEDICATED_DIR_NAME = "naver-extraction"
# 測試開始前先放進 TMPDIR 的哨兵值：擷取結束後 TMPDIR 必須恢復成它；它不是真的目錄，所以沒人該拿它來建檔案
ORIGINAL_TMPDIR = "/sentinel/original-tmpdir"
# 模擬在 Lambda 裡時，PLAYWRIGHT_BROWSERS_PATH 環境變數的值（與正式映像相同）
BROWSERS_PATH = "/ms-playwright"
# 模擬在 Lambda 裡時，AWS_LAMBDA_FUNCTION_NAME 環境變數的值
LAMBDA_FUNCTION_NAME = "photos"
# 假 /proc 裡「上一次擷取留下的瀏覽器行程」的 pid
LEFTOVER_PID = 424242
# 假 /proc 裡「與瀏覽器無關的行程」的 pid
UNRELATED_PID = 313131
# 上一次擷取留下的瀏覽器行程的命令列：第一個參數在 PLAYWRIGHT_BROWSERS_PATH 底下
LEFTOVER_CMDLINE = (
    f"{BROWSERS_PATH}/chromium_headless_shell-1255/chrome-linux/headless_shell",
    "--no-sandbox",
)
# 與瀏覽器無關的行程的命令列：Lambda 自己的執行環境，不能被停止
UNRELATED_CMDLINE = ("/var/lang/bin/python3", "-m", "awslambdaric")
# 資源紀錄的事件名稱
RESOURCE_EVENT = "extraction_resources"
# 資源紀錄必須具備的全部欄位
RESOURCE_FIELDS = frozenset(
    {
        "event",
        "phase",
        "job_id",
        "removed_bytes",
        "stopped_processes",
        "tmp_used_bytes",
        "tmp_free_bytes",
        "largest_tmp_entries",
    }
)
# 資源紀錄裡必須是整數（而且不能是布林值）的四個欄位
INTEGER_FIELDS = ("removed_bytes", "stopped_processes", "tmp_used_bytes", "tmp_free_bytes")
# largest_tmp_entries 最多列出幾筆
LARGEST_ENTRY_LIMIT = 5
# 「Start the browser without core dumps」測試先設定的 core 檔案大小 soft limit（位元組）：1 MiB
CORE_LIMIT_BYTES = 1_048_576
# 系統暫存目錄裡模擬 Linux 核心寫出的 core dump 檔名：core.<程式名稱>.<行程編號>
CORE_DUMP_NAME = "core.chrome-headless.17"
# 上面那個 core dump 檔案的大小（位元組）
CORE_DUMP_BYTES = 8192
# 系統暫存目錄裡一個名稱以 core. 開頭的資料夾：不是一般檔案，任何環境都不能刪
CORE_DIR_NAME = "core.cache"
# 上面那個資料夾裡唯一檔案的名稱
CORE_DIR_FILE_NAME = "cache.bin"
# 上面那個資料夾裡唯一檔案的大小（位元組）
CORE_DIR_FILE_BYTES = 100
# 系統暫存目錄裡一個名稱不以 core. 開頭的一般檔案：任何環境都不能刪
NOTES_NAME = "notes.log"
# 上面那個一般檔案的大小（位元組）
NOTES_BYTES = 700


@dataclass(frozen=True)
class PageBehavior:
    """範例表「extraction paths」裡「頁面行為」那一欄：假頁面要做出的反應"""

    # page.goto 要拋出的例外；None 代表正常載入
    goto_error: Exception | None = None
    # 等圖片元素（frame.wait_for_selector）時要拋出的例外；None 代表等待成功
    image_wait_error: Exception | None = None
    # 等待成功後，query_selector_all 要回傳的圖片元素；每個 dict 是一個元素的「屬性名稱 → 屬性值」
    image_elements: tuple[dict[str, str], ...] = ()


class FakeElement:
    """假的圖片元素：依屬性名稱回傳預先設定的值"""

    def __init__(self, attributes: dict[str, str]):
        # 屬性名稱對應到屬性值，例如 data-lazy-src
        self.attributes = attributes

    def get_attribute(self, name: str, *args: Any, **kwargs: Any) -> str | None:
        """模擬 element.get_attribute：沒有這個屬性時回傳 None；多餘的參數一律接受"""
        return self.attributes.get(name)


class FakeFrame:
    """假的頁面框架（mainFrame）：圖片相關的等待與查詢都在這裡"""

    def __init__(self, behavior: PageBehavior):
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
        # 要交給假頁面的反應
        self.behavior = behavior

    def new_page(self, *args: Any, **kwargs: Any) -> FakePage:
        """模擬開新頁面；多餘的參數一律接受"""
        return FakePage(self.behavior)


class FakeBrowser:
    """假的瀏覽器：記錄 close 被呼叫的次數"""

    def __init__(self, behavior: PageBehavior):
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
        # 假的 chromium，啟動的瀏覽器都記在 browsers 裡
        self.chromium = FakeChromium(behavior, browsers)


class FakeSyncPlaywright:
    """假的 sync_playwright：取代擷取模組裡的同名函式，記錄 driver 啟動當下的環境與每個瀏覽器的關閉次數

    真正的 driver 在進入 with 區塊時才啟動並繼承環境變數與資源上限，
    所以這裡也在 __enter__ 記錄當下的 TMPDIR 與 core 檔案大小的上限（RLIMIT_CORE）。
    """

    def __init__(self, behavior: PageBehavior):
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


@dataclass(frozen=True)
class ExtractionPathCase:
    """範例表「extraction paths」的一列：假頁面的行為，以及擷取結果應該長什麼樣子"""

    # 子測試名稱
    name: str
    # 假頁面的行為
    behavior: PageBehavior
    # 預期擷取結果裡的圖片網址數量
    expected_image_count: int
    # 預期的完整 errors 清單；None 代表改用 expected_first_error_prefix 檢查
    expected_errors: list[str] | None
    # errors 只有一筆，而且要以這段文字開頭；None 代表改用 expected_errors 檢查
    expected_first_error_prefix: str | None = None


# 範例表「extraction paths」的全部五列
EXTRACTION_PATH_CASES = (
    # 兩個帶網址的圖片元素：擷取到 2 個圖片網址
    ExtractionPathCase(
        name="two_image_elements_with_urls",
        behavior=PageBehavior(
            image_elements=(
                {"data-lazy-src": "https://postfiles.pstatic.net/a/1.jpg?type=w80_blur"},
                {"data-lazy-src": "https://postfiles.pstatic.net/a/2.jpg?type=w80_blur"},
            ),
        ),
        expected_image_count=2,
        expected_errors=[],
    ),
    # 等圖片元素逾時：沒有圖片網址，錯誤是「等待圖片元素超時」
    ExtractionPathCase(
        name="no_image_element_within_the_wait",
        behavior=PageBehavior(image_wait_error=naver_module.PlaywrightTimeoutError("Timeout 10000ms exceeded")),
        expected_image_count=0,
        expected_errors=["等待圖片元素超時"],
    ),
    # 等圖片元素時拋出訊息含 closed 的錯誤：沒有圖片網址，錯誤以「瀏覽器/頁面被關閉」開頭
    ExtractionPathCase(
        name="image_wait_raises_closed_error",
        behavior=PageBehavior(image_wait_error=Exception("Target page, context or browser has been closed")),
        expected_image_count=0,
        expected_errors=None,
        expected_first_error_prefix="瀏覽器/頁面被關閉",
    ),
    # 等待成功但找不到任何圖片元素：沒有圖片網址，錯誤是「未找到任何圖片」
    ExtractionPathCase(
        name="wait_succeeds_but_no_image_element",
        behavior=PageBehavior(image_elements=()),
        expected_image_count=0,
        expected_errors=["未找到任何圖片"],
    ),
    # page.goto 拋出 net::ERR_FAILED：沒有圖片網址，錯誤就是那段訊息
    ExtractionPathCase(
        name="goto_raises_error",
        behavior=PageBehavior(goto_error=Exception("net::ERR_FAILED")),
        expected_image_count=0,
        expected_errors=["net::ERR_FAILED"],
    ),
)


@dataclass(frozen=True)
class CoreDumpCleanupCase:
    """範例表「core dump cleanup by environment」的一列：執行環境，以及擷取開始時應該剩下的項目與 removed_bytes"""

    # 子測試名稱
    name: str
    # 是否模擬在 Lambda 裡（設定 AWS_LAMBDA_FUNCTION_NAME）
    inside_lambda: bool
    # 擷取開始時，系統暫存目錄第一層（不含專用目錄）應該剩下的項目名稱
    entries_left: tuple[str, ...]
    # start 資源紀錄應該報出的 removed_bytes
    removed_bytes: int


# 範例表「core dump cleanup by environment」的全部兩列
CORE_DUMP_CLEANUP_CASES = (
    # 在 Lambda 裡：core dump 檔案被刪掉（8192 位元組），資料夾與一般檔案留著
    CoreDumpCleanupCase(
        name="inside_lambda",
        inside_lambda=True,
        entries_left=(CORE_DIR_NAME, NOTES_NAME),
        removed_bytes=CORE_DUMP_BYTES,
    ),
    # 不在 Lambda 裡：什麼都不刪，三個項目都留著
    CoreDumpCleanupCase(
        name="outside_lambda",
        inside_lambda=False,
        entries_left=(CORE_DUMP_NAME, CORE_DIR_NAME, NOTES_NAME),
        removed_bytes=0,
    ),
)


class CloseBrowserOnEveryPathTest(unittest.TestCase):
    """用假的 sync_playwright 直接呼叫擷取函式，驗證瀏覽器在每條路徑都會關閉、暫存目錄與 TMPDIR 都處理乾淨"""

    def assert_extraction_path(self, case: ExtractionPathCase, original_tmpdir: str | None):
        """執行範例表的一列，依序檢查五件事

        1. 擷取結果符合這一列
        2. 瀏覽器剛好啟動一個，而且只關閉一次
        3. 專用目錄在結束後不存在
        4. driver 啟動當下的 TMPDIR 是專用目錄，而且那時它已經存在
        5. 結束後 TMPDIR 已還原成開始前的值

        Args:
            case: 範例表的一列
            original_tmpdir: 擷取開始前的 TMPDIR；None 代表開始前沒有設定
        """
        # 暫存目錄要在替換 tempfile.tempdir 與環境變數之前先建好，否則它會建在被替換的位置
        with tempfile.TemporaryDirectory() as tmp_root:
            dedicated_dir = os.path.join(tmp_root, DEDICATED_DIR_NAME)
            fake = FakeSyncPlaywright(case.behavior)
            with (
                mock.patch.object(tempfile, "tempdir", tmp_root),
                mock.patch.dict(os.environ),
                mock.patch.object(naver_module, "sync_playwright", fake),
            ):
                if original_tmpdir is None:
                    os.environ.pop("TMPDIR", None)
                else:
                    os.environ["TMPDIR"] = original_tmpdir

                result = naver_module.download_images_from_naver_blog(BLOG_URL)

                # 要在環境變數還沒被 mock.patch.dict 還原之前讀，否則程式沒有還原 TMPDIR 的錯誤會被蓋掉
                tmpdir_after = os.environ.get("TMPDIR")
                dedicated_dir_exists_after = os.path.exists(dedicated_dir)

            # (1) 擷取結果符合這一列
            self.assertEqual(len(result.image_urls), case.expected_image_count, f"圖片網址數量不符，結果：{result}")
            if case.expected_errors is not None:
                self.assertEqual(result.errors, case.expected_errors)
            if case.expected_first_error_prefix is not None:
                self.assertEqual(len(result.errors), 1, f"應該只有一個錯誤，結果：{result.errors}")
                self.assertTrue(
                    result.errors[0].startswith(case.expected_first_error_prefix),
                    f"錯誤應該以「{case.expected_first_error_prefix}」開頭，實際是：{result.errors[0]}",
                )
            # (2) 瀏覽器剛好啟動一個，而且 close 剛好被呼叫一次
            self.assertEqual(
                [browser.close_count for browser in fake.browsers],
                [1],
                "應該只啟動一個瀏覽器，而且 browser.close() 剛好被呼叫一次",
            )
            # (3) 專用目錄在結束後不存在
            self.assertFalse(dedicated_dir_exists_after, "擷取結束後專用目錄應該已經刪除")
            # (4) driver 啟動當下的 TMPDIR 是專用目錄，而且那時它已經存在
            self.assertEqual(fake.tmpdir_at_start, [dedicated_dir], "driver 啟動當下的 TMPDIR 應該是專用目錄")
            self.assertEqual(fake.tmpdir_was_directory_at_start, [True], "driver 啟動當下專用目錄應該已經存在")
            # (5) 結束後 TMPDIR 已還原成開始前的值（原本沒有就仍然沒有）
            self.assertEqual(tmpdir_after, original_tmpdir, "擷取結束後 TMPDIR 應該還原成開始前的值")

    # spectra-scenario: backend-photo-extraction / Close the browser on every path out of the extraction
    # spectra-scenario: backend-photo-extraction / Close the browser on every path out of the extraction / extraction paths
    def test_close_browser_on_every_path_out_of_extraction(self):
        """範例表五列各一個子測試：瀏覽器剛好關閉一次、專用目錄結束後不存在、TMPDIR 的處理正確

        TMPDIR 的處理：driver 啟動當下是專用目錄，結束後還原成開始前的值。
        另外多一個子測試：擷取開始前原本沒有 TMPDIR 時，結束後仍然沒有。
        """
        for case in EXTRACTION_PATH_CASES:
            with self.subTest(case_name=case.name):
                self.assert_extraction_path(case, ORIGINAL_TMPDIR)
        with self.subTest(case_name="tmpdir_was_unset_before_extraction"):
            self.assert_extraction_path(EXTRACTION_PATH_CASES[0], None)

    # spectra-scenario: backend-photo-extraction / Start the browser without core dumps
    def test_start_browser_without_core_dumps(self):
        """driver 啟動當下 core 檔案大小的 soft limit 是 0、hard limit 不變，擷取結束後 soft limit 回到原本的值

        測試先把 soft limit 設成 1048576，改程式之前才看得出 driver 啟動當下它不是 0
        （devcontainer 原本就是 soft 0、hard unlimited，不先調高就分不出有沒有被設成 0）。
        hard limit 小於 1048576 時沒辦法把 soft limit 調高，這個測試略過。
        """
        original_soft, original_hard = resource.getrlimit(resource.RLIMIT_CORE)
        if original_hard != resource.RLIM_INFINITY and original_hard < CORE_LIMIT_BYTES:
            self.skipTest(f"hard limit 是 {original_hard}，小於 {CORE_LIMIT_BYTES}，沒辦法把 soft limit 調高")
        resource.setrlimit(resource.RLIMIT_CORE, (CORE_LIMIT_BYTES, original_hard))
        self.addCleanup(resource.setrlimit, resource.RLIMIT_CORE, (original_soft, original_hard))

        # 暫存目錄要在替換 tempfile.tempdir 與環境變數之前先建好，否則它會建在被替換的位置
        with tempfile.TemporaryDirectory() as tmp_root:
            fake = FakeSyncPlaywright(EXTRACTION_PATH_CASES[0].behavior)
            with (
                mock.patch.object(tempfile, "tempdir", tmp_root),
                mock.patch.dict(os.environ),
                mock.patch.object(naver_module, "sync_playwright", fake),
            ):
                result = naver_module.download_images_from_naver_blog(BLOG_URL)
        limit_after = resource.getrlimit(resource.RLIMIT_CORE)

        self.assertEqual(len(result.image_urls), 2, f"應該擷取到 2 個圖片網址，結果：{result}")
        self.assertEqual(
            fake.core_limit_at_start,
            [(0, original_hard)],
            "driver 啟動當下 core 檔案大小的 soft limit 應該是 0，hard limit 不變",
        )
        self.assertEqual(
            limit_after,
            (CORE_LIMIT_BYTES, original_hard),
            "擷取結束後 soft limit 應該回到測試設定的值，hard limit 不變",
        )


# 「開啟文章頁面不記網址」測試用的文章網址：部落格 ID 帶一段特別的標記，網址一旦被記進任何紀錄，就找得到這段標記
MARKED_BLOG_URL = "https://blog.naver.com/urlmarkeruser/225000000011"
# 上面那個網址裡的標記：它出現在擷取 log 或標準輸出的任何地方，就代表文章網址被記進去了
BLOG_URL_MARKER = "urlmarkeruser"
# 開啟文章頁面那一步應該記下的固定訊息：只說明正在開啟文章頁面，不帶網址
OPEN_ARTICLE_PAGE_MESSAGE = "正在開啟文章頁面"
# 假頁面上兩張圖片擷取之後，擷取結果與 log 應該有的照片網址（縮圖的 type 參數換成 w3840），依檔名編號由小到大
MARKED_IMAGE_URLS = (
    "https://postfiles.pstatic.net/a/1.jpg?type=w3840",
    "https://postfiles.pstatic.net/a/2.jpg?type=w3840",
)
# 「開啟文章頁面不記網址」測試的假頁面行為：頁面載入成功，上面有兩張帶縮圖網址的圖片
MARKED_PAGE_BEHAVIOR = PageBehavior(
    image_elements=(
        {"data-lazy-src": "https://postfiles.pstatic.net/a/1.jpg?type=w80_blur"},
        {"data-lazy-src": "https://postfiles.pstatic.net/a/2.jpg?type=w80_blur"},
    ),
)


class OpenArticleWithoutRecordingUrlTest(unittest.TestCase):
    """用假的 sync_playwright 直接呼叫擷取函式，驗證開啟文章頁面那一步不把文章網址記進擷取 log 與標準輸出"""

    # spectra-scenario: backend-photo-extraction / Open the article without recording its URL
    def test_open_the_article_without_recording_its_url(self):
        """DEBUG_MODE 開啟時，擷取 log 有「正在開啟文章頁面」那一筆，沒有任何一筆含網址，標準輸出也不含，兩張照片網址仍在 log 裡

        標準輸出要確實印出「正在開啟文章頁面」，證明 DEBUG_MODE 真的讓紀錄印到標準輸出，「不含網址」的檢查才有意義。
        """
        # 清空 log list，這次擷取留下的紀錄才不會混進前面別的測試的紀錄；測試結束再清一次，不留給後面的測試
        helper.clear_logs()
        self.addCleanup(helper.clear_logs)
        fake = FakeSyncPlaywright(MARKED_PAGE_BEHAVIOR)
        # 這次擷取印到標準輸出的文字
        output = io.StringIO()
        # 暫存目錄要在替換 tempfile.tempdir 與環境變數之前先建好，否則它會建在被替換的位置
        with tempfile.TemporaryDirectory() as tmp_root:
            with (
                mock.patch.object(tempfile, "tempdir", tmp_root),
                mock.patch.dict(os.environ, {"DEBUG_MODE": "1"}),
                mock.patch.object(naver_module, "sync_playwright", fake),
                contextlib.redirect_stdout(output),
            ):
                result = naver_module.download_images_from_naver_blog(MARKED_BLOG_URL)

        # 擷取確實開啟了頁面並取得兩張照片，後面的檢查才不是對一個空的 log 在確認「沒有網址」
        self.assertEqual(result.errors, [])
        self.assertEqual(result.image_urls, list(MARKED_IMAGE_URLS))
        collected_log = helper.get_logs()
        # 擷取 log 每一筆的 debug_print 訊息；log_entry 與 log_event 的紀錄沒有 message 欄位，這裡略過
        messages = [entry["message"] for entry in collected_log if "message" in entry]
        # 擷取 log 的全文：每一筆（含 log_entry 與 log_event 的結構化紀錄）的所有欄位都在裡面
        collected_log_text = json.dumps(collected_log, ensure_ascii=False)
        self.assertIn(OPEN_ARTICLE_PAGE_MESSAGE, messages)
        self.assertNotIn(BLOG_URL_MARKER, collected_log_text)
        self.assertIn(OPEN_ARTICLE_PAGE_MESSAGE, output.getvalue())
        self.assertNotIn(BLOG_URL_MARKER, output.getvalue())
        for image_url in MARKED_IMAGE_URLS:
            self.assertIn(image_url, collected_log_text, "照片網址的逐張紀錄應該仍在擷取 log 裡")


class CleanupFlowTest(unittest.TestCase):
    """經由 Lambda 入口送進擷取 worker 事件，驗證開始前與結束後的清理與資源紀錄"""

    def setUp(self):
        """換上全部替身：暫存目錄、假 /proc、停止行程的替身、環境變數與一份處理中的任務；測試結束時自動還原

        預設是「不在 Lambda 裡」（沒有 AWS_LAMBDA_FUNCTION_NAME）而且沒開 DEBUG_MODE，
        需要模擬 Lambda 的測試再呼叫 enter_lambda。
        """
        # 清理模組在這裡才匯入：它還不存在時，只有需要它的測試會出錯，不影響上面「瀏覽器每條路徑都關閉」那組測試
        self.browser_cleanup = importlib.import_module("extraction.browser_cleanup")
        freeze_time(self, NOW)
        self.backend = install_backend_fakes(self)
        # 兩個暫存目錄都要在替換 tempfile.tempdir 之前先建好；假 /proc 不放在被替換的系統暫存目錄裡
        self.tmp_root = self.enterContext(tempfile.TemporaryDirectory())
        self.proc_root = self.enterContext(tempfile.TemporaryDirectory())
        self.enterContext(mock.patch.object(tempfile, "tempdir", self.tmp_root))
        self.enterContext(mock.patch.object(self.browser_cleanup, "PROC_ROOT", self.proc_root))
        # 停止行程的替身：記錄收到的 pid，不會真的停止任何行程
        self.stop_process = mock.Mock(name="stop_process")
        self.enterContext(mock.patch.object(self.browser_cleanup, "stop_process", self.stop_process))
        self.enterContext(mock.patch.dict(os.environ))
        os.environ.pop("DEBUG_MODE", None)
        os.environ.pop("AWS_LAMBDA_FUNCTION_NAME", None)
        os.environ["PLAYWRIGHT_BROWSERS_PATH"] = BROWSERS_PATH
        # 專用目錄在被替換的系統暫存目錄底下
        self.dedicated_dir = os.path.join(self.tmp_root, DEDICATED_DIR_NAME)
        self.seed_processing_job()
        self.backend.extraction.returns(BLOG_URL, image_urls=[IMAGE_URL])

    def seed_processing_job(self):
        """把處理中的一般任務放進 S3（已經存在就整份覆蓋）

        created_at 是現在、期限在 300 秒後，worker 開始前的檢查會放行。
        """
        self.backend.s3.seed_json(
            f"jobs/{JOB_ID}/{JOB_ID}_results.json",
            {
                "job_id": JOB_ID,
                "status": "processing",
                "blog_url": BLOG_URL,
                # 解析器種類：一般任務固定是 regular
                "parser": "regular",
                "result": None,
                "created_at": NOW,
                "expires_at": NOW + JOB_LIFETIME_SECONDS,
            },
        )

    def enter_lambda(self):
        """模擬在 Lambda 裡：設定 AWS_LAMBDA_FUNCTION_NAME（測試結束時由 setUp 的環境變數還原機制拿掉）"""
        os.environ["AWS_LAMBDA_FUNCTION_NAME"] = LAMBDA_FUNCTION_NAME

    def write_proc_entry(self, name: str, cmdline: tuple[str, ...]):
        """在假 /proc 裡建立一個項目：<name>/cmdline，內容是以 NUL 分隔、NUL 結尾的命令列

        Args:
            name: 項目名稱，通常是 pid；也可以是非數字的名稱（例如 self）
            cmdline: 命令列的每個參數
        """
        entry = Path(self.proc_root) / name
        entry.mkdir()
        (entry / "cmdline").write_bytes(b"\0".join(argument.encode() for argument in cmdline) + b"\0")

    def run_worker(self) -> str:
        """把擷取 worker 事件交給照片函式的入口，回傳這段期間印到標準輸出的文字"""
        event = {"_async_worker": True, "_worker_type": "photos", "job_id": JOB_ID, "blog_url": BLOG_URL}
        with contextlib.redirect_stdout(io.StringIO()) as output:
            self.backend.handle_event(event)
        return output.getvalue()

    def resource_records(self, output: str) -> list[dict[str, Any]]:
        """從標準輸出文字裡取出全部 extraction_resources 紀錄，解析成 dict，依印出的順序回傳"""
        return [json.loads(line) for line in event_json_lines(output, RESOURCE_EVENT)]

    # spectra-scenario: backend-photo-extraction / Remove files and processes left by an earlier extraction
    def test_remove_files_and_processes_left_by_earlier_extraction(self):
        """在 Lambda 裡：瀏覽器啟動前專用目錄已刪除、留下的瀏覽器行程已停止，start 紀錄報出 4096 位元組與 1 個行程

        無關的行程、自己的行程與非數字的項目都不會被停止。
        """
        self.enter_lambda()
        # 專用目錄裡有上一次擷取留下的 4096 位元組：一個檔案 1024 加上子目錄裡的檔案 3072
        os.makedirs(os.path.join(self.dedicated_dir, "profile"))
        Path(self.dedicated_dir, "leftover.bin").write_bytes(b"x" * 1024)
        Path(self.dedicated_dir, "profile", "cache.bin").write_bytes(b"y" * 3072)
        # 假 /proc：一個留下的瀏覽器行程、一個無關的行程、自己（命令列同樣提到瀏覽器目錄）、一個非數字的項目
        self.write_proc_entry(str(LEFTOVER_PID), LEFTOVER_CMDLINE)
        self.write_proc_entry(str(UNRELATED_PID), UNRELATED_CMDLINE)
        self.write_proc_entry(str(os.getpid()), LEFTOVER_CMDLINE)
        self.write_proc_entry("self", LEFTOVER_CMDLINE)
        # 擷取開始的當下記下外部狀態；worker 會吞掉擷取替身的例外，所以這裡只記錄，不斷言
        observed: dict[str, Any] = {}

        def observe_extraction_start(blog_url: str):
            """擷取（瀏覽器啟動）的當下：記下專用目錄還在不在，以及到目前為止 stop_process 收到的呼叫"""
            observed["dedicated_dir_exists"] = os.path.exists(self.dedicated_dir)
            observed["stop_calls"] = list(self.stop_process.call_args_list)

        self.backend.extraction.before_call = observe_extraction_start

        output = self.run_worker()

        self.assertEqual(self.backend.extraction.calls, [BLOG_URL])
        self.assertEqual(
            observed,
            {"dedicated_dir_exists": False, "stop_calls": [mock.call(LEFTOVER_PID)]},
            "擷取開始當下，專用目錄應該已刪除，而且只對留下的瀏覽器行程呼叫過一次 stop_process",
        )
        # 整個過程中（包括結束後的清理），stop_process 只會收到留下的瀏覽器行程；無關的行程與自己都沒有被停止
        for stop_call in self.stop_process.call_args_list:
            self.assertEqual(stop_call, mock.call(LEFTOVER_PID))
        records = self.resource_records(output)
        self.assertEqual([record["phase"] for record in records], ["start", "end"])
        start_record, end_record = records
        self.assertEqual(start_record["job_id"], JOB_ID)
        self.assertEqual(start_record["removed_bytes"], 4096)
        self.assertEqual(start_record["stopped_processes"], 1)
        # 專用目錄在開始前已經刪掉，擷取替身又沒有重建它，所以結束時沒有東西可刪
        self.assertEqual(end_record["removed_bytes"], 0)
        self.assertFalse(os.path.exists(self.dedicated_dir))

    # spectra-scenario: backend-photo-extraction / Stop no process outside Lambda
    def test_stop_no_process_outside_lambda(self):
        """不在 Lambda 裡時，命令列提到瀏覽器目錄的行程不會被停止，start 與 end 的 stopped_processes 都是 0

        「不在 Lambda 裡」指的是沒有 AWS_LAMBDA_FUNCTION_NAME 環境變數。
        """
        self.assertNotIn("AWS_LAMBDA_FUNCTION_NAME", os.environ)
        self.assertEqual(os.environ["PLAYWRIGHT_BROWSERS_PATH"], BROWSERS_PATH)
        self.write_proc_entry(str(LEFTOVER_PID), LEFTOVER_CMDLINE)

        output = self.run_worker()

        self.assertEqual(self.backend.extraction.calls, [BLOG_URL])
        self.stop_process.assert_not_called()
        records = self.resource_records(output)
        self.assertEqual([record["phase"] for record in records], ["start", "end"])
        for record in records:
            self.assertEqual(record["stopped_processes"], 0, f"{record['phase']} 紀錄的 stopped_processes 應該是 0")

    # spectra-scenario: backend-photo-extraction / Report resources at the start and end of an extraction
    def test_report_resources_at_start_and_end_of_extraction(self):
        """標準輸出剛好兩行 extraction_resources：start 在前、end 在後，欄位齊全

        最大的暫存項目最多 5 筆，依大小由大到小，而且是事先放進去的 6 個項目裡最大的 5 個。
        """
        self.assertIsNone(os.environ.get("DEBUG_MODE"))
        expected_largest = self.create_tmp_entries()
        # 專用目錄裡放一個比其他項目都大的檔案：清理會先刪掉它，量測在清理之後，所以它不會出現在最大項目的清單裡
        os.makedirs(self.dedicated_dir)
        Path(self.dedicated_dir, "stale.bin").write_bytes(b"z" * 20_000)

        output = self.run_worker()

        records = self.resource_records(output)
        self.assertEqual(len(records), 2, f"標準輸出應該剛好兩行 {RESOURCE_EVENT}，實際：{records}")
        self.assertEqual([record["phase"] for record in records], ["start", "end"])
        for record in records:
            phase = record["phase"]
            self.assertEqual(set(record), RESOURCE_FIELDS, f"{phase} 紀錄的欄位不符")
            self.assertEqual(record["event"], RESOURCE_EVENT)
            self.assertEqual(record["job_id"], JOB_ID)
            for field_name in INTEGER_FIELDS:
                self.assertIsInstance(record[field_name], int, f"{phase} 紀錄的 {field_name} 應該是整數")
                self.assertNotIsInstance(record[field_name], bool, f"{phase} 紀錄的 {field_name} 不能是布林值")
            entries = record["largest_tmp_entries"]
            self.assertLessEqual(len(entries), LARGEST_ENTRY_LIMIT)
            for entry in entries:
                self.assertEqual(set(entry), {"name", "bytes"}, f"{phase} 紀錄的暫存項目只能有 name 與 bytes")
            sizes = [entry["bytes"] for entry in entries]
            self.assertEqual(sizes, sorted(sizes, reverse=True), f"{phase} 紀錄的暫存項目應該由大到小")
            self.assertEqual(
                [(entry["name"], entry["bytes"]) for entry in entries],
                expected_largest,
                f"{phase} 紀錄的暫存項目應該是放進去的 6 個項目裡最大的 5 個",
            )
        # 專用目錄的 20000 位元組在 start 時被刪掉；end 時已經沒有東西可刪
        self.assertEqual(records[0]["removed_bytes"], 20_000)
        self.assertEqual(records[1]["removed_bytes"], 0)

    def reset_tmp_root(self):
        """清空系統暫存目錄（測試自己的那個）底下的所有項目，讓每個子測試都從乾淨的內容開始"""
        for entry_name in os.listdir(self.tmp_root):
            entry_path = os.path.join(self.tmp_root, entry_name)
            if os.path.isdir(entry_path) and not os.path.islink(entry_path):
                shutil.rmtree(entry_path)
            else:
                os.remove(entry_path)

    def create_core_dump_entries(self):
        """在系統暫存目錄放三個項目

        分別是 8192 位元組的 core dump 檔案、含一個 100 位元組檔案的 core.cache 資料夾，以及 700 位元組的一般檔案。
        """
        root = Path(self.tmp_root)
        (root / CORE_DUMP_NAME).write_bytes(b"c" * CORE_DUMP_BYTES)
        (root / CORE_DIR_NAME).mkdir()
        (root / CORE_DIR_NAME / CORE_DIR_FILE_NAME).write_bytes(b"d" * CORE_DIR_FILE_BYTES)
        (root / NOTES_NAME).write_bytes(b"n" * NOTES_BYTES)

    # spectra-scenario: backend-photo-extraction / Remove core dumps only inside Lambda
    # spectra-scenario: backend-photo-extraction / Remove core dumps only inside Lambda / core dump cleanup by environment
    def test_remove_core_dumps_only_inside_lambda(self):
        """只在 Lambda 裡刪除系統暫存目錄第一層的 core. 一般檔案，資料夾與其他檔案不動；Lambda 以外什麼都不刪

        範例表每列一個子測試，每列都從乾淨的系統暫存目錄與處理中的任務開始。
        擷取開始時（before_call）觀察系統暫存目錄第一層（專用目錄除外）剩下哪些項目，並檢查 start 紀錄的 removed_bytes。
        """
        # 擷取開始的當下記下外部狀態；worker 會吞掉擷取替身的例外，所以這裡只記錄，不斷言。每個子測試開始時清空
        observed: dict[str, Any] = {}

        def observe_extraction_start(blog_url: str):
            """擷取開始的當下：記下系統暫存目錄第一層（專用目錄除外）的項目名稱，由小到大排序"""
            observed["entry_names"] = sorted(name for name in os.listdir(self.tmp_root) if name != DEDICATED_DIR_NAME)

        self.backend.extraction.before_call = observe_extraction_start

        for case in CORE_DUMP_CLEANUP_CASES:
            with self.subTest(case_name=case.name):
                observed.clear()
                self.reset_tmp_root()
                self.create_core_dump_entries()
                self.seed_processing_job()
                if case.inside_lambda:
                    self.enter_lambda()
                else:
                    os.environ.pop("AWS_LAMBDA_FUNCTION_NAME", None)

                output = self.run_worker()

                self.assertEqual(
                    observed,
                    {"entry_names": sorted(case.entries_left)},
                    "擷取開始當下，系統暫存目錄第一層（專用目錄除外）應該只剩範例表上的項目",
                )
                records = self.resource_records(output)
                self.assertEqual([record["phase"] for record in records], ["start", "end"])
                start_record, end_record = records
                self.assertEqual(start_record["removed_bytes"], case.removed_bytes)
                # 開始前的清理已經處理完，擷取替身又沒有放新的 core 檔，所以結束時沒有東西可刪
                self.assertEqual(end_record["removed_bytes"], 0)
                # 資料夾與一般檔案兩個環境都不能動，連資料夾裡的檔案也還在
                self.assertTrue(os.path.isfile(os.path.join(self.tmp_root, CORE_DIR_NAME, CORE_DIR_FILE_NAME)))
                self.assertTrue(os.path.isfile(os.path.join(self.tmp_root, NOTES_NAME)))

    def create_tmp_entries(self) -> list[tuple[str, int]]:
        """在系統暫存目錄放 6 個大小各不相同的項目（3 個檔案、2 個含檔案的子目錄、1 個小檔案），回傳其中最大的 5 個

        子目錄的大小是底下所有檔案大小的加總（包括更深一層的子目錄）。

        Returns:
            最大的 5 個項目的（名稱, 位元組數），由大到小排列；最小的 tiny.bin 不在裡面
        """
        root = Path(self.tmp_root)
        (root / "tiny.bin").write_bytes(b"0" * 100)
        (root / "notes.log").write_bytes(b"0" * 700)
        (root / "big.bin").write_bytes(b"0" * 5000)
        (root / "huge.bin").write_bytes(b"0" * 9000)
        (root / "cache-dir").mkdir()
        (root / "cache-dir" / "a.bin").write_bytes(b"0" * 600)
        (root / "cache-dir" / "b.bin").write_bytes(b"0" * 600)
        (root / "profile-dir" / "nested").mkdir(parents=True)
        (root / "profile-dir" / "data.bin").write_bytes(b"0" * 3000)
        (root / "profile-dir" / "nested" / "more.bin").write_bytes(b"0" * 1000)
        return [("huge.bin", 9000), ("big.bin", 5000), ("profile-dir", 4000), ("cache-dir", 1200), ("notes.log", 700)]


if __name__ == "__main__":
    unittest.main()
