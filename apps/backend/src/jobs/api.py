"""任務服務的內部 API：把 Lambda 直接呼叫的請求交給任務規則，再把結果整理成固定格式的回傳值

這個模組只決定「請求長什麼樣子、結果與規則失敗怎麼回報」，不含任務規則（逾期收斂、判斷能不能打包都交給 jobs.service），
也不直接碰 S3（不匯入 jobs.repository 與 storage）。回傳值一律是能直接序列化成 JSON 的 dict：

- 請求 {"op": "get_packageable", "job_id": <非空字串>}：套用打包前的規則，成功回 {"ok": True, "job": <任務文件>}
  任務文件是逾期收斂之後保存的內容，原樣回傳，不挑欄位
- 請求 {"op": "create", "job_id": <小寫 UUID>, "blog_url": <非空字串>, "parser": "ai" 或 "regular"}：建立提交的任務，
  任務已存在就依重送規則回傳下一步，成功回 {"ok": True, "created": <布林>, "next": <下一步>, "job": <任務文件>}
  parser 只接受小寫的 "ai" 與 "regular"，其他值（包括 "Regular"）都是無法辨識的請求
- 請求 {"op": "confirm_dispatch", "job_id": <小寫 UUID>} 與 {"op": "reject_dispatch", "job_id": <小寫 UUID>}：記錄派送的結果，
  成功回 {"ok": True, "next": <下一步>, "job": <任務文件>}
  下一步（next）是 dispatch（派送背景 worker）、accepted（已受理，不派送）或 failed（回已保存的失敗）三種之一，
  回應都不帶 ETag：條件寫入都在任務服務裡做完，呼叫端不必處理
- 請求 {"op": "claim", "job_id": <小寫 UUID>, "claim_token": <小寫 UUID>, "request_id": <非空字串>,
  "parser": "ai" 或 "regular"}：讓 worker 認領任務，同一個任務只能認領一次，成功回 {"ok": True, "job": <認領之後或已保存的任務文件>}
- 請求 {"op": "complete", "job_id": <小寫 UUID>, "claim_token": <小寫 UUID>, "result": <JSON 物件>} 與
  {"op": "fail", "job_id": <小寫 UUID>, "claim_token": <小寫 UUID>, ...}：worker 寫回已完成或已失敗的結果，
  成功回 {"ok": True, "job": <寫入之後的任務文件>}；fail 的 result（JSON 物件）與 timed_out（必須是 true，
  表示 worker 的解析期限已到，由任務服務寫入逾時結果）剛好要帶其中一個
- 請求 {"op": "save_extraction_log", "job_id": <小寫 UUID>, "claim_token": <小寫 UUID>, "logs": <JSON 陣列>}：
  替認領任務的擷取 worker 保存擷取 log，成功回 {"ok": True}（沒有任務文件，也不改任務文件）；
  任務不存在回 not_found，不是這個認領代號認領回 claim_mismatch；只看認領代號，不看任務狀態與期限
- 規則失敗（任務不存在、任務還不能打包、任務資料格式錯誤、寫入一直被搶先、請求與已保存的任務不符、
  任務已經結束、任務已被認領、不是這個認領代號認領、任務已逾期）：
  回 {"ok": False, "error": {"code": ..., "message": ..., "retryable": ...}}；
  任務還不能打包（not_ready）另外帶 status 與 is_ai 兩個欄位，請求與已保存的任務不符（conflict）另外帶 field 欄位，
  任務已經結束（not_processing）另外帶 status 欄位（已保存的狀態，不是字串時為 null）
- 無法辨識的請求：回 bad_request，不讀寫 S3；請求裡多出的欄位忽略。有這幾種：
  - 不是物件、沒有 op，或不認得的 op
  - get_packageable 的 job_id 缺少或不是非空字串。它的 job_id 來自使用者，不是小寫 UUID 時照舊回 not_found
  - 寫入操作（get_packageable 以外的七個）的 job_id 缺少或不是小寫 UUID。寫入操作的任務都是以小寫 UUID 建立的，
    其他寫法不會有任務，而任務 ID 會放進 S3 的路徑，所以在讀寫 S3 之前就拒絕
  - 寫入操作缺少它需要的其他欄位，或欄位格式不對
  欄位的格式檢查都在這個模組，jobs.service 假設收到的值已經檢查過

complete 與 fail 通常以非同步呼叫送來，呼叫端收不到回傳值，所以這兩個操作的結果都要在日誌查得到，
以 helper.log_event 印出的紀錄都是一行 JSON，不受 DEBUG_MODE 控制：

- 沒有成功（回了錯誤代號，包括 bad_request）：
  {"event": "job_result_ignored", "op": <op>, "job_id": <job_id>, "reason": <錯誤代號>}。
  reason 是 not_processing 時另外帶 "status"（已保存的任務狀態，不是字串時為 null），其他 reason 不帶。
  reason 是 not_processing、claim_mismatch、expired 時另外帶 "parser"（已保存任務的 parser，任務沒有 parser 欄位
  或它不是字串時為 null，例如後端 3.0.0 之前由照片函式舊的 create 建立、還沒結束的一般任務），其他 reason 不帶。
  parser 只寫進紀錄，不放進回給呼叫端的回傳值。
  status 為 completed 代表同一個認領代號的結果重複送達，failed 代表結果送到之前，任務已經被狀態查詢或別的寫入
  收斂成失敗（例如拖過期限、被 GET /api/jobs/{job_id} 的輪詢收斂），也就是被丟掉的付費結果。
  沒有這行，worker 的結果為什麼沒寫進去就查不到：非同步呼叫的函式正常結束，Lambda 不會重送。
- 以函式錯誤結束（連續 3 次被搶先的 JobConflictError，或 S3 的 AccessDenied、SlowDown 這類規則以外的例外）：
  {"event": "job_result_failed", "op": <op>, "job_id": <job_id>, "error_type": <例外的類別名稱>}，
  印完再讓同一個例外原樣往外拋，這時不印 job_result_ignored；
  印這一行自己出錯時忽略，往外拋的仍是原本的例外，才看得到真正的原因。模板的 JobServiceEventInvokeConfig 設定非同步事件
  最多再重試 2 次、在佇列最多待 480 秒，重試用完或待太久的事件直接丟棄（沒有失敗時的轉送目的地），
  日誌原本只剩不含任務 ID 的 traceback，所以要在這裡補上任務 ID。
- job_id 兩種紀錄都只在請求的 job_id 是字串時才有（空字串也算字串），最多只寫前 64 個字元：正常的任務 ID 是 36 個字元，
  格式不對的請求帶了很長的文字時，紀錄也不會跟著變長。
- 其他操作（包括 save_extraction_log）的錯誤與例外
  都不印這兩種紀錄。save_extraction_log 的 S3 錯誤不攔截，讓這次呼叫以函式錯誤結束，由呼叫端自己記錄。

觀察被丟掉的付費結果：在 CloudWatch Logs Insights 選任務服務的日誌群組，查
event = "job_result_ignored" and op = "complete" and parser = "ai"
and (reason = "expired" or (reason = "not_processing" and status = "failed"))，
以及 event = "job_result_failed" and op = "complete"，再加上任務服務的 Lambda 指標 Throttles、Errors、AsyncEventsDropped
（重試用完或在佇列待滿 480 秒而被丟棄的事件；待滿 480 秒的 complete 處理的任務已逾期，不會再印 job_result_ignored）。
status 為 completed 的 not_processing 是重複送達，不算。
一般任務的同類紀錄（parser 是 regular；任務文件沒有 parser 欄位時記成 null）不在這個查詢裡，另外看。

complete 與 fail 連續 3 次被搶先時，不轉成 unavailable，讓 JobConflictError 往外拋，這次呼叫以函式錯誤結束，
Lambda 會重試非同步事件。其他例外（例如 S3 的 AccessDenied）也不攔截，讓這次呼叫以函式錯誤結束，
呼叫端與錯誤監控才看得到。
任務服務不知道打包的用語：任務還不能打包時只回報已保存的狀態與任務種類，給使用者看的訊息由打包那一邊決定。
"""

