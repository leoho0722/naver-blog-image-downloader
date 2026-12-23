"""debug 輸出不記請求內容：驗證 spec backend-api-routes 的需求「Debug output does not record request contents」

背景（#143）：helper.debug_print 每次都把訊息收進 log list（helper.get_logs 取得的那份），環境變數 DEBUG_MODE 有值時再印到標準輸出
（也就是 CloudWatch）。正式環境的三支 Python 函式都開著 DEBUG_MODE，所以入口或請求檢查若把事件整個記下來，
使用者的整個請求（本文裡的網址、標頭、帳號 ID、使用者的 IP）都會被印進 CloudWatch。

涵蓋兩個情境：
- Record a summary of each event in the photo function：照片函式的入口只記一筆事件摘要，不記事件本身。
  範例表四種事件各跑一個子測試，確認 log list 的第一筆是摘要、含表中的值、不含事件的其他欄位，而且沒有第二筆摘要。
  範例表的 worker 事件刻意用照片函式會忽略的類型（package、7）：照片函式執行擷取 worker 時，worker 開始就會清空 log list，
  第一筆摘要會被清掉，所以這裡不用 photos。HTTP 與清單那兩列照片函式也一律忽略，所以四列的入口回傳值都是 None，
  log list 只取決於照片函式自己，不需要任務服務替身。
- Keep request contents out of debug output：開著 DEBUG_MODE，帶著帳號 ID、使用者的 IP 與標頭、本文標記的請求
  送給任務服務、照片函式與打包服務，標準輸出全文與收集的 log list 都不含這些標記（範例表三列）：
  任務服務那一列是 API Gateway 直接送來的 POST /api/photos，先確認請求真的被處理（回 202、任務建立、擷取 worker 派送一次），
  測試才不是空轉；照片函式那一列是同一個事件，照片函式忽略它，回 None、印一行 event_ignored；
  打包服務那一列先確認回 202、建立打包並派送打包 worker。

另外有一個補充測試（不屬於任何 scenario）：事件摘要的函式面對任何型別、任何奇怪內容的事件都不拋出例外，
而且一定是一行、能以 UTF-8 編碼的文字。

S3、Lambda、擷取與圖片下載都是記憶體替身，不會連到真正的 AWS，也不會連到 Naver。
"""

import contextlib
import io
import json
import os
import unittest
from typing import Any, NamedTuple
from unittest import mock

from flow_fakes import api_request, event_json_lines, response_body
from flow_wiring import (
    EXTRACTION_FUNCTION_NAME,
    Backend,
    Entry,
    install_backend_fakes,
)

import app
import helper

