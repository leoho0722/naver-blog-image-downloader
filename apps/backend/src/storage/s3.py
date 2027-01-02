"""S3 的唯一出口：整個後端只有這個檔案會建立 S3 client、認得 botocore 與 boto3 的 S3 錯誤型別，
其他模組都經由這裡讀寫 S3
"""

import json
import os

import boto3
from boto3.exceptions import S3UploadFailedError
from botocore.exceptions import BotoCoreError, ClientError

# 放 S3 bucket 名稱的環境變數，由 infra/photo-resources.yaml 設定在任務服務與打包服務（照片函式沒有，它不載入這個模組）
_BUCKET_NAME_ENV = "S3_BUCKET_NAME"


def _read_bucket_name() -> str:
    """讀出存放任務與打包檔案的 S3 bucket 名稱

    沒設定，或設成空字串，都視同沒設定，直接以錯誤結束，不用任何預設名稱：
    預設名稱會讓漏掉設定的函式悄悄去讀寫另一個環境的 bucket。

    Returns:
        str: S3 bucket 名稱

    Raises:
        RuntimeError: S3_BUCKET_NAME 沒設定或是空字串
    """
    bucket_name = os.environ.get(_BUCKET_NAME_ENV, "")
    if not bucket_name:
        raise RuntimeError(f"{_BUCKET_NAME_ENV} 未設定")
    return bucket_name


# 存放任務與打包檔案的 S3 bucket 名稱。載入模組時讀取一次，而且排在建立 S3 client 之前：
# 沒有 bucket 名稱時這兩支函式什麼都做不了，所以在載入時就失敗，不等到做了一半才出錯
BUCKET_NAME = _read_bucket_name()

# 整個後端唯一的 S3 client（載入模組時建立一次）；每個函式在呼叫時才讀取它，測試可以直接替換成假的
_client = boto3.client("s3")

# 條件寫入被判定為「物件已被別人更新」的 S3 錯誤代碼
_CONDITIONAL_WRITE_CONFLICT_CODES = frozenset({"PreconditionFailed", "ConditionalRequestConflict", "412", "409"})

# 條件寫入被判定為「物件已被別人更新」的 HTTP 狀態碼
_CONDITIONAL_WRITE_CONFLICT_STATUSES = frozenset({409, 412})

# S3 回報「這個 key 沒有物件」的錯誤代碼；不看 HTTP 404，因為儲存桶不存在（NoSuchBucket）也是 404，那是設定錯誤
_MISSING_OBJECT_CODE = "NoSuchKey"


class ConditionalWriteConflict(Exception):
    """條件寫入被 S3 拒絕，原因是物件已被別人更動過，有三種情況都會拋出這個例外：

    - 帶 IfMatch 的寫入：讀取之後物件已被別人更新（ETag 不符）
    - 帶 IfMatch 的寫入：讀取之後物件已被刪除（S3 回 NoSuchKey），呼叫端重讀就會得到「不存在」
    - 帶 IfNoneMatch="*" 的寫入：物件已經存在，只在不存在時才寫入的建立操作不能覆蓋它

    原本的 S3 錯誤會保留在 __cause__，呼叫端只需要接這個例外，不必認得 botocore 的錯誤。
    """


def _is_conditional_write_conflict(error: ClientError) -> bool:
    """判斷 S3 錯誤是否為條件寫入衝突

    Args:
        error (ClientError): 寫入時收到的 S3 錯誤

    Returns:
        bool: 錯誤代碼或 HTTP 狀態碼屬於條件寫入衝突時回傳 True
    """
    response = error.response
    code = response.get("Error", {}).get("Code")
    status = response.get("ResponseMetadata", {}).get("HTTPStatusCode")
    return code in _CONDITIONAL_WRITE_CONFLICT_CODES or status in _CONDITIONAL_WRITE_CONFLICT_STATUSES


def read_json(key: str) -> dict | None:
    """從 S3 讀取 JSON 資料（一般讀取）

    只有 NoSuchKey 當成「不存在」回傳 None，其他 S3 錯誤與 JSON 解析錯誤都照常往外拋。

    Args:
        key (str): S3 object key

    Returns:
        解析後的 JSON dict，若 key 不存在則回傳 None
    """
    data, _ = read_json_with_etag(key)
    return data


def read_json_with_etag(key: str) -> tuple[dict | None, str | None]:
    """從 S3 讀取 JSON 資料與目前的 ETag（一般讀取），供條件更新使用

    只有 NoSuchKey 當成「不存在」回傳 (None, None)，其他 S3 錯誤與 JSON 解析錯誤都照常往外拋。

    Args:
        key (str): S3 object key

    Returns:
        tuple[dict | None, str | None]: (解析後的 JSON dict, ETag)；key 不存在時為 (None, None)
    """
    try:
        resp = _client.get_object(Bucket=BUCKET_NAME, Key=key)
        data = json.loads(resp["Body"].read().decode("utf-8"))
        return data, resp.get("ETag")
    except ClientError as e:
        if e.response["Error"]["Code"] == _MISSING_OBJECT_CODE:
            return None, None
        raise


def read_json_lenient(key: str) -> dict | None:
    """從 S3 讀取 JSON 資料（寬鬆讀取）：任何 S3 錯誤都當成沒有，回傳 None

    給快取索引使用：快取讀取失敗時重新打包，不讓整個請求失敗，
    所以任何 S3 錯誤都當成沒有快取，不只認 NoSuchKey。
    只有 S3 錯誤會被吞掉，JSON 解析錯誤仍會往外拋。

    Args:
        key (str): S3 object key

    Returns:
        解析後的 JSON dict，若讀取時發生任何 S3 錯誤則回傳 None
    """
    try:
        resp = _client.get_object(Bucket=BUCKET_NAME, Key=key)
        return json.loads(resp["Body"].read().decode("utf-8"))
    except ClientError:
        return None


