"""一般擷取的結果測試：驗證 spec backend-photo-extraction 的需求
「Extraction counts and orders photos by the article's image elements」（擷取依文章裡的圖片元素計算張數與排序）。

做法：用 browser_fakes.py 的假 Playwright 取代擷取模組的 sync_playwright，直接呼叫 download_images_from_naver_blog，
再比對回傳的完整結果（圖片網址清單含順序、三個張數與錯誤清單），不以有沒有拋錯來判斷。spec 的四個情境各一個測試：
- 檔名帶時間戳的照片：每張照片都照文章順序回傳，張數就是圖片元素的數量
- 保留文章裡的照片順序：檔名的數字不是遞增、或根本沒有數字，順序都不變
- 讀不到可用網址的圖片元素算失敗：只回傳可用的網址，失敗的元素各記一筆說明它是第幾張
- 重複的照片網址只算一次：同一張照片的兩種尺寸去重後只剩一筆

同一個需求另有兩個測試，涵蓋需求內文裡、情境範例沒有用到的規則：
- data-lazy-src 是空字串時改讀 src：空字串和沒有這個屬性一樣，src 也讀不到可用網址才算失敗
- 等到圖片但一個圖片元素都沒有：三個張數都是 0、沒有網址，錯誤只有「未找到任何圖片」

瀏覽器的主機限制與離開 Naver 的處理也在這裡驗證，用的是同一個假 Playwright：
- 瀏覽器啟動時帶著主機限制（BrowserLaunchTest）
- 被擋下的導覽留下紀錄，文章頁面離開 Naver 時以固定說明失敗（BlockedNavigationTest）
- 只從這篇文章的頁面讀取照片，不存在的文章以固定說明與失敗種類結束（ArticlePageResultTest）；
  讀取照片的途中整個頁面被帶走，或錯誤比新的網址早到時，也說明讀不到這篇文章，不顯示瀏覽器的英文訊息
- 沒有 egjs-visible 標記的圖片不擷取，只在擷取 log 記下數量（UnmarkedPhotoLogTest）
真實的 Chromium 會不會真的擋下、會不會送出這些事件，由 test_extraction_in_chromium.py 驗證。

時間戳那個測試比較特別：舊的算法會從檔名的長數字推算「應有幾張」，並建出一個跟那個數字一樣大的集合而用完記憶體，
所以測試在 Linux 上呼叫擷取之前，暫時把這個測試行程的位址空間上限調成「目前大小再加 256 MiB」，呼叫結束後還原；
不是 Linux、或設不了上限時略過這個測試，而且一定不呼叫擷取，免得舊的算法吃光主機的記憶體。
其他測試在測試行程裡直接執行，不調整上限。

測試只動到自己的暫存目錄與環境變數：擷取的專用暫存目錄落在測試自己建立的暫存目錄裡，結束後環境變數一律還原。
"""

import contextlib
import importlib
import io
import json
import os
import re
import resource
import sys
import tempfile
import threading
import unittest
from dataclasses import dataclass
from pathlib import Path
from typing import Any
from unittest import mock

import flow_wiring  # noqa: F401 — 先讓 flow_wiring 設好測試用的環境變數並經由 app 載入擷取模組，這支測試只取同一個模組
from browser_fakes import (
    DepartureMoment,
    FailedRequest,
    FakeSyncPlaywright,
    FrameKind,
    PageBehavior,
    PageDialog,
    PageEvent,
    PageResponse,
)
from flow_fakes import event_json_lines

import helper
from data_models import DownloadResult, JobFailureCategory
from extraction.browser_hosts import LAUNCH_ARGUMENTS

# 擷取模組要在 flow_wiring 匯入之後才取得：flow_wiring 經由 app 載入它，這裡只是取同一個模組，不會重複註冊 worker；
# 測試再用 mock 把它的 sync_playwright 換成假的
naver_module = importlib.import_module("extraction.naver")

# 測試用的部落格文章網址：任何合格的單篇文章網址都可以，假的頁面不會真的連線
BLOG_URL = "https://blog.naver.com/user/1"
# 測試用的任務 ID，只會出現在被擋下的導覽那行紀錄裡
JOB_ID = "00000000-0000-4000-8000-000000000011"
# 被擋下的導覽那行紀錄的事件名稱
BLOCKED_NAVIGATION_EVENT = "extraction_navigation_blocked"
# 文章頁面被帶離 Naver、沒有取得照片時，給使用者看的固定說明
LEFT_NAVER_MESSAGE = "文章頁面轉往 Naver 以外的網站，無法擷取照片。"
# 文章不存在時，給使用者看的固定說明
ARTICLE_NOT_FOUND_MESSAGE = "找不到這篇文章，可能已被刪除，或網址有誤。"
# 要讀取的框架已經不是這篇文章時，給使用者看的固定說明
ARTICLE_UNREADABLE_MESSAGE = "無法讀取這篇文章，請確認網址是否正確，或稍後再試。"
# 文章內容所在的 iframe 載入的網址（帶著 Naver 自己加的參數），仍是這篇文章
POST_VIEW_URL = "https://blog.naver.com/PostView.naver?blogId=user&logNo=1&redirect=Dlog"
# 同一個部落格的文章列表：看不到的文章會被 Naver 帶到這裡
POST_LIST_URL = "https://blog.naver.com/PostList.naver?blogId=user"
# Naver 部落格的首頁：文章不存在時，Naver 會把整個頁面帶到這裡
SECTION_HOME_URL = "https://section.blog.naver.com/"
# Naver 對已刪除的文章跳出的說明
DELETED_NOTICE = "게시물이 삭제되었거나 다른 페이지로 변경되었습니다."
# Naver 對不公開的文章跳出的說明（意思是「不公開的文章」）
PRIVATE_NOTICE = "비공개 글 입니다."
# 內嵌的文章頁回 404
POST_VIEW_NOT_FOUND = PageResponse(POST_VIEW_URL, 404, frame=FrameKind.CHILD)
# 頁面上兩個帶網址的圖片元素
TWO_IMAGE_ELEMENTS = (
    {"data-lazy-src": "https://postfiles.pstatic.net/a/1.jpg?type=w80_blur"},
    {"data-lazy-src": "https://postfiles.pstatic.net/a/2.jpg?type=w80_blur"},
)
# 上面兩個圖片元素擷取之後的照片網址，依文章順序
TWO_IMAGE_URLS = [
    "https://postfiles.pstatic.net/a/1.jpg?type=w3840",
    "https://postfiles.pstatic.net/a/2.jpg?type=w3840",
]
# 調低位址空間上限時，在測試行程「目前的位址空間」之上多留的位元組數：256 MiB。
# 正確的程式處理幾個圖片元素只多用極少的記憶體，離這個上限很遠；舊的算法在多用掉這麼多之前就會因記憶體不足而中止
ADDRESS_SPACE_MARGIN_BYTES = 256 * 1024 * 1024
# 讀取測試行程目前位址空間大小的檔案路徑（只有 Linux 有）
PROCESS_STATUS_PATH = "/proc/self/status"
# 在上面那個檔案裡找「目前位址空間大小」那一行：VmSize，單位是 kB
VIRTUAL_MEMORY_SIZE_PATTERN = re.compile(r"^VmSize:\s+(\d+)\s*kB", re.MULTILINE)


