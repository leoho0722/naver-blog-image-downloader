"""照片函式拒絕格式錯誤請求內容的 Python 測試：只經由 Lambda 入口驗證 spec backend-api-routes。

涵蓋六個情境：
- 不是標準 JSON 物件的 body（殘缺文字、陣列、數字、過深巢狀、base64、NaN／Infinity 等）一律回 400，
  而且處理過程中不碰 S3、不派送 worker、不呼叫其他函式、不建立 AWS client
- 照片 API 的五種情況只要含落單的代理字元（以 JSON 跳脫文字的形式送進來），一律回 400：
  action 欄位本身、下載的 blog_url、狀態查詢與打包的 job_id、打包狀態的 package_id
- 落單的代理字元就算不在 action 會讀的欄位裡（藏在物件的鍵、陣列元素，或 3000 層巢狀陣列最裡面），
  也一律回 400，而且回應本文能以 UTF-8 嚴格編碼
- 合法的代理字元對（例如 😀 的跳脫對）照常受理，回 202，任務文件裡存的是正規網址（查詢參數不會被保存）
- 三種空 body（空字串、事件沒有 body 欄位、body 為 null）視同空物件，和以前一樣回 400「缺少 blog_url 參數」
- 路徑不存在時回 404，不去解析 body（即使 body 本身是壞的）

body 一律以「原始字串」放進事件，不經過 Backend.request 的 json.dumps，這樣才送得出壞掉的 JSON；
需要落單代理字元時，先用預設的 json.dumps（會跳脫成 6 個 ASCII 字元：一個反斜線、一個 u，再加上四位十六進位數字）組出文字，
這和 API Gateway 交給函式的形式相同。
S3 與 Lambda 都是記憶體替身，不會連到真正的 AWS。
"""

import base64
import json
import unittest
from typing import NamedTuple

from flow_fakes import api_request, response_body
from flow_wiring import install_backend_fakes

# 圖片擷取端點的路徑：所有格式錯誤的請求都送到這裡
PHOTOS_PATH = "/api/photos"
# 已下架、路由表裡沒有的路徑：用來確認路由不存在時不會去解析 body
UNKNOWN_PATH = "/api/whatsNew"
# 預期回應 body 的 error 文字：請求內容格式錯誤時一律回這句，不帶請求裡的任何文字
MALFORMED_BODY_ERROR = "請求內容格式錯誤，請檢查輸入後再試一次。"
# 預期回應 body 的 error 文字：空 body 視同空物件，所以和以前一樣回缺少 blog_url
MISSING_BLOG_URL_ERROR = "缺少 blog_url 參數"
# 預期回應 body 的 error 文字：路由器對不存在的路徑統一回覆這句
UNKNOWN_PATH_ERROR = "未知的路徑: /api/whatsNew"
# 巢狀陣列的層數：遠超過 JSON 解析器願意接受的深度
NESTING_DEPTH = 10000
# 過深的 body：{"x": 後面接 NESTING_DEPTH 個 [，再接 NESTING_DEPTH 個 ]，最後接 }
DEEPLY_NESTED_BODY_TEXT = '{"x": ' + "[" * NESTING_DEPTH + "]" * NESTING_DEPTH + "}"
# 一個合法的狀態查詢請求內容：只用來產生下面的 base64 文字
STATUS_BODY_TEXT = '{"action": "status", "job_id": "abc"}'
# 上面那段合法 JSON 的 base64 文字：事件標成 base64 時，後端也不會解碼，這段文字本身不是 JSON
BASE64_BODY_TEXT = base64.b64encode(STATUS_BODY_TEXT.encode("utf-8")).decode("ascii")


class RawBodyCase(NamedTuple):
    """一種該被拒絕的原始 body：白話說明、body 文字，以及事件是否標成 base64"""

    # 這種 body 的白話說明：subTest 失敗時用它辨認是哪一種
    description: str
    # 原樣放進事件 body 欄位的文字，不經過 json.dumps
    body_text: str
    # 事件的 isBase64Encoded 是否設為 True
    is_base64: bool = False


