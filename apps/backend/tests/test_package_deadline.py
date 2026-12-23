"""打包期限收斂的測試：驗證 spec backend-image-packaging 的需求「Packages settle to failed after their deadline」、
「Each package runs its worker at most once」與「The package worker stores its outcome only while it holds the package」

打包服務回答 GET /api/packages/{package_id} 時，讀到處理中、expires_at 是整數而且已到期限的打包，
要先把它存成失敗（錯誤代碼 1004）再回答，只印一行 package_failed；寫入以讀取時的 ETag 條件寫入，
被別人搶先就重讀重判，最多 3 次，3 次都被搶先時回答最後一次讀到的打包，不以錯誤結束。

涵蓋七段：
- 路由層的行為：範例表 package states at the deadline 的 8 列、只印一次、先被 worker 寫入結果、每次寫入都被搶先
  （以 FakeS3 的 before_operation 在收斂的 put_object 送出之前改動保存的文件，讓 ETag 真的改變，條件寫入才會被 S3 拒絕）
- 補充：保留其他欄位、整數秒、重讀時打包不見了、其他 S3 錯誤不被吞掉、不論 DEBUG_MODE 都會印紀錄
- 打包服務內部給打包 worker 重用的兩個私有函式：_deadline_reached 與 _settle_expired_package 的判斷與誤用
- 打包 worker 開始時的認領（需求 Each package runs its worker at most once）：經打包服務入口執行 worker，
  驗證認領欄位在任務服務被呼叫之前寫入、範例表 runs that do not claim 的 5 列、重試的執行留給期限收斂、
  略過的執行不蓋掉前一次的 log、自己的認領已寫入時繼續執行、認領一直被搶先時略過、
  認領出錯時以同一個代號再認領一次、兩次都出錯才讓 Lambda 重試
- 認領的規則本身：packager.service.claim_package 的判斷順序、收斂被搶先時重讀重判，以及誤用參數時明確失敗
- 打包 worker 結束時保存結果（經打包服務入口執行 worker）：範例表 outcome writes 的 5 列、結果被略過時仍保存打包 log、
  自己已經寫入的結果視為已保存、寫入一直被搶先時略過，以及認領之後每一種失敗的結果都經條件寫入、被略過時印 package_result_ignored
- 保存結果的規則本身：packager.service.store_worker_result 的判斷順序、寫入被搶先時重讀重判，以及誤用參數時明確失敗

S3 與 Lambda 都是記憶體替身，不會連到真正的 AWS；時間用固定時鐘。
"""

import contextlib
import io
import json
import os
import unittest
from collections.abc import Callable
from dataclasses import dataclass
from types import SimpleNamespace
from typing import Any
from unittest import mock

