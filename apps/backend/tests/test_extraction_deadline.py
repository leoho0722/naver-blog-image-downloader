"""擷取 worker 的開始前檢查與完成期限流程測試：只經由 Lambda 入口驗證 spec backend-photo-extraction。

涵蓋五件事：
- 開始前檢查：重試送來的 worker 事件遇到已結束、或已過完成期限的任務時，不擷取、不寫任何 S3 物件
  （任務文件與前一次執行留下的 log 都不動），只在標準輸出印一行 extraction_skipped
- 網址檢查：任務仍在處理中、也沒過完成期限，但事件的 blog_url 不是單篇 Naver 部落格文章的網址時，不清理、不啟動瀏覽器、不擷取，
  任務標成失敗（結果是固定訊息）、保存 log，標準輸出印一行 extraction_rejected；網址檢查排在上面兩個略過檢查之後，
  已結束或已過期的任務不論網址是什麼，都照舊只印 extraction_skipped；合格的網址整理成正規網址（一律是桌面版主機）
  後才交給擷取，瀏覽器開啟的就是它；
  拒絕時先保存 log、最後才標成失敗，保存 log 或標失敗遇到 S3 暫時性錯誤，重送同一個事件就能補完；
  不合格的原始網址不會出現在任何 log（保存到 S3 的 log、DEBUG_MODE 的標準輸出）
- 背景計時：擷取卡住時，到了完成期限（呼叫結束時間與任務期限較早的那個，再提早 20 秒），
  計時器把任務標成失敗並保存 log，之後擷取才回傳的結果不會改動任務
- 計時的長度：以替身攔截 threading.Timer 收到的秒數，不真的等待；另外用剩餘 20.2 秒的 context 跑一次真的計時
- 等逾時處理：擷取回傳時逾時處理還在停止瀏覽器行程，worker 要等它做完才返回，最後保存的 log 才含有它的紀錄

擷取卡住的做法，是把擷取函式換成等在 threading.Event 上的替身；worker 放在背景執行緒執行，
測試結束前（失敗時也一樣）一定放行擷取並等執行緒結束。時間一律用固定時鐘；
S3、Lambda 與擷取都是記憶體替身，不會連到真正的 AWS，也不會啟動瀏覽器。
"""

import contextlib
import importlib
import io
import json
import os
import threading
import unittest
from collections.abc import Callable
from dataclasses import dataclass
from typing import Any
from unittest import mock

from botocore.exceptions import ClientError
from flow_fakes import event_json_lines, freeze_time, lambda_context
from flow_wiring import Backend, install_backend_fakes

# 清理模組要在 flow_wiring 匯入之後才取得：flow_wiring 經由 app 載入擷取模組，擷取模組再載入它，這裡只是取同一個模組
browser_cleanup = importlib.import_module("extraction.browser_cleanup")

# 測試用的部落格文章網址
BLOG_URL = "https://blog.naver.com/user/1"
# 事先保存在 S3 的一般任務 job_id
JOB_ID = "deadline-job"
# 任務的建立時間（UTC 秒），也是多數測試固定時鐘的起點
CREATED_AT = 1_000
# 任務文件的 expires_at（UTC 秒）：建立時間再加 300 秒
EXPIRES_AT = 1_300
# 「任務期限比呼叫結束時間早」的測試所用的 expires_at（UTC 秒）：現在時間再加 60 秒
SOON_EXPIRES_AT = 1_060
# 真的計時的測試所用的任務建立時間（UTC 秒）：比固定的現在時間早 5 秒，逾時結果的 elapsed_time 才不會是 0
REAL_TIMER_CREATED_AT = 995
# 一般的呼叫剩餘時間（毫秒）：120 秒，與照片函式的逾時相同
INVOCATION_REMAINING_MS = 120_000
# 真的計時的測試所用的呼叫剩餘時間（毫秒）：20.2 秒，完成期限（先扣 20 秒）約在 0.2 秒後
SHORT_REMAINING_MS = 20_200
# 等待背景執行緒、計時器或任務狀態時最多等幾秒，避免修改前的程式讓測試永遠卡住
WAIT_SECONDS = 5
# 輪詢任務狀態時，每兩次檢查之間等待的秒數
POLL_INTERVAL_SECONDS = 0.01
# 任務逾時被標成失敗時，寫進任務結果的錯誤訊息
TIMEOUT_ERROR = "照片擷取逾時，請重新提交文章。"
# 確認 worker 仍然沒有返回時，最多等背景執行緒幾秒：夠短，測試不會拖慢；又夠長，worker 若沒有等逾時處理就一定已經結束
STILL_RUNNING_CHECK_SECONDS = 0.3
# worker 略過任務時，在標準輸出印出的那一行紀錄的事件名稱
SKIPPED_EVENT = "extraction_skipped"
# 略過紀錄的 reason：任務不存在或狀態不是處理中
SKIPPED_REASON_JOB_NOT_PROCESSING = "job_not_processing"
# 略過紀錄的 reason：完成期限已經過了
SKIPPED_REASON_FINISHING_DEADLINE_PASSED = "finishing_deadline_passed"
# worker 拒絕任務時，在標準輸出印出的那一行紀錄的事件名稱
REJECTED_EVENT = "extraction_rejected"
# 拒絕紀錄的 reason：事件的 blog_url 不是單篇 Naver 部落格文章的網址
REJECTED_REASON_BLOG_URL_NOT_ALLOWED = "blog_url_not_allowed"
# worker 開始清理（也就是準備啟動瀏覽器）時，在標準輸出印出的資源紀錄的事件名稱；被拒絕的任務不會印
RESOURCES_EVENT = "extraction_resources"
# 網址不合格時，任務失敗結果裡的固定訊息，逐字照 spec，不從後端程式匯入，後端改了訊息測試才會失敗
BLOG_URL_REJECTED_ERROR = "請貼上單篇 Naver 部落格文章的網址。"
# 不是 Naver 部落格的網址，spec 情境用的就是這個值
NOT_NAVER_BLOG_URL = "https://example.com/"
# 部落格首頁：主機正確但不是單篇文章；舊版提交入口接受過，已保存的任務可能帶著它，worker 要拒絕
BLOG_HOME_PAGE_URL = "https://blog.naver.com/user"
# 合格網址前後各帶空白與換行：整理成正規網址時要去掉前後空白
PADDED_BLOG_URL = f"  {BLOG_URL}\n"
# 規格範例「URLs the browser opens」的每一列：（情況名稱, 事件的 blog_url）；瀏覽器開啟的網址都是正規網址 BLOG_URL
ACCEPTED_WORKER_BLOG_URLS = (
    ("桌面版網址", "https://blog.naver.com/user/1"),
    ("手機版網址", "https://m.blog.naver.com/user/1"),
    ("大寫的手機版 scheme 與主機", "HTTPS://M.BLOG.NAVER.COM/user/1"),
    ("手機版的 PostView 寫法", "https://m.blog.naver.com/PostView.naver?blogId=user&logNo=1"),
)
# 放進不合格網址裡的特殊標記：它出現在任何 log 裡，就代表原始網址被記進 log
LEAK_MARKER = "leak-marker-7f3a9c"
# 不合格而且帶換行與特殊標記的網址：換行可以偽造出多行紀錄，標記用來確認原始網址有沒有被記進 log
INJECTED_BLOG_URL = f"https://example.com/\n[DEBUG] forged line {LEAK_MARKER}"
# 前一次執行（例如逾時處理）事先保存的擷取 log：略過任務時不能被蓋掉
EARLIER_LOG = {"job_id": JOB_ID, "logs": ["earlier run"]}
# 卡住的擷取之後才回傳的兩個圖片網址：任務已經失敗，這兩個網址不能出現在任務文件裡
IMAGE_URLS = [
    "https://postfiles.pstatic.net/blog/1.jpg?type=w3840",
    "https://postfiles.pstatic.net/blog/2.jpg?type=w3840",
]
# 「已完成」的任務保存的擷取結果：1 個圖片網址
COMPLETED_RESULT = {
    "total_images": 1,
    "successful_downloads": 1,
    "failure_downloads": 0,
    "image_urls": [IMAGE_URLS[0]],
    "errors": [],
    "elapsed_time": 0.5,
}
# 交給 Lambda 入口的擷取 worker 事件：每個測試都送同一個任務
WORKER_EVENT = {
    "_async_worker": True,
    "_worker_type": "photos",
    "job_id": JOB_ID,
    "blog_url": BLOG_URL,
}
# 和 WORKER_EVENT 相同，只有 blog_url 換成不是 Naver 部落格的網址
NOT_NAVER_WORKER_EVENT = {**WORKER_EVENT, "blog_url": NOT_NAVER_BLOG_URL}


