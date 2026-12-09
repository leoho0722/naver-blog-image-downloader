"""背景 worker 的登記、分派與非同步自呼叫

- 登記：每種 worker（例如 photos、package）以 @worker 裝飾它的處理函式，記進註冊表
- 分派：Lambda 收到非同步呼叫的事件後，dispatch 依 _worker_type 找到對應函式來執行
- 自呼叫：invoke_async 讓 Lambda 以非同步方式呼叫自己，把 worker 排進背景執行
"""

import json
from collections.abc import Callable

import boto3

# 註冊表：worker 類型（例如 "photos"）對應到處理它的函式，由 @worker 寫入、由 dispatch 讀取
_registry: dict[str, Callable[[dict], None]] = {}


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


def dispatch(event: dict) -> None:
    """依事件裡的 _worker_type 找到對應的 worker 函式並執行

    事件沒有帶 _worker_type 時，預設當成 photos（擷取 worker）處理。
    不認得的類型直接忽略：不寫入、不拋錯，什麼都不做就結束。

    Args:
        event (dict): 非同步自呼叫收到的事件，含 _async_worker 與 _worker_type 等欄位
    """
    worker_type = event.get("_worker_type", "photos")
    # 類型不是字串（例如手動組出的事件帶了清單）時一定不認得，直接忽略，避免查表時拋出 TypeError
    handler = _registry.get(worker_type) if isinstance(worker_type, str) else None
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
