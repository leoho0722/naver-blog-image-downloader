"""背景 worker 的登記、分派、非同步自呼叫與同步呼叫

- 登記：每種 worker（例如 photos、package）以 @worker 裝飾它的處理函式，記進註冊表
- 分派：Lambda 收到非同步呼叫的事件後，dispatch 依 _worker_type 找到對應函式，
  並把事件與 Lambda context 一起交給它執行，而且只執行這個入口自己負責的類型，
  其他類型一律忽略並印出 worker_event_ignored 紀錄
- 自呼叫：invoke_async 讓 Lambda 以非同步方式呼叫自己，把 worker 排進背景執行
- 同步呼叫：invoke_sync 以同步方式呼叫另一支 Lambda 函式，等它回傳 JSON 物件
- 指名的非同步呼叫：invoke_async_by_name 以非同步方式呼叫指定名稱的 Lambda 函式，只確認事件已排進佇列
- 呼叫失敗：invoke_sync 與 invoke_async_by_name 呼叫失敗時，一律拋出 ServiceCallFailure（或它的子類別），
  以 kind 說明失敗的原因，呼叫端不必靠例外訊息的文字判斷
"""

import json
import re
from collections.abc import Callable, Set
from typing import Any

import boto3
import botocore.exceptions
from botocore.config import Config

import helper
from data_models import CallFailureKind

# 註冊表：worker 類型（例如 "photos"）對應到處理它的函式，由 @worker 寫入、由 dispatch 讀取；
# 處理函式接收兩個參數：事件 dict 與 Lambda context
_registry: dict[str, Callable[[dict, Any], None]] = {}

# 忽略事件時，要從事件裡抄進 worker_event_ignored 紀錄的識別碼欄位；
# 只抄這兩個，不記錄整個事件（事件可能帶 blog_url 等其他內容，紀錄只留識別碼）
_IGNORED_EVENT_ID_FIELDS = ("job_id", "package_id")

# 同步呼叫時，連上 Lambda 服務的預設逾時秒數（呼叫端可以用 connect_timeout_seconds 改成別的值）；連不上就不必久等，直接讓呼叫失敗
_SYNC_CONNECT_TIMEOUT_SECONDS = 5

# 同步呼叫時，等待被呼叫函式回應的逾時秒數；刻意短於 API Gateway 的 30 秒整合逾時，
# 這樣使用者已經收到逾時錯誤後，呼叫端不會還在白等
_SYNC_READ_TIMEOUT_SECONDS = 25

# 找出代理字元（U+D800 到 U+DFFF）的正規表示式：同步呼叫的內容含有它時不能以 UTF-8 編碼，
# _serialize_sync_payload 改用非 ASCII 字元全部跳脫的寫法
_SURROGATE_PATTERN = re.compile(r"[\ud800-\udfff]")

# 被呼叫函式執行失敗時，放進例外訊息的回應內容最多保留幾個字，避免整段錯誤堆疊灌爆日誌
_MAX_ERROR_DETAIL_CHARS = 500

# 非同步呼叫成功時，Lambda 回的 HTTP 狀態碼：202 代表事件已排進佇列；其他狀態碼都不是約定的回應
_ASYNC_ACCEPTED_STATUS_CODE = 202

# 確定被拒絕的 HTTP 狀態碼（比照 Go 的 isDefiniteRejectionStatus）：
# 400（請求無效）、403（權限不足）、404（函式不存在）、413（請求過大）；這四種重試也不會改變結果。
# 429（節流）、409（函式更新中）與 5xx 都可能因稍後重試而改變，不算確定拒絕
_DEFINITE_REJECTION_HTTP_STATUSES = frozenset({400, 403, 404, 413})

# 讀取逾時與連線逾時的 botocore 例外類別：呼叫失敗分類成 timeout。連線逾時是連線錯誤的子類別，所以逾時要先判斷
_TIMEOUT_ERROR_TYPES = (botocore.exceptions.ReadTimeoutError, botocore.exceptions.ConnectTimeoutError)

# 連不上 Lambda 服務或連線中途被中斷的 botocore 例外類別：呼叫失敗分類成 connection_error。
# 依序是：連線失敗（含無法解析的端點、SSL 錯誤、Proxy 錯誤）、連線在收到回應前被關閉、讀取回應內容的途中連線中斷
_CONNECTION_ERROR_TYPES = (
    botocore.exceptions.ConnectionError,
    botocore.exceptions.ConnectionClosedError,
    botocore.exceptions.ResponseStreamingError,
)

