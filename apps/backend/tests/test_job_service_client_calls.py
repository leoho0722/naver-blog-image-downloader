"""任務服務客戶端（jobs.client）的呼叫測試：驗證每次呼叫的請求、時間限制、錯誤還原與 job_service_call 紀錄

對應 spec backend-job-service 的需求「Python callers log every job service call」，
以及 backend-photo-extraction 的情境「Bound the time of each job service call」。

客戶端的 Lambda client 換成假的（workers.boto3.client），測試直接檢查送出的請求、client 的設定與印到標準輸出的紀錄，
不連 AWS，也不執行任務服務。分成幾段：
- 紀錄（CallOutcomeLogTest）：範例表「Call outcomes」的每一列（get_packageable 回 not_ready 那一列由打包服務呼叫，
  放在 PackagingServiceCallLogTest），加上五個函式各自成功與失敗時的紀錄、整數毫秒、紀錄不含請求與回答的內容、
  函式名稱沒設定時不呼叫也不印
- 錯誤還原（RuleErrorRestoreTest）：claim 與 save_extraction_log 的規則錯誤還原成 jobs.errors 的具名例外，
  bad_request 拋 UnmappedJobServiceRuleError，不認得的代號與形狀不對拋 ServiceInvocationError；既有 get_packageable 的行為不變；
  共用範例裡這兩個操作的回答也照同樣的規則解讀
- 請求（RequestShapeTest）：每個新操作組出的請求等於 contracts/job/operations.json 同操作範例的 request
- 時間限制（CallLimitTest）：範例表「Call limits」的每一列，加上 claim 的設定；invoke_sync 新增的連線逾時參數
- 大小（RequestSizeTest）：complete 與 fail 剛好 262144 位元組仍送出，多一個位元組就不送
- 參數誤用（FailArgumentTest）：fail 的 result 與 timed_out 沒有剛好給一個時拋 ValueError，不送出
- 打包服務（PackagingServiceCallLogTest）：打包服務呼叫 get_packageable 回 not_ready 時印出的紀錄

S3 與 Lambda 在最後一段用記憶體替身，時間用固定時鐘。
"""

import contextlib
import io
import json
import os
import types
import unittest
from collections.abc import Callable, Iterator
from dataclasses import dataclass
from typing import Any
from unittest import mock

import botocore.exceptions
from botocore.config import Config
from flow_fakes import api_request, event_json_lines, freeze_time, response_body
from flow_wiring import SHARED_JOB_OPERATIONS_PATH, Entry, install_backend_fakes

import helper
import workers
from data_models import CallFailureKind, JobServiceErrorCode, JobServiceOperation
from jobs import client as job_client
from jobs.errors import (
    ClaimMismatchError,
    JobAlreadyClaimedError,
    JobConflictError,
    JobExpiredError,
    JobNotFoundError,
    JobNotProcessingError,
    JobNotReadyError,
    JobRequestMismatchError,
    MalformedJobError,
)

# 環境變數名稱：任務服務函式的名稱
FUNCTION_NAME_ENV = "JOB_SERVICE_FUNCTION_NAME"
# 測試用的任務服務函式 ARN：含帳號 ID 與函式名稱，確認它們不會被放進 job_service_call 紀錄
FUNCTION_ARN = "arn:aws:lambda:us-east-1:123456789012:function:test-photo-resources-python-jobs"
# 測試用的任務 ID，也是共用範例裡一般任務的任務 ID
JOB_ID = "00000000-0000-4000-8000-000000000011"
# 測試用的認領代號（小寫 UUID），不能出現在紀錄裡
CLAIM_TOKEN = "00000000-0000-4000-8000-0000000000a1"
# 測試用的 Lambda request id
REQUEST_ID = "r-3"
# 任務保存的文章網址，不能出現在紀錄裡
BLOG_URL = "https://blog.naver.com/fixture-user/225000000011"
# 紀錄的事件名稱
LOG_EVENT = "job_service_call"
# 組 botocore 例外時帶入的端點網址；只用來組例外訊息，測試不會真的連線
ENDPOINT_URL = "https://lambda.example.invalid"
# 測試用的 AWS 錯誤說明，含帳號 ID 與角色 ARN：確認它不會被放進紀錄
AWS_ERROR_MESSAGE = "User: arn:aws:sts::123456789012:assumed-role/test-role is not authorized"
# 任務服務規則失敗時回的固定訊息：確認它不會被放進紀錄
RULE_MESSAGE = "任務已被其他 worker 認領"
# 非同步請求大小的上限（位元組）：直接寫數字，不匯入客戶端的常數，常數被改掉時測試才會發現
REQUEST_LIMIT_BYTES = 262144
# 紀錄裡的欄位只會是這幾個
ALLOWED_LOG_FIELDS = {"event", "op", "job_id", "outcome", "duration_ms", "error_code", "error_http_status"}

# 認領之後任務服務保存的任務文件：含 blog_url 與認領代號，這些都不能出現在紀錄裡
CLAIMED_JOB = {
    "job_id": JOB_ID,
    "status": "processing",
    "blog_url": BLOG_URL,
    "result": None,
    "created_at": 1900000000,
    "parser": "regular",
    "expires_at": 1900000480,
    "worker_claimed_at": 1900000010,
    "worker_claim_token": CLAIM_TOKEN,
    "worker_request_id": REQUEST_ID,
}
# 擷取成功的結果：照片網址不能出現在紀錄裡
RESULT = {
    "total_images": 2,
    "successful_downloads": 2,
    "failure_downloads": 0,
    "image_urls": [
        "https://blogfiles.pstatic.net/fixture/a.jpg?type=w3840",
        "https://blogfiles.pstatic.net/fixture/b.jpg?type=w3840",
    ],
    "errors": [],
    "elapsed_time": 42.5,
}
# 擷取失敗的結果：只有一句固定的錯誤說明
FAILED_RESULT = {
    "total_images": 0,
    "successful_downloads": 0,
    "failure_downloads": 0,
    "image_urls": [],
    "errors": ["服務暫時無法解析這篇文章，請稍後再重新提交。"],
    "elapsed_time": 3.0,
}
# 擷取 log：訊息裡帶網址，都不能出現在紀錄裡
LOGS = [{"timestamp": 1900000020.5, "message": f"開始擷取 {BLOG_URL}"}]
# 不能出現在 job_service_call 紀錄裡的內容（請求與回答的內容、函式名稱與帳號、AWS 與任務服務的錯誤說明）
SECRET_TEXTS = (
    BLOG_URL,
    CLAIM_TOKEN,
    "a.jpg",
    "開始擷取",
    "服務暫時無法解析",
    FUNCTION_ARN,
    "test-photo-resources-python-jobs",
    "123456789012",
    AWS_ERROR_MESSAGE,
    RULE_MESSAGE,
)


class FakeTooManyRequestsException(botocore.exceptions.ClientError):
    """測試用的節流例外：和真正 Lambda client 的 client.exceptions.TooManyRequestsException 一樣是 ClientError 的子類別，
    帶著錯誤代碼與 HTTP 狀態碼
    """


def throttled_error() -> FakeTooManyRequestsException:
    """組出 Lambda 節流的例外：錯誤代碼是 TooManyRequestsException，HTTP 狀態碼是 429"""
    response = {
        "Error": {"Code": "TooManyRequestsException", "Message": AWS_ERROR_MESSAGE},
        "ResponseMetadata": {"HTTPStatusCode": 429},
    }
    return FakeTooManyRequestsException(response, "Invoke")


def client_error(code: str, status: int) -> botocore.exceptions.ClientError:
    """組出 botocore 的 ClientError，錯誤回應的形狀與真正的 Lambda 錯誤回應相同；錯誤說明固定是 AWS_ERROR_MESSAGE"""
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


def rule_error_answer(code: str, message: str, **fields: Any) -> dict:
    """組出任務服務回報規則失敗的回答：ok 是 False，error 帶代號、訊息與 retryable，fields 是這個代號另外帶的欄位"""
    return {"ok": False, "error": {"code": code, "message": message, "retryable": False, **fields}}


@contextlib.contextmanager
def captured_stdout() -> Iterator[io.StringIO]:
    """擷取這段期間印到標準輸出的文字"""
    with contextlib.redirect_stdout(io.StringIO()) as output:
        yield output


def call_log_lines(output: io.StringIO) -> list[dict]:
    """從擷取到的標準輸出裡，挑出所有 job_service_call 紀錄，解析成 dict，依印出的順序排列"""
    return [json.loads(line) for line in event_json_lines(output.getvalue(), LOG_EVENT)]


