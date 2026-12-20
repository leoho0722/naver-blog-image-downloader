"""打包期限收斂的測試：驗證 spec backend-image-packaging 的需求「Packages settle to failed after their deadline」

打包服務回答 GET /api/packages/{package_id} 時，讀到處理中、expires_at 是整數而且已到期限的打包，
要先把它存成失敗（錯誤代碼 1004）再回答，只印一行 package_failed；寫入以讀取時的 ETag 條件寫入，
被別人搶先就重讀重判，最多 3 次，3 次都被搶先時回答最後一次讀到的打包，不以錯誤結束。

涵蓋五段：
- 路由層的行為：範例表 package states at the deadline 的 8 列、只印一次、先被 worker 寫入結果、每次寫入都被搶先
  （以 FakeS3 的 before_operation 在收斂的 put_object 送出之前改動保存的文件，讓 ETag 真的改變，條件寫入才會被 S3 拒絕）
- 補充：保留其他欄位、整數秒、重讀時打包不見了、其他 S3 錯誤不被吞掉、不論 DEBUG_MODE 都會印紀錄
- 打包服務內部給打包 worker 重用的兩個私有函式：_deadline_reached 與 _settle_expired_package 的判斷與誤用
- 打包 worker 開始時的認領（需求 Each package runs its worker at most once）：經打包服務入口執行 worker，
  驗證認領欄位在任務服務被呼叫之前寫入、範例表 runs that do not claim 的 5 列、重試的執行留給期限收斂、
  略過的執行不蓋掉前一次的 log、自己的認領已寫入時繼續執行、認領一直被搶先時略過、認領碰到 S3 錯誤時讓 Lambda 重試
- 認領的規則本身：packager.service.claim_package 的判斷順序、收斂被搶先時重讀重判，以及誤用參數時明確失敗

S3 與 Lambda 都是記憶體替身，不會連到真正的 AWS；時間用固定時鐘。
"""

import contextlib
import io
import json
import os
import unittest
import uuid
from dataclasses import dataclass
from types import SimpleNamespace
from typing import Any
from unittest import mock

from botocore.exceptions import ClientError
from flow_fakes import api_request, event_json_lines, freeze_time, lambda_context, response_body
from flow_wiring import (
    JOB_SERVICE_FUNCTION_NAME,
    PACKAGER_FUNCTION_ARN,
    PACKAGER_FUNCTION_NAME,
    Backend,
    Entry,
    install_backend_fakes,
)

from packager import repository, service

# 事先保存的打包 ID（spec 範例使用 p1）
PACKAGE_ID = "p1"
# 事先保存的打包所屬的任務 ID（spec 範例使用 j1）
JOB_ID = "j1"
# 打包文件記的快取鍵，格式與後端產生的相同（16 個小寫十六進位字元）；這支測試不查快取，只是讓文件長得像真的
CACHE_KEY = "0123456789abcdef"
# 打包的建立時間（UTC 秒）：spec 範例的現在時間減 180 秒
CREATED_AT = 1_900_000_000
# spec 範例的現在時間（UTC 秒）：每個測試預設固定在這個時間
DEADLINE_TIME = 1_900_000_180
# 打包文件在 S3 的位置
PACKAGE_KEY = "packages/p1/p1_results.json"
# 打包 ZIP 在 S3 的位置：已完成的打包回答時要替它簽發下載網址
ZIP_KEY = "packages/p1/images.zip"
# 放進 S3 當作 ZIP 的內容；狀態查詢只簽發網址，內容隨意
ZIP_BYTES = b"zip"
# 預先簽名下載網址的有效秒數
DOWNLOAD_URL_SECONDS = 3600
# 打包逾期被收斂成失敗時，打包文件與回應裡的錯誤訊息（逐字寫出，不從後端取得）
DEADLINE_EXCEEDED_ERROR = "打包時發生錯誤，請稍後再試。（錯誤代碼：1004）"
# 打包逾期被收斂成失敗時，標準輸出那一行 package_failed 紀錄的事件名稱
PACKAGE_FAILED_EVENT = "package_failed"
# 打包逾期被收斂成失敗時，標準輸出那一行 package_failed 紀錄的完整內容（欄位順序也要一致）
EXPECTED_PACKAGE_FAILED_LINE = {
    "event": "package_failed",
    "package_id": "p1",
    "job_id": "j1",
    "error_type": "PackageDeadlineExceeded",
    "error_code": 1004,
    "error_meaning": "打包沒有在期限內完成",
}
# 查不到打包時，GET 路由回 404 的錯誤訊息
PACKAGE_NOT_FOUND_ERROR = "打包任務不存在"
# 範例表最後一列：打包本來就失敗時保存的錯誤訊息
ALL_DOWNLOADS_FAILED_ERROR = "所有圖片下載失敗"
# 標記「打包文件沒有 expires_at 這個欄位」，和任何一種 expires_at 的值都分得開
MISSING = object()


def package_document(status: str, expires_at: Any, result: dict | None = None) -> dict:
    """組出事先放進 S3 的打包文件：和 create_package 建立的欄位相同（建立時間固定、屬於任務 j1、照片選擇是 [0, 2]）

    Args:
        status: 打包狀態
        expires_at: 打包的期限；可以放整數以外的值，模擬格式不對的打包文件；MISSING 代表文件沒有這個欄位
        result: 打包結果；處理中時還沒有結果
    """
    document = {
        "package_id": PACKAGE_ID,
        "status": status,
        "job_id": JOB_ID,
        "indices": [0, 2],
        "cache_key": CACHE_KEY,
        "result": result,
        "created_at": CREATED_AT,
    }
    if expires_at is not MISSING:
        document["expires_at"] = expires_at
    return document


def status_event() -> dict:
    """組出查詢打包 p1 狀態的事件：GET /api/packages/p1，識別碼放在 pathParameters，沒有請求內容"""
    return api_request(
        None,
        path=f"/api/packages/{PACKAGE_ID}",
        method="GET",
        route_key="GET /api/packages/{package_id}",
        path_parameters={"package_id": PACKAGE_ID},
    )


def query_status(backend: Backend) -> tuple[dict, str]:
    """把查詢打包 p1 狀態的事件交給打包服務的入口，回傳入口的回應與這次呼叫印到標準輸出的文字"""
    with contextlib.redirect_stdout(io.StringIO()) as output:
        response = backend.handle_event_at(Entry.PACKAGER, status_event())
    return response, output.getvalue()


def package_failed_lines(output: str) -> list[str]:
    """從標準輸出的文字挑出所有 package_failed 紀錄，回傳原始的整行文字（依印出的順序）"""
    return event_json_lines(output, PACKAGE_FAILED_EVENT)


@dataclass(frozen=True)
class DeadlineCase:
    """範例表 package states at the deadline 的一列：事先保存的打包，以及回應、保存的結果與 package_failed 行數"""

    # 這一列的名稱，給子測試辨認
    name: str
    # 事先保存在 S3 的打包文件
    stored: dict
    # 預期的 HTTP 狀態碼
    status_code: int
    # 預期的回應內容；已完成的 download_url 每次都重新簽發，不放在這裡，另外由 signs_download_url 檢查
    body: dict
    # 預期保存的打包是否被收斂成失敗：True 時保存的文件是「原文件加上三個改變的欄位」，False 時與種子完全相同、也沒有任何寫入
    settles: bool
    # 預期標準輸出裡 package_failed 的行數
    failed_lines: int
    # 預期回應是否帶新簽發的下載網址（只有已完成的打包會）
    signs_download_url: bool = False


# 範例表 package states at the deadline 的 8 列（現在時間都是 1900000180）
DEADLINE_CASES = (
    DeadlineCase(
        name="processing_at_the_deadline",
        stored=package_document("processing", 1_900_000_180),
        status_code=500,
        body={"package_id": "p1", "status": "failed", "error": DEADLINE_EXCEEDED_ERROR},
        settles=True,
        failed_lines=1,
    ),
    DeadlineCase(
        name="processing_past_the_deadline",
        stored=package_document("processing", 1_900_000_100),
        status_code=500,
        body={"package_id": "p1", "status": "failed", "error": DEADLINE_EXCEEDED_ERROR},
        settles=True,
        failed_lines=1,
    ),
    DeadlineCase(
        name="processing_one_second_before_the_deadline",
        stored=package_document("processing", 1_900_000_181),
        status_code=200,
        body={"package_id": "p1", "status": "processing"},
        settles=False,
        failed_lines=0,
    ),
    DeadlineCase(
        name="processing_without_expires_at",
        stored=package_document("processing", MISSING),
        status_code=200,
        body={"package_id": "p1", "status": "processing"},
        settles=False,
        failed_lines=0,
    ),
    DeadlineCase(
        name="processing_with_expires_at_as_text",
        stored=package_document("processing", "1900000100"),
        status_code=200,
        body={"package_id": "p1", "status": "processing"},
        settles=False,
        failed_lines=0,
    ),
    DeadlineCase(
        name="processing_with_expires_at_as_boolean",
        stored=package_document("processing", True),
        status_code=200,
        body={"package_id": "p1", "status": "processing"},
        settles=False,
        failed_lines=0,
    ),
    DeadlineCase(
        name="completed_past_the_deadline",
        stored=package_document("completed", 1_900_000_100, {"file_count": 2, "file_size": 1234}),
        status_code=200,
        body={"package_id": "p1", "status": "completed", "file_count": 2, "file_size": 1234},
        settles=False,
        failed_lines=0,
        signs_download_url=True,
    ),
    DeadlineCase(
        name="failed_past_the_deadline",
        stored=package_document("failed", 1_900_000_100, {"error": ALL_DOWNLOADS_FAILED_ERROR}),
        status_code=500,
        body={"package_id": "p1", "status": "failed", "error": ALL_DOWNLOADS_FAILED_ERROR},
        settles=False,
        failed_lines=0,
    ),
)


