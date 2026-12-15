"""任務服務的呼叫端：打包服務用它向任務服務取得可以打包的任務文件，並把任務規則的失敗還原成例外

和 packager/client.py 不同，這個模組會解讀任務服務的結果：呼叫端只想知道「拿到任務文件」或「任務規則失敗」，
不該每個呼叫端都自己拆 {"ok": ...} 這種跨函式的格式。
呼叫經 workers.invoke_sync 進行（同步、只試一次、不重試，讀取逾時 15 秒，比照片函式等打包服務的 25 秒短），結果分成幾種：

- 成功：回傳任務服務收斂之後保存的任務文件（dict）
- 任務規則失敗：還原成 jobs.errors 的例外，和直接呼叫 jobs.service 時一樣
  - not_found：JobNotFoundError
  - not_ready：JobNotReadyError，帶任務服務回報的 status 與 is_ai
  - malformed：MalformedJobError
- 節流（任務服務沒有並行名額）：workers.invoke_sync 拋出 workers.ServiceThrottledError，這裡原樣往外拋
- 任務服務執行失敗，或回傳的內容不是 JSON 物件：workers.invoke_sync 拋出 workers.ServiceInvocationError，這裡原樣往外拋
- 結果的形狀不對，或錯誤代號不認得（包括 bad_request 與 unavailable）：這裡拋出 workers.ServiceInvocationError，
  不猜測欄位、不默默當成成功。unavailable 只有 get 會回，get_packageable 不會，所以這裡不認得它
- 函式名稱沒設定：這裡拋出 RuntimeError，而且不呼叫 Lambda

這個模組只能匯入 workers、jobs.errors、data_models（操作名稱與錯誤代號的列舉，和任務服務共用同一份）與標準函式庫，
不可以匯入 jobs.service、jobs.repository、jobs.api、storage 或 helper：呼叫端不載入任務規則，也不碰 S3。
"""

import os
from typing import NoReturn

from data_models import JobServiceErrorCode, JobServiceOperation
from jobs.errors import JobNotFoundError, JobNotReadyError, MalformedJobError
from workers import ServiceInvocationError, invoke_sync

# 環境變數名稱：任務服務函式的名稱，值由 CloudFormation 模板以任務服務函式的 Ref 提供
_FUNCTION_NAME_ENV = "JOB_SERVICE_FUNCTION_NAME"

# 等待任務服務回應的秒數：任務服務的執行上限是 10 秒（模板的 Timeout），再留 5 秒給冷啟動。
# 一定要比照片函式等打包服務的 25 秒（workers 的預設讀取逾時）短：打包服務自己也要冷啟動、做完後續工作，
# 內層先逾時，打包服務會在建立打包之前就以函式錯誤結束，照片函式回 500 時不會留下使用者看不到的打包
_READ_TIMEOUT_SECONDS = 15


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


def _not_ready_error(error: dict) -> JobNotReadyError:
    """把任務服務的 not_ready 錯誤還原成 JobNotReadyError，帶任務服務回報的 status 與 is_ai

    status 必須存在，而且是字串或 null（任務文件的狀態被寫壞時，任務服務回 null）；
    is_ai 必須是布林。兩者的型別不對時不猜測，一律當成服務錯誤，
    布林也不能冒充數字、數字也不能冒充布林（True 與 1 是不同的東西）。

    Args:
        error (dict): 任務服務結果裡的 error 物件，已確認 code 是 not_ready

    Returns:
        JobNotReadyError: 還原後的例外，由呼叫端拋出

    Raises:
        ServiceInvocationError: error 物件缺少 status，status 不是字串或 null，或 is_ai 不是布林
    """
    if "status" not in error:
        raise ServiceInvocationError("任務服務回報 not_ready，但 error 物件缺少 status 欄位")
    status = error["status"]
    if status is not None and not isinstance(status, str):
        raise ServiceInvocationError(f"not_ready 的 status 不是字串或 null（實際型別 {type(status).__name__}）")
    is_ai = error.get("is_ai")
    if not isinstance(is_ai, bool):
        raise ServiceInvocationError(f"not_ready 缺少布林的 is_ai 欄位（實際型別 {type(is_ai).__name__}）")
    return JobNotReadyError(status, is_ai=is_ai)


