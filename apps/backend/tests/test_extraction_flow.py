"""Python 一般圖片擷取流程測試：只經由 Lambda 入口驗證 spec backend-photo-extraction。

涵蓋三段流程：
- 提交網址：先檢查網址，不合格回 HTTP 400；合格就把任務文件寫進 S3，再派送背景 worker，並回傳 HTTP 202
- 背景 worker：依擷取結果更新任務，並把執行 log 存進 S3
- 狀態查詢：回報已保存的任務，讀取 S3 時的其他錯誤不會被誤報成「任務不存在」

S3、Lambda 與擷取都是記憶體替身，不會連到真正的 AWS，也不會啟動瀏覽器。
"""

import contextlib
import io
import json
import unittest
from dataclasses import dataclass

from botocore.exceptions import ClientError
from flow_fakes import INVOKED_FUNCTION_ARN, event_json_lines, expected_bucket_name, freeze_time, response_body
from flow_wiring import Backend, install_backend_fakes

# 測試用的部落格文章網址
BLOG_URL = "https://blog.naver.com/user/1"
# 提交任務時固定的時間（UTC 秒），任務文件的 created_at 應該等於它
SUBMIT_TIME = 1_700_000_000
# 背景 worker 執行時固定的時間（UTC 秒），任務文件的 updated_at 應該等於它，並且和 created_at 不同
WORKER_TIME = 1_700_000_100
# 擷取替身回報的兩個圖片網址
IMAGE_URLS = [
    "https://postfiles.pstatic.net/blog/1.jpg?type=w3840",
    "https://postfiles.pstatic.net/blog/2.jpg?type=w3840",
]
# 擷取替身回報的耗時（秒）：儲存時會四捨五入到小數第二位
RAW_ELAPSED_TIME = 1.234
# 上面的耗時四捨五入後，任務結果裡應該看到的值
STORED_ELAPSED_TIME = 1.23
# 擷取逾時時回報的錯誤訊息
TIMEOUT_ERROR = "等待圖片元素超時"
# 擷取拋出例外時帶的訊息，也會原樣出現在任務結果的 error 欄位
EXCEPTION_MESSAGE = "boom"
# 事先保存在 S3 的一般任務 job_id
STORED_JOB_ID = "stored-job"
# 背景 worker 執行時已經不存在的任務 job_id
GONE_JOB_ID = "gone-job"
# worker 略過任務時，在標準輸出印出的那一行紀錄的事件名稱
SKIPPED_EVENT = "extraction_skipped"
# 任務文件不存在時，略過紀錄的 reason
SKIPPED_REASON_JOB_NOT_PROCESSING = "job_not_processing"
# 網址不合格時，提交入口回的固定錯誤訊息（照規格逐字寫出，不從程式匯入，改了程式的訊息測試才會失敗）
BLOG_URL_REJECTED_ERROR = "請貼上單篇 Naver 部落格文章的網址。"
# 網址缺少（沒帶、null、空字串）時，提交入口回的錯誤訊息
BLOG_URL_MISSING_ERROR = "缺少 blog_url 參數"
# 2049 位元組的網址（BLOG_URL 的 29 位元組，加上 ?q= 的 3 位元組與 2017 個 a），比 2048 位元組的上限多 1 位元組
TOO_LONG_BLOG_URL = BLOG_URL + "?q=" + "a" * 2017
# 剛好 2048 位元組的網址（BLOG_URL 的 29 位元組，加上 ?q= 的 3 位元組與 2016 個 a），是允許的最長長度；它的正規網址就是 BLOG_URL
LONGEST_ACCEPTED_BLOG_URL = BLOG_URL + "?q=" + "a" * 2016
# 狀態查詢時 S3 沒有文件的任務 job_id
MISSING_JOB_ID = "missing-job"
# 狀態查詢時 S3 讀取文件會回報 AccessDenied 的任務 job_id
LOCKED_JOB_ID = "locked-job"
# 狀態查詢範例表裡「已完成」那一列保存的結果：1 個圖片網址
COMPLETED_STORED_RESULT = {
    "total_images": 1,
    "successful_downloads": 1,
    "failure_downloads": 0,
    "image_urls": [IMAGE_URLS[0]],
    "errors": [],
    "elapsed_time": 0.5,
}
# 狀態查詢範例表裡「失敗」那一列保存的結果
FAILED_STORED_RESULT = {"error": EXCEPTION_MESSAGE}