class PackageDeadlineStatusTest(unittest.TestCase):
    """GET /api/packages/p1 遇到已到期限的處理中打包：收斂成失敗、只印一行 package_failed，被搶先時重讀重判"""

    def setUp(self):
        """把現在時間固定在 spec 範例的 1900000180；需要換時間的測試用 self.clock"""
        self.clock = freeze_time(self, DEADLINE_TIME)

    def assert_signed_download_url(self, backend: Backend, download_url: Any):
        """檢查回應帶的是剛簽發的 ZIP 下載網址：剛好簽發一次，簽的是這個打包的 ZIP，有效 3600 秒"""
        self.assertIsInstance(download_url, str)
        self.assertIn(ZIP_KEY, download_url)
        signed = backend.s3.calls_to("generate_presigned_url")
        self.assertEqual(len(signed), 1)
        self.assertEqual(signed[0].params["ClientMethod"], "get_object")
        self.assertEqual(signed[0].params["Key"], ZIP_KEY)
        self.assertEqual(signed[0].params["ExpiresIn"], DOWNLOAD_URL_SECONDS)

    # spectra-scenario: backend-image-packaging / Settle a processing package that reached its deadline
    # spectra-scenario: backend-image-packaging / Settle a processing package that reached its deadline / package states at the deadline
    def test_package_states_at_the_deadline(self):
        """範例表的 8 列：回應、保存的打包與 package_failed 行數都等於表中的值

        收斂的列，保存的文件剛好是「原文件加上 status、result、updated_at 三個改變的欄位」，只寫入一次而且帶讀到的 ETag；
        沒有收斂的列，保存的文件與種子完全相同，沒有任何 S3 寫入。
        """
        for case in DEADLINE_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                etag = backend.s3.seed_json(PACKAGE_KEY, case.stored)
                backend.s3.seed_bytes(ZIP_KEY, ZIP_BYTES)

                response, output = query_status(backend)

                # 回應
                self.assertEqual(response["statusCode"], case.status_code)
                body = response_body(response)
                download_url = body.pop("download_url", None)
                self.assertEqual(body, case.body)
                if case.signs_download_url:
                    self.assert_signed_download_url(backend, download_url)
                else:
                    self.assertIsNone(download_url)
                    self.assertEqual(backend.s3.calls_to("generate_presigned_url"), [])
                # 保存的打包
                puts = backend.s3.calls_to("put_object", PACKAGE_KEY)
                if case.settles:
                    expected_stored = {
                        **case.stored,
                        "status": "failed",
                        "result": {"error": DEADLINE_EXCEEDED_ERROR},
                        "updated_at": 1_900_000_180,
                    }
                    self.assertEqual(backend.s3.read_json(PACKAGE_KEY), expected_stored)
                    self.assertIs(type(backend.s3.read_json(PACKAGE_KEY)["updated_at"]), int)
                    self.assertEqual(backend.s3.written_keys(), [PACKAGE_KEY])
                    self.assertEqual(len(puts), 1)
                    self.assertEqual(puts[0].params["IfMatch"], etag)
                else:
                    self.assertEqual(backend.s3.read_json(PACKAGE_KEY), case.stored)
                    self.assertEqual(puts, [])
                    self.assertEqual(backend.s3.written_keys(), [])
                # 標準輸出的 package_failed 紀錄
                lines = package_failed_lines(output)
                self.assertEqual(len(lines), case.failed_lines)
                for line in lines:
                    self.assertEqual(json.loads(line), EXPECTED_PACKAGE_FAILED_LINE)

    # spectra-scenario: backend-image-packaging / Settle a processing package that reached its deadline
    def test_settle_keeps_every_other_field_of_the_stored_package(self):
        """收斂只改 status、result、updated_at：其他欄位（包括沒見過的欄位與巢狀內容）原樣保留，舊的 updated_at 被換成現在時間"""
        backend = install_backend_fakes(self)
        stored = {
            **package_document("processing", 1_900_000_100),
            "updated_at": 1_899_999_999,
            "extra_field": {"nested": ["kept", 1, None]},
        }
        backend.s3.seed_json(PACKAGE_KEY, stored)

        response, _ = query_status(backend)

        self.assertEqual(response["statusCode"], 500)
        expected_stored = {
            **stored,
            "status": "failed",
            "result": {"error": DEADLINE_EXCEEDED_ERROR},
            "updated_at": 1_900_000_180,
        }
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), expected_stored)

    def test_settle_uses_whole_seconds_of_the_current_time(self):
        """現在時間帶著小數時取整數秒：1900000180.9 秒已到 1900000180 的期限，updated_at 寫整數 1900000180；
        但還沒到 1900000181 的期限（取整數秒之後是 1900000180，小於期限）
        """
        self.clock.set(1_900_000_180.9)
        cases = (
            ("deadline_reached", 1_900_000_180, 500, True),
            ("deadline_not_reached", 1_900_000_181, 200, False),
        )
        for case_name, expires_at, status_code, settles in cases:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                backend.s3.seed_json(PACKAGE_KEY, package_document("processing", expires_at))

                response, output = query_status(backend)

                self.assertEqual(response["statusCode"], status_code)
                stored = backend.s3.read_json(PACKAGE_KEY)
                if settles:
                    self.assertEqual(stored["status"], "failed")
                    self.assertEqual(stored["updated_at"], 1_900_000_180)
                    self.assertIs(type(stored["updated_at"]), int)
                    self.assertEqual(len(package_failed_lines(output)), 1)
                else:
                    self.assertEqual(stored["status"], "processing")
                    self.assertNotIn("updated_at", stored)
                    self.assertEqual(package_failed_lines(output), [])

    # spectra-scenario: backend-image-packaging / Print the deadline failure only once
    def test_print_the_deadline_failure_only_once(self):
        """現在 1900000200、期限 1900000180：連查兩次都回 500 與 1004 的訊息，標準輸出剛好一行 package_failed

        第一次查詢收斂並寫入（updated_at 是第一次查詢的時間），第二次查詢讀到的已是失敗的打包，不再寫入也不再印。
        """
        self.clock.set(1_900_000_200)
        backend = install_backend_fakes(self)
        backend.s3.seed_json(PACKAGE_KEY, package_document("processing", 1_900_000_180))

        first_response, first_output = query_status(backend)
        second_response, second_output = query_status(backend)

        expected_body = {"package_id": "p1", "status": "failed", "error": DEADLINE_EXCEEDED_ERROR}
        for response in (first_response, second_response):
            self.assertEqual(response["statusCode"], 500)
            self.assertEqual(response_body(response), expected_body)
        lines = package_failed_lines(first_output + second_output)
        self.assertEqual(len(lines), 1)
        self.assertEqual(package_failed_lines(first_output), lines)
        self.assertEqual(package_failed_lines(second_output), [])
        printed = json.loads(lines[0])
        self.assertEqual(printed, EXPECTED_PACKAGE_FAILED_LINE)
        self.assertEqual(list(printed), list(EXPECTED_PACKAGE_FAILED_LINE))
        self.assertIs(type(printed["error_code"]), int)
        self.assertEqual(len(backend.s3.calls_to("put_object", PACKAGE_KEY)), 1)
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY)["updated_at"], 1_900_000_200)

    def test_print_the_deadline_failure_whatever_debug_mode_is(self):
        """不論 DEBUG_MODE 有沒有設定，收斂都印剛好一行 package_failed；沒設定時標準輸出沒有任何 [DEBUG] 行"""
        for case_name, debug_mode in (("unset", None), ("set", "1")):
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                backend.s3.seed_json(PACKAGE_KEY, package_document("processing", 1_900_000_100))

                with mock.patch.dict(os.environ):
                    os.environ.pop("DEBUG_MODE", None)
                    if debug_mode is not None:
                        os.environ["DEBUG_MODE"] = debug_mode
                    _, output = query_status(backend)

                self.assertEqual(len(package_failed_lines(output)), 1)
                if debug_mode is None:
                    self.assertNotIn("[DEBUG]", output)

    # spectra-scenario: backend-image-packaging / Answer with the worker's outcome when it was stored first
    def test_answer_with_the_worker_outcome_when_it_was_stored_first(self):
        """收斂的 put_object 送出之前，worker 先把完成的打包（3 張）存進去：保存的文件換了 ETag，條件寫入被 S3 拒絕

        回應是 HTTP 200、completed、3 張，保存的打包仍是 worker 寫的完成結果，標準輸出沒有 package_failed。
        重讀到的已是完成的打包，不再嘗試收斂，所以收斂的寫入只有被拒絕的那一次。
        """
        backend = install_backend_fakes(self)
        stored = package_document("processing", 1_900_000_180)
        read_etag = backend.s3.seed_json(PACKAGE_KEY, stored)
        backend.s3.seed_bytes(ZIP_KEY, ZIP_BYTES)
        worker_outcome = {
            **stored,
            "status": "completed",
            "result": {"file_count": 3, "file_size": 3072},
            "updated_at": 1_900_000_179,
        }
        worker_etags: list[str] = []

        def store_worker_outcome(fake_s3, operation, key, params, call_number):
            """收斂的 put_object 送出之前，worker 先寫入完成的打包"""
            if operation == "put_object" and key == PACKAGE_KEY:
                worker_etags.append(fake_s3.seed_json(PACKAGE_KEY, worker_outcome))

        backend.s3.before_operation = store_worker_outcome

        response, output = query_status(backend)

        self.assertEqual(response["statusCode"], 200)
        body = response_body(response)
        download_url = body.pop("download_url", None)
        self.assertEqual(body, {"package_id": "p1", "status": "completed", "file_count": 3, "file_size": 3072})
        self.assert_signed_download_url(backend, download_url)
        # 保存的打包仍是 worker 寫的完成結果
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), worker_outcome)
        # 收斂的寫入剛好一次，帶的是讀到的舊 ETag，和 worker 寫入後的 ETag 不同，所以被拒絕
        self.assertEqual(len(worker_etags), 1)
        puts = backend.s3.calls_to("put_object", PACKAGE_KEY)
        self.assertEqual(len(puts), 1)
        self.assertEqual(puts[0].params["IfMatch"], read_etag)
        self.assertNotEqual(puts[0].params["IfMatch"], worker_etags[0])
        # 讀了兩次：收斂前一次，被拒絕後重讀一次
        self.assertEqual(len(backend.s3.calls_to("get_object", PACKAGE_KEY)), 2)
        self.assertEqual(package_failed_lines(output), [])

    # spectra-scenario: backend-image-packaging / Answer with the last package read when every settling write is rejected
    def test_answer_with_the_last_package_read_when_every_settling_write_is_rejected(self):
        """每次收斂的 put_object 送出之前，保存的打包都被改動一次（仍是處理中）：3 次寫入都被拒絕

        剛好 3 次 put_object（每次帶的是那一輪讀到的 ETag），讀了 3 次；回應是 HTTP 200、processing，沒有以例外結束，
        標準輸出沒有 package_failed，保存的打包是最後一次被改動的樣子（沒有被收斂覆蓋）。
        """
        backend = install_backend_fakes(self)
        stored = package_document("processing", 1_900_000_180)
        # 依序是：一開始保存的 ETag，以及每次被改動之後的 ETag
        etags = [backend.s3.seed_json(PACKAGE_KEY, stored)]

        def change_the_package_while_it_stays_processing(fake_s3, operation, key, params, call_number):
            """收斂的 put_object 送出之前，把打包改一個不影響判斷的欄位（revision），ETag 因此改變，打包仍是處理中"""
            if operation == "put_object" and key == PACKAGE_KEY:
                etags.append(fake_s3.seed_json(PACKAGE_KEY, {**stored, "revision": len(etags)}))

        backend.s3.before_operation = change_the_package_while_it_stays_processing

        response, output = query_status(backend)

        self.assertEqual(response["statusCode"], 200)
        self.assertEqual(response_body(response), {"package_id": "p1", "status": "processing"})
        puts = backend.s3.calls_to("put_object", PACKAGE_KEY)
        self.assertEqual(len(puts), 3)
        # 三次寫入帶的是各自那一輪讀到的 ETag（一開始的，以及前兩次被改動之後的）；第三次被改動之後沒有再讀
        self.assertEqual([put.params["IfMatch"] for put in puts], etags[:3])
        self.assertEqual(len(etags), 4)
        self.assertEqual(len(backend.s3.calls_to("get_object", PACKAGE_KEY)), 3)
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), {**stored, "revision": 3})
        self.assertEqual(package_failed_lines(output), [])

    def test_settle_on_the_next_query_after_every_settling_write_was_rejected(self):
        """3 次寫入都被搶先之後，下一次查詢（沒有人再改動打包）會再試：收斂成失敗，只印一行 package_failed"""
        backend = install_backend_fakes(self)
        stored = package_document("processing", 1_900_000_180)
        backend.s3.seed_json(PACKAGE_KEY, stored)
        revisions: list[int] = []

        def change_the_package_while_it_stays_processing(fake_s3, operation, key, params, call_number):
            """收斂的 put_object 送出之前，把打包改一個不影響判斷的欄位，打包仍是處理中"""
            if operation == "put_object" and key == PACKAGE_KEY:
                revisions.append(len(revisions) + 1)
                fake_s3.seed_json(PACKAGE_KEY, {**stored, "revision": revisions[-1]})

        backend.s3.before_operation = change_the_package_while_it_stays_processing
        first_response, first_output = query_status(backend)
        backend.s3.before_operation = None

        second_response, second_output = query_status(backend)

        self.assertEqual(first_response["statusCode"], 200)
        self.assertEqual(package_failed_lines(first_output), [])
        self.assertEqual(second_response["statusCode"], 500)
        self.assertEqual(
            response_body(second_response),
            {"package_id": "p1", "status": "failed", "error": DEADLINE_EXCEEDED_ERROR},
        )
        self.assertEqual(len(package_failed_lines(second_output)), 1)
        self.assertEqual(
            backend.s3.read_json(PACKAGE_KEY),
            {
                **stored,
                "revision": 3,
                "status": "failed",
                "result": {"error": DEADLINE_EXCEEDED_ERROR},
                "updated_at": 1_900_000_180,
            },
        )

    def test_answer_not_found_when_the_package_disappears_after_a_rejected_write(self):
        """收斂被搶先、重讀時打包已經不見：照樣回 404，不印 package_failed，也不再嘗試寫入"""
        backend = install_backend_fakes(self)
        stored = package_document("processing", 1_900_000_180)
        backend.s3.seed_json(PACKAGE_KEY, stored)
        reads: list[str] = []

        def change_then_remove_the_package(fake_s3, operation, key, params, call_number):
            """第一次收斂的 put_object 之前先改動打包（讓寫入被拒絕），第二次讀取之前把打包刪掉"""
            if key != PACKAGE_KEY:
                return
            if operation == "put_object":
                fake_s3.seed_json(PACKAGE_KEY, {**stored, "revision": 1})
            if operation == "get_object":
                reads.append(key)
                if len(reads) == 2:
                    fake_s3.delete(PACKAGE_KEY)

        backend.s3.before_operation = change_then_remove_the_package

        response, output = query_status(backend)

        self.assertEqual(response["statusCode"], 404)
        self.assertEqual(response_body(response), {"error": PACKAGE_NOT_FOUND_ERROR})
        self.assertEqual(len(reads), 2)
        self.assertEqual(len(backend.s3.calls_to("put_object", PACKAGE_KEY)), 1)
        self.assertEqual(package_failed_lines(output), [])

    def test_do_not_hide_other_s3_errors_while_settling(self):
        """收斂寫入時 S3 回 AccessDenied（不是條件衝突）：例外原樣往外拋，不重試、不印 package_failed，保存的打包不變"""
        backend = install_backend_fakes(self)
        stored = package_document("processing", 1_900_000_180)
        backend.s3.seed_json(PACKAGE_KEY, stored)
        backend.s3.fail("put_object", PACKAGE_KEY, "AccessDenied", 403)

        with contextlib.redirect_stdout(io.StringIO()) as output:
            with self.assertRaises(ClientError) as raised:
                backend.handle_event_at(Entry.PACKAGER, status_event())

        self.assertEqual(raised.exception.response["Error"]["Code"], "AccessDenied")
        self.assertEqual(len(backend.s3.calls_to("put_object", PACKAGE_KEY)), 1)
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), stored)
        self.assertEqual(package_failed_lines(output.getvalue()), [])


