"""打包服務經任務服務讀任務的流程測試：驗證 spec backend-image-packaging 的「打包服務只經任務服務讀任務」。

涵蓋四段行為：
- 經任務服務打包：一次打包請求加上它的 worker，任務服務剛好收到兩次 get_packageable，打包照常完成
- 任務服務被節流：打包請求回 HTTP 503，沒有建立任何打包；worker 把打包標成 failed，不下載圖片，照常保存 log
- 任務服務呼叫失敗：函式錯誤、內容不是 JSON 物件、bad_request、成功卻沒有 job 物件，以及環境變數沒設定，
  打包請求都以未處理的錯誤結束，任務服務只被嘗試呼叫一次（環境變數沒設定時一次都沒有）
- worker 遇到任務服務的其他失敗：把打包標成 failed，不下載圖片，而且不會被說成是忙碌

打包請求（POST /api/packages）直接交給打包服務的入口（packager_app.lambda_handler），不經照片函式；
worker 也由打包服務的入口執行。打包服務與任務服務兩支函式都是真的入口，用 Lambda 替身串起來；
照片函式在這些流程裡不會被呼叫，每個測試都確認這一點。S3、Lambda 與圖片下載都是記憶體替身，
不會連到真正的 AWS，也不會連到 Naver。
"""

import contextlib
import io
import json
import os
import unittest
from collections.abc import Callable
from dataclasses import dataclass
from typing import Any
from unittest import mock

from flow_fakes import (
    INVOKED_FUNCTION_ARN,
    SYNC_ARRANGED_CONTENT,
    SYNC_FUNCTION_ERROR,
    SYNC_RETURNED,
    SYNC_THROTTLED,
    SyncInvocation,
    api_request,
    event_json_lines,
    response_body,
)
from flow_wiring import (
    EXTRACTION_FUNCTION_NAME,
    JOB_SERVICE_FUNCTION_NAME,
    PACKAGER_FUNCTION_NAME,
    Backend,
    Entry,
    install_backend_fakes,
)

import workers

# 事先保存的一般任務 ID（spec 範例使用 job_id 的占位符，這裡用固定值）
JOB_ID = "abc"
# 事先保存的任務所屬的部落格文章網址
BLOG_URL = "https://blog.naver.com/user/1"
# 已完成任務保存的兩個圖片網址：主機是核准的圖片主機，檔名明確
IMAGE_URLS = ["https://postfiles.pstatic.net/blog/a.jpg", "https://postfiles.pstatic.net/blog/b.jpg"]
# 上面兩個網址各自回傳的圖片內容，彼此不同
IMAGE_CONTENTS = [b"image-a", b"image-b"]
# 任務服務被節流時，打包入口與打包 worker 共用的錯誤訊息（spec 規定的文字）
BUSY_MESSAGE = "打包服務忙碌中，請稍後再試。"
# 打包 worker 向任務服務取得任務時遇到節流以外的失敗，打包文件裡的固定訊息；
# 文字直接寫在這裡、不匯入後端常數，後端改了文字時測試才會發現
JOB_UNAVAILABLE_MESSAGE = "暫時無法讀取任務資料，請稍後再試。"
# 直接送 worker 事件的測試所使用的打包 ID：事先在 S3 放好它的 processing 打包文件
WORKER_PACKAGE_ID = "worker-package"
# 事先放進 S3 的 processing 打包文件所保存的快取鍵，格式與後端產生的相同（16 個小寫十六進位字元）
STORED_CACHE_KEY = "0123456789abcdef"
# 事先放進 S3 的 processing 打包文件的建立時間（UTC 秒）；內容不重要，只要是整數
PACKAGE_CREATED_AT = 1_700_000_000
# 環境變數沒設定時拋出的 RuntimeError 訊息裡會有的環境變數名稱
FUNCTION_NAME_ENV = "JOB_SERVICE_FUNCTION_NAME"
# 客戶端每次呼叫任務服務印出的紀錄，事件名稱（spec「Python callers log every job service call」規定的名稱）
JOB_SERVICE_CALL_EVENT = "job_service_call"
# 建立打包的路由鍵：打包服務依事件的 routeKey 找到處理函式（spec「The packaging service answers the package routes」）
PACKAGE_CREATE_ROUTE_KEY = "POST /api/packages"
# 建立打包的請求路徑：放進事件的 rawPath 與 requestContext.http.path，和 API Gateway 送來的事件一致
PACKAGE_CREATE_PATH = "/api/packages"


