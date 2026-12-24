"""流程測試共用的替身：記憶體 S3、Lambda、Naver 擷取、圖片下載，以及 API Gateway 事件的建構函式。

這個檔案刻意不匯入 src/ 底下的任何模組，也不知道替身要接到後端的哪個位置；
把替身接到後端的工作只在 flow_wiring.py 進行。之後搬移後端程式時，只改 flow_wiring.py，
這個檔案與測試案例都不改，才能證明搬移前後的行為相同。

Lambda 替身分兩種呼叫：非同步呼叫（Event）只記錄、不執行；同步呼叫（RequestResponse）依函式名稱
找到 flow_wiring.py 登記的處理函式並執行，而且照正式環境跨過 Lambda 邊界的樣子，事件與回傳值都經過 JSON 來回。
兩種呼叫都可以安排下一次呼叫失敗：同步呼叫可以被節流、逾時或回傳指定內容，非同步呼叫可以拋出指定的 AWS 錯誤或逾時。
"""

import functools
import io
import json
import os
import uuid
from collections.abc import Callable
from dataclasses import dataclass, field
from types import SimpleNamespace
from typing import Any
from unittest import mock

import httpx
from boto3.exceptions import S3UploadFailedError
from botocore.errorfactory import ClientExceptionsFactory
from botocore.exceptions import ClientError, ReadTimeoutError
from botocore.loaders import Loader
from botocore.model import ServiceModel

# Lambda context 替身預設的函式 ARN（帶 alias 的照片函式）；任務服務與打包服務的 context 各自改用 flow_wiring 的
# JOB_SERVICE_FUNCTION_ARN、PACKAGER_FUNCTION_ARN。後端以 context.invoked_function_arn 非同步呼叫自己，測試靠 ARN 分辨事件送到了哪一支函式
INVOKED_FUNCTION_ARN = "arn:aws:lambda:us-east-1:123456789012:function:photos:test"
# Lambda context 替身預設的 request id（context.aws_request_id）：擷取 worker 認領任務時把它記成 request_id
LAMBDA_REQUEST_ID = "test-request-id"
# 沒有設定 S3_BUCKET_NAME 環境變數時，後端使用的 bucket 名稱
DEFAULT_BUCKET_NAME = "naver-blog-download-jobs"
# 同步呼叫的處理函式拋出例外時，Lambda 回應裡 FunctionError 欄位的值（與真正的 Lambda 相同）
FUNCTION_ERROR_UNHANDLED = "Unhandled"
# 同步呼叫的紀錄狀態：處理函式還沒有結束（或在結束前測試就失敗了，例如沒有登記處理函式）
SYNC_PENDING = "pending"
# 同步呼叫的紀錄狀態：處理函式正常回傳，回傳值已經過 JSON 來回
SYNC_RETURNED = "returned"
# 同步呼叫的紀錄狀態：處理函式拋出例外，回應帶 FunctionError
SYNC_FUNCTION_ERROR = "function_error"
# 同步呼叫的紀錄狀態：被安排成節流，處理函式沒有執行
SYNC_THROTTLED = "throttled"
# 同步呼叫的紀錄狀態：被安排成回傳指定內容（例如不是 JSON 物件的內容），處理函式沒有執行
SYNC_ARRANGED_CONTENT = "arranged_content"
# 同步呼叫的紀錄狀態：被安排成等不到回應（讀取逾時），處理函式沒有執行
SYNC_TIMED_OUT = "timed_out"
# 同步呼叫的紀錄狀態：被安排成遭 AWS 拒絕（例如沒有權限），處理函式沒有執行
SYNC_REJECTED = "rejected"
# 安排非同步呼叫逾時時，ReadTimeoutError 帶的端點網址：只是讓例外長得和真的一樣，不是任何真實的位址
_FAKE_LAMBDA_ENDPOINT_URL = "https://lambda.invalid/2015-03-31/functions/fake/invocations"
# 替換 httpx.AsyncClient 之前先記住真正的類別，替身建立用戶端時才不會呼叫到被替換後的自己
_REAL_ASYNC_CLIENT = httpx.AsyncClient
# boto3 的 S3 方法名稱對應到 ClientError 的操作名稱，讓注入的錯誤看起來和真的 S3 錯誤一樣
_S3_OPERATION_NAMES = {
    "get_object": "GetObject",
    "put_object": "PutObject",
    "head_object": "HeadObject",
    "upload_file": "PutObject",
    "generate_presigned_url": "GetObject",
}


def expected_bucket_name() -> str:
    """回傳後端應該使用的 bucket 名稱：環境變數 S3_BUCKET_NAME，沒設定時用預設名稱"""
    return os.environ.get("S3_BUCKET_NAME", DEFAULT_BUCKET_NAME)


def s3_client_error(code: str, http_status: int, operation: str = "get_object") -> ClientError:
    """建立與真實 S3 相同格式的 ClientError

    Args:
        code: S3 錯誤代碼，例如 NoSuchKey、AccessDenied、PreconditionFailed
        http_status: HTTP 狀態碼，例如 404、403、412
        operation: 發生錯誤的 boto3 方法名稱
    """
    return ClientError(
        {
            "Error": {"Code": code, "Message": code},
            "ResponseMetadata": {"HTTPStatusCode": http_status},
        },
        _S3_OPERATION_NAMES.get(operation, operation),
    )


@functools.cache
def lambda_client_exceptions() -> Any:
    """回傳真正 Lambda client 的 exceptions 物件：每個 Lambda 服務定義裡有的錯誤代碼，各有一個同名的 ClientError 子類別

    直接用 botocore 依它自帶的 Lambda 服務定義產生，不必自己維護一份代碼清單；
    不建立 client 也不建立 session，所以不需要憑證，也不受 AWS_PROFILE 這類環境設定影響。
    結果只產生一次，之後都用同一份，替身拋出的類別和 FakeLambda.exceptions 上的才會是同一個。
    """
    service_model = ServiceModel(Loader().load_service_model("lambda", "service-2"), service_name="lambda")
    return ClientExceptionsFactory().create_client_exceptions(service_model)