# 放進失敗資訊的 AWS 錯誤代碼長度上限（比照 Go 的 maxErrorCodeLength），超過就不記錄，避免把非預期的長文字寫進日誌
_MAX_ERROR_CODE_CHARS = 64

# 看起來像 AWS 錯誤代碼的寫法（比照 Go 的 safeErrorCode）：只有英數字、底線、句點與連字號，長度在上限內；
# 不符合就不放進失敗資訊，避免把帶有 ARN 等內容的說明文字寫進日誌
_SAFE_ERROR_CODE_PATTERN = re.compile(rf"[A-Za-z0-9_.\-]{{1,{_MAX_ERROR_CODE_CHARS}}}")


class ServiceCallFailure(Exception):
    """呼叫另一支 Lambda 函式失敗：沒有拿到被呼叫函式可以採信的回答

    invoke_sync 與 invoke_async_by_name 呼叫失敗時只拋出這一種例外（或它的子類別），呼叫端只看欄位判斷，
    不看例外訊息的文字（jobs.client 也會以子類別 ServiceInvocationError 回報「回答的形狀不對」與「錯誤代號不認得」）。
    例外的訊息只有函式名稱與失敗原因的白話說明，不含 AWS 回傳的錯誤說明
    （那段文字可能帶有角色 ARN 或帳號 ID）。

    保留底層例外：從 botocore 的例外包裝而來時，以 raise ... from error 保留它，
    取得方式是 error.__cause__（沒有底層例外時是 None）；只想要它的類別名稱（例如寫進紀錄的 error_type）
    直接讀 error_type。
    """

    def __init__(
        self,
        message: str,
        *,
        kind: CallFailureKind,
        error_code: str | None = None,
        error_http_status: int | None = None,
    ) -> None:
        """建立呼叫失敗的例外

        Args:
            message (str): 白話的失敗說明，帶函式名稱與失敗原因；不要放 AWS 回傳的錯誤說明
            kind (CallFailureKind): 失敗的分類，只能用關鍵字傳入
            error_code (str | None): AWS 錯誤代碼，沒有時是 None
            error_http_status (int | None): HTTP 狀態碼，沒有時是 None
        """
        super().__init__(message)
        # 失敗的分類，用來決定要不要重試與紀錄裡的 outcome
        self.kind = kind
        # AWS 錯誤帶的錯誤代碼（例如 AccessDeniedException）；不是 AWS 錯誤，或代碼沒通過字元與長度檢查時是 None
        self.error_code = error_code
        # AWS 錯誤帶的 HTTP 狀態碼；不是 AWS 錯誤時是 None，包括 Lambda 以 202 以外的狀態碼回應非同步呼叫
        self.error_http_status = error_http_status

    @property
    def is_definite_rejection(self) -> bool:
        """Lambda 是不是明確拒絕了這次呼叫（重試也不會成功）

        分類只依 kind 與 HTTP 狀態碼，不看例外訊息：kind 是 invoke_error，而且 HTTP 狀態碼是 400、403、404 或 413 才為真。
        節流（429）、函式更新中（409）、伺服器錯誤（5xx）、逾時、連線錯誤、狀態碼不明的錯誤與其他任何情況都是假，
        也就是「結果不明」，呼叫端不能因此把事情當成沒有發生。

        Returns:
            確定拒絕時為 True，其餘為 False
        """
        if self.kind != CallFailureKind.INVOKE_ERROR:
            return False
        return self.error_http_status in _DEFINITE_REJECTION_HTTP_STATUSES

    @property
    def error_type(self) -> str:
        """失敗的來源類型名稱，給紀錄的 error_type 欄位用

        有底層例外（__cause__）時是它的類別名稱（例如 ReadTimeoutError、ClientError），
        沒有底層例外時是這個例外自己的類別名稱（例如 ServiceCallFailure、ServiceInvocationError），
        比照 Go 記底層錯誤的型別。只回類別名稱，不含例外訊息。

        Returns:
            類別名稱
        """
        cause = self.__cause__
        return type(cause).__name__ if cause is not None else type(self).__name__