def request_bytes(request: dict) -> int:
    """算出請求實際送出的位元組數：json.dumps 的預設值（和 workers.invoke_async_by_name 送出的相同），再以 UTF-8 計算"""
    return len(json.dumps(request).encode("utf-8"))


def padded_result(build_request: Callable[[dict], dict], target_bytes: int, filler: str = "x") -> dict:
    """組出一個擷取結果，讓 build_request 包出來的請求剛好是 target_bytes 位元組

    結果只有一個 padding 欄位：先量 padding 是空字串時的請求大小，再補上需要的字元。
    filler 是主要補的字元；它寫成 JSON 之後可能不只 1 個位元組（中文字寫成 \\uXXXX，一個字 6 位元組），
    補不滿的餘數用 ASCII 的 x 補，所以位元組數一定剛好。

    Args:
        build_request: 把結果包成完整請求的函式，結構要和客戶端送出的相同
        target_bytes: 請求要剛好有幾個位元組
        filler: 補的字元，只能是一個字元

    Returns:
        padding 欄位補到剛好大小的結果
    """
    needed = target_bytes - request_bytes(build_request({"padding": ""}))
    # json.dumps 加上前後引號，所以扣掉 2 才是這個字元寫成 JSON 之後佔的位元組數
    width = len(json.dumps(filler).encode("utf-8")) - 2
    count, rest = divmod(needed, width)
    result = {"padding": filler * count + "x" * rest}
    assert request_bytes(build_request(result)) == target_bytes
    return result


def complete_request(result: dict) -> dict:
    """組出 complete 的請求，結構和客戶端送出的相同"""
    return {"op": "complete", "job_id": JOB_ID, "claim_token": CLAIM_TOKEN, "result": result}


def fail_request(result: dict) -> dict:
    """組出帶結果的 fail 的請求，結構和客戶端送出的相同"""
    return {"op": "fail", "job_id": JOB_ID, "claim_token": CLAIM_TOKEN, "result": result}


def call_get_packageable() -> Any:
    """呼叫 get_packageable"""
    return job_client.get_packageable(JOB_ID)


def call_claim() -> Any:
    """呼叫 claim"""
    return job_client.claim(JOB_ID, CLAIM_TOKEN, REQUEST_ID)


def call_save_extraction_log() -> Any:
    """呼叫 save_extraction_log"""
    return job_client.save_extraction_log(JOB_ID, CLAIM_TOKEN, LOGS)


def call_complete() -> Any:
    """呼叫 complete"""
    return job_client.complete(JOB_ID, CLAIM_TOKEN, RESULT)


def call_fail_with_result() -> Any:
    """呼叫帶結果的 fail"""
    return job_client.fail(JOB_ID, CLAIM_TOKEN, result=FAILED_RESULT)


def call_fail_timed_out() -> Any:
    """呼叫回報解析期限已到的 fail"""
    return job_client.fail(JOB_ID, CLAIM_TOKEN, timed_out=True)


@dataclass(frozen=True)
class FunctionCase:
    """客戶端的一個呼叫方式：呼叫哪個函式、它是同步還是非同步、成功時的回答與紀錄"""

    # 子測試名稱
    name: str
    # 紀錄的 op 欄位
    operation: JobServiceOperation
    # 呼叫這個函式的方式
    call: Callable[[], Any]
    # 成功時任務服務的回答；非同步呼叫沒有回答，是 None
    success_answer: dict | None
    # 成功時紀錄的 outcome：同步是 ok，非同步是 queued
    success_outcome: str


# 客戶端的六種呼叫方式：五個函式，fail 有兩種寫法
FUNCTION_CASES = (
    FunctionCase(
        "get_packageable",
        JobServiceOperation.GET_PACKAGEABLE,
        call_get_packageable,
        {"ok": True, "job": CLAIMED_JOB},
        "ok",
    ),
    FunctionCase("claim", JobServiceOperation.CLAIM, call_claim, {"ok": True, "job": CLAIMED_JOB}, "ok"),
    FunctionCase(
        "save_extraction_log",
        JobServiceOperation.SAVE_EXTRACTION_LOG,
        call_save_extraction_log,
        {"ok": True},
        "ok",
    ),
    FunctionCase("complete", JobServiceOperation.COMPLETE, call_complete, None, "queued"),
    FunctionCase("fail_with_result", JobServiceOperation.FAIL, call_fail_with_result, None, "queued"),
    FunctionCase("fail_timed_out", JobServiceOperation.FAIL, call_fail_timed_out, None, "queued"),
)


class MockedLambdaTestCase(unittest.TestCase):
    """換上假的 Lambda client 的測試：共用的準備、安排回答的方法，以及檢查紀錄的方法"""

    def setUp(self):
        """把 boto3.client 換成回傳假 Lambda client 的替身，設好函式名稱的環境變數，擷取標準輸出並清空 log list；測試結束自動還原"""
        # 假的 Lambda client：測試用 invoke 的 side_effect 安排每次呼叫的回應
        self.client = mock.Mock(name="假的 Lambda client")
        self.client.exceptions = types.SimpleNamespace(TooManyRequestsException=FakeTooManyRequestsException)
        # 取代 boto3.client 的替身：記下建立 client 時帶的設定
        self.boto3_client = self.enterContext(mock.patch.object(workers.boto3, "client", return_value=self.client))
        self.enterContext(mock.patch.dict(os.environ, {FUNCTION_NAME_ENV: FUNCTION_ARN}))
        # 先擷取一層標準輸出，測試輸出才不會被紀錄蓋滿；要檢查紀錄的測試會在這一層之內再擷取一次，不受影響
        self.enterContext(contextlib.redirect_stdout(io.StringIO()))
        helper.clear_logs()
        self.addCleanup(helper.clear_logs)

    def answer_with(self, content: Any):
        """安排 Lambda 每次都回傳同一份 JSON 內容；每次回傳新的串流，因為串流讀過一次就空了"""
        body = json.dumps(content).encode("utf-8")
        self.client.invoke.side_effect = lambda **kwargs: lambda_response(body)

    def accept_event(self):
        """安排 Lambda 每次都接受非同步呼叫：回 HTTP 202"""
        self.client.invoke.side_effect = lambda **kwargs: {"StatusCode": 202}

    def fail_with(self, error: Exception):
        """安排 Lambda 的 invoke 拋出指定的例外"""
        self.client.invoke.side_effect = error

    def arrange_success(self, case: FunctionCase):
        """安排 Lambda 對這個呼叫方式回成功：同步呼叫回任務服務的成功回答，非同步呼叫回 202"""
        if case.success_answer is None:
            self.accept_event()
        else:
            self.answer_with(case.success_answer)

    def sent_request(self) -> dict:
        """取出最近一次 invoke 送出的請求內容，解析成 dict"""
        return json.loads(self.client.invoke.call_args.kwargs["Payload"])

    def assert_one_call_line(self, output: io.StringIO, expected: dict) -> dict:
        """檢查標準輸出剛好一行，而且是 job_service_call 紀錄：欄位等於 expected 加上整數毫秒的 duration_ms

        Args:
            output: 擷取到的標準輸出
            expected: 預期紀錄裡 event 與 duration_ms 以外的欄位；紀錄多出任何欄位、少一個欄位都會失敗

        Returns:
            解析後的紀錄（含 event 與 duration_ms）
        """
        self.assertEqual(len(output.getvalue().splitlines()), 1, f"標準輸出應該剛好一行：{output.getvalue()!r}")
        lines = call_log_lines(output)
        self.assertEqual(len(lines), 1)
        line = lines[0]
        duration = line["duration_ms"]
        self.assertIsInstance(duration, int)
        self.assertNotIsInstance(duration, bool)
        self.assertGreaterEqual(duration, 0)
        fields = {key: value for key, value in line.items() if key != "duration_ms"}
        self.assertEqual(fields, {"event": LOG_EVENT, **expected})
        self.assertLessEqual(set(line), ALLOWED_LOG_FIELDS)
        return line


@dataclass(frozen=True)
class OutcomeCase:
    """範例表「Call outcomes」的一列：怎麼安排任務服務的回答、怎麼呼叫、預期拋出什麼，以及預期的紀錄"""

    # 子測試名稱
    name: str
    # 安排 Lambda 的回答，參數是測試本身
    arrange: Callable[[MockedLambdaTestCase], None]
    # 呼叫客戶端的方式
    call: Callable[[], Any]
    # 預期拋出的例外類別（用型別完全相同的比對）
    expected_error: type[Exception]
    # 預期例外的 kind；例外沒有 kind（規則失敗、請求太大）時是 None
    expected_kind: CallFailureKind | None
    # 預期紀錄裡 event 與 duration_ms 以外的欄位
    logged: dict[str, Any]
    # 這次呼叫有沒有真的呼叫 Lambda；請求太大時沒有
    lambda_invoked: bool


