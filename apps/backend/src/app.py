"""Lambda 入口點：先查路由，路由存在才檢查請求內容，再交給對應的路由模組處理"""

import extraction.naver  # noqa: F401 — 匯入擷取模組，觸發 @worker("photos") 的註冊
import helper
import routes.photos  # noqa: F401 — 匯入照片路由模組，觸發 @route 裝飾器註冊
import workers
from request_body import MALFORMED_BODY_MESSAGE, read_request_body
from response_builder import build_cors_preflight, build_response
from router import extract_route_info, find_handler

# 這支函式的入口負責執行的背景 worker 類型：只有 photos（擷取 worker）；
# 打包 worker 由打包服務函式執行，這個入口不載入它，
# 收到 package 事件時和其他不認得的類型一樣，忽略並印出 worker_event_ignored 紀錄；
# 不在這個集合裡的 worker 事件都會被忽略並印出紀錄，避免註冊表裡別的 worker 被這個入口誤執行
WORKER_TYPES = frozenset({"photos"})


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
    body = read_request_body(event)
    if body is None:
        return build_response(400, {"error": MALFORMED_BODY_MESSAGE})

    # 6. 交給路由的 handler 處理；handler 之後的錯誤照舊往外拋，不在這裡攔截
    return handler(body=body, event=event, context=context)
