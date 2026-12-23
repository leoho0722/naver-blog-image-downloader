"""任務服務的呼叫端：打包服務與擷取 worker 用它向任務服務讀寫任務，並把任務規則的失敗還原成例外

這個模組會解讀任務服務的結果：呼叫端只想知道「拿到任務文件」或「任務規則失敗」，
不該每個呼叫端都自己拆 {"ok": ...} 這種跨函式的格式。

五個函式，各自的呼叫方式：

- get_packageable（打包服務用）：workers.invoke_sync 同步呼叫，只試一次、不重試，讀取逾時 15 秒
  （比 API Gateway 的 30 秒整合逾時短，理由見 _READ_TIMEOUT_SECONDS）；成功回傳任務服務收斂之後保存的任務文件（dict）
- claim（擷取 worker 用）：同上，認領任務（parser 固定是 "regular"），成功回傳認領之後保存的任務文件
- save_extraction_log（擷取 worker 用）：workers.invoke_sync 同步呼叫，只試一次，連線逾時 1 秒、讀取逾時 3 秒，
  成功沒有回傳值（任務服務回 {"ok": true}，沒有 job）
- complete、fail（擷取 worker 用）：workers.invoke_async_by_name 非同步呼叫（Event），最多試 2 次，
  每次連線與讀取逾時各 1 秒，成功只代表事件已排進佇列，看不到任務服務有沒有寫入，沒有回傳值；
  送出前先檢查請求大小，超過 MAX_ASYNC_REQUEST_BYTES 就不送，拋出 RequestTooLargeError

同步操作的結果分成幾種：

- 成功：回傳任務服務保存的任務文件（dict）；save_extraction_log 沒有任務文件，回傳 None
- 任務規則失敗：還原成 jobs.errors 的例外，和直接呼叫 jobs.service 時一樣
  - get_packageable：not_found 是 JobNotFoundError、not_ready 是帶 status 與 is_ai 的 JobNotReadyError、
    malformed 是 MalformedJobError；其他認得的代號（包括 bad_request 與 unavailable）不是任務規則的失敗，
    而是呼叫端或任務服務出了問題，一律拋出 workers.ServiceInvocationError
  - claim 與 save_extraction_log：
    not_found 是 JobNotFoundError、not_processing 是帶 status 的 JobNotProcessingError、
    already_claimed 是 JobAlreadyClaimedError、expired 是 JobExpiredError、claim_mismatch 是 ClaimMismatchError、
    conflict 是帶 field 的 JobRequestMismatchError、malformed 是 MalformedJobError、unavailable 是 JobConflictError；
    認得、但 jobs.errors 沒有對應例外的代號（目前只有 bad_request）是 UnmappedJobServiceRuleError，帶 code
- 節流（任務服務沒有並行名額）：workers.invoke_sync 拋出 workers.ServiceThrottledError，這裡原樣往外拋
- 呼叫失敗（函式執行失敗、回傳的內容不是 JSON 物件、逾時、連線錯誤、其他 AWS 錯誤）：
  workers.ServiceInvocationError 或 workers.ServiceCallFailure，這裡原樣往外拋
- 回答不能採信：這裡拋出 workers.ServiceInvocationError，不猜測欄位、不默默當成成功
  - 結果的形狀不對：kind 是 malformed_response；認領成功卻沒有整數的 expires_at 也算（擷取 worker 用它計算完成期限）
  - 錯誤代號不認得（不在 data_models.JobServiceErrorCode 裡；not_ready 只有 get_packageable 認得）：kind 是 unknown_error_code
- 函式名稱沒設定：這裡拋出 RuntimeError，而且不呼叫 Lambda

job_service_call 紀錄：每次呼叫任務服務（五個函式都一樣）都以 helper.log_event 印剛好一行，不受 DEBUG_MODE 影響，
事件名稱、欄位名稱與 outcome 的值都和 Go 客戶端的 job_service_call 相同，同一個 CloudWatch Logs Insights 查詢可以換日誌群組直接用：

- 欄位依序是 event、op、job_id（請求的 job_id 是字串才有）、outcome、duration_ms（整數毫秒），
  AWS 錯誤帶有錯誤代碼或 HTTP 狀態碼時，另加 error_code 與 error_http_status（各自有才寫）；
  Lambda 以 202 以外的狀態碼回應非同步呼叫不是 AWS 錯誤，沒有這兩個欄位
- outcome：同步呼叫成功是 ok；非同步呼叫已排進佇列是 queued；任務服務依規則回答失敗時是它的錯誤代號
  （例如 not_found、already_claimed）；呼叫失敗時是 workers.ServiceCallFailure 的 kind；
  回答的形狀不對是 malformed_response，錯誤代號不認得是 unknown_error_code，請求太大沒有送出是 request_too_large
- 紀錄不含請求的 result、logs、blog_url、claim_token，也不含函式名稱、ARN 或例外訊息的文字
- 沒有呼叫 Lambda 的程式錯誤（函式名稱沒設定、fail 的參數誤用）不印；請求太大沒有送出，仍然印一行 request_too_large

這個模組只能匯入 workers、helper、jobs.errors、data_models（操作名稱與錯誤代號的列舉，和任務服務共用同一份）與標準函式庫，
不可以匯入 jobs.service、jobs.repository、jobs.api、jobs.submission 或 storage：呼叫端不載入任務規則，也不碰 S3。
"""

