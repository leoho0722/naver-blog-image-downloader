"""打包服務的 HTTP 路由：POST /api/packages 建立打包，GET /api/packages/{package_id} 查詢打包狀態

這個模組只由打包服務的入口（packager_app）載入，照片函式與任務服務都不載入它。
API Gateway 送來的 HTTP 請求交給 handle_http_event，依事件的 routeKey 找到處理函式。
處理函式在同一個行程直接呼叫打包規則（packager.service 的 request_package 與 get_status），
再把規則的結果與拋出的例外轉成 HTTP 回應，中間沒有請求與回應的信封。
HTTP 狀態碼與回應內容只在這個模組決定（打包規則 packager 不碰 HTTP），對照如下：

- request_package 成功：快取命中（cached 為 True）回 200，帶 package_id、status、download_url、file_count、file_size；
  新建立打包（cached 為 False）回 202，只帶 package_id 與 status
- InvalidIndicesError（indices 有帶但不是整數陣列）回 400「照片選擇格式錯誤，請重新選擇照片後再試一次。」
- JobNotFoundError（任務不存在）回 404「任務不存在」
- JobNotReadyError（任務尚未完成或已失敗）回 409，訊息由 packager.service.rejection_message 依任務種類與狀態決定
- MalformedJobError（任務資料格式錯誤）回 500「任務資料格式錯誤，無法打包。」，並以 helper.debug_print 記下原因
- workers.ServiceThrottledError（任務服務沒有並行名額，只有 POST 會遇到）回 503「打包服務忙碌中，請稍後再試。」，
  並以 helper.debug_print 記下原因；這時還沒查快取、沒建立打包、沒派送 worker
- get_status 成功：依打包狀態回 200（已完成時帶下載網址、檔案數與大小，處理中只帶 package_id 與 status）或 500（已失敗，帶 error）
- PackageNotFoundError（打包不存在，只有 GET 會遇到）回 404「打包任務不存在」
- 其他例外（例如 S3 的 AccessDenied，或任務服務執行失敗、回傳的內容不是預期的形狀）不攔截，
  讓這次呼叫以函式錯誤結束，呼叫端與錯誤監控才看得到

驗證順序：POST 先檢查請求內容與 job_id，再呼叫打包規則；規則自己先驗證 indices 格式，再向任務服務確認任務能不能打包，
所以格式錯誤的 indices 不會呼叫任務服務。GET 路由的每個回應多帶 Cache-Control: no-store，POST 路由不帶。

匯入的模組：helper、data_models、jobs.errors、packager.service、request_body、response_builder、router、workers
與標準函式庫，不匯入 jobs.service、jobs.repository（打包服務不載入任務規則與任務儲存）、routes.jobs，
也不匯入 extraction 底下的模組（打包服務不載入擷取程式），這一點由 tests/test_architecture_boundaries.py 看守。

未知路由的處理（回 404 與 http_route_unknown 紀錄）由 router.answer_by_route_key 負責，這個模組只管自己的路由表 _ROUTES。
"""

from collections.abc import Callable
from typing import Any

import helper
from data_models import PackageStatus
from jobs.errors import JobNotFoundError, JobNotReadyError, MalformedJobError
from packager import service
from request_body import MALFORMED_BODY_MESSAGE, read_request_body
from response_builder import build_response
from router import answer_by_route_key, path_parameter
from workers import ServiceThrottledError

# 打包路由的處理函式型別：接收 API Gateway 事件與 Lambda context，回傳 API Gateway 回應 dict
_RouteHandler = Callable[[dict, Any], dict]

# 查詢回應要額外帶的標頭：Cache-Control: no-store 告訴瀏覽器與中間的快取不要保存這個回應。
# 打包狀態會一直變（處理中、已完成、已失敗），已完成時的下載連結也只在一段時間內有效，
# 若瀏覽器或中間的快取重用舊回應，畫面就會停在舊進度，或拿到過期的下載連結。
# 這個常數只讀不改：build_response 會複製一份再加進回應，任何程式都不該修改它，
# 否則同一個執行環境之後的所有回應都會被影響
_NO_STORE_HEADERS = {"Cache-Control": "no-store"}

# 錯誤訊息：照片選擇（indices）有帶但不是整數陣列，回 400 時給使用者看
_INVALID_INDICES_MESSAGE = "照片選擇格式錯誤，請重新選擇照片後再試一次。"

# 錯誤訊息：找不到指定的任務，回 404 時給使用者看
_JOB_NOT_FOUND_MESSAGE = "任務不存在"

