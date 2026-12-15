"""/api/photos 路由：只負責請求解析、必填欄位驗證、action 分派與 HTTP 回應

任務規則交給 jobs.service；打包規則在打包服務函式裡，這支函式只經 packager.client 以同步呼叫轉給它，
不載入打包規則，也不讀寫 packages/ 底下的任何物件。HTTP 狀態碼與回應內容只在這個檔案決定：
打包服務回報的錯誤代號對應到哪個狀態碼，集中在 _PACKAGE_ERROR_STATUS_CODES 這一張表。
"""

import helper
from blog_url import BLOG_URL_REJECTED_MESSAGE, check_blog_url
from data_models import JobStatus, PackagerErrorCode, PackageStatus, PhotoAction
from jobs import service as job_service
from packager import client as package_client
from response_builder import build_response
from router import route
from workers import ServiceInvocationError, ServiceThrottledError, invoke_async

# 狀態查詢時，逾期的 AI 任務收斂寫入持續被別人搶先，請使用者稍後再查詢的訊息
_AI_STATUS_CONFLICT_MESSAGE = "任務狀態更新發生競爭，請稍後重試。"
# 狀態查詢時，AI 任務資料格式錯誤的訊息
_AI_STATUS_MALFORMED_MESSAGE = "AI 任務資料格式錯誤，無法查詢狀態。"
# 打包服務沒有並行名額、呼叫被 Lambda 拒絕時，回給使用者的錯誤訊息
_PACKAGE_SERVICE_BUSY_MESSAGE = "打包服務忙碌中，請稍後再試。"

# 打包服務回報的錯誤代號對應到 HTTP 狀態碼：只有這五個代號會轉成 HTTP 回應，回應本文是 {"error": 打包服務給的訊息}。
# 這張表以外的代號（包括內部請求格式錯誤的 bad_request）都是服務錯誤，不會轉成 HTTP 回應，
# 而是拋出 ServiceInvocationError 讓這支函式以未處理的錯誤結束，錯誤監控才看得到
# 鍵用的是 PackagerErrorCode 成員（StrEnum）：它和同值的字串相等、雜湊也相同，
# 所以 _package_failure_response 拿打包服務回傳的字串代號查表，照樣查得到
_PACKAGE_ERROR_STATUS_CODES = {
    # indices（照片選擇）格式錯誤
    PackagerErrorCode.INVALID: 400,
    # 任務或打包不存在
    PackagerErrorCode.NOT_FOUND: 404,
    # 任務尚未完成或已失敗，不能打包
    PackagerErrorCode.NOT_READY: 409,
    # AI 任務資料格式錯誤，無法判斷能不能打包
    PackagerErrorCode.MALFORMED: 500,
    # 打包服務去呼叫任務服務時，任務服務沒有並行名額；訊息與狀態碼和打包服務本身被節流時相同
    # （都是 503 與 _PACKAGE_SERVICE_BUSY_MESSAGE 那一句），使用者看到的是同一種忙碌回應
    PackagerErrorCode.UNAVAILABLE: 503,
}

# 只回報打包狀態時，回應本文帶的打包欄位（新建立或處理中）
_PACKAGE_PENDING_FIELDS = ("package_id", "status")
# 打包完成（含快取命中）時，回應本文帶的打包欄位
_PACKAGE_COMPLETED_FIELDS = ("package_id", "status", "download_url", "file_count", "file_size")
# 打包失敗時，回應本文帶的打包欄位
_PACKAGE_FAILED_FIELDS = ("package_id", "status", "error")


