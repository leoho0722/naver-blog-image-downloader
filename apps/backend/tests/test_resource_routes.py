"""任務服務與打包服務的 HTTP 路由測試：驗證 spec backend-job-service 的 GET /api/jobs/{job_id}，
以及 spec backend-image-packaging 的 POST /api/packages 與 GET /api/packages/{package_id}

API Gateway 的 HTTP 請求（事件裡有 requestContext.http）送進服務的入口後，由該服務的路由模組依 routeKey 處理。

任務服務（routes.jobs）的測試直接把事件交給任務服務的入口（Backend.handle_event_at(Entry.JOB_SERVICE, ...)），涵蓋：
- 任務進度：範例表 Job status responses 的十一列（含三列沒有 parser 的任務），狀態碼與內容等於表中列的值，每個回應都帶 Cache-Control: no-store，
  逾期的處理中任務被收斂成失敗並寫回，其餘列沒有任何 S3 寫入
- 文章不存在：失敗種類是 article_not_found 的任務回 404 並帶 error，其他失敗種類與形狀不對的結果照舊回 500
- 缺少任務識別碼：pathParameters 缺少、是空物件、job_id 是空字串（以及其他不能用的形狀）都回 400，而且完全沒有讀 S3
- 不讀請求內容：body 不是合法 JSON 也照常回應
- 未知路由：routeKey 不認得（或不是字串）回 404，沒有讀 S3，並留下一筆 http_route_unknown 紀錄
- Cache-Control 不外漏：同一個行程裡，任務服務回應過 GET 之後，回應 POST /api/photos（帶 Idempotency-Key 的提交）仍然沒有 Cache-Control
- 內部請求：沒有 requestContext.http 的事件交給任務服務的內部 API

打包服務（routes.packages）的測試把事件交給打包服務的入口（Backend.handle_event_at(Entry.PACKAGER, ...)），涵蓋：
- 十一種結果：範例表 Package route responses 的十一列，狀態碼與內容等於表中列的值；建立或重用打包、派送 worker、
  呼叫任務服務的次數也都斷言；只有 GET 路由多帶 Cache-Control: no-store
- 任務服務忙碌：任務服務被節流時回 503，沒有建立打包、沒有派送 worker
- 被擋下的請求：請求內容不合格、識別碼缺少或不是字串，都回 400，不讀寫 S3、不呼叫任何 Lambda
- Cache-Control 不外漏：GET 路由的回應帶它，同一個行程之後的 POST 路由回應不帶
- 其他錯誤：讀打包文件時 S3 拒絕存取，這次呼叫以例外結束，不回 HTTP 回應
- 未知路由：routeKey 不認得（或不是字串）回 404，沒有讀 S3，並留下一筆 http_route_unknown 紀錄
- 打包規則：路由直接呼叫 packager.service 的 request_package 與 get_status，交給它們請求的 job_id、原樣的 indices 與 context
  （或 package_id）
- 入口分辨事件種類：HTTP 請求即使帶著 op 欄位也照樣走路由（回 404 與 http_route_unknown，不是被忽略）；
  事件同時像 HTTP 請求又帶 _async_worker 時，先當成 worker 事件（被忽略的 worker 事件與其他不屬於打包服務的事件，
  由 tests/test_packager_service.py 驗證）

S3 與 Lambda 都是記憶體替身，不會連到真正的 AWS。時間一律用固定時鐘。
"""

import contextlib
import io
import json
import unittest
import uuid
from collections.abc import Callable
from dataclasses import dataclass
from typing import Any
from unittest import mock

from botocore.exceptions import ClientError
from flow_fakes import SYNC_THROTTLED, api_request, event_json_lines, freeze_time, response_body
from flow_wiring import (
    JOB_SERVICE_FUNCTION_NAME,
    PACKAGER_FUNCTION_ARN,
    Backend,
    Entry,
    install_backend_fakes,
    packager_context,
)

import helper
import routes.packages as package_routes
from packager import service as package_service
from packager.selection import cache_key as package_cache_key
from response_builder import CORS_HEADERS

# 事先保存的任務 ID
JOB_ID = "job-1"
# 不存在的任務 ID：S3 裡沒有這個任務
MISSING_JOB_ID = "missing"
# 事先保存的任務所屬的部落格文章網址
BLOG_URL = "https://blog.naver.com/user/1"
# 任務的建立時間（UTC 秒），也是每個測試固定時鐘的起點
CREATED_AT = 1_000
# 任務文件的 expires_at（UTC 秒）：建立時間再加 300 秒；現在時間到達（含）這個值，處理中的任務就算逾期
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
# 錯誤訊息：找不到指定的任務
NOT_FOUND_MESSAGE = "任務不存在"
# 文章不存在的任務回給使用者的說明
ARTICLE_NOT_FOUND_MESSAGE = "找不到這篇文章，可能已被刪除，或網址有誤。"
# 錯誤訊息：任務資料格式錯誤，無法查詢狀態
MALFORMED_MESSAGE = "任務資料格式錯誤，無法查詢狀態。"
# 錯誤訊息：請求沒有帶可用的任務識別碼
MISSING_JOB_ID_MESSAGE = "缺少 job_id 參數"

# 任務進度路由的路由鍵：API Gateway 事件的 routeKey 就是這個值
JOB_ROUTE_KEY = "GET /api/jobs/{job_id}"
# 沒有路徑參數的測試所用的請求路徑：識別碼缺少，所以路徑裡也沒有識別碼
JOB_PATH_WITHOUT_ID = "/api/jobs/"
# 提交文章的請求路徑：打包服務不認得它，會回 404（任務服務認得它，見 test_regular_job_submission.py）
PHOTOS_PATH = "/api/photos"
# 提交文章時帶的 Idempotency-Key（小寫 UUID，版本 4、變體 8，與 spec 範例相同）：任務服務把它當成新任務的 job_id
SUBMISSION_KEY = "00000000-0000-4000-8000-000000000041"
# 打包服務的路由鍵：任務服務不認得它，會回 404
PACKAGES_ROUTE_KEY = "POST /api/packages"
# 打包服務的請求路徑
PACKAGES_PATH = "/api/packages"
# 任務進度路由每個回應都要帶的快取標頭名稱
CACHE_CONTROL = "Cache-Control"
# 任務進度路由的快取標頭值：不快取，每次都要重新查詢
NO_STORE = "no-store"
# 未知路由時，任務服務印出的紀錄的事件名稱
UNKNOWN_ROUTE_EVENT = "http_route_unknown"


def job_key(job_id: str) -> str:
    """回傳任務文件在 S3 的位置"""
    return f"jobs/{job_id}/{job_id}_results.json"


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


def build_regular_job(*, status: str = "processing", result: dict | None = None, expires_at: Any = EXPIRES_AT) -> dict:
    """組出事先放進 S3 的一般任務文件（parser 是 regular）

    Args:
        status: 任務狀態，預設是處理中
        result: 任務結果，預設是還沒有結果
        expires_at: 期限，預設是整數；可以放整數以外的值，模擬格式錯誤的任務文件
    """
    return {
        "job_id": JOB_ID,
        "status": status,
        "blog_url": BLOG_URL,
        "result": result,
        "created_at": CREATED_AT,
        "parser": "regular",
        "expires_at": expires_at,
    }


def build_job_without_parser(*, status: str = "processing", result: dict | None = None) -> dict:
    """組出事先放進 S3 的任務文件：沒有 parser 欄位，其餘欄位和一般任務文件相同（期限 expires_at 是整數）

    Args:
        status: 任務狀態，預設是處理中
        result: 任務結果，預設是還沒有結果
    """
    job = build_regular_job(status=status, result=result)
    del job["parser"]
    return job


def build_regular_job_without_expires_at() -> dict:
    """組出事先放進 S3、還在處理中、parser 是 regular、沒有 expires_at 的一般任務文件（無法判斷期限，是任務資料格式錯誤）"""
    job = build_regular_job()
    del job["expires_at"]
    return job


def build_job_without_parser_and_expires_at() -> dict:
    """組出事先放進 S3、還在處理中、沒有 parser、也沒有 expires_at 的任務文件（無法判斷期限，是任務資料格式錯誤）"""
    job = build_job_without_parser()
    del job["expires_at"]
    return job


def build_ai_job(*, expires_at: Any) -> dict:
    """組出事先放進 S3、還在處理中的 AI 任務文件（parser 是 ai）

    Args:
        expires_at: 期限；可以放整數以外的值，模擬格式錯誤的任務文件
    """
    return {
        "job_id": JOB_ID,
        "status": "processing",
        "blog_url": BLOG_URL,
        "result": None,
        "created_at": CREATED_AT,
        "parser": "ai",
        "expires_at": expires_at,
        "dispatch_confirmed_at": None,
        "worker_claimed_at": None,
    }


def job_status_event(path_parameters: Any, *, path: str = JOB_PATH_WITHOUT_ID) -> dict:
    """組出任務進度路由的 API Gateway 事件：GET、沒有請求內容、routeKey 是 GET /api/jobs/{job_id}

    Args:
        path_parameters: 事件的 pathParameters；None 代表事件沒有這個欄位
        path: 請求路徑；識別碼放在 path_parameters，路徑本身不影響路由
    """
    return api_request(None, path=path, method="GET", route_key=JOB_ROUTE_KEY, path_parameters=path_parameters)


def existing_job_event(job_id: str) -> dict:
    """組出查詢某個任務進度的事件：識別碼放在 pathParameters.job_id，路徑與路徑參數一致"""
    return job_status_event({"job_id": job_id}, path=f"/api/jobs/{job_id}")


def call_job_service(backend: Backend, event: Any) -> tuple[Any, str]:
    """把事件交給任務服務的入口，回傳入口的回傳值與這次呼叫印到標準輸出的文字

    印出的文字用來確認 http_route_unknown 紀錄真的印成一行 JSON，也讓測試輸出不被紀錄蓋滿。

    Args:
        backend: 接上替身的後端
        event: 要交給任務服務入口的事件
    """
    output = io.StringIO()
    with contextlib.redirect_stdout(output):
        response = backend.handle_event_at(Entry.JOB_SERVICE, event)
    return response, output.getvalue()


def unknown_route_entries() -> list[dict]:
    """列出目前 log list 裡所有 http_route_unknown 紀錄（每次呼叫入口會先清空 log list，所以只有最近一次呼叫的）"""
    return [entry for entry in helper.get_logs() if entry.get("event") == UNKNOWN_ROUTE_EVENT]


