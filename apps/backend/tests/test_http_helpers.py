"""HTTP 輔助函式的單元測試：辨識 HTTP API 事件、回應標頭的複本，以及測試替身組出的請求事件。

這些函式都是純函式，不需要 AWS 設定、Lambda 替身或瀏覽器，直接呼叫即可。涵蓋三件事：
- is_http_api_event 只對 API Gateway 送來的 HTTP 請求回傳 True；內部請求、worker 事件與其他型別一律回傳 False，
  而且不拋出例外
- build_response 與 build_cors_preflight 每次回傳獨立的 headers，呼叫端改動回應不會影響共用的 CORS_HEADERS，
  額外標頭只出現在那一次回應裡
- flow_fakes.api_request 不帶新參數時，事件內容與原本相同；帶新參數時照參數填入
"""

import json
import unittest

from flow_fakes import api_request

from response_builder import CORS_HEADERS, build_cors_preflight, build_response
from router import is_http_api_event

# NO_STORE_HEADERS 是查詢路由會加上的額外標頭：回應不快取，每次都要重新查詢
NO_STORE_HEADERS = {"Cache-Control": "no-store"}
# PHOTOS_ROUTE_KEY 是圖片擷取端點的路由鍵，不帶 route_key 時 api_request 組出的就是這個值
PHOTOS_ROUTE_KEY = "POST /api/photos"
# JOB_PATH 是任務狀態查詢的實際路徑
JOB_PATH = "/api/jobs/j1"
# JOB_ROUTE_KEY 是任務狀態查詢的路由鍵，路徑參數以 {job_id} 表示
JOB_ROUTE_KEY = "GET /api/jobs/{job_id}"
# JOB_PATH_PARAMETERS 是 API Gateway 從 JOB_PATH 解析出來的路徑參數
JOB_PATH_PARAMETERS = {"job_id": "j1"}
# NON_DICT_EVENTS 是不是 dict 的事件樣本：None、清單與字串都不能被當成 HTTP 請求
NON_DICT_EVENTS = (None, [], "text")


class IsHttpApiEventTests(unittest.TestCase):
    """確認 is_http_api_event 只對 API Gateway 送來的 HTTP 請求回傳 True"""

    def test_api_request_event_is_http_api_event(self):
        """flow_fakes.api_request 組出的事件是 HTTP 請求，回傳 True"""
        self.assertTrue(is_http_api_event(api_request({})))

    def test_empty_http_object_still_counts_as_http_api_event(self):
        """requestContext.http 是空的 dict 時仍然是 dict，回傳 True"""
        self.assertTrue(is_http_api_event({"requestContext": {"http": {}}}))

    def test_internal_op_event_is_not_http_api_event(self):
        """任務服務的內部請求（{"op": "get", "job_id": ...}）沒有 requestContext，回傳 False"""
        self.assertFalse(is_http_api_event({"op": "get", "job_id": "j1"}))

    def test_worker_event_is_not_http_api_event(self):
        """背景 worker 事件沒有 requestContext，回傳 False"""
        self.assertFalse(is_http_api_event({"_async_worker": True, "_worker_type": "package"}))

    def test_empty_dict_is_not_http_api_event(self):
        """空的 dict 沒有 requestContext，回傳 False"""
        self.assertFalse(is_http_api_event({}))

    def test_request_context_that_is_not_dict_is_not_http_api_event(self):
        """requestContext 不是 dict（這裡是字串）時回傳 False"""
        self.assertFalse(is_http_api_event({"requestContext": "x"}))

    def test_http_that_is_not_dict_is_not_http_api_event(self):
        """requestContext.http 不是 dict（這裡是字串）時回傳 False"""
        self.assertFalse(is_http_api_event({"requestContext": {"http": "x"}}))

    def test_non_dict_events_are_not_http_api_events(self):
        """事件本身不是 dict（None、清單、字串）時回傳 False，而且不拋出例外"""
        for event in NON_DICT_EVENTS:
            with self.subTest(event=event):
                self.assertFalse(is_http_api_event(event))


