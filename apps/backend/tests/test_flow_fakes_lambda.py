"""流程測試替身的測試：Lambda 替身的同步呼叫、替身接到後端的真實流向，以及 flow_wiring 的入口分派。

其他流程測試都信任這些替身，所以替身本身的行為要先被驗證：
- Lambda 替身的同步呼叫：事件與回傳值都經過 JSON 來回、處理函式的例外變成 FunctionError、
  可以安排下一次呼叫被節流、讀取逾時或回傳不是 JSON 物件的內容（可以只指定某個函式）、同步呼叫不進 invocations、
  沒登記的函式名稱會讓測試失敗
- Lambda 替身的非同步呼叫失敗安排：可以安排下一次 Event 呼叫拋出指定的例外、帶錯誤代碼與狀態碼的 AWS 錯誤或讀取逾時
  （可以只指定某個函式），失敗的呼叫照樣記進 invocations，與同步呼叫的安排各自獨立
- 接到後端的真實流向：workers.invoke_sync 經 Lambda 替身呼叫打包服務與任務服務的入口，各種失敗對應成 workers 的例外；
  workers.invoke_async_by_name 以環境裡的名稱呼叫照片函式，各種安排的失敗對應成 ServiceCallFailure
- 任務服務的處理函式用自己的 log 清單：呼叫端在同一個行程裡收集的紀錄，不會被任務服務入口的清空動作清掉
- flow_wiring 的入口分派：run_dispatched_workers 依函式 ARN 或名稱選入口（跳過失敗的呼叫），
  任務服務的非同步呼叫也交給它的入口；handle_event 依 worker 事件類型選入口
- 擷取清理的隔離：接好替身之後，就算環境有 AWS_LAMBDA_FUNCTION_NAME，清理也不會讀真的 /proc、不會停止真的行程
"""

import json
import os
import unittest
from dataclasses import dataclass
from typing import Any
from unittest import mock

import flow_wiring
from botocore.exceptions import ClientError, ReadTimeoutError
from flow_fakes import (
    FUNCTION_ERROR_UNHANDLED,
    INVOKED_FUNCTION_ARN,
    SYNC_ARRANGED_CONTENT,
    SYNC_FUNCTION_ERROR,
    SYNC_PENDING,
    SYNC_RETURNED,
    SYNC_THROTTLED,
    SYNC_TIMED_OUT,
    FakeLambda,
    api_request,
    freeze_time,
    lambda_client_error,
    lambda_context,
    lambda_read_timeout_error,
)
from flow_wiring import (
    EXTRACTION_FUNCTION_NAME,
    JOB_SERVICE_FUNCTION_ARN,
    JOB_SERVICE_FUNCTION_NAME,
    PACKAGER_FUNCTION_ARN,
    PACKAGER_FUNCTION_NAME,
    Entry,
    install_backend_fakes,
    job_service_context,
    load_shared_job_cases,
)

import helper
import workers
from data_models import CallFailureKind
from extraction import browser_cleanup
from jobs import client as job_client
from jobs.errors import MalformedJobError

# 測試用的函式名稱：登記在 FakeLambda 上的處理函式用它來呼叫
FUNCTION_NAME = "fake-function"
# 「只影響指定函式」的測試用的第一個函式名稱：沒有被安排任何結果，呼叫照常執行
FUNCTION_A_NAME = "function-a"
# 「只影響指定函式」的測試用的第二個函式名稱：只有它被安排了結果（例如節流）
FUNCTION_B_NAME = "function-b"
# 任務服務的處理函式測試用的任務 ID
JOB_ID = "job-1"
# 任務服務的處理函式測試用的任務文件在 S3 的位置
JOB_KEY = f"jobs/{JOB_ID}/{JOB_ID}_results.json"
# 處理中而且 AI 欄位讀不懂的 AI 任務：期限（expires_at）是字串，任務服務判斷是否逾期時讀不懂，
# 會回 malformed，並先用 debug_print 記下自己的一筆紀錄
MALFORMED_AI_JOB = {"job_id": JOB_ID, "status": "processing", "parser": "ai", "expires_at": "soon"}
# 呼叫端在呼叫任務服務之前記下的那筆紀錄的訊息：呼叫之後，呼叫端的 log 清單裡還要看得到它
CALLER_ENTRY_MESSAGE = "caller-entry"
# 呼叫端在呼叫任務服務之後記下的那筆紀錄的訊息：證明呼叫之後呼叫端的 log 清單仍然可以繼續收集紀錄
CALLER_LATER_ENTRY_MESSAGE = "caller-later-entry"
# 任務服務記下資料格式錯誤時，那筆紀錄訊息裡的關鍵字：用來認出任務服務自己的紀錄
JOB_SERVICE_ENTRY_KEYWORD = "資料格式錯誤"
# 測試 complete 時固定的現在時間，早於共用任務案例 claimed_with_token 的期限（1900000480），
# 這樣 complete 才會照常寫入結果，而不是因為逾期被拒絕
NOW_BEFORE_EXPIRY = 1900000300


@dataclass
class NotJsonSerializable:
    """測試用的資料類別：不能直接轉成 JSON，用來確認替身會讓「回傳了不能跨過 Lambda 邊界的值」的測試失敗"""

    # 隨便一個欄位，內容不重要
    value: int


def sync_invoke(fake: FakeLambda, payload: Any, function_name: str = FUNCTION_NAME) -> dict:
    """以 RequestResponse 呼叫 Lambda 替身，事件內容先序列化成 JSON 字串，與 workers.invoke_sync 送出的方式相同"""
    return fake.invoke(FunctionName=function_name, InvocationType="RequestResponse", Payload=json.dumps(payload))


def arrange_for_function(fake: FakeLambda, kind: str, function_name: str | None):
    """為下一次呼叫指定函式的同步呼叫安排結果：kind 是 throttle 時安排節流，是 respond 時安排回傳 b"[]"

    Args:
        fake: Lambda 替身
        kind: throttle（節流）或 respond（回傳指定的內容）
        function_name: 安排要套用的函式名稱；None 代表不限函式
    """
    if kind == "throttle":
        fake.throttle_next_call(function_name=function_name)
    else:
        fake.respond_to_next_call_with(b"[]", function_name=function_name)


def async_invoke(fake: FakeLambda, payload: Any, function_name: str = FUNCTION_NAME) -> dict:
    """以 Event 呼叫 Lambda 替身，與 workers.invoke_async 送出的方式相同"""
    return fake.invoke(FunctionName=function_name, InvocationType="Event", Payload=json.dumps(payload))


def caller_debug_messages() -> list[str]:
    """呼叫端 log 清單裡 debug_print 記下的文字，依記下的順序排列

    呼叫端經 jobs.client 呼叫任務服務時，客戶端自己也會以 log_event 記下一筆 job_service_call
    （沒有 message 欄位）；這裡只比對 debug 文字，看呼叫端的紀錄有沒有被任務服務清掉或混進任務服務的紀錄。
    """
    return [entry["message"] for entry in helper.get_logs() if "message" in entry]