import json
import os
import time
from dataclasses import dataclass

import helper
from data_models import CallFailureKind, JobServiceErrorCode, JobServiceOperation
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
)
from workers import ServiceCallFailure, ServiceInvocationError, invoke_async_by_name, invoke_sync

# 環境變數名稱：任務服務函式的名稱，值由 CloudFormation 模板以任務服務函式的 Ref 提供
_FUNCTION_NAME_ENV = "JOB_SERVICE_FUNCTION_NAME"

# 等待任務服務回應的秒數（get_packageable 與 claim 用）：任務服務的執行上限是 10 秒（模板的 Timeout），再留 5 秒給冷啟動。
# 一定要比 API Gateway 的 30 秒整合逾時短：打包服務（API Gateway 直接呼叫它）自己也要冷啟動、做完後續工作，
# 任務服務太慢時，打包服務先放棄，在建立打包之前就以函式錯誤結束，使用者收到逾時錯誤之後不會留下他看不到的打包
_READ_TIMEOUT_SECONDS = 15

# 保存擷取 log 時，連上 Lambda 服務的逾時秒數：連不上就趕快放棄，保存 log 只是除錯資料，不能拖慢逾時處理
_SAVE_LOG_CONNECT_TIMEOUT_SECONDS = 1

# 保存擷取 log 時，等待任務服務回應的秒數：和連線逾時加起來最多 4 秒，逾時處理的三個步驟合計約 10 秒，
# 比主執行緒最多等的 12 秒短（見 extraction.naver 的 _TIMEOUT_HANDLER_WAIT_SECONDS）
_SAVE_LOG_READ_TIMEOUT_SECONDS = 3

# 寫回結果（complete 與 fail）的總嘗試次數（第一次加上重試）：只送一次的話，偶發的連線逾時或節流就會丟掉已經擷取好的結果；
# 重送是安全的，同一個認領代號的結果送到兩次，第二次只會得到 not_processing，不會改任務
_ASYNC_MAX_ATTEMPTS = 2

# 寫回結果時，每次嘗試連上 Lambda 服務的逾時秒數
_ASYNC_CONNECT_TIMEOUT_SECONDS = 1

# 寫回結果時，每次嘗試等待 Lambda 服務回應的逾時秒數：非同步呼叫只要排進佇列就回 202，不等任務服務執行，所以 1 秒足夠
_ASYNC_READ_TIMEOUT_SECONDS = 1

# 非同步呼叫（complete 與 fail）的請求內容大小上限（256 KiB，單位是位元組），以實際送出的 JSON 文字計算，
# 剛好等於上限仍會送出，多一個位元組就不送；比照 Go 的 maxAsyncRequestBytes。
# 擷取 worker 收到 RequestTooLargeError 後，要在 result_too_large 紀錄裡寫出這個上限，所以不加底線
MAX_ASYNC_REQUEST_BYTES = 256 * 1024

# claim 請求的 parser 欄位：擷取 worker 處理的一律是一般任務，所以認領時帶 "regular"
_REGULAR_PARSER = "regular"

# conflict 錯誤的 field 欄位認得的值：請求和已保存的任務不符的是 parser 或 blog_url（和 jobs.submission.ConflictField 的值相同；
# 那個列舉在 jobs.submission，這裡不能匯入它，匯入它會把任務規則與 S3 一起帶進打包服務）
_CONFLICT_FIELDS = ("parser", "blog_url")

# job_service_call 紀錄的事件名稱：和 Go 的 logEventJobServiceCall 相同
_LOG_EVENT_JOB_SERVICE_CALL = "job_service_call"

# job_service_call 紀錄的 outcome：同步呼叫成功
_OUTCOME_OK = "ok"

# job_service_call 紀錄的 outcome：非同步呼叫已排進佇列（任務服務有沒有寫入，要看任務服務日誌的 job_result_ignored 與 job_result_failed）
_OUTCOME_QUEUED = "queued"

# job_service_call 紀錄的 outcome：非同步呼叫的請求超過 MAX_ASYNC_REQUEST_BYTES，沒有送出，所以完全沒有呼叫任務服務。
# 它不是呼叫失敗，不在 data_models.CallFailureKind 裡；值和 Go 的 request_too_large 相同
_OUTCOME_REQUEST_TOO_LARGE = "request_too_large"

# 只需要把代號和訊息放進例外就能還原的規則錯誤：錯誤代號對應到 jobs.errors 的例外類別。
# not_processing（要帶 status）、conflict（要帶 field）與 bad_request（沒有具名例外）要另外處理，不在這裡
_SIMPLE_RULE_ERRORS: dict[JobServiceErrorCode, type[Exception]] = {
    JobServiceErrorCode.NOT_FOUND: JobNotFoundError,
    JobServiceErrorCode.ALREADY_CLAIMED: JobAlreadyClaimedError,
    JobServiceErrorCode.EXPIRED: JobExpiredError,
    JobServiceErrorCode.CLAIM_MISMATCH: ClaimMismatchError,
    JobServiceErrorCode.MALFORMED: MalformedJobError,
    JobServiceErrorCode.UNAVAILABLE: JobConflictError,
}


