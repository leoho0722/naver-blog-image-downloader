"""S3 任務狀態管理：建立、查詢、更新任務"""

import time
import uuid

from botocore.exceptions import ClientError

from data_models import JobStatus

from .base import BaseStore

_EXPIRY_WRITE_RETRIES = 3
_AI_EXPIRY_ERROR = "AI 解析逾時，請重新提交文章。"


def is_ai_job_expired(job: dict, now: int | None = None) -> bool:
    """判斷 AI 處理中任務是否已到期限，供狀態與打包入口共用"""
    if job.get("parser") != "ai" or job.get("status") != JobStatus.PROCESSING:
        return False

    expires_at = job.get("expires_at")
    if isinstance(expires_at, bool) or not isinstance(expires_at, int):
        raise ValueError("AI 任務缺少有效的 expires_at")

    now_seconds = int(time.time()) if now is None else int(now)
    return now_seconds >= expires_at


class JobStore(BaseStore):
    """S3 任務狀態管理（建立/查詢/更新 job）"""

    @property
    def _file_suffix(self) -> str:
        return "results"

    def create_job(self, blog_url: str) -> str:
        """建立新任務，將初始狀態寫入 S3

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
        self._put_json(job_id, job_data)
        return job_id

    def update_job(self, job_id: str, status: JobStatus, result: dict | None = None):
        """更新任務狀態與結果

        Args:
            job_id (str): 任務 ID
            status (JobStatus): 新的任務狀態
            result (dict | None): 任務執行結果，None 表示不更新結果
        """
        job = self.get_job(job_id)
        if job is None:
            return
        job["status"] = status
        job["updated_at"] = int(time.time())
        if result is not None:
            job["result"] = result
        self._put_json(job_id, job)

    def get_job(self, job_id: str) -> dict | None:
        """取得任務狀態與結果

        Args:
            job_id (str): 任務 ID

        Returns:
            任務資料 dict，若任務不存在則回傳 None
        """
        return self._get_json(job_id)

    def get_job_with_etag(self, job_id: str) -> tuple[dict | None, str | None]:
        """取得任務與 S3 ETag，供狀態轉移使用"""
        return self._get_json_with_etag(job_id)

    def update_job_if_match(self, job_id: str, job: dict, etag: str):
        """依讀取時的 ETag 更新任務"""
        self._put_json_if_match(job_id, job, etag)

    def expire_ai_job_if_needed(
        self,
        job_id: str,
        job: dict,
        etag: str | None,
        now: int | None = None,
    ) -> dict | None:
        """條件收斂逾期 AI 任務，競爭後重讀並保留已保存狀態"""
        current_job = job
        current_etag = etag

        for _ in range(_EXPIRY_WRITE_RETRIES):
            now_seconds = int(time.time()) if now is None else int(now)
            if not is_ai_job_expired(current_job, now_seconds):
                return current_job
            if not current_etag:
                raise ValueError("逾期 AI 任務缺少 S3 ETag")

            expired_job = self._expired_job(current_job, now_seconds)
            try:
                self.update_job_if_match(job_id, expired_job, current_etag)
                return expired_job
            except ClientError as error:
                if not self._is_conditional_write_conflict(error):
                    raise
                current_job, current_etag = self.get_job_with_etag(job_id)
                if current_job is None:
                    return None

        current_job, _ = self.get_job_with_etag(job_id)
        if current_job is None:
            return None
        final_now = int(time.time()) if now is None else int(now)
        if not is_ai_job_expired(current_job, final_now):
            return current_job
        raise RuntimeError("逾期 AI 任務狀態持續競爭，請重新查詢")

    @staticmethod
    def _expired_job(job: dict, now: int) -> dict:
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

    @staticmethod
    def _is_conditional_write_conflict(error: ClientError) -> bool:
        response = error.response
        code = response.get("Error", {}).get("Code")
        status = response.get("ResponseMetadata", {}).get("HTTPStatusCode")
        return code in {"PreconditionFailed", "ConditionalRequestConflict", "412", "409"} or status in {409, 412}
