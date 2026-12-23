"""Naver Blog 一般擷取（Playwright 擷取、依文章順序去重）與註冊為 `photos` 的擷取 worker"""

import contextlib
import os
import re
import threading
import time
import uuid
from collections.abc import Iterator

from playwright.sync_api import Page, Playwright, sync_playwright
from playwright.sync_api import TimeoutError as PlaywrightTimeoutError

import helper
from blog_url import BLOG_URL_REJECTED_MESSAGE, normalize_blog_url
from data_models import (
    ARTICLE_NOT_FOUND_MESSAGE,
    DownloadResult,
    JobFailureCategory,
    JobServiceErrorCode,
    JobStatus,
)
from extraction import browser_cleanup, browser_hosts
from extraction.article_page import MissingArticleDetector, is_article_url
from jobs import client as job_client
from jobs.errors import (
    ClaimMismatchError,
    JobAlreadyClaimedError,
    JobExpiredError,
    JobNotFoundError,
    JobNotProcessingError,
    JobRequestMismatchError,
    MalformedJobError,
)
from workers import ServiceCallFailure, ServiceThrottledError, worker

# 完成期限比「呼叫結束時間」與「任務期限」兩者較早的那個，再提早的秒數（單位：秒）。
# 和 Go 的 parserPublishReserve 相同，留這段時間把任務結果送給任務服務，並保存 log。
_FINISH_RESERVE_SECONDS = 20

# 主執行緒離開前，最多等已經開始的逾時處理到完成期限之後幾秒（單位：秒）；等不到就要它放棄剩下的步驟。
# 逾時處理各步驟的上限合計約 10 秒，這裡多留 2 秒。完成期限比呼叫結束早 20 秒（_FINISH_RESERVE_SECONDS），
# 所以等完之後還有 8 秒做結束後的清理與保存 log（最多 4 秒）；tests/test_extraction_deadline.py 會檢查這兩個關係。
_TIMEOUT_HANDLER_WAIT_SECONDS = 12

# 讀取照片途中出錯之後，等頁面的網址更新的毫秒數：換頁的錯誤可能比新的網址早到，
# 而瀏覽器關閉之後網址就不會再更新，所以要先等一下，再判斷框架還在不在這篇文章
_NAVIGATION_SETTLE_MILLISECONDS = 100

# 略過任務時，在標準輸出印出的那一行紀錄的事件名稱，CloudWatch Logs Insights 可以用 event 欄位篩選
_SKIPPED_EVENT = "extraction_skipped"

# 略過原因：認領時任務不存在，或狀態不是處理中（已經完成或已經失敗）；沿用既有的值，既有的查詢照常可用
_SKIP_REASON_JOB_NOT_PROCESSING = "job_not_processing"

# 略過原因：完成期限已經過了（認領之後才發現，worker 會改送逾時失敗，不擷取）
_SKIP_REASON_FINISHING_DEADLINE_PASSED = "finishing_deadline_passed"

# 略過原因：任務已經被別的認領代號認領，例如 Lambda 重送了同一個背景事件，這次執行不再擷取
_SKIP_REASON_ALREADY_CLAIMED = "already_claimed"

# 略過原因：任務已逾期，任務服務在認領時已經把它改成逾時失敗
_SKIP_REASON_JOB_EXPIRED = "job_expired"

# 略過原因：任務服務依規則拒絕了認領（例如 conflict、malformed、bad_request），重送也不會成功；
# 這一種的紀錄多帶 error_code 欄位，記下任務服務回報的錯誤代號
_SKIP_REASON_CLAIM_REFUSED = "claim_refused"

# 擷取 log 存不進任務服務時，在標準輸出印出的那一行紀錄的事件名稱，CloudWatch Logs Insights 可以用 event 欄位篩選；
# 命名與欄位比照打包的 package_log_not_saved
_LOG_NOT_SAVED_EVENT = "extraction_log_not_saved"

# 拒絕任務時，在標準輸出印出的那一行紀錄的事件名稱，CloudWatch Logs Insights 可以用 event 欄位篩選
_REJECTED_EVENT = "extraction_rejected"

# 拒絕原因：認領回來的任務的 blog_url 不是單篇 Naver 部落格文章的網址（紀錄只放原因，不放使用者送來的網址）
_REJECT_REASON_BLOG_URL_NOT_ALLOWED = "blog_url_not_allowed"

# 結果太大、請求超過 jobs.client.MAX_ASYNC_REQUEST_BYTES 而改送失敗時，在標準輸出印出的那一行紀錄的事件名稱，
# CloudWatch Logs Insights 可以用 event 欄位篩選；欄位比照 Go 的 result_too_large
_RESULT_TOO_LARGE_EVENT = "result_too_large"

# 文章頁面被帶離 Naver、沒有取得照片時，寫進錯誤清單給使用者看的固定說明
_LEFT_NAVER_MESSAGE = "文章頁面轉往 Naver 以外的網站，無法擷取照片。"

# 要讀取的框架已經不是這篇文章（例如不公開的文章被 Naver 帶到文章列表）時，寫進錯誤清單給使用者看的固定說明；
# 和 Go 的 failureMessageArticleUnreadable 是同一句
_ARTICLE_UNREADABLE_MESSAGE = "無法讀取這篇文章，請確認網址是否正確，或稍後再試。"

# 取代太大的 complete 請求時，改送的失敗結果裡的說明（和 Go 的 resultTooLargeMessage 是同一句）
_RESULT_TOO_LARGE_MESSAGE = "解析出來的照片資料太多，無法保存，請改用照片較少的文章。"

# 取代太大的 fail 請求時（擷取的錯誤清單或例外訊息太長），改送的失敗結果裡的說明（和一般任務失敗的固定說明是同一句）
_FAILED_RESULT_TOO_LARGE_MESSAGE = "照片擷取失敗，請稍後再重新提交。"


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


