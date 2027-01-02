"""Python 圖片打包流程測試：只經由打包服務的 Lambda 入口驗證 spec backend-image-packaging。

打包請求（POST /api/packages）與狀態查詢（GET /api/packages/{package_id}）以 API Gateway 事件的形式，
直接交給打包服務的入口（Backend.handle_event_at(Entry.PACKAGER, ...)），不經照片函式；
背景 worker 也由打包服務的入口執行。

涵蓋五段流程：
- 打包請求：新打包先寫入打包文件與快取索引，再派送 package worker，並回 HTTP 202
- 快取查詢：已完成且 ZIP 還在的打包直接回 HTTP 200，其餘狀況都當成沒有快取，改建立新打包
- 請求檢查：缺少 job_id、任務不存在、任務尚未完成或已失敗、indices 格式錯誤、請求內容格式錯誤的請求，
  不會建立任何打包
- 狀態查詢：回報處理中、已完成、已失敗、不存在與缺少 package_id 五種情況，讀打包文件失敗時以例外結束
- 打包 worker：只從核准的圖片主機下載圖片（逐跳檢查轉址）、組成 ZIP、先上傳 ZIP 再標成 completed，
  失敗時記下原因（非預期的失敗只留固定訊息與錯誤代碼，不放例外原文），並把執行 log 存在 packages/ 底下

S3、Lambda 與圖片下載都是記憶體替身，不會連到真正的 AWS，也不會連到 Naver。
"""

import contextlib
import errno
import io
import json
import os
import shutil
import stat
import tempfile
import unittest
import uuid
import zipfile
from collections import Counter
from collections.abc import Callable
from dataclasses import dataclass
from typing import Any
from unittest import mock
from urllib.parse import urlsplit

from botocore.exceptions import ClientError, EndpointConnectionError
from flow_fakes import (
    LAMBDA_REQUEST_ID,
    S3Call,
    api_request,
    event_json_lines,
    expected_bucket_name,
    freeze_time,
    response_body,
    s3_client_error,
    stored_claim_token,
)
from flow_wiring import (
    PACKAGER_FUNCTION_ARN,
    Backend,
    Entry,
    assert_photo_function_not_called,
    install_backend_fakes,
)

# 事先保存的一般任務 ID（spec 範例使用 abc）
JOB_ID = "abc"
# 不存在的任務 ID：S3 裡沒有這個任務的文件
MISSING_JOB_ID = "missing-job"
# 不存在的打包 ID：S3 裡沒有這個打包的文件
MISSING_PACKAGE_ID = "missing-package"
# 事先直接放進 S3 的打包 ID，用來表示「S3 裡已經有其他打包」
STORED_PACKAGE_ID = "stored-package"
# 上面那個打包的快取鍵，格式與後端產生的相同（16 個小寫十六進位字元）
STORED_CACHE_KEY = "0123456789abcdef"
# 事先保存的任務所屬的部落格文章網址
BLOG_URL = "https://blog.naver.com/user/1"
# 事先保存的任務建立的時間（UTC 秒）
# 比送出時間早 100 秒的一個固定值：處理中的任務是否逾期只看 expires_at（見下面的 REGULAR_JOB_EXPIRES_AT），不看建立時間，所以這個值只是任務文件上的欄位
JOB_CREATED_AT = 1_699_999_900
# 一般任務的期限：建立時間加 480 秒（8 分鐘），晚於測試的固定時鐘（SUBMIT_TIME、WORKER_TIME），處理中的任務不會被判定逾期
REGULAR_JOB_EXPIRES_AT = JOB_CREATED_AT + 480
# 送出請求時固定的時間（UTC 秒），打包文件的 created_at 應該等於它
SUBMIT_TIME = 1_700_000_000
# 已完成任務保存的三個圖片網址
IMAGE_URLS = [
    "https://postfiles.pstatic.net/blog/1.jpg?type=w3840",
    "https://postfiles.pstatic.net/blog/2.jpg?type=w3840",
    "https://postfiles.pstatic.net/blog/3.jpg?type=w3840",
]
# 已完成任務保存的擷取結果
COMPLETED_JOB_RESULT = {
    "total_images": 3,
    "successful_downloads": 3,
    "failure_downloads": 0,
    "image_urls": IMAGE_URLS,
    "errors": [],
    "elapsed_time": 0.5,
}
# 已完成打包保存的檔案數
COMPLETED_FILE_COUNT = 2
# 已完成打包保存的 ZIP 大小（位元組）
COMPLETED_FILE_SIZE = 1234
# 打包文件裡舊的下載網址：後端每次都要重新簽發網址，所以回應裡的網址不能等於它
STALE_DOWNLOAD_URL = "https://stale.example/old-download"
# 已完成打包保存的結果
COMPLETED_PACKAGE_RESULT = {
    "file_count": COMPLETED_FILE_COUNT,
    "file_size": COMPLETED_FILE_SIZE,
    "download_url": STALE_DOWNLOAD_URL,
}
# 沒有保存檔案數與 ZIP 大小的已完成打包結果
COUNTLESS_PACKAGE_RESULT = {"download_url": STALE_DOWNLOAD_URL}
# 放進 S3 當作 ZIP 的內容；入口只檢查 ZIP 存不存在，所以內容隨意
ZIP_BYTES = b"zip"
# 失敗的打包保存的錯誤訊息
PACKAGE_FAILURE_MESSAGE = "所有圖片下載失敗"
# 結果沒有 error 欄位的失敗打包，狀態查詢回的預設錯誤訊息
DEFAULT_FAILURE_MESSAGE = "打包失敗"
# 預先簽名下載網址的有效秒數
DOWNLOAD_URL_SECONDS = 3600
# indices 格式錯誤時回給使用者的錯誤訊息
INVALID_INDICES_MESSAGE = "照片選擇格式錯誤，請重新選擇照片後再試一次。"
# 打包 worker 執行時固定的時間（UTC 秒），打包文件的 updated_at 應該等於它，並且和 created_at 不同
WORKER_TIME = 1_700_000_100
# 打包文件的期限（UTC 秒）：送出請求的時間加 180 秒（逐字寫出，不從後端的常數取得）；
# 比 WORKER_TIME 晚，所以事先放進 S3 的種子打包文件在 worker 執行時還沒到期限
PACKAGE_EXPIRES_AT = SUBMIT_TIME + 180
# 直接送 worker 事件的測試所使用的打包 ID：事先在 S3 放好它的 processing 打包文件
WORKER_PACKAGE_ID = "worker-package"
# 打包文件已經不存在的打包 ID：直接送 worker 事件時，S3 沒有這個打包的文件
GONE_PACKAGE_ID = "gone-package"
# 讀取打包文件時 S3 回 AccessDenied 的打包 ID：狀態查詢要以函式錯誤結束，不能當成不存在
UNREADABLE_PACKAGE_ID = "unreadable-package"
# 打包 worker 測試用的三個圖片網址，檔名明確
PACKAGE_IMAGE_URLS = [
    "https://postfiles.pstatic.net/blog/a.jpg?type=w3840",
    "https://postfiles.pstatic.net/blog/b.jpg?type=w3840",
    "https://postfiles.pstatic.net/blog/c.jpg?type=w3840",
]
# 上面三個網址各自回傳的圖片內容，彼此不同
PACKAGE_IMAGE_CONTENTS = [b"image-a", b"image-b", b"image-c"]
# 上面三張圖片在 ZIP 裡應該有的檔名
PACKAGE_ENTRY_NAMES = ["a.jpg", "b.jpg", "c.jpg"]
# 原始任務不存在或沒有保存結果時，打包失敗保存的錯誤訊息
JOB_UNAVAILABLE_ERROR = "原始任務不存在或無結果"
# 套用 indices 之後沒有任何圖片可打包時，打包失敗保存的錯誤訊息
NO_IMAGES_ERROR = "沒有可打包的圖片"
# 所有圖片都下載失敗時，打包失敗保存的錯誤訊息
ALL_DOWNLOADS_FAILED_ERROR = "所有圖片下載失敗"
# 一般任務還在處理中時，打包請求回的拒絕訊息，也是打包 worker 保存的錯誤訊息
REGULAR_PROCESSING_MESSAGE = "照片擷取尚未完成，請稍後再試。"
# 一般任務已經失敗時，打包請求回的拒絕訊息，也是打包 worker 保存的錯誤訊息
REGULAR_FAILED_MESSAGE = "照片擷取已失敗，無法打包，請重新提交文章。"
# 圖片網址或轉址目的地被核准主機檢查擋下時，寫進標準輸出與打包 log 的事件名稱
BLOCKED_EVENT = "image_host_blocked"
# 呼叫任務服務時印出的紀錄的事件名稱（jobs/client.py，每次呼叫一行）
JOB_SERVICE_CALL_EVENT = "job_service_call"
# 入口忽略 worker 事件時，寫進標準輸出的那一行紀錄的事件名稱
IGNORED_EVENT = "worker_event_ignored"
# 打包 worker 沒有認領到打包而略過這次執行時，寫進標準輸出的那一行紀錄的事件名稱
SKIPPED_EVENT = "package_worker_skipped"
# 打包 log 存不進 S3 時，worker 印到標準輸出的事件名稱
LOG_NOT_SAVED_EVENT = "package_log_not_saved"
# 打包因非預期的失敗而結束時，worker 印到標準輸出的那一行紀錄的事件名稱
PACKAGE_FAILED_EVENT = "package_failed"
# 打包遇到其他非預期的錯誤（錯誤代碼 1000）時，打包失敗保存的錯誤訊息：固定訊息加上錯誤代碼，不帶例外原文
UNEXPECTED_FAILURE_ERROR = "打包時發生錯誤，請稍後再試。（錯誤代碼：1000）"
# 打包服務的暫存空間不足（錯誤代碼 1001）時，打包失敗保存的錯誤訊息
STORAGE_FULL_FAILURE_ERROR = "打包時發生錯誤，請稍後再試。（錯誤代碼：1001）"
# ZIP 上傳到 S3 失敗（錯誤代碼 1002）時，打包失敗保存的錯誤訊息
UPLOAD_FAILURE_ERROR = "打包時發生錯誤，請稍後再試。（錯誤代碼：1002）"
# 環境變數 IMAGE_HOSTS 缺少，或列出核准清單以外的主機（錯誤代碼 1003）時，打包失敗保存的錯誤訊息；兩種設定錯誤的訊息相同
IMAGE_HOSTS_FAILURE_ERROR = "打包時發生錯誤，請稍後再試。（錯誤代碼：1003）"
# 已失敗的一般任務保存的結果：擷取 worker 出錯時寫入的錯誤資訊
FAILED_JOB_RESULT = {"error": "擷取失敗"}
# 建立打包的路由鍵：打包服務依事件的 routeKey 找到處理函式
PACKAGE_CREATE_ROUTE_KEY = "POST /api/packages"
# 建立打包的請求路徑：放進事件的 rawPath 與 requestContext.http.path，和 API Gateway 送來的事件一致
PACKAGE_CREATE_PATH = "/api/packages"
# 查詢打包狀態的路由鍵：打包識別碼放在路徑參數 package_id
PACKAGE_STATUS_ROUTE_KEY = "GET /api/packages/{package_id}"
# 標記「事件完全沒有 pathParameters 欄位」，和任何一種 pathParameters 的值都分得開
PATH_PARAMETERS_ABSENT = object()
# 請求內容不是合法的 JSON 物件時，打包服務回給使用者的錯誤訊息
MALFORMED_BODY_MESSAGE = "請求內容格式錯誤，請檢查輸入後再試一次。"
# 缺少 job_id（沒帶、不是字串）時，打包服務回給使用者的錯誤訊息
MISSING_JOB_ID_MESSAGE = "缺少 job_id 參數"
# 缺少 package_id（路徑參數沒帶、不是字串、空字串）時，打包服務回給使用者的錯誤訊息
MISSING_PACKAGE_ID_MESSAGE = "缺少 package_id 參數"


def job_results_key(job_id: str) -> str:
    """回傳任務文件在 S3 的位置"""
    return f"jobs/{job_id}/{job_id}_results.json"


def package_state_key(package_id: str) -> str:
    """回傳打包文件在 S3 的位置"""
    return f"packages/{package_id}/{package_id}_results.json"


def package_zip_key(package_id: str) -> str:
    """回傳打包 ZIP 在 S3 的位置"""
    return f"packages/{package_id}/images.zip"


def cache_index_key(cache_key: str) -> str:
    """回傳快取索引在 S3 的位置"""
    return f"packages/cache/{cache_key}.json"


def package_log_key(package_id: str) -> str:
    """回傳打包 worker 執行 log 在 S3 的位置（和打包文件放在同一個 packages/ 資料夾）"""
    return f"packages/{package_id}/{package_id}_logs.json"


def blocked_log_entries(backend: Backend, package_id: str) -> list[dict]:
    """讀出打包 log 裡 image_host_blocked 事件的項目（含 timestamp）"""
    logs = backend.s3.read_json(package_log_key(package_id))["logs"]
    return [entry for entry in logs if entry.get("event") == BLOCKED_EVENT]


def ignored_worker_event_logs(output: str) -> list[dict[str, Any]]:
    """從擷取到的標準輸出文字裡，挑出所有 worker_event_ignored 紀錄，解析成 dict 後依印出的順序回傳"""
    return [json.loads(line) for line in event_json_lines(output, IGNORED_EVENT)]


def package_create_event_from_body(body: dict | None) -> dict:
    """組出建立打包路由的 API Gateway 事件：POST /api/packages，請求內容是 body（None 代表沒有請求內容）"""
    return api_request(body, path=PACKAGE_CREATE_PATH, method="POST", route_key=PACKAGE_CREATE_ROUTE_KEY)


def package_create_event_with_text(text: str) -> dict:
    """組出請求內容是原始文字的建立打包事件：用來送不合法的 JSON 文字，api_request 只會放入合法的 JSON"""
    event = package_create_event_from_body(None)
    event["body"] = text
    return event


def package_create_event(job_id: str, indices: Any = None) -> dict:
    """組出建立打包的事件：請求內容是 job_id；indices 是 None 時不帶這個欄位，代表打包全部照片"""
    body = {"job_id": job_id}
    if indices is not None:
        body["indices"] = indices
    return package_create_event_from_body(body)


def package_status_event(package_id: str) -> dict:
    """組出查詢某個打包狀態的事件：識別碼放在 pathParameters.package_id，路徑與路徑參數一致，沒有請求內容"""
    return api_request(
        None,
        path=f"/api/packages/{package_id}",
        method="GET",
        route_key=PACKAGE_STATUS_ROUTE_KEY,
        path_parameters={"package_id": package_id},
    )


def package_status_event_with_parameters(path_parameters: Any) -> dict:
    """組出查詢打包狀態的事件，pathParameters 照指定的值放入

    Args:
        path_parameters: 事件的 pathParameters，可以是任何形狀；PATH_PARAMETERS_ABSENT 代表事件沒有這個欄位
    """
    event = api_request(None, path="/api/packages/", method="GET", route_key=PACKAGE_STATUS_ROUTE_KEY)
    if path_parameters is not PATH_PARAMETERS_ABSENT:
        event["pathParameters"] = path_parameters
    return event


def request_package(backend: Backend, job_id: str, indices: Any = None) -> dict:
    """把建立打包的事件直接交給打包服務的入口，回傳入口的回傳值（HTTP 回應）"""
    return backend.handle_event_at(Entry.PACKAGER, package_create_event(job_id, indices))


def request_package_status(backend: Backend, package_id: str) -> dict:
    """把查詢打包狀態的事件直接交給打包服務的入口，回傳入口的回傳值（HTTP 回應）"""
    return backend.handle_event_at(Entry.PACKAGER, package_status_event(package_id))


def worker_payload(package_id: str, indices: list[int] | None, job_id: str = JOB_ID) -> dict:
    """組出 package worker 的 Lambda 事件：新打包請求派送時的 payload，也是直接送 worker 事件時的內容"""
    return {
        "_async_worker": True,
        "_worker_type": "package",
        "package_id": package_id,
        "job_id": job_id,
        "indices": indices,
    }


