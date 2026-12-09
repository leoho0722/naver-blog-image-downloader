"""圖片擷取路由：處理 /api/photos 的下載請求、狀態查詢與圖片打包"""

import asyncio
import hashlib
import os
import re
import tempfile
import zipfile
from collections.abc import Collection
from urllib.parse import unquote, urljoin, urlsplit, urlunsplit

import helper
from data_models import JobStatus, PackageStatus, PhotoAction
from job_store import LogStore, PackageStore
from jobs import service as job_service
from response_builder import build_response
from router import route
from workers import invoke_async, worker

log_store = LogStore()
package_store = PackageStore()

_AI_ALLOWED_IMAGE_HOSTS = frozenset({"postfiles.pstatic.net", "mblogthumb-phinf.pstatic.net"})
_AI_IMAGE_REDIRECT_STATUSES = frozenset({301, 302, 303, 307, 308})
_AI_IMAGE_MAX_REDIRECTS = 4
_AI_MAX_FILENAME_BYTES = 255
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


def _compute_cache_key(job_id: str, indices: list[int] | None) -> str:
    """計算打包快取鍵

    以 job_id 與排序後的 indices 組成字串，取 SHA-256 前 16 字元。
    indices 為 None 時使用 "all" 表示全部圖片。

    Args:
        job_id (str): 原始任務 ID
        indices (list[int] | None): 圖片索引列表

    Returns:
        str: 快取鍵（SHA-256 前 16 字元）
    """
    indices_part = "all" if indices is None else ",".join(str(i) for i in sorted(indices))
    raw = f"{job_id}:{indices_part}"
    return hashlib.sha256(raw.encode()).hexdigest()[:16]


def _is_package_index(value) -> bool:
    """判斷單一個照片索引是否為整數

    Python 的布林值（True / False）也算整數的一種，但照片索引不能是布林值，
    所以這裡特別排除，避免 True 被當成第 2 張照片。

    Args:
        value: 要檢查的值

    Returns:
        bool: 是整數且不是布林值時為 True
    """
    return isinstance(value, int) and not isinstance(value, bool)


def _is_valid_package_indices(indices) -> bool:
    """判斷打包請求的 indices 是否為「整數陣列」

    indices 必須是陣列，且每個元素都是整數（不含布林值）。
    空陣列也算合法，後續會因為沒有可打包的照片而失敗。

    Args:
        indices: 請求中的 indices（不含「沒有帶」的情況，沒有帶時由呼叫端另行處理）

    Returns:
        bool: 格式正確時為 True
    """
    return isinstance(indices, list) and all(_is_package_index(i) for i in indices)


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
    if indices is not None and not _is_valid_package_indices(indices):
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

    cache_key = _compute_cache_key(job_id, indices)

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


def _get_ai_image_hosts(config_value: str | Collection[str] | None = None) -> frozenset[str]:
    """讀取並驗證 AI 任務可使用的圖片主機清單"""
    configured_hosts = os.environ.get("AI_IMAGE_HOSTS") if config_value is None else config_value
    if isinstance(configured_hosts, str):
        entries = configured_hosts.split(",")
    elif isinstance(configured_hosts, Collection):
        entries = configured_hosts
    else:
        entries = ()

    hosts = set()
    for entry in entries:
        if not isinstance(entry, str):
            raise ValueError("AI_IMAGE_HOSTS 設定格式錯誤。")
        host = entry.strip().lower()
        if (
            not host
            or not re.fullmatch(r"[a-z0-9.-]+", host)
            or host.endswith(".")
            or host not in _AI_ALLOWED_IMAGE_HOSTS
            or host in hosts
        ):
            raise ValueError("AI_IMAGE_HOSTS 必須只列出核准的 HTTPS 圖片主機。")
        hosts.add(host)

    if not hosts:
        raise ValueError("AI_IMAGE_HOSTS 未設定或沒有有效的圖片主機。")
    return frozenset(hosts)


def _validate_ai_image_url(image_url: str, allowed_hosts: Collection[str]) -> str:
    """在發出請求前驗證 AI 圖片網址的 HTTPS、主機與連接埠"""
    if (
        not isinstance(image_url, str)
        or not image_url
        or image_url != image_url.strip()
        or any(ord(char) < 32 or ord(char) == 127 for char in image_url)
    ):
        raise ValueError("AI 圖片網址格式錯誤。")

    try:
        parsed = urlsplit(image_url)
        port = parsed.port
    except ValueError as error:
        raise ValueError("AI 圖片網址格式錯誤。") from error

    hostname = parsed.hostname
    if (
        parsed.scheme.lower() != "https"
        or not hostname
        or parsed.username is not None
        or parsed.password is not None
        or port is not None
        or parsed.netloc.lower() != hostname.lower()
        or hostname.endswith(".")
        or hostname.lower() not in allowed_hosts
    ):
        raise ValueError("AI 圖片網址未使用核准的 HTTPS 主機。")

    return urlunsplit((parsed.scheme, parsed.netloc, parsed.path, parsed.query, ""))