def _handle_submit(body, context):
    """處理下載請求：檢查 blog_url → 建立 S3 任務 → 非同步呼叫 worker → 回傳 job_id

    blog_url 有兩種不同的 400：
    - 缺少（沒帶、是 null 或空字串）：回「缺少 blog_url 參數」
    - 不合格（不是字串、只有空白、不是 Naver 部落格的 HTTPS 網址等）：回固定訊息 BLOG_URL_REJECTED_MESSAGE，
      訊息不帶回使用者送來的任何文字
    兩種 400 都不建立任務、不寫任何 S3 物件、不派送 worker。

    合格時，任務文件與 worker 事件存的都是去掉前後空白的網址，其他部分原樣保留。

    Args:
        body (dict): 請求內容，需包含 blog_url
        context: Lambda context，用於取得 invoked_function_arn 進行非同步自呼叫

    Returns:
        API Gateway 回應 dict（HTTP 202 含 job_id，或 400 錯誤）
    """
    # 使用者送來的原始值，可能是任何 JSON 型別，還沒檢查過，不能直接存入或派送
    submitted_blog_url = body.get("blog_url")
    if submitted_blog_url is None or submitted_blog_url == "":
        response = build_response(400, {"error": "缺少 blog_url 參數"})
        helper.debug_print(f"Response: {response}")
        return response

    # 通過檢查、去掉前後空白的網址；不合格時是 None
    blog_url = check_blog_url(submitted_blog_url)
    if blog_url is None:
        response = build_response(400, {"error": BLOG_URL_REJECTED_MESSAGE})
        helper.debug_print(f"Response: {response}")
        return response

    job_id = job_service.create(blog_url)
    helper.debug_print(f"已建立任務: {job_id}，準備非同步呼叫 worker")

    # 非同步呼叫自身處理
    invoke_async(context, "photos", {"job_id": job_id, "blog_url": blog_url})

    response = build_response(202, {"job_id": job_id, "status": JobStatus.PROCESSING})
    helper.debug_print(f"Response: {response}")
    return response


def _handle_status(body):
    """查詢任務狀態與結果

    Args:
        body (dict): 請求內容，需包含 job_id

    Returns:
        API Gateway 回應 dict（HTTP 200/404/500 含任務狀態；逾期收斂持續競爭回 503，
        AI 任務資料格式錯誤回 500 且只帶 error）
    """
    job_id = body.get("job_id")
    if not job_id:
        response = build_response(400, {"error": "缺少 job_id 參數"})
        helper.debug_print(f"Response: {response}")
        return response

    try:
        job = job_service.get(job_id)
    except job_service.JobNotFoundError:
        response = build_response(404, {"error": "任務不存在"})
        helper.debug_print(f"Response: {response}")
        return response
    except job_service.JobConflictError as error:
        # 逾期任務的收斂寫入一直被其他寫入搶先，請用戶端稍後再查詢
        helper.debug_print(f"任務 {job_id} 逾期收斂持續競爭: {error}")
        response = build_response(503, {"error": _AI_STATUS_CONFLICT_MESSAGE})
        helper.debug_print(f"Response: {response}")
        return response
    except job_service.MalformedJobError as error:
        # 任務文件的 AI 欄位無法解析（例如 expires_at），不回傳任務狀態
        helper.debug_print(f"任務 {job_id} 的 AI 欄位格式錯誤: {error}")
        response = build_response(500, {"error": _AI_STATUS_MALFORMED_MESSAGE})
        helper.debug_print(f"Response: {response}")
        return response

    response_body = {"job_id": job_id, "status": job["status"]}
    if job.get("result"):
        response_body["result"] = job["result"]
    status_code = 500 if job["status"] == JobStatus.FAILED else 200
    response = build_response(status_code, response_body)
    helper.debug_print(f"Response: {response}")
    return response


@route("/api/photos", method="POST")
def handle_photos(body: dict, event: dict, context) -> dict:
    """路由入口：依 action 分派至 submit 或 status handler

    Args:
        body (dict): 請求 body
        event (dict): 原始 Lambda event
        context: Lambda context

    Returns:
        API Gateway 回應 dict
    """
    raw_action = body.get("action", PhotoAction.DOWNLOAD)
    try:
        action = PhotoAction(raw_action)
    except ValueError:
        return build_response(400, {"error": f"未知的 action: {raw_action}"})

    match action:
        case PhotoAction.DOWNLOAD:
            return _handle_submit(body, context)
        case PhotoAction.STATUS:
            return _handle_status(body)
        case PhotoAction.PACKAGE:
            return _handle_package(body)
        case PhotoAction.PACKAGE_STATUS:
            return _handle_package_status(body)


def _is_non_empty_string(value) -> bool:
    """判斷請求裡的識別碼是不是非空字串：數字、清單、None 與空字串都不算

    Args:
        value: 請求裡的識別碼，可能是任何 JSON 值

    Returns:
        bool: 是非空字串時為 True
    """
    return isinstance(value, str) and value != ""