# 判斷打包是否到期的案例：(名稱, 打包文件, 預期結果)；現在時間一律是 1900000180
DEADLINE_DECISION_CASES = (
    ("processing_at_the_deadline", {"status": "processing", "expires_at": 1_900_000_180}, True),
    ("processing_past_the_deadline", {"status": "processing", "expires_at": 1_900_000_100}, True),
    ("processing_one_second_before_the_deadline", {"status": "processing", "expires_at": 1_900_000_181}, False),
    ("processing_without_expires_at", {"status": "processing"}, False),
    ("processing_with_expires_at_as_text", {"status": "processing", "expires_at": "1900000100"}, False),
    ("processing_with_expires_at_as_true", {"status": "processing", "expires_at": True}, False),
    ("processing_with_expires_at_as_false", {"status": "processing", "expires_at": False}, False),
    ("processing_with_expires_at_as_float", {"status": "processing", "expires_at": 1_900_000_100.0}, False),
    ("processing_with_expires_at_as_none", {"status": "processing", "expires_at": None}, False),
    ("completed_past_the_deadline", {"status": "completed", "expires_at": 1_900_000_100}, False),
    ("failed_past_the_deadline", {"status": "failed", "expires_at": 1_900_000_100}, False),
    ("unknown_status_past_the_deadline", {"status": "unknown", "expires_at": 1_900_000_100}, False),
    ("without_status_past_the_deadline", {"expires_at": 1_900_000_100}, False),
)


