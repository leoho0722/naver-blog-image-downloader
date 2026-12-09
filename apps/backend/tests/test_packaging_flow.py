"""Python 圖片打包流程測試：只經由 Lambda 入口驗證 spec backend-image-packaging。

涵蓋五段流程：
- 打包請求：新打包先寫入打包文件與快取索引，再派送 package worker，並回 HTTP 202
- 快取查詢：已完成且 ZIP 還在的打包直接回 HTTP 200，其餘狀況都當成沒有快取，改建立新打包
- 請求檢查：缺少 job_id、任務不存在、indices 格式錯誤的請求，不會建立任何打包
- 狀態查詢：回報處理中、已完成、已失敗、不存在與缺少 package_id 五種情況
- 打包 worker：下載圖片、組成 ZIP、先上傳 ZIP 再標成 completed，失敗時記下原因，並把執行 log 存在 jobs/ 底下

S3、Lambda 與圖片下載都是記憶體替身，不會連到真正的 AWS，也不會連到 Naver。
"""

import io
import unittest
import uuid
import zipfile
from collections.abc import Callable
from dataclasses import dataclass
from typing import Any

from botocore.exceptions import ClientError
from flow_fakes import INVOKED_FUNCTION_ARN, S3Call, expected_bucket_name, freeze_time, response_body
from flow_wiring import Backend, install_backend_fakes

# 事先保存的一般任務 ID（spec 範例使用 abc）
JOB_ID = "abc"
# 不存在的任務 ID：S3 裡沒有這個任務的文件
MISSING_JOB_ID = "missing-job"
# 不存在的打包 ID：S3 裡沒有這個打包的文件
MISSING_PACKAGE_ID = "missing-package"
# 事先直接放進 S3 的打包 ID，用來表示「S3 裡已經有其他打包」
STORED_PACKAGE_ID = "stored-package"
# 上面那個打包的快取鍵，格式與後端產生的相同（16 個小寫十六進位字元）
STORED_CACHE_KEY = "0123456789abcdef"
# 事先保存的任務所屬的部落格文章網址
BLOG_URL = "https://blog.naver.com/user/1"
# 事先保存的任務建立的時間（UTC 秒）
JOB_CREATED_AT = 1_699_999_000
# 送出請求時固定的時間（UTC 秒），打包文件的 created_at 應該等於它
SUBMIT_TIME = 1_700_000_000
# 已完成任務保存的三個圖片網址
IMAGE_URLS = [
    "https://postfiles.pstatic.net/blog/1.jpg?type=w3840",
    "https://postfiles.pstatic.net/blog/2.jpg?type=w3840",
    "https://postfiles.pstatic.net/blog/3.jpg?type=w3840",
]
# 已完成任務保存的擷取結果
COMPLETED_JOB_RESULT = {
    "total_images": 3,
    "successful_downloads": 3,
    "failure_downloads": 0,
    "image_urls": IMAGE_URLS,
    "errors": [],
    "elapsed_time": 0.5,
}
# 已完成打包保存的檔案數
COMPLETED_FILE_COUNT = 2
# 已完成打包保存的 ZIP 大小（位元組）
COMPLETED_FILE_SIZE = 1234
# 打包文件裡舊的下載網址：後端每次都要重新簽發網址，所以回應裡的網址不能等於它
STALE_DOWNLOAD_URL = "https://stale.example/old-download"
# 已完成打包保存的結果
COMPLETED_PACKAGE_RESULT = {
    "file_count": COMPLETED_FILE_COUNT,
    "file_size": COMPLETED_FILE_SIZE,
    "download_url": STALE_DOWNLOAD_URL,
}
# 沒有保存檔案數與 ZIP 大小的已完成打包結果
COUNTLESS_PACKAGE_RESULT = {"download_url": STALE_DOWNLOAD_URL}
# 放進 S3 當作 ZIP 的內容；入口只檢查 ZIP 存不存在，所以內容隨意
ZIP_BYTES = b"zip"
# 失敗的打包保存的錯誤訊息
PACKAGE_FAILURE_MESSAGE = "所有圖片下載失敗"
# 結果沒有 error 欄位的失敗打包，狀態查詢回的預設錯誤訊息
DEFAULT_FAILURE_MESSAGE = "打包失敗"
# 預先簽名下載網址的有效秒數
DOWNLOAD_URL_SECONDS = 3600
# indices 格式錯誤時回給使用者的錯誤訊息
INVALID_INDICES_MESSAGE = "照片選擇格式錯誤，請重新選擇照片後再試一次。"
# 打包 worker 執行時固定的時間（UTC 秒），打包文件的 updated_at 應該等於它，並且和 created_at 不同
WORKER_TIME = 1_700_000_100
# 直接送 worker 事件的測試所使用的打包 ID：事先在 S3 放好它的 processing 打包文件
WORKER_PACKAGE_ID = "worker-package"
# 打包文件已經不存在的打包 ID：直接送 worker 事件時，S3 沒有這個打包的文件
GONE_PACKAGE_ID = "gone-package"
# 打包 worker 測試用的三個圖片網址，檔名明確
PACKAGE_IMAGE_URLS = [
    "https://postfiles.pstatic.net/blog/a.jpg?type=w3840",
    "https://postfiles.pstatic.net/blog/b.jpg?type=w3840",
    "https://postfiles.pstatic.net/blog/c.jpg?type=w3840",
]
# 上面三個網址各自回傳的圖片內容，彼此不同
PACKAGE_IMAGE_CONTENTS = [b"image-a", b"image-b", b"image-c"]
# 上面三張圖片在 ZIP 裡應該有的檔名
PACKAGE_ENTRY_NAMES = ["a.jpg", "b.jpg", "c.jpg"]
# 原始任務不存在或沒有保存結果時，打包失敗保存的錯誤訊息
JOB_UNAVAILABLE_ERROR = "原始任務不存在或無結果"
# 套用 indices 之後沒有任何圖片可打包時，打包失敗保存的錯誤訊息
NO_IMAGES_ERROR = "沒有可打包的圖片"
# 所有圖片都下載失敗時，打包失敗保存的錯誤訊息
ALL_DOWNLOADS_FAILED_ERROR = "所有圖片下載失敗"


def job_results_key(job_id: str) -> str:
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


def package_log_key(package_id: str) -> str:
    """回傳打包 worker 執行 log 在 S3 的位置（沿用任務的 jobs/ 前綴，而不是 packages/）"""
    return f"jobs/{package_id}/{package_id}_logs.json"


def package_request_body(job_id: str, indices: Any = None) -> dict:
    """組出打包請求的 body；indices 是 None 時不帶這個欄位，代表打包全部照片"""
    body = {"action": "package", "job_id": job_id}
    if indices is not None:
        body["indices"] = indices
    return body


def package_status_body(package_id: str) -> dict:
    """組出查詢打包狀態請求的 body"""
    return {"action": "package_status", "package_id": package_id}


def worker_payload(package_id: str, indices: list[int] | None, job_id: str = JOB_ID) -> dict:
    """組出 package worker 的 Lambda 事件：新打包請求派送時的 payload，也是直接送 worker 事件時的內容"""
    return {
        "_async_worker": True,
        "_worker_type": "package",
        "package_id": package_id,
        "job_id": job_id,
        "indices": indices,
    }