def run_extraction(behavior: PageBehavior) -> DownloadResult:
    """依 behavior 建立假的 Playwright 並執行一次擷取，回傳擷取結果；只在乎結果的測試用這個

    Args:
        behavior: 假頁面要做出的反應，主要是頁面上有哪些圖片元素

    Returns:
        擷取函式回傳的完整結果
    """
    return run_extraction_with(FakeSyncPlaywright(behavior))


def run_extraction_with(fake: FakeSyncPlaywright) -> DownloadResult:
    """在隔離的環境裡，用傳進來的假 Playwright 直接呼叫一次擷取，回傳擷取結果；擷取之後還要檢查假瀏覽器的測試用這個

    隔離的做法比照 test_browser_cleanup.py：擷取的專用暫存目錄落在測試自己建立的暫存目錄裡，
    環境變數在離開前一律還原，不碰真的 /tmp，也不啟動真的瀏覽器。

    Args:
        fake: 取代 sync_playwright 的假物件，擷取之後可以從它檢查啟動參數與頁面的紀錄

    Returns:
        擷取函式回傳的完整結果
    """
    # 暫存目錄要在替換 tempfile.tempdir 與環境變數之前先建好，否則它會建在被替換的位置
    with tempfile.TemporaryDirectory() as temporary_root:
        with (
            mock.patch.object(tempfile, "tempdir", temporary_root),
            mock.patch.dict(os.environ),
            mock.patch.object(naver_module, "sync_playwright", fake),
        ):
            return naver_module.download_images_from_naver_blog(BLOG_URL, JOB_ID)