class DeadlineDecisionTest(unittest.TestCase):
    """service._deadline_reached：打包 worker 也會重用的到期判斷"""

    def test_decide_which_packages_reached_their_deadline(self):
        """只有處理中、expires_at 是整數（布林值、小數、字串、None 都不算）而且現在時間不早於它的打包才算到期"""
        for case_name, package, expected in DEADLINE_DECISION_CASES:
            with self.subTest(case_name=case_name):
                self.assertIs(service._deadline_reached(package, 1_900_000_180), expected)

    def test_reject_a_current_time_that_is_not_whole_seconds(self):
        """現在時間不是整數秒（布林值、小數、字串、None）是呼叫端寫錯：拋出 TypeError，不會默默回答「沒到期」"""
        package = {"status": "processing", "expires_at": 1_900_000_100}
        for now in (True, 1_900_000_180.0, "1900000180", None):
            with self.subTest(now=now):
                with self.assertRaises(TypeError):
                    service._deadline_reached(package, now)

    def test_reject_a_package_that_is_not_a_dict(self):
        """打包文件不是 dict 是呼叫端寫錯：拋出 TypeError"""
        for package in (None, [], "processing"):
            with self.subTest(package=package):
                with self.assertRaises(TypeError):
                    service._deadline_reached(package, 1_900_000_180)


class SettleExpiredPackageTest(unittest.TestCase):
    """service._settle_expired_package：對一份讀到的、已到期的打包做條件寫入並在成功後印紀錄；寫入被搶先時把例外交給呼叫端"""

    def setUp(self):
        """把現在時間固定在 spec 範例的 1900000180"""
        freeze_time(self, DEADLINE_TIME)

    def test_write_the_failure_and_print_one_line(self):
        """成功時：傳回並寫入「原文件加上三個改變的欄位」，寫入帶讀到的 ETag，印剛好一行 package_failed，傳進去的文件沒被改動"""
        backend = install_backend_fakes(self)
        stored = package_document("processing", 1_900_000_100)
        etag = backend.s3.seed_json(PACKAGE_KEY, stored)
        read_package = dict(stored)

        with contextlib.redirect_stdout(io.StringIO()) as output:
            settled = service._settle_expired_package(PACKAGE_ID, read_package, etag=etag, now=1_900_000_180)

        expected = {
            **stored,
            "status": "failed",
            "result": {"error": DEADLINE_EXCEEDED_ERROR},
            "updated_at": 1_900_000_180,
        }
        self.assertEqual(settled, expected)
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), expected)
        self.assertEqual(read_package, stored)
        puts = backend.s3.calls_to("put_object", PACKAGE_KEY)
        self.assertEqual(len(puts), 1)
        self.assertEqual(puts[0].params["IfMatch"], etag)
        lines = package_failed_lines(output.getvalue())
        self.assertEqual(len(lines), 1)
        self.assertEqual(json.loads(lines[0]), EXPECTED_PACKAGE_FAILED_LINE)

    def test_let_the_conflict_reach_the_caller_without_printing(self):
        """打包在讀取之後已被別人更新：拋出 ConditionalWriteConflict，保存的文件是別人寫的樣子，沒有印 package_failed"""
        backend = install_backend_fakes(self)
        stored = package_document("processing", 1_900_000_100)
        read_etag = backend.s3.seed_json(PACKAGE_KEY, stored)
        updated_by_other = {**stored, "revision": 1}
        backend.s3.seed_json(PACKAGE_KEY, updated_by_other)

        with contextlib.redirect_stdout(io.StringIO()) as output:
            with self.assertRaises(repository.ConditionalWriteConflict):
                service._settle_expired_package(PACKAGE_ID, stored, etag=read_etag, now=1_900_000_180)

        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), updated_by_other)
        self.assertEqual(package_failed_lines(output.getvalue()), [])

    def test_refuse_a_package_that_did_not_reach_its_deadline(self):
        """打包還沒到期、已不是處理中，或沒有整數 expires_at：拋出 ValueError，沒有任何 S3 呼叫、沒有印任何東西"""
        cases = (
            ("one_second_before_the_deadline", package_document("processing", 1_900_000_181)),
            ("completed", package_document("completed", 1_900_000_100, {"file_count": 3, "file_size": 1})),
            ("failed", package_document("failed", 1_900_000_100, {"error": ALL_DOWNLOADS_FAILED_ERROR})),
            ("without_expires_at", package_document("processing", MISSING)),
            ("expires_at_as_boolean", package_document("processing", True)),
        )
        for case_name, package in cases:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)

                with contextlib.redirect_stdout(io.StringIO()) as output:
                    with self.assertRaises(ValueError):
                        service._settle_expired_package(PACKAGE_ID, package, etag='"etag-1"', now=1_900_000_180)

                self.assertEqual(backend.s3.calls, [])
                self.assertEqual(output.getvalue(), "")

    def test_reject_misused_arguments_before_writing(self):
        """etag 與 now 只能用關鍵字傳入（和同為字串的 package_id 放反就會失敗）；now 不是整數秒也拋出 TypeError；什麼都沒寫入"""
        backend = install_backend_fakes(self)
        package = package_document("processing", 1_900_000_100)
        etag = backend.s3.seed_json(PACKAGE_KEY, package)

        with contextlib.redirect_stdout(io.StringIO()) as output:
            with self.assertRaises(TypeError):
                service._settle_expired_package(PACKAGE_ID, package, etag, 1_900_000_180)
            for now in (True, 1_900_000_180.0, "1900000180", None):
                with self.subTest(now=now):
                    with self.assertRaises(TypeError):
                        service._settle_expired_package(PACKAGE_ID, package, etag=etag, now=now)

        self.assertEqual(backend.s3.calls, [])
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), package)
        self.assertEqual(output.getvalue(), "")

    def test_refuse_an_empty_etag_without_writing(self):
        """讀到的 ETag 是空的：拋出 ValueError（由儲存層檢查），沒有送出任何 put_object，也沒有印 package_failed"""
        backend = install_backend_fakes(self)
        package = package_document("processing", 1_900_000_100)
        backend.s3.seed_json(PACKAGE_KEY, package)

        with contextlib.redirect_stdout(io.StringIO()) as output:
            with self.assertRaises(ValueError):
                service._settle_expired_package(PACKAGE_ID, package, etag="", now=1_900_000_180)

        self.assertEqual(backend.s3.calls_to("put_object"), [])
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), package)
        self.assertEqual(package_failed_lines(output.getvalue()), [])


# ── 打包 worker 開始時的認領（需求 Each package runs its worker at most once）──

# 認領相關測試用的任務 j1 在 S3 的位置
JOB_KEY = "jobs/j1/j1_results.json"
# 打包 log 在 S3 的位置：沒有認領到的執行不能留下它，也不能蓋掉前一次執行留下的
LOG_KEY = "packages/p1/p1_logs.json"
# spec 範例「Claim a new package」的現在時間（UTC 秒）：打包建立（1900000000）之後 1 秒
CLAIM_TIME = 1_900_000_001
# spec 範例「runs that do not claim」與「Leave a retried run to the deadline」的現在時間（UTC 秒）：打包建立之後 65 秒
SKIP_TIME = 1_900_000_065
# 這次呼叫的 Lambda request id（spec 範例使用 req-1）
CLAIM_REQUEST_ID = "req-1"
# 直接呼叫 claim_package 的測試所用的認領代號：小寫的 UUID 第 4 版，逐字寫出
OWN_CLAIM_TOKEN = "5e8d1c3a-7b2f-4a6d-8e9f-0a1b2c3d4e5f"
# 另一次執行早先認領時用的認領代號：小寫的 UUID 第 4 版，逐字寫出
OTHER_CLAIM_TOKEN = "0f6b2c7e-3d4a-4b8e-9c1d-2a3b4c5d6e7f"
# 另一次執行早先認領時記下的 Lambda request id
OTHER_REQUEST_ID = "other-request"
# 認領測試的任務 j1 保存的兩張圖片網址，都在核准的圖片主機
CLAIM_IMAGE_URLS = (
    "https://postfiles.pstatic.net/blog/a.jpg?type=w3840",
    "https://postfiles.pstatic.net/blog/b.jpg?type=w3840",
)
# 上面兩個網址各自回傳的圖片內容
CLAIM_IMAGE_CONTENTS = (b"image-a", b"image-b")
# 沒有認領到而略過的執行，在標準輸出印出的那一行紀錄的事件名稱
WORKER_SKIPPED_EVENT = "package_worker_skipped"
# 打包 worker 的結果被略過（沒有寫進打包文件）時印出的那一行紀錄的事件名稱；
# 這裡只用來確認：沒有整數期限的打包正常完成時，不會印出它
RESULT_IGNORED_EVENT = "package_result_ignored"


