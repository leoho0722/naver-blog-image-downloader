"""打包服務的 Lambda 入口點：接受 API Gateway 的兩條打包路由與其他函式送來的內部請求，並執行打包 worker

打包服務與原函式共用同一個映像，由 CloudFormation 的 ImageConfig.Command 把入口換成 packager_app.lambda_handler。
這個入口只匯入打包需要的模組：helper、workers、打包 worker 與內部 API（packager.worker、packager.api），
以及 HTTP 路由需要的 router、routes、routes.packages、routes.package_responses、request_body 與 response_builder。
不匯入擷取（extraction）、Playwright、任務規則與任務儲存（jobs.service、jobs.repository），
也不匯入其他入口的路由模組（routes.photos、routes.jobs、routes.job_responses），
這幾點由 tests/test_architecture_boundaries.py 看守。

三種事件的分辨方式：含 _async_worker 標記的是背景 worker 事件，交給 workers.dispatch；
事件裡有 requestContext.http（是物件裡的物件）的，是 API Gateway 送來的 HTTP 請求，
交給 routes.packages 依 routeKey 處理（POST /api/packages 與 GET /api/packages/{package_id}）；
其他事件都是內部請求，交給 packager.api 處理（request_package 與 get_package；打包服務自己的 HTTP 路由
也是把請求整理成同樣的內部請求，在同一個行程直接交給 packager.api，照片函式不會送這種事件）。
HTTP 請求不會被當成內部請求；帶 _async_worker 的事件一律先當成 worker 事件，所以不會被當成 HTTP 請求。
"""

import helper
import packager.worker  # noqa: F401 — 匯入打包 worker 模組，觸發 @worker("package") 的註冊
import routes.packages as package_routes
import workers
from packager import api
from router import is_http_api_event

# 這支函式的入口負責執行的背景 worker 類型：只有 package（打包 worker）；
# 不在這個集合裡的 worker 事件（包括沒帶類型、被當成 photos 的事件）
# 會被忽略並印出 worker_event_ignored 紀錄，
# 就算同一個行程註冊了別的 worker 也一樣，避免這個入口誤執行擷取 worker
WORKER_TYPES = frozenset({"package"})


def lambda_handler(event, context):
    """Lambda 入口點：背景 worker 事件執行打包 worker，HTTP 請求交給打包路由，其餘請求交給打包服務的內部 API

    處理順序：
    1. 清空 log list：每次呼叫一開始先 `helper.clear_logs()`，所有事件都會經過
    2. 事件是 dict 而且含 _async_worker 標記（不管值是什麼）：交給 workers.dispatch，
       並傳入這次呼叫的 context；只執行 WORKER_TYPES 裡的類型，
       其他類型一律忽略並印出 worker_event_ignored 紀錄，回傳 None。這一步排在 HTTP 判斷之前
    3. API Gateway 送來的 HTTP 請求（`router.is_http_api_event` 為 True）：交給 routes.packages.handle_http_event，
       回傳 API Gateway 回應 dict；不是內部請求，不會走到 packager.api 的 bad_request
    4. 其他事件：交給 packager.api.handle_request，回傳 request_package 或 get_package 的結果，
       無法辨識的請求會回 bad_request

    Args:
        event: Lambda event，可能是背景 worker 事件、API Gateway 的 HTTP 請求，或其他函式以同步呼叫送來的內部請求
        context: Lambda context，request_package 用它的 invoked_function_arn 派送打包 worker，也原樣交給 worker；
            HTTP 請求也原樣交給打包路由，再由它交給內部 API

    Returns:
        背景 worker 事件回傳 None；HTTP 請求回傳 API Gateway 回應 dict；內部請求回傳能序列化成 JSON 的 dict
    """
    # 清空 log list（收集紀錄的清單）：Lambda 會重複使用同一個執行環境，
    # 這份清單放在模組最外層（程式載入時建立一次，之後每次呼叫都共用），所以會跨呼叫保留。
    # 每次呼叫一開始先清空，清單就只會有這一次呼叫的紀錄，不會越積越多。
    # 打包 worker 開始時也會再清一次，所以寫進 S3 的打包 log 只有 worker 自己的紀錄。
    helper.clear_logs()

    if isinstance(event, dict) and "_async_worker" in event:
        workers.dispatch(event, WORKER_TYPES, context)
        return None

    if is_http_api_event(event):
        return package_routes.handle_http_event(event, context)

    return api.handle_request(event, context)
