"""任務服務的一般任務提交測試：驗證 spec backend-job-service 的需求「The job service accepts regular job submissions」

API Gateway 的 HTTP 請求（routeKey 是 POST /api/photos，帶 Idempotency-Key 標頭）直接交給任務服務的入口
（Backend.handle_event_at(Entry.JOB_SERVICE, ...)），S3 與 Lambda 都是記憶體替身，不會連到真正的 AWS，時間一律用固定時鐘。
斷言的有回應的狀態碼與內容、保存的任務、派送的 Event 呼叫（次數與內容）、印出的 submit_rejected 與 dispatch_failure 紀錄。分成幾段：
- 受理新提交（AcceptSubmissionTests）：範例「Accept a new regular submission」、派送只呼叫一次且關閉 SDK 重試、
  派送出去的事件交給照片函式入口，以及用內部請求代替擷取 worker，確認只靠事件裡的 job_id 就能認領並完成任務
- 沒有通過檢查的請求（RejectedRequestTests）：範例表「Rejected submission requests」的每一列，加上欄位型別、
  標頭寫法、本文大小邊界與 base64 本文的檢查；都回 400，不讀寫 S3、不呼叫任何 Lambda，印一行 invalid_request；
  回應的 error 是說明加上「（錯誤代碼：N）」，紀錄帶整數的 error_code 與對應的 error_meaning
- 重送（RepeatedSubmissionTests）：範例表「Repeated submissions」的每一列，加上逾期收斂、保存的任務沒有 parser（回 409）、
  失敗說明的挑選與資料格式錯誤
- 派送結果（DispatchOutcomeTests）：範例表「Dispatch outcomes」的每一列，加上確定拒絕與結果不明的分類、
  reject_dispatch 的競爭與錯誤
- 重送時派送被確定拒絕（RepeatedDispatchRejectionTests）：範例表「Definite rejections of a repeated dispatch」的每一列，
  回 503、任務維持處理中、沒有呼叫 reject_dispatch；加上 create 回的 created 不是布林時當成程式有誤
- dispatch_failure 的印出時機（DispatchFailureLogTimingTests）：派送被確定拒絕、reject_dispatch 之後以例外結束時，
  dispatch_failure 已經印在例外之前
- 拒絕的原因（RejectionReasonTests）：範例表「Rejection reasons」的每一列，加上 conflict 沒有帶認得的 field 時照舊回 503
- 設定與範圍（ConfigurationTests、RouteScopeTests）：沒設定 EXTRACTION_FUNCTION_NAME 時在建立任務之前結束、
  Cache-Control 不外漏、內部請求不派送、其他錯誤不攔截

不重複測 create 與 reject_dispatch 的任務規則本身（tests/test_job_service_writes.py 與共用範例已涵蓋），
這裡只確認提交入口依它們的結果回應與印紀錄。
"""

import base64
import contextlib
import io
import json
import os
import unittest
from collections.abc import Callable
from dataclasses import dataclass
from typing import Any
from unittest import mock

import boto3
import flow_wiring
from botocore.exceptions import ClientError, EndpointConnectionError
from flow_fakes import FakeLambda, api_request, event_json_lines, freeze_time, response_body, s3_client_error
from flow_wiring import EXTRACTION_FUNCTION_NAME, Backend, Entry, install_backend_fakes

from response_builder import CORS_HEADERS

# spec 範例使用的任務 ID，也是提交時的 Idempotency-Key（小寫 UUID，版本 4、變體 8）
JOB_ID = "00000000-0000-4000-8000-000000000011"
# 另一把合格的 Idempotency-Key，用來組出「兩把 key 接在一起」之類的不合格寫法
OTHER_KEY = "00000000-0000-4000-8000-000000000012"
# 含大小寫字母的合格 Idempotency-Key（大寫）：job_id 應該是它的小寫寫法
UPPER_CASE_KEY = "0AB1C2D3-E4F5-4A6B-8C7D-9E0F1A2B3C4D"
# 含大小寫字母的合格 Idempotency-Key（大小寫混合）
MIXED_CASE_KEY = "0aB1c2D3-E4f5-4A6b-8C7d-9e0F1a2B3c4D"
# spec 範例使用的文章網址（正規寫法，也是任務保存的網址）
ARTICLE_URL = "https://blog.naver.com/fixture-user/225000000011"
# 同一篇文章的手機版網址：提交時會整理成 ARTICLE_URL 才保存
MOBILE_ARTICLE_URL = "https://m.blog.naver.com/fixture-user/225000000011"
# 另一篇文章的網址，用來模擬同一把 key 用於不同文章
OTHER_ARTICLE_URL = "https://blog.naver.com/fixture-user/225000000099"
# 部落格首頁網址：主機正確，但不是單篇文章
BLOG_HOME_URL = "https://blog.naver.com/fixture-user"
# 部落格 ID 是韓文的文章網址：每個韓文字在 UTF-8 佔 3 個位元組，用來區分「字元數」與「位元組數」
KOREAN_ARTICLE_URL = "https://blog.naver.com/한글/225000000011"
# 提交時的 API 路徑
PATH = "/api/photos"
# 提交時的路由鍵：API Gateway 事件的 routeKey 就是這個值
ROUTE_KEY = "POST /api/photos"
# 任務進度路由的路由鍵
JOB_ROUTE_KEY = "GET /api/jobs/{job_id}"
# 任務的建立時間（UTC 秒），也是每個測試固定時鐘的起點
CREATED_AT = 1_900_000_000
# 任務的期限（UTC 秒）：建立時間加 480 秒；現在時間到達（含）這個值，處理中的任務就算逾期
EXPIRES_AT = 1_900_000_480
# 重送範例表固定的現在時間（UTC 秒）：期限之前
REPLAY_AT = 1_900_000_100
# 已保存的任務裡，worker 認領的時間（UTC 秒）
CLAIMED_AT = 1_900_000_002
# 擷取 worker 的認領代號（小寫 UUID）
TOKEN = "00000000-0000-4000-8000-0000000000a1"
# 本文大小上限（位元組）：16 KiB
MAX_BODY_BYTES = 16384

# 請求格式錯誤時回給使用者的說明（還沒有接上錯誤代碼）：本文、Idempotency-Key 不合格；用 error_with_code 接上代碼
REQUEST_FORMAT_MESSAGE = "這次送出的內容無法處理，請重新整理頁面後再試一次。"
# 文章網址不合格時回給使用者的說明（還沒有接上錯誤代碼）；用 error_with_code 接上代碼
INVALID_ARTICLE_URL_MESSAGE = "請貼上單篇 Naver 部落格文章的網址。"
# 提交請求錯誤代碼對應的白話說明：逐字取自 spec photo-jobs 的代碼表（不從被測程式取得，說明被改錯時測試才會失敗），
# 只列這支測試用到的代碼；回應的 400 一律帶其中一個，紀錄的 error_meaning 就是它
ERROR_MEANINGS = {
    2001: "沒有請求本文，或本文是空的",
    2002: "請求本文超過 16384 位元組",
    2003: "請求本文以 base64 送來，無法使用",
    2011: "請求本文不是合法的 JSON",
    2012: "JSON 後面還有多餘的資料",
    2013: "請求本文最外層不是 JSON 物件",
    2014: "同一個物件裡有重複的成員名稱",
    2015: "有 blog_url 以外的成員",
    2016: "blog_url 不是字串也不是 null",
    2017: "請求本文含有無法以 UTF-8 表示的文字",
    2021: "沒有帶文章網址",
    2022: "文章網址不是單篇 Naver 部落格文章",
    2031: "沒有剛好一個 Idempotency-Key 標頭",
    2032: "Idempotency-Key 不是標準寫法的 UUID",
}
# 暫時無法處理時回給使用者的說明
SERVICE_BUSY_MESSAGE = "服務暫時忙碌，請稍後再試一次。"
# 同一把 key 已綁定其他任務時回給使用者的說明
CONFLICT_OTHER_JOB_MESSAGE = "這次送出與先前的請求衝突，請重新送出一次。"
# 同一把 key 已用於另一篇文章時回給使用者的說明
CONFLICT_OTHER_ARTICLE_MESSAGE = "這次送出與先前另一篇文章的請求衝突，請重新送出一次。"
# 派送被確定拒絕、任務標成失敗時保存的說明，也是回給使用者的說明
DISPATCH_REJECTED_MESSAGE = "服務暫時無法開始處理這篇文章，請稍後再重新提交。"
# 已失敗的任務沒有任何可顯示的說明時，回給使用者的通用說明
FAILED_FALLBACK_MESSAGE = "照片擷取失敗，請稍後再重新提交。"
# 一般任務逾時被收斂成失敗時保存的說明
TIMEOUT_MESSAGE = "照片擷取逾時，請重新提交文章。"

# 提交被拒絕時印的紀錄事件名稱
SUBMIT_REJECTED_EVENT = "submit_rejected"
# 派送沒有被確認時印的紀錄事件名稱
DISPATCH_FAILURE_EVENT = "dispatch_failure"
# 環境變數名稱：照片函式的名稱
EXTRACTION_FUNCTION_NAME_ENV = "EXTRACTION_FUNCTION_NAME"
# 紀錄裡不可以出現的文字：使用者送來的網址（含部落格 ID）、照片函式的名稱、函式 ARN 的開頭與帳號 ID
FORBIDDEN_LOG_TEXT = ("naver", "fixture-user", EXTRACTION_FUNCTION_NAME, "arn:", "123456789012")


def error_with_code(message: str, error_code: int) -> str:
    """組出請求檢查失敗時回給使用者的 400 說明：原本的說明加上全形括號的「（錯誤代碼：N）」

    Args:
        message: 還沒有接上錯誤代碼的說明，例如 REQUEST_FORMAT_MESSAGE
        error_code: 這一種失敗的錯誤代碼，例如 2015
    """
    return f"{message}（錯誤代碼：{error_code}）"


def job_key(job_id: str = JOB_ID) -> str:
    """回傳任務文件在 S3 的位置

    Args:
        job_id: 任務 ID
    """
    return f"jobs/{job_id}/{job_id}_results.json"


def new_job(**changes: Any) -> dict:
    """組出提交時由 create 建立的新任務文件：一般任務、處理中、還沒有結果、也還沒有受理，期限是建立時間加 480 秒

    Args:
        **changes: 要蓋掉預設值的欄位；可以放格式不對的值，模擬被寫壞的任務文件
    """
    return {
        "job_id": JOB_ID,
        "status": "processing",
        "blog_url": ARTICLE_URL,
        "result": None,
        "created_at": CREATED_AT,
        "parser": "regular",
        "expires_at": EXPIRES_AT,
        "dispatch_confirmed_at": None,
        "worker_claimed_at": None,
        **changes,
    }


def completed_result() -> dict:
    """組出已完成任務保存的擷取結果：2 個圖片網址"""
    image_urls = [
        "https://postfiles.pstatic.net/blog/a.jpg?type=w3840",
        "https://postfiles.pstatic.net/blog/b.jpg?type=w3840",
    ]
    return {
        "total_images": 2,
        "successful_downloads": 2,
        "failure_downloads": 0,
        "image_urls": image_urls,
        "errors": [],
        "elapsed_time": 0.5,
    }


