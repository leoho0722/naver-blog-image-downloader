"""原函式把打包請求轉給打包服務的測試：驗證 spec backend-image-packaging 的原函式轉呼叫。

涵蓋六段行為：
- 回應對應：打包服務回傳的結果（成功、各個錯誤代號含 unavailable、被節流）依表轉成 HTTP 狀態碼與回應欄位，
  值都來自打包服務的結果
- 識別碼檢查：缺少、空字串或不是字串的 job_id／package_id 回 HTTP 400，打包服務沒有被呼叫
- 呼叫失敗：被節流回 HTTP 503；函式錯誤、回傳的內容不是 JSON 物件、bad_request 都以未處理的錯誤結束，而且只呼叫一次
- 結果形狀不對：ok 不是布林、成功卻沒有 package 物件、error 不是物件等，都明確失敗，不默默回 200
- 送給打包服務的事件：op、識別碼與 indices 原樣轉交；PACKAGER_FUNCTION_NAME 沒設定時不呼叫 Lambda
- 派送與忽略：新打包的 worker 由打包服務派送，原函式沒有任何 Event 呼叫；
  原函式忽略不負責的 worker 事件（包括 package：打包 worker 只在打包服務函式執行），不寫 S3、不呼叫函式，
  並印出一行 worker_event_ignored 紀錄

請求都經由原函式的入口（app.lambda_handler）送出；打包服務的結果有時由打包服務入口真正執行，
有時由 Lambda 替身上登記的固定處理函式提供，用來精準控制表裡的每一列。
S3、Lambda 與圖片下載都是記憶體替身，不會連到真正的 AWS，也不會連到 Naver。
"""

import contextlib
import io
import json
import os
import unittest
from dataclasses import dataclass
from typing import Any
from unittest import mock

from flow_fakes import (
    SYNC_FUNCTION_ERROR,
    SYNC_RETURNED,
    SYNC_THROTTLED,
    SyncInvocation,
    event_json_lines,
    response_body,
)
from flow_wiring import (
    JOB_SERVICE_FUNCTION_NAME,
    PACKAGER_FUNCTION_ARN,
    PACKAGER_FUNCTION_NAME,
    Backend,
    Entry,
    install_backend_fakes,
)

import workers
from data_models import PackagerErrorCode
from routes.package_responses import PACKAGE_ERROR_STATUS_CODES

# 事先保存的一般任務 ID（spec 範例使用 abc）
JOB_ID = "abc"
# 請求裡使用的任務 ID（spec 範例使用 job-1）；打包服務的結果是固定的，不需要真的保存這個任務
REQUEST_JOB_ID = "job-1"
# 固定結果裡的打包 ID
PACKAGE_ID = "package-1"
# 事先保存的任務所屬的部落格文章網址
BLOG_URL = "https://blog.naver.com/user/1"
# 已完成任務保存的圖片網址
IMAGE_URLS = ["https://postfiles.pstatic.net/blog/a.jpg", "https://postfiles.pstatic.net/blog/b.jpg"]
# 固定結果裡已完成打包的下載網址
DOWNLOAD_URL = "https://download.example/package-1.zip"
# 固定結果裡已完成打包的檔案數
FILE_COUNT = 2
# 固定結果裡已完成打包的 ZIP 大小（位元組）
FILE_SIZE = 1234
# 固定結果裡失敗打包的錯誤訊息（spec 範例使用的文字）
PACKAGE_FAILURE_MESSAGE = "部分圖片下載失敗"
# 缺少 job_id 時的錯誤訊息
MISSING_JOB_ID_MESSAGE = "缺少 job_id 參數"
# 缺少 package_id 時的錯誤訊息
MISSING_PACKAGE_ID_MESSAGE = "缺少 package_id 參數"
# 打包服務被節流時的錯誤訊息
BUSY_MESSAGE = "打包服務忙碌中，請稍後再試。"
# indices 格式錯誤時打包服務給的錯誤訊息
INVALID_INDICES_MESSAGE = "照片選擇格式錯誤，請重新選擇照片後再試一次。"
# 內部請求無法辨識時打包服務給的錯誤訊息
BAD_REQUEST_MESSAGE = "無法辨識的打包服務請求"
# 事先保存的處理中打包文件的打包 ID，也是原函式要忽略的 package worker 事件裡的打包 ID（spec 範例使用 p1）
IGNORED_PACKAGE_ID = "p1"
# 事先保存的處理中打包文件的建立時間（Unix 秒數）；內容不重要，只要事件結束後沒有被改動
PACKAGE_CREATED_AT = 1700000000


def job_key(job_id: str) -> str:
    """回傳任務文件在 S3 的位置"""
    return f"jobs/{job_id}/{job_id}_results.json"


def package_state_key(package_id: str) -> str:
    """回傳打包文件在 S3 的位置"""
    return f"packages/{package_id}/{package_id}_results.json"


def completed_job_document(job_id: str = JOB_ID) -> dict:
    """組出已完成的一般任務文件，保存了兩個圖片網址"""
    return {"job_id": job_id, "status": "completed", "blog_url": BLOG_URL, "result": {"image_urls": IMAGE_URLS}}


def processing_package_document() -> dict:
    """組出事先保存的處理中打包文件：欄位與正式的打包文件相同，任務是 JOB_ID，沒有指定照片（indices 是 None）"""
    return {
        "package_id": IGNORED_PACKAGE_ID,
        "status": "processing",
        "job_id": JOB_ID,
        "indices": None,
        "cache_key": "cache-key-1",
        "result": None,
        "created_at": PACKAGE_CREATED_AT,
    }


def package_content(
    package_id: str,
    status: str,
    download_url: str | None = None,
    file_count: int = 0,
    file_size: int = 0,
    error: str | None = None,
) -> dict:
    """組出打包服務結果裡的打包內容：剛好六個欄位，不適用的欄位照規則是 None 與 0"""
    return {
        "package_id": package_id,
        "status": status,
        "download_url": download_url,
        "file_count": file_count,
        "file_size": file_size,
        "error": error,
    }


# 固定結果裡處理中的打包內容
PROCESSING_PACKAGE = package_content(PACKAGE_ID, "processing")
# 固定結果裡已完成的打包內容
COMPLETED_PACKAGE = package_content(PACKAGE_ID, "completed", DOWNLOAD_URL, FILE_COUNT, FILE_SIZE)
# 固定結果裡失敗的打包內容
FAILED_PACKAGE = package_content(PACKAGE_ID, "failed", error=PACKAGE_FAILURE_MESSAGE)


