"""一般任務的提交流程：建立任務、派送擷取 worker、記錄派送被確定拒絕，回傳具型別的結果給路由層

路由層（routes/jobs.py 的 POST /api/photos）檢查完請求之後，只呼叫這個模組的 submit_regular_job，
再把回傳的結果轉成 HTTP 回應與紀錄；路由層不解讀內部 API 的 dict，也不直接呼叫 jobs.api、jobs.service 與 workers。
之後若有第二個入口要建立一般任務（例如重新派送），可以直接重用這裡的流程。

流程（比照 Go 後端的提交入口）：
1. 讀環境變數 EXTRACTION_FUNCTION_NAME（照片函式的名稱，擷取 worker 在那裡執行）。沒設定或是空字串時拋出 RuntimeError，
   而且這時還沒有呼叫任何任務操作，所以不會建立任務，也不會派送。
2. 經 jobs.api.handle_request 在同一個行程呼叫 create（parser 是 regular）：經過內部 API 的欄位檢查，不會繞過它。
   依 create 回報的下一步（next）：dispatch 就派送，accepted 回已受理，failed 回已保存的失敗；
   請求與已保存的任務不符（conflict）與其他錯誤代號各有自己的結果。
3. 派送：以 workers.invoke_async_by_name 非同步呼叫照片函式，事件是
   {"_async_worker": true, "_worker_type": "photos", "job_id": <任務 ID>}，不帶文章網址，worker 認領任務時才取得網址。
   只呼叫一次，關閉 AWS SDK 自己的重試。派送結果分三類：
   - 已確認（狀態碼 202）：回已受理。不呼叫 confirm_dispatch：一般任務在 worker 認領之前都算沒有受理，
     同一把 Idempotency-Key 重送時 create 會回 dispatch，再派送一次，第二個 worker 的 claim 會得到 already_claimed 而結束。
   - 確定拒絕（ServiceCallFailure.is_definite_rejection 為真）：呼叫 reject_dispatch，依它回報的下一步回已受理或已保存的失敗；
     它回錯誤代號時回忙碌。
   - 結果不明（其他所有 ServiceCallFailure，以及任何其他例外）：不呼叫任務操作，任務維持處理中，回忙碌；
     同一把 Idempotency-Key 再送一次時會重新派送。

只匯入 workers、jobs.api、data_models 與標準函式庫；不可以匯入 jobs.service 與 jobs.repository（任務規則一律經 jobs.api），
而且 jobs.api 不可以反過來匯入這個模組，避免循環，由 tests/test_architecture_boundaries.py 看守。
這個模組不碰 HTTP：狀態碼、錯誤訊息與紀錄都由路由層決定。
"""

import os
from dataclasses import dataclass
from enum import StrEnum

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


class SubmissionOutcome(StrEnum):
    """一般任務提交的結果種類：路由層依它決定 HTTP 回應

    Attributes:
        ACCEPTED: 任務已受理（新建立並派送成功、重送時任務已經受理或已完成，或派送被拒絕但任務其實已受理），回 202
        FAILED: 任務已失敗（重送時任務已失敗或已逾時，或派送被確定拒絕而任務標成失敗），回 500 與保存的失敗說明
        CONFLICT: 同一把 Idempotency-Key 已綁定其他任務或其他文章，回 409
        BUSY: 暫時無法處理，回可重試的 503（任務服務回了其他錯誤代號，或派送結果不明）
    """

    ACCEPTED = "accepted"
    FAILED = "failed"
    CONFLICT = "conflict"
    BUSY = "busy"


class ConflictField(StrEnum):
    """create 回 conflict 時，和已保存的任務不符的欄位

    Attributes:
        PARSER: 已保存的任務是另一種 parser（例如 AI 任務），代表這把 Idempotency-Key 已綁定其他任務
        BLOG_URL: 已保存的任務是另一篇文章，代表這把 Idempotency-Key 已用於另一篇文章
    """

    PARSER = "parser"
    BLOG_URL = "blog_url"


class DispatchFailureKind(StrEnum):
    """派送擷取 worker 沒有被確認時的種類，值就是 dispatch_failure 紀錄的 failure_kind 欄位

    Attributes:
        REJECTED: Lambda 確定拒絕了這次呼叫（權限不足、函式不存在、請求無效或過大），重試也不會成功
        OUTCOME_UNKNOWN: 無法確定事件有沒有送達（逾時、連線錯誤、節流、函式更新中、服務端錯誤、狀態碼不是 202，或任何無法分類的例外）
    """

    REJECTED = "rejected"
    OUTCOME_UNKNOWN = "outcome_unknown"


