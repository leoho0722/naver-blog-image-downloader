"""背景 worker 的登記、分派、非同步自呼叫與同步呼叫

- 登記：每種 worker（例如 photos、package）以 @worker 裝飾它的處理函式，記進註冊表
- 分派：Lambda 收到非同步呼叫的事件後，dispatch 依 _worker_type 找到對應函式來執行，
  而且只執行這個入口自己負責的類型，其他類型一律忽略
- 自呼叫：invoke_async 讓 Lambda 以非同步方式呼叫自己，把 worker 排進背景執行
- 同步呼叫：invoke_sync 以同步方式呼叫另一支 Lambda 函式，等它回傳 JSON 物件
"""

import json
from collections.abc import Callable, Set

import boto3
from botocore.config import Config

# 註冊表：worker 類型（例如 "photos"）對應到處理它的函式，由 @worker 寫入、由 dispatch 讀取
_registry: dict[str, Callable[[dict], None]] = {}

# 同步呼叫時，連上 Lambda 服務的逾時秒數；連不上就不必久等，直接讓呼叫失敗
_SYNC_CONNECT_TIMEOUT_SECONDS = 5

# 同步呼叫時，等待被呼叫函式回應的逾時秒數；刻意短於 API Gateway 的 30 秒整合逾時，
# 這樣使用者已經收到逾時錯誤後，呼叫端不會還在白等
_SYNC_READ_TIMEOUT_SECONDS = 25

# 被呼叫函式執行失敗時，放進例外訊息的回應內容最多保留幾個字，避免整段錯誤堆疊灌爆日誌
_MAX_ERROR_DETAIL_CHARS = 500


class ServiceThrottledError(Exception):
    """被呼叫的函式被 Lambda 節流（沒有可用的並行名額），這次呼叫沒有執行

    與 ServiceInvocationError 各自獨立、互不繼承：呼叫端可以只攔節流（例如轉成 HTTP 503），
    不會不小心連「函式執行出錯」也一起吞掉。
    """


class ServiceInvocationError(Exception):
    """同步呼叫的函式執行失敗，或回傳的內容不是預期的 JSON 物件

    與 ServiceThrottledError 各自獨立、互不繼承。
    """


def worker(worker_type: str) -> Callable[[Callable[[dict], None]], Callable[[dict], None]]:
    """裝飾器工廠：把函式登記為指定類型的背景 worker

    被裝飾的函式不會被包裝，登記後原樣回傳，所以仍然可以直接呼叫。
    同一個類型只能登記一次，重複登記會拋出 ValueError，避免兩個 worker 悄悄互相覆蓋。

    Args:
        worker_type (str): worker 類型，例如 "photos"、"package"，對應事件裡的 _worker_type

    Returns:
        裝飾器：接收 worker 函式，登記後回傳原函式
    """

    def decorator(handler: Callable[[dict], None]) -> Callable[[dict], None]:
        """把 handler 登記到註冊表，回傳原函式

        Args:
            handler (Callable[[dict], None]): 處理該類型事件的函式，接收事件 dict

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


def dispatch(event: dict, worker_types: Set[str]) -> None:
    """依事件裡的 _worker_type 找到對應的 worker 函式並執行，但只執行這個入口負責的類型

    事件沒有帶 _worker_type 時，預設當成 photos（擷取 worker）處理；
    當成 photos 之後，一樣要 photos 在 worker_types 裡才會執行。
    類型不在 worker_types 裡，或是不認得的類型，直接忽略：不寫入、不拋錯，什麼都不做就結束。

    註冊表是同一個行程共用的，只靠「有沒有匯入某個 worker 模組」決定會不會執行，
    可能讓不該執行的入口跑到別人的 worker；所以由每個入口明列自己負責的類型。

    Args:
        event (dict): 非同步自呼叫收到的事件，含 _async_worker 與 _worker_type 等欄位
        worker_types (Set[str]): 這個入口負責的 worker 類型集合，例如照片函式是 {"photos"}、打包服務函式是 {"package"}。
            必填、沒有預設值，每個入口都得明確列出；空集合代表什麼都不執行。
            不能傳字串（"photos" 會被當成逐字元比對），傳了會拋出 TypeError

    Raises:
        TypeError: worker_types 是字串而不是類型集合
    """
    if isinstance(worker_types, str):
        raise TypeError("worker_types 必須是 worker 類型的集合（例如 {'photos'}），不能是字串")
    worker_type = event.get("_worker_type", "photos")
    # 類型不是字串（例如手動組出的事件帶了清單）時一定不認得，直接忽略，避免查表時拋出 TypeError
    if not isinstance(worker_type, str) or worker_type not in worker_types:
        return
    handler = _registry.get(worker_type)
    if handler is None:
        return
    handler(event)


def invoke_async(context, worker_type: str, payload: dict) -> None:
    """讓這支 Lambda 以非同步方式呼叫自己，把指定類型的 worker 排進背景執行

    每次呼叫都重新建立 Lambda client，不在模組載入時建立。事件內容依序是
    _async_worker、_worker_type，接著才是 payload 的欄位，與原本兩處派送產生的內容相同。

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


def invoke_sync(function_name: str, payload: dict) -> dict:
    """以同步方式呼叫另一支 Lambda 函式，等它回傳 JSON 物件

    只呼叫一次，不重試：被呼叫的操作可能不能重複執行（例如每次都會建立新的打包文件）。
    所以 Lambda client 以明確的設定建立：
    - 總嘗試次數 1：關閉 SDK 自己對節流、5xx 與連線錯誤的重試
    - 連線逾時與讀取逾時用上面的常數，不採 SDK 預設的 60 秒讀取逾時
    每次呼叫都重新建立 Lambda client，不在模組載入時建立（與 invoke_async 相同）。

    Args:
        function_name (str): 要呼叫的函式名稱或 ARN
        payload (dict): 交給被呼叫函式的事件內容，會序列化成 JSON

    Returns:
        被呼叫函式回傳的 JSON 物件（dict）

    Raises:
        ServiceThrottledError: 被呼叫的函式被 Lambda 節流，這次呼叫沒有執行
        ServiceInvocationError: 被呼叫的函式執行失敗（回應帶 FunctionError），或回傳的內容不是 JSON 物件
    """
    client = boto3.client(
        "lambda",
        config=Config(
            retries={"total_max_attempts": 1},
            connect_timeout=_SYNC_CONNECT_TIMEOUT_SECONDS,
            read_timeout=_SYNC_READ_TIMEOUT_SECONDS,
        ),
    )
    try:
        response = client.invoke(
            FunctionName=function_name,
            InvocationType="RequestResponse",
            Payload=json.dumps(payload),
        )
    except client.exceptions.TooManyRequestsException as error:
        # 以 client 自己的例外類別辨識節流，不必匯入 botocore 的錯誤型別；其他 boto3 錯誤（含讀取逾時）不攔截
        raise ServiceThrottledError(f"函式「{function_name}」被節流，暫時無法呼叫") from error

    # 回應內容是可讀取的串流（bytes）；以 replace 解碼，內容不是合法文字時也不會在組錯誤訊息時再出錯
    raw = response["Payload"].read()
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
        raise ServiceInvocationError(f"函式「{function_name}」的回應不是 JSON：{detail}") from error
    if not isinstance(result, dict):
        raise ServiceInvocationError(f"函式「{function_name}」的回應不是 JSON 物件：{detail}")
    return result