class UnmappedJobServiceRuleError(Exception):
    """任務服務依規則拒絕了請求，錯誤代號是認得、但 jobs.errors 沒有對應具名例外的那幾個（目前只有 bad_request）

    名稱和 Go 的 JobServiceRuleError 不同，因為意思不同：Go 的那個代表所有規則錯誤，這個只代表沒有具名例外的代號，
    照 Go 的寫法只攔它的話，會漏掉其他規則錯誤。
    只有 claim 與 save_extraction_log 這兩個同步操作會拋出它。重送同一個請求一樣會被拒絕，
    呼叫端不必讓 Lambda 重送事件，記錄原因後正常結束就好。例外的訊息帶任務服務的固定訊息與任務 ID。
    """

    def __init__(self, code: JobServiceErrorCode, message: str) -> None:
        """建立例外並記下任務服務回報的錯誤代號

        Args:
            code (JobServiceErrorCode): 任務服務回報的錯誤代號
            message (str): 白話的說明，帶任務服務的固定訊息與任務 ID
        """
        super().__init__(message)
        # 任務服務回報的錯誤代號，呼叫端用它分辨是哪一種規則拒絕
        self.code = code


class RequestTooLargeError(Exception):
    """非同步請求（complete 或 fail）的內容超過 MAX_ASYNC_REQUEST_BYTES，所以沒有送出，也沒有呼叫 Lambda

    這和呼叫失敗（workers.ServiceCallFailure）是兩回事：任務服務完全沒有被呼叫，任務仍在處理中，
    呼叫端要改送內容很小的 fail。jobs.client 為這次呼叫印了一行 outcome 是 request_too_large 的 job_service_call 紀錄。
    """

    def __init__(self, operation: JobServiceOperation, request_bytes: int) -> None:
        """建立例外並記下被拒絕的操作與請求大小

        Args:
            operation (JobServiceOperation): 沒有送出的操作，complete 或 fail
            request_bytes (int): 實際要送出的 JSON 文字有幾個位元組（UTF-8）
        """
        super().__init__(f"{operation.value} 的請求有 {request_bytes} 位元組，超過上限，沒有送出")
        # 沒有送出的操作
        self.operation = operation
        # 實際要送出的 JSON 文字的位元組數
        self.request_bytes = request_bytes


class _MalformedResponse(Exception):
    """內部用：任務服務的回答形狀不對；解讀回答的函式拋出它，_interpret_answer 再把它換成 malformed_response 的失敗"""


@dataclass(frozen=True)
class _InterpretedAnswer:
    """解讀任務服務一次回答的結果：紀錄要寫的 outcome、成功時的任務文件，以及失敗時呼叫端要拋出的例外

    和 jobs.api 的 _RequestAnswer 是兩回事：那裡是任務服務算出來的回答，這裡是呼叫端解讀收到的回答。
    """

    # job_service_call 紀錄的 outcome：成功是 ok；任務規則失敗是任務服務回報的錯誤代號；
    # 回答的形狀不對是 malformed_response，錯誤代號不認得是 unknown_error_code
    outcome: str
    # 成功時任務服務保存的任務文件；失敗，或成功但沒有任務文件（save_extraction_log）時是 None
    job: dict | None
    # 失敗時呼叫端要拋出的例外；成功時是 None
    error: Exception | None


def _function_name() -> str:
    """讀出任務服務函式的名稱

    每次呼叫時才讀環境變數，不在模組載入時讀，測試與部署調整環境變數後立刻生效。
    環境變數沒設定，或設成空字串，都視同沒設定：空字串送給 Lambda 只會得到難懂的參數錯誤。

    Returns:
        str: 任務服務函式的名稱

    Raises:
        RuntimeError: JOB_SERVICE_FUNCTION_NAME 沒設定或是空字串
    """
    function_name = os.environ.get(_FUNCTION_NAME_ENV, "")
    if not function_name:
        raise RuntimeError(f"{_FUNCTION_NAME_ENV} 未設定")
    return function_name


def _log_call(
    operation: JobServiceOperation,
    job_id: object,
    started_nanoseconds: int,
    outcome: str,
    failure: ServiceCallFailure | None = None,
) -> None:
    """印一行 job_service_call 紀錄，每次呼叫剛好一行；不受 DEBUG_MODE 影響

    欄位依序是 event、op、job_id（請求的 job_id 是字串才放）、outcome、duration_ms，
    AWS 錯誤帶有錯誤代碼或 HTTP 狀態碼時，再加 error_code 與 error_http_status（各自有才放）。
    紀錄只有這幾個欄位，不放請求的內容、函式名稱或例外訊息。

    Args:
        operation (JobServiceOperation): 這次呼叫的操作
        job_id (object): 請求的任務 ID；不是字串時紀錄不放 job_id 欄位
        started_nanoseconds (int): 呼叫開始時 time.monotonic_ns() 的值，用來算 duration_ms
        outcome (str): 這次呼叫的結果，規則見模組說明
        failure (ServiceCallFailure | None): 呼叫失敗時的例外，取它的 error_code 與 error_http_status；沒有失敗時是 None
    """
    entry: dict[str, object] = {"event": _LOG_EVENT_JOB_SERVICE_CALL, "op": operation.value}
    if isinstance(job_id, str):
        entry["job_id"] = job_id
    entry["outcome"] = outcome
    # 整數毫秒（捨去小數），用整數運算，不會有浮點數的誤差
    entry["duration_ms"] = (time.monotonic_ns() - started_nanoseconds) // 1_000_000
    if failure is not None:
        if failure.error_code is not None:
            entry["error_code"] = failure.error_code
        if failure.error_http_status is not None:
            entry["error_http_status"] = failure.error_http_status
    helper.log_event(entry)