class ServiceThrottledError(ServiceCallFailure):
    """被呼叫的函式被 Lambda 節流（沒有可用的並行名額），這次呼叫沒有執行；kind 固定是 throttled

    與 ServiceInvocationError 各自獨立、互不繼承（兩者只共用基底的 ServiceCallFailure）：
    呼叫端可以只攔節流（例如轉成 HTTP 503），不會不小心連「函式執行出錯」也一起吞掉。
    """

    def __init__(self, message: str, *, error_code: str | None = None, error_http_status: int | None = None) -> None:
        """建立節流的例外

        Args:
            message (str): 白話的失敗說明
            error_code (str | None): AWS 錯誤代碼，沒有時是 None
            error_http_status (int | None): HTTP 狀態碼，沒有時是 None
        """
        super().__init__(
            message,
            kind=CallFailureKind.THROTTLED,
            error_code=error_code,
            error_http_status=error_http_status,
        )


class ServiceInvocationError(ServiceCallFailure):
    """同步呼叫的函式執行失敗，或回傳的內容不是預期的 JSON 物件

    kind 預設是 function_error；回傳的內容不是 JSON 物件時是 not_json_object。
    jobs.client 讀任務服務的回答時也用它：回答的形狀不對是 malformed_response，
    錯誤代號不認得是 unknown_error_code（這兩種都是 Lambda 呼叫成功之後，才發現回答不能採信）。
    與 ServiceThrottledError 各自獨立、互不繼承（兩者只共用基底的 ServiceCallFailure）。
    """

    def __init__(self, message: str, *, kind: CallFailureKind = CallFailureKind.FUNCTION_ERROR) -> None:
        """建立函式執行失敗或回應內容不對的例外

        Args:
            message (str): 白話的失敗說明
            kind (CallFailureKind): 失敗的分類，只能用關鍵字傳入；預設是 function_error
        """
        super().__init__(message, kind=kind)


def worker(worker_type: str) -> Callable[[Callable[[dict, Any], None]], Callable[[dict, Any], None]]:
    """裝飾器工廠：把函式登記為指定類型的背景 worker

    被裝飾的函式不會被包裝，登記後原樣回傳，所以仍然可以直接呼叫。
    被 dispatch 執行時，函式會收到兩個參數：事件 dict 與 Lambda context。
    同一個類型只能登記一次，重複登記會拋出 ValueError，避免兩個 worker 悄悄互相覆蓋。

    Args:
        worker_type (str): worker 類型，例如 "photos"、"package"，對應事件裡的 _worker_type

    Returns:
        裝飾器：接收 worker 函式，登記後回傳原函式
    """

    def decorator(handler: Callable[[dict, Any], None]) -> Callable[[dict, Any], None]:
        """把 handler 登記到註冊表，回傳原函式

        Args:
            handler (Callable[[dict, Any], None]): 處理該類型事件的函式，接收事件 dict 與 Lambda context

        Returns:
            原樣回傳的 handler

        Raises:
            ValueError: 同一個 worker 類型已經登記過
        """
        if worker_type in _registry:
            raise ValueError(f"worker 類型「{worker_type}」已經登記過，不能重複登記")
        _registry[worker_type] = handler
        return handler

    return decorator


def _log_ignored_event(event: dict, reason: str, worker_type: str | None, worker_types: Set[str]) -> None:
    """忽略一個 worker 事件時，印出一行 worker_event_ignored 紀錄，方便事後在日誌裡查到事件為什麼沒有被執行

    紀錄經 helper.log_event 印成一行純 JSON，不受 DEBUG_MODE 控制；欄位有：
    event（固定是 worker_event_ignored）、reason、worker_type、accepted_types，
    以及事件裡是字串的 job_id、package_id。紀錄裡的值只會是字串、字串陣列或 null，轉成 JSON 一定成功。

    Args:
        event (dict): 被忽略的事件；只從裡面抄識別碼，不記錄整個事件
        reason (str): 忽略的原因：invalid_type、not_accepted 或 not_registered
        worker_type (str | None): 事件的 worker 類型；事件的 _worker_type 不是字串時傳 None，紀錄裡就是 null
        worker_types (Set[str]): 這個入口負責的 worker 類型集合，由小到大排序後放進 accepted_types
    """
    entry = {
        "event": "worker_event_ignored",
        "reason": reason,
        "worker_type": worker_type,
        # 先轉成字串再排序：集合裡就算混了非字串的內容，排序與轉成 JSON 也不會拋錯
        "accepted_types": sorted(str(accepted_type) for accepted_type in worker_types),
    }
    for field in _IGNORED_EVENT_ID_FIELDS:
        value = event.get(field)
        # 識別碼只有字串才放進紀錄；其他型別（例如數字、清單）不記，欄位直接省略
        if isinstance(value, str):
            entry[field] = value
    helper.log_event(entry)