# 該被拒絕的 12 種 body，對應 spec 範例表「rejected body texts」的每一列
REJECTED_BODY_CASES = (
    # 缺了結尾的殘缺 JSON
    RawBodyCase("不是合法 JSON 的殘缺文字", "{"),
    # 合法 JSON，但是陣列不是物件
    RawBodyCase("JSON 陣列，不是物件", "[]"),
    # 合法 JSON，但是字串不是物件
    RawBodyCase("JSON 字串，不是物件", '"abc"'),
    # 合法 JSON，但是數字不是物件
    RawBodyCase("JSON 數字，不是物件", "1"),
    # 合法 JSON，但是 null 不是物件
    RawBodyCase("JSON null，不是物件", "null"),
    # 巢狀深度超過 JSON 解析器能接受的上限，解析器自己就會報錯
    RawBodyCase("巢狀深度超過解析器上限", DEEPLY_NESTED_BODY_TEXT),
    # base64 文字：就算事件標成 base64，後端也不解碼，文字本身不是 JSON
    RawBodyCase("事件標成 base64 的文字", BASE64_BODY_TEXT, is_base64=True),
    # indices 裡有 NaN：標準 JSON 沒有這個常數
    RawBodyCase("indices 含 NaN", '{"action": "package", "job_id": "abc", "indices": [NaN]}'),
    # indices 裡有 Infinity：標準 JSON 沒有這個常數
    RawBodyCase("indices 含 Infinity", '{"action": "package", "job_id": "abc", "indices": [Infinity]}'),
    # indices 裡有 -Infinity：標準 JSON 沒有這個常數
    RawBodyCase("indices 含 -Infinity", '{"action": "package", "job_id": "abc", "indices": [-Infinity]}'),
    # indices 裡有 1e400：數值太大，解析後會變成無限大
    RawBodyCase("indices 含 1e400（溢位成無限大）", '{"action": "package", "job_id": "abc", "indices": [1e400]}'),
    # indices 以外的欄位也有 NaN：檢查不能只看 indices
    RawBodyCase("blog_url 是 NaN", '{"action": "download", "blog_url": NaN}'),
)

# 一個落單的代理字元：Python 值本身就是一個無法用 UTF-8 編碼的字元，只能交給 json.dumps 轉成跳脫文字再送出
LONE_SURROGATE = "\ud800"
# 上面那個落單代理字元在 body 文字裡的樣子：反斜線加 ud800，共 6 個 ASCII 字元（Python 字面值要寫成兩條反斜線）
LONE_SURROGATE_ESCAPE = "\\ud800"
# 測試用的部落格文章網址：合法的下載請求都用它
BLOG_URL = "https://blog.naver.com/user/1"
# 3000 層巢狀陣列的層數：JSON 解析器還撐得住，但逐層遞迴檢查的寫法會爆出 RecursionError
SURROGATE_NESTING_DEPTH = 3000
# 一個合法的下載請求：後面「藏在別處」的情境，都是在它上面多加一個落單代理字元
VALID_DOWNLOAD_REQUEST = {"action": "download", "blog_url": BLOG_URL}
# 落單代理字元藏在 3000 層巢狀陣列裡的 body 文字：直接用字串組出，不經過 json.dumps，
# 陣列最裡面是 r'"\ud800"'：raw string 讓這 8 個字元（引號、反斜線、ud800、引號）原樣留在 body 裡，
# 不是落單代理字元本身；「extra」是下載請求用不到的欄位
NESTED_SURROGATE_BODY_TEXT = (
    '{"action": "download", "blog_url": "'
    + BLOG_URL
    + '", "extra": '
    + "[" * SURROGATE_NESTING_DEPTH
    + r'"\ud800"'
    + "]" * SURROGATE_NESTING_DEPTH
    + "}"
)