def completed_package_body(
    package_id: str,
    download_url: str,
    file_count: int = COMPLETED_FILE_COUNT,
    file_size: int = COMPLETED_FILE_SIZE,
) -> dict:
    """組出已完成打包的回應 body（快取命中與狀態查詢的回應格式相同）"""
    return {
        "package_id": package_id,
        "status": "completed",
        "download_url": download_url,
        "file_count": file_count,
        "file_size": file_size,
    }


def build_job_result(image_urls: list[str]) -> dict:
    """組出已完成任務保存的擷取結果，圖片網址就是 image_urls"""
    return {
        "total_images": len(image_urls),
        "successful_downloads": len(image_urls),
        "failure_downloads": 0,
        "image_urls": image_urls,
        "errors": [],
        "elapsed_time": 0.5,
    }


def build_job_document(
    job_id: str,
    status: str = "completed",
    result: dict | None = COMPLETED_JOB_RESULT,
) -> dict:
    """組出事先放進 S3 的一般任務文件（帶 parser 與期限）；沒指定時是已完成、帶三個圖片網址的任務"""
    return {
        "job_id": job_id,
        "status": status,
        "blog_url": BLOG_URL,
        "result": result,
        "created_at": JOB_CREATED_AT,
        "parser": "regular",
        "expires_at": REGULAR_JOB_EXPIRES_AT,
    }


def build_package_document(
    package_id: str,
    job_id: str,
    indices: list[int] | None,
    cache_key: str,
    status: str = "processing",
    result: dict | None = None,
) -> dict:
    """組出打包文件：預設是剛建立、還在處理中的樣子，created_at 是固定的送出時間，expires_at 是它加 180 秒"""
    return {
        "package_id": package_id,
        "status": status,
        "job_id": job_id,
        "indices": indices,
        "cache_key": cache_key,
        "result": result,
        "created_at": SUBMIT_TIME,
        "expires_at": PACKAGE_EXPIRES_AT,
    }


def build_finished_package_document(
    package_id: str,
    job_id: str,
    indices: list[int] | None,
    cache_key: str,
    status: str,
    result: dict,
    claim_token: str,
) -> dict:
    """組出 worker 處理完之後的打包文件：和剛建立時相比，多了 worker 執行時的 updated_at 與三個認領欄位

    Args:
        package_id: 打包 ID
        job_id: 打包所屬的任務 ID
        indices: 要打包的照片位置，None 代表全部
        cache_key: 打包文件記的快取鍵
        status: worker 結束時打包文件的狀態
        result: worker 結束時打包文件的結果
        claim_token: 這次執行的認領代號；每次執行都是新產生的 UUID，所以由呼叫端從保存的打包文件取出（見 flow_fakes.stored_claim_token）
    """
    document = build_package_document(package_id, job_id, indices, cache_key, status, result)
    document["updated_at"] = WORKER_TIME
    document["worker_claimed_at"] = WORKER_TIME
    document["worker_claim_token"] = claim_token
    document["worker_request_id"] = LAMBDA_REQUEST_ID
    return document


def seed_completed_job(backend: Backend, job_id: str = JOB_ID):
    """事先在 S3 放入一個已完成的一般任務"""
    backend.s3.seed_json(job_results_key(job_id), build_job_document(job_id))


def seed_job(backend: Backend, job_id: str, status: str, result: dict | None):
    """事先在 S3 放入一個指定狀態與結果的一般任務"""
    backend.s3.seed_json(job_results_key(job_id), build_job_document(job_id, status, result))


def seed_job_with_images(backend: Backend, image_urls: list[str], job_id: str = JOB_ID):
    """事先在 S3 放入一個已完成的一般任務，它保存的圖片網址就是 image_urls"""
    seed_job(backend, job_id, "completed", build_job_result(image_urls))


def serve_images(backend: Backend, image_urls: list[str], contents: list[bytes]):
    """安排圖片下載替身：每個網址回傳對應的內容，沒有列出的網址一律回 404"""
    for image_url, content in zip(image_urls, contents, strict=True):
        backend.images.serve(image_url, content)


def read_zip_entries(backend: Backend, package_id: str) -> list[tuple[str, bytes]]:
    """讀出 S3 上打包 ZIP 的內容：依 ZIP 內的順序列出（檔名, 檔案位元組）"""
    with zipfile.ZipFile(io.BytesIO(backend.s3.read_bytes(package_zip_key(package_id)))) as archive:
        return [(name, archive.read(name)) for name in archive.namelist()]


def store_package_state(backend: Backend, package_id: str, status: str, result: dict | None):
    """把已存在的打包文件改成指定的狀態與結果，其他欄位保持原樣"""
    key = package_state_key(package_id)
    document = backend.s3.read_json(key)
    document["status"] = status
    document["result"] = result
    backend.s3.seed_json(key, document)


def complete_package(backend: Backend, package_id: str, result: dict):
    """把打包文件改成 completed 並放入 ZIP，模擬 worker 完成打包後的 S3 狀態"""
    store_package_state(backend, package_id, "completed", result)
    backend.s3.seed_bytes(package_zip_key(package_id), ZIP_BYTES)


def stored_json_documents(backend: Backend) -> dict[str, Any]:
    """讀出 S3 目前所有 JSON 文件（key 對應內容），用來比較某個請求前後有沒有改動任何文件"""
    return {key: backend.s3.read_json(key) for key in backend.s3.keys() if key.endswith(".json")}


def calls_since(backend: Backend, start: int, operation: str) -> list[S3Call]:
    """列出第 start 次之後（含）的 S3 呼叫裡，屬於指定方法的那幾次，用來只看某一個請求造成的呼叫"""
    return [call for call in backend.s3.calls[start:] if call.operation == operation]


def delete_cache_index(backend: Backend, package_id: str, cache_key: str):
    """範例表第 1 列：快取索引不存在（NoSuchKey）"""
    backend.s3.delete(cache_index_key(cache_key))


def deny_cache_index_read(backend: Backend, package_id: str, cache_key: str):
    """範例表第 2 列：讀取快取索引失敗，得到 AccessDenied"""
    backend.s3.fail("get_object", cache_index_key(cache_key), "AccessDenied", 403)


def delete_package_state(backend: Backend, package_id: str, cache_key: str):
    """範例表第 3 列：快取索引存在，但它指向的打包文件不存在（NoSuchKey）"""
    backend.s3.delete(package_state_key(package_id))


def keep_package_processing(backend: Backend, package_id: str, cache_key: str):
    """範例表第 4 列：打包文件存在而且還是 processing，什麼都不用改"""


def mark_package_failed(backend: Backend, package_id: str, cache_key: str):
    """範例表第 5 列：打包文件存在，狀態是 failed"""
    store_package_state(backend, package_id, "failed", {"error": PACKAGE_FAILURE_MESSAGE})


def mark_completed_without_zip(backend: Backend, package_id: str, cache_key: str):
    """範例表第 6 列：打包文件是 completed，但 ZIP 已被 lifecycle 規則刪除（檢查 ZIP 得到 404）"""
    store_package_state(backend, package_id, "completed", COMPLETED_PACKAGE_RESULT)
    backend.s3.delete(package_zip_key(package_id))


def mark_completed_with_denied_zip_check(backend: Backend, package_id: str, cache_key: str):
    """範例表第 7 列：打包文件是 completed 而且 ZIP 存在，但檢查 ZIP 時權限被拒（HeadObject 回 403）"""
    complete_package(backend, package_id, COMPLETED_PACKAGE_RESULT)
    # HeadObject 的錯誤回應沒有內容，botocore 只能以狀態碼 "403" 當錯誤碼，不會是 AccessDenied
    backend.s3.fail("head_object", package_zip_key(package_id), "403", 403)


@dataclass(frozen=True)
class NoMatchCase:
    """範例表「cache states without a match」的一列：第一次請求之後怎麼改動 S3，以及再送一次時後端會讀哪些東西"""

    # 子測試名稱
    name: str
    # 準備函式：參數依序是後端、第一次請求建立的 package_id、cache key；負責把 S3 改成這一列描述的狀態
    prepare: Callable[[Backend, str, str], None]
    # 再送一次請求時，後端是否讀了第一次建立的打包文件
    reads_package_state: bool
    # 再送一次請求時，後端是否檢查了 ZIP 存不存在
    checks_zip: bool


# 範例表「cache states without a match」的全部七列
NO_MATCH_CASES = (
    NoMatchCase(
        name="cache_index_missing",
        prepare=delete_cache_index,
        reads_package_state=False,
        checks_zip=False,
    ),
    NoMatchCase(
        name="cache_index_access_denied",
        prepare=deny_cache_index_read,
        reads_package_state=False,
        checks_zip=False,
    ),
    NoMatchCase(
        name="package_state_missing",
        prepare=delete_package_state,
        reads_package_state=True,
        checks_zip=False,
    ),
    NoMatchCase(
        name="package_processing",
        prepare=keep_package_processing,
        reads_package_state=True,
        checks_zip=False,
    ),
    NoMatchCase(
        name="package_failed",
        prepare=mark_package_failed,
        reads_package_state=True,
        checks_zip=False,
    ),
    NoMatchCase(
        name="completed_zip_deleted",
        prepare=mark_completed_without_zip,
        reads_package_state=True,
        checks_zip=True,
    ),
    NoMatchCase(
        name="completed_zip_check_access_denied",
        prepare=mark_completed_with_denied_zip_check,
        reads_package_state=True,
        checks_zip=True,
    ),
)


@dataclass(frozen=True)
class UnpackableJobCase:
    """範例表「failure reasons」的一列：任務文件的狀態與結果、打包請求的 indices，以及打包文件應該保存的錯誤訊息"""

    # 子測試名稱
    name: str
    # 任務文件保存的狀態；None 代表任務文件不存在
    job_status: str | None
    # 任務文件保存的圖片網址；None 代表任務文件的 result 是 null（沒有擷取結果）
    image_urls: list[str] | None
    # 打包請求的 indices
    indices: list[int] | None
    # 打包文件應該保存的錯誤訊息
    error: str


# 範例表「failure reasons」的全部五列，加上最後一列：已失敗的一般任務，即使保存了圖片網址也不能打包，
# 打包文件保存的是失敗用詞的拒絕訊息（規則文字：任務不是 completed 時，保存與打包入口相同的訊息）
UNPACKABLE_JOB_CASES = (
    UnpackableJobCase(
        name="job_document_missing",
        job_status=None,
        image_urls=None,
        indices=None,
        error=JOB_UNAVAILABLE_ERROR,
    ),
    UnpackableJobCase(
        name="regular_processing_without_result",
        job_status="processing",
        image_urls=None,
        indices=None,
        error=REGULAR_PROCESSING_MESSAGE,
    ),
    UnpackableJobCase(
        name="regular_completed_without_result",
        job_status="completed",
        image_urls=None,
        indices=None,
        error=JOB_UNAVAILABLE_ERROR,
    ),
    UnpackableJobCase(
        name="empty_indices",
        job_status="completed",
        image_urls=PACKAGE_IMAGE_URLS[:2],
        indices=[],
        error=NO_IMAGES_ERROR,
    ),
    UnpackableJobCase(
        name="indices_out_of_range",
        job_status="completed",
        image_urls=PACKAGE_IMAGE_URLS[:2],
        indices=[5, -1],
        error=NO_IMAGES_ERROR,
    ),
    UnpackableJobCase(
        name="regular_failed_with_images",
        job_status="failed",
        image_urls=PACKAGE_IMAGE_URLS[:2],
        indices=None,
        error=REGULAR_FAILED_MESSAGE,
    ),
)


@dataclass(frozen=True)
class ZipNameCase:
    """範例表「regular-job ZIP entry names」的一列：圖片網址、它回傳的內容，以及 ZIP 裡應該有的檔名"""

    # 圖片網址
    image_url: str
    # 這個網址回傳的圖片內容
    content: bytes
    # 這張圖片在 ZIP 裡應該有的檔名
    entry_name: str


# 範例表「regular-job ZIP entry names」的全部四列，順序與 spec 相同：
# 同名的兩張照片（第二張加 _2）、沒有副檔名的照片（補 .jpg）、路徑含 %2F 的照片（檔名不安全，改用相簿位置 photo_4.jpg）
ZIP_NAME_CASES = (
    ZipNameCase(
        image_url="https://postfiles.pstatic.net/a/IMG%201234%20(1).jpg?type=w3840",
        content=b"img-1234-from-a",
        entry_name="IMG_1234__1.jpg",
    ),
    ZipNameCase(
        image_url="https://postfiles.pstatic.net/b/IMG%201234%20(1).jpg?type=w3840",
        content=b"img-1234-from-b",
        entry_name="IMG_1234__1_2.jpg",
    ),
    ZipNameCase(
        image_url="https://postfiles.pstatic.net/a/photo?type=w3840&ext=.png",
        content=b"photo-without-extension",
        entry_name="photo.jpg",
    ),
    ZipNameCase(
        image_url="https://postfiles.pstatic.net/a/..%2F..%2Fx.jpg?type=w3840",
        content=b"photo-with-escaped-slashes",
        entry_name="photo_4.jpg",
    ),
)


@dataclass(frozen=True)
class BlockedUrlCase:
    """範例表「Blocked destinations」中一般任務的一列：任務保存的圖片網址就是被擋的網址，沒有轉址"""

    # 子測試名稱
    name: str
    # 被擋的圖片網址
    image_url: str
    # 紀錄裡的 stage 欄位
    stage: str
    # 紀錄裡的 scheme 欄位
    scheme: str
    # 紀錄裡的 host 欄位
    host: str


# 範例表「Blocked destinations」的前兩列（一般任務）：清單以外的主機、核准主機但不是 HTTPS；
# 第三列（AI 任務轉址到清單以外的主機）在 test_ai_image_download.py
BLOCKED_URL_CASES = (
    BlockedUrlCase(
        name="host_outside_approved_list",
        image_url="https://images.example/a.jpg",
        stage="url",
        scheme="https",
        host="images.example",
    ),
    BlockedUrlCase(
        name="plain_http_on_approved_host",
        image_url="http://postfiles.pstatic.net/a.jpg",
        stage="url",
        scheme="http",
        host="postfiles.pstatic.net",
    ),
)


@dataclass(frozen=True)
class SecretUrlCase:
    """被擋的網址帶有帳密、路徑與查詢字串的一種情況：用來確認紀錄只有階段、協定與主機"""

    # 子測試名稱
    name: str
    # 任務保存的圖片網址
    image_url: str
    # 這個網址回應的轉址目的地；None 代表它不轉址（被擋的就是這個網址本身）
    location: str | None
    # 紀錄裡的 stage 欄位
    stage: str


# 兩種被擋的來源：照片網址本身，以及核准主機轉址過去的目的地；兩者都帶帳密、路徑與查詢字串
SECRET_URL_CASES = (
    SecretUrlCase(
        name="url_with_user_information_and_query",
        image_url="https://user:pw@images.example/a.jpg?token=secret",
        location=None,
        stage="url",
    ),
    SecretUrlCase(
        name="redirect_with_user_information_and_query",
        image_url="https://postfiles.pstatic.net/start.jpg",
        location="https://user:pw@images.example/b.jpg?token=secret",
        stage="redirect",
    ),
)
# 上面兩種情況的紀錄都不能出現的內容：帳號、密碼、查詢字串與三個網址的路徑
SECRET_URL_FRAGMENTS = ("user", "pw", "token", "secret", "/a.jpg", "/b.jpg", "/start.jpg")


@dataclass(frozen=True)
class UnparseableUrlCase:
    """任務保存的圖片網址本身格式錯誤（無法解析）的一種情況：只算下載失敗，不寫 image_host_blocked 紀錄"""

    # 子測試名稱
    name: str
    # 格式錯誤的圖片網址
    image_url: str