def job_key(job_id: str) -> str:
    """回傳任務文件在 S3 的位置"""
    return f"jobs/{job_id}/{job_id}_results.json"


def package_state_key(package_id: str) -> str:
    """回傳打包文件在 S3 的位置"""
    return f"packages/{package_id}/{package_id}_results.json"


def package_zip_key(package_id: str) -> str:
    """回傳打包 ZIP 在 S3 的位置"""
    return f"packages/{package_id}/images.zip"


def package_log_key(package_id: str) -> str:
    """回傳打包 worker 執行 log 在 S3 的位置"""
    return f"packages/{package_id}/{package_id}_logs.json"


def completed_job_document(job_id: str = JOB_ID) -> dict:
    """組出已完成的一般任務文件，保存了兩個圖片網址"""
    return {
        "job_id": job_id,
        "status": "completed",
        "blog_url": BLOG_URL,
        "result": {
            "total_images": len(IMAGE_URLS),
            "successful_downloads": len(IMAGE_URLS),
            "failure_downloads": 0,
            "image_urls": IMAGE_URLS,
            "errors": [],
            "elapsed_time": 0.5,
        },
    }


def processing_package_document(package_id: str, job_id: str, indices: list[int] | None) -> dict:
    """組出事先放進 S3 的處理中打包文件：欄位與正式的打包文件相同"""
    return {
        "package_id": package_id,
        "status": "processing",
        "job_id": job_id,
        "indices": indices,
        "cache_key": STORED_CACHE_KEY,
        "result": None,
        "created_at": PACKAGE_CREATED_AT,
    }


def worker_event(package_id: str, job_id: str, indices: list[int] | None) -> dict:
    """組出 package worker 的 Lambda 事件：打包服務派送新打包時的 payload，也是直接送 worker 事件時的內容"""
    return {
        "_async_worker": True,
        "_worker_type": "package",
        "package_id": package_id,
        "job_id": job_id,
        "indices": indices,
    }


def package_create_event(**fields: Any) -> dict:
    """組出 POST /api/packages 的 API Gateway 事件：任務是 JOB_ID；indices 等欄位以關鍵字帶入，沒帶就不放進請求內容"""
    return api_request(
        {"job_id": JOB_ID, **fields},
        path=PACKAGE_CREATE_PATH,
        method="POST",
        route_key=PACKAGE_CREATE_ROUTE_KEY,
    )


def request_package(backend: Backend, **fields: Any) -> Any:
    """把 POST /api/packages 事件直接交給打包服務的入口，回傳入口的回傳值（HTTP 回應）

    Args:
        backend (Backend): 已接上替身的後端
        **fields: 請求內容裡 job_id 以外的欄位，例如 indices
    """
    return backend.handle_event_at(Entry.PACKAGER, package_create_event(**fields))


def get_packageable_event() -> dict:
    """組出打包服務應該送給任務服務的事件：op 是 get_packageable，帶任務 ID"""
    return {"op": "get_packageable", "job_id": JOB_ID}


def job_service_call_lines(output: io.StringIO) -> list[dict]:
    """從標準輸出挑出所有 job_service_call 紀錄，解析成 dict，依印出的順序排列

    每筆的 duration_ms 必須是非負整數（毫秒數每次不同，不能直接比對），確認之後從結果拿掉，
    所以回傳的 dict 只剩可以直接比對的欄位。
    """
    lines = []
    for text in event_json_lines(output.getvalue(), JOB_SERVICE_CALL_EVENT):
        line = json.loads(text)
        duration = line.pop("duration_ms")
        assert isinstance(duration, int) and not isinstance(duration, bool) and duration >= 0, line
        lines.append(line)
    return lines


