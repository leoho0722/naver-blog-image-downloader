"""以真實的 Chromium 驗證擷取：外部主機收不到任何請求，也不會把文章列表的照片當成這篇文章的照片

這些行為由瀏覽器決定（啟動參數有沒有效、框架被帶到哪裡、提示視窗何時跳出），用假的瀏覽器驗證不到，
所以這支測試要在正式映像裡手動執行，不放進 CI；環境變數 REAL_BROWSER_TESTS 不是 1 時整支略過。
升級 Playwright 或改動 extraction.browser_hosts、extraction.article_page 之後都要跑，指令寫在 apps/backend/CLAUDE.md；
同一支測試要跑兩次，第二次帶環境變數 AWS_LAMBDA_FUNCTION_NAME，因為 Lambda 裡外用的暫存目錄不同。

測試在本機的 443 埠起一個 HTTPS 伺服器，扮演 blog.naver.com、section.blog.naver.com 與外部主機 external.test。
執行的容器要用連不到外網的 Docker 內部網路（docker network create --internal），並以 --add-host 把這三個名稱指到 127.0.0.1，
所以不會連到真正的 Naver。不能用 --network none：容器沒有網卡時 WebRTC 本來就不送封包，測不出限制有沒有效。
"""

import contextlib
import http.server
import io
import json
import os
import socket
import ssl
import subprocess
import sys
import tempfile
import threading
import unittest
import urllib.request
from collections import Counter
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any
from unittest import mock

# 這次測試開啟的文章，是 normalize_blog_url 整理過的正規網址
ARTICLE_URL = "https://blog.naver.com/user/1"

# 文章頁面在 blog.naver.com 上的路徑
ARTICLE_PATH = "/user/1"

# 內嵌的文章內容在 blog.naver.com 上的路徑，桌面版文章頁的 iframe#mainFrame 指向它
POST_VIEW_PATH = "/PostView.naver?blogId=user&logNo=1"

# 同一個部落格的文章列表：Naver 會把看不到的文章帶到這裡
POST_LIST_PATH = "/PostList.naver?blogId=user"

# Naver 部落格的首頁：文章不存在時，Naver 會把整個頁面帶到這裡
SECTION_HOME_URL = "https://section.blog.naver.com/"

# 核准網域以外的主機，不應該收到瀏覽器的任何請求
EXTERNAL_HOST = "external.test"

# Naver 對已刪除的文章跳出的說明
DELETED_NOTICE = "게시물이 삭제되었거나 다른 페이지로 변경되었습니다."

# Naver 對不公開的文章跳出的說明
PRIVATE_NOTICE = "비공개 글 입니다."

# 內嵌文章內容的 iframe，寫法和 Naver 的桌面版文章頁相同
MAIN_FRAME = f'<iframe id="mainFrame" name="mainFrame" src="{POST_VIEW_PATH}"></iframe>'

# 文章裡兩張照片的網址，依文章順序；w3840 是擷取函式換上的最高解析度
ARTICLE_PHOTO_URLS = [
    "https://postfiles.pstatic.net/a.jpg?type=w3840",
    "https://postfiles.pstatic.net/b.jpg?type=w3840",
]

# 文章裡嵌入的另一篇已刪除的文章，在 blog.naver.com 上的路徑
OTHER_POST_VIEW_PATH = "/PostView.naver?blogId=user&logNo=2"

# 外部主機監聽 UDP 的埠，是 WebRTC 查詢自己位址（STUN）慣用的埠
STUN_PORT = 3478

# 擷取函式不等圖片元素時，整次擷取最多該花的秒數：光是等 iframe#mainFrame 就要 5 秒，等圖片元素還要再 10 秒
NO_WAIT_SECONDS = 5

# 扮演各主機的 HTTPS 伺服器，由 setUpModule 建立；整支略過時是 None
server: Any = None

# 被測的模組 extraction.naver，由 setUpModule 匯入；整支略過時是 None
naver: Any = None


@dataclass
class Page:
    """伺服器對一個路徑的回應"""

    # 頁面內容（HTML）
    body: str = ""
    # HTTP 狀態碼
    status: int = 200
    # 除了內容類型與長度之外，另外帶的標頭
    headers: dict[str, str] = field(default_factory=dict)