def _replace_unsafe_filename_chars(name: str) -> str:
    """保留 Unicode 字母、數字與 _ . -，其他字元一律換成 _"""
    return "".join(char if char.isalpha() or char.isdecimal() or char in "_.-" else "_" for char in name)


def _unique_ai_zip_filenames(image_urls: list[str], album_positions: list[int] | None = None) -> list[str]:
    """為 AI 圖片產生安全、大小寫不重複且避開暫存 ZIP 的檔名

    檔名保留網址中的 Unicode 字母與數字（例如韓文），長度以 UTF-8 位元組計算。
    無法使用原始檔名的照片會改叫 photo_<相簿位置>.jpg，編號是照片在相簿中的位置，
    不是它在這次打包範圍裡的順序。

    Args:
        image_urls (list[str]): 這次要打包的圖片網址（已依選取範圍篩選）
        album_positions (list[int] | None): 與 image_urls 一一對應、從 1 起算的相簿位置；
            None 表示打包全部，位置就是 1 到 N

    Returns:
        與 image_urls 同順序的檔名列表

    Raises:
        ValueError: album_positions 的數量與 image_urls 不一致時拋出
    """
    if album_positions is None:
        album_positions = list(range(1, len(image_urls) + 1))
    elif len(album_positions) != len(image_urls):
        raise ValueError("相簿位置的數量必須與圖片網址一致。")

    used_names = {"images.zip"}
    filenames = []

    for album_position, image_url in zip(album_positions, image_urls, strict=True):
        if not isinstance(image_url, str):
            decoded_name = ""
        else:
            try:
                encoded_name = urlsplit(image_url).path.rsplit("/", 1)[-1]
                # 以嚴格模式解碼：不是合法 UTF-8 的檔名會拋出 ValueError，改用 photo_<相簿位置>.jpg
                decoded_name = unquote(encoded_name, errors="strict")
            except ValueError:
                decoded_name = ""

        if (
            not decoded_name.strip()
            or decoded_name in {".", ".."}
            or "/" in decoded_name
            or "\\" in decoded_name
            or any(ord(char) < 32 or ord(char) == 127 for char in decoded_name)
        ):
            decoded_name = f"photo_{album_position}.jpg"

        safe_name = _replace_unsafe_filename_chars(decoded_name).lstrip(".")
        stem, extension = os.path.splitext(safe_name)
        stem = stem.strip("._-")
        if not stem:
            stem = f"photo_{album_position}"
        if not extension or not re.fullmatch(r"\.[A-Za-z0-9]{1,12}", extension):
            extension = ".jpg"

        suffix_text = ""
        filename = _compose_ai_filename(stem, suffix_text, extension)
        suffix = 2
        while filename.casefold() in used_names:
            suffix_text = f"_{suffix}"
            filename = _compose_ai_filename(stem, suffix_text, extension)
            suffix += 1
        used_names.add(filename.casefold())
        filenames.append(filename)

    return filenames


def _compose_ai_filename(stem: str, suffix: str, extension: str) -> str:
    """依 UTF-8 位元組截短安全檔名，並為副檔名與重名後綴保留容量

    整個檔名（含後綴與副檔名）不超過 255 位元組；截短時不會切開多位元組字元。
    """
    available_stem_bytes = _AI_MAX_FILENAME_BYTES - len(suffix.encode("utf-8")) - len(extension.encode("utf-8"))
    if available_stem_bytes < 1:
        raise ValueError("AI 圖片檔名無法符合檔案系統限制。")
    # 先照位元組切，再丟掉尾端被切開、不完整的字元
    truncated_stem = stem.encode("utf-8")[:available_stem_bytes].decode("utf-8", errors="ignore")
    if not truncated_stem:
        raise ValueError("AI 圖片檔名無法符合檔案系統限制。")
    return f"{truncated_stem}{suffix}{extension}"


async def _request_ai_image(client, image_url: str, allowed_hosts: Collection[str]):
    """逐跳查核 AI 圖片重新導向，且只回傳核准目的地的回應"""
    current_url = _validate_ai_image_url(image_url, allowed_hosts)
    redirects_followed = 0

    while True:
        response = await client.get(current_url, follow_redirects=False)
        if response.status_code not in _AI_IMAGE_REDIRECT_STATUSES:
            return response

        location = response.headers.get("location")
        await response.aclose()
        if not location or any(ord(char) < 32 or ord(char) == 127 for char in location):
            raise ValueError("AI 圖片重新導向網址無效。")
        if redirects_followed >= _AI_IMAGE_MAX_REDIRECTS:
            raise ValueError("AI 圖片重新導向次數超過限制。")

        current_url = _validate_ai_image_url(urljoin(current_url, location), allowed_hosts)
        redirects_followed += 1


