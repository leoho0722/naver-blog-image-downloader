"""/api/photos 路由：只負責請求解析、必填欄位驗證、action 分派與 HTTP 回應

任務規則交給 jobs.service，打包規則交給 packager.service；HTTP 狀態碼與回應內容只在這個檔案決定。
"""

import helper
from data_models import JobStatus, PackageStatus, PhotoAction
from jobs import service as job_service
from packager import service as package_service
from response_builder import build_response
from router import route
from workers import invoke_async

# 狀態查詢時，逾期的 AI 任務收斂寫入持續被別人搶先，請使用者稍後再查詢的訊息
_AI_STATUS_CONFLICT_MESSAGE = "任務狀態更新發生競爭，請稍後重試。"
# 狀態查詢時，AI 任務資料格式錯誤的訊息
_AI_STATUS_MALFORMED_MESSAGE = "AI 任務資料格式錯誤，無法查詢狀態。"
# 打包請求的 indices（照片選擇）不是整數陣列時，回給使用者的錯誤訊息
_PACKAGE_INDICES_INVALID_MESSAGE = "照片選擇格式錯誤，請重新選擇照片後再試一次。"


def _handle_submit(body, context):
    """處理下載請求：建立 S3 任務 → 非同步呼叫 worker → 回傳 job_id

    Args:
        body (dict): 請求內容，需包含 blog_url
        context: Lambda context，用於取得 invoked_function_arn 進行非同步自呼叫

    Returns:
        API Gateway 回應 dict（HTTP 202 含 job_id，或 400 錯誤）
    """
    blog_url = body.get("blog_url")
    if not blog_url:
        response = build_response(400, {"error": "缺少 blog_url 參數"})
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
            return _handle_package(body, context)
        case PhotoAction.PACKAGE_STATUS:
            return _handle_package_status(body)


def _handle_package(body, context):
    """處理打包請求：驗證必填欄位 → 交給打包服務 → 依結果與例外決定 HTTP 回應

    若相同 job_id + indices 已有未過期的已完成打包，打包服務會直接回傳快取結果。

    Args:
        body (dict): 請求內容，需包含 job_id，可選 indices
        context: Lambda context

    Returns:
        API Gateway 回應 dict（HTTP 200 快取命中 / HTTP 202 新任務 / 400/404/409 錯誤；
        indices 存在但不是整數陣列回 400；AI 任務資料格式錯誤回 500 且只帶 error）
    """
    job_id = body.get("job_id")
    if not job_id:
        return build_response(400, {"error": "缺少 job_id 參數"})

    indices = body.get("indices")
    try:
        result = package_service.request_package(job_id, indices, context)
    except package_service.InvalidIndicesError:
        return build_response(400, {"error": _PACKAGE_INDICES_INVALID_MESSAGE})
    except job_service.JobNotFoundError:
        return build_response(404, {"error": "任務不存在"})
    except job_service.JobNotReadyError as error:
        # 任務尚未完成或已失敗（AI 任務含逾期收斂一直被搶先），依任務種類與已保存的狀態決定拒絕訊息
        return build_response(409, {"error": package_service.rejection_message(error.status, is_ai=error.is_ai)})
    except job_service.MalformedJobError as error:
        # 任務文件的 AI 欄位無法解析（例如 expires_at）：不查快取、不派送 worker，也不回傳打包狀態
        helper.debug_print(f"任務 {job_id} 的 AI 欄位格式錯誤: {error}")
        return build_response(500, {"error": package_service.AI_PACKAGE_MALFORMED_MESSAGE})

    package = result.package
    if result.cached:
        return build_response(
            200,
            {
                "package_id": package.package_id,
                "status": package.status,
                "download_url": package.download_url,
                "file_count": package.file_count,
                "file_size": package.file_size,
            },
        )

    return build_response(202, {"package_id": package.package_id, "status": package.status})


def _handle_package_status(body):
    """查詢打包任務狀態與結果

    Args:
        body (dict): 請求內容，需包含 package_id

    Returns:
        API Gateway 回應 dict（HTTP 200/404/500 含打包狀態）
    """
    package_id = body.get("package_id")
    if not package_id:
        return build_response(400, {"error": "缺少 package_id 參數"})

    try:
        package = package_service.get_status(package_id)
    except package_service.PackageNotFoundError:
        return build_response(404, {"error": "打包任務不存在"})

    response_body = {"package_id": package.package_id, "status": package.status}

    if package.status == PackageStatus.COMPLETED:
        response_body["download_url"] = package.download_url
        response_body["file_count"] = package.file_count
        response_body["file_size"] = package.file_size
        return build_response(200, response_body)

    if package.status == PackageStatus.FAILED:
        response_body["error"] = package.error
        return build_response(500, response_body)

    return build_response(200, response_body)