def completed_package_body(
    package_id: str,
    download_url: str,
    file_count: int = COMPLETED_FILE_COUNT,
    file_size: int = COMPLETED_FILE_SIZE,
) -> dict:
    """組出已完成打包的回應 body（快取命中與狀態查詢的回應格式相同）"""
    return {
        "package_id": package_id,
        "status": "completed",
        "download_url": download_url,
        "file_count": file_count,
        "file_size": file_size,
    }


def build_job_result(image_urls: list[str]) -> dict:
    """組出已完成任務保存的擷取結果，圖片網址就是 image_urls"""
    return {
        "total_images": len(image_urls),
        "successful_downloads": len(image_urls),
        "failure_downloads": 0,
        "image_urls": image_urls,
        "errors": [],
        "elapsed_time": 0.5,
    }


def build_job_document(
    job_id: str,
    status: str = "completed",
    result: dict | None = COMPLETED_JOB_RESULT,
) -> dict:
    """組出事先放進 S3 的一般任務文件（沒有 parser 欄位）；沒指定時是已完成、帶三個圖片網址的任務"""
    return {
        "job_id": job_id,
        "status": status,
        "blog_url": BLOG_URL,
        "result": result,
        "created_at": JOB_CREATED_AT,
    }


def build_package_document(
    package_id: str,
    job_id: str,
    indices: list[int] | None,
    cache_key: str,
    status: str = "processing",
    result: dict | None = None,
) -> dict:
    """組出打包文件：預設是剛建立、還在處理中的樣子，created_at 是固定的送出時間"""
    return {
        "package_id": package_id,
        "status": status,
        "job_id": job_id,
        "indices": indices,
        "cache_key": cache_key,
        "result": result,
        "created_at": SUBMIT_TIME,
    }


def build_finished_package_document(
    package_id: str,
    job_id: str,
    indices: list[int] | None,
    cache_key: str,
    status: str,
    result: dict,
) -> dict:
    """組出 worker 處理完之後的打包文件：和剛建立時相比，多了 worker 執行時的 updated_at"""
    document = build_package_document(package_id, job_id, indices, cache_key, status, result)
    document["updated_at"] = WORKER_TIME
    return document


def seed_completed_job(backend: Backend, job_id: str = JOB_ID):
    """事先在 S3 放入一個已完成的一般任務"""
    backend.s3.seed_json(job_results_key(job_id), build_job_document(job_id))


def seed_job(backend: Backend, job_id: str, status: str, result: dict | None):
    """事先在 S3 放入一個指定狀態與結果的一般任務"""
    backend.s3.seed_json(job_results_key(job_id), build_job_document(job_id, status, result))


def seed_job_with_images(backend: Backend, image_urls: list[str], job_id: str = JOB_ID):
    """事先在 S3 放入一個已完成的一般任務，它保存的圖片網址就是 image_urls"""
    seed_job(backend, job_id, "completed", build_job_result(image_urls))


def serve_images(backend: Backend, image_urls: list[str], contents: list[bytes]):
    """安排圖片下載替身：每個網址回傳對應的內容，沒有列出的網址一律回 404"""
    for image_url, content in zip(image_urls, contents, strict=True):
        backend.images.serve(image_url, content)


def read_zip_entries(backend: Backend, package_id: str) -> list[tuple[str, bytes]]:
    """讀出 S3 上打包 ZIP 的內容：依 ZIP 內的順序列出（檔名, 檔案位元組）"""
    with zipfile.ZipFile(io.BytesIO(backend.s3.read_bytes(package_zip_key(package_id)))) as archive:
        return [(name, archive.read(name)) for name in archive.namelist()]


def store_package_state(backend: Backend, package_id: str, status: str, result: dict | None):
    """把已存在的打包文件改成指定的狀態與結果，其他欄位保持原樣"""
    key = package_state_key(package_id)
    document = backend.s3.read_json(key)
    document["status"] = status
    document["result"] = result
    backend.s3.seed_json(key, document)


def complete_package(backend: Backend, package_id: str, result: dict):
    """把打包文件改成 completed 並放入 ZIP，模擬 worker 完成打包後的 S3 狀態"""
    store_package_state(backend, package_id, "completed", result)
    backend.s3.seed_bytes(package_zip_key(package_id), ZIP_BYTES)


def stored_json_documents(backend: Backend) -> dict[str, Any]:
    """讀出 S3 目前所有 JSON 文件（key 對應內容），用來比較某個請求前後有沒有改動任何文件"""
    return {key: backend.s3.read_json(key) for key in backend.s3.keys() if key.endswith(".json")}


def calls_since(backend: Backend, start: int, operation: str) -> list[S3Call]:
    """列出第 start 次之後（含）的 S3 呼叫裡，屬於指定方法的那幾次，用來只看某一個請求造成的呼叫"""
    return [call for call in backend.s3.calls[start:] if call.operation == operation]


def delete_cache_index(backend: Backend, package_id: str, cache_key: str):
    """範例表第 1 列：快取索引不存在（NoSuchKey）"""
    backend.s3.delete(cache_index_key(cache_key))


def deny_cache_index_read(backend: Backend, package_id: str, cache_key: str):
    """範例表第 2 列：讀取快取索引失敗，得到 AccessDenied"""
    backend.s3.fail("get_object", cache_index_key(cache_key), "AccessDenied", 403)


def delete_package_state(backend: Backend, package_id: str, cache_key: str):
    """範例表第 3 列：快取索引存在，但它指向的打包文件不存在（NoSuchKey）"""
    backend.s3.delete(package_state_key(package_id))


def keep_package_processing(backend: Backend, package_id: str, cache_key: str):
    """範例表第 4 列：打包文件存在而且還是 processing，什麼都不用改"""


def mark_package_failed(backend: Backend, package_id: str, cache_key: str):
    """範例表第 5 列：打包文件存在，狀態是 failed"""
    store_package_state(backend, package_id, "failed", {"error": PACKAGE_FAILURE_MESSAGE})


def mark_completed_without_zip(backend: Backend, package_id: str, cache_key: str):
    """範例表第 6 列：打包文件是 completed，但 ZIP 已被 lifecycle 規則刪除（檢查 ZIP 得到 404）"""
    store_package_state(backend, package_id, "completed", COMPLETED_PACKAGE_RESULT)
    backend.s3.delete(package_zip_key(package_id))


def mark_completed_with_denied_zip_check(backend: Backend, package_id: str, cache_key: str):
    """範例表第 7 列：打包文件是 completed 而且 ZIP 存在，但檢查 ZIP 時權限被拒（HeadObject 回 403）"""
    complete_package(backend, package_id, COMPLETED_PACKAGE_RESULT)
    # HeadObject 的錯誤回應沒有內容，botocore 只能以狀態碼 "403" 當錯誤碼，不會是 AccessDenied
    backend.s3.fail("head_object", package_zip_key(package_id), "403", 403)


