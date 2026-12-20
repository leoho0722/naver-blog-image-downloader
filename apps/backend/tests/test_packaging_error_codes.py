"""打包錯誤代碼的測試：代碼的數值與說明、例外的歸類，以及 IMAGE_HOSTS 設定錯誤的例外種類

這些測試只看 packager.error_codes 與 packager.fetcher，不建立打包、不連網、也不碰 S3。
代碼的說明文字在這裡逐字寫出，不從被測模組取得，所以說明被改錯時測試會失敗。
"""

import errno
import os
import unittest
from unittest import mock

import boto3
from boto3.exceptions import S3UploadFailedError

# 匯入 packager.error_codes 會連帶載入 storage.s3，那個模組載入時會建立 S3 client。
# 這裡只測分類函式，所以匯入時先換成假的 client，和 flow_wiring、test_ai_image_download 的做法相同
with mock.patch.object(boto3, "client", return_value=object()):
    from packager import error_codes, fetcher


class PackagingErrorMeaningTests(unittest.TestCase):
    """代碼查表：範例表的每一列都得到表中的說明，每個代碼都有說明，而且數值不重複"""

    # spectra-scenario: backend-image-packaging / Look up the meaning of every packaging error code
    # spectra-scenario: backend-image-packaging / Look up the meaning of every packaging error code / packaging error codes
    def test_look_up_the_meaning_of_every_listed_code(self):
        """範例表的六列：1000 到 1004 各得到自己的說明，查不到的 9999 得到「未知的錯誤代碼」"""
        expected_meanings = {
            1000: "其他非預期的錯誤",
            1001: "打包服務的暫存空間不足",
            1002: "ZIP 上傳到 S3 失敗",
            1003: "圖片主機設定（IMAGE_HOSTS）無法使用",
            1004: "打包沒有在期限內完成",
            9999: "未知的錯誤代碼",
        }
        for code_value, expected_meaning in expected_meanings.items():
            with self.subTest(code_value=code_value):
                self.assertEqual(error_codes.packaging_error_meaning(code_value), expected_meaning)

    def test_every_member_has_a_meaning_and_no_two_members_share_a_value(self):
        """每個 PackagingErrorCode 成員都有說明（不是「未知的錯誤代碼」），數值也不重複"""
        for member in error_codes.PackagingErrorCode:
            with self.subTest(member=member.name):
                self.assertNotEqual(error_codes.packaging_error_meaning(member.value), "未知的錯誤代碼")
        member_values = [member.value for member in error_codes.PackagingErrorCode]
        self.assertEqual(len(set(member_values)), len(error_codes.PackagingErrorCode))

    def test_values_that_are_not_listed_codes_return_the_unknown_text(self):
        """不在對照表裡、或不是整數的值，都回傳「未知的錯誤代碼」，不拋出例外"""
        for value in [0, -1, 1005, "1001", None, [1000]]:
            with self.subTest(value=value):
                self.assertEqual(error_codes.packaging_error_meaning(value), "未知的錯誤代碼")


class PackagingFailureMessageTests(unittest.TestCase):
    """失敗訊息：固定句後面附上錯誤代碼，1000 到 1004 的訊息逐字符合；不是整數或是布林值的輸入拋出 TypeError"""

    # spectra-scenario: backend-image-packaging / Hide the error of an unexpected packaging failure
    def test_message_of_each_code_from_1000_to_1004_is_the_fixed_sentence_and_the_code(self):
        """1000 到 1004 的訊息逐字符合；傳入 PackagingErrorCode 的成員時，結果與傳入整數相同"""
        expected_messages = {
            1000: "打包時發生錯誤，請稍後再試。（錯誤代碼：1000）",
            1001: "打包時發生錯誤，請稍後再試。（錯誤代碼：1001）",
            1002: "打包時發生錯誤，請稍後再試。（錯誤代碼：1002）",
            1003: "打包時發生錯誤，請稍後再試。（錯誤代碼：1003）",
            1004: "打包時發生錯誤，請稍後再試。（錯誤代碼：1004）",
        }
        for code_value, expected_message in expected_messages.items():
            with self.subTest(code_value=code_value):
                self.assertEqual(error_codes.packaging_failure_message(code_value), expected_message)
                member = error_codes.PackagingErrorCode(code_value)
                self.assertEqual(error_codes.packaging_failure_message(member), expected_message)

    def test_values_that_are_not_integers_or_are_booleans_raise_type_error(self):
        """字串、None、清單、小數與布林值都拋出 TypeError，不組出任何訊息"""
        for value in ["1001", None, [1001], 1001.0, True, False]:
            with self.subTest(value=value):
                with self.assertRaises(TypeError):
                    error_codes.packaging_failure_message(value)


