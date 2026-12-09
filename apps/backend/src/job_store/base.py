"""S3 儲存基礎類別，定義共用 CRUD 抽象介面（實際的 S3 讀寫都交給 storage.s3）"""

from abc import ABC, abstractmethod

from storage import s3


class BaseStore(ABC):
    """S3 儲存基礎類別，提供共用的 S3 CRUD 操作"""

    @abstractmethod
    def _build_key(self, key_id: str) -> str:
        """建構 S3 object key，由子類別透過 storage.keys 決定存放位置

        Args:
            key_id (str): 識別碼（如任務 ID、打包任務 ID 等）

        Returns:
            str: S3 object key
        """
        ...

    def _put_json(self, key_id: str, data: dict):
        """寫入 JSON 資料到 S3

        Args:
            key_id (str): 識別碼，用於建構 S3 key
            data (dict): 要寫入的 JSON 資料
        """
        s3.write_json(self._build_key(key_id), data)

    def _get_json(self, key_id: str) -> dict | None:
        """從 S3 讀取 JSON 資料

        Args:
            key_id (str): 識別碼，用於建構 S3 key

        Returns:
            解析後的 JSON dict，若 key 不存在則回傳 None
        """
        return s3.read_json(self._build_key(key_id))

    def _get_json_with_etag(self, key_id: str) -> tuple[dict | None, str | None]:
        """讀取 JSON 與目前 ETag，供條件更新使用"""
        return s3.read_json_with_etag(self._build_key(key_id))

    def _put_json_if_match(self, key_id: str, data: dict, etag: str):
        """僅在物件 ETag 未變時更新 JSON，ETag 已被別人更新時拋出 storage.s3.ConditionalWriteConflict"""
        s3.write_json_if_match(self._build_key(key_id), data, etag)