def get_packageable_call_line(outcome: str) -> dict:
    """組出打包服務為 JOB_ID 呼叫 get_packageable 時，預期印出的 job_service_call 紀錄（不含 duration_ms）

    Args:
        outcome (str): 這次呼叫的 outcome，例如 ok 或 throttled
    """
    return {"event": JOB_SERVICE_CALL_EVENT, "op": "get_packageable", "job_id": JOB_ID, "outcome": outcome}


def sync_calls_to(backend: Backend, function_name: str) -> list[SyncInvocation]:
    """列出 Lambda 替身收到的同步呼叫裡，呼叫指定函式的那幾次，依發生順序排列

    打包請求直接交給打包服務的入口，沒有照片函式轉送的那一段，同步呼叫只有「打包服務 → 任務服務」；
    但看某一段的呼叫次數與內容，仍然要先依函式名稱篩選，才分得出這次呼叫送給哪一支函式。
    """
    return [call for call in backend.lambda_client.sync_invocations if call.function_name == function_name]


def photo_function_calls(backend: Backend) -> list[Any]:
    """列出 Lambda 替身收到的所有呼叫（同步與非同步）裡，送給照片函式的那幾次

    照片函式有兩種寫法：任務服務派送擷取 worker 時用函式名稱 EXTRACTION_FUNCTION_NAME，
    照片函式派送自己時用帶 alias 的 ARN INVOKED_FUNCTION_ARN；兩種都算。
    """
    photo_function_names = (EXTRACTION_FUNCTION_NAME, INVOKED_FUNCTION_ARN)
    all_calls = [*backend.lambda_client.sync_invocations, *backend.lambda_client.invocations]
    return [call for call in all_calls if call.function_name in photo_function_names]


def assert_photo_function_not_called(test_case: unittest.TestCase, backend: Backend):
    """檢查照片函式沒有被呼叫：沒有任何呼叫送給照片函式，打包服務也沒有被任何函式以 RequestResponse 呼叫過

    照片函式是唯一可能以 RequestResponse 同步呼叫打包服務的函式（轉送打包請求時），
    所以打包服務沒有被同步呼叫過，就代表請求不是由照片函式轉送來的。

    Args:
        test_case (unittest.TestCase): 目前的測試，用來斷言
        backend (Backend): 已接上替身的後端
    """
    test_case.assertEqual(photo_function_calls(backend), [])
    test_case.assertEqual(sync_calls_to(backend, PACKAGER_FUNCTION_NAME), [])


def seed_completed_job(backend: Backend):
    """事先在 S3 放入已完成的一般任務"""
    backend.s3.seed_json(job_key(JOB_ID), completed_job_document())


def serve_images(backend: Backend):
    """安排圖片下載替身：兩個圖片網址各自回傳對應的內容"""
    for image_url, content in zip(IMAGE_URLS, IMAGE_CONTENTS, strict=True):
        backend.images.serve(image_url, content)


def seed_processing_package(backend: Backend):
    """事先在 S3 放入處理中的打包文件，任務是 JOB_ID，打包第一張照片，代表打包服務已經建立好、正等 worker 的打包"""
    backend.s3.seed_json(
        package_state_key(WORKER_PACKAGE_ID), processing_package_document(WORKER_PACKAGE_ID, JOB_ID, [0])
    )


