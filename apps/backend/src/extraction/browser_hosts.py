"""擷取用的瀏覽器只准連到 Naver 的主機：核准網域的清單、由它產生的瀏覽器啟動參數與判斷函式，以及被擋下的導覽的紀錄

為什麼要限制：
文章頁面的內容由部落格作者控制，起始網址雖然檢查過，頁面仍可能用重新導向、程式或 iframe 把瀏覽器帶到別的網站，
甚至是 Lambda 執行環境裡的內部位址。所以除了 Naver 的網域，其他主機一律不准連。

為什麼用瀏覽器的啟動參數，不用 Playwright 的 page.route 或 context.route：
那兩個只會攔到每個請求的第一個網址，擋不住 HTTP 重新導向，也擋不住 WebSocket（在真實的 Chromium 實測過）。
需要兩個啟動參數，少一個就有漏洞：
- --host-resolver-rules 讓核准網域以外的主機名稱（含 IP 位址）一律解析失敗，瀏覽器在建立連線之前就停下。
- --force-webrtc-ip-handling-policy=disable_non_proxied_udp 不讓 WebRTC 直接送 UDP。WebRTC 對 IP 位址送封包時不經過
  名稱解析，前一個參數擋不到（實測頁面的程式能對任何 IP 位址送出封包）。
這個效果只有真實的 Chromium 才驗證得到，測試在 tests/test_extraction_in_chromium.py，升級 Playwright 之後要在新的映像裡跑一次。

核准網域是寫死的常數，不做成環境變數：它是安全邊界，要改就要經過審查與發版。
只匯入標準函式庫與 helper，不匯入 playwright，測試可以直接用表格驗證。
"""

from typing import Any
from urllib.parse import urlsplit

import helper

# 核准的網域，含它們的所有子網域：naver.com 是部落格的頁面與程式，pstatic.net 是 Naver 放圖片、樣式與字型的地方。
# 只寫在這裡一次：啟動參數與 is_approved_host 都由它產生，不會改了一邊忘了另一邊
APPROVED_DOMAINS = ("naver.com", "pstatic.net")

# 有導覽被擋下時，在標準輸出印出的那一行紀錄的事件名稱，CloudWatch Logs Insights 可以用 event 欄位篩選
_BLOCKED_NAVIGATION_EVENT = "extraction_navigation_blocked"

# 一行紀錄最多列出幾個被擋下的主機：頁面內容由部落格作者控制，不設上限等於讓外人決定日誌量
_MAX_RECORDED_HOSTS = 5


def _build_host_rules_argument(domains: tuple[str, ...]) -> str:
    """組出限制主機的 Chromium 啟動參數：所有主機都解析失敗，只排除核准網域與它們的子網域

    Args:
        domains (tuple[str, ...]): 核准的網域

    Returns:
        str: 完整的啟動參數，含開頭的 --host-resolver-rules=
    """
    exclusions = [f"EXCLUDE {pattern}" for domain in domains for pattern in (domain, f"*.{domain}")]
    return "--host-resolver-rules=" + ", ".join(["MAP * ~NOTFOUND", *exclusions])


# 啟動 Chromium 時要帶的參數，兩個都要帶，理由見模組說明；放在同一個常數，呼叫端不會只帶其中一個
LAUNCH_ARGUMENTS = (
    _build_host_rules_argument(APPROVED_DOMAINS),
    "--force-webrtc-ip-handling-policy=disable_non_proxied_udp",
)


def is_approved_host(host: str) -> bool:
    """判斷主機是不是核准網域或它的子網域，結果和瀏覽器對 --host-resolver-rules 的解讀相同

    不分大小寫，整個主機名稱要等於核准網域，或以「.」加核准網域結尾。只有一部分相同的名稱（evilnaver.com、
    naver.com.evil.test）、結尾帶句點的名稱、IP 位址與空字串都不算。

    Args:
        host (str): 主機名稱，不含協定、帳密與連接埠

    Returns:
        bool: 是核准的主機時為 True
    """
    lowered_host = host.lower()
    return any(lowered_host == domain or lowered_host.endswith(f".{domain}") for domain in APPROVED_DOMAINS)


class BlockedNavigationRecorder:
    """記下一次擷取裡，瀏覽器想載入哪些外部網站的文件而被擋下

    「導覽」是載入一份文件的請求（文章頁面、iframe 或另開的視窗）；圖片與程式這類子資源被擋下時不記，
    因為幾乎每篇文章都有。實際擋下連線的是 LAUNCH_ARGUMENTS，這裡只做記錄，記錄出錯不影響擷取。
    """

    def __init__(self):
        """建立還沒有任何導覽被擋下的狀態"""
        # 文章頁面的最上層框架；watch 之前是 None
        self._main_frame: Any = None
        # 被擋下的導覽的主機名稱，去除重複，依第一次出現的順序，最多 _MAX_RECORDED_HOSTS 個
        self._hosts: list[str] = []
        # 文章頁面最上層框架的導覽有沒有被擋下過：True 代表整個文章頁面曾經要離開 Naver
        self.main_frame_blocked = False

    def watch(self, context: Any, page: Any):
        """開始記錄：在開啟文章之前呼叫一次

        Args:
            context: 文章頁面所在的 Playwright 瀏覽器環境（BrowserContext），另開的視窗也包含在內
            page: 用來開啟文章的 Playwright 頁面（Page）
        """
        self._main_frame = page.main_frame
        context.on("requestfailed", self._record)

    def _record(self, request: Any):
        """處理一個失敗的請求；處理函式的例外會從當下的瀏覽器操作往外拋，所以這裡一律不拋出例外

        主機已核准的請求失敗（例如連線中斷）不是被擋下，不記。沒有主機的網址（例如 about:blank）也不記。
        """
        try:
            if not request.is_navigation_request():
                return
            host = urlsplit(request.url).hostname
        except Exception:
            return
        if not host or is_approved_host(host):
            return
        if host not in self._hosts and len(self._hosts) < _MAX_RECORDED_HOSTS:
            self._hosts.append(host)
        try:
            is_main_frame = request.frame == self._main_frame
        except Exception:
            # 另開的視窗在框架建立之前送出的請求讀不到所屬的框架，它不會是文章頁面的最上層框架
            is_main_frame = False
        self.main_frame_blocked = self.main_frame_blocked or is_main_frame

    def log(self, job_id: str):
        """有導覽被擋下時印一行 extraction_navigation_blocked 紀錄，沒有就不印；不受 DEBUG_MODE 影響

        紀錄只放主機名稱，不放網址的路徑、查詢字串與帳密。瀏覽器關閉之後呼叫一次，每次擷取就最多一行。

        Args:
            job_id (str): 這次擷取的任務 ID
        """
        if not self._hosts:
            return
        helper.log_event(
            {
                "event": _BLOCKED_NAVIGATION_EVENT,
                "job_id": job_id,
                "main_frame": self.main_frame_blocked,
                "hosts": self._hosts,
            }
        )
