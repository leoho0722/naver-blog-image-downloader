"""共用 AI 任務的 Python ZIP 打包測試。"""

import io
import json
import os
import unittest
import zipfile
from types import SimpleNamespace
from unittest import mock

import boto3
import httpx

with mock.patch.object(boto3, "client", return_value=object()):
    from routes import photos

from data_models import JobStatus, PackageStatus
from job_store.job import is_ai_job_expired

APPROVED_HOSTS = "postfiles.pstatic.net,mblogthumb-phinf.pstatic.net"
INVOKED_ARN = "arn:aws:lambda:us-east-1:123456789012:function:photos:test"
PROCESSING_MESSAGE = "AI 解析尚未完成，請稍後再試。"
FAILED_MESSAGE = "AI 解析已失敗，無法打包，請重新提交文章。"
MALFORMED_MESSAGE = "AI 任務資料格式錯誤，無法打包。"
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


class FakeJobStore:
    def __init__(self, jobs=None, *, now=1_000):
        self.jobs = dict(jobs or {})
        self.now = now
        self.etag_reads = []
        self.expiry_checks = []
        self.created_blogs = []

    def get_job(self, job_id):
        job = self.jobs.get(job_id)
        return dict(job) if job is not None else None

    def get_job_with_etag(self, job_id):
        job = self.get_job(job_id)
        self.etag_reads.append(job_id)
        return job, '"test-etag"' if job is not None else None

    def expire_ai_job_if_needed(self, job_id, job, etag, now=None):
        self.expiry_checks.append((job_id, etag, now))
        current = dict(job)
        current_now = self.now if now is None else now
        expires_at = current.get("expires_at")
        if (
            current.get("parser") == "ai"
            and current.get("status") == JobStatus.PROCESSING
            and isinstance(expires_at, int)
            and current_now >= expires_at
        ):
            current["status"] = JobStatus.FAILED
            current["result"] = {
                "total_images": 0,
                "successful_downloads": 0,
                "failure_downloads": 0,
                "image_urls": [],
                "errors": ["AI 解析逾時，請重新提交文章。"],
                "elapsed_time": 0.0,
            }
            self.jobs[job_id] = current
        return current

    def create_job(self, blog_url):
        self.created_blogs.append(blog_url)
        job_id = f"submitted-{len(self.created_blogs)}"
        self.jobs[job_id] = {"job_id": job_id, "status": JobStatus.PROCESSING}
        return job_id


class FakePackageStore:
    def __init__(self):
        self.cache_lookups = []
        self.cache_index = {}
        self.packages = {}
        self.zip_objects = {}
        self.created_packages = []
        self.status_updates = []
        self.presign_calls = []

    def find_by_cache_key(self, cache_key):
        self.cache_lookups.append(cache_key)
        package_id = self.cache_index.get(cache_key)
        package = self.packages.get(package_id)
        if package is None or package["status"] != PackageStatus.COMPLETED or package_id not in self.zip_objects:
            return None
        return dict(package)

    def create_package(self, job_id, indices, cache_key):
        package_id = f"package-{len(self.created_packages) + 1}"
        package = {
            "package_id": package_id,
            "job_id": job_id,
            "indices": indices,
            "cache_key": cache_key,
            "status": PackageStatus.PROCESSING,
            "result": None,
        }
        self.packages[package_id] = package
        self.cache_index[cache_key] = package_id
        self.created_packages.append(dict(package))
        return package_id

    def update_package(self, package_id, status, result):
        self.status_updates.append((package_id, status, result))
        package = self.packages.setdefault(package_id, {"package_id": package_id})
        package["status"] = status
        package["result"] = result

    def upload_zip(self, package_id, file_path):
        with open(file_path, "rb") as zip_file:
            self.zip_objects[package_id] = zip_file.read()

    def generate_download_url(self, package_id):
        self.presign_calls.append(package_id)
        return f"https://downloads.example/{package_id}.zip?signature={len(self.presign_calls)}"


class FakeLogStore:
    def save_logs(self, _package_id, _logs):
        pass


def response_body(response):
    return json.loads(response["body"])


def context_with_alias():
    return SimpleNamespace(function_name="photos", invoked_function_arn=INVOKED_ARN)