@dataclass(frozen=True)
class StatusCase:
    """範例表「Job status responses」的一列：事先保存的狀態、現在時間，以及預期的狀態碼與回應內容"""

    # 子測試名稱
    name: str
    # 事先保存的任務文件；None 代表 S3 裡沒有這個任務
    stored_job: dict | None
    # 請求帶的任務 ID
    job_id: str
    # 這一列固定的現在時間（UTC 秒）
    now: int
    # 預期的 HTTP 狀態碼
    status_code: int
    # 預期的完整回應內容（解析後的 JSON）
    body: dict
    # 這一列會不會把逾期的處理中任務收斂成失敗並寫回 S3：會的話只寫任務文件這一份物件，不會的話完全沒有 S3 寫入
    settles_job: bool = False


# 範例表「Job status responses」的十一列，順序與 spec 相同：處理中、已完成、逾期、不存在、任務資料格式錯誤
# （AI 任務一列，一般任務三列：expires_at 缺少、是布林值、是字串），
# 再加上三列沒有 parser 的任務：已完成、已失敗、處理中而沒有 expires_at（任務資料格式錯誤）
STATUS_CASES = (
    StatusCase(
        name="processing_regular_job_with_deadline_ahead",
        stored_job=build_regular_job(),
        job_id=JOB_ID,
        now=TEN_SECONDS_BEFORE_DEADLINE,
        status_code=200,
        body={"job_id": JOB_ID, "status": "processing"},
    ),
    StatusCase(
        name="completed_regular_job_with_two_image_urls",
        stored_job=build_regular_job(status="completed", result=completed_result()),
        job_id=JOB_ID,
        now=PAST_DEADLINE,
        status_code=200,
        body={"job_id": JOB_ID, "status": "completed", "result": completed_result()},
    ),
    StatusCase(
        name="processing_regular_job_past_deadline",
        stored_job=build_regular_job(),
        job_id=JOB_ID,
        now=PAST_DEADLINE,
        status_code=500,
        body={"job_id": JOB_ID, "status": "failed", "result": timeout_result(PAST_DEADLINE_ELAPSED)},
        settles_job=True,
    ),
    StatusCase(
        name="missing_job",
        stored_job=None,
        job_id=MISSING_JOB_ID,
        now=CREATED_AT,
        status_code=404,
        body={"error": NOT_FOUND_MESSAGE},
    ),
    StatusCase(
        name="processing_ai_job_with_unreadable_expires_at",
        stored_job=build_ai_job(expires_at="soon"),
        job_id=JOB_ID,
        now=PAST_DEADLINE,
        status_code=500,
        body={"error": MALFORMED_MESSAGE},
    ),
    StatusCase(
        name="processing_regular_job_without_expires_at",
        stored_job=build_regular_job_without_expires_at(),
        job_id=JOB_ID,
        now=PAST_DEADLINE,
        status_code=500,
        body={"error": MALFORMED_MESSAGE},
    ),
    StatusCase(
        name="processing_regular_job_with_a_boolean_expires_at",
        stored_job=build_regular_job(expires_at=True),
        job_id=JOB_ID,
        now=PAST_DEADLINE,
        status_code=500,
        body={"error": MALFORMED_MESSAGE},
    ),
    StatusCase(
        name="processing_regular_job_with_a_text_expires_at",
        stored_job=build_regular_job(expires_at="1300"),
        job_id=JOB_ID,
        now=PAST_DEADLINE,
        status_code=500,
        body={"error": MALFORMED_MESSAGE},
    ),
    StatusCase(
        name="completed_job_without_parser_with_two_image_urls",
        stored_job=build_job_without_parser(status="completed", result=completed_result()),
        job_id=JOB_ID,
        now=PAST_DEADLINE,
        status_code=200,
        body={"job_id": JOB_ID, "status": "completed", "result": completed_result()},
    ),
    StatusCase(
        name="failed_job_without_parser_with_timeout_error",
        stored_job=build_job_without_parser(status="failed", result=timeout_result(PAST_DEADLINE_ELAPSED)),
        job_id=JOB_ID,
        now=PAST_DEADLINE,
        status_code=500,
        body={"job_id": JOB_ID, "status": "failed", "result": timeout_result(PAST_DEADLINE_ELAPSED)},
    ),
    StatusCase(
        name="processing_job_without_parser_and_without_expires_at",
        stored_job=build_job_without_parser_and_expires_at(),
        job_id=JOB_ID,
        now=PAST_DEADLINE,
        status_code=500,
        body={"error": MALFORMED_MESSAGE},
    ),
)


@dataclass(frozen=True)
class FailureCategoryCase:
    """範例表「失敗種類與狀態碼」的一列：已失敗任務的種類與保存的結果，以及預期的狀態碼與 error"""

    # 子測試名稱
    name: str
    # 任務的 parser
    parser: str
    # 保存的結果
    result: Any
    # 預期的 HTTP 狀態碼
    status_code: int
    # 預期回應最上層的 error；None 代表回應沒有這個欄位
    error: str | None


# 範例表「失敗種類與狀態碼」的六列，再加上兩列 errors 形狀不對的結果：說明改用固定的那一句，不拋出例外
FAILURE_CATEGORY_CASES = (
    FailureCategoryCase(
        name="regular_article_not_found",
        parser="regular",
        result={"failure_category": "article_not_found", "errors": [ARTICLE_NOT_FOUND_MESSAGE]},
        status_code=404,
        error=ARTICLE_NOT_FOUND_MESSAGE,
    ),
    FailureCategoryCase(
        name="ai_article_not_found",
        parser="ai",
        result={"failure_category": "article_not_found", "errors": [ARTICLE_NOT_FOUND_MESSAGE]},
        status_code=404,
        error=ARTICLE_NOT_FOUND_MESSAGE,
    ),
    FailureCategoryCase(
        name="article_not_found_without_errors",
        parser="regular",
        result={"failure_category": "article_not_found", "errors": []},
        status_code=404,
        error=ARTICLE_NOT_FOUND_MESSAGE,
    ),
    FailureCategoryCase(
        name="other_category",
        parser="regular",
        result={"failure_category": "other", "errors": ["失敗"]},
        status_code=500,
        error=None,
    ),
    FailureCategoryCase(
        name="category_is_a_list",
        parser="regular",
        result={"failure_category": ["article_not_found"], "errors": ["失敗"]},
        status_code=500,
        error=None,
    ),
    FailureCategoryCase(
        name="result_is_a_list",
        parser="regular",
        result=["article_not_found"],
        status_code=500,
        error=None,
    ),
    FailureCategoryCase(
        name="errors_is_not_a_list",
        parser="regular",
        result={"failure_category": "article_not_found", "errors": 5},
        status_code=404,
        error=ARTICLE_NOT_FOUND_MESSAGE,
    ),
    FailureCategoryCase(
        name="errors_are_blank_or_not_strings",
        parser="regular",
        result={"failure_category": "article_not_found", "errors": [None, "  ", "第三則"]},
        status_code=404,
        error="第三則",
    ),
)

# 範例表「Missing job identifiers」的三列：子測試名稱與事件的 pathParameters（None 代表事件沒有這個欄位）
MISSING_IDENTIFIER_CASES = (
    ("path_parameters_absent", None),
    ("path_parameters_empty_object", {}),
    ("job_id_empty_string", {"job_id": ""}),
)

# 其他不能用的 pathParameters 形狀：pathParameters 不是物件，或 job_id 不是非空字串。
# 事先保存的任務 ID 是 JOB_ID，這些形狀如果被誤當成有識別碼，就會讀到任務、S3 呼叫也不會是空的
UNUSABLE_PATH_PARAMETERS = (
    ("path_parameters_none", None),
    ("path_parameters_string", JOB_ID),
    ("path_parameters_list", [JOB_ID]),
    ("job_id_integer", {"job_id": 123}),
    ("job_id_null", {"job_id": None}),
    ("job_id_boolean", {"job_id": True}),
    ("job_id_list", {"job_id": [JOB_ID]}),
    ("job_id_object", {"job_id": {"id": JOB_ID}}),
    ("other_parameter_name", {"id": JOB_ID}),
)

# 代表「事件裡根本沒有 routeKey 這個欄位」的標記：不能用 None，因為 routeKey 是 null 是另一種情況
ROUTE_KEY_ABSENT = object()

# 不是字串（或根本沒有）的 routeKey：一律當成未知路由。每一列是子測試名稱與事件的 routeKey，
# 值是 ROUTE_KEY_ABSENT 代表要把事件的 routeKey 欄位刪掉
NON_STRING_ROUTE_KEYS = (
    ("absent", ROUTE_KEY_ABSENT),
    ("null", None),
    ("integer", 5),
    ("list", [JOB_ROUTE_KEY]),
    ("object", {"route": JOB_ROUTE_KEY}),
)