class ExtractionResultTest(unittest.TestCase):
    """用假的 sync_playwright 直接呼叫擷取函式，驗證回傳的照片網址、順序與三個張數都只依圖片元素決定"""

    def assert_extraction_result(
        self,
        result: DownloadResult,
        *,
        image_urls: list[str],
        total_images: int,
        successful_downloads: int,
        failure_downloads: int,
        errors: list[str],
    ):
        """逐欄比對擷取結果；某一欄不符時，其他欄位仍會繼續比對，一次看到全部不符的地方

        Args:
            result: 擷取函式回傳的完整結果
            image_urls: 期待的完整圖片網址清單，順序也要一致
            total_images: 期待的 total_images
            successful_downloads: 期待的 successful_downloads
            failure_downloads: 期待的 failure_downloads
            errors: 期待的完整錯誤清單，順序也要一致
        """
        with self.subTest(field="image_urls"):
            self.assertEqual(
                result.image_urls,
                image_urls,
                f"image_urls 應該依文件順序、完整列出每張照片的網址，完整結果：{result}",
            )
        with self.subTest(field="total_images"):
            self.assertEqual(
                result.total_images,
                total_images,
                f"total_images 應該等於 successful_downloads 加 failure_downloads，完整結果：{result}",
            )
        with self.subTest(field="successful_downloads"):
            self.assertEqual(
                result.successful_downloads,
                successful_downloads,
                f"successful_downloads 應該是 image_urls 裡不重複網址的數量，完整結果：{result}",
            )
        with self.subTest(field="failure_downloads"):
            self.assertEqual(
                result.failure_downloads,
                failure_downloads,
                f"failure_downloads 應該是讀不到可用網址的圖片元素數量，完整結果：{result}",
            )
        with self.subTest(field="errors"):
            self.assertEqual(
                result.errors,
                errors,
                f"errors 應該依元素順序，每個讀不到可用網址的圖片元素各一筆，完整結果：{result}",
            )

    def lower_address_space_limit(self):
        """暫時把測試行程的位址空間上限調成「目前大小再加 256 MiB」，測試結束時還原

        做法：讀 /proc/self/status 的 VmSize（測試行程當下的位址空間），把 RLIMIT_AS 的 soft limit 設成
        「VmSize 加 256 MiB」；原本的 soft limit 不是無限大時，取兩者較小的值。hard limit 不變。
        設好之後馬上用 addCleanup 登記還原，把 soft limit 與 hard limit 都回到原本的值。

        不是 Linux、讀不到 /proc/self/status、找不到 VmSize，或 resource.setrlimit 拋出錯誤時，
        整個測試以 skipTest 略過（這個函式不會回來），呼叫端因此一定不會在沒有上限的情況下執行擷取。

        上限管的是整個行程，所以調低之前先確認沒有別的執行緒：前面的測試留下的執行緒（例如沒有取消的 threading.Timer）
        在這段期間配置記憶體也會失敗，還會占用多留的位址空間。有的話測試直接失敗並列出它們，要去修留下執行緒的測試。
        """
        if not sys.platform.startswith("linux"):
            self.skipTest(f"位址空間上限只在 Linux 上可靠，目前的平台是 {sys.platform}，略過這個測試")
        try:
            status_text = Path(PROCESS_STATUS_PATH).read_text(encoding="utf-8")
        except OSError as error:
            self.skipTest(f"讀不到 {PROCESS_STATUS_PATH}，沒辦法算出位址空間上限，略過這個測試：{error}")
        virtual_memory_size_match = VIRTUAL_MEMORY_SIZE_PATTERN.search(status_text)
        if virtual_memory_size_match is None:
            self.skipTest(f"{PROCESS_STATUS_PATH} 裡找不到 VmSize，沒辦法算出位址空間上限，略過這個測試")
        self.assertEqual(
            threading.active_count(),
            1,
            f"調低位址空間上限時不能有別的執行緒，請修正留下它們的測試：{threading.enumerate()}",
        )
        # 測試行程目前的位址空間大小（位元組）：/proc 裡的單位是 kB，一 kB 是 1024 位元組
        virtual_memory_size_bytes = int(virtual_memory_size_match.group(1)) * 1024
        original_soft, original_hard = resource.getrlimit(resource.RLIMIT_AS)
        # 要設定的新 soft limit：目前的位址空間再加 256 MiB；原本的 soft limit 更小時，不調高它
        new_soft = virtual_memory_size_bytes + ADDRESS_SPACE_MARGIN_BYTES
        if original_soft != resource.RLIM_INFINITY:
            new_soft = min(new_soft, original_soft)
        try:
            resource.setrlimit(resource.RLIMIT_AS, (new_soft, original_hard))
        except (ValueError, OSError) as error:
            self.skipTest(f"沒辦法把位址空間上限調成 {new_soft} 位元組，略過這個測試：{error}")
        self.addCleanup(resource.setrlimit, resource.RLIMIT_AS, (original_soft, original_hard))

    # spectra-scenario: backend-photo-extraction / Count photos whose file names hold timestamps
    # spectra-scenario: backend-photo-extraction / Count photos whose file names hold timestamps / three timestamp file names
    def test_count_photos_whose_file_names_hold_timestamps(self):
        """三張檔名帶時間戳的照片，都依文件順序原樣回傳，張數就是圖片元素的數量 3

        為什麼要暫時調低位址空間上限：舊的算法會把檔名裡的長數字（例如 1795580883373）當成序號，
        建出一個跟它一樣大的集合，把機器的記憶體用光。調低上限（目前大小再加 256 MiB）之後，
        舊的算法會在幾秒內因為記憶體不足而中止，而不是拖垮執行測試的主機；正確的程式不依檔名數字計算，不受影響。

        為什麼只能比對回傳結果：舊的程式把這段計算放在 try 裡，外層的 except Exception 會接住 MemoryError，
        函式照常回傳 total_images 0、image_urls 空、errors 只有一個空字串（MemoryError 沒有說明文字）的結果，
        行程不會結束，也不會拋出錯誤。所以不能用有沒有拋錯或結束碼判斷，只能比對完整的回傳結果。

        非 Linux 為什麼可以略過：位址空間上限只在 Linux 上可靠，設不了上限就不執行，避免舊的算法吃光主機的記憶體；
        依檔名數字推算的回歸，仍會被另外三個測試（順序、失敗數、重複網址）抓到。
        """
        self.lower_address_space_limit()

        result = run_extraction(
            PageBehavior(
                image_elements=(
                    {"data-lazy-src": "https://postfiles.pstatic.net/a/900_1795580883373.jpg?type=w80_blur"},
                    {"data-lazy-src": "https://postfiles.pstatic.net/a/KakaoTalk_20261204_165701910.jpg?type=w80_blur"},
                    {"data-lazy-src": "https://postfiles.pstatic.net/a/IMG_20261120_172811.jpg?type=w80_blur"},
                ),
            )
        )

        self.assertTrue(
            result.image_urls,
            "沒有取得任何照片：可能是又依檔名的數字推算張數而用完記憶體，也可能是位址空間上限太緊"
            f"（目前多留 {ADDRESS_SPACE_MARGIN_BYTES} 位元組，擷取多開執行緒或延遲匯入大型套件時要調大），完整結果：{result}",
        )
        self.assert_extraction_result(
            result,
            image_urls=[
                "https://postfiles.pstatic.net/a/900_1795580883373.jpg?type=w3840",
                "https://postfiles.pstatic.net/a/KakaoTalk_20261204_165701910.jpg?type=w3840",
                "https://postfiles.pstatic.net/a/IMG_20261120_172811.jpg?type=w3840",
            ],
            total_images=3,
            successful_downloads=3,
            failure_downloads=0,
            errors=[],
        )

    # spectra-scenario: backend-photo-extraction / Keep the article order of the photos
    # spectra-scenario: backend-photo-extraction / Keep the article order of the photos / numbers out of order
    def test_keep_the_article_order_of_the_photos(self):
        """檔名的數字不是遞增、而且有一張檔名沒有數字時，照片仍依文章裡的順序回傳，沒有數字的那張留在原位

        四張照片在文章裡的順序是 3.jpg、photo.jpg、1.jpg、2.jpg；舊的算法會依檔名數字重排成
        1.jpg、2.jpg、3.jpg、photo.jpg。
        """
        result = run_extraction(
            PageBehavior(
                image_elements=(
                    {"data-lazy-src": "https://postfiles.pstatic.net/a/3.jpg?type=w80_blur"},
                    {"data-lazy-src": "https://postfiles.pstatic.net/a/photo.jpg?type=w80_blur"},
                    {"data-lazy-src": "https://postfiles.pstatic.net/a/1.jpg?type=w80_blur"},
                    {"data-lazy-src": "https://postfiles.pstatic.net/a/2.jpg?type=w80_blur"},
                ),
            )
        )

        self.assert_extraction_result(
            result,
            image_urls=[
                "https://postfiles.pstatic.net/a/3.jpg?type=w3840",
                "https://postfiles.pstatic.net/a/photo.jpg?type=w3840",
                "https://postfiles.pstatic.net/a/1.jpg?type=w3840",
                "https://postfiles.pstatic.net/a/2.jpg?type=w3840",
            ],
            total_images=4,
            successful_downloads=4,
            failure_downloads=0,
            errors=[],
        )

    # spectra-scenario: backend-photo-extraction / Count an image element without a usable URL as a failure
    # spectra-scenario: backend-photo-extraction / Count an image element without a usable URL as a failure / a mix of usable and unusable elements
    def test_count_an_image_element_without_a_usable_url_as_a_failure(self):
        """四個圖片元素裡，兩個讀得到可用網址、兩個讀不到：只回傳可用的網址，讀不到的各算一次失敗並記下它是第幾張

        四個元素依序是：data-lazy-src 有網址、完全沒有屬性、src 是 data: 開頭的網址（不是 http 開頭，不能用）、
        只有 src 而且是 http 開頭的網址。舊的算法會因為檔名裡沒有數字，把失敗數算成元素總數 4。
        """
        result = run_extraction(
            PageBehavior(
                image_elements=(
                    {"data-lazy-src": "https://postfiles.pstatic.net/a/one.jpg?type=w80_blur"},
                    {},
                    {"src": "data:image/gif;base64,R0lGODlhAQABAAAAACw="},
                    {"src": "https://postfiles.pstatic.net/a/four.jpg?type=w80_blur"},
                ),
            )
        )

        self.assert_extraction_result(
            result,
            image_urls=[
                "https://postfiles.pstatic.net/a/one.jpg?type=w3840",
                "https://postfiles.pstatic.net/a/four.jpg?type=w3840",
            ],
            total_images=4,
            successful_downloads=2,
            failure_downloads=2,
            errors=["第2張圖片無法取得 URL", "第3張圖片無法取得 URL"],
        )

    # spectra-scenario: backend-photo-extraction / Count a repeated photo URL once
    # spectra-scenario: backend-photo-extraction / Count a repeated photo URL once / the same photo in two sizes
    def test_count_a_repeated_photo_url_once(self):
        """同一張照片以兩種尺寸出現在文章裡，換成原圖尺寸之後網址相同，只留一筆，重複的那個元素不算成功也不算失敗

        舊的算法會用元素總數 2 當作 total_images，並把「少了」的那一張算成失敗 1。
        """
        result = run_extraction(
            PageBehavior(
                image_elements=(
                    {"data-lazy-src": "https://postfiles.pstatic.net/a/1.jpg?type=w80_blur"},
                    {"data-lazy-src": "https://postfiles.pstatic.net/a/1.jpg?type=w966"},
                ),
            )
        )

        self.assert_extraction_result(
            result,
            image_urls=["https://postfiles.pstatic.net/a/1.jpg?type=w3840"],
            total_images=1,
            successful_downloads=1,
            failure_downloads=0,
            errors=[],
        )

    def test_read_src_when_data_lazy_src_is_empty(self):
        """data-lazy-src 是空字串時改讀 src：src 是可用的網址就算成功，src 沒有或不是 http 開頭就算失敗

        需求寫的是 data-lazy-src「沒有或是空的」都改讀 src，情境範例只用到「沒有」，這裡補上「空的」。
        三個元素的 data-lazy-src 都是空字串，src 依序是：http 開頭的網址、沒有 src、data: 開頭的網址。
        第三個元素確認空的 data-lazy-src 真的退回去讀 src，再由「是不是 http 開頭」判定失敗。
        """
        result = run_extraction(
            PageBehavior(
                image_elements=(
                    {"data-lazy-src": "", "src": "https://postfiles.pstatic.net/a/empty_lazy.jpg?type=w80_blur"},
                    {"data-lazy-src": ""},
                    {"data-lazy-src": "", "src": "data:image/gif;base64,R0lGODlhAQABAAAAACw="},
                ),
            )
        )

        self.assert_extraction_result(
            result,
            image_urls=["https://postfiles.pstatic.net/a/empty_lazy.jpg?type=w3840"],
            total_images=3,
            successful_downloads=1,
            failure_downloads=2,
            errors=["第2張圖片無法取得 URL", "第3張圖片無法取得 URL"],
        )

    def test_return_zero_counts_when_no_image_element_is_found(self):
        """等圖片元素成功、但頁面上一個圖片元素都沒有：三個張數都是 0、沒有網址，錯誤只有「未找到任何圖片」

        這是需求內文最後一句的規則，沒有對應的情境範例；test_browser_cleanup.py 同一條路徑的測試只比對網址數與錯誤，
        這裡逐欄比對五個值。
        """
        result = run_extraction(PageBehavior(image_elements=()))

        self.assert_extraction_result(
            result,
            image_urls=[],
            total_images=0,
            successful_downloads=0,
            failure_downloads=0,
            errors=["未找到任何圖片"],
        )


