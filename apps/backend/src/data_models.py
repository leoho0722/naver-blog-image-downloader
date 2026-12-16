"""資料模型定義：任務與打包的狀態列舉、操作類型列舉（照片 API、任務服務與打包服務的內部 API）、兩個內部 API 的錯誤代號，以及下載結果資料類別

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


class JobServiceOperation(StrEnum):
    """任務服務內部 API 的操作名稱：任務服務（jobs.api）辨識請求、呼叫端（jobs.client）組出請求，都用這一份

    Attributes:
        GET: 取得任務文件，套用狀態查詢的規則（逾期的處理中任務先收斂成失敗）
        GET_PACKAGEABLE: 取得可以打包的任務文件，任務收斂後不是已完成就回報不能打包
        CREATE: 建立或重送提交：任務不存在就建立，已存在就依重送規則回傳下一步
        CONFIRM_DISPATCH: 記錄背景 worker 已受理（派送已確認）
        REJECT_DISPATCH: 派送被確定拒絕時，把任務改成失敗
        CLAIM: worker 認領任務
        COMPLETE: 寫回已完成的結果
        FAIL: 寫回失敗，或回報解析到期（逾時）
    """

    GET = "get"
    GET_PACKAGEABLE = "get_packageable"
    CREATE = "create"
    CONFIRM_DISPATCH = "confirm_dispatch"
    REJECT_DISPATCH = "reject_dispatch"
    CLAIM = "claim"
    COMPLETE = "complete"
    FAIL = "fail"


class JobServiceErrorCode(StrEnum):
    """任務服務內部 API 回報失敗時的錯誤代號：任務服務與呼叫端共用，代號只定義在這裡

    Attributes:
        NOT_FOUND: 任務不存在
        NOT_READY: 任務尚未完成或已失敗，不能打包（只有 get_packageable）
        MALFORMED: 任務的 AI 欄位格式錯誤，無法判斷是否逾期
        UNAVAILABLE: 條件寫入連續被別人搶先，稍後重試有機會成功（唯一可以重試的代號）
        BAD_REQUEST: 內部請求本身無法辨識
        CONFLICT: 請求與已保存的任務不符（提交的 parser 或網址和保存的不一樣）
        NOT_PROCESSING: 任務已經結束（已完成或已失敗），不能再認領或寫入結果
        ALREADY_CLAIMED: 任務已被其他 worker 認領
        CLAIM_MISMATCH: 任務不是由這個認領代號認領，不能寫回結果
        EXPIRED: 任務已逾期，已收斂成逾時失敗
    """

    NOT_FOUND = "not_found"
    NOT_READY = "not_ready"
    MALFORMED = "malformed"
    UNAVAILABLE = "unavailable"
    BAD_REQUEST = "bad_request"
    CONFLICT = "conflict"
    NOT_PROCESSING = "not_processing"
    ALREADY_CLAIMED = "already_claimed"
    CLAIM_MISMATCH = "claim_mismatch"
    EXPIRED = "expired"


class JobSubmissionNext(StrEnum):
    """提交相關的操作（create、confirm_dispatch、reject_dispatch）成功時，告訴呼叫端下一步要做什麼

    Attributes:
        DISPATCH: 派送背景 worker
        ACCEPTED: 已受理，回 202，不派送
        FAILED: 回已保存的失敗
    """

    DISPATCH = "dispatch"
    ACCEPTED = "accepted"
    FAILED = "failed"


class PackagerOperation(StrEnum):
    """打包服務內部 API 的操作名稱：打包服務（packager.api）辨識請求、照片函式的呼叫端（packager.client）組出請求，都用這一份

    Attributes:
        REQUEST_PACKAGE: 建立打包：先驗證照片選擇，再經任務服務確認任務能不能打包，命中快取就重用已完成的打包，否則建立新的打包並派送打包 worker
        GET_PACKAGE: 查詢打包狀態
    """

    REQUEST_PACKAGE = "request_package"
    GET_PACKAGE = "get_package"


class PackagerErrorCode(StrEnum):
    """打包服務內部 API 回報失敗時的錯誤代號：打包服務、照片函式的呼叫端與 routes/package_responses.py 的狀態碼對照表共用，代號只定義在這裡

    Attributes:
        INVALID: 照片選擇（indices）有帶但不是整數陣列（只有 request_package 會回，也只用於這一種情況）
        NOT_FOUND: 任務不存在（request_package），或打包不存在（get_package）
        NOT_READY: 任務尚未完成或已失敗，不能打包（只有 request_package 會回）
        MALFORMED: AI 任務的資料格式錯誤，無法打包（只有 request_package 會回）
        UNAVAILABLE: 任務服務沒有並行名額，呼叫被 Lambda 拒絕（只有 request_package 會回，也是唯一可以重試的代號）
        BAD_REQUEST: 內部請求本身無法辨識，例如事件不是物件、op 不認得，或缺少識別碼
    """

    INVALID = "invalid"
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