class JobStatusRouteTests(unittest.TestCase):
    """GET /api/jobs/{job_id}：任務進度、缺少識別碼、不讀請求內容"""

    def setUp(self):
        """固定時間在任務建立的時間；需要調整現在時間時，用 self.clock"""
        self.clock = freeze_time(self, CREATED_AT)

    def backend_with_job(self, case: StatusCase) -> Backend:
        """建立一個全新的後端，並依範例表的這一列放好任務、固定現在時間

        每次都換一個全新的後端：逾期的任務會被收斂成失敗並寫回，各列共用同一份存放資料，前一列的寫入會影響後一列。

        Args:
            case: 範例表的一列
        """
        backend = install_backend_fakes(self)
        if case.stored_job is not None:
            backend.s3.seed_json(job_key(case.job_id), case.stored_job)
        self.clock.set(case.now)
        return backend

    def assert_missing_identifier_response(self, backend: Backend, response: dict):
        """檢查缺少任務識別碼的回應：400、固定的錯誤訊息、帶 Cache-Control: no-store，而且完全沒有讀 S3

        Args:
            backend: 接上替身的後端
            response: 任務服務入口回傳的 HTTP 回應
        """
        self.assertEqual(response["statusCode"], 400)
        self.assertEqual(response_body(response), {"error": MISSING_JOB_ID_MESSAGE})
        self.assertEqual(response["headers"][CACHE_CONTROL], NO_STORE)
        self.assertEqual(backend.s3.calls, [], "缺少識別碼時不該讀或寫任何 S3 物件")
        self.assertEqual(backend.lambda_client.invocations, [])
        self.assertEqual(backend.lambda_client.sync_invocations, [])

    # spectra-scenario: backend-job-service / Answer the job status route for each stored job
    # spectra-scenario: backend-job-service / Answer the job status route for each stored job / Job status responses
    def test_job_status_route_answers_each_stored_job(self):
        """範例表十一列各用一個全新的後端：回應的狀態碼與內容等於表中列的值，每個回應都帶 Cache-Control: no-store

        其餘標頭只有一般的 CORS 標頭。逾期的處理中任務被收斂成失敗並寫回（只寫任務文件這一份物件），
        其他列的 S3 沒有任何寫入，保存的任務原樣不變；任務服務沒有呼叫任何 Lambda。
        """
        for case in STATUS_CASES:
            with self.subTest(case_name=case.name):
                backend = self.backend_with_job(case)

                response = backend.handle_event_at(Entry.JOB_SERVICE, existing_job_event(case.job_id))

                self.assertEqual(unknown_route_entries(), [], "認得的路由不該留下 http_route_unknown 紀錄")
                self.assertEqual(response["statusCode"], case.status_code)
                self.assertEqual(response_body(response), case.body)
                self.assertEqual(response["headers"], {**CORS_HEADERS, CACHE_CONTROL: NO_STORE})

                if case.settles_job:
                    self.assertEqual(backend.s3.written_keys(), [job_key(case.job_id)])
                else:
                    self.assertEqual(backend.s3.written_keys(), [], "不需要收斂的任務不該被寫入")
                    if case.stored_job is not None:
                        self.assertEqual(backend.s3.read_json(job_key(case.job_id)), case.stored_job)
                self.assertEqual(backend.lambda_client.invocations, [])
                self.assertEqual(backend.lambda_client.sync_invocations, [])

    def test_expired_job_is_settled_as_failed_with_the_timeout_message(self):
        """期限已過的處理中任務：任務進度路由回 500 並帶逾時錯誤訊息，保存的任務也被改成失敗（只寫一次）"""
        case = next(item for item in STATUS_CASES if item.name == "processing_regular_job_past_deadline")
        backend = self.backend_with_job(case)

        response = backend.handle_event_at(Entry.JOB_SERVICE, existing_job_event(JOB_ID))

        self.assertEqual(response["statusCode"], 500)
        self.assertEqual(response_body(response)["result"]["errors"], [TIMEOUT_ERROR])
        stored = backend.s3.read_json(job_key(JOB_ID))
        self.assertEqual(stored["status"], "failed")
        self.assertEqual(backend.s3.written_keys(), [job_key(JOB_ID)])

    # spectra-scenario: backend-job-service / 文章不存在的任務回 404
    # spectra-scenario: backend-job-service / 文章不存在的任務回 404 / 失敗種類與狀態碼
    def test_answer_404_only_for_a_job_whose_article_does_not_exist(self):
        """文章不存在的任務回 404 並在最上層帶 error；其他失敗照舊回 500、沒有 error。結果都原樣回傳，不寫入 S3"""
        for case in FAILURE_CATEGORY_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                stored_job = build_regular_job(status="failed", result=case.result) | {"parser": case.parser}
                backend.s3.seed_json(job_key(JOB_ID), stored_job)

                response = backend.handle_event_at(Entry.JOB_SERVICE, existing_job_event(JOB_ID))

                self.assertEqual(response["statusCode"], case.status_code)
                expected_body = {"job_id": JOB_ID, "status": "failed", "result": case.result}
                if case.error is not None:
                    expected_body["error"] = case.error
                self.assertEqual(response_body(response), expected_body)
                self.assertEqual(response["headers"][CACHE_CONTROL], NO_STORE)
                self.assertEqual(backend.s3.written_keys(), [])

    # spectra-scenario: backend-job-service / Reject a job status request without a job identifier
    # spectra-scenario: backend-job-service / Reject a job status request without a job identifier / Missing job identifiers
    def test_missing_job_identifier_gets_400_without_reading_s3(self):
        """範例表三種缺少識別碼：回 400、帶 Cache-Control: no-store，沒有讀任何 S3 物件（即使 S3 裡有任務）"""
        for name, path_parameters in MISSING_IDENTIFIER_CASES:
            with self.subTest(case_name=name):
                backend = install_backend_fakes(self)
                backend.s3.seed_json(job_key(JOB_ID), build_regular_job(status="completed", result=completed_result()))

                response = backend.handle_event_at(Entry.JOB_SERVICE, job_status_event(path_parameters))

                self.assert_missing_identifier_response(backend, response)

    # spectra-scenario: backend-job-service / Reject a job status request without a job identifier
    def test_unusable_job_identifier_shapes_get_400_without_reading_s3(self):
        """pathParameters 不是物件，或 job_id 不是非空字串（數字、null、布林、清單、物件）一樣回 400，不拋例外"""
        for name, path_parameters in UNUSABLE_PATH_PARAMETERS:
            with self.subTest(case_name=name):
                backend = install_backend_fakes(self)
                backend.s3.seed_json(job_key(JOB_ID), build_regular_job(status="completed", result=completed_result()))
                event = job_status_event(None)
                event["pathParameters"] = path_parameters

                response = backend.handle_event_at(Entry.JOB_SERVICE, event)

                self.assert_missing_identifier_response(backend, response)

    # spectra-scenario: backend-job-service / Ignore the request body of the job status route
    def test_request_body_is_not_read(self):
        """事件的 body 是不合法的 JSON 文字（{not json）時，仍照任務的狀態回 200，不回請求內容格式錯誤"""
        backend = install_backend_fakes(self)
        backend.s3.seed_json(job_key(JOB_ID), build_regular_job(status="completed", result=completed_result()))
        event = existing_job_event(JOB_ID)
        event["body"] = "{not json"

        response = backend.handle_event_at(Entry.JOB_SERVICE, event)

        self.assertEqual(response["statusCode"], 200)
        self.assertEqual(
            response_body(response),
            {"job_id": JOB_ID, "status": "completed", "result": completed_result()},
        )
        self.assertEqual(response["headers"][CACHE_CONTROL], NO_STORE)


class UnknownRouteTests(unittest.TestCase):
    """任務服務收到不認得的路由：回 404、不讀 S3、留下 http_route_unknown 紀錄"""

    def setUp(self):
        """固定時間在任務建立的時間，並換上全部替身"""
        freeze_time(self, CREATED_AT)
        self.backend = install_backend_fakes(self)

    def assert_unknown_route_response(self, response: Any, output: str, *, route_key: Any, path: str):
        """檢查未知路由的結果：404 與固定格式的訊息、沒有讀 S3、剛好一筆 http_route_unknown 紀錄

        Args:
            response: 任務服務入口回傳的 HTTP 回應
            output: 這次呼叫印到標準輸出的文字
            route_key: 事件的 routeKey，紀錄的 route_key 欄位應該等於它；事件沒有 routeKey 時是 None
            path: 去掉 stage 前綴之後的請求路徑，404 訊息要帶它
        """
        self.assertEqual(response["statusCode"], 404)
        self.assertEqual(response_body(response), {"error": f"未知的路徑: {path}"})
        self.assertEqual(self.backend.s3.calls, [], "未知路由不該讀或寫任何 S3 物件")
        self.assertEqual(self.backend.lambda_client.invocations, [])
        self.assertEqual(self.backend.lambda_client.sync_invocations, [])

        entries = unknown_route_entries()
        self.assertEqual(len(entries), 1, "應該剛好一筆 http_route_unknown 紀錄")
        self.assertEqual(entries[0]["route_key"], route_key)
        printed = event_json_lines(output, UNKNOWN_ROUTE_EVENT)
        self.assertEqual(len(printed), 1, "紀錄應該印成剛好一行 JSON")
        self.assertEqual(json.loads(printed[0]), {"event": UNKNOWN_ROUTE_EVENT, "route_key": route_key})

    # spectra-scenario: backend-job-service / Answer an unknown route with 404
    def test_unknown_route_key_gets_404_and_a_log_entry(self):
        """打包服務的路由（POST /api/packages）送進任務服務：回 404 與請求路徑，沒有讀 S3，並留下 http_route_unknown 紀錄

        也確認路徑帶 stage 前綴（/default/api/packages）時，訊息裡的路徑已去掉前綴。
        """
        staged_event = api_request(
            {}, path=f"/default{PACKAGES_PATH}", method="POST", stage="default", route_key=PACKAGES_ROUTE_KEY
        )
        cases = (
            ("without_stage_prefix", api_request({}, path=PACKAGES_PATH, method="POST")),
            ("with_stage_prefix", staged_event),
        )
        for name, event in cases:
            with self.subTest(case_name=name):
                response, output = call_job_service(self.backend, event)

                self.assert_unknown_route_response(response, output, route_key=PACKAGES_ROUTE_KEY, path=PACKAGES_PATH)

    def test_route_key_that_is_not_a_string_is_an_unknown_route(self):
        """routeKey 缺少、是 null，或不是字串（數字、清單、物件）：當成未知路由回 404，留下紀錄，不拋例外

        紀錄的 route_key 欄位原樣帶事件裡的值；事件沒有 routeKey 時是 null。
        """
        for name, value in NON_STRING_ROUTE_KEYS:
            with self.subTest(case_name=name):
                event = existing_job_event(JOB_ID)
                if value is ROUTE_KEY_ABSENT:
                    del event["routeKey"]
                    expected_route_key = None
                else:
                    event["routeKey"] = value
                    expected_route_key = value

                response, output = call_job_service(self.backend, event)

                self.assert_unknown_route_response(
                    response, output, route_key=expected_route_key, path=f"/api/jobs/{JOB_ID}"
                )


class CacheHeaderScopeTests(unittest.TestCase):
    """Cache-Control 只出現在任務進度路由的回應，不會留在同一個行程的其他回應裡"""

    def setUp(self):
        """固定時間在任務建立的時間，並換上全部替身"""
        freeze_time(self, CREATED_AT)
        self.backend = install_backend_fakes(self)

    # spectra-scenario: backend-job-service / Keep the cache header out of other responses
    def test_cache_header_stays_out_of_submission_responses(self):
        """同一個行程先讓任務服務回應 GET，再讓任務服務回應 POST /api/photos（帶 Idempotency-Key 的提交）：
        後者的標頭沒有 Cache-Control

        提交的回應標頭就是一般的 CORS 標頭，共用的 CORS_HEADERS 也沒有被加上 Cache-Control。
        """
        self.backend.s3.seed_json(job_key(JOB_ID), build_regular_job(status="completed", result=completed_result()))
        submission_event = api_request(
            {"blog_url": BLOG_URL},
            path=PHOTOS_PATH,
            method="POST",
            headers={"Idempotency-Key": SUBMISSION_KEY},
        )

        job_response = self.backend.handle_event_at(Entry.JOB_SERVICE, existing_job_event(JOB_ID))
        submission_response = self.backend.handle_event_at(Entry.JOB_SERVICE, submission_event)

        self.assertEqual(job_response["headers"][CACHE_CONTROL], NO_STORE)
        self.assertEqual(submission_response["statusCode"], 202)
        self.assertNotIn(CACHE_CONTROL, submission_response["headers"])
        self.assertEqual(submission_response["headers"], dict(CORS_HEADERS))
        self.assertNotIn(CACHE_CONTROL, CORS_HEADERS)


