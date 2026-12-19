"""Lambda 入口點：照片函式只執行擷取 worker，其他事件一律忽略，入口不服務任何 API 路由，也不讀請求內容"""

from typing import Any

import extraction.naver  # noqa: F401 — 匯入擷取模組，觸發 @worker("photos") 的註冊
import helper
import workers

# 這支函式的入口負責執行的背景 worker 類型：只有 photos（擷取 worker）；
# 打包 worker 由打包服務函式執行，這個入口不載入它，
# 收到 package 事件時和其他不認得的類型一樣，忽略並印出 worker_event_ignored 紀錄；
# 不在這個集合裡的 worker 事件都會被忽略並印出紀錄，避免註冊表裡別的 worker 被這個入口誤執行
WORKER_TYPES = frozenset({"photos"})


def _string_fields_text(values: dict[str, Any]) -> list[str]:
    """把「名稱對應值」的字典整理成「名稱='值'」的文字清單，只收值是字串的項目

    事件裡的欄位型別不可信（例如 job_id 可能是數字、清單或 None），值不是字串的項目直接略過，不放進摘要。
    字串用 repr 寫出（帶引號）：內容含換行或看不見的字元時會寫成跳脫文字，所以摘要一定只有一行；
    落單的代理字元（UTF-8 無法編碼的字元）也會寫成跳脫文字，印出摘要時 print 才不會拋出編碼錯誤。

    Args:
        values: 名稱對應值的字典，值是從事件裡取出來的，型別不固定

    Returns:
        值是字串的項目，依字典的順序排列，每一項是「名稱='值'」；沒有任何字串時是空清單
    """
    return [f"{name}={value!r}" for name, value in values.items() if isinstance(value, str)]


def _is_http_api_event(event: Any) -> bool:
    """判斷事件是不是 API Gateway（HTTP API）格式的 HTTP 請求，只給 _describe_event 決定摘要怎麼寫

    條件是事件、requestContext、requestContext 裡的 http 三層都是 dict。這是照片函式自己的檢查，
    不匯入 router：照片函式不服務路由，匯入鏈裡不能有 router（由 tests/test_architecture_boundaries.py 看守）。
    不論事件是什麼型別都不會拋出例外：只要其中任何一層不是 dict，就回傳 False。

    Args:
        event: Lambda 收到的事件，型別不固定，可能是 dict、清單、字串或 None

    Returns:
        三層都是 dict 時回傳 True，其他情況回傳 False
    """
    if not isinstance(event, dict):
        return False
    request_context = event.get("requestContext")
    if not isinstance(request_context, dict):
        return False
    return isinstance(request_context.get("http"), dict)


def _describe_event(event: Any) -> str:
    """把 Lambda 收到的事件整理成一行摘要，入口只記這一行，不記事件本身

    事件可能帶使用者的整個請求（本文、標頭、帳號 ID、使用者的 IP、網址），正式環境開著 DEBUG_MODE，
    記下事件等於把這些內容印進 CloudWatch，所以摘要只留下判斷「這次呼叫是什麼」所需要的最少資訊：
    - 帶 _async_worker 標記的 dict（背景 worker 事件）：_worker_type 是字串時記它，否則寫「沒有可用的類型」；
      job_id 與 package_id 各自是字串時才記
    - API Gateway 的 HTTP 請求（_is_http_api_event 為真）：requestContext.http.method 與 rawPath 各自是字串時才記，
      不記 rawQueryString
    - 其他事件：只記事件的型別名稱，例如 dict、list
    不記本文、標頭、requestContext 的其他欄位（帳號 ID、sourceIp 等）、pathParameters、queryStringParameters、cookies，
    也不記事件的其他鍵。

    不論事件是什麼型別或內容多奇怪，這個函式都不會拋出例外：只讀取少數欄位，每個值都先確認是字串才使用；
    照片函式不讀路由，所以不需要從事件取出路徑與方法，也不使用 router。

    Args:
        event: Lambda 收到的事件，型別不固定，可能是 dict、清單、字串或 None

    Returns:
        一行摘要文字，一定以「事件摘要：」開頭
    """
    if isinstance(event, dict) and "_async_worker" in event:
        worker_type = event.get("_worker_type")
        worker_type_text = (
            f"_worker_type={worker_type!r}" if isinstance(worker_type, str) else "_worker_type 沒有可用的類型"
        )
        identifier_texts = _string_fields_text({"job_id": event.get("job_id"), "package_id": event.get("package_id")})
        return "事件摘要：背景 worker 事件，" + "，".join([worker_type_text, *identifier_texts])

    if _is_http_api_event(event):
        request_texts = _string_fields_text(
            {"method": event["requestContext"]["http"].get("method"), "rawPath": event.get("rawPath")}
        )
        return "事件摘要：API Gateway 請求" + "".join(f"，{text}" for text in request_texts)

    return f"事件摘要：其他事件，型別是 {type(event).__name__}"


