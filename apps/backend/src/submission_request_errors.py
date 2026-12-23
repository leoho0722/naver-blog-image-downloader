"""提交請求的錯誤代碼：提交照片任務（POST /api/photos）被拒絕時，回給使用者的錯誤代碼，以及代碼的白話說明

使用者的提交被拒絕時，回應訊息的結尾會帶一個錯誤代碼（例如「（錯誤代碼：2011）」），
客服或開發者靠它就能知道是哪一種原因，不必把請求內容或例外原文交給使用者。
這個模組只做兩件事：定義代碼（SubmissionRequestErrorCode），以及依代碼的數值查出說明（submission_request_error_meaning）。
它不判斷請求為什麼被拒絕，也不組 HTTP 回應。

代碼從 2001 起，以十位數分組：200x 是請求本文的問題，201x 是本文的內容格式，202x 是文章網址，
203x 是 Idempotency-Key 標頭，204x 是事件本身。已經給出去的數值不能改，也不能挪給別的原因，
因為使用者與客服可能已經記下它。

規則的來源是 `photo-jobs` spec；`contracts/job/submission_request_errors.json` 是 Python 與 Go 兩邊的測試共用的
機器可讀版本，兩邊的代碼與說明都要和它逐字相同，不一樣就是測試失敗。

這個模組只匯入標準函式庫，不匯入後端其他模組（例如 packager.error_codes）：提交入口只需要代碼與說明，
不該為了它帶進打包與 S3 的程式。所以「查不到代碼」的說明文字在這裡自己定義一份
（和 packager.error_codes 的 UNKNOWN_ERROR_CODE_MEANING 是同一句話），不從那個模組匯入。
"""

from enum import IntEnum

# 查不到代碼的意思時回傳的文字：代碼不在對照表裡，或收到的不是整數
UNKNOWN_SUBMISSION_REQUEST_ERROR_MEANING = "未知的錯誤代碼"


class SubmissionRequestErrorCode(IntEnum):
    """提交請求被拒絕的錯誤代碼，以數值當代碼；數值會出現在使用者看到的訊息裡，所以既有的數值不要改動

    成員名稱與數值、說明都和 contracts/job/submission_request_errors.json 的 codes 逐一相同；
    Go 後端的同名型別 SubmissionRequestErrorCode 也依同一份共用檔，兩邊的名稱與數值一致。
    """

    # 沒有請求本文，或本文是空的（沒有 body 欄位、body 是 null 或空字串）：Python 與 Go 都會產生
    BODY_MISSING = 2001
    # 請求本文超過 16384 位元組：Python 與 Go 都會產生，在解析之前就先檢查
    BODY_TOO_LARGE = 2002
    # 請求本文以 base64 送來而無法使用：Python 只要事件標成 base64 就回這個，Go 是 base64 解不開才回這個
    BODY_BASE64_UNUSABLE = 2003
    # 請求本文不是合法的 JSON：語法錯誤、含 NaN 或 Infinity、巢狀太深、頂層數字寫到一半等，Python 與 Go 都會產生
    BODY_NOT_JSON = 2011
    # 第一個 JSON 值後面還有 JSON 空白以外的多餘資料：Python 與 Go 都會產生
    BODY_TRAILING_DATA = 2012
    # 請求本文最外層不是 JSON 物件（例如陣列、字串、數字、null）：Python 與 Go 都會產生
    BODY_NOT_OBJECT = 2013
    # 任何一層物件有重複的成員名稱，不論兩個值是否相同：Python 與 Go 都會產生
    MEMBER_NAME_REPEATED = 2014
    # 本文有 blog_url 以外的成員（包括只有大小寫不同的名稱）：Python 與 Go 都會產生
    MEMBER_NOT_ALLOWED = 2015
    # blog_url 的值不是字串也不是 null：Python 與 Go 都會產生
    BLOG_URL_NOT_STRING = 2016
    # 本文裡有字串無法以 UTF-8 表示（落單的代理字元，例如 JSON 跳脫寫法的 ud800）：Python 與 Go 都會產生
    TEXT_NOT_ENCODABLE = 2017
    # 沒有帶文章網址（沒有 blog_url 成員，或它是 null）：Python 與 Go 都會產生
    BLOG_URL_MISSING = 2021
    # 文章網址不是單篇 Naver 部落格文章：Python 與 Go 都會產生
    BLOG_URL_INVALID = 2022
    # Idempotency-Key 標頭沒有，或出現不只一次：Python 與 Go 都會產生
    IDEMPOTENCY_KEY_MISSING_OR_REPEATED = 2031
    # Idempotency-Key 標頭的值不是標準寫法的 UUID：Python 與 Go 都會產生
    IDEMPOTENCY_KEY_NOT_UUID = 2032
    # API Gateway 的事件版本不是 2.0：只有 Go 會產生，Python 不檢查事件版本（照樣定義它，兩邊的代碼表才逐項相同）
    EVENT_VERSION_UNSUPPORTED = 2041
    # 事件讀不成 API Gateway 的請求格式：只有 Go 會產生，Python 收到的事件已經是 dict，不會遇到（照樣定義它，兩邊的代碼表才逐項相同）
    EVENT_UNREADABLE = 2042


