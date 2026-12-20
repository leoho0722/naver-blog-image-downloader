"""提交請求錯誤代碼的測試：代碼表和共用檔相同，以及查不到的代碼

這些測試只看 submission_request_errors（只匯入標準函式庫的純模組），不建立任務、不連網、也不碰 S3。
代碼表以 contracts/job/submission_request_errors.json 的 codes 為準：Python 與 Go 兩邊的測試都讀這一份，
所以代碼的名稱、數值與說明改了，兩邊都要一起改，不一樣的那一邊測試就會失敗。
未知代碼的說明文字在這裡逐字寫出，不從被測模組取得，所以說明被改錯時測試會失敗。
"""

import json
import unittest
from pathlib import Path

from submission_request_errors import (
    SUBMISSION_REQUEST_ERROR_MEANINGS,
    SubmissionRequestErrorCode,
    submission_request_error_meaning,
)

# 提交請求錯誤代碼的共用檔路徑：repo 根目錄的 contracts/job/submission_request_errors.json
SHARED_SUBMISSION_REQUEST_ERRORS_PATH = (
    Path(__file__).resolve().parents[3] / "contracts" / "job" / "submission_request_errors.json"
)

# 查不到代碼時，應該回傳的說明文字：逐字寫出，不從被測模組取得
UNKNOWN_CODE_MEANING = "未知的錯誤代碼"


def load_shared_codes() -> list[dict]:
    """讀出共用檔的代碼表（codes），每一項有 value（數值）、name（成員名稱）與 meaning（說明）

    Returns:
        共用檔 codes 的內容，順序和檔案相同
    """
    shared_file = json.loads(SHARED_SUBMISSION_REQUEST_ERRORS_PATH.read_text(encoding="utf-8"))
    return shared_file["codes"]


class SubmissionRequestErrorCodeTableTests(unittest.TestCase):
    """代碼表和共用檔逐項相同：名稱、數值與說明都一樣，兩個方向都比，不多也不少"""

    # spectra-scenario: photo-jobs / Every implementation agrees on the shared submission cases
    def test_members_values_and_meanings_match_the_shared_codes(self):
        """共用檔 codes 的每一項，在列舉裡都有名稱與數值相同的成員，對照表與查詢函式也回傳相同的說明"""
        for entry in load_shared_codes():
            with self.subTest(name=entry["name"]):
                # 用名稱查成員：共用檔有、列舉沒有的名稱會在這裡以 KeyError 讓子測試失敗
                member = SubmissionRequestErrorCode[entry["name"]]
                self.assertEqual(member.value, entry["value"], "成員的數值要和共用檔相同")
                self.assertEqual(
                    SUBMISSION_REQUEST_ERROR_MEANINGS[entry["value"]],
                    entry["meaning"],
                    "對照表的說明要和共用檔逐字相同",
                )
                self.assertEqual(
                    submission_request_error_meaning(entry["value"]),
                    entry["meaning"],
                    "查詢函式以數值查到的說明要和共用檔逐字相同",
                )
                self.assertEqual(
                    submission_request_error_meaning(member),
                    entry["meaning"],
                    "查詢函式以成員查到的說明要和共用檔逐字相同",
                )

    # spectra-scenario: photo-jobs / Every implementation agrees on the shared submission cases
    def test_enum_and_meanings_have_nothing_more_than_the_shared_codes(self):
        """列舉的成員與對照表的項目，不比共用檔的 codes 多：多出來的代碼共用檔沒有，Go 那一邊就不會有

        共用檔本身也不能有重複的名稱或數值，否則逐項比對會漏掉被蓋掉的那一項。
        """
        shared_codes = load_shared_codes()
        shared_names = [entry["name"] for entry in shared_codes]
        shared_values = [entry["value"] for entry in shared_codes]
        self.assertEqual(len(set(shared_names)), len(shared_names), "共用檔的成員名稱不能重複")
        self.assertEqual(len(set(shared_values)), len(shared_values), "共用檔的數值不能重複")

        # 列舉的成員：用名稱集合比對，IntEnum 若有兩個名稱共用同一個數值，後一個會變成別名，不會出現在迭代裡，
        # 所以另外比對成員總數與 __members__（含別名）的數量
        self.assertEqual({member.name for member in SubmissionRequestErrorCode}, set(shared_names))
        self.assertEqual(len(SubmissionRequestErrorCode), len(shared_codes), "列舉的成員數要等於共用檔的代碼數")
        self.assertEqual(
            len(SubmissionRequestErrorCode.__members__),
            len(shared_codes),
            "列舉不能有別名（兩個名稱共用同一個數值）",
        )
        # 對照表的鍵：剛好是共用檔的數值，不多也不少
        self.assertEqual(set(SUBMISSION_REQUEST_ERROR_MEANINGS), set(shared_values))
        self.assertEqual(len(SUBMISSION_REQUEST_ERROR_MEANINGS), len(shared_codes))


class SubmissionRequestErrorMeaningTests(unittest.TestCase):
    """查不到代碼的說明：不在表裡的數值與不是整數的值，都回傳「未知的錯誤代碼」，不拋出例外"""

    # spectra-scenario: photo-jobs / Look up the meaning of an unknown code
    def test_unknown_codes_return_the_unknown_meaning(self):
        """2000 與 1001 都不在提交請求的代碼表裡（1001 是打包的代碼，不是提交的），回傳「未知的錯誤代碼」"""
        for code_value in (2000, 1001):
            with self.subTest(code_value=code_value):
                self.assertEqual(submission_request_error_meaning(code_value), UNKNOWN_CODE_MEANING)

    def test_values_that_are_not_integers_return_the_unknown_meaning(self):
        """不是整數的值（文字、None、清單等）也回傳「未知的錯誤代碼」，不拋出例外；數值寫成文字也一樣查不到"""
        for value in ("2011", "", None, [2011], 2011.0, {"code": 2011}):
            with self.subTest(value=value):
                self.assertEqual(submission_request_error_meaning(value), UNKNOWN_CODE_MEANING)


if __name__ == "__main__":
    unittest.main()