def complete_request_for(job: dict) -> dict:
    """擷取 worker 寫回結果的 complete 請求，任務 ID 與認領代號取自已認領的任務"""
    return {
        "op": "complete",
        "job_id": job["job_id"],
        "claim_token": job["worker_claim_token"],
        "result": {
            "total_images": 1,
            "successful_downloads": 1,
            "failure_downloads": 0,
            "image_urls": ["https://blogfiles.pstatic.net/fixture/a.jpg?type=w3840"],
            "errors": [],
            "elapsed_time": 1.5,
        },
    }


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
        """安排節流後，下一次呼叫拋出 exceptions.TooManyRequestsException（帶 429），處理函式不執行；再下一次恢復正常"""
        fake = FakeLambda()
        calls = []
        fake.register(FUNCTION_NAME, lambda event: calls.append(event) or {"ok": True})
        fake.throttle_next_call()

        with self.assertRaises(fake.exceptions.TooManyRequestsException) as raised:
            sync_invoke(fake, {"n": 1})

        self.assertIsInstance(raised.exception, ClientError)
        self.assertEqual(raised.exception.response["Error"]["Code"], "TooManyRequestsException")
        self.assertEqual(raised.exception.response["ResponseMetadata"]["HTTPStatusCode"], 429)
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

    def test_throttle_only_the_named_function(self):
        """帶 function_name 時，只有呼叫那個函式的同步呼叫被節流：其他函式照常執行，也不會用掉這個安排"""
        fake = FakeLambda()
        calls = []
        fake.register(FUNCTION_A_NAME, lambda event: calls.append(("a", event)) or {"from": "a"})
        fake.register(FUNCTION_B_NAME, lambda event: calls.append(("b", event)) or {"from": "b"})
        fake.throttle_next_call(function_name=FUNCTION_B_NAME)

        first = sync_invoke(fake, {"n": 1}, function_name=FUNCTION_A_NAME)
        with self.assertRaises(fake.exceptions.TooManyRequestsException):
            sync_invoke(fake, {"n": 2}, function_name=FUNCTION_B_NAME)
        third = sync_invoke(fake, {"n": 3}, function_name=FUNCTION_B_NAME)

        self.assertEqual(json.loads(first["Payload"].read()), {"from": "a"})
        self.assertEqual(json.loads(third["Payload"].read()), {"from": "b"})
        self.assertEqual(calls, [("a", {"n": 1}), ("b", {"n": 3})])
        outcomes = [record.outcome for record in fake.sync_invocations]
        self.assertEqual(outcomes, [SYNC_RETURNED, SYNC_THROTTLED, SYNC_RETURNED])

    def test_respond_only_for_the_named_function(self):
        """帶 function_name 時，只有呼叫那個函式的同步呼叫回傳指定的內容：其他函式照常執行，也不會用掉這個安排"""
        fake = FakeLambda()
        calls = []
        fake.register(FUNCTION_A_NAME, lambda event: calls.append(("a", event)) or {"from": "a"})
        fake.register(FUNCTION_B_NAME, lambda event: calls.append(("b", event)) or {"from": "b"})
        fake.respond_to_next_call_with(b"[]", function_name=FUNCTION_B_NAME)

        first = sync_invoke(fake, {"n": 1}, function_name=FUNCTION_A_NAME)
        second = sync_invoke(fake, {"n": 2}, function_name=FUNCTION_B_NAME)
        third = sync_invoke(fake, {"n": 3}, function_name=FUNCTION_B_NAME)

        self.assertEqual(json.loads(first["Payload"].read()), {"from": "a"})
        self.assertEqual(second["Payload"].read(), b"[]")
        self.assertEqual(json.loads(third["Payload"].read()), {"from": "b"})
        self.assertEqual(calls, [("a", {"n": 1}), ("b", {"n": 3})])
        outcomes = [record.outcome for record in fake.sync_invocations]
        self.assertEqual(outcomes, [SYNC_RETURNED, SYNC_ARRANGED_CONTENT, SYNC_RETURNED])

    def test_apply_an_arrangement_without_a_function_name_to_whichever_function_is_called_next(self):
        """沒帶 function_name 時照舊：下一次同步呼叫就套用，不論呼叫的是哪個函式，用掉之後恢復正常"""
        fake = FakeLambda()
        fake.register(FUNCTION_A_NAME, lambda event: {"from": "a"})
        fake.register(FUNCTION_B_NAME, lambda event: {"from": "b"})
        fake.throttle_next_call()

        with self.assertRaises(fake.exceptions.TooManyRequestsException):
            sync_invoke(fake, {}, function_name=FUNCTION_B_NAME)
        after = sync_invoke(fake, {}, function_name=FUNCTION_B_NAME)

        self.assertEqual(json.loads(after["Payload"].read()), {"from": "b"})
        outcomes = [record.outcome for record in fake.sync_invocations]
        self.assertEqual(outcomes, [SYNC_THROTTLED, SYNC_RETURNED])

    def test_apply_the_named_arrangement_before_the_one_without_a_function_name(self):
        """同一次呼叫同時符合指定函式與不限函式的安排：用指定函式的，不限函式的留給之後的呼叫

        兩種安排的先後順序都試一次，結果必須相同：函式 B 的第一次呼叫回傳指定的內容，
        第二次呼叫才輪到不限函式的節流，第三次恢復正常。
        """
        for order in ("without_a_function_name_first", "named_first"):
            with self.subTest(order=order):
                fake = FakeLambda()
                fake.register(FUNCTION_B_NAME, lambda event: {"from": "b"})
                if order == "without_a_function_name_first":
                    fake.throttle_next_call()
                    fake.respond_to_next_call_with(b"[]", function_name=FUNCTION_B_NAME)
                else:
                    fake.respond_to_next_call_with(b"[]", function_name=FUNCTION_B_NAME)
                    fake.throttle_next_call()

                first = sync_invoke(fake, {}, function_name=FUNCTION_B_NAME)
                with self.assertRaises(fake.exceptions.TooManyRequestsException):
                    sync_invoke(fake, {}, function_name=FUNCTION_B_NAME)
                third = sync_invoke(fake, {}, function_name=FUNCTION_B_NAME)

                self.assertEqual(first["Payload"].read(), b"[]")
                self.assertEqual(json.loads(third["Payload"].read()), {"from": "b"})
                outcomes = [record.outcome for record in fake.sync_invocations]
                self.assertEqual(outcomes, [SYNC_ARRANGED_CONTENT, SYNC_THROTTLED, SYNC_RETURNED])

    def test_apply_the_arrangement_without_a_function_name_to_another_function_than_the_named_one(self):
        """指定函式 B 的安排與不限函式的安排同時存在：呼叫函式 A 用掉不限函式的，函式 B 的安排原封不動留著"""
        fake = FakeLambda()
        fake.register(FUNCTION_A_NAME, lambda event: {"from": "a"})
        fake.register(FUNCTION_B_NAME, lambda event: {"from": "b"})
        fake.respond_to_next_call_with(b"[]", function_name=FUNCTION_B_NAME)
        fake.throttle_next_call()

        with self.assertRaises(fake.exceptions.TooManyRequestsException):
            sync_invoke(fake, {}, function_name=FUNCTION_A_NAME)
        second = sync_invoke(fake, {}, function_name=FUNCTION_B_NAME)
        third = sync_invoke(fake, {}, function_name=FUNCTION_B_NAME)

        self.assertEqual(second["Payload"].read(), b"[]")
        self.assertEqual(json.loads(third["Payload"].read()), {"from": "b"})
        outcomes = [record.outcome for record in fake.sync_invocations]
        self.assertEqual(outcomes, [SYNC_THROTTLED, SYNC_ARRANGED_CONTENT, SYNC_RETURNED])

    def test_keep_the_arrangements_of_different_functions_apart(self):
        """不同函式各自可以有一個還沒用掉的安排，互不影響：各自在自己函式的下一次呼叫套用"""
        fake = FakeLambda()
        fake.register(FUNCTION_A_NAME, lambda event: {"from": "a"})
        fake.register(FUNCTION_B_NAME, lambda event: {"from": "b"})
        fake.throttle_next_call(function_name=FUNCTION_A_NAME)
        fake.respond_to_next_call_with(b"[]", function_name=FUNCTION_B_NAME)

        response_b = sync_invoke(fake, {}, function_name=FUNCTION_B_NAME)
        with self.assertRaises(fake.exceptions.TooManyRequestsException):
            sync_invoke(fake, {}, function_name=FUNCTION_A_NAME)
        response_a = sync_invoke(fake, {}, function_name=FUNCTION_A_NAME)

        self.assertEqual(response_b["Payload"].read(), b"[]")
        self.assertEqual(json.loads(response_a["Payload"].read()), {"from": "a"})
        outcomes = [(record.function_name, record.outcome) for record in fake.sync_invocations]
        expected = [
            (FUNCTION_B_NAME, SYNC_ARRANGED_CONTENT),
            (FUNCTION_A_NAME, SYNC_THROTTLED),
            (FUNCTION_A_NAME, SYNC_RETURNED),
        ]
        self.assertEqual(outcomes, expected)

    def test_reject_a_second_arrangement_for_the_same_function_before_the_first_is_used(self):
        """同一個函式的前一個安排還沒用掉就再安排：讓測試失敗，訊息指出函式名稱，避免兩個安排悄悄互相蓋掉"""
        for first, second in (("throttle", "throttle"), ("throttle", "respond"), ("respond", "throttle")):
            with self.subTest(first=first, second=second):
                fake = FakeLambda()
                arrange_for_function(fake, first, FUNCTION_B_NAME)

                with self.assertRaises(AssertionError) as raised:
                    arrange_for_function(fake, second, FUNCTION_B_NAME)

                self.assertIn(FUNCTION_B_NAME, str(raised.exception))

    def test_allow_arranging_the_same_function_again_once_the_arrangement_is_used(self):
        """函式 B 的安排用掉之後，可以再為函式 B 安排一次；每次安排都只用一次"""
        fake = FakeLambda()
        fake.register(FUNCTION_B_NAME, lambda event: {"from": "b"})

        for _ in range(2):
            fake.throttle_next_call(function_name=FUNCTION_B_NAME)
            with self.assertRaises(fake.exceptions.TooManyRequestsException):
                sync_invoke(fake, {}, function_name=FUNCTION_B_NAME)
            sync_invoke(fake, {}, function_name=FUNCTION_B_NAME)

        outcomes = [record.outcome for record in fake.sync_invocations]
        self.assertEqual(outcomes, [SYNC_THROTTLED, SYNC_RETURNED] * 2)

    def test_time_out_only_the_next_call(self):
        """安排逾時後，下一次呼叫拋出 botocore 的 ReadTimeoutError，處理函式不執行，紀錄的狀態是 timed_out；再下一次恢復正常"""
        fake = FakeLambda()
        calls = []
        fake.register(FUNCTION_NAME, lambda event: calls.append(event) or {"ok": True})
        fake.time_out_next_call()

        with self.assertRaises(ReadTimeoutError):
            sync_invoke(fake, {"n": 1})

        self.assertEqual(calls, [])
        self.assertEqual(fake.sync_invocations[0].outcome, SYNC_TIMED_OUT)
        response = sync_invoke(fake, {"n": 2})
        self.assertEqual(json.loads(response["Payload"].read()), {"ok": True})
        self.assertEqual(calls, [{"n": 2}])
        self.assertEqual([record.outcome for record in fake.sync_invocations], [SYNC_TIMED_OUT, SYNC_RETURNED])
        self.assertEqual(fake.invocations, [], "同步呼叫不進非同步呼叫的紀錄")

    def test_time_out_only_the_named_function(self):
        """帶 function_name 時，只有呼叫那個函式的同步呼叫逾時：其他函式照常執行，也不會用掉這個安排"""
        fake = FakeLambda()
        fake.register(FUNCTION_A_NAME, lambda event: {"from": "a"})
        fake.register(FUNCTION_B_NAME, lambda event: {"from": "b"})
        fake.time_out_next_call(function_name=FUNCTION_B_NAME)

        response_a = sync_invoke(fake, {}, function_name=FUNCTION_A_NAME)
        with self.assertRaises(ReadTimeoutError):
            sync_invoke(fake, {}, function_name=FUNCTION_B_NAME)
        response_b = sync_invoke(fake, {}, function_name=FUNCTION_B_NAME)

        self.assertEqual(json.loads(response_a["Payload"].read()), {"from": "a"})
        self.assertEqual(json.loads(response_b["Payload"].read()), {"from": "b"})
        outcomes = [record.outcome for record in fake.sync_invocations]
        self.assertEqual(outcomes, [SYNC_RETURNED, SYNC_TIMED_OUT, SYNC_RETURNED])

    def test_reject_a_second_arrangement_for_the_same_target_before_the_time_out_is_used(self):
        """同一個目標（不限函式，或某個函式名稱）已經有還沒用掉的逾時安排，再安排任何結果都讓測試失敗；用掉之後可以再安排"""
        for function_name in (None, FUNCTION_B_NAME):
            with self.subTest(function_name=function_name):
                fake = FakeLambda()
                fake.register(FUNCTION_B_NAME, lambda event: {})
                fake.time_out_next_call(function_name=function_name)

                with self.assertRaises(AssertionError):
                    fake.time_out_next_call(function_name=function_name)
                with self.assertRaises(AssertionError):
                    fake.throttle_next_call(function_name=function_name)

                with self.assertRaises(ReadTimeoutError):
                    sync_invoke(fake, {}, function_name=FUNCTION_B_NAME)
                fake.time_out_next_call(function_name=function_name)

    def test_keep_the_sync_time_out_apart_from_async_calls(self):
        """同步的逾時安排只在同步呼叫用掉：Event 呼叫照常回 202，不會用掉它"""
        fake = FakeLambda()
        fake.register(FUNCTION_NAME, lambda event: {"ok": True})
        fake.time_out_next_call()

        self.assertEqual(async_invoke(fake, {}), {"StatusCode": 202})
        with self.assertRaises(ReadTimeoutError):
            sync_invoke(fake, {})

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


