"""請求內容的嚴格解析：把 API Gateway 事件的請求內容解析成 JSON 物件，並說明內容為什麼不能使用

這個模組負責把 API Gateway 事件的請求內容以嚴格模式解析成 JSON 物件，有兩個入口：
- inspect_request_body：任務服務的 `POST /api/photos` 使用，兩個選項都開啟（拒絕重複的成員名稱、數字讀成精確的十進位數）。
  內容不能使用時，它會回報原因（RequestBodyProblem），路由才能依原因回不同的錯誤代碼。
- read_request_body：打包服務的 `POST /api/packages` 使用，選項都不開。內容不能使用時只回傳 None，
  呼叫端回 400 並帶 `MALFORMED_BODY_MESSAGE`，不區分原因。

兩個入口走同一套判斷，所以兩個選項都關閉時，它們對每一個事件的判斷都和以前相同：
read_request_body 不論內容是哪一種問題，都和以前一樣回傳 None，其餘的事件回傳的值也完全相同。

這個模組不把事件或解析後的請求內容記進 log，也不印出來：請求內容可能帶使用者送來的網址，
正式環境開著 DEBUG_MODE，記下來就會進 CloudWatch（#143），所以只匯入標準函式庫，不匯入 helper。
"""

import decimal
import json
import math
import re
from dataclasses import dataclass
from enum import Enum, auto

# 請求內容格式不合法時，回給使用者的固定錯誤訊息：
# 不管是哪一種格式問題都回這一句，而且不帶回請求裡的任何文字，回應內容才一定安全
MALFORMED_BODY_MESSAGE = "請求內容格式錯誤，請檢查輸入後再試一次。"

# JSON 空白的比對規則（Python 的 JSON 解析器自己用的那一個）：只認空格、tab、換行與歸位字元。
# 不用 str.strip、lstrip 或 isspace 代替：它們也會略過 U+000B、U+000C、U+00A0、U+3000，這些在 JSON 裡都不是空白
_JSON_WHITESPACE_PATTERN = json.decoder.WHITESPACE

# 頂層數字的「貪婪」寫法：看到小數點，或看到 e、E（後面可接正負號），就認定小數或指數開始了，
# 後面有沒有數字都先吃進來。數字一律寫 [0-9]，不用 \d，\d 也會比對到其他語言的數字。
# Go 的 JSON 解析器讀數字就是這個規則，所以 `1.`、`1e` 在 Go 是語法錯誤；
# Python 的 raw_decode 會回頭只讀 `1`，剩下的 `.` 或 `e` 變成多餘資料，兩邊的判斷不同。
# 用這個規則再量一次，量到的比 raw_decode 讀到的長，就當成第一個值寫到一半（NOT_JSON）
_GREEDY_NUMBER_PATTERN = re.compile(r"-?(?:0|[1-9][0-9]*)(?:\.[0-9]*)?(?:[eE][+-]?[0-9]*)?")


class RequestBodyProblem(Enum):
    """請求內容不能使用的原因：inspect_request_body 回報的五種原因，依這裡的順序判斷，第一個不合格的原因就是結果

    不看 isBase64Encoded，所以沒有「base64」這個原因：標成 base64 的非空內容照舊被拒絕，
    因為 base64 文字不可能是 JSON 物件（結果會是 NOT_JSON、TRAILING_DATA 或 NOT_OBJECT；例如 0123 只讀得到開頭的 0，後面是多餘資料）。
    任務服務的路由在呼叫 inspect_request_body 之前，就會先拒絕所有標成 base64 的內容。
    """

    # 第一個 JSON 值的語法不對：含 NaN、Infinity、-Infinity、只有空白、解析器自己拒絕的巢狀深度、
    # 寫到小數點或指數就結束的頂層數字（例如 1.、1e）；
    # 沒有開啟「數字讀成精確的十進位數」時，也含溢位成無限大的數字與超過 4300 位數的整數
    NOT_JSON = auto()
    # 第一個 JSON 值後面還有 JSON 空白（空格、tab、換行、歸位字元）以外的資料
    TRAILING_DATA = auto()
    # 內容裡有字串無法以 UTF-8 嚴格編碼，也就是含落單的代理字元；物件的值、鍵、陣列元素，任何深度都算
    TEXT_NOT_ENCODABLE = auto()
    # 最外層不是 JSON 物件（例如陣列、字串、數字、null）
    NOT_OBJECT = auto()
    # 開啟「拒絕重複的成員名稱」時，任何一層物件有重複的成員名稱，不論兩個值是否相同
    MEMBER_NAME_REPEATED = auto()