def _not_ready_error(error: dict) -> JobNotReadyError:
    """把任務服務的 not_ready 錯誤還原成 JobNotReadyError，帶任務服務回報的 status 與 is_ai

    status 必須存在，而且是字串或 null（任務文件的狀態被寫壞時，任務服務回 null）；
    is_ai 必須是布林。兩者的型別不對時不猜測，一律當成回答的形狀不對，
    布林也不能冒充數字、數字也不能冒充布林（True 與 1 是不同的東西）。

    Args:
        error (dict): 任務服務結果裡的 error 物件，已確認 code 是 not_ready

    Returns:
        JobNotReadyError: 還原後的例外，由呼叫端拋出

    Raises:
        _MalformedResponse: error 物件缺少 status，status 不是字串或 null，或 is_ai 不是布林
    """
    if "status" not in error:
        raise _MalformedResponse("任務服務回報 not_ready，但 error 物件缺少 status 欄位")
    status = error["status"]
    if status is not None and not isinstance(status, str):
        raise _MalformedResponse(f"not_ready 的 status 不是字串或 null（實際型別 {type(status).__name__}）")
    is_ai = error.get("is_ai")
    if not isinstance(is_ai, bool):
        raise _MalformedResponse(f"not_ready 缺少布林的 is_ai 欄位（實際型別 {type(is_ai).__name__}）")
    return JobNotReadyError(status, is_ai=is_ai)


def _not_processing_error(error: dict) -> JobNotProcessingError:
    """把任務服務的 not_processing 錯誤還原成 JobNotProcessingError，帶任務服務回報的 status

    status 必須存在，而且是字串或 null（任務文件的狀態被寫壞時，任務服務回 null）。

    Args:
        error (dict): 任務服務結果裡的 error 物件，已確認 code 是 not_processing

    Returns:
        JobNotProcessingError: 還原後的例外，由呼叫端拋出

    Raises:
        _MalformedResponse: error 物件缺少 status，或 status 不是字串也不是 null
    """
    if "status" not in error:
        raise _MalformedResponse("任務服務回報 not_processing，但 error 物件缺少 status 欄位")
    status = error["status"]
    if status is not None and not isinstance(status, str):
        raise _MalformedResponse(f"not_processing 的 status 不是字串或 null（實際型別 {type(status).__name__}）")
    return JobNotProcessingError(status)


def _conflict_error(error: dict) -> JobRequestMismatchError:
    """把任務服務的 conflict 錯誤還原成 JobRequestMismatchError，帶任務服務回報的 field

    Args:
        error (dict): 任務服務結果裡的 error 物件，已確認 code 是 conflict

    Returns:
        JobRequestMismatchError: 還原後的例外，由呼叫端拋出

    Raises:
        _MalformedResponse: error 物件的 field 不是 parser 或 blog_url
    """
    field = error.get("field")
    if not isinstance(field, str) or field not in _CONFLICT_FIELDS:
        raise _MalformedResponse("任務服務回報 conflict，但 error 物件的 field 不是 parser 或 blog_url")
    return JobRequestMismatchError(field)


def _recognized_error_code(operation: JobServiceOperation, code: str) -> JobServiceErrorCode | None:
    """判斷任務服務回報的錯誤代號是不是這個操作認得的

    認得的是 data_models.JobServiceErrorCode 列出的代號；not_ready 只有 get_packageable 會回，
    其他操作收到它一律當成不認得（比照 Go：Go 的客戶端把 not_ready 也當成不認得的代號）。

    Args:
        operation (JobServiceOperation): 這次呼叫的操作
        code (str): 任務服務回報的錯誤代號

    Returns:
        JobServiceErrorCode | None: 認得時是對應的列舉成員；不認得時是 None
    """
    try:
        error_code = JobServiceErrorCode(code)
    except ValueError:
        return None
    if error_code == JobServiceErrorCode.NOT_READY and operation != JobServiceOperation.GET_PACKAGEABLE:
        return None
    return error_code


