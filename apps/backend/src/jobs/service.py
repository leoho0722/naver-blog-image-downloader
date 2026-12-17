"""任務規則：建立任務、提交與派送結果的記錄、逾期任務收斂（AI 任務與一般任務）、判斷能不能打包、寫回結果與 log

這個模組只管「任務該怎麼處理」，不決定 HTTP 狀態碼或給使用者看的訊息；
規則的結果以具名例外回報，由呼叫端（入口、worker）對應成回應或失敗訊息。
這些例外定義在 jobs/errors.py，這裡從那裡匯入，所以 jobs.service.JobNotFoundError 這類寫法照常可用。
任務文件怎麼存、存在哪裡，都交給 jobs.repository。

建立任務與寫回結果有兩組函式，規則不同，並存只是過渡（一般任務改用新的一組之後，會移除舊的一組）：
- 舊的一組給照片函式用：create、complete、fail，直接覆蓋任務文件，不做條件寫入
- 新的一組給任務服務的寫入操作用：create_submission、confirm_dispatch、reject_dispatch、claim、
  complete_claimed、fail_claimed，一律先讀任務（含 ETag）、判斷，再以 ETag 條件寫入；
  被別人搶先就重讀重判，最多 3 次

擷取 log 也有兩組：舊的 save_extraction_log 直接寫入，給照片函式用；
新的 save_extraction_log_claimed 先確認認領代號，給任務服務的 save_extraction_log 操作用，不寫任務文件。
"""

import time
import uuid
from collections.abc import Callable
from dataclasses import dataclass
from typing import Any

from data_models import JobStatus, JobSubmissionNext
from jobs import repository
from jobs.errors import (
    ClaimMismatchError,
    JobAlreadyClaimedError,
    JobConflictError,
    JobExpiredError,
    JobNotFoundError,
    JobNotProcessingError,
    JobNotReadyError,
    JobRequestMismatchError,
    MalformedJobError,
)

# 一般任務從建立到期限的秒數：任務建立後超過這麼久還在處理中，就視為逾期
REGULAR_JOB_LIFETIME_SECONDS = 300

# 提交的新任務（create_submission）從建立到期限的秒數：建立後超過這麼久還在處理中，就視為逾期。
# 這是提交專用的期限，和一般任務的 REGULAR_JOB_LIFETIME_SECONDS 是兩回事，兩個值不要混用
SUBMISSION_LIFETIME_SECONDS = 480

# 逾期任務（AI 任務與一般任務）收斂時，條件寫入最多嘗試的次數（每次被別人搶先就重讀再試）
_EXPIRY_WRITE_RETRIES = 3

# 寫入操作（create_submission、confirm_dispatch、reject_dispatch、claim、complete_claimed、fail_claimed）
# 最多嘗試的次數：每次條件寫入被別人搶先，就重讀任務再判斷一次；用完仍被搶先，就拋出 JobConflictError
_WRITE_ATTEMPTS = 3

# AI 任務逾時被標成失敗時，寫進任務結果的錯誤訊息
_AI_EXPIRY_ERROR = "AI 解析逾時，請重新提交文章。"

# 一般任務逾時被標成失敗時，寫進任務結果的錯誤訊息
_REGULAR_EXPIRY_ERROR = "照片擷取逾時，請重新提交文章。"

# 派送背景 worker 被確定拒絕、任務被標成失敗時，寫進任務結果的錯誤訊息
_DISPATCH_REJECTED_ERROR = "服務暫時無法開始處理這篇文章，請稍後再重新提交。"

# 保存的任務文件沒有 parser 欄位時，比對時當成的解析器種類：
# 舊的一般任務（由照片函式的 create 建立）沒有 parser 欄位，它們就是一般任務
_REGULAR_PARSER = "regular"


def _ai_job_deadline(job: dict) -> int:
    """讀出 AI 任務的期限（UTC 秒），供逾期判斷與提交、認領、寫回結果等寫入操作共用

    期限必須是整數（不含布林值）；缺少或格式不對就無法判斷是否逾期，一律視為任務資料格式錯誤。

    Args:
        job (dict): AI 任務文件

    Returns:
        int: expires_at 欄位的值

    Raises:
        MalformedJobError: expires_at 缺少或不是整數時（它是 ValueError 的子類別，原本接 ValueError 的地方照常接得到）
    """
    expires_at = job.get("expires_at")
    if isinstance(expires_at, bool) or not isinstance(expires_at, int):
        raise MalformedJobError("AI 任務缺少有效的 expires_at")
    return expires_at


def is_ai_job_expired(job: dict, now: int | None = None) -> bool:
    """判斷 AI 處理中任務是否已到期限，供狀態查詢與打包共用

    Args:
        job (dict): 任務文件
        now (int | None): 目前時間（秒），None 表示取現在的時間

    Returns:
        bool: 是 AI 任務、仍在處理中且已到期限時為 True；其他任務一律為 False

    Raises:
        MalformedJobError: AI 處理中任務的 expires_at 缺少或不是整數時（它是 ValueError 的子類別）
    """
    if job.get("parser") != "ai" or job.get("status") != JobStatus.PROCESSING:
        return False

    expires_at = _ai_job_deadline(job)
    now_seconds = int(time.time()) if now is None else int(now)
    return now_seconds >= expires_at


