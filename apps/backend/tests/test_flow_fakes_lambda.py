"""流程測試替身的測試：Lambda 替身的同步呼叫、替身接到後端的真實流向，以及 flow_wiring 的入口分派。

其他流程測試都信任這些替身，所以替身本身的行為要先被驗證：
- Lambda 替身的同步呼叫：事件與回傳值都經過 JSON 來回、處理函式的例外變成 FunctionError、
  可以安排下一次呼叫被節流或回傳不是 JSON 物件的內容、同步呼叫不進 invocations、沒登記的函式名稱會讓測試失敗
- 接到後端的真實流向：workers.invoke_sync 經 Lambda 替身呼叫打包服務的入口，各種失敗對應成 workers 的例外
- flow_wiring 的入口分派：run_dispatched_workers 依函式 ARN 選入口，handle_event 依 worker 事件類型選入口
"""

import json
import os
import unittest
from dataclasses import dataclass
from typing import Any
from unittest import mock

import flow_wiring
from flow_fakes import (
    FUNCTION_ERROR_UNHANDLED,
    INVOKED_FUNCTION_ARN,
    SYNC_ARRANGED_CONTENT,
    SYNC_FUNCTION_ERROR,
    SYNC_PENDING,
    SYNC_RETURNED,
    SYNC_THROTTLED,
    FakeLambda,
    FakeTooManyRequestsException,
    api_request,
    lambda_context,
)
from flow_wiring import PACKAGER_FUNCTION_ARN, PACKAGER_FUNCTION_NAME, install_backend_fakes

import workers

# 測試用的函式名稱：登記在 FakeLambda 上的處理函式用它來呼叫
FUNCTION_NAME = "fake-function"


@dataclass
class NotJsonSerializable:
    """測試用的資料類別：不能直接轉成 JSON，用來確認替身會讓「回傳了不能跨過 Lambda 邊界的值」的測試失敗"""

    # 隨便一個欄位，內容不重要
    value: int


def sync_invoke(fake: FakeLambda, payload: Any, function_name: str = FUNCTION_NAME) -> dict:
    """以 RequestResponse 呼叫 Lambda 替身，事件內容先序列化成 JSON 字串，與 workers.invoke_sync 送出的方式相同"""
    return fake.invoke(FunctionName=function_name, InvocationType="RequestResponse", Payload=json.dumps(payload))


def async_invoke(fake: FakeLambda, payload: Any, function_name: str = FUNCTION_NAME) -> dict:
    """以 Event 呼叫 Lambda 替身，與 workers.invoke_async 送出的方式相同"""
    return fake.invoke(FunctionName=function_name, InvocationType="Event", Payload=json.dumps(payload))


