"""打包圖片的下載：圖片主機清單、網址與逐跳轉址驗證，以及併發下載（所有任務共用同一套規則）

每張圖片在 ZIP 內的檔名交給 packager.filenames 決定；這個模組不碰任務與儲存。
"""

import asyncio
import os
import re
from collections.abc import Collection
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


def get_image_hosts(config_value: str | Collection[str] | None = None) -> frozenset[str]:
    """讀取並驗證所有任務可使用的圖片主機清單

    config_value 是 None 時讀取環境變數 IMAGE_HOSTS（逗號分隔）；環境變數缺少或不合法一律拋出 ValueError，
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
            raise ValueError("IMAGE_HOSTS 設定格式錯誤。")
        host = entry.strip().lower()
        if (
            not host
            or not re.fullmatch(r"[a-z0-9.-]+", host)
            or host.endswith(".")
            or host not in _ALLOWED_IMAGE_HOSTS
            or host in hosts
        ):
            raise ValueError("IMAGE_HOSTS 必須只列出核准的 HTTPS 圖片主機。")
        hosts.add(host)

    if not hosts:
        raise ValueError("IMAGE_HOSTS 未設定或沒有有效的圖片主機。")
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
    tmp_dir: str,
    image_hosts: str | Collection[str] | None = None,
    client_factory=None,
    album_positions: list[int] | None = None,
    log_fields: dict | None = None,
) -> list[tuple[str, str]]:
    """以 httpx AsyncClient 併發下載圖片至暫存目錄

    Args:
        image_urls (list[str]): 圖片 URL 列表
        tmp_dir (str): 暫存目錄路徑
        image_hosts: 核准的圖片主機；None 表示讀取環境變數 IMAGE_HOSTS，缺少或不合法時拋出 ValueError，
            不會退回成「不檢查」。所有任務都要檢查，且主機清單的錯誤會在建立用戶端與發出任何請求之前拋出
        client_factory: 建立 HTTP 用戶端的函式，測試時用來換成替身
        album_positions (list[int] | None): 與 image_urls 一一對應、從 1 起算的相簿位置，
            所有任務都用它替無法使用原始檔名的照片命名；None 表示位置是 1 到 N
        log_fields (dict | None): 被擋的圖片網址或轉址目的地寫成 image_host_blocked 紀錄時，
            要一併帶上的欄位（例如 package_id、job_id、parser）；None 表示不帶額外欄位

    Returns:
        成功下載的 (檔名, 檔案路徑) 列表
    """
    import httpx

    downloaded = []
    max_concurrency = 8
    # 先取得並驗證主機清單：設定錯誤時在建立用戶端與發出任何請求之前就失敗
    allowed_hosts = get_image_hosts(image_hosts)
    # 所有任務的 ZIP 內檔名都由同一套規則產生，順序與 image_urls 一一對應
    names = filenames.unique_zip_filenames(image_urls, album_positions)
    client_constructor = client_factory or httpx.AsyncClient

    # 一律不自動跟隨轉址：每一跳都由 _request_image 逐跳檢查目的地
    async with client_constructor(timeout=30.0, follow_redirects=False) as client:
        for batch_start in range(0, len(image_urls), max_concurrency):
            batch = image_urls[batch_start : batch_start + max_concurrency]
            tasks = []
            for i, url in enumerate(batch):
                idx = batch_start + i
                filename = names[idx]
                filepath = os.path.join(tmp_dir, filename)
                tasks.append(_download_one(client, url, filepath, filename, allowed_hosts))
            results = await asyncio.gather(*tasks, return_exceptions=True)
            for result in results:
                if isinstance(result, tuple):
                    downloaded.append(result)
                else:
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
    return downloaded


async def _download_one(
    client, url: str, filepath: str, filename: str, allowed_hosts: Collection[str]
) -> tuple[str, str]:
    """下載單張圖片，網址與每一次轉址的目的地都要通過主機檢查

    Args:
        client: httpx.AsyncClient 實例
        url (str): 圖片 URL
        filepath (str): 本地儲存路徑
        filename (str): 檔名
        allowed_hosts (Collection[str]): 核准的圖片主機

    Returns:
        (檔名, 檔案路徑) tuple

    Raises:
        Exception: 下載失敗時拋出
    """
    resp = await _request_image(client, url, allowed_hosts)
    resp.raise_for_status()
    with open(filepath, "wb") as f:
        f.write(resp.content)
    return filename, filepath
