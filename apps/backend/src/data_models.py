"""資料模型定義：任務與打包的狀態列舉、任務服務內部 API 的操作與錯誤代號列舉、呼叫另一支函式失敗的分類、下載結果資料類別，以及從任務結果取出說明的函式

狀態與操作類型都繼承 StrEnum：放進 JSON、f-string 或 log 時輸出的是值本身（例如 completed），
而不是 JobStatus.COMPLETED，和字串比較的結果也和一般字串相同。
"""

from dataclasses import dataclass
from enum import StrEnum
from typing import Any


class JobStatus(StrEnum):
    """非同步任務狀態"""

    # 任務處理中
    PROCESSING = "processing"
    # 任務已完成
    COMPLETED = "completed"
    # 任務失敗
    FAILED = "failed"


class PackageStatus(StrEnum):
    """圖片打包任務狀態"""

    # 打包處理中
    PROCESSING = "processing"
    # 打包已完成
    COMPLETED = "completed"
    # 打包失敗
    FAILED = "failed"


class JobServiceOperation(StrEnum):
    """任務服務內部 API 的操作名稱：任務服務（jobs.api）辨識請求、呼叫端（jobs.client）組出請求，都用這一份"""

    # 取得可以打包的任務文件，任務收斂後不是已完成就回報不能打包
    GET_PACKAGEABLE = "get_packageable"
    # 建立或重送提交：任務不存在就建立，已存在就依重送規則回傳下一步
    CREATE = "create"
    # 記錄背景 worker 已受理（派送已確認）
    CONFIRM_DISPATCH = "confirm_dispatch"
    # 派送被確定拒絕時，把任務改成失敗
    REJECT_DISPATCH = "reject_dispatch"
    # worker 認領任務
    CLAIM = "claim"
    # 寫回已完成的結果
    COMPLETE = "complete"
    # 寫回失敗，或回報解析到期（逾時）
    FAIL = "fail"
    # 替認領任務的擷取 worker 保存擷取 log（只看認領代號，不看任務狀態與期限）
    SAVE_EXTRACTION_LOG = "save_extraction_log"


class JobServiceErrorCode(StrEnum):
    """任務服務內部 API 回報失敗時的錯誤代號：任務服務與呼叫端共用，代號只定義在這裡"""

    # 任務不存在
    NOT_FOUND = "not_found"
    # 任務尚未完成或已失敗，不能打包（只有 get_packageable）
    NOT_READY = "not_ready"
    # 任務資料格式錯誤，無法判斷是否逾期
    MALFORMED = "malformed"
    # 條件寫入連續被別人搶先，稍後重試有機會成功（唯一可以重試的代號）
    UNAVAILABLE = "unavailable"
    # 內部請求本身無法辨識
    BAD_REQUEST = "bad_request"
    # 請求與已保存的任務不符（提交的 parser 或網址和保存的不一樣）
    CONFLICT = "conflict"
    # 任務已經結束（已完成或已失敗），不能再認領或寫入結果
    NOT_PROCESSING = "not_processing"
    # 任務已被其他 worker 認領
    ALREADY_CLAIMED = "already_claimed"
    # 任務不是由這個認領代號認領，不能寫回結果
    CLAIM_MISMATCH = "claim_mismatch"
    # 任務已逾期，已收斂成逾時失敗
    EXPIRED = "expired"


class JobSubmissionNext(StrEnum):
    """提交相關的操作（create、confirm_dispatch、reject_dispatch）成功時，告訴呼叫端下一步要做什麼"""

    # 派送背景 worker
    DISPATCH = "dispatch"
    # 已受理，回 202，不派送
    ACCEPTED = "accepted"
    # 回已保存的失敗
    FAILED = "failed"


