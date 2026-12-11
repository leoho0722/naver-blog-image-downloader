"""打包服務的呼叫端：原函式（照片函式）用它把打包請求轉給打包服務函式，並取回結果物件

這個模組只負責「呼叫哪支函式、送什麼事件」，不解讀結果：結果裡的 ok、錯誤代號與打包內容，
由 routes 對應成 HTTP 回應。呼叫經 workers.invoke_sync 進行（同步、只試一次）：

- 節流（打包服務沒有並行名額）：workers.invoke_sync 拋出 workers.ServiceThrottledError
- 打包服務執行失敗，或回傳的內容不是 JSON 物件：workers.invoke_sync 拋出 workers.ServiceInvocationError
- 函式名稱沒設定：這裡拋出 RuntimeError，而且不呼叫 Lambda

這個模組只能匯入 workers 與標準函式庫，不可以匯入 packager.service、packager.api 或其他打包內部模組：
原函式不載入打包規則，也不碰 S3。
"""

import os

from workers import invoke_sync

# 環境變數名稱：打包服務函式的名稱，值由 CloudFormation 模板以打包服務函式的 Ref 提供
_FUNCTION_NAME_ENV = "PACKAGER_FUNCTION_NAME"

# 操作名稱：請求打包（有快取就重用，沒有就建立並派送打包 worker）；與打包服務的內部 API 一致
_OP_REQUEST_PACKAGE = "request_package"

# 操作名稱：查詢打包狀態；與打包服務的內部 API 一致
_OP_GET_PACKAGE = "get_package"


def _function_name() -> str:
    """讀出打包服務函式的名稱

    每次呼叫時才讀環境變數，不在模組載入時讀，測試與部署調整環境變數後立刻生效。
    環境變數沒設定，或設成空字串，都視同沒設定：空字串送給 Lambda 只會得到難懂的參數錯誤。

    Returns:
        str: 打包服務函式的名稱

    Raises:
        RuntimeError: PACKAGER_FUNCTION_NAME 沒設定或是空字串
    """
    function_name = os.environ.get(_FUNCTION_NAME_ENV, "")
    if not function_name:
        raise RuntimeError(f"{_FUNCTION_NAME_ENV} 未設定")
    return function_name


def request_package(job_id: str, indices) -> dict:
    """請打包服務處理打包請求，回傳它的結果物件

    indices 原樣轉交，格式驗證由打包服務做；請求沒帶時是 None，代表打包全部照片。

    Args:
        job_id (str): 原始任務 ID，呼叫端已確認是非空字串
        indices: 請求裡的 indices，可能是任何 JSON 值，原樣轉交，沒帶時是 None

    Returns:
        dict: 打包服務回傳的結果物件，ok 為 True 時帶 cached 與 package，為 False 時帶 error

    Raises:
        RuntimeError: PACKAGER_FUNCTION_NAME 沒設定，這時不會呼叫 Lambda
        workers.ServiceThrottledError: 打包服務被節流，這次呼叫沒有執行
        workers.ServiceInvocationError: 打包服務執行失敗，或回傳的內容不是 JSON 物件
    """
    return invoke_sync(
        _function_name(),
        {"op": _OP_REQUEST_PACKAGE, "job_id": job_id, "indices": indices},
    )


def get_package(package_id: str) -> dict:
    """請打包服務查詢打包狀態，回傳它的結果物件

    Args:
        package_id (str): 打包任務 ID，呼叫端已確認是非空字串

    Returns:
        dict: 打包服務回傳的結果物件，ok 為 True 時帶 package，為 False 時帶 error

    Raises:
        RuntimeError: PACKAGER_FUNCTION_NAME 沒設定，這時不會呼叫 Lambda
        workers.ServiceThrottledError: 打包服務被節流，這次呼叫沒有執行
        workers.ServiceInvocationError: 打包服務執行失敗，或回傳的內容不是 JSON 物件
    """
    return invoke_sync(_function_name(), {"op": _OP_GET_PACKAGE, "package_id": package_id})
