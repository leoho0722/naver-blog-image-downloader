"""共用 AI 任務的 Python ZIP 打包測試。

打包請求（POST /api/packages）與 worker 事件直接交給打包服務的 Lambda 入口（packager_app.lambda_handler），
不經照片函式；只有最後一個測試為了確認每個背景呼叫送到正確的函式，另外把一般任務的提交交給任務服務的入口。
S3、Lambda 與圖片下載都是記憶體替身，不會連到真正的 AWS，也不會連到 Naver。
"""

import io
import os
import unittest
import zipfile
from unittest import mock

from flow_fakes import S3Call, api_request, freeze_time, response_body, s3_client_error
from flow_wiring import (
    EXTRACTION_FUNCTION_NAME,
    PACKAGER_FUNCTION_ARN,
    PRODUCTION_IMAGE_HOSTS,
    Backend,
    Entry,
    install_backend_fakes,
)

from data_models import JobStatus, PackageStatus

# 核准的圖片主機清單：打包 worker 只會從這些主機下載圖片，和正式模板的 IMAGE_HOSTS 相同（三個主機）
APPROVED_HOSTS = PRODUCTION_IMAGE_HOSTS
# 每個測試固定的現在時間（UTC 秒）：expires_at 是 999 的任務已逾期，是 2_000 的任務還沒逾期
NOW = 1_000
# 測試用的 AI 任務 ID
AI_JOB_ID = "ai-job-1"
# 直接送 worker 事件的測試所使用的打包 ID：事先在 S3 放好它的 processing 打包文件
WORKER_PACKAGE_ID = "package-1"
# 事先放進 S3 的 processing 打包文件所保存的快取鍵，格式與後端產生的相同（16 個小寫十六進位字元）
PACKAGE_CACHE_KEY = "0123456789abcdef"
# 快取索引在 S3 的 key 前綴
CACHE_INDEX_PREFIX = "packages/cache/"
# AI 任務還在處理中時，打包請求或 worker 保存的拒絕訊息
PROCESSING_MESSAGE = "AI 解析尚未完成，請稍後再試。"
# AI 任務已經失敗（含逾期）時，打包請求或 worker 保存的拒絕訊息
FAILED_MESSAGE = "AI 解析已失敗，無法打包，請重新提交文章。"
# AI 任務的到期時間無法解析時，打包請求或 worker 保存的錯誤訊息
MALFORMED_MESSAGE = "任務資料格式錯誤，無法打包。"
# 打包請求的 indices 不是整數陣列時，預期收到的錯誤訊息
INVALID_INDICES_MESSAGE = "照片選擇格式錯誤，請重新選擇照片後再試一次。"
# 不是「整數陣列」的 indices：陣列裡混入字串、布林值、浮點數，以及整個不是陣列的字串與單一整數
INVALID_INDICES_CASES = (
    ("string_element", [0, "2"]),
    ("boolean_element", [True]),
    ("comma_separated_string", "0,2"),
    ("float_element", [0, 2.0]),
    ("bare_integer", 2),
)
# 含超出範圍索引的打包請求：-100 與 7 對只有 3 張照片的相簿都超出範圍，0 與 2 是有效的第 1、3 張
OUT_OF_RANGE_INDICES = [0, -100, 2, 7]
# 上面的請求預期打包出的檔名：第 1 張用原始檔名，第 3 張網址沒有檔名，依相簿位置 3 命名
EXPECTED_RANGE_ZIP_NAMES = ["first.jpg", "photo_3.jpg"]
# 含負數索引的打包請求：-1 不是「最後一張」而是超出範圍要略過，1 是有效的第 2 張
NEGATIVE_INDICES = [-1, 1]
# 上面的請求預期打包出的檔名：第 2 張網址沒有檔名，依相簿位置 2 命名（不是選取範圍內的第 1 個 photo_1.jpg）
EXPECTED_NEGATIVE_ZIP_NAMES = ["photo_2.jpg"]
# 到期時間 expires_at 無法解析的三種情況：欄位缺失、內容是字串、內容是布林值
MALFORMED_EXPIRES_AT_CASES = (
    ("missing", {}),
    ("text", {"expires_at": "not-a-number"}),
    ("boolean", {"expires_at": True}),
)
# 逾期收斂的條件寫入每次都被其他寫入搶先時，後端嘗試寫入的次數
CONFLICTED_WRITE_COUNT = 3
# 條件寫入被搶先三次後，後端為了決定拒絕訊息而重讀任務文件，這是任務文件的第幾次讀取（也是總共讀了幾次）：
# 第 1 次是第一次讀取，第 2 到 4 次是每次被搶先後的重讀，第 5 次是三次都被搶先後的最後一次重讀，第 6 次才是這一次
REJECTION_JOB_READ_NUMBER = 6
# 建立打包的路由鍵：打包服務依事件的 routeKey 找到處理函式
PACKAGE_CREATE_ROUTE_KEY = "POST /api/packages"
# 建立打包的請求路徑：放進事件的 rawPath 與 requestContext.http.path，和 API Gateway 送來的事件一致
PACKAGE_CREATE_PATH = "/api/packages"
# 提交一般任務的路由鍵：任務服務依事件的 routeKey 找到處理函式
SUBMISSION_ROUTE_KEY = "POST /api/photos"
# 提交一般任務時帶的 Idempotency-Key：小寫的標準 UUID（版本 4、變體 8），任務服務把它當成新任務的 job_id
SUBMISSION_KEY = "00000000-0000-4000-8000-000000000021"


