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


if __name__ == "__main__":
    unittest.main()
