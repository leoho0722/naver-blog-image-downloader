"""Naver Blog 一般擷取（Playwright 擷取、去重、依編號排序）與註冊為 `photos` 的擷取 worker"""

import contextlib
import os
import re
import threading
import time
from collections.abc import Iterator

from playwright.sync_api import Playwright, sync_playwright
from playwright.sync_api import TimeoutError as PlaywrightTimeoutError

import helper
from blog_url import BLOG_URL_REJECTED_MESSAGE, normalize_blog_url
from data_models import DownloadResult, JobStatus
from extraction import browser_cleanup
from jobs import service as job_service
from workers import worker

# 完成期限比「呼叫結束時間」與「任務期限」兩者較早的那個，再提早的秒數（單位：秒）。
# 和 Go 的 parserPublishReserve 相同，留這段時間把任務結果與 log 寫回 S3。
_FINISH_RESERVE_SECONDS = 20

# 主執行緒離開前，最多等已經開始的逾時處理幾秒（單位：秒）。
# 完成期限比呼叫結束早 20 秒（_FINISH_RESERVE_SECONDS），等 10 秒之後還留 10 秒做結束後的清理與保存 log。
_TIMEOUT_HANDLER_WAIT_SECONDS = 10

# 略過任務時，在標準輸出印出的那一行紀錄的事件名稱，CloudWatch Logs Insights 可以用 event 欄位篩選
_SKIPPED_EVENT = "extraction_skipped"

# 略過原因之一：任務文件不存在，或狀態不是處理中（已經完成或已經失敗）
_SKIP_REASON_JOB_NOT_PROCESSING = "job_not_processing"

# 略過原因之二：完成期限已經過了
_SKIP_REASON_FINISHING_DEADLINE_PASSED = "finishing_deadline_passed"

# 拒絕任務時，在標準輸出印出的那一行紀錄的事件名稱，CloudWatch Logs Insights 可以用 event 欄位篩選
_REJECTED_EVENT = "extraction_rejected"

# 拒絕原因：事件的 blog_url 不是單篇 Naver 部落格文章的網址（紀錄只放原因，不放使用者送來的網址）
_REJECT_REASON_BLOG_URL_NOT_ALLOWED = "blog_url_not_allowed"


def _dedup_urls(img_urls: list[str]) -> list[str]:
    """去重：移除重複的 URL，保留首次出現的順序

    Args:
        img_urls (list[str]): 可能含重複的圖片 URL 列表

    Returns:
        去重後的圖片 URL 列表
    """
    if not img_urls:
        return img_urls

    helper.debug_print(f"去重前共 {len(img_urls)} 筆 URL：")
    for i, url in enumerate(img_urls):
        helper.debug_print(f"  [{i + 1}] {url}")

    seen = set()
    unique_urls = []
    duplicate_urls = []
    for url in img_urls:
        if url not in seen:
            seen.add(url)
            unique_urls.append(url)
        else:
            duplicate_urls.append(url)
    if duplicate_urls:
        helper.debug_print(f"去重：從 {len(img_urls)} 筆移除 {len(duplicate_urls)} 筆重複，剩餘 {len(unique_urls)} 筆")
        for dup_url in duplicate_urls:
            helper.debug_print(f"去重移除: {dup_url}")

    helper.debug_print(f"去重後共 {len(unique_urls)} 筆 URL：")
    for i, url in enumerate(unique_urls):
        helper.debug_print(f"  [{i + 1}] {url}")

    return unique_urls


