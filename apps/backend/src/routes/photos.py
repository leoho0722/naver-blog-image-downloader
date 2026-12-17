"""/api/photos 路由：只負責請求解析、必填欄位驗證、action 分派與 HTTP 回應

任務規則交給 jobs.service；打包規則在打包服務函式裡，這支函式只經 packager.client 以同步呼叫轉給它，
不載入打包規則，也不讀寫 packages/ 底下的任何物件。HTTP 狀態碼與回應內容由這個檔案與兩個共用的回應對照模組決定：
任務進度的回應在 routes.job_responses；打包服務回報的錯誤代號對應到哪個狀態碼，
集中在 routes.package_responses 的 PACKAGE_ERROR_STATUS_CODES 這一張表。
"""

import helper
from blog_url import BLOG_URL_REJECTED_MESSAGE, normalize_blog_url
from data_models import JobStatus, PhotoAction
from jobs import service as job_service
from packager import client as package_client
from response_builder import build_response
from router import route
from routes.job_responses import job_status_response
from routes.package_responses import package_status_response, request_package_response
from workers import ServiceThrottledError, invoke_async

# 打包服務沒有並行名額、呼叫被 Lambda 拒絕時，回給使用者的錯誤訊息
_PACKAGE_SERVICE_BUSY_MESSAGE = "打包服務忙碌中，請稍後再試。"


# 請求本文帶 action 欄位時，印出的那一行紀錄的事件名稱。Web 1.9.0 起已不再帶 action，
# 帶 action 的請求只會來自舊頁面，所以這筆紀錄可以用來判斷還有沒有舊頁面在使用；等 action 功能拿掉時，這筆紀錄會跟著移除
_LEGACY_ACTION_REQUEST_EVENT = "legacy_action_request"

# action 不是四個已知值之一時，紀錄裡 action 欄位改記的文字，不把使用者送來的任意內容寫進 log
_UNKNOWN_ACTION_FOR_LOG = "unknown"


def _handle_submit(body, context):
    """處理下載請求：檢查 blog_url → 建立 S3 任務 → 非同步呼叫 worker → 回傳 job_id

    blog_url 有兩種不同的 400：
    - 缺少（沒帶、是 null 或空字串）：回「缺少 blog_url 參數」
    - 不合格（不是字串、只有空白，或不是單篇 Naver 部落格文章的網址等）：回固定訊息 BLOG_URL_REJECTED_MESSAGE，
      訊息不帶回使用者送來的任何文字
    兩種 400 都不建立任務、不寫任何 S3 物件、不派送 worker。

    合格時，任務文件與 worker 事件存的都是 normalize_blog_url 回傳的正規網址
    （https://blog.naver.com/<部落格 ID>/<文章編號>，一律是桌面版主機），使用者送來的其他寫法（手機版、
    前後空白、查詢參數、片段等）都不會被保存。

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

    # 通過檢查的正規網址，也是之後唯一保存與派送的網址；不合格時是 None
    blog_url = normalize_blog_url(submitted_blog_url)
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

    return job_status_response(job_id)


def _action_for_log(raw_action) -> str:
    """決定 legacy_action_request 紀錄裡 action 欄位要寫的值

    值是 download、status、package、package_status 其中之一（而且必須是字串、完全相等）時，記原值；
    其他任何值（包括 null、數字、清單，或不認得的文字）一律記成 unknown，不把使用者送來的任意文字寫進 log。
    已知值用 PhotoAction 判斷，不另外列一份字串清單。

    Args:
        raw_action: 請求本文裡 action 欄位的值，可能是任何 JSON 值

    Returns:
        str: 已知的 action 原值，或 unknown
    """
    if not isinstance(raw_action, str):
        return _UNKNOWN_ACTION_FOR_LOG
    try:
        return str(PhotoAction(raw_action))
    except ValueError:
        return _UNKNOWN_ACTION_FOR_LOG


@route("/api/photos", method="POST")
def handle_photos(body: dict, event: dict, context) -> dict:
    """路由入口：依 action 分派至 submit 或 status handler

    本文帶 action 欄位時（不論值是什麼），先印一行 legacy_action_request 紀錄，然後才套用 action 的規則。

    Args:
        body (dict): 請求 body
        event (dict): 原始 Lambda event
        context: Lambda context

    Returns:
        API Gateway 回應 dict
    """
    # 在套用任何 action 的規則之前記下：本文有 action 欄位就印一行，值是 null、數字等也一樣；沒有 action 欄位就不印
    if "action" in body:
        helper.log_event({"event": _LEGACY_ACTION_REQUEST_EVENT, "action": _action_for_log(body["action"])})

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

    return request_package_response(result)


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

    return package_status_response(result)