class InternalRequestTests(unittest.TestCase):
    """任務服務只把沒有 requestContext.http 的事件當成內部請求"""

    def setUp(self):
        """固定時間在任務建立的時間，並換上全部替身"""
        freeze_time(self, CREATED_AT)
        self.backend = install_backend_fakes(self)

    def test_internal_request_goes_to_the_internal_api(self):
        """不是 HTTP 請求的事件（{"op": "get_packageable", "job_id": ...}）交給內部 API：回 ok 與任務文件，不是 HTTP 回應"""
        job = build_regular_job(status="completed", result=completed_result())
        self.backend.s3.seed_json(job_key(JOB_ID), job)

        result = self.backend.handle_event_at(Entry.JOB_SERVICE, {"op": "get_packageable", "job_id": JOB_ID})

        self.assertEqual(result, {"ok": True, "job": job})
        self.assertEqual(unknown_route_entries(), [])

    def test_http_event_with_internal_fields_is_not_an_internal_request(self):
        """HTTP 請求即使事件裡剛好也有 op 與 job_id 欄位，仍當成 HTTP 請求處理（回 404），不當成內部請求"""
        self.backend.s3.seed_json(job_key(JOB_ID), build_regular_job(status="completed", result=completed_result()))
        event = api_request({}, path=PACKAGES_PATH, method="POST")
        event.update({"op": "get_packageable", "job_id": JOB_ID})

        response, output = call_job_service(self.backend, event)

        self.assertEqual(response["statusCode"], 404)
        self.assertEqual(response_body(response), {"error": f"未知的路徑: {PACKAGES_PATH}"})
        self.assertEqual(self.backend.s3.calls, [], "當成 HTTP 請求處理時，不該讀任何 S3 物件")
        self.assertEqual(len(event_json_lines(output, UNKNOWN_ROUTE_EVENT)), 1)


# 建立打包路由的路由鍵：API Gateway 事件的 routeKey 就是這個值
PACKAGE_CREATE_ROUTE_KEY = "POST /api/packages"
# 查詢打包狀態路由的路由鍵
PACKAGE_STATUS_ROUTE_KEY = "GET /api/packages/{package_id}"
# 建立打包路由的請求路徑
PACKAGE_CREATE_PATH = "/api/packages"
# 事先保存的打包 ID（spec 範例使用 p1）
STORED_PACKAGE_ID = "p1"
# 沒有保存過的打包 ID（spec 範例使用 unknown-package）
UNKNOWN_PACKAGE_ID = "unknown-package"
# 沒有保存過的任務 ID（spec 範例使用 missing-job）
NO_SUCH_JOB_ID = "missing-job"
# 事先保存的打包文件預設記的快取鍵，格式與後端產生的相同（16 個小寫十六進位字元），但和任何任務、照片選擇都對不上；
# 要讓快取命中的打包，改用依任務與照片選擇算出來的鍵
STORED_CACHE_KEY = "0123456789abcdef"
# 已完成打包保存的檔案數：任務保存的圖片數
COMPLETED_FILE_COUNT = len(IMAGE_URLS)
# 已完成打包保存的 ZIP 大小（位元組）
COMPLETED_FILE_SIZE = 1234
# 打包文件裡舊的下載網址：後端每次都會重新簽發網址，所以回應裡的網址不能等於它
STALE_DOWNLOAD_URL = "https://stale.example/old-download"
# 已完成打包保存的結果：檔案數、ZIP 大小與舊的下載網址
COMPLETED_PACKAGE_RESULT = {
    "file_count": COMPLETED_FILE_COUNT,
    "file_size": COMPLETED_FILE_SIZE,
    "download_url": STALE_DOWNLOAD_URL,
}
# 失敗的打包保存的錯誤訊息（spec 範例使用的文字）
PACKAGE_FAILURE_MESSAGE = "部分圖片下載失敗"
# 錯誤訊息：indices 不是整數陣列
INVALID_INDICES_MESSAGE = "照片選擇格式錯誤，請重新選擇照片後再試一次。"
# 錯誤訊息：AI 任務還在處理中，不能打包
AI_PROCESSING_MESSAGE = "AI 解析尚未完成，請稍後再試。"
# 錯誤訊息：任務資料格式錯誤（期限讀不懂），無法打包
PACKAGE_MALFORMED_MESSAGE = "任務資料格式錯誤，無法打包。"
# 錯誤訊息：找不到指定的打包
PACKAGE_NOT_FOUND_MESSAGE = "打包任務不存在"
# 錯誤訊息：打包服務或任務服務沒有並行名額
PACKAGE_BUSY_MESSAGE = "打包服務忙碌中，請稍後再試。"
# 錯誤訊息：請求沒有帶可用的打包識別碼
MISSING_PACKAGE_ID_MESSAGE = "缺少 package_id 參數"
# 錯誤訊息：請求內容不是合法的 JSON 物件
MALFORMED_BODY_TEXT = "請求內容格式錯誤，請檢查輸入後再試一次。"
# 比對用的標記：新建立的打包 ID 每次都是隨機產生，換成這個標記再比對
PACKAGE_ID_MARK = "<新建立的打包 ID>"
# 比對用的標記：已完成打包每次都會重新簽發下載網址，確認它是新簽發的之後換成這個標記
DOWNLOAD_URL_MARK = "<新簽發的下載網址>"
# 打包服務忽略不負責的 worker 事件時印出的紀錄的事件名稱
IGNORED_WORKER_EVENT = "worker_event_ignored"
# 打包服務忽略不屬於它的事件（例如內部請求）時印出的紀錄的事件名稱；HTTP 請求不該留下它
IGNORED_EVENT = "event_ignored"
# 代表「事件裡根本沒有 pathParameters 這個欄位」的標記：不能用 None，因為 pathParameters 是 null 是另一種情況
PATH_PARAMETERS_ABSENT = object()


def package_state_key(package_id: str) -> str:
    """回傳打包文件在 S3 的位置"""
    return f"packages/{package_id}/{package_id}_results.json"


def package_zip_key(package_id: str) -> str:
    """回傳打包 ZIP 在 S3 的位置"""
    return f"packages/{package_id}/images.zip"


def cache_index_key(cache_key: str) -> str:
    """回傳打包快取索引在 S3 的位置"""
    return f"packages/cache/{cache_key}.json"


def build_package_document(status: str, result: dict | None, *, cache_key: str = STORED_CACHE_KEY) -> dict:
    """組出事先放進 S3 的打包文件：打包 ID 是 STORED_PACKAGE_ID，屬於 JOB_ID，照片選擇是 [0]

    Args:
        status: 打包狀態
        result: 打包結果；處理中時還沒有結果
        cache_key: 打包文件記的快取鍵；預設的鍵和任何任務、照片選擇都對不上，要讓快取命中時才換成真正算出來的鍵
    """
    return {
        "package_id": STORED_PACKAGE_ID,
        "status": status,
        "job_id": JOB_ID,
        "indices": [0],
        "cache_key": cache_key,
        "result": result,
        "created_at": CREATED_AT,
    }


def seed_nothing(backend: Backend):
    """什麼都不放：S3 裡沒有任何任務與打包"""


def seed_completed_job(backend: Backend):
    """放入已完成的一般任務，保存了兩個圖片網址"""
    backend.s3.seed_json(job_key(JOB_ID), build_regular_job(status="completed", result=completed_result()))


def seed_processing_ai_job(backend: Backend):
    """放入還在處理中、期限還沒到的 AI 任務"""
    backend.s3.seed_json(job_key(JOB_ID), build_ai_job(expires_at=EXPIRES_AT))


def seed_malformed_ai_job(backend: Backend):
    """放入還在處理中、但期限讀不懂的 AI 任務：任務服務無法判斷它能不能打包"""
    backend.s3.seed_json(job_key(JOB_ID), build_ai_job(expires_at="soon"))


def seed_malformed_regular_job(backend: Backend):
    """放入還在處理中、parser 是 regular、但沒有 expires_at 的一般任務：任務服務無法判斷它能不能打包"""
    backend.s3.seed_json(job_key(JOB_ID), build_regular_job_without_expires_at())


def seed_processing_package(backend: Backend):
    """放入處理中的打包"""
    backend.s3.seed_json(package_state_key(STORED_PACKAGE_ID), build_package_document("processing", None))


def seed_completed_package(backend: Backend):
    """放入已完成的打包：檔案數、ZIP 大小與舊的下載網址都在打包文件裡"""
    document = build_package_document("completed", COMPLETED_PACKAGE_RESULT)
    backend.s3.seed_json(package_state_key(STORED_PACKAGE_ID), document)


def seed_failed_package(backend: Backend):
    """放入失敗的打包：結果裡的錯誤訊息是 PACKAGE_FAILURE_MESSAGE"""
    document = build_package_document("failed", {"error": PACKAGE_FAILURE_MESSAGE})
    backend.s3.seed_json(package_state_key(STORED_PACKAGE_ID), document)


def seed_reusable_completed_package(backend: Backend):
    """放入已完成的任務，以及一份可以重用的已完成打包（任務 JOB_ID、照片選擇 [0]）

    要讓請求命中快取，需要三樣東西：快取索引指向這份打包、打包文件是已完成、ZIP 還在。
    快取鍵用後端自己的計算規則算出來，才會和請求算出來的鍵一致。
    """
    seed_completed_job(backend)
    cache_key = package_cache_key(JOB_ID, [0])
    document = build_package_document("completed", COMPLETED_PACKAGE_RESULT, cache_key=cache_key)
    backend.s3.seed_json(package_state_key(STORED_PACKAGE_ID), document)
    backend.s3.seed_json(cache_index_key(cache_key), {"package_id": STORED_PACKAGE_ID})
    backend.s3.seed_bytes(package_zip_key(STORED_PACKAGE_ID), b"zip")