def failed_result(*errors: str) -> dict:
    """組出已失敗任務保存的結果：沒有圖片，帶指定的錯誤說明

    Args:
        *errors: 結果裡 errors 陣列的內容
    """
    return {
        "total_images": 0,
        "successful_downloads": 0,
        "failure_downloads": 0,
        "image_urls": [],
        "errors": list(errors),
        "elapsed_time": 1,
    }


def rejected_result() -> dict:
    """組出派送被確定拒絕、任務被標成失敗時保存的結果：沒有圖片、一句錯誤說明、耗時 0"""
    return {**failed_result(DISPATCH_REJECTED_MESSAGE), "elapsed_time": 0}


def dispatch_event(job_id: str = JOB_ID) -> dict:
    """組出任務服務派送給照片函式的事件：只帶 job_id，不帶文章網址"""
    return {"_async_worker": True, "_worker_type": "photos", "job_id": job_id}


def rejected_entry(status_code: int, reason: str, **fields: Any) -> dict:
    """組出預期的 submit_rejected 紀錄：請求已經通過檢查，所以有 job_id

    Args:
        status_code: 回給使用者的 HTTP 狀態碼
        reason: 紀錄的 reason
        **fields: 這個原因才有的額外欄位：job_service_operation 與 job_service_outcome
    """
    entry = {"event": SUBMIT_REJECTED_EVENT, "job_id": JOB_ID, "http_status": status_code, "reason": reason}
    return {**entry, **fields}


def submission_event(body: dict | None, *, key: str | None = JOB_ID) -> dict:
    """組出 POST /api/photos 的 API Gateway 事件

    Args:
        body: 請求內容，dict 會轉成 JSON 字串；None 代表沒有請求內容
        key: Idempotency-Key 標頭的值；None 代表不帶這個標頭（事件沒有 headers 欄位）
    """
    event = api_request(body, path=PATH, method="POST", route_key=ROUTE_KEY)
    if key is not None:
        event["headers"] = {"Idempotency-Key": key}
    return event


def valid_event(blog_url: Any = ARTICLE_URL, *, key: str | None = JOB_ID) -> dict:
    """組出合格的提交事件：本文只有 blog_url，帶 Idempotency-Key 標頭

    Args:
        blog_url: 本文的 blog_url；可以放任何 JSON 值，用來模擬型別不對或網址不合格的請求
        key: Idempotency-Key 標頭的值；None 代表不帶標頭
    """
    return submission_event({"blog_url": blog_url}, key=key)


def event_with_text(text: str, *, key: str | None = JOB_ID) -> dict:
    """組出本文是指定文字的提交事件：文字原樣放進事件的 body，用來模擬不合法的 JSON 或特定大小的本文

    Args:
        text: 事件 body 的文字
        key: Idempotency-Key 標頭的值；None 代表不帶標頭
    """
    event = submission_event({}, key=key)
    event["body"] = text
    return event


def event_with_headers(headers: Any) -> dict:
    """組出合格的提交事件，但事件的 headers 換成指定的值

    Args:
        headers: 事件的 headers；可以放不是物件的值，模擬形狀不對的事件
    """
    event = valid_event()
    event["headers"] = headers
    return event


def body_text_of_size(blog_url: str, size: int) -> str:
    """組出剛好有指定位元組數（UTF-8）的合格本文：{"blog_url": ...} 之後補上 JSON 允許的結尾空白

    Args:
        blog_url: 本文的 blog_url
        size: 要的位元組數，不能小於 JSON 本身的位元組數
    """
    text = json.dumps({"blog_url": blog_url}, ensure_ascii=False)
    padding = size - len(text.encode("utf-8"))
    assert padding >= 0, "本文本身就超過指定的大小"
    return text + " " * padding


def job_status_event(job_id: str) -> dict:
    """組出查詢任務進度的事件：GET /api/jobs/{job_id}"""
    return api_request(
        None,
        path=f"/api/jobs/{job_id}",
        method="GET",
        route_key=JOB_ROUTE_KEY,
        path_parameters={"job_id": job_id},
    )


class SubmissionTestCase(unittest.TestCase):
    """各組提交測試共用的準備與檢查：固定時鐘、換上全新的替身、呼叫任務服務的入口，以及紀錄與回應的斷言"""

    def setUp(self):
        """固定時間在任務建立的時間，並換上全部替身；需要調整現在時間時，用 self.clock"""
        self.clock = freeze_time(self, CREATED_AT)
        self.backend: Backend = install_backend_fakes(self)

    def reset(self, now: int = CREATED_AT):
        """換上全新的替身並固定現在時間：子測試之間不共用存放資料與紀錄

        Args:
            now: 要固定的現在時間（UTC 秒）
        """
        self.backend = install_backend_fakes(self)
        self.clock.set(now)

    def submit(self, event: Any) -> tuple[dict, str]:
        """把事件交給任務服務的入口，回傳回應與這次呼叫印到標準輸出的文字

        Args:
            event: 要交給任務服務入口的事件
        """
        output = io.StringIO()
        with contextlib.redirect_stdout(output):
            response = self.backend.handle_event_at(Entry.JOB_SERVICE, event)
        return response, output.getvalue()

    def call_internal(self, event: dict) -> dict:
        """以內部請求呼叫任務服務，回傳經過 JSON 來回的結果，也就是呼叫端實際收到的內容

        Args:
            event: 內部請求，例如 {"op": "claim", ...}
        """
        return json.loads(json.dumps(self.backend.handle_event_at(Entry.JOB_SERVICE, event)))

    def printed_entries(self, output: str, event_name: str) -> list[dict]:
        """列出標準輸出裡 event 欄位等於指定值的紀錄（每行一筆 JSON）

        Args:
            output: 這次呼叫印到標準輸出的文字
            event_name: 紀錄的事件名稱
        """
        return [json.loads(line) for line in event_json_lines(output, event_name)]

    def printed_log_entries(self, output: str) -> list[dict]:
        """依印出的順序列出標準輸出裡 dispatch_failure 與 submit_rejected 兩種紀錄

        Args:
            output: 這次呼叫印到標準輸出的文字
        """
        entries = []
        for line in output.splitlines():
            try:
                entry = json.loads(line)
            except ValueError:
                continue
            if isinstance(entry, dict) and entry.get("event") in (SUBMIT_REJECTED_EVENT, DISPATCH_FAILURE_EVENT):
                entries.append(entry)
        return entries

    def assert_log_lines(self, output: str, *, submit_rejected: list[dict], dispatch_failure: list[dict]):
        """檢查 submit_rejected 與 dispatch_failure 的紀錄剛好是預期的那幾筆（欄位也完全相同），而且沒有洩漏不該出現的文字

        Args:
            output: 這次呼叫印到標準輸出的文字
            submit_rejected: 預期的 submit_rejected 紀錄，依印出的順序
            dispatch_failure: 預期的 dispatch_failure 紀錄，依印出的順序
        """
        self.assertEqual(self.printed_entries(output, SUBMIT_REJECTED_EVENT), submit_rejected)
        self.assertEqual(self.printed_entries(output, DISPATCH_FAILURE_EVENT), dispatch_failure)
        for event_name in (SUBMIT_REJECTED_EVENT, DISPATCH_FAILURE_EVENT):
            for line in event_json_lines(output, event_name):
                for forbidden in FORBIDDEN_LOG_TEXT:
                    self.assertNotIn(forbidden, line, "紀錄不可以含網址、函式名稱、ARN 或帳號 ID")

    def assert_nothing_happened(self):
        """檢查沒有讀寫任何 S3 物件，也沒有呼叫任何 Lambda 函式（同步與非同步都沒有）"""
        self.assertEqual(self.backend.s3.calls, [], "不該讀或寫任何 S3 物件")
        self.assertEqual(self.backend.lambda_client.invocations, [], "不該派送任何事件")
        self.assertEqual(self.backend.lambda_client.sync_invocations, [], "不該同步呼叫任何函式")

    def assert_response(self, response: dict, status_code: int, body: dict):
        """檢查回應：狀態碼、內容，標頭只有 build_response 的標頭（沒有 Cache-Control）

        Args:
            response: 任務服務入口回傳的 HTTP 回應
            status_code: 預期的 HTTP 狀態碼
            body: 預期的完整回應內容（解析後的 JSON）
        """
        self.assertEqual(response["statusCode"], status_code)
        self.assertEqual(response_body(response), body)
        self.assertEqual(response["headers"], dict(CORS_HEADERS))
        self.assertNotIn("Cache-Control", response["headers"])

    def assert_invalid_request(self, response: dict, output: str, message: str, error_code: int):
        """檢查沒有通過檢查的請求：回 400 與指定的說明加上錯誤代碼、什麼都沒讀寫也沒呼叫，
        只印一行不含 job_id 的 invalid_request，帶整數的 error_code 與它的 error_meaning

        Args:
            response: 任務服務入口回傳的 HTTP 回應
            output: 這次呼叫印到標準輸出的文字
            message: 預期回給使用者的說明（還沒有接上錯誤代碼）
            error_code: 預期的錯誤代碼；回應的說明結尾是「（錯誤代碼：N）」，紀錄的 error_code 是同一個整數
        """
        self.assert_response(response, 400, {"error": error_with_code(message, error_code)})
        self.assert_nothing_happened()
        rejected = {
            "event": SUBMIT_REJECTED_EVENT,
            "http_status": 400,
            "reason": "invalid_request",
            "error_code": error_code,
            "error_meaning": ERROR_MEANINGS[error_code],
        }
        self.assert_log_lines(output, submit_rejected=[rejected], dispatch_failure=[])

    def lose_conditional_writes(self, job: dict, *, changes: dict | None = None, times: int | None = None) -> list[str]:
        """讓對任務文件的條件寫入（帶 IfMatch）被其他寫入者搶先，回傳每次條件寫入帶的 ETag（依嘗試順序）

        每次條件寫入之前先把文件改寫一次（只多了 updated_at，ETag 換了），寫入就因為 ETag 不符而失敗；
        建立任務用的「只在不存在時寫入」（IfNoneMatch）不受影響。

        Args:
            job: 事先保存的任務文件，被搶先之後的文件以它為基礎
            changes: 被搶先之後，其他寫入者另外蓋到文件上的欄位（例如 worker_claimed_at）；None 代表不另外改
            times: 前幾次條件寫入會被搶先，之後的寫入照常成功；None 代表每次都被搶先
        """
        key = job_key()
        attempted_etags: list[str] = []

        def race_on_conditional_write(s3, operation, target_key, params, _call_number):
            """每次對任務文件的條件寫入之前，先改寫任務文件（次數用完後不再改寫）"""
            if target_key != key or operation != "put_object" or params.get("IfMatch") is None:
                return
            attempted_etags.append(params["IfMatch"])
            if times is not None and len(attempted_etags) > times:
                return
            s3.seed_json(key, {**job, "updated_at": CREATED_AT + len(attempted_etags), **(changes or {})})

        self.backend.s3.before_operation = race_on_conditional_write
        return attempted_etags