from botocore.exceptions import ClientError, EndpointConnectionError
from flow_fakes import (
    api_request,
    assert_lowercase_uuid_version_4,
    event_json_lines,
    freeze_time,
    lambda_context,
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

from data_models import PackageStatus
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
# 直接呼叫 _settle_expired_package 的測試所用的收斂代號：小寫的 UUID 第 4 版，逐字寫出
SETTLEMENT_TOKEN = "7c1e5a90-2b3d-4f68-9a7b-1c2d3e4f5a6b"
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


def request_document(params: dict) -> Any:
    """把 put_object 這次請求的本文（Body）解析成 JSON"""
    body = params["Body"]
    return json.loads(body.decode("utf-8") if isinstance(body, bytes) else body)


def before_first_write_of(status: str, action: Callable[[Any, dict], None]) -> Callable[..., None]:
    """做出 S3 替身的 before_operation：第一次把打包 p1 寫成指定狀態的 put_object 送出之前，執行一次 action

    Args:
        status: 這次請求的本文要是哪一種打包狀態（processing 是認領，failed 是收斂或失敗的結果，completed 是完成的結果）
        action: 要執行的動作，參數是 S3 替身與這次請求的本文；拋出例外就代表這次呼叫沒有收到回應
    """
    done: list[bool] = []

    def hook(fake_s3, operation, key, params, call_number):
        """只在第一次符合的 put_object 執行 action，之後不再介入"""
        if operation != "put_object" or key != PACKAGE_KEY or done:
            return
        document = request_document(params)
        if document["status"] == status:
            done.append(True)
            action(fake_s3, document)

    return hook


def store_without_an_answer(fake_s3, document: dict) -> None:
    """寫入其實已經存進 S3、只是沒收到回應：先存進這次請求的本文，SDK 重送的同一個寫入接著因為 ETag 已改變而被拒絕"""
    fake_s3.seed_json(PACKAGE_KEY, document)


def store_then_disconnect(fake_s3, document: dict) -> None:
    """寫入其實已經存進 S3，但連線中斷：先存進這次請求的本文，再讓這次呼叫以連線錯誤結束"""
    fake_s3.seed_json(PACKAGE_KEY, document)
    raise EndpointConnectionError(endpoint_url="https://s3.invalid")


def delete_the_package(fake_s3, document: dict) -> None:
    """讀取之後、寫入之前，打包文件被刪除（例如生命週期規則清掉）；接著的條件寫入會得到 NoSuchKey"""
    fake_s3.delete(PACKAGE_KEY)


def stored_settlement_token(test_case: unittest.TestCase, backend: Backend) -> str:
    """取出保存的打包 p1 的收斂代號，並確認它是小寫的 UUID 第 4 版

    代號由收斂它的那次呼叫產生，測試事先不知道它的值，所以從保存的打包文件取出，再用來組出預期的打包文件。
    """
    token = backend.s3.read_json(PACKAGE_KEY).get("settlement_token")
    assert_lowercase_uuid_version_4(test_case, token)
    return token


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
    # 預期保存的打包是否被收斂成失敗：True 時保存的文件是「原文件加上四個改變的欄位」，False 時與種子完全相同、也沒有任何寫入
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

        收斂的列，保存的文件剛好是「原文件加上 status、result、updated_at、settlement_token 四個改變的欄位」，只寫入一次而且帶讀到的 ETag；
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
                        "settlement_token": stored_settlement_token(self, backend),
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
        """收斂只改 status、result、updated_at 與 settlement_token：其他欄位（包括沒見過的欄位與巢狀內容）原樣保留，舊的 updated_at 被換成現在時間"""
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
            "settlement_token": stored_settlement_token(self, backend),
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
                "settlement_token": stored_settlement_token(self, backend),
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

    def test_settle_with_a_new_token_every_query(self):
        """每次狀態查詢都產生新的收斂代號：同樣逾期的打包各查詢一次，保存的代號不同，才分得出是不是自己收斂的"""
        tokens = []
        for _ in range(2):
            backend = install_backend_fakes(self)
            backend.s3.seed_json(PACKAGE_KEY, package_document("processing", 1_900_000_180))

            query_status(backend)

            tokens.append(stored_settlement_token(self, backend))
        self.assertEqual(len(set(tokens)), 2)

    # spectra-scenario: backend-image-packaging / 收斂的回應遺失時仍印一行
    def test_print_one_line_when_the_answer_to_the_settling_write_is_lost(self):
        """收斂已寫進 S3、回應遺失，重送被拒絕：重讀認出自己的收斂代號，補印剛好一行 package_failed，不再寫入

        回應是 500 與 1004 的訊息，欄位和一般的收斂相同，沒有 settlement_token。
        """
        backend = install_backend_fakes(self)
        stored = package_document("processing", 1_900_000_180)
        backend.s3.seed_json(PACKAGE_KEY, stored)
        backend.s3.before_operation = before_first_write_of("failed", store_without_an_answer)

        response, output = query_status(backend)

        self.assertEqual(response["statusCode"], 500)
        self.assertEqual(
            response_body(response), {"package_id": "p1", "status": "failed", "error": DEADLINE_EXCEEDED_ERROR}
        )
        self.assertEqual(
            [json.loads(line) for line in package_failed_lines(output)],
            [EXPECTED_PACKAGE_FAILED_LINE],
        )
        self.assertEqual(len(backend.s3.calls_to("put_object", PACKAGE_KEY)), 1)

    # spectra-scenario: backend-image-packaging / 別人先收斂時不重複印
    def test_print_nothing_when_another_query_settled_first(self):
        """另一次查詢在同一秒先收斂（內容完全相同，只有收斂代號不同）：這次回同樣的 500，但不印 package_failed、不再寫入"""
        backend = install_backend_fakes(self)
        backend.s3.seed_json(PACKAGE_KEY, package_document("processing", 1_900_000_180))

        def settle_in_another_query(fake_s3, document):
            """另一次查詢先收斂：和這次要寫的內容相同，收斂代號是別人的"""
            fake_s3.seed_json(PACKAGE_KEY, {**document, "settlement_token": SETTLEMENT_TOKEN})

        backend.s3.before_operation = before_first_write_of("failed", settle_in_another_query)

        response, output = query_status(backend)

        self.assertEqual(response["statusCode"], 500)
        self.assertEqual(response_body(response)["error"], DEADLINE_EXCEEDED_ERROR)
        self.assertEqual(package_failed_lines(output), [])
        self.assertEqual(len(backend.s3.calls_to("put_object", PACKAGE_KEY)), 1)
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY)["settlement_token"], SETTLEMENT_TOKEN)

    # spectra-scenario: backend-image-packaging / 收斂時打包已被刪除
    def test_answer_not_found_when_the_package_is_deleted_before_the_settling_write(self):
        """讀取之後打包文件被刪除，收斂的寫入得到 NoSuchKey：回 404，不印 package_failed，也沒有重新建立打包文件"""
        backend = install_backend_fakes(self)
        backend.s3.seed_json(PACKAGE_KEY, package_document("processing", 1_900_000_180))
        backend.s3.before_operation = before_first_write_of("failed", delete_the_package)

        response, output = query_status(backend)

        self.assertEqual(response["statusCode"], 404)
        self.assertEqual(response_body(response), {"error": PACKAGE_NOT_FOUND_ERROR})
        self.assertEqual(package_failed_lines(output), [])
        self.assertNotIn(PACKAGE_KEY, backend.s3.keys())

    def test_do_not_treat_an_empty_document_as_a_missing_package(self):
        """保存的打包文件是空的 {}：文件壞掉要看得到，這次呼叫以錯誤結束，不回 404；和文件缺少 status 的結果相同"""
        backend = install_backend_fakes(self)
        backend.s3.seed_json(PACKAGE_KEY, {})

        with contextlib.redirect_stdout(io.StringIO()):
            with self.assertRaises(KeyError):
                backend.handle_event_at(Entry.PACKAGER, status_event())

        self.assertEqual(backend.s3.calls_to("put_object"), [])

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
        """成功時：傳回並寫入「原文件加上四個改變的欄位」，寫入帶讀到的 ETag，印剛好一行 package_failed，傳進去的文件沒被改動"""
        backend = install_backend_fakes(self)
        stored = package_document("processing", 1_900_000_100)
        etag = backend.s3.seed_json(PACKAGE_KEY, stored)
        read_package = dict(stored)

        with contextlib.redirect_stdout(io.StringIO()) as output:
            settled = service._settle_expired_package(
                PACKAGE_ID, read_package, etag=etag, now=1_900_000_180, settlement_token=SETTLEMENT_TOKEN
            )

        expected = {
            **stored,
            "status": "failed",
            "result": {"error": DEADLINE_EXCEEDED_ERROR},
            "updated_at": 1_900_000_180,
            "settlement_token": SETTLEMENT_TOKEN,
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
                service._settle_expired_package(
                    PACKAGE_ID, stored, etag=read_etag, now=1_900_000_180, settlement_token=SETTLEMENT_TOKEN
                )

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
                        service._settle_expired_package(
                            PACKAGE_ID, package, etag='"etag-1"', now=1_900_000_180, settlement_token=SETTLEMENT_TOKEN
                        )

                self.assertEqual(backend.s3.calls, [])
                self.assertEqual(output.getvalue(), "")

    def test_reject_misused_arguments_before_writing(self):
        """etag、now 與 settlement_token 只能用關鍵字傳入（和同為字串的 package_id 放反就會失敗）；now 不是整數秒也拋出 TypeError；什麼都沒寫入"""
        backend = install_backend_fakes(self)
        package = package_document("processing", 1_900_000_100)
        etag = backend.s3.seed_json(PACKAGE_KEY, package)

        with contextlib.redirect_stdout(io.StringIO()) as output:
            with self.assertRaises(TypeError):
                service._settle_expired_package(PACKAGE_ID, package, etag, 1_900_000_180, SETTLEMENT_TOKEN)
            for now in (True, 1_900_000_180.0, "1900000180", None):
                with self.subTest(now=now):
                    with self.assertRaises(TypeError):
                        service._settle_expired_package(
                            PACKAGE_ID, package, etag=etag, now=now, settlement_token=SETTLEMENT_TOKEN
                        )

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
                service._settle_expired_package(
                    PACKAGE_ID, package, etag="", now=1_900_000_180, settlement_token=SETTLEMENT_TOKEN
                )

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
# 打包 worker 的結果被略過（沒有寫進打包文件）時印出的那一行紀錄的事件名稱
RESULT_IGNORED_EVENT = "package_result_ignored"
# 範例「Keep the stored package when the outcome arrives late」只打包第一張照片（completed with 1 image）時，
# 事件與打包文件的照片選擇
ONE_IMAGE_INDICES = [0]
# 範例「outcome writes」與其他結果寫入範例：這次執行認領、開始上傳 ZIP 的時間（UTC 秒），比任何範例列的現在時間都早
RESULT_RUN_TIME = 1_900_000_100
# 範例「outcome writes」第 2 列：狀態查詢把打包收斂成失敗的時間（UTC 秒），也是那一列的現在時間
STATUS_ROUTE_SETTLE_TIME = 1_900_000_190
# 結果寫入測試用的「完成」結果：1 張圖片，逐字寫出（不從後端取得）
COMPLETED_RESULT = {
    "file_count": 1,
    "file_size": 10,
    "download_url": "https://example.test/packages/p1/images.zip",
}
# 結果寫入測試用的「失敗」結果：所有圖片都下載失敗
ALL_DOWNLOADS_FAILED_RESULT = {"error": ALL_DOWNLOADS_FAILED_ERROR}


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


def claimed_by_this_run(**fields: Any) -> dict:
    """組出已經被這次執行（認領代號 OWN_CLAIM_TOKEN）認領的處理中打包 p1：認領時間是 1900000001，request id 是 req-1

    Args:
        **fields: 交給 claimable_package 的欄位，例如 status、result、expires_at
    """
    return claimable_package(
        worker_claimed_at=1_900_000_001,
        updated_at=1_900_000_001,
        worker_claim_token=OWN_CLAIM_TOKEN,
        worker_request_id=CLAIM_REQUEST_ID,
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


def one_image_worker_event() -> dict:
    """組出 p1 的打包 worker 事件：照片選擇是第一張（ONE_IMAGE_INDICES），打包完成時 file_count 是 1"""
    return {**worker_event(), "indices": list(ONE_IMAGE_INDICES)}


def printed_events(output: str, *events: str) -> list[dict]:
    """從標準輸出的文字，依印出的順序挑出 event 欄位是指定事件之一的 JSON 行，解析成 dict 回傳（其他行一律略過）

    Args:
        output: 標準輸出的文字
        *events: 要挑出的事件名稱
    """
    printed = []
    for line in output.splitlines():
        try:
            entry = json.loads(line)
        except ValueError:
            continue
        if isinstance(entry, dict) and entry.get("event") in events:
            printed.append(entry)
    return printed


def result_ignored_line(status: str, reason: str) -> dict:
    """組出預期的 package_result_ignored 紀錄：打包 p1、任務 j1，欄位與順序都固定

    Args:
        status: 這次執行想寫入的狀態（completed 或 failed）
        reason: 沒有寫進去的原因，也就是保存結果的結果
    """
    return {
        "event": "package_result_ignored",
        "package_id": "p1",
        "job_id": "j1",
        "status": status,
        "reason": reason,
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

    def run_worker(self, backend: Backend, context: Any = None, event: dict | None = None) -> str:
        """把 p1 的打包 worker 事件交給打包服務的入口，回傳這次呼叫印到標準輸出的文字

        入口執行 worker 不回傳值；worker 若拋出例外，這裡不攔截，測試會直接失敗。

        Args:
            backend: 接好替身的後端
            context: Lambda context；沒給時是 request id 為 req-1 的打包服務 context
            event: 要交給入口的 worker 事件；沒給時是 worker_event()（打包全部照片）
        """
        lambda_context_of_the_run = claim_context() if context is None else context
        event_of_the_run = worker_event() if event is None else event
        with contextlib.redirect_stdout(io.StringIO()) as output:
            result = backend.handle_event_at(Entry.PACKAGER, event_of_the_run, lambda_context_of_the_run)
        self.assertIsNone(result)
        return output.getvalue()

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
        assert_lowercase_uuid_version_4(self, claim_token)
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
                assert_lowercase_uuid_version_4(self, final["worker_claim_token"])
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
        assert_lowercase_uuid_version_4(self, final["worker_claim_token"])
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
                        "settlement_token": stored_settlement_token(self, backend),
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
        assert_lowercase_uuid_version_4(self, claim_token)
        self.assertEqual(event_json_lines(output, WORKER_SKIPPED_EVENT), [])
        self.assertEqual(len(backend.lambda_client.sync_invocations), 1)
        # 認領的條件寫入（本文的狀態還是 processing）只送出一次（被拒絕的那一次），重讀之後沒有再寫一次；
        # 之後保存結果的條件寫入（本文的狀態是 completed）是另一次寫入，不算在認領裡
        claim_puts = [
            call
            for call in backend.s3.calls_to("put_object", PACKAGE_KEY)
            if "IfMatch" in call.params and call.json_body()["status"] == "processing"
        ]
        self.assertEqual(len(claim_puts), 1)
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
        """每次認領的 put_object 都得到 SlowDown：以同一個代號認領兩次之後，這次呼叫以該例外結束，打包文件不變也沒有認領

        不印 package_failed 與 package_worker_skipped，沒有保存打包 log，沒有呼叫任務服務，也沒有請求圖片。
        """
        stored = claimable_package()
        backend, _ = self.prepare(stored)
        backend.s3.fail("put_object", PACKAGE_KEY, "SlowDown", 503)

        with contextlib.redirect_stdout(io.StringIO()) as output:
            with self.assertRaises(ClientError) as raised:
                backend.handle_event_at(Entry.PACKAGER, worker_event(), claim_context())

        self.assertEqual(raised.exception.response["Error"]["Code"], "SlowDown")
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), stored)
        puts = backend.s3.calls_to("put_object", PACKAGE_KEY)
        self.assertEqual(len(puts), 2)
        self.assertEqual(len({put.json_body()["worker_claim_token"] for put in puts}), 1)
        self.assertEqual({put.json_body()["worker_request_id"] for put in puts}, {"req-1"})
        self.assert_nothing_done_for_the_job(backend)
        self.assertEqual(package_failed_lines(output.getvalue()), [])
        self.assertEqual(event_json_lines(output.getvalue(), WORKER_SKIPPED_EVENT), [])

    # spectra-scenario: backend-image-packaging / 第一次認領出錯，再認領一次就成功
    # spectra-scenario: backend-image-packaging / 第一次認領出錯，再認領一次就成功 / 第一次認領的情況
    def test_claim_again_after_the_first_claim_failed(self):
        """範例表的 3 列：第一次認領時讀取或寫入得到 SlowDown，或已寫入但連線中斷；再認領一次之後照常打包（2 張）

        兩次認領用同一個代號，所以已寫入的那一列認得出是自己的，沒有第二次認領的寫入；不印 package_worker_skipped。
        """

        def fail_the_first_read(backend: Backend) -> None:
            """第一次讀取打包狀態得到 SlowDown"""
            backend.s3.fail("get_object", PACKAGE_KEY, "SlowDown", 503, times=1)

        def fail_the_first_write(backend: Backend) -> None:
            """第一次寫入認領得到 SlowDown"""
            backend.s3.fail("put_object", PACKAGE_KEY, "SlowDown", 503, times=1)

        def lose_the_first_answer(backend: Backend) -> None:
            """認領已寫進 S3，但連線中斷"""
            backend.s3.before_operation = before_first_write_of("processing", store_then_disconnect)

        # 每一列：名稱、第一次認領的安排、預期送出的認領寫入次數（含失敗的那一次）
        cases = (
            ("read_fails", fail_the_first_read, 1),
            ("write_fails", fail_the_first_write, 2),
            ("answer_is_lost", lose_the_first_answer, 1),
        )
        for case_name, arrange, claim_writes in cases:
            with self.subTest(case_name=case_name):
                backend, _ = self.prepare(claimable_package())
                arrange(backend)

                output = self.run_worker(backend)

                final = backend.s3.read_json(PACKAGE_KEY)
                self.assertEqual(final["status"], "completed")
                self.assertEqual(final["result"]["file_count"], 2)
                self.assertEqual(event_json_lines(output, WORKER_SKIPPED_EVENT), [])
                self.assertEqual(package_failed_lines(output), [])
                claims = [
                    call.json_body()
                    for call in backend.s3.calls_to("put_object", PACKAGE_KEY)
                    if call.json_body()["status"] == "processing"
                ]
                self.assertEqual(len(claims), claim_writes)
                self.assertEqual({claim["worker_claim_token"] for claim in claims}, {final["worker_claim_token"]})
                # 再認領一次時也帶同一個 request id，才能從打包文件對到這次執行的 REPORT 行
                self.assertEqual({claim["worker_request_id"] for claim in claims}, {"req-1"})
                self.assertEqual(final["worker_request_id"], "req-1")

    # spectra-scenario: backend-image-packaging / 認領時收斂的回應遺失仍印一行
    # spectra-scenario: backend-image-packaging / 認領時收斂的回應遺失仍印一行 / 沒有收到回應之後
    def test_print_one_line_when_the_answer_to_the_settling_write_is_lost_while_claiming(self):
        """範例表的 2 列：認領時收斂已寫進 S3、沒收到回應，SDK 重送被拒絕，或連線中斷後再認領一次

        兩列都剛好一行 package_failed（1004）與一行 deadline_passed 的 package_worker_skipped，沒有呼叫任務服務，也沒有第二次寫入。
        """
        for case_name, lose_the_answer in (
            ("sdk_sends_again", store_without_an_answer),
            ("connection_drops", store_then_disconnect),
        ):
            with self.subTest(case_name=case_name):
                self.clock.set(SKIP_TIME)
                backend, _ = self.prepare(claimable_package("processing", 1_900_000_060))
                backend.s3.before_operation = before_first_write_of("failed", lose_the_answer)

                output = self.run_worker(backend)

                self.assertEqual(
                    [json.loads(line) for line in package_failed_lines(output)],
                    [EXPECTED_PACKAGE_FAILED_LINE],
                )
                self.assert_skipped_once(output, "deadline_passed")
                self.assert_nothing_done_for_the_job(backend)
                self.assertEqual(len(backend.s3.calls_to("put_object", PACKAGE_KEY)), 1)

    # spectra-scenario: backend-image-packaging / request id 不是字串時照常打包
    # spectra-scenario: backend-image-packaging / request id 不是字串時照常打包 / request id 的值
    def test_package_whatever_the_request_id_is(self):
        """範例表的 5 列：request id 是字串才照抄，沒有這個屬性或不是字串時記成 null，打包都照常完成"""
        cases = (
            ("text", {"aws_request_id": "req-1"}, "req-1"),
            ("missing", {}, None),
            ("number", {"aws_request_id": 12345}, None),
            ("bytes", {"aws_request_id": b"req-1"}, None),
            ("boolean", {"aws_request_id": True}, None),
        )
        for case_name, attributes, expected in cases:
            with self.subTest(case_name=case_name):
                backend, _ = self.prepare(claimable_package())

                self.run_worker(backend, SimpleNamespace(function_name=PACKAGER_FUNCTION_NAME, **attributes))

                final = backend.s3.read_json(PACKAGE_KEY)
                self.assertEqual(final["status"], "completed")
                self.assertEqual(final["worker_request_id"], expected)

    # spectra-scenario: backend-image-packaging / 認領時打包已被刪除
    def test_skip_when_the_package_is_deleted_before_the_claim_is_written(self):
        """讀取之後打包文件被刪除，認領的寫入得到 NoSuchKey：印一行 package_not_found 的略過，沒有重新建立打包文件"""
        backend, _ = self.prepare(claimable_package())
        backend.s3.before_operation = before_first_write_of("processing", delete_the_package)

        output = self.run_worker(backend)

        self.assert_skipped_once(output, "package_not_found")
        self.assert_nothing_done_for_the_job(backend)
        self.assertNotIn(PACKAGE_KEY, backend.s3.keys())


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
    ("claimed_by_this_run", claimed_by_this_run(), OWN_CLAIM_TOKEN, "claimed", 0),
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
                        "settlement_token": claim_token,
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


# ── 打包 worker 結束時保存結果（需求 The package worker stores its outcome only while it holds the package）──


@dataclass
class UploadObservation:
    """worker 開始上傳 ZIP 的那一刻（保存結果之前），測試記下的打包文件"""

    # 認領之後、被測試改動之前保存的打包文件；worker 還沒走到上傳時是 None
    claimed: dict | None = None
    # 被測試改動之後保存的打包文件；打包文件被刪掉，或 worker 還沒走到上傳時是 None
    changed: dict | None = None
    # 被測試改動之後保存的打包文件的 ETag；打包文件被刪掉，或 worker 還沒走到上傳時是 None
    etag: str | None = None


def keep_the_package(claimed: dict) -> dict:
    """範例列「處理中、由這次執行認領」：打包文件維持認領之後的樣子"""
    return claimed


def settle_like_the_status_route(claimed: dict) -> dict:
    """範例列「已失敗，錯誤代碼 1004，由狀態查詢收斂」：打包文件被改成狀態查詢收斂之後的樣子（時間是 1900000190）"""
    return {
        **claimed,
        "status": "failed",
        "result": {"error": DEADLINE_EXCEEDED_ERROR},
        "updated_at": STATUS_ROUTE_SETTLE_TIME,
    }


def hand_the_claim_to_another_run(claimed: dict) -> dict:
    """範例列「處理中、worker_claim_token 是另一次執行的」：打包文件的認領代號被換成另一次執行的"""
    return {**claimed, "worker_claim_token": OTHER_CLAIM_TOKEN}


def remove_the_package(claimed: dict) -> None:
    """範例列「打包文件已被移除」：回傳 None，代表把打包文件刪掉"""
    return None


@dataclass(frozen=True)
class OutcomeWriteCase:
    """範例表 outcome writes 的一列：保存結果時打包文件是什麼狀態、現在幾點，以及保存之後的打包文件與印出的紀錄"""

    # 這一列的名稱，給子測試辨認
    name: str
    # worker 上傳 ZIP 時，把認領之後保存的打包文件改成這一列的狀態；回傳 None 代表把打包文件刪掉
    change: Callable[[dict], dict | None]
    # 這一列的現在時間（UTC 秒）：worker 上傳 ZIP 時，時鐘被調到這個時間
    now: int
    # 預期保存之後的打包文件：completed 是寫入了 1 張圖片的完成結果、unchanged 是和改動之後完全相同、
    # failure_at_the_deadline 是被收斂成 1004 的失敗、removed 是打包文件仍不存在
    kept: str
    # 預期 package_result_ignored 的 reason；None 代表沒有這一行
    reason: str | None
    # 預期標準輸出裡 package_failed（錯誤代碼 1004）的行數
    failed_lines: int


# 範例表 outcome writes 的 5 列（每列的 worker 都是在 1900000100 認領、上傳 ZIP 時才把時間調到這一列的現在時間）
OUTCOME_WRITE_CASES = (
    OutcomeWriteCase(
        name="claimed_by_this_run_before_the_deadline",
        change=keep_the_package,
        now=1_900_000_150,
        kept="completed",
        reason=None,
        failed_lines=0,
    ),
    OutcomeWriteCase(
        name="failed_by_the_status_route",
        change=settle_like_the_status_route,
        now=1_900_000_190,
        kept="unchanged",
        reason="not_processing",
        failed_lines=0,
    ),
    OutcomeWriteCase(
        name="claimed_by_another_run",
        change=hand_the_claim_to_another_run,
        now=1_900_000_150,
        kept="unchanged",
        reason="claim_mismatch",
        failed_lines=0,
    ),
    OutcomeWriteCase(
        name="claimed_by_this_run_at_the_deadline",
        change=keep_the_package,
        now=1_900_000_180,
        kept="failure_at_the_deadline",
        reason="deadline_passed",
        failed_lines=1,
    ),
    OutcomeWriteCase(
        name="removed",
        change=remove_the_package,
        now=1_900_000_150,
        kept="removed",
        reason="package_not_found",
        failed_lines=0,
    ),
)


def change_nothing(backend: Backend) -> None:
    """不改動任何東西：這一種失敗的原因在 worker 事件本身（例如照片選擇超出範圍）"""


def remove_the_job(backend: Backend) -> None:
    """安排失敗：任務 j1 不存在"""
    backend.s3.delete(JOB_KEY)


def leave_the_job_processing(backend: Backend) -> None:
    """安排失敗：任務 j1 還在處理中（期限還沒到），不能打包"""
    backend.s3.seed_json(JOB_KEY, {**completed_job_document(), "status": "processing", "result": None})


def remove_the_job_deadline(backend: Backend) -> None:
    """安排失敗：處理中的任務 j1 沒有整數的 expires_at，任務資料格式錯誤"""
    job = {**completed_job_document(), "status": "processing", "result": None}
    del job["expires_at"]
    backend.s3.seed_json(JOB_KEY, job)


def throttle_the_job_service(backend: Backend) -> None:
    """安排失敗：打包 worker 呼叫任務服務時被 Lambda 節流"""
    backend.lambda_client.throttle_next_call(function_name=JOB_SERVICE_FUNCTION_NAME)


def break_the_job_service_answer(backend: Backend) -> None:
    """安排失敗：任務服務回傳的內容不是 JSON 物件，worker 讀不懂"""
    backend.lambda_client.respond_to_next_call_with(b"[]", function_name=JOB_SERVICE_FUNCTION_NAME)


def remove_the_job_result(backend: Backend) -> None:
    """安排失敗：任務 j1 已完成，但沒有保存結果"""
    backend.s3.seed_json(JOB_KEY, {**completed_job_document(), "result": None})


def fail_every_download(backend: Backend) -> None:
    """安排失敗：兩張圖片的網址都回 404，所有圖片下載失敗"""
    for image_url in CLAIM_IMAGE_URLS:
        backend.images.serve(image_url, b"", status=404)


def deny_the_zip_upload(backend: Backend) -> None:
    """安排失敗：ZIP 上傳到 S3 時被拒絕（AccessDenied），假 S3 照 boto3 的做法包成 S3UploadFailedError"""
    backend.s3.fail("upload_file", ZIP_KEY, "AccessDenied", 403)


# ZIP 上傳被拒絕時，標準輸出 package_failed 紀錄的完整內容（錯誤代碼 1002）
UPLOAD_FAILED_LINE = {
    "event": "package_failed",
    "package_id": "p1",
    "job_id": "j1",
    "error_type": "S3UploadFailedError",
    "error_code": 1002,
    "error_meaning": "ZIP 上傳到 S3 失敗",
}


@dataclass(frozen=True)
class LateFailureCase:
    """認領之後的一種失敗結果：怎麼讓 worker 走到這種失敗，以及它印不印 package_failed"""

    # 這一種失敗的名稱，給子測試辨認
    name: str
    # 安排 worker 走到這種失敗的函式，參數是後端
    arrange: Callable[[Backend], None]
    # worker 事件的照片選擇；None 代表全部
    indices: list[int] | None
    # 預期標準輸出的 package_failed 紀錄；None 代表這種失敗不是非預期失敗，不印
    package_failed: dict | None


# 認領之後 worker 會保存的每一種失敗結果：取任務失敗的各種訊息（不存在、尚未完成、格式錯誤、被節流、其他失敗）、
# 任務沒有結果、沒有可打包的圖片、所有圖片下載失敗，以及非預期的失敗
LATE_FAILURE_CASES = (
    LateFailureCase(
        name="job_missing",
        arrange=remove_the_job,
        indices=None,
        package_failed=None,
    ),
    LateFailureCase(
        name="job_still_processing",
        arrange=leave_the_job_processing,
        indices=None,
        package_failed=None,
    ),
    LateFailureCase(
        name="job_malformed",
        arrange=remove_the_job_deadline,
        indices=None,
        package_failed=None,
    ),
    LateFailureCase(
        name="job_service_throttled",
        arrange=throttle_the_job_service,
        indices=None,
        package_failed=None,
    ),
    LateFailureCase(
        name="job_service_answer_broken",
        arrange=break_the_job_service_answer,
        indices=None,
        package_failed=None,
    ),
    LateFailureCase(
        name="job_without_a_result",
        arrange=remove_the_job_result,
        indices=None,
        package_failed=None,
    ),
    LateFailureCase(
        name="no_image_to_package",
        arrange=change_nothing,
        indices=[9],
        package_failed=None,
    ),
    LateFailureCase(
        name="every_download_failed",
        arrange=fail_every_download,
        indices=None,
        package_failed=None,
    ),
    LateFailureCase(
        name="zip_upload_denied",
        arrange=deny_the_zip_upload,
        indices=None,
        package_failed=UPLOAD_FAILED_LINE,
    ),
)


class StoreWorkerResultWorkerTest(PackageClaimTestCase):
    """經打包服務入口執行打包 worker：結果以條件寫入保存，沒寫進去時印 package_result_ignored，打包 log 照常保存"""

    def change_the_package_while_the_zip_uploads(
        self,
        backend: Backend,
        change: Callable[[dict], dict | None],
        now: int,
    ) -> UploadObservation:
        """安排：worker 上傳 ZIP 的那一刻（保存結果之前），打包文件被改成指定的樣子，時鐘被調到指定的時間

        Args:
            backend: 接好替身的後端
            change: 參數是認領之後保存的打包文件，回傳要改成的打包文件；回傳 None 代表把打包文件刪掉
            now: 改動之後的現在時間（UTC 秒）

        Returns:
            UploadObservation: 一開始是空的，worker 上傳 ZIP 時才填入認領之後與改動之後的打包文件與 ETag
        """
        observation = UploadObservation()

        def change_when_the_zip_uploads(fake_s3, operation, key, params, call_number):
            """worker 上傳 ZIP 的那一刻，記下認領之後的打包文件，改成指定的樣子，再把時鐘調到指定的時間"""
            if operation != "upload_file" or key != ZIP_KEY:
                return
            observation.claimed = fake_s3.read_json(PACKAGE_KEY)
            observation.changed = change(observation.claimed)
            if observation.changed is None:
                fake_s3.delete(PACKAGE_KEY)
            else:
                observation.etag = fake_s3.seed_json(PACKAGE_KEY, observation.changed)
            self.clock.set(now)

        backend.s3.before_operation = change_when_the_zip_uploads
        return observation

    def settle_before_the_failure_is_stored(self, backend: Backend) -> list[dict]:
        """安排：worker 送出失敗結果的 put_object 之前，狀態查詢先把打包收斂成失敗（錯誤代碼 1004）

        Args:
            backend: 接好替身的後端

        Returns:
            list[dict]: 一開始是空的；收斂發生時放進收斂之後保存的打包文件（只會有一筆）
        """
        settled_documents: list[dict] = []

        def settle_before_the_failure_write(fake_s3, operation, key, params, call_number):
            """失敗結果的 put_object 送出之前，把保存的打包文件換成狀態查詢收斂之後的樣子，時鐘走到收斂的時間"""
            if operation != "put_object" or key != PACKAGE_KEY or settled_documents:
                return
            if request_document(params)["status"] != "failed":
                return
            settled = settle_like_the_status_route(fake_s3.read_json(PACKAGE_KEY))
            fake_s3.seed_json(PACKAGE_KEY, settled)
            settled_documents.append(settled)
            self.clock.set(STATUS_ROUTE_SETTLE_TIME)

        backend.s3.before_operation = settle_before_the_failure_write
        return settled_documents

    def assert_the_run_log_is_stored(self, backend: Backend, ignored_lines: int) -> list[dict]:
        """檢查打包 log 已經存進 S3，而且是這次執行的 log：第一筆是 worker 開始的紀錄，package_result_ignored 的筆數等於預期

        Args:
            backend: 接好替身的後端
            ignored_lines: 預期打包 log 裡 package_result_ignored 的筆數

        Returns:
            list[dict]: 打包 log 裡的紀錄清單，給測試再檢查其他內容
        """
        self.assertIn(LOG_KEY, backend.s3.keys())
        stored_log = backend.s3.read_json(LOG_KEY)
        self.assertEqual(set(stored_log), {"package_id", "logs"})
        self.assertEqual(stored_log["package_id"], "p1")
        logs = stored_log["logs"]
        self.assertTrue(logs[0]["message"].startswith("打包 Worker 開始: p1"))
        ignored = [entry for entry in logs if entry.get("event") == RESULT_IGNORED_EVENT]
        self.assertEqual(len(ignored), ignored_lines)
        return logs

    def finished_messages(self, logs: list[dict]) -> list[str]:
        """列出打包 log 裡宣稱「打包完成」的 debug 紀錄文字；結果沒有寫進打包文件時，worker 不該留下這種紀錄"""
        messages = [str(entry.get("message", "")) for entry in logs]
        return [message for message in messages if message.startswith("打包完成: p1")]

    # spectra-scenario: backend-image-packaging / Keep the stored package when the outcome arrives late
    # spectra-scenario: backend-image-packaging / Keep the stored package when the outcome arrives late / outcome writes
    def test_outcome_writes(self):
        """範例表的 5 列：worker 上傳 ZIP 時，打包文件被改成這一列的狀態、時間調到這一列的現在時間，再保存 completed（1 張圖片）

        保存之後的打包文件與標準輸出的紀錄都等於表中的值：被略過的列沒有任何寫入，打包文件與改動之後完全相同；
        已到期限那一列先印一行 package_failed（1004），再印 package_result_ignored；每一列的 ZIP 都已上傳，打包 log 都有存。
        """
        for case in OUTCOME_WRITE_CASES:
            with self.subTest(case_name=case.name):
                self.clock.set(RESULT_RUN_TIME)
                backend, _ = self.prepare(claimable_package(indices=ONE_IMAGE_INDICES))
                observation = self.change_the_package_while_the_zip_uploads(backend, case.change, case.now)

                output = self.run_worker(backend, event=one_image_worker_event())

                # 標準輸出：依印出的順序，先是 package_failed（有的話），再是 package_result_ignored（有的話）
                expected_events = [EXPECTED_PACKAGE_FAILED_LINE] * case.failed_lines
                if case.reason is not None:
                    expected_events.append(result_ignored_line("completed", case.reason))
                printed = printed_events(output, PACKAGE_FAILED_EVENT, RESULT_IGNORED_EVENT)
                self.assertEqual(printed, expected_events)
                if case.reason is not None:
                    self.assertEqual(list(printed[-1]), list(expected_events[-1]))
                # 保存之後的打包文件：認領（第 1 次寫入）之後，只有完成與收斂的列多一次帶改動之後 ETag 的條件寫入
                self.assertIsNotNone(observation.claimed)
                puts = backend.s3.calls_to("put_object", PACKAGE_KEY)
                if case.kept == "completed":
                    stored = backend.s3.read_json(PACKAGE_KEY)
                    result = stored["result"]
                    self.assertEqual(set(result), {"file_count", "file_size", "download_url"})
                    self.assertEqual(result["file_count"], 1)
                    self.assertEqual(result["file_size"], len(backend.s3.read_bytes(ZIP_KEY)))
                    self.assertIn(ZIP_KEY, result["download_url"])
                    expected_stored = {
                        **observation.changed,
                        "status": "completed",
                        "result": result,
                        "updated_at": case.now,
                    }
                    self.assertEqual(stored, expected_stored)
                    self.assertEqual(len(puts), 2)
                    self.assertEqual(puts[1].params["IfMatch"], observation.etag)
                elif case.kept == "unchanged":
                    self.assertEqual(backend.s3.read_json(PACKAGE_KEY), observation.changed)
                    self.assertEqual(len(puts), 1)
                elif case.kept == "failure_at_the_deadline":
                    expected_stored = {
                        **observation.changed,
                        "status": "failed",
                        "result": {"error": DEADLINE_EXCEEDED_ERROR},
                        "updated_at": case.now,
                        # worker 收斂時，收斂代號就是這次執行的認領代號
                        "settlement_token": observation.changed["worker_claim_token"],
                    }
                    self.assertEqual(backend.s3.read_json(PACKAGE_KEY), expected_stored)
                    self.assertEqual(len(puts), 2)
                    self.assertEqual(puts[1].params["IfMatch"], observation.etag)
                elif case.kept == "removed":
                    self.assertNotIn(PACKAGE_KEY, backend.s3.keys())
                    self.assertEqual(len(puts), 1)
                else:
                    self.fail(f"不認得的 kept：{case.kept}")
                # ZIP 都已上傳（結果被略過時它不會被引用）；打包 log 都有存，只有完成的列宣稱「打包完成」
                self.assertIn(ZIP_KEY, backend.s3.keys())
                logs = self.assert_the_run_log_is_stored(backend, 0 if case.reason is None else 1)
                self.assertEqual(len(self.finished_messages(logs)), 1 if case.kept == "completed" else 0)

    # spectra-scenario: backend-image-packaging / Keep the package log of a run whose outcome was ignored
    def test_keep_the_package_log_of_a_run_whose_outcome_was_ignored(self):
        """worker 上傳 ZIP 時，狀態查詢（呼叫 get_status）把打包收斂成 1004 的失敗：保存 completed 的結果是 not_processing

        打包 log 仍存進 S3，是這次執行的 log（第一筆是 worker 開始的紀錄，含 package_result_ignored）；
        保存的打包文件仍是失敗（錯誤代碼 1004），沒有被 completed 蓋掉。
        """
        self.clock.set(RESULT_RUN_TIME)
        backend, _ = self.prepare(claimable_package(indices=ONE_IMAGE_INDICES))
        claimed_documents: list[dict] = []

        def settle_while_the_zip_uploads(fake_s3, operation, key, params, call_number):
            """worker 上傳 ZIP 的那一刻：時間走到期限，狀態查詢把打包收斂成失敗（錯誤代碼 1004）"""
            if operation == "upload_file" and key == ZIP_KEY:
                claimed_documents.append(fake_s3.read_json(PACKAGE_KEY))
                self.clock.set(DEADLINE_TIME)
                service.get_status(PACKAGE_ID)

        backend.s3.before_operation = settle_while_the_zip_uploads

        output = self.run_worker(backend, event=one_image_worker_event())

        self.assertEqual(len(claimed_documents), 1)
        expected_stored = {
            **claimed_documents[0],
            "status": "failed",
            "result": {"error": DEADLINE_EXCEEDED_ERROR},
            "updated_at": 1_900_000_180,
            "settlement_token": stored_settlement_token(self, backend),
        }
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), expected_stored)
        # 認領與狀態查詢的收斂各寫入一次，worker 的結果沒有寫入
        self.assertEqual(len(backend.s3.calls_to("put_object", PACKAGE_KEY)), 2)
        # 標準輸出：狀態查詢收斂時的 package_failed 一行，接著是 worker 的 package_result_ignored 一行
        self.assertEqual(
            printed_events(output, PACKAGE_FAILED_EVENT, RESULT_IGNORED_EVENT),
            [EXPECTED_PACKAGE_FAILED_LINE, result_ignored_line("completed", "not_processing")],
        )
        self.assert_the_run_log_is_stored(backend, 1)
        self.assertIn(ZIP_KEY, backend.s3.keys())

    # spectra-scenario: backend-image-packaging / Treat an outcome the run already stored as stored
    def test_treat_an_outcome_the_run_already_stored_as_stored(self):
        """保存 completed 的 put_object 送出之前，先把這次請求的本文存進 S3（寫入其實生效、回應遺失），重送被 S3 拒絕

        worker 重讀後看到自己的認領代號、狀態與結果都相同：視為已保存，不再寫入，保存的打包是 completed（1 張），
        標準輸出沒有 package_result_ignored，保存結果的條件寫入只送出一次（被拒絕的那一次）。
        """
        self.clock.set(1_900_000_150)
        backend, _ = self.prepare(claimable_package(indices=ONE_IMAGE_INDICES))
        arrived_documents: list[dict] = []

        def store_the_outcome_before_the_write_arrives(fake_s3, operation, key, params, call_number):
            """保存 completed 的 put_object 送出之前，先把這次請求的本文存進 S3，模擬寫入已生效、回應遺失"""
            if operation != "put_object" or key != PACKAGE_KEY or arrived_documents:
                return
            document = request_document(params)
            if document["status"] == "completed":
                arrived_documents.append(document)
                fake_s3.seed_json(PACKAGE_KEY, document)

        backend.s3.before_operation = store_the_outcome_before_the_write_arrives

        output = self.run_worker(backend, event=one_image_worker_event())

        self.assertEqual(len(arrived_documents), 1)
        stored = backend.s3.read_json(PACKAGE_KEY)
        self.assertEqual(stored, arrived_documents[0])
        self.assertEqual(stored["status"], "completed")
        self.assertEqual(stored["result"]["file_count"], 1)
        self.assertEqual(stored["updated_at"], 1_900_000_150)
        self.assertEqual(printed_events(output, PACKAGE_FAILED_EVENT, RESULT_IGNORED_EVENT), [])
        completed_puts = [
            call for call in backend.s3.calls_to("put_object", PACKAGE_KEY) if call.json_body()["status"] == "completed"
        ]
        self.assertEqual(len(completed_puts), 1)
        logs = self.assert_the_run_log_is_stored(backend, 0)
        self.assertEqual(len(self.finished_messages(logs)), 1)

    # spectra-scenario: backend-image-packaging / worker 收斂的回應遺失時仍印一行
    def test_print_one_line_when_the_answer_to_the_settling_write_is_lost_while_storing(self):
        """保存 completed 時已到期限：收斂已寫進 S3、回應遺失，重送被拒絕；重讀認出自己的代號，印一行 1004 再印一行略過"""
        self.clock.set(RESULT_RUN_TIME)
        backend, _ = self.prepare(claimable_package(indices=ONE_IMAGE_INDICES))
        lose_the_answer = before_first_write_of("failed", store_without_an_answer)

        def reach_the_deadline_then_lose_the_answer(fake_s3, operation, key, params, call_number):
            """ZIP 上傳時走到期限；接著收斂的寫入已生效、回應遺失"""
            if operation == "upload_file":
                self.clock.set(DEADLINE_TIME)
            lose_the_answer(fake_s3, operation, key, params, call_number)

        backend.s3.before_operation = reach_the_deadline_then_lose_the_answer

        output = self.run_worker(backend, event=one_image_worker_event())

        self.assertEqual(
            printed_events(output, PACKAGE_FAILED_EVENT, RESULT_IGNORED_EVENT),
            [EXPECTED_PACKAGE_FAILED_LINE, result_ignored_line("completed", "deadline_passed")],
        )
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY)["status"], "failed")
        # 認領一次、收斂一次；重讀之後沒有再寫
        self.assertEqual(len(backend.s3.calls_to("put_object", PACKAGE_KEY)), 2)

    # spectra-scenario: backend-image-packaging / 第一次保存出錯，再保存一次就成功
    # spectra-scenario: backend-image-packaging / 第一次保存出錯，再保存一次就成功 / 第一次保存的情況
    def test_store_again_after_the_first_store_failed(self):
        """範例表的 4 列：第一次保存 completed 時讀取或寫入得到 SlowDown、結果已寫入但連線中斷，或收斂已寫入但連線中斷

        以同一組內容再保存一次之後，保存的打包與印出的紀錄都等於表中的值，沒有錯誤代碼 1000 的 package_failed。
        """

        def fail_the_first_read(backend: Backend) -> None:
            """保存結果時第一次讀取打包狀態得到 SlowDown"""
            backend.s3.fail("get_object", PACKAGE_KEY, "SlowDown", 503, times=1)

        def fail_the_first_write(backend: Backend) -> None:
            """第一次寫入結果得到 SlowDown"""
            backend.s3.fail("put_object", PACKAGE_KEY, "SlowDown", 503, times=1)

        def keep_the_storage_working(backend: Backend) -> None:
            """讀取與寫入都不出錯；這一列的錯誤由另外安排的寫入動作造成"""

        settled_lines = [EXPECTED_PACKAGE_FAILED_LINE, result_ignored_line("completed", "deadline_passed")]
        # 每一列：名稱、ZIP 上傳時的安排、哪一種狀態的寫入會連線中斷（None 代表沒有）、保存時的時間、預期保存的狀態、預期印出的紀錄
        cases = (
            ("read_fails", fail_the_first_read, None, 1_900_000_150, "completed", []),
            ("write_fails", fail_the_first_write, None, 1_900_000_150, "completed", []),
            ("answer_is_lost", keep_the_storage_working, "completed", 1_900_000_150, "completed", []),
            ("settling_answer_is_lost", keep_the_storage_working, "failed", 1_900_000_180, "failed", settled_lines),
        )
        for case_name, arrange, disconnected_status, now, kept_status, expected_lines in cases:
            with self.subTest(case_name=case_name):
                self.clock.set(RESULT_RUN_TIME)
                backend, _ = self.prepare(claimable_package(indices=ONE_IMAGE_INDICES))
                disconnect = before_first_write_of(disconnected_status or "", store_then_disconnect)

                def arrange_when_the_zip_uploads(fake_s3, operation, key, params, call_number):
                    """認領之後、保存結果之前（上傳 ZIP 的那一刻）才開始安排，認領不受影響"""
                    if operation == "upload_file":
                        self.clock.set(now)  # noqa: B023 — 每個子測試在迴圈的同一輪裡就執行完
                        arrange(backend)  # noqa: B023
                    disconnect(fake_s3, operation, key, params, call_number)  # noqa: B023

                backend.s3.before_operation = arrange_when_the_zip_uploads

                output = self.run_worker(backend, event=one_image_worker_event())

                stored = backend.s3.read_json(PACKAGE_KEY)
                self.assertEqual(stored["status"], kept_status)
                if kept_status == "completed":
                    self.assertEqual(stored["result"]["file_count"], 1)
                else:
                    self.assertEqual(stored["result"], {"error": DEADLINE_EXCEEDED_ERROR})
                self.assertEqual(printed_events(output, PACKAGE_FAILED_EVENT, RESULT_IGNORED_EVENT), expected_lines)
                self.assert_the_run_log_is_stored(backend, len(expected_lines) // 2)

    # spectra-scenario: backend-image-packaging / 每次保存都出錯時以錯誤結束
    def test_end_with_the_error_when_every_store_fails(self):
        """認領之後 S3 對每一次保存的寫入都回 SlowDown：保存 completed 兩次、failed 兩次，之後這次呼叫以那個錯誤結束

        保存的打包維持處理中；標準輸出剛好一行 1000 的 package_failed，沒有 package_result_ignored；打包 log 照常保存。
        """
        self.clock.set(1_900_000_150)
        backend, _ = self.prepare(claimable_package(indices=ONE_IMAGE_INDICES))

        def fail_every_write_after_the_upload(fake_s3, operation, key, params, call_number):
            """ZIP 上傳之後，打包文件的每一次寫入都得到 SlowDown"""
            if operation == "upload_file":
                fake_s3.fail("put_object", PACKAGE_KEY, "SlowDown", 503)

        backend.s3.before_operation = fail_every_write_after_the_upload

        with contextlib.redirect_stdout(io.StringIO()) as output:
            with self.assertRaises(ClientError) as raised:
                backend.handle_event_at(Entry.PACKAGER, one_image_worker_event(), claim_context())

        self.assertEqual(raised.exception.response["Error"]["Code"], "SlowDown")
        statuses = [call.json_body()["status"] for call in backend.s3.calls_to("put_object", PACKAGE_KEY)]
        self.assertEqual(statuses, ["processing", "completed", "completed", "failed", "failed"])
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY)["status"], "processing")
        printed = printed_events(output.getvalue(), PACKAGE_FAILED_EVENT, RESULT_IGNORED_EVENT)
        self.assertEqual([(line["event"], line.get("error_code")) for line in printed], [(PACKAGE_FAILED_EVENT, 1000)])
        self.assert_the_run_log_is_stored(backend, 0)

    # spectra-scenario: backend-image-packaging / 保存結果時打包已被刪除
    def test_ignore_an_outcome_when_the_package_is_deleted_before_the_write(self):
        """讀取之後打包文件被刪除，保存 completed 的寫入得到 NoSuchKey：印一行 package_not_found 的略過，沒有 package_failed

        打包文件沒有被重新建立，打包 log 照常保存。
        """
        self.clock.set(1_900_000_150)
        backend, _ = self.prepare(claimable_package(indices=ONE_IMAGE_INDICES))
        backend.s3.before_operation = before_first_write_of("completed", delete_the_package)

        output = self.run_worker(backend, event=one_image_worker_event())

        self.assertEqual(
            printed_events(output, PACKAGE_FAILED_EVENT, RESULT_IGNORED_EVENT),
            [result_ignored_line("completed", "package_not_found")],
        )
        self.assertNotIn(PACKAGE_KEY, backend.s3.keys())
        self.assert_the_run_log_is_stored(backend, 1)

    # spectra-scenario: backend-image-packaging / Ignore an outcome whose write keeps being rejected
    def test_ignore_an_outcome_whose_write_keeps_being_rejected(self):
        """每次保存 completed 的 put_object 送出之前，打包都被改動一次（仍是處理中、由這次執行認領）：3 次寫入都被拒絕

        標準輸出剛好一行 package_result_ignored（completed、write_conflict），保存的打包仍是處理中
        （最後一次被改動的樣子，沒有被 completed 蓋掉），打包 log 仍是這次執行的。
        """
        self.clock.set(1_900_000_150)
        backend, _ = self.prepare(claimable_package(indices=ONE_IMAGE_INDICES))
        # 依序是：認領之後保存的 ETag，以及每次被改動之後的 ETag
        etags: list[str] = []
        claimed_documents: list[dict] = []

        def change_the_package_before_each_result_write(fake_s3, operation, key, params, call_number):
            """保存 completed 的 put_object 送出之前，把打包改一個不影響判斷的欄位（revision），ETag 因此改變"""
            if operation != "put_object" or key != PACKAGE_KEY:
                return
            if request_document(params)["status"] != "completed":
                return
            if not claimed_documents:
                claimed_documents.append(fake_s3.read_json(PACKAGE_KEY))
                etags.append(fake_s3.objects[PACKAGE_KEY].etag)
            etags.append(fake_s3.seed_json(PACKAGE_KEY, {**claimed_documents[0], "revision": len(etags)}))

        backend.s3.before_operation = change_the_package_before_each_result_write

        output = self.run_worker(backend, event=one_image_worker_event())

        # 剛好 3 次保存結果的條件寫入，各帶那一輪讀到的 ETag；認領讀 1 次，保存結果讀 3 次，共 4 次
        completed_puts = [
            call for call in backend.s3.calls_to("put_object", PACKAGE_KEY) if call.json_body()["status"] == "completed"
        ]
        self.assertEqual([call.params["IfMatch"] for call in completed_puts], etags[:3])
        self.assertEqual(len(etags), 4)
        self.assertEqual(len(backend.s3.calls_to("get_object", PACKAGE_KEY)), 4)
        # 保存的打包仍是處理中，是最後一次被改動的樣子
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), {**claimed_documents[0], "revision": 3})
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY)["status"], "processing")
        # 標準輸出剛好一行 package_result_ignored，沒有 package_failed
        self.assertEqual(
            printed_events(output, PACKAGE_FAILED_EVENT, RESULT_IGNORED_EVENT),
            [result_ignored_line("completed", "write_conflict")],
        )
        self.assert_the_run_log_is_stored(backend, 1)
        self.assertIn(ZIP_KEY, backend.s3.keys())

    # spectra-scenario: backend-image-packaging / Keep the stored package when the outcome arrives late
    def test_ignore_every_kind_of_failure_that_arrives_late(self):
        """認領之後的每一種失敗結果（取任務失敗的各種訊息、任務沒有結果、沒有可打包的圖片、所有圖片下載失敗、非預期失敗）
        都經保存結果的條件寫入：送出失敗結果之前，狀態查詢先把打包收斂成 1004 的失敗，結果就被略過

        每一種都印剛好一行 package_result_ignored（failed、not_processing），保存的打包是收斂之後的樣子，
        失敗結果的條件寫入只送出一次（被拒絕的那一次），打包 log 照常保存；非預期失敗在這之前先印它自己的 package_failed。
        """
        for case in LATE_FAILURE_CASES:
            with self.subTest(case_name=case.name):
                self.clock.set(CLAIM_TIME)
                backend, _ = self.prepare(claimable_package(indices=case.indices))
                case.arrange(backend)
                settled_documents = self.settle_before_the_failure_is_stored(backend)

                output = self.run_worker(backend, event={**worker_event(), "indices": case.indices})

                self.assertEqual(len(settled_documents), 1)
                expected_events = [] if case.package_failed is None else [case.package_failed]
                expected_events.append(result_ignored_line("failed", "not_processing"))
                printed = printed_events(output, PACKAGE_FAILED_EVENT, RESULT_IGNORED_EVENT)
                self.assertEqual(printed, expected_events)
                self.assertEqual(backend.s3.read_json(PACKAGE_KEY), settled_documents[0])
                # 一次是認領，一次是被拒絕的失敗結果，重讀之後沒有再寫一次
                self.assertEqual(len(backend.s3.calls_to("put_object", PACKAGE_KEY)), 2)
                self.assert_the_run_log_is_stored(backend, 1)

    # spectra-scenario: backend-image-packaging / Keep the stored package when the outcome arrives late
    def test_print_both_failure_lines_when_an_unexpected_failure_comes_after_the_deadline(self):
        """ZIP 上傳失敗（非預期失敗）時，時間已經走到期限：先印上傳失敗的 package_failed（1002），
        保存結果時被收斂成 1004 的失敗，再印一行 package_failed（1004），最後是 package_result_ignored（failed、deadline_passed）

        同一個打包有兩行 package_failed（先是真正的原因，再是期限），使用者看到的是 1004；兩行都存進打包 log。
        """
        backend, _ = self.prepare(claimable_package())
        deny_the_zip_upload(backend)

        def reach_the_deadline_while_the_zip_uploads(fake_s3, operation, key, params, call_number):
            """worker 上傳 ZIP 的那一刻（上傳隨即失敗），時間走到期限"""
            if operation == "upload_file" and key == ZIP_KEY:
                self.clock.set(DEADLINE_TIME)

        backend.s3.before_operation = reach_the_deadline_while_the_zip_uploads

        output = self.run_worker(backend)

        self.assertEqual(
            printed_events(output, PACKAGE_FAILED_EVENT, RESULT_IGNORED_EVENT),
            [UPLOAD_FAILED_LINE, EXPECTED_PACKAGE_FAILED_LINE, result_ignored_line("failed", "deadline_passed")],
        )
        stored = backend.s3.read_json(PACKAGE_KEY)
        self.assertEqual(stored["status"], "failed")
        self.assertEqual(stored["result"], {"error": DEADLINE_EXCEEDED_ERROR})
        self.assertEqual(stored["updated_at"], 1_900_000_180)
        self.assertEqual(len(backend.s3.calls_to("put_object", PACKAGE_KEY)), 2)
        logs = self.assert_the_run_log_is_stored(backend, 1)
        logged_failures = [entry for entry in logs if entry.get("event") == PACKAGE_FAILED_EVENT]
        self.assertEqual(len(logged_failures), 2)
        self.assertEqual(self.finished_messages(logs), [])