def completed_job_document() -> dict:
    """組出事先放進 S3 的已完成一般任務 j1：保存了兩張核准圖片主機的照片網址"""
    return {
        "job_id": JOB_ID,
        "status": "completed",
        "blog_url": "https://blog.naver.com/user/1",
        "result": {
            "total_images": 2,
            "successful_downloads": 2,
            "failure_downloads": 0,
            "image_urls": list(CLAIM_IMAGE_URLS),
            "errors": [],
            "elapsed_time": 0.5,
        },
        "created_at": CREATED_AT,
        "parser": "regular",
        "expires_at": CREATED_AT + 480,
    }


def claimable_package(
    status: str = "processing",
    expires_at: Any = 1_900_000_180,
    result: dict | None = None,
    **fields: Any,
) -> dict:
    """組出認領相關測試放進 S3 的打包文件 p1：和 package_document 相同，但照片選擇是全部（indices 為 null）

    spec 範例的任務 j1 有 2 張照片，打包全部才會得到 file_count 2。

    Args:
        status: 打包狀態，預設是處理中
        expires_at: 打包的期限，預設是 spec 範例的 1900000180；MISSING 代表文件沒有這個欄位
        result: 打包結果；處理中時還沒有結果
        **fields: 要覆蓋或加上的其他欄位，例如已經存在的認領欄位
    """
    return {**package_document(status, expires_at, result), "indices": None, **fields}


def claimed_by_another_run(**fields: Any) -> dict:
    """組出已經被另一次執行認領的處理中打包 p1：認領時間是 1900000001，代號與 request id 都不是這次執行的

    Args:
        **fields: 交給 claimable_package 的欄位，例如 status、expires_at
    """
    return claimable_package(
        worker_claimed_at=1_900_000_001,
        updated_at=1_900_000_001,
        worker_claim_token=OTHER_CLAIM_TOKEN,
        worker_request_id=OTHER_REQUEST_ID,
        **fields,
    )


def worker_event() -> dict:
    """組出 p1 的打包 worker 事件：任務是 j1，照片選擇是全部（不帶 indices 的效果）"""
    return {
        "_async_worker": True,
        "_worker_type": "package",
        "package_id": PACKAGE_ID,
        "job_id": JOB_ID,
        "indices": None,
    }


def claim_context(request_id: str = CLAIM_REQUEST_ID) -> Any:
    """組出打包服務的 Lambda context 替身：aws_request_id 是指定的 request id（預設 spec 範例的 req-1）"""
    return lambda_context(PACKAGER_FUNCTION_ARN, function_name=PACKAGER_FUNCTION_NAME, aws_request_id=request_id)


@dataclass(frozen=True)
class SkipCase:
    """範例表 runs that do not claim 的一列：事先保存的打包，以及這次執行應該略過的原因"""

    # 這一列的名稱，給子測試辨認
    name: str
    # 事先保存在 S3 的打包文件；None 代表沒有打包文件
    stored: dict | None
    # 預期紀錄裡的 reason
    reason: str
    # 預期打包是否被收斂成失敗（只有已到期限那一列）：True 時多一次條件寫入與一行 package_failed，False 時打包文件不變、沒有任何寫入
    settles: bool


# 範例表 runs that do not claim 的 5 列（現在時間都是 1900000065）；
# 已完成與已失敗兩列的 expires_at 刻意設成已過期：狀態不是處理中時，不看期限，直接回 not_processing
SKIP_CASES = (
    SkipCase(name="no_package_state", stored=None, reason="package_not_found", settles=False),
    SkipCase(
        name="completed_with_2_images",
        stored=claimable_package("completed", 1_900_000_060, {"file_count": 2, "file_size": 1234}),
        reason="not_processing",
        settles=False,
    ),
    SkipCase(
        name="failed_after_every_download_failed",
        stored=claimable_package("failed", 1_900_000_060, {"error": ALL_DOWNLOADS_FAILED_ERROR}),
        reason="not_processing",
        settles=False,
    ),
    SkipCase(
        name="processing_past_the_deadline",
        stored=claimable_package("processing", 1_900_000_060),
        reason="deadline_passed",
        settles=True,
    ),
    SkipCase(
        name="processing_claimed_by_another_claim_token",
        stored=claimed_by_another_run(),
        reason="already_claimed",
        settles=False,
    ),
)


class PackageClaimTestCase(unittest.TestCase):
    """認領測試共用的底子：固定時鐘、放好任務與圖片、執行打包 worker，以及略過時的共同檢查"""

    def setUp(self):
        """把現在時間固定在 spec 範例「Claim a new package」的 1900000001；需要換時間的測試用 self.clock"""
        self.clock = freeze_time(self, CLAIM_TIME)

    def prepare(self, package: dict | None) -> tuple[Backend, str | None]:
        """換上全新的後端，放入已完成的任務 j1 與可下載的兩張圖片，再放入指定的打包文件

        Args:
            package: 事先保存的打包文件；None 代表不放打包文件

        Returns:
            (接好替身的後端, 打包文件放入時的 ETag；沒有打包文件時是 None)
        """
        backend = install_backend_fakes(self)
        backend.s3.seed_json(JOB_KEY, completed_job_document())
        for image_url, content in zip(CLAIM_IMAGE_URLS, CLAIM_IMAGE_CONTENTS, strict=True):
            backend.images.serve(image_url, content)
        etag = None if package is None else backend.s3.seed_json(PACKAGE_KEY, package)
        return backend, etag

    def run_worker(self, backend: Backend, context: Any = None) -> str:
        """把 p1 的打包 worker 事件交給打包服務的入口，回傳這次呼叫印到標準輸出的文字

        入口執行 worker 不回傳值；worker 若拋出例外，這裡不攔截，測試會直接失敗。

        Args:
            backend: 接好替身的後端
            context: Lambda context；沒給時是 request id 為 req-1 的打包服務 context
        """
        lambda_context_of_the_run = claim_context() if context is None else context
        with contextlib.redirect_stdout(io.StringIO()) as output:
            result = backend.handle_event_at(Entry.PACKAGER, worker_event(), lambda_context_of_the_run)
        self.assertIsNone(result)
        return output.getvalue()

    def assert_lowercase_uuid_version_4(self, value: Any):
        """檢查值是小寫、標準寫法的 UUID 第 4 版"""
        self.assertIsInstance(value, str)
        # str(uuid.UUID(...)) 是小寫、帶連字號的標準寫法，等於原值就代表原值是小寫的標準 UUID
        self.assertEqual(str(uuid.UUID(value)), value)
        self.assertEqual(uuid.UUID(value).version, 4)

    def assert_skipped_once(self, output: str, reason: str):
        """檢查標準輸出剛好一行 package_worker_skipped，欄位剛好是 event、package_id、job_id、reason（依這個順序）

        Args:
            output: 這次呼叫印到標準輸出的文字
            reason: 預期紀錄裡的 reason
        """
        lines = event_json_lines(output, WORKER_SKIPPED_EVENT)
        self.assertEqual(len(lines), 1)
        printed = json.loads(lines[0])
        self.assertEqual(
            printed,
            {"event": "package_worker_skipped", "package_id": "p1", "job_id": "j1", "reason": reason},
        )
        self.assertEqual(list(printed), ["event", "package_id", "job_id", "reason"])

    def assert_nothing_done_for_the_job(self, backend: Backend):
        """檢查略過的執行沒有碰任務：沒有呼叫任務服務與任何函式、沒有讀任務、沒有請求圖片、沒有 ZIP、沒有保存打包 log"""
        self.assertEqual(backend.lambda_client.sync_invocations, [])
        self.assertEqual(backend.lambda_client.invocations, [])
        self.assertEqual(backend.s3.calls_to("get_object", JOB_KEY), [])
        self.assertEqual(backend.images.client_options, [])
        self.assertEqual(backend.images.requested_urls, [])
        self.assertEqual(backend.s3.calls_to("upload_file"), [])
        self.assertNotIn(ZIP_KEY, backend.s3.keys())
        self.assertNotIn(LOG_KEY, backend.s3.keys())