def _restore_packageable_error(code: JobServiceErrorCode, error: dict, message: str, job_id: str) -> Exception:
    """把 get_packageable 的規則失敗還原成例外

    認得的有三個：not_found、not_ready、malformed。其他認得的代號（包括 bad_request 與 unavailable）
    不是任務規則的失敗，而是呼叫端或任務服務出了問題，一律是 ServiceInvocationError；
    get_packageable 不會回 unavailable（連續被搶先時改回 not_ready），所以這裡不還原它。

    Args:
        code (JobServiceErrorCode): 任務服務回報的錯誤代號，已確認是 get_packageable 認得的
        error (dict): 任務服務結果裡的 error 物件
        message (str): 任務服務回報的固定訊息
        job_id (str): 這次查詢的任務 ID，放進還原後的例外訊息方便除錯

    Returns:
        Exception: 還原後的例外，由呼叫端拋出

    Raises:
        _MalformedResponse: not_ready 的欄位型別不對
    """
    if code == JobServiceErrorCode.NOT_FOUND:
        return JobNotFoundError(f"{message}: {job_id}")
    if code == JobServiceErrorCode.MALFORMED:
        return MalformedJobError(f"{message}: {job_id}")
    if code == JobServiceErrorCode.NOT_READY:
        return _not_ready_error(error)
    return ServiceInvocationError(f"任務服務回報了無法還原成任務規則例外的錯誤代號「{code}」：{message}")


def _restore_worker_error(code: JobServiceErrorCode, error: dict, message: str, job_id: str) -> Exception:
    """把 claim 與 save_extraction_log 的規則失敗還原成例外

    對應見模組說明：每個認得的代號各有 jobs.errors 的具名例外，只有 bad_request 沒有，拋出 UnmappedJobServiceRuleError。

    Args:
        code (JobServiceErrorCode): 任務服務回報的錯誤代號，已確認是這兩個操作認得的
        error (dict): 任務服務結果裡的 error 物件
        message (str): 任務服務回報的固定訊息
        job_id (str): 這次呼叫的任務 ID，放進還原後的例外訊息方便除錯

    Returns:
        Exception: 還原後的例外，由呼叫端拋出

    Raises:
        _MalformedResponse: not_processing 的 status 或 conflict 的 field 型別不對
    """
    simple_error_type = _SIMPLE_RULE_ERRORS.get(code)
    if simple_error_type is not None:
        return simple_error_type(f"{message}: {job_id}")
    if code == JobServiceErrorCode.NOT_PROCESSING:
        return _not_processing_error(error)
    if code == JobServiceErrorCode.CONFLICT:
        return _conflict_error(error)
    # 其餘認得的代號沒有具名例外（目前只有 bad_request）
    return UnmappedJobServiceRuleError(code, f"{message}: {job_id}")


def _read_rule_failure(operation: JobServiceOperation, job_id: str, result: dict) -> _InterpretedAnswer:
    """解讀任務服務回報的失敗（ok 為 False）：還原成例外，或判定回答不能採信

    Args:
        operation (JobServiceOperation): 這次呼叫的操作
        job_id (str): 這次呼叫的任務 ID
        result (dict): 任務服務回傳、ok 為 False 的結果物件

    Returns:
        _InterpretedAnswer: outcome 是錯誤代號（認得時）或 unknown_error_code（不認得時），error 是要拋出的例外

    Raises:
        _MalformedResponse: 結果沒有 error 物件、code 或 message 不是字串，或認得的代號帶的欄位型別不對
    """
    error = result.get("error")
    if not isinstance(error, dict):
        raise _MalformedResponse("任務服務回報失敗，但結果沒有 error 物件")
    code = error.get("code")
    message = error.get("message")
    if not isinstance(code, str) or not isinstance(message, str):
        raise _MalformedResponse("任務服務回報的 error 物件缺少字串的 code 或 message")

    error_code = _recognized_error_code(operation, code)
    if error_code is None:
        return _InterpretedAnswer(
            outcome=CallFailureKind.UNKNOWN_ERROR_CODE.value,
            job=None,
            error=ServiceInvocationError(
                f"任務服務回報了無法還原成任務規則例外的錯誤代號「{code}」：{message}",
                kind=CallFailureKind.UNKNOWN_ERROR_CODE,
            ),
        )
    if operation == JobServiceOperation.GET_PACKAGEABLE:
        restored = _restore_packageable_error(error_code, error, message, job_id)
    else:
        restored = _restore_worker_error(error_code, error, message, job_id)
    return _InterpretedAnswer(outcome=error_code.value, job=None, error=restored)


def _is_integer(value: object) -> bool:
    """判斷一個值是不是整數；布林值在 Python 也是整數，這裡不算

    Args:
        value (object): 任務服務回答裡的欄位值

    Returns:
        bool: 是整數時為 True
    """
    return isinstance(value, int) and not isinstance(value, bool)