@dataclass(frozen=True)
class RequestBodyInspection:
    """檢查請求內容的結果：不可變，一次只會有一種結果，能用就有 body、沒有 problem，不能用就沒有 body、有 problem"""

    # 解析後的請求內容：合格時是 dict（事件沒有請求內容時是空的 dict）；不合格時是 None
    body: dict | None
    # 請求內容不能使用的原因：合格時是 None；不合格時是 RequestBodyProblem 的一個成員
    problem: RequestBodyProblem | None


class _UnrepresentableNumber:
    """無法表示的數字：數字的指數大到 decimal.Decimal 也放不下時，用它的唯一實例代替那個數字

    它刻意不是 str 或 dict 的子類別，也不是 None：路由用 isinstance(value, str) 判斷 blog_url 是不是字串，
    標記物件若是字串，就會被當成網址；它也不是 dict，所以放在最外層是「不是物件」。
    放在成員裡時，拒絕的原因依 photo-jobs 的判斷順序決定，不一定是型別不對：本文只有 blog_url 一個成員、
    標記物件在它的值裡時，是 blog_url 的型別不對；本文還有其他成員時，先是多了 blog_url 以外的成員；
    成員名稱重複時，inspect_request_body 先回報名稱重複，解析結果不會交給路由。
    不論哪一種，這次請求一定被拒絕，標記物件不會被寫進紀錄、回應或任務。
    """

    def __repr__(self) -> str:
        """除錯時顯示的文字：看得出來這是「無法表示的數字」，不是字串或數字"""
        return "<無法表示的數字>"


# 無法表示的數字的標記物件：整個模組只有這一個，每次遇到放不下的數字都回傳它
_UNREPRESENTABLE_NUMBER = _UnrepresentableNumber()


def _reject_non_standard_constant(name: str):
    """JSON 解析時遇到 NaN、Infinity、-Infinity 這類標準 JSON 沒有的常數，一律當成格式錯誤

    Python 內建的解析器預設會放行這些常數，這裡改成直接拋出 ValueError，
    由 inspect_request_body 攔下並視為請求內容不是合法的 JSON（NOT_JSON）。

    Args:
        name: 解析器遇到的常數文字，例如 "NaN"、"Infinity"、"-Infinity"

    Raises:
        ValueError: 一定會拋出，代表這個常數不被接受
    """
    raise ValueError(f"不接受非標準的 JSON 常數：{name}")


def _parse_finite_float(text: str) -> float:
    """JSON 解析時轉換小數，數字太大溢位成無限大時視為格式錯誤

    例如 1e400 轉成浮點數後會變成無限大，後面的流程沒辦法正確處理，
    所以結果不是有限數字時拋出 ValueError，由 inspect_request_body 攔下並視為請求內容不是合法的 JSON（NOT_JSON）。
    這個函式只在沒有開啟「數字讀成精確的十進位數」時使用。

    Args:
        text: 解析器從 JSON 裡切出來的小數文字，例如 "1.5"、"1e400"

    Returns:
        轉換後的有限浮點數

    Raises:
        ValueError: 轉換結果不是有限數字（無限大或非數字）
    """
    value = float(text)
    if not math.isfinite(value):
        raise ValueError(f"不接受超出範圍的數字：{text}")
    return value


def _read_number_exactly(text: str) -> decimal.Decimal | _UnrepresentableNumber:
    """JSON 解析時把數字讀成精確的十進位數，而且不論數字多大都不會失敗

    小數與整數都用這一個函式，所以溢位（1e400）、位數太多（超過 4300 位數的整數字串，Python 的 int 會拒絕）
    都不會讓解析失敗。decimal.Decimal 放不下的數字（指數的絕對值超過 999999999999999999，
    例如 1e9999999999999999999）會拋出 decimal.DecimalException（實測是它的子類別 InvalidOperation），
    它不是 ValueError，沒接住就會一路往外拋，請求變成 500；所以這裡接住它，改回傳「無法表示的數字」標記物件。
    不能把它歸成 NOT_JSON：那會讓同一份內容的錯誤代碼和 Go 不同。

    Args:
        text: 解析器從 JSON 裡切出來的數字文字，例如 "12"、"1.5"、"1e400"

    Returns:
        精確的十進位數；放不下時回傳 _UNREPRESENTABLE_NUMBER
    """
    try:
        return decimal.Decimal(text)
    except decimal.DecimalException:
        return _UNREPRESENTABLE_NUMBER


