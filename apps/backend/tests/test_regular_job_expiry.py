"""一般任務期限的流程測試：只經由 Lambda 入口驗證「一般任務到了期限就收斂成失敗」。

涵蓋三段流程：
- 狀態查詢（GET /api/jobs/{job_id} 送給 job_service_app.lambda_handler）：讀到逾期的處理中任務時，
  以條件寫入把它改成失敗並帶逾時結果；寫入被其他寫入者搶先時重讀再判斷，連續 3 次都被搶先、而且仍然逾期，
  就回 HTTP 503 請用戶端稍後重試；處理中的任務沒有整數 expires_at（缺少、不是整數或是布林值）時，
  無法判斷期限，回 HTTP 500 的資料格式錯誤，任務不會被寫入，也不會改用 created_at 推算期限
- 打包（POST /api/packages 送給 packager_app.lambda_handler，以及直接送給打包服務的 package worker 事件）：
  判斷能不能打包之前，先由任務服務把逾期的任務收斂成失敗，不建立打包、不派送 worker、不下載圖片；
  處理中的任務沒有整數 expires_at 時，打包請求回 HTTP 500、打包 worker 把打包標成失敗，任務都不會被寫入
- 認領之後中斷的任務（job_service_app.lambda_handler）：worker 經任務服務認領之後沒有寫回結果就停止
  （例如記憶體用完），任務到了期限，由 GET /api/jobs/{job_id} 收斂成逾時失敗

時間一律用固定時鐘；S3、Lambda 與圖片下載都是記憶體替身，不會連到真正的 AWS，也不會連到 Naver。
"""

import unittest
import uuid
from dataclasses import dataclass

from flow_fakes import LAMBDA_REQUEST_ID, S3Call, api_request, freeze_time, response_body
from flow_wiring import JOB_SERVICE_FUNCTION_NAME, Backend, Entry, install_backend_fakes

# 測試用的部落格文章網址
BLOG_URL = "https://blog.naver.com/user/1"
# 事先保存在 S3 的一般任務 job_id
JOB_ID = "regular-job"
# 直接送 worker 事件的測試所使用的打包 ID：事先在 S3 放好它的 processing 打包文件
PACKAGE_ID = "expiry-package"
# 事先放進 S3 的打包文件所保存的快取鍵，格式與後端產生的相同（16 個小寫十六進位字元）
PACKAGE_CACHE_KEY = "0123456789abcdef"
# 任務的建立時間（UTC 秒），也是每個測試固定時鐘的起點
CREATED_AT = 1_000
# 任務文件的 expires_at（UTC 秒）：建立時間再加 300 秒；現在時間到達（含）這個值，處理中的任務就算逾期
EXPIRES_AT = 1_300
# 「期限已經過了」的測試所固定的現在時間（UTC 秒）：比 expires_at 晚 100 秒
PAST_DEADLINE = 1_400
# 上面那個時間點的逾時結果 elapsed_time（秒）：現在時間減去 created_at
PAST_DEADLINE_ELAPSED = 400
# 打包文件的建立時間（UTC 秒）：比 expires_at 早，代表打包是在任務逾期之前就要求的
PACKAGE_CREATED_AT = 1_100
# 任務逾時被標成失敗時，寫進任務結果的錯誤訊息
TIMEOUT_ERROR = "照片擷取逾時，請重新提交文章。"
# 逾期收斂的條件寫入連續被搶先、重讀後仍然逾期時，狀態查詢回的錯誤訊息
STATUS_CONFLICT_MESSAGE = "任務狀態更新發生競爭，請稍後重試。"
# 處理中的任務沒有整數 expires_at 時，狀態查詢回的錯誤訊息（任務資料格式錯誤，任務不會被寫入）
MALFORMED_STATUS_MESSAGE = "任務資料格式錯誤，無法查詢狀態。"
# 處理中的任務沒有整數 expires_at 時，打包請求回的錯誤訊息，也是打包 worker 保存的錯誤訊息
PACKAGE_MALFORMED_MESSAGE = "任務資料格式錯誤，無法打包。"
# 一般任務已經失敗時，打包請求回的拒絕訊息，也是打包 worker 保存的錯誤訊息
PACKAGE_FAILED_MESSAGE = "照片擷取已失敗，無法打包，請重新提交文章。"
# 一般任務還在處理中時，打包請求回的拒絕訊息
PACKAGE_PROCESSING_MESSAGE = "照片擷取尚未完成，請稍後再試。"
# 逾期收斂的條件寫入最多嘗試的次數
CONFLICT_WRITE_ATTEMPTS = 3
# 「認領之後中斷」的測試：事先保存的一般任務（parser 是 regular）的建立時間（UTC 秒），期限是它加 300 秒（測試自己選的值）
STOPPED_RUN_CREATED_AT = 1_900_000_000
# 「認領之後中斷」的測試：任務文件的 expires_at（UTC 秒）
STOPPED_RUN_EXPIRES_AT = 1_900_000_300
# 「認領之後中斷」的測試：唯一一次 worker 執行認領任務的時間（UTC 秒）
STOPPED_RUN_CLAIMED_AT = 1_900_000_001
# 「認領之後中斷」的測試：到期限時，逾時結果的 elapsed_time（秒），也就是期限減去建立時間
STOPPED_RUN_ELAPSED = 300
# 「認領之後中斷」的測試：唯一一次 worker 執行的認領代號（小寫 UUID）
STOPPED_RUN_CLAIM_TOKEN = "0f6b2c7e-3d4a-4b8e-9c1d-2a3b4c5d6e7f"
# 「認領之後中斷」的測試：唯一一次 worker 執行的 Lambda request id
STOPPED_RUN_REQUEST_ID = "stopped-run-request"
# 任務進度路由的路由鍵：API Gateway 事件的 routeKey 就是這個值
JOB_STATUS_ROUTE_KEY = "GET /api/jobs/{job_id}"
# 建立打包路由的路由鍵：API Gateway 事件的 routeKey 就是這個值
PACKAGE_CREATE_ROUTE_KEY = "POST /api/packages"
# 建立打包路由的請求路徑
PACKAGE_CREATE_PATH = "/api/packages"
# 「已完成」的任務保存的圖片網址
IMAGE_URL = "https://postfiles.pstatic.net/blog/1.jpg?type=w3840"
# 「已完成」的任務保存的擷取結果：1 個圖片網址
COMPLETED_RESULT = {
    "total_images": 1,
    "successful_downloads": 1,
    "failure_downloads": 0,
    "image_urls": [IMAGE_URL],
    "errors": [],
    "elapsed_time": 0.5,
}


