"""打包服務入口（packager_app.lambda_handler）的測試：驗證 spec backend-image-packaging 的打包服務內部 API。

涵蓋五段行為：
- 成功結果：request_package 與 get_package 回傳 ok 與六個欄位的打包內容，新建立的打包會派送 package worker
- 規則失敗：六種情況各回固定的錯誤代號與訊息，而且沒有建立打包、沒有派送 worker；
  任務服務被節流時回可以重試的 unavailable，同樣沒有建立打包、沒有查快取、沒有派送 worker
- 無法辨識的請求：回 bad_request，完全沒有讀寫 S3
- 背景 worker 事件：只執行 package worker，其他類型的 worker 事件一律忽略並印出一行 worker_event_ignored 紀錄
- 其他例外（含任務服務執行失敗）：不攔截，讓這次呼叫以函式錯誤結束

事件全部直接交給打包服務的入口，不經過原函式；S3、Lambda 與圖片下載都是記憶體替身，不會連到真正的 AWS，
也不會連到 Naver。
"""

import contextlib
import io
import json
import unittest
import uuid
import zipfile
from collections.abc import Callable
from dataclasses import dataclass
from typing import Any

from botocore.exceptions import ClientError
from flow_fakes import SYNC_FUNCTION_ERROR, SYNC_THROTTLED, event_json_lines, expected_bucket_name, freeze_time
from flow_wiring import JOB_SERVICE_FUNCTION_NAME, PACKAGER_FUNCTION_ARN, Backend, Entry, install_backend_fakes

import workers

# 事先保存的一般任務 ID（spec 範例使用 abc）
JOB_ID = "abc"
# 事先保存的 AI 任務 ID
AI_JOB_ID = "ai-job-1"
# 不存在的任務 ID：S3 裡沒有這個任務的文件（spec 範例使用 missing）
MISSING_JOB_ID = "missing"
# 不存在的打包 ID：S3 裡沒有這個打包的文件（spec 範例使用 gone）
MISSING_PACKAGE_ID = "gone"
# 事先放進 S3 的失敗打包 ID
FAILED_PACKAGE_ID = "failed-package"
# 事先放進 S3 的已完成打包 ID
COMPLETED_PACKAGE_ID = "completed-package"
# 直接送 worker 事件的測試所使用的打包 ID：事先在 S3 放好它的 processing 打包文件
WORKER_PACKAGE_ID = "worker-package"
# 事先放進 S3 的打包文件所保存的快取鍵，格式與後端產生的相同（16 個小寫十六進位字元）
STORED_CACHE_KEY = "0123456789abcdef"
# 事先保存的任務所屬的部落格文章網址
BLOG_URL = "https://blog.naver.com/user/1"
# 事先保存的任務建立的時間（UTC 秒）
# 只比現在時間早 100 秒：原本早 1000 秒，建立時間太舊，處理中的一般任務會被 5 分鐘的期限判定逾期，改變這些測試要驗的「處理中」行為
JOB_CREATED_AT = 1_699_999_900
# 每個測試固定的現在時間（UTC 秒）：打包文件的 created_at 應該等於它，未逾期的 AI 任務到期時間必須比它晚
NOW = 1_700_000_000
# 已完成任務保存的三個圖片網址，檔名明確，打包後的 ZIP 檔名就是 a.jpg、b.jpg、c.jpg
IMAGE_URLS = [
    "https://postfiles.pstatic.net/blog/a.jpg?type=w3840",
    "https://postfiles.pstatic.net/blog/b.jpg?type=w3840",
    "https://postfiles.pstatic.net/blog/c.jpg?type=w3840",
]
# 上面三個網址各自回傳的圖片內容，彼此不同
IMAGE_CONTENTS = [b"image-a", b"image-b", b"image-c"]
# 已完成打包保存的檔案數
COMPLETED_FILE_COUNT = 2
# 已完成打包保存的 ZIP 大小（位元組）
COMPLETED_FILE_SIZE = 1234
# 打包文件裡舊的下載網址：後端每次都會重新簽發網址，所以回傳值裡的網址不能等於它
STALE_DOWNLOAD_URL = "https://stale.example/old-download"
# 失敗的打包保存的錯誤訊息（spec 範例使用的文字）
PACKAGE_FAILURE_MESSAGE = "部分圖片下載失敗"
# 已完成打包保存的結果：檔案數、ZIP 大小與舊的下載網址
COMPLETED_PACKAGE_RESULT = {
    "file_count": COMPLETED_FILE_COUNT,
    "file_size": COMPLETED_FILE_SIZE,
    "download_url": STALE_DOWNLOAD_URL,
}
# 預先簽名下載網址的有效秒數
DOWNLOAD_URL_SECONDS = 3600
# 打包 worker 執行時固定的時間（UTC 秒），打包文件的 updated_at 應該等於它
WORKER_TIME = 1_700_000_100

