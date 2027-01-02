"""環境變數 S3_BUCKET_NAME 的規則：讀寫照片 bucket 的兩支函式沒有設定它就無法載入，照片函式則不需要它

每個測試都在新的 Python 行程載入 Lambda 入口，不在同一個行程裡重新載入 storage.s3：
重新載入會產生新的 ConditionalWriteConflict 類別，已經載入的模組仍拿著舊的類別，之後的測試會認不得這個例外。
新的行程也最接近 Lambda 載入函式的情況。

子行程的環境變數逐項指定，不沿用這個行程的：flow_wiring 會在這個行程設定 S3_BUCKET_NAME，
沿用的話，「沒有設定」的情況就測不到；開發者本機的 AWS 設定也不會影響結果。
"""

import os
import pathlib
import subprocess
import sys
import unittest

# 後端程式碼的資料夾（apps/backend/src）的絕對路徑，子行程從這裡匯入入口模組
SOURCE_DIRECTORY = pathlib.Path(__file__).resolve().parent.parent / "src"

# 要測試的環境變數名稱
BUCKET_NAME_VARIABLE = "S3_BUCKET_NAME"

# 有設定時使用的 bucket 名稱：不是任何真實環境的 bucket，函式使用別的名稱時測試就會失敗
CONFIGURED_BUCKET_NAME = "example-photo-bucket"

# 沒有設定時，子行程錯誤輸出的最後一行：剛好是這一句，不含任何 bucket 名稱
MISSING_BUCKET_NAME_ERROR = "RuntimeError: S3_BUCKET_NAME 未設定"

# 子行程最多執行幾秒：正常只要幾秒，超過代表載入時卡住
SUBPROCESS_TIMEOUT_SECONDS = 60

# 建立 AWS 用戶端就失敗的載入程式：第一個參數是入口模組的名稱。
# 程式若在檢查 bucket 名稱之前就建立 S3 用戶端，得到的會是這裡的錯誤，而不是 S3_BUCKET_NAME 的錯誤
LOAD_WITHOUT_AWS_CLIENT = """
import importlib
import sys

import boto3


def refuse_client(*arguments, **options):
    raise AssertionError("載入時建立了 AWS 用戶端")


boto3.client = refuse_client
importlib.import_module(sys.argv[1])
"""

# 建立 AWS 用戶端時得到假物件的載入程式：第一個參數是入口模組的名稱。
# 載入成功後印出儲存模組使用的 bucket 名稱
LOAD_AND_PRINT_BUCKET_NAME = """
import importlib
import sys

import boto3

boto3.client = lambda *arguments, **options: object()
importlib.import_module(sys.argv[1])
print(sys.modules["storage.s3"].BUCKET_NAME)
"""


def load_entry(program: str, entry_module: str, bucket_name: str | None) -> subprocess.CompletedProcess[str]:
    """在新的 Python 行程執行載入程式，回傳結束狀態、標準輸出與錯誤輸出

    Args:
        program (str): 要執行的載入程式，LOAD_WITHOUT_AWS_CLIENT 或 LOAD_AND_PRINT_BUCKET_NAME
        entry_module (str): Lambda 入口模組的名稱，例如 job_service_app
        bucket_name (str | None): 環境變數 S3_BUCKET_NAME 的值；None 代表沒有這個變數
    """
    environment = {
        "PATH": os.environ.get("PATH", ""),
        "PYTHONPATH": str(SOURCE_DIRECTORY),
        # 固定用 UTF-8 輸出，錯誤訊息的中文才不會隨執行環境的語系而變
        "PYTHONUTF8": "1",
    }
    if bucket_name is not None:
        environment[BUCKET_NAME_VARIABLE] = bucket_name

    return subprocess.run(
        [sys.executable, "-c", program, entry_module],
        env=environment,
        capture_output=True,
        encoding="utf-8",
        timeout=SUBPROCESS_TIMEOUT_SECONDS,
        check=False,
    )


class BucketNameTests(unittest.TestCase):
    """沒有 S3_BUCKET_NAME 時，讀寫照片 bucket 的函式無法載入；有設定時只使用那個名稱"""

    # spectra-scenario: infrastructure-environments / 沒有設定 bucket 名稱時服務不啟動
    # spectra-scenario: infrastructure-environments / 沒有設定 bucket 名稱時服務不啟動 / 兩支服務與兩種缺少的情況
    def test_services_do_not_load_without_a_bucket_name(self):
        """範例表的四列：載入在建立 AWS 用戶端之前就以錯誤結束，訊息只寫出缺少的變數，沒有印出任何事件紀錄"""
        cases = (
            ("job_service_app", None),
            ("job_service_app", ""),
            ("packager_app", None),
            ("packager_app", ""),
        )
        for entry_module, bucket_name in cases:
            with self.subTest(entry_module=entry_module, bucket_name=bucket_name):
                completed = load_entry(LOAD_WITHOUT_AWS_CLIENT, entry_module, bucket_name)

                self.assertEqual(completed.returncode, 1, completed.stderr)
                self.assertEqual(completed.stderr.splitlines()[-1], MISSING_BUCKET_NAME_ERROR, completed.stderr)
                self.assertEqual(completed.stdout, "")

    # spectra-scenario: infrastructure-environments / 使用設定的 bucket
    def test_services_use_the_configured_bucket(self):
        """有設定時兩支服務都載入成功，儲存模組使用的就是設定的 bucket"""
        for entry_module in ("job_service_app", "packager_app"):
            with self.subTest(entry_module=entry_module):
                completed = load_entry(LOAD_AND_PRINT_BUCKET_NAME, entry_module, CONFIGURED_BUCKET_NAME)

                self.assertEqual(completed.returncode, 0, completed.stderr)
                self.assertEqual(completed.stdout.strip(), CONFIGURED_BUCKET_NAME)

    # spectra-scenario: infrastructure-environments / 照片函式不需要 bucket 名稱
    def test_photo_function_loads_without_a_bucket_name(self):
        """沒有設定或是空字串時，照片函式的入口都照常載入，而且沒有建立任何 AWS 用戶端"""
        for bucket_name in (None, ""):
            with self.subTest(bucket_name=bucket_name):
                completed = load_entry(LOAD_WITHOUT_AWS_CLIENT, "app", bucket_name)

                self.assertEqual(completed.returncode, 0, completed.stderr)


if __name__ == "__main__":
    unittest.main()
