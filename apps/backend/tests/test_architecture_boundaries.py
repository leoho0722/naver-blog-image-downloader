"""看守後端的模組邊界：S3 只有一個出口、存放位置只定義一處、匯入方向由上往下。

這些規則寫在 Spectra change 02-split-python-backend-by-responsibility 的設計裡。
這個測試把它們變成會自動失敗的檢查，避免之後的改動不小心把邊界悄悄打破：
- S3 唯一出口：只有 storage/s3.py 建立 S3 client；
  只有它與 workers.py（呼叫 Lambda）可以匯入 boto3。
- botocore 的匯入：storage/s3.py 可以匯入 botocore（轉換 S3 的錯誤）；
  workers.py 只能匯入 botocore.config（用 Config 設定 SDK 的重試與逾時）與 botocore.exceptions
  （依例外類別把逾時、連線錯誤與其他 AWS 錯誤分類成 ServiceCallFailure）；其他模組都不行。
- 存放位置唯一定義：jobs/ 與 packages/ 開頭的 S3 路徑只在 storage/keys.py 出現，
  之後調整存放位置（例如 GitHub issue #72）只需要改那一個檔案。
- 匯入方向：routes／worker → service → repository → storage。
  只有 jobs/ 底下的模組可以匯入 jobs.repository，只有 packager/ 底下的模組可以匯入 packager.repository，
  只有這兩個 repository 可以匯入 storage；跨套件只能經由對方的 service。
- 舊的 job_store 套件已經移除，src 底下的 job_store 資料夾不能再有任何 .py 檔。
- 打包服務入口不載入擷取程式：從 src/packager_app.py 出發的匯入鏈（含函式裡的匯入、匯入子模組時一併載入的上層套件）
  不能包含 extraction 或 playwright，而且 routes 套件底下只能有 routes 與 routes.packages
  （以允許清單看守，之後新增的路由模組預設不會被打包服務載入），違反時列出完整的匯入鏈與每一步的位置。
- 照片函式入口只跑擷取 worker：從 src/app.py 出發的匯入鏈（展開方式同上）
  不能包含 router、routes 與它底下的任何模組、request_body、response_builder、storage 與它底下的任何模組、
  jobs.service、jobs.repository，或 packager 底下的任何模組（PHOTO_ENTRY_FORBIDDEN_MODULES）；
  照片函式不服務任何 API 路由，也沒有 S3 設定與 S3 權限，只執行擷取 worker（只經 jobs.client 讀寫任務），
  違反時列出違規的模組與完整的匯入鏈，以及每一步的位置。
- 任務服務入口只載入任務程式：從 src/job_service_app.py 出發的匯入鏈（含函式裡的匯入，以及匯入子模組時一併載入的上層套件）
  不能包含 extraction、packager 或 playwright，而且 routes 套件底下只能有 routes、routes.jobs
  （以允許清單看守，之後新增的路由模組預設不會被任務服務載入），違反時列出完整的匯入鏈與每一步的位置。
- 打包服務入口不載入任務規則與任務儲存：從 src/packager_app.py 出發的匯入鏈（展開方式同上）
  不能包含 jobs.service 或 jobs.repository；打包服務只經 jobs.client 向任務服務取得任務，
  違反時同樣列出完整的匯入鏈與每一步的位置。
- 一般任務的提交流程只由路由層呼叫：jobs.api 的匯入鏈（展開方式同上）不能包含 jobs.submission，
  避免內部 API 與提交流程互相匯入而循環；任務服務的 HTTP 路由（routes/jobs.py）只經 jobs.submission 提交一般任務，
  自己不匯入 jobs.api、jobs.repository、workers 與 storage，從 jobs.service 只能用 get（見 JOB_ROUTES_ALLOWED_JOB_SERVICE_NAMES），違反時列出違規的檔案與行號。
- 擷取套件只經 jobs.client 讀寫任務：extraction/ 底下的檔案不能匯入 jobs.service、jobs.repository 與 storage，
  擷取 worker 保存 log 與讀寫任務都經任務服務，違反時列出違規的檔案與行號。
- jobs.client 的匯入允許清單：src/jobs/client.py 只能匯入 workers、helper、jobs.errors、data_models 與標準函式庫
  （JOB_CLIENT_ALLOWED_MODULES）。照片函式與打包服務都載入它，多匯入一個模組，兩支函式就跟著多載入一份；
  以允許清單看守，之後新增的模組預設不能匯入，違反時列出檔案、行號與匯入的模組。
- 路由的匯入方向：只有 routes/ 底下的模組與兩個服務入口（job_service_app.py、packager_app.py）可以匯入 routes 套件；
  只有 routes/ 底下的模組與 router.py 可以匯入 response_builder。jobs/、packager/、storage/ 這些規則層與儲存層不碰 HTTP，
  HTTP 狀態碼與回應形狀只在路由層決定。照片函式入口（app.py）兩者都不匯入。光看入口的匯入鏈擋不住這件事：
  例如 jobs/api.py 匯入 routes.jobs，它仍然在任務服務的允許清單裡，所以匯入方向要另外看守。

做法：不匯入任何後端模組，只用 ast 解析 src/ 底下每個 .py 檔，所以不需要 AWS 設定，也不會真的連到 S3。
字串與匯入都以語法樹比對，註解與 docstring 裡提到路徑不會誤判。
掃描範圍或路徑寫錯時，自我檢查的測試會失敗，避免所有看守都空轉通過。
"""

import ast
import functools
import pathlib
import re
import sys
import unittest
from collections import deque
from collections.abc import Callable, Collection, Iterable, Sequence
from dataclasses import dataclass

# SRC_DIR 是後端原始碼資料夾（apps/backend/src），所有看守都只掃描這個資料夾底下的 .py 檔
SRC_DIR = pathlib.Path(__file__).resolve().parent.parent / "src"

# JOB_STORE_DIR 是已移除的舊 S3 儲存套件的位置，裡面不能再有任何 .py 檔
JOB_STORE_DIR = SRC_DIR / "job_store"

# S3_CLIENT_FILE 是整個後端唯一可以建立 S3 client、可以匯入任何 botocore 模組的檔案（相對於 src 的路徑）
S3_CLIENT_FILE = "storage/s3.py"

# WORKERS_FILE 是呼叫 Lambda 的檔案（相對於 src 的路徑）：可以匯入 boto3，botocore 只能匯入 WORKERS_BOTOCORE_MODULES 裡的模組
WORKERS_FILE = "workers.py"

# BOTO3_IMPORT_FILES 是可以匯入 boto3 的檔案：storage/s3.py 連 S3，workers.py 呼叫 Lambda
BOTO3_IMPORT_FILES = frozenset({S3_CLIENT_FILE, WORKERS_FILE})

# WORKERS_BOTOCORE_MODULES 是 WORKERS_FILE 唯一可以匯入的兩個 botocore 模組：
# botocore.config 用來設定 SDK 的重試與逾時，botocore.exceptions 用來依例外類別分類呼叫失敗
WORKERS_BOTOCORE_MODULES = ("botocore.config", "botocore.exceptions")

# KEYS_FILE 是所有 S3 存放位置的唯一定義處（相對於 src 的路徑）
KEYS_FILE = "storage/keys.py"

# KEY_PREFIXES 是 S3 存放位置的開頭，只有 KEYS_FILE 可以出現以它們開頭的字串
KEY_PREFIXES = ("jobs/", "packages/")

# REPOSITORY_FILES 是兩個 repository，也是唯一可以匯入 storage 的檔案（相對於 src 的路徑）
REPOSITORY_FILES = frozenset({"jobs/repository.py", "packager/repository.py"})

# ROUTES_ENTRY_FILES 是 routes/ 底下的模組以外，唯一可以匯入 routes 套件的檔案（相對於 src 的路徑）：
# 任務服務與打包服務兩個入口，各自匯入自己的路由模組。照片函式的入口 app.py 不服務任何 API 路由，不在名單內。
# routes/ 底下的模組由路徑開頭判斷，不列在這裡
ROUTES_ENTRY_FILES = frozenset({"job_service_app.py", "packager_app.py"})

# RESPONSE_BUILDER_ENTRY_FILES 是 routes/ 底下的模組以外，可以匯入 response_builder 的檔案（相對於 src 的路徑）：
# 只有 router.py。它是 HTTP 路由層，替任務服務與打包服務回應 routeKey 對不上的 404（answer_by_route_key）。
# 三個入口都不在名單內：照片函式不回 HTTP 回應，任務服務與打包服務的 HTTP 請求交給自己的路由模組組出回應
RESPONSE_BUILDER_ENTRY_FILES = frozenset({"router.py"})

# PACKAGER_ENTRY_MODULE 是打包服務的入口模組（src/packager_app.py）：匯入鏈從這裡開始往下展開
PACKAGER_ENTRY_MODULE = "packager_app"

# PACKAGER_FORBIDDEN_MODULES 是打包服務的匯入鏈不能出現的模組：擷取套件與 Playwright。
# 打包服務換入口的好處（不載入 Playwright）建立在它們不會被載入上
PACKAGER_FORBIDDEN_MODULES = ("extraction", "playwright")

# PACKAGER_ALLOWED_ROUTE_MODULES 是打包服務的匯入鏈裡，routes 套件底下唯一可以出現的模組：
# 套件本身與打包服務自己的路由（routes.packages）；打包結果轉成回應的組裝也寫在 routes.packages 裡，沒有獨立的回應對照模組。
# 和 JOB_SERVICE_ALLOWED_ROUTE_MODULES 一樣以允許清單看守：之後新增的路由模組預設不會被打包服務載入，
# 要讓打包服務載入新的路由模組，得先來改這份清單，改動會在審查時被看見
PACKAGER_ALLOWED_ROUTE_MODULES = frozenset({"routes", "routes.packages"})

# PHOTO_ENTRY_MODULE 是照片函式（原函式）的入口模組（src/app.py）：匯入鏈從這裡開始往下展開
PHOTO_ENTRY_MODULE = "app"

# PHOTO_ENTRY_FORBIDDEN_MODULES 是照片函式入口（app）的匯入鏈不能出現的模組：
# 路由器（router）、routes 套件本身與它底下的任何模組、請求內容檢查（request_body）、回應組裝（response_builder）、
# S3 存取層（storage 套件本身與它底下的任何模組）、任務規則（jobs.service）、任務儲存（jobs.repository），
# 以及 packager 套件本身與它底下的任何模組（包括打包 worker、打包規則、打包儲存）。
# 照片函式不再服務任何 API 路由，也沒有 S3 設定與任何 S3 權限：收到的事件只有 worker 事件會被處理，其他事件一律忽略。
# 匯入這些模組，照片函式就又帶著路由、回應與儲存相關的程式；一旦被匯入的 storage 讀寫 S3，
# 還會因為沒有 S3_BUCKET_NAME 而指向正式儲存桶的預設名稱，在正式環境被 AWS 擋下。
# 比對時子模組也算（見 walk_imports 的 _matches_module）：routes 會擋下 routes.jobs、routes.packages 等底下所有模組，
# storage 會擋下 storage.s3、storage.keys；名稱只是開頭相同的模組（例如 routes_extra、router_extra、packager_app）不算。
PHOTO_ENTRY_FORBIDDEN_MODULES = (
    "router",
    "routes",
    "request_body",
    "response_builder",
    "storage",
    "jobs.service",
    "jobs.repository",
    "packager",
)

# JOB_SERVICE_ENTRY_MODULE 是任務服務的入口模組（src/job_service_app.py）：匯入鏈從這裡開始往下展開
JOB_SERVICE_ENTRY_MODULE = "job_service_app"

