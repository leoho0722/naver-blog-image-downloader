"""任務服務的 HTTP 路由：GET /api/jobs/{job_id} 查詢任務進度，POST /api/photos 提交一般任務

這個模組只由任務服務的入口（job_service_app）載入，照片函式與打包服務都不載入它。
API Gateway 送來的 HTTP 請求交給 handle_http_event，依事件的 routeKey 找到處理函式。

- GET /api/jobs/{job_id}：在本模組轉成回應（狀態碼與回應內容由 _job_status_response 決定，它只用 jobs.service 的 get 查任務），這裡只取出識別碼，
  並讓每個回應都帶 Cache-Control: no-store。
- POST /api/photos：一般任務的提交入口，平台 1.3.1 起由 API Gateway 直接送來，
  請求規則、錯誤訊息與回應碼比照 Go 後端的 POST /api/photos/agent。
  這個模組只做請求檢查（本文、網址、Idempotency-Key）、呼叫 jobs.submission.submit_regular_job，
  再把結果轉成 HTTP 回應與 submit_rejected 紀錄；請求檢查沒有通過時回 400，每一種失敗都有自己的錯誤代碼
  （submission_request_errors.SubmissionRequestErrorCode）：回應的 error 是原本的說明加上「（錯誤代碼：N）」，
  submit_rejected 紀錄多帶 error_code 與 error_meaning；
  建立任務與派送擷取 worker 的流程都在 jobs.submission
  （dispatch_failure 紀錄也由它在派送失敗當下印，這裡不印），這裡不直接呼叫 jobs.api 與 workers，jobs.service 只為上面 GET 的 get 而匯入（只能用 get），
  由 tests/test_architecture_boundaries.py 看守。
  回應只帶 build_response 的標頭，不帶 Cache-Control。

匯入的模組：helper、request_body、blog_url、submission_request_errors、data_models、jobs.errors、jobs.service、
jobs.submission、response_builder、router 與標準函式庫，不匯入 routes.packages，也不匯入 packager 與 extraction 底下的模組：
任務服務只載入任務程式，這一點由 tests/test_architecture_boundaries.py 看守。
"""

import re
import string
from collections.abc import Callable
from dataclasses import dataclass
from enum import StrEnum
from typing import Any

import helper
import request_body
from blog_url import BLOG_URL_REJECTED_MESSAGE, normalize_blog_url
from data_models import ARTICLE_NOT_FOUND_MESSAGE, JobFailureCategory, JobStatus, first_error_message
from jobs import service as job_service
from jobs import submission as job_submission
from jobs.errors import JobConflictError, JobNotFoundError, MalformedJobError
from response_builder import build_response
from router import answer_by_route_key, path_parameter
from submission_request_errors import SubmissionRequestErrorCode, submission_request_error_meaning

# 任務路由的處理函式型別：接收 API Gateway 事件與 Lambda context，回傳 API Gateway 回應 dict
_RouteHandler = Callable[[dict, Any], dict]

# 查詢回應要額外帶的標頭：Cache-Control: no-store 告訴瀏覽器與中間的快取不要保存這個回應。
# 任務進度會一直變（處理中、已完成、已失敗），若瀏覽器或中間的快取重用舊回應，畫面就會停在舊進度。
# 這個常數只讀不改：build_response 會複製一份再加進回應，任何程式都不該修改它，
# 否則同一個執行環境之後的所有回應都會被影響
_NO_STORE_HEADERS = {"Cache-Control": "no-store"}

# 提交本文的大小上限：16 KiB，單位是位元組（以 UTF-8 計算），和 Go 後端的 maxRequestBodyBytes 相同，避免超大請求拖慢服務
_MAX_REQUEST_BODY_BYTES = 16384

# 提交本文唯一允許的欄位名稱：其他欄位名稱（包括只有大小寫不同的寫法）一律當成請求格式錯誤
_BLOG_URL_FIELD = "blog_url"

# 提交的請求標頭名稱：Idempotency-Key 轉成小寫的寫法，比對標頭名稱時兩邊都只把 ASCII 的 A 到 Z 換成小寫
_IDEMPOTENCY_KEY_HEADER = "idempotency-key"

