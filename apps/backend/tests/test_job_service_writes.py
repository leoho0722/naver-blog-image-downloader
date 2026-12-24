"""任務服務寫入操作的測試：驗證 spec backend-job-service 的 create、confirm_dispatch、reject_dispatch、claim、complete、fail、
save_extraction_log

分成幾段：
- 只在不存在時建立任務（CreateJobIfAbsentTest）：直接呼叫 jobs.repository.create_job_if_absent，用記憶體 S3 確認
  任務不存在時會建立且寫入帶著 IfNoneMatch="*" 的條件、任務已存在時拋出 ConditionalWriteConflict 且原本的內容與 ETag 不變、
  其他 S3 錯誤（例如 AccessDenied）照常往外拋
- 提交（CreateSubmissionTest）：經任務服務的入口（job_service_app.lambda_handler）送 create，涵蓋新建任務（AI 任務與一般任務）、
  重送的各種結果、與已保存的任務不符（包括保存的任務沒有 parser 欄位：它和任何請求都不符）、
  無法判斷的重送（資料格式錯誤、持續競爭），以及建立時被別人搶先
- 派送結果（DispatchOutcomeTest）：送 confirm_dispatch 與 reject_dispatch，涵蓋各種任務的結果、任務不存在與持續競爭
- 認領（ClaimTest）：送 claim，涵蓋認領一次、同一個認領代號重送、不同代號、逾期優先於已認領、各種不能認領的任務，
  以及認領與逾時結果的寫入被別人搶先；另外涵蓋一般任務（parser 是 regular）的認領，
  以及沒有 parser 欄位的任務不論用 ai 或 regular 都回 conflict（parser 的比對排在狀態與期限之前）
- 寫回結果（ResultTest）：送 complete 與 fail，涵蓋寫回成功、各種不能寫回的任務、寫入被別人搶先，
  結果送到前任務已被狀態查詢收斂成失敗，成功以外的結果都印一行 job_result_ignored（not_processing 另帶 status，
  not_processing、claim_mismatch、expired 另帶已保存任務的 parser，回應不帶 parser），
  連續被搶先時讓呼叫以函式錯誤結束，並在例外往外拋之前印一行 job_result_failed
- 保存擷取 log（SaveExtractionLogTest）：送 save_extraction_log，涵蓋認領代號相符時寫入（不看任務狀態與期限）、
  取代舊的 log、代號不符與任務不存在時不寫入，S3 錯誤不攔截，而且這個操作的錯誤不印 job_result_ignored、job_result_failed
- 無法辨識的寫入請求（UnrecognizedWriteRequestsTest）：欄位缺少或格式不對，回 bad_request，沒有任何 S3 與 Lambda 呼叫；
  op 是 complete 或 fail 時另外印一行 reason 為 bad_request 的 job_result_ignored
- 讀取之後任務文件消失（MissingJobAfterReadTest）：寫入之前任務文件被刪除（S3 回 NoSuchKey）時重新判斷，
  認領回 not_found、狀態查詢回 404、重送會重新建立任務；儲存桶不存在（NoSuchBucket）仍以函式錯誤結束
- 其他例外（UnexpectedErrorTest）：S3 的 AccessDenied 這類規則以外的錯誤不攔截，讓這次呼叫以函式錯誤結束；
  只有 complete 與 fail 在例外往外拋之前印一行 job_result_failed，其他操作不印

S3 與 Lambda 都是記憶體替身，不會連到真正的 AWS。時間一律用固定時鐘。
job_result_ignored 與 job_result_failed 都是印到標準輸出的一行 JSON，
測試以 contextlib.redirect_stdout 擷取，再用 flow_fakes.event_json_lines 挑出來。
"""

import contextlib
import io
import json
import os
import unittest
from dataclasses import dataclass
from typing import Any
from unittest import mock

from botocore.exceptions import ClientError
from flow_fakes import SYNC_FUNCTION_ERROR, api_request, event_json_lines, freeze_time, response_body
from flow_wiring import JOB_SERVICE_FUNCTION_NAME, Backend, install_backend_fakes, job_service_context

import job_service_app
from jobs import api as job_api
from jobs import repository, service
from jobs.errors import ClaimMismatchError, JobConflictError, JobExpiredError, JobNotProcessingError

# 測試用的任務 ID
JOB_ID = "job-1"
# 測試用的部落格文章網址
BLOG_URL = "https://blog.naver.com/user/1"
# 測試用的建立時間（UTC 秒）
CREATED_AT = 1_000
# 要建立的新任務文件：處理中、還沒有結果
NEW_JOB = {
    "job_id": JOB_ID,
    "status": "processing",
    "blog_url": BLOG_URL,
    "result": None,
    "created_at": CREATED_AT,
}
# 事先保存在 S3 的既有任務：已完成，用來確認建立時不會被覆蓋
STORED_JOB = {
    "job_id": JOB_ID,
    "status": "completed",
    "blog_url": BLOG_URL,
    "result": None,
    "created_at": CREATED_AT,
}

# spec 範例使用的 AI 任務 ID（小寫 UUID）
AI_JOB_ID = "00000000-0000-4000-8000-000000000010"
# 「任務不存在」的測試使用的任務 ID：S3 裡沒有這個任務，值也和這個檔案的其他任務 ID 都不同
MISSING_AI_JOB_ID = "00000000-0000-4000-8000-000000000099"
# 大寫字母的任務 ID：格式像 UUID，但寫入操作只接受小寫的寫法
UPPERCASE_JOB_ID = "00000000-0000-4000-8000-00000000001A"
# spec 範例使用的一般任務 ID（小寫 UUID）
REGULAR_JOB_ID = "00000000-0000-4000-8000-000000000011"
# spec 範例使用的一般任務所屬的文章網址
REGULAR_BLOG_URL = "https://blog.naver.com/fixture-user/225000000011"
# spec 範例使用的 AI 任務所屬的文章網址
AI_BLOG_URL = "https://blog.naver.com/fixture-user/225000000010"
# 和 AI_BLOG_URL 不同的另一篇文章網址，用來模擬「重送時帶了不同的網址」
OTHER_BLOG_URL = "https://blog.naver.com/fixture-user/225000000099"
# 任務的建立時間（UTC 秒），也是每個測試固定時鐘的起點
AI_CREATED_AT = 1_900_000_000
# 任務的期限（UTC 秒）：建立時間加 480 秒；現在時間到達（含）這個值，處理中的任務就算逾期
AI_EXPIRES_AT = 1_900_000_480
# 「期限已經過了」的測試所固定的現在時間（UTC 秒）：比 AI_EXPIRES_AT 晚 20 秒
PAST_DEADLINE = 1_900_000_500
# 確認派送與拒絕派送的範例表所固定的現在時間（UTC 秒）
DISPATCH_NOW = 1_900_000_005
# 已保存的任務裡，受理欄位的範例時間（UTC 秒）：worker 已認領的時間
CLAIMED_AT = 1_900_000_002
# 已保存的任務裡，受理欄位的範例時間（UTC 秒）：背景 worker 確認收到派送的時間
CONFIRMED_AT = 1_900_000_001
# 已完成任務保存的圖片網址
IMAGE_URL = "https://postfiles.pstatic.net/blog/a.jpg?type=w3840"
# 條件寫入最多嘗試的次數
WRITE_ATTEMPTS = 3

# 任務逾時被標成失敗時，寫進任務結果的錯誤訊息（AI 任務）
AI_TIMEOUT_ERROR = "AI 解析逾時，請重新提交文章。"
# 任務逾時被標成失敗時，寫進任務結果的錯誤訊息（一般任務）
REGULAR_TIMEOUT_ERROR = "照片擷取逾時，請重新提交文章。"
# 派送被確定拒絕、任務被標成失敗時，寫進任務結果的錯誤訊息
DISPATCH_REJECTED_ERROR = "服務暫時無法開始處理這篇文章，請稍後再重新提交。"
# 錯誤訊息：請求與已保存的任務不符
CONFLICT_MESSAGE = "請求與已保存的任務不符"
# 錯誤訊息：找不到指定的任務
NOT_FOUND_MESSAGE = "任務不存在"
# 錯誤訊息：任務資料格式錯誤
MALFORMED_MESSAGE = "任務資料格式錯誤"
# 錯誤訊息：條件寫入一直被搶先，請稍後重試
UNAVAILABLE_MESSAGE = "任務狀態更新發生競爭，請稍後重試。"
# 錯誤訊息：內部請求無法辨識
BAD_REQUEST_MESSAGE = "無法辨識的任務服務請求"
# 錯誤訊息：任務已經結束，不能再認領
NOT_PROCESSING_MESSAGE = "任務已經結束"
# 錯誤訊息：任務已被其他 worker 認領
ALREADY_CLAIMED_MESSAGE = "任務已被其他 worker 認領"
# 錯誤訊息：任務已逾期
EXPIRED_MESSAGE = "任務已逾期"

# spec 範例的認領代號 A（小寫 UUID）
TOKEN_A = "00000000-0000-4000-8000-0000000000a1"
# spec 範例的認領代號 B（小寫 UUID），代表另一個 worker
TOKEN_B = "00000000-0000-4000-8000-0000000000b2"
# 認領請求帶的 Lambda request id
REQUEST_ID = "r-2"
# 範例表「Claims of regular jobs」的認領請求帶的 Lambda request id
REGULAR_REQUEST_ID = "r-3"
# 範例表「Claims of regular jobs」固定的現在時間（UTC 秒）
REGULAR_CLAIM_NOW = 1_900_000_010
# 事先保存在已認領任務裡的 Lambda request id：和認領請求帶的不同，用來確認同一個代號重送時不會改寫它
STORED_REQUEST_ID = "r-1"
# 範例表「Claim outcomes」中，事先保存的認領發生的時間（UTC 秒）
STORED_CLAIM_AT = 1_900_000_010
# 範例表「Result outcomes」中，大部分列所固定的現在時間（UTC 秒）：在期限之前
RESULT_NOW = 1_900_000_300
# 錯誤訊息：任務不是由這個認領代號認領
CLAIM_MISMATCH_MESSAGE = "任務不是由這個認領代號認領"
# worker 寫回失敗結果時，結果裡的錯誤訊息（spec 範例使用的文字）
PARSE_FAILED_ERROR = "服務暫時無法解析這篇文章，請稍後再重新提交。"
# complete 或 fail 沒有成功（回了錯誤代號）時，印出的那行紀錄的 event 欄位值
IGNORED_EVENT = "job_result_ignored"
# complete 或 fail 以函式錯誤結束（例外往外拋）時，印出的那行紀錄的 event 欄位值
FAILED_EVENT = "job_result_failed"
# job_result_ignored 紀錄會另外帶 parser 的 reason：任務已經結束、認領代號不符、任務已逾期；其他 reason 不帶
PARSER_LOGGED_REASONS = ("not_processing", "claim_mismatch", "expired")
# job_result_ignored 與 job_result_failed 的 job_id 最多寫幾個字元
LOGGED_JOB_ID_LENGTH = 64
# 5000 個字元的任務 ID：每 16 個字元重複一次，而 5000 不是 16 的倍數，所以留下開頭或結尾的 64 個字元，內容不一樣
VERY_LONG_JOB_ID = ("0123456789abcdef" * 313)[:5000]


def job_key(job_id: str) -> str:
    """回傳任務文件在 S3 的位置

    測試檔可以直接寫這個字串，架構看守只檢查 src/ 底下的程式。

    Args:
        job_id: 任務 ID
    """
    return f"jobs/{job_id}/{job_id}_results.json"


def log_key(job_id: str) -> str:
    """回傳擷取 log 在 S3 的位置

    Args:
        job_id: 任務 ID
    """
    return f"jobs/{job_id}/{job_id}_logs.json"


def completed_result() -> dict:
    """組出已完成任務保存的擷取結果：1 個圖片網址"""
    return {
        "total_images": 1,
        "successful_downloads": 1,
        "failure_downloads": 0,
        "image_urls": [IMAGE_URL],
        "errors": [],
        "elapsed_time": 0.5,
    }


def timeout_result(elapsed_time: int, error: str = AI_TIMEOUT_ERROR) -> dict:
    """組出任務逾時被標成失敗時保存的逾時結果

    Args:
        elapsed_time: 現在時間減去任務的 created_at（秒）
        error: 結果裡的錯誤訊息；沒有給時是 AI 任務的訊息，一般任務要給 REGULAR_TIMEOUT_ERROR
    """
    return {
        "total_images": 0,
        "successful_downloads": 0,
        "failure_downloads": 0,
        "image_urls": [],
        "errors": [error],
        "elapsed_time": elapsed_time,
    }


def rejected_result() -> dict:
    """組出派送被確定拒絕、任務被標成失敗時保存的結果：沒有圖片、一句錯誤訊息、耗時 0"""
    return {
        "total_images": 0,
        "successful_downloads": 0,
        "failure_downloads": 0,
        "image_urls": [],
        "errors": [DISPATCH_REJECTED_ERROR],
        "elapsed_time": 0,
    }


def build_ai_job(**changes: Any) -> dict:
    """組出事先放進 S3 的 AI 任務文件：處理中、還沒有結果、還沒有受理，期限是建立時間加 480 秒

    Args:
        **changes: 要蓋掉預設值的欄位，例如 status、expires_at、worker_claimed_at；可以放格式不對的值，模擬被寫壞的任務文件
    """
    return {
        "job_id": AI_JOB_ID,
        "status": "processing",
        "blog_url": AI_BLOG_URL,
        "result": None,
        "created_at": AI_CREATED_AT,
        "parser": "ai",
        "expires_at": AI_EXPIRES_AT,
        "dispatch_confirmed_at": None,
        "worker_claimed_at": None,
        **changes,
    }


def build_job_without_parser(**changes: Any) -> dict:
    """組出事先放進 S3 的、沒有 parser 欄位的任務文件：也沒有受理欄位，期限是建立時間加 300 秒

    用在兩種地方：不看 parser 的操作（確認派送、寫回結果等），以及要確認沒有 parser 欄位的任務
    在重送與認領時回 conflict 的案例。

    Args:
        **changes: 要蓋掉預設值的欄位
    """
    return {
        "job_id": AI_JOB_ID,
        "status": "processing",
        "blog_url": AI_BLOG_URL,
        "result": None,
        "created_at": AI_CREATED_AT,
        "expires_at": AI_CREATED_AT + 300,
        **changes,
    }


def build_submitted_regular_job(**changes: Any) -> dict:
    """組出事先放進 S3 的、由任務服務的 create 建立的一般任務文件：spec 範例的一般任務 ID 與網址，
    處理中、還沒有結果、還沒有受理，parser 是 regular，期限是建立時間加 480 秒

    Args:
        **changes: 要蓋掉預設值的欄位，例如 status、worker_claimed_at；可以放格式不對的值，模擬被寫壞的任務文件
    """
    return {
        "job_id": REGULAR_JOB_ID,
        "status": "processing",
        "blog_url": REGULAR_BLOG_URL,
        "result": None,
        "created_at": AI_CREATED_AT,
        "parser": "regular",
        "expires_at": AI_EXPIRES_AT,
        "dispatch_confirmed_at": None,
        "worker_claimed_at": None,
        **changes,
    }


def build_claimed_regular_job(claim_token: str, **changes: Any) -> dict:
    """組出事先放進 S3 的、已經被某個認領代號認領的一般任務文件（由任務服務的 create 建立，parser 是 regular）

    Args:
        claim_token: 事先保存的認領代號
        **changes: 要蓋掉預設值的欄位，例如 status、result
    """
    return build_submitted_regular_job(
        worker_claimed_at=STORED_CLAIM_AT,
        updated_at=STORED_CLAIM_AT,
        worker_claim_token=claim_token,
        worker_request_id=STORED_REQUEST_ID,
        **changes,
    )


def without_field(job: dict, field: str) -> dict:
    """回傳少了某個欄位的任務文件，模擬欄位缺少的情況

    Args:
        job: 原本的任務文件
        field: 要拿掉的欄位名稱
    """
    return {name: value for name, value in job.items() if name != field}


def settled_job(job: dict, now: int, error: str = AI_TIMEOUT_ERROR) -> dict:
    """依逾期的任務組出收斂之後應該保存的文件：狀態改成失敗、帶逾時結果、updated_at 是現在時間，其他欄位保留

    Args:
        job: 收斂之前保存的任務文件
        now: 收斂時的現在時間（UTC 秒）
        error: 逾時結果裡的錯誤訊息；沒有給時是 AI 任務的訊息，一般任務要給 REGULAR_TIMEOUT_ERROR
    """
    return {**job, "status": "failed", "updated_at": now, "result": timeout_result(now - job["created_at"], error)}


def confirmed_job(job: dict, now: int) -> dict:
    """依處理中的任務組出確認派送之後應該保存的文件：dispatch_confirmed_at 與 updated_at 是現在時間，其他欄位保留

    Args:
        job: 確認派送之前保存的任務文件
        now: 確認派送時的現在時間（UTC 秒）
    """
    return {**job, "dispatch_confirmed_at": now, "updated_at": now}


def rejected_job(job: dict, now: int) -> dict:
    """依處理中的任務組出拒絕派送之後應該保存的文件：狀態改成失敗、帶派送被拒絕的結果、updated_at 是現在時間，其他欄位保留

    Args:
        job: 拒絕派送之前保存的任務文件
        now: 拒絕派送時的現在時間（UTC 秒）
    """
    return {**job, "status": "failed", "updated_at": now, "result": rejected_result()}


def create_event(**changes: Any) -> dict:
    """組出任務服務的 create 請求事件：spec 範例使用的任務 ID、網址與 parser

    Args:
        **changes: 要蓋掉預設值的欄位；值可以是任何 JSON 值，用來模擬格式不對的請求
    """
    return {"op": "create", "job_id": AI_JOB_ID, "blog_url": AI_BLOG_URL, "parser": "ai", **changes}


def dispatch_event(op: str, job_id: str = AI_JOB_ID) -> dict:
    """組出任務服務的 confirm_dispatch 或 reject_dispatch 請求事件

    Args:
        op: 操作名稱，confirm_dispatch 或 reject_dispatch
        job_id: 任務 ID
    """
    return {"op": op, "job_id": job_id}


def claim_event(**changes: Any) -> dict:
    """組出任務服務的 claim 請求事件：spec 範例的任務 ID、認領代號 A、request id r-2 與 parser

    Args:
        **changes: 要蓋掉預設值的欄位；值可以是任何 JSON 值，用來模擬格式不對的請求
    """
    return {
        "op": "claim",
        "job_id": AI_JOB_ID,
        "claim_token": TOKEN_A,
        "request_id": REQUEST_ID,
        "parser": "ai",
        **changes,
    }


def claimed_job(job: dict, now: int, claim_token: str, request_id: str) -> dict:
    """依處理中、還沒有人認領的任務組出認領之後應該保存的文件：四個認領欄位寫上，其他欄位保留

    Args:
        job: 認領之前保存的任務文件
        now: 認領時的現在時間（UTC 秒），也是 worker_claimed_at 與 updated_at
        claim_token: 認領代號
        request_id: 認領請求帶的 Lambda request id
    """
    return {
        **job,
        "worker_claimed_at": now,
        "updated_at": now,
        "worker_claim_token": claim_token,
        "worker_request_id": request_id,
    }


def build_claimed_ai_job(claim_token: str, **changes: Any) -> dict:
    """組出事先放進 S3 的、已經被某個認領代號認領的 AI 任務文件

    Args:
        claim_token: 事先保存的認領代號
        **changes: 要蓋掉預設值的欄位，例如 expires_at
    """
    return build_ai_job(
        worker_claimed_at=STORED_CLAIM_AT,
        updated_at=STORED_CLAIM_AT,
        worker_claim_token=claim_token,
        worker_request_id=STORED_REQUEST_ID,
        **changes,
    )


def worker_result() -> dict:
    """組出 spec 範例的結果 R：worker 解析完成、2 張圖片都成功的結果"""
    return {
        "total_images": 2,
        "successful_downloads": 2,
        "failure_downloads": 0,
        "image_urls": [
            "https://blogfiles.pstatic.net/fixture/a.jpg?type=w3840",
            "https://blogfiles.pstatic.net/fixture/b.jpg?type=w3840",
        ],
        "errors": [],
        "elapsed_time": 42.5,
    }


def failed_parse_result() -> dict:
    """組出 worker 回報解析失敗時寫回的結果：沒有圖片、一句錯誤訊息"""
    return {
        "total_images": 0,
        "successful_downloads": 0,
        "failure_downloads": 0,
        "image_urls": [],
        "errors": [PARSE_FAILED_ERROR],
        "elapsed_time": 3.0,
    }


def complete_event(**changes: Any) -> dict:
    """組出任務服務的 complete 請求事件：spec 範例的任務 ID、認領代號 A 與結果 R

    Args:
        **changes: 要蓋掉預設值的欄位；值可以是任何 JSON 值，用來模擬格式不對的請求
    """
    return {"op": "complete", "job_id": AI_JOB_ID, "claim_token": TOKEN_A, "result": worker_result(), **changes}


def fail_result_event(result: Any, **changes: Any) -> dict:
    """組出任務服務的 fail 請求事件，帶 worker 的結果（沒有 timed_out）

    Args:
        result: 要放進事件的 result；可以是任何 JSON 值，用來模擬格式不對的請求
        **changes: 要蓋掉預設值的欄位
    """
    return {"op": "fail", "job_id": AI_JOB_ID, "claim_token": TOKEN_A, "result": result, **changes}


def fail_timeout_event(**changes: Any) -> dict:
    """組出任務服務的 fail 請求事件，帶 timed_out 為 true（worker 回報解析期限已到，沒有 result）

    Args:
        **changes: 要蓋掉預設值的欄位
    """
    return {"op": "fail", "job_id": AI_JOB_ID, "claim_token": TOKEN_A, "timed_out": True, **changes}


def saved_log_entries() -> list:
    """組出 spec 範例要保存的擷取 log：1 筆，帶時間（含小數）與中文訊息"""
    return [{"timestamp": 1900000020.5, "message": "開始擷取"}]


def saved_log_object(entries: list | None = None) -> dict:
    """組出 spec 範例保存後的擷取 log 物件：spec 範例的一般任務 ID 與 log 內容

    Args:
        entries: 要放進 logs 的內容；沒有給時是 saved_log_entries() 的 1 筆
    """
    return {"job_id": REGULAR_JOB_ID, "logs": saved_log_entries() if entries is None else entries}


def save_extraction_log_event(**changes: Any) -> dict:
    """組出任務服務的 save_extraction_log 請求事件：spec 範例的一般任務 ID、認領代號 A 與 1 筆 log

    Args:
        **changes: 要蓋掉預設值的欄位；值可以是任何 JSON 值，用來模擬格式不對的請求
    """
    return {
        "op": "save_extraction_log",
        "job_id": REGULAR_JOB_ID,
        "claim_token": TOKEN_A,
        "logs": saved_log_entries(),
        **changes,
    }


def result_written_job(job: dict, status: str, result: dict, now: int) -> dict:
    """依已認領的處理中任務組出寫回結果之後應該保存的文件：狀態與結果換掉、updated_at 是現在時間，其他欄位保留

    Args:
        job: 寫回之前保存的任務文件
        status: 寫回之後的狀態，completed 或 failed
        result: 寫回的結果
        now: 寫回時的現在時間（UTC 秒）
    """
    return {**job, "status": status, "result": result, "updated_at": now}


def ignored_entry(op: str, reason: str, job_id: str | None = AI_JOB_ID, **extra: Any) -> dict:
    """組出預期印出的 job_result_ignored 紀錄，欄位順序是 event、op、job_id、reason，再接額外欄位

    Args:
        op: 請求的 op，complete 或 fail
        reason: 預期的 reason，回傳的錯誤代號
        job_id: 預期的 job_id；None 代表這行紀錄沒有 job_id 欄位（請求的 job_id 不是字串）
        **extra: reason 另外帶的欄位，依印出的順序傳入：not_processing 帶 status（值可以是 None），
            not_processing、claim_mismatch、expired 帶 parser（值可以是 None），其他 reason 不傳
    """
    entry = {"event": IGNORED_EVENT, "op": op}
    if job_id is not None:
        entry["job_id"] = job_id
    entry["reason"] = reason
    entry.update(extra)
    return entry


def logged_parser(stored_job: dict | None) -> str | None:
    """預期紀錄帶的 parser：已保存任務的 parser 是字串時為原值；沒有任務、沒有 parser 欄位或它不是字串時為 None

    Args:
        stored_job: 事先保存的任務文件；None 代表 S3 裡沒有這個任務
    """
    parser = None if stored_job is None else stored_job.get("parser")
    return parser if isinstance(parser, str) else None