def results_key(job_id: str) -> str:
    """回傳任務文件在 S3 的位置"""
    return f"jobs/{job_id}/{job_id}_results.json"


def logs_key(job_id: str) -> str:
    """回傳背景 worker 執行 log 在 S3 的位置"""
    return f"jobs/{job_id}/{job_id}_logs.json"


def timeout_result(elapsed_time: int) -> dict:
    """組出逾時被標成失敗的任務所保存的逾時結果

    Args:
        elapsed_time: 現在時間減去任務的 created_at（秒）
    """
    return {
        "total_images": 0,
        "successful_downloads": 0,
        "failure_downloads": 0,
        "image_urls": [],
        "errors": [TIMEOUT_ERROR],
        "elapsed_time": elapsed_time,
    }


def build_regular_job(
    *,
    status: str = "processing",
    created_at: int = CREATED_AT,
    expires_at: int = EXPIRES_AT,
    result: dict | None = None,
) -> dict:
    """組出事先放進 S3 的一般任務文件（沒有 parser 欄位）

    Args:
        status: 任務狀態，預設是處理中
        created_at: 建立時間（UTC 秒）
        expires_at: 期限（UTC 秒）
        result: 任務結果，預設是還沒有結果
    """
    return {
        "job_id": JOB_ID,
        "status": status,
        "blog_url": BLOG_URL,
        "result": result,
        "created_at": created_at,
        "expires_at": expires_at,
    }


def timed_out_job(job: dict, now: int) -> dict:
    """依處理中的任務組出被標成失敗之後應該保存的文件：帶逾時結果、updated_at 是現在時間，其他欄位保留

    Args:
        job: 標成失敗之前保存的任務文件
        now: 標成失敗時的現在時間（UTC 秒）
    """
    return {**job, "status": "failed", "updated_at": now, "result": timeout_result(now - job["created_at"])}


@dataclass(frozen=True)
class SkippedJobCase:
    """範例表「jobs the worker skips」的一列：事先保存的任務、worker 開始時的現在時間，以及略過紀錄的 reason"""

    # 子測試名稱
    name: str
    # 事先保存在 S3 的任務文件
    job: dict
    # worker 開始時固定的現在時間（UTC 秒）
    now: int
    # 略過紀錄應該帶的 reason
    reason: str


# 範例表「jobs the worker skips」的全部四列；每一列的呼叫都剩 120 秒
SKIPPED_JOB_CASES = (
    # 已完成、帶 1 個圖片網址：任何時間送來都不擷取（現在 1100 時完成期限還沒到，所以是因為狀態而略過）
    SkippedJobCase(
        name="completed_with_one_image_url",
        job=build_regular_job(status="completed", result=COMPLETED_RESULT),
        now=1_100,
        reason=SKIPPED_REASON_JOB_NOT_PROCESSING,
    ),
    # 已失敗、帶逾時結果（背景計時在 1100 把它標成失敗）：任何時間送來都不擷取（現在 1150 時完成期限還沒到）
    SkippedJobCase(
        name="failed_with_timeout_result",
        job={**build_regular_job(status="failed", result=timeout_result(100)), "updated_at": 1_100},
        now=1_150,
        reason=SKIPPED_REASON_JOB_NOT_PROCESSING,
    ),
    # 處理中、期限 1300、現在 1281：完成期限 = min(1281 + 120, 1300) - 20 = 1280，已經過了，所以不擷取
    SkippedJobCase(
        name="processing_finishing_deadline_passed",
        job=build_regular_job(),
        now=1_281,
        reason=SKIPPED_REASON_FINISHING_DEADLINE_PASSED,
    ),
    # 處理中、期限 1300、現在 1400：任務期限已經過了，完成期限 = min(1400 + 120, 1300) - 20 = 1280 更早，所以不擷取
    SkippedJobCase(
        name="processing_job_deadline_passed",
        job=build_regular_job(),
        now=1_400,
        reason=SKIPPED_REASON_FINISHING_DEADLINE_PASSED,
    ),
)


