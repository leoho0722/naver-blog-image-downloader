"""HTTP 輔助函式的單元測試：辨識 HTTP API 事件、取出請求路徑與方法、依 routeKey 交給處理函式、回應標頭的複本，
以及測試替身組出的請求事件。

這些函式不需要 AWS 設定、Lambda 替身或瀏覽器，直接呼叫即可（answer_by_route_key 會印出與記錄未知路由，測試時會收起
標準輸出並清空紀錄）。涵蓋五件事：
- is_http_api_event 只對 API Gateway 送來的 HTTP 請求回傳 True；內部請求、worker 事件與其他型別一律回傳 False，
  而且不拋出例外；照片函式入口自己那一份（經 flow_wiring 載入 app）的判斷也要相同
- extract_route_info 不論事件是什麼形狀都不拋出例外：不是 HTTP 請求時回傳 ("", "")，路徑或方法的型別不對時只有那一項是空字串，
  正常事件會去掉 stage 前綴
- answer_by_route_key 的 routeKey 找得到就交給處理函式、原樣回傳結果；找不到或不是字串時回 404，並印出與記錄一筆 http_route_unknown
- build_response 與 build_cors_preflight 每次回傳獨立的 headers，呼叫端改動回應不會影響共用的 CORS_HEADERS，
  額外標頭只出現在那一次回應裡
- flow_fakes.api_request 不帶新參數時，事件內容與原本相同；帶新參數時照參數填入
"""

import contextlib
import io
import json
import unittest
from typing import Any

import flow_wiring
from flow_fakes import api_request, event_json_lines, response_body

import helper
from response_builder import CORS_HEADERS, build_cors_preflight, build_response
from router import answer_by_route_key, extract_route_info, is_http_api_event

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
# UNKNOWN_ROUTE_EVENT 是路由找不到時，answer_by_route_key 印出與記錄的紀錄事件名稱
UNKNOWN_ROUTE_EVENT = "http_route_unknown"
# TABLE_ROUTE_KEY 是路由表裡登記的路由鍵，用來測試找得到的情況
TABLE_ROUTE_KEY = "GET /api/x"
# TABLE_PATH 是 TABLE_ROUTE_KEY 對應的請求路徑
TABLE_PATH = "/api/x"
# UNLISTED_ROUTE_KEY 是沒有登記在路由表裡的路由鍵，用來測試找不到的情況
UNLISTED_ROUTE_KEY = "POST /api/whatsNew"
# UNLISTED_PATH 是 UNLISTED_ROUTE_KEY 對應的請求路徑
UNLISTED_PATH = "/api/whatsNew"
# STAGE_NAME 是 API Gateway 的 stage 名稱，帶著它的請求路徑開頭會多出 /default 這一段
STAGE_NAME = "default"
# UNSTAGED_JOB_PATH 是去掉 stage 前綴後的任務查詢路徑
UNSTAGED_JOB_PATH = "/api/jobs/abc"
# STAGED_JOB_PATH 是帶 stage 前綴的任務查詢路徑，去掉前綴後是 UNSTAGED_JOB_PATH
STAGED_JOB_PATH = "/default/api/jobs/abc"
# MALFORMED_ROUTE_EVENTS 是形狀不對的事件樣本：字串、缺少 requestContext、requestContext 或 http 不是物件、None 與清單，
# extract_route_info 與 answer_by_route_key 遇到都不能拋出例外
MALFORMED_ROUTE_EVENTS = (
    "requestContext http",
    {"requestContext": "http"},
    {"requestContext": {"http": "GET"}},
    None,
    [],
)


def answer_and_capture(event: Any, context: Any, route_table: dict) -> tuple[dict, str]:
    """呼叫 answer_by_route_key，並收下這次呼叫印到標準輸出的文字

    呼叫前先清空 log list，之後 helper.get_logs() 只剩這一次呼叫的紀錄；標準輸出收起來，避免測試輸出被紀錄蓋滿。

    Args:
        event (Any): API Gateway 事件
        context (Any): Lambda context 替身
        route_table (dict): 路由表，鍵是路由鍵，值是處理函式

    Returns:
        (回應 dict, 印到標準輸出的文字)
    """
    helper.clear_logs()
    output = io.StringIO()
    with contextlib.redirect_stdout(output):
        response = answer_by_route_key(event, context, route_table)
    return response, output.getvalue()


def unknown_route_entries() -> list[dict]:
    """列出 log list 裡所有 http_route_unknown 紀錄

    answer_and_capture 會先清空 log list，所以這裡只會有最近一次呼叫的紀錄。

    Returns:
        紀錄的 dict 清單，每筆多一個 timestamp 欄位
    """
    return [entry for entry in helper.get_logs() if entry.get("event") == UNKNOWN_ROUTE_EVENT]