def ignored_entry_for_error(op: str, expected_error: dict, stored_job: dict | None) -> dict:
    """依預期的錯誤回傳值組出預期印出的 job_result_ignored 紀錄

    reason 是錯誤代號；代號是 not_processing 時，紀錄另帶 status，值和回傳值裡的 status 相同
    （字串，或不是字串時的 None），其他代號不帶 status。代號是 not_processing、claim_mismatch、expired 時，
    紀錄另帶 parser，值是已保存任務的 parser（見 logged_parser），其他代號不帶 parser。job_id 是 spec 範例的任務 ID。

    Args:
        op: 請求的 op，complete 或 fail
        expected_error: 預期的錯誤回傳值
        stored_job: 事先保存的任務文件；None 代表 S3 裡沒有這個任務
    """
    error = expected_error["error"]
    extra = {"status": error["status"]} if error["code"] == "not_processing" else {}
    if error["code"] in PARSER_LOGGED_REASONS:
        extra["parser"] = logged_parser(stored_job)
    return ignored_entry(op, error["code"], **extra)


def ignored_entries(output: str) -> list[dict]:
    """從標準輸出的文字挑出所有 job_result_ignored 紀錄，解析成 dict，依印出的順序排列

    Args:
        output: 這段期間印到標準輸出的文字
    """
    return [json.loads(line) for line in event_json_lines(output, IGNORED_EVENT)]


def failed_entry(op: str, error_type: str, job_id: str | None = AI_JOB_ID) -> dict:
    """組出預期印出的 job_result_failed 紀錄，欄位順序是 event、op、job_id、error_type

    Args:
        op: 請求的 op，complete 或 fail
        error_type: 預期的例外類別名稱
        job_id: 預期的 job_id；None 代表這行紀錄沒有 job_id 欄位（請求的 job_id 不是字串）
    """
    entry = {"event": FAILED_EVENT, "op": op}
    if job_id is not None:
        entry["job_id"] = job_id
    entry["error_type"] = error_type
    return entry


def failed_entries(output: str) -> list[dict]:
    """從標準輸出的文字挑出所有 job_result_failed 紀錄，解析成 dict，依印出的順序排列

    Args:
        output: 這段期間印到標準輸出的文字
    """
    return [json.loads(line) for line in event_json_lines(output, FAILED_EVENT)]


def error_result(code: str, message: str, *, retryable: bool = False, **extra: Any) -> dict:
    """組出規則失敗時預期的回傳值

    Args:
        code: 錯誤代號
        message: 錯誤訊息
        retryable: 預期的可否重試，只有 unavailable 是 True
        **extra: 這個錯誤代號才有的額外欄位（conflict 的 field、not_processing 的 status）
    """
    return {"ok": False, "error": {"code": code, "message": message, "retryable": retryable, **extra}}


class CreateJobIfAbsentTest(unittest.TestCase):
    """只在不存在時建立任務：不存在就寫入，已存在就拋出衝突且不覆蓋"""

    def test_create_the_job_when_nothing_is_stored(self):
        """任務文件不存在時：S3 裡的文件等於傳入的任務，寫入時帶著 IfNoneMatch 為 "*" 的條件"""
        backend = install_backend_fakes(self)

        repository.create_job_if_absent(JOB_ID, NEW_JOB)

        self.assertEqual(backend.s3.read_json(job_key(JOB_ID)), NEW_JOB)
        calls = backend.s3.calls_to("put_object", job_key(JOB_ID))
        self.assertEqual(len(calls), 1)
        self.assertEqual(calls[0].params["IfNoneMatch"], "*")

    def test_refuse_to_overwrite_a_stored_job(self):
        """任務文件已存在時：拋出 ConditionalWriteConflict，原本的內容與 ETag 都不變"""
        backend = install_backend_fakes(self)
        etag = backend.s3.seed_json(job_key(JOB_ID), STORED_JOB)

        with self.assertRaises(repository.ConditionalWriteConflict):
            repository.create_job_if_absent(JOB_ID, NEW_JOB)

        self.assertEqual(backend.s3.read_json(job_key(JOB_ID)), STORED_JOB)
        self.assertEqual(backend.s3.objects[job_key(JOB_ID)].etag, etag)

    def test_do_not_turn_other_s3_errors_into_a_conflict(self):
        """其他 S3 錯誤（例如 AccessDenied）照常往外拋，不會被當成衝突，也不會寫入任何內容"""
        backend = install_backend_fakes(self)
        backend.s3.fail("put_object", job_key(JOB_ID), "AccessDenied", 403)

        with self.assertRaises(ClientError) as raised:
            repository.create_job_if_absent(JOB_ID, NEW_JOB)

        self.assertEqual(raised.exception.response["Error"]["Code"], "AccessDenied")
        self.assertEqual(backend.s3.keys(), [])


class WriteOperationTestCase(unittest.TestCase):
    """各組寫入操作測試共用的準備與檢查：固定時鐘、任務服務自己的 context、呼叫入口的方法，以及保存結果的斷言"""

    def setUp(self):
        """固定時間在任務建立的時間，並準備任務服務自己的 Lambda context；需要調整現在時間時，用 self.clock"""
        self.clock = freeze_time(self, AI_CREATED_AT)
        # 任務服務自己的 Lambda context：函式名稱與 ARN 都和照片函式、打包服務不同
        self.context = job_service_context()

    def arrange(
        self, stored_job: dict | None, now: int = AI_CREATED_AT, job_id: str = AI_JOB_ID
    ) -> tuple[Backend, str | None]:
        """換上全新的替身，事先保存任務，並把現在時間調到指定的秒數

        Args:
            stored_job: 事先保存的任務文件；None 代表 S3 裡沒有這個任務
            now: 這次要固定的現在時間（UTC 秒）
            job_id: 事先保存的任務的 ID，決定任務文件放在 S3 的哪個位置；沒有給時是 spec 範例的 AI 任務 ID

        Returns:
            (接上替身的後端, 事先保存的任務文件的 ETag)；沒有保存任務時 ETag 是 None
        """
        backend = install_backend_fakes(self)
        etag = None if stored_job is None else backend.s3.seed_json(job_key(job_id), stored_job)
        self.clock.set(now)
        return backend, etag

    def call_job_service(self, event: Any) -> Any:
        """把事件交給任務服務的入口，回傳經過 JSON 來回的結果，也就是呼叫端實際收到的內容

        回傳值如果不能序列化成 JSON（例如帶了列舉以外的物件），json.dumps 會拋出例外，測試就失敗。

        Args:
            event: 要交給入口的事件，可以是任何 JSON 值
        """
        result = job_service_app.lambda_handler(event, self.context)
        return json.loads(json.dumps(result))

    def call_job_service_with_output(self, event: Any) -> tuple[Any, str]:
        """和 call_job_service 一樣，但同時擷取這次呼叫印到標準輸出的文字，用來檢查 job_result_ignored 紀錄

        Args:
            event: 要交給入口的事件，可以是任何 JSON 值

        Returns:
            (經過 JSON 來回的結果, 這次呼叫印到標準輸出的文字)
        """
        output = io.StringIO()
        with contextlib.redirect_stdout(output):
            result = self.call_job_service(event)
        return result, output.getvalue()

    def assert_error_result(self, result: Any, expected: dict):
        """檢查回傳值和預期完全相同，連型別都相同

        先比對 dict，再比對排序後序列化的文字：布林被寫成數字 0 或 1 時，dict 比對看不出來，序列化的文字會不同。

        Args:
            result: 入口回傳、經過 JSON 來回的結果
            expected: 預期的回傳值
        """
        self.assertEqual(result, expected)
        self.assertEqual(json.dumps(result, sort_keys=True), json.dumps(expected, sort_keys=True))

    def assert_job_unchanged(self, backend: Backend, stored_job: dict, etag: str | None, job_id: str = AI_JOB_ID):
        """檢查保存的任務維持原樣：內容與 ETag 都沒變，沒有任何 put_object

        Args:
            backend: 接上替身的後端
            stored_job: 事先保存的任務文件
            etag: 事先保存的任務文件的 ETag
            job_id: 任務 ID
        """
        key = job_key(job_id)
        self.assertEqual(backend.s3.read_json(key), stored_job, "任務應該維持原樣")
        self.assertEqual(backend.s3.objects[key].etag, etag, "ETag 應該維持原樣")
        self.assertEqual(backend.s3.calls_to("put_object"), [], "不該有任何 put_object")
        self.assertEqual(backend.s3.written_keys(), [])

    def assert_job_written_once(self, backend: Backend, expected_job: dict, etag: str | None, job_id: str = AI_JOB_ID):
        """檢查保存的任務被條件寫入剛好一次：寫入帶讀取時的 ETag，保存的是完整的預期文件，其他欄位原樣保留

        Args:
            backend: 接上替身的後端
            expected_job: 預期保存的完整任務文件
            etag: 事先保存的任務文件的 ETag，條件寫入的 IfMatch 應該等於它
            job_id: 任務 ID
        """
        key = job_key(job_id)
        writes = backend.s3.calls_to("put_object", key)
        self.assertEqual([call.params.get("IfMatch") for call in writes], [etag], "只該寫一次，帶讀取時的 ETag")
        self.assertEqual(writes[0].json_body(), expected_job)
        self.assertEqual(backend.s3.read_json(key), expected_job)
        self.assertEqual(backend.s3.written_keys(), [key])

    def assert_no_lambda_calls(self, backend: Backend):
        """檢查任務服務沒有呼叫任何 Lambda 函式：沒有非同步呼叫（派送 worker），也沒有同步呼叫"""
        self.assertEqual(backend.lambda_client.invocations, [])
        self.assertEqual(backend.lambda_client.sync_invocations, [])

    def lose_conditional_writes(
        self, backend: Backend, job: dict, *, changes: dict | None = None, times: int | None = None
    ) -> list[str]:
        """讓對任務文件的條件寫入被其他寫入者搶先，回傳每次條件寫入帶的 ETag（依嘗試順序）

        每次對任務文件帶 IfMatch 的寫入之前，先把文件改寫一次（預設仍是處理中、沒有受理，只多了 updated_at，ETag 換了），
        條件寫入就因為 ETag 不符而失敗。

        Args:
            backend: 接上替身的後端；任務文件要已經放進 S3
            job: 事先保存的任務文件，被搶先之後的文件以它為基礎
            changes: 被搶先之後，其他寫入者另外蓋到文件上的欄位（例如 worker_claimed_at）；None 代表不另外改
            times: 前幾次條件寫入會被搶先，之後的寫入照常成功；None 代表每次都被搶先
        """
        key = job_key(AI_JOB_ID)
        attempted_etags: list[str] = []

        def race_on_conditional_write(s3, operation, target_key, params, _call_number):
            """每次對任務文件的條件寫入之前，先改寫任務文件（次數用完後不再改寫）"""
            if target_key != key or operation != "put_object" or params.get("IfMatch") is None:
                return
            attempted_etags.append(params["IfMatch"])
            if times is not None and len(attempted_etags) > times:
                return
            s3.seed_json(key, {**job, "updated_at": AI_CREATED_AT + len(attempted_etags), **(changes or {})})

        backend.s3.before_operation = race_on_conditional_write
        return attempted_etags

    def lose_one_write_then_delete_the_job(self, backend: Backend, job: dict):
        """讓第一次條件寫入被搶先（任務被改寫），接著第二次讀取之前任務被刪掉，模擬重讀時任務已經不存在

        Args:
            backend: 接上替身的後端；任務文件要已經放進 S3
            job: 事先保存的任務文件，被改寫之後的文件以它為基礎
        """
        key = job_key(AI_JOB_ID)

        def change_then_delete_the_job(s3, operation, target_key, params, call_number):
            """第一次條件寫入之前先改寫任務（寫入因此被搶先）；第二次讀取之前再把任務刪掉"""
            if target_key != key:
                return
            if operation == "put_object" and params.get("IfMatch") is not None:
                s3.seed_json(key, {**job, "updated_at": AI_CREATED_AT + 1})
            elif operation == "get_object" and call_number == 2:
                s3.delete(key)

        backend.s3.before_operation = change_then_delete_the_job


@dataclass(frozen=True)
class ReplayCase:
    """範例表「Replay outcomes」的一列：事先保存的任務、現在時間，以及預期的下一步與保存的結果"""

    # 子測試名稱
    name: str
    # 事先保存的任務文件
    stored_job: dict
    # 這一列固定的現在時間（UTC 秒）
    now: int
    # 預期回傳的 next
    expected_next: str
    # 回傳之後保存的任務文件；None 代表維持原樣（不該有任何寫入）
    written_job: dict | None
    # 請求帶的 parser：ai 或 regular；沒有給時是 ai
    request_parser: str = "ai"


# 範例表「Replay outcomes」的全部六列，順序與 spec 相同
REPLAY_CASES = (
    ReplayCase(
        name="processing_before_the_deadline",
        stored_job=build_ai_job(),
        now=1_900_000_100,
        expected_next="dispatch",
        written_job=None,
    ),
    ReplayCase(
        name="processing_with_dispatch_confirmed_after_the_deadline",
        stored_job=build_ai_job(dispatch_confirmed_at=CONFIRMED_AT),
        now=1_900_000_600,
        expected_next="accepted",
        written_job=None,
    ),
    ReplayCase(
        name="processing_with_worker_claimed_after_the_deadline",
        stored_job=build_ai_job(worker_claimed_at=CLAIMED_AT),
        now=1_900_000_600,
        expected_next="accepted",
        written_job=None,
    ),
    ReplayCase(
        name="processing_exactly_at_the_deadline",
        stored_job=build_ai_job(),
        now=AI_EXPIRES_AT,
        expected_next="failed",
        written_job=settled_job(build_ai_job(), AI_EXPIRES_AT),
    ),
    ReplayCase(
        name="failed_without_acceptance",
        stored_job=build_ai_job(status="failed", result=rejected_result()),
        now=1_900_000_100,
        expected_next="failed",
        written_job=None,
    ),
    ReplayCase(
        name="completed_with_worker_claimed",
        stored_job=build_ai_job(status="completed", worker_claimed_at=CLAIMED_AT, result=completed_result()),
        now=1_900_000_100,
        expected_next="accepted",
        written_job=None,
    ),
)

# 補充的重送情況，順序規則與範例表相同：期限邊界、遠遠超過期限，
# 受理欄位優先於狀態，以及「只有最後兩條規則才需要看 expires_at」（已受理、失敗、完成的任務，expires_at 壞了也照樣決定）
EXTRA_REPLAY_CASES = (
    ReplayCase(
        name="processing_one_second_before_the_deadline",
        stored_job=build_ai_job(),
        now=AI_EXPIRES_AT - 1,
        expected_next="dispatch",
        written_job=None,
    ),
    ReplayCase(
        name="processing_long_after_the_deadline",
        stored_job=build_ai_job(),
        now=1_900_000_900,
        expected_next="failed",
        written_job=settled_job(build_ai_job(), 1_900_000_900),
    ),
    ReplayCase(
        name="failed_with_worker_claimed",
        stored_job=build_ai_job(status="failed", worker_claimed_at=CLAIMED_AT, result=rejected_result()),
        now=1_900_000_100,
        expected_next="accepted",
        written_job=None,
    ),
    ReplayCase(
        name="completed_without_acceptance",
        stored_job=build_ai_job(status="completed", result=completed_result()),
        now=1_900_000_100,
        expected_next="accepted",
        written_job=None,
    ),
    ReplayCase(
        name="accepted_job_with_a_deadline_that_is_not_an_integer",
        stored_job=build_ai_job(worker_claimed_at=CLAIMED_AT, expires_at="soon"),
        now=PAST_DEADLINE,
        expected_next="accepted",
        written_job=None,
    ),
    ReplayCase(
        name="failed_job_with_a_deadline_that_is_not_an_integer",
        stored_job=build_ai_job(status="failed", result=rejected_result(), expires_at="soon"),
        now=PAST_DEADLINE,
        expected_next="failed",
        written_job=None,
    ),
    ReplayCase(
        name="completed_job_without_a_deadline",
        stored_job=without_field(build_ai_job(status="completed", result=completed_result()), "expires_at"),
        now=PAST_DEADLINE,
        expected_next="accepted",
        written_job=None,
    ),
)

# 一般任務（請求的 parser 是 regular）的重送情況，順序規則與範例表相同。
# 保存的任務都是 parser 為 regular 的（任務服務的 create 建立的）；
# 沒有 parser 欄位的任務不在這裡，它和任何請求都不符，見 MISMATCH_CASES
REGULAR_REPLAY_CASES = (
    ReplayCase(
        name="regular_processing_before_the_deadline",
        stored_job=build_ai_job(parser="regular"),
        now=1_900_000_100,
        expected_next="dispatch",
        written_job=None,
        request_parser="regular",
    ),
    ReplayCase(
        name="regular_with_dispatch_confirmed_after_the_deadline",
        stored_job=build_ai_job(parser="regular", dispatch_confirmed_at=CONFIRMED_AT),
        now=1_900_000_600,
        expected_next="accepted",
        written_job=None,
        request_parser="regular",
    ),
    ReplayCase(
        name="regular_with_worker_claimed_after_the_deadline",
        stored_job=build_ai_job(parser="regular", worker_claimed_at=CLAIMED_AT),
        now=1_900_000_600,
        expected_next="accepted",
        written_job=None,
        request_parser="regular",
    ),
    ReplayCase(
        name="regular_processing_exactly_at_the_deadline",
        stored_job=build_ai_job(parser="regular"),
        now=AI_EXPIRES_AT,
        expected_next="failed",
        written_job=settled_job(build_ai_job(parser="regular"), AI_EXPIRES_AT, REGULAR_TIMEOUT_ERROR),
        request_parser="regular",
    ),
    ReplayCase(
        name="regular_failed_without_acceptance",
        stored_job=build_ai_job(parser="regular", status="failed", result=rejected_result()),
        now=1_900_000_100,
        expected_next="failed",
        written_job=None,
        request_parser="regular",
    ),
    ReplayCase(
        name="regular_completed_with_worker_claimed",
        stored_job=build_ai_job(
            parser="regular", status="completed", worker_claimed_at=CLAIMED_AT, result=completed_result()
        ),
        now=1_900_000_100,
        expected_next="accepted",
        written_job=None,
        request_parser="regular",
    ),
)


@dataclass(frozen=True)
class MismatchCase:
    """範例表「Conflicting submissions」的一列：事先保存的任務、請求相對預設值改了什麼，以及預期的 field"""

    # 子測試名稱
    name: str
    # 事先保存的任務文件
    stored_job: dict
    # 請求相對於預設 create 事件（spec 範例的任務 ID、網址、parser 為 ai）蓋掉的欄位
    request_changes: dict
    # 預期 conflict 帶的 field
    expected_field: str


# 範例表「Conflicting submissions」的四列，順序與 spec 相同
MISMATCH_CASES = (
    MismatchCase(
        name="blog_url_differs",
        stored_job=build_ai_job(),
        request_changes={"blog_url": OTHER_BLOG_URL},
        expected_field="blog_url",
    ),
    MismatchCase(
        name="stored_job_has_no_parser",
        stored_job=build_job_without_parser(),
        request_changes={},
        expected_field="parser",
    ),
    MismatchCase(
        name="stored_job_has_no_parser_and_the_request_is_regular_with_the_same_blog_url",
        stored_job=build_job_without_parser(),
        request_changes={"parser": "regular"},
        expected_field="parser",
    ),
    MismatchCase(
        name="stored_ai_job_and_regular_request",
        stored_job=build_ai_job(),
        request_changes={"parser": "regular"},
        expected_field="parser",
    ),
)

# 補充的不符情況：parser 先於網址判斷、網址逐字比對（結尾斜線、大小寫都算不同）、
# 保存的 parser 是別的值，以及不符的判斷排在受理、失敗之前（已受理或已失敗的任務，換了網址照樣回 conflict）；
# 一般任務的情況：保存的 regular 任務被 ai 請求重送、網址不同、
# 保存的 parser 欄位存在卻是 null 或大小寫不同的值，這些都和請求的 parser 不符
EXTRA_MISMATCH_CASES = (
    MismatchCase(
        name="both_parser_and_blog_url_differ",
        stored_job=build_job_without_parser(),
        request_changes={"blog_url": OTHER_BLOG_URL},
        expected_field="parser",
    ),
    MismatchCase(
        name="blog_url_differs_by_a_trailing_slash",
        stored_job=build_ai_job(),
        request_changes={"blog_url": AI_BLOG_URL + "/"},
        expected_field="blog_url",
    ),
    MismatchCase(
        name="blog_url_differs_by_letter_case",
        stored_job=build_ai_job(),
        request_changes={"blog_url": AI_BLOG_URL.upper()},
        expected_field="blog_url",
    ),
    MismatchCase(
        name="stored_parser_is_another_value",
        stored_job=build_ai_job(parser="other"),
        request_changes={},
        expected_field="parser",
    ),
    MismatchCase(
        name="accepted_job_with_another_blog_url",
        stored_job=build_ai_job(worker_claimed_at=CLAIMED_AT),
        request_changes={"blog_url": OTHER_BLOG_URL},
        expected_field="blog_url",
    ),
    MismatchCase(
        name="failed_job_with_another_blog_url",
        stored_job=build_ai_job(status="failed", result=rejected_result()),
        request_changes={"blog_url": OTHER_BLOG_URL},
        expected_field="blog_url",
    ),
    MismatchCase(
        name="stored_regular_job_and_ai_request",
        stored_job=build_ai_job(parser="regular"),
        request_changes={},
        expected_field="parser",
    ),
    MismatchCase(
        name="stored_regular_job_with_another_blog_url",
        stored_job=build_ai_job(parser="regular"),
        request_changes={"parser": "regular", "blog_url": OTHER_BLOG_URL},
        expected_field="blog_url",
    ),
    MismatchCase(
        name="stored_parser_is_null_and_request_is_regular",
        stored_job=build_ai_job(parser=None),
        request_changes={"parser": "regular"},
        expected_field="parser",
    ),
    MismatchCase(
        name="stored_parser_differs_in_letter_case",
        stored_job=build_ai_job(parser="Regular"),
        request_changes={"parser": "regular"},
        expected_field="parser",
    ),
)


@dataclass(frozen=True)
class MalformedCase:
    """重送時無法判斷的一種任務：事先保存的任務文件，以及現在時間"""

    # 子測試名稱
    name: str
    # 事先保存的任務文件
    stored_job: dict
    # 這一列固定的現在時間（UTC 秒）
    now: int


# 補充的無法判斷的任務：處理中任務的期限缺少、是 null、布林、浮點數，以及狀態不認得（缺少、字串、數字、清單）。
# 受理欄位都是 null，所以一定會走到需要期限或狀態的規則
MALFORMED_CASES = (
    MalformedCase("deadline_is_missing", without_field(build_ai_job(), "expires_at"), PAST_DEADLINE),
    MalformedCase("deadline_is_null", build_ai_job(expires_at=None), PAST_DEADLINE),
    MalformedCase("deadline_is_a_boolean", build_ai_job(expires_at=True), PAST_DEADLINE),
    MalformedCase("deadline_is_a_float", build_ai_job(expires_at=float(AI_EXPIRES_AT)), PAST_DEADLINE),
    MalformedCase("status_is_missing", without_field(build_ai_job(), "status"), AI_CREATED_AT),
    MalformedCase("status_is_unknown", build_ai_job(status="archived"), AI_CREATED_AT),
    MalformedCase("status_is_a_number", build_ai_job(status=5), AI_CREATED_AT),
    MalformedCase("status_is_a_list", build_ai_job(status=["processing"]), AI_CREATED_AT),
)