def regular_job_deadline(job: dict) -> int | float | None:
    """算出一般任務的期限（UTC 秒），供收斂與擷取 worker 共用

    只算一般任務的期限，不看 status 也不看 parser；AI 任務的期限由 is_ai_job_expired 判斷。
    有 expires_at 且它是整數（不含布林值）時，期限就是它；否則 created_at 是整數或浮點數
    （不含布林值）時，期限是 created_at 加上 REGULAR_JOB_LIFETIME_SECONDS（舊任務沒有 expires_at，用這個推算）；
    兩個欄位都沒有可用的值，就沒有期限。期限欄位的格式不對時不拋出例外，改用 created_at 推算。

    Args:
        job (dict): 任務文件

    Returns:
        int | float | None: 一般任務的期限（UTC 秒）；沒有可用的期限欄位時為 None
    """
    expires_at = job.get("expires_at")
    if isinstance(expires_at, int) and not isinstance(expires_at, bool):
        return expires_at

    created_at = job.get("created_at")
    if isinstance(created_at, (int, float)) and not isinstance(created_at, bool):
        return created_at + REGULAR_JOB_LIFETIME_SECONDS

    return None


def timeout_result(job: dict, now: int | float) -> dict:
    """組出任務逾時被標成失敗時要保存的結果，供逾期收斂與擷取 worker 的逾時處理共用

    形狀和一般的擷取結果相同，所以 Web 不用另外處理；錯誤訊息依任務種類決定（AI 任務與一般任務各一句）。

    Args:
        job (dict): 逾期的任務文件，用它的 parser 決定訊息，用它的 created_at 算已經花了多久
        now (int | float): 目前時間（UTC 秒）

    Returns:
        dict: 逾時結果；elapsed_time 是 now 減 created_at（最少 0），created_at 缺少或不是數字時用 now 代替
    """
    created_at = job.get("created_at", now)
    if isinstance(created_at, bool) or not isinstance(created_at, (int, float)):
        created_at = now

    error = _AI_EXPIRY_ERROR if job.get("parser") == "ai" else _REGULAR_EXPIRY_ERROR
    return {
        "total_images": 0,
        "successful_downloads": 0,
        "failure_downloads": 0,
        "image_urls": [],
        "errors": [error],
        "elapsed_time": float(max(0, now - created_at)),
    }


def _is_expired(job: dict, now: int) -> bool:
    """判斷任務（AI 任務或一般任務）是否已逾期，供收斂迴圈與最後一次重讀共用

    AI 任務照 is_ai_job_expired 判斷；一般任務必須是處理中、有期限，而且現在時間到達（含）期限才算逾期。

    Args:
        job (dict): 任務文件
        now (int): 目前時間（秒）

    Returns:
        bool: 已逾期時為 True

    Raises:
        ValueError: AI 處理中任務的 expires_at 缺少或不是整數時（一般任務不會拋出）
    """
    if job.get("parser") == "ai":
        return is_ai_job_expired(job, now)

    if job.get("status") != JobStatus.PROCESSING:
        return False

    deadline = regular_job_deadline(job)
    return deadline is not None and now >= deadline


def _expired_job(job: dict, now: int) -> dict:
    """依逾期的任務產生「已失敗」的任務文件（不修改原本的文件）

    Args:
        job (dict): 逾期的任務文件（AI 任務或一般任務）
        now (int): 目前時間（秒）

    Returns:
        dict: 狀態改為失敗、帶逾時結果的新任務文件
    """
    expired_job = dict(job)
    expired_job["status"] = JobStatus.FAILED
    expired_job["updated_at"] = now
    expired_job["result"] = timeout_result(job, now)
    return expired_job


def _converge_expired_job(job_id: str, job: dict, etag: str | None) -> dict | None:
    """條件收斂逾期的任務：逾期就以 ETag 條件寫入「已失敗」，競爭後重讀並保留已保存的狀態

    AI 任務與一般任務走同一條流程，只有「怎麼判斷逾期」不同（見 _is_expired）。

    Args:
        job_id (str): 任務 ID
        job (dict): 已讀到的任務文件
        etag (str | None): 讀取任務文件時取得的 ETag

    Returns:
        收斂後的任務文件；競爭後重讀時任務已不存在則回傳 None

    Raises:
        ValueError: AI 欄位格式錯誤，或逾期任務缺少 ETag 時
        JobConflictError: 條件寫入連續被搶先，最後一次重讀時仍然逾期
    """
    current_job = job
    current_etag = etag

    for _ in range(_EXPIRY_WRITE_RETRIES):
        now_seconds = int(time.time())
        if not _is_expired(current_job, now_seconds):
            return current_job
        if not current_etag:
            raise ValueError("逾期任務缺少 S3 ETag")

        expired_job = _expired_job(current_job, now_seconds)
        try:
            repository.write_job_if_match(job_id, expired_job, current_etag)
            return expired_job
        except repository.ConditionalWriteConflict:
            current_job, current_etag = repository.read_job_with_etag(job_id)
            if current_job is None:
                return None

    current_job, _ = repository.read_job_with_etag(job_id)
    if current_job is None:
        return None
    final_now = int(time.time())
    if not _is_expired(current_job, final_now):
        return current_job
    raise JobConflictError("逾期任務狀態持續競爭，請重新查詢")