class IsHttpApiEventTests(unittest.TestCase):
    """確認 is_http_api_event 只對 API Gateway 送來的 HTTP 請求回傳 True"""

    def test_api_request_event_is_http_api_event(self):
        """flow_fakes.api_request 組出的事件是 HTTP 請求，回傳 True"""
        self.assertTrue(is_http_api_event(api_request({})))

    def test_empty_http_object_still_counts_as_http_api_event(self):
        """requestContext.http 是空的 dict 時仍然是 dict，回傳 True"""
        self.assertTrue(is_http_api_event({"requestContext": {"http": {}}}))

    def test_internal_op_event_is_not_http_api_event(self):
        """任務服務的內部請求（{"op": "get_packageable", "job_id": ...}）沒有 requestContext，回傳 False"""
        self.assertFalse(is_http_api_event({"op": "get_packageable", "job_id": "j1"}))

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

    def test_photo_function_copy_gives_the_same_answers(self):
        """照片函式自己的 _is_http_api_event（不能匯入 router，所以另寫一份）對同一批事件的判斷和這裡相同

        兩份都對照寫死的期望值，才不會兩份一起錯還通過。
        """
        cases = [
            (api_request({}), True),
            ({"requestContext": {"http": {}}}, True),
            ({"op": "get_packageable", "job_id": "j1"}, False),
            ({"_async_worker": True, "_worker_type": "package"}, False),
            ({}, False),
            ({"requestContext": "x"}, False),
            ({"requestContext": None}, False),
            ({"requestContext": {}}, False),
            ({"requestContext": {"http": "x"}}, False),
            *((event, False) for event in NON_DICT_EVENTS),
        ]
        for event, expected in cases:
            with self.subTest(event=event):
                self.assertIs(is_http_api_event(event), expected)
                self.assertIs(flow_wiring.app._is_http_api_event(event), expected)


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


class ExtractRouteInfoTests(unittest.TestCase):
    """確認 extract_route_info 不論事件是什麼形狀都不拋出例外；正常事件照常取出路徑與方法，並去掉 stage 前綴"""

    def test_events_without_an_http_object_give_empty_pair(self):
        """事件本身、requestContext 或 requestContext.http 其中任何一層不是 dict（字串、清單或 None），
        回傳 ("", "")，不拋出例外"""
        for event in MALFORMED_ROUTE_EVENTS:
            with self.subTest(event=event):
                self.assertEqual(extract_route_info(event), ("", ""))

    def test_non_string_raw_path_gives_empty_path_and_keeps_method(self):
        """rawPath 不是字串（這裡是 123）時路徑是 ""，方法照常取出"""
        event = api_request(None, path=UNSTAGED_JOB_PATH, method="GET")
        event["rawPath"] = 123
        self.assertEqual(extract_route_info(event), ("", "GET"))

    def test_non_string_method_gives_empty_method_and_keeps_path(self):
        """http 裡的 method 不是字串（這裡是 None）時方法是 ""，路徑照常取出"""
        event = api_request(None, path=UNSTAGED_JOB_PATH, method="GET")
        event["requestContext"]["http"]["method"] = None
        self.assertEqual(extract_route_info(event), (UNSTAGED_JOB_PATH, ""))

    def test_normal_event_loses_its_stage_prefix(self):
        """正常的 API Gateway 事件：stage 是 default、rawPath 帶著 /default 前綴，回傳去掉前綴的路徑與方法"""
        event = api_request(None, path=STAGED_JOB_PATH, method="GET", stage=STAGE_NAME)
        self.assertEqual(extract_route_info(event), (UNSTAGED_JOB_PATH, "GET"))

    def test_non_string_stage_is_treated_as_no_stage(self):
        """requestContext.stage 不是字串（這裡是 None）時當成沒有 stage，路徑的前綴照原樣保留"""
        event = api_request(None, path=STAGED_JOB_PATH, method="GET", stage=STAGE_NAME)
        event["requestContext"]["stage"] = None
        self.assertEqual(extract_route_info(event), (STAGED_JOB_PATH, "GET"))