class CreateSubmissionTest(WriteOperationTestCase):
    """create：建立提交的任務，已存在時依重送規則回傳下一步（spec 的 Requirement：The job service creates and replays submitted jobs）"""

    def assert_replay(self, case: ReplayCase):
        """檢查一種重送情況：回 created 為 false 與預期的 next，保存的任務維持原樣或剛好被條件寫入一次，沒有呼叫 Lambda

        Args:
            case: 範例表的一列
        """
        backend, etag = self.arrange(case.stored_job, case.now)

        result = self.call_job_service(create_event(parser=case.request_parser))

        expected_job = case.stored_job if case.written_job is None else case.written_job
        self.assertEqual(result, {"ok": True, "created": False, "next": case.expected_next, "job": expected_job})
        self.assertIs(result["created"], False)
        if case.written_job is None:
            self.assert_job_unchanged(backend, case.stored_job, etag)
        else:
            self.assert_job_written_once(backend, case.written_job, etag)
        self.assert_no_lambda_calls(backend)

    def assert_mismatch(self, case: MismatchCase):
        """檢查一種不符的情況：回 conflict、固定的訊息與預期的 field，保存的任務維持原樣

        Args:
            case: 範例表的一列
        """
        backend, etag = self.arrange(case.stored_job, AI_CREATED_AT + 100)

        result = self.call_job_service(create_event(**case.request_changes))

        self.assert_error_result(result, error_result("conflict", CONFLICT_MESSAGE, field=case.expected_field))
        self.assert_job_unchanged(backend, case.stored_job, etag)
        self.assert_no_lambda_calls(backend)

    # spectra-scenario: backend-job-service / Create a new AI job
    def test_create_a_new_ai_job(self):
        """沒有任務時：回 created 為 true、next 為 dispatch 與新任務；回傳與保存的任務相同，
        只寫入一次，寫入帶著只在不存在時才建立的條件，沒有呼叫 Lambda
        """
        backend, _ = self.arrange(None)
        key = job_key(AI_JOB_ID)

        result = self.call_job_service(create_event())

        expected_job = {
            "job_id": AI_JOB_ID,
            "status": "processing",
            "blog_url": AI_BLOG_URL,
            "result": None,
            "created_at": 1_900_000_000,
            "parser": "ai",
            "expires_at": 1_900_000_480,
            "dispatch_confirmed_at": None,
            "worker_claimed_at": None,
        }
        self.assertEqual(result, {"ok": True, "created": True, "next": "dispatch", "job": expected_job})
        self.assertIs(result["created"], True)
        self.assertEqual(backend.s3.read_json(key), expected_job)
        writes = backend.s3.calls_to("put_object")
        self.assertEqual([call.key for call in writes], [key])
        self.assertEqual(writes[0].params["IfNoneMatch"], "*")
        self.assertNotIn("IfMatch", writes[0].params)
        self.assertEqual(writes[0].json_body(), expected_job)
        self.assert_no_lambda_calls(backend)

    # spectra-scenario: backend-job-service / Create a new regular job
    def test_create_a_new_regular_job(self):
        """沒有任務時：回 created 為 true、next 為 dispatch 與新的一般任務（parser 是 regular，期限和 AI 任務一樣是 480 秒）；
        回傳與保存的任務相同，只寫入一次，寫入帶著只在不存在時才建立的條件，沒有呼叫 Lambda
        """
        backend, _ = self.arrange(None, job_id=REGULAR_JOB_ID)
        key = job_key(REGULAR_JOB_ID)

        result = self.call_job_service(create_event(job_id=REGULAR_JOB_ID, blog_url=REGULAR_BLOG_URL, parser="regular"))

        expected_job = {
            "job_id": REGULAR_JOB_ID,
            "status": "processing",
            "blog_url": REGULAR_BLOG_URL,
            "result": None,
            "created_at": 1_900_000_000,
            "parser": "regular",
            "expires_at": 1_900_000_480,
            "dispatch_confirmed_at": None,
            "worker_claimed_at": None,
        }
        self.assertEqual(result, {"ok": True, "created": True, "next": "dispatch", "job": expected_job})
        self.assertIs(result["created"], True)
        self.assertEqual(backend.s3.read_json(key), expected_job)
        writes = backend.s3.calls_to("put_object")
        self.assertEqual([call.key for call in writes], [key])
        self.assertEqual(writes[0].params["IfNoneMatch"], "*")
        self.assertNotIn("IfMatch", writes[0].params)
        self.assertEqual(writes[0].json_body(), expected_job)
        self.assert_no_lambda_calls(backend)

    # spectra-scenario: backend-job-service / Settle an expired regular job on replay
    def test_settle_an_expired_regular_job_on_replay(self):
        """處理中、沒有受理的一般任務，現在時間剛好是期限：用同樣的 job_id、網址與 regular 重送，回 created 為 false 與 next 為 failed；
        任務被條件寫入成失敗，updated_at 是現在時間，結果的錯誤訊息是一般任務的逾時訊息，elapsed_time 是 480，沒有呼叫 Lambda
        """
        stored_job = build_submitted_regular_job()
        backend, etag = self.arrange(stored_job, AI_EXPIRES_AT, job_id=REGULAR_JOB_ID)

        result = self.call_job_service(create_event(job_id=REGULAR_JOB_ID, blog_url=REGULAR_BLOG_URL, parser="regular"))

        expected_job = settled_job(stored_job, AI_EXPIRES_AT, REGULAR_TIMEOUT_ERROR)
        self.assertEqual(result, {"ok": True, "created": False, "next": "failed", "job": expected_job})
        self.assertIs(result["created"], False)
        self.assertEqual(result["job"]["status"], "failed")
        self.assertEqual(result["job"]["updated_at"], 1_900_000_480)
        self.assertEqual(result["job"]["result"]["errors"], ["照片擷取逾時，請重新提交文章。"])
        self.assertEqual(result["job"]["result"]["elapsed_time"], 480)
        self.assert_job_written_once(backend, expected_job, etag, REGULAR_JOB_ID)
        self.assert_no_lambda_calls(backend)

    def test_replay_a_regular_submission_for_an_existing_job(self):
        """一般任務（請求的 parser 是 regular）的重送：保存的任務是 regular，不會被判成 parser 不符；
        結果和 AI 任務的重送規則一致，逾期收斂寫的是一般任務的逾時訊息
        """
        for case in REGULAR_REPLAY_CASES:
            with self.subTest(case_name=case.name):
                self.assert_replay(case)

    # spectra-scenario: backend-job-service / Replay a submission for an existing job
    # spectra-scenario: backend-job-service / Replay a submission for an existing job / Replay outcomes
    def test_replay_a_submission_for_an_existing_job(self):
        """範例表每一列各用一個全新的後端：回 created 為 false 與預期的 next；逾期未受理的處理中任務被收斂成失敗，
        其餘任務原樣回傳而且內容與 ETag 都沒變
        """
        for case in REPLAY_CASES:
            with self.subTest(case_name=case.name):
                self.assert_replay(case)

    def test_replay_the_other_stored_jobs(self):
        """補充的重送情況：期限邊界、遠遠超過期限、受理欄位優先於狀態，
        以及已受理、失敗、完成的任務不看 expires_at（它壞了也照樣回傳下一步）
        """
        for case in EXTRA_REPLAY_CASES:
            with self.subTest(case_name=case.name):
                self.assert_replay(case)

    # spectra-scenario: backend-job-service / Reject a submission that conflicts with the stored job
    # spectra-scenario: backend-job-service / Reject a submission that conflicts with the stored job / Conflicting submissions
    def test_reject_a_submission_that_conflicts_with_the_stored_job(self):
        """範例表每一列各用一個全新的後端：回 conflict、固定的訊息、retryable 為 false 與不符的 field，保存的任務不變；
        保存的任務沒有 parser 欄位時，不論請求的 parser 是 ai 或 regular（網址相同）都回 parser 不符
        """
        for case in MISMATCH_CASES:
            with self.subTest(case_name=case.name):
                self.assert_mismatch(case)

    def test_decide_the_mismatch_in_order(self):
        """補充的不符情況：parser 先於網址判斷、網址逐字比對，不符的判斷排在受理與失敗之前"""
        for case in EXTRA_MISMATCH_CASES:
            with self.subTest(case_name=case.name):
                self.assert_mismatch(case)

    # spectra-scenario: backend-job-service / Report malformed or contended replays
    # spectra-scenario: backend-job-service / Report malformed or contended replays / Replays that cannot be decided
    def test_report_malformed_when_the_deadline_is_not_an_integer(self):
        """處理中、沒有受理的任務，expires_at 是字串 "soon"：回 malformed、retryable 為 false，保存的任務不變"""
        stored_job = build_ai_job(expires_at="soon")
        backend, etag = self.arrange(stored_job, PAST_DEADLINE)

        result = self.call_job_service(create_event())

        self.assert_error_result(result, error_result("malformed", MALFORMED_MESSAGE))
        self.assert_job_unchanged(backend, stored_job, etag)
        self.assert_no_lambda_calls(backend)

    def test_report_malformed_for_the_other_stored_jobs_it_cannot_decide(self):
        """補充：處理中任務的期限缺少、是 null、布林或浮點數，或保存的狀態不認得，一律回 malformed，保存的任務不變"""
        for case in MALFORMED_CASES:
            with self.subTest(case_name=case.name):
                backend, etag = self.arrange(case.stored_job, case.now)

                result = self.call_job_service(create_event())

                self.assert_error_result(result, error_result("malformed", MALFORMED_MESSAGE))
                self.assert_job_unchanged(backend, case.stored_job, etag)
                self.assert_no_lambda_calls(backend)

    # spectra-scenario: backend-job-service / Report malformed or contended replays
    # spectra-scenario: backend-job-service / Report malformed or contended replays / Replays that cannot be decided
    def test_ask_client_to_retry_when_settling_keeps_conflicting(self):
        """逾期、沒有受理的處理中任務，每次條件寫入之前其他寫入者都先改過任務文件（仍是處理中、沒有受理）：
        嘗試 3 次後回可重試的 unavailable，第 4 次沒有發生，任務仍是處理中
        """
        stored_job = build_ai_job()
        key = job_key(AI_JOB_ID)
        backend, etag = self.arrange(stored_job, PAST_DEADLINE)
        attempted_etags = self.lose_conditional_writes(backend, stored_job)

        result = self.call_job_service(create_event())

        self.assert_error_result(result, error_result("unavailable", UNAVAILABLE_MESSAGE, retryable=True))
        # 剛好嘗試 3 次，第一次帶讀取時的 ETag，之後每次都帶重讀時拿到的新 ETag，沒有第 4 次
        self.assertEqual(len(attempted_etags), WRITE_ATTEMPTS)
        self.assertEqual(attempted_etags[0], etag)
        self.assertEqual(len(set(attempted_etags)), WRITE_ATTEMPTS)
        self.assertEqual(len(backend.s3.calls_to("put_object", key)), WRITE_ATTEMPTS)
        self.assertEqual(len(backend.s3.calls_to("get_object", key)), WRITE_ATTEMPTS)
        saved_job = backend.s3.read_json(key)
        self.assertEqual(saved_job["status"], "processing")
        self.assertIsNone(saved_job["result"])
        self.assertIsNone(saved_job["dispatch_confirmed_at"])
        self.assertIsNone(saved_job["worker_claimed_at"])
        self.assert_no_lambda_calls(backend)

    def test_settle_again_after_a_settling_write_loses_once(self):
        """逾期、沒有受理的任務，第一次條件寫入被搶先（任務仍是處理中、沒有受理）：重讀後再判斷，
        第二次帶新的 ETag 寫入成功，保存的是收斂成失敗的完整文件，沒有第 3 次寫入
        """
        stored_job = build_ai_job()
        key = job_key(AI_JOB_ID)
        backend, etag = self.arrange(stored_job, PAST_DEADLINE)
        attempted_etags = self.lose_conditional_writes(backend, stored_job, times=1)

        result = self.call_job_service(create_event())

        expected_job = settled_job(stored_job, PAST_DEADLINE)
        self.assertEqual(result, {"ok": True, "created": False, "next": "failed", "job": expected_job})
        self.assertEqual(len(attempted_etags), 2)
        self.assertEqual(attempted_etags[0], etag)
        self.assertNotEqual(attempted_etags[1], etag)
        self.assertEqual(len(backend.s3.calls_to("get_object", key)), 2)
        self.assertEqual(backend.s3.read_json(key), expected_job)
        self.assert_no_lambda_calls(backend)

    def test_return_accepted_when_a_settling_write_loses_to_a_claim(self):
        """逾期、沒有受理的任務，收斂的條件寫入被 worker 的認領搶先：重讀後看到已受理，回 accepted，不再寫入，
        保存的是 worker 寫下的任務
        """
        stored_job = build_ai_job()
        key = job_key(AI_JOB_ID)
        claim = {"worker_claimed_at": 1_900_000_450}
        backend, _ = self.arrange(stored_job, PAST_DEADLINE)
        attempted_etags = self.lose_conditional_writes(backend, stored_job, changes=claim, times=1)

        result = self.call_job_service(create_event())

        claimed_job = {**stored_job, "updated_at": AI_CREATED_AT + 1, **claim}
        self.assertEqual(result, {"ok": True, "created": False, "next": "accepted", "job": claimed_job})
        self.assertEqual(len(attempted_etags), 1)
        self.assertEqual(len(backend.s3.calls_to("get_object", key)), 2)
        self.assertEqual(backend.s3.read_json(key), claimed_job)
        self.assert_no_lambda_calls(backend)

    def test_replay_when_the_create_loses_to_the_same_submission(self):
        """沒有任務、讀完之後別人先建立了同一網址的任務：建立的寫入失敗，重讀後依重送規則回 created 為 false、next 為 dispatch，
        保存的是別人建立的任務，沒有被覆蓋
        """
        key = job_key(AI_JOB_ID)
        backend, _ = self.arrange(None, 1_900_000_100)
        other_job = build_ai_job(created_at=1_900_000_050, expires_at=1_900_000_530)
        seeded_etags: list[str] = []

        def create_the_job_first(s3, operation, target_key, params, _call_number):
            """在這個任務的建立寫入之前，別人先建立了它"""
            if target_key == key and operation == "put_object" and params.get("IfNoneMatch") == "*":
                seeded_etags.append(s3.seed_json(key, other_job))

        backend.s3.before_operation = create_the_job_first

        result = self.call_job_service(create_event())

        self.assertEqual(result, {"ok": True, "created": False, "next": "dispatch", "job": other_job})
        self.assertIs(result["created"], False)
        # 建立的寫入只嘗試一次（失敗），之後只重讀，沒有再寫
        self.assertEqual(len(backend.s3.calls_to("put_object", key)), 1)
        self.assertEqual(len(backend.s3.calls_to("get_object", key)), 2)
        self.assertEqual(backend.s3.read_json(key), other_job)
        self.assertEqual(backend.s3.objects[key].etag, seeded_etags[0])
        self.assert_no_lambda_calls(backend)

    def test_report_conflict_when_the_create_loses_to_another_submission(self):
        """沒有任務、讀完之後別人先建立了同一個任務 ID 但網址不同的任務：重讀後回 conflict 與 blog_url，保存的是別人建立的任務"""
        key = job_key(AI_JOB_ID)
        backend, _ = self.arrange(None, 1_900_000_100)
        other_job = build_ai_job(blog_url=OTHER_BLOG_URL)

        def create_the_job_first(s3, operation, target_key, params, _call_number):
            """在這個任務的建立寫入之前，別人先建立了它"""
            if target_key == key and operation == "put_object" and params.get("IfNoneMatch") == "*":
                s3.seed_json(key, other_job)

        backend.s3.before_operation = create_the_job_first

        result = self.call_job_service(create_event())

        self.assert_error_result(result, error_result("conflict", CONFLICT_MESSAGE, field="blog_url"))
        self.assertEqual(backend.s3.read_json(key), other_job)
        self.assertEqual(len(backend.s3.calls_to("put_object", key)), 1)
        self.assert_no_lambda_calls(backend)

    def test_keep_the_blog_url_as_it_is_without_checking_the_naver_rules(self):
        """任務服務不檢查網址是不是 Naver 文章網址：任何非空字串都照樣建立任務，保存的網址和送來的逐字相同（不去空白、不改寫）"""
        for blog_url in ("not a naver url", "http://example.com/a?b=c#d", " 網址前後有空白 "):
            with self.subTest(blog_url=blog_url):
                backend, _ = self.arrange(None)

                result = self.call_job_service(create_event(blog_url=blog_url))

                self.assertIs(result["created"], True)
                self.assertEqual(result["job"]["blog_url"], blog_url)
                self.assertEqual(backend.s3.read_json(job_key(AI_JOB_ID))["blog_url"], blog_url)

    def test_ignore_extra_fields_in_the_request(self):
        """請求裡多出的欄位忽略：照樣建立任務，保存的任務不含多出的欄位"""
        backend, _ = self.arrange(None)

        result = self.call_job_service(create_event(note="多出來的欄位", extra={"a": 1}))

        self.assertIs(result["created"], True)
        self.assertEqual(result["next"], "dispatch")
        self.assertNotIn("note", backend.s3.read_json(job_key(AI_JOB_ID)))
        self.assertNotIn("extra", backend.s3.read_json(job_key(AI_JOB_ID)))


@dataclass(frozen=True)
class DispatchCase:
    """範例表「Dispatch outcomes」的一列：事先保存的任務、操作、現在時間，以及預期的下一步與保存的結果"""

    # 子測試名稱
    name: str
    # 事先保存的任務文件
    stored_job: dict
    # 要送出的操作，confirm_dispatch 或 reject_dispatch
    op: str
    # 這一列固定的現在時間（UTC 秒）
    now: int
    # 預期回傳的 next
    expected_next: str
    # 回傳之後保存的任務文件；None 代表維持原樣（不該有任何寫入）
    written_job: dict | None


# 範例表「Dispatch outcomes」的全部八列，順序與 spec 相同；最後一列確認受理欄位優先於狀態
DISPATCH_CASES = (
    DispatchCase(
        name="confirm_processing_without_acceptance",
        stored_job=build_ai_job(),
        op="confirm_dispatch",
        now=DISPATCH_NOW,
        expected_next="accepted",
        written_job=confirmed_job(build_ai_job(), DISPATCH_NOW),
    ),
    DispatchCase(
        name="confirm_processing_with_worker_claimed",
        stored_job=build_ai_job(worker_claimed_at=1_900_000_004),
        op="confirm_dispatch",
        now=DISPATCH_NOW,
        expected_next="accepted",
        written_job=None,
    ),
    DispatchCase(
        name="confirm_failed_without_acceptance",
        stored_job=build_ai_job(status="failed", result=rejected_result()),
        op="confirm_dispatch",
        now=DISPATCH_NOW,
        expected_next="failed",
        written_job=None,
    ),
    DispatchCase(
        name="confirm_processing_after_the_deadline",
        stored_job=build_ai_job(expires_at=1_900_000_001),
        op="confirm_dispatch",
        now=DISPATCH_NOW,
        expected_next="accepted",
        written_job=confirmed_job(build_ai_job(expires_at=1_900_000_001), DISPATCH_NOW),
    ),
    DispatchCase(
        name="reject_processing_without_acceptance",
        stored_job=build_ai_job(),
        op="reject_dispatch",
        now=DISPATCH_NOW,
        expected_next="failed",
        written_job=rejected_job(build_ai_job(), DISPATCH_NOW),
    ),
    DispatchCase(
        name="reject_processing_with_dispatch_confirmed",
        stored_job=build_ai_job(dispatch_confirmed_at=1_900_000_003),
        op="reject_dispatch",
        now=DISPATCH_NOW,
        expected_next="accepted",
        written_job=None,
    ),
    DispatchCase(
        name="reject_completed_with_worker_claimed",
        stored_job=build_ai_job(status="completed", worker_claimed_at=1_900_000_004, result=completed_result()),
        op="reject_dispatch",
        now=DISPATCH_NOW,
        expected_next="accepted",
        written_job=None,
    ),
    DispatchCase(
        name="reject_failed_with_worker_claimed",
        stored_job=build_ai_job(status="failed", worker_claimed_at=1_900_000_004, result=failed_parse_result()),
        op="reject_dispatch",
        now=DISPATCH_NOW,
        expected_next="accepted",
        written_job=None,
    ),
)

# 補充的派送結果：兩個操作都不看期限（逾期很久也照樣寫入，拒絕寫的是派送被拒絕的結果，不是逾時結果）、
# 沒有受理的已失敗任務原樣回 failed、已完成的任務即使沒有受理欄位也回 accepted
EXTRA_DISPATCH_CASES = (
    DispatchCase(
        name="reject_processing_long_after_the_deadline",
        stored_job=build_ai_job(),
        op="reject_dispatch",
        now=1_900_000_900,
        expected_next="failed",
        written_job=rejected_job(build_ai_job(), 1_900_000_900),
    ),
    DispatchCase(
        name="confirm_processing_long_after_the_deadline",
        stored_job=build_ai_job(),
        op="confirm_dispatch",
        now=1_900_000_900,
        expected_next="accepted",
        written_job=confirmed_job(build_ai_job(), 1_900_000_900),
    ),
    DispatchCase(
        name="reject_failed_without_acceptance",
        stored_job=build_ai_job(status="failed", result=rejected_result()),
        op="reject_dispatch",
        now=DISPATCH_NOW,
        expected_next="failed",
        written_job=None,
    ),
    DispatchCase(
        name="confirm_completed_without_acceptance",
        stored_job=build_ai_job(status="completed", result=completed_result()),
        op="confirm_dispatch",
        now=DISPATCH_NOW,
        expected_next="accepted",
        written_job=None,
    ),
    DispatchCase(
        name="confirm_job_without_a_parser",
        stored_job=build_job_without_parser(),
        op="confirm_dispatch",
        now=DISPATCH_NOW,
        expected_next="accepted",
        written_job=confirmed_job(build_job_without_parser(), DISPATCH_NOW),
    ),
)

# 確認派送與拒絕派送都要能處理的兩個操作名稱
DISPATCH_OPS = ("confirm_dispatch", "reject_dispatch")