# 把字串裡 ASCII 的 A 到 Z 換成小寫的對照表，給 str.translate 用。
# 不用 str.lower()：它也會換掉非 ASCII 的字元（例如 U+212A 的 Kelvin 符號會變成 k），那些字元不該被當成同一個標頭名稱
_ASCII_LOWERCASE_TABLE = str.maketrans(string.ascii_uppercase, string.ascii_lowercase)

# Idempotency-Key 去掉前後空白之後要符合的 UUID 標準寫法：8-4-4-4-12 個十六進位字元，大小寫字母都接受。
# 用 fullmatch 整段比對，不用結尾的 $（它會放過結尾多一個換行的字串）；十六進位數字只認 ASCII，所以不寫 \d 與 \w
_UUID_PATTERN = re.compile(r"[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}")

# UUID 的版本數字（第三組的第一個字元）只接受 1 到 8
_UUID_VERSION_DIGITS = "12345678"

# UUID 的變體數字（第四組的第一個字元）只接受 8、9、a、b（已轉成小寫之後比對）
_UUID_VARIANT_DIGITS = "89ab"

# UUID 在標準寫法裡，版本數字所在的位置（第三組的第一個字元）
_UUID_VERSION_INDEX = 14

# UUID 在標準寫法裡，變體數字所在的位置（第四組的第一個字元）
_UUID_VARIANT_INDEX = 19

# Idempotency-Key 前後要去掉的空白字元：Unicode 定義的 White_Space，和 Go 的 strings.TrimSpace 相同。
# 包含 tab、換行、垂直 tab、換頁、歸位、空格、U+0085、不換行空格、U+1680、U+2000 到 U+200A 的各種寬度空格、
# 行分隔符號、段落分隔符號、U+202F、U+205F 與全形空格；U+001F 這類控制字元不在其中，所以不會被去掉
_WHITE_SPACE_CHARACTERS = (
    "\t\n\x0b\x0c\r \x85\xa0\u1680"
    "\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a"
    "\u2028\u2029\u202f\u205f\u3000"
)

# 請求的整體格式無法處理時回給使用者的說明，狀態碼 400：Idempotency-Key 缺少或無效、本文缺少、過大、格式錯誤、
# 有未知欄位、blog_url 型別不對，或本文被標成 base64。和 Go 後端的 requestFormatMessage 是同一句：
# 使用者無法自行修正，只能重新整理頁面後再試，所以不可以要求使用者換網址。
# 常數本身不帶錯誤代碼，回應時由路由在後面接上「（錯誤代碼：N）」
_REQUEST_FORMAT_MESSAGE = "這次送出的內容無法處理，請重新整理頁面後再試一次。"

# 暫時無法處理、稍後重試即可恢復時回給使用者的說明，狀態碼 503：Web 對 503 會自動重試，最後才顯示它。和 Go 後端的 serviceBusyMessage 是同一句
_SERVICE_BUSY_MESSAGE = "服務暫時忙碌，請稍後再試一次。"

# 同一把 Idempotency-Key 已綁定其他任務時回給使用者的說明，狀態碼 409。和 Go 後端的 requestConflictOtherJobMessage 是同一句
_REQUEST_CONFLICT_OTHER_JOB_MESSAGE = "這次送出與先前的請求衝突，請重新送出一次。"

# 同一把 Idempotency-Key 已用於另一篇文章時回給使用者的說明，狀態碼 409。和 Go 後端的 requestConflictOtherArticleMessage 是同一句
_REQUEST_CONFLICT_OTHER_ARTICLE_MESSAGE = "這次送出與先前另一篇文章的請求衝突，請重新送出一次。"

# 提交入口沒有受理請求（回 400、409 或 503）時，那一筆紀錄的事件名稱，和 Go 後端相同；欄位 reason 說明是哪一種情況
_SUBMIT_REJECTED_EVENT = "submit_rejected"

# 請求本文檢查回報的原因（request_body.RequestBodyProblem）對應的錯誤代碼：五個原因各有自己的代碼。
# 查不到對應的原因不會被默默放行，_read_submitted_blog_url 會拋出 RuntimeError 讓這次呼叫以函式錯誤結束，
# 所以 request_body 日後新增原因卻忘了在這裡補代碼時，會馬上被發現，不會讓有問題的本文被當成合格
_ERROR_CODE_BY_BODY_PROBLEM: dict[request_body.RequestBodyProblem, SubmissionRequestErrorCode] = {
    request_body.RequestBodyProblem.NOT_JSON: SubmissionRequestErrorCode.BODY_NOT_JSON,
    request_body.RequestBodyProblem.TRAILING_DATA: SubmissionRequestErrorCode.BODY_TRAILING_DATA,
    request_body.RequestBodyProblem.TEXT_NOT_ENCODABLE: SubmissionRequestErrorCode.TEXT_NOT_ENCODABLE,
    request_body.RequestBodyProblem.NOT_OBJECT: SubmissionRequestErrorCode.BODY_NOT_OBJECT,
    request_body.RequestBodyProblem.MEMBER_NAME_REPEATED: SubmissionRequestErrorCode.MEMBER_NAME_REPEATED,
}


