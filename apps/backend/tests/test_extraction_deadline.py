"""擷取 worker 的完成期限、計時器與請求大小流程測試：只經由 Lambda 入口驗證 spec backend-photo-extraction。

worker 只經任務服務讀寫任務。任務服務在替身 Lambda 裡執行真正的入口：claim 與 save_extraction_log 是同步呼叫，
送出時就會執行；complete 與 fail 是非同步呼叫，只記錄，要呼叫 Backend.run_dispatched_workers() 才會交給任務服務的入口，
任務才會真的被寫入（逾時結果也是由任務服務寫入）。

涵蓋八件事：
- 認領後完成期限已過：不論網址是什麼，都不清理、不啟動瀏覽器、不擷取，印一行 extraction_skipped
  （finishing_deadline_passed），送帶 timed_out 的 fail，再保存 log
- 開始前的清理用完時間：清理做完時已經到完成期限，同樣不啟動瀏覽器，照上一項處理
- 背景計時：擷取卡住時，到了完成期限（呼叫結束時間與認領回來的任務期限較早的那個，再提早 20 秒），計時器依序送帶 timed_out 的
  fail、停止瀏覽器行程、保存 log，之後擷取才回傳的結果不送；送 fail 失敗時，計時器仍繼續停止瀏覽器與保存 log，不往外拋
- 計時的長度：以替身攔截 threading.Timer 收到的秒數，不真的等待；另外用剩餘 20.2 秒的 context 跑真的計時
- 等逾時處理：擷取回傳時逾時處理還在停止瀏覽器行程，worker 要等它做完才返回，最後保存的 log 才含有它的紀錄
- 等不到逾時處理：最多等到完成期限之後 12 秒，之後 worker 照常返回，逾時處理放棄剩下的步驟，不影響同一個執行環境的下一個任務
- 請求大小：complete 或 fail 的請求超過 262144 位元組時不送，改送內容很小的 fail 並印一行 result_too_large；
  剛好 262144 位元組照送
- 網址：被拒絕或前後帶空白的網址，只有正規網址（或固定訊息）會出現在擷取與保存的 log 裡；
  認領、網址檢查與開啟桌面版的情境由 test_extraction_flow.py 涵蓋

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
import uuid
from collections.abc import Callable
from dataclasses import dataclass
from typing import Any
from unittest import mock

from flow_fakes import LAMBDA_REQUEST_ID, EventLog, event_json_lines, freeze_time, lambda_context
from flow_wiring import JOB_SERVICE_FUNCTION_NAME, Backend, install_backend_fakes

import helper
from data_models import CallFailureKind
from jobs import client as job_client
from workers import ServiceCallFailure

# 清理模組與擷取模組要在 flow_wiring 匯入之後才取得：flow_wiring 經由 app 載入擷取模組，擷取模組再載入清理模組，這裡只是取同一個模組
# browser_cleanup 是擷取用的瀏覽器清理模組（extraction.browser_cleanup）
browser_cleanup = importlib.import_module("extraction.browser_cleanup")
# naver_module 是 Naver 文章的擷取模組（extraction.naver），擷取 worker 在這裡
naver_module = importlib.import_module("extraction.naver")

# 測試用的部落格文章網址
BLOG_URL = "https://blog.naver.com/user/1"
# 事先保存在 S3 的一般任務 job_id；認領與寫回結果只接受小寫 UUID
JOB_ID = "00000000-0000-4000-8000-000000000031"
# 同一個執行環境接著處理的下一個任務的 job_id
NEXT_JOB_ID = "00000000-0000-4000-8000-000000000032"
# 任務的建立時間（UTC 秒），也是多數測試固定時鐘的起點
CREATED_AT = 1_000
# 任務文件的 expires_at（UTC 秒）：建立時間再加 300 秒
EXPIRES_AT = 1_300
# 「任務期限比呼叫結束時間早」的測試所用的 expires_at（UTC 秒）：現在時間再加 60 秒
SOON_EXPIRES_AT = 1_060
# 「認領後完成期限已過」的測試所用的現在時間（UTC 秒）：完成期限 = min(1281 + 120, 1300) - 20 = 1280，已經過了 1 秒
DEADLINE_PASSED_NOW = 1_281
# 真的計時的測試所用的任務建立時間（UTC 秒）：比固定的現在時間早 5 秒，逾時結果的 elapsed_time 才不會是 0
REAL_TIMER_CREATED_AT = 995
# 一般的呼叫剩餘時間（毫秒）：120 秒，與照片函式的逾時相同
INVOCATION_REMAINING_MS = 120_000
# 期限與呼叫剩餘時間都用預設值時的完成期限（UTC 秒）：min(1000 + 120, 1300) - 20
FINISHING_DEADLINE = 1_100
# worker 最多等逾時處理到完成期限之後幾秒，逐字照 spec，不從後端程式匯入，後端改了上限測試才會失敗
TIMEOUT_HANDLING_LIMIT_SECONDS = 12
# 計算逾時處理的時間預算時，替 fail 兩次嘗試之間的等待預留的秒數：botocore 重試的退避上限
RETRY_BACKOFF_ALLOWANCE_SECONDS = 1
# 計算逾時處理的時間預算時，替停止瀏覽器行程預留的秒數：只掃描行程表並送出停止訊號，實測最長 0.003 秒，預留得很寬
STOP_BROWSERS_ALLOWANCE_SECONDS = 1
# 真的計時的測試所用的呼叫剩餘時間（毫秒）：20.2 秒，完成期限（先扣 20 秒）約在 0.2 秒後
SHORT_REMAINING_MS = 20_200
# 等待背景執行緒、計時器或任務狀態時最多等幾秒，避免修改前的程式讓測試永遠卡住
WAIT_SECONDS = 5
# 輪詢任務狀態時，每兩次檢查之間等待的秒數
POLL_INTERVAL_SECONDS = 0.01
# 確認 worker 仍然沒有返回時，最多等背景執行緒幾秒：夠短，測試不會拖慢；又夠長，worker 若沒有等逾時處理就一定已經結束
STILL_RUNNING_CHECK_SECONDS = 0.3
# 任務逾時被標成失敗時，任務服務寫進任務結果的錯誤訊息（一般任務）
TIMEOUT_ERROR = "照片擷取逾時，請重新提交文章。"
# worker 略過任務時，在標準輸出印出的那一行紀錄的事件名稱
SKIPPED_EVENT = "extraction_skipped"
# 略過紀錄的 reason：完成期限已經過了
SKIPPED_REASON_FINISHING_DEADLINE_PASSED = "finishing_deadline_passed"
# worker 拒絕任務時，在標準輸出印出的那一行紀錄的事件名稱
REJECTED_EVENT = "extraction_rejected"
# 拒絕紀錄的 reason：任務的 blog_url 不是單篇 Naver 部落格文章的網址
REJECTED_REASON_BLOG_URL_NOT_ALLOWED = "blog_url_not_allowed"
# worker 開始清理（也就是準備啟動瀏覽器）時，在標準輸出印出的資源紀錄的事件名稱；被拒絕或略過的任務不會印 start，
# 走完整個流程的任務會在清理之後再印一次 end
RESOURCES_EVENT = "extraction_resources"
# 請求太大而改送失敗時，在標準輸出印出的那一行紀錄的事件名稱
RESULT_TOO_LARGE_EVENT = "result_too_large"
# 擷取 log 存不進任務服務時，在標準輸出印出的那一行紀錄的事件名稱
LOG_NOT_SAVED_EVENT = "extraction_log_not_saved"
# 每次呼叫任務服務時，jobs.client 在標準輸出印出的紀錄的事件名稱
JOB_SERVICE_CALL_EVENT = "job_service_call"
# 網址不合格時，任務失敗結果裡的固定訊息，逐字照 spec，不從後端程式匯入，後端改了訊息測試才會失敗
BLOG_URL_REJECTED_ERROR = "請貼上單篇 Naver 部落格文章的網址。"
# 不是 Naver 部落格的網址
NOT_NAVER_BLOG_URL = "https://example.com/"
# 合格網址前後各帶空白與換行：整理成正規網址時要去掉前後空白
PADDED_BLOG_URL = f"  {BLOG_URL}\n"
# 放進不合格網址裡的特殊標記：它出現在任何 log 裡，就代表原始網址被記進 log
LEAK_MARKER = "leak-marker-7f3a9c"
# 不合格而且帶換行與特殊標記的網址：換行可以偽造出多行紀錄，標記用來確認原始網址有沒有被記進 log
INJECTED_BLOG_URL = f"https://example.com/\n[DEBUG] forged line {LEAK_MARKER}"
# 卡住的擷取之後才回傳的兩個圖片網址：任務已經被計時器標成失敗，這兩個網址不能出現在任何送給任務服務的請求裡
IMAGE_URLS = [
    "https://postfiles.pstatic.net/blog/1.jpg?type=w3840",
    "https://postfiles.pstatic.net/blog/2.jpg?type=w3840",
]
# 「任務保存的 blog_url 缺少」這一列用的標記：任務文件裡完全沒有 blog_url 欄位
MISSING_BLOG_URL = object()
# 任務保存的 blog_url 不能用的各種情況：（子測試名稱, 保存的值）；缺少、null、不是字串、只有空白，都和不是單篇文章的網址一樣被拒絕
UNUSABLE_BLOG_URL_CASES = (
    ("missing", MISSING_BLOG_URL),
    ("null", None),
    ("number", 123),
    ("list", [BLOG_URL]),
    ("only_whitespace", "   "),
)
# 交給 Lambda 入口的擷取 worker 事件：只帶 job_id，worker 的網址一律取自認領回來的任務
WORKER_EVENT = {"_async_worker": True, "_worker_type": "photos", "job_id": JOB_ID}

# 非同步請求（complete 與 fail）的 JSON 文字長度上限（位元組），逐字照 spec，不從後端程式匯入，後端改了上限測試才會失敗
MAX_REQUEST_BYTES = 262_144
# 取代太大的 complete 請求時，改送的失敗結果裡的說明，逐字照 spec
RESULT_TOO_LARGE_ERROR = "解析出來的照片資料太多，無法保存，請改用照片較少的文章。"
# 取代太大的 fail 請求時，改送的失敗結果裡的說明，逐字照 spec
FAILED_RESULT_TOO_LARGE_ERROR = "照片擷取失敗，請稍後再重新提交。"
# 擷取替身回報的耗時（秒）：寫進結果時四捨五入到小數第二位
RAW_ELAPSED_TIME = 1.234
# 上面的耗時四捨五入後，任務結果裡應該看到的值
STORED_ELAPSED_TIME = 1.23
# 組請求大小用的認領代號：worker 每次執行都產生新的 uuid4，長度固定是 36 個字元，所以算出來的位元組數和真正送出的相同
PLACEHOLDER_CLAIM_TOKEN = str(uuid.uuid4())
# 組請求大小用的圖片網址開頭：postfiles 是核准的圖片主機之一
IMAGE_URL_PREFIX = "https://postfiles.pstatic.net/blog/"
# 組「完成」那兩列的請求時，先放幾個固定寫法的圖片網址，再用最後一個網址補到剛好的位元組數；
# 3000 個網址約 17 萬位元組，遠低於上限，補的長度才不會是負的
LARGE_IMAGE_URL_COUNT = 3_000


def results_key(job_id: str) -> str:
    """回傳任務文件在 S3 的位置"""
    return f"jobs/{job_id}/{job_id}_results.json"


def logs_key(job_id: str) -> str:
    """回傳背景 worker 執行 log 在 S3 的位置"""
    return f"jobs/{job_id}/{job_id}_logs.json"


def timeout_result(elapsed_time: int) -> dict:
    """組出逾時被標成失敗的一般任務，任務服務保存的逾時結果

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
    created_at: int = CREATED_AT,
    expires_at: int = EXPIRES_AT,
    blog_url: object = BLOG_URL,
) -> dict:
    """組出事先放進 S3 的處理中一般任務文件（parser 是 regular）

    Args:
        created_at: 建立時間（UTC 秒）
        expires_at: 期限（UTC 秒）
        blog_url: 任務保存的網址；測試用它放不合格的網址
    """
    return {
        "job_id": JOB_ID,
        "status": "processing",
        "blog_url": blog_url,
        # 解析器種類：一般任務固定是 regular
        "parser": "regular",
        "result": None,
        "created_at": created_at,
        "expires_at": expires_at,
    }