def _sort_urls_by_number(img_urls: list[str]) -> list[str]:
    """根據檔名中的數字編號（如 /1.jpg、_31.jpg）遞增排序

    Args:
        img_urls (list[str]): 圖片 URL 列表

    Returns:
        按編號排序後的圖片 URL 列表
    """
    if len(img_urls) <= 1:
        return img_urls

    try:
        url_with_numbers = []
        for url in img_urls:
            match = re.search(r"[/_](\d+)\.(jpg|jpeg|png|gif)", url, re.IGNORECASE)
            if match:
                number = int(match.group(1))
                url_with_numbers.append((number, url))
            else:
                url_with_numbers.append((float("inf"), url))

        helper.debug_print(f"提取到的編號: {[num for num, _ in url_with_numbers]}")

        all_numbers = [num for num, _ in url_with_numbers if num != float("inf")]
        is_sorted = all(all_numbers[i] <= all_numbers[i + 1] for i in range(len(all_numbers) - 1))

        if not is_sorted:
            url_with_numbers.sort(key=lambda x: x[0])
            img_urls = [url for _, url in url_with_numbers]
            helper.debug_print(f"圖片順序已修正,排序後編號: {[num for num, _ in url_with_numbers]}")
        else:
            helper.debug_print("圖片順序正確,無需調整")

    except Exception as e:
        helper.debug_print(f"順序修正時發生錯誤: {e},保持原順序")

    return img_urls


@contextlib.contextmanager
def _tmpdir_for_driver(dedicated_dir: str) -> Iterator[None]:
    """在區塊內把環境變數 TMPDIR 指向專用暫存目錄，離開區塊時（含例外）還原成原本的值

    Playwright 的 driver 啟動時會繼承這個行程的環境變數，並依 TMPDIR 決定把暫存檔放在哪裡，
    所以只要在 driver 啟動的當下把 TMPDIR 指到專用目錄，之後瀏覽器的暫存檔就都集中在那裡。

    Args:
        dedicated_dir (str): 專用暫存目錄的路徑，目錄要事先存在

    Yields:
        None: 區塊內的 TMPDIR 是 dedicated_dir
    """
    # 原本的 TMPDIR；None 代表原本沒有設定這個環境變數，還原時要把它拿掉
    previous_tmpdir = os.environ.get("TMPDIR")
    os.environ["TMPDIR"] = dedicated_dir
    try:
        yield
    finally:
        if previous_tmpdir is None:
            os.environ.pop("TMPDIR", None)
        else:
            os.environ["TMPDIR"] = previous_tmpdir


@contextlib.contextmanager
def _started_playwright(dedicated_dir: str) -> Iterator[Playwright]:
    """啟動 Playwright driver 並在區塊內提供它，離開區塊時（含例外與提早 return）停止 driver

    只有 driver 啟動的那一刻，TMPDIR 指向專用暫存目錄，而且 core 檔案大小的 soft limit 是 0
    （driver 與它啟動的瀏覽器繼承 0，當掉時不寫 core dump）；兩者的範圍完全相同。
    driver 啟動後（不論成功或失敗）立刻都還原，之後區塊內的程式碼看到的是原本的 TMPDIR 與 soft limit。

    Args:
        dedicated_dir (str): 專用暫存目錄的路徑，目錄要事先存在

    Yields:
        Playwright: 已經啟動的 Playwright 物件
    """
    with contextlib.ExitStack() as stack:
        with _tmpdir_for_driver(dedicated_dir), browser_cleanup.core_dumps_disabled():
            playwright_instance = stack.enter_context(sync_playwright())
        yield playwright_instance


