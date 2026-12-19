"""輕量級路由器：從 API Gateway 事件取出路徑與路由資訊，並依路由鍵交給路由表裡的處理函式

只有任務服務與打包服務的入口使用（照片函式不服務任何 API 路由，也不匯入這個模組）。
服務入口用 answer_by_route_key：依 API Gateway 事件的 routeKey 交給路由表裡的處理函式；
找不到時回 404，並以 helper.log_event 印出一行紀錄。路由表由各路由模組自己定義（routes.jobs、routes.packages 的 _ROUTES）。
"""

from collections.abc import Callable, Mapping
from typing import Any

import helper
from response_builder import build_response


def extract_route_info(event: Any) -> tuple[str, str]:
    """從 API Gateway v2 (HTTP API) event 提取 HTTP path 與 method

    自動移除 rawPath 中的 stage 前綴（如 /default/api/photos → /api/photos）。
    事件的形狀不可信，這個函式不論事件是什麼都不會拋出例外，規則如下：
    - event、event["requestContext"]、event["requestContext"]["http"] 其中任何一層不是 dict，回傳 ("", "")。
    - rawPath 不是字串時路徑是 ""；http 裡的 method 不是字串時方法是 ""，另一項照常取出。
    - requestContext 的 stage 是非空字串，而且路徑以 /<stage>/ 開頭時，去掉 /<stage>；stage 不是字串就當成沒有 stage。

    Args:
        event (Any): Lambda 事件，型別不固定，可能是 dict、清單、字串或 None

    Returns:
        (path, method) tuple，無法辨識格式時回傳 ("", "")
    """
    if not isinstance(event, dict):
        return "", ""
    request_context = event.get("requestContext")
    if not isinstance(request_context, dict):
        return "", ""
    http_info = request_context.get("http")
    if not isinstance(http_info, dict):
        return "", ""

    raw_path = event.get("rawPath")
    path = raw_path if isinstance(raw_path, str) else ""
    method = http_info.get("method")
    if not isinstance(method, str):
        method = ""

    # rawPath 含 stage 前綴（如 /default/api/photos），需移除
    stage = request_context.get("stage")
    if isinstance(stage, str) and stage and path.startswith(f"/{stage}/"):
        path = path[len(f"/{stage}") :]

    return path, method


def is_http_api_event(event: Any) -> bool:
    """判斷事件是不是 API Gateway（HTTP API）送來的 HTTP 請求

    任務服務與打包服務的入口用它分辨 API Gateway 送來的 HTTP 請求（事件裡有 requestContext.http）與其他事件。
    其他函式送來的內部請求（例如 {"op": "get_packageable", ...}）與背景 worker 事件都沒有 requestContext，所以回傳 False：
    任務服務把內部請求交給自己的內部 API；打包服務把 worker 事件交給 worker，其餘事件一律忽略。

    不論事件是什麼型別都不會拋出例外：只要其中任何一層不是 dict，就直接回傳 False。

    Args:
        event (Any): Lambda 收到的事件，型別不固定，可能是 dict、清單、字串或 None

    Returns:
        事件是 dict、requestContext 也是 dict，而且其中的 http 也是 dict 時回傳 True，其他情況回傳 False
    """
    if not isinstance(event, dict):
        return False
    request_context = event.get("requestContext")
    if not isinstance(request_context, dict):
        return False
    return isinstance(request_context.get("http"), dict)


def path_parameter(event: Any, name: str) -> str | None:
    """取出 API Gateway 事件路徑參數裡的某個值（例如 GET /api/jobs/{job_id} 的 job_id），只接受非空字串

    API Gateway 會把路徑裡 {} 包起來的部分放進事件的 pathParameters。任務與打包的路由都靠它取得識別碼，
    所以放在共用的路由器裡。事件的形狀不可信，這個函式不論收到什麼都不會拋出例外：
    事件不是 dict、沒有 pathParameters、pathParameters 不是 dict、沒有這個名稱，
    或值不是字串、是空字串，一律回傳 None，讓呼叫端當成「缺少識別碼」處理。

    Args:
        event (Any): Lambda 收到的事件，型別不固定
        name (str): 路徑參數的名稱，例如 "job_id"

    Returns:
        路徑參數的值（非空字串）；其他情況一律回傳 None
    """
    if not isinstance(event, dict):
        return None
    parameters = event.get("pathParameters")
    if not isinstance(parameters, dict):
        return None
    value = parameters.get(name)
    if isinstance(value, str) and value:
        return value
    return None


def answer_by_route_key(event: Any, context: Any, route_table: Mapping[str, Callable[[dict, Any], dict]]) -> dict:
    """依 API Gateway（HTTP API）事件的 routeKey 交給路由表裡的處理函式；找不到時回 404 並印出一筆紀錄

    routeKey 是字串而且在路由表裡，就呼叫對應的處理函式，原樣回傳它的結果。否則（routeKey 不是字串，或不在路由表裡）：
    - 以 helper.log_event 印一行 {"event": "http_route_unknown", "route_key": <事件裡原本的 routeKey>}，值不轉型。
    - 回 404 {"error": "未知的路徑: <path>"}，path 是 extract_route_info 取得、去掉 stage 前綴的請求路徑。
    - 不呼叫任何處理函式，這個 404 也不帶 Cache-Control。

    Args:
        event (Any): API Gateway 事件，呼叫端已確認它是 HTTP 請求（見 is_http_api_event）；不是 dict 時當成沒有 routeKey
        context (Any): Lambda context，找到處理函式時原樣交給它
        route_table (Mapping[str, Callable[[dict, Any], dict]]): 路由表，鍵是路由鍵（例如 "GET /api/jobs/{job_id}"），值是處理函式

    Returns:
        API Gateway 回應 dict：找到時是處理函式的回傳值，找不到時是 404
    """
    route_key = event.get("routeKey") if isinstance(event, dict) else None
    # 先確認是字串再查表：dict.get 遇到清單、dict 這類不能當鍵的值會拋出 TypeError
    handler = route_table.get(route_key) if isinstance(route_key, str) else None
    if handler is not None:
        return handler(event, context)

    # API Gateway 只會送出模板設定的路由，走到這裡代表模板與程式的路由名稱對不上。
    # 這種 404 屬於 4xx，不會進錯誤監控，這一筆紀錄就是唯一的線索，所以一定要印
    path, _ = extract_route_info(event)
    helper.log_event({"event": "http_route_unknown", "route_key": route_key})
    return build_response(404, {"error": f"未知的路徑: {path}"})