def job_key(job_id: str) -> str:
    """回傳任務文件在 S3 的 key"""
    return f"jobs/{job_id}/{job_id}_results.json"


def package_state_key(package_id: str) -> str:
    """回傳打包文件在 S3 的 key"""
    return f"packages/{package_id}/{package_id}_results.json"


def package_zip_key(package_id: str) -> str:
    """回傳打包 ZIP 在 S3 的 key"""
    return f"packages/{package_id}/images.zip"


def package_create_event(body: dict) -> dict:
    """組出 POST /api/packages 的 API Gateway 事件，請求內容就是 body"""
    return api_request(body, path=PACKAGE_CREATE_PATH, method="POST", route_key=PACKAGE_CREATE_ROUTE_KEY)


def request_package(backend: Backend, job_id: str, indices: object = None) -> dict:
    """把 POST /api/packages 事件直接交給打包服務的入口，回傳入口的回傳值（HTTP 回應）

    Args:
        backend (Backend): 已接上替身的後端
        job_id (str): 要打包的任務 ID
        indices (object): 要打包的照片位置；None 時不帶這個欄位，代表打包全部照片；
            其他值（包括格式不對的值）原樣放進請求內容
    """
    body = {"job_id": job_id}
    if indices is not None:
        body["indices"] = indices
    return backend.handle_event_at(Entry.PACKAGER, package_create_event(body))


def completed_ai_job(image_urls: list[str]) -> dict:
    """組出已完成、尚未逾期的 AI 任務文件，它保存的圖片網址就是 image_urls"""
    return {
        "job_id": AI_JOB_ID,
        "parser": "ai",
        "status": JobStatus.COMPLETED,
        "expires_at": 2_000,
        "result": {"image_urls": image_urls},
    }


def processing_package_document(package_id: str, job_id: str, indices: list[int] | None) -> dict:
    """組出剛建立、還在處理中的打包文件

    真實的打包文件在文件不存在時不會被建立，所以直接送 worker 事件的測試要先把它放進 S3，worker 才有文件可以更新。
    """
    return {
        "package_id": package_id,
        "status": PackageStatus.PROCESSING,
        "job_id": job_id,
        "indices": indices,
        "cache_key": PACKAGE_CACHE_KEY,
        "result": None,
        "created_at": NOW,
    }


def run_package_worker(backend: Backend, job_id: str, indices: list[int] | None = None):
    """先在 S3 放好 processing 的打包文件，再把 package worker 事件直接交給 Lambda 入口

    indices 是 None 時事件不帶這個欄位，代表打包全部照片。
    """
    event = {"_async_worker": True, "_worker_type": "package", "package_id": WORKER_PACKAGE_ID, "job_id": job_id}
    if indices is not None:
        event["indices"] = indices
    package_document = processing_package_document(WORKER_PACKAGE_ID, job_id, indices)
    backend.s3.seed_json(package_state_key(WORKER_PACKAGE_ID), package_document)
    backend.handle_event(event)


def open_zip(backend: Backend, package_id: str) -> zipfile.ZipFile:
    """讀出 S3 上這個打包的 ZIP 並打開，供檢查檔名與內容"""
    return zipfile.ZipFile(io.BytesIO(backend.s3.read_bytes(package_zip_key(package_id))))