def request_package_result(package: dict, cached: bool) -> dict:
    """組出 request_package 成功時打包服務的結果"""
    return {"ok": True, "cached": cached, "package": package}


def get_package_result(package: dict) -> dict:
    """組出 get_package 成功時打包服務的結果"""
    return {"ok": True, "package": package}


def error_result(code: str, message: str, *, retryable: bool = False) -> dict:
    """組出打包服務回報規則失敗的結果：retryable 預設是 False，只有 unavailable 會指定成 True"""
    return {"ok": False, "error": {"code": code, "message": message, "retryable": retryable}}


def without(mapping: dict, key: str) -> dict:
    """回傳拿掉一個鍵之後的複本，不改動原來的 dict"""
    return {name: value for name, value in mapping.items() if name != key}


def with_value(mapping: dict, key: str, value: Any) -> dict:
    """回傳把一個鍵換成指定值之後的複本，不改動原來的 dict"""
    return {**mapping, key: value}


def package_body(job_id: Any = REQUEST_JOB_ID, **fields: Any) -> dict:
    """組出 action 為 package 的請求內容；indices 等欄位以關鍵字帶入，沒帶就不放進請求"""
    return {"action": "package", "job_id": job_id, **fields}


def status_body(package_id: Any = PACKAGE_ID) -> dict:
    """組出 action 為 package_status 的請求內容"""
    return {"action": "package_status", "package_id": package_id}


def request_event(job_id: str, indices: Any = None) -> dict:
    """組出原函式應該送給打包服務的 request_package 事件：indices 原樣帶入，請求沒帶時是 None"""
    return {"op": "request_package", "job_id": job_id, "indices": indices}


def get_event(package_id: str) -> dict:
    """組出原函式應該送給打包服務的 get_package 事件"""
    return {"op": "get_package", "package_id": package_id}


def worker_event(package_id: str, job_id: str, indices: list[int] | None) -> dict:
    """組出 package worker 的 Lambda 事件：打包服務派送新打包時的 payload"""
    return {
        "_async_worker": True,
        "_worker_type": "package",
        "package_id": package_id,
        "job_id": job_id,
        "indices": indices,
    }


def register_fixed_result(backend: Backend, result: Any):
    """讓打包服務在 Lambda 替身上改成固定回傳指定的結果，不再執行真正的打包服務入口"""
    backend.lambda_client.register(PACKAGER_FUNCTION_NAME, lambda event: result)


def sync_calls_to(backend: Backend, function_name: str) -> list[SyncInvocation]:
    """列出 Lambda 替身收到的同步呼叫裡，呼叫指定函式的那幾次，依發生順序排列

    打包服務處理 request_package 時，會再同步呼叫任務服務：同步呼叫的清單裡同時有「原函式 → 打包服務」
    與「打包服務 → 任務服務」兩段，所以要看某一段的呼叫次數，一定要先依函式名稱篩選。
    """
    return [call for call in backend.lambda_client.sync_invocations if call.function_name == function_name]


class ForwardingTestCase(unittest.TestCase):
    """轉呼叫測試共用的檢查：同步呼叫只有一次、原函式沒有碰 S3 也沒有派送 worker"""

    def assert_single_call(self, backend: Backend, event: dict, *, job_service_calls: int = 0):
        """檢查原函式只以同步呼叫送出一次事件，對象是打包服務，內容就是 event

        只數呼叫打包服務的那一段；真正的打包服務再去呼叫任務服務是另一段，次數另外用 job_service_calls 指定。
        預設是 0：打包服務被換成固定結果的處理函式，或在讀任務之前就回應（例如 indices 不合法）時，
        任務服務一次都不該被呼叫，所以預設值仍然保留「整條呼叫鏈只有這一次呼叫」的嚴格程度。

        Args:
            backend (Backend): 已接上替身的後端
            event (dict): 原函式應該送給打包服務的事件
            job_service_calls (int): 打包服務應該呼叫任務服務幾次，只能用關鍵字傳入，預設是 0
        """
        calls = sync_calls_to(backend, PACKAGER_FUNCTION_NAME)
        self.assertEqual(len(calls), 1)
        self.assertEqual(calls[0].payload, event)
        self.assertEqual(len(sync_calls_to(backend, JOB_SERVICE_FUNCTION_NAME)), job_service_calls)

    def assert_photo_function_alone(self, backend: Backend):
        """檢查沒有任何 S3 呼叫，也沒有任何 Event 呼叫

        打包服務的結果是固定的，它不會讀寫 S3 也不會派送 worker，所以這裡沒有呼叫，就代表原函式自己沒有碰 S3，
        也沒有派送 worker。
        """
        self.assertEqual(backend.s3.calls, [])
        self.assertEqual(backend.lambda_client.invocations, [])

    def assert_no_service_call(self, backend: Backend):
        """檢查原函式沒有呼叫打包服務：同步呼叫的清單是空的，S3 與 Event 也都沒有呼叫"""
        self.assertEqual(backend.lambda_client.sync_invocations, [])
        self.assert_photo_function_alone(backend)


@dataclass(frozen=True)
class ResponseCase:
    """範例表「Responses built from packaging service results」的一列"""

    # 子測試名稱
    name: str
    # 送給 /api/photos 的請求內容
    request: dict
    # 原函式應該送給打包服務的事件
    event: dict
    # 打包服務回傳的結果；None 代表呼叫被 Lambda 拒絕（打包服務沒有並行名額）
    service_result: dict | None
    # 預期的 HTTP 狀態碼
    http_status: int
    # 預期的回應本文：欄位剛好是範例表列出的欄位，值來自打包服務的結果
    body: dict