class AnswerByRouteKeyTests(unittest.TestCase):
    """確認 answer_by_route_key：routeKey 在路由表裡就交給處理函式；不是字串或不在表裡時回 404，並印出與記錄一筆 http_route_unknown"""

    def assert_unknown_route_answer(self, response: dict, output: str, path: str, route_key: Any) -> None:
        """檢查未知路由的結果：404 與固定格式的訊息、不帶 Cache-Control，log list 與標準輸出各剛好一筆 http_route_unknown

        Args:
            response (dict): answer_by_route_key 的回傳值
            output (str): 呼叫期間印到標準輸出的文字
            path (str): 請求路徑，訊息裡應該出現它
            route_key (Any): 事件裡原本的 routeKey，紀錄的 route_key 應該與它相等
        """
        self.assertEqual(response["statusCode"], 404)
        self.assertEqual(response_body(response), {"error": f"未知的路徑: {path}"})
        self.assertEqual(response["headers"], CORS_HEADERS)
        entries = unknown_route_entries()
        self.assertEqual(len(entries), 1, "應該剛好一筆 http_route_unknown 紀錄")
        self.assertEqual(entries[0]["route_key"], route_key)
        printed = event_json_lines(output, UNKNOWN_ROUTE_EVENT)
        self.assertEqual(len(printed), 1, "紀錄應該印成剛好一行 JSON")
        self.assertEqual(json.loads(printed[0]), {"event": UNKNOWN_ROUTE_EVENT, "route_key": route_key})

    def test_route_key_in_table_calls_handler_and_returns_its_value(self):
        """routeKey 在路由表裡：呼叫對應的處理函式，收到同一個 event 與 context，回傳值原樣回傳，沒有 http_route_unknown 紀錄"""
        calls = []
        expected_response = {"statusCode": 200, "body": "{}"}

        def handler(event: dict, context: Any) -> dict:
            """記下收到的 event 與 context，回傳事先準備好的回應"""
            calls.append((event, context))
            return expected_response

        event = api_request(None, path=TABLE_PATH, method="GET", route_key=TABLE_ROUTE_KEY)
        context = object()
        response, output = answer_and_capture(event, context, {TABLE_ROUTE_KEY: handler})
        self.assertEqual(len(calls), 1)
        self.assertIs(calls[0][0], event)
        self.assertIs(calls[0][1], context)
        self.assertIs(response, expected_response)
        self.assertEqual(unknown_route_entries(), [])
        self.assertEqual(event_json_lines(output, UNKNOWN_ROUTE_EVENT), [])

    def test_non_string_route_key_gives_404_and_logs_the_original_value(self):
        """routeKey 不是字串（沒有這個欄位，或是清單）：回 404，處理函式沒有被呼叫，紀錄的 route_key 是事件裡原本的值"""
        missing_route_key_event = api_request(None, path=TABLE_PATH, method="GET", route_key=TABLE_ROUTE_KEY)
        del missing_route_key_event["routeKey"]
        list_route_key_event = api_request(None, path=TABLE_PATH, method="GET", route_key=TABLE_ROUTE_KEY)
        list_route_key_event["routeKey"] = [TABLE_ROUTE_KEY]
        cases = (
            (missing_route_key_event, None),
            (list_route_key_event, [TABLE_ROUTE_KEY]),
        )
        calls = []

        def handler(event: dict, context: Any) -> dict:
            """記下被呼叫的 event（測試用，這個處理函式不應該被呼叫）"""
            calls.append(event)
            return {}

        for event, route_key in cases:
            with self.subTest(route_key=route_key):
                response, output = answer_and_capture(event, object(), {TABLE_ROUTE_KEY: handler})
                self.assertEqual(calls, [])
                self.assert_unknown_route_answer(response, output, TABLE_PATH, route_key)

    def test_route_key_missing_from_table_gives_404_and_logs_it(self):
        """routeKey 是字串但不在路由表裡（例如 POST /api/whatsNew）：回 404，處理函式沒有被呼叫，紀錄的 route_key 是那個字串"""
        calls = []

        def handler(event: dict, context: Any) -> dict:
            """記下被呼叫的 event（測試用，這個處理函式不應該被呼叫）"""
            calls.append(event)
            return {}

        event = api_request(None, path=UNLISTED_PATH, method="POST", route_key=UNLISTED_ROUTE_KEY)
        response, output = answer_and_capture(event, object(), {TABLE_ROUTE_KEY: handler})
        self.assertEqual(calls, [])
        self.assert_unknown_route_answer(response, output, UNLISTED_PATH, UNLISTED_ROUTE_KEY)

    def test_malformed_events_get_404_without_raising(self):
        """形狀不對的事件（字串、清單、None，或 requestContext、http 不是物件）：不拋出例外，回 404，紀錄的 route_key 是 None"""
        calls = []

        def handler(event: dict, context: Any) -> dict:
            """記下被呼叫的 event（測試用，這個處理函式不應該被呼叫）"""
            calls.append(event)
            return {}

        for event in MALFORMED_ROUTE_EVENTS:
            with self.subTest(event=event):
                response, output = answer_and_capture(event, object(), {TABLE_ROUTE_KEY: handler})
                self.assertEqual(calls, [])
                self.assert_unknown_route_answer(response, output, "", None)


if __name__ == "__main__":
    unittest.main()
