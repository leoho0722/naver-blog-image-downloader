"""任務規則：建立任務、AI 任務逾時收斂、判斷能不能打包、寫回結果與 log

這個模組只管「任務該怎麼處理」，不決定 HTTP 狀態碼或給使用者看的訊息；
規則的結果以具名例外回報，由呼叫端（入口、worker）對應成回應或失敗訊息。
任務文件怎麼存、存在哪裡，都交給 jobs.repository。
"""

import time
import uuid

from data_models import JobStatus
from jobs import repository

# 逾期 AI 任務收斂時，條件寫入最多嘗試的次數（每次被別人搶先就重讀再試）
_EXPIRY_WRITE_RETRIES = 3

# AI 任務逾時被標成失敗時，寫進任務結果的錯誤訊息
_AI_EXPIRY_ERROR = "AI 解析逾時，請重新提交文章。"


class JobNotFoundError(Exception):
    """任務不存在，或 AI 任務逾時收斂的過程中（競爭後重讀）讀不到任務"""


class JobConflictError(RuntimeError):
    """逾期 AI 任務的收斂寫入連續 3 次都被別人搶先，最後一次重讀時仍然逾期

    只有 get 會拋出這個例外，請呼叫端稍後再查詢。
    """


class MalformedJobError(ValueError):
    """任務文件的 AI 欄位格式錯誤，無法判斷是否逾期

    例如 expires_at 缺少、是字串或布林值、逾期任務缺少 ETag，或競爭後重讀時 JSON 解析失敗。
    訊息文字與原本的錯誤相同，供呼叫端寫進 debug log。
    """


class JobNotReadyError(Exception):
    """任務還不能打包（尚未完成、已失敗或讀不到狀態），AI 任務與一般任務都會拋出

    只帶已保存的任務狀態與任務種類，不帶給使用者看的訊息；訊息由打包那一邊依兩者決定。
    """

    def __init__(self, status: str | None, is_ai: bool):
        """建立例外並記下任務目前的狀態與任務種類

        Args:
            status (str | None): 已保存的任務狀態（例如 processing、failed），讀不到任務或無法判斷時為 None
            is_ai (bool): 是否為 AI 任務（任務文件的 parser 為 "ai"）；沒有預設值，呼叫端一定要明確指定
        """
        super().__init__(status, is_ai)
        # 已保存的任務狀態，讀不到任務或無法判斷時為 None
        self.status = status
        # 是否為 AI 任務，打包那一邊依它決定給使用者看的訊息用詞
        self.is_ai = is_ai


def is_ai_job_expired(job: dict, now: int | None = None) -> bool:
    """判斷 AI 處理中任務是否已到期限，供狀態查詢與打包共用

    Args:
        job (dict): 任務文件
        now (int | None): 目前時間（秒），None 表示取現在的時間

    Returns:
        bool: 是 AI 任務、仍在處理中且已到期限時為 True；其他任務一律為 False

    Raises:
        ValueError: AI 處理中任務的 expires_at 缺少或不是整數時
    """
    if job.get("parser") != "ai" or job.get("status") != JobStatus.PROCESSING:
        return False

    expires_at = job.get("expires_at")
    if isinstance(expires_at, bool) or not isinstance(expires_at, int):
        raise ValueError("AI 任務缺少有效的 expires_at")

    now_seconds = int(time.time()) if now is None else int(now)
    return now_seconds >= expires_at


def _expired_job(job: dict, now: int) -> dict:
    """依逾期的 AI 任務產生「已失敗」的任務文件（不修改原本的文件）

    Args:
        job (dict): 逾期的 AI 任務文件
        now (int): 目前時間（秒）

    Returns:
        dict: 狀態改為失敗、帶逾時錯誤訊息的新任務文件
    """
    created_at = job.get("created_at", now)
    if isinstance(created_at, bool) or not isinstance(created_at, (int, float)):
        created_at = now

    expired_job = dict(job)
    expired_job["status"] = JobStatus.FAILED
    expired_job["updated_at"] = now
    expired_job["result"] = {
        "total_images": 0,
        "successful_downloads": 0,
        "failure_downloads": 0,
        "image_urls": [],
        "errors": [_AI_EXPIRY_ERROR],
        "elapsed_time": float(max(0, now - created_at)),
    }
    return expired_job


def _converge_expired_ai_job(job_id: str, job: dict, etag: str | None) -> dict | None:
    """條件收斂逾期的 AI 任務：逾期就以 ETag 條件寫入「已失敗」，競爭後重讀並保留已保存的狀態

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
        if not is_ai_job_expired(current_job, now_seconds):
            return current_job
        if not current_etag:
            raise ValueError("逾期 AI 任務缺少 S3 ETag")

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
    if not is_ai_job_expired(current_job, final_now):
        return current_job
    raise JobConflictError("逾期 AI 任務狀態持續競爭，請重新查詢")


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
        return _converge_expired_ai_job(job_id, job, etag)
    except ValueError as error:
        raise MalformedJobError(str(error)) from error


def create(blog_url: str) -> str:
    """建立新任務，把初始狀態（處理中）寫入 S3

    Args:
        blog_url (str): Naver Blog 文章 URL

    Returns:
        str: 新建立的任務 ID（UUID）
    """
    job_id = str(uuid.uuid4())
    job_data = {
        "job_id": job_id,
        "status": JobStatus.PROCESSING,
        "blog_url": blog_url,
        "result": None,
        "created_at": int(time.time()),
    }
    repository.write_job(job_id, job_data)
    return job_id


def get(job_id: str) -> dict:
    """取得任務文件，供狀態查詢使用；逾期的 AI 處理中任務會先收斂成已失敗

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
    AI 任務會先做逾時收斂；一般任務沒有到期欄位，不做逾時收斂。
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

    if job.get("parser") != "ai":
        if job.get("status") != JobStatus.COMPLETED:
            raise JobNotReadyError(job.get("status"), is_ai=False)
        return job

    try:
        job = _converge_or_raise_malformed(job_id, job, etag)
    except JobConflictError:
        # 逾期收斂一直被其他寫入搶先：重讀已保存的任務，依它的狀態回報不能打包的原因
        saved_job = repository.read_job(job_id)
        saved_status = saved_job.get("status") if isinstance(saved_job, dict) else None
        raise JobNotReadyError(saved_status, is_ai=True) from None
    if not job:
        raise JobNotFoundError(f"任務不存在: {job_id}")
    if job.get("status") != JobStatus.COMPLETED:
        raise JobNotReadyError(job.get("status"), is_ai=True)
    return job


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


def save_extraction_log(job_id: str, logs: list[dict]):
    """儲存擷取 worker 的 debug log

    Args:
        job_id (str): 任務 ID
        logs (list[dict]): debug log 列表，每筆包含 timestamp 與 message
    """
    repository.write_extraction_log(job_id, logs)
