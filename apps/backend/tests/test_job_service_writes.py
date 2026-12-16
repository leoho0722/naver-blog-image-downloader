"""任務服務寫入操作的測試：目前只有「只在不存在時建立任務」的基礎，之後各個寫入操作的測試會加在這個檔案

這裡直接呼叫 jobs.repository.create_job_if_absent，用記憶體 S3 確認三件事：
- 任務不存在時會建立，而且寫入時帶著 IfNoneMatch="*" 的條件
- 任務已存在時拋出 ConditionalWriteConflict，原本的任務內容與 ETag 都不變
- 其他 S3 錯誤（例如 AccessDenied）照常往外拋，不會被當成衝突
"""

import unittest

from botocore.exceptions import ClientError
from flow_wiring import install_backend_fakes

from jobs import repository

# 測試用的任務 ID
JOB_ID = "job-1"
# 測試用的部落格文章網址
BLOG_URL = "https://blog.naver.com/user/1"
# 測試用的建立時間（UTC 秒）
CREATED_AT = 1_000
# 要建立的新任務文件：處理中、還沒有結果
NEW_JOB = {
    "job_id": JOB_ID,
    "status": "processing",
    "blog_url": BLOG_URL,
    "result": None,
    "created_at": CREATED_AT,
}
# 事先保存在 S3 的既有任務：已完成，用來確認建立時不會被覆蓋
STORED_JOB = {
    "job_id": JOB_ID,
    "status": "completed",
    "blog_url": BLOG_URL,
    "result": None,
    "created_at": CREATED_AT,
}


def job_key(job_id: str) -> str:
    """回傳任務文件在 S3 的位置

    測試檔可以直接寫這個字串，架構看守只檢查 src/ 底下的程式。

    Args:
        job_id: 任務 ID
    """
    return f"jobs/{job_id}/{job_id}_results.json"


class CreateJobIfAbsentTest(unittest.TestCase):
    """只在不存在時建立任務：不存在就寫入，已存在就拋出衝突且不覆蓋"""

    def test_create_the_job_when_nothing_is_stored(self):
        """任務文件不存在時：S3 裡的文件等於傳入的任務，寫入時帶著 IfNoneMatch 為 "*" 的條件"""
        backend = install_backend_fakes(self)

        repository.create_job_if_absent(JOB_ID, NEW_JOB)

        self.assertEqual(backend.s3.read_json(job_key(JOB_ID)), NEW_JOB)
        calls = backend.s3.calls_to("put_object", job_key(JOB_ID))
        self.assertEqual(len(calls), 1)
        self.assertEqual(calls[0].params["IfNoneMatch"], "*")

    def test_refuse_to_overwrite_a_stored_job(self):
        """任務文件已存在時：拋出 ConditionalWriteConflict，原本的內容與 ETag 都不變"""
        backend = install_backend_fakes(self)
        etag = backend.s3.seed_json(job_key(JOB_ID), STORED_JOB)

        with self.assertRaises(repository.ConditionalWriteConflict):
            repository.create_job_if_absent(JOB_ID, NEW_JOB)

        self.assertEqual(backend.s3.read_json(job_key(JOB_ID)), STORED_JOB)
        self.assertEqual(backend.s3.objects[job_key(JOB_ID)].etag, etag)

    def test_do_not_turn_other_s3_errors_into_a_conflict(self):
        """其他 S3 錯誤（例如 AccessDenied）照常往外拋，不會被當成衝突，也不會寫入任何內容"""
        backend = install_backend_fakes(self)
        backend.s3.fail("put_object", job_key(JOB_ID), "AccessDenied", 403)

        with self.assertRaises(ClientError) as raised:
            repository.create_job_if_absent(JOB_ID, NEW_JOB)

        self.assertEqual(raised.exception.response["Error"]["Code"], "AccessDenied")
        self.assertEqual(backend.s3.keys(), [])


if __name__ == "__main__":
    unittest.main()
