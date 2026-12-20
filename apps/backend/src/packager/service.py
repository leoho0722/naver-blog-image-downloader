"""打包規則：快取能不能重用、建立並派送打包、查詢打包狀態、不能打包時的拒絕訊息

這個模組只管「打包該怎麼處理」，不決定 HTTP 狀態碼；規則的結果以回傳值或具名例外回報，
由入口（routes）對應成 HTTP 回應。打包文件、快取索引與 ZIP 怎麼存、存在哪裡，都交給 packager.repository。
任務不在這裡讀：要確認任務能不能打包，一律經 jobs.client 向任務服務詢問，不匯入任務規則與任務儲存的模組。
"""

import time
from dataclasses import dataclass

import helper
from data_models import JobStatus, PackageStatus
from jobs import client as job_client
from packager import repository, selection
from workers import invoke_async

# AI 任務還沒完成（處理中、讀不到或無法判斷）而不能打包時，給使用者看的訊息
_AI_PACKAGE_PROCESSING_MESSAGE = "AI 解析尚未完成，請稍後再試。"

# AI 任務已經失敗而不能打包時，給使用者看的訊息
_AI_PACKAGE_FAILED_MESSAGE = "AI 解析已失敗，無法打包，請重新提交文章。"

# 一般任務還沒完成（處理中、讀不到或無法判斷）而不能打包時，給使用者看的訊息
_REGULAR_PACKAGE_PROCESSING_MESSAGE = "照片擷取尚未完成，請稍後再試。"

# 一般任務已經失敗而不能打包時，給使用者看的訊息
_REGULAR_PACKAGE_FAILED_MESSAGE = "照片擷取已失敗，無法打包，請重新提交文章。"

# 打包入口與打包 worker 發現任務資料格式錯誤（例如到期時間讀不懂）時，共用的錯誤訊息
PACKAGE_MALFORMED_MESSAGE = "任務資料格式錯誤，無法打包。"

# 任務服務沒有並行名額、呼叫被 Lambda 拒絕時，打包路由（routes.packages 回 503）與打包 worker（寫進打包文件的錯誤）
# 共用的錯誤訊息，使用者不論在建立打包時還是之後查詢打包狀態，看到的都是同一句話
PACKAGE_BUSY_MESSAGE = "打包服務忙碌中，請稍後再試。"

# 打包失敗但打包文件沒有記下錯誤原因時，回報給使用者的預設訊息
_DEFAULT_FAILED_MESSAGE = "打包失敗"

# 打包從建立起算的期限（秒）：打包服務函式的執行時限 120 秒，再加 60 秒的餘裕（給非同步事件排隊與寫入的時間）；
# 新建立的打包文件把 expires_at 設成 created_at 加上這個值。
# 改這個值或打包服務函式的執行時限時，infra/contract/shared 的合約測試會檢查兩者的關係；
# 合約測試以文字讀取下面這一行，所以它必須單獨一行、寫成整數字面值，不加型別註記與行尾註解
PACKAGE_LIFETIME_SECONDS = 180


class InvalidIndicesError(Exception):
    """打包請求的 indices（照片選擇）格式錯誤：有帶時必須是整數陣列（不含布林值）"""


class PackageNotFoundError(Exception):
    """查不到指定的打包任務"""


@dataclass(frozen=True)
class PackageView:
    """打包任務對外呈現的樣貌：從打包文件整理出入口要回給使用者的欄位"""

    # 打包任務 ID
    package_id: str
    # 打包狀態（processing、completed 或 failed）
    status: str
    # 預先簽名的下載網址，只有已完成且有重新產生網址時才有值，其他情況為 None
    download_url: str | None
    # ZIP 內的圖片數量，只有已完成才會大於 0
    file_count: int
    # ZIP 檔案大小（位元組），只有已完成才會大於 0
    file_size: int
    # 打包失敗的原因，只有失敗時才有值，其他情況為 None
    error: str | None


@dataclass(frozen=True)
class PackageRequestResult:
    """提交打包請求的結果：是命中快取，還是新建立了打包任務"""

    # 是否命中快取：True 表示直接使用已完成的打包，False 表示新建立了打包任務
    cached: bool
    # 這次請求對應的打包任務樣貌
    package: PackageView


def rejection_message(status: str | None, *, is_ai: bool) -> str:
    """依任務種類與已保存的狀態決定不能打包的原因

    已失敗的任務請使用者重新提交；其他情況（處理中、讀不到或無法判斷）一律請使用者稍後再試。
    AI 任務與一般任務各有一組用詞，所以一共有四種訊息。

    Args:
        status (str | None): 任務已保存的狀態，讀不到任務時為 None
        is_ai (bool): 是否為 AI 任務；只能用關鍵字傳入，也沒有預設值，呼叫端不會漏傳而默默用錯用詞

    Returns:
        str: 正體中文的拒絕訊息
    """
    if status == JobStatus.FAILED:
        return _AI_PACKAGE_FAILED_MESSAGE if is_ai else _REGULAR_PACKAGE_FAILED_MESSAGE
    return _AI_PACKAGE_PROCESSING_MESSAGE if is_ai else _REGULAR_PACKAGE_PROCESSING_MESSAGE