# 範例表「Responses built from packaging service results」的全部十三列，順序與 spec 相同；
# 錯誤訊息刻意各不相同，確認回應裡的 error 是打包服務給的訊息，不是原函式自己寫死的；
# unavailable 那一列的訊息和被節流那一列相同，因為這兩種情況的 spec 都是同一句，使用者看到的是同一種忙碌回應
RESPONSE_CASES = (
    ResponseCase(
        name="package_new_processing",
        request=package_body(),
        event=request_event(REQUEST_JOB_ID),
        service_result=request_package_result(PROCESSING_PACKAGE, cached=False),
        http_status=202,
        body={"package_id": PACKAGE_ID, "status": "processing"},
    ),
    ResponseCase(
        name="package_cached_completed",
        request=package_body(),
        event=request_event(REQUEST_JOB_ID),
        service_result=request_package_result(COMPLETED_PACKAGE, cached=True),
        http_status=200,
        body={
            "package_id": PACKAGE_ID,
            "status": "completed",
            "download_url": DOWNLOAD_URL,
            "file_count": FILE_COUNT,
            "file_size": FILE_SIZE,
        },
    ),
    ResponseCase(
        name="package_invalid",
        request=package_body(),
        event=request_event(REQUEST_JOB_ID),
        service_result=error_result("invalid", "訊息：照片選擇不合法"),
        http_status=400,
        body={"error": "訊息：照片選擇不合法"},
    ),
    ResponseCase(
        name="package_not_found",
        request=package_body(),
        event=request_event(REQUEST_JOB_ID),
        service_result=error_result("not_found", "訊息：找不到任務"),
        http_status=404,
        body={"error": "訊息：找不到任務"},
    ),
    ResponseCase(
        name="package_not_ready",
        request=package_body(),
        event=request_event(REQUEST_JOB_ID),
        service_result=error_result("not_ready", "訊息：任務還沒好"),
        http_status=409,
        body={"error": "訊息：任務還沒好"},
    ),
    ResponseCase(
        name="package_malformed",
        request=package_body(),
        event=request_event(REQUEST_JOB_ID),
        service_result=error_result("malformed", "訊息：任務資料壞了"),
        http_status=500,
        body={"error": "訊息：任務資料壞了"},
    ),
    ResponseCase(
        name="package_unavailable",
        request=package_body(),
        event=request_event(REQUEST_JOB_ID),
        service_result=error_result("unavailable", BUSY_MESSAGE, retryable=True),
        http_status=503,
        body={"error": BUSY_MESSAGE},
    ),
    ResponseCase(
        name="package_throttled",
        request=package_body(),
        event=request_event(REQUEST_JOB_ID),
        service_result=None,
        http_status=503,
        body={"error": BUSY_MESSAGE},
    ),
    ResponseCase(
        name="package_status_processing",
        request=status_body(),
        event=get_event(PACKAGE_ID),
        service_result=get_package_result(PROCESSING_PACKAGE),
        http_status=200,
        body={"package_id": PACKAGE_ID, "status": "processing"},
    ),
    ResponseCase(
        name="package_status_completed",
        request=status_body(),
        event=get_event(PACKAGE_ID),
        service_result=get_package_result(COMPLETED_PACKAGE),
        http_status=200,
        body={
            "package_id": PACKAGE_ID,
            "status": "completed",
            "download_url": DOWNLOAD_URL,
            "file_count": FILE_COUNT,
            "file_size": FILE_SIZE,
        },
    ),
    ResponseCase(
        name="package_status_failed",
        request=status_body(),
        event=get_event(PACKAGE_ID),
        service_result=get_package_result(FAILED_PACKAGE),
        http_status=500,
        body={"package_id": PACKAGE_ID, "status": "failed", "error": PACKAGE_FAILURE_MESSAGE},
    ),
    ResponseCase(
        name="package_status_not_found",
        request=status_body(),
        event=get_event(PACKAGE_ID),
        service_result=error_result("not_found", "訊息：找不到打包"),
        http_status=404,
        body={"error": "訊息：找不到打包"},
    ),
    ResponseCase(
        name="package_status_throttled",
        request=status_body(),
        event=get_event(PACKAGE_ID),
        service_result=None,
        http_status=503,
        body={"error": BUSY_MESSAGE},
    ),
)

# 兩個 action 的請求：每一種呼叫失敗與結果形狀不對的情況，兩個 action 的行為都要一樣
ACTION_REQUESTS = (
    ("package", package_body()),
    ("package_status", status_body()),
)


class ResponseMappingTest(ForwardingTestCase):
    """打包服務的結果轉成 HTTP 回應（spec 的 Example：Responses built from packaging service results）"""

    # spectra-scenario: backend-image-packaging / Keep the package responses after the split
    # spectra-scenario: backend-image-packaging / Keep the package responses after the split / Responses built from packaging service results
    def test_build_the_response_from_the_packaging_service_result(self):
        """範例表的每一列：狀態碼與回應欄位依表而定，欄位值來自打包服務的結果，只同步呼叫一次，原函式沒有碰 S3"""
        for case in RESPONSE_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                if case.service_result is None:
                    backend.lambda_client.throttle_next_call()
                else:
                    register_fixed_result(backend, case.service_result)

                response = backend.request(case.request)

                self.assertEqual(response["statusCode"], case.http_status)
                self.assertEqual(response_body(response), case.body)
                self.assert_single_call(backend, case.event)
                self.assert_photo_function_alone(backend)
                if case.service_result is None:
                    self.assertEqual(backend.lambda_client.sync_invocations[0].outcome, SYNC_THROTTLED)

    # spectra-scenario: backend-image-packaging / Keep the package responses after the split
    # spectra-scenario: backend-image-packaging / Keep the package responses after the split / Responses built from packaging service results
    def test_map_each_error_code_the_same_way_for_both_actions(self):
        """五個錯誤代號對應的狀態碼固定：不論是 package 還是 package_status，回應本文都只有打包服務給的 error

        unavailable 目前只有 request_package 會回，但對應表是兩個 action 共用的，所以兩個 action 都驗證；
        只有 unavailable 的 retryable 是 True，原函式不看這個欄位，狀態碼只由錯誤代號決定。
        """
        expected_status_codes = {
            "invalid": 400,
            "not_found": 404,
            "not_ready": 409,
            "malformed": 500,
            "unavailable": 503,
        }
        for action_name, request in ACTION_REQUESTS:
            for code, http_status in expected_status_codes.items():
                with self.subTest(action=action_name, code=code):
                    backend = install_backend_fakes(self)
                    register_fixed_result(backend, error_result(code, f"訊息：{code}", retryable=code == "unavailable"))

                    response = backend.request(request)

                    self.assertEqual(response["statusCode"], http_status)
                    self.assertEqual(response_body(response), {"error": f"訊息：{code}"})
                    self.assertEqual(len(backend.lambda_client.sync_invocations), 1)
                    self.assert_photo_function_alone(backend)

    def test_every_error_code_except_bad_request_has_a_status_code(self):
        """防止新增錯誤代號卻忘了對應狀態碼：除了 bad_request，每個 PackagerErrorCode 都要在對照表裡

        bad_request 是服務錯誤，不轉成 HTTP 回應，所以不在表裡；新增代號時，這條測試會提醒要補上狀態碼。
        """
        self.assertEqual(
            set(PACKAGE_ERROR_STATUS_CODES),
            set(PackagerErrorCode) - {PackagerErrorCode.BAD_REQUEST},
            "新增錯誤代號時，要在 PACKAGE_ERROR_STATUS_CODES 補上對應的狀態碼（bad_request 除外）",
        )

    # spectra-scenario: backend-image-packaging / Keep the package responses after the split
    # spectra-scenario: backend-image-packaging / Keep the package responses after the split / Responses built from packaging service results
    def test_ignore_package_fields_that_the_response_does_not_carry(self):
        """處理中的打包內容帶著六個欄位，但回應只放 package_id 與 status；failed 以外的狀態不會洩漏 error 欄位"""
        backend = install_backend_fakes(self)
        package = package_content(PACKAGE_ID, "processing", DOWNLOAD_URL, FILE_COUNT, FILE_SIZE, "不該出現的錯誤")
        register_fixed_result(backend, get_package_result(package))

        response = backend.request(status_body())

        self.assertEqual(response["statusCode"], 200)
        self.assertEqual(response_body(response), {"package_id": PACKAGE_ID, "status": "processing"})


