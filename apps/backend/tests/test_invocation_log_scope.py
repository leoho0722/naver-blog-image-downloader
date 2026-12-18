"""每次呼叫只留下自己的 log：驗證 spec backend-api-routes、backend-image-packaging 與 backend-job-service 的「log 不跨呼叫累積」需求。

後端把 debug_print、log_entry、log_event 的紀錄收進同一份模組層級的清單（helper.get_logs 取得的那份）。
Lambda 的執行環境會被重複使用，所以三支函式（照片函式、打包服務、任務服務）的入口都要在每次呼叫一開始就清空這份清單，
否則前一次呼叫（甚至是上一個使用者的請求）留下的紀錄，會一直累積並混進下一次呼叫的紀錄裡。

測試在同一個測試行程裡，對同一個入口連續送出多個呼叫，用來代表「同一個執行環境被重複使用」。
「只剩最後一次呼叫的紀錄」以兩點判斷，而不是寫死每個請求記幾筆：
- 沒有任何一筆紀錄提到前面呼叫用到的識別碼
- 筆數和「只送最後那個呼叫」時相同（照片函式才需要；打包服務的最後一個呼叫本來就不留紀錄）

任務服務的情境更單純：前面的紀錄是測試在呼叫入口之前自己記下的，所以只確認呼叫之後那筆紀錄已經不在 log list 裡，
不管入口收到的是什麼事件，也不管它返回或拋出例外。

涵蓋五個情境：
- backend-api-routes：照片函式的紀錄不跨呼叫累積（範例表三種前面的呼叫：轉送 POST /api/photos、未知路由、打包 worker 事件），
  以及擷取 worker 的 log 只有 worker 自己的紀錄
- backend-image-packaging：打包服務的紀錄不跨呼叫累積（範例表三種前面的呼叫，含 POST /api/packages），
  以及打包 worker 的 log 只有 worker 自己的紀錄
- backend-job-service：任務服務的入口一開始就清掉呼叫之前已經記下的紀錄（任務服務沒有背景 worker，所以沒有 worker log 的情境）

照片函式只把 POST /api/photos 原樣轉給任務服務，所以照片函式的兩個測試把任務服務換成替身
（flow_wiring.stand_in_for_job_service_http_events）：HTTP 事件一律回 HTTP 202，內部請求照常交給真的任務服務入口。
這樣記下幾筆紀錄只取決於照片函式自己，不會被任務服務處理提交時記的東西影響。

照片函式的入口一開始會用 helper.debug_print 記一筆事件摘要，不記事件本身：摘要只有 POST 這類方法與路徑，
或背景 worker 事件的類型與識別碼（job_id、package_id），不含本文、標頭與帳號 ID 等其他欄位
（規則與測試見 tests/test_debug_output_scope.py）。所以這裡說「前面的呼叫記下的紀錄」，指的是這筆事件摘要加上
轉送、忽略 worker 事件時另外記的紀錄，不是整個事件。

S3、Lambda、擷取與圖片下載都是記憶體替身，不會連到真正的 AWS，也不會連到 Naver。
"""

import contextlib
import io
import json
import unittest
from typing import Any

from botocore.exceptions import ClientError
from flow_fakes import api_request, response_body
from flow_wiring import (
    EXTRACTION_FUNCTION_NAME,
    JOB_SERVICE_FUNCTION_NAME,
    Backend,
    Entry,
    install_backend_fakes,
    job_service_context,
    packager_context,
    stand_in_for_job_service_http_events,
)

import helper
import job_service_app
import packager_app

