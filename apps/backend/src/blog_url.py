"""Naver 部落格文章網址檢查：提交入口與擷取 worker 共用同一套規則

這個模組只回答一個問題：「這個值是不是單篇 Naver 部落格文章的網址？」
是的話，回傳統一寫法的「正規網址」（https://blog.naver.com/<部落格 ID>/<文章編號>）；不是就回傳 None。
後端只保存、傳遞與開啟正規網址，防止有人把任意網站的網址、或不是單篇文章的網址送進來，讓後端的瀏覽器去開啟。

規則的唯一依據是 openspec 的 photo-jobs 需求「Photo jobs accept only single Naver blog article URLs」；
Web、Go 後端與這個模組用同一份案例（contracts/job/blog_urls.json）測試，所以三邊的判斷一致。

實作刻意照規則逐步切開原始字串，不用標準函式庫的網址解析器 urlsplit：它會默默刪掉 tab 與換行，
也會把反斜線、空的連接埠當成合法寫法，看到的主機和瀏覽器實際開啟的不一定相同。
同樣的理由，前後空白不用 str.strip() 或 str.isspace()（它們認得的空白比規則多，連 U+001F 這種控制字元都算），
也不用正規表示式的 $（它會放過結尾的換行）。
只匯入標準函式庫，不碰 boto3 與 Playwright，純函式、不連網，可以直接用表格測試。
"""

import re
import string
import unicodedata
from typing import NamedTuple
from urllib.parse import quote, unquote_to_bytes

# BLOG_URL_REJECTED_MESSAGE 是網址不合格時回給使用者的固定訊息，和 Go 後端的 invalidArticleURLMessage 是同一句：
# 提交入口的 HTTP 400 與擷取 worker 標成失敗的任務都用這一句，而且不帶回使用者送來的任何文字。
# 不合格包含主機不對，也包含主機正確、但不是單篇文章的網址（例如部落格首頁），所以訊息請使用者貼上單篇文章的網址
BLOG_URL_REJECTED_MESSAGE = "請貼上單篇 Naver 部落格文章的網址。"

# _MAX_URL_BYTES 是網址（去掉前後空白之後）以 UTF-8 編碼後最多可以有幾個位元組，和 Go 後端、Web 的上限一致
_MAX_URL_BYTES = 2048

# _WHITE_SPACE_CHARACTERS 是前後要去掉的空白字元：Unicode 定義的 White_Space，和 Go 的 strings.TrimSpace 相同。
# 包含 tab、換行、垂直 tab、換頁、歸位、空格、U+0085、不換行空格、U+1680、U+2000 到 U+200A 的各種寬度空格、
# 行分隔符號、段落分隔符號、U+202F、U+205F 與全形空格；U+001F 這類控制字元不在其中，所以不會被去掉
_WHITE_SPACE_CHARACTERS = (
    "\t\n\x0b\x0c\r \x85\xa0\u1680"
    "\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a"
    "\u2028\u2029\u202f\u205f\u3000"
)

# _REQUIRED_PREFIX 是網址一定要有的開頭；比對時只有 ASCII 的 A 到 Z 會被當成小寫，所以 HTTPS:// 也算
_REQUIRED_PREFIX = "https://"

# _FORBIDDEN_CHARACTERS 是網址裡不能出現的字元：控制字元 U+0000–U+001F、U+007F，加上反斜線。
# 要在切開網址之前就擋掉：Chromium 把反斜線當成路徑分隔，https://evil.example\@blog.naver.com/ 實際開啟的是 evil.example
_FORBIDDEN_CHARACTERS = re.compile(r"[\x00-\x1f\x7f\\]")

# _MALFORMED_PERCENT_ESCAPE 找出「後面沒有接兩個十六進位數字」的百分號，例如 %zz 或結尾的 %4；十六進位數字只認 ASCII
_MALFORMED_PERCENT_ESCAPE = re.compile(r"%(?![0-9A-Fa-f]{2})")

# _ASCII_LOWERCASE_TABLE 是 str.translate 用的對照表，只把 ASCII 的 A 到 Z 換成小寫。
# 不用 str.lower()：它也會換掉非 ASCII 的字元（例如 U+212A 的 Kelvin 符號會變成 k），規則要求這些字元不能被當成 ASCII 字母
_ASCII_LOWERCASE_TABLE = str.maketrans(string.ascii_uppercase, string.ascii_lowercase)

# _ALLOWED_HOSTS 是唯一允許的主機（桌面版與手機版），比對時只把 ASCII 的 A 到 Z 換成小寫，整個字串都要相等：
# 帳號、連接埠、空的連接埠、百分號、結尾的點與其他寫法的主機，都不相等
_ALLOWED_HOSTS = frozenset({"blog.naver.com", "m.blog.naver.com"})