# 事件帶的帳號 ID（requestContext.accountId）：標準輸出與 log list 都不該出現它
ACCOUNT_ID = "123456789012"
# 使用者的 IP（標頭 x-forwarded-for 的值，也放在 requestContext.http.sourceIp）：標準輸出與 log list 都不該出現它
SOURCE_IP = "203.0.113.7"
# 標頭 x-debug-marker 的值：用來確認標頭沒有被記下來
HEADER_MARKER = "header-marker-7f3a"
# 照片函式那一列的本文標記：藏在請求本文的網址裡（部落格 ID），用來確認使用者送來的網址沒有被記下來
PHOTO_BODY_MARKER = "bodymarkeruser"
# 照片函式那一列送出的文章網址，帶著上面的本文標記
SUBMITTED_BLOG_URL = f"https://blog.naver.com/{PHOTO_BODY_MARKER}/225000000011"
# 打包服務那一列的本文標記：放在請求本文的 note 欄位，打包規則不會用到這個欄位
PACKAGE_BODY_MARKER = "body-marker-9c2e"
# 照片函式那一列帶的 Idempotency-Key（小寫 UUID，版本 4、變體 8），也是任務服務建立的任務的 job_id
IDEMPOTENCY_KEY = "00000000-0000-4000-8000-0000000000d1"
# 打包服務那一列事先存好的已完成任務的 job_id；任務編號本來就是打包請求的必要欄位，不是要隱藏的內容
PACKAGE_JOB_ID = "completed-job-4e8d"
# 事先存好的已完成任務所屬的文章網址
STORED_BLOG_URL = "https://blog.naver.com/user/1"
# 事先存好的已完成任務保存的圖片網址：主機在核准清單內
IMAGE_URLS = ["https://postfiles.pstatic.net/blog/a.jpg?type=w3840"]
# 事先存好的已完成任務的建立時間（UTC 秒）
JOB_CREATED_AT = 1_699_999_000
# 開啟 DEBUG_MODE 要設定的環境變數：helper.debug_print 每次呼叫才讀它，所以只在呼叫入口的這段時間設定即可
DEBUG_MODE_ENVIRONMENT = {"DEBUG_MODE": "1"}
# 事件摘要那一筆紀錄的開頭：照片函式入口記的摘要一定以它開頭，用來數摘要有幾筆
SUMMARY_PREFIX = "事件摘要："
# 照片函式忽略不是 worker 事件的事件時，印出的那一行紀錄解析後的內容（spec 範例表第二列：回 None、印一行 event_ignored）
IGNORED_ENTRY = {"event": "event_ignored", "reason": "not_a_worker_event"}
# 摘要在 _worker_type 不是字串時寫的說明
NO_USABLE_TYPE_TEXT = "沒有可用的類型"
# 範例表第二列的 job_id（worker 事件帶的識別碼，摘要要記它）
WORKER_JOB_ID = "00000000-0000-4000-8000-000000000011"
# 範例表第二列的 note 欄位標記：事件的其他欄位，摘要不該出現它
WORKER_NOTE_MARKER = "field-marker-5d1b"
# 範例表第一列的本文標記：事件的其他欄位（請求本文），摘要不該出現它
SUMMARY_BODY_MARKER = "body-marker-7a8b"
# 範例表第一列的查詢字串標記：事件的其他欄位（rawQueryString 與 queryStringParameters），摘要不該出現它
QUERY_MARKER = "query-marker-1a2b"
# 範例表第一列的 cookie 標記：事件的其他欄位（cookies），摘要不該出現它
COOKIE_MARKER = "cookie-marker-3c4d"
# 範例表第一列的路徑參數標記：事件的其他欄位（pathParameters），摘要不該出現它
PATH_PARAMETER_MARKER = "path-marker-5e6f"


def add_request_markers(event: dict) -> dict:
    """替 API Gateway 事件加上請求內容的標記：標頭有使用者的 IP 與標記，requestContext 有帳號 ID 與來源 IP

    直接改動並回傳傳入的事件；事件原本的標頭（例如 Idempotency-Key）會保留。

    Args:
        event: api_request 組出的事件
    """
    event["headers"] = {"x-forwarded-for": SOURCE_IP, "x-debug-marker": HEADER_MARKER, **event.get("headers", {})}
    event["requestContext"]["accountId"] = ACCOUNT_ID
    event["requestContext"]["http"]["sourceIp"] = SOURCE_IP
    return event


def build_request_event(
    body: dict[str, Any],
    *,
    path: str,
    stage: str = "$default",
    extra_headers: dict[str, str] | None = None,
) -> dict:
    """組出一個帶著請求內容的 POST 事件，標記見 add_request_markers

    Args:
        body: 請求本文，以 JSON 字串放進事件
        path: 請求路徑，放進 rawPath
        stage: API Gateway 的 stage 名稱，放進 requestContext.stage
        extra_headers: 再多帶的標頭，例如 {"Idempotency-Key": ...}；沒給就只有 x-forwarded-for 與 x-debug-marker

    Returns:
        API Gateway v2（HTTP API）格式的事件 dict
    """
    return add_request_markers(api_request(body, path=path, method="POST", stage=stage, headers=extra_headers))


def build_summary_http_event() -> dict:
    """範例表第一列的事件：POST，rawPath 是 /default/api/photos，另外帶本文、標頭、查詢字串、cookie 與路徑參數

    摘要只該記方法與路徑，這些其他欄位都帶了各自的標記，測試才能確認它們沒有被記下來。
    """
    event = build_request_event(
        {"blog_url": SUBMITTED_BLOG_URL, "note": SUMMARY_BODY_MARKER},
        path="/default/api/photos",
        stage="default",
    )
    event["rawQueryString"] = f"query={QUERY_MARKER}"
    event["queryStringParameters"] = {"query": QUERY_MARKER}
    event["cookies"] = [f"session={COOKIE_MARKER}"]
    event["pathParameters"] = {"proxy": PATH_PARAMETER_MARKER}
    return event