def claimed_job(job: dict, claim_token: str, claimed_at: int) -> dict:
    """依事先保存的處理中任務，組出被 worker 認領之後應該保存的任務文件（request id 是 Lambda context 替身預設的那一個）

    Args:
        job: 認領之前保存的任務文件
        claim_token: worker 認領時使用的認領代號
        claimed_at: 認領時的現在時間（UTC 秒）
    """
    return {
        **job,
        "worker_claimed_at": claimed_at,
        "updated_at": claimed_at,
        "worker_claim_token": claim_token,
        "worker_request_id": LAMBDA_REQUEST_ID,
    }


def timed_out_job(job: dict, claim_token: str, claimed_at: int, now: int) -> dict:
    """依處理中的任務組出任務服務執行 fail（timed_out）之後應該保存的文件：保留認領的欄位，帶逾時結果，updated_at 是現在時間

    Args:
        job: 認領之前保存的任務文件
        claim_token: worker 認領時使用的認領代號
        claimed_at: 認領時的現在時間（UTC 秒）
        now: 任務服務執行 fail 時的現在時間（UTC 秒）
    """
    return {
        **claimed_job(job, claim_token, claimed_at),
        "status": "failed",
        "updated_at": now,
        "result": timeout_result(now - job["created_at"]),
    }


def timed_out_fail_request(claim_token: str) -> dict:
    """worker 回報解析期限已到時送給任務服務的 fail 請求：帶 timed_out，不帶 result，逾時結果由任務服務寫入

    Args:
        claim_token: worker 認領時使用的認領代號
    """
    return {"op": "fail", "job_id": JOB_ID, "claim_token": claim_token, "timed_out": True}


def logged_events(output: str, event: str) -> list[dict]:
    """從標準輸出挑出 event 欄位等於指定值的 JSON 行，解析成 dict，依印出的順序排列（欄位順序也保留）"""
    return [json.loads(line) for line in event_json_lines(output, event)]


def job_service_calls_logged(output: str) -> list[tuple[str, str]]:
    """從標準輸出挑出所有 job_service_call 紀錄，回傳依印出順序排列的（操作, outcome）"""
    return [(entry["op"], entry["outcome"]) for entry in logged_events(output, JOB_SERVICE_CALL_EVENT)]


def job_service_sync_calls(backend: Backend, operation: str | None = None) -> list:
    """列出送給任務服務的同步呼叫（claim、save_extraction_log），依發生順序排列

    Args:
        backend: 接好替身的後端
        operation: 只列出這個操作（請求的 op）；None 代表全部
    """
    calls = [call for call in backend.lambda_client.sync_invocations if call.function_name == JOB_SERVICE_FUNCTION_NAME]
    if operation is None:
        return calls
    return [call for call in calls if call.payload.get("op") == operation]


def job_service_event_calls(backend: Backend, operation: str | None = None) -> list:
    """列出送給任務服務的非同步呼叫（complete、fail），依發生順序排列；被安排成失敗的呼叫也在內，它的 error 有值

    Args:
        backend: 接好替身的後端
        operation: 只列出這個操作（請求的 op）；None 代表全部
    """
    calls = [call for call in backend.lambda_client.invocations if call.function_name == JOB_SERVICE_FUNCTION_NAME]
    if operation is None:
        return calls
    return [call for call in calls if call.payload.get("op") == operation]


def claim_token_of(backend: Backend) -> str:
    """回傳 worker 認領任務時使用的認領代號：第一次送給任務服務的 claim 請求帶的那一個"""
    return job_service_sync_calls(backend, "claim")[0].payload["claim_token"]


def extraction_result_dict(image_urls: list[str], errors: list[str]) -> dict:
    """依擷取替身回報的內容，組出 worker 要寫進任務的結果（欄位與順序同後端的 DownloadResult.to_dict）

    Args:
        image_urls: 擷取替身回報的圖片網址
        errors: 擷取替身回報的錯誤訊息
    """
    return {
        "total_images": len(image_urls),
        "successful_downloads": len(image_urls),
        "failure_downloads": 0,
        "image_urls": image_urls,
        "errors": errors,
        "elapsed_time": STORED_ELAPSED_TIME,
    }


def request_bytes_of(operation: str, result: dict) -> int:
    """算出 worker 送 complete 或 fail 的請求，JSON 文字有幾個位元組（算法與 jobs.client 相同：json.dumps 的預設值，再以 UTF-8 計算）

    Args:
        operation: 請求的 op，complete 或 fail
        result: 請求裡的 result
    """
    request = {"op": operation, "job_id": JOB_ID, "claim_token": PLACEHOLDER_CLAIM_TOKEN, "result": result}
    return len(json.dumps(request).encode("utf-8"))


def outcome_padded_to_request_bytes(completed: bool, request_bytes: int) -> tuple[list[str], list[str]]:
    """組出擷取替身要回報的圖片網址與錯誤訊息，讓 worker 送出的請求剛好是 request_bytes 個位元組

    完成的那兩列放很多個圖片網址，再把最後一個網址補長；失敗的那一列沒有圖片網址，只有一則錯誤訊息，把它補長。
    補的都是 ASCII 字元（一個字元一個位元組、JSON 裡不需要跳脫）。

    Args:
        completed: True 是完成（請求是 complete），False 是失敗（請求是 fail）
        request_bytes: 請求的 JSON 文字要有幾個位元組

    Returns:
        擷取替身要回報的圖片網址與錯誤訊息

    Raises:
        ValueError: 補之前的請求就已經比 request_bytes 長，補不出來
    """
    if completed:
        image_urls = [f"{IMAGE_URL_PREFIX}{index}.jpg?type=w3840" for index in range(LARGE_IMAGE_URL_COUNT)]
        image_urls.append(f"{IMAGE_URL_PREFIX}padding-")
        errors: list[str] = []
        operation = "complete"
    else:
        image_urls = []
        errors = ["padding-"]
        operation = "fail"
    shortfall = request_bytes - request_bytes_of(operation, extraction_result_dict(image_urls, errors))
    if shortfall < 0:
        raise ValueError(f"補之前的請求已經超過 {request_bytes} 位元組")
    if completed:
        image_urls[-1] += "a" * shortfall
    else:
        errors[-1] += "a" * shortfall
    return image_urls, errors


