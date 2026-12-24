"""擷取 worker 不留下瀏覽器檔案與行程的測試：驗證 spec backend-photo-extraction 的
「Extraction worker leaves no browser files or processes behind」。

分三組：
- 瀏覽器在每條路徑都會關閉：用假的 sync_playwright 直接呼叫 download_images_from_naver_blog，
  檢查瀏覽器只關閉一次、專用暫存目錄已刪除、driver 啟動當下的 TMPDIR 是專用目錄，結束後 TMPDIR 已還原；
  另外檢查 driver 啟動當下 core 檔案大小的 soft limit 是 0（瀏覽器當掉也不寫 core dump），結束後已還原
- 開啟文章頁面不記網址：同樣用假的 sync_playwright 直接呼叫 download_images_from_naver_blog，
  驗證 spec backend-photo-extraction 的「The extraction worker does not record the article URL」：
  開著 DEBUG_MODE，擷取 log 與標準輸出都不含文章網址，照片網址照常記錄
- 清理與資源紀錄：經由 app.lambda_handler 送進擷取 worker 事件（除了特別註明的測試，擷取函式照舊換成替身），
  檢查開始前先停止上次留下的行程、再刪掉它的檔案（刪除失敗會再試一次），不在 Lambda 裡就不停止任何行程、
  不碰別的擷取的檔案，只在 Lambda 裡刪除系統暫存目錄的 core 檔並記下數量，以及開始與結束各印一行資源紀錄

不碰真的行程與真的 /tmp：/proc 換成暫存目錄做的假目錄，停止行程的函式換成替身，系統暫存目錄換成測試自己的暫存目錄。假的 Playwright 放在 browser_fakes.py，與其他擷取測試共用。
"""

import contextlib
import errno
import importlib
import io
import json
import os
import resource
import shutil
import tempfile
import unittest
from collections.abc import Callable
from dataclasses import dataclass
from pathlib import Path
from typing import Any
from unittest import mock

import playwright
from browser_fakes import FakeSyncPlaywright, PageBehavior
from flow_fakes import event_json_lines, freeze_time
from flow_wiring import install_backend_fakes

import helper

# 擷取模組要在 flow_wiring 匯入之後才取得：flow_wiring 經由 app 載入它，這裡只是取同一個模組，不會重複註冊 worker
naver_module = importlib.import_module("extraction.naver")
# 正式的擷取函式：install_backend_fakes 會把模組裡的它換成替身，要驗證 worker 真的啟動瀏覽器的測試再換回來
REAL_EXTRACTION = naver_module.download_images_from_naver_blog

