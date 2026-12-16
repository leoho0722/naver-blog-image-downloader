"""任務服務的內部 API：把 Lambda 直接呼叫的請求交給任務規則，再把結果整理成固定格式的回傳值

這個模組只決定「請求長什麼樣子、結果與規則失敗怎麼回報」，不含任務規則（逾期收斂、判斷能不能打包都交給 jobs.service），
也不直接碰 S3（不匯入 jobs.repository 與 storage）。回傳值一律是能直接序列化成 JSON 的 dict：

- 請求 {"op": "get", "job_id": ...}：套用狀態查詢的規則，成功回 {"ok": True, "job": <任務文件>}
- 請求 {"op": "get_packageable", "job_id": ...}：套用打包前的規則，成功回 {"ok": True, "job": <任務文件>}
  任務文件是逾期收斂之後保存的內容，原樣回傳，不挑欄位
- 請求 {"op": "create", "job_id": <小寫 UUID>, "blog_url": <非空字串>, "parser": "ai"}：建立提交的任務，
  任務已存在就依重送規則回傳下一步，成功回 {"ok": True, "created": <布林>, "next": <下一步>, "job": <任務文件>}
- 請求 {"op": "confirm_dispatch", "job_id": ...} 與 {"op": "reject_dispatch", "job_id": ...}：記錄派送的結果，
  成功回 {"ok": True, "next": <下一步>, "job": <任務文件>}
  下一步（next）是 dispatch（派送背景 worker）、accepted（已受理，不派送）或 failed（回已保存的失敗）三種之一，
  回應都不帶 ETag：條件寫入都在任務服務裡做完，呼叫端不必處理
- 請求 {"op": "claim", "job_id": ..., "claim_token": <小寫 UUID>, "request_id": <非空字串>, "parser": "ai"}：
  讓 worker 認領任務，同一個任務只能認領一次，成功回 {"ok": True, "job": <認領之後或已保存的任務文件>}
- 規則失敗（任務不存在、任務還不能打包、AI 欄位格式錯誤、寫入或逾期收斂一直被搶先、請求與已保存的任務不符、
  任務已經結束、任務已被認領、任務已逾期）：
  回 {"ok": False, "error": {"code": ..., "message": ..., "retryable": ...}}；
  任務還不能打包（not_ready）另外帶 status 與 is_ai 兩個欄位，請求與已保存的任務不符（conflict）另外帶 field 欄位，
  任務已經結束（not_processing）另外帶 status 欄位（已保存的狀態，不是字串時為 null）
- 無法辨識的請求（不是物件、沒有 op、不認得的 op、缺少 job_id 或它不是非空字串，
  或寫入操作缺少它需要的欄位、欄位格式不對）：回 bad_request，不讀寫 S3；請求裡多出的欄位忽略
  欄位的格式檢查都在這個模組，jobs.service 假設收到的值已經檢查過

其他例外（例如 S3 的 AccessDenied）不攔截，讓這次呼叫以函式錯誤結束，呼叫端與錯誤監控才看得到。
任務服務不知道打包的用語：任務還不能打包時只回報已保存的狀態與任務種類，給使用者看的訊息由打包那一邊決定。
"""

import re
from collections.abc import Callable
from dataclasses import dataclass
from typing import Any

import helper
from data_models import JobServiceErrorCode, JobServiceOperation
from jobs import service
from jobs.errors import (
    JobAlreadyClaimedError,
    JobConflictError,
    JobExpiredError,
    JobNotFoundError,
    JobNotProcessingError,
    JobNotReadyError,
    JobRequestMismatchError,
    MalformedJobError,
)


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
    # 任務資料格式錯誤：AI 欄位（例如 expires_at）無法判斷是否逾期，或保存的任務狀態不認得
    JobServiceErrorCode.MALFORMED: _ErrorDetail("任務資料格式錯誤", retryable=False),
    # 條件寫入（逾期收斂、建立、確認派送、拒絕派送）一直被別人搶先：稍後重試有機會成功，是唯一可以重試的代號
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