def run_extraction_and_collect_blocked_navigations(
    behavior: PageBehavior,
) -> tuple[DownloadResult, list[dict[str, Any]], str]:
    """在沒開 DEBUG_MODE 的情況下執行一次擷取，另外收集標準輸出裡被擋下的導覽的紀錄

    Args:
        behavior: 假頁面要做出的反應

    Returns:
        擷取結果、每一行 extraction_navigation_blocked 紀錄解析後的內容，以及標準輸出的全文
    """
    output = io.StringIO()
    with mock.patch.dict(os.environ), contextlib.redirect_stdout(output):
        # 這行紀錄不受 DEBUG_MODE 影響，所以在沒開的時候驗證
        os.environ.pop("DEBUG_MODE", None)
        result = run_extraction(behavior)
    records = [json.loads(line) for line in event_json_lines(output.getvalue(), BLOCKED_NAVIGATION_EVENT)]
    return result, records, output.getvalue()


@dataclass(frozen=True)
class BlockedNavigationCase:
    """spec 範例表「被擋下的請求與紀錄」的一列：失敗的請求，以及應該印出的紀錄"""

    # 子測試名稱
    name: str
    # 等圖片時依序失敗的請求
    events: tuple[PageEvent, ...]
    # 應該印出的紀錄的 main_frame 與 hosts；None 代表不該印出紀錄
    expected: tuple[bool, list[str]] | None


