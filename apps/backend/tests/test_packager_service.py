"""打包服務入口（packager_app.lambda_handler）的測試：驗證 spec backend-image-packaging 的打包路由與入口分流

涵蓋幾段行為：
- 打包路由的成功結果：API Gateway 的 HTTP 請求（POST /api/packages、GET /api/packages/{package_id}）交給入口，
  驗證狀態碼與回應內容（202 新建打包並派送 package worker、200 重用已完成的打包、
  查詢處理中、已完成、已失敗的打包），只有查詢路由的回應帶 Cache-Control: no-store
- 規則失敗與不攔截的例外：indices 格式錯誤回 400，任務不能打包時回 409 與依任務種類、狀態決定的訊息，
  這些請求都沒有建立打包、沒有派送 worker；任務服務執行失敗時，這次呼叫以函式錯誤結束，不回 HTTP 回應
- 不屬於打包服務的事件：內部請求（{"op": ...} 的形狀）、不是 JSON 物件的事件、requestContext 不是物件的事件，
  一律忽略：回傳 None、印出一行 event_ignored 紀錄、不讀寫 S3、不呼叫函式
- 背景 worker 事件：只執行 package worker，其他類型的 worker 事件一律忽略並印出一行 worker_event_ignored 紀錄；
  POST /api/packages 派送出去的 worker 事件交給入口後，能讓打包完成
- 入口選擇：流程測試只認得三個明確的入口
- 打包文件的期限與條件讀寫：建立打包時 expires_at 等於 created_at 加 180 秒；packager.repository 的
  create_package 只照呼叫端給的時間寫入並拒絕不合格的時間，read_package_with_etag 與 write_package_if_match
  帶 ETag 讀取與條件寫入

範例表 Package route responses 的十列、Rejected package requests、任務服務忙碌、未知路由等情境逐列驗證，
寫在 tests/test_resource_routes.py；這個檔案只留下需要經打包服務入口驗證、而且那邊沒有涵蓋的斷言。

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
from flow_fakes import (
    SYNC_FUNCTION_ERROR,
    api_request,
    event_json_lines,
    expected_bucket_name,
    freeze_time,
    response_body,
)
from flow_wiring import JOB_SERVICE_FUNCTION_NAME, PACKAGER_FUNCTION_ARN, Backend, Entry, install_backend_fakes

import workers
from packager import repository
from response_builder import CORS_HEADERS

# 事先保存的一般任務 ID（spec 範例使用 abc）
JOB_ID = "abc"
# 事先保存的 AI 任務 ID
AI_JOB_ID = "ai-job-1"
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
# 比現在時間早 100 秒的一個固定值：處理中的任務是否逾期只看 expires_at（見下面的 REGULAR_JOB_EXPIRES_AT），不看建立時間，所以這個值只是任務文件上的欄位
JOB_CREATED_AT = 1_699_999_900
# 一般任務的期限：建立時間加 480 秒（8 分鐘），晚於測試的固定時鐘（NOW、WORKER_TIME），處理中的任務不會被判定逾期
REGULAR_JOB_EXPIRES_AT = JOB_CREATED_AT + 480
# 每個測試固定的現在時間（UTC 秒）：打包文件的 created_at 應該等於它，未逾期的 AI 任務到期時間必須比它晚
NOW = 1_700_000_000
# 驗證打包期限的測試所固定的現在時間（UTC 秒），就是 spec 範例「Create a new package job」使用的 1900000000
CREATION_TIME = 1_900_000_000
# 在 CREATION_TIME 建立的打包，期限是建立時間加 180 秒；測試逐字寫出這個值，不從後端的常數取得
EXPECTED_EXPIRES_AT = 1_900_000_180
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

# indices 格式錯誤時的錯誤訊息（spec 的 Example：Package route responses 的 400 那一列）
INVALID_INDICES_MESSAGE = "照片選擇格式錯誤，請重新選擇照片後再試一次。"
# 一般任務還在處理中時的錯誤訊息（spec 的 Example：Rejection message by job kind and status）
REGULAR_PROCESSING_MESSAGE = "照片擷取尚未完成，請稍後再試。"
# 一般任務已經失敗時的錯誤訊息
REGULAR_FAILED_MESSAGE = "照片擷取已失敗，無法打包，請重新提交文章。"
# AI 任務已經失敗時的錯誤訊息
AI_FAILED_MESSAGE = "AI 解析已失敗，無法打包，請重新提交文章。"

# 建立打包路由的路由鍵：API Gateway 事件的 routeKey 就是這個值
CREATE_ROUTE_KEY = "POST /api/packages"
# 建立打包路由的請求路徑
CREATE_PATH = "/api/packages"
# 查詢打包狀態路由的路由鍵
STATUS_ROUTE_KEY = "GET /api/packages/{package_id}"
# 查詢路由每個回應都要帶的快取標頭名稱
CACHE_CONTROL = "Cache-Control"
# 查詢路由的快取標頭值：不快取，每次都要重新查詢
NO_STORE = "no-store"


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
    """組出指定狀態與結果的一般任務文件（帶 parser 與期限）"""
    return {
        "job_id": job_id,
        "status": status,
        "blog_url": BLOG_URL,
        "result": result,
        "created_at": JOB_CREATED_AT,
        "parser": "regular",
        "expires_at": REGULAR_JOB_EXPIRES_AT,
    }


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


def create_package_event(job_id: Any, **fields: Any) -> dict:
    """組出建立打包路由的 API Gateway 事件（POST /api/packages）；請求內容是 job_id 加上關鍵字帶入的欄位"""
    return api_request({"job_id": job_id, **fields}, path=CREATE_PATH, method="POST", route_key=CREATE_ROUTE_KEY)


def query_package_event(package_id: str) -> dict:
    """組出查詢打包狀態路由的 API Gateway 事件（GET /api/packages/{package_id}）：識別碼在 pathParameters"""
    return api_request(
        None,
        path=f"/api/packages/{package_id}",
        method="GET",
        route_key=STATUS_ROUTE_KEY,
        path_parameters={"package_id": package_id},
    )


def worker_event(package_id: str, job_id: str, indices: list[int] | None) -> dict:
    """組出 package worker 的 Lambda 事件：新打包請求派送時的 payload，也是直接送 worker 事件時的內容"""
    return {
        "_async_worker": True,
        "_worker_type": "package",
        "package_id": package_id,
        "job_id": job_id,
        "indices": indices,
    }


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
    """打包服務測試共用的準備與檢查：固定時間、把事件交給打包服務的入口、檢查回傳值能序列化、檢查路由回應"""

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

    def assert_response(self, response: dict, status_code: int, body: dict, *, is_status_route: bool = False):
        """檢查打包路由回應的狀態碼、回應內容與標頭

        只有查詢路由（GET）的回應帶 Cache-Control: no-store，其他回應的標頭就是一般的 CORS 標頭。

        Args:
            response (dict): 打包服務入口回傳的 HTTP 回應
            status_code (int): 預期的 HTTP 狀態碼
            body (dict): 預期的回應內容（解析後的 JSON）
            is_status_route (bool): 這個請求是不是查詢路由（GET）；只能用關鍵字傳入
        """
        self.assertEqual(response["statusCode"], status_code)
        self.assertEqual(response_body(response), body)
        expected_headers = {**CORS_HEADERS, CACHE_CONTROL: NO_STORE} if is_status_route else dict(CORS_HEADERS)
        self.assertEqual(response["headers"], expected_headers)

    def assert_nothing_created(self, backend: Backend):
        """檢查沒有寫入任何 S3 物件（所以沒有建立打包文件、快取索引或 ZIP），也沒有派送任何 worker"""
        self.assertEqual(backend.s3.written_keys(), [])
        self.assertEqual(backend.lambda_client.invocations, [])


class PackageRouteOutcomesTest(PackagerServiceTestCase):
    """POST /api/packages 與 GET /api/packages/{package_id} 成功時的結果（spec 的 Example：Package route responses）"""

    # spectra-scenario: backend-image-packaging / Answer the package routes
    # spectra-scenario: backend-image-packaging / Answer the package routes / Package route responses
    def test_request_a_new_package_then_get_it(self):
        """已完成的任務沒有可重用的打包：POST 回 202 與處理中的打包，派送一個 package worker

        接著對回傳的 package_id 送 GET，回 200 與處理中的打包，這個回應帶 Cache-Control: no-store。
        """
        backend = install_backend_fakes(self)
        backend.s3.seed_json(job_key(JOB_ID), completed_job_document())

        requested = self.call_packager(backend, create_package_event(JOB_ID, indices=[0]))

        self.assertEqual(requested["statusCode"], 202)
        package_id = response_body(requested)["package_id"]
        self.assertEqual(str(uuid.UUID(package_id)), package_id)
        self.assert_response(requested, 202, {"package_id": package_id, "status": "processing"})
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

        queried = self.call_packager(backend, query_package_event(package_id))

        self.assert_response(queried, 200, {"package_id": package_id, "status": "processing"}, is_status_route=True)

    # spectra-scenario: backend-image-packaging / Answer the package routes
    # spectra-scenario: backend-image-packaging / Answer the package routes / Package route responses
    def test_request_reuses_a_completed_package(self):
        """相同任務與照片的打包已完成且 ZIP 還在：POST 回 200、帶新簽發的下載網址、檔案數與大小，不派送 worker"""
        backend = install_backend_fakes(self)
        backend.s3.seed_json(job_key(JOB_ID), completed_job_document())
        first = self.call_packager(backend, create_package_event(JOB_ID, indices=[0]))
        package_id = response_body(first)["package_id"]
        complete_package(backend, package_id, COMPLETED_PACKAGE_RESULT)
        documents_before = stored_documents(backend)
        writes_before = backend.s3.written_keys()

        reused = self.call_packager(backend, create_package_event(JOB_ID, indices=[0]))

        self.assertEqual(reused["statusCode"], 200)
        download_url = response_body(reused)["download_url"]
        expected_body = {
            "package_id": package_id,
            "status": "completed",
            "download_url": download_url,
            "file_count": COMPLETED_FILE_COUNT,
            "file_size": COMPLETED_FILE_SIZE,
        }
        self.assert_response(reused, 200, expected_body)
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

    # spectra-scenario: backend-image-packaging / Answer the package routes
    # spectra-scenario: backend-image-packaging / Answer the package routes / Package route responses
    def test_get_a_failed_package(self):
        """查詢失敗的打包：回 500，內容是 failed 與打包保存的錯誤訊息，沒有下載網址，也沒有簽發任何下載網址"""
        backend = install_backend_fakes(self)
        failed = package_document(FAILED_PACKAGE_ID, JOB_ID, [0], "failed", {"error": PACKAGE_FAILURE_MESSAGE})
        backend.s3.seed_json(package_state_key(FAILED_PACKAGE_ID), failed)

        response = self.call_packager(backend, query_package_event(FAILED_PACKAGE_ID))

        expected_body = {"package_id": FAILED_PACKAGE_ID, "status": "failed", "error": PACKAGE_FAILURE_MESSAGE}
        self.assert_response(response, 500, expected_body, is_status_route=True)
        self.assertEqual(backend.s3.calls_to("generate_presigned_url"), [])
        self.assert_nothing_created(backend)

    # spectra-scenario: backend-image-packaging / Answer the package routes
    # spectra-scenario: backend-image-packaging / Answer the package routes / Package route responses
    def test_get_a_completed_package_signs_a_fresh_download_url(self):
        """查詢已完成的打包：回 200，帶新簽發的下載網址、檔案數與大小；每次查詢都重新簽發，查詢本身不寫入 S3"""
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

        first = self.call_packager(backend, query_package_event(COMPLETED_PACKAGE_ID))
        second = self.call_packager(backend, query_package_event(COMPLETED_PACKAGE_ID))

        for response in (first, second):
            download_url = response_body(response)["download_url"]
            expected_body = {
                "package_id": COMPLETED_PACKAGE_ID,
                "status": "completed",
                "download_url": download_url,
                "file_count": COMPLETED_FILE_COUNT,
                "file_size": COMPLETED_FILE_SIZE,
            }
            self.assert_response(response, 200, expected_body, is_status_route=True)
            self.assertNotEqual(download_url, STALE_DOWNLOAD_URL)
            self.assertIn(package_zip_key(COMPLETED_PACKAGE_ID), download_url)
        self.assertNotEqual(response_body(first)["download_url"], response_body(second)["download_url"])
        self.assertEqual(len(backend.s3.calls_to("generate_presigned_url")), 2)
        self.assertEqual(stored_documents(backend), documents_before)
        self.assert_nothing_created(backend)

    # spectra-scenario: backend-image-packaging / Answer the package routes
    def test_request_without_indices_packages_all_images(self):
        """請求內容省略 indices 或帶 null 都代表打包全部照片：打包文件與 worker payload 的 indices 都是 null"""
        for case_name, fields in (("omitted", {}), ("null", {"indices": None})):
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                backend.s3.seed_json(job_key(JOB_ID), completed_job_document())

                response = self.call_packager(backend, create_package_event(JOB_ID, **fields))

                self.assertEqual(response["statusCode"], 202)
                package_id = response_body(response)["package_id"]
                self.assert_response(response, 202, {"package_id": package_id, "status": "processing"})
                self.assertIsNone(backend.s3.read_json(package_state_key(package_id))["indices"])
                payloads = [invocation.payload for invocation in backend.lambda_client.invocations]
                self.assertEqual(payloads, [worker_event(package_id, JOB_ID, None)])

    # spectra-scenario: backend-image-packaging / Create a new package job
    def test_create_a_package_that_expires_180_seconds_after_it_is_created(self):
        """現在時間是 1900000000，為 [0, 2] 建立新打包：打包文件的 created_at 是 1900000000、expires_at 是 1900000180

        整份打包文件的欄位剛好是 package_id、status、job_id、indices、cache_key、result、created_at、expires_at，
        快取索引指向同一個打包，兩份文件都在派送 package worker 之前寫入。
        """
        backend = install_backend_fakes(self)
        backend.s3.seed_json(job_key(JOB_ID), completed_job_document())
        self.clock.set(CREATION_TIME)

        response = self.call_packager(backend, create_package_event(JOB_ID, indices=[0, 2]))

        self.assertEqual(response["statusCode"], 202)
        package_id = response_body(response)["package_id"]
        state_key = package_state_key(package_id)
        document = backend.s3.read_json(state_key)
        # 快取鍵不在測試裡重算，從後端寫入的文件讀出，只確認格式
        cache_key = document["cache_key"]
        self.assertRegex(cache_key, r"\A[0-9a-f]{16}\Z")
        expected_document = {
            "package_id": package_id,
            "status": "processing",
            "job_id": JOB_ID,
            "indices": [0, 2],
            "cache_key": cache_key,
            "result": None,
            "created_at": 1_900_000_000,
            "expires_at": EXPECTED_EXPIRES_AT,
        }
        self.assertEqual(document, expected_document)
        # 兩個時間欄位都是整數：1900000000.0 與 1900000000 比較時相等，所以另外檢查型別
        self.assertIs(type(document["created_at"]), int)
        self.assertIs(type(document["expires_at"]), int)
        index_key = cache_index_key(cache_key)
        self.assertEqual(backend.s3.read_json(index_key), {"package_id": package_id})
        # 兩份文件都先寫入，worker 才被派送
        self.assertEqual(sorted(backend.s3.written_keys()), sorted([state_key, index_key]))
        invocations = backend.lambda_client.invocations
        self.assertEqual(len(invocations), 1)
        for write in backend.s3.calls_to("put_object"):
            self.assertLess(write.sequence, invocations[0].sequence)

    # spectra-scenario: backend-image-packaging / Create a new package job
    def test_store_the_creation_time_in_whole_seconds(self):
        """現在時間帶著小數（1900000000.9）時，created_at 取整數秒 1900000000，expires_at 是 1900000180，兩者都是整數"""
        backend = install_backend_fakes(self)
        backend.s3.seed_json(job_key(JOB_ID), completed_job_document())
        self.clock.set(1_900_000_000.9)

        response = self.call_packager(backend, create_package_event(JOB_ID, indices=[0]))

        self.assertEqual(response["statusCode"], 202)
        document = backend.s3.read_json(package_state_key(response_body(response)["package_id"]))
        self.assertEqual(document["created_at"], 1_900_000_000)
        self.assertEqual(document["expires_at"], EXPECTED_EXPIRES_AT)
        self.assertIs(type(document["created_at"]), int)
        self.assertIs(type(document["expires_at"]), int)


@dataclass(frozen=True)
class RejectionCase:
    """範例表「Rejection message by job kind and status」的一列：事先放進 S3 的任務、任務 ID 與預期的 409 訊息"""

    # 子測試名稱
    name: str
    # 準備函式：把這一列描述的任務放進 S3
    arrange: Callable[[Backend], None]
    # 要打包的任務 ID
    job_id: str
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


# 範例表「Rejection message by job kind and status」四列中的三列：一般任務處理中、AI 任務已失敗、一般任務已失敗；
# 第四列（AI 任務處理中）與 spec 範例表 Package route responses 的 409 那一列相同，寫在 tests/test_resource_routes.py
REJECTION_CASES = (
    RejectionCase(
        name="regular_job_processing",
        arrange=seed_processing_regular_job,
        job_id=JOB_ID,
        message=REGULAR_PROCESSING_MESSAGE,
    ),
    RejectionCase(
        name="ai_job_failed",
        arrange=seed_failed_ai_job,
        job_id=AI_JOB_ID,
        message=AI_FAILED_MESSAGE,
    ),
    RejectionCase(
        name="regular_job_failed",
        arrange=seed_failed_regular_job,
        job_id=JOB_ID,
        message=REGULAR_FAILED_MESSAGE,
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


class PackageRouteFailuresTest(PackagerServiceTestCase):
    """打包路由的規則失敗與不攔截的例外：回固定的狀態碼與訊息，或讓這次呼叫以函式錯誤結束"""

    # spectra-scenario: backend-image-packaging / Reject packaging for an incomplete job
    # spectra-scenario: backend-image-packaging / Reject packaging for an incomplete job / Rejection message by job kind and status
    def test_reject_a_job_that_cannot_be_packaged_with_409(self):
        """三種不能打包的任務各回 409 與依任務種類、狀態決定的訊息；沒有建立打包，也沒有派送 worker"""
        for case in REJECTION_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                case.arrange(backend)
                documents_before = stored_documents(backend)

                response = self.call_packager(backend, create_package_event(case.job_id))

                self.assert_response(response, 409, {"error": case.message})
                self.assertEqual(stored_documents(backend), documents_before)
                # 這些案例事先都沒有放任何打包，所以 packages/ 底下一個東西都不該出現
                self.assertEqual(backend.s3.keys("packages/"), [])
                self.assert_nothing_created(backend)

    # spectra-scenario: backend-image-packaging / Reject indices that are not integers
    # spectra-scenario: backend-image-packaging / Answer the package routes
    # spectra-scenario: backend-image-packaging / Answer the package routes / Package route responses
    def test_report_invalid_indices_without_touching_s3(self):
        """indices 格式錯誤時回 400 與照片選擇格式錯誤的訊息：先驗證格式，所以連任務服務都沒有呼叫，沒有任何 S3 呼叫"""
        for case_name, indices in INVALID_INDICES_VALUES:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                seed_completed_job(backend)

                response = self.call_packager(backend, create_package_event(JOB_ID, indices=indices))

                self.assert_response(response, 400, {"error": INVALID_INDICES_MESSAGE})
                self.assertEqual(backend.lambda_client.sync_invocations, [])
                self.assertEqual(backend.s3.calls, [])
                self.assert_nothing_created(backend)

    # spectra-scenario: backend-image-packaging / Fail without retry when the job service call fails
    # spectra-scenario: backend-image-packaging / Fail without retry when the job service call fails / Failed job service calls
    def test_do_not_catch_a_function_error_of_the_job_service(self):
        """POST /api/packages 讀任務經任務服務：任務服務讀任務時遇到 AccessDenied，打包服務不攔截，也不回任何 HTTP 回應

        任務服務自己以函式錯誤結束，打包服務看到的是 workers.ServiceInvocationError（不再是 S3 的 ClientError），
        同樣原樣往外拋，讓這次呼叫以函式錯誤結束；真正的原因仍留在任務服務那一段的呼叫紀錄裡。
        任務服務只被呼叫一次，沒有重試，沒有查快取、建立打包，也沒有派送 worker。
        """
        backend = install_backend_fakes(self)
        seed_stored_state(backend)
        backend.s3.fail("get_object", job_key(JOB_ID), "AccessDenied", 403)

        with self.assertRaises(workers.ServiceInvocationError):
            backend.handle_event_at(Entry.PACKAGER, create_package_event(JOB_ID))

        sync_calls = backend.lambda_client.sync_invocations
        self.assertEqual([call.function_name for call in sync_calls], [JOB_SERVICE_FUNCTION_NAME])
        self.assertEqual(sync_calls[0].outcome, SYNC_FUNCTION_ERROR)
        self.assertIsInstance(sync_calls[0].error, ClientError)
        self.assertEqual(sync_calls[0].error.response["Error"]["Code"], "AccessDenied")
        self.assertEqual(backend.s3.written_keys(), [])
        self.assertEqual(backend.lambda_client.invocations, [])


# 忽略不屬於打包服務的事件時，印出的那一行紀錄的 event 欄位值
UNSUPPORTED_LOG_EVENT = "event_ignored"
# 同一行紀錄的 reason 欄位值
UNSUPPORTED_LOG_REASON = "unsupported_event"

# 範例表「ignored events」的四列，順序與 spec 相同：兩個舊的內部請求、不是 JSON 物件的事件、requestContext 不是物件的事件
UNSUPPORTED_EVENTS = (
    ("request_package_request", {"op": "request_package", "job_id": "j1", "indices": [0]}),
    ("get_package_request", {"op": "get_package", "package_id": "p1"}),
    ("string_instead_of_object", "requestContext http"),
    ("request_context_is_a_string", {"requestContext": "http"}),
)

# 補充的被忽略事件：不管事件長什麼樣子都一樣被忽略，入口不再看 op 欄位，也不會拋出例外。
# 包括空物件、不是物件的值、op 與識別碼各種型別的內部請求形狀，以及長得像 HTTP 請求卻不是的事件
# （沒有 requestContext、requestContext 沒有 http 物件）
EXTRA_UNSUPPORTED_EVENTS = (
    ("empty_object", {}),
    ("null_event", None),
    ("list_event", [{"op": "request_package", "job_id": "abc"}]),
    ("number_event", 42),
    ("unknown_op", {"op": "delete_package", "package_id": "p1"}),
    ("op_in_other_case", {"op": "REQUEST_PACKAGE", "job_id": "abc"}),
    ("null_op", {"op": None, "job_id": "abc"}),
    ("list_op", {"op": ["request_package"], "job_id": "abc"}),
    ("object_op", {"op": {"name": "get_package"}, "package_id": "p1"}),
    ("request_package_without_job_id", {"op": "request_package"}),
    ("request_package_with_empty_job_id", {"op": "request_package", "job_id": ""}),
    ("get_package_with_numeric_package_id", {"op": "get_package", "package_id": 42}),
    ("request_context_without_http", {"requestContext": {}}),
    ("http_is_a_string", {"requestContext": {"http": "GET"}}),
    ("http_is_null", {"requestContext": {"http": None}}),
    ("request_context_is_a_list", {"requestContext": ["http"]}),
    ("route_key_without_context", {"routeKey": "POST /api/packages", "rawPath": "/api/packages", "body": "{}"}),
)


def unsupported_event_logs(output: str) -> list[dict[str, Any]]:
    """從擷取到的標準輸出文字裡，挑出所有 event_ignored 紀錄，解析成 dict 後依印出的順序回傳"""
    return [json.loads(line) for line in event_json_lines(output, UNSUPPORTED_LOG_EVENT)]


class UnsupportedEventsTest(PackagerServiceTestCase):
    """打包服務不處理的事件（內部請求、不是物件的事件等）：忽略並印出一行 event_ignored 紀錄，回傳 None"""

    def assert_unsupported_event_ignored(self, event: Any):
        """檢查入口忽略這個事件：回傳 None、不拋例外、印出剛好一行紀錄，S3 與函式都沒有被碰過

        標準輸出裡只有一行 event_ignored 紀錄，整個內容就是 event 與 reason 兩個欄位，所以紀錄多帶任何欄位
        （例如把事件的內容記進去），或是印了零行、兩行，都會失敗。S3 完全沒有被呼叫、沒有同步或非同步呼叫任何函式，
        已保存的文件也沒有改動。

        Args:
            event (Any): 交給打包服務入口的事件
        """
        backend = install_backend_fakes(self)
        seed_stored_state(backend)
        documents_before = stored_documents(backend)

        with contextlib.redirect_stdout(io.StringIO()) as output:
            result = backend.handle_event_at(Entry.PACKAGER, event)

        self.assertIsNone(result)
        expected_log = {"event": UNSUPPORTED_LOG_EVENT, "reason": UNSUPPORTED_LOG_REASON}
        self.assertEqual(unsupported_event_logs(output.getvalue()), [expected_log])
        self.assertEqual(backend.s3.calls, [])
        self.assertEqual(backend.lambda_client.invocations, [])
        self.assertEqual(backend.lambda_client.sync_invocations, [])
        self.assertEqual(stored_documents(backend), documents_before)

    # spectra-scenario: backend-image-packaging / Ignore events the packaging service does not serve
    # spectra-scenario: backend-image-packaging / Ignore events the packaging service does not serve / ignored events
    def test_ignore_the_events_in_the_spec(self):
        """spec 範例表的四種事件都被忽略：回傳 None，印一行 event_ignored，沒有任何 S3 呼叫，也沒有函式呼叫"""
        for case_name, event in UNSUPPORTED_EVENTS:
            with self.subTest(case_name=case_name):
                self.assert_unsupported_event_ignored(event)

    # spectra-scenario: backend-image-packaging / Ignore events the packaging service does not serve
    def test_ignore_other_events_whatever_their_shape(self):
        """補充的事件（空物件、不是物件、op 與識別碼的各種型別、長得像 HTTP 請求卻不是的事件）一律被忽略，不拋出例外"""
        for case_name, event in EXTRA_UNSUPPORTED_EVENTS:
            with self.subTest(case_name=case_name):
                self.assert_unsupported_event_ignored(event)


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
    (
        "async_worker_null_with_op",
        {"_async_worker": None, "op": "request_package", "job_id": JOB_ID},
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

        這樣的事件即使同時帶了 op 與識別碼，也先當成 worker 事件，所以印的是 worker_event_ignored，不是 event_ignored。
        類型是清單的那一筆，紀錄的原因是 invalid_type，worker_type 是 null；其餘都是 not_accepted。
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
        """POST /api/packages 派送的 worker 事件再交給打包服務的入口：打包離開 processing，GET 查詢回 200 與 completed"""
        backend = install_backend_fakes(self)
        backend.s3.seed_json(job_key(JOB_ID), completed_job_document())
        serve_images(backend)
        requested = self.call_packager(backend, create_package_event(JOB_ID))
        self.assertEqual(requested["statusCode"], 202)
        package_id = response_body(requested)["package_id"]
        dispatched = backend.lambda_client.invocations
        self.assertEqual(len(dispatched), 1)
        self.clock.set(WORKER_TIME)

        result = backend.handle_event_at(Entry.PACKAGER, dispatched[0].payload)

        self.assertIsNone(result)
        queried = self.call_packager(backend, query_package_event(package_id))
        self.assertEqual(queried["statusCode"], 200)
        download_url = response_body(queried)["download_url"]
        expected_body = {
            "package_id": package_id,
            "status": "completed",
            "download_url": download_url,
            "file_count": len(IMAGE_URLS),
            "file_size": len(backend.s3.read_bytes(package_zip_key(package_id))),
        }
        self.assert_response(queried, 200, expected_body, is_status_route=True)
        self.assertIn(package_zip_key(package_id), download_url)
        self.assertEqual(len(backend.lambda_client.invocations), 1)


class PackageRepositoryTest(unittest.TestCase):
    """packager.repository 直接讀寫打包文件：建立時只照呼叫端給的時間寫入，以及帶 ETag 的讀取與條件寫入"""

    # spectra-scenario: backend-image-packaging / Create a new package job
    def test_create_package_stores_the_given_times_without_reading_the_clock(self):
        """建立打包時 created_at 與 expires_at 原樣寫進打包文件，不取現在時間；其餘欄位照舊，快取索引指向它"""
        backend = install_backend_fakes(self)
        # 現在時間刻意和呼叫端給的時間不同：寫進文件的是呼叫端給的值
        freeze_time(self, NOW)

        package_id = repository.create_package(
            JOB_ID,
            [0, 2],
            STORED_CACHE_KEY,
            created_at=CREATION_TIME,
            expires_at=EXPECTED_EXPIRES_AT,
        )

        expected_document = {
            "package_id": package_id,
            "status": "processing",
            "job_id": JOB_ID,
            "indices": [0, 2],
            "cache_key": STORED_CACHE_KEY,
            "result": None,
            "created_at": 1_900_000_000,
            "expires_at": 1_900_000_180,
        }
        self.assertEqual(backend.s3.read_json(package_state_key(package_id)), expected_document)
        self.assertEqual(backend.s3.read_json(cache_index_key(STORED_CACHE_KEY)), {"package_id": package_id})

    def test_create_package_takes_the_times_only_by_keyword(self):
        """created_at 與 expires_at 用位置參數傳入會失敗：兩個整數放反的錯誤不會默默通過，也沒有寫入任何東西"""
        backend = install_backend_fakes(self)

        with self.assertRaises(TypeError):
            repository.create_package(JOB_ID, [0], STORED_CACHE_KEY, CREATION_TIME, EXPECTED_EXPIRES_AT)

        self.assertEqual(backend.s3.calls, [])

    def test_create_package_rejects_times_that_are_not_whole_seconds(self):
        """created_at 或 expires_at 是小數、布林值、字串或 None 時拋出 TypeError，沒有寫入任何東西"""
        invalid_times = (
            ("float", 1_900_000_000.5),
            ("bool", True),
            ("string", "1900000000"),
            ("none", None),
        )
        for case_name, invalid_time in invalid_times:
            for field_name in ("created_at", "expires_at"):
                with self.subTest(case_name=case_name, field_name=field_name):
                    backend = install_backend_fakes(self)
                    times = {"created_at": CREATION_TIME, "expires_at": EXPECTED_EXPIRES_AT}
                    times[field_name] = invalid_time

                    with self.assertRaises(TypeError) as raised:
                        repository.create_package(JOB_ID, [0], STORED_CACHE_KEY, **times)

                    self.assertIn(field_name, str(raised.exception))
                    self.assertEqual(backend.s3.calls, [])

    def test_create_package_rejects_a_deadline_that_is_not_after_the_creation_time(self):
        """expires_at 等於或早於 created_at（例如兩個值放反）時拋出 ValueError，沒有寫入任何東西"""
        for case_name, created_at, expires_at in (
            ("same_second", CREATION_TIME, CREATION_TIME),
            ("swapped", EXPECTED_EXPIRES_AT, CREATION_TIME),
        ):
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)

                with self.assertRaises(ValueError):
                    repository.create_package(
                        JOB_ID,
                        [0],
                        STORED_CACHE_KEY,
                        created_at=created_at,
                        expires_at=expires_at,
                    )

                self.assertEqual(backend.s3.calls, [])

    def test_read_a_stored_package_with_its_etag(self):
        """讀到存在的打包文件：回傳文件內容與 S3 目前的 ETag"""
        backend = install_backend_fakes(self)
        stored = package_document(WORKER_PACKAGE_ID, JOB_ID, [0], "processing", None)
        stored["expires_at"] = NOW + 180
        etag = backend.s3.seed_json(package_state_key(WORKER_PACKAGE_ID), stored)

        package, read_etag = repository.read_package_with_etag(WORKER_PACKAGE_ID)

        self.assertEqual(package, stored)
        self.assertEqual(read_etag, etag)

    def test_read_a_missing_package_returns_nothing(self):
        """打包文件不存在時回傳 (None, None)，不拋例外"""
        install_backend_fakes(self)

        self.assertEqual(repository.read_package_with_etag(WORKER_PACKAGE_ID), (None, None))

    def test_read_a_package_does_not_hide_other_s3_errors(self):
        """讀取時 S3 回 AccessDenied 這類不是「不存在」的錯誤：照常往外拋，不當成打包不存在"""
        backend = install_backend_fakes(self)
        backend.s3.fail("get_object", package_state_key(WORKER_PACKAGE_ID), "AccessDenied", 403)

        with self.assertRaises(ClientError) as raised:
            repository.read_package_with_etag(WORKER_PACKAGE_ID)

        self.assertEqual(raised.exception.response["Error"]["Code"], "AccessDenied")

    def test_write_a_package_when_the_etag_still_matches(self):
        """文件在讀取之後沒被改過：用讀到的 ETag 寫入成功，S3 上的文件是新內容，寫入帶著 IfMatch 條件"""
        backend = install_backend_fakes(self)
        key = package_state_key(WORKER_PACKAGE_ID)
        backend.s3.seed_json(key, package_document(WORKER_PACKAGE_ID, JOB_ID, [0], "processing", None))
        package, etag = repository.read_package_with_etag(WORKER_PACKAGE_ID)
        package["status"] = "failed"
        package["result"] = {"error": PACKAGE_FAILURE_MESSAGE}

        repository.write_package_if_match(WORKER_PACKAGE_ID, package, etag)

        self.assertEqual(backend.s3.read_json(key), package)
        writes = backend.s3.calls_to("put_object", key)
        self.assertEqual(len(writes), 1)
        self.assertEqual(writes[0].params["IfMatch"], etag)
        # 寫入之後文件換了新的 ETag
        self.assertNotEqual(backend.s3.objects[key].etag, etag)

    def test_refuse_to_write_a_package_that_was_updated_after_it_was_read(self):
        """文件在讀取之後被別人改過：拋出 repository.ConditionalWriteConflict，S3 上留著別人寫的內容，不被覆蓋"""
        backend = install_backend_fakes(self)
        key = package_state_key(WORKER_PACKAGE_ID)
        backend.s3.seed_json(key, package_document(WORKER_PACKAGE_ID, JOB_ID, [0], "processing", None))
        package, etag = repository.read_package_with_etag(WORKER_PACKAGE_ID)
        # 另一個寫入者搶先把打包標成失敗，S3 上的 ETag 因此改變
        updated_by_other = package_document(
            WORKER_PACKAGE_ID, JOB_ID, [0], "failed", {"error": PACKAGE_FAILURE_MESSAGE}
        )
        other_etag = backend.s3.seed_json(key, updated_by_other)
        package["status"] = "completed"

        with self.assertRaises(repository.ConditionalWriteConflict):
            repository.write_package_if_match(WORKER_PACKAGE_ID, package, etag)

        self.assertEqual(backend.s3.read_json(key), updated_by_other)
        self.assertEqual(backend.s3.objects[key].etag, other_etag)

    def test_refuse_to_write_a_package_that_was_deleted_after_it_was_read(self):
        """文件在讀取之後被刪除：S3 回 NoSuchKey，和被別人改過一樣拋出 ConditionalWriteConflict，不會重新建立文件"""
        backend = install_backend_fakes(self)
        key = package_state_key(WORKER_PACKAGE_ID)
        backend.s3.seed_json(key, package_document(WORKER_PACKAGE_ID, JOB_ID, [0], "processing", None))
        package, etag = repository.read_package_with_etag(WORKER_PACKAGE_ID)
        backend.s3.delete(key)

        with self.assertRaises(repository.ConditionalWriteConflict):
            repository.write_package_if_match(WORKER_PACKAGE_ID, package, etag)

        self.assertNotIn(key, backend.s3.keys())

    def test_write_a_package_does_not_turn_other_s3_errors_into_a_conflict(self):
        """條件寫入時 S3 回的錯誤不是衝突：照常往外拋，不會被當成 ConditionalWriteConflict

        兩種都試：沒有權限（AccessDenied），以及儲存桶不存在（NoSuchBucket）；後者和物件不存在一樣是 HTTP 404，但它是設定錯誤。
        """
        for code, http_status in (("AccessDenied", 403), ("NoSuchBucket", 404)):
            with self.subTest(code=code):
                backend = install_backend_fakes(self)
                key = package_state_key(WORKER_PACKAGE_ID)
                stored = package_document(WORKER_PACKAGE_ID, JOB_ID, [0], "processing", None)
                backend.s3.seed_json(key, stored)
                package, etag = repository.read_package_with_etag(WORKER_PACKAGE_ID)
                backend.s3.fail("put_object", key, code, http_status)

                with self.assertRaises(ClientError) as raised:
                    repository.write_package_if_match(WORKER_PACKAGE_ID, package, etag)

                self.assertEqual(raised.exception.response["Error"]["Code"], code)
                self.assertEqual(backend.s3.read_json(key), stored)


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