def _raise_rule_failure(result: dict, job_id: str) -> NoReturn:
    """把任務服務回報的失敗（ok 為 False）還原成例外並拋出；一定會拋出，不會正常返回

    錯誤代號認得的有三個：not_found、not_ready、malformed。其他代號（包括 bad_request 與 unavailable）
    不是任務規則的失敗，而是呼叫端或任務服務出了問題，一律當成服務錯誤。

    Args:
        result (dict): 任務服務回傳、ok 為 False 的結果物件
        job_id (str): 這次查詢的任務 ID，放進還原後的例外訊息方便除錯

    Raises:
        JobNotFoundError: 錯誤代號是 not_found
        JobNotReadyError: 錯誤代號是 not_ready，帶任務服務回報的 status 與 is_ai
        MalformedJobError: 錯誤代號是 malformed
        ServiceInvocationError: 結果沒有 error 物件、code 或 message 不是字串、
            not_ready 的欄位型別不對，或錯誤代號不認得
    """
    error = result.get("error")
    if not isinstance(error, dict):
        raise ServiceInvocationError("任務服務回報失敗，但結果沒有 error 物件")
    code = error.get("code")
    message = error.get("message")
    if not isinstance(code, str) or not isinstance(message, str):
        raise ServiceInvocationError("任務服務回報的 error 物件缺少字串的 code 或 message")

    if code == JobServiceErrorCode.NOT_FOUND:
        raise JobNotFoundError(f"{message}: {job_id}")
    if code == JobServiceErrorCode.MALFORMED:
        raise MalformedJobError(f"{message}: {job_id}")
    if code == JobServiceErrorCode.NOT_READY:
        raise _not_ready_error(error)
    raise ServiceInvocationError(f"任務服務回報了無法還原成任務規則例外的錯誤代號「{code}」：{message}")


def get_packageable(job_id: str) -> dict:
    """請任務服務取得可以打包的任務文件，並把任務規則的失敗還原成例外

    任務服務會先把逾期的處理中任務收斂成失敗，再判斷能不能打包；只有已完成的任務會回傳。
    只呼叫一次、不重試：呼叫端無法分辨失敗之前任務服務有沒有執行，而且重試只會拉長使用者等待的時間。

    Args:
        job_id (str): 任務 ID，呼叫端已確認是非空字串

    Returns:
        dict: 任務服務收斂之後保存的任務文件

    Raises:
        RuntimeError: JOB_SERVICE_FUNCTION_NAME 沒設定，這時不會呼叫 Lambda
        JobNotFoundError: 任務不存在
        JobNotReadyError: 任務尚未完成或已失敗，帶任務服務回報的 status 與 is_ai
        MalformedJobError: 任務的 AI 欄位格式錯誤
        workers.ServiceThrottledError: 任務服務被節流，這次呼叫沒有執行
        workers.ServiceInvocationError: 任務服務執行失敗、回傳的內容不是 JSON 物件、結果的形狀不對，或錯誤代號不認得
    """
    result = invoke_sync(
        _function_name(),
        {"op": JobServiceOperation.GET_PACKAGEABLE, "job_id": job_id},
        read_timeout_seconds=_READ_TIMEOUT_SECONDS,
    )

    # ok 只認布林：用 is 比對，字串 "true"、數字 1 與 0、null、欄位缺少都不算
    ok = result.get("ok")
    if ok is True:
        job = result.get("job")
        if not isinstance(job, dict):
            raise ServiceInvocationError("任務服務的成功結果沒有 job 物件")
        return job
    if ok is False:
        _raise_rule_failure(result, job_id)
    raise ServiceInvocationError(f"任務服務的結果缺少布林的 ok 欄位（實際型別 {type(ok).__name__}）")
