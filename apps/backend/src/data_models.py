"""資料模型定義：任務與打包的狀態列舉、操作類型列舉（照片 API 與任務服務內部 API）、任務服務的錯誤代號，以及下載結果資料類別

狀態與操作類型都繼承 StrEnum：放進 JSON、f-string 或 log 時輸出的是值本身（例如 completed），
而不是 JobStatus.COMPLETED，和字串比較的結果也和一般字串相同。
"""

from dataclasses import dataclass
from enum import StrEnum
from typing import Any


class JobStatus(StrEnum):
    """非同步任務狀態

    Attributes:
        PROCESSING: 任務處理中
        COMPLETED: 任務已完成
        FAILED: 任務失敗
    """

    PROCESSING = "processing"
    COMPLETED = "completed"
    FAILED = "failed"


class PhotoAction(StrEnum):
    """照片 API 的操作類型

    Attributes:
        DOWNLOAD: 提交圖片擷取任務
        STATUS: 查詢擷取任務狀態
        PACKAGE: 提交圖片打包任務
        PACKAGE_STATUS: 查詢打包任務狀態
    """

    DOWNLOAD = "download"
    STATUS = "status"
    PACKAGE = "package"
    PACKAGE_STATUS = "package_status"


class PackageStatus(StrEnum):
    """圖片打包任務狀態

    Attributes:
        PROCESSING: 打包處理中
        COMPLETED: 打包已完成
        FAILED: 打包失敗
    """

    PROCESSING = "processing"
    COMPLETED = "completed"
    FAILED = "failed"


class JobServiceOp(StrEnum):
    """任務服務內部 API 的操作名稱：任務服務（jobs.api）辨識請求、呼叫端（jobs.client）組出請求，都用這一份

    Attributes:
        GET: 取得任務文件，套用狀態查詢的規則（逾期的處理中任務先收斂成失敗）
        GET_PACKAGEABLE: 取得可以打包的任務文件，任務收斂後不是已完成就回報不能打包
    """

    GET = "get"
    GET_PACKAGEABLE = "get_packageable"


class JobServiceErrorCode(StrEnum):
    """任務服務內部 API 回報失敗時的錯誤代號：任務服務與呼叫端共用，代號只定義在這裡

    Attributes:
        NOT_FOUND: 任務不存在
        NOT_READY: 任務尚未完成或已失敗，不能打包（只有 get_packageable）
        MALFORMED: 任務的 AI 欄位格式錯誤，無法判斷是否逾期
        UNAVAILABLE: 逾期收斂的寫入一直被別人搶先，稍後重試有機會成功（只有 get，也是唯一可以重試的代號）
        BAD_REQUEST: 內部請求本身無法辨識
    """

    NOT_FOUND = "not_found"
    NOT_READY = "not_ready"
    MALFORMED = "malformed"
    UNAVAILABLE = "unavailable"
    BAD_REQUEST = "bad_request"


@dataclass
class DownloadResult:
    """圖片下載結果

    Attributes:
        total_images: 頁面上找到的圖片總數
        successful_downloads: 成功擷取的圖片數量
        failure_downloads: 失敗的圖片數量
        image_urls: 成功擷取的圖片 URL 列表
        errors: 錯誤訊息列表
        elapsed_time: 執行耗時（秒）
    """

    total_images: int
    successful_downloads: int
    failure_downloads: int
    image_urls: list[str]
    errors: list[str]
    elapsed_time: float = 0.0

    def to_dict(self) -> dict[str, Any]:
        """轉換為 dict，elapsed_time 四捨五入至小數第二位

        Returns:
            包含所有欄位的 dict
        """
        result = {k: v for k, v in vars(self).items() if k != "elapsed_time"}
        result["elapsed_time"] = round(self.elapsed_time, 2)
        return result