import contextlib
import re
from collections.abc import Callable
from dataclasses import dataclass
from typing import Any

import helper
from data_models import JobServiceErrorCode, JobServiceOperation
from jobs import service
from jobs.errors import (
    ClaimMismatchError,
    JobAlreadyClaimedError,
    JobConflictError,
    JobExpiredError,
    JobNotFoundError,
    JobNotProcessingError,
    JobNotReadyError,
    JobRequestMismatchError,
    MalformedJobError,
    StoredJobRuleError,
)


@dataclass(frozen=True)
class _ErrorDetail:
    """一個錯誤代號固定搭配的訊息與能不能重試"""

    # 回給呼叫端的錯誤訊息
    message: str
    # 呼叫端稍後重送同一個請求，有沒有機會成功
    retryable: bool


@dataclass(frozen=True)
class _RequestAnswer:
    """_answer 的結果：回給呼叫端的回傳值，加上只給 job_result_ignored 紀錄用、不回給呼叫端的資料

    和 jobs.client 的 _InterpretedAnswer 是兩回事：這裡是任務服務算出來的回答，那裡是呼叫端解讀收到的回答。
    """

    # 回給呼叫端的回傳值，能直接序列化成 JSON；這個欄位以外的資料都不會回給呼叫端
    response: dict
    # complete 或 fail 讀到任務之後才失敗（任務已經結束、認領代號不符、任務已逾期）時的例外，其他情況都是 None；
    # job_result_ignored 紀錄只從它取已保存任務的 parser，不放進回傳值
    stored_job_error: StoredJobRuleError | None = None