def arrange_write_conflict(backend: Backend, reread_fields: dict | None) -> str:
    """放入一份已逾期的處理中 AI 任務，並讓逾期收斂的條件寫入每次都被其他寫入搶先，回傳任務文件放入時的 ETag

    後端讀取這份任務文件的次序：
    - 第 1 次：入口或 worker 第一次讀任務
    - 第 2 到 4 次：每次條件寫入被搶先後的重讀
    - 第 5 次：三次都被搶先後的最後一次重讀；任務仍然逾期，所以後端判定持續競爭
    - 第 6 次：後端為了決定拒絕訊息而再讀一次
    第 6 次讀取之前，任務已被其他寫入者改成 reread_fields（None 代表任務已不存在）。
    """
    base_job = {
        "job_id": AI_JOB_ID,
        "parser": "ai",
        "status": JobStatus.PROCESSING,
        "expires_at": 999,
        "result": None,
    }
    key = job_key(AI_JOB_ID)
    job_reads = 0

    def race_on_every_conditional_write(s3, operation, target_key, params, _call_number):
        """只處理任務文件：每次條件寫入都被搶先，第 6 次讀取之前把任務改成重讀時的樣子"""
        nonlocal job_reads
        if target_key != key:
            return
        if operation == "get_object":
            job_reads += 1
            if job_reads == REJECTION_JOB_READ_NUMBER:
                if reread_fields is None:
                    s3.delete(key)
                else:
                    s3.seed_json(key, {**base_job, **reread_fields})
        elif operation == "put_object" and params.get("IfMatch") is not None:
            raise s3_client_error("PreconditionFailed", 412, "put_object")

    etag = backend.s3.seed_json(key, base_job)
    backend.s3.before_operation = race_on_every_conditional_write
    return etag


def cache_index_reads(backend: Backend) -> list[S3Call]:
    """列出讀取快取索引（packages/cache/ 底下的 key）的 S3 呼叫，也就是查了幾次快取"""
    return [call for call in backend.s3.calls_to("get_object") if call.key.startswith(CACHE_INDEX_PREFIX)]


def package_writes(backend: Backend) -> list[str]:
    """列出寫入 packages/ 底下的 key（含上傳 ZIP），也就是打包文件、快取索引與 ZIP 的所有寫入"""
    return [key for key in backend.s3.written_keys() if key.startswith("packages/")]


def created_package_ids(backend: Backend) -> list[str]:
    """列出被建立的打包 ID：寫入 packages/<id>/<id>_results.json 且內容是 processing 的打包文件，每個 ID 只算一次"""
    package_ids = set()
    for call in backend.s3.calls_to("put_object"):
        if not call.key.startswith("packages/") or call.key.startswith(CACHE_INDEX_PREFIX):
            continue
        document = call.json_body()
        if document.get("status") == PackageStatus.PROCESSING:
            package_ids.add(document["package_id"])
    return sorted(package_ids)


def zip_keys(backend: Backend) -> list[str]:
    """列出 S3 目前所有的打包 ZIP（packages/ 底下的 images.zip）"""
    return [key for key in backend.s3.keys("packages/") if key.endswith("/images.zip")]