class PackageClaimWorkerTest(PackageClaimTestCase):
    """經打包服務入口執行打包 worker：認領的欄位、略過的執行，以及認領時的各種寫入結果"""

    # spectra-scenario: backend-image-packaging / Claim a new package
    def test_claim_a_new_package_before_the_job_service_is_called(self):
        """打包 p1 在 1900000001 以 request id req-1 執行：任務服務讀任務時，打包文件已經帶著三個認領欄位

        用 before_operation 在任務服務讀任務文件的那一刻，記下當時保存的打包文件；認領是第一次寫入打包文件，
        帶讀到的 ETag，而且在任務服務被呼叫之前就送出。打包最後完成（2 張），打包文件仍帶著那三個欄位。
        """
        stored = claimable_package()
        backend, read_etag = self.prepare(stored)
        stored_when_the_job_is_read: list[dict] = []

        def record_the_package_when_the_job_is_read(fake_s3, operation, key, params, call_number):
            """任務服務讀任務文件的那一刻，記下當時保存的打包文件"""
            if operation == "get_object" and key == JOB_KEY:
                stored_when_the_job_is_read.append(fake_s3.read_json(PACKAGE_KEY))

        backend.s3.before_operation = record_the_package_when_the_job_is_read

        output = self.run_worker(backend)

        # 任務服務只被呼叫一次；它讀任務的那一刻，打包文件已經帶著認領欄位，其他欄位原樣保留
        job_service_calls = backend.lambda_client.sync_invocations
        self.assertEqual([call.function_name for call in job_service_calls], [JOB_SERVICE_FUNCTION_NAME])
        self.assertEqual(len(stored_when_the_job_is_read), 1)
        claimed = stored_when_the_job_is_read[0]
        claim_token = claimed["worker_claim_token"]
        self.assert_lowercase_uuid_version_4(claim_token)
        self.assertEqual(
            claimed,
            {
                **stored,
                "worker_claimed_at": 1_900_000_001,
                "updated_at": 1_900_000_001,
                "worker_claim_token": claim_token,
                "worker_request_id": "req-1",
            },
        )
        # 認領是第一次寫入打包文件：帶讀到的 ETag 的條件寫入，送出的時間早於任務服務被呼叫的時間
        puts = backend.s3.calls_to("put_object", PACKAGE_KEY)
        self.assertEqual(puts[0].params["IfMatch"], read_etag)
        self.assertEqual(puts[0].json_body(), claimed)
        self.assertLess(puts[0].sequence, job_service_calls[0].sequence)
        # 打包照常完成，最後的打包文件仍帶著那三個欄位
        final = backend.s3.read_json(PACKAGE_KEY)
        self.assertEqual(final["status"], "completed")
        self.assertEqual(final["result"]["file_count"], 2)
        self.assertEqual(final["worker_claimed_at"], 1_900_000_001)
        self.assertEqual(final["worker_claim_token"], claim_token)
        self.assertEqual(final["worker_request_id"], "req-1")
        self.assertEqual(event_json_lines(output, WORKER_SKIPPED_EVENT), [])

    def test_claim_with_a_new_token_every_run_and_record_a_missing_request_id_as_null(self):
        """每次執行都產生新的認領代號（兩個打包各執行一次，代號不同）；context 沒有 aws_request_id 時，worker_request_id 記成 null"""
        tokens = []
        for case_name, context in (
            ("with_a_request_id", claim_context()),
            ("without_a_request_id", SimpleNamespace(function_name=PACKAGER_FUNCTION_NAME)),
        ):
            with self.subTest(case_name=case_name):
                backend, _ = self.prepare(claimable_package())

                self.run_worker(backend, context)

                final = backend.s3.read_json(PACKAGE_KEY)
                self.assertEqual(final["status"], "completed")
                self.assert_lowercase_uuid_version_4(final["worker_claim_token"])
                tokens.append(final["worker_claim_token"])
                self.assertIn("worker_request_id", final)
                if case_name == "with_a_request_id":
                    self.assertEqual(final["worker_request_id"], "req-1")
                else:
                    self.assertIsNone(final["worker_request_id"])
        self.assertEqual(len(set(tokens)), 2)

    # spectra-scenario: backend-image-packaging / Run the worker for a package without an integer deadline
    def test_run_the_worker_for_a_package_without_an_integer_deadline(self):
        """建立時還沒有期限的打包（沒有 expires_at）：照常認領並完成，完成後仍沒有 expires_at，沒有 package_failed 與 package_result_ignored"""
        self.clock.set(1_900_000_000)
        stored = {**claimable_package(expires_at=MISSING), "created_at": 1_700_000_000}
        backend, _ = self.prepare(stored)

        output = self.run_worker(backend)

        final = backend.s3.read_json(PACKAGE_KEY)
        self.assertEqual(final["status"], "completed")
        self.assertEqual(final["result"]["file_count"], 2)
        self.assertNotIn("expires_at", final)
        self.assertEqual(final["worker_claimed_at"], 1_900_000_000)
        self.assert_lowercase_uuid_version_4(final["worker_claim_token"])
        self.assertEqual(package_failed_lines(output), [])
        self.assertEqual(event_json_lines(output, RESULT_IGNORED_EVENT), [])
        self.assertEqual(event_json_lines(output, WORKER_SKIPPED_EVENT), [])

    # spectra-scenario: backend-image-packaging / Skip a run that cannot claim the package
    # spectra-scenario: backend-image-packaging / Skip a run that cannot claim the package / runs that do not claim
    def test_runs_that_do_not_claim(self):
        """範例表的 5 列：reason 與保存的打包等於表中的值，沒有 ZIP 與打包 log，沒有碰任務，標準輸出剛好一行 package_worker_skipped

        已到期限那一列另外多一次帶 ETag 的條件寫入與一行 package_failed（錯誤代碼 1004）；其餘列沒有任何 S3 寫入，打包文件不變。
        """
        self.clock.set(SKIP_TIME)
        for case in SKIP_CASES:
            with self.subTest(case_name=case.name):
                backend, etag = self.prepare(case.stored)

                output = self.run_worker(backend)

                self.assert_skipped_once(output, case.reason)
                self.assert_nothing_done_for_the_job(backend)
                failed_lines = package_failed_lines(output)
                if case.stored is None:
                    self.assertNotIn(PACKAGE_KEY, backend.s3.keys())
                    self.assertEqual(backend.s3.written_keys(), [])
                elif case.settles:
                    expected_stored = {
                        **case.stored,
                        "status": "failed",
                        "result": {"error": DEADLINE_EXCEEDED_ERROR},
                        "updated_at": 1_900_000_065,
                    }
                    self.assertEqual(backend.s3.read_json(PACKAGE_KEY), expected_stored)
                    self.assertEqual(backend.s3.written_keys(), [PACKAGE_KEY])
                    puts = backend.s3.calls_to("put_object", PACKAGE_KEY)
                    self.assertEqual(len(puts), 1)
                    self.assertEqual(puts[0].params["IfMatch"], etag)
                    self.assertEqual(len(failed_lines), 1)
                    self.assertEqual(json.loads(failed_lines[0]), EXPECTED_PACKAGE_FAILED_LINE)
                else:
                    self.assertEqual(backend.s3.read_json(PACKAGE_KEY), case.stored)
                    self.assertEqual(backend.s3.written_keys(), [])
                if not case.settles:
                    self.assertEqual(failed_lines, [])

    # spectra-scenario: backend-image-packaging / Skip a run that cannot claim the package
    def test_print_the_skipped_line_whatever_debug_mode_is(self):
        """不論 DEBUG_MODE 有沒有設定，略過的執行都印剛好一行 package_worker_skipped；沒設定時標準輸出只有這一行"""
        self.clock.set(SKIP_TIME)
        for case_name, debug_mode in (("unset", None), ("set", "1")):
            with self.subTest(case_name=case_name):
                backend, _ = self.prepare(claimed_by_another_run())

                with mock.patch.dict(os.environ):
                    os.environ.pop("DEBUG_MODE", None)
                    if debug_mode is not None:
                        os.environ["DEBUG_MODE"] = debug_mode
                    output = self.run_worker(backend)

                self.assert_skipped_once(output, "already_claimed")
                if debug_mode is None:
                    self.assertEqual(len(output.splitlines()), 1)

    # spectra-scenario: backend-image-packaging / Leave a retried run to the deadline
    def test_leave_a_retried_run_to_the_deadline(self):
        """第一次執行在 1900000001 認領後停掉；1900000065 重試的執行略過（already_claimed、不下載圖片），1900000180 查詢時收斂成 1004"""
        stored = claimed_by_another_run()
        backend, _ = self.prepare(stored)
        self.clock.set(SKIP_TIME)

        output = self.run_worker(backend)

        self.assert_skipped_once(output, "already_claimed")
        self.assert_nothing_done_for_the_job(backend)
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), stored)
        self.assertEqual(backend.s3.written_keys(), [])
        self.clock.set(1_900_000_180)

        response, status_output = query_status(backend)

        self.assertEqual(response["statusCode"], 500)
        self.assertEqual(
            response_body(response),
            {"package_id": "p1", "status": "failed", "error": DEADLINE_EXCEEDED_ERROR},
        )
        self.assertEqual(len(package_failed_lines(status_output)), 1)

    # spectra-scenario: backend-image-packaging / Keep the earlier log when a repeated run is skipped
    def test_keep_the_earlier_log_when_a_repeated_run_is_skipped(self):
        """第一次執行完成並保存打包 log；同一個事件再執行一次時略過（not_processing），那份 log、打包文件與圖片請求都沒有變"""
        backend, _ = self.prepare(claimable_package())
        self.run_worker(backend)
        package_after_the_first_run = backend.s3.read_json(PACKAGE_KEY)
        self.assertEqual(package_after_the_first_run["status"], "completed")
        earlier_log = backend.s3.read_json(LOG_KEY)
        self.assertEqual(set(earlier_log), {"package_id", "logs"})
        self.assertEqual(earlier_log["package_id"], "p1")
        self.assertNotEqual(earlier_log["logs"], [])
        requested_after_the_first_run = list(backend.images.requested_urls)
        self.assertEqual(len(requested_after_the_first_run), 2)
        self.clock.set(SKIP_TIME)

        output = self.run_worker(backend)

        self.assert_skipped_once(output, "not_processing")
        self.assertEqual(backend.s3.read_json(LOG_KEY), earlier_log)
        self.assertEqual(len(backend.s3.calls_to("put_object", LOG_KEY)), 1)
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), package_after_the_first_run)
        self.assertEqual(backend.images.requested_urls, requested_after_the_first_run)
        self.assertEqual(len(backend.lambda_client.sync_invocations), 1)

    # spectra-scenario: backend-image-packaging / Continue a run whose own claim was already stored
    def test_continue_a_run_whose_own_claim_was_already_stored(self):
        """認領的寫入其實已經生效、回應卻遺失，重送被 S3 拒絕：重讀看到自己的認領，繼續執行，不印 package_worker_skipped

        用 before_operation 在認領的 put_object 送出之前，先把這次請求的本文存進 S3（ETag 因此改變），
        模擬第一次寫入已生效；這次送出的條件寫入因為 ETag 不符被 S3 拒絕。worker 重讀後看到自己的認領代號，
        不再寫入，任務服務只被呼叫一次，打包完成（2 張），打包文件裡的認領代號就是第一次寫入的那一個。
        """
        stored = claimable_package()
        backend, _ = self.prepare(stored)
        claim_bodies: list[dict] = []

        def store_the_claim_before_the_write_arrives(fake_s3, operation, key, params, call_number):
            """第一次條件寫入（認領）送出之前，先把這次請求的本文存進 S3"""
            if operation == "put_object" and key == PACKAGE_KEY and "IfMatch" in params and not claim_bodies:
                body = params["Body"]
                claim_bodies.append(json.loads(body.decode("utf-8") if isinstance(body, bytes) else body))
                fake_s3.seed_json(PACKAGE_KEY, claim_bodies[0])

        backend.s3.before_operation = store_the_claim_before_the_write_arrives

        output = self.run_worker(backend)

        self.assertEqual(len(claim_bodies), 1)
        claim_token = claim_bodies[0]["worker_claim_token"]
        self.assert_lowercase_uuid_version_4(claim_token)
        self.assertEqual(event_json_lines(output, WORKER_SKIPPED_EVENT), [])
        self.assertEqual(len(backend.lambda_client.sync_invocations), 1)
        # 認領的條件寫入只送出一次（被拒絕的那一次），重讀之後沒有再寫一次
        conditional_puts = [call for call in backend.s3.calls_to("put_object", PACKAGE_KEY) if "IfMatch" in call.params]
        self.assertEqual(len(conditional_puts), 1)
        final = backend.s3.read_json(PACKAGE_KEY)
        self.assertEqual(final["status"], "completed")
        self.assertEqual(final["result"]["file_count"], 2)
        self.assertEqual(final["worker_claim_token"], claim_token)
        self.assertEqual(final["worker_claimed_at"], 1_900_000_001)
        self.assertEqual(final["worker_request_id"], "req-1")

    # spectra-scenario: backend-image-packaging / Skip a run whose claim keeps being rejected
    def test_skip_a_run_whose_claim_keeps_being_rejected(self):
        """每次認領的 put_object 送出之前，打包都被改動一次（仍是處理中、沒有認領）：3 次寫入都被拒絕，結果是 claim_conflict

        剛好 3 次條件寫入（各帶那一輪讀到的 ETag）、3 次讀取；略過、沒有碰任務，也沒有 ZIP 與打包 log，
        保存的打包是最後一次被改動的樣子（沒有被認領覆蓋），沒有 package_failed。
        """
        stored = claimable_package()
        backend, first_etag = self.prepare(stored)
        # 依序是：一開始保存的 ETag，以及每次被改動之後的 ETag
        etags = [first_etag]

        def change_the_package_while_it_stays_unclaimed(fake_s3, operation, key, params, call_number):
            """認領的 put_object 送出之前，把打包改一個不影響判斷的欄位（revision），ETag 因此改變，打包仍是處理中、沒有認領"""
            if operation == "put_object" and key == PACKAGE_KEY:
                etags.append(fake_s3.seed_json(PACKAGE_KEY, {**stored, "revision": len(etags)}))

        backend.s3.before_operation = change_the_package_while_it_stays_unclaimed

        output = self.run_worker(backend)

        self.assert_skipped_once(output, "claim_conflict")
        self.assert_nothing_done_for_the_job(backend)
        puts = backend.s3.calls_to("put_object", PACKAGE_KEY)
        self.assertEqual([put.params["IfMatch"] for put in puts], etags[:3])
        self.assertEqual(len(etags), 4)
        self.assertEqual(len(backend.s3.calls_to("get_object", PACKAGE_KEY)), 3)
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), {**stored, "revision": 3})
        self.assertEqual(package_failed_lines(output), [])

    # spectra-scenario: backend-image-packaging / Let Lambda retry when the claim cannot reach S3
    def test_let_lambda_retry_when_the_claim_cannot_reach_s3(self):
        """認領的 put_object 得到 SlowDown：這次呼叫以該例外結束，打包文件不變也沒有認領，不印 package_failed 與 package_worker_skipped

        沒有保存打包 log，沒有呼叫任務服務，也沒有請求圖片；認領的寫入只送出一次，沒有自己重試。
        """
        stored = claimable_package()
        backend, _ = self.prepare(stored)
        backend.s3.fail("put_object", PACKAGE_KEY, "SlowDown", 503)

        with contextlib.redirect_stdout(io.StringIO()) as output:
            with self.assertRaises(ClientError) as raised:
                backend.handle_event_at(Entry.PACKAGER, worker_event(), claim_context())

        self.assertEqual(raised.exception.response["Error"]["Code"], "SlowDown")
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), stored)
        self.assertEqual(len(backend.s3.calls_to("put_object", PACKAGE_KEY)), 1)
        self.assert_nothing_done_for_the_job(backend)
        self.assertEqual(package_failed_lines(output.getvalue()), [])
        self.assertEqual(event_json_lines(output.getvalue(), WORKER_SKIPPED_EVENT), [])


