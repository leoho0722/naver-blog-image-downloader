"""打包圖片的下載：AI 圖片主機清單、網址與逐跳轉址驗證，以及併發下載

每張圖片在 ZIP 內的檔名交給 packager.filenames 決定；這個模組不碰任務與儲存。
"""

import asyncio
import os
import re
from collections.abc import Collection
from urllib.parse import urljoin, urlsplit, urlunsplit

import helper
from packager import filenames

# AI 任務允許下載圖片的主機（核准清單的上限，環境設定只能從中挑選）
_AI_ALLOWED_IMAGE_HOSTS = frozenset({"postfiles.pstatic.net", "mblogthumb-phinf.pstatic.net"})
# 代表「重新導向」的 HTTP 狀態碼，AI 任務遇到時要逐跳驗證目的地
_AI_IMAGE_REDIRECT_STATUSES = frozenset({301, 302, 303, 307, 308})
# AI 圖片最多跟隨幾次重新導向，超過就視為失敗
AI_IMAGE_MAX_REDIRECTS = 4


def get_ai_image_hosts(config_value: str | Collection[str] | None = None) -> frozenset[str]:
    """讀取並驗證 AI 任務可使用的圖片主機清單"""
    configured_hosts = os.environ.get("AI_IMAGE_HOSTS") if config_value is None else config_value
    if isinstance(configured_hosts, str):
        entries = configured_hosts.split(",")
    elif isinstance(configured_hosts, Collection):
        entries = configured_hosts
    else:
        entries = ()

    hosts = set()
    for entry in entries:
        if not isinstance(entry, str):
            raise ValueError("AI_IMAGE_HOSTS 設定格式錯誤。")
        host = entry.strip().lower()
        if (
            not host
            or not re.fullmatch(r"[a-z0-9.-]+", host)
            or host.endswith(".")
            or host not in _AI_ALLOWED_IMAGE_HOSTS
            or host in hosts
        ):
            raise ValueError("AI_IMAGE_HOSTS 必須只列出核准的 HTTPS 圖片主機。")
        hosts.add(host)

    if not hosts:
        raise ValueError("AI_IMAGE_HOSTS 未設定或沒有有效的圖片主機。")
    return frozenset(hosts)


def _validate_ai_image_url(image_url: str, allowed_hosts: Collection[str]) -> str:
    """在發出請求前驗證 AI 圖片網址的 HTTPS、主機與連接埠"""
    if (
        not isinstance(image_url, str)
        or not image_url
        or image_url != image_url.strip()
        or any(ord(char) < 32 or ord(char) == 127 for char in image_url)
    ):
        raise ValueError("AI 圖片網址格式錯誤。")

    try:
        parsed = urlsplit(image_url)
        port = parsed.port
    except ValueError as error:
        raise ValueError("AI 圖片網址格式錯誤。") from error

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
        raise ValueError("AI 圖片網址未使用核准的 HTTPS 主機。")

    return urlunsplit((parsed.scheme, parsed.netloc, parsed.path, parsed.query, ""))


async def _request_ai_image(client, image_url: str, allowed_hosts: Collection[str]):
    """逐跳查核 AI 圖片重新導向，且只回傳核准目的地的回應"""
    current_url = _validate_ai_image_url(image_url, allowed_hosts)
    redirects_followed = 0

    while True:
        response = await client.get(current_url, follow_redirects=False)
        if response.status_code not in _AI_IMAGE_REDIRECT_STATUSES:
            return response

        location = response.headers.get("location")
        await response.aclose()
        if not location or any(ord(char) < 32 or ord(char) == 127 for char in location):
            raise ValueError("AI 圖片重新導向網址無效。")
        if redirects_followed >= AI_IMAGE_MAX_REDIRECTS:
            raise ValueError("AI 圖片重新導向次數超過限制。")

        current_url = _validate_ai_image_url(urljoin(current_url, location), allowed_hosts)
        redirects_followed += 1


async def download_images(
    image_urls: list[str],
    tmp_dir: str,
    ai_image_hosts: str | Collection[str] | None = None,
    client_factory=None,
    album_positions: list[int] | None = None,
) -> list[tuple[str, str]]:
    """以 httpx AsyncClient 併發下載圖片至暫存目錄

    Args:
        image_urls (list[str]): 圖片 URL 列表
        tmp_dir (str): 暫存目錄路徑
        ai_image_hosts: AI 任務核准的圖片主機；None 表示舊任務，不做主機檢查
        client_factory: 建立 HTTP 用戶端的函式，測試時用來換成替身
        album_positions (list[int] | None): 與 image_urls 一一對應、從 1 起算的相簿位置，
            只供 AI 任務替無法使用原始檔名的照片命名；None 表示位置是 1 到 N

    Returns:
        成功下載的 (檔名, 檔案路徑) 列表
    """
    import httpx

    downloaded = []
    max_concurrency = 8
    allowed_ai_hosts = None if ai_image_hosts is None else get_ai_image_hosts(ai_image_hosts)
    ai_filenames = (
        filenames.unique_ai_zip_filenames(image_urls, album_positions) if allowed_ai_hosts is not None else None
    )
    client_constructor = client_factory or httpx.AsyncClient

    async with client_constructor(timeout=30.0, follow_redirects=allowed_ai_hosts is None) as client:
        for batch_start in range(0, len(image_urls), max_concurrency):
            batch = image_urls[batch_start : batch_start + max_concurrency]
            tasks = []
            for i, url in enumerate(batch):
                idx = batch_start + i
                if ai_filenames is not None:
                    filename = ai_filenames[idx]
                else:
                    filename = filenames.regular_zip_filename(url, idx + 1)
                filepath = os.path.join(tmp_dir, filename)
                tasks.append(_download_one(client, url, filepath, filename, allowed_ai_hosts))
            results = await asyncio.gather(*tasks, return_exceptions=True)
            for result in results:
                if isinstance(result, tuple):
                    downloaded.append(result)
                else:
                    helper.debug_print(f"下載失敗: {result}")
    return downloaded


async def _download_one(client, url: str, filepath: str, filename: str, ai_image_hosts=None) -> tuple[str, str]:
    """下載單張圖片

    Args:
        client: httpx.AsyncClient 實例
        url (str): 圖片 URL
        filepath (str): 本地儲存路徑
        filename (str): 檔名

    Returns:
        (檔名, 檔案路徑) tuple

    Raises:
        Exception: 下載失敗時拋出
    """
    if ai_image_hosts is None:
        resp = await client.get(url)
    else:
        resp = await _request_ai_image(client, url, ai_image_hosts)
    resp.raise_for_status()
    with open(filepath, "wb") as f:
        f.write(resp.content)
    return filename, filepath