@dataclass(frozen=True)
class NoMatchCase:
    """範例表「cache states without a match」的一列：第一次請求之後怎麼改動 S3，以及再送一次時後端會讀哪些東西"""

    # 子測試名稱
    name: str
    # 準備函式：參數依序是後端、第一次請求建立的 package_id、cache key；負責把 S3 改成這一列描述的狀態
    prepare: Callable[[Backend, str, str], None]
    # 再送一次請求時，後端是否讀了第一次建立的打包文件
    reads_package_state: bool
    # 再送一次請求時，後端是否檢查了 ZIP 存不存在
    checks_zip: bool


# 範例表「cache states without a match」的全部七列
NO_MATCH_CASES = (
    NoMatchCase(
        name="cache_index_missing",
        prepare=delete_cache_index,
        reads_package_state=False,
        checks_zip=False,
    ),
    NoMatchCase(
        name="cache_index_access_denied",
        prepare=deny_cache_index_read,
        reads_package_state=False,
        checks_zip=False,
    ),
    NoMatchCase(
        name="package_state_missing",
        prepare=delete_package_state,
        reads_package_state=True,
        checks_zip=False,
    ),
    NoMatchCase(
        name="package_processing",
        prepare=keep_package_processing,
        reads_package_state=True,
        checks_zip=False,
    ),
    NoMatchCase(
        name="package_failed",
        prepare=mark_package_failed,
        reads_package_state=True,
        checks_zip=False,
    ),
    NoMatchCase(
        name="completed_zip_deleted",
        prepare=mark_completed_without_zip,
        reads_package_state=True,
        checks_zip=True,
    ),
    NoMatchCase(
        name="completed_zip_check_access_denied",
        prepare=mark_completed_with_denied_zip_check,
        reads_package_state=True,
        checks_zip=True,
    ),
)


@dataclass(frozen=True)
class UnpackableJobCase:
    """範例表「failure reasons」的一列：任務文件的狀態、打包請求的 indices，以及打包文件應該保存的錯誤訊息"""

    # 子測試名稱
    name: str
    # 任務文件保存的圖片網址；None 代表任務文件不存在
    image_urls: list[str] | None
    # 打包請求的 indices
    indices: list[int] | None
    # 打包文件應該保存的錯誤訊息
    error: str


# 範例表「failure reasons」的全部三列
UNPACKABLE_JOB_CASES = (
    UnpackableJobCase(
        name="job_document_missing",
        image_urls=None,
        indices=None,
        error=JOB_UNAVAILABLE_ERROR,
    ),
    UnpackableJobCase(
        name="empty_indices",
        image_urls=PACKAGE_IMAGE_URLS[:2],
        indices=[],
        error=NO_IMAGES_ERROR,
    ),
    UnpackableJobCase(
        name="indices_out_of_range",
        image_urls=PACKAGE_IMAGE_URLS[:2],
        indices=[5, -1],
        error=NO_IMAGES_ERROR,
    ),
)


@dataclass(frozen=True)
class ZipNameCase:
    """範例表「regular-job ZIP entry names」的一列：圖片網址、它回傳的內容，以及 ZIP 裡應該有的檔名"""

    # 圖片網址
    image_url: str
    # 這個網址回傳的圖片內容
    content: bytes
    # 這張圖片在 ZIP 裡應該有的檔名
    entry_name: str


# 範例表「regular-job ZIP entry names」的全部三列：依序是百分比編碼的韓文檔名、沒有副檔名但網址帶 .png、完全沒有副檔名
ZIP_NAME_CASES = (
    ZipNameCase(
        image_url="https://blogfiles.pstatic.net/a/%ED%95%9C%EA%B8%80.jpg?type=w3840",
        content=b"korean-photo",
        entry_name="한글.jpg",
    ),
    ZipNameCase(
        image_url="https://blogfiles.pstatic.net/a/photo?type=w3840&ext=.png",
        content=b"png-photo",
        entry_name="2.png",
    ),
    ZipNameCase(
        image_url="https://blogfiles.pstatic.net/a/noext?type=w3840",
        content=b"noext-photo",
        entry_name="3.jpg",
    ),
)


class PackagingFlowTestCase(unittest.TestCase):
    """打包流程測試共用的準備與檢查：固定時間、檢查 bucket、送出打包請求、檢查預先簽名網址的呼叫"""

    def setUp(self):
        """固定時間在送出請求的時間，打包文件的 created_at 才有確定的值；需要調整時用 self.clock"""
        self.clock = freeze_time(self, SUBMIT_TIME)

    def assert_single_bucket(self, backend: Backend):
        """檢查所有 S3 呼叫用的都是同一個 bucket，而且符合 S3_BUCKET_NAME 的預設規則"""
        self.assertEqual(backend.s3.buckets_used(), {expected_bucket_name()})

    def submit_package(self, backend: Backend, indices: list[int] | None = None) -> tuple[str, str]:
        """送出打包請求並確認回 HTTP 202，回傳新打包的 package_id 與 cache key

        cache key 不在測試裡重算，一律從後端寫入的打包文件讀出。
        """
        response = backend.request(package_request_body(JOB_ID, indices))
        self.assertEqual(response["statusCode"], 202)
        package_id = response_body(response)["package_id"]
        cache_key = backend.s3.read_json(package_state_key(package_id))["cache_key"]
        return package_id, cache_key

    def assert_presigned_zip_call(self, call: S3Call, package_id: str):
        """檢查一次預先簽名呼叫：替這個打包的 ZIP 簽發有效 3600 秒的 GET 網址"""
        self.assertEqual(call.params["ClientMethod"], "get_object")
        self.assertEqual(call.params["Bucket"], expected_bucket_name())
        self.assertEqual(call.params["Key"], package_zip_key(package_id))
        self.assertEqual(call.params["ExpiresIn"], DOWNLOAD_URL_SECONDS)

    def assert_no_s3_changes(self, backend: Backend, writes_before: list[str], documents_before: dict[str, Any]):
        """檢查請求沒有寫入任何 S3 物件，也沒有改動任何 JSON 文件"""
        self.assertEqual(backend.s3.written_keys(), writes_before)
        self.assertEqual(stored_json_documents(backend), documents_before)