# 三種格式錯誤的網址：含控制字元、前面多一個空白、連接埠不是數字
UNPARSEABLE_URL_CASES = (
    UnparseableUrlCase(name="control_character", image_url="https://postfiles.pstatic.net/a\x01.jpg"),
    UnparseableUrlCase(name="surrounding_whitespace", image_url=" https://postfiles.pstatic.net/a.jpg"),
    UnparseableUrlCase(name="non_numeric_port", image_url="https://postfiles.pstatic.net:abc/a.jpg"),
)


@dataclass(frozen=True)
class ApprovedHostCase:
    """範例表「Approved image hosts」的一列：一個核准主機的圖片網址，以及它回傳的內容與在 ZIP 內的檔名"""

    # 圖片網址
    image_url: str
    # 這個網址回傳的圖片內容
    content: bytes
    # 這張照片在 ZIP 內應該有的檔名
    entry_name: str


# 範例表「Approved image hosts」的全部三列：三個核准主機各一張照片，沒有轉址
APPROVED_HOST_CASES = (
    ApprovedHostCase(
        image_url="https://postfiles.pstatic.net/a/first.jpg?type=w3840",
        content=b"photo-from-postfiles",
        entry_name="first.jpg",
    ),
    ApprovedHostCase(
        image_url="https://mblogthumb-phinf.pstatic.net/b/second.jpg?type=w3840",
        content=b"photo-from-mblogthumb",
        entry_name="second.jpg",
    ),
    ApprovedHostCase(
        image_url="https://blogfiles.pstatic.net/c/third.gif?type=w3840",
        content=b"photo-from-blogfiles",
        entry_name="third.gif",
    ),
)


@dataclass(frozen=True)
class RedirectCountCase:
    """範例表「Redirect count」的一列：照片轉址幾次才到圖片，以及那張照片是否下載成功"""

    # 子測試名稱
    name: str
    # 圖片之前的轉址次數
    redirects: int
    # 照片是否下載成功
    downloaded: bool


# 範例表「Redirect count」的全部兩列：4 次轉址可以下載，5 次轉址超過上限而下載失敗
REDIRECT_COUNT_CASES = (
    RedirectCountCase(name="four_redirects", redirects=4, downloaded=True),
    RedirectCountCase(name="five_redirects", redirects=5, downloaded=False),
)
# 轉址鏈上輪流使用的核准主機：每一跳都在核准主機之間，確認限制的是次數而不是主機
REDIRECT_CHAIN_HOSTS = ("postfiles.pstatic.net", "mblogthumb-phinf.pstatic.net", "blogfiles.pstatic.net")
# 轉址次數沒超過上限時，圖片最後回傳的內容
REDIRECT_CHAIN_CONTENT = b"photo-after-redirects"


@dataclass(frozen=True)
class UnconfiguredHostsCase:
    """情境「Fail the package when the approved hosts are not configured」的一種設定：環境變數的狀態與預期的錯誤訊息"""

    # 子測試名稱
    name: str
    # 測試時 IMAGE_HOSTS 的值；None 代表這個環境變數不存在
    image_hosts: str | None
    # 打包文件應該保存的錯誤訊息
    error: str


# 情境「Fail the package when the approved hosts are not configured」的兩種設定：
# 缺少環境變數；列出核准清單以外的主機（即使同時列出核准的主機，整份清單仍視為不合法）
UNCONFIGURED_HOSTS_CASES = (
    UnconfiguredHostsCase(name="missing", image_hosts=None, error=IMAGE_HOSTS_FAILURE_ERROR),
    UnconfiguredHostsCase(
        name="host_outside_approved_list",
        image_hosts="postfiles.pstatic.net,images.example",
        error=IMAGE_HOSTS_FAILURE_ERROR,
    ),
)


def raise_on_second_zip_write(error_factory: Callable[[], BaseException]) -> Callable[..., None]:
    """回傳「安裝失敗」的函式：打包 worker 寫入第二張圖片時，zipfile.ZipFile.writestr 拋出 error_factory 組出的例外

    從外面觀察：只替換 zipfile.ZipFile.writestr，不碰打包 worker 內部的程式。第一次寫入照常執行原本的方法，
    所以 ZIP 裡已經有第一張圖片，第二次寫入才失敗，模擬寫到一半暫存空間用完或沒有寫入權限。

    Args:
        error_factory (Callable[[], BaseException]): 每次失敗時組出一個新的例外，不同子測試不共用同一個例外物件

    Returns:
        Callable[..., None]: 安裝失敗的函式，參數依序是後端、package_id、ExitStack；
            替換會放進 ExitStack，離開時自動還原
    """

    def install(backend: Backend, package_id: str, stack: contextlib.ExitStack) -> None:
        """在 stack 裡把 zipfile.ZipFile.writestr 換成「第二次呼叫就拋出例外」的版本"""
        # 替換之前的原本方法：第一次呼叫照常交給它
        real_writestr = zipfile.ZipFile.writestr
        # writestr 到目前為止被呼叫了幾次
        write_count = 0

        def writestr_failing_on_second_call(zip_file, *args, **kwargs):
            """第二次呼叫拋出例外，其他次呼叫照常寫入"""
            nonlocal write_count
            write_count += 1
            if write_count == 2:
                raise error_factory()
            return real_writestr(zip_file, *args, **kwargs)

        stack.enter_context(mock.patch.object(zipfile.ZipFile, "writestr", new=writestr_failing_on_second_call))

    return install


def fail_zip_close(stack: contextlib.ExitStack) -> None:
    """安裝失敗：關閉 ZIP 檔時暫存空間不足（errno 28）；底層的檔案仍然會關閉，不留下沒關閉的檔案

    Args:
        stack: 放進替換的 ExitStack，離開時自動還原
    """
    # 替換之前的原本方法：先照常關閉，再拋出錯誤
    real_close = zipfile.ZipFile.close

    def close_then_fail(zip_file):
        """照常關閉底層檔案之後拋出空間不足；ZipFile 被回收時還會再呼叫一次 close，那時檔案已關閉，不再拋錯"""
        if zip_file.fp is None:
            return
        real_close(zip_file)
        raise OSError(errno.ENOSPC, "No space left on device")

    stack.enter_context(mock.patch.object(zipfile.ZipFile, "close", new=close_then_fail))


def deny_zip_upload(backend: Backend, package_id: str, stack: contextlib.ExitStack) -> None:
    """安裝失敗：這個打包的 ZIP 上傳到 S3 時被拒絕（AccessDenied），假 S3 照 boto3 的做法包成 S3UploadFailedError"""
    backend.s3.fail("upload_file", package_zip_key(package_id), "AccessDenied", 403)


def lose_connection_during_zip_upload(backend: Backend, package_id: str, stack: contextlib.ExitStack) -> None:
    """安裝失敗：這個打包的 ZIP 上傳到 S3 時連不上 S3（EndpointConnectionError）

    真實 boto3 不會把這類 botocore 錯誤包成 S3UploadFailedError，假 S3 也照樣原樣拋出，
    要由 storage.s3.upload_file 自己包成 S3UploadFailedError，才會歸到上傳失敗的代碼。
    """
    backend.s3.fail_with(
        "upload_file",
        package_zip_key(package_id),
        EndpointConnectionError(endpoint_url="https://s3.ap-northeast-1.amazonaws.com"),
    )


def remove_image_hosts_setting(backend: Backend, package_id: str, stack: contextlib.ExitStack) -> None:
    """安裝失敗：環境變數 IMAGE_HOSTS 不存在；環境變數的變動放進 stack，離開時自動還原"""
    stack.enter_context(mock.patch.dict(os.environ))
    os.environ.pop("IMAGE_HOSTS", None)


@dataclass(frozen=True)
class UnexpectedFailureCase:
    """範例表「unexpected failures」的一列：怎麼製造失敗，以及打包文件的錯誤訊息與 package_failed 紀錄應該有的值"""

    # 子測試名稱
    name: str
    # 安裝失敗的函式：參數依序是後端、package_id、ExitStack；放進 ExitStack 的替換在 worker 執行完之後還原
    install_failure: Callable[[Backend, str, contextlib.ExitStack], None]
    # 打包文件應該保存的錯誤訊息
    error: str
    # package_failed 紀錄的 error_type：例外的類別名稱
    error_type: str
    # package_failed 紀錄的 error_code：錯誤代碼的整數值
    error_code: int
    # package_failed 紀錄的 error_meaning：錯誤代碼的意思，逐字寫出表中的文字
    error_meaning: str
    # 例外自己的說明裡的片段：只能出現在打包 log 的 debug 紀錄，不能出現在打包文件的 error 與 package_failed 那一行
    exception_texts: tuple[str, ...]
    # worker 嘗試上傳 ZIP 的次數：只有上傳失敗那一列是 1，其餘列在上傳之前就失敗，是 0
    upload_attempts: int


# 範例表「unexpected failures」的全部五列：寫入第二張圖片時暫存空間不足、ZIP 上傳被拒絕、ZIP 上傳時連線中斷、
# IMAGE_HOSTS 缺少、寫入第二張圖片時沒有權限（errno 13 不是空間不足，歸到其他非預期的錯誤）
UNEXPECTED_FAILURE_CASES = (
    UnexpectedFailureCase(
        name="storage_full_while_writing_zip",
        install_failure=raise_on_second_zip_write(lambda: OSError(errno.ENOSPC, "No space left on device")),
        error=STORAGE_FULL_FAILURE_ERROR,
        error_type="OSError",
        error_code=1001,
        error_meaning="打包服務的暫存空間不足",
        exception_texts=("No space left on device",),
        upload_attempts=0,
    ),
    UnexpectedFailureCase(
        name="zip_upload_denied",
        install_failure=deny_zip_upload,
        error=UPLOAD_FAILURE_ERROR,
        error_type="S3UploadFailedError",
        error_code=1002,
        error_meaning="ZIP 上傳到 S3 失敗",
        # S3UploadFailedError 的說明帶著 S3 的錯誤代碼、上傳的檔案與 key
        exception_texts=("AccessDenied", "Failed to upload", "images.zip"),
        upload_attempts=1,
    ),
    UnexpectedFailureCase(
        name="zip_upload_connection_lost",
        install_failure=lose_connection_during_zip_upload,
        error=UPLOAD_FAILURE_ERROR,
        error_type="S3UploadFailedError",
        error_code=1002,
        error_meaning="ZIP 上傳到 S3 失敗",
        # 包裝後的說明帶著上傳的檔案、key 與連線錯誤本身的說明
        exception_texts=("Could not connect to the endpoint URL", "Failed to upload", "images.zip"),
        upload_attempts=1,
    ),
    UnexpectedFailureCase(
        name="image_hosts_missing",
        install_failure=remove_image_hosts_setting,
        error=IMAGE_HOSTS_FAILURE_ERROR,
        error_type="ImageHostsConfigurationError",
        error_code=1003,
        error_meaning="圖片主機設定（IMAGE_HOSTS）無法使用",
        exception_texts=("IMAGE_HOSTS 未設定",),
        upload_attempts=0,
    ),
    UnexpectedFailureCase(
        name="permission_denied_while_writing_zip",
        install_failure=raise_on_second_zip_write(lambda: PermissionError(errno.EACCES, "Permission denied")),
        error=UNEXPECTED_FAILURE_ERROR,
        error_type="PermissionError",
        error_code=1000,
        error_meaning="其他非預期的錯誤",
        exception_texts=("Permission denied",),
        upload_attempts=0,
    ),
)


class PackagingFlowTestCase(unittest.TestCase):
    """打包流程測試共用的準備與檢查：固定時間、檢查 bucket、送出打包請求、檢查預先簽名網址的呼叫"""

    def setUp(self):
        """固定時間在送出請求的時間，打包文件的 created_at 才有確定的值；需要調整時用 self.clock"""
        self.clock = freeze_time(self, SUBMIT_TIME)

    def assert_single_bucket(self, backend: Backend):
        """檢查所有 S3 呼叫用的都是同一個 bucket，而且就是 S3_BUCKET_NAME 指定的那一個"""
        self.assertEqual(backend.s3.buckets_used(), {expected_bucket_name()})

    def submit_package(self, backend: Backend, indices: list[int] | None = None) -> tuple[str, str]:
        """送出打包請求並確認回 HTTP 202，回傳新打包的 package_id 與 cache key

        cache key 不在測試裡重算，一律從後端寫入的打包文件讀出。
        """
        response = request_package(backend, JOB_ID, indices)
        self.assertEqual(response["statusCode"], 202)
        assert_photo_function_not_called(self, backend)
        package_id = response_body(response)["package_id"]
        cache_key = backend.s3.read_json(package_state_key(package_id))["cache_key"]
        return package_id, cache_key

    def assert_presigned_zip_call(self, call: S3Call, package_id: str):
        """檢查一次預先簽名呼叫：替這個打包的 ZIP 簽發有效 3600 秒的 GET 網址"""
        self.assertEqual(call.params["ClientMethod"], "get_object")
        self.assertEqual(call.params["Bucket"], expected_bucket_name())
        self.assertEqual(call.params["Key"], package_zip_key(package_id))
        self.assertEqual(call.params["ExpiresIn"], DOWNLOAD_URL_SECONDS)

    def assert_no_s3_changes(self, backend: Backend, writes_before: list[str], documents_before: dict[str, Any]):
        """檢查請求沒有寫入任何 S3 物件，也沒有改動任何 JSON 文件"""
        self.assertEqual(backend.s3.written_keys(), writes_before)
        self.assertEqual(stored_json_documents(backend), documents_before)