def redirect_to(url: str) -> Page:
    """組出 HTTP 302 重新導向的回應

    Args:
        url (str): 目的地網址

    Returns:
        Page: 帶 Location 標頭的回應
    """
    return Page(status=302, headers={"Location": url})


def photo_elements(*names: str) -> str:
    """組出文章裡的照片元素；元素有固定的寬高，圖片載入失敗時仍看得到

    Args:
        *names (str): 每張照片的檔名（不含副檔名），依文章順序

    Returns:
        str: 照片元素的 HTML
    """
    return "".join(
        f'<img class="se-image-resource egjs-visible" width="9" height="9" '
        f'src="https://postfiles.pstatic.net/{name}.jpg?type=w80">'
        for name in names
    )


def leave_the_whole_page_later(notice: str | None) -> str:
    """組出內嵌的文章頁：2 秒後把整個頁面（不只是框架）帶到 Naver 部落格的首頁，在這之前沒有圖片元素

    Args:
        notice (str | None): 離開之前跳出的提示視窗文字；None 代表不跳出

    Returns:
        str: 頁面的 HTML
    """
    show_notice = "" if notice is None else f'alert("{notice}");'
    return f'<script>setTimeout(() => {{ {show_notice} top.location.href = "{SECTION_HOME_URL}"; }}, 2000);</script>'


def notice_then_leave(notice: str, url: str) -> str:
    """組出跳出提示視窗之後就離開的頁面，寫法和 Naver 相同

    Args:
        notice (str): 提示視窗的文字
        url (str): 關閉提示視窗之後前往的網址

    Returns:
        str: 頁面的 HTML
    """
    return f'<script>alert("{notice}"); location.href = "{url}";</script>'


class PretendHostsServer(http.server.ThreadingHTTPServer):
    """在 443 埠扮演所有主機的 HTTPS 伺服器：依主機名稱記下收到的連線與請求數"""

    # 請求處理的執行緒不擋住程式結束
    daemon_threads = True

    def __init__(self, certificate_directory: str):
        """以當場產生的自簽憑證開始監聽 443 埠；監聽不了就直接拋出例外

        Args:
            certificate_directory (str): 放憑證與私鑰的暫存目錄
        """
        # blog.naver.com 各路徑的回應，每個案例自己準備；沒準備的路徑回 404
        self.pages: dict[str, Page] = {}
        # 每個主機收到的請求數，鍵是 Host 標頭
        self.request_counts: Counter[str] = Counter()
        # 有連線進來的主機，取自 TLS 交握；連線在送出請求之前就中斷時，請求數是 0，但這裡仍會有它
        self.connected_hosts: set[str] = set()
        super().__init__(("127.0.0.1", 443), PretendHostsHandler)
        certificate_path = Path(certificate_directory, "certificate.pem")
        key_path = Path(certificate_directory, "key.pem")
        subprocess.run(
            ["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1", "-subj", "/CN=test"]
            + ["-keyout", str(key_path), "-out", str(certificate_path)],
            check=True,
            capture_output=True,
        )
        tls_context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        tls_context.load_cert_chain(certificate_path, key_path)
        tls_context.sni_callback = lambda _socket, host, _context: self.connected_hosts.add(host)
        # 交握留給各請求的執行緒做，一個連線卡住時不會擋住其他連線
        self.socket = tls_context.wrap_socket(self.socket, server_side=True, do_handshake_on_connect=False)

    def prepare(self, pages: dict[str, Page]):
        """換上下一個案例的頁面，清掉上一個案例的連線與請求數

        Args:
            pages (dict[str, Page]): blog.naver.com 各路徑的回應
        """
        self.pages = pages
        self.request_counts = Counter()
        self.connected_hosts = set()

    def handle_error(self, request, client_address):
        """瀏覽器主動中斷連線時不印錯誤：它第一次看到自簽憑證會先中斷，接受之後再重新連線；其他錯誤照常印出"""
        if not isinstance(sys.exception(), (ssl.SSLError, ConnectionError)):
            super().handle_error(request, client_address)


