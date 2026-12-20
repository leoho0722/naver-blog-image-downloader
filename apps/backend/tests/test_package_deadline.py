"""打包期限收斂的測試：驗證 spec backend-image-packaging 的需求「Packages settle to failed after their deadline」

打包服務回答 GET /api/packages/{package_id} 時，讀到處理中、expires_at 是整數而且已到期限的打包，
要先把它存成失敗（錯誤代碼 1004）再回答，只印一行 package_failed；寫入以讀取時的 ETag 條件寫入，
被別人搶先就重讀重判，最多 3 次，3 次都被搶先時回答最後一次讀到的打包，不以錯誤結束。

涵蓋三段：
- 路由層的行為：範例表 package states at the deadline 的 8 列、只印一次、先被 worker 寫入結果、每次寫入都被搶先
  （以 FakeS3 的 before_operation 在收斂的 put_object 送出之前改動保存的文件，讓 ETag 真的改變，條件寫入才會被 S3 拒絕）
- 補充：保留其他欄位、整數秒、重讀時打包不見了、其他 S3 錯誤不被吞掉、不論 DEBUG_MODE 都會印紀錄
- 打包服務內部給打包 worker 重用的兩個私有函式：_deadline_reached 與 _settle_expired_package 的判斷與誤用

S3 與 Lambda 都是記憶體替身，不會連到真正的 AWS；時間用固定時鐘。
"""

import contextlib
import io
import json
import os
import unittest
from dataclasses import dataclass
from typing import Any
from unittest import mock

from botocore.exceptions import ClientError
from flow_fakes import api_request, event_json_lines, freeze_time, response_body
from flow_wiring import Backend, Entry, install_backend_fakes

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


if __name__ == "__main__":
    unittest.main()
