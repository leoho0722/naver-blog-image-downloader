"""AI 任務期限與終態的 Python 交接測試"""

import unittest

from botocore.exceptions import ClientError
from flow_fakes import api_request, freeze_time, response_body, s3_client_error
from flow_wiring import Entry, install_backend_fakes, load_shared_job_cases

# 任務進度路由的路由鍵：API Gateway 事件的 routeKey 就是這個值
JOB_STATUS_ROUTE_KEY = "GET /api/jobs/{job_id}"


def job_key(job_id: str) -> str:
    """回傳任務文件在 S3 的 key，格式為 jobs/{job_id}/{job_id}_results.json"""
    return f"jobs/{job_id}/{job_id}_results.json"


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


class AIJobStateTests(unittest.TestCase):
    """經任務服務的入口查詢 AI 任務：期限、終態與條件寫入競爭時的回應"""

    def setUp(self):
        """讀入共用的任務案例、裝上後端替身，並把時鐘固定在 0"""
        self.fixtures = load_shared_job_cases()
        self.backend = install_backend_fakes(self)
        self.clock = freeze_time(self, 0)

    def status(self, job_id, now):
        """把時鐘調到 now 後，經由任務服務的入口查詢任務進度（GET /api/jobs/{job_id}），回傳狀態碼與解析後的 body"""
        self.clock.set(now)
        response = self.backend.handle_event_at(Entry.JOB_SERVICE, job_status_event(job_id))
        return response["statusCode"], response_body(response)

    # spectra-scenario: backend-ai-photo-parser / Poll an AI job through the job status route
    def test_status_reports_processing_and_published_result(self):
        """期限前的處理中任務回 processing，已完成的任務在期限後仍回已發布的結果，兩者都不寫入 S3"""
        pending = self.fixtures["new_pending"]
        self.backend.s3.seed_json(job_key(pending["job_id"]), pending)

        status_code, body = self.status(pending["job_id"], pending["expires_at"] - 1)
        self.assertEqual(status_code, 200)
        self.assertEqual(body["status"], "processing")
        self.assertEqual(self.backend.s3.written_keys(), [])

        completed = self.fixtures["completed"]
        self.backend.s3.seed_json(job_key(completed["job_id"]), completed)
        status_code, body = self.status(completed["job_id"], completed["expires_at"] + 1)
        self.assertEqual(status_code, 200)
        self.assertEqual(body["status"], "completed")
        self.assertEqual(body["result"]["image_urls"], completed["result"]["image_urls"])
        self.assertEqual(self.backend.s3.written_keys(), [])

    # spectra-scenario: backend-ai-photo-parser / Reject a late completion after timeout
    def test_status_persists_expired_ai_job_as_failed(self):
        """到期還在處理中的任務以條件寫入（帶原本的 ETag）改成逾時失敗，並回 500 與逾時說明"""
        pending = self.fixtures["new_pending"]
        self.backend.s3.seed_json(job_key(pending["job_id"]), pending)
        original_etag = self.backend.s3.objects[job_key(pending["job_id"])].etag

        status_code, body = self.status(pending["job_id"], pending["expires_at"])

        self.assertEqual(status_code, 500)
        self.assertEqual(body["status"], "failed")
        self.assertEqual(body["result"]["errors"], ["AI 解析逾時，請重新提交文章。"])
        self.assertEqual(body["result"]["image_urls"], [])
        self.assertEqual(body["result"]["elapsed_time"], pending["expires_at"] - pending["created_at"])
        self.assertEqual(self.backend.s3.calls_to("put_object")[0].params["IfMatch"], original_etag)

    # spectra-scenario: backend-ai-photo-parser / Resolve a race between polling and worker publication
    def test_last_conditional_conflict_rereads_and_returns_terminal_winner(self):
        """最後一次條件寫入也被搶先時重讀任務，回傳搶先寫入的已完成結果"""
        pending = self.fixtures["new_pending"]

        def make_race_on_last_write(completed_job, conflict_code, conflict_status):
            attempts = [0]

            def race_on_last_write(s3, operation, key, params, _call_number):
                # 每次 S3 操作都會經過這裡，只處理帶 IfMatch 的條件寫入
                if operation != "put_object" or params.get("IfMatch") is None:
                    return
                attempts[0] += 1
                if attempts[0] == 3:
                    s3.seed_json(key, completed_job)
                raise s3_client_error(conflict_code, conflict_status, "put_object")

            return race_on_last_write, attempts

        for error_code, status_code in (("PreconditionFailed", 412), ("ConditionalRequestConflict", 409)):
            with self.subTest(error_code=error_code):
                self.backend = install_backend_fakes(self)
                self.backend.s3.seed_json(job_key(pending["job_id"]), pending)
                completed = dict(self.fixtures["completed"])
                completed["job_id"] = pending["job_id"]
                callback, attempts = make_race_on_last_write(completed, error_code, status_code)
                self.backend.s3.before_operation = callback
                final_status, body = self.status(pending["job_id"], pending["expires_at"])

                self.assertEqual(attempts[0], 3)
                self.assertEqual(final_status, 200)
                self.assertEqual(body["status"], "completed")
                self.assertEqual(body["result"]["image_urls"], completed["result"]["image_urls"])

    # spectra-scenario: backend-ai-photo-parser / Retain a published index mapping on worker retry
    def test_completed_result_order_is_stable_across_status_reads(self):
        """已完成任務的照片順序每次查詢都相同，查詢不會改寫任務"""
        completed = self.fixtures["completed"]
        self.backend.s3.seed_json(job_key(completed["job_id"]), completed)

        for _ in range(2):
            status_code, body = self.status(completed["job_id"], completed["expires_at"] + 100)
            self.assertEqual(status_code, 200)
            self.assertEqual(body["result"]["image_urls"], completed["result"]["image_urls"])

        self.assertEqual(self.backend.s3.written_keys(), [])

    def test_legacy_job_keeps_existing_status_behavior(self):
        """沒有 AI 欄位的舊任務照原本的方式回報狀態，不因期限被改寫"""
        legacy = self.fixtures["legacy_completed_without_ai_fields"]
        self.backend.s3.seed_json(job_key(legacy["job_id"]), legacy)

        status_code, body = self.status(legacy["job_id"], legacy["created_at"] + 10_000)

        self.assertEqual(status_code, 200)
        self.assertEqual(body["status"], "completed")
        self.assertEqual(body["result"]["image_urls"], legacy["result"]["image_urls"])
        self.assertEqual(self.backend.s3.written_keys(), [])

    # spectra-scenario: backend-ai-photo-parser / Report a retryable error when the status cannot settle
    def test_status_returns_503_when_expiry_write_keeps_conflicting(self):
        """逾期收斂的條件寫入一直被搶先時回可重試的 503，任務文件維持原狀"""
        pending = self.fixtures["new_pending"]
        self.backend.s3.seed_json(job_key(pending["job_id"]), pending)

        def always_lose_the_write(s3, operation, _key, params, _call_number):
            # 只處理帶 IfMatch 的條件寫入，其他 S3 操作直接放行
            if operation != "put_object" or params.get("IfMatch") is None:
                return
            raise s3_client_error("PreconditionFailed", 412, "put_object")

        self.backend.s3.before_operation = always_lose_the_write

        status_code, body = self.status(pending["job_id"], pending["expires_at"])

        self.assertEqual(status_code, 503)
        self.assertEqual(body, {"error": "任務狀態更新發生競爭，請稍後重試。"})
        stored = self.backend.s3.read_json(job_key(pending["job_id"]))
        self.assertEqual(stored["status"], "processing")

    # spectra-scenario: backend-ai-photo-parser / Report malformed AI job data
    def test_status_returns_500_with_only_error_when_expires_at_cannot_be_parsed(self):
        """expires_at 缺少或不是數字時回 500，本文只有 error，也不寫入 S3"""
        for case_name, expires_at in (("missing", None), ("text", "not-a-number"), ("boolean", True)):
            with self.subTest(case_name=case_name):
                malformed = dict(self.fixtures["new_pending"])
                if expires_at is None:
                    del malformed["expires_at"]
                else:
                    malformed["expires_at"] = expires_at
                self.backend.s3.seed_json(job_key(malformed["job_id"]), malformed)

                status_code, body = self.status(malformed["job_id"], 1_900_003_600)

                self.assertEqual(status_code, 500)
                self.assertEqual(list(body), ["error"])
                self.assertIsInstance(body["error"], str)
                self.assertTrue(body["error"])
                self.assertEqual(self.backend.s3.written_keys(), [])

    def test_non_conflict_s3_error_is_propagated(self):
        """條件寫入遇到搶先以外的 S3 錯誤（例如權限不足）時直接拋出，不當成競爭處理"""
        pending = self.fixtures["new_pending"]
        self.backend.s3.seed_json(job_key(pending["job_id"]), pending)

        def deny_conditional_write(s3, operation, _key, params, _call_number):
            # 只處理帶 IfMatch 的條件寫入，其他 S3 操作直接放行
            if operation != "put_object" or params.get("IfMatch") is None:
                return
            raise s3_client_error("AccessDenied", 403, "put_object")

        self.backend.s3.before_operation = deny_conditional_write

        with self.assertRaises(ClientError):
            self.status(pending["job_id"], pending["expires_at"])


if __name__ == "__main__":
    unittest.main()