def arrange_already_claimed(test: MockedLambdaTestCase):
    """任務服務回報規則失敗 already_claimed"""
    test.answer_with(rule_error_answer("already_claimed", RULE_MESSAGE))


def arrange_throttled(test: MockedLambdaTestCase):
    """Lambda 以 TooManyRequestsException 拒絕這次呼叫"""
    test.fail_with(throttled_error())


def arrange_function_error(test: MockedLambdaTestCase):
    """回應帶 FunctionError: Unhandled"""
    test.client.invoke.side_effect = lambda **kwargs: lambda_response(b'{"errorMessage": "boom"}', "Unhandled")


def arrange_json_array(test: MockedLambdaTestCase):
    """回應的內容是 JSON 文字 []"""
    test.answer_with([])


def arrange_success_without_job(test: MockedLambdaTestCase):
    """回應是 {"ok": true}，對 claim 來說缺少 job"""
    test.answer_with({"ok": True})


def arrange_claimed_job_without_expires_at(test: MockedLambdaTestCase):
    """認領成功，但回應的 job 沒有 expires_at"""
    test.answer_with({"ok": True, "job": {name: value for name, value in CLAIMED_JOB.items() if name != "expires_at"}})


def arrange_claimed_job_with_a_boolean_expires_at(test: MockedLambdaTestCase):
    """認領成功，但回應的 job.expires_at 是布林值 true"""
    test.answer_with({"ok": True, "job": {**CLAIMED_JOB, "expires_at": True}})


def arrange_event_answered_with_200(test: MockedLambdaTestCase):
    """Lambda 以狀態碼 200 回應非同步呼叫，而不是約定的 202"""
    test.client.invoke.side_effect = lambda **kwargs: {"StatusCode": 200}


def arrange_teapot(test: MockedLambdaTestCase):
    """回應帶了呼叫端不認得的錯誤代號 teapot"""
    test.answer_with(rule_error_answer("teapot", "我是茶壺"))


def arrange_accepted_event(test: MockedLambdaTestCase):
    """Lambda 接受非同步呼叫（請求太大時不會被呼叫到）"""
    test.accept_event()


def arrange_read_timeout(test: MockedLambdaTestCase):
    """讀取逾時"""
    test.fail_with(botocore.exceptions.ReadTimeoutError(endpoint_url=ENDPOINT_URL))


def arrange_access_denied(test: MockedLambdaTestCase):
    """Lambda 以 AccessDeniedException 拒絕這次呼叫"""
    test.fail_with(client_error("AccessDeniedException", 403))


def call_complete_with_a_request_one_byte_too_long() -> Any:
    """呼叫 complete，請求的 JSON 文字是 262145 位元組"""
    result = padded_result(complete_request, REQUEST_LIMIT_BYTES + 1)
    return job_client.complete(JOB_ID, CLAIM_TOKEN, result)


# 範例表「Call outcomes」除了 get_packageable 回 not_ready 以外的十二列，順序與 spec 相同；
# 用 claim 呼叫，請求太大與狀態碼 200 那兩列用 complete
OUTCOME_CASES = (
    OutcomeCase(
        "already_claimed",
        arrange_already_claimed,
        call_claim,
        JobAlreadyClaimedError,
        None,
        {"op": "claim", "job_id": JOB_ID, "outcome": "already_claimed"},
        True,
    ),
    OutcomeCase(
        "throttled",
        arrange_throttled,
        call_claim,
        workers.ServiceThrottledError,
        CallFailureKind.THROTTLED,
        {
            "op": "claim",
            "job_id": JOB_ID,
            "outcome": "throttled",
            "error_code": "TooManyRequestsException",
            "error_http_status": 429,
        },
        True,
    ),
    OutcomeCase(
        "function_error",
        arrange_function_error,
        call_claim,
        workers.ServiceInvocationError,
        CallFailureKind.FUNCTION_ERROR,
        {"op": "claim", "job_id": JOB_ID, "outcome": "function_error"},
        True,
    ),
    OutcomeCase(
        "not_json_object",
        arrange_json_array,
        call_claim,
        workers.ServiceInvocationError,
        CallFailureKind.NOT_JSON_OBJECT,
        {"op": "claim", "job_id": JOB_ID, "outcome": "not_json_object"},
        True,
    ),
    OutcomeCase(
        "claimed_without_a_job",
        arrange_success_without_job,
        call_claim,
        workers.ServiceInvocationError,
        CallFailureKind.MALFORMED_RESPONSE,
        {"op": "claim", "job_id": JOB_ID, "outcome": "malformed_response"},
        True,
    ),
    OutcomeCase(
        "claimed_without_expires_at",
        arrange_claimed_job_without_expires_at,
        call_claim,
        workers.ServiceInvocationError,
        CallFailureKind.MALFORMED_RESPONSE,
        {"op": "claim", "job_id": JOB_ID, "outcome": "malformed_response"},
        True,
    ),
    OutcomeCase(
        "claimed_with_a_boolean_expires_at",
        arrange_claimed_job_with_a_boolean_expires_at,
        call_claim,
        workers.ServiceInvocationError,
        CallFailureKind.MALFORMED_RESPONSE,
        {"op": "claim", "job_id": JOB_ID, "outcome": "malformed_response"},
        True,
    ),
    OutcomeCase(
        "unknown_error_code",
        arrange_teapot,
        call_claim,
        workers.ServiceInvocationError,
        CallFailureKind.UNKNOWN_ERROR_CODE,
        {"op": "claim", "job_id": JOB_ID, "outcome": "unknown_error_code"},
        True,
    ),
    OutcomeCase(
        "request_too_large",
        arrange_accepted_event,
        call_complete_with_a_request_one_byte_too_long,
        job_client.RequestTooLargeError,
        None,
        {"op": "complete", "job_id": JOB_ID, "outcome": "request_too_large"},
        False,
    ),
    OutcomeCase(
        "event_answered_with_200",
        arrange_event_answered_with_200,
        call_complete,
        workers.ServiceCallFailure,
        CallFailureKind.MALFORMED_RESPONSE,
        {"op": "complete", "job_id": JOB_ID, "outcome": "malformed_response"},
        True,
    ),
    OutcomeCase(
        "timeout",
        arrange_read_timeout,
        call_claim,
        workers.ServiceCallFailure,
        CallFailureKind.TIMEOUT,
        {"op": "claim", "job_id": JOB_ID, "outcome": "timeout"},
        True,
    ),
    OutcomeCase(
        "invoke_error",
        arrange_access_denied,
        call_claim,
        workers.ServiceCallFailure,
        CallFailureKind.INVOKE_ERROR,
        {
            "op": "claim",
            "job_id": JOB_ID,
            "outcome": "invoke_error",
            "error_code": "AccessDeniedException",
            "error_http_status": 403,
        },
        True,
    ),
)