# 任務 A 的 job_id：打包服務的測試用它，前面的呼叫都帶它，最後留下的紀錄裡不該再出現；
# 刻意取成不會出現在其他欄位裡的名稱，避免誤判
JOB_A_ID = "alpha-job-7f3a9c"
# 照片函式測試用的 Idempotency-Key A（小寫 UUID，版本 4、變體 8）：前面的呼叫都用它，最後留下的紀錄裡不該再出現；
# 擷取 worker 的測試裡，它是事先提交的任務 A 的 job_id。和 B 互相不是對方的一部分
IDEMPOTENCY_KEY_A = "00000000-0000-4000-8000-0000000000a1"
# 照片函式測試用的 Idempotency-Key B（小寫 UUID，版本 4、變體 8）：最後一個呼叫（或擷取 worker 開始之前轉送的請求）用它
IDEMPOTENCY_KEY_B = "00000000-0000-4000-8000-0000000000b2"
# 打包服務忽略事件的測試所用的另一個任務 ID：事件只帶它，S3 裡沒有這個任務
OTHER_JOB_ID = "other-job"
# 不存在的打包 ID：打包服務的最後一個呼叫查詢它，S3 裡沒有這個打包
MISSING_PACKAGE_ID = "unknown-package"
# 事先保存或提交的任務所屬的部落格文章網址，也是擷取替身要回傳結果的網址
BLOG_URL = "https://blog.naver.com/user/1"
# 事先保存的任務建立的時間（UTC 秒）
JOB_CREATED_AT = 1_699_999_000
# 已完成任務保存的三個圖片網址，主機都在核准清單內，所以打包 worker 可以下載
IMAGE_URLS = [
    "https://postfiles.pstatic.net/blog/a.jpg?type=w3840",
    "https://postfiles.pstatic.net/blog/b.jpg?type=w3840",
    "https://postfiles.pstatic.net/blog/c.jpg?type=w3840",
]
# 上面三個網址各自回傳的圖片內容，彼此不同
IMAGE_CONTENTS = [b"image-a", b"image-b", b"image-c"]
# 忽略 worker 事件時印出的那一行紀錄的事件名稱；打包服務的紀錄裡不該再出現它
IGNORED_EVENT = "worker_event_ignored"
# 情境裡「三個 POST /api/photos 請求」的請求數量
FORWARDED_REQUEST_COUNT = 3
# 不存在的任務 ID：任務服務的測試要它的 get 回「任務不存在」，S3 裡沒有這個任務
MISSING_JOB_ID = "missing"
# 任務服務的測試在呼叫入口之前先記下的那筆紀錄的訊息：呼叫之後，log list 裡不該再有它
EARLIER_ENTRY_MESSAGE = "earlier-entry"


def job_results_key(job_id: str) -> str:
    """回傳任務文件在 S3 的位置"""
    return f"jobs/{job_id}/{job_id}_results.json"


def extraction_log_key(job_id: str) -> str:
    """回傳擷取 worker 執行 log 在 S3 的位置"""
    return f"jobs/{job_id}/{job_id}_logs.json"


def package_log_key(package_id: str) -> str:
    """回傳打包 worker 執行 log 在 S3 的位置（和打包文件放在同一個 packages/ 資料夾）"""
    return f"packages/{package_id}/{package_id}_logs.json"


def seed_completed_job(backend: Backend, job_id: str):
    """事先在 S3 放入一個已完成的一般任務，保存了三個圖片網址"""
    backend.s3.seed_json(
        job_results_key(job_id),
        {
            "job_id": job_id,
            "status": "completed",
            "blog_url": BLOG_URL,
            "result": {
                "total_images": len(IMAGE_URLS),
                "successful_downloads": len(IMAGE_URLS),
                "failure_downloads": 0,
                "image_urls": IMAGE_URLS,
                "errors": [],
                "elapsed_time": 0.5,
            },
            "created_at": JOB_CREATED_AT,
        },
    )


def serve_images(backend: Backend):
    """安排圖片下載替身：三個圖片網址各自回傳對應的內容"""
    for image_url, content in zip(IMAGE_URLS, IMAGE_CONTENTS, strict=True):
        backend.images.serve(image_url, content)


def call_packager(event: Any) -> Any:
    """把事件直接交給打包服務的入口，用打包服務自己的 Lambda context，回傳入口的回傳值"""
    return packager_app.lambda_handler(event, packager_context())