# indices 格式錯誤時的錯誤訊息（spec 的 Example：Error codes）
INVALID_INDICES_MESSAGE = "照片選擇格式錯誤，請重新選擇照片後再試一次。"
# 任務不存在時的錯誤訊息
JOB_NOT_FOUND_MESSAGE = "任務不存在"
# 打包不存在時的錯誤訊息
PACKAGE_NOT_FOUND_MESSAGE = "打包任務不存在"
# 一般任務還在處理中時的錯誤訊息
REGULAR_PROCESSING_MESSAGE = "照片擷取尚未完成，請稍後再試。"
# 一般任務已經失敗時的錯誤訊息
REGULAR_FAILED_MESSAGE = "照片擷取已失敗，無法打包，請重新提交文章。"
# AI 任務還在處理中時的錯誤訊息
AI_PROCESSING_MESSAGE = "AI 解析尚未完成，請稍後再試。"
# AI 任務已經失敗時的錯誤訊息
AI_FAILED_MESSAGE = "AI 解析已失敗，無法打包，請重新提交文章。"
# AI 任務的到期時間無法解析時的錯誤訊息
AI_MALFORMED_MESSAGE = "AI 任務資料格式錯誤，無法打包。"
# 請求無法辨識時的錯誤訊息
BAD_REQUEST_MESSAGE = "無法辨識的打包服務請求"
# 任務服務被節流時的錯誤訊息（spec 的 Scenario：Report a busy job service as a retryable error）
BUSY_MESSAGE = "打包服務忙碌中，請稍後再試。"


def job_key(job_id: str) -> str:
    """回傳任務文件在 S3 的位置"""
    return f"jobs/{job_id}/{job_id}_results.json"


def package_state_key(package_id: str) -> str:
    """回傳打包文件在 S3 的位置"""
    return f"packages/{package_id}/{package_id}_results.json"


def package_zip_key(package_id: str) -> str:
    """回傳打包 ZIP 在 S3 的位置"""
    return f"packages/{package_id}/images.zip"


def cache_index_key(cache_key: str) -> str:
    """回傳快取索引在 S3 的位置"""
    return f"packages/cache/{cache_key}.json"


def completed_job_document(job_id: str = JOB_ID) -> dict:
    """組出已完成的一般任務文件，保存了三個圖片網址"""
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
        "created_at": JOB_CREATED_AT,
    }


def regular_job_document(job_id: str, status: str, result: dict | None) -> dict:
    """組出指定狀態與結果的一般任務文件（沒有 parser 欄位）"""
    return {"job_id": job_id, "status": status, "blog_url": BLOG_URL, "result": result, "created_at": JOB_CREATED_AT}


def ai_job_document(job_id: str, status: str, expires_at: Any, result: dict | None) -> dict:
    """組出 AI 任務文件；expires_at 可以刻意給讀不懂的值，用來測試資料格式錯誤"""
    return {"job_id": job_id, "parser": "ai", "status": status, "expires_at": expires_at, "result": result}


def package_document(
    package_id: str,
    job_id: str,
    indices: list[int] | None,
    status: str,
    result: dict | None,
) -> dict:
    """組出事先放進 S3 的打包文件"""
    return {
        "package_id": package_id,
        "status": status,
        "job_id": job_id,
        "indices": indices,
        "cache_key": STORED_CACHE_KEY,
        "result": result,
        "created_at": NOW,
    }


def request_event(job_id: Any, **fields: Any) -> dict:
    """組出 request_package 事件；indices 等欄位以關鍵字帶入，沒帶就不放進事件"""
    return {"op": "request_package", "job_id": job_id, **fields}


def get_event(package_id: Any) -> dict:
    """組出 get_package 事件"""
    return {"op": "get_package", "package_id": package_id}


def worker_event(package_id: str, job_id: str, indices: list[int] | None) -> dict:
    """組出 package worker 的 Lambda 事件：新打包請求派送時的 payload，也是直接送 worker 事件時的內容"""
    return {
        "_async_worker": True,
        "_worker_type": "package",
        "package_id": package_id,
        "job_id": job_id,
        "indices": indices,
    }


def package_fields(
    package_id: str,
    status: str = "processing",
    download_url: str | None = None,
    file_count: int = 0,
    file_size: int = 0,
    error: str | None = None,
) -> dict:
    """組出回傳值裡的打包內容：剛好六個欄位，不適用的欄位照規則是 None 與 0"""
    return {
        "package_id": package_id,
        "status": status,
        "download_url": download_url,
        "file_count": file_count,
        "file_size": file_size,
        "error": error,
    }


def error_result(code: str, message: str, *, retryable: bool = False) -> dict:
    """組出規則失敗的回傳值：retryable 預設是 False，只有 unavailable 會指定成 True"""
    return {"ok": False, "error": {"code": code, "message": message, "retryable": retryable}}


def stored_documents(backend: Backend) -> dict[str, Any]:
    """讀出 S3 目前所有 JSON 文件（key 對應內容），用來比較某個請求前後有沒有改動任何文件"""
    return {key: backend.s3.read_json(key) for key in backend.s3.keys() if key.endswith(".json")}


def seed_stored_state(backend: Backend):
    """事先在 S3 放入一份已完成的任務與一份處理中的打包，代表「any stored jobs and packages」"""
    backend.s3.seed_json(job_key(JOB_ID), completed_job_document())
    stored_package = package_document(WORKER_PACKAGE_ID, JOB_ID, [0], "processing", None)
    backend.s3.seed_json(package_state_key(WORKER_PACKAGE_ID), stored_package)


def complete_package(backend: Backend, package_id: str, result: dict):
    """把已存在的打包文件改成 completed 並放入 ZIP，模擬 worker 完成打包後的 S3 狀態"""
    key = package_state_key(package_id)
    document = backend.s3.read_json(key)
    document["status"] = "completed"
    document["result"] = result
    backend.s3.seed_json(key, document)
    backend.s3.seed_bytes(package_zip_key(package_id), b"zip")


def serve_images(backend: Backend):
    """安排圖片下載替身：三個圖片網址各自回傳對應的內容"""
    for image_url, content in zip(IMAGE_URLS, IMAGE_CONTENTS, strict=True):
        backend.images.serve(image_url, content)


