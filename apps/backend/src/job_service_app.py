"""任務服務的 Lambda 入口點：接受其他函式以同步呼叫送來的任務查詢，沒有背景 worker

任務服務與照片函式共用同一個映像，由 CloudFormation 的 ImageConfig.Command 把入口換成 job_service_app.lambda_handler。
這個入口只匯入任務需要的模組（helper 與 jobs.api，間接是 jobs.service、jobs.repository、storage），
不匯入擷取（extraction）、Playwright、打包（packager）、路由（routes）與背景 worker（workers），
這一點由 tests/test_architecture_boundaries.py 看守。
"""

import helper
from jobs import api


def lambda_handler(event, context):
    """Lambda 入口點：先清空 log list，再把事件交給任務服務的內部 API

    處理順序：
    1. 清空 log list：每次呼叫一開始先 `helper.clear_logs()`，所有事件都會經過
    2. 交給 jobs.api.handle_request，回傳 get 或 get_packageable 的結果；
       不是任務查詢的事件一律回 bad_request，包括帶 `_async_worker` 的背景 worker 事件（任務服務沒有背景 worker）

    Args:
        event: Lambda event，其他函式以同步呼叫（RequestResponse）送來的內部請求
        context: Lambda context，原樣交給內部 API（任務服務不使用它）

    Returns:
        能序列化成 JSON 的 dict：成功結果、規則失敗的錯誤回傳值，或 bad_request 的錯誤回傳值
    """
    # 清空 log list（收集紀錄的清單）：Lambda 會重複使用同一個執行環境，
    # 這份清單放在模組最外層（程式載入時建立一次，之後每次呼叫都共用），所以會跨呼叫保留。
    # 每次呼叫一開始先清空，清單就只會有這一次呼叫的紀錄，不會越積越多。
    helper.clear_logs()

    return api.handle_request(event, context)
