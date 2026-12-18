"""把 flow_fakes.py 的替身接到後端：測試裡唯一知道後端程式結構的地方。

流程測試只透過這裡取得 Lambda 入口與替身。之後搬移後端程式時，只改這個檔案的接線
（要替換的模組與屬性、共用任務案例的路徑），flow_fakes.py 與測試案例都不改。
"""

import json
import os
import sys
import tempfile
from dataclasses import dataclass, field
from enum import StrEnum
from pathlib import Path
from typing import Any
from unittest import mock

import boto3
import httpx
from flow_fakes import (
    INVOKED_FUNCTION_ARN,
    EventLog,
    FakeAwsClients,
    FakeExtraction,
    FakeImageServer,
    FakeLambda,
    FakeS3,
    LambdaInvocation,
    api_request,
    lambda_context,
)

from data_models import DownloadResult

# 流程測試用的 bucket 名稱，刻意不同於正式的預設名稱，這樣才分得出後端有沒有照環境變數去讀
TEST_BUCKET_NAME = "naver-flow-test-bucket"

# 後端在匯入時就會讀取 S3_BUCKET_NAME，所以這行必須放在匯入後端之前，之後才設定就來不及了。
# 不能沿用預設名稱，因為預設名稱就是正式 bucket 的名稱。後端搬移時若讀錯變數名，
# 或直接寫死預設值，用預設名稱測試仍會通過，bucket 檢查就抓不到這個錯誤。
# 這裡直接指定，即使開發者的環境已設定變數也會換成測試名稱；不用 setdefault，
# 否則環境若已設成預設名稱，setdefault 不會覆蓋，bucket 檢查就會悄悄失效。
os.environ["S3_BUCKET_NAME"] = TEST_BUCKET_NAME

# 正式模板 infra/photo-resources.yaml 為打包 worker 設定的 IMAGE_HOSTS：三個核准的圖片主機。
# 流程測試與正式環境用同一份清單，這樣一般任務與 AI 任務的圖片網址只要用到清單以外的主機，測試就會抓到。
# 後端在每次打包時才讀這個環境變數，但仍和 S3_BUCKET_NAME 放在匯入後端之前一起設定；
# 同樣用直接指定而不是 setdefault，即使開發者的環境已設定這個變數（例如少列了一個主機），
# 也會換成正式模板的值，否則測試結果會隨開發者的環境而不同。
PRODUCTION_IMAGE_HOSTS = "postfiles.pstatic.net,mblogthumb-phinf.pstatic.net,blogfiles.pstatic.net"
os.environ["IMAGE_HOSTS"] = PRODUCTION_IMAGE_HOSTS

# 打包服務函式的名稱：和原函式的名稱 photos 不同，測試才分得出事件送到了哪一支函式
PACKAGER_FUNCTION_NAME = "packager"

# 打包服務函式的 ARN：和原函式的 ARN（flow_fakes.INVOKED_FUNCTION_ARN）不同。
# 打包服務派送打包 worker 時，會以它自己 context 裡的這個 ARN 呼叫自己
PACKAGER_FUNCTION_ARN = "arn:aws:lambda:us-east-1:123456789012:function:packager"

# 正式模板仍為照片函式設定 PACKAGER_FUNCTION_NAME（打包服務函式的名稱），但照片函式的程式不再使用它：
# 照片函式不呼叫打包服務，打包都由 API Gateway 直接送到打包服務。Lambda 替身仍以這個名稱登記打包服務，
# 測試以它確認照片函式沒有呼叫打包服務（對這個名稱沒有任何同步呼叫）。
# 和其他環境變數一起放在匯入後端之前設定，同樣用直接指定而不是 setdefault：
# 即使開發者的環境已設定這個變數（例如設成別的值或空字串），也會換成測試用的名稱，
# 否則照片函式若誤呼叫打包服務，測試會找不到登記在 Lambda 替身上的函式，測試結果也會隨開發者的環境而不同。
os.environ["PACKAGER_FUNCTION_NAME"] = PACKAGER_FUNCTION_NAME