# spec 範例表「被擋下的請求與紀錄」的每一列
BLOCKED_NAVIGATION_CASES = (
    BlockedNavigationCase(name="沒有", events=(), expected=None),
    BlockedNavigationCase(
        name="只有圖片",
        events=(FailedRequest("https://external.test/a.jpg", is_navigation=False),),
        expected=None,
    ),
    BlockedNavigationCase(
        name="iframe 前往同一個小工具共 5 次",
        events=(FailedRequest("https://widget.test/w?id=1", frame=FrameKind.CHILD),) * 5,
        expected=(False, ["widget.test"]),
    ),
    BlockedNavigationCase(
        name="iframe 依序前往 7 個主機",
        events=tuple(FailedRequest(f"https://h{number}.test/", frame=FrameKind.CHILD) for number in range(1, 8)),
        expected=(False, ["h1.test", "h2.test", "h3.test", "h4.test", "h5.test"]),
    ),
    BlockedNavigationCase(
        name="讀不到所屬的框架",
        events=(FailedRequest("https://external.test/", frame=FrameKind.UNREADABLE),),
        expected=(False, ["external.test"]),
    ),
)


class BlockedNavigationTest(unittest.TestCase):
    """用假的 sync_playwright 送出失敗的請求，驗證被擋下的導覽怎麼影響擷取結果與紀錄"""

    # spectra-scenario: backend-photo-extraction / 文章頁面離開 Naver 而沒有照片
    # spectra-scenario: backend-photo-extraction / 文章頁面離開 Naver 而沒有照片 / 離開 Naver 的時機
    def test_fail_with_a_fixed_message_when_the_article_page_leaves_naver(self):
        """最上層框架前往外部主機而沒有照片：錯誤只有固定說明，沒有瀏覽器的英文訊息，並印出一行紀錄"""
        blocked = (FailedRequest("https://external.test/landing"),)
        cases = {
            "開啟文章時就被帶走": PageBehavior(
                events_on_goto=blocked,
                goto_error=Exception(f"Page.goto: net::ERR_NAME_NOT_RESOLVED at {BLOG_URL}"),
            ),
            "圖片出現之前被帶走": PageBehavior(
                events_on_image_wait=blocked,
                image_wait_error=naver_module.PlaywrightTimeoutError("Timeout 10000ms exceeded"),
            ),
        }
        for name, behavior in cases.items():
            with self.subTest(name=name):
                result, records, _ = run_extraction_and_collect_blocked_navigations(behavior)

                self.assertEqual(result.errors, [LEFT_NAVER_MESSAGE])
                self.assertEqual(result.image_urls, [])
                self.assertEqual(
                    (result.total_images, result.successful_downloads, result.failure_downloads), (0, 0, 0)
                )
                self.assertEqual(
                    records,
                    [
                        {
                            "event": BLOCKED_NAVIGATION_EVENT,
                            "job_id": JOB_ID,
                            "main_frame": True,
                            "hosts": ["external.test"],
                        }
                    ],
                )

    def test_reset_the_counts_when_the_page_left_naver_without_a_usable_url(self):
        """有圖片元素、但都讀不到網址時，離開 Naver 的結果一樣是三個 0 與固定說明，不混入逐張的錯誤"""
        result, _, _ = run_extraction_and_collect_blocked_navigations(
            PageBehavior(image_elements=({},), events_on_image_wait=(FailedRequest("https://external.test/"),))
        )

        self.assertEqual(result.errors, [LEFT_NAVER_MESSAGE])
        self.assertEqual((result.total_images, result.successful_downloads, result.failure_downloads), (0, 0, 0))

    # spectra-scenario: backend-photo-extraction / 已取得照片時結果不變
    def test_keep_the_photos_when_the_page_leaves_naver_after_they_were_read(self):
        """已經讀到照片時，最上層框架被擋下的導覽不改變結果，只多一行紀錄"""
        result, records, _ = run_extraction_and_collect_blocked_navigations(
            PageBehavior(
                image_elements=TWO_IMAGE_ELEMENTS, events_on_image_wait=(FailedRequest("https://external.test/"),)
            )
        )

        self.assertEqual(result.image_urls, TWO_IMAGE_URLS)
        self.assertEqual(result.errors, [])
        self.assertEqual([record["main_frame"] for record in records], [True])

    # spectra-scenario: backend-photo-extraction / 每次擷取最多一行紀錄
    # spectra-scenario: backend-photo-extraction / 每次擷取最多一行紀錄 / 被擋下的請求與紀錄
    def test_print_at_most_one_record_per_extraction(self):
        """範例表每一列：照片照常取得，紀錄最多一行，而且剛好只有四個欄位"""
        for case in BLOCKED_NAVIGATION_CASES:
            with self.subTest(case_name=case.name):
                result, records, _ = run_extraction_and_collect_blocked_navigations(
                    PageBehavior(image_elements=TWO_IMAGE_ELEMENTS, events_on_image_wait=case.events)
                )

                self.assertEqual(result.image_urls, TWO_IMAGE_URLS)
                self.assertEqual(result.errors, [])
                expected_records = []
                if case.expected is not None:
                    main_frame, hosts = case.expected
                    expected_records.append(
                        {
                            "event": BLOCKED_NAVIGATION_EVENT,
                            "job_id": JOB_ID,
                            "main_frame": main_frame,
                            "hosts": hosts,
                        }
                    )
                self.assertEqual(records, expected_records)

    def test_record_only_the_host_of_a_blocked_navigation(self):
        """紀錄只有主機名稱：網址裡的帳密、連接埠、路徑、查詢字串與片段都不出現在標準輸出"""
        _, records, output = run_extraction_and_collect_blocked_navigations(
            PageBehavior(
                image_elements=TWO_IMAGE_ELEMENTS,
                events_on_image_wait=(
                    FailedRequest(
                        "https://name-marker:pass-marker@external.test:8443/path-marker?q=query-marker#end-marker"
                    ),
                ),
            )
        )

        self.assertEqual([record["hosts"] for record in records], [["external.test"]])
        self.assertNotIn("marker", output)
        self.assertNotIn("8443", output)

    def test_ignore_a_failed_navigation_to_an_approved_host(self):
        """連到 Naver 失敗（例如連線中斷）不是被擋下：沒有紀錄，也保留原本的錯誤"""
        result, records, _ = run_extraction_and_collect_blocked_navigations(
            PageBehavior(events_on_goto=(FailedRequest(BLOG_URL),), goto_error=Exception("net::ERR_CONNECTION_RESET"))
        )

        self.assertEqual(result.errors, ["net::ERR_CONNECTION_RESET"])
        self.assertEqual(records, [])