class CallOutcomeLogTest(MockedLambdaTestCase):
    """每次呼叫任務服務都印剛好一行 job_service_call：outcome 與欄位、整數毫秒、不含請求與回答的內容"""

    # spectra-scenario: backend-job-service / Log the outcome of a failed call
    # spectra-scenario: backend-job-service / Log the outcome of a failed call / Call outcomes
    def test_log_the_outcome_of_each_call(self):
        """範例表的每一列（get_packageable 回 not_ready 那一列由打包服務呼叫，見 PackagingServiceCallLogTest）

        每列呼叫都拋出預期的例外（kind 也對），標準輸出剛好一行紀錄，欄位剛好是預期的（含節流與 AccessDenied 帶的
        error_code 與 error_http_status，其他列沒有這兩個欄位，包括狀態碼 200 那一列：它不是 AWS 錯誤）；
        請求太大那一列完全沒有呼叫 Lambda。
        """
        for case in OUTCOME_CASES:
            with self.subTest(case_name=case.name):
                self.client.invoke.reset_mock()
                self.boto3_client.reset_mock()
                case.arrange(self)

                with captured_stdout() as output, self.assertRaises(case.expected_error) as raised:
                    case.call()

                self.assertIs(type(raised.exception), case.expected_error)
                if case.expected_kind is not None:
                    self.assertEqual(raised.exception.kind, case.expected_kind)
                self.assert_one_call_line(output, case.logged)
                if case.lambda_invoked:
                    self.client.invoke.assert_called_once()
                else:
                    self.client.invoke.assert_not_called()
                    self.boto3_client.assert_not_called()

    def test_log_a_successful_call_of_each_function(self):
        """五個函式（fail 兩種寫法）成功時各印剛好一行：同步呼叫 outcome 是 ok，非同步呼叫是 queued，沒有 error 欄位"""
        for case in FUNCTION_CASES:
            with self.subTest(case_name=case.name):
                self.arrange_success(case)

                with captured_stdout() as output:
                    case.call()

                self.assert_one_call_line(
                    output,
                    {"op": case.operation.value, "job_id": JOB_ID, "outcome": case.success_outcome},
                )

    def test_log_a_failed_call_of_each_function(self):
        """五個函式（fail 兩種寫法）被節流時各印剛好一行：outcome 取失敗的 kind，帶 AWS 錯誤代碼與狀態碼"""
        for case in FUNCTION_CASES:
            with self.subTest(case_name=case.name):
                self.fail_with(throttled_error())

                with captured_stdout() as output, self.assertRaises(workers.ServiceThrottledError):
                    case.call()

                self.assert_one_call_line(
                    output,
                    {
                        "op": case.operation.value,
                        "job_id": JOB_ID,
                        "outcome": "throttled",
                        "error_code": "TooManyRequestsException",
                        "error_http_status": 429,
                    },
                )

    def test_print_the_line_whatever_the_debug_mode(self):
        """DEBUG_MODE 開或關，紀錄都照印，而且是沒有 [DEBUG] 前綴的純 JSON"""
        for debug_mode in ("true", "false"):
            with self.subTest(debug_mode=debug_mode), mock.patch.dict(os.environ, {"DEBUG_MODE": debug_mode}):
                self.arrange_success(FUNCTION_CASES[1])

                with captured_stdout() as output:
                    call_claim()

                self.assert_one_call_line(output, {"op": "claim", "job_id": JOB_ID, "outcome": "ok"})

    def test_measure_the_duration_in_whole_milliseconds(self):
        """duration_ms 是呼叫前後相差的整數毫秒，捨去小數：同步成功、非同步成功與請求太大都一樣

        假的時鐘第一次讀到 5000000000 奈秒、第二次讀到 5250999999 奈秒，相差 250.999999 毫秒，紀錄是 250。
        """
        cases = (
            ("sync", call_claim, {"ok": True, "job": CLAIMED_JOB}, "ok", None),
            ("async", call_complete, None, "queued", None),
            (
                "too_large",
                call_complete_with_a_request_one_byte_too_long,
                None,
                "request_too_large",
                job_client.RequestTooLargeError,
            ),
        )
        for case_name, call, answer, outcome, expected_error in cases:
            with self.subTest(case_name=case_name):
                fake_time = mock.Mock(name="假的 time 模組")
                fake_time.monotonic_ns.side_effect = [5_000_000_000, 5_250_999_999]
                if answer is None:
                    self.accept_event()
                else:
                    self.answer_with(answer)

                with mock.patch.object(job_client, "time", fake_time), captured_stdout() as output:
                    if expected_error is None:
                        call()
                    else:
                        with self.assertRaises(expected_error):
                            call()

                line = call_log_lines(output)[0]
                self.assertEqual(line["outcome"], outcome)
                self.assertEqual(line["duration_ms"], 250)
                self.assertIs(type(line["duration_ms"]), int)

    def test_leave_out_the_job_id_when_it_is_not_a_string(self):
        """請求的 job_id 不是字串時，紀錄沒有 job_id 欄位，也不把它轉成字串放進去"""
        self.answer_with({"ok": True, "job": CLAIMED_JOB})

        with captured_stdout() as output:
            job_client.claim(12345, CLAIM_TOKEN, REQUEST_ID)

        line = self.assert_one_call_line(output, {"op": "claim", "outcome": "ok"})
        self.assertNotIn("job_id", line)

    def test_do_not_log_the_request_or_the_answer(self):
        """紀錄不含請求的 result、logs、blog_url 與認領代號，也不含函式名稱、ARN、帳號 ID 與任何錯誤訊息的文字

        每個函式各跑一次成功（任務服務的回答帶任務文件，裡面有網址與認領代號）與一次被拒絕
        （AWS 的錯誤說明帶角色 ARN 與帳號 ID），另外跑一次任務服務的規則失敗（帶固定訊息）。
        """
        for case in FUNCTION_CASES:
            with self.subTest(case_name=case.name, scenario="success"):
                self.arrange_success(case)
                with captured_stdout() as output:
                    case.call()
                self.assert_has_no_secret(output)

            with self.subTest(case_name=case.name, scenario="access_denied"):
                self.fail_with(client_error("AccessDeniedException", 403))
                with captured_stdout() as output, self.assertRaises(workers.ServiceCallFailure):
                    case.call()
                self.assert_has_no_secret(output)

        with self.subTest(scenario="rule_error"):
            arrange_already_claimed(self)
            with captured_stdout() as output, self.assertRaises(JobAlreadyClaimedError):
                call_claim()
            self.assert_has_no_secret(output)

    def assert_has_no_secret(self, output: io.StringIO):
        """檢查標準輸出剛好有一行紀錄，而且裡面沒有任何不能出現的文字"""
        self.assertEqual(len(call_log_lines(output)), 1)
        for secret in SECRET_TEXTS:
            self.assertNotIn(secret, output.getvalue())

    def test_print_a_line_for_each_call_of_a_retried_claim(self):
        """結果不明後以同一個認領代號再認領一次：兩次呼叫各印自己的一行"""
        self.fail_with(botocore.exceptions.ReadTimeoutError(endpoint_url=ENDPOINT_URL))
        with captured_stdout() as output, self.assertRaises(workers.ServiceCallFailure):
            call_claim()
        self.answer_with({"ok": True, "job": CLAIMED_JOB})
        with captured_stdout() as retry_output:
            call_claim()

        self.assert_one_call_line(output, {"op": "claim", "job_id": JOB_ID, "outcome": "timeout"})
        self.assert_one_call_line(retry_output, {"op": "claim", "job_id": JOB_ID, "outcome": "ok"})
        self.assertEqual(self.sent_request()["claim_token"], CLAIM_TOKEN)

    def test_do_not_call_or_log_when_the_function_name_is_not_set(self):
        """JOB_SERVICE_FUNCTION_NAME 沒設定或是空字串：五個函式都拋出 RuntimeError，一次都沒有呼叫 Lambda，也不印紀錄"""
        for value in (None, ""):
            for case in FUNCTION_CASES:
                with self.subTest(value=value, case_name=case.name), mock.patch.dict(os.environ):
                    if value is None:
                        os.environ.pop(FUNCTION_NAME_ENV)
                    else:
                        os.environ[FUNCTION_NAME_ENV] = value

                    with captured_stdout() as output, self.assertRaises(RuntimeError) as raised:
                        case.call()

                    self.assertIn(FUNCTION_NAME_ENV, str(raised.exception))
                    self.assertEqual(output.getvalue(), "")
                    self.boto3_client.assert_not_called()
                    self.client.invoke.assert_not_called()


@dataclass(frozen=True)
class RuleCase:
    """一種任務服務回報的規則失敗：回答帶什麼欄位，以及客戶端該還原成什麼例外、例外帶什麼屬性"""

    # 子測試名稱
    name: str
    # 任務服務回的錯誤代號
    code: str
    # 錯誤物件除了 code、message、retryable 以外另外帶的欄位
    fields: dict[str, Any]
    # 預期還原成的例外類別（用型別完全相同的比對）
    error_type: type[Exception]
    # 預期例外上的屬性與值
    attributes: dict[str, Any]
    # 例外的訊息是不是要帶任務 ID：只有「訊息 + 任務 ID」寫法的例外會帶
    message_has_job_id: bool


# 同步操作（claim 與 save_extraction_log）認得的規則失敗，每個代號一列；not_processing 有帶字串與 null 兩種 status，conflict 有兩種 field
RULE_CASES = (
    RuleCase("not_found", "not_found", {}, JobNotFoundError, {}, True),
    RuleCase(
        "not_processing_completed",
        "not_processing",
        {"status": "completed"},
        JobNotProcessingError,
        {"status": "completed"},
        False,
    ),
    RuleCase("not_processing_null", "not_processing", {"status": None}, JobNotProcessingError, {"status": None}, False),
    RuleCase("already_claimed", "already_claimed", {}, JobAlreadyClaimedError, {}, True),
    RuleCase("expired", "expired", {}, JobExpiredError, {}, True),
    RuleCase("claim_mismatch", "claim_mismatch", {}, ClaimMismatchError, {}, True),
    RuleCase("conflict_parser", "conflict", {"field": "parser"}, JobRequestMismatchError, {"field": "parser"}, False),
    RuleCase(
        "conflict_blog_url", "conflict", {"field": "blog_url"}, JobRequestMismatchError, {"field": "blog_url"}, False
    ),
    RuleCase("malformed", "malformed", {}, MalformedJobError, {}, True),
    RuleCase("unavailable", "unavailable", {}, JobConflictError, {}, True),
    RuleCase(
        "bad_request",
        "bad_request",
        {},
        job_client.UnmappedJobServiceRuleError,
        {"code": JobServiceErrorCode.BAD_REQUEST},
        True,
    ),
)