def read_zip_entries(backend: Backend, package_id: str) -> list[tuple[str, bytes]]:
    """讀出 S3 上打包 ZIP 的內容：依 ZIP 內的順序列出（檔名, 檔案位元組）"""
    with zipfile.ZipFile(io.BytesIO(backend.s3.read_bytes(package_zip_key(package_id)))) as archive:
        return [(name, archive.read(name)) for name in archive.namelist()]


class PackagerServiceTestCase(unittest.TestCase):
    """打包服務測試共用的準備與檢查：固定時間、把事件交給打包服務的入口、檢查回傳值能序列化"""

    def setUp(self):
        """固定現在時間，打包文件的 created_at 與 AI 任務的逾期判斷才有確定的結果；需要調整時用 self.clock"""
        self.clock = freeze_time(self, NOW)

    def call_packager(self, backend: Backend, event: Any) -> Any:
        """把事件交給打包服務的入口，回傳「序列化成 JSON 再解析」之後的回傳值

        正式環境的 Lambda 會把回傳值序列化成 JSON，所以回傳值必須能直接 json.dumps，
        而且序列化再解析之後內容要和原本相同；測試後續的斷言都針對解析後的純 JSON 內容。
        """
        result = backend.handle_event_at(Entry.PACKAGER, event)
        round_tripped = json.loads(json.dumps(result))
        self.assertEqual(round_tripped, result)
        return round_tripped

    def assert_nothing_created(self, backend: Backend):
        """檢查沒有寫入任何 S3 物件（所以沒有建立打包文件、快取索引或 ZIP），也沒有派送任何 worker"""
        self.assertEqual(backend.s3.written_keys(), [])
        self.assertEqual(backend.lambda_client.invocations, [])


class PackageOutcomesTest(PackagerServiceTestCase):
    """request_package 與 get_package 成功時的結果（spec 的 Example：Package request outcomes）"""

    # spectra-scenario: backend-image-packaging / Return a package from the packaging service
    # spectra-scenario: backend-image-packaging / Return a package from the packaging service / Package request outcomes
    def test_request_a_new_package_then_get_it(self):
        """已完成的任務沒有可重用的打包：request_package 回 cached 為 false 的處理中打包，派送一個 package worker

        接著對回傳的 package_id 做 get_package，兩次都是 ok 而且打包內容剛好六個欄位。
        """
        backend = install_backend_fakes(self)
        backend.s3.seed_json(job_key(JOB_ID), completed_job_document())

        requested = self.call_packager(backend, request_event(JOB_ID, indices=[0]))

        package_id = requested["package"]["package_id"]
        self.assertEqual(str(uuid.UUID(package_id)), package_id)
        self.assertEqual(requested, {"ok": True, "cached": False, "package": package_fields(package_id)})
        # 打包文件與快取索引都已寫入，打包文件還是處理中
        document = backend.s3.read_json(package_state_key(package_id))
        self.assertEqual(document["status"], "processing")
        self.assertEqual(document["job_id"], JOB_ID)
        self.assertEqual(document["indices"], [0])
        self.assertEqual(backend.s3.read_json(cache_index_key(document["cache_key"])), {"package_id": package_id})
        # 打包服務以自己 context 的 ARN 非同步呼叫自己，派送一個 package worker；沒有呼叫其他函式
        invocations = backend.lambda_client.invocations
        self.assertEqual(len(invocations), 1)
        self.assertEqual(invocations[0].function_name, PACKAGER_FUNCTION_ARN)
        self.assertEqual(invocations[0].invocation_type, "Event")
        self.assertEqual(invocations[0].payload, worker_event(package_id, JOB_ID, [0]))
        self.assertEqual(backend.s3.buckets_used(), {expected_bucket_name()})

        queried = self.call_packager(backend, get_event(package_id))

        self.assertEqual(queried, {"ok": True, "package": package_fields(package_id)})

    # spectra-scenario: backend-image-packaging / Return a package from the packaging service / Package request outcomes
    def test_request_reuses_a_completed_package(self):
        """相同任務與照片的打包已完成且 ZIP 還在：回 cached 為 true、帶新簽發的下載網址、檔案數與大小，不派送 worker"""
        backend = install_backend_fakes(self)
        backend.s3.seed_json(job_key(JOB_ID), completed_job_document())
        first = self.call_packager(backend, request_event(JOB_ID, indices=[0]))
        package_id = first["package"]["package_id"]
        complete_package(backend, package_id, COMPLETED_PACKAGE_RESULT)
        documents_before = stored_documents(backend)
        writes_before = backend.s3.written_keys()

        reused = self.call_packager(backend, request_event(JOB_ID, indices=[0]))

        download_url = reused["package"]["download_url"]
        expected_package = package_fields(
            package_id,
            "completed",
            download_url=download_url,
            file_count=COMPLETED_FILE_COUNT,
            file_size=COMPLETED_FILE_SIZE,
        )
        self.assertEqual(reused, {"ok": True, "cached": True, "package": expected_package})
        # 下載網址是這次重新簽發的，不是打包文件裡保存的舊網址
        self.assertNotEqual(download_url, STALE_DOWNLOAD_URL)
        self.assertIn(package_zip_key(package_id), download_url)
        signed = backend.s3.calls_to("generate_presigned_url")
        self.assertEqual(len(signed), 1)
        self.assertEqual(signed[0].params["Key"], package_zip_key(package_id))
        self.assertEqual(signed[0].params["ExpiresIn"], DOWNLOAD_URL_SECONDS)
        # 命中快取時不寫入任何 S3 物件，也不再派送 worker（只剩第一次建立打包時派送的那一個）
        self.assertEqual(backend.s3.written_keys(), writes_before)
        self.assertEqual(stored_documents(backend), documents_before)
        self.assertEqual(len(backend.lambda_client.invocations), 1)

    # spectra-scenario: backend-image-packaging / Return a package from the packaging service / Package request outcomes
    def test_get_a_failed_package(self):
        """查詢失敗的打包：status 是 failed，error 是打包保存的錯誤訊息，沒有下載網址，檔案數與大小是 0"""
        backend = install_backend_fakes(self)
        failed = package_document(FAILED_PACKAGE_ID, JOB_ID, [0], "failed", {"error": PACKAGE_FAILURE_MESSAGE})
        backend.s3.seed_json(package_state_key(FAILED_PACKAGE_ID), failed)

        result = self.call_packager(backend, get_event(FAILED_PACKAGE_ID))

        expected_package = package_fields(FAILED_PACKAGE_ID, "failed", error=PACKAGE_FAILURE_MESSAGE)
        self.assertEqual(result, {"ok": True, "package": expected_package})
        self.assertEqual(backend.s3.calls_to("generate_presigned_url"), [])
        self.assert_nothing_created(backend)

    # spectra-scenario: backend-image-packaging / Return a package from the packaging service
    def test_get_a_completed_package_signs_a_fresh_download_url(self):
        """查詢已完成的打包：帶新簽發的下載網址、檔案數與大小；每次查詢都重新簽發，查詢本身不寫入 S3"""
        backend = install_backend_fakes(self)
        completed = package_document(
            COMPLETED_PACKAGE_ID,
            JOB_ID,
            [0],
            "completed",
            COMPLETED_PACKAGE_RESULT,
        )
        backend.s3.seed_json(package_state_key(COMPLETED_PACKAGE_ID), completed)
        documents_before = stored_documents(backend)

        first = self.call_packager(backend, get_event(COMPLETED_PACKAGE_ID))
        second = self.call_packager(backend, get_event(COMPLETED_PACKAGE_ID))

        for result in (first, second):
            download_url = result["package"]["download_url"]
            expected_package = package_fields(
                COMPLETED_PACKAGE_ID,
                "completed",
                download_url=download_url,
                file_count=COMPLETED_FILE_COUNT,
                file_size=COMPLETED_FILE_SIZE,
            )
            self.assertEqual(result, {"ok": True, "package": expected_package})
            self.assertNotEqual(download_url, STALE_DOWNLOAD_URL)
            self.assertIn(package_zip_key(COMPLETED_PACKAGE_ID), download_url)
        self.assertNotEqual(first["package"]["download_url"], second["package"]["download_url"])
        self.assertEqual(len(backend.s3.calls_to("generate_presigned_url")), 2)
        self.assertEqual(stored_documents(backend), documents_before)
        self.assert_nothing_created(backend)

    # spectra-scenario: backend-image-packaging / Return a package from the packaging service
    def test_request_without_indices_packages_all_images(self):
        """事件省略 indices 或帶 null 都代表打包全部照片：打包文件與 worker payload 的 indices 都是 null"""
        for case_name, fields in (("omitted", {}), ("null", {"indices": None})):
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                backend.s3.seed_json(job_key(JOB_ID), completed_job_document())

                result = self.call_packager(backend, request_event(JOB_ID, **fields))

                package_id = result["package"]["package_id"]
                self.assertEqual(result, {"ok": True, "cached": False, "package": package_fields(package_id)})
                self.assertIsNone(backend.s3.read_json(package_state_key(package_id))["indices"])
                payloads = [invocation.payload for invocation in backend.lambda_client.invocations]
                self.assertEqual(payloads, [worker_event(package_id, JOB_ID, None)])