@dataclass(frozen=True)
class ExtractionCase:
    """範例表「extraction outcomes」的一列：擷取替身的行為，以及任務應該保存的狀態與結果"""

    # 子測試名稱
    name: str
    # 擷取替身回報的圖片網址
    image_urls: list[str]
    # 擷取替身回報的錯誤訊息
    errors: list[str]
    # 擷取替身要拋出的例外訊息；None 代表不拋出例外
    exception_message: str | None
    # 任務應該保存的狀態
    status: str
    # 任務應該保存的結果
    result: dict


@dataclass(frozen=True)
class StoredStateCase:
    """範例表「stored states」的一列：事先保存的一般任務，以及狀態查詢應該回的狀態碼與 body"""

    # 子測試名稱
    name: str
    # 事先保存的任務狀態
    status: str
    # 事先保存的任務結果；None 代表還沒有結果
    result: dict | None
    # 預期的 HTTP 狀態碼
    http_status: int
    # 預期的完整回應 body
    body: dict


@dataclass(frozen=True)
class RejectedBlogUrlCase:
    """範例表「rejected blog URL values」的一列：提交的 blog_url，以及它不合格的原因"""

    # 子測試名稱，也就是不合格的原因
    name: str
    # 提交的 blog_url；可以是任何 JSON 值（例如數字），所以不限定型別
    blog_url: object


@dataclass(frozen=True)
class AcceptedBlogUrlCase:
    """範例表「accepted blog URL values」的一列：提交的 blog_url，以及任務文件與 worker 事件應該存的網址"""

    # 子測試名稱
    name: str
    # 提交的 blog_url
    blog_url: str
    # 任務文件與 worker 事件的 blog_url 應該等於的值：提交網址的正規網址（一律是桌面版主機，只有部落格 ID 與文章編號）
    stored_blog_url: str