class FakeTimer:
    """取代 threading.Timer 的計時器替身：只記下實作怎麼建立它，不會真的計時，由測試決定什麼時候觸發"""

    def __init__(
        self,
        interval: float,
        function: Callable[..., Any],
        args: Any,
        kwargs: Any,
        on_start: Callable[[], None],
    ):
        """記下實作建立計時器時帶的參數

        Args:
            interval: 實作要求的等待秒數
            function: 時間到時要呼叫的函式
            args: 呼叫函式時帶的位置參數；None 代表沒有
            kwargs: 呼叫函式時帶的關鍵字參數；None 代表沒有
            on_start: start() 被呼叫時要執行的函式，用來通知測試「計時器已啟動」
        """
        # 實作要求的等待秒數（完成期限減去建立計時器當下的時間）
        self.interval = interval
        # 時間到時要呼叫的函式（逾時處理）
        self.function = function
        # 呼叫函式時帶的位置參數
        self.args = tuple(args) if args is not None else ()
        # 呼叫函式時帶的關鍵字參數
        self.kwargs = dict(kwargs) if kwargs is not None else {}
        # 真的計時器是執行緒，實作可能把它設成 daemon；替身只負責接受這個設定
        self.daemon = False
        # cancel() 被呼叫的次數
        self.cancel_calls = 0
        # start() 被呼叫時要執行的函式
        self._on_start = on_start

    def start(self):
        """只通知測試計時器已啟動，不會真的開始計時"""
        self._on_start()

    def cancel(self):
        """記下 cancel() 被呼叫了一次"""
        self.cancel_calls += 1

    def fire(self):
        """模擬時間到：用建立計時器時帶的參數呼叫逾時處理函式"""
        self.function(*self.args, **self.kwargs)


class TimerRecorder:
    """換在 threading.Timer 這個模組屬性上的工廠：實作建立計時器時，拿到的是記下參數的計時器替身"""

    def __init__(self):
        # 建立過的計時器替身，依建立順序排列
        self.timers: list[FakeTimer] = []
        # 任何一個計時器替身 start() 之後就會 set，讓測試知道計時器已啟動
        self.timer_started = threading.Event()

    def __call__(self, interval: float, function: Callable[..., Any], args: Any = None, kwargs: Any = None):
        """模擬 threading.Timer(interval, function, args, kwargs)：建立計時器替身並記下"""
        timer = FakeTimer(interval, function, args, kwargs, self.timer_started.set)
        self.timers.append(timer)
        return timer


def install_fake_timer(test_case: unittest.TestCase) -> TimerRecorder:
    """在這個測試內把 threading.Timer 換成計時器替身，測試結束後還原

    Args:
        test_case: 目前的測試，用來登記還原

    Returns:
        記錄計時器替身的工廠
    """
    recorder = TimerRecorder()
    patcher = mock.patch.object(threading, "Timer", new=recorder)
    patcher.start()
    test_case.addCleanup(patcher.stop)
    return recorder


class StuckWorkerRun:
    """把擷取 worker 放到背景執行緒執行，並讓擷取卡住，直到測試放行"""

    def __init__(self, test_case: unittest.TestCase, backend: Backend, remaining_time_ms: int):
        """換上卡住的擷取函式，並準備好背景執行緒（還沒有啟動）

        擷取函式的替換疊在 install_backend_fakes 的替換之上，測試結束時先還原這一層，順序才正確。

        Args:
            test_case: 目前的測試，用來登記清理與做斷言
            backend: 已經接好替身的後端；卡住的擷取被放行後，向它的擷取替身取得事先安排的結果
            remaining_time_ms: 這次 Lambda 呼叫剩餘的毫秒數
        """
        # 目前的測試，用來登記清理與做斷言
        self._test_case = test_case
        # 已經接好替身的後端
        self._backend = backend
        # 這次 Lambda 呼叫剩餘的毫秒數
        self._remaining_time_ms = remaining_time_ms
        # 擷取替身被呼叫時就 set，代表 worker 已經走到開始擷取這一步
        self.extraction_started = threading.Event()
        # 測試 set 它，卡住的擷取才會繼續往下走
        self.release = threading.Event()
        # worker 在背景執行緒裡拋出的例外；沒有例外時是空的
        self.worker_errors: list[Exception] = []
        # 啟動背景執行緒之前已經存在的執行緒，用來找出實作自己另外開的執行緒（例如真的計時器）
        self._threads_before: set[threading.Thread] = set()
        # 執行 worker 的背景執行緒
        self._thread = threading.Thread(target=self._run_worker, name="extraction-worker-under-test")
        patcher = mock.patch.object(
            importlib.import_module("extraction.naver"),
            "download_images_from_naver_blog",
            new=self._stuck_extraction,
        )
        patcher.start()
        test_case.addCleanup(patcher.stop)

    @property
    def worker_thread(self) -> threading.Thread:
        """執行 worker 的背景執行緒，讓測試判斷它是否仍在執行，或分辨某個呼叫是不是它發出的"""
        return self._thread

    def start(self):
        """啟動背景執行緒；先登記清理，測試不論成功或失敗，結束前都會放行擷取並等執行緒結束"""
        self._test_case.addCleanup(self.finish)
        self._threads_before = set(threading.enumerate())
        self._thread.start()

    def finish(self):
        """放行卡住的擷取，等背景執行緒（與實作另外開的執行緒）結束；等不到就讓測試失敗，可以重複呼叫"""
        self.release.set()
        self._thread.join(WAIT_SECONDS)
        self._test_case.assertFalse(self._thread.is_alive(), "worker 的背景執行緒沒有在時限內結束")
        extra_threads = [
            thread
            for thread in threading.enumerate()
            if thread not in self._threads_before and thread not in (self._thread, threading.current_thread())
        ]
        for thread in extra_threads:
            thread.join(WAIT_SECONDS)
            self._test_case.assertFalse(thread.is_alive(), "實作另外開的執行緒沒有在時限內結束")
        self._test_case.assertEqual(self.worker_errors, [], "worker 在背景執行緒裡拋出了例外")

    def _run_worker(self):
        """背景執行緒的內容：以指定的剩餘時間呼叫 Lambda 入口，拋出的例外記下來，交給 finish 檢查"""
        context = lambda_context(remaining_time_ms=self._remaining_time_ms)
        try:
            self._backend.handle_event(WORKER_EVENT, context=context)
        except Exception as error:
            self.worker_errors.append(error)

    def _stuck_extraction(self, blog_url: str):
        """取代擷取函式：先通知已開始擷取，卡到測試放行（最多 WAIT_SECONDS 秒），才回傳事先安排的擷取結果"""
        self.extraction_started.set()
        self.release.wait(WAIT_SECONDS)
        return self._backend.extraction(blog_url)