@dataclass(frozen=True)
class ErrorCase:
    """範例表「Error codes」的一列：事先放進 S3 的狀態、送給打包服務的事件，以及預期的錯誤代號與訊息"""

    # 子測試名稱
    name: str
    # 準備函式：把這一列描述的任務放進 S3；None 代表什麼都不放（任務或打包不存在）
    arrange: Callable[[Backend], None] | None
    # 送給打包服務的事件
    event: dict
    # 預期的錯誤代號
    code: str
    # 預期的錯誤訊息
    message: str


def seed_completed_job(backend: Backend):
    """放入已完成的一般任務"""
    backend.s3.seed_json(job_key(JOB_ID), completed_job_document())


def seed_processing_regular_job(backend: Backend):
    """放入還在處理中的一般任務"""
    backend.s3.seed_json(job_key(JOB_ID), regular_job_document(JOB_ID, "processing", None))


def seed_failed_regular_job(backend: Backend):
    """放入已失敗的一般任務"""
    backend.s3.seed_json(job_key(JOB_ID), regular_job_document(JOB_ID, "failed", {"error": "擷取失敗"}))


def seed_failed_ai_job(backend: Backend):
    """放入已失敗的 AI 任務"""
    backend.s3.seed_json(job_key(AI_JOB_ID), ai_job_document(AI_JOB_ID, "failed", NOW - 1, {"errors": ["解析失敗"]}))


def seed_processing_ai_job(backend: Backend):
    """放入還在處理中、尚未逾期的 AI 任務"""
    backend.s3.seed_json(job_key(AI_JOB_ID), ai_job_document(AI_JOB_ID, "processing", NOW + 600, None))


def seed_malformed_ai_job(backend: Backend):
    """放入到期時間讀不懂的 AI 任務"""
    backend.s3.seed_json(job_key(AI_JOB_ID), ai_job_document(AI_JOB_ID, "processing", "not-a-number", None))


