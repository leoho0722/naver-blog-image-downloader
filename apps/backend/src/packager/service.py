"""打包規則：快取能不能重用、建立並派送打包、查詢打包狀態（含把過了期限的打包收斂成失敗）、
打包 worker 開始時認領打包、打包 worker 結束時以條件寫入保存結果、不能打包時的拒絕訊息

這個模組只管「打包該怎麼處理」，不決定 HTTP 狀態碼；規則的結果以回傳值或具名例外回報，
由入口（routes）對應成 HTTP 回應。打包文件、快取索引與 ZIP 怎麼存、存在哪裡，都交給 packager.repository。
任務不在這裡讀：要確認任務能不能打包，一律經 jobs.client 向任務服務詢問，不匯入任務規則與任務儲存的模組。
"""

import time
import uuid
from dataclasses import dataclass
from enum import StrEnum

import helper
from data_models import JobStatus, PackageStatus
from jobs import client as job_client
from packager import error_codes, repository, selection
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
# 打包服務函式的非同步事件也最多在佇列待這麼久（模板的 PackagerEventInvokeConfig），改這個值時要同步改 infra/photo-resources.yaml；
# 改這個值或打包服務函式的執行時限時，infra/contract/shared 的合約測試會檢查它們的關係；
# 合約測試以文字讀取下面這一行，所以它必須單獨一行、寫成整數字面值，不加型別註記與行尾註解
PACKAGE_LIFETIME_SECONDS = 180

# 把過了期限的打包收斂成失敗、worker 認領打包、worker 寫入結果時，讀取、判斷、條件寫入這一輪最多嘗試的次數：
# 寫入被別人搶先（打包在讀取之後被更新）就重讀重判，次數用完仍被搶先時不拋錯，
# 查詢狀態改回答最後一次讀到的打包，認領與寫入結果則各回報「寫入一直被搶先」的結果。
# 比照 jobs.service 的 _WRITE_ATTEMPTS，兩邊各自定義，打包服務不匯入任務規則
_WRITE_ATTEMPTS = 3

# 打包過了期限被收斂成失敗時印出的紀錄事件名稱：和打包 worker 失敗時印的事件名稱相同，維運用同一個查詢就能看到所有打包失敗
_PACKAGE_FAILED_EVENT = "package_failed"

# 打包過了期限被收斂成失敗時，紀錄裡 error_type 的值：這種失敗不是例外造成的，所以用固定字串，不是例外的類別名稱
_DEADLINE_EXCEEDED_ERROR_TYPE = "PackageDeadlineExceeded"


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


class PackageClaimOutcome(StrEnum):
    """打包 worker 開始時認領打包的結果：只有 CLAIMED 代表這次執行可以繼續打包，其他結果都代表要略過、直接結束"""

    # 認領成功，或這次執行先前已經把自己的認領寫進打包文件：worker 可以繼續打包
    CLAIMED = "claimed"
    # 找不到這個打包的狀態文件（例如打包已被清掉）
    PACKAGE_NOT_FOUND = "package_not_found"
    # 打包已經不是處理中（已完成或已失敗），不需要再打包一次
    NOT_PROCESSING = "not_processing"
    # 打包已到期限：認領時已把它收斂成失敗（錯誤代碼 1004）
    DEADLINE_PASSED = "deadline_passed"
    # 打包已經被另一次執行認領過（例如被停掉之後 Lambda 重試，或同一個事件重複送達）
    ALREADY_CLAIMED = "already_claimed"
    # 寫入認領連續被別人搶先，次數用完仍沒有寫入成功
    CLAIM_CONFLICT = "claim_conflict"


