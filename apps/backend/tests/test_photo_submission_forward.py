"""照片函式轉送一般任務提交的測試：驗證 spec backend-photo-extraction 的需求
「The photo function forwards regular job submissions to the job service」，以及 photo-jobs 的需求
「Both kinds of photo jobs use the same routes and deadline」

POST /api/photos 的 API Gateway 事件交給照片函式的入口（app.lambda_handler），照片函式不讀本文與標頭，
把整個事件以同步呼叫轉給任務服務，再原樣回傳任務服務的回應。S3 與 Lambda 都是記憶體替身，不會連到真正的 AWS，
時間一律用固定時鐘；斷言的是回應、任務服務收到的事件、保存的任務、派送的 Event 呼叫，以及印出的 submission_forward 紀錄。分成幾段：
- 經照片函式提交（SubmitThroughPhotoFunctionTests）：範例「Submit a blog URL through the photo function」，
  Lambda 替身接上真的任務服務入口，所以任務由任務服務建立、擷取 worker 由任務服務派送；另確認呼叫的設定（只呼叫一次、逾時 15 秒）
- 舊頁面（ReloadLegacyPageTests）：帶 action 的本文由任務服務回 400「請重新整理頁面」，照片函式不自己回答
- 原樣轉送（ForwardUnchangedTests）：本文不是合法 JSON、標頭形狀不對等事件，任務服務收到的事件原封不動，回應原樣回傳
- 節流（BusyJobServiceTests）：Lambda 因並行名額不足拒絕轉送時，回 503 與任務服務自己忙碌時相同的說明
- 轉送失敗（FailedForwardTests）：範例表 failed forwards 的每一列，加上別的失敗分類與沒有整數 statusCode 的回應，
  都以函式錯誤結束、只呼叫一次、印一行對應的 outcome
- 路徑與其他事件（UnknownPathTests、HandledAsBeforeTests）：未知路徑回 404 而且不呼叫任何函式；
  preflight 與不負責的 worker 事件照舊處理
- 兩種任務共用路由與期限（SharedRoutesTests）：photo-jobs 的兩個情境

不重複測任務服務自己的提交規則（tests/test_regular_job_submission.py 已涵蓋），這裡只確認照片函式轉送與回應的行為。
"""

import contextlib
import io
import json
import os
import unittest
from collections.abc import Callable
from typing import Any, NamedTuple
from unittest import mock

import boto3
from flow_fakes import (
    SYNC_ARRANGED_CONTENT,
    SYNC_FUNCTION_ERROR,
    SYNC_RETURNED,
    SYNC_THROTTLED,
    SYNC_TIMED_OUT,
    api_request,
    event_json_lines,
    freeze_time,
    response_body,
)
from flow_wiring import (
    EXTRACTION_FUNCTION_NAME,
    JOB_SERVICE_FUNCTION_ARN,
    JOB_SERVICE_FUNCTION_NAME,
    Backend,
    Entry,
    install_backend_fakes,
)

import workers
from data_models import CallFailureKind
from response_builder import CORS_HEADERS
from routes import jobs as job_routes
from routes import photos as photo_routes

# spec 範例使用的任務 ID，也是提交時的 Idempotency-Key（小寫 UUID，版本 4、變體 8）
JOB_ID = "00000000-0000-4000-8000-000000000041"
# 任務的建立時間（UTC 秒），也是每個測試固定時鐘的時間
CREATED_AT = 1_900_000_000
# 任務的期限（UTC 秒）：建立時間加 480 秒
EXPIRES_AT = 1_900_000_480
# spec 範例送出的文章網址：手機版，任務保存時會整理成桌面版
SUBMITTED_URL = "https://m.blog.naver.com/user/1"
# 同一篇文章的正規網址，也是任務保存的網址
STORED_URL = "https://blog.naver.com/user/1"
# 合格的提交本文：只有 blog_url
SUBMISSION_BODY = {"blog_url": SUBMITTED_URL}
# 合格提交帶的標頭：Idempotency-Key 就是任務 ID
SUBMISSION_HEADERS = {"Idempotency-Key": JOB_ID}
# 任務服務因為請求內容不合格（例如本文帶 action）回 400 時，回給使用者的說明
RELOAD_MESSAGE = "這次送出的內容無法處理，請重新整理頁面後再試一次。"
# Lambda 拒絕轉送、或任務服務自己忙碌時，回給使用者的說明
BUSY_MESSAGE = "服務暫時忙碌，請稍後再試一次。"
# 每次轉送印出的那一行紀錄的事件名稱
FORWARD_EVENT = "submission_forward"
# 舊頁面帶 action 的請求在 03 加上的那一筆紀錄的事件名稱；照片函式不再印它
LEGACY_ACTION_EVENT = "legacy_action_request"
# 環境變數名稱：任務服務函式的名稱
FUNCTION_NAME_ENV = "JOB_SERVICE_FUNCTION_NAME"
# Lambda 同步呼叫的請求內容上限（6 MB，6291456 位元組）：轉給任務服務的事件超過它就會被 Lambda 拒絕
LAMBDA_SYNC_PAYLOAD_LIMIT_BYTES = 6 * 1024 * 1024
# 任務服務替身固定回答的物件（spec 範例）：照片函式要原樣回傳它
STAND_IN_RESPONSE = {
    "statusCode": 400,
    "headers": {"Content-Type": "application/json"},
    "body": json.dumps({"error": "x"}),
}
# 紀錄裡不可以出現的文字：文章網址、任務 ID（Idempotency-Key）、函式名稱、函式 ARN 與帳號 ID
FORBIDDEN_LOG_TEXT = (
    "naver",
    "user/1",
    JOB_ID,
    "Idempotency",
    JOB_SERVICE_FUNCTION_NAME,
    JOB_SERVICE_FUNCTION_ARN,
    "arn:",
    "123456789012",
)