# 範例表「Error codes」的全部六列，順序與 spec 相同；
# 最後兩列是補充：另外兩種「任務不能打包」的訊息（一般任務失敗、AI 任務處理中）
ERROR_CASES = (
    ErrorCase(
        name="invalid_indices",
        arrange=seed_completed_job,
        event=request_event(JOB_ID, indices="0"),
        code="invalid",
        message=INVALID_INDICES_MESSAGE,
    ),
    ErrorCase(
        name="job_not_found",
        arrange=None,
        event=request_event(MISSING_JOB_ID),
        code="not_found",
        message=JOB_NOT_FOUND_MESSAGE,
    ),
    ErrorCase(
        name="regular_job_processing",
        arrange=seed_processing_regular_job,
        event=request_event(JOB_ID),
        code="not_ready",
        message=REGULAR_PROCESSING_MESSAGE,
    ),
    ErrorCase(
        name="ai_job_failed",
        arrange=seed_failed_ai_job,
        event=request_event(AI_JOB_ID),
        code="not_ready",
        message=AI_FAILED_MESSAGE,
    ),
    ErrorCase(
        name="ai_job_malformed",
        arrange=seed_malformed_ai_job,
        event=request_event(AI_JOB_ID),
        code="malformed",
        message=AI_MALFORMED_MESSAGE,
    ),
    ErrorCase(
        name="package_not_found",
        arrange=None,
        event=get_event(MISSING_PACKAGE_ID),
        code="not_found",
        message=PACKAGE_NOT_FOUND_MESSAGE,
    ),
    ErrorCase(
        name="regular_job_failed",
        arrange=seed_failed_regular_job,
        event=request_event(JOB_ID),
        code="not_ready",
        message=REGULAR_FAILED_MESSAGE,
    ),
    ErrorCase(
        name="ai_job_processing",
        arrange=seed_processing_ai_job,
        event=request_event(AI_JOB_ID),
        code="not_ready",
        message=AI_PROCESSING_MESSAGE,
    ),
)

# 不是「整數陣列」的 indices：陣列裡混入字串、布林值、浮點數，以及整個不是陣列的字串、單一整數與物件
INVALID_INDICES_VALUES = (
    ("string_element", [0, "2"]),
    ("boolean_element", [True]),
    ("float_element", [0, 2.0]),
    ("comma_separated_string", "0,2"),
    ("bare_integer", 2),
    ("object", {"0": 1}),
)


class ErrorCodesTest(PackagerServiceTestCase):
    """規則失敗時回固定的錯誤代號與訊息（spec 的 Example：Error codes）"""

    # spectra-scenario: backend-image-packaging / Report a rule failure as an error code
    # spectra-scenario: backend-image-packaging / Report a rule failure as an error code / Error codes
    def test_report_each_rule_failure_as_an_error_code(self):
        """每種規則失敗都回 ok 為 false、對應的代號與訊息、retryable 為 false；沒有建立打包，也沒有派送 worker"""
        for case in ERROR_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                if case.arrange is not None:
                    case.arrange(backend)
                documents_before = stored_documents(backend)

                result = self.call_packager(backend, case.event)

                self.assertEqual(result, error_result(case.code, case.message))
                self.assertEqual(stored_documents(backend), documents_before)
                # 這些案例事先都沒有放任何打包，所以 packages/ 底下一個東西都不該出現
                self.assertEqual(backend.s3.keys("packages/"), [])
                self.assert_nothing_created(backend)

    # spectra-scenario: backend-image-packaging / Report a rule failure as an error code
    # spectra-scenario: backend-image-packaging / Report a rule failure as an error code / Error codes
    def test_report_invalid_indices_without_touching_s3(self):
        """indices 格式錯誤時回 invalid：先驗證格式，所以連任務服務都沒有呼叫，沒有任何 S3 呼叫"""
        for case_name, indices in INVALID_INDICES_VALUES:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                seed_completed_job(backend)

                result = self.call_packager(backend, request_event(JOB_ID, indices=indices))

                self.assertEqual(result, error_result("invalid", INVALID_INDICES_MESSAGE))
                self.assertEqual(backend.lambda_client.sync_invocations, [])
                self.assertEqual(backend.s3.calls, [])
                self.assert_nothing_created(backend)

    def test_do_not_catch_unexpected_errors(self):
        """get_package 讀打包文件時遇到 S3 的 AccessDenied：不攔截，原樣往外拋，讓這次呼叫以函式錯誤結束"""
        backend = install_backend_fakes(self)
        seed_stored_state(backend)
        backend.s3.fail("get_object", package_state_key(WORKER_PACKAGE_ID), "AccessDenied", 403)

        with self.assertRaises(ClientError) as raised:
            backend.handle_event_at(Entry.PACKAGER, get_event(WORKER_PACKAGE_ID))

        self.assertEqual(raised.exception.response["Error"]["Code"], "AccessDenied")
        self.assertEqual(backend.s3.written_keys(), [])
        self.assertEqual(backend.lambda_client.invocations, [])

    def test_do_not_catch_a_function_error_of_the_job_service(self):
        """request_package 讀任務改經任務服務：任務服務讀任務時遇到 AccessDenied，打包服務不攔截，也不轉成任何錯誤代號

        任務服務自己以函式錯誤結束，打包服務看到的是 workers.ServiceInvocationError（不再是 S3 的 ClientError），
        同樣原樣往外拋，讓這次呼叫以函式錯誤結束；真正的原因仍留在任務服務那一段的呼叫紀錄裡。
        任務服務只被呼叫一次，沒有重試，沒有查快取、建立打包，也沒有派送 worker。
        """
        backend = install_backend_fakes(self)
        seed_stored_state(backend)
        backend.s3.fail("get_object", job_key(JOB_ID), "AccessDenied", 403)

        with self.assertRaises(workers.ServiceInvocationError):
            backend.handle_event_at(Entry.PACKAGER, request_event(JOB_ID))

        sync_calls = backend.lambda_client.sync_invocations
        self.assertEqual([call.function_name for call in sync_calls], [JOB_SERVICE_FUNCTION_NAME])
        self.assertEqual(sync_calls[0].outcome, SYNC_FUNCTION_ERROR)
        self.assertIsInstance(sync_calls[0].error, ClientError)
        self.assertEqual(sync_calls[0].error.response["Error"]["Code"], "AccessDenied")
        self.assertEqual(backend.s3.written_keys(), [])
        self.assertEqual(backend.lambda_client.invocations, [])

    # spectra-scenario: backend-image-packaging / Report a busy job service as a retryable error
    def test_report_a_busy_job_service_as_a_retryable_error(self):
        """任務服務被節流：回 unavailable 與可以重試的 retryable；沒有查快取、沒有建立打包、沒有派送 worker

        回傳值剛好是 {"ok": False, "error": {"code": "unavailable", "message": 忙碌訊息, "retryable": True}}。
        任務服務只被嘗試呼叫一次，被節流所以沒有執行：S3 完全沒有被呼叫（沒讀任務、也沒讀快取索引），
        packages/ 底下沒有任何物件（沒有打包文件、快取索引或 ZIP），也沒有任何 Event 呼叫。
        其他錯誤代號的 retryable 仍是 False：test_report_each_rule_failure_as_an_error_code 與 bad_request 的測試
        都以 error_result 的預設值（retryable 為 False）逐字比對整個回傳值，所以不必在這裡重複。
        """
        backend = install_backend_fakes(self)
        seed_completed_job(backend)
        backend.lambda_client.throttle_next_call(function_name=JOB_SERVICE_FUNCTION_NAME)

        result = self.call_packager(backend, request_event(JOB_ID, indices=[0]))

        self.assertEqual(result, error_result("unavailable", BUSY_MESSAGE, retryable=True))
        sync_calls = backend.lambda_client.sync_invocations
        self.assertEqual([call.function_name for call in sync_calls], [JOB_SERVICE_FUNCTION_NAME])
        self.assertEqual(sync_calls[0].outcome, SYNC_THROTTLED)
        self.assertEqual(sync_calls[0].payload, {"op": "get_packageable", "job_id": JOB_ID})
        self.assertEqual(backend.s3.calls, [])
        self.assertEqual(backend.s3.keys("packages/"), [])
        self.assert_nothing_created(backend)


