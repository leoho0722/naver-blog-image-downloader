"""AI 解析任務圖片下載與 ZIP 檔名測試。"""

import asyncio
import contextlib
import errno
import io
import json
import os
import unittest
import zipfile
from unittest import mock
from urllib.parse import quote

import boto3
import httpx
from flow_fakes import event_json_lines
from flow_wiring import PRODUCTION_IMAGE_HOSTS, Backend, install_backend_fakes

with mock.patch.object(boto3, "client", return_value=object()):
    from packager import fetcher
    from packager import filenames as zip_filenames

from data_models import JobStatus, PackageStatus

# 核准的圖片主機清單：打包 worker 只會從這些主機下載圖片，和正式模板的 IMAGE_HOSTS 相同（三個主機）
APPROVED_HOSTS = PRODUCTION_IMAGE_HOSTS
# 打包 worker 測試共用的 AI 任務 ID
JOB_ID = "job-1"
# 打包 worker 測試共用的打包 ID：事先在 S3 放好它的 processing 打包文件
PACKAGE_ID = "package-1"
# 事先放進 S3 的 processing 打包文件所保存的快取鍵，格式與後端產生的相同（16 個小寫十六進位字元）
PACKAGE_CACHE_KEY = "0123456789abcdef"
# 事先放進 S3 的 processing 打包文件的建立時間（UTC 秒）
PACKAGE_CREATED_AT = 1_700_000_000
# 任務文件在 S3 的 key
JOB_KEY = f"jobs/{JOB_ID}/{JOB_ID}_results.json"
# 打包文件在 S3 的 key
PACKAGE_STATE_KEY = f"packages/{PACKAGE_ID}/{PACKAGE_ID}_results.json"
# 打包 ZIP 在 S3 的 key
PACKAGE_ZIP_KEY = f"packages/{PACKAGE_ID}/images.zip"
# 打包 log 在 S3 的 key：和打包文件放在同一個 packages/ 資料夾
PACKAGE_LOG_KEY = f"packages/{PACKAGE_ID}/{PACKAGE_ID}_logs.json"
# 圖片網址或轉址目的地被核准主機檢查擋下時，寫進標準輸出與打包 log 的事件名稱
BLOCKED_EVENT = "image_host_blocked"
# 直接呼叫 download_images 的測試帶入的紀錄欄位，和打包 worker 帶入的欄位相同
LOG_FIELDS = {"package_id": PACKAGE_ID, "job_id": JOB_ID, "parser": "regular"}
# 網址解析得出來、但沒有通過 HTTPS 與核准主機檢查的各種寫法，以及預期紀錄的協定與主機（階段都是 url）：
# 非 HTTPS、帶帳密、帶連接埠、主機結尾有句點、清單以外的主機（大小寫混用，紀錄要轉小寫）、沒有主機、沒有協定也沒有主機
BLOCKED_URL_LOG_CASES = (
    ("plain_http", "http://postfiles.pstatic.net/photo.jpg", "http", "postfiles.pstatic.net"),
    ("user_information", "https://user@postfiles.pstatic.net/photo.jpg", "https", "postfiles.pstatic.net"),
    ("explicit_port", "https://postfiles.pstatic.net:443/photo.jpg", "https", "postfiles.pstatic.net"),
    ("trailing_dot", "https://postfiles.pstatic.net./photo.jpg", "https", "postfiles.pstatic.net."),
    ("host_outside_approved_list", "https://Unapproved.Example/photo.jpg", "https", "unapproved.example"),
    ("missing_host", "https:///photo.jpg", "https", ""),
    ("missing_scheme_and_host", "photo.jpg", "", ""),
)
# 網址本身格式錯誤、無法解析的各種寫法：不是字串、空字串、前後有空白、含控制字元、連接埠不是數字
UNPARSEABLE_URLS = (
    42,
    "",
    " https://postfiles.pstatic.net/photo.jpg",
    "https://postfiles.pstatic.net/photo.jpg ",
    "https://postfiles.pstatic.net/photo\x01.jpg",
    "https://postfiles.pstatic.net:abc/photo.jpg",
)


def client_factory_for(handler):
    """建立使用替身傳輸層的 httpx 用戶端。"""

    def factory(**kwargs):
        return httpx.AsyncClient(transport=httpx.MockTransport(handler), **kwargs)

    return factory