class FakeLambdaEventFailureTest(unittest.TestCase):
    """Lambda 替身的非同步呼叫失敗安排：拋出安排的例外、照樣記下這次呼叫、只用一次，可以只影響某個函式，也不影響同步呼叫"""

    def test_raise_the_arranged_error_once_and_record_the_attempt(self):
        """下一次 Event 呼叫拋出安排的例外；這次呼叫仍記進 invocations 與事件紀錄（error 是那個例外），之後的呼叫回 202"""
        fake = FakeLambda()
        error = RuntimeError("測試安排的失敗")
        fake.fail_next_event_call(error)

        with self.assertRaises(RuntimeError) as raised:
            async_invoke(fake, {"job_id": "first"})
        second = async_invoke(fake, {"job_id": "second"})

        self.assertIs(raised.exception, error)
        self.assertEqual(second, {"StatusCode": 202})
        self.assertEqual([invocation.payload["job_id"] for invocation in fake.invocations], ["first", "second"])
        self.assertIs(fake.invocations[0].error, error)
        self.assertIsNone(fake.invocations[1].error)
        self.assertEqual([invocation.invocation_type for invocation in fake.invocations], ["Event", "Event"])
        self.assertEqual(len(fake.event_log.find("lambda", "invoke")), 2)

    def test_raise_a_client_error_with_the_code_and_the_http_status(self):
        """安排 AWS 錯誤：拋出 botocore 的 ClientError，帶指定的錯誤代碼與 HTTP 狀態碼，操作名稱是 Invoke"""
        fake = FakeLambda()
        fake.fail_next_event_call_with_aws_error("AccessDeniedException", 403)

        with self.assertRaises(ClientError) as raised:
            async_invoke(fake, {})

        response = raised.exception.response
        self.assertEqual(response["Error"]["Code"], "AccessDeniedException")
        self.assertEqual(response["ResponseMetadata"]["HTTPStatusCode"], 403)
        self.assertEqual(raised.exception.operation_name, "Invoke")
        self.assertIsInstance(fake.invocations[0].error, ClientError)

    def test_build_the_same_client_error_as_the_helper_function(self):
        """lambda_client_error 建出的 ClientError 與安排時拋出的內容相同，測試可以直接用它來比對"""
        expected = lambda_client_error("ResourceConflictException", 409)
        fake = FakeLambda()
        fake.fail_next_event_call_with_aws_error("ResourceConflictException", 409)

        with self.assertRaises(ClientError) as raised:
            async_invoke(fake, {})

        self.assertIs(type(raised.exception), type(expected))
        self.assertEqual(raised.exception.response, expected.response)
        self.assertEqual(raised.exception.operation_name, expected.operation_name)

    def test_client_error_class_follows_the_lambda_service_definition(self):
        """Lambda 服務定義裡有的錯誤代碼是同名的 ClientError 子類別，沒有的（AccessDeniedException）就是 ClientError"""
        for code, http_status, class_name in (
            ("TooManyRequestsException", 429, "TooManyRequestsException"),
            ("ResourceConflictException", 409, "ResourceConflictException"),
            ("ResourceNotFoundException", 404, "ResourceNotFoundException"),
            ("AccessDeniedException", 403, "ClientError"),
        ):
            with self.subTest(code=code):
                error = lambda_client_error(code, http_status)

                self.assertIsInstance(error, ClientError)
                self.assertEqual(type(error).__name__, class_name)

    def test_raise_a_read_timeout_error(self):
        """安排逾時：拋出 botocore 的 ReadTimeoutError，也記進 invocations"""
        fake = FakeLambda()
        fake.time_out_next_event_call()

        with self.assertRaises(ReadTimeoutError):
            async_invoke(fake, {})

        self.assertIsInstance(fake.invocations[0].error, ReadTimeoutError)
        self.assertIsInstance(lambda_read_timeout_error(), ReadTimeoutError)

    def test_fail_only_the_named_function(self):
        """指定函式 B：函式 A 的 Event 呼叫照常回 202、也不會用掉安排；函式 B 的下一次呼叫失敗，再下一次回到 202"""
        fake = FakeLambda()
        fake.fail_next_event_call_with_aws_error("AccessDeniedException", 403, function_name=FUNCTION_B_NAME)

        self.assertEqual(async_invoke(fake, {}, function_name=FUNCTION_A_NAME), {"StatusCode": 202})
        with self.assertRaises(ClientError):
            async_invoke(fake, {}, function_name=FUNCTION_B_NAME)
        self.assertEqual(async_invoke(fake, {}, function_name=FUNCTION_B_NAME), {"StatusCode": 202})

        failed = [invocation.error is not None for invocation in fake.invocations]
        self.assertEqual(failed, [False, True, False])

    def test_apply_an_arrangement_without_a_function_name_to_whichever_function_is_called_next(self):
        """沒帶函式名稱的安排：下一次 Event 呼叫就失敗，不論呼叫的是哪個函式，只用一次"""
        fake = FakeLambda()
        fake.time_out_next_event_call()

        with self.assertRaises(ReadTimeoutError):
            async_invoke(fake, {}, function_name=FUNCTION_A_NAME)

        self.assertEqual(async_invoke(fake, {}, function_name=FUNCTION_B_NAME), {"StatusCode": 202})

    def test_apply_the_named_arrangement_before_the_one_without_a_function_name(self):
        """同時有指定函式與不限函式的安排：指定函式的先用，不限函式的留給之後的呼叫"""
        fake = FakeLambda()
        any_error = RuntimeError("不限函式的安排")
        named_error = RuntimeError("指定函式的安排")
        fake.fail_next_event_call(any_error)
        fake.fail_next_event_call(named_error, function_name=FUNCTION_A_NAME)

        with self.assertRaises(RuntimeError) as first:
            async_invoke(fake, {}, function_name=FUNCTION_A_NAME)
        with self.assertRaises(RuntimeError) as second:
            async_invoke(fake, {}, function_name=FUNCTION_A_NAME)

        self.assertIs(first.exception, named_error)
        self.assertIs(second.exception, any_error)
        self.assertEqual(async_invoke(fake, {}, function_name=FUNCTION_A_NAME), {"StatusCode": 202})

    def test_reject_a_second_arrangement_for_the_same_target_before_the_first_is_used(self):
        """同一個目標（不限函式，或某個函式名稱）已經有還沒用掉的安排，再安排會讓測試失敗；用掉之後可以再安排"""
        for function_name in (None, FUNCTION_B_NAME):
            with self.subTest(function_name=function_name):
                fake = FakeLambda()
                fake.time_out_next_event_call(function_name=function_name)

                with self.assertRaises(AssertionError):
                    fake.fail_next_event_call(RuntimeError("第二個安排"), function_name=function_name)

                with self.assertRaises(ReadTimeoutError):
                    async_invoke(fake, {}, function_name=FUNCTION_B_NAME)
                fake.fail_next_event_call(RuntimeError("用掉之後再安排"), function_name=function_name)

    def test_keep_the_arrangements_of_different_targets_apart(self):
        """不同目標（函式 A、函式 B、不限函式）的安排可以同時存在，各自只影響自己的那一次呼叫"""
        fake = FakeLambda()
        fake.fail_next_event_call_with_aws_error("AccessDeniedException", 403, function_name=FUNCTION_A_NAME)
        fake.time_out_next_event_call(function_name=FUNCTION_B_NAME)
        fake.fail_next_event_call(RuntimeError("不限函式"))

        with self.assertRaises(ReadTimeoutError):
            async_invoke(fake, {}, function_name=FUNCTION_B_NAME)
        with self.assertRaises(ClientError):
            async_invoke(fake, {}, function_name=FUNCTION_A_NAME)
        with self.assertRaises(RuntimeError):
            async_invoke(fake, {}, function_name=FUNCTION_A_NAME)
        self.assertEqual(async_invoke(fake, {}, function_name=FUNCTION_A_NAME), {"StatusCode": 202})

    def test_keep_the_event_arrangements_apart_from_the_sync_ones(self):
        """非同步呼叫只用掉非同步的安排，同步呼叫只用掉同步的安排，兩邊的安排互不影響"""
        fake = FakeLambda()
        fake.register(FUNCTION_NAME, lambda event: {"ok": True})
        fake.throttle_next_call()
        fake.time_out_next_event_call()

        with self.assertRaises(ReadTimeoutError):
            async_invoke(fake, {})
        with self.assertRaises(fake.exceptions.TooManyRequestsException):
            sync_invoke(fake, {})

        fake.time_out_next_event_call()
        response = sync_invoke(fake, {})
        self.assertEqual(json.loads(response["Payload"].read()), {"ok": True})
        with self.assertRaises(ReadTimeoutError):
            async_invoke(fake, {})