def call_job_service(event: Any) -> Any:
    """把事件直接交給任務服務的入口，用任務服務自己的 Lambda context，回傳入口的回傳值"""
    return job_service_app.lambda_handler(event, job_service_context())


def quiet_stdout():
    """回傳一個把標準輸出吞掉的環境：忽略 worker 事件時一定會印出一行 JSON，吞掉才不會洗版測試輸出"""
    return contextlib.redirect_stdout(io.StringIO())


def entries_mentioning(logs: list[dict], identifier: str) -> list[str]:
    """列出提到指定識別碼的紀錄：每筆紀錄先轉成 JSON 文字再檢查，所以識別碼出現在任何欄位、任何深度都找得到"""
    texts = [json.dumps(entry, ensure_ascii=False) for entry in logs]
    return [text for text in texts if identifier in text]


def entries_with_event(logs: list[dict], event_name: str) -> list[dict]:
    """列出 event 欄位等於指定名稱的紀錄"""
    return [entry for entry in logs if entry.get("event") == event_name]


class LogScopeTestCase(unittest.TestCase):
    """三支函式的 log 範圍測試共用的準備與檢查"""

    def setUp(self):
        """每個測試開始時清空收集的 log，結束時再清一次，避免 log 殘留到其他測試"""
        helper.clear_logs()
        self.addCleanup(helper.clear_logs)

    def assert_no_entry_mentions(self, logs: list[dict], identifier: str, meaning: str):
        """檢查沒有任何一筆紀錄提到指定的識別碼；失敗時訊息會列出提到它的紀錄

        Args:
            logs: 要檢查的紀錄列表
            identifier: 不該出現的識別碼
            meaning: 這個識別碼代表什麼（例如「任務 A 的 job_id」），寫進失敗訊息
        """
        self.assertEqual(entries_mentioning(logs, identifier), [], f"紀錄裡不該出現{meaning}「{identifier}」")

    def assert_stored_log(self, backend: Backend, key: str, id_field: str, owner_id: str) -> list[dict]:
        """檢查 S3 上的 worker log 文件格式正確，回傳裡面的紀錄列表

        文件只有兩個欄位：識別碼欄位與 logs。擷取 log 的識別碼欄位是 job_id（放任務 ID），
        打包 log 的識別碼欄位是 package_id（放打包 ID）。logs 是列表而且至少一筆。
        文件不存在時 read_json 會直接拋出 KeyError，測試就失敗。

        Args:
            backend: 接上替身的後端
            key: log 文件在 S3 的位置
            id_field: log 文件裡識別碼欄位的名稱（擷取 log 是 job_id，打包 log 是 package_id）
            owner_id: 識別碼欄位應該記載的值

        Returns:
            log 文件裡的紀錄列表
        """
        stored_log = backend.s3.read_json(key)
        self.assertEqual(set(stored_log), {id_field, "logs"})
        self.assertEqual(stored_log[id_field], owner_id)
        self.assertIsInstance(stored_log["logs"], list)
        self.assertGreaterEqual(len(stored_log["logs"]), 1)
        return stored_log["logs"]