def run_package_worker(backend: Backend, image_urls: list, indices: list[int] | None = None):
    """先在 S3 放好已完成的 AI 任務與 processing 的打包文件，再把 package worker 事件直接交給 Lambda 入口

    真實的打包文件在文件不存在時不會被建立，所以一定要先放好 processing 的打包文件，worker 才有文件可以更新。
    indices 是 None 時事件不帶這個欄位，代表打包全部照片。
    """
    job = {
        "job_id": JOB_ID,
        "parser": "ai",
        "status": JobStatus.COMPLETED,
        "result": {"image_urls": image_urls},
    }
    package_document = {
        "package_id": PACKAGE_ID,
        "status": PackageStatus.PROCESSING,
        "job_id": JOB_ID,
        "indices": indices,
        "cache_key": PACKAGE_CACHE_KEY,
        "result": None,
        "created_at": PACKAGE_CREATED_AT,
    }
    backend.s3.seed_json(JOB_KEY, job)
    backend.s3.seed_json(PACKAGE_STATE_KEY, package_document)
    event = {"_async_worker": True, "_worker_type": "package", "package_id": PACKAGE_ID, "job_id": JOB_ID}
    if indices is not None:
        event["indices"] = indices
    backend.handle_event(event)


def open_package_zip(backend: Backend) -> zipfile.ZipFile:
    """讀出 S3 上打包 ZIP 的內容並打開，供檢查檔名與內容"""
    return zipfile.ZipFile(io.BytesIO(backend.s3.read_bytes(PACKAGE_ZIP_KEY)))


