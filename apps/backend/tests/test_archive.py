"""packager.archive.StoredZipWriter 的單元測試：直接在暫存目錄寫出 ZIP 檔，驗證關閉、大小與例外的邊界行為。

打包流程（下載、寫入 ZIP、上傳）由 test_packaging_flow.py 驗證；流程測試走不到、只能直接呼叫類別才看得到的情況寫在這裡。
"""

import contextlib
import errno
import io
import os
import tempfile
import unittest
import zipfile
from unittest import mock

import helper
from packager.archive import StoredZipWriter

# 寫進 ZIP 的圖片檔名
ENTRY_NAME = "a.jpg"
# 寫進 ZIP 的圖片內容：重複的文字，有壓縮的話檔案一定會變小
ENTRY_CONTENT = b"image-a" * 100


class StoredZipWriterTests(unittest.TestCase):
    """StoredZipWriter 的邊界行為：關閉之後不能再寫入、關閉成功才有大小、例外不會被吞掉"""

    def setUp(self):
        """準備一個用完就刪的暫存目錄，每個測試都把 ZIP 寫在裡面"""
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        # 要寫出的 ZIP 檔路徑
        self.zip_path = os.path.join(directory.name, "images.zip")

    def test_size_is_the_size_of_the_closed_file(self):
        """離開 with 區塊之後，size 等於磁碟上 ZIP 檔的大小；內容讀得回來，而且沒有壓縮"""
        with StoredZipWriter(self.zip_path) as writer:
            writer.add(ENTRY_NAME, ENTRY_CONTENT)

        self.assertEqual(writer.size, os.path.getsize(self.zip_path))
        with zipfile.ZipFile(self.zip_path) as archive:
            self.assertIsNone(archive.testzip())
            self.assertEqual(archive.namelist(), [ENTRY_NAME])
            self.assertEqual(archive.getinfo(ENTRY_NAME).compress_type, zipfile.ZIP_STORED)
            self.assertEqual(archive.read(ENTRY_NAME), ENTRY_CONTENT)

    def test_size_is_unavailable_before_closing(self):
        """還沒關閉時讀 size 拋出 RuntimeError：這時檔案還缺結尾的目錄資訊，大小沒有意義"""
        writer = StoredZipWriter(self.zip_path)
        self.addCleanup(writer.close)
        writer.add(ENTRY_NAME, ENTRY_CONTENT)

        with self.assertRaises(RuntimeError):
            _ = writer.size

    def test_adding_after_closing_is_an_error(self):
        """關閉之後再寫入拋出 ValueError，已經寫好的 ZIP 不變"""
        with StoredZipWriter(self.zip_path) as writer:
            writer.add(ENTRY_NAME, ENTRY_CONTENT)

        with self.assertRaises(ValueError):
            writer.add("b.jpg", ENTRY_CONTENT)

        with zipfile.ZipFile(self.zip_path) as archive:
            self.assertEqual(archive.namelist(), [ENTRY_NAME])

    def test_closing_twice_does_nothing_more(self):
        """重複關閉沒有任何作用：不拋例外，大小仍是第一次關閉時量到的值"""
        writer = StoredZipWriter(self.zip_path)
        writer.close()
        size = writer.size
        # 關閉之後把檔案刪掉：第二次關閉若又去量檔案大小，這裡就會失敗
        os.remove(self.zip_path)

        writer.close()

        self.assertEqual(writer.size, size)

    def test_an_existing_file_is_replaced(self):
        """同一個路徑已經有檔案時會被覆蓋，舊內容不會留在新的 ZIP 裡"""
        with StoredZipWriter(self.zip_path) as writer:
            writer.add("old.jpg", b"old")

        with StoredZipWriter(self.zip_path) as writer:
            writer.add(ENTRY_NAME, ENTRY_CONTENT)

        with zipfile.ZipFile(self.zip_path) as archive:
            self.assertEqual(archive.namelist(), [ENTRY_NAME])

    def test_an_error_inside_the_with_block_is_not_swallowed(self):
        """with 區塊裡拋出的例外原樣往外拋，ZIP 檔仍然會關閉"""
        error = RuntimeError("測試用的例外")

        with self.assertRaises(RuntimeError) as raised, StoredZipWriter(self.zip_path) as writer:
            raise error

        self.assertIs(raised.exception, error)
        with self.assertRaises(ValueError):
            writer.add(ENTRY_NAME, ENTRY_CONTENT)

    def test_an_error_inside_the_with_block_wins_over_a_failed_close(self):
        """區塊裡已經出錯，關閉又因為空間不足而失敗：往外拋的是區塊裡先發生的錯誤，關閉的錯誤只記類別名稱

        兩個錯誤的說明都不會出現在這裡記下的訊息裡，只有 OSError 這個類別名稱。
        """
        helper.clear_logs()
        self.addCleanup(helper.clear_logs)
        error = PermissionError(errno.EACCES, "先發生的錯誤")
        disk_full = OSError(errno.ENOSPC, "關閉時的錯誤")

        with mock.patch.object(zipfile.ZipFile, "close", side_effect=disk_full):
            with contextlib.redirect_stdout(io.StringIO()), self.assertRaises(PermissionError) as raised:
                with StoredZipWriter(self.zip_path) as writer:
                    # 測試結束時才取得真正的關閉方法（這時還是替身），用它收尾，不留下沒關閉的檔案
                    self.addCleanup(lambda: writer._zip_file.close())
                    raise error

        self.assertIs(raised.exception, error)
        messages = [entry["message"] for entry in helper.get_logs()]
        self.assertEqual(len(messages), 1)
        self.assertIn("OSError", messages[0])
        self.assertNotIn("關閉時的錯誤", messages[0])

    def test_a_failed_close_after_a_clean_block_is_raised(self):
        """區塊裡沒有出錯、離開時關閉失敗：關閉的錯誤往外拋，不能把不完整的 ZIP 當成打包成功"""
        disk_full = OSError(errno.ENOSPC, os.strerror(errno.ENOSPC))

        with mock.patch.object(zipfile.ZipFile, "close", side_effect=disk_full):
            with self.assertRaises(OSError) as raised, StoredZipWriter(self.zip_path) as writer:
                self.addCleanup(lambda: writer._zip_file.close())
                writer.add(ENTRY_NAME, ENTRY_CONTENT)

        self.assertIs(raised.exception, disk_full)

    def test_a_failed_close_is_raised_and_leaves_no_size(self):
        """關閉時空間不足：底層的 OSError 往外拋；ZIP 不完整，所以 size 仍讀不到，再次關閉也不會重試"""
        writer = StoredZipWriter(self.zip_path)
        writer.add(ENTRY_NAME, ENTRY_CONTENT)
        # 真正關閉底層檔案的方法，測試結束時用它收尾，不留下沒關閉的檔案
        self.addCleanup(writer._zip_file.close)

        disk_full = OSError(errno.ENOSPC, os.strerror(errno.ENOSPC))
        with mock.patch.object(zipfile.ZipFile, "close", side_effect=disk_full) as close:
            with self.assertRaises(OSError) as raised:
                writer.close()
            writer.close()

        self.assertIs(raised.exception, disk_full)
        close.assert_called_once()
        with self.assertRaises(RuntimeError):
            _ = writer.size


if __name__ == "__main__":
    unittest.main()
