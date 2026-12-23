"""照片函式入口測試：驗證 spec backend-photo-extraction 的需求「The photo function runs only the extraction worker」

照片函式（app.lambda_handler）不服務任何 API 路由，只執行擷取 worker。每次呼叫一開始先清空收集的 log，
再以 helper.debug_print 記一行事件摘要（摘要的規則與測試見 tests/test_debug_output_scope.py），然後：
- 帶 _async_worker 的事件交給 workers.dispatch，只執行 photos worker，其他 worker 類型忽略並印 worker_event_ignored
- 其他事件（HTTP API 事件、不是 JSON 物件的事件、requestContext 不是物件的事件、空物件）一律忽略：
  不論 DEBUG_MODE 為何，都印剛好一行 event_ignored，回傳 None，不拋錯，不讀寫 S3，也不呼叫任何函式

這支測試涵蓋該需求三個情境裡的兩個，第三個情境「Check the imports of the photo function entry」是匯入鏈的檢查，
寫在 tests/test_architecture_boundaries.py：
- Ignore events that are not worker events：範例表 ignored events 的五列各跑一個子測試，確認回傳 None、標準輸出剛好一行
  event_ignored（不含事件內容）、收集的 log 剛好兩筆（先是事件摘要，再是 event_ignored），沒有任何 S3 呼叫與函式呼叫；
  另外開著 DEBUG_MODE 再跑一次，確認 event_ignored 那一行不受 DEBUG_MODE 影響
- Keep running the extraction worker：任務服務建立的處理中一般任務，照片函式收到 worker 事件後照常認領、擷取並寫回結果，
  不印 event_ignored；`_async_worker` 是 True 或 False 都照常執行（入口只看鍵是否存在）：
  test_keep_running_the_extraction_worker_when_the_marker_is_false 覆蓋 False 的情況

另有一個補充測試，原本由照片函式轉送提交的測試涵蓋（那組測試隨照片路由一起刪除，這個測試留下來）：
照片函式不負責的 worker 事件（不認得的類型、package、類型不是字串）仍被 workers.dispatch 忽略並印 worker_event_ignored
（spec backend-image-packaging 的「Ignore a worker event that the entry does not run」）。

S3、Lambda、擷取與圖片下載都是記憶體替身，不會連到真正的 AWS，也不會連到 Naver；時間一律用固定時鐘。
"""

import contextlib
import io
import itertools
import json
import os
import unittest
from dataclasses import dataclass
from typing import Any
from unittest import mock

from flow_fakes import api_request, event_json_lines, freeze_time
from flow_wiring import JOB_SERVICE_FUNCTION_NAME, Backend, Entry, install_backend_fakes

import helper

# 每個測試固定的現在時間（UTC 秒）：任務建立的時間，也是擷取 worker 執行的時間
FROZEN_TIME = 1_900_000_000
# 範例表 ignored events 第一列的 Idempotency-Key：照片函式以前轉送的提交都帶它（小寫 UUID，版本 4、變體 8）
IDEMPOTENCY_KEY = "00000000-0000-4000-8000-000000000060"
# 文章網址：範例表第一列的提交本文帶它，擷取 worker 擷取的任務也用它；它已經是正規網址，擷取收到的就是它
BLOG_URL = "https://blog.naver.com/user/1"
# 「Keep running the extraction worker」情境的任務 ID（與 spec 相同，小寫 UUID，版本 4、變體 8）
WORKER_JOB_ID = "00000000-0000-4000-8000-000000000061"
# 擷取替身回報的兩個圖片網址：主機在核准清單內
IMAGE_URLS = [
    "https://postfiles.pstatic.net/blog/1.jpg?type=w3840",
    "https://postfiles.pstatic.net/blog/2.jpg?type=w3840",
]
# 擷取替身回報的耗時（秒）：寫回時四捨五入到小數第二位
RAW_ELAPSED_TIME = 1.234
# 上面的耗時四捨五入後，任務結果裡應該看到的值
STORED_ELAPSED_TIME = 1.23
# 擷取 2 個網址、沒有錯誤時，worker 寫回的 complete 請求帶的結果，也是任務最後保存的結果
EXPECTED_RESULT = {
    "total_images": 2,
    "successful_downloads": 2,
    "failure_downloads": 0,
    "image_urls": IMAGE_URLS,
    "errors": [],
    "elapsed_time": STORED_ELAPSED_TIME,
}
# 被忽略的事件印出的那一行紀錄的事件名稱
IGNORED_EVENT_NAME = "event_ignored"
# 被忽略的事件印出的那一整行文字：欄位順序與空白都照 spec，不含事件的任何內容
IGNORED_LINE = '{"event": "event_ignored", "reason": "not_a_worker_event"}'
# 上面那一行解析後的內容，也是收集的 log 第二筆（去掉 timestamp）應該有的內容
IGNORED_ENTRY = {"event": "event_ignored", "reason": "not_a_worker_event"}
# 照片函式入口每次呼叫的第一筆紀錄（事件摘要）的開頭
SUMMARY_PREFIX = "事件摘要："
# 開著 DEBUG_MODE 時，debug_print 印到標準輸出的每一行的開頭
DEBUG_LINE_PREFIX = "[DEBUG] "
# 照片函式忽略不負責的 worker 事件時，workers.dispatch 印出的那一行紀錄的事件名稱
WORKER_IGNORED_EVENT_NAME = "worker_event_ignored"
# 事先保存的已完成任務的 job_id：不負責的 worker 事件被忽略之後，它必須完全沒有被改動
STORED_JOB_ID = "stored-job"