# 代碼的意思對照表：以代碼的數值為鍵，值是給使用者與客服看的白話說明；說明要和共用檔的 codes 逐字相同
SUBMISSION_REQUEST_ERROR_MEANINGS: dict[int, str] = {
    SubmissionRequestErrorCode.BODY_MISSING.value: "沒有請求本文，或本文是空的",
    SubmissionRequestErrorCode.BODY_TOO_LARGE.value: "請求本文超過 16384 位元組",
    SubmissionRequestErrorCode.BODY_BASE64_UNUSABLE.value: "請求本文以 base64 送來，無法使用",
    SubmissionRequestErrorCode.BODY_NOT_JSON.value: "請求本文不是合法的 JSON",
    SubmissionRequestErrorCode.BODY_TRAILING_DATA.value: "JSON 後面還有多餘的資料",
    SubmissionRequestErrorCode.BODY_NOT_OBJECT.value: "請求本文最外層不是 JSON 物件",
    SubmissionRequestErrorCode.MEMBER_NAME_REPEATED.value: "同一個物件裡有重複的成員名稱",
    SubmissionRequestErrorCode.MEMBER_NOT_ALLOWED.value: "有 blog_url 以外的成員",
    SubmissionRequestErrorCode.BLOG_URL_NOT_STRING.value: "blog_url 不是字串也不是 null",
    SubmissionRequestErrorCode.TEXT_NOT_ENCODABLE.value: "請求本文含有無法以 UTF-8 表示的文字",
    SubmissionRequestErrorCode.BLOG_URL_MISSING.value: "沒有帶文章網址",
    SubmissionRequestErrorCode.BLOG_URL_INVALID.value: "文章網址不是單篇 Naver 部落格文章",
    SubmissionRequestErrorCode.IDEMPOTENCY_KEY_MISSING_OR_REPEATED.value: "沒有剛好一個 Idempotency-Key 標頭",
    SubmissionRequestErrorCode.IDEMPOTENCY_KEY_NOT_UUID.value: "Idempotency-Key 不是標準寫法的 UUID",
    SubmissionRequestErrorCode.EVENT_VERSION_UNSUPPORTED.value: "API Gateway 的事件版本不是 2.0",
    SubmissionRequestErrorCode.EVENT_UNREADABLE.value: "事件不是 API Gateway 的請求格式",
}


def submission_request_error_meaning(code_value) -> str:
    """依錯誤代碼的數值查出白話說明；查不到時回傳「未知的錯誤代碼」，不會拋出例外

    Args:
        code_value: 錯誤代碼的數值，例如 2011（SubmissionRequestErrorCode 的成員也可以）；
            任何型別都可以傳入，不是整數的值一律當成查不到

    Returns:
        str: 代碼的說明文字；代碼不在對照表裡（例如 2000、1001），或收到的不是整數，
            回傳 UNKNOWN_SUBMISSION_REQUEST_ERROR_MEANING
    """
    if not isinstance(code_value, int):
        return UNKNOWN_SUBMISSION_REQUEST_ERROR_MEANING
    return SUBMISSION_REQUEST_ERROR_MEANINGS.get(code_value, UNKNOWN_SUBMISSION_REQUEST_ERROR_MEANING)