class PackageThroughJobServiceTest(unittest.TestCase):
    """打包請求與打包 worker 都經任務服務讀任務：各問一次，打包照常完成"""

    # spectra-scenario: backend-image-packaging / Package a job through the job service
    def test_ask_the_job_service_once_for_the_request_and_once_for_the_worker(self):
        """已完成的任務打包第一張照片：任務服務剛好收到兩次 get_packageable，一次在打包請求，一次在 worker

        兩次的事件都是 {"op": "get_packageable", "job_id": 任務 ID}，都正常回傳；第一次發生在 worker 被派送之前，
        第二次發生在 worker 執行時。任務文件在 S3 只被讀兩次（各由任務服務讀一次），打包服務自己沒有另外讀；
        照片函式沒有被呼叫。最後打包是 completed，file_count 是 1。
        """
        backend = install_backend_fakes(self)
        seed_completed_job(backend)
        serve_images(backend)

        response = request_package(backend, indices=[0])

        self.assertEqual(response["statusCode"], 202)
        package_id = response_body(response)["package_id"]
        # 打包請求這一段：任務服務已經收到第一次，worker 只是被派送，還沒執行
        self.assertEqual(len(sync_calls_to(backend, JOB_SERVICE_FUNCTION_NAME)), 1)
        self.assertEqual(len(backend.lambda_client.invocations), 1)

        executed = backend.run_dispatched_workers()

        self.assertEqual(len(executed), 1)
        job_service_calls = sync_calls_to(backend, JOB_SERVICE_FUNCTION_NAME)
        self.assertEqual([call.payload for call in job_service_calls], [get_packageable_event()] * 2)
        self.assertEqual([call.outcome for call in job_service_calls], [SYNC_RETURNED] * 2)
        # 第一次在派送 worker 之前（打包請求），第二次在派送之後（worker 執行）
        dispatch = backend.lambda_client.invocations[0]
        self.assertLess(job_service_calls[0].sequence, dispatch.sequence)
        self.assertLess(dispatch.sequence, job_service_calls[1].sequence)
        assert_photo_function_not_called(self, backend)
        self.assertEqual(len(backend.s3.calls_to("get_object", job_key(JOB_ID))), 2)
        document = backend.s3.read_json(package_state_key(package_id))
        self.assertEqual(document["status"], "completed")
        self.assertEqual(document["result"]["file_count"], 1)
        self.assertEqual(backend.images.requested_urls, [IMAGE_URLS[0]])

    def test_log_each_call_to_the_job_service(self):
        """一次打包請求加上它的 worker：打包服務每次呼叫任務服務都印剛好一行 job_service_call，兩次都是 ok

        紀錄是 {"event": "job_service_call", "op": "get_packageable", "job_id": 任務 ID, "outcome": "ok"}，
        只多一個整數的 duration_ms，沒有 error_code 與 error_http_status。這是 Requirement
        「Python callers log every job service call」本文的規則，沒有對應的獨立 Scenario，所以沒有 spectra-scenario 標記。
        """
        backend = install_backend_fakes(self)
        seed_completed_job(backend)
        serve_images(backend)

        with contextlib.redirect_stdout(io.StringIO()) as output:
            response = request_package(backend, indices=[0])
            backend.run_dispatched_workers()

        self.assertEqual(response["statusCode"], 202)
        self.assertEqual(job_service_call_lines(output), [get_packageable_call_line("ok")] * 2)