# 保存結果的判斷順序案例所用的現在時間一律是 SKIP_TIME（1900000065）；打包文件的期限預設是 1900000180，沒到期限
@dataclass(frozen=True)
class ResultOrderCase:
    """判斷順序的一個案例：事先保存的打包、這次要寫入的狀態與結果，以及預期的結果、寫入次數與保存之後的打包文件"""

    # 這個案例的名稱，給子測試辨認
    name: str
    # 事先保存在 S3 的打包文件；None 代表沒有打包文件
    stored: dict | None
    # 這次執行要寫入的狀態
    status: PackageStatus
    # 這次執行要寫入的結果
    result: dict
    # 預期保存結果的結果（PackageResultOutcome 的值）
    outcome: str
    # 預期對打包文件的寫入次數
    writes: int
    # 預期保存之後的打包文件：unchanged 是和事先保存的完全相同、stored 是加上這次的狀態與結果與現在時間、
    # settled 是被收斂成 1004 的失敗
    kept: str


# 判斷順序的案例（現在時間都是 1900000065；認領代號是 OWN_CLAIM_TOKEN，另一次執行的是 OTHER_CLAIM_TOKEN）：
# 不是處理中排在代號不符之前，代號不符排在期限之前，期限是整數而且到了才收斂
RESULT_ORDER_CASES = (
    ResultOrderCase(
        name="no_package_state",
        stored=None,
        status=PackageStatus.COMPLETED,
        result=COMPLETED_RESULT,
        outcome="package_not_found",
        writes=0,
        kept="unchanged",
    ),
    ResultOrderCase(
        name="completed_by_another_run_with_the_same_result",
        stored=claimed_by_another_run(status="completed", result=COMPLETED_RESULT),
        status=PackageStatus.COMPLETED,
        result=COMPLETED_RESULT,
        outcome="not_processing",
        writes=0,
        kept="unchanged",
    ),
    ResultOrderCase(
        name="completed_by_this_run_with_another_result",
        stored=claimed_by_this_run(status="completed", result={**COMPLETED_RESULT, "file_count": 2}),
        status=PackageStatus.COMPLETED,
        result=COMPLETED_RESULT,
        outcome="not_processing",
        writes=0,
        kept="unchanged",
    ),
    ResultOrderCase(
        name="failed_by_the_status_route_when_completed_is_stored",
        stored=claimed_by_this_run(status="failed", result={"error": DEADLINE_EXCEEDED_ERROR}),
        status=PackageStatus.COMPLETED,
        result=COMPLETED_RESULT,
        outcome="not_processing",
        writes=0,
        kept="unchanged",
    ),
    ResultOrderCase(
        name="completed_by_this_run_when_a_failure_is_stored",
        stored=claimed_by_this_run(status="completed", result=COMPLETED_RESULT),
        status=PackageStatus.FAILED,
        result=ALL_DOWNLOADS_FAILED_RESULT,
        outcome="not_processing",
        writes=0,
        kept="unchanged",
    ),
    ResultOrderCase(
        name="not_processing_wins_over_the_other_token_and_the_deadline",
        stored=claimed_by_another_run(
            status="failed",
            expires_at=1_900_000_060,
            result=ALL_DOWNLOADS_FAILED_RESULT,
        ),
        status=PackageStatus.COMPLETED,
        result=COMPLETED_RESULT,
        outcome="not_processing",
        writes=0,
        kept="unchanged",
    ),
    ResultOrderCase(
        name="completed_by_this_run_with_the_same_result",
        stored=claimed_by_this_run(status="completed", result=COMPLETED_RESULT),
        status=PackageStatus.COMPLETED,
        result=COMPLETED_RESULT,
        outcome="stored",
        writes=0,
        kept="unchanged",
    ),
    ResultOrderCase(
        name="failed_by_this_run_with_the_same_failure",
        stored=claimed_by_this_run(status="failed", result=ALL_DOWNLOADS_FAILED_RESULT),
        status=PackageStatus.FAILED,
        result=ALL_DOWNLOADS_FAILED_RESULT,
        outcome="stored",
        writes=0,
        kept="unchanged",
    ),
    ResultOrderCase(
        name="claimed_by_another_run",
        stored=claimed_by_another_run(),
        status=PackageStatus.COMPLETED,
        result=COMPLETED_RESULT,
        outcome="claim_mismatch",
        writes=0,
        kept="unchanged",
    ),
    ResultOrderCase(
        name="not_claimed_by_any_run",
        stored=claimable_package(),
        status=PackageStatus.COMPLETED,
        result=COMPLETED_RESULT,
        outcome="claim_mismatch",
        writes=0,
        kept="unchanged",
    ),
    ResultOrderCase(
        name="claimed_without_a_token",
        stored=claimable_package(worker_claimed_at=1_900_000_001),
        status=PackageStatus.COMPLETED,
        result=COMPLETED_RESULT,
        outcome="claim_mismatch",
        writes=0,
        kept="unchanged",
    ),
    ResultOrderCase(
        name="claim_mismatch_wins_over_the_deadline",
        stored=claimed_by_another_run(expires_at=1_900_000_060),
        status=PackageStatus.COMPLETED,
        result=COMPLETED_RESULT,
        outcome="claim_mismatch",
        writes=0,
        kept="unchanged",
    ),
    ResultOrderCase(
        name="past_the_deadline",
        stored=claimed_by_this_run(expires_at=1_900_000_060),
        status=PackageStatus.COMPLETED,
        result=COMPLETED_RESULT,
        outcome="deadline_passed",
        writes=1,
        kept="settled",
    ),
    ResultOrderCase(
        name="at_the_deadline",
        stored=claimed_by_this_run(expires_at=1_900_000_065),
        status=PackageStatus.FAILED,
        result=ALL_DOWNLOADS_FAILED_RESULT,
        outcome="deadline_passed",
        writes=1,
        kept="settled",
    ),
    ResultOrderCase(
        name="one_second_before_the_deadline",
        stored=claimed_by_this_run(expires_at=1_900_000_066),
        status=PackageStatus.COMPLETED,
        result=COMPLETED_RESULT,
        outcome="stored",
        writes=1,
        kept="stored",
    ),
    ResultOrderCase(
        name="without_a_deadline",
        stored=claimed_by_this_run(expires_at=MISSING),
        status=PackageStatus.COMPLETED,
        result=COMPLETED_RESULT,
        outcome="stored",
        writes=1,
        kept="stored",
    ),
    ResultOrderCase(
        name="deadline_as_a_boolean",
        stored=claimed_by_this_run(expires_at=True),
        status=PackageStatus.COMPLETED,
        result=COMPLETED_RESULT,
        outcome="stored",
        writes=1,
        kept="stored",
    ),
    ResultOrderCase(
        name="deadline_as_text",
        stored=claimed_by_this_run(expires_at="1900000060"),
        status=PackageStatus.FAILED,
        result=ALL_DOWNLOADS_FAILED_RESULT,
        outcome="stored",
        writes=1,
        kept="stored",
    ),
)


