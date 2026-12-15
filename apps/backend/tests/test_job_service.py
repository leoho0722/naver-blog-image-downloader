"""任務服務的測試：驗證 spec backend-job-service，涵蓋入口（job_service_app.lambda_handler）與客戶端（jobs.client）

入口就是任務服務的內部 API，涵蓋四段行為：
- 成功結果：get 與 get_packageable 回傳 ok 與收斂之後保存的任務文件，逾期的處理中任務先被收斂成失敗再回傳
- 規則失敗：任務不存在、任務還不能打包、AI 欄位格式錯誤、逾期收斂一直被搶先，各回固定的錯誤代號、訊息與可否重試
- 無法辨識的請求：回 bad_request，完全沒有讀寫 S3，也沒有呼叫任何 Lambda
- 其他例外：不攔截，讓這次呼叫以函式錯誤結束

這四段的事件全部直接交給任務服務的入口，不經過照片函式或打包服務。

客戶端（JobServiceClientTest）則經 Lambda 替身真的執行任務服務的入口，涵蓋：
- 成功時回傳任務文件，剛好同步呼叫任務服務一次
- 三個任務規則的錯誤代號各自還原成 jobs.errors 的例外，欄位照任務服務回報的內容
- 結果的形狀不對，或錯誤代號不認得，一律拋出 workers.ServiceInvocationError，不猜測
- 環境變數沒設定、節流、函式錯誤

S3 與 Lambda 都是記憶體替身，不會連到真正的 AWS。時間一律用固定時鐘。
入口開頭清空 log 的情境放在 test_invocation_log_scope.py，和另外兩支函式的看守放在一起。
"""

import json
import os
import unittest
from dataclasses import dataclass
from typing import Any
from unittest import mock

from botocore.exceptions import ClientError
from flow_fakes import SYNC_ARRANGED_CONTENT, SYNC_FUNCTION_ERROR, SYNC_RETURNED, SYNC_THROTTLED, freeze_time
from flow_wiring import JOB_SERVICE_FUNCTION_NAME, Backend, install_backend_fakes, job_service_context

import job_service_app
import workers
from data_models import JobServiceErrorCode
from jobs import api as job_api
from jobs import client as job_client
from jobs.errors import JobNotFoundError, JobNotReadyError, MalformedJobError

# 事先保存的任務 ID
JOB_ID = "job-1"
# 不存在的任務 ID：S3 裡沒有這個任務的文件（spec 範例使用 missing）
MISSING_JOB_ID = "missing"
# 無法辨識請求的測試事先保存的任務 ID：事件帶它時，請求若被誤判成可辨識，就會讀到這個已完成的任務
OTHER_JOB_ID = "j1"
# 事先保存的任務所屬的部落格文章網址
BLOG_URL = "https://blog.naver.com/user/1"
# 任務的建立時間（UTC 秒），也是每個測試固定時鐘的起點
CREATED_AT = 1_000
# 任務文件的 expires_at（UTC 秒）：建立時間再加 300 秒；現在時間到達（含）這個值，處理中的任務就算逾期。
# 一般任務與 AI 任務共用這個值，AI 任務的 expires_at 是整數
EXPIRES_AT = 1_300
# 「期限還有 10 秒」的測試所固定的現在時間（UTC 秒）
TEN_SECONDS_BEFORE_DEADLINE = EXPIRES_AT - 10
# 「期限已經過了」的測試所固定的現在時間（UTC 秒）：比 expires_at 晚 100 秒
PAST_DEADLINE = 1_400
# 上面那個時間點的逾時結果 elapsed_time（秒）：現在時間減去 created_at
PAST_DEADLINE_ELAPSED = 400
# 已完成任務保存的兩個圖片網址
IMAGE_URLS = [
    "https://postfiles.pstatic.net/blog/a.jpg?type=w3840",
    "https://postfiles.pstatic.net/blog/b.jpg?type=w3840",
]
# 一般任務逾時被標成失敗時，寫進任務結果的錯誤訊息
TIMEOUT_ERROR = "照片擷取逾時，請重新提交文章。"
# 逾期收斂的條件寫入最多嘗試的次數
CONFLICT_WRITE_ATTEMPTS = 3
# get_packageable 在條件寫入連續被搶先之後，為了回報已保存的狀態而重讀任務文件，這是任務文件的第幾次讀取：
# 第 1 次是第一次讀取，第 2 到 4 次是每次被搶先後的重讀，第 5 次是三次都被搶先後的最後一次重讀，第 6 次才是回報用的重讀
STATUS_REREAD_NUMBER = 6

# 錯誤訊息：找不到指定的任務
NOT_FOUND_MESSAGE = "任務不存在"
# 錯誤訊息：任務還不能打包
NOT_READY_MESSAGE = "任務尚未完成或已失敗，不能打包"
# 錯誤訊息：任務的 AI 欄位格式錯誤
MALFORMED_MESSAGE = "任務資料格式錯誤"
# 錯誤訊息：逾期收斂的寫入一直被搶先，請稍後重試
UNAVAILABLE_MESSAGE = "任務狀態更新發生競爭，請稍後重試。"
# 錯誤訊息：內部請求無法辨識
BAD_REQUEST_MESSAGE = "無法辨識的任務服務請求"


def job_key(job_id: str) -> str:
    """回傳任務文件在 S3 的位置"""
    return f"jobs/{job_id}/{job_id}_results.json"


def request_event(op: str, job_id: str = JOB_ID) -> dict:
    """組出任務服務的請求事件"""
    return {"op": op, "job_id": job_id}


def completed_result() -> dict:
    """組出已完成任務保存的擷取結果：2 個圖片網址"""
    return {
        "total_images": len(IMAGE_URLS),
        "successful_downloads": len(IMAGE_URLS),
        "failure_downloads": 0,
        "image_urls": list(IMAGE_URLS),
        "errors": [],
        "elapsed_time": 0.5,
    }


def failed_result() -> dict:
    """組出已失敗任務保存的結果：沒有圖片，帶一句錯誤訊息"""
    return {
        "total_images": 0,
        "successful_downloads": 0,
        "failure_downloads": 0,
        "image_urls": [],
        "errors": ["AI 解析失敗，請重新提交文章。"],
        "elapsed_time": 3.0,
    }