# 擷取到 2 個網址、沒有錯誤：任務完成，結果列出兩個網址
TWO_URLS_CASE = ExtractionCase(
    name="two_urls_no_errors",
    image_urls=IMAGE_URLS,
    errors=[],
    exception_message=None,
    status="completed",
    result={
        "total_images": 2,
        "successful_downloads": 2,
        "failure_downloads": 0,
        "image_urls": IMAGE_URLS,
        "errors": [],
        "elapsed_time": STORED_ELAPSED_TIME,
    },
)
# 沒有網址、有逾時錯誤：任務失敗，結果帶著那個錯誤
NO_URLS_WITH_ERRORS_CASE = ExtractionCase(
    name="no_urls_with_errors",
    image_urls=[],
    errors=[TIMEOUT_ERROR],
    exception_message=None,
    status="failed",
    result={
        "total_images": 0,
        "successful_downloads": 0,
        "failure_downloads": 0,
        "image_urls": [],
        "errors": [TIMEOUT_ERROR],
        "elapsed_time": STORED_ELAPSED_TIME,
    },
)
# 沒有網址、也沒有錯誤（例如文章本身沒有圖片）：任務完成，image_urls 為空
NO_URLS_NO_ERRORS_CASE = ExtractionCase(
    name="no_urls_no_errors",
    image_urls=[],
    errors=[],
    exception_message=None,
    status="completed",
    result={
        "total_images": 0,
        "successful_downloads": 0,
        "failure_downloads": 0,
        "image_urls": [],
        "errors": [],
        "elapsed_time": STORED_ELAPSED_TIME,
    },
)
# 擷取拋出訊息為 boom 的例外：任務失敗，結果只有 error 欄位
EXCEPTION_CASE = ExtractionCase(
    name="raises_exception",
    image_urls=[],
    errors=[],
    exception_message=EXCEPTION_MESSAGE,
    status="failed",
    result={"error": EXCEPTION_MESSAGE},
)
# 提交時網址不合格的範例表（rejected blog URL values）的全部十五列
REJECTED_BLOG_URL_CASES = (
    RejectedBlogUrlCase("主機不是 Naver 部落格", "https://example.com/"),
    RejectedBlogUrlCase("scheme 不是 https", "http://blog.naver.com/user/1"),
    RejectedBlogUrlCase("主機只是開頭像 Naver 部落格", "https://blog.naver.com.evil.example/user/1"),
    RejectedBlogUrlCase("Naver 網址只在查詢參數裡", "https://evil.example/?u=https://blog.naver.com/user/1"),
    RejectedBlogUrlCase("有帳號", "https://user@blog.naver.com/user/1"),
    # Python 字串裡的兩條反斜線是一條實際的反斜線；Chromium 會把它當成路徑分隔，實際開啟 evil.example
    RejectedBlogUrlCase("有帳號與反斜線", "https://evil.example\\@blog.naver.com/user/1"),
    RejectedBlogUrlCase("有連接埠號碼", "https://blog.naver.com:443/user/1"),
    RejectedBlogUrlCase("冒號後面沒有連接埠號碼", "https://blog.naver.com:/user/1"),
    RejectedBlogUrlCase("主機結尾有點", "https://blog.naver.com./user/1"),
    # 主機裡夾一個 tab：控制字元一律不合格；瀏覽器會默默刪掉它，看到的主機就和檢查的不一樣了
    RejectedBlogUrlCase("主機裡有 tab", "https://bl\tog.naver.com/user/1"),
    RejectedBlogUrlCase("沒有網路位置", "https:blog.naver.com/user/1"),
    RejectedBlogUrlCase("部落格首頁，不是單篇文章", "https://blog.naver.com/user"),
    RejectedBlogUrlCase("2049 位元組，超過 2048", TOO_LONG_BLOG_URL),
    RejectedBlogUrlCase("只有空白", "   "),
    RejectedBlogUrlCase("不是字串", 123),
)
# 提交時網址合格的範例表（accepted blog URL values）的全部五列：保存與派送的都是正規網址
ACCEPTED_BLOG_URL_CASES = (
    AcceptedBlogUrlCase("手機版網址", "https://m.blog.naver.com/user/1", BLOG_URL),
    AcceptedBlogUrlCase("大寫的 scheme 與主機", "HTTPS://BLOG.NAVER.COM/user/1", BLOG_URL),
    AcceptedBlogUrlCase("前後有空白與換行", "  https://blog.naver.com/user/1\n", BLOG_URL),
    AcceptedBlogUrlCase("PostView 的查詢寫法", "https://blog.naver.com/PostView.naver?blogId=user&logNo=1", BLOG_URL),
    AcceptedBlogUrlCase("剛好 2048 位元組", LONGEST_ACCEPTED_BLOG_URL, BLOG_URL),
)
# 規格範例表以外、依需求內文也要當成不合格的非字串值：以前會被「有沒有值」的檢查當成缺少或放行，現在一律回不合格的訊息
NON_STRING_BLOG_URL_VALUES = (0, False, True, 1.5, [], ["https://blog.naver.com/user/1"], {}, {"url": BLOG_URL})
# 擷取結果範例表的全部四列
EXTRACTION_CASES = (TWO_URLS_CASE, NO_URLS_WITH_ERRORS_CASE, NO_URLS_NO_ERRORS_CASE, EXCEPTION_CASE)
# 狀態查詢範例表的全部三列
STORED_STATE_CASES = (
    StoredStateCase(
        name="processing",
        status="processing",
        result=None,
        http_status=200,
        body={"job_id": STORED_JOB_ID, "status": "processing"},
    ),
    StoredStateCase(
        name="completed",
        status="completed",
        result=COMPLETED_STORED_RESULT,
        http_status=200,
        body={"job_id": STORED_JOB_ID, "status": "completed", "result": COMPLETED_STORED_RESULT},
    ),
    StoredStateCase(
        name="failed",
        status="failed",
        result=FAILED_STORED_RESULT,
        http_status=500,
        body={"job_id": STORED_JOB_ID, "status": "failed", "result": FAILED_STORED_RESULT},
    ),
)