class PretendHostsHandler(http.server.BaseHTTPRequestHandler):
    """回應一個請求：blog.naver.com 回案例準備的頁面，其他主機一律回一頁空白內容"""

    def do_GET(self):
        """記下收到請求的主機，再送出回應"""
        host = self.headers.get("Host", "")
        self.server.request_counts[host] += 1
        page = self.server.pages.get(self.path, Page(status=404)) if host == "blog.naver.com" else Page()
        content = page.body.encode()
        self.send_response(page.status)
        self.send_header("Content-Type", "text/html; charset=utf-8")
        self.send_header("Content-Length", str(len(content)))
        for name, value in page.headers.items():
            self.send_header(name, value)
        self.end_headers()
        self.wfile.write(content)

    def log_message(self, *_arguments):
        """不印請求紀錄，測試的輸出只留結果"""


class UdpListener:
    """在容器自己的網卡位址上監聽 UDP，扮演以 IP 位址指定的外部主機，並計算收到的封包數"""

    def __init__(self):
        """開始監聽；容器沒有網卡（--network none）時查不到位址，直接拋出例外"""
        # 這個容器的網卡位址；不能用 127.0.0.1，WebRTC 不使用它
        self.address = socket.gethostbyname(socket.gethostname())
        # 收到的封包數
        self.packet_count = 0
        # 監聽用的 socket，關閉之後收封包的執行緒就會結束
        self._socket = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        self._socket.bind((self.address, STUN_PORT))
        threading.Thread(target=self._count_packets, daemon=True).start()

    def _count_packets(self):
        """一直收封包，直到 socket 關閉"""
        with contextlib.suppress(OSError):
            while True:
                self._socket.recvfrom(2048)
                self.packet_count += 1

    def close(self):
        """停止監聽"""
        self._socket.close()


def setUpModule():
    """沒有要求執行時整支略過；要執行才起伺服器並匯入擷取模組

    擷取模組不能在檔案開頭匯入：flow_wiring.py 要驗證「照片函式的入口自己會載入擷取模組」，先被別的測試載入就驗證不到。
    """
    global server, naver
    if os.environ.get("REAL_BROWSER_TESTS") != "1":
        raise unittest.SkipTest("要在正式映像裡手動執行（REAL_BROWSER_TESTS=1），指令見 apps/backend/CLAUDE.md")

    from playwright.sync_api import Browser

    from extraction import naver as extraction_module

    naver = extraction_module
    certificate_directory = tempfile.TemporaryDirectory()
    unittest.addModuleCleanup(certificate_directory.cleanup)
    server = PretendHostsServer(certificate_directory.name)
    unittest.addModuleCleanup(server.server_close)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    unittest.addModuleCleanup(server.shutdown)

    # 先確認沒有瀏覽器的限制時外部主機連得到：連不到的話，「收不到請求」不論限制有沒有效都會通過
    with urllib.request.urlopen(f"https://{EXTERNAL_HOST}/", context=ssl._create_unverified_context(), timeout=5):
        pass
    if server.request_counts[EXTERNAL_HOST] != 1 or EXTERNAL_HOST not in server.connected_hosts:
        raise RuntimeError("測試環境有誤：外部主機的請求沒有送到測試用的伺服器")

    # 測試用的憑證是自簽的，讓瀏覽器接受它；其他啟動參數與設定都和正式環境相同
    original_new_context = Browser.new_context
    patcher = mock.patch.object(
        Browser,
        "new_context",
        lambda browser, **options: original_new_context(browser, ignore_https_errors=True, **options),
    )
    patcher.start()
    unittest.addModuleCleanup(patcher.stop)


def extract(pages: dict[str, Page]) -> tuple[Any, list[dict]]:
    """準備好頁面，再以正式的擷取函式開啟文章

    Args:
        pages (dict[str, Page]): blog.naver.com 各路徑的回應

    Returns:
        tuple[Any, list[dict]]: 擷取結果，以及標準輸出裡的 extraction_navigation_blocked 紀錄
    """
    server.prepare(pages)
    with contextlib.redirect_stdout(io.StringIO()) as output:
        result = naver.download_images_from_naver_blog(ARTICLE_URL, "job-1")
    events = [json.loads(line) for line in output.getvalue().splitlines() if line.startswith("{")]
    return result, [event for event in events if event.get("event") == "extraction_navigation_blocked"]