def lambda_client_error(code: str, http_status: int) -> ClientError:
    """建立與真實 Lambda Invoke 相同格式與類別的 ClientError，用來安排呼叫被 AWS 拒絕、節流或失敗

    類別和正式環境相同：服務定義裡有的代碼（例如 TooManyRequestsException、ResourceNotFoundException）是同名的子類別，
    沒有的（例如 AccessDeniedException）就是 ClientError 本身。

    Args:
        code: AWS 錯誤代碼，例如 AccessDeniedException、TooManyRequestsException、ResourceConflictException
        http_status: HTTP 狀態碼，例如 403、429、409
    """
    error_class = lambda_client_exceptions().from_code(code)
    return error_class(
        {
            "Error": {"Code": code, "Message": code},
            "ResponseMetadata": {"HTTPStatusCode": http_status},
        },
        "Invoke",
    )


def lambda_read_timeout_error() -> ReadTimeoutError:
    """建立 botocore 的讀取逾時例外（ReadTimeoutError），用來安排非同步呼叫等不到回應"""
    return ReadTimeoutError(endpoint_url=_FAKE_LAMBDA_ENDPOINT_URL)


@dataclass
class RecordedEvent:
    """依序事件紀錄裡的一筆：S3 或 Lambda 被呼叫了一次"""

    # 在整份紀錄中的位置（從 0 起算），用來比較兩件事的先後
    sequence: int
    # 呼叫的服務：s3 或 lambda
    service: str
    # 呼叫的方法，例如 put_object、get_object；Lambda 的非同步呼叫是 invoke，同步呼叫是 invoke_sync（分開記，不會混在一起比對）
    operation: str
    # S3 呼叫的 key；Lambda 非同步呼叫時是 payload 裡的 _worker_type；Lambda 同步呼叫時是被呼叫的函式名稱
    target: str | None


class EventLog:
    """S3 替身與 Lambda 替身共用的依序事件紀錄，用來斷言「先寫入再派送」這類先後順序"""

    def __init__(self):
        """建立還沒有任何事件的紀錄"""
        # 依發生順序排列的所有呼叫
        self.events: list[RecordedEvent] = []

    def record(self, service: str, operation: str, target: str | None) -> int:
        """記下一次呼叫並回傳它的位置"""
        sequence = len(self.events)
        self.events.append(RecordedEvent(sequence, service, operation, target))
        return sequence

    def find(self, service: str, operation: str, target: str | None = None) -> list[RecordedEvent]:
        """列出符合服務、方法與（可選）目標的所有呼叫，依發生順序排列"""
        return [
            event
            for event in self.events
            if event.service == service and event.operation == operation and (target is None or event.target == target)
        ]


@dataclass
class S3Call:
    """S3 替身收到的一次呼叫，保留完整的請求參數"""

    # 在依序事件紀錄中的位置
    sequence: int
    # 呼叫的 boto3 方法名稱
    operation: str
    # 呼叫時帶的 key
    key: str
    # 呼叫時帶的全部參數（Bucket、Key、Body、IfMatch、ContentType、ExpiresIn 等）
    params: dict[str, Any]

    def json_body(self) -> Any:
        """把 put_object 寫入的 Body 解析成 JSON"""
        body = self.params["Body"]
        if isinstance(body, bytes):
            body = body.decode("utf-8")
        return json.loads(body)


@dataclass
class StoredObject:
    """記憶體 S3 裡的一個物件"""

    # 物件內容
    body: bytes
    # 物件目前的 ETag，每次寫入都會換一個新的
    etag: str
    # 寫入時帶的 ContentType；以 seed 放入的物件為 None
    content_type: str | None = None


@dataclass
class InjectedError:
    """預先安排好、在指定操作與 key 被呼叫時拋出的 S3 錯誤"""

    # 要攔截的 boto3 方法名稱
    operation: str
    # 要攔截的 key
    key: str
    # 要拋出的錯誤
    error: ClientError
    # 還要拋出幾次；None 代表每次都拋
    remaining: int | None


# 任一 S3 操作執行前的回呼：參數依序是 S3 替身、方法名稱、key、請求參數、這個方法的第幾次呼叫（從 1 起算）
BeforeOperation = Callable[["FakeS3", str, str, dict[str, Any], int], None]


