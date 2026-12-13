"""blog_url.check_blog_url 的單元測試：直接呼叫檢查函式，逐項驗證 Naver 部落格網址的規則。

檢查函式是只用標準函式庫的純函式，所以不需要 AWS 設定、Lambda 替身或瀏覽器。
表格直接對應規格「Python opens only Naver blog URLs」的三張範例表：
- check results：函式本身的回傳值，任何輸入都不拋出例外；
- rejected blog URL values 與 accepted blog URL values：提交入口兩張範例表裡的每一個值。
另外補上依需求內文推導出來的寫法（空帳號、連接埠 0、控制字元、以位元組計算長度……），
守住「只放行兩個固定主機」這條安全邊界；這些補充的寫法不在規格範例表裡，所以不標 spectra-scenario。
"""

import ast
import pathlib
import sys
import unittest

from blog_url import BLOG_URL_REJECTED_MESSAGE, check_blog_url

# BLOG_URL_MODULE_PATH 是 src/blog_url.py 的路徑，用來檢查這個模組只匯入標準函式庫
BLOG_URL_MODULE_PATH = pathlib.Path(__file__).resolve().parent.parent / "src" / "blog_url.py"

# URL_PREFIX 是長度邊界測試資料的開頭，23 個字元，每個字元都是 1 個 UTF-8 位元組
URL_PREFIX = "https://blog.naver.com/"

# LONGEST_ACCEPTED_URL 是剛好 2048 位元組的網址（開頭 23 位元組加 2025 個 a），規格允許的最長長度
LONGEST_ACCEPTED_URL = URL_PREFIX + "a" * 2025

# TOO_LONG_URL 是 2049 位元組的網址（開頭 23 位元組加 2026 個 a），比上限多 1 位元組
TOO_LONG_URL = URL_PREFIX + "a" * 2026

# LONGEST_MULTIBYTE_URL 是剛好 2048 位元組的網址：開頭 23 位元組加 675 個「長」字（每個 3 位元組），字元數遠少於 2048
LONGEST_MULTIBYTE_URL = URL_PREFIX + "\u9577" * 675

# TOO_LONG_MULTIBYTE_URL 是 2051 位元組的網址：開頭 23 位元組加 676 個「長」字，字元數只有 699，長度要以位元組計算才擋得下
TOO_LONG_MULTIBYTE_URL = URL_PREFIX + "\u9577" * 676

# UNICODE_QUERY_URL 是查詢參數帶非 ASCII 字元（韓文「한글」）與片段的網址；路徑、查詢參數與片段都不檢查，要原樣保留
UNICODE_QUERY_URL = "https://blog.naver.com/user/1?q=\ud55c\uae00&a=b#frag"

# CHECK_RESULT_CASES 是規格範例「check results」的每一列：（情況名稱, 輸入, 預期回傳值），預期 None 代表不合格
CHECK_RESULT_CASES = (
    ("桌面版網址", "https://blog.naver.com/user/1", "https://blog.naver.com/user/1"),
    ("手機版網址與前後空白", " https://m.blog.naver.com/user/1 ", "https://m.blog.naver.com/user/1"),
    ("冒號後沒有連接埠", "https://blog.naver.com:/user/1", "https://blog.naver.com:/user/1"),
    ("連接埠不是數字", "https://blog.naver.com:abc/user/1", None),
    ("方括號沒有成對", "https://[blog.naver.com/user/1", None),
    ("落單的代理字元", "https://blog.naver.com/user/1?q=\ud800", None),
    ("None", None, None),
    ("清單", ["https://blog.naver.com/user/1"], None),
)

# REJECTED_BLOG_URL_CASES 是規格範例「rejected blog URL values」的每一列：（不合格的原因, 提交的值）
REJECTED_BLOG_URL_CASES = (
    ("主機不是 Naver 部落格", "https://example.com/"),
    ("scheme 不是 https", "http://blog.naver.com/user/1"),
    ("主機只是開頭像 Naver 部落格", "https://blog.naver.com.evil.example/user/1"),
    ("Naver 網址只在查詢參數裡", "https://evil.example/?u=https://blog.naver.com/user/1"),
    ("有帳號", "https://user@blog.naver.com/user/1"),
    ("有帳號與反斜線", "https://evil.example\\@blog.naver.com/user/1"),
    ("有連接埠號碼", "https://blog.naver.com:443/user/1"),
    ("主機結尾有點", "https://blog.naver.com./user/1"),
    ("主機裡有 tab", "https://bl\tog.naver.com/user/1"),
    ("沒有網路位置", "https:blog.naver.com/user/1"),
    ("2049 位元組", TOO_LONG_URL),
    ("只有空白", "   "),
    ("不是字串", 123),
)