# JOB_SERVICE_FORBIDDEN_MODULES 是任務服務的匯入鏈不能出現的模組：擷取程式、打包程式與 Playwright。
# 任務服務只載入任務相關的程式，不載入這些模組；比對時子模組也算，例如 packager.service 會被 packager 擋下。
# routes 不在這裡：任務服務要載入自己的路由，routes 底下哪些模組可以載入，由 JOB_SERVICE_ALLOWED_ROUTE_MODULES 決定
JOB_SERVICE_FORBIDDEN_MODULES = ("extraction", "packager", "playwright")

# JOB_SERVICE_ALLOWED_ROUTE_MODULES 是任務服務的匯入鏈裡，routes 套件底下唯一可以出現的模組：
# 套件本身與任務服務自己的路由（routes.jobs；任務進度的回應組裝也寫在它裡面，沒有獨立的回應對照模組）。
# 以允許清單看守，而不是列出禁止的模組：之後新增的路由模組（例如照片或打包的路由）預設不會被任務服務載入，
# 要讓任務服務載入新的路由模組，得先來改這份清單，改動會在審查時被看見
JOB_SERVICE_ALLOWED_ROUTE_MODULES = frozenset({"routes", "routes.jobs"})

# PACKAGER_JOB_STORAGE_FORBIDDEN_MODULES 是打包服務的匯入鏈不能出現的模組：任務規則（jobs.service）與任務儲存（jobs.repository）。
# 打包服務只經 jobs.client 向任務服務取得任務，不載入任務規則與任務儲存；
# 打包服務角色已經沒有任何 jobs/* 權限，載入它們就可能在正式環境直接讀 jobs/，被 S3 以 AccessDenied 擋下
PACKAGER_JOB_STORAGE_FORBIDDEN_MODULES = ("jobs.service", "jobs.repository")

# JOB_API_MODULE 是任務服務內部 API 的模組（src/jobs/api.py）：匯入鏈從這裡開始往下展開
JOB_API_MODULE = "jobs.api"

# JOB_API_FORBIDDEN_MODULES 是內部 API 的匯入鏈不能出現的模組：一般任務的提交流程（jobs.submission）。
# 提交流程經 jobs.api 呼叫 create 與 reject_dispatch，才會經過同一段欄位檢查；jobs.api 反過來匯入它就會循環
JOB_API_FORBIDDEN_MODULES = ("jobs.submission",)

# JOB_ROUTES_FILE 是任務服務的 HTTP 路由檔（相對於 src 的路徑）：提交一般任務只經 jobs.submission，狀態查詢只用 jobs.service 的 get，不直接碰寫入與派送
JOB_ROUTES_FILE = "routes/jobs.py"

# JOB_ROUTES_FORBIDDEN_MODULES 是 JOB_ROUTES_FILE 自己不能匯入的模組：內部 API、任務儲存、呼叫 Lambda 的 workers 與 storage。
# 路由檔只做請求檢查與回應；建立任務與派送擷取 worker 的流程都在 jobs.submission，不然路由會繞過內部 API 的欄位檢查，
# 或自己呼叫 Lambda。jobs.service 不在禁止清單裡：狀態查詢要用它的 get，允許的名稱由 JOB_ROUTES_ALLOWED_JOB_SERVICE_NAMES 看守
JOB_ROUTES_FORBIDDEN_MODULES = ("jobs.api", "jobs.repository", "workers", "storage")

# JOB_ROUTES_ALLOWED_JOB_SERVICE_NAMES 是 JOB_ROUTES_FILE 從 jobs.service 可以用到的名稱，只有 get。
# 理由：狀態查詢的規則只在 jobs.service.get，路由直接呼叫它符合「路由模組一律直接呼叫規則」；
# 提交的欄位檢查只在 jobs/api.py，寫入函式（建立、派送、認領、寫回結果、保存 log）不能從路由直接呼叫，
# 否則每個操作的欄位檢查就不只一份，路由會繞過提交流程。名稱由 job_service_names_used 從原始碼找出後比對
JOB_ROUTES_ALLOWED_JOB_SERVICE_NAMES = frozenset({"get"})

# EXTRACTION_PREFIX 是擷取套件的資料夾在 src 底下的開頭（相對於 src 的路徑）：擷取 worker 與瀏覽器清理都在這個資料夾底下
EXTRACTION_PREFIX = "extraction/"

# EXTRACTION_FORBIDDEN_MODULES 是擷取套件的檔案不能直接匯入的模組：任務規則（jobs.service）、任務儲存（jobs.repository）與 S3（storage）。
# 擷取 worker 只經 jobs.client 讀寫任務與保存 log，所以這三個模組都不該出現在擷取套件裡
EXTRACTION_FORBIDDEN_MODULES = ("jobs.service", "jobs.repository", "storage")

# JOB_CLIENT_FILE 是任務服務的呼叫端（相對於 src 的路徑）：照片函式與打包服務都經它呼叫任務服務
JOB_CLIENT_FILE = "jobs/client.py"

# JOB_CLIENT_ALLOWED_MODULES 是 JOB_CLIENT_FILE 除了標準函式庫以外可以匯入的模組，和 src/jobs/client.py 開頭的說明一致。
# 以允許清單看守，而不是列出禁止的模組：之後新增的模組預設不能匯入，要放行得先來改這份清單，改動會在審查時被看見
JOB_CLIENT_ALLOWED_MODULES = ("workers", "helper", "jobs.errors", "data_models")

# _DOCSTRING_OWNERS 是可以有 docstring 的語法節點類型：模組、類別與函式（含 async 函式）
_DOCSTRING_OWNERS = (ast.Module, ast.ClassDef, ast.FunctionDef, ast.AsyncFunctionDef)


@dataclass(frozen=True)
class SourceFile:
    """一個被掃描的原始碼檔案"""

    # path 是相對於 src 的路徑，一律用 / 分隔，例如 "storage/s3.py"；失敗訊息就用它指出違規的檔案
    path: str
    # module 是 Python 模組名稱，例如 "storage.s3"；套件的 __init__.py 就是套件名稱，例如 "packager"
    module: str
    # package 是檔案所在的套件名稱，用來解析相對匯入；最上層的檔案（例如 app.py）是空字串
    package: str
    # tree 是 ast.parse 解析出來的語法樹
    tree: ast.Module


@dataclass(frozen=True)
class ImportStatement:
    """一個 import 敘述，以及它可能匯入的所有模組名稱"""

    # line 是這個敘述所在的行號
    line: int
    # candidates 是可能被匯入的模組名稱：from a import b 會同時列出 a 與 a.b，因為 b 可能是子模組
    candidates: tuple[str, ...]


@dataclass(frozen=True)
class ImportHop:
    """匯入鏈上的一步：某個檔案的某一行，匯入了鏈上的下一個模組"""

    # path 是這個 import 敘述所在的檔案，相對於 src 的路徑
    path: str
    # line 是這個 import 敘述所在的行號
    line: int
    # imported 是這個敘述匯入的模組名稱
    imported: str


@dataclass(frozen=True)
class ImportWalk:
    """從入口模組出發展開匯入鏈的結果"""

    # entry 是這次展開的入口模組名稱，例如 job_service_app；整理匯入鏈說明時，鏈的第一個名稱就是它
    entry: str
    # reached 是從入口出發能到達的 src 內模組，對應到第一條（最短的）到達它的匯入鏈；入口自己的匯入鏈是空的
    reached: dict[str, tuple[ImportHop, ...]]
    # violations 是每個違規匯入各一行說明：完整的匯入鏈，加上每一步的檔案與行號
    violations: list[str]


def build_source(path: str, code: str) -> SourceFile:
    """由相對於 src 的路徑與原始碼文字建立 SourceFile，並推出模組名稱與所在套件。

    例如 jobs/repository.py 的模組是 jobs.repository，packager/__init__.py 的模組就是 packager。
    """
    relative = pathlib.PurePosixPath(path)
    parts = list(relative.with_suffix("").parts)
    if parts[-1] == "__init__":
        parts.pop()
    return SourceFile(
        path=path,
        module=".".join(parts),
        package=".".join(relative.parent.parts),
        tree=ast.parse(code, filename=path),
    )


def build_sources(files: dict[str, str]) -> list[SourceFile]:
    """由「相對於 src 的路徑 → 原始碼文字」建立一組 SourceFile，給展開匯入鏈的小段測試使用。"""
    return [build_source(path, code) for path, code in files.items()]


@functools.cache
def load_sources() -> tuple[SourceFile, ...]:
    """讀取並解析 src 底下所有的 .py 檔（略過 __pycache__），依路徑排序；整個測試只做一次。"""
    sources = []
    for file in sorted(SRC_DIR.rglob("*.py")):
        relative = file.relative_to(SRC_DIR)
        if "__pycache__" in relative.parts:
            continue
        sources.append(build_source(relative.as_posix(), file.read_text(encoding="utf-8")))
    return tuple(sources)


def get_source(path: str) -> SourceFile:
    """依相對路徑取得被掃描的檔案；找不到代表掃描範圍或路徑寫錯了，直接讓測試失敗，不默默略過。"""
    for source in load_sources():
        if source.path == path:
            return source
    raise AssertionError(f"src/ 底下找不到 {path}，看守的掃描範圍或路徑可能寫錯了")


def format_location(path: str, line: int) -> str:
    """把檔案與行號組成失敗訊息裡的位置，例如 storage/s3.py:13。"""
    return f"{path}:{line}"


def _join_module(base: str, name: str) -> str:
    """把來源模組與名稱接成完整的模組名稱；來源是空字串時（最上層的 from . import x）就只有名稱本身。"""
    return f"{base}.{name}" if base else name


def _resolve_from_base(node: ast.ImportFrom, package: str) -> str:
    """把 from ... import 的來源解析成絕對模組名稱。

    相對匯入依檔案所在的套件往上推：from . 是自己所在的套件，from .. 再往上一層。
    """
    if node.level == 0:
        return node.module or ""
    parts = package.split(".") if package else []
    levels_up = node.level - 1
    if levels_up > len(parts):
        raise ValueError(f"第 {node.lineno} 行的相對匯入超出了最上層套件：所在套件 {package!r}，層數 {node.level}")
    keep = len(parts) - levels_up
    base = parts[:keep]
    if node.module:
        base.append(node.module)
    return ".".join(base)


def find_imports(source: SourceFile) -> list[ImportStatement]:
    """找出檔案裡所有 import 敘述（含寫在函式裡面的），並列出每個敘述可能匯入的模組名稱。

    import a.b 只匯入 a.b；from a import b 可能匯入 a 與子模組 a.b，兩個都列為候選。
    """
    statements = []
    for node in ast.walk(source.tree):
        if isinstance(node, ast.Import):
            candidates = tuple(alias.name for alias in node.names)
            statements.append(ImportStatement(node.lineno, candidates))
        elif isinstance(node, ast.ImportFrom):
            base = _resolve_from_base(node, source.package)
            names = tuple(_join_module(base, alias.name) for alias in node.names if alias.name != "*")
            candidates = (base, *names) if base else names
            statements.append(ImportStatement(node.lineno, candidates))
    return statements


def _matches_module(candidate: str, module: str) -> bool:
    """候選名稱等於 module，或是 module 底下的子模組，就算匯入了 module（boto3.session 算匯入 boto3）。"""
    return candidate == module or candidate.startswith(f"{module}.")


def importers_of(module: str) -> list[tuple[str, int]]:
    """找出所有匯入 module 的位置，回傳（檔案相對路徑, 行號）；同一個敘述只算一次。"""
    found = []
    for source in load_sources():
        for statement in find_imports(source):
            if any(_matches_module(candidate, module) for candidate in statement.candidates):
                found.append((source.path, statement.line))
    return found


