"""輕量級路由器：登記並查找 HTTP path + method 對應的 handler（執行 handler 由呼叫端負責）"""

from collections.abc import Callable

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