class WorkersInvokeSyncThroughFakeTest(unittest.TestCase):
    """真正的 workers.invoke_sync 經 Lambda 替身呼叫打包服務與任務服務的入口：接線與各種失敗的對應"""

    def test_name_the_packaging_service_differently_from_the_photo_function(self):
        """打包服務在 Lambda 替身上的名稱與 ARN 都和原函式不同：事件送到哪一支函式才分得出來

        後端沒有任何函式呼叫打包服務，所以這個名稱不再設定成環境變數，只用來登記替身與確認沒有人呼叫它。
        """
        self.assertNotEqual(PACKAGER_FUNCTION_NAME, lambda_context().function_name)
        self.assertNotEqual(PACKAGER_FUNCTION_ARN, INVOKED_FUNCTION_ARN)

    def test_register_the_job_service_under_the_function_name_in_the_environment(self):
        """環境裡的 JOB_SERVICE_FUNCTION_NAME 就是 Lambda 替身上登記的任務服務名稱；名稱、ARN 與另外兩支函式都不同"""
        self.assertEqual(os.environ["JOB_SERVICE_FUNCTION_NAME"], JOB_SERVICE_FUNCTION_NAME)
        self.assertNotIn(JOB_SERVICE_FUNCTION_NAME, ("photos", PACKAGER_FUNCTION_NAME))
        self.assertNotIn(JOB_SERVICE_FUNCTION_ARN, (INVOKED_FUNCTION_ARN, PACKAGER_FUNCTION_ARN))
        context = job_service_context()
        self.assertEqual(context.function_name, JOB_SERVICE_FUNCTION_NAME)
        self.assertEqual(context.invoked_function_arn, JOB_SERVICE_FUNCTION_ARN)

    def test_call_the_job_service_entry(self):
        """invoke_sync 以環境裡的名稱呼叫任務服務的入口：得到內部 API 的結果；無法辨識的請求不碰 S3"""
        backend = install_backend_fakes(self)

        unknown_job = workers.invoke_sync(JOB_SERVICE_FUNCTION_NAME, {"op": "get_packageable", "job_id": "gone"})
        unrecognized = workers.invoke_sync(JOB_SERVICE_FUNCTION_NAME, {"op": "delete", "job_id": "gone"})

        self.assertIs(unknown_job["ok"], False)
        self.assertEqual(unknown_job["error"]["code"], "not_found")
        self.assertEqual(unrecognized["error"]["code"], "bad_request")
        self.assertEqual([call.key for call in backend.s3.calls], ["jobs/gone/gone_results.json"])
        records = backend.lambda_client.sync_invocations
        self.assertEqual([record.function_name for record in records], [JOB_SERVICE_FUNCTION_NAME] * 2)
        self.assertEqual([record.outcome for record in records], [SYNC_RETURNED] * 2)

    def test_map_the_arranged_failures_of_the_job_service_to_the_workers_errors(self):
        """任務服務的安排：節流變成 ServiceThrottledError；函式錯誤與非 JSON 物件的內容變成 ServiceInvocationError"""
        backend = install_backend_fakes(self)
        event = {"op": "get_packageable", "job_id": "gone"}

        backend.lambda_client.throttle_next_call(function_name=JOB_SERVICE_FUNCTION_NAME)
        with self.assertRaises(workers.ServiceThrottledError):
            workers.invoke_sync(JOB_SERVICE_FUNCTION_NAME, event)

        for content in (b"[]", b"not json", b"null"):
            backend.lambda_client.respond_to_next_call_with(content, function_name=JOB_SERVICE_FUNCTION_NAME)
            with self.assertRaises(workers.ServiceInvocationError):
                workers.invoke_sync(JOB_SERVICE_FUNCTION_NAME, event)

        backend.lambda_client.register(JOB_SERVICE_FUNCTION_NAME, mock.Mock(side_effect=RuntimeError("任務服務壞了")))
        with self.assertRaises(workers.ServiceInvocationError):
            workers.invoke_sync(JOB_SERVICE_FUNCTION_NAME, event)
        self.assertEqual(backend.s3.calls, [])
        self.assertEqual(backend.lambda_client.invocations, [])
        self.assertEqual(len(backend.lambda_client.sync_invocations), 5)

    def test_map_the_arranged_timeout_of_the_job_service_to_a_timeout_failure(self):
        """同步呼叫等不到回應變成 timeout 的 ServiceCallFailure：不是確定拒絕，沒有錯誤代碼與狀態碼，底層例外類別是 ReadTimeoutError"""
        backend = install_backend_fakes(self)
        backend.lambda_client.time_out_next_call(function_name=JOB_SERVICE_FUNCTION_NAME)

        with self.assertRaises(workers.ServiceCallFailure) as raised:
            workers.invoke_sync(JOB_SERVICE_FUNCTION_NAME, {"op": "get_packageable", "job_id": "gone"})

        failure = raised.exception
        # 逾時是基底的 ServiceCallFailure，不是節流或函式錯誤的子類別
        self.assertIs(type(failure), workers.ServiceCallFailure)
        self.assertEqual(failure.kind, CallFailureKind.TIMEOUT)
        self.assertIs(failure.is_definite_rejection, False)
        self.assertIsNone(failure.error_code)
        self.assertIsNone(failure.error_http_status)
        self.assertEqual(failure.error_type, "ReadTimeoutError")
        self.assertEqual(backend.s3.calls, [])
        [record] = backend.lambda_client.sync_invocations
        self.assertEqual(record.outcome, SYNC_TIMED_OUT)

    def test_throttle_only_the_job_service_call_nested_in_the_packaging_call(self):
        """巢狀呼叫（呼叫端 → 打包服務 → 任務服務）時，指定任務服務的節流只落在最內層那一段，打包服務那一段照常執行"""
        backend = install_backend_fakes(self)

        def packaging_service_that_calls_the_job_service(event):
            """打包服務的替身處理函式：在裡面同步呼叫任務服務，回報任務服務那一段有沒有被節流"""
            try:
                workers.invoke_sync(JOB_SERVICE_FUNCTION_NAME, {"op": "get_packageable", "job_id": "gone"})
            except workers.ServiceThrottledError:
                return {"job_service": "throttled"}
            return {"job_service": "answered"}

        backend.lambda_client.register(PACKAGER_FUNCTION_NAME, packaging_service_that_calls_the_job_service)
        backend.lambda_client.throttle_next_call(function_name=JOB_SERVICE_FUNCTION_NAME)

        throttled = workers.invoke_sync(PACKAGER_FUNCTION_NAME, {})
        answered = workers.invoke_sync(PACKAGER_FUNCTION_NAME, {})

        self.assertEqual(throttled, {"job_service": "throttled"})
        self.assertEqual(answered, {"job_service": "answered"})
        calls = [(record.function_name, record.outcome) for record in backend.lambda_client.sync_invocations]
        expected = [
            (PACKAGER_FUNCTION_NAME, SYNC_RETURNED),
            (JOB_SERVICE_FUNCTION_NAME, SYNC_THROTTLED),
            (PACKAGER_FUNCTION_NAME, SYNC_RETURNED),
            (JOB_SERVICE_FUNCTION_NAME, SYNC_RETURNED),
        ]
        self.assertEqual(calls, expected)

    def test_call_the_packaging_service_entry(self):
        """invoke_sync 以環境裡的名稱呼叫打包服務的入口：HTTP 請求得到 API Gateway 回應；打包服務不處理的事件被忽略，不碰 S3

        查詢不存在的打包，入口真的讀了 S3，回 404 的回應。入口忽略的事件沒有回傳值，Lambda 的回傳內容是 null，
        不是 JSON 物件，所以 invoke_sync 拋出 ServiceInvocationError；兩次呼叫在替身上的結果都是 returned。
        """
        backend = install_backend_fakes(self)
        query_event = api_request(
            None,
            path="/api/packages/gone",
            method="GET",
            route_key="GET /api/packages/{package_id}",
            path_parameters={"package_id": "gone"},
        )

        unknown_package = workers.invoke_sync(PACKAGER_FUNCTION_NAME, query_event)
        with self.assertRaises(workers.ServiceInvocationError):
            workers.invoke_sync(PACKAGER_FUNCTION_NAME, {"op": "delete_package"})

        self.assertEqual(unknown_package["statusCode"], 404)
        self.assertEqual(json.loads(unknown_package["body"]), {"error": "打包任務不存在"})
        self.assertEqual([call.key for call in backend.s3.calls], ["packages/gone/gone_results.json"])
        self.assertEqual([record.outcome for record in backend.lambda_client.sync_invocations], [SYNC_RETURNED] * 2)

    def test_map_the_arranged_failures_to_the_workers_errors(self):
        """節流變成 ServiceThrottledError；函式錯誤與不是 JSON 物件的內容都變成 ServiceInvocationError"""
        backend = install_backend_fakes(self)
        # 任意的事件內容：這個測試安排的失敗都不會讓打包服務的入口執行，所以內容是什麼都沒有影響
        event = {"note": "任意的事件內容"}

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