class _SubmitRejectedReason(StrEnum):
    """submit_rejected 紀錄的 reason 欄位值：值和 Go 後端的 submitReason* 常數相同

    任務服務在同一個行程裡呼叫 jobs.api，沒有「呼叫任務服務失敗」這一類原因，所以只有四種。
    """

    # 請求本文、文章網址或 Idempotency-Key 沒有通過檢查
    INVALID_REQUEST = "invalid_request"
    # 同一把 Idempotency-Key 已綁定其他任務（create 回 conflict，不符的欄位是 parser）
    KEY_BOUND_TO_OTHER_JOB = "key_bound_to_other_job"
    # 同一把 Idempotency-Key 已用於另一篇文章（create 回 conflict，不符的欄位是 blog_url）
    KEY_USED_FOR_OTHER_ARTICLE = "key_used_for_other_article"
    # 任務服務回了無法處理的錯誤代號（conflict 以外的代號，或 reject_dispatch 的任何錯誤）；
    # 紀錄另外帶 job_service_operation 與 job_service_outcome
    JOB_SERVICE_RULE_ERROR = "job_service_rule_error"


class _InvalidSubmissionRequest(Exception):
    """提交的請求沒有通過檢查：帶著 400 的說明與這一種失敗的錯誤代碼，由 POST /api/photos 的處理函式攔下並回應"""

    def __init__(self, message: str, error_code: SubmissionRequestErrorCode):
        """建立例外並記下要回給使用者的說明與錯誤代碼

        Args:
            message (str): 回給使用者的白話說明（不含「（錯誤代碼：N）」，那一段由處理函式接上），不含使用者送來的任何文字
            error_code (SubmissionRequestErrorCode): 這一種失敗的錯誤代碼，回應與 submit_rejected 紀錄都會用它
        """
        super().__init__(message)
        # 要回給使用者的白話說明，還沒有接上錯誤代碼
        self.message = message
        # 這一種失敗的錯誤代碼
        self.error_code = error_code


@dataclass(frozen=True)
class _SubmissionRequest:
    """通過檢查的提交內容"""

    # 小寫的 UUID：提交的 Idempotency-Key，同時也是任務的 job_id
    job_id: str
    # 正規化後的文章網址，格式是 https://blog.naver.com/<部落格 ID>/<文章編號>
    blog_url: str


# 狀態查詢時，逾期任務的收斂寫入持續被別人搶先（AI 任務與一般任務都會），請使用者稍後再查詢的訊息
_STATUS_CONFLICT_MESSAGE = "任務狀態更新發生競爭，請稍後重試。"
# 狀態查詢時，任務資料格式錯誤的訊息
_STATUS_MALFORMED_MESSAGE = "任務資料格式錯誤，無法查詢狀態。"