class FakeLambdaSyncCallTest(unittest.TestCase):
    """Lambda 替身的同步呼叫：依函式名稱執行處理函式，並照正式環境跨過 Lambda 邊界的樣子處理事件與回傳值"""

    def test_send_the_event_and_the_result_through_json(self):
        """事件與回傳值都經過 JSON 來回：tuple 變清單、數字鍵變字串，處理函式拿到的事件是另外解析的一份"""
        fake = FakeLambda()
        received = []

        def handler(event):
            received.append(event)
            event["indices"].append(99)
            return {"pair": (1, 2), 5: "數字鍵", "text": "中文"}

        fake.register(FUNCTION_NAME, handler)

        response = sync_invoke(fake, {"indices": [0, 2], "text": "任務"})

        self.assertEqual(response["StatusCode"], 200)
        self.assertNotIn("FunctionError", response)
        self.assertEqual(json.loads(response["Payload"].read()), {"pair": [1, 2], "5": "數字鍵", "text": "中文"})
        self.assertEqual(received, [{"indices": [0, 2, 99], "text": "任務"}])
        # 處理函式改動它拿到的事件，不會影響替身保存的紀錄
        record = fake.sync_invocations[0]
        self.assertEqual(record.payload, {"indices": [0, 2], "text": "任務"})
        self.assertEqual(record.raw_payload, json.dumps({"indices": [0, 2], "text": "任務"}))
        self.assertEqual(record.function_name, FUNCTION_NAME)
        self.assertEqual(record.outcome, SYNC_RETURNED)
        self.assertEqual(record.result, {"pair": [1, 2], "5": "數字鍵", "text": "中文"})
        self.assertIsNone(record.error)

    def test_fail_the_test_when_the_result_cannot_be_serialized(self):
        """處理函式回傳了不能轉成 JSON 的值（例如資料類別、集合）：讓測試失敗，不包成函式錯誤，也不默默吞掉"""
        for case_name, value in (("dataclass", NotJsonSerializable(1)), ("set", {1, 2})):
            with self.subTest(case_name=case_name):
                fake = FakeLambda()
                fake.register(FUNCTION_NAME, lambda event, value=value: value)

                with self.assertRaises(AssertionError) as raised:
                    sync_invoke(fake, {})

                self.assertIn(FUNCTION_NAME, str(raised.exception))
                self.assertNotEqual(fake.sync_invocations[0].outcome, SYNC_FUNCTION_ERROR)

    def test_wrap_an_exception_as_a_function_error(self):
        """處理函式拋出例外時，例外不穿出 invoke：回 200 與 FunctionError，回應內容有錯誤訊息與例外型別，紀錄留著例外"""
        fake = FakeLambda()
        error = ValueError("壞掉了")

        def handler(event):
            raise error

        fake.register(FUNCTION_NAME, handler)

        response = sync_invoke(fake, {})

        self.assertEqual(response["StatusCode"], 200)
        self.assertEqual(response["FunctionError"], FUNCTION_ERROR_UNHANDLED)
        self.assertEqual(json.loads(response["Payload"].read()), {"errorMessage": "壞掉了", "errorType": "ValueError"})
        record = fake.sync_invocations[0]
        self.assertEqual(record.outcome, SYNC_FUNCTION_ERROR)
        self.assertIs(record.error, error)
        self.assertIsNone(record.result)

    def test_throttle_only_the_next_call(self):
        """安排節流後，下一次呼叫拋出替身的 TooManyRequestsException，處理函式不執行；再下一次恢復正常"""
        fake = FakeLambda()
        calls = []
        fake.register(FUNCTION_NAME, lambda event: calls.append(event) or {"ok": True})
        self.assertIs(fake.exceptions.TooManyRequestsException, FakeTooManyRequestsException)
        fake.throttle_next_call()

        with self.assertRaises(fake.exceptions.TooManyRequestsException):
            sync_invoke(fake, {"n": 1})

        self.assertEqual(calls, [])
        self.assertEqual(fake.sync_invocations[0].outcome, SYNC_THROTTLED)
        response = sync_invoke(fake, {"n": 2})
        self.assertEqual(json.loads(response["Payload"].read()), {"ok": True})
        self.assertEqual(calls, [{"n": 2}])
        self.assertEqual([record.outcome for record in fake.sync_invocations], [SYNC_THROTTLED, SYNC_RETURNED])

    def test_respond_with_the_arranged_content_only_once(self):
        """安排好的內容（不是 JSON 物件、不是合法 JSON、不是合法文字）原樣交給呼叫端，處理函式不執行；只用一次"""
        for content in (b"[]", b"not json", b"null", b"\xff\xfe"):
            with self.subTest(content=content):
                fake = FakeLambda()
                calls = []
                fake.register(FUNCTION_NAME, lambda event, calls=calls: calls.append(event) or {"ok": True})
                fake.respond_to_next_call_with(content)

                response = sync_invoke(fake, {"n": 1})

                self.assertEqual(response["StatusCode"], 200)
                self.assertNotIn("FunctionError", response)
                self.assertEqual(response["Payload"].read(), content)
                self.assertEqual(calls, [])
                self.assertEqual(fake.sync_invocations[0].outcome, SYNC_ARRANGED_CONTENT)
                self.assertEqual(fake.sync_invocations[0].response_content, content)
                sync_invoke(fake, {"n": 2})
                self.assertEqual(calls, [{"n": 2}])

    def test_reject_a_second_arrangement_before_the_first_is_used(self):
        """前一個安排還沒用掉就再安排：讓測試失敗，避免兩個安排悄悄互相蓋掉"""
        for first, second in (("throttle", "throttle"), ("throttle", "respond"), ("respond", "throttle")):
            with self.subTest(first=first, second=second):
                fake = FakeLambda()
                arrangements = {
                    "throttle": fake.throttle_next_call,
                    "respond": lambda fake=fake: fake.respond_to_next_call_with(b"[]"),
                }
                arrangements[first]()

                with self.assertRaises(AssertionError):
                    arrangements[second]()

    def test_keep_sync_calls_apart_from_async_calls(self):
        """Event 只進 invocations 與事件紀錄的 invoke，不執行處理函式；同步呼叫只進 sync_invocations 與 invoke_sync"""
        fake = FakeLambda()
        calls = []
        fake.register(FUNCTION_NAME, lambda event: calls.append(event) or {})

        async_response = async_invoke(fake, {"_async_worker": True, "_worker_type": "package"})
        sync_invoke(fake, {"n": 1})

        self.assertEqual(async_response, {"StatusCode": 202})
        self.assertEqual(calls, [{"n": 1}])
        self.assertEqual(len(fake.invocations), 1)
        self.assertEqual(fake.invocations[0].invocation_type, "Event")
        self.assertEqual(fake.invocations[0].function_name, FUNCTION_NAME)
        self.assertEqual(len(fake.sync_invocations), 1)
        async_events = fake.event_log.find("lambda", "invoke")
        sync_events = fake.event_log.find("lambda", "invoke_sync")
        self.assertEqual([event.target for event in async_events], ["package"])
        self.assertEqual([event.target for event in sync_events], [FUNCTION_NAME])
        self.assertLess(async_events[0].sequence, sync_events[0].sequence)
        self.assertEqual(fake.sync_invocations[0].sequence, sync_events[0].sequence)

    def test_fail_the_test_for_an_unregistered_function_name(self):
        """同步呼叫沒有登記的函式名稱：讓測試失敗，訊息指出名稱與已登記的名稱；Event 呼叫不需要登記"""
        fake = FakeLambda()
        fake.register("registered-function", lambda event: {})

        with self.assertRaises(AssertionError) as raised:
            sync_invoke(fake, {}, function_name="missing-function")

        self.assertIn("missing-function", str(raised.exception))
        self.assertIn("registered-function", str(raised.exception))
        self.assertEqual(fake.sync_invocations[0].outcome, SYNC_PENDING)
        self.assertEqual(async_invoke(fake, {}, function_name="missing-function"), {"StatusCode": 202})

    def test_use_the_latest_registered_handler(self):
        """同一個名稱再登記一次就換掉原本的處理函式：測試可以把某支函式暫時換成回傳固定結果的處理函式"""
        fake = FakeLambda()
        fake.register(FUNCTION_NAME, lambda event: {"version": 1})
        fake.register(FUNCTION_NAME, lambda event: {"version": 2})

        response = sync_invoke(fake, {})

        self.assertEqual(json.loads(response["Payload"].read()), {"version": 2})

    def test_reject_other_invocation_types(self):
        """只認得 Event 與 RequestResponse：其他呼叫方式（例如 DryRun）沒有替身的行為，讓測試失敗，也不留下紀錄"""
        fake = FakeLambda()

        with self.assertRaises(AssertionError):
            fake.invoke(FunctionName=FUNCTION_NAME, InvocationType="DryRun", Payload="{}")

        self.assertEqual(fake.invocations, [])
        self.assertEqual(fake.sync_invocations, [])

    def test_default_to_a_sync_call_and_accept_bytes_and_extra_arguments(self):
        """沒帶 InvocationType 時與 boto3 相同當成 RequestResponse；Payload 可以是位元組；其他參數留在紀錄裡"""
        fake = FakeLambda()
        fake.register(FUNCTION_NAME, lambda event: {"echo": event})

        response = fake.invoke(FunctionName=FUNCTION_NAME, Payload=json.dumps({"n": 1}).encode("utf-8"), Qualifier="7")

        self.assertEqual(json.loads(response["Payload"].read()), {"echo": {"n": 1}})
        self.assertEqual(fake.invocations, [])
        self.assertEqual(fake.sync_invocations[0].extra, {"Qualifier": "7"})

    def test_keep_the_registrations_apart_between_backends(self):
        """每個 install_backend_fakes 都新建替身：在一個替身登記的處理函式，不會出現在另一個替身上"""
        first = install_backend_fakes(self)
        second = install_backend_fakes(self)
        first.lambda_client.register("only-in-first", lambda event: {})

        first_response = sync_invoke(first.lambda_client, {}, function_name="only-in-first")

        self.assertEqual(json.loads(first_response["Payload"].read()), {})
        with self.assertRaises(AssertionError):
            sync_invoke(second.lambda_client, {}, function_name="only-in-first")