# 識別碼被原函式擋下的請求，順序與範例表「Identifiers rejected by the photo function」相同
REJECTED_IDENTIFIER_CASES = (
    ("package_missing_job_id", {"action": "package"}, MISSING_JOB_ID_MESSAGE),
    ("package_empty_job_id", {"action": "package", "job_id": ""}, MISSING_JOB_ID_MESSAGE),
    ("package_numeric_job_id", {"action": "package", "job_id": 42}, MISSING_JOB_ID_MESSAGE),
    ("package_status_missing_package_id", {"action": "package_status"}, MISSING_PACKAGE_ID_MESSAGE),
    ("package_status_list_package_id", {"action": "package_status", "package_id": ["p1"]}, MISSING_PACKAGE_ID_MESSAGE),
)

# 補充：其他不是非空字串的識別碼，null、布林值、物件、清單與 0 都一樣被擋下
EXTRA_REJECTED_IDENTIFIER_CASES = (
    ("package_null_job_id", {"action": "package", "job_id": None}, MISSING_JOB_ID_MESSAGE),
    ("package_true_job_id", {"action": "package", "job_id": True}, MISSING_JOB_ID_MESSAGE),
    ("package_object_job_id", {"action": "package", "job_id": {"id": JOB_ID}}, MISSING_JOB_ID_MESSAGE),
    ("package_list_job_id", {"action": "package", "job_id": [JOB_ID]}, MISSING_JOB_ID_MESSAGE),
    ("package_zero_job_id", {"action": "package", "job_id": 0}, MISSING_JOB_ID_MESSAGE),
    ("package_status_empty_package_id", {"action": "package_status", "package_id": ""}, MISSING_PACKAGE_ID_MESSAGE),
    ("package_status_null_package_id", {"action": "package_status", "package_id": None}, MISSING_PACKAGE_ID_MESSAGE),
    ("package_status_numeric_package_id", {"action": "package_status", "package_id": 7}, MISSING_PACKAGE_ID_MESSAGE),
    ("package_status_false_package_id", {"action": "package_status", "package_id": False}, MISSING_PACKAGE_ID_MESSAGE),
    ("package_status_object_package_id", {"action": "package_status", "package_id": {}}, MISSING_PACKAGE_ID_MESSAGE),
)


class IdentifierCheckTest(ForwardingTestCase):
    """識別碼缺少、是空字串或不是字串時，原函式自己回 HTTP 400，不呼叫打包服務"""

    def assert_rejected(self, request: dict, message: str):
        """檢查請求回 HTTP 400 與指定訊息，而且打包服務沒有被呼叫、S3 沒有任何呼叫"""
        backend = install_backend_fakes(self)
        backend.s3.seed_json(job_key(JOB_ID), completed_job_document())

        response = backend.request(request)

        self.assertEqual(response["statusCode"], 400)
        self.assertEqual(response_body(response), {"error": message})
        self.assert_no_service_call(backend)

    # spectra-scenario: backend-image-packaging / Reject a missing identifier before calling the packaging service
    # spectra-scenario: backend-image-packaging / Reject a missing identifier before calling the packaging service / Identifiers rejected by the photo function
    def test_reject_the_identifiers_in_the_spec_before_calling_the_packaging_service(self):
        """範例表的每一列：回 HTTP 400 與表列的訊息，同步呼叫的清單是空的，S3 也沒有任何呼叫"""
        for case_name, request, message in REJECTED_IDENTIFIER_CASES:
            with self.subTest(case_name=case_name):
                self.assert_rejected(request, message)

    # spectra-scenario: backend-image-packaging / Reject a missing identifier before calling the packaging service
    # spectra-scenario: backend-image-packaging / Reject a missing identifier before calling the packaging service / Identifiers rejected by the photo function
    def test_reject_other_identifiers_that_are_not_non_empty_strings(self):
        """null、布林值、物件、清單、0 與空字串這類不是非空字串的識別碼，同樣在原函式回 HTTP 400"""
        for case_name, request, message in EXTRA_REJECTED_IDENTIFIER_CASES:
            with self.subTest(case_name=case_name):
                self.assert_rejected(request, message)

    def test_check_the_identifier_before_the_function_name(self):
        """識別碼檢查在讀函式名稱之前：PACKAGER_FUNCTION_NAME 沒設定時，缺識別碼的請求仍回 HTTP 400"""
        backend = install_backend_fakes(self)

        with mock.patch.dict(os.environ):
            os.environ.pop("PACKAGER_FUNCTION_NAME", None)
            response = backend.request({"action": "package"})

        self.assertEqual(response["statusCode"], 400)
        self.assertEqual(response_body(response), {"error": MISSING_JOB_ID_MESSAGE})
        self.assert_no_service_call(backend)


class FakeReadTimeoutError(Exception):
    """測試用的讀取逾時：代替 botocore 的 ReadTimeoutError，原函式不該攔截它"""


