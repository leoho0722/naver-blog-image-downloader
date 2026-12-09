"""圖片擷取路由：處理 /api/photos 的下載請求、狀態查詢與圖片打包"""

import asyncio
import os
import tempfile

import helper
from data_models import JobStatus, PackageStatus, PhotoAction
from job_store import LogStore, PackageStore
from jobs import service as job_service
from packager import archive, fetcher, selection
from response_builder import build_response
from router import route
from workers import invoke_async, worker

log_store = LogStore()
package_store = PackageStore()

_AI_PACKAGE_PROCESSING_MESSAGE = "AI 解析尚未完成，請稍後再試。"
_AI_PACKAGE_FAILED_MESSAGE = "AI 解析已失敗，無法打包，請重新提交文章。"
_AI_STATUS_CONFLICT_MESSAGE = "任務狀態更新發生競爭，請稍後重試。"
_AI_STATUS_MALFORMED_MESSAGE = "AI 任務資料格式錯誤，無法查詢狀態。"
# 打包入口與打包 worker 發現 AI 任務資料格式錯誤（例如到期時間讀不懂）時，共用的錯誤訊息
_AI_PACKAGE_MALFORMED_MESSAGE = "AI 任務資料格式錯誤，無法打包。"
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


def _ai_package_rejection_message(status: str | None) -> str:
    """依 AI 任務已保存的狀態決定不能打包的原因

    已失敗的任務請使用者重新提交；其他情況（處理中、讀不到或無法判斷）一律請使用者稍後再試。

    Args:
        status (str | None): AI 任務已保存的狀態，讀不到任務時為 None

    Returns:
        str: 正體中文的拒絕訊息
    """
    if status == JobStatus.FAILED:
        return _AI_PACKAGE_FAILED_MESSAGE
    return _AI_PACKAGE_PROCESSING_MESSAGE