class PhotoFunctionLogScopeTest(LogScopeTestCase):
    """照片函式（app.lambda_handler）：每次呼叫只留下這一次呼叫的紀錄，擷取 worker 的 log 只有 worker 自己的紀錄"""

    # 任務服務替身收到的 HTTP 事件清單；只由 install_backend_with_job_service_stand_in 設定，還沒設定時是 None
    forwarded_events: list[dict] | None = None

    def install_backend_with_job_service_stand_in(self) -> Backend:
        """建立接好替身的後端，把任務服務換成只回 HTTP 202 的替身，並把替身收到的事件清單存進 self.forwarded_events

        forward_submission 要讀這份清單，所以會呼叫它的測試一律用這個方法建立後端，不要自己呼叫 install_backend_fakes。

        Returns:
            接好替身的後端
        """
        backend = install_backend_fakes(self)
        self.forwarded_events = stand_in_for_job_service_http_events(backend)
        return backend

    def forward_submission(self, backend: Backend, idempotency_key: str):
        """經照片函式送出一個帶指定 Idempotency-Key 的 POST /api/photos，確認任務服務替身的 HTTP 202 原樣回來

        範例表第 1 列的請求，也是每個情境最後一個呼叫（帶 key B）、取得基準筆數的呼叫。
        照片函式不讀本文與標頭，轉送時把整個事件交給任務服務替身；替身對 HTTP 事件一律回 HTTP 202，
        並把收到的事件記進 self.forwarded_events（stand_in_for_job_service_http_events 的回傳值），這裡確認標頭與本文沒有被改動。
        後端要用 install_backend_with_job_service_stand_in 建立，否則失敗訊息會指出這一點。

        Args:
            backend: 接上替身的後端
            idempotency_key: 請求的 Idempotency-Key 標頭的值
        """
        self.assertIsNotNone(
            self.forwarded_events,
            "先以 install_backend_with_job_service_stand_in 建立後端，才有任務服務替身收到的事件清單",
        )
        received_before = len(self.forwarded_events)
        response = backend.request({"blog_url": BLOG_URL}, headers={"Idempotency-Key": idempotency_key})
        self.assertEqual(response["statusCode"], 202)
        # 任務服務替身剛好多收到一個 HTTP 事件，就是照片函式原封不動轉來的這個請求
        self.assertEqual(len(self.forwarded_events), received_before + 1)
        forwarded = self.forwarded_events[-1]
        self.assertEqual(forwarded["headers"], {"Idempotency-Key": idempotency_key})
        self.assertEqual(json.loads(forwarded["body"]), {"blog_url": BLOG_URL})

    def forward_three_submissions_with_key_a(self, backend: Backend):
        """範例表第 1 列：三個帶 key A、本文是 {"blog_url": "https://blog.naver.com/user/1"} 的 POST /api/photos，每個都回 HTTP 202"""
        for _ in range(FORWARDED_REQUEST_COUNT):
            self.forward_submission(backend, IDEMPOTENCY_KEY_A)

    def send_unknown_route_request(self, backend: Backend):
        """範例表第 2 列：POST /api/unknown，body 是 {"job_id": A}，找不到路由回 HTTP 404"""
        response = backend.request({"job_id": IDEMPOTENCY_KEY_A}, path="/api/unknown")
        self.assertEqual(response["statusCode"], 404)

    def send_package_worker_event(self, backend: Backend):
        """範例表第 3 列：_worker_type 是 package 的 worker 事件，帶 A 當 job_id；照片函式忽略它，沒有回傳值

        一定要用 handle_event_at 指定照片函式的入口：handle_event 看到 _worker_type 是 package 的 worker 事件，
        會照正式環境的流向改交給打包服務的入口，那樣就不是在測照片函式了。
        """
        event = {"_async_worker": True, "_worker_type": "package", "job_id": IDEMPOTENCY_KEY_A}
        result = backend.handle_event_at(Entry.PHOTO, event)
        self.assertIsNone(result)

    def submit_job_a_without_running_its_worker(self, backend: Backend):
        """經任務服務的入口提交任務 A（帶 key A 的 POST /api/photos），擷取 worker 只派送、還沒執行

        不經照片函式：照片函式的轉送在這個測試裡會被替身接走，不會建立任務。任務服務建立一般任務、
        派送擷取 worker（Lambda 替身記下這次非同步呼叫），之後由 run_dispatched_workers 執行。
        """
        event = api_request(
            {"blog_url": BLOG_URL},
            path="/api/photos",
            method="POST",
            headers={"Idempotency-Key": IDEMPOTENCY_KEY_A},
        )
        response = backend.handle_event_at(Entry.JOB_SERVICE, event)
        self.assertEqual(response["statusCode"], 202)
        self.assertEqual(response_body(response), {"job_id": IDEMPOTENCY_KEY_A, "status": "processing"})

    # spectra-scenario: backend-api-routes / Do not carry entries across invocations
    # spectra-scenario: backend-api-routes / Do not carry entries across invocations / earlier invocations
    def test_do_not_carry_entries_across_invocations(self):
        """前面的呼叫之後再送帶 key B 的 POST /api/photos：紀錄沒有提到 key A，筆數和只送這個請求時相同

        範例表三種前面的呼叫各跑一個子測試，每個子測試都重新安裝替身與任務服務替身（HTTP 事件一律回 HTTP 202）、重新清空 log。
        三種前面的呼叫各會記一筆事件摘要（方法與路徑，或 worker 事件的類型與 job_id）：轉送的另記一筆 submission_forward，
        忽略 worker 事件的另記一筆 worker_event_ignored，找不到路由的只有摘要。
        先清空 log 再只送帶 key B 的請求，取得基準筆數；再清空一次，送出前面的呼叫與同一個請求，和基準比較。
        前面的呼叫送完之後，先確認它們確實記下了紀錄，「筆數相同」的比較才擋得住跨呼叫累積：入口現在只記事件摘要，
        轉送與找不到路由的呼叫不再記下標頭與本文，所以不一定有提到 key A 的紀錄，「沒有 key A」只是補充檢查，
        真正擋住累積的是筆數比較（前面的呼叫留下任何一筆，筆數就會多於基準）。
        """
        earlier_invocations = (
            ("three_submissions", self.forward_three_submissions_with_key_a),
            ("unknown_route", self.send_unknown_route_request),
            ("package_worker_event", self.send_package_worker_event),
        )
        for earlier_name, send_earlier_invocations in earlier_invocations:
            with self.subTest(earlier=earlier_name):
                backend = self.install_backend_with_job_service_stand_in()

                helper.clear_logs()
                with quiet_stdout():
                    self.forward_submission(backend, IDEMPOTENCY_KEY_B)
                baseline_count = len(helper.get_logs())
                # 基準筆數一定要大於 0，否則「筆數相同」的比較什麼都證明不了
                self.assertGreater(baseline_count, 0)

                helper.clear_logs()
                with quiet_stdout():
                    send_earlier_invocations(backend)
                    self.assertGreater(len(helper.get_logs()), 0, "前面的呼叫應該記下了紀錄")
                    self.forward_submission(backend, IDEMPOTENCY_KEY_B)
                logs = helper.get_logs()

                self.assert_no_entry_mentions(logs, IDEMPOTENCY_KEY_A, "Idempotency-Key A")
                self.assertEqual(len(logs), baseline_count, "筆數應該和只送帶 key B 的請求時相同")

    # spectra-scenario: backend-api-routes / Store only the worker's own entries in the extraction log
    def test_store_only_the_workers_own_entries_in_the_extraction_log(self):
        """先提交任務 A（worker 還沒執行），經照片函式轉送三個帶 key B 的請求，再執行任務 A 的擷取 worker：log 沒有 key B

        任務 A 經任務服務的入口建立並派送；任務服務替身對 HTTP 事件回 HTTP 202，內部請求（claim、save_extraction_log、
        complete、fail）照常交給真的任務服務，所以 worker 能認領任務、寫回結果與保存 log。
        擷取替身要先安排好結果，否則替身在測試結束時會檢查失敗。worker 送給任務服務的 save_extraction_log 請求，
        就是它的擷取 log：直接檢查請求帶的 logs，再確認存進 S3 的是同一份。
        """
        backend = self.install_backend_with_job_service_stand_in()
        backend.extraction.returns(BLOG_URL, image_urls=IMAGE_URLS[:1])
        helper.clear_logs()

        with quiet_stdout():
            self.submit_job_a_without_running_its_worker(backend)
            for _ in range(FORWARDED_REQUEST_COUNT):
                self.forward_submission(backend, IDEMPOTENCY_KEY_B)
            executed = backend.run_dispatched_workers()

        # 執行的非同步呼叫有兩個：任務服務派送的擷取 worker（以照片函式的名稱呼叫），以及 worker 寫回結果時送給任務服務的 complete
        self.assertEqual(
            [invocation.function_name for invocation in executed],
            [EXTRACTION_FUNCTION_NAME, JOB_SERVICE_FUNCTION_NAME],
        )
        self.assertEqual([invocation.payload.get("op") for invocation in executed], [None, "complete"])
        self.assertEqual([invocation.payload["job_id"] for invocation in executed], [IDEMPOTENCY_KEY_A] * 2)
        self.assertEqual(backend.extraction.calls, [BLOG_URL])
        log_requests = [
            call
            for call in backend.lambda_client.sync_invocations
            if call.function_name == JOB_SERVICE_FUNCTION_NAME and call.payload.get("op") == "save_extraction_log"
        ]
        self.assertEqual(len(log_requests), 1)
        self.assertEqual(log_requests[0].payload["job_id"], IDEMPOTENCY_KEY_A)
        logs = log_requests[0].payload["logs"]
        self.assertGreaterEqual(len(logs), 1)
        # log 裡要有任務 A 自己的紀錄（worker 呼叫任務服務時留下的），下面「沒有 key B」的檢查才不會因為 log 是空的而空過
        self.assertNotEqual(entries_mentioning(logs, IDEMPOTENCY_KEY_A), [], "擷取 log 應該有任務 A 自己的紀錄")
        self.assert_no_entry_mentions(logs, IDEMPOTENCY_KEY_B, "Idempotency-Key B")
        # 任務服務存進 S3 的就是 worker 送來的那一份 log
        stored_logs = self.assert_stored_log(
            backend, extraction_log_key(IDEMPOTENCY_KEY_A), id_field="job_id", owner_id=IDEMPOTENCY_KEY_A
        )
        self.assertEqual(stored_logs, logs)