# 小寫 UUID 的格式：8-4-4-4-12 個小寫十六進位字元，以連字號相隔。
# 要用 fullmatch 整段比對，不能用 match 加結尾的 $：$ 會讓結尾多一個換行的字串通過
_LOWERCASE_UUID = re.compile(r"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}")

# create 目前接受的 parser 值；其他值（包含大小寫不同、不是字串）一律當成無法辨識的請求
_AI_PARSER = "ai"

# get 要轉成錯誤代號的規則例外：任務不存在、逾期收斂一直被搶先、AI 欄位格式錯誤
_GET_ERRORS = (JobNotFoundError, JobConflictError, MalformedJobError)

# get_packageable 要轉成錯誤代號的規則例外：任務不存在、任務還不能打包、AI 欄位格式錯誤。
# 沒有 JobConflictError：get_packageable 的規則在收斂一直被搶先時，
# 已經改成重讀並拋出 JobNotReadyError，不會有 unavailable
_GET_PACKAGEABLE_ERRORS = (JobNotFoundError, JobNotReadyError, MalformedJobError)

# create 要轉成錯誤代號的規則例外：請求與已保存的任務不符、任務資料格式錯誤、寫入一直被搶先
_CREATE_ERRORS = (JobRequestMismatchError, MalformedJobError, JobConflictError)

# confirm_dispatch 與 reject_dispatch 要轉成錯誤代號的規則例外：任務不存在、任務資料格式錯誤、寫入一直被搶先
_DISPATCH_ERRORS = (JobNotFoundError, MalformedJobError, JobConflictError)

# claim 要轉成錯誤代號的規則例外：任務不存在、parser 不符、任務已經結束、任務資料格式錯誤、
# 任務已逾期、任務已被認領、寫入一直被搶先
_CLAIM_ERRORS = (
    JobNotFoundError,
    JobRequestMismatchError,
    JobNotProcessingError,
    MalformedJobError,
    JobExpiredError,
    JobAlreadyClaimedError,
    JobConflictError,
)


def _is_non_empty_string(value: Any) -> bool:
    """判斷一個值是不是非空字串：任務 ID 與文章網址只接受這種值，數字、布林、清單、None 與空字串都不行

    Args:
        value (Any): 請求裡的欄位值

    Returns:
        bool: 是非空字串時為 True
    """
    return isinstance(value, str) and value != ""


def _is_lowercase_uuid(value: Any) -> bool:
    """判斷一個值是不是小寫 UUID：create 的任務 ID 只接受這種值

    只有字串才可能是；大寫字母、缺少或多出連字號、前後多一個空白或換行的字串都不是。

    Args:
        value (Any): 請求裡的任務 ID

    Returns:
        bool: 是小寫 UUID 時為 True
    """
    return isinstance(value, str) and _LOWERCASE_UUID.fullmatch(value) is not None


def _string_or_none(value: Any) -> str | None:
    """已保存的任務狀態只有是字串時才原樣回報；任務文件被寫壞、狀態不是字串時回 None，不轉成字串

    Args:
        value (Any): 例外帶的已保存狀態

    Returns:
        str | None: 是字串時為原值，否則為 None
    """
    return value if isinstance(value, str) else None


def _error(code: JobServiceErrorCode, **extra: Any) -> dict:
    """組出規則失敗的回傳值：訊息與 retryable 依錯誤代號查 _ERROR_DETAILS，呼叫處只決定代號與額外欄位

    額外欄位（例如 not_ready 的 status 與 is_ai、conflict 的 field、not_processing 的 status）放在 error 裡面。

    Args:
        code (JobServiceErrorCode): 錯誤代號；它是 StrEnum，序列化成 JSON 時就是代號字串本身
        **extra (Any): 這個錯誤代號才有的額外欄位，會放進 error

    Returns:
        dict: {"ok": False, "error": {"code": ..., "message": ..., "retryable": ..., <額外欄位>}}
    """
    detail = _ERROR_DETAILS[code]
    return {"ok": False, "error": {"code": code, "message": detail.message, "retryable": detail.retryable, **extra}}