class PackagingRequestFlowTest(PackagingFlowTestCase):
    """直接打打包服務的 POST /api/packages 與 GET /api/packages/{package_id}，驗證打包請求、快取查詢、請求檢查與打包狀態查詢"""

    def assert_new_package(self, backend: Backend, response: dict, indices: list[int] | None):
        """檢查一次「建立新打包」的全部對外結果

        包含回應、兩份 S3 文件（打包文件與快取索引）、兩份文件都先寫入才派送，以及派送的 Lambda 呼叫。
        """
        self.assertEqual(response["statusCode"], 202)
        body = response_body(response)
        package_id = body["package_id"]
        self.assertEqual(str(uuid.UUID(package_id)), package_id)
        self.assertEqual(body, {"package_id": package_id, "status": "processing"})

        state_key = package_state_key(package_id)
        document = backend.s3.read_json(state_key)
        cache_key = document["cache_key"]
        self.assertRegex(cache_key, r"\A[0-9a-f]{16}\Z")
        self.assertEqual(document, build_package_document(package_id, JOB_ID, indices, cache_key))
        index_key = cache_index_key(cache_key)
        self.assertEqual(backend.s3.read_json(index_key), {"package_id": package_id})
        # S3 裡只有任務文件、打包文件與快取索引，沒有 ZIP
        self.assertEqual(backend.s3.keys(), sorted([job_results_key(JOB_ID), state_key, index_key]))
        self.assertEqual(sorted(backend.s3.written_keys()), sorted([state_key, index_key]))
        writes = backend.s3.calls_to("put_object")
        self.assertEqual(len(writes), 2)
        for write in writes:
            self.assertEqual(write.params["ContentType"], "application/json")

        invocations = backend.lambda_client.invocations
        self.assertEqual(len(invocations), 1)
        invocation = invocations[0]
        # 打包 worker 由打包服務以它自己的 ARN 派送，不是照片函式的 ARN
        self.assertEqual(invocation.function_name, PACKAGER_FUNCTION_ARN)
        self.assertEqual(invocation.invocation_type, "Event")
        self.assertEqual(invocation.payload, worker_payload(package_id, indices))
        # 兩份文件都要先寫入，worker 才被派送
        for write in writes:
            self.assertLess(write.sequence, invocation.sequence)
        # 請求直接交給打包服務的入口：照片函式沒有被呼叫
        assert_photo_function_not_called(self, backend)
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Create a new package job
    # spectra-scenario: backend-image-packaging / Dispatch the package worker from a new package request
    # spectra-scenario: backend-image-packaging / Answer the package routes
    # spectra-scenario: backend-image-packaging / Answer the package routes / Package route responses
    def test_create_package_for_selected_indices(self):
        """已完成的任務選擇照片 [0, 2] 打包：回 HTTP 202，兩份文件先寫入，再派送帶著 indices 的 package worker"""
        backend = install_backend_fakes(self)
        seed_completed_job(backend)

        response = request_package(backend, JOB_ID, [0, 2])

        self.assert_new_package(backend, response, [0, 2])

    # spectra-scenario: backend-image-packaging / Create a new package job
    # spectra-scenario: backend-image-packaging / Dispatch the package worker from a new package request
    def test_create_package_for_all_images(self):
        """沒有帶 indices 代表打包全部照片：打包文件與 worker payload 的 indices 都是 None"""
        backend = install_backend_fakes(self)
        seed_completed_job(backend)

        response = request_package(backend, JOB_ID)

        self.assert_new_package(backend, response, None)

    # spectra-scenario: backend-image-packaging / Ignore a worker event that the entry does not run
    def test_ignore_unknown_worker_type(self):
        """不認得的 worker 類型整個被忽略：回傳 None、不拋錯、不碰 S3、不派送函式，並印出剛好一行紀錄

        _async_worker 的值是什麼都一樣。這個事件交給原函式的入口，所以紀錄的 accepted_types 是 ["photos"]；
        紀錄的整個內容必須等於預期的 dict，多出任何欄位、少一個欄位，或是印了零行、兩行，都會失敗。
        """
        for async_worker in (True, False):
            with self.subTest(async_worker=async_worker):
                backend = install_backend_fakes(self)
                seed_completed_job(backend)
                package_key = package_state_key(STORED_PACKAGE_ID)
                stored_package = build_package_document(STORED_PACKAGE_ID, JOB_ID, [0], STORED_CACHE_KEY)
                backend.s3.seed_json(package_key, stored_package)
                event = {"_async_worker": async_worker, "_worker_type": "thumbnail", "job_id": JOB_ID}
                expected_log = {
                    "event": IGNORED_EVENT,
                    "reason": "not_accepted",
                    "worker_type": "thumbnail",
                    "accepted_types": ["photos"],
                    "job_id": JOB_ID,
                }

                with contextlib.redirect_stdout(io.StringIO()) as output:
                    result = backend.handle_event(event)

                self.assertIsNone(result)
                self.assertEqual(backend.s3.calls, [])
                self.assertEqual(backend.lambda_client.invocations, [])
                self.assertEqual(backend.s3.read_json(package_key), stored_package)
                self.assertEqual(backend.s3.read_json(job_results_key(JOB_ID)), build_job_document(JOB_ID))
                self.assertEqual(ignored_worker_event_logs(output.getvalue()), [expected_log])

    # spectra-scenario: backend-image-packaging / Reuse existing completed package
    # spectra-scenario: backend-image-packaging / Find package by cache key
    # spectra-scenario: backend-image-packaging / Generate pre-signed download URL
    # spectra-scenario: backend-image-packaging / Answer the package routes
    # spectra-scenario: backend-image-packaging / Answer the package routes / Package route responses
    def test_reuse_existing_completed_package(self):
        """相同任務與照片的打包已完成且 ZIP 還在：回 HTTP 200 與每次新簽發的下載網址，不派送 worker"""
        backend = install_backend_fakes(self)
        seed_completed_job(backend)
        package_id, _ = self.submit_package(backend, [0, 2])
        complete_package(backend, package_id, COMPLETED_PACKAGE_RESULT)
        zip_key = package_zip_key(package_id)
        documents_before = stored_json_documents(backend)
        writes_before = backend.s3.written_keys()
        calls_before = len(backend.s3.calls)

        # 第一次命中時把同樣的照片換了順序，仍然要命中同一個打包
        first_response = request_package(backend, JOB_ID, [2, 0])

        self.assertEqual(first_response["statusCode"], 200)
        first_body = response_body(first_response)
        first_url = first_body["download_url"]
        self.assertEqual(first_body, completed_package_body(package_id, first_url))
        self.assertNotEqual(first_url, STALE_DOWNLOAD_URL)
        self.assertIn(zip_key, first_url)
        self.assertEqual([call.key for call in calls_since(backend, calls_before, "head_object")], [zip_key])
        first_signed = calls_since(backend, calls_before, "generate_presigned_url")
        self.assertEqual(len(first_signed), 1)
        self.assert_presigned_zip_call(first_signed[0], package_id)

        second_response = request_package(backend, JOB_ID, [0, 2])

        self.assertEqual(second_response["statusCode"], 200)
        second_body = response_body(second_response)
        second_url = second_body["download_url"]
        self.assertEqual(second_body, completed_package_body(package_id, second_url))
        self.assertNotIn(second_url, (STALE_DOWNLOAD_URL, first_url))
        all_signed = calls_since(backend, calls_before, "generate_presigned_url")
        self.assertEqual(len(all_signed), 2)
        self.assert_presigned_zip_call(all_signed[1], package_id)
        # 命中快取時不派送 worker，也不寫入任何 S3 物件
        self.assertEqual(len(backend.lambda_client.invocations), 1)
        self.assert_no_s3_changes(backend, writes_before, documents_before)
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Reuse existing completed package
    def test_reuse_completed_package_without_counts(self):
        """已完成打包的結果沒有 file_count 與 file_size：快取命中的回應把兩者都填 0"""
        backend = install_backend_fakes(self)
        seed_completed_job(backend)
        package_id, _ = self.submit_package(backend, [0, 2])
        complete_package(backend, package_id, COUNTLESS_PACKAGE_RESULT)

        response = request_package(backend, JOB_ID, [0, 2])

        self.assertEqual(response["statusCode"], 200)
        body = response_body(response)
        self.assertEqual(body, completed_package_body(package_id, body["download_url"], 0, 0))
        self.assertEqual(len(backend.lambda_client.invocations), 1)
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Cache key with all images (no indices)
    def test_reuse_completed_package_for_all_images(self):
        """沒有帶 indices 的請求有自己的快取鍵：命中的是「全部照片」的打包，而不是選了 [0, 2] 的那個"""
        backend = install_backend_fakes(self)
        seed_completed_job(backend)
        selected_id, selected_key = self.submit_package(backend, [0, 2])
        all_id, all_key = self.submit_package(backend)
        self.assertNotEqual(all_key, selected_key)
        self.assertIsNone(backend.s3.read_json(package_state_key(all_id))["indices"])
        self.assertEqual(backend.s3.read_json(cache_index_key(selected_key)), {"package_id": selected_id})
        self.assertEqual(backend.s3.read_json(cache_index_key(all_key)), {"package_id": all_id})
        complete_package(backend, all_id, COMPLETED_PACKAGE_RESULT)

        response = request_package(backend, JOB_ID)

        self.assertEqual(response["statusCode"], 200)
        body = response_body(response)
        self.assertEqual(body, completed_package_body(all_id, body["download_url"]))
        # 只有前面兩次建立打包時派送過 worker，命中時沒有再派送
        self.assertEqual(len(backend.lambda_client.invocations), 2)
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Cache key with all images (no indices)
    def test_cache_key_ignores_indices_order(self):
        """cache key 是 16 個小寫十六進位字元；相同的 indices 換順序得到同一個，不帶 indices 則得到另一個"""
        backend = install_backend_fakes(self)
        seed_completed_job(backend)

        ascending_id, ascending_key = self.submit_package(backend, [0, 2])
        descending_id, descending_key = self.submit_package(backend, [2, 0])
        all_id, all_key = self.submit_package(backend)

        for cache_key in (ascending_key, descending_key, all_key):
            self.assertRegex(cache_key, r"\A[0-9a-f]{16}\Z")
        self.assertEqual(ascending_key, descending_key)
        self.assertNotEqual(all_key, ascending_key)
        # 前一個打包還在處理中，不算快取命中，所以三次都建立了新的打包；indices 保持請求送來的順序
        self.assertEqual(len({ascending_id, descending_id, all_id}), 3)
        self.assertEqual(backend.s3.read_json(package_state_key(ascending_id))["indices"], [0, 2])
        self.assertEqual(backend.s3.read_json(package_state_key(descending_id))["indices"], [2, 0])
        self.assertIsNone(backend.s3.read_json(package_state_key(all_id))["indices"])
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / No package found by cache key
    # spectra-scenario: backend-image-packaging / No package found by cache key / cache states without a match
    # spectra-scenario: backend-image-packaging / No cache match proceeds normally
    # spectra-scenario: backend-image-packaging / Expired cache (ZIP deleted by lifecycle)
    def test_create_new_package_when_cache_has_no_match(self):
        """快取索引、打包文件或 ZIP 任一環節沒有確認到：當成沒有快取，回 HTTP 202 並建立全新的打包"""
        for case in NO_MATCH_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                seed_completed_job(backend)
                first_id, cache_key = self.submit_package(backend, [0, 2])
                case.prepare(backend, first_id, cache_key)
                calls_before = len(backend.s3.calls)

                response = request_package(backend, JOB_ID, [0, 2])

                self.assertEqual(response["statusCode"], 202)
                body = response_body(response)
                package_id = body["package_id"]
                self.assertNotEqual(package_id, first_id)
                self.assertEqual(body, {"package_id": package_id, "status": "processing"})
                # 新的打包文件寫入，快取索引改指向新的打包
                expected_document = build_package_document(package_id, JOB_ID, [0, 2], cache_key)
                self.assertEqual(backend.s3.read_json(package_state_key(package_id)), expected_document)
                self.assertEqual(backend.s3.read_json(cache_index_key(cache_key)), {"package_id": package_id})
                # 沒有命中就不會簽發下載網址
                self.assertEqual(backend.s3.calls_to("generate_presigned_url"), [])

                # 範例表的「Package state」與「ZIP check」欄：沒讀到索引就不讀打包文件，沒讀到 completed 就不檢查 ZIP
                reads = sorted(call.key for call in calls_since(backend, calls_before, "get_object"))
                expected_reads = [job_results_key(JOB_ID), cache_index_key(cache_key)]
                if case.reads_package_state:
                    expected_reads.append(package_state_key(first_id))
                self.assertEqual(reads, sorted(expected_reads))
                zip_checks = [call.key for call in calls_since(backend, calls_before, "head_object")]
                self.assertEqual(zip_checks, [package_zip_key(first_id)] if case.checks_zip else [])

                # 第二次請求只寫入新打包的兩份文件，而且都在派送 worker 之前
                writes = calls_since(backend, calls_before, "put_object")
                self.assertEqual(
                    sorted(write.key for write in writes),
                    sorted([package_state_key(package_id), cache_index_key(cache_key)]),
                )
                invocations = backend.lambda_client.invocations
                self.assertEqual(len(invocations), 2)
                self.assertEqual(invocations[1].function_name, PACKAGER_FUNCTION_ARN)
                self.assertEqual(invocations[1].invocation_type, "Event")
                self.assertEqual(invocations[1].payload, worker_payload(package_id, [0, 2]))
                for write in writes:
                    self.assertEqual(write.params["ContentType"], "application/json")
                    self.assertLess(write.sequence, invocations[1].sequence)
                self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Find package by cache key
    def test_propagate_s3_error_reading_package_state(self):
        """快取索引指向的打包文件讀取時得到 AccessDenied：打包服務以函式錯誤結束（例外原樣往外拋，沒有 HTTP 回應），
        不當成沒有快取，也不再建立新打包"""
        backend = install_backend_fakes(self)
        seed_completed_job(backend)
        first_id, _ = self.submit_package(backend, [0, 2])
        state_key = package_state_key(first_id)
        backend.s3.fail("get_object", state_key, "AccessDenied", 403)
        writes_before = backend.s3.written_keys()

        # 打包服務直接收到請求，S3 的錯誤沒有經過照片函式包裝，拋出來的就是 S3 的 AccessDenied
        with self.assertRaises(ClientError) as raised:
            request_package(backend, JOB_ID, [0, 2])

        self.assertEqual(raised.exception.response["Error"]["Code"], "AccessDenied")
        self.assertEqual(len(backend.s3.calls_to("get_object", state_key)), 1)
        self.assertEqual(backend.s3.written_keys(), writes_before)
        self.assertEqual(len(backend.lambda_client.invocations), 1)
        assert_photo_function_not_called(self, backend)
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Reject indices that are not integers
    # spectra-scenario: backend-image-packaging / Answer the package routes
    # spectra-scenario: backend-image-packaging / Answer the package routes / Package route responses
    def test_reject_indices_that_are_not_integers(self):
        """indices 不是整數陣列時回 HTTP 400：S3 完全沒有被讀取，不建立打包，也不派送 worker"""
        invalid_indices = (
            ("string_element", [0, "2"]),
            ("boolean_element", [True]),
            ("comma_separated_string", "0,2"),
            ("float_element", [0, 2.0]),
            ("bare_integer", 2),
        )
        for case_name, indices in invalid_indices:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                seed_completed_job(backend)

                response = request_package(backend, JOB_ID, indices)

                self.assertEqual(response["statusCode"], 400)
                self.assertEqual(response_body(response), {"error": INVALID_INDICES_MESSAGE})
                self.assertEqual(backend.s3.calls, [])
                self.assertEqual(backend.s3.keys("packages/"), [])
                self.assertEqual(backend.lambda_client.invocations, [])
                assert_photo_function_not_called(self, backend)

    # spectra-scenario: backend-image-packaging / Package request with missing job_id
    def test_reject_package_request_without_job_id(self):
        """沒帶 job_id 的打包請求（請求內容是 {}）回 HTTP 400：不讀取也不寫入 S3，也不派送 worker"""
        backend = install_backend_fakes(self)

        response = backend.handle_event_at(Entry.PACKAGER, package_create_event_from_body({}))

        self.assertEqual(response["statusCode"], 400)
        self.assertEqual(response_body(response), {"error": MISSING_JOB_ID_MESSAGE})
        self.assertEqual(backend.s3.calls, [])
        self.assertEqual(backend.lambda_client.invocations, [])
        assert_photo_function_not_called(self, backend)

    # spectra-scenario: backend-image-packaging / Reject a malformed package request
    # spectra-scenario: backend-image-packaging / Reject a malformed package request / Rejected package requests
    def test_reject_malformed_package_requests(self):
        """範例表的五種不合格請求：都回 HTTP 400 與對應的訊息，不讀寫 S3，也不呼叫任何 Lambda 函式

        前兩列是請求內容的格式不合格（含 NaN 的內容、不是物件的內容），後兩列是 job_id 缺少或不是字串，
        最後一列是狀態查詢的路徑參數 package_id 是空字串。S3 裡事先放了已完成的任務與一份處理中的打包，
        所以任何讀取或寫入都會留在 S3 的呼叫紀錄裡。同步與非同步的 Lambda 呼叫紀錄都必須是空的。
        """
        rejected_requests = (
            (
                "body_contains_nan",
                package_create_event_with_text('{"job_id": "a", "indices": [NaN]}'),
                MALFORMED_BODY_MESSAGE,
            ),
            ("body_is_an_array", package_create_event_with_text("[1, 2]"), MALFORMED_BODY_MESSAGE),
            ("job_id_missing", package_create_event_from_body({"indices": [0]}), MISSING_JOB_ID_MESSAGE),
            ("job_id_is_a_number", package_create_event_from_body({"job_id": 123}), MISSING_JOB_ID_MESSAGE),
            (
                "package_id_is_empty",
                package_status_event_with_parameters({"package_id": ""}),
                MISSING_PACKAGE_ID_MESSAGE,
            ),
        )
        for case_name, event, expected_message in rejected_requests:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                seed_completed_job(backend)
                backend.s3.seed_json(
                    package_state_key(STORED_PACKAGE_ID),
                    build_package_document(STORED_PACKAGE_ID, JOB_ID, [0], STORED_CACHE_KEY),
                )

                response = backend.handle_event_at(Entry.PACKAGER, event)

                self.assertEqual(response["statusCode"], 400)
                self.assertEqual(response_body(response), {"error": expected_message})
                self.assertEqual(backend.s3.calls, [])
                self.assertEqual(backend.lambda_client.sync_invocations, [])
                self.assertEqual(backend.lambda_client.invocations, [])

    # spectra-scenario: backend-image-packaging / Package request with invalid job_id
    # spectra-scenario: backend-image-packaging / Answer the package routes
    # spectra-scenario: backend-image-packaging / Answer the package routes / Package route responses
    def test_reject_package_request_for_unknown_job(self):
        """任務不存在的打包請求回 HTTP 404：不建立打包，也不派送 worker"""
        backend = install_backend_fakes(self)
        self.assertEqual(backend.s3.keys(), [])

        response = request_package(backend, MISSING_JOB_ID)

        self.assertEqual(response["statusCode"], 404)
        self.assertEqual(response_body(response), {"error": "任務不存在"})
        self.assertEqual(len(backend.s3.calls_to("get_object", job_results_key(MISSING_JOB_ID))), 1)
        self.assertEqual(backend.s3.written_keys(), [])
        self.assertEqual(backend.s3.keys(), [])
        self.assertEqual(backend.lambda_client.invocations, [])
        assert_photo_function_not_called(self, backend)
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Reject packaging for an incomplete job
    # spectra-scenario: backend-image-packaging / Reject packaging for an incomplete job / Rejection message by job kind and status
    def test_reject_package_request_for_incomplete_regular_job(self):
        """一般任務處理中或已失敗的打包請求回 HTTP 409 與對應訊息

        即使已有可重用的打包也不回傳，不建立打包，也不派送 worker。
        範例表的另外兩列（AI 任務）由 test_ai_packaging.py 驗證。
        """
        cases = (
            ("processing", "processing", None, REGULAR_PROCESSING_MESSAGE),
            ("failed", "failed", FAILED_JOB_RESULT, REGULAR_FAILED_MESSAGE),
        )
        for case_name, status, result, expected_message in cases:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                # 先讓同一個任務與照片有一個可以重用的已完成打包，再把任務改成還不能打包的狀態；
                # 後端若先查快取，就會回 HTTP 200 帶出這個舊打包，而不是 409
                seed_completed_job(backend)
                package_id, _ = self.submit_package(backend, [0, 2])
                complete_package(backend, package_id, COMPLETED_PACKAGE_RESULT)
                seed_job(backend, JOB_ID, status, result)
                documents_before = stored_json_documents(backend)
                writes_before = backend.s3.written_keys()
                calls_before = len(backend.s3.calls)

                response = request_package(backend, JOB_ID, [0, 2])

                self.assertEqual(response["statusCode"], 409)
                self.assertEqual(response_body(response), {"error": expected_message})
                # 這次請求只讀了任務文件：沒讀快取索引、沒檢查 ZIP，也沒簽發下載網址
                requested_calls = [(call.operation, call.key) for call in backend.s3.calls[calls_before:]]
                self.assertEqual(requested_calls, [("get_object", job_results_key(JOB_ID))])
                # 沒有建立新的打包文件或快取索引，也沒有再派送 worker（只剩一開始建立舊打包時派送的那一次）
                self.assert_no_s3_changes(backend, writes_before, documents_before)
                self.assertEqual(len(backend.lambda_client.invocations), 1)
                assert_photo_function_not_called(self, backend)
                self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Query processing package
    # spectra-scenario: backend-image-packaging / Answer the package routes
    # spectra-scenario: backend-image-packaging / Answer the package routes / Package route responses
    def test_query_processing_package(self):
        """查詢還在處理中的打包：回 HTTP 200，只有 package_id 與 status，查詢本身不寫入 S3"""
        backend = install_backend_fakes(self)
        seed_completed_job(backend)
        package_id, _ = self.submit_package(backend, [0, 2])
        documents_before = stored_json_documents(backend)
        writes_before = backend.s3.written_keys()

        response = request_package_status(backend, package_id)

        self.assertEqual(response["statusCode"], 200)
        self.assertEqual(response_body(response), {"package_id": package_id, "status": "processing"})
        self.assertEqual(backend.s3.calls_to("generate_presigned_url"), [])
        self.assert_no_s3_changes(backend, writes_before, documents_before)
        self.assertEqual(len(backend.lambda_client.invocations), 1)
        assert_photo_function_not_called(self, backend)
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Query completed package
    # spectra-scenario: backend-image-packaging / Answer the package routes
    # spectra-scenario: backend-image-packaging / Answer the package routes / Package route responses
    def test_query_completed_package(self):
        """查詢已完成的打包：回 HTTP 200 與每次新簽發的下載網址、檔案數與大小，查詢本身不寫入 S3"""
        backend = install_backend_fakes(self)
        seed_completed_job(backend)
        package_id, _ = self.submit_package(backend, [0, 2])
        complete_package(backend, package_id, COMPLETED_PACKAGE_RESULT)
        documents_before = stored_json_documents(backend)
        writes_before = backend.s3.written_keys()

        first_response = request_package_status(backend, package_id)
        second_response = request_package_status(backend, package_id)

        self.assertEqual(first_response["statusCode"], 200)
        first_body = response_body(first_response)
        first_url = first_body["download_url"]
        self.assertEqual(first_body, completed_package_body(package_id, first_url))
        self.assertEqual(second_response["statusCode"], 200)
        second_body = response_body(second_response)
        second_url = second_body["download_url"]
        self.assertEqual(second_body, completed_package_body(package_id, second_url))
        self.assertNotIn(first_url, (STALE_DOWNLOAD_URL, second_url))
        self.assertNotEqual(second_url, STALE_DOWNLOAD_URL)
        self.assertIn(package_zip_key(package_id), first_url)
        signed = backend.s3.calls_to("generate_presigned_url")
        self.assertEqual(len(signed), 2)
        for call in signed:
            self.assert_presigned_zip_call(call, package_id)
        self.assert_no_s3_changes(backend, writes_before, documents_before)
        self.assertEqual(len(backend.lambda_client.invocations), 1)
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Query completed package
    def test_query_completed_package_without_counts(self):
        """已完成打包的結果沒有 file_count 與 file_size：狀態查詢的回應把兩者都填 0"""
        backend = install_backend_fakes(self)
        seed_completed_job(backend)
        package_id, _ = self.submit_package(backend, [0, 2])
        complete_package(backend, package_id, COUNTLESS_PACKAGE_RESULT)

        response = request_package_status(backend, package_id)

        self.assertEqual(response["statusCode"], 200)
        body = response_body(response)
        self.assertEqual(body, completed_package_body(package_id, body["download_url"], 0, 0))
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Query failed package
    # spectra-scenario: backend-image-packaging / Answer the package routes
    # spectra-scenario: backend-image-packaging / Answer the package routes / Package route responses
    def test_query_failed_package(self):
        """查詢失敗的打包：回 HTTP 500，帶著保存的錯誤訊息；結果沒有 error 欄位時用預設訊息；查詢本身不寫入 S3"""
        stored_results = (
            ("with_error", {"error": PACKAGE_FAILURE_MESSAGE}, PACKAGE_FAILURE_MESSAGE),
            ("without_error", {}, DEFAULT_FAILURE_MESSAGE),
        )
        for case_name, result, expected_error in stored_results:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                seed_completed_job(backend)
                package_id, _ = self.submit_package(backend, [0, 2])
                store_package_state(backend, package_id, "failed", result)
                documents_before = stored_json_documents(backend)
                writes_before = backend.s3.written_keys()

                response = request_package_status(backend, package_id)

                self.assertEqual(response["statusCode"], 500)
                expected_body = {"package_id": package_id, "status": "failed", "error": expected_error}
                self.assertEqual(response_body(response), expected_body)
                self.assert_no_s3_changes(backend, writes_before, documents_before)
                self.assertEqual(len(backend.lambda_client.invocations), 1)
                assert_photo_function_not_called(self, backend)
                self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Query non-existent package
    # spectra-scenario: backend-image-packaging / Answer the package routes
    # spectra-scenario: backend-image-packaging / Answer the package routes / Package route responses
    def test_query_missing_package(self):
        """S3 沒有這個打包的文件：狀態查詢回 HTTP 404，也不寫入 S3"""
        backend = install_backend_fakes(self)
        self.assertEqual(backend.s3.keys(), [])

        response = request_package_status(backend, MISSING_PACKAGE_ID)

        self.assertEqual(response["statusCode"], 404)
        self.assertEqual(response_body(response), {"error": "打包任務不存在"})
        self.assertEqual(len(backend.s3.calls_to("get_object", package_state_key(MISSING_PACKAGE_ID))), 1)
        self.assertEqual(backend.s3.written_keys(), [])
        self.assertEqual(backend.s3.keys(), [])
        self.assertEqual(backend.lambda_client.invocations, [])
        assert_photo_function_not_called(self, backend)
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Query without a package ID
    def test_reject_status_query_without_package_id(self):
        """路徑參數沒有可用的 package_id 時回 HTTP 400：完全不讀取也不寫入 S3，已保存的打包不受影響

        四種情況：事件沒有 pathParameters 欄位、pathParameters 是空物件、package_id 是空字串（spec 的情境）、
        package_id 不是字串。
        """
        cases = (
            ("path_parameters_absent", PATH_PARAMETERS_ABSENT),
            ("path_parameters_empty", {}),
            ("package_id_empty", {"package_id": ""}),
            ("package_id_not_a_string", {"package_id": 123}),
        )
        for case_name, path_parameters in cases:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                seed_completed_job(backend)
                package_key = package_state_key(STORED_PACKAGE_ID)
                stored_package = build_package_document(STORED_PACKAGE_ID, JOB_ID, [0], STORED_CACHE_KEY)
                backend.s3.seed_json(package_key, stored_package)

                response = backend.handle_event_at(
                    Entry.PACKAGER, package_status_event_with_parameters(path_parameters)
                )

                self.assertEqual(response["statusCode"], 400)
                self.assertEqual(response_body(response), {"error": MISSING_PACKAGE_ID_MESSAGE})
                self.assertEqual(backend.s3.calls, [])
                self.assertEqual(backend.s3.read_json(package_key), stored_package)
                self.assertEqual(backend.lambda_client.invocations, [])
                assert_photo_function_not_called(self, backend)

    # spectra-scenario: backend-image-packaging / End the invocation when storage fails
    def test_end_the_status_query_with_an_error_when_storage_fails(self):
        """讀取打包文件時得到 AccessDenied：打包服務以函式錯誤結束（例外原樣往外拋，沒有 HTTP 回應），不當成不存在"""
        backend = install_backend_fakes(self)
        package_key = package_state_key(UNREADABLE_PACKAGE_ID)
        backend.s3.seed_json(package_key, build_package_document(UNREADABLE_PACKAGE_ID, JOB_ID, [0], STORED_CACHE_KEY))
        backend.s3.fail("get_object", package_key, "AccessDenied", 403)

        with self.assertRaises(ClientError) as raised:
            request_package_status(backend, UNREADABLE_PACKAGE_ID)

        self.assertEqual(raised.exception.response["Error"]["Code"], "AccessDenied")
        self.assertEqual(len(backend.s3.calls_to("get_object", package_key)), 1)
        self.assertEqual(backend.s3.written_keys(), [])
        self.assertEqual(backend.lambda_client.invocations, [])
        assert_photo_function_not_called(self, backend)