class WorkersInvokeSyncThroughFakeTest(unittest.TestCase):
    """真正的 workers.invoke_sync 經 Lambda 替身呼叫打包服務的入口：接線與各種失敗的對應"""

    def test_register_the_packaging_service_under_the_function_name_in_the_environment(self):
        """原函式環境裡的 PACKAGER_FUNCTION_NAME 就是 Lambda 替身上登記的打包服務名稱，而且和原函式的 ARN 不同"""
        self.assertEqual(os.environ["PACKAGER_FUNCTION_NAME"], PACKAGER_FUNCTION_NAME)
        self.assertNotEqual(PACKAGER_FUNCTION_ARN, INVOKED_FUNCTION_ARN)

    def test_call_the_packaging_service_entry(self):
        """invoke_sync 以環境裡的名稱呼叫打包服務的入口：得到內部 API 的結果；無法辨識的請求不碰 S3"""
        backend = install_backend_fakes(self)

        unknown_package = workers.invoke_sync(PACKAGER_FUNCTION_NAME, {"op": "get_package", "package_id": "gone"})
        unrecognized = workers.invoke_sync(PACKAGER_FUNCTION_NAME, {"op": "delete_package"})

        self.assertIs(unknown_package["ok"], False)
        self.assertEqual(unknown_package["error"]["code"], "not_found")
        self.assertEqual(unrecognized["error"]["code"], "bad_request")
        self.assertEqual([call.key for call in backend.s3.calls], ["packages/gone/gone_results.json"])
        self.assertEqual([record.outcome for record in backend.lambda_client.sync_invocations], [SYNC_RETURNED] * 2)

    def test_map_the_arranged_failures_to_the_workers_errors(self):
        """節流變成 ServiceThrottledError；函式錯誤與不是 JSON 物件的內容都變成 ServiceInvocationError"""
        backend = install_backend_fakes(self)
        event = {"op": "get_package", "package_id": "gone"}

        backend.lambda_client.throttle_next_call()
        with self.assertRaises(workers.ServiceThrottledError):
            workers.invoke_sync(PACKAGER_FUNCTION_NAME, event)

        for content in (b"[]", b"not json", b"null"):
            backend.lambda_client.respond_to_next_call_with(content)
            with self.assertRaises(workers.ServiceInvocationError):
                workers.invoke_sync(PACKAGER_FUNCTION_NAME, event)

        backend.lambda_client.register(PACKAGER_FUNCTION_NAME, mock.Mock(side_effect=RuntimeError("打包服務壞了")))
        with self.assertRaises(workers.ServiceInvocationError):
            workers.invoke_sync(PACKAGER_FUNCTION_NAME, event)
        self.assertEqual(backend.s3.calls, [])
        self.assertEqual(backend.lambda_client.invocations, [])
        self.assertEqual(len(backend.lambda_client.sync_invocations), 5)