class PackageResultOutcome(StrEnum):
    """打包 worker 保存結果的結果：只有 STORED 代表結果已經在打包文件裡，其他結果都代表結果沒有寫進去

    DEADLINE_PASSED 時，這次執行已把打包收斂成失敗（錯誤代碼 1004）；其餘沒有寫進去的結果，打包文件維持判斷當下的樣子。
    例外：收斂在第三次嘗試才寫進 S3、回應卻遺失時，沒有機會再讀到它，會得到 WRITE_CONFLICT（見 store_worker_result）。
    """

    # 結果已經保存，或這次執行先前已經把同樣的結果寫進打包文件（寫入其實成功、回應卻遺失，重送時被判成條件衝突）
    STORED = "stored"
    # 找不到這個打包的狀態文件（例如打包已被清掉）
    PACKAGE_NOT_FOUND = "package_not_found"
    # 打包已經不是處理中（已完成或已失敗，例如已被狀態查詢收斂成失敗），已經有結果的打包一律不覆蓋
    NOT_PROCESSING = "not_processing"
    # 打包文件記的認領代號不是這次執行的（打包被另一次執行認領）
    CLAIM_MISMATCH = "claim_mismatch"
    # 打包已到期限：寫入時已把它收斂成失敗（錯誤代碼 1004），這次的結果不寫入
    DEADLINE_PASSED = "deadline_passed"
    # 寫入結果連續被別人搶先，次數用完仍沒有寫入成功
    WRITE_CONFLICT = "write_conflict"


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


def _deadline_reached(package: dict, now: int) -> bool:
    """判斷打包是否已經到了期限而且還在處理中，要被收斂成失敗；查詢狀態與打包 worker 共用同一套判斷

    要同時滿足三件事：打包的狀態是處理中、expires_at 是整數（布林值不算整數，小數、字串也不算）、
    現在時間（整數秒）大於或等於 expires_at。狀態不是處理中的打包（已完成、已失敗）照存放的內容回答，
    不看 expires_at；沒有整數 expires_at 的打包（例如這個欄位出現之前建立的打包）不收斂，照舊回答。

    Args:
        package (dict): 讀到的打包文件
        now (int): 現在時間（UTC 整數秒）；布林值與小數都不收，呼叫端要自己取整數秒，避免差一秒的判斷默默通過

    Returns:
        bool: 處理中而且已到期限時為 True，其餘情況為 False

    Raises:
        TypeError: package 不是 dict，或 now 不是整數（布林值不算整數）時，這是呼叫端寫錯，不會默默回答「沒到期限」
    """
    if not isinstance(package, dict):
        raise TypeError(f"package 必須是 dict，不能是 {type(package).__name__}")
    if isinstance(now, bool) or not isinstance(now, int):
        raise TypeError(f"now 必須是整數秒，不能是 {type(now).__name__}")

    if package.get("status") != PackageStatus.PROCESSING:
        return False

    expires_at = package.get("expires_at")
    if isinstance(expires_at, bool) or not isinstance(expires_at, int):
        return False

    return now >= expires_at


def _log_deadline_exceeded(package_id: str, package: dict) -> None:
    """打包過了期限、已被這次呼叫收斂成失敗之後，印一行 package_failed（錯誤代碼 1004）；不受 DEBUG_MODE 影響，一定會印出

    Args:
        package_id (str): 打包任務 ID
        package (dict): 打包文件，只取它的 job_id
    """
    deadline_code = int(error_codes.PackagingErrorCode.DEADLINE_EXCEEDED)
    helper.log_event(
        {
            "event": _PACKAGE_FAILED_EVENT,
            "package_id": package_id,
            "job_id": package.get("job_id"),
            "error_type": _DEADLINE_EXCEEDED_ERROR_TYPE,
            "error_code": deadline_code,
            "error_meaning": error_codes.packaging_error_meaning(deadline_code),
        }
    )