def dispatch(event: dict, worker_types: Set[str], context: Any) -> None:
    """依事件裡的 _worker_type 找到對應的 worker 函式並執行，但只執行這個入口負責的類型

    事件沒有帶 _worker_type 時，預設當成 photos（擷取 worker）處理；
    當成 photos 之後，一樣要 photos 在 worker_types 裡才會執行。
    類型不在 worker_types 裡，或是不認得的類型，忽略並印出 worker_event_ignored 紀錄：
    不寫入、不拋錯，回傳 None 就結束。紀錄是一行 JSON，不受 DEBUG_MODE 控制，reason 分三種：
    - invalid_type：事件有帶 _worker_type，但它不是字串（紀錄裡的 worker_type 是 null）
    - not_accepted：類型是字串，但不在 worker_types 裡
    - not_registered：類型在 worker_types 裡，但沒有任何已載入的 worker 模組登記它
    執行 worker 時不印這行紀錄，改以 handler(event, context) 呼叫，把 Lambda context 原樣交給 worker；
    worker_types 誤傳成字串是呼叫端寫錯，拋出 TypeError，也不印。

    註冊表是同一個行程共用的，只靠「有沒有匯入某個 worker 模組」決定會不會執行，
    可能讓不該執行的入口跑到別人的 worker；所以由每個入口明列自己負責的類型。

    Args:
        event (dict): 非同步自呼叫收到的事件，含 _async_worker 與 _worker_type 等欄位
        worker_types (Set[str]): 這個入口負責的 worker 類型集合，例如照片函式是 {"photos"}、打包服務函式是 {"package"}。
            必填、沒有預設值，每個入口都得明確列出；空集合代表什麼都不執行。
            不能傳字串（"photos" 會被當成逐字元比對），傳了會拋出 TypeError
        context: Lambda context，原樣交給 worker 函式，
            擷取 worker 用它的 get_remaining_time_in_millis() 算出完成期限

    Raises:
        TypeError: worker_types 是字串而不是類型集合
    """
    if isinstance(worker_types, str):
        raise TypeError("worker_types 必須是 worker 類型的集合（例如 {'photos'}），不能是字串")
    worker_type = event.get("_worker_type", "photos")
    # 類型不是字串（例如手動組出的事件帶了清單）時一定不認得，忽略並印出紀錄，避免查表時拋出 TypeError；
    # 紀錄裡的 worker_type 記成 None（JSON 的 null），不把非字串的內容原樣寫進日誌
    if not isinstance(worker_type, str):
        _log_ignored_event(event, "invalid_type", None, worker_types)
        return
    if worker_type not in worker_types:
        _log_ignored_event(event, "not_accepted", worker_type, worker_types)
        return
    handler = _registry.get(worker_type)
    if handler is None:
        _log_ignored_event(event, "not_registered", worker_type, worker_types)
        return
    handler(event, context)


def invoke_async(context, worker_type: str, payload: dict) -> None:
    """讓這支 Lambda 以非同步方式呼叫自己，把指定類型的 worker 排進背景執行

    每次呼叫都重新建立 Lambda client，不在模組載入時建立。事件內容依序是
    _async_worker、_worker_type，接著才是 payload 的欄位。目前只有打包服務用它派送打包 worker。

    Args:
        context: Lambda context，取 invoked_function_arn 當作要呼叫的函式
        worker_type (str): worker 類型，例如 "photos"、"package"，寫入事件的 _worker_type
        payload (dict): 交給 worker 的欄位，例如 job_id、blog_url
    """
    boto3.client("lambda").invoke(
        FunctionName=context.invoked_function_arn,
        InvocationType="Event",
        Payload=json.dumps({"_async_worker": True, "_worker_type": worker_type, **payload}),
    )


