"""打包內部 API 結果的回應對照：把打包服務回傳的結果物件轉成 HTTP 回應

照片函式的 package／package_status action，與打包服務的 POST /api/packages、
GET /api/packages/{package_id} 共用這一份對照，新舊路由才不會回不一樣的狀態碼與內容。
HTTP 狀態碼與回應內容只在這個檔案決定：
打包服務回報的錯誤代號對應到哪個狀態碼，集中在 PACKAGE_ERROR_STATUS_CODES 這一張表。

這個模組只匯入 response_builder、data_models 與 workers，不能匯入 packager 與 jobs 底下的任何模組
（包括 packager.api、packager.service、packager.client，以及 jobs.service 等）：
照片函式的匯入鏈不能有 packager.service，打包服務載入這個模組時，也不能連帶載入照片函式才用的東西。
被節流時的 503 與識別碼檢查不在這裡，由各個路由自己處理；這裡只看打包服務已經回傳的結果。
"""

from data_models import PackagerErrorCode, PackageStatus
from response_builder import build_response
from workers import ServiceInvocationError

# 打包服務回報的錯誤代號對應到 HTTP 狀態碼：只有這五個代號會轉成 HTTP 回應，回應本文是 {"error": 打包服務給的訊息}。
# 這張表以外的代號（包括內部請求格式錯誤的 bad_request）都是服務錯誤，不會轉成 HTTP 回應，
# 而是拋出 ServiceInvocationError 讓這支函式以未處理的錯誤結束，錯誤監控才看得到
# 鍵用的是 PackagerErrorCode 成員（StrEnum）：它和同值的字串相等、雜湊也相同，
# 所以 _package_failure_response 拿打包服務回傳的字串代號查表，照樣查得到
PACKAGE_ERROR_STATUS_CODES = {
    # indices（照片選擇）格式錯誤
    PackagerErrorCode.INVALID: 400,
    # 任務或打包不存在
    PackagerErrorCode.NOT_FOUND: 404,
    # 任務尚未完成或已失敗，不能打包
    PackagerErrorCode.NOT_READY: 409,
    # AI 任務資料格式錯誤，無法判斷能不能打包
    PackagerErrorCode.MALFORMED: 500,
    # 打包服務去呼叫任務服務時，任務服務沒有並行名額；訊息與狀態碼和打包服務本身被節流時相同
    # （都是 503 與「打包服務忙碌中，請稍後再試。」那一句，照片函式的 _PACKAGE_SERVICE_BUSY_MESSAGE），
    # 使用者看到的是同一種忙碌回應
    PackagerErrorCode.UNAVAILABLE: 503,
}

# 只回報打包狀態時，回應本文帶的打包欄位（新建立或處理中）
_PACKAGE_PENDING_FIELDS = ("package_id", "status")
# 打包完成（含快取命中）時，回應本文帶的打包欄位
_PACKAGE_COMPLETED_FIELDS = ("package_id", "status", "download_url", "file_count", "file_size")
# 打包失敗時，回應本文帶的打包欄位
_PACKAGE_FAILED_FIELDS = ("package_id", "status", "error")


def _package_failure_response(result: dict, *, extra_headers: dict[str, str] | None = None) -> dict | None:
    """檢查打包服務的結果：規則失敗時轉成 HTTP 回應，成功時回傳 None

    結果的形狀不對時不猜測、不默默回 200，一律拋出 ServiceInvocationError：
    ok 不是布林，ok 是 False 卻沒有 error 物件，或 error 沒有字串的 code 與 message。
    錯誤代號不在 PACKAGE_ERROR_STATUS_CODES 裡（包括 bad_request）也是服務錯誤，同樣拋出。

    Args:
        result (dict): 打包服務回傳的結果物件
        extra_headers (dict[str, str] | None): 規則失敗的回應要額外加上的標頭，原樣交給 build_response；
            沒給時回應只有一般的標頭

    Returns:
        dict | None: ok 為 True 時回傳 None；ok 為 False 且代號認得時，回傳對應狀態碼的 API Gateway 回應 dict

    Raises:
        ServiceInvocationError: 結果的形狀不對，或錯誤代號不認得
    """
    ok = result.get("ok")
    if ok is True:
        return None
    if ok is not False:
        raise ServiceInvocationError(f"打包服務的結果缺少布林的 ok 欄位（實際型別 {type(ok).__name__}）")

    error = result.get("error")
    if not isinstance(error, dict):
        raise ServiceInvocationError("打包服務回報失敗，但結果沒有 error 物件")
    code = error.get("code")
    message = error.get("message")
    if not isinstance(code, str) or not isinstance(message, str):
        raise ServiceInvocationError("打包服務回報的 error 物件缺少字串的 code 或 message")

    status_code = PACKAGE_ERROR_STATUS_CODES.get(code)
    if status_code is None:
        raise ServiceInvocationError(f"打包服務回報了無法轉成 HTTP 回應的錯誤代號「{code}」：{message}")
    return build_response(status_code, {"error": message}, extra_headers=extra_headers)