class BusyJobServiceTest(unittest.TestCase):
    """任務服務沒有並行名額、呼叫被拒絕時：打包請求回 HTTP 503，打包 worker 把打包標成 failed"""

    # spectra-scenario: backend-image-packaging / Handle a busy job service
    # spectra-scenario: backend-image-packaging / Handle a busy job service / Busy job service outcomes
    # spectra-scenario: backend-image-packaging / Report a busy job service through the package route
    def test_answer_503_when_the_job_service_is_busy_during_the_package_request(self):
        """任務服務被節流：打包服務直接回 HTTP 503 與忙碌訊息；沒有任何打包文件，也沒有派送 worker

        任務服務只被嘗試呼叫一次，被節流所以沒有執行。S3 完全沒有被呼叫：沒讀任務、沒查快取索引，
        packages/ 底下沒有任何物件，也沒有任何 Event 呼叫；照片函式沒有被呼叫。
        """
        backend = install_backend_fakes(self)
        seed_completed_job(backend)
        backend.lambda_client.throttle_next_call(function_name=JOB_SERVICE_FUNCTION_NAME)

        response = request_package(backend)

        self.assertEqual(response["statusCode"], 503)
        self.assertEqual(response_body(response), {"error": BUSY_MESSAGE})
        job_service_calls = sync_calls_to(backend, JOB_SERVICE_FUNCTION_NAME)
        self.assertEqual([call.outcome for call in job_service_calls], [SYNC_THROTTLED])
        assert_photo_function_not_called(self, backend)
        self.assertEqual(backend.s3.calls, [])
        self.assertEqual(backend.s3.keys("packages/"), [])
        self.assertEqual(backend.lambda_client.invocations, [])

    def test_log_a_throttled_call_during_the_package_request(self):
        """打包請求呼叫任務服務被節流：印剛好一行 job_service_call，outcome 是 throttled

        替身的節流例外沒有 AWS 的錯誤回應，所以沒有 error_code 與 error_http_status。
        這是 Requirement「Python callers log every job service call」本文的規則，沒有對應的獨立 Scenario，所以沒有標記。
        """
        backend = install_backend_fakes(self)
        seed_completed_job(backend)
        backend.lambda_client.throttle_next_call(function_name=JOB_SERVICE_FUNCTION_NAME)

        with contextlib.redirect_stdout(io.StringIO()) as output:
            response = request_package(backend)

        self.assertEqual(response["statusCode"], 503)
        self.assertEqual(job_service_call_lines(output), [get_packageable_call_line("throttled")])

    def test_log_a_throttled_call_during_the_worker(self):
        """打包 worker 呼叫任務服務被節流：印剛好一行 job_service_call，outcome 是 throttled，沒有其他的呼叫紀錄"""
        backend = install_backend_fakes(self)
        seed_completed_job(backend)
        serve_images(backend)
        seed_processing_package(backend)
        backend.lambda_client.throttle_next_call(function_name=JOB_SERVICE_FUNCTION_NAME)

        with contextlib.redirect_stdout(io.StringIO()) as output:
            backend.handle_event(worker_event(WORKER_PACKAGE_ID, JOB_ID, [0]))

        self.assertEqual(job_service_call_lines(output), [get_packageable_call_line("throttled")])

    # spectra-scenario: backend-image-packaging / Handle a busy job service
    # spectra-scenario: backend-image-packaging / Handle a busy job service / Busy job service outcomes
    def test_fail_the_package_when_the_job_service_is_busy_during_the_worker(self):
        """worker 向任務服務詢問時被節流：打包標成 failed 並帶忙碌訊息，沒有下載任何圖片，照常保存 worker 的 log

        打包文件沒有 ZIP、沒有簽發下載網址，任務服務只被嘗試呼叫一次。保存的 log 是 worker 這次執行的紀錄，
        包含 worker 開始時記下的那一筆，也包含被節流之後才記下的那一筆，代表 log 是在標成失敗之後才保存的。
        worker 沒有拋出例外：交給 Lambda 重試的話，重試都失敗後事件會被丟棄，打包會一直停在處理中。
        """
        backend = install_backend_fakes(self)
        seed_completed_job(backend)
        serve_images(backend)
        seed_processing_package(backend)
        backend.lambda_client.throttle_next_call(function_name=JOB_SERVICE_FUNCTION_NAME)

        result = backend.handle_event(worker_event(WORKER_PACKAGE_ID, JOB_ID, [0]))

        self.assertIsNone(result)
        document = backend.s3.read_json(package_state_key(WORKER_PACKAGE_ID))
        self.assertEqual(document["status"], "failed")
        self.assertEqual(document["result"], {"error": BUSY_MESSAGE})
        job_service_calls = sync_calls_to(backend, JOB_SERVICE_FUNCTION_NAME)
        self.assertEqual([call.outcome for call in job_service_calls], [SYNC_THROTTLED])
        # 沒有建立下載用戶端，也沒有請求任何圖片；沒有 ZIP，也沒有簽發下載網址
        self.assertEqual(backend.images.client_options, [])
        self.assertEqual(backend.images.requested_urls, [])
        self.assertNotIn(package_zip_key(WORKER_PACKAGE_ID), backend.s3.keys())
        self.assertEqual(backend.s3.calls_to("upload_file"), [])
        self.assertEqual(backend.s3.calls_to("generate_presigned_url"), [])
        # 打包 log 照常保存在 packages/ 底下：有 worker 開始時的那一筆，也有被節流之後的那一筆
        stored_log = backend.s3.read_json(package_log_key(WORKER_PACKAGE_ID))
        self.assertEqual(set(stored_log), {"package_id", "logs"})
        self.assertEqual(stored_log["package_id"], WORKER_PACKAGE_ID)
        messages = [entry.get("message", "") for entry in stored_log["logs"]]
        self.assertTrue(any("打包 Worker 開始" in message for message in messages), messages)
        self.assertTrue(any("被節流" in message for message in messages), messages)


