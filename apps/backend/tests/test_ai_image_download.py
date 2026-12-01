"""AI 解析任務圖片下載與 ZIP 檔名測試。"""

import asyncio
import io
import os
import tempfile
import unittest
import zipfile
from unittest import mock
from urllib.parse import quote

import boto3
import httpx

with mock.patch.object(boto3, "client", return_value=object()):
    from routes import photos

from data_models import PackageStatus

APPROVED_HOSTS = "postfiles.pstatic.net,mblogthumb-phinf.pstatic.net"


def client_factory_for(handler):
    """建立使用替身傳輸層的 httpx 用戶端。"""

    def factory(**kwargs):
        return httpx.AsyncClient(transport=httpx.MockTransport(handler), **kwargs)

    return factory


class FakeJobStore:
    def __init__(self, job):
        self.job = job
        self.etag_reads = []
        self.expiry_checks = []

    def get_job(self, job_id):
        return self.job if job_id == self.job["job_id"] else None

    def get_job_with_etag(self, job_id):
        job = self.get_job(job_id)
        self.etag_reads.append(job_id)
        return job, '"test-etag"' if job else None

    def expire_ai_job_if_needed(self, job_id, job, etag, now=None):
        self.expiry_checks.append((job_id, etag, now))
        return job


class FakePackageStore:
    def __init__(self):
        self.status_updates = []
        self.zip_bytes = None

    def update_package(self, package_id, status, result):
        self.status_updates.append((package_id, status, result))

    def upload_zip(self, _package_id, file_path):
        with open(file_path, "rb") as zip_file:
            self.zip_bytes = zip_file.read()

    def generate_download_url(self, package_id):
        return f"https://downloads.example/{package_id}.zip"


class FakeLogStore:
    def save_logs(self, _package_id, _logs):
        pass