def _safe_error_code(raw_code: object) -> str | None:
    """只放行看起來像 AWS 錯誤代碼的字串，其他一律回傳 None

    Args:
        raw_code (object): botocore 錯誤回應裡的 Error.Code，型別不一定是字串

    Returns:
        通過字元與長度檢查的錯誤代碼；不是字串、空字串、含其他字元或太長時是 None
    """
    if isinstance(raw_code, str) and _SAFE_ERROR_CODE_PATTERN.fullmatch(raw_code):
        return raw_code
    return None


def _safe_http_status(raw_status: object) -> int | None:
    """只放行整數的 HTTP 狀態碼（布林值不算），其他一律回傳 None

    Args:
        raw_status (object): botocore 錯誤回應裡的 ResponseMetadata.HTTPStatusCode，型別不一定是整數

    Returns:
        整數的狀態碼；不是整數時是 None
    """
    if isinstance(raw_status, int) and not isinstance(raw_status, bool):
        return raw_status
    return None


def _aws_error_details(error: Exception) -> tuple[str | None, int | None]:
    """從 botocore 的 ClientError 取出 AWS 錯誤代碼與 HTTP 狀態碼，其他例外沒有這兩項

    只讀錯誤回應裡的欄位，不看例外訊息；欄位不一定齊全、型別也不一定對，都要檢查，通不過的一律當作沒有。

    Args:
        error (Exception): botocore 拋出的例外；只有 ClientError 帶有錯誤回應，其他例外一律沒有

    Returns:
        (錯誤代碼, HTTP 狀態碼)，沒有或通不過檢查的項目是 None
    """
    if not isinstance(error, botocore.exceptions.ClientError):
        return None, None
    # ClientError.response 是 botocore 組好的錯誤回應，形狀是 {"Error": {...}, "ResponseMetadata": {...}}
    response = error.response if isinstance(error.response, dict) else {}
    error_code = None
    error_http_status = None
    error_detail = response.get("Error")
    if isinstance(error_detail, dict):
        error_code = _safe_error_code(error_detail.get("Code"))
    response_metadata = response.get("ResponseMetadata")
    if isinstance(response_metadata, dict):
        error_http_status = _safe_http_status(response_metadata.get("HTTPStatusCode"))
    return error_code, error_http_status


def _throttled_failure(function_name: str, error: Exception) -> ServiceThrottledError:
    """把 Lambda 的節流錯誤（TooManyRequestsException）轉成 ServiceThrottledError

    Args:
        function_name (str): 被呼叫的函式名稱，只放進失敗的說明
        error (Exception): client.exceptions.TooManyRequestsException 的例外；真的 botocore 例外會帶錯誤代碼與狀態碼

    Returns:
        節流的失敗；呼叫端要以 raise ... from error 拋出，底層例外才會留在 __cause__
    """
    error_code, error_http_status = _aws_error_details(error)
    return ServiceThrottledError(
        f"函式「{function_name}」被節流，暫時無法呼叫",
        error_code=error_code,
        error_http_status=error_http_status,
    )


def _failure_from_aws_error(function_name: str, error: Exception) -> ServiceCallFailure:
    """把 botocore 拋出的呼叫錯誤依例外類別分類成 ServiceCallFailure

    只看例外的類別與錯誤回應裡的欄位（錯誤代碼、HTTP 狀態碼），不看例外訊息的文字。
    分類順序（連線逾時是連線錯誤的子類別，所以逾時要先判斷）：
    - 讀取逾時、連線逾時：timeout
    - 連不上 Lambda 服務、連線在收到回應前被關閉、讀取回應內容的途中連線中斷：connection_error
    - 其他 AWS 錯誤（例如 ClientError 與 botocore 的其他錯誤）：invoke_error，ClientError 帶錯誤代碼與 HTTP 狀態碼

    Args:
        function_name (str): 被呼叫的函式名稱，只放進失敗的說明
        error (Exception): botocore 的 ClientError 或 BotoCoreError（含它們的子類別）

    Returns:
        分類好的失敗；呼叫端要以 raise ... from error 拋出，底層例外才會留在 __cause__
    """
    if isinstance(error, _TIMEOUT_ERROR_TYPES):
        return ServiceCallFailure(
            f"函式「{function_name}」等不到回應（逾時），不確定它有沒有執行",
            kind=CallFailureKind.TIMEOUT,
        )
    if isinstance(error, _CONNECTION_ERROR_TYPES):
        return ServiceCallFailure(
            f"函式「{function_name}」連線失敗，不確定它有沒有執行",
            kind=CallFailureKind.CONNECTION_ERROR,
        )

    error_code, error_http_status = _aws_error_details(error)
    details = []
    if error_code is not None:
        details.append(f"錯誤代碼 {error_code}")
    if error_http_status is not None:
        details.append(f"HTTP {error_http_status}")
    suffix = f"（{'，'.join(details)}）" if details else ""
    return ServiceCallFailure(
        f"函式「{function_name}」呼叫失敗{suffix}",
        kind=CallFailureKind.INVOKE_ERROR,
        error_code=error_code,
        error_http_status=error_http_status,
    )


