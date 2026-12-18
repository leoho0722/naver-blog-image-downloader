"""/api/photos 路由：照片函式把 POST /api/photos 的請求原樣轉給任務服務，由任務服務決定怎麼回答

照片函式不讀請求的本文與標頭，也不讀寫任何 S3 物件：它把收到的整個 API Gateway 事件當成內容，
以同步呼叫交給任務服務函式，再把任務服務回的 HTTP 回應原樣交還給呼叫端。檢查請求內容、檢查文章網址、
Idempotency-Key、建立任務、派送擷取 worker 與所有回應碼的規則都只有一份，在任務服務（routes.jobs 與 jobs.submission）。
所以帶 action 欄位的舊頁面請求，也是由任務服務回 400「請重新整理頁面」，這裡不認得 action。

轉送的結果與印出的 submission_forward 紀錄：

- 任務服務回了 JSON 物件，而且 statusCode 是整數（布林不算）：原樣回傳，outcome 是 ok，紀錄另帶 http_status
- Lambda 因為沒有並行名額拒絕這次呼叫（任務服務沒有執行）：回 HTTP 503，outcome 是 throttled。
  這時任務服務沒有建立任何東西，Web 以同一把 Idempotency-Key 重送是安全的
- 其他呼叫失敗（函式執行失敗、回傳的內容不是 JSON 物件、逾時、連線錯誤、其他 AWS 錯誤）：
  任務服務可能已經建立任務，照片函式無法判斷，所以讓這次呼叫以函式錯誤結束（API Gateway 回 500），
  outcome 是失敗的分類（workers.ServiceCallFailure 的 kind）；重送同一把 key 會得到原本任務的結果，不會重複建立。
  但 Web 對 500 不自動重送，使用者手動重送會產生新的 key，任務服務若已經建立了任務，就會多一個任務、多擷取一次
  （接受的取捨，change 05 讓 API Gateway 直接接任務服務之後，這一段轉送消失；為什麼不回 502 或 504 讓 Web 自動重送，
  見 apps/backend/CLAUDE.md 的「為什麼只有節流回 503」）
- 事件太大：照片函式收到的事件已在 Lambda 同步呼叫的 6 MB 上限內（API Gateway 呼叫照片函式也受這個上限），
  workers.invoke_sync 轉送時不跳脫非 ASCII 字元，內容和收到的事件大小相近；萬一仍超過，Lambda 以 RequestEntityTooLargeException 拒絕，
  和其他 AWS 錯誤一樣以函式錯誤結束，outcome 是 invoke_error
- 回傳的是 JSON 物件、卻沒有整數的 statusCode：不能當成 HTTP 回應交出去，一樣以函式錯誤結束，outcome 是 malformed_response
- 環境變數 JOB_SERVICE_FUNCTION_NAME 沒設定或是空字串：不呼叫任何函式，以函式錯誤結束，outcome 是 not_configured

這個模組只匯入 helper、data_models、response_builder、router 與 workers，不匯入 jobs、packager、request_body 與 routes.jobs：
照片函式的入口不載入任務規則與打包程式，由 tests/test_architecture_boundaries.py 看守。
"""

import os
import time

import helper
from data_models import CallFailureKind
from response_builder import build_response
from router import route
from workers import ServiceCallFailure, ServiceInvocationError, ServiceThrottledError, invoke_sync

# 環境變數名稱：任務服務函式的名稱，值由 CloudFormation 模板以任務服務函式的 Ref 提供
_FUNCTION_NAME_ENV = "JOB_SERVICE_FUNCTION_NAME"

# 等待任務服務回應的秒數：任務服務自己的執行上限是 10 秒，再留 5 秒給冷啟動，和 jobs.client 呼叫任務服務的讀取逾時相同；
# 也短於 API Gateway 的 30 秒整合逾時，所以使用者已經收到逾時錯誤之後，照片函式不會還在白等
_READ_TIMEOUT_SECONDS = 15

# 被節流時回給使用者的說明，狀態碼 503：和任務服務自己忙碌時回的說明是同一句（routes.jobs 的 _SERVICE_BUSY_MESSAGE），
# 所以使用者不論是照片函式還是任務服務忙碌，看到的都一樣。Web 1.9.0 起的提交帶 Idempotency-Key，遇到 503 會以同一把 key
# 自動重送（apps/web/src/lib/api/client.ts 的 apiPost，最多送 3 次）；節流時任務服務沒有執行，所以重送是安全的。
# 這裡自己寫一份，不匯入 routes.jobs：照片函式的入口不載入任務服務的路由，測試確認兩句相同
_SERVICE_BUSY_MESSAGE = "服務暫時忙碌，請稍後再試一次。"

# 每次轉送印出的那一行紀錄的事件名稱；轉送到 API Gateway 直接接任務服務之後，這一段呼叫就不存在了，紀錄也跟著消失，
# 所以不沿用 job_service_call 的名稱，避免以 op 分組的查詢多出一個不是任務服務操作的值
_SUBMISSION_FORWARD_EVENT = "submission_forward"

