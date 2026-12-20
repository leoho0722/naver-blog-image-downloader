"""任務服務的 Lambda 入口點：接受任務進度查詢與一般任務提交（API Gateway 事件），以及其他函式以 Lambda 呼叫送來的任務請求（多半是同步呼叫，complete 與 fail 是非同步的 Event），沒有背景 worker

任務服務與照片函式共用同一個映像，由 CloudFormation 的 ImageConfig.Command 把入口換成 job_service_app.lambda_handler。
這個入口只匯入任務需要的模組：helper、jobs.api（間接是 jobs.service、jobs.repository、storage），
以及 HTTP 路由需要的 router、routes、routes.jobs、response_builder、request_body 與 blog_url，
還有一般任務提交流程的 jobs.submission（間接是 workers，用來非同步呼叫照片函式，派送擷取 worker）。
不匯入擷取（extraction）、Playwright、打包（packager）與註冊背景 worker 的程式
（匯入了 workers 模組，但沒有登記任何 worker，也不呼叫 workers.dispatch），這一點由 tests/test_architecture_boundaries.py 看守。

兩種事件的分辨方式：事件裡有 requestContext.http（是物件裡的物件），就是 API Gateway 格式的 HTTP 請求
（GET /api/jobs/{job_id} 由 API Gateway 直接送來；POST /api/photos 平台 1.3.1 起由 API Gateway 直接送來），
交給 routes.jobs 依 routeKey 處理：GET /api/jobs/{job_id} 查詢任務進度，POST /api/photos 提交一般任務
（檢查請求、建立 parser 是 regular 的任務，再以 Event 非同步呼叫環境變數 EXTRACTION_FUNCTION_NAME 指定的照片函式，
事件是 {"_async_worker": true, "_worker_type": "photos", "job_id": <任務 ID>}，不帶網址，也不呼叫 confirm_dispatch）；
其他事件都是內部請求，交給 jobs.api 處理（打包服務同步呼叫的 get_packageable，
以及 Go 函式與照片函式的擷取 worker 送來的寫入操作與 save_extraction_log）。
HTTP 請求不會被當成內部請求；內部請求不會呼叫任何 Lambda 函式，
任務服務唯一會做的 Lambda 呼叫，就是 POST /api/photos 的非同步派送。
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
       依 routeKey 回應 GET /api/jobs/{job_id} 或 POST /api/photos，回傳 API Gateway 回應 dict；
       不是內部請求，不會走到 jobs.api；routeKey 不認得時回 404
    3. 其他事件：交給 jobs.api.handle_request，回傳內部操作的結果（get_packageable 與寫入操作、save_extraction_log）；
       不是任務操作的事件一律回 bad_request，包括帶 `_async_worker` 的背景 worker 事件（任務服務沒有背景 worker）

    Args:
        event: Lambda event，API Gateway 的 HTTP 請求，或其他函式送來的內部請求（同步的 RequestResponse；
            complete 與 fail 是非同步的 Event，回傳值不會交給呼叫端）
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