class AIJobPackagingTests(unittest.TestCase):
    """AI 任務的打包請求與打包 worker：選取照片、快取、拒絕與失敗的情況"""

    def setUp(self):
        """固定現在時間，逾期判斷與打包文件的建立時間才有確定的值"""
        freeze_time(self, NOW)

    def assert_nothing_packaged(self, backend: Backend):
        """檢查請求被拒絕時沒有留下任何打包痕跡：沒讀快取索引、沒建立打包、沒寫入 packages/、沒派送 worker"""
        self.assertEqual(cache_index_reads(backend), [])
        self.assertEqual(created_package_ids(backend), [])
        self.assertEqual(package_writes(backend), [])
        self.assertEqual(backend.lambda_client.invocations, [])

    def assert_no_download(self, backend: Backend):
        """檢查沒有建立任何下載用的 HTTP 用戶端，也沒有請求任何圖片網址"""
        self.assertEqual(backend.images.client_options, [])
        self.assertEqual(backend.images.requested_urls, [])

    def assert_job_writes(self, backend: Backend, etag: str, expected_writes: int):
        """檢查逾期收斂寫入任務文件的次數，以及任務文件只讀了一次

        已逾期的處理中任務恰好寫入一次，帶的 IfMatch 就是讀取時的 ETag；
        未逾期、已是終態或資料格式錯誤的任務完全沒有寫入。
        """
        key = job_key(AI_JOB_ID)
        writes = backend.s3.calls_to("put_object", key)
        self.assertEqual([call.params.get("IfMatch") for call in writes], [etag] * expected_writes)
        self.assertEqual(len(backend.s3.calls_to("get_object", key)), 1)

    def assert_write_conflict_retries(self, backend: Backend, etag: str):
        """檢查逾期收斂的條件寫入被搶先了 3 次（每次都帶讀取時的 ETag），任務文件總共被讀了 6 次"""
        key = job_key(AI_JOB_ID)
        conditional_writes = [call for call in backend.s3.calls_to("put_object", key) if "IfMatch" in call.params]
        self.assertEqual([call.params["IfMatch"] for call in conditional_writes], [etag] * CONFLICTED_WRITE_COUNT)
        self.assertEqual(len(backend.s3.calls_to("get_object", key)), REJECTION_JOB_READ_NUMBER)

    def assert_package_failed(self, backend: Backend, error: str):
        """檢查 worker 把打包文件標成 failed 並留下指定的錯誤訊息，而且沒有任何 ZIP"""
        package = backend.s3.read_json(package_state_key(WORKER_PACKAGE_ID))
        self.assertEqual(package["status"], PackageStatus.FAILED)
        self.assertEqual(package["result"], {"error": error})
        self.assertEqual(zip_keys(backend), [])
        self.assertEqual(backend.s3.calls_to("upload_file"), [])

    # spectra-scenario: backend-image-packaging / Package all images from a completed job
    # spectra-scenario: backend-image-packaging / Package selected images by indices
    # spectra-scenario: backend-image-packaging / Reuse existing completed package
    # spectra-scenario: backend-image-packaging / No cache match proceeds normally
    # spectra-scenario: backend-image-packaging / Download the first and third photos of a completed Go job
    def test_selected_ai_images_are_zipped_and_same_indices_in_any_order_hit_cache(self):
        """依選取的索引只打包那些照片，沒有選取時打包全部；同一組索引換個順序再請求時命中快取，不重新打包"""
        image_names = ["first.jpg", "omitted.jpg", "third.jpg"] + [f"photo-{index + 1}.jpg" for index in range(3, 10)]
        image_urls = [
            f"https://{'postfiles.pstatic.net' if index % 2 == 0 else 'mblogthumb-phinf.pstatic.net'}/article/{name}"
            for index, name in enumerate(image_names)
        ]
        self.assertEqual(len(image_urls), 10)
        image_contents = {
            url: f"photo-content-{index}".encode() + bytes([index]) * 256 for index, url in enumerate(image_urls)
        }
        backend = install_backend_fakes(self)
        self.enterContext(mock.patch.dict(os.environ, {"IMAGE_HOSTS": APPROVED_HOSTS}))
        backend.s3.seed_json(job_key(AI_JOB_ID), completed_ai_job(image_urls))
        for url, content in image_contents.items():
            backend.images.serve(url, content)
        requested_urls = backend.images.requested_urls

        def submit_and_process(indices):
            response = request_package(backend, AI_JOB_ID, indices)
            body = response_body(response)
            self.assertEqual(response["statusCode"], 202)
            self.assertEqual(body["status"], PackageStatus.PROCESSING)
            self.assertTrue(body["package_id"])

            invocation = backend.lambda_client.invocations[-1].payload
            self.assertEqual(invocation["indices"], indices)
            backend.run_dispatched_workers()
            self.assertEqual(
                backend.s3.read_json(package_state_key(body["package_id"]))["status"],
                PackageStatus.COMPLETED,
            )
            return body

        first_request_count = len(requested_urls)
        first_body = submit_and_process([0, 2])
        package_id = first_body["package_id"]
        self.assertCountEqual(requested_urls[first_request_count:], [image_urls[0], image_urls[2]])
        with open_zip(backend, package_id) as archive:
            self.assertEqual(archive.namelist(), ["first.jpg", "third.jpg"])
            self.assertEqual(archive.read("first.jpg"), image_contents[image_urls[0]])
            self.assertEqual(archive.read("third.jpg"), image_contents[image_urls[2]])

        second_response = request_package(backend, AI_JOB_ID, [2, 0])
        self.assertEqual(len(requested_urls), first_request_count + 2)

        selected_request_count = len(requested_urls)
        selected_body = submit_and_process([0, 2, 4])
        selected_id = selected_body["package_id"]
        self.assertCountEqual(
            requested_urls[selected_request_count:],
            [image_urls[0], image_urls[2], image_urls[4]],
        )
        with open_zip(backend, selected_id) as archive:
            self.assertEqual(archive.namelist(), [image_names[0], image_names[2], image_names[4]])
            for index in (0, 2, 4):
                self.assertEqual(archive.read(image_names[index]), image_contents[image_urls[index]])

        all_request_count = len(requested_urls)
        all_body = submit_and_process(None)
        all_id = all_body["package_id"]
        self.assertCountEqual(requested_urls[all_request_count:], image_urls)
        with open_zip(backend, all_id) as archive:
            self.assertEqual(archive.namelist(), image_names)
            for name, url in zip(image_names, image_urls, strict=True):
                self.assertEqual(archive.read(name), image_contents[url])

        second_body = response_body(second_response)
        self.assertEqual(second_response["statusCode"], 200)
        self.assertEqual(second_body["package_id"], first_body["package_id"])
        stored_download_url = backend.s3.read_json(package_state_key(package_id))["result"]["download_url"]
        self.assertNotEqual(second_body["download_url"], stored_download_url)
        # 四次請求各讀一次快取索引；只有三次沒有命中，所以只建立了三個打包，也只派送了三次
        self.assertEqual(len(cache_index_reads(backend)), 4)
        self.assertEqual(created_package_ids(backend), sorted([package_id, selected_id, all_id]))
        self.assertEqual(len(backend.lambda_client.invocations), 3)

    # spectra-scenario: backend-image-packaging / Reject packaging for an incomplete job
    # spectra-scenario: backend-image-packaging / Reject packaging for an incomplete job / Rejection message by job kind and status
    # spectra-scenario: backend-image-packaging / Answer the package routes
    # spectra-scenario: backend-image-packaging / Answer the package routes / Package route responses
    def test_incomplete_expired_and_failed_ai_jobs_are_rejected_before_cache_or_dispatch(self):
        """處理中、已逾期與已失敗的任務在讀快取與派送之前就被拒絕；只有已逾期的任務會被寫成失敗"""
        # 最後一欄是逾期收斂寫入任務文件的次數：只有已逾期的處理中任務會被寫成 failed
        cases = (
            ("processing", 2_000, JobStatus.PROCESSING, PROCESSING_MESSAGE, 0),
            ("expired", 999, JobStatus.FAILED, FAILED_MESSAGE, 1),
            ("failed", 999, JobStatus.FAILED, FAILED_MESSAGE, 0),
        )

        for case_name, expires_at, expected_status, expected_message, expected_job_writes in cases:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                status = JobStatus.FAILED if case_name == "failed" else JobStatus.PROCESSING
                job = {
                    "job_id": AI_JOB_ID,
                    "parser": "ai",
                    "status": status,
                    "expires_at": expires_at,
                    "result": {"errors": ["解析失敗"]} if status == JobStatus.FAILED else None,
                }
                job_etag = backend.s3.seed_json(job_key(AI_JOB_ID), job)

                response = request_package(backend, AI_JOB_ID, [0, 2])

                self.assertEqual(response["statusCode"], 409)
                self.assertEqual(response_body(response), {"error": expected_message})
                self.assertEqual(backend.s3.read_json(job_key(AI_JOB_ID))["status"], expected_status)
                self.assert_job_writes(backend, job_etag, expected_job_writes)
                self.assert_nothing_packaged(backend)

    # spectra-scenario: backend-image-packaging / Reject packaging for an incomplete job
    # spectra-scenario: backend-image-packaging / Reject packaging for an incomplete job / Rejection message by job kind and status
    def test_write_conflict_rejection_message_follows_the_reread_job_status(self):
        """逾期收斂的寫入被搶先時重讀任務，拒絕的說明依重讀到的狀態決定"""
        cases = (
            ("reread_processing", {"status": JobStatus.PROCESSING, "expires_at": 999}, PROCESSING_MESSAGE),
            ("reread_failed", {"status": JobStatus.FAILED, "result": {"errors": ["解析失敗"]}}, FAILED_MESSAGE),
            ("reread_missing", None, PROCESSING_MESSAGE),
        )

        for case_name, reread_fields, expected_message in cases:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                job_etag = arrange_write_conflict(backend, reread_fields)

                response = request_package(backend, AI_JOB_ID)

                self.assertEqual(response["statusCode"], 409)
                self.assertEqual(response_body(response), {"error": expected_message})
                self.assert_write_conflict_retries(backend, job_etag)
                self.assert_no_download(backend)
                self.assert_nothing_packaged(backend)

    # spectra-scenario: backend-image-packaging / Package worker triggered by async invoke
    # spectra-scenario: backend-image-packaging / Reject packaging for an incomplete job / Rejection message by job kind and status
    def test_package_worker_does_not_download_unfinished_or_failed_ai_jobs(self):
        """打包 worker 遇到處理中、已逾期或已失敗的任務時不下載任何照片，打包記成失敗"""
        # 最後一欄是逾期收斂寫入任務文件的次數：只有已逾期的處理中任務會被寫成 failed
        cases = (
            ("processing", 2_000, JobStatus.PROCESSING, PROCESSING_MESSAGE, 0),
            ("expired", 999, JobStatus.FAILED, FAILED_MESSAGE, 1),
            ("failed", 999, JobStatus.FAILED, FAILED_MESSAGE, 0),
        )

        for case_name, expires_at, expected_status, expected_message, expected_job_writes in cases:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                status = JobStatus.FAILED if case_name == "failed" else JobStatus.PROCESSING
                job = {
                    "job_id": AI_JOB_ID,
                    "parser": "ai",
                    "status": status,
                    "expires_at": expires_at,
                    "result": {"errors": ["解析失敗"]} if status == JobStatus.FAILED else None,
                }
                job_etag = backend.s3.seed_json(job_key(AI_JOB_ID), job)

                run_package_worker(backend, AI_JOB_ID, [0, 2])

                self.assert_no_download(backend)
                self.assertEqual(backend.s3.read_json(job_key(AI_JOB_ID))["status"], expected_status)
                self.assert_job_writes(backend, job_etag, expected_job_writes)
                self.assert_package_failed(backend, expected_message)

    # spectra-scenario: backend-image-packaging / Package worker triggered by async invoke
    # spectra-scenario: backend-image-packaging / Reject packaging for an incomplete job / Rejection message by job kind and status
    def test_package_worker_failure_message_follows_the_reread_job_status_after_write_conflict(self):
        """打包 worker 的逾期收斂寫入被搶先時重讀任務，失敗說明依重讀到的狀態決定"""
        cases = (
            ("reread_processing", {"status": JobStatus.PROCESSING, "expires_at": 999}, PROCESSING_MESSAGE),
            ("reread_failed", {"status": JobStatus.FAILED, "result": {"errors": ["解析失敗"]}}, FAILED_MESSAGE),
            ("reread_missing", None, PROCESSING_MESSAGE),
        )

        for case_name, reread_fields, expected_message in cases:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                job_etag = arrange_write_conflict(backend, reread_fields)

                run_package_worker(backend, AI_JOB_ID)

                self.assert_write_conflict_retries(backend, job_etag)
                self.assert_no_download(backend)
                self.assert_package_failed(backend, expected_message)
                self.assertEqual(backend.lambda_client.invocations, [])

    # spectra-scenario: backend-image-packaging / Report malformed AI job data when packaging
    def test_package_request_returns_500_with_only_error_when_expires_at_is_malformed(self):
        """任務的 expires_at 格式錯誤時，打包請求回 500，本文只有 error"""
        for case_name, expires_fields in MALFORMED_EXPIRES_AT_CASES:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                job = {
                    "job_id": AI_JOB_ID,
                    "parser": "ai",
                    "status": JobStatus.PROCESSING,
                    "result": None,
                    **expires_fields,
                }
                job_etag = backend.s3.seed_json(job_key(AI_JOB_ID), job)

                response = request_package(backend, AI_JOB_ID, [0, 2])

                self.assertEqual(response["statusCode"], 500)
                self.assertEqual(response_body(response), {"error": MALFORMED_MESSAGE})
                self.assert_job_writes(backend, job_etag, 0)
                self.assertEqual(backend.s3.read_json(job_key(AI_JOB_ID))["status"], JobStatus.PROCESSING)
                self.assert_nothing_packaged(backend)

    # spectra-scenario: backend-image-packaging / Report malformed AI job data when packaging
    def test_package_worker_marks_failed_without_downloading_when_expires_at_is_malformed(self):
        """任務的 expires_at 格式錯誤時，打包 worker 不下載任何照片、不改寫任務，直接把打包記成失敗"""
        for case_name, expires_fields in MALFORMED_EXPIRES_AT_CASES:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                job = {
                    "job_id": AI_JOB_ID,
                    "parser": "ai",
                    "status": JobStatus.PROCESSING,
                    "result": None,
                    **expires_fields,
                }
                job_etag = backend.s3.seed_json(job_key(AI_JOB_ID), job)

                run_package_worker(backend, AI_JOB_ID, [0, 2])

                self.assert_no_download(backend)
                self.assert_job_writes(backend, job_etag, 0)
                # 打包文件只被寫入兩次：一次是 worker 開始時的認領，一次是直接標成 failed 並留下格式錯誤的訊息
                self.assertEqual(len(backend.s3.calls_to("put_object", package_state_key(WORKER_PACKAGE_ID))), 2)
                self.assert_package_failed(backend, MALFORMED_MESSAGE)

    # spectra-scenario: backend-image-packaging / Reject indices that are not integers
    def test_package_request_returns_400_and_creates_nothing_when_indices_are_not_integers(self):
        """indices 不是整數清單時回 400，不留下任何打包痕跡"""
        job = completed_ai_job([f"https://postfiles.pstatic.net/article/photo-{n}.jpg" for n in range(3)])

        for case_name, invalid_indices in INVALID_INDICES_CASES:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                backend.s3.seed_json(job_key(AI_JOB_ID), job)

                response = request_package(backend, AI_JOB_ID, invalid_indices)

                self.assertEqual(response["statusCode"], 400)
                self.assertEqual(response_body(response), {"error": INVALID_INDICES_MESSAGE})
                self.assert_nothing_packaged(backend)

    # spectra-scenario: backend-image-packaging / Skip indices outside the published range
    def test_package_worker_skips_indices_outside_the_published_range_and_packages_the_rest(self):
        """超出已發布照片範圍的索引照常受理，打包 worker 略過它們、打包其餘的照片"""
        image_urls = [
            "https://postfiles.pstatic.net/article/first.jpg",
            "https://mblogthumb-phinf.pstatic.net/article/omitted.jpg",
            # 結尾是斜線、沒有檔名：打包時改用相簿位置命名為 photo_3.jpg
            "https://postfiles.pstatic.net/article/third-photo/",
        ]
        image_contents = {
            url: f"photo-content-{index}".encode() + bytes([index]) * 256 for index, url in enumerate(image_urls)
        }
        backend = install_backend_fakes(self)
        self.enterContext(mock.patch.dict(os.environ, {"IMAGE_HOSTS": APPROVED_HOSTS}))
        backend.s3.seed_json(job_key(AI_JOB_ID), completed_ai_job(image_urls))
        for url, content in image_contents.items():
            backend.images.serve(url, content)

        # 超出範圍的索引仍是整數，提交階段要照常受理並把原始索引交給 worker
        response = request_package(backend, AI_JOB_ID, OUT_OF_RANGE_INDICES)
        self.assertEqual(response["statusCode"], 202)
        package_id = response_body(response)["package_id"]

        invocation = backend.lambda_client.invocations[-1].payload
        self.assertEqual(invocation["indices"], OUT_OF_RANGE_INDICES)
        backend.run_dispatched_workers()

        package = backend.s3.read_json(package_state_key(package_id))
        self.assertEqual(package["status"], PackageStatus.COMPLETED)
        self.assertEqual(package["result"]["file_count"], len(EXPECTED_RANGE_ZIP_NAMES))
        self.assertCountEqual(backend.images.requested_urls, [image_urls[0], image_urls[2]])
        with open_zip(backend, package_id) as archive:
            self.assertEqual(archive.namelist(), EXPECTED_RANGE_ZIP_NAMES)
            self.assertEqual(archive.read("first.jpg"), image_contents[image_urls[0]])
            self.assertEqual(archive.read("photo_3.jpg"), image_contents[image_urls[2]])

    # spectra-scenario: backend-image-packaging / Skip negative indices
    def test_package_worker_skips_negative_indices_instead_of_counting_from_the_end(self):
        """負數索引直接略過，不會像 Python 一樣從結尾倒數"""
        image_urls = [
            "https://postfiles.pstatic.net/article/first.jpg",
            # 結尾是斜線、沒有檔名：打包時改用相簿位置命名為 photo_2.jpg
            "https://postfiles.pstatic.net/article/second-photo/",
            "https://mblogthumb-phinf.pstatic.net/article/third.jpg",
        ]
        image_contents = {
            url: f"photo-content-{index}".encode() + bytes([index]) * 256 for index, url in enumerate(image_urls)
        }
        backend = install_backend_fakes(self)
        self.enterContext(mock.patch.dict(os.environ, {"IMAGE_HOSTS": APPROVED_HOSTS}))
        backend.s3.seed_json(job_key(AI_JOB_ID), completed_ai_job(image_urls))
        for url, content in image_contents.items():
            backend.images.serve(url, content)

        run_package_worker(backend, AI_JOB_ID, NEGATIVE_INDICES)

        package = backend.s3.read_json(package_state_key(WORKER_PACKAGE_ID))
        self.assertEqual(package["status"], PackageStatus.COMPLETED)
        self.assertEqual(package["result"]["file_count"], len(EXPECTED_NEGATIVE_ZIP_NAMES))
        # -1 若被當成「最後一張」，第 3 張也會被下載；這裡只能下載第 2 張
        self.assertEqual(backend.images.requested_urls, [image_urls[1]])
        with open_zip(backend, WORKER_PACKAGE_ID) as archive:
            self.assertEqual(archive.namelist(), EXPECTED_NEGATIVE_ZIP_NAMES)
            self.assertEqual(archive.read("photo_2.jpg"), image_contents[image_urls[1]])

    # spectra-scenario: backend-image-packaging / Package request with missing job_id
    # spectra-scenario: backend-image-packaging / Package request with invalid job_id
    def test_missing_and_unknown_job_ids_keep_existing_responses(self):
        """缺少 job_id 回 400、任務不存在回 404，回應和原本相同，也不留下任何打包痕跡"""
        backend = install_backend_fakes(self)

        missing = backend.handle_event_at(Entry.PACKAGER, package_create_event({}))
        unknown = request_package(backend, "missing-job")

        self.assertEqual(missing["statusCode"], 400)
        self.assertEqual(response_body(missing)["error"], "缺少 job_id 參數")
        self.assertEqual(unknown["statusCode"], 404)
        self.assertEqual(response_body(unknown)["error"], "任務不存在")
        # 只有不存在的任務讀過一次任務文件；缺少 job_id 的請求完全沒有讀取
        self.assertEqual([call.key for call in backend.s3.calls_to("get_object")], [job_key("missing-job")])
        self.assert_nothing_packaged(backend)

    # spectra-scenario: backend-image-packaging / Dispatch the package worker from a new package request
    # spectra-scenario: backend-image-packaging / No cache match proceeds normally
    def test_each_background_invocation_is_sent_to_the_function_that_runs_it(self):
        """擷取 worker 由任務服務以照片函式的名稱派送，打包 worker 由打包服務以打包服務自己的 ARN 派送

        提交直接交給任務服務的入口（照片函式不參與），帶小寫 UUID 的 Idempotency-Key：任務服務以環境變數
        EXTRACTION_FUNCTION_NAME 的名稱非同步呼叫照片函式，事件是 photos worker 並帶著新任務的 job_id。
        打包請求直接交給打包服務的入口：打包服務以它自己 context 裡的 ARN 派送 package worker。
        兩個背景呼叫各送到各自的函式，沒有互相送錯。
        """
        legacy_job = {
            "job_id": "legacy-job",
            "status": JobStatus.COMPLETED,
            "result": {"image_urls": ["https://legacy.example/photo.jpg"]},
        }
        backend = install_backend_fakes(self)
        backend.s3.seed_json(job_key(legacy_job["job_id"]), legacy_job)

        submit_response = backend.handle_event_at(
            Entry.JOB_SERVICE,
            api_request(
                {"blog_url": "https://blog.naver.com/user/1"},
                route_key=SUBMISSION_ROUTE_KEY,
                headers={"Idempotency-Key": SUBMISSION_KEY},
            ),
        )
        package_response = request_package(backend, legacy_job["job_id"])

        self.assertEqual(submit_response["statusCode"], 202)
        self.assertEqual(response_body(submit_response)["job_id"], SUBMISSION_KEY)
        self.assertEqual(package_response["statusCode"], 202)
        invocations = backend.lambda_client.invocations
        self.assertEqual(len(invocations), 2)
        extraction_invocation, package_invocation = invocations
        self.assertEqual(extraction_invocation.function_name, EXTRACTION_FUNCTION_NAME)
        self.assertEqual(extraction_invocation.payload["_worker_type"], "photos")
        self.assertEqual(extraction_invocation.payload["job_id"], SUBMISSION_KEY)
        self.assertEqual(package_invocation.function_name, PACKAGER_FUNCTION_ARN)
        self.assertEqual(package_invocation.payload["_worker_type"], "package")


if __name__ == "__main__":
    unittest.main()