# 回答的形狀不對（失敗的那一側，claim 與 save_extraction_log 都適用）：每一列是子測試名稱與任務服務的回答
MALFORMED_ANSWERS = (
    ("ok_is_a_string", {"ok": "true", "job": CLAIMED_JOB}),
    ("ok_is_one", {"ok": 1, "job": CLAIMED_JOB}),
    ("ok_is_zero", {"ok": 0}),
    ("ok_is_null", {"ok": None}),
    ("ok_is_missing", {"job": CLAIMED_JOB}),
    ("failure_without_error", {"ok": False}),
    ("error_is_a_string", {"ok": False, "error": "not_found"}),
    ("code_is_not_a_string", {"ok": False, "error": {"code": 7, "message": "x", "retryable": False}}),
    ("message_is_missing", {"ok": False, "error": {"code": "not_found", "retryable": False}}),
    ("not_processing_without_status", rule_error_answer("not_processing", "任務已經結束")),
    ("not_processing_with_a_number_status", rule_error_answer("not_processing", "任務已經結束", status=7)),
    ("conflict_without_field", rule_error_answer("conflict", "請求與已保存的任務不符")),
    ("conflict_with_an_unknown_field", rule_error_answer("conflict", "請求與已保存的任務不符", field="other")),
)

# 回答的形狀不對（成功的那一側，只有 claim 要有帶整數 expires_at 的 job）：每一列是子測試名稱與任務服務的回答
MALFORMED_SUCCESS_ANSWERS = (
    ("success_without_job", {"ok": True}),
    ("job_is_a_list", {"ok": True, "job": [JOB_ID]}),
    ("job_is_null", {"ok": True, "job": None}),
    ("expires_at_is_null", {"ok": True, "job": {**CLAIMED_JOB, "expires_at": None}}),
    ("expires_at_is_a_string", {"ok": True, "job": {**CLAIMED_JOB, "expires_at": "1900000480"}}),
    ("expires_at_is_a_decimal", {"ok": True, "job": {**CLAIMED_JOB, "expires_at": 1900000480.5}}),
)

# 這兩個同步操作不認得的錯誤代號：不在列舉裡的、大小寫不同的、空字串，以及只有打包才會用到的 not_ready
UNKNOWN_CODES = ("teapot", "NOT_FOUND", "", "not_ready")


class RuleErrorRestoreTest(MockedLambdaTestCase):
    """任務服務回報的失敗還原成例外：規則錯誤是具名例外，不認得與形狀不對是 ServiceInvocationError"""

    def assert_malformed_response(self, call: Callable[[], Any]):
        """呼叫 call，檢查拋出的是 kind 為 malformed_response 的 ServiceInvocationError，而且紀錄的 outcome 也是它"""
        with captured_stdout() as output, self.assertRaises(workers.ServiceInvocationError) as raised:
            call()

        self.assertEqual(raised.exception.kind, CallFailureKind.MALFORMED_RESPONSE)
        self.assertEqual(call_log_lines(output)[0]["outcome"], "malformed_response")

    def test_restore_each_rule_error_as_a_named_exception(self):
        """claim 與 save_extraction_log：每個認得的代號都還原成 jobs.errors 的具名例外，欄位照任務服務回報的內容

        紀錄的 outcome 是任務服務回報的代號；例外不是呼叫失敗（不是 ServiceCallFailure），訊息帶任務 ID。
        """
        for call in (call_claim, call_save_extraction_log):
            for case in RULE_CASES:
                with self.subTest(function=call.__name__, case_name=case.name):
                    self.answer_with(rule_error_answer(case.code, RULE_MESSAGE, **case.fields))

                    with captured_stdout() as output, self.assertRaises(case.error_type) as raised:
                        call()

                    error = raised.exception
                    self.assertIs(type(error), case.error_type)
                    self.assertNotIsInstance(error, workers.ServiceCallFailure)
                    for name, value in case.attributes.items():
                        self.assertEqual(getattr(error, name), value)
                    if case.message_has_job_id:
                        self.assertIn(JOB_ID, str(error))
                    self.assertEqual(call_log_lines(output)[0]["outcome"], case.code)

    def test_raise_a_rule_error_for_bad_request(self):
        """bad_request 是認得、但沒有具名例外的代號：拋出 UnmappedJobServiceRuleError，帶 code，不是 ServiceInvocationError"""
        for call in (call_claim, call_save_extraction_log):
            with self.subTest(function=call.__name__):
                self.answer_with(rule_error_answer("bad_request", "無法辨識的任務服務請求"))

                with self.assertRaises(job_client.UnmappedJobServiceRuleError) as raised:
                    call()

                self.assertEqual(raised.exception.code, "bad_request")
                self.assertIs(raised.exception.code, JobServiceErrorCode.BAD_REQUEST)
                self.assertNotIsInstance(raised.exception, workers.ServiceCallFailure)

    def test_raise_an_invocation_error_for_an_unknown_code(self):
        """不認得的代號（teapot、大小寫不同、空字串，還有 not_ready）：ServiceInvocationError，kind 是 unknown_error_code

        not_ready 只有 get_packageable 會回，claim 與 save_extraction_log 收到它一律當成不認得，比照 Go。
        紀錄的 outcome 是 unknown_error_code，不放任務服務回的代號文字。
        """
        for call in (call_claim, call_save_extraction_log):
            for code in UNKNOWN_CODES:
                with self.subTest(function=call.__name__, code=code):
                    self.answer_with(rule_error_answer(code, "我是茶壺"))

                    with captured_stdout() as output, self.assertRaises(workers.ServiceInvocationError) as raised:
                        call()

                    self.assertEqual(raised.exception.kind, CallFailureKind.UNKNOWN_ERROR_CODE)
                    self.assertNotIsInstance(raised.exception, job_client.UnmappedJobServiceRuleError)
                    line = call_log_lines(output)[0]
                    self.assertEqual(line["outcome"], "unknown_error_code")
                    # 任務服務回的代號文字不放進紀錄：紀錄的每個欄位值都不是它
                    self.assertNotIn(code, line.values())

    def test_raise_an_invocation_error_for_an_answer_with_the_wrong_shape(self):
        """回答的形狀不對：ServiceInvocationError，kind 是 malformed_response，紀錄的 outcome 也是；不猜測欄位、不當成成功

        失敗的那一側的各種寫法，claim 與 save_extraction_log 都一樣；成功卻沒有 job、job 不是物件或 expires_at 不是整數，
        只有 claim 會失敗。
        """
        for call in (call_claim, call_save_extraction_log):
            for case_name, answer in MALFORMED_ANSWERS:
                with self.subTest(function=call.__name__, case_name=case_name):
                    self.answer_with(answer)
                    self.assert_malformed_response(call)
        for case_name, answer in MALFORMED_SUCCESS_ANSWERS:
            with self.subTest(function="call_claim", case_name=case_name):
                self.answer_with(answer)
                self.assert_malformed_response(call_claim)

    def test_leave_the_received_expires_at_out_of_the_error(self):
        """認領回來的 expires_at 不是整數：例外的說明只說缺什麼，不寫出收到的值"""
        self.answer_with({"ok": True, "job": {**CLAIMED_JOB, "expires_at": "unexpected-text"}})

        with captured_stdout() as output, self.assertRaises(workers.ServiceInvocationError) as raised:
            call_claim()

        self.assertIn("expires_at", str(raised.exception))
        self.assertNotIn("unexpected-text", str(raised.exception))
        self.assertNotIn("unexpected-text", output.getvalue())

    def test_do_not_require_expires_at_from_get_packageable(self):
        """get_packageable 不檢查 expires_at：已完成的任務沒有它，或它不是整數，照樣能打包"""
        completed_job = {**CLAIMED_JOB, "status": "completed", "result": RESULT}
        without_expires_at = {name: value for name, value in completed_job.items() if name != "expires_at"}
        for case_name, job in (("missing", without_expires_at), ("text", {**completed_job, "expires_at": "soon"})):
            with self.subTest(case_name=case_name):
                self.answer_with({"ok": True, "job": job})

                with captured_stdout() as output:
                    self.assertEqual(call_get_packageable(), job)

                self.assert_one_call_line(output, {"op": "get_packageable", "job_id": JOB_ID, "outcome": "ok"})

    def test_return_the_stored_job_of_a_claim(self):
        """claim 成功：回傳任務服務保存的任務文件，原樣，剛好呼叫一次"""
        self.answer_with({"ok": True, "job": CLAIMED_JOB})

        job = call_claim()

        self.assertEqual(job, CLAIMED_JOB)
        self.client.invoke.assert_called_once()

    def test_return_nothing_for_a_saved_extraction_log(self):
        """save_extraction_log 成功只有 {"ok": true}，沒有 job：回傳 None；回答多帶 job 也一樣沒有回傳值"""
        for answer in ({"ok": True}, {"ok": True, "job": CLAIMED_JOB}):
            with self.subTest(answer=answer):
                self.answer_with(answer)

                self.assertIsNone(call_save_extraction_log())

    def test_keep_the_behavior_of_get_packageable(self):
        """既有的 get_packageable 不變：not_found、malformed、not_ready 還原成具名例外；其他代號拋 ServiceInvocationError

        bad_request 與 unavailable 在這裡不是規則失敗，拋的不是 UnmappedJobServiceRuleError，也不是 JobConflictError；
        紀錄的 outcome 是任務服務回報的代號，不認得的代號是 unknown_error_code。
        """
        with self.subTest(case_name="not_ready"):
            self.answer_with(rule_error_answer("not_ready", "任務尚未完成", status="processing", is_ai=True))
            with captured_stdout() as output, self.assertRaises(JobNotReadyError) as raised:
                call_get_packageable()
            self.assertEqual(raised.exception.status, "processing")
            self.assertIs(raised.exception.is_ai, True)
            self.assertEqual(call_log_lines(output)[0]["outcome"], "not_ready")

        for code, error_type in (("not_found", JobNotFoundError), ("malformed", MalformedJobError)):
            with self.subTest(case_name=code):
                self.answer_with(rule_error_answer(code, RULE_MESSAGE))
                with captured_stdout() as output, self.assertRaises(error_type):
                    call_get_packageable()
                self.assertEqual(call_log_lines(output)[0]["outcome"], code)

        for code in ("bad_request", "unavailable", "conflict", "not_processing"):
            with self.subTest(case_name=code):
                self.answer_with(rule_error_answer(code, RULE_MESSAGE))
                with captured_stdout() as output, self.assertRaises(workers.ServiceInvocationError) as raised:
                    call_get_packageable()
                self.assertNotIsInstance(raised.exception, job_client.UnmappedJobServiceRuleError)
                self.assertNotIsInstance(raised.exception, JobConflictError)
                self.assertEqual(call_log_lines(output)[0]["outcome"], code)

        with self.subTest(case_name="teapot"):
            self.answer_with(rule_error_answer("teapot", RULE_MESSAGE))
            with captured_stdout() as output, self.assertRaises(workers.ServiceInvocationError) as raised:
                call_get_packageable()
            self.assertEqual(raised.exception.kind, CallFailureKind.UNKNOWN_ERROR_CODE)
            self.assertEqual(call_log_lines(output)[0]["outcome"], "unknown_error_code")

        for case_name, answer in (
            ("success_without_job", {"ok": True}),
            ("ok_is_a_string", {"ok": "true", "job": CLAIMED_JOB}),
            ("not_ready_without_status", rule_error_answer("not_ready", "x", is_ai=True)),
            ("not_ready_with_a_number_is_ai", rule_error_answer("not_ready", "x", status="failed", is_ai=1)),
        ):
            with self.subTest(case_name=case_name):
                self.answer_with(answer)
                self.assert_malformed_response(call_get_packageable)

    def test_read_the_answers_of_the_shared_examples(self):
        """共用範例裡 claim 與 save_extraction_log 的回答：成功回傳 job（或 None），失敗還原成預期的例外

        不論範例的請求是哪一種 parser，回答的解讀都一樣，所以 parser 是 ai 的 claim 範例也一起用。
        """
        error_types = {case.code: case.error_type for case in RULE_CASES}
        read_examples = 0
        for example in load_examples():
            if example["op"] not in ("claim", "save_extraction_log"):
                continue
            read_examples += 1
            call = call_claim if example["op"] == "claim" else call_save_extraction_log
            with self.subTest(example=example["name"]):
                response = example["response"]
                self.answer_with(response)

                if response["ok"]:
                    result = call()
                    self.assertEqual(result, response.get("job") if example["op"] == "claim" else None)
                else:
                    code = response["error"]["code"]
                    with captured_stdout() as output, self.assertRaises(error_types[code]):
                        call()
                    self.assertEqual(call_log_lines(output)[0]["outcome"], code)
        self.assertGreaterEqual(read_examples, 6)