class FakeS3:
    """記憶體版的 S3 client，支援 ETag 條件寫入、錯誤注入與「任一操作之前」的回呼

    每次呼叫都會先記到 calls 與依序事件紀錄，再執行回呼與注入的錯誤，最後才真的讀寫記憶體。
    """

    def __init__(self, event_log: EventLog | None = None):
        """建立沒有任何物件的記憶體版 S3；沒有傳入 event_log 時自己建立一份"""
        # 與 Lambda 替身共用的依序事件紀錄
        self.event_log = event_log or EventLog()
        # key 對應到目前保存的物件
        self.objects: dict[str, StoredObject] = {}
        # 收到的每一次呼叫，依發生順序排列
        self.calls: list[S3Call] = []
        # 任一操作執行前會被呼叫的函式；測試可以在裡面改寫、刪除物件或拋出錯誤
        self.before_operation: BeforeOperation | None = None
        # 預先安排的錯誤
        self._injected_errors: list[InjectedError] = []
        # 產生 ETag 用的流水號
        self._etag_counter = 0
        # 每個方法已被呼叫幾次
        self._operation_counts: dict[str, int] = {}

    # ── 測試準備 ──

    def seed_json(self, key: str, data: Any) -> str:
        """直接放入一份 JSON 物件（不算一次 S3 呼叫），回傳它的 ETag"""
        return self._store(key, json.dumps(data, ensure_ascii=False).encode("utf-8"), None)

    def seed_bytes(self, key: str, body: bytes) -> str:
        """直接放入一個二進位物件（不算一次 S3 呼叫），回傳它的 ETag"""
        return self._store(key, body, None)

    def delete(self, key: str):
        """直接刪除一個物件（不算一次 S3 呼叫）；不存在時什麼都不做"""
        self.objects.pop(key, None)

    def fail(self, operation: str, key: str, code: str, http_status: int, *, times: int | None = None):
        """安排某個方法存取某個 key 時拋出指定的 S3 錯誤

        Args:
            operation: 要攔截的 boto3 方法名稱，例如 get_object、head_object
            key: 要攔截的 key
            code: S3 錯誤代碼，例如 AccessDenied
            http_status: HTTP 狀態碼，例如 403
            times: 拋出幾次後恢復正常；None 代表每次都拋
        """
        error = s3_client_error(code, http_status, operation)
        self._injected_errors.append(InjectedError(operation, key, error, times))

    def fail_with(self, operation: str, key: str, error: BaseException, *, times: int | None = None):
        """安排某個方法存取某個 key 時拋出指定的例外（例如 botocore 的連線錯誤）

        和 fail 不同，例外原樣拋出，不必是 S3 回的錯誤；upload_file 只會把 ClientError
        包成 S3UploadFailedError，其他例外照真實 boto3 的行為原樣往外拋。

        Args:
            operation: 要攔截的 boto3 方法名稱，例如 upload_file
            key: 要攔截的 key
            error: 要拋出的例外
            times: 拋出幾次後恢復正常；None 代表每次都拋
        """
        self._injected_errors.append(InjectedError(operation, key, error, times))

    # ── 查詢 ──

    def read_json(self, key: str) -> Any:
        """讀出目前保存的 JSON 物件（不算一次 S3 呼叫）"""
        return json.loads(self.objects[key].body.decode("utf-8"))

    def read_bytes(self, key: str) -> bytes:
        """讀出目前保存的物件內容（不算一次 S3 呼叫）"""
        return self.objects[key].body

    def keys(self, prefix: str = "") -> list[str]:
        """列出以 prefix 開頭的所有 key，依字母排序"""
        return sorted(key for key in self.objects if key.startswith(prefix))

    def calls_to(self, operation: str, key: str | None = None) -> list[S3Call]:
        """列出某個方法（可再限定 key）的所有呼叫，依發生順序排列"""
        return [call for call in self.calls if call.operation == operation and (key is None or call.key == key)]

    def written_keys(self) -> list[str]:
        """依發生順序列出所有寫入（put_object 與 upload_file）的 key，可能重複"""
        return [call.key for call in self.calls if call.operation in ("put_object", "upload_file")]

    def buckets_used(self) -> set[str]:
        """列出所有呼叫用過的 bucket 名稱"""
        return {call.params["Bucket"] for call in self.calls}

    # ── boto3 S3 client 介面 ──

    def get_object(self, *, Bucket: str, Key: str, **extra):
        """讀取物件；不存在時拋出 NoSuchKey（HTTP 404）"""
        self._begin("get_object", Key, {"Bucket": Bucket, "Key": Key, **extra})
        stored = self.objects.get(Key)
        if stored is None:
            raise s3_client_error("NoSuchKey", 404, "get_object")
        return {"Body": io.BytesIO(stored.body), "ETag": stored.etag, "ContentType": stored.content_type}

    def put_object(self, *, Bucket: str, Key: str, Body, **extra):
        """寫入物件；帶 IfMatch 或 IfNoneMatch 時才做條件寫入，條件不成立就拋出錯誤

        - 帶 IfMatch：物件不存在拋出 NoSuchKey（HTTP 404）；物件存在但 ETag 不符拋出 PreconditionFailed（HTTP 412）
        - 帶 IfNoneMatch="*"：物件已存在拋出 PreconditionFailed（HTTP 412），不覆蓋；不存在才照常寫入（與真實 S3 相同）
        - IfNoneMatch 是 "*" 以外的值：拋出 ValueError，替身只支援 "*"，讓誤用直接失敗
        """
        self._begin("put_object", Key, {"Bucket": Bucket, "Key": Key, "Body": Body, **extra})
        if_match = extra.get("IfMatch")
        if_none_match = extra.get("IfNoneMatch")
        current = self.objects.get(Key)
        if if_match is not None:
            # 真實 S3 的規則：物件不存在回 NoSuchKey，只有 ETag 不符才回 PreconditionFailed
            if current is None:
                raise s3_client_error("NoSuchKey", 404, "put_object")
            if current.etag != if_match:
                raise s3_client_error("PreconditionFailed", 412, "put_object")
        if if_none_match is not None:
            if if_none_match != "*":
                raise ValueError(f'測試用的 S3 替身只支援 IfNoneMatch="*"，不支援 {if_none_match!r}，請改成 "*"')
            # 真實 S3 的規則：物件已經存在時回 PreconditionFailed，不覆蓋既有內容
            if current is not None:
                raise s3_client_error("PreconditionFailed", 412, "put_object")
        body = Body.encode("utf-8") if isinstance(Body, str) else bytes(Body)
        etag = self._store(Key, body, extra.get("ContentType"))
        return {"ETag": etag}

    def upload_file(self, Filename: str, Bucket: str, Key: str, ExtraArgs=None, Callback=None, Config=None):
        """把本機檔案的內容存成物件

        與真實 boto3 相同：底層的 ClientError 會被包成 S3UploadFailedError，
        訊息格式為 "Failed to upload 檔名 to bucket/key: 原本的錯誤"。
        """
        params = {"Filename": Filename, "Bucket": Bucket, "Key": Key, "ExtraArgs": ExtraArgs}
        try:
            self._begin("upload_file", Key, params)
        except ClientError as error:
            raise S3UploadFailedError(f"Failed to upload {Filename} to {Bucket}/{Key}: {error}") from error
        with open(Filename, "rb") as source:
            self._store(Key, source.read(), None)

    def head_object(self, *, Bucket: str, Key: str, **extra):
        """確認物件存在；不存在時拋出代碼為 404 的錯誤（與真實 S3 的 HeadObject 相同）"""
        self._begin("head_object", Key, {"Bucket": Bucket, "Key": Key, **extra})
        stored = self.objects.get(Key)
        if stored is None:
            raise s3_client_error("404", 404, "head_object")
        return {"ETag": stored.etag, "ContentLength": len(stored.body)}

    def generate_presigned_url(self, ClientMethod: str, Params=None, ExpiresIn: int = 3600, HttpMethod=None):
        """產生預先簽名網址；網址帶 key、有效秒數與呼叫序號，同一個 key 每次產生的網址都不同"""
        params = dict(Params or {})
        key = params.get("Key", "")
        sequence = self._begin(
            "generate_presigned_url",
            key,
            {"ClientMethod": ClientMethod, "ExpiresIn": ExpiresIn, "HttpMethod": HttpMethod, **params},
        )
        return f"https://presigned.example/{key}?method={ClientMethod}&expires={ExpiresIn}&call={sequence}"

    # ── 內部 ──

    def _begin(self, operation: str, key: str, params: dict[str, Any]) -> int:
        """記錄一次呼叫，接著執行回呼與注入的錯誤；回傳這次呼叫在事件紀錄中的位置"""
        sequence = self.event_log.record("s3", operation, key)
        self.calls.append(S3Call(sequence, operation, key, dict(params)))
        call_number = self._operation_counts.get(operation, 0) + 1
        self._operation_counts[operation] = call_number
        if self.before_operation is not None:
            self.before_operation(self, operation, key, params, call_number)
        for injected in self._injected_errors:
            if injected.operation != operation or injected.key != key:
                continue
            if injected.remaining == 0:
                continue
            if injected.remaining is not None:
                injected.remaining -= 1
            raise injected.error
        return sequence

    def _store(self, key: str, body: bytes, content_type: str | None) -> str:
        """保存物件並換上新的 ETag"""
        self._etag_counter += 1
        etag = f'"etag-{self._etag_counter}"'
        self.objects[key] = StoredObject(body, etag, content_type)
        return etag