class PackagingServiceLogScopeTest(LogScopeTestCase):
    """打包服務（packager_app.lambda_handler）：每次呼叫只留下這一次呼叫的紀錄，打包 worker 的 log 只有 worker 自己的紀錄"""

    def request_package_for_job_a(self, backend: Backend) -> list[str]:
        """範例表第 1 列：request_package 任務 A、indices 為 [0]，建立打包 P（worker 只派送、不執行）

        Returns:
            這個呼叫建立的打包 ID 列表，只有打包 P 一個
        """
        result = call_packager({"op": "request_package", "job_id": JOB_A_ID, "indices": [0]})
        self.assertTrue(result["ok"])
        self.assertFalse(result["cached"])
        return [result["package"]["package_id"]]

    def send_ignored_photos_worker_event(self, backend: Backend) -> list[str]:
        """範例表第 2 列：_worker_type 是 photos 的 worker 事件，帶任務 A 的 job_id；打包服務忽略它，沒有回傳值

        Returns:
            這個呼叫建立的打包 ID 列表，一定是空的（它不建立打包）
        """
        event = {"_async_worker": True, "_worker_type": "photos", "job_id": JOB_A_ID}
        self.assertIsNone(call_packager(event))
        return []

    def post_package_route_for_job_a(self, backend: Backend) -> list[str]:
        """範例表第 3 列：POST /api/packages，body 是任務 A 的 job_id 與 indices 為 [0]，建立打包 P（worker 只派送、不執行）

        API Gateway 的 HTTP 事件交給打包服務的入口，由打包路由處理；入口一開始就清空 log list，
        所以呼叫返回後，log list 裡都是這次呼叫留下的紀錄。先確認這次呼叫確實記錄了提到打包 P 的訊息，
        之後「後面的呼叫已經把它清掉」的檢查才有意義，不會因為一開始就沒有記進去而空過。

        Returns:
            這個呼叫建立的打包 ID 列表，只有打包 P 一個
        """
        event = api_request({"job_id": JOB_A_ID, "indices": [0]}, path="/api/packages", method="POST")
        response = backend.handle_event_at(Entry.PACKAGER, event)
        self.assertEqual(response["statusCode"], 202)
        package_id = response_body(response)["package_id"]
        self.assertNotEqual(entries_mentioning(helper.get_logs(), package_id), [], "這次呼叫應該記下提到打包 P 的訊息")
        return [package_id]

    # spectra-scenario: backend-image-packaging / Do not carry entries across invocations
    # spectra-scenario: backend-image-packaging / Do not carry entries across invocations / earlier invocations
    def test_do_not_carry_entries_across_invocations(self):
        """前面的呼叫之後再查詢不存在的打包：紀錄沒有提到任務 A 的 job_id 與先前建立的 package_id，也沒有忽略事件的紀錄

        範例表三種前面的呼叫各跑一個子測試，每個子測試都重新安裝替身、重新放入任務 A、重新清空 log。
        最後的呼叫是 get_package 查詢 unknown-package；它本身不留下紀錄，所以不比較筆數。
        """
        earlier_invocations = (
            ("request_package", self.request_package_for_job_a),
            ("ignored_photos_worker_event", self.send_ignored_photos_worker_event),
            ("post_package_route", self.post_package_route_for_job_a),
        )
        for earlier_name, send_earlier_invocation in earlier_invocations:
            with self.subTest(earlier=earlier_name):
                backend = install_backend_fakes(self)
                seed_completed_job(backend, JOB_A_ID)
                helper.clear_logs()

                with quiet_stdout():
                    created_package_ids = send_earlier_invocation(backend)
                    last_result = call_packager({"op": "get_package", "package_id": MISSING_PACKAGE_ID})
                logs = helper.get_logs()

                self.assertFalse(last_result["ok"])
                self.assertEqual(last_result["error"]["code"], "not_found")
                self.assert_no_entry_mentions(logs, JOB_A_ID, "任務 A 的 job_id")
                for package_id in created_package_ids:
                    self.assert_no_entry_mentions(logs, package_id, "先前建立的 package_id")
                self.assertEqual(entries_with_event(logs, IGNORED_EVENT), [], f"紀錄裡不該有 {IGNORED_EVENT}")

    # spectra-scenario: backend-image-packaging / Store only the worker's own entries in the package log
    def test_store_only_the_workers_own_entries_in_the_package_log(self):
        """request_package 建立打包 P、忽略一個不相干的 photos 事件，再執行打包 worker：log 沒有那個事件留下的紀錄

        被忽略的事件帶 other-job，直接交給打包服務的入口；打包 worker 由 run_dispatched_workers 執行，
        因為 request_package 派送的非同步呼叫，目標就是打包服務自己的函式 ARN。
        """
        backend = install_backend_fakes(self)
        seed_completed_job(backend, JOB_A_ID)
        serve_images(backend)
        helper.clear_logs()

        with quiet_stdout():
            created = call_packager({"op": "request_package", "job_id": JOB_A_ID, "indices": [0]})
            ignored = call_packager({"_async_worker": True, "_worker_type": "photos", "job_id": OTHER_JOB_ID})
            executed = backend.run_dispatched_workers()

        self.assertTrue(created["ok"])
        package_id = created["package"]["package_id"]
        self.assertIsNone(ignored)
        self.assertEqual(len(executed), 1)
        self.assertEqual(executed[0].payload["package_id"], package_id)
        logs = self.assert_stored_log(backend, package_log_key(package_id), id_field="package_id", owner_id=package_id)
        # log 裡要有打包 P 自己的紀錄（worker 開始打包時寫的），下面「沒有 other-job」的檢查才不會因為 log 是空的而空過
        self.assertNotEqual(entries_mentioning(logs, package_id), [], "打包 log 應該有打包 P 自己的紀錄")
        self.assert_no_entry_mentions(logs, OTHER_JOB_ID, "被忽略事件的 job_id")
        self.assertEqual(entries_with_event(logs, IGNORED_EVENT), [], f"打包 log 裡不該有 {IGNORED_EVENT}")