def load_examples() -> list[dict]:
    """讀出共用的任務服務操作範例（contracts/job/operations.json 的 examples）"""
    document = json.loads(SHARED_JOB_OPERATIONS_PATH.read_text(encoding="utf-8"))
    return document["examples"]


class RequestShapeTest(MockedLambdaTestCase):
    """客戶端組出的請求：和共用範例的 request 完全相同，送給環境變數指定的函式"""

    def call_with_the_request_of(self, request: dict):
        """依範例的請求，用客戶端的函式送出同樣內容的呼叫：安排好成功的回答，再把請求裡的值當成參數傳進去

        Args:
            request: 範例的請求；claim 的 parser 必須是 regular（客戶端的 claim 只會送 regular）
        """
        operation = request["op"]
        if operation == "claim":
            self.assertEqual(request["parser"], "regular")
            self.answer_with({"ok": True, "job": CLAIMED_JOB})
            job_client.claim(request["job_id"], request["claim_token"], request["request_id"])
        elif operation == "save_extraction_log":
            self.answer_with({"ok": True})
            job_client.save_extraction_log(request["job_id"], request["claim_token"], request["logs"])
        elif operation == "complete":
            self.accept_event()
            job_client.complete(request["job_id"], request["claim_token"], request["result"])
        else:
            self.accept_event()
            job_client.fail(
                request["job_id"],
                request["claim_token"],
                result=request.get("result"),
                timed_out=request.get("timed_out", False),
            )

    def test_build_the_requests_of_the_shared_examples(self):
        """claim（parser 是 regular 的範例）、complete、fail、save_extraction_log：組出的請求等於同操作每個範例的 request

        鍵與值都相同；claim 的 ai 範例客戶端不會送（它只送 regular），所以不比對。
        """
        compared_operations = set()
        compared_fail_forms = set()
        for example in load_examples():
            request = example["request"]
            if request["op"] not in ("claim", "complete", "fail", "save_extraction_log"):
                continue
            if request["op"] == "claim" and request["parser"] != "regular":
                continue
            with self.subTest(example=example["name"]):
                self.client.invoke.reset_mock()

                with captured_stdout():
                    self.call_with_the_request_of(request)

                self.assertEqual(self.sent_request(), request)
                self.client.invoke.assert_called_once()
            compared_operations.add(request["op"])
            if request["op"] == "fail":
                compared_fail_forms.add("timed_out" if "timed_out" in request else "result")
        self.assertEqual(compared_operations, {"claim", "complete", "fail", "save_extraction_log"})
        self.assertEqual(compared_fail_forms, {"timed_out", "result"})

    def test_send_the_request_as_json_text_to_the_configured_function(self):
        """請求以 JSON 文字交給 Lambda，目標是環境變數指定的函式；同步呼叫是 RequestResponse，非同步呼叫是 Event"""
        for case in FUNCTION_CASES:
            with self.subTest(case_name=case.name):
                self.client.invoke.reset_mock()
                self.arrange_success(case)

                with captured_stdout():
                    case.call()

                kwargs = self.client.invoke.call_args.kwargs
                self.assertEqual(set(kwargs), {"FunctionName", "InvocationType", "Payload"})
                self.assertEqual(kwargs["FunctionName"], FUNCTION_ARN)
                expected_type = "Event" if case.success_answer is None else "RequestResponse"
                self.assertEqual(kwargs["InvocationType"], expected_type)
                self.assertIsInstance(kwargs["Payload"], str)
                self.assertEqual(self.sent_request()["op"], case.operation.value)
                self.assertEqual(self.sent_request()["job_id"], JOB_ID)

    def test_send_exactly_one_of_result_and_timed_out_in_a_fail(self):
        """fail 帶結果時有 result、沒有 timed_out；timed_out 為真時有 "timed_out": true、沒有 result"""
        self.accept_event()

        with captured_stdout():
            call_fail_with_result()
        with_result = self.sent_request()
        with captured_stdout():
            call_fail_timed_out()
        timed_out = self.sent_request()

        self.assertEqual(with_result, fail_request(FAILED_RESULT))
        self.assertNotIn("timed_out", with_result)
        self.assertEqual(timed_out, {"op": "fail", "job_id": JOB_ID, "claim_token": CLAIM_TOKEN, "timed_out": True})
        self.assertIs(timed_out["timed_out"], True)
        self.assertNotIn("result", timed_out)

    def test_send_a_fail_with_a_result_when_timed_out_is_false(self):
        """明確傳 timed_out=False 並帶結果，和不傳 timed_out 一樣：請求帶 result、沒有 timed_out"""
        self.accept_event()

        with captured_stdout():
            job_client.fail(JOB_ID, CLAIM_TOKEN, result=FAILED_RESULT, timed_out=False)

        self.assertEqual(self.sent_request(), fail_request(FAILED_RESULT))