class AcceptSubmissionTests(SubmissionTestCase):
    """受理新的提交：建立任務、派送擷取 worker，回 202"""

    # spectra-scenario: backend-job-service / Accept a new regular submission
    def test_accept_a_new_regular_submission(self):
        """spec 範例：手機版網址、合格的 key、派送回 HTTP 202 時，回 202 與 job_id、processing；
        保存的任務是一般任務（parser 是 regular）、網址是正規寫法、dispatch_confirmed_at 是 null；
        照片函式剛好被以 Event 呼叫一次，事件只帶 job_id；先寫入任務、才派送；沒有任何紀錄
        """
        response, output = self.submit(valid_event(MOBILE_ARTICLE_URL))

        self.assert_response(response, 202, {"job_id": JOB_ID, "status": "processing"})
        self.assertEqual(self.backend.s3.read_json(job_key()), new_job())
        self.assertEqual(self.backend.s3.written_keys(), [job_key()], "只該寫一次任務，不該有 confirm_dispatch")
        [invocation] = self.backend.lambda_client.invocations
        self.assertEqual(invocation.function_name, EXTRACTION_FUNCTION_NAME)
        self.assertEqual(invocation.invocation_type, "Event")
        self.assertEqual(invocation.payload, dispatch_event())
        self.assertNotIn("naver", invocation.raw_payload, "事件不帶文章網址")
        self.assertEqual(self.backend.lambda_client.sync_invocations, [])
        put_event = self.backend.events.find("s3", "put_object", job_key())[0]
        invoke_event = self.backend.events.find("lambda", "invoke")[0]
        self.assertLess(put_event.sequence, invoke_event.sequence, "要先保存任務，才派送 worker")
        self.assert_log_lines(output, submit_rejected=[], dispatch_failure=[])

    def test_dispatch_once_with_the_sdk_retries_turned_off(self):
        """派送只呼叫一次：Lambda client 的設定是總嘗試次數 1，加上 2 秒連線逾時與 3 秒讀取逾時"""
        real_client = boto3.client
        created_clients: list[tuple[str, dict]] = []

        def record_client(service_name, *args, **kwargs):
            """記下每次建立的 client 與設定，再交給接上替身的工廠"""
            created_clients.append((service_name, kwargs))
            return real_client(service_name, *args, **kwargs)

        with mock.patch.object(boto3, "client", new=record_client):
            response, _ = self.submit(valid_event())

        self.assertEqual(response["statusCode"], 202)
        lambda_clients = [kwargs for service_name, kwargs in created_clients if service_name == "lambda"]
        self.assertEqual(len(lambda_clients), 1)
        config = lambda_clients[0]["config"]
        self.assertEqual(config.retries, {"total_max_attempts": 1, "mode": "standard"})
        self.assertEqual(config.connect_timeout, 2)
        self.assertEqual(config.read_timeout, 3)
        self.assertEqual(len(self.backend.lambda_client.invocations), 1)

    def test_normalize_the_article_url_before_storing_it(self):
        """各種合格的網址寫法（手機版、前後空白、追蹤參數、PostView、大寫的 scheme 與主機）都保存成正規網址"""
        spellings = (
            ("mobile", MOBILE_ARTICLE_URL),
            ("surrounding_white_space", "  " + ARTICLE_URL + "\n"),
            ("tracking_query_and_fragment", ARTICLE_URL + "?fromRss=true#comment"),
            ("post_view", "https://blog.naver.com/PostView.naver?blogId=fixture-user&logNo=225000000011"),
            ("upper_case_scheme_and_host", "HTTPS://BLOG.NAVER.COM/fixture-user/225000000011"),
            ("trailing_slash", ARTICLE_URL + "/"),
        )
        for case_name, blog_url in spellings:
            with self.subTest(case_name=case_name):
                self.reset()

                response, _ = self.submit(valid_event(blog_url))

                self.assert_response(response, 202, {"job_id": JOB_ID, "status": "processing"})
                self.assertEqual(self.backend.s3.read_json(job_key())["blog_url"], ARTICLE_URL)

    def test_use_the_lower_case_key_as_the_job_id(self):
        """Idempotency-Key 的大寫與大小寫混合寫法也接受：job_id 是它的小寫寫法，任務與派送的事件都用小寫"""
        for case_name, key in (("upper_case", UPPER_CASE_KEY), ("mixed_case", MIXED_CASE_KEY)):
            with self.subTest(case_name=case_name):
                self.reset()
                job_id = key.lower()

                response, _ = self.submit(valid_event(key=key))

                self.assert_response(response, 202, {"job_id": job_id, "status": "processing"})
                self.assertEqual(self.backend.s3.keys("jobs/"), [job_key(job_id)])
                self.assertEqual(self.backend.s3.read_json(job_key(job_id))["job_id"], job_id)
                invocations = self.backend.lambda_client.invocations
                self.assertEqual([item.payload for item in invocations], [dispatch_event(job_id)])

    def test_hand_the_dispatched_event_to_the_photo_function_entry(self):
        """派送出去的事件（以名稱呼叫照片函式）由 run_dispatched_workers 交給照片函式的入口，帶照片函式自己的 context"""
        self.submit(valid_event())

        with mock.patch.object(flow_wiring.app, "lambda_handler") as photo_entry:
            executed = self.backend.run_dispatched_workers()

        self.assertEqual([invocation.payload for invocation in executed], [dispatch_event()])
        self.assertEqual([call.args[0] for call in photo_entry.call_args_list], [dispatch_event()])
        self.assertEqual(photo_entry.call_args_list[0].args[1].function_name, EXTRACTION_FUNCTION_NAME)

    def test_a_worker_can_finish_the_job_from_the_dispatched_event_alone(self):
        """用內部請求代替擷取 worker（真正的 worker 在 change 03 才改成這樣）：只靠派送事件裡的 job_id 就能認領、保存 log、
        寫回結果，任務進度路由回已完成；之後同一把 key 重送回 202，不再派送

        照片函式目前的擷取 worker 還讀事件的 blog_url、用舊的 jobs.service 函式，處理不了這種事件，
        所以這裡不執行它；這個測試確認的是：任務服務建立的一般任務，可以被 parser 是 regular 的認領接手。
        """
        response, _ = self.submit(valid_event(MOBILE_ARTICLE_URL))
        self.assertEqual(response["statusCode"], 202)
        [invocation] = self.backend.lambda_client.invocations
        dispatched_job_id = invocation.payload["job_id"]
        self.assertEqual(set(invocation.payload), {"_async_worker", "_worker_type", "job_id"})
        self.clock.set(CREATED_AT + 10)

        claim = {
            "op": "claim",
            "job_id": dispatched_job_id,
            "claim_token": TOKEN,
            "request_id": "r-1",
            "parser": "regular",
        }
        claimed = self.call_internal(claim)
        log_entries = [{"timestamp": CREATED_AT + 10.5, "message": "開始擷取"}]
        save_log = {"op": "save_extraction_log", "job_id": dispatched_job_id, "claim_token": TOKEN, "logs": log_entries}
        saved = self.call_internal(save_log)
        complete = {"op": "complete", "job_id": dispatched_job_id, "claim_token": TOKEN, "result": completed_result()}
        completed = self.call_internal(complete)

        self.assertIs(claimed["ok"], True)
        self.assertEqual(claimed["job"]["blog_url"], ARTICLE_URL, "worker 從任務取得網址，事件不帶網址")
        self.assertEqual(saved, {"ok": True})
        self.assertIs(completed["ok"], True)
        status_response, _ = self.submit(job_status_event(JOB_ID))
        self.assertEqual(status_response["statusCode"], 200)
        self.assertEqual(
            response_body(status_response),
            {"job_id": JOB_ID, "status": "completed", "result": completed_result()},
        )
        repeated, _ = self.submit(valid_event(MOBILE_ARTICLE_URL))
        self.assert_response(repeated, 202, {"job_id": JOB_ID, "status": "processing"})
        self.assertEqual(len(self.backend.lambda_client.invocations), 1, "已完成的任務重送時不再派送")


# 範例表「Rejected submission requests」的長本文：16400 個 a 的未知欄位，讓 UTF-8 位元組數超過 16384
OVERSIZED_BODY_TEXT = json.dumps({"blog_url": ARTICLE_URL, "note": "a" * 16400})


@dataclass(frozen=True)
class RejectedCase:
    """範例表「Rejected submission requests」的一列：不合格的事件，以及預期回給使用者的說明與錯誤代碼"""

    # 子測試名稱
    name: str
    # 要交給任務服務入口的事件
    event: dict
    # 預期回給使用者的 400 說明（還沒有接上錯誤代碼）
    message: str
    # 預期的錯誤代碼：回應的說明結尾是「（錯誤代碼：N）」，紀錄的 error_code 是同一個整數
    error_code: int


def repeated_blog_url_text(second_blog_url: str) -> str:
    """組出 blog_url 成員寫了兩次的本文原始文字：json.dumps 與一般的 dict 都會把重複的鍵合併，所以直接寫出文字

    Args:
        second_blog_url: 第二個 blog_url 成員的值；第一個一律是 ARTICLE_URL
    """
    return '{"blog_url": "' + ARTICLE_URL + '", "blog_url": "' + second_blog_url + '"}'


def rejected_cases() -> list[RejectedCase]:
    """組出範例表「Rejected submission requests」的 15 列，每一列帶那一種失敗的錯誤代碼"""
    base64_event = valid_event()
    base64_event["isBase64Encoded"] = True
    base64_event["body"] = base64.b64encode(json.dumps({"blog_url": ARTICLE_URL}).encode("utf-8")).decode("ascii")
    return [
        RejectedCase(
            name="older_page_with_action_download",
            event=submission_event({"action": "download", "blog_url": ARTICLE_URL}, key=None),
            message=REQUEST_FORMAT_MESSAGE,
            error_code=2015,
        ),
        RejectedCase(
            name="older_page_with_action_status",
            event=submission_event({"action": "status", "job_id": JOB_ID}, key=None),
            message=REQUEST_FORMAT_MESSAGE,
            error_code=2015,
        ),
        RejectedCase(name="no_body", event=submission_event(None), message=REQUEST_FORMAT_MESSAGE, error_code=2001),
        RejectedCase(
            name="blog_url_is_a_number",
            event=valid_event(123),
            message=REQUEST_FORMAT_MESSAGE,
            error_code=2016,
        ),
        RejectedCase(
            name="blog_url_repeated_with_a_different_value",
            event=event_with_text(repeated_blog_url_text(OTHER_ARTICLE_URL)),
            message=REQUEST_FORMAT_MESSAGE,
            error_code=2014,
        ),
        RejectedCase(
            name="blog_url_repeated_with_the_same_value",
            event=event_with_text(repeated_blog_url_text(ARTICLE_URL)),
            message=REQUEST_FORMAT_MESSAGE,
            error_code=2014,
        ),
        RejectedCase(name="base64_body", event=base64_event, message=REQUEST_FORMAT_MESSAGE, error_code=2003),
        RejectedCase(
            name="body_over_16384_bytes",
            event=event_with_text(OVERSIZED_BODY_TEXT),
            message=REQUEST_FORMAT_MESSAGE,
            error_code=2002,
        ),
        RejectedCase(
            name="empty_object",
            event=submission_event({}),
            message=INVALID_ARTICLE_URL_MESSAGE,
            error_code=2021,
        ),
        RejectedCase(
            name="blog_url_is_null",
            event=valid_event(None),
            message=INVALID_ARTICLE_URL_MESSAGE,
            error_code=2021,
        ),
        RejectedCase(
            name="blog_home_without_key",
            event=valid_event(BLOG_HOME_URL, key=None),
            message=INVALID_ARTICLE_URL_MESSAGE,
            error_code=2022,
        ),
        RejectedCase(name="no_key", event=valid_event(key=None), message=REQUEST_FORMAT_MESSAGE, error_code=2031),
        RejectedCase(
            name="key_is_not_a_uuid",
            event=valid_event(key="not-a-uuid"),
            message=REQUEST_FORMAT_MESSAGE,
            error_code=2032,
        ),
        RejectedCase(
            name="key_has_version_0",
            event=valid_event(key="00000000-0000-0000-8000-000000000011"),
            message=REQUEST_FORMAT_MESSAGE,
            error_code=2032,
        ),
        RejectedCase(
            name="two_keys_that_differ_in_letter_case",
            event=event_with_headers({"Idempotency-Key": JOB_ID, "idempotency-key": JOB_ID}),
            message=REQUEST_FORMAT_MESSAGE,
            error_code=2031,
        ),
    ]