def download_images_from_naver_blog(blog_url: str) -> DownloadResult:
    """從 Naver Blog 文章擷取所有原始圖片 URL

    透過 Playwright Chromium 訪問文章頁面，直接從 img 元素的
    data-lazy-src / src 屬性提取縮圖 URL，將 type 參數替換為
    w3840 取得最高解析度原圖。去重後按檔名編號排序。

    瀏覽器的暫存檔集中放在系統暫存目錄底下的專用目錄（browser_cleanup.DEDICATED_DIR_NAME）：
    driver 啟動的當下 TMPDIR 指向它（同一段時間 core 檔案大小的 soft limit 也是 0，瀏覽器當掉不寫 core dump），
    啟動後都還原。瀏覽器啟動後，不論從哪條路徑離開（正常結束、提早 return、拋出例外）都會關閉，而且只關一次；
    離開 Playwright 之後，專用暫存目錄一定會被刪除。關閉與刪除失敗都只記 log，不影響擷取結果。

    瀏覽器開啟的第一個網址就是傳進來的網址，不另外改寫；呼叫端（擷取 worker）負責先以 blog_url.normalize_blog_url
    整理成正規網址（https://blog.naver.com/<部落格 ID>/<文章編號>，一律是桌面版主機）。

    Args:
        blog_url (str): 單篇文章的正規網址，由 normalize_blog_url 回傳

    Returns:
        DownloadResult 包含擷取到的圖片 URL、錯誤訊息與統計資訊
    """
    start_time = helper.get_current_time()
    errors = []
    img_urls = []

    try:
        # 專用暫存目錄要在 driver 啟動之前就建好；它的路徑也要在改 TMPDIR 之前就算好
        dedicated_dir = browser_cleanup.prepare_dedicated_dir()
        with _started_playwright(dedicated_dir) as p:
            browser = p.chromium.launch(
                headless=True,
                args=[
                    "--no-sandbox",
                    "--disable-setuid-sandbox",
                    "--disable-dev-shm-usage",
                    "--disable-accelerated-2d-canvas",
                    "--no-first-run",
                    "--no-zygote",
                    "--single-process",  # 關鍵:在 Lambda 中使用單進程模式
                    "--disable-gpu",
                    "--disable-software-rasterizer",
                    "--disable-blink-features=AutomationControlled",
                ],
                chromium_sandbox=False,  # 關鍵:完全禁用 sandbox
            )
            try:
                context = browser.new_context(
                    locale="ko-KR",
                    viewport={"width": 1280, "height": 720},
                    user_agent="Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36",
                )
                page = context.new_page()

                # 這裡開啟的就是呼叫端交來的正規網址（一律是桌面版主機，頁面結構是桌面版），不再改寫網址：
                # 手機版與大小寫不同的寫法，都已在 normalize_blog_url 整理成正規網址
                helper.debug_print(f"正在訪問: {blog_url}")
                page.goto(blog_url, wait_until="domcontentloaded", timeout=30000)
                page.wait_for_timeout(500)  # 等待頁面穩定

                # 等待 mainFrame 載入
                try:
                    page.wait_for_selector("iframe#mainFrame", timeout=5000)
                except Exception:
                    pass

                frame = page.frame(name="mainFrame") or page
                helper.debug_print(f"使用 frame: {'mainFrame' if page.frame(name='mainFrame') else 'page'}")

                # 等待圖片載入
                try:
                    helper.debug_print("等待圖片元素載入...")
                    frame.wait_for_selector("img.se-image-resource.egjs-visible", timeout=10000)
                    helper.debug_print("圖片元素已載入")
                except PlaywrightTimeoutError:
                    errors.append("等待圖片元素超時")
                    elapsed = helper.calculate_elapsed_time(start_time)
                    return DownloadResult(0, 0, 0, [], errors, elapsed)
                except Exception as e:
                    error_msg = str(e)
                    elapsed = helper.calculate_elapsed_time(start_time)
                    if "closed" in error_msg.lower():
                        errors.append(f"瀏覽器/頁面被關閉: {error_msg}")
                        return DownloadResult(0, 0, 0, [], errors, elapsed)
                    else:
                        errors.append(f"載入圖片時發生錯誤: {error_msg}")
                        return DownloadResult(0, 0, 0, [], errors, elapsed)

                # 額外等待確保所有圖片都載入
                page.wait_for_timeout(500)

                img_elements = frame.query_selector_all("img.se-image-resource.egjs-visible")
                helper.debug_print(f"找到 {len(img_elements)} 張圖片")

                if not img_elements:
                    elapsed = helper.calculate_elapsed_time(start_time)
                    return DownloadResult(0, 0, 0, [], ["未找到任何圖片"], elapsed)

                # === 直接從元素屬性提取原圖 URL ===
                # 優先使用 data-lazy-src（已載入的縮圖 URL），否則用 src
                # 將 type 參數替換為 w3840 取得最高解析度原圖
                for i, elem in enumerate(img_elements):
                    raw_url = elem.get_attribute("data-lazy-src") or elem.get_attribute("src")
                    if not raw_url or not raw_url.startswith("http"):
                        errors.append(f"第{i + 1}張圖片無法取得 URL")
                        helper.debug_print(f"第 {i + 1} 張圖片無有效 URL，跳過")
                        continue

                    # 替換 type 參數為 w3840（原圖解析度）
                    full_url = re.sub(r"\?type=\w+", "?type=w3840", raw_url)
                    img_urls.append(full_url)
                    helper.debug_print(f"第 {i + 1} 張圖片 URL: {full_url}")

                # 去重 + 排序
                img_urls = _dedup_urls(img_urls)
                img_urls = _sort_urls_by_number(img_urls)
            finally:
                # 不論正常結束、提早 return 或拋出例外，都在這裡關閉瀏覽器，而且只關一次；
                # 關閉本身失敗只記 log，不改變擷取結果
                try:
                    browser.close()
                except Exception as close_error:
                    helper.debug_print(f"關閉瀏覽器時發生錯誤: {close_error}")

        # 根據最終序號缺漏計算實際失敗數量
        final_numbers = set()
        for url in img_urls:
            m = re.search(r"[/_](\d+)\.(jpg|jpeg|png|gif)", url, re.IGNORECASE)
            if m:
                final_numbers.add(int(m.group(1)))
        if final_numbers:
            expected_total = max(max(final_numbers), len(img_elements))
            actual_failures = len(set(range(1, expected_total + 1)) - final_numbers)
        else:
            expected_total = len(img_elements)
            actual_failures = expected_total

        elapsed = helper.calculate_elapsed_time(start_time)
        return DownloadResult(
            total_images=expected_total,
            successful_downloads=len(img_urls),
            failure_downloads=actual_failures,
            image_urls=img_urls,
            errors=errors,
            elapsed_time=elapsed,
        )

    except Exception as e:
        elapsed = helper.calculate_elapsed_time(start_time)
        return DownloadResult(0, 0, 0, [], [str(e)], elapsed)
    finally:
        # 瀏覽器與 driver 都已經結束（或根本沒啟動），把專用暫存目錄整個刪掉；
        # 刪除失敗只記 log，不改變擷取結果
        try:
            removed_bytes = browser_cleanup.remove_dedicated_dir()
            helper.debug_print(f"已刪除專用暫存目錄，共 {removed_bytes} 位元組")
        except Exception as cleanup_error:
            helper.debug_print(f"刪除專用暫存目錄時發生錯誤: {cleanup_error}")