# 該被拒絕的五種「落單代理字元落在 action 會讀的欄位」，對應 spec 範例表「rejected request bodies」
SURROGATE_ACTION_CASES = (
    # action 本身是落單代理字元：以前會回 400，但把這個字元原樣寫進「未知的 action」訊息裡
    RawBodyCase("action 是落單代理字元", json.dumps({"action": LONE_SURROGATE})),
    # 下載的 blog_url 是落單代理字元：以前會在寫任務文件時拋出編碼錯誤
    RawBodyCase(
        "download 的 blog_url 是落單代理字元",
        json.dumps({"action": "download", "blog_url": LONE_SURROGATE}),
    ),
    # 狀態查詢的 job_id 是落單代理字元：以前會在組 S3 key 時拋出編碼錯誤
    RawBodyCase(
        "status 的 job_id 是落單代理字元",
        json.dumps({"action": "status", "job_id": LONE_SURROGATE}),
    ),
    # 打包的 job_id 是落單代理字元：以前會讓打包服務函式出錯
    RawBodyCase(
        "package 的 job_id 是落單代理字元",
        json.dumps({"action": "package", "job_id": LONE_SURROGATE}),
    ),
    # 查詢打包的 package_id 是落單代理字元：以前會讓打包服務函式出錯
    RawBodyCase(
        "package_status 的 package_id 是落單代理字元",
        json.dumps({"action": "package_status", "package_id": LONE_SURROGATE}),
    ),
)
# 該被拒絕的三種「落單代理字元落在 action 用不到的地方」，對應 spec 範例表「where the lone surrogate sits」
SURROGATE_ELSEWHERE_CASES = (
    # 物件的鍵是落單代理字元，值是 1：檢查不能只看值
    RawBodyCase(
        "物件的鍵是落單代理字元",
        json.dumps({**VALID_DOWNLOAD_REQUEST, LONE_SURROGATE: 1}),
    ),
    # indices 陣列的第二個元素是落單代理字元：檢查不能只看物件的值
    RawBodyCase(
        "陣列元素是落單代理字元",
        json.dumps({**VALID_DOWNLOAD_REQUEST, "indices": [0, LONE_SURROGATE]}),
    ),
    # 落單代理字元藏在 3000 層巢狀陣列最裡面：檢查過程不能拋出 RecursionError
    RawBodyCase("落單代理字元藏在 3000 層巢狀陣列裡", NESTED_SURROGATE_BODY_TEXT),
)
# 帶有中文、韓文與 emoji 的網址：😀 直接寫實際的字元（一個字元，不是兩個落單代理字元），
# json.dumps 會把它跳脫成一對代理字元
UNICODE_BLOG_URL = "https://blog.naver.com/user/1?q=中文한글😀"
# 😀 在 body 文字裡的跳脫對：兩個 6 字元的 ASCII 跳脫連在一起，合起來是一個合法字元，不該被拒絕
VALID_PAIR_ESCAPE = "\\ud83d\\ude00"


def job_document_key(job_id: str) -> str:
    """回傳任務文件在 S3 的位置，用來讀出提交後保存的任務"""
    return f"jobs/{job_id}/{job_id}_results.json"