class ExternalHostInChromiumTest(unittest.TestCase):
    """核准網域以外的主機收不到瀏覽器的任何請求"""

    # spectra-scenario: backend-photo-extraction / 外部主機收不到瀏覽器的請求
    # spectra-scenario: backend-photo-extraction / 外部主機收不到瀏覽器的請求 / 前往外部主機的方式
    def test_external_host_receives_no_request(self):
        """不論頁面用哪一種方式前往外部主機，外部主機都沒有收到請求，連線也沒有，而核准主機的頁面照常載入"""
        external_url = f"https://{EXTERNAL_HOST}/x"
        photos = {POST_VIEW_PATH: Page(photo_elements("a", "b"))}
        cases = {
            "頁面回 302 到外部主機": {ARTICLE_PATH: redirect_to(external_url)},
            "頁面回 302 到核准主機，再回 302 到外部主機": {
                ARTICLE_PATH: redirect_to("https://blog.naver.com/hop"),
                "/hop": redirect_to(external_url),
            },
            "meta refresh": {ARTICLE_PATH: Page(f'<meta http-equiv="refresh" content="0;url={external_url}">')},
            "程式設定 location.href": {ARTICLE_PATH: Page(f'<script>location.href = "{external_url}";</script>')},
            "iframe 的網址是外部主機": {
                ARTICLE_PATH: Page(f'{MAIN_FRAME}<iframe src="{external_url}"></iframe>'),
                **photos,
            },
            "iframe 的網址是核准主機，再回 302 到外部主機": {
                ARTICLE_PATH: Page(f'{MAIN_FRAME}<iframe src="/hop"></iframe>'),
                "/hop": redirect_to(external_url),
                **photos,
            },
            "圖片的網址是外部主機": {ARTICLE_PATH: Page(f'{MAIN_FRAME}<img src="{external_url}">'), **photos},
            "WebSocket 連到外部主機": {
                ARTICLE_PATH: Page(f'{MAIN_FRAME}<script>new WebSocket("wss://{EXTERNAL_HOST}/x");</script>'),
                **photos,
            },
        }
        for name, pages in cases.items():
            with self.subTest(name):
                extract(pages)
                self.assertGreaterEqual(server.request_counts["blog.naver.com"], len(pages), "核准主機的頁面沒有載入")
                self.assertEqual(server.request_counts[EXTERNAL_HOST], 0)
                self.assertNotIn(EXTERNAL_HOST, server.connected_hosts)

    # spectra-scenario: backend-photo-extraction / 外部主機收不到瀏覽器的請求
    # spectra-scenario: backend-photo-extraction / 外部主機收不到瀏覽器的請求 / 前往外部主機的方式
    def test_webrtc_sends_nothing_to_an_ip_address(self):
        """頁面以 WebRTC 指定外部主機的 IP 位址時，那個位址一個封包都沒有收到

        WebRTC 送的是 UDP，不經過主機名稱的限制，要靠另一個啟動參數。先拿掉那個參數跑一次，確認封包真的送得到。
        """
        from extraction import browser_hosts

        listener = UdpListener()
        self.addCleanup(listener.close)
        script = (
            f'const peer = new RTCPeerConnection({{iceServers: [{{urls: "stun:{listener.address}:{STUN_PORT}"}}]}});'
            'peer.createDataChannel("x"); peer.createOffer().then((offer) => peer.setLocalDescription(offer));'
        )
        pages = {
            ARTICLE_PATH: Page(f"{MAIN_FRAME}<script>{script}</script>"),
            POST_VIEW_PATH: Page(photo_elements("a", "b")),
        }

        with mock.patch.object(browser_hosts, "LAUNCH_ARGUMENTS", browser_hosts.LAUNCH_ARGUMENTS[:1]):
            extract(pages)
        self.assertGreater(listener.packet_count, 0, "測試環境有誤：沒有限制時封包也送不到，測不出限制有沒有效")

        listener.packet_count = 0
        result, _events = extract(pages)
        self.assertEqual(listener.packet_count, 0)
        self.assertEqual(result.image_urls, ARTICLE_PHOTO_URLS)

    # spectra-scenario: backend-photo-extraction / 外部小工具被擋時照常取得照片
    def test_blocked_widget_keeps_the_photos(self):
        """文章旁邊的外部小工具被擋下時，照片網址、順序、張數與錯誤清單都和正常文章相同"""
        result, events = extract(
            {
                ARTICLE_PATH: Page(f'{MAIN_FRAME}<iframe src="https://{EXTERNAL_HOST}/widget"></iframe>'),
                POST_VIEW_PATH: Page(photo_elements("a", "b")),
            }
        )

        self.assertEqual(result.image_urls, ARTICLE_PHOTO_URLS)
        self.assertEqual((result.total_images, result.failure_downloads, result.errors), (2, 0, []))
        self.assertEqual(server.request_counts[EXTERNAL_HOST], 0)
        self.assertEqual([(event["main_frame"], event["hosts"]) for event in events], [(False, [EXTERNAL_HOST])])

    # spectra-scenario: backend-photo-extraction / 文章頁面離開 Naver 而沒有照片
    # spectra-scenario: backend-photo-extraction / 文章頁面離開 Naver 而沒有照片 / 離開 Naver 的時機
    def test_article_that_leaves_naver_fails_with_the_fixed_message(self):
        """文章頁面被帶離 Naver 時，錯誤是固定說明而不是瀏覽器的訊息，並留下剛好一行紀錄"""
        external_url = f"https://{EXTERNAL_HOST}/x"
        cases = {
            "開啟文章時就回 302": redirect_to(external_url),
            "頁面載入之後由程式前往": Page(f'<script>onload = () => {{ location.href = "{external_url}"; }};</script>'),
        }
        for name, page in cases.items():
            with self.subTest(name):
                result, events = extract({ARTICLE_PATH: page})

                self.assertEqual(result.errors, ["文章頁面轉往 Naver 以外的網站，無法擷取照片。"])
                self.assertEqual(result.image_urls, [])
                self.assertEqual(
                    (result.total_images, result.successful_downloads, result.failure_downloads), (0, 0, 0)
                )
                self.assertEqual(
                    events,
                    [
                        {
                            "event": "extraction_navigation_blocked",
                            "job_id": "job-1",
                            "main_frame": True,
                            "hosts": [EXTERNAL_HOST],
                        }
                    ],
                )