@dataclass(frozen=True)
class IgnoredEventCase:
    """範例表「ignored events」的一列：子測試名稱，以及交給照片函式入口的事件"""

    # 子測試名稱：失敗時用來辨認是哪一列
    name: str
    # 交給照片函式入口的事件，型別不固定（範例表有 dict，也有字串）
    event: Any


# 範例表「ignored events」的全部五列：照片函式以前會轉送、回應或拋錯的事件，現在一律忽略
IGNORED_EVENT_CASES = (
    IgnoredEventCase(
        "post_photos_http_event",
        api_request({"blog_url": BLOG_URL}, headers={"Idempotency-Key": IDEMPOTENCY_KEY}),
    ),
    IgnoredEventCase("options_photos_http_event", api_request(None, method="OPTIONS")),
    IgnoredEventCase("string_event", "requestContext http"),
    IgnoredEventCase("request_context_is_a_string", {"requestContext": "http"}),
    IgnoredEventCase("empty_object", {}),
)

# 照片函式不負責的 worker 事件：每一列是子測試名稱、交給入口的事件，以及預期紀錄裡 event 以外的欄位。
# 對應 spec backend-image-packaging 範例表「Ignored worker events」照片函式的三列（不認得的類型、package、類型不是字串），
# 加上兩個補充（_async_worker 是 False、job_id 是 UTF-8 無法編碼的落單代理字元）。照片函式只執行 photos，所以 accepted_types 都是 ["photos"]；
# package 那一列的打包 worker 是打包服務函式的工作，同一個行程裡 packager_app 已經註冊了 package worker，
# 照片函式仍要忽略它，靠的是自己負責的類型清單
IGNORED_WORKER_EVENT_CASES = (
    (
        "unknown_type",
        {"_async_worker": True, "_worker_type": "thumbnail", "job_id": "abc"},
        {"reason": "not_accepted", "worker_type": "thumbnail", "accepted_types": ["photos"], "job_id": "abc"},
    ),
    (
        "package_type",
        {"_async_worker": True, "_worker_type": "package", "package_id": "p1", "job_id": "abc", "indices": None},
        {
            "reason": "not_accepted",
            "worker_type": "package",
            "accepted_types": ["photos"],
            "job_id": "abc",
            "package_id": "p1",
        },
    ),
    (
        "non_string_type",
        {"_async_worker": True, "_worker_type": ["photos"], "job_id": "abc"},
        {"reason": "invalid_type", "worker_type": None, "accepted_types": ["photos"], "job_id": "abc"},
    ),
    (
        "async_worker_false",
        {"_async_worker": False, "_worker_type": "thumbnail", "job_id": "abc"},
        {"reason": "not_accepted", "worker_type": "thumbnail", "accepted_types": ["photos"], "job_id": "abc"},
    ),
    (
        "lone_surrogate_job_id",
        {"_async_worker": True, "_worker_type": "thumbnail", "job_id": "\ud800"},
        {"reason": "not_accepted", "worker_type": "thumbnail", "accepted_types": ["photos"], "job_id": "\ud800"},
    ),
)


def job_results_key(job_id: str) -> str:
    """回傳任務文件在 S3 的位置

    Args:
        job_id: 任務 ID
    """
    return f"jobs/{job_id}/{job_id}_results.json"


def without_timestamp(entry: dict) -> dict:
    """回傳去掉 timestamp 欄位的紀錄：timestamp 是時間浮點數，測試不比對它

    Args:
        entry: 收集的 log 裡的一筆紀錄
    """
    return {key: value for key, value in entry.items() if key != "timestamp"}