# 任務服務函式的名稱：和原函式的名稱 photos、打包服務的名稱 packager 都不同，測試才分得出事件送到了哪一支函式
JOB_SERVICE_FUNCTION_NAME = "job-service"

# 任務服務函式的 ARN：和原函式、打包服務的 ARN 都不同。任務服務不使用 context，這個值只是讓它的 context 完整，
# 與另外兩支函式的 context 形狀一致。擷取 worker 會以非同步呼叫送 complete 與 fail 給任務服務，
# run_dispatched_workers 依函式名稱或這個 ARN 都把非同步呼叫交給任務服務的入口
JOB_SERVICE_FUNCTION_ARN = "arn:aws:lambda:us-east-1:123456789012:function:job-service"

# 正式模板為打包服務函式設定的 JOB_SERVICE_FUNCTION_NAME：打包服務以這個名稱同步呼叫任務服務。
# 客戶端（jobs.client）每次呼叫才讀這個環境變數，但仍和其他環境變數一起放在匯入後端之前設定；
# 同樣用直接指定而不是 setdefault，即使開發者的環境已設定這個變數（例如設成別的值或空字串），
# 也會換成測試用的名稱，否則客戶端會找不到登記在 Lambda 替身上的任務服務，測試結果也會隨開發者的環境而不同。
os.environ["JOB_SERVICE_FUNCTION_NAME"] = JOB_SERVICE_FUNCTION_NAME

# 正式模板為任務服務函式設定的 EXTRACTION_FUNCTION_NAME：任務服務以這個名稱非同步呼叫照片函式（原函式），派送擷取 worker。
# 值是照片函式替身的名稱：和 flow_fakes.lambda_context 預設的 function_name 相同（photos），不是 ARN，
# 也和照片函式自己的 ARN（flow_fakes.INVOKED_FUNCTION_ARN，後端 3.0.0 以前照片函式派送自己時用它）不同，
# 測試才分得出事件是以名稱還是以 ARN 送到的。
# 任務服務每次提交才讀這個環境變數，但仍和其他環境變數一起放在匯入後端之前設定；
# 同樣用直接指定而不是 setdefault，即使開發者的環境已設定這個變數（例如設成別的值或空字串），
# 也會換成照片函式替身的名稱，否則派送的事件會送到找不到的函式，測試結果也會隨開發者的環境而不同。
EXTRACTION_FUNCTION_NAME = "photos"
os.environ["EXTRACTION_FUNCTION_NAME"] = EXTRACTION_FUNCTION_NAME

# 後端在匯入時就會建立 S3 client（storage.s3 唯一一個）；匯入期間先換成假物件，避免去讀本機的 AWS 設定。
# 打包服務的入口 packager_app、任務服務的入口 job_service_app 與原函式的入口 app 一樣要在這一段匯入：
# 它們匯入的模組會觸發同一批註冊與 S3 client 的建立，
# 若在這一段以外才匯入其中一個，萬一它是第一個載入 storage.s3 的入口，就會用真正的 boto3.client 建立 S3 client。
# helper 也放在這一段：它不建立任何 AWS client，放這裡只是為了讓「所有後端模組都在這一段匯入」的規則保持單純，
# 之後新增入口時不必另外判斷該放哪裡；任務服務的處理函式要換掉它的 log 清單（見 _invoke_job_service）。
# router 同理：它不建立任何 AWS client，任務服務的替身要用它判斷事件是不是 API Gateway 的 HTTP 事件
# （見 stand_in_for_job_service_http_events）。
with mock.patch.object(boto3, "client", return_value=mock.MagicMock(name="匯入時建立的 AWS client")):
    import app
    import helper
    import job_service_app
    import packager_app
    import router
    from storage import s3 as _storage_s3