# submission_forward 紀錄的 outcome：任務服務回了帶整數 statusCode 的 JSON 物件，原樣交還給呼叫端
_OUTCOME_OK = "ok"

# submission_forward 紀錄的 outcome：環境變數沒設定或是空字串，沒有呼叫任務服務。
# 它不是 Lambda 呼叫失敗的分類，所以不放進 data_models.CallFailureKind（那一份和 Go 共用名稱與值）
_OUTCOME_NOT_CONFIGURED = "not_configured"


def _log_forward(outcome: str, started_nanoseconds: int, http_status: int | None = None) -> None:
    """印一行 submission_forward 紀錄，每次轉送剛好一行；不受 DEBUG_MODE 影響

    欄位依序是 event、outcome、duration_ms（整數毫秒，從開始轉送到結果出來，捨去小數），outcome 是 ok 時再加 http_status。
    紀錄只有這幾個欄位，不放事件、請求本文、標頭、文章網址、函式名稱、ARN、帳號 ID 或例外訊息。

    Args:
        outcome (str): 這次轉送的結果，規則見模組說明
        started_nanoseconds (int): 開始轉送時 time.monotonic_ns() 的值，用來算 duration_ms
        http_status (int | None): 任務服務回應的 HTTP 狀態碼；只有 outcome 是 ok 時才給，其他情況是 None，紀錄就不帶這個欄位
    """
    entry: dict[str, object] = {
        "event": _SUBMISSION_FORWARD_EVENT,
        "outcome": outcome,
        # 整數毫秒（捨去小數），用整數運算，不會有浮點數的誤差
        "duration_ms": (time.monotonic_ns() - started_nanoseconds) // 1_000_000,
    }
    if http_status is not None:
        entry["http_status"] = http_status
    helper.log_event(entry)


@route("/api/photos", method="POST")
def handle_photos(event: dict, context) -> dict:
    """路由入口：把 POST /api/photos 的事件原樣同步轉給任務服務，回傳任務服務的回應

    不讀本文與標頭，也不讀寫 S3；整個事件原封不動當成呼叫的內容，只呼叫一次，不重試（關閉 SDK 自己的重試）。
    每次轉送剛好印一行 submission_forward 紀錄（見模組說明）。

    只有這幾種失敗會印紀錄：Lambda 節流（回 503）、任務服務呼叫失敗（workers.ServiceCallFailure）、
    回傳的內容沒有整數 statusCode，以及環境變數沒設定。不是 ServiceCallFailure 的例外（程式寫錯、
    不認得的例外）不攔截、原樣往外拋，也不印紀錄。

    Args:
        event (dict): 原始 Lambda event（API Gateway v2 的 POST /api/photos 請求）
        context: Lambda context，轉送用不到，只為了和其他入口的 handler 介面一致

    Returns:
        API Gateway 回應 dict：任務服務回傳的物件原樣交回（statusCode 是整數）；被節流時是 HTTP 503，只帶 error

    Raises:
        RuntimeError: JOB_SERVICE_FUNCTION_NAME 沒設定或是空字串，這時不會呼叫 Lambda
        ServiceInvocationError: 任務服務執行失敗、回傳的內容不是 JSON 物件，或是 JSON 物件卻沒有整數的 statusCode
        ServiceCallFailure: 讀取或連線逾時、連不上 Lambda 服務，或其他 AWS 錯誤
    """
    started_nanoseconds = time.monotonic_ns()
    # 每次轉送才讀環境變數，不在模組載入時讀；沒設定或是空字串都視同沒設定，不退回別的函式
    function_name = os.environ.get(_FUNCTION_NAME_ENV, "")
    if not function_name:
        _log_forward(_OUTCOME_NOT_CONFIGURED, started_nanoseconds)
        raise RuntimeError(f"{_FUNCTION_NAME_ENV} 未設定")

    try:
        result = invoke_sync(function_name, event, read_timeout_seconds=_READ_TIMEOUT_SECONDS)
    except ServiceThrottledError:
        # 任務服務沒有執行，沒有建立任何東西，請使用者稍後重試
        _log_forward(CallFailureKind.THROTTLED.value, started_nanoseconds)
        return build_response(503, {"error": _SERVICE_BUSY_MESSAGE})
    except ServiceCallFailure as failure:
        # 任務服務可能已經執行，也可能沒有，無法判斷，讓這次呼叫以函式錯誤結束
        _log_forward(failure.kind.value, started_nanoseconds)
        raise

    # statusCode 只認整數：布林是整數的子類別，字串、浮點數與缺少都不算，不然 API Gateway 會把它當成 HTTP 200 的內容送出
    status_code = result.get("statusCode")
    if not isinstance(status_code, int) or isinstance(status_code, bool):
        _log_forward(CallFailureKind.MALFORMED_RESPONSE.value, started_nanoseconds)
        raise ServiceInvocationError(
            "任務服務的回應沒有整數的 statusCode，無法當成 HTTP 回應交還給呼叫端",
            kind=CallFailureKind.MALFORMED_RESPONSE,
        )

    _log_forward(_OUTCOME_OK, started_nanoseconds, http_status=status_code)
    return result