# ACCEPTED_BLOG_URL_CASES 是規格範例「accepted blog URL values」的每一列：（情況名稱, 提交的值, 預期保存的網址）
ACCEPTED_BLOG_URL_CASES = (
    ("手機版網址", "https://m.blog.naver.com/user/1", "https://m.blog.naver.com/user/1"),
    ("大寫的 scheme 與主機", "HTTPS://BLOG.NAVER.COM/user/1", "HTTPS://BLOG.NAVER.COM/user/1"),
    ("前後有空白與換行", "  https://blog.naver.com/user/1\n", "https://blog.naver.com/user/1"),
    ("部落格首頁，不檢查路徑", "https://blog.naver.com/user", "https://blog.naver.com/user"),
    ("剛好 2048 位元組", LONGEST_ACCEPTED_URL, LONGEST_ACCEPTED_URL),
)

# EXTRA_REJECTED_CASES 是規格範例表以外、依需求內文的規則推導出來必須不合格的寫法：（不合格的原因, 輸入）
EXTRA_REJECTED_CASES = (
    ("空字串", ""),
    ("沒有 scheme", "blog.naver.com/user/1"),
    ("只有雙斜線開頭", "//blog.naver.com/user/1"),
    ("scheme 是 ftp", "ftp://blog.naver.com/user/1"),
    ("空的帳號", "https://@blog.naver.com/user/1"),
    ("空的帳號與密碼", "https://:@blog.naver.com/user/1"),
    ("帳號與密碼", "https://user:pass@blog.naver.com/user/1"),
    ("Naver 主機寫在帳號位置，真正的主機是別人", "https://blog.naver.com@evil.example/user/1"),
    ("路徑裡有反斜線", "https://blog.naver.com/user\\1"),
    ("用反斜線代替雙斜線", "https:\\\\blog.naver.com/user/1"),
    ("連接埠是 0", "https://blog.naver.com:0/user/1"),
    ("連接埠超出範圍", "https://blog.naver.com:99999/user/1"),
    ("手機版主機帶連接埠", "https://m.blog.naver.com:443/user/1"),
    ("主機含百分比編碼", "https://blog.naver.com%2f.evil.example/user/1"),
    ("主機用全形字元書寫", "https://\uff42\uff4c\uff4f\uff47.naver.com/user/1"),
    ("主機後面有空白字元", "https://blog.naver.com /user/1"),
    ("主機是 IPv6 位址", "https://[::1]/user/1"),
    ("方括號前面夾帶別人的主機", "https://evil.example[blog.naver.com]/user/1"),
    ("別人的主機後面接片段", "https://evil.example#@blog.naver.com/user/1"),
    ("別人的主機後面接查詢參數", "https://evil.example?@blog.naver.com/user/1"),
    ("開頭有 NUL", "\x00https://blog.naver.com/user/1"),
    ("結尾有 NUL", "https://blog.naver.com/user/1\x00"),
    ("中間有換行", "https://blog.naver.com/user/1\nhttps://evil.example/"),
    ("主機裡有 CR", "https://blog.\rnaver.com/user/1"),
    ("路徑裡有 DEL", "https://blog.naver.com/user/\x7f1"),
    ("路徑裡有 U+001F", "https://blog.naver.com/user\x1f/1"),
    ("主機裡有落單的代理字元", "https://blog.naver.com\ud800/user/1"),
    ("位元組超過 2048 但字元數不到 2048", TOO_LONG_MULTIBYTE_URL),
    ("位元組字串", b"https://blog.naver.com/user/1"),
    ("字典", {"blog_url": "https://blog.naver.com/user/1"}),
    ("元組", ("https://blog.naver.com/user/1",)),
    ("布林值", True),
    ("浮點數", 1.5),
    ("一般物件", object()),
)

# EXTRA_ACCEPTED_CASES 是規格範例表以外、依需求內文的規則推導出來必須合格的寫法：（情況名稱, 輸入, 預期回傳值）
EXTRA_ACCEPTED_CASES = (
    ("大小寫混合的主機", "https://Blog.Naver.COM/user/1", "https://Blog.Naver.COM/user/1"),
    ("前後有全形空白", "\u3000https://blog.naver.com/user/1\u3000", "https://blog.naver.com/user/1"),
    ("前後有 tab 與換行", "\t\r\n https://m.blog.naver.com/user/1 \r\n", "https://m.blog.naver.com/user/1"),
    ("沒有路徑", "https://blog.naver.com", "https://blog.naver.com"),
    ("只有斜線", "https://blog.naver.com/", "https://blog.naver.com/"),
    ("查詢參數與片段不檢查", UNICODE_QUERY_URL, UNICODE_QUERY_URL),
    ("以位元組計算剛好 2048", LONGEST_MULTIBYTE_URL, LONGEST_MULTIBYTE_URL),
)