def download_images_from_naver_blog(blog_url: str, job_id: str) -> DownloadResult:
    """從 Naver Blog 文章擷取所有原始圖片 URL

    透過 Playwright Chromium 訪問文章頁面，直接從 img 元素的
    data-lazy-src / src 屬性提取縮圖 URL，將 type 參數替換為
    w3840 取得最高解析度原圖。圖片依文章（文件）順序去重，
    每個網址只留第一次出現的位置，不依檔名重新排序。

    張數只依圖片元素計算，不從檔名推算：成功張數是去重後的網址數，
    失敗張數是讀不到可用網址的圖片元素數，總張數是兩者相加。

    只採用這篇文章的照片：Naver 會把看不到的文章帶到文章列表，那裡的照片不算（見 extraction.article_page）。
    瀏覽器只連得到 Naver 的主機（見 extraction.browser_hosts）；有任何導覽被擋下時，在瀏覽器關閉之後印一行
    extraction_navigation_blocked。

    沒有取得照片時，依序取第一個符合的原因，前三個都是三個張數 0、一句固定說明：
    1. 文章不存在：結果另外帶 failure_category，查詢路由依它回 HTTP 404
    2. 文章頁面被帶離 Naver
    3. 要讀取的框架已經不是這篇文章，例如不公開的文章
    4. 其他既有的錯誤，例如等不到圖片元素

    Args:
        blog_url (str): 單篇文章的正規網址，由 normalize_blog_url 回傳
        job_id (str): 任務 ID，只用在被擋下的導覽那行紀錄

    Returns:
        DownloadResult 包含擷取到的圖片 URL、錯誤訊息與統計資訊
    """
    blocked_navigations = browser_hosts.BlockedNavigationRecorder()
    missing_article = MissingArticleDetector(blog_url)
    result = _read_article_photos(blog_url, blocked_navigations, missing_article)
    blocked_navigations.log(job_id)
    if result.image_urls:
        return result
    if missing_article.article_missing:
        return DownloadResult(
            0,
            0,
            0,
            [],
            [ARTICLE_NOT_FOUND_MESSAGE],
            result.elapsed_time,
            failure_category=JobFailureCategory.ARTICLE_NOT_FOUND,
        )
    if blocked_navigations.main_frame_blocked:
        return DownloadResult(0, 0, 0, [], [_LEFT_NAVER_MESSAGE], result.elapsed_time)
    return result


def _stop_for_missing_article(start_time: float) -> DownloadResult:
    """已經確定文章不存在，不再等待圖片元素：組出沒有照片的結果，失敗種類由 download_images_from_naver_blog 加上

    Args:
        start_time (float): 擷取開始的時間，用來算耗時

    Returns:
        DownloadResult: 三個張數都是 0，錯誤只有文章不存在的固定說明
    """
    helper.debug_print("Naver 回報文章不存在，不等待圖片元素")
    return DownloadResult(0, 0, 0, [], [ARTICLE_NOT_FOUND_MESSAGE], helper.calculate_elapsed_time(start_time))


def _stop_for_unreadable_article(start_time: float) -> DownloadResult:
    """要讀取的框架已經不是這篇文章，不採用裡面的照片：組出沒有照片的結果

    Args:
        start_time (float): 擷取開始的時間，用來算耗時

    Returns:
        DownloadResult: 三個張數都是 0，錯誤只有讀不到文章的固定說明
    """
    helper.debug_print("框架已經不是這篇文章，不採用裡面的照片")
    return DownloadResult(0, 0, 0, [], [_ARTICLE_UNREADABLE_MESSAGE], helper.calculate_elapsed_time(start_time))


def _left_article_after_error(page: Page, blog_url: str, missing_article: MissingArticleDetector) -> bool:
    """讀取照片途中出錯之後，判斷是不是因為頁面或框架被帶離這篇文章；要在關閉瀏覽器之前呼叫

    先等一小段時間讓網址更新，再重新取得讀圖片的框架：整個頁面離開時 mainFrame 會被移除，原本拿到的框架停在舊網址。
    只有已經離開時，才判斷文章是不是不存在；還在這篇文章時不讀框架的內容，因為讀內容沒有逾時，頁面卡住時會一直等。

    Args:
        page (Page): 用來開啟文章的頁面
        blog_url (str): 單篇文章的正規網址
        missing_article (MissingArticleDetector): 已經離開時，讓它記下文章不存在的證據

    Returns:
        bool: 要讀取的框架已經不是這篇文章時為 True
    """
    # 頁面或瀏覽器已經關閉時等待會失敗，直接用現在的網址判斷
    with contextlib.suppress(Exception):
        page.wait_for_timeout(_NAVIGATION_SETTLE_MILLISECONDS)
    current_frame = page.frame(name="mainFrame") or page
    if is_article_url(current_frame.url, blog_url):
        return False
    missing_article.examine(current_frame)
    return True