def disallowed_importers(module: str, is_allowed: Callable[[str], bool]) -> list[str]:
    """找出匯入 module、但檔案路徑不被 is_allowed 允許的位置，回傳「檔案:行號」清單。"""
    violations = []
    for path, line in importers_of(module):
        if not is_allowed(path):
            violations.append(format_location(path, line))
    return violations


def imports_outside_allowed(source: SourceFile, allowed_modules: Collection[str]) -> list[str]:
    """找出檔案匯入的模組裡，既不在 allowed_modules、也不是標準函式庫的，回傳「檔案:行號（匯入 模組）」清單。

    from a import b 的候選名稱同時有 a 與 a.b，只看比較明確的 a.b：從允許的 a.b 匯入時，不會因為 a 不在清單裡而誤報。
    from a import *（星號匯入）沒有 a.b，看的是 a 本身。
    以 importlib 等方式在執行時才匯入的模組看不出來，這是這個看守的限制。
    """
    violations = []
    for statement in find_imports(source):
        for candidate in statement.candidates:
            if any(other.startswith(f"{candidate}.") for other in statement.candidates):
                continue
            if candidate.split(".")[0] in sys.stdlib_module_names:
                continue
            if any(_matches_module(candidate, module) for module in allowed_modules):
                continue
            violations.append(f"{format_location(source.path, statement.line)}（匯入 {candidate}）")
    return violations


def _module_and_parents(name: str) -> list[str]:
    """列出模組本身與它所有的上層套件：a.b.c 會得到 a、a.b、a.b.c。

    匯入子模組時，Python 也會先載入上層套件的 __init__.py，所以展開匯入鏈時要一併跟進。
    """
    parts = name.split(".")
    return [".".join(parts[: count + 1]) for count in range(len(parts))]


def format_import_chain(entry: str, hops: Sequence[ImportHop]) -> str:
    """把匯入鏈整理成一行說明：先列模組名稱的鏈，再列每一步 import 敘述的檔案與行號。

    例如 packager_app → packager.worker → extraction.naver（packager_app.py:8、packager/worker.py:12）。
    """
    names = " → ".join([entry, *(hop.imported for hop in hops)])
    locations = "、".join(format_location(hop.path, hop.line) for hop in hops)
    return f"{names}（{locations}）"


def walk_imports(entry: str, forbidden_modules: Iterable[str], sources: Iterable[SourceFile]) -> ImportWalk:
    """從入口模組出發，沿著 src 內部模組的匯入遞迴展開，找出匯入了禁止模組的地方。

    - 含寫在函式裡面的匯入；from a import b 的兩個候選（a 與 a.b）只要是 src 內的模組都會跟進。
    - 匯入子模組也代表載入它的上層套件，所以上層套件的 __init__.py 也會跟進。
    - 候選名稱等於禁止模組、或是它底下的子模組就算違規；違規的模組不再往下展開，只記下匯入鏈。
    - 同一個 import 敘述只回報一次；每個模組只展開一次，所以匯入循環不會讓展開停不下來。
    - 不在 sources 裡的模組（標準函式庫、第三方套件）不展開，只檢查它們是不是禁止模組。

    Args:
        entry: 入口模組名稱，例如 packager_app；找不到時直接讓測試失敗，不默默回傳空結果
        forbidden_modules: 匯入鏈不能出現的模組名稱，例如 extraction、playwright
        sources: 要展開的原始碼檔案

    Returns:
        ImportWalk: 能到達的 src 模組，以及每個違規匯入的一行說明
    """
    by_module = {source.module: source for source in sources}
    if entry not in by_module:
        raise AssertionError(f"src/ 底下找不到入口模組 {entry}，看守的掃描範圍或入口名稱可能寫錯了")
    forbidden = tuple(forbidden_modules)
    reached: dict[str, tuple[ImportHop, ...]] = {entry: ()}
    violations: list[str] = []
    queue = deque([entry])
    while queue:
        module = queue.popleft()
        source = by_module[module]
        for statement in find_imports(source):
            forbidden_hit = None
            for candidate in statement.candidates:
                if any(_matches_module(candidate, name) for name in forbidden):
                    forbidden_hit = forbidden_hit or candidate
                    continue
                for name in _module_and_parents(candidate):
                    if name in by_module and name not in reached:
                        reached[name] = (*reached[module], ImportHop(source.path, statement.line, name))
                        queue.append(name)
            if forbidden_hit is not None:
                hops = (*reached[module], ImportHop(source.path, statement.line, forbidden_hit))
                violations.append(format_import_chain(entry, hops))
    return ImportWalk(entry=entry, reached=reached, violations=violations)


def unexpected_modules(walk: ImportWalk, package: str, allowed: Collection[str]) -> list[str]:
    """找出匯入鏈走得到、屬於某個套件、卻不在允許清單裡的模組，每個模組各回一行說明

    這是「允許清單」式的看守：只有 allowed 列出的模組可以出現，其他同套件的模組一律算多出來的。
    和 walk_imports 的禁止清單不同，不必事先知道有哪些模組不能載入，之後新增的模組預設就會被抓到。

    套件本身與它底下所有層級的子模組都算屬於這個套件（routes 與 routes.jobs 都屬於 routes），
    名稱只是開頭相同的模組不算（routes_extra 不屬於 routes）。每一行說明的格式與 walk_imports 的違規說明相同，
    也是 format_import_chain 整理的完整匯入鏈，加上每一步 import 敘述的檔案與行號；
    鏈是 walk_imports 記下的第一條（最短的）到達該模組的匯入鏈。結果依模組名稱排序，失敗訊息才穩定。

    Args:
        walk: walk_imports 的展開結果
        package: 要看守的套件名稱，例如 routes
        allowed: 允許出現的模組名稱，例如 {"routes", "routes.jobs"}

    Returns:
        每個多出來的模組一行說明；沒有多出來的模組時是空清單
    """
    found = []
    for module in sorted(walk.reached):
        if not _matches_module(module, package) or module in allowed:
            continue
        found.append(format_import_chain(walk.entry, walk.reached[module]))
    return found


def _is_string(node: ast.AST) -> bool:
    """判斷語法節點是不是字串常數（f-string 裡的固定片段也是字串常數）。"""
    return isinstance(node, ast.Constant) and isinstance(node.value, str)


def _docstring_ids(tree: ast.Module) -> set[int]:
    """找出模組、類別、函式（含 async）的 docstring 節點，以 id 辨識，讓字串掃描略過它們。

    docstring 就是各自 body 的第一個敘述，而且它是一個只有字串常數的運算式。
    """
    ids = set()
    for node in ast.walk(tree):
        if not isinstance(node, _DOCSTRING_OWNERS) or not node.body:
            continue
        first = node.body[0]
        if isinstance(first, ast.Expr) and _is_string(first.value):
            ids.add(id(first.value))
    return ids


def string_constants(tree: ast.Module) -> list[tuple[int, str]]:
    """收集語法樹裡所有字串常數（含 f-string 的固定片段），排除 docstring，回傳（行號, 內容）。

    註解本來就不在語法樹裡，所以不會被收集到。
    """
    docstrings = _docstring_ids(tree)
    found = []
    for node in ast.walk(tree):
        if _is_string(node) and id(node) not in docstrings:
            found.append((node.lineno, node.value))
    return found


def botocore_violation_lines(source: SourceFile) -> list[int]:
    """找出檔案裡不被允許的 botocore 匯入，回傳行號。

    - storage/s3.py：任何 botocore 匯入都允許。
    - workers.py：只允許 botocore.config 與 botocore.exceptions（例如 from botocore.config import Config、
      import botocore.exceptions）。一個敘述裡只要有任何一個名稱不是這兩個模組或它們底下的名稱就算違規，
      所以 import botocore.config, botocore.session 會違規；
      from botocore import config 因為也會列出頂層的 botocore，同樣判為違規，請寫成 from botocore.config import。
    - 其他檔案：任何 botocore 匯入都違規。
    """
    if source.path == S3_CLIENT_FILE:
        return []
    lines = []
    for statement in find_imports(source):
        botocore_names = [name for name in statement.candidates if _matches_module(name, "botocore")]
        if not botocore_names:
            continue
        only_allowed_modules = all(
            any(_matches_module(name, allowed) for allowed in WORKERS_BOTOCORE_MODULES) for name in botocore_names
        )
        if source.path == WORKERS_FILE and only_allowed_modules:
            continue
        lines.append(statement.line)
    return lines


def _is_boto3_client(func: ast.expr) -> bool:
    """判斷被呼叫的對象是不是 boto3.client。"""
    if not isinstance(func, ast.Attribute) or func.attr != "client":
        return False
    return isinstance(func.value, ast.Name) and func.value.id == "boto3"


def _is_string_value(node: ast.expr, value: str) -> bool:
    """判斷語法節點是不是內容剛好等於 value 的字串常數。"""
    return isinstance(node, ast.Constant) and node.value == value


def s3_client_call_lines(tree: ast.Module) -> list[int]:
    """找出所有 boto3.client("s3") 呼叫的行號；服務名稱可以用位置參數或 service_name 關鍵字帶入。"""
    lines = []
    for node in ast.walk(tree):
        if not isinstance(node, ast.Call) or not _is_boto3_client(node.func):
            continue
        by_position = bool(node.args) and _is_string_value(node.args[0], "s3")
        by_keyword = any(kw.arg == "service_name" and _is_string_value(kw.value, "s3") for kw in node.keywords)
        if by_position or by_keyword:
            lines.append(node.lineno)
    return lines


def job_service_names_used(source: str) -> list[tuple[str, int]]:
    """找出原始碼從 jobs.service 用到的名稱，回傳（名稱, 行號）的清單，依行號與名稱排序

    只看語法樹，不執行程式。認得下面三種寫法，名稱一律記原本的名字，不記別名：
    - from jobs.service import X（含 as 別名）：記下 X，行號是 import 敘述的行號
    - from jobs import service（含 as 別名）之後的 alias.X：記下 X，行號是那個屬性存取的行號
    - import jobs.service（含 as 別名）之後的 jobs.service.X 或 alias.X：記下 X，行號同上
    另外，import jobs 之後的 jobs.service.X 也算。
    from jobs.service import * 與 from jobs import *（星號匯入）看不出帶進了哪些名稱，所以直接記下 *，行號是 import 敘述的行號；
    不把 from jobs import * 當成綁定了 service，檔案裡同名的區域變數才不會被誤認成 jobs.service。
    把模組指定給其他變數、或用 getattr 取用的寫法認不出來，這是這個看守的限制。

    Args:
        source (str): 要檢查的 Python 原始碼

    Returns:
        list[tuple[str, int]]: 用到的名稱與行號；沒有用到時是空清單
    """
    tree = ast.parse(source)
    # 直接從 jobs.service 匯入的名稱（原名）與行號，例如 from jobs.service import get
    names: list[tuple[str, int]] = []
    # 指到 jobs.service 模組的區域名稱，例如 from jobs import service as job_service 裡的 job_service
    service_module_names: set[str] = set()
    # 指到 jobs 套件的區域名稱，例如 import jobs 或 import jobs.service 不取別名時綁定的 jobs
    jobs_package_names: set[str] = set()
    for node in ast.walk(tree):
        if isinstance(node, ast.ImportFrom) and node.module == "jobs.service":
            names.extend((alias.name, node.lineno) for alias in node.names)
        elif isinstance(node, ast.ImportFrom) and node.module == "jobs":
            for alias in node.names:
                if alias.name == "*":
                    names.append(("*", node.lineno))
                elif alias.name == "service":
                    service_module_names.add(alias.asname or "service")
        elif isinstance(node, ast.Import):
            for alias in node.names:
                if alias.asname is not None:
                    if alias.name == "jobs.service":
                        service_module_names.add(alias.asname)
                    elif alias.name == "jobs":
                        jobs_package_names.add(alias.asname)
                elif alias.name == "jobs" or alias.name.startswith("jobs."):
                    jobs_package_names.add("jobs")
    for node in ast.walk(tree):
        if not isinstance(node, ast.Attribute):
            continue
        owner = node.value
        if isinstance(owner, ast.Name) and owner.id in service_module_names:
            names.append((node.attr, node.lineno))
        elif (
            isinstance(owner, ast.Attribute)
            and owner.attr == "service"
            and isinstance(owner.value, ast.Name)
            and owner.value.id in jobs_package_names
        ):
            names.append((node.attr, node.lineno))
    return sorted(names, key=lambda item: (item[1], item[0]))