class EventSummaryCase(NamedTuple):
    """範例表 Event summaries 的一列：送進照片函式的事件，以及摘要該有與不該有的內容"""

    # 子測試的名稱：用來在失敗訊息裡辨認是哪一列
    case_name: str
    # 送進照片函式入口的事件，型別不固定（範例表有 dict，也有清單）
    event: Any
    # 摘要裡一定要有的文字：表中「Summary names」寫的值
    expected_texts: tuple[str, ...]
    # 摘要裡一定不能有的文字：事件的其他欄位，或表中寫「not」「no」的值
    forbidden_texts: tuple[str, ...]


# 範例表 Event summaries 的四列。照片函式對四種事件都沒有回傳值（回傳 None）：
# HTTP 與清單那兩列不是 worker 事件，一律忽略並印 event_ignored；兩個 worker 事件的類型不是 photos，照片函式忽略它們，
# 印 worker_event_ignored
EVENT_SUMMARY_CASES = (
    EventSummaryCase(
        case_name="http_api_event",
        event=build_summary_http_event(),
        expected_texts=("POST", "/default/api/photos"),
        forbidden_texts=(
            ACCOUNT_ID,
            SOURCE_IP,
            HEADER_MARKER,
            SUMMARY_BODY_MARKER,
            QUERY_MARKER,
            COOKIE_MARKER,
            PATH_PARAMETER_MARKER,
        ),
    ),
    EventSummaryCase(
        case_name="worker_event_with_string_fields",
        event={"_async_worker": True, "_worker_type": "package", "job_id": WORKER_JOB_ID, "note": WORKER_NOTE_MARKER},
        expected_texts=("package", WORKER_JOB_ID),
        forbidden_texts=(WORKER_NOTE_MARKER, "note"),
    ),
    EventSummaryCase(
        case_name="worker_event_with_unusable_fields",
        event={"_async_worker": True, "_worker_type": 7, "job_id": 123},
        expected_texts=(NO_USABLE_TYPE_TEXT,),
        forbidden_texts=("job_id", "123"),
    ),
    EventSummaryCase(
        case_name="list_event",
        event=["not", "an", "object"],
        expected_texts=("list",),
        forbidden_texts=("not", "object"),
    ),
)

# 事件摘要函式要能面對的奇怪事件：每一個都要回一行文字，不拋出例外。
# 落單的代理字元用六個 ASCII 字元的跳脫文字寫在原始碼裡，執行時才變成真正的代理字元，原始碼本身不含它
ODD_EVENTS = (
    ("none", None),
    ("string", "text"),
    ("number", 7),
    ("empty_list", []),
    ("empty_dict", {}),
    ("request_context_is_none", {"requestContext": None}),
    ("http_is_none", {"requestContext": {"http": None}}),
    ("http_is_a_list", {"requestContext": {"http": []}}),
    ("http_fields_are_not_strings", {"requestContext": {"http": {"method": 5}}, "rawPath": ["x"]}),
    ("http_fields_have_a_newline", {"requestContext": {"http": {"method": "PO\nST"}}, "rawPath": "/a\r\nb"}),
    ("worker_flag_only", {"_async_worker": True}),
    ("worker_flag_is_none", {"_async_worker": None, "_worker_type": [], "job_id": {}, "package_id": 3}),
    (
        "worker_fields_have_a_newline_and_a_lone_surrogate",
        {"_async_worker": True, "_worker_type": "a\nb", "job_id": "\ud800", "package_id": "x\ry"},
    ),
    ("worker_event_that_also_looks_like_http", {"_async_worker": True, "requestContext": {"http": {"method": "POST"}}}),
)


def job_results_key(job_id: str) -> str:
    """回傳任務文件在 S3 的位置"""
    return f"jobs/{job_id}/{job_id}_results.json"


def seed_completed_job(backend: Backend, job_id: str):
    """事先在 S3 放入一個已完成的一般任務，保存了一個圖片網址"""
    backend.s3.seed_json(
        job_results_key(job_id),
        {
            "job_id": job_id,
            "status": "completed",
            "blog_url": STORED_BLOG_URL,
            "result": {
                "total_images": len(IMAGE_URLS),
                "successful_downloads": len(IMAGE_URLS),
                "failure_downloads": 0,
                "image_urls": IMAGE_URLS,
                "errors": [],
                "elapsed_time": 0.5,
            },
            "created_at": JOB_CREATED_AT,
        },
    )


