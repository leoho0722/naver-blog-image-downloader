"""打包圖片的下載：圖片主機清單、網址與逐跳轉址驗證，以及併發下載（所有任務共用同一套規則）

每張圖片在 ZIP 內的檔名交給 packager.filenames 決定；這個模組不碰任務與儲存。
"""

import asyncio
import os
import re
from collections.abc import Callable, Collection
from urllib.parse import urljoin, urlsplit, urlunsplit

import helper
from packager import filenames

# 所有任務允許下載圖片的主機（核准清單的上限，環境設定只能從中挑選）
_ALLOWED_IMAGE_HOSTS = frozenset({"postfiles.pstatic.net", "mblogthumb-phinf.pstatic.net", "blogfiles.pstatic.net"})
# 代表「重新導向」的 HTTP 狀態碼，下載圖片時遇到要逐跳驗證目的地
_IMAGE_REDIRECT_STATUSES = frozenset({301, 302, 303, 307, 308})
# 一張圖片最多跟隨幾次重新導向，超過就視為失敗
IMAGE_MAX_REDIRECTS = 4


class BlockedImageHostError(ValueError):
    """圖片網址（或重新導向的目的地）解析得出來，但沒有通過 HTTPS 與核准主機的檢查

    只記下 stage、scheme 與 host，刻意不保存完整網址，避免把帳密、路徑與查詢字串寫進紀錄。
    網址本身格式錯誤（無法解析）時不會拋出這個例外，而是一般的 ValueError。
    """

    def __init__(self, stage: str, scheme: str, host: str):
        """記下被擋網址的階段、協定與主機

        Args:
            stage (str): 在哪個階段被擋：url 是照片原本的網址，redirect 是重新導向的目的地
            scheme (str): 網址的協定（小寫），沒有協定時是空字串
            host (str): 網址的主機（小寫），沒有主機時是空字串
        """
        super().__init__("圖片網址未使用核准的 HTTPS 主機。")
        # 在哪個階段被擋：url 是照片原本的網址，redirect 是重新導向的目的地
        self.stage = stage
        # 被擋網址的協定（小寫），沒有協定時是空字串
        self.scheme = scheme
        # 被擋網址的主機（小寫），沒有主機時是空字串
        self.host = host


class ImageHostsConfigurationError(ValueError):
    """環境變數 IMAGE_HOSTS 的設定無法使用：格式錯誤、列出未核准的主機，或沒有任何有效的主機

    它是 ValueError 的子類別，既有以 ValueError 判斷的程式不受影響。打包失敗時，錯誤代碼靠這個類別辨認
    這一類的設定錯誤（見 packager.error_codes）。
    """


def get_image_hosts(config_value: str | Collection[str] | None = None) -> frozenset[str]:
    """讀取並驗證所有任務可使用的圖片主機清單

    config_value 是 None 時讀取環境變數 IMAGE_HOSTS（逗號分隔）；環境變數缺少或不合法一律拋出 ImageHostsConfigurationError（ValueError 的子類別），
    不會退回成「不檢查」。清單只能從核准的三個主機中挑選，不能新增主機。
    """
    configured_hosts = os.environ.get("IMAGE_HOSTS") if config_value is None else config_value
    if isinstance(configured_hosts, str):
        entries = configured_hosts.split(",")
    elif isinstance(configured_hosts, Collection):
        entries = configured_hosts
    else:
        entries = ()

    hosts = set()
    for entry in entries:
        if not isinstance(entry, str):
            raise ImageHostsConfigurationError("IMAGE_HOSTS 設定格式錯誤。")
        host = entry.strip().lower()
        if (
            not host
            or not re.fullmatch(r"[a-z0-9.-]+", host)
            or host.endswith(".")
            or host not in _ALLOWED_IMAGE_HOSTS
            or host in hosts
        ):
            raise ImageHostsConfigurationError("IMAGE_HOSTS 必須只列出核准的 HTTPS 圖片主機。")
        hosts.add(host)

    if not hosts:
        raise ImageHostsConfigurationError("IMAGE_HOSTS 未設定或沒有有效的圖片主機。")
    return frozenset(hosts)