class ArchitectureBoundaryTests(unittest.TestCase):
    """檢查 src/ 底下的每個 .py 檔都守住模組邊界；失敗時會列出違規的檔案與行號。"""

    def assert_no_violations(self, locations: list[str], rule: str, reason: str) -> None:
        """違規位置必須是空的；不是空的就以正體中文列出被違反的規則、原因與每個違規位置。"""
        if not locations:
            return
        header = f"違反模組邊界規則：{rule}"
        listing = "\n".join(f"  {location}" for location in sorted(locations))
        self.fail(f"{header}\n原因：{reason}\n違規位置：\n{listing}")

    def test_only_storage_s3_creates_s3_client(self):
        """S3 client 只能由 storage/s3.py 建立，其他模組不能自己呼叫 boto3.client("s3")。

        讀寫 S3 都集中在這一個出口，bucket 名稱與錯誤處理才不會散落在各個模組。
        """
        violations = []
        for source in load_sources():
            if source.path == S3_CLIENT_FILE:
                continue
            for line in s3_client_call_lines(source.tree):
                violations.append(format_location(source.path, line))
        self.assert_no_violations(
            violations,
            rule="只有 storage/s3.py 可以呼叫 boto3.client('s3')",
            reason="S3 要集中從 storage/s3.py 進出，其他模組自己建立 client 會讓設定與錯誤處理分散各處",
        )

    def test_only_storage_s3_and_workers_import_boto3(self):
        """只有 storage/s3.py 與 workers.py 可以匯入 boto3（任何匯入寫法都算）。

        storage/s3.py 負責 S3，workers.py 負責以 Lambda 派送背景工作，其他模組不該直接碰 AWS SDK。
        """
        violations = disallowed_importers("boto3", lambda path: path in BOTO3_IMPORT_FILES)
        self.assert_no_violations(
            violations,
            rule="只有 storage/s3.py 與 workers.py 可以匯入 boto3",
            reason="storage/s3.py 負責 S3，workers.py 負責呼叫 Lambda，其他模組不該直接碰 AWS SDK",
        )

    def test_botocore_imports_follow_allowed_files(self):
        """botocore 只有 storage/s3.py 可以隨意匯入，workers.py 只能匯入 botocore.config 與 botocore.exceptions，其他模組都不行。

        S3 的錯誤已在 storage/s3.py 轉成它自己的例外，其他模組不必也不該認得 botocore 的錯誤型別；
        workers.py 用 botocore.config 的 Config 設定 SDK 的重試與逾時，用 botocore.exceptions 依例外類別
        把逾時、連線錯誤與其他 AWS 錯誤包成 ServiceCallFailure（呼叫端不必認得 botocore 的例外），
        辨識節流仍用 client 自己的例外類別，其他 botocore 模組（例如 botocore.session）一律不能匯入。
        """
        violations = []
        for source in load_sources():
            for line in botocore_violation_lines(source):
                violations.append(format_location(source.path, line))
        self.assert_no_violations(
            violations,
            rule="只有 storage/s3.py 可以匯入 botocore，workers.py 例外，但只能匯入 botocore.config 與 botocore.exceptions",
            reason="S3 錯誤在 storage/s3.py 轉成自己的例外；workers.py 只用 Config 設定重試與逾時、分類呼叫失敗，其他模組不該認得 botocore",
        )

    def test_key_prefixes_are_only_defined_in_storage_keys(self):
        """以 jobs/ 或 packages/ 開頭的字串常數只能出現在 storage/keys.py。

        所有 S3 存放位置只在 storage/keys.py 定義一次，之後調整位置（例如 GitHub issue #72）只需要改那一處。
        以語法樹比對字串常數（含 f-string 的固定片段），模組、類別、函式的 docstring 與註解不算，
        所以文件裡提到路徑不會誤判。
        """
        violations = []
        for source in load_sources():
            if source.path == KEYS_FILE:
                continue
            for line, value in string_constants(source.tree):
                if value.startswith(KEY_PREFIXES):
                    violations.append(format_location(source.path, line))
        self.assert_no_violations(
            violations,
            rule="以 jobs/ 或 packages/ 開頭的字串只能出現在 storage/keys.py",
            reason="存放位置只在 storage/keys.py 定義一次，調整位置（例如 #72）時才只需要改一處",
        )

    def test_only_jobs_package_imports_jobs_repository(self):
        """只有 jobs/ 套件底下的模組可以匯入 jobs.repository。

        其他套件要取得任務一律經由 jobs.service，才不會繞過任務規則（例如 AI 任務的逾時收斂）。
        """
        violations = disallowed_importers("jobs.repository", lambda path: path.startswith("jobs/"))
        self.assert_no_violations(
            violations,
            rule="只有 jobs/ 套件底下的模組可以匯入 jobs.repository",
            reason="其他套件取得任務一律經由 jobs.service，才不會繞過任務規則（例如 AI 逾時收斂）",
        )

    def test_only_packager_package_imports_packager_repository(self):
        """只有 packager/ 套件底下的模組可以匯入 packager.repository。

        跨套件只經由對方的 service，之後打包拆成獨立服務時，需要改成跨服務呼叫的地方才會集中。
        """
        violations = disallowed_importers("packager.repository", lambda path: path.startswith("packager/"))
        self.assert_no_violations(
            violations,
            rule="只有 packager/ 套件底下的模組可以匯入 packager.repository",
            reason="跨套件只經由對方的 service，之後拆成獨立服務時，要改的呼叫點才會集中",
        )

    def test_only_repositories_import_storage(self):
        """只有 jobs/repository.py 與 packager/repository.py 可以匯入 storage（含 storage.s3、storage.keys）。

        匯入方向固定為 routes／worker → service → repository → storage，service 與入口不直接碰 S3。
        """
        violations = disallowed_importers("storage", lambda path: path in REPOSITORY_FILES)
        self.assert_no_violations(
            violations,
            rule="只有 jobs/repository.py 與 packager/repository.py 可以匯入 storage",
            reason="匯入方向固定為 routes／worker → service → repository → storage，service 不直接碰 S3",
        )

    def test_only_routes_and_the_service_entries_import_the_routes_package(self):
        """只有 routes/ 底下的模組與兩個服務入口（job_service_app.py、packager_app.py）可以匯入 routes 套件。

        匯入 routes 或它底下任何子模組的寫法都算（import routes.jobs as x、from routes import jobs、
        from routes.jobs import ...）。jobs/、packager/、storage/ 這些規則層與儲存層不碰 HTTP，
        HTTP 狀態碼與回應形狀只在路由層決定。只看各入口的匯入鏈擋不住這件事：
        例如 jobs/api.py 匯入 routes.jobs，它仍然在任務服務的允許清單裡，任務服務入口的檢查看不出異狀，
        所以匯入方向要另外以這條規則看守。
        """
        violations = disallowed_importers(
            "routes", lambda path: path.startswith("routes/") or path in ROUTES_ENTRY_FILES
        )
        self.assert_no_violations(
            violations,
            rule="只有 routes/ 底下的模組與 job_service_app.py、packager_app.py 可以匯入 routes 套件",
            reason="jobs/、packager/、storage/ 等規則層與儲存層不碰 HTTP，HTTP 狀態碼與回應形狀只在路由層決定；照片函式入口不服務任何路由，不匯入 routes；服務入口各自匯入自己的路由模組",
        )

    def test_only_routes_and_router_import_response_builder(self):
        """只有 routes/ 底下的模組與路由層的 router.py 可以匯入 response_builder。

        response_builder 組出 HTTP 回應（狀態碼、headers、CORS）。只有路由層（routes/ 與替兩個服務回應未知路由的 router.py）
        才負責 HTTP 回應；jobs/、packager/、storage/ 這些規則層與儲存層匯入它，
        就等於在規則裡決定 HTTP 狀態碼與回應形狀，路由層的對照就失去意義。
        三個入口都不直接匯入它：任務服務與打包服務的 HTTP 請求交給自己的路由模組（routes.jobs、routes.packages）組出回應，
        照片函式不服務任何 API 路由，也不回 HTTP 回應，所以三個入口都不在允許名單內。
        """
        violations = disallowed_importers(
            "response_builder", lambda path: path.startswith("routes/") or path in RESPONSE_BUILDER_ENTRY_FILES
        )
        self.assert_no_violations(
            violations,
            rule="只有 routes/ 底下的模組與 router.py 可以匯入 response_builder",
            reason="HTTP 狀態碼與回應形狀只在路由層（routes/ 與 router.py）決定，jobs/、packager/、storage/ 等規則層與儲存層不碰 HTTP，入口也不回 HTTP 回應",
        )

    # spectra-scenario: backend-image-packaging / Check the imports of both entries
    def test_packager_entry_loads_no_extraction_code_and_only_its_route_modules(self):
        """打包服務入口（packager_app）不載入擷取程式，也只載入自己的路由，檢查兩件事：

        1. 匯入鏈不能包含 extraction 或 playwright（禁止清單）。
        2. routes 套件底下只能有 routes 與 routes.packages（允許清單），
           任務服務的路由（routes.jobs）、之後新增的路由模組等其他模組都不能被載入。

        打包服務與原函式共用同一個映像，只換入口；它不載入擷取程式與 Playwright，冷啟動與記憶體才不必承擔它們。
        路由也一樣：打包服務只需要自己的路由，載入別的路由，就會把別的函式的路由一起帶進來。
        從 src/packager_app.py 出發，沿著 src 內部模組的匯入（含函式裡的匯入與上層套件的 __init__.py）遞迴展開，
        違反時失敗訊息會列出完整的匯入鏈與每一步的位置。
        """
        walk = walk_imports(PACKAGER_ENTRY_MODULE, PACKAGER_FORBIDDEN_MODULES, load_sources())
        self.assert_no_violations(
            walk.violations,
            rule="從 packager_app 出發的匯入鏈不能包含 extraction 或 playwright",
            reason="打包服務換入口的好處，建立在它不載入擷取程式與 Playwright 上；下面列出從入口到違規匯入的完整匯入鏈",
        )
        self.assert_no_violations(
            unexpected_modules(walk, "routes", PACKAGER_ALLOWED_ROUTE_MODULES),
            rule="從 packager_app 出發的匯入鏈，routes 底下只能有 routes 與 routes.packages",
            reason="打包服務只載入自己的路由，載入別的路由會把別的函式的路由一起帶進來；下面列出完整的匯入鏈",
        )

    # spectra-scenario: backend-photo-extraction / Check the imports of the photo function entry
    # spectra-scenario: backend-image-packaging / Check the imports of both entries
    def test_photo_entry_loads_no_route_response_storage_job_rule_or_packaging_code(self):
        """照片函式入口（app）只跑擷取 worker，匯入鏈不能包含路由、回應、儲存、任務規則與打包程式。

        不能出現的模組見 PHOTO_ENTRY_FORBIDDEN_MODULES：router、routes 與它底下的任何模組、request_body、
        response_builder、storage 與它底下的任何模組、jobs.service、jobs.repository，以及 packager 底下的任何模組。
        子模組也算，所以寫 routes 就擋下 routes.jobs、routes.packages，寫 storage 就擋下 storage.s3，寫 packager 就擋下 packager.service。

        照片函式不再服務任何 API 路由：收到的事件只有 worker 事件會被處理，其他事件一律忽略，
        所以它不需要路由器、路由模組、請求內容檢查與回應組裝。它也沒有 S3 設定與任何 S3 權限，
        匯入 storage 或任務儲存，一旦讀寫 S3，會因為沒有 S3_BUCKET_NAME 而指向正式儲存桶的預設名稱，在正式環境被 AWS 擋下。
        從 src/app.py 出發，沿著 src 內部模組的匯入（含函式裡的匯入與上層套件的 __init__.py）遞迴展開，
        違反時失敗訊息會列出違規的模組，以及完整的匯入鏈與每一步的位置。
        """
        walk = walk_imports(PHOTO_ENTRY_MODULE, PHOTO_ENTRY_FORBIDDEN_MODULES, load_sources())
        self.assert_no_violations(
            walk.violations,
            rule=(
                "從 app 出發的匯入鏈不能包含 router、routes 底下的任何模組、request_body、response_builder、"
                "storage、jobs.service、jobs.repository 或 packager 底下的任何模組"
            ),
            reason="照片函式只跑擷取 worker，不服務任何 API 路由，也沒有 S3 設定與權限；下面列出違規模組與完整的匯入鏈",
        )

    # spectra-scenario: backend-job-service / Check the imports of the job service entry
    def test_job_service_entry_loads_only_job_code(self):
        """任務服務入口（job_service_app）只載入任務相關的程式，檢查兩件事：

        1. 匯入鏈不能包含 extraction、packager 或 playwright（禁止清單）。
        2. routes 套件底下只能有 routes 與 routes.jobs（允許清單），
           打包服務的路由（routes.packages）、之後新增的路由模組等其他模組都不能被載入。

        任務服務負責任務的規則與儲存，擷取、打包與 Playwright 都不屬於它；把它們載入進來，
        任務服務就會帶著不相干的程式與 Playwright 一起冷啟動，各服務之間的邊界也會重新混在一起。
        路由也一樣：任務服務只需要自己的路由，載入別的路由，就會把別的函式的路由一起帶進來。
        從 src/job_service_app.py 出發，沿著 src 內部模組的匯入（含函式裡的匯入與上層套件的 __init__.py）遞迴展開，
        違反時失敗訊息會列出完整的匯入鏈與每一步的位置。
        """
        walk = walk_imports(JOB_SERVICE_ENTRY_MODULE, JOB_SERVICE_FORBIDDEN_MODULES, load_sources())
        self.assert_no_violations(
            walk.violations,
            rule="從 job_service_app 出發的匯入鏈不能包含 extraction、packager 或 playwright",
            reason="任務服務只載入任務程式，擷取、打包與 Playwright 都不屬於它；下面列出完整的匯入鏈",
        )
        self.assert_no_violations(
            unexpected_modules(walk, "routes", JOB_SERVICE_ALLOWED_ROUTE_MODULES),
            rule="從 job_service_app 出發的匯入鏈，routes 底下只能有 routes 與 routes.jobs",
            reason="任務服務只載入自己的路由，載入別的路由會把別的函式的路由一起帶進來；下面列出完整的匯入鏈",
        )

    # spectra-scenario: backend-image-packaging / Check the imports of the packaging service entry for job storage
    def test_packager_entry_does_not_import_job_storage(self):
        """打包服務入口（packager_app）的匯入鏈不能包含 jobs.service 或 jobs.repository。

        打包服務只經 jobs.client 向任務服務取得任務。若它直接載入任務規則（jobs.service）與任務儲存（jobs.repository），
        就能繞過任務服務讀寫 jobs/，任務規則（例如逾期收斂）也可能被略過。
        從 src/packager_app.py 出發，沿著 src 內部模組的匯入（含函式裡的匯入與上層套件的 __init__.py）遞迴展開，
        違反時失敗訊息會列出完整的匯入鏈與每一步的位置。
        """
        walk = walk_imports(PACKAGER_ENTRY_MODULE, PACKAGER_JOB_STORAGE_FORBIDDEN_MODULES, load_sources())
        self.assert_no_violations(
            walk.violations,
            rule="從 packager_app 出發的匯入鏈不能包含 jobs.service 或 jobs.repository",
            reason="打包服務只經 jobs.client 向任務服務取得任務，不能直接載入任務規則與任務儲存；下面列出完整的匯入鏈",
        )

    def test_job_api_does_not_import_the_regular_job_submission(self):
        """內部 API（jobs.api）的匯入鏈不能包含 jobs.submission。

        一般任務的提交流程（jobs.submission）經 jobs.api 呼叫 create 與 reject_dispatch，才會經過 jobs/api.py 的欄位檢查；
        jobs.api 反過來匯入它，兩個模組就會互相匯入而循環，內部 API 也不再只是「請求怎麼辨識、結果怎麼回報」。
        從 src/jobs/api.py 出發，沿著 src 內部模組的匯入（含函式裡的匯入與上層套件的 __init__.py）遞迴展開，
        違反時失敗訊息會列出完整的匯入鏈與每一步的位置。
        """
        walk = walk_imports(JOB_API_MODULE, JOB_API_FORBIDDEN_MODULES, load_sources())
        self.assert_no_violations(
            walk.violations,
            rule="從 jobs.api 出發的匯入鏈不能包含 jobs.submission",
            reason="提交流程經 jobs.api 呼叫任務操作，內部 API 不能反過來匯入它，否則兩個模組互相匯入；下面列出完整的匯入鏈",
        )

    def test_job_routes_submit_regular_jobs_only_through_the_submission_flow(self):
        """任務服務的 HTTP 路由檔（routes/jobs.py）自己不匯入 jobs.api、jobs.repository、workers 與 storage。

        POST /api/photos 的處理函式只檢查請求、呼叫 jobs.submission.submit_regular_job，再把結果轉成回應與紀錄；
        建立任務與派送擷取 worker 的流程都在 jobs.submission。路由檔直接匯入這些模組，就可能繞過內部 API 的欄位檢查，
        或自己呼叫 Lambda。只檢查這個檔案自己的匯入；從 jobs.service 能用的名稱，另由下一個測試看守。
        """
        violations = []
        for statement in find_imports(get_source(JOB_ROUTES_FILE)):
            for candidate in statement.candidates:
                if any(_matches_module(candidate, module) for module in JOB_ROUTES_FORBIDDEN_MODULES):
                    violations.append(format_location(JOB_ROUTES_FILE, statement.line))
                    break
        self.assert_no_violations(
            violations,
            rule="routes/jobs.py 不可以匯入 jobs.api、jobs.repository、workers 與 storage",
            reason="建立任務與派送擷取 worker 的流程都在 jobs.submission，路由檔直接匯入它們會繞過內部 API 的欄位檢查或自己呼叫 Lambda",
        )

    def test_job_routes_use_only_get_from_the_job_service(self):
        """routes/jobs.py 從 jobs.service 只能用 get，用到其他名稱（寫入函式）一律違規，違反時列出名稱與行號。

        狀態查詢（GET /api/jobs/{job_id}）直接呼叫 jobs.service.get，符合路由模組直接呼叫規則，這是唯一的例外。
        寫入函式（建立、派送、認領、寫回結果、保存 log）不能從路由直接呼叫：提交的欄位檢查只在 jobs/api.py，
        路由直接呼叫就會多出第二份檢查。用 ast 找出三種寫法（from jobs.service import X、from jobs import service 之後的
        alias.X、import jobs.service 之後的 jobs.service.X 或 alias.X）用到的名稱，不在 JOB_ROUTES_ALLOWED_JOB_SERVICE_NAMES
        裡的就是違規。
        """
        source_text = (SRC_DIR / JOB_ROUTES_FILE).read_text(encoding="utf-8")
        violations = [
            f"{format_location(JOB_ROUTES_FILE, line)}（用到 jobs.service.{name}）"
            for name, line in job_service_names_used(source_text)
            if name not in JOB_ROUTES_ALLOWED_JOB_SERVICE_NAMES
        ]
        self.assert_no_violations(
            violations,
            rule="routes/jobs.py 從 jobs.service 只能用 get（JOB_ROUTES_ALLOWED_JOB_SERVICE_NAMES）",
            reason="狀態查詢的規則只在 jobs.service.get；寫入函式要經 jobs/api.py 的欄位檢查，不能從路由直接呼叫，否則檢查就不只一份",
        )

    def test_extraction_package_imports_jobs_only_through_the_client(self):
        """擷取套件（extraction/ 底下的每個檔案）不能匯入 jobs.service、jobs.repository 或 storage，任務只經 jobs.client 讀寫。

        擷取 worker 只能經任務服務讀寫任務與保存 log，任務規則與 S3 的存放位置才只在任務服務那一側。
        照片函式沒有任何 jobs/* 的 S3 權限，擷取程式若還直接讀寫 jobs/，正式環境會被 S3 以 AccessDenied 擋下。
        照片函式入口整體不載入 jobs.service、jobs.repository 與 storage 的看守是
        test_photo_entry_loads_no_route_response_storage_job_rule_or_packaging_code（看匯入鏈），
        這裡只看守 extraction 這一層（看每個檔案直接匯入的位置）。
        每個檔案的 import 敘述都看，包括寫在函式裡的匯入，以及 from jobs import service、import jobs.service as x、
        import storage.s3 等寫法；違反時列出違規的檔案與行號。
        """
        violations = []
        for module in EXTRACTION_FORBIDDEN_MODULES:
            locations = disallowed_importers(module, lambda path: not path.startswith(EXTRACTION_PREFIX))
            violations.extend(f"{location}（匯入 {module}）" for location in locations)
        self.assert_no_violations(
            violations,
            rule="extraction/ 底下的檔案不能匯入 jobs.service、jobs.repository 或 storage",
            reason="擷取 worker 只經 jobs.client 讀寫任務與保存 log，不能直接碰任務規則與 S3，否則會繞過任務服務",
        )

    def test_job_client_imports_only_its_allowed_modules(self):
        """jobs/client.py 只能匯入 workers、helper、jobs.errors、data_models 與標準函式庫，包括寫在函式裡的匯入。

        照片函式與打包服務都載入這個檔案。兩個入口的匯入鏈看守只列出禁止的模組，匯入清單以外的模組
        （例如 blog_url 或之後新增的模組）抓不到，所以這裡以允許清單看守。
        """
        self.assert_no_violations(
            imports_outside_allowed(get_source(JOB_CLIENT_FILE), JOB_CLIENT_ALLOWED_MODULES),
            rule="jobs/client.py 只能匯入 workers、helper、jobs.errors、data_models 與標準函式庫",
            reason="照片函式與打包服務都載入 jobs.client，多匯入的模組會跟著進到兩支函式",
        )

    def test_job_store_package_has_no_python_files(self):
        """src 底下的 job_store 資料夾不能再有任何 .py 檔。

        job_store 已被 jobs、packager 與 storage 取代，留著舊檔會讓人誤用兩套存取方式。
        只檢查 .py 檔，不檢查資料夾是否存在：本機可能留著沒有被 git 追蹤的 __pycache__。
        """
        leftovers = []
        for file in sorted(JOB_STORE_DIR.rglob("*.py")):
            leftovers.append(file.relative_to(SRC_DIR).as_posix())
        self.assert_no_violations(
            leftovers,
            rule="src 底下的 job_store 資料夾不可以有任何 .py 檔",
            reason="job_store 已被 jobs、packager 與 storage 取代，留著舊檔會讓人誤用兩套存取方式",
        )


