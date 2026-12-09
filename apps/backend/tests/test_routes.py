"""後端路由表與已下架端點的 Python 測試：確認 /api/whatsNew 已被移除。"""

import json
import unittest

from flow_wiring import install_backend_fakes

# flow_wiring 會先以替身載入後端，router 要在它之後匯入
import router

# 已下架端點的路徑：行動版舊版 App 仍可能送出這個請求
WHATS_NEW_PATH = "/api/whatsNew"
# 舊版 App 送出的請求內容：版號與語系
WHATS_NEW_BODY = {"version": "1.6.1", "locale": "zh-TW"}
# 預期回應 body 的 error 文字：路由器對不存在的路徑統一回覆這句
EXPECTED_UNKNOWN_PATH_ERROR = "未知的路徑: /api/whatsNew"
# 路由表中一定要保留的圖片擷取端點：(路徑, HTTP 方法)
PHOTOS_ROUTE_KEY = ("/api/photos", "POST")


class RemovedWhatsNewRouteTests(unittest.TestCase):
    """確認 /api/whatsNew 已從路由表移除，且不會再讀寫 S3"""

    def setUp(self):
        """換上 S3、Lambda 與 AWS client 的記憶體替身，之後的請求都經由 Lambda 入口處理"""
        self.backend = install_backend_fakes(self)

    # spectra-scenario: backend-api-routes / Reject a What's New request at the backend
    def test_whats_new_request_gets_unknown_path_without_touching_s3(self):
        """舊版 App 送來 POST /api/whatsNew 時，回 404「未知的路徑」且不碰 S3"""
        response = self.backend.request(WHATS_NEW_BODY, path=WHATS_NEW_PATH)

        self.assertEqual(response["statusCode"], 404, "已下架的端點應回 404")
        body = json.loads(response["body"])
        self.assertEqual(
            body.get("error"),
            EXPECTED_UNKNOWN_PATH_ERROR,
            "錯誤訊息應是路由器對未知路徑的統一回覆",
        )
        # 記憶體 S3 會記下所有讀寫呼叫，這裡應該一次都沒有
        self.assertEqual(
            self.backend.s3.calls,
            [],
            "已下架的端點不應讀寫任何 S3 物件",
        )
        self.assertEqual(
            self.backend.lambda_client.invocations,
            [],
            "已下架的端點不應派送任何非同步 worker",
        )
        # 處理過程中若臨時建立 AWS client，會被記在 requested_services 裡
        self.assertEqual(
            self.backend.aws.requested_services,
            [],
            "處理過程中不應臨時建立任何 AWS client",
        )

    # spectra-scenario: backend-api-routes / Reject a What's New request at the backend
    def test_route_table_keeps_photos_and_drops_whats_new(self):
        """路由表保留 /api/photos（POST），且沒有任何路徑含 whatsNew"""
        self.assertIn(
            PHOTOS_ROUTE_KEY,
            router._routes,
            "路由表必須保留圖片擷取端點 POST /api/photos",
        )

        # 路由表中所有路徑裡含 whatsnew（不分大小寫）的項目；預期為空
        whats_new_paths = sorted(path for path, _method in router._routes if "whatsnew" in path.lower())
        self.assertEqual(
            whats_new_paths,
            [],
            "路由表不應再有 whatsNew 相關路徑",
        )


if __name__ == "__main__":
    unittest.main()