class ArticlePageResultTest(unittest.TestCase):
    """用假的 sync_playwright 模擬 Naver 的各種回應，驗證照片只從這篇文章讀取，以及沒有照片時的說明"""

    def assert_failed_without_photos(self, result: DownloadResult, message: str, failure_category: str | None):
        """檢查擷取沒有照片、三個張數都是 0，錯誤只有一句說明，失敗種類如預期

        Args:
            result: 擷取函式回傳的完整結果
            message: 預期的唯一一句說明
            failure_category: 預期的失敗種類；None 代表沒有
        """
        self.assertEqual(result.image_urls, [])
        self.assertEqual((result.total_images, result.successful_downloads, result.failure_downloads), (0, 0, 0))
        self.assertEqual(result.errors, [message])
        self.assertEqual(result.to_dict().get("failure_category"), failure_category)

    # spectra-scenario: backend-photo-extraction / 不採用文章列表的照片
    # spectra-scenario: backend-photo-extraction / 不採用文章列表的照片 / 框架離開這篇文章的原因
    def test_reject_the_photos_of_the_article_list(self):
        """框架被帶到文章列表、那裡有照片：一張都不採用，依 Naver 的回應決定說明；提示視窗都關閉"""
        cases = (
            ("文章不存在", 404, DELETED_NOTICE, ARTICLE_NOT_FOUND_MESSAGE, "article_not_found"),
            ("不公開", 200, PRIVATE_NOTICE, ARTICLE_UNREADABLE_MESSAGE, None),
        )
        for name, status, notice, message, failure_category in cases:
            with self.subTest(name=name):
                fake = FakeSyncPlaywright(
                    PageBehavior(
                        image_elements=TWO_IMAGE_ELEMENTS,
                        events_on_image_wait=(
                            PageResponse(POST_VIEW_URL, status, frame=FrameKind.CHILD),
                            PageDialog(notice),
                        ),
                        frame_url=POST_LIST_URL,
                    )
                )

                result = run_extraction_with(fake)

                self.assert_failed_without_photos(result, message, failure_category)
                self.assertEqual([dialog.dismiss_count for dialog in fake.only_page.dialogs], [1])

    # spectra-scenario: backend-photo-extraction / 文章頁面本身就是不存在的證據
    # spectra-scenario: backend-photo-extraction / 文章頁面本身就是不存在的證據 / 文章頁面的回應
    def test_stop_waiting_once_the_article_is_known_to_be_missing(self):
        """開啟頁面時就有不存在的證據：不等待圖片元素，直接以文章不存在結束"""
        deleted_notice_events = (PageResponse(BLOG_URL, 200), PageDialog(DELETED_NOTICE))
        cases = {
            "部落格不存在，回 404": PageBehavior(events_on_goto=(PageResponse(BLOG_URL, 404),)),
            "回 200 並跳出刪除說明，已經前往部落格首頁": PageBehavior(
                events_on_goto=deleted_notice_events, frame_url="https://section.blog.naver.com/"
            ),
            "回 200 並跳出刪除說明，還沒離開": PageBehavior(
                events_on_goto=deleted_notice_events, frame_content=f'<script>alert("{DELETED_NOTICE}")</script>'
            ),
            "內嵌的文章頁回 404": PageBehavior(events_on_goto=(PageResponse(BLOG_URL, 200), POST_VIEW_NOT_FOUND)),
        }
        for name, behavior in cases.items():
            with self.subTest(name=name):
                fake = FakeSyncPlaywright(behavior)

                result = run_extraction_with(fake)

                self.assert_failed_without_photos(result, ARTICLE_NOT_FOUND_MESSAGE, "article_not_found")
                self.assertEqual(fake.only_page.article_frame.image_wait_count, 0, "不該再等待圖片元素")

    # spectra-scenario: backend-photo-extraction / 正常文章照常讀取
    def test_read_the_photos_of_the_article(self):
        """框架停在帶著額外參數的 PostView：仍是這篇文章，照片照常取得，結果沒有失敗種類"""
        result = run_extraction(
            PageBehavior(
                image_elements=TWO_IMAGE_ELEMENTS,
                events_on_goto=(
                    PageResponse(BLOG_URL, 200),
                    PageResponse(POST_VIEW_URL, 200, frame=FrameKind.CHILD),
                ),
                frame_url=POST_VIEW_URL,
            )
        )

        self.assertEqual(result.image_urls, TWO_IMAGE_URLS)
        self.assertEqual(result.errors, [])
        self.assertNotIn("failure_category", result.to_dict())

    def test_decide_the_reason_in_the_documented_order(self):
        """沒有照片時依序取第一個符合的原因：文章不存在、離開 Naver、框架不是這篇文章、既有的錯誤"""
        timeout = naver_module.PlaywrightTimeoutError("Timeout 10000ms exceeded")
        left_naver = FailedRequest("https://external.test/")
        cases = (
            (
                "三個原因都符合",
                PageBehavior(
                    image_wait_error=timeout,
                    events_on_image_wait=(POST_VIEW_NOT_FOUND, left_naver),
                    frame_url=POST_LIST_URL,
                ),
                ARTICLE_NOT_FOUND_MESSAGE,
                "article_not_found",
            ),
            (
                "離開 Naver，而且框架不是這篇文章",
                PageBehavior(image_wait_error=timeout, events_on_image_wait=(left_naver,), frame_url=POST_LIST_URL),
                LEFT_NAVER_MESSAGE,
                None,
            ),
            (
                "框架不是這篇文章，而且等不到圖片",
                PageBehavior(image_wait_error=timeout, frame_url=POST_LIST_URL),
                ARTICLE_UNREADABLE_MESSAGE,
                None,
            ),
            (
                "框架不是這篇文章，而且查詢圖片時出錯",
                PageBehavior(image_query_error=Exception("Execution context was destroyed"), frame_url=POST_LIST_URL),
                ARTICLE_UNREADABLE_MESSAGE,
                None,
            ),
            (
                "跳出刪除說明，而且框架離開文章時查詢圖片出錯",
                PageBehavior(
                    image_query_error=Exception("Execution context was destroyed"),
                    events_on_image_wait=(PageDialog(DELETED_NOTICE),),
                    frame_url=POST_LIST_URL,
                ),
                ARTICLE_NOT_FOUND_MESSAGE,
                "article_not_found",
            ),
            (
                "框架不是這篇文章，也沒有圖片元素",
                PageBehavior(frame_url=POST_LIST_URL),
                ARTICLE_UNREADABLE_MESSAGE,
                None,
            ),
            (
                "開啟文章就失敗，即使框架停在別頁也照舊回原本的錯誤",
                PageBehavior(goto_error=Exception("net::ERR_CONNECTION_RESET"), frame_url=POST_LIST_URL),
                "net::ERR_CONNECTION_RESET",
                None,
            ),
            ("仍是這篇文章，等不到圖片", PageBehavior(image_wait_error=timeout), "等待圖片元素超時", None),
            (
                "仍是這篇文章，查詢圖片時出錯",
                PageBehavior(image_query_error=Exception("Execution context was destroyed")),
                "Execution context was destroyed",
                None,
            ),
        )
        for name, behavior, message, failure_category in cases:
            with self.subTest(name=name):
                self.assert_failed_without_photos(run_extraction(behavior), message, failure_category)

    # spectra-scenario: backend-photo-extraction / 等圖片時整個頁面離開這篇文章
    # spectra-scenario: backend-photo-extraction / 等圖片時整個頁面離開這篇文章 / 離開之前的提示視窗
    def test_judge_by_the_page_that_replaced_the_article(self):
        """等圖片時整個頁面被帶到部落格首頁：讀圖片的框架已經移除，要以離開之後的頁面判斷，不看框架停留的舊網址

        等待的結果有兩種可能，範例表的每一列都各驗證一次：等到逾時，或框架移除時瀏覽器立刻回報錯誤。
        """
        waiting_results = {
            "等到逾時": naver_module.PlaywrightTimeoutError("Timeout 10000ms exceeded"),
            "框架移除時立刻出錯": Exception("Frame.wait_for_selector: Frame was detached"),
        }
        notices = (
            ("沒有提示視窗", (), ARTICLE_UNREADABLE_MESSAGE, None),
            ("刪除說明", (PageDialog(DELETED_NOTICE),), ARTICLE_NOT_FOUND_MESSAGE, "article_not_found"),
        )
        for result_name, wait_error in waiting_results.items():
            for notice_name, events, message, failure_category in notices:
                with self.subTest(waiting_result=result_name, notice=notice_name):
                    result = run_extraction(
                        PageBehavior(
                            image_wait_error=wait_error,
                            events_on_image_wait=events,
                            frame_url=POST_VIEW_URL,
                            page_leaves_to=SECTION_HOME_URL,
                        )
                    )

                    self.assert_failed_without_photos(result, message, failure_category)

    # spectra-scenario: backend-photo-extraction / 換頁的錯誤比新的網址早到
    # spectra-scenario: backend-photo-extraction / 換頁的錯誤比新的網址早到 / 錯誤與網址的先後
    def test_wait_for_the_new_address_after_an_error(self):
        """讀取照片出錯之後，先等網址更新，並在關閉瀏覽器之前判斷：說明是讀不到這篇文章，不是瀏覽器的英文訊息"""
        context_destroyed = Exception("Execution context was destroyed, most likely because of a navigation")
        cases = {
            "查詢圖片時出錯，之後整個頁面才離開": PageBehavior(
                image_elements=TWO_IMAGE_ELEMENTS,
                image_query_error=context_destroyed,
                frame_url=POST_VIEW_URL,
                page_leaves_to=SECTION_HOME_URL,
                page_leaves_at=DepartureMoment.AFTER_IMAGE_ERROR,
            ),
            "等待圖片時出錯，之後整個頁面才離開": PageBehavior(
                image_wait_error=Exception("Frame.wait_for_selector: Frame was detached"),
                frame_url=POST_VIEW_URL,
                page_leaves_to=SECTION_HOME_URL,
                page_leaves_at=DepartureMoment.AFTER_IMAGE_ERROR,
            ),
            "查詢圖片時出錯，只有框架離開，關閉瀏覽器時框架被移除": PageBehavior(
                image_elements=TWO_IMAGE_ELEMENTS,
                image_query_error=context_destroyed,
                frame_url=POST_LIST_URL,
                frame_removed_on_close=True,
            ),
        }
        for name, behavior in cases.items():
            with self.subTest(name=name):
                fake = FakeSyncPlaywright(behavior)

                self.assert_failed_without_photos(run_extraction_with(fake), ARTICLE_UNREADABLE_MESSAGE, None)

                # 出錯之後只等一次，等規格寫的 0.1 秒
                self.assertEqual(fake.only_page.waits_after_image_error, [100])

    def test_do_not_read_the_content_after_an_error_in_the_same_article(self):
        """出錯之後仍停在這篇文章：回原本的錯誤，不讀框架的內容；讀內容沒有逾時，頁面卡住時會一直等

        這是需求「一般任務只從這篇文章的頁面讀取照片」的補充，沒有對應的情境，所以不標 spectra-scenario。
        """
        fake = FakeSyncPlaywright(
            PageBehavior(
                image_wait_error=Exception("Protocol error"),
                events_on_image_wait=(PageDialog(DELETED_NOTICE),),
                frame_url=POST_VIEW_URL,
            )
        )

        result = run_extraction_with(fake)

        self.assert_failed_without_photos(result, "載入圖片時發生錯誤: Protocol error", None)
        self.assertEqual(fake.only_page.article_frame.content_read_count, 0)

    def test_ignore_the_404_of_another_article(self):
        """頁面裡其他文章或其他部落格回 404，不影響這篇文章的照片"""
        result = run_extraction(
            PageBehavior(
                image_elements=TWO_IMAGE_ELEMENTS,
                events_on_goto=(
                    PageResponse("https://blog.naver.com/user/2", 404, frame=FrameKind.CHILD),
                    PageResponse("https://blog.naver.com/other/1", 404, frame=FrameKind.CHILD),
                ),
            )
        )

        self.assertEqual(result.image_urls, TWO_IMAGE_URLS)

    # spectra-scenario: backend-photo-extraction / 嵌入的另一篇文章已刪除時照常讀取
    def test_ignore_the_notice_of_an_embedded_article(self):
        """文章裡嵌入的另一篇已刪除而跳出刪除說明，這篇文章仍讀得到：照片照常取得；沒有照片時也不說成文章不存在"""
        embedded_notice = (PageResponse(POST_VIEW_URL, 200, frame=FrameKind.CHILD), PageDialog(DELETED_NOTICE))
        with_photos = PageBehavior(
            image_elements=TWO_IMAGE_ELEMENTS,
            events_on_goto=embedded_notice,
            frame_url=POST_VIEW_URL,
            frame_content="<p>正文</p>",
        )
        without_photos = PageBehavior(
            image_wait_error=naver_module.PlaywrightTimeoutError("Timeout 10000ms exceeded"),
            events_on_goto=embedded_notice,
            frame_url=POST_VIEW_URL,
            frame_content="<p>正文</p>",
        )

        result = run_extraction(with_photos)
        self.assertEqual(result.image_urls, TWO_IMAGE_URLS)
        self.assertEqual(result.errors, [])
        self.assertNotIn("failure_category", result.to_dict())

        self.assert_failed_without_photos(run_extraction(without_photos), "等待圖片元素超時", None)