def raise_in_packaging_service(backend: Backend):
    """讓打包服務的處理函式拋出例外：Lambda 替身會把它變成帶 FunctionError 的回應"""

    def handler(event):
        raise RuntimeError("打包服務壞了")

    backend.lambda_client.register(PACKAGER_FUNCTION_NAME, handler)


def respond_with_json_array(backend: Backend):
    """讓下一次呼叫回傳 JSON 陣列：內容是合法的 JSON，但不是物件"""
    backend.lambda_client.respond_to_next_call_with(b"[]")


def respond_with_plain_text(backend: Backend):
    """讓下一次呼叫回傳不是 JSON 的文字"""
    backend.lambda_client.respond_to_next_call_with(b"not json")


def respond_with_json_null(backend: Backend):
    """讓下一次呼叫回傳 JSON 的 null：例如打包服務的處理函式忘了回傳值"""
    backend.lambda_client.respond_to_next_call_with(b"null")


def answer_bad_request(backend: Backend):
    """讓打包服務回報 bad_request：內部請求無法辨識，原函式要當成服務錯誤"""
    register_fixed_result(backend, error_result("bad_request", BAD_REQUEST_MESSAGE))


# 範例表「Failed packaging service calls」裡以未處理的錯誤結束的三列（被節流那一列回 HTTP 503，另外測試），
# 加上兩種不是 JSON 物件的內容；每一列是子測試名稱與安排這種失敗的函式
UNHANDLED_FAILURE_CASES = (
    ("function_error", raise_in_packaging_service),
    ("payload_is_a_json_array", respond_with_json_array),
    ("payload_is_plain_text", respond_with_plain_text),
    ("payload_is_json_null", respond_with_json_null),
    ("bad_request_code", answer_bad_request),
)


class FailedServiceCallTest(ForwardingTestCase):
    """打包服務的呼叫失敗（spec 的 Example：Failed packaging service calls）：只呼叫一次，不重試"""

    # spectra-scenario: backend-image-packaging / Fail without retry when the packaging service call fails
    # spectra-scenario: backend-image-packaging / Fail without retry when the packaging service call fails / Failed packaging service calls
    def test_answer_503_when_the_packaging_service_is_throttled(self):
        """打包服務沒有並行名額、呼叫被拒絕：回 HTTP 503 與忙碌訊息；只嘗試一次，沒有重試，也沒有碰 S3"""
        for action_name, request in ACTION_REQUESTS:
            with self.subTest(action=action_name):
                backend = install_backend_fakes(self)
                backend.lambda_client.throttle_next_call()

                response = backend.request(request)

                self.assertEqual(response["statusCode"], 503)
                self.assertEqual(response_body(response), {"error": BUSY_MESSAGE})
                self.assertEqual(len(backend.lambda_client.sync_invocations), 1)
                self.assertEqual(backend.lambda_client.sync_invocations[0].outcome, SYNC_THROTTLED)
                self.assert_photo_function_alone(backend)

    # spectra-scenario: backend-image-packaging / Fail without retry when the packaging service call fails
    # spectra-scenario: backend-image-packaging / Fail without retry when the packaging service call fails / Failed packaging service calls
    def test_end_with_an_unhandled_error_when_the_call_fails(self):
        """函式錯誤、內容不是 JSON 物件、bad_request：原函式拋出 ServiceInvocationError（API 回 500），只嘗試一次"""
        for case_name, arrange in UNHANDLED_FAILURE_CASES:
            for action_name, request in ACTION_REQUESTS:
                with self.subTest(case_name=case_name, action=action_name):
                    backend = install_backend_fakes(self)
                    arrange(backend)

                    with self.assertRaises(workers.ServiceInvocationError):
                        backend.request(request)

                    self.assertEqual(len(backend.lambda_client.sync_invocations), 1)
                    self.assert_photo_function_alone(backend)

    # spectra-scenario: backend-image-packaging / Fail without retry when the packaging service call fails
    # spectra-scenario: backend-image-packaging / Fail without retry when the packaging service call fails / Failed packaging service calls
    def test_report_the_function_error_of_the_packaging_service(self):
        """打包服務的處理函式拋出例外時，Lambda 替身回 FunctionError，例外訊息帶著函式名稱與錯誤內容，方便查日誌"""
        backend = install_backend_fakes(self)
        raise_in_packaging_service(backend)

        with self.assertRaises(workers.ServiceInvocationError) as raised:
            backend.request(package_body())

        self.assertIn(PACKAGER_FUNCTION_NAME, str(raised.exception))
        self.assertIn("打包服務壞了", str(raised.exception))
        call = backend.lambda_client.sync_invocations[0]
        self.assertEqual(call.outcome, SYNC_FUNCTION_ERROR)
        self.assertIsInstance(call.error, RuntimeError)

    # spectra-scenario: backend-image-packaging / Fail without retry when the packaging service call fails
    # spectra-scenario: backend-image-packaging / Fail without retry when the packaging service call fails / Failed packaging service calls
    def test_name_the_code_when_the_error_code_is_not_known(self):
        """打包服務回報的錯誤代號不在對應表裡（包括 bad_request）：例外訊息帶著代號，方便查日誌

        unavailable 已經在對應表裡（HTTP 503），不再算不認得的代號。
        """
        for code in ("bad_request", "internal"):
            with self.subTest(code=code):
                backend = install_backend_fakes(self)
                register_fixed_result(backend, error_result(code, BAD_REQUEST_MESSAGE))

                with self.assertRaises(workers.ServiceInvocationError) as raised:
                    backend.request(package_body())

                self.assertIn(code, str(raised.exception))

    def test_do_not_catch_other_errors_from_the_lambda_client(self):
        """節流以外的 AWS 錯誤（例如讀取逾時）不攔截，原樣往外拋；Lambda client 只被呼叫一次，沒有重試"""
        backend = install_backend_fakes(self)
        # 處理函式的例外會被替身包成 FunctionError，所以直接讓 Lambda client 的 invoke 拋出逾時，模擬 client 自己出錯
        invoke = mock.Mock(side_effect=FakeReadTimeoutError("等不到回應"))
        self.enterContext(mock.patch.object(backend.lambda_client, "invoke", new=invoke))

        with self.assertRaises(FakeReadTimeoutError):
            backend.request(package_body())

        invoke.assert_called_once()
        self.assert_photo_function_alone(backend)


