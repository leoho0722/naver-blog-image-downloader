"""AI 任務期限與終態的 Python 交接測試"""

import io
import json
import unittest
from pathlib import Path
from unittest import mock

import boto3
from botocore.exceptions import ClientError

with mock.patch.object(boto3, "client", return_value=object()):
    from routes import photos

from job_store.job import JobStore

FIXTURE_PATH = Path(__file__).parent / "fixtures" / "ai-photo-jobs.json"


class FakeS3:
    """以記憶體保存 JSON 與 ETag，模擬 S3 條件寫入"""

    def __init__(self):
        self.objects = {}
        self.etag_number = 0
        self.put_requests = []
        self.before_if_match = None

    def get_object(self, *, Bucket, Key):
        del Bucket
        stored = self.objects.get(Key)
        if stored is None:
            raise self._client_error("NoSuchKey", 404)
        return {"Body": io.BytesIO(stored["body"]), "ETag": stored["etag"]}

    def put_object(self, **request):
        self.put_requests.append(request)
        key = request["Key"]
        current = self.objects.get(key)
        if request.get("IfMatch") is not None and self.before_if_match is not None:
            self.before_if_match(self, key, request)
        if request.get("IfMatch") is not None and (current is None or current["etag"] != request["IfMatch"]):
            raise self._client_error("PreconditionFailed", 412)

        body = request["Body"]
        if isinstance(body, str):
            body = body.encode("utf-8")
        self._store_bytes(key, body)
        return {"ETag": self.objects[key]["etag"]}

    def seed(self, job):
        self._store_bytes(self._job_key(job["job_id"]), json.dumps(job, ensure_ascii=False).encode("utf-8"))

    def replace_job(self, key, job):
        self._store_bytes(key, json.dumps(job, ensure_ascii=False).encode("utf-8"))

    @staticmethod
    def _job_key(job_id):
        return f"jobs/{job_id}/{job_id}_results.json"

    def _store_bytes(self, key, body):
        self.etag_number += 1
        self.objects[key] = {"body": body, "etag": f'"etag-{self.etag_number}"'}

    @staticmethod
    def _client_error(code, status):
        return ClientError(
            {
                "Error": {"Code": code, "Message": code},
                "ResponseMetadata": {"HTTPStatusCode": status},
            },
            "PutObject",
        )


def load_fixtures():
    cases = json.loads(FIXTURE_PATH.read_text(encoding="utf-8"))
    return {item["case"]: item["job"] for item in cases}