# 舊頁面（Web 1.9.0 之前）送來的本文：每一列對應 spec 範例表 requests from pages older than Web 1.9.0
LEGACY_ACTION_BODIES = (
    {"action": "download", "blog_url": "https://blog.naver.com/user/1"},
    {"action": "status", "job_id": JOB_ID},
    {"action": "package", "job_id": JOB_ID, "indices": [0]},
    {"action": "package_status", "package_id": "p1"},
)

# photo-jobs 範例表 submissions of both kinds：一般任務的 Idempotency-Key 與文章網址
REGULAR_KEY = "00000000-0000-4000-8000-000000000044"
REGULAR_URL = "https://blog.naver.com/user/44"
# photo-jobs 範例表 submissions of both kinds：AI 任務的 Idempotency-Key 與文章網址
AI_KEY = "00000000-0000-4000-8000-000000000045"
AI_URL = "https://blog.naver.com/user/45"


def job_key(job_id: str = JOB_ID) -> str:
    """回傳任務文件在 S3 的位置

    Args:
        job_id: 任務 ID
    """
    return f"jobs/{job_id}/{job_id}_results.json"


def job_status_event(job_id: str) -> dict:
    """組出查詢任務進度的事件：GET /api/jobs/{job_id}，交給任務服務的入口

    Args:
        job_id: 任務 ID
    """
    return api_request(
        None,
        path=f"/api/jobs/{job_id}",
        method="GET",
        route_key="GET /api/jobs/{job_id}",
        path_parameters={"job_id": job_id},
    )


def completed_regular_job(job_id: str, blog_url: str) -> dict:
    """組出一份已完成的一般任務文件：有 1 個圖片網址，期限還沒到

    Args:
        job_id: 任務 ID
        blog_url: 任務保存的文章網址
    """
    return {
        "job_id": job_id,
        "status": "completed",
        "blog_url": blog_url,
        "result": {
            "total_images": 1,
            "successful_downloads": 1,
            "failure_downloads": 0,
            "image_urls": ["https://postfiles.pstatic.net/blog/a.jpg?type=w3840"],
            "errors": [],
            "elapsed_time": 0.5,
        },
        "created_at": CREATED_AT,
        "parser": "regular",
        "expires_at": EXPIRES_AT,
        "dispatch_confirmed_at": None,
        "worker_claimed_at": CREATED_AT + 2,
    }


def arrange_function_error(backend: Backend) -> None:
    """讓任務服務執行時拋出例外：Lambda 的回應帶 FunctionError

    Args:
        backend: 接好替身的後端
    """
    backend.lambda_client.register(JOB_SERVICE_FUNCTION_NAME, mock.Mock(side_effect=RuntimeError("任務服務壞了")))


def respond_with(content: bytes) -> Callable[[Backend], None]:
    """組出一個安排：任務服務下一次被呼叫時，直接回傳指定的內容，處理函式不執行

    Args:
        content: 要放進回應的位元組，例如 b"[]"
    """

    def arrange(backend: Backend) -> None:
        """安排任務服務的下一次呼叫回傳指定的內容"""
        backend.lambda_client.respond_to_next_call_with(content, function_name=JOB_SERVICE_FUNCTION_NAME)

    return arrange


def arrange_read_timeout(backend: Backend) -> None:
    """讓任務服務的下一次呼叫等不到回應：讀取逾時

    Args:
        backend: 接好替身的後端
    """
    backend.lambda_client.time_out_next_call(function_name=JOB_SERVICE_FUNCTION_NAME)


class FailedForward(NamedTuple):
    """範例表 failed forwards 的一列：任務服務呼叫怎麼失敗，以及照片函式預期的結束方式"""

    # 子測試的名稱：用來在失敗訊息裡辨認是哪一列
    case_name: str
    # 安排任務服務這一次的呼叫怎麼失敗，參數是接好替身的後端
    arrange: Callable[[Backend], None]
    # 照片函式拋出的例外類別（完全相同，不含子類別）
    error_type: type[Exception]
    # 例外的 kind
    kind: CallFailureKind
    # 預期紀錄裡的 outcome
    outcome: str
    # 預期 Lambda 替身記下的這次同步呼叫的狀態（flow_fakes 的 SYNC_ 常數）
    sync_outcome: str