class MalformedRequestBodyTests(unittest.TestCase):
    """照片函式收到格式錯誤的 body 時，回 400（或路徑不存在時回 404），且不碰 S3、不派送 worker、不建立 AWS client

    也確認落單的代理字元一律被拒絕，而合法的代理字元對照常處理。
    """

    def setUp(self):
        """換上 S3、Lambda 與 AWS client 的記憶體替身，之後的請求都經由 Lambda 入口處理"""
        self.backend = install_backend_fakes(self)

    def _send_raw_body(self, body_text: str, *, path: str = PHOTOS_PATH, is_base64: bool = False):
        """把「原始字串」當成 body，以 POST 請求送進 Lambda 入口，回傳後端的回應

        不用 Backend.request，因為它會用 json.dumps 組 body，送不出壞掉的 JSON。
        這裡先用 api_request 組出標準事件，再把 body 換成指定的文字。

        Args:
            body_text: 原樣放進事件 body 欄位的文字
            path: 請求的路徑，預設是圖片擷取端點
            is_base64: 事件的 isBase64Encoded 是否設為 True
        """
        event = api_request({}, path=path)
        event["body"] = body_text
        if is_base64:
            event["isBase64Encoded"] = True
        return self.backend.handle_event(event)

    def _assert_no_aws_activity(self):
        """確認到目前為止，後端沒有碰 S3、沒有派送任何 Lambda 呼叫，也沒有建立任何 AWS client"""
        self.assertEqual(
            self.backend.s3.calls,
            [],
            "格式錯誤的請求不應讀寫任何 S3 物件",
        )
        self.assertEqual(
            self.backend.lambda_client.invocations,
            [],
            "格式錯誤的請求不應派送任何非同步 worker（Event 呼叫）",
        )
        self.assertEqual(
            self.backend.lambda_client.sync_invocations,
            [],
            "格式錯誤的請求不應同步呼叫任何函式（RequestResponse 呼叫）",
        )
        # 處理過程中若臨時建立 AWS client，會被記在 requested_services 裡
        self.assertEqual(
            self.backend.aws.requested_services,
            [],
            "格式錯誤的請求不應建立任何 AWS client",
        )

    def _assert_malformed_body_rejection(self, response):
        """確認回應是「請求內容格式錯誤」的 400，本文能以 UTF-8 嚴格編碼，而且後端完全沒有碰 AWS

        Args:
            response: 後端的回應
        """
        self.assertEqual(response["statusCode"], 400, "格式錯誤的 body 應回 400")
        self.assertEqual(
            response_body(response),
            {"error": MALFORMED_BODY_ERROR},
            "回應只能有固定的錯誤文字，不帶請求裡的任何內容",
        )
        # 回應本文若帶著落單代理字元，Lambda 回傳時會因為無法編碼而出錯，所以本文必須能嚴格編碼成 UTF-8
        try:
            response["body"].encode("utf-8")
        except UnicodeEncodeError as error:
            self.fail(f"回應本文無法以 UTF-8 嚴格編碼：{error}")
        self._assert_no_aws_activity()

    def _assert_lone_surrogate_sent_as_escape(self, body_text: str):
        """確認送出的 body 文字帶的是 6 個 ASCII 字元的 \\ud800 跳脫，而不是落單代理字元本身

        API Gateway 交給函式的就是這種跳脫文字；若測試誤把落單代理字元直接放進事件，
        測試的就不是真實的請求形式。

        Args:
            body_text: 要送進事件 body 欄位的文字
        """
        self.assertIn(LONE_SURROGATE_ESCAPE, body_text, "body 文字應帶有 6 字元的 \\ud800 跳脫")
        self.assertTrue(body_text.isascii(), "body 文字應全是 ASCII，不能直接帶著落單代理字元")

    def _assert_empty_body_is_treated_as_empty_object(self, response):
        """確認空 body 的回應是「缺少 blog_url」的 400，而且沒有寫入 S3、沒有派送任何非同步 worker

        Args:
            response: 後端的回應
        """
        self.assertEqual(response["statusCode"], 400, "空 body 應回 400")
        self.assertEqual(
            response_body(response),
            {"error": MISSING_BLOG_URL_ERROR},
            "空 body 視同空物件，應回缺少 blog_url，不是請求內容格式錯誤",
        )
        self.assertEqual(
            self.backend.s3.written_keys(),
            [],
            "空 body 不應寫入任何 S3 物件",
        )
        self.assertEqual(
            self.backend.lambda_client.invocations,
            [],
            "空 body 不應派送任何非同步 worker",
        )

    # spectra-scenario: backend-api-routes / Reject a body that is not a standard JSON object
    # spectra-scenario: backend-api-routes / Reject a body that is not a standard JSON object / rejected body texts
    def test_non_standard_json_object_bodies_are_rejected_with_400(self):
        """12 種不是標準 JSON 物件的 body，都回 400「請求內容格式錯誤」，且完全不碰 AWS"""
        for case in REJECTED_BODY_CASES:
            with self.subTest(case.description):
                # 每一種 body 都換一組全新的替身，前一種留下的紀錄才不會干擾這一種的斷言
                self.backend = install_backend_fakes(self)

                response = self._send_raw_body(case.body_text, is_base64=case.is_base64)

                self._assert_malformed_body_rejection(response)

    # spectra-scenario: backend-api-routes / Treat an empty body as an empty object
    # spectra-scenario: backend-api-routes / Treat an empty body as an empty object / empty bodies
    def test_empty_body_is_treated_as_empty_object(self):
        """三種空 body 都視同空物件：空字串、事件沒有 body 欄位、body 是 null（Python 的 None），
        都和以前一樣回 400「缺少 blog_url 參數」，不寫 S3、不派送 worker

        文字 null（body 是字串 "null"）是另一種情況，它不是空 body，而是「不是 JSON 物件」，
        由 test_non_standard_json_object_bodies_are_rejected_with_400 負責，回 400 格式錯誤。
        """
        # 第一種：空字串 body，用 _send_raw_body 送出
        with self.subTest("空字串 body"):
            # 每一種 body 都換一組全新的替身，前一種留下的紀錄才不會干擾這一種的斷言
            self.backend = install_backend_fakes(self)

            response = self._send_raw_body("")

            self._assert_empty_body_is_treated_as_empty_object(response)

        # 第二種：事件本身沒有 body 欄位
        with self.subTest("事件沒有 body 欄位"):
            # 每一種 body 都換一組全新的替身，前一種留下的紀錄才不會干擾這一種的斷言
            self.backend = install_backend_fakes(self)
            event = api_request({}, path=PHOTOS_PATH)
            del event["body"]

            response = self.backend.handle_event(event)

            self._assert_empty_body_is_treated_as_empty_object(response)

        # 第三種：事件有 body 欄位，但值是 null（Python 的 None）
        with self.subTest("body 是 null（None）"):
            # 每一種 body 都換一組全新的替身，前一種留下的紀錄才不會干擾這一種的斷言
            self.backend = install_backend_fakes(self)
            event = api_request({}, path=PHOTOS_PATH)
            event["body"] = None

            response = self.backend.handle_event(event)

            self._assert_empty_body_is_treated_as_empty_object(response)

    # spectra-scenario: backend-api-routes / Return 404 for an unknown path without parsing the body
    def test_unknown_path_returns_404_without_parsing_body(self):
        """路徑不存在時，即使 body 是壞的 JSON 也回 404「未知的路徑」，而且不碰 S3"""
        response = self._send_raw_body("{", path=UNKNOWN_PATH)

        self.assertEqual(response["statusCode"], 404, "路由不存在應回 404，不是 400")
        self.assertEqual(
            response_body(response),
            {"error": UNKNOWN_PATH_ERROR},
            "錯誤訊息應是路由器對未知路徑的統一回覆",
        )
        self.assertEqual(
            self.backend.s3.calls,
            [],
            "路徑不存在時不應讀寫任何 S3 物件",
        )

    # spectra-scenario: backend-api-routes / Reject a lone surrogate in each photos action
    # spectra-scenario: backend-api-routes / Reject a lone surrogate in each photos action / rejected request bodies with a lone surrogate
    def test_lone_surrogate_in_each_photos_action_is_rejected_with_400(self):
        """五種 action 的欄位帶落單代理字元（\\ud800 跳脫），都回 400「請求內容格式錯誤」，且完全不碰 AWS"""
        for case in SURROGATE_ACTION_CASES:
            with self.subTest(case.description):
                # 每一種 body 都換一組全新的替身，前一種留下的紀錄才不會干擾這一種的斷言
                self.backend = install_backend_fakes(self)
                self._assert_lone_surrogate_sent_as_escape(case.body_text)

                response = self._send_raw_body(case.body_text)

                self._assert_malformed_body_rejection(response)

    # spectra-scenario: backend-api-routes / Reject a lone surrogate outside the fields the action uses
    # spectra-scenario: backend-api-routes / Reject a lone surrogate outside the fields the action uses / where the lone surrogate sits
    def test_lone_surrogate_outside_action_fields_is_rejected_with_400(self):
        """落單代理字元藏在物件的鍵、陣列元素或 3000 層巢狀陣列裡，都回 400，不寫任務、不派送 worker"""
        # 先確認 JSON 解析器能解析這段 3000 層的 body：解析器若拒絕，入口也會回同樣的 400，
        # 那麼這個案例就只測到解析器的深度上限，測不到「解析成功後，檢查字串的迴圈走得完 3000 層」
        try:
            parsed_nested_body = json.loads(NESTED_SURROGATE_BODY_TEXT)
        except (RecursionError, ValueError) as error:
            self.fail(f"JSON 解析器不接受 3000 層，這個案例就測不到檢查迴圈：{error}")
        self.assertIsInstance(parsed_nested_body, dict, "JSON 解析器不接受 3000 層，這個案例就測不到檢查迴圈")
        for case in SURROGATE_ELSEWHERE_CASES:
            with self.subTest(case.description):
                # 每一種 body 都換一組全新的替身，前一種留下的紀錄才不會干擾這一種的斷言
                self.backend = install_backend_fakes(self)
                self._assert_lone_surrogate_sent_as_escape(case.body_text)

                response = self._send_raw_body(case.body_text)

                self._assert_malformed_body_rejection(response)

    # spectra-scenario: backend-api-routes / Accept text with a valid surrogate pair
    def test_valid_surrogate_pair_is_accepted_and_the_normalized_url_is_stored(self):
        """合法的代理字元對（😀 的跳脫對）照常受理：回 202，任務文件裡存的是提交網址的正規網址，不帶查詢參數"""
        body_text = json.dumps({"action": "download", "blog_url": UNICODE_BLOG_URL})
        # 先確認送出的是 API Gateway 會交出的跳脫形式，而不是直接帶著 😀 字元
        self.assertIn(VALID_PAIR_ESCAPE, body_text, "body 文字應帶有 😀 的跳脫對")

        response = self._send_raw_body(body_text)

        self.assertEqual(response["statusCode"], 202, "合法的代理字元對不應被拒絕")
        body = response_body(response)
        job_id = body["job_id"]
        self.assertIsInstance(job_id, str)
        self.assertNotEqual(job_id, "", "任務編號不應是空字串")
        self.assertEqual(body, {"job_id": job_id, "status": "processing"}, "回應應只有任務編號與處理中的狀態")
        stored_job = self.backend.s3.read_json(job_document_key(job_id))
        self.assertEqual(
            stored_job["blog_url"],
            BLOG_URL,
            "任務文件裡的網址應是正規網址 https://blog.naver.com/user/1，查詢參數（含 😀）不會被保存",
        )


if __name__ == "__main__":
    unittest.main()