# 擷取模組要從 app 已載入的模組裡取，不能在這裡自己匯入：自己匯入也會觸發 @worker("photos") 的註冊，
# app.py 漏掉 import extraction.naver 時測試仍會通過，正式環境的擷取事件卻會被靜默略過。
# 這樣寫的話，app.py 沒有匯入它時，這裡就會出現 KeyError，所有流程測試都跑不起來。
_extraction_naver = sys.modules["extraction.naver"]

# Python 與 Go 共用的任務案例檔，放在 repo 根目錄的 contracts/job/cases.json（不屬於任何一個後端）。
# 這個檔案位於 apps/backend/tests 底下，往上數三層（依序經過 backend、apps）就是 repo 根目錄，所以用 parents[3]。
SHARED_JOB_CASES_PATH = Path(__file__).resolve().parents[3] / "contracts" / "job" / "cases.json"
# 任務服務寫入操作的請求與回應範例，放在 repo 根目錄的 contracts/job/operations.json，Python 的範例測試與之後 Go 的客戶端測試共用這一份。
SHARED_JOB_OPERATIONS_PATH = Path(__file__).resolve().parents[3] / "contracts" / "job" / "operations.json"
# 單篇文章網址的共用案例（網址 → 判斷結果），放在 repo 根目錄的 contracts/job/blog_urls.json，Python、Go 與 Web 三邊的測試都讀這一份。
# 路徑的算法和上面兩個檔案相同，Python 這邊由 tests/test_blog_url.py 逐筆比對 blog_url.normalize_blog_url。
SHARED_BLOG_URL_CASES_PATH = Path(__file__).resolve().parents[3] / "contracts" / "job" / "blog_urls.json"


class Entry(StrEnum):
    """流程測試可以指定的 Lambda 入口：只有這三個值，不認得的入口名稱一律拋出錯誤"""

    # 原函式（照片函式）的入口：app.lambda_handler
    PHOTO = "photo"
    # 打包服務的入口：packager_app.lambda_handler
    PACKAGER = "packager"
    # 任務服務的入口：job_service_app.lambda_handler
    JOB_SERVICE = "job_service"


def packager_context():
    """建立打包服務的 Lambda context 替身：函式名稱與 invoked_function_arn 都和原函式不同"""
    return lambda_context(PACKAGER_FUNCTION_ARN, function_name=PACKAGER_FUNCTION_NAME)


def job_service_context():
    """建立任務服務的 Lambda context 替身：函式名稱與 invoked_function_arn 都和原函式、打包服務不同"""
    return lambda_context(JOB_SERVICE_FUNCTION_ARN, function_name=JOB_SERVICE_FUNCTION_NAME)


def load_shared_job_cases() -> dict[str, dict[str, Any]]:
    """讀取共用任務案例，回傳「案例名稱 → 任務文件」"""
    cases = json.loads(SHARED_JOB_CASES_PATH.read_text(encoding="utf-8"))
    return {item["case"]: item["job"] for item in cases}


