"""輕量級路由器：登記並查找 HTTP path + method 對應的 handler（執行 handler 由呼叫端負責）"""

from collections.abc import Callable
from typing import Any

_routes: dict[tuple[str, str], Callable] = {}


def route(path: str, method: str = "POST"):
    """路由裝飾器：註冊 (path, method) → handler 映射

    Args:
        path (str): HTTP 路徑（如 /api/photos）
        method (str): HTTP 方法（預設 POST）

    Returns:
        裝飾器函式
    """

    def decorator(func):
        _routes[(path.rstrip("/"), method.upper())] = func
        return func

    return decorator


def find_handler(path: str, method: str) -> Callable | None:
    """查找匹配 (path, method) 的 handler，只查找、不執行

    路徑會先去掉結尾的 /、方法會轉成大寫再比對，和 route 裝飾器登記時的規則一致。

    Args:
        path (str): HTTP 路徑
        method (str): HTTP 方法

    Returns:
        登記的 handler 函式，找不到匹配路由則回傳 None
    """
    return _routes.get((path.rstrip("/"), method.upper()))


def extract_route_info(event: dict) -> tuple[str, str]:
    """從 API Gateway v2 (HTTP API) event 提取 HTTP path 與 method

    自動移除 rawPath 中的 stage 前綴（如 /default/api/photos → /api/photos）。

    Args:
        event (dict): Lambda event

    Returns:
        (path, method) tuple，無法辨識格式時回傳 ("", "")
    """
    if "requestContext" in event and "http" in event.get("requestContext", {}):
        rc_http = event["requestContext"]["http"]
        path = event.get("rawPath", "")
        method = rc_http.get("method", "")

        # rawPath 含 stage 前綴（如 /default/api/photos），需移除
        stage = event["requestContext"].get("stage", "")
        if stage and path.startswith(f"/{stage}/"):
            path = path[len(f"/{stage}") :]

        return path, method

    return "", ""


def is_http_api_event(event: Any) -> bool:
    """判斷事件是不是 API Gateway（HTTP API）送來的 HTTP 請求

    任務服務與打包服務的入口用它分辨兩種事件：一種是 API Gateway 送來的 HTTP 請求（事件裡有 requestContext.http），
    另一種是其他函式送來的內部請求（例如 {"op": "get", ...}）或背景 worker 事件。內部請求與 worker 事件都沒有
    requestContext，所以回傳 False，交給各自的內部 API 或 worker 處理。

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