class _WriteClaim:
    """決定「誰負責寫任務文件」：主執行緒（擷取結果）與背景計時器（逾時處理）只有一方能取得

    鎖只用來保護「檢查並設定旗標」這一小段；取得之後的 S3 寫入都不在鎖裡進行，
    所以主執行緒卡在擷取裡的時候，計時器仍然拿得到寫回權。
    另外記下取得的是不是逾時處理，並讓主執行緒在離開前能等逾時處理做完。
    """

    def __init__(self):
        """建立還沒有任何一方取得寫回權的狀態"""
        # 保護 _claimed 與 _claimed_by_timeout 的鎖；只在檢查與設定它們的瞬間持有，擷取與寫入 S3 時都不會持有
        self._lock = threading.Lock()
        # 「已寫回」旗標：True 代表已經有一方取得寫回權（任務文件由它負責寫），另一方不能再寫
        self._claimed = False
        # 取得寫回權的是不是逾時處理：True 代表逾時處理已經開始（或已經做完）；沒有人取得，或取得的是主執行緒時為 False
        self._claimed_by_timeout = False
        # 逾時處理做完時 set（成功或失敗都會）；主執行緒離開前用它等逾時處理做完
        self._timeout_handling_done = threading.Event()

    def claim(self, for_timeout: bool = False) -> bool:
        """嘗試取得寫回權，只有第一個呼叫的人拿得到

        Args:
            for_timeout (bool): 呼叫端是不是逾時處理；逾時處理取得時會記下來，讓主執行緒知道要等它做完

        Returns:
            bool: 第一次呼叫時為 True，呼叫端負責寫任務文件；之後的呼叫一律為 False，代表別人已經取得
        """
        with self._lock:
            if self._claimed:
                return False
            self._claimed = True
            self._claimed_by_timeout = for_timeout
            return True

    def finish_timeout_handling(self):
        """逾時處理做完時呼叫（不論成功或失敗），通知正在等它的主執行緒"""
        self._timeout_handling_done.set()

    def wait_for_timeout_handling(self, seconds: float) -> bool:
        """主執行緒離開前呼叫：確保逾時處理之後不會再開始，並等已經開始的逾時處理做完

        先把還沒有人取得的寫回權收起來（由主執行緒取得），逾時處理就不可能在主執行緒返回之後才開始；
        如果逾時處理已經取得寫回權，最多等 seconds 秒讓它做完，否則它剩下的工作會延續到下一次呼叫。
        不是由逾時處理取得寫回權時，什麼都不用等。

        Args:
            seconds (float): 最多等幾秒

        Returns:
            bool: 沒有逾時處理要等，或它已經做完時為 True；等了 seconds 秒它還沒做完為 False
        """
        with self._lock:
            self._claimed = True
            timeout_handling_started = self._claimed_by_timeout
        if not timeout_handling_started:
            return True
        return self._timeout_handling_done.wait(seconds)


