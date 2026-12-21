"""一般任務的提交流程：建立任務、派送擷取 worker、記錄沒有被確認的派送，回傳具型別的結果給路由層

路由層（routes/jobs.py 的 POST /api/photos）檢查完請求之後，只呼叫這個模組的 submit_regular_job，
再把回傳的結果轉成 HTTP 回應與 submit_rejected 紀錄；路由層不解讀內部 API 的 dict，也不直接呼叫 jobs.api、jobs.service 與 workers。
之後若有第二個入口要建立一般任務（例如重新派送），可以直接重用這裡的流程。
查詢路由（GET /api/jobs/{job_id}）另外用 first_error_message 取出文章不存在的任務的說明，兩邊挑選說明的方式相同。

流程（比照 Go 後端的提交入口）：
1. 讀環境變數 EXTRACTION_FUNCTION_NAME（照片函式的名稱，擷取 worker 在那裡執行）。沒設定或是空字串時拋出 RuntimeError，
   而且這時還沒有呼叫任何任務操作，所以不會建立任務，也不會派送。
2. 經 jobs.api.handle_request 在同一個行程呼叫 create（parser 是 regular）：經過內部 API 的欄位檢查，不會繞過它。
   依 create 回報的下一步（next）：dispatch 就派送（並把 create 回報的 created 一起交給派送：true 是這次新建立的任務，
   false 是重送，也就是同一把 Idempotency-Key 先前已建立過任務），accepted 回已受理，failed 回已保存的失敗；
   請求與已保存的任務不符（conflict）與其他錯誤代號各有自己的結果。
3. 派送：以 workers.invoke_async_by_name 非同步呼叫照片函式，事件是
   {"_async_worker": true, "_worker_type": "photos", "job_id": <任務 ID>}，不帶文章網址，worker 認領任務時才取得網址。
   只呼叫一次，關閉 AWS SDK 自己的重試。派送沒有被確認（確定拒絕或結果不明）時，先以 helper.log_event 印一行 dispatch_failure，
   再做後續的處理（包括呼叫 reject_dispatch），所以就算 reject_dispatch 之後以例外結束，這一行也已經印出；
   位置與 Go 後端 apps/backend-go/submission.go 相同（先 logDispatchFailure，再 RejectDispatch）。派送結果分三類：
   - 已確認（狀態碼 202）：回已受理。不呼叫 confirm_dispatch：一般任務在 worker 認領之前都算沒有受理，
     同一把 Idempotency-Key 重送時 create 會回 dispatch，再派送一次，第二個 worker 的 claim 會得到 already_claimed 而結束。
   - 確定拒絕（ServiceCallFailure.is_definite_rejection 為真）：
     第一次提交（created 是 true）呼叫 reject_dispatch，依它回報的下一步回已受理或已保存的失敗，它回錯誤代號時回忙碌；
     重送（created 是 false）比照結果不明，不呼叫 reject_dispatch 或任何任務操作，任務維持處理中，回忙碌。
     原因：重送代表先前至少有一次請求走到 dispatch，那次的派送可能已經送達（只是回應遺失），
     這一次的確定拒絕只能證明「這一次」沒有排進佇列，不能證明先前的也沒有，所以不能把任務標成失敗。
   - 結果不明（其他所有 ServiceCallFailure，以及任何其他例外）：不呼叫任務操作，任務維持處理中，回忙碌；
     同一把 Idempotency-Key 再送一次時會重新派送。

只匯入 helper、workers、jobs.api、data_models 與標準函式庫；不可以匯入 jobs.service 與 jobs.repository（任務規則一律經 jobs.api），
而且 jobs.api 不可以反過來匯入這個模組，避免循環，由 tests/test_architecture_boundaries.py 看守。
這個模組不碰 HTTP：狀態碼、錯誤訊息與 submit_rejected 紀錄都由路由層決定；dispatch_failure 紀錄由這個模組在派送失敗當下印，
因為它描述的是派送本身，不是 HTTP 回應。
"""

import os
from dataclasses import dataclass
from enum import StrEnum
from typing import Any

import helper
import workers
from data_models import JobServiceErrorCode, JobServiceOperation, JobSubmissionNext
from jobs import api as job_api