@dataclass
class Backend:
    """接上替身的後端：送出 HTTP 請求、執行背景 worker，並取用各個替身檢查結果"""

    # 記憶體 S3
    s3: FakeS3
    # Lambda 替身：記錄非同步呼叫，並依函式名稱執行同步呼叫登記的處理函式（打包服務與任務服務）
    lambda_client: FakeLambda
    # 取代 boto3.client 的工廠
    aws: FakeAwsClients
    # 取代 Playwright 擷取的替身
    extraction: FakeExtraction
    # 取代圖片下載的替身
    images: FakeImageServer
    # S3 與 Lambda 共用的依序事件紀錄
    events: EventLog
    # 已經交給 run_dispatched_workers 執行過的非同步呼叫數量
    _executed_invocations: int = field(default=0)

    def request(
        self,
        body: dict[str, Any],
        *,
        path: str = "/api/photos",
        method: str = "POST",
        headers: dict[str, str] | None = None,
        context=None,
    ):
        """以 API Gateway v2 事件把一個 HTTP 請求送給照片函式的入口，回傳後端的回應

        headers 有給才放進事件（例如 {"Idempotency-Key": ...}），沒給時事件不含 headers，和 api_request 相同。
        """
        event = api_request(body, path=path, method=method, headers=headers)
        return app.lambda_handler(event, context or lambda_context())

    def handle_event(self, event: Any, context=None):
        """把任意事件直接交給 Lambda 入口（例如手動組出的背景 worker 事件），入口依正式環境的流向選擇

        - 背景 worker 事件（含 _async_worker 標記）而且 _worker_type 是 package：交給打包服務的入口，
          因為正式環境裡這種事件是打包服務以自己的 ARN 派送給自己的
        - 其他事件：交給原函式的入口

        任務服務沒有背景 worker，所以不會有事件被自動交給它的入口；要測任務服務的入口，用 handle_event_at 指定。

        Args:
            event: 要交給入口的事件
            context: Lambda context；沒給時，打包服務的入口用打包服務的 context，原函式的入口用原函式的 context

        Returns:
            入口的回傳值
        """
        if isinstance(event, dict) and "_async_worker" in event and event.get("_worker_type") == "package":
            return self.handle_event_at(Entry.PACKAGER, event, context)
        return self.handle_event_at(Entry.PHOTO, event, context)

    def handle_event_at(self, entry: Entry | str, event: Any, context=None):
        """把任意事件直接交給指定的 Lambda 入口，用來測試某個入口對事件的反應（例如忽略不負責的 worker 事件）

        Args:
            entry: 要呼叫的入口，只能是 Entry 的三個值（也可以直接傳 "photo"、"packager" 或 "job_service"），
                其他值會拋出 ValueError
            event: 要交給入口的事件
            context: Lambda context；沒給時，各入口用自己的 context（原函式、打包服務、任務服務各不相同）

        Returns:
            入口的回傳值

        Raises:
            ValueError: entry 不是 Entry 的三個值之一
        """
        try:
            target = Entry(entry)
        except ValueError:
            valid_entries = [member.value for member in Entry]
            raise ValueError(f"不認得的入口 {entry!r}，只能是 {valid_entries}") from None
        if target is Entry.PHOTO:
            return app.lambda_handler(event, context or lambda_context())
        if target is Entry.PACKAGER:
            return packager_app.lambda_handler(event, context or packager_context())
        return job_service_app.lambda_handler(event, context or job_service_context())

    def pending_invocations(self) -> list[LambdaInvocation]:
        """列出已派送但還沒執行的非同步呼叫；被安排成失敗的呼叫沒有排進佇列，不算在內"""
        not_executed = self.lambda_client.invocations[self._executed_invocations :]
        return [invocation for invocation in not_executed if invocation.error is None]

    def run_dispatched_workers(self) -> list[LambdaInvocation]:
        """依派送順序執行所有還沒執行的非同步呼叫，回傳這次執行的呼叫

        每個呼叫依它的函式名稱或 ARN 交給對應的入口：原函式的 ARN（後端 3.0.0 以前照片函式自己派送的 worker，
        部署當下佇列裡仍可能有這種事件），
        或照片函式的名稱 EXTRACTION_FUNCTION_NAME（任務服務派送的擷取 worker），都交給原函式的入口；
        打包服務的 ARN 交給打包服務的入口；任務服務的名稱 JOB_SERVICE_FUNCTION_NAME 與 JOB_SERVICE_FUNCTION_ARN
        交給任務服務的入口，執行時用任務服務自己的 log 清單（見 _invoke_job_service）。擷取 worker 寫回結果時，
        就是以非同步呼叫送 complete 與 fail 給任務服務。以上都與正式環境「事件送到被呼叫的那支函式」相同。
        被安排成失敗的呼叫（error 有值）沒有排進佇列，跳過它，不執行，也不放進回傳的清單。

        Raises:
            AssertionError: 呼叫的函式名稱或 ARN 不是原函式、打包服務，也不是任務服務，測試不知道該交給哪個入口
        """
        executed = []
        while self._executed_invocations < len(self.lambda_client.invocations):
            invocation = self.lambda_client.invocations[self._executed_invocations]
            self._executed_invocations += 1
            if invocation.error is not None:
                continue
            # INVOKED_FUNCTION_ARN 是後端 3.0.0 以前照片函式派送自己時用的 ARN，現在的程式不會再以它派送，留著只是保險；
            # change 06 收回 LambdaSelfInvoke 時，和 photo_function_calls 的同一組名稱一起檢查能不能拿掉
            if invocation.function_name in (INVOKED_FUNCTION_ARN, EXTRACTION_FUNCTION_NAME):
                app.lambda_handler(invocation.payload, lambda_context())
            elif invocation.function_name == PACKAGER_FUNCTION_ARN:
                packager_app.lambda_handler(invocation.payload, packager_context())
            elif invocation.function_name in (JOB_SERVICE_FUNCTION_NAME, JOB_SERVICE_FUNCTION_ARN):
                _invoke_job_service(invocation.payload)
            else:
                raise AssertionError(f"測試不知道要把送給 {invocation.function_name} 的非同步呼叫交給哪個入口")
            executed.append(invocation)
        return executed