def build_completed_job(job_id: str) -> dict:
    """組出一份已完成的一般任務文件：有 1 個圖片網址，期限還沒到

    Args:
        job_id: 任務 ID
    """
    return {
        "job_id": job_id,
        "status": "completed",
        "blog_url": BLOG_URL,
        "result": {
            "total_images": 1,
            "successful_downloads": 1,
            "failure_downloads": 0,
            "image_urls": IMAGE_URLS[:1],
            "errors": [],
            "elapsed_time": 0.5,
        },
        "created_at": FROZEN_TIME,
        "parser": "regular",
        "expires_at": FROZEN_TIME + 480,
    }


class PhotoFunctionEntryTests(unittest.TestCase):
    """照片函式入口：只執行擷取 worker，其他事件一律忽略"""

    def setUp(self):
        """固定時間，並清空收集的 log：測試前後都清，避免 log 殘留到其他測試"""
        freeze_time(self, FROZEN_TIME)
        helper.clear_logs()
        self.addCleanup(helper.clear_logs)

    def call_photo_function(self, backend: Backend, event: Any, *, debug_mode: bool = False) -> tuple[Any, str]:
        """把事件交給照片函式的入口，回傳入口的回傳值與這次呼叫印到標準輸出的全文

        呼叫期間的環境變數比照正式環境的照片函式，不受開發者本機環境的影響，呼叫結束後還原：
        - DEBUG_MODE：debug_mode 是 False 時移除（標準輸出才只有 helper.log_event 印的純 JSON 行），是 True 時設成 1
        - IMAGE_HOSTS：一律移除。正式環境只有打包服務有它（flow_wiring 替整個測試行程設好），
          照片函式的程式又讀到它時，這裡才會失敗
        標準輸出換成嚴格的 UTF-8 串流，和 Lambda 一樣：印出無法編碼的字元會拋出錯誤，io.StringIO 測不出來。
        入口拋出例外時，測試直接失敗。

        Args:
            backend: 接好替身的後端
            event: 要交給入口的事件
            debug_mode: 呼叫期間是否開著 DEBUG_MODE
        """
        buffer = io.BytesIO()
        output = io.TextIOWrapper(buffer, encoding="utf-8")
        with mock.patch.dict(os.environ):
            os.environ.pop("IMAGE_HOSTS", None)
            if debug_mode:
                os.environ["DEBUG_MODE"] = "1"
            else:
                os.environ.pop("DEBUG_MODE", None)
            with contextlib.redirect_stdout(output):
                result = backend.handle_event_at(Entry.PHOTO, event)
        output.flush()
        return result, buffer.getvalue().decode("utf-8")

    def assert_no_call_made(self, backend: Backend):
        """檢查照片函式沒有碰任何外部資源：沒有 S3 呼叫、沒有同步或非同步的 Lambda 呼叫、沒有建立 AWS client，也沒有擷取

        Args:
            backend: 接好替身的後端
        """
        self.assertEqual(backend.s3.calls, [], "不該讀或寫任何 S3 物件")
        self.assertEqual(backend.lambda_client.sync_invocations, [], "不該同步呼叫任何函式")
        self.assertEqual(backend.lambda_client.invocations, [], "不該非同步呼叫任何函式")
        self.assertEqual(backend.aws.requested_services, [], "不該建立任何 AWS client")
        self.assertEqual(backend.extraction.calls, [], "不該擷取任何文章")

    # spectra-scenario: backend-photo-extraction / Ignore events that are not worker events
    # spectra-scenario: backend-photo-extraction / Ignore events that are not worker events / ignored events
    def test_ignore_events_that_are_not_worker_events(self):
        """範例表 ignored events 的每一列：回傳 None，標準輸出剛好一行 event_ignored，收集的 log 剛好兩筆

        收集的 log 先是事件摘要（以「事件摘要：」開頭），再是 event_ignored 那一筆；沒有任何 S3 呼叫與函式呼叫。
        呼叫之前先留一筆「前一次呼叫」的紀錄：入口一開始要清空 log，之後才剛好兩筆。
        標準輸出剛好等於 event_ignored 那一行，所以不含事件的任何內容（網址、標頭、本文）。
        """
        for case in IGNORED_EVENT_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)
                helper.debug_print("前一次呼叫留下的紀錄")

                result, output = self.call_photo_function(backend, case.event)

                self.assertIsNone(result, "被忽略的事件回傳 None，不回 HTTP 回應")
                self.assertEqual(output.splitlines(), [IGNORED_LINE], "標準輸出只有一行 event_ignored，不含事件內容")
                self.assertEqual(json.loads(output), IGNORED_ENTRY)
                logs = helper.get_logs()
                self.assertEqual(len(logs), 2, "收集的 log 剛好兩筆：事件摘要與 event_ignored")
                self.assertTrue(
                    logs[0].get("message", "").startswith(SUMMARY_PREFIX), "第一筆是事件摘要，以「事件摘要：」開頭"
                )
                self.assertEqual(without_timestamp(logs[1]), IGNORED_ENTRY)
                self.assert_no_call_made(backend)

    # spectra-scenario: backend-photo-extraction / Ignore events that are not worker events
    # spectra-scenario: backend-photo-extraction / Ignore events that are not worker events / ignored events
    def test_print_the_ignored_line_whatever_the_debug_mode_is(self):
        """開著 DEBUG_MODE，範例表的每一列都仍然印出同樣的 event_ignored 那一行：它不受 DEBUG_MODE 影響

        標準輸出剛好兩行：debug_print 印的事件摘要（開著 DEBUG_MODE 才印，以「[DEBUG] 事件摘要：」開頭），
        再是 event_ignored 那一行。事件摘要不含事件內容，所以事件的網址與標頭不會出現在標準輸出。
        """
        for case in IGNORED_EVENT_CASES:
            with self.subTest(case_name=case.name):
                backend = install_backend_fakes(self)

                result, output = self.call_photo_function(backend, case.event, debug_mode=True)

                self.assertIsNone(result)
                lines = output.splitlines()
                self.assertEqual(len(lines), 2, "標準輸出剛好兩行：事件摘要與 event_ignored")
                self.assertTrue(lines[0].startswith(f"{DEBUG_LINE_PREFIX}{SUMMARY_PREFIX}"))
                self.assertEqual(lines[1], IGNORED_LINE)
                self.assertNotIn("blog.naver.com", output)
                self.assertNotIn(IDEMPOTENCY_KEY, output)
                self.assert_no_call_made(backend)

    def assert_extraction_worker_runs(self, worker_event: Any):
        """任務服務建立的處理中一般任務：照片函式收到 worker_event 後認領任務、擷取並寫回結果，不印 event_ignored

        任務以任務服務入口的內部請求 create 建立（parser 是 regular，只建立任務、不派送），所以事件只有這次直接交給
        照片函式入口的那一個。worker 認領任務（同步呼叫任務服務）、擷取 2 個圖片網址，再以非同步的 complete 寫回；
        非同步呼叫只記錄，交給 Backend.run_dispatched_workers() 之後，任務服務才真的把任務寫成 completed。
        照片函式只看事件有沒有 _async_worker 這個鍵，不看它的值，所以 True 與 False 都要照常執行。

        Args:
            worker_event: 交給照片函式入口的 worker 事件，帶任務的 job_id（WORKER_JOB_ID），_async_worker 的值可以是 True 或 False
        """
        backend = install_backend_fakes(self)
        with contextlib.redirect_stdout(io.StringIO()):
            created = backend.handle_event_at(
                Entry.JOB_SERVICE,
                {"op": "create", "job_id": WORKER_JOB_ID, "blog_url": BLOG_URL, "parser": "regular"},
            )
        self.assertTrue(created["ok"], "任務服務要建立成功，worker 才有任務可以認領")
        document_key = job_results_key(WORKER_JOB_ID)
        self.assertEqual(backend.s3.read_json(document_key)["status"], "processing")
        self.assertEqual(backend.lambda_client.invocations, [], "建立任務只建立文件、不派送")
        backend.extraction.returns(BLOG_URL, image_urls=IMAGE_URLS, elapsed_time=RAW_ELAPSED_TIME)

        result, output = self.call_photo_function(backend, worker_event)

        self.assertIsNone(result)
        self.assertEqual(event_json_lines(output, IGNORED_EVENT_NAME), [], "worker 事件不印 event_ignored")
        self.assertEqual(event_json_lines(output, WORKER_IGNORED_EVENT_NAME), [], "不印 worker_event_ignored")
        # 認領：同步呼叫任務服務一次，parser 是 regular
        claims = [
            call
            for call in backend.lambda_client.sync_invocations
            if call.function_name == JOB_SERVICE_FUNCTION_NAME and call.payload.get("op") == "claim"
        ]
        self.assertEqual(len(claims), 1)
        self.assertEqual(claims[0].payload["job_id"], WORKER_JOB_ID)
        self.assertEqual(claims[0].payload["parser"], "regular")
        claim_token = claims[0].payload["claim_token"]
        # 擷取：只擷取任務保存的網址一次
        self.assertEqual(backend.extraction.calls, [BLOG_URL])
        # 寫回：非同步呼叫任務服務一次 complete，帶認領代號與擷取結果
        outcome_requests = [
            invocation
            for invocation in backend.lambda_client.invocations
            if invocation.function_name == JOB_SERVICE_FUNCTION_NAME
        ]
        self.assertEqual(len(outcome_requests), 1)
        self.assertEqual(
            outcome_requests[0].payload,
            {"op": "complete", "job_id": WORKER_JOB_ID, "claim_token": claim_token, "result": EXPECTED_RESULT},
        )
        # 任務服務收到寫回之後，任務成為 completed，結果就是擷取結果
        backend.run_dispatched_workers()
        stored_job = backend.s3.read_json(document_key)
        self.assertEqual(stored_job["status"], "completed")
        self.assertEqual(stored_job["result"], EXPECTED_RESULT)

    # spectra-scenario: backend-photo-extraction / Keep running the extraction worker
    # spectra-scenario: backend-photo-extraction / Keep running the extraction worker / worker events whatever the marker value
    def test_keep_running_the_extraction_worker(self):
        """_async_worker 是 True（任務服務派送的事件）：照片函式照常認領、擷取、寫回，不印 event_ignored"""
        self.assert_extraction_worker_runs({"_async_worker": True, "_worker_type": "photos", "job_id": WORKER_JOB_ID})

    # spectra-scenario: backend-photo-extraction / Keep running the extraction worker
    # spectra-scenario: backend-photo-extraction / Keep running the extraction worker / worker events whatever the marker value
    def test_keep_running_the_extraction_worker_when_the_marker_is_false(self):
        """_async_worker 是 False：照片函式只看鍵是否存在，所以照常認領、擷取、寫回，不因為值是 False 而忽略"""
        self.assert_extraction_worker_runs({"_async_worker": False, "_worker_type": "photos", "job_id": WORKER_JOB_ID})

    # spectra-scenario: backend-photo-extraction / Keep running the extraction worker
    # spectra-scenario: backend-photo-extraction / Keep running the extraction worker / worker events whatever the marker value
    def test_keep_running_the_extraction_worker_when_the_marker_is_null(self):
        """_async_worker 是 null（Python 的 None）：照片函式只看鍵是否存在，所以照常認領、擷取、寫回，不當成沒有這個鍵"""
        self.assert_extraction_worker_runs({"_async_worker": None, "_worker_type": "photos", "job_id": WORKER_JOB_ID})

    # spectra-scenario: backend-image-packaging / Ignore a worker event that the entry does not run
    # spectra-scenario: backend-image-packaging / Ignore a worker event that the entry does not run / Ignored worker events
    def test_ignore_a_worker_event_that_the_photo_function_does_not_run(self):
        """照片函式回傳 None 並印出剛好一行 worker_event_ignored，整個內容等於 event 欄位加上表裡預期的欄位

        沒有任何 S3 呼叫、沒有任何函式呼叫（同步與非同步都沒有），也沒有擷取或下載圖片。
        這一行是 workers.dispatch 印的，不是入口的 event_ignored：不負責的 worker 事件是 worker 事件，不屬於被入口忽略的事件。
        事先保存了一份已完成的任務，事件結束後沒有被改動。
        每一列在關閉與開著 DEBUG_MODE 時各跑一次：正式環境開著它，入口會多印一行事件摘要，那一行也不能因為識別碼的內容而出錯。
        """
        stored_job = build_completed_job(STORED_JOB_ID)
        for (case_name, event, logged_fields), debug_mode in itertools.product(
            IGNORED_WORKER_EVENT_CASES, (False, True)
        ):
            with self.subTest(case_name=case_name, debug_mode=debug_mode):
                backend = install_backend_fakes(self)
                backend.s3.seed_json(job_results_key(STORED_JOB_ID), stored_job)

                result, output = self.call_photo_function(backend, event, debug_mode=debug_mode)

                self.assertIsNone(result)
                self.assertEqual(backend.s3.calls, [])
                self.assertEqual(backend.lambda_client.invocations, [])
                self.assertEqual(backend.lambda_client.sync_invocations, [])
                self.assertEqual(backend.extraction.calls, [])
                self.assertEqual(backend.images.requested_urls, [])
                self.assertEqual(backend.s3.read_json(job_results_key(STORED_JOB_ID)), stored_job)
                logged_entries = [json.loads(line) for line in event_json_lines(output, WORKER_IGNORED_EVENT_NAME)]
                self.assertEqual(logged_entries, [{"event": WORKER_IGNORED_EVENT_NAME, **logged_fields}])
                self.assertEqual(event_json_lines(output, IGNORED_EVENT_NAME), [])


if __name__ == "__main__":
    unittest.main()
