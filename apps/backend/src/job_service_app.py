"""任務服務的 Lambda 入口點：接受 API Gateway 的任務進度查詢，以及其他函式以同步呼叫送來的任務查詢，沒有背景 worker

任務服務與照片函式共用同一個映像，由 CloudFormation 的 ImageConfig.Command 把入口換成 job_service_app.lambda_handler。
這個入口只匯入任務需要的模組：helper、jobs.api（間接是 jobs.service、jobs.repository、storage），
以及 HTTP 路由需要的 router、routes、routes.jobs、routes.job_responses 與 response_builder。
不匯入擷取（extraction）、Playwright、打包（packager）、照片路由（routes.photos）與背景 worker（workers），
這一點由 tests/test_architecture_boundaries.py 看守。

兩種事件的分辨方式：事件裡有 requestContext.http（是物件裡的物件），就是 API Gateway 送來的 HTTP 請求，
交給 routes.jobs 依 routeKey 處理（目前只有 GET /api/jobs/{job_id}）；其他事件都是內部請求，
交給 jobs.api 處理（打包服務同步呼叫的 get 與 get_packageable）。HTTP 請求不會被當成內部請求。
"""

import helper
import routes.jobs as job_routes
from jobs import api
from router import is_http_api_event


def lambda_handler(event, context):
    """Lambda 入口點：先清空 log list，HTTP 請求交給任務路由，其他事件交給任務服務的內部 API

    處理順序：
    1. 清空 log list：每次呼叫一開始先 `helper.clear_logs()`，所有事件都會經過
    2. API Gateway 送來的 HTTP 請求（`router.is_http_api_event` 為 True）：交給 routes.jobs.handle_http_event，
       回傳 API Gateway 回應 dict；不是內部請求，不會走到 jobs.api
    3. 其他事件：交給 jobs.api.handle_request，回傳 get 或 get_packageable 的結果；
       不是任務查詢的事件一律回 bad_request，包括帶 `_async_worker` 的背景 worker 事件（任務服務沒有背景 worker）

    Args:
        event: Lambda event，API Gateway 的 HTTP 請求，或其他函式以同步呼叫（RequestResponse）送來的內部請求
        context: Lambda context，原樣交給任務路由或內部 API（任務服務不使用它）

    Returns:
        能序列化成 JSON 的 dict：HTTP 請求是 API Gateway 回應；內部請求是成功結果、規則失敗的錯誤回傳值，
        或 bad_request 的錯誤回傳值
    """
    # 清空 log list（收集紀錄的清單）：Lambda 會重複使用同一個執行環境，
    # 這份清單放在模組最外層（程式載入時建立一次，之後每次呼叫都共用），所以會跨呼叫保留。
    # 每次呼叫一開始先清空，清單就只會有這一次呼叫的紀錄，不會越積越多。
    helper.clear_logs()

    if is_http_api_event(event):
        return job_routes.handle_http_event(event, context)

    return api.handle_request(event, context)