def results_key(job_id: str) -> str:
    """回傳任務文件在 S3 的位置"""
    return f"jobs/{job_id}/{job_id}_results.json"


def logs_key(job_id: str) -> str:
    """回傳背景 worker 執行 log 在 S3 的位置"""
    return f"jobs/{job_id}/{job_id}_logs.json"


def build_job_document(job_id: str, status: str = "processing", result: dict | None = None) -> dict:
    """組出事先放進 S3 的一般任務文件（沒有 parser 欄位）"""
    return {
        "job_id": job_id,
        "status": status,
        "blog_url": BLOG_URL,
        "result": result,
        "created_at": SUBMIT_TIME,
    }


def arrange_extraction(backend: Backend, case: ExtractionCase):
    """依範例表的一列，安排擷取替身要回傳的結果，或要拋出的例外"""
    if case.exception_message is not None:
        backend.extraction.raises(BLOG_URL, RuntimeError(case.exception_message))
        return
    backend.extraction.returns(
        BLOG_URL,
        image_urls=case.image_urls,
        errors=case.errors,
        elapsed_time=RAW_ELAPSED_TIME,
    )


class ExtractionFlowTest(unittest.TestCase):
    """經由 Lambda 入口驗證一般圖片擷取的提交、背景 worker 與狀態查詢"""

    def setUp(self):
        """固定時間在提交時間；需要區分提交與 worker 的時間時，用 self.clock 調整"""
        self.clock = freeze_time(self, SUBMIT_TIME)

    def assert_single_bucket(self, backend: Backend):
        """檢查所有 S3 呼叫用的都是同一個 bucket，而且符合 S3_BUCKET_NAME 的預設規則"""
        self.assertEqual(backend.s3.buckets_used(), {expected_bucket_name()})

    def submit_blog_url(self, backend: Backend) -> str:
        """送出提交請求、確認回應是 HTTP 202，回傳新任務的 job_id"""
        response = backend.request({"blog_url": BLOG_URL})
        self.assertEqual(response["statusCode"], 202)
        return response_body(response)["job_id"]

    # spectra-scenario: backend-photo-extraction / Submit a blog URL
    def test_submit_blog_url(self):
        """提交部落格網址：先寫入處理中的任務文件，再非同步派送 photos worker，最後回 HTTP 202"""
        submissions = (
            ("without_action", {"blog_url": BLOG_URL}),
            ("with_download_action", {"action": "download", "blog_url": BLOG_URL}),
        )
        for case_name, request_body in submissions:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                self.assertEqual(backend.s3.keys(), [])

                response = backend.request(request_body)

                self.assertEqual(response["statusCode"], 202)
                body = response_body(response)
                job_id = body["job_id"]
                self.assertIsInstance(job_id, str)
                self.assertNotEqual(job_id, "")
                self.assertEqual(body, {"job_id": job_id, "status": "processing"})

                document_key = results_key(job_id)
                expected_document = {
                    "job_id": job_id,
                    "status": "processing",
                    "blog_url": BLOG_URL,
                    "result": None,
                    "created_at": SUBMIT_TIME,
                    # 一般任務的期限是提交時間再加 300 秒
                    "expires_at": SUBMIT_TIME + 300,
                }
                self.assertEqual(backend.s3.keys(), [document_key])
                self.assertEqual(backend.s3.read_json(document_key), expected_document)
                stored_document = backend.s3.read_json(document_key)
                self.assertEqual(stored_document["expires_at"], stored_document["created_at"] + 300)
                self.assertEqual(backend.s3.written_keys(), [document_key])
                document_writes = backend.s3.calls_to("put_object", document_key)
                self.assertEqual(len(document_writes), 1)
                self.assertEqual(document_writes[0].params["ContentType"], "application/json")

                invocations = backend.lambda_client.invocations
                self.assertEqual(len(invocations), 1)
                invocation = invocations[0]
                expected_payload = {
                    "_async_worker": True,
                    "_worker_type": "photos",
                    "job_id": job_id,
                    "blog_url": BLOG_URL,
                }
                self.assertEqual(invocation.function_name, INVOKED_FUNCTION_ARN)
                self.assertEqual(invocation.invocation_type, "Event")
                self.assertEqual(invocation.payload, expected_payload)

                # 任務文件要先寫入，worker 才被派送
                self.assertLess(document_writes[0].sequence, invocation.sequence)
                self.assert_single_bucket(backend)

    # spectra-scenario: backend-photo-extraction / Reject a submission without a blog URL
    def test_reject_submission_without_blog_url(self):
        """沒帶、null 或空字串的 blog_url 都回 HTTP 400「缺少 blog_url 參數」，不寫入 S3，也不派送 worker"""
        requests = (
            ("with_download_action", {"action": "download"}),
            ("without_action", {}),
            # 需求內文：blog_url 是 null 或空字串也算缺少，回同一句訊息
            ("with_null_blog_url", {"action": "download", "blog_url": None}),
            ("with_empty_blog_url", {"action": "download", "blog_url": ""}),
        )
        for case_name, request_body in requests:
            with self.subTest(case_name=case_name):
                backend = install_backend_fakes(self)
                self.assertEqual(backend.s3.keys(), [])

                response = backend.request(request_body)

                self.assertEqual(response["statusCode"], 400)
                self.assertEqual(response_body(response), {"error": BLOG_URL_MISSING_ERROR})
                self.assertEqual(backend.s3.written_keys(), [])
                self.assertEqual(backend.s3.keys(), [])
                self.assertEqual(backend.lambda_client.invocations, [])

    # spectra-scenario: backend-photo-extraction / Reject a submission whose blog URL is not a single Naver blog article
    # spectra-scenario: backend-photo-extraction / Reject a submission whose blog URL is not a single Naver blog article / rejected blog URL values
    def test_reject_submission_whose_blog_url_is_not_a_single_naver_blog_article(self):
        """不是單篇 Naver 部落格文章的 blog_url 回 HTTP 400 與固定訊息，不寫入任何 S3 物件，也不派送 worker"""
        for case in REJECTED_BLOG_URL_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                self.assertEqual(backend.s3.keys(), [])

                response = backend.request({"action": "download", "blog_url": case.blog_url})

                self.assertEqual(response["statusCode"], 400)
                # 回應本文只有固定訊息，所以也不會帶回使用者送來的任何文字
                self.assertEqual(response_body(response), {"error": BLOG_URL_REJECTED_ERROR})
                self.assertEqual(backend.s3.written_keys(), [])
                self.assertEqual(backend.s3.keys(), [])
                self.assertEqual(backend.lambda_client.invocations, [])

    # 規格範例表以外的補充：依需求內文，不是字串的值回「不合格」的固定訊息，不是「缺少」的訊息，所以不標 spectra-scenario
    def test_reject_submission_whose_blog_url_is_not_a_string(self):
        """0、false、空清單這類不是字串的 blog_url，回不合格的固定訊息（以前會被當成缺少），一樣不寫入、不派送"""
        for blog_url in NON_STRING_BLOG_URL_VALUES:
            with self.subTest(blog_url=blog_url):
                backend = install_backend_fakes(self)
                self.assertEqual(backend.s3.keys(), [])

                response = backend.request({"action": "download", "blog_url": blog_url})

                self.assertEqual(response["statusCode"], 400)
                self.assertEqual(response_body(response), {"error": BLOG_URL_REJECTED_ERROR})
                self.assertEqual(backend.s3.written_keys(), [])
                self.assertEqual(backend.s3.keys(), [])
                self.assertEqual(backend.lambda_client.invocations, [])

    # spectra-scenario: backend-photo-extraction / Accept the spellings of a Naver blog article
    # spectra-scenario: backend-photo-extraction / Accept the spellings of a Naver blog article / accepted blog URL values
    def test_accept_the_spellings_of_a_naver_blog_article(self):
        """合格的網址寫法回 HTTP 202；任務文件與 worker 事件存的都是正規網址，使用者送來的寫法不會被保存"""
        for case in ACCEPTED_BLOG_URL_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                self.assertEqual(backend.s3.keys(), [])

                response = backend.request({"action": "download", "blog_url": case.blog_url})

                self.assertEqual(response["statusCode"], 202)
                job_id = response_body(response)["job_id"]
                document_key = results_key(job_id)
                self.assertEqual(response_body(response), {"job_id": job_id, "status": "processing"})
                self.assertEqual(backend.s3.written_keys(), [document_key])
                self.assertEqual(backend.s3.read_json(document_key)["blog_url"], case.stored_blog_url)

                invocations = backend.lambda_client.invocations
                self.assertEqual(len(invocations), 1)
                self.assertEqual(invocations[0].function_name, INVOKED_FUNCTION_ARN)
                self.assertEqual(invocations[0].invocation_type, "Event")
                self.assertEqual(
                    invocations[0].payload,
                    {
                        "_async_worker": True,
                        "_worker_type": "photos",
                        "job_id": job_id,
                        "blog_url": case.stored_blog_url,
                    },
                )
                self.assert_single_bucket(backend)

                # 派送出去的 worker 事件帶的是正規網址，所以交給擷取（瀏覽器第一個開啟）的也是它，
                # 使用者送來的手機版、大小寫不同等寫法都不會進到擷取
                backend.extraction.returns(case.stored_blog_url, image_urls=IMAGE_URLS)
                backend.run_dispatched_workers()
                self.assertEqual(backend.extraction.calls, [case.stored_blog_url])

    def test_boundary_blog_urls_have_the_listed_byte_lengths(self):
        """範例表的長度邊界資料自己要算對：差一個位元組，邊界就等於沒測到（2048 合格、2049 不合格）"""
        self.assertEqual(len(LONGEST_ACCEPTED_BLOG_URL.encode("utf-8")), 2048)
        self.assertEqual(len(TOO_LONG_BLOG_URL.encode("utf-8")), 2049)

    # spectra-scenario: backend-photo-extraction / Reject an unknown action
    def test_reject_unknown_action(self):
        """action 不在 download、status、package、package_status 之內時回 HTTP 400，已保存的任務不受影響"""
        backend = install_backend_fakes(self)
        stored_key = results_key(STORED_JOB_ID)
        stored_document = build_job_document(STORED_JOB_ID)
        backend.s3.seed_json(stored_key, stored_document)

        response = backend.request({"action": "zip"})

        self.assertEqual(response["statusCode"], 400)
        self.assertEqual(response_body(response), {"error": "未知的 action: zip"})
        self.assertEqual(backend.s3.written_keys(), [])
        self.assertEqual(backend.lambda_client.invocations, [])
        self.assertEqual(backend.s3.read_json(stored_key), stored_document)

    # spectra-scenario: backend-photo-extraction / Publish the extraction outcome
    # spectra-scenario: backend-photo-extraction / Publish the extraction outcome / extraction outcomes
    def test_publish_extraction_outcome(self):
        """提交後執行擷取 worker：任務的狀態與結果依擷取結果而定，其他欄位保留，updated_at 更新"""
        for case in EXTRACTION_CASES:
            with self.subTest(case_name=case.name):
                self.clock.set(SUBMIT_TIME)
                backend = install_backend_fakes(self)
                arrange_extraction(backend, case)
                job_id = self.submit_blog_url(backend)
                document_key = results_key(job_id)
                self.assertEqual(backend.s3.read_json(document_key)["status"], "processing")

                self.clock.set(WORKER_TIME)
                executed = backend.run_dispatched_workers()

                self.assertEqual(len(executed), 1)
                self.assertEqual(backend.extraction.calls, [BLOG_URL])
                expected_document = {
                    "job_id": job_id,
                    "status": case.status,
                    "blog_url": BLOG_URL,
                    "result": case.result,
                    "created_at": SUBMIT_TIME,
                    # 提交時會寫入 expires_at（建立時間加 300 秒），worker 更新結果時要保留它
                    "expires_at": SUBMIT_TIME + 300,
                    "updated_at": WORKER_TIME,
                }
                self.assertEqual(backend.s3.read_json(document_key), expected_document)
                for write in backend.s3.calls_to("put_object", document_key):
                    self.assertEqual(write.params["ContentType"], "application/json")
                self.assert_single_bucket(backend)

    # spectra-scenario: backend-photo-extraction / Run the extraction worker for an event without a worker type
    def test_run_extraction_worker_for_event_without_worker_type(self):
        """事件有 _async_worker 但沒有 _worker_type 時，仍交給擷取 worker 處理，任務不再是 processing"""
        backend = install_backend_fakes(self)
        stored_key = results_key(STORED_JOB_ID)
        backend.s3.seed_json(stored_key, build_job_document(STORED_JOB_ID))
        backend.extraction.returns(BLOG_URL, image_urls=IMAGE_URLS[:1], elapsed_time=RAW_ELAPSED_TIME)

        backend.handle_event({"_async_worker": True, "job_id": STORED_JOB_ID, "blog_url": BLOG_URL})

        self.assertEqual(backend.extraction.calls, [BLOG_URL])
        self.assertNotEqual(backend.s3.read_json(stored_key)["status"], "processing")
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-photo-extraction / Store the extraction log for every outcome
    def test_store_extraction_log_for_every_outcome(self):
        """不論擷取完成或拋出例外，worker 都把 log 存成只有 job_id 與 logs 的文件，logs 至少一筆"""
        for case in (TWO_URLS_CASE, EXCEPTION_CASE):
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                arrange_extraction(backend, case)
                job_id = self.submit_blog_url(backend)

                backend.run_dispatched_workers()

                log_key = logs_key(job_id)
                stored_log = backend.s3.read_json(log_key)
                self.assertEqual(set(stored_log), {"job_id", "logs"})
                self.assertEqual(stored_log["job_id"], job_id)
                self.assertIsInstance(stored_log["logs"], list)
                self.assertGreaterEqual(len(stored_log["logs"]), 1)
                log_writes = backend.s3.calls_to("put_object", log_key)
                self.assertEqual(len(log_writes), 1)
                self.assertEqual(log_writes[0].params["ContentType"], "application/json")
                self.assert_single_bucket(backend)

    # spectra-scenario: backend-photo-extraction / Skip a job that no longer exists
    def test_skip_job_that_no_longer_exists(self):
        """任務文件已經不存在時，worker 不擷取、不寫任何 S3 物件（任務文件與 log 都不寫），只在標準輸出印一行略過紀錄"""
        backend = install_backend_fakes(self)
        self.assertEqual(backend.s3.keys(), [])
        event = {
            "_async_worker": True,
            "_worker_type": "photos",
            "job_id": GONE_JOB_ID,
            "blog_url": BLOG_URL,
        }

        with contextlib.redirect_stdout(io.StringIO()) as output:
            backend.handle_event(event)

        # 任務不存在時 worker 不擷取，省掉一次瀏覽器啟動
        self.assertEqual(backend.extraction.calls, [])
        # 沒有寫入任何物件：不重新建立任務文件，也不保存 log（保存會蓋掉前一次執行留下的 log）
        self.assertEqual(backend.s3.written_keys(), [])
        self.assertEqual(backend.s3.keys(), [])
        self.assertNotIn(results_key(GONE_JOB_ID), backend.s3.keys())
        self.assertNotIn(logs_key(GONE_JOB_ID), backend.s3.keys())
        # 標準輸出剛好一行 extraction_skipped，內容只有事件名稱、任務 ID 與原因
        skipped_entries = [json.loads(line) for line in event_json_lines(output.getvalue(), SKIPPED_EVENT)]
        self.assertEqual(
            skipped_entries,
            [{"event": SKIPPED_EVENT, "job_id": GONE_JOB_ID, "reason": SKIPPED_REASON_JOB_NOT_PROCESSING}],
        )
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-photo-extraction / Query a stored regular job
    # spectra-scenario: backend-photo-extraction / Query a stored regular job / stored states
    def test_query_stored_regular_job(self):
        """查詢已保存的一般任務：回應的狀態碼與 body 依任務狀態而定，而且完全不寫入 S3"""
        for case in STORED_STATE_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                stored_key = results_key(STORED_JOB_ID)
                stored_document = build_job_document(STORED_JOB_ID, case.status, case.result)
                backend.s3.seed_json(stored_key, stored_document)

                response = backend.request({"action": "status", "job_id": STORED_JOB_ID})

                self.assertEqual(response["statusCode"], case.http_status)
                self.assertEqual(response_body(response), case.body)
                self.assertEqual(backend.s3.written_keys(), [])
                self.assertEqual(backend.lambda_client.invocations, [])
                self.assertEqual(backend.s3.read_json(stored_key), stored_document)
                self.assert_single_bucket(backend)

    # spectra-scenario: backend-photo-extraction / Reject a status query without a job ID
    def test_reject_status_query_without_job_id(self):
        """狀態查詢沒帶 job_id 時回 HTTP 400，已保存的任務不受影響"""
        backend = install_backend_fakes(self)
        stored_key = results_key(STORED_JOB_ID)
        stored_document = build_job_document(STORED_JOB_ID)
        backend.s3.seed_json(stored_key, stored_document)

        response = backend.request({"action": "status"})

        self.assertEqual(response["statusCode"], 400)
        self.assertEqual(response_body(response), {"error": "缺少 job_id 參數"})
        self.assertEqual(backend.s3.written_keys(), [])
        self.assertEqual(backend.s3.read_json(stored_key), stored_document)

    # spectra-scenario: backend-photo-extraction / Report an unknown job
    def test_report_unknown_job(self):
        """S3 回報任務文件不存在（NoSuchKey）時，狀態查詢回 HTTP 404"""
        backend = install_backend_fakes(self)
        self.assertEqual(backend.s3.keys(), [])

        response = backend.request({"action": "status", "job_id": MISSING_JOB_ID})

        self.assertEqual(response["statusCode"], 404)
        self.assertEqual(response_body(response), {"error": "任務不存在"})
        self.assertEqual(len(backend.s3.calls_to("get_object", results_key(MISSING_JOB_ID))), 1)
        self.assertEqual(backend.s3.written_keys(), [])
        self.assert_single_bucket(backend)

    # spectra-scenario: backend-photo-extraction / Propagate an S3 error other than a missing job
    def test_propagate_s3_error_other_than_missing_job(self):
        """讀取任務文件得到 AccessDenied 時，錯誤要往外拋，不能被當成任務不存在，也不寫入 S3"""
        backend = install_backend_fakes(self)
        locked_key = results_key(LOCKED_JOB_ID)
        backend.s3.seed_json(locked_key, build_job_document(LOCKED_JOB_ID))
        backend.s3.fail("get_object", locked_key, "AccessDenied", 403)

        with self.assertRaises(ClientError) as raised:
            backend.request({"action": "status", "job_id": LOCKED_JOB_ID})

        self.assertEqual(raised.exception.response["Error"]["Code"], "AccessDenied")
        self.assertEqual(backend.s3.written_keys(), [])
        self.assert_single_bucket(backend)


if __name__ == "__main__":
    unittest.main()
