"""任務服務與打包服務拒絕格式錯誤請求內容的 Python 測試：只經由 Lambda 入口驗證 spec backend-api-routes
的需求「API routes reject malformed request bodies」

涵蓋四個情境（請求都直接交給對應的 Lambda 入口，S3 與 Lambda 都是記憶體替身，不會連到真正的 AWS）：
- 不是標準 JSON 物件的 body（殘缺文字、陣列、數字、過深巢狀、base64、NaN／Infinity 等 12 種）：
  每一種都分別送給任務服務的 POST /api/photos（帶有效的 Idempotency-Key）與打包服務的 POST /api/packages，
  任務服務回 400「這次送出的內容無法處理…」，打包服務回 400「請求內容格式錯誤…」，
  而且處理過程中不碰 S3、不派送非同步 worker、不同步呼叫任何函式
- 落單的代理字元（以 JSON 跳脫文字的形式送進來）不論藏在哪裡一律回 400：
  任務服務的 blog_url、打包服務的 job_id、物件的鍵、陣列元素，以及 3000 層巢狀陣列最裡面，
  各自送給 spec 範例表指定的那一條路由，而且回應本文能以 UTF-8 嚴格編碼
- 合法的代理字元對（例如 😀 的跳脫對）通過檢查：打包服務把任務編號原樣交給任務服務的 get_packageable，
  任務不存在，所以回 404「任務不存在」
- 三種空 body（空字串、事件沒有 body 欄位、body 為 null）視同空物件：打包服務回 400「缺少 job_id 參數」，
  不寫 S3、不呼叫任何函式

body 一律以「原始字串」放進事件，不經過 api_request 的 json.dumps，這樣才送得出壞掉的 JSON；
落單的代理字元直接寫成 6 個 ASCII 字元的跳脫文字（一個反斜線、一個 u，再加上四位十六進位數字），
這和 API Gateway 交給函式的形式相同，測試資料裡不會出現真正的代理字元。
"""

import base64
import contextlib
import io
import json
import unittest
from typing import NamedTuple

from flow_fakes import api_request, response_body
from flow_wiring import JOB_SERVICE_FUNCTION_NAME, Entry, install_backend_fakes

from response_builder import CORS_HEADERS

# 任務服務的提交路徑：POST /api/photos，由任務服務的入口回應
PHOTOS_PATH = "/api/photos"
# 打包服務的建立打包路徑：POST /api/packages，由打包服務的入口回應
PACKAGES_PATH = "/api/packages"
# 任務服務提交時帶的 Idempotency-Key：合格的小寫 UUID（版本數字 4、變體數字 8），
# 所以任務服務回 400 一定是因為 body，不會是因為 key 不合格
IDEMPOTENCY_KEY = "00000000-0000-4000-8000-000000000042"
# 要驗證的兩個入口，每個格式錯誤的 body 都依序送給它們
ENTRIES_UNDER_TEST = (Entry.JOB_SERVICE, Entry.PACKAGER)
# 每個入口收到的請求路徑：任務服務收提交，打包服務收建立打包
ROUTE_PATHS = {Entry.JOB_SERVICE: PHOTOS_PATH, Entry.PACKAGER: PACKAGES_PATH}
# 每個入口的白話名稱：subTest 失敗時用它辨認是哪一條路由
ROUTE_LABELS = {
    Entry.JOB_SERVICE: "任務服務 POST /api/photos",
    Entry.PACKAGER: "打包服務 POST /api/packages",
}
# 任務服務收到格式錯誤的 body 時，回應 body 的 error 文字
JOB_SERVICE_MALFORMED_BODY_ERROR = "這次送出的內容無法處理，請重新整理頁面後再試一次。"
# 打包服務收到格式錯誤的 body 時，回應 body 的 error 文字
PACKAGER_MALFORMED_BODY_ERROR = "請求內容格式錯誤，請檢查輸入後再試一次。"
# 每個入口收到格式錯誤的 body 時，回應 body 的 error 文字：兩條路由各有固定的一句，都不帶請求裡的任何文字
MALFORMED_BODY_ERRORS = {
    Entry.JOB_SERVICE: JOB_SERVICE_MALFORMED_BODY_ERROR,
    Entry.PACKAGER: PACKAGER_MALFORMED_BODY_ERROR,
}
# 空 body 視同空物件時，打包服務回應 body 的 error 文字：沒有 job_id，不是請求內容格式錯誤
MISSING_JOB_ID_ERROR = "缺少 job_id 參數"
# 任務不存在時，打包服務回應 body 的 error 文字
JOB_NOT_FOUND_ERROR = "任務不存在"
# 巢狀陣列的層數：遠超過 JSON 解析器願意接受的深度
NESTING_DEPTH = 10000
# 過深的 body：{"x": 後面接 NESTING_DEPTH 個 [，再接 NESTING_DEPTH 個 ]，最後接 }
DEEPLY_NESTED_BODY_TEXT = '{"x": ' + "[" * NESTING_DEPTH + "]" * NESTING_DEPTH + "}"
# 一個合法的 JSON 物件：只用來產生下面的 base64 文字
JOB_ID_BODY_TEXT = '{"job_id": "abc"}'
# 上面那段合法 JSON 的 base64 文字：事件標成 base64 時，後端也不會解碼，這段文字本身不是 JSON
BASE64_BODY_TEXT = base64.b64encode(JOB_ID_BODY_TEXT.encode("utf-8")).decode("ascii")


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
    RawBodyCase("indices 含 NaN", '{"job_id": "abc", "indices": [NaN]}'),
    # indices 裡有 Infinity：標準 JSON 沒有這個常數
    RawBodyCase("indices 含 Infinity", '{"job_id": "abc", "indices": [Infinity]}'),
    # indices 裡有 -Infinity：標準 JSON 沒有這個常數
    RawBodyCase("indices 含 -Infinity", '{"job_id": "abc", "indices": [-Infinity]}'),
    # indices 裡有 1e400：數值太大，解析後會變成無限大
    RawBodyCase("indices 含 1e400（溢位成無限大）", '{"job_id": "abc", "indices": [1e400]}'),
    # indices 以外的欄位也有 NaN：檢查不能只看 indices
    RawBodyCase("blog_url 是 NaN", '{"blog_url": NaN}'),
)

