"""背景 worker 的分派（workers.dispatch）、同步呼叫（workers.invoke_sync）與指名的非同步呼叫
（workers.invoke_async_by_name）的單元測試，以及呼叫失敗的分類（workers.ServiceCallFailure）

不連 AWS：dispatch 的測試換上假的 worker 函式，兩個呼叫函式的測試把 boto3.client 換成假的 Lambda client。
"""

import contextlib
import io
import json
import os
import types
import unittest
from collections.abc import Iterator
from unittest import mock

import botocore.exceptions
from botocore.config import Config

import helper
import workers
from data_models import CallFailureKind

# 忽略 worker 事件時印出的紀錄名稱（紀錄的 event 欄位），三種忽略原因都用同一個
IGNORED_EVENT_NAME = "worker_event_ignored"

# 同步呼叫測試用的函式名稱，例外訊息要帶著它方便查日誌
FUNCTION_NAME = "test-photo-resources-python-packager"

# 兩個呼叫函式測試用的事件內容：只是任意的內容，和任何函式的操作無關；含中文，確認序列化後再解析會得到相同內容
PAYLOAD = {"note": "任意的事件內容", "name": "任務-1", "values": [0, 2]}

# 組 botocore 例外時帶入的端點網址；只用來組例外訊息，測試不會真的連線
ENDPOINT_URL = "https://lambda.example.invalid"

# 測試用的 AWS 錯誤說明，含帳號 ID 與角色 ARN：確認它不會被放進呼叫失敗的例外訊息
AWS_ERROR_MESSAGE = "User: arn:aws:sts::123456789012:assumed-role/test-role is not authorized"

# 確定被 Lambda 拒絕的 HTTP 狀態碼：重試也不會成功（比照 Go 的 isDefiniteRejectionStatus）
DEFINITE_REJECTION_STATUSES = (400, 403, 404, 413)

# 不算確定拒絕的 HTTP 狀態碼：節流、函式更新中、伺服器錯誤，以及其他不在確定拒絕清單裡的狀態碼
NOT_DEFINITE_REJECTION_STATUSES = (401, 408, 409, 429, 500, 502, 503, 504)


class FakeTooManyRequestsException(Exception):
    """測試用的節流例外，代替真正 Lambda client 的 client.exceptions.TooManyRequestsException"""


class FakeClientTooManyRequestsException(botocore.exceptions.ClientError):
    """測試用的節流例外：和真正 Lambda client 的 client.exceptions.TooManyRequestsException 一樣是 ClientError 的子類別，
    帶著錯誤代碼與 HTTP 狀態碼
    """


class FakeOtherAwsError(Exception):
    """測試用的不認得的例外（不是 botocore 的錯誤，例如程式寫錯拋出的例外），兩個呼叫函式都不該攔截它"""


def client_error(code: object = "AccessDeniedException", status: object = 403) -> botocore.exceptions.ClientError:
    """組出 botocore 的 ClientError，錯誤回應的形狀與真正的 Lambda 錯誤回應相同

    code 與 status 的型別不限，測試用它們組出不合格的錯誤代碼與狀態碼；錯誤說明固定是 AWS_ERROR_MESSAGE。
    """
    response = {
        "Error": {"Code": code, "Message": AWS_ERROR_MESSAGE},
        "ResponseMetadata": {"HTTPStatusCode": status},
    }
    return botocore.exceptions.ClientError(response, "Invoke")


def lambda_response(body: bytes, function_error: str | None = None) -> dict:
    """組出假的 Lambda invoke 回應：Payload 是可讀取的 bytes 串流；沒有函式錯誤時不帶 FunctionError 欄位"""
    response = {"StatusCode": 200, "Payload": io.BytesIO(body)}
    if function_error is not None:
        response["FunctionError"] = function_error
    return response


def ignored_log(reason: str, worker_type: str | None, accepted_types: list[str], **identifiers: str) -> dict:
    """組出忽略 worker 事件時預期印出的紀錄：四個固定欄位，加上事件裡是字串的識別碼（job_id、package_id）"""
    return {
        "event": IGNORED_EVENT_NAME,
        "reason": reason,
        "worker_type": worker_type,
        "accepted_types": accepted_types,
        **identifiers,
    }