def _handle_package(body, context):
    """處理打包請求：檢查快取 → 建立 S3 任務 → 非同步呼叫 worker → 回傳 package_id

    若相同 job_id + indices 已有未過期的已完成打包，直接回傳快取結果。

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

    # 沒有帶 indices 代表打包全部照片；有帶就必須是整數陣列（布林值不算整數）。
    # 先擋下格式錯誤的請求，這樣不會白讀一次任務，也不會查快取或建立打包
    indices = body.get("indices")
    if not selection.is_valid_indices(indices):
        return build_response(400, {"error": _PACKAGE_INDICES_INVALID_MESSAGE})

    try:
        job_service.get_packageable(job_id)
    except job_service.JobNotFoundError:
        return build_response(404, {"error": "任務不存在"})
    except job_service.JobNotReadyError as error:
        # AI 任務尚未完成或已失敗（含逾期收斂一直被搶先），依已保存的狀態決定拒絕訊息
        return build_response(409, {"error": _ai_package_rejection_message(error.status)})
    except job_service.MalformedJobError as error:
        # 任務文件的 AI 欄位無法解析（例如 expires_at）：不查快取、不派送 worker，也不回傳打包狀態
        helper.debug_print(f"任務 {job_id} 的 AI 欄位格式錯誤: {error}")
        return build_response(500, {"error": _AI_PACKAGE_MALFORMED_MESSAGE})

    cache_key = selection.cache_key(job_id, indices)

    # 檢查快取
    cached = package_store.find_by_cache_key(cache_key)
    if cached:
        pid = cached["package_id"]
        download_url = package_store.generate_download_url(pid)
        result = cached.get("result", {})
        response = build_response(
            200,
            {
                "package_id": pid,
                "status": PackageStatus.COMPLETED,
                "download_url": download_url,
                "file_count": result.get("file_count", 0),
                "file_size": result.get("file_size", 0),
            },
        )
        helper.debug_print(f"打包快取命中: {pid}")
        return response

    package_id = package_store.create_package(job_id, indices, cache_key)
    helper.debug_print(f"已建立打包任務: {package_id}，準備非同步呼叫 worker")

    invoke_async(context, "package", {"package_id": package_id, "job_id": job_id, "indices": indices})

    return build_response(202, {"package_id": package_id, "status": PackageStatus.PROCESSING})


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

    package = package_store.get_package(package_id)
    if not package:
        return build_response(404, {"error": "打包任務不存在"})

    response_body = {"package_id": package_id, "status": package["status"]}

    if package["status"] == PackageStatus.COMPLETED:
        download_url = package_store.generate_download_url(package_id)
        result = package.get("result", {})
        response_body["download_url"] = download_url
        response_body["file_count"] = result.get("file_count", 0)
        response_body["file_size"] = result.get("file_size", 0)
        return build_response(200, response_body)

    if package["status"] == PackageStatus.FAILED:
        response_body["error"] = package.get("result", {}).get("error", "打包失敗")
        return build_response(500, response_body)

    return build_response(200, response_body)


@worker("package")
def handle_package_worker(event, *, ai_image_hosts=None, client_factory=None):
    """背景 worker：下載圖片、打包為 ZIP、上傳至 S3

    由 _handle_package 透過 Lambda 非同步呼叫觸發。

    Args:
        event (dict): 包含 package_id、job_id、indices 的 worker 事件
    """
    package_id = event["package_id"]
    job_id = event["job_id"]
    indices = event.get("indices")
    helper.clear_logs()
    helper.debug_print(f"打包 Worker 開始: {package_id}，job: {job_id}，indices: {indices}")

    try:
        try:
            job = job_service.get_packageable(job_id)
        except job_service.JobNotFoundError:
            package_store.update_package(package_id, PackageStatus.FAILED, {"error": "原始任務不存在或無結果"})
            return
        except job_service.JobNotReadyError as error:
            # AI 任務尚未完成或已失敗（含逾期收斂一直被搶先），依已保存的狀態決定失敗訊息
            package_store.update_package(
                package_id,
                PackageStatus.FAILED,
                {"error": _ai_package_rejection_message(error.status)},
            )
            return
        except job_service.MalformedJobError as error:
            # 任務文件的 AI 欄位無法解析（例如 expires_at）：把打包標為失敗，不下載圖片
            helper.debug_print(f"任務 {job_id} 的 AI 欄位格式錯誤: {error}")
            package_store.update_package(package_id, PackageStatus.FAILED, {"error": _AI_PACKAGE_MALFORMED_MESSAGE})
            return

        if not job.get("result"):
            package_store.update_package(package_id, PackageStatus.FAILED, {"error": "原始任務不存在或無結果"})
            return

        allowed_ai_hosts = fetcher.get_ai_image_hosts(ai_image_hosts) if job.get("parser") == "ai" else None

        image_urls = job["result"].get("image_urls", [])
        selected = selection.select_images(image_urls, indices)
        if selected.skipped_count:
            helper.debug_print(
                f"打包 Worker 略過 {selected.skipped_count} 個無效或超出範圍的索引（含負數），相簿共 {len(image_urls)} 張"
            )

        if not selected.image_urls:
            package_store.update_package(package_id, PackageStatus.FAILED, {"error": "沒有可打包的圖片"})
            return

        with tempfile.TemporaryDirectory(prefix="pkg_") as tmp_dir:
            downloaded = asyncio.run(
                fetcher.download_images(
                    selected.image_urls,
                    tmp_dir,
                    ai_image_hosts=allowed_ai_hosts,
                    client_factory=client_factory,
                    album_positions=selected.album_positions,
                )
            )

            if not downloaded:
                package_store.update_package(package_id, PackageStatus.FAILED, {"error": "所有圖片下載失敗"})
                return

            zip_path = os.path.join(tmp_dir, "images.zip")
            file_size = archive.write_zip(zip_path, downloaded)
            package_store.upload_zip(package_id, zip_path)

        download_url = package_store.generate_download_url(package_id)
        package_store.update_package(
            package_id,
            PackageStatus.COMPLETED,
            {
                "file_count": len(downloaded),
                "file_size": file_size,
                "download_url": download_url,
            },
        )
        helper.debug_print(f"打包完成: {package_id}，{len(downloaded)} 張圖片，{file_size} bytes")

    except Exception as e:
        helper.debug_print(f"打包失敗: {package_id}，錯誤: {e}")
        package_store.update_package(package_id, PackageStatus.FAILED, {"error": str(e)})
    finally:
        log_store.save_logs(package_id, helper.get_logs())