def _settled_by_this_caller(package: dict, settlement_token: str) -> bool:
    """判斷一份打包文件是不是這個呼叫端先前已經收斂的

    收斂的條件寫入可能其實已經成功、回應卻逾時或中斷，SDK 重送同一個請求時 ETag 已被自己改掉而被判成條件衝突，
    重讀看到的就是自己剛寫入的失敗。只看收斂代號，不比對內容：同一秒收斂的兩個呼叫端，其他欄位會逐字相同。

    Args:
        package (dict): 讀到的打包文件
        settlement_token (str): 這個呼叫端的收斂代號

    Returns:
        bool: 狀態是失敗而且收斂代號相同時為 True
    """
    return package.get("status") == PackageStatus.FAILED and package.get("settlement_token") == settlement_token


def _settle_expired_package(package_id: str, package: dict, *, etag: str, now: int, settlement_token: str) -> dict:
    """把讀到的、已到期限的處理中打包收斂成失敗：以讀取時的 ETag 條件寫入，成功後才印一行 package_failed

    寫入的文件是讀到的打包文件複製一份，只改四個欄位：狀態改成失敗、結果改成逾時的固定訊息（錯誤代碼 1004）、
    updated_at 改成現在時間、settlement_token 寫成呼叫端的收斂代號；其他欄位（包括之後加進打包文件的欄位）原樣保留。
    條件寫入被拒絕時（打包在讀取之後已被更新，例如 worker 已經寫入結果，或已被刪除）不印紀錄，
    讓 ConditionalWriteConflict 往外拋，由呼叫端的重試迴圈重讀重判。寫入其實成功、只是沒收到回應時也會走到這裡，
    呼叫端重讀後以 _settled_by_this_caller 認出來，再補印那一行。

    仍會漏印的情況有兩種：第三次嘗試的寫入其實成功、卻沒收到回應，迴圈已經用完，不會再讀；
    或寫入其實成功，但連線中斷讓這次呼叫以錯誤結束（worker 會再認領或再保存一次，兩次都出錯才會漏）。
    打包還沒到期限就呼叫它是呼叫端寫錯，會直接拋出 ValueError，不會把還在處理中的打包寫成失敗。

    Args:
        package_id (str): 打包任務 ID
        package (dict): 讀到的打包文件，必須是處理中而且已到期限（_deadline_reached 為真）
        etag (str): 讀取這份打包文件時取得的 ETag；只能用關鍵字傳入，避免和同為字串的 package_id 放反
        now (int): 現在時間（UTC 整數秒），同時是到期判斷與 updated_at 用的時間；只能用關鍵字傳入
        settlement_token (str): 呼叫端的收斂代號，寫進打包文件，讓呼叫端之後認得出是自己收斂的；只能用關鍵字傳入

    Returns:
        dict: 已寫入 S3 的失敗打包文件

    Raises:
        TypeError: package 不是 dict，或 now 不是整數（布林值不算整數）時，什麼都沒有寫入
        ValueError: 打包不是「處理中而且已到期限」時，什麼都沒有寫入；etag 是空的時也會拋出（由儲存層檢查），同樣什麼都沒有寫入
        repository.ConditionalWriteConflict: 打包在讀取之後已被更新或刪除，文件保持更新後的樣子，不會被覆蓋，也沒有印紀錄
    """
    if not _deadline_reached(package, now):
        raise ValueError("打包還沒到期限，或已不是處理中，不能收斂成失敗")

    deadline_code = int(error_codes.PackagingErrorCode.DEADLINE_EXCEEDED)

    settled = dict(package)
    settled["status"] = PackageStatus.FAILED
    settled["result"] = {"error": error_codes.packaging_failure_message(deadline_code)}
    settled["updated_at"] = now
    settled["settlement_token"] = settlement_token
    repository.write_package_if_match(package_id, settled, etag)

    # 寫入成功才印紀錄，不先宣告失敗；寫入其實成功、回應卻遺失時會先得到條件衝突，由呼叫端重讀後以收斂代號認出來再印
    _log_deadline_exceeded(package_id, settled)
    return settled


