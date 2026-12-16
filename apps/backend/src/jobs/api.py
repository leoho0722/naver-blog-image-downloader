"""任務服務的內部 API：把 Lambda 直接呼叫的請求交給任務規則，再把結果整理成固定格式的回傳值

這個模組只決定「請求長什麼樣子、結果與規則失敗怎麼回報」，不含任務規則（逾期收斂、判斷能不能打包都交給 jobs.service），
也不直接碰 S3（不匯入 jobs.repository 與 storage）。回傳值一律是能直接序列化成 JSON 的 dict：

- 請求 {"op": "get", "job_id": ...}：套用狀態查詢的規則，成功回 {"ok": True, "job": <任務文件>}
- 請求 {"op": "get_packageable", "job_id": ...}：套用打包前的規則，成功回 {"ok": True, "job": <任務文件>}
  任務文件是逾期收斂之後保存的內容，原樣回傳，不挑欄位
- 規則失敗（任務不存在、任務還不能打包、AI 欄位格式錯誤、逾期收斂一直被搶先）：
  回 {"ok": False, "error": {"code": ..., "message": ..., "retryable": ...}}；
  任務還不能打包（not_ready）另外帶 status 與 is_ai 兩個欄位
- 無法辨識的請求（不是物件、沒有 op、不認得的 op、缺少 job_id 或它不是非空字串）：回 bad_request，不讀寫 S3

其他例外（例如 S3 的 AccessDenied）不攔截，讓這次呼叫以函式錯誤結束，呼叫端與錯誤監控才看得到。
任務服務不知道打包的用語：任務還不能打包時只回報已保存的狀態與任務種類，給使用者看的訊息由打包那一邊決定。
"""

from dataclasses import dataclass
from typing import Any

import helper
from data_models import JobServiceErrorCode, JobServiceOperation
from jobs import service
from jobs.errors import JobConflictError, JobNotFoundError, JobNotReadyError, MalformedJobError


@dataclass(frozen=True)
class _ErrorDetail:
    """一個錯誤代號固定搭配的訊息與能不能重試"""

    # 回給呼叫端的錯誤訊息
    message: str
    # 呼叫端稍後重送同一個請求，有沒有機會成功
    retryable: bool


# 每個錯誤代號固定搭配的訊息與能不能重試，和 spec 的錯誤代號表相同：一個代號只有一種訊息、一種 retryable。
# _error 只收代號，訊息與 retryable 都由這張表決定，呼叫處不會把代號配錯訊息，也不會忘了把 unavailable 標成可以重試
_ERROR_DETAILS: dict[JobServiceErrorCode, _ErrorDetail] = {
    # 找不到指定的任務
    JobServiceErrorCode.NOT_FOUND: _ErrorDetail("任務不存在", retryable=False),
    # 任務還不能打包；這句只說明任務的狀況，給使用者看的打包訊息由打包服務決定
    JobServiceErrorCode.NOT_READY: _ErrorDetail("任務尚未完成或已失敗，不能打包", retryable=False),
    # 任務的 AI 欄位格式錯誤，無法判斷是否逾期
    JobServiceErrorCode.MALFORMED: _ErrorDetail("任務資料格式錯誤", retryable=False),
    # 逾期收斂的寫入一直被別人搶先：稍後重試有機會成功，是唯一可以重試的代號
    JobServiceErrorCode.UNAVAILABLE: _ErrorDetail("任務狀態更新發生競爭，請稍後重試。", retryable=True),
    # 內部請求無法辨識；這是內部錯誤，不是給使用者看的訊息
    JobServiceErrorCode.BAD_REQUEST: _ErrorDetail("無法辨識的任務服務請求", retryable=False),
    # 提交的內容（parser 或網址）和已保存的任務不一樣，不能覆蓋或重送
    JobServiceErrorCode.CONFLICT: _ErrorDetail("請求與已保存的任務不符", retryable=False),
    # 任務已經結束（已完成或已失敗），不能再認領或寫入結果
    JobServiceErrorCode.NOT_PROCESSING: _ErrorDetail("任務已經結束", retryable=False),
    # 任務已被其他 worker 認領，同一個任務只能認領一次
    JobServiceErrorCode.ALREADY_CLAIMED: _ErrorDetail("任務已被其他 worker 認領", retryable=False),
    # 寫回結果的 worker 不是認領這個任務的那一個，所以不能寫回
    JobServiceErrorCode.CLAIM_MISMATCH: _ErrorDetail("任務不是由這個認領代號認領", retryable=False),
    # 任務已超過期限，已收斂成逾時失敗
    JobServiceErrorCode.EXPIRED: _ErrorDetail("任務已逾期", retryable=False),
}


def _is_non_empty_string(value: Any) -> bool:
    """判斷一個值是不是非空字串：任務 ID 只接受這種值，數字、布林、清單、None 與空字串都不行

    Args:
        value (Any): 請求裡的任務 ID

    Returns:
        bool: 是非空字串時為 True
    """
    return isinstance(value, str) and value != ""


