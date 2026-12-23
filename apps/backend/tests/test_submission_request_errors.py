"""提交請求錯誤代碼的測試：代碼表和共用檔相同、查不到的代碼，以及共用檔的每個案例在任務服務的路由得到同一個代碼

前兩組測試（SubmissionRequestErrorCodeTableTests、SubmissionRequestErrorMeaningTests）只看
submission_request_errors（只匯入標準函式庫的純模組），不建立任務、不連網、也不碰 S3。
代碼表以 contracts/job/submission_request_errors.json 的 codes 為準：Python 與 Go 兩邊的測試都讀這一份，
所以代碼的名稱、數值與說明改了，兩邊都要一起改，不一樣的那一邊測試就會失敗。
未知代碼的說明文字在這裡逐字寫出，不從被測模組取得，所以說明被改錯時測試會失敗。

後兩組測試（JobServiceSharedCasesTests、JobServiceBodyProblemCodeTests）把共用檔的 cases 逐筆組成
POST /api/photos 的事件，直接交給任務服務的入口（Backend.handle_event_at(Entry.JOB_SERVICE, ...)），
S3 與 Lambda 都是記憶體替身，不會連到真正的 AWS；斷言回應、submit_rejected 紀錄的代碼，以及沒有呼叫任何任務服務操作或 Lambda。
"""

import contextlib
import importlib.util
import io
import json
import unittest
from pathlib import Path
from types import ModuleType
from unittest import mock

from flow_fakes import api_request, event_json_lines, response_body
from flow_wiring import Entry, install_backend_fakes

import request_body
from submission_request_errors import (
    SUBMISSION_REQUEST_ERROR_MEANINGS,
    SubmissionRequestErrorCode,
    submission_request_error_meaning,
)

# 提交請求錯誤代碼的共用檔路徑：repo 根目錄的 contracts/job/submission_request_errors.json
SHARED_SUBMISSION_REQUEST_ERRORS_PATH = (
    Path(__file__).resolve().parents[3] / "contracts" / "job" / "submission_request_errors.json"
)

# 產生共用檔的腳本；contracts/ 不是 Python 套件，所以依路徑載入
GENERATOR_PATH = SHARED_SUBMISSION_REQUEST_ERRORS_PATH.parent / "scripts" / "generate_submission_request_errors.py"

# 查不到代碼時，應該回傳的說明文字：逐字寫出，不從被測模組取得
UNKNOWN_CODE_MEANING = "未知的錯誤代碼"
# 提交事件的路徑：POST /api/photos，routeKey 由方法與路徑組成
PHOTOS_PATH = "/api/photos"
# 請求格式錯誤時回給使用者的說明（還沒有接上錯誤代碼）：本文、Idempotency-Key 不合格；逐字寫出，不從被測模組取得
REQUEST_FORMAT_MESSAGE = "這次送出的內容無法處理，請重新整理頁面後再試一次。"
# 文章網址沒有帶或不合格時回給使用者的說明（還沒有接上錯誤代碼）；逐字寫出，不從被測模組取得
ARTICLE_URL_MESSAGE = "請貼上單篇 Naver 部落格文章的網址。"
# 回文章網址說明的兩個代碼：2021 沒有帶文章網址、2022 文章網址不是單篇 Naver 部落格文章；其他代碼都回請求格式說明
ARTICLE_URL_ERROR_CODES = (2021, 2022)
# 合格的 Idempotency-Key：只用在下面「合格的請求」，讓請求通過鍵的檢查、走到本文檢查那一步
VALID_KEY = "00000000-0000-4000-8000-000000000011"
# 合格的文章網址：只用在下面「合格的請求」，讓請求通過網址的檢查、走到本文檢查那一步
VALID_BLOG_URL = "https://blog.naver.com/user/12345"
# 提交被拒絕時印的紀錄事件名稱
SUBMIT_REJECTED_EVENT = "submit_rejected"


def load_shared_codes() -> list[dict]:
    """讀出共用檔的代碼表（codes），每一項有 value（數值）、name（成員名稱）與 meaning（說明）

    Returns:
        共用檔 codes 的內容，順序和檔案相同
    """
    shared_file = json.loads(SHARED_SUBMISSION_REQUEST_ERRORS_PATH.read_text(encoding="utf-8"))
    return shared_file["codes"]


