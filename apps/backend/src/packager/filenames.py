"""打包 ZIP 內的檔名規則：一般任務一套、AI 任務一套，是 ZIP 內檔名的唯一出處

這個模組只做單純的字串計算，不讀寫任何資料。
"""

import os
import re
from urllib.parse import unquote, urlsplit

# AI 任務的 ZIP 內檔名長度上限（UTF-8 位元組數），對應檔案系統單一檔名的長度限制
AI_MAX_FILENAME_BYTES = 255


def _replace_unsafe_filename_chars(name: str) -> str:
    """保留 Unicode 字母、數字與 _ . -，其他字元一律換成 _"""
    return "".join(char if char.isalpha() or char.isdecimal() or char in "_.-" else "_" for char in name)


def unique_ai_zip_filenames(image_urls: list[str], album_positions: list[int] | None = None) -> list[str]:
    """為 AI 圖片產生安全、大小寫不重複且避開暫存 ZIP 的檔名

    檔名保留網址中的 Unicode 字母與數字（例如韓文），長度以 UTF-8 位元組計算。
    無法使用原始檔名的照片會改叫 photo_<相簿位置>.jpg，編號是照片在相簿中的位置，
    不是它在這次打包範圍裡的順序。

    Args:
        image_urls (list[str]): 這次要打包的圖片網址（已依選取範圍篩選）
        album_positions (list[int] | None): 與 image_urls 一一對應、從 1 起算的相簿位置；
            None 表示打包全部，位置就是 1 到 N

    Returns:
        與 image_urls 同順序的檔名列表

    Raises:
        ValueError: album_positions 的數量與 image_urls 不一致時拋出
    """
    if album_positions is None:
        album_positions = list(range(1, len(image_urls) + 1))
    elif len(album_positions) != len(image_urls):
        raise ValueError("相簿位置的數量必須與圖片網址一致。")

    used_names = {"images.zip"}
    filenames = []

    for album_position, image_url in zip(album_positions, image_urls, strict=True):
        if not isinstance(image_url, str):
            decoded_name = ""
        else:
            try:
                encoded_name = urlsplit(image_url).path.rsplit("/", 1)[-1]
                # 以嚴格模式解碼：不是合法 UTF-8 的檔名會拋出 ValueError，改用 photo_<相簿位置>.jpg
                decoded_name = unquote(encoded_name, errors="strict")
            except ValueError:
                decoded_name = ""

        if (
            not decoded_name.strip()
            or decoded_name in {".", ".."}
            or "/" in decoded_name
            or "\\" in decoded_name
            or any(ord(char) < 32 or ord(char) == 127 for char in decoded_name)
        ):
            decoded_name = f"photo_{album_position}.jpg"

        safe_name = _replace_unsafe_filename_chars(decoded_name).lstrip(".")
        stem, extension = os.path.splitext(safe_name)
        stem = stem.strip("._-")
        if not stem:
            stem = f"photo_{album_position}"
        if not extension or not re.fullmatch(r"\.[A-Za-z0-9]{1,12}", extension):
            extension = ".jpg"

        suffix_text = ""
        filename = _compose_ai_filename(stem, suffix_text, extension)
        suffix = 2
        while filename.casefold() in used_names:
            suffix_text = f"_{suffix}"
            filename = _compose_ai_filename(stem, suffix_text, extension)
            suffix += 1
        used_names.add(filename.casefold())
        filenames.append(filename)

    return filenames


def _compose_ai_filename(stem: str, suffix: str, extension: str) -> str:
    """依 UTF-8 位元組截短安全檔名，並為副檔名與重名後綴保留容量

    整個檔名（含後綴與副檔名）不超過 255 位元組；截短時不會切開多位元組字元。
    """
    available_stem_bytes = AI_MAX_FILENAME_BYTES - len(suffix.encode("utf-8")) - len(extension.encode("utf-8"))
    if available_stem_bytes < 1:
        raise ValueError("AI 圖片檔名無法符合檔案系統限制。")
    # 先照位元組切，再丟掉尾端被切開、不完整的字元
    truncated_stem = stem.encode("utf-8")[:available_stem_bytes].decode("utf-8", errors="ignore")
    if not truncated_stem:
        raise ValueError("AI 圖片檔名無法符合檔案系統限制。")
    return f"{truncated_stem}{suffix}{extension}"


def regular_zip_filename(url: str, position: int) -> str:
    """一般任務的 ZIP 內檔名規則

    取網址路徑最後一段當檔名；找不到可用的檔名時，改用「位置 + 副檔名」命名。
    重名時不另外加後綴（照現況）。

    Args:
        url (str): 圖片網址
        position (int): 這張圖片在這次選取範圍內、從 1 起算的位置

    Returns:
        str: ZIP 內的檔名
    """
    # 從 URL path 提取原始檔名（去掉 query string，解碼 percent-encoding）
    url_path = url.split("?")[0]
    original_name = unquote(url_path.rsplit("/", 1)[-1])
    if not original_name or "." not in original_name:
        ext = re.search(r"\.(jpg|jpeg|png|gif)", url, re.IGNORECASE)
        original_name = f"{position}{ext.group(0) if ext else '.jpg'}"
    return original_name