# 每個錯誤代號固定搭配的訊息與能不能重試，和 spec 的錯誤代號表相同：一個代號只有一種訊息、一種 retryable。
# _error 只收代號，訊息與 retryable 都由這張表決定，呼叫處不會把代號配錯訊息，也不會忘了把 unavailable 標成可以重試
_ERROR_DETAILS: dict[JobServiceErrorCode, _ErrorDetail] = {
    # 找不到指定的任務
    JobServiceErrorCode.NOT_FOUND: _ErrorDetail("任務不存在", retryable=False),
    # 任務還不能打包；這句只說明任務的狀況，給使用者看的打包訊息由打包服務決定
    JobServiceErrorCode.NOT_READY: _ErrorDetail("任務尚未完成或已失敗，不能打包", retryable=False),
    # 任務資料格式錯誤：任務的欄位（例如 expires_at）無法判斷是否逾期，或保存的任務狀態不認得
    JobServiceErrorCode.MALFORMED: _ErrorDetail("任務資料格式錯誤", retryable=False),
    # 條件寫入（建立、確認派送、拒絕派送、認領）一直被別人搶先：稍後重試有機會成功，是唯一可以重試的代號。
    # complete 與 fail 連續被搶先時不回這個代號，改成讓呼叫以函式錯誤結束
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

# create 與 claim 接受的 parser 值：AI 任務與一般任務；其他值（包含大小寫不同、不是字串）一律當成無法辨識的請求
_ACCEPTED_PARSERS = ("ai", "regular")

# get_packageable 要轉成錯誤代號的規則例外：任務不存在、任務還不能打包、任務資料格式錯誤。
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

# complete 與 fail 要轉成錯誤代號的規則例外：任務不存在、任務已經結束、不是這個認領代號認領、
# 任務資料格式錯誤、任務已逾期。
# 刻意沒有 JobConflictError：連續 3 次被搶先時，讓它往外拋，這次呼叫以函式錯誤結束，Lambda 才會重試非同步事件
_RESULT_ERRORS = (
    JobNotFoundError,
    JobNotProcessingError,
    ClaimMismatchError,
    MalformedJobError,
    JobExpiredError,
)

# save_extraction_log 要轉成錯誤代號的規則例外：任務不存在、不是這個認領代號認領。
# 不看任務狀態與期限，所以沒有 JobNotProcessingError、JobExpiredError；也不寫任務文件，所以沒有 JobConflictError
_SAVE_EXTRACTION_LOG_ERRORS = (JobNotFoundError, ClaimMismatchError)

# 寫回結果的兩個操作：它們沒有成功時，要印 job_result_ignored 紀錄
_RESULT_OPERATIONS = (JobServiceOperation.COMPLETE, JobServiceOperation.FAIL)

# complete 或 fail 沒有成功（回了錯誤代號）時，印出的那行紀錄的 event 欄位值，可用 CloudWatch Logs Insights 以它篩選
_IGNORED_RESULT_EVENT = "job_result_ignored"

# complete 或 fail 以函式錯誤結束（例外往外拋）時，印出的那行紀錄的 event 欄位值，可用 CloudWatch Logs Insights 以它篩選
_FAILED_RESULT_EVENT = "job_result_failed"

# 兩種紀錄的 job_id 最多寫幾個字元：正常的任務 ID 是 36 個字元，取 64 看得出「比正常的長」，又不會讓一行變得很長
_MAX_LOGGED_JOB_ID_CHARS = 64


def _is_non_empty_string(value: Any) -> bool:
    """判斷一個值是不是非空字串：get_packageable 的任務 ID、文章網址與 request id 只接受這種值

    數字、布林、清單、None 與空字串都不行。寫入操作的任務 ID 更嚴格，要用 _is_lowercase_uuid 檢查。

    Args:
        value (Any): 請求裡的欄位值

    Returns:
        bool: 是非空字串時為 True
    """
    return isinstance(value, str) and value != ""


def _is_lowercase_uuid(value: Any) -> bool:
    """判斷一個值是不是小寫 UUID：寫入操作的任務 ID 與認領代號只接受這種值

    只有字串才可能是；大寫字母、缺少或多出連字號、前後多一個空白或換行的字串都不是。

    Args:
        value (Any): 請求裡的任務 ID 或認領代號

    Returns:
        bool: 是小寫 UUID 時為 True
    """
    return isinstance(value, str) and _LOWERCASE_UUID.fullmatch(value) is not None


def _is_accepted_parser(value: Any) -> bool:
    """判斷一個值是不是 create 與 claim 接受的 parser：只有小寫的 "ai" 與 "regular"

    不是字串（None、數字、布林、清單、字典）、大小寫不同（"Regular"）、前後多一個空白的字串都不是。

    Args:
        value (Any): 請求裡的 parser 欄位值

    Returns:
        bool: 是 "ai" 或 "regular" 時為 True
    """
    return isinstance(value, str) and value in _ACCEPTED_PARSERS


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
    有的操作不想把某種例外轉成錯誤代號（例如 complete 與 fail 讓連續被搶先的 JobConflictError 往外拋），
    只要不把那種例外放進自己要接的清單（見 _RESULT_ERRORS），它就不會走到這裡。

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
        case ClaimMismatchError():
            return _error(JobServiceErrorCode.CLAIM_MISMATCH)
        case JobExpiredError():
            # 逾時結果已經寫入成功，任務已收斂成失敗
            return _error(JobServiceErrorCode.EXPIRED)
        case MalformedJobError():
            helper.debug_print(f"任務 {job_id} 的資料格式錯誤: {error}")
            return _error(JobServiceErrorCode.MALFORMED)
        case _:
            raise error


def _result_rule_error(job_id: str, error: Exception) -> _RequestAnswer:
    """complete 與 fail 共用：把任務規則的例外對應成錯誤回傳值，讀到任務之後才失敗的例外另外留給紀錄用

    回傳值本身和 _rule_error 完全相同，不帶 parser。已保存任務的 parser 只有 StoredJobRuleError 的三種例外才有，
    其他例外（任務不存在、任務資料格式錯誤）沒有，紀錄也不會帶。

    Args:
        job_id (str): 任務 ID，只用來寫 debug log
        error (Exception): 呼叫任務規則時接到的例外，必須是 _RESULT_ERRORS 其中一種

    Returns:
        _RequestAnswer: response 是對應的錯誤回傳值；stored_job_error 是讀到任務之後才失敗的例外，其他例外時為 None

    Raises:
        Exception: _rule_error 不認得的例外原樣再拋出
    """
    response = _rule_error(job_id, error)
    return _RequestAnswer(response, stored_job_error=error if isinstance(error, StoredJobRuleError) else None)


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

    欄位不合格（blog_url 不是非空字串、parser 不是 "ai" 或 "regular"）一律回 bad_request，不讀寫 S3。
    這裡不檢查 blog_url 是不是 Naver 文章網址，網址規則由提交入口負責。

    Args:
        job_id (str): 任務 ID，已確認是小寫 UUID
        event (dict): 完整的請求事件，從裡面取 blog_url 與 parser

    Returns:
        dict: 成功時是 {"ok": True, "created": ..., "next": ..., "job": ...}，欄位不合格或規則失敗時是錯誤回傳值
    """
    blog_url = event.get("blog_url")
    parser = event.get("parser")
    if not (_is_non_empty_string(blog_url) and _is_accepted_parser(parser)):
        return _error(JobServiceErrorCode.BAD_REQUEST)

    try:
        result = service.create_submission(job_id, blog_url, parser)
    except _CREATE_ERRORS as error:
        return _rule_error(job_id, error)

    return {"ok": True, "created": result.created, "next": result.next, "job": result.job}


def _record_dispatch(job_id: str, record: Callable[[str], service.DispatchResult]) -> dict:
    """處理 confirm_dispatch 與 reject_dispatch：交給任務規則記錄派送的結果，並把規則失敗對應成錯誤代號

    Args:
        job_id (str): 任務 ID，已確認是小寫 UUID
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

    欄位不合格（claim_token 不是小寫 UUID、request_id 不是非空字串、parser 不是 "ai" 或 "regular"）一律回 bad_request，
    不讀寫 S3。

    Args:
        job_id (str): 任務 ID，已確認是小寫 UUID
        event (dict): 完整的請求事件，從裡面取 claim_token、request_id 與 parser

    Returns:
        dict: 成功時是 {"ok": True, "job": ...}，欄位不合格或規則失敗時是錯誤回傳值
    """
    claim_token = event.get("claim_token")
    request_id = event.get("request_id")
    parser = event.get("parser")
    if not (_is_lowercase_uuid(claim_token) and _is_non_empty_string(request_id) and _is_accepted_parser(parser)):
        return _error(JobServiceErrorCode.BAD_REQUEST)

    try:
        job = service.claim(job_id, claim_token, request_id, parser)
    except _CLAIM_ERRORS as error:
        return _rule_error(job_id, error)

    return {"ok": True, "job": job}


def _complete(job_id: str, event: dict) -> _RequestAnswer:
    """處理 complete：先檢查欄位格式，再交給任務規則寫入已完成的結果

    欄位不合格（claim_token 不是小寫 UUID、result 不是 JSON 物件）一律回 bad_request，不讀寫 S3。
    請求裡多帶的欄位（包括 timed_out）忽略。

    Args:
        job_id (str): 任務 ID，已確認是小寫 UUID
        event (dict): 完整的請求事件，從裡面取 claim_token 與 result

    Returns:
        _RequestAnswer: response 成功時是 {"ok": True, "job": ...}，欄位不合格或規則失敗時是錯誤回傳值；
            stored_job_error 見 _result_rule_error
    """
    claim_token = event.get("claim_token")
    result = event.get("result")
    if not (_is_lowercase_uuid(claim_token) and isinstance(result, dict)):
        return _RequestAnswer(_error(JobServiceErrorCode.BAD_REQUEST))

    try:
        job = service.complete_claimed(job_id, claim_token, result)
    except _RESULT_ERRORS as error:
        return _result_rule_error(job_id, error)

    return _RequestAnswer({"ok": True, "job": job})


def _fail(job_id: str, event: dict) -> _RequestAnswer:
    """處理 fail：先檢查欄位格式，再交給任務規則寫入已失敗的結果，或 worker 回報解析到期的逾時結果

    欄位不合格一律回 bad_request，不讀寫 S3：claim_token 不是小寫 UUID；result 與 timed_out 沒有剛好帶一個
    （兩個都有、兩個都沒有）；有帶 result 但它不是 JSON 物件（包含 null）；有帶 timed_out 但它不是剛好的 true
    （false、1、"true" 都不行）。

    Args:
        job_id (str): 任務 ID，已確認是小寫 UUID
        event (dict): 完整的請求事件，從裡面取 claim_token、result 與 timed_out

    Returns:
        _RequestAnswer: response 成功時是 {"ok": True, "job": ...}，欄位不合格或規則失敗時是錯誤回傳值；
            stored_job_error 見 _result_rule_error
    """
    claim_token = event.get("claim_token")
    has_result = "result" in event
    has_timed_out = "timed_out" in event
    result = event.get("result")
    timed_out = event.get("timed_out")
    if not _is_lowercase_uuid(claim_token) or has_result == has_timed_out:
        return _RequestAnswer(_error(JobServiceErrorCode.BAD_REQUEST))
    if has_result and not isinstance(result, dict):
        return _RequestAnswer(_error(JobServiceErrorCode.BAD_REQUEST))
    if has_timed_out and timed_out is not True:
        return _RequestAnswer(_error(JobServiceErrorCode.BAD_REQUEST))

    try:
        if has_result:
            job = service.fail_claimed(job_id, claim_token, result=result)
        else:
            job = service.fail_claimed(job_id, claim_token, timed_out=True)
    except _RESULT_ERRORS as error:
        return _result_rule_error(job_id, error)

    return _RequestAnswer({"ok": True, "job": job})


def _save_extraction_log(job_id: str, event: dict) -> dict:
    """處理 save_extraction_log：先檢查欄位格式，再交給任務規則替認領任務的 worker 保存擷取 log

    欄位不合格（claim_token 不是小寫 UUID、logs 不是 JSON 陣列）一律回 bad_request，不讀寫 S3。
    logs 的每個元素原樣保存，不檢查內容。成功只回 {"ok": True}，不帶任務文件，因為這個操作不改任務文件。
    這個操作的錯誤不印 job_result_ignored、job_result_failed：那兩種紀錄只屬於 complete 與 fail。

    Args:
        job_id (str): 任務 ID，已確認是小寫 UUID
        event (dict): 完整的請求事件，從裡面取 claim_token 與 logs

    Returns:
        dict: 成功時是 {"ok": True}，欄位不合格或規則失敗時是錯誤回傳值
    """
    claim_token = event.get("claim_token")
    logs = event.get("logs")
    if not (_is_lowercase_uuid(claim_token) and isinstance(logs, list)):
        return _error(JobServiceErrorCode.BAD_REQUEST)

    try:
        service.save_extraction_log_claimed(job_id, claim_token, logs)
    except _SAVE_EXTRACTION_LOG_ERRORS as error:
        return _rule_error(job_id, error)

    return {"ok": True}


def _result_log_entry(event: Any, event_name: str) -> dict[str, Any] | None:
    """組出 complete 或 fail 的日誌紀錄開頭：event、op，以及請求的 job_id 是字串時才有的 job_id

    job_result_ignored 與 job_result_failed 共用這個判斷：事件是物件，op 是字串 complete 或 fail 才組，
    其他操作（包括事件不是物件、沒有 op）回 None，呼叫端就不印。job_id 是字串時才放進去（空字串也算字串），
    最多放前 _MAX_LOGGED_JOB_ID_CHARS 個字元；其他型別的 job_id 不放，不轉成字串。

    Args:
        event (Any): 交給 handle_request 的事件，可能是任何 JSON 值
        event_name (str): 紀錄的 event 欄位值

    Returns:
        dict[str, Any] | None: 紀錄的開頭，呼叫端再加上自己的欄位；不是 complete 或 fail 的事件為 None
    """
    if not isinstance(event, dict):
        return None
    op = event.get("op")
    if not isinstance(op, str) or op not in _RESULT_OPERATIONS:
        return None

    entry: dict[str, Any] = {"event": event_name, "op": op}
    job_id = event.get("job_id")
    if isinstance(job_id, str):
        entry["job_id"] = job_id[:_MAX_LOGGED_JOB_ID_CHARS]
    return entry


def _log_ignored_result(event: Any, answer: _RequestAnswer):
    """complete 或 fail 沒有成功時，印出一行 job_result_ignored 紀錄，讓看不到回應的呼叫端也查得到原因

    只看請求本身與 _answer 的結果，不重新判斷規則：事件是物件、op 是字串 complete 或 fail，
    而且回傳值是錯誤（ok 為 False）就印，reason 是回傳值的錯誤代號，所以規則失敗與 bad_request 都走這裡。
    其他操作的錯誤不印。
    reason 是 not_processing 時另外帶 status，值原樣取回傳值 error 裡的 status（已保存的狀態，不是字串時為 None；
    回傳值萬一沒有 status 也是 None，不能因為印紀錄出錯而蓋掉回答），其他 reason 不帶 status。
    answer.stored_job_error 有例外時（reason 是 not_processing、claim_mismatch、expired）另外帶 parser，值是例外的 parser
    （已保存任務的 parser，任務沒有 parser 欄位或它不是字串時為 None，印出來是 null），其他 reason 不帶 parser。
    parser 不在回傳值裡，回傳值不受影響。
    欄位順序：event、op、job_id（字串才有）、reason、status（只有 not_processing 才有）、
    parser（上面三種 reason 才有）。

    Args:
        event (Any): 交給 handle_request 的事件，可能是任何 JSON 值
        answer (_RequestAnswer): _answer 算出來的結果，含回傳值與只給紀錄用的例外
    """
    response = answer.response
    if response.get("ok") is not False:
        return
    entry = _result_log_entry(event, _IGNORED_RESULT_EVENT)
    if entry is None:
        return

    error = response["error"]
    entry["reason"] = error["code"]
    if error["code"] == JobServiceErrorCode.NOT_PROCESSING:
        entry["status"] = error.get("status")
    if answer.stored_job_error is not None:
        entry["parser"] = answer.stored_job_error.parser
    helper.log_event(entry)


def _log_failed_result(event: Any, error: Exception):
    """complete 或 fail 要以函式錯誤結束時，在例外往外拋之前印出一行 job_result_failed 紀錄

    非同步呼叫失敗時，Lambda 會重試，重試用完後事件直接丟棄；日誌原本只剩不含任務 ID 的 traceback，
    所以在這裡把任務 ID 與例外的類別名稱留下來。只有 complete 與 fail 才印，其他操作的例外不印。
    欄位順序：event、op、job_id（字串才有）、error_type。原本的例外由呼叫端重新拋出，印紀錄自己的錯誤也由呼叫端忽略。

    Args:
        event (Any): 交給 handle_request 的事件，可能是任何 JSON 值
        error (Exception): 要往外拋的例外；只記類別名稱，不記訊息
    """
    entry = _result_log_entry(event, _FAILED_RESULT_EVENT)
    if entry is None:
        return

    entry["error_type"] = type(error).__name__
    helper.log_event(entry)


def _answer(event: Any) -> _RequestAnswer:
    """辨識請求並交給對應的任務規則，算出回傳值（不含 job_result_ignored 紀錄，那一行由 handle_request 印）

    先確認請求本身可以辨識：事件必須是物件，op 必須是 JobServiceOperation 的其中一個值，job_id 必須是這個操作接受的格式
    （get_packageable 是非空字串，其他操作都是小寫 UUID）。之後新增的寫入操作也經過這裡，不必各自記得檢查 job_id。
    任何一項不成立都回 bad_request，這時還沒呼叫任務規則，所以不會讀寫 S3。
    各個操作還要檢查自己的欄位，不合格同樣回 bad_request。請求裡多出的欄位忽略。

    Args:
        event (Any): Lambda 直接呼叫帶來的事件，可能是任何 JSON 值

    Returns:
        _RequestAnswer: response 是成功結果、規則失敗的錯誤回傳值，或 bad_request 的錯誤回傳值；
            stored_job_error 只有 complete 與 fail 失敗時才可能有值，見 _result_rule_error
    """
    if not isinstance(event, dict):
        return _RequestAnswer(_error(JobServiceErrorCode.BAD_REQUEST))

    # op 可能是任何 JSON 值：沒帶、None、數字、布林、清單、字典，或不認得的字串（大小寫不同也算），
    # 轉成 JobServiceOperation 時都會拋出 ValueError，一律回 bad_request，不會落到任何任務規則
    try:
        op = JobServiceOperation(event.get("op"))
    except ValueError:
        return _RequestAnswer(_error(JobServiceErrorCode.BAD_REQUEST))

    job_id = event.get("job_id")
    # get_packageable 的任務 ID 來自使用者，格式不對時照舊由任務規則回 not_found；其他操作的任務 ID 都是程式產生的小寫 UUID
    is_accepted_job_id = _is_non_empty_string if op == JobServiceOperation.GET_PACKAGEABLE else _is_lowercase_uuid
    if not is_accepted_job_id(job_id):
        return _RequestAnswer(_error(JobServiceErrorCode.BAD_REQUEST))

    match op:
        case JobServiceOperation.GET_PACKAGEABLE:
            return _RequestAnswer(_get_packageable(job_id))
        case JobServiceOperation.CREATE:
            return _RequestAnswer(_create(job_id, event))
        case JobServiceOperation.CONFIRM_DISPATCH:
            return _RequestAnswer(_record_dispatch(job_id, service.confirm_dispatch))
        case JobServiceOperation.REJECT_DISPATCH:
            return _RequestAnswer(_record_dispatch(job_id, service.reject_dispatch))
        case JobServiceOperation.CLAIM:
            return _RequestAnswer(_claim(job_id, event))
        case JobServiceOperation.COMPLETE:
            return _complete(job_id, event)
        case JobServiceOperation.FAIL:
            return _fail(job_id, event)
        case JobServiceOperation.SAVE_EXTRACTION_LOG:
            return _RequestAnswer(_save_extraction_log(job_id, event))
        case _:
            # 列舉裡的操作目前都已接上。保留這個預設分支，是為了之後列舉多了成員、卻忘了在這裡接上時，
            # 一律當成無法辨識的請求（不讀寫 S3），不會讓函式直接回傳 None
            return _RequestAnswer(_error(JobServiceErrorCode.BAD_REQUEST))


def handle_request(event: Any, context) -> dict:
    """處理任務服務收到的內部請求，回傳固定格式的結果；complete 或 fail 沒有成功或以函式錯誤結束時，另外印一行紀錄

    操作有 get_packageable、create、confirm_dispatch、reject_dispatch、claim、complete、fail、save_extraction_log，
    怎麼辨識請求、各個操作怎麼檢查欄位與回報規則失敗，見 _answer 與各操作的處理函式。
    - complete 或 fail 回了錯誤代號（包括 bad_request）：印一行 job_result_ignored（見 _log_ignored_result）
    - complete 或 fail 有例外要往外拋（連續被搶先的 JobConflictError，或 S3 的 AccessDenied 這類規則以外的例外）：
      先印一行 job_result_failed（見 _log_failed_result；印不出來就算了），再用原本的例外往外拋；這時不印 job_result_ignored
    - 其他操作（包括 save_extraction_log）的錯誤與例外都不印這兩種紀錄；例外原樣往外拋

    Args:
        event (Any): Lambda 直接呼叫帶來的事件，可能是任何 JSON 值
        context: Lambda context；任務服務不使用它，保留是為了和其他入口的內部 API 介面一致

    Returns:
        dict: 成功結果、規則失敗的錯誤回傳值，或 bad_request 的錯誤回傳值
    """
    try:
        answer = _answer(event)
    except Exception as error:
        # 印紀錄自己出錯時忽略：往外拋的要是原本的例外（例如 S3 的 AccessDenied），日誌才看得到真正的原因
        with contextlib.suppress(Exception):
            _log_failed_result(event, error)
        raise
    _log_ignored_result(event, answer)
    return answer.response