def _package_view(package_id: str, package: dict, *, download_url: str | None = None) -> PackageView:
    """從打包文件整理出對外呈現的樣貌，各欄位沒有值時的預設值都集中在這裡

    Args:
        package_id (str): 打包任務 ID
        package (dict): 打包文件
        download_url (str | None): 已完成時要帶出的預先簽名下載網址，其他狀態不使用

    Returns:
        PackageView: 對外呈現的打包任務樣貌
    """
    status = package["status"]

    if status == PackageStatus.COMPLETED:
        result = package.get("result", {})
        return PackageView(
            package_id=package_id,
            status=status,
            download_url=download_url,
            file_count=result.get("file_count", 0),
            file_size=result.get("file_size", 0),
            error=None,
        )

    if status == PackageStatus.FAILED:
        return PackageView(
            package_id=package_id,
            status=status,
            download_url=None,
            file_count=0,
            file_size=0,
            error=package.get("result", {}).get("error", _DEFAULT_FAILED_MESSAGE),
        )

    # 其他狀態（例如處理中）：打包文件的 result 還是 None，不能讀取
    return PackageView(
        package_id=package_id,
        status=status,
        download_url=None,
        file_count=0,
        file_size=0,
        error=None,
    )


def _find_reusable_package(cache_key: str) -> dict | None:
    """依快取鍵找出可以直接重用的已完成打包

    先讀快取索引取得 package_id，再讀該打包文件。打包還沒完成，或 ZIP 檔案已被
    lifecycle policy 刪除，都視為快取失效。只需要 s3:GetObject 權限，不需要 s3:ListBucket。

    Args:
        cache_key (str): 快取鍵

    Returns:
        可重用的打包文件 dict，快取失效或不存在時回傳 None
    """
    index = repository.read_cache_index(cache_key)
    if index is None:
        return None

    package_id = index.get("package_id")
    if not package_id:
        return None

    data = repository.get_package(package_id)
    if not data:
        return None

    if data.get("status") != PackageStatus.COMPLETED:
        return None

    if not repository.zip_exists(package_id):
        return None

    return data


def request_package(job_id: str, indices: list[int] | None, context) -> PackageRequestResult:
    """處理打包請求：驗證 indices → 確認任務可以打包 → 檢查快取 → 建立打包任務並非同步派送 worker

    若相同 job_id + indices 已有未過期的已完成打包，直接回傳快取結果。

    Args:
        job_id (str): 原始圖片擷取任務 ID
        indices (list[int] | None): 要打包的圖片索引，None 表示全部
        context: Lambda context，用於非同步呼叫打包 worker

    Returns:
        PackageRequestResult: 命中快取時 cached 為 True 且帶新產生的下載網址；
            新建立打包任務時 cached 為 False，package 為處理中的狀態

    Raises:
        InvalidIndicesError: indices 有帶但不是整數陣列時（此時還沒有呼叫任務服務，也沒有讀取任何 S3）
        jobs.errors.JobNotFoundError: 原始任務不存在時，原樣往外拋
        jobs.errors.JobNotReadyError: 任務（AI 任務或一般任務）尚未完成或已失敗時，原樣往外拋；
            這時還沒查快取，也沒建立打包、沒派送 worker
        jobs.errors.MalformedJobError: 任務資料格式錯誤時，原樣往外拋
        workers.ServiceThrottledError: 任務服務沒有並行名額、呼叫被拒絕時，原樣往外拋，由打包路由
            （routes.packages）轉成 503；這時一樣還沒查快取，也沒建立打包、沒派送 worker
        workers.ServiceInvocationError: 任務服務執行失敗、回傳的內容不是預期的形狀或錯誤代號不認得時，
            原樣往外拋，讓打包服務以函式錯誤結束
        RuntimeError: JOB_SERVICE_FUNCTION_NAME 沒設定時，原樣往外拋，這時不會呼叫 Lambda
    """
    # 沒有帶 indices 代表打包全部照片；有帶就必須是整數陣列（布林值不算整數）。
    # 先擋下格式錯誤的請求，這樣不會白讀一次任務，也不會查快取或建立打包
    if not selection.is_valid_indices(indices):
        raise InvalidIndicesError("indices 必須是整數陣列")

    # 只確認任務可以打包，任務內容不需要使用；不能打包時由這個函式拋出對應的例外。
    # 任務由任務服務讀取，逾期的處理中任務也由它收斂成失敗，這裡不直接碰任務的 S3 文件
    job_client.get_packageable(job_id)

    cache_key = selection.cache_key(job_id, indices)

    cached = _find_reusable_package(cache_key)
    if cached:
        pid = cached["package_id"]
        view = _package_view(pid, cached, download_url=repository.download_url(pid))
        helper.debug_print(f"打包快取命中: {pid}")
        return PackageRequestResult(cached=True, package=view)

    # 建立時間與期限都由這裡算出，且只取一次現在時間，兩者的差一定剛好是 PACKAGE_LIFETIME_SECONDS
    created_at = int(time.time())
    expires_at = created_at + PACKAGE_LIFETIME_SECONDS
    package_id = repository.create_package(
        job_id,
        indices,
        cache_key,
        created_at=created_at,
        expires_at=expires_at,
    )
    helper.debug_print(f"已建立打包任務: {package_id}，準備非同步呼叫 worker")

    invoke_async(context, "package", {"package_id": package_id, "job_id": job_id, "indices": indices})

    # 新建立的打包任務一定是處理中，同樣經由整理函式產生，預設值才不會散落兩處
    view = _package_view(package_id, {"status": PackageStatus.PROCESSING})
    return PackageRequestResult(cached=False, package=view)


def get_status(package_id: str) -> PackageView:
    """查詢打包任務的狀態與結果；已完成時會帶上新產生的預先簽名下載網址

    Args:
        package_id (str): 打包任務 ID

    Returns:
        PackageView: 對外呈現的打包任務樣貌

    Raises:
        PackageNotFoundError: 查不到這個打包任務時
    """
    package = repository.get_package(package_id)
    if not package:
        raise PackageNotFoundError(f"打包任務不存在: {package_id}")

    download_url = None
    if package["status"] == PackageStatus.COMPLETED:
        download_url = repository.download_url(package_id)
    return _package_view(package_id, package, download_url=download_url)
