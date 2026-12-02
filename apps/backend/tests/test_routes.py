"""後端路由表與已下架端點的 Python 測試：確認 /api/whatsNew 已被移除。"""

import json
import sys
import unittest
from unittest import mock

import boto3
from botocore.exceptions import ClientError

# 各路由模組在匯入時就會建立 store（內含 S3 client），這裡先把 boto3.client 換成假物件，避免匯入時去連真正的 AWS
with mock.patch.object(boto3, "client", return_value=mock.MagicMock()):
    import app
    import router
    from job_store.base import BaseStore

# 已下架端點的路徑：行動版舊版 App 仍可能送出這個請求
WHATS_NEW_PATH = "/api/whatsNew"
# 舊版 App 送出的請求內容：版號與語系
WHATS_NEW_BODY = {"version": "1.6.1", "locale": "zh-TW"}
# 預期回應 body 的 error 文字：路由器對不存在的路徑統一回覆這句
EXPECTED_UNKNOWN_PATH_ERROR = "未知的路徑: /api/whatsNew"
# 路由表中一定要保留的圖片擷取端點：(路徑, HTTP 方法)
PHOTOS_ROUTE_KEY = ("/api/photos", "POST")
# 路由表檢查至少要接到幾個 store：photos 路由固定有 job、log、package 三個，少於此數代表替身沒接好
MIN_WIRED_STORE_COUNT = 3


def build_whats_new_event() -> dict:
    """建立 HTTP API v2 格式的 POST /api/whatsNew 請求 event

    欄位依 router.extract_route_info 實際讀取的內容填寫：
    rawPath、requestContext.http.method 與 requestContext.stage。

    Returns:
        可直接丟給 lambda_handler 的 event dict
    """
    return {
        "version": "2.0",
        "routeKey": f"POST {WHATS_NEW_PATH}",
        "rawPath": WHATS_NEW_PATH,
        "requestContext": {
            "http": {"method": "POST", "path": WHATS_NEW_PATH},
            # 預設 stage，不會被當成路徑前綴移除
            "stage": "$default",
        },
        "body": json.dumps(WHATS_NEW_BODY),
        "isBase64Encoded": False,
    }


def find_route_stores() -> list[BaseStore]:
    """找出所有路由模組在匯入時建立、實際用來讀寫 S3 的 store 物件

    掃描 routes 套件底下每個已載入模組的模組層級變數，收集 BaseStore 的實例。
    這樣不論別的測試是否先匯入過 routes，都能找到真正會被呼叫的 store。

    Returns:
        路由模組持有的 BaseStore 實例列表（不重複）
    """
    stores: list[BaseStore] = []
    for module_name, module in list(sys.modules.items()):
        # 只看 routes 套件本身與其子模組
        if module is None or (module_name != "routes" and not module_name.startswith("routes.")):
            continue
        for value in vars(module).values():
            if isinstance(value, BaseStore) and all(value is not known for known in stores):
                stores.append(value)
    return stores


def build_fake_s3() -> mock.MagicMock:
    """建立會記錄所有呼叫的 S3 client 替身

    get_object 一律回報「找不到物件」，讓舊程式碼若真的去讀 S3，會得到乾淨的 404 而不是怪異的例外。

    Returns:
        可用 mock_calls 檢查有沒有被呼叫過的 MagicMock
    """
    fake_s3 = mock.MagicMock()
    fake_s3.get_object.side_effect = ClientError(
        {"Error": {"Code": "NoSuchKey", "Message": "NoSuchKey"}},
        "GetObject",
    )
    return fake_s3


class RemovedWhatsNewRouteTests(unittest.TestCase):
    """確認 /api/whatsNew 已從路由表移除，且不會再讀寫 S3"""

    def setUp(self):
        """把每個路由 store 的 S3 client 換成會記錄呼叫的替身"""
        # 本測試專用的 S3 替身：測試結束後用它檢查有沒有被呼叫
        self.fake_s3 = build_fake_s3()

        # 路由模組實際持有的 store；把它們的 S3 client 換成替身，「沒有 S3 呼叫」的斷言才有意義
        stores = find_route_stores()
        self.assertGreaterEqual(
            len(stores),
            MIN_WIRED_STORE_COUNT,
            "找不到足夠的路由 store，S3 替身可能沒接上，無法確認有沒有讀寫 S3",
        )
        for store in stores:
            patcher = mock.patch.object(store, "_s3", self.fake_s3)
            patcher.start()
            self.addCleanup(patcher.stop)

    # spectra-scenario: backend-api-routes / Reject a What's New request at the backend
    def test_whats_new_request_gets_unknown_path_without_touching_s3(self):
        """舊版 App 送來 POST /api/whatsNew 時，回 404「未知的路徑」且不碰 S3"""
        event = build_whats_new_event()

        # 同時攔截 boto3.client，若處理過程中臨時建立新的 AWS client，用到時一樣會被記錄在替身上
        with mock.patch.object(boto3, "client", return_value=self.fake_s3):
            response = app.lambda_handler(event, None)

        self.assertEqual(response["statusCode"], 404, "已下架的端點應回 404")
        body = json.loads(response["body"])
        self.assertEqual(
            body.get("error"),
            EXPECTED_UNKNOWN_PATH_ERROR,
            "錯誤訊息應是路由器對未知路徑的統一回覆",
        )
        self.assertEqual(
            self.fake_s3.mock_calls,
            [],
            "已下架的端點不應讀寫任何 S3 物件",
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