class StoreWorkerResultRuleTest(PackageClaimTestCase):
    """packager.service.store_worker_result：判斷順序、寫入被搶先時重讀重判，以及誤用參數時明確失敗"""

    def setUp(self):
        """把現在時間固定在 1900000065（打包建立之後 65 秒，比預設的期限 1900000180 早）"""
        super().setUp()
        self.clock.set(SKIP_TIME)

    def store(self, **overrides: Any) -> Any:
        """呼叫 store_worker_result（參數預設是 p1、OWN_CLAIM_TOKEN、完成、COMPLETED_RESULT，可以用關鍵字覆蓋），回傳結果

        呼叫期間印的東西丟掉。
        """
        arguments = {
            "package_id": PACKAGE_ID,
            "claim_token": OWN_CLAIM_TOKEN,
            "status": PackageStatus.COMPLETED,
            "result": dict(COMPLETED_RESULT),
        }
        with contextlib.redirect_stdout(io.StringIO()):
            return service.store_worker_result(**{**arguments, **overrides})

    def test_name_the_six_outcomes(self):
        """結果有六種，名稱與值固定：只有 stored 代表結果已經在打包文件裡"""
        self.assertEqual(
            {member.name: member.value for member in service.PackageResultOutcome},
            {
                "STORED": "stored",
                "PACKAGE_NOT_FOUND": "package_not_found",
                "NOT_PROCESSING": "not_processing",
                "CLAIM_MISMATCH": "claim_mismatch",
                "DEADLINE_PASSED": "deadline_passed",
                "WRITE_CONFLICT": "write_conflict",
            },
        )

    # spectra-scenario: backend-image-packaging / Keep the stored package when the outcome arrives late
    def test_decide_in_the_fixed_order(self):
        """依「不存在、不是處理中、代號不符、已到期限、寫入」的順序判斷：每個案例的結果、寫入次數與保存的打包都等於預期

        有寫入的案例，寫入帶讀到的 ETag；保存結果只改 status、result、updated_at（現在時間，整數秒），其他欄位原樣保留；
        收斂的寫入與狀態查詢收斂的內容相同，印一行 package_failed；沒有收斂的案例沒有印任何東西。
        """
        for case in RESULT_ORDER_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                etag = None if case.stored is None else backend.s3.seed_json(PACKAGE_KEY, case.stored)

                with contextlib.redirect_stdout(io.StringIO()) as output:
                    outcome = service.store_worker_result(
                        PACKAGE_ID,
                        claim_token=OWN_CLAIM_TOKEN,
                        status=case.status,
                        result=case.result,
                    )

                self.assertIsInstance(outcome, service.PackageResultOutcome)
                self.assertEqual(outcome, case.outcome)
                puts = backend.s3.calls_to("put_object", PACKAGE_KEY)
                self.assertEqual(len(puts), case.writes)
                if case.writes:
                    self.assertEqual(puts[0].params["IfMatch"], etag)
                if case.kept == "unchanged":
                    if case.stored is None:
                        self.assertNotIn(PACKAGE_KEY, backend.s3.keys())
                    else:
                        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), case.stored)
                elif case.kept == "stored":
                    expected_stored = {
                        **case.stored,
                        "status": case.status,
                        "result": case.result,
                        "updated_at": 1_900_000_065,
                    }
                    self.assertEqual(backend.s3.read_json(PACKAGE_KEY), expected_stored)
                    self.assertIs(type(backend.s3.read_json(PACKAGE_KEY)["updated_at"]), int)
                elif case.kept == "settled":
                    expected_stored = {
                        **case.stored,
                        "status": "failed",
                        "result": {"error": DEADLINE_EXCEEDED_ERROR},
                        "updated_at": 1_900_000_065,
                        "settlement_token": OWN_CLAIM_TOKEN,
                    }
                    self.assertEqual(backend.s3.read_json(PACKAGE_KEY), expected_stored)
                else:
                    self.fail(f"不認得的 kept：{case.kept}")
                failed_lines = package_failed_lines(output.getvalue())
                self.assertEqual(len(failed_lines), 1 if case.kept == "settled" else 0)
                for line in failed_lines:
                    self.assertEqual(json.loads(line), EXPECTED_PACKAGE_FAILED_LINE)
                self.assertEqual(output.getvalue().count("\n"), len(failed_lines))

    # spectra-scenario: backend-image-packaging / Keep the stored package when the outcome arrives late
    def test_keep_every_other_field_of_the_stored_package(self):
        """保存結果只改 status、result、updated_at：認領欄位、沒見過的欄位與巢狀內容原樣保留，舊的 updated_at 被換成現在時間"""
        backend = install_backend_fakes(self)
        stored = claimed_by_this_run(extra_field={"nested": ["kept", 1, None]})
        etag = backend.s3.seed_json(PACKAGE_KEY, stored)

        outcome = self.store()

        self.assertEqual(outcome, "stored")
        expected_stored = {
            **stored,
            "status": "completed",
            "result": COMPLETED_RESULT,
            "updated_at": 1_900_000_065,
        }
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), expected_stored)
        self.assertIs(type(backend.s3.read_json(PACKAGE_KEY)["updated_at"]), int)
        puts = backend.s3.calls_to("put_object", PACKAGE_KEY)
        self.assertEqual(len(puts), 1)
        self.assertEqual(puts[0].params["IfMatch"], etag)

    # spectra-scenario: backend-image-packaging / Keep the stored package when the outcome arrives late
    def test_decide_again_when_the_package_is_settled_before_the_write(self):
        """保存結果的寫入被搶先（狀態查詢先把打包收斂成失敗）：重讀重判，結果是 not_processing，沒有第二次寫入，也沒有蓋掉收斂的結果"""
        backend = install_backend_fakes(self)
        stored = claimed_by_this_run()
        backend.s3.seed_json(PACKAGE_KEY, stored)
        settled = settle_like_the_status_route(stored)

        def settle_before_the_write(fake_s3, operation, key, params, call_number):
            """保存結果的 put_object 送出之前，狀態查詢先把打包收斂成失敗"""
            if operation == "put_object" and key == PACKAGE_KEY:
                fake_s3.seed_json(PACKAGE_KEY, settled)

        backend.s3.before_operation = settle_before_the_write

        outcome = self.store()

        self.assertEqual(outcome, "not_processing")
        self.assertEqual(len(backend.s3.calls_to("put_object", PACKAGE_KEY)), 1)
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), settled)

    # spectra-scenario: backend-image-packaging / Keep the stored package when the outcome arrives late
    def test_decide_again_when_another_run_claims_the_package_before_the_write(self):
        """保存結果的寫入被搶先（別的執行把認領代號換成它的）：重讀重判，結果是 claim_mismatch，沒有第二次寫入，也沒有蓋掉別人的認領"""
        backend = install_backend_fakes(self)
        stored = claimed_by_this_run()
        backend.s3.seed_json(PACKAGE_KEY, stored)
        claimed_elsewhere = {**stored, "worker_claim_token": OTHER_CLAIM_TOKEN}

        def another_run_claims_before_the_write(fake_s3, operation, key, params, call_number):
            """保存結果的 put_object 送出之前，打包被換成別次執行的認領"""
            if operation == "put_object" and key == PACKAGE_KEY:
                fake_s3.seed_json(PACKAGE_KEY, claimed_elsewhere)

        backend.s3.before_operation = another_run_claims_before_the_write

        outcome = self.store()

        self.assertEqual(outcome, "claim_mismatch")
        self.assertEqual(len(backend.s3.calls_to("put_object", PACKAGE_KEY)), 1)
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), claimed_elsewhere)

    # spectra-scenario: backend-image-packaging / Treat an outcome the run already stored as stored
    def test_treat_the_outcome_as_stored_when_the_rejected_write_had_reached_s3(self):
        """保存結果的 put_object 送出之前，先把這次請求的本文存進 S3（寫入其實生效、回應遺失），重送被拒絕：重讀看到自己的結果，回 stored

        只送出一次寫入，沒有再寫一次，保存的打包就是那一次寫入的內容。
        """
        backend = install_backend_fakes(self)
        backend.s3.seed_json(PACKAGE_KEY, claimed_by_this_run())
        arrived_documents: list[dict] = []

        def store_the_request_before_it_arrives(fake_s3, operation, key, params, call_number):
            """保存結果的 put_object 送出之前，先把這次請求的本文存進 S3"""
            if operation == "put_object" and key == PACKAGE_KEY and not arrived_documents:
                arrived_documents.append(request_document(params))
                fake_s3.seed_json(PACKAGE_KEY, arrived_documents[0])

        backend.s3.before_operation = store_the_request_before_it_arrives

        outcome = self.store()

        self.assertEqual(outcome, "stored")
        self.assertEqual(len(arrived_documents), 1)
        self.assertEqual(arrived_documents[0]["status"], "completed")
        self.assertEqual(len(backend.s3.calls_to("put_object", PACKAGE_KEY)), 1)
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), arrived_documents[0])

    # spectra-scenario: backend-image-packaging / Ignore an outcome whose write keeps being rejected
    def test_give_up_after_three_rejected_writes(self):
        """保存結果的寫入連續 3 次被搶先（打包每次都被改動、仍是處理中且由這次執行認領）：結果是 write_conflict

        剛好 3 次條件寫入（各帶那一輪讀到的 ETag）、3 次讀取，保存的打包是最後一次被改動的樣子，沒有印任何東西。
        """
        backend = install_backend_fakes(self)
        stored = claimed_by_this_run()
        # 依序是：一開始保存的 ETag，以及每次被改動之後的 ETag
        etags = [backend.s3.seed_json(PACKAGE_KEY, stored)]

        def change_the_package_while_it_stays_claimed(fake_s3, operation, key, params, call_number):
            """保存結果的 put_object 送出之前，把打包改一個不影響判斷的欄位（revision），ETag 因此改變，打包仍是處理中、由這次執行認領"""
            if operation == "put_object" and key == PACKAGE_KEY:
                etags.append(fake_s3.seed_json(PACKAGE_KEY, {**stored, "revision": len(etags)}))

        backend.s3.before_operation = change_the_package_while_it_stays_claimed

        with contextlib.redirect_stdout(io.StringIO()) as output:
            outcome = service.store_worker_result(
                PACKAGE_ID,
                claim_token=OWN_CLAIM_TOKEN,
                status=PackageStatus.COMPLETED,
                result=COMPLETED_RESULT,
            )

        self.assertEqual(outcome, "write_conflict")
        puts = backend.s3.calls_to("put_object", PACKAGE_KEY)
        self.assertEqual([put.params["IfMatch"] for put in puts], etags[:3])
        self.assertEqual(len(etags), 4)
        self.assertEqual(len(backend.s3.calls_to("get_object", PACKAGE_KEY)), 3)
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), {**stored, "revision": 3})
        self.assertEqual(output.getvalue(), "")

    # spectra-scenario: backend-image-packaging / Ignore an outcome whose write keeps being rejected
    def test_give_up_after_three_rejected_settling_writes(self):
        """已到期限、收斂的寫入連續 3 次被搶先（打包每次都被改動、仍然過了期限）：結果是 write_conflict，不印 package_failed"""
        backend = install_backend_fakes(self)
        stored = claimed_by_this_run(expires_at=1_900_000_060)
        backend.s3.seed_json(PACKAGE_KEY, stored)
        revisions: list[int] = []

        def change_the_package_while_it_stays_expired(fake_s3, operation, key, params, call_number):
            """收斂的 put_object 送出之前，把打包改一個不影響判斷的欄位（revision），ETag 因此改變，打包仍是過了期限的處理中"""
            if operation == "put_object" and key == PACKAGE_KEY:
                revisions.append(len(revisions) + 1)
                fake_s3.seed_json(PACKAGE_KEY, {**stored, "revision": revisions[-1]})

        backend.s3.before_operation = change_the_package_while_it_stays_expired

        with contextlib.redirect_stdout(io.StringIO()) as output:
            outcome = service.store_worker_result(
                PACKAGE_ID,
                claim_token=OWN_CLAIM_TOKEN,
                status=PackageStatus.COMPLETED,
                result=COMPLETED_RESULT,
            )

        self.assertEqual(outcome, "write_conflict")
        self.assertEqual(len(backend.s3.calls_to("put_object", PACKAGE_KEY)), 3)
        self.assertEqual(len(backend.s3.calls_to("get_object", PACKAGE_KEY)), 3)
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), {**stored, "revision": 3})
        self.assertEqual(package_failed_lines(output.getvalue()), [])

    # spectra-scenario: backend-image-packaging / Keep the stored package when the outcome arrives late
    def test_decide_again_when_the_settling_write_is_taken_by_another_writer(self):
        """已到期限、收斂的寫入被搶先（別的寫入者先把打包寫成失敗）：重讀重判，結果是 not_processing，不印 package_failed，不再寫入"""
        backend = install_backend_fakes(self)
        stored = claimed_by_this_run(expires_at=1_900_000_060)
        backend.s3.seed_json(PACKAGE_KEY, stored)
        failed = {**stored, "status": "failed", "result": ALL_DOWNLOADS_FAILED_RESULT}

        def fail_before_the_settling_write(fake_s3, operation, key, params, call_number):
            """收斂的 put_object 送出之前，別的寫入者先把打包寫成失敗"""
            if operation == "put_object" and key == PACKAGE_KEY:
                fake_s3.seed_json(PACKAGE_KEY, failed)

        backend.s3.before_operation = fail_before_the_settling_write

        with contextlib.redirect_stdout(io.StringIO()) as output:
            outcome = service.store_worker_result(
                PACKAGE_ID,
                claim_token=OWN_CLAIM_TOKEN,
                status=PackageStatus.COMPLETED,
                result=COMPLETED_RESULT,
            )

        self.assertEqual(outcome, "not_processing")
        self.assertEqual(len(backend.s3.calls_to("put_object", PACKAGE_KEY)), 1)
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), failed)
        self.assertEqual(package_failed_lines(output.getvalue()), [])

    def test_do_not_hide_other_s3_errors_while_storing_a_result(self):
        """讀取或寫入打包文件時 S3 回 AccessDenied（不是條件衝突）：例外原樣往外拋，不重試，保存的打包不變"""
        stored = claimed_by_this_run()

        reading_backend = install_backend_fakes(self)
        reading_backend.s3.seed_json(PACKAGE_KEY, stored)
        reading_backend.s3.fail("get_object", PACKAGE_KEY, "AccessDenied", 403)
        with self.assertRaises(ClientError) as read_error:
            self.store()
        self.assertEqual(read_error.exception.response["Error"]["Code"], "AccessDenied")
        self.assertEqual(reading_backend.s3.calls_to("put_object"), [])

        writing_backend = install_backend_fakes(self)
        writing_backend.s3.seed_json(PACKAGE_KEY, stored)
        writing_backend.s3.fail("put_object", PACKAGE_KEY, "AccessDenied", 403)
        with self.assertRaises(ClientError) as write_error:
            self.store()
        self.assertEqual(write_error.exception.response["Error"]["Code"], "AccessDenied")
        self.assertEqual(len(writing_backend.s3.calls_to("put_object", PACKAGE_KEY)), 1)
        self.assertEqual(writing_backend.s3.read_json(PACKAGE_KEY), stored)

    def test_take_everything_after_the_package_id_only_by_keyword(self):
        """claim_token、status、result 只能用關鍵字傳入：和同為字串的 package_id 放反的錯誤不會默默通過，什麼都沒有讀寫"""
        backend = install_backend_fakes(self)
        backend.s3.seed_json(PACKAGE_KEY, claimed_by_this_run())

        completed = PackageStatus.COMPLETED
        with self.assertRaises(TypeError):
            service.store_worker_result(PACKAGE_ID, OWN_CLAIM_TOKEN, completed, COMPLETED_RESULT)
        with self.assertRaises(TypeError):
            service.store_worker_result(PACKAGE_ID, OWN_CLAIM_TOKEN, status=completed, result=COMPLETED_RESULT)
        with self.assertRaises(TypeError):
            service.store_worker_result(PACKAGE_ID, claim_token=OWN_CLAIM_TOKEN, status=completed)

        self.assertEqual(backend.s3.calls, [])

    def test_reject_arguments_of_the_wrong_kind_before_reading_s3(self):
        """package_id 或 claim_token 不是字串、status 不是 PackageStatus、result 不是 dict：TypeError；
        package_id 或 claim_token 是空字串、status 是處理中：ValueError；一律在讀寫之前擋下

        打包文件沒有認領欄位時，認領代號是 None 或空字串會和「沒有人認領」比對成相同，所以更要擋下。
        """
        backend = install_backend_fakes(self)
        unclaimed = claimable_package()
        backend.s3.seed_json(PACKAGE_KEY, unclaimed)
        wrong_arguments = (
            ("package_id_is_none", TypeError, {"package_id": None}),
            ("package_id_is_a_number", TypeError, {"package_id": 1}),
            ("package_id_is_bytes", TypeError, {"package_id": b"p1"}),
            ("package_id_is_empty", ValueError, {"package_id": ""}),
            ("claim_token_is_none", TypeError, {"claim_token": None}),
            ("claim_token_is_a_number", TypeError, {"claim_token": 1}),
            ("claim_token_is_bytes", TypeError, {"claim_token": OWN_CLAIM_TOKEN.encode()}),
            ("claim_token_is_empty", ValueError, {"claim_token": ""}),
            ("status_is_plain_text", TypeError, {"status": "completed"}),
            ("status_is_none", TypeError, {"status": None}),
            ("status_is_processing", ValueError, {"status": PackageStatus.PROCESSING}),
            ("result_is_none", TypeError, {"result": None}),
            ("result_is_a_list", TypeError, {"result": [("error", "x")]}),
            ("result_is_text", TypeError, {"result": "error"}),
        )
        for case_name, error_type, overrides in wrong_arguments:
            with self.subTest(case_name=case_name):
                with self.assertRaises(error_type):
                    self.store(**overrides)

        self.assertEqual(backend.s3.calls, [])
        self.assertEqual(backend.s3.read_json(PACKAGE_KEY), unclaimed)


if __name__ == "__main__":
    unittest.main()