class DispatchTests(unittest.TestCase):
    """workers.dispatch：只執行這個入口負責的 worker 類型，其他一律忽略並印出 worker_event_ignored 紀錄"""

    def setUp(self):
        """把註冊表換成只有兩個假 worker（photos、package），並清空 log list；測試結束自動還原，不污染其他測試"""
        self.photos_handler = mock.Mock(name="photos 處理函式")
        self.package_handler = mock.Mock(name="package 處理函式")
        # 假的 Lambda context：dispatch 應該把它原樣交給 worker，測試用 assert_called_once_with 確認交到的是同一個物件
        self.context = mock.Mock(name="Lambda context")
        registry = {"photos": self.photos_handler, "package": self.package_handler}
        self.enterContext(mock.patch.dict(workers._registry, registry, clear=True))
        helper.clear_logs()
        self.addCleanup(helper.clear_logs)

    def assert_no_handler_called(self):
        """兩個假 worker 都沒有被執行"""
        self.photos_handler.assert_not_called()
        self.package_handler.assert_not_called()

    @contextlib.contextmanager
    def captured_stdout(self, debug_mode: str | None = None) -> Iterator[io.StringIO]:
        """擷取這段期間印到標準輸出的文字

        debug_mode 是 None 時移除 DEBUG_MODE 環境變數，代表沒有開 debug；測試結束後環境變數會還原。
        """
        with mock.patch.dict(os.environ), contextlib.redirect_stdout(io.StringIO()) as output:
            if debug_mode is None:
                os.environ.pop("DEBUG_MODE", None)
            else:
                os.environ["DEBUG_MODE"] = debug_mode
            yield output

    def dispatch_with_strict_utf8_stdout(self, event: dict, worker_types) -> tuple[None, str]:
        """執行 workers.dispatch，標準輸出換成嚴格 UTF-8 的串流，回傳 (dispatch 的回傳值, 印到標準輸出的文字)

        io.StringIO 不做編碼，測不出 print 因為編碼而拋出的錯誤。這裡的 TextIOWrapper 以 UTF-8 編碼，
        遇到落單的代理字元（例如 \\ud800）會拋出 UnicodeEncodeError，和 Lambda 的標準輸出一樣嚴格。
        """
        buffer = io.BytesIO()
        # errors 預設是 strict，無法編碼的字元會拋錯
        stream = io.TextIOWrapper(buffer, encoding="utf-8")
        with mock.patch.dict(os.environ), contextlib.redirect_stdout(stream):
            os.environ.pop("DEBUG_MODE", None)
            result = workers.dispatch(event, worker_types, self.context)
        stream.flush()
        # 要在 stream 還在時才讀出 buffer：TextIOWrapper 被回收時會連帶關掉底層的 BytesIO
        return result, buffer.getvalue().decode("utf-8")

    def assert_ignored_with_log(
        self, event: dict, worker_types, expected_log: dict, debug_mode: str | None = None
    ) -> str:
        """dispatch 忽略這個事件：回傳 None、不執行任何 worker，標準輸出剛好一行，內容完整等於 expected_log

        整個解析後的 dict 一起比對，所以多出來的欄位（例如洩漏的 blog_url、非字串的 job_id）也會被抓到。
        回傳印出的那一行原始文字，需要比對欄位順序與格式的測試可以再用。
        """
        with self.captured_stdout(debug_mode) as output:
            result = workers.dispatch(event, worker_types, self.context)

        self.assertIsNone(result)
        self.assert_no_handler_called()
        lines = output.getvalue().splitlines()
        self.assertEqual(len(lines), 1, f"應該剛好印出一行紀錄，實際印出：{lines}")
        self.assertEqual(json.loads(lines[0]), expected_log)
        return lines[0]

    def test_runs_only_the_handler_of_the_event_type(self):
        """事件類型在入口負責的集合裡時，只執行該類型的 worker，並把整個事件交給它；執行 worker 時不印忽略紀錄"""
        event = {"_async_worker": True, "_worker_type": "package", "job_id": "job-1"}
        with self.captured_stdout() as output:
            result = workers.dispatch(event, frozenset({"photos", "package"}), self.context)
        self.assertIsNone(result)
        self.package_handler.assert_called_once_with(event, self.context)
        self.photos_handler.assert_not_called()
        self.assertEqual(output.getvalue(), "")

    def test_ignores_registered_type_outside_the_set(self):
        """事件類型已登記、但不在入口負責的集合裡，忽略：不執行、不拋錯、回傳 None，並印出 not_accepted 紀錄"""
        cases = [
            ("photos", {"package"}, ["package"]),
            ("package", {"photos"}, ["photos"]),
            ("photos", set(), []),
        ]
        for worker_type, worker_types, accepted_types in cases:
            with self.subTest(worker_type=worker_type, worker_types=worker_types):
                event = {"_async_worker": True, "_worker_type": worker_type, "job_id": "job-1"}
                expected_log = ignored_log("not_accepted", worker_type, accepted_types, job_id="job-1")
                self.assert_ignored_with_log(event, worker_types, expected_log)

    # spectra-scenario: backend-photo-extraction / Run the extraction worker for either kind of worker event / worker events
    def test_event_without_type_runs_photos_worker(self):
        """事件沒帶 _worker_type 時照舊當成 photos：photos 在集合裡就執行擷取 worker，打包 worker 不執行，不印忽略紀錄"""
        event = {"_async_worker": True, "job_id": "job-1", "blog_url": "https://blog.naver.com/example"}
        with self.captured_stdout() as output:
            workers.dispatch(event, frozenset({"photos", "package"}), self.context)
        self.photos_handler.assert_called_once_with(event, self.context)
        self.package_handler.assert_not_called()
        self.assertEqual(output.getvalue(), "")

    def test_event_without_type_is_ignored_when_photos_is_not_in_the_set(self):
        """事件沒帶 _worker_type 會被當成 photos，所以只負責 package 的入口要忽略它，不能誤執行擷取 worker

        紀錄的 worker_type 記成 photos，而且只留識別碼：事件裡的 blog_url 不會出現在紀錄。
        """
        event = {"_async_worker": True, "job_id": "job-1", "blog_url": "https://blog.naver.com/example"}
        expected_log = ignored_log("not_accepted", "photos", ["package"], job_id="job-1")
        self.assert_ignored_with_log(event, frozenset({"package"}), expected_log)

    def test_ignores_unregistered_type_even_if_in_the_set(self):
        """類型在集合裡、但沒有登記任何 worker 時，忽略並印出 not_registered 紀錄，不拋錯"""
        event = {"_async_worker": True, "_worker_type": "unknown"}
        expected_log = ignored_log("not_registered", "unknown", ["package", "photos", "unknown"])
        self.assert_ignored_with_log(event, frozenset({"photos", "package", "unknown"}), expected_log)

    # spectra-scenario: backend-image-packaging / Log a worker type that no loaded module registers
    def test_unregistered_type_log_omits_a_job_id_that_is_not_a_string(self):
        """類型在集合裡、沒有 worker 模組登記它，事件的 job_id 是數字：印出剛好一行 not_registered 紀錄，不帶 job_id"""
        event = {"_async_worker": True, "_worker_type": "unknown", "job_id": 7}
        expected_line = (
            '{"event": "worker_event_ignored", "reason": "not_registered", "worker_type": "unknown", '
            '"accepted_types": ["package", "photos", "unknown"]}'
        )
        line = self.assert_ignored_with_log(
            event,
            frozenset({"package", "photos", "unknown"}),
            ignored_log("not_registered", "unknown", ["package", "photos", "unknown"]),
        )
        self.assertEqual(line, expected_line)

    def test_ignores_non_string_type(self):
        """事件的 _worker_type 不是字串（例如手動組出的事件帶了清單）時忽略，不拋 TypeError，印出 invalid_type 紀錄

        紀錄的 worker_type 一律是 null，不會把清單或字典的內容原樣寫進日誌。
        """
        for worker_type in (None, 123, ["photos"], {"photos": True}):
            with self.subTest(worker_type=worker_type):
                event = {"_async_worker": True, "_worker_type": worker_type}
                expected_log = ignored_log("invalid_type", None, ["package", "photos"])
                self.assert_ignored_with_log(event, frozenset({"photos", "package"}), expected_log)

    def test_log_keeps_only_identifiers_that_are_strings(self):
        """紀錄的 job_id、package_id 只在事件裡是字串時才帶；事件的其他欄位（blog_url、indices）一律不記"""
        extra = {"blog_url": "https://blog.naver.com/example", "indices": [0, 2]}
        cases = [
            ("兩個都是字串", {"job_id": "job-1", "package_id": "pkg-1"}, {"job_id": "job-1", "package_id": "pkg-1"}),
            ("只有 package_id 是字串", {"job_id": 7, "package_id": "pkg-1"}, {"package_id": "pkg-1"}),
            ("只有 job_id 是字串", {"job_id": "job-1", "package_id": ["pkg-1"]}, {"job_id": "job-1"}),
            ("兩個都不是字串", {"job_id": None, "package_id": {"id": "pkg-1"}}, {}),
            ("兩個都沒帶", {}, {}),
        ]
        for case_name, identifiers, expected_identifiers in cases:
            with self.subTest(case_name=case_name):
                event = {"_async_worker": True, "_worker_type": "package", **identifiers, **extra}
                expected_log = ignored_log("not_accepted", "package", ["photos"], **expected_identifiers)
                self.assert_ignored_with_log(event, frozenset({"photos"}), expected_log)

    def test_ignored_event_is_logged_when_debug_mode_is_on(self):
        """DEBUG_MODE 開著時，三種忽略原因也各印出同樣的一行紀錄，沒有 [DEBUG] 前綴的其他輸出"""
        # 這個入口負責 photos 與 unknown；unknown 沒有登記 worker，所以事件類型是 unknown 時會是 not_registered
        worker_types = frozenset({"photos", "unknown"})
        accepted_types = ["photos", "unknown"]
        cases = [
            ("invalid_type", ["photos"], ignored_log("invalid_type", None, accepted_types)),
            ("not_accepted", "package", ignored_log("not_accepted", "package", accepted_types)),
            ("not_registered", "unknown", ignored_log("not_registered", "unknown", accepted_types)),
        ]
        for case_name, worker_type, expected_log in cases:
            with self.subTest(case_name=case_name):
                event = {"_async_worker": True, "_worker_type": worker_type}
                self.assert_ignored_with_log(event, worker_types, expected_log, debug_mode="1")

    def test_accepted_types_is_a_sorted_list_of_strings_for_any_collection(self):
        """accepted_types 一律是由小到大排序的字串陣列；集合換成清單、字典，或混了非字串的內容，dispatch 也不會拋錯"""
        cases = [
            ("frozenset", frozenset({"photos", "package"}), ["package", "photos"]),
            ("list", ["photos", "package"], ["package", "photos"]),
            ("tuple", ("photos", "package"), ["package", "photos"]),
            ("dict", {"photos": True, "package": True}, ["package", "photos"]),
            ("混了非字串的集合", {"photos", 1}, ["1", "photos"]),
        ]
        for case_name, worker_types, accepted_types in cases:
            with self.subTest(case_name=case_name):
                event = {"_async_worker": True, "_worker_type": "unknown"}
                expected_log = ignored_log("not_accepted", "unknown", accepted_types)
                self.assert_ignored_with_log(event, worker_types, expected_log)

    def test_rejects_a_string_as_worker_types(self):
        """worker_types 誤傳成字串（"photos" 會被逐字元比對）時明確失敗，而不是悄悄比錯；這是呼叫端寫錯，不印忽略紀錄"""
        event = {"_async_worker": True, "_worker_type": "photos"}
        with self.captured_stdout() as output:
            with self.assertRaises(TypeError):
                workers.dispatch(event, "photos", self.context)
        self.assert_no_handler_called()
        self.assertEqual(output.getvalue(), "")

    def test_worker_types_is_required(self):
        """worker_types 沒有預設值：漏傳會立刻失敗，每個入口都得明確列出自己負責的類型"""
        with self.assertRaisesRegex(TypeError, "worker_types"):
            workers.dispatch({"_async_worker": True}, context=self.context)
        self.assert_no_handler_called()

    def test_context_is_required(self):
        """context 沒有預設值：漏傳會立刻失敗，入口一定要把自己收到的 Lambda context 交給 dispatch"""
        with self.assertRaisesRegex(TypeError, "context"):
            workers.dispatch({"_async_worker": True}, frozenset({"photos"}))
        self.assert_no_handler_called()

    # spectra-scenario: backend-image-packaging / Log an ignored event whose identifier UTF-8 cannot encode
    def test_ignored_event_with_a_lone_surrogate_job_id_logs_one_escaped_line(self):
        """job_id 是落單的代理字元（UTF-8 無法編碼）：不執行 worker、回傳 None、不拋錯，
        印出剛好一行，行內的 job_id 是 \\ud800 跳脫文字，解析後等於預期的紀錄"""
        event = {"_async_worker": True, "_worker_type": "thumbnail", "job_id": "\ud800"}
        expected_log = ignored_log("not_accepted", "thumbnail", ["photos"], job_id="\ud800")

        result, output = self.dispatch_with_strict_utf8_stdout(event, frozenset({"photos"}))

        self.assertIsNone(result)
        self.assert_no_handler_called()
        lines = output.splitlines()
        self.assertEqual(len(lines), 1, f"應該剛好印出一行紀錄，實際印出：{lines}")
        self.assertIn("\\ud800", lines[0])
        self.assertEqual(json.loads(lines[0]), expected_log)