def _finishing_deadline(job: dict, invocation_end: float) -> float:
    """算出 worker 的完成期限：呼叫結束時間與任務期限較早的那個，再提早 _FINISH_RESERVE_SECONDS 秒

    任務沒有可用的期限欄位時，只看呼叫結束時間。

    Args:
        job (dict): worker 開始前讀到的任務文件
        invocation_end (float): 這次 Lambda 呼叫預計結束的時間（UTC 秒）

    Returns:
        float: 完成期限（UTC 秒）；worker 要在這個時間之前把任務結果與 log 寫回
    """
    job_deadline = job_service.regular_job_deadline(job)
    earliest_end = invocation_end if job_deadline is None else min(invocation_end, job_deadline)
    return earliest_end - _FINISH_RESERVE_SECONDS


def _run_extraction(job_id: str, blog_url: str) -> tuple[JobStatus, dict]:
    """執行擷取，並依結果決定任務要標成什麼狀態、寫入什麼內容；不寫任何任務文件

    有圖片網址就是完成；沒有圖片網址但有錯誤就是失敗；兩者都沒有（例如文章本身沒有圖片）也是完成。
    擷取拋出例外時，任務標成失敗，內容只有 error 欄位。

    Args:
        job_id (str): 任務 ID，只用在 log 訊息
        blog_url (str): 單篇文章的正規網址，原樣交給瀏覽器開啟

    Returns:
        tuple[JobStatus, dict]: 任務要標成的狀態，以及要寫進任務的結果內容
    """
    try:
        result = download_images_from_naver_blog(blog_url)
        if result.image_urls:
            status = JobStatus.COMPLETED
        elif result.errors:
            status = JobStatus.FAILED
        else:
            status = JobStatus.COMPLETED  # 沒有圖片也沒有錯誤（例如文章本身無圖）
        result_data = result.to_dict()
        helper.debug_print(f"任務 {job_id} 狀態: {status}，找到 {result.successful_downloads} 張圖片")
        return status, result_data
    except Exception as e:
        helper.debug_print(f"任務 {job_id} 處理失敗: {e}")
        return JobStatus.FAILED, {"error": str(e)}