@dataclass(frozen=True)
class LimitCase:
    """範例表「Call limits」的一列（或 claim 的補充列）：呼叫哪個函式，以及預期的 Lambda client 設定"""

    # 子測試名稱
    name: str
    # 呼叫客戶端的方式
    call: Callable[[], Any]
    # 預期 client 的重試設定（botocore 的 retries）
    retries: dict[str, Any]
    # 預期的連線逾時秒數
    connect_timeout: int
    # 預期的回應逾時秒數
    read_timeout: int
    # 預期的呼叫方式：RequestResponse 或 Event
    invocation_type: str


# 範例表「Call limits」：complete 與 fail 最多試 2 次、連線與回應各 1 秒；save_extraction_log 只試 1 次、連線 1 秒、回應 3 秒。
# 另外列出 fail 的兩種寫法，以及沿用既有讀取逾時（15 秒）的 claim 與 get_packageable（連線逾時是 invoke_sync 的預設 5 秒）
LIMIT_CASES = (
    LimitCase("complete", call_complete, {"total_max_attempts": 2, "mode": "standard"}, 1, 1, "Event"),
    LimitCase("fail", call_fail_with_result, {"total_max_attempts": 2, "mode": "standard"}, 1, 1, "Event"),
    LimitCase("fail_timed_out", call_fail_timed_out, {"total_max_attempts": 2, "mode": "standard"}, 1, 1, "Event"),
    LimitCase("save_extraction_log", call_save_extraction_log, {"total_max_attempts": 1}, 1, 3, "RequestResponse"),
    LimitCase("claim", call_claim, {"total_max_attempts": 1}, 5, 15, "RequestResponse"),
    LimitCase("get_packageable", call_get_packageable, {"total_max_attempts": 1}, 5, 15, "RequestResponse"),
)


class CallLimitTest(MockedLambdaTestCase):
    """每次呼叫任務服務最多試幾次、最多等多久，以及 invoke_sync 新增的連線逾時參數"""

    # spectra-scenario: backend-photo-extraction / Bound the time of each job service call
    # spectra-scenario: backend-photo-extraction / Bound the time of each job service call / Call limits
    def test_bound_the_attempts_and_the_waits_of_each_operation(self):
        """每個操作的 Lambda client 設定：總嘗試次數、連線逾時與回應逾時都照範例表；每次呼叫只建立一個 client、只 invoke 一次

        boto3 的重試在 client 裡面做（總嘗試次數 2 代表第一次加上最多一次重試），所以客戶端自己只 invoke 一次。
        """
        for case in LIMIT_CASES:
            with self.subTest(case_name=case.name):
                self.client.invoke.reset_mock()
                self.boto3_client.reset_mock()
                if case.invocation_type == "Event":
                    self.accept_event()
                else:
                    self.answer_with({"ok": True, "job": CLAIMED_JOB})

                with captured_stdout():
                    case.call()

                self.boto3_client.assert_called_once()
                args, kwargs = self.boto3_client.call_args
                self.assertEqual(args, ("lambda",))
                self.assertEqual(set(kwargs), {"config"})
                config = kwargs["config"]
                self.assertIsInstance(config, Config)
                self.assertEqual(config.retries, case.retries)
                self.assertEqual(config.connect_timeout, case.connect_timeout)
                self.assertEqual(config.read_timeout, case.read_timeout)
                self.client.invoke.assert_called_once()
                self.assertEqual(self.client.invoke.call_args.kwargs["InvocationType"], case.invocation_type)

    def test_invoke_sync_uses_the_given_connect_timeout(self):
        """invoke_sync 可以指定連線逾時；讀取逾時照指定，總嘗試次數仍是 1"""
        self.answer_with({})

        workers.invoke_sync(
            "test-function",
            {"op": "get_packageable", "job_id": "j1"},
            read_timeout_seconds=3,
            connect_timeout_seconds=1,
        )

        config = self.boto3_client.call_args.kwargs["config"]
        self.assertEqual(config.connect_timeout, 1)
        self.assertEqual(config.read_timeout, 3)
        self.assertEqual(config.retries, {"total_max_attempts": 1})

    def test_invoke_sync_keeps_the_default_connect_timeout(self):
        """沒指定連線逾時時，既有的呼叫端不受影響：連線逾時 5 秒、讀取逾時 25 秒、總嘗試次數 1"""
        self.answer_with({})

        workers.invoke_sync("test-function", {"op": "get_packageable", "job_id": "j1"})

        config = self.boto3_client.call_args.kwargs["config"]
        self.assertEqual(config.connect_timeout, 5)
        self.assertEqual(config.read_timeout, 25)
        self.assertEqual(config.retries, {"total_max_attempts": 1})

    def test_invoke_sync_rejects_an_invalid_connect_timeout(self):
        """連線逾時不是不小於 1 的整數（0、負數、布林、字串、小數、None）是呼叫端寫錯：ValueError，不建立 client、不呼叫"""
        for connect_timeout in (0, -1, True, False, "1", 1.5, None):
            with self.subTest(connect_timeout=connect_timeout):
                with self.assertRaises(ValueError):
                    workers.invoke_sync(
                        "test-function",
                        {"op": "get_packageable", "job_id": "j1"},
                        connect_timeout_seconds=connect_timeout,
                    )

                self.boto3_client.assert_not_called()
                self.client.invoke.assert_not_called()

    def test_invoke_sync_rejects_an_invalid_read_timeout(self):
        """讀取逾時不是不小於 1 的整數，和連線逾時一樣是呼叫端寫錯：ValueError，不建立 client、不呼叫"""
        for read_timeout in (0, -1, True, False, "1", 1.5, None):
            with self.subTest(read_timeout=read_timeout):
                with self.assertRaisesRegex(ValueError, "read_timeout_seconds"):
                    workers.invoke_sync(
                        "test-function",
                        {"op": "get_packageable", "job_id": "j1"},
                        read_timeout_seconds=read_timeout,
                    )

                self.boto3_client.assert_not_called()
                self.client.invoke.assert_not_called()

    def test_invoke_sync_takes_the_connect_timeout_only_as_a_keyword(self):
        """連線逾時只能用關鍵字傳入，不會因為位置排錯悄悄變成別的設定"""
        with self.assertRaises(TypeError):
            workers.invoke_sync("test-function", {"op": "get_packageable", "job_id": "j1"}, 3, 1)

        self.boto3_client.assert_not_called()


# 有大小限制的兩個非同步操作：每一列是操作名稱、以結果呼叫客戶端函式的方式，以及把結果包成完整請求的函式
SIZE_CASES = (
    ("complete", lambda result: job_client.complete(JOB_ID, CLAIM_TOKEN, result), complete_request),
    ("fail", lambda result: job_client.fail(JOB_ID, CLAIM_TOKEN, result=result), fail_request),
)


