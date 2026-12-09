"""S3 debug log 儲存管理"""

from storage import keys

from .base import BaseStore


class LogStore(BaseStore):
    """S3 debug log 管理"""

    def _build_key(self, key_id: str) -> str:
        """建構 debug log 的 S3 key

        擷取 worker 與打包 worker 目前都用這個類別寫 log，兩者的格式相同，
        所以打包 log 暫時也寫在這個位置；之後會把打包 log 搬到打包服務自己的儲存。

        Args:
            key_id (str): 任務 ID

        Returns:
            str: S3 object key
        """
        return keys.extraction_log_key(key_id)

    def save_logs(self, job_id: str, logs: list[dict]):
        """將 debug log 儲存至 S3

        Args:
            job_id (str): 任務 ID
            logs (list[dict]): debug log 列表，每筆包含 timestamp 與 message
        """
        self._put_json(job_id, {"job_id": job_id, "logs": logs})