# 環境變數名稱：照片函式的名稱，擷取 worker 在那裡執行，值由 CloudFormation 模板提供
_EXTRACTION_FUNCTION_NAME_ENV = "EXTRACTION_FUNCTION_NAME"

# 派送事件的 worker 類型：和照片函式註冊擷取 worker 的類型相同，照片函式的入口依它找到擷取 worker
_EXTRACTION_WORKER_TYPE = "photos"

# 一般任務提交時，create 帶的 parser 值
_REGULAR_PARSER = "regular"

# 已失敗的任務沒有任何可顯示的錯誤說明時，回給使用者的通用說明
FAILED_JOB_FALLBACK_MESSAGE = "照片擷取失敗，請稍後再重新提交。"

# 派送擷取 worker 沒有被確認時，那一筆紀錄的事件名稱，和 Go 後端相同；欄位 failure_kind 區分確定拒絕與結果不明
_DISPATCH_FAILURE_EVENT = "dispatch_failure"


class SubmissionOutcome(StrEnum):
    """一般任務提交的結果種類：路由層依它決定 HTTP 回應"""

    # 任務已受理（新建立並派送成功、重送時任務已經受理或已完成，或派送被拒絕但任務其實已受理），回 202
    ACCEPTED = "accepted"
    # 任務已失敗（重送時任務已失敗或已逾時，或派送被確定拒絕而任務標成失敗），回 500 與保存的失敗說明
    FAILED = "failed"
    # 同一把 Idempotency-Key 已綁定其他任務或其他文章，回 409
    CONFLICT = "conflict"
    # 暫時無法處理，回可重試的 503（任務服務回了其他錯誤代號，派送結果不明，或重送時派送被確定拒絕）
    BUSY = "busy"


class ConflictField(StrEnum):
    """create 回 conflict 時，和已保存的任務不符的欄位"""

    # 已保存的任務是另一種 parser（例如 AI 任務），代表這把 Idempotency-Key 已綁定其他任務
    PARSER = "parser"
    # 已保存的任務是另一篇文章，代表這把 Idempotency-Key 已用於另一篇文章
    BLOG_URL = "blog_url"


class DispatchFailureKind(StrEnum):
    """派送擷取 worker 沒有被確認時的種類，值就是 dispatch_failure 紀錄的 failure_kind 欄位"""

    # Lambda 確定拒絕了這次呼叫（權限不足、函式不存在、請求無效或過大），重試也不會成功
    REJECTED = "rejected"
    # 無法確定事件有沒有送達（逾時、連線錯誤、節流、函式更新中、服務端錯誤、狀態碼不是 202，或任何無法分類的例外）
    OUTCOME_UNKNOWN = "outcome_unknown"


@dataclass(frozen=True)
class DispatchFailure:
    """一次沒有被確認的派送：提交流程據此印 dispatch_failure 紀錄

    只有分類與錯誤類型，不含例外訊息：SDK 的錯誤文字可能帶函式 ARN 或帳號 ID，不能寫進紀錄。
    """

    # 派送失敗的種類：確定被拒絕，或結果不明
    kind: DispatchFailureKind
    # 失敗來源的類型名稱：有底層例外時是它的類別名稱（例如 ClientError、ReadTimeoutError），否則是失敗例外自己的類別名稱
    error_type: str
    # Lambda 服務回的 AWS 錯誤代碼；失敗不是來自 AWS 的錯誤，或代碼沒通過檢查時是 None
    error_code: str | None = None
    # Lambda 服務回的 HTTP 狀態碼；沒有時是 None
    error_http_status: int | None = None


