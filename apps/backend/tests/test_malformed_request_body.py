"""任務服務與打包服務拒絕格式錯誤請求內容的 Python 測試：只經由 Lambda 入口驗證 spec backend-api-routes
的需求「API routes reject malformed request bodies」

涵蓋五個情境（請求都直接交給對應的 Lambda 入口，S3 與 Lambda 都是記憶體替身，不會連到真正的 AWS）：
- 不是標準 JSON 物件的 body（殘缺文字、陣列、數字、過深巢狀、base64、NaN／Infinity、寫到一半的數字等 13 種）：
  每一種都分別送給任務服務的 POST /api/photos（帶有效的 Idempotency-Key）與打包服務的 POST /api/packages，
  任務服務回 400「這次送出的內容無法處理…（錯誤代碼：N）」，N 依範例表每一列各自的代碼；
  打包服務回 400「請求內容格式錯誤…」，不帶代碼；
  而且處理過程中不碰 S3、不派送非同步 worker、不同步呼叫任何函式
- 重複的成員名稱只有任務服務的路由拒絕（回 2014）：打包服務照舊接受，以最後一個為準
- 落單的代理字元（以 JSON 跳脫文字的形式送進來）不論藏在哪裡一律回 400（任務服務的訊息帶 2017）：
  任務服務的 blog_url、打包服務的 job_id、物件的鍵、陣列元素，以及 3000 層巢狀陣列最裡面，
  各自送給 spec 範例表指定的那一條路由，而且回應本文能以 UTF-8 嚴格編碼
- 合法的代理字元對（例如 😀 的跳脫對）通過檢查：打包服務把任務編號原樣交給任務服務的 get_packageable，
  任務不存在，所以回 404「任務不存在」
- 三種空 body（空字串、事件沒有 body 欄位、body 為 null）視同空物件：打包服務回 400「缺少 job_id 參數」，
  不寫 S3、不呼叫任何函式

body 一律以「原始字串」放進事件，不經過 api_request 的 json.dumps，這樣才送得出壞掉的 JSON；
落單的代理字元直接寫成 6 個 ASCII 字元的跳脫文字（一個反斜線、一個 u，再加上四位十六進位數字），
這和 API Gateway 交給函式的形式相同，測試資料裡不會出現真正的代理字元。

檔案最後的 InspectRequestBodyTests 另外直接呼叫 request_body.inspect_request_body 與 read_request_body（不經過 Lambda 入口），
驗證 spec 的情境「Report the reason a body cannot be used」：不合格的本文會得到哪一種原因、判斷的先後順序、
兩個選項（拒絕重複的成員名稱、數字讀成精確的十進位數）各自的效果，以及 read_request_body 的結果和以前相同。
"""

import base64
import contextlib
import decimal
import io
import json
import sys
import unittest
from typing import NamedTuple

from flow_fakes import api_request, response_body
from flow_wiring import JOB_SERVICE_FUNCTION_NAME, Entry, install_backend_fakes

from request_body import RequestBodyInspection, RequestBodyProblem, inspect_request_body, read_request_body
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
# 任務服務收到格式錯誤的 body 時，回應 body 的 error 文字（還沒有接上錯誤代碼）：回應時在後面接「（錯誤代碼：N）」
JOB_SERVICE_MALFORMED_BODY_MESSAGE = "這次送出的內容無法處理，請重新整理頁面後再試一次。"
# 打包服務收到格式錯誤的 body 時，回應 body 的 error 文字：沒有錯誤代碼
PACKAGER_MALFORMED_BODY_ERROR = "請求內容格式錯誤，請檢查輸入後再試一次。"
# 重複的成員名稱情境（spec 的「Reject repeated member names only where the route asks for it」）用的文章網址
REPEATED_ARTICLE_URL = "https://blog.naver.com/user/12345"
# 任務服務的本文：blog_url 寫了兩次，值相同；任務服務的路由拒絕重複的名稱，不論值是否相同
REPEATED_BLOG_URL_BODY_TEXT = f'{{"blog_url": "{REPEATED_ARTICLE_URL}", "blog_url": "{REPEATED_ARTICLE_URL}"}}'
# 打包服務的本文：job_id 寫了兩次，值不同；打包服務照舊接受，以最後一個為準
REPEATED_JOB_ID_BODY_TEXT = '{"job_id": "first", "job_id": "second"}'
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
    """一種該被拒絕的原始 body：白話說明、body 文字、任務服務回的錯誤代碼，以及事件是否標成 base64"""

    # 這種 body 的白話說明：subTest 失敗時用它辨認是哪一種
    description: str
    # 原樣放進事件 body 欄位的文字，不經過 json.dumps
    body_text: str
    # 任務服務收到這種 body 時回的錯誤代碼，依 spec 範例表「rejected body texts」的「Job service code」欄；
    # 打包服務的訊息不帶代碼，所以這個欄位只給任務服務用
    job_service_error_code: int
    # 事件的 isBase64Encoded 是否設為 True
    is_base64: bool = False


