"""任務服務的 HTTP 路由：GET /api/jobs/{job_id}，查詢任務進度

這個模組只由任務服務的入口（job_service_app）載入，照片函式與打包服務都不載入它。
API Gateway 送來的 HTTP 請求交給 handle_http_event，依事件的 routeKey 找到處理函式；
任務進度的回應對照與照片函式的 status action 共用 routes.job_responses，
所以新舊兩條路由對同一個任務一定回一樣的狀態碼與內容，差別只在新路由多帶 Cache-Control: no-store。

只匯入 helper、router、response_builder、routes.job_responses 與標準函式庫，
不匯入 routes.photos、routes.packages、routes.package_responses，也不匯入 packager 與 extraction 底下的模組：
任務服務只載入任務程式，這一點由 tests/test_architecture_boundaries.py 看守。
"""

from collections.abc import Callable
from typing import Any

import helper
from response_builder import build_response
from router import extract_route_info, path_parameter
from routes.job_responses import job_status_response

# 任務路由的處理函式型別：接收 API Gateway 事件與 Lambda context，回傳 API Gateway 回應 dict
_RouteHandler = Callable[[dict, Any], dict]

# 查詢回應要額外帶的標頭：Cache-Control: no-store 告訴瀏覽器與中間的快取不要保存這個回應。
# 任務進度會一直變（處理中、已完成、已失敗），若瀏覽器或中間的快取重用舊回應，畫面就會停在舊進度。
# 這個常數只讀不改：build_response 會複製一份再加進回應，任何程式都不該修改它，
# 否則同一個執行環境之後的所有回應都會被影響
_NO_STORE_HEADERS = {"Cache-Control": "no-store"}


def _handle_job_status(event: dict, context: Any) -> dict:
    """處理 GET /api/jobs/{job_id}：從路徑參數取出任務識別碼，查詢任務進度

    不讀請求內容（body 是什麼都不管）。識別碼缺少、不是字串或是空字串時回 400，不讀任何 S3 物件；
    其餘交給 routes.job_responses 查任務並轉成回應。每個回應（含 400 與錯誤回應）都帶 Cache-Control: no-store。

    Args:
        event (dict): API Gateway 事件，識別碼在 pathParameters.job_id
        context (Any): Lambda context，任務路由用不到，只為了和其他入口的處理函式介面一致

    Returns:
        API Gateway 回應 dict
    """
    job_id = path_parameter(event, "job_id")
    if job_id is None:
        return build_response(400, {"error": "缺少 job_id 參數"}, extra_headers=_NO_STORE_HEADERS)
    return job_status_response(job_id, extra_headers=_NO_STORE_HEADERS)


# 任務服務的路由表：API Gateway 事件的 routeKey（例如 "GET /api/jobs/{job_id}"）對應到處理函式。
# API Gateway 只會把模板設定的路由送進來，所以找不到對應就代表模板與這張表的路由名稱對不上
_ROUTES: dict[str, _RouteHandler] = {
    "GET /api/jobs/{job_id}": _handle_job_status,
}


def handle_http_event(event: dict, context: Any) -> dict:
    """處理 API Gateway（HTTP API）送給任務服務的請求，依事件的 routeKey 交給對應的處理函式

    routeKey 不是字串（例如事件沒有這個欄位）或不在路由表裡，都當成未知路由：
    回 404 `{"error": "未知的路徑: <path>"}`（path 是去掉 stage 前綴的請求路徑，與照片函式相同），
    並以 helper.log_event 印出一行 `{"event": "http_route_unknown", "route_key": <事件的 routeKey>}`，
    不呼叫任務規則、不讀任何 S3 物件。未知路由的 404 不需要 Cache-Control。
    routeKey 或 pathParameters 缺少、型別不對時都不會拋出例外，而是回 404 或 400；
    請求路徑沿用照片函式的 router.extract_route_info 取得，API Gateway 送來的事件一定帶字串的 rawPath。

    Args:
        event (dict): API Gateway 事件，呼叫端已確認它是 HTTP 請求（router.is_http_api_event）
        context (Any): Lambda context，原樣交給處理函式

    Returns:
        API Gateway 回應 dict
    """
    route_key = event.get("routeKey")
    # 先確認是字串再查表：dict.get 遇到清單、dict 這類不能當鍵的值會拋出 TypeError
    handler = _ROUTES.get(route_key) if isinstance(route_key, str) else None
    if handler is not None:
        return handler(event, context)

    # API Gateway 只會送出模板設定的路由，走到這裡代表模板與程式的路由名稱對不上。
    # 這種 404 屬於 4xx，不會進錯誤監控，這一筆紀錄就是唯一的線索，所以一定要印
    path, _ = extract_route_info(event)
    helper.log_event({"event": "http_route_unknown", "route_key": route_key})
    return build_response(404, {"error": f"未知的路徑: {path}"})
