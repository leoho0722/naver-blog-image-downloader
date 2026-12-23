"""blog_url.normalize_blog_url 的單元測試：直接呼叫檢查函式，驗證單篇 Naver 部落格文章網址的規則。

檢查函式是只用標準函式庫的純函式，所以不需要 AWS 設定、Lambda 替身或瀏覽器。測試分三塊：
- 共用案例：讀 contracts/job/blog_urls.json（Python、Go 與 Web 三邊共用，規則的每條邊界都在裡面），逐筆比對；
- 不能放進共用檔的案例：不是字串的輸入與含落單代理字元的字串，JSON 表達不出三種語言都收到的同一個字串，
  所以留在這支測試，對應規格「Python opens only Naver blog URLs」範例表 check results 的非字串列與代理字元列
  （表裡的字串列已經在共用檔裡），另外補上依需求內文推導出來的防線（超長輸入、每個 Unicode 字元、函式只有一個參數）；
- 固定訊息的文字，以及模組只匯入標準函式庫。
"""

import ast
import inspect
import json
import pathlib
import re
import sys
import unittest

from blog_url import BLOG_URL_REJECTED_MESSAGE, normalize_blog_url

# BLOG_URL_MODULE_PATH 是 src/blog_url.py 的路徑，用來檢查這個模組只匯入標準函式庫
BLOG_URL_MODULE_PATH = pathlib.Path(__file__).resolve().parent.parent / "src" / "blog_url.py"

# SHARED_BLOG_URL_CASES_PATH 是單篇文章網址的共用案例檔：repo 根目錄的 contracts/job/blog_urls.json，
# Python、Go 與 Web 三邊的測試都讀這一份。這個檔案位於 apps/backend/tests 底下，往上數三層就是 repo 根目錄
SHARED_BLOG_URL_CASES_PATH = pathlib.Path(__file__).resolve().parents[3] / "contracts" / "job" / "blog_urls.json"

# VALID_ARTICLE_URL 是一個合格的單篇文章網址，它的正規網址就是它自己
VALID_ARTICLE_URL = "https://blog.naver.com/user/1"

# LONE_HIGH_SURROGATE 是落單的高位代理字元 U+D800，單獨出現時無法編碼成 UTF-8。
# 用 chr 產生，不寫成跳脫文字：跳脫文字容易被編輯工具轉成實際字元，而實際的代理字元寫不進 UTF-8 的檔案
LONE_HIGH_SURROGATE = chr(0xD800)

# LONE_LOW_SURROGATE 是落單的低位代理字元 U+DC00，同樣無法編碼成 UTF-8
LONE_LOW_SURROGATE = chr(0xDC00)

# ASTRAL_CHARACTER 是 BMP 以外的合法字元（表情符號 U+1F600）：在 Python 裡它是一個字元，不是一對代理字元，不能被誤擋
ASTRAL_CHARACTER = chr(0x1F600)

# NORMALIZED_URL_PATTERN 是正規網址唯一可能的樣子：固定的桌面版主機，
# 部落格 ID 只剩 ASCII 字母、數字、-、_ 與大寫十六進位的百分號跳脫，文章編號是 1 到 20 個 ASCII 數字
NORMALIZED_URL_PATTERN = re.compile(r"https://blog\.naver\.com/(?:[A-Za-z0-9_-]|%[0-9A-F]{2})+/[0-9]{1,20}")

# NON_STRING_CASES 是不是字串的輸入：（情況名稱, 輸入）。規格範例 check results 有 None、清單與位元組字串，
# 提交入口的範例表有數字；其餘是依需求內文補上的各種型別。每一個都必須回傳 None，而且不拋例外
NON_STRING_CASES = (
    ("None", None),
    ("清單", [VALID_ARTICLE_URL]),
    ("位元組字串", b"https://blog.naver.com/user/1"),
    ("可變的位元組字串", bytearray(b"https://blog.naver.com/user/1")),
    ("整數", 123),
    ("浮點數", 1.5),
    ("布林值", True),
    ("元組", (VALID_ARTICLE_URL,)),
    ("字典", {"blog_url": VALID_ARTICLE_URL}),
    ("集合", {VALID_ARTICLE_URL}),
    ("一般物件", object()),
)