class WorkersInvokeAsyncByNameThroughFakeTest(unittest.TestCase):
    """真正的 workers.invoke_async_by_name 經 Lambda 替身呼叫照片函式：接線，與各種安排的失敗對應成 ServiceCallFailure"""

    def test_register_the_photo_function_under_the_extraction_function_name_in_the_environment(self):
        """環境裡的 EXTRACTION_FUNCTION_NAME 就是照片函式替身的名稱：和原函式 context 的名稱相同，而且不是原函式的 ARN"""
        self.assertEqual(os.environ["EXTRACTION_FUNCTION_NAME"], EXTRACTION_FUNCTION_NAME)
        self.assertEqual(lambda_context().function_name, EXTRACTION_FUNCTION_NAME)
        self.assertNotEqual(EXTRACTION_FUNCTION_NAME, INVOKED_FUNCTION_ARN)

    def test_queue_the_event_without_running_anything(self):
        """成功的呼叫只記進 invocations（Event，沒有執行任何東西），也沒有同步呼叫與 S3 呼叫，之後可以由 run_dispatched_workers 執行"""
        backend = install_backend_fakes(self)
        payload = {"_async_worker": True, "_worker_type": "photos", "job_id": "j1"}

        workers.invoke_async_by_name(EXTRACTION_FUNCTION_NAME, payload)

        [invocation] = backend.lambda_client.invocations
        self.assertEqual(invocation.function_name, EXTRACTION_FUNCTION_NAME)
        self.assertEqual(invocation.invocation_type, "Event")
        self.assertEqual(invocation.payload, payload)
        self.assertIsNone(invocation.error)
        self.assertEqual(backend.pending_invocations(), [invocation])
        self.assertEqual(backend.lambda_client.sync_invocations, [])
        self.assertEqual(backend.s3.calls, [])

    def test_map_the_arranged_aws_errors_to_the_workers_failures(self):
        """帶錯誤代碼與狀態碼的 AWS 錯誤變成 ServiceCallFailure：400、403、404、413 是確定拒絕，其他是結果不明

        429 的 TooManyRequestsException 分類成 throttled，其他都是 invoke_error。error_type 是 boto3 例外的類別名稱：
        Lambda 服務定義裡有的代碼是同名的類別，AccessDeniedException 沒有專屬類別，所以是 ClientError。
        """
        backend = install_backend_fakes(self)
        invoke_error = CallFailureKind.INVOKE_ERROR
        aws_errors = (
            ("InvalidParameterValueException", 400, True, invoke_error, "InvalidParameterValueException"),
            ("AccessDeniedException", 403, True, invoke_error, "ClientError"),
            ("ResourceNotFoundException", 404, True, invoke_error, "ResourceNotFoundException"),
            ("RequestTooLargeException", 413, True, invoke_error, "RequestTooLargeException"),
            ("TooManyRequestsException", 429, False, CallFailureKind.THROTTLED, "TooManyRequestsException"),
            ("ResourceConflictException", 409, False, invoke_error, "ResourceConflictException"),
            ("ServiceException", 500, False, invoke_error, "ServiceException"),
        )

        for code, http_status, definite, kind, error_type in aws_errors:
            with self.subTest(code=code):
                backend.lambda_client.fail_next_event_call_with_aws_error(code, http_status)

                with self.assertRaises(workers.ServiceCallFailure) as raised:
                    workers.invoke_async_by_name(EXTRACTION_FUNCTION_NAME, {})

                failure = raised.exception
                self.assertEqual(failure.kind, kind)
                self.assertEqual(failure.error_code, code)
                self.assertEqual(failure.error_http_status, http_status)
                self.assertIs(failure.is_definite_rejection, definite)
                self.assertEqual(failure.error_type, error_type)

        self.assertEqual(len(backend.lambda_client.invocations), len(aws_errors), "每次安排的失敗只呼叫一次，沒有重試")
        self.assertEqual(backend.pending_invocations(), [])

    def test_map_the_arranged_timeout_to_a_timeout_failure(self):
        """讀取逾時變成 timeout 的 ServiceCallFailure：不是確定拒絕，沒有錯誤代碼與狀態碼，底層例外類別是 ReadTimeoutError"""
        backend = install_backend_fakes(self)
        backend.lambda_client.time_out_next_event_call()

        with self.assertRaises(workers.ServiceCallFailure) as raised:
            workers.invoke_async_by_name(EXTRACTION_FUNCTION_NAME, {})

        failure = raised.exception
        self.assertEqual(failure.kind, CallFailureKind.TIMEOUT)
        self.assertIs(failure.is_definite_rejection, False)
        self.assertIsNone(failure.error_code)
        self.assertIsNone(failure.error_http_status)
        self.assertEqual(failure.error_type, "ReadTimeoutError")

    def test_not_catch_an_error_that_is_not_from_botocore(self):
        """不是 botocore 的例外（程式寫錯、不認得的例外）原樣往外拋，不包成 ServiceCallFailure"""
        backend = install_backend_fakes(self)
        error = RuntimeError("不是 AWS 的錯誤")
        backend.lambda_client.fail_next_event_call(error)

        with self.assertRaises(RuntimeError) as raised:
            workers.invoke_async_by_name(EXTRACTION_FUNCTION_NAME, {})

        self.assertIs(raised.exception, error)