# 兩個 action 都適用的錯誤結果形狀：ok 不是布林、成功結果的 package 不對，以及失敗結果的 error 不對；
# 每一列是子測試名稱與打包服務回傳的結果
SHAPE_ERROR_RESULTS = (
    ("ok_missing", without(request_package_result(PROCESSING_PACKAGE, cached=False), "ok")),
    ("ok_is_a_string", with_value(request_package_result(PROCESSING_PACKAGE, cached=False), "ok", "true")),
    ("ok_is_a_number", with_value(request_package_result(PROCESSING_PACKAGE, cached=False), "ok", 1)),
    ("ok_is_null", with_value(request_package_result(PROCESSING_PACKAGE, cached=False), "ok", None)),
    ("package_missing", {"ok": True, "cached": False}),
    ("package_is_null", {"ok": True, "cached": False, "package": None}),
    ("package_is_a_list", {"ok": True, "cached": False, "package": [PROCESSING_PACKAGE]}),
    ("package_is_a_string", {"ok": True, "cached": False, "package": PACKAGE_ID}),
    ("package_id_missing", request_package_result(without(PROCESSING_PACKAGE, "package_id"), cached=False)),
    ("package_id_is_a_number", request_package_result(with_value(PROCESSING_PACKAGE, "package_id", 7), cached=False)),
    ("status_missing", request_package_result(without(PROCESSING_PACKAGE, "status"), cached=False)),
    ("status_is_null", request_package_result(with_value(PROCESSING_PACKAGE, "status", None), cached=False)),
    ("error_missing", {"ok": False}),
    ("error_is_null", {"ok": False, "error": None}),
    ("error_is_a_string", {"ok": False, "error": "not_found"}),
    ("error_is_a_list", {"ok": False, "error": [{"code": "not_found", "message": "訊息"}]}),
    ("code_missing", {"ok": False, "error": {"message": "訊息", "retryable": False}}),
    ("code_is_null", {"ok": False, "error": {"code": None, "message": "訊息", "retryable": False}}),
    ("code_is_a_number", {"ok": False, "error": {"code": 404, "message": "訊息", "retryable": False}}),
    ("code_is_a_list", {"ok": False, "error": {"code": ["not_found"], "message": "訊息", "retryable": False}}),
    ("message_missing", {"ok": False, "error": {"code": "not_found", "retryable": False}}),
    ("message_is_null", {"ok": False, "error": {"code": "not_found", "message": None, "retryable": False}}),
    ("message_is_a_number", {"ok": False, "error": {"code": "not_found", "message": 404, "retryable": False}}),
    ("code_in_other_case", error_result("NOT_FOUND", "訊息")),
    ("code_is_empty", error_result("", "訊息")),
    ("code_is_unknown", error_result("conflict", "訊息")),
)

# 只有 package（request_package）才有的結果形狀錯誤：cached 缺少或不是布林；
# 不能把缺少的 cached 當成 False 而回 202，也不能把字串或數字當成真假值
CACHED_ERROR_RESULTS = (
    ("cached_missing", without(request_package_result(PROCESSING_PACKAGE, cached=False), "cached")),
    ("cached_is_null", request_package_result(PROCESSING_PACKAGE, cached=None)),
    ("cached_is_a_string", request_package_result(PROCESSING_PACKAGE, cached="true")),
    ("cached_is_a_number", request_package_result(PROCESSING_PACKAGE, cached=1)),
)

# 已完成的打包內容缺少回應要用的欄位：快取命中（cached 為 true）與 get_package 的 completed，
# 回應都要帶下載網址、檔案數與大小；每一列是子測試名稱與缺少欄位後的打包內容
INCOMPLETE_COMPLETED_PACKAGES = (
    ("completed_without_download_url", without(COMPLETED_PACKAGE, "download_url")),
    ("completed_without_file_count", without(COMPLETED_PACKAGE, "file_count")),
    ("completed_without_file_size", without(COMPLETED_PACKAGE, "file_size")),
)


class ResultShapeTest(ForwardingTestCase):
    """打包服務回傳的結果形狀不對時，原函式明確失敗（拋出 ServiceInvocationError），不默默回 200"""

    def assert_unhandled_error(self, request: dict, result: Any):
        """檢查打包服務回傳這個結果時，原函式拋出 ServiceInvocationError，而且只呼叫了一次"""
        backend = install_backend_fakes(self)
        register_fixed_result(backend, result)

        with self.assertRaises(workers.ServiceInvocationError):
            backend.request(request)

        self.assertEqual(len(backend.lambda_client.sync_invocations), 1)
        self.assert_photo_function_alone(backend)

    def test_fail_when_the_result_has_the_wrong_shape(self):
        """ok 不是布林、成功卻沒有 package、error 不是物件、代號不認得等，兩個 action 都拋出 ServiceInvocationError"""
        for case_name, result in SHAPE_ERROR_RESULTS:
            for action_name, request in ACTION_REQUESTS:
                with self.subTest(case_name=case_name, action=action_name):
                    self.assert_unhandled_error(request, result)

    def test_fail_when_cached_is_not_a_boolean(self):
        """package 的成功結果缺少 cached 或 cached 不是布林：拋出 ServiceInvocationError，不猜成 202 或 200"""
        for case_name, result in CACHED_ERROR_RESULTS:
            with self.subTest(case_name=case_name):
                self.assert_unhandled_error(package_body(), result)

    def test_fail_when_a_completed_package_lacks_the_download_fields(self):
        """回應要帶下載網址、檔案數與大小時，打包內容缺少任一欄位都拋出 ServiceInvocationError，不回缺欄位的 200"""
        for case_name, package in INCOMPLETE_COMPLETED_PACKAGES:
            with self.subTest(case_name=case_name, action="package_status"):
                self.assert_unhandled_error(status_body(), get_package_result(package))
            with self.subTest(case_name=case_name, action="package"):
                self.assert_unhandled_error(package_body(), request_package_result(package, cached=True))

    def test_fail_when_a_failed_package_lacks_the_error(self):
        """get_package 的 failed 打包內容沒有 error 欄位：拋出 ServiceInvocationError，不回缺 error 的 500"""
        self.assert_unhandled_error(status_body(), get_package_result(without(FAILED_PACKAGE, "error")))

    def test_ignore_missing_download_fields_when_the_response_does_not_need_them(self):
        """新建立的打包（cached 為 false）與處理中的狀態只需要 package_id 與 status，其他欄位缺少也照常回應"""
        minimal = {"package_id": PACKAGE_ID, "status": "processing"}
        cases = (
            ("package", package_body(), request_package_result(minimal, cached=False), 202),
            ("package_status", status_body(), get_package_result(minimal), 200),
        )
        for action_name, request, result, http_status in cases:
            with self.subTest(action=action_name):
                backend = install_backend_fakes(self)
                register_fixed_result(backend, result)

                response = backend.request(request)

                self.assertEqual(response["statusCode"], http_status)
                self.assertEqual(response_body(response), minimal)