class BlogUrlCheckTests(unittest.TestCase):
    """check_blog_url 的規則：只放行 https 的 blog.naver.com 與 m.blog.naver.com，其他回傳 None，不拋錯。"""

    def assert_all_rejected(self, cases: tuple[tuple[str, object], ...]) -> None:
        """表格裡的每個值都必須不合格（回傳 None）；檢查函式拋出例外時，該列的子測試也會失敗。"""
        for case_name, value in cases:
            with self.subTest(case_name=case_name):
                self.assertIsNone(check_blog_url(value))

    def assert_all_accepted(self, cases: tuple[tuple[str, str, str], ...]) -> None:
        """表格裡的每個值都必須合格，而且回傳的是預期保存的網址（只去掉前後空白）。"""
        for case_name, value, stored in cases:
            with self.subTest(case_name=case_name):
                self.assertEqual(check_blog_url(value), stored)

    # spectra-scenario: backend-photo-extraction / Check a blog URL without raising / check results
    def test_check_results_table(self):
        """規格範例「check results」的每一列：回傳值照表，而且不拋出例外"""
        for case_name, value, expected in CHECK_RESULT_CASES:
            with self.subTest(case_name=case_name):
                self.assertEqual(check_blog_url(value), expected)

    # spectra-scenario: backend-photo-extraction / Reject a submission whose blog URL is not a Naver blog URL / rejected blog URL values
    def test_rejected_blog_url_values(self):
        """規格範例「rejected blog URL values」的每個值，檢查函式都回傳 None"""
        self.assert_all_rejected(REJECTED_BLOG_URL_CASES)

    # spectra-scenario: backend-photo-extraction / Accept the spellings of a Naver blog URL / accepted blog URL values
    def test_accepted_blog_url_values(self):
        """規格範例「accepted blog URL values」的每個值，檢查函式都回傳預期保存的網址"""
        self.assert_all_accepted(ACCEPTED_BLOG_URL_CASES)

    def test_extra_rejected_values(self):
        """規格範例表以外必須擋下的寫法：空帳號、連接埠 0、控制字元、反斜線、位元組長度、各種非字串型別"""
        self.assert_all_rejected(EXTRA_REJECTED_CASES)

    def test_extra_accepted_values(self):
        """規格範例表以外必須放行的寫法：大小寫混合、全形空白、沒有路徑、查詢參數含 Unicode、剛好 2048 位元組"""
        self.assert_all_accepted(EXTRA_ACCEPTED_CASES)

    def test_boundary_test_data_has_the_intended_byte_lengths(self):
        """長度邊界的測試資料本身要算對：差一個位元組，邊界測試就等於沒測到"""
        self.assertEqual(len(URL_PREFIX.encode("utf-8")), 23)
        self.assertEqual(len(LONGEST_ACCEPTED_URL.encode("utf-8")), 2048)
        self.assertEqual(len(TOO_LONG_URL.encode("utf-8")), 2049)
        self.assertEqual(len(LONGEST_MULTIBYTE_URL.encode("utf-8")), 2048)
        self.assertEqual(len(TOO_LONG_MULTIBYTE_URL.encode("utf-8")), 2051)
        # 兩個多位元組的網址字元數都不到 2048，確認擋不擋要看位元組，不是看字元數
        self.assertLess(len(TOO_LONG_MULTIBYTE_URL), 2048)

    def test_rejected_message_is_the_fixed_sentence(self):
        """不合格訊息逐字等於規格與 design 的固定句子，提交入口與擷取 worker 共用這一句"""
        self.assertEqual(
            BLOG_URL_REJECTED_MESSAGE,
            "blog_url 必須是 Naver 部落格的 HTTPS 網址（blog.naver.com 或 m.blog.naver.com）。",
        )

    def test_module_imports_only_standard_library(self):
        """blog_url.py 只匯入標準函式庫：不匯入 boto3、Playwright，也不匯入後端其他模組"""
        tree = ast.parse(BLOG_URL_MODULE_PATH.read_text(encoding="utf-8"))
        imported: set[str] = set()
        for node in ast.walk(tree):
            if isinstance(node, ast.Import):
                imported.update(alias.name.split(".")[0] for alias in node.names)
            elif isinstance(node, ast.ImportFrom):
                # 相對匯入（level 大於 0）一定是後端自己的模組，記成空字串，讓下面的比對失敗
                imported.add(node.module.split(".")[0] if node.level == 0 and node.module else "")
        # 掃描自己要掃得到東西，路徑寫錯或解析失敗時直接讓測試失敗，不默默通過
        self.assertIn("urllib", imported)
        self.assertEqual(imported - sys.stdlib_module_names, set())


if __name__ == "__main__":
    unittest.main()