class ReturnsAfterTimeoutWorkerRun(StuckWorkerRun):
    """和 StuckWorkerRun 相同，但擷取替身不等測試放行：等到任務文件變成 failed（逾時處理寫回）就回傳擷取結果

    用來模擬「擷取在逾時處理標成失敗之後立刻回傳」，這時逾時處理通常還在做後面的事（保存 log、停止瀏覽器行程）。
    """

    def __init__(self, test_case: unittest.TestCase, backend: Backend, remaining_time_ms: int):
        """建立背景執行緒與擷取替身；父類別的建構函式會取用本類別的 _stuck_extraction

        Args:
            test_case: 目前的測試，用來登記清理與做斷言
            backend: 已經接好替身的後端
            remaining_time_ms: 這次 Lambda 呼叫剩餘的毫秒數
        """
        # 擷取替身回傳之前才 set：代表「任務已經被標成失敗，而且擷取已經回傳結果」
        self.extraction_returned = threading.Event()
        super().__init__(test_case, backend, remaining_time_ms)

    def _stuck_extraction(self, blog_url: str):
        """取代擷取函式：通知已開始擷取，等到任務文件變成 failed（最多 WAIT_SECONDS 秒）才回傳事先安排的擷取結果"""
        self.extraction_started.set()
        pause = threading.Event()
        for _ in range(round(WAIT_SECONDS / POLL_INTERVAL_SECONDS)):
            if self._backend.s3.read_json(results_key(JOB_ID))["status"] == "failed":
                break
            pause.wait(POLL_INTERVAL_SECONDS)
        result = self._backend.extraction(blog_url)
        self.extraction_returned.set()
        return result


class TimeoutHandlingBlocker:
    """換在 browser_cleanup.stop_leftover_browsers 上的替身：只卡住逾時處理那一次呼叫，worker 自己的清理呼叫直接回傳 0

    worker 在開始與結束的清理都會經由 clean_up_and_report 呼叫 stop_leftover_browsers，逾時處理也會呼叫它。
    三次呼叫分屬兩條執行緒：worker 的背景執行緒（兩次清理）與計時器的執行緒（逾時處理）。
    以「發出呼叫的執行緒是不是 worker 的背景執行緒」分辨，不靠呼叫次數或時序，所以結果穩定。
    """

    def __init__(self, worker_thread: threading.Thread):
        """記下 worker 的背景執行緒，準備兩個 Event

        Args:
            worker_thread: 執行 worker 的背景執行緒；它發出的呼叫不會被卡住
        """
        # 執行 worker 的背景執行緒；從它發出的呼叫直接回傳 0
        self._worker_thread = worker_thread
        # 逾時處理（worker 以外的執行緒）呼叫替身時 set，代表它已經走到停止瀏覽器行程這一步
        self.entered = threading.Event()
        # 測試 set 它，卡住的逾時處理才會繼續往下走；最多等 WAIT_SECONDS 秒，避免測試失敗時永遠卡住
        self.release = threading.Event()

    def __call__(self) -> int:
        """模擬停止瀏覽器行程：worker 的執行緒直接回傳 0；其他執行緒（逾時處理）先通知已進入，再等測試放行"""
        if threading.current_thread() is self._worker_thread:
            return 0
        self.entered.set()
        self.release.wait(WAIT_SECONDS)
        return 0