# 請求帶的 indices 與原函式應該轉交的內容：JSON 值原樣轉交，沒帶或是 null 時送出 None，不合法的內容也不改寫
FORWARDED_INDICES_CASES = (
    ("missing", package_body(), None),
    ("null", package_body(indices=None), None),
    ("list", package_body(indices=[0, 2]), [0, 2]),
    ("empty_list", package_body(indices=[]), []),
    ("reversed_list", package_body(indices=[2, 0]), [2, 0]),
    ("negative_and_out_of_range", package_body(indices=[-1, 99]), [-1, 99]),
    ("comma_separated_string", package_body(indices="0,2"), "0,2"),
    ("string_element", package_body(indices=[0, "2"]), [0, "2"]),
    ("boolean_element", package_body(indices=[True]), [True]),
    ("float_element", package_body(indices=[0, 2.0]), [0, 2.0]),
    ("bare_integer", package_body(indices=2), 2),
    ("object", package_body(indices={"0": 1}), {"0": 1}),
)

# 不合法的 indices：交給打包服務的規則判斷，打包服務回 invalid，原函式轉成 HTTP 400
INVALID_INDICES_CASES = (
    ("comma_separated_string", "0,2"),
    ("string_element", [0, "2"]),
    ("boolean_element", [True]),
    ("float_element", [0, 2.0]),
    ("bare_integer", 2),
    ("object", {"0": 1}),
)


class ForwardedEventTest(ForwardingTestCase):
    """原函式送給打包服務的事件：op、識別碼與 indices 的內容，以及函式名稱的來源"""

    def test_send_the_request_package_event_with_the_indices_unchanged(self):
        """request_package 事件帶任務 ID 與原樣的 indices；請求沒帶或帶 null 時是 None，不合法的內容也不改寫"""
        for case_name, request, expected_indices in FORWARDED_INDICES_CASES:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                register_fixed_result(backend, request_package_result(PROCESSING_PACKAGE, cached=False))

                response = backend.request(request)

                self.assertEqual(response["statusCode"], 202)
                self.assert_single_call(backend, request_event(REQUEST_JOB_ID, expected_indices))
                self.assertEqual(backend.lambda_client.sync_invocations[0].outcome, SYNC_RETURNED)

    def test_send_the_get_package_event_with_the_package_id(self):
        """get_package 事件只帶 op 與打包 ID，不夾帶其他欄位"""
        backend = install_backend_fakes(self)
        register_fixed_result(backend, get_package_result(PROCESSING_PACKAGE))

        response = backend.request(status_body("package-xyz"))

        self.assertEqual(response["statusCode"], 200)
        self.assert_single_call(backend, {"op": "get_package", "package_id": "package-xyz"})

    def test_let_the_packaging_service_reject_invalid_indices(self):
        """不合法的 indices 原樣轉交，由真正的打包服務回 invalid：原函式回 HTTP 400，打包服務沒有讀任何 S3 物件

        打包服務先驗證 indices 才讀任務，所以任務服務一次都沒有被呼叫（assert_single_call 預設檢查這一點）。
        """
        for case_name, indices in INVALID_INDICES_CASES:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                backend.s3.seed_json(job_key(JOB_ID), completed_job_document())

                response = backend.request(package_body(JOB_ID, indices=indices))

                self.assertEqual(response["statusCode"], 400)
                self.assertEqual(response_body(response), {"error": INVALID_INDICES_MESSAGE})
                self.assert_single_call(backend, request_event(JOB_ID, indices))
                self.assertEqual(sync_calls_to(backend, PACKAGER_FUNCTION_NAME)[0].outcome, SYNC_RETURNED)
                self.assertEqual(backend.s3.calls, [])
                self.assertEqual(backend.lambda_client.invocations, [])

    def test_read_the_function_name_on_every_call(self):
        """函式名稱每次呼叫時才從 PACKAGER_FUNCTION_NAME 讀：換成另一個登記過的名稱，下一次請求就送給它"""
        backend = install_backend_fakes(self)
        register_fixed_result(backend, request_package_result(PROCESSING_PACKAGE, cached=False))
        backend.lambda_client.register("other-packager", lambda event: request_package_result(COMPLETED_PACKAGE, True))

        first = backend.request(package_body())
        with mock.patch.dict(os.environ, {"PACKAGER_FUNCTION_NAME": "other-packager"}):
            second = backend.request(package_body())

        self.assertEqual(first["statusCode"], 202)
        self.assertEqual(second["statusCode"], 200)
        names = [call.function_name for call in backend.lambda_client.sync_invocations]
        self.assertEqual(names, [PACKAGER_FUNCTION_NAME, "other-packager"])


class FunctionNameTest(ForwardingTestCase):
    """PACKAGER_FUNCTION_NAME 沒設定（或是空字串）時，原函式拋出 RuntimeError，不呼叫 Lambda"""

    def test_fail_without_calling_lambda_when_the_function_name_is_not_set(self):
        """環境變數沒設定或是空字串：兩個 action 都拋出 RuntimeError，連 Lambda client 都沒有建立，沒有任何同步呼叫"""
        for case_name, value in (("unset", None), ("empty", "")):
            for action_name, request in ACTION_REQUESTS:
                with self.subTest(case_name=case_name, action=action_name):
                    backend = install_backend_fakes(self)

                    with mock.patch.dict(os.environ):
                        if value is None:
                            os.environ.pop("PACKAGER_FUNCTION_NAME", None)
                        else:
                            os.environ["PACKAGER_FUNCTION_NAME"] = value
                        with self.assertRaisesRegex(RuntimeError, "PACKAGER_FUNCTION_NAME 未設定"):
                            backend.request(request)

                    self.assert_no_service_call(backend)
                    self.assertEqual(backend.aws.requested_services, [])