def timeout_result(elapsed_time: int) -> dict:
    """組出一般任務逾時被標成失敗時保存的逾時結果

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
    job_id: str = JOB_ID,
    status: Any = "processing",
    result: dict | None = None,
) -> dict:
    """組出事先放進 S3 的一般任務文件（沒有 parser 欄位）

    Args:
        job_id: 任務 ID
        status: 任務狀態，預設是處理中；可以放字串以外的值，模擬被寫壞的任務文件
        result: 任務結果，預設是還沒有結果
    """
    return {
        "job_id": job_id,
        "status": status,
        "blog_url": BLOG_URL,
        "result": result,
        "created_at": CREATED_AT,
        "expires_at": EXPIRES_AT,
    }


def build_ai_job(
    *,
    status: Any = "processing",
    expires_at: Any = EXPIRES_AT,
    result: dict | None = None,
) -> dict:
    """組出事先放進 S3 的 AI 任務文件（parser 是 ai，帶 AI 任務才有的欄位）

    Args:
        status: 任務狀態，預設是處理中
        expires_at: 期限；可以放整數以外的值，模擬格式錯誤的任務文件
        result: 任務結果，預設是還沒有結果
    """
    return {
        "job_id": JOB_ID,
        "status": status,
        "blog_url": BLOG_URL,
        "result": result,
        "created_at": CREATED_AT,
        "parser": "ai",
        "expires_at": expires_at,
        "dispatch_confirmed_at": None,
        "worker_claimed_at": None,
    }


def settled_job(job: dict, now: int, elapsed_time: int) -> dict:
    """依逾期的任務組出收斂之後應該保存的文件：狀態改成失敗、帶逾時結果、updated_at 是現在時間，其他欄位保留

    Args:
        job: 收斂之前保存的任務文件
        now: 收斂時的現在時間（UTC 秒）
        elapsed_time: 逾時結果裡的 elapsed_time（秒）
    """
    return {**job, "status": "failed", "updated_at": now, "result": timeout_result(elapsed_time)}


def error_result(code: str, message: str, *, retryable: bool = False, **extra: Any) -> dict:
    """組出規則失敗時預期的回傳值

    Args:
        code: 錯誤代號
        message: 錯誤訊息
        retryable: 預期的可否重試，只有 unavailable 是 True
        **extra: 這個錯誤代號才有的額外欄位（not_ready 的 status 與 is_ai）
    """
    return {"ok": False, "error": {"code": code, "message": message, "retryable": retryable, **extra}}


@dataclass(frozen=True)
class SuccessCase:
    """範例表「Successful job service requests」的一列：事先保存的任務、操作與預期的結果"""

    # 子測試名稱
    name: str
    # 事先保存的任務文件
    stored_job: dict
    # 要送出的操作，get 或 get_packageable
    op: str
    # 這一列固定的現在時間（UTC 秒）
    now: int
    # 預期回傳的任務文件
    returned_job: dict
    # 預期回傳的任務文件裡 parser 欄位的值；一般任務沒有這個欄位，所以是 None
    parser: str | None
    # 這次請求會不會把逾期的任務收斂成失敗並寫回；會的話，保存的任務之後等於 returned_job，否則維持原樣
    settles: bool


@dataclass(frozen=True)
class ErrorCase:
    """範例表「Error codes」的一列（不含需要安排競爭的最後一列）：事先保存的狀態、操作與預期的結果"""

    # 子測試名稱
    name: str
    # 事先保存的任務文件；None 代表 S3 裡沒有這個任務
    stored_job: dict | None
    # 要送出的操作，get 或 get_packageable
    op: str
    # 請求帶的任務 ID
    job_id: str
    # 這一列固定的現在時間（UTC 秒）
    now: int
    # 預期的完整回傳值
    expected: dict
    # 保存的任務之後：被收斂寫回的內容；None 代表維持原樣（原本就沒有任務時，就是仍然沒有任務）
    settled: dict | None


# 範例表用的任務：已完成的一般任務，保存 2 個圖片網址
COMPLETED_REGULAR_JOB = build_regular_job(status="completed", result=completed_result())
# 範例表用的任務：已完成的 AI 任務，保存 2 個圖片網址
COMPLETED_AI_JOB = build_ai_job(status="completed", result=completed_result())
# 範例表用的任務：處理中的一般任務，期限是 EXPIRES_AT；現在時間離期限 10 秒時還沒逾期，過了期限就逾期
PROCESSING_REGULAR_JOB = build_regular_job()

# 範例表「Successful job service requests」的全部四列，順序與 spec 相同
SUCCESS_CASES = (
    SuccessCase(
        name="completed_regular_job_for_get_packageable",
        stored_job=COMPLETED_REGULAR_JOB,
        op="get_packageable",
        now=PAST_DEADLINE,
        returned_job=COMPLETED_REGULAR_JOB,
        parser=None,
        settles=False,
    ),
    SuccessCase(
        name="completed_ai_job_for_get_packageable",
        stored_job=COMPLETED_AI_JOB,
        op="get_packageable",
        now=PAST_DEADLINE,
        returned_job=COMPLETED_AI_JOB,
        parser="ai",
        settles=False,
    ),
    SuccessCase(
        name="processing_regular_job_with_deadline_ahead_for_get",
        stored_job=PROCESSING_REGULAR_JOB,
        op="get",
        now=TEN_SECONDS_BEFORE_DEADLINE,
        returned_job=PROCESSING_REGULAR_JOB,
        parser=None,
        settles=False,
    ),
    SuccessCase(
        name="processing_regular_job_past_deadline_for_get",
        stored_job=PROCESSING_REGULAR_JOB,
        op="get",
        now=PAST_DEADLINE,
        returned_job=settled_job(PROCESSING_REGULAR_JOB, PAST_DEADLINE, PAST_DEADLINE_ELAPSED),
        parser=None,
        settles=True,
    ),
)

# 範例表「Error codes」除了「持續競爭」那一列以外的八列，順序與 spec 相同
ERROR_CASES = (
    ErrorCase(
        name="get_for_missing_job",
        stored_job=None,
        op="get",
        job_id=MISSING_JOB_ID,
        now=CREATED_AT,
        expected=error_result("not_found", NOT_FOUND_MESSAGE),
        settled=None,
    ),
    ErrorCase(
        name="get_packageable_for_missing_job",
        stored_job=None,
        op="get_packageable",
        job_id=MISSING_JOB_ID,
        now=CREATED_AT,
        expected=error_result("not_found", NOT_FOUND_MESSAGE),
        settled=None,
    ),
    ErrorCase(
        name="get_packageable_for_processing_regular_job_with_deadline_ahead",
        stored_job=PROCESSING_REGULAR_JOB,
        op="get_packageable",
        job_id=JOB_ID,
        now=TEN_SECONDS_BEFORE_DEADLINE,
        expected=error_result("not_ready", NOT_READY_MESSAGE, status="processing", is_ai=False),
        settled=None,
    ),
    ErrorCase(
        name="get_packageable_for_failed_ai_job",
        stored_job=build_ai_job(status="failed", result=failed_result()),
        op="get_packageable",
        job_id=JOB_ID,
        now=PAST_DEADLINE,
        expected=error_result("not_ready", NOT_READY_MESSAGE, status="failed", is_ai=True),
        settled=None,
    ),
    ErrorCase(
        name="get_packageable_for_processing_regular_job_past_deadline",
        stored_job=PROCESSING_REGULAR_JOB,
        op="get_packageable",
        job_id=JOB_ID,
        now=PAST_DEADLINE,
        expected=error_result("not_ready", NOT_READY_MESSAGE, status="failed", is_ai=False),
        settled=settled_job(PROCESSING_REGULAR_JOB, PAST_DEADLINE, PAST_DEADLINE_ELAPSED),
    ),
    ErrorCase(
        name="get_packageable_for_regular_job_whose_status_is_not_a_string",
        stored_job=build_regular_job(status=42),
        op="get_packageable",
        job_id=JOB_ID,
        now=PAST_DEADLINE,
        expected=error_result("not_ready", NOT_READY_MESSAGE, status=None, is_ai=False),
        settled=None,
    ),
    ErrorCase(
        name="get_for_processing_ai_job_with_unreadable_expires_at",
        stored_job=build_ai_job(expires_at="soon"),
        op="get",
        job_id=JOB_ID,
        now=PAST_DEADLINE,
        expected=error_result("malformed", MALFORMED_MESSAGE),
        settled=None,
    ),
    ErrorCase(
        name="get_packageable_for_processing_ai_job_with_unreadable_expires_at",
        stored_job=build_ai_job(expires_at="soon"),
        op="get_packageable",
        job_id=JOB_ID,
        now=PAST_DEADLINE,
        expected=error_result("malformed", MALFORMED_MESSAGE),
        settled=None,
    ),
)


@dataclass(frozen=True)
class ConflictCase:
    """get_packageable 的條件寫入連續被搶先時的一種情況：任務種類，以及回報用的重讀看到什麼"""

    # 子測試名稱
    name: str
    # 事先保存的逾期處理中任務文件
    stored_job: dict
    # 回報用的重讀（第 6 次讀取）之前，其他寫入者又改掉的欄位；空的代表任務仍維持被搶先時的樣子（處理中）
    reread_fields: dict
    # 預期 not_ready 帶的 status：重讀之後已保存的狀態
    expected_status: str
    # 預期 not_ready 帶的 is_ai
    expected_is_ai: bool


# get_packageable 持續被搶先的三種情況：AI 任務與一般任務重讀時仍在處理中，以及重讀時別人已經把任務標成失敗
CONFLICT_CASES = (
    ConflictCase(
        name="ai_job_still_processing",
        stored_job=build_ai_job(),
        reread_fields={},
        expected_status="processing",
        expected_is_ai=True,
    ),
    ConflictCase(
        name="regular_job_still_processing",
        stored_job=build_regular_job(),
        reread_fields={},
        expected_status="processing",
        expected_is_ai=False,
    ),
    ConflictCase(
        name="ai_job_failed_by_another_writer",
        stored_job=build_ai_job(),
        reread_fields={"status": "failed", "result": failed_result()},
        expected_status="failed",
        expected_is_ai=True,
    ),
)


class JobServiceTestCase(unittest.TestCase):
    """各組測試共用的準備與檢查：固定時鐘、任務服務自己的 context、呼叫入口的方法，以及保存結果的斷言"""

    def setUp(self):
        """固定時間在任務建立的時間，並準備任務服務自己的 Lambda context；需要調整現在時間時，用 self.clock"""
        self.clock = freeze_time(self, CREATED_AT)
        # 任務服務自己的 Lambda context：函式名稱與 ARN 都和照片函式、打包服務不同
        self.context = job_service_context()

    def call_job_service(self, event: Any) -> Any:
        """把事件交給任務服務的入口，回傳經過 JSON 來回的結果，也就是呼叫端實際收到的內容

        回傳值如果不能序列化成 JSON（例如帶了列舉以外的物件），json.dumps 會拋出例外，測試就失敗。

        Args:
            event: 要交給入口的事件，可以是任何 JSON 值
        """
        result = job_service_app.lambda_handler(event, self.context)
        return json.loads(json.dumps(result))

    def assert_error_result(self, result: Any, expected: dict):
        """檢查回傳值和預期完全相同，連型別都相同

        先比對 dict，再比對排序後序列化的文字：布林被寫成數字 0 或 1 時，dict 比對看不出來，序列化的文字會不同。

        Args:
            result: 入口回傳、經過 JSON 來回的結果
            expected: 預期的回傳值
        """
        self.assertEqual(result, expected)
        self.assertEqual(json.dumps(result, sort_keys=True), json.dumps(expected, sort_keys=True))

    def assert_stored_job_afterwards(
        self, backend: Backend, job_id: str, stored_job: dict | None, etag: str | None, settled: dict | None
    ):
        """檢查保存的任務之後的樣子：維持原樣，或只被收斂寫回一次

        Args:
            backend: 接上替身的後端
            job_id: 任務 ID
            stored_job: 事先保存的任務文件；None 代表原本就沒有這個任務
            etag: 事先保存的任務文件的 ETag，條件寫入的 IfMatch 應該等於它；原本就沒有任務時是 None
            settled: 被收斂寫回的內容；None 代表任務維持原樣，不該有任何寫入
        """
        key = job_key(job_id)
        if stored_job is None:
            self.assertEqual(backend.s3.keys(), [], "原本沒有任務，之後也不該有任何物件")
        elif settled is None:
            self.assertEqual(backend.s3.read_json(key), stored_job, "任務應該維持原樣")
        else:
            self.assertEqual(backend.s3.read_json(key), settled, "任務應該被收斂成失敗並帶逾時結果")

        if settled is None:
            self.assertEqual(backend.s3.calls_to("put_object"), [], "不該有任何 put_object")
            self.assertEqual(backend.s3.written_keys(), [])
        else:
            writes = backend.s3.calls_to("put_object", key)
            self.assertEqual([call.params.get("IfMatch") for call in writes], [etag], "只該寫一次，帶讀取時的 ETag")
            self.assertEqual(writes[0].json_body(), settled)
            self.assertEqual(backend.s3.written_keys(), [key])

    def assert_no_lambda_calls(self, backend: Backend):
        """檢查任務服務沒有呼叫任何 Lambda 函式：沒有非同步呼叫（派送 worker），也沒有同步呼叫"""
        self.assertEqual(backend.lambda_client.invocations, [])
        self.assertEqual(backend.lambda_client.sync_invocations, [])

    def lose_every_settlement_write(
        self, backend: Backend, job: dict, *, reread_fields: dict | None = None
    ) -> list[str]:
        """讓逾期收斂的條件寫入每次都被其他寫入者搶先，回傳每次條件寫入帶的 ETag（依嘗試順序）

        每次對任務文件的條件寫入之前，先把文件改寫一次（內容仍是逾期的處理中，只是多了 updated_at，ETag 換了），
        條件寫入就因為 ETag 不符而失敗。reread_fields 不是空的時候，第 STATUS_REREAD_NUMBER 次讀取任務文件之前，
        再把這些欄位蓋到文件上，模擬別的寫入者在這之間改了任務。

        Args:
            backend: 接上替身的後端；任務文件要已經放進 S3
            job: 事先保存的逾期處理中任務文件
            reread_fields: 回報用的重讀之前要蓋上去的欄位；None 或空的代表不再改動
        """
        key = job_key(JOB_ID)
        attempted_etags: list[str] = []
        job_reads = 0

        def race_on_every_conditional_write(s3, operation, target_key, params, _call_number):
            """每次對任務文件的條件寫入之前改寫文件；指定的那次讀取之前，換成其他寫入者留下的內容"""
            nonlocal job_reads
            if target_key != key:
                return
            if operation == "get_object":
                job_reads += 1
                if job_reads == STATUS_REREAD_NUMBER and reread_fields:
                    s3.seed_json(key, {**job, **reread_fields})
            elif operation == "put_object" and params.get("IfMatch") is not None:
                attempted_etags.append(params["IfMatch"])
                s3.seed_json(key, {**job, "updated_at": CREATED_AT + len(attempted_etags)})

        backend.s3.before_operation = race_on_every_conditional_write
        return attempted_etags


class ReturnJobTest(JobServiceTestCase):
    """成功的請求：回傳收斂之後保存的任務文件（spec 的 Scenario：Return a job from the job service）"""

    # spectra-scenario: backend-job-service / Return a job from the job service
    # spectra-scenario: backend-job-service / Return a job from the job service / Successful job service requests
    def test_return_the_job_from_the_job_service(self):
        """範例表每一列各用一個全新的後端：回傳 ok 與任務文件，逾期的處理中任務被收斂成失敗，其餘任務原樣回傳而且沒有寫入"""
        for case in SUCCESS_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                etag = backend.s3.seed_json(job_key(JOB_ID), case.stored_job)
                self.clock.set(case.now)

                result = self.call_job_service(request_event(case.op))

                self.assertEqual(result, {"ok": True, "job": case.returned_job})
                self.assertEqual(result["job"].get("parser"), case.parser)
                self.assert_stored_job_afterwards(
                    backend, JOB_ID, case.stored_job, etag, case.returned_job if case.settles else None
                )
                self.assert_no_lambda_calls(backend)


class ErrorCodeTest(JobServiceTestCase):
    """規則失敗：回固定的錯誤代號與訊息，其他例外不攔截（spec 的 Scenario：Report a rule failure as an error code）"""

    def test_give_every_error_code_one_message_and_retry_rule(self):
        """每個錯誤代號在對照表裡都剛好有一列，而且只有 unavailable 可以重試

        錯誤回傳的訊息與 retryable 都依代號查 jobs.api 的對照表；之後新增代號卻忘了補表時，這個測試會先失敗，
        不必等到某個請求真的回這個代號、查表時才拋出 KeyError。各代號的訊息文字由上面的範例表逐列比對。
        """
        self.assertEqual(set(job_api._ERROR_DETAILS), set(JobServiceErrorCode), "每個錯誤代號都要在對照表裡有一列")
        retryable_codes = {code for code, detail in job_api._ERROR_DETAILS.items() if detail.retryable}
        self.assertEqual(retryable_codes, {JobServiceErrorCode.UNAVAILABLE}, "只有 unavailable 可以標成可以重試")

    # spectra-scenario: backend-job-service / Report a rule failure as an error code
    # spectra-scenario: backend-job-service / Report a rule failure as an error code / Error codes
    def test_report_a_rule_failure_as_an_error_code(self):
        """範例表前八列各用一個全新的後端：回預期的錯誤代號、訊息、可否重試與額外欄位，保存的任務之後如表所列"""
        for case in ERROR_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                etag = None
                if case.stored_job is not None:
                    etag = backend.s3.seed_json(job_key(case.job_id), case.stored_job)
                self.clock.set(case.now)

                result = self.call_job_service(request_event(case.op, case.job_id))

                self.assert_error_result(result, case.expected)
                self.assert_stored_job_afterwards(backend, case.job_id, case.stored_job, etag, case.settled)
                self.assert_no_lambda_calls(backend)

    # spectra-scenario: backend-job-service / Report a rule failure as an error code
    # spectra-scenario: backend-job-service / Report a rule failure as an error code / Error codes
    def test_ask_client_to_retry_when_settlement_keeps_conflicting(self):
        """逾期的處理中 AI 任務，每次條件寫入之前其他寫入者都先改過任務文件（仍是處理中且逾期）：
        嘗試 3 次後 get 回可重試的 unavailable，任務文件仍是處理中
        """
        backend = install_backend_fakes(self)
        key = job_key(JOB_ID)
        expired_job = build_ai_job()
        etag = backend.s3.seed_json(key, expired_job)
        attempted_etags = self.lose_every_settlement_write(backend, expired_job)
        self.clock.set(EXPIRES_AT)

        result = self.call_job_service(request_event("get"))

        self.assert_error_result(result, error_result("unavailable", UNAVAILABLE_MESSAGE, retryable=True))
        # 剛好嘗試 3 次，第一次帶讀取時的 ETag，之後每次都帶重讀時拿到的新 ETag，沒有第 4 次
        self.assertEqual(len(attempted_etags), CONFLICT_WRITE_ATTEMPTS)
        self.assertEqual(attempted_etags[0], etag)
        self.assertEqual(len(set(attempted_etags)), CONFLICT_WRITE_ATTEMPTS)
        self.assertEqual(len(backend.s3.calls_to("put_object", key)), CONFLICT_WRITE_ATTEMPTS)
        stored_job = backend.s3.read_json(key)
        self.assertEqual(stored_job["status"], "processing")
        self.assertIsNone(stored_job["result"])
        self.assert_no_lambda_calls(backend)

    # spectra-scenario: backend-job-service / Report a rule failure as an error code
    def test_report_stored_status_when_settlement_keeps_conflicting_for_get_packageable(self):
        """get_packageable 的條件寫入連續被搶先 3 次：重讀一次已保存的任務，回 not_ready 帶重讀到的狀態，不回 unavailable

        三種情況各用一個全新的後端：AI 任務與一般任務重讀時仍在處理中，以及重讀之前別人已經把任務標成失敗；
        最後一種能分出「真的重讀了」和「沿用先前讀到的處理中」。
        """
        for case in CONFLICT_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                key = job_key(JOB_ID)
                etag = backend.s3.seed_json(key, case.stored_job)
                attempted_etags = self.lose_every_settlement_write(
                    backend, case.stored_job, reread_fields=case.reread_fields
                )
                self.clock.set(EXPIRES_AT)

                result = self.call_job_service(request_event("get_packageable"))

                expected = error_result(
                    "not_ready", NOT_READY_MESSAGE, status=case.expected_status, is_ai=case.expected_is_ai
                )
                self.assert_error_result(result, expected)
                # 剛好嘗試 3 次寫入；任務文件共讀 6 次，最後一次就是回報用的那次重讀
                self.assertEqual(len(attempted_etags), CONFLICT_WRITE_ATTEMPTS)
                self.assertEqual(attempted_etags[0], etag)
                self.assertEqual(len(backend.s3.calls_to("put_object", key)), CONFLICT_WRITE_ATTEMPTS)
                self.assertEqual(len(backend.s3.calls_to("get_object", key)), STATUS_REREAD_NUMBER)
                self.assertEqual(backend.s3.read_json(key)["status"], case.expected_status)
                self.assert_no_lambda_calls(backend)

    def test_do_not_catch_unexpected_errors(self):
        """規則以外的錯誤（例如 S3 的 AccessDenied）不攔截，原樣往外拋，讓這次呼叫以函式錯誤結束"""
        for op in ("get", "get_packageable"):
            with self.subTest(op=op):
                backend = install_backend_fakes(self)
                backend.s3.fail("get_object", job_key(JOB_ID), "AccessDenied", 403)

                with self.assertRaises(ClientError) as raised:
                    job_service_app.lambda_handler(request_event(op), self.context)

                self.assertEqual(raised.exception.response["Error"]["Code"], "AccessDenied")
                self.assertEqual(backend.s3.written_keys(), [])
                self.assert_no_lambda_calls(backend)


# 範例表「Unrecognized requests」的全部七列，順序與 spec 相同
UNRECOGNIZED_EVENTS = (
    ("empty_object", {}),
    ("string_instead_of_object", "get"),
    ("unknown_op", {"op": "create", "job_id": OTHER_JOB_ID}),
    ("get_without_job_id", {"op": "get"}),
    ("get_packageable_with_empty_job_id", {"op": "get_packageable", "job_id": ""}),
    ("get_with_numeric_job_id", {"op": "get", "job_id": 42}),
    ("worker_event", {"_async_worker": True, "_worker_type": "photos", "job_id": OTHER_JOB_ID}),
)

# 補充的無法辨識請求：事件不是物件（null、清單、數字、布林），op 缺少、是 null、大小寫不同、空字串，
# 或是不能當字典鍵的清單與物件、數字與布林，任務 ID 缺少或是 null、布林、零、浮點數、清單、物件，
# 以及 get_packageable 缺少任務 ID、帶了別的欄位名稱
EXTRA_UNRECOGNIZED_EVENTS = (
    ("null_event", None),
    ("list_event", [{"op": "get", "job_id": OTHER_JOB_ID}]),
    ("number_event", 42),
    ("true_event", True),
    ("null_op", {"op": None, "job_id": OTHER_JOB_ID}),
    ("missing_op", {"job_id": OTHER_JOB_ID}),
    ("op_in_other_case", {"op": "GET", "job_id": OTHER_JOB_ID}),
    ("empty_op", {"op": "", "job_id": OTHER_JOB_ID}),
    ("list_op", {"op": ["get"], "job_id": OTHER_JOB_ID}),
    ("object_op", {"op": {"name": "get"}, "job_id": OTHER_JOB_ID}),
    ("numeric_op", {"op": 1, "job_id": OTHER_JOB_ID}),
    ("true_op", {"op": True, "job_id": OTHER_JOB_ID}),
    ("null_job_id", {"op": "get", "job_id": None}),
    ("true_job_id", {"op": "get", "job_id": True}),
    ("zero_job_id", {"op": "get", "job_id": 0}),
    ("float_job_id", {"op": "get", "job_id": 1.5}),
    ("list_job_id", {"op": "get", "job_id": [OTHER_JOB_ID]}),
    ("object_job_id", {"op": "get", "job_id": {"id": OTHER_JOB_ID}}),
    ("get_packageable_without_job_id", {"op": "get_packageable"}),
    ("get_packageable_with_null_job_id", {"op": "get_packageable", "job_id": None}),
    ("get_packageable_with_numeric_job_id", {"op": "get_packageable", "job_id": 42}),
    ("get_packageable_with_package_id_only", {"op": "get_packageable", "package_id": OTHER_JOB_ID}),
)


class UnrecognizedRequestsTest(JobServiceTestCase):
    """無法辨識的請求回 bad_request，而且不碰 S3 與 Lambda（spec 的 Scenario：Reject an unrecognized request）"""

    def assert_bad_request(self, event: Any):
        """檢查這個事件回 bad_request：S3 完全沒有被呼叫，沒有呼叫任何 Lambda，已保存的任務也沒有改動

        S3 裡事先放了一個已完成的任務 j1，事件如果被誤判成可辨識，就會讀到它而回傳成功結果。
        """
        backend = install_backend_fakes(self)
        other_job = build_regular_job(job_id=OTHER_JOB_ID, status="completed", result=completed_result())
        backend.s3.seed_json(job_key(OTHER_JOB_ID), other_job)

        result = self.call_job_service(event)

        self.assert_error_result(result, error_result("bad_request", BAD_REQUEST_MESSAGE))
        self.assertEqual(backend.s3.calls, [])
        self.assert_no_lambda_calls(backend)
        self.assertEqual(backend.s3.read_json(job_key(OTHER_JOB_ID)), other_job)

    # spectra-scenario: backend-job-service / Reject an unrecognized request
    # spectra-scenario: backend-job-service / Reject an unrecognized request / Unrecognized requests
    def test_reject_the_unrecognized_requests_in_the_spec(self):
        """spec 範例表的七種請求都回 bad_request，沒有任何 S3 呼叫，也沒有 Lambda 呼叫"""
        for case_name, event in UNRECOGNIZED_EVENTS:
            with self.subTest(case_name=case_name):
                self.assert_bad_request(event)

    # spectra-scenario: backend-job-service / Reject an unrecognized request
    # spectra-scenario: backend-job-service / Reject an unrecognized request / Unrecognized requests
    def test_reject_other_malformed_requests(self):
        """補充的格式錯誤請求（不是物件、op 或任務 ID 的型別與內容不對）一律回 bad_request，不拋出例外"""
        for case_name, event in EXTRA_UNRECOGNIZED_EVENTS:
            with self.subTest(case_name=case_name):
                self.assert_bad_request(event)


@dataclass(frozen=True)
class NotReadyCase:
    """客戶端把 not_ready 還原成 JobNotReadyError 的一種情況：事先保存的任務、現在時間，以及預期還原出的欄位"""

    # 子測試名稱
    name: str
    # 事先保存的任務文件
    stored_job: dict
    # 這一種情況固定的現在時間（UTC 秒）
    now: int
    # 預期 JobNotReadyError 的 status：任務服務回報的已保存狀態，狀態不是字串時是 None
    expected_status: str | None
    # 預期 JobNotReadyError 的 is_ai：AI 任務是 True，一般任務是 False
    expected_is_ai: bool


# 客戶端還原 not_ready 的四種情況：一般任務與 AI 任務各一個還在處理中，
# 已失敗的 AI 任務，以及逾期而被收斂成失敗的一般任務
NOT_READY_CASES = (
    NotReadyCase(
        name="regular_job_still_processing",
        stored_job=PROCESSING_REGULAR_JOB,
        now=TEN_SECONDS_BEFORE_DEADLINE,
        expected_status="processing",
        expected_is_ai=False,
    ),
    NotReadyCase(
        name="ai_job_still_processing",
        stored_job=build_ai_job(),
        now=TEN_SECONDS_BEFORE_DEADLINE,
        expected_status="processing",
        expected_is_ai=True,
    ),
    NotReadyCase(
        name="ai_job_failed",
        stored_job=build_ai_job(status="failed", result=failed_result()),
        now=PAST_DEADLINE,
        expected_status="failed",
        expected_is_ai=True,
    ),
    NotReadyCase(
        name="regular_job_settled_to_failed",
        stored_job=PROCESSING_REGULAR_JOB,
        now=PAST_DEADLINE,
        expected_status="failed",
        expected_is_ai=False,
    ),
)

# 狀態不是字串的任務：任務服務對 not_ready 回報 status 為 null，客戶端還原後 status 是 None；
# 一般任務是 spec 的範例，AI 任務是補充
NON_STRING_STATUS_CASES = (
    NotReadyCase(
        name="regular_job_whose_status_is_not_a_string",
        stored_job=build_regular_job(status=42),
        now=PAST_DEADLINE,
        expected_status=None,
        expected_is_ai=False,
    ),
    NotReadyCase(
        name="ai_job_whose_status_is_not_a_string",
        stored_job=build_ai_job(status=42),
        now=PAST_DEADLINE,
        expected_status=None,
        expected_is_ai=True,
    ),
)

# 客戶端不該接受的任務服務結果：每一列是（子測試名稱, 任務服務回的 JSON 物件）。
# 前四列是形狀正確的失敗，但錯誤代號客戶端不認得；
# 其餘各列是形狀不對：ok 不是布林、成功卻沒有 job 物件、失敗卻沒有 error 物件、
# code 或 message 不是字串，以及 not_ready 的 status 不是字串或 null、is_ai 不是布林
UNACCEPTABLE_RESULTS = (
    ("code_bad_request", error_result("bad_request", BAD_REQUEST_MESSAGE)),
    ("code_unavailable", error_result("unavailable", UNAVAILABLE_MESSAGE, retryable=True)),
    ("code_unknown", error_result("exploded", "boom")),
    ("code_in_another_case", error_result("NOT_FOUND", NOT_FOUND_MESSAGE)),
    ("ok_is_the_string_true", {"ok": "true", "job": COMPLETED_REGULAR_JOB}),
    ("ok_is_the_number_one", {"ok": 1, "job": COMPLETED_REGULAR_JOB}),
    ("ok_is_the_number_zero", {"ok": 0, "error": {"code": "not_found", "message": NOT_FOUND_MESSAGE}}),
    ("ok_is_null", {"ok": None, "job": COMPLETED_REGULAR_JOB}),
    ("ok_is_missing", {"job": COMPLETED_REGULAR_JOB}),
    ("success_without_job", {"ok": True}),
    ("success_with_null_job", {"ok": True, "job": None}),
    ("success_with_a_list_as_job", {"ok": True, "job": [COMPLETED_REGULAR_JOB]}),
    ("success_with_a_string_as_job", {"ok": True, "job": JOB_ID}),
    ("failure_without_error", {"ok": False}),
    ("failure_with_null_error", {"ok": False, "error": None}),
    ("failure_with_a_string_as_error", {"ok": False, "error": NOT_FOUND_MESSAGE}),
    ("failure_with_a_list_as_error", {"ok": False, "error": [{"code": "not_found", "message": NOT_FOUND_MESSAGE}]}),
    ("code_is_missing", {"ok": False, "error": {"message": NOT_FOUND_MESSAGE, "retryable": False}}),
    ("code_is_a_number", {"ok": False, "error": {"code": 404, "message": NOT_FOUND_MESSAGE, "retryable": False}}),
    ("message_is_missing", {"ok": False, "error": {"code": "not_found", "retryable": False}}),
    ("message_is_null", {"ok": False, "error": {"code": "not_found", "message": None, "retryable": False}}),
    ("message_is_a_number", {"ok": False, "error": {"code": "not_found", "message": 404, "retryable": False}}),
    ("not_ready_status_is_a_number", error_result("not_ready", NOT_READY_MESSAGE, status=42, is_ai=False)),
    ("not_ready_status_is_a_boolean", error_result("not_ready", NOT_READY_MESSAGE, status=True, is_ai=False)),
    ("not_ready_status_is_a_list", error_result("not_ready", NOT_READY_MESSAGE, status=["failed"], is_ai=False)),
    ("not_ready_status_is_missing", error_result("not_ready", NOT_READY_MESSAGE, is_ai=False)),
    ("not_ready_is_ai_is_missing", error_result("not_ready", NOT_READY_MESSAGE, status="processing")),
    ("not_ready_is_ai_is_null", error_result("not_ready", NOT_READY_MESSAGE, status="processing", is_ai=None)),
    ("not_ready_is_ai_is_a_string", error_result("not_ready", NOT_READY_MESSAGE, status="failed", is_ai="false")),
    ("not_ready_is_ai_is_zero", error_result("not_ready", NOT_READY_MESSAGE, status="failed", is_ai=0)),
    ("not_ready_is_ai_is_one", error_result("not_ready", NOT_READY_MESSAGE, status="failed", is_ai=1)),
)

# 客戶端不認得的錯誤代號與訊息：錯誤訊息要帶出它們，查日誌時才知道任務服務回了什麼
UNRECOGNIZED_CODES = (
    ("bad_request", BAD_REQUEST_MESSAGE),
    ("unavailable", UNAVAILABLE_MESSAGE),
    ("exploded", "boom"),
)

# 任務服務回傳的內容不是 JSON 物件：位元組直接交給客戶端，由 workers.invoke_sync 判斷
NOT_A_JSON_OBJECT_CONTENTS = (b"[]", b"not json", b"null")


class JobServiceClientTest(JobServiceTestCase):
    """客戶端（jobs.client.get_packageable）經 Lambda 替身真的執行任務服務的入口：結果還原成例外，形狀不對就大聲失敗"""

    def assert_single_job_service_call(self, backend: Backend, *, job_id: str = JOB_ID, outcome: str = SYNC_RETURNED):
        """檢查客戶端只同步呼叫了任務服務一次（沒有重試），送出的是 get_packageable，而且沒有派送任何非同步呼叫

        Args:
            backend: 接上替身的後端
            job_id: 預期事件帶的任務 ID
            outcome: 預期這次同步呼叫的處理狀態，是 flow_fakes 的 SYNC_ 開頭常數之一；預設是處理函式正常回傳
        """
        calls = backend.lambda_client.sync_invocations
        self.assertEqual(len(calls), 1, "客戶端只該同步呼叫任務服務一次，不重試")
        self.assertEqual(calls[0].function_name, JOB_SERVICE_FUNCTION_NAME)
        self.assertEqual(calls[0].payload, {"op": "get_packageable", "job_id": job_id})
        self.assertEqual(calls[0].outcome, outcome)
        self.assertEqual(backend.lambda_client.invocations, [], "客戶端不該派送任何非同步呼叫")

    def arrange_job_service_result(self, result: Any) -> Backend:
        """安裝替身，並安排下一次呼叫任務服務時直接回傳指定的結果（任務服務的入口不會執行，S3 不會被碰到）

        Args:
            result: 要當成任務服務回應內容的 JSON 值，會序列化成 UTF-8 的位元組

        Returns:
            安排好的後端
        """
        backend = install_backend_fakes(self)
        content = json.dumps(result, ensure_ascii=False).encode("utf-8")
        backend.lambda_client.respond_to_next_call_with(content, function_name=JOB_SERVICE_FUNCTION_NAME)
        return backend

    def test_return_the_job_of_a_completed_job(self):
        """已完成的一般任務與 AI 任務：回傳任務服務保存的任務文件，剛好同步呼叫一次，沒有寫入任何物件"""
        cases = (("completed_regular_job", COMPLETED_REGULAR_JOB), ("completed_ai_job", COMPLETED_AI_JOB))
        for case_name, stored_job in cases:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                backend.s3.seed_json(job_key(JOB_ID), stored_job)

                job = job_client.get_packageable(JOB_ID)

                self.assertEqual(job, stored_job)
                self.assert_single_job_service_call(backend)
                self.assertEqual(backend.s3.calls_to("put_object"), [])

    def test_restore_not_found_as_a_job_not_found_error(self):
        """任務不存在：任務服務回 not_found，客戶端拋出 JobNotFoundError，訊息帶任務服務的訊息與任務 ID"""
        backend = install_backend_fakes(self)

        with self.assertRaises(JobNotFoundError) as raised:
            job_client.get_packageable(MISSING_JOB_ID)

        self.assertIn(NOT_FOUND_MESSAGE, str(raised.exception))
        self.assertIn(MISSING_JOB_ID, str(raised.exception))
        self.assert_single_job_service_call(backend, job_id=MISSING_JOB_ID)
        self.assertEqual(backend.s3.written_keys(), [])

    def test_restore_malformed_as_a_malformed_job_error(self):
        """AI 任務的期限欄位讀不懂：任務服務回 malformed，客戶端拋出 MalformedJobError，訊息帶任務服務的訊息與任務 ID"""
        backend = install_backend_fakes(self)
        stored_job = build_ai_job(expires_at="soon")
        backend.s3.seed_json(job_key(JOB_ID), stored_job)
        self.clock.set(PAST_DEADLINE)

        with self.assertRaises(MalformedJobError) as raised:
            job_client.get_packageable(JOB_ID)

        self.assertIn(MALFORMED_MESSAGE, str(raised.exception))
        self.assertIn(JOB_ID, str(raised.exception))
        self.assert_single_job_service_call(backend)
        self.assertEqual(backend.s3.read_json(job_key(JOB_ID)), stored_job)
        self.assertEqual(backend.s3.written_keys(), [])

    def test_restore_not_ready_with_the_stored_status_and_the_kind_of_job(self):
        """任務還不能打包：客戶端拋出 JobNotReadyError，status 是已保存的狀態，is_ai 區分 AI 任務與一般任務

        一般任務與 AI 任務各有處理中的情況，另外有已失敗的 AI 任務，以及逾期被收斂成失敗的一般任務。
        """
        for case in NOT_READY_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                backend.s3.seed_json(job_key(JOB_ID), case.stored_job)
                self.clock.set(case.now)

                with self.assertRaises(JobNotReadyError) as raised:
                    job_client.get_packageable(JOB_ID)

                self.assertEqual(raised.exception.status, case.expected_status)
                self.assertIs(raised.exception.is_ai, case.expected_is_ai)
                self.assert_single_job_service_call(backend)

    def test_restore_a_status_that_is_not_a_string_as_none(self):
        """任務文件的狀態不是字串：任務服務對 status 回 null，客戶端還原出的 JobNotReadyError 的 status 是 None"""
        for case in NON_STRING_STATUS_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                backend.s3.seed_json(job_key(JOB_ID), case.stored_job)
                self.clock.set(case.now)

                with self.assertRaises(JobNotReadyError) as raised:
                    job_client.get_packageable(JOB_ID)

                self.assertIsNone(raised.exception.status)
                self.assertIs(raised.exception.is_ai, case.expected_is_ai)
                self.assert_single_job_service_call(backend)
                self.assertEqual(backend.s3.read_json(job_key(JOB_ID)), case.stored_job)

    def test_raise_a_service_error_for_bad_request(self):
        """任務服務真的回了 bad_request（任務 ID 是空字串）：客戶端拋出 ServiceInvocationError，訊息帶代號與訊息

        任務服務在確認請求可以辨識之前不讀寫 S3，所以 S3 沒有被碰到。
        """
        backend = install_backend_fakes(self)

        with self.assertRaises(workers.ServiceInvocationError) as raised:
            job_client.get_packageable("")

        self.assertIn("bad_request", str(raised.exception))
        self.assertIn(BAD_REQUEST_MESSAGE, str(raised.exception))
        self.assert_single_job_service_call(backend, job_id="")
        self.assertEqual(backend.s3.calls, [])

    def test_raise_a_service_error_for_a_result_it_does_not_accept(self):
        """結果的形狀不對，或錯誤代號不認得：一律拋出 ServiceInvocationError，只呼叫一次，不猜測欄位也不當成成功

        每一列各用一個全新的後端，任務服務的入口沒有執行（結果是安排好的），所以 S3 完全沒有被碰到。
        """
        for case_name, result in UNACCEPTABLE_RESULTS:
            with self.subTest(case_name=case_name):
                backend = self.arrange_job_service_result(result)

                with self.assertRaises(workers.ServiceInvocationError):
                    job_client.get_packageable(JOB_ID)

                self.assert_single_job_service_call(backend, outcome=SYNC_ARRANGED_CONTENT)
                self.assertEqual(backend.s3.calls, [])

    def test_name_the_code_and_the_message_of_an_unrecognized_error(self):
        """錯誤代號不認得（包括 bad_request 與 unavailable）：ServiceInvocationError 的訊息帶代號與任務服務的訊息"""
        for code, message in UNRECOGNIZED_CODES:
            with self.subTest(code=code):
                self.arrange_job_service_result(error_result(code, message))

                with self.assertRaises(workers.ServiceInvocationError) as raised:
                    job_client.get_packageable(JOB_ID)

                self.assertIn(code, str(raised.exception))
                self.assertIn(message, str(raised.exception))

    def test_raise_a_service_error_when_the_content_is_not_a_json_object(self):
        """任務服務回傳的內容不是 JSON 物件：workers.invoke_sync 的 ServiceInvocationError 原樣往外拋，只呼叫一次"""
        for content in NOT_A_JSON_OBJECT_CONTENTS:
            with self.subTest(content=content):
                backend = install_backend_fakes(self)
                backend.lambda_client.respond_to_next_call_with(content, function_name=JOB_SERVICE_FUNCTION_NAME)

                with self.assertRaises(workers.ServiceInvocationError):
                    job_client.get_packageable(JOB_ID)

                self.assert_single_job_service_call(backend, outcome=SYNC_ARRANGED_CONTENT)

    def test_raise_a_runtime_error_when_the_function_name_is_not_set(self):
        """環境變數 JOB_SERVICE_FUNCTION_NAME 沒設定或是空字串：拋出 RuntimeError，不呼叫 Lambda

        連 Lambda client 都不建立（替身工廠沒有被要求過任何服務）。
        """
        for case_name, value in (("not_set", None), ("empty_string", "")):
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)

                with mock.patch.dict(os.environ):
                    if value is None:
                        del os.environ["JOB_SERVICE_FUNCTION_NAME"]
                    else:
                        os.environ["JOB_SERVICE_FUNCTION_NAME"] = value
                    with self.assertRaises(RuntimeError) as raised:
                        job_client.get_packageable(JOB_ID)

                self.assertIs(type(raised.exception), RuntimeError)
                self.assertIn("JOB_SERVICE_FUNCTION_NAME", str(raised.exception))
                self.assertEqual(backend.lambda_client.sync_invocations, [])
                self.assertEqual(backend.lambda_client.invocations, [])
                self.assertEqual(backend.aws.requested_services, [])
                self.assertEqual(backend.s3.calls, [])

    def test_wait_for_the_job_service_shorter_than_the_photo_function_waits_for_the_packaging_service(self):
        """客戶端等任務服務 15 秒，比照片函式等打包服務的 25 秒（invoke_sync 的預設讀取逾時）短

        內層先逾時，打包服務才會在建立打包之前就以函式錯誤結束，不會在照片函式回 500 之後還建立打包。
        """
        backend = install_backend_fakes(self)
        backend.s3.seed_json(job_key(JOB_ID), COMPLETED_REGULAR_JOB)

        with mock.patch.object(job_client, "invoke_sync", wraps=workers.invoke_sync) as invoke_sync:
            job_client.get_packageable(JOB_ID)

        invoke_sync.assert_called_once()
        read_timeout = invoke_sync.call_args.kwargs["read_timeout_seconds"]
        self.assertEqual(read_timeout, 15)
        self.assertLess(read_timeout, workers.invoke_sync.__kwdefaults__["read_timeout_seconds"])

    def test_read_the_function_name_on_every_call(self):
        """函式名稱每次呼叫才讀：換掉環境變數後，下一次呼叫就送到新的函式；還原之後又回到原本的任務服務"""
        other_function_name = "other-job-service"
        backend = install_backend_fakes(self)
        backend.lambda_client.register(other_function_name, lambda event: {"ok": True, "job": COMPLETED_REGULAR_JOB})

        with mock.patch.dict(os.environ, {"JOB_SERVICE_FUNCTION_NAME": other_function_name}):
            job = job_client.get_packageable(JOB_ID)
        with self.assertRaises(JobNotFoundError):
            job_client.get_packageable(JOB_ID)

        self.assertEqual(job, COMPLETED_REGULAR_JOB)
        called = [record.function_name for record in backend.lambda_client.sync_invocations]
        self.assertEqual(called, [other_function_name, JOB_SERVICE_FUNCTION_NAME])

    def test_pass_on_the_throttle_without_retrying(self):
        """任務服務被節流：workers.ServiceThrottledError 原樣往外拋，只呼叫一次，任務服務的入口沒有執行"""
        backend = install_backend_fakes(self)
        backend.s3.seed_json(job_key(JOB_ID), COMPLETED_REGULAR_JOB)
        backend.lambda_client.throttle_next_call(function_name=JOB_SERVICE_FUNCTION_NAME)

        with self.assertRaises(workers.ServiceThrottledError):
            job_client.get_packageable(JOB_ID)

        self.assert_single_job_service_call(backend, outcome=SYNC_THROTTLED)
        self.assertEqual(backend.s3.calls, [])

    def test_pass_on_a_function_error_without_retrying(self):
        """任務服務的處理函式拋出例外：Lambda 回 FunctionError，客戶端拋出 ServiceInvocationError，只呼叫一次"""
        backend = install_backend_fakes(self)
        error = RuntimeError("任務服務壞了")
        handler = mock.Mock(side_effect=error)
        backend.lambda_client.register(JOB_SERVICE_FUNCTION_NAME, handler)

        with self.assertRaises(workers.ServiceInvocationError):
            job_client.get_packageable(JOB_ID)

        self.assert_single_job_service_call(backend, outcome=SYNC_FUNCTION_ERROR)
        self.assertEqual(handler.call_count, 1)
        self.assertIs(backend.lambda_client.sync_invocations[0].error, error)

    def test_pass_on_an_unexpected_error_of_the_job_service_as_a_function_error(self):
        """任務服務讀任務時 S3 回 AccessDenied（入口不攔截）：這次呼叫以函式錯誤結束

        客戶端拋出 ServiceInvocationError，而且只呼叫一次。
        """
        backend = install_backend_fakes(self)
        backend.s3.fail("get_object", job_key(JOB_ID), "AccessDenied", 403)

        with self.assertRaises(workers.ServiceInvocationError):
            job_client.get_packageable(JOB_ID)

        self.assert_single_job_service_call(backend, outcome=SYNC_FUNCTION_ERROR)
        self.assertIsInstance(backend.lambda_client.sync_invocations[0].error, ClientError)
        self.assertEqual(backend.s3.written_keys(), [])


if __name__ == "__main__":
    unittest.main()
