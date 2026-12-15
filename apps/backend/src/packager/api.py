"""打包服務的內部 API：把 Lambda 直接呼叫的請求交給打包規則，再把結果整理成固定格式的回傳值

這個模組只決定「請求長什麼樣子、結果與規則失敗怎麼回報」，不含打包規則（交給 packager.service），
也不直接碰 S3。回傳值一律是能直接序列化成 JSON 的 dict：

- 請求 {"op": "request_package", "job_id": ..., "indices": ...}：成功回 {"ok": True, "cached": ..., "package": ...}
- 請求 {"op": "get_package", "package_id": ...}：成功回 {"ok": True, "package": ...}
- 規則失敗（indices 格式錯誤、任務不存在、任務不能打包、AI 任務資料格式錯誤、打包不存在）：
  回 {"ok": False, "error": {"code": ..., "message": ..., "retryable": False}}
- 任務服務被節流（沒有並行名額）：request_package 回 unavailable，
  {"ok": False, "error": {"code": "unavailable", "message": ..., "retryable": True}}；
  這時沒有查快取、沒有建立打包、沒有派送 worker。unavailable 是唯一 retryable 為 True 的代號，
  因為稍後重送同一個請求有機會成功；其他代號的 retryable 都是 False
- 無法辨識的請求（不是物件、沒有 op、不認得的 op、缺少識別碼）：回 bad_request，不讀寫 S3

其他例外（例如 S3 的 AccessDenied，或任務服務執行失敗、回傳的內容不是預期的形狀）不攔截，
讓這次呼叫以函式錯誤結束，呼叫端與錯誤監控才看得到。
這個模組不能匯入 routes 或 response_builder：HTTP 狀態碼只由 routes 層決定（照片函式的 routes.photos 與打包服務的 routes.packages 都經 routes.package_responses 對應狀態碼）。
"""

from dataclasses import asdict
from typing import Any

import helper
from data_models import PackagerErrorCode, PackagerOperation
from jobs.errors import JobNotFoundError, JobNotReadyError, MalformedJobError
from packager import service
from workers import ServiceThrottledError

# 錯誤訊息：indices 不是整數陣列時回給使用者看的訊息
_INVALID_INDICES_MESSAGE = "照片選擇格式錯誤，請重新選擇照片後再試一次。"

# 錯誤訊息：找不到指定的任務
_JOB_NOT_FOUND_MESSAGE = "任務不存在"

# 錯誤訊息：找不到指定的打包任務
_PACKAGE_NOT_FOUND_MESSAGE = "打包任務不存在"

# 錯誤訊息：內部請求無法辨識；這是內部錯誤，不是給使用者看的訊息
_BAD_REQUEST_MESSAGE = "無法辨識的打包服務請求"


def _is_non_empty_string(value: Any) -> bool:
    """判斷一個值是不是非空字串：識別碼只接受這種值，數字、清單、None 與空字串都不行

    Args:
        value (Any): 請求裡的識別碼

    Returns:
        bool: 是非空字串時為 True
    """
    return isinstance(value, str) and value != ""


def _error(code: PackagerErrorCode, message: str, *, retryable: bool = False) -> dict:
    """組出規則失敗的回傳值

    retryable 預設是 False：多數失敗是請求內容或已保存的狀態造成的，原樣重送不會成功；
    只有 unavailable 會明確指定成 True。

    Args:
        code (PackagerErrorCode): 錯誤代號；它是 StrEnum，序列化成 JSON 時就是代號字串本身
        message (str): 錯誤訊息
        retryable (bool): 呼叫端稍後重送同一個請求有沒有機會成功；只能用關鍵字傳入

    Returns:
        dict: {"ok": False, "error": {"code": ..., "message": ..., "retryable": ...}}
    """
    return {"ok": False, "error": {"code": code, "message": message, "retryable": retryable}}


def _package_payload(view: service.PackageView) -> dict:
    """把打包任務的樣貌轉成回傳值裡的打包內容

    只有 PackageView 的六個欄位：package_id、status、download_url、file_count、file_size、error。
    不適用的欄位照 PackageView 的預設值：download_url 與 error 是 None，file_count 與 file_size 是 0。

    Args:
        view (service.PackageView): 打包任務對外呈現的樣貌

    Returns:
        dict: 能直接序列化成 JSON 的打包內容
    """
    return asdict(view)