class PackagingRequestFlowTest(PackagingFlowTestCase):
    """經由 Lambda 入口驗證打包請求、快取查詢、請求檢查與打包狀態查詢"""

    def assert_new_package(self, backend: Backend, response: dict, indices: list[int] | None):
        """檢查一次「建立新打包」的全部對外結果

        包含回應、兩份 S3 文件（打包文件與快取索引）、兩份文件都先寫入才派送，以及派送的 Lambda 呼叫。
        """
        self.assertEqual(response["statusCode"], 202)
        body = response_body(response)
        package_id = body["package_id"]
        self.assertEqual(str(uuid.UUID(package_id)), package_id)
        self.assertEqual(body, {"package_id": package_id, "status": "processing"})

        state_key = package_state_key(package_id)
        document = backend.s3.read_json(state_key)
        cache_key = document["cache_key"]
        self.assertRegex(cache_key, r"\A[0-9a-f]{16}\Z")
        self.assertEqual(document, build_package_document(package_id, JOB_ID, indices, cache_key))
        index_key = cache_index_key(cache_key)
        self.assertEqual(backend.s3.read_json(index_key), {"package_id": package_id})
        # S3 裡只有任務文件、打包文件與快取索引，沒有 ZIP
        self.assertEqual(backend.s3.keys(), sorted([job_results_key(JOB_ID), state_key, index_key]))
        self.assertEqual(sorted(backend.s3.written_keys()), sorted([state_key, index_key]))
        writes = backend.s3.calls_to("put_object")
        self.assertEqual(len(writes), 2)
        for write in writes:
            self.assertEqual(write.params["ContentType"], "application/json")

        invocations = backend.lambda_client.invocations
        self.assertEqual(len(invocations), 1)
        invocation = invocations[0]
        self.assertEqual(invocation.function_name, INVOKED_FUNCTION_ARN)
        self.assertEqual(invocation.invocation_type, "Event")
        self.assertEqual(invocation.payload, worker_payload(package_id, indices))
        # 兩份文件都要先寫入，worker 才被派送
        for write in writes:
            self.assertLess(write.sequence, invocation.sequence)
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Create a new package job
    # spectra-scenario: backend-image-packaging / Dispatch the package worker from a new package request
    def test_create_package_for_selected_indices(self):
        """已完成的任務選擇照片 [0, 2] 打包：回 HTTP 202，兩份文件先寫入，再派送帶著 indices 的 package worker"""
        backend = install_backend_fakes(self)
        seed_completed_job(backend)

        response = backend.request(package_request_body(JOB_ID, [0, 2]))

        self.assert_new_package(backend, response, [0, 2])

    # spectra-scenario: backend-image-packaging / Create a new package job
    # spectra-scenario: backend-image-packaging / Dispatch the package worker from a new package request
    def test_create_package_for_all_images(self):
        """沒有帶 indices 代表打包全部照片：打包文件與 worker payload 的 indices 都是 None"""
        backend = install_backend_fakes(self)
        seed_completed_job(backend)

        response = backend.request(package_request_body(JOB_ID))

        self.assert_new_package(backend, response, None)

    # spectra-scenario: backend-image-packaging / Ignore an unknown worker type
    def test_ignore_unknown_worker_type(self):
        """不認得的 worker 類型整個被忽略：回傳 None、不拋錯、不碰 S3、不派送函式；_async_worker 的值是什麼都一樣"""
        for async_worker in (True, False):
            with self.subTest(async_worker=async_worker):
                backend = install_backend_fakes(self)
                seed_completed_job(backend)
                package_key = package_state_key(STORED_PACKAGE_ID)
                stored_package = build_package_document(STORED_PACKAGE_ID, JOB_ID, [0], STORED_CACHE_KEY)
                backend.s3.seed_json(package_key, stored_package)
                event = {"_async_worker": async_worker, "_worker_type": "thumbnail", "job_id": JOB_ID}

                result = backend.handle_event(event)

                self.assertIsNone(result)
                self.assertEqual(backend.s3.calls, [])
                self.assertEqual(backend.lambda_client.invocations, [])
                self.assertEqual(backend.s3.read_json(package_key), stored_package)
                self.assertEqual(backend.s3.read_json(job_results_key(JOB_ID)), build_job_document(JOB_ID))

    # spectra-scenario: backend-image-packaging / Reuse existing completed package
    # spectra-scenario: backend-image-packaging / Find package by cache key
    # spectra-scenario: backend-image-packaging / Generate pre-signed download URL
    def test_reuse_existing_completed_package(self):
        """相同任務與照片的打包已完成且 ZIP 還在：回 HTTP 200 與每次新簽發的下載網址，不派送 worker"""
        backend = install_backend_fakes(self)
        seed_completed_job(backend)
        package_id, _ = self.submit_package(backend, [0, 2])
        complete_package(backend, package_id, COMPLETED_PACKAGE_RESULT)
        zip_key = package_zip_key(package_id)
        documents_before = stored_json_documents(backend)
        writes_before = backend.s3.written_keys()
        calls_before = len(backend.s3.calls)

        # 第一次命中時把同樣的照片換了順序，仍然要命中同一個打包
        first_response = backend.request(package_request_body(JOB_ID, [2, 0]))

        self.assertEqual(first_response["statusCode"], 200)
        first_body = response_body(first_response)
        first_url = first_body["download_url"]
        self.assertEqual(first_body, completed_package_body(package_id, first_url))
        self.assertNotEqual(first_url, STALE_DOWNLOAD_URL)
        self.assertIn(zip_key, first_url)
        self.assertEqual([call.key for call in calls_since(backend, calls_before, "head_object")], [zip_key])
        first_signed = calls_since(backend, calls_before, "generate_presigned_url")
        self.assertEqual(len(first_signed), 1)
        self.assert_presigned_zip_call(first_signed[0], package_id)

        second_response = backend.request(package_request_body(JOB_ID, [0, 2]))

        self.assertEqual(second_response["statusCode"], 200)
        second_body = response_body(second_response)
        second_url = second_body["download_url"]
        self.assertEqual(second_body, completed_package_body(package_id, second_url))
        self.assertNotIn(second_url, (STALE_DOWNLOAD_URL, first_url))
        all_signed = calls_since(backend, calls_before, "generate_presigned_url")
        self.assertEqual(len(all_signed), 2)
        self.assert_presigned_zip_call(all_signed[1], package_id)
        # 命中快取時不派送 worker，也不寫入任何 S3 物件
        self.assertEqual(len(backend.lambda_client.invocations), 1)
        self.assert_no_s3_changes(backend, writes_before, documents_before)
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Reuse existing completed package
    def test_reuse_completed_package_without_counts(self):
        """已完成打包的結果沒有 file_count 與 file_size：快取命中的回應把兩者都填 0"""
        backend = install_backend_fakes(self)
        seed_completed_job(backend)
        package_id, _ = self.submit_package(backend, [0, 2])
        complete_package(backend, package_id, COUNTLESS_PACKAGE_RESULT)

        response = backend.request(package_request_body(JOB_ID, [0, 2]))

        self.assertEqual(response["statusCode"], 200)
        body = response_body(response)
        self.assertEqual(body, completed_package_body(package_id, body["download_url"], 0, 0))
        self.assertEqual(len(backend.lambda_client.invocations), 1)
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Cache key with all images (no indices)
    def test_reuse_completed_package_for_all_images(self):
        """沒有帶 indices 的請求有自己的快取鍵：命中的是「全部照片」的打包，而不是選了 [0, 2] 的那個"""
        backend = install_backend_fakes(self)
        seed_completed_job(backend)
        selected_id, selected_key = self.submit_package(backend, [0, 2])
        all_id, all_key = self.submit_package(backend)
        self.assertNotEqual(all_key, selected_key)
        self.assertIsNone(backend.s3.read_json(package_state_key(all_id))["indices"])
        self.assertEqual(backend.s3.read_json(cache_index_key(selected_key)), {"package_id": selected_id})
        self.assertEqual(backend.s3.read_json(cache_index_key(all_key)), {"package_id": all_id})
        complete_package(backend, all_id, COMPLETED_PACKAGE_RESULT)

        response = backend.request(package_request_body(JOB_ID))

        self.assertEqual(response["statusCode"], 200)
        body = response_body(response)
        self.assertEqual(body, completed_package_body(all_id, body["download_url"]))
        # 只有前面兩次建立打包時派送過 worker，命中時沒有再派送
        self.assertEqual(len(backend.lambda_client.invocations), 2)
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Cache key with all images (no indices)
    def test_cache_key_ignores_indices_order(self):
        """cache key 是 16 個小寫十六進位字元；相同的 indices 換順序得到同一個，不帶 indices 則得到另一個"""
        backend = install_backend_fakes(self)
        seed_completed_job(backend)

        ascending_id, ascending_key = self.submit_package(backend, [0, 2])
        descending_id, descending_key = self.submit_package(backend, [2, 0])
        all_id, all_key = self.submit_package(backend)

        for cache_key in (ascending_key, descending_key, all_key):
            self.assertRegex(cache_key, r"\A[0-9a-f]{16}\Z")
        self.assertEqual(ascending_key, descending_key)
        self.assertNotEqual(all_key, ascending_key)
        # 前一個打包還在處理中，不算快取命中，所以三次都建立了新的打包；indices 保持請求送來的順序
        self.assertEqual(len({ascending_id, descending_id, all_id}), 3)
        self.assertEqual(backend.s3.read_json(package_state_key(ascending_id))["indices"], [0, 2])
        self.assertEqual(backend.s3.read_json(package_state_key(descending_id))["indices"], [2, 0])
        self.assertIsNone(backend.s3.read_json(package_state_key(all_id))["indices"])
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / No package found by cache key
    # spectra-scenario: backend-image-packaging / No package found by cache key / cache states without a match
    # spectra-scenario: backend-image-packaging / No cache match proceeds normally
    # spectra-scenario: backend-image-packaging / Expired cache (ZIP deleted by lifecycle)
    def test_create_new_package_when_cache_has_no_match(self):
        """快取索引、打包文件或 ZIP 任一環節沒有確認到：當成沒有快取，回 HTTP 202 並建立全新的打包"""
        for case in NO_MATCH_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                seed_completed_job(backend)
                first_id, cache_key = self.submit_package(backend, [0, 2])
                case.prepare(backend, first_id, cache_key)
                calls_before = len(backend.s3.calls)

                response = backend.request(package_request_body(JOB_ID, [0, 2]))

                self.assertEqual(response["statusCode"], 202)
                body = response_body(response)
                package_id = body["package_id"]
                self.assertNotEqual(package_id, first_id)
                self.assertEqual(body, {"package_id": package_id, "status": "processing"})
                # 新的打包文件寫入，快取索引改指向新的打包
                expected_document = build_package_document(package_id, JOB_ID, [0, 2], cache_key)
                self.assertEqual(backend.s3.read_json(package_state_key(package_id)), expected_document)
                self.assertEqual(backend.s3.read_json(cache_index_key(cache_key)), {"package_id": package_id})
                # 沒有命中就不會簽發下載網址
                self.assertEqual(backend.s3.calls_to("generate_presigned_url"), [])

                # 範例表的「Package state」與「ZIP check」欄：沒讀到索引就不讀打包文件，沒讀到 completed 就不檢查 ZIP
                reads = sorted(call.key for call in calls_since(backend, calls_before, "get_object"))
                expected_reads = [job_results_key(JOB_ID), cache_index_key(cache_key)]
                if case.reads_package_state:
                    expected_reads.append(package_state_key(first_id))
                self.assertEqual(reads, sorted(expected_reads))
                zip_checks = [call.key for call in calls_since(backend, calls_before, "head_object")]
                self.assertEqual(zip_checks, [package_zip_key(first_id)] if case.checks_zip else [])

                # 第二次請求只寫入新打包的兩份文件，而且都在派送 worker 之前
                writes = calls_since(backend, calls_before, "put_object")
                self.assertEqual(
                    sorted(write.key for write in writes),
                    sorted([package_state_key(package_id), cache_index_key(cache_key)]),
                )
                invocations = backend.lambda_client.invocations
                self.assertEqual(len(invocations), 2)
                self.assertEqual(invocations[1].function_name, INVOKED_FUNCTION_ARN)
                self.assertEqual(invocations[1].invocation_type, "Event")
                self.assertEqual(invocations[1].payload, worker_payload(package_id, [0, 2]))
                for write in writes:
                    self.assertEqual(write.params["ContentType"], "application/json")
                    self.assertLess(write.sequence, invocations[1].sequence)
                self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Find package by cache key
    def test_propagate_s3_error_reading_package_state(self):
        """快取索引指向的打包文件讀取時得到 AccessDenied：錯誤要往外拋，不當成沒有快取，也不再建立新打包"""
        backend = install_backend_fakes(self)
        seed_completed_job(backend)
        first_id, _ = self.submit_package(backend, [0, 2])
        state_key = package_state_key(first_id)
        backend.s3.fail("get_object", state_key, "AccessDenied", 403)
        writes_before = backend.s3.written_keys()

        with self.assertRaises(ClientError) as raised:
            backend.request(package_request_body(JOB_ID, [0, 2]))

        self.assertEqual(raised.exception.response["Error"]["Code"], "AccessDenied")
        self.assertEqual(len(backend.s3.calls_to("get_object", state_key)), 1)
        self.assertEqual(backend.s3.written_keys(), writes_before)
        self.assertEqual(len(backend.lambda_client.invocations), 1)
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Reject indices that are not integers
    def test_reject_indices_that_are_not_integers(self):
        """indices 不是整數陣列時回 HTTP 400：S3 完全沒有被讀取，不建立打包，也不派送 worker"""
        invalid_indices = (
            ("string_element", [0, "2"]),
            ("boolean_element", [True]),
            ("comma_separated_string", "0,2"),
            ("float_element", [0, 2.0]),
            ("bare_integer", 2),
        )
        for case_name, indices in invalid_indices:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                seed_completed_job(backend)

                response = backend.request(package_request_body(JOB_ID, indices))

                self.assertEqual(response["statusCode"], 400)
                self.assertEqual(response_body(response), {"error": INVALID_INDICES_MESSAGE})
                self.assertEqual(backend.s3.calls, [])
                self.assertEqual(backend.s3.keys("packages/"), [])
                self.assertEqual(backend.lambda_client.invocations, [])

    # spectra-scenario: backend-image-packaging / Package request with missing job_id
    def test_reject_package_request_without_job_id(self):
        """沒帶 job_id 的打包請求回 HTTP 400：不讀取也不寫入 S3，也不派送 worker"""
        backend = install_backend_fakes(self)

        response = backend.request({"action": "package"})

        self.assertEqual(response["statusCode"], 400)
        self.assertEqual(response_body(response), {"error": "缺少 job_id 參數"})
        self.assertEqual(backend.s3.calls, [])
        self.assertEqual(backend.lambda_client.invocations, [])

    # spectra-scenario: backend-image-packaging / Package request with invalid job_id
    def test_reject_package_request_for_unknown_job(self):
        """任務不存在的打包請求回 HTTP 404：不建立打包，也不派送 worker"""
        backend = install_backend_fakes(self)
        self.assertEqual(backend.s3.keys(), [])

        response = backend.request(package_request_body(MISSING_JOB_ID))

        self.assertEqual(response["statusCode"], 404)
        self.assertEqual(response_body(response), {"error": "任務不存在"})
        self.assertEqual(len(backend.s3.calls_to("get_object", job_results_key(MISSING_JOB_ID))), 1)
        self.assertEqual(backend.s3.written_keys(), [])
        self.assertEqual(backend.s3.keys(), [])
        self.assertEqual(backend.lambda_client.invocations, [])
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Query processing package
    def test_query_processing_package(self):
        """查詢還在處理中的打包：回 HTTP 200，只有 package_id 與 status，查詢本身不寫入 S3"""
        backend = install_backend_fakes(self)
        seed_completed_job(backend)
        package_id, _ = self.submit_package(backend, [0, 2])
        documents_before = stored_json_documents(backend)
        writes_before = backend.s3.written_keys()

        response = backend.request(package_status_body(package_id))

        self.assertEqual(response["statusCode"], 200)
        self.assertEqual(response_body(response), {"package_id": package_id, "status": "processing"})
        self.assertEqual(backend.s3.calls_to("generate_presigned_url"), [])
        self.assert_no_s3_changes(backend, writes_before, documents_before)
        self.assertEqual(len(backend.lambda_client.invocations), 1)
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Query completed package
    def test_query_completed_package(self):
        """查詢已完成的打包：回 HTTP 200 與每次新簽發的下載網址、檔案數與大小，查詢本身不寫入 S3"""
        backend = install_backend_fakes(self)
        seed_completed_job(backend)
        package_id, _ = self.submit_package(backend, [0, 2])
        complete_package(backend, package_id, COMPLETED_PACKAGE_RESULT)
        documents_before = stored_json_documents(backend)
        writes_before = backend.s3.written_keys()

        first_response = backend.request(package_status_body(package_id))
        second_response = backend.request(package_status_body(package_id))

        self.assertEqual(first_response["statusCode"], 200)
        first_body = response_body(first_response)
        first_url = first_body["download_url"]
        self.assertEqual(first_body, completed_package_body(package_id, first_url))
        self.assertEqual(second_response["statusCode"], 200)
        second_body = response_body(second_response)
        second_url = second_body["download_url"]
        self.assertEqual(second_body, completed_package_body(package_id, second_url))
        self.assertNotIn(first_url, (STALE_DOWNLOAD_URL, second_url))
        self.assertNotEqual(second_url, STALE_DOWNLOAD_URL)
        self.assertIn(package_zip_key(package_id), first_url)
        signed = backend.s3.calls_to("generate_presigned_url")
        self.assertEqual(len(signed), 2)
        for call in signed:
            self.assert_presigned_zip_call(call, package_id)
        self.assert_no_s3_changes(backend, writes_before, documents_before)
        self.assertEqual(len(backend.lambda_client.invocations), 1)
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Query completed package
    def test_query_completed_package_without_counts(self):
        """已完成打包的結果沒有 file_count 與 file_size：狀態查詢的回應把兩者都填 0"""
        backend = install_backend_fakes(self)
        seed_completed_job(backend)
        package_id, _ = self.submit_package(backend, [0, 2])
        complete_package(backend, package_id, COUNTLESS_PACKAGE_RESULT)

        response = backend.request(package_status_body(package_id))

        self.assertEqual(response["statusCode"], 200)
        body = response_body(response)
        self.assertEqual(body, completed_package_body(package_id, body["download_url"], 0, 0))
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Query failed package
    def test_query_failed_package(self):
        """查詢失敗的打包：回 HTTP 500，帶著保存的錯誤訊息；結果沒有 error 欄位時用預設訊息；查詢本身不寫入 S3"""
        stored_results = (
            ("with_error", {"error": PACKAGE_FAILURE_MESSAGE}, PACKAGE_FAILURE_MESSAGE),
            ("without_error", {}, DEFAULT_FAILURE_MESSAGE),
        )
        for case_name, result, expected_error in stored_results:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                seed_completed_job(backend)
                package_id, _ = self.submit_package(backend, [0, 2])
                store_package_state(backend, package_id, "failed", result)
                documents_before = stored_json_documents(backend)
                writes_before = backend.s3.written_keys()

                response = backend.request(package_status_body(package_id))

                self.assertEqual(response["statusCode"], 500)
                expected_body = {"package_id": package_id, "status": "failed", "error": expected_error}
                self.assertEqual(response_body(response), expected_body)
                self.assert_no_s3_changes(backend, writes_before, documents_before)
                self.assertEqual(len(backend.lambda_client.invocations), 1)
                self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Query non-existent package
    def test_query_missing_package(self):
        """S3 沒有這個打包的文件：狀態查詢回 HTTP 404，也不寫入 S3"""
        backend = install_backend_fakes(self)
        self.assertEqual(backend.s3.keys(), [])

        response = backend.request(package_status_body(MISSING_PACKAGE_ID))

        self.assertEqual(response["statusCode"], 404)
        self.assertEqual(response_body(response), {"error": "打包任務不存在"})
        self.assertEqual(len(backend.s3.calls_to("get_object", package_state_key(MISSING_PACKAGE_ID))), 1)
        self.assertEqual(backend.s3.written_keys(), [])
        self.assertEqual(backend.s3.keys(), [])
        self.assertEqual(backend.lambda_client.invocations, [])
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Query without a package ID
    def test_reject_status_query_without_package_id(self):
        """狀態查詢沒帶 package_id 時回 HTTP 400：完全不讀取也不寫入 S3，已保存的打包不受影響"""
        backend = install_backend_fakes(self)
        seed_completed_job(backend)
        package_key = package_state_key(STORED_PACKAGE_ID)
        stored_package = build_package_document(STORED_PACKAGE_ID, JOB_ID, [0], STORED_CACHE_KEY)
        backend.s3.seed_json(package_key, stored_package)

        response = backend.request({"action": "package_status"})

        self.assertEqual(response["statusCode"], 400)
        self.assertEqual(response_body(response), {"error": "缺少 package_id 參數"})
        self.assertEqual(backend.s3.calls, [])
        self.assertEqual(backend.s3.read_json(package_key), stored_package)
        self.assertEqual(backend.lambda_client.invocations, [])


