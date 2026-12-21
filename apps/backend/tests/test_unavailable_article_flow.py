"""看不到的文章的完整流程：從擷取 worker 到查詢任務，驗證 spec photo-jobs 的「不存在的文章以文章不存在的失敗結束」

和其他流程測試不同，這裡的擷取函式是真正的 download_images_from_naver_blog，只有瀏覽器換成 browser_fakes.py 的假 Playwright，
所以會走過整條路：Naver 的回應 → 擷取結果 → worker 送出 fail → 任務服務保存 → GET /api/jobs/{job_id} 的狀態碼。
一般任務的各列在這裡；AI 任務的各列由 Go 後端的測試涵蓋（查詢路由對 AI 任務的回應在 test_resource_routes.py）。
"""

import contextlib
import importlib
import io
import os
import unittest
from collections.abc import Iterator
from unittest import mock

from browser_fakes import FakeSyncPlaywright, FrameKind, PageBehavior, PageDialog, PageResponse
from flow_fakes import api_request, freeze_time, lambda_context, response_body
from flow_wiring import Backend, Entry, install_backend_fakes

# 擷取模組要在 flow_wiring 匯入之後才取得，這裡只是取同一個模組，不會重複註冊 worker
naver_module = importlib.import_module("extraction.naver")
# 真正的擷取函式：install_backend_fakes 會把模組裡的它換成替身，所以在那之前先記下來
REAL_EXTRACTION = naver_module.download_images_from_naver_blog

# 測試用的任務 ID
JOB_ID = "00000000-0000-4000-8000-000000000011"
# 任務文件在 S3 的位置
JOB_KEY = f"jobs/{JOB_ID}/{JOB_ID}_results.json"
# 測試用的文章網址
BLOG_URL = "https://blog.naver.com/user/1"
# 文章內容所在的 iframe 載入的網址
POST_VIEW_URL = "https://blog.naver.com/PostView.naver?blogId=user&logNo=1"
# 同一個部落格的文章列表：看不到的文章會被 Naver 帶到這裡
POST_LIST_URL = "https://blog.naver.com/PostList.naver?blogId=user"
# Naver 對已刪除的文章跳出的說明
DELETED_NOTICE = "게시물이 삭제되었거나 다른 페이지로 변경되었습니다."
# 固定時鐘的時間（UTC 秒），也是任務文件的 created_at
NOW = 1_700_000_000
# 文章不存在時給使用者看的固定說明
ARTICLE_NOT_FOUND_MESSAGE = "找不到這篇文章，可能已被刪除，或網址有誤。"
# 文章列表上的圖片元素：如果被當成這篇文章的照片，任務就會是 completed
ARTICLE_LIST_IMAGES = ({"data-lazy-src": "https://postfiles.pstatic.net/other/1.jpg?type=w80_blur"},)

# spec 範例表「不存在的文章」的一般任務三列
MISSING_ARTICLE_CASES = {
    "內嵌的文章頁回 404": PageBehavior(
        events_on_goto=(PageResponse(BLOG_URL, 200), PageResponse(POST_VIEW_URL, 404, frame=FrameKind.CHILD)),
        frame_url=POST_LIST_URL,
        image_elements=ARTICLE_LIST_IMAGES,
    ),
    "部落格不存在，文章頁回 404": PageBehavior(events_on_goto=(PageResponse(BLOG_URL, 404),)),
    "文章頁回 200，只有刪除說明": PageBehavior(
        events_on_goto=(PageResponse(BLOG_URL, 200), PageDialog(DELETED_NOTICE)),
        frame_url="https://section.blog.naver.com/",
    ),
}

# spec 範例表「不算不存在的情況」的一般任務兩列：假頁面的行為，以及應該保存的說明
OTHER_FAILURE_CASES = {
    "不公開，被帶到文章列表": (
        PageBehavior(
            events_on_goto=(
                PageResponse(BLOG_URL, 200),
                PageResponse(POST_VIEW_URL, 200, frame=FrameKind.CHILD),
                PageDialog("비공개 글 입니다."),
            ),
            frame_url=POST_LIST_URL,
            image_elements=ARTICLE_LIST_IMAGES,
        ),
        "無法讀取這篇文章，請確認網址是否正確，或稍後再試。",
    ),
    "仍在這篇文章，等不到圖片元素": (
        PageBehavior(
            events_on_goto=(PageResponse(BLOG_URL, 200),),
            image_wait_error=naver_module.PlaywrightTimeoutError("Timeout 10000ms exceeded"),
        ),
        "等待圖片元素超時",
    ),
}


@contextlib.contextmanager
def real_extraction_in(behavior: PageBehavior) -> Iterator[None]:
    """這段期間執行真正的擷取函式，瀏覽器換成依 behavior 反應的假 Playwright；印出的紀錄丟掉

    Args:
        behavior: 假頁面要做出的反應
    """
    with (
        mock.patch.object(naver_module, "download_images_from_naver_blog", REAL_EXTRACTION),
        mock.patch.object(naver_module, "sync_playwright", FakeSyncPlaywright(behavior)),
        mock.patch.dict(os.environ),
        contextlib.redirect_stdout(io.StringIO()),
    ):
        yield


def query_job(backend: Backend) -> dict:
    """送出 GET /api/jobs/{job_id}，查詢測試用的任務

    Args:
        backend: 接上替身的後端

    Returns:
        API Gateway 回應
    """
    return backend.handle_event_at(
        Entry.JOB_SERVICE,
        api_request(
            None,
            path=f"/api/jobs/{JOB_ID}",
            method="GET",
            route_key="GET /api/jobs/{job_id}",
            path_parameters={"job_id": JOB_ID},
        ),
    )