# 範例表 failed forwards 的前五列（第六列是環境變數是空字串，沒有呼叫，另外測）
FAILED_FORWARDS = (
    FailedForward(
        case_name="function_error",
        arrange=arrange_function_error,
        error_type=workers.ServiceInvocationError,
        kind=CallFailureKind.FUNCTION_ERROR,
        outcome="function_error",
        sync_outcome=SYNC_FUNCTION_ERROR,
    ),
    FailedForward(
        case_name="payload_is_a_list",
        arrange=respond_with(b"[]"),
        error_type=workers.ServiceInvocationError,
        kind=CallFailureKind.NOT_JSON_OBJECT,
        outcome="not_json_object",
        sync_outcome=SYNC_ARRANGED_CONTENT,
    ),
    FailedForward(
        case_name="payload_without_status_code",
        arrange=respond_with(json.dumps({"body": "{}"}).encode("utf-8")),
        error_type=workers.ServiceInvocationError,
        kind=CallFailureKind.MALFORMED_RESPONSE,
        outcome="malformed_response",
        sync_outcome=SYNC_ARRANGED_CONTENT,
    ),
    FailedForward(
        case_name="status_code_is_a_boolean",
        arrange=respond_with(json.dumps({"statusCode": True}).encode("utf-8")),
        error_type=workers.ServiceInvocationError,
        kind=CallFailureKind.MALFORMED_RESPONSE,
        outcome="malformed_response",
        sync_outcome=SYNC_ARRANGED_CONTENT,
    ),
    FailedForward(
        case_name="read_timeout",
        arrange=arrange_read_timeout,
        error_type=workers.ServiceCallFailure,
        kind=CallFailureKind.TIMEOUT,
        outcome="timeout",
        sync_outcome=SYNC_TIMED_OUT,
    ),
)


class ForwardTestCase(unittest.TestCase):
    """各組轉送測試共用的準備與檢查：固定時鐘、換上全新的替身、呼叫照片函式，以及紀錄與回應的斷言"""

    def setUp(self):
        """固定時間在任務建立的時間，並換上全部替身"""
        freeze_time(self, CREATED_AT)
        self.backend: Backend = install_backend_fakes(self)

    def reset(self):
        """換上全新的替身：子測試之間不共用存放資料與紀錄；固定的時間不變"""
        self.backend = install_backend_fakes(self)

    def answer_with(self, answer: dict):
        """讓任務服務的替身每次都回答指定的物件，不再執行真正的任務服務入口

        Args:
            answer: 任務服務要回答的物件，會經過 JSON 來回
        """
        self.backend.lambda_client.register(JOB_SERVICE_FUNCTION_NAME, mock.Mock(return_value=answer))

    def capture(self, call: Callable[..., Any], *args: Any, **kwargs: Any) -> tuple[Any, str]:
        """執行呼叫，回傳它的回傳值與這次呼叫印到標準輸出的文字

        Args:
            call: 要執行的函式，例如 self.backend.request
            *args: 交給函式的位置參數
            **kwargs: 交給函式的關鍵字參數
        """
        output = io.StringIO()
        with contextlib.redirect_stdout(output):
            result = call(*args, **kwargs)
        return result, output.getvalue()

    def capture_error(
        self, error_type: type[Exception], call: Callable[..., Any], *args: Any, **kwargs: Any
    ) -> tuple[Exception, str]:
        """執行呼叫並確認它拋出指定類型的例外，回傳例外與這次呼叫印到標準輸出的文字

        Args:
            error_type: 預期拋出的例外類別（含子類別）
            call: 要執行的函式，例如 self.backend.request
            *args: 交給函式的位置參數
            **kwargs: 交給函式的關鍵字參數
        """
        output = io.StringIO()
        with contextlib.redirect_stdout(output), self.assertRaises(error_type) as raised:
            call(*args, **kwargs)
        return raised.exception, output.getvalue()

    def assert_forward_line(self, output: str, outcome: str, http_status: int | None = None) -> dict:
        """檢查這次呼叫剛好印了一行 submission_forward，欄位與順序都符合，而且沒有洩漏不該出現的文字

        欄位依序是 event、outcome、duration_ms（不是布林的非負整數），outcome 是 ok 時再加 http_status，沒有其他欄位。

        Args:
            output: 這次呼叫印到標準輸出的文字
            outcome: 預期的 outcome
            http_status: 預期的 http_status；None 代表紀錄不帶這個欄位

        Returns:
            解析後的紀錄
        """
        lines = event_json_lines(output, FORWARD_EVENT)
        self.assertEqual(len(lines), 1, "每次轉送剛好印一行 submission_forward")
        entry = json.loads(lines[0])
        expected_fields = ["event", "outcome", "duration_ms"]
        if http_status is not None:
            expected_fields.append("http_status")
        self.assertEqual(list(entry), expected_fields)
        self.assertEqual(entry["event"], FORWARD_EVENT)
        self.assertEqual(entry["outcome"], outcome)
        self.assertEqual(entry.get("http_status"), http_status)
        self.assertIsInstance(entry["duration_ms"], int)
        self.assertNotIsInstance(entry["duration_ms"], bool)
        self.assertGreaterEqual(entry["duration_ms"], 0)
        for forbidden in FORBIDDEN_LOG_TEXT:
            self.assertNotIn(forbidden, lines[0], "紀錄不可以含網址、任務 ID、函式名稱、ARN 或帳號 ID")
        return entry

    def assert_response(self, response: dict, status_code: int, body: dict):
        """檢查照片函式自己組的回應：狀態碼、內容，標頭是 build_response 加的 CORS 標頭

        Args:
            response: 照片函式回傳的 HTTP 回應
            status_code: 預期的 HTTP 狀態碼
            body: 預期的完整回應內容（解析後的 JSON）
        """
        self.assertEqual(response["statusCode"], status_code)
        self.assertEqual(response_body(response), body)
        self.assertEqual(response["headers"], dict(CORS_HEADERS))

    def assert_nothing_stored_or_dispatched(self):
        """檢查沒有讀寫任何 S3 物件，也沒有派送任何非同步事件"""
        self.assertEqual(self.backend.s3.calls, [], "不該讀或寫任何 S3 物件")
        self.assertEqual(self.backend.lambda_client.invocations, [], "不該派送任何事件")

    def assert_no_function_called(self):
        """檢查沒有呼叫任何 Lambda 函式（同步與非同步都沒有），也沒有建立任何 AWS client"""
        self.assertEqual(self.backend.lambda_client.sync_invocations, [], "不該同步呼叫任何函式")
        self.assertEqual(self.backend.lambda_client.invocations, [], "不該派送任何事件")
        self.assertEqual(self.backend.aws.requested_services, [], "不該建立任何 AWS client")


