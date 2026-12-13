"""擷取 worker 的開始前檢查與完成期限流程測試：只經由 Lambda 入口驗證 spec backend-photo-extraction。

涵蓋三件事：
- 開始前檢查：重試送來的 worker 事件遇到已結束、或已過完成期限的任務時，不擷取、不改任務文件，只保存 worker 的 log
- 背景計時：擷取卡住時，到了完成期限（呼叫結束時間與任務期限較早的那個，再提早 20 秒），
  計時器把任務標成失敗並保存 log，之後擷取才回傳的結果不會改動任務
- 計時的長度：以替身攔截 threading.Timer 收到的秒數，不真的等待；另外用剩餘 20.2 秒的 context 跑一次真的計時

擷取卡住的做法，是把擷取函式換成等在 threading.Event 上的替身；worker 放在背景執行緒執行，
測試結束前（失敗時也一樣）一定放行擷取並等執行緒結束。時間一律用固定時鐘；
S3、Lambda 與擷取都是記憶體替身，不會連到真正的 AWS，也不會啟動瀏覽器。
"""

import importlib
import threading
import unittest
from collections.abc import Callable
from dataclasses import dataclass
from typing import Any
from unittest import mock

from flow_fakes import freeze_time, lambda_context
from flow_wiring import Backend, install_backend_fakes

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
    """範例表「jobs the worker skips」的一列：事先保存的任務，以及 worker 開始時的現在時間"""

    # 子測試名稱
    name: str
    # 事先保存在 S3 的任務文件
    job: dict
    # worker 開始時固定的現在時間（UTC 秒）
    now: int


# 範例表「jobs the worker skips」的全部四列；每一列的呼叫都剩 120 秒
SKIPPED_JOB_CASES = (
    # 已完成、帶 1 個圖片網址：任何時間送來都不擷取（現在 1100 時完成期限還沒到，所以是因為狀態而略過）
    SkippedJobCase(
        name="completed_with_one_image_url",
        job=build_regular_job(status="completed", result=COMPLETED_RESULT),
        now=1_100,
    ),
    # 已失敗、帶逾時結果（背景計時在 1100 把它標成失敗）：任何時間送來都不擷取（現在 1150 時完成期限還沒到）
    SkippedJobCase(
        name="failed_with_timeout_result",
        job={**build_regular_job(status="failed", result=timeout_result(100)), "updated_at": 1_100},
        now=1_150,
    ),
    # 處理中、期限 1300、現在 1281：完成期限 = min(1281 + 120, 1300) - 20 = 1280，已經過了，所以不擷取
    SkippedJobCase(
        name="processing_finishing_deadline_passed",
        job=build_regular_job(),
        now=1_281,
    ),
    # 處理中、期限 1300、現在 1400：任務期限已經過了，完成期限 = min(1400 + 120, 1300) - 20 = 1280 更早，所以不擷取
    SkippedJobCase(
        name="processing_job_deadline_passed",
        job=build_regular_job(),
        now=1_400,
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
        """重試送來的 worker 事件遇到已結束或已過完成期限的任務：不擷取、不改任務文件，只保存 worker 的 log"""
        for case in SKIPPED_JOB_CASES:
            with self.subTest(case_name=case.name):
                self.clock.set(case.now)
                backend = install_backend_fakes(self)
                # 萬一 worker 開始擷取，替身有結果可以回傳，測試才看得出是「擷取被呼叫」，而不是替身沒安排結果
                backend.extraction.returns(BLOG_URL, image_urls=IMAGE_URLS)
                backend.s3.seed_json(results_key(JOB_ID), case.job)
                context = lambda_context(remaining_time_ms=INVOCATION_REMAINING_MS)

                backend.handle_event(WORKER_EVENT, context=context)

                self.assertEqual(backend.extraction.calls, [])
                self.assertEqual(backend.s3.calls_to("put_object", results_key(JOB_ID)), [])
                self.assertEqual(backend.s3.read_json(results_key(JOB_ID)), case.job)
                self.assertEqual(backend.s3.written_keys(), [logs_key(JOB_ID)])
                self.assert_log_stored(backend)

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


if __name__ == "__main__":
    unittest.main()