def _rule_error(job_id: str, error: Exception) -> dict:
    """把任務規則的具名例外對應成錯誤回傳值：所有操作共用的唯一對照處

    每個操作只決定自己要接哪幾種例外（見上面以 _ERRORS 結尾的常數），這裡只管「接到的例外對應哪個錯誤代號」。
    之後有的操作不想把某種例外轉成錯誤代號（例如寫回結果的操作讓連續被搶先的例外往外拋），
    只要不把那種例外放進自己要接的清單，它就不會走到這裡。

    Args:
        job_id (str): 任務 ID，只用來寫 debug log
        error (Exception): 呼叫任務規則時接到的例外，必須是這裡認得的其中一種

    Returns:
        dict: 對應的錯誤回傳值

    Raises:
        Exception: 這裡不認得的例外原樣再拋出（代表有操作接了這裡沒有對應的例外）
    """
    match error:
        case JobNotFoundError():
            return _error(JobServiceErrorCode.NOT_FOUND)
        case JobConflictError():
            # 條件寫入連續被搶先：請呼叫端稍後重送同一個請求
            return _error(JobServiceErrorCode.UNAVAILABLE)
        case JobRequestMismatchError(field=field):
            # 帶不符的欄位（parser 或 blog_url），呼叫端據此回報
            return _error(JobServiceErrorCode.CONFLICT, field=field)
        case JobNotReadyError(status=status, is_ai=is_ai):
            # 只帶已保存的狀態與任務種類；狀態不是字串（任務文件被寫壞）時回 None，不轉成字串
            return _error(JobServiceErrorCode.NOT_READY, status=_string_or_none(status), is_ai=bool(is_ai))
        case JobNotProcessingError(status=status):
            # 任務已經結束：帶已保存的狀態，不是字串時回 None，和 not_ready 的做法相同
            return _error(JobServiceErrorCode.NOT_PROCESSING, status=_string_or_none(status))
        case JobAlreadyClaimedError():
            return _error(JobServiceErrorCode.ALREADY_CLAIMED)
        case JobExpiredError():
            # 逾時結果已經寫入成功，任務已收斂成失敗
            return _error(JobServiceErrorCode.EXPIRED)
        case MalformedJobError():
            helper.debug_print(f"任務 {job_id} 的 AI 欄位格式錯誤: {error}")
            return _error(JobServiceErrorCode.MALFORMED)
        case _:
            raise error


def _get(job_id: str) -> dict:
    """處理 get：交給任務規則取得任務文件，並把規則失敗對應成錯誤代號

    Args:
        job_id (str): 任務 ID，已確認是非空字串

    Returns:
        dict: 成功時是 {"ok": True, "job": ...}，規則失敗時是錯誤回傳值
    """
    try:
        job = service.get(job_id)
    except _GET_ERRORS as error:
        return _rule_error(job_id, error)

    return {"ok": True, "job": job}


def _get_packageable(job_id: str) -> dict:
    """處理 get_packageable：交給任務規則取得可以打包的任務文件，並把規則失敗對應成錯誤代號

    不接 JobConflictError（見 _GET_PACKAGEABLE_ERRORS），所以這個操作不會有 unavailable。

    Args:
        job_id (str): 任務 ID，已確認是非空字串

    Returns:
        dict: 成功時是 {"ok": True, "job": ...}，規則失敗時是錯誤回傳值
    """
    try:
        job = service.get_packageable(job_id)
    except _GET_PACKAGEABLE_ERRORS as error:
        return _rule_error(job_id, error)

    return {"ok": True, "job": job}


def _create(job_id: str, event: dict) -> dict:
    """處理 create：先檢查欄位格式，再交給任務規則建立任務或套用重送規則

    欄位不合格（job_id 不是小寫 UUID、blog_url 不是非空字串、parser 不是 "ai"）一律回 bad_request，
    不讀寫 S3。這裡不檢查 blog_url 是不是 Naver 文章網址，網址規則由提交入口負責。

    Args:
        job_id (str): 任務 ID，已確認是非空字串（還沒確認是不是小寫 UUID）
        event (dict): 完整的請求事件，從裡面取 blog_url 與 parser

    Returns:
        dict: 成功時是 {"ok": True, "created": ..., "next": ..., "job": ...}，欄位不合格或規則失敗時是錯誤回傳值
    """
    blog_url = event.get("blog_url")
    parser = event.get("parser")
    if not (_is_lowercase_uuid(job_id) and _is_non_empty_string(blog_url) and parser == _AI_PARSER):
        return _error(JobServiceErrorCode.BAD_REQUEST)

    try:
        result = service.create_submission(job_id, blog_url, parser)
    except _CREATE_ERRORS as error:
        return _rule_error(job_id, error)

    return {"ok": True, "created": result.created, "next": result.next, "job": result.job}