# _POST_VIEW_PATHS 是用查詢參數帶部落格 ID 與文章編號的兩個路徑；整個路徑要完全相等（還原百分號跳脫之後、去掉結尾斜線之前比對）
_POST_VIEW_PATHS = frozenset({"/PostView.naver", "/PostView.nhn"})

# _MAX_BLOG_ID_CHARACTERS 是部落格 ID 最多可以有幾個字元（以 Unicode 的 code point 計算，不是位元組也不是 UTF-16 單位）
_MAX_BLOG_ID_CHARACTERS = 64

# _LOG_NUMBER_PATTERN 是文章編號的樣式：1 到 20 個 ASCII 數字（用明確的 [0-9]，因為 \d 也認得全形數字等其他文字的數字）
_LOG_NUMBER_PATTERN = re.compile(r"[0-9]{1,20}")

# _NORMALIZED_URL_PREFIX 是正規網址固定的開頭：一律是桌面版主機，後面接部落格 ID 與文章編號
_NORMALIZED_URL_PREFIX = "https://blog.naver.com/"


class _UrlParts(NamedTuple):
    """照規則切開的網址：只有主機、路徑與查詢三個部分，片段只用來決定查詢在哪裡結束，不保留。"""

    # host 是 https:// 之後、第一個 /、? 或 # 之前的文字，還沒有轉小寫
    host: str
    # path 是主機結束處開始、到查詢或片段之前的文字，沒有路徑時是空字串；還沒有還原百分號跳脫
    path: str
    # query 是第一個 ?（在片段之前）之後、片段之前的文字，沒有查詢時是空字串；還沒有還原百分號跳脫
    query: str


def _fits_byte_limit(text: str) -> bool:
    """判斷網址以 UTF-8 編碼後有沒有超過上限；無法編碼的字串（含落單的代理字元）也算超過，回傳 False。

    後面的步驟（還原百分號跳脫、轉成百分號寫法）都需要字串能編碼成 UTF-8，所以這一步同時擋掉落單的代理字元，
    之後不必再處理編碼失敗。

    Args:
        text (str): 已經去掉前後空白的網址

    Returns:
        bool: 能編碼而且不超過 2048 位元組是 True，其餘是 False
    """
    # 每個字元至少佔 1 個位元組，字元數就超過上限的字串一定超過，不必編碼（也不替超長的輸入配置大量記憶體）
    if len(text) > _MAX_URL_BYTES:
        return False
    try:
        return len(text.encode("utf-8")) <= _MAX_URL_BYTES
    except UnicodeEncodeError:
        return False


def _lowercase_ascii_letters(text: str) -> str:
    """只把 ASCII 的 A 到 Z 換成小寫，其他字元原樣保留（例如 U+017F 不會變成 s）。

    Args:
        text (str): 要轉換的文字

    Returns:
        str: 轉換後的文字
    """
    return text.translate(_ASCII_LOWERCASE_TABLE)


def _split_url(text: str) -> _UrlParts:
    """把已經確認以 https:// 開頭的網址，照規則切成主機、路徑與查詢。

    主機是 https:// 之後、第一個 /、? 或 # 之前的文字；片段是第一個 # 之後的文字；
    查詢是第一個 ?（要在片段之前）之後的文字；路徑是主機結束處到查詢或片段之前的文字。
    直接照字面切，不處理 .、.. 這類路徑片段，也不認得帳號、連接埠。

    Args:
        text (str): 已經去掉前後空白、確認以 https:// 開頭的網址

    Returns:
        _UrlParts: 切好的主機、路徑與查詢
    """
    # https:// 之後的全部文字
    remainder = text[len(_REQUIRED_PREFIX) :]
    # 第一個 # 之前的文字：之後的片段整段不看，片段裡的 ? 也不算查詢
    before_fragment = remainder.split("#", 1)[0]
    # 查詢之前的文字（主機加路徑）與查詢；沒有 ? 時查詢是空字串
    before_query, _, query = before_fragment.partition("?")
    # 主機，以及路徑開頭的斜線與其後的文字；沒有斜線時兩者都是空字串
    host, slash, after_host = before_query.partition("/")
    return _UrlParts(host=host, path=slash + after_host, query=query)


def _decode_percent_escapes(text: str, *, plus_is_space: bool) -> str | None:
    """把百分號跳脫還原成文字；還原出來的位元組不是合法的 UTF-8 時回傳 None。

    呼叫前要先確認每個 % 後面都接兩個十六進位數字。

    Args:
        text (str): 要還原的文字，裡面不含落單的代理字元
        plus_is_space (bool): True 時先把 + 換成空格再還原（查詢用的 application/x-www-form-urlencoded 寫法）；
            False 時 + 維持原樣（路徑用）

    Returns:
        str | None: 還原後的文字；不是合法 UTF-8 時是 None
    """
    if plus_is_space:
        text = text.replace("+", " ")
    try:
        return unquote_to_bytes(text).decode("utf-8")
    except UnicodeDecodeError:
        return None