@dataclass
class LambdaInvocation:
    """Lambda 替身收到的一次非同步呼叫：成功排進佇列的，以及被安排成失敗的（error 有值）"""

    # 在依序事件紀錄中的位置
    sequence: int
    # 呼叫的函式名稱或 ARN
    function_name: str
    # 呼叫方式，非同步呼叫為 Event
    invocation_type: str
    # 解析後的 payload
    payload: dict[str, Any]
    # 原始的 payload 字串
    raw_payload: str
    # 呼叫時帶的其他參數
    extra: dict[str, Any] = field(default_factory=dict)
    # 這次呼叫被安排成失敗時拋出的例外；成功排進佇列（回 202）時為 None。有值的呼叫沒有排進佇列，不會被當成 worker 派送執行
    error: BaseException | None = None


@dataclass
class SyncInvocation:
    """Lambda 替身收到的一次同步呼叫（RequestResponse）：呼叫內容與處理結果"""

    # 在依序事件紀錄中的位置（呼叫一開始就記下，所以處理函式裡的 S3 呼叫位置都在它後面）
    sequence: int
    # 呼叫的函式名稱或 ARN
    function_name: str
    # 解析後的事件內容；處理函式拿到的是另外解析的一份，改動它不會影響這裡
    payload: Any
    # 原始的 payload 字串
    raw_payload: str
    # 呼叫時帶的其他參數
    extra: dict[str, Any] = field(default_factory=dict)
    # 這次呼叫的處理狀態，是 SYNC_ 開頭的常數之一；剛記下時是 SYNC_PENDING
    outcome: str = SYNC_PENDING
    # 處理函式正常回傳時，回傳值經過 JSON 來回後的內容；其他狀態為 None
    result: Any = None
    # 處理函式拋出的例外物件；沒有拋出例外時為 None。測試可以用它確認函式錯誤背後的真正原因
    error: BaseException | None = None
    # 交給呼叫端的 Payload 內容（位元組）；被節流、沒有回應內容時為 None
    response_content: bytes | None = None