# 合格的 Idempotency-Key 寫法：每一列是子測試名稱、標頭的值、預期的 job_id
ACCEPTED_KEY_CASES = (
    ("surrounding_spaces_and_tab", " \t" + JOB_ID + "\t ", JOB_ID),
    ("surrounding_line_breaks", "\n" + JOB_ID + "\r\n", JOB_ID),
    ("surrounding_unicode_white_space", chr(0xA0) + JOB_ID + chr(0x3000), JOB_ID),
    ("version_1", "00000000-0000-1000-8000-000000000011", "00000000-0000-1000-8000-000000000011"),
    (
        "version_8_with_upper_case_variant_b",
        "00000000-0000-8000-B000-000000000011",
        "00000000-0000-8000-b000-000000000011",
    ),
    ("variant_9", "00000000-0000-4000-9000-000000000011", "00000000-0000-4000-9000-000000000011"),
    ("variant_a", "00000000-0000-4000-a000-000000000011", "00000000-0000-4000-a000-000000000011"),
)

# 不合格的 Idempotency-Key 寫法：每一列是子測試名稱與標頭的值
REJECTED_KEY_CASES = (
    ("empty", ""),
    ("only_white_space", " \t "),
    ("not_a_uuid", "not-a-uuid"),
    ("two_keys_joined_by_a_comma", JOB_ID + "," + OTHER_KEY),
    ("one_character_short", JOB_ID[:-1]),
    ("one_character_long", JOB_ID + "0"),
    ("wrapped_in_braces", "{" + JOB_ID + "}"),
    ("urn_prefix", "urn:uuid:" + JOB_ID),
    ("without_hyphens", JOB_ID.replace("-", "")),
    ("version_0", "00000000-0000-0000-8000-000000000011"),
    ("version_9", "00000000-0000-9000-8000-000000000011"),
    ("variant_7", "00000000-0000-4000-7000-000000000011"),
    ("variant_c", "00000000-0000-4000-c000-000000000011"),
    ("not_hexadecimal", "00000000-0000-4000-8000-00000000001g"),
    ("space_inside", "00000000-0000-4000-8000 -000000000011"),
    ("text_after_a_line_break", JOB_ID + "\nextra"),
    ("full_width_digit", chr(0xFF10) + JOB_ID[1:]),
)


class RejectedRequestTests(SubmissionTestCase):
    """沒有通過檢查的請求：回 400，不讀寫 S3、不呼叫任何 Lambda，印一行 invalid_request"""

    # spectra-scenario: backend-job-service / Reject a request that fails the checks
    # spectra-scenario: backend-job-service / Reject a request that fails the checks / Rejected submission requests
    def test_reject_a_request_that_fails_the_checks(self):
        """範例表的 15 列：回 400 與列出的說明加上那一列的錯誤代碼，沒有讀寫任何 S3 物件、沒有呼叫任何 Lambda，
        印一行 invalid_request，帶 error_code 與 error_meaning
        """
        cases = rejected_cases()
        self.assertEqual(len(cases), 15)
        for case in cases:
            with self.subTest(case_name=case.name):
                self.reset()

                response, output = self.submit(case.event)

                self.assert_invalid_request(response, output, case.message, case.error_code)

    def test_reject_a_blog_url_that_is_not_a_string_or_null(self):
        """blog_url 是數字、布林、陣列或物件：回請求格式錯誤（2016），不是請貼上網址的說明"""
        values = (
            ("integer", 123),
            ("zero", 0),
            ("float", 1.5),
            ("true", True),
            ("false", False),
            ("list_with_the_url", [ARTICLE_URL]),
            ("empty_list", []),
            ("object", {"url": ARTICLE_URL}),
        )
        for case_name, value in values:
            with self.subTest(case_name=case_name):
                self.reset()

                response, output = self.submit(valid_event(value))

                self.assert_invalid_request(response, output, REQUEST_FORMAT_MESSAGE, 2016)

    def test_reject_a_blog_url_that_is_not_a_single_article(self):
        """blog_url 是字串但不是單篇文章網址（空字串、只有空白、不是 HTTPS、別的網站、首頁）：回請貼上網址的說明（2022）"""
        values = (
            ("empty_string", ""),
            ("only_white_space", "   "),
            ("http_scheme", "http://blog.naver.com/fixture-user/225000000011"),
            ("other_site", "https://example.com/fixture-user/225000000011"),
            ("blog_home", BLOG_HOME_URL),
            ("not_a_url", "not a url"),
        )
        for case_name, value in values:
            with self.subTest(case_name=case_name):
                self.reset()

                response, output = self.submit(valid_event(value))

                self.assert_invalid_request(response, output, INVALID_ARTICLE_URL_MESSAGE, 2022)

    def test_check_the_article_url_before_the_key(self):
        """網址與 key 都不合格時，回請貼上網址的說明（2022，檢查順序：本文、網址、Idempotency-Key）"""
        response, output = self.submit(valid_event(BLOG_HOME_URL, key="not-a-uuid"))

        self.assert_invalid_request(response, output, INVALID_ARTICLE_URL_MESSAGE, 2022)

    def test_check_the_body_before_the_article_url(self):
        """本文有未知欄位、網址也不合格時，回請求格式錯誤的說明（2015，本文先檢查）"""
        response, output = self.submit(submission_event({"blog_url": BLOG_HOME_URL, "note": "多餘"}))

        self.assert_invalid_request(response, output, REQUEST_FORMAT_MESSAGE, 2015)

    def test_reject_fields_other_than_blog_url(self):
        """本文只能有 blog_url：多出的欄位、欄位名稱只差大小寫或空白的寫法，一律回請求格式錯誤（2015）"""
        bodies = (
            ("extra_field", {"blog_url": ARTICLE_URL, "extra": 1}),
            ("action_field", {"blog_url": ARTICLE_URL, "action": "download"}),
            ("upper_case_name_only", {"BLOG_URL": ARTICLE_URL}),
            ("mixed_case_name_only", {"Blog_Url": ARTICLE_URL}),
            ("name_with_a_space", {"blog_url ": ARTICLE_URL}),
            ("both_spellings", {"blog_url": ARTICLE_URL, "BLOG_URL": ARTICLE_URL}),
        )
        for case_name, body in bodies:
            with self.subTest(case_name=case_name):
                self.reset()

                response, output = self.submit(submission_event(body))

                self.assert_invalid_request(response, output, REQUEST_FORMAT_MESSAGE, 2015)

    def test_reject_a_body_that_is_not_a_strict_json_object(self):
        """本文不是嚴格的 JSON 物件：不合法的 JSON、NaN（2011）、陣列、字串、數字、null（2013）、多餘的文字（2012）、
        落單的代理字元（寫成 JSON 跳脫文字，或本文文字本身就含有，都是 2017），都回請求格式錯誤，各帶自己的代碼
        """
        # json.dumps 預設把落單的代理字元寫成六個字元的跳脫文字
        lone_surrogate_escape = json.dumps({"blog_url": chr(0xD800)})
        # 本文文字本身就含一個落單的代理字元（不是跳脫文字）
        lone_surrogate_character = '{"blog_url": "' + chr(0xD800) + '"}'
        bodies = (
            ("not_json", "{not json", 2011),
            ("empty_array", "[]", 2013),
            ("array_with_an_object", json.dumps([{"blog_url": ARTICLE_URL}]), 2013),
            ("string", json.dumps("text"), 2013),
            ("number", "123", 2013),
            ("null", "null", 2013),
            ("nan", '{"blog_url": NaN}', 2011),
            ("text_after_the_object", json.dumps({"blog_url": ARTICLE_URL}) + " trailing", 2012),
            ("lone_surrogate_escape", lone_surrogate_escape, 2017),
            ("lone_surrogate_character", lone_surrogate_character, 2017),
        )
        for case_name, text, error_code in bodies:
            with self.subTest(case_name=case_name):
                self.reset()

                response, output = self.submit(event_with_text(text))

                self.assert_invalid_request(response, output, REQUEST_FORMAT_MESSAGE, error_code)

    def test_reject_a_body_that_is_not_text_or_is_empty(self):
        """事件的 body 是空字串，或不是字串（物件、數字）：回請求格式錯誤（2001，視同沒有本文），物件形式的本文也不接受"""
        bodies = (
            ("empty_string", ""),
            ("object", {"blog_url": ARTICLE_URL}),
            ("number", 123),
            ("list", [ARTICLE_URL]),
            ("true", True),
        )
        for case_name, body in bodies:
            with self.subTest(case_name=case_name):
                self.reset()
                event = valid_event()
                event["body"] = body

                response, output = self.submit(event)

                self.assert_invalid_request(response, output, REQUEST_FORMAT_MESSAGE, 2001)

    def test_reject_a_body_marked_as_base64_even_when_it_is_plain_json(self):
        """isBase64Encoded 為真（布林或其他真值）的本文一律不接受（2003），即使內容是合格的 JSON 文字"""
        for case_name, marker in (("true", True), ("string", "true"), ("one", 1)):
            with self.subTest(case_name=case_name):
                self.reset()
                event = valid_event()
                event["isBase64Encoded"] = marker

                response, output = self.submit(event)

                self.assert_invalid_request(response, output, REQUEST_FORMAT_MESSAGE, 2003)

    def test_accept_a_body_that_is_not_marked_as_base64(self):
        """isBase64Encoded 是 false、null，或事件沒有這個欄位：照常受理"""
        for case_name in ("false", "null", "absent"):
            with self.subTest(case_name=case_name):
                self.reset()
                event = valid_event()
                if case_name == "absent":
                    del event["isBase64Encoded"]
                else:
                    event["isBase64Encoded"] = False if case_name == "false" else None

                response, _ = self.submit(event)

                self.assert_response(response, 202, {"job_id": JOB_ID, "status": "processing"})

    def test_accept_a_body_of_exactly_16384_bytes_and_reject_one_byte_more(self):
        """本文剛好 16384 位元組受理，多一個位元組就回請求格式錯誤（2002）；位元組數以 UTF-8 計算，不是字元數"""
        for case_name, blog_url in (("ascii", ARTICLE_URL), ("korean_blog_id", KOREAN_ARTICLE_URL)):
            with self.subTest(case_name=case_name, size=MAX_BODY_BYTES):
                self.reset()
                text = body_text_of_size(blog_url, MAX_BODY_BYTES)
                self.assertEqual(len(text.encode("utf-8")), MAX_BODY_BYTES)

                response, _ = self.submit(event_with_text(text))

                self.assert_response(response, 202, {"job_id": JOB_ID, "status": "processing"})

            with self.subTest(case_name=case_name, size=MAX_BODY_BYTES + 1):
                self.reset()
                text = body_text_of_size(blog_url, MAX_BODY_BYTES + 1)
                self.assertEqual(len(text.encode("utf-8")), MAX_BODY_BYTES + 1)

                response, output = self.submit(event_with_text(text))

                self.assert_invalid_request(response, output, REQUEST_FORMAT_MESSAGE, 2002)

    def test_count_bytes_not_characters_for_the_body_size(self):
        """本文的字元數沒超過 16384、位元組數超過時也要拒絕（2002）：韓文部落格 ID 讓 UTF-8 的位元組數比字元數多"""
        text = body_text_of_size(KOREAN_ARTICLE_URL, MAX_BODY_BYTES + 1)
        self.assertLessEqual(len(text), MAX_BODY_BYTES, "字元數沒有超過上限，只有位元組數超過")

        response, output = self.submit(event_with_text(text))

        self.assert_invalid_request(response, output, REQUEST_FORMAT_MESSAGE, 2002)

    def test_reject_the_key_forms_that_are_not_valid_uuids(self):
        """不合格的 Idempotency-Key：空字串、只有空白、不是 UUID、兩把 key 接在一起、長短不對、版本或變體數字不對、
        不是十六進位（含全形數字）、中間有空白或換行：標頭剛好一個但值不合格，一律回請求格式錯誤（2032）
        """
        for case_name, key in REJECTED_KEY_CASES:
            with self.subTest(case_name=case_name):
                self.reset()

                response, output = self.submit(valid_event(key=key))

                self.assert_invalid_request(response, output, REQUEST_FORMAT_MESSAGE, 2032)

    def test_accept_the_key_forms_that_are_valid_uuids(self):
        """合格的 Idempotency-Key：前後有空白或換行、版本 1 到 8、變體 8、9、a、b（大小寫都可以），job_id 是小寫寫法"""
        for case_name, key, job_id in ACCEPTED_KEY_CASES:
            with self.subTest(case_name=case_name):
                self.reset()

                response, _ = self.submit(valid_event(key=key))

                self.assert_response(response, 202, {"job_id": job_id, "status": "processing"})
                self.assertEqual(self.backend.s3.keys("jobs/"), [job_key(job_id)])

    def test_accept_the_key_header_name_in_any_letter_case(self):
        """標頭名稱不分大小寫：idempotency-key、IDEMPOTENCY-KEY、Idempotency-key 都接受（API Gateway 會把名稱轉成小寫）"""
        for name in ("idempotency-key", "IDEMPOTENCY-KEY", "Idempotency-key"):
            with self.subTest(header_name=name):
                self.reset()

                response, _ = self.submit(event_with_headers({name: JOB_ID}))

                self.assert_response(response, 202, {"job_id": JOB_ID, "status": "processing"})

    def test_reject_headers_that_do_not_hold_exactly_one_key(self):
        """標頭必須剛好有一個 Idempotency-Key：名稱只差大小寫的兩個（即使值相同）、名稱相近的標頭、沒有標頭、headers 型別不對，
        標頭的數量不是一個，回 2031；剛好一個、但值不是字串，回 2032
        """
        kelvin_name = "Idempotency-" + chr(0x212A) + "ey"
        headers_cases = (
            ("two_names_that_differ_in_case", {"Idempotency-Key": JOB_ID, "IDEMPOTENCY-KEY": OTHER_KEY}, 2031),
            ("name_with_a_suffix", {"Idempotency-Key-2": JOB_ID}, 2031),
            ("name_with_a_prefix", {"X-Idempotency-Key": JOB_ID}, 2031),
            ("underscore_instead_of_hyphen", {"idempotency_key": JOB_ID}, 2031),
            ("kelvin_sign_in_the_name", {kelvin_name: JOB_ID}, 2031),
            ("other_headers_only", {"Content-Type": "application/json"}, 2031),
            ("empty_headers", {}, 2031),
            ("headers_is_null", None, 2031),
            ("headers_is_a_list", [("Idempotency-Key", JOB_ID)], 2031),
            ("headers_is_a_string", "Idempotency-Key", 2031),
            ("value_is_a_list", {"Idempotency-Key": [JOB_ID]}, 2032),
            ("value_is_null", {"Idempotency-Key": None}, 2032),
            ("value_is_a_number", {"Idempotency-Key": 123}, 2032),
        )
        for case_name, headers, error_code in headers_cases:
            with self.subTest(case_name=case_name):
                self.reset()

                response, output = self.submit(event_with_headers(headers))

                self.assert_invalid_request(response, output, REQUEST_FORMAT_MESSAGE, error_code)