def _job_status_response(job_id: str, *, extra_headers: dict[str, str] | None = None) -> dict:
    """查詢任務狀態與結果，並轉成 HTTP 回應

    呼叫端要先確認 job_id 有帶；這個函式只負責查任務與對應回應，不檢查識別碼。

    Args:
        job_id (str): 任務識別碼，呼叫端已確認有帶
        extra_headers (dict[str, str] | None): 每一個回應（含錯誤回應）都要額外加上的標頭，
            原樣交給 build_response；沒給時回應只有一般的標頭。
            任務服務的 GET /api/jobs/{job_id} 用它加上 Cache-Control: no-store

    Returns:
        API Gateway 回應 dict（HTTP 200/404/500 含任務狀態；逾期收斂持續競爭回 503，
        任務資料格式錯誤回 500 且只帶 error）。404 有兩種：任務不存在時只有 error，文章不存在時另外帶 status
    """
    try:
        job = job_service.get(job_id)
    except JobNotFoundError:
        response = build_response(404, {"error": "任務不存在"}, extra_headers=extra_headers)
        helper.debug_print(f"Response: {response}")
        return response
    except JobConflictError as error:
        # 逾期任務的收斂寫入一直被其他寫入搶先，請用戶端稍後再查詢
        helper.debug_print(f"任務 {job_id} 逾期收斂持續競爭: {error}")
        response = build_response(503, {"error": _STATUS_CONFLICT_MESSAGE}, extra_headers=extra_headers)
        helper.debug_print(f"Response: {response}")
        return response
    except MalformedJobError as error:
        # 任務文件的欄位無法解析（例如 expires_at），不回傳任務狀態
        helper.debug_print(f"任務 {job_id} 的資料格式錯誤: {error}")
        response = build_response(500, {"error": _STATUS_MALFORMED_MESSAGE}, extra_headers=extra_headers)
        helper.debug_print(f"Response: {response}")
        return response

    result = job.get("result")
    response_body = {"job_id": job_id, "status": job["status"]}
    if result:
        response_body["result"] = result
    if job["status"] != JobStatus.FAILED:
        status_code = 200
    elif isinstance(result, dict) and result.get("failure_category") == JobFailureCategory.ARTICLE_NOT_FOUND:
        # 文章不存在是請求的對象有問題，不是伺服器出錯，重試也不會成功；Web 對 404 只讀最上層的 error，所以要帶
        status_code = 404
        response_body["error"] = first_error_message(result) or ARTICLE_NOT_FOUND_MESSAGE
    else:
        status_code = 500
    response = build_response(status_code, response_body, extra_headers=extra_headers)
    helper.debug_print(f"Response: {response}")
    return response


def _handle_job_status(event: dict, context: Any) -> dict:
    """處理 GET /api/jobs/{job_id}：從路徑參數取出任務識別碼，查詢任務進度

    不讀請求內容（body 是什麼都不管）。識別碼缺少、不是字串或是空字串時回 400，不讀任何 S3 物件；
    其餘交給 _job_status_response 查任務並轉成回應。每個回應（含 400 與錯誤回應）都帶 Cache-Control: no-store。

    Args:
        event (dict): API Gateway 事件，識別碼在 pathParameters.job_id
        context (Any): Lambda context，任務路由用不到，只為了和其他入口的處理函式介面一致

    Returns:
        API Gateway 回應 dict
    """
    job_id = path_parameter(event, "job_id")
    if job_id is None:
        return build_response(400, {"error": "缺少 job_id 參數"}, extra_headers=_NO_STORE_HEADERS)
    return _job_status_response(job_id, extra_headers=_NO_STORE_HEADERS)


