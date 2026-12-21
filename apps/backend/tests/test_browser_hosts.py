"""擷取用瀏覽器的主機限制：驗證核准網域的判斷、交給 Chromium 的啟動參數，以及記錄被擋下的導覽時不會出錯

這裡只驗證 extraction.browser_hosts 這個模組自己的行為，不開瀏覽器。
瀏覽器真的連不到其他主機，由 test_extraction_in_chromium.py 以真實的 Chromium 驗證；
啟動參數有沒有真的交給瀏覽器、被擋下的導覽怎麼影響擷取結果，由 test_extraction_result.py 驗證。
"""

import contextlib
import io
import json
import types
import unittest

import flow_wiring  # noqa: F401 — 先讓 flow_wiring 設好測試用的環境變數並載入後端，再匯入要測的模組

from extraction.browser_hosts import LAUNCH_ARGUMENTS, BlockedNavigationRecorder, is_approved_host

# spec 範例表「主機與判斷結果」的每一列：主機、是否核准
HOST_CASES = (
    ("naver.com", True),
    ("blog.naver.com", True),
    ("BLOG.NAVER.COM", True),
    ("a.b.naver.com", True),
    ("pstatic.net", True),
    ("postfiles.pstatic.net", True),
    ("evilnaver.com", False),
    ("naver.com.evil.test", False),
    ("navercorp.com", False),
    ("blog.naver.com.", False),
    ("169.254.169.254", False),
    ("127.0.0.1", False),
    ("::1", False),
    ("localhost", False),
    ("", False),
)


class ApprovedHostTest(unittest.TestCase):
    """核准網域的判斷與啟動參數"""

    # spectra-scenario: backend-photo-extraction / 判斷主機是否核准
    # spectra-scenario: backend-photo-extraction / 判斷主機是否核准 / 主機與判斷結果
    def test_judges_each_host_in_the_spec_table(self):
        """spec 範例表的每個主機，判斷結果都和表列相同"""
        for host, expected in HOST_CASES:
            with self.subTest(host=host):
                self.assertIs(is_approved_host(host), expected)

    def test_launch_arguments_are_the_measured_ones(self):
        """啟動參數和量測時驗證過的兩行逐字相同

        第一個先擋下所有主機，再排除兩個核准網域與它們的子網域；第二個不讓 WebRTC 直接送 UDP，它不經過第一個的限制。
        """
        self.assertEqual(
            LAUNCH_ARGUMENTS,
            (
                "--host-resolver-rules=MAP * ~NOTFOUND, "
                "EXCLUDE naver.com, EXCLUDE *.naver.com, EXCLUDE pstatic.net, EXCLUDE *.pstatic.net",
                "--force-webrtc-ip-handling-policy=disable_non_proxied_udp",
            ),
        )


class BlockedNavigationRecorderTest(unittest.TestCase):
    """記錄被擋下的導覽時，請求物件的任何錯誤都不能往外拋：處理函式的例外會讓擷取當下的瀏覽器操作跟著失敗"""

    def test_ignore_a_request_that_cannot_be_read(self):
        """讀取請求就拋出例外、網址無法解析、網址沒有主機時都略過，之後照常記下可以讀的請求"""

        def broken_navigation_check() -> bool:
            """模擬瀏覽器已經關閉，讀取請求時拋出例外"""
            raise RuntimeError("Target closed")

        main_frame = object()
        page = types.SimpleNamespace(main_frame=main_frame)
        handlers = {}
        context = types.SimpleNamespace(on=handlers.__setitem__)
        recorder = BlockedNavigationRecorder()
        recorder.watch(context, page)
        handle_request_failed = handlers["requestfailed"]

        handle_request_failed(types.SimpleNamespace(is_navigation_request=broken_navigation_check))
        for url in ("https://[broken/", "about:blank", "data:text/html,hi"):
            handle_request_failed(types.SimpleNamespace(is_navigation_request=lambda: True, url=url, frame=main_frame))
        self.assertFalse(recorder.main_frame_blocked)

        handle_request_failed(
            types.SimpleNamespace(is_navigation_request=lambda: True, url="https://external.test/", frame=main_frame)
        )
        self.assertTrue(recorder.main_frame_blocked)
        with contextlib.redirect_stdout(io.StringIO()) as output:
            recorder.log("job-1")
        self.assertEqual(
            json.loads(output.getvalue()),
            {
                "event": "extraction_navigation_blocked",
                "job_id": "job-1",
                "main_frame": True,
                "hosts": ["external.test"],
            },
        )


if __name__ == "__main__":
    unittest.main()