def load_shared_cases() -> list[dict]:
    """讀出共用檔的案例（cases），每一項有 name、body、headers 與 error_code

    Returns:
        共用檔 cases 的內容，順序和檔案相同
    """
    shared_file = json.loads(SHARED_SUBMISSION_REQUEST_ERRORS_PATH.read_text(encoding="utf-8"))
    return shared_file["cases"]


def load_generator() -> ModuleType:
    """依路徑載入產生共用檔的腳本，回傳模組物件"""
    module_spec = importlib.util.spec_from_file_location("generate_submission_request_errors", GENERATOR_PATH)
    module = importlib.util.module_from_spec(module_spec)
    module_spec.loader.exec_module(module)
    return module


def source_spec_paths(generator: ModuleType) -> list[Path]:
    """列出共用檔可以依據的 spec：主 spec，加上還沒封存、改了這個需求的 delta spec

    change 實作完到封存之前，共用檔依 delta spec 產生；change 還沒實作時，共用檔仍依主 spec 產生。兩種都算一致。
    限制：只要和其中一份相同就算一致，分不出是不是正要上線的那一份。擱置的 change 留在 openspec/changes/ 時，
    共用檔照它產生也會通過；不打算實作的 change 要移走。
    """
    changes = generator.REPOSITORY_ROOT / "openspec" / "changes"
    return [generator.DEFAULT_SPEC_PATH] + [
        path
        for path in sorted(changes.glob("*/specs/photo-jobs/spec.md"))
        if generator.REQUIREMENT_HEADING in path.read_text(encoding="utf-8").splitlines()
    ]


class SharedFileMatchesSpecTests(unittest.TestCase):
    """共用檔和 spec 一致：檔案等於產生器從 spec 產生的內容，本文裡也沒有真正的代理字元"""

    def test_the_shared_file_is_what_the_generator_produces(self):
        """逐字元比對；不同時照 contracts/job/README.md 的指令重新產生，不要手改 JSON

        先比主 spec，一致就通過，進行中的 change 寫到一半也不影響別的 PR；
        不一致時才看 delta spec，解析不了的只列在失敗訊息裡。
        """
        generator = load_generator()
        shared_file = SHARED_SUBMISSION_REQUEST_ERRORS_PATH.read_text(encoding="utf-8")
        main_spec, *delta_specs = source_spec_paths(generator)
        main_content = generator.generate(main_spec)
        if shared_file == main_content:
            return
        checked = []
        for path in delta_specs:
            try:
                if shared_file == generator.generate(path):
                    return
                checked.append(f"{path}：內容不同")
            except SystemExit as error:
                checked.append(f"{path}：無法解析（{error}）")
        self.assertEqual(shared_file, main_content, f"也和這些 delta spec 不一致：{checked}")

    def test_no_body_holds_a_real_surrogate(self):
        """本文只能有代理字元的跳脫寫法，不能有真正的代理字元，否則兩個後端讀到的不是同一段文字"""
        for case in load_shared_cases():
            with self.subTest(name=case["name"]):
                self.assertFalse(any("\ud800" <= character <= "\udfff" for character in case["body"]))


class GeneratorRejectsUnknownSpecTests(unittest.TestCase):
    """產生器遇到不認得的 spec 寫法時明確失敗，不猜測，也不默默產生錯的共用檔"""

    def setUp(self):
        """載入產生器，並讀出主 spec 的內容，讓每個測試各改一處"""
        self.generator = load_generator()
        self.spec_text = self.generator.DEFAULT_SPEC_PATH.read_text(encoding="utf-8")

    def assert_changed_spec_is_rejected(self, old: str, new: str, message: str):
        """把 spec 裡的 old 換成 new，產生器要以帶說明的訊息結束

        Args:
            old: 要換掉的文字，主 spec 裡一定要有
            new: 換上去的文字
            message: 失敗訊息要包含的文字
        """
        self.assertIn(old, self.spec_text, "主 spec 裡找不到要換掉的文字，這個案例等於沒有測")
        with self.assertRaises(SystemExit) as raised:
            self.generator.shared_file(self.spec_text.replace(old, new))
        self.assertIn(message, str(raised.exception))

    def test_reject_text_descriptions_that_are_not_defined(self):
        """括號不成對的碼位，以及說是 Tab 但碼位不是 U+0009 的寫法，都不接受"""
        for description in ("U+000B)", "a tab character (U+0009", "a tab character (U+0041)"):
            with self.subTest(description=description):
                with self.assertRaises(SystemExit) as raised:
                    self.generator.text_of(description)
                self.assertIn("不認得的寫法", str(raised.exception))

    def test_reject_a_spec_whose_tables_changed_shape(self):
        """代碼表的標題列、範例表的標題或某一列的欄數改變時，訊息要指出是哪一張表"""
        cases = (
            ("代碼表的欄位改名", "| Value | Member | Meaning (", "| Code | Member | Meaning (", "找不到標題列"),
            ("範例表的標題改名", "##### Example: requests and their codes", "##### Example: renamed", "找不到範例表"),
            ("某一列多一欄", "| cut off after the decimal point |", "| cut off | after the point |", "應該每列"),
        )
        for name, old, new, message in cases:
            with self.subTest(name=name):
                self.assert_changed_spec_is_rejected(old, new, message)

    def test_reject_values_that_would_not_be_valid_json(self):
        """布林值與 None 照 str() 寫出來不是合法的 JSON，所以直接失敗；小數也不在產生的內容裡"""
        for value in (True, None, 1.5):
            with self.subTest(value=value), self.assertRaises(TypeError):
                self.generator.json_text({"value": value})