class SubmitThroughPhotoFunctionTests(ForwardTestCase):
    """經照片函式提交：事件交給真的任務服務入口，任務服務建立任務並派送擷取 worker"""

    # spectra-scenario: backend-photo-extraction / Submit a blog URL through the photo function
    def test_submit_a_blog_url_through_the_photo_function(self):
        """spec 範例：手機版網址、帶 Idempotency-Key 的提交

        任務服務剛好被同步呼叫一次，收到的事件等於照片函式收到的事件；回應是 202 與 job_id、processing；
        保存的任務網址是正規寫法、parser 是 regular、期限是建立時間加 480 秒；擷取 worker 被以 Event 呼叫一次；
        照片函式印一行 submission_forward（outcome 是 ok、http_status 是 202）
        """
        received_event = api_request(SUBMISSION_BODY, headers=SUBMISSION_HEADERS)

        response, output = self.capture(self.backend.request, SUBMISSION_BODY, headers=SUBMISSION_HEADERS)

        [sync_call] = self.backend.lambda_client.sync_invocations
        self.assertEqual(sync_call.function_name, JOB_SERVICE_FUNCTION_NAME)
        self.assertEqual(sync_call.payload, received_event, "任務服務收到的事件要和照片函式收到的完全相同")
        self.assertEqual(sync_call.outcome, SYNC_RETURNED)
        self.assert_response(response, 202, {"job_id": JOB_ID, "status": "processing"})
        stored_job = self.backend.s3.read_json(job_key())
        self.assertEqual(stored_job["blog_url"], STORED_URL)
        self.assertEqual(stored_job["parser"], "regular")
        self.assertEqual(stored_job["created_at"], CREATED_AT)
        self.assertEqual(stored_job["expires_at"], EXPIRES_AT)
        [dispatch] = self.backend.lambda_client.invocations
        self.assertEqual(dispatch.function_name, EXTRACTION_FUNCTION_NAME)
        self.assertEqual(dispatch.invocation_type, "Event")
        self.assertEqual(dispatch.payload, {"_async_worker": True, "_worker_type": "photos", "job_id": JOB_ID})
        self.assert_forward_line(output, "ok", 202)

    def test_invoke_the_job_service_once_with_the_sdk_retries_turned_off(self):
        """轉送只呼叫一次：Lambda client 的設定是總嘗試次數 1、連線逾時 5 秒、讀取逾時 15 秒"""
        self.answer_with(STAND_IN_RESPONSE)
        real_client = boto3.client
        created_clients: list[tuple[str, dict]] = []

        def record_client(service_name, *args, **kwargs):
            """記下每次建立的 client 與設定，再交給接上替身的工廠"""
            created_clients.append((service_name, kwargs))
            return real_client(service_name, *args, **kwargs)

        with mock.patch.object(boto3, "client", new=record_client):
            self.capture(self.backend.request, SUBMISSION_BODY, headers=SUBMISSION_HEADERS)

        lambda_clients = [kwargs for service_name, kwargs in created_clients if service_name == "lambda"]
        self.assertEqual(len(lambda_clients), 1)
        config = lambda_clients[0]["config"]
        self.assertEqual(config.retries, {"total_max_attempts": 1})
        self.assertEqual(config.connect_timeout, 5)
        self.assertEqual(config.read_timeout, 15)
        self.assertEqual(len(self.backend.lambda_client.sync_invocations), 1)

    def test_return_the_response_unchanged_whatever_the_status_code(self):
        """任務服務回的物件，statusCode 是任何整數都原樣回傳（含其他欄位），紀錄的 http_status 就是它"""
        for status_code in (200, 202, 400, 409, 500, 503):
            with self.subTest(status_code=status_code):
                self.reset()
                answer = {
                    "statusCode": status_code,
                    "headers": {"Content-Type": "application/json", "X-Extra": "kept"},
                    "body": json.dumps({"status": "answer"}),
                    "isBase64Encoded": False,
                }
                self.answer_with(answer)

                response, output = self.capture(self.backend.request, SUBMISSION_BODY, headers=SUBMISSION_HEADERS)

                self.assertEqual(response, answer)
                self.assert_forward_line(output, "ok", status_code)


class ReloadLegacyPageTests(ForwardTestCase):
    """舊頁面送來帶 action 的本文：由任務服務回 400「請重新整理頁面」，照片函式不自己回答"""

    # spectra-scenario: backend-photo-extraction / Ask pages that still send an action to reload
    # spectra-scenario: backend-photo-extraction / Ask pages that still send an action to reload / requests from pages older than Web 1.9.0
    def test_ask_pages_that_still_send_an_action_to_reload(self):
        """範例表的四列：不帶 Idempotency-Key，回 400 與重新整理的說明；沒有讀寫任何任務、沒有派送 worker

        照片函式照樣轉送事件，也照樣印一行 submission_forward（任務服務有回答，所以是 ok、http_status 400），
        而且不再印舊的 legacy_action_request 紀錄。
        """
        for body in LEGACY_ACTION_BODIES:
            with self.subTest(action=body["action"]):
                self.reset()

                response, output = self.capture(self.backend.request, body)

                self.assert_response(response, 400, {"error": RELOAD_MESSAGE})
                self.assert_nothing_stored_or_dispatched()
                [sync_call] = self.backend.lambda_client.sync_invocations
                self.assertEqual(sync_call.payload, api_request(body))
                self.assert_forward_line(output, "ok", 400)
                self.assertEqual(event_json_lines(output, LEGACY_ACTION_EVENT), [])