class CallFailureKindTests(unittest.TestCase):
    """data_models.CallFailureKind：成員名稱與值要和 Go 的 CallFailureKind（job_service_client.go）一致"""

    def test_members_and_values_match_go(self):
        """八個分類的名稱與值固定；Python 沒有用到的 Go 分類（canceled、request_not_built）不先列出

        Go 的分類另外有 request_too_large：請求沒有送出，不算呼叫失敗，Python 由 jobs.client 直接寫進紀錄的 outcome。
        """
        expected = {
            "THROTTLED": "throttled",
            "FUNCTION_ERROR": "function_error",
            "NOT_JSON_OBJECT": "not_json_object",
            "TIMEOUT": "timeout",
            "CONNECTION_ERROR": "connection_error",
            "INVOKE_ERROR": "invoke_error",
            "MALFORMED_RESPONSE": "malformed_response",
            "UNKNOWN_ERROR_CODE": "unknown_error_code",
        }
        self.assertEqual({kind.name: kind.value for kind in CallFailureKind}, expected)

    def test_values_are_plain_strings(self):
        """StrEnum：放進 JSON 或紀錄時輸出的是值本身，和字串比較的結果也相同"""
        self.assertEqual(json.dumps({"outcome": CallFailureKind.TIMEOUT}), '{"outcome": "timeout"}')
        self.assertEqual(CallFailureKind.INVOKE_ERROR, "invoke_error")


