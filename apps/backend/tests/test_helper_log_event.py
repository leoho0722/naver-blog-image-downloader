"""helper.log_event 的單元測試：一律印出一行 JSON，並收進 log list。"""

import contextlib
import io
import json
import os
import unittest
from unittest import mock

import helper

# 測試用的事件內容：欄位名稱與被擋圖片主機的紀錄相同
ENTRY = {"event": "image_host_blocked", "stage": "url", "scheme": "https", "host": "images.example"}


class LogEventTests(unittest.TestCase):
    """helper.log_event 的行為：不論 DEBUG_MODE 都印出一行 JSON、收進 log list，非 ASCII 字元保持可讀"""

    def setUp(self):
        """每個測試開始與結束時都清空 log list，避免和其他測試互相影響"""
        helper.clear_logs()
        self.addCleanup(helper.clear_logs)

    def log_event_capturing_output(self, entry: dict, debug_mode: str | None) -> str:
        """在指定的 DEBUG_MODE 下呼叫 log_event，回傳這段期間印到標準輸出的文字

        debug_mode 是 None 時移除 DEBUG_MODE 環境變數，代表沒有開 debug；測試結束後環境變數會還原。
        """
        with mock.patch.dict(os.environ), contextlib.redirect_stdout(io.StringIO()) as output:
            if debug_mode is None:
                os.environ.pop("DEBUG_MODE", None)
            else:
                os.environ["DEBUG_MODE"] = debug_mode
            helper.log_event(entry)
        return output.getvalue()

    def log_event_on_strict_utf8_stdout(self, entry: dict) -> str:
        """在嚴格 UTF-8 的標準輸出下呼叫 log_event，回傳印到標準輸出的文字

        io.StringIO 不做編碼，遇到落單的代理字元也不會出錯，測不出 print 因為編碼而拋出的錯誤。
        這裡改用 TextIOWrapper 以 UTF-8 編碼，和 Lambda 的標準輸出一樣逐字檢查，
        無法編碼的字元會拋出 UnicodeEncodeError。
        """
        buffer = io.BytesIO()
        # errors 預設是 strict，遇到無法編碼的字元會拋錯
        stream = io.TextIOWrapper(buffer, encoding="utf-8")
        with mock.patch.dict(os.environ), contextlib.redirect_stdout(stream):
            os.environ.pop("DEBUG_MODE", None)
            helper.log_event(entry)
        stream.flush()
        # 要在 stream 還在時才讀出 buffer：TextIOWrapper 被回收時會連帶關掉底層的 BytesIO
        return buffer.getvalue().decode("utf-8")

    def test_prints_one_json_line_regardless_of_debug_mode(self):
        """不論有沒有開 DEBUG_MODE，都印出剛好一行、沒有前綴的 JSON"""
        for case_name, debug_mode in (("debug_off", None), ("debug_on", "1")):
            with self.subTest(case_name=case_name):
                output = self.log_event_capturing_output(ENTRY, debug_mode)

                self.assertEqual(output.count("\n"), 1)
                self.assertTrue(output.endswith("\n"))
                self.assertEqual(json.loads(output), ENTRY)
                self.assertNotIn("[DEBUG]", output)

    def test_collects_the_entry_with_a_timestamp_without_changing_it(self):
        """收進 log list 的內容是 timestamp 加上原本的欄位，傳入的 dict 本身不會被改動"""
        entry = dict(ENTRY)

        with mock.patch("time.time", return_value=1_700_000_000.5):
            self.log_event_capturing_output(entry, None)

        self.assertEqual(helper.get_logs(), [{"timestamp": 1_700_000_000.5, **ENTRY}])
        self.assertEqual(entry, ENTRY)

    def test_keeps_non_ascii_characters_readable(self):
        """非 ASCII 字元不轉成 \\uXXXX 跳脫，方便直接閱讀"""
        output = self.log_event_capturing_output({"event": "sample", "host": "한글.example"}, None)

        self.assertIn("한글.example", output)
        self.assertEqual(json.loads(output), {"event": "sample", "host": "한글.example"})

    def test_lone_surrogate_prints_one_escaped_json_line_without_raising(self):
        """值含落單的代理字元（UTF-8 無法編碼）時不拋錯，印出剛好一行，行內是 \\ud800 跳脫文字，
        json.loads 解回的內容等於傳入的 entry；收進 log list 的仍是原本的值"""
        entry = {"event": "sample", "job_id": "\ud800"}

        output = self.log_event_on_strict_utf8_stdout(entry)

        self.assertEqual(output.count("\n"), 1)
        self.assertTrue(output.endswith("\n"))
        self.assertIn("\\ud800", output)
        self.assertEqual(json.loads(output), entry)
        self.assertEqual(helper.get_logs()[-1]["job_id"], "\ud800")

    def test_a_high_surrogate_followed_by_a_low_one_is_read_back_as_one_character(self):
        """高位代理字元緊接著低位代理字元（兩個各自無法編碼的字元）：照樣印出剛好一行、不拋錯，但解析後會合成一個字元

        這是「解析後等於原本的值」唯一的例外：JSON 以 \\ud83d\\ude00 表示一個表情符號，兩種寫法的文字完全相同。
        收進 log list 的仍是原本的兩個字元。
        """
        pair = "\ud83d" + "\ude00"
        self.assertEqual(len(pair), 2)

        output = self.log_event_on_strict_utf8_stdout({"event": "sample", "job_id": pair})

        self.assertEqual(output.count("\n"), 1)
        self.assertIn("\\ud83d\\ude00", output)
        self.assertEqual(json.loads(output)["job_id"], "\U0001f600")
        self.assertEqual(helper.get_logs()[-1]["job_id"], pair)

    def test_keeps_chinese_and_korean_unescaped_next_to_an_escaped_surrogate(self):
        """同一行裡有中文、韓文時原樣保留，只有落單的代理字元被跳脫成 \\ud800"""
        entry = {"event": "sample", "host": "한글.example", "note": "中文", "job_id": "\ud800"}

        output = self.log_event_on_strict_utf8_stdout(entry)

        self.assertIn("한글.example", output)
        self.assertIn("中文", output)
        self.assertIn("\\ud800", output)
        self.assertEqual(json.loads(output), entry)


if __name__ == "__main__":
    unittest.main()