# 範例表「Unrecognized requests」的全部六列，順序與 spec 相同
UNRECOGNIZED_EVENTS = (
    ("empty_object", {}),
    ("string_instead_of_object", "request_package"),
    ("unknown_op", {"op": "delete_package", "package_id": "p1"}),
    ("request_package_without_job_id", {"op": "request_package"}),
    ("request_package_with_empty_job_id", {"op": "request_package", "job_id": ""}),
    ("get_package_with_numeric_package_id", {"op": "get_package", "package_id": 42}),
)

# 補充的無法辨識請求：事件不是物件、op 缺少、是布林或數字、不是字串，或大小寫不同、識別碼缺少或是 null、數字、清單、空字串，
# 以及帶了另一個操作才需要的識別碼；op 是清單或物件這類不能當字典鍵的值，也要回 bad_request 而不是拋出 TypeError
EXTRA_UNRECOGNIZED_EVENTS = (
    ("null_event", None),
    ("list_event", [{"op": "request_package", "job_id": "abc"}]),
    ("number_event", 42),
    ("null_op", {"op": None, "job_id": "abc"}),
    ("missing_op", {"job_id": "abc"}),
    ("op_in_other_case", {"op": "REQUEST_PACKAGE", "job_id": "abc"}),
    ("list_op", {"op": ["request_package"], "job_id": "abc"}),
    ("object_op", {"op": {"name": "get_package"}, "package_id": "p1"}),
    ("bool_op", {"op": True, "job_id": "abc"}),
    ("number_op", {"op": 1, "job_id": "abc"}),
    ("numeric_job_id", {"op": "request_package", "job_id": 42}),
    ("null_job_id", {"op": "request_package", "job_id": None}),
    ("list_job_id", {"op": "request_package", "job_id": ["abc"]}),
    ("get_package_without_package_id", {"op": "get_package"}),
    ("get_package_with_empty_package_id", {"op": "get_package", "package_id": ""}),
    ("get_package_with_null_package_id", {"op": "get_package", "package_id": None}),
    ("get_package_with_list_package_id", {"op": "get_package", "package_id": ["p1"]}),
    ("get_package_with_job_id_only", {"op": "get_package", "job_id": "abc"}),
    ("request_package_with_package_id_only", {"op": "request_package", "package_id": "p1"}),
)