class ForwardUnchangedTests(ForwardTestCase):
    """原樣轉送：照片函式不讀本文與標頭，任務服務收到的事件原封不動，回應原樣回傳"""

    # spectra-scenario: backend-photo-extraction / Forward a body without reading it
    def test_forward_a_body_without_reading_it(self):
        """spec 範例：本文是文字 {（不是合法的 JSON）

        任務服務替身固定回答 400 與一個物件；任務服務收到的事件原封不動，照片函式回傳替身的物件，一個欄位都沒有改。
        照片函式沒有碰 S3，也沒有派送任何事件。
        """
        self.answer_with(STAND_IN_RESPONSE)
        event = api_request({})
        event["body"] = "{"

        response, output = self.capture(self.backend.handle_event, event)

        [sync_call] = self.backend.lambda_client.sync_invocations
        self.assertEqual(sync_call.payload, event)
        self.assertEqual(response, STAND_IN_RESPONSE)
        self.assert_nothing_stored_or_dispatched()
        self.assert_forward_line(output, "ok", 400)

    def test_forward_any_unusual_event_without_looking_at_it(self):
        """本文是 null、base64 標記為真、標頭不是物件、完全沒有標頭或有未知的欄位，一律原封不動轉送，不另外回 400"""
        base64_event = api_request(SUBMISSION_BODY, headers=SUBMISSION_HEADERS)
        base64_event["isBase64Encoded"] = True
        headers_not_object = api_request(SUBMISSION_BODY)
        headers_not_object["headers"] = ["Idempotency-Key", JOB_ID]
        extra_field_event = api_request(SUBMISSION_BODY, headers=SUBMISSION_HEADERS)
        extra_field_event["anything"] = {"nested": [1, 2, 3]}
        events = (
            ("body_is_null", api_request(None)),
            ("body_is_base64", base64_event),
            ("headers_is_not_an_object", headers_not_object),
            ("no_headers", api_request(SUBMISSION_BODY)),
            ("unknown_event_field", extra_field_event),
        )
        for case_name, event in events:
            with self.subTest(case_name=case_name):
                self.reset()
                self.answer_with(STAND_IN_RESPONSE)

                response, output = self.capture(self.backend.handle_event, event)

                [sync_call] = self.backend.lambda_client.sync_invocations
                self.assertEqual(sync_call.payload, event)
                self.assertEqual(response, STAND_IN_RESPONSE)
                self.assert_nothing_stored_or_dispatched()
                self.assert_forward_line(output, "ok", 400)

    def test_forward_a_large_non_ascii_body_within_the_lambda_payload_limit(self):
        """本文是約 3.3 MB 的韓文時，轉給任務服務的內容不跳脫非 ASCII 字元，仍在 Lambda 同步呼叫的 6 MB 上限內

        舊的寫法把每個韓文字寫成 6 個位元組的 \\uXXXX，轉送的內容超過 6 MB，Lambda 以 RequestEntityTooLargeException 拒絕，
        使用者拿到 500（測試環境演練時重現過）。現在送出的內容和事件本身差不多大，由真正的任務服務回答：
        本文超過 16384 位元組，回 400 與重新整理的說明，不建立任務、不派送 worker。
        """
        event = api_request({"blog_url": "가" * 1_100_000}, headers=SUBMISSION_HEADERS)
        self.assertGreater(len(json.dumps(event)), LAMBDA_SYNC_PAYLOAD_LIMIT_BYTES, "測資要大到舊的寫法會超過上限")
        lambda_client = self.backend.lambda_client

        with mock.patch.object(lambda_client, "invoke", wraps=lambda_client.invoke) as invoke:
            response, output = self.capture(self.backend.handle_event, event)

        [call] = invoke.call_args_list
        sent_bytes = len(call.kwargs["Payload"].encode("utf-8"))
        self.assertLess(sent_bytes, LAMBDA_SYNC_PAYLOAD_LIMIT_BYTES)
        self.assertEqual(json.loads(call.kwargs["Payload"]), event)
        self.assertEqual(response["statusCode"], 400)
        self.assertEqual(response_body(response), {"error": RELOAD_MESSAGE})
        self.assert_nothing_stored_or_dispatched()
        self.assert_forward_line(output, "ok", 400)