def _read_submitted_blog_url(event: dict) -> str | None:
    """檢查請求本文，取出使用者送來的 blog_url（還沒有檢查它是不是單篇文章的網址）

    依序檢查，第一個不合格的項目就拋出 _InvalidSubmissionRequest，帶請求格式的說明與那一項自己的錯誤代碼
    （SubmissionRequestErrorCode）：
    1. 本文標成 base64（BODY_BASE64_UNUSABLE）；
    2. 本文不是字串，或是空字串（BODY_MISSING）；
    3. 本文文字本身含落單的代理字元，無法以 UTF-8 編碼（TEXT_NOT_ENCODABLE）；
    4. 以 UTF-8 計算超過 16384 位元組（BODY_TOO_LARGE）；
    5. request_body.inspect_request_body 的嚴格檢查沒有通過（重複的成員名稱也不合格、數字讀成精確的十進位數），
       依它回報的原因對照 _ERROR_CODE_BY_BODY_PROBLEM：不是合法的 JSON（BODY_NOT_JSON）、第一個值後面還有多餘的資料
       （BODY_TRAILING_DATA）、JSON 跳脫寫成的落單代理字元（TEXT_NOT_ENCODABLE）、最外層不是物件（BODY_NOT_OBJECT）、
       任何一層物件有重複的成員名稱（MEMBER_NAME_REPEATED）；
    6. 最外層有 blog_url 以外的成員（MEMBER_NOT_ALLOWED）；
    7. blog_url 有的話必須是字串或 null，數字、布林值、陣列、物件都不合格（BLOG_URL_NOT_STRING）。
    這個函式不產生文章網址（BLOG_URL_MISSING、BLOG_URL_INVALID）與 Idempotency-Key 的代碼，那兩種由後面的步驟負責。

    Args:
        event (dict): API Gateway 事件

    Returns:
        str | None: 使用者送來的 blog_url；沒有這個成員或是 null 時是 None

    Raises:
        _InvalidSubmissionRequest: 本文沒有通過上面任何一項檢查
        RuntimeError: request_body 回報了 _ERROR_CODE_BY_BODY_PROBLEM 沒有對應代碼的原因，或沒有原因卻也沒有內容；
            都是程式有誤，不猜測、不放行，讓這次呼叫以函式錯誤結束
    """
    # 本文被標成 base64 就不解碼，直接拒絕：Web 只送小寫欄位名稱的文字本文
    if event.get("isBase64Encoded"):
        raise _InvalidSubmissionRequest(_REQUEST_FORMAT_MESSAGE, SubmissionRequestErrorCode.BODY_BASE64_UNUSABLE)
    text = event.get("body")
    if not isinstance(text, str) or text == "":
        raise _InvalidSubmissionRequest(_REQUEST_FORMAT_MESSAGE, SubmissionRequestErrorCode.BODY_MISSING)
    # 以 UTF-8 的位元組數計算大小；含落單的代理字元（無法以 UTF-8 編碼）的本文沒有大小可算，大小是 None，
    # 先回無法編碼的代碼，排在大小檢查之前，所以又大又含落單代理字元的本文回的是無法編碼
    try:
        size = len(text.encode("utf-8"))
    except UnicodeEncodeError:
        size = None
    if size is None:
        raise _InvalidSubmissionRequest(_REQUEST_FORMAT_MESSAGE, SubmissionRequestErrorCode.TEXT_NOT_ENCODABLE)
    if size > _MAX_REQUEST_BODY_BYTES:
        raise _InvalidSubmissionRequest(_REQUEST_FORMAT_MESSAGE, SubmissionRequestErrorCode.BODY_TOO_LARGE)

    inspection = request_body.inspect_request_body(event, reject_duplicate_member_names=True, numbers_as_decimal=True)
    if inspection.problem is not None:
        body_error_code = _ERROR_CODE_BY_BODY_PROBLEM.get(inspection.problem)
        if body_error_code is None:
            raise RuntimeError(f"請求本文檢查回報了沒有對應錯誤代碼的原因：{inspection.problem!r}")
        raise _InvalidSubmissionRequest(_REQUEST_FORMAT_MESSAGE, body_error_code)
    body = inspection.body
    if body is None:
        raise RuntimeError("請求本文檢查沒有回報原因，卻也沒有讀出內容")
    if any(name != _BLOG_URL_FIELD for name in body):
        raise _InvalidSubmissionRequest(_REQUEST_FORMAT_MESSAGE, SubmissionRequestErrorCode.MEMBER_NOT_ALLOWED)
    submitted_blog_url = body.get(_BLOG_URL_FIELD)
    if submitted_blog_url is not None and not isinstance(submitted_blog_url, str):
        raise _InvalidSubmissionRequest(_REQUEST_FORMAT_MESSAGE, SubmissionRequestErrorCode.BLOG_URL_NOT_STRING)
    return submitted_blog_url


def _is_idempotency_key_name(header_name: Any) -> bool:
    """判斷標頭名稱是不是 Idempotency-Key：只有 ASCII 的 A 到 Z 視為與小寫相同，其他字元必須完全一樣

    Args:
        header_name (Any): 事件 headers 裡的鍵；JSON 的鍵一定是字串，不是字串的一律不是

    Returns:
        bool: 是 Idempotency-Key 時為 True
    """
    return isinstance(header_name, str) and header_name.translate(_ASCII_LOWERCASE_TABLE) == _IDEMPOTENCY_KEY_HEADER


