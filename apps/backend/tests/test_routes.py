"""已下架端點的 Python 測試：確認 /api/whatsNew 已被移除，三支 Python 函式都不處理它。

驗證 spec backend-api-routes 的需求「The What's New endpoint is retired」：
- 任務服務與打包服務收到 POST /api/whatsNew（routeKey 對不上路由表）回 HTTP 404「未知的路徑」，並印一行 http_route_unknown
- 照片函式不服務任何 API 路由，收到同一個事件回傳 None，並印一行 event_ignored（reason 是 not_a_worker_event）
- 三支函式都不讀寫照片儲存桶（S3），也不呼叫任何函式（同步與非同步都沒有），處理過程中也不建立任何 AWS client
- 任務服務與打包服務的路由表（routes.jobs、routes.packages 的 _ROUTES）都沒有 whatsNew 的路由鍵
"""

import contextlib
import io
import json
import unittest

from flow_fakes import event_json_lines, response_body
from flow_wiring import Entry, install_backend_fakes

# flow_wiring 會先以替身載入後端，路由模組要在它之後匯入
import routes.jobs as job_routes
import routes.packages as package_routes

# 已下架端點的路徑：行動版舊版 App 仍可能送出這個請求
WHATS_NEW_PATH = "/api/whatsNew"
# 舊版 App 送出的請求內容：版號與語系
WHATS_NEW_BODY = {"version": "1.6.1", "locale": "zh-TW"}
# 預期回應 body 的 error 文字：任務服務與打包服務對路由表沒有的路徑統一回覆這句
EXPECTED_UNKNOWN_PATH_ERROR = "未知的路徑: /api/whatsNew"
# 未知路由時印出那一行紀錄的事件名稱：任務服務與打包服務各自印在自己的日誌
UNKNOWN_ROUTE_EVENT = "http_route_unknown"
# 照片函式忽略不是 worker 事件的事件時，印出那一行紀錄的事件名稱
IGNORED_EVENT = "event_ignored"
# 照片函式忽略事件的紀錄解析後的內容：只有事件名稱與原因，不含事件的任何內容
IGNORED_ENTRY = {"event": IGNORED_EVENT, "reason": "not_a_worker_event"}


class RemovedWhatsNewRouteTests(unittest.TestCase):
    """確認 /api/whatsNew 已被移除：服務回 404，照片函式忽略，而且都不再讀寫 S3"""

    def setUp(self):
        """換上 S3、Lambda 與 AWS client 的記憶體替身，之後的請求都經由 Lambda 入口處理"""
        self.backend = install_backend_fakes(self)

    def assert_nothing_touched(self):
        """檢查這次處理沒有讀寫任何 S3 物件，沒有呼叫任何函式（同步與非同步），也沒有臨時建立任何 AWS client"""
        # 記憶體 S3 會記下所有讀寫呼叫，這裡應該一次都沒有
        self.assertEqual(self.backend.s3.calls, [], "已下架的端點不應讀寫任何 S3 物件")
        self.assertEqual(self.backend.lambda_client.invocations, [], "已下架的端點不應派送任何非同步 worker")
        self.assertEqual(self.backend.lambda_client.sync_invocations, [], "已下架的端點不應同步呼叫任何函式")
        # 處理過程中若臨時建立 AWS client，會被記在 requested_services 裡
        self.assertEqual(self.backend.aws.requested_services, [], "處理過程中不應臨時建立任何 AWS client")

    def capture_request(self, entry: Entry):
        """把 POST /api/whatsNew 的 HTTP 事件送給指定的入口，回傳入口的回傳值與這次呼叫印到標準輸出的文字

        Args:
            entry: 要送給哪個入口
        """
        output = io.StringIO()
        with contextlib.redirect_stdout(output):
            result = self.backend.request(WHATS_NEW_BODY, path=WHATS_NEW_PATH, entry=entry)
        return result, output.getvalue()

    # spectra-scenario: backend-api-routes / Reject a What's New request at the backend
    # spectra-scenario: backend-api-routes / Reject a What's New request at the backend / What's New request by function
    def test_whats_new_request_is_rejected_by_each_function_without_touching_s3(self):
        """範例表三列：任務服務與打包服務回 404 並印 http_route_unknown，照片函式回 None 並印 event_ignored

        每一列各用一個新的後端，送出的都是 routeKey 是 POST /api/whatsNew、本文是舊版 App 送來的版號與語系的 HTTP 事件。
        """
        for function_description, entry in (
            ("任務服務", Entry.JOB_SERVICE),
            ("打包服務", Entry.PACKAGER),
        ):
            with self.subTest(function=function_description):
                self.backend = install_backend_fakes(self)

                response, output = self.capture_request(entry)

                self.assertEqual(response["statusCode"], 404, "已下架的端點應回 404")
                self.assertEqual(
                    response_body(response),
                    {"error": EXPECTED_UNKNOWN_PATH_ERROR},
                    "錯誤訊息應是路由對未知路徑的統一回覆",
                )
                unknown_route_lines = event_json_lines(output, UNKNOWN_ROUTE_EVENT)
                self.assertEqual(len(unknown_route_lines), 1, "剛好印一行 http_route_unknown")
                self.assertEqual(json.loads(unknown_route_lines[0])["route_key"], f"POST {WHATS_NEW_PATH}")
                self.assert_nothing_touched()

        with self.subTest(function="照片函式"):
            self.backend = install_backend_fakes(self)

            result, output = self.capture_request(Entry.PHOTO)

            self.assertIsNone(result, "照片函式不服務任何路由，忽略事件，沒有回應")
            self.assertEqual([json.loads(line) for line in event_json_lines(output, IGNORED_EVENT)], [IGNORED_ENTRY])
            self.assertEqual(event_json_lines(output, UNKNOWN_ROUTE_EVENT), [])
            self.assert_nothing_touched()

    # spectra-scenario: backend-api-routes / Reject a What's New request at the backend
    def test_service_route_tables_have_no_whats_new_route(self):
        """任務服務與打包服務的路由表都沒有路由鍵含 whatsNew（不分大小寫）

        照片函式沒有路由表：它不服務任何路由，所以沒有可以登記 /api/whatsNew 的地方。
        """
        for route_table_description, route_table in (
            ("任務服務", job_routes._ROUTES),
            ("打包服務", package_routes._ROUTES),
        ):
            with self.subTest(function=route_table_description):
                self.assertGreater(len(route_table), 0, "路由表不能是空的，否則下面的檢查什麼都證明不了")
                whats_new_route_keys = sorted(key for key in route_table if "whatsnew" in key.lower())
                self.assertEqual(whats_new_route_keys, [], "路由表不應再有 whatsNew 相關路由鍵")


if __name__ == "__main__":
    unittest.main()