def fail_with_function_error(backend: Backend):
    """讓任務服務的處理函式拋出例外：Lambda 替身會把它變成帶 FunctionError 的回應"""

    def handler(event):
        raise RuntimeError("任務服務壞了")

    backend.lambda_client.register(JOB_SERVICE_FUNCTION_NAME, handler)


def respond_with_json_array(backend: Backend):
    """讓任務服務下一次呼叫回傳 JSON 陣列：內容是合法的 JSON，但不是物件"""
    backend.lambda_client.respond_to_next_call_with(b"[]", function_name=JOB_SERVICE_FUNCTION_NAME)


def respond_with_plain_text(backend: Backend):
    """讓任務服務下一次呼叫回傳不是 JSON 的文字"""
    backend.lambda_client.respond_to_next_call_with(b"not json", function_name=JOB_SERVICE_FUNCTION_NAME)


def respond_with_json_null(backend: Backend):
    """讓任務服務下一次呼叫回傳 JSON 的 null：例如任務服務的處理函式忘了回傳值"""
    backend.lambda_client.respond_to_next_call_with(b"null", function_name=JOB_SERVICE_FUNCTION_NAME)


def answer_bad_request(backend: Backend):
    """讓任務服務回報 bad_request：打包服務送出的內部請求無法辨識，這是服務錯誤，不是任務規則的失敗"""
    result = {"ok": False, "error": {"code": "bad_request", "message": "無法辨識的任務服務請求", "retryable": False}}
    backend.lambda_client.register(JOB_SERVICE_FUNCTION_NAME, lambda event: result)


def answer_without_job(backend: Backend):
    """讓任務服務回報成功，卻沒有 job 物件：結果的形狀不對，不能當成任務存在"""
    backend.lambda_client.register(JOB_SERVICE_FUNCTION_NAME, lambda event: {"ok": True})


def answer_with_a_job_that_is_not_an_object(backend: Backend):
    """讓任務服務回報成功，但 job 不是物件（是清單）：結果的形狀不對"""
    backend.lambda_client.register(JOB_SERVICE_FUNCTION_NAME, lambda event: {"ok": True, "job": [JOB_ID]})


@dataclass(frozen=True)
class FailedCallCase:
    """範例表「Failed job service calls」的一列（或補充的一列）：怎麼安排任務服務失敗，以及那次呼叫的處理狀態"""

    # 子測試名稱
    name: str
    # 安排這種失敗的函式
    arrange: Callable[[Backend], None]
    # 任務服務那次呼叫在 Lambda 替身上的處理狀態，是 flow_fakes 裡 SYNC_ 開頭的常數之一
    job_service_outcome: str


# 範例表「Failed job service calls」的四列，加上三個補充的變化（內容是純文字、內容是 JSON null、job 不是物件）
FAILED_CALL_CASES = (
    FailedCallCase("function_error", fail_with_function_error, SYNC_FUNCTION_ERROR),
    FailedCallCase("payload_is_a_json_array", respond_with_json_array, SYNC_ARRANGED_CONTENT),
    FailedCallCase("payload_is_plain_text", respond_with_plain_text, SYNC_ARRANGED_CONTENT),
    FailedCallCase("payload_is_json_null", respond_with_json_null, SYNC_ARRANGED_CONTENT),
    FailedCallCase("bad_request_code", answer_bad_request, SYNC_RETURNED),
    FailedCallCase("ok_without_a_job", answer_without_job, SYNC_RETURNED),
    FailedCallCase("job_is_not_an_object", answer_with_a_job_that_is_not_an_object, SYNC_RETURNED),
)

