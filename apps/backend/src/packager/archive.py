"""打包 ZIP 的寫出：把已下載的圖片檔案壓縮成一個 ZIP 檔"""

import os
import zipfile


def write_zip(zip_path: str, files: list[tuple[str, str]]) -> int:
    """把已下載的圖片寫成一個 ZIP 檔

    Args:
        zip_path (str): 要寫出的 ZIP 檔路徑
        files (list[tuple[str, str]]): (ZIP 內的檔名, 圖片檔案路徑) 列表，依列表順序寫入

    Returns:
        int: 寫完後 ZIP 檔的大小（位元組）
    """
    with zipfile.ZipFile(zip_path, "w", zipfile.ZIP_DEFLATED) as zf:
        for filename, filepath in files:
            zf.write(filepath, filename)

    return os.path.getsize(zip_path)