def _converge_or_raise_malformed(job_id: str, job: dict, etag: str | None) -> dict | None:
    """執行逾時收斂，並把收斂過程中的 ValueError 統一包成 MalformedJobError

    只包住收斂本身，呼叫端在它前後的讀取不會被包裝。

    Args:
        job_id (str): 任務 ID
        job (dict): 已讀到的任務文件
        etag (str | None): 讀取任務文件時取得的 ETag

    Returns:
        收斂後的任務文件；競爭後重讀時任務已不存在則回傳 None

    Raises:
        MalformedJobError: 收斂過程中發生 ValueError 時，訊息與原本的錯誤相同
        JobConflictError: 條件寫入連續被搶先，最後一次重讀時仍然逾期
    """
    try:
        return _converge_expired_job(job_id, job, etag)
    except ValueError as error:
        raise MalformedJobError(str(error)) from error


def create(blog_url: str) -> str:
    """建立新任務，把初始狀態（處理中）與期限（建立後 REGULAR_JOB_LIFETIME_SECONDS 秒）寫入 S3

    Args:
        blog_url (str): Naver Blog 文章 URL

    Returns:
        str: 新建立的任務 ID（UUID）
    """
    job_id = str(uuid.uuid4())
    created_at = int(time.time())
    job_data = {
        "job_id": job_id,
        "status": JobStatus.PROCESSING,
        "blog_url": blog_url,
        "result": None,
        "created_at": created_at,
        "expires_at": created_at + REGULAR_JOB_LIFETIME_SECONDS,
    }
    repository.write_job(job_id, job_data)
    return job_id


def get(job_id: str) -> dict:
    """取得任務文件，供狀態查詢使用；逾期的處理中任務（AI 任務或一般任務）會先收斂成已失敗

    Args:
        job_id (str): 任務 ID

    Returns:
        dict: 任務文件

    Raises:
        JobNotFoundError: 任務不存在，或收斂過程中讀不到任務時
        JobConflictError: 逾期收斂的條件寫入持續被搶先，請稍後再查詢時
        MalformedJobError: 任務的 AI 欄位格式錯誤時
    """
    job, etag = repository.read_job_with_etag(job_id)
    if not job:
        raise JobNotFoundError(f"任務不存在: {job_id}")

    job = _converge_or_raise_malformed(job_id, job, etag)
    if not job:
        raise JobNotFoundError(f"任務不存在: {job_id}")
    return job


def get_packageable(job_id: str) -> dict:
    """取得可以打包的任務文件，供打包入口與打包 worker 使用

    不論 AI 任務或一般任務，已保存的狀態都必須是已完成才能打包；
    狀態不是已完成（處理中、已失敗、缺少或無法判斷）一律不能打包。
    所有任務都會先做逾時收斂：逾期的處理中任務先收斂成已失敗，再依收斂後的狀態判斷。
    已完成但沒有結果的一般任務照舊回傳，有沒有結果由打包 worker 判斷。

    Args:
        job_id (str): 任務 ID

    Returns:
        dict: 任務文件

    Raises:
        JobNotFoundError: 任務不存在，或收斂過程中讀不到任務時
        JobNotReadyError: 任務尚未完成或已失敗，不能打包時；帶已保存的任務狀態與是否為 AI 任務
        MalformedJobError: 任務的 AI 欄位格式錯誤時
    """
    job, etag = repository.read_job_with_etag(job_id)
    if not job:
        raise JobNotFoundError(f"任務不存在: {job_id}")

    is_ai = job.get("parser") == "ai"
    try:
        job = _converge_or_raise_malformed(job_id, job, etag)
    except JobConflictError:
        # 逾期收斂一直被其他寫入搶先：重讀已保存的任務，依它的狀態回報不能打包的原因
        saved_job = repository.read_job(job_id)
        saved_status = saved_job.get("status") if isinstance(saved_job, dict) else None
        raise JobNotReadyError(saved_status, is_ai=is_ai) from None
    if not job:
        raise JobNotFoundError(f"任務不存在: {job_id}")
    if job.get("status") != JobStatus.COMPLETED:
        raise JobNotReadyError(job.get("status"), is_ai=job.get("parser") == "ai")
    return job


def get_processing(job_id: str) -> dict | None:
    """讀取任務，只在任務存在且仍在處理中時回傳，供擷取 worker 開始前檢查用

    不收斂、不寫入、也不判斷期限；期限由 worker 自己用 regular_job_deadline 判斷。
    S3 回報 NoSuchKey 以外的錯誤時照常往外拋，不當成任務不存在。

    Args:
        job_id (str): 任務 ID

    Returns:
        dict | None: 任務存在且狀態為處理中時回傳任務文件；任務不存在，或狀態不是處理中時為 None
    """
    job = repository.read_job(job_id)
    if isinstance(job, dict) and job.get("status") == JobStatus.PROCESSING:
        return job
    return None


def complete(job_id: str, result: dict):
    """把任務標成已完成並寫入結果

    Args:
        job_id (str): 任務 ID
        result (dict): 任務執行結果
    """
    repository.update_job_status(job_id, JobStatus.COMPLETED, result)


def fail(job_id: str, result: dict):
    """把任務標成失敗並寫入結果（通常含錯誤訊息）

    Args:
        job_id (str): 任務 ID
        result (dict): 任務執行結果或錯誤資訊
    """
    repository.update_job_status(job_id, JobStatus.FAILED, result)


@dataclass(frozen=True)
class SubmissionResult:
    """create_submission 的結果：這次有沒有新建任務、呼叫端下一步該做什麼，以及操作之後保存的任務文件"""

    # 這次是不是新建立的任務；任務原本就存在（重送）時為 False
    created: bool
    # 呼叫端下一步要做什麼：派送背景 worker、回已受理，或回已保存的失敗
    next: JobSubmissionNext
    # 操作之後保存的任務文件：有寫入時是寫入的內容，沒有寫入時是讀到的內容
    job: dict