class JobServiceLogScopeThroughFakeTest(unittest.TestCase):
    """任務服務的處理函式用自己的 log 清單：呼叫端在同一個行程裡收集的紀錄，不會被任務服務入口的清空動作清掉

    正式環境的任務服務在另一個行程，入口的 helper.clear_logs() 只清它自己的紀錄。
    流程測試在同一個行程裡巢狀執行，flow_wiring 在任務服務的處理函式執行期間換上一份新的 log 清單，結束後還原，
    呼叫端（例如打包 worker）收集的紀錄才會和正式環境一樣留著。
    """

    def setUp(self):
        """測試前後都清空 log 清單，避免這個測試記下的紀錄留到其他測試，或被其他測試的紀錄干擾"""
        helper.clear_logs()
        self.addCleanup(helper.clear_logs)

    def capture_job_service_logs(self) -> list[dict]:
        """包住任務服務的入口，回傳一份清單：每次入口結束時，把它當時用的 log 清單內容追加進去

        處理函式是在換上任務服務自己的 log 清單之後才呼叫入口，所以包住入口就能在換回呼叫端的清單之前，
        看到任務服務自己記下的紀錄。測試結束時自動還原。

        Returns:
            任務服務自己記下的紀錄，依發生順序排列；一開始是空的
        """
        captured: list[dict] = []
        real_handler = flow_wiring.job_service_app.lambda_handler

        def capturing_handler(event, context):
            """呼叫真正的入口，不論返回或拋出例外，結束時都把任務服務自己的 log 清單內容記下來"""
            try:
                return real_handler(event, context)
            finally:
                captured.extend(helper.get_logs())

        self.enterContext(mock.patch.object(flow_wiring.job_service_app, "lambda_handler", new=capturing_handler))
        return captured

    def test_keep_the_entries_of_the_caller_when_the_job_service_clears_its_own(self):
        """呼叫端先記下一筆紀錄，再經客戶端呼叫任務服務：呼叫端的紀錄還在，任務服務自己的紀錄沒有混進來

        任務服務處理 malformed 的 AI 任務時會記下一筆自己的紀錄：它在任務服務自己的清單裡，不在呼叫端的清單裡。
        """
        backend = install_backend_fakes(self)
        backend.s3.seed_json(JOB_KEY, MALFORMED_AI_JOB)
        job_service_logs = self.capture_job_service_logs()
        helper.debug_print(CALLER_ENTRY_MESSAGE)

        with self.assertRaises(MalformedJobError):
            job_client.get_packageable(JOB_ID)

        caller_messages = caller_debug_messages()
        self.assertEqual(caller_messages, [CALLER_ENTRY_MESSAGE], "呼叫端的紀錄要留著，任務服務的紀錄不能混進來")
        job_service_messages = [entry.get("message") for entry in job_service_logs]
        self.assertEqual(len(job_service_messages), 1, "任務服務應該只記下自己的那一筆紀錄")
        self.assertIn(JOB_SERVICE_ENTRY_KEYWORD, job_service_messages[0])
        self.assertEqual([record.outcome for record in backend.lambda_client.sync_invocations], [SYNC_RETURNED])

    def test_keep_collecting_the_entries_of_the_caller_after_the_call(self):
        """呼叫任務服務之後，呼叫端的 log 清單恢復使用：之後記下的紀錄接在原本的紀錄後面，順序不變"""
        backend = install_backend_fakes(self)
        backend.s3.seed_json(JOB_KEY, MALFORMED_AI_JOB)
        helper.debug_print(CALLER_ENTRY_MESSAGE)

        with self.assertRaises(MalformedJobError):
            job_client.get_packageable(JOB_ID)
        helper.debug_print(CALLER_LATER_ENTRY_MESSAGE)

        self.assertEqual(caller_debug_messages(), [CALLER_ENTRY_MESSAGE, CALLER_LATER_ENTRY_MESSAGE])

    def test_restore_the_log_list_of_the_caller_when_the_job_service_fails(self):
        """任務服務以函式錯誤結束（讀任務時 S3 回 AccessDenied）：呼叫端的紀錄一樣留著，之後也繼續收集"""
        backend = install_backend_fakes(self)
        backend.s3.fail("get_object", JOB_KEY, "AccessDenied", 403)
        helper.debug_print(CALLER_ENTRY_MESSAGE)

        with self.assertRaises(workers.ServiceInvocationError):
            workers.invoke_sync(JOB_SERVICE_FUNCTION_NAME, {"op": "get_packageable", "job_id": JOB_ID})
        helper.debug_print(CALLER_LATER_ENTRY_MESSAGE)

        self.assertEqual([record.outcome for record in backend.lambda_client.sync_invocations], [SYNC_FUNCTION_ERROR])
        caller_messages = [entry.get("message") for entry in helper.get_logs()]
        self.assertEqual(caller_messages, [CALLER_ENTRY_MESSAGE, CALLER_LATER_ENTRY_MESSAGE])