class DispatchOutcomeTest(WriteOperationTestCase):
    """confirm_dispatch 與 reject_dispatch：記錄派送的結果（spec 的 Requirement：The job service records the dispatch outcome）"""

    def assert_dispatch_outcome(self, case: DispatchCase):
        """檢查一種派送結果：回 ok 與預期的 next，保存的任務維持原樣或剛好被條件寫入一次，沒有呼叫 Lambda

        Args:
            case: 範例表的一列
        """
        backend, etag = self.arrange(case.stored_job, case.now)

        result = self.call_job_service(dispatch_event(case.op))

        expected_job = case.stored_job if case.written_job is None else case.written_job
        self.assertEqual(result, {"ok": True, "next": case.expected_next, "job": expected_job})
        if case.written_job is None:
            self.assert_job_unchanged(backend, case.stored_job, etag)
        else:
            self.assert_job_written_once(backend, case.written_job, etag)
        self.assert_no_lambda_calls(backend)

    # spectra-scenario: backend-job-service / Record the dispatch outcome
    # spectra-scenario: backend-job-service / Record the dispatch outcome / Dispatch outcomes
    def test_record_the_dispatch_outcome(self):
        """範例表每一列各用一個全新的後端：回 ok 與預期的 next；處理中且沒有受理的任務被條件寫入一次，其餘任務內容與 ETag 都沒變"""
        for case in DISPATCH_CASES:
            with self.subTest(case_name=case.name):
                self.assert_dispatch_outcome(case)

    def test_record_the_other_dispatch_outcomes(self):
        """補充的派送結果：兩個操作都不看期限、已失敗與已完成的任務不寫入、不看 parser"""
        for case in EXTRA_DISPATCH_CASES:
            with self.subTest(case_name=case.name):
                self.assert_dispatch_outcome(case)

    # spectra-scenario: backend-job-service / Report a missing job when recording the dispatch outcome
    def test_report_a_missing_job(self):
        """沒有這個任務：兩個操作都回 not_found，沒有寫入任何 S3 物件，也沒有呼叫 Lambda

        spec 這個情境寫的不存在的任務是 …000000000011，值和 REGULAR_JOB_ID 相同；S3 沒有任何任務，所以它就是不存在。
        """
        for op in DISPATCH_OPS:
            with self.subTest(op=op):
                backend, _ = self.arrange(None)

                result = self.call_job_service(dispatch_event(op, REGULAR_JOB_ID))

                self.assert_error_result(result, error_result("not_found", NOT_FOUND_MESSAGE))
                self.assertEqual(backend.s3.calls_to("put_object"), [])
                self.assertEqual(backend.s3.written_keys(), [])
                self.assertEqual(backend.s3.keys(), [])
                self.assert_no_lambda_calls(backend)

    def test_report_malformed_for_a_status_it_does_not_know(self):
        """保存的狀態缺少、不認得或不是字串（而且沒有受理）：兩個操作都回 malformed，保存的任務不變"""
        stored_jobs = (
            without_field(build_ai_job(), "status"),
            build_ai_job(status="archived"),
            build_ai_job(status=5),
            build_ai_job(status=["processing"]),
        )
        for op in DISPATCH_OPS:
            for index, stored_job in enumerate(stored_jobs):
                with self.subTest(op=op, stored_job_index=index):
                    backend, etag = self.arrange(stored_job, DISPATCH_NOW)

                    result = self.call_job_service(dispatch_event(op))

                    self.assert_error_result(result, error_result("malformed", MALFORMED_MESSAGE))
                    self.assert_job_unchanged(backend, stored_job, etag)
                    self.assert_no_lambda_calls(backend)

    def test_ask_client_to_retry_when_the_write_keeps_conflicting(self):
        """這個測試對應需求文字「寫入連續被搶先 3 次回 unavailable」，範例表沒有這一列。
        每次條件寫入之前，其他寫入者都先改過任務文件（仍是處理中、沒有受理）：
        兩個操作都嘗試 3 次後回可重試的 unavailable，第 4 次沒有發生，任務仍是處理中
        """
        for op in DISPATCH_OPS:
            with self.subTest(op=op):
                stored_job = build_ai_job()
                key = job_key(AI_JOB_ID)
                backend, etag = self.arrange(stored_job, DISPATCH_NOW)
                attempted_etags = self.lose_conditional_writes(backend, stored_job)

                result = self.call_job_service(dispatch_event(op))

                self.assert_error_result(result, error_result("unavailable", UNAVAILABLE_MESSAGE, retryable=True))
                self.assertEqual(len(attempted_etags), WRITE_ATTEMPTS)
                self.assertEqual(attempted_etags[0], etag)
                self.assertEqual(len(set(attempted_etags)), WRITE_ATTEMPTS)
                self.assertEqual(len(backend.s3.calls_to("put_object", key)), WRITE_ATTEMPTS)
                self.assertEqual(len(backend.s3.calls_to("get_object", key)), WRITE_ATTEMPTS)
                saved_job = backend.s3.read_json(key)
                self.assertEqual(saved_job["status"], "processing")
                self.assertIsNone(saved_job["result"])
                self.assertIsNone(saved_job["dispatch_confirmed_at"])
                self.assert_no_lambda_calls(backend)

    def test_decide_again_when_the_write_loses_to_another_writer(self):
        """第一次條件寫入被別的寫入者搶先，那個寫入者讓任務已受理或已失敗：重讀後依新的任務判斷，不再寫入，
        回傳的是別人寫下的任務，保存的任務也是別人寫下的內容
        """
        claim = {"worker_claimed_at": 1_900_000_004}
        confirmation = {"dispatch_confirmed_at": 1_900_000_003}
        failure = {"status": "failed", "result": rejected_result()}
        rows = (
            ("confirm_after_a_claim", "confirm_dispatch", claim, "accepted"),
            ("reject_after_a_claim", "reject_dispatch", claim, "accepted"),
            ("reject_after_a_confirmation", "reject_dispatch", confirmation, "accepted"),
            ("confirm_after_a_failure", "confirm_dispatch", failure, "failed"),
            ("reject_after_a_failure", "reject_dispatch", failure, "failed"),
        )
        for name, op, changes, expected_next in rows:
            with self.subTest(case_name=name):
                stored_job = build_ai_job()
                key = job_key(AI_JOB_ID)
                backend, _ = self.arrange(stored_job, DISPATCH_NOW)
                attempted_etags = self.lose_conditional_writes(backend, stored_job, changes=changes, times=1)

                result = self.call_job_service(dispatch_event(op))

                other_job = {**stored_job, "updated_at": AI_CREATED_AT + 1, **changes}
                self.assertEqual(result, {"ok": True, "next": expected_next, "job": other_job})
                self.assertEqual(len(attempted_etags), 1)
                self.assertEqual(len(backend.s3.calls_to("get_object", key)), 2)
                self.assertEqual(backend.s3.read_json(key), other_job)
                self.assert_no_lambda_calls(backend)

    def test_decide_again_when_the_write_loses_and_the_job_is_still_open(self):
        """第一次條件寫入被搶先，但任務仍是處理中、沒有受理：重讀後帶新的 ETag 再寫一次，成功寫入完整的預期文件"""
        for op, expected_next, build_written_job in (
            ("confirm_dispatch", "accepted", confirmed_job),
            ("reject_dispatch", "failed", rejected_job),
        ):
            with self.subTest(op=op):
                stored_job = build_ai_job()
                key = job_key(AI_JOB_ID)
                backend, etag = self.arrange(stored_job, DISPATCH_NOW)
                attempted_etags = self.lose_conditional_writes(backend, stored_job, times=1)

                result = self.call_job_service(dispatch_event(op))

                raced_job = {**stored_job, "updated_at": AI_CREATED_AT + 1}
                expected_job = build_written_job(raced_job, DISPATCH_NOW)
                self.assertEqual(result, {"ok": True, "next": expected_next, "job": expected_job})
                self.assertEqual(len(attempted_etags), 2)
                self.assertEqual(attempted_etags[0], etag)
                self.assertNotEqual(attempted_etags[1], etag)
                self.assertEqual(backend.s3.read_json(key), expected_job)
                self.assert_no_lambda_calls(backend)

    def test_report_a_missing_job_when_it_disappears_after_the_write_loses(self):
        """第一次條件寫入被搶先（任務被改寫），接著重讀時任務已經不存在：回 not_found，沒有再寫入"""
        for op in DISPATCH_OPS:
            with self.subTest(op=op):
                key = job_key(AI_JOB_ID)
                backend, _ = self.arrange(build_ai_job(), DISPATCH_NOW)
                self.lose_one_write_then_delete_the_job(backend, build_ai_job())

                result = self.call_job_service(dispatch_event(op))

                self.assert_error_result(result, error_result("not_found", NOT_FOUND_MESSAGE))
                self.assertEqual(len(backend.s3.calls_to("put_object", key)), 1)
                self.assertEqual(len(backend.s3.calls_to("get_object", key)), 2)
                self.assertEqual(backend.s3.keys(), [])


@dataclass(frozen=True)
class ClaimCase:
    """範例表「Claim outcomes」的一列：事先保存的任務、請求的認領代號、現在時間，以及預期的結果與保存的結果"""

    # 子測試名稱
    name: str
    # 事先保存的任務文件
    stored_job: dict
    # 請求帶的認領代號
    claim_token: str
    # 這一列固定的現在時間（UTC 秒）
    now: int
    # 預期的錯誤回傳值；None 代表成功，回傳 {"ok": True, "job": <保存的任務>}
    expected_error: dict | None
    # 回傳之後保存的任務文件；None 代表維持原樣（不該有任何寫入）
    written_job: dict | None


# 範例表「Claim outcomes」的全部八列，順序與 spec 相同
CLAIM_CASES = (
    ClaimCase(
        name="claim_a_job_nobody_claimed",
        stored_job=build_ai_job(),
        claim_token=TOKEN_A,
        now=1_900_000_010,
        expected_error=None,
        written_job=claimed_job(build_ai_job(), 1_900_000_010, TOKEN_A, REQUEST_ID),
    ),
    ClaimCase(
        name="claim_again_with_the_same_token",
        stored_job=build_claimed_ai_job(TOKEN_A),
        claim_token=TOKEN_A,
        now=1_900_000_020,
        expected_error=None,
        written_job=None,
    ),
    ClaimCase(
        name="claim_with_another_token",
        stored_job=build_claimed_ai_job(TOKEN_A),
        claim_token=TOKEN_B,
        now=1_900_000_020,
        expected_error=error_result("already_claimed", ALREADY_CLAIMED_MESSAGE),
        written_job=None,
    ),
    ClaimCase(
        name="claim_a_job_claimed_without_a_token",
        stored_job=build_ai_job(worker_claimed_at=STORED_CLAIM_AT),
        claim_token=TOKEN_A,
        now=1_900_000_020,
        expected_error=error_result("already_claimed", ALREADY_CLAIMED_MESSAGE),
        written_job=None,
    ),
    ClaimCase(
        name="claim_a_completed_job",
        stored_job=build_ai_job(status="completed", result=completed_result()),
        claim_token=TOKEN_A,
        now=1_900_000_020,
        expected_error=error_result("not_processing", NOT_PROCESSING_MESSAGE, status="completed"),
        written_job=None,
    ),
    ClaimCase(
        name="claim_exactly_at_the_deadline",
        stored_job=build_ai_job(),
        claim_token=TOKEN_A,
        now=AI_EXPIRES_AT,
        expected_error=error_result("expired", EXPIRED_MESSAGE),
        written_job=settled_job(build_ai_job(), AI_EXPIRES_AT),
    ),
    ClaimCase(
        name="claim_an_expired_job_claimed_with_another_token",
        stored_job=build_claimed_ai_job(TOKEN_B),
        claim_token=TOKEN_A,
        now=PAST_DEADLINE,
        expected_error=error_result("expired", EXPIRED_MESSAGE),
        written_job=settled_job(build_claimed_ai_job(TOKEN_B), PAST_DEADLINE),
    ),
    ClaimCase(
        name="claim_a_job_without_a_parser",
        stored_job=build_job_without_parser(),
        claim_token=TOKEN_A,
        now=1_900_000_010,
        expected_error=error_result("conflict", CONFLICT_MESSAGE, field="parser"),
        written_job=None,
    ),
)

# 補充的認領情況：期限邊界、不看 dispatch_confirmed_at、parser 先於狀態判斷、狀態先於期限判斷、
# 狀態不是字串（缺少、數字、清單）時 not_processing 帶 null、期限先於已認領判斷（同一個代號也一樣），
# 以及處理中任務的 expires_at 不是整數（缺少、null、布林、浮點數、字串）回 malformed
EXTRA_CLAIM_CASES = (
    ClaimCase(
        name="claim_one_second_before_the_deadline",
        stored_job=build_ai_job(),
        claim_token=TOKEN_A,
        now=AI_EXPIRES_AT - 1,
        expected_error=None,
        written_job=claimed_job(build_ai_job(), AI_EXPIRES_AT - 1, TOKEN_A, REQUEST_ID),
    ),
    ClaimCase(
        name="claim_a_job_whose_dispatch_was_confirmed",
        stored_job=build_ai_job(dispatch_confirmed_at=CONFIRMED_AT),
        claim_token=TOKEN_A,
        now=1_900_000_010,
        expected_error=None,
        written_job=claimed_job(build_ai_job(dispatch_confirmed_at=CONFIRMED_AT), 1_900_000_010, TOKEN_A, REQUEST_ID),
    ),
    ClaimCase(
        name="claim_a_failed_job",
        stored_job=build_ai_job(status="failed", result=rejected_result()),
        claim_token=TOKEN_A,
        now=1_900_000_010,
        expected_error=error_result("not_processing", NOT_PROCESSING_MESSAGE, status="failed"),
        written_job=None,
    ),
    ClaimCase(
        name="claim_a_job_without_a_status",
        stored_job=without_field(build_ai_job(), "status"),
        claim_token=TOKEN_A,
        now=1_900_000_010,
        expected_error=error_result("not_processing", NOT_PROCESSING_MESSAGE, status=None),
        written_job=None,
    ),
    ClaimCase(
        name="claim_a_job_with_a_numeric_status",
        stored_job=build_ai_job(status=5),
        claim_token=TOKEN_A,
        now=1_900_000_010,
        expected_error=error_result("not_processing", NOT_PROCESSING_MESSAGE, status=None),
        written_job=None,
    ),
    ClaimCase(
        name="claim_a_job_with_a_list_status",
        stored_job=build_ai_job(status=["processing"]),
        claim_token=TOKEN_A,
        now=1_900_000_010,
        expected_error=error_result("not_processing", NOT_PROCESSING_MESSAGE, status=None),
        written_job=None,
    ),
    ClaimCase(
        name="claim_a_completed_job_without_a_parser",
        stored_job=build_job_without_parser(status="completed", result=completed_result()),
        claim_token=TOKEN_A,
        now=1_900_000_010,
        expected_error=error_result("conflict", CONFLICT_MESSAGE, field="parser"),
        written_job=None,
    ),
    ClaimCase(
        name="claim_a_job_with_another_parser",
        stored_job=build_ai_job(parser="other"),
        claim_token=TOKEN_A,
        now=1_900_000_010,
        expected_error=error_result("conflict", CONFLICT_MESSAGE, field="parser"),
        written_job=None,
    ),
    ClaimCase(
        name="claim_an_expired_job_claimed_with_the_same_token",
        stored_job=build_claimed_ai_job(TOKEN_A),
        claim_token=TOKEN_A,
        now=AI_EXPIRES_AT,
        expected_error=error_result("expired", EXPIRED_MESSAGE),
        written_job=settled_job(build_claimed_ai_job(TOKEN_A), AI_EXPIRES_AT),
    ),
    ClaimCase(
        name="claim_a_completed_job_with_a_deadline_that_is_not_an_integer",
        stored_job=build_ai_job(status="completed", result=completed_result(), expires_at="soon"),
        claim_token=TOKEN_A,
        now=PAST_DEADLINE,
        expected_error=error_result("not_processing", NOT_PROCESSING_MESSAGE, status="completed"),
        written_job=None,
    ),
    ClaimCase(
        name="claim_a_claimed_job_with_a_deadline_that_is_not_an_integer",
        stored_job=build_claimed_ai_job(TOKEN_B, expires_at="soon"),
        claim_token=TOKEN_A,
        now=1_900_000_020,
        expected_error=error_result("malformed", MALFORMED_MESSAGE),
        written_job=None,
    ),
    ClaimCase(
        name="claim_a_job_without_a_deadline",
        stored_job=without_field(build_ai_job(), "expires_at"),
        claim_token=TOKEN_A,
        now=1_900_000_010,
        expected_error=error_result("malformed", MALFORMED_MESSAGE),
        written_job=None,
    ),
    ClaimCase(
        name="claim_a_job_with_a_null_deadline",
        stored_job=build_ai_job(expires_at=None),
        claim_token=TOKEN_A,
        now=1_900_000_010,
        expected_error=error_result("malformed", MALFORMED_MESSAGE),
        written_job=None,
    ),
    ClaimCase(
        name="claim_a_job_with_a_boolean_deadline",
        stored_job=build_ai_job(expires_at=True),
        claim_token=TOKEN_A,
        now=1_900_000_010,
        expected_error=error_result("malformed", MALFORMED_MESSAGE),
        written_job=None,
    ),
    ClaimCase(
        name="claim_a_job_with_a_float_deadline",
        stored_job=build_ai_job(expires_at=float(AI_EXPIRES_AT)),
        claim_token=TOKEN_A,
        now=1_900_000_010,
        expected_error=error_result("malformed", MALFORMED_MESSAGE),
        written_job=None,
    ),
    ClaimCase(
        name="claim_a_job_with_a_string_deadline",
        stored_job=build_ai_job(expires_at="soon"),
        claim_token=TOKEN_A,
        now=1_900_000_010,
        expected_error=error_result("malformed", MALFORMED_MESSAGE),
        written_job=None,
    ),
)


@dataclass(frozen=True)
class RegularClaimCase:
    """範例表「Claims of regular jobs」的一列：事先保存的任務、請求的 parser，以及預期的結果與保存的結果

    請求都是 spec 範例的一般任務 ID、認領代號 A 與 request id r-3。
    """

    # 子測試名稱
    name: str
    # 事先保存的任務文件
    stored_job: dict
    # 請求帶的 parser：ai 或 regular
    request_parser: str
    # 預期的錯誤回傳值；None 代表成功，回傳 {"ok": True, "job": <保存的任務>}
    expected_error: dict | None
    # 回傳之後保存的任務文件；None 代表維持原樣（不該有任何寫入）
    written_job: dict | None
    # 這一列固定的現在時間（UTC 秒）；沒有給時是範例表固定的 1900000010
    now: int = REGULAR_CLAIM_NOW


# 範例表「Claims of regular jobs」使用的沒有 parser 欄位的任務：其他欄位和任務服務建立的一般任務相同；
# 它和任何請求都不符，認領一律回 conflict
REGULAR_JOB_WITHOUT_PARSER = without_field(build_submitted_regular_job(), "parser")

# 範例表「Claims of regular jobs」的全部四列，順序與 spec 相同
REGULAR_CLAIM_CASES = (
    RegularClaimCase(
        name="claim_a_regular_job_as_regular",
        stored_job=build_submitted_regular_job(),
        request_parser="regular",
        expected_error=None,
        written_job=claimed_job(build_submitted_regular_job(), REGULAR_CLAIM_NOW, TOKEN_A, REGULAR_REQUEST_ID),
    ),
    RegularClaimCase(
        name="claim_a_job_without_a_parser_as_regular_is_a_conflict",
        stored_job=REGULAR_JOB_WITHOUT_PARSER,
        request_parser="regular",
        expected_error=error_result("conflict", CONFLICT_MESSAGE, field="parser"),
        written_job=None,
    ),
    RegularClaimCase(
        name="claim_a_regular_job_as_ai",
        stored_job=build_submitted_regular_job(),
        request_parser="ai",
        expected_error=error_result("conflict", CONFLICT_MESSAGE, field="parser"),
        written_job=None,
    ),
    RegularClaimCase(
        name="claim_an_ai_job_as_regular",
        stored_job=build_submitted_regular_job(parser="ai"),
        request_parser="regular",
        expected_error=error_result("conflict", CONFLICT_MESSAGE, field="parser"),
        written_job=None,
    ),
)

# 補充的一般任務認領情況：同一個認領代號重送、不同代號、已結束的任務、逾期（寫一般任務的逾時訊息）、
# 沒有 parser 欄位的任務到了期限也先回 conflict（parser 的比對排在期限之前）、
# parser 欄位是 null 或大小寫不同的值時回 conflict
EXTRA_REGULAR_CLAIM_CASES = (
    RegularClaimCase(
        name="claim_a_regular_job_again_with_the_same_token",
        stored_job=build_claimed_regular_job(TOKEN_A),
        request_parser="regular",
        expected_error=None,
        written_job=None,
        now=1_900_000_020,
    ),
    RegularClaimCase(
        name="claim_a_regular_job_claimed_with_another_token",
        stored_job=build_claimed_regular_job(TOKEN_B),
        request_parser="regular",
        expected_error=error_result("already_claimed", ALREADY_CLAIMED_MESSAGE),
        written_job=None,
        now=1_900_000_020,
    ),
    RegularClaimCase(
        name="claim_a_completed_regular_job",
        stored_job=build_claimed_regular_job(TOKEN_A, status="completed", result=completed_result()),
        request_parser="regular",
        expected_error=error_result("not_processing", NOT_PROCESSING_MESSAGE, status="completed"),
        written_job=None,
        now=1_900_000_020,
    ),
    RegularClaimCase(
        name="claim_a_regular_job_exactly_at_the_deadline",
        stored_job=build_submitted_regular_job(),
        request_parser="regular",
        expected_error=error_result("expired", EXPIRED_MESSAGE),
        written_job=settled_job(build_submitted_regular_job(), AI_EXPIRES_AT, REGULAR_TIMEOUT_ERROR),
        now=AI_EXPIRES_AT,
    ),
    RegularClaimCase(
        name="claim_a_job_without_a_parser_exactly_at_the_deadline_is_a_conflict",
        stored_job=REGULAR_JOB_WITHOUT_PARSER,
        request_parser="regular",
        expected_error=error_result("conflict", CONFLICT_MESSAGE, field="parser"),
        written_job=None,
        now=AI_EXPIRES_AT,
    ),
    RegularClaimCase(
        name="claim_a_job_whose_parser_is_null_as_regular",
        stored_job=build_submitted_regular_job(parser=None),
        request_parser="regular",
        expected_error=error_result("conflict", CONFLICT_MESSAGE, field="parser"),
        written_job=None,
    ),
    RegularClaimCase(
        name="claim_a_job_whose_parser_differs_in_letter_case_as_regular",
        stored_job=build_submitted_regular_job(parser="Regular"),
        request_parser="regular",
        expected_error=error_result("conflict", CONFLICT_MESSAGE, field="parser"),
        written_job=None,
    ),
)


