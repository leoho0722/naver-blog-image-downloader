"""Lambda 入口點：路由分派至各路由模組"""

import json

import extraction.naver  # noqa: F401 — 匯入擷取模組，觸發 @worker("photos") 的註冊
import helper
import routes  # noqa: F401 — 匯入路由模組，觸發 @route 裝飾器註冊
import workers
from response_builder import build_cors_preflight, build_response
from router import dispatch, extract_route_info

# 這支函式的入口負責執行的背景 worker 類型：只有 photos（擷取 worker）；
# 打包 worker 由打包服務函式執行，這個入口不載入它，
# 收到 package 事件時和其他不認得的類型一樣，忽略並印出 worker_event_ignored 紀錄；
# 不在這個集合裡的 worker 事件都會被忽略並印出紀錄，避免註冊表裡別的 worker 被這個入口誤執行
WORKER_TYPES = frozenset({"photos"})


def _parse_request_body(event) -> dict:
    """解析 API Gateway 或 Lambda 直接呼叫的 event，回傳 body dict

    支援三種輸入格式：JSON 字串、含 body 欄位的 API Gateway event、純 dict。

    Args:
        event: Lambda event，可能是 str、dict 或含 body 的 API Gateway 格式

    Returns:
        解析後的請求 body dict
    """
    if isinstance(event, str):
        event = json.loads(event or "{}")

    if not isinstance(event, dict):
        return {}

    helper.debug_print(f"Raw Event: {event}")

    if "body" in event:
        body = event["body"]
        if isinstance(body, str):
            body = json.loads(body or "{}")
        elif not isinstance(body, dict):
            body = {}
        helper.debug_print(f"Parsed Request Body: {body}")
        return body

    return event


def lambda_handler(event, context):
    """Lambda 入口點：根據 HTTP path 路由至對應 handler

    路由優先順序：
    1. 非同步 worker 模式（_async_worker 標記）：交給 workers.dispatch 依 _worker_type 分派，
       只執行 WORKER_TYPES 裡的類型（目前只有 photos），沒帶時當成 photos；
       不在 WORKER_TYPES 裡或不認得的類型（包括 package，它由打包服務函式執行）
       忽略並印出 worker_event_ignored 紀錄
    2. Path-based routing（API Gateway v2 rawPath）

    Args:
        event: Lambda event（API Gateway 請求或非同步 worker 呼叫）
        context: Lambda context
    """
    helper.debug_print(f"Event: {event}")

    # 1. 非同步 worker 模式（被自己 async invoke）：交給 workers.dispatch，只執行這個入口負責的類型（photos）；
    #    其他類型的事件忽略並印出 worker_event_ignored 紀錄，不寫 S3、不呼叫函式、不拋錯
    if isinstance(event, dict) and "_async_worker" in event:
        workers.dispatch(event, WORKER_TYPES)
        return

    # 2. Path-based routing（API Gateway v2）
    path, method = extract_route_info(event)

    # CORS preflight 處理
    if method == "OPTIONS":
        return build_cors_preflight()

    body = _parse_request_body(event)

    result = dispatch(path, method, body, event, context)
    if result is None:
        return build_response(404, {"error": f"未知的路徑: {path}"})
    return result