# 該被拒絕的 13 種 body，對應 spec 範例表「rejected body texts」的每一列，每一列帶任務服務的錯誤代碼
REJECTED_BODY_CASES = (
    # 缺了結尾的殘缺 JSON：不是合法 JSON（2011）
    RawBodyCase("不是合法 JSON 的殘缺文字", "{", 2011),
    # 合法 JSON，但是陣列不是物件（2013）
    RawBodyCase("JSON 陣列，不是物件", "[]", 2013),
    # 合法 JSON，但是字串不是物件（2013）
    RawBodyCase("JSON 字串，不是物件", '"abc"', 2013),
    # 合法 JSON，但是數字不是物件（2013）
    RawBodyCase("JSON 數字，不是物件", "1", 2013),
    # 合法 JSON，但是 null 不是物件（2013）
    RawBodyCase("JSON null，不是物件", "null", 2013),
    # 巢狀深度超過 JSON 解析器能接受的上限：任務服務在解析之前就先因為 20007 位元組超過 16384 而拒絕（2002）
    RawBodyCase("巢狀深度超過解析器上限", DEEPLY_NESTED_BODY_TEXT, 2002),
    # base64 文字：就算事件標成 base64，後端也不解碼，文字本身不是 JSON；任務服務一律拒絕標成 base64 的本文（2003）
    RawBodyCase("事件標成 base64 的文字", BASE64_BODY_TEXT, 2003, is_base64=True),
    # indices 裡有 NaN：標準 JSON 沒有這個常數（2011）
    RawBodyCase("indices 含 NaN", '{"job_id": "abc", "indices": [NaN]}', 2011),
    # indices 裡有 Infinity：標準 JSON 沒有這個常數（2011）
    RawBodyCase("indices 含 Infinity", '{"job_id": "abc", "indices": [Infinity]}', 2011),
    # indices 裡有 -Infinity：標準 JSON 沒有這個常數（2011）
    RawBodyCase("indices 含 -Infinity", '{"job_id": "abc", "indices": [-Infinity]}', 2011),
    # indices 裡有 1e400：打包服務讀成無限大而拒絕；任務服務把它讀成精確的十進位數，本文合格，改因為有 blog_url 以外的成員而拒絕（2015）
    RawBodyCase("indices 含 1e400（溢位成無限大）", '{"job_id": "abc", "indices": [1e400]}', 2015),
    # indices 以外的欄位也有 NaN：檢查不能只看 indices（2011）
    RawBodyCase("blog_url 是 NaN", '{"blog_url": NaN}', 2011),
    # 頂層數字寫到小數點就結束：兩條路由都當成不是合法 JSON（2011）
    RawBodyCase("頂層數字在小數點後面被截斷", "1.", 2011),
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

# 任務服務收到空的本文（空字串、沒有 body 欄位、null）時回的錯誤代碼
EMPTY_BODY_ERROR_CODE = 2001
# 任務服務收到重複的成員名稱時回的錯誤代碼：同一個物件裡有重複的成員名稱
REPEATED_MEMBER_NAME_ERROR_CODE = 2014
# 任務服務收到落單代理字元（跳脫文字）時回的錯誤代碼：無法以 UTF-8 表示的文字；打包服務的訊息不帶代碼，這個值對它沒有作用
LONE_SURROGATE_ERROR_CODE = 2017
# 解析後的任務編號：中文、韓文與 emoji，😀 直接寫實際的字元（一個合法字元，不是兩個落單代理字元）
UNICODE_JOB_ID = "中文한글😀"
# 😀 在 body 文字裡的跳脫對：兩個 6 字元的 ASCII 跳脫連在一起，合起來是一個合法字元，不該被拒絕
VALID_PAIR_ESCAPE = "\\ud83d\\ude00"
# 帶有合法代理字元對的 body 文字：中文與韓文直接寫，😀 寫成跳脫對，和 spec 情境送給打包服務的請求內容相同
VALID_PAIR_BODY_TEXT = '{"job_id": "中文한글' + VALID_PAIR_ESCAPE + '"}'
# 打包服務請任務服務取得可打包任務時，同步呼叫的請求內容裡的操作名稱
GET_PACKAGEABLE_OPERATION = "get_packageable"


def malformed_body_error(entry: Entry, job_service_error_code: int | None) -> str:
    """組出指定入口收到格式錯誤的 body 時，回應 body 的 error 文字

    任務服務的訊息是固定的說明加上「（錯誤代碼：N）」，打包服務的訊息固定，不帶代碼。

    Args:
        entry: 送出請求的入口，只能是任務服務或打包服務
        job_service_error_code: 任務服務預期回的錯誤代碼；入口是打包服務時不使用，可以是 None
    """
    if entry is Entry.PACKAGER:
        return PACKAGER_MALFORMED_BODY_ERROR
    assert job_service_error_code is not None, "任務服務的拒絕一定要指定預期的錯誤代碼"
    return f"{JOB_SERVICE_MALFORMED_BODY_MESSAGE}（錯誤代碼：{job_service_error_code}）"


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

    Raises:
        ValueError: entry 不是任務服務或打包服務的 Entry 成員
    """
    # 名稱文字（例如 "job_service"）和 Entry 成員相等，卻不是同一個物件，會讓下面的 is 判斷悄悄少帶標頭，所以也擋下
    if not isinstance(entry, Entry) or entry not in ROUTE_PATHS:
        raise ValueError(f"raw_body_event 只能組任務服務或打包服務的請求，收到的是 {entry!r}")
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

    def _assert_malformed_body_rejection(self, entry: Entry, response: dict, job_service_error_code: int | None = None):
        """確認回應是這條路由「請求內容格式錯誤」的 400，本文能以 UTF-8 嚴格編碼，而且後端完全沒有碰 AWS

        Args:
            entry: 送出請求的入口，決定預期的 error 文字
            response: 後端的回應
            job_service_error_code: 入口是任務服務時，預期接在訊息後面的錯誤代碼；入口是打包服務時不使用
        """
        self.assertEqual(response["statusCode"], 400, "格式錯誤的 body 應回 400")
        self.assertEqual(
            response_body(response),
            {"error": malformed_body_error(entry, job_service_error_code)},
            "回應只能有這條路由固定的錯誤文字（任務服務另外接上錯誤代碼），不帶請求裡的任何內容",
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
        """13 種不是標準 JSON 物件的 body，分別送給任務服務與打包服務，都回各自固定的 400
        （任務服務的訊息帶範例表那一列的錯誤代碼，打包服務的訊息不帶），且完全不碰 AWS
        """
        for case in REJECTED_BODY_CASES:
            for entry in ENTRIES_UNDER_TEST:
                with self.subTest(f"{case.description}／{ROUTE_LABELS[entry]}"):
                    # 每一次請求都換一組全新的替身，前一次留下的紀錄才不會干擾這一次的斷言
                    self.backend = install_backend_fakes(self)
                    event = raw_body_event(entry, case.body_text, is_base64=case.is_base64)

                    response = self._send(entry, event)

                    self._assert_malformed_body_rejection(entry, response, case.job_service_error_code)

    # spectra-scenario: backend-api-routes / Reject a lone surrogate anywhere in the body
    # spectra-scenario: backend-api-routes / Reject a lone surrogate anywhere in the body / where the lone surrogate sits
    def test_lone_surrogate_anywhere_in_the_body_is_rejected_with_400(self):
        """五種落單代理字元（ud800 跳脫）的位置，各自送給 spec 指定的路由，都回 400，不寫任何東西、不呼叫任何函式；
        任務服務的訊息帶 2017
        """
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

                self._assert_malformed_body_rejection(case.entry, response, LONE_SURROGATE_ERROR_CODE)

    # spectra-scenario: backend-api-routes / Reject repeated member names only where the route asks for it
    def test_repeated_member_names_are_rejected_only_by_the_job_service_route(self):
        """同一個本文裡重複的成員名稱：任務服務的路由回 400 與 2014、不呼叫任何函式；
        打包服務的路由照舊接受，以最後一個為準（向任務服務取得 job_id 是 second 的可打包任務，任務不存在回 404）
        """
        # 任務服務：blog_url 寫了兩次（值相同），仍然拒絕；不碰 S3、不派送、不同步呼叫任何函式
        job_service_event = raw_body_event(Entry.JOB_SERVICE, REPEATED_BLOG_URL_BODY_TEXT)

        job_service_response = self._send(Entry.JOB_SERVICE, job_service_event)

        self._assert_malformed_body_rejection(Entry.JOB_SERVICE, job_service_response, REPEATED_MEMBER_NAME_ERROR_CODE)

        # 打包服務：job_id 寫了兩次（值不同），以最後一個 second 為準，向任務服務查 second，任務不存在
        packager_event = raw_body_event(Entry.PACKAGER, REPEATED_JOB_ID_BODY_TEXT)

        packager_response = self._send(Entry.PACKAGER, packager_event)

        self.assertEqual(packager_response["statusCode"], 404, "打包服務不拒絕重複的名稱，任務不存在才回 404")
        self.assertEqual(
            response_body(packager_response),
            {"error": JOB_NOT_FOUND_ERROR},
            "回應應是任務不存在，不是請求內容格式錯誤",
        )
        sync_invocations = self.backend.lambda_client.sync_invocations
        self.assertEqual(
            [invocation.function_name for invocation in sync_invocations],
            [JOB_SERVICE_FUNCTION_NAME],
            "任務服務的路由沒有呼叫任何函式，所以同步呼叫只有打包服務向任務服務的那一次",
        )
        self.assertEqual(
            sync_invocations[0].payload,
            {"op": GET_PACKAGEABLE_OPERATION, "job_id": "second"},
            "打包服務應向任務服務取得 second 的可打包任務，不是 first",
        )
        self.assertEqual(self.backend.s3.written_keys(), [], "任務不存在時不應寫入任何 S3 物件")
        self.assertEqual(self.backend.lambda_client.invocations, [], "任務不存在時不應派送任何非同步 worker")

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

    def test_empty_body_is_rejected_by_the_job_service_with_its_error_code(self):
        """三種空 body 送給任務服務的 POST /api/photos：都回 400 與錯誤代碼 2001（本文是空的），不碰 S3、不呼叫任何函式

        任務服務不把空 body 當成空物件，和打包服務不同。規則在 spec photo-jobs，不屬於上面那個情境，所以不標 spectra-scenario。
        """
        event_without_body = raw_body_event(Entry.JOB_SERVICE, "")
        del event_without_body["body"]
        cases = (
            ("空字串 body", raw_body_event(Entry.JOB_SERVICE, "")),
            ("事件沒有 body 欄位", event_without_body),
            ("body 是 null（None）", raw_body_event(Entry.JOB_SERVICE, None)),
        )
        for description, event in cases:
            with self.subTest(description):
                self.backend = install_backend_fakes(self)

                response = self._send(Entry.JOB_SERVICE, event)

                self._assert_malformed_body_rejection(Entry.JOB_SERVICE, response, EMPTY_BODY_ERROR_CODE)


class RawBodyEventTests(unittest.TestCase):
    """組事件的輔助函式 raw_body_event 只接受任務服務與打包服務的入口"""

    def test_raw_body_event_rejects_other_entries(self):
        """照片函式的入口、名稱文字都直接拋出 ValueError，不會組出少了標頭的事件"""
        for entry in (Entry.PHOTO, "job_service"):
            with self.subTest(entry=repr(entry)), self.assertRaises(ValueError):
                raw_body_event(entry, "{}")


# 換頁字元 U+000C：不是 JSON 空白，放在本文開頭是「不是合法 JSON」，放在第一個值後面是「多餘的資料」。
# 下面幾個特殊字元都用 chr 產生，不直接寫進原始碼，編輯時才不會被誤轉成別的字元
FORM_FEED = chr(0x000C)
# 垂直 tab U+000B：不是 JSON 空白，Python 的 str.strip 卻會把它當成空白略過
VERTICAL_TAB = chr(0x000B)
# 不換行空格 U+00A0：不是 JSON 空白，Python 的 str.strip 卻會把它當成空白略過
NO_BREAK_SPACE = chr(0x00A0)
# 全形空格 U+3000：不是 JSON 空白，Python 的 str.strip 卻會把它當成空白略過
IDEOGRAPHIC_SPACE = chr(0x3000)
# 落單的高位代理字元 U+D800 本身（不是 6 個字元的跳脫文字）：只用在手動組出的事件，事件的 body 本身就是 dict 的情況
LONE_SURROGATE_CHARACTER = chr(0xD800)
# JSON 只認這四個空白：空格、tab、換行、歸位字元
JSON_WHITESPACE_CHARACTERS = (" ", "\t", "\n", "\r")
# 不是 JSON 空白的字元：放在本文開頭或結尾都不會被略過
NOT_JSON_WHITESPACE_CHARACTERS = (VERTICAL_TAB, FORM_FEED, NO_BREAK_SPACE, IDEOGRAPHIC_SPACE)
# 一個放得下的合法物件文字：測試空白與選項時，用它當成合格的本文
VALID_OBJECT_BODY_TEXT = '{"a": 1}'
# 指數大到 decimal.Decimal 也放不下的數字文字：正的與負的各一個
UNREPRESENTABLE_NUMBER_TEXTS = ("1e9999999999999999999", "-1e-9999999999999999999")


class ReasonCase(NamedTuple):
    """spec 範例表「reasons by body text」的一列：本文文字、兩個選項都開啟時的原因，以及不開選項時 read_request_body 的結果"""

    # 這一列的白話說明：subTest 失敗時用它辨認是哪一列
    description: str
    # 原樣放進事件 body 欄位的文字
    body_text: str
    # 開啟拒絕重複的成員名稱與數字讀成十進位數時，inspect_request_body 回報的原因；None 代表本文合格，沒有原因
    expected_problem: RequestBodyProblem | None
    # read_request_body 的結果：dict 代表本文能用，None 代表不能用（spec 說「nothing」）
    expected_read_body: dict | None


# spec 範例表「reasons by body text」的 14 列，順序與表相同
REASON_CASES = (
    # 缺了結尾的殘缺 JSON
    ReasonCase("第一個值不是合法 JSON", "{", RequestBodyProblem.NOT_JSON, None),
    # 第一個值是完整的物件，後面接了別的文字
    ReasonCase("第一個值後面還有多餘的資料", '{"a": 1} x', RequestBodyProblem.TRAILING_DATA, None),
    # 值是 6 個字元的 ud800 跳脫
    ReasonCase(
        "字串含落單代理字元",
        '{"a": ' + QUOTED_LONE_SURROGATE + "}",
        RequestBodyProblem.TEXT_NOT_ENCODABLE,
        None,
    ),
    # 合法 JSON，但是陣列
    ReasonCase("最外層不是物件", "[]", RequestBodyProblem.NOT_OBJECT, None),
    # 同一個物件名稱重複：不開選項時保留後面的值
    ReasonCase("成員名稱重複", '{"a": 1, "a": 2}', RequestBodyProblem.MEMBER_NAME_REPEATED, {"a": 2}),
    # 重複發生在巢狀的物件裡：不開選項時，巢狀物件也保留後面的值
    ReasonCase(
        "巢狀物件裡的成員名稱重複",
        '{"x": {"a": 1, "a": 2}}',
        RequestBodyProblem.MEMBER_NAME_REPEATED,
        {"x": {"a": 2}},
    ),
    # 被後面蓋掉的值是落單代理字元：編碼的原因排在重複名稱之前，而且被蓋掉的值也要檢查；不開選項時不檢查被蓋掉的值
    ReasonCase(
        "被蓋掉的值是落單代理字元",
        '{"x": ' + QUOTED_LONE_SURROGATE + ', "x": 1}',
        RequestBodyProblem.TEXT_NOT_ENCODABLE,
        {"x": 1},
    ),
    # 落單代理字元在被蓋掉的陣列裡面
    ReasonCase(
        "被蓋掉的陣列裡有落單代理字元",
        '{"x": [' + QUOTED_LONE_SURROGATE + '], "x": 1}',
        RequestBodyProblem.TEXT_NOT_ENCODABLE,
        {"x": 1},
    ),
    # 開啟數字讀成十進位數時 1e400 合格；不開時溢位成無限大，read_request_body 回 None
    ReasonCase("溢位的數字讀成精確的十進位數", '{"a": 1e400}', None, None),
    # 指數大到 Decimal 也放不下：讀成「無法表示的數字」標記物件，本文仍合格；不開選項時是無限大，read_request_body 回 None
    ReasonCase("指數太大的數字", '{"a": 1e9999999999999999999}', None, None),
    # 頂層數字寫到小數點就結束
    ReasonCase("頂層數字在小數點後面被截斷", "1.", RequestBodyProblem.NOT_JSON, None),
    # 完整的數字 1.5 後面又接了小數點
    ReasonCase("完整的頂層數字後面接點", "1.5.", RequestBodyProblem.TRAILING_DATA, None),
    # 換頁字元不是 JSON 空白，放在開頭不會被略過
    ReasonCase("開頭是換頁字元", FORM_FEED + VALID_OBJECT_BODY_TEXT, RequestBodyProblem.NOT_JSON, None),
    # 換頁字元不是 JSON 空白，放在第一個值後面是多餘的資料
    ReasonCase("結尾是換頁字元", VALID_OBJECT_BODY_TEXT + FORM_FEED, RequestBodyProblem.TRAILING_DATA, None),
)


def inspect_like_job_service(body_text: str) -> RequestBodyInspection:
    """以任務服務的 POST /api/photos 的方式檢查本文：兩個選項都開啟

    Args:
        body_text: 原樣放進事件 body 欄位的文字

    Returns:
        inspect_request_body 的檢查結果
    """
    return inspect_request_body({"body": body_text}, reject_duplicate_member_names=True, numbers_as_decimal=True)


class InspectRequestBodyTests(unittest.TestCase):
    """直接呼叫 request_body.inspect_request_body 與 read_request_body：不合格的本文得到哪一種原因、判斷順序與兩個選項的效果

    不經過 Lambda 入口，所以不需要 S3 與 Lambda 的替身。本文裡的落單代理字元一律是 6 個字元的跳脫文字
    （用檔案前面的 QUOTED_LONE_SURROGATE 組出來），只有手動組出的 dict 本文才放真正的代理字元（用 chr 產生）。
    """

    # spectra-scenario: backend-api-routes / Report the reason a body cannot be used
    # spectra-scenario: backend-api-routes / Report the reason a body cannot be used / reasons by body text
    def test_reason_for_each_listed_body_text(self):
        """範例表的每一列：兩個選項都開啟時，得到表中的原因與沒有 body，或是沒有原因與解析後的 body"""
        for case in REASON_CASES:
            with self.subTest(case.description):
                inspection = inspect_like_job_service(case.body_text)

                self.assertIs(inspection.problem, case.expected_problem, "原因要等於範例表列出的原因")
                if case.expected_problem is None:
                    self.assertIsInstance(inspection.body, dict, "沒有原因時，body 要是解析後的 dict")
                else:
                    self.assertIsNone(inspection.body, "有原因時，body 一律是 None")

    # spectra-scenario: backend-api-routes / Report the reason a body cannot be used
    def test_read_request_body_result_for_each_listed_body_text(self):
        """同樣的本文文字，read_request_body（不開選項）只有四列有結果，其餘一律回 None

        {"a": 1, "a": 2} 與巢狀的重複名稱保留後面的值；被蓋掉的值裡有落單代理字元時，因為不檢查被蓋掉的值，
        照樣回後面的值；1e400 與 1e9999999999999999999 溢位成無限大，回 None。
        """
        for case in REASON_CASES:
            with self.subTest(case.description):
                self.assertEqual(
                    read_request_body({"body": case.body_text}),
                    case.expected_read_body,
                    "read_request_body 的結果要等於 spec 情境列出的結果",
                )

    def test_numbers_are_read_as_exact_decimals_when_asked(self):
        """開啟 numbers_as_decimal 時，整數與小數都讀成 decimal.Decimal，1e400 與位數很多的整數都不會讓解析失敗"""
        # 5000 位數：超過 Python 的 int 轉換上限（預設 4300 位數），Decimal 沒有位數上限
        long_integer_text = "9" * 5000
        fixed_members_text = '"integer": 12, "decimal": 1.5, "overflow": 1e400, "negative_zero": -0'
        body_text = "{" + fixed_members_text + ', "long": ' + long_integer_text + "}"

        inspection = inspect_like_job_service(body_text)

        self.assertIsNone(inspection.problem)
        body = inspection.body
        self.assertEqual(body["integer"], decimal.Decimal(12))
        self.assertIsInstance(body["integer"], decimal.Decimal, "整數也要讀成 Decimal")
        self.assertEqual(body["decimal"], decimal.Decimal("1.5"))
        self.assertIsInstance(body["decimal"], decimal.Decimal)
        self.assertEqual(body["overflow"], decimal.Decimal("1e400"), "1e400 要讀成精確的 Decimal，不是無限大")
        self.assertIsInstance(body["overflow"], decimal.Decimal)
        self.assertIsInstance(body["negative_zero"], decimal.Decimal)
        self.assertEqual(body["long"], decimal.Decimal(long_integer_text), "位數很多的整數也要讀成精確的 Decimal")

    # spectra-scenario: backend-api-routes / Report the reason a body cannot be used
    def test_number_with_an_exponent_too_large_for_decimal_does_not_raise_and_is_not_str_dict_or_none(self):
        """指數大到 Decimal 放不下的數字（decimal.InvalidOperation 不是 ValueError）不會讓解析拋出例外，

        而且讀成的值不是字串、不是 dict、也不是 None：路由用 isinstance(value, str) 判斷 blog_url，
        標記物件若是字串，就會被當成網址。這個測試也守住讀數字的函式要接住 DecimalException：
        若改成直接呼叫 decimal.Decimal，這裡會因為例外而失敗。
        """
        for number_text in UNREPRESENTABLE_NUMBER_TEXTS:
            with self.subTest(number_text=number_text):
                try:
                    inspection = inspect_like_job_service('{"blog_url": ' + number_text + "}")
                except ArithmeticError as error:
                    self.fail(f"解析不應該拋出例外（decimal.DecimalException 是 ArithmeticError 的子類別）：{error!r}")

                self.assertIsNone(inspection.problem, "本文仍然合格，數字由路由判成型別不對")
                value = inspection.body["blog_url"]
                self.assertNotIsInstance(value, str, "標記物件不能是字串，否則會被當成網址")
                self.assertNotIsInstance(value, dict, "標記物件不能是 dict")
                self.assertIsNotNone(value, "標記物件不能是 None，None 代表沒有帶網址")

    def test_number_that_decimal_cannot_hold_is_not_an_object_at_the_top_level(self):
        """最外層就是放不下的數字時，不拋出例外，原因是「不是物件」；最外層是 1e400 也一樣（讀成 Decimal）"""
        for body_text in (*UNREPRESENTABLE_NUMBER_TEXTS, "1e400"):
            with self.subTest(body_text=body_text):
                inspection = inspect_like_job_service(body_text)

                self.assertIs(inspection.problem, RequestBodyProblem.NOT_OBJECT)
                self.assertIsNone(inspection.body)

    def test_overflowing_numbers_are_rejected_without_numbers_as_decimal(self):
        """沒有開啟 numbers_as_decimal 時：溢位成無限大的數字與超過 4300 位數的整數都是「不是合法 JSON」"""
        digit_limit = sys.get_int_max_str_digits()
        if digit_limit == 0 or digit_limit >= 5000:
            self.skipTest("這個環境的整數位數上限不是 4300 位數左右，超過 4300 位數的整數不會被拒絕")
        for description, body_text in (
            ("溢位成無限大的小數", '{"a": 1e400}'),
            ("超過 4300 位數的整數", '{"a": ' + "9" * 5000 + "}"),
        ):
            with self.subTest(description):
                inspection = inspect_request_body({"body": body_text})

                self.assertIs(inspection.problem, RequestBodyProblem.NOT_JSON)
                self.assertIsNone(inspection.body)

    def test_numbers_stay_int_and_float_without_numbers_as_decimal(self):
        """沒有開啟 numbers_as_decimal 時，數字照舊讀成 int 與 float"""
        inspection = inspect_request_body({"body": '{"integer": 12, "decimal": 1.5}'})

        self.assertIsNone(inspection.problem)
        self.assertEqual(inspection.body, {"integer": 12, "decimal": 1.5})
        self.assertIsInstance(inspection.body["integer"], int)
        self.assertIsInstance(inspection.body["decimal"], float)

    def test_top_level_number_cut_off_before_its_digits_is_not_json(self):
        """頂層數字寫到小數點、e、E 或指數的正負號就結束，是「不是合法 JSON」，排在多餘資料之前（和 Go 相同）

        不論兩個選項怎麼開都一樣，read_request_body 也回 None。
        """
        for body_text in ("1.", "1e", "1E", "1.e5", "1e+", "1e-", "1.5e", "1.5e+", "-1.", "0.", "0e"):
            for reject_duplicate_member_names in (False, True):
                for numbers_as_decimal in (False, True):
                    with self.subTest(
                        body_text=body_text,
                        reject_duplicate_member_names=reject_duplicate_member_names,
                        numbers_as_decimal=numbers_as_decimal,
                    ):
                        inspection = inspect_request_body(
                            {"body": body_text},
                            reject_duplicate_member_names=reject_duplicate_member_names,
                            numbers_as_decimal=numbers_as_decimal,
                        )

                        self.assertIs(inspection.problem, RequestBodyProblem.NOT_JSON)
                        self.assertIsNone(inspection.body)
            with self.subTest(body_text=body_text, function="read_request_body"):
                self.assertIsNone(read_request_body({"body": body_text}))

    def test_complete_top_level_number_followed_by_more_text_is_trailing_data(self):
        """寫完整的頂層數字後面還有資料，是「多餘的資料」：量到的長度和讀到的相同，不會被誤判成寫到一半"""
        for body_text in ("1.5.", "1e5.", "1e5e", "1.5e5.", "1.5e5x", "01", "1x", "1 ."):
            with self.subTest(body_text=body_text):
                inspection = inspect_like_job_service(body_text)

                self.assertIs(inspection.problem, RequestBodyProblem.TRAILING_DATA)
                self.assertIsNone(inspection.body)
                self.assertIsNone(read_request_body({"body": body_text}))

    def test_top_level_values_that_are_not_objects(self):
        """合法 JSON 但最外層不是物件：null、字串、數字（包括 -0 與 1.0）、布林值與陣列都是「不是物件」"""
        for body_text in ("null", '"text"', "123", "-0", "1.0", "true", "[]", '[{"a": 1}]'):
            with self.subTest(body_text=body_text):
                inspection = inspect_like_job_service(body_text)

                self.assertIs(inspection.problem, RequestBodyProblem.NOT_OBJECT)
                self.assertIsNone(inspection.body)
                self.assertIsNone(read_request_body({"body": body_text}))

    def test_only_json_whitespace_is_skipped(self):
        """只略過 JSON 空白（空格、tab、換行、歸位字元）；垂直 tab、換頁、不換行空格與全形空格都不是空白

        這些字元放在開頭是「不是合法 JSON」，放在第一個值後面是「多餘的資料」；Python 的 str.strip 會略過它們，
        所以不能用 strip 判斷。本文只有空白時沒有第一個值，是「不是合法 JSON」（和空字串的 body 不同）。
        """
        for character in JSON_WHITESPACE_CHARACTERS:
            with self.subTest(whitespace=repr(character)):
                inspection = inspect_like_job_service(character + VALID_OBJECT_BODY_TEXT + character)

                self.assertIsNone(inspection.problem)
                self.assertEqual(inspection.body, {"a": 1})
        for character in NOT_JSON_WHITESPACE_CHARACTERS:
            with self.subTest(not_whitespace=repr(character), position="開頭"):
                inspection = inspect_like_job_service(character + VALID_OBJECT_BODY_TEXT)

                self.assertIs(inspection.problem, RequestBodyProblem.NOT_JSON)
                self.assertIsNone(inspection.body)
                self.assertIsNone(read_request_body({"body": character + VALID_OBJECT_BODY_TEXT}))
            with self.subTest(not_whitespace=repr(character), position="結尾"):
                inspection = inspect_like_job_service(VALID_OBJECT_BODY_TEXT + character)

                self.assertIs(inspection.problem, RequestBodyProblem.TRAILING_DATA)
                self.assertIsNone(inspection.body)
                self.assertIsNone(read_request_body({"body": VALID_OBJECT_BODY_TEXT + character}))
        with self.subTest("本文只有 JSON 空白"):
            inspection = inspect_like_job_service("".join(JSON_WHITESPACE_CHARACTERS))

            self.assertIs(inspection.problem, RequestBodyProblem.NOT_JSON)
            self.assertIsNone(inspection.body)

    def test_reasons_are_reported_in_the_documented_order(self):
        """同時有兩種以上的問題時，回報順序是：不是合法 JSON、多餘的資料、落單代理字元、不是物件、重複的成員名稱"""
        ordered_cases = (
            ("不合法的 JSON 排在重複名稱之前", '{"a": 1, "a": 2', RequestBodyProblem.NOT_JSON),
            (
                "多餘的資料排在落單代理字元之前",
                '{"a": ' + QUOTED_LONE_SURROGATE + "} x",
                RequestBodyProblem.TRAILING_DATA,
            ),
            ("多餘的資料排在重複名稱之前", '{"a": 1, "a": 2} x', RequestBodyProblem.TRAILING_DATA),
            ("落單代理字元排在不是物件之前", "[" + QUOTED_LONE_SURROGATE + "]", RequestBodyProblem.TEXT_NOT_ENCODABLE),
            (
                "落單代理字元排在重複名稱之前",
                '{"a": 1, "a": 2, "b": ' + QUOTED_LONE_SURROGATE + "}",
                RequestBodyProblem.TEXT_NOT_ENCODABLE,
            ),
            ("不是物件排在重複名稱之前", '[{"a": 1, "a": 2}]', RequestBodyProblem.NOT_OBJECT),
        )
        for description, body_text, expected_problem in ordered_cases:
            with self.subTest(description):
                inspection = inspect_like_job_service(body_text)

                self.assertIs(inspection.problem, expected_problem)
                self.assertIsNone(inspection.body)

    def test_replaced_values_are_checked_only_when_repeated_member_names_are_rejected(self):
        """被後面同名成員蓋掉的值：開啟 reject_duplicate_member_names 才檢查它裡面有沒有落單代理字元

        開啟時，不論蓋掉的值是字串、陣列或巢狀物件、不論重複發生在哪一層，都是「落單代理字元」，不是「重複的名稱」；
        沒開啟時不檢查被蓋掉的值，保留後面的值。重複的名稱本身若是落單代理字元，名稱留在 dict 裡，兩種情況都會被擋下。
        """
        replaced_cases = (
            ("被蓋掉的字串", '{"x": ' + QUOTED_LONE_SURROGATE + ', "x": 1}', {"x": 1}),
            ("被蓋掉的陣列", '{"x": [' + QUOTED_LONE_SURROGATE + '], "x": 1}', {"x": 1}),
            ("被蓋掉的物件", '{"x": {"y": ' + QUOTED_LONE_SURROGATE + '}, "x": 1}', {"x": 1}),
            (
                "巢狀物件裡被蓋掉的字串",
                '{"x": {"a": ' + QUOTED_LONE_SURROGATE + ', "a": 1}}',
                {"x": {"a": 1}},
            ),
        )
        for description, body_text, expected_body_without_check in replaced_cases:
            with self.subTest(description, rejecting_repeated_names=True):
                inspection = inspect_request_body({"body": body_text}, reject_duplicate_member_names=True)

                self.assertIs(inspection.problem, RequestBodyProblem.TEXT_NOT_ENCODABLE)
                self.assertIsNone(inspection.body)
            with self.subTest(description, rejecting_repeated_names=False):
                inspection = inspect_request_body({"body": body_text}, numbers_as_decimal=True)

                self.assertIsNone(inspection.problem, "沒有要求拒絕重複名稱時，不檢查被蓋掉的值")
                self.assertEqual(inspection.body, expected_body_without_check)
        repeated_surrogate_name_text = "{" + QUOTED_LONE_SURROGATE + ": 1, " + QUOTED_LONE_SURROGATE + ": 2}"
        for rejecting_repeated_names in (False, True):
            with self.subTest("重複的名稱本身是落單代理字元", rejecting_repeated_names=rejecting_repeated_names):
                inspection = inspect_request_body(
                    {"body": repeated_surrogate_name_text},
                    reject_duplicate_member_names=rejecting_repeated_names,
                )

                self.assertIs(inspection.problem, RequestBodyProblem.TEXT_NOT_ENCODABLE)
                self.assertIsNone(inspection.body)

    def test_member_name_checks_do_not_carry_over_between_calls(self):
        """掛勾記下的狀態每次呼叫各自獨立：前一次看過重複的名稱或落單代理字元，不會影響下一次呼叫"""
        calls = (
            ('{"a": 1, "a": 2}', RequestBodyProblem.MEMBER_NAME_REPEATED),
            (VALID_OBJECT_BODY_TEXT, None),
            ('{"x": ' + QUOTED_LONE_SURROGATE + ', "x": 1}', RequestBodyProblem.TEXT_NOT_ENCODABLE),
            ('{"x": 1}', None),
            ('{"a": {"b": 1, "b": 2}}', RequestBodyProblem.MEMBER_NAME_REPEATED),
            ('{"a": {"b": 1}}', None),
        )
        for body_text, expected_problem in calls:
            with self.subTest(body_text=body_text):
                inspection = inspect_like_job_service(body_text)

                self.assertIs(inspection.problem, expected_problem)

    def test_events_without_usable_body_text_are_an_empty_object(self):
        """沒有 body、body 是 None、空字串或其他型別的事件，都視為空物件；標成 base64 的空本文也一樣

        inspect_request_body 與 read_request_body 都不看 isBase64Encoded，所以標成 base64 的空本文仍是空物件，
        不會變成不合格（任務服務的路由在呼叫之前，就會先拒絕所有標成 base64 的本文）。
        """
        events = (
            ("沒有 body 欄位", {}),
            ("body 是 None", {"body": None}),
            ("body 是空字串", {"body": ""}),
            ("body 是整數", {"body": 123}),
            ("body 是清單", {"body": ["a"]}),
            ("body 是小數", {"body": 1.5}),
            ("標成 base64 的空字串", {"body": "", "isBase64Encoded": True}),
            ("標成 base64 而且沒有 body 欄位", {"isBase64Encoded": True}),
            ("標成 base64 而且 body 是 None", {"body": None, "isBase64Encoded": True}),
        )
        for description, event in events:
            with self.subTest(description):
                self.assertEqual(read_request_body(event), {}, "read_request_body 要回空物件")
                for reject_duplicate_member_names in (False, True):
                    inspection = inspect_request_body(
                        event,
                        reject_duplicate_member_names=reject_duplicate_member_names,
                        numbers_as_decimal=reject_duplicate_member_names,
                    )

                    self.assertIsNone(inspection.problem)
                    self.assertEqual(inspection.body, {})

    def test_non_empty_text_marked_as_base64_is_still_read_as_plain_text(self):
        """標成 base64 的非空本文不解碼，當成一般文字解析：base64 文字不是 JSON 物件，所以被拒絕

        這個文字是 base64 文字（以英文字母開頭），讀不出第一個 JSON 值；若剛好是合法的 JSON 數字，則是「不是物件」。
        """
        event = {"body": BASE64_BODY_TEXT, "isBase64Encoded": True}

        inspection = inspect_like_job_service(BASE64_BODY_TEXT)
        self.assertIn(inspection.problem, (RequestBodyProblem.NOT_JSON, RequestBodyProblem.NOT_OBJECT))
        self.assertIsNone(inspection.body)
        self.assertIsNone(read_request_body(event))
        # 不看 isBase64Encoded：標成 base64、但文字本身是合法 JSON 物件時，照樣解析
        self.assertEqual(read_request_body({"body": VALID_OBJECT_BODY_TEXT, "isBase64Encoded": True}), {"a": 1})

    def test_body_that_is_already_a_dict_is_used_as_is(self):
        """事件的 body 本身就是 dict（只有手動組出的事件）時原樣使用，但仍檢查落單代理字元（值、鍵、陣列元素）"""
        usable_body = {"a": [1, "text"], "b": {"c": None}}
        usable_event = {"body": usable_body}
        for reject_duplicate_member_names in (False, True):
            with self.subTest("可以使用的 dict", reject_duplicate_member_names=reject_duplicate_member_names):
                inspection = inspect_request_body(
                    usable_event,
                    reject_duplicate_member_names=reject_duplicate_member_names,
                )

                self.assertIsNone(inspection.problem)
                self.assertIs(inspection.body, usable_body, "要原樣回傳同一個 dict")
        self.assertIs(read_request_body(usable_event), usable_body, "read_request_body 也原樣回傳同一個 dict")

        unusable_bodies = (
            ("值是落單代理字元", {"a": LONE_SURROGATE_CHARACTER}),
            ("鍵是落單代理字元", {LONE_SURROGATE_CHARACTER: 1}),
            ("陣列元素是落單代理字元", {"a": [0, LONE_SURROGATE_CHARACTER]}),
        )
        for description, unusable_body in unusable_bodies:
            with self.subTest(description):
                inspection = inspect_request_body(
                    {"body": unusable_body},
                    reject_duplicate_member_names=True,
                    numbers_as_decimal=True,
                )

                self.assertIs(inspection.problem, RequestBodyProblem.TEXT_NOT_ENCODABLE)
                self.assertIsNone(inspection.body)
                self.assertIsNone(read_request_body({"body": unusable_body}))

    def test_nesting_that_the_parser_refuses_and_nesting_that_it_accepts(self):
        """解析器拒絕的過深巢狀是「不是合法 JSON」（RecursionError 也接得住）；3000 層巢狀裡的落單代理字元照樣被找到"""
        for reject_duplicate_member_names in (False, True):
            with self.subTest("過深的巢狀", reject_duplicate_member_names=reject_duplicate_member_names):
                inspection = inspect_request_body(
                    {"body": DEEPLY_NESTED_BODY_TEXT},
                    reject_duplicate_member_names=reject_duplicate_member_names,
                    numbers_as_decimal=reject_duplicate_member_names,
                )

                self.assertIs(inspection.problem, RequestBodyProblem.NOT_JSON)
                self.assertIsNone(inspection.body)
            with self.subTest(
                "3000 層巢狀裡的落單代理字元",
                reject_duplicate_member_names=reject_duplicate_member_names,
            ):
                inspection = inspect_request_body(
                    {"body": NESTED_SURROGATE_BODY_TEXT},
                    reject_duplicate_member_names=reject_duplicate_member_names,
                    numbers_as_decimal=reject_duplicate_member_names,
                )

                self.assertIs(inspection.problem, RequestBodyProblem.TEXT_NOT_ENCODABLE)
                self.assertIsNone(inspection.body)
        self.assertIsNone(read_request_body({"body": DEEPLY_NESTED_BODY_TEXT}))
        self.assertIsNone(read_request_body({"body": NESTED_SURROGATE_BODY_TEXT}))

    def test_read_request_body_keeps_returning_the_parsed_body(self):
        """read_request_body 對能用的本文照舊回傳解析後的 dict：重複的名稱保留後面的值，數字讀成 int 與 float"""
        self.assertEqual(
            read_request_body({"body": '{"a": 1, "b": [1.5, "x", null, true], "c": {"d": "中文"}}'}),
            {"a": 1, "b": [1.5, "x", None, True], "c": {"d": "中文"}},
        )
        repeated_names = read_request_body({"body": '{"a": 1, "a": 2, "b": {"c": 1, "c": 2}}'})
        self.assertEqual(repeated_names, {"a": 2, "b": {"c": 2}})
        self.assertEqual(read_request_body({"body": " \n" + VALID_OBJECT_BODY_TEXT + "\r\t"}), {"a": 1})
        self.assertEqual(read_request_body({"body": "{}"}), {})


if __name__ == "__main__":
    unittest.main()