# 落單的代理字元在 body 文字裡的樣子：反斜線加 ud800，共 6 個 ASCII 字元（Python 字面值要寫成兩條反斜線），
# 這是 API Gateway 交給函式的形式，不是真正的代理字元
LONE_SURROGATE_ESCAPE = "\\ud800"
# 只含一個落單代理字元的 JSON 字串（含前後的引號）：下面各種 body 文字用它拼出落單代理字元出現的位置
QUOTED_LONE_SURROGATE = '"' + LONE_SURROGATE_ESCAPE + '"'
# 3000 層巢狀陣列的層數：JSON 解析器還撐得住，但逐層遞迴檢查的寫法會爆出 RecursionError
SURROGATE_NESTING_DEPTH = 3000
# 落單代理字元藏在 3000 層巢狀陣列裡的 body 文字：直接用字串組出，不經過 json.dumps，
# 陣列最裡面是帶引號的落單代理字元跳脫文字；「extra」是打包用不到的欄位
NESTED_SURROGATE_BODY_TEXT = (
    '{"job_id": "abc", "extra": '
    + "[" * SURROGATE_NESTING_DEPTH
    + QUOTED_LONE_SURROGATE
    + "]" * SURROGATE_NESTING_DEPTH
    + "}"
)


class SurrogateCase(NamedTuple):
    """一種該被拒絕的落單代理字元 body：白話說明、要送的入口，以及 body 文字"""

    # 這種 body 的白話說明：subTest 失敗時用它辨認是哪一種
    description: str
    # 要送的入口：spec 範例表的每一列都指定了路由，只送那一條
    entry: Entry
    # 原樣放進事件 body 欄位的文字，不經過 json.dumps，裡面帶 6 個字元的 ud800 跳脫
    body_text: str