def _package_content(result: dict) -> dict:
    """取出成功結果裡的打包內容，並確認它至少有字串的 package_id 與 status

    Args:
        result (dict): 打包服務回傳、ok 為 True 的結果物件

    Returns:
        dict: 結果裡的 package 物件

    Raises:
        ServiceInvocationError: 結果沒有 package 物件，或 package_id 與 status 不是字串
    """
    package = result.get("package")
    if not isinstance(package, dict):
        raise ServiceInvocationError("打包服務的成功結果沒有 package 物件")
    if not isinstance(package.get("package_id"), str) or not isinstance(package.get("status"), str):
        raise ServiceInvocationError("打包服務的 package 物件缺少字串的 package_id 或 status")
    return package


def _package_fields(package: dict, field_names: tuple[str, ...]) -> dict:
    """從打包內容挑出指定欄位，組成回應本文；欄位值原樣取自打包服務的結果

    Args:
        package (dict): 打包服務回傳的 package 物件
        field_names (tuple[str, ...]): 回應本文要帶的欄位名稱，也決定欄位的順序

    Returns:
        dict: 只含指定欄位的回應本文

    Raises:
        ServiceInvocationError: package 物件缺少其中的欄位
    """
    missing = [name for name in field_names if name not in package]
    if missing:
        raise ServiceInvocationError(f"打包服務的 package 物件缺少欄位：{', '.join(missing)}")
    return {name: package[name] for name in field_names}


def request_package_response(result: dict) -> dict:
    """把打包服務 request_package 的結果轉成 HTTP 回應

    Args:
        result (dict): 打包服務 request_package 回傳的結果物件

    Returns:
        API Gateway 回應 dict（HTTP 200 快取命中 / HTTP 202 新任務 / 400/404/409/500/503 打包服務回報的規則失敗，
        只帶 error）

    Raises:
        ServiceInvocationError: 結果的形狀不對，或錯誤代號不認得（含 bad_request）
    """
    failure = _package_failure_response(result)
    if failure is not None:
        return failure

    cached = result.get("cached")
    if not isinstance(cached, bool):
        raise ServiceInvocationError(f"打包服務的結果缺少布林的 cached 欄位（實際型別 {type(cached).__name__}）")
    package = _package_content(result)
    if cached:
        return build_response(200, _package_fields(package, _PACKAGE_COMPLETED_FIELDS))

    return build_response(202, _package_fields(package, _PACKAGE_PENDING_FIELDS))


def package_status_response(result: dict, *, extra_headers: dict[str, str] | None = None) -> dict:
    """把打包服務 get_package 的結果轉成 HTTP 回應

    Args:
        result (dict): 打包服務 get_package 回傳的結果物件
        extra_headers (dict[str, str] | None): 每一個回應（含規則失敗與打包失敗的回應）都要額外加上的標頭，
            原樣交給 build_response；沒給時回應只有一般的標頭，照片函式的 package_status action 就不傳。
            打包服務的 GET /api/packages/{package_id} 用它加上 Cache-Control: no-store

    Returns:
        API Gateway 回應 dict（HTTP 200 含打包狀態，已完成時加上下載網址、檔案數與大小；打包失敗回 500 並加上 error；
        打包服務回報的規則失敗（例如 404）只帶 error）

    Raises:
        ServiceInvocationError: 結果的形狀不對，或錯誤代號不認得（含 bad_request）
    """
    failure = _package_failure_response(result, extra_headers=extra_headers)
    if failure is not None:
        return failure

    package = _package_content(result)
    if package["status"] == PackageStatus.COMPLETED:
        return build_response(200, _package_fields(package, _PACKAGE_COMPLETED_FIELDS), extra_headers=extra_headers)

    if package["status"] == PackageStatus.FAILED:
        return build_response(500, _package_fields(package, _PACKAGE_FAILED_FIELDS), extra_headers=extra_headers)

    return build_response(200, _package_fields(package, _PACKAGE_PENDING_FIELDS), extra_headers=extra_headers)