def create_event(body: dict | None) -> dict:
    """組出建立打包路由的 API Gateway 事件：POST /api/packages，請求內容是 body（None 代表沒有請求內容）"""
    return api_request(body, path=PACKAGE_CREATE_PATH, method="POST", route_key=PACKAGE_CREATE_ROUTE_KEY)


def create_event_with_text(text: str) -> dict:
    """組出請求內容是原始文字的建立打包事件：用來送不合法的 JSON 文字，api_request 只會放入合法的 JSON"""
    event = create_event(None)
    event["body"] = text
    return event


def status_event(package_id: str) -> dict:
    """組出查詢某個打包狀態的事件：識別碼放在 pathParameters.package_id，路徑與路徑參數一致，沒有請求內容"""
    return api_request(
        None,
        path=f"/api/packages/{package_id}",
        method="GET",
        route_key=PACKAGE_STATUS_ROUTE_KEY,
        path_parameters={"package_id": package_id},
    )


def status_event_with_parameters(path_parameters: Any) -> dict:
    """組出查詢打包狀態的事件，pathParameters 照指定的值放入

    Args:
        path_parameters: 事件的 pathParameters，可以是任何形狀；PATH_PARAMETERS_ABSENT 代表事件沒有這個欄位
    """
    event = api_request(None, path="/api/packages/", method="GET", route_key=PACKAGE_STATUS_ROUTE_KEY)
    if path_parameters is not PATH_PARAMETERS_ABSENT:
        event["pathParameters"] = path_parameters
    return event


def call_packaging_service(backend: Backend, event: Any) -> tuple[Any, str]:
    """把事件交給打包服務的入口，回傳入口的回傳值與這次呼叫印到標準輸出的文字

    印出的文字用來確認 http_route_unknown 與 worker_event_ignored 紀錄真的印成一行 JSON，
    也讓測試輸出不被紀錄蓋滿。

    Args:
        backend: 接上替身的後端
        event: 要交給打包服務入口的事件
    """
    output = io.StringIO()
    with contextlib.redirect_stdout(output):
        response = backend.handle_event_at(Entry.PACKAGER, event)
    return response, output.getvalue()


def sync_calls_to(backend: Backend, function_name: str) -> list:
    """列出 Lambda 替身收到的同步呼叫裡，呼叫指定函式的那幾次，依發生順序排列

    打包服務直接在自己的行程裡處理路由，不經 Lambda 同步呼叫自己；它唯一會做的同步呼叫是向任務服務確認任務能不能打包，
    所以看某一段的呼叫次數時，先依函式名稱篩選。
    """
    return [call for call in backend.lambda_client.sync_invocations if call.function_name == function_name]


def mask_package_id(text: str, package_id: str | None) -> str:
    """把文字裡新建立的打包 ID 換成固定標記，讓兩個各自產生隨機 ID 的後端可以互相比對

    使用者：test_body_fields_other_than_job_id_and_indices_are_ignored（同一個打包請求多帶欄位與不帶欄位，各用一個全新的後端，
    比對兩邊的回應、S3 內容與派送的 worker）。

    Args:
        text: 要處理的文字，例如 S3 的 key、保存的內容或派送的事件
        package_id: 這個後端新建立的打包 ID；沒有建立打包時是 None，文字原樣回傳
    """
    return text if package_id is None else text.replace(package_id, PACKAGE_ID_MARK)


def masked_body(body: dict, package_id: str | None) -> dict:
    """把回應本文裡新建立的打包 ID 換成固定標記；沒有建立打包（package_id 是 None）時原樣回傳"""
    return body if package_id is None else {**body, "package_id": PACKAGE_ID_MARK}


def storage_snapshot(backend: Backend, package_id: str | None) -> dict[str, str]:
    """拍下 S3 目前保存的全部物件：key 對應內容，新建立的打包 ID 以標記取代

    使用者：test_body_fields_other_than_job_id_and_indices_are_ignored（同一個打包請求多帶欄位與不帶欄位，各用一個全新的後端，
    比對兩邊的回應、S3 內容與派送的 worker）。
    """
    return {
        mask_package_id(key, package_id): mask_package_id(backend.s3.read_bytes(key).decode("utf-8"), package_id)
        for key in backend.s3.keys()
    }


def dispatched_workers(backend: Backend, package_id: str | None) -> list[tuple[str, str]]:
    """列出所有派送的 worker（非同步呼叫）：被呼叫的函式與事件內容，新建立的打包 ID 以標記取代

    使用者：test_body_fields_other_than_job_id_and_indices_are_ignored（同一個打包請求多帶欄位與不帶欄位，各用一個全新的後端，
    比對兩邊的回應、S3 內容與派送的 worker）。
    """
    return [
        (invocation.function_name, mask_package_id(json.dumps(invocation.payload, sort_keys=True), package_id))
        for invocation in backend.lambda_client.invocations
    ]


@dataclass(frozen=True)
class PackageRouteCase:
    """範例表「Package route responses」的一列：事先保存的資料、送給打包服務的請求，以及預期的結果"""

    # 子測試名稱
    name: str
    # 準備函式：把這一列描述的任務與打包放進 S3；每一列都用一個全新的後端，照這個函式準備
    arrange: Callable[[Backend], None]
    # 送給打包服務的 API Gateway 事件
    event: dict
    # 預期的 HTTP 狀態碼
    status_code: int
    # 預期的回應內容（解析後的 JSON）：新建立的打包 ID 與新簽發的下載網址每次都不同，以標記取代
    body: dict
    # 這一列打包服務向任務服務確認任務能不能打包的同步呼叫次數：照片選擇格式錯誤的請求與 GET 路由都不呼叫，其餘的剛好呼叫一次
    job_service_calls: int
    # 這一列會不會建立新打包：會的話寫入打包文件與快取索引、派送一個 worker；不會的話沒有任何 S3 寫入，也不派送
    creates_package: bool = False
    # 這一列是不是查詢路由（GET）：只有查詢路由的回應帶 Cache-Control: no-store
    is_status_route: bool = False


# 範例表「Package route responses」的十一列，順序與 spec 相同：
# 前七列是 POST /api/packages，後四列是 GET /api/packages/{package_id}
PACKAGE_ROUTE_CASES = (
    PackageRouteCase(
        name="new_package_for_completed_job",
        arrange=seed_completed_job,
        event=create_event({"job_id": JOB_ID, "indices": [0]}),
        status_code=202,
        body={"package_id": PACKAGE_ID_MARK, "status": "processing"},
        job_service_calls=1,
        creates_package=True,
    ),
    PackageRouteCase(
        name="reusable_completed_package",
        arrange=seed_reusable_completed_package,
        event=create_event({"job_id": JOB_ID, "indices": [0]}),
        status_code=200,
        body={
            "package_id": STORED_PACKAGE_ID,
            "status": "completed",
            "download_url": DOWNLOAD_URL_MARK,
            "file_count": COMPLETED_FILE_COUNT,
            "file_size": COMPLETED_FILE_SIZE,
        },
        job_service_calls=1,
    ),
    PackageRouteCase(
        name="invalid_indices",
        arrange=seed_completed_job,
        event=create_event({"job_id": JOB_ID, "indices": "0"}),
        status_code=400,
        body={"error": INVALID_INDICES_MESSAGE},
        job_service_calls=0,
    ),
    PackageRouteCase(
        name="job_not_found",
        arrange=seed_nothing,
        event=create_event({"job_id": NO_SUCH_JOB_ID}),
        status_code=404,
        body={"error": NOT_FOUND_MESSAGE},
        job_service_calls=1,
    ),
    PackageRouteCase(
        name="processing_ai_job",
        arrange=seed_processing_ai_job,
        event=create_event({"job_id": JOB_ID}),
        status_code=409,
        body={"error": AI_PROCESSING_MESSAGE},
        job_service_calls=1,
    ),
    PackageRouteCase(
        name="malformed_ai_job",
        arrange=seed_malformed_ai_job,
        event=create_event({"job_id": JOB_ID}),
        status_code=500,
        body={"error": PACKAGE_MALFORMED_MESSAGE},
        job_service_calls=1,
    ),
    PackageRouteCase(
        name="malformed_regular_job",
        arrange=seed_malformed_regular_job,
        event=create_event({"job_id": JOB_ID}),
        status_code=500,
        body={"error": PACKAGE_MALFORMED_MESSAGE},
        job_service_calls=1,
    ),
    PackageRouteCase(
        name="processing_package",
        arrange=seed_processing_package,
        event=status_event(STORED_PACKAGE_ID),
        status_code=200,
        body={"package_id": STORED_PACKAGE_ID, "status": "processing"},
        job_service_calls=0,
        is_status_route=True,
    ),
    PackageRouteCase(
        name="completed_package",
        arrange=seed_completed_package,
        event=status_event(STORED_PACKAGE_ID),
        status_code=200,
        body={
            "package_id": STORED_PACKAGE_ID,
            "status": "completed",
            "download_url": DOWNLOAD_URL_MARK,
            "file_count": COMPLETED_FILE_COUNT,
            "file_size": COMPLETED_FILE_SIZE,
        },
        job_service_calls=0,
        is_status_route=True,
    ),
    PackageRouteCase(
        name="failed_package",
        arrange=seed_failed_package,
        event=status_event(STORED_PACKAGE_ID),
        status_code=500,
        body={"package_id": STORED_PACKAGE_ID, "status": "failed", "error": PACKAGE_FAILURE_MESSAGE},
        job_service_calls=0,
        is_status_route=True,
    ),
    PackageRouteCase(
        name="package_not_found",
        arrange=seed_nothing,
        event=status_event(UNKNOWN_PACKAGE_ID),
        status_code=404,
        body={"error": PACKAGE_NOT_FOUND_MESSAGE},
        job_service_calls=0,
        is_status_route=True,
    ),
)


