"""Naver 部落格網址檢查：提交入口與擷取 worker 共用同一套規則

這個模組只回答一個問題：「這個值能不能交給瀏覽器開啟？」
合格的網址只能是 https 開頭、主機剛好是 blog.naver.com 或 m.blog.naver.com 的網址，
防止有人把任意網站的網址送進來，讓後端的瀏覽器去開啟。

只檢查「主機」這一層，不看路徑、查詢參數與片段，所以部落格首頁與單篇文章網址都合格。
只匯入標準函式庫，不碰 boto3 與 Playwright，純函式、不連網，可以直接用表格測試。
"""

import re
from urllib.parse import SplitResult, urlsplit

# BLOG_URL_REJECTED_MESSAGE 是網址不合格時回給使用者的固定訊息：
# 提交入口的 HTTP 400 與擷取 worker 標成失敗的任務都用這一句，而且不帶回使用者送來的任何文字
BLOG_URL_REJECTED_MESSAGE = "blog_url 必須是 Naver 部落格的 HTTPS 網址（blog.naver.com 或 m.blog.naver.com）。"

# _MAX_URL_BYTES 是網址以 UTF-8 編碼後最多可以有幾個位元組，和 Go 後端的上限一致
_MAX_URL_BYTES = 2048

# _FORBIDDEN_CHARACTERS 是網址裡不能出現的字元：控制字元 U+0000–U+001F、U+007F，加上反斜線。
# 必須先擋掉再交給 urlsplit：urlsplit 會默默刪掉 tab 與換行，還會把 https://evil.example\@blog.naver.com/
# 看成主機是 blog.naver.com（evil.example\ 被當成帳號），但 Chromium 把反斜線當成路徑分隔，實際開啟的是 evil.example
_FORBIDDEN_CHARACTERS = re.compile(r"[\x00-\x1f\x7f\\]")

# _ALLOWED_SCHEME 是唯一允許的通訊協定；urlsplit 已經把 scheme 轉成小寫，所以大小寫不拘
_ALLOWED_SCHEME = "https"

# _ALLOWED_HOSTS 是唯一允許的主機（桌面版與手機版）；urlsplit 已經把主機轉成小寫，比對時要整個字串相等，
# 結尾多一個點、後面接其他網域或含 % 的寫法都不相等
_ALLOWED_HOSTS = frozenset({"blog.naver.com", "m.blog.naver.com"})


def _split_url(url: str) -> SplitResult | None:
    """用標準函式庫把網址切成各個部分；解析器認為網址不合法（拋出 ValueError）時回傳 None。

    例如 https://[blog.naver.com/user/1 少了結尾的方括號，urlsplit 會拋出 ValueError，這裡當成不合格。

    Args:
        url (str): 已經去掉前後空白、也已經確認沒有控制字元與反斜線的網址

    Returns:
        SplitResult | None: 切好的網址；解析失敗時是 None
    """
    try:
        return urlsplit(url)
    except ValueError:
        return None


def _has_port(parts: SplitResult) -> bool:
    """判斷網址有沒有連接埠號碼；連接埠寫得不合法（不是數字、超過 65535）也算「有」，一律不放行。

    https://blog.naver.com:/user/1 的冒號後面沒有數字，解析器視為沒有連接埠，和 Go 後端一致，所以不算有。
    連接埠是 0 也算有，所以要用「是不是 None」判斷，不能用真假值判斷。

    Args:
        parts (SplitResult): urlsplit 切好的網址

    Returns:
        bool: 有連接埠或連接埠不合法是 True，沒有連接埠是 False
    """
    try:
        return parts.port is not None
    except ValueError:
        return True


def check_blog_url(value: object) -> str | None:
    """檢查一個值是不是可以開啟的 Naver 部落格網址；合格就回傳去掉前後空白的網址，不合格回傳 None。

    收任何型別的值，任何輸入都不會拋出例外（包含 None、清單、含落單代理字元的字串），
    不合格一律回傳 None；呼叫端不需要另外包 try。

    先去掉前後空白（空白的定義同 str.strip()），再依序檢查，任何一項不符就不合格：
    1. 是字串。
    2. 以 UTF-8 編碼後最多 2048 位元組（無法編碼的字串，例如含落單代理字元，不合格）。
    3. 不含控制字元 U+0000–U+001F、U+007F，也不含反斜線（要在 urlsplit 之前擋，原因見 _FORBIDDEN_CHARACTERS）。
    4. 標準函式庫的 urlsplit 解析不出錯。
    5. scheme 是 https（不分大小寫）。
    6. 有主機（https:blog.naver.com/user/1 這種沒有網路位置的寫法不合格）。
    7. 沒有帳號密碼（連 https://@blog.naver.com/ 這種空的帳號也不放行）。
    8. 沒有連接埠號碼。
    9. 主機（小寫）剛好是 blog.naver.com 或 m.blog.naver.com。

    不檢查路徑、查詢參數與片段。回傳的網址只去掉前後空白，其他部分（大小寫、手機版）原樣保留。

    Args:
        value (object): 要檢查的值，可以是任何型別

    Returns:
        str | None: 合格時是去掉前後空白的網址；不合格時是 None
    """
    # 1. 不是字串（例如數字、None、清單）一律不合格
    if not isinstance(value, str):
        return None
    # 去掉前後空白後的網址，也是合格時要回傳的值
    url = value.strip()
    # 2. 長度以 UTF-8 位元組計算；含落單代理字元的字串無法編碼，直接不合格
    try:
        if len(url.encode("utf-8")) > _MAX_URL_BYTES:
            return None
    except UnicodeEncodeError:
        return None
    # 3. 控制字元與反斜線要在 urlsplit 之前擋掉
    if _FORBIDDEN_CHARACTERS.search(url):
        return None
    # 4. 解析網址；解析器拋出 ValueError 就不合格
    parts = _split_url(url)
    if parts is None:
        return None
    # 5. 只接受 https
    if parts.scheme != _ALLOWED_SCHEME:
        return None
    # 網址的主機（已轉小寫）；沒有網路位置時是 None
    hostname = parts.hostname
    # 6. 一定要有主機
    if not hostname:
        return None
    # 7. 不可以有帳號密碼；用「是不是 None」判斷，空的帳號（https://@blog.naver.com/）也要擋下
    if parts.username is not None:
        return None
    # 8. 不可以有連接埠號碼
    if _has_port(parts):
        return None
    # 9. 主機必須剛好是允許的兩個主機之一
    if hostname not in _ALLOWED_HOSTS:
        return None
    return url