@dataclass(frozen=True)
class RepeatedCase:
    """範例表「Repeated submissions」的一列：事先保存的任務、這次提交的網址，以及預期的回應、派送次數與紀錄的原因"""

    # 子測試名稱
    name: str
    # 事先保存的任務文件
    stored_job: dict
    # 這次提交的 blog_url
    submitted_url: str
    # 預期的 HTTP 狀態碼
    status_code: int
    # 預期的完整回應內容
    body: dict
    # 預期照片函式被呼叫幾次
    dispatches: int
    # 預期印的 submit_rejected 的 reason；沒有紀錄時是 None
    reason: str | None = None


# 重送時回 202 的回應內容
ACCEPTED_BODY = {"job_id": JOB_ID, "status": "processing"}

# 範例表「Repeated submissions」的七列；任務建立時間 1900000000、期限 1900000480，這次提交在 1900000100
REPEATED_CASES = (
    RepeatedCase(
        name="regular_processing_not_claimed",
        stored_job=new_job(),
        submitted_url=ARTICLE_URL,
        status_code=202,
        body=ACCEPTED_BODY,
        dispatches=1,
    ),
    RepeatedCase(
        name="regular_processing_claimed_by_a_worker",
        stored_job=new_job(
            worker_claimed_at=CLAIMED_AT,
            updated_at=CLAIMED_AT,
            worker_claim_token=TOKEN,
            worker_request_id="r-1",
        ),
        submitted_url=ARTICLE_URL,
        status_code=202,
        body=ACCEPTED_BODY,
        dispatches=0,
    ),
    RepeatedCase(
        name="regular_completed",
        stored_job=new_job(status="completed", result=completed_result(), worker_claimed_at=CLAIMED_AT),
        submitted_url=ARTICLE_URL,
        status_code=202,
        body=ACCEPTED_BODY,
        dispatches=0,
    ),
    RepeatedCase(
        name="regular_failed_with_errors",
        stored_job=new_job(status="failed", result=failed_result("找不到文章中的照片")),
        submitted_url=ARTICLE_URL,
        status_code=500,
        body={"error": "找不到文章中的照片"},
        dispatches=0,
    ),
    RepeatedCase(
        name="regular_failed_with_the_old_error_field",
        stored_job=new_job(status="failed", result={"error": "瀏覽器啟動失敗"}),
        submitted_url=ARTICLE_URL,
        status_code=500,
        body={"error": "瀏覽器啟動失敗"},
        dispatches=0,
    ),
    RepeatedCase(
        name="regular_processing_for_another_article",
        stored_job=new_job(),
        submitted_url=OTHER_ARTICLE_URL,
        status_code=409,
        body={"error": CONFLICT_OTHER_ARTICLE_MESSAGE},
        dispatches=0,
        reason="key_used_for_other_article",
    ),
    RepeatedCase(
        name="ai_processing",
        stored_job=new_job(parser="ai"),
        submitted_url=ARTICLE_URL,
        status_code=409,
        body={"error": CONFLICT_OTHER_JOB_MESSAGE},
        dispatches=0,
        reason="key_bound_to_other_job",
    ),
)

# 已失敗任務的 result 與預期回給使用者的說明：每一列是子測試名稱、保存的 result、預期的說明
FAILURE_MESSAGE_CASES = (
    ("first_error_wins", {"errors": ["第一則", "第二則"]}, "第一則"),
    ("skip_blank_errors", {"errors": ["", "   ", "第三則"]}, "第三則"),
    ("skip_errors_that_are_not_strings", {"errors": [None, 5, ["x"], "有字串"]}, "有字串"),
    ("errors_before_the_error_field", {"errors": ["來自 errors"], "error": "來自 error"}, "來自 errors"),
    ("error_field_when_errors_is_empty", {"errors": [], "error": "來自 error"}, "來自 error"),
    ("error_field_when_errors_are_blank", {"errors": [" "], "error": "來自 error"}, "來自 error"),
    ("error_field_when_errors_is_not_a_list", {"errors": "不是陣列", "error": "來自 error"}, "來自 error"),
    ("fallback_when_nothing_to_show", {"errors": []}, FAILED_FALLBACK_MESSAGE),
    ("fallback_when_the_error_field_is_blank", {"error": "  "}, FAILED_FALLBACK_MESSAGE),
    ("fallback_when_the_error_field_is_not_a_string", {"error": 5}, FAILED_FALLBACK_MESSAGE),
    ("fallback_when_result_is_an_empty_object", {}, FAILED_FALLBACK_MESSAGE),
    ("fallback_when_result_is_null", None, FAILED_FALLBACK_MESSAGE),
    ("fallback_when_result_is_a_list", ["x"], FAILED_FALLBACK_MESSAGE),
)