def _read_article_photos(
    blog_url: str,
    blocked_navigations: browser_hosts.BlockedNavigationRecorder,
    missing_article: MissingArticleDetector,
) -> DownloadResult:
    """開啟瀏覽器讀取一篇文章的照片網址，離開之前關閉瀏覽器並清掉暫存檔；任何錯誤都寫進結果，不往外拋

    瀏覽器的暫存檔集中放在系統暫存目錄底下的專用目錄（browser_cleanup.prepare_dedicated_dir）：
    driver 啟動的當下 TMPDIR 指向它（同一段時間 core 檔案大小的 soft limit 也是 0，瀏覽器當掉不寫 core dump），
    啟動後都還原。瀏覽器啟動後，不論從哪條路徑離開（正常結束、提早 return、拋出例外）都會關閉，而且只關一次；
    離開 Playwright 之後，專用暫存目錄一定會被刪除。關閉與刪除失敗都只記 log，不影響擷取結果。

    瀏覽器開啟的第一個網址就是傳進來的網址，不另外改寫；呼叫端（擷取 worker）負責先以 blog_url.normalize_blog_url
    整理成正規網址（https://blog.naver.com/<部落格 ID>/<文章編號>，一律是桌面版主機）。

    Args:
        blog_url (str): 單篇文章的正規網址
        blocked_navigations (browser_hosts.BlockedNavigationRecorder): 記下被擋下的導覽，由呼叫端決定怎麼影響結果
        missing_article (MissingArticleDetector): 記下文章不存在的證據；開始等圖片之前已經有證據就提早結束，
            結果的說明與失敗種類由呼叫端決定

    Returns:
        DownloadResult: 從頁面讀到的結果，還沒有依上面兩個物件記下的事調整
    """
    start_time = helper.get_current_time()
    errors = []
    img_urls = []
    # 讀不到可用網址的圖片元素數（沒有 data-lazy-src 與 src，或值不是以 http 開頭）；沒有網址可以比對是不是同一張，所以不去重
    unusable_element_count = 0
    # 讀取圖片的框架；還沒開啟文章時是 None
    frame = None
    # 這次擷取的專用暫存目錄；還沒建立時是 None
    dedicated_dir = None
    # 讀取途中出錯，而且在關閉瀏覽器之前確認過框架已經離開這篇文章
    left_article = False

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
                    *browser_hosts.LAUNCH_ARGUMENTS,  # 安全邊界：瀏覽器只連得到 Naver 的主機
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
                blocked_navigations.watch(context, page)
                missing_article.watch(context, page)

                # 這裡開啟的就是呼叫端交來的正規網址（一律是桌面版主機，頁面結構是桌面版），不再改寫網址：
                # 手機版與大小寫不同的寫法，都已在 normalize_blog_url 整理成正規網址
                # 這行只說明正在開啟文章頁面，不記網址：網址已存在任務文件裡，不必再多寫一份進擷取 log
                helper.debug_print("正在開啟文章頁面")
                page.goto(blog_url, wait_until="domcontentloaded", timeout=30000)
                page.wait_for_timeout(500)  # 等待頁面穩定
                missing_article.examine(page.frame(name="mainFrame") or page)
                if missing_article.article_missing:
                    return _stop_for_missing_article(start_time)

                # 等待 mainFrame 載入
                try:
                    page.wait_for_selector("iframe#mainFrame", timeout=5000)
                except Exception:
                    pass
                frame = page.frame(name="mainFrame") or page
                missing_article.examine(frame)
                if missing_article.article_missing:
                    return _stop_for_missing_article(start_time)

                helper.debug_print(f"使用 frame: {'mainFrame' if page.frame(name='mainFrame') else 'page'}")

                # 等待圖片載入；逾時的話先記下來，下面還要看框架是不是仍停在這篇文章
                timed_out = False
                try:
                    helper.debug_print("等待圖片元素載入...")
                    frame.wait_for_selector("img.se-image-resource.egjs-visible", timeout=10000)
                    helper.debug_print("圖片元素已載入")
                except PlaywrightTimeoutError:
                    timed_out = True
                except Exception as e:
                    if _left_article_after_error(page, blog_url, missing_article):
                        return _stop_for_unreadable_article(start_time)
                    error_msg = str(e)
                    if "closed" in error_msg.lower():
                        wait_error = f"瀏覽器/頁面被關閉: {error_msg}"
                    else:
                        wait_error = f"載入圖片時發生錯誤: {error_msg}"
                    elapsed = helper.calculate_elapsed_time(start_time)
                    return DownloadResult(0, 0, 0, [], [wait_error], elapsed)

                img_elements = []
                skipped_elements = []
                if not timed_out:
                    # 額外等待確保所有圖片都載入
                    page.wait_for_timeout(500)

                    img_elements = frame.query_selector_all("img.se-image-resource.egjs-visible")
                    # 沒有 egjs-visible 標記的圖片不擷取，只記下數量，才看得出有沒有漏抓照片
                    skipped_elements = frame.query_selector_all("img.se-image-resource:not(.egjs-visible)")

                # 等待期間整個頁面可能被帶到別頁，mainFrame 因此被移除、網址停在舊值，所以判斷之前要重新取得
                frame = page.frame(name="mainFrame") or page
                missing_article.examine(frame)
                # 查完圖片元素、讀出網址之前才確認：在查詢之前確認的話，框架可能在兩者之間被帶走，查到的就是別頁的圖片
                if not is_article_url(frame.url, blog_url):
                    return _stop_for_unreadable_article(start_time)

                if timed_out:
                    elapsed = helper.calculate_elapsed_time(start_time)
                    return DownloadResult(0, 0, 0, [], ["等待圖片元素超時"], elapsed)

                # 確認框架仍停在這篇文章之後才記：已經離開的話，數到的是別頁的圖片，查日誌時會誤以為這篇文章漏抓照片
                helper.debug_print(
                    f"找到 {len(img_elements)} 張圖片，另有 {len(skipped_elements)} 張沒有 egjs-visible 標記、不擷取"
                )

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
                        # 這個元素讀不到可用網址，算一次失敗
                        unusable_element_count += 1
                        helper.debug_print(f"第 {i + 1} 張圖片無有效 URL，跳過")
                        continue

                    # 替換 type 參數為 w3840（原圖解析度）
                    full_url = re.sub(r"\?type=\w+", "?type=w3840", raw_url)
                    img_urls.append(full_url)
                    helper.debug_print(f"第 {i + 1} 張圖片 URL: {full_url}")

                # 依文章順序去重，保留每個網址第一次出現的位置（不依檔名重新排序）
                img_urls = _dedup_urls(img_urls)
            except Exception:
                # 開啟文章之前就失敗（例如 goto）時照舊回原本的錯誤；之後的失敗可能是頁面被帶走，要在關閉瀏覽器之前判斷
                if frame is not None:
                    left_article = _left_article_after_error(page, blog_url, missing_article)
                raise
            finally:
                # 不論正常結束、提早 return 或拋出例外，都在這裡關閉瀏覽器，而且只關一次；
                # 關閉本身失敗只記 log，不改變擷取結果
                try:
                    browser.close()
                except Exception as close_error:
                    helper.debug_print(f"關閉瀏覽器時發生錯誤: {close_error}")

        # 張數只依圖片元素計算，不從檔名推算：
        # 成功是去重後的網址數、失敗是讀不到可用網址的元素數，總數是兩者相加
        successful_downloads = len(img_urls)
        failure_downloads = unusable_element_count

        elapsed = helper.calculate_elapsed_time(start_time)
        return DownloadResult(
            total_images=successful_downloads + failure_downloads,
            successful_downloads=successful_downloads,
            failure_downloads=failure_downloads,
            image_urls=img_urls,
            errors=errors,
            elapsed_time=elapsed,
        )

    except Exception as e:
        # 框架換頁的當下讀取圖片元素會拋出例外，這時要說明的是讀不到這篇文章，不是瀏覽器的英文訊息。
        # 只用關閉瀏覽器之前的結論：關閉的過程可能把框架移除，這時再取得的會是最上層頁面
        if left_article:
            return _stop_for_unreadable_article(start_time)
        elapsed = helper.calculate_elapsed_time(start_time)
        return DownloadResult(0, 0, 0, [], [str(e)], elapsed)
    finally:
        # 瀏覽器與 driver 都已經結束（或根本沒啟動），把專用暫存目錄整個刪掉；
        # 刪除失敗只記 log，不改變擷取結果
        try:
            if dedicated_dir is not None:
                removed_bytes = browser_cleanup.remove_dedicated_dir(dedicated_dir)
                helper.debug_print(f"已刪除專用暫存目錄，共 {removed_bytes} 位元組")
        except Exception as cleanup_error:
            helper.debug_print(f"刪除專用暫存目錄時發生錯誤: {cleanup_error}")