class PackageWorkerFlowTest(PackagingFlowTestCase):
    """經由 Lambda 入口驗證打包 worker：下載圖片、組成 ZIP、上傳，再更新打包文件並保存執行 log"""

    def assert_json_writes(self, backend: Backend):
        """檢查到目前為止寫入的每一份 JSON 文件，都帶 ContentType: application/json"""
        writes = backend.s3.calls_to("put_object")
        self.assertNotEqual(writes, [])
        for write in writes:
            self.assertEqual(write.params["ContentType"], "application/json")

    def submit_and_run_worker(self, backend: Backend, indices: list[int] | None = None) -> tuple[str, str]:
        """在送出時間送出打包請求，再把時間調到 worker 時間，執行派送出來的 worker，回傳 package_id 與 cache key"""
        self.clock.set(SUBMIT_TIME)
        package_id, cache_key = self.submit_package(backend, indices)
        self.clock.set(WORKER_TIME)
        executed = backend.run_dispatched_workers()
        self.assertEqual([invocation.payload for invocation in executed], [worker_payload(package_id, indices)])
        return package_id, cache_key

    def submit_and_run_worker_with_output(
        self, backend: Backend, indices: list[int] | None = None
    ) -> tuple[str, str, str]:
        """同 submit_and_run_worker，另外回傳這段期間印到標準輸出的文字：package_id、cache key 與輸出"""
        with contextlib.redirect_stdout(io.StringIO()) as output:
            package_id, cache_key = self.submit_and_run_worker(backend, indices)
        return package_id, cache_key, output.getvalue()

    def assert_single_blocked_log(
        self, backend: Backend, output: str, package_id: str, fields: dict[str, str], parser: str = "regular"
    ):
        """檢查被擋的網址剛好留下一筆紀錄

        標準輸出有一行可以被 json.loads 解析的紀錄，欄位剛好是 event、package_id、job_id、parser 與 fields
        （stage、scheme、host），沒有其他欄位；打包 log 裡有同一筆，只多一個 timestamp。
        """
        expected = {
            "event": BLOCKED_EVENT,
            "package_id": package_id,
            "job_id": JOB_ID,
            "parser": parser,
            **fields,
        }
        lines = event_json_lines(output, BLOCKED_EVENT)
        self.assertEqual(len(lines), 1)
        self.assertEqual(json.loads(lines[0]), expected)
        entries = blocked_log_entries(backend, package_id)
        self.assertEqual(len(entries), 1)
        entry = dict(entries[0])
        self.assertIsInstance(entry.pop("timestamp"), int | float)
        self.assertEqual(entry, expected)

    def assert_package_completed(
        self,
        backend: Backend,
        package_id: str,
        job_id: str,
        indices: list[int] | None,
        cache_key: str,
        expected_entries: list[tuple[str, bytes]],
    ):
        """檢查打包成功後的全部對外結果

        包含 ZIP 的檔名與內容、打包文件的最終內容（含檔案數、ZIP 大小與下載網址）、
        下載網址的簽發方式，以及「ZIP 先上傳，打包文件才標成 completed」的先後順序。
        """
        state_key = package_state_key(package_id)
        zip_key = package_zip_key(package_id)
        self.assertEqual(read_zip_entries(backend, package_id), expected_entries)

        signed = backend.s3.calls_to("generate_presigned_url")
        self.assertEqual(len(signed), 1)
        self.assert_presigned_zip_call(signed[0], package_id)
        download_url = backend.s3.read_json(state_key)["result"]["download_url"]
        self.assertIn(zip_key, download_url)
        # 打包文件裡保存的，就是這一次簽發的網址
        self.assertTrue(download_url.endswith(f"call={signed[0].sequence}"))
        expected_result = {
            "file_count": len(expected_entries),
            "file_size": len(backend.s3.read_bytes(zip_key)),
            "download_url": download_url,
        }
        expected_document = build_finished_package_document(
            package_id,
            job_id,
            indices,
            cache_key,
            "completed",
            expected_result,
            stored_claim_token(self, backend.s3, package_state_key(package_id)),
        )
        self.assertEqual(backend.s3.read_json(state_key), expected_document)

        uploads = backend.s3.calls_to("upload_file", zip_key)
        self.assertEqual(len(uploads), 1)
        state_writes = backend.s3.calls_to("put_object", state_key)
        completed_writes = [call for call in state_writes if call.json_body()["status"] == "completed"]
        self.assertEqual(len(completed_writes), 1)
        self.assertLess(uploads[0].sequence, completed_writes[0].sequence)
        self.assert_json_writes(backend)
        self.assert_single_bucket(backend)

    def assert_package_failed(
        self,
        backend: Backend,
        package_id: str,
        job_id: str,
        indices: list[int] | None,
        cache_key: str,
        error: str,
        upload_attempts: int = 0,
    ):
        """檢查打包失敗後的全部對外結果：打包文件是 failed 並帶著錯誤訊息，沒有 ZIP，也沒有簽發下載網址

        upload_attempts 是 worker 嘗試上傳 ZIP 的次數，預設 0（上傳之前就失敗）；上傳本身失敗時是 1，
        上傳失敗，S3 裡一樣沒有 ZIP。
        """
        expected_document = build_finished_package_document(
            package_id,
            job_id,
            indices,
            cache_key,
            "failed",
            {"error": error},
            stored_claim_token(self, backend.s3, package_state_key(package_id)),
        )
        self.assertEqual(backend.s3.read_json(package_state_key(package_id)), expected_document)
        self.assertNotIn(package_zip_key(package_id), backend.s3.keys())
        self.assertEqual(len(backend.s3.calls_to("upload_file")), upload_attempts)
        self.assertEqual(backend.s3.calls_to("generate_presigned_url"), [])
        self.assert_json_writes(backend)
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Successful packaging of all images
    # spectra-scenario: backend-image-packaging / Package worker triggered by async invoke
    def test_package_all_images(self):
        """已完成的任務不帶 indices 打包：三張圖片都下載並放進 ZIP，ZIP 上傳之後打包文件才標成 completed"""
        backend = install_backend_fakes(self)
        seed_job_with_images(backend, PACKAGE_IMAGE_URLS)
        serve_images(backend, PACKAGE_IMAGE_URLS, PACKAGE_IMAGE_CONTENTS)

        package_id, cache_key = self.submit_and_run_worker(backend)

        expected_entries = list(zip(PACKAGE_ENTRY_NAMES, PACKAGE_IMAGE_CONTENTS, strict=True))
        self.assertEqual(sorted(backend.images.requested_urls), sorted(PACKAGE_IMAGE_URLS))
        self.assert_package_completed(backend, package_id, JOB_ID, None, cache_key, expected_entries)
        self.assertEqual(backend.s3.read_json(package_state_key(package_id))["result"]["file_count"], 3)

    # spectra-scenario: backend-image-packaging / Store images without compression in album order
    def test_store_images_without_compression_in_album_order(self):
        """三張圖片依相簿順序放進 ZIP，每個項目都是 ZIP_STORED（不壓縮）、解壓權限是 0o644，內容等於伺服器回傳的位元組

        只讀上傳到 S3 的 ZIP 來檢查，不碰打包 worker 內部的程式。
        """
        backend = install_backend_fakes(self)
        seed_job_with_images(backend, PACKAGE_IMAGE_URLS)
        serve_images(backend, PACKAGE_IMAGE_URLS, PACKAGE_IMAGE_CONTENTS)

        package_id, _ = self.submit_and_run_worker(backend)

        with zipfile.ZipFile(io.BytesIO(backend.s3.read_bytes(package_zip_key(package_id)))) as archive:
            entries = archive.infolist()
            self.assertEqual([entry.filename for entry in entries], PACKAGE_ENTRY_NAMES)
            self.assertEqual([entry.compress_type for entry in entries], [zipfile.ZIP_STORED] * len(entries))
            # 項目記下的檔案類型與權限（external_attr 的高 16 位元）是一般檔案、rw-r--r--，和以前圖片存成檔案再打包時相同
            self.assertEqual([entry.external_attr >> 16 for entry in entries], [stat.S_IFREG | 0o644] * len(entries))
            self.assertEqual([archive.read(entry) for entry in entries], PACKAGE_IMAGE_CONTENTS)

    # spectra-scenario: backend-image-packaging / Keep only the ZIP in the temporary directory
    def test_keep_only_the_zip_in_the_temporary_directory(self):
        """10 張圖片（分成兩批下載）：每次寫入 ZIP 之後，打包 worker 的暫存目錄裡都只有 images.zip

        從外面觀察：每次 zipfile.ZipFile.write 與 writestr 執行完之後，列出那個 ZIP 檔所在目錄裡的檔案。
        要看哪個目錄由 ZIP 檔自己的路徑決定，其他程式（例如標準函式庫）也建立暫存目錄時不受影響。
        """
        image_urls = [f"https://postfiles.pstatic.net/blog/photo-{number}.jpg?type=w3840" for number in range(1, 11)]
        image_contents = [f"image-{number}".encode() for number in range(1, 11)]
        expected_entries = [(f"photo-{number}.jpg", image_contents[number - 1]) for number in range(1, 11)]
        backend = install_backend_fakes(self)
        seed_job_with_images(backend, image_urls)
        serve_images(backend, image_urls, image_contents)
        # 測試期間建立的所有暫存目錄路徑
        temporary_directories: list[str] = []
        # 每次寫入 ZIP 之後，ZIP 檔所在的目錄，以及那個目錄裡的檔名（已排序）
        listings_after_each_write: list[tuple[str, list[str]]] = []
        # 替換之前的原本類別：記錄用的子類別要繼承它，才能照常建立與清除暫存目錄
        real_temporary_directory = tempfile.TemporaryDirectory
        real_write = zipfile.ZipFile.write
        real_writestr = zipfile.ZipFile.writestr

        class RecordingTemporaryDirectory(real_temporary_directory):
            """行為和 tempfile.TemporaryDirectory 相同，另外記下建立出來的目錄路徑"""

            def __init__(self, *args, **kwargs):
                super().__init__(*args, **kwargs)
                temporary_directories.append(self.name)

        def observe_after_write(real_method):
            """包住 ZipFile 的寫入方法：先照常寫入，再記下 ZIP 檔所在的目錄與裡面的檔名"""

            def observing_method(zip_file, *args, **kwargs):
                result = real_method(zip_file, *args, **kwargs)
                zip_directory = os.path.dirname(zip_file.filename)
                listings_after_each_write.append((zip_directory, sorted(os.listdir(zip_directory))))
                return result

            return observing_method

        with (
            mock.patch.object(tempfile, "TemporaryDirectory", new=RecordingTemporaryDirectory),
            mock.patch.object(zipfile.ZipFile, "write", new=observe_after_write(real_write)),
            mock.patch.object(zipfile.ZipFile, "writestr", new=observe_after_write(real_writestr)),
        ):
            package_id, cache_key = self.submit_and_run_worker(backend)

        self.assertGreaterEqual(len(listings_after_each_write), len(image_urls))
        # 全部寫進同一個 ZIP，而且它放在用完就刪的暫存目錄裡
        zip_directories = {directory for directory, _ in listings_after_each_write}
        self.assertEqual(len(zip_directories), 1)
        self.assertLessEqual(zip_directories, set(temporary_directories))
        for _, listing in listings_after_each_write:
            self.assertEqual(listing, ["images.zip"])
        self.assert_package_completed(backend, package_id, JOB_ID, None, cache_key, expected_entries)

    # spectra-scenario: backend-image-packaging / Package worker triggered by async invoke
    def test_run_package_worker_from_event(self):
        """直接送 package worker 事件給 processing 的打包：依事件的 job_id 與 indices 只打包第一張與第三張"""
        backend = install_backend_fakes(self)
        seed_job_with_images(backend, PACKAGE_IMAGE_URLS)
        serve_images(backend, PACKAGE_IMAGE_URLS, PACKAGE_IMAGE_CONTENTS)
        stored_package = build_package_document(WORKER_PACKAGE_ID, JOB_ID, [0, 2], STORED_CACHE_KEY)
        backend.s3.seed_json(package_state_key(WORKER_PACKAGE_ID), stored_package)
        self.clock.set(WORKER_TIME)

        result = backend.handle_event(worker_payload(WORKER_PACKAGE_ID, [0, 2]))

        self.assertIsNone(result)
        selected_urls = [PACKAGE_IMAGE_URLS[0], PACKAGE_IMAGE_URLS[2]]
        expected_entries = [("a.jpg", b"image-a"), ("c.jpg", b"image-c")]
        self.assertEqual(sorted(backend.images.requested_urls), sorted(selected_urls))
        self.assert_package_completed(backend, WORKER_PACKAGE_ID, JOB_ID, [0, 2], STORED_CACHE_KEY, expected_entries)

    # spectra-scenario: backend-image-packaging / Partial download failure during packaging
    def test_package_with_partial_download_failure(self):
        """三張圖片裡有一張下載失敗（404）：其餘兩張照樣打包成 ZIP，打包文件是 completed 而且 file_count 為 2"""
        backend = install_backend_fakes(self)
        seed_job_with_images(backend, PACKAGE_IMAGE_URLS)
        available_urls = [PACKAGE_IMAGE_URLS[0], PACKAGE_IMAGE_URLS[2]]
        serve_images(backend, available_urls, [PACKAGE_IMAGE_CONTENTS[0], PACKAGE_IMAGE_CONTENTS[2]])

        package_id, cache_key = self.submit_and_run_worker(backend)

        expected_entries = [("a.jpg", b"image-a"), ("c.jpg", b"image-c")]
        self.assertEqual(sorted(backend.images.requested_urls), sorted(PACKAGE_IMAGE_URLS))
        self.assert_package_completed(backend, package_id, JOB_ID, None, cache_key, expected_entries)
        self.assertEqual(backend.s3.read_json(package_state_key(package_id))["result"]["file_count"], 2)

    # spectra-scenario: backend-image-packaging / Complete failure during packaging
    def test_package_with_complete_download_failure(self):
        """所有圖片都下載失敗：打包文件是 failed 並帶著「所有圖片下載失敗」，沒有 ZIP"""
        backend = install_backend_fakes(self)
        seed_job_with_images(backend, PACKAGE_IMAGE_URLS)

        package_id, cache_key = self.submit_and_run_worker(backend)

        self.assertEqual(sorted(backend.images.requested_urls), sorted(PACKAGE_IMAGE_URLS))
        self.assert_package_failed(backend, package_id, JOB_ID, None, cache_key, ALL_DOWNLOADS_FAILED_ERROR)

    # spectra-scenario: backend-image-packaging / Reject an image URL or redirect outside the approved hosts
    # spectra-scenario: backend-image-packaging / Reject an image URL or redirect outside the approved hosts / Blocked destinations
    def test_regular_job_never_requests_urls_outside_the_approved_hosts(self):
        """範例表前兩列（一般任務）：清單以外的主機與非 HTTPS 的網址都不發出請求，那張照片算下載失敗，並留下一筆紀錄

        同一個任務另放一張可下載的核准照片，所以打包仍完成，檔案數只算成功的那一張。
        紀錄只有 stage、scheme、host 加上打包與任務的欄位，整行不含網址的路徑與查詢字串。
        第三列（AI 任務轉址到清單以外的主機）在 test_ai_image_download.py。
        """
        good_url = PACKAGE_IMAGE_URLS[1]
        good_content = PACKAGE_IMAGE_CONTENTS[1]
        for case in BLOCKED_URL_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                seed_job_with_images(backend, [case.image_url, good_url])
                # 被擋的網址即使有安排內容，也不能被請求到
                backend.images.serve(case.image_url, b"must-not-be-fetched")
                backend.images.serve(good_url, good_content)

                package_id, cache_key, output = self.submit_and_run_worker_with_output(backend)

                self.assertEqual(backend.images.requested_urls, [good_url])
                self.assert_package_completed(backend, package_id, JOB_ID, None, cache_key, [("b.jpg", good_content)])
                self.assertEqual(backend.s3.read_json(package_state_key(package_id))["result"]["file_count"], 1)
                self.assert_single_blocked_log(
                    backend,
                    output,
                    package_id,
                    {"stage": case.stage, "scheme": case.scheme, "host": case.host},
                )
                self.assertNotIn("/a.jpg", event_json_lines(output, BLOCKED_EVENT)[0])

    # spectra-scenario: backend-image-packaging / Reject an image URL or redirect outside the approved hosts
    def test_blocked_log_leaves_out_user_information_path_and_query(self):
        """被擋的網址帶帳密、路徑與查詢字串時，標準輸出與打包 log 的紀錄都只有 stage、scheme、host 這些欄位

        兩種來源都要驗證：照片網址本身被擋（stage 為 url），以及核准主機轉址到被擋的目的地（stage 為 redirect）。
        """
        good_url = PACKAGE_IMAGE_URLS[1]
        good_content = PACKAGE_IMAGE_CONTENTS[1]
        for case in SECRET_URL_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                seed_job_with_images(backend, [case.image_url, good_url])
                if case.location is not None:
                    backend.images.serve(case.image_url, b"", status=302, headers={"Location": case.location})
                backend.images.serve(good_url, good_content)

                package_id, cache_key, output = self.submit_and_run_worker_with_output(backend)

                self.assert_package_completed(backend, package_id, JOB_ID, None, cache_key, [("b.jpg", good_content)])
                self.assert_single_blocked_log(
                    backend,
                    output,
                    package_id,
                    {"stage": case.stage, "scheme": "https", "host": "images.example"},
                )
                printed_line = event_json_lines(output, BLOCKED_EVENT)[0]
                logged_entry = json.dumps(blocked_log_entries(backend, package_id), ensure_ascii=False)
                for fragment in SECRET_URL_FRAGMENTS:
                    self.assertNotIn(fragment, printed_line)
                    self.assertNotIn(fragment, logged_entry)

    # spectra-scenario: backend-image-packaging / Reject an image URL or redirect outside the approved hosts
    def test_blocked_log_is_written_regardless_of_debug_mode(self):
        """沒有設定 DEBUG_MODE 時，被擋的網址照樣印出一行紀錄；設定時也只多出純文字的 debug 輸出，紀錄不變"""
        good_url = PACKAGE_IMAGE_URLS[1]
        blocked_case = BLOCKED_URL_CASES[0]
        for case_name, debug_mode in (("debug_off", None), ("debug_on", "1")):
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                seed_job_with_images(backend, [blocked_case.image_url, good_url])
                backend.images.serve(good_url, PACKAGE_IMAGE_CONTENTS[1])

                with mock.patch.dict(os.environ):
                    if debug_mode is None:
                        os.environ.pop("DEBUG_MODE", None)
                    else:
                        os.environ["DEBUG_MODE"] = debug_mode
                    package_id, _, output = self.submit_and_run_worker_with_output(backend)

                self.assert_single_blocked_log(
                    backend,
                    output,
                    package_id,
                    {"stage": blocked_case.stage, "scheme": blocked_case.scheme, "host": blocked_case.host},
                )
                if debug_mode is None:
                    # 沒有開 debug：標準輸出只有已知的紀錄，沒有 [DEBUG] 前綴的純文字（純文字在這裡會解析失敗）。
                    # 除了被擋的那一行，還有打包請求與 worker 各呼叫任務服務一次時印出的 job_service_call 紀錄
                    event_counts = Counter(json.loads(line)["event"] for line in output.splitlines())
                    self.assertEqual(event_counts, {JOB_SERVICE_CALL_EVENT: 2, BLOCKED_EVENT: 1})
                else:
                    self.assertIn("[DEBUG]", output)

    def test_unparseable_urls_fail_the_download_without_a_blocked_log(self):
        """圖片網址本身格式錯誤（含控制字元、前後有空白、連接埠不是數字）只算下載失敗，不寫 image_host_blocked 紀錄"""
        good_url = PACKAGE_IMAGE_URLS[1]
        good_content = PACKAGE_IMAGE_CONTENTS[1]
        for case in UNPARSEABLE_URL_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                seed_job_with_images(backend, [case.image_url, good_url])
                backend.images.serve(good_url, good_content)

                package_id, cache_key, output = self.submit_and_run_worker_with_output(backend)

                self.assertEqual(backend.images.requested_urls, [good_url])
                self.assert_package_completed(backend, package_id, JOB_ID, None, cache_key, [("b.jpg", good_content)])
                self.assertEqual(event_json_lines(output, BLOCKED_EVENT), [])
                self.assertEqual(blocked_log_entries(backend, package_id), [])

    # spectra-scenario: backend-image-packaging / Download photos from every approved host
    # spectra-scenario: backend-image-packaging / Download photos from every approved host / Approved image hosts
    def test_download_photos_from_every_approved_host(self):
        """三個核准主機的照片都有發出請求，打包完成且 file_count 為 3"""
        backend = install_backend_fakes(self)
        image_urls = [case.image_url for case in APPROVED_HOST_CASES]
        # 情境的前提：IMAGE_HOSTS 列出的正是範例表三個網址的主機
        self.assertEqual(
            set(os.environ["IMAGE_HOSTS"].split(",")),
            {urlsplit(image_url).hostname for image_url in image_urls},
        )
        seed_job_with_images(backend, image_urls)
        for case in APPROVED_HOST_CASES:
            backend.images.serve(case.image_url, case.content)

        package_id, cache_key, output = self.submit_and_run_worker_with_output(backend)

        expected_entries = [(case.entry_name, case.content) for case in APPROVED_HOST_CASES]
        self.assertCountEqual(backend.images.requested_urls, image_urls)
        self.assert_package_completed(backend, package_id, JOB_ID, None, cache_key, expected_entries)
        self.assertEqual(backend.s3.read_json(package_state_key(package_id))["result"]["file_count"], 3)
        # 三個主機都核准，沒有任何網址被擋，標準輸出與打包 log 都沒有 image_host_blocked 紀錄
        self.assertEqual(event_json_lines(output, BLOCKED_EVENT), [])
        self.assertEqual(blocked_log_entries(backend, package_id), [])

    # spectra-scenario: backend-image-packaging / Limit the number of redirects
    # spectra-scenario: backend-image-packaging / Limit the number of redirects / Redirect count
    def test_limit_the_number_of_redirects_for_a_regular_job(self):
        """核准主機之間轉址 4 次可以下載；5 次下載失敗，而且跟隨第 4 次轉址之後不再發出請求"""
        for case in REDIRECT_COUNT_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                # 轉址鏈：第 i 個網址轉址到第 i + 1 個，最後一個網址才回傳圖片；每一跳都在核准主機之間
                chain = [
                    f"https://{REDIRECT_CHAIN_HOSTS[hop % len(REDIRECT_CHAIN_HOSTS)]}/redirect/{hop}.jpg"
                    for hop in range(case.redirects + 1)
                ]
                for hop, hop_url in enumerate(chain[:-1]):
                    backend.images.serve(hop_url, b"", status=302, headers={"Location": chain[hop + 1]})
                backend.images.serve(chain[-1], REDIRECT_CHAIN_CONTENT)
                seed_job_with_images(backend, [chain[0]])

                package_id, cache_key, output = self.submit_and_run_worker_with_output(backend)

                # 轉址次數超過上限只算下載失敗；每一跳都在核准主機之間，所以沒有 image_host_blocked 紀錄
                self.assertEqual(event_json_lines(output, BLOCKED_EVENT), [])
                self.assertEqual(blocked_log_entries(backend, package_id), [])
                if case.downloaded:
                    self.assertEqual(backend.images.requested_urls, chain)
                    self.assert_package_completed(
                        backend,
                        package_id,
                        JOB_ID,
                        None,
                        cache_key,
                        [("0.jpg", REDIRECT_CHAIN_CONTENT)],
                    )
                else:
                    # 原網址加上 4 次轉址的目的地共 5 個請求；第 5 次轉址的目的地從未被請求
                    self.assertEqual(backend.images.requested_urls, chain[:5])
                    self.assertNotIn(chain[5], backend.images.requested_urls)
                    self.assert_package_failed(backend, package_id, JOB_ID, None, cache_key, ALL_DOWNLOADS_FAILED_ERROR)

    # spectra-scenario: backend-image-packaging / Fail the package when the approved hosts are not configured
    def test_fail_package_when_approved_hosts_are_not_configured(self):
        """IMAGE_HOSTS 缺少，或列出核准清單以外的主機：打包失敗並帶著固定訊息加錯誤代碼 1003，沒有建立下載用戶端或請求圖片"""
        for case in UNCONFIGURED_HOSTS_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                seed_job_with_images(backend, PACKAGE_IMAGE_URLS)
                serve_images(backend, PACKAGE_IMAGE_URLS, PACKAGE_IMAGE_CONTENTS)

                with mock.patch.dict(os.environ):
                    if case.image_hosts is None:
                        os.environ.pop("IMAGE_HOSTS", None)
                    else:
                        os.environ["IMAGE_HOSTS"] = case.image_hosts
                    package_id, cache_key = self.submit_and_run_worker(backend)

                self.assertEqual(backend.images.client_options, [])
                self.assertEqual(backend.images.requested_urls, [])
                self.assert_package_failed(backend, package_id, JOB_ID, None, cache_key, case.error)

    def test_regular_job_download_client_does_not_follow_redirects(self):
        """一般任務下載圖片時，用戶端以 follow_redirects=False 建立：轉址一律由後端逐跳檢查，不交給 httpx 自動跟隨"""
        backend = install_backend_fakes(self)
        seed_job_with_images(backend, PACKAGE_IMAGE_URLS)
        serve_images(backend, PACKAGE_IMAGE_URLS, PACKAGE_IMAGE_CONTENTS)

        self.submit_and_run_worker(backend)

        self.assertEqual(len(backend.images.client_options), 1)
        self.assertIs(backend.images.client_options[0]["follow_redirects"], False)

    # spectra-scenario: backend-image-packaging / Report why a job cannot be packaged
    # spectra-scenario: backend-image-packaging / Report why a job cannot be packaged / failure reasons
    def test_report_why_job_cannot_be_packaged(self):
        """任務不存在、不是已完成、沒有結果，或套用 indices 後沒有圖片可打包：
        打包文件是 failed 並帶著對應的錯誤訊息，沒有 ZIP，也不下載圖片
        """
        for case in UNPACKABLE_JOB_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                job_id = MISSING_JOB_ID if case.job_status is None else JOB_ID
                if case.job_status is not None:
                    result = None if case.image_urls is None else build_job_result(case.image_urls)
                    seed_job(backend, JOB_ID, case.job_status, result)
                if case.image_urls is not None:
                    # 圖片都安排好了；沒有被下載，代表 worker 在下載之前就已經判斷不能打包
                    serve_images(backend, case.image_urls, PACKAGE_IMAGE_CONTENTS[: len(case.image_urls)])
                stored_package = build_package_document(WORKER_PACKAGE_ID, job_id, case.indices, STORED_CACHE_KEY)
                backend.s3.seed_json(package_state_key(WORKER_PACKAGE_ID), stored_package)
                self.clock.set(WORKER_TIME)

                backend.handle_event(worker_payload(WORKER_PACKAGE_ID, case.indices, job_id))

                self.assertEqual(backend.images.requested_urls, [])
                self.assert_package_failed(
                    backend,
                    WORKER_PACKAGE_ID,
                    job_id,
                    case.indices,
                    STORED_CACHE_KEY,
                    case.error,
                )

    # spectra-scenario: backend-image-packaging / Name regular-job photos in the ZIP
    # spectra-scenario: backend-image-packaging / Name regular-job photos in the ZIP / regular-job ZIP entry names
    def test_name_regular_job_photos_in_zip(self):
        """一般任務的 ZIP 檔名與 AI 任務共用同一套規則：取解碼後的網址檔名，同名的第二張加 _2，
        沒有副檔名補 .jpg，不安全的檔名改用相簿位置 photo_<位置>.jpg"""
        backend = install_backend_fakes(self)
        seed_job_with_images(backend, [case.image_url for case in ZIP_NAME_CASES])
        for case in ZIP_NAME_CASES:
            backend.images.serve(case.image_url, case.content)

        package_id, cache_key = self.submit_and_run_worker(backend)

        expected_entries = [(case.entry_name, case.content) for case in ZIP_NAME_CASES]
        self.assertEqual(
            [name for name, _ in expected_entries],
            ["IMG_1234__1.jpg", "IMG_1234__1_2.jpg", "photo.jpg", "photo_4.jpg"],
        )
        self.assertEqual(len(backend.images.requested_urls), 4)
        self.assert_package_completed(backend, package_id, JOB_ID, None, cache_key, expected_entries)

    # spectra-scenario: backend-image-packaging / Leave a missing package state uncreated
    def test_leave_missing_package_state_uncreated(self):
        """打包文件已經不存在時，worker 認領不到（package_not_found）：不建立打包文件、不保存打包 log，也不碰任務

        事先放好已完成的任務與可下載的圖片，沒有任何讀取任務或圖片請求，才代表 worker 在認領之後就結束。
        標準輸出剛好一行 package_worker_skipped，欄位剛好是 event、package_id、job_id、reason。
        """
        backend = install_backend_fakes(self)
        seed_job_with_images(backend, PACKAGE_IMAGE_URLS)
        serve_images(backend, PACKAGE_IMAGE_URLS, PACKAGE_IMAGE_CONTENTS)
        self.clock.set(WORKER_TIME)

        with contextlib.redirect_stdout(io.StringIO()) as output:
            result = backend.handle_event(worker_payload(GONE_PACKAGE_ID, None))

        self.assertIsNone(result)
        # 打包文件與打包 log 都沒有被建立，任務的 jobs/ 資料夾底下也沒有這個打包 ID 的任何物件，整個過程沒有任何 S3 寫入
        self.assertNotIn(package_state_key(GONE_PACKAGE_ID), backend.s3.keys())
        self.assertNotIn(package_log_key(GONE_PACKAGE_ID), backend.s3.keys())
        self.assertEqual(backend.s3.keys(f"jobs/{GONE_PACKAGE_ID}/"), [])
        self.assertEqual(backend.s3.written_keys(), [])
        # S3 只讀過這個打包的打包文件，沒有讀任務；任務服務沒有被呼叫，也沒有請求任何圖片
        self.assertEqual([call.key for call in backend.s3.calls_to("get_object")], [package_state_key(GONE_PACKAGE_ID)])
        self.assertEqual(backend.lambda_client.sync_invocations, [])
        self.assertEqual(backend.images.requested_urls, [])
        lines = event_json_lines(output.getvalue(), SKIPPED_EVENT)
        self.assertEqual(len(lines), 1)
        self.assertEqual(
            json.loads(lines[0]),
            {"event": SKIPPED_EVENT, "package_id": GONE_PACKAGE_ID, "job_id": JOB_ID, "reason": "package_not_found"},
        )
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-image-packaging / Store the package log under the package prefix
    # spectra-scenario: backend-image-packaging / Store the package log under the package prefix / completed and failed runs
    def test_store_package_log_under_package_prefix(self):
        """不論打包成功或失敗，worker 都把 log 存在 packages/ 底下，jobs/{package_id}/ 底下沒有任何物件，所有寫入都在 packages/"""
        # 範例表的兩種結果：打包狀態、是否提供圖片下載、要打包哪幾張照片（completed 只打包第一張，也就是 1 張圖）
        outcomes = (
            ("completed", True, [0]),
            ("failed", False, None),
        )
        for case_name, images_available, indices in outcomes:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                seed_job_with_images(backend, PACKAGE_IMAGE_URLS)
                if images_available:
                    serve_images(backend, PACKAGE_IMAGE_URLS, PACKAGE_IMAGE_CONTENTS)

                package_id, cache_key = self.submit_and_run_worker(backend, indices)

                state_key = package_state_key(package_id)
                log_key = package_log_key(package_id)
                stored_state = backend.s3.read_json(state_key)
                self.assertEqual(stored_state["status"], case_name)
                if images_available:
                    self.assertEqual(stored_state["result"]["file_count"], 1)
                else:
                    self.assertEqual(stored_state["result"]["error"], ALL_DOWNLOADS_FAILED_ERROR)
                stored_log = backend.s3.read_json(log_key)
                self.assertEqual(set(stored_log), {"package_id", "logs"})
                self.assertEqual(stored_log["package_id"], package_id)
                self.assertIsInstance(stored_log["logs"], list)
                self.assertGreaterEqual(len(stored_log["logs"]), 1)
                # 打包的東西都放在 packages/，任務的 jobs/ 資料夾底下不會出現這個打包 ID 的任何物件
                self.assertEqual(backend.s3.keys(f"jobs/{package_id}/"), [])
                self.assertEqual(len(backend.s3.calls_to("put_object", log_key)), 1)
                # 這次打包寫入的物件，只有打包文件、快取索引、這份 log，成功時再加上 ZIP
                expected_writes = {state_key, cache_index_key(cache_key), log_key}
                if images_available:
                    expected_writes.add(package_zip_key(package_id))
                else:
                    self.assertNotIn(package_zip_key(package_id), backend.s3.keys())
                self.assertEqual(set(backend.s3.written_keys()), expected_writes)
                self.assert_json_writes(backend)
                self.assert_single_bucket(backend)

    def assert_single_log_not_saved_line(self, output: str, package_id: str) -> None:
        """標準輸出剛好一行 package_log_not_saved，欄位只有 event、package_id 與 error_type

        Args:
            output: 執行 worker 期間印到標準輸出的文字
            package_id: 打包 ID
        """
        lines = event_json_lines(output, LOG_NOT_SAVED_EVENT)
        self.assertEqual(len(lines), 1)
        self.assertEqual(
            json.loads(lines[0]),
            {"event": LOG_NOT_SAVED_EVENT, "package_id": package_id, "error_type": "ClientError"},
        )

    # spectra-scenario: backend-image-packaging / Finish the package worker when the log cannot be stored
    def test_finish_package_worker_when_log_cannot_be_stored(self):
        """打包 log 存不進 S3 時，打包照常完成、worker 不拋出例外，標準輸出留下一行 package_log_not_saved 紀錄"""
        backend = install_backend_fakes(self)
        seed_job_with_images(backend, PACKAGE_IMAGE_URLS)
        serve_images(backend, PACKAGE_IMAGE_URLS, PACKAGE_IMAGE_CONTENTS)

        self.clock.set(SUBMIT_TIME)
        package_id, _cache_key = self.submit_package(backend)
        # 要先知道 package_id 才算得出 log 的位置，所以送出之後才安排「每次寫這個 log 都被 S3 拒絕」
        log_key = package_log_key(package_id)
        backend.s3.fail("put_object", log_key, "AccessDenied", 403)
        self.clock.set(WORKER_TIME)
        # 執行 worker 這段期間印到標準輸出的文字；worker 若拋出例外，這裡會直接讓測試失敗
        with contextlib.redirect_stdout(io.StringIO()) as output:
            executed = backend.run_dispatched_workers()

        self.assertEqual([invocation.payload for invocation in executed], [worker_payload(package_id, None)])
        # 打包本身照常完成：打包文件是 completed，ZIP 已上傳；log 寫入被拒絕，所以沒有存進 S3
        self.assertEqual(backend.s3.read_json(package_state_key(package_id))["status"], "completed")
        self.assertIn(package_zip_key(package_id), backend.s3.keys())
        self.assertNotIn(log_key, backend.s3.keys())
        self.assert_single_log_not_saved_line(output.getvalue(), package_id)

    def test_finish_failed_package_when_log_cannot_be_stored(self):
        """打包失敗（所有圖片都下載不到）而且 log 也存不進 S3：worker 不拋出例外，打包文件留著原本的失敗訊息

        log 存不進去只多印一行 package_log_not_saved，不能蓋掉已經寫好的失敗結果。
        """
        backend = install_backend_fakes(self)
        # 不提供任何圖片：三張都下載失敗
        seed_job_with_images(backend, PACKAGE_IMAGE_URLS)
        self.clock.set(SUBMIT_TIME)
        package_id, _cache_key = self.submit_package(backend)
        log_key = package_log_key(package_id)
        backend.s3.fail("put_object", log_key, "AccessDenied", 403)
        self.clock.set(WORKER_TIME)

        # worker 若拋出例外，這裡會直接讓測試失敗
        with contextlib.redirect_stdout(io.StringIO()) as output:
            executed = backend.run_dispatched_workers()

        self.assertEqual([invocation.payload for invocation in executed], [worker_payload(package_id, None)])
        stored_state = backend.s3.read_json(package_state_key(package_id))
        self.assertEqual(stored_state["status"], "failed")
        self.assertEqual(stored_state["result"]["error"], ALL_DOWNLOADS_FAILED_ERROR)
        self.assertNotIn(log_key, backend.s3.keys())
        self.assert_single_log_not_saved_line(output.getvalue(), package_id)

    def test_raise_the_result_write_error_when_the_log_cannot_be_stored_either(self):
        """打包結果寫不進 S3、log 也存不進去：往外拋的是寫結果的錯誤（SlowDown），不是存 log 的錯誤（AccessDenied）

        認領的寫入要成功，才會走到寫結果那一步，所以只擋內容不是 processing 的打包文件。
        """
        backend = install_backend_fakes(self)
        seed_job_with_images(backend, PACKAGE_IMAGE_URLS)
        serve_images(backend, PACKAGE_IMAGE_URLS, PACKAGE_IMAGE_CONTENTS)
        self.clock.set(SUBMIT_TIME)
        package_id, _cache_key = self.submit_package(backend)
        state_key = package_state_key(package_id)
        log_key = package_log_key(package_id)

        def reject_result_writes(_s3, operation, key, params, _call_number):
            """寫入已結束的打包文件時拋出 SlowDown；認領（仍是 processing）與其他物件照常進行"""
            if operation == "put_object" and key == state_key and json.loads(params["Body"])["status"] != "processing":
                raise s3_client_error("SlowDown", 503, "put_object")

        backend.s3.before_operation = reject_result_writes
        backend.s3.fail("put_object", log_key, "AccessDenied", 403)
        self.clock.set(WORKER_TIME)

        with contextlib.redirect_stdout(io.StringIO()) as output, self.assertRaises(ClientError) as raised:
            backend.run_dispatched_workers()

        self.assertEqual(raised.exception.response["Error"]["Code"], "SlowDown")
        # 打包文件停在認領之後的 processing，之後由期限收斂；log 沒有存進去
        self.assertEqual(backend.s3.read_json(state_key)["status"], "processing")
        self.assertNotIn(log_key, backend.s3.keys())
        self.assert_single_log_not_saved_line(output.getvalue(), package_id)

    # spectra-scenario: backend-image-packaging / Hide the error of an unexpected packaging failure
    # spectra-scenario: backend-image-packaging / Hide the error of an unexpected packaging failure / unexpected failures
    def test_hide_the_error_of_an_unexpected_packaging_failure(self):
        """範例表的五種非預期失敗：打包文件只有固定訊息加錯誤代碼，標準輸出剛好一行 package_failed，兩者都不含例外原文

        五列都在沒開 DEBUG_MODE 時執行，證明 package_failed 不受 DEBUG_MODE 影響、一定會印出。
        例外自己的說明照舊只寫進打包 log 的 debug 紀錄，同一行 package_failed 也跟著存進打包 log。
        """
        for case in UNEXPECTED_FAILURE_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                seed_job_with_images(backend, PACKAGE_IMAGE_URLS)
                serve_images(backend, PACKAGE_IMAGE_URLS, PACKAGE_IMAGE_CONTENTS)
                self.clock.set(SUBMIT_TIME)
                package_id, cache_key = self.submit_package(backend)
                self.clock.set(WORKER_TIME)

                with contextlib.ExitStack() as stack:
                    # 明確關閉 DEBUG_MODE：package_failed 要在沒開的時候照樣印出
                    stack.enter_context(mock.patch.dict(os.environ))
                    os.environ.pop("DEBUG_MODE", None)
                    case.install_failure(backend, package_id, stack)
                    with contextlib.redirect_stdout(io.StringIO()) as output:
                        executed = backend.run_dispatched_workers()

                self.assertEqual([invocation.payload for invocation in executed], [worker_payload(package_id, None)])
                printed = output.getvalue()
                # DEBUG_MODE 真的沒開：標準輸出沒有任何 [DEBUG] 行
                self.assertNotIn("[DEBUG]", printed)
                # 打包文件：failed，error 剛好是固定訊息加錯誤代碼，沒有 ZIP，沒有簽發下載網址
                self.assert_package_failed(
                    backend, package_id, JOB_ID, None, cache_key, case.error, upload_attempts=case.upload_attempts
                )
                # 標準輸出：剛好一行 package_failed，欄位等於表中的值，error_code 是整數
                expected_line = {
                    "event": PACKAGE_FAILED_EVENT,
                    "package_id": package_id,
                    "job_id": JOB_ID,
                    "error_type": case.error_type,
                    "error_code": case.error_code,
                    "error_meaning": case.error_meaning,
                }
                lines = event_json_lines(printed, PACKAGE_FAILED_EVENT)
                self.assertEqual(len(lines), 1)
                self.assertEqual(json.loads(lines[0]), expected_line)
                self.assertIsInstance(json.loads(lines[0])["error_code"], int)
                # 打包文件的 error、那一行紀錄與標準輸出全文，都沒有 Errno 與例外自己的說明
                stored_error = backend.s3.read_json(package_state_key(package_id))["result"]["error"]
                for hidden_text in ("Errno", *case.exception_texts):
                    self.assertNotIn(hidden_text, stored_error)
                    self.assertNotIn(hidden_text, lines[0])
                    self.assertNotIn(hidden_text, printed)
                # 打包 log：同一行 package_failed 也存進去（只多一個 timestamp），例外的說明則只留在 debug 紀錄
                stored_logs = backend.s3.read_json(package_log_key(package_id))["logs"]
                logged_failures = [entry for entry in stored_logs if entry.get("event") == PACKAGE_FAILED_EVENT]
                self.assertEqual(len(logged_failures), 1)
                logged_failure = dict(logged_failures[0])
                self.assertIsInstance(logged_failure.pop("timestamp"), int | float)
                self.assertEqual(logged_failure, expected_line)
                debug_failures = [
                    entry["message"]
                    for entry in stored_logs
                    if str(entry.get("message", "")).startswith(f"打包失敗: {package_id}")
                ]
                self.assertEqual(len(debug_failures), 1)
                for exception_text in case.exception_texts:
                    self.assertIn(exception_text, debug_failures[0])

    # spectra-scenario: backend-image-packaging / 寫入與關閉都失敗
    # spectra-scenario: backend-image-packaging / 寫入與關閉都失敗 / 錯誤的先後
    def test_the_first_error_decides_the_error_code(self):
        """範例表的 3 列：寫入第二張圖片失敗、寫入與關閉都失敗、只有關閉失敗；錯誤代碼與 error_type 依先發生的錯誤決定

        寫入與關閉都失敗時，關閉的錯誤只在打包 log 留下類別名稱。
        """
        deny_second_write = raise_on_second_zip_write(lambda: PermissionError(errno.EACCES, "Permission denied"))
        # 每一列：名稱、寫入第二張圖片是否失敗、關閉是否失敗、預期的錯誤訊息、錯誤代碼與 error_type
        cases = (
            ("write_fails", True, False, UNEXPECTED_FAILURE_ERROR, 1000, "PermissionError"),
            ("write_and_close_fail", True, True, UNEXPECTED_FAILURE_ERROR, 1000, "PermissionError"),
            ("close_fails", False, True, STORAGE_FULL_FAILURE_ERROR, 1001, "OSError"),
        )
        for case_name, write_fails, close_fails, error, error_code, error_type in cases:
            with self.subTest(case_name=case_name), contextlib.ExitStack() as stack:
                backend = install_backend_fakes(self)
                seed_job_with_images(backend, PACKAGE_IMAGE_URLS)
                serve_images(backend, PACKAGE_IMAGE_URLS, PACKAGE_IMAGE_CONTENTS)
                self.clock.set(SUBMIT_TIME)
                package_id, cache_key = self.submit_package(backend)
                self.clock.set(WORKER_TIME)
                if write_fails:
                    deny_second_write(backend, package_id, stack)
                if close_fails:
                    fail_zip_close(stack)

                with contextlib.redirect_stdout(io.StringIO()) as output:
                    backend.run_dispatched_workers()

                self.assert_package_failed(backend, package_id, JOB_ID, None, cache_key, error)
                lines = [json.loads(line) for line in event_json_lines(output.getvalue(), PACKAGE_FAILED_EVENT)]
                self.assertEqual(
                    [(line["error_code"], line["error_type"]) for line in lines], [(error_code, error_type)]
                )
                messages = [
                    entry.get("message", "") for entry in backend.s3.read_json(package_log_key(package_id))["logs"]
                ]
                close_messages = [message for message in messages if "關閉 ZIP" in message]
                self.assertEqual(len(close_messages), 1 if write_fails and close_fails else 0)
                for message in close_messages:
                    self.assertIn("OSError", message)
                    self.assertNotIn("No space left", message)

    # spectra-scenario: backend-image-packaging / 清掉被中止的打包留下的檔案
    # spectra-scenario: backend-image-packaging / 清掉被中止的打包留下的檔案 / 執行環境
    def test_remove_the_directories_an_earlier_run_left_behind(self):
        """範例表的 3 列：在 Lambda 裡刪掉 pkg_old、刪不掉時留著並照常打包、不是 Lambda 時什麼都不刪；other 一律留著

        install_backend_fakes 已把系統暫存目錄換成測試自己的目錄，不會碰到真正的暫存目錄。每一列都確認打包完成，而且這次的暫存目錄也收掉了。
        """
        # 替換之前的原本函式：只有 pkg_old 刪不掉，這次打包自己的暫存目錄照常刪除
        real_rmtree = shutil.rmtree

        def refuse_to_remove_the_old_directory(path, *args, **kwargs):
            """刪除 pkg_old 時沒有權限，其他目錄照常刪除"""
            if os.path.basename(path) == "pkg_old":
                raise PermissionError(errno.EACCES, "Permission denied")
            return real_rmtree(path, *args, **kwargs)

        # 每一列：名稱、是不是在 Lambda 裡、刪除 pkg_old 會不會失敗、打包之後暫存目錄裡應該剩下的名稱
        cases = (
            ("in_lambda", True, False, ["other", "pkg_file"]),
            ("in_lambda_but_not_removable", True, True, ["other", "pkg_file", "pkg_old"]),
            ("not_in_lambda", False, False, ["other", "pkg_file", "pkg_old"]),
        )
        for case_name, in_lambda, removal_fails, remaining in cases:
            with self.subTest(case_name=case_name), contextlib.ExitStack() as stack:
                backend = install_backend_fakes(self)
                system_directory = tempfile.gettempdir()
                for directory, file_name in (("pkg_old", "images.zip"), ("other", "file")):
                    os.mkdir(os.path.join(system_directory, directory))
                    with open(os.path.join(system_directory, directory, file_name), "wb") as leftover:
                        leftover.write(ZIP_BYTES)
                # 名稱開頭相同但不是目錄的檔案：不是打包留下的，也要留著
                with open(os.path.join(system_directory, "pkg_file"), "wb") as unrelated:
                    unrelated.write(ZIP_BYTES)
                stack.enter_context(mock.patch.dict(os.environ))
                os.environ.pop("AWS_LAMBDA_FUNCTION_NAME", None)
                if in_lambda:
                    os.environ["AWS_LAMBDA_FUNCTION_NAME"] = "photo-python-packager"
                if removal_fails:
                    stack.enter_context(mock.patch.object(shutil, "rmtree", new=refuse_to_remove_the_old_directory))
                seed_job_with_images(backend, PACKAGE_IMAGE_URLS[:2])
                serve_images(backend, PACKAGE_IMAGE_URLS[:2], PACKAGE_IMAGE_CONTENTS[:2])

                package_id, _cache_key, _output = self.submit_and_run_worker_with_output(backend)

                stored = backend.s3.read_json(package_state_key(package_id))
                self.assertEqual((stored["status"], stored["result"]["file_count"]), ("completed", 2))
                self.assertEqual(sorted(os.listdir(system_directory)), remaining)
                self.assertTrue(os.path.exists(os.path.join(system_directory, "other", "file")))
                messages = [
                    entry.get("message", "") for entry in backend.s3.read_json(package_log_key(package_id))["logs"]
                ]
                removal_messages = [message for message in messages if "刪不掉之前留下的打包暫存目錄" in message]
                self.assertEqual(len(removal_messages), 1 if removal_fails else 0)
                for message in removal_messages:
                    self.assertIn("PermissionError", message)
                    self.assertNotIn("Permission denied", message)

    # 規格內文的補充：刪不掉其中一個時接著處理其他目錄；規格的範例表沒有列這一種，所以不標 spectra-scenario
    def test_continue_with_the_other_leftover_directories(self):
        """有兩個留下的目錄、其中一個刪不掉：另一個照樣刪掉，打包照常完成；兩個目錄輪流刪不掉，不受列出的順序影響"""
        # 替換之前的原本函式：只有指定的那個目錄刪不掉
        real_rmtree = shutil.rmtree
        for stuck in ("pkg_first", "pkg_second"):
            with self.subTest(stuck=stuck), contextlib.ExitStack() as stack:
                backend = install_backend_fakes(self)
                system_directory = tempfile.gettempdir()
                for directory in ("pkg_first", "pkg_second"):
                    os.mkdir(os.path.join(system_directory, directory))

                def refuse_one_directory(path, *args, stuck=stuck, **kwargs):
                    """刪除 stuck 這個目錄時沒有權限，其他目錄照常刪除"""
                    if os.path.basename(path) == stuck:
                        raise PermissionError(errno.EACCES, "Permission denied")
                    return real_rmtree(path, *args, **kwargs)

                stack.enter_context(mock.patch.dict(os.environ, {"AWS_LAMBDA_FUNCTION_NAME": "photo-python-packager"}))
                stack.enter_context(mock.patch.object(shutil, "rmtree", new=refuse_one_directory))
                seed_job_with_images(backend, PACKAGE_IMAGE_URLS[:2])
                serve_images(backend, PACKAGE_IMAGE_URLS[:2], PACKAGE_IMAGE_CONTENTS[:2])

                package_id, _cache_key, _output = self.submit_and_run_worker_with_output(backend)

                self.assertEqual(backend.s3.read_json(package_state_key(package_id))["status"], "completed")
                self.assertEqual(os.listdir(system_directory), [stuck])

    # 規格內文的補充：列不出系統暫存目錄；規格的範例表沒有列這一種，所以不標 spectra-scenario
    def test_package_when_the_system_directory_cannot_be_listed(self):
        """列不出系統暫存目錄：不清理，只把例外的類別名稱記進打包 log，打包照常完成"""
        # 替換之前的原本函式：只有系統暫存目錄列不出來
        real_listdir = os.listdir
        backend = install_backend_fakes(self)
        system_directory = tempfile.gettempdir()
        os.mkdir(os.path.join(system_directory, "pkg_old"))

        def refuse_the_system_directory(path="."):
            """列出系統暫存目錄時沒有權限，其他目錄照常列出"""
            if path == system_directory:
                raise PermissionError(errno.EACCES, "Permission denied")
            return real_listdir(path)

        seed_job_with_images(backend, PACKAGE_IMAGE_URLS[:2])
        serve_images(backend, PACKAGE_IMAGE_URLS[:2], PACKAGE_IMAGE_CONTENTS[:2])
        with (
            mock.patch.dict(os.environ, {"AWS_LAMBDA_FUNCTION_NAME": "photo-python-packager"}),
            mock.patch.object(os, "listdir", new=refuse_the_system_directory),
        ):
            package_id, _cache_key, _output = self.submit_and_run_worker_with_output(backend)

        self.assertEqual(backend.s3.read_json(package_state_key(package_id))["status"], "completed")
        self.assertEqual(os.listdir(system_directory), ["pkg_old"])
        messages = [entry.get("message", "") for entry in backend.s3.read_json(package_log_key(package_id))["logs"]]
        listing_messages = [message for message in messages if "列不出暫存目錄" in message]
        self.assertEqual(len(listing_messages), 1)
        self.assertIn("PermissionError", listing_messages[0])
        self.assertNotIn("Permission denied", listing_messages[0])


if __name__ == "__main__":
    unittest.main()