class PackageRouteResponseTests(unittest.TestCase):
    """POST /api/packages 與 GET /api/packages/{package_id}：回應、S3 寫入、派送的 worker 與呼叫任務服務的次數"""

    def setUp(self):
        """固定時間在任務建立的時間：AI 任務的期限在它之後，所以還沒逾期"""
        freeze_time(self, CREATED_AT)

    def backend_for(self, case: PackageRouteCase) -> Backend:
        """建立一個全新的後端，並依範例表的這一列放好任務與打包

        每次都換一個全新的後端：建立打包會寫入打包文件與快取索引，各列共用同一份存放資料，前一列的寫入會影響後一列。

        Args:
            case: 範例表的一列
        """
        backend = install_backend_fakes(self)
        case.arrange(backend)
        return backend

    def with_fresh_download_url_marked(self, body: dict) -> dict:
        """確認回應本文裡的下載網址是這次新簽發的（不是打包文件裡的舊網址，而且指向這份打包的 ZIP），並換成標記

        回應本文沒有下載網址時原樣回傳。

        Args:
            body: 解析後的回應本文
        """
        if "download_url" not in body:
            return body
        self.assertNotEqual(body["download_url"], STALE_DOWNLOAD_URL, "下載網址應該重新簽發")
        self.assertIn(package_zip_key(body["package_id"]), body["download_url"])
        return {**body, "download_url": DOWNLOAD_URL_MARK}

    # spectra-scenario: backend-image-packaging / Answer the package routes
    # spectra-scenario: backend-image-packaging / Answer the package routes / Package route responses
    def test_package_routes_answer_each_stored_state(self):
        """十一列各用一個全新的後端：回應的狀態碼與內容等於表中列的值，建立或重用打包、派送 worker 與呼叫任務服務的次數也符合

        - 建立打包（第 1 列）：新打包 ID 是 UUID，寫入打包文件與快取索引（依這個順序，快取鍵是 job_id 加 indices 算出來的），
          派送一個 worker：打包服務以自己的 ARN 做 Event 呼叫，事件帶新打包 ID、job_id 與 indices
        - 重用打包（第 2 列）：回傳已保存的打包 ID 與新簽發的下載網址，沒有任何 S3 寫入，也沒有派送 worker
        - 其餘各列：沒有任何 S3 寫入，也沒有派送 worker
        - 打包服務只向任務服務同步呼叫 job_service_calls 次（照片選擇格式錯誤的請求與 GET 路由不呼叫），
          不會再經 Lambda 同步呼叫打包服務自己，也沒有呼叫任何其他函式
        - 只有查詢路由（GET）的回應帶 Cache-Control: no-store，其餘回應的標頭就是一般的 CORS 標頭
        """
        for case in PACKAGE_ROUTE_CASES:
            with self.subTest(case_name=case.name):
                backend = self.backend_for(case)

                response, _ = call_packaging_service(backend, case.event)

                self.assertEqual(unknown_route_entries(), [], "認得的路由不該留下 http_route_unknown 紀錄")
                self.assertEqual(response["statusCode"], case.status_code)
                body = response_body(response)
                package_id = body["package_id"] if case.creates_package else None
                if package_id is not None:
                    self.assertEqual(str(uuid.UUID(package_id)), package_id, "新建立的打包 ID 應該是 UUID")
                self.assertEqual(self.with_fresh_download_url_marked(masked_body(body, package_id)), case.body)

                expected_headers = dict(CORS_HEADERS)
                if case.is_status_route:
                    expected_headers[CACHE_CONTROL] = NO_STORE
                self.assertEqual(response["headers"], expected_headers)

                called_functions = [call.function_name for call in backend.lambda_client.sync_invocations]
                self.assertEqual(called_functions, [JOB_SERVICE_FUNCTION_NAME] * case.job_service_calls)
                if case.creates_package:
                    self.assert_package_created_and_dispatched(backend, package_id)
                else:
                    self.assertEqual(backend.s3.written_keys(), [], "沒有建立打包的請求不該寫入任何 S3 物件")
                    self.assertEqual(backend.lambda_client.invocations, [], "沒有建立打包的請求不該派送 worker")

    def assert_package_created_and_dispatched(self, backend: Backend, package_id: str):
        """檢查建立打包的結果：寫入打包文件與快取索引、派送剛好一個打包 worker

        Args:
            backend: 接上替身的後端
            package_id: 回應裡新建立的打包 ID
        """
        cache_key = package_cache_key(JOB_ID, [0])
        self.assertEqual(backend.s3.written_keys(), [package_state_key(package_id), cache_index_key(cache_key)])
        stored_package = backend.s3.read_json(package_state_key(package_id))
        self.assertEqual(stored_package["status"], "processing")
        self.assertEqual(stored_package["job_id"], JOB_ID)
        self.assertEqual(stored_package["indices"], [0])
        self.assertEqual(stored_package["cache_key"], cache_key)
        self.assertEqual(backend.s3.read_json(cache_index_key(cache_key)), {"package_id": package_id})

        self.assertEqual(len(backend.lambda_client.invocations), 1)
        invocation = backend.lambda_client.invocations[0]
        self.assertEqual(invocation.function_name, PACKAGER_FUNCTION_ARN)
        self.assertEqual(invocation.invocation_type, "Event")
        self.assertEqual(
            invocation.payload,
            {
                "_async_worker": True,
                "_worker_type": "package",
                "package_id": package_id,
                "job_id": JOB_ID,
                "indices": [0],
            },
        )

    # spectra-scenario: backend-image-packaging / Answer the package routes
    def test_new_package_is_dispatched_by_the_packaging_service_and_finishes(self):
        """新建立的打包，worker 由打包服務以自己的 ARN 派送；執行 worker 之後，GET 路由回已完成與新簽發的下載網址"""
        backend = install_backend_fakes(self)
        seed_completed_job(backend)
        for image_url, content in zip(IMAGE_URLS, (b"image-a", b"image-b"), strict=True):
            backend.images.serve(image_url, content)

        created, _ = call_packaging_service(backend, create_event({"job_id": JOB_ID, "indices": None}))

        self.assertEqual(created["statusCode"], 202)
        package_id = response_body(created)["package_id"]
        self.assertEqual(len(backend.lambda_client.invocations), 1)
        invocation = backend.lambda_client.invocations[0]
        self.assertEqual(invocation.function_name, PACKAGER_FUNCTION_ARN)
        self.assertEqual(invocation.invocation_type, "Event")
        self.assertEqual(
            invocation.payload,
            {
                "_async_worker": True,
                "_worker_type": "package",
                "package_id": package_id,
                "job_id": JOB_ID,
                "indices": None,
            },
        )

        executed = backend.run_dispatched_workers()
        queried, _ = call_packaging_service(backend, status_event(package_id))

        self.assertEqual(len(executed), 1)
        self.assertEqual(queried["statusCode"], 200)
        queried_body = response_body(queried)
        self.assertEqual(queried_body["package_id"], package_id)
        self.assertEqual(queried_body["status"], "completed")
        self.assertEqual(queried_body["file_count"], COMPLETED_FILE_COUNT)
        self.assertEqual(queried_body["file_size"], len(backend.s3.read_bytes(package_zip_key(package_id))))
        self.assertIn(package_zip_key(package_id), queried_body["download_url"])
        self.assertEqual(queried["headers"][CACHE_CONTROL], NO_STORE)

    # spectra-scenario: backend-image-packaging / Answer the package routes
    def test_body_fields_other_than_job_id_and_indices_are_ignored(self):
        """請求內容多帶 action、package_id、blog_url 等欄位：結果與只帶 job_id 和 indices 時完全相同"""
        extra_fields = {
            "action": "download",
            "package_id": STORED_PACKAGE_ID,
            "blog_url": BLOG_URL,
            "result": {"ok": True},
        }
        outcomes = []
        for name, body in (
            ("only_job_id_and_indices", {"job_id": JOB_ID, "indices": [0]}),
            ("with_extra_fields", {"job_id": JOB_ID, "indices": [0], **extra_fields}),
        ):
            backend = install_backend_fakes(self)
            seed_completed_job(backend)

            response, _ = call_packaging_service(backend, create_event(body))

            self.assertEqual(response["statusCode"], 202, name)
            package_id = response_body(response)["package_id"]
            outcome = (
                mask_package_id(response["body"], package_id),
                storage_snapshot(backend, package_id),
                dispatched_workers(backend, package_id),
            )
            outcomes.append(outcome)
        self.assertEqual(outcomes[0], outcomes[1])

    # spectra-scenario: backend-image-packaging / Answer the package routes
    def test_status_route_does_not_read_the_request_body(self):
        """GET 路由的事件帶著不合法的 JSON 文字（{not json）當 body：仍照打包的狀態回 200，不回請求內容格式錯誤"""
        backend = install_backend_fakes(self)
        seed_processing_package(backend)
        event = status_event(STORED_PACKAGE_ID)
        event["body"] = "{not json"

        response, _ = call_packaging_service(backend, event)

        self.assertEqual(response["statusCode"], 200)
        self.assertEqual(response_body(response), {"package_id": STORED_PACKAGE_ID, "status": "processing"})
        self.assertEqual(response["headers"][CACHE_CONTROL], NO_STORE)

    # spectra-scenario: backend-image-packaging / Report a busy job service through the package route
    def test_busy_job_service_answers_503_without_creating_a_package(self):
        """任務服務沒有並行名額：POST 路由回 503 與忙碌訊息；沒有建立打包、沒有派送 worker

        任務服務只被嘗試呼叫一次、被節流所以沒有執行，S3 完全沒有被呼叫（沒讀任務、也沒讀快取索引），
        packages/ 底下沒有任何物件。POST 路由的回應不帶 Cache-Control。
        """
        backend = install_backend_fakes(self)
        seed_completed_job(backend)
        backend.lambda_client.throttle_next_call(function_name=JOB_SERVICE_FUNCTION_NAME)

        response, _ = call_packaging_service(backend, create_event({"job_id": JOB_ID, "indices": [0]}))

        self.assertEqual(response["statusCode"], 503)
        self.assertEqual(response_body(response), {"error": PACKAGE_BUSY_MESSAGE})
        self.assertEqual(response["headers"], dict(CORS_HEADERS))
        job_service_calls = sync_calls_to(backend, JOB_SERVICE_FUNCTION_NAME)
        self.assertEqual(len(job_service_calls), 1)
        self.assertEqual(job_service_calls[0].outcome, SYNC_THROTTLED)
        self.assertEqual(backend.lambda_client.invocations, [])
        self.assertEqual(backend.s3.calls, [])
        self.assertEqual(backend.s3.keys("packages/"), [])


def seed_stored_state(backend: Backend):
    """事先放入一份已完成的任務與一份處理中的打包：代表「任何請求被擋下之前，S3 裡都有東西可以讀」"""
    seed_completed_job(backend)
    seed_processing_package(backend)