class SubmissionRequestErrorCodeTableTests(unittest.TestCase):
    """代碼表和共用檔逐項相同：名稱、數值與說明都一樣，兩個方向都比，不多也不少"""

    # spectra-scenario: photo-jobs / Every implementation agrees on the shared submission cases
    def test_members_values_and_meanings_match_the_shared_codes(self):
        """共用檔 codes 的每一項，在列舉裡都有名稱與數值相同的成員，對照表與查詢函式也回傳相同的說明"""
        for entry in load_shared_codes():
            with self.subTest(name=entry["name"]):
                # 用名稱查成員：共用檔有、列舉沒有的名稱會在這裡以 KeyError 讓子測試失敗
                member = SubmissionRequestErrorCode[entry["name"]]
                self.assertEqual(member.value, entry["value"], "成員的數值要和共用檔相同")
                self.assertEqual(
                    SUBMISSION_REQUEST_ERROR_MEANINGS[entry["value"]],
                    entry["meaning"],
                    "對照表的說明要和共用檔逐字相同",
                )
                self.assertEqual(
                    submission_request_error_meaning(entry["value"]),
                    entry["meaning"],
                    "查詢函式以數值查到的說明要和共用檔逐字相同",
                )
                self.assertEqual(
                    submission_request_error_meaning(member),
                    entry["meaning"],
                    "查詢函式以成員查到的說明要和共用檔逐字相同",
                )

    # spectra-scenario: photo-jobs / Every implementation agrees on the shared submission cases
    def test_enum_and_meanings_have_nothing_more_than_the_shared_codes(self):
        """列舉的成員與對照表的項目，不比共用檔的 codes 多：多出來的代碼共用檔沒有，Go 那一邊就不會有

        共用檔本身也不能有重複的名稱或數值，否則逐項比對會漏掉被蓋掉的那一項。
        """
        shared_codes = load_shared_codes()
        shared_names = [entry["name"] for entry in shared_codes]
        shared_values = [entry["value"] for entry in shared_codes]
        self.assertEqual(len(set(shared_names)), len(shared_names), "共用檔的成員名稱不能重複")
        self.assertEqual(len(set(shared_values)), len(shared_values), "共用檔的數值不能重複")

        # 列舉的成員：用名稱集合比對，IntEnum 若有兩個名稱共用同一個數值，後一個會變成別名，不會出現在迭代裡，
        # 所以另外比對成員總數與 __members__（含別名）的數量
        self.assertEqual({member.name for member in SubmissionRequestErrorCode}, set(shared_names))
        self.assertEqual(len(SubmissionRequestErrorCode), len(shared_codes), "列舉的成員數要等於共用檔的代碼數")
        self.assertEqual(
            len(SubmissionRequestErrorCode.__members__),
            len(shared_codes),
            "列舉不能有別名（兩個名稱共用同一個數值）",
        )
        # 對照表的鍵：剛好是共用檔的數值，不多也不少
        self.assertEqual(set(SUBMISSION_REQUEST_ERROR_MEANINGS), set(shared_values))
        self.assertEqual(len(SUBMISSION_REQUEST_ERROR_MEANINGS), len(shared_codes))