class RunDispatchedWorkersTest(unittest.TestCase):
    """run_dispatched_workers 依非同步呼叫的函式 ARN，把事件交給對應的入口"""

    def arrange_entries(self) -> tuple[mock.Mock, mock.Mock]:
        """把兩個入口換成假的，回傳（原函式入口, 打包服務入口），測試結束自動還原"""
        photo_entry = self.enterContext(mock.patch.object(flow_wiring.app, "lambda_handler"))
        packager_entry = self.enterContext(mock.patch.object(flow_wiring.packager_app, "lambda_handler"))
        return photo_entry, packager_entry

    def test_hand_each_invocation_to_the_entry_of_the_called_function(self):
        """送給原函式 ARN 的事件交給原函式入口，送給打包服務 ARN 的交給打包服務入口，各自帶自己的 context"""
        photo_entry, packager_entry = self.arrange_entries()
        backend = install_backend_fakes(self)
        first = {"_async_worker": True, "_worker_type": "photos", "job_id": "first"}
        second = {"_async_worker": True, "_worker_type": "package", "package_id": "second"}
        third = {"_async_worker": True, "_worker_type": "photos", "job_id": "third"}
        queued = (
            (INVOKED_FUNCTION_ARN, first),
            (PACKAGER_FUNCTION_ARN, second),
            (INVOKED_FUNCTION_ARN, third),
        )
        for function_arn, payload in queued:
            async_invoke(backend.lambda_client, payload, function_name=function_arn)
        self.assertEqual(len(backend.pending_invocations()), 3)

        executed = backend.run_dispatched_workers()

        self.assertEqual([invocation.payload for invocation in executed], [first, second, third])
        self.assertEqual([call.args[0] for call in photo_entry.call_args_list], [first, third])
        for call in photo_entry.call_args_list:
            self.assertEqual(call.args[1].invoked_function_arn, INVOKED_FUNCTION_ARN)
            self.assertEqual(call.args[1].function_name, "photos")
        self.assertEqual([call.args[0] for call in packager_entry.call_args_list], [second])
        packager_context = packager_entry.call_args_list[0].args[1]
        self.assertEqual(packager_context.invoked_function_arn, PACKAGER_FUNCTION_ARN)
        self.assertEqual(packager_context.function_name, PACKAGER_FUNCTION_NAME)
        # 已經執行過的呼叫不會再執行一次
        self.assertEqual(backend.pending_invocations(), [])
        self.assertEqual(backend.run_dispatched_workers(), [])
        self.assertEqual(photo_entry.call_count, 2)
        self.assertEqual(packager_entry.call_count, 1)

    def test_fail_for_a_function_arn_it_does_not_know(self):
        """呼叫的函式 ARN 不是原函式也不是打包服務：讓測試失敗，訊息指出 ARN，兩個入口都沒有執行"""
        photo_entry, packager_entry = self.arrange_entries()
        backend = install_backend_fakes(self)
        unknown_arn = "arn:aws:lambda:us-east-1:123456789012:function:unknown"
        async_invoke(backend.lambda_client, {"_async_worker": True}, function_name=unknown_arn)

        with self.assertRaises(AssertionError) as raised:
            backend.run_dispatched_workers()

        self.assertIn(unknown_arn, str(raised.exception))
        photo_entry.assert_not_called()
        packager_entry.assert_not_called()