@dataclass(frozen=True)
class RejectedCase:
    """範例表「Rejected package requests」的一列：被擋下的請求與預期的 400 回應"""

    # 子測試名稱
    name: str
    # 送給打包服務的 API Gateway 事件
    event: dict
    # 預期的回應內容
    body: dict
    # 這一列是不是查詢路由（GET）：只有查詢路由的回應帶 Cache-Control: no-store
    is_status_route: bool


# 範例表「Rejected package requests」的五列，順序與 spec 相同
REJECTED_CASES = (
    RejectedCase(
        name="nan_in_indices",
        event=create_event_with_text('{"job_id": "a", "indices": [NaN]}'),
        body={"error": MALFORMED_BODY_TEXT},
        is_status_route=False,
    ),
    RejectedCase(
        name="array_body",
        event=create_event_with_text("[1, 2]"),
        body={"error": MALFORMED_BODY_TEXT},
        is_status_route=False,
    ),
    RejectedCase(
        name="missing_job_id",
        event=create_event({"indices": [0]}),
        body={"error": MISSING_JOB_ID_MESSAGE},
        is_status_route=False,
    ),
    RejectedCase(
        name="numeric_job_id",
        event=create_event({"job_id": 123}),
        body={"error": MISSING_JOB_ID_MESSAGE},
        is_status_route=False,
    ),
    RejectedCase(
        name="empty_package_id",
        event=status_event_with_parameters({"package_id": ""}),
        body={"error": MISSING_PACKAGE_ID_MESSAGE},
        is_status_route=True,
    ),
)

# 其他不合格的請求內容文字：不是合法的 JSON、不是物件，或含不能以 UTF-8 編碼的字元。
# 第一個之外的值都是合法的 JSON，只是不是物件或不被接受；最後一個是落單的代理字元（JSON 跳脫 \ud800）
EXTRA_MALFORMED_BODIES = (
    ("not_json", "{not json"),
    ("json_null", "null"),
    ("json_string", '"job_id"'),
    ("empty_array", "[]"),
    ("infinity_in_indices", '{"job_id": "a", "indices": [Infinity]}'),
    ("overflowing_number", '{"job_id": "a", "indices": [1e400]}'),
    ("lone_surrogate", '{"job_id": "\\ud800"}'),
)

# 不能當 job_id 的值：空字串、null、布林、數字、清單與物件（缺少 job_id 的情況另外測）
UNUSABLE_JOB_IDS = (
    ("empty_string", ""),
    ("null", None),
    ("boolean", True),
    ("zero", 0),
    ("list", [JOB_ID]),
    ("object", {"id": JOB_ID}),
)

# 不能用的 pathParameters：事件沒有這個欄位、不是物件，或 package_id 不是非空字串。
# 事先保存的打包 ID 是 STORED_PACKAGE_ID，這些形狀如果被誤當成有識別碼，就會讀到打包、S3 呼叫也不會是空的
UNUSABLE_PACKAGE_PATH_PARAMETERS = (
    ("path_parameters_absent", PATH_PARAMETERS_ABSENT),
    ("path_parameters_none", None),
    ("path_parameters_empty_object", {}),
    ("path_parameters_string", STORED_PACKAGE_ID),
    ("path_parameters_list", [STORED_PACKAGE_ID]),
    ("package_id_empty_string", {"package_id": ""}),
    ("package_id_integer", {"package_id": 123}),
    ("package_id_null", {"package_id": None}),
    ("package_id_boolean", {"package_id": True}),
    ("package_id_list", {"package_id": [STORED_PACKAGE_ID]}),
    ("package_id_object", {"package_id": {"id": STORED_PACKAGE_ID}}),
    ("other_parameter_name", {"id": STORED_PACKAGE_ID}),
)


class PackageRejectedRequestTests(unittest.TestCase):
    """被 400 擋下的打包請求：不讀寫任何 S3 物件，也不呼叫任何 Lambda"""

    def setUp(self):
        """固定時間在任務建立的時間"""
        freeze_time(self, CREATED_AT)

    def assert_rejected(self, backend: Backend, response: dict, body: dict, *, is_status_route: bool):
        """檢查回應是 400 與指定的內容，而且完全沒有讀寫 S3、沒有呼叫 Lambda

        只有查詢路由（GET）的回應帶 Cache-Control: no-store，其他回應的標頭就是一般的 CORS 標頭。

        Args:
            backend: 接上替身的後端
            response: 打包服務入口回傳的 HTTP 回應
            body: 預期的回應內容
            is_status_route: 這個請求是不是查詢路由（GET）
        """
        self.assertEqual(response["statusCode"], 400)
        self.assertEqual(response_body(response), body)
        expected_headers = {**CORS_HEADERS, CACHE_CONTROL: NO_STORE} if is_status_route else dict(CORS_HEADERS)
        self.assertEqual(response["headers"], expected_headers)
        self.assertEqual(backend.s3.calls, [], "被擋下的請求不該讀或寫任何 S3 物件")
        self.assertEqual(backend.lambda_client.invocations, [])
        self.assertEqual(backend.lambda_client.sync_invocations, [])

    # spectra-scenario: backend-image-packaging / Reject a malformed package request
    # spectra-scenario: backend-image-packaging / Reject a malformed package request / Rejected package requests
    def test_rejected_requests_get_400_without_touching_s3_or_lambda(self):
        """範例表五列：各自回表列的 400，沒有讀寫任何 S3 物件，也沒有呼叫任何 Lambda（即使 S3 裡有任務與打包）

        GET 那一列帶 Cache-Control: no-store，POST 的四列不帶。
        """
        for case in REJECTED_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                seed_stored_state(backend)

                response, _ = call_packaging_service(backend, case.event)

                self.assertEqual(unknown_route_entries(), [], "認得的路由不該留下 http_route_unknown 紀錄")
                self.assert_rejected(backend, response, case.body, is_status_route=case.is_status_route)

    # spectra-scenario: backend-image-packaging / Reject a malformed package request
    def test_other_malformed_bodies_get_400_without_echoing_the_text(self):
        """不合法的 JSON、不是物件、NaN、無限大、溢位的數字、落單的代理字元：一樣回 400，訊息固定，不帶回請求裡的文字"""
        for name, text in EXTRA_MALFORMED_BODIES:
            with self.subTest(case_name=name):
                backend = install_backend_fakes(self)
                seed_stored_state(backend)

                response, _ = call_packaging_service(backend, create_event_with_text(text))

                self.assert_rejected(backend, response, {"error": MALFORMED_BODY_TEXT}, is_status_route=False)

    # spectra-scenario: backend-image-packaging / Reject a malformed package request
    def test_missing_or_unusable_job_id_gets_400_without_touching_s3_or_lambda(self):
        """沒有請求內容、空字串請求內容，或 job_id 是空字串、null、布林、數字、清單、物件：都回 400 缺少 job_id"""
        events = [
            ("body_none", create_event(None)),
            ("body_empty_text", create_event_with_text("")),
            ("body_empty_object", create_event({})),
        ]
        events += [(f"job_id_{name}", create_event({"job_id": value})) for name, value in UNUSABLE_JOB_IDS]
        for name, event in events:
            with self.subTest(case_name=name):
                backend = install_backend_fakes(self)
                seed_stored_state(backend)

                response, _ = call_packaging_service(backend, event)

                self.assert_rejected(backend, response, {"error": MISSING_JOB_ID_MESSAGE}, is_status_route=False)

    # spectra-scenario: backend-image-packaging / Reject a malformed package request
    def test_unusable_path_parameters_get_400_without_touching_s3_or_lambda(self):
        """pathParameters 缺少、不是物件，或 package_id 不是非空字串：回 400 缺少 package_id，不拋例外，帶 no-store"""
        for name, path_parameters in UNUSABLE_PACKAGE_PATH_PARAMETERS:
            with self.subTest(case_name=name):
                backend = install_backend_fakes(self)
                seed_stored_state(backend)

                response, _ = call_packaging_service(backend, status_event_with_parameters(path_parameters))

                self.assert_rejected(backend, response, {"error": MISSING_PACKAGE_ID_MESSAGE}, is_status_route=True)


class PackageCacheHeaderScopeTests(unittest.TestCase):
    """Cache-Control 只出現在查詢路由的回應，不會留在同一個行程的其他回應裡"""

    def setUp(self):
        """固定時間在任務建立的時間，並換上全部替身"""
        freeze_time(self, CREATED_AT)
        self.backend = install_backend_fakes(self)
        seed_stored_state(self.backend)

    # spectra-scenario: backend-image-packaging / Mark package status responses as not cacheable
    def test_status_responses_carry_no_store_and_the_following_create_response_does_not(self):
        """同一個行程先回 GET（200、404、400 各一種），再回 POST：前者有 Cache-Control: no-store，後者沒有

        POST 的回應標頭就是一般的 CORS 標頭，共用的 CORS_HEADERS 也沒有被加上 Cache-Control。
        """
        status_events = (
            ("processing_package", status_event(STORED_PACKAGE_ID), 200),
            ("unknown_package", status_event(UNKNOWN_PACKAGE_ID), 404),
            ("empty_package_id", status_event_with_parameters({"package_id": ""}), 400),
        )
        for name, event, status_code in status_events:
            with self.subTest(case_name=name):
                create_request = create_event({"job_id": JOB_ID, "indices": [0]})

                status_response, _ = call_packaging_service(self.backend, event)
                create_response, _ = call_packaging_service(self.backend, create_request)

                self.assertEqual(status_response["statusCode"], status_code)
                self.assertEqual(status_response["headers"][CACHE_CONTROL], NO_STORE)
                self.assertEqual(create_response["statusCode"], 202)
                self.assertNotIn(CACHE_CONTROL, create_response["headers"])
                self.assertEqual(create_response["headers"], dict(CORS_HEADERS))
                self.assertNotIn(CACHE_CONTROL, CORS_HEADERS)


class PackageStorageFailureTests(unittest.TestCase):
    """儲存失敗等其他錯誤：這次呼叫以例外結束，不回 HTTP 回應"""

    def setUp(self):
        """固定時間在任務建立的時間，並換上全部替身"""
        freeze_time(self, CREATED_AT)
        self.backend = install_backend_fakes(self)

    # spectra-scenario: backend-image-packaging / End the invocation when storage fails
    def test_denied_package_read_ends_the_invocation_with_an_error(self):
        """讀打包 p1 的文件時 S3 回 AccessDenied：GET /api/packages/p1 拋出 ClientError，沒有回 HTTP 回應"""
        seed_processing_package(self.backend)
        self.backend.s3.fail("get_object", package_state_key(STORED_PACKAGE_ID), "AccessDenied", 403)

        with self.assertRaises(ClientError) as raised:
            call_packaging_service(self.backend, status_event(STORED_PACKAGE_ID))

        self.assertEqual(raised.exception.response["Error"]["Code"], "AccessDenied")
        self.assertEqual(self.backend.s3.written_keys(), [])
        self.assertEqual(self.backend.lambda_client.invocations, [])