class RepeatedSubmissionTests(SubmissionTestCase):
    """同一把 Idempotency-Key 再送一次：依保存的任務回應，只有還沒受理的任務才再派送，任務不會被改寫"""

    # spectra-scenario: backend-job-service / Answer a repeated submission from the stored job
    # spectra-scenario: backend-job-service / Answer a repeated submission from the stored job / Repeated submissions
    def test_answer_a_repeated_submission_from_the_stored_job(self):
        """範例表的七列：回應與派送次數都和列出的相同；保存的任務維持原樣（不呼叫 confirm_dispatch）；
        409 印一行對應 reason 的 submit_rejected，其他回應沒有紀錄
        """
        for case in REPEATED_CASES:
            with self.subTest(case_name=case.name):
                self.reset(REPLAY_AT)
                self.backend.s3.seed_json(job_key(), case.stored_job)

                response, output = self.submit(valid_event(case.submitted_url))

                self.assert_response(response, case.status_code, case.body)
                invocations = self.backend.lambda_client.invocations
                self.assertEqual([item.payload for item in invocations], [dispatch_event()] * case.dispatches)
                self.assertEqual(self.backend.s3.read_json(job_key()), case.stored_job, "保存的任務不該被改寫")
                self.assertEqual(self.backend.s3.written_keys(), [])
                expected_rejected = [] if case.reason is None else [rejected_entry(409, case.reason)]
                self.assert_log_lines(output, submit_rejected=expected_rejected, dispatch_failure=[])

    def test_dispatch_again_without_confirming_the_earlier_dispatch(self):
        """還沒被認領的任務再送一次，就再派送一次，任務文件不變：派送從來不呼叫 confirm_dispatch"""
        self.submit(valid_event())
        self.clock.set(REPLAY_AT)

        response, _ = self.submit(valid_event())

        self.assert_response(response, 202, ACCEPTED_BODY)
        self.assertEqual([item.payload for item in self.backend.lambda_client.invocations], [dispatch_event()] * 2)
        self.assertEqual(self.backend.s3.read_json(job_key()), new_job())
        self.assertEqual(self.backend.s3.written_keys(), [job_key()], "只有第一次提交寫過任務")

    def test_reject_a_stored_job_without_parser(self):
        """保存的任務沒有 parser 欄位：同一把 key 與同一個網址重送，任務服務回 conflict（parser），
        回 409 與「這次送出與先前的請求衝突」，剛好印一行 reason 是 key_bound_to_other_job 的 submit_rejected，
        沒有 dispatch_failure，不派送，保存的任務不變
        """
        job_without_parser = {key: value for key, value in new_job().items() if key != "parser"}
        self.reset(REPLAY_AT)
        self.backend.s3.seed_json(job_key(), job_without_parser)

        response, output = self.submit(valid_event())

        self.assert_response(response, 409, {"error": CONFLICT_OTHER_JOB_MESSAGE})
        self.assertEqual(self.backend.lambda_client.invocations, [])
        self.assertEqual(self.backend.s3.read_json(job_key()), job_without_parser, "保存的任務不該被改寫")
        self.assertEqual(self.backend.s3.written_keys(), [])
        self.assert_log_lines(
            output, submit_rejected=[rejected_entry(409, "key_bound_to_other_job")], dispatch_failure=[]
        )

    def test_settle_an_expired_job_and_answer_with_the_timeout_message(self):
        """期限到了還沒受理的任務重送：任務被收斂成失敗（逾時結果），回 500 與逾時說明，不派送，也沒有紀錄"""
        self.reset(EXPIRES_AT)
        self.backend.s3.seed_json(job_key(), new_job())

        response, output = self.submit(valid_event())

        self.assert_response(response, 500, {"error": TIMEOUT_MESSAGE})
        stored = self.backend.s3.read_json(job_key())
        self.assertEqual(stored["status"], "failed")
        self.assertEqual(stored["updated_at"], EXPIRES_AT)
        self.assertEqual(stored["result"]["errors"], [TIMEOUT_MESSAGE])
        self.assertEqual(self.backend.lambda_client.invocations, [])
        self.assert_log_lines(output, submit_rejected=[], dispatch_failure=[])

    def test_pick_the_message_of_a_failed_job(self):
        """已失敗任務的說明：先取 result.errors 第一個非空白的字串，再取 result.error，都沒有就用通用說明"""
        for case_name, result, expected_message in FAILURE_MESSAGE_CASES:
            with self.subTest(case_name=case_name):
                self.reset(REPLAY_AT)
                self.backend.s3.seed_json(job_key(), new_job(status="failed", result=result))

                response, output = self.submit(valid_event())

                self.assert_response(response, 500, {"error": expected_message})
                self.assertEqual(self.backend.lambda_client.invocations, [])
                self.assert_log_lines(output, submit_rejected=[], dispatch_failure=[])

    def test_answer_busy_when_the_stored_job_cannot_be_read(self):
        """保存的任務資料格式錯誤（期限不是整數）：create 回 malformed，回 503，印 job_service_rule_error，不派送"""
        self.reset(REPLAY_AT)
        stored_job = new_job(expires_at="soon")
        self.backend.s3.seed_json(job_key(), stored_job)

        response, output = self.submit(valid_event())

        self.assert_response(response, 503, {"error": SERVICE_BUSY_MESSAGE})
        self.assertEqual(self.backend.s3.read_json(job_key()), stored_job)
        self.assertEqual(self.backend.lambda_client.invocations, [])
        rejected = rejected_entry(
            503, "job_service_rule_error", job_service_operation="create", job_service_outcome="malformed"
        )
        self.assert_log_lines(output, submit_rejected=[rejected], dispatch_failure=[])


@dataclass(frozen=True)
class DispatchCase:
    """範例表「Dispatch outcomes」的一列：怎麼安排派送、預期的回應、保存的任務、寫入次數與 dispatch_failure 紀錄"""

    # 子測試名稱
    name: str
    # 對 Lambda 替身安排下一次 Event 呼叫的結果；什麼都不安排時派送回 HTTP 202
    arrange: Callable[[FakeLambda], None]
    # 預期的 HTTP 狀態碼
    status_code: int
    # 預期的完整回應內容
    body: dict
    # 預期保存的任務文件
    stored_job: dict
    # 預期對任務文件的寫入次數：建立一次，確定拒絕時再加上 reject_dispatch 的一次
    writes: int
    # 預期印的 dispatch_failure 紀錄；沒有紀錄時是 None
    dispatch_failure: dict | None


def dispatch_failure_entry(failure_kind: str, error_type: str, **fields: Any) -> dict:
    """組出預期的 dispatch_failure 紀錄

    Args:
        failure_kind: rejected 或 outcome_unknown
        error_type: 失敗來源的類型名稱
        **fields: 有才寫的欄位：error_code 與 error_http_status
    """
    entry = {"event": DISPATCH_FAILURE_EVENT, "job_id": JOB_ID, "failure_kind": failure_kind, "error_type": error_type}
    return {**entry, **fields}


# 派送被 AccessDeniedException（HTTP 403）確定拒絕時，預期印的 dispatch_failure 紀錄
ACCESS_DENIED_FAILURE = dispatch_failure_entry(
    "rejected", "ClientError", error_code="AccessDeniedException", error_http_status=403
)

# 派送被確定拒絕、任務標成失敗之後，保存的任務文件：建立之後，reject_dispatch 在同一秒把它改成失敗
REJECTED_JOB = new_job(status="failed", updated_at=CREATED_AT, result=rejected_result())

# 範例表「Dispatch outcomes」的五列
DISPATCH_CASES = (
    DispatchCase(
        name="answered_with_202",
        arrange=lambda fake: None,
        status_code=202,
        body=ACCEPTED_BODY,
        stored_job=new_job(),
        writes=1,
        dispatch_failure=None,
    ),
    DispatchCase(
        name="access_denied_403",
        arrange=lambda fake: fake.fail_next_event_call_with_aws_error("AccessDeniedException", 403),
        status_code=500,
        body={"error": DISPATCH_REJECTED_MESSAGE},
        stored_job=REJECTED_JOB,
        writes=2,
        dispatch_failure=ACCESS_DENIED_FAILURE,
    ),
    DispatchCase(
        name="too_many_requests_429",
        arrange=lambda fake: fake.fail_next_event_call_with_aws_error("TooManyRequestsException", 429),
        status_code=503,
        body={"error": SERVICE_BUSY_MESSAGE},
        stored_job=new_job(),
        writes=1,
        dispatch_failure=dispatch_failure_entry(
            "outcome_unknown", "TooManyRequestsException", error_code="TooManyRequestsException", error_http_status=429
        ),
    ),
    DispatchCase(
        name="resource_conflict_409",
        arrange=lambda fake: fake.fail_next_event_call_with_aws_error("ResourceConflictException", 409),
        status_code=503,
        body={"error": SERVICE_BUSY_MESSAGE},
        stored_job=new_job(),
        writes=1,
        dispatch_failure=dispatch_failure_entry(
            "outcome_unknown",
            "ResourceConflictException",
            error_code="ResourceConflictException",
            error_http_status=409,
        ),
    ),
    DispatchCase(
        name="read_timeout",
        arrange=lambda fake: fake.time_out_next_event_call(),
        status_code=503,
        body={"error": SERVICE_BUSY_MESSAGE},
        stored_job=new_job(),
        writes=1,
        dispatch_failure=dispatch_failure_entry("outcome_unknown", "ReadTimeoutError"),
    ),
)