def _validate_image_url(image_url: str, allowed_hosts: Collection[str], stage: str) -> str:
    """在發出請求前驗證圖片網址的 HTTPS、主機與連接埠

    Args:
        image_url (str): 要驗證的圖片網址
        allowed_hosts (Collection[str]): 核准的圖片主機
        stage (str): 這個網址的來源階段，url 是照片原本的網址，redirect 是重新導向的目的地

    Raises:
        ValueError: 網址本身格式錯誤（不是字串、空字串、前後有空白、含控制字元或無法解析）
        BlockedImageHostError: 網址解析得出來，但不是 HTTPS、沒有主機、主機不在清單、帶帳密或連接埠等
    """
    if (
        not isinstance(image_url, str)
        or not image_url
        or image_url != image_url.strip()
        or any(ord(char) < 32 or ord(char) == 127 for char in image_url)
    ):
        raise ValueError("圖片網址格式錯誤。")

    try:
        parsed = urlsplit(image_url)
        port = parsed.port
    except ValueError as error:
        raise ValueError("圖片網址格式錯誤。") from error

    hostname = parsed.hostname
    if (
        parsed.scheme.lower() != "https"
        or not hostname
        or parsed.username is not None
        or parsed.password is not None
        or port is not None
        or parsed.netloc.lower() != hostname.lower()
        or hostname.endswith(".")
        or hostname.lower() not in allowed_hosts
    ):
        raise BlockedImageHostError(stage, parsed.scheme.lower(), (hostname or "").lower())

    return urlunsplit((parsed.scheme, parsed.netloc, parsed.path, parsed.query, ""))


async def _request_image(client, image_url: str, allowed_hosts: Collection[str]):
    """逐跳查核圖片重新導向，且只回傳核准目的地的回應"""
    current_url = _validate_image_url(image_url, allowed_hosts, "url")
    redirects_followed = 0

    while True:
        response = await client.get(current_url, follow_redirects=False)
        if response.status_code not in _IMAGE_REDIRECT_STATUSES:
            return response

        location = response.headers.get("location")
        await response.aclose()
        if not location or any(ord(char) < 32 or ord(char) == 127 for char in location):
            raise ValueError("圖片重新導向網址無效。")
        if redirects_followed >= IMAGE_MAX_REDIRECTS:
            raise ValueError("圖片重新導向次數超過限制。")

        current_url = _validate_image_url(urljoin(current_url, location), allowed_hosts, "redirect")
        redirects_followed += 1


async def download_images(
    image_urls: list[str],
    write_image: Callable[[str, bytes], None],
    image_hosts: str | Collection[str] | None = None,
    client_factory=None,
    album_positions: list[int] | None = None,
    log_fields: dict | None = None,
) -> list[str]:
    """以 httpx AsyncClient 併發下載圖片，每一批下載完就依相簿順序交給 write_image 寫出

    圖片只留在記憶體裡，不會寫成獨立的檔案。每批最多 8 張同時下載；一批全部結束後，依相簿順序
    對成功下載的照片各呼叫一次 write_image，呼叫完就不再持有這一批的內容（交給 _download_batch，
    它回傳之後這一批的圖片內容就沒有任何參照了），才開始下一批，所以記憶體裡同時最多只有一批的內容。
    下載失敗的照片不會呼叫 write_image。

    write_image 拋出的例外不會被吞掉，也不會被當成那張照片下載失敗，而是直接往外拋，整個下載隨之中止
    （例如寫入 ZIP 時空間不足）。

    Args:
        image_urls (list[str]): 圖片 URL 列表
        write_image (Callable[[str, bytes], None]): 寫出一張圖片的函式，第一個參數是 ZIP 內的檔名，
            第二個參數是圖片的內容；每批下載結束後依相簿順序、對成功的照片各呼叫一次
        image_hosts: 核准的圖片主機；None 表示讀取環境變數 IMAGE_HOSTS，缺少或不合法時拋出 ImageHostsConfigurationError（ValueError 的子類別），
            不會退回成「不檢查」。所有任務都要檢查，且主機清單的錯誤會在建立用戶端與發出任何請求之前拋出
        client_factory: 建立 HTTP 用戶端的函式，測試時用來換成替身
        album_positions (list[int] | None): 與 image_urls 一一對應、從 1 起算的相簿位置，
            所有任務都用它替無法使用原始檔名的照片命名；None 表示位置是 1 到 N
        log_fields (dict | None): 被擋的圖片網址或轉址目的地寫成 image_host_blocked 紀錄時，
            要一併帶上的欄位（例如 package_id、job_id、parser）；None 表示不帶額外欄位

    Returns:
        已經交給 write_image 寫出的檔名列表，依相簿順序排列，不含下載失敗的照片
    """
    import httpx

    # 已經交給 write_image 寫出的檔名，依相簿順序累積
    written_filenames: list[str] = []
    # 同一批最多同時下載幾張圖片
    max_concurrency = 8
    # 先取得並驗證主機清單：設定錯誤時在建立用戶端與發出任何請求之前就失敗
    allowed_hosts = get_image_hosts(image_hosts)
    # 所有任務的 ZIP 內檔名都由同一套規則產生，順序與 image_urls 一一對應
    names = filenames.unique_zip_filenames(image_urls, album_positions)
    client_constructor = client_factory or httpx.AsyncClient

    # 一律不自動跟隨轉址：每一跳都由 _request_image 逐跳檢查目的地
    async with client_constructor(timeout=30.0, follow_redirects=False) as client:
        for batch_start in range(0, len(image_urls), max_concurrency):
            batch_end = batch_start + max_concurrency
            written_filenames.extend(
                await _download_batch(
                    client,
                    image_urls[batch_start:batch_end],
                    names[batch_start:batch_end],
                    allowed_hosts,
                    write_image,
                    log_fields,
                )
            )
    return written_filenames