class UnrecognizedRequestsTest(PackagerServiceTestCase):
    """無法辨識的請求回 bad_request，而且不碰 S3（spec 的 Example：Unrecognized requests）"""

    def assert_bad_request(self, event: Any):
        """檢查這個事件回 bad_request，S3 完全沒有被呼叫、沒有派送函式，已保存的文件也沒有改動"""
        backend = install_backend_fakes(self)
        seed_stored_state(backend)
        documents_before = stored_documents(backend)

        result = self.call_packager(backend, event)

        self.assertEqual(result, error_result("bad_request", BAD_REQUEST_MESSAGE))
        self.assertEqual(backend.s3.calls, [])
        self.assertEqual(backend.lambda_client.invocations, [])
        self.assertEqual(stored_documents(backend), documents_before)

    # spectra-scenario: backend-image-packaging / Reject an unrecognized request
    # spectra-scenario: backend-image-packaging / Reject an unrecognized request / Unrecognized requests
    def test_reject_the_unrecognized_requests_in_the_spec(self):
        """spec 範例表的六種請求都回 bad_request，沒有任何 S3 呼叫，也沒有 Lambda 呼叫"""
        for case_name, event in UNRECOGNIZED_EVENTS:
            with self.subTest(case_name=case_name):
                self.assert_bad_request(event)

    # spectra-scenario: backend-image-packaging / Reject an unrecognized request
    # spectra-scenario: backend-image-packaging / Reject an unrecognized request / Unrecognized requests
    def test_reject_other_malformed_requests(self):
        """補充的格式錯誤請求（不是物件、op 或識別碼的型別與內容不對）一律回 bad_request，不拋出例外"""
        for case_name, event in EXTRA_UNRECOGNIZED_EVENTS:
            with self.subTest(case_name=case_name):
                self.assert_bad_request(event)


# 忽略 worker 事件時印出的那一行紀錄，event 欄位的固定值
IGNORED_LOG_EVENT = "worker_event_ignored"

# 範例表「Ignored worker events」中打包服務的三列，順序與 spec 相同；
# 每一列是子測試名稱、交給入口的事件，以及預期紀錄裡 event 以外的欄位，
# 打包服務只執行 package，所以 accepted_types 都是 ["package"]
IGNORED_WORKER_EVENTS = (
    (
        "unknown_type",
        {"_async_worker": True, "_worker_type": "thumbnail", "job_id": "abc"},
        {"reason": "not_accepted", "worker_type": "thumbnail", "accepted_types": ["package"], "job_id": "abc"},
    ),
    (
        "photos_type",
        {"_async_worker": True, "_worker_type": "photos", "job_id": "abc", "blog_url": "https://blog.naver.com/a/1"},
        {"reason": "not_accepted", "worker_type": "photos", "accepted_types": ["package"], "job_id": "abc"},
    ),
    (
        "no_type",
        {"_async_worker": True, "job_id": "abc", "blog_url": "https://blog.naver.com/a/1"},
        {"reason": "not_accepted", "worker_type": "photos", "accepted_types": ["package"], "job_id": "abc"},
    ),
)

# 補充的忽略事件：事件裡 _async_worker 的五種值（True、False、None、0、空字串）搭配沒有 job_id 的 thumbnail 類型，
# 加上類型是清單（invalid_type）、_async_worker 是 False 又沒帶類型（當成 photos）的事件；
# 每一列是子測試名稱、交給入口的事件與預期紀錄裡 event 以外的欄位，預期紀錄一律明確寫出，不從事件反推
EXTRA_IGNORED_WORKER_EVENTS = (
    *(
        (
            f"thumbnail_with_async_worker_{async_worker!r}",
            {"_async_worker": async_worker, "_worker_type": "thumbnail"},
            {"reason": "not_accepted", "worker_type": "thumbnail", "accepted_types": ["package"]},
        )
        for async_worker in (True, False, None, 0, "")
    ),
    (
        "list_type_with_ids",
        {"_async_worker": True, "_worker_type": ["package"], "package_id": "p1", "job_id": "abc"},
        {
            "reason": "invalid_type",
            "worker_type": None,
            "accepted_types": ["package"],
            "job_id": "abc",
            "package_id": "p1",
        },
    ),
    (
        "async_worker_false_with_op",
        {"_async_worker": False, "op": "request_package", "job_id": JOB_ID},
        {"reason": "not_accepted", "worker_type": "photos", "accepted_types": ["package"], "job_id": "abc"},
    ),
)


def ignored_worker_event_logs(output: str) -> list[dict[str, Any]]:
    """從擷取到的標準輸出文字裡，挑出所有 worker_event_ignored 紀錄，解析成 dict 後依印出的順序回傳"""
    return [json.loads(line) for line in event_json_lines(output, IGNORED_LOG_EVENT)]