def log_text(logs: list[dict]) -> str:
    """把收集的 log list 轉成一段文字：每筆紀錄轉成 JSON，所以標記出現在任何欄位、任何深度都找得到

    不含 timestamp 欄位：它是浮點數，轉成文字後的數字可能剛好和標記撞在一起。
    """
    entries = [{key: value for key, value in entry.items() if key != "timestamp"} for entry in logs]
    return json.dumps(entries, ensure_ascii=False, default=str)


class DebugOutputTestCase(unittest.TestCase):
    """兩個情境共用的準備與檢查：每個測試前後清空收集的 log，以及開著 DEBUG_MODE 呼叫入口並收下標準輸出"""

    def setUp(self):
        """每個測試開始時清空收集的 log，結束時再清一次，避免 log 殘留到其他測試"""
        helper.clear_logs()
        self.addCleanup(helper.clear_logs)

    def call_with_debug_mode(self, backend: Backend, entry: Entry, event: Any) -> tuple[Any, str]:
        """開著 DEBUG_MODE，把事件交給指定的入口，回傳入口的回傳值與這次呼叫印到標準輸出的全文

        Args:
            backend: 接好替身的後端
            entry: 要呼叫的入口
            event: 要交給入口的事件

        Returns:
            （入口的回傳值，標準輸出的全文）
        """
        output = io.StringIO()
        with mock.patch.dict(os.environ, DEBUG_MODE_ENVIRONMENT), contextlib.redirect_stdout(output):
            result = backend.handle_event_at(entry, event)
        return result, output.getvalue()


class EventSummaryTest(DebugOutputTestCase):
    """照片函式（app.lambda_handler）的入口只記一筆事件摘要，不記事件本身"""

    # spectra-scenario: backend-api-routes / Record a summary of each event in the photo function
    # spectra-scenario: backend-api-routes / Record a summary of each event in the photo function / Event summaries
    def test_record_a_summary_of_each_event_in_the_photo_function(self):
        """範例表四列各跑一個子測試：log list 第一筆是摘要，含表中的值、不含其他欄位，沒有第二筆摘要

        每個子測試都重新安裝替身，DEBUG_MODE 開著。
        另外確認摘要有照 helper.debug_print 的規則印到標準輸出，也確認入口沒有回傳值（四種事件照片函式都只忽略，不回應），
        才知道事件真的走完了入口。
        """
        for case in EVENT_SUMMARY_CASES:
            with self.subTest(case_name=case.case_name):
                backend = install_backend_fakes(self)
                helper.clear_logs()

                result, printed = self.call_with_debug_mode(backend, Entry.PHOTO, case.event)
                logs = helper.get_logs()

                self.assertIsNone(result)
                self.assertGreaterEqual(len(logs), 1)
                summary = logs[0].get("message")
                self.assertIsInstance(summary, str, "第一筆紀錄應該是 debug_print 記下的摘要")
                self.assertTrue(summary.startswith(SUMMARY_PREFIX), f"第一筆紀錄應該是事件摘要：{summary!r}")
                for expected_text in case.expected_texts:
                    self.assertIn(expected_text, summary)
                for forbidden_text in case.forbidden_texts:
                    self.assertNotIn(forbidden_text, summary)
                summaries = [
                    entry
                    for entry in logs
                    if isinstance(entry.get("message"), str) and entry["message"].startswith(SUMMARY_PREFIX)
                ]
                self.assertEqual(len(summaries), 1, "log list 裡只該有一筆事件摘要")
                self.assertIn(f"[DEBUG] {summary}", printed, "DEBUG_MODE 開著時，摘要要印到標準輸出")


class DescribeEventSafetyTest(unittest.TestCase):
    """事件摘要的函式不論收到什麼事件都不拋例外（入口一開始就呼叫它，它拋錯會讓整次呼叫失敗）"""

    def test_describe_any_event_without_raising(self):
        """奇怪型別與內容的事件各跑一個子測試：回一行以「事件摘要：」開頭的文字，能以 UTF-8 編碼

        一行：欄位值裡的換行會寫成跳脫文字，不會讓摘要變成多行。能以 UTF-8 編碼：落單的代理字元也寫成跳脫文字，
        印出摘要時 print 才不會拋出編碼錯誤。這是 spec「Debug output does not record request contents」需求內文的補充
        （建立摘要不拋出例外），不屬於任何一個 scenario，所以不標 spectra-scenario。
        """
        for case_name, event in ODD_EVENTS:
            with self.subTest(case_name=case_name):
                summary = app._describe_event(event)

                self.assertIsInstance(summary, str)
                self.assertTrue(summary.startswith(SUMMARY_PREFIX))
                self.assertNotIn("\n", summary)
                self.assertNotIn("\r", summary)
                summary.encode("utf-8")