# handle_event 依事件選擇入口的案例：每一列是子測試名稱、事件，以及預期收到事件的入口（photo 或 packager）；
# 只有含 _async_worker 標記而且 _worker_type 是 package 的事件交給打包服務，其他事件一律交給原函式
HANDLE_EVENT_CASES = (
    ("package_worker", {"_async_worker": True, "_worker_type": "package", "package_id": "p1"}, "packager"),
    ("package_worker_with_false_marker", {"_async_worker": False, "_worker_type": "package"}, "packager"),
    ("photos_worker", {"_async_worker": True, "_worker_type": "photos", "job_id": "j1"}, "photo"),
    ("worker_without_type", {"_async_worker": True, "job_id": "j1"}, "photo"),
    ("unknown_worker_type", {"_async_worker": True, "_worker_type": "thumbnail"}, "photo"),
    ("list_worker_type", {"_async_worker": True, "_worker_type": ["package"]}, "photo"),
    ("package_type_without_marker", {"_worker_type": "package", "package_id": "p1"}, "photo"),
    ("http_request", api_request({"action": "package_status", "package_id": "p1"}), "photo"),
    ("internal_request", {"op": "get_package", "package_id": "p1"}, "photo"),
    ("string_event", "package", "photo"),
    ("null_event", None, "photo"),
)