@dataclass(frozen=True)
class RequestSizeCase:
    """範例表「request size」的一列：擷取的結果、請求 JSON 文字的位元組數，以及任務服務應該收到的請求"""

    # 子測試名稱
    name: str
    # 擷取的結果：True 是完成（請求原本是 complete），False 是失敗（請求原本是 fail）
    completed: bool
    # 請求原本的 JSON 文字有幾個位元組
    request_bytes: int
    # 取代請求的失敗結果裡的說明；None 代表請求沒有超過上限，原樣送出
    replacement_message: str | None


# 範例表「request size」的全部三列
REQUEST_SIZE_CASES = (
    RequestSizeCase("completed_exactly_at_the_limit", True, MAX_REQUEST_BYTES, None),
    RequestSizeCase("completed_one_byte_over", True, MAX_REQUEST_BYTES + 1, RESULT_TOO_LARGE_ERROR),
    RequestSizeCase("failed_one_byte_over", False, MAX_REQUEST_BYTES + 1, FAILED_RESULT_TOO_LARGE_ERROR),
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
        """建立還沒建立過任何計時器替身的工廠"""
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
        整個測試期間，標準輸出都換成同一份記憶體文字：背景執行緒與計時器執行緒印的紀錄都收進來，測試用 output 取得。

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
        # 這個測試期間印到標準輸出的內容，測試結束時標準輸出會還原
        self._output = io.StringIO()
        test_case.enterContext(contextlib.redirect_stdout(self._output))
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
        patcher = mock.patch.object(naver_module, "download_images_from_naver_blog", new=self._stuck_extraction)
        patcher.start()
        test_case.addCleanup(patcher.stop)

    @property
    def worker_thread(self) -> threading.Thread:
        """執行 worker 的背景執行緒，讓測試判斷它是否仍在執行，或分辨某個呼叫是不是它發出的"""
        return self._thread

    @property
    def output(self) -> str:
        """到目前為止印到標準輸出的內容（背景執行緒與計時器執行緒印的也在內）"""
        return self._output.getvalue()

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

    def let_worker_return(self):
        """放行卡住的擷取，只等 worker 自己的執行緒結束；不等計時器的執行緒，讓測試檢查「worker 已返回、逾時處理還在執行」"""
        self.release.set()
        self._thread.join(WAIT_SECONDS)
        self._test_case.assertFalse(self._thread.is_alive(), "worker 的背景執行緒沒有在時限內結束")

    def _run_worker(self):
        """背景執行緒的內容：以指定的剩餘時間呼叫 Lambda 入口，拋出的例外記下來，交給 finish 檢查"""
        context = lambda_context(remaining_time_ms=self._remaining_time_ms)
        try:
            self._backend.handle_event(WORKER_EVENT, context=context)
        except Exception as error:
            self.worker_errors.append(error)

    def _stuck_extraction(self, blog_url: str, job_id: str):
        """取代擷取函式：先通知已開始擷取，卡到測試放行（最多 WAIT_SECONDS 秒），才回傳事先安排的擷取結果"""
        self.extraction_started.set()
        self.release.wait(WAIT_SECONDS)
        return self._backend.extraction(blog_url, job_id)


class ReturnsAfterTimeoutWorkerRun(StuckWorkerRun):
    """和 StuckWorkerRun 相同，但擷取替身不等測試放行：等到任務服務收到計時器送的 fail 就回傳擷取結果

    用來模擬「擷取在逾時處理送出 fail 之後立刻回傳」，這時逾時處理通常還在做後面的事（停止瀏覽器行程、保存 log）。
    """

    def __init__(self, test_case: unittest.TestCase, backend: Backend, remaining_time_ms: int):
        """建立背景執行緒與擷取替身；父類別的建構函式會取用本類別的 _stuck_extraction

        Args:
            test_case: 目前的測試，用來登記清理與做斷言
            backend: 已經接好替身的後端
            remaining_time_ms: 這次 Lambda 呼叫剩餘的毫秒數
        """
        # 擷取替身回傳之前才 set：代表「任務服務已經收到 fail，而且擷取已經回傳結果」
        self.extraction_returned = threading.Event()
        super().__init__(test_case, backend, remaining_time_ms)

    def _stuck_extraction(self, blog_url: str, job_id: str):
        """取代擷取函式：通知已開始擷取，等到任務服務收到 fail（最多 WAIT_SECONDS 秒）才回傳事先安排的擷取結果"""
        self.extraction_started.set()
        pause = threading.Event()
        for _ in range(round(WAIT_SECONDS / POLL_INTERVAL_SECONDS)):
            if job_service_event_calls(self._backend, "fail"):
                break
            pause.wait(POLL_INTERVAL_SECONDS)
        result = self._backend.extraction(blog_url, job_id)
        self.extraction_returned.set()
        return result


class BrowserStopRecorder:
    """換在 browser_cleanup.stop_leftover_browsers 上的替身：記下逾時處理那幾次呼叫的先後，worker 自己的清理呼叫直接回傳 0

    worker 在開始與結束的清理都會經由 clean_up_and_report 呼叫 stop_leftover_browsers，逾時處理也會呼叫它。
    分屬兩條執行緒：worker 的背景執行緒（兩次清理）與計時器的執行緒（逾時處理；用計時器替身時是呼叫 fire() 的測試執行緒）。
    以「發出呼叫的執行緒是不是 worker 的背景執行緒」分辨，不靠呼叫次數或時序，所以結果穩定。
    """

    def __init__(self, worker_thread: threading.Thread, events: EventLog, *, block: bool):
        """記下 worker 的背景執行緒與依序事件紀錄，準備兩個 Event

        Args:
            worker_thread: 執行 worker 的背景執行緒；它發出的呼叫不記錄、不卡住
            events: S3 與 Lambda 替身共用的依序事件紀錄，逾時處理的呼叫記進去，才能和 fail、save_extraction_log 比先後
            block: True 代表逾時處理的呼叫要卡住，直到測試 set release；False 代表記下之後直接回傳
        """
        # 執行 worker 的執行緒；從它們發出的呼叫直接回傳 0
        self._worker_threads = {worker_thread}
        # S3 與 Lambda 替身共用的依序事件紀錄
        self._events = events
        # 逾時處理的呼叫要不要卡住
        self._block = block
        # 逾時處理每次呼叫在依序事件紀錄中的位置，依發生順序排列
        self.timeout_handling_calls: list[int] = []
        # 逾時處理呼叫替身時 set，代表它已經走到停止瀏覽器行程這一步
        self.entered = threading.Event()
        # 測試 set 它，卡住的逾時處理才會繼續往下走；最多等 WAIT_SECONDS 秒，避免測試失敗時永遠卡住
        self.release = threading.Event()
        # 逾時處理每次呼叫返回之前，詢問「還要不要繼續停止下一個行程」得到的回答，依發生順序排列
        self.should_continue_answers: list[bool] = []

    def treat_as_worker(self, thread: threading.Thread):
        """把另一個執行緒也當成 worker：測試在自己的執行緒處理下一次呼叫時，那次呼叫的清理才不會被當成逾時處理"""
        self._worker_threads.add(thread)

    def __call__(self, should_continue: Callable[[], bool] = lambda: True) -> int:
        """模擬停止瀏覽器行程：worker 的執行緒直接回傳 0；其他執行緒（逾時處理）記下位置、通知已進入，需要時再等測試放行

        Args:
            should_continue: 逾時處理交來的函式，回傳 False 代表已經被放棄、不能再停止下一個行程；返回之前問一次並記下回答
        """
        if threading.current_thread() in self._worker_threads:
            return 0
        self.timeout_handling_calls.append(self._events.record("browser", "stop_leftover_browsers", None))
        self.entered.set()
        if self._block:
            self.release.wait(WAIT_SECONDS)
        self.should_continue_answers.append(should_continue())
        return 0


@dataclass(frozen=True)
class StartedWorker:
    """start_worker 啟動的背景 worker，以及測試要檢查的替身"""

    # 接好替身的後端
    backend: Backend
    # 記錄計時器替身的工廠；用真的計時器時是 None
    timers: TimerRecorder | None
    # 在背景執行緒執行、擷取卡住的 worker
    run: StuckWorkerRun
    # 停止瀏覽器行程的替身，記下逾時處理那幾次呼叫的先後
    stopper: BrowserStopRecorder


class ExtractionDeadlineTest(unittest.TestCase):
    """經由 Lambda 入口驗證擷取 worker 的完成期限、計時器、請求大小與紀錄裡不放網址"""

    def setUp(self):
        """固定時鐘在任務建立時間；需要別的現在時間時，用 self.clock 調整"""
        self.clock = freeze_time(self, CREATED_AT)

    def prepare_backend(self, job: dict) -> Backend:
        """接上替身、事先放入任務，並安排擷取（被放行之後）回傳 2 個圖片網址"""
        backend = install_backend_fakes(self)
        backend.s3.seed_json(results_key(JOB_ID), job)
        backend.extraction.returns(BLOG_URL, image_urls=IMAGE_URLS)
        return backend

    def start_worker(
        self,
        job: dict,
        *,
        remaining_time_ms: int = INVOCATION_REMAINING_MS,
        use_fake_timer: bool = True,
        run_class: type[StuckWorkerRun] = StuckWorkerRun,
        block_timeout_stop: bool = False,
    ) -> StartedWorker:
        """啟動一個擷取卡住的 worker，等到擷取（用計時器替身時還有計時器）都已啟動才回傳

        Args:
            job: 事先放進 S3 的任務文件
            remaining_time_ms: 這次 Lambda 呼叫剩餘的毫秒數
            use_fake_timer: True 代表把 threading.Timer 換成計時器替身，由測試呼叫 fire() 觸發；False 代表用真的計時器
            run_class: 背景 worker 的類別；ReturnsAfterTimeoutWorkerRun 會在任務服務收到 fail 之後讓擷取回傳
            block_timeout_stop: True 代表逾時處理停止瀏覽器行程的那一步卡住，直到測試放行（stopper.release）

        Returns:
            接好替身的後端、記錄計時器替身的工廠（用真的計時器時是 None）、背景執行的 worker、停止瀏覽器行程的替身
        """
        backend = self.prepare_backend(job)
        timers = install_fake_timer(self) if use_fake_timer else None
        run = run_class(self, backend, remaining_time_ms)
        stopper = BrowserStopRecorder(run.worker_thread, backend.events, block=block_timeout_stop)
        patcher = mock.patch.object(browser_cleanup, "stop_leftover_browsers", new=stopper)
        patcher.start()
        self.addCleanup(patcher.stop)
        run.start()
        # 這個清理登記在 run.start() 之後，所以測試結束時（含失敗）會先放行被卡住的逾時處理，再由 run 的清理等 worker 結束
        self.addCleanup(stopper.release.set)
        if timers is not None:
            # 修改前的程式不會建立計時器，測試在這裡失敗
            self.assertTrue(timers.timer_started.wait(WAIT_SECONDS), "worker 沒有在時限內啟動背景計時器")
        self.assertTrue(run.extraction_started.wait(WAIT_SECONDS), "worker 沒有在時限內開始擷取")
        return StartedWorker(backend, timers, run, stopper)

    def wait_until(self, condition: Callable[[], bool], message: str):
        """每隔 POLL_INTERVAL_SECONDS 秒檢查一次條件，最多等 WAIT_SECONDS 秒；等不到就讓測試失敗"""
        pause = threading.Event()
        for _ in range(round(WAIT_SECONDS / POLL_INTERVAL_SECONDS)):
            if condition():
                return
            pause.wait(POLL_INTERVAL_SECONDS)
        self.assertTrue(condition(), message)

    def run_worker(self, backend: Backend, *, remaining_time_ms: int = INVOCATION_REMAINING_MS) -> str:
        """把 worker 事件交給 Lambda 入口，回傳這次執行印到標準輸出的文字

        Args:
            backend: 已經接好替身的後端
            remaining_time_ms: 這次 Lambda 呼叫剩餘的毫秒數
        """
        context = lambda_context(remaining_time_ms=remaining_time_ms)
        with contextlib.redirect_stdout(io.StringIO()) as output:
            backend.handle_event(WORKER_EVENT, context=context)
        return output.getvalue()

    def assert_log_stored(self, backend: Backend):
        """檢查擷取 log 已經經任務服務寫進 S3：只有 job_id 與 logs，job_id 正確，而且至少有一筆 log"""
        self.assertIn(logs_key(JOB_ID), backend.s3.objects)
        stored_log = backend.s3.read_json(logs_key(JOB_ID))
        self.assertEqual(set(stored_log), {"job_id", "logs"})
        self.assertEqual(stored_log["job_id"], JOB_ID)
        self.assertGreaterEqual(len(stored_log["logs"]), 1)

    def assert_failed_for_passed_deadline(self, backend: Backend, job: dict, timers: TimerRecorder, output: str):
        """檢查 worker 認領任務之後發現完成期限已過：不擷取，只送帶 timed_out 的 fail 與保存 log，逾時結果由任務服務寫入

        Args:
            backend: 已經接好替身的後端
            job: 事先放進 S3 的任務文件（處理中）
            timers: 記錄計時器替身的工廠，用來確認沒有建立背景計時器
            output: worker 這次執行印到標準輸出的文字
        """
        claim_token = claim_token_of(backend)
        # 沒有擷取、沒有背景計時器，也沒有清理的資源紀錄：沒有走到啟動瀏覽器那一步
        self.assertEqual(backend.extraction.calls, [])
        self.assertEqual(timers.timers, [])
        self.assertEqual(logged_events(output, RESOURCES_EVENT), [])
        # 任務服務收到 claim 與 save_extraction_log，以及一個帶 timed_out、不帶 result 的 fail，沒有 complete
        self.assertEqual(
            [call.payload["op"] for call in job_service_sync_calls(backend)],
            ["claim", "save_extraction_log"],
        )
        fail_calls = job_service_event_calls(backend)
        self.assertEqual([call.payload for call in fail_calls], [timed_out_fail_request(claim_token)])
        self.assertIsNone(fail_calls[0].error)
        # 標準輸出剛好一行 extraction_skipped（內容只有事件名稱、任務 ID 與原因），沒有 extraction_rejected
        expected_entry = {"event": SKIPPED_EVENT, "job_id": JOB_ID, "reason": SKIPPED_REASON_FINISHING_DEADLINE_PASSED}
        self.assertEqual(logged_events(output, SKIPPED_EVENT), [expected_entry])
        self.assertEqual(logged_events(output, REJECTED_EVENT), [])
        # log 在 fail 之後保存，帶同一個認領代號
        save_calls = job_service_sync_calls(backend, "save_extraction_log")
        self.assertEqual(save_calls[0].payload["claim_token"], claim_token)
        self.assertLess(fail_calls[0].sequence, save_calls[0].sequence)
        self.assert_log_stored(backend)
        self.assertEqual(
            job_service_calls_logged(output),
            [("claim", "ok"), ("fail", "queued"), ("save_extraction_log", "ok")],
        )
        # 逾時結果由任務服務寫入：執行 fail 之後，任務是失敗、帶逾時結果
        backend.run_dispatched_workers()
        self.assertEqual(
            backend.s3.read_json(results_key(JOB_ID)),
            timed_out_job(job, claim_token, DEADLINE_PASSED_NOW, DEADLINE_PASSED_NOW),
        )

    def assert_rejected_for_blog_url(self, backend: Backend, job: dict, timers: TimerRecorder, output: str):
        """檢查 worker 因為任務保存的 blog_url 不合格而拒絕了任務，而且沒有走到清理與啟動瀏覽器那一步

        Args:
            backend: 已經接好替身的後端
            job: 事先放進 S3 的任務文件（處理中）
            timers: 記錄計時器替身的工廠，用來確認沒有建立背景計時器
            output: worker 這次執行印到標準輸出的文字
        """
        claim_token = claim_token_of(backend)
        # 沒有擷取、沒有背景計時器，也沒有清理的資源紀錄：沒有走到啟動瀏覽器那一步
        self.assertEqual(backend.extraction.calls, [])
        self.assertEqual(timers.timers, [])
        self.assertEqual(logged_events(output, RESOURCES_EVENT), [])
        # 任務服務收到一個 fail，結果只有固定訊息，沒有 timed_out
        fail_calls = job_service_event_calls(backend)
        expected_request = {
            "op": "fail",
            "job_id": JOB_ID,
            "claim_token": claim_token,
            "result": {"error": BLOG_URL_REJECTED_ERROR},
        }
        self.assertEqual([call.payload for call in fail_calls], [expected_request])
        # 標準輸出剛好一行 extraction_rejected，內容只有事件名稱、任務 ID 與原因，沒有 extraction_skipped
        expected_entry = {"event": REJECTED_EVENT, "job_id": JOB_ID, "reason": REJECTED_REASON_BLOG_URL_NOT_ALLOWED}
        self.assertEqual(logged_events(output, REJECTED_EVENT), [expected_entry])
        self.assertEqual(logged_events(output, SKIPPED_EVENT), [])
        # log 在 fail 之後保存，保存的 log 也收進同一筆 extraction_rejected 紀錄，剛好一筆
        save_calls = job_service_sync_calls(backend, "save_extraction_log")
        self.assertEqual(len(save_calls), 1)
        self.assertLess(fail_calls[0].sequence, save_calls[0].sequence)
        self.assert_log_stored(backend)
        stored_events = [entry.get("event") for entry in backend.s3.read_json(logs_key(JOB_ID))["logs"]]
        self.assertEqual(stored_events.count(REJECTED_EVENT), 1)
        # 執行 fail 之後，任務是失敗，結果只有固定訊息
        backend.run_dispatched_workers()
        self.assertEqual(
            backend.s3.read_json(results_key(JOB_ID)),
            {
                **claimed_job(job, claim_token, CREATED_AT),
                "status": "failed",
                "result": {"error": BLOG_URL_REJECTED_ERROR},
            },
        )

    # spectra-scenario: backend-photo-extraction / Fail a job whose finishing deadline passed during the claim
    def test_fail_job_whose_finishing_deadline_passed_during_the_claim(self):
        """任務期限 1300、現在 1281、呼叫剩 120 秒：認領成功但完成期限（1280）已過，不擷取，送帶 timed_out 的 fail 並保存 log"""
        job = build_regular_job()
        self.clock.set(DEADLINE_PASSED_NOW)
        backend = self.prepare_backend(job)
        timers = install_fake_timer(self)

        output = self.run_worker(backend)

        self.assert_failed_for_passed_deadline(backend, job, timers, output)

    def test_fail_job_whose_finishing_deadline_passed_whatever_its_blog_url(self):
        """完成期限已過、任務保存的 blog_url 不合格（不是 Naver 部落格，或不是字串）：照樣只印 extraction_skipped，不印 extraction_rejected

        這是 spec「Python opens only Naver blog URLs」需求內文的補充（完成期限已過時，不論網址是什麼都照期限處理），
        scenario「Fail a job whose finishing deadline passed during the claim」用的是合格網址，所以這裡不標 spectra-scenario。
        """
        for case_name, blog_url in (("not_naver", NOT_NAVER_BLOG_URL), ("not_a_string", None)):
            with self.subTest(case_name=case_name):
                job = build_regular_job(blog_url=blog_url)
                self.clock.set(DEADLINE_PASSED_NOW)
                backend = self.prepare_backend(job)
                timers = install_fake_timer(self)

                output = self.run_worker(backend)

                self.assert_failed_for_passed_deadline(backend, job, timers, output)

    # spectra-scenario: backend-photo-extraction / 開始前的清理用完時間時不啟動瀏覽器
    def test_do_not_start_the_browser_when_the_first_cleanup_uses_up_the_time(self):
        """認領時還沒到完成期限，但開始前的清理做完時剛好到了：不啟動瀏覽器與計時器，送帶 timed_out 的 fail，最後清理一次並保存 log"""
        job = build_regular_job()
        backend = self.prepare_backend(job)
        timers = install_fake_timer(self)
        clean_up_and_report = browser_cleanup.clean_up_and_report

        def clean_up_slowly(job_id: str, phase: str) -> dict[str, Any]:
            """照常清理；開始前的那一次做完時，時間剛好到完成期限"""
            record = clean_up_and_report(job_id, phase)
            if phase == browser_cleanup.PHASE_START:
                self.clock.set(FINISHING_DEADLINE)
            return record

        with mock.patch.object(browser_cleanup, "clean_up_and_report", new=clean_up_slowly):
            output = self.run_worker(backend)

        claim_token = claim_token_of(backend)
        self.assertEqual(backend.extraction.calls, [])
        self.assertEqual(timers.timers, [])
        self.assertEqual([entry["phase"] for entry in logged_events(output, RESOURCES_EVENT)], ["start", "end"])
        self.assertEqual(
            logged_events(output, SKIPPED_EVENT),
            [{"event": SKIPPED_EVENT, "job_id": JOB_ID, "reason": SKIPPED_REASON_FINISHING_DEADLINE_PASSED}],
        )
        fail_calls = job_service_event_calls(backend)
        self.assertEqual([call.payload for call in fail_calls], [timed_out_fail_request(claim_token)])
        save_calls = job_service_sync_calls(backend, "save_extraction_log")
        self.assertEqual(len(save_calls), 1)
        self.assertLess(fail_calls[0].sequence, save_calls[0].sequence)
        self.assert_log_stored(backend)
        backend.run_dispatched_workers()
        self.assertEqual(
            backend.s3.read_json(results_key(JOB_ID)),
            timed_out_job(job, claim_token, CREATED_AT, FINISHING_DEADLINE),
        )

    # spectra-scenario: backend-photo-extraction / Mark the job failed before Lambda stops the extraction
    def test_mark_job_failed_before_lambda_stops_extraction(self):
        """任務期限在 300 秒後、呼叫剩 120 秒：100 秒後計時器依序送 fail、停止瀏覽器、保存 log，之後擷取回傳的結果不送"""
        job = build_regular_job()
        started = self.start_worker(job)
        backend, timers, run, stopper = started.backend, started.timers, started.run, started.stopper
        claim_token = claim_token_of(backend)

        # 完成期限 = min(1000 + 120, 1300) - 20 = 1100，計時器要等 100 秒
        self.assertEqual(len(timers.timers), 1)
        timer = timers.timers[0]
        self.assertAlmostEqual(timer.interval, 100)

        # 模擬 100 秒後，計時器時間到，擷取仍然卡住
        self.clock.set(CREATED_AT + 100)
        timer.fire()

        # 三步依序發生：任務服務先收到帶 timed_out 的 fail，之後停止瀏覽器行程，最後才收到 save_extraction_log
        fail_calls = job_service_event_calls(backend)
        self.assertEqual([call.payload for call in fail_calls], [timed_out_fail_request(claim_token)])
        self.assertEqual(len(stopper.timeout_handling_calls), 1)
        save_calls = job_service_sync_calls(backend, "save_extraction_log")
        self.assertEqual(len(save_calls), 1)
        self.assertLess(fail_calls[0].sequence, stopper.timeout_handling_calls[0])
        self.assertLess(stopper.timeout_handling_calls[0], save_calls[0].sequence)
        # 保存的 log 含有停止瀏覽器行程的紀錄，因為保存排在停止之後
        saved_messages = [entry.get("message", "") for entry in save_calls[0].payload["logs"]]
        self.assertTrue(
            any("逾時，已停止" in message for message in saved_messages),
            f"log 沒有停止行程的紀錄：{saved_messages}",
        )
        self.assert_log_stored(backend)

        # 放行擷取：它回傳 2 個圖片網址，worker 不再送任何結果，只是最後再保存一次 log
        run.finish()

        self.assertEqual(backend.extraction.calls, [BLOG_URL])
        self.assertEqual([call.payload["op"] for call in job_service_event_calls(backend)], ["fail"])
        self.assertEqual(len(job_service_sync_calls(backend, "save_extraction_log")), 2)
        self.assertEqual(
            job_service_calls_logged(run.output),
            [("claim", "ok"), ("fail", "queued"), ("save_extraction_log", "ok"), ("save_extraction_log", "ok")],
        )
        self.assertEqual(logged_events(run.output, LOG_NOT_SAVED_EVENT), [])
        self.assertGreaterEqual(timer.cancel_calls, 1)
        # 逾時結果由任務服務寫入：執行 fail 之後，任務是失敗、帶逾時結果，沒有出現擷取回傳的圖片網址
        backend.run_dispatched_workers()
        self.assertEqual(
            backend.s3.read_json(results_key(JOB_ID)),
            timed_out_job(job, claim_token, CREATED_AT, CREATED_AT + 100),
        )

    # spectra-scenario: backend-photo-extraction / Finish before the job deadline when it comes first
    def test_finish_before_job_deadline_when_it_comes_first(self):
        """任務期限在 60 秒後、呼叫剩 120 秒：40 秒後計時器就送帶 timed_out 的 fail，之後擷取回傳的結果不送"""
        job = build_regular_job(expires_at=SOON_EXPIRES_AT)
        started = self.start_worker(job)
        backend, timers, run = started.backend, started.timers, started.run
        claim_token = claim_token_of(backend)

        # 完成期限 = min(1000 + 120, 1060) - 20 = 1040，計時器只等 40 秒
        self.assertEqual(len(timers.timers), 1)
        timer = timers.timers[0]
        self.assertAlmostEqual(timer.interval, 40)

        # 模擬 40 秒後，計時器時間到，擷取仍然卡住
        self.clock.set(CREATED_AT + 40)
        timer.fire()

        fail_calls = job_service_event_calls(backend)
        self.assertEqual([call.payload for call in fail_calls], [timed_out_fail_request(claim_token)])

        # 放行擷取並等 worker 結束：沒有再送任何結果
        run.finish()

        self.assertEqual([call.payload["op"] for call in job_service_event_calls(backend)], ["fail"])
        self.assertGreaterEqual(timer.cancel_calls, 1)
        # 任務期限還沒到（1040 < 1060），任務服務執行 fail 之後，任務是失敗、帶逾時結果
        backend.run_dispatched_workers()
        self.assertEqual(
            backend.s3.read_json(results_key(JOB_ID)),
            timed_out_job(job, claim_token, CREATED_AT, CREATED_AT + 40),
        )

    # spectra-scenario: backend-photo-extraction / Mark the job failed before Lambda stops the extraction
    def test_real_timer_marks_job_failed_before_lambda_stops_extraction(self):
        """不攔截 threading.Timer：呼叫只剩 20.2 秒，約 0.2 秒後真的計時器依序送 fail、停止瀏覽器、保存 log，之後回傳的結果不送"""
        # 完成期限 = min(1000 + 20.2, 1295) - 20 = 1000.2，也就是約 0.2 秒後；固定時鐘不動，所以任務服務寫入的 updated_at 是 1000
        job = build_regular_job(created_at=REAL_TIMER_CREATED_AT, expires_at=REAL_TIMER_CREATED_AT + 300)
        started = self.start_worker(job, remaining_time_ms=SHORT_REMAINING_MS, use_fake_timer=False)
        backend, run, stopper = started.backend, started.run, started.stopper

        # 計時器的最後一步是保存 log：log 已經寫進 S3，代表三步都做完了
        self.wait_until(lambda: logs_key(JOB_ID) in backend.s3.objects, "真的計時器沒有在時限內做完逾時處理")

        claim_token = claim_token_of(backend)
        fail_calls = job_service_event_calls(backend)
        self.assertEqual([call.payload for call in fail_calls], [timed_out_fail_request(claim_token)])
        self.assertEqual(len(stopper.timeout_handling_calls), 1)
        save_calls = job_service_sync_calls(backend, "save_extraction_log")
        self.assertEqual(len(save_calls), 1)
        self.assertLess(fail_calls[0].sequence, stopper.timeout_handling_calls[0])
        self.assertLess(stopper.timeout_handling_calls[0], save_calls[0].sequence)
        self.assert_log_stored(backend)

        # 放行擷取：它回傳 2 個圖片網址，worker 不再送任何結果
        run.finish()

        self.assertEqual(backend.extraction.calls, [BLOG_URL])
        self.assertEqual([call.payload["op"] for call in job_service_event_calls(backend)], ["fail"])
        backend.run_dispatched_workers()
        self.assertEqual(
            backend.s3.read_json(results_key(JOB_ID)),
            timed_out_job(job, claim_token, CREATED_AT, CREATED_AT),
        )

    def test_timeout_handling_goes_on_when_the_timed_out_request_cannot_be_sent(self):
        """計時器送 fail 時 Lambda 不接受：計時器仍停止瀏覽器、保存 log，不拋出例外；之後擷取回傳的結果也不送

        這是 spec「Extraction worker publishes the job result」需求內文的補充（逾時處理已取得寫回權後，擷取結果不送），
        不屬於任何一個 scenario，所以不標 spectra-scenario。
        """
        job = build_regular_job()
        started = self.start_worker(job)
        backend, timers, run, stopper = started.backend, started.timers, started.run, started.stopper
        claim_token = claim_token_of(backend)
        # 擷取還卡著，worker 還沒送過任何非同步請求，所以下一次非同步呼叫就是計時器送的 fail
        backend.lambda_client.fail_next_event_call_with_aws_error(
            "AccessDeniedException",
            403,
            function_name=JOB_SERVICE_FUNCTION_NAME,
        )
        self.clock.set(CREATED_AT + 100)

        # 在計時器自己的執行緒裡拋出的例外沒有人接得到，所以逾時處理一定要自己攔下：fire() 不能拋出例外
        timers.timers[0].fire()

        fail_calls = job_service_event_calls(backend)
        self.assertEqual(len(fail_calls), 1)
        self.assertIsNotNone(fail_calls[0].error)
        self.assertEqual(len(stopper.timeout_handling_calls), 1)
        save_calls = job_service_sync_calls(backend, "save_extraction_log")
        self.assertEqual(len(save_calls), 1)
        self.assertLess(stopper.timeout_handling_calls[0], save_calls[0].sequence)

        # 放行擷取：計時器已取得寫回權，worker 不再送任何結果；任務服務沒有收到任何東西，任務仍在處理中，只有認領的欄位
        run.finish()

        self.assertEqual(len(job_service_event_calls(backend)), 1)
        self.assertEqual(backend.run_dispatched_workers(), [])
        self.assertEqual(backend.s3.read_json(results_key(JOB_ID)), claimed_job(job, claim_token, CREATED_AT))

    # spectra-scenario: backend-photo-extraction / Wait for the timeout handling before returning
    def test_wait_for_timeout_handling_before_returning(self):
        """擷取在逾時處理送出 fail 之後立刻回傳，但逾時處理還在停止瀏覽器行程：worker 要等它做完才返回

        呼叫只剩 20.2 秒，約 0.2 秒後真的計時器觸發逾時處理。逾時處理停止瀏覽器行程那一步換成會卡住的替身，
        替身只卡住逾時處理那條執行緒的呼叫（worker 自己的清理呼叫不卡）。
        worker 若不等逾時處理就返回，剩下的工作會在同一個執行環境的下一次呼叫繼續，可能停掉下一個任務的瀏覽器。
        """
        job = build_regular_job(created_at=REAL_TIMER_CREATED_AT, expires_at=REAL_TIMER_CREATED_AT + 300)
        started = self.start_worker(
            job,
            remaining_time_ms=SHORT_REMAINING_MS,
            use_fake_timer=False,
            run_class=ReturnsAfterTimeoutWorkerRun,
            block_timeout_stop=True,
        )
        backend, run, stopper = started.backend, started.run, started.stopper

        self.assertTrue(stopper.entered.wait(WAIT_SECONDS), "逾時處理沒有在時限內走到停止瀏覽器行程那一步")
        self.assertTrue(run.extraction_returned.wait(WAIT_SECONDS), "擷取沒有在任務服務收到 fail 之後回傳結果")
        claim_token = claim_token_of(backend)
        # 這時 fail 已經送出，逾時處理卡在停止瀏覽器行程，還沒保存 log
        self.assertEqual(
            [call.payload for call in job_service_event_calls(backend)],
            [timed_out_fail_request(claim_token)],
        )
        self.assertEqual(job_service_sync_calls(backend, "save_extraction_log"), [])

        # 擷取已經回傳，但逾時處理還卡在停止瀏覽器行程：worker 不能返回
        run.worker_thread.join(STILL_RUNNING_CHECK_SECONDS)
        self.assertTrue(run.worker_thread.is_alive(), "逾時處理還在執行時，worker 就已經返回了")

        # 放行逾時處理：它做完之後 worker 才返回
        stopper.release.set()
        run.finish()

        # 沒有 complete，擷取回傳的圖片網址沒有送給任務服務
        self.assertEqual(backend.extraction.calls, [BLOG_URL])
        self.assertEqual([call.payload["op"] for call in job_service_event_calls(backend)], ["fail"])
        # 保存了兩次 log：逾時處理一次，worker 返回前最後一次；最後保存的 log 含有逾時處理的紀錄，也含有 worker 結束清理的紀錄
        save_calls = job_service_sync_calls(backend, "save_extraction_log")
        self.assertEqual(len(save_calls), 2)
        self.assertLess(stopper.timeout_handling_calls[0], save_calls[0].sequence)
        self.assert_log_stored(backend)
        stored_logs = backend.s3.read_json(logs_key(JOB_ID))["logs"]
        messages = [entry.get("message", "") for entry in stored_logs]
        has_timeout_entry = any("擷取超過完成期限" in message for message in messages)
        self.assertTrue(has_timeout_entry, f"log 沒有逾時處理的紀錄：{messages}")
        has_entry_after_stop = any("逾時，已停止" in message for message in messages)
        self.assertTrue(has_entry_after_stop, f"log 沒有停止行程之後的紀錄：{messages}")
        has_end_cleanup_entry = any(
            entry.get("event") == RESOURCES_EVENT and entry.get("phase") == "end" for entry in stored_logs
        )
        self.assertTrue(has_end_cleanup_entry, "最後保存的 log 沒有 worker 結束清理的紀錄")
        # 逾時結果由任務服務寫入
        backend.run_dispatched_workers()
        self.assertEqual(
            backend.s3.read_json(results_key(JOB_ID)),
            timed_out_job(job, claim_token, CREATED_AT, CREATED_AT),
        )

    def fire_in_background(self, timer: FakeTimer) -> threading.Thread:
        """在另一條執行緒觸發計時器替身，和真的計時器一樣；回傳那條執行緒，測試用它確認逾時處理結束了沒有"""
        thread = threading.Thread(target=timer.fire, name="timeout-handling-under-test")
        thread.start()
        self.addCleanup(thread.join, WAIT_SECONDS)
        return thread

    # spectra-scenario: backend-photo-extraction / 等不到逾時處理時放棄剩下的步驟
    def test_give_up_the_remaining_timeout_steps_after_the_limit(self):
        """停止行程那一步超過上限還沒做完：worker 照常返回，下一個任務執行時那一步才結束，逾時處理不再做任何事

        下一個任務在測試自己的執行緒執行，等它開始擷取，才放行上一個任務卡住的逾時處理，並等它整個結束。
        """
        started = self.start_worker(build_regular_job(), block_timeout_stop=True)
        backend, run, stopper = started.backend, started.run, started.stopper
        self.clock.set(FINISHING_DEADLINE)
        timeout_handling = self.fire_in_background(started.timers.timers[0])
        self.assertTrue(stopper.entered.wait(WAIT_SECONDS), "逾時處理沒有在時限內走到停止瀏覽器行程那一步")

        # 擷取回傳時，離「完成期限之後 12 秒」只剩 0.2 秒：worker 只再等這麼久
        self.clock.set(FINISHING_DEADLINE + TIMEOUT_HANDLING_LIMIT_SECONDS - 0.2)
        run.let_worker_return()

        self.assertTrue(timeout_handling.is_alive(), "逾時處理應該還卡在停止瀏覽器行程")
        self.assertEqual([call.payload["op"] for call in job_service_event_calls(backend)], ["fail"])
        self.assertEqual(len(job_service_sync_calls(backend, "save_extraction_log")), 1)
        stored_messages = [entry.get("message", "") for entry in backend.s3.read_json(logs_key(JOB_ID))["logs"]]
        self.assertTrue(any("放棄剩下的步驟" in message for message in stored_messages), stored_messages)

        def finish_the_abandoned_timeout_handling(blog_url: str):
            """下一個任務擷取到一半時，上一個任務卡住的那一步才結束；等到逾時處理的執行緒整個結束"""
            stopper.release.set()
            timeout_handling.join(WAIT_SECONDS)

        next_job = {**build_regular_job(), "job_id": NEXT_JOB_ID}
        backend.s3.seed_json(results_key(NEXT_JOB_ID), next_job)
        backend.extraction.before_call = finish_the_abandoned_timeout_handling
        stopper.treat_as_worker(threading.current_thread())
        self.clock.set(FINISHING_DEADLINE + TIMEOUT_HANDLING_LIMIT_SECONDS + 1)
        with contextlib.redirect_stdout(io.StringIO()):
            backend.handle_event(
                {**WORKER_EVENT, "job_id": NEXT_JOB_ID},
                context=lambda_context(remaining_time_ms=INVOCATION_REMAINING_MS),
            )

        self.assertFalse(timeout_handling.is_alive())
        # 沒有再停止其他行程：只進入過那一次，而且回來時得到「不要繼續」
        self.assertEqual(len(stopper.timeout_handling_calls), 1)
        self.assertEqual(stopper.should_continue_answers, [False])
        # 上一個任務沒有再保存 log，下一個任務的 log 也沒有上一個任務的任何紀錄
        saved_job_ids = [call.payload["job_id"] for call in job_service_sync_calls(backend, "save_extraction_log")]
        self.assertEqual(saved_job_ids, [JOB_ID, NEXT_JOB_ID])
        self.assertNotIn(JOB_ID, backend.s3.read_bytes(logs_key(NEXT_JOB_ID)).decode("utf-8"))
        backend.run_dispatched_workers()
        self.assertEqual(backend.s3.read_json(results_key(NEXT_JOB_ID))["status"], "completed")

    def test_give_up_before_stopping_the_browsers_when_the_request_hangs(self):
        """送出 fail 那一步就卡到超過上限：之後不停止任何行程、不保存 log，連那一步的失敗也不寫進 log

        這是情境「等不到逾時處理時放棄剩下的步驟」的補充：情境寫的是卡在停止行程那一步，這裡卡在更早的一步，所以不標 spectra-scenario。
        """
        request_started = threading.Event()
        release_request = threading.Event()

        def fail_slowly(*args: Any, **kwargs: Any):
            """模擬送出 fail 卡住：等測試放行（最多 WAIT_SECONDS 秒）之後才失敗"""
            request_started.set()
            release_request.wait(WAIT_SECONDS)
            raise ServiceCallFailure("測試用的失敗", kind=CallFailureKind.TIMEOUT)

        started = self.start_worker(build_regular_job())
        backend, run, stopper = started.backend, started.run, started.stopper
        self.addCleanup(release_request.set)
        self.clock.set(FINISHING_DEADLINE)
        with mock.patch.object(job_client, "fail", new=fail_slowly):
            timeout_handling = self.fire_in_background(started.timers.timers[0])
            self.assertTrue(request_started.wait(WAIT_SECONDS), "逾時處理沒有在時限內開始送出 fail")
            self.clock.set(FINISHING_DEADLINE + TIMEOUT_HANDLING_LIMIT_SECONDS)
            run.let_worker_return()
            self.assertTrue(timeout_handling.is_alive(), "逾時處理應該還卡在送出 fail")
            # 下一次呼叫開始時，入口會先清空收集的 log
            helper.clear_logs()
            release_request.set()
            timeout_handling.join(WAIT_SECONDS)

        self.assertFalse(timeout_handling.is_alive())
        self.assertEqual(stopper.timeout_handling_calls, [])
        self.assertEqual(len(job_service_sync_calls(backend, "save_extraction_log")), 1)
        self.assertEqual(helper.get_logs(), [])

    def test_count_the_waiting_limit_from_the_finishing_deadline(self):
        """擷取卡住時，worker 要等瀏覽器被停止才開始等逾時處理：等候上限從完成期限起算，晚幾秒開始就少等幾秒

        這是需求「Extraction worker publishes the job result」內文的補充（最多等到完成期限之後 12 秒），沒有對應的情境，
        所以不標 spectra-scenario。
        """
        wait_for_timeout_handling = naver_module._WriteClaim.wait_for_timeout_handling
        for seconds_late, expected_wait in ((0, 12), (6, 6), (13, 0)):
            with self.subTest(seconds_late=seconds_late):
                self.clock.set(CREATED_AT)
                started = self.start_worker(build_regular_job())
                with mock.patch.object(
                    naver_module._WriteClaim, "wait_for_timeout_handling", autospec=True
                ) as recorded_wait:
                    recorded_wait.side_effect = wait_for_timeout_handling
                    self.clock.set(FINISHING_DEADLINE + seconds_late)
                    started.timers.timers[0].fire()
                    started.run.finish()

                self.assertEqual([call.args[1] for call in recorded_wait.call_args_list], [expected_wait])

    def test_the_waiting_limit_covers_every_timeout_step(self):
        """等候上限要比逾時處理各步驟的上限合計長，等完之後也還放得下 worker 最後保存 log 的時間

        步驟的上限取自 jobs/client.py 的常數，改了那裡的逾時或嘗試次數，合計超過上限時這裡就會失敗。
        """
        send_fail_seconds = (
            job_client._ASYNC_MAX_ATTEMPTS
            * (job_client._ASYNC_CONNECT_TIMEOUT_SECONDS + job_client._ASYNC_READ_TIMEOUT_SECONDS)
            + RETRY_BACKOFF_ALLOWANCE_SECONDS
        )
        save_log_seconds = job_client._SAVE_LOG_CONNECT_TIMEOUT_SECONDS + job_client._SAVE_LOG_READ_TIMEOUT_SECONDS
        timeout_handling_seconds = send_fail_seconds + STOP_BROWSERS_ALLOWANCE_SECONDS + save_log_seconds

        self.assertEqual(naver_module._TIMEOUT_HANDLER_WAIT_SECONDS, TIMEOUT_HANDLING_LIMIT_SECONDS)
        self.assertLess(timeout_handling_seconds, TIMEOUT_HANDLING_LIMIT_SECONDS)
        self.assertLess(TIMEOUT_HANDLING_LIMIT_SECONDS + save_log_seconds, naver_module._FINISH_RESERVE_SECONDS)

    # spectra-scenario: backend-photo-extraction / Replace a request that is too large
    # spectra-scenario: backend-photo-extraction / Replace a request that is too large / request size
    def test_replace_a_request_that_is_too_large(self):
        """請求剛好 262144 位元組照送；多 1 個位元組就不送，改送內容很小的 fail 並印一行 result_too_large

        請求的長度用 json.dumps 加 UTF-8 實際算出來（算法與 jobs.client 相同），不是估計值；
        「完成」兩列的請求靠調整圖片網址的數量與長度，「失敗」那一列靠錯誤訊息的長度，補到剛好的位元組數。
        """
        for case in REQUEST_SIZE_CASES:
            with self.subTest(case_name=case.name):
                job = build_regular_job()
                backend = install_backend_fakes(self)
                install_fake_timer(self)
                backend.s3.seed_json(results_key(JOB_ID), job)
                image_urls, errors = outcome_padded_to_request_bytes(case.completed, case.request_bytes)
                backend.extraction.returns(
                    BLOG_URL,
                    image_urls=image_urls,
                    errors=errors,
                    elapsed_time=RAW_ELAPSED_TIME,
                )
                operation = "complete" if case.completed else "fail"
                extraction_result = extraction_result_dict(image_urls, errors)
                # 範例表的資料自己要算對：差一個位元組，邊界就等於沒測到
                self.assertEqual(request_bytes_of(operation, extraction_result), case.request_bytes)

                output = self.run_worker(backend)

                claim_token = claim_token_of(backend)
                requests = job_service_event_calls(backend)
                self.assertEqual(len(requests), 1)
                self.assertIsNone(requests[0].error)
                # 任務服務收到的請求，沒有一個超過上限
                self.assertLessEqual(len(requests[0].raw_payload.encode("utf-8")), MAX_REQUEST_BYTES)
                too_large_lines = logged_events(output, RESULT_TOO_LARGE_EVENT)
                if case.replacement_message is None:
                    # 剛好等於上限：原樣送出，沒有 result_too_large
                    expected_request = {
                        "op": operation,
                        "job_id": JOB_ID,
                        "claim_token": claim_token,
                        "result": extraction_result,
                    }
                    self.assertEqual(requests[0].payload, expected_request)
                    self.assertEqual(len(requests[0].raw_payload.encode("utf-8")), MAX_REQUEST_BYTES)
                    self.assertEqual(too_large_lines, [])
                    self.assertEqual(
                        job_service_calls_logged(output),
                        [("claim", "ok"), (operation, "queued"), ("save_extraction_log", "ok")],
                    )
                    expected_status = "completed"
                    expected_result = extraction_result
                else:
                    # 多 1 個位元組：不送，改送內容很小的 fail，說明依原本的請求而定，耗時沿用擷取的耗時
                    expected_result = {
                        "total_images": 0,
                        "successful_downloads": 0,
                        "failure_downloads": 0,
                        "image_urls": [],
                        "errors": [case.replacement_message],
                        "elapsed_time": STORED_ELAPSED_TIME,
                    }
                    expected_request = {
                        "op": "fail",
                        "job_id": JOB_ID,
                        "claim_token": claim_token,
                        "result": expected_result,
                    }
                    self.assertEqual(requests[0].payload, expected_request)
                    # 剛好一行 result_too_large，欄位與順序照 spec，照片網址數量是被取代的請求裡的數量
                    expected_entry = {
                        "event": RESULT_TOO_LARGE_EVENT,
                        "job_id": JOB_ID,
                        "image_url_count": len(image_urls),
                        "max_request_bytes": MAX_REQUEST_BYTES,
                    }
                    self.assertEqual(too_large_lines, [expected_entry])
                    self.assertEqual(list(too_large_lines[0]), list(expected_entry))
                    # 太大的請求沒有送出，jobs.client 為它記一行 request_too_large，之後才是改送的 fail
                    self.assertEqual(
                        job_service_calls_logged(output),
                        [
                            ("claim", "ok"),
                            (operation, "request_too_large"),
                            ("fail", "queued"),
                            ("save_extraction_log", "ok"),
                        ],
                    )
                    expected_status = "failed"
                self.assert_log_stored(backend)
                # 任務服務執行收到的請求之後，任務是列出的狀態與結果
                backend.run_dispatched_workers()
                self.assertEqual(
                    backend.s3.read_json(results_key(JOB_ID)),
                    {
                        **claimed_job(job, claim_token, CREATED_AT),
                        "status": expected_status,
                        "result": expected_result,
                    },
                )

    def test_end_with_an_error_when_the_replacement_request_cannot_be_sent(self):
        """請求太大、改送的 fail 又被 Lambda 拒絕：worker 仍保存 log，然後入口以錯誤結束，任務留在處理中

        這是設計「以非同步的 complete／fail 寫回，大小檢查在 jobs.client」的補充（改送的 fail 又失敗時，
        照「送出失敗」處理），scenario「End with an error when the result cannot be sent」用的是沒超過上限的 complete，
        所以這裡不標 spectra-scenario。
        """
        job = build_regular_job()
        backend = install_backend_fakes(self)
        install_fake_timer(self)
        backend.s3.seed_json(results_key(JOB_ID), job)
        image_urls, errors = outcome_padded_to_request_bytes(True, MAX_REQUEST_BYTES + 1)
        backend.extraction.returns(BLOG_URL, image_urls=image_urls, errors=errors, elapsed_time=RAW_ELAPSED_TIME)
        # 太大的 complete 沒有送出，所以第一次送出的非同步呼叫就是改送的 fail
        backend.lambda_client.fail_next_event_call_with_aws_error(
            "AccessDeniedException",
            403,
            function_name=JOB_SERVICE_FUNCTION_NAME,
        )
        context = lambda_context(remaining_time_ms=INVOCATION_REMAINING_MS)

        with contextlib.redirect_stdout(io.StringIO()) as output, self.assertRaises(ServiceCallFailure) as raised:
            backend.handle_event(WORKER_EVENT, context=context)

        self.assertEqual(raised.exception.kind, "invoke_error")
        self.assertEqual(raised.exception.error_http_status, 403)
        claim_token = claim_token_of(backend)
        # 沒有 complete 排進佇列；改送的 fail 被拒絕（沒有排進佇列），而且只試了一次
        self.assertEqual(job_service_event_calls(backend, "complete"), [])
        fail_calls = job_service_event_calls(backend, "fail")
        self.assertEqual(len(fail_calls), 1)
        self.assertIsNotNone(fail_calls[0].error)
        self.assertEqual(len(logged_events(output.getvalue(), RESULT_TOO_LARGE_EVENT)), 1)
        # log 仍然保存，在 fail 之後，帶同一個認領代號，保存沒有失敗
        save_calls = job_service_sync_calls(backend, "save_extraction_log")
        self.assertEqual(len(save_calls), 1)
        self.assertEqual(save_calls[0].payload["claim_token"], claim_token)
        self.assertLess(fail_calls[0].sequence, save_calls[0].sequence)
        self.assert_log_stored(backend)
        self.assertEqual(logged_events(output.getvalue(), LOG_NOT_SAVED_EVENT), [])
        # 沒有任何請求排進佇列，任務留在處理中，只有認領的欄位
        self.assertEqual(backend.run_dispatched_workers(), [])
        self.assertEqual(backend.s3.read_json(results_key(JOB_ID)), claimed_job(job, claim_token, CREATED_AT))

    def test_refuse_a_job_without_a_usable_blog_url(self):
        """任務保存的 blog_url 缺少、是 null、不是字串或只有空白：和不是單篇文章的網址一樣被拒絕，不會因為檢查而拋出例外

        這是 spec「Python opens only Naver blog URLs」需求內文的補充（檢查對任何輸入都不拋錯），
        scenario「Refuse a stored blog URL that is not a single Naver blog article」的兩列在 test_extraction_flow.py，
        所以這裡不標 spectra-scenario。
        """
        for case_name, blog_url in UNUSABLE_BLOG_URL_CASES:
            with self.subTest(case_name=case_name):
                job = build_regular_job()
                if blog_url is MISSING_BLOG_URL:
                    del job["blog_url"]
                else:
                    job["blog_url"] = blog_url
                backend = install_backend_fakes(self)
                timers = install_fake_timer(self)
                backend.s3.seed_json(results_key(JOB_ID), job)

                output = self.run_worker(backend)

                self.assert_rejected_for_blog_url(backend, job, timers, output)

    def test_extract_with_stored_blog_url_trimmed_of_surrounding_whitespace(self):
        """任務保存的 blog_url 前後有空白、換行：檢查合格，交給擷取的是不帶空白的正規網址，任務照常完成

        這是 spec「Python opens only Naver blog URLs」需求內文的補充（前後空白不會留到開啟的網址），
        scenario「Open the desktop article page for any accepted spelling」的四列在 test_extraction_flow.py，
        所以這裡不標 spectra-scenario。
        """
        job = build_regular_job(blog_url=PADDED_BLOG_URL)
        backend = install_backend_fakes(self)
        install_fake_timer(self)
        backend.s3.seed_json(results_key(JOB_ID), job)
        # 只安排正規網址（不帶空白）的結果：擷取若收到帶空白的原文，替身會記成沒有安排結果而讓測試失敗
        backend.extraction.returns(BLOG_URL, image_urls=IMAGE_URLS)

        output = self.run_worker(backend)
        backend.run_dispatched_workers()

        self.assertEqual(backend.extraction.calls, [BLOG_URL])
        stored_job = backend.s3.read_json(results_key(JOB_ID))
        self.assertEqual(stored_job["status"], "completed")
        self.assertEqual(stored_job["result"]["image_urls"], IMAGE_URLS)
        self.assertEqual(logged_events(output, REJECTED_EVENT), [])
        self.assertEqual(logged_events(output, SKIPPED_EVENT), [])
        # 網址通過檢查之後只記一行「檢查通過」，不記網址；任務裡帶空白的原文也不會出現在保存的 log 任何一行
        log_messages = [entry.get("message", "") for entry in backend.s3.read_json(logs_key(JOB_ID))["logs"]]
        self.assertIn("網址檢查通過，開始擷取", log_messages)
        self.assertEqual([message for message in log_messages if PADDED_BLOG_URL in message], [])

    def test_rejected_blog_url_is_not_saved_to_the_stored_log(self):
        """不合格的網址帶換行與特殊標記：保存給任務服務的擷取 log 與標準輸出全文都不含原始網址，只有 extraction_rejected 與固定的說明

        經由 Lambda 入口執行。入口自己的 DEBUG_MODE 輸出（入口只記一行事件摘要，不記事件內容，
        規則與測試見 tests/test_debug_output_scope.py）不在這個測試範圍，下一個測試直接呼叫 worker。
        這是 spec「Python opens only Naver blog URLs」需求內文的補充（紀錄不帶使用者送來的網址），
        不屬於任何一個 scenario，所以不標 spectra-scenario。
        """
        job = build_regular_job(blog_url=INJECTED_BLOG_URL)
        backend = install_backend_fakes(self)
        timers = install_fake_timer(self)
        backend.s3.seed_json(results_key(JOB_ID), job)

        output = self.run_worker(backend)

        self.assert_rejected_for_blog_url(backend, job, timers, output)
        # 送給任務服務保存的 log、S3 裡保存的 log 原始文字、標準輸出：標記、偽造的那行與網址主機都不能出現
        save_request_text = job_service_sync_calls(backend, "save_extraction_log")[0].raw_payload
        stored_log_text = backend.s3.read_bytes(logs_key(JOB_ID)).decode("utf-8")
        for text in (save_request_text, stored_log_text, output):
            self.assertNotIn(LEAK_MARKER, text)
            self.assertNotIn("forged line", text)
            self.assertNotIn("example.com", text)

    def test_rejected_blog_url_is_not_printed_when_debug_mode_is_on(self):
        """開著 DEBUG_MODE，不合格的網址帶換行與特殊標記：worker 印到標準輸出的內容不含原始網址

        直接呼叫擷取 worker，不經 Lambda 入口：入口開著 DEBUG_MODE 時會先印一行 `[DEBUG] 事件摘要：...`
        （app.py，入口只記事件摘要，不記事件內容，規則與測試見 tests/test_debug_output_scope.py），
        這個測試只要看 worker 自己印出的內容，所以不經入口，入口的輸出就不會混進這裡的斷言。
        這是 spec「Python opens only Naver blog URLs」需求內文的補充（紀錄不帶使用者送來的網址），
        不屬於任何一個 scenario，所以不標 spectra-scenario。
        """
        job = build_regular_job(blog_url=INJECTED_BLOG_URL)
        backend = install_backend_fakes(self)
        install_fake_timer(self)
        backend.s3.seed_json(results_key(JOB_ID), job)
        context = lambda_context(remaining_time_ms=INVOCATION_REMAINING_MS)

        with mock.patch.dict(os.environ, {"DEBUG_MODE": "1"}):
            with contextlib.redirect_stdout(io.StringIO()) as output:
                naver_module.handle_extraction_worker(WORKER_EVENT, context)

        printed = output.getvalue()
        # DEBUG_MODE 真的有開：標準輸出有 [DEBUG] 開頭的行，下面「不含標記」的斷言才不會因為什麼都沒印而空過
        self.assertIn("[DEBUG] Worker 開始處理任務: " + JOB_ID, printed)
        self.assertNotIn(LEAK_MARKER, printed)
        self.assertNotIn("forged line", printed)
        self.assertEqual(backend.extraction.calls, [])
        self.assertEqual(len(logged_events(printed, REJECTED_EVENT)), 1)


if __name__ == "__main__":
    unittest.main()