class BusyJobServiceTests(ForwardTestCase):
    """Lambda 因並行名額不足拒絕轉送：任務服務沒有執行，回 503，使用者可以稍後以同一把 key 重送"""

    # spectra-scenario: backend-photo-extraction / Report a busy job service
    def test_report_a_busy_job_service(self):
        """被節流的轉送回 503 與忙碌的說明，標頭是 build_response 加的 CORS 標頭；只呼叫一次，沒有重試；

        照片函式沒有碰 S3、沒有派送事件，印一行 submission_forward（outcome 是 throttled，沒有 http_status）。
        """
        self.backend.lambda_client.throttle_next_call(function_name=JOB_SERVICE_FUNCTION_NAME)

        response, output = self.capture(self.backend.request, SUBMISSION_BODY, headers=SUBMISSION_HEADERS)

        self.assert_response(response, 503, {"error": BUSY_MESSAGE})
        [sync_call] = self.backend.lambda_client.sync_invocations
        self.assertEqual(sync_call.outcome, SYNC_THROTTLED)
        self.assert_nothing_stored_or_dispatched()
        self.assert_forward_line(output, "throttled")

    def test_use_the_same_busy_message_as_the_job_service(self):
        """照片函式的 503 說明和任務服務自己忙碌時回的說明是同一句：兩邊的常數相同，也等於 spec 寫的文字"""
        # 刻意讀兩個模組的私有常數：照片函式不能匯入 routes.jobs（邊界測試看守），所以兩邊各寫一份，
        # 只能由測試確認兩句一致；不為了測試把它們改成公開常數
        self.assertEqual(BUSY_MESSAGE, job_routes._SERVICE_BUSY_MESSAGE)
        self.assertEqual(BUSY_MESSAGE, photo_routes._SERVICE_BUSY_MESSAGE)


class FailedForwardTests(ForwardTestCase):
    """轉送失敗：以函式錯誤結束，只呼叫一次，印一行對應 outcome 的紀錄，不碰 S3、不派送事件"""

    # spectra-scenario: backend-photo-extraction / End the invocation when the forward fails
    # spectra-scenario: backend-photo-extraction / End the invocation when the forward fails / failed forwards
    def test_end_the_invocation_when_the_forward_fails(self):
        """範例表的前五列：函式錯誤、回傳清單、沒有 statusCode 的物件、statusCode 是布林、讀取逾時

        照片函式以例外結束（例外類別與 kind 如表所列），剛好一次呼叫嘗試，紀錄的 outcome 如表所列。
        """
        for case in FAILED_FORWARDS:
            with self.subTest(case_name=case.case_name):
                self.reset()
                case.arrange(self.backend)

                error, output = self.capture_error(
                    case.error_type, self.backend.request, SUBMISSION_BODY, headers=SUBMISSION_HEADERS
                )

                self.assertIs(type(error), case.error_type)
                self.assertEqual(error.kind, case.kind)
                [sync_call] = self.backend.lambda_client.sync_invocations
                self.assertEqual(sync_call.outcome, case.sync_outcome)
                self.assert_nothing_stored_or_dispatched()
                self.assert_forward_line(output, case.outcome)

    # spectra-scenario: backend-photo-extraction / End the invocation when the forward fails
    # spectra-scenario: backend-photo-extraction / End the invocation when the forward fails / failed forwards
    def test_end_the_invocation_without_calling_when_the_function_name_is_not_set(self):
        """範例表的第六列：環境變數是空字串，沒有嘗試任何呼叫，以 RuntimeError 結束，outcome 是 not_configured

        沒設定這個環境變數時也一樣；不退回其他函式，也沒有建立任何 AWS client。
        """
        for case_name, value in (("empty", ""), ("missing", None)):
            with self.subTest(case_name=case_name), mock.patch.dict(os.environ):
                self.reset()
                if value is None:
                    del os.environ[FUNCTION_NAME_ENV]
                else:
                    os.environ[FUNCTION_NAME_ENV] = value

                error, output = self.capture_error(
                    RuntimeError, self.backend.request, SUBMISSION_BODY, headers=SUBMISSION_HEADERS
                )

                self.assertIn(FUNCTION_NAME_ENV, str(error))
                self.assert_nothing_stored_or_dispatched()
                self.assert_no_function_called()
                self.assert_forward_line(output, "not_configured")

    def test_treat_a_status_code_that_is_not_an_integer_as_malformed(self):
        """statusCode 是布林、字串、浮點數或 null 都不算整數：以函式錯誤結束，outcome 是 malformed_response"""
        cases = (
            ("true", True),
            ("false", False),
            ("string", "200"),
            ("float", 200.0),
            ("null", None),
        )
        for case_name, status_code in cases:
            with self.subTest(case_name=case_name):
                self.reset()
                self.answer_with({"statusCode": status_code, "body": "{}"})

                error, output = self.capture_error(
                    workers.ServiceInvocationError, self.backend.request, SUBMISSION_BODY, headers=SUBMISSION_HEADERS
                )

                self.assertEqual(error.kind, CallFailureKind.MALFORMED_RESPONSE)
                self.assertEqual(len(self.backend.lambda_client.sync_invocations), 1)
                self.assert_forward_line(output, "malformed_response")

    def test_log_the_failure_kind_of_connection_and_aws_errors(self):
        """連不上 Lambda 服務與其他 AWS 錯誤：例外原樣往外拋，outcome 是失敗的 kind，紀錄不帶錯誤代碼與狀態碼"""
        failures = (
            workers.ServiceCallFailure("連不上 Lambda 服務", kind=CallFailureKind.CONNECTION_ERROR),
            workers.ServiceCallFailure(
                "呼叫失敗",
                kind=CallFailureKind.INVOKE_ERROR,
                error_code="AccessDeniedException",
                error_http_status=403,
            ),
        )
        for failure in failures:
            with self.subTest(kind=failure.kind), mock.patch.object(photo_routes, "invoke_sync", side_effect=failure):
                self.reset()
                error, output = self.capture_error(
                    workers.ServiceCallFailure, self.backend.request, SUBMISSION_BODY, headers=SUBMISSION_HEADERS
                )

                self.assertIs(error, failure)
                self.assert_forward_line(output, failure.kind.value)

    def test_not_catch_an_error_that_is_not_a_call_failure(self):
        """不是呼叫失敗的例外（程式寫錯）不攔截、原樣往外拋，也不印 submission_forward"""
        error_to_raise = ValueError("程式寫錯了")

        with mock.patch.object(photo_routes, "invoke_sync", side_effect=error_to_raise):
            error, output = self.capture_error(
                ValueError, self.backend.request, SUBMISSION_BODY, headers=SUBMISSION_HEADERS
            )

        self.assertIs(error, error_to_raise)
        self.assertEqual(event_json_lines(output, FORWARD_EVENT), [])


