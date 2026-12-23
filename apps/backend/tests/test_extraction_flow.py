"""Python 一般圖片擷取流程測試：只經由 Lambda 入口驗證 spec backend-photo-extraction 與 photo-jobs。

涵蓋四段流程：
- 提交：POST /api/photos 由 API Gateway 直接交給任務服務（請求帶 Idempotency-Key），由任務服務建立一般任務、派送擷取 worker，
  再回 HTTP 202。提交規則的測試各在別處：任務服務的請求檢查與拒絕在
  test_regular_job_submission.py，網址規則的案例在 test_blog_url.py 與共用案例檔。這裡只留提交之後的流程需要的部分：
  各種合格的網址寫法一路到擷取收到的網址，以及一個長度邊界（2049 位元組）
- 背景 worker：先向任務服務認領任務（認領不到就不擷取），擷取後以非同步的 complete 或 fail 把結果送給任務服務，
  最後請任務服務保存執行 log；認領不到、任務服務忙碌、結果不明、保存 log 失敗與送不出結果各有測試
- 網址檢查：worker 只開啟認領回來的任務的網址（事件帶的網址一律忽略），不合格的任務標成失敗
- 狀態查詢：任務服務的 GET /api/jobs/{job_id} 回報已保存的任務，讀取 S3 時的其他錯誤不會被誤報成「任務不存在」

S3、Lambda 與擷取都是記憶體替身，不會連到真正的 AWS，也不會啟動瀏覽器。任務服務在替身 Lambda 裡執行真正的入口：
claim 與 save_extraction_log 是同步呼叫，送出時就會執行；complete 與 fail 是非同步呼叫，只記錄，
要呼叫 Backend.run_dispatched_workers() 才會交給任務服務的入口，任務才會真的被寫入。
"""

import contextlib
import io
import json
import os
import unittest
from collections.abc import Callable
from dataclasses import dataclass
from unittest import mock

from botocore.exceptions import ClientError
from flow_fakes import (
    LAMBDA_REQUEST_ID,
    api_request,
    assert_lowercase_uuid_version_4,
    event_json_lines,
    expected_bucket_name,
    freeze_time,
    lambda_context,
    response_body,
)
from flow_wiring import EXTRACTION_FUNCTION_NAME, JOB_SERVICE_FUNCTION_NAME, Backend, Entry, install_backend_fakes

import jobs.api as jobs_api
from blog_url import normalize_blog_url
from jobs.errors import JobConflictError
from workers import ServiceCallFailure, ServiceInvocationError, ServiceThrottledError

# 測試用的部落格文章網址
BLOG_URL = "https://blog.naver.com/user/1"
# 提交任務時固定的時間（UTC 秒），任務文件的 created_at 應該等於它
SUBMIT_TIME = 1_700_000_000
# 背景 worker 執行時固定的時間（UTC 秒），任務文件的 updated_at 應該等於它，並且和 created_at 不同
WORKER_TIME = 1_700_000_100
# 事先保存的一般任務（parser 是 regular）從建立到期限的秒數：期限是建立時間加 300 秒（測試自己選的值）；
# 任務服務新建立的任務，期限是建立時間再加 480 秒（見 SUBMISSION_LIFETIME_SECONDS）
JOB_LIFETIME_SECONDS = 300
# 任務服務新建立的一般任務從建立到期限的秒數：建立時間再加 480 秒
SUBMISSION_LIFETIME_SECONDS = 480
# 提交時帶的 Idempotency-Key（小寫 UUID，版本 4、變體 8，與 spec 範例相同）：任務服務把它當成新任務的 job_id
SUBMISSION_KEY = "00000000-0000-4000-8000-000000000041"
# 任務進度路由的路由鍵：API Gateway 事件的 routeKey 就是這個值
JOB_ROUTE_KEY = "GET /api/jobs/{job_id}"
# 任務進度路由每個回應都要帶的快取標頭值：不快取，每次都要重新查詢
NO_STORE = "no-store"
# 擷取替身回報的兩個圖片網址
IMAGE_URLS = [
    "https://postfiles.pstatic.net/blog/1.jpg?type=w3840",
    "https://postfiles.pstatic.net/blog/2.jpg?type=w3840",
]
# 擷取替身回報的耗時（秒）：儲存時會四捨五入到小數第二位
RAW_ELAPSED_TIME = 1.234
# 上面的耗時四捨五入後，任務結果裡應該看到的值
STORED_ELAPSED_TIME = 1.23
# 擷取逾時時回報的錯誤訊息
TIMEOUT_ERROR = "等待圖片元素超時"
# 擷取拋出例外時帶的訊息，也會原樣出現在任務結果的 error 欄位
EXCEPTION_MESSAGE = "boom"
# 事先保存在 S3 的一般任務 job_id；認領與寫回結果只接受小寫 UUID
STORED_JOB_ID = "00000000-0000-4000-8000-000000000021"
# worker 略過任務時，在標準輸出印出的那一行紀錄的事件名稱
SKIPPED_EVENT = "extraction_skipped"
# 略過紀錄的 reason：任務不存在，或狀態不是處理中
SKIPPED_REASON_JOB_NOT_PROCESSING = "job_not_processing"
# 略過紀錄的 reason：任務已經被別的認領代號認領
SKIPPED_REASON_ALREADY_CLAIMED = "already_claimed"
# 略過紀錄的 reason：任務已逾期，任務服務已把它改成逾時失敗
SKIPPED_REASON_JOB_EXPIRED = "job_expired"
# 略過紀錄的 reason：任務服務依規則拒絕了認領
SKIPPED_REASON_CLAIM_REFUSED = "claim_refused"
# worker 拒絕任務時，在標準輸出印出的那一行紀錄的事件名稱
REJECTED_EVENT = "extraction_rejected"
# 拒絕紀錄的 reason：任務的 blog_url 不是單篇 Naver 部落格文章的網址
REJECTED_REASON_BLOG_URL_NOT_ALLOWED = "blog_url_not_allowed"
# 擷取 log 存不進任務服務時，在標準輸出印出的那一行紀錄的事件名稱
LOG_NOT_SAVED_EVENT = "extraction_log_not_saved"
# worker 開始清理（也就是準備啟動瀏覽器）時，在標準輸出印出的資源紀錄的事件名稱；沒有擷取的任務不會印
RESOURCES_EVENT = "extraction_resources"
# 每次呼叫任務服務時，jobs.client 在標準輸出印出的紀錄的事件名稱
JOB_SERVICE_CALL_EVENT = "job_service_call"
# 網址不合格時，提交入口與任務失敗結果共用的固定錯誤訊息（照規格逐字寫出，不從程式匯入，改了程式的訊息測試才會失敗）；
# 擷取 worker 把任務標成失敗的結果就是這一句，不帶錯誤代碼
BLOG_URL_REJECTED_ERROR = "請貼上單篇 Naver 部落格文章的網址。"
# 提交入口因為文章網址不合格回 400 時的 error：固定訊息後面接「（錯誤代碼：2022）」，2022 是文章網址不是單篇 Naver 部落格文章
SUBMISSION_BLOG_URL_REJECTED_ERROR = BLOG_URL_REJECTED_ERROR + "（錯誤代碼：2022）"
# 2049 位元組的網址（BLOG_URL 的 29 位元組，加上 ?q= 的 3 位元組與 2017 個 a），比 2048 位元組的上限多 1 位元組
TOO_LONG_BLOG_URL = BLOG_URL + "?q=" + "a" * 2017
# 剛好 2048 位元組的網址（BLOG_URL 的 29 位元組，加上 ?q= 的 3 位元組與 2016 個 a），是允許的最長長度；它的正規網址就是 BLOG_URL
LONGEST_ACCEPTED_BLOG_URL = BLOG_URL + "?q=" + "a" * 2016
# 狀態查詢時 S3 沒有文件的任務 job_id
MISSING_JOB_ID = "00000000-0000-4000-8000-000000000022"
# 狀態查詢時 S3 讀取文件會回報 AccessDenied 的任務 job_id
LOCKED_JOB_ID = "00000000-0000-4000-8000-000000000023"
# 狀態查詢範例表裡「已完成」那一列保存的結果：1 個圖片網址
COMPLETED_STORED_RESULT = {
    "total_images": 1,
    "successful_downloads": 1,
    "failure_downloads": 0,
    "image_urls": [IMAGE_URLS[0]],
    "errors": [],
    "elapsed_time": 0.5,
}
# 狀態查詢範例表裡「失敗」那一列保存的結果
FAILED_STORED_RESULT = {"error": EXCEPTION_MESSAGE}
# 一般任務逾時被標成失敗時，寫進任務結果的錯誤訊息（照規格逐字寫出）
JOB_TIMEOUT_ERROR = "照片擷取逾時，請重新提交文章。"
# Lambda context 替身預設的 request id：擷取 worker 認領時帶給任務服務
REQUEST_ID = LAMBDA_REQUEST_ID
# 事先認領任務的「前一次執行」所用的認領代號：和 worker 每次新產生的 uuid4 不會相同
EARLIER_CLAIM_TOKEN = "11111111-1111-4111-8111-111111111111"
# 前一次執行已經保存的擷取 log：認領不到任務時，這份 log 不能被動到
EARLIER_LOG = {"job_id": STORED_JOB_ID, "logs": ["earlier run"]}
# 不合格而且帶特殊標記的網址：標記出現在任何 log 裡，就代表原始網址被記進 log
LEAK_MARKER = "leak-marker-7f3a9c"
# 第二次執行（Lambda 重送同一個 worker 事件）的 Lambda request id：和第一次不同，用來確認兩次認領的 request id 各自記錄
OTHER_REQUEST_ID = "test-request-id-second"
# 「擷取 log 不記文章網址」測試事先存進 S3 替身的一般任務 job_id（小寫 UUID，版本 4、變體 8，與 spec 範例相同）
URL_MARKER_JOB_ID = "00000000-0000-4000-8000-000000000011"
# 上面那個任務保存的文章網址：部落格 ID 帶一段特別的標記，網址一旦被記進任何紀錄，就找得到這段標記；它已經是正規網址，擷取收到的就是它
URL_MARKER_BLOG_URL = "https://blog.naver.com/urlmarkeruser/225000000011"
# 上面那個網址裡的標記：它出現在保存的擷取 log 或標準輸出的任何地方，就代表文章網址被記進去了
URL_MARKER = "urlmarkeruser"