def _read_answer(operation: JobServiceOperation, job_id: str, result: dict) -> _InterpretedAnswer:
    """解讀任務服務回傳的結果物件：成功、規則失敗或形狀不對

    ok 只認布林：用 is 比對，字串 "true"、數字 1 與 0、null、欄位缺少都不算。
    成功時，除了 save_extraction_log 以外都要帶 job 物件；save_extraction_log 的成功只有 {"ok": true}，不改任務文件，沒有 job。
    claim 的 job 還要有整數的 expires_at：擷取 worker 用它計算完成期限，缺了它的話，worker 之後會以看不出原因的錯誤結束。
    任務服務回答認領之前已經檢查過期限，正常不會少。get_packageable 不檢查，因為已完成的任務不論 expires_at 是什麼都能打包。

    Args:
        operation (JobServiceOperation): 這次呼叫的操作
        job_id (str): 這次呼叫的任務 ID
        result (dict): 任務服務回傳的 JSON 物件

    Returns:
        _InterpretedAnswer: 解讀的結果

    Raises:
        _MalformedResponse: 回答的形狀不對
    """
    ok = result.get("ok")
    if ok is True:
        if operation == JobServiceOperation.SAVE_EXTRACTION_LOG:
            return _InterpretedAnswer(outcome=_OUTCOME_OK, job=None, error=None)
        job = result.get("job")
        if not isinstance(job, dict):
            raise _MalformedResponse("任務服務的成功結果沒有 job 物件")
        if operation == JobServiceOperation.CLAIM and not _is_integer(job.get("expires_at")):
            raise _MalformedResponse("任務服務認領成功的結果沒有整數的 expires_at")
        return _InterpretedAnswer(outcome=_OUTCOME_OK, job=job, error=None)
    if ok is False:
        return _read_rule_failure(operation, job_id, result)
    raise _MalformedResponse(f"任務服務的結果缺少布林的 ok 欄位（實際型別 {type(ok).__name__}）")


def _interpret_answer(operation: JobServiceOperation, job_id: str, result: dict) -> _InterpretedAnswer:
    """解讀任務服務的回答；形狀不對時換成 malformed_response 的失敗，不讓內部例外漏出去

    Args:
        operation (JobServiceOperation): 這次呼叫的操作
        job_id (str): 這次呼叫的任務 ID
        result (dict): 任務服務回傳的 JSON 物件

    Returns:
        _InterpretedAnswer: 解讀的結果
    """
    try:
        return _read_answer(operation, job_id, result)
    except _MalformedResponse as problem:
        return _InterpretedAnswer(
            outcome=CallFailureKind.MALFORMED_RESPONSE.value,
            job=None,
            error=ServiceInvocationError(str(problem), kind=CallFailureKind.MALFORMED_RESPONSE),
        )


def _call_sync(
    operation: JobServiceOperation,
    job_id: str,
    request: dict,
    *,
    read_timeout_seconds: int,
    connect_timeout_seconds: int | None = None,
) -> dict | None:
    """同步呼叫任務服務一次（只試一次、不重試），解讀回答、印一行 job_service_call 紀錄，成功回傳任務文件，失敗拋出例外

    Args:
        operation (JobServiceOperation): 這次呼叫的操作，只用在紀錄
        job_id (str): 這次呼叫的任務 ID，只用在紀錄與例外訊息
        request (dict): 送給任務服務的請求，含 op 與其他欄位
        read_timeout_seconds (int): 等待任務服務回應的秒數
        connect_timeout_seconds (int | None): 連上 Lambda 服務的逾時秒數；None 代表用 workers.invoke_sync 的預設值

    Returns:
        dict | None: 任務服務保存的任務文件；save_extraction_log 成功時沒有任務文件，回傳 None

    Raises:
        RuntimeError: JOB_SERVICE_FUNCTION_NAME 沒設定，這時不會呼叫 Lambda，也不印紀錄
        workers.ServiceCallFailure: 呼叫失敗（節流、函式執行失敗、內容不是 JSON 物件、逾時等），原樣往外拋
        Exception: 任務服務回報規則失敗，或回答不能採信時，解讀出來的例外
    """
    function_name = _function_name()
    timeouts = {"read_timeout_seconds": read_timeout_seconds}
    if connect_timeout_seconds is not None:
        timeouts["connect_timeout_seconds"] = connect_timeout_seconds
    started_nanoseconds = time.monotonic_ns()
    try:
        result = invoke_sync(function_name, request, **timeouts)
    except ServiceCallFailure as failure:
        _log_call(operation, job_id, started_nanoseconds, failure.kind.value, failure)
        raise
    answer = _interpret_answer(operation, job_id, result)
    _log_call(operation, job_id, started_nanoseconds, answer.outcome)
    if answer.error is not None:
        raise answer.error
    return answer.job


def _call_async(operation: JobServiceOperation, job_id: str, request: dict) -> None:
    """非同步呼叫任務服務一次，印一行 job_service_call 紀錄；成功只代表事件已排進佇列

    先檢查請求大小：序列化方式和 workers.invoke_async_by_name 實際送出的相同（json.dumps 的預設值，非 ASCII 字元寫成 \\uXXXX），
    再以 UTF-8 算位元組數，所以量到的就是真正送出的大小。超過 MAX_ASYNC_REQUEST_BYTES 就不送。

    Args:
        operation (JobServiceOperation): 這次呼叫的操作，complete 或 fail
        job_id (str): 這次呼叫的任務 ID，只用在紀錄
        request (dict): 送給任務服務的請求，含 op 與其他欄位

    Raises:
        RuntimeError: JOB_SERVICE_FUNCTION_NAME 沒設定，這時不會呼叫 Lambda，也不印紀錄
        RequestTooLargeError: 請求超過 MAX_ASYNC_REQUEST_BYTES，沒有呼叫 Lambda，印一行 outcome 是 request_too_large 的紀錄
        workers.ServiceCallFailure: 呼叫失敗（節流、逾時、被拒絕、狀態碼不是 202 等），原樣往外拋
    """
    function_name = _function_name()
    started_nanoseconds = time.monotonic_ns()
    request_bytes = len(json.dumps(request).encode("utf-8"))
    if request_bytes > MAX_ASYNC_REQUEST_BYTES:
        _log_call(operation, job_id, started_nanoseconds, _OUTCOME_REQUEST_TOO_LARGE)
        raise RequestTooLargeError(operation, request_bytes)
    try:
        invoke_async_by_name(
            function_name,
            request,
            max_attempts=_ASYNC_MAX_ATTEMPTS,
            connect_timeout_seconds=_ASYNC_CONNECT_TIMEOUT_SECONDS,
            read_timeout_seconds=_ASYNC_READ_TIMEOUT_SECONDS,
        )
    except ServiceCallFailure as failure:
        _log_call(operation, job_id, started_nanoseconds, failure.kind.value, failure)
        raise
    _log_call(operation, job_id, started_nanoseconds, _OUTCOME_QUEUED)


