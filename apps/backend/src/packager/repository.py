"""打包文件、快取索引、ZIP、下載連結與打包 log 的讀寫：只負責「放在哪裡、怎麼讀寫」，不含任何打包規則

打包規則（例如快取能不能重用、要不要建立新的打包）都在 packager.service，這裡只照指示讀、寫 S3。
packager 套件裡只有這個檔案可以匯入 storage，其他模組都要經由這裡存取。
"""

import time
import uuid

from data_models import PackageStatus
from storage import keys, s3

# 條件寫入時「物件已被別人更新」的例外，從 storage.s3 原樣轉出，
# 讓 packager.service 接得到這個例外，卻不必直接匯入 storage
ConditionalWriteConflict = s3.ConditionalWriteConflict


def create_package(
    job_id: str,
    indices: list[int] | None,
    cache_key: str,
    *,
    created_at: int,
    expires_at: int,
) -> str:
    """建立新打包任務：先寫入打包文件（處理中），再寫入快取索引

    這裡不取現在時間：建立時間與期限都由呼叫端算好交進來，原樣寫進打包文件。

    Args:
        job_id (str): 原始圖片擷取任務 ID
        indices (list[int] | None): 要打包的圖片索引，None 表示全部
        cache_key (str): 快取鍵（SHA-256 前 16 字元），用於重複請求比對
        created_at (int): 打包的建立時間（UTC 整數秒）；只能用關鍵字傳入，避免和 expires_at 放反
        expires_at (int): 打包的期限（UTC 整數秒），必須晚於 created_at；只能用關鍵字傳入

    Returns:
        str: 新建立的打包任務 ID（UUID）

    Raises:
        TypeError: created_at 或 expires_at 不是整數（布林值不算整數）時，什麼都沒有寫入
        ValueError: expires_at 沒有晚於 created_at（例如兩個值放反）時，什麼都沒有寫入
    """
    # 時間欄位在打包文件裡一律是整數秒：型別不對（例如把小數的現在時間直接交進來）就明確失敗，不默默寫進 S3
    for field_name, value in (("created_at", created_at), ("expires_at", expires_at)):
        if isinstance(value, bool) or not isinstance(value, int):
            raise TypeError(f"{field_name} 必須是整數秒，收到：{type(value).__name__}")
    if expires_at <= created_at:
        raise ValueError("expires_at 必須晚於 created_at")

    package_id = str(uuid.uuid4())
    package_data = {
        "package_id": package_id,
        "status": PackageStatus.PROCESSING,
        "job_id": job_id,
        "indices": indices,
        "cache_key": cache_key,
        "result": None,
        "created_at": created_at,
        "expires_at": expires_at,
    }
    s3.write_json(keys.package_result_key(package_id), package_data)

    # 寫入快取索引，之後相同的打包請求可以直接從索引找到這個打包任務
    s3.write_json(keys.cache_index_key(cache_key), {"package_id": package_id})

    return package_id


def get_package(package_id: str) -> dict | None:
    """讀取打包文件（一般讀取）

    只有 S3 回報 NoSuchKey 才當成打包任務不存在；其他 S3 錯誤照常往外拋。

    Args:
        package_id (str): 打包任務 ID

    Returns:
        打包文件 dict，打包任務不存在時回傳 None
    """
    return s3.read_json(keys.package_result_key(package_id))


def read_package_with_etag(package_id: str) -> tuple[dict | None, str | None]:
    """讀取打包文件與目前的 ETag，供之後的條件寫入使用

    只有 S3 回報 NoSuchKey 才當成打包任務不存在；其他 S3 錯誤照常往外拋。

    Args:
        package_id (str): 打包任務 ID

    Returns:
        tuple[dict | None, str | None]: (打包文件, ETag)；打包任務不存在時為 (None, None)
    """
    return s3.read_json_with_etag(keys.package_result_key(package_id))