class UnmarkedPhotoLogTest(unittest.TestCase):
    """沒有 egjs-visible 標記的圖片不擷取，只在擷取 log 記下數量，維運人員才看得出有沒有漏抓照片"""

    # spectra-scenario: backend-photo-extraction / 記下沒有被選到的照片
    def test_record_how_many_photos_were_not_selected(self):
        """2 張有標記、3 張沒有標記：結果只有 2 張、沒有錯誤，log 有剛好一筆訊息寫出兩個數量"""
        helper.clear_logs()
        self.addCleanup(helper.clear_logs)

        result = run_extraction(PageBehavior(image_elements=TWO_IMAGE_ELEMENTS, unmarked_image_count=3))

        self.assertEqual(result.image_urls, TWO_IMAGE_URLS)
        self.assertEqual((result.total_images, result.successful_downloads, result.failure_downloads), (2, 2, 0))
        self.assertEqual(result.errors, [])
        messages = [entry.get("message") for entry in helper.get_logs()]
        self.assertEqual(messages.count("找到 2 張圖片，另有 3 張沒有 egjs-visible 標記、不擷取"), 1, messages)

    # spectra-scenario: backend-photo-extraction / 離開這篇文章時不記照片數量
    def test_do_not_record_the_counts_of_another_page(self):
        """框架被帶到文章列表：查到的是列表的圖片，log 不寫數量，日誌查詢才不會誤以為這篇文章漏抓照片"""
        helper.clear_logs()
        self.addCleanup(helper.clear_logs)

        result = run_extraction(
            PageBehavior(image_elements=TWO_IMAGE_ELEMENTS, unmarked_image_count=3, frame_url=POST_LIST_URL)
        )

        self.assertEqual(result.errors, [ARTICLE_UNREADABLE_MESSAGE])
        messages = [entry.get("message", "") for entry in helper.get_logs()]
        self.assertEqual([message for message in messages if "egjs-visible" in message], [])