class FakeLambda:
    """Lambda client 替身：非同步呼叫只記錄；同步呼叫依函式名稱執行登記的處理函式

    - 非同步呼叫（InvocationType 為 Event）：記進 invocations 與依序事件紀錄，不會執行任何東西，
      由測試或 flow_wiring.py 決定要不要、怎麼執行。
    - 同步呼叫（InvocationType 為 RequestResponse）：記進 sync_invocations，找到用 register 登記的處理函式並執行，
      事件與回傳值都經過 JSON 序列化再解析，處理函式拋出例外時改回帶 FunctionError 的回應，不讓例外穿出 invoke。
    - 其他呼叫方式：沒有替身的行為，直接讓測試失敗。

    throttle_next_call、respond_to_next_call_with、time_out_next_call 與 fail_next_call_with_aws_error 可以為「下一次同步呼叫」安排結果，
    各自帶一個可省略的 function_name：
    - 沒帶（None）：下一次同步呼叫就套用，不論呼叫的是哪個函式
    - 帶了：只有下一次呼叫「那個函式」的同步呼叫才套用，呼叫其他函式的同步呼叫照常執行處理函式，也不會用掉這個安排。
      同一個測試裡有好幾支函式的同步呼叫時，測試才能只讓呼叫其中一支函式的那一次被節流

    同一次呼叫同時符合「指定函式」與「不限函式」兩種安排時，優先套用指定函式的安排，不限函式的安排留給之後的呼叫。
    每個目標（某個函式名稱，或不限函式）同時只能有一個還沒用掉的安排，重複安排同一個目標會讓測試失敗；
    不同目標的安排可以同時存在。

    fail_next_event_call、fail_next_event_call_with_aws_error 與 time_out_next_event_call 為「下一次非同步呼叫」安排失敗，
    同樣各帶一個可省略的 function_name，指定函式優先、每個目標同時只能有一個還沒用掉的安排。
    非同步呼叫的安排與同步呼叫的安排各自獨立，不會互相用掉。失敗的非同步呼叫也記進 invocations（error 有值），
    讓測試能數「派送了幾次」，但它沒有排進佇列，所以不會被當成 worker 派送執行。
    """

    def __init__(self, event_log: EventLog | None = None):
        """建立還沒收到任何呼叫的 Lambda 替身；沒有傳入 event_log 時自己建立一份"""
        # 與 S3 替身共用的依序事件紀錄
        self.event_log = event_log or EventLog()
        # 收到的每一次非同步呼叫（也就是 worker 派送），依發生順序排列；不含同步呼叫。被安排成失敗的呼叫也在裡面（error 有值）
        self.invocations: list[LambdaInvocation] = []
        # 收到的每一次同步呼叫，依發生順序排列
        self.sync_invocations: list[SyncInvocation] = []
        # 和 boto3 Lambda client 的 exceptions 屬性相同：後端用 client.exceptions.TooManyRequestsException 辨識節流
        self.exceptions = lambda_client_exceptions()
        # 函式名稱對應到處理函式；處理函式接收解析後的事件，回傳要序列化成 JSON 的值
        self._handlers: dict[str, Callable[[Any], Any]] = {}
        # 還沒用掉的同步呼叫安排：鍵是要套用的函式名稱，None 代表不限函式；值是產生這次回應的函式。
        # 每個鍵用掉一次就移除，沒有安排時是空的
        self._next_calls: dict[str | None, Callable[[SyncInvocation], dict[str, Any]]] = {}
        # 還沒用掉的非同步呼叫失敗安排：鍵是要套用的函式名稱，None 代表不限函式；值是呼叫時要拋出的例外。
        # 每個鍵用掉一次就移除，沒有安排時是空的
        self._next_event_failures: dict[str | None, BaseException] = {}

    # ── 測試準備 ──

    def register(self, function_name: str, handler: Callable[[Any], Any]):
        """登記某個函式名稱的處理函式，同步呼叫這個名稱時會執行它

        同一個名稱再登記一次會換掉原本的處理函式，測試可以用這個方式把某支函式暫時換成回傳固定結果的處理函式。
        只影響這個替身；install_backend_fakes 每個測試都新建替身，所以不會殘留到其他測試。

        Args:
            function_name: 函式名稱，要和後端呼叫時的 FunctionName 完全相同
            handler: 處理函式，接收解析後的事件，回傳值必須能序列化成 JSON；拋出例外時，呼叫端會收到 FunctionError
        """
        self._handlers[function_name] = handler

    def throttle_next_call(self, function_name: str | None = None):
        """安排下一次同步呼叫被節流：拋出 exceptions.TooManyRequestsException，處理函式不執行；只用一次

        Args:
            function_name: 只有呼叫這個函式的同步呼叫才被節流，其他函式的同步呼叫照常執行；
                要和後端呼叫時的 FunctionName 完全相同（與 register 相同）。沒帶時，下一次同步呼叫就被節流，不論哪個函式

        Raises:
            AssertionError: 同一個目標（這個函式名稱，或沒帶時的「不限函式」）已經有還沒用掉的安排
        """

        def throttle(record: SyncInvocation) -> dict[str, Any]:
            record.outcome = SYNC_THROTTLED
            raise lambda_client_error("TooManyRequestsException", 429)

        self._arrange_next_call(function_name, throttle)

    def respond_to_next_call_with(self, content: bytes, function_name: str | None = None):
        """安排下一次同步呼叫直接回傳指定的內容（例如不是 JSON 物件的內容），處理函式不執行；只用一次

        Args:
            content: 要放進回應 Payload 的位元組，例如 b"[]" 或 b"not json"
            function_name: 只有呼叫這個函式的同步呼叫才回傳指定的內容，其他函式的同步呼叫照常執行；
                要和後端呼叫時的 FunctionName 完全相同（與 register 相同）。沒帶時，下一次同步呼叫就回傳，不論哪個函式

        Raises:
            AssertionError: 同一個目標（這個函式名稱，或沒帶時的「不限函式」）已經有還沒用掉的安排
        """

        def respond(record: SyncInvocation) -> dict[str, Any]:
            record.outcome = SYNC_ARRANGED_CONTENT
            record.response_content = content
            return {"StatusCode": 200, "Payload": io.BytesIO(content)}

        self._arrange_next_call(function_name, respond)

    def time_out_next_call(self, function_name: str | None = None):
        """安排下一次同步呼叫等不到回應：拋出 botocore 的 ReadTimeoutError，處理函式不執行；只用一次

        與 time_out_next_event_call 相同，用 lambda_read_timeout_error 組出例外；差別只在這裡安排的是同步呼叫。
        被呼叫的函式可能已經執行，也可能沒有，替身一律當成沒有執行（處理函式不會被呼叫）。

        Args:
            function_name: 只有呼叫這個函式的同步呼叫才逾時，其他函式的同步呼叫照常執行；
                要和後端呼叫時的 FunctionName 完全相同（與 register 相同）。沒帶時，下一次同步呼叫就逾時，不論哪個函式

        Raises:
            AssertionError: 同一個目標（這個函式名稱，或沒帶時的「不限函式」）已經有還沒用掉的安排
        """

        def time_out(record: SyncInvocation) -> dict[str, Any]:
            record.outcome = SYNC_TIMED_OUT
            raise lambda_read_timeout_error()

        self._arrange_next_call(function_name, time_out)

    def fail_next_call_with_aws_error(self, code: str, http_status: int, function_name: str | None = None):
        """安排下一次同步呼叫被 AWS 拒絕：拋出帶指定錯誤代碼與 HTTP 狀態碼的 ClientError，處理函式不執行；只用一次

        Args:
            code: AWS 錯誤代碼，例如 AccessDeniedException、ResourceNotFoundException
            http_status: HTTP 狀態碼，例如 403、404
            function_name: 只有呼叫這個函式的同步呼叫才被拒絕，其他函式的同步呼叫照常執行；
                要和後端呼叫時的 FunctionName 完全相同（與 register 相同）。沒帶時，下一次同步呼叫就被拒絕，不論哪個函式

        Raises:
            AssertionError: 同一個目標（這個函式名稱，或沒帶時的「不限函式」）已經有還沒用掉的安排
        """

        def reject(record: SyncInvocation) -> dict[str, Any]:
            record.outcome = SYNC_REJECTED
            raise lambda_client_error(code, http_status)

        self._arrange_next_call(function_name, reject)

    def fail_next_event_call(self, error: BaseException, function_name: str | None = None):
        """安排下一次非同步呼叫（Event）失敗：invoke 拋出指定的例外，事件不會排進佇列；只用一次

        失敗的呼叫仍然記進 invocations（error 欄位是這個例外）與依序事件紀錄，測試才能數「派送了幾次」；
        run_dispatched_workers 不會執行它。

        Args:
            error: 呼叫時要拋出的例外，例如帶錯誤代碼與狀態碼的 ClientError（見 fail_next_event_call_with_aws_error）
                或 botocore 的 ReadTimeoutError（見 time_out_next_event_call），也可以是任何其他例外，用來模擬無法分類的失敗
            function_name: 只有呼叫這個函式的非同步呼叫才失敗，其他函式的非同步呼叫照常排進佇列；
                要和後端呼叫時的 FunctionName 完全相同。沒帶時，下一次非同步呼叫就失敗，不論哪個函式

        Raises:
            AssertionError: 同一個目標（這個函式名稱，或沒帶時的「不限函式」）已經有還沒用掉的失敗安排
        """
        if function_name in self._next_event_failures:
            target = "不限函式" if function_name is None else f"函式「{function_name}」"
            raise AssertionError(f"已經有一個給{target}下一次非同步呼叫的失敗安排還沒用掉")
        self._next_event_failures[function_name] = error

    def fail_next_event_call_with_aws_error(self, code: str, http_status: int, function_name: str | None = None):
        """安排下一次非同步呼叫被 AWS 拒絕：拋出帶指定錯誤代碼與 HTTP 狀態碼的 ClientError；只用一次

        Args:
            code: AWS 錯誤代碼，例如 AccessDeniedException、TooManyRequestsException、ResourceConflictException
            http_status: HTTP 狀態碼，例如 403、429、409
            function_name: 只有呼叫這個函式的非同步呼叫才失敗；沒帶時不限函式（與 fail_next_event_call 相同）

        Raises:
            AssertionError: 同一個目標已經有還沒用掉的失敗安排
        """
        self.fail_next_event_call(lambda_client_error(code, http_status), function_name)

    def time_out_next_event_call(self, function_name: str | None = None):
        """安排下一次非同步呼叫等不到回應：拋出 botocore 的 ReadTimeoutError；只用一次

        Args:
            function_name: 只有呼叫這個函式的非同步呼叫才逾時；沒帶時不限函式（與 fail_next_event_call 相同）

        Raises:
            AssertionError: 同一個目標已經有還沒用掉的失敗安排
        """
        self.fail_next_event_call(lambda_read_timeout_error(), function_name)

    # ── boto3 Lambda client 介面 ──

    def invoke(self, *, FunctionName: str, InvocationType: str = "RequestResponse", Payload="", **extra):
        """依呼叫方式處理一次呼叫：Event 只記錄，RequestResponse 執行登記的處理函式

        Args:
            FunctionName: 函式名稱或 ARN
            InvocationType: Event 或 RequestResponse；其他值沒有替身的行為，會讓測試失敗
            Payload: 事件內容，JSON 字串或位元組
            **extra: 呼叫時帶的其他參數

        Returns:
            Event：{"StatusCode": 202}；RequestResponse：{"StatusCode": 200, "Payload": 可讀取的串流}，
            處理函式拋出例外時多一個 FunctionError

        Raises:
            Exception: Event 呼叫被安排成失敗時，拋出安排的例外（見 fail_next_event_call）
        """
        raw_payload = Payload.decode("utf-8") if isinstance(Payload, bytes) else Payload
        if InvocationType == "Event":
            return self._invoke_async(FunctionName, raw_payload, extra)
        if InvocationType == "RequestResponse":
            return self._invoke_sync(FunctionName, raw_payload, extra)
        raise AssertionError(f"Lambda 替身不支援呼叫方式 {InvocationType!r}，只認得 Event 與 RequestResponse")

    # ── 內部 ──

    def _arrange_next_call(self, function_name: str | None, arranged: Callable[[SyncInvocation], dict[str, Any]]):
        """記下某個目標的下一次同步呼叫要用的安排；同一個目標前一個安排還沒用掉時直接讓測試失敗，避免兩個安排互相蓋掉

        Args:
            function_name: 安排要套用的函式名稱；None 代表不限函式
            arranged: 套用安排時產生這次回應的函式，接收這次同步呼叫的紀錄
        """
        if function_name in self._next_calls:
            target = "不限函式" if function_name is None else f"函式「{function_name}」"
            raise AssertionError(f"已經有一個給{target}下一次同步呼叫的安排還沒用掉")
        self._next_calls[function_name] = arranged

    def _invoke_async(self, function_name: str, raw_payload: str, extra: dict[str, Any]) -> dict[str, Any]:
        """記錄一次非同步呼叫；payload 會解析成 dict 保存

        先看有沒有為這一次安排好的失敗：指定這個函式的安排優先，沒有才看不限函式的安排，一次呼叫只用掉一個安排。
        有安排時，這次呼叫照樣記下（error 欄位是安排的例外），再拋出那個例外；沒有安排時回 202，事件排進佇列。
        """
        payload = json.loads(raw_payload)
        sequence = self.event_log.record("lambda", "invoke", payload.get("_worker_type"))
        invocation = LambdaInvocation(sequence, function_name, "Event", payload, raw_payload, extra)
        self.invocations.append(invocation)

        failure = self._next_event_failures.pop(function_name, None)
        if failure is None:
            failure = self._next_event_failures.pop(None, None)
        if failure is not None:
            invocation.error = failure
            raise failure
        return {"StatusCode": 202}

    def _invoke_sync(self, function_name: str, raw_payload: str, extra: dict[str, Any]) -> dict[str, Any]:
        """記錄一次同步呼叫，再依安排或登記的處理函式產生回應

        先看有沒有為這一次安排好的結果（節流、逾時或指定內容）：指定這個函式的安排優先，沒有才看不限函式的安排，
        一次呼叫只用掉一個安排，另一個留給之後的呼叫；都沒有的話執行登記的處理函式：
        事件先解析成純 JSON 再交給它，回傳值序列化成 JSON 才交給呼叫端，所以不能跨過 Lambda 邊界的值（例如 dataclass）
        會讓測試失敗；處理函式拋出例外時，回帶 FunctionError 的回應，與真正的 Lambda 相同。
        """
        sequence = self.event_log.record("lambda", "invoke_sync", function_name)
        record = SyncInvocation(sequence, function_name, json.loads(raw_payload), raw_payload, extra)
        self.sync_invocations.append(record)

        arranged = self._next_calls.pop(function_name, None)
        if arranged is None:
            arranged = self._next_calls.pop(None, None)
        if arranged is not None:
            return arranged(record)

        handler = self._handlers.get(function_name)
        if handler is None:
            raise AssertionError(
                f"Lambda 替身沒有登記函式「{function_name}」的處理函式，請先呼叫 register；已登記：{sorted(self._handlers)}"
            )

        try:
            result = handler(json.loads(raw_payload))
        except Exception as error:
            # 真正的 Lambda 不會讓處理函式的例外穿出呼叫：回 200，並以 FunctionError 標記，錯誤說明放在回應內容
            error_detail = {"errorMessage": str(error), "errorType": type(error).__name__}
            error_content = json.dumps(error_detail, ensure_ascii=False).encode("utf-8")
            record.outcome = SYNC_FUNCTION_ERROR
            record.error = error
            record.response_content = error_content
            return {"StatusCode": 200, "FunctionError": FUNCTION_ERROR_UNHANDLED, "Payload": io.BytesIO(error_content)}

        try:
            content = json.dumps(result, ensure_ascii=False).encode("utf-8")
        except (TypeError, ValueError) as error:
            # 回傳值不能轉成 JSON 時，不當成函式錯誤處理：這是程式寫錯了，要讓測試直接失敗
            raise AssertionError(f"函式「{function_name}」的回傳值不能序列化成 JSON：{error}") from error
        record.outcome = SYNC_RETURNED
        record.result = json.loads(content)
        record.response_content = content
        return {"StatusCode": 200, "Payload": io.BytesIO(content)}