def _normalize_idempotency_key(value: Any) -> str | None:
    """把 Idempotency-Key 標頭的值整理成小寫的 UUID；不合格時回傳 None

    值必須是字串，去掉前後空白之後必須是標準寫法的 UUID（8-4-4-4-12，十六進位字元大小寫都接受），
    版本數字是 1 到 8，變體數字是 8、9、a 或 b。多個值（API Gateway 把重複的標頭以逗號接起來）、空字串、
    只有空白、不是字串的值，都不合格。

    Args:
        value (Any): 標頭的值；JSON 的值可以是任何型別，不是字串的一律不合格

    Returns:
        str | None: 小寫的 UUID；不合格時是 None
    """
    if not isinstance(value, str):
        return None
    candidate = value.strip(_WHITE_SPACE_CHARACTERS)
    if _UUID_PATTERN.fullmatch(candidate) is None:
        return None
    # 通過上面的比對之後，字串只剩 ASCII 的十六進位字元與連字號，轉小寫不會有意外
    job_id = candidate.lower()
    version_digit = job_id[_UUID_VERSION_INDEX]
    variant_digit = job_id[_UUID_VARIANT_INDEX]
    if version_digit not in _UUID_VERSION_DIGITS or variant_digit not in _UUID_VARIANT_DIGITS:
        return None
    return job_id


def _read_job_id(event: dict) -> str:
    """取出 Idempotency-Key 標頭，檢查它是 UUID，回傳小寫的 UUID，也就是任務的 job_id

    標頭必須剛好有一個（名稱不分大小寫，兩個名稱只差大小寫也算兩個），值去掉前後空白之後必須是標準寫法的 UUID
    （規則見 _normalize_idempotency_key）。不合格時依分界回不同的錯誤代碼：
    標頭的數量不是剛好一個（沒有、或有兩個以上，headers 缺少或不是物件也算沒有）是 IDEMPOTENCY_KEY_MISSING_OR_REPEATED；
    剛好一個、但它的值不合格（空值、只有空白、不是字串、不是標準寫法的 UUID、版本或變體數字不對）是 IDEMPOTENCY_KEY_NOT_UUID。

    Args:
        event (dict): API Gateway 事件；headers 不是物件（缺少或型別不對）時視同沒有標頭

    Returns:
        str: 小寫的 UUID

    Raises:
        _InvalidSubmissionRequest: 標頭不合格，說明是請求格式的說明，代碼是 2031 或 2032
    """
    headers = event.get("headers")
    # 名稱是 Idempotency-Key 的標頭的值；headers 不是物件時視同沒有標頭，一個都沒有
    values: list[Any] = []
    if isinstance(headers, dict):
        values = [value for name, value in headers.items() if _is_idempotency_key_name(name)]
    if len(values) != 1:
        raise _InvalidSubmissionRequest(
            _REQUEST_FORMAT_MESSAGE, SubmissionRequestErrorCode.IDEMPOTENCY_KEY_MISSING_OR_REPEATED
        )
    job_id = _normalize_idempotency_key(values[0])
    if job_id is None:
        raise _InvalidSubmissionRequest(_REQUEST_FORMAT_MESSAGE, SubmissionRequestErrorCode.IDEMPOTENCY_KEY_NOT_UUID)
    return job_id


def _parse_submission_request(event: dict) -> _SubmissionRequest:
    """依序檢查提交的請求：本文 → 文章網址 → Idempotency-Key，第一個不合格的項目決定回給使用者的說明與錯誤代碼

    順序和 Go 後端相同：文章網址排在 Idempotency-Key 之前，所以兩者都不合格時，使用者看到的是請貼上單篇文章網址的說明。
    文章網址的兩種失敗：沒有 blog_url 成員或它是 null 是 BLOG_URL_MISSING，字串但不是單篇 Naver 文章的網址
    （含空字串、只有空白）是 BLOG_URL_INVALID。

    Args:
        event (dict): API Gateway 事件

    Returns:
        _SubmissionRequest: 小寫的 job_id 與正規化後的文章網址

    Raises:
        _InvalidSubmissionRequest: 請求不合格；本文與 Idempotency-Key 不合格是請求格式說明，文章網址不合格是請貼上網址的說明，
            每一種都帶自己的錯誤代碼
    """
    submitted_blog_url = _read_submitted_blog_url(event)
    if submitted_blog_url is None:
        raise _InvalidSubmissionRequest(BLOG_URL_REJECTED_MESSAGE, SubmissionRequestErrorCode.BLOG_URL_MISSING)
    blog_url = normalize_blog_url(submitted_blog_url)
    if blog_url is None:
        raise _InvalidSubmissionRequest(BLOG_URL_REJECTED_MESSAGE, SubmissionRequestErrorCode.BLOG_URL_INVALID)
    job_id = _read_job_id(event)
    return _SubmissionRequest(job_id=job_id, blog_url=blog_url)