def _error(code: JobServiceErrorCode, **extra: Any) -> dict:
    """組出規則失敗的回傳值：訊息與 retryable 依錯誤代號查 _ERROR_DETAILS，呼叫處只決定代號與額外欄位

    額外欄位（例如 not_ready 的 status 與 is_ai）放在 error 裡面。

    Args:
        code (JobServiceErrorCode): 錯誤代號；它是 StrEnum，序列化成 JSON 時就是代號字串本身
        **extra (Any): 這個錯誤代號才有的額外欄位，會放進 error

    Returns:
        dict: {"ok": False, "error": {"code": ..., "message": ..., "retryable": ..., <額外欄位>}}
    """
    detail = _ERROR_DETAILS[code]
    return {"ok": False, "error": {"code": code, "message": detail.message, "retryable": detail.retryable, **extra}}


def _get(job_id: str) -> dict:
    """處理 get：交給任務規則取得任務文件，並把規則失敗對應成錯誤代號

    Args:
        job_id (str): 任務 ID，已確認是非空字串

    Returns:
        dict: 成功時是 {"ok": True, "job": ...}，規則失敗時是錯誤回傳值
    """
    try:
        job = service.get(job_id)
    except JobNotFoundError:
        return _error(JobServiceErrorCode.NOT_FOUND)
    except JobConflictError:
        # 逾期收斂的條件寫入連續被搶先，最後一次重讀仍然逾期：請呼叫端稍後再查
        return _error(JobServiceErrorCode.UNAVAILABLE)
    except MalformedJobError as error:
        helper.debug_print(f"任務 {job_id} 的 AI 欄位格式錯誤: {error}")
        return _error(JobServiceErrorCode.MALFORMED)

    return {"ok": True, "job": job}


def _get_packageable(job_id: str) -> dict:
    """處理 get_packageable：交給任務規則取得可以打包的任務文件，並把規則失敗對應成錯誤代號

    不攔 JobConflictError：get_packageable 的規則在收斂一直被搶先時，已經改成重讀並拋出 JobNotReadyError，
    所以這個操作不會有 unavailable。

    Args:
        job_id (str): 任務 ID，已確認是非空字串

    Returns:
        dict: 成功時是 {"ok": True, "job": ...}，規則失敗時是錯誤回傳值
    """
    try:
        job = service.get_packageable(job_id)
    except JobNotFoundError:
        return _error(JobServiceErrorCode.NOT_FOUND)
    except JobNotReadyError as error:
        # 只帶已保存的狀態與任務種類；狀態不是字串（任務文件被寫壞）時回 None，不轉成字串
        status = error.status if isinstance(error.status, str) else None
        return _error(JobServiceErrorCode.NOT_READY, status=status, is_ai=bool(error.is_ai))
    except MalformedJobError as error:
        helper.debug_print(f"任務 {job_id} 的 AI 欄位格式錯誤: {error}")
        return _error(JobServiceErrorCode.MALFORMED)

    return {"ok": True, "job": job}


def handle_request(event: Any, context) -> dict:
    """處理任務服務收到的內部請求，回傳固定格式的結果

    先確認請求本身可以辨識：事件必須是物件、job_id 必須是非空字串，而且 op 必須是 JobServiceOperation 的其中一個值。
    任何一項不成立都回 bad_request，這時還沒呼叫任務規則，所以不會讀寫 S3。
    op 是列舉裡已經定義、但還沒接上的操作（目前是新加的寫入操作）時，也回 bad_request，同樣不讀寫 S3。

    Args:
        event (Any): Lambda 直接呼叫帶來的事件，可能是任何 JSON 值
        context: Lambda context；任務服務不使用它，保留是為了和其他入口的內部 API 介面一致

    Returns:
        dict: 成功結果、規則失敗的錯誤回傳值，或 bad_request 的錯誤回傳值
    """
    if not isinstance(event, dict):
        return _error(JobServiceErrorCode.BAD_REQUEST)

    job_id = event.get("job_id")
    if not _is_non_empty_string(job_id):
        return _error(JobServiceErrorCode.BAD_REQUEST)

    # op 可能是任何 JSON 值：沒帶、None、數字、布林、清單、字典，或不認得的字串（大小寫不同也算），
    # 轉成 JobServiceOperation 時都會拋出 ValueError，一律回 bad_request，不會落到任何任務規則
    try:
        op = JobServiceOperation(event.get("op"))
    except ValueError:
        return _error(JobServiceErrorCode.BAD_REQUEST)

    match op:
        case JobServiceOperation.GET:
            return _get(job_id)
        case JobServiceOperation.GET_PACKAGEABLE:
            return _get_packageable(job_id)
        case _:
            # 新加的寫入操作還沒接上前，一律當成無法辨識的請求，不讀寫 S3。
            # 列舉多了成員後，JobServiceOperation("create") 會成功轉換；沒有這個預設分支時，函式會直接回傳 None
            return _error(JobServiceErrorCode.BAD_REQUEST)
