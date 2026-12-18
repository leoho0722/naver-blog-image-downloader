"""Lambda 入口點：先查路由，路由存在就把事件原樣交給對應的路由模組處理，入口自己不讀請求內容"""

from typing import Any

import extraction.naver  # noqa: F401 — 匯入擷取模組，觸發 @worker("photos") 的註冊
import helper
import routes.photos  # noqa: F401 — 匯入照片路由模組，觸發 @route 裝飾器註冊
import workers
from response_builder import build_cors_preflight, build_response
from router import extract_route_info, find_handler, is_http_api_event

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


def _describe_event(event: Any) -> str:
    """把 Lambda 收到的事件整理成一行摘要，入口只記這一行，不記事件本身

    事件可能帶使用者的整個請求（本文、標頭、帳號 ID、使用者的 IP、網址），正式環境開著 DEBUG_MODE，
    記下事件等於把這些內容印進 CloudWatch，所以摘要只留下判斷「這次呼叫是什麼」所需要的最少資訊：
    - 帶 _async_worker 標記的 dict（背景 worker 事件）：_worker_type 是字串時記它，否則寫「沒有可用的類型」；
      job_id 與 package_id 各自是字串時才記
    - API Gateway 的 HTTP 請求（router.is_http_api_event 為真）：requestContext.http.method 與 rawPath 各自是字串時才記，
      不記 rawQueryString
    - 其他事件：只記事件的型別名稱，例如 dict、list
    不記本文、標頭、requestContext 的其他欄位（帳號 ID、sourceIp 等）、pathParameters、queryStringParameters、cookies，
    也不記事件的其他鍵。

    不論事件是什麼型別或內容多奇怪，這個函式都不會拋出例外：只讀取少數欄位，每個值都先確認是字串才使用；
    刻意不用 router.extract_route_info，它遇到不是 API Gateway 格式的事件可能拋錯（#116，留到 change 06 處理）。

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

    if is_http_api_event(event):
        request_texts = _string_fields_text(
            {"method": event["requestContext"]["http"].get("method"), "rawPath": event.get("rawPath")}
        )
        return "事件摘要：API Gateway 請求" + "".join(f"，{text}" for text in request_texts)

    return f"事件摘要：其他事件，型別是 {type(event).__name__}"


def lambda_handler(event, context):
    """Lambda 入口點：根據 HTTP path 路由至對應 handler

    照片函式現在只轉送 POST /api/photos（交給任務服務決定怎麼回答，見 routes.photos）與執行擷取 worker，
    入口不讀請求的本文與標頭，所以不再有「請求內容格式錯誤」的 400；請求內容的檢查都在任務服務。
    入口也不把事件本身記進 log：debug 輸出只記一行事件摘要（見 _describe_event），避免把使用者的整個請求印進 CloudWatch。

    處理順序：
    1. 清空 log list：每次呼叫一開始先 `helper.clear_logs()`，所有事件都會經過，
       包括 worker 事件、CORS preflight 與找不到路由；清空之後，以 `helper.debug_print` 記下剛好一筆事件摘要
    2. 非同步 worker 模式（_async_worker 標記）：交給 workers.dispatch 依 _worker_type 分派，
       並傳入這次呼叫的 context；只執行 WORKER_TYPES 裡的類型（目前只有 photos），沒帶時當成 photos；
       不在 WORKER_TYPES 裡或不認得的類型（包括 package，它由打包服務函式執行）
       忽略並印出 worker_event_ignored 紀錄
    3. CORS preflight（OPTIONS）：直接回傳 preflight 回應
    4. 查路由（API Gateway v2 rawPath + method）：找不到回 404，這時不讀請求內容，也不呼叫任何函式
    5. 把原始事件與 context 原樣交給路由對應的 handler，不先讀、不先檢查請求內容

    Args:
        event: Lambda event（API Gateway 請求或非同步 worker 呼叫）
        context: Lambda context
    """
    # 1. 清空 log list（收集紀錄的清單）：Lambda 會重複使用同一個執行環境，
    #    這份清單放在模組最外層（程式載入時建立一次，之後每次呼叫都共用），所以會跨呼叫保留。
    #    每次呼叫一開始先清空，清單就只會有這一次呼叫的紀錄，不會越積越多。
    #    背景 worker 開始時也會再清一次，所以寫進 S3 的 log 檔只有 worker 自己的紀錄。
    helper.clear_logs()
    # 只記事件摘要，不記事件本身：事件帶著使用者的整個請求（本文、標頭、帳號 ID、使用者的 IP、網址）
    helper.debug_print(_describe_event(event))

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

    # 5. 路由存在就把事件原樣交給 handler：不讀本文、不讀標頭，請求內容的規則由任務服務決定；
    #    handler 之後的錯誤照舊往外拋，不在這裡攔截
    return handler(event=event, context=context)
