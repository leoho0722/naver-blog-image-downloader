"""任務文件與擷取 log 的讀寫：只負責「放在哪裡、怎麼讀寫」，不含任何任務規則

任務規則（例如 AI 任務逾時要不要標成失敗）都在 jobs.service，這裡只照指示讀、寫 S3。
jobs 套件裡只有這個檔案可以匯入 storage，其他模組都要經由這裡存取。
"""

import time

from data_models import JobStatus
from storage import keys, s3

# 條件寫入時「物件已被別人更新」的例外，從 storage.s3 原樣轉出，
# 讓 jobs.service 接得到這個例外，卻不必直接匯入 storage
ConditionalWriteConflict = s3.ConditionalWriteConflict


def write_job(job_id: str, job: dict):
    """把任務文件整份寫入 S3（已存在就覆蓋）

    Args:
        job_id (str): 任務 ID
        job (dict): 要寫入的任務文件
    """
    s3.write_json(keys.job_result_key(job_id), job)


def read_job(job_id: str) -> dict | None:
    """讀取任務文件（一般讀取）

    只有 S3 回報 NoSuchKey 才當成任務不存在；其他 S3 錯誤照常往外拋。

    Args:
        job_id (str): 任務 ID

    Returns:
        任務文件 dict，任務不存在時回傳 None
    """
    return s3.read_json(keys.job_result_key(job_id))


def read_job_with_etag(job_id: str) -> tuple[dict | None, str | None]:
    """讀取任務文件與目前的 ETag，供之後的條件寫入使用

    Args:
        job_id (str): 任務 ID

    Returns:
        tuple[dict | None, str | None]: (任務文件, ETag)；任務不存在時為 (None, None)
    """
    return s3.read_json_with_etag(keys.job_result_key(job_id))


def write_job_if_match(job_id: str, job: dict, etag: str):
    """只在任務文件的 ETag 與讀取時相同（沒被別人更新過）時，才寫入任務文件

    Args:
        job_id (str): 任務 ID
        job (dict): 要寫入的任務文件
        etag (str): 讀取任務時取得的 ETag

    Raises:
        ConditionalWriteConflict: 任務文件在讀取之後已被別人更新時
    """
    s3.write_json_if_match(keys.job_result_key(job_id), job, etag)


def create_job_if_absent(job_id: str, job: dict):
    """只在任務文件不存在時才建立任務文件；已存在就不覆蓋，不會蓋掉既有的任務

    Args:
        job_id (str): 任務 ID
        job (dict): 要建立的任務文件

    Raises:
        ConditionalWriteConflict: 任務文件已經存在時（既有的任務保持原樣）
    """
    s3.write_json_if_absent(keys.job_result_key(job_id), job)


def update_job_status(job_id: str, status: JobStatus, result: dict | None = None):
    """更新任務的狀態與結果：先讀出整份任務文件，改完再整份寫回

    任務文件不存在時什麼都不做（不會憑空建立任務）。

    Args:
        job_id (str): 任務 ID
        status (JobStatus): 新的任務狀態
        result (dict | None): 任務執行結果，None 表示不更新結果欄位
    """
    job = read_job(job_id)
    if job is None:
        return
    job["status"] = status
    job["updated_at"] = int(time.time())
    if result is not None:
        job["result"] = result
    write_job(job_id, job)


def write_extraction_log(job_id: str, logs: list[dict]):
    """把擷取 worker 的 debug log 寫入任務目錄底下

    Args:
        job_id (str): 任務 ID
        logs (list[dict]): debug log 列表，每筆包含 timestamp 與 message
    """
    s3.write_json(keys.extraction_log_key(job_id), {"job_id": job_id, "logs": logs})
