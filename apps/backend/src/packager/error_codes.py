"""打包失敗的錯誤代碼：把例外歸到固定的代碼，並查出代碼的白話說明

打包遇到沒有其他訊息可用的例外時，不把例外的原文交給使用者
（原文可能帶有內部路徑或設定細節），而是歸到一個錯誤代碼，只留下代碼與它的說明。
這個模組只做兩件事：判斷例外屬於哪個代碼（classify_packaging_error），
以及依代碼的數值查出說明（packaging_error_meaning）。它不決定要不要寫進打包文件，也不呼叫 AWS 或 HTTP。
"""

import errno
from enum import IntEnum

from packager import repository
from packager.fetcher import ImageHostsConfigurationError


class PackagingErrorCode(IntEnum):
    """打包失敗的錯誤代碼，以數值當代碼；數值會寫進打包的錯誤訊息與紀錄，所以既有的數值不要改動"""

    # 其他非預期的錯誤：沒有符合下面任何一種判斷的例外，都歸到這裡
    UNEXPECTED = 1000
    # 打包服務的暫存空間不足：寫入 ZIP 時，作業系統回報已經沒有可用的空間
    STORAGE_FULL = 1001
    # ZIP 上傳到 S3 失敗：S3 拒絕上傳（例如沒有寫入權限），或上傳時連線中斷、逾時（S3 與 botocore 回報的失敗由 storage.s3.upload_file 包成 S3UploadFailedError）
    UPLOAD_FAILED = 1002
    # 圖片主機設定（環境變數 IMAGE_HOSTS）無法使用：缺少、格式錯誤，或列出了未核准的主機
    IMAGE_HOSTS_INVALID = 1003


# 代碼的意思對照表：以代碼的數值為鍵，值是給使用者與紀錄看的白話說明
PACKAGING_ERROR_MEANINGS: dict[int, str] = {
    PackagingErrorCode.UNEXPECTED.value: "其他非預期的錯誤",
    PackagingErrorCode.STORAGE_FULL.value: "打包服務的暫存空間不足",
    PackagingErrorCode.UPLOAD_FAILED.value: "ZIP 上傳到 S3 失敗",
    PackagingErrorCode.IMAGE_HOSTS_INVALID.value: "圖片主機設定（IMAGE_HOSTS）無法使用",
}

# 查不到代碼的意思時回傳的文字：代碼不在對照表裡，或收到的不是整數
UNKNOWN_ERROR_CODE_MEANING = "未知的錯誤代碼"


def classify_packaging_error(error: BaseException) -> PackagingErrorCode:
    """依例外的種類決定打包失敗的錯誤代碼，判斷順序固定；沒有符合的例外一律歸到 UNEXPECTED

    Args:
        error (BaseException): 打包過程中拋出的例外

    Returns:
        PackagingErrorCode: 對應的錯誤代碼，這個函式不會拋出例外
    """
    # 寫入時空間已滿：OSError 的 errno 是 ENOSPC；errno 是其他值（例如沒有權限）的 OSError 不算
    if isinstance(error, OSError) and error.errno == errno.ENOSPC:
        return PackagingErrorCode.STORAGE_FULL
    # ZIP 上傳到 S3 失敗：由 repository 判斷，判斷的程式在 storage 層（S3UploadFailedError，連線錯誤也被包成它）
    if repository.is_zip_upload_failure(error):
        return PackagingErrorCode.UPLOAD_FAILED
    # 環境變數 IMAGE_HOSTS 無法使用，由 fetcher.get_image_hosts 拋出
    if isinstance(error, ImageHostsConfigurationError):
        return PackagingErrorCode.IMAGE_HOSTS_INVALID
    return PackagingErrorCode.UNEXPECTED


def packaging_error_meaning(code_value: int) -> str:
    """依錯誤代碼的數值查出白話說明；查不到時回傳「未知的錯誤代碼」，不會拋出例外

    Args:
        code_value (int): 錯誤代碼的數值，例如 1001（PackagingErrorCode 的成員也可以）

    Returns:
        str: 代碼的說明文字；代碼不在對照表裡，或收到的不是整數，回傳 UNKNOWN_ERROR_CODE_MEANING
    """
    if not isinstance(code_value, int):
        return UNKNOWN_ERROR_CODE_MEANING
    return PACKAGING_ERROR_MEANINGS.get(code_value, UNKNOWN_ERROR_CODE_MEANING)