def _mark_job_timed_out(job_id: str, job: dict, write_claim: _WriteClaim):
    """背景計時器在完成期限到時呼叫：擷取還沒結束，就先把任務標成失敗、保存目前的 log，再停止瀏覽器行程

    這個函式在計時器自己的執行緒裡執行，那時主執行緒可能還卡在擷取裡。
    沒有取得寫回權（主執行緒已經在寫結果）就什麼都不做。
    依序做三件事：把任務標成失敗、保存目前收集到的 log、停止瀏覽器行程。
    最後一步（只在 Lambda 裡動作）讓主執行緒卡住的 Playwright 呼叫，因為跟瀏覽器的連線中斷而結束。
    三步各自攔截例外、只記進 log，因為計時器執行緒裡拋出的例外沒有人接得到；
    寫入任務失敗時，主執行緒之後也不會再寫任務文件，任務等讀取時再由期限收斂成失敗。
    做完（或三步都失敗）之後一定會通知寫回權，主執行緒離開前會等這個通知，最多等 _TIMEOUT_HANDLER_WAIT_SECONDS 秒。

    Args:
        job_id (str): 任務 ID
        job (dict): worker 開始前讀到的任務文件，用來算逾時結果（created_at 等欄位）
        write_claim (_WriteClaim): 與主執行緒共用的寫回權
    """
    if not write_claim.claim(for_timeout=True):
        return

    try:
        helper.debug_print(f"任務 {job_id} 擷取超過完成期限，任務標成失敗")
        try:
            job_service.fail(job_id, job_service.timeout_result(job, time.time()))
        except Exception as e:
            helper.debug_print(f"任務 {job_id} 逾時後寫入失敗狀態時發生錯誤: {e}")

        try:
            job_service.save_extraction_log(job_id, helper.get_logs())
        except Exception as e:
            helper.debug_print(f"任務 {job_id} 逾時後保存 log 時發生錯誤: {e}")

        try:
            stopped_count = browser_cleanup.stop_leftover_browsers()
            helper.debug_print(f"任務 {job_id} 逾時，已停止 {stopped_count} 個瀏覽器行程")
        except Exception as e:
            helper.debug_print(f"任務 {job_id} 逾時後停止瀏覽器行程時發生錯誤: {e}")
    finally:
        write_claim.finish_timeout_handling()


def _reject_job_for_blog_url(job_id: str):
    """事件的網址不是單篇 Naver 部落格文章的網址時，把任務標成失敗並保存 log；不啟動瀏覽器、不擷取

    依序做三件事：印一行 extraction_rejected 紀錄（只有事件名稱、任務 ID 與原因，不放使用者送來的網址）、
    保存擷取 log、最後才把任務標成失敗（結果只有固定訊息 BLOG_URL_REJECTED_MESSAGE，形狀和擷取拋出例外時相同）。
    標成失敗而不是略過：略過的話任務要等期限（建立後 5 分鐘）才會被收斂成「照片擷取逾時」，訊息會誤導使用者。

    先保存 log、最後才標失敗，是因為「任務已經是 failed」會讓 Lambda 的非同步重試在開始前檢查就被略過
    （任務不在處理中，只印 extraction_skipped，不寫任何東西），拒絕紀錄就永遠補不回來。
    這個順序讓兩種暫時性的 S3 錯誤都能靠重試補完：
    - 保存 log 失敗：例外往外拋，任務還沒標失敗、仍在處理中，重試會再拒絕一次並覆寫 log（worker 開始時已清空 log list，
      不會越積越多），然後標成失敗
    - 標失敗失敗：log 已經保存，例外往外拋，任務仍在處理中，重試會再拒絕一次，重存 log 並標成失敗
    重試在完成期限之前執行時，兩種情況最終都有「任務失敗狀態」與「擷取 log」兩個物件。
    重試時若已過完成期限，會照開始前檢查略過，任務留在處理中，之後由查詢狀態時的逾時收斂成失敗（訊息是逾時，不是網址不合格）。

    Args:
        job_id (str): 任務 ID
    """
    helper.debug_print(f"任務 {job_id} 的 blog_url 不是單篇 Naver 部落格文章的網址，不擷取，任務標成失敗")
    helper.log_event({"event": _REJECTED_EVENT, "job_id": job_id, "reason": _REJECT_REASON_BLOG_URL_NOT_ALLOWED})
    job_service.save_extraction_log(job_id, helper.get_logs())
    job_service.fail(job_id, {"error": BLOG_URL_REJECTED_MESSAGE})