def _require_positive_integer(name: str, value: object) -> None:
    """檢查呼叫設定（逾時秒數、嘗試次數）是不小於 1 的整數；不是就是呼叫端寫錯，在建立 Lambda client 之前就讓它失敗

    布林值在 Python 是整數的子類別，也要擋掉，否則 True 會悄悄變成 1。

    Args:
        name (str): 參數名稱，放進錯誤訊息
        value (object): 呼叫端傳入的值

    Raises:
        ValueError: 不是不小於 1 的整數
    """
    if isinstance(value, bool) or not isinstance(value, int) or value < 1:
        raise ValueError(f"{name} 必須是不小於 1 的整數，收到 {value!r}")


def _serialize_sync_payload(payload: dict) -> str:
    """把同步呼叫的事件內容序列化成要送給 Lambda 的 JSON 文字

    中文、韓文、表情符號這類非 ASCII 字元直接以 UTF-8 送出，不寫成 \\uXXXX 跳脫，也不留多餘的空白：
    跳脫會讓每個字元從 3 到 4 個位元組變成 6 到 12 個位元組。目前會經過這裡的同步呼叫是 jobs/client.py 的
    get_packageable、claim 與 save_extraction_log，其中 save_extraction_log 帶的擷取 log 有中文說明，內容最大；
    事件愈大，跳脫之後愈容易超過 Lambda 同步呼叫的上限（6 MB），Lambda 就以 RequestEntityTooLargeException 拒絕，
    呼叫端拿不到任務服務的回答。
    內容含有落單的代理字元（例如 JSON 跳脫 \\ud800 解析出來的字元）時，它不能以 UTF-8 編碼，
    這時退回原本的寫法（非 ASCII 字元一律跳脫），送出的內容和以前相同，不會因為編碼而失敗。

    Args:
        payload (dict): 交給被呼叫函式的事件內容

    Returns:
        要放進 Payload 的 JSON 文字；被呼叫端解析之後的內容和 payload 相同
    """
    text = json.dumps(payload, ensure_ascii=False, separators=(",", ":"))
    # botocore 送出前會把文字以 UTF-8 編碼，編不了的只有代理字元（U+D800 到 U+DFFF）；
    # 以正規表示式找它，不必為了檢查另外編碼出一份和內容一樣大的位元組（最多約 6 MB）
    if _SURROGATE_PATTERN.search(text):
        return json.dumps(payload)
    return text