def job_key(job_id: str) -> str:
    """回傳任務文件在 S3 的位置"""
    return f"jobs/{job_id}/{job_id}_results.json"


def package_state_key(package_id: str) -> str:
    """回傳打包文件在 S3 的位置"""
    return f"packages/{package_id}/{package_id}_results.json"


def package_zip_key(package_id: str) -> str:
    """回傳打包 ZIP 在 S3 的位置"""
    return f"packages/{package_id}/images.zip"


def timeout_result(elapsed_time: int) -> dict:
    """組出逾時被標成失敗的任務所保存的逾時結果

    Args:
        elapsed_time: 現在時間減去任務的 created_at（秒）
    """
    return {
        "total_images": 0,
        "successful_downloads": 0,
        "failure_downloads": 0,
        "image_urls": [],
        "errors": [TIMEOUT_ERROR],
        "elapsed_time": elapsed_time,
    }


def build_regular_job(
    *,
    status: str = "processing",
    created_at: int | None = CREATED_AT,
    expires_at: int | str | bool | None = EXPIRES_AT,
    result: dict | None = None,
    parser: str | None = "regular",
) -> dict:
    """組出事先放進 S3 的一般任務文件（預設 parser 是 regular）

    Args:
        status: 任務狀態，預設是處理中
        created_at: 建立時間；None 代表文件沒有這個欄位
        expires_at: 期限；None 代表文件沒有這個欄位；也可以放整數以外的值（字串、布林值），模擬格式錯誤的任務文件
        result: 任務結果，預設是還沒有結果
        parser: 解析器種類，預設是 regular；None 代表文件沒有 parser 這個欄位（不是寫入 null）
    """
    job = {"job_id": JOB_ID, "status": status, "blog_url": BLOG_URL, "result": result}
    if parser is not None:
        job["parser"] = parser
    if created_at is not None:
        job["created_at"] = created_at
    if expires_at is not None:
        job["expires_at"] = expires_at
    return job


def settled_job(job: dict, now: int, elapsed_time: int) -> dict:
    """依逾期的任務組出收斂之後應該保存的文件：狀態改成失敗、帶逾時結果、updated_at 是現在時間，其他欄位保留

    Args:
        job: 收斂之前保存的任務文件
        now: 收斂時的現在時間（UTC 秒）
        elapsed_time: 逾時結果裡的 elapsed_time（秒）
    """
    return {**job, "status": "failed", "updated_at": now, "result": timeout_result(elapsed_time)}


def build_package_document() -> dict:
    """組出事先放進 S3、還在處理中的打包文件

    真實的打包文件在文件不存在時不會被建立，所以直接送 worker 事件的測試要先把它放進 S3，worker 才有文件可以更新。
    """
    return {
        "package_id": PACKAGE_ID,
        "status": "processing",
        "job_id": JOB_ID,
        "indices": None,
        "cache_key": PACKAGE_CACHE_KEY,
        "result": None,
        "created_at": PACKAGE_CREATED_AT,
    }