class ClaimTest(WriteOperationTestCase):
    """claim：讓一個 worker 認領任務，同一個任務只能認領一次（spec 的 Requirement：The job service lets one worker claim a job）"""

    def assert_claim(self, case: ClaimCase):
        """檢查一種認領情況：回預期的成功或錯誤結果，保存的任務維持原樣或剛好被條件寫入一次，沒有呼叫 Lambda

        Args:
            case: 範例表的一列
        """
        backend, etag = self.arrange(case.stored_job, case.now)

        result = self.call_job_service(claim_event(claim_token=case.claim_token))

        if case.expected_error is None:
            expected_job = case.stored_job if case.written_job is None else case.written_job
            self.assertEqual(result, {"ok": True, "job": expected_job})
        else:
            self.assert_error_result(result, case.expected_error)
        if case.written_job is None:
            self.assert_job_unchanged(backend, case.stored_job, etag)
        else:
            self.assert_job_written_once(backend, case.written_job, etag)
        self.assert_no_lambda_calls(backend)

    def assert_regular_claim(self, case: RegularClaimCase):
        """檢查一種一般任務的認領情況：請求是 spec 範例的一般任務 ID、認領代號 A 與 request id r-3，
        回預期的成功或錯誤結果，保存的任務維持原樣或剛好被條件寫入一次，沒有呼叫 Lambda

        Args:
            case: 範例表的一列
        """
        backend, etag = self.arrange(case.stored_job, case.now, job_id=REGULAR_JOB_ID)

        result = self.call_job_service(
            claim_event(job_id=REGULAR_JOB_ID, request_id=REGULAR_REQUEST_ID, parser=case.request_parser)
        )

        if case.expected_error is None:
            expected_job = case.stored_job if case.written_job is None else case.written_job
            self.assertEqual(result, {"ok": True, "job": expected_job})
        else:
            self.assert_error_result(result, case.expected_error)
        if case.written_job is None:
            self.assert_job_unchanged(backend, case.stored_job, etag, REGULAR_JOB_ID)
        else:
            self.assert_job_written_once(backend, case.written_job, etag, REGULAR_JOB_ID)
        self.assert_no_lambda_calls(backend)

    # spectra-scenario: backend-job-service / Claim a regular job
    # spectra-scenario: backend-job-service / Claim a regular job / Claims of regular jobs
    def test_claim_a_regular_job(self):
        """範例表每一列各用一個全新的後端：parser 是 regular 的任務能用 regular 認領；
        沒有 parser 欄位的任務用 regular 認領、用 ai 認領 regular 任務、用 regular 認領 AI 任務，
        都回 conflict 與 parser，任務維持原樣
        """
        for case in REGULAR_CLAIM_CASES:
            with self.subTest(case_name=case.name):
                self.assert_regular_claim(case)

    def test_claim_the_other_regular_jobs(self):
        """補充的一般任務認領情況：同一個代號重送、不同代號、已結束、逾期（寫一般任務的逾時訊息），
        沒有 parser 欄位的任務到了期限也回 conflict、不寫入，以及 parser 欄位是 null 或大小寫不同的值時回 conflict
        """
        for case in EXTRA_REGULAR_CLAIM_CASES:
            with self.subTest(case_name=case.name):
                self.assert_regular_claim(case)

    # spectra-scenario: backend-job-service / Claim a job once
    # spectra-scenario: backend-job-service / Claim a job once / Claim outcomes
    def test_claim_a_job_once(self):
        """範例表每一列各用一個全新的後端：回預期的結果；認領與逾期收斂各條件寫入一次，其餘任務內容與 ETag 都沒變，
        沒有 worker_claim_token 的舊認領回 already_claimed，期限先於已認領判斷
        """
        for case in CLAIM_CASES:
            with self.subTest(case_name=case.name):
                self.assert_claim(case)

    def test_claim_the_other_stored_jobs(self):
        """補充的認領情況：期限邊界、不看 dispatch_confirmed_at、判斷順序、狀態不是字串時帶 null、expires_at 不是整數回 malformed"""
        for case in EXTRA_CLAIM_CASES:
            with self.subTest(case_name=case.name):
                self.assert_claim(case)

    def test_claim_twice_with_the_same_token_writes_only_once(self):
        """同一個認領代號重送（request id 不同）：第二次回已保存的任務，不寫入，也不改寫第一次記下的 request id"""
        backend, etag = self.arrange(build_ai_job(), 1_900_000_010)

        first = self.call_job_service(claim_event())
        self.clock.set(1_900_000_020)
        second = self.call_job_service(claim_event(request_id="r-3"))

        expected_job = claimed_job(build_ai_job(), 1_900_000_010, TOKEN_A, REQUEST_ID)
        self.assertEqual(first, {"ok": True, "job": expected_job})
        self.assertEqual(second, {"ok": True, "job": expected_job})
        self.assert_job_written_once(backend, expected_job, etag)
        self.assert_no_lambda_calls(backend)

    def test_ask_client_to_retry_when_claiming_keeps_conflicting(self):
        """這個測試對應需求文字「條件寫入連續被搶先 3 次回 unavailable」，範例表沒有這一列。
        每次條件寫入之前，其他寫入者都先改過任務文件（仍是處理中、沒有人認領、沒有逾期）：
        嘗試 3 次後回可重試的 unavailable，第 4 次沒有發生，任務仍然沒有被認領
        """
        stored_job = build_ai_job()
        key = job_key(AI_JOB_ID)
        backend, etag = self.arrange(stored_job, 1_900_000_010)
        attempted_etags = self.lose_conditional_writes(backend, stored_job)

        result = self.call_job_service(claim_event())

        self.assert_error_result(result, error_result("unavailable", UNAVAILABLE_MESSAGE, retryable=True))
        self.assertEqual(len(attempted_etags), WRITE_ATTEMPTS)
        self.assertEqual(attempted_etags[0], etag)
        self.assertEqual(len(set(attempted_etags)), WRITE_ATTEMPTS)
        self.assertEqual(len(backend.s3.calls_to("put_object", key)), WRITE_ATTEMPTS)
        self.assertEqual(len(backend.s3.calls_to("get_object", key)), WRITE_ATTEMPTS)
        saved_job = backend.s3.read_json(key)
        self.assertEqual(saved_job["status"], "processing")
        self.assertIsNone(saved_job["worker_claimed_at"])
        self.assertNotIn("worker_claim_token", saved_job)
        self.assert_no_lambda_calls(backend)

    def test_report_unavailable_instead_of_expired_when_the_timeout_write_keeps_conflicting(self):
        """逾期任務的逾時結果寫入連續被搶先 3 次：回可重試的 unavailable，不回 expired（逾時結果根本沒寫進去），
        任務仍是處理中
        """
        stored_job = build_ai_job()
        key = job_key(AI_JOB_ID)
        backend, etag = self.arrange(stored_job, PAST_DEADLINE)
        attempted_etags = self.lose_conditional_writes(backend, stored_job)

        result = self.call_job_service(claim_event())

        self.assert_error_result(result, error_result("unavailable", UNAVAILABLE_MESSAGE, retryable=True))
        self.assertEqual(len(attempted_etags), WRITE_ATTEMPTS)
        self.assertEqual(attempted_etags[0], etag)
        self.assertEqual(len(backend.s3.calls_to("get_object", key)), WRITE_ATTEMPTS)
        self.assertEqual(backend.s3.read_json(key)["status"], "processing")
        self.assert_no_lambda_calls(backend)

    def test_report_expired_after_the_timeout_write_loses_once(self):
        """逾期任務的逾時結果寫入第一次被搶先（任務仍是處理中、沒有認領）：重讀後再判斷，第二次帶新的 ETag 寫入成功，
        才回 expired，保存的是收斂成失敗的完整文件
        """
        stored_job = build_ai_job()
        key = job_key(AI_JOB_ID)
        backend, etag = self.arrange(stored_job, PAST_DEADLINE)
        attempted_etags = self.lose_conditional_writes(backend, stored_job, times=1)

        result = self.call_job_service(claim_event())

        self.assert_error_result(result, error_result("expired", EXPIRED_MESSAGE))
        self.assertEqual(len(attempted_etags), 2)
        self.assertEqual(attempted_etags[0], etag)
        self.assertNotEqual(attempted_etags[1], etag)
        self.assertEqual(len(backend.s3.calls_to("get_object", key)), 2)
        self.assertEqual(backend.s3.read_json(key), settled_job(stored_job, PAST_DEADLINE))
        self.assert_no_lambda_calls(backend)

    def test_decide_again_when_a_write_loses_to_another_writer(self):
        """第一次條件寫入被別的寫入者搶先：重讀後依新的任務判斷，不再寫入，保存的任務是別人寫下的內容。
        認領被另一個 worker 搶先回 already_claimed、被同一個代號搶先回已保存的任務，
        逾時結果的寫入被別人搶先完成成 completed 或 failed，回 not_processing 帶別人寫下的狀態
        """
        other_claim = {"worker_claimed_at": 1_900_000_011, "worker_claim_token": TOKEN_B, "worker_request_id": "r-9"}
        same_claim = {"worker_claimed_at": 1_900_000_011, "worker_claim_token": TOKEN_A, "worker_request_id": "r-9"}
        completion = {"status": "completed", "result": completed_result()}
        failure = {"status": "failed", "result": rejected_result()}
        # (名稱, 現在時間, 被搶先之後別人寫下的欄位, 預期的錯誤回傳值；None 代表預期回傳別人寫下的任務)
        rows = (
            (
                "claim_loses_to_another_token",
                1_900_000_010,
                other_claim,
                error_result("already_claimed", ALREADY_CLAIMED_MESSAGE),
            ),
            ("claim_loses_to_the_same_token", 1_900_000_010, same_claim, None),
            (
                "timeout_write_loses_to_a_completion",
                PAST_DEADLINE,
                completion,
                error_result("not_processing", NOT_PROCESSING_MESSAGE, status="completed"),
            ),
            (
                "claim_loses_to_a_failure",
                1_900_000_010,
                failure,
                error_result("not_processing", NOT_PROCESSING_MESSAGE, status="failed"),
            ),
        )
        for name, now, changes, expected_error in rows:
            with self.subTest(case_name=name):
                stored_job = build_ai_job()
                key = job_key(AI_JOB_ID)
                backend, _ = self.arrange(stored_job, now)
                attempted_etags = self.lose_conditional_writes(backend, stored_job, changes=changes, times=1)

                result = self.call_job_service(claim_event())

                other_job = {**stored_job, "updated_at": AI_CREATED_AT + 1, **changes}
                if expected_error is None:
                    self.assertEqual(result, {"ok": True, "job": other_job})
                else:
                    self.assert_error_result(result, expected_error)
                self.assertEqual(len(attempted_etags), 1)
                self.assertEqual(len(backend.s3.calls_to("get_object", key)), 2)
                self.assertEqual(backend.s3.read_json(key), other_job)
                self.assert_no_lambda_calls(backend)

    def test_report_a_missing_job(self):
        """沒有這個任務：回 not_found，沒有寫入任何 S3 物件，也沒有呼叫 Lambda"""
        backend, _ = self.arrange(None)

        result = self.call_job_service(claim_event(job_id=MISSING_AI_JOB_ID))

        self.assert_error_result(result, error_result("not_found", NOT_FOUND_MESSAGE))
        self.assertEqual(backend.s3.calls_to("put_object"), [])
        self.assertEqual(backend.s3.keys(), [])
        self.assert_no_lambda_calls(backend)

    def test_ignore_extra_fields_in_the_request(self):
        """請求裡多出的欄位忽略：照樣認領任務，保存的任務不含多出的欄位"""
        backend, _ = self.arrange(build_ai_job(), 1_900_000_010)

        result = self.call_job_service(claim_event(note="多出來的欄位", blog_url=OTHER_BLOG_URL))

        self.assertEqual(result["job"]["worker_claim_token"], TOKEN_A)
        self.assertNotIn("note", backend.s3.read_json(job_key(AI_JOB_ID)))
        self.assertEqual(backend.s3.read_json(job_key(AI_JOB_ID))["blog_url"], AI_BLOG_URL)


@dataclass(frozen=True)
class ResultCase:
    """範例表「Result outcomes」的一列：事先保存的任務、請求、現在時間，以及預期的結果、保存的結果與紀錄"""

    # 子測試名稱
    name: str
    # 事先保存的任務文件；None 代表 S3 裡沒有這個任務
    stored_job: dict | None
    # 要送出的事件，complete 或 fail
    event: dict
    # 這一列固定的現在時間（UTC 秒）
    now: int
    # 預期的錯誤回傳值；None 代表成功，回傳 {"ok": True, "job": <寫入之後的任務>}
    expected_error: dict | None
    # 回傳之後保存的任務文件；None 代表維持原樣（不該有任何寫入，原本沒有任務時也沒有任何物件）
    written_job: dict | None
    # 預期印出的 job_result_ignored 紀錄的 reason；None 代表不該印出任何一行
    logged_reason: str | None


# 範例表「Result outcomes」用的任務：處理中，已用認領代號 A 認領
CLAIMED_BY_A = build_claimed_ai_job(TOKEN_A)
# 範例表「Result outcomes」用的任務：處理中，已用認領代號 B 認領
CLAIMED_BY_B = build_claimed_ai_job(TOKEN_B)
# 補充情況用的任務：沒有 parser 欄位的任務，已用認領代號 A 認領（寫回結果不看 parser）
CLAIMED_JOB_WITHOUT_PARSER = build_job_without_parser(
    worker_claimed_at=STORED_CLAIM_AT, worker_claim_token=TOKEN_A, worker_request_id=STORED_REQUEST_ID
)

# 範例表「Result outcomes」的全部八列，順序與 spec 相同
RESULT_CASES = (
    ResultCase(
        name="complete_a_claimed_job",
        stored_job=CLAIMED_BY_A,
        event=complete_event(),
        now=RESULT_NOW,
        expected_error=None,
        written_job=result_written_job(CLAIMED_BY_A, "completed", worker_result(), RESULT_NOW),
        logged_reason=None,
    ),
    ResultCase(
        name="fail_a_claimed_job_with_a_result",
        stored_job=CLAIMED_BY_A,
        event=fail_result_event(failed_parse_result()),
        now=RESULT_NOW,
        expected_error=None,
        written_job=result_written_job(CLAIMED_BY_A, "failed", failed_parse_result(), RESULT_NOW),
        logged_reason=None,
    ),
    ResultCase(
        name="fail_a_claimed_job_that_timed_out",
        stored_job=CLAIMED_BY_A,
        event=fail_timeout_event(),
        now=1_900_000_460,
        expected_error=None,
        written_job=result_written_job(CLAIMED_BY_A, "failed", timeout_result(460), 1_900_000_460),
        logged_reason=None,
    ),
    ResultCase(
        name="complete_exactly_at_the_deadline",
        stored_job=CLAIMED_BY_A,
        event=complete_event(),
        now=AI_EXPIRES_AT,
        expected_error=error_result("expired", EXPIRED_MESSAGE),
        written_job=settled_job(CLAIMED_BY_A, AI_EXPIRES_AT),
        logged_reason="expired",
    ),
    ResultCase(
        name="complete_a_completed_job",
        stored_job=build_claimed_ai_job(TOKEN_A, status="completed", result=worker_result()),
        event=complete_event(),
        now=1_900_000_310,
        expected_error=error_result("not_processing", NOT_PROCESSING_MESSAGE, status="completed"),
        written_job=None,
        logged_reason="not_processing",
    ),
    ResultCase(
        name="complete_with_another_token",
        stored_job=CLAIMED_BY_A,
        event=complete_event(claim_token=TOKEN_B),
        now=RESULT_NOW,
        expected_error=error_result("claim_mismatch", CLAIM_MISMATCH_MESSAGE),
        written_job=None,
        logged_reason="claim_mismatch",
    ),
    ResultCase(
        name="fail_a_job_nobody_claimed",
        stored_job=build_ai_job(),
        event=fail_timeout_event(),
        now=RESULT_NOW,
        expected_error=error_result("claim_mismatch", CLAIM_MISMATCH_MESSAGE),
        written_job=None,
        logged_reason="claim_mismatch",
    ),
    ResultCase(
        name="complete_a_missing_job",
        stored_job=None,
        event=complete_event(),
        now=RESULT_NOW,
        expected_error=error_result("not_found", NOT_FOUND_MESSAGE),
        written_job=None,
        logged_reason="not_found",
    ),
)

# 補充的寫回情況：期限邊界、多餘的欄位、空物件的結果、不看 parser、判斷順序（狀態先於認領代號、認領代號先於期限、
# 認領代號先於期限格式）、狀態不是字串時 not_processing 帶 null、expires_at 不是整數回 malformed、fail 對不存在的任務
EXTRA_RESULT_CASES = (
    ResultCase(
        name="complete_one_second_before_the_deadline",
        stored_job=CLAIMED_BY_A,
        event=complete_event(),
        now=AI_EXPIRES_AT - 1,
        expected_error=None,
        written_job=result_written_job(CLAIMED_BY_A, "completed", worker_result(), AI_EXPIRES_AT - 1),
        logged_reason=None,
    ),
    ResultCase(
        name="complete_with_an_extra_timed_out_field",
        stored_job=CLAIMED_BY_A,
        event=complete_event(timed_out=True, note="多出來的欄位"),
        now=RESULT_NOW,
        expected_error=None,
        written_job=result_written_job(CLAIMED_BY_A, "completed", worker_result(), RESULT_NOW),
        logged_reason=None,
    ),
    ResultCase(
        name="fail_with_an_empty_result",
        stored_job=CLAIMED_BY_A,
        event=fail_result_event({}),
        now=RESULT_NOW,
        expected_error=None,
        written_job=result_written_job(CLAIMED_BY_A, "failed", {}, RESULT_NOW),
        logged_reason=None,
    ),
    ResultCase(
        name="complete_a_job_without_a_parser",
        stored_job=CLAIMED_JOB_WITHOUT_PARSER,
        event=complete_event(),
        now=AI_CREATED_AT + 100,
        expected_error=None,
        written_job=result_written_job(CLAIMED_JOB_WITHOUT_PARSER, "completed", worker_result(), AI_CREATED_AT + 100),
        logged_reason=None,
    ),
    ResultCase(
        name="fail_that_timed_out_exactly_at_the_deadline",
        stored_job=CLAIMED_BY_A,
        event=fail_timeout_event(),
        now=AI_EXPIRES_AT,
        expected_error=error_result("expired", EXPIRED_MESSAGE),
        written_job=settled_job(CLAIMED_BY_A, AI_EXPIRES_AT),
        logged_reason="expired",
    ),
    ResultCase(
        name="complete_a_failed_job",
        stored_job=build_claimed_ai_job(TOKEN_A, status="failed", result=failed_parse_result()),
        event=complete_event(),
        now=RESULT_NOW,
        expected_error=error_result("not_processing", NOT_PROCESSING_MESSAGE, status="failed"),
        written_job=None,
        logged_reason="not_processing",
    ),
    ResultCase(
        name="fail_a_completed_job",
        stored_job=build_claimed_ai_job(TOKEN_A, status="completed", result=worker_result()),
        event=fail_timeout_event(),
        now=RESULT_NOW,
        expected_error=error_result("not_processing", NOT_PROCESSING_MESSAGE, status="completed"),
        written_job=None,
        logged_reason="not_processing",
    ),
    ResultCase(
        name="complete_a_failed_job_claimed_with_another_token",
        stored_job=build_claimed_ai_job(TOKEN_B, status="failed", result=failed_parse_result()),
        event=complete_event(),
        now=RESULT_NOW,
        expected_error=error_result("not_processing", NOT_PROCESSING_MESSAGE, status="failed"),
        written_job=None,
        logged_reason="not_processing",
    ),
    ResultCase(
        name="complete_a_job_without_a_status",
        stored_job=without_field(CLAIMED_BY_A, "status"),
        event=complete_event(),
        now=RESULT_NOW,
        expected_error=error_result("not_processing", NOT_PROCESSING_MESSAGE, status=None),
        written_job=None,
        logged_reason="not_processing",
    ),
    ResultCase(
        name="complete_a_job_with_a_list_status",
        stored_job=build_claimed_ai_job(TOKEN_A, status=["processing"]),
        event=complete_event(),
        now=RESULT_NOW,
        expected_error=error_result("not_processing", NOT_PROCESSING_MESSAGE, status=None),
        written_job=None,
        logged_reason="not_processing",
    ),
    ResultCase(
        name="complete_an_expired_job_claimed_with_another_token",
        stored_job=CLAIMED_BY_B,
        event=complete_event(),
        now=PAST_DEADLINE,
        expected_error=error_result("claim_mismatch", CLAIM_MISMATCH_MESSAGE),
        written_job=None,
        logged_reason="claim_mismatch",
    ),
    ResultCase(
        name="complete_a_job_claimed_without_a_token",
        stored_job=build_ai_job(worker_claimed_at=STORED_CLAIM_AT),
        event=complete_event(),
        now=RESULT_NOW,
        expected_error=error_result("claim_mismatch", CLAIM_MISMATCH_MESSAGE),
        written_job=None,
        logged_reason="claim_mismatch",
    ),
    ResultCase(
        name="complete_a_job_with_a_deadline_that_is_not_an_integer",
        stored_job=build_claimed_ai_job(TOKEN_A, expires_at="soon"),
        event=complete_event(),
        now=RESULT_NOW,
        expected_error=error_result("malformed", MALFORMED_MESSAGE),
        written_job=None,
        logged_reason="malformed",
    ),
    ResultCase(
        name="complete_a_job_without_a_deadline",
        stored_job=without_field(CLAIMED_BY_A, "expires_at"),
        event=complete_event(),
        now=RESULT_NOW,
        expected_error=error_result("malformed", MALFORMED_MESSAGE),
        written_job=None,
        logged_reason="malformed",
    ),
    ResultCase(
        name="fail_a_job_with_a_boolean_deadline",
        stored_job=build_claimed_ai_job(TOKEN_A, expires_at=True),
        event=fail_timeout_event(),
        now=RESULT_NOW,
        expected_error=error_result("malformed", MALFORMED_MESSAGE),
        written_job=None,
        logged_reason="malformed",
    ),
    ResultCase(
        name="complete_a_job_claimed_with_another_token_and_a_bad_deadline",
        stored_job=build_claimed_ai_job(TOKEN_B, expires_at="soon"),
        event=complete_event(),
        now=RESULT_NOW,
        expected_error=error_result("claim_mismatch", CLAIM_MISMATCH_MESSAGE),
        written_job=None,
        logged_reason="claim_mismatch",
    ),
    ResultCase(
        name="fail_a_missing_job",
        stored_job=None,
        event=fail_timeout_event(),
        now=RESULT_NOW,
        expected_error=error_result("not_found", NOT_FOUND_MESSAGE),
        written_job=None,
        logged_reason="not_found",
    ),
)


@dataclass(frozen=True)
class LoggedParserCase:
    """範例表「Logged parser」的一列：事先保存的任務、現在時間，以及預期的錯誤回傳值與紀錄多出的欄位

    請求都是 spec 範例的 complete，帶認領代號 A 與結果 R，任務 ID 是 spec 範例的 AI 任務 ID。
    """

    # 子測試名稱
    name: str
    # 事先保存的任務文件；None 代表 S3 裡沒有這個任務
    stored_job: dict | None
    # 這一列固定的現在時間（UTC 秒）
    now: int
    # 預期的錯誤回傳值；parser 只寫進紀錄，所以這裡沒有 parser
    expected_error: dict
    # 預期紀錄在 event、op、job_id 之後的欄位，依印出的順序排列（reason、status、parser）；紀錄不能有這些以外的欄位
    logged_fields: dict


# 範例表「Logged parser」的全部四列，順序與 spec 相同
LOGGED_PARSER_CASES = (
    LoggedParserCase(
        name="expired_regular_job",
        stored_job=build_claimed_regular_job(TOKEN_A, job_id=AI_JOB_ID),
        now=AI_EXPIRES_AT,
        expected_error=error_result("expired", EXPIRED_MESSAGE),
        logged_fields={"reason": "expired", "parser": "regular"},
    ),
    LoggedParserCase(
        name="failed_job_without_a_parser",
        stored_job=settled_job(CLAIMED_JOB_WITHOUT_PARSER, 1_900_000_300, REGULAR_TIMEOUT_ERROR),
        now=1_900_000_300,
        expected_error=error_result("not_processing", NOT_PROCESSING_MESSAGE, status="failed"),
        logged_fields={"reason": "not_processing", "status": "failed", "parser": None},
    ),
    LoggedParserCase(
        name="regular_job_claimed_with_another_token",
        stored_job=build_claimed_regular_job(TOKEN_B, job_id=AI_JOB_ID),
        now=1_900_000_300,
        expected_error=error_result("claim_mismatch", CLAIM_MISMATCH_MESSAGE),
        logged_fields={"reason": "claim_mismatch", "parser": "regular"},
    ),
    LoggedParserCase(
        name="missing_job",
        stored_job=None,
        now=1_900_000_300,
        expected_error=error_result("not_found", NOT_FOUND_MESSAGE),
        logged_fields={"reason": "not_found"},
    ),
)

# 補充的情況：已保存的 parser 不是字串時印 null（null、數字、清單）、已完成的一般任務也帶 parser、
# 任務資料格式錯誤（malformed）不帶 parser 欄位
EXTRA_LOGGED_PARSER_CASES = (
    LoggedParserCase(
        name="failed_job_with_a_null_parser",
        stored_job=build_claimed_ai_job(TOKEN_A, status="failed", result=failed_parse_result(), parser=None),
        now=RESULT_NOW,
        expected_error=error_result("not_processing", NOT_PROCESSING_MESSAGE, status="failed"),
        logged_fields={"reason": "not_processing", "status": "failed", "parser": None},
    ),
    LoggedParserCase(
        name="job_claimed_with_another_token_with_a_numeric_parser",
        stored_job=build_claimed_ai_job(TOKEN_B, parser=5),
        now=RESULT_NOW,
        expected_error=error_result("claim_mismatch", CLAIM_MISMATCH_MESSAGE),
        logged_fields={"reason": "claim_mismatch", "parser": None},
    ),
    LoggedParserCase(
        name="expired_job_with_a_list_parser",
        stored_job=build_claimed_ai_job(TOKEN_A, parser=["ai"]),
        now=AI_EXPIRES_AT,
        expected_error=error_result("expired", EXPIRED_MESSAGE),
        logged_fields={"reason": "expired", "parser": None},
    ),
    LoggedParserCase(
        name="completed_regular_job",
        stored_job=build_claimed_regular_job(TOKEN_A, job_id=AI_JOB_ID, status="completed", result=worker_result()),
        now=1_900_000_310,
        expected_error=error_result("not_processing", NOT_PROCESSING_MESSAGE, status="completed"),
        logged_fields={"reason": "not_processing", "status": "completed", "parser": "regular"},
    ),
    LoggedParserCase(
        name="regular_job_with_a_deadline_that_is_not_an_integer",
        stored_job=build_claimed_regular_job(TOKEN_A, job_id=AI_JOB_ID, expires_at="soon"),
        now=RESULT_NOW,
        expected_error=error_result("malformed", MALFORMED_MESSAGE),
        logged_fields={"reason": "malformed"},
    ),
)