class UnavailableArticleFlowTest(unittest.TestCase):
    """擷取 worker 處理看不到的文章之後，任務怎麼保存、查詢怎麼回應"""

    def setUp(self):
        """固定時間，worker 的完成期限才不會因為測試執行的時間而改變"""
        freeze_time(self, NOW)

    def extract_and_query(self, behavior: PageBehavior) -> tuple[dict, dict]:
        """執行一次擷取 worker（瀏覽器依 behavior 反應）、把結果寫回任務，再查詢這個任務

        Args:
            behavior: 假頁面要做出的反應

        Returns:
            保存的任務文件，以及 GET /api/jobs/{job_id} 的回應
        """
        backend: Backend = install_backend_fakes(self)
        backend.s3.seed_json(
            JOB_KEY,
            {
                "job_id": JOB_ID,
                "status": "processing",
                "blog_url": BLOG_URL,
                "parser": "regular",
                "result": None,
                "created_at": NOW,
                "expires_at": NOW + 480,
            },
        )
        with real_extraction_in(behavior):
            backend.handle_event({"_async_worker": True, "_worker_type": "photos", "job_id": JOB_ID}, lambda_context())
            # fail 是非同步呼叫，要交給任務服務的入口，任務才會真的被寫成 failed
            backend.run_dispatched_workers()
            response = query_job(backend)
        return backend.s3.read_json(JOB_KEY), response

    # spectra-scenario: photo-jobs / 兩種任務對不存在的文章有相同的結果
    # spectra-scenario: photo-jobs / 兩種任務對不存在的文章有相同的結果 / 不存在的文章
    def test_answer_404_for_a_missing_article(self):
        """文章不存在的三種情況：任務以文章不存在失敗，查詢回 404 並帶同一句說明"""
        for name, behavior in MISSING_ARTICLE_CASES.items():
            with self.subTest(name=name):
                stored_job, response = self.extract_and_query(behavior)

                self.assertEqual(stored_job["status"], "failed")
                self.assertEqual(
                    stored_job["result"],
                    {
                        "total_images": 0,
                        "successful_downloads": 0,
                        "failure_downloads": 0,
                        "image_urls": [],
                        "errors": [ARTICLE_NOT_FOUND_MESSAGE],
                        "failure_category": "article_not_found",
                        "elapsed_time": 0.0,
                    },
                )
                self.assertEqual(response["statusCode"], 404)
                self.assertEqual(
                    response_body(response),
                    {
                        "job_id": JOB_ID,
                        "status": "failed",
                        "result": stored_job["result"],
                        "error": ARTICLE_NOT_FOUND_MESSAGE,
                    },
                )

    # spectra-scenario: photo-jobs / 重送不存在的文章的任務
    # spectra-scenario: photo-jobs / 重送不存在的文章的任務 / 重送的路由
    def test_answer_202_when_resubmitting_a_job_whose_article_does_not_exist(self):
        """文章不存在的任務重送：worker 認領過就算已受理，提交回 202，不再派送也不改寫任務，接著查詢才是 404

        從提交開始走完整條路，任務的狀態由程式自己寫出來，不手工準備（AI 任務那一列由 Go 的測試涵蓋）。
        """
        backend: Backend = install_backend_fakes(self)
        submission = {"blog_url": BLOG_URL}
        headers = {"Idempotency-Key": JOB_ID}
        with real_extraction_in(MISSING_ARTICLE_CASES["部落格不存在，文章頁回 404"]):
            backend.request(submission, headers=headers)
            backend.run_dispatched_workers()
            stored_job = backend.s3.read_json(JOB_KEY)
            invocation_count = len(backend.lambda_client.invocations)

            resubmitted = backend.request(submission, headers=headers)
            queried = query_job(backend)

        self.assertEqual(stored_job["status"], "failed")
        self.assertEqual(stored_job["result"]["failure_category"], "article_not_found")
        self.assertIsNotNone(stored_job["worker_claimed_at"])
        self.assertEqual(resubmitted["statusCode"], 202)
        self.assertEqual(response_body(resubmitted), {"job_id": JOB_ID, "status": "processing"})
        self.assertEqual(len(backend.lambda_client.invocations), invocation_count, "重送不該再派送 worker")
        self.assertEqual(backend.s3.read_json(JOB_KEY), stored_job, "保存的任務不該被改寫")
        self.assertEqual(queried["statusCode"], 404)
        self.assertEqual(response_body(queried)["error"], ARTICLE_NOT_FOUND_MESSAGE)

    # spectra-scenario: photo-jobs / 其他失敗不當成文章不存在
    # spectra-scenario: photo-jobs / 其他失敗不當成文章不存在 / 不算不存在的情況
    def test_answer_500_for_other_failures(self):
        """不公開的文章與等不到圖片的文章：任務失敗，但沒有失敗種類，查詢照舊回 500"""
        for name, (behavior, message) in OTHER_FAILURE_CASES.items():
            with self.subTest(name=name):
                stored_job, response = self.extract_and_query(behavior)

                self.assertEqual(stored_job["status"], "failed")
                self.assertEqual(stored_job["result"]["errors"], [message])
                self.assertEqual(stored_job["result"]["image_urls"], [])
                self.assertNotIn("failure_category", stored_job["result"])
                self.assertEqual(response["statusCode"], 500)
                self.assertNotIn("error", response_body(response))


if __name__ == "__main__":
    unittest.main()