# 測試用的部落格文章網址
BLOG_URL = "https://blog.naver.com/user/1"
# 擷取替身回報的圖片網址：只放一個，worker 的流程測試不在乎內容
IMAGE_URL = "https://postfiles.pstatic.net/blog/1.jpg?type=w3840"
# 這支測試使用的任務 ID；認領與寫回結果只接受小寫 UUID
JOB_ID = "00000000-0000-4000-8000-000000000041"
# 固定時鐘的時間（UTC 秒），也是任務文件的 created_at
NOW = 1_700_000_000
# 一般任務的有效秒數：任務文件的 expires_at 是 created_at 再加這麼多秒
JOB_LIFETIME_SECONDS = 300
# 在 Lambda 裡使用的專用暫存目錄的名稱：位於系統暫存目錄底下
DEDICATED_DIR_NAME = "naver-extraction"
# Lambda 以外，每次擷取自己建立的專用暫存目錄的名稱開頭，後面接隨機文字
OWN_DEDICATED_DIR_PREFIX = "naver-extraction-"
# 測試開始前先放進 TMPDIR 的哨兵值：擷取結束後 TMPDIR 必須恢復成它；它不是真的目錄，所以沒人該拿它來建檔案
ORIGINAL_TMPDIR = "/sentinel/original-tmpdir"
# 模擬在 Lambda 裡時，PLAYWRIGHT_BROWSERS_PATH 環境變數的值（與正式映像相同）
BROWSERS_PATH = "/ms-playwright"
# 模擬在 Lambda 裡時，AWS_LAMBDA_FUNCTION_NAME 環境變數的值
LAMBDA_FUNCTION_NAME = "photos"
# 假 /proc 裡「上一次擷取留下的瀏覽器行程」的 pid
LEFTOVER_PID = 424242
# 假 /proc 裡「上一次擷取留下的另一個瀏覽器行程」的 pid
OTHER_LEFTOVER_PID = 434343
# 假 /proc 裡「與瀏覽器無關的行程」的 pid
UNRELATED_PID = 313131
# 假 /proc 裡「上一次擷取留下的 Playwright driver 行程」的 pid
DRIVER_PID = 525252
# Playwright 套件內附的 driver 目錄：driver 的 Node.js 與指令檔都在這裡
DRIVER_DIR = os.path.join(os.path.dirname(playwright.__file__), "driver")
# 上一次擷取留下的 driver 行程的命令列：沒有提到 PLAYWRIGHT_BROWSERS_PATH，只提到套件內附的 driver 目錄
DRIVER_CMDLINE = (f"{DRIVER_DIR}/node", f"{DRIVER_DIR}/package/cli.js", "run-driver")
# 不能當成瀏覽器目錄的 PLAYWRIGHT_BROWSERS_PATH：0 是 Playwright 的特殊值，/ 是根目錄，照字面比對會誤停幾乎所有行程
UNSAFE_BROWSERS_PATHS = ("0", "/", "//")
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
        "removed_core_dumps",
        "stopped_processes",
        "tmp_used_bytes",
        "tmp_free_bytes",
        "largest_tmp_entries",
    }
)
# 資源紀錄裡必須是整數（而且不能是布林值）的五個欄位
INTEGER_FIELDS = ("removed_bytes", "removed_core_dumps", "stopped_processes", "tmp_used_bytes", "tmp_free_bytes")
# largest_tmp_entries 最多列出幾筆
LARGEST_ENTRY_LIMIT = 5
# 「Start the browser without core dumps」測試先設定的 core 檔案大小 soft limit（位元組）：1 MiB
CORE_LIMIT_BYTES = 1_048_576
# 系統暫存目錄裡模擬 Linux 核心寫出的 core dump 檔名：core.<程式名稱>.<行程編號>
CORE_DUMP_NAME = "core.chrome-headless.17"
# 上面那個 core dump 檔案的大小（位元組）
CORE_DUMP_BYTES = 8192
# 擷取途中才寫出的 core dump 檔名
LATE_CORE_DUMP_NAME = "core.chrome-headless.18"
# 上一次擷取留在專用目錄裡的檔案的大小（位元組）
LEFTOVER_FILE_BYTES = 4096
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
    """範例表「core dump cleanup by environment」的一列：執行環境，以及擷取開始時應該剩下的項目與刪除的大小、數量"""

    # 子測試名稱
    name: str
    # 是否模擬在 Lambda 裡（設定 AWS_LAMBDA_FUNCTION_NAME）
    inside_lambda: bool
    # 擷取開始時，系統暫存目錄第一層（不含專用目錄）應該剩下的項目名稱
    entries_left: tuple[str, ...]
    # start 資源紀錄應該報出的 removed_bytes
    removed_bytes: int
    # start 資源紀錄應該報出的 removed_core_dumps
    removed_core_dumps: int


# 範例表「core dump cleanup by environment」的全部兩列
CORE_DUMP_CLEANUP_CASES = (
    # 在 Lambda 裡：core dump 檔案被刪掉（8192 位元組），資料夾與一般檔案留著
    CoreDumpCleanupCase(
        name="inside_lambda",
        inside_lambda=True,
        entries_left=(CORE_DIR_NAME, NOTES_NAME),
        removed_bytes=CORE_DUMP_BYTES,
        removed_core_dumps=1,
    ),
    # 不在 Lambda 裡：什麼都不刪，三個項目都留著
    CoreDumpCleanupCase(
        name="outside_lambda",
        inside_lambda=False,
        entries_left=(CORE_DUMP_NAME, CORE_DIR_NAME, NOTES_NAME),
        removed_bytes=0,
        removed_core_dumps=0,
    ),
)


