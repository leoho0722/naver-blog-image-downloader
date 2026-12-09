"""打包選圖規則：驗證照片索引、計算打包快取鍵，以及依索引選出要打包的圖片

這個模組只做單純的計算，不讀寫任何資料、也不輸出 log；
有多少索引被略過，由呼叫端依回傳的 skipped_count 自行記錄。
"""

import hashlib
from dataclasses import dataclass


@dataclass(frozen=True)
class ImageSelection:
    """依索引選圖的結果"""

    # 要打包的圖片網址（已依索引篩選並維持索引的順序）
    image_urls: list[str]
    # 與 image_urls 一一對應、從 1 起算的相簿位置；打包全部時為 None，檔名函式會把位置視為 1 到 N
    album_positions: list[int] | None
    # 被略過的無效或超出範圍的索引數量；打包全部時為 0
    skipped_count: int


def cache_key(job_id: str, indices: list[int] | None) -> str:
    """計算打包快取鍵

    以 job_id 與排序後的 indices 組成字串，取 SHA-256 前 16 字元。
    indices 為 None 時使用 "all" 表示全部圖片。

    Args:
        job_id (str): 原始任務 ID
        indices (list[int] | None): 圖片索引列表

    Returns:
        str: 快取鍵（SHA-256 前 16 字元）
    """
    indices_part = "all" if indices is None else ",".join(str(i) for i in sorted(indices))
    raw = f"{job_id}:{indices_part}"
    return hashlib.sha256(raw.encode()).hexdigest()[:16]


def _is_package_index(value) -> bool:
    """判斷單一個照片索引是否為整數

    Python 的布林值（True / False）也算整數的一種，但照片索引不能是布林值，
    所以這裡特別排除，避免 True 被當成第 2 張照片。

    Args:
        value: 要檢查的值

    Returns:
        bool: 是整數且不是布林值時為 True
    """
    return isinstance(value, int) and not isinstance(value, bool)


def is_valid_indices(indices) -> bool:
    """判斷打包請求的 indices 是否合法

    indices 為 None 代表請求沒有帶這個欄位，意思是「打包全部照片」，一律合法。
    有帶時必須是陣列，且每個元素都是整數（不含布林值）。
    空陣列也算合法，後續會因為沒有可打包的照片而失敗。

    Args:
        indices: 請求中的 indices；None 代表沒有帶，也就是打包全部

    Returns:
        bool: 沒有帶，或格式正確時為 True
    """
    if indices is None:
        return True
    return isinstance(indices, list) and all(_is_package_index(i) for i in indices)


def select_images(image_urls: list[str], indices: list[int] | None) -> ImageSelection:
    """依索引從相簿的圖片網址中選出要打包的圖片

    indices 為 None 時打包全部，原樣回傳整份網址清單。

    Args:
        image_urls (list[str]): 相簿已發布的全部圖片網址
        indices (list[int] | None): 要打包的照片索引；None 代表打包全部

    Returns:
        ImageSelection: 要打包的網址、對應的相簿位置與被略過的索引數量
    """
    if indices is None:
        return ImageSelection(image_urls=image_urls, album_positions=None, skipped_count=0)

    total_count = len(image_urls)
    # 索引代表照片在已發布清單中的位置（從 0 起算），只保留落在 0 到 N-1 之間的整數索引（N 為相簿照片數）；
    # 負數、大於等於 N 或不是整數的索引一律視為超出範圍而略過，其餘照片照常打包
    selected_indices = [i for i in indices if _is_package_index(i) and 0 <= i < total_count]
    skipped_count = len(indices) - len(selected_indices)
    # 索引加 1 就是照片在相簿中實際的位置（從 1 起算），檔名缺漏時用它命名
    album_positions = [i + 1 for i in selected_indices]
    return ImageSelection(
        image_urls=[image_urls[i] for i in selected_indices],
        album_positions=album_positions,
        skipped_count=skipped_count,
    )