class RequestSizeTest(MockedLambdaTestCase):
    """complete 與 fail 的請求大小：以實際送出的 JSON 文字（UTF-8 位元組）判斷，剛好 262144 位元組仍送，多一個就不送"""

    def send_and_get_the_sent_bytes(self, send: Callable[[dict], None], build_request: Callable[[dict], dict]) -> int:
        """送出剛好 262144 位元組的請求，回傳 Lambda 實際收到的 Payload 有幾個位元組

        Args:
            send: 以結果呼叫客戶端函式的方式
            build_request: 把結果包成完整請求，用來補到剛好 262144 位元組
        """
        send(padded_result(build_request, REQUEST_LIMIT_BYTES))
        return len(self.client.invoke.call_args.kwargs["Payload"].encode("utf-8"))

    def test_the_limit_is_262144_bytes(self):
        """客戶端的上限常數是 262144 位元組（256 KiB），比照 Go 的 maxAsyncRequestBytes"""
        self.assertEqual(job_client.MAX_ASYNC_REQUEST_BYTES, REQUEST_LIMIT_BYTES)

    def test_send_a_request_of_exactly_the_limit(self):
        """complete 與 fail 剛好 262144 位元組：照常送出，Lambda 收到的 Payload 就是 262144 位元組，紀錄是 queued"""
        for case_name, send, build_request in SIZE_CASES:
            with self.subTest(case_name=case_name):
                self.client.invoke.reset_mock()
                self.accept_event()

                with captured_stdout() as output:
                    sent_bytes = self.send_and_get_the_sent_bytes(send, build_request)

                self.assertEqual(sent_bytes, REQUEST_LIMIT_BYTES)
                self.client.invoke.assert_called_once()
                self.assert_one_call_line(output, {"op": case_name, "job_id": JOB_ID, "outcome": "queued"})

    # spectra-scenario: backend-job-service / Log the outcome of a failed call
    # spectra-scenario: backend-job-service / Log the outcome of a failed call / Call outcomes
    def test_do_not_send_a_request_one_byte_over_the_limit(self):
        """complete 與 fail 多一個位元組（262145）：拋出 RequestTooLargeError，沒有呼叫 Lambda，紀錄是 request_too_large"""
        for case_name, send, build_request in SIZE_CASES:
            with self.subTest(case_name=case_name):
                self.client.invoke.reset_mock()
                self.boto3_client.reset_mock()
                self.accept_event()
                result = padded_result(build_request, REQUEST_LIMIT_BYTES + 1)

                with captured_stdout() as output, self.assertRaises(job_client.RequestTooLargeError) as raised:
                    send(result)

                self.assertEqual(raised.exception.operation, JobServiceOperation(case_name))
                self.assertEqual(raised.exception.request_bytes, REQUEST_LIMIT_BYTES + 1)
                self.assertNotIsInstance(raised.exception, workers.ServiceCallFailure)
                self.client.invoke.assert_not_called()
                self.boto3_client.assert_not_called()
                self.assert_one_call_line(output, {"op": case_name, "job_id": JOB_ID, "outcome": "request_too_large"})

    def test_measure_the_text_that_is_actually_sent(self):
        """大小是實際送出的 JSON 文字：中文字寫成 \\uXXXX（一個字 6 位元組），不是 UTF-8 的 3 位元組

        補中文字到剛好 262144 位元組仍送出，多一個位元組就不送；同樣的內容若以不跳脫的 UTF-8 計算只有一半大，
        量錯方式的話兩個斷言都會失敗。
        """
        self.accept_event()
        fits = padded_result(complete_request, REQUEST_LIMIT_BYTES, filler="中")
        too_large = padded_result(complete_request, REQUEST_LIMIT_BYTES + 1, filler="中")
        unescaped_bytes = len(json.dumps(complete_request(too_large), ensure_ascii=False).encode("utf-8"))
        self.assertLess(unescaped_bytes, REQUEST_LIMIT_BYTES)

        with captured_stdout():
            job_client.complete(JOB_ID, CLAIM_TOKEN, fits)
            self.assertEqual(len(self.client.invoke.call_args.kwargs["Payload"].encode("utf-8")), REQUEST_LIMIT_BYTES)
            with self.assertRaises(job_client.RequestTooLargeError):
                job_client.complete(JOB_ID, CLAIM_TOKEN, too_large)

        self.client.invoke.assert_called_once()

    def test_send_a_timed_out_fail_because_it_is_small(self):
        """帶 timed_out 的 fail 沒有結果，請求很小：照常送出"""
        self.accept_event()

        with captured_stdout() as output:
            call_fail_timed_out()

        self.client.invoke.assert_called_once()
        self.assert_one_call_line(output, {"op": "fail", "job_id": JOB_ID, "outcome": "queued"})

    def test_do_not_check_the_size_of_a_synchronous_request(self):
        """save_extraction_log 是同步呼叫，不套用非同步的 256 KiB 上限：超過的 log 仍照常送出"""
        self.answer_with({"ok": True})
        logs = [{"message": "x" * (REQUEST_LIMIT_BYTES + 1)}]

        with captured_stdout() as output:
            job_client.save_extraction_log(JOB_ID, CLAIM_TOKEN, logs)

        self.client.invoke.assert_called_once()
        self.assert_one_call_line(output, {"op": "save_extraction_log", "job_id": JOB_ID, "outcome": "ok"})


class FailArgumentTest(MockedLambdaTestCase):
    """fail 的 result 與 timed_out 必須剛好給一個：誤用是程式寫錯，拋 ValueError，不送出，也不印紀錄"""

    def test_reject_a_misused_fail(self):
        """兩個都給、兩個都沒給、timed_out 不是布林：ValueError，沒有建立 client、沒有呼叫 Lambda、沒有印任何東西"""
        misuses = (
            ("both", {"result": FAILED_RESULT, "timed_out": True}),
            ("neither", {}),
            ("none_and_false", {"result": None, "timed_out": False}),
            ("timed_out_is_one", {"result": FAILED_RESULT, "timed_out": 1}),
            ("timed_out_is_a_string", {"timed_out": "yes"}),
            ("timed_out_is_none", {"result": FAILED_RESULT, "timed_out": None}),
        )
        for case_name, arguments in misuses:
            with self.subTest(case_name=case_name):
                with captured_stdout() as output, self.assertRaises(ValueError):
                    job_client.fail(JOB_ID, CLAIM_TOKEN, **arguments)

                self.assertEqual(output.getvalue(), "")
                self.boto3_client.assert_not_called()
                self.client.invoke.assert_not_called()

    def test_take_result_and_timed_out_only_as_keywords(self):
        """result 與 timed_out 只能用關鍵字傳入，不會因為位置排錯悄悄變成別的意思"""
        with self.assertRaises(TypeError):
            job_client.fail(JOB_ID, CLAIM_TOKEN, FAILED_RESULT)

        self.boto3_client.assert_not_called()


# 打包服務測試用的任務建立時間（UTC 秒），也是固定時鐘的時間
PROCESSING_CREATED_AT = 1_000
# 打包服務測試用的任務期限（UTC 秒）：建立時間加 300 秒，固定時鐘還在期限之前
PROCESSING_EXPIRES_AT = 1_300


def job_key(job_id: str) -> str:
    """回傳任務文件在 S3 的位置"""
    return f"jobs/{job_id}/{job_id}_results.json"


class PackagingServiceCallLogTest(unittest.TestCase):
    """打包服務經客戶端向任務服務問 get_packageable 時印出的 job_service_call 紀錄"""

    # spectra-scenario: backend-job-service / Log the outcome of a failed call
    # spectra-scenario: backend-job-service / Log the outcome of a failed call / Call outcomes
    def test_log_not_ready_when_the_job_cannot_be_packaged_yet(self):
        """POST /api/packages 為還在處理中的一般任務呼叫 get_packageable：任務服務回 not_ready，紀錄的 outcome 是 not_ready

        打包服務回 HTTP 409 與任務還在處理中的訊息；標準輸出只有一行 job_service_call，op 是 get_packageable，
        帶任務 ID，沒有 error_code 與 error_http_status。任務服務的入口真的執行了（Lambda 替身串起三支函式）。
        """
        freeze_time(self, PROCESSING_CREATED_AT)
        backend = install_backend_fakes(self)
        backend.s3.seed_json(
            job_key(JOB_ID),
            {
                "job_id": JOB_ID,
                "status": "processing",
                "blog_url": BLOG_URL,
                "result": None,
                "created_at": PROCESSING_CREATED_AT,
                "expires_at": PROCESSING_EXPIRES_AT,
            },
        )

        event = api_request({"job_id": JOB_ID}, path="/api/packages", method="POST")

        with captured_stdout() as output:
            response = backend.handle_event_at(Entry.PACKAGER, event)

        self.assertEqual(response["statusCode"], 409)
        self.assertEqual(response_body(response), {"error": "照片擷取尚未完成，請稍後再試。"})
        lines = call_log_lines(output)
        self.assertEqual(len(lines), 1)
        line = lines[0]
        self.assertIsInstance(line["duration_ms"], int)
        del line["duration_ms"]
        self.assertEqual(
            line,
            {"event": LOG_EVENT, "op": "get_packageable", "job_id": JOB_ID, "outcome": "not_ready"},
        )
        self.assertNotIn(BLOG_URL, output.getvalue())


if __name__ == "__main__":
    unittest.main()