class RequestContentsTest(DebugOutputTestCase):
    """請求內容不會被印進標準輸出，也不會被收進 log list：任務服務、照片函式（忽略事件）與打包服務"""

    def build_photo_submission_event(self) -> dict:
        """組出範例表第 1、2 列的事件：帶帳號 ID、使用者的 IP、標頭標記，本文是帶標記的文章網址與有效的 Idempotency-Key

        任務服務收到它會建立任務並派送擷取 worker，照片函式收到同一個事件則忽略它。
        """
        return build_request_event(
            {"blog_url": SUBMITTED_BLOG_URL},
            path="/api/photos",
            extra_headers={"Idempotency-Key": IDEMPOTENCY_KEY},
        )

    def assert_no_request_contents(self, printed: str, collected_logs: dict[str, list[dict]], body_marker: str):
        """檢查標準輸出全文與每一份收集的 log list 都不含帳號 ID、使用者的 IP、標頭標記與這一列的本文標記

        每個標記各自一個子測試，這樣一次失敗就能看到全部漏出的標記。

        Args:
            printed: 標準輸出的全文
            collected_logs: 函式的說明對應它收集的 log list，說明寫進失敗訊息，例如「照片函式」
            body_marker: 這一列的本文標記
        """
        for marker in (ACCOUNT_ID, SOURCE_IP, HEADER_MARKER, body_marker):
            with self.subTest(marker=marker):
                self.assertNotIn(marker, printed, f"標準輸出不該出現「{marker}」")
                for function_description, logs in collected_logs.items():
                    self.assertNotIn(marker, log_text(logs), f"{function_description}的 log list 不該出現「{marker}」")

    # spectra-scenario: backend-api-routes / Keep request contents out of debug output
    # spectra-scenario: backend-api-routes / Keep request contents out of debug output / Events that carry request contents
    def test_keep_request_contents_out_of_debug_output_in_the_job_service(self):
        """POST /api/photos 直接送給任務服務入口：標準輸出全文與任務服務的 log list 都不含請求內容

        API Gateway 的 POST /api/photos 直接交給任務服務。事件帶帳號 ID、x-forwarded-for 的 IP、標頭標記，
        本文是帶標記的文章網址與有效的 Idempotency-Key。
        先確認請求真的被處理（回 202、任務建立且保存的網址帶著本文標記、擷取 worker 派送一次、沒有同步呼叫任何函式），
        再檢查標記，測試才不會因為請求根本沒被處理而空過。任務服務處理成功的提交不印 debug 訊息，標準輸出與 log list
        可能是空的，所以接著以同樣的標頭標記查詢這個任務的進度：這個請求會印 [DEBUG] 的回應內容，
        證明 DEBUG_MODE 真的開著，也確認任務服務印出來的 debug 行不含請求內容。
        """
        backend = install_backend_fakes(self)
        helper.clear_logs()

        response, printed = self.call_with_debug_mode(backend, Entry.JOB_SERVICE, self.build_photo_submission_event())
        job_service_logs = helper.get_logs()

        # 請求真的被處理：回 202、任務由任務服務建立（保存的網址帶著本文標記）、擷取 worker 剛好派送一次
        self.assertEqual(response["statusCode"], 202)
        self.assertEqual(response_body(response), {"job_id": IDEMPOTENCY_KEY, "status": "processing"})
        stored_job = backend.s3.read_json(job_results_key(IDEMPOTENCY_KEY))
        self.assertIn(PHOTO_BODY_MARKER, stored_job["blog_url"])
        dispatches = backend.lambda_client.invocations
        self.assertEqual(len(dispatches), 1)
        self.assertEqual(dispatches[0].function_name, EXTRACTION_FUNCTION_NAME)
        self.assertEqual(dispatches[0].payload["job_id"], IDEMPOTENCY_KEY)
        self.assertEqual(backend.lambda_client.sync_invocations, [])

        status_event = add_request_markers(
            api_request(
                None,
                path=f"/api/jobs/{IDEMPOTENCY_KEY}",
                method="GET",
                route_key="GET /api/jobs/{job_id}",
                path_parameters={"job_id": IDEMPOTENCY_KEY},
            )
        )
        status_response, status_printed = self.call_with_debug_mode(backend, Entry.JOB_SERVICE, status_event)
        status_logs = helper.get_logs()
        self.assertEqual(status_response["statusCode"], 200)
        # DEBUG_MODE 真的開著：查詢進度的回應內容以 [DEBUG] 開頭印到標準輸出，也收進 log list
        self.assertIn("[DEBUG] Response: ", status_printed)
        self.assertGreaterEqual(len(status_logs), 1)

        self.assert_no_request_contents(
            printed + status_printed,
            {"任務服務（提交）": job_service_logs, "任務服務（查詢進度）": status_logs},
            PHOTO_BODY_MARKER,
        )

    # spectra-scenario: backend-api-routes / Keep request contents out of debug output
    # spectra-scenario: backend-api-routes / Keep request contents out of debug output / Events that carry request contents
    def test_keep_request_contents_out_of_debug_output_when_the_photo_function_ignores_the_event(self):
        """同一個 POST /api/photos 事件送給照片函式：回 None、印剛好一行 event_ignored，標準輸出與 log list 都不含請求內容

        照片函式只記一筆事件摘要與 event_ignored，不呼叫任何函式、不讀寫 S3。先確認這些事實，
        並確認 DEBUG_MODE 真的開著（標準輸出有 [DEBUG] 的摘要行），再檢查標記，測試才不會空過。
        """
        backend = install_backend_fakes(self)
        helper.clear_logs()

        result, printed = self.call_with_debug_mode(backend, Entry.PHOTO, self.build_photo_submission_event())
        photo_logs = helper.get_logs()

        # 事件被忽略：回 None、剛好一行 event_ignored，沒有 S3 呼叫，也沒有任何函式呼叫
        self.assertIsNone(result)
        ignored_lines = event_json_lines(printed, "event_ignored")
        self.assertEqual([json.loads(line) for line in ignored_lines], [IGNORED_ENTRY])
        self.assertEqual(backend.s3.calls, [])
        self.assertEqual(backend.lambda_client.sync_invocations, [])
        self.assertEqual(backend.lambda_client.invocations, [])
        # DEBUG_MODE 真的開著：照片函式記下事件摘要與 event_ignored，標準輸出有 [DEBUG] 的摘要行
        self.assertEqual(len(photo_logs), 2)
        self.assertIn(f"[DEBUG] {SUMMARY_PREFIX}", printed)

        self.assert_no_request_contents(printed, {"照片函式": photo_logs}, PHOTO_BODY_MARKER)

    # spectra-scenario: backend-api-routes / Keep request contents out of debug output
    # spectra-scenario: backend-api-routes / Keep request contents out of debug output / Events that carry request contents
    def test_keep_request_contents_out_of_debug_output_in_the_packaging_service(self):
        """POST /api/packages 經打包服務入口：標準輸出全文與打包服務的 log list 都不含請求內容

        事先在 S3 存一個已完成的任務，請求本文是 job_id、indices 與帶標記的 note 欄位。
        先確認回 202、建立了打包並派送了打包 worker，再檢查標記，測試才不會因為請求根本沒被處理而空過。
        """
        backend = install_backend_fakes(self)
        seed_completed_job(backend, PACKAGE_JOB_ID)
        event = build_request_event(
            {"job_id": PACKAGE_JOB_ID, "indices": [0], "note": PACKAGE_BODY_MARKER},
            path="/api/packages",
        )
        helper.clear_logs()

        response, printed = self.call_with_debug_mode(backend, Entry.PACKAGER, event)
        packager_logs = helper.get_logs()

        # 請求真的被處理：回 202、帶打包編號、打包 worker 派送一次（只派送，沒有執行）
        self.assertEqual(response["statusCode"], 202)
        package_id = response_body(response)["package_id"]
        self.assertEqual(
            [invocation.payload.get("package_id") for invocation in backend.pending_invocations()], [package_id]
        )
        # DEBUG_MODE 真的開著：打包服務至少記下一筆紀錄，標準輸出有 [DEBUG] 的行
        self.assertGreaterEqual(len(packager_logs), 1)
        self.assertIn("[DEBUG] ", printed)

        self.assert_no_request_contents(printed, {"打包服務": packager_logs}, PACKAGE_BODY_MARKER)


if __name__ == "__main__":
    unittest.main()