@dataclass(frozen=True)
class RegularJobSubmission:
    """submit_regular_job 的結果：outcome 決定回應，其餘欄位是回應與紀錄需要的資料，沒有用到的欄位是 None

    各種 outcome 會帶的欄位：
    - ACCEPTED：不帶任何欄位
    - FAILED：failure_message 是要回給使用者的失敗說明
    - CONFLICT：conflict_field 是不符的欄位
    - BUSY：任務服務回了其他錯誤代號時，job_service_operation 與 job_service_outcome 有值；
      派送結果不明，或重送時派送被確定拒絕時，其餘欄位都是 None

    派送沒有被確認的紀錄（dispatch_failure）不放在結果裡：提交流程已經在派送失敗當下印出。
    """

    # 提交的結果種類
    outcome: SubmissionOutcome
    # outcome 是 FAILED 時，要回給使用者的失敗說明
    failure_message: str | None = None
    # outcome 是 CONFLICT 時，和已保存的任務不符的欄位
    conflict_field: ConflictField | None = None
    # outcome 是 BUSY 且是任務服務回了錯誤代號時，出錯的操作（create 或 reject_dispatch）
    job_service_operation: JobServiceOperation | None = None
    # outcome 是 BUSY 且是任務服務回了錯誤代號時，任務服務回的錯誤代號
    job_service_outcome: JobServiceErrorCode | None = None


def _extraction_function_name() -> str:
    """讀出照片函式的名稱

    每次提交才讀環境變數，不在模組載入時讀，測試與部署調整環境變數後立刻生效。
    環境變數沒設定，或設成空字串，都視同沒設定：空字串送給 Lambda 只會得到難懂的參數錯誤。

    Returns:
        str: 照片函式的名稱

    Raises:
        RuntimeError: EXTRACTION_FUNCTION_NAME 沒設定或是空字串
    """
    function_name = os.environ.get(_EXTRACTION_FUNCTION_NAME_ENV, "")
    if not function_name:
        raise RuntimeError(f"{_EXTRACTION_FUNCTION_NAME_ENV} 未設定")
    return function_name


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


def _first_displayable_message(job: dict) -> str | None:
    """取出已失敗任務保存的第一則可顯示的說明

    先看結果的 errors（陣列）裡第一個非空白的字串；沒有時看一般任務舊形狀的 error（worker 拋例外時存的 {"error": ...}），
    它是非空白的字串才算。任務文件被寫壞時（result 不是物件、errors 不是陣列、元素不是字串）略過那一項，不拋出例外。

    Args:
        job (dict): create 或 reject_dispatch 回傳的任務文件

    Returns:
        str | None: 第一則可顯示的說明，原樣回傳；都沒有時是 None
    """
    result = job.get("result")
    if not isinstance(result, dict):
        return None
    message = first_error_message(result)
    if message is not None:
        return message
    error = result.get("error")
    if isinstance(error, str) and error.strip():
        return error
    return None


def _failed_submission(job: dict) -> RegularJobSubmission:
    """組出「任務已失敗」的結果：失敗說明取任務保存的第一則可顯示的說明，沒有時用通用說明

    Args:
        job (dict): create 或 reject_dispatch 回傳的任務文件

    Returns:
        RegularJobSubmission: outcome 是 FAILED 的結果
    """
    message = _first_displayable_message(job) or FAILED_JOB_FALLBACK_MESSAGE
    return RegularJobSubmission(SubmissionOutcome.FAILED, failure_message=message)


def _busy_from_rule_error(operation: JobServiceOperation, error: dict) -> RegularJobSubmission:
    """組出「任務服務回了錯誤代號」的忙碌結果：記下出錯的操作與錯誤代號，路由層回可重試的 503

    Args:
        operation (JobServiceOperation): 出錯的操作
        error (dict): 內部 API 回傳值裡的 error 物件，code 是 JobServiceErrorCode 的其中一個值

    Returns:
        RegularJobSubmission: outcome 是 BUSY 的結果
    """
    return RegularJobSubmission(
        SubmissionOutcome.BUSY,
        job_service_operation=operation,
        job_service_outcome=JobServiceErrorCode(error["code"]),
    )


def _answer_create_error(error: dict) -> RegularJobSubmission:
    """依 create 回傳的錯誤組出結果：conflict 依不符的欄位分成兩種，其他錯誤代號（包括不認得的 conflict 欄位）一律是忙碌

    Args:
        error (dict): create 回傳值裡的 error 物件

    Returns:
        RegularJobSubmission: outcome 是 CONFLICT 或 BUSY 的結果
    """
    if error["code"] == JobServiceErrorCode.CONFLICT:
        field = error.get("field")
        if field == ConflictField.PARSER or field == ConflictField.BLOG_URL:
            return RegularJobSubmission(SubmissionOutcome.CONFLICT, conflict_field=ConflictField(field))
    return _busy_from_rule_error(JobServiceOperation.CREATE, error)