@dataclass(frozen=True)
class ExtractionCase:
    """範例表「extraction outcomes」的一列：擷取替身的行為、worker 送給任務服務的請求，以及任務應該保存的狀態與結果"""

    # 子測試名稱
    name: str
    # 擷取替身回報的圖片網址
    image_urls: list[str]
    # 擷取替身回報的錯誤訊息
    errors: list[str]
    # 擷取替身要拋出的例外訊息；None 代表不拋出例外
    exception_message: str | None
    # worker 應該送給任務服務的非同步請求的 op：complete 或 fail
    operation: str
    # 任務應該保存的狀態
    status: str
    # 任務應該保存的結果，也是非同步請求帶的 result
    result: dict


@dataclass(frozen=True)
class StoredStateCase:
    """範例表「stored states」的一列：事先保存的一般任務，以及狀態查詢應該回的狀態碼與 body"""

    # 子測試名稱
    name: str
    # 事先保存的任務狀態
    status: str
    # 事先保存的任務結果；None 代表還沒有結果
    result: dict | None
    # 預期的 HTTP 狀態碼
    http_status: int
    # 預期的完整回應 body
    body: dict


@dataclass(frozen=True)
class RejectedBlogUrlCase:
    """範例表「blog URLs the worker refuses」的一列：任務保存的 blog_url，以及它不合格的原因"""

    # 子測試名稱，也就是不合格的原因
    name: str
    # blog_url；保存在任務文件裡，可以是任何 JSON 值，所以不限定型別
    blog_url: object


@dataclass(frozen=True)
class AcceptedBlogUrlCase:
    """合格網址寫法的一列：提交的 blog_url，以及任務文件與擷取（瀏覽器第一個開啟）應該收到的網址"""

    # 子測試名稱
    name: str
    # 提交的 blog_url
    blog_url: str
    # 任務文件的 blog_url 與擷取收到的網址應該等於的值：提交網址的正規網址（一律是桌面版主機，只有部落格 ID 與文章編號）
    stored_blog_url: str


@dataclass(frozen=True)
class OpenedBlogUrlCase:
    """範例表「URLs the browser opens」的一列：任務保存的 blog_url，以及擷取（瀏覽器第一個開啟）收到的網址"""

    # 子測試名稱
    name: str
    # 事先保存在任務文件裡的 blog_url
    stored_blog_url: str
    # 擷取替身應該收到的網址：保存網址的正規網址
    opened_blog_url: str


@dataclass(frozen=True)
class WorkerEventCase:
    """範例表「worker events」的一列：事件的來源，以及依任務 ID 組出那種事件的函式"""

    # 子測試名稱，也就是事件的來源
    name: str
    # 依任務 ID 組出交給照片函式的 worker 事件
    build_event: Callable[[str], dict]


@dataclass(frozen=True)
class SkippedJobCase:
    """範例表「jobs the worker skips」的一列：事先保存的任務、任務服務對 claim 的回答，以及任務之後的樣子與略過紀錄"""

    # 子測試名稱
    name: str
    # 事先保存的任務；None 代表 S3 裡沒有這個任務
    stored_job: dict | None
    # 安排任務服務對 claim 直接回答的內容（用來模擬真正的任務服務不會回的 bad_request）；None 代表由真正的任務服務回答
    arranged_answer: bytes | None
    # claim 的結果：任務服務回報的錯誤代號，也是 job_service_call 紀錄的 outcome
    claim_outcome: str
    # 認領之後任務應該是的樣子；None 代表 S3 裡仍然沒有這個任務
    stored_job_after: dict | None
    # 認領之後 S3 應該被寫入的 key（依寫入順序）；任務沒有被改動時是空的
    written_keys: list[str]
    # 略過紀錄除了 event 與 job_id 以外的欄位：reason，以及 claim_refused 才有的 error_code
    logged_fields: dict


@dataclass(frozen=True)
class BusyJobServiceCase:
    """範例表「busy job service」的一列：讓任務服務忙碌的做法，以及這次呼叫應該以什麼例外結束"""

    # 子測試名稱
    name: str
    # 在 worker 認領之前安排任務服務忙碌的函式，參數是接好替身的後端
    arrange: Callable[[Backend], None]
    # worker 應該拋出的例外類別
    error_type: type[Exception]
    # job_service_call 紀錄裡 claim 的 outcome
    claim_outcome: str


@dataclass(frozen=True)
class DefiniteRejectionCase:
    """範例表「確定拒絕」的一列：Lambda 拒絕認領時回的錯誤，這種錯誤代表認領一定沒有執行"""

    # AWS 錯誤代碼，也是子測試名稱
    error_code: str
    # HTTP 狀態碼
    http_status: int


@dataclass(frozen=True)
class CheckResultCase:
    """範例表「check results」的一列：交給 normalize_blog_url 的值，以及它回傳的結果"""

    # 交給 normalize_blog_url 的值；可以是任何型別
    value: object
    # 預期的回傳值：正規網址，或不合格的 None
    expected: str | None


def results_key(job_id: str) -> str:
    """回傳任務文件在 S3 的位置"""
    return f"jobs/{job_id}/{job_id}_results.json"


def logs_key(job_id: str) -> str:
    """回傳背景 worker 執行 log 在 S3 的位置"""
    return f"jobs/{job_id}/{job_id}_logs.json"


def build_job_document(job_id: str, status: str = "processing", result: dict | None = None, **overrides) -> dict:
    """組出事先放進 S3 的一般任務文件（parser 是 regular），期限是建立時間加 300 秒（測試自己選的值）

    Args:
        job_id: 任務 ID
        status: 任務狀態，預設是處理中
        result: 任務結果，預設是還沒有結果
        **overrides: 要換掉或新增的欄位，例如 blog_url、expires_at、parser，或前一次執行留下的認領欄位
    """
    document = {
        "job_id": job_id,
        "status": status,
        "blog_url": BLOG_URL,
        # 解析器種類：一般任務固定是 regular；要測 AI 任務時用 overrides 換成 "ai"
        "parser": "regular",
        "result": result,
        "created_at": SUBMIT_TIME,
        "expires_at": SUBMIT_TIME + JOB_LIFETIME_SECONDS,
    }
    document.update(overrides)
    return document


def claimed_document(job: dict, claim_token: str) -> dict:
    """依事先保存的處理中任務，組出被 worker 認領之後（WORKER_TIME，REQUEST_ID）應該保存的任務文件

    Args:
        job: 認領之前保存的任務文件
        claim_token: worker 認領時使用的認領代號
    """
    return {
        **job,
        "worker_claimed_at": WORKER_TIME,
        "updated_at": WORKER_TIME,
        "worker_claim_token": claim_token,
        "worker_request_id": REQUEST_ID,
    }


def timeout_result(elapsed_time: int) -> dict:
    """組出一般任務逾時被標成失敗時，任務服務保存的逾時結果

    Args:
        elapsed_time: 現在時間減去任務的 created_at（秒）
    """
    return {
        "total_images": 0,
        "successful_downloads": 0,
        "failure_downloads": 0,
        "image_urls": [],
        "errors": [JOB_TIMEOUT_ERROR],
        "elapsed_time": elapsed_time,
    }


def rule_error_content(code: str, *, retryable: bool = False) -> bytes:
    """組出任務服務依規則回報失敗時的回應內容（ok 是 false，帶錯誤代號），用來安排任務服務對下一次呼叫的回答

    Args:
        code: 任務服務回報的錯誤代號，例如 bad_request、unavailable，或不認得的 teapot
        retryable: 回應的 retryable 欄位
    """
    answer = {"ok": False, "error": {"code": code, "message": "測試安排的任務服務回答", "retryable": retryable}}
    return json.dumps(answer, ensure_ascii=False).encode("utf-8")


def worker_event(job_id: str, **fields) -> dict:
    """組出交給照片函式的擷取 worker 事件

    Args:
        job_id: 事件的 job_id
        **fields: 事件裡其他的欄位，例如事件舊版帶的 blog_url
    """
    return {"_async_worker": True, "_worker_type": "photos", "job_id": job_id, **fields}


def job_service_submission_event(job_id: str) -> dict:
    """任務服務的一般任務提交派送的事件：有 worker 類型，只帶 job_id，不帶網址"""
    return {"_async_worker": True, "_worker_type": "photos", "job_id": job_id}


def old_photo_function_submission_event(job_id: str) -> dict:
    """照片函式舊提交派送的事件：多帶一個 blog_url；這裡刻意帶不是 Naver 的網址，worker 要忽略它"""
    return {"_async_worker": True, "_worker_type": "photos", "job_id": job_id, "blog_url": "https://example.com/"}


def event_without_worker_type(job_id: str) -> dict:
    """沒有 worker 類型的事件：dispatch 把它當成 photos"""
    return {"_async_worker": True, "job_id": job_id}


def job_status_event(job_id: str) -> dict:
    """組出查詢任務進度的 API Gateway 事件：GET /api/jobs/{job_id}，沒有請求內容，識別碼放在 pathParameters

    Args:
        job_id: 要查詢的任務 ID；空字串用來模擬路徑參數缺少可用的識別碼
    """
    return api_request(
        None,
        path=f"/api/jobs/{job_id}",
        method="GET",
        route_key=JOB_ROUTE_KEY,
        path_parameters={"job_id": job_id},
    )


def request_context(*, request_id: str = REQUEST_ID, remaining_time_ms: int = 120_000):
    """建立交給擷取 worker 的 Lambda context 替身：預設剩餘 120 秒，與照片函式的逾時相同

    Args:
        request_id: context.aws_request_id，worker 認領時當成 request id
        remaining_time_ms: get_remaining_time_in_millis() 回傳的剩餘毫秒數
    """
    return lambda_context(remaining_time_ms=remaining_time_ms, aws_request_id=request_id)


def logged_events(output: str, event: str) -> list[dict]:
    """從標準輸出挑出 event 欄位等於指定值的 JSON 行，解析成 dict，依印出的順序排列"""
    return [json.loads(line) for line in event_json_lines(output, event)]


def job_service_calls_logged(output: str) -> list[tuple[str, str]]:
    """從標準輸出挑出所有 job_service_call 紀錄，回傳依印出順序排列的（操作, outcome）"""
    return [(line["op"], line["outcome"]) for line in logged_events(output, JOB_SERVICE_CALL_EVENT)]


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


