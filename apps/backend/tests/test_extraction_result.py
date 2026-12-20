"""一般擷取的結果測試：驗證 spec backend-photo-extraction 的需求
「Extraction counts and orders photos by the article's image elements」（擷取依文章裡的圖片元素計算張數與排序）。

做法：用 browser_fakes.py 的假 Playwright 取代擷取模組的 sync_playwright，直接呼叫 download_images_from_naver_blog，
再比對回傳的完整結果（圖片網址清單含順序、三個張數與錯誤清單），不以有沒有拋錯來判斷。spec 的四個情境各一個測試：
- 檔名帶時間戳的照片：每張照片都照文章順序回傳，張數就是圖片元素的數量
- 保留文章裡的照片順序：檔名的數字不是遞增、或根本沒有數字，順序都不變
- 讀不到可用網址的圖片元素算失敗：只回傳可用的網址，失敗的元素各記一筆說明它是第幾張
- 重複的照片網址只算一次：同一張照片的兩種尺寸去重後只剩一筆

另外兩個測試涵蓋需求內文裡、情境範例沒有用到的規則：
- data-lazy-src 是空字串時改讀 src：空字串和沒有這個屬性一樣，src 也讀不到可用網址才算失敗
- 等到圖片但一個圖片元素都沒有：三個張數都是 0、沒有網址，錯誤只有「未找到任何圖片」

時間戳那個測試比較特別：舊的算法會從檔名的長數字推算「應有幾張」，並建出一個跟那個數字一樣大的集合而用完記憶體，
所以測試在 Linux 上呼叫擷取之前，暫時把這個測試行程的位址空間上限調成「目前大小再加 256 MiB」，呼叫結束後還原；
不是 Linux、或設不了上限時略過這個測試，而且一定不呼叫擷取，免得舊的算法吃光主機的記憶體。
其他測試在測試行程裡直接執行，不調整上限。

測試只動到自己的暫存目錄與環境變數：擷取的專用暫存目錄落在測試自己建立的暫存目錄裡，結束後環境變數一律還原。
"""

import importlib
import os
import re
import resource
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

import flow_wiring  # noqa: F401 — 先讓 flow_wiring 設好測試用的環境變數並經由 app 載入擷取模組，這支測試只取同一個模組
from browser_fakes import FakeSyncPlaywright, PageBehavior

from data_models import DownloadResult

# 擷取模組要在 flow_wiring 匯入之後才取得：flow_wiring 經由 app 載入它，這裡只是取同一個模組，不會重複註冊 worker；
# 測試再用 mock 把它的 sync_playwright 換成假的
naver_module = importlib.import_module("extraction.naver")

# 測試用的部落格文章網址：任何合格的單篇文章網址都可以，假的頁面不會真的連線
BLOG_URL = "https://blog.naver.com/user/1"
# 調低位址空間上限時，在測試行程「目前的位址空間」之上多留的位元組數：256 MiB。
# 正確的程式處理幾個圖片元素只多用極少的記憶體，離這個上限很遠；舊的算法在多用掉這麼多之前就會因記憶體不足而中止
ADDRESS_SPACE_MARGIN_BYTES = 256 * 1024 * 1024
# 讀取測試行程目前位址空間大小的檔案路徑（只有 Linux 有）
PROCESS_STATUS_PATH = "/proc/self/status"
# 在上面那個檔案裡找「目前位址空間大小」那一行：VmSize，單位是 kB
VIRTUAL_MEMORY_SIZE_PATTERN = re.compile(r"^VmSize:\s+(\d+)\s*kB", re.MULTILINE)


def run_extraction(behavior: PageBehavior) -> DownloadResult:
    """在隔離的環境裡，用假的 Playwright 直接呼叫一次擷取，回傳擷取結果

    隔離的做法比照 test_browser_cleanup.py：擷取的專用暫存目錄落在測試自己建立的暫存目錄裡，
    環境變數在離開前一律還原，不碰真的 /tmp，也不啟動真的瀏覽器。

    Args:
        behavior: 假頁面要做出的反應，主要是頁面上有哪些圖片元素

    Returns:
        擷取函式回傳的完整結果
    """
    # 暫存目錄要在替換 tempfile.tempdir 與環境變數之前先建好，否則它會建在被替換的位置
    with tempfile.TemporaryDirectory() as temporary_root:
        with (
            mock.patch.object(tempfile, "tempdir", temporary_root),
            mock.patch.dict(os.environ),
            mock.patch.object(naver_module, "sync_playwright", FakeSyncPlaywright(behavior)),
        ):
            return naver_module.download_images_from_naver_blog(BLOG_URL)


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


if __name__ == "__main__":
    unittest.main()
