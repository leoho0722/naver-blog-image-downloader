"""背景 worker 的分派（workers.dispatch）與同步呼叫（workers.invoke_sync）的單元測試

不連 AWS：dispatch 的測試換上假的 worker 函式，invoke_sync 的測試把 boto3.client 換成假的 Lambda client。
"""

import contextlib
import io
import json
import os
import types
import unittest
from collections.abc import Iterator
from unittest import mock

from botocore.config import Config

import helper
import workers

# 忽略 worker 事件時印出的紀錄名稱（紀錄的 event 欄位），三種忽略原因都用同一個
IGNORED_EVENT_NAME = "worker_event_ignored"

# 同步呼叫測試用的函式名稱，例外訊息要帶著它方便查日誌
FUNCTION_NAME = "test-photo-resources-python-packager"

# 同步呼叫測試用的事件內容，含中文，確認序列化後再解析會得到相同內容
PAYLOAD = {"op": "request_package", "job_id": "任務-1", "indices": [0, 2]}


class FakeTooManyRequestsException(Exception):
    """測試用的節流例外，代替真正 Lambda client 的 client.exceptions.TooManyRequestsException"""


class FakeOtherAwsError(Exception):
    """測試用的其他 AWS 錯誤（例如讀取逾時），invoke_sync 不該攔截它"""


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

    # spectra-scenario: backend-photo-extraction / Run the extraction worker for an event without a worker type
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
        with self.assertRaises(TypeError):
            workers.dispatch({"_async_worker": True}, self.context)
        self.assert_no_handler_called()

    def test_context_is_required(self):
        """context 沒有預設值：漏傳會立刻失敗，入口一定要把自己收到的 Lambda context 交給 dispatch"""
        with self.assertRaises(TypeError):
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


class InvokeSyncTests(unittest.TestCase):
    """workers.invoke_sync：以 RequestResponse 呼叫一次，把節流與失敗轉成各自的例外"""

    def setUp(self):
        """把 boto3.client 換成回傳假 Lambda client 的替身，測試結束自動還原"""
        self.client = mock.Mock(name="假的 Lambda client")
        self.client.exceptions = types.SimpleNamespace(TooManyRequestsException=FakeTooManyRequestsException)
        self.client.invoke.return_value = lambda_response(b'{"ok": true}')
        self.boto3_client = self.enterContext(mock.patch.object(workers.boto3, "client", return_value=self.client))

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
        bodies = [b"", b"not json", b"[1, 2]", b'"text"', b"42", b"null", b"true", b"\x80\x81"]
        for body in bodies:
            with self.subTest(body=body):
                self.client.invoke.reset_mock()
                self.client.invoke.return_value = lambda_response(body)

                with self.assertRaises(workers.ServiceInvocationError) as caught:
                    workers.invoke_sync(FUNCTION_NAME, PAYLOAD)

                self.assertIn(FUNCTION_NAME, str(caught.exception))
                self.assertNotIsInstance(caught.exception, workers.ServiceThrottledError)
                self.client.invoke.assert_called_once()

    def test_other_aws_errors_propagate_unchanged(self):
        """節流以外的 AWS 錯誤（例如讀取逾時）不攔截，原樣往外拋，而且只呼叫一次"""
        error = FakeOtherAwsError("Read timeout on endpoint URL")
        self.client.invoke.side_effect = error

        with self.assertRaises(FakeOtherAwsError) as caught:
            workers.invoke_sync(FUNCTION_NAME, PAYLOAD)

        self.assertIs(caught.exception, error)
        self.client.invoke.assert_called_once()

    def test_throttled_and_invocation_errors_are_independent(self):
        """兩種例外互不繼承：呼叫端只攔節流時，不會連函式執行失敗也一起吞掉，反過來也一樣"""
        self.assertFalse(issubclass(workers.ServiceThrottledError, workers.ServiceInvocationError))
        self.assertFalse(issubclass(workers.ServiceInvocationError, workers.ServiceThrottledError))


if __name__ == "__main__":
    unittest.main()