def _invoke_extraction_worker(function_name: str, job_id: str) -> DispatchFailure | None:
    """非同步呼叫照片函式，派送擷取 worker；只呼叫一次，關閉 AWS SDK 自己的重試

    結果分類（比照 Go 後端的派送）：
    - 狀態碼 202：已確認，回傳 None。
    - ServiceCallFailure.is_definite_rejection 為真（kind 是 invoke_error，狀態碼是 400、403、404 或 413）：確定拒絕。
    - 其他所有 ServiceCallFailure（逾時、連線錯誤、節流、函式更新中、服務端錯誤、狀態碼不是 202），
      以及任何其他例外：結果不明。無法分類的例外不能當成確定拒絕，否則可能把已經送達的任務標成失敗。

    Args:
        function_name (str): 照片函式的名稱
        job_id (str): 要處理的任務 ID，事件只帶它，不帶文章網址

    Returns:
        DispatchFailure | None: 派送已確認時是 None，否則是失敗資訊
    """
    event = {"_async_worker": True, "_worker_type": _EXTRACTION_WORKER_TYPE, "job_id": job_id}
    try:
        workers.invoke_async_by_name(function_name, event)
    except workers.ServiceCallFailure as failure:
        kind = DispatchFailureKind.REJECTED if failure.is_definite_rejection else DispatchFailureKind.OUTCOME_UNKNOWN
        return DispatchFailure(kind, failure.error_type, failure.error_code, failure.error_http_status)
    except Exception as error:
        return DispatchFailure(DispatchFailureKind.OUTCOME_UNKNOWN, type(error).__name__)
    return None


def _log_dispatch_failure(job_id: str, failure: DispatchFailure) -> None:
    """印一行 dispatch_failure 紀錄：派送擷取 worker 沒有被確認，failure_kind 說明是確定拒絕還是結果不明

    經 helper.log_event 印成純 JSON，不受 DEBUG_MODE 控制，欄位名稱和 Go 後端相同。
    error_type 是失敗來源的類型名稱；error_code 與 error_http_status 只有 AWS 錯誤帶有時才寫。
    紀錄不含例外訊息、函式名稱、ARN 或帳號 ID。

    Args:
        job_id (str): 任務 ID
        failure (DispatchFailure): 這次沒有被確認的派送
    """
    entry: dict[str, Any] = {
        "event": _DISPATCH_FAILURE_EVENT,
        "job_id": job_id,
        "failure_kind": failure.kind.value,
        "error_type": failure.error_type,
    }
    if failure.error_code is not None:
        entry["error_code"] = failure.error_code
    if failure.error_http_status is not None:
        entry["error_http_status"] = failure.error_http_status
    helper.log_event(entry)


def _is_repeated_submission(create_response: dict) -> bool:
    """依 create 成功回傳值裡的 created 判斷這次是不是重送：created 是 false，代表同一把 Idempotency-Key 先前已建立過任務

    Args:
        create_response (dict): create 成功時的回傳值

    Returns:
        bool: created 是 false（重送）時為 True；created 是 true（這次新建立的任務）時為 False

    Raises:
        RuntimeError: created 不是布林（程式有誤，不猜測）
    """
    is_created = create_response.get("created")
    if not isinstance(is_created, bool):
        raise RuntimeError(f"create 回報了不是布林的 created：{is_created!r}")
    return not is_created


