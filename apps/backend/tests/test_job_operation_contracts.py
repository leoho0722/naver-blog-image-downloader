"""任務服務寫入操作的共用範例測試：讀 contracts/job/operations.json，逐一以任務服務入口執行，比對回應與保存的任務

範例檔之後也給 Go 的客戶端測試共用，這個檔案確認任務服務的實際行為與範例相符：
- 每個範例都用全新的替身後端執行：先保存 stored（null 代表不保存），把現在時間固定在 now，再呼叫任務服務的入口；
  回應經過 JSON 來回後要等於 response，保存的任務要等於 stored_after（null 代表 S3 裡沒有這個任務）
- 每個寫入操作（包括 save_extraction_log）、必須出現的錯誤代號、提交的每一種下一步（next），以及帶 parser 為 regular 的 create 與 claim，
  都至少要有一個範例；少了就失敗，並列出缺少的名稱
- 提交、確認派送、認領與寫回四個範例能在同一個任務上依序執行，最後得到完成的任務
"""

import contextlib
import io
import json
import unittest

from flow_fakes import freeze_time
from flow_wiring import SHARED_JOB_OPERATIONS_PATH, install_backend_fakes, job_service_context, load_shared_job_cases

import job_service_app
from data_models import JobServiceErrorCode, JobServiceOperation, JobSubmissionNext

# 不放進共用範例的操作：get_packageable 只讀任務、不寫入，只有打包服務會呼叫
OPERATIONS_WITHOUT_EXAMPLES = frozenset({JobServiceOperation.GET_PACKAGEABLE})

# 每一個寫入操作都必須至少有一個範例；由列舉推導，之後新增操作時會自動要求範例
WRITE_OPERATIONS = tuple(operation for operation in JobServiceOperation if operation not in OPERATIONS_WITHOUT_EXAMPLES)

# 必須帶 parser 為 regular 的 create 與 claim 範例：一般任務也要經共用範例，Python 的任務服務與 Go 的測試才會一起決定怎麼處理
REGULAR_PARSER_OPERATIONS = (
    # 建立一般任務
    JobServiceOperation.CREATE,
    # 認領一般任務
    JobServiceOperation.CLAIM,
)

# 不放進共用範例的錯誤代號：unavailable 要讓同一個任務連續被搶先寫入才會出現，依 spec 不放範例，由 test_job_service_writes.py 涵蓋；
# not_ready 只有 get_packageable 會回
ERROR_CODES_WITHOUT_EXAMPLES = frozenset({JobServiceErrorCode.UNAVAILABLE, JobServiceErrorCode.NOT_READY})

# 必須出現在範例裡的錯誤代號；由列舉推導，之後新增代號時會自動要求範例
REQUIRED_ERROR_CODES = tuple(code for code in JobServiceErrorCode if code not in ERROR_CODES_WITHOUT_EXAMPLES)

# 一個任務從提交到完成會經過的範例，依序執行；四個範例用同一個任務 ID，now 由早到晚
COMPLETE_JOB_FLOW = (
    "create_new_job",
    "confirm_dispatch_records_acceptance",
    "claim_new_job",
    "complete_stores_result",
)


def load_examples() -> list[dict]:
    """讀取共用的寫入操作範例，回傳範例清單（每一筆是一個範例）"""
    return json.loads(SHARED_JOB_OPERATIONS_PATH.read_text(encoding="utf-8"))["examples"]


def missing_coverage(examples: list[dict]) -> list[str]:
    """找出範例裡缺少的寫入操作、必須出現的錯誤代號、提交的下一步與一般任務的範例，回傳排序後的名稱清單；沒有缺少時是空清單

    寫入操作看每個範例的 op；錯誤代號只看回應的 ok 是 false 時 error.code；提交的下一步只看回應的 ok 是 true 時的 next；
    一般任務的範例看 create 與 claim 的請求，parser 是不是 "regular"。
    名稱用字串值，例如少了 claim 的範例時回傳 ["claim"]；少了帶 regular 的 create 範例時回傳 ["create:regular"]；
    少了下一步是 failed 的範例時回傳 ["next:failed"]。

    Args:
        examples (list[dict]): 範例清單，每筆至少有 op、request 與 response

    Returns:
        list[str]: 缺少的操作、錯誤代號、下一步與一般任務範例的名稱，已排序
    """
    covered_operations = {example["op"] for example in examples}
    covered_codes = {
        example["response"]["error"]["code"] for example in examples if example["response"].get("ok") is False
    }
    covered_next = {
        example["response"]["next"]
        for example in examples
        if example["response"].get("ok") is True and "next" in example["response"]
    }
    regular_operations = {example["op"] for example in examples if example["request"].get("parser") == "regular"}
    missing = [operation.value for operation in WRITE_OPERATIONS if operation.value not in covered_operations]
    missing += [code.value for code in REQUIRED_ERROR_CODES if code.value not in covered_codes]
    missing += [f"next:{step.value}" for step in JobSubmissionNext if step.value not in covered_next]
    missing += [
        f"{operation.value}:regular"
        for operation in REGULAR_PARSER_OPERATIONS
        if operation.value not in regular_operations
    ]
    return sorted(missing)