class FakeAwsClients:
    """取代 boto3.client 的工廠：依服務名稱回傳 S3 或 Lambda 替身，其他服務一律視為測試錯誤"""

    def __init__(self, s3: FakeS3, lambda_client: FakeLambda):
        """建立工廠，boto3.client 要 s3 時回傳 s3、要 lambda 時回傳 lambda_client"""
        # 回傳給 boto3.client("s3") 的替身
        self.s3 = s3
        # 回傳給 boto3.client("lambda") 的替身
        self.lambda_client = lambda_client
        # 依序記下每次要求的服務名稱
        self.requested_services: list[str] = []

    def client(self, service_name: str, *args, **kwargs):
        """模擬 boto3.client(service_name)"""
        self.requested_services.append(service_name)
        if service_name == "s3":
            return self.s3
        if service_name == "lambda":
            return self.lambda_client
        raise AssertionError(f"測試沒有準備 {service_name} 的替身")


class FakeExtraction:
    """取代 Playwright 擷取函式的替身：依部落格網址回傳預先安排的結果或拋出例外

    擷取結果要用後端自己的資料類別建立（它負責把耗時四捨五入），
    所以建立結果的函式由 flow_wiring.py 傳入，這個檔案不必匯入後端。
    測試也可以設定 before_call，在擷取開始的當下觀察外部狀態（例如瀏覽器暫存檔是否已經清掉）。
    """

    def __init__(self, make_result: Callable[..., Any]):
        """建立還沒安排任何結果的擷取替身，make_result 用來建立擷取結果"""
        # 建立擷取結果的函式，參數依序是 total_images、successful_downloads、failure_downloads、image_urls、errors、elapsed_time
        self._make_result = make_result
        # 部落格網址對應到要回傳的結果或要拋出的例外
        self._outcomes: dict[str, Any] = {}
        # 依序記下每次被要求擷取的部落格網址
        self.calls: list[str] = []
        # 依序記下每次被要求擷取時收到的任務 ID，順序和 calls 相同
        self.job_ids: list[str] = []
        # 沒有安排結果卻被要求擷取的網址
        self.unexpected_urls: list[str] = []
        # 每次被要求擷取、記下網址之後立刻呼叫的函式，參數是部落格網址；沒有設定時為 None。
        # 測試用它記下「擷取開始當下」看到的外部狀態；後端的擷取 worker 會吞掉例外，
        # 所以函式裡不要拋出斷言錯誤，只記錄觀察到的值，等 worker 結束後再斷言
        self.before_call: Callable[[str], None] | None = None

    def returns(
        self,
        blog_url: str,
        *,
        image_urls: list[str] | tuple[str, ...] = (),
        errors: list[str] | tuple[str, ...] = (),
        total_images: int | None = None,
        elapsed_time: float = 0.0,
    ):
        """安排擷取這個網址時回傳的結果；total_images 沒給時等於圖片網址數"""
        urls = list(image_urls)
        total = len(urls) if total_images is None else total_images
        self._outcomes[blog_url] = self._make_result(
            total, len(urls), max(total - len(urls), 0), urls, list(errors), elapsed_time
        )

    def raises(self, blog_url: str, error: Exception):
        """安排擷取這個網址時拋出的例外"""
        self._outcomes[blog_url] = error

    def __call__(self, blog_url: str, job_id: str):
        """模擬擷取函式：回傳安排好的結果，或拋出安排好的例外；設定了 before_call 時，記下網址與任務 ID 後先呼叫它"""
        self.calls.append(blog_url)
        self.job_ids.append(job_id)
        if self.before_call is not None:
            self.before_call(blog_url)
        if blog_url not in self._outcomes:
            self.unexpected_urls.append(blog_url)
            raise AssertionError(f"測試沒有安排 {blog_url} 的擷取結果")
        outcome = self._outcomes[blog_url]
        if isinstance(outcome, Exception):
            raise outcome
        return outcome

    def assert_all_arranged(self):
        """檢查擷取過程中有沒有遇到沒安排結果的網址，有的話拋出 AssertionError

        後端的擷取 worker 會用 except Exception 吞掉替身拋出的 AssertionError，測試本身看不到，
        所以由 flow_wiring.py 在測試結束時再呼叫一次這個方法檢查。
        """
        if self.unexpected_urls:
            raise AssertionError(f"擷取替身收到沒有安排結果的網址：{self.unexpected_urls}")