# 該被拒絕的五種落單代理字元，對應 spec 範例表「where the lone surrogate sits」的每一列
LONE_SURROGATE_CASES = (
    # 任務服務讀的欄位：blog_url 本身是落單代理字元
    SurrogateCase(
        "任務服務的 blog_url 是落單代理字元",
        Entry.JOB_SERVICE,
        '{"blog_url": ' + QUOTED_LONE_SURROGATE + "}",
    ),
    # 打包服務讀的欄位：job_id 本身是落單代理字元
    SurrogateCase(
        "打包服務的 job_id 是落單代理字元",
        Entry.PACKAGER,
        '{"job_id": ' + QUOTED_LONE_SURROGATE + "}",
    ),
    # 物件的鍵是落單代理字元，值是 1：檢查不能只看值
    SurrogateCase(
        "物件的鍵是落單代理字元",
        Entry.PACKAGER,
        '{"job_id": "abc", ' + QUOTED_LONE_SURROGATE + ": 1}",
    ),
    # indices 陣列的第二個元素是落單代理字元：檢查不能只看物件的值
    SurrogateCase(
        "陣列元素是落單代理字元",
        Entry.PACKAGER,
        '{"job_id": "abc", "indices": [0, ' + QUOTED_LONE_SURROGATE + "]}",
    ),
    # 落單代理字元藏在 3000 層巢狀陣列最裡面：檢查過程不能拋出 RecursionError
    SurrogateCase("落單代理字元藏在 3000 層巢狀陣列裡", Entry.PACKAGER, NESTED_SURROGATE_BODY_TEXT),
)

# 解析後的任務編號：中文、韓文與 emoji，😀 直接寫實際的字元（一個合法字元，不是兩個落單代理字元）
UNICODE_JOB_ID = "中文한글😀"
# 😀 在 body 文字裡的跳脫對：兩個 6 字元的 ASCII 跳脫連在一起，合起來是一個合法字元，不該被拒絕
VALID_PAIR_ESCAPE = "\\ud83d\\ude00"
# 帶有合法代理字元對的 body 文字：中文與韓文直接寫，😀 寫成跳脫對，和 spec 情境送給打包服務的請求內容相同
VALID_PAIR_BODY_TEXT = '{"job_id": "中文한글' + VALID_PAIR_ESCAPE + '"}'
# 打包服務請任務服務取得可打包任務時，同步呼叫的請求內容裡的操作名稱
GET_PACKAGEABLE_OPERATION = "get_packageable"


def raw_body_event(entry: Entry, body_text: str | None, *, is_base64: bool = False) -> dict:
    """組出送給指定入口的 POST 事件：body 是「原始字串」，不經過 json.dumps

    不直接用 api_request 的 body 參數，因為它會用 json.dumps 組 body，送不出壞掉的 JSON。
    這裡先用 api_request 組出標準事件，再把 body 換成指定的文字。
    送給任務服務的事件另外帶有效的 Idempotency-Key 標頭；送給打包服務的事件沒有標頭。

    Args:
        entry: 要送的入口，只能是任務服務或打包服務
        body_text: 原樣放進事件 body 欄位的文字；None 代表事件的 body 欄位是 null
        is_base64: 事件的 isBase64Encoded 是否設為 True

    Returns:
        符合 API Gateway v2 格式的事件 dict
    """
    headers = {"Idempotency-Key": IDEMPOTENCY_KEY} if entry is Entry.JOB_SERVICE else None
    event = api_request({}, path=ROUTE_PATHS[entry], method="POST", headers=headers)
    event["body"] = body_text
    event["isBase64Encoded"] = is_base64
    return event