def build_package_worker_event() -> dict:
    """組出 package worker 的 Lambda 事件：打包服務派送給自己的 payload，不帶 indices 代表打包全部照片"""
    return {
        "_async_worker": True,
        "_worker_type": "package",
        "package_id": PACKAGE_ID,
        "job_id": JOB_ID,
        "indices": None,
    }


def job_status_event(job_id: str) -> dict:
    """組出任務進度路由的 API Gateway 事件：GET /api/jobs/{job_id}，識別碼放在 pathParameters.job_id，沒有請求內容

    Args:
        job_id: 要查詢的任務 ID
    """
    return api_request(
        None,
        path=f"/api/jobs/{job_id}",
        method="GET",
        route_key=JOB_STATUS_ROUTE_KEY,
        path_parameters={"job_id": job_id},
    )


def package_create_event(job_id: str) -> dict:
    """組出建立打包路由的 API Gateway 事件：POST /api/packages，請求內容只有 job_id，沒帶 indices 代表打包全部照片

    Args:
        job_id: 要打包的任務 ID
    """
    return api_request(
        {"job_id": job_id},
        path=PACKAGE_CREATE_PATH,
        method="POST",
        route_key=PACKAGE_CREATE_ROUTE_KEY,
    )


# 範例表「Processing jobs without an integer deadline」的四列：子測試名稱與事先保存的處理中任務。
# 狀態查詢、打包請求與打包 worker 三組測試共用同一份：處理中的任務沒有整數 expires_at 時，一律是任務資料格式錯誤
NO_INTEGER_DEADLINE_JOBS = (
    ("no_expires_at", build_regular_job(expires_at=None)),
    ("expires_at_is_a_string", build_regular_job(expires_at="1300")),
    ("expires_at_is_a_boolean", build_regular_job(expires_at=True)),
    ("no_parser_and_no_expires_at", build_regular_job(parser=None, expires_at=None)),
)


@dataclass(frozen=True)
class DeadlineCase:
    """範例表「deadline outcomes」的一列：事先保存的一般任務、現在時間，以及狀態查詢之後應該看到的結果"""

    # 子測試名稱
    name: str
    # 事先保存的任務文件
    stored_job: dict
    # 狀態查詢時固定的現在時間（UTC 秒）
    now: int
    # 任務被收斂成失敗時，逾時結果的 elapsed_time（秒）；None 代表任務不會被收斂，也不該有任何寫入：
    # 包含回 HTTP 200 的任務，以及回 HTTP 500 資料格式錯誤的任務（沒有整數 expires_at 的處理中任務）
    elapsed_time: int | None
    # 預期的 HTTP 狀態碼
    status_code: int
    # 預期的完整回應 body
    expected_body: dict


# 範例表「deadline outcomes」的全部七列
DEADLINE_CASES = (
    DeadlineCase(
        name="processing_before_expires_at",
        stored_job=build_regular_job(),
        now=1_299,
        elapsed_time=None,
        status_code=200,
        expected_body={"job_id": JOB_ID, "status": "processing"},
    ),
    DeadlineCase(
        name="processing_at_expires_at",
        stored_job=build_regular_job(),
        now=1_300,
        elapsed_time=300,
        status_code=500,
        expected_body={"job_id": JOB_ID, "status": "failed", "result": timeout_result(300)},
    ),
    DeadlineCase(
        name="processing_without_expires_at_at_created_at_plus_300_is_malformed",
        stored_job=build_regular_job(expires_at=None),
        now=1_300,
        elapsed_time=None,
        status_code=500,
        expected_body={"error": MALFORMED_STATUS_MESSAGE},
    ),
    DeadlineCase(
        name="processing_without_expires_at_before_created_at_plus_300_is_malformed",
        stored_job=build_regular_job(expires_at=None),
        now=1_299,
        elapsed_time=None,
        status_code=500,
        expected_body={"error": MALFORMED_STATUS_MESSAGE},
    ),
    DeadlineCase(
        name="processing_without_any_deadline_is_malformed",
        stored_job=build_regular_job(created_at=None, expires_at=None),
        now=999_999,
        elapsed_time=None,
        status_code=500,
        expected_body={"error": MALFORMED_STATUS_MESSAGE},
    ),
    DeadlineCase(
        name="completed_long_after_expires_at",
        stored_job=build_regular_job(status="completed", result=COMPLETED_RESULT),
        now=5_000,
        elapsed_time=None,
        status_code=200,
        expected_body={"job_id": JOB_ID, "status": "completed", "result": COMPLETED_RESULT},
    ),
    DeadlineCase(
        name="completed_without_parser_and_expires_at",
        stored_job=build_regular_job(status="completed", result=COMPLETED_RESULT, parser=None, expires_at=None),
        now=5_000,
        elapsed_time=None,
        status_code=200,
        expected_body={"job_id": JOB_ID, "status": "completed", "result": COMPLETED_RESULT},
    ),
)