class ServiceCallFailureTests(unittest.TestCase):
    """workers.ServiceCallFailure：欄位、確定拒絕的判斷，以及兩個既有例外成為它的子類別"""

    def make_failure(self, kind: CallFailureKind, error_http_status: int | None = None) -> workers.ServiceCallFailure:
        """組出一個呼叫失敗；只指定分類與 HTTP 狀態碼"""
        return workers.ServiceCallFailure("測試用的失敗", kind=kind, error_http_status=error_http_status)

    def test_fields_default_to_none(self):
        """只帶分類時，錯誤代碼與 HTTP 狀態碼是 None；訊息就是傳入的白話說明"""
        failure = workers.ServiceCallFailure("測試用的失敗", kind=CallFailureKind.TIMEOUT)

        self.assertEqual(str(failure), "測試用的失敗")
        self.assertEqual(failure.kind, CallFailureKind.TIMEOUT)
        self.assertIsNone(failure.error_code)
        self.assertIsNone(failure.error_http_status)

    def test_fields_keep_the_given_values(self):
        """帶了錯誤代碼與 HTTP 狀態碼就原樣保留"""
        failure = workers.ServiceCallFailure(
            "測試用的失敗",
            kind=CallFailureKind.INVOKE_ERROR,
            error_code="AccessDeniedException",
            error_http_status=403,
        )

        self.assertEqual(failure.error_code, "AccessDeniedException")
        self.assertEqual(failure.error_http_status, 403)

    def test_kind_is_required_and_keyword_only(self):
        """分類沒有預設值，也不能用位置參數傳入：漏傳或傳錯位置會立刻失敗，不會悄悄變成錯的分類"""
        with self.assertRaises(TypeError):
            workers.ServiceCallFailure("測試用的失敗")
        with self.assertRaises(TypeError):
            workers.ServiceCallFailure("測試用的失敗", CallFailureKind.TIMEOUT)

    def test_invoke_error_with_a_definite_rejection_status_is_a_definite_rejection(self):
        """invoke_error 帶 400、403、404、413 時是確定拒絕"""
        for status in DEFINITE_REJECTION_STATUSES:
            with self.subTest(status=status):
                self.assertTrue(self.make_failure(CallFailureKind.INVOKE_ERROR, status).is_definite_rejection)

    def test_invoke_error_with_any_other_status_is_not_a_definite_rejection(self):
        """invoke_error 帶 429、409、500 等其他狀態碼，或沒有狀態碼，都不是確定拒絕（結果不明）"""
        for status in (*NOT_DEFINITE_REJECTION_STATUSES, None):
            with self.subTest(status=status):
                self.assertFalse(self.make_failure(CallFailureKind.INVOKE_ERROR, status).is_definite_rejection)

    def test_other_kinds_are_never_a_definite_rejection(self):
        """invoke_error 以外的分類（含逾時、節流）就算帶著確定拒絕的狀態碼，也不是確定拒絕"""
        for kind in CallFailureKind:
            if kind == CallFailureKind.INVOKE_ERROR:
                continue
            for status in (None, *DEFINITE_REJECTION_STATUSES):
                with self.subTest(kind=kind, status=status):
                    self.assertFalse(self.make_failure(kind, status).is_definite_rejection)

    def test_error_type_is_the_class_name_of_the_wrapped_exception(self):
        """有底層例外（__cause__）時，error_type 是底層例外的類別名稱，不含例外訊息"""
        failure = self.make_failure(CallFailureKind.TIMEOUT)
        failure.__cause__ = botocore.exceptions.ReadTimeoutError(endpoint_url=ENDPOINT_URL)

        self.assertEqual(failure.error_type, "ReadTimeoutError")

    def test_error_type_without_a_wrapped_exception_is_its_own_class_name(self):
        """沒有底層例外時，error_type 是這個例外自己的類別名稱（子類別就是子類別的名稱）"""
        cases = [
            (self.make_failure(CallFailureKind.MALFORMED_RESPONSE), "ServiceCallFailure"),
            (workers.ServiceThrottledError("測試用的失敗"), "ServiceThrottledError"),
            (workers.ServiceInvocationError("測試用的失敗"), "ServiceInvocationError"),
        ]
        for failure, expected in cases:
            with self.subTest(expected=expected):
                self.assertIsNone(failure.__cause__)
                self.assertEqual(failure.error_type, expected)

    def test_existing_exceptions_are_subclasses_with_their_own_kinds(self):
        """ServiceThrottledError 與 ServiceInvocationError 都是 ServiceCallFailure 的子類別，既有的 except 照常攔得到

        ServiceThrottledError 的分類固定是 throttled；ServiceInvocationError 預設是 function_error，
        回應內容不是 JSON 物件時改帶 not_json_object。
        """
        throttled = workers.ServiceThrottledError("節流")
        function_error = workers.ServiceInvocationError("函式錯誤")
        not_json_object = workers.ServiceInvocationError("不是 JSON 物件", kind=CallFailureKind.NOT_JSON_OBJECT)

        for failure in (throttled, function_error, not_json_object):
            self.assertIsInstance(failure, workers.ServiceCallFailure)
            self.assertFalse(failure.is_definite_rejection)
        self.assertEqual(throttled.kind, CallFailureKind.THROTTLED)
        self.assertEqual(function_error.kind, CallFailureKind.FUNCTION_ERROR)
        self.assertEqual(not_json_object.kind, CallFailureKind.NOT_JSON_OBJECT)

    def test_throttled_error_cannot_change_its_kind(self):
        """ServiceThrottledError 的分類固定是 throttled，建構時不能指定別的分類"""
        with self.assertRaises(TypeError):
            workers.ServiceThrottledError("節流", kind=CallFailureKind.TIMEOUT)