class DispatchOutcomeTests(SubmissionTestCase):
    """派送擷取 worker 的結果：已確認回 202，確定拒絕把任務標成失敗，結果不明回 503 且任務維持處理中"""

    # spectra-scenario: backend-job-service / Answer by the dispatch outcome
    # spectra-scenario: backend-job-service / Answer by the dispatch outcome / Dispatch outcomes
    def test_answer_by_the_dispatch_outcome(self):
        """範例表的五列：回應、保存的任務與紀錄都和列出的相同；照片函式只被呼叫一次（沒有重試）；
        都不呼叫 confirm_dispatch，也都沒有 submit_rejected（500 與結果不明的 503 不印它）
        """
        for case in DISPATCH_CASES:
            with self.subTest(case_name=case.name):
                self.reset()
                case.arrange(self.backend.lambda_client)

                response, output = self.submit(valid_event())

                self.assert_response(response, case.status_code, case.body)
                self.assertEqual(self.backend.s3.read_json(job_key()), case.stored_job)
                self.assertEqual(self.backend.s3.written_keys(), [job_key()] * case.writes)
                invocations = self.backend.lambda_client.invocations
                self.assertEqual([item.payload for item in invocations], [dispatch_event()], "只該派送一次")
                self.assertEqual([item.invocation_type for item in invocations], ["Event"])
                expected_failures = [] if case.dispatch_failure is None else [case.dispatch_failure]
                self.assert_log_lines(output, submit_rejected=[], dispatch_failure=expected_failures)

    def test_send_the_same_key_again_after_an_unknown_outcome_to_dispatch_again(self):
        """派送結果不明（任務維持處理中）之後，同一把 key 再送一次會再派送，這次成功就回 202"""
        self.backend.lambda_client.time_out_next_event_call()
        first, _ = self.submit(valid_event())

        second, _ = self.submit(valid_event())

        self.assertEqual(first["statusCode"], 503)
        self.assert_response(second, 202, ACCEPTED_BODY)
        invocations = self.backend.lambda_client.invocations
        self.assertEqual([item.error is None for item in invocations], [False, True])
        self.assertEqual(self.backend.s3.read_json(job_key()), new_job())
        self.assertEqual([item.payload for item in self.backend.pending_invocations()], [dispatch_event()])

    def test_reject_the_dispatch_only_for_the_four_definite_status_codes(self):
        """AWS 錯誤的 HTTP 狀態碼是 400、403、404、413 才是確定拒絕（任務標成失敗，回 500）；
        其他狀態碼（含 401、408、429、409、5xx）都是結果不明（任務維持處理中，回 503）

        每列最後是紀錄的 error_type：Lambda 服務定義裡有的錯誤代碼是同名的例外類別，沒有的就是 ClientError。
        """
        status_cases = (
            (400, "InvalidParameterValueException", True, "InvalidParameterValueException"),
            (403, "AccessDeniedException", True, "ClientError"),
            (404, "ResourceNotFoundException", True, "ResourceNotFoundException"),
            (413, "RequestTooLargeException", True, "RequestTooLargeException"),
            (401, "UnrecognizedClientException", False, "ClientError"),
            (408, "RequestTimeoutException", False, "ClientError"),
            (409, "ResourceConflictException", False, "ResourceConflictException"),
            (429, "TooManyRequestsException", False, "TooManyRequestsException"),
            (500, "ServiceException", False, "ServiceException"),
            (502, "BadGatewayException", False, "ClientError"),
            (503, "ServiceUnavailableException", False, "ClientError"),
            (504, "GatewayTimeoutException", False, "ClientError"),
        )
        for http_status, code, definite, error_type in status_cases:
            with self.subTest(http_status=http_status):
                self.reset()
                self.backend.lambda_client.fail_next_event_call_with_aws_error(code, http_status)

                response, output = self.submit(valid_event())

                kind = "rejected" if definite else "outcome_unknown"
                failure = dispatch_failure_entry(kind, error_type, error_code=code, error_http_status=http_status)
                self.assertEqual(response["statusCode"], 500 if definite else 503)
                self.assertEqual(self.backend.s3.read_json(job_key())["status"], "failed" if definite else "processing")
                self.assert_log_lines(output, submit_rejected=[], dispatch_failure=[failure])

    def test_treat_a_connection_error_as_an_unknown_outcome(self):
        """連不上 Lambda 服務（EndpointConnectionError）是結果不明：回 503，任務維持處理中，紀錄沒有錯誤代碼與狀態碼"""
        error = EndpointConnectionError(endpoint_url="https://lambda.invalid")
        self.backend.lambda_client.fail_next_event_call(error)

        response, output = self.submit(valid_event())

        self.assert_response(response, 503, {"error": SERVICE_BUSY_MESSAGE})
        self.assertEqual(self.backend.s3.read_json(job_key()), new_job())
        failure = dispatch_failure_entry("outcome_unknown", "EndpointConnectionError")
        self.assert_log_lines(output, submit_rejected=[], dispatch_failure=[failure])

    def test_never_treat_an_unrecognized_exception_as_a_definite_rejection(self):
        """不是 botocore 的例外（無法分類）一律是結果不明：回 503，任務維持處理中，不呼叫 reject_dispatch，紀錄只有例外的類別名稱"""
        self.backend.lambda_client.fail_next_event_call(RuntimeError("不是 AWS 的錯誤，訊息不該進紀錄"))

        response, output = self.submit(valid_event())

        self.assert_response(response, 503, {"error": SERVICE_BUSY_MESSAGE})
        self.assertEqual(self.backend.s3.read_json(job_key()), new_job())
        self.assertEqual(self.backend.s3.written_keys(), [job_key()])
        failure = dispatch_failure_entry("outcome_unknown", "RuntimeError")
        self.assert_log_lines(output, submit_rejected=[], dispatch_failure=[failure])
        self.assertNotIn("訊息不該進紀錄", output)

    def test_treat_a_status_code_other_than_202_as_an_unknown_outcome(self):
        """Lambda 回了 200 而不是 202（不是約定的回應）：結果不明，回 503，任務維持處理中；這不是 AWS 錯誤，紀錄沒有錯誤代碼與狀態碼"""
        with mock.patch.object(self.backend.lambda_client, "invoke", return_value={"StatusCode": 200}) as invoke:
            response, output = self.submit(valid_event())

        self.assert_response(response, 503, {"error": SERVICE_BUSY_MESSAGE})
        self.assertEqual(invoke.call_count, 1)
        self.assertEqual(self.backend.s3.read_json(job_key()), new_job())
        failure = dispatch_failure_entry("outcome_unknown", "ServiceCallFailure")
        self.assert_log_lines(output, submit_rejected=[], dispatch_failure=[failure])

    def test_answer_accepted_when_a_worker_claimed_the_job_while_the_dispatch_was_rejected(self):
        """派送被確定拒絕，但 reject_dispatch 重讀時發現 worker 已經認領：任務不標成失敗，回 202；dispatch_failure 照樣印"""
        self.backend.lambda_client.fail_next_event_call_with_aws_error("AccessDeniedException", 403)
        claim = {"worker_claimed_at": CREATED_AT + 2, "worker_claim_token": TOKEN, "worker_request_id": "r-1"}
        self.lose_conditional_writes(new_job(), changes=claim, times=1)

        response, output = self.submit(valid_event())

        self.assert_response(response, 202, ACCEPTED_BODY)
        stored = self.backend.s3.read_json(job_key())
        self.assertEqual(stored["status"], "processing")
        self.assertEqual(stored["worker_claim_token"], TOKEN)
        self.assert_log_lines(output, submit_rejected=[], dispatch_failure=[ACCESS_DENIED_FAILURE])

    def test_answer_busy_when_reject_dispatch_keeps_losing_its_writes(self):
        """派送被確定拒絕，reject_dispatch 的條件寫入連續 3 次被搶先（unavailable）：回 503，任務維持處理中；
        先印 dispatch_failure，再印 job_service_rule_error（操作是 reject_dispatch）
        """
        self.backend.lambda_client.fail_next_event_call_with_aws_error("AccessDeniedException", 403)
        attempted_etags = self.lose_conditional_writes(new_job())

        response, output = self.submit(valid_event())

        self.assert_response(response, 503, {"error": SERVICE_BUSY_MESSAGE})
        self.assertEqual(len(attempted_etags), 3)
        self.assertEqual(self.backend.s3.read_json(job_key())["status"], "processing")
        rejected = rejected_entry(
            503, "job_service_rule_error", job_service_operation="reject_dispatch", job_service_outcome="unavailable"
        )
        self.assert_log_lines(output, submit_rejected=[rejected], dispatch_failure=[ACCESS_DENIED_FAILURE])
        printed_events = [entry["event"] for entry in self.printed_log_entries(output)]
        self.assertEqual(printed_events, [DISPATCH_FAILURE_EVENT, SUBMIT_REJECTED_EVENT])


@dataclass(frozen=True)
class RepeatedRejectionCase:
    """範例表「Definite rejections of a repeated dispatch」的一列：派送回的 AWS 錯誤，與預期紀錄的錯誤代碼和狀態碼"""

    # 子測試名稱
    name: str
    # 派送時 AWS 回的錯誤代碼，也是預期 dispatch_failure 紀錄的 error_code
    error_code: str
    # 派送時 AWS 回的 HTTP 狀態碼，也是預期 dispatch_failure 紀錄的 error_http_status
    http_status: int
    # 預期 dispatch_failure 紀錄的 error_type：Lambda 服務定義裡有的錯誤代碼是同名的例外類別，沒有的就是 ClientError
    error_type: str


# 範例表「Definite rejections of a repeated dispatch」的四列：四種確定拒絕的狀態碼
REPEATED_REJECTION_CASES = (
    RepeatedRejectionCase(
        "invalid_request_content_400", "InvalidRequestContentException", 400, "InvalidRequestContentException"
    ),
    RepeatedRejectionCase("access_denied_403", "AccessDeniedException", 403, "ClientError"),
    RepeatedRejectionCase("resource_not_found_404", "ResourceNotFoundException", 404, "ResourceNotFoundException"),
    RepeatedRejectionCase("request_too_large_413", "RequestTooLargeException", 413, "RequestTooLargeException"),
)


class RepeatedDispatchRejectionTests(SubmissionTestCase):
    """重送時派送被確定拒絕：比照結果不明，回 503、任務維持處理中，不呼叫 reject_dispatch，因為先前的派送可能已經送達"""

    # spectra-scenario: backend-job-service / Keep a repeated submission processing when its dispatch is definitely rejected
    # spectra-scenario: backend-job-service / Keep a repeated submission processing when its dispatch is definitely rejected / Definite rejections of a repeated dispatch
    def test_keep_a_repeated_submission_processing_when_its_dispatch_is_definitely_rejected(self):
        """範例表的四列（400、403、404、413）：回 503 與忙碌說明；保存的任務與重送前逐欄相同；沒有任何 S3 寫入
        （沒有呼叫 reject_dispatch）；只派送一次；標準輸出剛好一行 failure_kind 是 rejected 的 dispatch_failure，
        error_code 與 error_http_status 照表；沒有 submit_rejected
        """
        for case in REPEATED_REJECTION_CASES:
            with self.subTest(case_name=case.name):
                self.reset(REPLAY_AT)
                stored_job = new_job()
                self.backend.s3.seed_json(job_key(), stored_job)
                self.backend.lambda_client.fail_next_event_call_with_aws_error(case.error_code, case.http_status)

                response, output = self.submit(valid_event())

                self.assert_response(response, 503, {"error": SERVICE_BUSY_MESSAGE})
                self.assertEqual(self.backend.s3.read_json(job_key()), stored_job, "保存的任務不該被改寫")
                self.assertEqual(self.backend.s3.written_keys(), [], "不該呼叫 reject_dispatch，也不該寫入任何 S3 物件")
                invocations = self.backend.lambda_client.invocations
                self.assertEqual([item.payload for item in invocations], [dispatch_event()], "只該派送一次")
                self.assertEqual([item.invocation_type for item in invocations], ["Event"])
                failure = dispatch_failure_entry(
                    "rejected", case.error_type, error_code=case.error_code, error_http_status=case.http_status
                )
                self.assert_log_lines(output, submit_rejected=[], dispatch_failure=[failure])
                self.assertEqual(self.printed_log_entries(output), [failure], "標準輸出只該有這一行紀錄")

    def test_dispatch_again_with_the_same_key_after_a_repeated_dispatch_was_rejected(self):
        """第一次提交的派送結果不明（任務維持處理中），同一把 key 重送時派送被確定拒絕（回 503、任務不變），
        第三次再送，這次派送成功就回 202：任務從頭到尾沒有被標成失敗
        """
        self.backend.lambda_client.time_out_next_event_call()
        first, _ = self.submit(valid_event())
        self.backend.lambda_client.fail_next_event_call_with_aws_error("AccessDeniedException", 403)
        second, second_output = self.submit(valid_event())
        third, _ = self.submit(valid_event())

        self.assertEqual(first["statusCode"], 503)
        self.assert_response(second, 503, {"error": SERVICE_BUSY_MESSAGE})
        self.assertEqual(self.printed_entries(second_output, DISPATCH_FAILURE_EVENT), [ACCESS_DENIED_FAILURE])
        self.assert_response(third, 202, ACCEPTED_BODY)
        self.assertEqual(self.backend.s3.read_json(job_key()), new_job())
        self.assertEqual(self.backend.s3.written_keys(), [job_key()], "只有第一次提交寫過任務")
        self.assertEqual([item.error is None for item in self.backend.lambda_client.invocations], [False, False, True])

    def test_treat_a_created_flag_that_is_not_a_boolean_as_a_program_error(self):
        """create 回報要派送，但 created 不是布林（缺少、字串、數字、null）：是程式有誤，以函式錯誤結束（RuntimeError），
        不猜測是不是重送，所以沒有派送，也沒有寫入任何 S3 物件
        """
        job = new_job()
        shapes = (
            ("missing", {"ok": True, "next": "dispatch", "job": job}),
            ("string", {"ok": True, "created": "yes", "next": "dispatch", "job": job}),
            ("number", {"ok": True, "created": 1, "next": "dispatch", "job": job}),
            ("null", {"ok": True, "created": None, "next": "dispatch", "job": job}),
        )
        for case_name, created in shapes:
            with self.subTest(case_name=case_name):
                self.reset()

                with mock.patch("jobs.api.handle_request", return_value=created):
                    with self.assertRaises(RuntimeError) as raised:
                        self.submit(valid_event())

                self.assertIn("created", str(raised.exception))
                self.assert_nothing_happened()