def throttle_job_service(backend: Backend):
    """安排任務服務下一次同步呼叫被 Lambda 節流（任務服務沒有並行名額）"""
    backend.lambda_client.throttle_next_call(function_name=JOB_SERVICE_FUNCTION_NAME)


def answer_job_service_unavailable(backend: Backend):
    """安排任務服務對下一次同步呼叫回答錯誤代號 unavailable（條件寫入連續被搶先）"""
    backend.lambda_client.respond_to_next_call_with(
        rule_error_content("unavailable", retryable=True),
        function_name=JOB_SERVICE_FUNCTION_NAME,
    )


def arrange_extraction(backend: Backend, case: ExtractionCase):
    """依範例表的一列，安排擷取替身要回傳的結果，或要拋出的例外"""
    if case.exception_message is not None:
        backend.extraction.raises(BLOG_URL, RuntimeError(case.exception_message))
        return
    backend.extraction.returns(
        BLOG_URL,
        image_urls=case.image_urls,
        errors=case.errors,
        elapsed_time=RAW_ELAPSED_TIME,
    )


# 擷取到 2 個網址、沒有錯誤：任務完成，結果列出兩個網址
TWO_URLS_CASE = ExtractionCase(
    name="two_urls_no_errors",
    image_urls=IMAGE_URLS,
    errors=[],
    exception_message=None,
    operation="complete",
    status="completed",
    result={
        "total_images": 2,
        "successful_downloads": 2,
        "failure_downloads": 0,
        "image_urls": IMAGE_URLS,
        "errors": [],
        "elapsed_time": STORED_ELAPSED_TIME,
    },
)
# 沒有網址、有逾時錯誤：任務失敗，結果帶著那個錯誤
NO_URLS_WITH_ERRORS_CASE = ExtractionCase(
    name="no_urls_with_errors",
    image_urls=[],
    errors=[TIMEOUT_ERROR],
    exception_message=None,
    operation="fail",
    status="failed",
    result={
        "total_images": 0,
        "successful_downloads": 0,
        "failure_downloads": 0,
        "image_urls": [],
        "errors": [TIMEOUT_ERROR],
        "elapsed_time": STORED_ELAPSED_TIME,
    },
)
# 沒有網址、也沒有錯誤（例如文章本身沒有圖片）：任務完成，image_urls 為空
NO_URLS_NO_ERRORS_CASE = ExtractionCase(
    name="no_urls_no_errors",
    image_urls=[],
    errors=[],
    exception_message=None,
    operation="complete",
    status="completed",
    result={
        "total_images": 0,
        "successful_downloads": 0,
        "failure_downloads": 0,
        "image_urls": [],
        "errors": [],
        "elapsed_time": STORED_ELAPSED_TIME,
    },
)
# 擷取拋出訊息為 boom 的例外：任務失敗，結果只有 error 欄位
EXCEPTION_CASE = ExtractionCase(
    name="raises_exception",
    image_urls=[],
    errors=[],
    exception_message=EXCEPTION_MESSAGE,
    operation="fail",
    status="failed",
    result={"error": EXCEPTION_MESSAGE},
)
# 提交時，合格的網址寫法的五列：任務保存的、擷取（瀏覽器第一個開啟）收到的都是正規網址。
# 其他合格與不合格的寫法由共用案例檔 contracts/job/blog_urls.json（test_blog_url.py）與 test_regular_job_submission.py 涵蓋
ACCEPTED_BLOG_URL_CASES = (
    AcceptedBlogUrlCase("手機版網址", "https://m.blog.naver.com/user/1", BLOG_URL),
    AcceptedBlogUrlCase("大寫的 scheme 與主機", "HTTPS://BLOG.NAVER.COM/user/1", BLOG_URL),
    AcceptedBlogUrlCase("前後有空白與換行", "  https://blog.naver.com/user/1\n", BLOG_URL),
    AcceptedBlogUrlCase("PostView 的查詢寫法", "https://blog.naver.com/PostView.naver?blogId=user&logNo=1", BLOG_URL),
    AcceptedBlogUrlCase("剛好 2048 位元組", LONGEST_ACCEPTED_BLOG_URL, BLOG_URL),
)
# 擷取結果範例表的全部四列
EXTRACTION_CASES = (TWO_URLS_CASE, NO_URLS_WITH_ERRORS_CASE, NO_URLS_NO_ERRORS_CASE, EXCEPTION_CASE)
# 文章不存在的一般任務保存的結果
ARTICLE_NOT_FOUND_STORED_RESULT = {
    "failure_category": "article_not_found",
    "errors": ["找不到這篇文章，可能已被刪除，或網址有誤。"],
}
# 狀態查詢範例表的全部四列
STORED_STATE_CASES = (
    StoredStateCase(
        name="processing",
        status="processing",
        result=None,
        http_status=200,
        body={"job_id": STORED_JOB_ID, "status": "processing"},
    ),
    StoredStateCase(
        name="completed",
        status="completed",
        result=COMPLETED_STORED_RESULT,
        http_status=200,
        body={"job_id": STORED_JOB_ID, "status": "completed", "result": COMPLETED_STORED_RESULT},
    ),
    StoredStateCase(
        name="failed",
        status="failed",
        result=FAILED_STORED_RESULT,
        http_status=500,
        body={"job_id": STORED_JOB_ID, "status": "failed", "result": FAILED_STORED_RESULT},
    ),
    StoredStateCase(
        name="failed_because_the_article_does_not_exist",
        status="failed",
        result=ARTICLE_NOT_FOUND_STORED_RESULT,
        http_status=404,
        body={
            "job_id": STORED_JOB_ID,
            "status": "failed",
            "result": ARTICLE_NOT_FOUND_STORED_RESULT,
            "error": "找不到這篇文章，可能已被刪除，或網址有誤。",
        },
    ),
)
# 範例表「worker events」的全部三列：任務服務提交派送的事件、舊提交派送的事件、沒有 worker 類型的事件
WORKER_EVENT_CASES = (
    WorkerEventCase("任務服務的一般任務提交", job_service_submission_event),
    WorkerEventCase("照片函式舊提交，帶 blog_url", old_photo_function_submission_event),
    WorkerEventCase("沒有 worker 類型", event_without_worker_type),
)
# 範例表「jobs the worker skips」的全部七列（認領時略過的任務）；每一列都在 WORKER_TIME 執行，剩 120 秒
SKIPPED_JOB_CASES = (
    # S3 裡沒有這個任務：任務服務回 not_found
    SkippedJobCase(
        name="none",
        stored_job=None,
        arranged_answer=None,
        claim_outcome="not_found",
        stored_job_after=None,
        written_keys=[],
        logged_fields={"reason": SKIPPED_REASON_JOB_NOT_PROCESSING},
    ),
    # 已完成、帶 1 個圖片網址：任務服務回 not_processing，任務不變
    SkippedJobCase(
        name="completed_with_one_image_url",
        stored_job=build_job_document(STORED_JOB_ID, "completed", COMPLETED_STORED_RESULT),
        arranged_answer=None,
        claim_outcome="not_processing",
        stored_job_after=build_job_document(STORED_JOB_ID, "completed", COMPLETED_STORED_RESULT),
        written_keys=[],
        logged_fields={"reason": SKIPPED_REASON_JOB_NOT_PROCESSING},
    ),
    # 已失敗、帶逾時結果：任務服務回 not_processing，任務不變
    SkippedJobCase(
        name="failed_with_timeout_result",
        stored_job=build_job_document(STORED_JOB_ID, "failed", timeout_result(100), updated_at=WORKER_TIME),
        arranged_answer=None,
        claim_outcome="not_processing",
        stored_job_after=build_job_document(STORED_JOB_ID, "failed", timeout_result(100), updated_at=WORKER_TIME),
        written_keys=[],
        logged_fields={"reason": SKIPPED_REASON_JOB_NOT_PROCESSING},
    ),
    # 處理中、已被前一次執行以另一個認領代號認領：任務服務回 already_claimed，任務不變
    SkippedJobCase(
        name="claimed_by_an_earlier_run",
        stored_job=build_job_document(
            STORED_JOB_ID,
            worker_claimed_at=SUBMIT_TIME + 10,
            updated_at=SUBMIT_TIME + 10,
            worker_claim_token=EARLIER_CLAIM_TOKEN,
            worker_request_id="earlier-request-id",
        ),
        arranged_answer=None,
        claim_outcome="already_claimed",
        stored_job_after=build_job_document(
            STORED_JOB_ID,
            worker_claimed_at=SUBMIT_TIME + 10,
            updated_at=SUBMIT_TIME + 10,
            worker_claim_token=EARLIER_CLAIM_TOKEN,
            worker_request_id="earlier-request-id",
        ),
        written_keys=[],
        logged_fields={"reason": SKIPPED_REASON_ALREADY_CLAIMED},
    ),
    # 處理中、expires_at 已經到了：任務服務回 expired，並且已經寫入逾時失敗的結果
    SkippedJobCase(
        name="expires_at_already_reached",
        stored_job=build_job_document(STORED_JOB_ID, expires_at=WORKER_TIME),
        arranged_answer=None,
        claim_outcome="expired",
        stored_job_after=build_job_document(
            STORED_JOB_ID,
            "failed",
            timeout_result(WORKER_TIME - SUBMIT_TIME),
            expires_at=WORKER_TIME,
            updated_at=WORKER_TIME,
        ),
        written_keys=[results_key(STORED_JOB_ID)],
        logged_fields={"reason": SKIPPED_REASON_JOB_EXPIRED},
    ),
    # 處理中的 AI 任務（parser 是 ai）：任務服務回 conflict，任務不變
    SkippedJobCase(
        name="ai_job",
        stored_job=build_job_document(STORED_JOB_ID, parser="ai"),
        arranged_answer=None,
        claim_outcome="conflict",
        stored_job_after=build_job_document(STORED_JOB_ID, parser="ai"),
        written_keys=[],
        logged_fields={"reason": SKIPPED_REASON_CLAIM_REFUSED, "error_code": "conflict"},
    ),
    # 處理中的一般任務，但任務服務回 bad_request：任務不變
    SkippedJobCase(
        name="bad_request",
        stored_job=build_job_document(STORED_JOB_ID),
        arranged_answer=rule_error_content("bad_request"),
        claim_outcome="bad_request",
        stored_job_after=build_job_document(STORED_JOB_ID),
        written_keys=[],
        logged_fields={"reason": SKIPPED_REASON_CLAIM_REFUSED, "error_code": "bad_request"},
    ),
)
# 範例表「busy job service」的全部兩列：被 Lambda 節流，以及任務服務回 unavailable
BUSY_JOB_SERVICE_CASES = (
    BusyJobServiceCase("節流", throttle_job_service, ServiceThrottledError, "throttled"),
    BusyJobServiceCase("unavailable", answer_job_service_unavailable, JobConflictError, "unavailable"),
)
# 範例表「確定拒絕」的全部兩列：沒有呼叫權限，以及函式不存在
DEFINITE_REJECTION_CASES = (
    DefiniteRejectionCase("AccessDeniedException", 403),
    DefiniteRejectionCase("ResourceNotFoundException", 404),
)
# 範例表「blog URLs the worker refuses」的兩列：任務保存的網址不是單篇 Naver 部落格文章
WORKER_REFUSED_BLOG_URL_CASES = (
    RejectedBlogUrlCase("主機不是 Naver 部落格", "https://example.com/"),
    RejectedBlogUrlCase("部落格首頁，01 之前的提交入口接受過", "https://blog.naver.com/user"),
)
# 範例表「URLs the browser opens」的全部四列：任務保存的寫法不同，擷取收到的都是桌面版的正規網址
OPENED_BLOG_URL_CASES = (
    OpenedBlogUrlCase("桌面版網址", "https://blog.naver.com/user/1", BLOG_URL),
    OpenedBlogUrlCase("手機版網址", "https://m.blog.naver.com/user/1", BLOG_URL),
    OpenedBlogUrlCase("大寫的手機版 scheme 與主機", "HTTPS://M.BLOG.NAVER.COM/user/1", BLOG_URL),
    OpenedBlogUrlCase(
        "手機版的 PostView 寫法",
        "https://m.blog.naver.com/PostView.naver?blogId=user&logNo=1",
        BLOG_URL,
    ),
)
# 範例表「check results」的全部九列：落單的代理字元以 chr(0xD800) 組出，不在原始碼裡寫跳脫文字
CHECK_RESULT_CASES = (
    CheckResultCase("https://blog.naver.com/user/1", "https://blog.naver.com/user/1"),
    CheckResultCase(" https://m.blog.naver.com/user/1 ", "https://blog.naver.com/user/1"),
    CheckResultCase("https://blog.naver.com:/user/1", None),
    CheckResultCase("https://blog.naver.com:abc/user/1", None),
    CheckResultCase("https://[blog.naver.com/user/1", None),
    CheckResultCase("https://blog.naver.com/user/1?q=" + chr(0xD800), None),
    CheckResultCase(None, None),
    CheckResultCase(["https://blog.naver.com/user/1"], None),
    CheckResultCase(b"https://blog.naver.com/user/1", None),
)