class ClassifyPackagingErrorTests(unittest.TestCase):
    """例外歸類：依例外的種類與 errno 決定代碼，沒有符合的一律歸到非預期的錯誤"""

    def test_classify_each_kind_of_error(self):
        """五種例外各歸到對應的代碼；其他的 OSError 與一般的 ValueError 都歸到 1000"""
        image_hosts_error = fetcher.ImageHostsConfigurationError("IMAGE_HOSTS 未設定或沒有有效的圖片主機。")
        cases = [
            (
                "寫入時空間不足（errno 是 ENOSPC）",
                OSError(errno.ENOSPC, "No space left on device"),
                error_codes.PackagingErrorCode.STORAGE_FULL,
            ),
            (
                "沒有權限（errno 是 13，不是 ENOSPC）",
                PermissionError(13, "Permission denied"),
                error_codes.PackagingErrorCode.UNEXPECTED,
            ),
            (
                "ZIP 上傳到 S3 失敗",
                S3UploadFailedError("Failed to upload images.zip"),
                error_codes.PackagingErrorCode.UPLOAD_FAILED,
            ),
            (
                "IMAGE_HOSTS 設定無法使用",
                image_hosts_error,
                error_codes.PackagingErrorCode.IMAGE_HOSTS_INVALID,
            ),
            (
                "一般的 ValueError",
                ValueError("其他"),
                error_codes.PackagingErrorCode.UNEXPECTED,
            ),
        ]
        for label, error, expected_code in cases:
            with self.subTest(label=label):
                self.assertIs(error_codes.classify_packaging_error(error), expected_code)

    def test_no_error_is_classified_as_the_deadline_code(self):
        """各種例外都不會歸到 1004（DEADLINE_EXCEEDED），這個代碼只在打包服務收斂逾期的打包時使用"""
        errors = [
            OSError(errno.ENOSPC, "No space left on device"),
            PermissionError(13, "Permission denied"),
            S3UploadFailedError("Failed to upload images.zip"),
            fetcher.ImageHostsConfigurationError("IMAGE_HOSTS 未設定或沒有有效的圖片主機。"),
            ValueError("其他"),
            RuntimeError("其他"),
            TimeoutError("逾時"),
        ]
        for error in errors:
            with self.subTest(error=type(error).__name__):
                code = error_codes.classify_packaging_error(error)
                self.assertIsNot(code, error_codes.PackagingErrorCode.DEADLINE_EXCEEDED)


class ImageHostsConfigurationErrorTests(unittest.TestCase):
    """IMAGE_HOSTS 設定錯誤：是 ValueError 的子類別，訊息文字不變，歸到 IMAGE_HOSTS_INVALID（1003）"""

    def test_is_a_value_error_subclass(self):
        """既有以 ValueError 判斷的程式與測試照常運作"""
        self.assertTrue(issubclass(fetcher.ImageHostsConfigurationError, ValueError))

    def test_each_setting_problem_raises_it_with_the_same_message(self):
        """設定缺少、是空字串、列出未核准的主機，或清單含有非字串，都拋出這個類別，訊息文字不變"""
        cases = [
            ("設定缺少", None, "IMAGE_HOSTS 未設定或沒有有效的圖片主機。"),
            ("空字串", "", "IMAGE_HOSTS 必須只列出核准的 HTTPS 圖片主機。"),
            ("列出未核准的主機", "example.com", "IMAGE_HOSTS 必須只列出核准的 HTTPS 圖片主機。"),
            ("清單含有非字串", ["postfiles.pstatic.net", 123], "IMAGE_HOSTS 設定格式錯誤。"),
        ]
        for label, configured_value, expected_message in cases:
            with self.subTest(label=label), mock.patch.dict(os.environ):
                # 設定缺少時會讀環境變數，所以先清掉 IMAGE_HOSTS；其他情形不受環境變數影響
                os.environ.pop("IMAGE_HOSTS", None)
                with self.assertRaises(fetcher.ImageHostsConfigurationError) as raised:
                    fetcher.get_image_hosts(configured_value)
                self.assertEqual(str(raised.exception), expected_message)

    def test_error_raised_by_get_image_hosts_is_classified_as_image_hosts_invalid(self):
        """get_image_hosts 在設定缺少時拋出的錯誤，歸類後得到 IMAGE_HOSTS_INVALID（1003）"""
        with mock.patch.dict(os.environ):
            os.environ.pop("IMAGE_HOSTS", None)
            with self.assertRaises(fetcher.ImageHostsConfigurationError) as raised:
                fetcher.get_image_hosts()
        self.assertIs(
            error_codes.classify_packaging_error(raised.exception),
            error_codes.PackagingErrorCode.IMAGE_HOSTS_INVALID,
        )