class SubmissionRequestErrorMeaningTests(unittest.TestCase):
    """查不到代碼的說明：不在表裡的數值與不是整數的值，都回傳「未知的錯誤代碼」，不拋出例外"""

    # spectra-scenario: photo-jobs / Look up the meaning of an unknown code
    def test_unknown_codes_return_the_unknown_meaning(self):
        """2000 與 1001 都不在提交請求的代碼表裡（1001 是打包的代碼，不是提交的），回傳「未知的錯誤代碼」"""
        for code_value in (2000, 1001):
            with self.subTest(code_value=code_value):
                self.assertEqual(submission_request_error_meaning(code_value), UNKNOWN_CODE_MEANING)

    def test_values_that_are_not_integers_return_the_unknown_meaning(self):
        """不是整數的值（文字、None、清單等）也回傳「未知的錯誤代碼」，不拋出例外；數值寫成文字也一樣查不到"""
        for value in ("2011", "", None, [2011], 2011.0, {"code": 2011}):
            with self.subTest(value=value):
                self.assertEqual(submission_request_error_meaning(value), UNKNOWN_CODE_MEANING)


class JobServiceSharedCasesTests(unittest.TestCase):
    """共用檔 cases 的每一筆，組成 POST /api/photos 的事件送進任務服務的路由，回應與紀錄都是那一筆的代碼"""

    def setUp(self):
        """換上 S3、Lambda 與 AWS client 的記憶體替身；每一筆案例之前會再換一組全新的"""
        self.backend = install_backend_fakes(self)

    def submit_case(self, case: dict) -> tuple[dict, str]:
        """把案例組成事件交給任務服務的入口，回傳回應與這次呼叫印到標準輸出的文字

        事件的 body 是案例的 body 原文字（不經過 json.dumps，壞掉的 JSON 才送得出去），headers 照案例，不是 base64。

        Args:
            case: 共用檔 cases 的一筆
        """
        event = api_request({}, path=PHOTOS_PATH, method="POST", headers=case["headers"])
        event["body"] = case["body"]
        output = io.StringIO()
        with contextlib.redirect_stdout(output):
            response = self.backend.handle_event_at(Entry.JOB_SERVICE, event)
        return response, output.getvalue()

    # spectra-scenario: photo-jobs / Every implementation agrees on the shared submission cases
    # spectra-scenario: photo-jobs / Name the reason for each rejected submission
    # spectra-scenario: photo-jobs / Pick the first problem in the fixed order
    # spectra-scenario: photo-jobs / Read a number cut off before its digits as malformed JSON
    # spectra-scenario: photo-jobs / Name the reason for each rejected submission / requests and their codes
    # spectra-scenario: photo-jobs / Pick the first problem in the fixed order / requests with several problems
    # spectra-scenario: photo-jobs / Read a number cut off before its digits as malformed JSON / numbers at the top level
    def test_every_shared_case_gets_its_code_from_the_job_service_route(self):
        """每一筆案例：回 HTTP 400，error 是說明加上「（錯誤代碼：N）」（2021、2022 用文章網址的說明，其他用請求格式的說明），
        submit_rejected 紀錄剛好一行，帶那一筆的 error_code（整數）與它的 error_meaning，沒有呼叫任何任務服務操作或 Lambda
        """
        cases = load_shared_cases()
        meanings = {entry["value"]: entry["meaning"] for entry in load_shared_codes()}
        self.assertGreater(len(cases), 0, "共用檔沒有任何案例，這個測試就是空轉")
        names = [case["name"] for case in cases]
        self.assertTrue(all(isinstance(name, str) and name != "" for name in names), "每一筆案例都要有非空的名稱")
        self.assertEqual(len(set(names)), len(names), "案例的名稱不能重複，subTest 才分得出是哪一筆")
        for case in cases:
            with self.subTest(name=case["name"]):
                # 每一筆案例都換一組全新的替身，前一筆留下的紀錄與呼叫才不會干擾這一筆的斷言
                self.backend = install_backend_fakes(self)
                error_code = case["error_code"]
                message = ARTICLE_URL_MESSAGE if error_code in ARTICLE_URL_ERROR_CODES else REQUEST_FORMAT_MESSAGE

                response, output = self.submit_case(case)

                self.assertEqual(response["statusCode"], 400)
                self.assertEqual(response_body(response), {"error": f"{message}（錯誤代碼：{error_code}）"})
                expected_entry = {
                    "event": SUBMIT_REJECTED_EVENT,
                    "http_status": 400,
                    "reason": "invalid_request",
                    "error_code": error_code,
                    "error_meaning": meanings[error_code],
                }
                printed = [json.loads(line) for line in event_json_lines(output, SUBMIT_REJECTED_EVENT)]
                self.assertEqual(printed, [expected_entry], "剛好一行 submit_rejected，代碼與說明都是這一筆的")
                self.assertEqual(self.backend.s3.calls, [], "不該讀或寫任何 S3 物件，也就是沒有呼叫任何任務服務操作")
                self.assertEqual(self.backend.lambda_client.invocations, [], "不該派送任何事件")
                self.assertEqual(self.backend.lambda_client.sync_invocations, [], "不該同步呼叫任何函式")