def _log_submit_rejected(
    status_code: int, reason: _SubmitRejectedReason, job_id: str | None, **fields: str | int
) -> None:
    """印一行 submit_rejected 紀錄：提交入口沒有受理請求（400、409，或任務服務回了錯誤代號的 503）的技術原因

    經 helper.log_event 印成純 JSON，不受 DEBUG_MODE 控制，欄位名稱與 reason 的值都和 Go 後端相同。
    紀錄只有狀態碼、原因分類、請求檢查失敗的錯誤代碼與說明，以及任務服務的操作與錯誤代號，
    不含使用者送來的網址、函式名稱、ARN 或帳號 ID。

    Args:
        status_code (int): 回給使用者的 HTTP 狀態碼
        reason (_SubmitRejectedReason): 沒有受理的原因
        job_id (str | None): 已經通過檢查的任務 ID；請求還沒通過檢查時是 None，紀錄就沒有 job_id 欄位
        **fields (str | int): 這個原因才有的額外欄位：任務服務出錯時是字串的 job_service_operation 與 job_service_outcome；
            請求檢查失敗的 400 是整數的 error_code（JSON 裡是數字，不是文字）與字串的 error_meaning
    """
    entry: dict[str, Any] = {"event": _SUBMIT_REJECTED_EVENT}
    if job_id is not None:
        entry["job_id"] = job_id
    entry["http_status"] = status_code
    entry["reason"] = reason.value
    entry.update(fields)
    helper.log_event(entry)


def _rejected_response(
    status_code: int, message: str, reason: _SubmitRejectedReason, job_id: str | None, **fields: str | int
) -> dict:
    """印一行 submit_rejected 紀錄，再回傳只帶白話說明的錯誤回應

    Args:
        status_code (int): HTTP 狀態碼
        message (str): 回給使用者的白話說明；請求檢查失敗的 400 已經接上「（錯誤代碼：N）」
        reason (_SubmitRejectedReason): 沒有受理的原因
        job_id (str | None): 已經通過檢查的任務 ID；還沒通過檢查時是 None
        **fields (str | int): 這個原因才有的額外紀錄欄位，原樣交給 _log_submit_rejected：
            字串的 job_service_operation 與 job_service_outcome，或整數的 error_code 加字串的 error_meaning

    Returns:
        API Gateway 回應 dict
    """
    _log_submit_rejected(status_code, reason, job_id, **fields)
    return build_response(status_code, {"error": message})


def _submission_response(job_id: str, submission: job_submission.RegularJobSubmission) -> dict:
    """把 submit_regular_job 的結果轉成 HTTP 回應，並印出需要的 submit_rejected 紀錄

    這裡不印 dispatch_failure：派送沒有被確認的當下，jobs.submission 已經印過（不論最後回什麼）。回應與 submit_rejected 紀錄：
    - 已受理：202 與 job_id、status 是 processing，沒有 submit_rejected。
    - 已失敗：500 與保存的失敗說明（Web 不會自動重試 500），沒有 submit_rejected。
    - 衝突：409，不符的欄位是 parser 回綁定其他任務的說明（key_bound_to_other_job），是 blog_url 回用於另一篇文章的說明
      （key_used_for_other_article）。
    - 忙碌：503 與忙碌說明。任務服務回了錯誤代號時印 submit_rejected（job_service_rule_error，帶操作與錯誤代號）；
      派送結果不明，或重送時派送被確定拒絕時，沒有 submit_rejected（只有 jobs.submission 印的 dispatch_failure），
      任務維持處理中，同一把 Idempotency-Key 再送會重新派送。

    Args:
        job_id (str): 任務 ID
        submission (job_submission.RegularJobSubmission): submit_regular_job 的結果

    Returns:
        API Gateway 回應 dict
    """
    if submission.outcome == job_submission.SubmissionOutcome.ACCEPTED:
        return build_response(202, {"job_id": job_id, "status": JobStatus.PROCESSING})
    if submission.outcome == job_submission.SubmissionOutcome.FAILED:
        return build_response(500, {"error": submission.failure_message})
    if submission.outcome == job_submission.SubmissionOutcome.CONFLICT:
        if submission.conflict_field == job_submission.ConflictField.PARSER:
            return _rejected_response(
                409, _REQUEST_CONFLICT_OTHER_JOB_MESSAGE, _SubmitRejectedReason.KEY_BOUND_TO_OTHER_JOB, job_id
            )
        return _rejected_response(
            409, _REQUEST_CONFLICT_OTHER_ARTICLE_MESSAGE, _SubmitRejectedReason.KEY_USED_FOR_OTHER_ARTICLE, job_id
        )
    if submission.job_service_operation is not None and submission.job_service_outcome is not None:
        return _rejected_response(
            503,
            _SERVICE_BUSY_MESSAGE,
            _SubmitRejectedReason.JOB_SERVICE_RULE_ERROR,
            job_id,
            job_service_operation=submission.job_service_operation.value,
            job_service_outcome=submission.job_service_outcome.value,
        )
    return build_response(503, {"error": _SERVICE_BUSY_MESSAGE})


