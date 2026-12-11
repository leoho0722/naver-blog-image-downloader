"""打包 ZIP 內的檔名規則：所有任務共用同一套，是 ZIP 內檔名的唯一出處

這個模組只做單純的字串計算，不讀寫任何資料。
"""

import os
import re
from urllib.parse import unquote, urlsplit

# ZIP 內檔名的長度上限（UTF-8 位元組數），對應檔案系統單一檔名的長度限制；所有任務共用
MAX_FILENAME_BYTES = 255


def _replace_unsafe_filename_chars(name: str) -> str:
    """保留 Unicode 字母、數字與 _ . -，其他字元一律換成 _"""
    return "".join(char if char.isalpha() or char.isdecimal() or char in "_.-" else "_" for char in name)


def unique_zip_filenames(image_urls: list[str], album_positions: list[int] | None = None) -> list[str]:
    """為所有任務的照片產生安全、大小寫不重複且避開暫存 ZIP 的檔名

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
        filename = _compose_filename(stem, suffix_text, extension)
        suffix = 2
        while filename.casefold() in used_names:
            suffix_text = f"_{suffix}"
            filename = _compose_filename(stem, suffix_text, extension)
            suffix += 1
        used_names.add(filename.casefold())
        filenames.append(filename)

    return filenames


def _compose_filename(stem: str, suffix: str, extension: str) -> str:
    """依 UTF-8 位元組截短安全檔名，並為副檔名與重名後綴保留容量

    整個檔名（含後綴與副檔名）不超過 255 位元組；截短時不會切開多位元組字元。
    """
    available_stem_bytes = MAX_FILENAME_BYTES - len(suffix.encode("utf-8")) - len(extension.encode("utf-8"))
    if available_stem_bytes < 1:
        raise ValueError("照片檔名無法符合檔案系統限制。")
    # 先照位元組切，再丟掉尾端被切開、不完整的字元
    truncated_stem = stem.encode("utf-8")[:available_stem_bytes].decode("utf-8", errors="ignore")
    if not truncated_stem:
        raise ValueError("照片檔名無法符合檔案系統限制。")
    return f"{truncated_stem}{suffix}{extension}"