def write_package_if_match(package_id: str, package: dict, etag: str):
    """只在打包文件的 ETag 與讀取時相同（沒被別人更新過）時，才寫入打包文件

    Args:
        package_id (str): 打包任務 ID
        package (dict): 要寫入的打包文件
        etag (str): 讀取打包文件時取得的 ETag

    Raises:
        ConditionalWriteConflict: 打包文件在讀取之後已被別人更新時（文件保持被別人更新後的樣子，不會被覆蓋）
    """
    s3.write_json_if_match(keys.package_result_key(package_id), package, etag)


def update_package(package_id: str, status: PackageStatus, result: dict | None = None):
    """更新打包任務的狀態與結果：先讀出整份打包文件，改完再整份寫回

    打包文件不存在時什麼都不做（不會憑空建立打包任務）。

    Args:
        package_id (str): 打包任務 ID
        status (PackageStatus): 新的打包狀態
        result (dict | None): 打包結果（file_count、file_size 等），None 表示不更新結果欄位
    """
    package = get_package(package_id)
    if package is None:
        return
    package["status"] = status
    package["updated_at"] = int(time.time())
    if result is not None:
        package["result"] = result
    s3.write_json(keys.package_result_key(package_id), package)


def read_cache_index(cache_key: str) -> dict | None:
    """讀取打包快取索引（寬鬆讀取）

    快取讀取失敗時重新打包，不讓整個請求失敗，
    所以任何 S3 錯誤都當成沒有索引，回傳 None。

    Args:
        cache_key (str): 快取鍵

    Returns:
        快取索引 dict（內容為 package_id），讀取時發生任何 S3 錯誤則回傳 None
    """
    return s3.read_json_lenient(keys.cache_index_key(cache_key))


def zip_exists(package_id: str) -> bool:
    """檢查 ZIP 檔案是否存在於 S3（寬鬆檢查）

    用於判斷快取是否因 lifecycle policy 過期而被刪除；任何 S3 錯誤都當成不存在。

    Args:
        package_id (str): 打包任務 ID

    Returns:
        bool: ZIP 檔案存在回傳 True，否則 False
    """
    return s3.object_exists_lenient(keys.package_zip_key(package_id))


def upload_zip(package_id: str, file_path: str):
    """把打包好的 ZIP 檔案上傳至 S3

    Args:
        package_id (str): 打包任務 ID
        file_path (str): 本機 ZIP 檔案路徑
    """
    s3.upload_file(file_path, keys.package_zip_key(package_id))


def is_zip_upload_failure(error: BaseException) -> bool:
    """判斷例外是不是 upload_zip 上傳 ZIP 失敗時拋出的例外

    判斷的依據在 storage 層（storage.s3.is_upload_failure），這裡只是讓打包的錯誤代碼
    （packager.error_codes）不必直接認得 storage 或 AWS SDK 的例外型別。

    Args:
        error (BaseException): 要判斷的例外，任何型別都可以傳入

    Returns:
        bool: 上傳 ZIP 失敗時回傳 True，其他情況回傳 False
    """
    return s3.is_upload_failure(error)


def download_url(package_id: str) -> str:
    """產生 ZIP 檔案的預先簽名下載連結，有效 3600 秒（1 小時），每次呼叫都重新產生

    Args:
        package_id (str): 打包任務 ID

    Returns:
        str: 預先簽名的下載網址
    """
    return s3.generate_presigned_get_url(keys.package_zip_key(package_id), 3600)


def save_package_log(package_id: str, logs: list[dict]):
    """把打包 worker 的 debug log 寫入 S3

    存放位置見 storage.keys.package_log_key（packages/{package_id}/{package_id}_logs.json），
    文件內容是 {"package_id": 打包任務 ID, "logs": debug log 列表}。

    Args:
        package_id (str): 打包任務 ID
        logs (list[dict]): debug log 列表，每筆包含 timestamp 與 message
    """
    s3.write_json(keys.package_log_key(package_id), {"package_id": package_id, "logs": logs})