# 錯誤訊息：找不到指定的打包任務，回 404 時給使用者看
_PACKAGE_NOT_FOUND_MESSAGE = "打包任務不存在"


def _pending_body(package: service.PackageView) -> dict:
    """組出「新建立或處理中」的回應內容：只帶 package_id 與 status

    Args:
        package (service.PackageView): 打包規則回傳的打包樣貌

    Returns:
        dict: 回應內容
    """
    return {"package_id": package.package_id, "status": package.status}


def _completed_body(package: service.PackageView) -> dict:
    """組出「已完成」（含快取命中）的回應內容：帶 package_id、status、下載網址、檔案數與檔案大小

    Args:
        package (service.PackageView): 打包規則回傳的打包樣貌

    Returns:
        dict: 回應內容
    """
    return {
        "package_id": package.package_id,
        "status": package.status,
        "download_url": package.download_url,
        "file_count": package.file_count,
        "file_size": package.file_size,
    }


def _failed_body(package: service.PackageView) -> dict:
    """組出「已失敗」的回應內容：帶 package_id、status 與失敗原因 error

    Args:
        package (service.PackageView): 打包規則回傳的打包樣貌

    Returns:
        dict: 回應內容
    """
    return {"package_id": package.package_id, "status": package.status, "error": package.error}


def _request_package_response(result: service.PackageRequestResult) -> dict:
    """把 request_package 成功的結果轉成 HTTP 回應：快取命中回 200，新建立打包回 202

    Args:
        result (service.PackageRequestResult): 打包規則回傳的結果，cached 表示有沒有命中快取

    Returns:
        API Gateway 回應 dict，不帶 Cache-Control
    """
    if result.cached:
        return build_response(200, _completed_body(result.package))

    return build_response(202, _pending_body(result.package))


def _package_status_response(package: service.PackageView) -> dict:
    """把 get_status 成功的結果轉成 HTTP 回應：依打包狀態回 200 或 500，每個回應都帶 Cache-Control: no-store

    已完成回 200 與完整內容；已失敗回 500 與失敗原因；其他狀態（處理中）回 200，只帶 package_id 與 status。

    Args:
        package (service.PackageView): 打包規則回傳的打包樣貌

    Returns:
        API Gateway 回應 dict
    """
    if package.status == PackageStatus.COMPLETED:
        return build_response(200, _completed_body(package), extra_headers=_NO_STORE_HEADERS)

    if package.status == PackageStatus.FAILED:
        return build_response(500, _failed_body(package), extra_headers=_NO_STORE_HEADERS)

    return build_response(200, _pending_body(package), extra_headers=_NO_STORE_HEADERS)


def _handle_package_create(event: dict, context: Any) -> dict:
    """處理 POST /api/packages：先檢查請求內容與 job_id，再請打包規則建立或重用打包

    檢查順序：請求內容不是合法的 JSON 物件時回 400（訊息固定，不帶回請求裡的任何文字）；
    job_id 缺少、不是字串或是空字串時回 400「缺少 job_id 參數」。兩種 400 都不呼叫打包規則，所以不讀寫任何 S3 物件、
    不呼叫任何 Lambda。請求內容裡 job_id 與 indices 以外的欄位一律忽略。
    通過檢查後，把 job_id 與請求內容裡的 indices（沒帶時是 None，代表打包全部照片）原樣交給打包規則，
    indices 的格式由打包規則驗證，這裡不自己驗證或轉換，格式錯誤的回應才只有打包規則這一處決定。
    規則拋出的例外轉成哪個回應，見模組說明的對照。這個路由的回應不帶 Cache-Control。

    Args:
        event (dict): API Gateway 事件，請求內容在 body
        context (Any): Lambda context，原樣交給打包規則；打包規則派送打包 worker 時要用它的函式 ARN

    Returns:
        API Gateway 回應 dict（HTTP 200 快取命中 / HTTP 202 新任務 / 400/404/409/500/503 規則失敗，只帶 error）

    Raises:
        workers.ServiceInvocationError: 任務服務執行失敗、回傳的內容不是預期的形狀或錯誤代號不認得
        RuntimeError: 環境變數 JOB_SERVICE_FUNCTION_NAME 沒設定
        botocore.exceptions.ClientError: 讀寫 S3 失敗（例如 AccessDenied）
    """
    body = read_request_body(event)
    if body is None:
        return build_response(400, {"error": MALFORMED_BODY_MESSAGE})

    job_id = body.get("job_id")
    if not isinstance(job_id, str) or job_id == "":
        return build_response(400, {"error": "缺少 job_id 參數"})

    try:
        result = service.request_package(job_id, body.get("indices"), context)
    except service.InvalidIndicesError:
        return build_response(400, {"error": _INVALID_INDICES_MESSAGE})
    except JobNotFoundError:
        return build_response(404, {"error": _JOB_NOT_FOUND_MESSAGE})
    except JobNotReadyError as error:
        # 任務尚未完成或已失敗（AI 任務含逾期收斂一直被搶先），依任務種類與已保存的狀態決定訊息
        return build_response(409, {"error": service.rejection_message(error.status, is_ai=error.is_ai)})
    except MalformedJobError as error:
        # 任務文件的欄位無法解析（例如 expires_at）：不查快取、不派送 worker，也不回傳打包狀態
        helper.debug_print(f"任務 {job_id} 的資料格式錯誤: {error}")
        return build_response(500, {"error": service.PACKAGE_MALFORMED_MESSAGE})
    except ServiceThrottledError as error:
        # 任務服務沒有並行名額，這次呼叫沒有執行：不查快取、不建立打包、不派送 worker。
        # 稍後重送同一個請求有機會成功；其他服務層的失敗不在這裡處理，讓這次呼叫以函式錯誤結束
        helper.debug_print(f"任務服務被節流: {error}")
        return build_response(503, {"error": service.PACKAGE_BUSY_MESSAGE})

    return _request_package_response(result)