class AwsErrorClassificationMixin:
    """invoke_sync 與 invoke_async_by_name 共用的呼叫失敗分類測試（混入類別，本身不是測試）

    兩個函式對 botocore 的錯誤用同一套分類：測試類別繼承它，再提供 call_function（呼叫要測的函式）
    與 successful_response（呼叫成功時假 Lambda client 的回應）。
    每個測試都確認只呼叫一次 Lambda，不重試。
    """

    def successful_response(self):
        """呼叫成功時，假的 Lambda client 要回的內容；由測試類別提供"""
        raise NotImplementedError

    def call_function(self):
        """以 FUNCTION_NAME 與 PAYLOAD 呼叫要測的函式；由測試類別提供"""
        raise NotImplementedError

    def setUp(self):
        """把 boto3.client 換成回傳假 Lambda client 的替身，測試結束自動還原"""
        self.client = mock.Mock(name="假的 Lambda client")
        self.client.exceptions = types.SimpleNamespace(TooManyRequestsException=FakeTooManyRequestsException)
        self.client.invoke.return_value = self.successful_response()
        self.boto3_client = self.enterContext(mock.patch.object(workers.boto3, "client", return_value=self.client))

    def call_and_catch_failure(self, error: Exception) -> workers.ServiceCallFailure:
        """讓假 Lambda client 的 invoke 拋出 error，呼叫要測的函式，回傳它拋出的 ServiceCallFailure；順便確認只呼叫一次"""
        self.client.invoke.side_effect = error
        with self.assertRaises(workers.ServiceCallFailure) as caught:
            self.call_function()
        self.client.invoke.assert_called_once()
        return caught.exception

    def test_throttle_is_classified_as_throttled(self):
        """被 Lambda 節流（client 的 TooManyRequestsException）時拋出 ServiceThrottledError，分類是 throttled，底層例外留在 __cause__"""
        throttled = FakeTooManyRequestsException("Rate Exceeded")

        failure = self.call_and_catch_failure(throttled)

        self.assertIsInstance(failure, workers.ServiceThrottledError)
        self.assertEqual(failure.kind, CallFailureKind.THROTTLED)
        self.assertIs(failure.__cause__, throttled)
        self.assertEqual(failure.error_type, "FakeTooManyRequestsException")
        self.assertFalse(failure.is_definite_rejection)
        self.assertIn(FUNCTION_NAME, str(failure))

    def test_throttle_from_a_real_client_error_keeps_the_code_and_status(self):
        """節流例外是帶著錯誤回應的 ClientError（真正的 boto3 就是這樣）時，錯誤代碼與 429 狀態碼也帶在失敗上"""
        self.client.exceptions = types.SimpleNamespace(TooManyRequestsException=FakeClientTooManyRequestsException)
        response = {
            "Error": {"Code": "TooManyRequestsException", "Message": "Rate Exceeded."},
            "ResponseMetadata": {"HTTPStatusCode": 429},
        }
        throttled = FakeClientTooManyRequestsException(response, "Invoke")

        failure = self.call_and_catch_failure(throttled)

        self.assertIsInstance(failure, workers.ServiceThrottledError)
        self.assertEqual(failure.error_code, "TooManyRequestsException")
        self.assertEqual(failure.error_http_status, 429)
        self.assertFalse(failure.is_definite_rejection)
        self.assertEqual(failure.error_type, "FakeClientTooManyRequestsException")

    def test_read_timeout_raises_a_timeout_failure(self):
        """讀取逾時（ReadTimeoutError）包成分類 timeout 的 ServiceCallFailure，不是確定拒絕，底層例外留在 __cause__"""
        timeout = botocore.exceptions.ReadTimeoutError(endpoint_url=ENDPOINT_URL)

        failure = self.call_and_catch_failure(timeout)

        self.assertIs(type(failure), workers.ServiceCallFailure)
        self.assertEqual(failure.kind, CallFailureKind.TIMEOUT)
        self.assertIsNone(failure.error_code)
        self.assertIsNone(failure.error_http_status)
        self.assertFalse(failure.is_definite_rejection)
        self.assertIs(failure.__cause__, timeout)
        self.assertEqual(failure.error_type, "ReadTimeoutError")
        self.assertIn(FUNCTION_NAME, str(failure))

    def test_connect_timeout_is_a_timeout_not_a_connection_error(self):
        """連線逾時（ConnectTimeoutError）在 botocore 是連線錯誤的子類別，但要先當成逾時：分類是 timeout"""
        timeout = botocore.exceptions.ConnectTimeoutError(endpoint_url=ENDPOINT_URL)
        self.assertIsInstance(timeout, botocore.exceptions.ConnectionError)

        failure = self.call_and_catch_failure(timeout)

        self.assertEqual(failure.kind, CallFailureKind.TIMEOUT)
        self.assertEqual(failure.error_type, "ConnectTimeoutError")

    def test_connection_problems_raise_a_connection_error_failure(self):
        """連不上 Lambda 服務、連線被關閉、回應內容讀到一半連線中斷，都是分類 connection_error，不是確定拒絕"""
        errors = [
            botocore.exceptions.EndpointConnectionError(endpoint_url=ENDPOINT_URL),
            botocore.exceptions.ConnectionClosedError(endpoint_url=ENDPOINT_URL),
            botocore.exceptions.ResponseStreamingError(error="Connection broken"),
            botocore.exceptions.ConnectionError(error="connection refused"),
            botocore.exceptions.ProxyConnectionError(proxy_url=ENDPOINT_URL),
        ]
        for error in errors:
            with self.subTest(error=type(error).__name__):
                self.client.invoke.reset_mock()

                failure = self.call_and_catch_failure(error)

                self.assertEqual(failure.kind, CallFailureKind.CONNECTION_ERROR)
                self.assertFalse(failure.is_definite_rejection)
                self.assertIs(failure.__cause__, error)
                self.assertEqual(failure.error_type, type(error).__name__)

    def test_client_error_raises_an_invoke_error_failure_with_code_and_status(self):
        """Lambda 服務回的其他錯誤（ClientError）是分類 invoke_error，帶 AWS 錯誤代碼與 HTTP 狀態碼"""
        error = client_error("AccessDeniedException", 403)

        failure = self.call_and_catch_failure(error)

        self.assertIs(type(failure), workers.ServiceCallFailure)
        self.assertEqual(failure.kind, CallFailureKind.INVOKE_ERROR)
        self.assertEqual(failure.error_code, "AccessDeniedException")
        self.assertEqual(failure.error_http_status, 403)
        self.assertIs(failure.__cause__, error)
        self.assertEqual(failure.error_type, "ClientError")
        self.assertIn(FUNCTION_NAME, str(failure))

    def test_definite_rejection_follows_the_http_status_of_the_client_error(self):
        """ClientError 的 HTTP 狀態碼是 400、403、404、413 才是確定拒絕；429、409、500 等都是結果不明"""
        for status in (*DEFINITE_REJECTION_STATUSES, *NOT_DEFINITE_REJECTION_STATUSES):
            with self.subTest(status=status):
                self.client.invoke.reset_mock()

                failure = self.call_and_catch_failure(client_error("SomeException", status))

                self.assertEqual(failure.kind, CallFailureKind.INVOKE_ERROR)
                self.assertEqual(failure.error_http_status, status)
                self.assertEqual(failure.is_definite_rejection, status in DEFINITE_REJECTION_STATUSES)

    def test_other_botocore_errors_are_invoke_errors_without_code_and_status(self):
        """botocore 的其他錯誤（例如找不到憑證）沒有錯誤回應：分類 invoke_error，沒有錯誤代碼與狀態碼，所以不是確定拒絕"""
        errors = [botocore.exceptions.NoCredentialsError(), botocore.exceptions.HTTPClientError(error="unexpected")]
        for error in errors:
            with self.subTest(error=type(error).__name__):
                self.client.invoke.reset_mock()

                failure = self.call_and_catch_failure(error)

                self.assertEqual(failure.kind, CallFailureKind.INVOKE_ERROR)
                self.assertIsNone(failure.error_code)
                self.assertIsNone(failure.error_http_status)
                self.assertFalse(failure.is_definite_rejection)
                self.assertIs(failure.__cause__, error)

    def test_error_code_and_status_that_fail_the_checks_are_dropped(self):
        """錯誤代碼只收英數字、底線、句點與連字號且不超過 64 個字元的字串；狀態碼只收整數（布林不算），其他一律當作沒有"""
        cases = [
            ("帶 ARN 的說明", "arn:aws:iam::123456789012:role/test", 403, None, 403),
            ("空字串", "", 403, None, 403),
            ("超過 64 個字元", "A" * 65, 403, None, 403),
            ("剛好 64 個字元", "A" * 64, 403, "A" * 64, 403),
            ("含空白", "Access Denied", 403, None, 403),
            ("含換行", "AccessDenied\n", 403, None, 403),
            ("不是字串", 123, 403, None, 403),
            ("合格的代碼含句點與連字號", "Some.Error-Code_1", 404, "Some.Error-Code_1", 404),
            ("狀態碼是字串", "AccessDeniedException", "403", "AccessDeniedException", None),
            ("狀態碼是布林", "AccessDeniedException", True, "AccessDeniedException", None),
            ("狀態碼是 None", "AccessDeniedException", None, "AccessDeniedException", None),
        ]
        for case_name, code, status, expected_code, expected_status in cases:
            with self.subTest(case_name=case_name):
                self.client.invoke.reset_mock()

                failure = self.call_and_catch_failure(client_error(code, status))

                self.assertEqual(failure.error_code, expected_code)
                self.assertEqual(failure.error_http_status, expected_status)
                # 狀態碼不合格就當作沒有，不會被誤判成確定拒絕
                if expected_status is None:
                    self.assertFalse(failure.is_definite_rejection)

    def test_error_response_without_error_or_metadata_is_an_invoke_error_without_details(self):
        """錯誤回應裡沒有 Error 或 ResponseMetadata 時，不會拋出別的錯誤，只是沒有錯誤代碼與狀態碼"""
        for response in ({}, {"Error": {}}, {"ResponseMetadata": {}}):
            with self.subTest(response=response):
                self.client.invoke.reset_mock()

                failure = self.call_and_catch_failure(botocore.exceptions.ClientError(response, "Invoke"))

                self.assertEqual(failure.kind, CallFailureKind.INVOKE_ERROR)
                self.assertIsNone(failure.error_code)
                self.assertIsNone(failure.error_http_status)

    def test_failure_message_does_not_contain_the_aws_error_message(self):
        """例外訊息只有函式名稱與白話說明，不含 AWS 回傳的錯誤說明（可能帶帳號 ID 與角色 ARN）；分類不靠訊息文字"""
        failure = self.call_and_catch_failure(client_error("AccessDeniedException", 403))

        message = str(failure)
        self.assertNotIn("123456789012", message)
        self.assertNotIn("arn:aws", message)
        self.assertNotIn(AWS_ERROR_MESSAGE, message)

    def test_other_aws_errors_propagate_unchanged(self):
        """不認得的例外（不是 botocore 的錯誤）不攔截，原樣往外拋，而且只呼叫一次；未知的情況不會被誤判成任何一種呼叫失敗"""
        error = FakeOtherAwsError("something unexpected")
        self.client.invoke.side_effect = error

        with self.assertRaises(FakeOtherAwsError) as caught:
            self.call_function()

        self.assertIs(caught.exception, error)
        self.assertNotIsInstance(caught.exception, workers.ServiceCallFailure)
        self.client.invoke.assert_called_once()