class ResultTest(WriteOperationTestCase):
    """complete 與 fail：worker 寫回結果（spec 的 Requirement：The job service stores claimed results）"""

    def assert_result_outcome(self, case: ResultCase) -> list[dict]:
        """檢查一種寫回情況：回預期的成功或錯誤結果，保存的任務維持原樣或剛好被條件寫入一次，
        job_result_ignored 紀錄在失敗時剛好印一行（內容正確）、成功時一行都不印，沒有呼叫 Lambda

        Args:
            case: 範例表的一列

        Returns:
            這次呼叫印出的 job_result_ignored 紀錄（解析成 dict，依印出的順序排列），讓呼叫端另外檢查欄位
        """
        backend, etag = self.arrange(case.stored_job, case.now)

        result, output = self.call_job_service_with_output(case.event)

        if case.expected_error is None:
            self.assertEqual(result, {"ok": True, "job": case.written_job})
        else:
            self.assert_error_result(result, case.expected_error)
        if case.stored_job is None:
            self.assertEqual(backend.s3.keys(), [], "原本沒有任務，也不該留下任何物件")
            self.assertEqual(backend.s3.calls_to("put_object"), [])
        elif case.written_job is None:
            self.assert_job_unchanged(backend, case.stored_job, etag)
        else:
            self.assert_job_written_once(backend, case.written_job, etag)
        if case.logged_reason is None:
            expected_logs = []
        else:
            # reason 與錯誤代號相同；not_processing 的那一行另帶 status（和回傳值的 status 相同），
            # not_processing、claim_mismatch、expired 另帶已保存任務的 parser，其他 reason 不帶
            expected_logs = [ignored_entry_for_error(case.event["op"], case.expected_error, case.stored_job)]
            self.assertEqual(expected_logs[0]["reason"], case.logged_reason)
        self.assertEqual(ignored_entries(output), expected_logs)
        self.assertEqual(failed_entries(output), [])
        self.assert_no_lambda_calls(backend)
        return ignored_entries(output)

    def assert_logged_parser(self, case: LoggedParserCase):
        """檢查範例表「Logged parser」的一列：complete 回預期的錯誤，印剛好一行 job_result_ignored，
        欄位剛好是 event、op、job_id 加上這一列列出的欄位（不能多）、順序也相同，沒有呼叫 Lambda

        Args:
            case: 範例表的一列
        """
        backend, _ = self.arrange(case.stored_job, case.now)

        result, output = self.call_job_service_with_output(complete_event())

        self.assert_error_result(result, case.expected_error)
        logged = ignored_entries(output)
        self.assertEqual(
            logged, [{"event": IGNORED_EVENT, "op": "complete", "job_id": AI_JOB_ID, **case.logged_fields}]
        )
        self.assertEqual(list(logged[0]), ["event", "op", "job_id", *case.logged_fields], "欄位的順序")
        self.assertEqual(failed_entries(output), [])
        self.assert_no_lambda_calls(backend)

    # spectra-scenario: backend-job-service / Store a claimed worker result
    # spectra-scenario: backend-job-service / Store a claimed worker result / Result outcomes
    def test_store_a_claimed_worker_result(self):
        """範例表每一列各用一個全新的後端：回預期的結果；成功與逾期收斂各條件寫入一次，其餘任務內容與 ETag 都沒變，
        沒有任務時不寫入任何物件；job_result_ignored 在成功時不印，其他每種結果各印一行，reason 是回傳的錯誤代號；
        reason 是 not_processing、claim_mismatch、expired 的那一行多 parser: "ai"，其他 reason 不帶 parser
        """
        for case in RESULT_CASES:
            with self.subTest(case_name=case.name):
                logged = self.assert_result_outcome(case)
                # 範例表的任務都是 AI 任務：reason 是 not_processing、claim_mismatch、expired 的列，
                # 紀錄多 parser: "ai"，其他列的紀錄沒有 parser 欄位
                for entry in logged:
                    if case.logged_reason in PARSER_LOGGED_REASONS:
                        self.assertEqual(entry["parser"], "ai")
                    else:
                        self.assertNotIn("parser", entry)

    def test_store_the_other_results(self):
        """補充的寫回情況：期限邊界、多餘的欄位、空物件的結果、不看 parser、判斷順序、狀態不是字串時帶 null、
        expires_at 不是整數回 malformed、fail 對不存在的任務
        """
        for case in EXTRA_RESULT_CASES:
            with self.subTest(case_name=case.name):
                self.assert_result_outcome(case)

    # spectra-scenario: backend-job-service / Log a result that arrives after a status query failed the job
    def test_log_a_result_that_arrives_after_a_status_query_failed_the_job(self):
        """已認領的處理中任務拖過期限：狀態查詢（GET /api/jobs/{job_id}，經任務服務的入口）在 1900000485
        把它收斂成失敗（HTTP 500，本文帶 status 為 failed 與 result.elapsed_time 485），結果在 1900000500 才送到：
        complete 回 not_processing 帶 status 為 failed，保存的任務（內容與 ETag）不變，
        印剛好一行 job_result_ignored（reason 是 not_processing、status 是 failed、parser 是 ai）；
        狀態查詢那次什麼紀錄都沒印
        """
        stored_job = CLAIMED_BY_A
        key = job_key(AI_JOB_ID)
        backend, _ = self.arrange(stored_job, 1_900_000_485)
        status_event = api_request(
            None,
            path=f"/api/jobs/{AI_JOB_ID}",
            method="GET",
            route_key="GET /api/jobs/{job_id}",
            path_parameters={"job_id": AI_JOB_ID},
        )

        status_response, status_output = self.call_job_service_with_output(status_event)

        failed_job = settled_job(stored_job, 1_900_000_485)
        status_body = response_body(status_response)
        self.assertEqual(status_response["statusCode"], 500)
        self.assertEqual(status_body["status"], "failed")
        self.assertEqual(status_body["result"]["elapsed_time"], 485)
        self.assertEqual(failed_job["result"]["elapsed_time"], 485)
        self.assertEqual(backend.s3.read_json(key), failed_job)
        self.assertEqual(ignored_entries(status_output), [])
        self.assertEqual(failed_entries(status_output), [])
        failed_etag = backend.s3.objects[key].etag

        self.clock.set(1_900_000_500)
        result, output = self.call_job_service_with_output(complete_event())

        self.assert_error_result(result, error_result("not_processing", NOT_PROCESSING_MESSAGE, status="failed"))
        self.assertEqual(backend.s3.read_json(key), failed_job)
        self.assertEqual(backend.s3.objects[key].etag, failed_etag)
        self.assertEqual(len(backend.s3.calls_to("put_object", key)), 1, "只有狀態查詢收斂時寫過一次")
        self.assertEqual(
            ignored_entries(output), [ignored_entry("complete", "not_processing", status="failed", parser="ai")]
        )
        self.assertEqual(failed_entries(output), [])
        self.assert_no_lambda_calls(backend)

    # spectra-scenario: backend-job-service / Log the parser of an ignored result
    # spectra-scenario: backend-job-service / Log the parser of an ignored result / Logged parser
    def test_log_the_parser_of_an_ignored_result(self):
        """範例表每一列各用一個全新的後端：complete 都失敗，印剛好一行 job_result_ignored，欄位剛好是 event、op、job_id
        加上列出的欄位（不能多），欄位的順序也相同：一般任務印 parser 是 regular，沒有 parser 欄位的舊任務印 null，
        任務不存在時沒有 parser 欄位；「沒有 parser 的失敗任務」那一列的任務文件確實沒有 parser 鍵
        """
        for case in LOGGED_PARSER_CASES:
            with self.subTest(case_name=case.name):
                self.assert_logged_parser(case)
        without_parser = next(case for case in LOGGED_PARSER_CASES if case.name == "failed_job_without_a_parser")
        self.assertNotIn("parser", without_parser.stored_job)

    def test_log_the_other_parsers_of_ignored_results(self):
        """補充的情況：已保存的 parser 是 null、數字、清單時印 null；已完成的一般任務也帶 parser；
        任務資料格式錯誤（malformed）不帶 parser 欄位
        """
        for case in EXTRA_LOGGED_PARSER_CASES:
            with self.subTest(case_name=case.name):
                self.assert_logged_parser(case)

    def test_keep_the_parser_out_of_the_answer(self):
        """parser 只寫進紀錄，不放進回給呼叫端的內容：每一種失敗（含 parser 是 regular、缺少、不是字串的任務，
        complete 與 fail）回傳值只有 ok 與 error，error 物件的欄位剛好等於預期的錯誤回傳值
        （code、message、retryable，not_processing 再多 status）
        """
        rows = [
            (case.name, case.stored_job, case.event, case.now, case.expected_error)
            for case in RESULT_CASES + EXTRA_RESULT_CASES
            if case.expected_error is not None
        ]
        rows += [
            (case.name, case.stored_job, complete_event(), case.now, case.expected_error)
            for case in LOGGED_PARSER_CASES + EXTRA_LOGGED_PARSER_CASES
        ]
        for name, stored_job, event, now, expected_error in rows:
            with self.subTest(case_name=name):
                self.arrange(stored_job, now)

                result = self.call_job_service(event)

                self.assert_error_result(result, expected_error)
                self.assertEqual(set(result), {"ok", "error"})
                self.assertEqual(set(result["error"]), set(expected_error["error"]))
                self.assertNotIn("parser", result["error"])
                self.assertNotIn('"parser"', json.dumps(result))

    # spectra-scenario: backend-job-service / Let Lambda retry a contended result
    def test_let_lambda_retry_a_contended_result(self):
        """已認領的處理中任務，每次條件寫入之前其他寫入者都先改過任務文件（仍是處理中、仍由認領代號 A 認領）：
        complete 與 fail 都在嘗試 3 次後拋出 JobConflictError（這次呼叫以函式錯誤結束，Lambda 才會重試非同步事件），
        第 4 次沒有發生，任務仍是處理中、仍由 A 認領、沒有結果；先印剛好一行 job_result_failed（error_type 是
        JobConflictError，帶 job_id），而且沒有印 job_result_ignored
        """
        for op, event in (("complete", complete_event()), ("fail", fail_timeout_event())):
            with self.subTest(op=op):
                stored_job = CLAIMED_BY_A
                key = job_key(AI_JOB_ID)
                backend, etag = self.arrange(stored_job, RESULT_NOW)
                attempted_etags = self.lose_conditional_writes(backend, stored_job)
                output = io.StringIO()

                with contextlib.redirect_stdout(output), self.assertRaises(JobConflictError):
                    job_service_app.lambda_handler(event, self.context)

                self.assertEqual(len(attempted_etags), WRITE_ATTEMPTS)
                self.assertEqual(attempted_etags[0], etag)
                self.assertEqual(len(set(attempted_etags)), WRITE_ATTEMPTS)
                self.assertEqual(len(backend.s3.calls_to("put_object", key)), WRITE_ATTEMPTS)
                self.assertEqual(len(backend.s3.calls_to("get_object", key)), WRITE_ATTEMPTS)
                saved_job = backend.s3.read_json(key)
                self.assertEqual(saved_job["status"], "processing")
                self.assertEqual(saved_job["worker_claim_token"], TOKEN_A)
                self.assertIsNone(saved_job["result"])
                self.assertEqual(failed_entries(output.getvalue()), [failed_entry(op, "JobConflictError")])
                self.assertEqual(ignored_entries(output.getvalue()), [])
                self.assert_no_lambda_calls(backend)

    def test_end_the_invocation_as_a_function_error_when_a_result_keeps_conflicting(self):
        """經 Lambda 替身同步呼叫任務服務：寫回結果連續被搶先時，回應帶 FunctionError，處理函式拋出的是 JobConflictError，
        和正式環境一樣，非同步呼叫遇到函式錯誤時 Lambda 會重試；例外往外拋之前，先印了一行 job_result_failed
        """
        stored_job = CLAIMED_BY_A
        backend, _ = self.arrange(stored_job, RESULT_NOW)
        self.lose_conditional_writes(backend, stored_job)
        output = io.StringIO()

        with contextlib.redirect_stdout(output):
            response = backend.lambda_client.invoke(
                FunctionName=JOB_SERVICE_FUNCTION_NAME,
                InvocationType="RequestResponse",
                Payload=json.dumps(complete_event()),
            )

        self.assertEqual(response["FunctionError"], "Unhandled")
        self.assertEqual(failed_entries(output.getvalue()), [failed_entry("complete", "JobConflictError")])
        self.assertEqual(ignored_entries(output.getvalue()), [])
        self.assertEqual(len(backend.lambda_client.sync_invocations), 1)
        invocation = backend.lambda_client.sync_invocations[0]
        self.assertEqual(invocation.outcome, SYNC_FUNCTION_ERROR)
        self.assertIsInstance(invocation.error, JobConflictError)

    def test_decide_again_after_losing_to_another_writer(self):
        """第一次條件寫入被別的寫入者搶先：重讀後依新的任務判斷，不再寫入，保存的任務是別人寫下的內容，
        回對應的錯誤並印一行紀錄。別人已經寫成 completed 或 failed 回 not_processing，改用別的認領代號認領回 claim_mismatch，
        逾時結果的寫入被別人搶先完成成 completed 也回 not_processing
        """
        completion = {"status": "completed", "result": worker_result()}
        failure = {"status": "failed", "result": failed_parse_result()}
        taken_over = {"worker_claim_token": TOKEN_B}
        # (名稱, 事件, 現在時間, 被搶先之後別人寫下的欄位, 預期的錯誤回傳值)
        rows = (
            (
                "complete_loses_to_a_completion",
                complete_event(),
                RESULT_NOW,
                completion,
                error_result("not_processing", NOT_PROCESSING_MESSAGE, status="completed"),
            ),
            (
                "fail_loses_to_a_failure",
                fail_timeout_event(),
                RESULT_NOW,
                failure,
                error_result("not_processing", NOT_PROCESSING_MESSAGE, status="failed"),
            ),
            (
                "complete_loses_to_another_claim",
                complete_event(),
                RESULT_NOW,
                taken_over,
                error_result("claim_mismatch", CLAIM_MISMATCH_MESSAGE),
            ),
            (
                "timeout_write_loses_to_a_completion",
                complete_event(),
                PAST_DEADLINE,
                completion,
                error_result("not_processing", NOT_PROCESSING_MESSAGE, status="completed"),
            ),
        )
        for name, event, now, changes, expected_error in rows:
            with self.subTest(case_name=name):
                stored_job = CLAIMED_BY_A
                key = job_key(AI_JOB_ID)
                backend, _ = self.arrange(stored_job, now)
                attempted_etags = self.lose_conditional_writes(backend, stored_job, changes=changes, times=1)

                result, output = self.call_job_service_with_output(event)

                other_job = {**stored_job, "updated_at": AI_CREATED_AT + 1, **changes}
                self.assert_error_result(result, expected_error)
                self.assertEqual(len(attempted_etags), 1)
                self.assertEqual(len(backend.s3.calls_to("get_object", key)), 2)
                self.assertEqual(backend.s3.read_json(key), other_job)
                self.assertEqual(
                    ignored_entries(output), [ignored_entry_for_error(event["op"], expected_error, stored_job)]
                )
                self.assertEqual(failed_entries(output), [])
                self.assert_no_lambda_calls(backend)

    def test_write_again_after_a_result_write_loses_once(self):
        """第一次條件寫入被搶先，但任務仍是處理中、仍由同一個認領代號認領：重讀後帶新的 ETag 再寫一次，
        成功寫入完整的預期文件，沒有印 job_result_ignored
        """
        for op, event, status, result in (
            ("complete", complete_event(), "completed", worker_result()),
            ("fail", fail_result_event(failed_parse_result()), "failed", failed_parse_result()),
        ):
            with self.subTest(op=op):
                stored_job = CLAIMED_BY_A
                key = job_key(AI_JOB_ID)
                backend, etag = self.arrange(stored_job, RESULT_NOW)
                attempted_etags = self.lose_conditional_writes(backend, stored_job, times=1)

                response, output = self.call_job_service_with_output(event)

                raced_job = {**stored_job, "updated_at": AI_CREATED_AT + 1}
                expected_job = result_written_job(raced_job, status, result, RESULT_NOW)
                self.assertEqual(response, {"ok": True, "job": expected_job})
                self.assertEqual(len(attempted_etags), 2)
                self.assertEqual(attempted_etags[0], etag)
                self.assertNotEqual(attempted_etags[1], etag)
                self.assertEqual(backend.s3.read_json(key), expected_job)
                self.assertEqual(ignored_entries(output), [])

    def test_report_expired_after_the_timeout_write_loses_once(self):
        """逾期任務的逾時結果寫入第一次被搶先（任務仍是處理中、仍由同一個代號認領）：重讀後再判斷，
        第二次寫入成功才回 expired，保存收斂成失敗的完整文件，印一行 reason 為 expired 的紀錄
        """
        stored_job = CLAIMED_BY_A
        key = job_key(AI_JOB_ID)
        backend, etag = self.arrange(stored_job, PAST_DEADLINE)
        attempted_etags = self.lose_conditional_writes(backend, stored_job, times=1)

        result, output = self.call_job_service_with_output(complete_event())

        self.assert_error_result(result, error_result("expired", EXPIRED_MESSAGE))
        self.assertEqual(len(attempted_etags), 2)
        self.assertEqual(attempted_etags[0], etag)
        self.assertEqual(backend.s3.read_json(key), settled_job(stored_job, PAST_DEADLINE))
        self.assertEqual(ignored_entries(output), [ignored_entry("complete", "expired", parser="ai")])

    def test_print_the_line_whether_or_not_debug_mode_is_on(self):
        """job_result_ignored 不受 DEBUG_MODE 控制：沒有開 debug 與開了 debug，都剛好印一行"""
        for debug_mode in (None, "true"):
            with self.subTest(debug_mode=debug_mode), mock.patch.dict(os.environ):
                if debug_mode is None:
                    os.environ.pop("DEBUG_MODE", None)
                else:
                    os.environ["DEBUG_MODE"] = debug_mode
                backend, _ = self.arrange(CLAIMED_BY_A, RESULT_NOW)

                result, output = self.call_job_service_with_output(complete_event(claim_token=TOKEN_B))

                self.assert_error_result(result, error_result("claim_mismatch", CLAIM_MISMATCH_MESSAGE))
                self.assertEqual(ignored_entries(output), [ignored_entry("complete", "claim_mismatch", parser="ai")])
                self.assert_no_lambda_calls(backend)

    def test_leave_out_the_job_id_that_is_not_a_string_in_the_failed_line(self):
        """job_result_failed 的 job_id 只在請求的 job_id 是字串時才帶；空字串仍是字串，照樣帶 ""，太長時只留開頭；
        其他操作與不是物件的事件不印

        job_id 不是小寫 UUID 的 complete 與 fail 會先回 bad_request，走不到例外，所以把 _answer 換成直接拋出例外的替身，
        再經 handle_request 送進去：這樣也確認原本的例外照樣往外拋。
        """
        error = RuntimeError("測試用的例外")
        rows = (
            ("numeric_job_id", {"op": "complete", "job_id": 42}, [failed_entry("complete", "RuntimeError", None)]),
            ("null_job_id", {"op": "fail", "job_id": None}, [failed_entry("fail", "RuntimeError", None)]),
            ("missing_job_id", {"op": "complete"}, [failed_entry("complete", "RuntimeError", None)]),
            ("empty_job_id", {"op": "fail", "job_id": ""}, [failed_entry("fail", "RuntimeError", "")]),
            ("string_job_id", {"op": "complete", "job_id": "j1"}, [failed_entry("complete", "RuntimeError", "j1")]),
            (
                "very_long_job_id",
                {"op": "complete", "job_id": VERY_LONG_JOB_ID},
                [failed_entry("complete", "RuntimeError", VERY_LONG_JOB_ID[:LOGGED_JOB_ID_LENGTH])],
            ),
            ("other_operation", {"op": "claim", "job_id": "j1"}, []),
            ("op_that_is_not_a_string", {"op": ["complete"], "job_id": "j1"}, []),
            ("event_that_is_not_an_object", "complete", []),
        )
        for name, event, expected in rows:
            with self.subTest(case_name=name):
                output = io.StringIO()

                with (
                    mock.patch.object(job_api, "_answer", side_effect=error),
                    contextlib.redirect_stdout(output),
                    self.assertRaises(RuntimeError) as raised,
                ):
                    job_api.handle_request(event, None)

                self.assertIs(raised.exception, error)
                self.assertEqual(failed_entries(output.getvalue()), expected)
                self.assertEqual(ignored_entries(output.getvalue()), [])

    # spectra-scenario: backend-job-service / 紀錄裡過長的任務 ID 只留前 64 個字元
    # spectra-scenario: backend-job-service / 紀錄裡過長的任務 ID 只留前 64 個字元 / 紀錄裡任務 ID 的長度
    def test_keep_only_the_first_64_characters_of_the_job_id_in_the_lines(self):
        """紀錄的 job_id 最多 64 個字元，留下的是開頭：5000 與 65 個字元截短，64 個字元與正常的 36 個字元原樣寫出"""
        # (名稱, 事件的 job_id, 預期的 job_result_ignored, 預期的 job_result_failed)
        rows = (
            (
                "5000_characters",
                VERY_LONG_JOB_ID,
                [ignored_entry("complete", "bad_request", VERY_LONG_JOB_ID[:64])],
                [],
            ),
            (
                "65_characters",
                VERY_LONG_JOB_ID[:65],
                [ignored_entry("complete", "bad_request", VERY_LONG_JOB_ID[:64])],
                [],
            ),
            (
                "64_characters",
                VERY_LONG_JOB_ID[:64],
                [ignored_entry("complete", "bad_request", VERY_LONG_JOB_ID[:64])],
                [],
            ),
            ("lowercase_uuid", AI_JOB_ID, [], [failed_entry("complete", "ClientError", AI_JOB_ID)]),
        )
        for name, job_id, expected_ignored, expected_failed in rows:
            with self.subTest(case_name=name):
                backend, _ = self.arrange(CLAIMED_BY_A, RESULT_NOW)
                backend.s3.fail("get_object", job_key(AI_JOB_ID), "AccessDenied", 403)
                output = io.StringIO()
                expects_function_error = self.assertRaises(ClientError) if expected_failed else contextlib.nullcontext()

                with contextlib.redirect_stdout(output), expects_function_error:
                    result = job_service_app.lambda_handler(complete_event(job_id=job_id), self.context)
                    self.assert_error_result(result, error_result("bad_request", BAD_REQUEST_MESSAGE))

                self.assertEqual(ignored_entries(output.getvalue()), expected_ignored)
                self.assertEqual(failed_entries(output.getvalue()), expected_failed)

    # spectra-scenario: backend-job-service / 印紀錄失敗時仍拋出原本的例外
    def test_raise_the_original_error_when_the_failed_line_cannot_be_printed(self):
        """complete 與 fail 讀任務時遇到 AccessDenied，印 job_result_failed 也出錯：往外拋的仍是 S3 的 AccessDenied"""
        for name, event in (("complete", complete_event()), ("fail", fail_timeout_event())):
            with self.subTest(case_name=name):
                backend, _ = self.arrange(CLAIMED_BY_A, RESULT_NOW)
                backend.s3.fail("get_object", job_key(AI_JOB_ID), "AccessDenied", 403)

                with (
                    mock.patch.object(job_api.helper, "log_event", side_effect=OSError("寫不進標準輸出")) as log_event,
                    self.assertRaises(ClientError) as raised,
                ):
                    job_service_app.lambda_handler(event, self.context)

                self.assertEqual(raised.exception.response["Error"]["Code"], "AccessDenied")
                log_event.assert_called_once()
                self.assertEqual(log_event.call_args.args[0]["event"], FAILED_EVENT)

    def test_print_a_null_status_when_the_answer_has_no_status(self):
        """回應是 not_processing 卻缺少 status：紀錄的 status 是 null，回答原樣回給呼叫端，不會變成函式錯誤

        任務規則的回應一定有 status，所以把 _answer 換成替身，再經 handle_request 送進去。
        """
        response = {"ok": False, "error": {"code": "not_processing", "message": NOT_PROCESSING_MESSAGE}}
        output = io.StringIO()

        with (
            mock.patch.object(job_api, "_answer", return_value=job_api._RequestAnswer(response)),
            contextlib.redirect_stdout(output),
        ):
            result = job_api.handle_request(complete_event(), None)

        self.assertIs(result, response)
        [entry] = ignored_entries(output.getvalue())
        self.assertEqual(entry["reason"], "not_processing")
        self.assertIsNone(entry["status"])

    def test_print_nothing_for_the_errors_of_the_other_operations(self):
        """其他操作（get_packageable、create、claim、confirm_dispatch、save_extraction_log）的錯誤
        不印 job_result_ignored：只有 complete 與 fail 才印
        """
        events = (
            ("get_packageable_for_a_missing_job", {"op": "get_packageable", "job_id": MISSING_AI_JOB_ID}),
            ("create_with_another_blog_url", create_event(blog_url=OTHER_BLOG_URL)),
            ("claim_with_another_token", claim_event(claim_token=TOKEN_B)),
            ("claim_with_an_invalid_parser", claim_event(parser="Regular")),
            ("confirm_dispatch_for_a_missing_job", dispatch_event("confirm_dispatch", MISSING_AI_JOB_ID)),
            (
                "save_extraction_log_with_another_token",
                save_extraction_log_event(job_id=AI_JOB_ID, claim_token=TOKEN_B),
            ),
            ("save_extraction_log_for_a_missing_job", save_extraction_log_event(job_id=MISSING_AI_JOB_ID)),
            ("save_extraction_log_with_invalid_logs", save_extraction_log_event(job_id=AI_JOB_ID, logs={})),
        )
        for name, event in events:
            with self.subTest(case_name=name):
                backend, _ = self.arrange(CLAIMED_BY_A, RESULT_NOW)

                result, output = self.call_job_service_with_output(event)

                self.assertIs(result["ok"], False)
                self.assertEqual(ignored_entries(output), [])
                self.assertEqual(failed_entries(output), [])
                self.assert_no_lambda_calls(backend)


