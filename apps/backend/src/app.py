"""Lambda 入口點：先查路由，路由存在才檢查請求內容，再交給對應的路由模組處理"""

import json
import math

import extraction.naver  # noqa: F401 — 匯入擷取模組，觸發 @worker("photos") 的註冊
import helper
import routes  # noqa: F401 — 匯入路由模組，觸發 @route 裝飾器註冊
import workers
from response_builder import build_cors_preflight, build_response
from router import extract_route_info, find_handler

# 這支函式的入口負責執行的背景 worker 類型：只有 photos（擷取 worker）；
# 打包 worker 由打包服務函式執行，這個入口不載入它，
# 收到 package 事件時和其他不認得的類型一樣，忽略並印出 worker_event_ignored 紀錄；
# 不在這個集合裡的 worker 事件都會被忽略並印出紀錄，避免註冊表裡別的 worker 被這個入口誤執行
WORKER_TYPES = frozenset({"photos"})

# 請求內容格式不合法時，回給使用者的固定錯誤訊息：
# 不管是哪一種格式問題都回這一句，而且不帶回請求裡的任何文字，回應內容才一定安全
_MALFORMED_BODY_MESSAGE = "請求內容格式錯誤，請檢查輸入後再試一次。"


def _reject_non_standard_constant(name: str):
    """JSON 解析時遇到 NaN、Infinity、-Infinity 這類標準 JSON 沒有的常數，一律當成格式錯誤

    Python 內建的解析器預設會放行這些常數，這裡改成直接拋出 ValueError，
    由 _parse_json_object 攔下並視為請求內容不合法。

    Args:
        name: 解析器遇到的常數文字，例如 "NaN"、"Infinity"、"-Infinity"

    Raises:
        ValueError: 一定會拋出，代表這個常數不被接受
    """
    raise ValueError(f"不接受非標準的 JSON 常數：{name}")


def _parse_finite_float(text: str) -> float:
    """JSON 解析時轉換小數，數字太大溢位成無限大時視為格式錯誤

    例如 1e400 轉成浮點數後會變成無限大，後面的流程沒辦法正確處理，
    所以結果不是有限數字時拋出 ValueError，由 _parse_json_object 攔下並視為請求內容不合法。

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


def _parse_json_object(text: str) -> dict | None:
    """以嚴格模式解析 JSON 文字，只接受 JSON 物件

    比一般的解析更嚴格：NaN、Infinity、-Infinity 與溢位成無限大的數字都不接受，
    解析器自己撐不住（巢狀太深拋出 RecursionError）也算不合法，解析結果不是物件也算不合法。

    Args:
        text: 請求內容的文字

    Returns:
        解析後的 dict；內容不合法時回傳 None
    """
    try:
        parsed = json.loads(
            text,
            parse_constant=_reject_non_standard_constant,
            parse_float=_parse_finite_float,
        )
    except (ValueError, RecursionError):
        # ValueError 涵蓋不合法的 JSON（JSONDecodeError 是它的子類別）、
        # 掛勾拒絕的常數與數字，以及位數超過 Python 上限的整數
        return None

    if not isinstance(parsed, dict):
        return None

    return parsed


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


def _read_request_body(event: dict) -> dict | None:
    """讀出 API Gateway 事件的請求內容，格式不合法時回傳 None

    走到這一步的事件一定已經查得到路由，所以只需要處理 API Gateway 事件的 body 欄位：
    - 沒有 body、body 是 None 或空字串：視為空物件 {}
    - body 是字串：以嚴格模式解析，必須是標準 JSON 物件
    - body 本身就是 dict（只有手動組出的事件會這樣）：原樣使用
    - 其他型別：視為空物件 {}

    不處理 isBase64Encoded：base64 文字不會先解碼，當成一般字串解析，結果不是 JSON 物件就算不合法。
    任何字串（物件的值、鍵、陣列元素，任何深度）無法以 UTF-8 編碼時，也視為不合法、回傳 None。

    Args:
        event: API Gateway 的 Lambda event

    Returns:
        請求內容 dict；內容不合法時回傳 None
    """
    helper.debug_print(f"Raw Event: {event}")

    body = event.get("body")

    if body is None or body == "":
        body = {}
    elif isinstance(body, str):
        body = _parse_json_object(body)
        if body is None:
            return None
    elif not isinstance(body, dict):
        body = {}

    # 有字串無法以 UTF-8 編碼（例如落單的代理字元）就視為不合法，在這裡先擋下，
    # 後面寫 S3、組 S3 key、送出回應才不會在這些字串上出錯
    if _contains_unencodable_text(body):
        return None

    helper.debug_print(f"Parsed Request Body: {body}")
    return body


def lambda_handler(event, context):
    """Lambda 入口點：根據 HTTP path 路由至對應 handler

    處理順序：
    1. 清空 log list：每次呼叫一開始先 `helper.clear_logs()`，所有事件都會經過，
       包括 worker 事件、CORS preflight、找不到路由、請求內容格式錯誤
    2. 非同步 worker 模式（_async_worker 標記）：交給 workers.dispatch 依 _worker_type 分派，
       並傳入這次呼叫的 context；只執行 WORKER_TYPES 裡的類型（目前只有 photos），沒帶時當成 photos；
       不在 WORKER_TYPES 裡或不認得的類型（包括 package，它由打包服務函式執行）
       忽略並印出 worker_event_ignored 紀錄
    3. CORS preflight（OPTIONS）：直接回傳 preflight 回應
    4. 查路由（API Gateway v2 rawPath + method）：找不到回 404，這時不解析請求內容
    5. 解析並檢查請求內容：格式不合法（包括字串無法以 UTF-8 編碼）回 400（固定訊息），不再往下處理
    6. 以解析後的請求內容呼叫路由對應的 handler

    Args:
        event: Lambda event（API Gateway 請求或非同步 worker 呼叫）
        context: Lambda context
    """
    # 1. 清空 log list（收集紀錄的清單）：Lambda 會重複使用同一個執行環境，
    #    這份清單放在模組最外層（程式載入時建立一次，之後每次呼叫都共用），所以會跨呼叫保留。
    #    每次呼叫一開始先清空，清單就只會有這一次呼叫的紀錄，不會越積越多。
    #    背景 worker 開始時也會再清一次，所以寫進 S3 的 log 檔只有 worker 自己的紀錄。
    helper.clear_logs()
    helper.debug_print(f"Event: {event}")

    # 2. 非同步 worker 模式（被自己 async invoke）：交給 workers.dispatch，只執行這個入口負責的類型（photos）；
    #    其他類型的事件忽略並印出 worker_event_ignored 紀錄，不寫 S3、不呼叫函式、不拋錯
    if isinstance(event, dict) and "_async_worker" in event:
        workers.dispatch(event, WORKER_TYPES, context)
        return

    # 3. Path-based routing（API Gateway v2）
    path, method = extract_route_info(event)

    # CORS preflight 處理
    if method == "OPTIONS":
        return build_cors_preflight()

    # 4. 先查路由：路徑不存在就回 404，不管請求內容寫了什麼都不去解析
    handler = find_handler(path, method)
    if handler is None:
        return build_response(404, {"error": f"未知的路徑: {path}"})

    # 5. 路由存在才解析請求內容：格式不合法就回 400，不會走到任何 action 的處理
    body = _read_request_body(event)
    if body is None:
        return build_response(400, {"error": _MALFORMED_BODY_MESSAGE})

    # 6. 交給路由的 handler 處理；handler 之後的錯誤照舊往外拋，不在這裡攔截
    return handler(body=body, event=event, context=context)