class InvokeSyncTests(AwsErrorClassificationMixin, unittest.TestCase):
    """workers.invoke_sync：以 RequestResponse 呼叫一次，把節流與失敗轉成各自的例外；botocore 錯誤的分類在混入類別"""

    def successful_response(self):
        """成功時假 Lambda client 回的內容：Payload 是 JSON 物件 {"ok": true}"""
        return lambda_response(b'{"ok": true}')

    def call_function(self):
        """呼叫 invoke_sync"""
        return workers.invoke_sync(FUNCTION_NAME, PAYLOAD)

    def test_returns_the_json_object_after_a_single_request_response_call(self):
        """成功時回傳被呼叫函式回的 JSON 物件，只呼叫一次，而且是 RequestResponse、事件內容序列化成 JSON 字串"""
        body = {"ok": True, "package": {"package_id": "p-1", "status": "processing"}}
        self.client.invoke.return_value = lambda_response(json.dumps(body).encode("utf-8"))

        result = workers.invoke_sync(FUNCTION_NAME, PAYLOAD)

        self.assertEqual(result, body)
        self.client.invoke.assert_called_once()
        kwargs = self.client.invoke.call_args.kwargs
        self.assertEqual(set(kwargs), {"FunctionName", "InvocationType", "Payload"})
        self.assertEqual(kwargs["FunctionName"], FUNCTION_NAME)
        self.assertEqual(kwargs["InvocationType"], "RequestResponse")
        self.assertIsInstance(kwargs["Payload"], str)
        self.assertEqual(json.loads(kwargs["Payload"]), PAYLOAD)

    def test_sends_non_ascii_text_as_utf8_without_escapes(self):
        """非 ASCII 字元直接以 UTF-8 送出、不寫成 \\uXXXX 跳脫，也不留多餘的空白，被呼叫端解析之後的內容不變"""
        payload = {"blog_url": "https://blog.naver.com/가나다/1", "text": "照片😀", "count": 2}
        self.client.invoke.return_value = self.successful_response()

        workers.invoke_sync(FUNCTION_NAME, payload)

        sent = self.client.invoke.call_args.kwargs["Payload"]
        self.assertIsInstance(sent, str)
        self.assertIn("가나다", sent)
        self.assertIn("照片😀", sent)
        self.assertNotIn("\\u", sent)
        self.assertNotIn(", ", sent)
        self.assertNotIn(": ", sent)
        self.assertEqual(json.loads(sent), payload)

    def test_falls_back_to_escapes_when_the_text_cannot_be_utf8_encoded(self):
        """內容含有落單的代理字元時不能以 UTF-8 編碼，退回原本全部跳脫的寫法，照常送出，內容不變"""
        payload = {"text": "前\ud800後", "other": "가"}
        self.client.invoke.return_value = self.successful_response()

        workers.invoke_sync(FUNCTION_NAME, payload)

        sent = self.client.invoke.call_args.kwargs["Payload"]
        self.assertEqual(sent, json.dumps(payload))
        self.assertTrue(sent.isascii())
        sent.encode("utf-8")
        self.assertEqual(json.loads(sent), payload)

    def test_returns_an_empty_object(self):
        """回傳空的 JSON 物件 {} 也是合法的結果，不能被當成失敗"""
        self.client.invoke.return_value = lambda_response(b"{}")
        self.assertEqual(workers.invoke_sync(FUNCTION_NAME, PAYLOAD), {})

    def test_client_is_built_with_a_single_attempt_and_short_timeouts(self):
        """建立 Lambda client 時要帶 config：關閉 SDK 重試（總嘗試次數 1）、連線逾時 5 秒、讀取逾時 25 秒"""
        workers.invoke_sync(FUNCTION_NAME, PAYLOAD)

        self.boto3_client.assert_called_once()
        args, kwargs = self.boto3_client.call_args
        self.assertEqual(args, ("lambda",))
        self.assertEqual(set(kwargs), {"config"})
        config = kwargs["config"]
        self.assertIsInstance(config, Config)
        self.assertEqual(config.retries, {"total_max_attempts": 1})
        self.assertEqual(config.connect_timeout, 5)
        self.assertEqual(config.read_timeout, 25)

    def test_client_uses_the_given_read_timeout(self):
        """呼叫端指定讀取逾時時，client 的讀取逾時改用它；連線逾時與不重試的設定不變"""
        workers.invoke_sync(FUNCTION_NAME, PAYLOAD, read_timeout_seconds=15)

        config = self.boto3_client.call_args.kwargs["config"]
        self.assertEqual(config.read_timeout, 15)
        self.assertEqual(config.connect_timeout, 5)
        self.assertEqual(config.retries, {"total_max_attempts": 1})

    def test_builds_a_new_client_for_every_call(self):
        """每次呼叫才建立 Lambda client（不在模組載入時建立），測試替身才接得上"""

        def respond(**kwargs):
            """每次呼叫都回一份新的回應，因為串流讀過一次就空了"""
            return lambda_response(b"{}")

        self.client.invoke.side_effect = respond

        workers.invoke_sync(FUNCTION_NAME, PAYLOAD)
        workers.invoke_sync(FUNCTION_NAME, PAYLOAD)

        self.assertEqual(self.boto3_client.call_count, 2)

    def test_throttled_call_raises_service_throttled_error(self):
        """被 Lambda 節流（TooManyRequestsException）時拋出 ServiceThrottledError，只呼叫一次，不重試"""
        throttled = FakeTooManyRequestsException("Rate Exceeded")
        self.client.invoke.side_effect = throttled

        with self.assertRaises(workers.ServiceThrottledError) as caught:
            workers.invoke_sync(FUNCTION_NAME, PAYLOAD)

        self.assertIn(FUNCTION_NAME, str(caught.exception))
        self.assertIs(caught.exception.__cause__, throttled)
        self.assertNotIsInstance(caught.exception, workers.ServiceInvocationError)
        self.assertEqual(caught.exception.kind, CallFailureKind.THROTTLED)
        self.client.invoke.assert_called_once()

    def test_function_error_raises_service_invocation_error(self):
        """回應帶 FunctionError 時拋出 ServiceInvocationError（即使內容是 JSON 物件），訊息帶函式名稱與回應內容"""
        error_body = {"errorMessage": "boom", "errorType": "RuntimeError"}
        self.client.invoke.return_value = lambda_response(json.dumps(error_body).encode("utf-8"), "Unhandled")

        with self.assertRaises(workers.ServiceInvocationError) as caught:
            workers.invoke_sync(FUNCTION_NAME, PAYLOAD)

        message = str(caught.exception)
        self.assertIn(FUNCTION_NAME, message)
        self.assertIn("Unhandled", message)
        self.assertIn("boom", message)
        self.assertNotIsInstance(caught.exception, workers.ServiceThrottledError)
        self.assertEqual(caught.exception.kind, CallFailureKind.FUNCTION_ERROR)
        self.assertFalse(caught.exception.is_definite_rejection)
        self.assertIsNone(caught.exception.__cause__)
        self.assertEqual(caught.exception.error_type, "ServiceInvocationError")
        self.client.invoke.assert_called_once()

    def test_function_error_detail_is_truncated(self):
        """函式錯誤的回應內容很長時，例外訊息只保留前段，不會把整段內容都塞進日誌"""
        limit = workers._MAX_ERROR_DETAIL_CHARS
        self.client.invoke.return_value = lambda_response(b"x" * (limit * 20), "Unhandled")

        with self.assertRaises(workers.ServiceInvocationError) as caught:
            workers.invoke_sync(FUNCTION_NAME, PAYLOAD)

        message = str(caught.exception)
        self.assertIn("x" * limit, message)
        self.assertNotIn("x" * (limit + 1), message)

    def test_payload_that_is_not_a_json_object_raises_service_invocation_error(self):
        """回應內容不是 JSON 物件時拋出 ServiceInvocationError：空內容、非 JSON、陣列、字串、數字、null、無法解碼"""
        bodies = [b"", b"not json", b"[]", b"[1, 2]", b'"text"', b"42", b"null", b"true", b"\x80\x81"]
        for body in bodies:
            with self.subTest(body=body):
                self.client.invoke.reset_mock()
                self.client.invoke.return_value = lambda_response(body)

                with self.assertRaises(workers.ServiceInvocationError) as caught:
                    workers.invoke_sync(FUNCTION_NAME, PAYLOAD)

                self.assertIn(FUNCTION_NAME, str(caught.exception))
                self.assertNotIsInstance(caught.exception, workers.ServiceThrottledError)
                self.assertEqual(caught.exception.kind, CallFailureKind.NOT_JSON_OBJECT)
                self.assertFalse(caught.exception.is_definite_rejection)
                self.client.invoke.assert_called_once()

    def test_content_that_cannot_be_parsed_keeps_the_parse_error_as_the_cause(self):
        """內容不是合法的 JSON 時，解析的例外留在 __cause__；內容是合法 JSON 但不是物件時沒有底層例外"""
        self.client.invoke.return_value = lambda_response(b"not json")
        with self.assertRaises(workers.ServiceInvocationError) as parse_failure:
            workers.invoke_sync(FUNCTION_NAME, PAYLOAD)
        self.assertIsInstance(parse_failure.exception.__cause__, json.JSONDecodeError)
        self.assertEqual(parse_failure.exception.error_type, "JSONDecodeError")

        self.client.invoke.return_value = lambda_response(b"[]")
        with self.assertRaises(workers.ServiceInvocationError) as not_object:
            workers.invoke_sync(FUNCTION_NAME, PAYLOAD)
        self.assertIsNone(not_object.exception.__cause__)
        self.assertEqual(not_object.exception.error_type, "ServiceInvocationError")

    def test_errors_while_reading_the_response_stream_are_classified_too(self):
        """讀取回應內容的途中逾時或連線中斷，和呼叫本身失敗一樣分類：逾時是 timeout，連線中斷是 connection_error"""
        cases = [
            (botocore.exceptions.ReadTimeoutError(endpoint_url=ENDPOINT_URL), CallFailureKind.TIMEOUT),
            (botocore.exceptions.ResponseStreamingError(error="Connection broken"), CallFailureKind.CONNECTION_ERROR),
        ]
        for error, expected_kind in cases:
            with self.subTest(error=type(error).__name__):
                self.client.invoke.reset_mock()
                stream = mock.Mock(name="回應內容的串流")
                stream.read.side_effect = error
                self.client.invoke.return_value = {"StatusCode": 200, "Payload": stream}

                with self.assertRaises(workers.ServiceCallFailure) as caught:
                    workers.invoke_sync(FUNCTION_NAME, PAYLOAD)

                self.assertEqual(caught.exception.kind, expected_kind)
                self.assertIs(caught.exception.__cause__, error)
                self.client.invoke.assert_called_once()

    def test_throttled_and_invocation_errors_are_independent(self):
        """兩種例外互不繼承：呼叫端只攔節流時，不會連函式執行失敗也一起吞掉，反過來也一樣"""
        self.assertFalse(issubclass(workers.ServiceThrottledError, workers.ServiceInvocationError))
        self.assertFalse(issubclass(workers.ServiceInvocationError, workers.ServiceThrottledError))