class UnknownPathTests(ForwardTestCase):
    """找不到路由：回 404，不讀本文，也不呼叫任何函式"""

    # spectra-scenario: backend-photo-extraction / Return 404 for an unknown path without parsing the body
    def test_return_404_for_an_unknown_path_without_parsing_the_body(self):
        """spec 範例：POST /api/whatsNew，本文是 {：回 404 與未知路徑的說明，沒有任何函式呼叫、沒有 S3 呼叫，也沒有轉送紀錄"""
        event = api_request({}, path="/api/whatsNew")
        event["body"] = "{"

        response, output = self.capture(self.backend.handle_event, event)

        self.assert_response(response, 404, {"error": "未知的路徑: /api/whatsNew"})
        self.assert_no_function_called()
        self.assertEqual(self.backend.s3.calls, [], "不該讀或寫任何 S3 物件")
        self.assertEqual(event_json_lines(output, FORWARD_EVENT), [])

    def test_return_404_for_another_method_on_the_photos_path(self):
        """同一個路徑的其他方法（GET /api/photos）也是未知路徑：回 404，不轉送"""
        event = api_request(None, method="GET")

        response, output = self.capture(self.backend.handle_event, event)

        self.assert_response(response, 404, {"error": "未知的路徑: /api/photos"})
        self.assert_no_function_called()
        self.assertEqual(self.backend.s3.calls, [], "不該讀或寫任何 S3 物件")
        self.assertEqual(event_json_lines(output, FORWARD_EVENT), [])


# 忽略 worker 事件時印出的那一行紀錄，event 欄位的固定值
IGNORED_LOG_EVENT = "worker_event_ignored"

# 照片函式不負責的 worker 事件：範例表 Ignored worker events 照片函式的三列（不認得的類型、package、類型不是字串），
# 加上一個補充（_async_worker 是 False）；每一列是子測試名稱、交給入口的事件，以及預期紀錄裡 event 以外的欄位。
# 照片函式只執行 photos，所以 accepted_types 都是 ["photos"]；package 那一列的打包 worker 是打包服務函式的工作，
# 同一個行程裡 packager_app 已經註冊了 package worker，照片函式仍要忽略它，靠的是自己負責的類型清單
IGNORED_PHOTO_EVENTS = (
    (
        "unknown_type",
        {"_async_worker": True, "_worker_type": "thumbnail", "job_id": "abc"},
        {"reason": "not_accepted", "worker_type": "thumbnail", "accepted_types": ["photos"], "job_id": "abc"},
    ),
    (
        "package_type",
        {"_async_worker": True, "_worker_type": "package", "package_id": "p1", "job_id": "abc", "indices": None},
        {
            "reason": "not_accepted",
            "worker_type": "package",
            "accepted_types": ["photos"],
            "job_id": "abc",
            "package_id": "p1",
        },
    ),
    (
        "non_string_type",
        {"_async_worker": True, "_worker_type": ["photos"], "job_id": "abc"},
        {"reason": "invalid_type", "worker_type": None, "accepted_types": ["photos"], "job_id": "abc"},
    ),
    (
        "async_worker_false",
        {"_async_worker": False, "_worker_type": "thumbnail", "job_id": "abc"},
        {"reason": "not_accepted", "worker_type": "thumbnail", "accepted_types": ["photos"], "job_id": "abc"},
    ),
)