class FailureCategoryTest(unittest.TestCase):
    """擷取結果寫進任務時，失敗種類只在有值的時候出現"""

    def test_write_the_failure_category_only_when_it_is_set(self):
        """文章不存在的結果帶 failure_category；其他結果沒有這個欄位，和加入它之前的形狀相同"""
        base_fields = {
            "total_images": 0,
            "successful_downloads": 0,
            "failure_downloads": 0,
            "image_urls": [],
            "errors": ["說明"],
            "elapsed_time": 1.23,
        }
        plain = DownloadResult(0, 0, 0, [], ["說明"], 1.234)
        not_found = DownloadResult(0, 0, 0, [], ["說明"], 1.234, failure_category=JobFailureCategory.ARTICLE_NOT_FOUND)

        self.assertEqual(plain.to_dict(), base_fields)
        self.assertEqual(not_found.to_dict(), base_fields | {"failure_category": "article_not_found"})


class BrowserLaunchTest(unittest.TestCase):
    """用假的 sync_playwright 執行擷取，驗證瀏覽器啟動時就帶著主機限制"""

    def test_launch_the_browser_with_the_host_rules(self):
        """啟動參數裡主機限制與 WebRTC 限制各剛好有一個，內容就是 extraction.browser_hosts 組出的那兩個

        少了任何一個，瀏覽器就連得到外部主機；同名的多出另一個時 Chromium 只會用其中一個，也可能讓限制失效。
        """
        fake = FakeSyncPlaywright(PageBehavior())

        run_extraction_with(fake)

        self.assertEqual(len(fake.launch_options), 1, "一次擷取應該剛好啟動一個瀏覽器")
        names = tuple(argument.split("=")[0] for argument in LAUNCH_ARGUMENTS)
        restrictions = [argument for argument in fake.launch_options[0]["args"] if argument.startswith(names)]
        self.assertEqual(sorted(restrictions), sorted(LAUNCH_ARGUMENTS))


if __name__ == "__main__":
    unittest.main()