# LONE_SURROGATE_CASES 是含落單代理字元的字串：（情況名稱, 輸入）。第一列是規格範例 check results 的代理字元列，
# 其餘是依需求內文補上的位置與寫法。每一個都必須回傳 None，而且不拋例外
LONE_SURROGATE_CASES = (
    ("查詢裡的高位代理字元", VALID_ARTICLE_URL + "?q=" + LONE_HIGH_SURROGATE),
    ("查詢裡的低位代理字元", VALID_ARTICLE_URL + "?q=" + LONE_LOW_SURROGATE),
    ("片段裡的代理字元", VALID_ARTICLE_URL + "#" + LONE_HIGH_SURROGATE),
    ("主機裡的代理字元", "https://blog.naver.com" + LONE_HIGH_SURROGATE + "/user/1"),
    ("部落格 ID 裡的代理字元", "https://blog.naver.com/" + LONE_HIGH_SURROGATE + "/1"),
    ("網址前面的代理字元", LONE_HIGH_SURROGATE + VALID_ARTICLE_URL),
    ("網址後面的代理字元", VALID_ARTICLE_URL + LONE_HIGH_SURROGATE),
    ("高位接低位仍是兩個落單的碼點", VALID_ARTICLE_URL + "?q=" + LONE_HIGH_SURROGATE + LONE_LOW_SURROGATE),
    ("低位接高位", VALID_ARTICLE_URL + "?q=" + LONE_LOW_SURROGATE + LONE_HIGH_SURROGATE),
    ("整個輸入只有一個代理字元", LONE_HIGH_SURROGATE),
)

# CHARACTER_POSITIONS 是「把一個字元放進網址的哪個位置」：（位置名稱, 字元前面的文字, 字元後面的文字）。
# 用來逐一檢查每個 Unicode 字元，涵蓋整個輸入、主機、部落格 ID、查詢與片段，這些位置各自走不同的檢查
CHARACTER_POSITIONS = (
    ("整個輸入只有這一個字元", "", ""),
    ("主機", "https://blog", ".naver.com/user/12345"),
    ("部落格 ID", "https://blog.naver.com/", "/12345"),
    ("查詢", "https://blog.naver.com/user/12345?q=", ""),
    ("片段", "https://blog.naver.com/user/12345#", ""),
)


def load_shared_blog_url_cases() -> list[dict]:
    """讀取共用的文章網址案例，回傳案例清單（每一筆有 input、normalized、note 三個欄位）"""
    return json.loads(SHARED_BLOG_URL_CASES_PATH.read_text(encoding="utf-8"))["cases"]


class SharedBlogUrlCasesTests(unittest.TestCase):
    """共用案例檔：Python、Go 與 Web 三邊讀同一份 contracts/job/blog_urls.json，每個案例都要得到檔案裡寫的結果。"""

    # spectra-scenario: photo-jobs / Every implementation agrees on the shared cases
    # spectra-scenario: photo-jobs / Normalize the supported spellings of an article
    # spectra-scenario: photo-jobs / Normalize the supported spellings of an article / accepted article URLs
    # spectra-scenario: photo-jobs / Reject a URL that is not a single article or uses an unusual spelling
    # spectra-scenario: photo-jobs / Reject a URL that is not a single article or uses an unusual spelling / rejected URLs that an implementation accepted before this rule was shared
    # spectra-scenario: backend-photo-extraction / Check a blog URL without raising
    # spectra-scenario: backend-photo-extraction / Check a blog URL without raising / check results
    def test_every_shared_case_gets_the_listed_result(self):
        """共用檔的每個案例：接受的輸入回傳列出的正規網址，拒絕的輸入（normalized 是 null）回傳 None"""
        for case in load_shared_blog_url_cases():
            with self.subTest(note=case["note"], input=case["input"]):
                self.assertEqual(normalize_blog_url(case["input"]), case["normalized"])

    def test_shared_cases_are_not_empty_and_have_both_outcomes(self):
        """共用檔要真的讀到案例，而且接受與拒絕都有：路徑寫錯或檔案被清空時，逐筆比對的測試不能空轉就通過"""
        cases = load_shared_blog_url_cases()
        self.assertGreater(len(cases), 0)
        self.assertTrue(any(case["normalized"] is not None for case in cases))
        self.assertTrue(any(case["normalized"] is None for case in cases))