class DispatchTest(ForwardingTestCase):
    """新打包的 worker 由打包服務派送，原函式沒有任何 Event 呼叫"""

    # spectra-scenario: backend-image-packaging / Dispatch the package worker from a new package request
    def test_dispatch_the_package_worker_from_a_new_package_request(self):
        """已存完成任務、沒有快取：原函式同步呼叫打包服務一次，打包服務以自己的 ARN 非同步呼叫一次，原函式沒有 Event

        打包服務判斷任務能不能打包時，會再同步呼叫任務服務一次；那一段不算在原函式的呼叫裡，所以只數呼叫打包服務的次數。
        """
        backend = install_backend_fakes(self)
        backend.s3.seed_json(job_key(JOB_ID), completed_job_document())

        response = backend.request({"action": "package", "job_id": JOB_ID, "indices": [0]})

        self.assertEqual(response["statusCode"], 202)
        package_id = response_body(response)["package_id"]
        self.assertEqual(response_body(response), {"package_id": package_id, "status": "processing"})
        # 原函式以 RequestResponse 呼叫打包服務一次；打包服務處理 request_package 時，再呼叫任務服務一次確認任務可以打包
        self.assert_single_call(backend, request_event(JOB_ID, [0]), job_service_calls=1)
        sync_call = sync_calls_to(backend, PACKAGER_FUNCTION_NAME)[0]
        self.assertEqual(sync_call.outcome, SYNC_RETURNED)
        # 唯一的 Event 呼叫是打包服務以它自己的 ARN 派送的 package worker；原函式的 ARN 沒有任何 Event 呼叫
        invocations = backend.lambda_client.invocations
        self.assertEqual(len(invocations), 1)
        self.assertEqual(invocations[0].function_name, PACKAGER_FUNCTION_ARN)
        self.assertEqual(invocations[0].invocation_type, "Event")
        self.assertEqual(invocations[0].payload, worker_event(package_id, JOB_ID, [0]))
        # 這個 Event 呼叫發生在同步呼叫之內：是打包服務處理 request_package 時派送的
        self.assertGreater(invocations[0].sequence, sync_call.sequence)


# 忽略 worker 事件時印出的那一行紀錄，event 欄位的固定值
IGNORED_LOG_EVENT = "worker_event_ignored"

# 原函式不負責的 worker 事件：範例表「Ignored worker events」原函式的兩列（不認得的類型、package），
# 加上兩個補充（類型不是字串、_async_worker 是 False）；
# 每一列是子測試名稱、交給入口的事件，以及預期紀錄裡 event 以外的欄位，
# 原函式只執行 photos，所以 accepted_types 都是 ["photos"]。
# package 那一列的打包 worker 是打包服務函式的工作：同一個行程裡 packager_app 已經註冊了 package worker，
# 原函式仍要忽略它，所以靠的是原函式自己負責的類型清單，不是「剛好沒人註冊」；
# 這一列的紀錄同時帶 job_id 與 package_id，類型不是字串的那一列 worker_type 是 None（紀錄裡是 null）
IGNORED_PHOTO_EVENTS = (
    (
        "unknown_type",
        {"_async_worker": True, "_worker_type": "thumbnail", "job_id": "abc"},
        {"reason": "not_accepted", "worker_type": "thumbnail", "accepted_types": ["photos"], "job_id": "abc"},
    ),
    (
        "package_type",
        worker_event(IGNORED_PACKAGE_ID, JOB_ID, None),
        {
            "reason": "not_accepted",
            "worker_type": "package",
            "accepted_types": ["photos"],
            "job_id": JOB_ID,
            "package_id": IGNORED_PACKAGE_ID,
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


def ignored_worker_event_logs(output: str) -> list[dict[str, Any]]:
    """從擷取到的標準輸出文字裡，挑出所有 worker_event_ignored 紀錄，解析成 dict 後依印出的順序回傳

    原函式開了 DEBUG_MODE 時會先印一行 [DEBUG] 純文字，這裡只挑能解析成 JSON 而且 event 相符的行，其他行一律略過。
    """
    return [json.loads(line) for line in event_json_lines(output, IGNORED_LOG_EVENT)]


class IgnoredWorkerEventTest(unittest.TestCase):
    """原函式收到不負責的 worker 事件時直接忽略，並印出一行 worker_event_ignored 紀錄"""

    # spectra-scenario: backend-image-packaging / Ignore a worker event that the entry does not run
    # spectra-scenario: backend-image-packaging / Ignore a worker event that the entry does not run / Ignored worker events
    def test_ignore_a_worker_event_that_the_photo_function_does_not_run(self):
        """原函式回傳 None 並印出剛好一行紀錄

        沒有任何 S3 呼叫、沒有任何函式呼叫（同步與非同步都沒有），也沒有擷取或下載圖片。
        事先保存了一份已完成的任務與一份處理中的打包文件，事件結束後兩份都沒有被改動。
        標準輸出裡只有一行 worker_event_ignored 紀錄，整個內容等於 event 欄位加上表裡預期的欄位，
        所以紀錄多出任何欄位、少一個欄位，或是印了零行、兩行，都會失敗。
        """
        for case_name, event, logged_fields in IGNORED_PHOTO_EVENTS:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                package_key = package_state_key(IGNORED_PACKAGE_ID)
                backend.s3.seed_json(job_key(JOB_ID), completed_job_document())
                backend.s3.seed_json(package_key, processing_package_document())

                with contextlib.redirect_stdout(io.StringIO()) as output:
                    result = backend.handle_event_at(Entry.PHOTO, event)

                self.assertIsNone(result)
                self.assertEqual(backend.s3.calls, [])
                self.assertEqual(backend.lambda_client.invocations, [])
                self.assertEqual(backend.lambda_client.sync_invocations, [])
                self.assertEqual(backend.extraction.calls, [])
                self.assertEqual(backend.images.requested_urls, [])
                self.assertEqual(backend.s3.read_json(job_key(JOB_ID)), completed_job_document())
                self.assertEqual(backend.s3.read_json(package_key), processing_package_document())
                expected_log = {"event": IGNORED_LOG_EVENT, **logged_fields}
                self.assertEqual(ignored_worker_event_logs(output.getvalue()), [expected_log])


if __name__ == "__main__":
    unittest.main()