def _contains_unencodable_text(value) -> bool:
    """檢查值裡面（任何深度）有沒有字串無法以 UTF-8 嚴格編碼

    逐一查看字典的鍵與值、陣列的每個元素，碰到字串就試著以 UTF-8 編碼；
    編碼失敗，代表這個字串含有落單的代理字元（編號在 U+D800 到 U+DFFF 之間，又沒有和相鄰的字元配成一對）。

    用迴圈、不用遞迴來走訪，原因是：json.loads 能接受至少 3000 層的巢狀，但遞迴走訪在約 900 層就會因超出
    Python 的遞迴上限而拋出 RecursionError，請求就會變成 500。改用迴圈，層數再深也不會因此出錯。

    用 UTF-8 嚴格編碼來判斷，是因為後面實際出錯的地方（寫入 S3、組 S3 key、送出回應）用的也是同一種編碼，
    判斷標準一致，就不會出現「這裡放行、後面才出錯」的情況。
    成對的代理字元（例如 emoji 😀，在 JSON 文字裡寫成一對跳脫文字）經過 json.loads 時已經合成一個正常字元，
    所以不會被擋，只有落單的代理字元才會被擋。

    Args:
        value: 要檢查的值，通常是解析後的請求內容

    Returns:
        有任何字串無法以 UTF-8 編碼時回傳 True；全部都能編碼（或完全沒有字串）時回傳 False
    """
    # 待檢查清單：一開始只放入要查的值；遇到字典或陣列，就把裡面的東西陸續放進來，每次從最後面取一個來查
    to_check = [value]
    while to_check:
        item = to_check.pop()
        if isinstance(item, str):
            try:
                item.encode("utf-8")
            except UnicodeEncodeError:
                # 找到落單的代理字元，不用再往下查，直接回報有問題
                return True
        elif isinstance(item, dict):
            # 鍵也要查：落單的代理字元也可能藏在物件的鍵裡，不能只看值
            to_check.extend(item.keys())
            to_check.extend(item.values())
        elif isinstance(item, list):
            to_check.extend(item)
        # 其他型別（數字、布林值、null）不含文字，略過

    return False


class _MemberNameWatcher:
    """一次檢查專用的「物件成員掛勾」：組出每個 JSON 物件，同時記下重複的成員名稱與被蓋掉的值裡的落單代理字元

    每次呼叫 inspect_request_body 都建立自己的一個實例，狀態不會跨呼叫保留，也不放在模組層級：
    同一個執行環境會處理很多請求，共用的可變狀態會讓前一個請求的結果漏進下一個請求。
    只有開啟「拒絕重複的成員名稱」時才會使用它，沒開時解析器照舊用預設的方式組物件。
    """

    def __init__(self) -> None:
        """建立一個還沒有看過任何物件的掛勾：兩個紀錄都從「沒有」開始"""
        # 是否看過重複的成員名稱：任何一層物件有同名的成員就是 True
        self.repeated_member_name_seen = False
        # 被後面同名成員蓋掉的值，裡面（任何深度）是否有落單的代理字元：這種值不會留在解析結果裡，所以要在蓋掉的當下檢查
        self.unencodable_text_in_replaced_value_seen = False

    def build_object(self, pairs: list[tuple[str, object]]) -> dict:
        """解析器每讀完一個 JSON 物件就呼叫一次：把成員組成 dict，同名時以後面的值為準，並記下重複的名稱

        組出來的 dict 和 json.loads 預設組的一樣（同名時保留後面的值，順序是名稱第一次出現的位置）。
        遇到重複的名稱不拋例外，只記下來，讓呼叫端依「落單的代理字元優先於重複的名稱」的順序回報原因。
        巢狀的物件在外層的物件之前就已經組好，所以每一層都會經過這裡。

        Args:
            pairs: 這個物件的成員，依出現的順序排列，每個元素是（名稱, 值）

        Returns:
            組好的 dict
        """
        members: dict = {}
        for name, value in pairs:
            if name in members:
                self.repeated_member_name_seen = True
                # 被蓋掉的值：名稱和留下來的相同，名稱會留在 dict 裡照常被檢查，但被蓋掉的值之後就看不到了，要現在檢查
                if _contains_unencodable_text(members[name]):
                    self.unencodable_text_in_replaced_value_seen = True
            members[name] = value
        return members


def _inspection_with_problem(problem: RequestBodyProblem) -> RequestBodyInspection:
    """組出「不能使用」的檢查結果：沒有 body，只有原因

    Args:
        problem: 請求內容不能使用的原因

    Returns:
        body 是 None、problem 是指定原因的檢查結果
    """
    return RequestBodyInspection(body=None, problem=problem)