def _make_extraction_result(total_images, successful_downloads, failure_downloads, image_urls, errors, elapsed_time):
    """以後端的擷取結果類別建立擷取替身要回傳的結果"""
    return DownloadResult(total_images, successful_downloads, failure_downloads, image_urls, errors, elapsed_time)


def _invoke_packager(event: Any) -> Any:
    """打包服務在 Lambda 替身上的處理函式：以打包服務自己的 context 呼叫打包服務的入口

    以 PACKAGER_FUNCTION_NAME 同步呼叫打包服務時，Lambda 替身會執行這個函式，與正式環境直接執行打包服務函式的流向相同。
    照片函式不會呼叫它；只有直接測 Lambda 替身的測試才會走到這裡。
    """
    return packager_app.lambda_handler(event, packager_context())


def _invoke_job_service(event: Any) -> Any:
    """任務服務在 Lambda 替身上的處理函式：以任務服務自己的 context 與自己的 log 清單執行任務服務的入口

    打包服務同步呼叫任務服務時，以及 run_dispatched_workers 執行擷取 worker 送來的非同步呼叫時，
    Lambda 替身都會執行這個函式，與正式環境直接執行任務服務函式的流向相同。

    執行期間以 mock.patch.object(helper, "_logs", []) 換上一份新的 log 清單，結束（含拋出例外）後還原。
    原因：正式環境的任務服務在另一個行程，它入口的 helper.clear_logs() 不會清掉呼叫端（例如打包 worker）收集的紀錄。
    流程測試在同一個行程裡巢狀執行，不隔開的話，入口的清空會把呼叫端在呼叫任務服務之前收集的紀錄一起清掉，
    打包 worker 存下的打包 log 就會少掉那些紀錄，測試結果與正式環境不同。

    Args:
        event: 任務服務收到的事件，已經過 JSON 來回

    Returns:
        任務服務入口的回傳值，由 Lambda 替身再經 JSON 來回後交給呼叫端
    """
    with mock.patch.object(helper, "_logs", []):
        return job_service_app.lambda_handler(event, job_service_context())