def job_store_with_write_conflict(reread_fields):
    """建立「逾期收斂一直被其他寫入搶先」的任務庫替身

    呼叫 expire_ai_job_if_needed 時，任務已被其他寫入者改成 reread_fields
    （None 代表任務已不存在），並拋出 RuntimeError，模擬持續競爭。
    """
    base_job = {
        "job_id": "ai-job-1",
        "parser": "ai",
        "status": JobStatus.PROCESSING,
        "expires_at": 999,
        "result": None,
    }
    job_store = FakeJobStore({base_job["job_id"]: base_job}, now=1_000)

    def conflicted_expiry(job_id, _job, etag, now=None):
        job_store.expiry_checks.append((job_id, etag, now))
        if reread_fields is None:
            job_store.jobs.pop(job_id, None)
        else:
            job_store.jobs[job_id] = {**base_job, **reread_fields}
        raise RuntimeError("逾期 AI 任務狀態持續競爭，請重新查詢")

    job_store.expire_ai_job_if_needed = conflicted_expiry
    return job_store


def job_store_with_malformed_expiry(expires_fields):
    """建立「處理中的 AI 任務，到期時間資料格式錯誤」的任務庫替身

    expires_fields 是要併入任務文件的欄位（空 dict 代表沒有 expires_at）。
    expire_ai_job_if_needed 改用正式的到期判斷 is_ai_job_expired，
    讓缺失、字串、布林三種格式錯誤都和真實任務庫一樣拋出 ValueError。
    """
    job = {
        "job_id": "ai-job-1",
        "parser": "ai",
        "status": JobStatus.PROCESSING,
        "result": None,
        **expires_fields,
    }
    job_store = FakeJobStore({job["job_id"]: job}, now=1_000)

    def malformed_expiry(job_id, current_job, etag, now=None):
        job_store.expiry_checks.append((job_id, etag, now))
        is_ai_job_expired(current_job, job_store.now if now is None else now)
        return current_job

    job_store.expire_ai_job_if_needed = malformed_expiry
    return job_store


