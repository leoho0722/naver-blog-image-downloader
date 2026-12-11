"""背景 worker 的分派（workers.dispatch）與同步呼叫（workers.invoke_sync）的單元測試

不連 AWS：dispatch 的測試換上假的 worker 函式，invoke_sync 的測試把 boto3.client 換成假的 Lambda client。
"""

import io
import json
import types
import unittest
from unittest import mock

from botocore.config import Config

import workers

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


class DispatchTests(unittest.TestCase):
    """workers.dispatch：只執行這個入口負責的 worker 類型，其他一律忽略"""

    def setUp(self):
        """把註冊表換成只有兩個假 worker（photos、package），測試結束自動還原，不污染其他測試"""
        self.photos_handler = mock.Mock(name="photos 處理函式")
        self.package_handler = mock.Mock(name="package 處理函式")
        registry = {"photos": self.photos_handler, "package": self.package_handler}
        self.enterContext(mock.patch.dict(workers._registry, registry, clear=True))

    def assert_no_handler_called(self):
        """兩個假 worker 都沒有被執行"""
        self.photos_handler.assert_not_called()
        self.package_handler.assert_not_called()

    def test_runs_only_the_handler_of_the_event_type(self):
        """事件類型在入口負責的集合裡時，只執行該類型的 worker，並把整個事件交給它"""
        event = {"_async_worker": True, "_worker_type": "package", "job_id": "job-1"}
        result = workers.dispatch(event, frozenset({"photos", "package"}))
        self.assertIsNone(result)
        self.package_handler.assert_called_once_with(event)
        self.photos_handler.assert_not_called()

    def test_ignores_registered_type_outside_the_set(self):
        """事件類型已登記、但不在入口負責的集合裡，直接忽略：不執行、不拋錯、回傳 None"""
        cases = [
            ("photos", {"package"}),
            ("package", {"photos"}),
            ("photos", set()),
        ]
        for worker_type, worker_types in cases:
            with self.subTest(worker_type=worker_type, worker_types=worker_types):
                event = {"_async_worker": True, "_worker_type": worker_type, "job_id": "job-1"}
                self.assertIsNone(workers.dispatch(event, worker_types))
                self.assert_no_handler_called()

    # spectra-scenario: backend-photo-extraction / Run the extraction worker for an event without a worker type
    def test_event_without_type_runs_photos_worker(self):
        """事件沒帶 _worker_type 時照舊當成 photos：photos 在集合裡就執行擷取 worker，打包 worker 不執行"""
        event = {"_async_worker": True, "job_id": "job-1", "blog_url": "https://blog.naver.com/example"}
        workers.dispatch(event, frozenset({"photos", "package"}))
        self.photos_handler.assert_called_once_with(event)
        self.package_handler.assert_not_called()

    def test_event_without_type_is_ignored_when_photos_is_not_in_the_set(self):
        """事件沒帶 _worker_type 會被當成 photos，所以只負責 package 的入口要忽略它，不能誤執行擷取 worker"""
        event = {"_async_worker": True, "job_id": "job-1", "blog_url": "https://blog.naver.com/example"}
        self.assertIsNone(workers.dispatch(event, frozenset({"package"})))
        self.assert_no_handler_called()

    def test_ignores_unregistered_type_even_if_in_the_set(self):
        """類型在集合裡、但沒有登記任何 worker 時，直接忽略，不拋錯"""
        event = {"_async_worker": True, "_worker_type": "unknown"}
        self.assertIsNone(workers.dispatch(event, frozenset({"photos", "package", "unknown"})))
        self.assert_no_handler_called()

    def test_ignores_non_string_type(self):
        """事件的 _worker_type 不是字串（例如手動組出的事件帶了清單）時直接忽略，不拋 TypeError"""
        for worker_type in (None, 123, ["photos"], {"photos": True}):
            with self.subTest(worker_type=worker_type):
                event = {"_async_worker": True, "_worker_type": worker_type}
                self.assertIsNone(workers.dispatch(event, frozenset({"photos", "package"})))
                self.assert_no_handler_called()

    def test_rejects_a_string_as_worker_types(self):
        """worker_types 誤傳成字串（"photos" 會被逐字元比對）時明確失敗，而不是悄悄比錯"""
        event = {"_async_worker": True, "_worker_type": "photos"}
        with self.assertRaises(TypeError):
            workers.dispatch(event, "photos")
        self.assert_no_handler_called()

    def test_worker_types_is_required(self):
        """worker_types 沒有預設值：漏傳會立刻失敗，每個入口都得明確列出自己負責的類型"""
        with self.assertRaises(TypeError):
            workers.dispatch({"_async_worker": True})
        self.assert_no_handler_called()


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