def stand_in_for_job_service_http_events(backend: Backend) -> list[dict]:
    """把任務服務在 Lambda 替身上的處理函式換成替身：API Gateway 的 HTTP 事件一律回 HTTP 202，內部請求照常交給真的任務服務

    給「只想知道照片函式轉送了請求，不想讓真的任務服務處理提交」的測試用，例如照片函式的 log 範圍測試。
    替身登記在 backend 的 Lambda 替身上，只影響這個測試，測試結束時隨 install_backend_fakes 建立的替身一起丟掉。

    - HTTP 事件（事件的 requestContext.http 是物件，例如照片函式轉送來的 POST /api/photos）：
      不建立任務、不派送 worker，回 {"statusCode": 202, "headers": {"Content-Type": "application/json"},
      "body": '{"status": "processing"}'}。替身自己不記任何 log，所以不會混進呼叫端收集的紀錄
    - 其他事件（內部請求，例如擷取 worker 送來的 claim 與 save_extraction_log）：交給真的任務服務入口，
      與沒有換成替身時相同（含執行期間用任務服務自己的 log 清單，見 _invoke_job_service）
    - 非同步呼叫（擷取 worker 寫回結果的 complete 與 fail）不經 Lambda 替身登記的處理函式，
      run_dispatched_workers 一律交給真的任務服務入口，所以不受這個替身影響

    Args:
        backend: install_backend_fakes 回傳的、接好替身的後端

    Returns:
        替身收到的 HTTP 事件清單（經過 JSON 來回，依收到的順序），之後每收到一個就加進同一份清單；
        測試可以用它確認照片函式轉送的事件內容，不必從 Lambda 替身的 sync_invocations 篩選
    """
    # 替身收到的 HTTP 事件，依收到的順序排列；回傳給測試，讓它檢查轉送的內容
    received_http_events: list[dict] = []

    def stand_in(event: Any) -> Any:
        """HTTP 事件回固定的 HTTP 202，其他事件交給真的任務服務入口

        Args:
            event: 任務服務收到的事件，已經過 JSON 來回

        Returns:
            HTTP 事件是固定的 202 回應物件；其他事件是真的任務服務入口的回傳值
        """
        if router.is_http_api_event(event):
            received_http_events.append(event)
            return {
                "statusCode": 202,
                "headers": {"Content-Type": "application/json"},
                "body": json.dumps({"status": "processing"}),
            }
        return _invoke_job_service(event)

    backend.lambda_client.register(JOB_SERVICE_FUNCTION_NAME, stand_in)
    return received_http_events


def photo_function_calls(backend: Backend) -> list[Any]:
    """列出 Lambda 替身收到的所有呼叫（同步與非同步）裡，送給照片函式的那幾次

    照片函式有兩種寫法：任務服務派送擷取 worker 時用函式名稱 EXTRACTION_FUNCTION_NAME，
    照片函式自己的 ARN 是帶 alias 的 INVOKED_FUNCTION_ARN（後端 3.0.0 以前照片函式派送自己時用它）；兩種都算。
    現在的程式不會再以 INVOKED_FUNCTION_ARN 呼叫，算進來只是保險；change 06 收回 LambdaSelfInvoke 時，
    和 Backend.run_dispatched_workers 交給照片函式入口的那一組名稱一起檢查能不能拿掉。

    Args:
        backend: install_backend_fakes 回傳的、接好替身的後端
    """
    photo_function_names = (EXTRACTION_FUNCTION_NAME, INVOKED_FUNCTION_ARN)
    all_calls = [*backend.lambda_client.sync_invocations, *backend.lambda_client.invocations]
    return [call for call in all_calls if call.function_name in photo_function_names]


def assert_photo_function_not_called(test_case: Any, backend: Backend):
    """檢查照片函式沒有被呼叫：沒有任何呼叫（同步或非同步）送給照片函式，打包服務也沒有被任何函式以 RequestResponse 呼叫過

    給打包的測試用：打包請求與打包 worker 都直接交給打包服務的入口，照片函式不該參與。
    後端 3.0.0 以前，照片函式是唯一會以 RequestResponse 同步呼叫打包服務的函式（轉送舊的打包 action 時），
    所以打包服務沒有被同步呼叫過，就代表請求不是經照片函式轉送來的；3.0.0 起沒有任何函式同步呼叫打包服務。
    改了照片函式的識別方式（例如 change 06 收回照片函式的自呼叫）時，只要改這裡。

    Args:
        test_case: 目前的測試（unittest.TestCase），用來斷言
        backend: install_backend_fakes 回傳的、接好替身的後端
    """
    test_case.assertEqual(photo_function_calls(backend), [])
    sync_calls = backend.lambda_client.sync_invocations
    test_case.assertEqual([call for call in sync_calls if call.function_name == PACKAGER_FUNCTION_NAME], [])