class AIImageDownloadTests(unittest.TestCase):
    def download(self, urls, handler, *, hosts=APPROVED_HOSTS):
        with tempfile.TemporaryDirectory() as tmp_dir:
            return asyncio.run(
                photos._download_images_async(
                    urls,
                    tmp_dir,
                    ai_image_hosts=hosts,
                    client_factory=client_factory_for(handler),
                )
            )

    # spectra-scenario: backend-image-packaging / Reject an image URL or redirect outside the approved hosts
    def test_direct_urls_outside_https_host_policy_are_rejected_without_requests(self):
        requests = []

        def handler(request):
            requests.append(str(request.url))
            return httpx.Response(200, content=b"unexpected", request=request)

        invalid_urls = [
            "http://postfiles.pstatic.net/photo.jpg",
            "https://user@postfiles.pstatic.net/photo.jpg",
            "https://postfiles.pstatic.net:443/photo.jpg",
            "https://postfiles.pstatic.net./photo.jpg",
            "https://unapproved.example/photo.jpg",
        ]

        self.assertEqual(self.download(invalid_urls, handler), [])
        self.assertEqual(requests, [])

    # spectra-scenario: backend-image-packaging / Reject an image URL or redirect outside the approved hosts
    def test_external_redirect_destination_is_never_requested(self):
        requests = []
        source = "https://postfiles.pstatic.net/photos/photo.jpg"
        destination = "https://unapproved.example/photo.jpg"

        def handler(request):
            requests.append(str(request.url))
            return httpx.Response(302, headers={"Location": destination}, request=request)

        self.assertEqual(self.download([source], handler), [])
        self.assertEqual(requests, [source])

    # spectra-scenario: backend-image-packaging / Reject an image URL or redirect outside the approved hosts
    def test_allowed_relative_redirect_is_followed_but_redirect_chain_is_bounded(self):
        requests = []
        source = "https://postfiles.pstatic.net/photos/photo.jpg"
        destination = "https://postfiles.pstatic.net/cdn/photo.jpg"

        def relative_redirect_handler(request):
            requests.append(str(request.url))
            if str(request.url) == source:
                return httpx.Response(302, headers={"Location": "../cdn/photo.jpg"}, request=request)
            return httpx.Response(200, content=b"photo-bytes", request=request)

        with tempfile.TemporaryDirectory() as tmp_dir:
            downloaded = asyncio.run(
                photos._download_images_async(
                    [source],
                    tmp_dir,
                    ai_image_hosts=APPROVED_HOSTS,
                    client_factory=client_factory_for(relative_redirect_handler),
                )
            )
            self.assertEqual(requests, [source, destination])
            self.assertEqual(len(downloaded), 1)
            with open(downloaded[0][1], "rb") as image_file:
                self.assertEqual(image_file.read(), b"photo-bytes")

        loop_requests = []

        def looping_handler(request):
            loop_requests.append(str(request.url))
            return httpx.Response(302, headers={"Location": "/loop.jpg"}, request=request)

        self.assertEqual(self.download([source], looping_handler), [])
        self.assertEqual(len(loop_requests), photos._AI_IMAGE_MAX_REDIRECTS + 1)

    # spectra-scenario: backend-image-packaging / Preserve distinct photos with the same source file name
    def test_ai_package_keeps_same_named_photos_and_skips_non_string_url_individually(self):
        first_url = "https://postfiles.pstatic.net/posts/same.jpg?type=w3840"
        second_url = "https://mblogthumb-phinf.pstatic.net/gallery/same.jpg?type=w3840"
        first_content = b"first-photo-content:" + bytes(range(256)) * 12
        second_content = b"second-photo-content:" + bytes(reversed(range(256))) * 16
        requests = []

        def handler(request):
            requests.append(str(request.url))
            if str(request.url) == first_url:
                return httpx.Response(
                    302,
                    headers={"Location": "../cdn/same.jpg?type=w3840"},
                    request=request,
                )
            if request.url.host == "postfiles.pstatic.net":
                return httpx.Response(200, content=first_content, request=request)
            if str(request.url) == second_url:
                return httpx.Response(200, content=second_content, request=request)
            raise AssertionError(f"收到未預期的請求：{request.url}")

        job = {
            "job_id": "job-1",
            "parser": "ai",
            "status": "completed",
            "result": {"image_urls": [first_url, 42, second_url]},
        }
        fake_packages = FakePackageStore()
        with (
            mock.patch.object(photos, "job_store", FakeJobStore(job)),
            mock.patch.object(photos, "package_store", fake_packages),
            mock.patch.object(photos, "log_store", FakeLogStore()),
            mock.patch.dict(os.environ, {"AI_IMAGE_HOSTS": APPROVED_HOSTS}),
        ):
            photos.handle_package_worker(
                {"package_id": "package-1", "job_id": "job-1"},
                client_factory=client_factory_for(handler),
            )

        self.assertEqual(
            requests,
            [
                first_url,
                "https://postfiles.pstatic.net/cdn/same.jpg?type=w3840",
                second_url,
            ],
        )
        self.assertEqual(fake_packages.status_updates[-1][1], PackageStatus.COMPLETED)
        self.assertEqual(fake_packages.status_updates[-1][2]["file_count"], 2)
        with zipfile.ZipFile(io.BytesIO(fake_packages.zip_bytes)) as archive:
            self.assertEqual(archive.namelist(), ["same.jpg", "same_2.jpg"])
            self.assertEqual(archive.read("same.jpg"), first_content)
            self.assertEqual(archive.read("same_2.jpg"), second_content)

    # spectra-scenario: backend-image-packaging / Preserve distinct photos with the same source file name
    def test_ai_filenames_are_safe_unique_and_below_component_limit(self):
        long_name = "A" * 320 + ".jpeg"
        urls = [
            f"https://postfiles.pstatic.net/{long_name}",
            f"https://postfiles.pstatic.net/{long_name}",
            "https://postfiles.pstatic.net/a%2Fb.jpg",
            "https://postfiles.pstatic.net/a%5Cb.jpg",
            "https://postfiles.pstatic.net/a%00b.jpg",
            "https://postfiles.pstatic.net/images.zip",
            "https://postfiles.pstatic.net/PHOTO.JPG",
            "https://postfiles.pstatic.net/photo.jpg",
            17,
        ]

        filenames = photos._unique_ai_zip_filenames(urls)

        self.assertEqual(len(filenames), len(urls))
        self.assertTrue(all(len(name.encode("utf-8")) <= photos._AI_MAX_FILENAME_BYTES for name in filenames))
        self.assertEqual(len({name.casefold() for name in filenames}), len(filenames))
        self.assertTrue(filenames[0].endswith(".jpeg"))
        self.assertTrue(filenames[1].endswith("_2.jpeg"))
        self.assertEqual(filenames[2:5], ["photo_3.jpg", "photo_4.jpg", "photo_5.jpg"])
        self.assertNotEqual(filenames[5].casefold(), "images.zip")
        self.assertEqual(filenames[6:], ["PHOTO.JPG", "photo_2.jpg", "photo_9.jpg"])

    def package_single_ai_photo(self, image_url, content):
        """以替身下載跑完 AI 任務的打包 worker，回傳已打開的 ZIP 檔供檢查"""

        def handler(request):
            return httpx.Response(200, content=content, request=request)

        job = {
            "job_id": "job-1",
            "parser": "ai",
            "status": "completed",
            "result": {"image_urls": [image_url]},
        }
        fake_packages = FakePackageStore()
        with (
            mock.patch.object(photos, "job_store", FakeJobStore(job)),
            mock.patch.object(photos, "package_store", fake_packages),
            mock.patch.object(photos, "log_store", FakeLogStore()),
            mock.patch.dict(os.environ, {"AI_IMAGE_HOSTS": APPROVED_HOSTS}),
        ):
            photos.handle_package_worker(
                {"package_id": "package-1", "job_id": "job-1"},
                client_factory=client_factory_for(handler),
            )

        self.assertEqual(fake_packages.status_updates[-1][1], PackageStatus.COMPLETED)
        return zipfile.ZipFile(io.BytesIO(fake_packages.zip_bytes))

    def package_ai_photos(self, image_urls, indices=None):
        """以替身下載跑完 AI 任務的打包 worker，可指定選取的索引，回傳已打開的 ZIP 檔供檢查

        每張圖片的內容是「content-of:」加上網址路徑，方便確認哪張照片被放進哪個檔名。
        """

        def handler(request):
            return httpx.Response(200, content=b"content-of:" + request.url.raw_path, request=request)

        job = {
            "job_id": "job-1",
            "parser": "ai",
            "status": "completed",
            "result": {"image_urls": image_urls},
        }
        event = {"package_id": "package-1", "job_id": "job-1"}
        if indices is not None:
            event["indices"] = indices
        fake_packages = FakePackageStore()
        with (
            mock.patch.object(photos, "job_store", FakeJobStore(job)),
            mock.patch.object(photos, "package_store", fake_packages),
            mock.patch.object(photos, "log_store", FakeLogStore()),
            mock.patch.dict(os.environ, {"AI_IMAGE_HOSTS": APPROVED_HOSTS}),
        ):
            photos.handle_package_worker(event, client_factory=client_factory_for(handler))

        self.assertEqual(fake_packages.status_updates[-1][1], PackageStatus.COMPLETED)
        return zipfile.ZipFile(io.BytesIO(fake_packages.zip_bytes))

    # spectra-scenario: backend-image-packaging / Keep a Korean source file name
    # spectra-scenario: backend-image-packaging / Keep a Korean source file name / Decode a Korean file name
    def test_ai_package_keeps_percent_encoded_korean_file_name(self):
        image_url = "https://postfiles.pstatic.net/posts/%EC%82%AC%EC%A7%84_1.jpg?type=w3840"

        with self.package_single_ai_photo(image_url, b"korean-photo") as archive:
            self.assertEqual(archive.namelist(), ["사진_1.jpg"])
            self.assertEqual(archive.read("사진_1.jpg"), b"korean-photo")

    # spectra-scenario: backend-image-packaging / Truncate a long Unicode file name by bytes
    def test_ai_package_truncates_long_korean_file_name_by_bytes(self):
        image_url = f"https://postfiles.pstatic.net/posts/{quote('가' * 100)}.jpg?type=w3840"

        with self.package_single_ai_photo(image_url, b"long-name-photo") as archive:
            entries = archive.infolist()
            self.assertEqual(len(entries), 1)
            name = entries[0].filename
            # 255 位元組扣掉 ".jpg" 的 4 位元組剩 251，每個韓文字 3 位元組，最多放得下 83 個字
            self.assertEqual(name, "가" * 83 + ".jpg")
            self.assertLessEqual(len(name.encode("utf-8")), 255)
            self.assertTrue(name.endswith(".jpg"))
            self.assertTrue(entries[0].flag_bits & 0x800, "ZIP 應標記檔名為 UTF-8")
            self.assertEqual(archive.read(name), b"long-name-photo")

    # spectra-scenario: backend-image-packaging / Keep a Korean source file name
    def test_ai_filenames_keep_unicode_letters_and_digits_and_replace_other_characters(self):
        cases = {
            "%EC%82%AC%EC%A7%84_1.jpg": "사진_1.jpg",
            "caf%C3%A9-menu.PNG": "café-menu.PNG",
            "%E5%86%99%E7%9C%9F%EF%BC%91.jpeg": "写真１.jpeg",
            "%EC%82%AC%EC%A7%84%20%281%29.jpg": "사진__1.jpg",
            "a%F0%9F%98%80b.jpg": "a_b.jpg",
            "a%EF%BC%8Fb.jpg": "a_b.jpg",
            "a%E2%80%AEb.jpg": "a_b.jpg",
        }

        for encoded_name, expected in cases.items():
            with self.subTest(encoded_name=encoded_name):
                filenames = photos._unique_ai_zip_filenames([f"https://postfiles.pstatic.net/{encoded_name}"])
                self.assertEqual(filenames, [expected])

    def test_ai_filenames_fall_back_to_photo_position_for_unsafe_or_undecodable_names(self):
        base = "https://postfiles.pstatic.net/"
        urls = [
            f"{base}%FFabc.jpg",
            f"{base}%C0%AF.jpg",
            f"{base}%2E%2E",
            f"{base}%20",
            f"{base}%EC%82%AC%2F%EC%A7%84.jpg",
            f"{base}a%5Cb.jpg",
            f"{base}%EC%82%AC%00%EC%A7%84.jpg",
            base,
        ]

        filenames = photos._unique_ai_zip_filenames(urls)

        self.assertEqual(filenames, [f"photo_{position}.jpg" for position in range(1, 9)])

    # spectra-scenario: backend-image-packaging / Name an undecodable photo by its album position
    def test_ai_package_names_undecodable_photo_by_album_position(self):
        base = "https://postfiles.pstatic.net/posts/"
        image_urls = [f"{base}first.jpg", f"{base}second.jpg", f"{base}%FFthird.jpg"]

        # 選取 [0, 2]：第 3 張的檔名無法解碼，在 ZIP 內要叫 photo_3.jpg，不是選取範圍內的第 2 個 photo_2.jpg
        with self.package_ai_photos(image_urls, indices=[0, 2]) as archive:
            self.assertEqual(sorted(archive.namelist()), ["first.jpg", "photo_3.jpg"])
            self.assertIn(b"third", archive.read("photo_3.jpg"))
            self.assertIn(b"first", archive.read("first.jpg"))

    # spectra-scenario: backend-image-packaging / Name an undecodable photo by its album position
    def test_ai_package_single_selection_uses_actual_album_position(self):
        base = "https://postfiles.pstatic.net/posts/"
        image_urls = [f"{base}first.jpg", f"{base}second.jpg", f"{base}%FFthird.jpg"]

        # 只選相簿第 3 張（索引 2）：備用檔名要用它在相簿中實際的位置 3，不是選取範圍內的第 1 個
        with self.package_ai_photos(image_urls, indices=[2]) as archive:
            self.assertEqual(archive.namelist(), ["photo_3.jpg"])
            self.assertIn(b"third", archive.read("photo_3.jpg"))

    # spectra-scenario: backend-image-packaging / Name an undecodable photo by its album position
    def test_ai_package_without_indices_names_photos_by_positions_one_to_n(self):
        base = "https://postfiles.pstatic.net/posts/"
        image_urls = [f"{base}first.jpg", f"{base}%FFsecond.jpg", f"{base}third.jpg"]

        with self.package_ai_photos(image_urls) as archive:
            self.assertEqual(sorted(archive.namelist()), ["first.jpg", "photo_2.jpg", "third.jpg"])
            self.assertIn(b"second", archive.read("photo_2.jpg"))

    # spectra-scenario: backend-image-packaging / Name an undecodable photo by its album position
    def test_ai_filenames_use_given_album_positions_for_fallback_names(self):
        base = "https://postfiles.pstatic.net/"
        urls = [f"{base}first.jpg", f"{base}%FFabc.jpg", f"{base}___.jpg"]

        filenames = photos._unique_ai_zip_filenames(urls, album_positions=[1, 3, 7])

        # 第 2 個網址無法解碼、第 3 個網址清理後沒有檔名主體，兩者都改用各自的相簿位置
        self.assertEqual(filenames, ["first.jpg", "photo_3.jpg", "photo_7.jpg"])
        # 沒有給位置時，位置就是 1 到 N
        self.assertEqual(photos._unique_ai_zip_filenames(urls), ["first.jpg", "photo_2.jpg", "photo_3.jpg"])
        self.assertEqual(
            photos._unique_ai_zip_filenames(urls),
            photos._unique_ai_zip_filenames(urls, album_positions=[1, 2, 3]),
        )

    def test_ai_filenames_reject_album_positions_with_different_length(self):
        urls = ["https://postfiles.pstatic.net/first.jpg", "https://postfiles.pstatic.net/second.jpg"]

        with self.assertRaises(ValueError):
            photos._unique_ai_zip_filenames(urls, album_positions=[1])

    # spectra-scenario: backend-image-packaging / Truncate a long Unicode file name by bytes
    def test_ai_filenames_truncate_by_utf8_bytes_without_splitting_characters(self):
        cases = [
            # 100 個韓文字：251 位元組放得下 83 個字（249 位元組）
            ("가" * 100, "가" * 83 + ".jpg"),
            # 前面多一個英文字母：83 個字後只剩 1 位元組，放不下第 84 個字，不可留下半個字元
            ("a" + "가" * 100, "a" + "가" * 83 + ".jpg"),
            # 4 位元組字元：251 // 4 = 62 個字
            ("𠀀" * 70, "𠀀" * 62 + ".jpg"),
        ]

        for stem, expected in cases:
            with self.subTest(stem=stem[:3]):
                filenames = photos._unique_ai_zip_filenames([f"https://postfiles.pstatic.net/{quote(stem)}.jpg"])

                self.assertEqual(filenames, [expected])
                encoded = filenames[0].encode("utf-8")
                self.assertLessEqual(len(encoded), 255)
                self.assertEqual(encoded.decode("utf-8"), filenames[0])
                self.assertTrue(filenames[0].endswith(".jpg"))

    # spectra-scenario: backend-image-packaging / Truncate a long Unicode file name by bytes
    # spectra-scenario: backend-image-packaging / Preserve distinct photos with the same source file name
    def test_ai_filenames_stay_unique_and_within_limit_after_truncation(self):
        base = "https://postfiles.pstatic.net/"
        urls = [
            f"{base}{quote('가' * 100)}.jpg",
            f"{base}{quote('가' * 100)}.jpg",
            # 截短後會與前兩個相同
            f"{base}{quote('가' * 90 + 'a')}.jpg",
        ]

        filenames = photos._unique_ai_zip_filenames(urls)

        # 後綴 "_2" 與 ".jpg" 共 6 位元組，剩 249 位元組，剛好 83 個字，整個檔名 255 位元組
        self.assertEqual(filenames, ["가" * 83 + ".jpg", "가" * 83 + "_2.jpg", "가" * 83 + "_3.jpg"])
        self.assertTrue(all(len(name.encode("utf-8")) <= 255 for name in filenames))

    # spectra-scenario: backend-image-packaging / Reject an image URL or redirect outside the approved hosts
    def test_missing_ai_host_configuration_fails_before_request(self):
        fake_packages = FakePackageStore()
        factory = mock.Mock(side_effect=AssertionError("不應建立 HTTP 用戶端"))
        job = {
            "job_id": "job-1",
            "parser": "ai",
            "status": "completed",
            "result": {"image_urls": ["https://postfiles.pstatic.net/photo.jpg"]},
        }
        with (
            mock.patch.object(photos, "job_store", FakeJobStore(job)),
            mock.patch.object(photos, "package_store", fake_packages),
            mock.patch.object(photos, "log_store", FakeLogStore()),
            mock.patch.dict(os.environ, {"AI_IMAGE_HOSTS": ""}),
        ):
            photos.handle_package_worker(
                {"package_id": "package-1", "job_id": "job-1"},
                client_factory=factory,
            )

        factory.assert_not_called()
        self.assertEqual(fake_packages.status_updates[-1][1], PackageStatus.FAILED)
        self.assertIn("AI_IMAGE_HOSTS", fake_packages.status_updates[-1][2]["error"])

    def test_legacy_job_keeps_automatic_redirect_behavior(self):
        requests = []
        source = "http://legacy.example/old/photo.jpg"
        destination = "https://cdn.example/new/photo.jpg"

        def handler(request):
            requests.append(str(request.url))
            if str(request.url) == source:
                return httpx.Response(302, headers={"Location": destination}, request=request)
            return httpx.Response(200, content=b"legacy-photo", request=request)

        with tempfile.TemporaryDirectory() as tmp_dir:
            downloaded = asyncio.run(
                photos._download_images_async(
                    [source],
                    tmp_dir,
                    client_factory=client_factory_for(handler),
                )
            )
            self.assertEqual(requests, [source, destination])
            self.assertEqual(len(downloaded), 1)
            with open(downloaded[0][1], "rb") as image_file:
                self.assertEqual(image_file.read(), b"legacy-photo")


if __name__ == "__main__":
    unittest.main()