def lambda_handler(event, context):
    """Lambda 入口點：只把背景 worker 事件交給 workers.dispatch，其他事件一律忽略

    照片函式不服務任何 API 路由（API Gateway 的 POST /api/photos 直接交給任務服務），也不讀請求的本文與標頭，
    所以沒有路由查找、CORS preflight 與 HTTP 回應，也不匯入 router、routes、request_body、response_builder、storage、
    任務規則與打包程式（匯入鏈由 tests/test_architecture_boundaries.py 看守）。
    入口也不把事件本身記進 log：debug 輸出只記一行事件摘要（見 _describe_event），避免把使用者的整個請求印進 CloudWatch。

    處理順序：
    1. 清空 log list：每次呼叫一開始先 `helper.clear_logs()`，所有事件都會經過，
       包括 worker 事件與被忽略的事件；清空之後，以 `helper.debug_print` 記下剛好一筆事件摘要
    2. 非同步 worker 模式（事件是 dict 而且含 _async_worker 標記）：交給 workers.dispatch 依 _worker_type 分派，
       並傳入這次呼叫的 context；只執行 WORKER_TYPES 裡的類型（目前只有 photos），沒帶時當成 photos；
       不在 WORKER_TYPES 裡或不認得的類型（包括 package，它由打包服務函式執行）
       忽略並印出 worker_event_ignored 紀錄；回傳 None
    3. 其他事件（HTTP API 事件、不是 dict 的事件、requestContext 不是物件的事件、空物件等）：
       以 `helper.log_event` 印剛好一行 {"event": "event_ignored", "reason": "not_a_worker_event"}，
       這一行不受 DEBUG_MODE 影響，也不含事件的任何內容；回傳 None，不拋錯、不讀寫 S3、不呼叫任何函式

    Args:
        event: Lambda event，正常情況是非同步 worker 呼叫；其他事件（例如直接呼叫或設定錯誤送來的）會被忽略
        context: Lambda context，交給 workers.dispatch，擷取 worker 用它算完成期限

    Returns:
        一律回傳 None：照片函式沒有任何要回給呼叫端的內容
    """
    # 1. 清空 log list（收集紀錄的清單）：Lambda 會重複使用同一個執行環境，
    #    這份清單放在模組最外層（程式載入時建立一次，之後每次呼叫都共用），所以會跨呼叫保留。
    #    每次呼叫一開始先清空，清單就只會有這一次呼叫的紀錄，不會越積越多。
    #    背景 worker 開始時也會再清一次，所以寫進任務服務的擷取 log 只有 worker 自己的紀錄。
    helper.clear_logs()
    # 只記事件摘要，不記事件本身：事件帶著使用者的整個請求（本文、標頭、帳號 ID、使用者的 IP、網址）
    helper.debug_print(_describe_event(event))

    # 2. 非同步 worker 模式（任務服務派送擷取 worker 時送來的事件）：交給 workers.dispatch，只執行這個入口負責的類型（photos）；
    #    其他類型的事件忽略並印出 worker_event_ignored 紀錄，不寫 S3、不呼叫函式、不拋錯
    if isinstance(event, dict) and "_async_worker" in event:
        workers.dispatch(event, WORKER_TYPES, context)
        return None

    # 3. 其他事件一律忽略：只印這一行，讓直接呼叫或設定錯誤時有線索；印出的內容不含事件，因為事件可能帶使用者的網址
    helper.log_event({"event": "event_ignored", "reason": "not_a_worker_event"})
    return None