def install_backend_fakes(test_case) -> Backend:
    """一次換上全部替身，測試結束時自動還原，回傳接好替身的後端

    接線位置：
    - storage.s3 模組唯一的 S3 client（_client）換成記憶體 S3
    - boto3.client 換成依服務回傳替身的工廠（派送 worker 時建立的 Lambda client 會拿到 Lambda 替身）
    - Lambda 替身登記打包服務的處理函式：以 PACKAGER_FUNCTION_NAME 同步呼叫時，會執行打包服務的入口
      （照片函式不會呼叫它，測試用它確認照片函式沒有呼叫打包服務）
    - Lambda 替身也登記任務服務的處理函式：以 JOB_SERVICE_FUNCTION_NAME 同步呼叫時，會執行任務服務的入口，
      而且執行期間用任務服務自己的 log 清單，不清掉呼叫端的紀錄（見 _invoke_job_service）
    - 任務服務以 EXTRACTION_FUNCTION_NAME 非同步呼叫照片函式時，Lambda 替身只記錄（invocations），
      不執行任何東西；run_dispatched_workers 再把它交給原函式的入口
    - 擷取 worker 以非同步呼叫送來的 complete 與 fail：Lambda 替身同樣只記錄，run_dispatched_workers 再把它交給
      任務服務的入口，執行期間用任務服務自己的 log 清單（見 _invoke_job_service）
    - 擷取模組（extraction.naver）的 Playwright 擷取函式換成擷取替身
    - httpx.AsyncClient 換成走替身傳輸層的用戶端
    - 系統暫存目錄（tempfile.tempdir）換成這個測試自己的暫存目錄：擷取 worker 每次執行都會清理並量測它，
      流程測試不能碰到開發機真正的暫存目錄
    """
    events = EventLog()
    s3 = FakeS3(events)
    lambda_client = FakeLambda(events)
    lambda_client.register(PACKAGER_FUNCTION_NAME, _invoke_packager)
    lambda_client.register(JOB_SERVICE_FUNCTION_NAME, _invoke_job_service)
    aws = FakeAwsClients(s3, lambda_client)
    extraction = FakeExtraction(_make_extraction_result)
    # 擷取 worker 會吞掉替身的例外，所以在測試結束時再檢查一次（先註冊，會在 patcher 還原之後才執行）
    test_case.addCleanup(extraction.assert_all_arranged)
    images = FakeImageServer()
    # 這個測試自己的暫存目錄：要在替換 tempfile.tempdir 之前先建好，否則它會建在被替換的位置；
    # 清理先登記，會在 patcher 還原之後才執行
    tmp_dir = tempfile.TemporaryDirectory()
    test_case.addCleanup(tmp_dir.cleanup)

    patchers = [mock.patch.object(_storage_s3, "_client", s3)]
    patchers.append(mock.patch.object(boto3, "client", new=aws.client))
    patchers.append(mock.patch.object(_extraction_naver, "download_images_from_naver_blog", new=extraction))
    patchers.append(mock.patch.object(httpx, "AsyncClient", new=images.client_factory))
    patchers.append(mock.patch.object(tempfile, "tempdir", new=tmp_dir.name))
    for patcher in patchers:
        patcher.start()
        test_case.addCleanup(patcher.stop)

    return Backend(s3, lambda_client, aws, extraction, images, events)