class _WriteClaim:
    """決定「誰負責把結果寫回任務」：主執行緒（擷取結果）與背景計時器（逾時處理）只有一方能取得

    鎖只用來保護「檢查並設定旗標」這一小段；取得之後向任務服務送出結果都不在鎖裡進行，
    所以主執行緒卡在擷取裡的時候，計時器仍然拿得到寫回權。
    另外記下取得的是不是逾時處理，讓主執行緒在離開前能等逾時處理做完；等不到時，讓逾時處理知道要放棄剩下的步驟。
    """

    def __init__(self):
        """建立還沒有任何一方取得寫回權的狀態"""
        # 保護 _claimed 與 _claimed_by_timeout 的鎖；只在檢查與設定它們的瞬間持有，擷取與向任務服務送出結果時都不會持有
        self._lock = threading.Lock()
        # 「已寫回」旗標：True 代表已經有一方取得寫回權（把結果送給任務服務由它負責），另一方不能再送
        self._claimed = False
        # 取得寫回權的是不是逾時處理：True 代表逾時處理已經開始（或已經做完）；沒有人取得，或取得的是主執行緒時為 False
        self._claimed_by_timeout = False
        # 逾時處理做完時 set（成功或失敗都會）；主執行緒離開前用它等逾時處理做完
        self._timeout_handling_done = threading.Event()
        # 主執行緒等不到逾時處理做完、決定返回時 set；逾時處理看到它就不再做任何事
        self._timeout_handling_abandoned = threading.Event()

    def claim(self, for_timeout: bool = False) -> bool:
        """嘗試取得寫回權，只有第一個呼叫的人拿得到

        Args:
            for_timeout (bool): 呼叫端是不是逾時處理；逾時處理取得時會記下來，讓主執行緒知道要等它做完

        Returns:
            bool: 第一次呼叫時為 True，呼叫端負責把結果送給任務服務；之後的呼叫一律為 False，代表別人已經取得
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

    def timeout_handling_abandoned(self) -> bool:
        """逾時處理在每一步之前，以及寫 debug 訊息之前呼叫：主執行緒是不是已經不再等它

        為 True 時主執行緒可能已經返回，同一個執行環境可能正在處理下一次呼叫；
        這時再停止行程，停掉的會是新任務的瀏覽器，再寫 log，會混進新任務的 log。

        Returns:
            bool: 主執行緒已經放棄等待時為 True，逾時處理要立刻結束
        """
        return self._timeout_handling_abandoned.is_set()

    def wait_for_timeout_handling(self, seconds: float) -> bool:
        """主執行緒離開前呼叫：確保逾時處理之後不會再開始，並等已經開始的逾時處理做完

        先把還沒有人取得的寫回權收起來（由主執行緒取得），逾時處理就不可能在主執行緒返回之後才開始；
        如果逾時處理已經取得寫回權，最多等 seconds 秒讓它做完；等不到就宣告放棄（見 timeout_handling_abandoned），
        它剩下的步驟才不會延續到下一次呼叫。
        不是由逾時處理取得寫回權時，什麼都不用等。

        Args:
            seconds (float): 最多等幾秒

        Returns:
            bool: 沒有逾時處理要等，或它已經做完時為 True；等了 seconds 秒它還沒做完、已宣告放棄時為 False
        """
        with self._lock:
            self._claimed = True
            timeout_handling_started = self._claimed_by_timeout
        if not timeout_handling_started:
            return True
        finished = self._timeout_handling_done.wait(seconds)
        if not finished:
            self._timeout_handling_abandoned.set()
        return finished


def _finishing_deadline(claimed_job: dict, invocation_end: float) -> float:
    """算出 worker 的完成期限：呼叫結束時間與認領回來的任務期限較早的那個，再提早 _FINISH_RESERVE_SECONDS 秒

    任務期限取自認領回來的任務的 expires_at：任務服務的 claim 保證處理中任務的 expires_at 是整數
    （不是整數時認領就回 malformed），jobs.client 收到回應時也會再檢查一次，worker 都不會走到這裡，所以不需要再推算期限。

    Args:
        claimed_job (dict): 認領回來的任務文件
        invocation_end (float): 這次 Lambda 呼叫預計結束的時間（UTC 秒）

    Returns:
        float: 完成期限（UTC 秒）；worker 要在這個時間之前把任務結果送給任務服務，並保存 log
    """
    return min(invocation_end, claimed_job["expires_at"]) - _FINISH_RESERVE_SECONDS


def _run_extraction(job_id: str, blog_url: str) -> tuple[JobStatus, dict]:
    """執行擷取，並依結果決定任務要標成什麼狀態、寫入什麼內容；不向任務服務送任何請求

    有圖片網址就是完成；沒有圖片網址但有錯誤就是失敗；兩者都沒有（例如文章本身沒有圖片）也是完成。
    擷取拋出例外時，任務標成失敗，內容只有 error 欄位。

    Args:
        job_id (str): 任務 ID，只用在紀錄
        blog_url (str): 單篇文章的正規網址，原樣交給瀏覽器開啟

    Returns:
        tuple[JobStatus, dict]: 任務要標成的狀態，以及要寫進任務的結果內容
    """
    try:
        result = download_images_from_naver_blog(blog_url, job_id)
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


def _save_extraction_log(job_id: str, claim_token: str):
    """請任務服務保存這次執行收集到的 log；失敗只印一行 extraction_log_not_saved，不重試，也不讓這次執行失敗

    log 只是除錯資料，結果早就送出了。如果讓例外往外拋，Lambda 重送的事件只會得到 already_claimed，一樣補不回 log。
    紀錄只放例外的類別名稱，不放錯誤訊息，避免把函式名稱這類內容帶進日誌；不受 DEBUG_MODE 影響。

    Args:
        job_id (str): 任務 ID
        claim_token (str): 這次執行認領任務時用的認領代號
    """
    try:
        job_client.save_extraction_log(job_id, claim_token, helper.get_logs())
    except Exception as error:
        helper.log_event({"event": _LOG_NOT_SAVED_EVENT, "job_id": job_id, "error_type": type(error).__name__})


def _mark_job_timed_out(job_id: str, claim_token: str, write_claim: _WriteClaim):
    """背景計時器在完成期限到時呼叫：擷取還沒結束，就請任務服務把任務標成逾時失敗、停止瀏覽器行程，再保存目前的 log

    這個函式在計時器自己的執行緒裡執行，那時主執行緒可能還卡在擷取裡。
    沒有取得寫回權（主執行緒已經在送結果）就什麼都不做。取得之後依序做三件事（時間預算見設計「計時到期改送 timed_out」）：
    1. 送出帶 timed_out 的 fail：逾時結果由任務服務寫入，worker 不自己算；非同步呼叫，最多約 5 秒
    2. 停止瀏覽器行程（只在 Lambda 裡動作）：讓主執行緒卡住的 Playwright 呼叫，因為跟瀏覽器的連線中斷而結束；
       只掃描行程表並送出停止訊號，以正式映像、1.2 個核心實測 20 次，最長 0.003 秒
    3. 保存目前收集到的 log：同步呼叫、只送一次，最多 4 秒。排在最後，保存的 log 才含有前兩步的紀錄
    第 1 步與第 2 步各自攔截例外、只記進 log（只記例外的類別名稱，不記訊息，因為訊息可能帶函式名稱），因為計時器執行緒裡拋出的例外沒有人接得到；
    其中一步失敗，仍會繼續做後面的步驟。第 1 步送出失敗時，主執行緒之後也不會再送結果，任務等期限收斂成逾時失敗。
    第 3 步失敗只印一行 extraction_log_not_saved（見 _save_extraction_log）。
    做完（或三步都失敗）之後一定會通知寫回權，主執行緒離開前會等這個通知，最多等到完成期限之後 _TIMEOUT_HANDLER_WAIT_SECONDS 秒。
    主執行緒等不下去而返回之後，同一個執行環境可能已經在處理下一次呼叫，所以每一步之前、停止每一個行程之前，
    以及每一步結束之後寫 debug 訊息之前，都先確認有沒有被放棄，被放棄就立刻結束。已經送出的那個請求收不回來，
    但它帶的是這個任務的 ID 與認領代號，不會改到別的任務。

    Args:
        job_id (str): 任務 ID
        claim_token (str): 這次執行認領任務時用的認領代號，寫回與保存 log 都要帶
        write_claim (_WriteClaim): 與主執行緒共用的寫回權
    """
    if not write_claim.claim(for_timeout=True):
        return

    try:
        helper.debug_print(f"任務 {job_id} 擷取超過完成期限，任務標成失敗")
        # 這一步結束之後要記的 debug 訊息；None 代表沒有要記的
        message = None
        try:
            job_client.fail(job_id, claim_token, timed_out=True)
        except Exception as e:
            message = f"任務 {job_id} 逾時後送出失敗狀態時發生錯誤: {type(e).__name__}"
        if write_claim.timeout_handling_abandoned():
            return
        if message is not None:
            helper.debug_print(message)

        try:
            stopped_count = browser_cleanup.stop_leftover_browsers(
                should_continue=lambda: not write_claim.timeout_handling_abandoned()
            )
            message = f"任務 {job_id} 逾時，已停止 {stopped_count} 個瀏覽器行程"
        except Exception as e:
            message = f"任務 {job_id} 逾時後停止瀏覽器行程時發生錯誤: {type(e).__name__}"
        if write_claim.timeout_handling_abandoned():
            return
        helper.debug_print(message)

        _save_extraction_log(job_id, claim_token)
    finally:
        write_claim.finish_timeout_handling()


def _reject_job_for_blog_url(job_id: str, claim_token: str):
    """認領回來的任務的網址不是單篇 Naver 部落格文章的網址時，請任務服務把任務標成失敗；不啟動瀏覽器、不擷取

    依序做兩件事：印一行 extraction_rejected 紀錄（只有事件名稱、任務 ID 與原因，不放使用者送來的網址）、
    送出 fail（結果只有固定訊息 BLOG_URL_REJECTED_MESSAGE，形狀和擷取拋出例外時相同）；擷取 log 由呼叫端最後一定會保存。
    標成失敗而不是略過：略過的話任務要等期限（建立後 8 分鐘）才會被收斂成「照片擷取逾時」，訊息會誤導使用者。

    過去要「先存 log 再標失敗」，是因為任務一失敗，Lambda 重送的事件就會被開始前檢查略過，拒絕紀錄就補不回來；
    現在 Lambda 重送的事件一律得到 already_claimed，順序不再影響能不能補完。
    會走到這裡的，只有在共用網址規則（01）之前提交入口接受過的舊任務，例如部落格首頁的網址。

    Args:
        job_id (str): 任務 ID
        claim_token (str): 這次執行認領任務時用的認領代號

    Raises:
        workers.ServiceCallFailure: Lambda 不接受這筆 fail；呼叫端會先保存 log 再讓例外往外拋
    """
    helper.debug_print(f"任務 {job_id} 的 blog_url 不是單篇 Naver 部落格文章的網址，不擷取，任務標成失敗")
    helper.log_event({"event": _REJECTED_EVENT, "job_id": job_id, "reason": _REJECT_REASON_BLOG_URL_NOT_ALLOWED})
    job_client.fail(job_id, claim_token, result={"error": BLOG_URL_REJECTED_MESSAGE})


def _log_skipped(job_id: str, reason: str, error_code: str | None = None):
    """印一行 extraction_skipped 紀錄，說明這次執行為什麼沒有擷取；不受 DEBUG_MODE 影響，每次呼叫剛好一行

    紀錄只有事件名稱、任務 ID 與原因，不放網址、認領代號或例外訊息；原因是 claim_refused 時才多一個 error_code。

    Args:
        job_id (str): 任務 ID
        reason (str): 略過的原因，是上面 _SKIP_REASON_ 開頭的常數之一
        error_code (str | None): 任務服務拒絕認領時回報的錯誤代號（例如 conflict、malformed、bad_request）；其他原因是 None，不放進紀錄
    """
    entry = {"event": _SKIPPED_EVENT, "job_id": job_id, "reason": reason}
    if error_code is not None:
        entry["error_code"] = error_code
    helper.log_event(entry)


def _stop_after_finishing_deadline(job_id: str, claim_token: str, finish_by: float) -> bool:
    """完成期限已經過了的話，不擷取，把任務標成逾時失敗；開始擷取之前呼叫兩次：認領之後，以及啟動瀏覽器之前的清理做完之後

    期限已過時依序印一行 extraction_skipped（finishing_deadline_passed）、送出帶 timed_out 的 fail，逾時結果由任務服務寫入。

    Args:
        job_id (str): 任務 ID
        claim_token (str): 這次執行認領任務時用的認領代號
        finish_by (float): 完成期限（UTC 秒），由 _finishing_deadline 算出

    Returns:
        bool: 期限已過、已經處理好時為 True，呼叫端不能再啟動瀏覽器；還沒過時為 False

    Raises:
        workers.ServiceCallFailure: Lambda 不接受這筆 fail；呼叫端會先保存 log 再讓例外往外拋
    """
    now = time.time()
    if now < finish_by:
        return False
    helper.debug_print(f"任務 {job_id} 已超過完成期限（完成期限 {finish_by}，現在 {now}），不擷取，任務標成逾時失敗")
    _log_skipped(job_id, _SKIP_REASON_FINISHING_DEADLINE_PASSED)
    job_client.fail(job_id, claim_token, timed_out=True)
    return True


def _claim_job(job_id: str, claim_token: str, request_id: str) -> dict | None:
    """向任務服務認領任務，並依結果決定這次執行要不要繼續；比照 Go 的 claimJob

    - 認領成功：回傳認領回來的任務文件（含 blog_url 與 expires_at），這次執行繼續
    - 任務不存在或不是處理中（not_found、not_processing）、已被別的認領代號認領（already_claimed）、已逾期（expired，
      任務服務已寫入逾時失敗）：印一行 extraction_skipped（reason 依序是 job_not_processing、already_claimed、job_expired），回傳 None，
      這次執行正常結束
    - 任務服務依規則拒絕（conflict、malformed、bad_request 等其他認得的錯誤代號，重送也不會成功）：印一行 extraction_skipped，
      reason 是 claim_refused 並帶 error_code，回傳 None，這次執行正常結束；不讓 Lambda 白白重送
    - 任務服務忙碌（unavailable，條件寫入連續被搶先），或被 Lambda 節流（這次呼叫沒有執行）：讓例外往外拋，不印 extraction_skipped，
      這次執行以錯誤結束，Lambda 重送事件是安全的
    - 呼叫被確定拒絕（HTTP 400、403、404、413，例如沒有權限、函式不存在，見 ServiceCallFailure.is_definite_rejection）：
      認領一定沒有執行，再認領一次結果也相同，所以直接讓例外往外拋，這次執行以錯誤結束，由 Lambda 重送事件
    - 其他呼叫失敗（函式錯誤、逾時、回應不是 JSON 物件或形狀不對、不認得的錯誤代號）：結果不明，任務服務可能已經寫入認領才失敗，
      所以以同一個認領代號與 request id 再認領一次（任務服務對同一個代號回已保存的任務，不會把自己擋成 already_claimed），
      再依第二次的結果照上面的規則處理；第二次又是這一類失敗就讓例外往外拋

    extraction_skipped 每次執行最多印一行：第一次結果不明時不印，只依最後一次的結果印。
    沒有拿到任務時不啟動瀏覽器、不擷取，也不向任務服務送其他請求（包括保存 log）。

    Args:
        job_id (str): 任務 ID，擷取 worker 事件裡的 job_id
        claim_token (str): 這次執行的認領代號（小寫 UUID），兩次認領用同一個
        request_id (str): 這次 Lambda 呼叫的 request id（context.aws_request_id），兩次認領用同一個

    Returns:
        dict | None: 認領成功時是認領回來的任務文件；沒有拿到任務、已印好略過紀錄時是 None

    Raises:
        jobs.errors.JobConflictError: 任務服務回報 unavailable
        workers.ServiceThrottledError: 任務服務被節流
        workers.ServiceCallFailure: 呼叫被確定拒絕，或第二次認領也是結果不明的呼叫失敗
    """
    try:
        try:
            return job_client.claim(job_id, claim_token, request_id)
        except ServiceThrottledError:
            # 被節流時這次呼叫沒有執行，任務服務沒有寫入任何東西，不必再試，交給 Lambda 重送
            raise
        except ServiceCallFailure as failure:
            if failure.is_definite_rejection:
                raise
            helper.debug_print(f"任務 {job_id} 認領的結果不明（{type(failure).__name__}），以同一個認領代號再認領一次")
            return job_client.claim(job_id, claim_token, request_id)
    except (JobNotFoundError, JobNotProcessingError):
        helper.debug_print(f"任務 {job_id} 不存在或已不是處理中，不擷取")
        _log_skipped(job_id, _SKIP_REASON_JOB_NOT_PROCESSING)
    except JobAlreadyClaimedError:
        helper.debug_print(f"任務 {job_id} 已被別的認領代號認領，不擷取")
        _log_skipped(job_id, _SKIP_REASON_ALREADY_CLAIMED)
    except JobExpiredError:
        helper.debug_print(f"任務 {job_id} 已逾期，任務服務已標成逾時失敗，不擷取")
        _log_skipped(job_id, _SKIP_REASON_JOB_EXPIRED)
    except JobRequestMismatchError:
        helper.debug_print(f"任務 {job_id} 與認領請求不符，任務服務拒絕認領，不擷取")
        _log_skipped(job_id, _SKIP_REASON_CLAIM_REFUSED, JobServiceErrorCode.CONFLICT.value)
    except MalformedJobError:
        helper.debug_print(f"任務 {job_id} 的資料格式錯誤，任務服務拒絕認領，不擷取")
        _log_skipped(job_id, _SKIP_REASON_CLAIM_REFUSED, JobServiceErrorCode.MALFORMED.value)
    except ClaimMismatchError:
        helper.debug_print(f"任務 {job_id} 的認領代號不符，任務服務拒絕認領，不擷取")
        _log_skipped(job_id, _SKIP_REASON_CLAIM_REFUSED, JobServiceErrorCode.CLAIM_MISMATCH.value)
    except job_client.UnmappedJobServiceRuleError as error:
        helper.debug_print(f"任務 {job_id} 被任務服務依規則拒絕認領，不擷取")
        _log_skipped(job_id, _SKIP_REASON_CLAIM_REFUSED, error.code.value)
    return None


def _publish_outcome(job_id: str, claim_token: str, status: JobStatus, result_data: dict, extraction_started_at: float):
    """把擷取的結果送給任務服務：完成送 complete，失敗送 fail；請求太大送不出時，改送內容很小的 fail

    jobs.client 在請求的 JSON 文字超過 jobs.client.MAX_ASYNC_REQUEST_BYTES（256 KiB，剛好等於上限仍會送）時不送，
    拋出 RequestTooLargeError。這時任務服務完全沒有被呼叫，任務仍在處理中，所以這裡：
    - 印一行 result_too_large 紀錄，欄位依序是 event、job_id、image_url_count（被取代的請求裡的照片網址數量，
      擷取拋出例外的 fail 沒有照片網址，是 0）、max_request_bytes（大小上限）；不受 DEBUG_MODE 影響，不放網址與結果內容
    - 改送 fail，結果是擷取結果的形狀：三個計數是 0、image_urls 是空的、errors 只有一句說明、elapsed_time 沿用擷取的耗時
      （擷取拋出例外的結果沒有 elapsed_time，改用 extraction_started_at 到現在的秒數）；說明依被取代的請求而定：
      原本是 complete 用 _RESULT_TOO_LARGE_MESSAGE，原本是 fail 用 _FAILED_RESULT_TOO_LARGE_MESSAGE
    改送的 fail 又送出失敗時，不再處理，例外照常往外拋（呼叫端會先保存 log）。

    Args:
        job_id (str): 任務 ID
        claim_token (str): 這次執行認領任務時用的認領代號
        status (JobStatus): 擷取的結果要標成的狀態，已完成送 complete，已失敗送 fail
        result_data (dict): 要寫進任務的結果內容
        extraction_started_at (float): 擷取開始的時間（UTC 秒），結果沒有 elapsed_time 時用來算擷取花了多久

    Raises:
        workers.ServiceCallFailure: Lambda 不接受 complete 或 fail（含改送的那一筆）
    """
    try:
        if status == JobStatus.COMPLETED:
            job_client.complete(job_id, claim_token, result_data)
        else:
            job_client.fail(job_id, claim_token, result=result_data)
    except job_client.RequestTooLargeError:
        helper.log_event(
            {
                "event": _RESULT_TOO_LARGE_EVENT,
                "job_id": job_id,
                "image_url_count": len(result_data.get("image_urls", [])),
                "max_request_bytes": job_client.MAX_ASYNC_REQUEST_BYTES,
            }
        )
        if status == JobStatus.COMPLETED:
            message = _RESULT_TOO_LARGE_MESSAGE
        else:
            message = _FAILED_RESULT_TOO_LARGE_MESSAGE
        job_client.fail(
            job_id,
            claim_token,
            result={
                "total_images": 0,
                "successful_downloads": 0,
                "failure_downloads": 0,
                "image_urls": [],
                "errors": [message],
                "elapsed_time": result_data.get(
                    "elapsed_time", round(helper.calculate_elapsed_time(extraction_started_at), 2)
                ),
            },
        )


def _extract_claimed_job(job_id: str, claim_token: str, claimed_job: dict, invocation_end: float):
    """處理已經認領成功的任務：檢查完成期限與網址、擷取，再把結果送給任務服務；不保存 log（由呼叫端最後保存）

    依序做這些事：
    1. 完成期限已經過了（認領花掉了時間，或任務快到期才重送事件）：不擷取，印一行 extraction_skipped
       （finishing_deadline_passed），送出帶 timed_out 的 fail，逾時結果由任務服務寫入
    2. 網址檢查：認領回來的任務的 blog_url（事件帶的網址一律不看）經 normalize_blog_url，不合格就不清理、不啟動瀏覽器、不擷取，
       印一行 extraction_rejected 並送出 fail（見 _reject_job_for_blog_url）；合格時交給擷取、也是瀏覽器第一個開啟的，
       是 normalize_blog_url 回傳的正規網址（一律是桌面版主機），不再用別的方式改寫
    3. 清理並印出 start 資源紀錄；清理花掉的時間可能讓完成期限已經過了，所以再檢查一次，已過就照第 1 項處理、不啟動瀏覽器。
       還沒過才啟動背景計時器（到完成期限時，如果擷取還沒結束，由 _mark_job_timed_out
       依序送 timed_out 的 fail、停止瀏覽器行程、保存 log）
    4. 擷取，並依結果送出 complete 或 fail（請求太大送不出時，改送內容很小的 fail，見 _publish_outcome）；
       主執行緒與計時器靠同一份寫回權決定誰送：先取得的一方送，另一方不送
    5. 取消計時器；逾時處理如果已經開始，最多等到完成期限之後 _TIMEOUT_HANDLER_WAIT_SECONDS 秒讓它做完，
       等不到就要它放棄剩下的步驟，免得延續到同一個執行環境的下一次呼叫；再清理一次並印出 end 資源紀錄。
       只要做過第 3 步，這一步就一定會做

    網址通過檢查之前，worker 自己記的 log 都不放網址（它可能帶換行或其他控制字元，寫進 log 會偽造出多行紀錄）；
    通過檢查後只記一行「檢查通過」，不記網址。

    Args:
        job_id (str): 任務 ID
        claim_token (str): 這次執行認領任務時用的認領代號
        claimed_job (dict): 認領回來的任務文件，取它的 blog_url 與 expires_at
        invocation_end (float): 這次 Lambda 呼叫預計結束的時間（UTC 秒）

    Raises:
        workers.ServiceCallFailure: Lambda 不接受 complete 或 fail（含請求太大時改送的 fail）
    """
    finish_by = _finishing_deadline(claimed_job, invocation_end)
    if _stop_after_finishing_deadline(job_id, claim_token, finish_by):
        return

    # 檢查認領回來的任務的網址：合格時是正規網址（https://blog.naver.com/<部落格 ID>/<文章編號>），之後交給擷取、讓瀏覽器開啟的就是這個值；
    # 不合格（含任務沒有 blog_url）是 None。放在清理與啟動瀏覽器之前，不合格的網址不會被瀏覽器開啟
    normalized_blog_url = normalize_blog_url(claimed_job.get("blog_url"))
    if normalized_blog_url is None:
        _reject_job_for_blog_url(job_id, claim_token)
        return
    # 這行只說明檢查通過，不記網址：網址已存在任務文件裡，不必再多寫一份進 log
    helper.debug_print("網址檢查通過，開始擷取")

    # 寫回權：主執行緒（擷取結果）與計時器（逾時處理）只有先取得的一方能把結果送給任務服務
    write_claim = _WriteClaim()

    # 擷取前先清理一次並印出 start 資源紀錄；清理失敗只記 log、不往外拋
    browser_cleanup.clean_up_and_report(job_id, browser_cleanup.PHASE_START)

    # 背景計時器；建立之前先維持 None，finally 才知道要不要取消
    timer = None
    try:
        if _stop_after_finishing_deadline(job_id, claim_token, finish_by):
            return

        # 計時器要等的秒數：完成期限減去現在（清理花掉的時間也要扣）；剛檢查完期限才到的話就是 0，立刻觸發
        wait_seconds = max(0.0, finish_by - time.time())
        timer = threading.Timer(wait_seconds, _mark_job_timed_out, args=(job_id, claim_token, write_claim))
        # 設成 daemon，行程結束時不必等它
        timer.daemon = True
        timer.start()

        # 擷取開始的時間：擷取拋出例外時結果沒有耗時，請求太大要改送小的 fail 時，用它算擷取花了多久
        extraction_started_at = time.time()
        status, result_data = _run_extraction(job_id, normalized_blog_url)
        if write_claim.claim():
            _publish_outcome(job_id, claim_token, status, result_data, extraction_started_at)
        else:
            helper.debug_print(f"任務 {job_id} 已逾時寫回，這次的結果不送出")
    finally:
        # 先取消計時器（還沒觸發的就不會再觸發），再等已經開始的逾時處理做完，
        # 然後清理一次並印出 end 資源紀錄（這時瀏覽器已經關閉）；
        # 放在 finally 裡，只要做過 start 清理，任何路徑都會做這一次
        if timer is not None:
            timer.cancel()
        # 從完成期限起算，不從現在起算：擷取卡住時要等瀏覽器被停止才走到這裡，那時可能已經過了好幾秒
        wait_until = finish_by + _TIMEOUT_HANDLER_WAIT_SECONDS
        if not write_claim.wait_for_timeout_handling(max(0.0, wait_until - time.time())):
            helper.debug_print(
                f"任務 {job_id} 的逾時處理到完成期限之後 {_TIMEOUT_HANDLER_WAIT_SECONDS} 秒仍未結束，"
                "放棄剩下的步驟，照常清理並保存 log"
            )
        browser_cleanup.clean_up_and_report(job_id, browser_cleanup.PHASE_END)


@worker("photos")
def handle_extraction_worker(event, context):
    """背景 worker：認領任務、執行 Playwright 爬取圖片，結果與 log 一律經任務服務寫回

    由任務服務的提交（jobs.submission.submit_regular_job）透過 Lambda 非同步呼叫觸發，派送的事件只帶 job_id。
    worker 只看事件的 job_id，事件就算帶了 blog_url 也一律忽略：
    網址取自認領回來的任務，事件與任務就不可能不一致。worker 不讀寫任何 S3 物件，任務與 log 都只經 jobs.client 向任務服務送請求。

    開始時先以新的 uuid4 認領代號與 Lambda 的 request id 認領任務（見 _claim_job）。認領是「每個任務最多擷取一次」的關卡：
    Lambda 重送同一個事件時會產生新的認領代號，得到 already_claimed 而不再擷取，所以記憶體用完的文章不會再重跑；
    沒有拿到任務時，不啟動瀏覽器、不擷取，也不向任務服務送其他請求。

    認領成功之後（_extract_claimed_job）：
    - 完成期限 = 「呼叫結束時間」與「認領回來的任務的 expires_at」兩者較早的那個，再提早 _FINISH_RESERVE_SECONDS 秒。
      呼叫結束時間是 worker 開始的時間加上 Lambda context 回報的剩餘時間
    - 完成期限已過（印 extraction_skipped，送帶 timed_out 的 fail）、或網址不合格（印 extraction_rejected，送 fail）時，不擷取
    - 其餘依序是清理、啟動背景計時器、擷取、依結果送出 complete 或 fail、取消計時器並等逾時處理、再清理一次。
      有圖片網址就送 complete；沒有圖片但有錯誤送 fail；兩者都沒有也送 complete；擷取拋出例外送 fail（結果只有 error 欄位）。
      complete 與 fail 是非同步呼叫，只代表事件已排進佇列；任務服務對期限之後才到的結果，會依規則把任務標成逾時失敗，不會是 completed。
      請求超過 256 KiB 時不送，改送內容很小的 fail 並印一行 result_too_large（見 _publish_outcome）
    - 擷取到完成期限還沒結束時，由計時器依序送 timed_out 的 fail、停止瀏覽器行程、保存 log（見 _mark_job_timed_out）；
      之後擷取才回傳的結果不送

    只要認領成功，不論後面怎麼結束（含送出失敗而讓例外往外拋），最後一定經 jobs.client.save_extraction_log 保存 log，
    保存失敗只印一行 extraction_log_not_saved，不影響結果（見 _save_extraction_log）。
    送不出 complete 或 fail 時，先保存 log，再讓例外往外拋，Lambda 重送的事件會得到 already_claimed，任務之後由期限收斂成逾時失敗。

    Args:
        event (dict): worker 事件，用到的只有 job_id
        context: Lambda context，由 workers.dispatch 傳入，用 get_remaining_time_in_millis() 取得剩餘時間，用 aws_request_id 當認領的 request id
    """
    job_id = event["job_id"]
    helper.clear_logs()
    # worker 開始的時間（UTC 秒），也是計算呼叫結束時間的基準
    started_at = time.time()
    # 這裡只記任務 ID：事件帶的網址不看，也不記
    helper.debug_print(f"Worker 開始處理任務: {job_id}")

    # 這次 Lambda 呼叫預計結束的時間（UTC 秒）：開始時間加上 context 回報的剩餘時間
    invocation_end = started_at + context.get_remaining_time_in_millis() / 1000

    # 這次執行的認領代號：每次執行都產生新的小寫 UUID（版本 4），Lambda 重送同一個事件時代號不同，所以不會再認領到同一個任務
    claim_token = str(uuid.uuid4())
    claimed_job = _claim_job(job_id, claim_token, context.aws_request_id)
    if claimed_job is None:
        # 沒有拿到任務（已印好 extraction_skipped）：不擷取，也不保存 log，免得蓋掉前一次執行留下的 log
        return

    try:
        _extract_claimed_job(job_id, claim_token, claimed_job, invocation_end)
    finally:
        # 認領成功之後一定保存 log：擷取完成、略過、拒絕或送出失敗而讓例外往外拋，都會先走到這裡
        _save_extraction_log(job_id, claim_token)