def _record_dispatch(job_id: str, record: Callable[[str], service.DispatchResult]) -> dict:
    """處理 confirm_dispatch 與 reject_dispatch：交給任務規則記錄派送的結果，並把規則失敗對應成錯誤代號

    Args:
        job_id (str): 任務 ID，已確認是非空字串
        record (Callable[[str], service.DispatchResult]): 要呼叫的任務規則，confirm_dispatch 或 reject_dispatch

    Returns:
        dict: 成功時是 {"ok": True, "next": ..., "job": ...}，規則失敗時是錯誤回傳值
    """
    try:
        result = record(job_id)
    except _DISPATCH_ERRORS as error:
        return _rule_error(job_id, error)

    return {"ok": True, "next": result.next, "job": result.job}


def _claim(job_id: str, event: dict) -> dict:
    """處理 claim：先檢查欄位格式，再交給任務規則讓 worker 認領任務

    欄位不合格（claim_token 不是小寫 UUID、request_id 不是非空字串、parser 不是 "ai"）一律回 bad_request，不讀寫 S3。

    Args:
        job_id (str): 任務 ID，已確認是非空字串
        event (dict): 完整的請求事件，從裡面取 claim_token、request_id 與 parser

    Returns:
        dict: 成功時是 {"ok": True, "job": ...}，欄位不合格或規則失敗時是錯誤回傳值
    """
    claim_token = event.get("claim_token")
    request_id = event.get("request_id")
    parser = event.get("parser")
    if not (_is_lowercase_uuid(claim_token) and _is_non_empty_string(request_id) and parser == _AI_PARSER):
        return _error(JobServiceErrorCode.BAD_REQUEST)

    try:
        job = service.claim(job_id, claim_token, request_id, parser)
    except _CLAIM_ERRORS as error:
        return _rule_error(job_id, error)

    return {"ok": True, "job": job}


def handle_request(event: Any, context) -> dict:
    """處理任務服務收到的內部請求，回傳固定格式的結果

    先確認請求本身可以辨識：事件必須是物件、job_id 必須是非空字串，而且 op 必須是 JobServiceOperation 的其中一個值。
    任何一項不成立都回 bad_request，這時還沒呼叫任務規則，所以不會讀寫 S3。
    目前接上的操作有 get、get_packageable、create、confirm_dispatch、reject_dispatch、claim；
    create 還要檢查自己的欄位（job_id 是小寫 UUID、blog_url 是非空字串、parser 是 "ai"），
    claim 也是（claim_token 是小寫 UUID、request_id 是非空字串、parser 是 "ai"），不合格同樣回 bad_request。
    op 是列舉裡已經定義、但還沒接上的操作（目前是 complete、fail）時，也回 bad_request，同樣不讀寫 S3。
    請求裡多出的欄位忽略。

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
        case JobServiceOperation.CREATE:
            return _create(job_id, event)
        case JobServiceOperation.CONFIRM_DISPATCH:
            return _record_dispatch(job_id, service.confirm_dispatch)
        case JobServiceOperation.REJECT_DISPATCH:
            return _record_dispatch(job_id, service.reject_dispatch)
        case JobServiceOperation.CLAIM:
            return _claim(job_id, event)
        case _:
            # 還沒接上的寫入操作（complete、fail）一律當成無法辨識的請求，不讀寫 S3。
            # 列舉多了成員後，JobServiceOperation("complete") 會成功轉換；沒有這個預設分支時，函式會直接回傳 None
            return _error(JobServiceErrorCode.BAD_REQUEST)