class JobServiceBodyProblemCodeTests(unittest.TestCase):
    """路由對 request_body 回報的每一個原因，都有自己的代碼；沒有對應的原因不會被放行"""

    # request_body 回報的五個原因各自對應的代碼：逐一寫出，不從被測模組取得
    EXPECTED_CODES = {
        request_body.RequestBodyProblem.NOT_JSON: 2011,
        request_body.RequestBodyProblem.TRAILING_DATA: 2012,
        request_body.RequestBodyProblem.TEXT_NOT_ENCODABLE: 2017,
        request_body.RequestBodyProblem.NOT_OBJECT: 2013,
        request_body.RequestBodyProblem.MEMBER_NAME_REPEATED: 2014,
    }

    def setUp(self):
        """換上 S3、Lambda 與 AWS client 的記憶體替身"""
        self.backend = install_backend_fakes(self)

    def valid_event(self) -> dict:
        """組出能通過 base64、大小檢查的提交事件：本文是合格的 JSON，標頭有合格的 Idempotency-Key"""
        event = api_request({"blog_url": VALID_BLOG_URL}, path=PHOTOS_PATH, method="POST")
        event["headers"] = {"Idempotency-Key": VALID_KEY}
        return event

    def test_every_body_problem_has_an_expected_code(self):
        """預期代碼表涵蓋 RequestBodyProblem 的每一個成員：之後 request_body 新增原因時，這個測試會提醒補代碼"""
        self.assertEqual(set(self.EXPECTED_CODES), set(request_body.RequestBodyProblem))

    def test_answer_every_body_problem_with_its_own_code(self):
        """request_body 回報任何一個原因，路由都回 400 與那個原因的代碼，並以兩個選項都開啟的方式檢查本文"""
        for problem, error_code in self.EXPECTED_CODES.items():
            with self.subTest(problem=problem.name):
                self.backend = install_backend_fakes(self)
                event = self.valid_event()
                inspection = request_body.RequestBodyInspection(body=None, problem=problem)

                output = io.StringIO()
                with (
                    mock.patch.object(request_body, "inspect_request_body", return_value=inspection) as inspect_mock,
                    contextlib.redirect_stdout(output),
                ):
                    response = self.backend.handle_event_at(Entry.JOB_SERVICE, event)

                inspect_mock.assert_called_once_with(event, reject_duplicate_member_names=True, numbers_as_decimal=True)
                self.assertEqual(response["statusCode"], 400)
                self.assertEqual(
                    response_body(response), {"error": f"{REQUEST_FORMAT_MESSAGE}（錯誤代碼：{error_code}）"}
                )
                printed = [json.loads(line) for line in event_json_lines(output.getvalue(), SUBMIT_REJECTED_EVENT)]
                self.assertEqual([entry["error_code"] for entry in printed], [error_code])
                self.assertEqual(self.backend.s3.calls, [])
                self.assertEqual(self.backend.lambda_client.invocations, [])

    def test_do_not_let_through_a_body_problem_without_a_code(self):
        """沒有對應代碼的原因（或沒有原因卻也沒有內容）是程式有誤：以 RuntimeError 結束，不回 202、不建立任務、不呼叫任何函式"""
        broken_inspections = (
            ("problem_without_a_code", request_body.RequestBodyInspection(body=None, problem="a_new_problem")),
            ("neither_problem_nor_body", request_body.RequestBodyInspection(body=None, problem=None)),
        )
        for case_name, inspection in broken_inspections:
            with self.subTest(case_name=case_name):
                self.backend = install_backend_fakes(self)

                with (
                    mock.patch.object(request_body, "inspect_request_body", return_value=inspection),
                    contextlib.redirect_stdout(io.StringIO()),
                    self.assertRaises(RuntimeError),
                ):
                    self.backend.handle_event_at(Entry.JOB_SERVICE, self.valid_event())

                self.assertEqual(self.backend.s3.calls, [])
                self.assertEqual(self.backend.lambda_client.invocations, [])
                self.assertEqual(self.backend.lambda_client.sync_invocations, [])


if __name__ == "__main__":
    unittest.main()