def _handle_package_status(event: dict, context: Any) -> dict:
    """處理 GET /api/packages/{package_id}：從路徑參數取出打包識別碼，查詢打包狀態

    不讀請求內容（body 是什麼都不管）。識別碼缺少、不是字串或是空字串時回 400「缺少 package_id 參數」，
    這時不呼叫打包規則，所以不讀寫任何 S3 物件、不呼叫任何 Lambda；其餘交給打包規則查詢；
    打包已過期限而仍是處理中時，打包規則會先以條件寫入把打包文件改成 1004 的失敗再回答（回 500），
    所以這條路由可能寫入 S3；查不到打包回 404。每個回應（含 400 與錯誤回應）都帶 Cache-Control: no-store。

    Args:
        event (dict): API Gateway 事件，識別碼在 pathParameters.package_id
        context (Any): Lambda context；查詢打包狀態用不到它，只為了和其他路由的處理函式介面一致

    Returns:
        API Gateway 回應 dict（HTTP 200 含打包狀態，已完成時加上下載網址、檔案數與大小；打包失敗回 500 並加上 error；
        查不到打包回 404，只帶 error）

    Raises:
        botocore.exceptions.ClientError: 讀寫 S3 失敗（例如 AccessDenied；收斂過了期限的打包時會寫入打包文件）
    """
    package_id = path_parameter(event, "package_id")
    if package_id is None:
        return build_response(400, {"error": "缺少 package_id 參數"}, extra_headers=_NO_STORE_HEADERS)

    try:
        package = service.get_status(package_id)
    except service.PackageNotFoundError:
        return build_response(404, {"error": _PACKAGE_NOT_FOUND_MESSAGE}, extra_headers=_NO_STORE_HEADERS)

    return _package_status_response(package)


# 打包服務的路由表：API Gateway 事件的 routeKey（例如 "POST /api/packages"）對應到處理函式。
# API Gateway 只會把模板設定的路由送進來，所以找不到對應就代表模板與這張表的路由名稱對不上
_ROUTES: dict[str, _RouteHandler] = {
    "POST /api/packages": _handle_package_create,
    "GET /api/packages/{package_id}": _handle_package_status,
}


def handle_http_event(event: dict, context: Any) -> dict:
    """處理 API Gateway（HTTP API）送給打包服務的請求，依事件的 routeKey 交給本模組路由表 _ROUTES 的處理函式

    找到處理函式就呼叫它，回傳它的結果。找不到（routeKey 不是字串，或不在 _ROUTES 裡）時的處理，由
    router.answer_by_route_key 負責：回 404 `{"error": "未知的路徑: <path>"}`、以 helper.log_event 印出
    http_route_unknown 紀錄、不呼叫打包規則、不讀任何 S3 物件，這個 404 不需要 Cache-Control。
    routeKey 或 pathParameters 缺少、型別不對，以及請求內容不合格時都不會拋出例外，而是回 404 或 400；
    未知路由的請求路徑由 router.extract_route_info 取得，API Gateway 送來的事件一定帶字串的 rawPath。

    Args:
        event (dict): API Gateway 事件，呼叫端已確認它是 HTTP 請求（router.is_http_api_event）
        context (Any): Lambda context，原樣交給處理函式

    Returns:
        API Gateway 回應 dict
    """
    return answer_by_route_key(event, context, _ROUTES)