class AIJobPackagingTests(unittest.TestCase):
    # spectra-scenario: backend-image-packaging / Package all images from a completed job
    # spectra-scenario: backend-image-packaging / Package selected images by indices
    # spectra-scenario: backend-image-packaging / Reuse existing completed package
    # spectra-scenario: backend-image-packaging / No cache match proceeds normally
    # spectra-scenario: backend-image-packaging / Download the first and third photos of a completed Go job
    def test_selected_ai_images_are_zipped_and_same_indices_in_any_order_hit_cache(self):
        image_names = ["first.jpg", "omitted.jpg", "third.jpg"] + [f"photo-{index + 1}.jpg" for index in range(3, 10)]
        image_urls = [
            f"https://{'postfiles.pstatic.net' if index % 2 == 0 else 'mblogthumb-phinf.pstatic.net'}/article/{name}"
            for index, name in enumerate(image_names)
        ]
        self.assertEqual(len(image_urls), 10)
        image_contents = {
            url: f"photo-content-{index}".encode() + bytes([index]) * 256 for index, url in enumerate(image_urls)
        }
        requested_urls = []

        def handler(request):
            url = str(request.url)
            requested_urls.append(url)
            return httpx.Response(200, content=image_contents[url], request=request)

        job = {
            "job_id": "ai-job-1",
            "parser": "ai",
            "status": JobStatus.COMPLETED,
            "expires_at": 2_000,
            "result": {"image_urls": image_urls},
        }
        job_store = FakeJobStore({job["job_id"]: job})
        package_store = FakePackageStore()
        lambda_client = mock.Mock()
        with (
            mock.patch.object(photos, "job_store", job_store),
            mock.patch.object(photos, "package_store", package_store),
            mock.patch.object(photos, "log_store", FakeLogStore()),
            mock.patch.object(photos.boto3, "client", return_value=lambda_client),
            mock.patch.dict(os.environ, {"AI_IMAGE_HOSTS": APPROVED_HOSTS}),
        ):

            def submit_and_process(indices):
                request_body = {"job_id": job["job_id"]}
                if indices is not None:
                    request_body["indices"] = indices
                response = photos._handle_package(request_body, context_with_alias())
                body = response_body(response)
                self.assertEqual(response["statusCode"], 202)
                self.assertEqual(body["status"], PackageStatus.PROCESSING)
                self.assertTrue(body["package_id"])

                invocation = json.loads(lambda_client.invoke.call_args.kwargs["Payload"])
                self.assertEqual(invocation["indices"], indices)
                photos.handle_package_worker(
                    invocation,
                    client_factory=lambda **kwargs: httpx.AsyncClient(
                        transport=httpx.MockTransport(handler),
                        **kwargs,
                    ),
                )
                self.assertEqual(
                    package_store.packages[body["package_id"]]["status"],
                    PackageStatus.COMPLETED,
                )
                return body

            first_request_count = len(requested_urls)
            first_body = submit_and_process([0, 2])
            package_id = first_body["package_id"]
            self.assertCountEqual(requested_urls[first_request_count:], [image_urls[0], image_urls[2]])
            with zipfile.ZipFile(io.BytesIO(package_store.zip_objects[package_id])) as archive:
                self.assertEqual(archive.namelist(), ["first.jpg", "third.jpg"])
                self.assertEqual(archive.read("first.jpg"), image_contents[image_urls[0]])
                self.assertEqual(archive.read("third.jpg"), image_contents[image_urls[2]])

            second_response = photos._handle_package(
                {"job_id": job["job_id"], "indices": [2, 0]},
                context_with_alias(),
            )
            self.assertEqual(len(requested_urls), first_request_count + 2)

            selected_request_count = len(requested_urls)
            selected_body = submit_and_process([0, 2, 4])
            selected_id = selected_body["package_id"]
            self.assertCountEqual(
                requested_urls[selected_request_count:],
                [image_urls[0], image_urls[2], image_urls[4]],
            )
            with zipfile.ZipFile(io.BytesIO(package_store.zip_objects[selected_id])) as archive:
                self.assertEqual(archive.namelist(), [image_names[0], image_names[2], image_names[4]])
                for index in (0, 2, 4):
                    self.assertEqual(archive.read(image_names[index]), image_contents[image_urls[index]])

            all_request_count = len(requested_urls)
            all_body = submit_and_process(None)
            all_id = all_body["package_id"]
            self.assertCountEqual(requested_urls[all_request_count:], image_urls)
            with zipfile.ZipFile(io.BytesIO(package_store.zip_objects[all_id])) as archive:
                self.assertEqual(archive.namelist(), image_names)
                for name, url in zip(image_names, image_urls, strict=True):
                    self.assertEqual(archive.read(name), image_contents[url])

        second_body = response_body(second_response)
        self.assertEqual(second_response["statusCode"], 200)
        self.assertEqual(second_body["package_id"], first_body["package_id"])
        self.assertNotEqual(second_body["download_url"], package_store.packages[package_id]["result"]["download_url"])
        self.assertEqual(len(package_store.cache_lookups), 4)
        self.assertEqual(len(package_store.created_packages), 3)
        self.assertEqual(lambda_client.invoke.call_count, 3)

    # spectra-scenario: backend-image-packaging / Reject packaging for an incomplete AI job
    # spectra-scenario: backend-image-packaging / Reject packaging for an incomplete AI job / Rejection message by AI job status
    def test_incomplete_expired_and_failed_ai_jobs_are_rejected_before_cache_or_dispatch(self):
        cases = (
            ("processing", 2_000, JobStatus.PROCESSING, PROCESSING_MESSAGE),
            ("expired", 999, JobStatus.FAILED, FAILED_MESSAGE),
            ("failed", 999, JobStatus.FAILED, FAILED_MESSAGE),
        )

        for case_name, expires_at, expected_status, expected_message in cases:
            with self.subTest(case_name=case_name):
                status = JobStatus.FAILED if case_name == "failed" else JobStatus.PROCESSING
                job = {
                    "job_id": "ai-job-1",
                    "parser": "ai",
                    "status": status,
                    "expires_at": expires_at,
                    "result": {"errors": ["解析失敗"]} if status == JobStatus.FAILED else None,
                }
                job_store = FakeJobStore({job["job_id"]: job}, now=1_000)
                package_store = FakePackageStore()
                lambda_client_factory = mock.Mock(return_value=mock.Mock())
                with (
                    mock.patch.object(photos, "job_store", job_store),
                    mock.patch.object(photos, "package_store", package_store),
                    mock.patch.object(photos.boto3, "client", lambda_client_factory),
                ):
                    response = photos._handle_package(
                        {"job_id": job["job_id"], "indices": [0, 2]},
                        context_with_alias(),
                    )

                self.assertEqual(response["statusCode"], 409)
                self.assertEqual(response_body(response), {"error": expected_message})
                self.assertEqual(job_store.jobs[job["job_id"]]["status"], expected_status)
                self.assertEqual(len(job_store.etag_reads), 1)
                self.assertEqual(len(job_store.expiry_checks), 1)
                self.assertEqual(package_store.cache_lookups, [])
                self.assertEqual(package_store.created_packages, [])
                lambda_client_factory.assert_not_called()

    # spectra-scenario: backend-image-packaging / Reject packaging for an incomplete AI job
    # spectra-scenario: backend-image-packaging / Reject packaging for an incomplete AI job / Rejection message by AI job status
    def test_write_conflict_rejection_message_follows_the_reread_job_status(self):
        cases = (
            ("reread_processing", {"status": JobStatus.PROCESSING, "expires_at": 999}, PROCESSING_MESSAGE),
            ("reread_failed", {"status": JobStatus.FAILED, "result": {"errors": ["解析失敗"]}}, FAILED_MESSAGE),
            ("reread_missing", None, PROCESSING_MESSAGE),
        )

        for case_name, reread_fields, expected_message in cases:
            with self.subTest(case_name=case_name):
                job_store = job_store_with_write_conflict(reread_fields)
                package_store = FakePackageStore()
                lambda_client_factory = mock.Mock(return_value=mock.Mock())
                with (
                    mock.patch.object(photos, "job_store", job_store),
                    mock.patch.object(photos, "package_store", package_store),
                    mock.patch.object(photos.boto3, "client", lambda_client_factory),
                ):
                    response = photos._handle_package({"job_id": "ai-job-1"}, context_with_alias())

                self.assertEqual(response["statusCode"], 409)
                self.assertEqual(response_body(response), {"error": expected_message})
                self.assertEqual(package_store.cache_lookups, [])
                self.assertEqual(package_store.created_packages, [])
                lambda_client_factory.assert_not_called()

    # spectra-scenario: backend-image-packaging / Package worker triggered by async invoke
    # spectra-scenario: backend-image-packaging / Reject packaging for an incomplete AI job / Rejection message by AI job status
    def test_package_worker_does_not_download_unfinished_or_failed_ai_jobs(self):
        cases = (
            ("processing", 2_000, JobStatus.PROCESSING, PROCESSING_MESSAGE),
            ("expired", 999, JobStatus.FAILED, FAILED_MESSAGE),
            ("failed", 999, JobStatus.FAILED, FAILED_MESSAGE),
        )

        for case_name, expires_at, expected_status, expected_message in cases:
            with self.subTest(case_name=case_name):
                status = JobStatus.FAILED if case_name == "failed" else JobStatus.PROCESSING
                job = {
                    "job_id": "ai-job-1",
                    "parser": "ai",
                    "status": status,
                    "expires_at": expires_at,
                    "result": {"errors": ["解析失敗"]} if status == JobStatus.FAILED else None,
                }
                job_store = FakeJobStore({job["job_id"]: job}, now=1_000)
                package_store = FakePackageStore()
                client_factory = mock.Mock(side_effect=AssertionError("未完成任務不可下載圖片"))
                with (
                    mock.patch.object(photos, "job_store", job_store),
                    mock.patch.object(photos, "package_store", package_store),
                    mock.patch.object(photos, "log_store", FakeLogStore()),
                ):
                    photos.handle_package_worker(
                        {"package_id": "package-1", "job_id": job["job_id"], "indices": [0, 2]},
                        client_factory=client_factory,
                    )

                client_factory.assert_not_called()
                self.assertEqual(job_store.jobs[job["job_id"]]["status"], expected_status)
                self.assertEqual(len(job_store.expiry_checks), 1)
                self.assertEqual(package_store.status_updates[-1][1], PackageStatus.FAILED)
                self.assertEqual(package_store.status_updates[-1][2], {"error": expected_message})
                self.assertEqual(package_store.zip_objects, {})

    # spectra-scenario: backend-image-packaging / Package worker triggered by async invoke
    # spectra-scenario: backend-image-packaging / Reject packaging for an incomplete AI job / Rejection message by AI job status
    def test_package_worker_failure_message_follows_the_reread_job_status_after_write_conflict(self):
        cases = (
            ("reread_processing", {"status": JobStatus.PROCESSING, "expires_at": 999}, PROCESSING_MESSAGE),
            ("reread_failed", {"status": JobStatus.FAILED, "result": {"errors": ["解析失敗"]}}, FAILED_MESSAGE),
            ("reread_missing", None, PROCESSING_MESSAGE),
        )

        for case_name, reread_fields, expected_message in cases:
            with self.subTest(case_name=case_name):
                job_store = job_store_with_write_conflict(reread_fields)
                package_store = FakePackageStore()
                client_factory = mock.Mock(side_effect=AssertionError("未完成任務不可下載圖片"))
                with (
                    mock.patch.object(photos, "job_store", job_store),
                    mock.patch.object(photos, "package_store", package_store),
                    mock.patch.object(photos, "log_store", FakeLogStore()),
                ):
                    photos.handle_package_worker(
                        {"package_id": "package-1", "job_id": "ai-job-1"},
                        client_factory=client_factory,
                    )

                client_factory.assert_not_called()
                self.assertEqual(package_store.status_updates[-1][1], PackageStatus.FAILED)
                self.assertEqual(package_store.status_updates[-1][2], {"error": expected_message})
                self.assertEqual(package_store.zip_objects, {})

    # spectra-scenario: backend-image-packaging / Report malformed AI job data when packaging
    def test_package_request_returns_500_with_only_error_when_expires_at_is_malformed(self):
        for case_name, expires_fields in MALFORMED_EXPIRES_AT_CASES:
            with self.subTest(case_name=case_name):
                job_store = job_store_with_malformed_expiry(expires_fields)
                package_store = FakePackageStore()
                lambda_client_factory = mock.Mock(return_value=mock.Mock())
                with (
                    mock.patch.object(photos, "job_store", job_store),
                    mock.patch.object(photos, "package_store", package_store),
                    mock.patch.object(photos.boto3, "client", lambda_client_factory),
                ):
                    response = photos._handle_package(
                        {"job_id": "ai-job-1", "indices": [0, 2]},
                        context_with_alias(),
                    )

                self.assertEqual(response["statusCode"], 500)
                self.assertEqual(response_body(response), {"error": MALFORMED_MESSAGE})
                self.assertEqual(len(job_store.expiry_checks), 1)
                self.assertEqual(job_store.jobs["ai-job-1"]["status"], JobStatus.PROCESSING)
                self.assertEqual(package_store.cache_lookups, [])
                self.assertEqual(package_store.created_packages, [])
                self.assertEqual(package_store.status_updates, [])
                lambda_client_factory.assert_not_called()

    # spectra-scenario: backend-image-packaging / Report malformed AI job data when packaging
    def test_package_worker_marks_failed_without_downloading_when_expires_at_is_malformed(self):
        for case_name, expires_fields in MALFORMED_EXPIRES_AT_CASES:
            with self.subTest(case_name=case_name):
                job_store = job_store_with_malformed_expiry(expires_fields)
                package_store = FakePackageStore()
                client_factory = mock.Mock(side_effect=AssertionError("格式錯誤的任務不可下載圖片"))
                with (
                    mock.patch.object(photos, "job_store", job_store),
                    mock.patch.object(photos, "package_store", package_store),
                    mock.patch.object(photos, "log_store", FakeLogStore()),
                ):
                    photos.handle_package_worker(
                        {"package_id": "package-1", "job_id": "ai-job-1", "indices": [0, 2]},
                        client_factory=client_factory,
                    )

                client_factory.assert_not_called()
                self.assertEqual(len(job_store.expiry_checks), 1)
                self.assertEqual(
                    package_store.status_updates,
                    [("package-1", PackageStatus.FAILED, {"error": MALFORMED_MESSAGE})],
                )
                self.assertEqual(package_store.zip_objects, {})

    # spectra-scenario: backend-image-packaging / Reject indices that are not integers
    def test_package_request_returns_400_and_creates_nothing_when_indices_are_not_integers(self):
        job = {
            "job_id": "ai-job-1",
            "parser": "ai",
            "status": JobStatus.COMPLETED,
            "expires_at": 2_000,
            "result": {"image_urls": [f"https://postfiles.pstatic.net/article/photo-{n}.jpg" for n in range(3)]},
        }

        for case_name, invalid_indices in INVALID_INDICES_CASES:
            with self.subTest(case_name=case_name):
                job_store = FakeJobStore({job["job_id"]: job})
                package_store = FakePackageStore()
                lambda_client_factory = mock.Mock(return_value=mock.Mock())
                with (
                    mock.patch.object(photos, "job_store", job_store),
                    mock.patch.object(photos, "package_store", package_store),
                    mock.patch.object(photos.boto3, "client", lambda_client_factory),
                ):
                    response = photos._handle_package(
                        {"job_id": job["job_id"], "indices": invalid_indices},
                        context_with_alias(),
                    )

                self.assertEqual(response["statusCode"], 400)
                self.assertEqual(response_body(response), {"error": INVALID_INDICES_MESSAGE})
                self.assertEqual(package_store.cache_lookups, [])
                self.assertEqual(package_store.created_packages, [])
                self.assertEqual(package_store.status_updates, [])
                lambda_client_factory.assert_not_called()

    # spectra-scenario: backend-image-packaging / Skip indices outside the published range
    def test_package_worker_skips_indices_outside_the_published_range_and_packages_the_rest(self):
        image_urls = [
            "https://postfiles.pstatic.net/article/first.jpg",
            "https://mblogthumb-phinf.pstatic.net/article/omitted.jpg",
            # 結尾是斜線、沒有檔名：打包時改用相簿位置命名為 photo_3.jpg
            "https://postfiles.pstatic.net/article/third-photo/",
        ]
        image_contents = {
            url: f"photo-content-{index}".encode() + bytes([index]) * 256 for index, url in enumerate(image_urls)
        }
        requested_urls = []

        def handler(request):
            url = str(request.url)
            requested_urls.append(url)
            return httpx.Response(200, content=image_contents[url], request=request)

        job = {
            "job_id": "ai-job-1",
            "parser": "ai",
            "status": JobStatus.COMPLETED,
            "expires_at": 2_000,
            "result": {"image_urls": image_urls},
        }
        job_store = FakeJobStore({job["job_id"]: job})
        package_store = FakePackageStore()
        lambda_client = mock.Mock()
        with (
            mock.patch.object(photos, "job_store", job_store),
            mock.patch.object(photos, "package_store", package_store),
            mock.patch.object(photos, "log_store", FakeLogStore()),
            mock.patch.object(photos.boto3, "client", return_value=lambda_client),
            mock.patch.dict(os.environ, {"AI_IMAGE_HOSTS": APPROVED_HOSTS}),
        ):
            # 超出範圍的索引仍是整數，提交階段要照常受理並把原始索引交給 worker
            response = photos._handle_package(
                {"job_id": job["job_id"], "indices": OUT_OF_RANGE_INDICES},
                context_with_alias(),
            )
            self.assertEqual(response["statusCode"], 202)
            package_id = response_body(response)["package_id"]

            invocation = json.loads(lambda_client.invoke.call_args.kwargs["Payload"])
            self.assertEqual(invocation["indices"], OUT_OF_RANGE_INDICES)
            photos.handle_package_worker(
                invocation,
                client_factory=lambda **kwargs: httpx.AsyncClient(
                    transport=httpx.MockTransport(handler),
                    **kwargs,
                ),
            )

        package = package_store.packages[package_id]
        self.assertEqual(package["status"], PackageStatus.COMPLETED)
        self.assertEqual(package["result"]["file_count"], len(EXPECTED_RANGE_ZIP_NAMES))
        self.assertCountEqual(requested_urls, [image_urls[0], image_urls[2]])
        with zipfile.ZipFile(io.BytesIO(package_store.zip_objects[package_id])) as archive:
            self.assertEqual(archive.namelist(), EXPECTED_RANGE_ZIP_NAMES)
            self.assertEqual(archive.read("first.jpg"), image_contents[image_urls[0]])
            self.assertEqual(archive.read("photo_3.jpg"), image_contents[image_urls[2]])

    # spectra-scenario: backend-image-packaging / Skip negative indices
    def test_package_worker_skips_negative_indices_instead_of_counting_from_the_end(self):
        image_urls = [
            "https://postfiles.pstatic.net/article/first.jpg",
            # 結尾是斜線、沒有檔名：打包時改用相簿位置命名為 photo_2.jpg
            "https://postfiles.pstatic.net/article/second-photo/",
            "https://mblogthumb-phinf.pstatic.net/article/third.jpg",
        ]
        image_contents = {
            url: f"photo-content-{index}".encode() + bytes([index]) * 256 for index, url in enumerate(image_urls)
        }
        requested_urls = []

        def handler(request):
            url = str(request.url)
            requested_urls.append(url)
            return httpx.Response(200, content=image_contents[url], request=request)

        job = {
            "job_id": "ai-job-1",
            "parser": "ai",
            "status": JobStatus.COMPLETED,
            "expires_at": 2_000,
            "result": {"image_urls": image_urls},
        }
        job_store = FakeJobStore({job["job_id"]: job})
        package_store = FakePackageStore()
        with (
            mock.patch.object(photos, "job_store", job_store),
            mock.patch.object(photos, "package_store", package_store),
            mock.patch.object(photos, "log_store", FakeLogStore()),
            mock.patch.dict(os.environ, {"AI_IMAGE_HOSTS": APPROVED_HOSTS}),
        ):
            photos.handle_package_worker(
                {"package_id": "package-1", "job_id": job["job_id"], "indices": NEGATIVE_INDICES},
                client_factory=lambda **kwargs: httpx.AsyncClient(
                    transport=httpx.MockTransport(handler),
                    **kwargs,
                ),
            )

        package = package_store.packages["package-1"]
        self.assertEqual(package["status"], PackageStatus.COMPLETED)
        self.assertEqual(package["result"]["file_count"], len(EXPECTED_NEGATIVE_ZIP_NAMES))
        # -1 若被當成「最後一張」，第 3 張也會被下載；這裡只能下載第 2 張
        self.assertEqual(requested_urls, [image_urls[1]])
        with zipfile.ZipFile(io.BytesIO(package_store.zip_objects["package-1"])) as archive:
            self.assertEqual(archive.namelist(), EXPECTED_NEGATIVE_ZIP_NAMES)
            self.assertEqual(archive.read("photo_2.jpg"), image_contents[image_urls[1]])

    # spectra-scenario: backend-image-packaging / Package request with missing job_id
    # spectra-scenario: backend-image-packaging / Package request with invalid job_id
    def test_missing_and_unknown_job_ids_keep_existing_responses(self):
        job_store = FakeJobStore()
        package_store = FakePackageStore()
        with (
            mock.patch.object(photos, "job_store", job_store),
            mock.patch.object(photos, "package_store", package_store),
        ):
            missing = photos._handle_package({}, context_with_alias())
            unknown = photos._handle_package({"job_id": "missing-job"}, context_with_alias())

        self.assertEqual(missing["statusCode"], 400)
        self.assertEqual(response_body(missing)["error"], "缺少 job_id 參數")
        self.assertEqual(unknown["statusCode"], 404)
        self.assertEqual(response_body(unknown)["error"], "任務不存在")
        self.assertEqual(job_store.etag_reads, ["missing-job"])
        self.assertEqual(package_store.cache_lookups, [])
        self.assertEqual(package_store.created_packages, [])

    # spectra-scenario: backend-image-packaging / No cache match proceeds normally
    def test_both_background_invocations_use_the_invoked_function_alias_arn(self):
        legacy_job = {
            "job_id": "legacy-job",
            "status": JobStatus.COMPLETED,
            "result": {"image_urls": ["https://legacy.example/photo.jpg"]},
        }
        job_store = FakeJobStore({legacy_job["job_id"]: legacy_job})
        package_store = FakePackageStore()
        lambda_client = mock.Mock()
        with (
            mock.patch.object(photos, "job_store", job_store),
            mock.patch.object(photos, "package_store", package_store),
            mock.patch.object(photos.boto3, "client", return_value=lambda_client),
        ):
            submit_response = photos._handle_submit({"blog_url": "https://blog.naver.com/user/1"}, context_with_alias())
            package_response = photos._handle_package({"job_id": legacy_job["job_id"]}, context_with_alias())

        self.assertEqual(submit_response["statusCode"], 202)
        self.assertEqual(package_response["statusCode"], 202)
        self.assertEqual(lambda_client.invoke.call_count, 2)
        for invocation in lambda_client.invoke.call_args_list:
            self.assertEqual(invocation.kwargs["FunctionName"], INVOKED_ARN)


if __name__ == "__main__":
    unittest.main()