def get_packageable(job_id: str) -> dict:
    """請任務服務取得可以打包的任務文件，並把任務規則的失敗還原成例外

    任務服務會先把逾期的處理中任務收斂成失敗，再判斷能不能打包；只有已完成的任務會回傳。
    只呼叫一次、不重試：呼叫端無法分辨失敗之前任務服務有沒有執行，而且重試只會拖長使用者等待的時間。

    Args:
        job_id (str): 任務 ID，呼叫端已確認是非空字串

    Returns:
        dict: 任務服務收斂之後保存的任務文件

    Raises:
        RuntimeError: JOB_SERVICE_FUNCTION_NAME 沒設定，這時不會呼叫 Lambda
        JobNotFoundError: 任務不存在
        JobNotReadyError: 任務尚未完成或已失敗，帶任務服務回報的 status 與 is_ai
        MalformedJobError: 任務資料格式錯誤
        workers.ServiceThrottledError: 任務服務被節流，這次呼叫沒有執行
        workers.ServiceInvocationError: 任務服務執行失敗、回傳的內容不是 JSON 物件、結果的形狀不對，
            或錯誤代號無法還原成任務規則例外（包括 bad_request、unavailable 與不認得的代號）
    """
    request = {"op": JobServiceOperation.GET_PACKAGEABLE, "job_id": job_id}
    job = _call_sync(JobServiceOperation.GET_PACKAGEABLE, job_id, request, read_timeout_seconds=_READ_TIMEOUT_SECONDS)
    return job


def claim(job_id: str, claim_token: str, request_id: str) -> dict:
    """認領一般任務：同一個任務只能認領一次，成功回傳認領之後保存的任務文件

    只呼叫一次、不重試；結果不明時（任務服務可能已經寫入認領才逾時），呼叫端以同一個 claim_token 再呼叫一次：
    任務服務對同一個認領代號回已保存的任務，不會把這次呼叫擋成 already_claimed。

    Args:
        job_id (str): 任務 ID，擷取 worker 事件裡的 job_id
        claim_token (str): 這次執行的認領代號（小寫 UUID），每次執行產生一個
        request_id (str): 這次 Lambda 呼叫的 request id（context.aws_request_id），任務服務另外記錄，不當成認領代號

    Returns:
        dict: 認領之後保存的任務文件（含 blog_url 與 expires_at）

    Raises:
        RuntimeError: JOB_SERVICE_FUNCTION_NAME 沒設定，這時不會呼叫 Lambda
        JobNotFoundError: 任務不存在
        JobNotProcessingError: 任務已經是完成或失敗，帶已保存的 status
        JobAlreadyClaimedError: 任務已被別的認領代號認領
        JobExpiredError: 任務已逾期，任務服務已把它收斂成逾時失敗
        JobRequestMismatchError: 已保存任務的 parser 不是 regular，帶 field
        MalformedJobError: 任務資料格式錯誤（例如處理中任務的 expires_at 不是整數）
        JobConflictError: 任務服務的條件寫入連續被搶先（unavailable），稍後重試才有機會成功
        UnmappedJobServiceRuleError: 任務服務回了認得、但沒有具名例外的代號（bad_request），帶 code
        workers.ServiceThrottledError: 任務服務被節流，這次呼叫沒有執行
        workers.ServiceInvocationError: 任務服務執行失敗、回傳的內容不是 JSON 物件、結果的形狀不對（malformed_response）
            或錯誤代號不認得（unknown_error_code）
        workers.ServiceCallFailure: 讀取或連線逾時，或其他 AWS 錯誤
    """
    request = {
        "op": JobServiceOperation.CLAIM,
        "job_id": job_id,
        "claim_token": claim_token,
        "request_id": request_id,
        "parser": _REGULAR_PARSER,
    }
    job = _call_sync(JobServiceOperation.CLAIM, job_id, request, read_timeout_seconds=_READ_TIMEOUT_SECONDS)
    return job