class JobOperationContractsTest(unittest.TestCase):
    """共用寫入操作範例的測試：範例都要能以任務服務入口跑出相同的結果，而且範例涵蓋每個寫入操作與必須出現的錯誤代號"""

    # spectra-scenario: backend-job-service / Check the job service against the shared examples
    def test_check_the_job_service_against_the_shared_examples(self):
        """逐一以任務服務入口執行範例，每個範例用全新的替身後端，比對回應與保存的任務"""
        for example in load_examples():
            with self.subTest(name=example["name"]):
                backend = install_backend_fakes(self)
                freeze_time(self, example["now"])
                request = example["request"]
                job_id = request["job_id"]
                key = f"jobs/{job_id}/{job_id}_results.json"
                if example["stored"] is not None:
                    backend.s3.seed_json(key, example["stored"])

                # 任務服務會把 log 印到標準輸出（例如 job_result_ignored），這裡收掉，不影響比對
                with contextlib.redirect_stdout(io.StringIO()):
                    response = job_service_app.lambda_handler(request, job_service_context())

                # 經過 JSON 來回的回應，才是呼叫端實際收到的內容
                self.assertEqual(json.loads(json.dumps(response, ensure_ascii=False)), example["response"])
                if example["stored_after"] is None:
                    self.assertNotIn(key, backend.s3.objects)
                else:
                    self.assertEqual(backend.s3.read_json(key), example["stored_after"])

    def test_run_one_job_through_the_examples_in_order(self):
        """依序執行提交、確認派送、認領與寫回：每一步都接著前一步保存的任務，最後得到完成的任務"""
        examples = {example["name"]: example for example in load_examples()}
        backend = install_backend_fakes(self)
        job_id = examples[COMPLETE_JOB_FLOW[0]]["request"]["job_id"]
        for name in COMPLETE_JOB_FLOW:
            example = examples[name]
            with self.subTest(name=name):
                self.assertEqual(example["request"]["job_id"], job_id)
                freeze_time(self, example["now"])
                with contextlib.redirect_stdout(io.StringIO()):
                    response = job_service_app.lambda_handler(example["request"], job_service_context())
                self.assertIs(response["ok"], True)
                self.assertEqual(response.get("next"), example["response"].get("next"))
                self.assertEqual(response["job"]["status"], example["response"]["job"]["status"])
        # complete_stores_result 的起點沒有派送確認時間，這裡真的確認過，所以只差這一個欄位
        confirmed_at = examples["confirm_dispatch_records_acceptance"]["now"]
        self.assertEqual(
            backend.s3.read_json(f"jobs/{job_id}/{job_id}_results.json"),
            examples["complete_stores_result"]["stored_after"] | {"dispatch_confirmed_at": confirmed_at},
        )

    def test_report_a_missing_next_value(self):
        """拿掉回某個下一步的所有範例時，缺少清單要列出它；每一種下一步都試一次"""
        for step in JobSubmissionNext:
            with self.subTest(next=step.value):
                remaining = [example for example in load_examples() if example["response"].get("next") != step.value]
                self.assertIn(f"next:{step.value}", missing_coverage(remaining))

    def test_name_every_example_uniquely(self):
        """每個範例的 name 都是非空字串，而且彼此不重複；名稱重複時，失敗訊息就分不出是哪一個範例"""
        names = [example["name"] for example in load_examples()]
        for name in names:
            self.assertIsInstance(name, str)
            self.assertNotEqual(name, "")
        duplicated = sorted({name for name in names if names.count(name) > 1})
        self.assertEqual(duplicated, [], f"有重複的範例名稱：{duplicated}")

    def test_cover_every_write_operation_and_code(self):
        """每個寫入操作（包括 save_extraction_log）、必須出現的錯誤代號，以及帶 regular 的 create 與 claim，
        都至少有一個範例；缺少時，失敗訊息會列出缺少的名稱
        """
        missing = missing_coverage(load_examples())
        self.assertEqual(missing, [], f"範例缺少這些寫入操作、錯誤代號或一般任務範例：{missing}")

    # spectra-scenario: backend-job-service / Require an example for every operation and code
    def test_name_a_missing_operation(self):
        """拿掉所有 claim 範例後，missing_coverage 會列出 claim，證明少了操作時上面的覆蓋測試會失敗並列出它"""
        examples = [example for example in load_examples() if example["op"] != "claim"]
        self.assertIn("claim", missing_coverage(examples))

    def test_name_a_missing_save_extraction_log_example(self):
        """拿掉所有 save_extraction_log 範例後，missing_coverage 會列出 save_extraction_log"""
        examples = [example for example in load_examples() if example["op"] != "save_extraction_log"]
        self.assertIn("save_extraction_log", missing_coverage(examples))

    def test_name_a_missing_regular_example(self):
        """拿掉所有帶 regular 的範例後，missing_coverage 會列出 create 與 claim 各缺一個一般任務範例"""
        examples = [example for example in load_examples() if example["request"].get("parser") != "regular"]
        missing = missing_coverage(examples)
        self.assertIn("create:regular", missing)
        self.assertIn("claim:regular", missing)

    def test_include_a_job_written_by_claim(self):
        """共用任務案例的 claimed_with_token 是由 claim 寫入的任務，帶著非空的認領代號與請求識別碼"""
        job = load_shared_job_cases()["claimed_with_token"]
        self.assertIsInstance(job["worker_claim_token"], str)
        self.assertNotEqual(job["worker_claim_token"], "")
        self.assertIsInstance(job["worker_request_id"], str)
        self.assertNotEqual(job["worker_request_id"], "")


if __name__ == "__main__":
    unittest.main()