class RegularJobExpiryTestCase(unittest.TestCase):
    """三組測試共用的底子：固定時鐘，以及檢查任務文件有沒有被收斂的斷言"""

    def setUp(self):
        """固定時間在任務建立的時間；需要調整現在時間時，用 self.clock"""
        self.clock = freeze_time(self, CREATED_AT)

    def claim_token_of(self, backend: Backend, package_id: str) -> str:
        """取出保存的打包文件裡 worker 的認領代號，並確認它是小寫的 UUID 第 4 版

        認領代號是打包 worker 每次執行新產生的，測試事先不知道它的值，所以從保存的打包文件取出，再用來組出預期的打包文件。

        Args:
            backend: 接上替身的後端
            package_id: 打包 ID

        Returns:
            保存的 worker_claim_token
        """
        claim_token = backend.s3.read_json(package_state_key(package_id))["worker_claim_token"]
        self.assertIsInstance(claim_token, str)
        # str(uuid.UUID(...)) 是小寫、帶連字號的標準寫法，等於原值就代表原值是小寫的標準 UUID
        self.assertEqual(str(uuid.UUID(claim_token)), claim_token)
        self.assertEqual(uuid.UUID(claim_token).version, 4)
        return claim_token

    def assert_job_settled(self, backend: Backend, job: dict, etag: str, now: int, elapsed_time: int):
        """檢查逾期的任務已被收斂：保存的文件是失敗並帶逾時結果，而且只寫了一次、寫入時帶讀取時的 ETag

        Args:
            backend: 接上替身的後端
            job: 收斂之前保存的任務文件
            etag: 收斂之前任務文件的 ETag，條件寫入的 IfMatch 應該等於它
            now: 收斂時的現在時間（UTC 秒）
            elapsed_time: 逾時結果裡的 elapsed_time（秒）
        """
        key = job_key(JOB_ID)
        expected_job = settled_job(job, now, elapsed_time)
        self.assertEqual(backend.s3.read_json(key), expected_job)
        writes = backend.s3.calls_to("put_object", key)
        self.assertEqual([call.params.get("IfMatch") for call in writes], [etag])
        self.assertEqual(writes[0].json_body(), expected_job)

    def assert_job_untouched(self, backend: Backend, job: dict):
        """檢查任務文件沒有被改動，也沒有任何對它的寫入

        Args:
            backend: 接上替身的後端
            job: 事先保存的任務文件，保存的內容應該和它完全相同
        """
        key = job_key(JOB_ID)
        self.assertEqual(backend.s3.calls_to("put_object", key), [])
        self.assertEqual(backend.s3.read_json(key), job)

    def conditional_writes(self, backend: Backend) -> list[S3Call]:
        """列出對任務文件的條件寫入（帶 IfMatch 的 put_object），依發生順序排列

        Args:
            backend: 接上替身的後端
        """
        writes = backend.s3.calls_to("put_object", job_key(JOB_ID))
        return [call for call in writes if call.params.get("IfMatch") is not None]