class RunDispatchedWorkersTest(unittest.TestCase):
    """run_dispatched_workers 依非同步呼叫的函式名稱或 ARN，把事件交給對應的入口"""

    def arrange_entries(self) -> tuple[mock.Mock, mock.Mock]:
        """把兩個入口換成假的，回傳（原函式入口, 打包服務入口），測試結束自動還原"""
        photo_entry = self.enterContext(mock.patch.object(flow_wiring.app, "lambda_handler"))
        packager_entry = self.enterContext(mock.patch.object(flow_wiring.packager_app, "lambda_handler"))
        return photo_entry, packager_entry

    def test_hand_each_invocation_to_the_entry_of_the_called_function(self):
        """送給照片函式名稱的事件交給原函式入口，送給打包服務 ARN 的交給打包服務入口，各自帶自己的 context"""
        photo_entry, packager_entry = self.arrange_entries()
        backend = install_backend_fakes(self)
        first = {"_async_worker": True, "_worker_type": "photos", "job_id": "first"}
        second = {"_async_worker": True, "_worker_type": "package", "package_id": "second"}
        third = {"_async_worker": True, "_worker_type": "photos", "job_id": "third"}
        queued = (
            (EXTRACTION_FUNCTION_NAME, first),
            (PACKAGER_FUNCTION_ARN, second),
            (EXTRACTION_FUNCTION_NAME, third),
        )
        for function_name, payload in queued:
            async_invoke(backend.lambda_client, payload, function_name=function_name)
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

    def test_hand_an_invocation_addressed_by_the_extraction_function_name_to_the_photo_entry(self):
        """任務服務以照片函式的名稱（不是 ARN）派送的事件，交給原函式入口，帶原函式自己的 context"""
        photo_entry, packager_entry = self.arrange_entries()
        backend = install_backend_fakes(self)
        payload = {"_async_worker": True, "_worker_type": "photos", "job_id": "from-job-service"}
        workers.invoke_async_by_name(EXTRACTION_FUNCTION_NAME, payload)

        executed = backend.run_dispatched_workers()

        self.assertEqual([invocation.payload for invocation in executed], [payload])
        self.assertEqual([call.args[0] for call in photo_entry.call_args_list], [payload])
        photo_context = photo_entry.call_args_list[0].args[1]
        self.assertEqual(photo_context.invoked_function_arn, INVOKED_FUNCTION_ARN)
        self.assertEqual(photo_context.function_name, "photos")
        packager_entry.assert_not_called()
        self.assertEqual(backend.pending_invocations(), [])

    def test_skip_the_invocations_that_were_arranged_to_fail(self):
        """被安排成失敗的呼叫沒有排進佇列：不算 pending，也不執行；只有成功排進佇列的呼叫交給入口"""
        photo_entry, packager_entry = self.arrange_entries()
        backend = install_backend_fakes(self)
        failed_payload = {"_async_worker": True, "_worker_type": "photos", "job_id": "failed"}
        queued_payload = {"_async_worker": True, "_worker_type": "photos", "job_id": "queued"}
        backend.lambda_client.fail_next_event_call_with_aws_error("AccessDeniedException", 403)
        with self.assertRaises(workers.ServiceCallFailure):
            workers.invoke_async_by_name(EXTRACTION_FUNCTION_NAME, failed_payload)
        workers.invoke_async_by_name(EXTRACTION_FUNCTION_NAME, queued_payload)

        self.assertEqual([invocation.payload for invocation in backend.pending_invocations()], [queued_payload])
        executed = backend.run_dispatched_workers()

        self.assertEqual(len(backend.lambda_client.invocations), 2)
        self.assertEqual([invocation.payload for invocation in executed], [queued_payload])
        self.assertEqual([call.args[0] for call in photo_entry.call_args_list], [queued_payload])
        packager_entry.assert_not_called()
        self.assertEqual(backend.pending_invocations(), [])
        self.assertEqual(backend.run_dispatched_workers(), [])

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

    def test_hand_an_invocation_addressed_to_the_job_service_to_the_job_service_entry(self):
        """送給任務服務的非同步呼叫交給任務服務入口，用名稱或 ARN 送來都一樣

        擷取 worker 寫回的 complete 就是這種呼叫。任務真的寫成 completed，
        呼叫端在呼叫之前記下的 log 也留著，不會被任務服務入口的清空動作清掉。
        """
        self.addCleanup(helper.clear_logs)
        for function_name in (JOB_SERVICE_FUNCTION_NAME, JOB_SERVICE_FUNCTION_ARN):
            with self.subTest(function_name=function_name):
                helper.clear_logs()
                backend = install_backend_fakes(self)
                freeze_time(self, NOW_BEFORE_EXPIRY)
                job = load_shared_job_cases()["claimed_with_token"]
                key = f"jobs/{job['job_id']}/{job['job_id']}_results.json"
                backend.s3.seed_json(key, job)
                helper.debug_print(CALLER_ENTRY_MESSAGE)
                request = complete_request_for(job)
                workers.invoke_async_by_name(function_name, request)

                executed = backend.run_dispatched_workers()

                self.assertEqual([invocation.function_name for invocation in executed], [function_name])
                stored = backend.s3.read_json(key)
                self.assertEqual(stored["status"], "completed")
                self.assertEqual(stored["result"], request["result"])
                caller_messages = [entry.get("message") for entry in helper.get_logs()]
                self.assertEqual(caller_messages, [CALLER_ENTRY_MESSAGE], "任務服務入口不能清掉呼叫端的紀錄")

    def test_raise_and_skip_a_job_service_call_that_was_arranged_to_be_rejected(self):
        """送給任務服務的非同步呼叫被 AWS 拒絕：呼叫端拿到 ServiceCallFailure，沒有排進佇列

        run_dispatched_workers 不執行它，pending_invocations 也不算它，任務維持處理中。
        """
        backend = install_backend_fakes(self)
        job = load_shared_job_cases()["claimed_with_token"]
        key = f"jobs/{job['job_id']}/{job['job_id']}_results.json"
        backend.s3.seed_json(key, job)
        backend.lambda_client.fail_next_event_call_with_aws_error(
            "AccessDeniedException", 403, function_name=JOB_SERVICE_FUNCTION_NAME
        )

        with self.assertRaises(workers.ServiceCallFailure):
            workers.invoke_async_by_name(JOB_SERVICE_FUNCTION_NAME, complete_request_for(job))

        # 這次嘗試仍記進 invocations（error 有值），但沒有排進佇列
        [attempt] = backend.lambda_client.invocations
        self.assertIsNotNone(attempt.error)
        self.assertEqual(backend.pending_invocations(), [])
        self.assertEqual(backend.run_dispatched_workers(), [])
        self.assertEqual(backend.s3.read_json(key)["status"], "processing")