class DispatchFailureLogTimingTests(SubmissionTestCase):
    """dispatch_failure 在派送失敗當下就印出：之後 reject_dispatch 以例外結束，這一行也已經印在例外之前"""

    def deny_s3_access_once_the_job_is_stored(self, output: io.StringIO) -> list[str]:
        """讓 create 把任務存好之後的每一次 S3 讀寫都拋出 AccessDenied，回傳每次被拒絕的當下標準輸出已經印出的文字

        Args:
            output: 這次呼叫用來接標準輸出的緩衝區；每次拒絕存取時，把它目前的內容記下來，用來確認紀錄印在例外之前
        """
        printed_when_denied: list[str] = []

        def deny_access(s3, operation, _target_key, _params, _call_number):
            """任務已經存進 S3 之後，任何讀寫都在做事之前先拋出 AccessDenied（任務存進去之前的讀寫照常）"""
            if job_key() not in s3.objects:
                return
            printed_when_denied.append(output.getvalue())
            raise s3_client_error("AccessDenied", 403, operation)

        self.backend.s3.before_operation = deny_access
        return printed_when_denied

    # spectra-scenario: backend-job-service / Log a rejected dispatch before reject_dispatch fails
    def test_log_a_rejected_dispatch_before_reject_dispatch_fails(self):
        """第一次提交、派送回 AccessDeniedException（HTTP 403）、create 存好任務之後 S3 讀寫都拋出 AccessDenied：
        這次呼叫以 S3 的例外結束（不攔截）；標準輸出剛好一行 failure_kind 是 rejected 的 dispatch_failure，
        而且 S3 第一次拒絕存取（reject_dispatch 讀任務）的當下它已經印出，印在例外之前；沒有 submit_rejected
        """
        self.backend.lambda_client.fail_next_event_call_with_aws_error("AccessDeniedException", 403)
        output = io.StringIO()
        printed_when_denied = self.deny_s3_access_once_the_job_is_stored(output)

        with contextlib.redirect_stdout(output), self.assertRaises(ClientError) as raised:
            self.backend.handle_event_at(Entry.JOB_SERVICE, valid_event())

        self.assertEqual(raised.exception.response["Error"]["Code"], "AccessDenied")
        self.assertTrue(printed_when_denied, "reject_dispatch 應該讀過任務，讀的時候被拒絕存取")
        self.assertEqual(
            self.printed_entries(printed_when_denied[0], DISPATCH_FAILURE_EVENT),
            [ACCESS_DENIED_FAILURE],
            "第一次被 S3 拒絕存取之前，dispatch_failure 就該印出",
        )
        self.assert_log_lines(output.getvalue(), submit_rejected=[], dispatch_failure=[ACCESS_DENIED_FAILURE])
        self.assertEqual(self.printed_log_entries(output.getvalue()), [ACCESS_DENIED_FAILURE])
        invocations = self.backend.lambda_client.invocations
        self.assertEqual([item.payload for item in invocations], [dispatch_event()], "只該派送一次")
        self.assertEqual(self.backend.s3.read_json(job_key()), new_job(), "任務沒有被改寫")


class RejectionReasonTests(SubmissionTestCase):
    """提交被拒絕時 submit_rejected 紀錄的 reason：每個回應剛好一行"""

    # spectra-scenario: backend-job-service / Log the reason of a rejected submission
    # spectra-scenario: backend-job-service / Log the reason of a rejected submission / Rejection reasons
    def test_log_the_reason_of_a_rejected_submission(self):
        """範例表的四列：400 是 invalid_request，409（parser）是 key_bound_to_other_job，409（blog_url）是 key_used_for_other_article，
        create 回 unavailable 的 503 是 job_service_rule_error，帶 job_service_operation 與 job_service_outcome
        """
        with self.subTest(case_name="http_400_from_the_request_checks"):
            self.reset()
            response, output = self.submit(valid_event(BLOG_HOME_URL))
            self.assert_invalid_request(response, output, INVALID_ARTICLE_URL_MESSAGE, 2022)

        with self.subTest(case_name="http_409_conflict_on_parser"):
            self.reset(REPLAY_AT)
            self.backend.s3.seed_json(job_key(), new_job(parser="ai"))
            response, output = self.submit(valid_event())
            self.assert_response(response, 409, {"error": CONFLICT_OTHER_JOB_MESSAGE})
            rejected = rejected_entry(409, "key_bound_to_other_job")
            self.assert_log_lines(output, submit_rejected=[rejected], dispatch_failure=[])

        with self.subTest(case_name="http_409_conflict_on_blog_url"):
            self.reset(REPLAY_AT)
            self.backend.s3.seed_json(job_key(), new_job())
            response, output = self.submit(valid_event(OTHER_ARTICLE_URL))
            self.assert_response(response, 409, {"error": CONFLICT_OTHER_ARTICLE_MESSAGE})
            rejected = rejected_entry(409, "key_used_for_other_article")
            self.assert_log_lines(output, submit_rejected=[rejected], dispatch_failure=[])

        with self.subTest(case_name="http_503_when_create_returns_unavailable"):
            self.reset(EXPIRES_AT)
            stored_job = new_job()
            self.backend.s3.seed_json(job_key(), stored_job)
            attempted_etags = self.lose_conditional_writes(stored_job)
            response, output = self.submit(valid_event())
            self.assert_response(response, 503, {"error": SERVICE_BUSY_MESSAGE})
            self.assertEqual(len(attempted_etags), 3, "收斂的條件寫入連續 3 次被搶先")
            self.assertEqual(self.backend.s3.read_json(job_key())["status"], "processing")
            self.assertEqual(self.backend.lambda_client.invocations, [])
            rejected = rejected_entry(
                503, "job_service_rule_error", job_service_operation="create", job_service_outcome="unavailable"
            )
            self.assert_log_lines(output, submit_rejected=[rejected], dispatch_failure=[])

    def test_answer_busy_when_the_conflict_names_no_known_field(self):
        """create 回 conflict，但 field 是不認得的值、沒帶或不是字串：回可重試的 503 與 job_service_rule_error，不派送

        Go 端點遇到不認得的欄位時回 409，這裡不同：提交入口與 create 在同一個映像裡，不會遇到比自己新的 field，
        所以出現時當成程式有誤，不猜測說明。
        """
        cases = (
            ("unknown_field", {"field": "article_revision"}),
            ("missing_field", {}),
            ("field_not_a_string", {"field": 7}),
        )
        for case_name, extra in cases:
            with self.subTest(case_name=case_name):
                self.reset(REPLAY_AT)
                error = {"code": "conflict", "message": "請求與已保存的任務不符", "retryable": False, **extra}
                with mock.patch("jobs.api.handle_request", return_value={"ok": False, "error": error}):
                    response, output = self.submit(valid_event())

                self.assert_response(response, 503, {"error": SERVICE_BUSY_MESSAGE})
                self.assertEqual(self.backend.lambda_client.invocations, [])
                rejected = rejected_entry(
                    503, "job_service_rule_error", job_service_operation="create", job_service_outcome="conflict"
                )
                self.assert_log_lines(output, submit_rejected=[rejected], dispatch_failure=[])


class ConfigurationTests(SubmissionTestCase):
    """EXTRACTION_FUNCTION_NAME 的處理：每次提交才讀，沒設定時在建立任務之前以函式錯誤結束"""

    # spectra-scenario: backend-job-service / Stop before creating a job when the worker is not configured
    def test_end_the_invocation_before_creating_a_job_when_the_worker_is_not_configured(self):
        """環境變數沒設定或是空字串：合格的提交以函式錯誤結束（RuntimeError），沒有建立任務、沒有讀寫任何 S3 物件、沒有呼叫任何 Lambda"""
        for case_name, value in (("missing", None), ("empty", "")):
            with self.subTest(case_name=case_name):
                self.reset()
                with mock.patch.dict(os.environ):
                    if value is None:
                        del os.environ[EXTRACTION_FUNCTION_NAME_ENV]
                    else:
                        os.environ[EXTRACTION_FUNCTION_NAME_ENV] = value

                    with self.assertRaises(RuntimeError) as raised:
                        self.submit(valid_event())

                self.assertIn(EXTRACTION_FUNCTION_NAME_ENV, str(raised.exception))
                self.assert_nothing_happened()
                self.assertEqual(self.backend.s3.keys(), [])

    def test_check_the_request_before_reading_the_function_name(self):
        """環境變數沒設定時，不合格的請求仍然回 400（請求檢查在讀函式名稱之前），不拋出例外"""
        with mock.patch.dict(os.environ):
            del os.environ[EXTRACTION_FUNCTION_NAME_ENV]

            response, output = self.submit(valid_event(BLOG_HOME_URL))

        self.assert_invalid_request(response, output, INVALID_ARTICLE_URL_MESSAGE, 2022)

    def test_read_the_function_name_on_every_request(self):
        """函式名稱每次提交才讀：改了環境變數之後，下一次提交就派送給新的名稱"""
        self.submit(valid_event())
        with mock.patch.dict(os.environ, {EXTRACTION_FUNCTION_NAME_ENV: "other-photo-function"}):
            self.submit(valid_event(key=OTHER_KEY))

        names = [item.function_name for item in self.backend.lambda_client.invocations]
        self.assertEqual(names, [EXTRACTION_FUNCTION_NAME, "other-photo-function"])


class RouteScopeTests(SubmissionTestCase):
    """路由的範圍：回應標頭、HTTP 事件與內部請求的分別，以及其他錯誤不攔截"""

    # spectra-scenario: backend-job-service / Keep the cache header out of other responses
    def test_keep_the_cache_header_out_of_the_submission_responses(self):
        """同一個行程裡，任務服務先回應 GET /api/jobs/{job_id}（帶 Cache-Control: no-store），再回應 POST /api/photos：
        後者的回應（202 與 400）沒有 Cache-Control，標頭就是一般的 CORS 標頭，共用的 CORS_HEADERS 也沒被加上
        """
        stored_job = new_job(job_id="job-1", status="completed", result=completed_result())
        self.backend.s3.seed_json(job_key("job-1"), stored_job)

        status_response, _ = self.submit(job_status_event("job-1"))
        accepted, _ = self.submit(valid_event())
        rejected, _ = self.submit(valid_event(BLOG_HOME_URL))

        self.assertEqual(status_response["headers"]["Cache-Control"], "no-store")
        self.assertEqual(accepted["statusCode"], 202)
        self.assertEqual(rejected["statusCode"], 400)
        for response in (accepted, rejected):
            self.assertNotIn("Cache-Control", response["headers"])
            self.assertEqual(response["headers"], dict(CORS_HEADERS))
        self.assertNotIn("Cache-Control", CORS_HEADERS)

    def test_treat_an_http_event_with_internal_fields_as_a_submission(self):
        """HTTP 請求即使事件裡剛好也有 op 與 job_id 欄位，仍當成提交處理（回 202），不當成內部請求"""
        event = valid_event()
        event.update({"op": "get_packageable", "job_id": "other-job"})

        response, _ = self.submit(event)

        self.assert_response(response, 202, ACCEPTED_BODY)
        self.assertEqual(self.backend.s3.keys("jobs/"), [job_key()])

    def test_not_dispatch_for_an_internal_create_request(self):
        """內部請求的 create（parser 是 regular）只建立任務：任務服務不會因為內部請求呼叫任何 Lambda 函式"""
        request = {"op": "create", "job_id": JOB_ID, "blog_url": ARTICLE_URL, "parser": "regular"}

        result = self.call_internal(request)

        self.assertEqual(result, {"ok": True, "created": True, "next": "dispatch", "job": new_job()})
        self.assertEqual(self.backend.lambda_client.invocations, [])
        self.assertEqual(self.backend.lambda_client.sync_invocations, [])

    def test_not_catch_an_s3_error_while_creating_the_job(self):
        """建立任務時 S3 拒絕存取（AccessDenied）：不攔截，這次呼叫以函式錯誤結束；沒有派送，也沒有 submit_rejected"""
        self.backend.s3.fail("put_object", job_key(), "AccessDenied", 403)
        output = io.StringIO()

        with contextlib.redirect_stdout(output), self.assertRaises(ClientError) as raised:
            self.backend.handle_event_at(Entry.JOB_SERVICE, valid_event())

        self.assertEqual(raised.exception.response["Error"]["Code"], "AccessDenied")
        self.assertEqual(self.backend.lambda_client.invocations, [])
        self.assertEqual(self.printed_entries(output.getvalue(), SUBMIT_REJECTED_EVENT), [])


if __name__ == "__main__":
    unittest.main()