async def _download_batch(
    client,
    batch_urls: list[str],
    batch_names: list[str],
    allowed_hosts: Collection[str],
    write_image: Callable[[str, bytes], None],
    log_fields: dict | None,
) -> list[str]:
    """同時下載一批圖片，全部結束後依相簿順序把成功的照片交給 write_image，再釋放這一批的內容

    這一批的圖片內容只存在這個函式的區域變數裡；函式回傳（或因 write_image 的例外而結束）之後
    就沒有任何地方還握著它們，呼叫端開始下一批時，記憶體裡不會同時有兩批的內容。

    Args:
        client: httpx.AsyncClient 實例
        batch_urls (list[str]): 這一批的圖片 URL，數量不超過同時下載的上限
        batch_names (list[str]): 與 batch_urls 一一對應的 ZIP 內檔名
        allowed_hosts (Collection[str]): 核准的圖片主機
        write_image (Callable[[str, bytes], None]): 寫出一張圖片的函式，write_image 拋出的例外直接往外拋
        log_fields (dict | None): 被擋的圖片網址寫成 image_host_blocked 紀錄時，要一併帶上的欄位

    Returns:
        這一批已經交給 write_image 寫出的檔名，依相簿順序排列
    """
    results = await asyncio.gather(
        *(_download_one(client, url, allowed_hosts) for url in batch_urls),
        return_exceptions=True,
    )
    # 這一批已經交給 write_image 寫出的檔名
    written_filenames: list[str] = []
    for filename, result in zip(batch_names, results, strict=True):
        if isinstance(result, bytes):
            # 寫入失敗不在 gather 的 return_exceptions 範圍內，例外直接往外拋，不會被算成下載失敗
            write_image(filename, result)
            written_filenames.append(filename)
            continue
        if isinstance(result, BlockedImageHostError):
            # 網址或轉址目的地被核准主機檢查擋下：寫一筆 JSON 紀錄，只帶階段、協定與主機，
            # 不含網址的帳密、路徑與查詢字串；這張照片仍然算下載失敗
            helper.log_event(
                {
                    "event": "image_host_blocked",
                    **(log_fields or {}),
                    "stage": result.stage,
                    "scheme": result.scheme,
                    "host": result.host,
                }
            )
        helper.debug_print(f"下載失敗: {result}")
    return written_filenames


async def _download_one(client, url: str, allowed_hosts: Collection[str]) -> bytes:
    """下載單張圖片，網址與每一次轉址的目的地都要通過主機檢查

    Args:
        client: httpx.AsyncClient 實例
        url (str): 圖片 URL
        allowed_hosts (Collection[str]): 核准的圖片主機

    Returns:
        bytes: 圖片的內容，只留在記憶體裡，不寫檔

    Raises:
        Exception: 下載失敗時拋出
    """
    resp = await _request_image(client, url, allowed_hosts)
    resp.raise_for_status()
    return resp.content