class HandleEventRoutingTest(unittest.TestCase):
    """Backend.handle_event 照正式環境的流向選擇入口：package worker 事件交給打包服務，其他事件交給原函式"""

    def arrange_entries(self) -> tuple[mock.Mock, mock.Mock]:
        """把兩個入口換成各自有固定回傳值的假入口，回傳（原函式入口, 打包服務入口），測試結束自動還原"""
        photo_patch = mock.patch.object(flow_wiring.app, "lambda_handler", return_value="photo-result")
        packager_patch = mock.patch.object(flow_wiring.packager_app, "lambda_handler", return_value="packager-result")
        return self.enterContext(photo_patch), self.enterContext(packager_patch)

    def test_choose_the_entry_by_the_worker_type_of_the_event(self):
        """每一種事件只交給預期的入口一次，回傳值就是那個入口的回傳值，另一個入口完全沒有被呼叫"""
        photo_entry, packager_entry = self.arrange_entries()
        entries = {"photo": photo_entry, "packager": packager_entry}
        backend = install_backend_fakes(self)
        for case_name, event, expected_entry in HANDLE_EVENT_CASES:
            with self.subTest(case_name=case_name):
                photo_entry.reset_mock()
                packager_entry.reset_mock()

                result = backend.handle_event(event)

                self.assertEqual(result, f"{expected_entry}-result")
                self.assertEqual(entries[expected_entry].call_count, 1)
                self.assertEqual(entries[expected_entry].call_args.args[0], event)
                for name, entry in entries.items():
                    if name != expected_entry:
                        entry.assert_not_called()

    def test_use_the_context_of_the_chosen_entry_unless_one_is_given(self):
        """沒給 context 時各入口用自己的 context（函式名稱與 ARN 都不同）；給了就原樣交給選中的入口"""
        photo_entry, packager_entry = self.arrange_entries()
        backend = install_backend_fakes(self)
        package_event = {"_async_worker": True, "_worker_type": "package"}
        photos_event = {"_async_worker": True, "_worker_type": "photos"}
        given_context = lambda_context("arn:aws:lambda:us-east-1:123456789012:function:given", function_name="given")

        backend.handle_event(package_event)
        backend.handle_event(photos_event)
        backend.handle_event(package_event, given_context)
        backend.handle_event(photos_event, given_context)

        packager_contexts = [call.args[1] for call in packager_entry.call_args_list]
        photo_contexts = [call.args[1] for call in photo_entry.call_args_list]
        self.assertEqual(len(packager_contexts), 2)
        self.assertEqual(packager_contexts[0].function_name, PACKAGER_FUNCTION_NAME)
        self.assertEqual(packager_contexts[0].invoked_function_arn, PACKAGER_FUNCTION_ARN)
        self.assertIs(packager_contexts[1], given_context)
        self.assertEqual(len(photo_contexts), 2)
        self.assertEqual(photo_contexts[0].function_name, "photos")
        self.assertEqual(photo_contexts[0].invoked_function_arn, INVOKED_FUNCTION_ARN)
        self.assertIs(photo_contexts[1], given_context)


if __name__ == "__main__":
    unittest.main()