class HandledAsBeforeTests(ForwardTestCase):
    """OPTIONS preflight 與背景 worker 事件照舊處理，不轉送給任務服務"""

    def test_answer_a_preflight_request_without_forwarding(self):
        """OPTIONS 請求直接回 preflight 回應（204、CORS 標頭），沒有呼叫任何函式，也沒有轉送紀錄"""
        event = api_request(None, method="OPTIONS")

        response, output = self.capture(self.backend.handle_event, event)

        self.assertEqual(response["statusCode"], 204)
        self.assertEqual(response["headers"], dict(CORS_HEADERS))
        self.assert_no_function_called()
        self.assertEqual(self.backend.s3.calls, [], "不該讀或寫任何 S3 物件")
        self.assertEqual(event_json_lines(output, FORWARD_EVENT), [])

    # spectra-scenario: backend-image-packaging / Ignore a worker event that the entry does not run
    # spectra-scenario: backend-image-packaging / Ignore a worker event that the entry does not run / Ignored worker events
    def test_ignore_a_worker_event_that_the_photo_function_does_not_run(self):
        """照片函式回傳 None 並印出剛好一行 worker_event_ignored，整個內容等於 event 欄位加上表裡預期的欄位

        沒有任何 S3 呼叫、沒有任何函式呼叫（同步與非同步都沒有），也沒有擷取或下載圖片，更沒有轉送給任務服務。
        事先保存了一份已完成的任務，事件結束後沒有被改動。
        """
        stored_job = completed_regular_job(JOB_ID, STORED_URL)
        for case_name, event, logged_fields in IGNORED_PHOTO_EVENTS:
            with self.subTest(case_name=case_name):
                self.reset()
                self.backend.s3.seed_json(job_key(), stored_job)

                result, output = self.capture(self.backend.handle_event_at, Entry.PHOTO, event)

                self.assertIsNone(result)
                self.assertEqual(self.backend.s3.calls, [])
                self.assertEqual(self.backend.lambda_client.invocations, [])
                self.assertEqual(self.backend.lambda_client.sync_invocations, [])
                self.assertEqual(self.backend.extraction.calls, [])
                self.assertEqual(self.backend.images.requested_urls, [])
                self.assertEqual(self.backend.s3.read_json(job_key()), stored_job)
                logged_entries = [json.loads(line) for line in event_json_lines(output, IGNORED_LOG_EVENT)]
                self.assertEqual(logged_entries, [{"event": IGNORED_LOG_EVENT, **logged_fields}])
                self.assertEqual(event_json_lines(output, FORWARD_EVENT), [])


class SharedRoutesTests(ForwardTestCase):
    """兩種照片任務（一般與 AI）都經同一組路由建立與查詢，期限都是建立時間加 480 秒"""

    def submit_regular_job_through_the_photo_function(self, key: str, blog_url: str):
        """一般任務：經照片函式送 POST /api/photos（照片函式轉給任務服務，這是 04 上線後的實際路徑），確認回 202

        Args:
            key: Idempotency-Key，也是任務 ID
            blog_url: 文章網址
        """
        response, _ = self.capture(self.backend.request, {"blog_url": blog_url}, headers={"Idempotency-Key": key})

        self.assert_response(response, 202, {"job_id": key, "status": "processing"})

    def submit_ai_job_as_the_go_function_would(self, key: str, blog_url: str):
        """AI 任務：送出 Go 函式收到 POST /api/photos/agent 之後會送給任務服務的內部請求，確認任務被建立

        POST /api/photos/agent 由 Go 函式回應，Python 的測試環境沒有 Go 函式可以收請求；
        Go 收到它之後做的事，就是以這個 create 內部請求（格式見 contracts/job/operations.json 的 create_new_job）
        請任務服務建立 parser 是 ai 的任務，所以這裡直接送這個請求給任務服務入口，建立之後任務的路由與期限和一般任務相同。

        Args:
            key: Idempotency-Key，也是任務 ID
            blog_url: 文章網址
        """
        request = {"op": "create", "job_id": key, "blog_url": blog_url, "parser": "ai"}

        result = self.backend.handle_event_at(Entry.JOB_SERVICE, request)

        self.assertIs(result["ok"], True)
        self.assertIs(result["created"], True)
        self.assertEqual(result["next"], "dispatch")

    # spectra-scenario: photo-jobs / Follow both kinds of jobs through the same routes
    # spectra-scenario: photo-jobs / Follow both kinds of jobs through the same routes / submissions of both kinds
    def test_follow_both_kinds_of_jobs_through_the_same_routes(self):
        """範例表的兩列：先提交，保存的任務有指定的 parser 與期限（建立時間加 480 秒），再以同一條 GET /api/jobs/{job_id}
        查詢，回 200 與 processing（結果還是 null，所以不帶 result）
        """
        rows = (
            ("regular", REGULAR_KEY, REGULAR_URL, self.submit_regular_job_through_the_photo_function),
            ("ai", AI_KEY, AI_URL, self.submit_ai_job_as_the_go_function_would),
        )
        for parser, key, blog_url, submit in rows:
            with self.subTest(parser=parser):
                self.reset()

                submit(key, blog_url)
                status_response = self.backend.handle_event_at(Entry.JOB_SERVICE, job_status_event(key))

                stored_job = self.backend.s3.read_json(job_key(key))
                self.assertEqual(stored_job["parser"], parser)
                self.assertEqual(stored_job["expires_at"], EXPIRES_AT)
                self.assertEqual(stored_job["created_at"], CREATED_AT)
                self.assertEqual(status_response["statusCode"], 200)
                self.assertEqual(response_body(status_response), {"job_id": key, "status": "processing"})

    # spectra-scenario: photo-jobs / Refuse a body that selects an operation
    def test_refuse_a_body_that_selects_an_operation(self):
        """已完成的一般任務存在時，照片函式收到帶 action 的本文（不帶 key）：回 400 與重新整理的說明，保存的任務沒有改動"""
        stored_job = completed_regular_job(REGULAR_KEY, REGULAR_URL)
        self.backend.s3.seed_json(job_key(REGULAR_KEY), stored_job)
        body = {"action": "status", "job_id": REGULAR_KEY}

        response, _ = self.capture(self.backend.request, body)

        self.assert_response(response, 400, {"error": RELOAD_MESSAGE})
        self.assertEqual(self.backend.s3.read_json(job_key(REGULAR_KEY)), stored_job)
        self.assertEqual(self.backend.s3.keys("jobs/"), [job_key(REGULAR_KEY)])
        self.assert_nothing_stored_or_dispatched()


if __name__ == "__main__":
    unittest.main()