class JobServiceLogScopeTest(LogScopeTestCase):
    """任務服務（job_service_app.lambda_handler）：呼叫之前記下的紀錄，不會留到呼叫之後"""

    def record_earlier_entry(self):
        """在呼叫入口之前，先記下一筆訊息是 earlier-entry 的紀錄，並確認它真的在 log list 裡

        紀錄的訊息放在 message 欄位（debug_print 記下的是 timestamp 與 message）。
        先確認它在，呼叫之後「它不在了」才有意義，不會因為一開始就沒記進去而空過。
        """
        helper.debug_print(EARLIER_ENTRY_MESSAGE)
        messages = [entry.get("message") for entry in helper.get_logs()]
        self.assertIn(EARLIER_ENTRY_MESSAGE, messages, "呼叫入口之前，那筆紀錄應該已經在 log list 裡")

    def assert_earlier_entry_dropped(self):
        """檢查 log list 裡沒有訊息是 earlier-entry 的紀錄，而且任何欄位都沒有提到它"""
        logs = helper.get_logs()
        messages = [entry.get("message") for entry in logs]
        self.assertNotIn(EARLIER_ENTRY_MESSAGE, messages, "呼叫之前記下的紀錄應該已被清掉")
        self.assert_no_entry_mentions(logs, EARLIER_ENTRY_MESSAGE, "呼叫之前記下的紀錄訊息")

    # spectra-scenario: backend-job-service / Drop entries recorded before the invocation
    def test_drop_entries_recorded_before_the_invocation(self):
        """先記下 earlier-entry，再處理 get 不存在的任務 missing：返回之後，log list 裡沒有 earlier-entry"""
        install_backend_fakes(self)
        self.record_earlier_entry()

        with quiet_stdout():
            result = call_job_service({"op": "get", "job_id": MISSING_JOB_ID})

        # 確認入口真的處理了這個請求（回任務不存在），而不是在更早的地方就結束
        self.assertFalse(result["ok"])
        self.assertEqual(result["error"]["code"], "not_found")
        self.assert_earlier_entry_dropped()

    # spectra-scenario: backend-job-service / Drop entries recorded before the invocation
    def test_drop_entries_whatever_the_event_is(self):
        """不管事件是什麼（任務請求、空物件、不是物件、背景 worker 事件），入口一開始都先清掉先前記下的紀錄

        每個事件各跑一個子測試，都重新安裝替身、重新清空 log；這些事件都不會讓入口拋出例外。
        """
        events = (
            ("task_request", {"op": "get", "job_id": MISSING_JOB_ID}),
            ("empty_object", {}),
            ("string_instead_of_object", "get"),
            ("worker_event", {"_async_worker": True, "_worker_type": "photos", "job_id": OTHER_JOB_ID}),
        )
        for case_name, event in events:
            with self.subTest(case_name=case_name):
                install_backend_fakes(self)
                helper.clear_logs()
                self.record_earlier_entry()

                with quiet_stdout():
                    call_job_service(event)

                self.assert_earlier_entry_dropped()

    # spectra-scenario: backend-job-service / Drop entries recorded before the invocation
    def test_drop_entries_when_the_invocation_raises(self):
        """入口以例外結束（讀任務時 S3 回 AccessDenied）：先前記下的 earlier-entry 也已經被清掉"""
        backend = install_backend_fakes(self)
        backend.s3.fail("get_object", job_results_key(MISSING_JOB_ID), "AccessDenied", 403)
        self.record_earlier_entry()

        with quiet_stdout(), self.assertRaises(ClientError):
            call_job_service({"op": "get", "job_id": MISSING_JOB_ID})

        self.assert_earlier_entry_dropped()


if __name__ == "__main__":
    unittest.main()