class ScanSanityTests(unittest.TestCase):
    """確認掃描本身有效：路徑寫錯或解析不到檔案時，上面的看守會因為沒東西可查而全部空轉通過，這裡要先擋下來。"""

    def test_scan_covers_expected_modules(self):
        """掃描結果必須包含看守規則直接點名的模組，且套件的 __init__.py 要以套件名稱收錄。"""
        modules = {source.module for source in load_sources()}
        expected = {
            "storage.s3",
            "storage.keys",
            "jobs.repository",
            "packager.repository",
            "workers",
            "packager",
            "packager_app",
            "app",
        }
        missing = sorted(expected - modules)
        message = f"掃描結果缺少這些模組：{missing}；src 路徑或掃描方式可能寫錯，其他看守會因此空轉通過"
        self.assertEqual(missing, [], message)

    def test_s3_client_rule_finds_storage_s3(self):
        """規則 1 必須在 storage/s3.py 剛好找到一次 boto3.client("s3")，確認判斷方式真的認得它。"""
        lines = s3_client_call_lines(get_source(S3_CLIENT_FILE).tree)
        message = "storage/s3.py 應該剛好有一次 boto3.client('s3')，沒找到代表判斷方式寫錯了"
        self.assertEqual(len(lines), 1, message)

    def test_key_prefix_rule_finds_storage_keys(self):
        """規則 4 必須在 storage/keys.py 找到以 jobs/ 與 packages/ 開頭的字串常數，確認字串掃描真的認得它們。"""
        values = [value for _, value in string_constants(get_source(KEYS_FILE).tree)]
        for prefix in KEY_PREFIXES:
            with self.subTest(prefix=prefix):
                matched = [value for value in values if value.startswith(prefix)]
                message = f"storage/keys.py 應該有以 {prefix} 開頭的字串常數，沒找到代表字串掃描寫錯了"
                self.assertTrue(matched, message)

    def test_packager_entry_walk_reaches_the_packaging_modules(self):
        """從 packager_app 展開匯入鏈時，要實際走到打包服務用到的模組，確認展開沒有空轉而讓上面的看守永遠通過。

        打包服務讀任務改經任務服務：匯入鏈要走到 jobs.client 與它匯入的 jobs.errors（再往上是 jobs 套件），
        不再走到 jobs.service 與 jobs.repository，所以這兩個模組不在清單裡。
        storage.s3 仍然走得到：打包自己的資料經 packager.repository 存取 S3。
        HTTP 路由也要走得到：打包服務自己的路由（routes.packages，回應組裝已併在裡面，不再有獨立的回應對照模組），
        以及它帶進來的 routes 套件、router、response_builder 與 request_body，確認路由的允許清單看守不是空轉。
        """
        walk = walk_imports(PACKAGER_ENTRY_MODULE, PACKAGER_FORBIDDEN_MODULES, load_sources())
        expected = {
            "packager_app",
            "packager.service",
            "packager.worker",
            "packager.repository",
            "jobs",
            "jobs.client",
            "jobs.errors",
            "workers",
            "storage.s3",
            "router",
            "routes",
            "routes.packages",
            "response_builder",
            "request_body",
        }
        missing = sorted(expected - walk.reached.keys())
        message = f"從 {PACKAGER_ENTRY_MODULE} 展開的匯入鏈沒有走到這些模組：{missing}；展開方式可能寫錯了"
        self.assertEqual(missing, [], message)

    def test_photo_entry_walk_reaches_the_photo_function_modules(self):
        """從 app 展開匯入鏈時，要實際走到照片函式用到的模組，確認展開沒有空轉而讓照片函式的看守永遠通過。

        照片函式只剩擷取 worker：入口走到 helper 與 workers（分派 worker 事件）；
        擷取 worker 的註冊走到 extraction.naver，再經兩層以上走到 jobs.client、jobs.errors（擷取 worker 只經任務服務讀寫任務）、
        blog_url 與 extraction.browser_cleanup，確認不是只展開了入口自己的匯入。
        照片函式不載入路由器（router）、路由模組（routes 底下的模組）、請求內容檢查（request_body）、回應組裝（response_builder）、
        S3 存取層（storage）、任務規則與任務儲存（jobs.service、jobs.repository）與打包程式（packager），
        所以這幾個模組不在清單裡；
        禁止載入它們的規則由 test_photo_entry_loads_no_route_response_storage_job_rule_or_packaging_code
        看守，這裡只確認清單裡的模組走得到，兩個看守都不是空轉。
        """
        walk = walk_imports(PHOTO_ENTRY_MODULE, PHOTO_ENTRY_FORBIDDEN_MODULES, load_sources())
        expected = {
            "app",
            "helper",
            "workers",
            "data_models",
            "extraction",
            "extraction.naver",
            "extraction.browser_cleanup",
            "jobs",
            "jobs.client",
            "jobs.errors",
            "blog_url",
        }
        missing = sorted(expected - walk.reached.keys())
        message = f"從 {PHOTO_ENTRY_MODULE} 展開的匯入鏈沒有走到這些模組：{missing}；展開方式可能寫錯了"
        self.assertEqual(missing, [], message)

    def test_job_service_entry_walk_reaches_the_job_modules(self):
        """從 job_service_app 展開匯入鏈時，要實際走到任務服務用到的模組，確認展開沒有空轉而讓任務服務的看守永遠通過。

        任務服務的入口經 jobs.api 走到 jobs.service 與 jobs.repository，再由 jobs.repository 走到 storage.s3；
        這幾層都要出現在結果裡，確認不是只展開了入口自己的匯入。
        HTTP 路由也要走得到：任務服務自己的路由（routes.jobs），
        以及它帶進來的 routes 套件、router 與 response_builder，確認路由的允許清單看守不是空轉。
        """
        walk = walk_imports(JOB_SERVICE_ENTRY_MODULE, JOB_SERVICE_FORBIDDEN_MODULES, load_sources())
        expected = {
            "job_service_app",
            "helper",
            "router",
            "routes",
            "routes.jobs",
            "response_builder",
            "jobs",
            "jobs.api",
            "jobs.service",
            "jobs.repository",
            "jobs.submission",
            "workers",
            "request_body",
            "blog_url",
            "storage.s3",
        }
        missing = sorted(expected - walk.reached.keys())
        message = f"從 {JOB_SERVICE_ENTRY_MODULE} 展開的匯入鏈沒有走到這些模組：{missing}；展開方式可能寫錯了"
        self.assertEqual(missing, [], message)

    def test_job_api_walk_reaches_the_job_rules(self):
        """從 jobs.api 展開匯入鏈時，要實際走到任務規則與儲存，確認展開沒有空轉而讓「jobs.api 不匯入 jobs.submission」永遠通過。

        內部 API 經 jobs.service 走到 jobs.repository，再走到 storage.s3，也走得到規則失敗的例外（jobs.errors）與共用的列舉（data_models）；
        這幾層都要出現在結果裡，確認不是只展開了入口自己的匯入。
        """
        walk = walk_imports(JOB_API_MODULE, JOB_API_FORBIDDEN_MODULES, load_sources())
        expected = {
            "jobs.api",
            "jobs",
            "jobs.service",
            "jobs.errors",
            "jobs.repository",
            "data_models",
            "helper",
            "storage.s3",
        }
        missing = sorted(expected - walk.reached.keys())
        message = f"從 {JOB_API_MODULE} 展開的匯入鏈沒有走到這些模組：{missing}；展開方式可能寫錯了"
        self.assertEqual(missing, [], message)

    def test_job_routes_file_is_scanned_and_imports_the_submission_flow(self):
        """routes/jobs.py 要掃得到，而且確實匯入 jobs.submission：確認「路由檔只經 jobs.submission 提交」的看守沒有因為路徑寫錯而空轉。"""
        candidates: set[str] = set()
        for statement in find_imports(get_source(JOB_ROUTES_FILE)):
            candidates.update(statement.candidates)
        self.assertIn("jobs.submission", candidates)

    def test_job_routes_file_uses_get_from_the_job_service(self):
        """routes/jobs.py 要真的從 jobs.service 用到 get，確認「只能用 get」的看守不是空轉。

        辨認方式寫錯、或路徑寫錯時，找不到任何用法，上面的看守就什麼都不查而通過，這裡先擋下來。
        """
        source_text = (SRC_DIR / JOB_ROUTES_FILE).read_text(encoding="utf-8")
        names = {name for name, _ in job_service_names_used(source_text)}
        self.assertIn(
            "get",
            names,
            "routes/jobs.py 應該從 jobs.service 用到 get，沒找到代表辨認方式寫錯了，只能用 get 的看守會因此空轉通過",
        )

    def test_extraction_scan_finds_the_worker_and_its_job_client_import(self):
        """擷取套件的檔案要掃得到，而且擷取 worker（extraction/naver.py）確實匯入 jobs.client。

        確認「擷取套件不碰任務規則與儲存」的看守沒有因為路徑寫錯而空轉：掃不到檔案，或認不出匯入，看守都會默默通過。
        """
        scanned = [source.path for source in load_sources() if source.path.startswith(EXTRACTION_PREFIX)]
        self.assertIn(
            "extraction/naver.py",
            scanned,
            "掃描結果沒有 extraction/naver.py，擷取套件的看守會因此空轉通過",
        )
        candidates: set[str] = set()
        for statement in find_imports(get_source("extraction/naver.py")):
            candidates.update(statement.candidates)
        self.assertIn(
            "jobs.client",
            candidates,
            "extraction/naver.py 應該匯入 jobs.client，沒找到代表匯入解析寫錯了，擷取套件的看守會因此空轉通過",
        )

    def test_job_client_scan_finds_its_real_imports(self):
        """jobs/client.py 掃得到，而且允許清單裡的四個模組都真的被它匯入。

        把允許清單換成空的，每個模組都要被列出來；列不出來代表匯入解析寫錯，或清單留著已經用不到的模組。
        """
        found = "\n".join(imports_outside_allowed(get_source(JOB_CLIENT_FILE), allowed_modules=()))
        for module in JOB_CLIENT_ALLOWED_MODULES:
            with self.subTest(module=module):
                # 模組名稱後面要接「.」或「）」，名稱只有開頭相同的模組（例如 helper_x）不算
                self.assertRegex(found, rf"匯入 {re.escape(module)}[.）]")

    def test_import_rules_find_real_importers(self):
        """各匯入規則要實際看得到目前程式裡的匯入，確認匯入解析沒有漏掉 from x import y 這種寫法。

        routes 與 response_builder 兩條方向規則也一樣：兩個服務入口各自用 import routes.xxx（含 as 別名）匯入自己的路由，都要找得到，
        否則方向規則會因為解析漏掉匯入而空轉，什麼違規都抓不到。
        """
        expected = {
            "boto3": {"storage/s3.py", "workers.py"},
            "botocore": {"storage/s3.py", "workers.py"},
            "jobs.repository": {"jobs/service.py"},
            # routes/jobs.py 只為狀態查詢的 get 而匯入 jobs.service，from jobs import service 的寫法也要找得到
            "jobs.service": {"routes/jobs.py"},
            "packager.repository": {"packager/service.py"},
            # 打包路由直接呼叫打包規則，不再經過內部 API
            "packager.service": {"routes/packages.py"},
            "storage": {"jobs/repository.py", "packager/repository.py"},
            # 兩個路由模組（routes/jobs.py、routes/packages.py）都不匯入 routes 套件：回應組裝已併在各自的模組裡，
            # 沒有共用的回應對照，所以 routes 套件只剩兩個服務入口匯入；照片函式入口不匯入它
            "routes": {
                "job_service_app.py",
                "packager_app.py",
            },
            # response_builder 由兩個路由模組與路由層的 router.py（回應未知路由的 404）匯入，照片函式入口不匯入它
            "response_builder": {
                "router.py",
                "routes/jobs.py",
                "routes/packages.py",
            },
        }
        for module, paths in expected.items():
            with self.subTest(module=module):
                found = {path for path, _ in importers_of(module)}
                message = f"{module} 應該至少被 {sorted(paths)} 匯入，掃描到的是 {sorted(found)}"
                self.assertLessEqual(paths, found, message)