@dataclass(frozen=True)
class DispatchResult:
    """confirm_dispatch 與 reject_dispatch 的結果：呼叫端下一步該做什麼，以及操作之後保存的任務文件"""

    # 呼叫端下一步要做什麼：回已受理，或回已保存的失敗（這兩個操作都不會要求再派送）
    next: JobSubmissionNext
    # 操作之後保存的任務文件：有寫入時是寫入的內容，沒有寫入時是讀到的內容
    job: dict


def _is_accepted(job: dict) -> bool:
    """判斷任務是否已受理：背景 worker 已確認收到派送（dispatch_confirmed_at），或已經認領了任務（worker_claimed_at）

    兩個欄位只要有一個不是 None 就算已受理；欄位缺少視同 None。不看任務的狀態，也不看期限。

    Args:
        job (dict): 任務文件

    Returns:
        bool: 已受理時為 True
    """
    return job.get("dispatch_confirmed_at") is not None or job.get("worker_claimed_at") is not None


def _stored_parser(job: dict) -> Any:
    """讀出保存的任務的解析器種類，供重送比對與認領比對共用：沒有 parser 欄位的舊一般任務當成 "regular"

    只有欄位完全不存在才套用預設；欄位存在但值是 null 或別的值，原樣回傳，所以會和請求的 parser 不符。
    AI 任務一定有 parser 欄位，不受影響。

    Args:
        job (dict): 保存的任務文件

    Returns:
        Any: 保存的 parser 值；沒有 parser 欄位時是 "regular"
    """
    return job.get("parser", _REGULAR_PARSER)


def _retry_on_conflict[T](attempt: Callable[[], T]) -> T:
    """執行「讀任務、判斷、條件寫入」的一次嘗試；條件寫入被別人搶先就重來，最多 _WRITE_ATTEMPTS 次

    每次嘗試都由 attempt 自己重新讀任務、重新判斷，這個函式只管次數：
    attempt 拋出 ConditionalWriteConflict（任務在讀取之後被別人更新、或建立時別人已先建立）才會重來，
    其他例外（包含任務規則的例外）原樣往外拋，不重來。建立、確認派送、拒絕派送、認領與寫回結果都共用它。

    Args:
        attempt (Callable[[], T]): 一次完整的嘗試，成功時回傳結果

    Returns:
        T: 其中一次成功的嘗試所回傳的結果

    Raises:
        JobConflictError: 連續 _WRITE_ATTEMPTS 次都被搶先
    """
    for _ in range(_WRITE_ATTEMPTS):
        try:
            return attempt()
        except repository.ConditionalWriteConflict:
            # 被別人搶先：這次的判斷已經過時，進下一次嘗試重讀任務
            continue
    raise JobConflictError("任務狀態持續競爭，請稍後重試")


def _read_decide_write[T](job_id: str, decide: Callable[[dict, int], tuple[dict | None, T]]) -> tuple[dict, T]:
    """讀出已存在的任務，交給 decide 判斷，需要寫入就以 ETag 條件寫入；被搶先就重讀重判，最多 _WRITE_ATTEMPTS 次

    給「任務一定要已經存在」的寫入操作共用（確認派送、拒絕派送、認領與寫回結果）。
    任務規則不符時，由 decide 在寫入之前直接拋出規則例外；這時什麼都沒寫。

    Args:
        job_id (str): 任務 ID
        decide (Callable[[dict, int], tuple[dict | None, T]]): 判斷函式，收到讀到的任務文件與目前時間（秒），
            回傳 (要寫入的新任務文件, 要原樣交給呼叫端的附帶結果)；新任務文件是 None 表示不用寫入

    Returns:
        tuple[dict, T]: (操作之後保存的任務文件, decide 回傳的附帶結果)；
            有寫入時任務文件是寫入的內容，沒有寫入時是讀到的內容

    Raises:
        JobNotFoundError: 任務不存在（包含競爭後重讀時任務已不存在）
        JobConflictError: 連續 _WRITE_ATTEMPTS 次都被搶先
    """

    def attempt() -> tuple[dict, T]:
        """一次嘗試：重新讀任務、判斷，需要時以讀到的 ETag 條件寫入"""
        job, etag = repository.read_job_with_etag(job_id)
        if job is None:
            raise JobNotFoundError(f"任務不存在: {job_id}")
        new_job, extra = decide(job, int(time.time()))
        if new_job is None:
            return job, extra
        repository.write_job_if_match(job_id, new_job, etag)
        return new_job, extra

    return _retry_on_conflict(attempt)


def _new_submission_job(job_id: str, blog_url: str, parser: str, now: int) -> dict:
    """組出提交的新任務文件：處理中、還沒有結果、也還沒有受理，期限是建立時間加 SUBMISSION_LIFETIME_SECONDS 秒

    Args:
        job_id (str): 任務 ID
        blog_url (str): 呼叫端送來的文章網址，原樣保存
        parser (str): 解析器種類
        now (int): 目前時間（UTC 秒），也是任務的建立時間

    Returns:
        dict: 新的任務文件
    """
    return {
        "job_id": job_id,
        "status": JobStatus.PROCESSING,
        "blog_url": blog_url,
        "result": None,
        "created_at": now,
        "parser": parser,
        "expires_at": now + SUBMISSION_LIFETIME_SECONDS,
        "dispatch_confirmed_at": None,
        "worker_claimed_at": None,
    }


