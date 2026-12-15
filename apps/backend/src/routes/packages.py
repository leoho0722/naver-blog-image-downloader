"""打包服務的 HTTP 路由：POST /api/packages 建立打包，GET /api/packages/{package_id} 查詢打包狀態

這個模組只由打包服務的入口（packager_app）載入，照片函式與任務服務都不載入它。
API Gateway 送來的 HTTP 請求交給 handle_http_event，依事件的 routeKey 找到處理函式。
處理函式把請求整理成打包服務的內部請求（內容和照片函式經 packager.client 送出的完全相同），
在同一個行程直接交給 packager.api.handle_request 處理，再把結果交給 routes.package_responses 轉成 HTTP 回應。
這樣驗證順序、錯誤代號與 unavailable（任務服務被節流）都和照片函式看到的一樣，
新舊兩條路由對同一份存放資料一定回一樣的狀態碼與內容、做一樣的事
（建立或重用同一份打包、派送 worker 的次數相同）；差別只在 GET 路由的回應多帶 Cache-Control: no-store。

只匯入 helper、data_models、packager.api、request_body、response_builder、router、routes.package_responses
與標準函式庫，不匯入 routes.jobs、routes.job_responses（它會帶進 jobs.service）、routes.photos，
也不匯入 packager.client 與 extraction 底下的模組：打包服務不載入任務規則與任務儲存，也不載入擷取程式，
這一點由 tests/test_architecture_boundaries.py 看守。

未知路由的處理與 routes.jobs 相同：兩份小段重複是刻意的，等舊的 action 下架（#69）時再收成一種寫法。
"""

from collections.abc import Callable
from typing import Any

import helper
from data_models import PackagerOperation
from packager import api as packager_api
from request_body import MALFORMED_BODY_MESSAGE, read_request_body
from response_builder import build_response
from router import extract_route_info, path_parameter
from routes.package_responses import package_status_response, request_package_response

# 打包路由的處理函式型別：接收 API Gateway 事件與 Lambda context，回傳 API Gateway 回應 dict
_RouteHandler = Callable[[dict, Any], dict]

# 查詢回應要額外帶的標頭：Cache-Control: no-store 告訴瀏覽器與中間的快取不要保存這個回應。
# 打包狀態會一直變（處理中、已完成、已失敗），已完成時的下載連結也只在一段時間內有效，
# 若瀏覽器或中間的快取重用舊回應，畫面就會停在舊進度，或拿到過期的下載連結。
# 這個常數只讀不改：build_response 會複製一份再加進回應，任何程式都不該修改它，
# 否則同一個執行環境之後的所有回應都會被影響
_NO_STORE_HEADERS = {"Cache-Control": "no-store"}


def _handle_package_create(event: dict, context: Any) -> dict:
    """處理 POST /api/packages：先檢查請求內容與 job_id，再請打包規則建立或重用打包

    檢查順序：請求內容不是合法的 JSON 物件時回 400（訊息固定，不帶回請求裡的任何文字）；
    job_id 缺少、不是字串或是空字串時回 400「缺少 job_id 參數」。兩種 400 都不呼叫內部 API，所以不讀寫任何 S3 物件、
    不呼叫任何 Lambda。請求內容裡 job_id 與 indices 以外的欄位一律忽略。
    通過檢查後，把 job_id 與請求內容裡的 indices（沒帶時是 None，代表打包全部照片）原樣交給內部 API，
    indices 的格式由打包規則驗證，這裡不自己驗證或轉換，才不會與照片函式的 package action 回不一樣的結果。
    這個路由的回應不帶 Cache-Control。

    Args:
        event (dict): API Gateway 事件，請求內容在 body
        context (Any): Lambda context，原樣交給內部 API；打包規則派送打包 worker 時要用它的函式 ARN

    Returns:
        API Gateway 回應 dict（HTTP 200 快取命中 / HTTP 202 新任務 / 400/404/409/500/503 規則失敗，只帶 error）

    Raises:
        workers.ServiceInvocationError: 內部 API 回 bad_request、不認得的錯誤代號，或結果的形狀不對
    """
    body = read_request_body(event)
    if body is None:
        return build_response(400, {"error": MALFORMED_BODY_MESSAGE})

    job_id = body.get("job_id")
    if not isinstance(job_id, str) or job_id == "":
        return build_response(400, {"error": "缺少 job_id 參數"})

    result = packager_api.handle_request(
        {"op": PackagerOperation.REQUEST_PACKAGE, "job_id": job_id, "indices": body.get("indices")},
        context,
    )
    return request_package_response(result)


def _handle_package_status(event: dict, context: Any) -> dict:
    """處理 GET /api/packages/{package_id}：從路徑參數取出打包識別碼，查詢打包狀態

    不讀請求內容（body 是什麼都不管）。識別碼缺少、不是字串或是空字串時回 400「缺少 package_id 參數」，
    這時不呼叫內部 API，所以不讀寫任何 S3 物件、不呼叫任何 Lambda；其餘交給內部 API 查詢，
    再由 routes.package_responses 轉成回應。每個回應（含 400 與錯誤回應）都帶 Cache-Control: no-store。

    Args:
        event (dict): API Gateway 事件，識別碼在 pathParameters.package_id
        context (Any): Lambda context，原樣交給內部 API

    Returns:
        API Gateway 回應 dict（HTTP 200 含打包狀態，已完成時加上下載網址、檔案數與大小；打包失敗回 500 並加上 error；
        規則失敗（例如 404）只帶 error）

    Raises:
        workers.ServiceInvocationError: 內部 API 回 bad_request、不認得的錯誤代號，或結果的形狀不對
    """
    package_id = path_parameter(event, "package_id")
    if package_id is None:
        return build_response(400, {"error": "缺少 package_id 參數"}, extra_headers=_NO_STORE_HEADERS)

    result = packager_api.handle_request({"op": PackagerOperation.GET_PACKAGE, "package_id": package_id}, context)
    return package_status_response(result, extra_headers=_NO_STORE_HEADERS)


# 打包服務的路由表：API Gateway 事件的 routeKey（例如 "POST /api/packages"）對應到處理函式。
# API Gateway 只會把模板設定的路由送進來，所以找不到對應就代表模板與這張表的路由名稱對不上
_ROUTES: dict[str, _RouteHandler] = {
    "POST /api/packages": _handle_package_create,
    "GET /api/packages/{package_id}": _handle_package_status,
}


def handle_http_event(event: dict, context: Any) -> dict:
    """處理 API Gateway（HTTP API）送給打包服務的請求，依事件的 routeKey 交給對應的處理函式

    routeKey 不是字串（例如事件沒有這個欄位）或不在路由表裡，都當成未知路由：
    回 404 `{"error": "未知的路徑: <path>"}`（path 是去掉 stage 前綴的請求路徑，與照片函式相同），
    並以 helper.log_event 印出一行 `{"event": "http_route_unknown", "route_key": <事件的 routeKey>}`，
    不呼叫內部 API、不讀任何 S3 物件。未知路由的 404 不需要 Cache-Control。這段處理與 routes.jobs 相同。
    routeKey 或 pathParameters 缺少、型別不對，以及請求內容不合格時都不會拋出例外，而是回 404 或 400；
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