def _inspect_body_text(
    text: str,
    *,
    reject_duplicate_member_names: bool,
    numbers_as_decimal: bool,
) -> RequestBodyInspection:
    """檢查字串形式的請求內容：依固定的順序判斷，第一個不合格的原因就是結果

    順序就是 RequestBodyProblem 的優先順序，也是兩個後端共用的判斷順序：
    1. 略過開頭的 JSON 空白；
    2. 讀第一個 JSON 值，讀不出來是 NOT_JSON；
    3. 頂層數字寫到一半（例如 1.）也是 NOT_JSON，排在多餘資料之前；
    4. 第一個值後面除了 JSON 空白還有東西，是 TRAILING_DATA；
    5. 有落單的代理字元，是 TEXT_NOT_ENCODABLE；
    6. 最外層不是物件，是 NOT_OBJECT；
    7. 開啟「拒絕重複的成員名稱」而且看過重複的名稱，是 MEMBER_NAME_REPEATED。

    Args:
        text: 請求內容的文字
        reject_duplicate_member_names: 是否把重複的成員名稱當成不合格
        numbers_as_decimal: 是否把數字讀成精確的十進位數

    Returns:
        檢查結果；合格時 body 是解析後的 dict
    """
    # 第 1 步：只略過開頭的 JSON 空白（不用 strip，見 _JSON_WHITESPACE_PATTERN）。
    # 比對的規則可以比對到零個字元，所以一定會比對成功；全是空白時 start 等於文字長度，下一步讀不到值
    start = _JSON_WHITESPACE_PATTERN.match(text, 0).end()

    # 重複名稱的掛勾，每次檢查自己一份；沒開啟「拒絕重複的成員名稱」時不裝掛勾，解析器照舊用預設的方式組物件
    member_name_watcher = _MemberNameWatcher() if reject_duplicate_member_names else None
    # 解析器，每次檢查自己建一個：NaN、Infinity、-Infinity 一律拋出 ValueError；
    # 開啟「數字讀成精確的十進位數」時，小數與整數都改用不會失敗的讀法；
    # 沒開啟時，小數溢位成無限大會拋出 ValueError，整數維持預設（超過 4300 位數會拋出 ValueError）
    decoder = json.JSONDecoder(
        object_pairs_hook=member_name_watcher.build_object if member_name_watcher is not None else None,
        parse_float=_read_number_exactly if numbers_as_decimal else _parse_finite_float,
        parse_int=_read_number_exactly if numbers_as_decimal else None,
        parse_constant=_reject_non_standard_constant,
    )

    # 第 2 步：讀第一個 JSON 值。ValueError 涵蓋不合法的 JSON（JSONDecodeError 是它的子類別）、
    # 掛勾拒絕的常數與數字，以及位數超過 Python 上限的整數；RecursionError 是解析器自己撐不住（巢狀太深）
    try:
        value, end = decoder.raw_decode(text, start)
    except (ValueError, RecursionError):
        return _inspection_with_problem(RequestBodyProblem.NOT_JSON)

    # 第 3 步：以貪婪規則從同一個開頭再量一次頂層數字，比 raw_decode 讀到的長，代表數字寫到一半。
    # 第一個值不是數字時比對不會成功，不必另外判斷型別；寫完整的數字後面再接資料（例如 1.5.）量到的一樣長，留給下一步
    greedy_number = _GREEDY_NUMBER_PATTERN.match(text, start)
    if greedy_number is not None and greedy_number.end() > end:
        return _inspection_with_problem(RequestBodyProblem.NOT_JSON)

    # 第 4 步：第一個值後面只能剩 JSON 空白
    if _JSON_WHITESPACE_PATTERN.match(text, end).end() != len(text):
        return _inspection_with_problem(RequestBodyProblem.TRAILING_DATA)

    # 第 5 步：落單的代理字元。除了解析後留下來的值，也看掛勾有沒有在蓋掉舊值的當下發現
    replaced_value_has_unencodable_text = (
        member_name_watcher is not None and member_name_watcher.unencodable_text_in_replaced_value_seen
    )
    if replaced_value_has_unencodable_text or _contains_unencodable_text(value):
        return _inspection_with_problem(RequestBodyProblem.TEXT_NOT_ENCODABLE)

    # 第 6 步：最外層必須是物件（無法表示的數字標記物件也不是物件）
    if not isinstance(value, dict):
        return _inspection_with_problem(RequestBodyProblem.NOT_OBJECT)

    # 第 7 步：最後才看重複的成員名稱
    if member_name_watcher is not None and member_name_watcher.repeated_member_name_seen:
        return _inspection_with_problem(RequestBodyProblem.MEMBER_NAME_REPEATED)

    return RequestBodyInspection(body=value, problem=None)