class FakeImageServer:
    """以 httpx.MockTransport 為底的圖片下載替身：依網址回傳內容或錯誤狀態碼，並記錄請求過的網址

    沒有安排的網址回 404。需要自訂行為（例如轉址）時以 use_handler 換上自己的處理函式。
    """

    def __init__(self):
        """建立還沒安排任何網址的圖片下載替身"""
        # 網址對應到要回傳的狀態碼與內容
        self._responses: dict[str, tuple[int, bytes, dict[str, str]]] = {}
        # 自訂的處理函式；設定後取代依網址回傳的行為
        self._custom_handler: Callable[[httpx.Request], httpx.Response] | None = None
        # 依序記下每次請求的完整網址；記錄的是 httpx 正規化後的網址（例如韓文會變成百分比編碼）
        self.requested_urls: list[str] = []
        # 依序記下每次建立用戶端時帶的參數（例如 follow_redirects、timeout）
        self.client_options: list[dict[str, Any]] = []

    def serve(self, url: str, content: bytes, *, status: int = 200, headers: dict[str, str] | None = None):
        """安排這個網址回傳的內容與狀態碼

        記錄與比對用的都是 httpx 正規化後的網址（例如韓文會變成百分比編碼），
        所以這裡也用 str(httpx.URL(url)) 當作 key，才查得到 handle() 收到的請求。
        """
        self._responses[str(httpx.URL(url))] = (status, content, dict(headers or {}))

    def use_handler(self, handler: Callable[[httpx.Request], httpx.Response]):
        """換上自訂的處理函式，之後的請求都交給它回應"""
        self._custom_handler = handler

    def handle(self, request: httpx.Request) -> httpx.Response:
        """MockTransport 的處理函式：記錄網址後依安排回應"""
        url = str(request.url)
        self.requested_urls.append(url)
        if self._custom_handler is not None:
            return self._custom_handler(request)
        status, content, headers = self._responses.get(url, (404, b"", {}))
        return httpx.Response(status, content=content, headers=headers, request=request)

    def client_factory(self, **kwargs) -> httpx.AsyncClient:
        """取代 httpx.AsyncClient：建立走替身傳輸層的真正用戶端，其他參數原樣轉交"""
        self.client_options.append(dict(kwargs))
        return _REAL_ASYNC_CLIENT(transport=httpx.MockTransport(self.handle), **kwargs)