class AIJobStateTests(unittest.TestCase):
    def setUp(self):
        self.fixtures = load_fixtures()
        self.s3 = FakeS3()
        self.store = JobStore.__new__(JobStore)
        self.store._s3 = self.s3
        self.store._bucket = "test-ai-jobs"
        self.store._prefix = "jobs/"
        self.job_store_patch = mock.patch.object(photos, "job_store", self.store)
        self.job_store_patch.start()
        self.addCleanup(self.job_store_patch.stop)

    def status(self, job_id, now):
        response = photos._handle_status({"job_id": job_id}, now=now)
        return response["statusCode"], json.loads(response["body"])

    # spectra-scenario: backend-ai-photo-parser / Poll an AI job through Python
    def test_status_reports_processing_and_published_result(self):
        pending = self.fixtures["new_pending"]
        self.s3.seed(pending)

        status_code, body = self.status(pending["job_id"], pending["expires_at"] - 1)
        self.assertEqual(status_code, 200)
        self.assertEqual(body["status"], "processing")
        self.assertEqual(self.s3.put_requests, [])

        completed = self.fixtures["completed"]
        self.s3.seed(completed)
        status_code, body = self.status(completed["job_id"], completed["expires_at"] + 1)
        self.assertEqual(status_code, 200)
        self.assertEqual(body["status"], "completed")
        self.assertEqual(body["result"]["image_urls"], completed["result"]["image_urls"])
        self.assertEqual(self.s3.put_requests, [])

    # spectra-scenario: backend-ai-photo-parser / Reject a late completion after timeout
    def test_status_persists_expired_ai_job_as_failed(self):
        pending = self.fixtures["new_pending"]
        self.s3.seed(pending)
        original_etag = self.s3.objects[FakeS3._job_key(pending["job_id"])]["etag"]

        status_code, body = self.status(pending["job_id"], pending["expires_at"])

        self.assertEqual(status_code, 500)
        self.assertEqual(body["status"], "failed")
        self.assertEqual(body["result"]["errors"], ["AI 解析逾時，請重新提交文章。"])
        self.assertEqual(body["result"]["image_urls"], [])
        self.assertEqual(body["result"]["elapsed_time"], pending["expires_at"] - pending["created_at"])
        self.assertEqual(self.s3.put_requests[0]["IfMatch"], original_etag)

    # spectra-scenario: backend-ai-photo-parser / Resolve a race between polling and worker publication
    def test_last_conditional_conflict_rereads_and_returns_terminal_winner(self):
        pending = self.fixtures["new_pending"]

        def make_race_on_last_write(completed_job, conflict_code, conflict_status):
            attempts = [0]

            def race_on_last_write(s3, key, _request):
                attempts[0] += 1
                if attempts[0] == 3:
                    s3.replace_job(key, completed_job)
                raise s3._client_error(conflict_code, conflict_status)

            return race_on_last_write, attempts

        for error_code, status_code in (("PreconditionFailed", 412), ("ConditionalRequestConflict", 409)):
            with self.subTest(error_code=error_code):
                self.s3 = FakeS3()
                self.store._s3 = self.s3
                self.s3.seed(pending)
                completed = dict(self.fixtures["completed"])
                completed["job_id"] = pending["job_id"]
                callback, attempts = make_race_on_last_write(completed, error_code, status_code)
                self.s3.before_if_match = callback
                final_status, body = self.status(pending["job_id"], pending["expires_at"])

                self.assertEqual(attempts[0], 3)
                self.assertEqual(final_status, 200)
                self.assertEqual(body["status"], "completed")
                self.assertEqual(body["result"]["image_urls"], completed["result"]["image_urls"])

    # spectra-scenario: backend-ai-photo-parser / Retain a published index mapping on worker retry
    def test_completed_result_order_is_stable_across_status_reads(self):
        completed = self.fixtures["completed"]
        self.s3.seed(completed)

        for _ in range(2):
            status_code, body = self.status(completed["job_id"], completed["expires_at"] + 100)
            self.assertEqual(status_code, 200)
            self.assertEqual(body["result"]["image_urls"], completed["result"]["image_urls"])

        self.assertEqual(self.s3.put_requests, [])

    def test_legacy_job_keeps_existing_status_behavior(self):
        legacy = self.fixtures["legacy_completed_without_ai_fields"]
        self.s3.seed(legacy)

        status_code, body = self.status(legacy["job_id"], legacy["created_at"] + 10_000)

        self.assertEqual(status_code, 200)
        self.assertEqual(body["status"], "completed")
        self.assertEqual(body["result"]["image_urls"], legacy["result"]["image_urls"])
        self.assertEqual(self.s3.put_requests, [])

    # spectra-scenario: backend-ai-photo-parser / Report a retryable error when the status cannot settle
    def test_status_returns_503_when_expiry_write_keeps_conflicting(self):
        pending = self.fixtures["new_pending"]
        self.s3.seed(pending)

        def always_lose_the_write(s3, _key, _request):
            raise s3._client_error("PreconditionFailed", 412)

        self.s3.before_if_match = always_lose_the_write

        status_code, body = self.status(pending["job_id"], pending["expires_at"])

        self.assertEqual(status_code, 503)
        self.assertEqual(body, {"error": "任務狀態更新發生競爭，請稍後重試。"})
        stored = json.loads(self.s3.objects[FakeS3._job_key(pending["job_id"])]["body"])
        self.assertEqual(stored["status"], "processing")

    # spectra-scenario: backend-ai-photo-parser / Report malformed AI job data
    def test_status_returns_500_with_only_error_when_expires_at_cannot_be_parsed(self):
        for case_name, expires_at in (("missing", None), ("text", "not-a-number"), ("boolean", True)):
            with self.subTest(case_name=case_name):
                malformed = dict(self.fixtures["new_pending"])
                if expires_at is None:
                    del malformed["expires_at"]
                else:
                    malformed["expires_at"] = expires_at
                self.s3.seed(malformed)

                status_code, body = self.status(malformed["job_id"], 1_900_003_600)

                self.assertEqual(status_code, 500)
                self.assertEqual(list(body), ["error"])
                self.assertIsInstance(body["error"], str)
                self.assertTrue(body["error"])
                self.assertEqual(self.s3.put_requests, [])

    def test_non_conflict_s3_error_is_propagated(self):
        pending = self.fixtures["new_pending"]
        self.s3.seed(pending)

        def deny_conditional_write(s3, _key, _request):
            raise s3._client_error("AccessDenied", 403)

        self.s3.before_if_match = deny_conditional_write

        with self.assertRaises(ClientError):
            self.status(pending["job_id"], pending["expires_at"])


if __name__ == "__main__":
    unittest.main()