class CloseBrowserOnEveryPathTest(unittest.TestCase):
    """用假的 sync_playwright 直接呼叫擷取函式，驗證瀏覽器在每條路徑都會關閉、暫存目錄與 TMPDIR 都處理乾淨"""

    def assert_extraction_path(self, case: ExtractionPathCase, original_tmpdir: str | None, inside_lambda: bool):
        """執行範例表的一列，依序檢查五件事

        1. 擷取結果符合這一列
        2. 瀏覽器剛好啟動一個，而且只關閉一次
        3. driver 啟動當下的 TMPDIR 是專用目錄，而且那時它已經存在：在 Lambda 裡是固定的名稱，Lambda 以外後面接隨機文字
        4. 專用目錄在結束後不存在
        5. 結束後 TMPDIR 已還原成開始前的值

        Args:
            case: 範例表的一列
            original_tmpdir: 擷取開始前的 TMPDIR；None 代表開始前沒有設定
            inside_lambda: 是否模擬在 Lambda 裡（設定 AWS_LAMBDA_FUNCTION_NAME）
        """
        # 暫存目錄要在替換 tempfile.tempdir 與環境變數之前先建好，否則它會建在被替換的位置
        with tempfile.TemporaryDirectory() as tmp_root:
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
                if inside_lambda:
                    os.environ["AWS_LAMBDA_FUNCTION_NAME"] = LAMBDA_FUNCTION_NAME
                else:
                    os.environ.pop("AWS_LAMBDA_FUNCTION_NAME", None)

                result = naver_module.download_images_from_naver_blog(BLOG_URL, JOB_ID)

                # 要在環境變數還沒被 mock.patch.dict 還原之前讀，否則程式沒有還原 TMPDIR 的錯誤會被蓋掉
                tmpdir_after = os.environ.get("TMPDIR")
                entries_after = os.listdir(tmp_root)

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
            # (3) driver 啟動當下的 TMPDIR 是專用目錄，而且那時它已經存在
            self.assertEqual(len(fake.tmpdir_at_start), 1, "driver 應該只啟動一次")
            tmpdir_parent, tmpdir_name = os.path.split(fake.tmpdir_at_start[0])
            self.assertEqual(tmpdir_parent, tmp_root, "專用目錄應該在系統暫存目錄底下")
            if inside_lambda:
                self.assertEqual(tmpdir_name, DEDICATED_DIR_NAME)
            else:
                self.assertRegex(tmpdir_name, f"^{OWN_DEDICATED_DIR_PREFIX}.+")
            self.assertEqual(fake.tmpdir_was_directory_at_start, [True], "driver 啟動當下專用目錄應該已經存在")
            # (4) 專用目錄在結束後不存在：系統暫存目錄本來是空的，所以什麼都不該留下
            self.assertEqual(entries_after, [], "擷取結束後專用目錄應該已經刪除")
            # (5) 結束後 TMPDIR 已還原成開始前的值（原本沒有就仍然沒有）
            self.assertEqual(tmpdir_after, original_tmpdir, "擷取結束後 TMPDIR 應該還原成開始前的值")

    # spectra-scenario: backend-photo-extraction / Close the browser on every path out of the extraction
    # spectra-scenario: backend-photo-extraction / Close the browser on every path out of the extraction / extraction paths
    def test_close_browser_on_every_path_out_of_extraction(self):
        """範例表五列各一個子測試：瀏覽器剛好關閉一次、專用目錄結束後不存在、TMPDIR 的處理正確

        TMPDIR 的處理：driver 啟動當下是專用目錄，結束後還原成開始前的值。專用目錄在 Lambda 裡外的名稱不同，所以每列各跑一次。
        另外多一個子測試：擷取開始前原本沒有 TMPDIR 時，結束後仍然沒有。
        """
        for case in EXTRACTION_PATH_CASES:
            for inside_lambda in (True, False):
                with self.subTest(case_name=case.name, inside_lambda=inside_lambda):
                    self.assert_extraction_path(case, ORIGINAL_TMPDIR, inside_lambda)
        with self.subTest(case_name="tmpdir_was_unset_before_extraction"):
            self.assert_extraction_path(EXTRACTION_PATH_CASES[0], None, False)

    def test_extract_when_the_core_limit_cannot_be_set(self):
        """core 檔案大小的上限設定失敗：記進擷取 log，照常擷取到圖片網址，而且不嘗試還原沒有設定成功的上限"""
        helper.clear_logs()
        self.addCleanup(helper.clear_logs)
        # 暫存目錄要在替換 tempfile.tempdir 之前先建好
        with tempfile.TemporaryDirectory() as tmp_root:
            fake = FakeSyncPlaywright(EXTRACTION_PATH_CASES[0].behavior)
            with (
                mock.patch.object(tempfile, "tempdir", tmp_root),
                mock.patch.dict(os.environ),
                mock.patch.object(naver_module, "sync_playwright", fake),
                mock.patch.object(resource, "setrlimit", side_effect=OSError("測試用的失敗")) as set_limit,
            ):
                result = naver_module.download_images_from_naver_blog(BLOG_URL, JOB_ID)

        self.assertEqual(len(result.image_urls), EXTRACTION_PATH_CASES[0].expected_image_count)
        self.assertEqual(result.errors, [])
        self.assertEqual(set_limit.call_count, 1)
        messages = [entry.get("message", "") for entry in helper.get_logs()]
        self.assertTrue(any("上限設成 0 失敗" in message for message in messages), messages)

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
                result = naver_module.download_images_from_naver_blog(BLOG_URL, JOB_ID)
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
# 假頁面上兩張圖片擷取之後，擷取結果與 log 應該有的照片網址（縮圖的 type 參數換成 w3840），依假頁面上圖片元素的順序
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
                result = naver_module.download_images_from_naver_blog(MARKED_BLOG_URL, JOB_ID)

        # 瀏覽器只開啟過交給擷取函式的那個網址，沒有改寫、也沒有另外開啟其他網址
        self.assertEqual(fake.only_page.opened_urls, [MARKED_BLOG_URL])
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

    def observe_dedicated_dir_at_start(self) -> dict[str, Any]:
        """安排擷取開始（瀏覽器啟動）的當下記下專用目錄還在不在，回傳存放結果的 dict；擷取沒有開始時是空的"""
        observed: dict[str, Any] = {}

        def observe(blog_url: str):
            """擷取開始的當下：記下專用目錄還在不在；worker 會吞掉這裡的例外，所以只記錄、不斷言"""
            observed["dedicated_dir_exists"] = os.path.exists(self.dedicated_dir)

        self.backend.extraction.before_call = observe
        return observed

    # spectra-scenario: backend-photo-extraction / 行程停止之前一直寫檔時仍刪得掉
    # spectra-scenario: backend-photo-extraction / 行程停止之前一直寫檔時仍刪得掉 / 刪除的情況
    def test_remove_the_dedicated_dir_that_a_leftover_process_keeps_writing_to(self):
        """留下的行程還在寫檔時，刪除目錄會因為「目錄不是空的」而失敗：先停止行程再刪，仍失敗就再刪一次

        刪除目錄的函式換成替身，依範例表的兩種情況決定要不要失敗；等待 0.1 秒那一步也換成替身，只檢查秒數。
        """
        real_rmtree = shutil.rmtree
        # 行程停止之後，刪除專用目錄被呼叫過幾次
        attempts_after_stop = 0

        def fail_until_the_process_stops() -> bool:
            """留下的行程被停止之前，每次刪除都失敗"""
            return not self.stop_process.called

        def fail_once_after_the_process_stops() -> bool:
            """留下的行程被停止之前都失敗，停止之後的第一次也失敗"""
            nonlocal attempts_after_stop
            if not self.stop_process.called:
                return True
            attempts_after_stop += 1
            return attempts_after_stop == 1

        cases: tuple[tuple[str, Callable[[], bool], list[Any]], ...] = (
            ("行程停止之前都失敗", fail_until_the_process_stops, []),
            ("行程停止之後第一次仍失敗", fail_once_after_the_process_stops, [mock.call(0.1)]),
        )
        self.enter_lambda()
        self.write_proc_entry(str(LEFTOVER_PID), LEFTOVER_CMDLINE)
        for case_name, should_fail, expected_sleeps in cases:
            with self.subTest(case_name=case_name):
                attempts_after_stop = 0
                self.stop_process.reset_mock()
                self.seed_processing_job()
                os.makedirs(self.dedicated_dir)
                Path(self.dedicated_dir, "leftover.bin").write_bytes(b"x" * LEFTOVER_FILE_BYTES)
                observed = self.observe_dedicated_dir_at_start()

                def remove_tree(path: str, should_fail: Callable[[], bool] = should_fail):
                    """刪除專用目錄時依這個子測試的情況失敗，其他目錄照常刪除"""
                    if path == self.dedicated_dir and should_fail():
                        raise OSError(errno.ENOTEMPTY, "目錄不是空的")
                    real_rmtree(path)

                with (
                    mock.patch.object(self.browser_cleanup.shutil, "rmtree", remove_tree),
                    mock.patch.object(self.browser_cleanup.time, "sleep") as sleep,
                ):
                    output = self.run_worker()

                self.assertEqual(observed, {"dedicated_dir_exists": False})
                start_record = self.resource_records(output)[0]
                self.assertEqual(start_record["phase"], "start")
                self.assertEqual(start_record["removed_bytes"], LEFTOVER_FILE_BYTES)
                self.assertEqual(start_record["stopped_processes"], 1)
                self.assertEqual(sleep.call_args_list, expected_sleeps)

    def test_report_null_when_the_dedicated_dir_cannot_be_removed_twice(self):
        """兩次刪除都失敗才算失敗：start 的 removed_bytes 是 null（core 檔也列不出來時），任務照樣完成

        這是需求「Extraction worker leaves no browser files or processes behind」的補充，沒有對應的情境，所以不標 spectra-scenario。
        """
        self.enter_lambda()
        os.makedirs(self.dedicated_dir)
        failure = OSError(errno.ENOTEMPTY, "目錄不是空的")
        with (
            mock.patch.object(self.browser_cleanup.shutil, "rmtree", side_effect=failure) as remove_tree,
            mock.patch.object(self.browser_cleanup.time, "sleep"),
            mock.patch.object(self.browser_cleanup, "remove_core_dumps", side_effect=failure),
        ):
            output = self.run_worker()

        # 開始與結束的清理各試兩次；擷取函式是替身，不會另外刪除
        self.assertEqual(remove_tree.call_args_list, [mock.call(self.dedicated_dir)] * 4)
        for record in self.resource_records(output):
            self.assertEqual((record["removed_bytes"], record["removed_core_dumps"]), (None, None))
        self.assert_job_completed()

    def test_stop_no_more_processes_after_being_told_to_give_up(self):
        """有兩個留下的行程，停止第一個之後被告知放棄：第二個不會被停止，也不寫任何 debug 訊息

        擷取的逾時處理靠它放棄剩下的步驟（見 test_extraction_deadline.py）：那時看到的可能是下一次呼叫的瀏覽器。
        """
        self.enter_lambda()
        self.write_proc_entry(str(LEFTOVER_PID), LEFTOVER_CMDLINE)
        self.write_proc_entry(str(OTHER_LEFTOVER_PID), LEFTOVER_CMDLINE)
        failures: tuple[tuple[str, Exception | None, int], ...] = (
            ("第一個停止成功", None, 1),
            ("第一個停止失敗", PermissionError("測試用的失敗"), 0),
        )
        for case_name, failure, expected_count in failures:
            with self.subTest(case_name=case_name):
                self.stop_process.reset_mock()
                self.stop_process.side_effect = failure
                helper.clear_logs()
                self.addCleanup(helper.clear_logs)

                stopped_count = self.browser_cleanup.stop_leftover_browsers(
                    should_continue=lambda: not self.stop_process.called
                )

                self.assertEqual(self.stop_process.call_count, 1)
                self.assertEqual(stopped_count, expected_count)
                self.assertEqual(helper.get_logs(), [])

    # spectra-scenario: backend-photo-extraction / 擷取途中寫出的 core 檔記在 end
    def test_report_the_core_dump_written_during_the_extraction_at_the_end(self):
        """在 Lambda 裡：擷取途中才寫出一個 core 檔，start 的 removed_core_dumps 是 0、end 是 1，看得出擷取仍會寫出 core dump"""
        self.enter_lambda()
        late_core_dump = Path(self.tmp_root, LATE_CORE_DUMP_NAME)
        self.backend.extraction.before_call = lambda blog_url: late_core_dump.write_bytes(b"c" * CORE_DUMP_BYTES)

        output = self.run_worker()

        records = self.resource_records(output)
        self.assertEqual(
            [(record["phase"], record["removed_core_dumps"], record["removed_bytes"]) for record in records],
            [("start", 0, 0), ("end", 1, CORE_DUMP_BYTES)],
        )
        self.assertFalse(late_core_dump.exists())

    # spectra-scenario: backend-photo-extraction / 不在 Lambda 裡時不碰別的擷取的檔案
    def test_leave_the_files_of_other_extractions_outside_lambda(self):
        """不在 Lambda 裡：連續兩次擷取各用自己的目錄、只刪自己的，也不把系統暫存目錄的檔名寫進紀錄與保存的 log

        這裡執行正式的擷取函式，只有瀏覽器是假的，才看得到每次啟動瀏覽器用的 TMPDIR。
        """
        self.assertNotIn("AWS_LAMBDA_FUNCTION_NAME", os.environ)
        files_of_others = [
            Path(self.tmp_root, "naver-extraction", "other.bin"),
            Path(self.tmp_root, "naver-extraction-other", "other.bin"),
            Path(self.tmp_root, "private-notes.txt"),
        ]
        for path in files_of_others:
            path.parent.mkdir(exist_ok=True)
            path.write_bytes(b"x")
        entries_before = sorted(os.listdir(self.tmp_root))
        fake = FakeSyncPlaywright(EXTRACTION_PATH_CASES[0].behavior)
        self.enterContext(mock.patch.object(naver_module, "download_images_from_naver_blog", REAL_EXTRACTION))
        self.enterContext(mock.patch.object(naver_module, "sync_playwright", fake))

        for _ in range(2):
            self.seed_processing_job()
            output = self.run_worker()

            self.assertEqual([record["largest_tmp_entries"] for record in self.resource_records(output)], [[], []])
            stored_log = self.backend.s3.read_bytes(f"jobs/{JOB_ID}/{JOB_ID}_logs.json").decode("utf-8")
            self.assertNotIn("private-notes.txt", stored_log)
            # 擷取之後，自己的目錄已經刪除，別人的三個檔案都還在
            self.assertEqual(sorted(os.listdir(self.tmp_root)), entries_before)
            self.assertEqual([path.exists() for path in files_of_others], [True, True, True])

        self.assertEqual(len(fake.tmpdir_at_start), 2)
        self.assertEqual(len(set(fake.tmpdir_at_start)), 2, "兩次擷取應該各用自己的目錄")
        for tmpdir in fake.tmpdir_at_start:
            self.assertRegex(os.path.basename(tmpdir), f"^{OWN_DEDICATED_DIR_PREFIX}.+")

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

        最大的暫存項目最多 5 筆，依大小由大到小，而且是事先放進去的 6 個項目裡最大的 5 個；只有在 Lambda 裡才會列出，所以先模擬 Lambda。
        """
        self.enter_lambda()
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

    def test_stop_the_driver_left_by_an_earlier_extraction(self):
        """在 Lambda 裡：命令列只提到 Playwright 套件內附 driver 目錄的行程也會被停止，無關的行程不會

        拿掉 PLAYWRIGHT_BROWSERS_PATH，確定只靠 driver 目錄比對。
        """
        self.enter_lambda()
        os.environ.pop("PLAYWRIGHT_BROWSERS_PATH")
        self.write_proc_entry(str(DRIVER_PID), DRIVER_CMDLINE)
        self.write_proc_entry(str(UNRELATED_PID), UNRELATED_CMDLINE)

        output = self.run_worker()

        self.assertEqual({stop_call.args for stop_call in self.stop_process.call_args_list}, {(DRIVER_PID,)})
        self.assertEqual(self.resource_records(output)[0]["stopped_processes"], 1)

    def test_stop_no_unrelated_process_when_the_browsers_path_is_unsafe(self):
        """PLAYWRIGHT_BROWSERS_PATH 是 0 或根目錄時不拿來比對：就算在 Lambda 裡，無關的行程也不會被停止"""
        self.enter_lambda()
        self.write_proc_entry(str(UNRELATED_PID), UNRELATED_CMDLINE)
        for browsers_path in UNSAFE_BROWSERS_PATHS:
            with self.subTest(browsers_path=browsers_path):
                self.seed_processing_job()
                os.environ["PLAYWRIGHT_BROWSERS_PATH"] = browsers_path

                output = self.run_worker()

                self.stop_process.assert_not_called()
                self.assertEqual([record["stopped_processes"] for record in self.resource_records(output)], [0, 0])

    def assert_job_completed(self):
        """把 worker 送出的 complete 交給任務服務執行，檢查任務是 completed：清理出錯不影響擷取結果"""
        self.backend.run_dispatched_workers()
        self.assertEqual(self.backend.s3.read_json(f"jobs/{JOB_ID}/{JOB_ID}_results.json")["status"], "completed")

    def test_complete_the_job_when_disk_usage_cannot_be_measured(self):
        """量不到暫存空間時：兩行紀錄照印、欄位不變，兩個空間欄位是 null，其他數字照常，任務照樣完成"""
        failure = OSError("測試用的失敗")
        with mock.patch.object(self.browser_cleanup, "measure_disk_usage", side_effect=failure):
            output = self.run_worker()

        records = self.resource_records(output)
        self.assertEqual([record["phase"] for record in records], ["start", "end"])
        for record in records:
            with self.subTest(phase=record["phase"]):
                self.assertEqual(set(record), RESOURCE_FIELDS)
                self.assertIsNone(record["tmp_used_bytes"])
                self.assertIsNone(record["tmp_free_bytes"])
                self.assertEqual((record["removed_bytes"], record["stopped_processes"]), (0, 0))
        self.assert_job_completed()

    def test_remove_core_dumps_when_the_dedicated_dir_cannot_be_removed(self):
        """專用目錄刪除失敗時：core 檔照樣刪掉並計入 start 的 removed_bytes，任務照樣完成"""
        self.enter_lambda()
        core_dump = Path(self.tmp_root, CORE_DUMP_NAME)
        core_dump.write_bytes(b"c" * CORE_DUMP_BYTES)
        failure = OSError("測試用的失敗")
        with mock.patch.object(self.browser_cleanup, "remove_leftover_dedicated_directory", side_effect=failure):
            output = self.run_worker()

        records = self.resource_records(output)
        self.assertEqual([record["phase"] for record in records], ["start", "end"])
        self.assertEqual([record["removed_bytes"] for record in records], [CORE_DUMP_BYTES, 0])
        self.assertEqual([record["removed_core_dumps"] for record in records], [1, 0])
        self.assertFalse(core_dump.exists())
        self.assert_job_completed()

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
        擷取開始時（before_call）觀察系統暫存目錄第一層（專用目錄除外）剩下哪些項目，並檢查 start 紀錄的大小與數量。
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
                self.assertEqual(start_record["removed_core_dumps"], case.removed_core_dumps)
                # 開始前的清理已經處理完，擷取替身又沒有放新的 core 檔，所以結束時沒有東西可刪
                self.assertEqual((end_record["removed_bytes"], end_record["removed_core_dumps"]), (0, 0))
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