@worker("photos")
def handle_extraction_worker(event, context):
    """背景 worker：執行 Playwright 爬取圖片，結果與 log 寫入 S3

    由 routes.photos 的 _handle_submit 透過 Lambda 非同步呼叫觸發。

    開始前先檢查任務：任務不存在、狀態不是處理中，或完成期限已過時，不擷取，也不寫任何 S3 物件
    （任務文件與擷取 log 都不寫），只在標準輸出印一行 extraction_skipped（含 job_id 與 reason）。
    這樣 Lambda 重試送來的事件，不會把已經結束的任務蓋掉，也不會把前一次執行留下的完整 log
    （例如逾時處理保存的）換成只有「略過」一行。

    任務仍在處理中、也還沒過完成期限時，再檢查事件的 blog_url 是不是單篇 Naver 部落格文章的網址
    （normalize_blog_url，提交入口用的是同一個函式）。
    不合格就不清理、不啟動瀏覽器、不擷取：印一行 extraction_rejected、保存 log、最後把任務標成失敗（結果是固定訊息，
    順序的理由見 _reject_job_for_blog_url）。這一關放在兩個略過檢查之後，已結束或已過期的任務不論網址是什麼，
    都照舊只印 extraction_skipped。合格時，交給擷取、也是瀏覽器第一個開啟的，是 normalize_blog_url 回傳的正規網址
    （一律是桌面版主機，手機版與大小寫不同的寫法都已整理好），不再用別的方式改寫。

    網址通過檢查之前，worker 自己記的 log（收集的 log list、保存到 S3 的擷取 log、debug_print 的標準輸出）都不放事件裡的原始網址，
    因為它可能帶換行或其他控制字元，寫進 log 會偽造出多行紀錄；通過檢查後只記一行「檢查通過」，不記網址。
    Lambda 入口（app.py）在 DEBUG_MODE 開啟時仍會印出整個事件（dict 的 repr，換行會被跳脫），由 #143 處理。

    完成期限 = 「呼叫結束時間」與「任務期限」兩者較早的那個，再提早 _FINISH_RESERVE_SECONDS 秒。
    呼叫結束時間是 worker 開始的時間加上 Lambda context 回報的剩餘時間。

    通過檢查之後，依序做這些事：
    1. 清理並印出 start 資源紀錄：刪掉上一次留下的專用暫存目錄，在 Lambda 裡也停止留下的瀏覽器行程
    2. 啟動一個背景計時器，到完成期限時，如果擷取還沒結束，就把任務標成失敗（逾時結果）、保存目前的 log，
       並停止瀏覽器行程，讓卡住的擷取結束。主執行緒與計時器靠同一份寫回權決定誰寫任務文件：
       先取得的一方寫，另一方只記 log、不寫；所以逾時寫回之後，擷取才回傳的結果或例外不會改動任務
    3. 擷取，並依結果寫回任務
    4. 取消計時器；逾時處理如果已經開始，最多等 _TIMEOUT_HANDLER_WAIT_SECONDS 秒讓它做完，
       免得它剩下的工作延續到同一個執行環境的下一次呼叫；再清理一次並印出 end 資源紀錄。
       只要做過第 1 步，這一步就一定會做

    略過任務的路徑不清理、不印資源紀錄。清理與量測失敗只記 log，不影響任務結果。
    開始擷取之後，無論成功或失敗，最終都會將 debug log（含兩行資源紀錄與逾時處理的紀錄）儲存至 S3。

    Args:
        event (dict): 包含 job_id 與 blog_url 的 worker 事件
        context: Lambda context，由 workers.dispatch 傳入，用 get_remaining_time_in_millis() 取得剩餘時間
    """
    job_id = event["job_id"]
    blog_url = event["blog_url"]
    helper.clear_logs()
    # worker 開始的時間（UTC 秒），也是計算呼叫結束時間與完成期限的基準
    started_at = time.time()
    # 這裡只記任務 ID，不記事件裡的原始網址：網址還沒通過檢查，可能帶換行等控制字元，記進 log 會偽造出多行紀錄
    helper.debug_print(f"Worker 開始處理任務: {job_id}")

    # 這次 Lambda 呼叫預計結束的時間（UTC 秒）：開始時間加上 context 回報的剩餘時間
    invocation_end = started_at + context.get_remaining_time_in_millis() / 1000

    # 開始前的檢查放在 try/finally 之外：略過任務時不保存擷取 log（它會蓋掉前一次執行留下的 log），也不寫任何 S3 物件
    job = job_service.get_processing(job_id)
    if job is None:
        helper.debug_print(f"任務 {job_id} 不存在或已不是處理中，不擷取、不寫入任務")
        helper.log_event({"event": _SKIPPED_EVENT, "job_id": job_id, "reason": _SKIP_REASON_JOB_NOT_PROCESSING})
        return

    finish_by = _finishing_deadline(job, invocation_end)
    if started_at >= finish_by:
        helper.debug_print(
            f"任務 {job_id} 已超過完成期限（完成期限 {finish_by}，現在 {started_at}），不擷取、不寫入任務"
        )
        helper.log_event({"event": _SKIPPED_EVENT, "job_id": job_id, "reason": _SKIP_REASON_FINISHING_DEADLINE_PASSED})
        return

    # 檢查事件的網址：合格時是正規網址（https://blog.naver.com/<部落格 ID>/<文章編號>），之後交給擷取、讓瀏覽器開啟的就是這個值；
    # 不合格是 None。放在清理與啟動瀏覽器之前，不合格的網址不會被瀏覽器開啟
    normalized_blog_url = normalize_blog_url(blog_url)
    if normalized_blog_url is None:
        _reject_job_for_blog_url(job_id)
        return
    # 這行只說明檢查通過，不記網址：網址已存在任務文件裡，不必再多寫一份進 log
    helper.debug_print("網址檢查通過，開始擷取")

    try:
        # 寫回權：主執行緒（擷取結果）與計時器（逾時處理）只有先取得的一方能寫任務文件
        write_claim = _WriteClaim()

        # 擷取前先清理一次並印出 start 資源紀錄；清理失敗只記 log、不往外拋
        browser_cleanup.clean_up_and_report(job_id, browser_cleanup.PHASE_START)

        # 背景計時器；建立之前先維持 None，finally 才知道要不要取消
        timer = None
        try:
            # 計時器要等的秒數：完成期限減去現在（清理花掉的時間也要扣）；完成期限已經過了的話就是 0，立刻觸發
            wait_seconds = max(0.0, finish_by - time.time())
            timer = threading.Timer(wait_seconds, _mark_job_timed_out, args=(job_id, job, write_claim))
            # 設成 daemon，行程結束時不必等它
            timer.daemon = True
            timer.start()

            status, result_data = _run_extraction(job_id, normalized_blog_url)
            if not write_claim.claim():
                helper.debug_print(f"任務 {job_id} 已逾時寫回，這次的結果不寫入任務")
            elif status == JobStatus.COMPLETED:
                job_service.complete(job_id, result_data)
            else:
                job_service.fail(job_id, result_data)
        finally:
            # 先取消計時器（還沒觸發的就不會再觸發），再等已經開始的逾時處理做完，
            # 然後清理一次並印出 end 資源紀錄（這時瀏覽器已經關閉）；
            # 放在 finally 裡，只要做過 start 清理，任何路徑都會做這一次
            if timer is not None:
                timer.cancel()
            if not write_claim.wait_for_timeout_handling(_TIMEOUT_HANDLER_WAIT_SECONDS):
                helper.debug_print(
                    f"任務 {job_id} 的逾時處理超過 {_TIMEOUT_HANDLER_WAIT_SECONDS} 秒仍未結束，照常清理並保存 log"
                )
            browser_cleanup.clean_up_and_report(job_id, browser_cleanup.PHASE_END)
    finally:
        job_service.save_extraction_log(job_id, helper.get_logs())