class FrozenClock:
    """固定 time.time() 的時鐘，測試中可隨時調整"""

    def __init__(self, now: float):
        """建立停在 now 秒的時鐘"""
        # time.time() 目前回傳的秒數
        self.now = now

    def set(self, now: float):
        """把時間調到指定的秒數"""
        self.now = now

    def __call__(self) -> float:
        """被當成 time.time 呼叫時回傳目前設定的秒數"""
        return self.now


def freeze_time(test_case, now: float) -> FrozenClock:
    """在這個測試內把 time.time() 固定在 now，測試結束後還原

    只影響單一測試；log 的時間戳記也會變成這個值，測試不應斷言 log 的時間戳記。
    """
    clock = FrozenClock(now)
    patcher = mock.patch("time.time", new=clock)
    patcher.start()
    test_case.addCleanup(patcher.stop)
    return clock


def assert_lowercase_uuid_version_4(test_case, value: Any) -> None:
    """檢查值是小寫、標準寫法的 UUID 第 4 版；worker 的認領代號都是這個格式，格式要改時只改這裡

    Args:
        test_case: 執行中的測試案例
        value: 要檢查的值
    """
    test_case.assertIsInstance(value, str)
    # str(uuid.UUID(...)) 是小寫、帶連字號的標準寫法，等於原值就代表原值是小寫的標準 UUID
    test_case.assertEqual(str(uuid.UUID(value)), value)
    test_case.assertEqual(uuid.UUID(value).version, 4)


def stored_claim_token(test_case, fake_s3: FakeS3, package_key: str) -> str:
    """取出保存的打包文件裡 worker 的認領代號，並確認它是小寫的 UUID 第 4 版

    認領代號是打包 worker 每次執行新產生的，測試事先不知道它的值，所以從保存的打包文件取出，再用來組出預期的打包文件。

    Args:
        test_case: 執行中的測試案例
        fake_s3: 保存打包文件的 S3 替身
        package_key: 打包文件在 S3 的位置

    Returns:
        保存的 worker_claim_token
    """
    claim_token = fake_s3.read_json(package_key)["worker_claim_token"]
    assert_lowercase_uuid_version_4(test_case, claim_token)
    return claim_token


def api_request(
    body: dict[str, Any] | None,
    *,
    path: str = "/api/photos",
    method: str = "POST",
    stage: str = "$default",
    route_key: str | None = None,
    path_parameters: dict[str, str] | None = None,
    headers: dict[str, str] | None = None,
):
    """建立 API Gateway v2（HTTP API）格式的請求事件

    body 是 dict 時以 JSON 字串放進事件；是 None 時事件的 body 也是 None，用來模擬沒有請求內容的請求（例如 GET）。

    Args:
        body: 請求內容，dict 會轉成 JSON 字串；None 代表沒有請求內容
        path: 請求路徑，放進 rawPath 與 requestContext.http.path；沒給 route_key 時，routeKey 也由它組成
        method: HTTP 方法，放進 requestContext.http.method；沒給 route_key 時，routeKey 也由它組成
        stage: API Gateway 的 stage 名稱，放進 requestContext.stage
        route_key: 路由鍵，例如 "GET /api/jobs/{job_id}"；沒給時用 "<method> <path>"
        path_parameters: 路徑參數，例如 {"job_id": "j1"}；有給才放進事件的 pathParameters，沒給時事件不含這個欄位
        headers: 請求標頭，例如 {"Idempotency-Key": "..."}；有給才放進事件的 headers（複製一份，之後改動傳入的 dict 不影響事件），
            沒給時事件不含這個欄位

    Returns:
        符合 API Gateway v2 格式的事件 dict
    """
    event = {
        "version": "2.0",
        "routeKey": f"{method} {path}" if route_key is None else route_key,
        "rawPath": path,
        "requestContext": {"http": {"method": method, "path": path}, "stage": stage},
        "body": None if body is None else json.dumps(body, ensure_ascii=False),
        "isBase64Encoded": False,
    }
    if path_parameters is not None:
        event["pathParameters"] = path_parameters
    if headers is not None:
        event["headers"] = dict(headers)
    return event


def lambda_context(
    arn: str = INVOKED_FUNCTION_ARN,
    function_name: str = "photos",
    remaining_time_ms: int = 120_000,
    aws_request_id: str = LAMBDA_REQUEST_ID,
) -> SimpleNamespace:
    """建立 Lambda context 替身，帶 function_name、invoked_function_arn、aws_request_id 與 get_remaining_time_in_millis()

    get_remaining_time_in_millis() 不帶參數，回傳 remaining_time_ms，與真正 Lambda context 的用法相同。

    Args:
        arn: 後端派送背景 worker 時呼叫的函式 ARN，預設是原函式的 ARN
        function_name: 這支函式的名稱，預設是原函式的名稱 photos
        remaining_time_ms: get_remaining_time_in_millis() 回傳的剩餘毫秒數，預設 120 秒，與照片函式的逾時相同
        aws_request_id: 這次 Lambda 呼叫的 request id，擷取 worker 認領任務時當成 request_id；預設是 LAMBDA_REQUEST_ID
    """
    return SimpleNamespace(
        function_name=function_name,
        invoked_function_arn=arn,
        aws_request_id=aws_request_id,
        get_remaining_time_in_millis=lambda: remaining_time_ms,
    )


def response_body(response: dict[str, Any]) -> Any:
    """把後端回應的 body 字串解析成 JSON"""
    return json.loads(response["body"])


def event_json_lines(output: str, event: str) -> list[str]:
    """從標準輸出的文字裡挑出 event 欄位等於指定值的 JSON 行，其他行（例如 [DEBUG] 純文字）一律略過

    回傳的是原始的整行文字，測試可以再用 json.loads 解析，也可以檢查整行有沒有出現不該洩漏的內容。
    """
    lines = []
    for line in output.splitlines():
        try:
            entry = json.loads(line)
        except ValueError:
            continue
        if isinstance(entry, dict) and entry.get("event") == event:
            lines.append(line)
    return lines