# handle_event 依事件選擇入口的案例：每一列是子測試名稱、事件，以及預期收到事件的入口（photo 或 packager）；
# 只有含 _async_worker 標記而且 _worker_type 是 package 的事件交給打包服務，其他事件一律交給原函式，
# 包括任務服務的請求：任務服務沒有背景 worker，不會被 handle_event 自動選中，要測它的入口用 handle_event_at 指定
HANDLE_EVENT_CASES = (
    ("package_worker", {"_async_worker": True, "_worker_type": "package", "package_id": "p1"}, "packager"),
    ("package_worker_with_false_marker", {"_async_worker": False, "_worker_type": "package"}, "packager"),
    ("photos_worker", {"_async_worker": True, "_worker_type": "photos", "job_id": "j1"}, "photo"),
    ("worker_without_type", {"_async_worker": True, "job_id": "j1"}, "photo"),
    ("unknown_worker_type", {"_async_worker": True, "_worker_type": "thumbnail"}, "photo"),
    ("list_worker_type", {"_async_worker": True, "_worker_type": ["package"]}, "photo"),
    ("package_type_without_marker", {"_worker_type": "package", "package_id": "p1"}, "photo"),
    ("http_request", api_request({"action": "package_status", "package_id": "p1"}), "photo"),
    ("job_service_request", {"op": "get_packageable", "job_id": "j1"}, "photo"),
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

    def test_hand_an_event_to_the_job_service_entry_only_when_it_is_named(self):
        """handle_event_at 指定任務服務的入口：沒給 context 時用它自己的，給了就原樣交給它；另外兩個入口不受影響"""
        photo_entry, packager_entry = self.arrange_entries()
        job_service_patch = mock.patch.object(flow_wiring.job_service_app, "lambda_handler", return_value="job-result")
        job_service_entry = self.enterContext(job_service_patch)
        backend = install_backend_fakes(self)
        event = {"op": "get_packageable", "job_id": "j1"}
        given_context = lambda_context("arn:aws:lambda:us-east-1:123456789012:function:given", function_name="given")

        results = [
            backend.handle_event_at(Entry.JOB_SERVICE, event),
            backend.handle_event_at("job_service", event, given_context),
        ]

        self.assertEqual(results, ["job-result", "job-result"])
        contexts = [call.args[1] for call in job_service_entry.call_args_list]
        self.assertEqual([call.args[0] for call in job_service_entry.call_args_list], [event, event])
        self.assertEqual(contexts[0].function_name, JOB_SERVICE_FUNCTION_NAME)
        self.assertEqual(contexts[0].invoked_function_arn, JOB_SERVICE_FUNCTION_ARN)
        self.assertIs(contexts[1], given_context)
        photo_entry.assert_not_called()
        packager_entry.assert_not_called()


class BrowserCleanupIsolationTest(unittest.TestCase):
    """接好替身之後，擷取 worker 的清理碰不到這台機器真正的行程"""

    def test_cleanup_reads_no_real_process_and_stops_none(self):
        """環境有 AWS_LAMBDA_FUNCTION_NAME（清理會當成在 Lambda 裡）時：

        行程資訊目錄是空的替代目錄，不是真的 /proc；停止行程的函式是替身，不會真的送出停止訊號。
        """
        self.enterContext(mock.patch.dict(os.environ, {"AWS_LAMBDA_FUNCTION_NAME": "photos"}))
        kill = self.enterContext(mock.patch.object(os, "kill"))

        install_backend_fakes(self)
        browser_cleanup.stop_process(os.getpid())

        self.assertNotEqual(browser_cleanup.PROC_ROOT, "/proc")
        self.assertEqual(os.listdir(browser_cleanup.PROC_ROOT), [])
        self.assertEqual(browser_cleanup.stop_leftover_browsers(), 0)
        kill.assert_not_called()


if __name__ == "__main__":
    unittest.main()