# 環境變數 JOB_SERVICE_FUNCTION_NAME 沒設定的兩種情況：完全沒有這個變數（None），或是空字串；每一列是子測試名稱與值
UNSET_FUNCTION_NAME_CASES = (("unset", None), ("empty", ""))


def set_job_service_function_name(value: str | None):
    """把環境變數 JOB_SERVICE_FUNCTION_NAME 改成指定的值；None 代表整個拿掉

    要放在 mock.patch.dict(os.environ) 裡呼叫，離開時環境變數才會還原。

    Args:
        value (str | None): 要設定的值；None 代表拿掉這個環境變數
    """
    if value is None:
        os.environ.pop(FUNCTION_NAME_ENV, None)
    else:
        os.environ[FUNCTION_NAME_ENV] = value


class FailedJobServiceCallTest(unittest.TestCase):
    """任務服務的呼叫失敗（不是節流）：打包請求以未處理的錯誤結束，任務服務只被嘗試一次，沒有任何打包文件"""

    # spectra-scenario: backend-image-packaging / Fail without retry when the job service call fails
    # spectra-scenario: backend-image-packaging / Fail without retry when the job service call fails / Failed job service calls
    def test_end_the_package_request_with_an_unhandled_error_when_the_call_fails(self):
        """函式錯誤、內容不是 JSON 物件、bad_request、成功卻沒有 job 物件：打包服務拋出 ServiceInvocationError

        打包服務以未處理的錯誤結束（沒有回 HTTP 回應，API 會回 HTTP 500）。

        任務服務剛好被嘗試呼叫一次，沒有重試。真正的原因是 ServiceInvocationError，
        不是節流，所以沒有被轉成可以重試的 unavailable，也沒有回 HTTP 503。
        沒有打包文件、快取索引或 ZIP（packages/ 底下沒有任何物件），也沒有派送 worker；照片函式沒有被呼叫。
        """
        for case in FAILED_CALL_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                seed_completed_job(backend)
                case.arrange(backend)

                with self.assertRaises(workers.ServiceInvocationError):
                    request_package(backend)

                job_service_calls = sync_calls_to(backend, JOB_SERVICE_FUNCTION_NAME)
                self.assertEqual([call.outcome for call in job_service_calls], [case.job_service_outcome])
                assert_photo_function_not_called(self, backend)
                self.assertEqual(backend.s3.keys("packages/"), [])
                self.assertEqual(backend.s3.written_keys(), [])
                self.assertEqual(backend.lambda_client.invocations, [])

    # spectra-scenario: backend-image-packaging / Fail without retry when the job service call fails
    def test_end_the_package_request_with_an_unhandled_error_without_calling_when_the_name_is_missing(self):
        """JOB_SERVICE_FUNCTION_NAME 沒設定或是空字串：打包服務拋出 RuntimeError，一次都沒有呼叫任務服務

        打包服務以未處理的錯誤結束（API 會回 500），錯誤說明指出缺少哪個環境變數。
        沒有打包文件，也沒有派送 worker；照片函式沒有被呼叫。
        """
        for case_name, value in UNSET_FUNCTION_NAME_CASES:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                seed_completed_job(backend)

                with mock.patch.dict(os.environ):
                    set_job_service_function_name(value)
                    with self.assertRaises(RuntimeError) as raised:
                        request_package(backend)

                self.assertIn(FUNCTION_NAME_ENV, str(raised.exception))
                self.assertEqual(sync_calls_to(backend, JOB_SERVICE_FUNCTION_NAME), [])
                assert_photo_function_not_called(self, backend)
                self.assertEqual(backend.s3.keys("packages/"), [])
                self.assertEqual(backend.s3.written_keys(), [])
                self.assertEqual(backend.lambda_client.invocations, [])