async def _download_images_async(
    image_urls: list[str],
    tmp_dir: str,
    ai_image_hosts: str | Collection[str] | None = None,
    client_factory=None,
    album_positions: list[int] | None = None,
) -> list[tuple[str, str]]:
    """以 httpx AsyncClient 併發下載圖片至暫存目錄

    Args:
        image_urls (list[str]): 圖片 URL 列表
        tmp_dir (str): 暫存目錄路徑
        ai_image_hosts: AI 任務核准的圖片主機；None 表示舊任務，不做主機檢查
        client_factory: 建立 HTTP 用戶端的函式，測試時用來換成替身
        album_positions (list[int] | None): 與 image_urls 一一對應、從 1 起算的相簿位置，
            只供 AI 任務替無法使用原始檔名的照片命名；None 表示位置是 1 到 N

    Returns:
        成功下載的 (檔名, 檔案路徑) 列表
    """
    import httpx

    downloaded = []
    max_concurrency = 8
    allowed_ai_hosts = None if ai_image_hosts is None else _get_ai_image_hosts(ai_image_hosts)
    ai_filenames = _unique_ai_zip_filenames(image_urls, album_positions) if allowed_ai_hosts is not None else None
    client_constructor = client_factory or httpx.AsyncClient

    async with client_constructor(timeout=30.0, follow_redirects=allowed_ai_hosts is None) as client:
        for batch_start in range(0, len(image_urls), max_concurrency):
            batch = image_urls[batch_start : batch_start + max_concurrency]
            tasks = []
            for i, url in enumerate(batch):
                idx = batch_start + i
                if ai_filenames is not None:
                    filename = ai_filenames[idx]
                else:
                    # 從 URL path 提取原始檔名（去掉 query string，解碼 percent-encoding）
                    url_path = url.split("?")[0]
                    original_name = unquote(url_path.rsplit("/", 1)[-1])
                    if not original_name or "." not in original_name:
                        ext = re.search(r"\.(jpg|jpeg|png|gif)", url, re.IGNORECASE)
                        original_name = f"{idx + 1}{ext.group(0) if ext else '.jpg'}"
                    filename = original_name
                filepath = os.path.join(tmp_dir, filename)
                tasks.append(_download_one(client, url, filepath, filename, allowed_ai_hosts))
            results = await asyncio.gather(*tasks, return_exceptions=True)
            for result in results:
                if isinstance(result, tuple):
                    downloaded.append(result)
                else:
                    helper.debug_print(f"下載失敗: {result}")
    return downloaded


async def _download_one(client, url: str, filepath: str, filename: str, ai_image_hosts=None) -> tuple[str, str]:
    """下載單張圖片

    Args:
        client: httpx.AsyncClient 實例
        url (str): 圖片 URL
        filepath (str): 本地儲存路徑
        filename (str): 檔名

    Returns:
        (檔名, 檔案路徑) tuple

    Raises:
        Exception: 下載失敗時拋出
    """
    if ai_image_hosts is None:
        resp = await client.get(url)
    else:
        resp = await _request_ai_image(client, url, ai_image_hosts)
    resp.raise_for_status()
    with open(filepath, "wb") as f:
        f.write(resp.content)
    return filename, filepath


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

        allowed_ai_hosts = _get_ai_image_hosts(ai_image_hosts) if job.get("parser") == "ai" else None

        image_urls = job["result"].get("image_urls", [])
        # 打包全部時為 None，檔名函式會把位置視為 1 到 N
        album_positions = None
        if indices is not None:
            total_count = len(image_urls)
            # 索引代表照片在已發布清單中的位置（從 0 起算），只保留落在 0 到 N-1 之間的整數索引（N 為相簿照片數）；
            # 負數、大於等於 N 或不是整數的索引一律視為超出範圍而略過，其餘照片照常打包
            selected_indices = [i for i in indices if _is_package_index(i) and 0 <= i < total_count]
            skipped_count = len(indices) - len(selected_indices)
            if skipped_count:
                helper.debug_print(
                    f"打包 Worker 略過 {skipped_count} 個無效或超出範圍的索引（含負數），相簿共 {total_count} 張"
                )
            # 索引加 1 就是照片在相簿中實際的位置（從 1 起算），檔名缺漏時用它命名
            album_positions = [i + 1 for i in selected_indices]
            image_urls = [image_urls[i] for i in selected_indices]

        if not image_urls:
            package_store.update_package(package_id, PackageStatus.FAILED, {"error": "沒有可打包的圖片"})
            return

        with tempfile.TemporaryDirectory(prefix="pkg_") as tmp_dir:
            downloaded = asyncio.run(
                _download_images_async(
                    image_urls,
                    tmp_dir,
                    ai_image_hosts=allowed_ai_hosts,
                    client_factory=client_factory,
                    album_positions=album_positions,
                )
            )

            if not downloaded:
                package_store.update_package(package_id, PackageStatus.FAILED, {"error": "所有圖片下載失敗"})
                return

            zip_path = os.path.join(tmp_dir, "images.zip")
            with zipfile.ZipFile(zip_path, "w", zipfile.ZIP_DEFLATED) as zf:
                for filename, filepath in downloaded:
                    zf.write(filepath, filename)

            file_size = os.path.getsize(zip_path)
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