def save_extraction_log(job_id: str, claim_token: str, logs: list) -> None:
    """替認領任務的擷取 worker 保存擷取 log

    同步呼叫、只送一次，連線最多等 1 秒、回應最多等 3 秒；任務服務不看任務的狀態與期限，只看認領代號。
    保存失敗只少一份除錯資料，由呼叫端決定怎麼記錄，不必讓整次執行失敗。

    Args:
        job_id (str): 任務 ID
        claim_token (str): 認領任務時使用的認領代號（小寫 UUID）
        logs (list): 這次擷取的 log 紀錄（JSON 陣列），任務服務原樣保存

    Raises:
        RuntimeError: JOB_SERVICE_FUNCTION_NAME 沒設定，這時不會呼叫 Lambda
        JobNotFoundError: 任務不存在
        ClaimMismatchError: 任務不是由這個認領代號認領
        UnmappedJobServiceRuleError: 任務服務回了認得、但沒有具名例外的代號（bad_request），帶 code
        workers.ServiceThrottledError: 任務服務被節流，這次呼叫沒有執行
        workers.ServiceInvocationError: 任務服務執行失敗、回傳的內容不是 JSON 物件、結果的形狀不對（malformed_response）
            或錯誤代號不認得（unknown_error_code）
        workers.ServiceCallFailure: 讀取或連線逾時，或其他 AWS 錯誤
    """
    request = {
        "op": JobServiceOperation.SAVE_EXTRACTION_LOG,
        "job_id": job_id,
        "claim_token": claim_token,
        "logs": logs,
    }
    _call_sync(
        JobServiceOperation.SAVE_EXTRACTION_LOG,
        job_id,
        request,
        read_timeout_seconds=_SAVE_LOG_READ_TIMEOUT_SECONDS,
        connect_timeout_seconds=_SAVE_LOG_CONNECT_TIMEOUT_SECONDS,
    )


def complete(job_id: str, claim_token: str, result: dict) -> None:
    """寫回已完成的擷取結果（非同步呼叫）

    最多試 2 次，每次連線與回應各等 1 秒；成功只代表事件已排進佇列，看不到任務服務有沒有寫入。
    同一個認領代號的結果送到兩次是安全的：第二次任務服務回 not_processing，不改任務。

    Args:
        job_id (str): 任務 ID
        claim_token (str): 認領任務時使用的認領代號（小寫 UUID）
        result (dict): 擷取結果（total_images、successful_downloads、failure_downloads、image_urls、errors、elapsed_time）

    Raises:
        RuntimeError: JOB_SERVICE_FUNCTION_NAME 沒設定，這時不會呼叫 Lambda
        RequestTooLargeError: 請求超過 MAX_ASYNC_REQUEST_BYTES（256 KiB），沒有送出；呼叫端要改送內容很小的 fail
        workers.ServiceThrottledError: 任務服務被節流，事件沒有排進佇列
        workers.ServiceCallFailure: 逾時、連線錯誤、被拒絕或狀態碼不是 202，不確定事件有沒有排進佇列
    """
    request = {
        "op": JobServiceOperation.COMPLETE,
        "job_id": job_id,
        "claim_token": claim_token,
        "result": result,
    }
    _call_async(JobServiceOperation.COMPLETE, job_id, request)


def fail(job_id: str, claim_token: str, *, result: dict | None = None, timed_out: bool = False) -> None:
    """寫回失敗的結果，或回報解析期限已到（非同步呼叫）

    result 與 timed_out 必須剛好給一個：result 是帶失敗說明的結果；timed_out 為真代表 worker 的解析期限已到，
    請求帶 "timed_out": true、不帶 result，逾時結果由任務服務寫入，worker 不必自己保留逾時訊息。
    兩個都給或兩個都沒給是程式寫錯，拋出 ValueError，不送出。呼叫方式與 complete 相同。

    Args:
        job_id (str): 任務 ID
        claim_token (str): 認領任務時使用的認領代號（小寫 UUID）
        result (dict | None): 失敗的結果與說明，只能用關鍵字傳入；沒有時是 None
        timed_out (bool): 解析期限已到，只能用關鍵字傳入；預設 False

    Raises:
        ValueError: result 與 timed_out 沒有剛好給一個，或 timed_out 不是布林；不送出、不印紀錄
        RuntimeError: JOB_SERVICE_FUNCTION_NAME 沒設定，這時不會呼叫 Lambda
        RequestTooLargeError: 請求超過 MAX_ASYNC_REQUEST_BYTES（256 KiB），沒有送出；呼叫端要改送內容更小的 fail
        workers.ServiceThrottledError: 任務服務被節流，事件沒有排進佇列
        workers.ServiceCallFailure: 逾時、連線錯誤、被拒絕或狀態碼不是 202，不確定事件有沒有排進佇列
    """
    if not isinstance(timed_out, bool):
        raise ValueError(f"fail 的 timed_out 必須是布林，收到 {timed_out!r}")
    if timed_out == (result is not None):
        raise ValueError("fail 的 result 與 timed_out 必須剛好給一個：兩個都給或兩個都沒給是呼叫端寫錯")
    request = {"op": JobServiceOperation.FAIL, "job_id": job_id, "claim_token": claim_token}
    if timed_out:
        request["timed_out"] = True
    else:
        request["result"] = result
    _call_async(JobServiceOperation.FAIL, job_id, request)