class InvokeAsyncByNameTests(AwsErrorClassificationMixin, unittest.TestCase):
    """workers.invoke_async_by_name：以 Event 呼叫指定名稱的函式，202 才算成功；botocore 錯誤的分類在混入類別"""

    def successful_response(self):
        """成功時假 Lambda client 回的內容：非同步呼叫只回狀態碼 202"""
        return {"StatusCode": 202}

    def call_function(self):
        """呼叫 invoke_async_by_name"""
        return workers.invoke_async_by_name(FUNCTION_NAME, PAYLOAD)

    def test_returns_none_after_a_single_event_call(self):
        """狀態碼 202 時回傳 None，只呼叫一次；InvocationType 是 Event，事件內容原樣序列化成 JSON 字串，不加任何欄位"""
        result = workers.invoke_async_by_name(FUNCTION_NAME, PAYLOAD)

        self.assertIsNone(result)
        self.client.invoke.assert_called_once()
        kwargs = self.client.invoke.call_args.kwargs
        self.assertEqual(set(kwargs), {"FunctionName", "InvocationType", "Payload"})
        self.assertEqual(kwargs["FunctionName"], FUNCTION_NAME)
        self.assertEqual(kwargs["InvocationType"], "Event")
        self.assertIsInstance(kwargs["Payload"], str)
        self.assertEqual(json.loads(kwargs["Payload"]), PAYLOAD)

    def test_client_defaults_to_a_single_attempt_and_short_timeouts(self):
        """預設只呼叫一次（總嘗試次數 1、standard 模式）、連線逾時 2 秒、讀取逾時 3 秒"""
        workers.invoke_async_by_name(FUNCTION_NAME, PAYLOAD)

        self.boto3_client.assert_called_once()
        args, kwargs = self.boto3_client.call_args
        self.assertEqual(args, ("lambda",))
        self.assertEqual(set(kwargs), {"config"})
        config = kwargs["config"]
        self.assertIsInstance(config, Config)
        self.assertEqual(config.retries, {"total_max_attempts": 1, "mode": "standard"})
        self.assertEqual(config.connect_timeout, 2)
        self.assertEqual(config.read_timeout, 3)

    def test_client_uses_the_given_attempts_and_timeouts(self):
        """max_attempts=2 時 client 的總嘗試次數設為 2（模式仍是 standard）；兩個逾時秒數也跟著呼叫端指定的值"""
        workers.invoke_async_by_name(
            FUNCTION_NAME,
            PAYLOAD,
            max_attempts=2,
            connect_timeout_seconds=4,
            read_timeout_seconds=6,
        )

        config = self.boto3_client.call_args.kwargs["config"]
        self.assertEqual(config.retries, {"total_max_attempts": 2, "mode": "standard"})
        self.assertEqual(config.connect_timeout, 4)
        self.assertEqual(config.read_timeout, 6)

    def test_options_are_keyword_only(self):
        """max_attempts 與兩個逾時秒數只能用關鍵字傳入，不會因為位置排錯悄悄變成別的設定"""
        with self.assertRaises(TypeError):
            workers.invoke_async_by_name(FUNCTION_NAME, PAYLOAD, 2)
        self.boto3_client.assert_not_called()
        self.client.invoke.assert_not_called()

    def test_builds_a_new_client_for_every_call(self):
        """每次呼叫才建立 Lambda client（不在模組載入時建立），測試替身才接得上"""
        workers.invoke_async_by_name(FUNCTION_NAME, PAYLOAD)
        workers.invoke_async_by_name(FUNCTION_NAME, PAYLOAD)

        self.assertEqual(self.boto3_client.call_count, 2)

    def test_invalid_max_attempts_is_rejected_before_calling_lambda(self):
        """max_attempts 不是不小於 1 的整數（0、負數、布林、字串、小數）是呼叫端寫錯：拋出 ValueError，不建立 client、不呼叫"""
        for max_attempts in (0, -1, True, False, "2", 1.5, None):
            with self.subTest(max_attempts=max_attempts):
                with self.assertRaises(ValueError):
                    workers.invoke_async_by_name(FUNCTION_NAME, PAYLOAD, max_attempts=max_attempts)

                self.boto3_client.assert_not_called()
                self.client.invoke.assert_not_called()

    def test_invalid_timeouts_are_rejected_before_calling_lambda(self):
        """兩個逾時秒數不是不小於 1 的整數（0、負數、布林、字串、小數、None）是呼叫端寫錯：ValueError，不建立 client、不呼叫"""
        for name in ("connect_timeout_seconds", "read_timeout_seconds"):
            for timeout in (0, -1, True, False, "2", 1.5, None):
                with self.subTest(name=name, timeout=timeout):
                    with self.assertRaisesRegex(ValueError, name):
                        workers.invoke_async_by_name(FUNCTION_NAME, PAYLOAD, **{name: timeout})

                    self.boto3_client.assert_not_called()
                    self.client.invoke.assert_not_called()

    def test_payload_that_cannot_be_serialized_fails_before_calling_lambda(self):
        """事件內容無法轉成 JSON 是呼叫端寫錯：原樣拋出 TypeError，不建立 client、不呼叫，也不會被當成呼叫失敗"""
        with self.assertRaises(TypeError):
            workers.invoke_async_by_name(FUNCTION_NAME, {"job_id": object()})

        self.boto3_client.assert_not_called()
        self.client.invoke.assert_not_called()

    def test_status_code_other_than_202_is_a_malformed_response(self):
        """狀態碼不是 202 時拋出分類 malformed_response 的 ServiceCallFailure；就算是 400 這類拒絕狀態碼也不算確定拒絕

        收到的狀態碼只寫在說明裡，error_http_status 是 None：那個欄位只代表 AWS 錯誤帶的狀態碼。
        """
        for status_code in (200, 201, 204, 400, 403, 404, 413, 429, 500):
            with self.subTest(status_code=status_code):
                self.client.invoke.reset_mock()
                self.client.invoke.return_value = {"StatusCode": status_code}

                with self.assertRaises(workers.ServiceCallFailure) as caught:
                    workers.invoke_async_by_name(FUNCTION_NAME, PAYLOAD)

                self.assertIs(type(caught.exception), workers.ServiceCallFailure)
                self.assertEqual(caught.exception.kind, CallFailureKind.MALFORMED_RESPONSE)
                self.assertIsNone(caught.exception.error_http_status)
                self.assertIn(str(status_code), str(caught.exception))
                self.assertIsNone(caught.exception.error_code)
                self.assertFalse(caught.exception.is_definite_rejection)
                self.assertIsNone(caught.exception.__cause__)
                self.assertEqual(caught.exception.error_type, "ServiceCallFailure")
                self.assertIn(FUNCTION_NAME, str(caught.exception))
                self.client.invoke.assert_called_once()

    def test_response_without_a_usable_status_code_is_a_malformed_response(self):
        """回應沒有 StatusCode，或它不是整數時，同樣是 malformed_response，而且沒有 HTTP 狀態碼"""
        for response in ({}, {"StatusCode": None}, {"StatusCode": "202"}, {"StatusCode": True}):
            with self.subTest(response=response):
                self.client.invoke.reset_mock()
                self.client.invoke.return_value = response

                with self.assertRaises(workers.ServiceCallFailure) as caught:
                    workers.invoke_async_by_name(FUNCTION_NAME, PAYLOAD)

                self.assertEqual(caught.exception.kind, CallFailureKind.MALFORMED_RESPONSE)
                self.assertIsNone(caught.exception.error_http_status)
                self.assertFalse(caught.exception.is_definite_rejection)


if __name__ == "__main__":
    unittest.main()