def _replay_submission(
    job_id: str, job: dict, etag: str | None, blog_url: str, parser: str, now: int
) -> SubmissionResult:
    """任務已存在時的重送規則：依固定的順序判斷，決定呼叫端下一步該做什麼

    順序：parser 不同回報不符（保存的任務沒有 parser 欄位時，當成 "regular"）；網址不同回報不符；已受理回 accepted；
    failed 回 failed；completed 回 accepted；processing 還沒到期限回 dispatch；
    processing 已到（含）期限，就以 ETag 條件寫入逾時失敗並回 failed。

    Args:
        job_id (str): 任務 ID
        job (dict): 已讀到的任務文件
        etag (str | None): 讀取任務文件時取得的 ETag，逾時收斂的條件寫入要用
        blog_url (str): 這次請求帶的文章網址
        parser (str): 這次請求帶的解析器種類
        now (int): 目前時間（UTC 秒）

    Returns:
        SubmissionResult: created 一定是 False；job 是這次操作之後保存的任務文件

    Raises:
        JobRequestMismatchError: 保存的 parser 或網址和這次請求不同（field 是不同的那一個欄位）
        MalformedJobError: 保存的狀態不認得，或處理中任務的 expires_at 不是整數
        repository.ConditionalWriteConflict: 逾時收斂的條件寫入被別人搶先（由呼叫端重試）
    """
    if _stored_parser(job) != parser:
        raise JobRequestMismatchError("parser")
    if job.get("blog_url") != blog_url:
        raise JobRequestMismatchError("blog_url")

    status = job.get("status")
    if _is_accepted(job) or status == JobStatus.COMPLETED:
        return SubmissionResult(created=False, next=JobSubmissionNext.ACCEPTED, job=job)
    if status == JobStatus.FAILED:
        return SubmissionResult(created=False, next=JobSubmissionNext.FAILED, job=job)
    if status != JobStatus.PROCESSING:
        raise MalformedJobError(f"任務 {job_id} 的狀態無法辨識: {status!r}")

    if _ai_job_deadline(job) > now:
        return SubmissionResult(created=False, next=JobSubmissionNext.DISPATCH, job=job)

    expired_job = _expired_job(job, now)
    repository.write_job_if_match(job_id, expired_job, etag)
    return SubmissionResult(created=False, next=JobSubmissionNext.FAILED, job=expired_job)


def create_submission(job_id: str, blog_url: str, parser: str) -> SubmissionResult:
    """建立提交的新任務；任務已經存在就依重送規則回傳下一步，不覆蓋、不重建

    和舊的 create 不同：舊的 create 由服務自己產生 job_id、無條件覆蓋，給照片函式用；
    這個函式的 job_id 由呼叫端指定（同一個 job_id 重送是安全的），只在任務不存在時才寫入，
    期限是 SUBMISSION_LIFETIME_SECONDS 秒。兩組並存只是過渡，一般任務改用新的一組之後會移除舊的。
    欄位格式（job_id 是小寫 UUID、blog_url 是非空字串、parser 是 "ai" 或 "regular"）由呼叫端先檢查；
    這裡不檢查網址是不是 Naver 文章網址，原樣保存，比較時逐字比對。
    兩種任務的期限都是 SUBMISSION_LIFETIME_SECONDS 秒；重送時，沒有 parser 欄位的舊一般任務當成 "regular"。

    每次嘗試先讀任務：不存在就以「只在不存在時寫入」建立，存在就走重送規則（見 _replay_submission）。
    建立或逾時收斂的寫入被別人搶先，就重讀重判，最多 _WRITE_ATTEMPTS 次。

    Args:
        job_id (str): 任務 ID，由呼叫端指定
        blog_url (str): 文章網址，原樣保存
        parser (str): 解析器種類

    Returns:
        SubmissionResult: created 表示這次有沒有新建；next 是呼叫端下一步；job 是操作之後保存的任務文件

    Raises:
        JobRequestMismatchError: 任務已存在，但保存的 parser（沒有 parser 欄位時當成 "regular"）或網址和這次請求不同
        MalformedJobError: 保存的任務狀態不認得，或處理中任務的 expires_at 不是整數
        JobConflictError: 寫入連續被搶先
    """

    def attempt() -> SubmissionResult:
        """一次嘗試：重新讀任務，不存在就建立，存在就依重送規則判斷"""
        job, etag = repository.read_job_with_etag(job_id)
        now = int(time.time())
        if job is None:
            new_job = _new_submission_job(job_id, blog_url, parser, now)
            repository.create_job_if_absent(job_id, new_job)
            return SubmissionResult(created=True, next=JobSubmissionNext.DISPATCH, job=new_job)
        return _replay_submission(job_id, job, etag, blog_url, parser, now)

    return _retry_on_conflict(attempt)


def _dispatch_rejected_result() -> dict:
    """組出派送被確定拒絕時保存的任務結果：三個計數都是 0、沒有圖片網址、只有一句錯誤訊息、耗時 0

    形狀和一般的擷取結果相同，Web 不用另外處理。每次回傳新的字典，不會有人改到共用的物件。

    Returns:
        dict: 派送被拒絕的結果
    """
    return {
        "total_images": 0,
        "successful_downloads": 0,
        "failure_downloads": 0,
        "image_urls": [],
        "errors": [_DISPATCH_REJECTED_ERROR],
        "elapsed_time": 0,
    }