class WorkerEventsTest(PackagerServiceTestCase):
    """背景 worker 事件：打包服務只執行 package worker，其他一律忽略並印出一行 worker_event_ignored 紀錄"""

    def assert_event_ignored(self, backend: Backend, event: Any, logged_fields: dict[str, Any]):
        """檢查入口回傳 None 並印出剛好一行紀錄

        回傳 None 之外，沒有 S3 呼叫、沒有函式呼叫、沒有擷取、沒有圖片請求，已保存的文件也沒有改動。
        標準輸出裡只有一行 worker_event_ignored 紀錄，整個內容等於 event 欄位加上 logged_fields，
        所以紀錄多出任何欄位（例如把 blog_url 也記進去）、少一個欄位，或是印了零行、兩行，都會失敗。

        Args:
            backend (Backend): 已接上替身的後端
            event (Any): 交給打包服務入口的事件
            logged_fields (dict[str, Any]): 預期紀錄裡 event 以外的欄位，對應 spec 範例表的最後一欄
        """
        documents_before = stored_documents(backend)

        with contextlib.redirect_stdout(io.StringIO()) as output:
            result = backend.handle_event_at(Entry.PACKAGER, event)

        self.assertIsNone(result)
        self.assertEqual(backend.s3.calls, [])
        self.assertEqual(backend.lambda_client.invocations, [])
        self.assertEqual(backend.extraction.calls, [])
        self.assertEqual(backend.images.requested_urls, [])
        self.assertEqual(stored_documents(backend), documents_before)
        self.assertEqual(ignored_worker_event_logs(output.getvalue()), [{"event": IGNORED_LOG_EVENT, **logged_fields}])

    # spectra-scenario: backend-image-packaging / Ignore a worker event that the entry does not run
    # spectra-scenario: backend-image-packaging / Ignore a worker event that the entry does not run / Ignored worker events
    def test_ignore_worker_events_that_the_packaging_service_does_not_run(self):
        """不是 package 的 worker 事件（不認得的類型、photos、沒帶類型）都被忽略並各印一行紀錄，同一個行程已載入擷取 worker 也一樣"""
        for case_name, event, logged_fields in IGNORED_WORKER_EVENTS:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                seed_stored_state(backend)

                self.assert_event_ignored(backend, event, logged_fields)

    # spectra-scenario: backend-image-packaging / Ignore a worker event that the entry does not run
    # spectra-scenario: backend-image-packaging / Ignore a worker event that the entry does not run / Ignored worker events
    def test_any_async_worker_value_marks_a_worker_event(self):
        """事件只要含 _async_worker 這個鍵就是 worker 事件，不管值是什麼；類型不是字串時也只是被忽略並印出紀錄，不拋錯

        這樣的事件即使同時帶了 op 與識別碼，也不會被當成內部請求。類型是清單的那一筆，紀錄的原因是 invalid_type，
        worker_type 是 null；其餘都是 not_accepted。
        """
        for case_name, event, logged_fields in EXTRA_IGNORED_WORKER_EVENTS:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                seed_stored_state(backend)

                self.assert_event_ignored(backend, event, logged_fields)

    # spectra-scenario: backend-image-packaging / Package worker triggered by async invoke
    def test_run_the_package_worker_from_a_worker_event(self):
        """直接送 package worker 事件給 processing 的打包：依事件的 job_id 與 indices 只打包第一張與第三張"""
        backend = install_backend_fakes(self)
        backend.s3.seed_json(job_key(JOB_ID), completed_job_document())
        processing = package_document(WORKER_PACKAGE_ID, JOB_ID, [0, 2], "processing", None)
        backend.s3.seed_json(package_state_key(WORKER_PACKAGE_ID), processing)
        serve_images(backend)
        self.clock.set(WORKER_TIME)

        with contextlib.redirect_stdout(io.StringIO()) as output:
            result = backend.handle_event_at(Entry.PACKAGER, worker_event(WORKER_PACKAGE_ID, JOB_ID, [0, 2]))

        self.assertIsNone(result)
        # 入口執行了 package worker，沒有忽略這個事件，所以標準輸出裡沒有 worker_event_ignored 紀錄
        self.assertEqual(ignored_worker_event_logs(output.getvalue()), [])
        self.assertEqual(sorted(backend.images.requested_urls), sorted([IMAGE_URLS[0], IMAGE_URLS[2]]))
        document = backend.s3.read_json(package_state_key(WORKER_PACKAGE_ID))
        self.assertEqual(document["status"], "completed")
        self.assertEqual(document["updated_at"], WORKER_TIME)
        self.assertEqual(document["result"]["file_count"], 2)
        entries = read_zip_entries(backend, WORKER_PACKAGE_ID)
        self.assertEqual(entries, [("a.jpg", b"image-a"), ("c.jpg", b"image-c")])
        # 打包 worker 在打包服務裡執行，沒有再派送任何函式
        self.assertEqual(backend.lambda_client.invocations, [])

    # spectra-scenario: backend-image-packaging / Package worker triggered by async invoke
    def test_complete_the_package_from_the_dispatched_worker_event(self):
        """打包服務自己派送的 worker 事件再交給打包服務的入口：打包離開 processing，get_package 回 completed"""
        backend = install_backend_fakes(self)
        backend.s3.seed_json(job_key(JOB_ID), completed_job_document())
        serve_images(backend)
        requested = self.call_packager(backend, request_event(JOB_ID))
        package_id = requested["package"]["package_id"]
        dispatched = backend.lambda_client.invocations
        self.assertEqual(len(dispatched), 1)
        self.clock.set(WORKER_TIME)

        result = backend.handle_event_at(Entry.PACKAGER, dispatched[0].payload)

        self.assertIsNone(result)
        queried = self.call_packager(backend, get_event(package_id))
        download_url = queried["package"]["download_url"]
        expected_package = package_fields(
            package_id,
            "completed",
            download_url=download_url,
            file_count=len(IMAGE_URLS),
            file_size=len(backend.s3.read_bytes(package_zip_key(package_id))),
        )
        self.assertEqual(queried, {"ok": True, "package": expected_package})
        self.assertIn(package_zip_key(package_id), download_url)
        self.assertEqual(len(backend.lambda_client.invocations), 1)


class EntrySelectionTest(unittest.TestCase):
    """流程測試的指定入口方法：只認得三個明確的入口（photo、packager、job_service），其他值一律拋錯"""

    def test_reject_an_unknown_entry(self):
        """不認得的入口名稱拋出 ValueError，不會默默選一個入口；訊息列出可用的三個值"""
        backend = install_backend_fakes(self)

        for entry in ("packaging", "PHOTO", "", None, 1):
            with self.subTest(entry=entry):
                with self.assertRaises(ValueError) as raised:
                    backend.handle_event_at(entry, {})

                self.assertIn("photo", str(raised.exception))
                self.assertIn("packager", str(raised.exception))
                self.assertIn("job_service", str(raised.exception))
        self.assertEqual(backend.s3.calls, [])


if __name__ == "__main__":
    unittest.main()