@dataclass(frozen=True)
class DispatchFailure:
    """一次沒有被確認的派送：路由層據此印 dispatch_failure 紀錄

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
    - ACCEPTED：不帶任何欄位；任務是在派送被拒絕之後才發現已受理時，dispatch_failure 有值
    - FAILED：failure_message 是要回給使用者的失敗說明；派送被確定拒絕而任務標成失敗時，dispatch_failure 有值
    - CONFLICT：conflict_field 是不符的欄位
    - BUSY：二選一。任務服務回了其他錯誤代號時，job_service_operation 與 job_service_outcome 有值
      （reject_dispatch 的錯誤另外帶 dispatch_failure）；派送結果不明時，只有 dispatch_failure 有值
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
    # 派送沒有被確認時的失敗資訊（確定拒絕或結果不明）；派送已確認，或這次沒有派送時是 None
    dispatch_failure: DispatchFailure | None = None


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
    errors = result.get("errors")
    if isinstance(errors, list):
        for message in errors:
            if isinstance(message, str) and message.strip():
                return message
    error = result.get("error")
    if isinstance(error, str) and error.strip():
        return error
    return None


def _failed_submission(job: dict, dispatch_failure: DispatchFailure | None = None) -> RegularJobSubmission:
    """組出「任務已失敗」的結果：失敗說明取任務保存的第一則可顯示的說明，沒有時用通用說明

    Args:
        job (dict): create 或 reject_dispatch 回傳的任務文件
        dispatch_failure (DispatchFailure | None): 派送被確定拒絕時的失敗資訊；沒有派送失敗時是 None

    Returns:
        RegularJobSubmission: outcome 是 FAILED 的結果
    """
    message = _first_displayable_message(job) or FAILED_JOB_FALLBACK_MESSAGE
    return RegularJobSubmission(SubmissionOutcome.FAILED, failure_message=message, dispatch_failure=dispatch_failure)


def _busy_from_rule_error(
    operation: JobServiceOperation, error: dict, dispatch_failure: DispatchFailure | None = None
) -> RegularJobSubmission:
    """組出「任務服務回了錯誤代號」的忙碌結果：記下出錯的操作與錯誤代號，路由層回可重試的 503

    Args:
        operation (JobServiceOperation): 出錯的操作
        error (dict): 內部 API 回傳值裡的 error 物件，code 是 JobServiceErrorCode 的其中一個值
        dispatch_failure (DispatchFailure | None): 出錯的操作是 reject_dispatch 時，它之前的派送失敗資訊；其他情況是 None

    Returns:
        RegularJobSubmission: outcome 是 BUSY 的結果
    """
    return RegularJobSubmission(
        SubmissionOutcome.BUSY,
        job_service_operation=operation,
        job_service_outcome=JobServiceErrorCode(error["code"]),
        dispatch_failure=dispatch_failure,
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


def _dispatch_job(function_name: str, job_id: str) -> RegularJobSubmission:
    """派送擷取 worker，並依派送結果組出提交結果

    Args:
        function_name (str): 照片函式的名稱
        job_id (str): 要處理的任務 ID

    Returns:
        RegularJobSubmission: 已確認是 ACCEPTED；結果不明是 BUSY（任務維持處理中）；
            確定拒絕時呼叫 reject_dispatch，依它回報的下一步是 ACCEPTED 或 FAILED，它回錯誤代號時是 BUSY

    Raises:
        RuntimeError: reject_dispatch 回報的下一步不是 accepted 或 failed（程式有誤，不猜測）
    """
    failure = _invoke_extraction_worker(function_name, job_id)
    if failure is None:
        return RegularJobSubmission(SubmissionOutcome.ACCEPTED)
    if failure.kind == DispatchFailureKind.OUTCOME_UNKNOWN:
        return RegularJobSubmission(SubmissionOutcome.BUSY, dispatch_failure=failure)

    rejected = job_api.handle_request({"op": JobServiceOperation.REJECT_DISPATCH, "job_id": job_id}, None)
    if not rejected["ok"]:
        return _busy_from_rule_error(JobServiceOperation.REJECT_DISPATCH, rejected["error"], failure)
    if rejected["next"] == JobSubmissionNext.ACCEPTED:
        return RegularJobSubmission(SubmissionOutcome.ACCEPTED, dispatch_failure=failure)
    if rejected["next"] == JobSubmissionNext.FAILED:
        return _failed_submission(rejected["job"], failure)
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
            或任務服務回報了不認得的下一步（程式有誤，不猜測）
    """
    function_name = _extraction_function_name()

    created = job_api.handle_request(
        {"op": JobServiceOperation.CREATE, "job_id": job_id, "blog_url": blog_url, "parser": _REGULAR_PARSER},
        None,
    )
    if not created["ok"]:
        return _answer_create_error(created["error"])
    if created["next"] == JobSubmissionNext.DISPATCH:
        return _dispatch_job(function_name, job_id)
    if created["next"] == JobSubmissionNext.ACCEPTED:
        return RegularJobSubmission(SubmissionOutcome.ACCEPTED)
    if created["next"] == JobSubmissionNext.FAILED:
        return _failed_submission(created["job"])
    raise RuntimeError(f"create 回報了不認得的下一步：{created['next']!r}")