class AIImageDownloadTests(unittest.TestCase):
    """AI 任務打包時的圖片下載（主機限制、重新導向）與 ZIP 檔名規則"""

    def setUp(self):
        """先擷取標準輸出，避免直接呼叫 download_images 擋下網址時，image_host_blocked 紀錄洗版整份測試輸出

        要檢查紀錄內容的測試（download_with_log 與各自的 redirect_stdout）會在這個擷取之內再擷取一次，不受影響。
        """
        self.enterContext(contextlib.redirect_stdout(io.StringIO()))

    def collect_downloads(self, urls, **download_arguments):
        """呼叫 fetcher.download_images，用寫入函式收集每張成功下載的照片，回傳（檔名, 內容）列表

        列表依寫入函式被呼叫的順序排列；同時確認 download_images 回傳的檔名列表，和寫入函式收到的檔名完全相同。

        Args:
            urls: 要下載的圖片網址列表
            **download_arguments: 其餘原樣交給 fetcher.download_images 的參數（image_hosts、client_factory 等）
        """
        # 寫入函式收到的（檔名, 內容），依被呼叫的順序排列
        collected = []

        def write_image(filename, content):
            collected.append((filename, content))

        written_filenames = asyncio.run(fetcher.download_images(urls, write_image, **download_arguments))

        self.assertEqual(written_filenames, [filename for filename, _ in collected])
        return collected

    def download(self, urls, handler, *, hosts=APPROVED_HOSTS):
        """下載 urls，回傳下載成功的照片（檔名, 內容）列表"""
        return self.collect_downloads(urls, image_hosts=hosts, client_factory=client_factory_for(handler))

    def download_with_log(self, urls, handler):
        """同 download，另外帶入 LOG_FIELDS 並擷取標準輸出，回傳（下載成功的照片, 標準輸出的 image_host_blocked 行）"""
        with contextlib.redirect_stdout(io.StringIO()) as output:
            downloaded = self.collect_downloads(
                urls,
                image_hosts=APPROVED_HOSTS,
                client_factory=client_factory_for(handler),
                log_fields=LOG_FIELDS,
            )
        return downloaded, event_json_lines(output.getvalue(), BLOCKED_EVENT)

    # spectra-scenario: backend-image-packaging / Reject an image URL or redirect outside the approved hosts
    def test_direct_urls_outside_https_host_policy_are_rejected_without_requests(self):
        """不是 https、帶帳號或連接埠、主機名稱結尾有點或不在核准清單的網址，一律不送出請求就略過"""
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
        """重新導向到核准清單以外的主機時，只請求原本的網址，不會請求導向的目的地"""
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
        """核准主機內的相對路徑重新導向會跟隨；一直重新導向時，最多請求 IMAGE_MAX_REDIRECTS + 1 次就放棄"""
        requests = []
        source = "https://postfiles.pstatic.net/photos/photo.jpg"
        destination = "https://postfiles.pstatic.net/cdn/photo.jpg"

        def relative_redirect_handler(request):
            requests.append(str(request.url))
            if str(request.url) == source:
                return httpx.Response(302, headers={"Location": "../cdn/photo.jpg"}, request=request)
            return httpx.Response(200, content=b"photo-bytes", request=request)

        downloaded = self.download([source], relative_redirect_handler)
        self.assertEqual(requests, [source, destination])
        self.assertEqual(downloaded, [("photo.jpg", b"photo-bytes")])

        loop_requests = []

        def looping_handler(request):
            loop_requests.append(str(request.url))
            return httpx.Response(302, headers={"Location": "/loop.jpg"}, request=request)

        self.assertEqual(self.download([source], looping_handler), [])
        self.assertEqual(len(loop_requests), fetcher.IMAGE_MAX_REDIRECTS + 1)

    # spectra-scenario: backend-image-packaging / Preserve distinct photos with the same source file name
    def test_ai_package_keeps_same_named_photos_and_skips_non_string_url_individually(self):
        """兩張來源檔名相同的照片都會放進 ZIP（第二張加上 _2）；網址不是字串的那一張單獨略過，不影響其他照片"""
        first_url = "https://postfiles.pstatic.net/posts/same.jpg?type=w3840"
        second_url = "https://mblogthumb-phinf.pstatic.net/gallery/same.jpg?type=w3840"
        first_content = b"first-photo-content:" + bytes(range(256)) * 12
        second_content = b"second-photo-content:" + bytes(reversed(range(256))) * 16

        def handler(request):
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

        backend = install_backend_fakes(self)
        self.enterContext(mock.patch.dict(os.environ, {"IMAGE_HOSTS": APPROVED_HOSTS}))
        backend.images.use_handler(handler)

        run_package_worker(backend, [first_url, 42, second_url])

        self.assertEqual(
            backend.images.requested_urls,
            [
                first_url,
                "https://postfiles.pstatic.net/cdn/same.jpg?type=w3840",
                second_url,
            ],
        )
        package = backend.s3.read_json(PACKAGE_STATE_KEY)
        self.assertEqual(package["status"], PackageStatus.COMPLETED)
        self.assertEqual(package["result"]["file_count"], 2)
        with open_package_zip(backend) as archive:
            self.assertEqual(archive.namelist(), ["same.jpg", "same_2.jpg"])
            self.assertEqual(archive.read("same.jpg"), first_content)
            self.assertEqual(archive.read("same_2.jpg"), second_content)

    # spectra-scenario: backend-image-packaging / Preserve distinct photos with the same source file name
    def test_ai_filenames_are_safe_unique_and_below_component_limit(self):
        """ZIP 檔名不含路徑分隔與控制字元、不分大小寫也不重複、不叫 images.zip，長度不超過 MAX_FILENAME_BYTES"""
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

        filenames = zip_filenames.unique_zip_filenames(urls)

        self.assertEqual(len(filenames), len(urls))
        self.assertTrue(all(len(name.encode("utf-8")) <= zip_filenames.MAX_FILENAME_BYTES for name in filenames))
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

        backend = install_backend_fakes(self)
        self.enterContext(mock.patch.dict(os.environ, {"IMAGE_HOSTS": APPROVED_HOSTS}))
        backend.images.use_handler(handler)

        run_package_worker(backend, [image_url])

        self.assertEqual(backend.s3.read_json(PACKAGE_STATE_KEY)["status"], PackageStatus.COMPLETED)
        return open_package_zip(backend)

    def package_ai_photos(self, image_urls, indices=None):
        """以替身下載跑完 AI 任務的打包 worker，可指定選取的索引，回傳已打開的 ZIP 檔供檢查

        每張圖片的內容是「content-of:」加上網址路徑，方便確認哪張照片被放進哪個檔名。
        """

        def handler(request):
            return httpx.Response(200, content=b"content-of:" + request.url.raw_path, request=request)

        backend = install_backend_fakes(self)
        self.enterContext(mock.patch.dict(os.environ, {"IMAGE_HOSTS": APPROVED_HOSTS}))
        backend.images.use_handler(handler)

        run_package_worker(backend, image_urls, indices)

        self.assertEqual(backend.s3.read_json(PACKAGE_STATE_KEY)["status"], PackageStatus.COMPLETED)
        return open_package_zip(backend)

    # spectra-scenario: backend-image-packaging / Keep a Korean source file name
    # spectra-scenario: backend-image-packaging / Keep a Korean source file name / Decode a Korean file name
    def test_ai_package_keeps_percent_encoded_korean_file_name(self):
        """百分比編碼的韓文檔名在 ZIP 裡解碼成原本的韓文"""
        image_url = "https://postfiles.pstatic.net/posts/%EC%82%AC%EC%A7%84_1.jpg?type=w3840"

        with self.package_single_ai_photo(image_url, b"korean-photo") as archive:
            self.assertEqual(archive.namelist(), ["사진_1.jpg"])
            self.assertEqual(archive.read("사진_1.jpg"), b"korean-photo")

    # spectra-scenario: backend-image-packaging / Truncate a long Unicode file name by bytes
    def test_ai_package_truncates_long_korean_file_name_by_bytes(self):
        """很長的韓文檔名依 UTF-8 位元組截短到 255 位元組以內，保留副檔名，ZIP 標記檔名為 UTF-8"""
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
        """檔名保留各語言的文字與數字，表情符號、全形斜線、方向控制字元等其他字元換成底線"""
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
                filenames = zip_filenames.unique_zip_filenames([f"https://postfiles.pstatic.net/{encoded_name}"])
                self.assertEqual(filenames, [expected])

    # spectra-scenario: backend-image-packaging / Name an undecodable photo by its album position
    def test_ai_filenames_fall_back_to_photo_position_for_unsafe_or_undecodable_names(self):
        """檔名無法解碼、含路徑分隔或空字元、清理後沒有主體時，改用 photo_<相簿位置>.jpg"""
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

        filenames = zip_filenames.unique_zip_filenames(urls)

        self.assertEqual(filenames, [f"photo_{position}.jpg" for position in range(1, 9)])

    # spectra-scenario: backend-image-packaging / Name an undecodable photo by its album position
    def test_ai_package_names_undecodable_photo_by_album_position(self):
        """選取部分照片時，無法解碼的檔名用它在相簿中的位置命名，不是在選取範圍內的順序"""
        base = "https://postfiles.pstatic.net/posts/"
        image_urls = [f"{base}first.jpg", f"{base}second.jpg", f"{base}%FFthird.jpg"]

        # 選取 [0, 2]：第 3 張的檔名無法解碼，在 ZIP 內要叫 photo_3.jpg，不是選取範圍內的第 2 個 photo_2.jpg
        with self.package_ai_photos(image_urls, indices=[0, 2]) as archive:
            self.assertEqual(sorted(archive.namelist()), ["first.jpg", "photo_3.jpg"])
            self.assertIn(b"third", archive.read("photo_3.jpg"))
            self.assertIn(b"first", archive.read("first.jpg"))

    # spectra-scenario: backend-image-packaging / Name an undecodable photo by its album position
    def test_ai_package_single_selection_uses_actual_album_position(self):
        """只選一張照片時，備用檔名也用它在相簿中實際的位置"""
        base = "https://postfiles.pstatic.net/posts/"
        image_urls = [f"{base}first.jpg", f"{base}second.jpg", f"{base}%FFthird.jpg"]

        # 只選相簿第 3 張（索引 2）：備用檔名要用它在相簿中實際的位置 3，不是選取範圍內的第 1 個
        with self.package_ai_photos(image_urls, indices=[2]) as archive:
            self.assertEqual(archive.namelist(), ["photo_3.jpg"])
            self.assertIn(b"third", archive.read("photo_3.jpg"))

    # spectra-scenario: backend-image-packaging / Name an undecodable photo by its album position
    def test_ai_package_without_indices_names_photos_by_positions_one_to_n(self):
        """沒有選取索引時打包全部照片，備用檔名的位置就是 1 到 N"""
        base = "https://postfiles.pstatic.net/posts/"
        image_urls = [f"{base}first.jpg", f"{base}%FFsecond.jpg", f"{base}third.jpg"]

        with self.package_ai_photos(image_urls) as archive:
            self.assertEqual(sorted(archive.namelist()), ["first.jpg", "photo_2.jpg", "third.jpg"])
            self.assertIn(b"second", archive.read("photo_2.jpg"))

    # spectra-scenario: backend-image-packaging / Name an undecodable photo by its album position
    def test_ai_filenames_use_given_album_positions_for_fallback_names(self):
        """unique_zip_filenames 的備用檔名使用傳入的相簿位置；沒有傳入時位置就是 1 到 N"""
        base = "https://postfiles.pstatic.net/"
        urls = [f"{base}first.jpg", f"{base}%FFabc.jpg", f"{base}___.jpg"]

        filenames = zip_filenames.unique_zip_filenames(urls, album_positions=[1, 3, 7])

        # 第 2 個網址無法解碼、第 3 個網址清理後沒有檔名主體，兩者都改用各自的相簿位置
        self.assertEqual(filenames, ["first.jpg", "photo_3.jpg", "photo_7.jpg"])
        # 沒有給位置時，位置就是 1 到 N
        self.assertEqual(zip_filenames.unique_zip_filenames(urls), ["first.jpg", "photo_2.jpg", "photo_3.jpg"])
        self.assertEqual(
            zip_filenames.unique_zip_filenames(urls),
            zip_filenames.unique_zip_filenames(urls, album_positions=[1, 2, 3]),
        )

    def test_ai_filenames_reject_album_positions_with_different_length(self):
        """相簿位置的數量和網址數量不同時拋出 ValueError，不去猜對應關係"""
        urls = ["https://postfiles.pstatic.net/first.jpg", "https://postfiles.pstatic.net/second.jpg"]

        with self.assertRaises(ValueError):
            zip_filenames.unique_zip_filenames(urls, album_positions=[1])

    # spectra-scenario: backend-image-packaging / Truncate a long Unicode file name by bytes
    def test_ai_filenames_truncate_by_utf8_bytes_without_splitting_characters(self):
        """截短檔名時以 UTF-8 位元組計算，不會留下被切成一半的字元"""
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
                filenames = zip_filenames.unique_zip_filenames([f"https://postfiles.pstatic.net/{quote(stem)}.jpg"])

                self.assertEqual(filenames, [expected])
                encoded = filenames[0].encode("utf-8")
                self.assertLessEqual(len(encoded), 255)
                self.assertEqual(encoded.decode("utf-8"), filenames[0])
                self.assertTrue(filenames[0].endswith(".jpg"))

    # spectra-scenario: backend-image-packaging / Truncate a long Unicode file name by bytes
    # spectra-scenario: backend-image-packaging / Preserve distinct photos with the same source file name
    def test_ai_filenames_stay_unique_and_within_limit_after_truncation(self):
        """截短後撞名的檔名加上 _2、_3 區分，加上後綴之後仍在 255 位元組以內"""
        base = "https://postfiles.pstatic.net/"
        urls = [
            f"{base}{quote('가' * 100)}.jpg",
            f"{base}{quote('가' * 100)}.jpg",
            # 截短後會與前兩個相同
            f"{base}{quote('가' * 90 + 'a')}.jpg",
        ]

        filenames = zip_filenames.unique_zip_filenames(urls)

        # 後綴 "_2" 與 ".jpg" 共 6 位元組，剩 249 位元組，剛好 83 個字，整個檔名 255 位元組
        self.assertEqual(filenames, ["가" * 83 + ".jpg", "가" * 83 + "_2.jpg", "가" * 83 + "_3.jpg"])
        self.assertTrue(all(len(name.encode("utf-8")) <= 255 for name in filenames))

    # spectra-scenario: backend-image-packaging / Fail the package when the approved hosts are not configured
    def test_missing_ai_host_configuration_fails_before_request(self):
        """AI 任務版本：IMAGE_HOSTS 是空字串時，打包失敗，沒有建立下載用戶端，也沒有請求任何圖片

        一般任務的版本（環境變數缺少，以及列出核准清單以外的主機）在 test_packaging_flow.py。
        """
        backend = install_backend_fakes(self)
        self.enterContext(mock.patch.dict(os.environ, {"IMAGE_HOSTS": ""}))

        run_package_worker(backend, ["https://postfiles.pstatic.net/photo.jpg"])

        # 沒有建立任何下載用的 HTTP 用戶端，也沒有請求任何圖片網址
        self.assertEqual(backend.images.client_options, [])
        self.assertEqual(backend.images.requested_urls, [])
        package = backend.s3.read_json(PACKAGE_STATE_KEY)
        self.assertEqual(package["status"], PackageStatus.FAILED)
        # 使用者看到的是固定訊息加上錯誤代碼 1003（圖片主機設定無法使用），不含設定值或例外原文
        self.assertEqual(package["result"]["error"], "打包時發生錯誤，請稍後再試。（錯誤代碼：1003）")

    # spectra-scenario: backend-image-packaging / Reject an image URL or redirect outside the approved hosts
    def test_blocked_urls_write_one_log_line_with_stage_scheme_and_host(self):
        """網址解析得出來但沒有通過檢查：每種寫法各留下一行紀錄，只有 stage、scheme、host 與帶入的欄位，沒有發出請求"""
        for case_name, url, scheme, host in BLOCKED_URL_LOG_CASES:
            with self.subTest(case_name=case_name):
                requests = []

                def handler(request, requests=requests):
                    requests.append(str(request.url))
                    return httpx.Response(200, content=b"unexpected", request=request)

                downloaded, lines = self.download_with_log([url], handler)

                self.assertEqual(downloaded, [])
                self.assertEqual(requests, [])
                self.assertEqual(len(lines), 1)
                self.assertEqual(
                    json.loads(lines[0]),
                    {"event": BLOCKED_EVENT, **LOG_FIELDS, "stage": "url", "scheme": scheme, "host": host},
                )

    # spectra-scenario: backend-image-packaging / Reject an image URL or redirect outside the approved hosts
    def test_blocked_redirect_destinations_write_log_line_with_redirect_stage(self):
        """核准主機轉址到不能請求的目的地（清單以外的主機、非 HTTPS、省略協定的網址）：紀錄的 stage 是 redirect"""
        source = "https://postfiles.pstatic.net/photos/photo.jpg"
        cases = (
            ("host_outside_approved_list", "https://images.example/b.jpg?token=secret", "https", "images.example"),
            ("plain_http_on_approved_host", "http://postfiles.pstatic.net/b.jpg", "http", "postfiles.pstatic.net"),
            ("scheme_relative_outside_approved_list", "//images.example/b.jpg", "https", "images.example"),
        )
        for case_name, location, scheme, host in cases:
            with self.subTest(case_name=case_name):
                requests = []

                def handler(request, requests=requests, location=location):
                    requests.append(str(request.url))
                    return httpx.Response(302, headers={"Location": location}, request=request)

                downloaded, lines = self.download_with_log([source], handler)

                self.assertEqual(downloaded, [])
                # 只請求了原本的網址，轉址目的地沒有被請求
                self.assertEqual(requests, [source])
                self.assertEqual(len(lines), 1)
                self.assertEqual(
                    json.loads(lines[0]),
                    {"event": BLOCKED_EVENT, **LOG_FIELDS, "stage": "redirect", "scheme": scheme, "host": host},
                )
                # 整行不含轉址目的地的路徑與查詢字串
                for fragment in ("/b.jpg", "token", "secret"):
                    self.assertNotIn(fragment, lines[0])

    def test_unparseable_urls_and_redirects_write_no_blocked_log(self):
        """網址本身格式錯誤（不是字串、空字串、前後有空白、含控制字元、連接埠不是數字）、轉址的 Location 是空字串，
        以及轉址次數超過上限，都只算下載失敗，不寫 image_host_blocked 紀錄"""
        requests = []

        def unexpected_handler(request):
            requests.append(str(request.url))
            return httpx.Response(200, content=b"unexpected", request=request)

        for url in UNPARSEABLE_URLS:
            with self.subTest(url=url):
                downloaded, lines = self.download_with_log([url], unexpected_handler)

                self.assertEqual(downloaded, [])
                self.assertEqual(lines, [])
        self.assertEqual(requests, [])

        source = "https://postfiles.pstatic.net/photos/photo.jpg"
        with self.subTest(case_name="empty_location"):
            requests.clear()

            def empty_location_handler(request):
                requests.append(str(request.url))
                return httpx.Response(302, headers={"Location": ""}, request=request)

            downloaded, lines = self.download_with_log([source], empty_location_handler)

            self.assertEqual(downloaded, [])
            self.assertEqual(lines, [])
            self.assertEqual(requests, [source])

        with self.subTest(case_name="too_many_redirects"):
            requests.clear()

            def looping_handler(request):
                requests.append(str(request.url))
                return httpx.Response(302, headers={"Location": "/loop.jpg"}, request=request)

            downloaded, lines = self.download_with_log([source], looping_handler)

            self.assertEqual(downloaded, [])
            self.assertEqual(lines, [])
            self.assertEqual(len(requests), fetcher.IMAGE_MAX_REDIRECTS + 1)

    def test_blocked_log_has_only_event_stage_scheme_and_host_without_log_fields(self):
        """沒有帶入 log_fields 時，紀錄只有 event、stage、scheme、host"""
        with contextlib.redirect_stdout(io.StringIO()) as output:
            downloaded = self.collect_downloads(
                ["https://images.example/a.jpg"],
                image_hosts=APPROVED_HOSTS,
                client_factory=client_factory_for(lambda request: httpx.Response(200, request=request)),
            )

        self.assertEqual(downloaded, [])
        lines = event_json_lines(output.getvalue(), BLOCKED_EVENT)
        self.assertEqual(len(lines), 1)
        self.assertEqual(
            json.loads(lines[0]),
            {"event": BLOCKED_EVENT, "stage": "url", "scheme": "https", "host": "images.example"},
        )

    def test_download_without_hosts_argument_reads_environment(self):
        """沒有傳入主機清單時改讀環境變數 IMAGE_HOSTS，不是「不檢查」；用戶端也不會自動跟隨轉址"""
        approved_url = "https://postfiles.pstatic.net/photos/approved.jpg"
        unlisted_url = "https://mblogthumb-phinf.pstatic.net/photos/unlisted.jpg"
        requests = []
        client_options = []

        def handler(request):
            requests.append(str(request.url))
            return httpx.Response(200, content=b"photo-bytes", request=request)

        def recording_factory(**kwargs):
            client_options.append(dict(kwargs))
            return client_factory_for(handler)(**kwargs)

        # 環境變數只列出 postfiles.pstatic.net：另一個核准主機不在這次的設定裡，也不能下載
        with mock.patch.dict(os.environ, {"IMAGE_HOSTS": "postfiles.pstatic.net"}):
            downloaded = self.collect_downloads([approved_url, unlisted_url], client_factory=recording_factory)

        self.assertEqual(downloaded, [("approved.jpg", b"photo-bytes")])
        self.assertEqual(requests, [approved_url])
        self.assertEqual(len(client_options), 1)
        self.assertIs(client_options[0]["follow_redirects"], False)

    def test_download_without_hosts_argument_fails_when_environment_is_missing(self):
        """沒有傳入主機清單、環境變數又缺少時，在建立用戶端與發出任何請求之前就拋出錯誤，不會退回成不檢查"""
        requests = []
        client_options = []

        def handler(request):
            requests.append(str(request.url))
            return httpx.Response(200, content=b"unexpected", request=request)

        def recording_factory(**kwargs):
            client_options.append(dict(kwargs))
            return client_factory_for(handler)(**kwargs)

        with mock.patch.dict(os.environ):
            os.environ.pop("IMAGE_HOSTS", None)
            with self.assertRaises(ValueError) as raised:
                self.collect_downloads(
                    ["https://postfiles.pstatic.net/photos/photo.jpg"],
                    client_factory=recording_factory,
                )

        self.assertEqual(str(raised.exception), "IMAGE_HOSTS 未設定或沒有有效的圖片主機。")
        self.assertEqual(client_options, [])
        self.assertEqual(requests, [])

    def test_write_failure_is_raised_and_not_counted_as_a_failed_download(self):
        """寫入函式拋出的例外（例如暫存空間不足）直接往外拋，不會被當成那張照片下載失敗而略過"""
        first_url = "https://postfiles.pstatic.net/photos/first.jpg"
        second_url = "https://postfiles.pstatic.net/photos/second.jpg"
        # 寫入函式收到的檔名，依被呼叫的順序排列
        written_filenames = []

        def handler(request):
            return httpx.Response(200, content=b"photo-bytes", request=request)

        def failing_write_image(filename, content):
            written_filenames.append(filename)
            raise OSError(errno.ENOSPC, "No space left on device")

        with self.assertRaises(OSError) as raised:
            asyncio.run(
                fetcher.download_images(
                    [first_url, second_url],
                    failing_write_image,
                    image_hosts=APPROVED_HOSTS,
                    client_factory=client_factory_for(handler),
                )
            )

        self.assertEqual(raised.exception.errno, errno.ENOSPC)
        # 第一次寫入就失敗，整個下載中止，沒有再寫第二張
        self.assertEqual(written_filenames, ["first.jpg"])

    # spectra-scenario: backend-image-packaging / Reject an image URL or redirect outside the approved hosts
    # spectra-scenario: backend-image-packaging / Reject an image URL or redirect outside the approved hosts / Blocked destinations
    def test_ai_package_never_requests_redirect_destination_outside_approved_hosts(self):
        """範例表第 3 列（AI 任務）：核准主機轉址到 images.example，不請求轉址目的地，那張照片算下載失敗，並留下一筆紀錄

        同一個任務另放一張可下載的核准照片，所以打包仍完成，檔案數只算成功的那一張。
        紀錄的 stage 是 redirect、parser 是 ai，整行不含網址的路徑。
        一般任務的前兩列在 test_packaging_flow.py。
        """
        blocked_source = "https://postfiles.pstatic.net/a.jpg"
        blocked_destination = "https://images.example/b.jpg"
        good_url = "https://mblogthumb-phinf.pstatic.net/posts/good.jpg"
        backend = install_backend_fakes(self)
        self.enterContext(mock.patch.dict(os.environ, {"IMAGE_HOSTS": APPROVED_HOSTS}))
        backend.images.serve(blocked_source, b"redirect", status=302, headers={"Location": blocked_destination})
        # 被擋目的地即使有安排內容，也不能被請求到
        backend.images.serve(blocked_destination, b"must-not-be-fetched")
        backend.images.serve(good_url, b"good-photo")

        with contextlib.redirect_stdout(io.StringIO()) as output:
            run_package_worker(backend, [blocked_source, good_url])

        self.assertCountEqual(backend.images.requested_urls, [blocked_source, good_url])
        self.assertNotIn(blocked_destination, backend.images.requested_urls)
        package = backend.s3.read_json(PACKAGE_STATE_KEY)
        self.assertEqual(package["status"], PackageStatus.COMPLETED)
        self.assertEqual(package["result"]["file_count"], 1)
        with open_package_zip(backend) as archive:
            self.assertEqual(archive.namelist(), ["good.jpg"])
            self.assertEqual(archive.read("good.jpg"), b"good-photo")

        expected = {
            "event": BLOCKED_EVENT,
            "package_id": PACKAGE_ID,
            "job_id": JOB_ID,
            "parser": "ai",
            "stage": "redirect",
            "scheme": "https",
            "host": "images.example",
        }
        lines = event_json_lines(output.getvalue(), BLOCKED_EVENT)
        self.assertEqual(len(lines), 1)
        self.assertEqual(json.loads(lines[0]), expected)
        for fragment in ("/a.jpg", "/b.jpg"):
            self.assertNotIn(fragment, lines[0])
        # 打包 log 有同一筆紀錄，只多一個 timestamp
        logged_entries = [
            entry for entry in backend.s3.read_json(PACKAGE_LOG_KEY)["logs"] if entry.get("event") == BLOCKED_EVENT
        ]
        self.assertEqual(len(logged_entries), 1)
        logged_entry = dict(logged_entries[0])
        self.assertIsInstance(logged_entry.pop("timestamp"), int | float)
        self.assertEqual(logged_entry, expected)


if __name__ == "__main__":
    unittest.main()