class PackageWorkerFlowTest(PackagingFlowTestCase):
    """經由 Lambda 入口驗證打包 worker：下載圖片、組成 ZIP、上傳，再更新打包文件並保存執行 log"""

    def assert_json_writes(self, backend: Backend):
        """檢查到目前為止寫入的每一份 JSON 文件，都帶 ContentType: application/json"""
        writes = backend.s3.calls_to("put_object")
        self.assertNotEqual(writes, [])
        for write in writes:
            self.assertEqual(write.params["ContentType"], "application/json")

    def submit_and_run_worker(self, backend: Backend, indices: list[int] | None = None) -> tuple[str, str]:
        """在送出時間送出打包請求，再把時間調到 worker 時間，執行派送出來的 worker，回傳 package_id 與 cache key"""
        self.clock.set(SUBMIT_TIME)
        package_id, cache_key = self.submit_package(backend, indices)
        self.clock.set(WORKER_TIME)
        executed = backend.run_dispatched_workers()
        self.assertEqual([invocation.payload for invocation in executed], [worker_payload(package_id, indices)])
        return package_id, cache_key

    def assert_package_completed(
        self,
        backend: Backend,
        package_id: str,
        job_id: str,
        indices: list[int] | None,
        cache_key: str,
        expected_entries: list[tuple[str, bytes]],
    ):
        """檢查打包成功後的全部對外結果

        包含 ZIP 的檔名與內容、打包文件的最終內容（含檔案數、ZIP 大小與下載網址）、
        下載網址的簽發方式，以及「ZIP 先上傳，打包文件才標成 completed」的先後順序。
        """
        state_key = package_state_key(package_id)
        zip_key = package_zip_key(package_id)
        self.assertEqual(read_zip_entries(backend, package_id), expected_entries)

        signed = backend.s3.calls_to("generate_presigned_url")
        self.assertEqual(len(signed), 1)
        self.assert_presigned_zip_call(signed[0], package_id)
        download_url = backend.s3.read_json(state_key)["result"]["download_url"]
        self.assertIn(zip_key, download_url)
        # 打包文件裡保存的，就是這一次簽發的網址
        self.assertTrue(download_url.endswith(f"call={signed[0].sequence}"))
        expected_result = {
            "file_count": len(expected_entries),
            "file_size": len(backend.s3.read_bytes(zip_key)),
            "download_url": download_url,
        }
        expected_document = build_finished_package_document(
            package_id,
            job_id,
            indices,
            cache_key,
            "completed",
            expected_result,
        )
        self.assertEqual(backend.s3.read_json(state_key), expected_document)

        uploads = backend.s3.calls_to("upload_file", zip_key)
        self.assertEqual(len(uploads), 1)
        state_writes = backend.s3.calls_to("put_object", state_key)
        completed_writes = [call for call in state_writes if call.json_body()["status"] == "completed"]
        self.assertEqual(len(completed_writes), 1)
        self.assertLess(uploads[0].sequence, completed_writes[0].sequence)
        self.assert_json_writes(backend)
        self.assert_single_bucket(backend)

    def assert_package_failed(
        self,
        backend: Backend,
        package_id: str,
        job_id: str,
        indices: list[int] | None,
        cache_key: str,
        error: str,
    ):
        """檢查打包失敗後的全部對外結果：打包文件是 failed 並帶著錯誤訊息，沒有 ZIP，也沒有簽發下載網址"""
        expected_document = build_finished_package_document(
            package_id,
            job_id,
            indices,
            cache_key,
            "failed",
            {"error": error},
        )
        self.assertEqual(backend.s3.read_json(package_state_key(package_id)), expected_document)
        self.assertNotIn(package_zip_key(package_id), backend.s3.keys())
        self.assertEqual(backend.s3.calls_to("upload_file"), [])
        self.assertEqual(backend.s3.calls_to("generate_presigned_url"), [])
        self.assert_json_writes(backend)
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Successful packaging of all images
    # spectra-scenario: backend-image-packaging / Package worker triggered by async invoke
    def test_package_all_images(self):
        """已完成的任務不帶 indices 打包：三張圖片都下載並放進 ZIP，ZIP 上傳之後打包文件才標成 completed"""
        backend = install_backend_fakes(self)
        seed_job_with_images(backend, PACKAGE_IMAGE_URLS)
        serve_images(backend, PACKAGE_IMAGE_URLS, PACKAGE_IMAGE_CONTENTS)

        package_id, cache_key = self.submit_and_run_worker(backend)

        expected_entries = list(zip(PACKAGE_ENTRY_NAMES, PACKAGE_IMAGE_CONTENTS, strict=True))
        self.assertEqual(sorted(backend.images.requested_urls), sorted(PACKAGE_IMAGE_URLS))
        self.assert_package_completed(backend, package_id, JOB_ID, None, cache_key, expected_entries)
        self.assertEqual(backend.s3.read_json(package_state_key(package_id))["result"]["file_count"], 3)

    # spectra-scenario: backend-image-packaging / Package worker triggered by async invoke
    def test_run_package_worker_from_event(self):
        """直接送 package worker 事件給 processing 的打包：依事件的 job_id 與 indices 只打包第一張與第三張"""
        backend = install_backend_fakes(self)
        seed_job_with_images(backend, PACKAGE_IMAGE_URLS)
        serve_images(backend, PACKAGE_IMAGE_URLS, PACKAGE_IMAGE_CONTENTS)
        stored_package = build_package_document(WORKER_PACKAGE_ID, JOB_ID, [0, 2], STORED_CACHE_KEY)
        backend.s3.seed_json(package_state_key(WORKER_PACKAGE_ID), stored_package)
        self.clock.set(WORKER_TIME)

        result = backend.handle_event(worker_payload(WORKER_PACKAGE_ID, [0, 2]))

        self.assertIsNone(result)
        selected_urls = [PACKAGE_IMAGE_URLS[0], PACKAGE_IMAGE_URLS[2]]
        expected_entries = [("a.jpg", b"image-a"), ("c.jpg", b"image-c")]
        self.assertEqual(sorted(backend.images.requested_urls), sorted(selected_urls))
        self.assert_package_completed(backend, WORKER_PACKAGE_ID, JOB_ID, [0, 2], STORED_CACHE_KEY, expected_entries)

    # spectra-scenario: backend-image-packaging / Partial download failure during packaging
    def test_package_with_partial_download_failure(self):
        """三張圖片裡有一張下載失敗（404）：其餘兩張照樣打包成 ZIP，打包文件是 completed 而且 file_count 為 2"""
        backend = install_backend_fakes(self)
        seed_job_with_images(backend, PACKAGE_IMAGE_URLS)
        available_urls = [PACKAGE_IMAGE_URLS[0], PACKAGE_IMAGE_URLS[2]]
        serve_images(backend, available_urls, [PACKAGE_IMAGE_CONTENTS[0], PACKAGE_IMAGE_CONTENTS[2]])

        package_id, cache_key = self.submit_and_run_worker(backend)

        expected_entries = [("a.jpg", b"image-a"), ("c.jpg", b"image-c")]
        self.assertEqual(sorted(backend.images.requested_urls), sorted(PACKAGE_IMAGE_URLS))
        self.assert_package_completed(backend, package_id, JOB_ID, None, cache_key, expected_entries)
        self.assertEqual(backend.s3.read_json(package_state_key(package_id))["result"]["file_count"], 2)

    # spectra-scenario: backend-image-packaging / Complete failure during packaging
    def test_package_with_complete_download_failure(self):
        """所有圖片都下載失敗：打包文件是 failed 並帶著「所有圖片下載失敗」，沒有 ZIP"""
        backend = install_backend_fakes(self)
        seed_job_with_images(backend, PACKAGE_IMAGE_URLS)

        package_id, cache_key = self.submit_and_run_worker(backend)

        self.assertEqual(sorted(backend.images.requested_urls), sorted(PACKAGE_IMAGE_URLS))
        self.assert_package_failed(backend, package_id, JOB_ID, None, cache_key, ALL_DOWNLOADS_FAILED_ERROR)

    # spectra-scenario: backend-image-packaging / Accept packaging of a regular job that is still processing
    def test_accept_package_of_processing_regular_job(self):
        """一般任務還在處理中也受理打包請求（HTTP 202），worker 執行後打包失敗，不下載任何圖片"""
        backend = install_backend_fakes(self)
        seed_job(backend, JOB_ID, "processing", None)

        response = backend.request(package_request_body(JOB_ID))

        self.assertEqual(response["statusCode"], 202)
        body = response_body(response)
        package_id = body["package_id"]
        self.assertEqual(body, {"package_id": package_id, "status": "processing"})
        cache_key = backend.s3.read_json(package_state_key(package_id))["cache_key"]
        self.clock.set(WORKER_TIME)

        executed = backend.run_dispatched_workers()

        self.assertEqual([invocation.payload for invocation in executed], [worker_payload(package_id, None)])
        self.assertEqual(backend.images.requested_urls, [])
        self.assert_package_failed(backend, package_id, JOB_ID, None, cache_key, JOB_UNAVAILABLE_ERROR)

    # spectra-scenario: backend-image-packaging / Report why a regular job cannot be packaged
    # spectra-scenario: backend-image-packaging / Report why a regular job cannot be packaged / failure reasons
    def test_report_why_regular_job_cannot_be_packaged(self):
        """任務不存在，或套用 indices 後沒有圖片可打包：打包文件是 failed 並帶著對應的錯誤訊息，沒有 ZIP，也不下載圖片"""
        for case in UNPACKABLE_JOB_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                job_id = MISSING_JOB_ID if case.image_urls is None else JOB_ID
                if case.image_urls is not None:
                    # 圖片都安排好了；沒有被下載，代表 worker 在下載之前就已經判斷不能打包
                    seed_job_with_images(backend, case.image_urls)
                    serve_images(backend, case.image_urls, PACKAGE_IMAGE_CONTENTS[: len(case.image_urls)])
                stored_package = build_package_document(WORKER_PACKAGE_ID, job_id, case.indices, STORED_CACHE_KEY)
                backend.s3.seed_json(package_state_key(WORKER_PACKAGE_ID), stored_package)
                self.clock.set(WORKER_TIME)

                backend.handle_event(worker_payload(WORKER_PACKAGE_ID, case.indices, job_id))

                self.assertEqual(backend.images.requested_urls, [])
                self.assert_package_failed(
                    backend,
                    WORKER_PACKAGE_ID,
                    job_id,
                    case.indices,
                    STORED_CACHE_KEY,
                    case.error,
                )

    # spectra-scenario: backend-image-packaging / Name regular-job photos in the ZIP
    # spectra-scenario: backend-image-packaging / Name regular-job photos in the ZIP / regular-job ZIP entry names
    def test_name_regular_job_photos_in_zip(self):
        """一般任務的 ZIP 檔名取自網址：解碼百分比編碼、沒有檔名就用「照片順序加副檔名」"""
        backend = install_backend_fakes(self)
        seed_job_with_images(backend, [case.image_url for case in ZIP_NAME_CASES])
        for case in ZIP_NAME_CASES:
            backend.images.serve(case.image_url, case.content)

        package_id, cache_key = self.submit_and_run_worker(backend)

        expected_entries = [(case.entry_name, case.content) for case in ZIP_NAME_CASES]
        self.assertEqual([name for name, _ in expected_entries], ["한글.jpg", "2.png", "3.jpg"])
        self.assertEqual(len(backend.images.requested_urls), 3)
        self.assert_package_completed(backend, package_id, JOB_ID, None, cache_key, expected_entries)

    # spectra-scenario: backend-image-packaging / Leave a missing package state uncreated
    def test_leave_missing_package_state_uncreated(self):
        """打包文件已經不存在時，worker 不會重新建立它，但仍然保存自己的執行 log"""
        outcomes = (
            ("images_downloaded", True),
            ("all_downloads_failed", False),
        )
        for case_name, images_available in outcomes:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                seed_job_with_images(backend, PACKAGE_IMAGE_URLS)
                if images_available:
                    serve_images(backend, PACKAGE_IMAGE_URLS, PACKAGE_IMAGE_CONTENTS)
                self.clock.set(WORKER_TIME)

                backend.handle_event(worker_payload(GONE_PACKAGE_ID, None))

                state_key = package_state_key(GONE_PACKAGE_ID)
                self.assertNotIn(state_key, backend.s3.keys())
                self.assertNotIn(state_key, backend.s3.written_keys())
                log_key = package_log_key(GONE_PACKAGE_ID)
                self.assertIn(log_key, backend.s3.keys())
                stored_log = backend.s3.read_json(log_key)
                self.assertEqual(set(stored_log), {"job_id", "logs"})
                self.assertEqual(stored_log["job_id"], GONE_PACKAGE_ID)
                self.assertGreaterEqual(len(stored_log["logs"]), 1)
                self.assert_json_writes(backend)
                self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Store the package log under the job prefix
    def test_store_package_log_under_job_prefix(self):
        """不論打包成功或失敗，worker 都把 log 存在 jobs/ 底下，該目錄沒有其他物件，其餘寫入都在 packages/"""
        outcomes = (
            ("completed", True),
            ("failed", False),
        )
        for case_name, images_available in outcomes:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                seed_job_with_images(backend, PACKAGE_IMAGE_URLS)
                if images_available:
                    serve_images(backend, PACKAGE_IMAGE_URLS, PACKAGE_IMAGE_CONTENTS)

                package_id, cache_key = self.submit_and_run_worker(backend)

                state_key = package_state_key(package_id)
                log_key = package_log_key(package_id)
                self.assertEqual(backend.s3.read_json(state_key)["status"], case_name)
                stored_log = backend.s3.read_json(log_key)
                self.assertEqual(set(stored_log), {"job_id", "logs"})
                self.assertEqual(stored_log["job_id"], package_id)
                self.assertIsInstance(stored_log["logs"], list)
                self.assertGreaterEqual(len(stored_log["logs"]), 1)
                self.assertEqual(backend.s3.keys(f"jobs/{package_id}/"), [log_key])
                self.assertEqual(len(backend.s3.calls_to("put_object", log_key)), 1)
                # 這次打包寫入的物件，只有打包文件、快取索引、這份 log，成功時再加上 ZIP
                expected_writes = {state_key, cache_index_key(cache_key), log_key}
                if images_available:
                    expected_writes.add(package_zip_key(package_id))
                else:
                    self.assertNotIn(package_zip_key(package_id), backend.s3.keys())
                self.assertEqual(set(backend.s3.written_keys()), expected_writes)
                self.assert_json_writes(backend)
                self.assert_single_bucket(backend)


if __name__ == "__main__":
    unittest.main()