class CallFailureKind(StrEnum):
    """呼叫另一支 Lambda 函式本身失敗的分類：每一種都代表「沒有拿到被呼叫函式可以採信的回答」

    workers.ServiceCallFailure 以它說明失敗的原因，呼叫端依它決定要不要重試、紀錄裡的 outcome 寫什麼。
    名稱與值和 Go 的 CallFailureKind（apps/backend-go/job_service_client.go）一致；
    Go 另外有 canceled、request_not_built 兩種，Python 用到時再加，現在不先列出。
    """

    # Lambda 因並行名額不足拒絕這次呼叫（TooManyRequestsException，HTTP 429），被呼叫的函式沒有執行
    THROTTLED = "throttled"
    # 同步呼叫的回應帶 FunctionError（被呼叫的函式執行失敗）
    FUNCTION_ERROR = "function_error"
    # 同步呼叫的回應內容不是 JSON 物件（空白、陣列、字串、null 或不是合法的 JSON）
    NOT_JSON_OBJECT = "not_json_object"
    # 連線或讀取逾時，被呼叫的函式可能已經執行，也可能沒有
    TIMEOUT = "timeout"
    # 連不上 Lambda 服務，或連線中途被中斷，被呼叫的函式可能已經執行，也可能沒有
    CONNECTION_ERROR = "connection_error"
    # Lambda 服務回了其他錯誤（例如沒有呼叫權限、函式不存在、請求過大），會帶錯誤代碼與 HTTP 狀態碼
    INVOKE_ERROR = "invoke_error"
    # 回應的形狀不是約定的樣子，例如非同步呼叫的狀態碼不是 202，
    # 或 jobs.client 讀到的任務服務回應缺少必要欄位、欄位型別不對
    MALFORMED_RESPONSE = "malformed_response"
    # 任務服務回了呼叫端不認得的錯誤代號；由 jobs.client 判斷，不是 Lambda 呼叫本身的失敗
    UNKNOWN_ERROR_CODE = "unknown_error_code"
    # 非同步呼叫的請求內容超過上限，jobs.client 不送出它，所以完全沒有呼叫任務服務；
    # 只用在 job_service_call 紀錄的 outcome，不會出現在 ServiceCallFailure 的 kind 上
    REQUEST_TOO_LARGE = "request_too_large"


class JobFailureCategory(StrEnum):
    """失敗任務的 result.failure_category 可能的值：查詢路由依它決定狀態碼，值和 Go 的 failureCategoryArticleNotFound 相同

    只有需要用不同狀態碼回應的失敗才有種類，其他失敗的 result 沒有這個欄位。
    """

    # 文章不存在：已被刪除、網址已變更，或部落格不存在；查詢這種任務會得到 HTTP 404
    ARTICLE_NOT_FOUND = "article_not_found"


# 文章不存在時給使用者看的固定說明，擷取 worker 寫進任務結果，查詢路由在結果沒有說明時也用它；
# 和 Go 的 failureMessageArticleNotFound 是同一句，要一起改
ARTICLE_NOT_FOUND_MESSAGE = "找不到這篇文章，可能已被刪除，或網址有誤。"


@dataclass
class DownloadResult:
    """圖片下載結果"""

    # 成功加失敗的張數（successful_downloads + failure_downloads）；重複的網址只算一張
    total_images: int
    # 去重後取得的圖片網址數（等於 image_urls 的長度）
    successful_downloads: int
    # 讀不到可用網址的圖片元素數；不去重，因為沒有網址可以比對是不是同一張
    failure_downloads: int
    # 成功擷取的圖片網址，依文章裡的順序排列，重複的只留第一次出現的那個
    image_urls: list[str]
    # 錯誤訊息列表
    errors: list[str]
    # 執行耗時（秒）
    elapsed_time: float = 0.0
    # 失敗的種類；None 代表沒有種類，寫進任務時不帶這個欄位
    failure_category: JobFailureCategory | None = None

    def to_dict(self) -> dict[str, Any]:
        """轉換為 dict，elapsed_time 四捨五入至小數第二位；沒有失敗種類時不帶 failure_category

        Returns:
            包含所有欄位的 dict
        """
        result = {k: v for k, v in vars(self).items() if k not in ("elapsed_time", "failure_category")}
        if self.failure_category is not None:
            result["failure_category"] = self.failure_category
        result["elapsed_time"] = round(self.elapsed_time, 2)
        return result


def first_error_message(result: dict) -> str | None:
    """取出任務結果的 errors（陣列）裡第一個非空白的字串；errors 不是陣列、元素不是字串時略過，不拋出例外

    提交的回應（已失敗而且從未被受理的任務）與查詢路由（文章不存在的任務）共用，挑選說明的方式才會相同。

    Args:
        result (dict): 任務保存的結果

    Returns:
        str | None: 第一則說明，原樣回傳；沒有時是 None
    """
    errors = result.get("errors")
    if isinstance(errors, list):
        for message in errors:
            if isinstance(message, str) and message.strip():
                return message
    return None