class ScanHelperTests(unittest.TestCase):
    """用小段的程式碼確認掃描用的輔助函式行為正確，不依賴真正的 src。"""

    def test_import_walk_reports_the_full_chain_of_an_indirect_import(self):
        """間接匯入也抓得到：違規訊息列出完整的匯入鏈，以及每一步 import 敘述的檔案與行號。"""
        sources = build_sources(
            {
                "entry.py": "import middle",
                "middle.py": "\nfrom deep import leaf",
                "deep/__init__.py": "",
                "deep/leaf.py": "import extraction.naver",
                "extraction/__init__.py": "",
                "extraction/naver.py": "",
            }
        )
        walk = walk_imports("entry", ("extraction", "playwright"), sources)
        expected = ["entry → middle → deep.leaf → extraction.naver（entry.py:1、middle.py:2、deep/leaf.py:1）"]
        self.assertEqual(walk.violations, expected)

    def test_import_walk_follows_from_imports_of_submodules(self):
        """from 套件 import 子模組 也會跟進子模組，第三方的 playwright 匯入同樣算違規。"""
        sources = build_sources(
            {
                "entry.py": "from pkg import sub",
                "pkg/__init__.py": "",
                "pkg/sub.py": "from playwright.sync_api import sync_playwright",
            }
        )
        walk = walk_imports("entry", ("extraction", "playwright"), sources)
        self.assertEqual(walk.violations, ["entry → pkg.sub → playwright.sync_api（entry.py:1、pkg/sub.py:1）"])

    def test_import_walk_follows_the_parent_package_init(self):
        """匯入子模組也代表載入上層套件的 __init__.py：違規藏在上層套件裡也抓得到。"""
        sources = build_sources(
            {
                "entry.py": "import pkg.sub",
                "pkg/__init__.py": "import playwright",
                "pkg/sub.py": "",
            }
        )
        walk = walk_imports("entry", ("extraction", "playwright"), sources)
        self.assertEqual(walk.violations, ["entry → pkg → playwright（entry.py:1、pkg/__init__.py:1）"])

    def test_import_walk_matches_dotted_forbidden_modules(self):
        """禁止的模組名稱帶點（packager.worker）時，各種匯入寫法都抓得到；同一個套件底下的其他模組不受影響。"""
        package_files = {"packager/__init__.py": "", "packager/client.py": ""}
        forbidden = ("packager.worker", "packager.service")
        cases = [
            ("import packager.worker", ["entry → packager.worker（entry.py:1）"]),
            ("from packager import worker", ["entry → packager.worker（entry.py:1）"]),
            ("from packager.service import request_package", ["entry → packager.service（entry.py:1）"]),
            ("from packager import service as package_service", ["entry → packager.service（entry.py:1）"]),
            ("from packager import client", []),
            ("import packager.client", []),
            ("import packager.service_extra", []),
        ]
        for code, expected in cases:
            with self.subTest(code=code):
                sources = build_sources({"entry.py": code, **package_files})
                walk = walk_imports("entry", forbidden, sources)
                self.assertEqual(walk.violations, expected)

    def test_import_walk_matches_every_module_the_photo_entry_must_not_import(self):
        """照片函式入口的禁止清單（PHOTO_ENTRY_FORBIDDEN_MODULES）各種匯入寫法都抓得到，子模組也算。

        確認照片函式入口的看守不是空轉：路由器（router）、routes 套件本身與它底下的任何模組、
        請求內容檢查（request_body）、回應組裝（response_builder）、storage 套件本身與它底下的任何模組、
        任務規則（jobs.service）、任務儲存（jobs.repository）、packager 套件本身與它底下的任何模組，
        直接匯入、from 套件 import 子模組、取別名的匯入都要抓到，違規訊息列出違規的模組。
        from routes import jobs 這類寫法，第一個符合禁止清單的名稱是套件本身，所以訊息列出的模組是 routes。
        jobs.client、jobs.errors、workers、helper 是擷取 worker 合法使用的模組，
        名稱只是開頭相同的模組（routes_extra、router_extra、storage_extra、request_body_extra、packager_app）
        也不是禁止的模組，都不能被誤判。
        """
        package_files = {
            "helper.py": "",
            "workers.py": "",
            "jobs/__init__.py": "",
            "jobs/client.py": "",
            "jobs/errors.py": "",
            "jobs/service.py": "",
            "jobs/repository.py": "",
            "packager/__init__.py": "",
            "packager/client.py": "",
            "packager/repository.py": "",
            "packager/service.py": "",
            "packager/worker.py": "",
            "packager_app.py": "",
            "request_body.py": "",
            "request_body_extra.py": "",
            "response_builder.py": "",
            "router.py": "",
            "router_extra.py": "",
            "routes/__init__.py": "",
            "routes/jobs.py": "",
            "routes/packages.py": "",
            "routes_extra.py": "",
            "storage/__init__.py": "",
            "storage/s3.py": "",
            "storage/keys.py": "",
            "storage_extra.py": "",
        }
        cases = [
            ("import router", ["entry → router（entry.py:1）"]),
            ("from router import extract_route_info", ["entry → router（entry.py:1）"]),
            ("import routes", ["entry → routes（entry.py:1）"]),
            ("import routes.jobs", ["entry → routes.jobs（entry.py:1）"]),
            ("import routes.packages", ["entry → routes.packages（entry.py:1）"]),
            ("from routes import jobs", ["entry → routes（entry.py:1）"]),
            ("from routes.jobs import handle_http_event", ["entry → routes.jobs（entry.py:1）"]),
            ("import request_body", ["entry → request_body（entry.py:1）"]),
            ("from request_body import read_request_body", ["entry → request_body（entry.py:1）"]),
            ("import response_builder", ["entry → response_builder（entry.py:1）"]),
            ("from response_builder import build_response", ["entry → response_builder（entry.py:1）"]),
            ("import storage", ["entry → storage（entry.py:1）"]),
            ("import storage.s3", ["entry → storage.s3（entry.py:1）"]),
            ("import storage.s3 as s3", ["entry → storage.s3（entry.py:1）"]),
            ("from storage import s3", ["entry → storage（entry.py:1）"]),
            ("from storage.keys import job_results_key", ["entry → storage.keys（entry.py:1）"]),
            ("import jobs.service", ["entry → jobs.service（entry.py:1）"]),
            ("import jobs.service as job_service", ["entry → jobs.service（entry.py:1）"]),
            ("from jobs import service", ["entry → jobs.service（entry.py:1）"]),
            ("from jobs.service import get", ["entry → jobs.service（entry.py:1）"]),
            ("import jobs.repository", ["entry → jobs.repository（entry.py:1）"]),
            ("from jobs import repository", ["entry → jobs.repository（entry.py:1）"]),
            ("import packager", ["entry → packager（entry.py:1）"]),
            ("import packager.service", ["entry → packager.service（entry.py:1）"]),
            ("import packager.worker", ["entry → packager.worker（entry.py:1）"]),
            ("import packager.repository", ["entry → packager.repository（entry.py:1）"]),
            ("import packager.client", ["entry → packager.client（entry.py:1）"]),
            ("from packager.service import request_package", ["entry → packager.service（entry.py:1）"]),
            ("from packager import worker", ["entry → packager（entry.py:1）"]),
            ("import helper", []),
            ("import workers", []),
            ("import jobs", []),
            ("import jobs.client", []),
            ("from jobs import client, errors", []),
            ("import routes_extra", []),
            ("import router_extra", []),
            ("import storage_extra", []),
            ("import request_body_extra", []),
            ("import packager_app", []),
        ]
        for code, expected in cases:
            with self.subTest(code=code):
                sources = build_sources({"entry.py": code, **package_files})
                walk = walk_imports("entry", PHOTO_ENTRY_FORBIDDEN_MODULES, sources)
                self.assertEqual(walk.violations, expected)

    def test_import_walk_finds_imports_inside_functions(self):
        """寫在函式裡面的匯入也算：它會在函式被呼叫時載入，一樣不能出現在打包服務的匯入鏈。"""
        sources = build_sources({"entry.py": "def run():\n    import playwright\n"})
        walk = walk_imports("entry", ("extraction", "playwright"), sources)
        self.assertEqual(walk.violations, ["entry → playwright（entry.py:2）"])

    def test_import_walk_resolves_relative_imports(self):
        """相對匯入要先解析成絕對名稱再展開：from . import b 跟進同套件的 b，from .. import x 跟進上一層的 x。"""
        sources = build_sources(
            {
                "entry.py": "from pkg import a",
                "pkg/__init__.py": "",
                "pkg/a.py": "from . import b",
                "pkg/b.py": "from .. import extraction",
                "extraction/__init__.py": "",
            }
        )
        walk = walk_imports("entry", ("extraction", "playwright"), sources)
        self.assertEqual(walk.violations, ["entry → pkg.a → pkg.b → extraction（entry.py:1、pkg/a.py:1、pkg/b.py:1）"])

    def test_import_walk_returns_nothing_without_violations(self):
        """沒有違規時回傳空清單；名稱只是開頭相同的模組不算違規，標準函式庫與不在 src 的模組不展開。"""
        sources = build_sources(
            {
                "entry.py": "import json\nimport extractionx\nfrom playwrightx import page\nimport helper",
                "helper.py": "import os",
            }
        )
        walk = walk_imports("entry", ("extraction", "playwright"), sources)
        self.assertEqual(walk.violations, [])
        self.assertEqual(set(walk.reached), {"entry", "helper"})

    def test_import_walk_terminates_on_import_cycles(self):
        """模組互相匯入時，每個模組只展開一次，展開會結束，違規仍然抓得到。"""
        sources = build_sources(
            {
                "entry.py": "import a",
                "a.py": "import b",
                "b.py": "import a\nimport playwright",
            }
        )
        walk = walk_imports("entry", ("extraction", "playwright"), sources)
        self.assertEqual(set(walk.reached), {"entry", "a", "b"})
        self.assertEqual(walk.violations, ["entry → a → b → playwright（entry.py:1、a.py:1、b.py:2）"])

    def test_import_walk_rejects_an_unknown_entry(self):
        """找不到入口模組時直接讓測試失敗，不能因為沒東西可展開就默默通過。"""
        with self.assertRaises(AssertionError):
            walk_imports("missing_entry", ("playwright",), build_sources({"entry.py": ""}))

    def test_unexpected_modules_reports_a_route_module_outside_the_allowed_list(self):
        """入口直接匯入允許清單以外的路由模組（routes.packages）時抓得到，說明含完整匯入鏈與 import 敘述的檔案與行號。"""
        sources = build_sources(
            {
                "job_service_app.py": "import routes.jobs\nimport routes.packages",
                "routes/__init__.py": "",
                "routes/jobs.py": "",
                "routes/packages.py": "",
            }
        )
        walk = walk_imports("job_service_app", JOB_SERVICE_FORBIDDEN_MODULES, sources)
        found = unexpected_modules(walk, "routes", JOB_SERVICE_ALLOWED_ROUTE_MODULES)
        self.assertEqual(found, ["job_service_app → routes.packages（job_service_app.py:2）"])

    def test_unexpected_modules_reports_a_route_module_imported_through_an_allowed_one(self):
        """允許的路由模組又去匯入別的路由模組（間接匯入）時一樣抓得到，匯入鏈列出每一步的檔案與行號。"""
        sources = build_sources(
            {
                "job_service_app.py": "import routes.jobs",
                "routes/__init__.py": "",
                "routes/jobs.py": "\nfrom routes import packages",
                "routes/packages.py": "",
            }
        )
        walk = walk_imports("job_service_app", JOB_SERVICE_FORBIDDEN_MODULES, sources)
        found = unexpected_modules(walk, "routes", JOB_SERVICE_ALLOWED_ROUTE_MODULES)
        expected = ["job_service_app → routes.jobs → routes.packages（job_service_app.py:1、routes/jobs.py:2）"]
        self.assertEqual(found, expected)

    def test_unexpected_modules_is_empty_when_only_allowed_route_modules_are_imported(self):
        """入口只匯入允許清單裡的路由模組（routes.jobs，以及它帶進來的 routes 套件）時，回傳空清單。

        打包路由檔案就在 src 裡但沒有被匯入，也不會被當成多出來的模組。
        """
        sources = build_sources(
            {
                "job_service_app.py": "import routes.jobs",
                "routes/__init__.py": "",
                "routes/jobs.py": "",
                "routes/packages.py": "",
            }
        )
        walk = walk_imports("job_service_app", JOB_SERVICE_FORBIDDEN_MODULES, sources)
        self.assertEqual(unexpected_modules(walk, "routes", JOB_SERVICE_ALLOWED_ROUTE_MODULES), [])

    def test_unexpected_modules_ignores_modules_of_other_packages(self):
        """只看指定的套件：名稱只是開頭相同的模組（routes_extra）與其他套件的模組不算，多個多出來的模組依名稱排序。"""
        sources = build_sources(
            {
                "entry.py": "import routes.zeta\nimport routes.alpha\nimport routes_extra\nimport other",
                "routes/__init__.py": "",
                "routes/zeta.py": "",
                "routes/alpha.py": "",
                "routes_extra.py": "",
                "other.py": "",
            }
        )
        walk = walk_imports("entry", ("playwright",), sources)
        found = unexpected_modules(walk, "routes", {"routes"})
        self.assertEqual(found, ["entry → routes.alpha（entry.py:2）", "entry → routes.zeta（entry.py:1）"])

    def test_module_names_follow_path(self):
        """模組名稱由路徑推得：一般檔案是點分隔的路徑，套件的 __init__.py 是套件名稱，最上層檔案沒有所在套件。"""
        cases = [
            ("jobs/repository.py", "jobs.repository", "jobs"),
            ("packager/__init__.py", "packager", "packager"),
            ("workers.py", "workers", ""),
        ]
        for path, module, package in cases:
            with self.subTest(path=path):
                source = build_source(path, "")
                self.assertEqual((source.module, source.package), (module, package))

    def test_imports_list_candidate_modules(self):
        """import a.b 只列 a.b；from a import b 同時列 a 與 a.b，因為 b 可能是子模組。"""
        lines = [
            "import boto3.session",
            "from storage import keys, s3",
            "from botocore.exceptions import ClientError",
        ]
        statements = find_imports(build_source("app.py", "\n".join(lines)))
        found = {statement.line: statement.candidates for statement in statements}
        self.assertEqual(found[1], ("boto3.session",))
        self.assertEqual(found[2], ("storage", "storage.keys", "storage.s3"))
        self.assertEqual(found[3], ("botocore.exceptions", "botocore.exceptions.ClientError"))

    def test_relative_imports_resolve_to_absolute_names(self):
        """相對匯入要依檔案所在的套件解析成絕對名稱：from . 是自己的套件，from .. 往上一層。"""
        lines = [
            "from . import repository",
            "from .base import Base",
            "from .. import helper",
        ]
        statements = find_imports(build_source("jobs/service.py", "\n".join(lines)))
        found = {statement.line: statement.candidates for statement in statements}
        self.assertEqual(found[1], ("jobs", "jobs.repository"))
        self.assertEqual(found[2], ("jobs.base", "jobs.base.Base"))
        self.assertEqual(found[3], ("helper",))

    def test_module_matching_accepts_only_same_or_child_modules(self):
        """等於該模組或是它底下的子模組才算匯入；名稱只是開頭相同的另一個模組不算。"""
        cases = [
            ("boto3", "boto3", True),
            ("boto3.session", "boto3", True),
            ("boto3x", "boto3", False),
            ("jobs.repository.Store", "jobs.repository", True),
            ("jobs.repository_extra", "jobs.repository", False),
            ("jobs", "jobs.repository", False),
        ]
        for candidate, module, expected in cases:
            with self.subTest(candidate=candidate, module=module):
                self.assertEqual(_matches_module(candidate, module), expected)

    def test_allowed_import_scan_reports_only_modules_outside_the_list(self):
        """允許清單以外的模組每種匯入寫法都抓得到；清單裡的模組、它的子模組與標準函式庫不算違規。"""
        cases = [
            ("from jobs import service", ["jobs/client.py:1（匯入 jobs.service）"]),
            ("from . import service", ["jobs/client.py:1（匯入 jobs.service）"]),
            ("from jobs import *", ["jobs/client.py:1（匯入 jobs）"]),
            ("import storage.s3", ["jobs/client.py:1（匯入 storage.s3）"]),
            ("def run():\n    import boto3", ["jobs/client.py:2（匯入 boto3）"]),
            ("import json, blog_url", ["jobs/client.py:1（匯入 blog_url）"]),
            ("import workers_extra", ["jobs/client.py:1（匯入 workers_extra）"]),
            ("from jobs import errors", []),
            ("from .errors import JobNotFoundError", []),
            ("from workers import invoke_sync", []),
            ("import helper", []),
            ("from collections.abc import Callable", []),
            ("from json import *", []),
        ]
        for code, expected in cases:
            with self.subTest(code=code):
                source = build_source(JOB_CLIENT_FILE, code)
                self.assertEqual(imports_outside_allowed(source, JOB_CLIENT_ALLOWED_MODULES), expected)

    def test_string_scan_skips_docstrings_but_keeps_fstring_parts(self):
        """字串掃描要排除模組、類別、函式（含 async）的 docstring，但保留一般字串與 f-string 的固定片段。"""
        lines = [
            "'''jobs/module'''",
            "class A:",
            "    '''jobs/class'''",
            "def f():",
            "    '''packages/function'''",
            "    return 'jobs/value'",
            "async def g():",
            "    '''packages/async'''",
            "    return f'packages/{name}/x'",
        ]
        tree = build_source("sample.py", "\n".join(lines)).tree
        values = {value for _, value in string_constants(tree)}
        self.assertEqual(values, {"jobs/value", "packages/", "/x"})

    def test_botocore_rule_allows_only_expected_imports(self):
        """storage/s3.py 可匯入任何 botocore；workers.py 只能匯入 botocore.config 與 botocore.exceptions；其他檔案都不行。"""
        cases = [
            ("storage/s3.py", "from botocore.exceptions import ClientError", []),
            ("storage/s3.py", "import botocore", []),
            ("workers.py", "from botocore.config import Config", []),
            ("workers.py", "import botocore.config", []),
            ("workers.py", "from botocore.exceptions import ClientError", []),
            ("workers.py", "import botocore.exceptions", []),
            ("workers.py", "from botocore.exceptions import ClientError, ReadTimeoutError", []),
            ("workers.py", "import botocore.config, botocore.exceptions", []),
            ("workers.py", "import botocore", [1]),
            ("workers.py", "from botocore import exceptions", [1]),
            ("workers.py", "from botocore import config", [1]),
            ("workers.py", "import botocore.session", [1]),
            ("workers.py", "from botocore.session import get_session", [1]),
            ("workers.py", "import botocore.config, botocore.session", [1]),
            ("workers.py", "import boto3\nfrom botocore.config import Config\nimport botocore.session", [3]),
            ("workers.py", "from botocore.exceptions import ClientError\nimport botocore.session", [2]),
            ("jobs/service.py", "from botocore.config import Config", [1]),
            ("jobs/client.py", "from botocore.exceptions import ClientError", [1]),
            ("packager/service.py", "from botocore.exceptions import ClientError", [1]),
            ("app.py", "import botocore", [1]),
            ("app.py", "import boto3\nimport botocorex", []),
        ]
        for path, code, expected in cases:
            with self.subTest(path=path, code=code):
                self.assertEqual(botocore_violation_lines(build_source(path, code)), expected)

    def test_s3_client_scan_matches_only_boto3_s3_client(self):
        """只有服務名稱是 s3 的 boto3.client 呼叫算數（位置參數或 service_name 都可以），其他呼叫不能誤判。"""
        lines = [
            "import boto3",
            "a = boto3.client('s3')",
            "b = boto3.client(service_name='s3')",
            "c = boto3.client('lambda')",
            "d = other.client('s3')",
            "e = boto3.resource('s3')",
        ]
        tree = build_source("sample.py", "\n".join(lines)).tree
        self.assertEqual(s3_client_call_lines(tree), [2, 3])

    def test_job_service_names_finds_every_way_of_reaching_the_job_service(self):
        """用到 jobs.service 的寫法都抓得到：名稱記原名，行號是用到的那一行。"""
        cases = [
            ("from jobs import service as job_service\njob_service.create_submission()", [("create_submission", 2)]),
            ("from jobs.service import create_submission", [("create_submission", 1)]),
            ("from jobs.service import claim as take", [("claim", 1)]),
            ("import jobs.service\njobs.service.reject_dispatch()", [("reject_dispatch", 2)]),
            ("import jobs.service as rules\nrules.claim()", [("claim", 2)]),
            ("import jobs\njobs.service.fail_claimed(job_id)", [("fail_claimed", 2)]),
            ("from jobs import *", [("*", 1)]),
            # 星號匯入本身就是違規，之後同名的區域變數不再另外算一筆
            ("from jobs import *\nservice = build()\nservice.claim()", [("*", 1)]),
            ("from jobs.service import *", [("*", 1)]),
        ]
        for source, expected in cases:
            with self.subTest(source=source):
                self.assertEqual(job_service_names_used(source), expected)

    def test_job_service_get_alone_is_not_a_violation(self):
        """只有 job_service.get(job_id) 時不算違規：get 在允許清單裡，routes/jobs.py 的狀態查詢就是這樣寫的。"""
        source = "from jobs import service as job_service\n\ndef handler(job_id):\n    return job_service.get(job_id)\n"
        names = job_service_names_used(source)
        self.assertEqual(names, [("get", 4)])
        violations = [name for name, _ in names if name not in JOB_ROUTES_ALLOWED_JOB_SERVICE_NAMES]
        self.assertEqual(violations, [])

    def test_job_service_write_function_is_a_violation(self):
        """job_service.create_submission(...) 是違規：名稱不在允許清單裡，違反時能列出名稱與行號。"""
        source = "from jobs import service as job_service\njob_service.create_submission(job_id)\n"
        names = job_service_names_used(source)
        violations = [(name, line) for name, line in names if name not in JOB_ROUTES_ALLOWED_JOB_SERVICE_NAMES]
        self.assertEqual(violations, [("create_submission", 2)])


if __name__ == "__main__":
    unittest.main()