class NormalizeBlogUrlWithoutRaisingTests(unittest.TestCase):
    """不是字串的輸入與含落單代理字元的字串：共用檔放不下，留在這裡；任何輸入都回傳 None 或正規網址，不拋例外。"""

    def assert_all_rejected(self, cases: tuple[tuple[str, object], ...]) -> None:
        """表格裡的每個值都必須不合格（回傳 None）；檢查函式拋出例外時，該列的子測試也會失敗。"""
        for case_name, value in cases:
            with self.subTest(case_name=case_name):
                self.assertIsNone(normalize_blog_url(value))

    # spectra-scenario: backend-photo-extraction / Check a blog URL without raising
    # spectra-scenario: backend-photo-extraction / Check a blog URL without raising / check results
    def test_values_that_are_not_strings_are_rejected(self):
        """規格範例中不是字串的列（None、清單、位元組字串、數字）與其他型別：回傳 None，不拋出例外"""
        self.assert_all_rejected(NON_STRING_CASES)

    # spectra-scenario: backend-photo-extraction / Check a blog URL without raising
    # spectra-scenario: backend-photo-extraction / Check a blog URL without raising / check results
    def test_strings_with_lone_surrogates_are_rejected(self):
        """規格範例中含落單代理字元的列與其他位置、寫法：無法編碼成 UTF-8，回傳 None，不拋出例外"""
        self.assert_all_rejected(LONE_SURROGATE_CASES)

    def test_every_lone_surrogate_is_rejected_in_every_position(self):
        """U+D800 到 U+DFFF 的每個代理字元，放在網址的任何位置都不合格，而且不拋出例外"""
        for code_point in range(0xD800, 0xE000):
            surrogate = chr(code_point)
            for position_name, prefix, suffix in CHARACTER_POSITIONS:
                self.assertIsNone(
                    normalize_blog_url(prefix + surrogate + suffix),
                    msg=f"U+{code_point:04X} 放在「{position_name}」",
                )

    def test_astral_characters_are_not_mistaken_for_lone_surrogates(self):
        """BMP 以外的合法字元（表情符號）放在不檢查的片段與查詢裡，網址照常合格，不能被當成落單的代理字元擋下"""
        for separator in ("#", "?q="):
            with self.subTest(separator=separator):
                self.assertEqual(
                    normalize_blog_url(VALID_ARTICLE_URL + separator + ASTRAL_CHARACTER),
                    VALID_ARTICLE_URL,
                )

    def test_very_long_inputs_are_decided_without_raising(self):
        """超長的輸入不拋例外：太長的回傳 None；前後的空白再多，去掉之後夠短就照常合格"""
        self.assertIsNone(normalize_blog_url(VALID_ARTICLE_URL + "?q=" + "a" * 1_000_000))
        self.assertIsNone(normalize_blog_url(LONE_HIGH_SURROGATE * 1_000_000))
        # 全形空格是 White_Space，會被去掉，去掉之後什麼都不剩
        self.assertIsNone(normalize_blog_url(chr(0x3000) * 1_000_000))
        self.assertEqual(
            normalize_blog_url(chr(0x3000) * 1_000_000 + VALID_ARTICLE_URL + " " * 1_000_000),
            VALID_ARTICLE_URL,
        )

    def test_every_code_point_never_raises_and_accepted_results_are_safe(self):
        """每個 Unicode 字元（落單的代理字元另外測；BMP 以外每隔一段取一個）放進網址的各個位置：
        都不拋出例外，而且回傳不是 None 時，只會是正規網址的樣子，不會夾帶任何其他字元

        這個測試在 Dev Container 約 1.6 秒（2026-12-23 量測），是這個檔案最慢的一個。之後在 CI 明顯變慢時，
        先把 BMP 以外的間隔加大，再考慮減少放置的位置；BMP 要逐一檢查，特殊的空白與控制字元大多在那裡。
        """
        # 要檢查的字元：整個 BMP，加上 BMP 以外每隔 0x100 取一個
        code_points = [*range(0x10000), *range(0x10000, 0x110000, 0x100)]
        for code_point in code_points:
            if 0xD800 <= code_point <= 0xDFFF:
                continue
            character = chr(code_point)
            for position_name, prefix, suffix in CHARACTER_POSITIONS:
                result = normalize_blog_url(prefix + character + suffix)
                if result is not None and NORMALIZED_URL_PATTERN.fullmatch(result) is None:
                    self.fail(f"U+{code_point:04X} 放在「{position_name}」時，回傳了不是正規網址樣子的值：{result!r}")

    def test_function_takes_only_the_value(self):
        """函式只收要檢查的值，沒有任何參數可以放寬或關掉檢查"""
        self.assertEqual(list(inspect.signature(normalize_blog_url).parameters), ["value"])


class BlogUrlModuleTests(unittest.TestCase):
    """模組本身的要求：固定訊息的文字、只匯入標準函式庫。"""

    def test_rejected_message_is_the_fixed_sentence(self):
        """不合格訊息逐字等於規格的固定句子（和 Go 後端的 invalidArticleURLMessage 相同），提交入口與擷取 worker 共用"""
        self.assertEqual(BLOG_URL_REJECTED_MESSAGE, "請貼上單篇 Naver 部落格文章的網址。")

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