def _dispatch_confirmed_job(job: dict, now: int) -> dict:
    """依處理中的任務產生「派送已確認」的任務文件（不修改原本的文件）

    Args:
        job (dict): 處理中、還沒有受理的任務文件
        now (int): 目前時間（秒），寫進 dispatch_confirmed_at 與 updated_at

    Returns:
        dict: 帶著 dispatch_confirmed_at 與 updated_at 的新任務文件，其他欄位原樣保留
    """
    confirmed_job = dict(job)
    confirmed_job["dispatch_confirmed_at"] = now
    confirmed_job["updated_at"] = now
    return confirmed_job


def _dispatch_rejected_job(job: dict, now: int) -> dict:
    """依處理中的任務產生「派送被拒絕、已失敗」的任務文件（不修改原本的文件）

    Args:
        job (dict): 處理中、還沒有受理的任務文件
        now (int): 目前時間（秒），寫進 updated_at

    Returns:
        dict: 狀態改為失敗、帶派送被拒絕結果的新任務文件，其他欄位原樣保留
    """
    rejected_job = dict(job)
    rejected_job["status"] = JobStatus.FAILED
    rejected_job["updated_at"] = now
    rejected_job["result"] = _dispatch_rejected_result()
    return rejected_job


def _record_dispatch_outcome(
    job_id: str, write_outcome: Callable[[dict, int], dict], next_after_write: JobSubmissionNext
) -> DispatchResult:
    """確認派送與拒絕派送共用的流程：已受理或已完成不寫入回 accepted，已失敗不寫入回 failed，處理中才寫入

    不比較目前時間與 expires_at，也不看 parser：這兩個操作只記錄派送的結果。

    Args:
        job_id (str): 任務 ID
        write_outcome (Callable[[dict, int], dict]): 任務處理中、還沒有受理時，依任務與目前時間產生要寫入的新任務文件
        next_after_write (JobSubmissionNext): 寫入之後回給呼叫端的下一步

    Returns:
        DispatchResult: 下一步與操作之後保存的任務文件

    Raises:
        JobNotFoundError: 任務不存在
        MalformedJobError: 任務的狀態不認得
        JobConflictError: 寫入連續被搶先
    """

    def decide(job: dict, now: int) -> tuple[dict | None, JobSubmissionNext]:
        """依讀到的任務決定要不要寫入，以及寫入或不寫入時的下一步"""
        status = job.get("status")
        if _is_accepted(job) or status == JobStatus.COMPLETED:
            return None, JobSubmissionNext.ACCEPTED
        if status == JobStatus.FAILED:
            return None, JobSubmissionNext.FAILED
        if status != JobStatus.PROCESSING:
            raise MalformedJobError(f"任務 {job_id} 的狀態無法辨識: {status!r}")
        return write_outcome(job, now), next_after_write

    stored_job, next_step = _read_decide_write(job_id, decide)
    return DispatchResult(next=next_step, job=stored_job)


def confirm_dispatch(job_id: str) -> DispatchResult:
    """記錄背景 worker 已受理（派送已確認）：處理中而且還沒有受理的任務，寫入 dispatch_confirmed_at 與 updated_at

    已受理或已完成的任務不寫入，回 accepted；已失敗的任務不寫入，回 failed。
    不比較目前時間與 expires_at：已經逾期但還沒有受理紀錄的任務，確認派送照樣寫入，之後由狀態查詢收斂。

    Args:
        job_id (str): 任務 ID

    Returns:
        DispatchResult: 下一步（accepted 或 failed）與操作之後保存的任務文件

    Raises:
        JobNotFoundError: 任務不存在
        MalformedJobError: 任務的狀態不認得
        JobConflictError: 寫入連續被搶先
    """
    return _record_dispatch_outcome(job_id, _dispatch_confirmed_job, JobSubmissionNext.ACCEPTED)


def reject_dispatch(job_id: str) -> DispatchResult:
    """派送被確定拒絕：處理中而且還沒有受理的任務改成失敗，結果是「服務暫時無法開始處理這篇文章」

    已受理或已完成的任務不寫入，回 accepted（派送其實已經成功，不能把它標成失敗）；
    已失敗的任務不寫入，回 failed。不比較目前時間與 expires_at。

    Args:
        job_id (str): 任務 ID

    Returns:
        DispatchResult: 下一步（accepted 或 failed）與操作之後保存的任務文件

    Raises:
        JobNotFoundError: 任務不存在
        MalformedJobError: 任務的狀態不認得
        JobConflictError: 寫入連續被搶先
    """
    return _record_dispatch_outcome(job_id, _dispatch_rejected_job, JobSubmissionNext.FAILED)


def _claimed_job(job: dict, now: int, claim_token: str, request_id: str) -> dict:
    """依處理中、還沒有人認領的任務產生「已認領」的任務文件（不修改原本的文件）

    Args:
        job (dict): 處理中、worker_claimed_at 是 None 的任務文件
        now (int): 目前時間（秒），寫進 worker_claimed_at 與 updated_at
        claim_token (str): 這次認領的代號，worker 每次執行產生一個
        request_id (str): 這次 Lambda 呼叫的 request id，另外記錄，不當成認領代號

    Returns:
        dict: 帶著四個認領欄位的新任務文件，其他欄位原樣保留
    """
    claimed_job = dict(job)
    claimed_job["worker_claimed_at"] = now
    claimed_job["updated_at"] = now
    claimed_job["worker_claim_token"] = claim_token
    claimed_job["worker_request_id"] = request_id
    return claimed_job