class PackageUnknownRouteTests(unittest.TestCase):
    """打包服務收到不認得的路由：回 404、不讀 S3、留下 http_route_unknown 紀錄"""

    def setUp(self):
        """固定時間在任務建立的時間，並換上全部替身，S3 裡先放好任務與打包"""
        freeze_time(self, CREATED_AT)
        self.backend = install_backend_fakes(self)
        seed_stored_state(self.backend)

    def assert_unknown_route_response(self, response: Any, output: str, *, route_key: Any, path: str):
        """檢查未知路由的結果：404 與固定格式的訊息、沒有讀 S3、剛好一筆 http_route_unknown 紀錄

        Args:
            response: 打包服務入口回傳的 HTTP 回應
            output: 這次呼叫印到標準輸出的文字
            route_key: 事件的 routeKey，紀錄的 route_key 欄位應該等於它；事件沒有 routeKey 時是 None
            path: 去掉 stage 前綴之後的請求路徑，404 訊息要帶它
        """
        self.assertEqual(response["statusCode"], 404)
        self.assertEqual(response_body(response), {"error": f"未知的路徑: {path}"})
        self.assertNotIn(CACHE_CONTROL, response["headers"])
        self.assertEqual(self.backend.s3.calls, [], "未知路由不該讀或寫任何 S3 物件")
        self.assertEqual(self.backend.lambda_client.invocations, [])
        self.assertEqual(self.backend.lambda_client.sync_invocations, [])

        entries = unknown_route_entries()
        self.assertEqual(len(entries), 1, "應該剛好一筆 http_route_unknown 紀錄")
        self.assertEqual(entries[0]["route_key"], route_key)
        printed = event_json_lines(output, UNKNOWN_ROUTE_EVENT)
        self.assertEqual(len(printed), 1, "紀錄應該印成剛好一行 JSON")
        self.assertEqual(json.loads(printed[0]), {"event": UNKNOWN_ROUTE_EVENT, "route_key": route_key})

    # spectra-scenario: backend-image-packaging / Answer an unknown route with 404
    def test_job_route_sent_to_the_packaging_service_gets_404_and_a_log_entry(self):
        """任務進度的路由（GET /api/jobs/{job_id}）送進打包服務：回 404 與請求路徑，沒有讀 S3，留下 http_route_unknown 紀錄

        也確認路徑帶 stage 前綴（/default/api/jobs/j1）時，訊息裡的路徑已去掉前綴。
        """
        plain_event = api_request(
            None, path="/api/jobs/j1", method="GET", route_key=JOB_ROUTE_KEY, path_parameters={"job_id": "j1"}
        )
        staged_event = api_request(
            None,
            path="/default/api/jobs/j1",
            method="GET",
            stage="default",
            route_key=JOB_ROUTE_KEY,
            path_parameters={"job_id": "j1"},
        )
        cases = (("without_stage_prefix", plain_event), ("with_stage_prefix", staged_event))
        for name, event in cases:
            with self.subTest(case_name=name):
                response, output = call_packaging_service(self.backend, event)

                self.assert_unknown_route_response(response, output, route_key=JOB_ROUTE_KEY, path="/api/jobs/j1")

    def test_other_route_keys_of_the_packages_path_are_unknown_routes(self):
        """路由表要整個字串完全相同才認得：方法不對、或路徑多了不屬於它的部分，都回 404 並留下紀錄"""
        route_keys = (
            ("get_without_identifier", "GET /api/packages"),
            ("post_with_identifier", "POST /api/packages/{package_id}"),
            ("lowercase_method", "post /api/packages"),
            ("default_route", "$default"),
        )
        for name, route_key in route_keys:
            with self.subTest(case_name=name):
                event = status_event(STORED_PACKAGE_ID)
                event["routeKey"] = route_key

                response, output = call_packaging_service(self.backend, event)

                self.assert_unknown_route_response(
                    response, output, route_key=route_key, path=f"/api/packages/{STORED_PACKAGE_ID}"
                )

    def test_route_key_that_is_not_a_string_is_an_unknown_route(self):
        """routeKey 缺少、是 null，或不是字串（數字、清單、物件）：當成未知路由回 404，留下紀錄，不拋例外

        紀錄的 route_key 欄位原樣帶事件裡的值；事件沒有 routeKey 時是 null。
        """
        for name, value in NON_STRING_ROUTE_KEYS:
            with self.subTest(case_name=name):
                event = status_event(STORED_PACKAGE_ID)
                if value is ROUTE_KEY_ABSENT:
                    del event["routeKey"]
                    expected_route_key = None
                else:
                    event["routeKey"] = value
                    expected_route_key = value

                response, output = call_packaging_service(self.backend, event)

                self.assert_unknown_route_response(
                    response, output, route_key=expected_route_key, path=f"/api/packages/{STORED_PACKAGE_ID}"
                )


# 打包規則（packager.service）回傳的固定打包樣貌：處理中，不適用的欄位照規則是 None 與 0
FIXED_PACKAGE_VIEW = package_service.PackageView(
    package_id=STORED_PACKAGE_ID,
    status="processing",
    download_url=None,
    file_count=0,
    file_size=0,
    error=None,
)
# 打包規則的 request_package 回傳的固定成功結果：新建立（沒有命中快取）、處理中
FIXED_REQUEST_OUTCOME = package_service.PackageRequestResult(cached=False, package=FIXED_PACKAGE_VIEW)

# 建立打包的請求內容裡，indices 的各種寫法（其他欄位一律是 job_id），以及交給打包規則的 indices 應有的值：
# 不合法的值也原樣轉交，由打包規則判斷；沒帶或是 null 時交 None，代表打包全部照片。
# 每一列是子測試名稱、請求內容裡 job_id 以外的欄位，以及交給打包規則的 indices
FORWARDED_INDICES_FIELDS = (
    ("missing", {}, None),
    ("null", {"indices": None}, None),
    ("list", {"indices": [0, 2]}, [0, 2]),
    ("empty_list", {"indices": []}, []),
    ("comma_separated_string", {"indices": "0,2"}, "0,2"),
    ("boolean_element", {"indices": [True]}, [True]),
    ("object", {"indices": {"0": 1}}, {"0": 1}),
)


class PackageRouteEntryTests(unittest.TestCase):
    """打包路由與打包規則的銜接，以及入口分辨事件種類的順序（worker 事件先於 HTTP 判斷，HTTP 請求不看 op 欄位）"""

    def setUp(self):
        """固定時間在任務建立的時間，並換上全部替身"""
        freeze_time(self, CREATED_AT)
        self.backend = install_backend_fakes(self)

    def test_create_route_sends_the_job_id_and_indices_to_the_package_rules(self):
        """建立打包時，路由呼叫打包規則 request_package，交給它的只有 job_id、indices 與 context

        indices 原樣轉交（沒帶或是 null 時是 None，不合法的內容也不改寫），由打包規則驗證；請求內容裡其他欄位不會被帶進去。
        """
        context = packager_context()
        for name, fields, expected_indices in FORWARDED_INDICES_FIELDS:
            with self.subTest(case_name=name):
                event = create_event({"job_id": JOB_ID, "blog_url": BLOG_URL, **fields})

                with mock.patch.object(package_service, "request_package", return_value=FIXED_REQUEST_OUTCOME) as rules:
                    response = package_routes.handle_http_event(event, context)

                self.assertEqual(response["statusCode"], 202)
                rules.assert_called_once()
                passed_job_id, passed_indices, passed_context = rules.call_args.args
                self.assertEqual(passed_job_id, JOB_ID)
                self.assertEqual(passed_indices, expected_indices)
                self.assertIs(passed_context, context)

    def test_status_route_sends_the_package_id_to_the_package_rules(self):
        """查詢打包時，路由呼叫打包規則 get_status，交給它的只有 package_id"""
        with mock.patch.object(package_service, "get_status", return_value=FIXED_PACKAGE_VIEW) as rules:
            response = package_routes.handle_http_event(status_event(STORED_PACKAGE_ID), packager_context())

        self.assertEqual(response["statusCode"], 200)
        rules.assert_called_once_with(STORED_PACKAGE_ID)

    def test_http_event_with_op_fields_is_still_an_http_request(self):
        """HTTP 請求即使事件裡剛好也有 op 與 package_id 欄位，仍當成 HTTP 請求處理（回 404），不會被當成要忽略的事件"""
        seed_processing_package(self.backend)
        event = api_request({}, path=PHOTOS_PATH, method="POST")
        event.update({"op": "get_package", "package_id": STORED_PACKAGE_ID})

        response, output = call_packaging_service(self.backend, event)

        self.assertEqual(response["statusCode"], 404)
        self.assertEqual(response_body(response), {"error": f"未知的路徑: {PHOTOS_PATH}"})
        self.assertEqual(self.backend.s3.calls, [], "當成 HTTP 請求處理時，不該讀任何 S3 物件")
        self.assertEqual(len(event_json_lines(output, UNKNOWN_ROUTE_EVENT)), 1)
        self.assertEqual(event_json_lines(output, IGNORED_EVENT), [])

    def test_worker_event_is_handled_before_the_http_check(self):
        """事件同時像 HTTP 請求又帶 _async_worker 時，先當成 worker 事件：交給 worker 分派，不走路由

        類型不是 package，所以被忽略並印出一行 worker_event_ignored 紀錄，回傳 None；
        沒有 http_route_unknown 紀錄，也沒有讀寫 S3、沒有呼叫 Lambda。
        """
        seed_stored_state(self.backend)
        event = create_event({"job_id": JOB_ID, "indices": [0]})
        event.update({"_async_worker": True, "_worker_type": "thumbnail"})

        result, output = call_packaging_service(self.backend, event)

        self.assertIsNone(result)
        self.assertEqual(len(event_json_lines(output, IGNORED_WORKER_EVENT)), 1)
        self.assertEqual(unknown_route_entries(), [])
        self.assertEqual(self.backend.s3.calls, [])
        self.assertEqual(self.backend.lambda_client.invocations, [])
        self.assertEqual(self.backend.lambda_client.sync_invocations, [])


if __name__ == "__main__":
    unittest.main()