class UnavailableArticleInChromiumTest(unittest.TestCase):
    """看不到的文章不會得到別篇文章的照片，不存在的文章帶著文章不存在的失敗種類"""

    # spectra-scenario: backend-photo-extraction / 不採用文章列表的照片
    # spectra-scenario: backend-photo-extraction / 不採用文章列表的照片 / 框架離開這篇文章的原因
    def test_article_list_photos_are_not_used(self):
        """Naver 把框架帶到有 3 張照片的文章列表時，結果沒有任何照片，錯誤說明看得出是不存在還是讀不到"""
        cases = (
            (404, DELETED_NOTICE, ["找不到這篇文章，可能已被刪除，或網址有誤。"], "article_not_found"),
            (200, PRIVATE_NOTICE, ["無法讀取這篇文章，請確認網址是否正確，或稍後再試。"], None),
        )
        for status, notice, errors, failure_category in cases:
            with self.subTest(status=status):
                result, _events = extract(
                    {
                        ARTICLE_PATH: Page(MAIN_FRAME),
                        POST_VIEW_PATH: Page(notice_then_leave(notice, POST_LIST_PATH), status=status),
                        POST_LIST_PATH: Page(photo_elements("x", "y", "z")),
                    }
                )

                self.assertEqual(result.image_urls, [])
                self.assertEqual(
                    (result.total_images, result.successful_downloads, result.failure_downloads), (0, 0, 0)
                )
                self.assertEqual(result.errors, errors)
                self.assertEqual(result.failure_category, failure_category)

    # spectra-scenario: backend-photo-extraction / 文章頁面本身就是不存在的證據
    # spectra-scenario: backend-photo-extraction / 文章頁面本身就是不存在的證據 / 文章頁面的回應
    def test_article_page_itself_is_the_evidence(self):
        """文章頁面回 404 或跳出刪除說明時，不等圖片元素就以文章不存在結束"""
        cases = {
            "404 的錯誤頁": Page("<p>error</p>", status=404),
            "200 的刪除說明": Page(notice_then_leave(DELETED_NOTICE, "https://section.blog.naver.com")),
        }
        for name, page in cases.items():
            with self.subTest(name):
                result, _events = extract({ARTICLE_PATH: page})

                self.assertEqual(result.failure_category, "article_not_found")
                self.assertEqual(result.errors, ["找不到這篇文章，可能已被刪除，或網址有誤。"])
                self.assertLess(result.elapsed_time, NO_WAIT_SECONDS)

    # spectra-scenario: backend-photo-extraction / 等圖片時整個頁面離開這篇文章
    # spectra-scenario: backend-photo-extraction / 等圖片時整個頁面離開這篇文章 / 離開之前的提示視窗
    def test_whole_page_leaves_while_waiting_for_photos(self):
        """等圖片元素的途中整個頁面被帶到部落格首頁：說明是讀不到或找不到文章，不是瀏覽器的英文訊息"""
        cases = (
            (None, ["無法讀取這篇文章，請確認網址是否正確，或稍後再試。"], None),
            (DELETED_NOTICE, ["找不到這篇文章，可能已被刪除，或網址有誤。"], "article_not_found"),
        )
        for notice, errors, failure_category in cases:
            with self.subTest(notice=notice):
                result, _events = extract(
                    {ARTICLE_PATH: Page(MAIN_FRAME), POST_VIEW_PATH: Page(leave_the_whole_page_later(notice))}
                )

                self.assertEqual(server.request_counts["section.blog.naver.com"], 1, "整個頁面沒有離開，測不出影響")
                self.assertEqual(result.image_urls, [])
                self.assertEqual(
                    (result.total_images, result.successful_downloads, result.failure_downloads), (0, 0, 0)
                )
                self.assertEqual(result.errors, errors)
                self.assertEqual(result.failure_category, failure_category)

    # spectra-scenario: backend-photo-extraction / 記下沒有被選到的照片
    def test_record_how_many_photos_were_not_selected(self):
        """沒有 egjs-visible 標記的 3 張照片不擷取，只在擷取 log 記下數量，確認選擇器在真實的瀏覽器裡選得到它們"""
        import helper

        unmarked_photos = '<img class="se-image-resource" width="9" height="9">' * 3
        helper.clear_logs()
        self.addCleanup(helper.clear_logs)

        result, _events = extract(
            {ARTICLE_PATH: Page(MAIN_FRAME), POST_VIEW_PATH: Page(photo_elements("a", "b") + unmarked_photos)}
        )

        self.assertEqual(result.image_urls, ARTICLE_PHOTO_URLS)
        self.assertEqual((result.total_images, result.errors), (2, []))
        messages = [entry.get("message") for entry in helper.get_logs()]
        self.assertIn("找到 2 張圖片，另有 3 張沒有 egjs-visible 標記、不擷取", messages)

    # spectra-scenario: backend-photo-extraction / 嵌入的另一篇文章已刪除時照常讀取
    def test_notice_of_an_embedded_article_keeps_the_photos(self):
        """文章裡嵌入另一篇已刪除的文章，它跳出刪除說明時，這篇文章的照片照常取得"""
        embedded_article = f'<iframe src="{OTHER_POST_VIEW_PATH}"></iframe>'
        result, _events = extract(
            {
                ARTICLE_PATH: Page(MAIN_FRAME),
                POST_VIEW_PATH: Page(photo_elements("a") + embedded_article + photo_elements("b")),
                OTHER_POST_VIEW_PATH: Page(notice_then_leave(DELETED_NOTICE, POST_LIST_PATH)),
                POST_LIST_PATH: Page(photo_elements("x")),
            }
        )

        self.assertEqual(server.request_counts["blog.naver.com"], 4, "嵌入的文章沒有跳出說明並離開，測不出影響")
        self.assertEqual(result.image_urls, ARTICLE_PHOTO_URLS)
        self.assertEqual(result.errors, [])
        self.assertIsNone(result.failure_category)


if __name__ == "__main__":
    unittest.main()