def claim(job_id: str, claim_token: str, request_id: str, parser: str) -> dict:
    """讓一個 worker 認領任務：同一個任務只能認領一次，同一個認領代號重送會得到相同的結果

    欄位格式（claim_token 是小寫 UUID、request_id 是非空字串、parser 是 "ai" 或 "regular"）由呼叫端先檢查。
    判斷順序固定，期限排在已認領之前：
    任務不存在；parser 和請求不同（保存的任務沒有 parser 欄位時，當成 "regular"，所以舊的一般任務可以用 "regular" 認領）；
    狀態不是處理中；expires_at 不是整數；
    已到（含）期限，就以 ETag 條件寫入逾時失敗，寫入成功之後才回報已逾期；
    已經認領過，同一個認領代號回傳已保存的任務（不寫入），不同的代號或沒有記認領代號的舊任務回報已被認領；
    其餘的任務以 ETag 條件寫入認領。寫入被別人搶先就重讀重判，最多 _WRITE_ATTEMPTS 次，
    所以逾時結果被搶先時，可能重讀後發現別人已經寫入完成結果，就改回報任務已結束。

    Args:
        job_id (str): 任務 ID
        claim_token (str): 認領代號，worker 每次執行產生一個；Lambda 重送同一個背景事件時代號不同，所以不會再次認領
        request_id (str): 這次 Lambda 呼叫的 request id，另外記錄，不當成認領代號
        parser (str): 解析器種類

    Returns:
        dict: 認領之後保存的任務文件；同一個代號重送時是已保存的任務文件

    Raises:
        JobNotFoundError: 任務不存在
        JobRequestMismatchError: 保存的 parser（沒有 parser 欄位時當成 "regular"）和請求不同（field 是 "parser"）
        JobNotProcessingError: 任務已經不是處理中，帶已保存的狀態
        MalformedJobError: 處理中任務的 expires_at 不是整數
        JobExpiredError: 任務已到期限，已收斂成逾時失敗（寫入成功之後才拋出）
        JobAlreadyClaimedError: 任務已被別的認領代號認領，或舊的認領沒有記認領代號
        JobConflictError: 寫入連續被搶先
    """

    def decide(job: dict, now: int) -> tuple[dict | None, JobExpiredError | None]:
        """依讀到的任務決定要寫入什麼；逾期時回傳逾時失敗的文件，並附上寫入成功之後要拋出的例外"""
        if _stored_parser(job) != parser:
            raise JobRequestMismatchError("parser")
        status = job.get("status")
        if status != JobStatus.PROCESSING:
            raise JobNotProcessingError(status)
        if _ai_job_deadline(job) <= now:
            return _expired_job(job, now), JobExpiredError(f"任務 {job_id} 已逾期")
        if job.get("worker_claimed_at") is not None:
            if job.get("worker_claim_token") == claim_token:
                return None, None
            raise JobAlreadyClaimedError(f"任務 {job_id} 已被其他 worker 認領")
        return _claimed_job(job, now, claim_token, request_id), None

    stored_job, expired_error = _read_decide_write(job_id, decide)
    if expired_error is not None:
        raise expired_error
    return stored_job


def _store_claimed_result(
    job_id: str, claim_token: str, status: JobStatus, *, result: dict | None, timed_out: bool
) -> dict:
    """complete_claimed 與 fail_claimed 共用的寫回流程：確認任務還在處理中、是這個認領代號認領的、還沒逾期，才寫入結果

    判斷順序固定：任務不存在；狀態不是處理中（已完成與已失敗的任務一律不覆蓋）；認領代號不符
    （沒有人認領、舊的認領沒有記認領代號，都算不符）；expires_at 不是整數；
    已到（含）期限，就以 ETag 條件寫入逾時失敗，寫入成功之後才回報已逾期；
    其餘以 ETag 條件寫入新的狀態、結果與 updated_at。這個流程不看 parser。
    寫入被別人搶先就重讀重判，最多 _WRITE_ATTEMPTS 次，用完拋出 JobConflictError。

    Args:
        job_id (str): 任務 ID
        claim_token (str): 這次請求帶的認領代號
        status (JobStatus): 寫入成功時任務的新狀態，已完成或已失敗
        result (dict | None): 要寫入的結果；timed_out 為 True 時不使用，改寫逾時結果
        timed_out (bool): 是否為 worker 回報解析到期，是的話結果改用 timeout_result(job, now)

    Returns:
        dict: 寫入之後保存的任務文件

    Raises:
        JobNotFoundError: 任務不存在
        JobNotProcessingError: 任務已經不是處理中，帶已保存的狀態
        ClaimMismatchError: 任務不是由這個認領代號認領
        MalformedJobError: expires_at 不是整數
        JobExpiredError: 任務已到期限，已收斂成逾時失敗（寫入成功之後才拋出）
        JobConflictError: 寫入連續被搶先
    """

    def decide(job: dict, now: int) -> tuple[dict | None, JobExpiredError | None]:
        """依讀到的任務決定要寫入什麼；逾期時回傳逾時失敗的文件，並附上寫入成功之後要拋出的例外"""
        saved_status = job.get("status")
        if saved_status != JobStatus.PROCESSING:
            raise JobNotProcessingError(saved_status)
        if job.get("worker_claim_token") != claim_token:
            raise ClaimMismatchError(f"任務 {job_id} 不是由這個認領代號認領")
        if _ai_job_deadline(job) <= now:
            return _expired_job(job, now), JobExpiredError(f"任務 {job_id} 已逾期")
        stored_job = dict(job)
        stored_job["status"] = status
        stored_job["result"] = timeout_result(job, now) if timed_out else result
        stored_job["updated_at"] = now
        return stored_job, None

    saved_job, expired_error = _read_decide_write(job_id, decide)
    if expired_error is not None:
        raise expired_error
    return saved_job


