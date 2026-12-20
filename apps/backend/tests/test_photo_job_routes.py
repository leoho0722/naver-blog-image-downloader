"""兩種照片任務共用路由與期限的測試：驗證 spec photo-jobs 的需求「Both kinds of photo jobs use the same routes and deadline」

POST /api/photos（一般任務）由 API Gateway 直接交給任務服務的入口（Backend.handle_event_at(Entry.JOB_SERVICE, ...)），
AI 任務由 Go 函式收到 POST /api/photos/agent 之後送給任務服務的內部請求建立。S3 與 Lambda 都是記憶體替身，
不會連到真正的 AWS，時間一律用固定時鐘。涵蓋該需求的兩個情境：
- Follow both kinds of jobs through the same routes：兩種任務提交之後，保存的任務有指定的 parser 與期限（建立時間加 480 秒），
  再以同一條 GET /api/jobs/{job_id} 查詢都是 200 與 processing
- Refuse a body that selects an operation：已完成的一般任務存在時，POST /api/photos 收到帶 action 的本文（不帶 key），
  回 400 與重新整理的說明（後面接錯誤代碼 2015），保存的任務沒有改動

這兩個情境原本由照片函式轉送一般任務的測試涵蓋，當時一般任務經照片函式轉給任務服務；
照片函式不再服務任何路由之後，那組測試隨轉送程式一起刪除，這兩個情境改成直接送給任務服務的入口。
"""

import unittest

from flow_fakes import api_request, freeze_time, response_body
from flow_wiring import Backend, Entry, install_backend_fakes

# 任務的建立時間（UTC 秒），也是每個測試固定時鐘的時間（與 spec 的 GIVEN 相同）
CREATED_AT = 1_900_000_000
# 任務的期限（UTC 秒）：建立時間加 480 秒
EXPIRES_AT = 1_900_000_480
# 範例表 submissions of both kinds：一般任務的 Idempotency-Key
REGULAR_KEY = "00000000-0000-4000-8000-000000000044"
# 範例表 submissions of both kinds：一般任務的文章網址
REGULAR_URL = "https://blog.naver.com/user/44"
# 範例表 submissions of both kinds：AI 任務的 Idempotency-Key
AI_KEY = "00000000-0000-4000-8000-000000000045"
# 範例表 submissions of both kinds：AI 任務的文章網址
AI_URL = "https://blog.naver.com/user/45"
# 任務服務因為請求內容不合格（例如本文帶 action）回 400 時，回給使用者的說明：重新整理的說明後面接「（錯誤代碼：2015）」，
# 2015 是本文有 blog_url 以外的成員（action 就是這樣的成員）
RELOAD_MESSAGE = "這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2015）"


def job_key(job_id: str) -> str:
    """回傳任務文件在 S3 的位置

    Args:
        job_id: 任務 ID
    """
    return f"jobs/{job_id}/{job_id}_results.json"


def job_status_event(job_id: str) -> dict:
    """組出查詢任務進度的事件：GET /api/jobs/{job_id}，交給任務服務的入口

    Args:
        job_id: 任務 ID
    """
    return api_request(
        None,
        path=f"/api/jobs/{job_id}",
        method="GET",
        route_key="GET /api/jobs/{job_id}",
        path_parameters={"job_id": job_id},
    )


def completed_regular_job(job_id: str, blog_url: str) -> dict:
    """組出一份已完成的一般任務文件：有 1 個圖片網址，期限還沒到

    Args:
        job_id: 任務 ID
        blog_url: 任務保存的文章網址
    """
    return {
        "job_id": job_id,
        "status": "completed",
        "blog_url": blog_url,
        "result": {
            "total_images": 1,
            "successful_downloads": 1,
            "failure_downloads": 0,
            "image_urls": ["https://postfiles.pstatic.net/blog/a.jpg?type=w3840"],
            "errors": [],
            "elapsed_time": 0.5,
        },
        "created_at": CREATED_AT,
        "parser": "regular",
        "expires_at": EXPIRES_AT,
        "dispatch_confirmed_at": None,
        "worker_claimed_at": CREATED_AT + 2,
    }