def _handle_regular_job_submission(event: dict, context: Any) -> dict:
    """處理 POST /api/photos：檢查請求、提交一般任務，依結果回應

    請求依序檢查本文、文章網址、Idempotency-Key（見 _parse_submission_request），不合格回 400，
    回應的 error 是原本的說明加上「（錯誤代碼：N）」，N 是那一種失敗自己的代碼（SubmissionRequestErrorCode 的數值）。
    這時不呼叫任何任務操作、不呼叫任何 Lambda 函式，只印一行 reason 是 invalid_request 的 submit_rejected，
    多帶 error_code（整數）與 error_meaning（那個代碼的白話說明）。409 與 503 的紀錄不帶這兩個欄位。
    通過之後交給 jobs.submission.submit_regular_job（它先讀 EXTRACTION_FUNCTION_NAME，沒設定就拋出 RuntimeError，
    這次呼叫以函式錯誤結束），再把結果轉成回應（見 _submission_response）。
    其他錯誤（例如 S3 的 AccessDenied）不攔截，讓這次呼叫以函式錯誤結束。

    Args:
        event (dict): API Gateway 事件，本文是 {"blog_url": ...}，標頭有 Idempotency-Key
        context (Any): Lambda context，這條路由用不到，只為了和其他入口的處理函式介面一致

    Returns:
        API Gateway 回應 dict（202、400、409、500 或 503）
    """
    try:
        request = _parse_submission_request(event)
    except _InvalidSubmissionRequest as invalid:
        # 錯誤代碼的數值：回應訊息與紀錄都用整數，紀錄的 error_code 在 JSON 裡才是數字
        error_code_value = int(invalid.error_code)
        return _rejected_response(
            400,
            f"{invalid.message}（錯誤代碼：{error_code_value}）",
            _SubmitRejectedReason.INVALID_REQUEST,
            None,
            error_code=error_code_value,
            error_meaning=submission_request_error_meaning(error_code_value),
        )
    submission = job_submission.submit_regular_job(request.job_id, request.blog_url)
    return _submission_response(request.job_id, submission)


# 任務服務的路由表：API Gateway 事件的 routeKey（例如 "GET /api/jobs/{job_id}"）對應到處理函式。
# API Gateway 只會把模板設定的路由送進來，所以找不到對應就代表模板與這張表的路由名稱對不上
_ROUTES: dict[str, _RouteHandler] = {
    "GET /api/jobs/{job_id}": _handle_job_status,
    "POST /api/photos": _handle_regular_job_submission,
}


def handle_http_event(event: dict, context: Any) -> dict:
    """處理 API Gateway（HTTP API）送給任務服務的請求，依事件的 routeKey 交給本模組路由表 _ROUTES 的處理函式

    找到處理函式就呼叫它，回傳它的結果。找不到（routeKey 不是字串，或不在 _ROUTES 裡）時的處理，由
    router.answer_by_route_key 負責：回 404 `{"error": "未知的路徑: <path>"}`、以 helper.log_event 印出
    http_route_unknown 紀錄、不呼叫任何處理函式、不讀任何 S3 物件，這個 404 不需要 Cache-Control。
    routeKey 或 pathParameters 缺少、型別不對時都不會拋出例外，而是回 404 或 400；
    未知路由的請求路徑由 router.extract_route_info 取得，API Gateway 格式的事件一定帶字串的 rawPath。

    Args:
        event (dict): API Gateway 事件，呼叫端已確認它是 HTTP 請求（router.is_http_api_event）
        context (Any): Lambda context，原樣交給處理函式

    Returns:
        API Gateway 回應 dict
    """
    return answer_by_route_key(event, context, _ROUTES)