def invoke_sync(
    function_name: str,
    payload: dict,
    *,
    read_timeout_seconds: int = _SYNC_READ_TIMEOUT_SECONDS,
    connect_timeout_seconds: int = _SYNC_CONNECT_TIMEOUT_SECONDS,
) -> dict:
    """以同步方式呼叫另一支 Lambda 函式，等它回傳 JSON 物件

    只呼叫一次，不重試：被呼叫的操作可能不能重複執行（例如每次都會建立新的打包文件）。
    所以 Lambda client 以明確的設定建立：
    - 總嘗試次數 1：關閉 SDK 自己對節流、5xx 與連線錯誤的重試
    - 連線逾時與讀取逾時預設用上面的常數，不採 SDK 預設的 60 秒讀取逾時
    每次呼叫都重新建立 Lambda client，不在模組載入時建立（與 invoke_async 相同）。

    呼叫失敗一律拋出 ServiceCallFailure 或它的子類別（kind 對照見 data_models.CallFailureKind）：
    節流是 ServiceThrottledError，函式執行失敗與回應內容不是 JSON 物件是 ServiceInvocationError，
    逾時、連線錯誤與其他 AWS 錯誤是 ServiceCallFailure 本身，底層的 botocore 例外在 __cause__。
    不是 botocore 的例外（程式寫錯、不認得的例外）不攔截，原樣往外拋。

    Args:
        function_name (str): 要呼叫的函式名稱或 ARN
        payload (dict): 交給被呼叫函式的事件內容，以 _serialize_sync_payload 序列化成 JSON（非 ASCII 字元不跳脫）
        read_timeout_seconds (int): 等待被呼叫函式回應的秒數，只能用關鍵字傳入；預設 25 秒，必須是不小於 1 的整數。
            被呼叫端自己又會同步呼叫別的函式時（打包服務呼叫任務服務），內層要傳比外層短的值，
            內層才會在外層放棄等待之前先結束
        connect_timeout_seconds (int): 連上 Lambda 服務的逾時秒數，只能用關鍵字傳入；預設 5 秒，必須是不小於 1 的整數。
            擷取 worker 保存 log 時傳 1 秒：連不上就趕快放棄，不拖慢逾時處理

    Returns:
        被呼叫函式回傳的 JSON 物件（dict）

    Raises:
        ValueError: 兩個逾時秒數其中一個不是不小於 1 的整數（呼叫端寫錯，不會呼叫 Lambda）
        ServiceThrottledError: 被呼叫的函式被 Lambda 節流，這次呼叫沒有執行（kind 是 throttled）
        ServiceInvocationError: 被呼叫的函式執行失敗（回應帶 FunctionError，kind 是 function_error），
            或回傳的內容不是 JSON 物件（kind 是 not_json_object）
        ServiceCallFailure: 讀取或連線逾時（timeout）、連不上 Lambda 服務（connection_error），
            或其他 AWS 錯誤（invoke_error，帶錯誤代碼與 HTTP 狀態碼）
    """
    _require_positive_integer("connect_timeout_seconds", connect_timeout_seconds)
    _require_positive_integer("read_timeout_seconds", read_timeout_seconds)
    client = boto3.client(
        "lambda",
        config=Config(
            retries={"total_max_attempts": 1},
            connect_timeout=connect_timeout_seconds,
            read_timeout=read_timeout_seconds,
        ),
    )
    try:
        response = client.invoke(
            FunctionName=function_name,
            InvocationType="RequestResponse",
            Payload=_serialize_sync_payload(payload),
        )
        # 回應內容是可讀取的串流（bytes）；讀取時也可能逾時或連線中斷，所以和呼叫放在同一個 try 裡
        raw = response["Payload"].read()
    except client.exceptions.TooManyRequestsException as error:
        # 以 client 自己的例外類別辨識節流，不必匯入 botocore 的 ClientError 子類別
        raise _throttled_failure(function_name, error) from error
    except (botocore.exceptions.ClientError, botocore.exceptions.BotoCoreError) as error:
        # 逾時、連線錯誤與其他 AWS 錯誤依例外類別分類；不是 botocore 的例外不攔截
        raise _failure_from_aws_error(function_name, error) from error

    # 回應內容以 replace 解碼，內容不是合法文字時也不會在組錯誤訊息時再出錯；
    # 放進例外訊息的回應內容只留前段，方便查日誌又不會太長
    detail = raw.decode("utf-8", errors="replace")[:_MAX_ERROR_DETAIL_CHARS]

    # 函式自己執行失敗時，Lambda 仍回 200，錯誤說明放在回應內容，並以 FunctionError 標記
    function_error = response.get("FunctionError")
    if function_error:
        raise ServiceInvocationError(f"函式「{function_name}」執行失敗（{function_error}）：{detail}")

    try:
        result = json.loads(raw)
    except ValueError as error:
        # JSONDecodeError 與 UnicodeDecodeError 都是 ValueError：內容不是 JSON，或不是合法的 UTF-8 文字
        raise ServiceInvocationError(
            f"函式「{function_name}」的回應不是 JSON：{detail}",
            kind=CallFailureKind.NOT_JSON_OBJECT,
        ) from error
    if not isinstance(result, dict):
        raise ServiceInvocationError(
            f"函式「{function_name}」的回應不是 JSON 物件：{detail}",
            kind=CallFailureKind.NOT_JSON_OBJECT,
        )
    return result