# 判斷順序的案例：(名稱, 事先保存的打包, 傳進去的認領代號, 預期的結果, 預期對打包文件的寫入次數)；現在時間一律是 1900000065。
# 前面的判斷先成立就不看後面的：狀態先於期限、期限先於已認領；只有期限是整數才算數（布林值、文字、沒有欄位都不算），
# 已認領要看 worker_claimed_at 是不是 null（欄位不存在也算 null）
CLAIM_ORDER_CASES = (
    (
        "completed_and_past_the_deadline_and_claimed",
        claimed_by_another_run(status="completed", expires_at=1_900_000_060),
        OWN_CLAIM_TOKEN,
        "not_processing",
        0,
    ),
    (
        "past_the_deadline_and_claimed",
        claimed_by_another_run(expires_at=1_900_000_060),
        OWN_CLAIM_TOKEN,
        "deadline_passed",
        1,
    ),
    ("claimed_by_another_run", claimed_by_another_run(), OWN_CLAIM_TOKEN, "already_claimed", 0),
    (
        "claimed_without_a_token",
        claimable_package(worker_claimed_at=1_900_000_001),
        OWN_CLAIM_TOKEN,
        "already_claimed",
        0,
    ),
    ("claimed_by_this_run", claimed_by_another_run(), OTHER_CLAIM_TOKEN, "claimed", 0),
    ("claim_time_is_null", claimable_package(worker_claimed_at=None), OWN_CLAIM_TOKEN, "claimed", 1),
    ("deadline_is_a_boolean", claimable_package(expires_at=True), OWN_CLAIM_TOKEN, "claimed", 1),
    ("deadline_is_text", claimable_package(expires_at="1900000060"), OWN_CLAIM_TOKEN, "claimed", 1),
    ("without_a_deadline", claimable_package(expires_at=MISSING), OWN_CLAIM_TOKEN, "claimed", 1),
)