def _read_query_parameters(query: str) -> dict[str, list[str]] | None:
    """把查詢整理成「參數名稱 → 值的清單」；任何一段不是合法的 UTF-8 就回傳 None。

    以 & 切成幾段，空的段落略過；每段以第一個 = 切成名稱與值（沒有 = 時值是空字串），
    兩者都用查詢的寫法還原（+ 變空格，再還原百分號跳脫）。名稱分大小寫。
    連這個網址不會用到的參數也要能還原：x=%FF 這種段落會讓整個網址不合格。

    Args:
        query (str): 網址的查詢文字，不含開頭的 ?

    Returns:
        dict[str, list[str]] | None: 同名參數的值依出現順序放在同一個清單；有任何一段無法還原時是 None
    """
    # 還原後的參數；同一個名稱出現幾次，清單裡就有幾個值
    parameters: dict[str, list[str]] = {}
    for part in query.split("&"):
        if part == "":
            continue
        raw_name, _, raw_value = part.partition("=")
        # 還原後的名稱與值；任何一個不是合法的 UTF-8 就是 None
        name = _decode_percent_escapes(raw_name, plus_is_space=True)
        value = _decode_percent_escapes(raw_value, plus_is_space=True)
        if name is None or value is None:
            return None
        parameters.setdefault(name, []).append(value)
    return parameters


def _only_value(parameters: dict[str, list[str]], name: str) -> str | None:
    """取得某個參數的值；這個名稱剛好出現一次才有，沒出現或出現多次都回傳 None。

    Args:
        parameters (dict[str, list[str]]): 還原後的查詢參數
        name (str): 參數名稱，分大小寫

    Returns:
        str | None: 剛好出現一次時是它的值，其餘是 None
    """
    values = parameters.get(name, [])
    return values[0] if len(values) == 1 else None


def _read_article(decoded_path: str, parameters: dict[str, list[str]]) -> tuple[str, str] | None:
    """依三種單篇文章的寫法，取出部落格 ID 與文章編號（還沒檢查格式）；都不是就回傳 None。

    三種寫法：
    1. 路徑是 /{部落格 ID}/{文章編號}，結尾可以多一個 /
    2. 路徑剛好是 /PostView.naver 或 /PostView.nhn（此時不去掉結尾的 /），查詢剛好有一個 blogId 與一個 logNo
    3. 路徑是 /{部落格 ID}，結尾可以多一個 /，查詢剛好有一個 logNo

    Args:
        decoded_path (str): 還原百分號跳脫之後的路徑
        parameters (dict[str, list[str]]): 還原後的查詢參數

    Returns:
        tuple[str, str] | None: （部落格 ID, 文章編號）；不是單篇文章的寫法時是 None
    """
    if decoded_path in _POST_VIEW_PATHS:
        post_view_blog_id = _only_value(parameters, "blogId")
        post_view_log_number = _only_value(parameters, "logNo")
        if post_view_blog_id is None or post_view_log_number is None:
            return None
        return post_view_blog_id, post_view_log_number
    # 最多去掉一個結尾的 /；沒有路徑或沒有開頭斜線（例如只有主機）的寫法都不是文章
    article_path = decoded_path.removesuffix("/")
    if not article_path.startswith("/"):
        return None
    # 路徑以 / 切開的各段，不含開頭的斜線
    segments = article_path[1:].split("/")
    if len(segments) == 2:
        return segments[0], segments[1]
    if len(segments) == 1:
        query_log_number = _only_value(parameters, "logNo")
        if query_log_number is None:
            return None
        return segments[0], query_log_number
    return None


def _is_valid_blog_id(blog_id: str) -> bool:
    """判斷部落格 ID 的格式：第一個字元是 Unicode 的字母或數字，其餘是字母、數字、底線或連字號，最多 64 個字元。

    字母與數字依 Unicode 的類別判斷（L 開頭是字母，N 開頭是數字）。

    Args:
        blog_id (str): 還原百分號跳脫之後的部落格 ID

    Returns:
        bool: 格式正確是 True
    """
    if not 1 <= len(blog_id) <= _MAX_BLOG_ID_CHARACTERS:
        return False
    if unicodedata.category(blog_id[0])[0] not in ("L", "N"):
        return False
    return all(unicodedata.category(character)[0] in ("L", "N") or character in ("_", "-") for character in blog_id)


def _is_valid_log_number(log_number: str) -> bool:
    """判斷文章編號的格式：1 到 20 個 ASCII 數字，而且不全是 0。

    Args:
        log_number (str): 文章編號

    Returns:
        bool: 格式正確是 True
    """
    if _LOG_NUMBER_PATTERN.fullmatch(log_number) is None:
        return False
    return log_number.strip("0") != ""