class StatusExpiryTest(RegularJobExpiryTestCase):
    """經由任務服務的入口驗證任務進度路由對逾期一般任務的收斂"""

    def query_status(self, backend: Backend, now: int) -> tuple[int, dict]:
        """把時鐘調到 now 後，經由任務服務的入口查詢任務進度（GET /api/jobs/{job_id}），回傳 HTTP 狀態碼與解析後的 body"""
        self.clock.set(now)
        response = backend.handle_event_at(Entry.JOB_SERVICE, job_status_event(JOB_ID))
        return response["statusCode"], response_body(response)

    # spectra-scenario: backend-photo-extraction / Settle an expired regular job on read
    # spectra-scenario: backend-photo-extraction / Settle an expired regular job on read / deadline outcomes
    def test_settle_expired_regular_job_on_read(self):
        """範例表每一列各用一個全新的後端：逾期的處理中任務被收斂成失敗，其餘任務原樣回報而且沒有寫入 S3

        沒有整數 expires_at 的處理中任務回 HTTP 500 的資料格式錯誤，不論現在時間離 created_at 加 300 秒還有多久，
        任務都維持原樣；沒有 parser 與 expires_at 的已完成任務照保存的狀態回答。
        """
        for case in DEADLINE_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                etag = backend.s3.seed_json(job_key(JOB_ID), case.stored_job)

                status_code, body = self.query_status(backend, case.now)

                self.assertEqual(status_code, case.status_code)
                self.assertEqual(body, case.expected_body)
                if case.elapsed_time is None:
                    self.assert_job_untouched(backend, case.stored_job)
                    self.assertEqual(backend.s3.written_keys(), [])
                else:
                    self.assert_job_settled(backend, case.stored_job, etag, case.now, case.elapsed_time)
                    self.assertEqual(backend.s3.written_keys(), [job_key(JOB_ID)])

    # spectra-scenario: backend-photo-extraction / Report a processing regular job without an integer deadline
    # spectra-scenario: backend-photo-extraction / Report a processing regular job without an integer deadline / Processing jobs without an integer deadline
    def test_report_processing_regular_job_without_an_integer_deadline(self):
        """範例表四列各用一個全新的後端：回 HTTP 500 與資料格式錯誤的訊息、帶 Cache-Control: no-store，任務原樣不變

        現在時間設在 created_at 加 300 秒之後：以前會改用 created_at 推算期限而把任務收斂成逾時失敗，現在不會，也沒有任何 S3 寫入。
        """
        for name, job in NO_INTEGER_DEADLINE_JOBS:
            with self.subTest(case_name=name):
                backend = install_backend_fakes(self)
                backend.s3.seed_json(job_key(JOB_ID), job)
                self.clock.set(PAST_DEADLINE)

                response = backend.handle_event_at(Entry.JOB_SERVICE, job_status_event(JOB_ID))

                self.assertEqual(response["statusCode"], 500)
                self.assertEqual(response_body(response), {"error": MALFORMED_STATUS_MESSAGE})
                self.assertEqual(response["headers"]["Cache-Control"], "no-store")
                self.assert_job_untouched(backend, job)
                self.assertEqual(backend.s3.written_keys(), [])
                self.assertEqual(backend.lambda_client.invocations, [])

    # spectra-scenario: backend-photo-extraction / Keep a result written by another writer during settlement
    def test_keep_result_written_by_another_writer_during_settlement(self):
        """狀態查詢讀到逾期任務之後、條件寫入之前，擷取 worker 先存了 completed：條件寫入失敗，重讀後維持 completed"""
        backend = install_backend_fakes(self)
        key = job_key(JOB_ID)
        expired_job = build_regular_job()
        completed_job = {**expired_job, "status": "completed", "updated_at": 1_250, "result": COMPLETED_RESULT}
        etag = backend.s3.seed_json(key, expired_job)
        raced_writes = []

        def complete_before_first_conditional_write(s3, operation, target_key, params, _call_number):
            """第一次對任務文件的條件寫入之前，把任務改成 completed（文件一變，ETag 就換了，條件寫入自然失敗）"""
            if target_key != key or operation != "put_object" or params.get("IfMatch") is None:
                return
            if raced_writes:
                return
            raced_writes.append(params["IfMatch"])
            s3.seed_json(key, completed_job)

        backend.s3.before_operation = complete_before_first_conditional_write

        status_code, body = self.query_status(backend, EXPIRES_AT)

        self.assertEqual(status_code, 200)
        self.assertEqual(body, {"job_id": JOB_ID, "status": "completed", "result": COMPLETED_RESULT})
        self.assertEqual(backend.s3.read_json(key), completed_job)
        # 條件寫入確實被嘗試過一次（帶讀取時的 ETag），失敗之後沒有再寫；任務文件被讀了兩次：第一次，以及失敗後的重讀
        self.assertEqual([call.params["IfMatch"] for call in self.conditional_writes(backend)], [etag])
        self.assertEqual(len(backend.s3.calls_to("put_object", key)), 1)
        self.assertEqual(len(backend.s3.calls_to("get_object", key)), 2)

    # spectra-scenario: backend-photo-extraction / Report an expired regular job as failed
    def test_report_expired_regular_job_as_failed(self):
        """期限已過的處理中任務：保存的任務變成失敗並帶逾時結果，回應是 HTTP 500 帶同一份結果"""
        backend = install_backend_fakes(self)
        job = build_regular_job()
        etag = backend.s3.seed_json(job_key(JOB_ID), job)

        status_code, body = self.query_status(backend, PAST_DEADLINE)

        self.assertEqual(status_code, 500)
        self.assertEqual(
            body,
            {"job_id": JOB_ID, "status": "failed", "result": timeout_result(PAST_DEADLINE_ELAPSED)},
        )
        self.assert_job_settled(backend, job, etag, PAST_DEADLINE, PAST_DEADLINE_ELAPSED)

    # spectra-scenario: backend-photo-extraction / Ask the client to retry when settlement keeps conflicting
    def test_ask_client_to_retry_when_settlement_keeps_conflicting(self):
        """每次條件寫入之前，其他寫入者都先改過任務文件（內容仍是逾期的處理中，只是 ETag 換了）：
        嘗試 3 次後回 HTTP 503，任務文件仍是處理中
        """
        backend = install_backend_fakes(self)
        key = job_key(JOB_ID)
        expired_job = build_regular_job()
        etag = backend.s3.seed_json(key, expired_job)
        attempted_etags = []

        def change_job_before_each_conditional_write(s3, operation, target_key, params, _call_number):
            """每次對任務文件的條件寫入之前，先把文件改寫一次，條件寫入就因為 ETag 不符而失敗"""
            if target_key != key or operation != "put_object" or params.get("IfMatch") is None:
                return
            attempted_etags.append(params["IfMatch"])
            s3.seed_json(key, {**expired_job, "updated_at": CREATED_AT + len(attempted_etags)})

        backend.s3.before_operation = change_job_before_each_conditional_write

        status_code, body = self.query_status(backend, EXPIRES_AT)

        self.assertEqual(status_code, 503)
        self.assertEqual(body, {"error": STATUS_CONFLICT_MESSAGE})
        # 剛好嘗試 3 次，第一次帶讀取時的 ETag，之後每次都帶重讀時拿到的新 ETag，沒有第 4 次
        self.assertEqual(len(attempted_etags), CONFLICT_WRITE_ATTEMPTS)
        self.assertEqual(attempted_etags[0], etag)
        self.assertEqual(len(set(attempted_etags)), CONFLICT_WRITE_ATTEMPTS)
        self.assertEqual(len(backend.s3.calls_to("put_object", key)), CONFLICT_WRITE_ATTEMPTS)
        stored_job = backend.s3.read_json(key)
        self.assertEqual(stored_job["status"], "processing")
        self.assertIsNone(stored_job["result"])