class ClaimPackageRuleTest(PackageClaimTestCase):
    """packager.service.claim_package：判斷順序、寫入被搶先時重讀重判，以及誤用參數時明確失敗"""

    def claim(self, **overrides: Any) -> Any:
        """呼叫 claim_package（參數預設是 p1、OWN_CLAIM_TOKEN、req-1，可以用關鍵字覆蓋），回傳結果；呼叫期間印的東西丟掉"""
        arguments = {"package_id": PACKAGE_ID, "claim_token": OWN_CLAIM_TOKEN, "request_id": CLAIM_REQUEST_ID}
        with contextlib.redirect_stdout(io.StringIO()):
            return service.claim_package(**{**arguments, **overrides})

    def test_name_the_six_outcomes(self):
        """結果有六種，名稱與值固定：只有 claimed 代表可以繼續打包"""
        self.assertEqual(
            {member.name: member.value for member in service.PackageClaimOutcome},
            {
                "CLAIMED": "claimed",
                "PACKAGE_NOT_FOUND": "package_not_found",
                "NOT_PROCESSING": "not_processing",
                "DEADLINE_PASSED": "deadline_passed",
                "ALREADY_CLAIMED": "already_claimed",
                "CLAIM_CONFLICT": "claim_conflict",
            },
        )

    def test_decide_in_the_fixed_order(self):
        """依狀態、期限、已認領、寫入的順序判斷：每一列的結果、寫入次數與保存的打包都等於預期

        有寫入的列，寫入帶讀到的 ETag；認領的寫入只多四個認領欄位（worker_claimed_at 與 updated_at 都是現在時間），
        其他欄位原樣保留；收斂的寫入與狀態查詢收斂的內容相同。
        """
        self.clock.set(SKIP_TIME)
        for name, stored, claim_token, expected_outcome, expected_writes in CLAIM_ORDER_CASES:
            with self.subTest(case_name=name):
                backend = install_backend_fakes(self)
                etag = backend.s3.seed_json(PACKAGE_KEY, stored)

                outcome = self.claim(claim_token=claim_token)

                self.assertEqual(outcome, expected_outcome)
                puts = backend.s3.calls_to("put_object", PACKAGE_KEY)
                self.assertEqual(len(puts), expected_writes)
                if expected_writes:
                    self.assertEqual(puts[0].params["IfMatch"], etag)
                if expected_outcome == "deadline_passed":
                    expected_stored = {
                        **stored,
                        "status": "failed",
                        "result": {"error": DEADLINE_EXCEEDED_ERROR},
                        "updated_at": 1_900_000_065,
                    }
                elif expected_writes:
                    expected_stored = {
                        **stored,
                        "worker_claimed_at": 1_900_000_065,
                        "updated_at": 1_900_000_065,
                        "worker_claim_token": claim_token,
                        "worker_request_id": "req-1",
                    }
                else:
                    expected_stored = stored
                self.assertEqual(backend.s3.read_json(PACKAGE_KEY), expected_stored)

    def test_decide_again_when_another_run_claims_first(self):
        """認領的寫入被搶先（別的執行先認領了）：重讀重判，結果是 already_claimed，沒有第二次寫入，也沒有蓋掉別人的認領"""
        backend = install_backend_fakes(self)
        backend.s3.seed_json(PACKAGE_KEY, claimable_package())
        claimed_elsewhere = claimed_by_another_run()

        def another_run_claims_first(fake_s3, operation, key, params, call_number):
            """認領的 put_object 送出之前，別的執行先把打包寫成已認領"""
            if operation == "put_object" and key == PACKAGE_KEY:
                fake_s3.seed_json(PACKAGE_KEY, claimed_elsewhere)

        backend.s3.before_operation = another_run_claims_first

        outcome = self.claim()

        self.assertEqual(outcome, "already_claimed")
        self.assertEqual(len(backend.s3.calls_to("put_object", PACKAGE_KEY)), 1)
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), claimed_elsewhere)

    def test_decide_again_when_the_settling_write_is_taken_by_another_run(self):
        """已到期限、收斂的寫入被搶先（別的執行先把打包寫成完成）：重讀重判，結果是 not_processing，不印 package_failed，不再寫入"""
        self.clock.set(SKIP_TIME)
        backend = install_backend_fakes(self)
        stored = claimable_package("processing", 1_900_000_060)
        backend.s3.seed_json(PACKAGE_KEY, stored)
        completed = {**stored, "status": "completed", "result": {"file_count": 2, "file_size": 1234}}

        def complete_before_the_settling_write(fake_s3, operation, key, params, call_number):
            """收斂的 put_object 送出之前，別的執行先把打包寫成完成"""
            if operation == "put_object" and key == PACKAGE_KEY:
                fake_s3.seed_json(PACKAGE_KEY, completed)

        backend.s3.before_operation = complete_before_the_settling_write

        with contextlib.redirect_stdout(io.StringIO()) as output:
            outcome = service.claim_package(PACKAGE_ID, claim_token=OWN_CLAIM_TOKEN, request_id=CLAIM_REQUEST_ID)

        self.assertEqual(outcome, "not_processing")
        self.assertEqual(len(backend.s3.calls_to("put_object", PACKAGE_KEY)), 1)
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), completed)
        self.assertEqual(package_failed_lines(output.getvalue()), [])

    def test_give_up_after_three_rejected_settling_writes(self):
        """已到期限、收斂的寫入連續 3 次被搶先（打包每次都被改動、仍然過了期限）：結果是 claim_conflict，不印 package_failed"""
        self.clock.set(SKIP_TIME)
        backend = install_backend_fakes(self)
        stored = claimable_package("processing", 1_900_000_060)
        backend.s3.seed_json(PACKAGE_KEY, stored)
        revisions: list[int] = []

        def change_the_package_while_it_stays_expired(fake_s3, operation, key, params, call_number):
            """收斂的 put_object 送出之前，把打包改一個不影響判斷的欄位（revision），ETag 因此改變，打包仍是過了期限的處理中"""
            if operation == "put_object" and key == PACKAGE_KEY:
                revisions.append(len(revisions) + 1)
                fake_s3.seed_json(PACKAGE_KEY, {**stored, "revision": revisions[-1]})

        backend.s3.before_operation = change_the_package_while_it_stays_expired

        with contextlib.redirect_stdout(io.StringIO()) as output:
            outcome = service.claim_package(PACKAGE_ID, claim_token=OWN_CLAIM_TOKEN, request_id=CLAIM_REQUEST_ID)

        self.assertEqual(outcome, "claim_conflict")
        self.assertEqual(len(backend.s3.calls_to("put_object", PACKAGE_KEY)), 3)
        self.assertEqual(len(backend.s3.calls_to("get_object", PACKAGE_KEY)), 3)
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), {**stored, "revision": 3})
        self.assertEqual(package_failed_lines(output.getvalue()), [])

    def test_do_not_hide_other_s3_errors_while_claiming(self):
        """讀取打包文件時 S3 回 AccessDenied（不是條件衝突）：例外原樣往外拋，沒有任何寫入"""
        backend = install_backend_fakes(self)
        backend.s3.seed_json(PACKAGE_KEY, claimable_package())
        backend.s3.fail("get_object", PACKAGE_KEY, "AccessDenied", 403)

        with self.assertRaises(ClientError) as raised:
            self.claim()

        self.assertEqual(raised.exception.response["Error"]["Code"], "AccessDenied")
        self.assertEqual(backend.s3.calls_to("put_object"), [])

    def test_take_the_claim_token_and_request_id_only_by_keyword(self):
        """claim_token 與 request_id 只能用關鍵字傳入：和同為字串的 package_id 放反的錯誤不會默默通過，什麼都沒有讀寫"""
        backend = install_backend_fakes(self)
        backend.s3.seed_json(PACKAGE_KEY, claimable_package())

        with self.assertRaises(TypeError):
            service.claim_package(PACKAGE_ID, OWN_CLAIM_TOKEN, CLAIM_REQUEST_ID)
        with self.assertRaises(TypeError):
            service.claim_package(PACKAGE_ID, OWN_CLAIM_TOKEN, request_id=CLAIM_REQUEST_ID)
        with self.assertRaises(TypeError):
            service.claim_package(PACKAGE_ID, claim_token=OWN_CLAIM_TOKEN)

        self.assertEqual(backend.s3.calls, [])

    def test_reject_arguments_of_the_wrong_kind_before_reading_s3(self):
        """package_id 或 claim_token 不是字串、request_id 不是字串也不是 None：TypeError；package_id 或 claim_token 是空字串：ValueError

        空的認領代號或 None 寫進打包文件，之後任何同樣空值的呼叫都會被當成同一次執行，所以一律在讀寫之前擋下。
        """
        backend = install_backend_fakes(self)
        backend.s3.seed_json(PACKAGE_KEY, claimable_package())
        wrong_arguments = (
            ("package_id_is_none", TypeError, {"package_id": None}),
            ("package_id_is_a_number", TypeError, {"package_id": 1}),
            ("package_id_is_bytes", TypeError, {"package_id": b"p1"}),
            ("package_id_is_empty", ValueError, {"package_id": ""}),
            ("claim_token_is_none", TypeError, {"claim_token": None}),
            ("claim_token_is_a_number", TypeError, {"claim_token": 1}),
            ("claim_token_is_bytes", TypeError, {"claim_token": OWN_CLAIM_TOKEN.encode()}),
            ("claim_token_is_empty", ValueError, {"claim_token": ""}),
            ("request_id_is_a_number", TypeError, {"request_id": 5}),
            ("request_id_is_a_boolean", TypeError, {"request_id": True}),
            ("request_id_is_bytes", TypeError, {"request_id": b"req-1"}),
        )
        for case_name, error_type, overrides in wrong_arguments:
            with self.subTest(case_name=case_name):
                with self.assertRaises(error_type):
                    self.claim(**overrides)

        self.assertEqual(backend.s3.calls, [])
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), claimable_package())


if __name__ == "__main__":
    unittest.main()