class SharedRoutesTests(unittest.TestCase):
    """兩種照片任務（一般與 AI）都經同一組路由建立與查詢，期限都是建立時間加 480 秒"""

    def setUp(self):
        """固定時間在任務建立的時間，並換上全部替身"""
        freeze_time(self, CREATED_AT)
        self.backend: Backend = install_backend_fakes(self)

    def reset(self):
        """換上全新的替身：子測試之間不共用存放資料與紀錄；固定的時間不變"""
        self.backend = install_backend_fakes(self)

    def submit_regular_job_to_the_job_service(self, key: str, blog_url: str):
        """一般任務：把 POST /api/photos 的事件交給任務服務的入口（API Gateway 直接送來的就是這個事件），確認回 202

        Args:
            key: Idempotency-Key，也是任務 ID
            blog_url: 文章網址
        """
        event = api_request({"blog_url": blog_url}, headers={"Idempotency-Key": key})

        response = self.backend.handle_event_at(Entry.JOB_SERVICE, event)

        self.assertEqual(response["statusCode"], 202)
        self.assertEqual(response_body(response), {"job_id": key, "status": "processing"})

    def submit_ai_job_as_the_go_function_would(self, key: str, blog_url: str):
        """AI 任務：送出 Go 函式收到 POST /api/photos/agent 之後會送給任務服務的內部請求，確認任務被建立

        POST /api/photos/agent 由 Go 函式回應，Python 的測試環境沒有 Go 函式可以收請求；
        Go 收到它之後做的事，就是以這個 create 內部請求（格式見 contracts/job/operations.json 的 create_new_job）
        請任務服務建立 parser 是 ai 的任務，所以這裡直接送這個請求給任務服務入口，建立之後任務的路由與期限和一般任務相同。

        Args:
            key: Idempotency-Key，也是任務 ID
            blog_url: 文章網址
        """
        request = {"op": "create", "job_id": key, "blog_url": blog_url, "parser": "ai"}

        result = self.backend.handle_event_at(Entry.JOB_SERVICE, request)

        self.assertIs(result["ok"], True)
        self.assertIs(result["created"], True)
        self.assertEqual(result["next"], "dispatch")

    # spectra-scenario: photo-jobs / Follow both kinds of jobs through the same routes
    # spectra-scenario: photo-jobs / Follow both kinds of jobs through the same routes / submissions of both kinds
    def test_follow_both_kinds_of_jobs_through_the_same_routes(self):
        """範例表的兩列：先提交，保存的任務有指定的 parser 與期限（建立時間加 480 秒），再以同一條 GET /api/jobs/{job_id}
        查詢，回 200 與 processing（結果還是 null，所以不帶 result）
        """
        rows = (
            ("regular", REGULAR_KEY, REGULAR_URL, self.submit_regular_job_to_the_job_service),
            ("ai", AI_KEY, AI_URL, self.submit_ai_job_as_the_go_function_would),
        )
        for parser, key, blog_url, submit in rows:
            with self.subTest(parser=parser):
                self.reset()

                submit(key, blog_url)
                status_response = self.backend.handle_event_at(Entry.JOB_SERVICE, job_status_event(key))

                stored_job = self.backend.s3.read_json(job_key(key))
                self.assertEqual(stored_job["parser"], parser)
                self.assertEqual(stored_job["expires_at"], EXPIRES_AT)
                self.assertEqual(stored_job["created_at"], CREATED_AT)
                self.assertEqual(status_response["statusCode"], 200)
                self.assertEqual(response_body(status_response), {"job_id": key, "status": "processing"})

    # spectra-scenario: photo-jobs / Refuse a body that selects an operation
    def test_refuse_a_body_that_selects_an_operation(self):
        """已完成的一般任務存在時，POST /api/photos 收到帶 action 的本文（不帶 key）：
        回 400 與重新整理的說明加上錯誤代碼 2015（action 是 blog_url 以外的成員），保存的任務沒有改動

        請求在檢查階段就被拒絕：沒有讀寫任何 S3 物件，也沒有呼叫任何函式，保存的任務文件原封不動。
        """
        stored_job = completed_regular_job(REGULAR_KEY, REGULAR_URL)
        self.backend.s3.seed_json(job_key(REGULAR_KEY), stored_job)
        event = api_request({"action": "status", "job_id": REGULAR_KEY})

        response = self.backend.handle_event_at(Entry.JOB_SERVICE, event)

        self.assertEqual(response["statusCode"], 400)
        self.assertEqual(response_body(response), {"error": RELOAD_MESSAGE})
        self.assertEqual(self.backend.s3.read_json(job_key(REGULAR_KEY)), stored_job)
        self.assertEqual(self.backend.s3.keys("jobs/"), [job_key(REGULAR_KEY)])
        self.assertEqual(self.backend.s3.calls, [], "不該讀或寫任何 S3 物件")
        self.assertEqual(self.backend.lambda_client.sync_invocations, [], "不該同步呼叫任何函式")
        self.assertEqual(self.backend.lambda_client.invocations, [], "不該派送任何事件")


if __name__ == "__main__":
    unittest.main()