def inspect_request_body(
    event: dict,
    *,
    reject_duplicate_member_names: bool = False,
    numbers_as_decimal: bool = False,
) -> RequestBodyInspection:
    """檢查 API Gateway 事件的請求內容，回傳解析後的內容，或內容不能使用的原因

    走到這一步的事件一定已經查得到路由，所以只需要處理 API Gateway 事件的 body 欄位：
    - 沒有 body、body 是 None 或空字串：視為空物件 {}
    - body 是字串：以嚴格模式解析，必須是標準 JSON 物件；判斷的順序見 _inspect_body_text
    - body 本身就是 dict（只有手動組出的事件會這樣）：原樣使用，但仍然檢查有沒有落單的代理字元；
      dict 不可能有重複的名稱，所以兩個選項都不影響它
    - 其他型別：視為空物件 {}

    不處理 isBase64Encoded：base64 文字不會先解碼，當成一般字串解析，結果不是 JSON 物件就算不合法。
    要拒絕所有標成 base64 的內容的路由（例如任務服務的 POST /api/photos），要在呼叫這個函式之前自己檢查。
    任何字串（物件的值、鍵、陣列元素，任何深度）無法以 UTF-8 編碼時，也視為不合法。

    不把事件或解析後的請求內容記進 log，也不印出來（見模組說明），所以呼叫端不必擔心請求內容被印進 CloudWatch。

    Args:
        event: API Gateway 的 Lambda event
        reject_duplicate_member_names: 為 True 時，任何一層物件有重複的成員名稱都不合格（MEMBER_NAME_REPEATED），
            被後面同名成員蓋掉的值裡若有落單的代理字元，也會被發現（TEXT_NOT_ENCODABLE）；
            預設 False，同名時保留後面的值，被蓋掉的值不檢查
        numbers_as_decimal: 為 True 時，所有數字都讀成精確的十進位數（decimal.Decimal），
            不會因為溢位（1e400）或位數太多而不合格，指數大到 Decimal 也放不下的數字讀成一個「無法表示的數字」標記物件，
            它不是字串、不是 dict、也不是 None；預設 False，數字溢位成無限大或整數超過 4300 位數都不合格（NOT_JSON）

    Returns:
        檢查結果：合格時 body 是請求內容 dict、problem 是 None；不合格時 body 是 None、problem 是原因
    """
    body = event.get("body")

    if body is None or body == "":
        return RequestBodyInspection(body={}, problem=None)

    if isinstance(body, str):
        return _inspect_body_text(
            body,
            reject_duplicate_member_names=reject_duplicate_member_names,
            numbers_as_decimal=numbers_as_decimal,
        )

    if isinstance(body, dict):
        # 有字串無法以 UTF-8 編碼（例如落單的代理字元）就視為不合法，在這裡先擋下，
        # 後面寫 S3、組 S3 key、送出回應才不會在這些字串上出錯
        if _contains_unencodable_text(body):
            return _inspection_with_problem(RequestBodyProblem.TEXT_NOT_ENCODABLE)
        return RequestBodyInspection(body=body, problem=None)

    # 其他型別：視為空物件
    return RequestBodyInspection(body={}, problem=None)


def read_request_body(event: dict) -> dict | None:
    """讀出 API Gateway 事件的請求內容，格式不合法時回傳 None

    等於不開任何選項的 inspect_request_body(event).body，只是不告訴呼叫端不合法的原因：
    - 沒有 body、body 是 None 或空字串：視為空物件 {}
    - body 是字串：以嚴格模式解析，必須是標準 JSON 物件
    - body 本身就是 dict（只有手動組出的事件會這樣）：原樣使用
    - 其他型別：視為空物件 {}

    同名的成員保留後面的值，被蓋掉的值不檢查；數字溢位成無限大、整數超過 4300 位數都算不合法。
    不處理 isBase64Encoded：base64 文字不會先解碼，當成一般字串解析，結果不是 JSON 物件就算不合法。
    任何字串（物件的值、鍵、陣列元素，任何深度）無法以 UTF-8 編碼時，也視為不合法、回傳 None。

    打包服務的 POST /api/packages 使用它；任務服務的 POST /api/photos 需要依原因回不同的錯誤代碼，改用 inspect_request_body。
    不把事件或解析後的請求內容記進 log，也不印出來（見模組說明），所以呼叫端不必擔心請求內容被印進 CloudWatch。

    Args:
        event: API Gateway 的 Lambda event

    Returns:
        請求內容 dict；內容不合法時回傳 None
    """
    return inspect_request_body(event).body