class ExtractionDeadlineTest(unittest.TestCase):
    """經由 Lambda 入口驗證擷取 worker 的開始前檢查與完成期限"""

    def setUp(self):
        """固定時鐘在任務建立時間；需要別的現在時間時，用 self.clock 調整"""
        self.clock = freeze_time(self, CREATED_AT)

    def prepare_backend(self, job: dict) -> Backend:
        """接上替身、事先放入任務，並安排擷取（被放行之後）回傳 2 個圖片網址"""
        backend = install_backend_fakes(self)
        backend.s3.seed_json(results_key(JOB_ID), job)
        backend.extraction.returns(BLOG_URL, image_urls=IMAGE_URLS)
        return backend

    def start_stuck_worker(self, job: dict) -> tuple[Backend, TimerRecorder, StuckWorkerRun]:
        """以計時器替身啟動一個擷取卡住的 worker，等到計時器與擷取都已啟動才回傳

        Args:
            job: 事先放進 S3 的任務文件

        Returns:
            接好替身的後端、記錄計時器替身的工廠、背景執行的 worker
        """
        backend = self.prepare_backend(job)
        timers = install_fake_timer(self)
        run = StuckWorkerRun(self, backend, INVOCATION_REMAINING_MS)
        run.start()
        # 修改前的程式不會建立計時器，測試在這裡失敗
        self.assertTrue(timers.timer_started.wait(WAIT_SECONDS), "worker 沒有在時限內啟動背景計時器")
        self.assertTrue(run.extraction_started.wait(WAIT_SECONDS), "worker 沒有在時限內開始擷取")
        return backend, timers, run

    def wait_until(self, condition: Callable[[], bool], message: str):
        """每隔 POLL_INTERVAL_SECONDS 秒檢查一次條件，最多等 WAIT_SECONDS 秒；等不到就讓測試失敗"""
        pause = threading.Event()
        for _ in range(round(WAIT_SECONDS / POLL_INTERVAL_SECONDS)):
            if condition():
                return
            pause.wait(POLL_INTERVAL_SECONDS)
        self.assertTrue(condition(), message)

    def assert_log_stored(self, backend: Backend):
        """檢查擷取 log 已經寫進 S3：只有 job_id 與 logs，job_id 正確，而且至少有一筆 log"""
        self.assertIn(logs_key(JOB_ID), backend.s3.objects)
        stored_log = backend.s3.read_json(logs_key(JOB_ID))
        self.assertEqual(set(stored_log), {"job_id", "logs"})
        self.assertEqual(stored_log["job_id"], JOB_ID)
        self.assertGreaterEqual(len(stored_log["logs"]), 1)

    # spectra-scenario: backend-photo-extraction / Skip a job that a retry finds already settled or expired
    # spectra-scenario: backend-photo-extraction / Skip a job that a retry finds already settled or expired / jobs the worker skips
    def test_skip_job_that_retry_finds_settled_or_expired(self):
        """重試送來的 worker 事件遇到已結束或已過完成期限的任務：不擷取、不寫任何 S3 物件，只在標準輸出印一行略過紀錄

        每一列都先放一份前一次執行留下的 log，略過之後那份 log 要原封不動（略過時保存 log 會蓋掉它）。
        """
        for case in SKIPPED_JOB_CASES:
            with self.subTest(case_name=case.name):
                self.clock.set(case.now)
                backend = install_backend_fakes(self)
                # 萬一 worker 開始擷取，替身有結果可以回傳，測試才看得出是「擷取被呼叫」，而不是替身沒安排結果
                backend.extraction.returns(BLOG_URL, image_urls=IMAGE_URLS)
                backend.s3.seed_json(results_key(JOB_ID), case.job)
                # 前一次執行留下的 log；seed_json 不算一次 S3 呼叫，所以不會出現在 written_keys 裡
                backend.s3.seed_json(logs_key(JOB_ID), EARLIER_LOG)
                context = lambda_context(remaining_time_ms=INVOCATION_REMAINING_MS)

                with contextlib.redirect_stdout(io.StringIO()) as output:
                    backend.handle_event(WORKER_EVENT, context=context)

                self.assertEqual(backend.extraction.calls, [])
                # 這次 worker 沒有寫入任何物件：任務文件與前一次執行留下的 log 都不動
                self.assertEqual(backend.s3.written_keys(), [])
                self.assertEqual(backend.s3.read_json(results_key(JOB_ID)), case.job)
                self.assertEqual(backend.s3.read_json(logs_key(JOB_ID)), EARLIER_LOG)
                self.assertEqual(backend.s3.keys(), sorted([results_key(JOB_ID), logs_key(JOB_ID)]))
                # 標準輸出剛好一行 extraction_skipped，內容只有事件名稱、任務 ID 與原因
                skipped_entries = [json.loads(line) for line in event_json_lines(output.getvalue(), SKIPPED_EVENT)]
                self.assertEqual(
                    skipped_entries,
                    [{"event": SKIPPED_EVENT, "job_id": JOB_ID, "reason": case.reason}],
                )

    def run_worker(self, backend: Backend, event: dict) -> str:
        """以一般的呼叫剩餘時間把事件交給 Lambda 入口，回傳這次執行印到標準輸出的文字

        Args:
            backend: 已經接好替身的後端
            event: 要交給入口的擷取 worker 事件
        """
        context = lambda_context(remaining_time_ms=INVOCATION_REMAINING_MS)
        with contextlib.redirect_stdout(io.StringIO()) as output:
            backend.handle_event(event, context=context)
        return output.getvalue()

    def assert_rejected_for_blog_url(self, backend: Backend, job: dict, timers: TimerRecorder, output: str):
        """檢查 worker 因為事件的 blog_url 不合格而拒絕了任務，而且沒有走到清理與啟動瀏覽器那一步

        Args:
            backend: 已經接好替身的後端
            job: 事先放進 S3 的任務文件（處理中）
            timers: 記錄計時器替身的工廠，用來確認沒有建立背景計時器
            output: worker 這次執行印到標準輸出的文字
        """
        # 沒有擷取、沒有背景計時器，也沒有清理的資源紀錄：沒有走到啟動瀏覽器那一步
        self.assertEqual(backend.extraction.calls, [])
        self.assertEqual(timers.timers, [])
        self.assertEqual(event_json_lines(output, RESOURCES_EVENT), [])
        # 任務標成失敗，結果只有固定訊息，其他欄位保留
        failed_result = {"error": BLOG_URL_REJECTED_ERROR}
        failed_job = {**job, "status": "failed", "updated_at": CREATED_AT, "result": failed_result}
        self.assertEqual(backend.s3.read_json(results_key(JOB_ID)), failed_job)
        # 先寫擷取 log、最後才寫任務文件（任務一旦是 failed，重試就會被略過，log 必須先保存好），這兩個物件各寫一次
        self.assertEqual(backend.s3.written_keys(), [logs_key(JOB_ID), results_key(JOB_ID)])
        self.assert_log_stored(backend)
        # 標準輸出剛好一行 extraction_rejected，內容只有事件名稱、任務 ID 與原因，沒有 extraction_skipped
        rejected_lines = event_json_lines(output, REJECTED_EVENT)
        self.assertEqual(len(rejected_lines), 1)
        self.assertEqual(
            json.loads(rejected_lines[0]),
            {"event": REJECTED_EVENT, "job_id": JOB_ID, "reason": REJECTED_REASON_BLOG_URL_NOT_ALLOWED},
        )
        self.assertEqual(event_json_lines(output, SKIPPED_EVENT), [])
        # 保存的 log 也收進同一筆 extraction_rejected 紀錄，剛好一筆
        stored_events = [entry.get("event") for entry in backend.s3.read_json(logs_key(JOB_ID))["logs"]]
        self.assertEqual(stored_events.count(REJECTED_EVENT), 1)

    def assert_skipped_without_writing(self, backend: Backend, output: str, reason: str):
        """檢查 worker 略過了任務：不擷取、不寫任何 S3 物件，標準輸出剛好一行 extraction_skipped，沒有 rejected

        Args:
            backend: 已經接好替身的後端
            output: worker 這次執行印到標準輸出的文字
            reason: extraction_skipped 紀錄應該帶的 reason
        """
        self.assertEqual(backend.extraction.calls, [])
        self.assertEqual(backend.s3.written_keys(), [])
        skipped_entries = [json.loads(line) for line in event_json_lines(output, SKIPPED_EVENT)]
        self.assertEqual(skipped_entries, [{"event": SKIPPED_EVENT, "job_id": JOB_ID, "reason": reason}])
        self.assertEqual(event_json_lines(output, REJECTED_EVENT), [])

    # spectra-scenario: backend-photo-extraction / Refuse a worker event whose blog URL is not a single Naver blog article
    # spectra-scenario: backend-photo-extraction / Refuse a worker event whose blog URL is not a single Naver blog article / blog URLs the worker refuses
    def test_refuse_worker_event_whose_blog_url_is_not_a_single_naver_blog_article(self):
        """處理中、沒過期的任務，事件的 blog_url 是 https://example.com/ 或部落格首頁：不擷取，任務標成失敗並保存 log

        標準輸出剛好印一行 extraction_rejected，而且沒有清理、沒有背景計時器。
        """
        for blog_url in (NOT_NAVER_BLOG_URL, BLOG_HOME_PAGE_URL):
            with self.subTest(blog_url=blog_url):
                job = build_regular_job()
                backend = install_backend_fakes(self)
                timers = install_fake_timer(self)
                backend.s3.seed_json(results_key(JOB_ID), job)
                # 萬一 worker 開始擷取，替身有結果可以回傳，測試才看得出是「擷取被呼叫」，而不是替身沒安排結果
                backend.extraction.returns(blog_url, image_urls=IMAGE_URLS)

                output = self.run_worker(backend, {**WORKER_EVENT, "blog_url": blog_url})

                self.assert_rejected_for_blog_url(backend, job, timers, output)
                # 紀錄只放事件名稱、任務 ID 與原因，不帶使用者送來的網址
                self.assertNotIn(blog_url, event_json_lines(output, REJECTED_EVENT)[0])

    def test_refuse_worker_event_whose_blog_url_is_not_a_string(self):
        """事件的 blog_url 不是字串（沒有值或型別不對）：和不是單篇文章的網址一樣被拒絕，不會因為檢查而拋出例外

        這是 spec「Python opens only Naver blog URLs」需求內文的補充（檢查對任何輸入都不拋錯），
        不屬於任何一個 scenario，所以不標 spectra-scenario。
        """
        for value in (None, 123, [BLOG_URL], "   "):
            with self.subTest(blog_url=value):
                job = build_regular_job()
                backend = install_backend_fakes(self)
                timers = install_fake_timer(self)
                backend.s3.seed_json(results_key(JOB_ID), job)

                output = self.run_worker(backend, {**WORKER_EVENT, "blog_url": value})

                self.assert_rejected_for_blog_url(backend, job, timers, output)

    # spectra-scenario: backend-photo-extraction / Skip a settled job before checking its blog URL
    def test_skip_settled_job_before_checking_its_blog_url(self):
        """已完成的任務，事件的 blog_url 是 https://example.com/：照舊只印 extraction_skipped

        任務文件與前一次執行留下的 log 都不動，也沒有 extraction_rejected。
        """
        job = build_regular_job(status="completed", result=COMPLETED_RESULT)
        backend = install_backend_fakes(self)
        backend.s3.seed_json(results_key(JOB_ID), job)
        # 前一次執行留下的 log；seed_json 不算一次 S3 呼叫，所以不會出現在 written_keys 裡
        backend.s3.seed_json(logs_key(JOB_ID), EARLIER_LOG)

        output = self.run_worker(backend, NOT_NAVER_WORKER_EVENT)

        self.assert_skipped_without_writing(backend, output, SKIPPED_REASON_JOB_NOT_PROCESSING)
        self.assertEqual(backend.s3.read_json(results_key(JOB_ID)), job)
        self.assertEqual(backend.s3.read_json(logs_key(JOB_ID)), EARLIER_LOG)

    def test_skip_missing_or_expired_job_before_checking_its_blog_url(self):
        """任務文件不存在，或處理中但已過完成期限，事件的 blog_url 是 https://example.com/：照舊只印 extraction_skipped

        這是 spec「Python opens only Naver blog URLs」需求內文的補充（不存在與已過期的任務不論網址都略過），
        scenario「Skip a settled job before checking its blog URL」只涵蓋已完成的任務，所以這裡不標 spectra-scenario。
        """
        expired_job = build_regular_job()
        cases = (
            # 任務文件不存在：不寫任何物件，也不憑空建立任務
            ("missing_job", None, CREATED_AT, SKIPPED_REASON_JOB_NOT_PROCESSING),
            # 處理中、期限 1300、現在 1281：完成期限 = min(1281 + 120, 1300) - 20 = 1280，已經過了
            ("finishing_deadline_passed", expired_job, 1_281, SKIPPED_REASON_FINISHING_DEADLINE_PASSED),
        )
        for name, job, now, reason in cases:
            with self.subTest(case_name=name):
                self.clock.set(now)
                backend = install_backend_fakes(self)
                if job is not None:
                    backend.s3.seed_json(results_key(JOB_ID), job)
                    backend.s3.seed_json(logs_key(JOB_ID), EARLIER_LOG)

                output = self.run_worker(backend, NOT_NAVER_WORKER_EVENT)

                self.assert_skipped_without_writing(backend, output, reason)
                if job is None:
                    self.assertEqual(backend.s3.keys(), [])
                else:
                    self.assertEqual(backend.s3.read_json(results_key(JOB_ID)), job)
                    self.assertEqual(backend.s3.read_json(logs_key(JOB_ID)), EARLIER_LOG)

    # spectra-scenario: backend-photo-extraction / Open the desktop article page for any accepted spelling
    # spectra-scenario: backend-photo-extraction / Open the desktop article page for any accepted spelling / URLs the browser opens
    def test_open_the_desktop_article_page_for_any_accepted_spelling(self):
        """事件的 blog_url 是任何一種合格的寫法：交給擷取、讓瀏覽器第一個開啟的，是桌面版的正規網址

        用擷取替身記錄 worker 交給擷取的網址（不啟動瀏覽器）；替身只安排正規網址的結果，
        worker 若交來別的網址，替身會記成沒有安排結果而讓測試失敗。
        """
        for case_name, blog_url in ACCEPTED_WORKER_BLOG_URLS:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                install_fake_timer(self)
                backend.s3.seed_json(results_key(JOB_ID), build_regular_job())
                backend.extraction.returns(BLOG_URL, image_urls=IMAGE_URLS)

                output = self.run_worker(backend, {**WORKER_EVENT, "blog_url": blog_url})

                self.assertEqual(backend.extraction.calls, [BLOG_URL])
                self.assertEqual(backend.s3.read_json(results_key(JOB_ID))["status"], "completed")
                self.assertEqual(event_json_lines(output, REJECTED_EVENT), [])
                self.assertEqual(event_json_lines(output, SKIPPED_EVENT), [])

    def test_extract_with_blog_url_trimmed_of_surrounding_whitespace(self):
        """事件的 blog_url 前後有空白、換行：檢查合格，交給擷取的是不帶空白的正規網址，任務照常完成

        這是 spec「Python opens only Naver blog URLs」需求內文的補充（前後空白不會留到開啟的網址），
        不屬於任何一個 scenario，所以不標 spectra-scenario。
        """
        backend = install_backend_fakes(self)
        install_fake_timer(self)
        backend.s3.seed_json(results_key(JOB_ID), build_regular_job())
        # 只安排正規網址（不帶空白）的結果：擷取若收到帶空白的原文，替身會記成沒有安排結果而讓測試失敗
        backend.extraction.returns(BLOG_URL, image_urls=IMAGE_URLS)

        output = self.run_worker(backend, {**WORKER_EVENT, "blog_url": PADDED_BLOG_URL})

        self.assertEqual(backend.extraction.calls, [BLOG_URL])
        stored_job = backend.s3.read_json(results_key(JOB_ID))
        self.assertEqual(stored_job["status"], "completed")
        self.assertEqual(stored_job["result"]["image_urls"], IMAGE_URLS)
        self.assertEqual(event_json_lines(output, REJECTED_EVENT), [])
        self.assertEqual(event_json_lines(output, SKIPPED_EVENT), [])
        # 網址通過檢查之後只記一行「檢查通過」，不記網址；事件裡帶空白的原文也不會出現在任何一行
        log_messages = [entry.get("message", "") for entry in backend.s3.read_json(logs_key(JOB_ID))["logs"]]
        self.assertIn("網址檢查通過，開始擷取", log_messages)
        self.assertEqual([message for message in log_messages if PADDED_BLOG_URL in message], [])

    def test_rejected_blog_url_is_not_saved_to_the_stored_log(self):
        """不合格的網址帶換行與特殊標記：保存到 S3 的擷取 log 全文不含原始網址，只有 extraction_rejected 與固定的說明

        經由 Lambda 入口執行。入口自己的 DEBUG_MODE 輸出（Event: ...）不在這個測試範圍，下一個測試直接呼叫 worker。
        這是 spec「Python opens only Naver blog URLs」需求內文的補充（紀錄不帶使用者送來的網址），
        不屬於任何一個 scenario，所以不標 spectra-scenario。
        """
        job = build_regular_job()
        backend = install_backend_fakes(self)
        timers = install_fake_timer(self)
        backend.s3.seed_json(results_key(JOB_ID), job)

        output = self.run_worker(backend, {**WORKER_EVENT, "blog_url": INJECTED_BLOG_URL})

        self.assert_rejected_for_blog_url(backend, job, timers, output)
        # 取保存的 log 原始文字（JSON 內容）比對：標記、偽造的那行與網址主機都不能出現
        stored_log_text = backend.s3.read_bytes(logs_key(JOB_ID)).decode("utf-8")
        self.assertNotIn(LEAK_MARKER, stored_log_text)
        self.assertNotIn("forged line", stored_log_text)
        self.assertNotIn("example.com", stored_log_text)

    def test_rejected_blog_url_is_not_printed_when_debug_mode_is_on(self):
        """開著 DEBUG_MODE，不合格的網址帶換行與特殊標記：worker 印到標準輸出的內容不含原始網址

        直接呼叫擷取 worker，不經 Lambda 入口：入口開著 DEBUG_MODE 時會把整個事件印成 `[DEBUG] Event: ...`
        （app.py，不在這次範圍，所有事件都一樣），經由入口會讓這裡的斷言被入口的輸出蓋掉。
        這是 spec「Python opens only Naver blog URLs」需求內文的補充（紀錄不帶使用者送來的網址），
        不屬於任何一個 scenario，所以不標 spectra-scenario。
        """
        naver_module = importlib.import_module("extraction.naver")
        backend = install_backend_fakes(self)
        install_fake_timer(self)
        backend.s3.seed_json(results_key(JOB_ID), build_regular_job())
        context = lambda_context(remaining_time_ms=INVOCATION_REMAINING_MS)

        with mock.patch.dict(os.environ, {"DEBUG_MODE": "1"}):
            with contextlib.redirect_stdout(io.StringIO()) as output:
                naver_module.handle_extraction_worker({**WORKER_EVENT, "blog_url": INJECTED_BLOG_URL}, context)

        printed = output.getvalue()
        # DEBUG_MODE 真的有開：標準輸出有 [DEBUG] 開頭的行，下面「不含標記」的斷言才不會因為什麼都沒印而空過
        self.assertIn("[DEBUG] Worker 開始處理任務: " + JOB_ID, printed)
        self.assertNotIn(LEAK_MARKER, printed)
        self.assertNotIn("forged line", printed)
        self.assertEqual(backend.extraction.calls, [])
        self.assertEqual(len(event_json_lines(printed, REJECTED_EVENT)), 1)

    def test_retry_after_s3_error_while_rejecting_completes_the_rejection(self):
        """拒絕任務時 S3 暫時出錯：例外往外拋、任務仍在處理中，重送同一個事件之後任務是 failed、擷取 log 也存在

        拒絕的順序是先保存 log、最後才標失敗（任務一旦是 failed，重試在開始前檢查就被略過，拒絕紀錄補不回來）。
        兩個位置各出錯一次：保存 log 失敗（任務還沒標失敗），以及標失敗失敗（log 已經保存）。
        這是 spec「Python opens only Naver blog URLs」需求內文的補充（拒絕時要保存 log），不標 spectra-scenario。
        """
        cases = (
            # 第一次保存擷取 log 就失敗：任務沒動、也沒有 log
            ("log_save_fails", logs_key(JOB_ID), False),
            # 保存 log 成功，標成失敗時失敗：任務沒動，但 log 已經存在
            ("mark_failed_fails", results_key(JOB_ID), True),
        )
        for name, failing_key, log_saved_by_first_run in cases:
            with self.subTest(case_name=name):
                job = build_regular_job()
                backend = install_backend_fakes(self)
                timers = install_fake_timer(self)
                backend.s3.seed_json(results_key(JOB_ID), job)
                # 這個位置的第一次寫入失敗，之後恢復正常
                backend.s3.fail("put_object", failing_key, "InternalError", 500, times=1)
                context = lambda_context(remaining_time_ms=INVOCATION_REMAINING_MS)

                # 第一次：例外往外拋（Lambda 才會重試），任務仍在處理中、內容沒變
                with contextlib.redirect_stdout(io.StringIO()):
                    with self.assertRaises(ClientError):
                        backend.handle_event(NOT_NAVER_WORKER_EVENT, context=context)
                self.assertEqual(backend.s3.read_json(results_key(JOB_ID)), job)
                self.assertEqual(logs_key(JOB_ID) in backend.s3.objects, log_saved_by_first_run)
                self.assertEqual(backend.extraction.calls, [])

                # 重送同一個事件：任務仍在處理中，所以會再拒絕一次，這次沒有錯誤
                output = self.run_worker(backend, NOT_NAVER_WORKER_EVENT)

                failed_result = {"error": BLOG_URL_REJECTED_ERROR}
                failed_job = {**job, "status": "failed", "updated_at": CREATED_AT, "result": failed_result}
                self.assertEqual(backend.s3.read_json(results_key(JOB_ID)), failed_job)
                self.assert_log_stored(backend)
                # 重試印了一行 extraction_rejected，保存的 log 只有這次的一筆（覆寫、不累積）
                self.assertEqual(len(event_json_lines(output, REJECTED_EVENT)), 1)
                stored_events = [entry.get("event") for entry in backend.s3.read_json(logs_key(JOB_ID))["logs"]]
                self.assertEqual(stored_events.count(REJECTED_EVENT), 1)
                self.assertEqual(backend.extraction.calls, [])
                self.assertEqual(timers.timers, [])

    # spectra-scenario: backend-photo-extraction / Mark the job failed before Lambda stops the extraction
    def test_mark_job_failed_before_lambda_stops_extraction(self):
        """任務期限在 300 秒後、呼叫剩 120 秒：100 秒後計時器把任務標成失敗，之後擷取回傳的結果不改任務"""
        job = build_regular_job()
        backend, timers, run = self.start_stuck_worker(job)

        # 完成期限 = min(1000 + 120, 1300) - 20 = 1100，計時器要等 100 秒
        self.assertEqual(len(timers.timers), 1)
        timer = timers.timers[0]
        self.assertAlmostEqual(timer.interval, 100)

        # 模擬 100 秒後，計時器時間到，擷取仍然卡住
        self.clock.set(CREATED_AT + 100)
        timer.fire()

        failed_job = timed_out_job(job, CREATED_AT + 100)
        self.assertEqual(backend.s3.read_json(results_key(JOB_ID)), failed_job)
        self.assert_log_stored(backend)

        # 放行擷取：它回傳 2 個圖片網址，任務仍然是剛才的失敗文件
        run.finish()

        self.assertEqual(backend.extraction.calls, [BLOG_URL])
        self.assertEqual(backend.s3.read_json(results_key(JOB_ID)), failed_job)
        self.assertEqual(len(backend.s3.calls_to("put_object", results_key(JOB_ID))), 1)
        self.assert_log_stored(backend)
        self.assertGreaterEqual(timer.cancel_calls, 1)

    # spectra-scenario: backend-photo-extraction / Finish before the job deadline when it comes first
    def test_finish_before_job_deadline_when_it_comes_first(self):
        """任務期限在 60 秒後、呼叫剩 120 秒：40 秒後計時器就把任務標成失敗，之後擷取回傳的結果不改任務"""
        job = build_regular_job(expires_at=SOON_EXPIRES_AT)
        backend, timers, run = self.start_stuck_worker(job)

        # 完成期限 = min(1000 + 120, 1060) - 20 = 1040，計時器只等 40 秒
        self.assertEqual(len(timers.timers), 1)
        timer = timers.timers[0]
        self.assertAlmostEqual(timer.interval, 40)

        # 模擬 40 秒後，計時器時間到，擷取仍然卡住
        self.clock.set(CREATED_AT + 40)
        timer.fire()

        failed_job = timed_out_job(job, CREATED_AT + 40)
        self.assertEqual(backend.s3.read_json(results_key(JOB_ID)), failed_job)

        # 放行擷取並等 worker 結束：任務仍然是失敗文件
        run.finish()

        self.assertEqual(backend.s3.read_json(results_key(JOB_ID)), failed_job)
        self.assertGreaterEqual(timer.cancel_calls, 1)

    # spectra-scenario: backend-photo-extraction / Mark the job failed before Lambda stops the extraction
    def test_real_timer_marks_job_failed_before_lambda_stops_extraction(self):
        """不攔截 threading.Timer：呼叫只剩 20.2 秒，約 0.2 秒後真的計時器把任務標成失敗，之後回傳的結果不改任務"""
        # 完成期限 = min(1000 + 20.2, 1300) - 20 = 1000.2，也就是約 0.2 秒後；固定時鐘不動，所以 updated_at 是 1000
        job = build_regular_job(created_at=REAL_TIMER_CREATED_AT)
        backend = self.prepare_backend(job)
        run = StuckWorkerRun(self, backend, SHORT_REMAINING_MS)
        run.start()
        self.assertTrue(run.extraction_started.wait(WAIT_SECONDS), "worker 沒有在時限內開始擷取")

        def timed_out_and_logged() -> bool:
            """任務已經是 failed，而且擷取 log 也已經寫進 S3（兩件事的先後不限）"""
            return (
                backend.s3.read_json(results_key(JOB_ID))["status"] == "failed"
                and logs_key(JOB_ID) in backend.s3.objects
            )

        self.wait_until(timed_out_and_logged, "真的計時器沒有在時限內把任務標成失敗並保存 log")

        failed_job = timed_out_job(job, CREATED_AT)
        self.assertEqual(backend.s3.read_json(results_key(JOB_ID)), failed_job)
        self.assert_log_stored(backend)

        # 放行擷取：它回傳 2 個圖片網址，任務仍然是剛才的失敗文件
        run.finish()

        self.assertEqual(backend.extraction.calls, [BLOG_URL])
        self.assertEqual(backend.s3.read_json(results_key(JOB_ID)), failed_job)
        self.assertEqual(len(backend.s3.calls_to("put_object", results_key(JOB_ID))), 1)
        self.assert_log_stored(backend)

    # spectra-scenario: backend-photo-extraction / Wait for the timeout handling before returning
    def test_wait_for_timeout_handling_before_returning(self):
        """擷取在逾時處理標成失敗之後立刻回傳，但逾時處理還在停止瀏覽器行程：worker 要等它做完才返回

        呼叫只剩 20.2 秒，約 0.2 秒後真的計時器觸發逾時處理。逾時處理停止瀏覽器行程那一步換成會卡住的替身，
        替身只卡住逾時處理那條執行緒的呼叫（worker 自己的清理呼叫不卡）。
        worker 若不等逾時處理就返回，剩下的工作會在同一個執行環境的下一次呼叫繼續，可能停掉下一個任務的瀏覽器。
        """
        job = build_regular_job(created_at=REAL_TIMER_CREATED_AT)
        backend = self.prepare_backend(job)
        run = ReturnsAfterTimeoutWorkerRun(self, backend, SHORT_REMAINING_MS)
        blocker = TimeoutHandlingBlocker(run.worker_thread)
        patcher = mock.patch.object(browser_cleanup, "stop_leftover_browsers", new=blocker)
        patcher.start()
        self.addCleanup(patcher.stop)
        run.start()
        # 清理登記在 run.start() 之後，所以測試結束時（含失敗）會先放行逾時處理，再由 run 的清理等 worker 結束
        self.addCleanup(blocker.release.set)

        self.assertTrue(blocker.entered.wait(WAIT_SECONDS), "逾時處理沒有在時限內走到停止瀏覽器行程那一步")
        self.assertTrue(run.extraction_returned.wait(WAIT_SECONDS), "擷取沒有在任務失敗之後回傳結果")
        self.assertEqual(backend.s3.read_json(results_key(JOB_ID))["status"], "failed")

        # 擷取已經回傳，但逾時處理還卡在停止瀏覽器行程：worker 不能返回
        run.worker_thread.join(STILL_RUNNING_CHECK_SECONDS)
        self.assertTrue(run.worker_thread.is_alive(), "逾時處理還在執行時，worker 就已經返回了")

        # 放行逾時處理：它做完之後 worker 才返回
        blocker.release.set()
        run.finish()

        failed_job = timed_out_job(job, CREATED_AT)
        self.assertEqual(backend.s3.read_json(results_key(JOB_ID)), failed_job)
        self.assertEqual(backend.extraction.calls, [BLOG_URL])
        self.assertEqual(len(backend.s3.calls_to("put_object", results_key(JOB_ID))), 1)
        # 最後保存的 log 含有逾時處理的紀錄：標成失敗那一行，以及它停止瀏覽器行程之後才記下的那一行
        self.assert_log_stored(backend)
        messages = [entry.get("message", "") for entry in backend.s3.read_json(logs_key(JOB_ID))["logs"]]
        has_timeout_entry = any("擷取超過完成期限" in message for message in messages)
        self.assertTrue(has_timeout_entry, f"log 沒有逾時處理的紀錄：{messages}")
        has_entry_after_stop = any("逾時，已停止" in message for message in messages)
        self.assertTrue(has_entry_after_stop, f"log 沒有停止行程之後的紀錄：{messages}")


if __name__ == "__main__":
    unittest.main()