def _request_package(job_id: str, indices: Any, context) -> dict:
    """處理 request_package：交給打包規則，並把規則失敗對應成錯誤代號

    indices 原樣交給打包規則，格式驗證由打包規則做；沒帶時是 None，代表打包全部照片。
    只攔截任務服務被節流這一種服務層的失敗；任務服務執行失敗、回傳的內容不對、環境變數沒設定等其他例外
    都不攔截，讓這次呼叫以函式錯誤結束。

    Args:
        job_id (str): 原始任務 ID，已確認是非空字串
        indices (Any): 請求裡的 indices，可能是任何 JSON 值
        context: Lambda context，打包規則用它的 invoked_function_arn 派送打包 worker

    Returns:
        dict: 成功時是 {"ok": True, "cached": ..., "package": ...}，規則失敗時是錯誤回傳值
    """
    try:
        result = service.request_package(job_id, indices, context)
    except service.InvalidIndicesError:
        return _error(PackagerErrorCode.INVALID, _INVALID_INDICES_MESSAGE)
    except JobNotFoundError:
        return _error(PackagerErrorCode.NOT_FOUND, _JOB_NOT_FOUND_MESSAGE)
    except JobNotReadyError as error:
        # 任務尚未完成或已失敗（AI 任務含逾期收斂一直被搶先），依任務種類與已保存的狀態決定訊息
        return _error(PackagerErrorCode.NOT_READY, service.rejection_message(error.status, is_ai=error.is_ai))
    except MalformedJobError as error:
        # 任務文件的 AI 欄位無法解析（例如 expires_at）：不查快取、不派送 worker，也不回傳打包狀態
        helper.debug_print(f"任務 {job_id} 的 AI 欄位格式錯誤: {error}")
        return _error(PackagerErrorCode.MALFORMED, service.AI_PACKAGE_MALFORMED_MESSAGE)
    except ServiceThrottledError as error:
        # 任務服務沒有並行名額，這次呼叫沒有執行：不查快取、不建立打包、不派送 worker。
        # 稍後重送同一個請求有機會成功，所以這是唯一標成可重試的失敗；其他服務錯誤不在這裡處理
        helper.debug_print(f"任務服務被節流: {error}")
        return _error(PackagerErrorCode.UNAVAILABLE, service.PACKAGE_BUSY_MESSAGE, retryable=True)

    return {"ok": True, "cached": result.cached, "package": _package_payload(result.package)}


def _get_package(package_id: str) -> dict:
    """處理 get_package：交給打包規則查詢狀態，並把查不到對應成錯誤代號

    Args:
        package_id (str): 打包任務 ID，已確認是非空字串

    Returns:
        dict: 成功時是 {"ok": True, "package": ...}，查不到打包時是錯誤回傳值
    """
    try:
        view = service.get_status(package_id)
    except service.PackageNotFoundError:
        return _error(PackagerErrorCode.NOT_FOUND, _PACKAGE_NOT_FOUND_MESSAGE)

    return {"ok": True, "package": _package_payload(view)}


def handle_request(event: Any, context) -> dict:
    """處理打包服務收到的內部請求，回傳固定格式的結果

    先確認請求本身可以辨識：事件必須是物件、op 必須是認得的操作，而且該操作需要的識別碼
    （request_package 的 job_id、get_package 的 package_id）必須是非空字串。
    任何一項不成立都回 bad_request，這時還沒呼叫打包規則，所以不會讀寫 S3，也不會派送 worker。

    Args:
        event (Any): Lambda 直接呼叫帶來的事件，可能是任何 JSON 值
        context: Lambda context

    Returns:
        dict: 成功結果、規則失敗的錯誤回傳值，或 bad_request 的錯誤回傳值
    """
    if not isinstance(event, dict):
        return _error(PackagerErrorCode.BAD_REQUEST, _BAD_REQUEST_MESSAGE)

    # op 可能是任何 JSON 值（沒帶、None、數字、布林、清單、字典，或大小寫不同的字串），
    # 轉成 PackagerOperation 時都會拋出 ValueError，一律回 bad_request，不會落到任何打包規則
    try:
        op = PackagerOperation(event.get("op"))
    except ValueError:
        return _error(PackagerErrorCode.BAD_REQUEST, _BAD_REQUEST_MESSAGE)

    match op:
        case PackagerOperation.REQUEST_PACKAGE:
            job_id = event.get("job_id")
            if _is_non_empty_string(job_id):
                return _request_package(job_id, event.get("indices"), context)
        case PackagerOperation.GET_PACKAGE:
            package_id = event.get("package_id")
            if _is_non_empty_string(package_id):
                return _get_package(package_id)

    return _error(PackagerErrorCode.BAD_REQUEST, _BAD_REQUEST_MESSAGE)
