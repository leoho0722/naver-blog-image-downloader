"""任務進度的回應對照：把任務狀態查詢的結果轉成 HTTP 回應

任務服務的 GET /api/jobs/{job_id} 用這一份對照決定狀態碼與回應內容，
狀態碼與內容只在這裡決定，路由模組只負責取出識別碼與加上標頭。

這個模組會匯入 jobs.service 讀取並收斂任務，所以只有需要讀任務的入口（任務服務）可以載入它，
照片函式與打包服務都不載入它，由 tests/test_architecture_boundaries.py 看守。
"""

import helper
from data_models import JobStatus
from jobs import service as job_service
from response_builder import build_response

# 狀態查詢時，逾期的 AI 任務收斂寫入持續被別人搶先，請使用者稍後再查詢的訊息
_AI_STATUS_CONFLICT_MESSAGE = "任務狀態更新發生競爭，請稍後重試。"
# 狀態查詢時，AI 任務資料格式錯誤的訊息
_AI_STATUS_MALFORMED_MESSAGE = "AI 任務資料格式錯誤，無法查詢狀態。"


def job_status_response(job_id: str, *, extra_headers: dict[str, str] | None = None) -> dict:
    """查詢任務狀態與結果，並轉成 HTTP 回應

    呼叫端要先確認 job_id 有帶；這個函式只負責查任務與對應回應，不檢查識別碼。

    Args:
        job_id (str): 任務識別碼，呼叫端已確認有帶
        extra_headers (dict[str, str] | None): 每一個回應（含錯誤回應）都要額外加上的標頭，
            原樣交給 build_response；沒給時回應只有一般的標頭。
            任務服務的 GET /api/jobs/{job_id} 用它加上 Cache-Control: no-store

    Returns:
        API Gateway 回應 dict（HTTP 200/404/500 含任務狀態；逾期收斂持續競爭回 503，
        AI 任務資料格式錯誤回 500 且只帶 error）
    """
    try:
        job = job_service.get(job_id)
    except job_service.JobNotFoundError:
        response = build_response(404, {"error": "任務不存在"}, extra_headers=extra_headers)
        helper.debug_print(f"Response: {response}")
        return response
    except job_service.JobConflictError as error:
        # 逾期任務的收斂寫入一直被其他寫入搶先，請用戶端稍後再查詢
        helper.debug_print(f"任務 {job_id} 逾期收斂持續競爭: {error}")
        response = build_response(503, {"error": _AI_STATUS_CONFLICT_MESSAGE}, extra_headers=extra_headers)
        helper.debug_print(f"Response: {response}")
        return response
    except job_service.MalformedJobError as error:
        # 任務文件的 AI 欄位無法解析（例如 expires_at），不回傳任務狀態
        helper.debug_print(f"任務 {job_id} 的 AI 欄位格式錯誤: {error}")
        response = build_response(500, {"error": _AI_STATUS_MALFORMED_MESSAGE}, extra_headers=extra_headers)
        helper.debug_print(f"Response: {response}")
        return response

    response_body = {"job_id": job_id, "status": job["status"]}
    if job.get("result"):
        response_body["result"] = job["result"]
    status_code = 500 if job["status"] == JobStatus.FAILED else 200
    response = build_response(status_code, response_body, extra_headers=extra_headers)
    helper.debug_print(f"Response: {response}")
    return response