def invoke_async_by_name(
    function_name: str,
    payload: dict,
    *,
    max_attempts: int = 1,
    connect_timeout_seconds: int = 2,
    read_timeout_seconds: int = 3,
) -> None:
    """以非同步方式（InvocationType: Event）呼叫指定名稱的 Lambda 函式，只確認事件已排進佇列

    與 invoke_async 的差別：invoke_async 只能讓這支函式呼叫它自己，這裡可以指定任何函式名稱或 ARN，
    而且呼叫失敗時拋出 ServiceCallFailure，讓呼叫端依 kind 判斷是「確定被拒絕」還是「結果不明」。

    預設只呼叫一次、不重試（和 Go 的 aws.NopRetryer 一致）：重送可能讓同一個事件被排進佇列兩次。
    需要容忍暫時性錯誤的呼叫端（例如寫回結果）可以傳 max_attempts 加大。
    Lambda client 以 botocore.config.Config 建立：retries 的總嘗試次數是 max_attempts、模式是 standard，
    加上連線與讀取逾時；每次呼叫才建立 Lambda client，不在模組載入時建立。

    狀態碼是 202 才算成功；其他狀態碼不是約定的回應，視為 malformed_response（這時不知道事件有沒有排進佇列）。
    收到的狀態碼只寫在例外的說明裡，不放進 error_http_status：那個欄位只代表 AWS 錯誤帶的狀態碼，和 Go 相同。
    其他失敗的分類同 invoke_sync：節流是 ServiceThrottledError，逾時、連線錯誤與其他 AWS 錯誤是 ServiceCallFailure。
    不是 botocore 的例外（程式寫錯、不認得的例外）不攔截，原樣往外拋。

    Args:
        function_name (str): 要呼叫的函式名稱或 ARN
        payload (dict): 交給被呼叫函式的事件內容，會序列化成 JSON
        max_attempts (int): 總嘗試次數（第一次加上重試），只能用關鍵字傳入；預設 1，只呼叫一次。必須是不小於 1 的整數
        connect_timeout_seconds (int): 連上 Lambda 服務的逾時秒數，只能用關鍵字傳入；預設 2 秒，必須是不小於 1 的整數
        read_timeout_seconds (int): 等待 Lambda 服務回應的逾時秒數，只能用關鍵字傳入；預設 3 秒，必須是不小於 1 的整數

    Raises:
        ValueError: max_attempts 或兩個逾時秒數其中一個不是不小於 1 的整數（呼叫端寫錯，不會呼叫 Lambda）
        ServiceThrottledError: 被呼叫的函式被 Lambda 節流，這次呼叫沒有執行（kind 是 throttled）
        ServiceCallFailure: 讀取或連線逾時（timeout）、連不上 Lambda 服務（connection_error）、
            其他 AWS 錯誤（invoke_error，帶錯誤代碼與 HTTP 狀態碼），或狀態碼不是 202（malformed_response）
    """
    _require_positive_integer("max_attempts", max_attempts)
    _require_positive_integer("connect_timeout_seconds", connect_timeout_seconds)
    _require_positive_integer("read_timeout_seconds", read_timeout_seconds)
    # 先序列化：事件內容無法轉成 JSON 是呼叫端寫錯，不必建立 client 就讓它失敗
    body = json.dumps(payload)
    client = boto3.client(
        "lambda",
        config=Config(
            retries={"total_max_attempts": max_attempts, "mode": "standard"},
            connect_timeout=connect_timeout_seconds,
            read_timeout=read_timeout_seconds,
        ),
    )
    try:
        response = client.invoke(
            FunctionName=function_name,
            InvocationType="Event",
            Payload=body,
        )
    except client.exceptions.TooManyRequestsException as error:
        raise _throttled_failure(function_name, error) from error
    except (botocore.exceptions.ClientError, botocore.exceptions.BotoCoreError) as error:
        raise _failure_from_aws_error(function_name, error) from error

    status_code = response.get("StatusCode")
    if status_code != _ASYNC_ACCEPTED_STATUS_CODE:
        # boto3 遇到錯誤狀態碼通常會直接拋出 ClientError；走到這裡代表回應不是約定的 202，不知道事件有沒有排進佇列
        raise ServiceCallFailure(
            f"函式「{function_name}」的非同步呼叫回了非預期的狀態碼（{status_code!r}），不確定事件有沒有排進佇列",
            kind=CallFailureKind.MALFORMED_RESPONSE,
        )