class PackagingExpiryTest(RegularJobExpiryTestCase):
    """經由打包服務的入口驗證打包服務在判斷能不能打包之前，先由任務服務收斂逾期的一般任務"""

    def assert_nothing_packaged(self, backend: Backend):
        """檢查沒有留下任何打包的痕跡：packages/ 底下沒有物件、沒有派送 worker、沒有建立下載用戶端也沒有請求圖片網址"""
        self.assertEqual(backend.s3.keys("packages/"), [])
        self.assertEqual(backend.lambda_client.invocations, [])
        self.assertEqual(backend.images.client_options, [])
        self.assertEqual(backend.images.requested_urls, [])

    def assert_only_job_service_called(self, backend: Backend):
        """檢查整個請求只同步呼叫了任務服務一次（確認任務能不能打包），沒有呼叫任何其他函式"""
        called_functions = [call.function_name for call in backend.lambda_client.sync_invocations]
        self.assertEqual(called_functions, [JOB_SERVICE_FUNCTION_NAME])

    # spectra-scenario: backend-image-packaging / Reject packaging for an expired regular job
    def test_reject_packaging_for_expired_regular_job(self):
        """期限已過的處理中任務被要求打包：先收斂成失敗，再回 HTTP 409 與已失敗的訊息，不建立打包也沒有 ZIP"""
        backend = install_backend_fakes(self)
        job = build_regular_job()
        etag = backend.s3.seed_json(job_key(JOB_ID), job)
        self.clock.set(PAST_DEADLINE)

        response = backend.handle_event_at(Entry.PACKAGER, package_create_event(JOB_ID))

        self.assertEqual(response["statusCode"], 409)
        self.assertEqual(response_body(response), {"error": PACKAGE_FAILED_MESSAGE})
        self.assert_job_settled(backend, job, etag, PAST_DEADLINE, PAST_DEADLINE_ELAPSED)
        # 整個請求只寫了任務文件這一份物件，沒有打包文件、快取索引或 ZIP
        self.assertEqual(backend.s3.written_keys(), [job_key(JOB_ID)])
        self.assert_nothing_packaged(backend)
        self.assert_only_job_service_called(backend)

    def test_ask_client_to_retry_packaging_when_settlement_keeps_conflicting(self):
        """逾期的一般任務每次收斂寫入之前都被別人先改過（內容仍是處理中）：
        任務服務嘗試 3 次後放棄，打包回 HTTP 409 與尚未完成的訊息，沒有留下任何打包的痕跡
        """
        backend = install_backend_fakes(self)
        key = job_key(JOB_ID)
        expired_job = build_regular_job()
        backend.s3.seed_json(key, expired_job)
        attempted_etags = []

        def change_job_before_each_conditional_write(s3, operation, target_key, params, _call_number):
            """每次對任務文件的條件寫入之前，先把文件改寫一次，條件寫入就因為 ETag 不符而失敗"""
            if target_key != key or operation != "put_object" or params.get("IfMatch") is None:
                return
            attempted_etags.append(params["IfMatch"])
            s3.seed_json(key, {**expired_job, "updated_at": CREATED_AT + len(attempted_etags)})

        backend.s3.before_operation = change_job_before_each_conditional_write
        self.clock.set(PAST_DEADLINE)

        response = backend.handle_event_at(Entry.PACKAGER, package_create_event(JOB_ID))

        self.assertEqual(response["statusCode"], 409)
        self.assertEqual(response_body(response), {"error": PACKAGE_PROCESSING_MESSAGE})
        self.assertEqual(len(attempted_etags), CONFLICT_WRITE_ATTEMPTS)
        self.assertEqual(backend.s3.read_json(key)["status"], "processing")
        self.assert_nothing_packaged(backend)
        self.assert_only_job_service_called(backend)

    # spectra-scenario: backend-image-packaging / Fail a package whose regular job expired after the request
    def test_fail_package_whose_regular_job_expired_after_the_request(self):
        """打包要求之後任務才逾期：package worker 先把任務收斂成失敗，再把打包標成失敗，不下載任何圖片"""
        backend = install_backend_fakes(self)
        job = build_regular_job()
        etag = backend.s3.seed_json(job_key(JOB_ID), job)
        package_document = build_package_document()
        backend.s3.seed_json(package_state_key(PACKAGE_ID), package_document)
        self.clock.set(PAST_DEADLINE)

        backend.handle_event(build_package_worker_event())

        # 打包文件除了失敗的狀態與訊息，還多了 worker 開始時寫入的三個認領欄位（認領時間就是執行時的 PAST_DEADLINE）
        expected_package = {
            **package_document,
            "status": "failed",
            "updated_at": PAST_DEADLINE,
            "result": {"error": PACKAGE_FAILED_MESSAGE},
            "worker_claimed_at": PAST_DEADLINE,
            "worker_claim_token": self.claim_token_of(backend, PACKAGE_ID),
            "worker_request_id": LAMBDA_REQUEST_ID,
        }
        self.assertEqual(backend.s3.read_json(package_state_key(PACKAGE_ID)), expected_package)
        self.assert_job_settled(backend, job, etag, PAST_DEADLINE, PAST_DEADLINE_ELAPSED)
        self.assertNotIn(package_zip_key(PACKAGE_ID), backend.s3.keys())
        self.assertEqual(backend.s3.calls_to("upload_file"), [])
        self.assertEqual(backend.s3.calls_to("generate_presigned_url"), [])
        self.assertEqual(backend.images.client_options, [])
        self.assertEqual(backend.images.requested_urls, [])

    # spectra-scenario: backend-image-packaging / Keep rejecting a regular job that has not expired
    def test_keep_rejecting_regular_job_that_has_not_expired(self):
        """期限還有 10 秒的處理中任務被要求打包：回 HTTP 409 與尚未完成的訊息，任務文件完全沒有被寫入"""
        backend = install_backend_fakes(self)
        job = build_regular_job()
        backend.s3.seed_json(job_key(JOB_ID), job)
        self.clock.set(EXPIRES_AT - 10)

        response = backend.handle_event_at(Entry.PACKAGER, package_create_event(JOB_ID))

        self.assertEqual(response["statusCode"], 409)
        self.assertEqual(response_body(response), {"error": PACKAGE_PROCESSING_MESSAGE})
        self.assert_job_untouched(backend, job)
        self.assertEqual(backend.s3.written_keys(), [])
        self.assert_nothing_packaged(backend)
        self.assert_only_job_service_called(backend)

    # spectra-scenario: backend-image-packaging / Report a processing regular job without an integer deadline when packaging
    def test_report_processing_regular_job_without_an_integer_deadline_when_packaging(self):
        """沒有整數 expires_at 的處理中任務被要求打包（範例表四列，各用一個全新的後端）：
        回 HTTP 500 與資料格式錯誤的訊息，任務原樣不變，沒有打包文件、沒有派送 worker、沒有 ZIP
        """
        for name, job in NO_INTEGER_DEADLINE_JOBS:
            with self.subTest(case_name=name):
                backend = install_backend_fakes(self)
                backend.s3.seed_json(job_key(JOB_ID), job)
                self.clock.set(PAST_DEADLINE)

                response = backend.handle_event_at(Entry.PACKAGER, package_create_event(JOB_ID))

                self.assertEqual(response["statusCode"], 500)
                self.assertEqual(response_body(response), {"error": PACKAGE_MALFORMED_MESSAGE})
                self.assert_job_untouched(backend, job)
                self.assertEqual(backend.s3.written_keys(), [])
                self.assert_nothing_packaged(backend)
                self.assert_only_job_service_called(backend)

    # spectra-scenario: backend-image-packaging / Fail a package whose regular job has no integer deadline
    def test_fail_package_whose_regular_job_has_no_integer_deadline(self):
        """沒有整數 expires_at 的處理中任務，打包 worker 執行時（範例表四列，各用一個全新的後端）：
        把處理中的打包標成失敗並留下資料格式錯誤的訊息，任務原樣不變，沒有下載任何圖片，也沒有 ZIP
        """
        for name, job in NO_INTEGER_DEADLINE_JOBS:
            with self.subTest(case_name=name):
                backend = install_backend_fakes(self)
                backend.s3.seed_json(job_key(JOB_ID), job)
                package_document = build_package_document()
                backend.s3.seed_json(package_state_key(PACKAGE_ID), package_document)
                self.clock.set(PAST_DEADLINE)

                backend.handle_event(build_package_worker_event())

                # 打包文件除了失敗的狀態與訊息，還多了 worker 開始時寫入的三個認領欄位
                expected_package = {
                    **package_document,
                    "status": "failed",
                    "updated_at": PAST_DEADLINE,
                    "result": {"error": PACKAGE_MALFORMED_MESSAGE},
                    "worker_claimed_at": PAST_DEADLINE,
                    "worker_claim_token": self.claim_token_of(backend, PACKAGE_ID),
                    "worker_request_id": LAMBDA_REQUEST_ID,
                }
                self.assertEqual(backend.s3.read_json(package_state_key(PACKAGE_ID)), expected_package)
                self.assert_job_untouched(backend, job)
                self.assertNotIn(package_zip_key(PACKAGE_ID), backend.s3.keys())
                self.assertEqual(backend.s3.calls_to("upload_file"), [])
                self.assertEqual(backend.s3.calls_to("generate_presigned_url"), [])
                self.assertEqual(backend.images.client_options, [])
                self.assertEqual(backend.images.requested_urls, [])