class MalformedRequestBodyTests(unittest.TestCase):
    """任務服務與打包服務收到格式錯誤的 body 時，回 400，且不碰 S3、不派送 worker、不呼叫其他函式

    也確認落單的代理字元不論藏在哪裡都被拒絕，合法的代理字元對照常處理，空 body 視同空物件。
    """

    def setUp(self):
        """換上 S3、Lambda 與 AWS client 的記憶體替身，之後的請求都經由 Lambda 入口處理"""
        self.backend = install_backend_fakes(self)

    def _send(self, entry: Entry, event: dict) -> dict:
        """把事件交給指定的 Lambda 入口，回傳回應

        入口處理請求時會印出紀錄到標準輸出（例如任務服務的 submit_rejected），這裡先吃掉，不讓測試報告被洗版。

        Args:
            entry: 要呼叫的入口
            event: 要交給入口的事件
        """
        with contextlib.redirect_stdout(io.StringIO()):
            return self.backend.handle_event_at(entry, event)

    def _assert_no_aws_activity(self):
        """確認到目前為止，後端沒有碰 S3、沒有派送任何非同步 Lambda 呼叫、沒有同步呼叫任何函式，也沒有建立任何 AWS client"""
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

    def _assert_malformed_body_rejection(self, entry: Entry, response: dict):
        """確認回應是這條路由「請求內容格式錯誤」的 400，本文能以 UTF-8 嚴格編碼，而且後端完全沒有碰 AWS

        Args:
            entry: 送出請求的入口，決定預期的 error 文字
            response: 後端的回應
        """
        self.assertEqual(response["statusCode"], 400, "格式錯誤的 body 應回 400")
        self.assertEqual(
            response_body(response),
            {"error": MALFORMED_BODY_ERRORS[entry]},
            "回應只能有這條路由固定的錯誤文字，不帶請求裡的任何內容",
        )
        self.assertEqual(
            response["headers"],
            dict(CORS_HEADERS),
            "回應的標頭只能是 build_response 加在每個 API 回應的那幾個",
        )
        # 回應本文若帶著落單代理字元，Lambda 回傳時會因為無法編碼而出錯，所以本文必須能嚴格編碼成 UTF-8
        try:
            response["body"].encode("utf-8")
        except UnicodeEncodeError as error:
            self.fail(f"回應本文無法以 UTF-8 嚴格編碼：{error}")
        self._assert_no_aws_activity()

    def _assert_lone_surrogate_sent_as_escape(self, body_text: str):
        """確認送出的 body 文字帶的是 6 個 ASCII 字元的 ud800 跳脫（\\ud800），而不是落單代理字元本身

        API Gateway 交給函式的就是這種跳脫文字；若測試誤把落單代理字元直接放進事件，
        測試的就不是真實的請求形式。

        Args:
            body_text: 要送進事件 body 欄位的文字
        """
        self.assertIn(LONE_SURROGATE_ESCAPE, body_text, "body 文字應帶有 6 字元的 \\ud800 跳脫")
        self.assertTrue(body_text.isascii(), "body 文字應全是 ASCII，不能直接帶著落單代理字元")

    def _assert_empty_body_is_treated_as_empty_object(self, response: dict):
        """確認空 body 的回應是「缺少 job_id」的 400，而且沒有寫入 S3、沒有呼叫任何函式

        Args:
            response: 打包服務的回應
        """
        self.assertEqual(response["statusCode"], 400, "空 body 應回 400")
        self.assertEqual(
            response_body(response),
            {"error": MISSING_JOB_ID_ERROR},
            "空 body 視同空物件，應回缺少 job_id，不是請求內容格式錯誤",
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
        self.assertEqual(
            self.backend.lambda_client.sync_invocations,
            [],
            "空 body 不應同步呼叫任何函式",
        )

    # spectra-scenario: backend-api-routes / Reject a body that is not a standard JSON object
    # spectra-scenario: backend-api-routes / Reject a body that is not a standard JSON object / rejected body texts
    def test_non_standard_json_object_bodies_are_rejected_with_400_by_both_routes(self):
        """12 種不是標準 JSON 物件的 body，分別送給任務服務與打包服務，都回各自固定的 400，且完全不碰 AWS"""
        for case in REJECTED_BODY_CASES:
            for entry in ENTRIES_UNDER_TEST:
                with self.subTest(f"{case.description}／{ROUTE_LABELS[entry]}"):
                    # 每一次請求都換一組全新的替身，前一次留下的紀錄才不會干擾這一次的斷言
                    self.backend = install_backend_fakes(self)
                    event = raw_body_event(entry, case.body_text, is_base64=case.is_base64)

                    response = self._send(entry, event)

                    self._assert_malformed_body_rejection(entry, response)

    # spectra-scenario: backend-api-routes / Reject a lone surrogate anywhere in the body
    # spectra-scenario: backend-api-routes / Reject a lone surrogate anywhere in the body / where the lone surrogate sits
    def test_lone_surrogate_anywhere_in_the_body_is_rejected_with_400(self):
        """五種落單代理字元（ud800 跳脫）的位置，各自送給 spec 指定的路由，都回 400，不寫任何東西、不呼叫任何函式"""
        for case in LONE_SURROGATE_CASES:
            with self.subTest(case.description):
                # 每一次請求都換一組全新的替身，前一次留下的紀錄才不會干擾這一次的斷言
                self.backend = install_backend_fakes(self)
                self._assert_lone_surrogate_sent_as_escape(case.body_text)
                # 先確認 JSON 解析器能解析這段 body：解析器若拒絕，入口也會回同樣的 400，
                # 那麼這個案例就只測到解析器的限制（例如 3000 層巢狀），測不到「解析成功後，檢查字串的迴圈走得完」
                try:
                    parsed_body = json.loads(case.body_text)
                except (RecursionError, ValueError) as error:
                    self.fail(f"JSON 解析器不接受這段 body，這個案例就測不到落單代理字元的檢查：{error}")
                self.assertIsInstance(parsed_body, dict, "JSON 解析器不接受這段 body，這個案例就測不到檢查迴圈")
                event = raw_body_event(case.entry, case.body_text)

                response = self._send(case.entry, event)

                self._assert_malformed_body_rejection(case.entry, response)

    # spectra-scenario: backend-api-routes / Accept text with a valid surrogate pair
    def test_valid_surrogate_pair_passes_the_check_and_reaches_the_job_service(self):
        """合法的代理字元對（😀 的跳脫對）通過檢查：任務服務收到 get_packageable，任務不存在，回 404「任務不存在」"""
        # 先確認送出的是 API Gateway 會交出的跳脫形式，而不是直接帶著 😀 字元
        self.assertIn(VALID_PAIR_ESCAPE, VALID_PAIR_BODY_TEXT, "body 文字應帶有 😀 的跳脫對")
        self.assertNotIn("😀", VALID_PAIR_BODY_TEXT, "body 文字不應直接帶著 😀 字元")
        event = raw_body_event(Entry.PACKAGER, VALID_PAIR_BODY_TEXT)

        response = self._send(Entry.PACKAGER, event)

        self.assertEqual(response["statusCode"], 404, "合法的代理字元對不應被拒絕，任務不存在才回 404")
        self.assertEqual(
            response_body(response),
            {"error": JOB_NOT_FOUND_ERROR},
            "回應應是任務不存在，不是請求內容格式錯誤",
        )
        # 打包服務通過檢查後，只同步呼叫任務服務一次，任務編號是解析後的 😀 字元，不是跳脫文字
        sync_invocations = self.backend.lambda_client.sync_invocations
        self.assertEqual(
            [invocation.function_name for invocation in sync_invocations],
            [JOB_SERVICE_FUNCTION_NAME],
            "打包服務應只同步呼叫任務服務一次",
        )
        self.assertEqual(
            sync_invocations[0].payload,
            {"op": GET_PACKAGEABLE_OPERATION, "job_id": UNICODE_JOB_ID},
            "任務服務應收到 get_packageable，任務編號是中文、韓文與 😀",
        )
        # 任務不存在，所以沒有建立任何打包，也沒有派送 worker
        self.assertEqual(self.backend.s3.written_keys(), [], "任務不存在時不應寫入任何 S3 物件")
        self.assertEqual(self.backend.lambda_client.invocations, [], "任務不存在時不應派送任何非同步 worker")

    # spectra-scenario: backend-api-routes / Treat an empty body as an empty object
    # spectra-scenario: backend-api-routes / Treat an empty body as an empty object / empty bodies
    def test_empty_body_is_treated_as_empty_object(self):
        """三種空 body 都視同空物件：空字串、事件沒有 body 欄位、body 是 null（Python 的 None），
        打包服務都回 400「缺少 job_id 參數」，不寫 S3、不呼叫任何函式

        文字 null（body 是字串 "null"）是另一種情況，它不是空 body，而是「不是 JSON 物件」，
        由 test_non_standard_json_object_bodies_are_rejected_with_400_by_both_routes 負責，回 400 格式錯誤。
        """
        # 第一種：空字串 body
        with self.subTest("空字串 body"):
            # 每一種 body 都換一組全新的替身，前一種留下的紀錄才不會干擾這一種的斷言
            self.backend = install_backend_fakes(self)
            event = raw_body_event(Entry.PACKAGER, "")

            response = self._send(Entry.PACKAGER, event)

            self._assert_empty_body_is_treated_as_empty_object(response)

        # 第二種：事件本身沒有 body 欄位
        with self.subTest("事件沒有 body 欄位"):
            self.backend = install_backend_fakes(self)
            event = raw_body_event(Entry.PACKAGER, "")
            del event["body"]

            response = self._send(Entry.PACKAGER, event)

            self._assert_empty_body_is_treated_as_empty_object(response)

        # 第三種：事件有 body 欄位，但值是 null（Python 的 None）
        with self.subTest("body 是 null（None）"):
            self.backend = install_backend_fakes(self)
            event = raw_body_event(Entry.PACKAGER, None)

            response = self._send(Entry.PACKAGER, event)

            self._assert_empty_body_is_treated_as_empty_object(response)


if __name__ == "__main__":
    unittest.main()