def _answer_with_package(package_id: str, package: dict) -> PackageView:
    """把一份打包文件整理成對外呈現的樣貌；已完成的打包另外新簽發下載網址

    Args:
        package_id (str): 打包任務 ID
        package (dict): 打包文件

    Returns:
        PackageView: 對外呈現的打包任務樣貌
    """
    download_url = None
    if package["status"] == PackageStatus.COMPLETED:
        download_url = repository.download_url(package_id)
    return _package_view(package_id, package, download_url=download_url)


def get_status(package_id: str) -> PackageView:
    """查詢打包任務的狀態與結果；已完成時會帶上新產生的預先簽名下載網址

    讀到處理中、expires_at 是整數而且已到期限的打包時，先把它收斂成失敗（錯誤代碼 1004）再回答，
    這樣 worker 沒有結束打包（例如被系統停掉）時，使用者也不會一直看到處理中。收斂的寫入以讀取時的 ETag 條件寫入：
    被別人搶先（通常是 worker 剛寫入結果）就重讀重判，最多 _WRITE_ATTEMPTS 次，重讀到的通常已是 worker 的結果，照它回答。
    每次查詢產生一個新的收斂代號，每次嘗試都用同一個：重讀到帶著自己代號的失敗打包，代表收斂其實已經寫入、只是沒收到回應，
    補印那一行 package_failed 再回答；代號只用在這個判斷，不放進回應。
    次數用完仍被搶先時不拋錯，回答最後一次讀到的打包，下一次輪詢會再試；這和任務狀態查詢（回 503）不同，
    因為打包狀態由 Web 每 3 秒輪詢，回答處理中不會造成錯誤的結果，不必讓使用者看到錯誤。
    沒有整數 expires_at 的打包、狀態不是處理中的打包，都照存放的內容回答，不收斂。

    Args:
        package_id (str): 打包任務 ID

    Returns:
        PackageView: 對外呈現的打包任務樣貌

    Raises:
        PackageNotFoundError: 查不到這個打包任務時（包括收斂被搶先、重讀時打包已經不見）
    """
    # 這次查詢的收斂代號：新產生的小寫 UUID 第 4 版，每次嘗試共用
    settlement_token = str(uuid.uuid4())
    last_read = None
    for _ in range(_WRITE_ATTEMPTS):
        package, etag = repository.read_package_with_etag(package_id)
        if package is None:
            raise PackageNotFoundError(f"打包任務不存在: {package_id}")
        last_read = package

        if _settled_by_this_caller(package, settlement_token):
            _log_deadline_exceeded(package_id, package)
            return _answer_with_package(package_id, package)

        now = int(time.time())
        if not _deadline_reached(package, now):
            return _answer_with_package(package_id, package)

        try:
            settled = _settle_expired_package(
                package_id, package, etag=etag, now=now, settlement_token=settlement_token
            )
        except repository.ConditionalWriteConflict:
            # 被別人搶先：這次的判斷已經過時，進下一次重讀重判
            continue
        return _answer_with_package(package_id, settled)

    # 每一次寫入都被搶先：不拋錯，回答最後一次讀到的打包，下一次輪詢會再試
    return _answer_with_package(package_id, last_read)


def _require_non_empty_text(name: str, value: object) -> None:
    """確認參數是非空字串；不是就明確失敗，不讓錯誤的值默默寫進打包文件

    Args:
        name (str): 參數名稱，只用在錯誤訊息
        value (object): 要檢查的值

    Raises:
        TypeError: value 不是字串時
        ValueError: value 是空字串時
    """
    if not isinstance(value, str):
        raise TypeError(f"{name} 必須是字串，不能是 {type(value).__name__}")
    if not value:
        raise ValueError(f"{name} 不能是空字串")