class BuildResponseHeadersTests(unittest.TestCase):
    """確認 build_response 每次回傳獨立的 headers，改動回應不會影響共用的 CORS_HEADERS"""

    def test_each_call_returns_a_new_headers_object(self):
        """兩次呼叫回傳的 headers 不是同一個物件，也都不是 CORS_HEADERS 本身"""
        first = build_response(200, {})["headers"]
        second = build_response(200, {})["headers"]
        self.assertIsNot(first, second)
        self.assertIsNot(first, CORS_HEADERS)
        self.assertIsNot(second, CORS_HEADERS)

    def test_headers_equal_cors_headers_without_extra_headers(self):
        """沒給 extra_headers 時，headers 的內容等於 CORS_HEADERS"""
        self.assertEqual(build_response(200, {})["headers"], CORS_HEADERS)

    def test_status_code_and_body_are_produced_as_before(self):
        """statusCode 照傳入的值，body 是 JSON 字串，中文保持原樣不跳脫"""
        response = build_response(201, {"message": "成功"})
        self.assertEqual(response["statusCode"], 201)
        self.assertEqual(response["body"], json.dumps({"message": "成功"}, ensure_ascii=False))

    def test_extra_headers_appear_only_in_that_response(self):
        """給 extra_headers 時，這次回應的 headers 多出那一項；CORS_HEADERS 不含它，內容與呼叫前相同"""
        before = dict(CORS_HEADERS)
        response = build_response(200, {}, NO_STORE_HEADERS)
        self.assertEqual(response["headers"], {**CORS_HEADERS, **NO_STORE_HEADERS})
        self.assertNotIn("Cache-Control", CORS_HEADERS)
        self.assertEqual(CORS_HEADERS, before)
        self.assertNotIn("Cache-Control", build_response(200, {})["headers"])

    def test_extra_header_with_same_name_overrides_only_that_response(self):
        """extra_headers 與 CORS 標頭同名時，只覆寫這次回應的值；CORS_HEADERS 與之後的回應都不變"""
        before = dict(CORS_HEADERS)
        response = build_response(200, {}, {"Content-Type": "text/plain"})
        self.assertEqual(response["headers"]["Content-Type"], "text/plain")
        self.assertEqual(CORS_HEADERS, before)
        self.assertEqual(build_response(200, {})["headers"], before)

    def test_changing_returned_headers_does_not_change_cors_headers(self):
        """呼叫端改動回應的 headers（改值、加新的鍵），CORS_HEADERS 與之後的回應都不受影響"""
        before = dict(CORS_HEADERS)
        response = build_response(200, {})
        response["headers"]["Access-Control-Allow-Origin"] = "https://other.example"
        response["headers"]["Cache-Control"] = "public, max-age=3600"
        self.assertEqual(CORS_HEADERS, before)
        self.assertEqual(build_response(200, {})["headers"], before)


class BuildCorsPreflightHeadersTests(unittest.TestCase):
    """確認 build_cors_preflight 也回傳 CORS_HEADERS 的複本，不交出共用物件"""

    def test_preflight_headers_are_a_copy_of_cors_headers(self):
        """preflight 回應的 headers 不是 CORS_HEADERS 本身，內容與它相等"""
        response = build_cors_preflight()
        self.assertIsNot(response["headers"], CORS_HEADERS)
        self.assertEqual(response["headers"], CORS_HEADERS)

    def test_preflight_status_and_empty_body_are_unchanged(self):
        """preflight 的 statusCode 是 204，body 是空字串"""
        response = build_cors_preflight()
        self.assertEqual(response["statusCode"], 204)
        self.assertEqual(response["body"], "")


class ApiRequestEventTests(unittest.TestCase):
    """確認 flow_fakes.api_request 的新參數：不帶時事件內容與原本相同，帶時照參數填入"""

    def test_event_without_new_arguments_matches_the_old_shape(self):
        """不帶新參數時，事件沒有 pathParameters 這個鍵，routeKey 是方法加空格加路徑，body 仍是 JSON 字串"""
        body = {"blog_url": "https://blog.naver.com/user/1"}
        event = api_request(body)
        self.assertNotIn("pathParameters", event)
        self.assertEqual(event["routeKey"], PHOTOS_ROUTE_KEY)
        self.assertEqual(json.loads(event["body"]), body)

    def test_event_without_route_key_uses_method_and_path(self):
        """沒給 route_key 時，routeKey 由 method 與 path 組成，GET 請求也是如此"""
        event = api_request(None, method="GET", path=JOB_PATH)
        self.assertEqual(event["routeKey"], "GET /api/jobs/j1")

    def test_route_key_path_parameters_and_none_body_are_filled_in(self):
        """帶 route_key、path_parameters、body=None、method 與 path 時，事件的各欄位都照參數填入"""
        event = api_request(
            None,
            method="GET",
            path=JOB_PATH,
            route_key=JOB_ROUTE_KEY,
            path_parameters=JOB_PATH_PARAMETERS,
        )
        self.assertEqual(event["routeKey"], JOB_ROUTE_KEY)
        self.assertEqual(event["pathParameters"], JOB_PATH_PARAMETERS)
        self.assertIsNone(event["body"])
        self.assertEqual(event["rawPath"], JOB_PATH)
        self.assertEqual(event["requestContext"]["http"]["method"], "GET")


if __name__ == "__main__":
    unittest.main()