def write_json(key: str, data: dict):
    """把 JSON 資料寫入 S3（整份覆蓋）

    Args:
        key (str): S3 object key
        data (dict): 要寫入的 JSON 資料
    """
    _client.put_object(
        Bucket=BUCKET_NAME,
        Key=key,
        Body=json.dumps(data, ensure_ascii=False),
        ContentType="application/json",
    )


def write_json_if_match(key: str, data: dict, etag: str):
    """僅在物件的 ETag 與讀取時相同（沒被別人更新過）時，才寫入 JSON 資料

    Args:
        key (str): S3 object key
        data (dict): 要寫入的 JSON 資料
        etag (str): 讀取時取得的 ETag

    Raises:
        ValueError: 沒有提供 ETag 時
        ConditionalWriteConflict: 物件在讀取之後已被別人更新，或已被刪除時
    """
    if not etag:
        raise ValueError("S3 條件更新缺少 ETag")
    try:
        _client.put_object(
            Bucket=BUCKET_NAME,
            Key=key,
            Body=json.dumps(data, ensure_ascii=False),
            ContentType="application/json",
            IfMatch=etag,
        )
    except ClientError as error:
        # 讀取之後物件被刪除（例如生命週期規則清掉）時 S3 回 NoSuchKey，同樣代表讀到的內容已經過時，交給呼叫端重讀重判
        missing = error.response.get("Error", {}).get("Code") == _MISSING_OBJECT_CODE
        if missing or _is_conditional_write_conflict(error):
            raise ConditionalWriteConflict(f"S3 條件寫入衝突：{key}") from error
        raise


def write_json_if_absent(key: str, data: dict):
    """僅在物件不存在時，才寫入 JSON 資料（已存在就不覆蓋）

    給「建立任務」使用：同一個任務 ID 只能建立一次，已經有人建立過就回報衝突，不蓋掉既有的內容。

    Args:
        key (str): S3 object key
        data (dict): 要寫入的 JSON 資料

    Raises:
        ConditionalWriteConflict: 物件已經存在時
    """
    try:
        _client.put_object(
            Bucket=BUCKET_NAME,
            Key=key,
            Body=json.dumps(data, ensure_ascii=False),
            ContentType="application/json",
            IfNoneMatch="*",
        )
    except ClientError as error:
        if _is_conditional_write_conflict(error):
            raise ConditionalWriteConflict(f"S3 條件寫入衝突：{key}") from error
        raise


def upload_file(file_path: str, key: str):
    """把本機檔案上傳到 S3；S3 或 botocore 回報的上傳失敗一律拋出 S3UploadFailedError

    boto3 只把 S3 回的錯誤（ClientError，例如沒有寫入權限）包成 S3UploadFailedError，
    連線中斷、逾時這類 botocore 錯誤（BotoCoreError，SDK 自己的重試用完之後）會原樣拋出。
    這裡比照 boto3 的寫法，把後者也包成 S3UploadFailedError，原本的錯誤留在 __cause__，
    呼叫端只要認得一種「上傳失敗」，不必知道失敗的是哪一種錯誤。

    Args:
        file_path (str): 本機檔案路徑
        key (str): 上傳後的 S3 object key

    Raises:
        S3UploadFailedError: S3 拒絕上傳，或上傳時連線中斷、逾時
    """
    try:
        _client.upload_file(file_path, BUCKET_NAME, key)
    except BotoCoreError as error:
        raise S3UploadFailedError(f"Failed to upload {file_path} to {BUCKET_NAME}/{key}: {error}") from error


def is_upload_failure(error: BaseException) -> bool:
    """判斷例外是不是 upload_file 上傳失敗時拋出的例外

    upload_file 遇到 S3 或 botocore 回報的上傳失敗時一律拋出 S3UploadFailedError（讀本機檔案的 OSError 這類錯誤不包裝）：S3 拒絕上傳（例如沒有寫入權限）由 boto3 包裝，
    連線中斷、逾時這類 botocore 錯誤由 upload_file 自己包裝。
    這個函式讓其他模組不必認得 AWS SDK 的例外型別，也能判斷「上傳失敗」。
    例外本身不會被改寫，呼叫端拿到的仍是原本的例外。

    Args:
        error (BaseException): 要判斷的例外，任何型別都可以傳入

    Returns:
        bool: 是上傳失敗的例外回傳 True，其他例外（包括不是例外的值）回傳 False
    """
    return isinstance(error, S3UploadFailedError)


def object_exists_lenient(key: str) -> bool:
    """檢查 S3 物件是否存在（寬鬆檢查）：任何 S3 錯誤都當成不存在

    Args:
        key (str): S3 object key

    Returns:
        bool: 物件存在回傳 True；不存在或檢查時發生任何 S3 錯誤回傳 False
    """
    try:
        _client.head_object(Bucket=BUCKET_NAME, Key=key)
        return True
    except ClientError:
        return False


def generate_presigned_get_url(key: str, expires_in: int = 3600) -> str:
    """產生 S3 物件的預先簽名下載連結（GET）

    Args:
        key (str): S3 object key
        expires_in (int): 連結有效秒數，預設 3600（1 小時）

    Returns:
        str: 預先簽名的下載網址
    """
    return _client.generate_presigned_url(
        "get_object",
        Params={"Bucket": BUCKET_NAME, "Key": key},
        ExpiresIn=expires_in,
    )