class ExtractionFlowTest(unittest.TestCase):
    """經由 Lambda 入口驗證一般圖片擷取的提交、背景 worker 與狀態查詢"""

    def setUp(self):
        """固定時間在提交時間（需要區分提交與 worker 的時間時，用 self.clock 調整）"""
        self.clock = freeze_time(self, SUBMIT_TIME)

    def assert_single_bucket(self, backend: Backend):
        """檢查所有 S3 呼叫用的都是同一個 bucket，而且符合 S3_BUCKET_NAME 的預設規則"""
        self.assertEqual(backend.s3.buckets_used(), {expected_bucket_name()})

    def assert_claim_request(self, request: dict, job_id: str, *, request_id: str = REQUEST_ID) -> str:
        """檢查送給任務服務的 claim 請求形狀正確，回傳它帶的認領代號

        認領代號必須是小寫、標準寫法的 UUID 版本 4；parser 固定是 regular；request_id 是 Lambda context 的 aws_request_id。
        """
        self.assertEqual(set(request), {"op", "job_id", "claim_token", "request_id", "parser"})
        self.assertEqual(request["op"], "claim")
        self.assertEqual(request["job_id"], job_id)
        self.assertEqual(request["request_id"], request_id)
        self.assertEqual(request["parser"], "regular")
        claim_token = request["claim_token"]
        assert_lowercase_uuid_version_4(self, claim_token)
        return claim_token

    def run_worker(self, backend: Backend, event: dict, *, context=None) -> str:
        """把 worker 事件交給照片函式的入口，回傳這次執行印在標準輸出的內容；入口拋出例外時，測試直接失敗"""
        output = io.StringIO()
        with contextlib.redirect_stdout(output):
            backend.handle_event(event, context or request_context())
        return output.getvalue()

    def run_worker_that_fails(
        self, error_type: type[Exception], backend: Backend, event: dict, *, context=None
    ) -> tuple[str, Exception]:
        """把 worker 事件交給照片函式的入口，確認入口以 error_type 的例外結束，回傳標準輸出的內容與那個例外"""
        output = io.StringIO()
        with contextlib.redirect_stdout(output), self.assertRaises(error_type) as raised:
            backend.handle_event(event, context or request_context())
        return output.getvalue(), raised.exception

    def forward_submission(self, backend: Backend, blog_url: object) -> dict:
        """送出帶 Idempotency-Key 的提交請求（直接交給任務服務的入口），回傳回應

        任務服務建立任務並派送擷取 worker；提交時印的紀錄不放進測試輸出。

        Args:
            backend: 接好替身的後端
            blog_url: 本文的 blog_url；可以放任何 JSON 值，用來模擬不合格的網址
        """
        with contextlib.redirect_stdout(io.StringIO()):
            return backend.request({"blog_url": blog_url}, headers={"Idempotency-Key": SUBMISSION_KEY})

    def submit_blog_url(self, backend: Backend) -> str:
        """送出提交請求（帶 Idempotency-Key）、確認回應是 HTTP 202，回傳新任務的 job_id（就是 Idempotency-Key）"""
        response = self.forward_submission(backend, BLOG_URL)
        self.assertEqual(response["statusCode"], 202)
        job_id = response_body(response)["job_id"]
        self.assertEqual(job_id, SUBMISSION_KEY)
        return job_id

    def query_job_status(self, backend: Backend, job_id: str) -> dict:
        """把 GET /api/jobs/{job_id} 的請求交給任務服務的入口，回傳回應

        Args:
            backend: 接好替身的後端
            job_id: 要查詢的任務 ID；空字串用來模擬缺少識別碼
        """
        return backend.handle_event_at(Entry.JOB_SERVICE, job_status_event(job_id))

    def seed_processing_job(self, backend: Backend, **overrides) -> dict:
        """在 S3 放一份處理中的一般任務（STORED_JOB_ID），並把時間調到 worker 執行的時間，回傳放進去的任務文件

        Args:
            backend: 接好替身的後端
            **overrides: 要換掉或新增的任務欄位，例如 blog_url
        """
        stored_job = build_job_document(STORED_JOB_ID, **overrides)
        backend.s3.seed_json(results_key(STORED_JOB_ID), stored_job)
        self.clock.set(WORKER_TIME)
        return stored_job

    # 規格範例表以外的補充：各種合格的網址寫法提交給任務服務、由任務服務建立任務之後，一路到擷取收到的網址都是正規網址。
    # 任務服務對網址寫法的檢查是 test_regular_job_submission.py 與共用案例檔；
    # 這裡補的是它們沒有串起來的「提交到擷取」，含 2048 位元組的長度邊界
    def test_forward_the_spellings_of_a_naver_blog_article(self):
        """合格的網址寫法提交後回 HTTP 202；任務文件存的是正規網址，派送的事件只帶 job_id，擷取收到的也是正規網址"""
        for case in ACCEPTED_BLOG_URL_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                self.assertEqual(backend.s3.keys(), [])

                response = self.forward_submission(backend, case.blog_url)

                self.assertEqual(response["statusCode"], 202)
                self.assertEqual(response_body(response), {"job_id": SUBMISSION_KEY, "status": "processing"})
                document_key = results_key(SUBMISSION_KEY)
                self.assertEqual(backend.s3.written_keys(), [document_key])
                self.assertEqual(backend.s3.read_json(document_key)["blog_url"], case.stored_blog_url)

                # 派送給擷取 worker 的事件只帶 job_id，不帶網址：使用者送來的寫法不會進到 worker
                [invocation] = backend.lambda_client.invocations
                self.assertEqual(invocation.function_name, EXTRACTION_FUNCTION_NAME)
                self.assertEqual(invocation.invocation_type, "Event")
                self.assertEqual(
                    invocation.payload,
                    {"_async_worker": True, "_worker_type": "photos", "job_id": SUBMISSION_KEY},
                )
                self.assert_single_bucket(backend)

                # worker 認領任務後，交給擷取（瀏覽器第一個開啟）的是任務保存的正規網址
                backend.extraction.returns(case.stored_blog_url, image_urls=IMAGE_URLS)
                with contextlib.redirect_stdout(io.StringIO()):
                    backend.run_dispatched_workers()
                self.assertEqual(backend.extraction.calls, [case.stored_blog_url])

    def test_boundary_blog_urls_have_the_listed_byte_lengths(self):
        """長度邊界的資料自己要算對：差一個位元組，邊界就等於沒測到（2048 合格、2049 不合格）"""
        self.assertEqual(len(LONGEST_ACCEPTED_BLOG_URL.encode("utf-8")), 2048)
        self.assertEqual(len(TOO_LONG_BLOG_URL.encode("utf-8")), 2049)

    # 規格範例表以外的補充：2049 位元組（比上限多 1 位元組）的網址提交給任務服務，由它回不合格的固定訊息，
    # 不建立任務、不派送 worker；2048 位元組合格的另一邊在 test_forward_the_spellings_of_a_naver_blog_article
    def test_reject_a_blog_url_one_byte_over_the_limit_through_the_photo_function(self):
        """2049 位元組的 blog_url 提交後回 HTTP 400 與固定訊息，不寫入任何 S3 物件，也不派送 worker"""
        backend = install_backend_fakes(self)

        response = self.forward_submission(backend, TOO_LONG_BLOG_URL)

        self.assertEqual(response["statusCode"], 400)
        # 回應本文只有固定訊息加上錯誤代碼 2022，所以也不會帶回使用者送來的任何文字
        self.assertEqual(response_body(response), {"error": SUBMISSION_BLOG_URL_REJECTED_ERROR})
        self.assertEqual(backend.s3.calls, [])
        self.assertEqual(backend.lambda_client.invocations, [])

    # spectra-scenario: backend-photo-extraction / Publish the extraction outcome
    # spectra-scenario: backend-photo-extraction / Publish the extraction outcome / extraction outcomes
    def test_publish_extraction_outcome(self):
        """提交後執行擷取 worker：任務服務剛好收到一個帶認領代號與結果的 complete 或 fail，任務的狀態與結果依擷取結果而定"""
        for case in EXTRACTION_CASES:
            with self.subTest(case_name=case.name):
                self.clock.set(SUBMIT_TIME)
                backend = install_backend_fakes(self)
                arrange_extraction(backend, case)
                job_id = self.submit_blog_url(backend)
                document_key = results_key(job_id)
                submitted_document = backend.s3.read_json(document_key)
                self.assertEqual(submitted_document["status"], "processing")
                # 任務服務建立的一般任務，期限是提交時間再加 480 秒
                self.assertEqual(submitted_document["expires_at"], SUBMIT_TIME + SUBMISSION_LIFETIME_SECONDS)

                self.clock.set(WORKER_TIME)
                executed = backend.run_dispatched_workers()

                # 兩個非同步呼叫：任務服務派送的擷取 worker（以照片函式的名稱呼叫），以及 worker 送給任務服務的 complete 或 fail
                self.assertEqual(
                    [invocation.function_name for invocation in executed],
                    [EXTRACTION_FUNCTION_NAME, JOB_SERVICE_FUNCTION_NAME],
                )
                self.assertEqual(backend.extraction.calls, [BLOG_URL])
                claims = job_service_sync_calls(backend, "claim")
                self.assertEqual(len(claims), 1)
                claim_token = self.assert_claim_request(claims[0].payload, job_id)
                requests = job_service_event_calls(backend)
                self.assertEqual(len(requests), 1)
                self.assertIsNone(requests[0].error)
                self.assertEqual(
                    requests[0].payload,
                    {"op": case.operation, "job_id": job_id, "claim_token": claim_token, "result": case.result},
                )
                # 提交時會寫入 parser 與 expires_at（建立時間加 480 秒）等欄位，認領與寫回結果都要保留它們，updated_at 更新
                expected_document = {
                    **claimed_document(submitted_document, claim_token),
                    "status": case.status,
                    "result": case.result,
                }
                self.assertEqual(backend.s3.read_json(document_key), expected_document)
                for write in backend.s3.calls_to("put_object", document_key):
                    self.assertEqual(write.params["ContentType"], "application/json")
                self.assert_single_bucket(backend)

    # spectra-scenario: backend-photo-extraction / Run the extraction worker for either kind of worker event
    # spectra-scenario: backend-photo-extraction / Run the extraction worker for either kind of worker event / worker events
    def test_run_extraction_worker_for_either_kind_of_worker_event(self):
        """三種 worker 事件都認領任務，瀏覽器開啟的是任務保存的網址（事件帶的網址一律忽略），任務不再是 processing"""
        for case in WORKER_EVENT_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                self.seed_processing_job(backend)
                backend.extraction.returns(BLOG_URL, image_urls=IMAGE_URLS[:1], elapsed_time=RAW_ELAPSED_TIME)

                self.run_worker(backend, case.build_event(STORED_JOB_ID))
                backend.run_dispatched_workers()

                self.assertEqual(backend.extraction.calls, [BLOG_URL])
                self.assertEqual(len(job_service_sync_calls(backend, "claim")), 1)
                self.assertEqual(backend.s3.read_json(results_key(STORED_JOB_ID))["status"], "completed")
                self.assert_single_bucket(backend)

    # spectra-scenario: backend-photo-extraction / Store the extraction log for every outcome
    def test_store_extraction_log_for_every_outcome(self):
        """不論擷取完成或拋出例外，worker 都在 complete 或 fail 之後請任務服務保存 log，存成只有 job_id 與 logs 的文件，logs 至少一筆"""
        for case in (TWO_URLS_CASE, EXCEPTION_CASE):
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                arrange_extraction(backend, case)
                job_id = self.submit_blog_url(backend)

                backend.run_dispatched_workers()

                claim_token = self.assert_claim_request(job_service_sync_calls(backend, "claim")[0].payload, job_id)
                log_requests = job_service_sync_calls(backend, "save_extraction_log")
                self.assertEqual(len(log_requests), 1)
                self.assertEqual(log_requests[0].payload["claim_token"], claim_token)
                self.assertEqual(log_requests[0].payload["job_id"], job_id)
                # 保存 log 的請求在 complete 或 fail 的請求之後送出
                outcome_requests = job_service_event_calls(backend)
                self.assertEqual(len(outcome_requests), 1)
                self.assertEqual(outcome_requests[0].payload["op"], case.operation)
                self.assertLess(outcome_requests[0].sequence, log_requests[0].sequence)

                log_key = logs_key(job_id)
                stored_log = backend.s3.read_json(log_key)
                self.assertEqual(set(stored_log), {"job_id", "logs"})
                self.assertEqual(stored_log["job_id"], job_id)
                self.assertIsInstance(stored_log["logs"], list)
                self.assertGreaterEqual(len(stored_log["logs"]), 1)
                log_writes = backend.s3.calls_to("put_object", log_key)
                self.assertEqual(len(log_writes), 1)
                self.assertEqual(log_writes[0].params["ContentType"], "application/json")
                self.assert_single_bucket(backend)

    # spectra-scenario: backend-job-service / Log each job service call of the extraction worker
    def test_log_each_job_service_call_of_the_extraction_worker(self):
        """處理中的一般任務、擷取回傳 2 個網址時，標準輸出依序有 claim（ok）、complete（queued）、save_extraction_log（ok）三行
        job_service_call，每行都帶這個任務的 job_id 與整數的 duration_ms"""
        backend = install_backend_fakes(self)
        self.seed_processing_job(backend)
        backend.extraction.returns(BLOG_URL, image_urls=IMAGE_URLS, elapsed_time=RAW_ELAPSED_TIME)

        output = self.run_worker(backend, worker_event(STORED_JOB_ID))

        call_lines = logged_events(output, JOB_SERVICE_CALL_EVENT)
        self.assertEqual(
            [(line["op"], line["outcome"]) for line in call_lines],
            [("claim", "ok"), ("complete", "queued"), ("save_extraction_log", "ok")],
        )
        for line in call_lines:
            with self.subTest(operation=line["op"]):
                self.assertEqual(line["job_id"], STORED_JOB_ID)
                # bool 是 int 的子類別，要另外排除
                self.assertIs(type(line["duration_ms"]), int)

    # spectra-scenario: backend-photo-extraction / Skip a job that the worker cannot claim
    # spectra-scenario: backend-photo-extraction / Skip a job that the worker cannot claim / jobs the worker skips
    def test_skip_a_job_that_the_worker_cannot_claim(self):
        """認領不到任務時：不擷取、不啟動瀏覽器，任務服務只收到 claim，任務與前一次執行的 log 都不變，正常結束，只印一行略過紀錄"""
        for case in SKIPPED_JOB_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                self.clock.set(WORKER_TIME)
                if case.stored_job is not None:
                    backend.s3.seed_json(results_key(STORED_JOB_ID), case.stored_job)
                backend.s3.seed_json(logs_key(STORED_JOB_ID), EARLIER_LOG)
                if case.arranged_answer is not None:
                    backend.lambda_client.respond_to_next_call_with(
                        case.arranged_answer, function_name=JOB_SERVICE_FUNCTION_NAME
                    )

                output = self.run_worker(backend, worker_event(STORED_JOB_ID))

                # 沒有擷取、沒有啟動瀏覽器（沒有印資源紀錄）
                self.assertEqual(backend.extraction.calls, [])
                self.assertEqual(logged_events(output, RESOURCES_EVENT), [])
                # 任務服務只收到 claim：沒有保存 log，也沒有非同步的 complete 或 fail
                sync_calls = job_service_sync_calls(backend)
                self.assertEqual([call.payload["op"] for call in sync_calls], ["claim"])
                self.assert_claim_request(sync_calls[0].payload, STORED_JOB_ID)
                self.assertEqual(backend.lambda_client.invocations, [])
                self.assertEqual(job_service_calls_logged(output), [("claim", case.claim_outcome)])
                # 前一次執行的 log 不變，任務是列出的樣子
                self.assertEqual(backend.s3.read_json(logs_key(STORED_JOB_ID)), EARLIER_LOG)
                self.assertEqual(backend.s3.calls_to("put_object", logs_key(STORED_JOB_ID)), [])
                self.assertEqual(backend.s3.written_keys(), case.written_keys)
                if case.stored_job_after is None:
                    self.assertNotIn(results_key(STORED_JOB_ID), backend.s3.keys())
                else:
                    self.assertEqual(backend.s3.read_json(results_key(STORED_JOB_ID)), case.stored_job_after)
                # 標準輸出剛好一行 extraction_skipped
                expected_entry = {"event": SKIPPED_EVENT, "job_id": STORED_JOB_ID, **case.logged_fields}
                self.assertEqual(logged_events(output, SKIPPED_EVENT), [expected_entry])
                # bad_request 那一列的 claim 是安排好的回答，任務服務沒有執行，所以可能完全沒有 S3 呼叫；有呼叫時用的一定是同一個 bucket
                self.assertLessEqual(backend.s3.buckets_used(), {expected_bucket_name()})

    # 規格範例表以外的補充：任務服務回 claim_mismatch 也是它認得的規則代號，一樣印 claim_refused 並正常結束；
    # 真正的任務服務不會對 claim 回這個代號，所以規格的範例表沒有列，不標 spectra-scenario
    def test_skip_when_the_job_service_answers_claim_mismatch_to_claim(self):
        """任務服務對 claim 回 claim_mismatch：印 claim_refused 與 error_code，不擷取，正常結束，不送其他請求"""
        backend = install_backend_fakes(self)
        stored_job = self.seed_processing_job(backend)
        backend.lambda_client.respond_to_next_call_with(
            rule_error_content("claim_mismatch"), function_name=JOB_SERVICE_FUNCTION_NAME
        )

        output = self.run_worker(backend, worker_event(STORED_JOB_ID))

        self.assertEqual(backend.extraction.calls, [])
        self.assertEqual([call.payload["op"] for call in job_service_sync_calls(backend)], ["claim"])
        self.assertEqual(backend.lambda_client.invocations, [])
        self.assertEqual(backend.s3.read_json(results_key(STORED_JOB_ID)), stored_job)
        expected_entry = {
            "event": SKIPPED_EVENT,
            "job_id": STORED_JOB_ID,
            "reason": SKIPPED_REASON_CLAIM_REFUSED,
            "error_code": "claim_mismatch",
        }
        self.assertEqual(logged_events(output, SKIPPED_EVENT), [expected_entry])

    # spectra-scenario: backend-photo-extraction / Leave the event to Lambda when the job service is busy
    # spectra-scenario: backend-photo-extraction / Leave the event to Lambda when the job service is busy / busy job service
    def test_leave_the_event_to_lambda_when_the_job_service_is_busy(self):
        """任務服務忙碌（被節流或回 unavailable）時：入口以錯誤結束讓 Lambda 重送，不擷取、不印略過紀錄，任務不變，也不重試認領"""
        for case in BUSY_JOB_SERVICE_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                stored_job = self.seed_processing_job(backend)
                case.arrange(backend)

                output, _error = self.run_worker_that_fails(case.error_type, backend, worker_event(STORED_JOB_ID))

                self.assertEqual(backend.extraction.calls, [])
                self.assertEqual(logged_events(output, SKIPPED_EVENT), [])
                self.assertEqual(logged_events(output, RESOURCES_EVENT), [])
                # 只送了一次 claim：忙碌不是結果不明，不再認領一次，也沒有保存 log
                sync_calls = job_service_sync_calls(backend)
                self.assertEqual([call.payload["op"] for call in sync_calls], ["claim"])
                self.assertEqual(backend.lambda_client.invocations, [])
                self.assertEqual(job_service_calls_logged(output), [("claim", case.claim_outcome)])
                self.assertEqual(backend.s3.read_json(results_key(STORED_JOB_ID)), stored_job)
                self.assertEqual(backend.s3.written_keys(), [])

    # spectra-scenario: backend-photo-extraction / 認領被確定拒絕時不再認領一次
    # spectra-scenario: backend-photo-extraction / 認領被確定拒絕時不再認領一次 / 確定拒絕
    def test_do_not_claim_again_after_a_definite_rejection(self):
        """Lambda 確定拒絕認領（沒有權限、函式不存在）：再認領一次結果也相同，所以只送一次，入口以錯誤結束，任務不變"""
        for case in DEFINITE_REJECTION_CASES:
            with self.subTest(error_code=case.error_code):
                backend = install_backend_fakes(self)
                stored_job = self.seed_processing_job(backend)
                backend.lambda_client.fail_next_call_with_aws_error(
                    case.error_code, case.http_status, function_name=JOB_SERVICE_FUNCTION_NAME
                )

                output, error = self.run_worker_that_fails(ServiceCallFailure, backend, worker_event(STORED_JOB_ID))

                self.assertEqual((error.error_code, error.error_http_status), (case.error_code, case.http_status))
                self.assertEqual([call.payload["op"] for call in job_service_sync_calls(backend)], ["claim"])
                self.assertEqual(job_service_calls_logged(output), [("claim", "invoke_error")])
                self.assertEqual(backend.extraction.calls, [])
                self.assertEqual(logged_events(output, SKIPPED_EVENT), [])
                self.assertEqual(logged_events(output, RESOURCES_EVENT), [])
                self.assertEqual(backend.lambda_client.invocations, [])
                self.assertEqual(backend.s3.read_json(results_key(STORED_JOB_ID)), stored_job)
                self.assertEqual(backend.s3.written_keys(), [])

    # spectra-scenario: backend-photo-extraction / Claim again with the same token when the outcome is unknown
    def test_claim_again_with_the_same_token_when_the_outcome_is_unknown(self):
        """第一次 claim 已經寫入認領、卻回報函式錯誤：以同一個認領代號與 request id 再認領，拿到任務，只擷取一次，不印略過紀錄"""
        backend = install_backend_fakes(self)
        stored_job = self.seed_processing_job(backend)
        backend.extraction.returns(BLOG_URL, image_urls=IMAGE_URLS, elapsed_time=RAW_ELAPSED_TIME)
        original_handle_request = jobs_api.handle_request
        claim_requests = []

        def handle_request_then_report_function_error(event, context):
            """照常處理任務服務的請求；第一次 claim 處理完（認領已經寫入）之後，才讓這次呼叫以函式錯誤結束"""
            result = original_handle_request(event, context)
            if event.get("op") == "claim":
                claim_requests.append(event)
                if len(claim_requests) == 1:
                    raise RuntimeError("測試安排：認領已經寫入，任務服務卻回報函式錯誤")
            return result

        with mock.patch.object(jobs_api, "handle_request", new=handle_request_then_report_function_error):
            output = self.run_worker(backend, worker_event(STORED_JOB_ID))

        claims = job_service_sync_calls(backend, "claim")
        self.assertEqual(len(claims), 2)
        claim_token = self.assert_claim_request(claims[0].payload, STORED_JOB_ID)
        self.assertEqual(claims[1].payload, claims[0].payload)
        self.assertEqual(backend.extraction.calls, [BLOG_URL])
        self.assertEqual(backend.extraction.job_ids, [STORED_JOB_ID])
        self.assertEqual(logged_events(output, SKIPPED_EVENT), [])
        self.assertEqual(
            job_service_calls_logged(output),
            [
                ("claim", "function_error"),
                ("claim", "ok"),
                ("complete", "queued"),
                ("save_extraction_log", "ok"),
            ],
        )
        # 認領只寫入了一次：第二次 claim 拿到已保存的任務，沒有再寫
        self.assertEqual(backend.s3.read_json(results_key(STORED_JOB_ID)), claimed_document(stored_job, claim_token))
        backend.run_dispatched_workers()
        self.assertEqual(backend.s3.read_json(results_key(STORED_JOB_ID))["status"], "completed")

    # spectra-scenario: backend-photo-extraction / Claim again when the code is not recognized
    def test_claim_again_when_the_code_is_not_recognized(self):
        """第一次 claim 的回答是不認得的代號 teapot：不印略過紀錄，以同一個認領代號與 request id 再認領，只擷取一次"""
        backend = install_backend_fakes(self)
        stored_job = self.seed_processing_job(backend)
        backend.extraction.returns(BLOG_URL, image_urls=IMAGE_URLS, elapsed_time=RAW_ELAPSED_TIME)
        backend.lambda_client.respond_to_next_call_with(
            rule_error_content("teapot"), function_name=JOB_SERVICE_FUNCTION_NAME
        )

        output = self.run_worker(backend, worker_event(STORED_JOB_ID))

        claims = job_service_sync_calls(backend, "claim")
        self.assertEqual(len(claims), 2)
        claim_token = self.assert_claim_request(claims[0].payload, STORED_JOB_ID)
        self.assertEqual(claims[1].payload, claims[0].payload)
        self.assertEqual(backend.extraction.calls, [BLOG_URL])
        self.assertEqual(logged_events(output, SKIPPED_EVENT), [])
        self.assertEqual(
            job_service_calls_logged(output),
            [
                ("claim", "unknown_error_code"),
                ("claim", "ok"),
                ("complete", "queued"),
                ("save_extraction_log", "ok"),
            ],
        )
        self.assertEqual(backend.s3.read_json(results_key(STORED_JOB_ID)), claimed_document(stored_job, claim_token))

    # 規格內文的補充：認領回來的任務沒有期限時，回應的形狀不對，也是結果不明；規格的情境沒有列這一種，所以不標 spectra-scenario
    def test_claim_again_when_the_claimed_job_has_no_deadline(self):
        """第一次 claim 的回應少了 expires_at：不拿它計算期限，以同一個認領代號再認領，拿到完整的任務之後照常擷取"""
        backend = install_backend_fakes(self)
        stored_job = self.seed_processing_job(backend)
        backend.extraction.returns(BLOG_URL, image_urls=IMAGE_URLS, elapsed_time=RAW_ELAPSED_TIME)
        incomplete_job = {name: value for name, value in stored_job.items() if name != "expires_at"}
        backend.lambda_client.respond_to_next_call_with(
            json.dumps({"ok": True, "job": incomplete_job}).encode("utf-8"), function_name=JOB_SERVICE_FUNCTION_NAME
        )

        output = self.run_worker(backend, worker_event(STORED_JOB_ID))

        claims = job_service_sync_calls(backend, "claim")
        self.assertEqual(len(claims), 2)
        claim_token = self.assert_claim_request(claims[0].payload, STORED_JOB_ID)
        self.assertEqual(claims[1].payload, claims[0].payload)
        self.assertEqual(backend.extraction.calls, [BLOG_URL])
        self.assertEqual(
            job_service_calls_logged(output),
            [
                ("claim", "malformed_response"),
                ("claim", "ok"),
                ("complete", "queued"),
                ("save_extraction_log", "ok"),
            ],
        )
        self.assertEqual(backend.s3.read_json(results_key(STORED_JOB_ID)), claimed_document(stored_job, claim_token))

    # 規格內文的補充：第二次認領又是結果不明的呼叫失敗時，入口以錯誤結束；規格的情境沒有列這一種，所以不標 spectra-scenario
    def test_end_with_an_error_when_the_second_claim_is_also_unknown(self):
        """兩次 claim 都以函式錯誤結束：入口以錯誤結束，只認領兩次，不擷取、不印略過紀錄、不保存 log"""
        backend = install_backend_fakes(self)
        stored_job = self.seed_processing_job(backend)

        def handle_request_that_always_fails(event, context):
            """任務服務每次都以函式錯誤結束，什麼都沒有寫入"""
            raise RuntimeError("測試安排：任務服務每次都回報函式錯誤")

        with mock.patch.object(jobs_api, "handle_request", new=handle_request_that_always_fails):
            output, error = self.run_worker_that_fails(ServiceInvocationError, backend, worker_event(STORED_JOB_ID))

        self.assertEqual(error.kind, "function_error")
        self.assertEqual([call.payload["op"] for call in job_service_sync_calls(backend)], ["claim", "claim"])
        self.assertEqual(backend.extraction.calls, [])
        self.assertEqual(logged_events(output, SKIPPED_EVENT), [])
        self.assertEqual(backend.lambda_client.invocations, [])
        self.assertEqual(backend.s3.read_json(results_key(STORED_JOB_ID)), stored_job)

    # spectra-scenario: backend-photo-extraction / Keep the outcome when the log cannot be stored
    def test_keep_the_outcome_when_the_log_cannot_be_stored(self):
        """保存 log 被節流：結果照常送出，印一行 extraction_log_not_saved（error_type 是 ServiceThrottledError），不重試，入口正常結束"""
        backend = install_backend_fakes(self)
        self.seed_processing_job(backend)
        backend.extraction.returns(BLOG_URL, image_urls=IMAGE_URLS, elapsed_time=RAW_ELAPSED_TIME)

        def throttle_the_next_job_service_call(blog_url: str):
            """擷取開始時（認領已經完成）安排任務服務的下一次同步呼叫被節流，也就是保存 log 那一次"""
            throttle_job_service(backend)

        backend.extraction.before_call = throttle_the_next_job_service_call

        output = self.run_worker(backend, worker_event(STORED_JOB_ID))

        self.assertEqual(
            logged_events(output, LOG_NOT_SAVED_EVENT),
            [{"event": LOG_NOT_SAVED_EVENT, "job_id": STORED_JOB_ID, "error_type": "ServiceThrottledError"}],
        )
        self.assertEqual(
            job_service_calls_logged(output),
            [("claim", "ok"), ("complete", "queued"), ("save_extraction_log", "throttled")],
        )
        # 只送了一次保存 log 的請求，沒有重試；任務服務沒有保存任何 log
        self.assertEqual(len(job_service_sync_calls(backend, "save_extraction_log")), 1)
        self.assertNotIn(logs_key(STORED_JOB_ID), backend.s3.keys())
        # complete 已經送出，任務服務執行它之後任務是 completed
        self.assertEqual([call.payload["op"] for call in job_service_event_calls(backend)], ["complete"])
        backend.run_dispatched_workers()
        self.assertEqual(backend.s3.read_json(results_key(STORED_JOB_ID))["status"], "completed")

    # spectra-scenario: backend-photo-extraction / End with an error when the result cannot be sent
    def test_end_with_an_error_when_the_result_cannot_be_sent(self):
        """Lambda 不接受非同步的 complete：worker 仍然請任務服務保存 log，然後入口以錯誤結束，任務留在處理中"""
        backend = install_backend_fakes(self)
        stored_job = self.seed_processing_job(backend)
        backend.extraction.returns(BLOG_URL, image_urls=IMAGE_URLS, elapsed_time=RAW_ELAPSED_TIME)
        backend.lambda_client.fail_next_event_call_with_aws_error(
            "AccessDeniedException", 403, function_name=JOB_SERVICE_FUNCTION_NAME
        )

        output, error = self.run_worker_that_fails(ServiceCallFailure, backend, worker_event(STORED_JOB_ID))

        self.assertEqual(error.kind, "invoke_error")
        self.assertEqual(error.error_http_status, 403)
        claim_token = self.assert_claim_request(
            job_service_sync_calls(backend, "claim")[0].payload,
            STORED_JOB_ID,
        )
        self.assertEqual(backend.extraction.calls, [BLOG_URL])
        # 被安排失敗的 complete 呼叫記下了，它沒有排進佇列；替身取代整個 boto3 client，SDK 的重試不會發生，所以只有一次
        complete_calls = job_service_event_calls(backend, "complete")
        self.assertEqual(len(complete_calls), 1)
        self.assertIsNotNone(complete_calls[0].error)
        # 保存 log 的請求仍然送出，在 complete 之後，帶同一個認領代號，log 存進了任務服務
        log_requests = job_service_sync_calls(backend, "save_extraction_log")
        self.assertEqual(len(log_requests), 1)
        self.assertEqual(log_requests[0].payload["claim_token"], claim_token)
        self.assertLess(complete_calls[0].sequence, log_requests[0].sequence)
        stored_log = backend.s3.read_json(logs_key(STORED_JOB_ID))
        self.assertEqual(stored_log["job_id"], STORED_JOB_ID)
        self.assertGreaterEqual(len(stored_log["logs"]), 1)
        self.assertEqual(
            job_service_calls_logged(output),
            [("claim", "ok"), ("complete", "invoke_error"), ("save_extraction_log", "ok")],
        )
        self.assertEqual(logged_events(output, LOG_NOT_SAVED_EVENT), [])
        # 沒有任何請求排進佇列，所以沒有東西可以執行；任務留在處理中，只有認領的欄位
        self.assertEqual(backend.run_dispatched_workers(), [])
        self.assertEqual(backend.s3.read_json(results_key(STORED_JOB_ID)), claimed_document(stored_job, claim_token))

    # spectra-scenario: backend-photo-extraction / Refuse a stored blog URL that is not a single Naver blog article
    # spectra-scenario: backend-photo-extraction / Refuse a stored blog URL that is not a single Naver blog article / blog URLs the worker refuses
    def test_refuse_a_stored_blog_url_that_is_not_a_single_naver_blog_article(self):
        """任務保存的網址不合格：不啟動瀏覽器、不擷取，任務標成失敗（固定訊息），log 保存，印一行 extraction_rejected"""
        for case in WORKER_REFUSED_BLOG_URL_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                stored_job = self.seed_processing_job(backend, blog_url=case.blog_url)

                output = self.run_worker(backend, worker_event(STORED_JOB_ID))
                backend.run_dispatched_workers()

                self.assertEqual(backend.extraction.calls, [])
                self.assertEqual(logged_events(output, RESOURCES_EVENT), [])
                claim_token = self.assert_claim_request(
                    job_service_sync_calls(backend, "claim")[0].payload, STORED_JOB_ID
                )
                fail_calls = job_service_event_calls(backend)
                self.assertEqual([call.payload["op"] for call in fail_calls], ["fail"])
                self.assertEqual(
                    fail_calls[0].payload["result"],
                    {"error": BLOG_URL_REJECTED_ERROR},
                )
                self.assertEqual(
                    backend.s3.read_json(results_key(STORED_JOB_ID)),
                    {
                        **claimed_document(stored_job, claim_token),
                        "status": "failed",
                        "result": {"error": BLOG_URL_REJECTED_ERROR},
                    },
                )
                # log 保存了，而且在 fail 之後
                log_requests = job_service_sync_calls(backend, "save_extraction_log")
                self.assertEqual(len(log_requests), 1)
                self.assertLess(fail_calls[0].sequence, log_requests[0].sequence)
                self.assertEqual(backend.s3.read_json(logs_key(STORED_JOB_ID))["job_id"], STORED_JOB_ID)
                expected_entry = {
                    "event": REJECTED_EVENT,
                    "job_id": STORED_JOB_ID,
                    "reason": REJECTED_REASON_BLOG_URL_NOT_ALLOWED,
                }
                self.assertEqual(logged_events(output, REJECTED_EVENT), [expected_entry])
                self.assertEqual(logged_events(output, SKIPPED_EVENT), [])

    # spectra-scenario: backend-photo-extraction / Open the desktop article page for any accepted spelling
    # spectra-scenario: backend-photo-extraction / Open the desktop article page for any accepted spelling / URLs the browser opens
    def test_open_the_desktop_article_page_for_any_accepted_spelling(self):
        """任務保存的網址不論是哪一種合格寫法，交給擷取（瀏覽器第一個開啟）的都是桌面版的正規網址"""
        for case in OPENED_BLOG_URL_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                self.seed_processing_job(backend, blog_url=case.stored_blog_url)
                backend.extraction.returns(case.opened_blog_url, image_urls=IMAGE_URLS[:1])

                self.run_worker(backend, worker_event(STORED_JOB_ID))

                self.assertEqual(backend.extraction.calls, [case.opened_blog_url])

    # spectra-scenario: backend-photo-extraction / Skip a settled job before checking its blog URL
    def test_skip_a_settled_job_before_checking_its_blog_url(self):
        """已完成的任務即使網址不合格，也只印 extraction_skipped（job_not_processing），不擷取，任務不變，不印 extraction_rejected"""
        backend = install_backend_fakes(self)
        stored_job = build_job_document(
            STORED_JOB_ID, "completed", COMPLETED_STORED_RESULT, blog_url="https://example.com/"
        )
        backend.s3.seed_json(results_key(STORED_JOB_ID), stored_job)
        self.clock.set(WORKER_TIME)

        output = self.run_worker(backend, worker_event(STORED_JOB_ID))

        self.assertEqual(backend.extraction.calls, [])
        self.assertEqual(backend.s3.read_json(results_key(STORED_JOB_ID)), stored_job)
        self.assertEqual(backend.s3.written_keys(), [])
        expected_entry = {"event": SKIPPED_EVENT, "job_id": STORED_JOB_ID, "reason": SKIPPED_REASON_JOB_NOT_PROCESSING}
        self.assertEqual(logged_events(output, SKIPPED_EVENT), [expected_entry])
        self.assertEqual(logged_events(output, REJECTED_EVENT), [])

    # spectra-scenario: backend-photo-extraction / Check a blog URL without raising
    # spectra-scenario: backend-photo-extraction / Check a blog URL without raising / check results
    def test_check_a_blog_url_without_raising(self):
        """normalize_blog_url 對範例表的每個值都回傳列出的結果，不拋出例外（共用規則本身的案例在 test_blog_url.py）"""
        for case in CHECK_RESULT_CASES:
            with self.subTest(value=case.value):
                self.assertEqual(normalize_blog_url(case.value), case.expected)

    # spectra-scenario: photo-jobs / Do not extract a job again for a repeated worker event
    # spectra-scenario: photo-jobs / Do not extract a job again for a repeated worker event / Repeated worker events
    def test_do_not_extract_a_job_again_for_a_repeated_worker_event(self):
        """一般任務：同一個 worker 事件送兩次，擷取替身只被呼叫一次；第二次認領得到 already_claimed，不送 complete 或 fail"""
        backend = install_backend_fakes(self)
        stored_job = self.seed_processing_job(backend)
        backend.extraction.returns(BLOG_URL, image_urls=IMAGE_URLS, elapsed_time=RAW_ELAPSED_TIME)
        event = worker_event(STORED_JOB_ID, blog_url=BLOG_URL)

        first_output = self.run_worker(backend, event, context=request_context(request_id=REQUEST_ID))
        second_output = self.run_worker(backend, event, context=request_context(request_id=OTHER_REQUEST_ID))

        self.assertEqual(backend.extraction.calls, [BLOG_URL])
        self.assertEqual(logged_events(first_output, SKIPPED_EVENT), [])
        expected_entry = {"event": SKIPPED_EVENT, "job_id": STORED_JOB_ID, "reason": SKIPPED_REASON_ALREADY_CLAIMED}
        self.assertEqual(logged_events(second_output, SKIPPED_EVENT), [expected_entry])
        self.assertEqual(logged_events(second_output, RESOURCES_EVENT), [])
        # 兩次執行各自產生新的認領代號，第二次只送了 claim：沒有保存 log，也沒有 complete 或 fail
        sync_calls = job_service_sync_calls(backend)
        self.assertEqual([call.payload["op"] for call in sync_calls], ["claim", "save_extraction_log", "claim"])
        first_token = self.assert_claim_request(sync_calls[0].payload, STORED_JOB_ID)
        second_token = self.assert_claim_request(sync_calls[2].payload, STORED_JOB_ID, request_id=OTHER_REQUEST_ID)
        self.assertNotEqual(first_token, second_token)
        self.assertEqual([call.payload["op"] for call in job_service_event_calls(backend)], ["complete"])
        self.assertEqual(job_service_calls_logged(second_output), [("claim", "already_claimed")])
        # 任務仍然屬於第一次執行：認領欄位沒有被第二次改動
        self.assertEqual(backend.s3.read_json(results_key(STORED_JOB_ID)), claimed_document(stored_job, first_token))

    # 規格內文的補充：worker 自己印的紀錄與保存的 log 都不放網址與認領代號；內文沒有對應的情境，所以不標 spectra-scenario
    def test_worker_logs_hold_neither_the_blog_url_nor_the_claim_token(self):
        """DEBUG_MODE 開啟時，標準輸出與保存的 log 都不出現任務的網址（可能帶換行等控制字元）與認領代號"""
        cases = (
            ("網址不合格", f"https://example.com/{LEAK_MARKER}", None),
            ("網址合格", BLOG_URL, BLOG_URL),
        )
        for case_name, stored_blog_url, opened_blog_url in cases:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                self.seed_processing_job(backend, blog_url=stored_blog_url)
                if opened_blog_url is not None:
                    backend.extraction.returns(opened_blog_url, image_urls=IMAGE_URLS[:1])

                with mock.patch.dict(os.environ, {"DEBUG_MODE": "1"}):
                    output = self.run_worker(backend, worker_event(STORED_JOB_ID))

                claim_token = job_service_sync_calls(backend, "claim")[0].payload["claim_token"]
                saved_log_text = json.dumps(backend.s3.read_json(logs_key(STORED_JOB_ID)), ensure_ascii=False)
                for text in (output, saved_log_text):
                    self.assertNotIn(claim_token, text)
                    self.assertNotIn(stored_blog_url, text)
                    self.assertNotIn(LEAK_MARKER, text)

    # spectra-scenario: backend-photo-extraction / Store an extraction log without the article URL
    def test_store_an_extraction_log_without_the_article_url(self):
        """DEBUG_MODE 開啟時，worker 認領處理中的一般任務並擷取到一張照片：任務是 completed，保存的擷取 log 與標準輸出都不含文章網址

        任務直接存進 S3 替身，只把擷取 worker 事件送給照片函式的入口，不經 POST /api/photos；
        擷取收到的網址就是任務保存的網址，所以網址若被記進 log，就會出現在 log 或標準輸出裡。
        """
        backend = install_backend_fakes(self)
        # 處理中的一般任務：期限（建立時間加 480 秒）晚於這次呼叫的結束時間（worker 開始的時間加上剩餘的 120 秒）
        backend.s3.seed_json(
            results_key(URL_MARKER_JOB_ID),
            build_job_document(
                URL_MARKER_JOB_ID,
                blog_url=URL_MARKER_BLOG_URL,
                parser="regular",
                expires_at=SUBMIT_TIME + SUBMISSION_LIFETIME_SECONDS,
            ),
        )
        self.clock.set(WORKER_TIME)
        backend.extraction.returns(URL_MARKER_BLOG_URL, image_urls=IMAGE_URLS[:1], elapsed_time=RAW_ELAPSED_TIME)

        with mock.patch.dict(os.environ, {"DEBUG_MODE": "1"}):
            worker_output = self.run_worker(backend, worker_event(URL_MARKER_JOB_ID))
            # complete 是非同步呼叫，要交給任務服務的入口，任務才會真的被寫成 completed
            with contextlib.redirect_stdout(io.StringIO()) as dispatched_output:
                executed = backend.run_dispatched_workers()
        output = worker_output + dispatched_output.getvalue()

        # 擷取確實用任務保存的網址執行過，complete 也確實交給任務服務執行了，後面「不含網址」的檢查才不是空轉
        self.assertEqual(backend.extraction.calls, [URL_MARKER_BLOG_URL])
        self.assertEqual([invocation.function_name for invocation in executed], [JOB_SERVICE_FUNCTION_NAME])
        stored_job = backend.s3.read_json(results_key(URL_MARKER_JOB_ID))
        self.assertEqual(stored_job["status"], "completed")
        self.assertEqual(stored_job["result"]["image_urls"], IMAGE_URLS[:1])
        # 保存的擷取 log 以原始文字檢查，不經過 JSON 解析，任何寫進去的網址都找得到
        stored_log_text = backend.s3.read_bytes(logs_key(URL_MARKER_JOB_ID)).decode("utf-8")
        self.assertIn(URL_MARKER_JOB_ID, stored_log_text)
        self.assertNotIn(URL_MARKER, stored_log_text)
        # DEBUG_MODE 開啟時 debug 訊息會印到標準輸出，確認有印，「標準輸出不含網址」才有意義
        self.assertIn("[DEBUG]", output)
        self.assertNotIn(URL_MARKER, output)

    # spectra-scenario: backend-photo-extraction / Query a stored regular job
    # spectra-scenario: backend-photo-extraction / Query a stored regular job / stored states
    def test_query_stored_regular_job(self):
        """查詢已保存的一般任務：任務服務的 GET /api/jobs/{job_id} 回應的狀態碼與 body 依任務狀態而定，
        每個回應都帶 Cache-Control: no-store，而且完全不寫入 S3"""
        for case in STORED_STATE_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                stored_key = results_key(STORED_JOB_ID)
                stored_document = build_job_document(STORED_JOB_ID, case.status, case.result)
                backend.s3.seed_json(stored_key, stored_document)

                response = self.query_job_status(backend, STORED_JOB_ID)

                self.assertEqual(response["statusCode"], case.http_status)
                self.assertEqual(response_body(response), case.body)
                self.assertEqual(response["headers"]["Cache-Control"], NO_STORE)
                self.assertEqual(backend.s3.written_keys(), [])
                self.assertEqual(backend.lambda_client.invocations, [])
                self.assertEqual(backend.lambda_client.sync_invocations, [])
                self.assertEqual(backend.s3.read_json(stored_key), stored_document)
                self.assert_single_bucket(backend)

    # spectra-scenario: backend-photo-extraction / Reject a status query without a job ID
    def test_reject_status_query_without_job_id(self):
        """任務服務的 GET /api/jobs/{job_id} 的 pathParameters 是 {"job_id": ""} 時回 HTTP 400，完全不讀寫 S3，已保存的任務不受影響"""
        backend = install_backend_fakes(self)
        stored_key = results_key(STORED_JOB_ID)
        stored_document = build_job_document(STORED_JOB_ID)
        backend.s3.seed_json(stored_key, stored_document)

        response = self.query_job_status(backend, "")

        self.assertEqual(response["statusCode"], 400)
        self.assertEqual(response_body(response), {"error": "缺少 job_id 參數"})
        self.assertEqual(response["headers"]["Cache-Control"], NO_STORE)
        # 缺少識別碼時不讀、也不寫任何 S3 物件（seed_json 與 read_json 是測試自己的準備與檢查，不算在呼叫裡）
        self.assertEqual(backend.s3.calls, [])
        self.assertEqual(backend.lambda_client.invocations, [])
        self.assertEqual(backend.s3.read_json(stored_key), stored_document)

    # spectra-scenario: backend-photo-extraction / Report an unknown job
    def test_report_unknown_job(self):
        """S3 回報任務文件不存在（NoSuchKey）時，這個任務的 GET /api/jobs/{job_id} 回 HTTP 404"""
        backend = install_backend_fakes(self)
        self.assertEqual(backend.s3.keys(), [])

        response = self.query_job_status(backend, MISSING_JOB_ID)

        self.assertEqual(response["statusCode"], 404)
        self.assertEqual(response_body(response), {"error": "任務不存在"})
        self.assertEqual(response["headers"]["Cache-Control"], NO_STORE)
        self.assertEqual(len(backend.s3.calls_to("get_object", results_key(MISSING_JOB_ID))), 1)
        self.assertEqual(backend.s3.written_keys(), [])
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-photo-extraction / Propagate an S3 error other than a missing job
    def test_propagate_s3_error_other_than_missing_job(self):
        """讀取任務文件得到 AccessDenied 時，任務服務的入口以這個錯誤結束（函式錯誤），不能被當成任務不存在，也不寫入 S3"""
        backend = install_backend_fakes(self)
        locked_key = results_key(LOCKED_JOB_ID)
        backend.s3.seed_json(locked_key, build_job_document(LOCKED_JOB_ID))
        backend.s3.fail("get_object", locked_key, "AccessDenied", 403)

        with self.assertRaises(ClientError) as raised:
            self.query_job_status(backend, LOCKED_JOB_ID)

        self.assertEqual(raised.exception.response["Error"]["Code"], "AccessDenied")
        self.assertEqual(backend.s3.written_keys(), [])
        self.assert_single_bucket(backend)


if __name__ == "__main__":
    unittest.main()