def _package_service_busy_response(error: ServiceThrottledError) -> dict:
    """打包服務被節流時的回應：HTTP 503，請使用者稍後再試

    Web 對唯讀請求遇到 503 會自動重試，所以 package_status 的短暫節流使用者不會看到；
    package 會建立打包，Web 不重送，使用者看到訊息後自行重試。

    Args:
        error (ServiceThrottledError): 節流的例外，內容只寫進除錯輸出

    Returns:
        dict: API Gateway 回應 dict（HTTP 503 且只帶 error）
    """
    helper.debug_print(f"打包服務被節流: {error}")
    return build_response(503, {"error": _PACKAGE_SERVICE_BUSY_MESSAGE})


def _package_failure_response(result: dict) -> dict | None:
    """檢查打包服務的結果：規則失敗時轉成 HTTP 回應，成功時回傳 None

    結果的形狀不對時不猜測、不默默回 200，一律拋出 ServiceInvocationError：
    ok 不是布林，ok 是 False 卻沒有 error 物件，或 error 沒有字串的 code 與 message。
    錯誤代號不在 _PACKAGE_ERROR_STATUS_CODES 裡（包括 bad_request）也是服務錯誤，同樣拋出。

    Args:
        result (dict): 打包服務回傳的結果物件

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

    status_code = _PACKAGE_ERROR_STATUS_CODES.get(code)
    if status_code is None:
        raise ServiceInvocationError(f"打包服務回報了無法轉成 HTTP 回應的錯誤代號「{code}」：{message}")
    return build_response(status_code, {"error": message})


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


def _handle_package(body):
    """處理打包請求：驗證 job_id → 轉給打包服務 → 依結果與例外決定 HTTP 回應

    job_id 缺少、是空字串或不是字串回 400，這時不呼叫打包服務。indices 原樣轉交，
    格式驗證、讀任務、查快取、建立打包與派送 worker 都在打包服務裡進行。
    若相同 job_id + indices 已有未過期的已完成打包，打包服務會直接回傳快取結果。

    Args:
        body (dict): 請求內容，需包含 job_id，可選 indices

    Returns:
        API Gateway 回應 dict（HTTP 200 快取命中 / HTTP 202 新任務 / 400/404/409/500 打包服務回報的規則失敗，
        只帶 error；打包服務被節流，或打包服務回報任務服務忙碌（unavailable），都回 503）

    Raises:
        RuntimeError: PACKAGER_FUNCTION_NAME 沒設定
        ServiceInvocationError: 打包服務執行失敗、回傳的內容不是預期的形狀，或錯誤代號不認得（含 bad_request）
    """
    job_id = body.get("job_id")
    if not _is_non_empty_string(job_id):
        return build_response(400, {"error": "缺少 job_id 參數"})

    try:
        result = package_client.request_package(job_id, body.get("indices"))
    except ServiceThrottledError as error:
        return _package_service_busy_response(error)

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


def _handle_package_status(body):
    """查詢打包任務狀態與結果：驗證 package_id → 轉給打包服務 → 依結果與例外決定 HTTP 回應

    package_id 缺少、是空字串或不是字串回 400，這時不呼叫打包服務。

    Args:
        body (dict): 請求內容，需包含 package_id

    Returns:
        API Gateway 回應 dict（HTTP 200 含打包狀態，已完成時加上下載網址、檔案數與大小；打包失敗回 500 並加上 error；
        打包服務回報的規則失敗（例如 404）只帶 error；打包服務被節流回 503）

    Raises:
        RuntimeError: PACKAGER_FUNCTION_NAME 沒設定
        ServiceInvocationError: 打包服務執行失敗、回傳的內容不是預期的形狀，或錯誤代號不認得（含 bad_request）
    """
    package_id = body.get("package_id")
    if not _is_non_empty_string(package_id):
        return build_response(400, {"error": "缺少 package_id 參數"})

    try:
        result = package_client.get_package(package_id)
    except ServiceThrottledError as error:
        return _package_service_busy_response(error)

    failure = _package_failure_response(result)
    if failure is not None:
        return failure

    package = _package_content(result)
    if package["status"] == PackageStatus.COMPLETED:
        return build_response(200, _package_fields(package, _PACKAGE_COMPLETED_FIELDS))

    if package["status"] == PackageStatus.FAILED:
        return build_response(500, _package_fields(package, _PACKAGE_FAILED_FIELDS))

    return build_response(200, _package_fields(package, _PACKAGE_PENDING_FIELDS))