class RuleErrorParserTest(WriteOperationTestCase):
    """任務規則例外帶已保存任務的 parser：直接呼叫 jobs.service，不經任務服務的入口"""

    def test_have_no_parser_when_raised_without_one(self):
        """建立例外時沒給 parser（例如 jobs.client 還原例外的寫法）：parser 是 None，狀態與說明文字照舊"""
        not_processing = JobNotProcessingError("failed")
        self.assertEqual(not_processing.status, "failed")
        self.assertIsNone(not_processing.parser)
        for error_type in (ClaimMismatchError, JobExpiredError):
            with self.subTest(error_type=error_type.__name__):
                error = error_type("說明文字")
                self.assertEqual(str(error), "說明文字")
                self.assertIsNone(error.parser)
                self.assertIsNone(error_type().parser)

    def test_carry_the_parser_of_the_stored_job(self):
        """claim、complete_claimed、fail_claimed、save_extraction_log_claimed 拋出三個例外時，都帶已保存任務的 parser：
        字串原樣帶出，沒有 parser 欄位時是 None；逾期的例外在逾時結果寫入成功之後才拋出，
        帶的是被寫成失敗的那個任務的 parser
        """
        finished_without_parser = settled_job(CLAIMED_JOB_WITHOUT_PARSER, 1_900_000_300, REGULAR_TIMEOUT_ERROR)
        # (名稱, 事先保存的任務, 現在時間, 要呼叫的函式, 預期拋出的例外, 預期的 parser)
        rows = (
            (
                "claim_a_completed_ai_job",
                build_ai_job(status="completed", result=worker_result()),
                AI_CREATED_AT,
                lambda: service.claim(AI_JOB_ID, TOKEN_A, REQUEST_ID, "ai"),
                JobNotProcessingError,
                "ai",
            ),
            (
                "claim_a_failed_regular_job",
                build_submitted_regular_job(job_id=AI_JOB_ID, status="failed", result=failed_parse_result()),
                AI_CREATED_AT + 100,
                lambda: service.claim(AI_JOB_ID, TOKEN_A, REQUEST_ID, "regular"),
                JobNotProcessingError,
                "regular",
            ),
            (
                "claim_an_expired_regular_job",
                build_submitted_regular_job(job_id=AI_JOB_ID),
                AI_EXPIRES_AT,
                lambda: service.claim(AI_JOB_ID, TOKEN_A, REQUEST_ID, "regular"),
                JobExpiredError,
                "regular",
            ),
            (
                "complete_a_job_claimed_with_another_token",
                CLAIMED_BY_B,
                RESULT_NOW,
                lambda: service.complete_claimed(AI_JOB_ID, TOKEN_A, worker_result()),
                ClaimMismatchError,
                "ai",
            ),
            (
                "complete_a_finished_job_without_a_parser",
                finished_without_parser,
                1_900_000_300,
                lambda: service.complete_claimed(AI_JOB_ID, TOKEN_A, worker_result()),
                JobNotProcessingError,
                None,
            ),
            (
                "fail_an_expired_regular_job",
                build_claimed_regular_job(TOKEN_A, job_id=AI_JOB_ID),
                AI_EXPIRES_AT,
                lambda: service.fail_claimed(AI_JOB_ID, TOKEN_A, timed_out=True),
                JobExpiredError,
                "regular",
            ),
            (
                "fail_a_job_claimed_with_another_token_and_a_numeric_parser",
                build_claimed_ai_job(TOKEN_B, parser=5),
                RESULT_NOW,
                lambda: service.fail_claimed(AI_JOB_ID, TOKEN_A, timed_out=True),
                ClaimMismatchError,
                None,
            ),
            (
                "save_the_log_of_a_regular_job_claimed_with_another_token",
                build_claimed_regular_job(TOKEN_B, job_id=AI_JOB_ID),
                RESULT_NOW,
                lambda: service.save_extraction_log_claimed(AI_JOB_ID, TOKEN_A, saved_log_entries()),
                ClaimMismatchError,
                "regular",
            ),
        )
        for name, stored_job, now, call, error_type, expected_parser in rows:
            with self.subTest(case_name=name):
                self.arrange(stored_job, now)

                with self.assertRaises(error_type) as raised:
                    call()

                self.assertEqual(raised.exception.parser, expected_parser)


@dataclass(frozen=True)
class SaveExtractionLogCase:
    """範例表「Log saving outcomes」的一列：事先保存的任務、現在時間，以及預期的結果與保存之後的 log 物件

    請求都是 spec 範例的一般任務 ID、認領代號 A 與 1 筆 log。
    """

    # 子測試名稱
    name: str
    # 事先保存的任務文件；None 代表 S3 裡沒有這個任務
    stored_job: dict | None
    # 這一列固定的現在時間（UTC 秒）
    now: int
    # 預期的錯誤回傳值；None 代表成功，回傳 {"ok": True}
    expected_error: dict | None
    # 保存之後的 log 物件；None 代表 S3 裡沒有 log 物件（不該有任何寫入）
    expected_log: dict | None


# 範例表「Log saving outcomes」的全部六列，順序與 spec 相同
SAVE_EXTRACTION_LOG_CASES = (
    SaveExtractionLogCase(
        name="save_for_a_processing_job_claimed_with_token_a",
        stored_job=build_claimed_regular_job(TOKEN_A),
        now=RESULT_NOW,
        expected_error=None,
        expected_log=saved_log_object(),
    ),
    SaveExtractionLogCase(
        name="save_for_a_completed_job_claimed_with_token_a",
        stored_job=build_claimed_regular_job(TOKEN_A, status="completed", result=worker_result()),
        now=RESULT_NOW,
        expected_error=None,
        expected_log=saved_log_object(),
    ),
    SaveExtractionLogCase(
        name="save_for_a_job_failed_by_timeout_after_its_deadline",
        stored_job=settled_job(build_claimed_regular_job(TOKEN_A), PAST_DEADLINE, REGULAR_TIMEOUT_ERROR),
        now=PAST_DEADLINE,
        expected_error=None,
        expected_log=saved_log_object(),
    ),
    SaveExtractionLogCase(
        name="save_for_a_job_claimed_with_token_b",
        stored_job=build_claimed_regular_job(TOKEN_B),
        now=RESULT_NOW,
        expected_error=error_result("claim_mismatch", CLAIM_MISMATCH_MESSAGE),
        expected_log=None,
    ),
    SaveExtractionLogCase(
        name="save_for_a_job_nobody_claimed",
        stored_job=build_submitted_regular_job(),
        now=RESULT_NOW,
        expected_error=error_result("claim_mismatch", CLAIM_MISMATCH_MESSAGE),
        expected_log=None,
    ),
    SaveExtractionLogCase(
        name="save_for_a_missing_job",
        stored_job=None,
        now=RESULT_NOW,
        expected_error=error_result("not_found", NOT_FOUND_MESSAGE),
        expected_log=None,
    ),
)

# 補充的保存情況：不看任務狀態（失敗並帶 worker 結果）、不看 parser（AI 任務、沒有 parser 欄位的舊任務）、
# 不看期限欄位的格式；認領代號只比對完全相同的值：認領了卻沒有記代號、代號是 null、保存的代號只有大小寫不同，都是 claim_mismatch
EXTRA_SAVE_EXTRACTION_LOG_CASES = (
    SaveExtractionLogCase(
        name="save_for_a_failed_job_with_a_worker_result",
        stored_job=build_claimed_regular_job(TOKEN_A, status="failed", result=failed_parse_result()),
        now=RESULT_NOW,
        expected_error=None,
        expected_log=saved_log_object(),
    ),
    SaveExtractionLogCase(
        name="save_for_an_ai_job_claimed_with_token_a",
        stored_job=build_claimed_regular_job(TOKEN_A, parser="ai"),
        now=RESULT_NOW,
        expected_error=None,
        expected_log=saved_log_object(),
    ),
    SaveExtractionLogCase(
        name="save_for_a_job_without_a_parser_claimed_with_token_a",
        stored_job=without_field(build_claimed_regular_job(TOKEN_A), "parser"),
        now=RESULT_NOW,
        expected_error=None,
        expected_log=saved_log_object(),
    ),
    SaveExtractionLogCase(
        name="save_for_a_job_with_a_deadline_that_is_not_an_integer",
        stored_job=build_claimed_regular_job(TOKEN_A, expires_at="soon"),
        now=PAST_DEADLINE,
        expected_error=None,
        expected_log=saved_log_object(),
    ),
    SaveExtractionLogCase(
        name="save_for_a_job_claimed_without_a_token",
        stored_job=build_submitted_regular_job(worker_claimed_at=STORED_CLAIM_AT),
        now=RESULT_NOW,
        expected_error=error_result("claim_mismatch", CLAIM_MISMATCH_MESSAGE),
        expected_log=None,
    ),
    SaveExtractionLogCase(
        name="save_for_a_job_with_a_null_claim_token",
        stored_job=build_claimed_regular_job(None),
        now=RESULT_NOW,
        expected_error=error_result("claim_mismatch", CLAIM_MISMATCH_MESSAGE),
        expected_log=None,
    ),
    SaveExtractionLogCase(
        name="save_for_a_job_whose_stored_token_differs_in_letter_case",
        stored_job=build_claimed_regular_job(TOKEN_A.upper()),
        now=RESULT_NOW,
        expected_error=error_result("claim_mismatch", CLAIM_MISMATCH_MESSAGE),
        expected_log=None,
    ),
)


class SaveExtractionLogTest(WriteOperationTestCase):
    """save_extraction_log：替認領任務的擷取 worker 保存擷取 log（spec 的 Requirement：The job service stores the extraction log）"""

    def assert_save_outcome(self, case: SaveExtractionLogCase):
        """檢查一種保存情況：回預期的成功或錯誤結果；任務文件的內容與 ETag 都沒變；
        log 物件成功時剛好被寫入一次、內容等於預期，失敗時沒有任何寫入；不印 job_result_ignored 與 job_result_failed；
        沒有呼叫 Lambda

        Args:
            case: 範例表的一列
        """
        backend, etag = self.arrange(case.stored_job, case.now, job_id=REGULAR_JOB_ID)

        result, output = self.call_job_service_with_output(save_extraction_log_event())

        if case.expected_error is None:
            self.assertEqual(json.dumps(result, sort_keys=True), '{"ok": true}')
        else:
            self.assert_error_result(result, case.expected_error)
        job_object_key = job_key(REGULAR_JOB_ID)
        if case.stored_job is None:
            self.assertNotIn(job_object_key, backend.s3.objects)
        else:
            self.assertEqual(backend.s3.read_json(job_object_key), case.stored_job, "任務文件應該維持原樣")
            self.assertEqual(backend.s3.objects[job_object_key].etag, etag, "任務文件的 ETag 應該維持原樣")
        log_object_key = log_key(REGULAR_JOB_ID)
        if case.expected_log is None:
            self.assertNotIn(log_object_key, backend.s3.objects)
            self.assertEqual(backend.s3.written_keys(), [])
        else:
            self.assertEqual(backend.s3.read_json(log_object_key), case.expected_log)
            self.assertEqual(backend.s3.written_keys(), [log_object_key])
        self.assertEqual(ignored_entries(output), [])
        self.assertEqual(failed_entries(output), [])
        self.assert_no_lambda_calls(backend)

    # spectra-scenario: backend-job-service / Save the log of the worker that claimed the job
    # spectra-scenario: backend-job-service / Save the log of the worker that claimed the job / Log saving outcomes
    def test_save_the_log_of_the_worker_that_claimed_the_job(self):
        """範例表每一列各用一個全新的後端：認領代號相符時回 {"ok": true} 並寫入 log 物件，不看任務狀態與期限，任務文件不變；
        代號不符（含沒有人認領）回 claim_mismatch、任務不存在回 not_found，都不寫入 log；每一列都不印 job_result_ignored 與 job_result_failed
        """
        for case in SAVE_EXTRACTION_LOG_CASES:
            with self.subTest(case_name=case.name):
                self.assert_save_outcome(case)

    def test_save_the_other_logs(self):
        """補充的保存情況：不看任務狀態（失敗並帶 worker 結果）、parser、期限欄位的格式；
        認領了卻沒有記代號、代號是 null、保存的代號只有大小寫不同，都是 claim_mismatch
        """
        for case in EXTRA_SAVE_EXTRACTION_LOG_CASES:
            with self.subTest(case_name=case.name):
                self.assert_save_outcome(case)

    # spectra-scenario: backend-job-service / Replace an earlier log
    def test_replace_an_earlier_log(self):
        """已完成、用代號 A 認領的任務，已有 1 筆的 log 物件：用代號 A 保存 2 筆 log，回 {"ok": true}，
        log 物件剛好是新的 2 筆（舊的整份被取代），任務文件不變
        """
        stored_job = build_claimed_regular_job(TOKEN_A, status="completed", result=worker_result())
        backend, etag = self.arrange(stored_job, RESULT_NOW, job_id=REGULAR_JOB_ID)
        earlier_entries = [{"timestamp": 1900000010.0, "message": "先前保存的紀錄"}]
        backend.s3.seed_json(log_key(REGULAR_JOB_ID), saved_log_object(earlier_entries))
        new_entries = [
            {"timestamp": 1900000020.5, "message": "開始擷取"},
            {"timestamp": 1900000021.0, "message": "擷取完成"},
        ]

        result = self.call_job_service(save_extraction_log_event(logs=new_entries))

        self.assertEqual(result, {"ok": True})
        saved_log = backend.s3.read_json(log_key(REGULAR_JOB_ID))
        self.assertEqual(saved_log, saved_log_object(new_entries))
        self.assertEqual(len(saved_log["logs"]), 2)
        self.assertEqual(backend.s3.written_keys(), [log_key(REGULAR_JOB_ID)])
        self.assertEqual(backend.s3.read_json(job_key(REGULAR_JOB_ID)), stored_job)
        self.assertEqual(backend.s3.objects[job_key(REGULAR_JOB_ID)].etag, etag)
        self.assert_no_lambda_calls(backend)

    def test_keep_the_log_when_another_token_tries_to_replace_it(self):
        """已有 log 物件，別的認領代號想保存：回 claim_mismatch，log 物件的內容與 ETag 都沒變，沒有任何寫入
        （擋住 Lambda 重送的事件，或別的 worker 把 log 蓋掉）
        """
        backend, _ = self.arrange(build_claimed_regular_job(TOKEN_A), RESULT_NOW, job_id=REGULAR_JOB_ID)
        log_etag = backend.s3.seed_json(log_key(REGULAR_JOB_ID), saved_log_object())

        result = self.call_job_service(
            save_extraction_log_event(claim_token=TOKEN_B, logs=[{"timestamp": 1.0, "message": "別的 worker 的紀錄"}])
        )

        self.assert_error_result(result, error_result("claim_mismatch", CLAIM_MISMATCH_MESSAGE))
        self.assertEqual(backend.s3.read_json(log_key(REGULAR_JOB_ID)), saved_log_object())
        self.assertEqual(backend.s3.objects[log_key(REGULAR_JOB_ID)].etag, log_etag)
        self.assertEqual(backend.s3.written_keys(), [])
        self.assert_no_lambda_calls(backend)

    def test_store_the_log_entries_as_given(self):
        """log 的元素原樣保存，不檢查內容：空陣列、各種 JSON 型別的元素、缺少 timestamp 與 message 的物件、含換行與反斜線的文字"""
        rows = (
            ("empty_list", []),
            ("entries_of_every_json_type", ["文字", 5, 1.5, True, None, {"nested": [1, {"a": None}]}, [1, 2]]),
            ("entries_without_timestamp_or_message", [{"unexpected": "欄位"}]),
            ("text_with_a_line_break_and_a_backslash", ["第一行\n第二行與反斜線 \\"]),
        )
        for name, entries in rows:
            with self.subTest(case_name=name):
                backend, _ = self.arrange(build_claimed_regular_job(TOKEN_A), RESULT_NOW, job_id=REGULAR_JOB_ID)

                result = self.call_job_service(save_extraction_log_event(logs=entries))

                self.assertEqual(result, {"ok": True})
                self.assertEqual(backend.s3.read_json(log_key(REGULAR_JOB_ID)), saved_log_object(entries))

    def test_ignore_extra_fields_in_the_request(self):
        """請求裡多出的欄位忽略：照樣保存，log 物件只有 job_id 與 logs 兩個欄位"""
        backend, _ = self.arrange(build_claimed_regular_job(TOKEN_A), RESULT_NOW, job_id=REGULAR_JOB_ID)

        result = self.call_job_service(save_extraction_log_event(note="多出來的欄位", result={"a": 1}, parser="ai"))

        self.assertEqual(result, {"ok": True})
        self.assertEqual(backend.s3.read_json(log_key(REGULAR_JOB_ID)), saved_log_object())

    def test_do_not_catch_s3_errors(self):
        """讀任務或寫 log 物件遇到 S3 的 AccessDenied：往外拋，讓這次呼叫以函式錯誤結束；任務文件不變，沒有 log 物件，
        而且不印 job_result_ignored 與 job_result_failed（那兩種紀錄只屬於 complete 與 fail）
        """
        rows = (
            ("read_the_job", "get_object", job_key(REGULAR_JOB_ID)),
            ("write_the_log", "put_object", log_key(REGULAR_JOB_ID)),
        )
        for name, failing_operation, failing_key in rows:
            with self.subTest(case_name=name):
                stored_job = build_claimed_regular_job(TOKEN_A)
                backend, etag = self.arrange(stored_job, RESULT_NOW, job_id=REGULAR_JOB_ID)
                backend.s3.fail(failing_operation, failing_key, "AccessDenied", 403)
                output = io.StringIO()

                with contextlib.redirect_stdout(output), self.assertRaises(ClientError) as raised:
                    job_service_app.lambda_handler(save_extraction_log_event(), self.context)

                self.assertEqual(raised.exception.response["Error"]["Code"], "AccessDenied")
                self.assertEqual(backend.s3.read_json(job_key(REGULAR_JOB_ID)), stored_job)
                self.assertEqual(backend.s3.objects[job_key(REGULAR_JOB_ID)].etag, etag)
                self.assertNotIn(log_key(REGULAR_JOB_ID), backend.s3.objects)
                self.assertEqual(ignored_entries(output.getvalue()), [])
                self.assertEqual(failed_entries(output.getvalue()), [])
                self.assert_no_lambda_calls(backend)


# 範例表「Unrecognized requests」的全表 29 列，順序與 spec 相同。
# 每列最後一個欄位是預期印出的 job_result_ignored 紀錄：只有 op 是 complete 或 fail 的六列各印一行，
# reason 是 bad_request，job_id 是字串才帶；其他 23 列（包括最後四列 save_extraction_log）都不印
SPEC_UNRECOGNIZED_EVENTS = (
    ("empty_object", {}, []),
    ("string_instead_of_object", "get_packageable", []),
    ("create_with_only_a_job_id", {"op": "create", "job_id": "j1"}, []),
    ("get_packageable_without_job_id", {"op": "get_packageable"}, []),
    ("get_packageable_with_empty_job_id", {"op": "get_packageable", "job_id": ""}, []),
    ("get_packageable_with_numeric_job_id", {"op": "get_packageable", "job_id": 42}, []),
    ("get_job", {"op": "get", "job_id": "j1"}, []),
    ("worker_event", {"_async_worker": True, "_worker_type": "photos", "job_id": "j1"}, []),
    ("unknown_op", {"op": "delete", "job_id": "j1"}, []),
    ("create_with_an_uppercase_job_id", create_event(job_id=UPPERCASE_JOB_ID), []),
    ("create_with_an_empty_blog_url", create_event(blog_url=""), []),
    ("create_with_an_uppercase_regular_parser", create_event(parser="Regular"), []),
    ("confirm_dispatch_with_an_empty_job_id", {"op": "confirm_dispatch", "job_id": ""}, []),
    ("confirm_dispatch_with_a_short_job_id", {"op": "confirm_dispatch", "job_id": "j1"}, []),
    ("reject_dispatch_with_a_short_job_id", {"op": "reject_dispatch", "job_id": "j1"}, []),
    ("claim_with_a_short_job_id", claim_event(job_id="j1", request_id="r-1"), []),
    ("claim_with_an_uppercase_job_id", claim_event(job_id=UPPERCASE_JOB_ID, request_id="r-1"), []),
    ("claim_with_a_token_that_is_not_a_uuid", claim_event(claim_token="not-a-uuid", request_id="r-1"), []),
    ("claim_without_a_request_id", without_field(claim_event(), "request_id"), []),
    (
        "complete_with_a_short_job_id",
        complete_event(job_id="j1", result={}),
        [ignored_entry("complete", "bad_request", "j1")],
    ),
    (
        "complete_with_a_result_that_is_a_list",
        complete_event(result=[]),
        [ignored_entry("complete", "bad_request")],
    ),
    ("fail_with_a_short_job_id", fail_timeout_event(job_id="j1"), [ignored_entry("fail", "bad_request", "j1")]),
    (
        "fail_without_a_result_or_timed_out",
        without_field(fail_timeout_event(), "timed_out"),
        [ignored_entry("fail", "bad_request")],
    ),
    (
        "fail_with_both_a_result_and_timed_out",
        fail_result_event({"errors": ["x"]}, timed_out=True),
        [ignored_entry("fail", "bad_request")],
    ),
    ("fail_with_timed_out_false", fail_timeout_event(timed_out=False), [ignored_entry("fail", "bad_request")]),
    (
        "save_extraction_log_with_a_short_job_id",
        save_extraction_log_event(job_id="j1", logs=[]),
        [],
    ),
    (
        "save_extraction_log_without_logs",
        without_field(save_extraction_log_event(job_id=AI_JOB_ID), "logs"),
        [],
    ),
    (
        "save_extraction_log_with_logs_that_is_an_object",
        save_extraction_log_event(job_id=AI_JOB_ID, logs={}),
        [],
    ),
    (
        "save_extraction_log_with_a_token_that_is_not_a_uuid",
        save_extraction_log_event(job_id=AI_JOB_ID, claim_token="not-a-uuid", logs=[]),
        [],
    ),
)

# 不是小寫 UUID 的任務 ID，每個寫入操作都要拒絕：結尾多一個換行、前面有空白、大寫字母、缺少連字號、太短、太長、
# 其他文字的 UUID 寫法，以及會跑出任務資料夾的路徑。每一項是子測試名稱與任務 ID
MALFORMED_JOB_IDS = (
    ("trailing_newline", AI_JOB_ID + "\n"),
    ("leading_space", " " + AI_JOB_ID),
    ("uppercase", UPPERCASE_JOB_ID),
    ("without_hyphens", AI_JOB_ID.replace("-", "")),
    ("too_short", AI_JOB_ID[:-1]),
    ("too_long", AI_JOB_ID + "0"),
    ("urn", "urn:uuid:" + AI_JOB_ID),
    ("path", "../" + AI_JOB_ID),
)