def normalize_blog_url(value: object) -> str | None:
    """檢查一個值是不是單篇 Naver 部落格文章的網址；合格就回傳正規網址，不合格回傳 None。

    收任何型別的值，任何輸入都不會拋出例外（包含 None、清單、bytes、含落單代理字元的字串、超長字串），
    不合格一律回傳 None；呼叫端不需要另外包 try，也沒有任何參數可以關掉檢查。
    回傳值只有兩種意思：正規網址（可以保存、派送與開啟），或 None（一律不能用）。

    規則依 photo-jobs 需求「Photo jobs accept only single Naver blog article URLs」，依序檢查，任何一項不符就不合格：
    1. 是字串。
    2. 先去掉前後的 Unicode 空白（White_Space），去掉之後以 UTF-8 編碼最多 2048 位元組；無法編碼（落單的代理字元）不合格。
    3. 以 https:// 開頭（只有 ASCII 的 A 到 Z 視同小寫，所以 HTTPS:// 也行）。
    4. 不含反斜線與控制字元 U+0000–U+001F、U+007F；每個 % 後面都接兩個十六進位數字。
    5. 照字面切成主機、路徑、查詢、片段（見 _split_url）；主機剛好是 blog.naver.com 或 m.blog.naver.com
       （同樣只把 ASCII 的 A 到 Z 視同小寫）。
    6. 路徑沒有 %2F 與 %5C（不分大小寫）；查詢沒有 ;。
    7. 路徑與查詢的每一段都能還原成合法的 UTF-8（查詢的 + 先變空格）。
    8. 是三種單篇文章的寫法之一（見 _read_article），部落格 ID 與文章編號的格式正確。
       其他查詢參數與片段不影響結果。

    正規網址是 https://blog.naver.com/<部落格 ID>/<文章編號>：部落格 ID 以 UTF-8 編碼，
    除了 ASCII 字母、數字、- 與 _ 以外的每個位元組都寫成 % 加兩位大寫十六進位；文章編號原樣保留（前導零不去掉）。

    Args:
        value (object): 要檢查的值，可以是任何型別

    Returns:
        str | None: 合格時是正規網址；不合格時是 None
    """
    # 1. 不是字串（例如數字、None、清單、bytes）一律不合格
    if not isinstance(value, str):
        return None
    # 2. 去掉前後空白後的網址：只去掉 White_Space 字元，U+001F 這類控制字元不會被去掉，留給第 4 步擋下
    text = value.strip(_WHITE_SPACE_CHARACTERS)
    if not _fits_byte_limit(text):
        return None
    # 3. 一定要以 https:// 開頭
    if _lowercase_ascii_letters(text[: len(_REQUIRED_PREFIX)]) != _REQUIRED_PREFIX:
        return None
    # 4. 反斜線、控制字元與壞掉的百分號跳脫，要在切開網址之前整串檢查
    if _FORBIDDEN_CHARACTERS.search(text) is not None or _MALFORMED_PERCENT_ESCAPE.search(text) is not None:
        return None
    # 切開後的主機、路徑與查詢
    parts = _split_url(text)
    # 5. 主機必須剛好是允許的兩個主機之一
    if _lowercase_ascii_letters(parts.host) not in _ALLOWED_HOSTS:
        return None
    # 6. 路徑不能帶編碼過的斜線或反斜線，查詢不能有分號
    lowercase_path = _lowercase_ascii_letters(parts.path)
    if "%2f" in lowercase_path or "%5c" in lowercase_path or ";" in parts.query:
        return None
    # 7. 還原後的路徑（+ 維持原樣）與查詢參數（+ 變空格）；任何一段不是合法的 UTF-8 就不合格
    decoded_path = _decode_percent_escapes(parts.path, plus_is_space=False)
    parameters = _read_query_parameters(parts.query)
    if decoded_path is None or parameters is None:
        return None
    # 8. 取出部落格 ID 與文章編號，再檢查各自的格式
    article = _read_article(decoded_path, parameters)
    if article is None:
        return None
    # 部落格 ID 與文章編號
    blog_id, log_number = article
    if not _is_valid_blog_id(blog_id) or not _is_valid_log_number(log_number):
        return None
    # 部落格 ID 的百分號寫法：以 UTF-8 編碼後，除了 ASCII 字母、數字、- 與 _ 以外的每個位元組都寫成 % 加兩位大寫十六進位。
    # 部落格 ID 只含字母、數字、_ 與 -（沒有 . 與 ~），所以 quote 不跳脫的字元就是這四種 ASCII 字元
    escaped_blog_id = quote(blog_id, safe="")
    return f"{_NORMALIZED_URL_PREFIX}{escaped_blog_id}/{log_number}"