class StoppedRunExpiryTest(RegularJobExpiryTestCase):
    """經由任務服務驗證：唯一一次 worker 執行認領任務之後沒有寫回結果就停止，任務到期限時被收斂成逾時失敗"""

    def claim_as_the_only_run(self, backend: Backend) -> dict:
        """把時鐘調到認領時間，以內部請求代替擷取 worker 認領任務，回傳認領之後保存的任務文件"""
        self.clock.set(STOPPED_RUN_CLAIMED_AT)
        claim_request = {
            "op": "claim",
            "job_id": JOB_ID,
            "claim_token": STOPPED_RUN_CLAIM_TOKEN,
            "request_id": STOPPED_RUN_REQUEST_ID,
            "parser": "regular",
        }
        answer = backend.handle_event_at(Entry.JOB_SERVICE, claim_request)
        self.assertTrue(answer["ok"])
        return backend.s3.read_json(job_key(JOB_ID))

    # spectra-scenario: photo-jobs / Settle a job whose only run stopped early
    def test_settle_a_job_whose_only_run_stopped_early(self):
        """認領之後沒有送 complete 或 fail：到期限那一刻查 GET /api/jobs/{job_id}，回 500 並把任務收斂成逾時失敗"""
        backend = install_backend_fakes(self)
        stored_job = build_regular_job(created_at=STOPPED_RUN_CREATED_AT, expires_at=STOPPED_RUN_EXPIRES_AT)
        backend.s3.seed_json(job_key(JOB_ID), stored_job)
        claimed_job = self.claim_as_the_only_run(backend)
        self.assertEqual(claimed_job["worker_claimed_at"], STOPPED_RUN_CLAIMED_AT)
        self.assertEqual(claimed_job["status"], "processing")

        self.clock.set(STOPPED_RUN_EXPIRES_AT)
        response = backend.handle_event_at(Entry.JOB_SERVICE, job_status_event(JOB_ID))

        expected_result = timeout_result(STOPPED_RUN_ELAPSED)
        self.assertEqual(response["statusCode"], 500)
        self.assertEqual(response_body(response), {"job_id": JOB_ID, "status": "failed", "result": expected_result})
        # 錯誤訊息逐字寫出來比對，不用常數：spec photo-jobs 指定了這句話，常數被改錯時這裡才會失敗
        self.assertEqual(response_body(response)["result"]["errors"], ["照片擷取逾時，請重新提交文章。"])
        # 收斂只改狀態、結果與 updated_at，認領欄位原樣保留
        expected_job = settled_job(claimed_job, STOPPED_RUN_EXPIRES_AT, STOPPED_RUN_ELAPSED)
        self.assertEqual(backend.s3.read_json(job_key(JOB_ID)), expected_job)
        self.assertEqual(backend.lambda_client.invocations, [])


if __name__ == "__main__":
    unittest.main()
