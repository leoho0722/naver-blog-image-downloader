"""看守建置設定一致性的測試共用內容：檔案路徑、讀檔函式，以及多個主題都會用到的解析函式與錯誤訊息原因。

Dockerfile、pyproject.toml、.python-version 與 uv.lock 各自寫了版本，必須互相對得上；repo 根目錄 Dev Container 的 Dockerfile（.devcontainer/Dockerfile）也寫了 uv 的版本。
這幾個檔案各自寫著同一件事的版本。只改其中一處、忘了改另一處時，建置出來的映像就會和 CI 的環境不一致，
而且不會立刻出錯，要等到部署後才發現。

檢查依主題分在三個測試檔，這個模組只放它們共用的部分。檔名不以 test_ 開頭，unittest 不會把它當成測試檔來執行：
- test_build_config_dockerfile.py：Dockerfile 與映像（基底映像、uv 映像、映像摘要、UV_PYTHON、入口點、預先編譯），以及 Dev Container 的 uv 映像。
- test_build_config_versions.py：Python 與 uv 版本、依賴固定版本、uv.lock 記錄的專案版號。
- test_build_config_ruff.py：Ruff 設定看守（不安全的修正、extend、另外的設定檔、預設排除清單與 Ruff 版本）。

這些測試只用標準函式庫，從各檔案的文字取出版本再互相比對。
找不到、格式不對或有重複時一律以 ValueError 大聲失敗，不會因為「找不到」而默默通過。
"""

import pathlib
import re
import tomllib

# BACKEND_DIR 是 apps/backend 資料夾，Dockerfile、pyproject.toml、.python-version 與 uv.lock 都放在這裡。
BACKEND_DIR = pathlib.Path(__file__).resolve().parent.parent

# DOCKERFILE 是 Lambda 映像的建置檔路徑。
DOCKERFILE = BACKEND_DIR / "Dockerfile"

# DEVCONTAINER_DOCKERFILE 是 Dev Container 映像的建置檔路徑；apps/backend 往上兩層（依序經過 apps、repo 根目錄）就是 repo 根目錄。
# 開發時在 Dev Container 裡執行 uv，它的 uv 映像必須和 Lambda 映像的相同。
DEVCONTAINER_DOCKERFILE = BACKEND_DIR.parent.parent / ".devcontainer" / "Dockerfile"

# PYPROJECT 是專案設定檔 pyproject.toml 的路徑。
PYPROJECT = BACKEND_DIR / "pyproject.toml"

# PYTHON_VERSION_FILE 是 .python-version 的路徑，它是整個後端「用哪個 Python 次版本」的唯一依據。
PYTHON_VERSION_FILE = BACKEND_DIR / ".python-version"

# UV_LOCK 是 uv 鎖定檔 uv.lock 的路徑，裡面除了依賴套件的版本，也記錄了專案本身的版號。
UV_LOCK = BACKEND_DIR / "uv.lock"

# PLAYWRIGHT_PIN_REASON 說明 Playwright 為什麼必須在 pyproject.toml 固定版本，會附在錯誤訊息後面。
PLAYWRIGHT_PIN_REASON = (
    "映像裡預先裝好的瀏覽器版本是跟著 Dockerfile 的 Playwright 基底映像走的，"
    "Playwright 沒有固定版本，就可能裝到和瀏覽器對不上的版本。"
)

# UV_PIN_REASON 說明 uv 為什麼必須在 pyproject.toml 的 required-version 固定版本，會附在錯誤訊息後面。
UV_PIN_REASON = "CI 與 Dockerfile 用的 uv 必須是同一個版本，沒有固定版本就無法和 Dockerfile 的 uv 映像比對。"

# _PYTHON_MINOR 比對只有「主版號.次版號」的版本格式（例如 3.12），用來檢查 .python-version。
_PYTHON_MINOR = re.compile(r"\d+\.\d+")


def _pinned_version(requirement, name, *, reason=""):
    """從 'name==X.Y.Z' 這種固定版本的項目取出 X.Y.Z；名稱不符或沒有固定版本時丟出 ValueError，reason 會附在訊息後面。"""
    match = re.fullmatch(rf"\s*{re.escape(name)}\s*==\s*(\d+\.\d+\.\d+)\s*", requirement, re.IGNORECASE)
    if match is None:
        raise ValueError(
            f"「{requirement.strip()}」不是 {name}==X.Y.Z 這種固定版本。"
            f"請在 pyproject.toml 用 == 固定成完整的三段版本號，不要用 >=、~= 或省略版本。{reason}"
        )
    return match.group(1)


def _find_requirement(dependencies, name, *, location="pyproject.toml 的 [project].dependencies"):
    """在依賴清單中找出名稱為 name 的項目；必須剛好一個，沒有或多於一個時丟出 ValueError，location 是訊息裡說明這份清單在哪裡的文字。"""
    # 名稱後面不能緊接著套件名稱的字元，才不會把 playwright-stealth 這類名字相近的套件誤認為 playwright。
    name_pattern = re.compile(rf"\s*{re.escape(name)}(?![A-Za-z0-9._-])", re.IGNORECASE)
    found = [dependency for dependency in dependencies if name_pattern.match(dependency)]
    if len(found) != 1:
        raise ValueError(f"{location} 必須剛好有一個 {name}，但實際找到 {len(found)} 個。")
    return found[0]


def _uv_required_version(required_version):
    """從 required-version（例如 ==0.13.10）取出 uv 的固定版本；不是 ==X.Y.Z 時丟出 ValueError。"""
    # required-version 只寫版本條件、不含名稱，所以先補上 uv 再交給 _pinned_version 檢查。
    return _pinned_version(f"uv{required_version}", "uv", reason=UV_PIN_REASON)


def _python_version_file_value(text):
    """從 .python-version 的內容取出版本；去掉前後空白後必須是 X.Y，否則丟出 ValueError。"""
    value = text.strip()
    if _PYTHON_MINOR.fullmatch(value) is None:
        raise ValueError(f".python-version 的內容「{value}」格式不對，必須是只有主版號與次版號的 X.Y（例如 3.12）。")
    return value


def _toml_value(data, *path):
    """依序用 path 走進 pyproject.toml 解析後的內容取值；任何一層不存在時丟出 ValueError。"""
    current = data
    for key in path:
        if not isinstance(current, dict) or key not in current:
            raise ValueError(f"pyproject.toml 找不到「{'.'.join(path)}」這個設定。")
        current = current[key]
    return current


def _read_dockerfile():
    """讀出 Dockerfile 的完整文字。"""
    return DOCKERFILE.read_text(encoding="utf-8")


def _read_devcontainer_dockerfile():
    """讀出 Dev Container 的 Dockerfile（.devcontainer/Dockerfile）的完整文字。"""
    return DEVCONTAINER_DOCKERFILE.read_text(encoding="utf-8")


def _read_pyproject():
    """讀出 pyproject.toml 並解析成字典。"""
    with PYPROJECT.open("rb") as file:
        return tomllib.load(file)


def _read_uv_lock():
    """讀出 uv.lock 並解析成字典。"""
    with UV_LOCK.open("rb") as file:
        return tomllib.load(file)


def _read_python_version():
    """讀出 .python-version 裡的 Python 版本（X.Y）。"""
    return _python_version_file_value(PYTHON_VERSION_FILE.read_text(encoding="utf-8"))