# 補充的無法辨識的寫入請求，任務 ID、網址與 parser 都帶著剛好會讀到已保存任務的值，所以誤判成可辨識就會讀到它
# （parser 是 regular 的各種寫法：大小寫不同、前後有空白、放進清單或物件，都不是剛好的 "regular"）：
# create 的任務 ID 格式不對（結尾多一個換行、前後有空白、大小寫混用、缺少或多出連字號、長度不對、其他文字的 UUID 寫法、
# 阿拉伯數字以外的數字字元、不是字串）、網址缺少或不是非空字串、parser 缺少或不是剛好的 "ai"，
# 以及 confirm_dispatch 與 reject_dispatch 的任務 ID 缺少、是空字串或不是字串，
# claim 的任務 ID、認領代號（小寫 UUID）、request id（非空字串）與 parser 缺少或格式不對，
# 以及 save_extraction_log 的任務 ID、認領代號（小寫 UUID）與 logs（JSON 陣列）缺少或格式不對
EXTRA_UNRECOGNIZED_EVENTS = (
    ("create_with_a_trailing_newline_in_the_job_id", create_event(job_id=AI_JOB_ID + "\n")),
    ("create_with_a_leading_space_in_the_job_id", create_event(job_id=" " + AI_JOB_ID)),
    ("create_with_a_mixed_case_job_id", create_event(job_id="0000000A-0000-4000-8000-00000000001a")),
    ("create_with_a_job_id_without_hyphens", create_event(job_id=AI_JOB_ID.replace("-", ""))),
    ("create_with_a_job_id_that_is_too_short", create_event(job_id=AI_JOB_ID[:-1])),
    ("create_with_a_job_id_that_is_too_long", create_event(job_id=AI_JOB_ID + "0")),
    ("create_with_a_urn_job_id", create_event(job_id="urn:uuid:" + AI_JOB_ID)),
    ("create_with_a_braced_job_id", create_event(job_id="{" + AI_JOB_ID + "}")),
    (
        "create_with_non_ascii_digits_in_the_job_id",
        create_event(job_id="-".join("٠" * length for length in (8, 4, 4, 4, 12))),
    ),
    ("create_with_a_null_job_id", create_event(job_id=None)),
    ("create_with_a_numeric_job_id", create_event(job_id=42)),
    ("create_with_a_boolean_job_id", create_event(job_id=True)),
    ("create_with_a_list_job_id", create_event(job_id=[AI_JOB_ID])),
    ("create_without_a_blog_url", {"op": "create", "job_id": AI_JOB_ID, "parser": "ai"}),
    ("create_with_a_null_blog_url", create_event(blog_url=None)),
    ("create_with_a_numeric_blog_url", create_event(blog_url=42)),
    ("create_with_a_boolean_blog_url", create_event(blog_url=True)),
    ("create_with_a_list_blog_url", create_event(blog_url=[AI_BLOG_URL])),
    ("create_with_an_object_blog_url", create_event(blog_url={"url": AI_BLOG_URL})),
    ("create_without_a_parser", {"op": "create", "job_id": AI_JOB_ID, "blog_url": AI_BLOG_URL}),
    ("create_with_a_null_parser", create_event(parser=None)),
    ("create_with_an_empty_parser", create_event(parser="")),
    ("create_with_an_uppercase_parser", create_event(parser="AI")),
    ("create_with_a_parser_with_a_space", create_event(parser="ai ")),
    ("create_with_a_regular_parser_with_a_space", create_event(parser="regular ")),
    ("create_with_an_all_uppercase_regular_parser", create_event(parser="REGULAR")),
    ("create_with_a_regular_parser_in_a_list", create_event(parser=["regular"])),
    ("create_with_a_regular_parser_in_an_object", create_event(parser={"name": "regular"})),
    ("create_with_a_boolean_parser", create_event(parser=True)),
    ("create_with_a_numeric_parser", create_event(parser=1)),
    ("create_with_a_list_parser", create_event(parser=["ai"])),
    ("create_with_an_object_parser", create_event(parser={"name": "ai"})),
    ("confirm_dispatch_without_a_job_id", {"op": "confirm_dispatch"}),
    ("confirm_dispatch_with_a_null_job_id", {"op": "confirm_dispatch", "job_id": None}),
    ("confirm_dispatch_with_a_numeric_job_id", {"op": "confirm_dispatch", "job_id": 42}),
    ("reject_dispatch_without_a_job_id", {"op": "reject_dispatch"}),
    ("reject_dispatch_with_an_empty_job_id", {"op": "reject_dispatch", "job_id": ""}),
    ("reject_dispatch_with_a_boolean_job_id", {"op": "reject_dispatch", "job_id": True}),
    ("reject_dispatch_with_a_list_job_id", {"op": "reject_dispatch", "job_id": [AI_JOB_ID]}),
    ("claim_without_a_job_id", {"op": "claim", "claim_token": TOKEN_A, "request_id": REQUEST_ID, "parser": "ai"}),
    ("claim_with_an_empty_job_id", claim_event(job_id="")),
    ("claim_with_a_null_job_id", claim_event(job_id=None)),
    ("claim_without_a_token", {"op": "claim", "job_id": AI_JOB_ID, "request_id": REQUEST_ID, "parser": "ai"}),
    ("claim_with_a_null_token", claim_event(claim_token=None)),
    ("claim_with_an_empty_token", claim_event(claim_token="")),
    ("claim_with_an_uppercase_token", claim_event(claim_token=TOKEN_A.upper())),
    ("claim_with_a_trailing_newline_in_the_token", claim_event(claim_token=TOKEN_A + "\n")),
    ("claim_with_a_token_without_hyphens", claim_event(claim_token=TOKEN_A.replace("-", ""))),
    ("claim_with_a_numeric_token", claim_event(claim_token=42)),
    ("claim_with_a_boolean_token", claim_event(claim_token=True)),
    ("claim_with_a_list_token", claim_event(claim_token=[TOKEN_A])),
    ("claim_with_an_empty_request_id", claim_event(request_id="")),
    ("claim_with_a_null_request_id", claim_event(request_id=None)),
    ("claim_with_a_numeric_request_id", claim_event(request_id=42)),
    ("claim_with_a_boolean_request_id", claim_event(request_id=True)),
    ("claim_with_a_list_request_id", claim_event(request_id=[REQUEST_ID])),
    ("claim_without_a_parser", {"op": "claim", "job_id": AI_JOB_ID, "claim_token": TOKEN_A, "request_id": REQUEST_ID}),
    ("claim_with_a_null_parser", claim_event(parser=None)),
    ("claim_with_an_uppercase_parser", claim_event(parser="AI")),
    ("claim_with_an_uppercase_regular_parser", claim_event(parser="Regular")),
    ("claim_with_a_regular_parser_with_a_space", claim_event(parser="regular ")),
    ("claim_with_an_all_uppercase_regular_parser", claim_event(parser="REGULAR")),
    ("claim_with_a_regular_parser_in_a_list", claim_event(parser=["regular"])),
    ("claim_with_a_boolean_parser", claim_event(parser=True)),
    ("claim_with_a_list_parser", claim_event(parser=["ai"])),
    ("save_extraction_log_without_a_job_id", {"op": "save_extraction_log", "claim_token": TOKEN_A, "logs": []}),
    ("save_extraction_log_with_an_empty_job_id", save_extraction_log_event(job_id="")),
    ("save_extraction_log_with_a_null_job_id", save_extraction_log_event(job_id=None)),
    ("save_extraction_log_with_a_numeric_job_id", save_extraction_log_event(job_id=42)),
    ("save_extraction_log_with_a_list_job_id", save_extraction_log_event(job_id=[REGULAR_JOB_ID])),
    (
        "save_extraction_log_without_a_token",
        {"op": "save_extraction_log", "job_id": REGULAR_JOB_ID, "logs": saved_log_entries()},
    ),
    ("save_extraction_log_with_a_null_token", save_extraction_log_event(claim_token=None)),
    ("save_extraction_log_with_an_empty_token", save_extraction_log_event(claim_token="")),
    ("save_extraction_log_with_an_uppercase_token", save_extraction_log_event(claim_token=TOKEN_A.upper())),
    (
        "save_extraction_log_with_a_trailing_newline_in_the_token",
        save_extraction_log_event(claim_token=TOKEN_A + "\n"),
    ),
    (
        "save_extraction_log_with_a_token_without_hyphens",
        save_extraction_log_event(claim_token=TOKEN_A.replace("-", "")),
    ),
    ("save_extraction_log_with_a_numeric_token", save_extraction_log_event(claim_token=42)),
    ("save_extraction_log_with_a_boolean_token", save_extraction_log_event(claim_token=True)),
    ("save_extraction_log_with_a_list_token", save_extraction_log_event(claim_token=[TOKEN_A])),
    (
        "save_extraction_log_without_logs_in_a_full_request",
        without_field(save_extraction_log_event(), "logs"),
    ),
    ("save_extraction_log_with_null_logs", save_extraction_log_event(logs=None)),
    ("save_extraction_log_with_logs_as_text", save_extraction_log_event(logs="[]")),
    ("save_extraction_log_with_numeric_logs", save_extraction_log_event(logs=1)),
    ("save_extraction_log_with_boolean_logs", save_extraction_log_event(logs=True)),
    ("save_extraction_log_with_logs_as_an_object", save_extraction_log_event(logs={"0": {"message": "開始擷取"}})),
)

# 補充的無法辨識的 complete 與 fail 請求（每列最後一個欄位是預期印出的紀錄，都是 reason 為 bad_request 的一行）：
# 任務 ID 缺少、是空字串或不是字串（不是字串時，紀錄沒有 job_id；空字串仍是字串，紀錄帶 ""）、
# 認領代號缺少或不是小寫 UUID、complete 的 result 缺少或不是 JSON 物件、
# fail 的 result 不是 JSON 物件、timed_out 不是剛好的 true、result 與 timed_out 兩個都有或兩個都沒有
EXTRA_RESULT_UNRECOGNIZED_EVENTS = (
    (
        "complete_without_a_job_id",
        without_field(complete_event(), "job_id"),
        [ignored_entry("complete", "bad_request", None)],
    ),
    ("complete_with_an_empty_job_id", complete_event(job_id=""), [ignored_entry("complete", "bad_request", "")]),
    ("complete_with_a_null_job_id", complete_event(job_id=None), [ignored_entry("complete", "bad_request", None)]),
    ("complete_with_a_numeric_job_id", complete_event(job_id=42), [ignored_entry("complete", "bad_request", None)]),
    (
        "complete_with_a_list_job_id",
        complete_event(job_id=[AI_JOB_ID]),
        [ignored_entry("complete", "bad_request", None)],
    ),
    (
        "complete_without_a_token",
        without_field(complete_event(), "claim_token"),
        [ignored_entry("complete", "bad_request")],
    ),
    ("complete_with_a_null_token", complete_event(claim_token=None), [ignored_entry("complete", "bad_request")]),
    (
        "complete_with_an_uppercase_token",
        complete_event(claim_token=TOKEN_A.upper()),
        [ignored_entry("complete", "bad_request")],
    ),
    (
        "complete_with_a_trailing_newline_in_the_token",
        complete_event(claim_token=TOKEN_A + "\n"),
        [ignored_entry("complete", "bad_request")],
    ),
    (
        "complete_with_a_token_that_is_not_a_uuid",
        complete_event(claim_token="not-a-uuid"),
        [ignored_entry("complete", "bad_request")],
    ),
    ("complete_with_a_numeric_token", complete_event(claim_token=42), [ignored_entry("complete", "bad_request")]),
    (
        "complete_without_a_result",
        without_field(complete_event(), "result"),
        [ignored_entry("complete", "bad_request")],
    ),
    ("complete_with_a_null_result", complete_event(result=None), [ignored_entry("complete", "bad_request")]),
    ("complete_with_a_string_result", complete_event(result="{}"), [ignored_entry("complete", "bad_request")]),
    ("complete_with_a_numeric_result", complete_event(result=5), [ignored_entry("complete", "bad_request")]),
    (
        "complete_with_a_list_result",
        complete_event(result=[worker_result()]),
        [ignored_entry("complete", "bad_request")],
    ),
    (
        "fail_without_a_job_id",
        without_field(fail_timeout_event(), "job_id"),
        [ignored_entry("fail", "bad_request", None)],
    ),
    ("fail_with_an_empty_job_id", fail_timeout_event(job_id=""), [ignored_entry("fail", "bad_request", "")]),
    ("fail_with_a_numeric_job_id", fail_timeout_event(job_id=42), [ignored_entry("fail", "bad_request", None)]),
    (
        "fail_without_a_token",
        without_field(fail_timeout_event(), "claim_token"),
        [ignored_entry("fail", "bad_request")],
    ),
    (
        "fail_with_an_uppercase_token",
        fail_timeout_event(claim_token=TOKEN_A.upper()),
        [ignored_entry("fail", "bad_request")],
    ),
    (
        "fail_with_a_null_result",
        fail_result_event(None),
        [ignored_entry("fail", "bad_request")],
    ),
    ("fail_with_a_string_result", fail_result_event("{}"), [ignored_entry("fail", "bad_request")]),
    ("fail_with_a_list_result", fail_result_event([]), [ignored_entry("fail", "bad_request")]),
    ("fail_with_timed_out_one", fail_timeout_event(timed_out=1), [ignored_entry("fail", "bad_request")]),
    ("fail_with_timed_out_as_text", fail_timeout_event(timed_out="true"), [ignored_entry("fail", "bad_request")]),
    ("fail_with_timed_out_null", fail_timeout_event(timed_out=None), [ignored_entry("fail", "bad_request")]),
    ("fail_with_timed_out_zero", fail_timeout_event(timed_out=0), [ignored_entry("fail", "bad_request")]),
    (
        "fail_with_a_result_and_timed_out_true",
        fail_result_event(failed_parse_result(), timed_out=True),
        [ignored_entry("fail", "bad_request")],
    ),
    (
        "fail_with_a_result_and_timed_out_false",
        fail_result_event(failed_parse_result(), timed_out=False),
        [ignored_entry("fail", "bad_request")],
    ),
    (
        "fail_without_a_result_or_timed_out",
        without_field(fail_timeout_event(), "timed_out"),
        [ignored_entry("fail", "bad_request")],
    ),
)


class UnrecognizedWriteRequestsTest(WriteOperationTestCase):
    """寫入操作缺少欄位或欄位格式不對，回 bad_request，而且不碰 S3 與 Lambda（spec 的 Scenario：Reject an unrecognized request）"""

    def assert_bad_request(self, event: Any, logged: list[dict] | None = None):
        """檢查這個事件回 bad_request：S3 完全沒有被呼叫，沒有呼叫任何 Lambda，已保存的任務也沒有改動，
        job_result_ignored 紀錄剛好是預期的那幾行

        S3 裡事先放了一個 spec 範例的處理中任務，事件如果被誤判成可辨識，就會讀到它而回傳成功結果或其他錯誤。

        Args:
            event: 要交給入口的事件
            logged: 預期印出的 job_result_ignored 紀錄；None 代表一行都不該印
        """
        stored_job = build_ai_job()
        backend, etag = self.arrange(stored_job, PAST_DEADLINE)

        result, output = self.call_job_service_with_output(event)

        self.assert_error_result(result, error_result("bad_request", BAD_REQUEST_MESSAGE))
        self.assertEqual(backend.s3.calls, [])
        self.assert_no_lambda_calls(backend)
        self.assert_job_unchanged(backend, stored_job, etag)
        self.assertEqual(ignored_entries(output), [] if logged is None else logged)
        self.assertEqual(failed_entries(output), [])

    # spectra-scenario: backend-job-service / Reject an unrecognized request
    # spectra-scenario: backend-job-service / Reject an unrecognized request / Unrecognized requests
    def test_reject_the_unrecognized_requests_in_the_spec(self):
        """spec 範例表的全部 29 種請求都回 bad_request，沒有任何 S3 呼叫，也沒有 Lambda 呼叫；
        op 是 complete 或 fail 的 6 列各印一行 reason 為 bad_request 的 job_result_ignored，其他 23 列不印
        """
        for case_name, event, logged in SPEC_UNRECOGNIZED_EVENTS:
            with self.subTest(case_name=case_name):
                self.assert_bad_request(event, logged)

    def test_require_a_lowercase_uuid_from_every_write_operation(self):
        """七個寫入操作的任務 ID 都要是小寫 UUID：其他欄位都合格，只有任務 ID 的寫法不對時，回 bad_request 而且不碰 S3

        get_packageable 不在這裡：它的任務 ID 來自使用者，格式不對時照舊是 not_found（見 test_job_service）。
        """
        for name, job_id in MALFORMED_JOB_IDS:
            for event in (
                create_event(job_id=job_id),
                dispatch_event("confirm_dispatch", job_id),
                dispatch_event("reject_dispatch", job_id),
                claim_event(job_id=job_id),
                complete_event(job_id=job_id),
                fail_timeout_event(job_id=job_id),
                save_extraction_log_event(job_id=job_id),
            ):
                operation = event["op"]
                with self.subTest(case_name=name, operation=operation):
                    is_result_operation = operation in ("complete", "fail")
                    self.assert_bad_request(
                        event, [ignored_entry(operation, "bad_request", job_id)] if is_result_operation else None
                    )

    def test_reject_other_malformed_write_requests(self):
        """補充的格式錯誤寫入請求（任務 ID、網址、parser、認領代號、logs 的型別與內容不對）一律回 bad_request，不拋出例外，也不印紀錄"""
        for case_name, event in EXTRA_UNRECOGNIZED_EVENTS:
            with self.subTest(case_name=case_name):
                self.assert_bad_request(event)

    def test_reject_other_malformed_result_requests(self):
        """補充的格式錯誤 complete 與 fail 請求一律回 bad_request，不拋出例外，不碰 S3 與 Lambda，
        各印一行 reason 為 bad_request 的 job_result_ignored；job_id 不是字串時，那一行沒有 job_id 欄位，空字串則帶 ""
        """
        for case_name, event, logged in EXTRA_RESULT_UNRECOGNIZED_EVENTS:
            with self.subTest(case_name=case_name):
                self.assert_bad_request(event, logged)


class MissingJobAfterReadTest(WriteOperationTestCase):
    """讀取之後、寫入之前任務文件被刪除：和條件衝突一樣重新判斷，得到和任務從來不存在時相同的結果"""

    def arrange_deletion_before_the_write(self, stored_job: dict, now: int) -> Backend:
        """保存一個任務並固定時間；第一次條件寫入送出之前刪除任務文件，所以那次寫入得到 NoSuchKey

        Args:
            stored_job: 事先保存的任務文件
            now: 現在時間（UTC 秒）
        """
        backend, _ = self.arrange(stored_job, now)
        deleted: list[bool] = []

        def delete_the_job(fake_s3, operation, key, params, call_number):
            """只在第一次帶 IfMatch 的寫入之前刪除任務文件"""
            if operation == "put_object" and "IfMatch" in params and not deleted:
                deleted.append(True)
                fake_s3.delete(key)

        backend.s3.before_operation = delete_the_job
        return backend

    def assert_the_first_write_met_a_deleted_job(self, backend: Backend) -> None:
        """確認第一次寫入真的帶著讀到的 ETag，也就是這次測試走到了「讀取之後才被刪除」這條路"""
        self.assertIn("IfMatch", backend.s3.calls_to("put_object", job_key(AI_JOB_ID))[0].params)

    # spectra-scenario: backend-job-service / 寫入時任務文件已被刪除
    # spectra-scenario: backend-job-service / 寫入時任務文件已被刪除 / 各請求的結果
    def test_claim_reports_not_found(self):
        """認領一個還沒有到期限的任務：回 not_found，和任務從來不存在時相同，任務文件沒有被重新建立"""
        backend = self.arrange_deletion_before_the_write(build_ai_job(), DISPATCH_NOW)

        result = self.call_job_service(claim_event())

        self.assert_error_result(result, error_result("not_found", NOT_FOUND_MESSAGE))
        self.assert_the_first_write_met_a_deleted_job(backend)
        self.assertEqual(backend.s3.keys(), [])

    # spectra-scenario: backend-job-service / 寫入時任務文件已被刪除
    # spectra-scenario: backend-job-service / 寫入時任務文件已被刪除 / 各請求的結果
    def test_status_query_answers_404(self):
        """狀態查詢要收斂已過期限的任務：回 HTTP 404 與任務不存在的訊息，任務文件沒有被重新建立"""
        backend = self.arrange_deletion_before_the_write(build_ai_job(), PAST_DEADLINE)
        event = api_request(
            None,
            path=f"/api/jobs/{AI_JOB_ID}",
            method="GET",
            route_key="GET /api/jobs/{job_id}",
            path_parameters={"job_id": AI_JOB_ID},
        )

        response = self.call_job_service(event)

        self.assertEqual(response["statusCode"], 404)
        self.assertEqual(response_body(response), {"error": NOT_FOUND_MESSAGE})
        self.assert_the_first_write_met_a_deleted_job(backend)
        self.assertEqual(backend.s3.keys(), [])

    # spectra-scenario: backend-job-service / 寫入時任務文件已被刪除
    # spectra-scenario: backend-job-service / 寫入時任務文件已被刪除 / 各請求的結果
    def test_replay_creates_the_job_again(self):
        """重送同一個提交，保存的任務已過期限、沒有受理：重新建立一個處理中的任務，並請呼叫端派送 worker"""
        backend = self.arrange_deletion_before_the_write(build_ai_job(), PAST_DEADLINE)

        result = self.call_job_service(create_event())

        self.assertEqual((result["ok"], result["created"], result["next"]), (True, True, "dispatch"))
        self.assert_the_first_write_met_a_deleted_job(backend)
        self.assertEqual(
            backend.s3.read_json(job_key(AI_JOB_ID)),
            build_ai_job(created_at=PAST_DEADLINE, expires_at=PAST_DEADLINE + 480),
        )

    # spectra-scenario: backend-job-service / 儲存桶不存在時照舊以錯誤結束
    def test_a_missing_bucket_is_still_an_error(self):
        """寫入認領時 S3 回 NoSuchBucket：代表設定有問題，不當成任務不存在，這次呼叫以那個錯誤結束，也不重試"""
        backend, _ = self.arrange(build_ai_job(), DISPATCH_NOW)
        backend.s3.fail("put_object", job_key(AI_JOB_ID), "NoSuchBucket", 404)

        with self.assertRaises(ClientError) as raised:
            self.call_job_service(claim_event())

        self.assertEqual(raised.exception.response["Error"]["Code"], "NoSuchBucket")
        self.assertEqual(len(backend.s3.calls_to("put_object", job_key(AI_JOB_ID))), 1)


class UnexpectedErrorTest(WriteOperationTestCase):
    """規則以外的錯誤（例如 S3 的 AccessDenied）不攔截，原樣往外拋，讓這次呼叫以函式錯誤結束"""

    def test_do_not_catch_unexpected_errors(self):
        """讀取、建立的條件寫入、收斂的條件寫入、確認與拒絕派送、認領與寫回結果的條件寫入遇到 AccessDenied：
        都往外拋，保存的內容不變，而且不印 job_result_ignored；
        只有 complete 與 fail 在例外往外拋之前印剛好一行 job_result_failed（error_type 是 ClientError），其他操作不印
        """
        # (名稱, 事件, 會失敗的 S3 方法, 事先保存的任務, 現在時間)
        rows = (
            ("create_read", create_event(), "get_object", None, AI_CREATED_AT),
            ("create_write", create_event(), "put_object", None, AI_CREATED_AT),
            ("create_settle_write", create_event(), "put_object", build_ai_job(), PAST_DEADLINE),
            ("confirm_dispatch_read", dispatch_event("confirm_dispatch"), "get_object", None, DISPATCH_NOW),
            ("confirm_dispatch_write", dispatch_event("confirm_dispatch"), "put_object", build_ai_job(), DISPATCH_NOW),
            ("reject_dispatch_read", dispatch_event("reject_dispatch"), "get_object", None, DISPATCH_NOW),
            ("reject_dispatch_write", dispatch_event("reject_dispatch"), "put_object", build_ai_job(), DISPATCH_NOW),
            ("claim_read", claim_event(), "get_object", None, DISPATCH_NOW),
            ("claim_write", claim_event(), "put_object", build_ai_job(), DISPATCH_NOW),
            ("claim_expiry_write", claim_event(), "put_object", build_ai_job(), PAST_DEADLINE),
            ("complete_read", complete_event(), "get_object", None, RESULT_NOW),
            ("complete_write", complete_event(), "put_object", CLAIMED_BY_A, RESULT_NOW),
            ("complete_expiry_write", complete_event(), "put_object", CLAIMED_BY_A, PAST_DEADLINE),
            ("fail_read", fail_timeout_event(), "get_object", None, RESULT_NOW),
            ("fail_write", fail_result_event(failed_parse_result()), "put_object", CLAIMED_BY_A, RESULT_NOW),
            ("fail_expiry_write", fail_timeout_event(), "put_object", CLAIMED_BY_A, PAST_DEADLINE),
            (
                "save_extraction_log_read",
                save_extraction_log_event(job_id=AI_JOB_ID),
                "get_object",
                CLAIMED_BY_A,
                RESULT_NOW,
            ),
        )
        for name, event, failing_operation, stored_job, now in rows:
            with self.subTest(case_name=name):
                backend, etag = self.arrange(stored_job, now)
                backend.s3.fail(failing_operation, job_key(AI_JOB_ID), "AccessDenied", 403)
                output = io.StringIO()

                with contextlib.redirect_stdout(output), self.assertRaises(ClientError) as raised:
                    job_service_app.lambda_handler(event, self.context)

                self.assertEqual(raised.exception.response["Error"]["Code"], "AccessDenied")
                if stored_job is None:
                    self.assertEqual(backend.s3.keys(), [], "原本沒有任務，也不該留下任何物件")
                else:
                    self.assertEqual(backend.s3.read_json(job_key(AI_JOB_ID)), stored_job)
                    self.assertEqual(backend.s3.objects[job_key(AI_JOB_ID)].etag, etag)
                is_result_operation = event["op"] in ("complete", "fail")
                expected_failed = [failed_entry(event["op"], "ClientError")] if is_result_operation else []
                self.assertEqual(failed_entries(output.getvalue()), expected_failed)
                self.assertEqual(ignored_entries(output.getvalue()), [])
                self.assert_no_lambda_calls(backend)


if __name__ == "__main__":
    unittest.main()