def _claimed_package(package: dict, now: int, claim_token: str, request_id: str | None) -> dict:
    """依處理中、還沒有人認領的打包文件，產生「已認領」的打包文件（不修改原本的文件）

    Args:
        package (dict): 處理中、worker_claimed_at 是 None（或沒有這個欄位）的打包文件
        now (int): 現在時間（UTC 整數秒），同時寫進 worker_claimed_at 與 updated_at
        claim_token (str): 這次認領的代號，worker 每次執行產生一個
        request_id (str | None): 這次 Lambda 呼叫的 request id，另外記錄，不當成認領代號；沒有時是 None

    Returns:
        dict: 帶著四個認領欄位的新打包文件，其他欄位原樣保留
    """
    claimed = dict(package)
    claimed["worker_claimed_at"] = now
    claimed["updated_at"] = now
    claimed["worker_claim_token"] = claim_token
    claimed["worker_request_id"] = request_id
    return claimed


def claim_package(package_id: str, *, claim_token: str, request_id: str | None) -> PackageClaimOutcome:
    """打包 worker 開始時認領打包：每個打包最多只有一次執行拿到認領，沒拿到的執行不打包

    依讀到的打包文件，照下面的順序判斷（順序固定）：
    1. 打包文件不存在：回 PACKAGE_NOT_FOUND（不會憑空建立打包文件）
    2. 狀態是失敗，而且 settlement_token 就是這次的代號：這次執行先前已經把它收斂，只是沒收到回應，
       補印一行 package_failed，回 DEADLINE_PASSED
    3. 狀態不是處理中：回 NOT_PROCESSING
    4. expires_at 是整數而且已到期限：和狀態查詢收斂逾期打包是同一段（失敗、錯誤代碼 1004、印一行 package_failed），
       收斂代號就是這次的認領代號，收斂成功回 DEADLINE_PASSED
    5. worker_claimed_at 已經有值：worker_claim_token 就是這次的代號，代表這次執行先前已經把認領寫進去
       （例如寫入其實成功了、回應卻遺失），回 CLAIMED、不再寫入；不是這次的代號回 ALREADY_CLAIMED
    6. 其餘以讀取時的 ETag 條件寫入 worker_claimed_at、updated_at（同一個現在時間）、worker_claim_token 與 worker_request_id，
       其他欄位原樣保留，成功回 CLAIMED

    條件寫入被拒絕（打包在讀取之後被更新或刪除）就重讀重判，最多 _WRITE_ATTEMPTS 次，次數用完回 CLAIM_CONFLICT。
    讀取或寫入遇到條件衝突以外的 S3 錯誤（例如 SlowDown）不攔截，原樣往外拋；呼叫端可以用同一個代號再認領一次，
    第一次其實已經寫入時，第 2 點與第 5 點會認出來。

    Args:
        package_id (str): 打包任務 ID
        claim_token (str): 這次執行的認領代號（新產生的小寫 UUID 第 4 版）；
            只能用關鍵字傳入，避免和同為字串的 package_id 放反
        request_id (str | None): 這次 Lambda 呼叫的 request id，沒有時傳 None；
            只能用關鍵字傳入，而且沒有預設值，呼叫端不會漏傳而默默記成空值

    Returns:
        PackageClaimOutcome: 認領的結果，只有 CLAIMED 代表這次執行可以繼續打包

    Raises:
        TypeError: package_id、claim_token 不是字串，或 request_id 不是字串也不是 None 時，什麼都沒有讀寫
        ValueError: package_id 或 claim_token 是空字串時，什麼都沒有讀寫
    """
    _require_non_empty_text("package_id", package_id)
    _require_non_empty_text("claim_token", claim_token)
    if request_id is not None and not isinstance(request_id, str):
        raise TypeError(f"request_id 必須是字串或 None，不能是 {type(request_id).__name__}")

    for _ in range(_WRITE_ATTEMPTS):
        package, etag = repository.read_package_with_etag(package_id)
        if package is None:
            return PackageClaimOutcome.PACKAGE_NOT_FOUND

        if _settled_by_this_caller(package, claim_token):
            _log_deadline_exceeded(package_id, package)
            return PackageClaimOutcome.DEADLINE_PASSED

        if package.get("status") != PackageStatus.PROCESSING:
            return PackageClaimOutcome.NOT_PROCESSING

        now = int(time.time())
        if _deadline_reached(package, now):
            try:
                _settle_expired_package(package_id, package, etag=etag, now=now, settlement_token=claim_token)
            except repository.ConditionalWriteConflict:
                # 被別人搶先：這次的判斷已經過時，進下一次重讀重判
                continue
            return PackageClaimOutcome.DEADLINE_PASSED

        if package.get("worker_claimed_at") is not None:
            if package.get("worker_claim_token") == claim_token:
                return PackageClaimOutcome.CLAIMED
            return PackageClaimOutcome.ALREADY_CLAIMED

        claimed = _claimed_package(package, now, claim_token, request_id)
        try:
            repository.write_package_if_match(package_id, claimed, etag)
        except repository.ConditionalWriteConflict:
            # 被別人搶先：重讀重判，也許別人已經認領、或打包已被收斂
            continue
        return PackageClaimOutcome.CLAIMED

    # 每一次寫入都被搶先：沒有認領到，worker 略過這次執行
    return PackageClaimOutcome.CLAIM_CONFLICT