class PackageWorkerJobServiceFailureTest(unittest.TestCase):
    """打包 worker 遇到任務服務的其他失敗（不是節流）：把打包標成 failed，不下載任何圖片

    這是 Requirement 本文的規則，沒有對應的獨立 Scenario，所以這個類別的測試沒有 spectra-scenario 標記。
    打包文件的錯誤是固定的「暫時無法讀取」訊息，不是節流時的忙碌訊息，也不帶例外本身的說明
    （說明可能有函式名稱、呼叫堆疊或帳號 ID，不能顯示給使用者）；說明改寫進打包 log，失敗沒有被吞掉。
    """

    def assert_package_failed_without_downloading(self, backend: Backend, job_service_attempts: int) -> str:
        """檢查打包是 failed 並帶著固定的「暫時無法讀取」訊息，沒有下載圖片，任務服務被嘗試的次數正確，log 照常保存

        Args:
            backend (Backend): 已接上替身的後端，worker 剛執行完
            job_service_attempts (int): 任務服務應該被嘗試呼叫的次數

        Returns:
            str: 保存的打包 log 裡所有訊息接成的一段文字，給呼叫端檢查失敗原因有沒有寫進 log
        """
        document = backend.s3.read_json(package_state_key(WORKER_PACKAGE_ID))
        self.assertEqual(document["status"], "failed")
        error = document["result"]["error"]
        self.assertEqual(error, JOB_UNAVAILABLE_MESSAGE)
        self.assertNotEqual(error, BUSY_MESSAGE)
        self.assertEqual(len(sync_calls_to(backend, JOB_SERVICE_FUNCTION_NAME)), job_service_attempts)
        self.assertEqual(backend.images.client_options, [])
        self.assertEqual(backend.images.requested_urls, [])
        self.assertNotIn(package_zip_key(WORKER_PACKAGE_ID), backend.s3.keys())
        self.assertEqual(backend.s3.calls_to("upload_file"), [])
        self.assertEqual(backend.s3.calls_to("generate_presigned_url"), [])
        self.assertIn(package_log_key(WORKER_PACKAGE_ID), backend.s3.keys())
        stored_log = backend.s3.read_json(package_log_key(WORKER_PACKAGE_ID))
        return "\n".join(str(entry.get("message", "")) for entry in stored_log["logs"])

    def test_mark_the_package_failed_when_the_call_fails(self):
        """函式錯誤、內容不是 JSON 物件、bad_request、成功卻沒有 job 物件：打包標成 failed，沒有下載任何圖片

        任務服務只被嘗試呼叫一次，沒有重試；worker 自己處理了失敗，沒有讓例外往外拋。
        """
        for case in FAILED_CALL_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                seed_completed_job(backend)
                serve_images(backend)
                seed_processing_package(backend)
                case.arrange(backend)

                result = backend.handle_event(worker_event(WORKER_PACKAGE_ID, JOB_ID, [0]))

                self.assertIsNone(result)
                log_text = self.assert_package_failed_without_downloading(backend, job_service_attempts=1)
                # 失敗原因（例外類別）寫進打包 log，維運查得到；打包文件只有固定訊息
                self.assertIn("ServiceInvocationError", log_text)
                job_service_calls = sync_calls_to(backend, JOB_SERVICE_FUNCTION_NAME)
                self.assertEqual([call.outcome for call in job_service_calls], [case.job_service_outcome])

    def test_mark_the_package_failed_when_the_function_name_is_missing(self):
        """JOB_SERVICE_FUNCTION_NAME 沒設定或是空字串：打包標成 failed，一次都沒有呼叫任務服務

        打包文件只有固定訊息；指出缺少哪個環境變數的說明寫在打包 log。
        """
        for case_name, value in UNSET_FUNCTION_NAME_CASES:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                seed_completed_job(backend)
                serve_images(backend)
                seed_processing_package(backend)

                with mock.patch.dict(os.environ):
                    set_job_service_function_name(value)
                    result = backend.handle_event(worker_event(WORKER_PACKAGE_ID, JOB_ID, [0]))

                self.assertIsNone(result)
                log_text = self.assert_package_failed_without_downloading(backend, job_service_attempts=0)
                self.assertIn(FUNCTION_NAME_ENV, log_text)


if __name__ == "__main__":
    unittest.main()
