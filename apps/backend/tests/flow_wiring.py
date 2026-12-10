"""把 flow_fakes.py 的替身接到後端：測試裡唯一知道後端程式結構的地方。

流程測試只透過這裡取得 Lambda 入口與替身。之後搬移後端程式時，只改這個檔案的接線
（要替換的模組與屬性、共用任務案例的路徑），flow_fakes.py 與測試案例都不改。
"""

import json
import os
import sys
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any
from unittest import mock

import boto3
import httpx
from flow_fakes import (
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

# 後端在匯入時就會建立 S3 client（storage.s3 唯一一個）；匯入期間先換成假物件，避免去讀本機的 AWS 設定
with mock.patch.object(boto3, "client", return_value=mock.MagicMock(name="匯入時建立的 AWS client")):
    import app
    from storage import s3 as _storage_s3

# 擷取模組要從 app 已載入的模組裡取，不能在這裡自己匯入：自己匯入也會觸發 @worker("photos") 的註冊，
# app.py 漏掉 import extraction.naver 時測試仍會通過，正式環境的擷取事件卻會被靜默略過。
# 這樣寫的話，app.py 沒有匯入它時，這裡就會出現 KeyError，所有流程測試都跑不起來。
_extraction_naver = sys.modules["extraction.naver"]

# Python 與 Go 共用的任務案例檔，放在 repo 根目錄的 contracts/job/cases.json（不屬於任何一個後端）。
# 這個檔案位於 apps/backend/tests 底下，往上數三層（依序經過 backend、apps）就是 repo 根目錄，所以用 parents[3]。
SHARED_JOB_CASES_PATH = Path(__file__).resolve().parents[3] / "contracts" / "job" / "cases.json"


def load_shared_job_cases() -> dict[str, dict[str, Any]]:
    """讀取共用任務案例，回傳「案例名稱 → 任務文件」"""
    cases = json.loads(SHARED_JOB_CASES_PATH.read_text(encoding="utf-8"))
    return {item["case"]: item["job"] for item in cases}


@dataclass
class Backend:
    """接上替身的後端：送出 HTTP 請求、執行背景 worker，並取用各個替身檢查結果"""

    # 記憶體 S3
    s3: FakeS3
    # 記錄非同步呼叫的 Lambda 替身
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

    def request(self, body: dict[str, Any], *, path: str = "/api/photos", method: str = "POST", context=None):
        """以 API Gateway v2 事件送出一個 HTTP 請求，回傳後端的回應"""
        return app.lambda_handler(api_request(body, path=path, method=method), context or lambda_context())

    def handle_event(self, event: Any, context=None):
        """把任意事件直接交給 Lambda 入口（例如手動組出的背景 worker 事件）"""
        return app.lambda_handler(event, context or lambda_context())

    def pending_invocations(self) -> list[LambdaInvocation]:
        """列出已派送但還沒執行的非同步呼叫"""
        return self.lambda_client.invocations[self._executed_invocations :]

    def run_dispatched_workers(self) -> list[LambdaInvocation]:
        """依派送順序執行所有還沒執行的非同步呼叫，回傳這次執行的呼叫"""
        executed = []
        while self._executed_invocations < len(self.lambda_client.invocations):
            invocation = self.lambda_client.invocations[self._executed_invocations]
            self._executed_invocations += 1
            app.lambda_handler(invocation.payload, lambda_context())
            executed.append(invocation)
        return executed


def _make_extraction_result(total_images, successful_downloads, failure_downloads, image_urls, errors, elapsed_time):
    """以後端的擷取結果類別建立擷取替身要回傳的結果"""
    return DownloadResult(total_images, successful_downloads, failure_downloads, image_urls, errors, elapsed_time)


def install_backend_fakes(test_case) -> Backend:
    """一次換上全部替身，測試結束時自動還原，回傳接好替身的後端

    接線位置：
    - storage.s3 模組唯一的 S3 client（_client）換成記憶體 S3
    - boto3.client 換成依服務回傳替身的工廠（派送 worker 時建立的 Lambda client 會拿到 Lambda 替身）
    - 擷取模組（extraction.naver）的 Playwright 擷取函式換成擷取替身
    - httpx.AsyncClient 換成走替身傳輸層的用戶端
    """
    events = EventLog()
    s3 = FakeS3(events)
    lambda_client = FakeLambda(events)
    aws = FakeAwsClients(s3, lambda_client)
    extraction = FakeExtraction(_make_extraction_result)
    # 擷取 worker 會吞掉替身的例外，所以在測試結束時再檢查一次（先註冊，會在 patcher 還原之後才執行）
    test_case.addCleanup(extraction.assert_all_arranged)
    images = FakeImageServer()

    patchers = [mock.patch.object(_storage_s3, "_client", s3)]
    patchers.append(mock.patch.object(boto3, "client", new=aws.client))
    patchers.append(mock.patch.object(_extraction_naver, "download_images_from_naver_blog", new=extraction))
    patchers.append(mock.patch.object(httpx, "AsyncClient", new=images.client_factory))
    for patcher in patchers:
        patcher.start()
        test_case.addCleanup(patcher.stop)

    return Backend(s3, lambda_client, aws, extraction, images, events)
