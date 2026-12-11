"""打包服務的 Lambda 入口點：接受原函式的內部呼叫，並執行打包 worker

打包服務與原函式共用同一個映像，由 CloudFormation 的 ImageConfig.Command 把入口換成 packager_app.lambda_handler。
這個入口只匯入打包需要的模組，不匯入擷取（extraction）與 Playwright，
這一點由 tests/test_architecture_boundaries.py 看守。
"""

import packager.worker  # noqa: F401 — 匯入打包 worker 模組，觸發 @worker("package") 的註冊
import workers
from packager import api

# 這支函式的入口負責執行的背景 worker 類型：只有 package（打包 worker）；
# 不在這個集合裡的 worker 事件（包括沒帶類型、被當成 photos 的事件）
# 會被忽略並印出 worker_event_ignored 紀錄，
# 就算同一個行程註冊了別的 worker 也一樣，避免這個入口誤執行擷取 worker
WORKER_TYPES = frozenset({"package"})


def lambda_handler(event, context):
    """Lambda 入口點：背景 worker 事件執行打包 worker，其餘請求交給打包服務的內部 API

    處理順序：
    1. 事件是 dict 而且含 _async_worker 標記（不管值是什麼）：交給 workers.dispatch，
       只執行 WORKER_TYPES 裡的類型，其他類型一律忽略並印出 worker_event_ignored 紀錄，回傳 None
    2. 其他事件：交給 packager.api.handle_request，回傳 request_package 或 get_package 的結果，
       無法辨識的請求會回 bad_request

    Args:
        event: Lambda event，可能是背景 worker 事件，或原函式以同步呼叫送來的內部請求
        context: Lambda context，request_package 用它的 invoked_function_arn 派送打包 worker

    Returns:
        背景 worker 事件回傳 None；內部請求回傳能序列化成 JSON 的 dict
    """
    if isinstance(event, dict) and "_async_worker" in event:
        workers.dispatch(event, WORKER_TYPES)
        return None

    return api.handle_request(event, context)