def _stored_by_this_run(package: dict, claim_token: str, status: PackageStatus, result: dict) -> bool:
    """判斷一份已經不是處理中的打包文件，是不是這次執行先前已經寫進去的同一個結果

    S3 的條件寫入可能其實已經成功、回應卻逾時或中斷，SDK 重送同一個請求時 ETag 已被自己改掉而被判成條件衝突，
    重讀看到的就是自己剛寫入的內容。要同時符合三件事才算是自己寫的：認領代號就是這次執行的、
    保存的狀態等於這次要寫的狀態、保存的結果整個物件（用 == 比對）等於這次要寫的結果。

    Args:
        package (dict): 讀到的打包文件，狀態已經不是處理中
        claim_token (str): 這次執行的認領代號
        status (PackageStatus): 這次執行要寫入的狀態
        result (dict): 這次執行要寫入的結果

    Returns:
        bool: 三件事都符合時為 True，其餘情況為 False
    """
    if package.get("worker_claim_token") != claim_token:
        return False
    return package.get("status") == status and package.get("result") == result


def store_worker_result(
    package_id: str,
    *,
    claim_token: str,
    status: PackageStatus,
    result: dict,
) -> PackageResultOutcome:
    """打包 worker 認領打包之後，把結束結果（完成或失敗）以條件寫入保存：只有仍持有這個打包的執行寫得進去

    依讀到的打包文件，照下面的順序判斷（順序固定；和 claim_package 不同：不是處理中排在代號不符之前，已到期限排在代號不符之後）：
    1. 打包文件不存在：回 PACKAGE_NOT_FOUND（不會憑空建立打包文件）
    2. 狀態是失敗，而且 settlement_token 就是這次的代號：這次執行先前已經把它收斂，只是沒收到回應，
       補印一行 package_failed，回 DEADLINE_PASSED
    3. 狀態不是處理中：認領代號就是這次的代號、而且保存的狀態與結果等於這次要寫的，代表這次執行先前已經寫入
       （例如寫入其實成功了、回應卻遺失），回 STORED、不再寫入；其餘一律回 NOT_PROCESSING（已收斂或已有結果的打包不覆蓋）
    4. worker_claim_token 不是這次的代號：回 CLAIM_MISMATCH
    5. expires_at 是整數而且已到期限：和狀態查詢收斂逾期打包是同一段（失敗、錯誤代碼 1004、印一行 package_failed），
       收斂代號就是這次的認領代號，收斂成功回 DEADLINE_PASSED。以判斷當下的時間為準：判斷時已到期限就不會存成 completed，
       不論期限之後有沒有人查詢過狀態；判斷時還沒到、寫入在期限後一瞬間才到 S3 的，仍會存成 completed
    6. 其餘以讀取時的 ETag 條件寫入 status、result、updated_at（現在時間，整數秒），其他欄位（包括認領欄位）原樣保留，
       成功回 STORED

    條件寫入被拒絕（打包在讀取之後被更新或刪除）就重讀重判，最多 _WRITE_ATTEMPTS 次，次數用完回 WRITE_CONFLICT。
    讀取或寫入遇到條件衝突以外的 S3 錯誤（例如 SlowDown）不攔截，原樣往外拋；呼叫端可以用同一組內容再保存一次，
    第一次其實已經寫入時，第 2 點與第 3 點會認出來。
    結果是 DEADLINE_PASSED 時，這次執行已把打包收斂成 1004 的失敗；其餘不是 STORED 的結果，
    打包文件維持判斷當下的樣子，沒有被這次執行改動。例外：第三次嘗試的寫入其實成功、卻沒收到回應時回 WRITE_CONFLICT，
    打包卻是這次執行寫入的；寫入的若是收斂，也不會有那一行 package_failed（見 _settle_expired_package）。
    要不要記紀錄由呼叫端決定。

    Args:
        package_id (str): 打包任務 ID
        claim_token (str): 這次執行的認領代號（認領時產生的小寫 UUID 第 4 版）；
            只能用關鍵字傳入，避免和同為字串的 package_id 放反
        status (PackageStatus): 要寫入的狀態，只能是 COMPLETED 或 FAILED；只能用關鍵字傳入
        result (dict): 要寫入的結果（完成時是 file_count、file_size、download_url，失敗時是 error）；只能用關鍵字傳入

    Returns:
        PackageResultOutcome: 保存的結果，只有 STORED 代表結果已經在打包文件裡

    Raises:
        TypeError: package_id、claim_token 不是字串，status 不是 PackageStatus，或 result 不是 dict 時，什麼都沒有讀寫
        ValueError: package_id 或 claim_token 是空字串，或 status 是處理中時，什麼都沒有讀寫
    """
    _require_non_empty_text("package_id", package_id)
    _require_non_empty_text("claim_token", claim_token)
    if not isinstance(status, PackageStatus):
        raise TypeError(f"status 必須是 PackageStatus，不能是 {type(status).__name__}")
    if status == PackageStatus.PROCESSING:
        raise ValueError("status 只能是已完成或失敗，不能是處理中")
    if not isinstance(result, dict):
        raise TypeError(f"result 必須是 dict，不能是 {type(result).__name__}")

    for _ in range(_WRITE_ATTEMPTS):
        package, etag = repository.read_package_with_etag(package_id)
        if package is None:
            return PackageResultOutcome.PACKAGE_NOT_FOUND

        if _settled_by_this_caller(package, claim_token):
            _log_deadline_exceeded(package_id, package)
            return PackageResultOutcome.DEADLINE_PASSED

        if package.get("status") != PackageStatus.PROCESSING:
            if _stored_by_this_run(package, claim_token, status, result):
                return PackageResultOutcome.STORED
            return PackageResultOutcome.NOT_PROCESSING

        if package.get("worker_claim_token") != claim_token:
            return PackageResultOutcome.CLAIM_MISMATCH

        now = int(time.time())
        if _deadline_reached(package, now):
            try:
                _settle_expired_package(package_id, package, etag=etag, now=now, settlement_token=claim_token)
            except repository.ConditionalWriteConflict:
                # 被別人搶先：這次的判斷已經過時，進下一次重讀重判
                continue
            return PackageResultOutcome.DEADLINE_PASSED

        stored = dict(package)
        stored["status"] = status
        stored["result"] = result
        stored["updated_at"] = now
        try:
            repository.write_package_if_match(package_id, stored, etag)
        except repository.ConditionalWriteConflict:
            # 被別人搶先：重讀重判，也許打包已被收斂、結果已被自己寫入，或打包已經不見
            continue
        return PackageResultOutcome.STORED

    # 每一次寫入都被搶先：結果沒有寫進去，打包文件維持最後一次被別人更新的樣子
    return PackageResultOutcome.WRITE_CONFLICT
