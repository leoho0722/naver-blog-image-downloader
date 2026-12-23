"""打包 ZIP 的寫出：把下載好的圖片內容一張一張寫進同一個 ZIP 檔，不壓縮"""

import os
import stat
import time
import zipfile

import helper

# 項目的檔案類型與權限（一般檔案、rw-r--r--）：以前圖片先存成一般檔案再打包，項目記下的就是這個值，維持不變
_ENTRY_FILE_MODE = stat.S_IFREG | 0o644
# ZIP 項目的 external_attr 把 Unix 權限放在高 16 位元，權限要左移這麼多位元才放得進去
_UNIX_MODE_SHIFT = 16


class StoredZipWriter:
    """以 ZIP_STORED（不壓縮）寫出 ZIP 檔的寫入物件，可以用 with 自動關閉

    Naver 的照片多半已經是壓縮過的 JPEG，再壓縮幾乎不會變小，只會多花運算時間，所以每個項目都原樣存入。
    建立物件時就會在 zip_path 開出一個空的 ZIP 檔；用 add 逐張寫入，關閉之後才能讀 size。
    ZIP 檔的大小由這個類別自己量測，呼叫端不需要另外去量檔案。
    """

    def __init__(self, zip_path: str):
        """在 zip_path 開出一個新的 ZIP 檔，準備寫入

        Args:
            zip_path (str): 要寫出的 ZIP 檔路徑；檔案已存在時會被覆蓋
        """
        # 要寫出的 ZIP 檔路徑，關閉之後用它量測 ZIP 檔的大小
        self._zip_path = zip_path
        # 底層的 ZIP 檔案物件；一律以 ZIP_STORED 開啟，所以每個項目都不壓縮
        self._zip_file = zipfile.ZipFile(zip_path, "w", zipfile.ZIP_STORED)
        # 是否已經關閉；關閉之後不能再寫入
        self._is_closed = False
        # 關閉之後 ZIP 檔的大小（位元組）；還沒成功關閉時是 None
        self._size: int | None = None

    def __enter__(self) -> "StoredZipWriter":
        """進入 with 區塊，回傳自己"""
        return self

    def __exit__(self, exc_type, exc_value, traceback) -> None:
        """離開 with 區塊時關閉 ZIP 檔；區塊內拋出的例外不會被吞掉，也不會被關閉時的錯誤取代

        區塊內沒有例外時，關閉失敗代表 ZIP 不完整，錯誤照常往外拋。
        區塊內已經有例外時，那個例外才是失敗的原因，關閉又失敗就只把例外的類別名稱記進 log。

        Args:
            exc_type: 區塊內拋出的例外類別，沒有例外時是 None
            exc_value: 區塊內拋出的例外，沒有例外時是 None
            traceback: 例外發生的位置，沒有例外時是 None
        """
        if exc_type is None:
            self.close()
            return
        try:
            self.close()
        except Exception as error:
            helper.debug_print(f"寫入 ZIP 失敗之後，關閉 ZIP 也失敗（{type(error).__name__}），以先發生的錯誤為準")

    def add(self, filename: str, content: bytes) -> None:
        """把一張圖片的內容寫成 ZIP 內的一個項目

        項目依呼叫的順序排列。已經關閉之後再呼叫會拋出 ValueError，寫入失敗（例如空間不足）時
        拋出底層的例外（例如 OSError），不會被吞掉。

        Args:
            filename (str): 項目在 ZIP 內的檔名
            content (bytes): 圖片的內容
        """
        # 自己建立項目資訊，不讓 writestr 代勞，這樣項目的中繼資料才和以前把圖片存成檔案再打包時一致
        entry = zipfile.ZipInfo(
            filename,
            # 項目時間是寫入當下的本地時間，和以前先存成檔案再打包時取檔案修改時間的結果相同
            date_time=time.localtime()[:6],
        )
        # 不壓縮：每個項目都原樣存入
        entry.compress_type = zipfile.ZIP_STORED
        # 讓項目記下的檔案類型與權限和以前相同；不設的話，解壓後的權限會是 0
        entry.external_attr = _ENTRY_FILE_MODE << _UNIX_MODE_SHIFT
        self._zip_file.writestr(entry, content)

    def close(self) -> None:
        """關閉 ZIP 檔（寫入檔案結尾的目錄資訊）並量測它的大小；重複呼叫不會有任何作用

        關閉時寫入失敗（例如空間不足）會拋出底層的例外，這時 size 仍然讀不到。
        """
        if self._is_closed:
            return
        self._is_closed = True
        self._zip_file.close()
        self._size = os.path.getsize(self._zip_path)

    @property
    def size(self) -> int:
        """關閉之後 ZIP 檔的大小（位元組）

        Raises:
            RuntimeError: 還沒關閉，或關閉時失敗了，這時 ZIP 檔不完整，大小沒有意義
        """
        if self._size is None:
            raise RuntimeError("ZIP 檔還沒有成功關閉，無法取得大小。")
        return self._size