def complete_claimed(job_id: str, claim_token: str, result: dict) -> dict:
    """worker 寫回解析完成的結果：把已認領、還沒逾期的處理中任務標成已完成，並寫入結果

    和舊的 complete 不同：舊的 complete 直接覆蓋任務，給照片函式用；
    這個函式先確認任務由這個認領代號認領、還沒逾期，才以 ETag 條件寫入，已完成或已失敗的任務不會被覆蓋。
    期限用處理這次呼叫時的時間判斷，所以期限之後送到的結果不會出現已完成，而是收斂成逾時失敗。
    判斷順序與錯誤見 _store_claimed_result。欄位格式（claim_token 是小寫 UUID、result 是 JSON 物件）由呼叫端先檢查。

    Args:
        job_id (str): 任務 ID
        claim_token (str): 認領任務時的認領代號
        result (dict): 要寫入的任務結果

    Returns:
        dict: 寫入之後保存的任務文件

    Raises:
        JobNotFoundError: 任務不存在
        JobNotProcessingError: 任務已經不是處理中
        ClaimMismatchError: 任務不是由這個認領代號認領
        MalformedJobError: expires_at 不是整數
        JobExpiredError: 任務已到期限，已收斂成逾時失敗
        JobConflictError: 寫入連續被搶先
    """
    return _store_claimed_result(job_id, claim_token, JobStatus.COMPLETED, result=result, timed_out=False)


def fail_claimed(job_id: str, claim_token: str, *, result: dict | None = None, timed_out: bool = False) -> dict:
    """worker 寫回失敗：把已認領、還沒逾期的處理中任務標成失敗，結果是 worker 給的結果，或是解析到期的逾時結果

    和 complete_claimed 的流程相同，只是新狀態是已失敗。result 與 timed_out 必須剛好給一個：
    給 result，就寫入它；timed_out 為 True（worker 回報解析期限已到），就寫入 timeout_result(job, now)。
    欄位格式由呼叫端先檢查，兩個都給或都沒給是程式寫錯，不是任務規則，所以拋出 ValueError，不轉成錯誤代號。

    Args:
        job_id (str): 任務 ID
        claim_token (str): 認領任務時的認領代號
        result (dict | None): 要寫入的任務結果；沒有給時為 None
        timed_out (bool): worker 回報解析期限已到時為 True

    Returns:
        dict: 寫入之後保存的任務文件

    Raises:
        ValueError: result 與 timed_out 兩個都給或都沒給時
        JobNotFoundError: 任務不存在
        JobNotProcessingError: 任務已經不是處理中
        ClaimMismatchError: 任務不是由這個認領代號認領
        MalformedJobError: expires_at 不是整數
        JobExpiredError: 任務已到期限，已收斂成逾時失敗
        JobConflictError: 寫入連續被搶先
    """
    if (result is not None) == timed_out:
        raise ValueError("fail_claimed 必須剛好給 result 或 timed_out 其中一個")
    return _store_claimed_result(job_id, claim_token, JobStatus.FAILED, result=result, timed_out=timed_out)


def save_extraction_log_claimed(job_id: str, claim_token: str, logs: list) -> None:
    """替認領任務的 worker 保存擷取 log：任務存在、而且是這個認領代號認領的，才寫入，已有的 log 整份換掉

    和舊的 save_extraction_log 不同：舊的直接寫入，給照片函式用；這個函式先確認認領代號，
    擋住 Lambda 重送的事件或別的 worker 把 log 蓋掉。
    只看任務是否存在與認領代號，不看任務的狀態與期限（worker 可能在送出結果、甚至逾時處理之後才保存 log），
    也不修改任務文件。log 只由認領的 worker 寫，所以不必條件寫入。
    log 的每個元素原樣保存，不檢查內容。欄位格式（claim_token 是小寫 UUID、logs 是 JSON 陣列）由呼叫端先檢查。

    Args:
        job_id (str): 任務 ID
        claim_token (str): 認領任務時的認領代號
        logs (list): debug log 列表，原樣保存

    Raises:
        JobNotFoundError: 任務不存在
        ClaimMismatchError: 任務不是由這個認領代號認領（沒有人認領、舊的認領沒有記認領代號，都算不符）
    """
    job = repository.read_job(job_id)
    if job is None:
        raise JobNotFoundError(f"任務不存在: {job_id}")
    if job.get("worker_claim_token") != claim_token:
        raise ClaimMismatchError(f"任務 {job_id} 不是由這個認領代號認領")
    repository.write_extraction_log(job_id, logs)


def save_extraction_log(job_id: str, logs: list[dict]):
    """儲存擷取 worker 的 debug log

    Args:
        job_id (str): 任務 ID
        logs (list[dict]): debug log 列表，每筆包含 timestamp 與 message
    """
    repository.write_extraction_log(job_id, logs)