def _dispatch_job(function_name: str, job_id: str, is_repeated_submission: bool) -> RegularJobSubmission:
    """派送擷取 worker，並依派送結果組出提交結果

    派送沒有被確認（確定拒絕或結果不明）時，先印一行 dispatch_failure，再做後續的處理，所以就算後續的
    reject_dispatch 以例外結束，這一行也已經印出。

    Args:
        function_name (str): 照片函式的名稱
        job_id (str): 要處理的任務 ID
        is_repeated_submission (bool): 這次是不是重送（create 回 created: false，同一把 Idempotency-Key 先前已建立過任務）；
            重送代表先前至少有一次請求走到 dispatch，那次的派送可能已經送達，只是回應遺失

    Returns:
        RegularJobSubmission: 已確認是 ACCEPTED；結果不明是 BUSY（任務維持處理中）；
            重送時被確定拒絕也是 BUSY（不呼叫任何任務操作，任務維持處理中）；
            第一次提交被確定拒絕時呼叫 reject_dispatch，依它回報的下一步是 ACCEPTED 或 FAILED，它回錯誤代號時是 BUSY

    Raises:
        RuntimeError: reject_dispatch 回報的下一步不是 accepted 或 failed（程式有誤，不猜測）
    """
    failure = _invoke_extraction_worker(function_name, job_id)
    if failure is None:
        return RegularJobSubmission(SubmissionOutcome.ACCEPTED)
    # 先印紀錄，再做任何後續處理：reject_dispatch 讀寫 S3 時可能以例外結束，那時這一行已經印出
    _log_dispatch_failure(job_id, failure)
    if failure.kind == DispatchFailureKind.OUTCOME_UNKNOWN:
        return RegularJobSubmission(SubmissionOutcome.BUSY)
    if is_repeated_submission:
        # 重送時的確定拒絕只能證明這一次沒有排進佇列，先前的派送可能已經送達，所以比照結果不明：
        # 不呼叫 reject_dispatch，任務維持處理中，同一把 Idempotency-Key 再送一次會重新派送
        return RegularJobSubmission(SubmissionOutcome.BUSY)

    rejected = job_api.handle_request({"op": JobServiceOperation.REJECT_DISPATCH, "job_id": job_id}, None)
    if not rejected["ok"]:
        return _busy_from_rule_error(JobServiceOperation.REJECT_DISPATCH, rejected["error"])
    if rejected["next"] == JobSubmissionNext.ACCEPTED:
        return RegularJobSubmission(SubmissionOutcome.ACCEPTED)
    if rejected["next"] == JobSubmissionNext.FAILED:
        return _failed_submission(rejected["job"])
    raise RuntimeError(f"reject_dispatch 回報了不認得的下一步：{rejected['next']!r}")


def submit_regular_job(job_id: str, blog_url: str) -> RegularJobSubmission:
    """提交一個一般任務：建立（或讀回同一把 Idempotency-Key 的）任務，依任務服務回報的下一步決定要不要派送擷取 worker

    呼叫端要先檢查過請求：job_id 是小寫 UUID，blog_url 是 normalize_blog_url 的結果。
    create 仍然經過 jobs.api 的欄位檢查，欄位不合格時它回 bad_request，這裡一律當成忙碌。
    S3 的錯誤這類規則以外的例外不攔截，讓這次呼叫以函式錯誤結束。

    Args:
        job_id (str): 任務 ID，就是提交的 Idempotency-Key（小寫）
        blog_url (str): 正規化後的文章網址

    Returns:
        RegularJobSubmission: 提交的結果，路由層依它回應與印紀錄

    Raises:
        RuntimeError: EXTRACTION_FUNCTION_NAME 沒設定或是空字串（這時沒有建立任務，也沒有派送），
            或任務服務回報了不認得的下一步，或要派送時回報的 created 不是布林（程式有誤，不猜測）
    """
    function_name = _extraction_function_name()

    created = job_api.handle_request(
        {"op": JobServiceOperation.CREATE, "job_id": job_id, "blog_url": blog_url, "parser": _REGULAR_PARSER},
        None,
    )
    if not created["ok"]:
        return _answer_create_error(created["error"])
    if created["next"] == JobSubmissionNext.DISPATCH:
        return _dispatch_job(function_name, job_id, _is_repeated_submission(created))
    if created["next"] == JobSubmissionNext.ACCEPTED:
        return RegularJobSubmission(SubmissionOutcome.ACCEPTED)
    if created["next"] == JobSubmissionNext.FAILED:
        return _failed_submission(created["job"])
    raise RuntimeError(f"create 回報了不認得的下一步：{created['next']!r}")
