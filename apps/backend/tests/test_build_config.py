"""看守建置設定的一致性：Dockerfile、pyproject.toml 與 .python-version 各自寫了版本，必須互相對得上。

這幾個檔案各自寫著同一件事的版本。只改其中一處、忘了改另一處時，建置出來的映像就會和 CI 的環境不一致，
而且不會立刻出錯，要等到部署後才發現。例如：
- Playwright：pyproject.toml 鎖定的 Playwright，若和 Dockerfile 基底映像預先裝好的瀏覽器版本不同，
  虛擬環境裡的 Playwright 就找不到它要用的瀏覽器。
- uv：CI 依 pyproject.toml 的 required-version 安裝 uv，Dockerfile 另外從映像複製 uv；
  兩邊版本不同，本機、CI 與映像安裝依賴的行為就可能不一樣。
- Python：.python-version 決定本機與 CI 用的 Python 次版本，Dockerfile 的 UV_PYTHON 決定映像裡的虛擬環境用哪個 Python；
  pyproject.toml 的 requires-python 下限與 ruff 的 target-version 也必須和它一致。
- 入口點：Dockerfile 的 ENTRYPOINT 以絕對路徑執行虛擬環境的 python，路徑必須和 UV_PROJECT_ENVIRONMENT 對得上，否則映像找不到 python。

這個測試只用標準函式庫，從各檔案的文字取出版本再互相比對。
找不到、格式不對或有重複時一律以 ValueError 大聲失敗，不會因為「找不到」而默默通過。

除了版本一致性，這個檔案也看守「不安全的修正不能從 Ruff 的設定打開」：
Backend CI 的自動修正 job 會把 Ruff 的修正 commit 推回 PR，只能套用「安全的修正」（ruff check --fix，不帶 --unsafe-fixes），
因為不安全的修正可能改變程式行為，沒有人審查就不該自動推回。workflow 的旗標另有測試看守，但 Ruff 也能從設定檔打開不安全的修正，所以這裡確認：
- pyproject.toml 的 [tool.ruff] 沒有把 unsafe-fixes 設為 true。
- apps/backend 底下沒有另外的 Ruff 設定檔（Ruff 對每個檔案找「離它最近」的設定檔，子資料夾放一份就能繞過上面那一條）。
- pyproject.toml 的 [tool.ruff] 沒有設定 extend（它會引入另一個設定檔，那個檔案可以打開 unsafe-fixes，這裡卻看不到）。
[tool.ruff.lint] 的 extend-safe-fixes 是逐條規則、經人審查後才把某些修正升為安全，允許使用，不在限制範圍內。
"""

import json
import os
import pathlib
import re
import tempfile
import tomllib
import unittest

# BACKEND_DIR 是 apps/backend 資料夾，Dockerfile、pyproject.toml 與 .python-version 都放在這裡。
BACKEND_DIR = pathlib.Path(__file__).resolve().parent.parent

# DOCKERFILE 是 Lambda 映像的建置檔路徑。
DOCKERFILE = BACKEND_DIR / "Dockerfile"

# PYPROJECT 是專案設定檔 pyproject.toml 的路徑。
PYPROJECT = BACKEND_DIR / "pyproject.toml"

# PYTHON_VERSION_FILE 是 .python-version 的路徑，它是整個後端「用哪個 Python 次版本」的唯一依據。
PYTHON_VERSION_FILE = BACKEND_DIR / ".python-version"

# PLAYWRIGHT_PIN_REASON 說明 Playwright 為什麼必須在 pyproject.toml 固定版本，會附在錯誤訊息後面。
PLAYWRIGHT_PIN_REASON = (
    "映像裡預先裝好的瀏覽器版本是跟著 Dockerfile 的 Playwright 基底映像走的，"
    "Playwright 沒有固定版本，就可能裝到和瀏覽器對不上的版本。"
)

# UV_PIN_REASON 說明 uv 為什麼必須在 pyproject.toml 的 required-version 固定版本，會附在錯誤訊息後面。
UV_PIN_REASON = "CI 與 Dockerfile 用的 uv 必須是同一個版本，沒有固定版本就無法和 Dockerfile 的 uv 映像比對。"

# _PLAYWRIGHT_FROM_LINE 比對 Dockerfile 中以 Playwright 官方映像為基底的 FROM 行，並取出冒號後面的整段標籤。
_PLAYWRIGHT_FROM_LINE = re.compile(
    r"^[ \t]*(?i:FROM)[ \t]+(?:--\S+[ \t]+)*mcr\.microsoft\.com/playwright/python:(\S+)",
    re.MULTILINE,
)

# _PLAYWRIGHT_TAG 比對 Playwright 基底映像的完整標籤（vX.Y.Z-<系統>，可帶 @sha256 摘要），並取出 X.Y.Z。
_PLAYWRIGHT_TAG = re.compile(r"v(\d+\.\d+\.\d+)-[a-z]+(?:@sha256:[0-9a-f]+)?")

# _UV_IMAGE 比對 Dockerfile 中的 uv 映像參照（ghcr.io/astral-sh/uv:<標籤>），並取出冒號後面的整段標籤。
_UV_IMAGE = re.compile(r"ghcr\.io/astral-sh/uv:(\S+)")

# _UV_TAG 比對 uv 映像的完整標籤（X.Y.Z，可帶 @sha256 摘要），並取出 X.Y.Z。
_UV_TAG = re.compile(r"(\d+\.\d+\.\d+)(?:@sha256:[0-9a-f]+)?")

# _UV_PYTHON_LINE 比對 Dockerfile 中單獨設定 UV_PYTHON 的 ENV 行（值可加雙引號），第二個群組是值。
_UV_PYTHON_LINE = re.compile(r'^[ \t]*(?i:ENV)[ \t]+UV_PYTHON=("?)([^\s"]+)\1[ \t]*$', re.MULTILINE)

# _UV_PROJECT_ENVIRONMENT_LINE 比對 Dockerfile 中單獨設定 UV_PROJECT_ENVIRONMENT 的 ENV 行（值可加雙引號），第二個群組是虛擬環境路徑。
_UV_PROJECT_ENVIRONMENT_LINE = re.compile(
    r'^[ \t]*(?i:ENV)[ \t]+UV_PROJECT_ENVIRONMENT=("?)([^\s"]+)\1[ \t]*$', re.MULTILINE
)

# _ENTRYPOINT_LINE 比對 Dockerfile 中的 ENTRYPOINT 行，第一個群組是 ENTRYPOINT 後面的整段內容（應為 JSON 陣列）。
_ENTRYPOINT_LINE = re.compile(r"^[ \t]*(?i:ENTRYPOINT)[ \t]+(.*?)[ \t]*$", re.MULTILINE)

# _PYTHON_MINOR 比對只有「主版號.次版號」的版本格式（例如 3.12），用來檢查 .python-version。
_PYTHON_MINOR = re.compile(r"\d+\.\d+")

# _REQUIRES_PYTHON_FLOOR 比對剛好是 >=X.Y 形式的 requires-python，並取出下限 X.Y。
_REQUIRES_PYTHON_FLOOR = re.compile(r"\s*>=\s*(\d+\.\d+)\s*")

# _RUFF_TARGET 比對 ruff 的 target-version（例如 py312），第一個群組是主版號、第二個群組是次版號。
_RUFF_TARGET = re.compile(r"py(\d)(\d{1,2})")

# _LINE_CONTINUATION 比對 Dockerfile 行尾的反斜線（後面可以有空白）與換行，也就是「指令接到下一行」的寫法。
_LINE_CONTINUATION = re.compile(r"\\[ \t]*\n")

# RUFF_UNSAFE_FIXES_REASON 說明為什麼不能從 Ruff 的設定打開不安全的修正，會附在錯誤訊息後面。
RUFF_UNSAFE_FIXES_REASON = (
    "Backend CI 的自動修正 job 會把 Ruff 的修正直接 commit 推回 PR，沒有人逐一審查；"
    "不安全的修正可能改變程式行為，所以只能套用安全的修正（ruff check --fix，不帶 --unsafe-fixes）。"
    "Ruff 若從設定檔把 unsafe-fixes 打開，自動修正 job 就會把不安全的修正也一併推回去。"
    "如果只是想讓某幾條規則的修正自動套用，請改用 [tool.ruff.lint] 的 extend-safe-fixes，逐條規則經人審查後再升為安全。"
)

# RUFF_EXTEND_REASON 說明為什麼 [tool.ruff] 不能設定 extend，會附在錯誤訊息後面。
RUFF_EXTEND_REASON = (
    "[tool.ruff] 的 extend 會讓 Ruff 另外讀進一個設定檔，那個檔案可以把 unsafe-fixes 打開；"
    "而這裡的看守只檢查 pyproject.toml 本身，不會去追蹤被引用的檔案，打開了也看不到，"
    "自動修正 job 就可能把不安全的修正推回 PR。"
    "Ruff 設定請直接寫在 apps/backend/pyproject.toml 這一份，不要用 extend 引用其他檔案。"
)

# _RUFF_CONFIG_FILE_NAMES 是 Ruff 專用設定檔的檔名；只要出現在 apps/backend 底下的任何資料夾，都會讓那個資料夾改用另一套設定。
_RUFF_CONFIG_FILE_NAMES = ("ruff.toml", ".ruff.toml")

# _PYPROJECT_FILE_NAME 是專案設定檔的檔名；子資料夾的 pyproject.toml 只有含 [tool.ruff] 時，Ruff 才會把它當成設定檔。
_PYPROJECT_FILE_NAME = "pyproject.toml"

# _NON_SOURCE_DIR_NAMES 是不屬於專案原始碼的資料夾名稱（虛擬環境、Ruff 快取、Python 編譯快取、git 資料），找設定檔時整個略過。
# 其他名稱以 . 開頭的資料夾（例如 .pytest_cache、.idea）也一併略過，判斷見 _is_non_source_dir。
_NON_SOURCE_DIR_NAMES = frozenset({".venv", ".ruff_cache", "__pycache__", ".git"})


def _dockerfile_instructions(dockerfile_text):
    """整理 Dockerfile 的文字，讓每個指令只佔一行，方便逐行比對。

    先去掉以 # 開頭的註解行，避免註解中提到的映像名稱被誤當成真正的設定；
    再把行尾的反斜線（後面可以有空白）和換行換成一個空白，讓拆成多行的指令接回一行，
    例如分兩行寫的 ENTRYPOINT [ ... ] 才能當成一個完整的 JSON 陣列讀取。Docker 也是先略過註解行再接續多行指令。
    """
    lines = dockerfile_text.splitlines()
    text = "\n".join(line for line in lines if not line.lstrip().startswith("#"))
    return _LINE_CONTINUATION.sub(" ", text)


def _playwright_base_version(dockerfile_text):
    """從 Dockerfile 的 Playwright 基底映像標籤（vX.Y.Z-<系統>）取出 X.Y.Z；找不到、重複或格式不對時丟出 ValueError。"""
    tags = _PLAYWRIGHT_FROM_LINE.findall(_dockerfile_instructions(dockerfile_text))
    if len(tags) != 1:
        raise ValueError(
            "Dockerfile 必須剛好有一行以 mcr.microsoft.com/playwright/python 為基底映像的 FROM，"
            f"但實際找到 {len(tags)} 行。"
        )
    match = _PLAYWRIGHT_TAG.fullmatch(tags[0])
    if match is None:
        raise ValueError(
            f"Dockerfile 的 Playwright 基底映像標籤「{tags[0]}」格式不對，必須是 vX.Y.Z-<系統>（例如 v1.65.3-noble）。"
        )
    return match.group(1)


def _uv_image_version(dockerfile_text):
    """從 Dockerfile 的 ghcr.io/astral-sh/uv:<版本> 取出版本；找不到、重複或格式不對時丟出 ValueError。"""
    tags = _UV_IMAGE.findall(_dockerfile_instructions(dockerfile_text))
    if len(tags) != 1:
        raise ValueError(f"Dockerfile 必須剛好有一處 ghcr.io/astral-sh/uv:<版本>，但實際找到 {len(tags)} 處。")
    match = _UV_TAG.fullmatch(tags[0])
    if match is None:
        raise ValueError(f"Dockerfile 的 uv 映像標籤「{tags[0]}」格式不對，必須是固定的 X.Y.Z（例如 0.13.10）。")
    return match.group(1)


def _uv_python(dockerfile_text):
    """從 Dockerfile 的 ENV UV_PYTHON=<值> 取出值；找不到或重複時丟出 ValueError。"""
    matches = list(_UV_PYTHON_LINE.finditer(_dockerfile_instructions(dockerfile_text)))
    if len(matches) != 1:
        raise ValueError(
            "Dockerfile 必須剛好有一行 ENV UV_PYTHON=<版本>（值可加雙引號，且該行不能同時設定其他變數），"
            f"但實際找到 {len(matches)} 行。"
        )
    return matches[0].group(2)


def _uv_project_environment(dockerfile_text):
    """從 Dockerfile 的 ENV UV_PROJECT_ENVIRONMENT=<路徑> 取出虛擬環境路徑；找不到或重複時丟出 ValueError。"""
    matches = list(_UV_PROJECT_ENVIRONMENT_LINE.finditer(_dockerfile_instructions(dockerfile_text)))
    if len(matches) != 1:
        raise ValueError(
            "Dockerfile 必須剛好有一行 ENV UV_PROJECT_ENVIRONMENT=<路徑>（值可加雙引號，且該行不能同時設定其他變數），"
            f"但實際找到 {len(matches)} 行。"
        )
    return matches[0].group(2)


def _entrypoint_program(dockerfile_text):
    """從 Dockerfile 的 ENTRYPOINT 取出要執行的程式（JSON 陣列的第一個元素）；必須剛好一行且是 exec 形式，否則丟出 ValueError。"""
    matches = _ENTRYPOINT_LINE.findall(_dockerfile_instructions(dockerfile_text))
    if len(matches) != 1:
        raise ValueError(f"Dockerfile 必須剛好有一行 ENTRYPOINT，但實際找到 {len(matches)} 行。")
    try:
        command = json.loads(matches[0])
    except json.JSONDecodeError:
        # 內容不是合法的 JSON，代表不是 exec 形式（例如 shell 形式），交給下面統一丟出錯誤。
        command = None
    if not isinstance(command, list) or not command or not isinstance(command[0], str):
        raise ValueError(
            f"Dockerfile 的 ENTRYPOINT「{matches[0]}」格式不對。ENTRYPOINT 必須是 exec 形式，"
            '用方括號與雙引號寫成 JSON 陣列（例如 [ "/opt/venv/bin/python", "-m", "awslambdaric" ]），且第一個元素必須是字串；'
            "shell 形式（例如 ENTRYPOINT python -m awslambdaric）不行。"
        )
    return command[0]


def _virtualenv_python(environment):
    """把虛擬環境的絕對路徑（例如 /opt/venv）換算成其中 python 的路徑（例如 /opt/venv/bin/python）；不是絕對路徑時丟出 ValueError。"""
    root = environment.rstrip("/")
    if not root.startswith("/"):
        raise ValueError(
            f"虛擬環境路徑「{environment}」格式不對，必須是去掉結尾斜線後仍有內容的絕對路徑（例如 /opt/venv）。"
        )
    return root + "/bin/python"


def _pinned_version(requirement, name, *, reason=""):
    """從 'name==X.Y.Z' 這種固定版本的項目取出 X.Y.Z；名稱不符或沒有固定版本時丟出 ValueError，reason 會附在訊息後面。"""
    match = re.fullmatch(rf"\s*{re.escape(name)}\s*==\s*(\d+\.\d+\.\d+)\s*", requirement, re.IGNORECASE)
    if match is None:
        raise ValueError(
            f"「{requirement.strip()}」不是 {name}==X.Y.Z 這種固定版本。"
            f"請在 pyproject.toml 用 == 固定成完整的三段版本號，不要用 >=、~= 或省略版本。{reason}"
        )
    return match.group(1)


def _find_requirement(dependencies, name):
    """在依賴清單中找出名稱為 name 的項目；必須剛好一個，沒有或多於一個時丟出 ValueError。"""
    # 名稱後面不能緊接著套件名稱的字元，才不會把 playwright-stealth 這類名字相近的套件誤認為 playwright。
    name_pattern = re.compile(rf"\s*{re.escape(name)}(?![A-Za-z0-9._-])", re.IGNORECASE)
    found = [dependency for dependency in dependencies if name_pattern.match(dependency)]
    if len(found) != 1:
        raise ValueError(
            f"pyproject.toml 的 [project].dependencies 必須剛好有一個 {name}，但實際找到 {len(found)} 個。"
        )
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


def _requires_python_floor(requires_python):
    """從 requires-python 取出 Python 版本下限 X.Y；必須剛好是 >=X.Y 形式，否則丟出 ValueError。"""
    match = _REQUIRES_PYTHON_FLOOR.fullmatch(requires_python)
    if match is None:
        raise ValueError(
            f"pyproject.toml 的 requires-python「{requires_python}」格式不對，必須剛好是 >=X.Y（例如 >=3.12）。"
        )
    return match.group(1)


def _ruff_target_to_python(target):
    """把 ruff 的 target-version（例如 py312）換算成 Python 版本（例如 3.12）；格式不對時丟出 ValueError。"""
    match = _RUFF_TARGET.fullmatch(target)
    if match is None:
        raise ValueError(f"ruff 的 target-version「{target}」格式不對，必須是 pyXY 形式（例如 py312）。")
    return f"{match.group(1)}.{match.group(2)}"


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


def _read_pyproject():
    """讀出 pyproject.toml 並解析成字典。"""
    with PYPROJECT.open("rb") as file:
        return tomllib.load(file)


def _read_python_version():
    """讀出 .python-version 裡的 Python 版本（X.Y）。"""
    return _python_version_file_value(PYTHON_VERSION_FILE.read_text(encoding="utf-8"))


def _locked_playwright_version(pyproject):
    """取出 pyproject.toml 的 [project].dependencies 中固定的 Playwright 版本。"""
    requirement = _find_requirement(_toml_value(pyproject, "project", "dependencies"), "playwright")
    return _pinned_version(requirement, "playwright", reason=PLAYWRIGHT_PIN_REASON)


def _locked_uv_version(pyproject):
    """取出 pyproject.toml 的 [tool.uv] required-version 固定的 uv 版本。"""
    return _uv_required_version(_toml_value(pyproject, "tool", "uv", "required-version"))


def _ruff_table(pyproject):
    """取出 pyproject.toml 的 [tool.ruff] 這張表；沒有 [tool.ruff] 時回傳空字典，方便呼叫端直接查設定值。"""
    tool = pyproject.get("tool")
    ruff = tool.get("ruff") if isinstance(tool, dict) else None
    return ruff if isinstance(ruff, dict) else {}


def _ruff_unsafe_fixes(pyproject):
    """取出 pyproject.toml 的 [tool.ruff] unsafe-fixes 是否打開；沒設定就是 False（Ruff 的預設是不打開）。

    unsafe-fixes 寫成 true 或 false 以外的值（例如字串 "true"）時，無法確定 Ruff 會怎麼處理，丟出 ValueError，不當成沒事。
    只看 [tool.ruff] 這一層；[tool.ruff.lint] 的 extend-safe-fixes 是另一回事，不會影響結果。
    """
    ruff = _ruff_table(pyproject)
    if "unsafe-fixes" not in ruff:
        return False
    value = ruff["unsafe-fixes"]
    if not isinstance(value, bool):
        raise ValueError(f"pyproject.toml 的 [tool.ruff] unsafe-fixes「{value!r}」格式不對，必須是 true 或 false。")
    return value


def _ruff_extend(pyproject):
    """取出 pyproject.toml 的 [tool.ruff] extend（要繼承的另一個設定檔路徑）；沒設定時回傳 None。

    extend 會讓 Ruff 另外讀進一個設定檔，那個檔案可以打開 unsafe-fixes，而這裡只看得到 pyproject.toml 本身，
    所以不去追蹤被引用的檔案，只要設了 extend（不論值是什麼）就視為有問題，由呼叫端判斷。
    只認 [tool.ruff] 這一層剛好叫 extend 的設定；extend-exclude、extend-select 或 [tool.ruff.lint] 的 extend-safe-fixes 都是別的設定，不算。
    """
    return _ruff_table(pyproject).get("extend")


def _is_non_source_dir(name):
    """判斷資料夾名稱是不是不屬於專案原始碼（虛擬環境、各種快取、git 資料），是的話找 Ruff 設定檔時要略過。"""
    return name in _NON_SOURCE_DIR_NAMES or name.startswith(".")


def _virtualenv_skip_dirs(root, uv_project_environment):
    """依 UV_PROJECT_ENVIRONMENT 的值，算出要在找設定檔時略過的虛擬環境資料夾；沒設定或是空字串時回傳空的元組。

    uv 的規則是：相對路徑從專案根目錄（root）算起，絕對路徑照原樣使用；
    所以虛擬環境不一定叫 .venv，只要它剛好放在 root 底下，也不能把裡面的檔案當成專案的 Ruff 設定檔。
    """
    if not uv_project_environment:
        return ()
    # 路徑接上絕對路徑時，pathlib 會直接以絕對路徑為準，剛好符合 uv 的規則。
    return (pathlib.Path(root) / uv_project_environment,)


def _pyproject_has_ruff_table(path):
    """判斷 pyproject.toml 有沒有 [tool.ruff]（含 [tool.ruff.lint] 這類子表）；檔案不是合法的 TOML 時丟出 ValueError。"""
    try:
        with path.open("rb") as file:
            data = tomllib.load(file)
    except tomllib.TOMLDecodeError as error:
        # 讀不懂就無法確定有沒有 [tool.ruff]，大聲失敗，不能當成沒有。
        raise ValueError(f"{path} 不是合法的 TOML，無法判斷裡面有沒有 [tool.ruff] 設定。") from error
    tool = data.get("tool")
    return isinstance(tool, dict) and "ruff" in tool


def _raise_walk_error(error):
    """走訪資料夾時遇到讀不了的資料夾（例如沒有權限），直接丟出錯誤；預設會默默略過，那樣可能漏掉設定檔。"""
    raise error


def _find_extra_ruff_configs(root, skip_dirs=()):
    """遞迴找出 root 底下「另外的 Ruff 設定檔」，回傳相對於 root 的路徑（用 / 分隔、依字母排序）；沒有就回傳空串列。

    算數的設定檔有三種：
    - 任何資料夾裡的 ruff.toml 或 .ruff.toml（包含 root 自己那一層）。
    - root 以外、含有 [tool.ruff] 的 pyproject.toml。
    root 自己的 pyproject.toml 是唯一合法的設定來源，不算在內；沒有 [tool.ruff] 的 pyproject.toml，Ruff 會略過，也不算。

    不屬於專案原始碼的資料夾（見 _is_non_source_dir）與 skip_dirs 列出的資料夾整個略過；
    不會跟著捷徑（符號連結）走進其他資料夾。
    """
    # 先換成真實路徑，臨時資料夾或有捷徑的路徑才能和 skip_dirs 正確比對。
    root = pathlib.Path(root).resolve()
    skipped = {pathlib.Path(path).resolve() for path in skip_dirs}
    found = []
    for current, dirnames, filenames in os.walk(root, onerror=_raise_walk_error):
        current_dir = pathlib.Path(current)
        # 就地改寫 dirnames，os.walk 就不會再走進被略過的資料夾。
        dirnames[:] = [
            name for name in dirnames if not _is_non_source_dir(name) and (current_dir / name).resolve() not in skipped
        ]
        for filename in filenames:
            path = current_dir / filename
            if filename in _RUFF_CONFIG_FILE_NAMES:
                found.append(path)
            elif filename == _PYPROJECT_FILE_NAME and current_dir != root and _pyproject_has_ruff_table(path):
                found.append(path)
    return sorted(path.relative_to(root).as_posix() for path in found)


class BuildConfigConsistencyTest(unittest.TestCase):
    """讀取真正的 Dockerfile、pyproject.toml 與 .python-version，確認各處寫的版本一致。"""

    def test_playwright_base_image_matches_locked_version(self):
        """Dockerfile 的 Playwright 基底映像版本必須等於 pyproject.toml 鎖定的 Playwright 版本。"""
        image_version = _playwright_base_version(_read_dockerfile())
        locked_version = _locked_playwright_version(_read_pyproject())
        self.assertEqual(
            image_version,
            locked_version,
            f"Dockerfile 的 Playwright 基底映像是 v{image_version}，但 pyproject.toml 鎖定的 Playwright 是 {locked_version}。"
            "兩邊必須相同：請改 Dockerfile 第一行的映像標籤，或改 pyproject.toml 的 playwright== 版本。",
        )

    def test_uv_image_matches_required_version(self):
        """Dockerfile 複製 uv 的映像版本必須等於 pyproject.toml 的 required-version。"""
        image_version = _uv_image_version(_read_dockerfile())
        required_version = _locked_uv_version(_read_pyproject())
        self.assertEqual(
            image_version,
            required_version,
            f"Dockerfile 的 uv 映像是 {image_version}，但 pyproject.toml 的 required-version 是 =={required_version}。"
            "兩邊必須相同：請改 Dockerfile 的 ghcr.io/astral-sh/uv: 標籤，或改 pyproject.toml 的 [tool.uv] required-version。",
        )

    def test_python_version_matches_requires_python(self):
        """.python-version 的版本必須等於 pyproject.toml 的 requires-python 下限。"""
        python_version = _read_python_version()
        floor = _requires_python_floor(_toml_value(_read_pyproject(), "project", "requires-python"))
        self.assertEqual(
            python_version,
            floor,
            f".python-version 是 {python_version}，但 pyproject.toml 的 requires-python 下限是 {floor}。"
            "兩邊必須相同：請改 .python-version，或改 pyproject.toml 的 requires-python。",
        )

    def test_python_version_matches_ruff_target(self):
        """.python-version 的版本必須等於 ruff 的 target-version 換算出來的 Python 版本。"""
        python_version = _read_python_version()
        target = _toml_value(_read_pyproject(), "tool", "ruff", "target-version")
        ruff_python = _ruff_target_to_python(target)
        self.assertEqual(
            python_version,
            ruff_python,
            f".python-version 是 {python_version}，但 pyproject.toml 的 ruff target-version「{target}」代表 {ruff_python}。"
            "兩邊必須相同：請改 .python-version，或改 pyproject.toml 的 [tool.ruff] target-version。",
        )

    def test_dockerfile_uv_python_matches_python_version(self):
        """Dockerfile 的 ENV UV_PYTHON 必須等於 .python-version，映像與 CI 的 Python 次版本才會相同。"""
        uv_python = _uv_python(_read_dockerfile())
        python_version = _read_python_version()
        self.assertEqual(
            uv_python,
            python_version,
            f"Dockerfile 的 ENV UV_PYTHON 是 {uv_python}，但 .python-version 是 {python_version}。"
            "兩邊必須相同：請改 Dockerfile 的 ENV UV_PYTHON，或改 .python-version。",
        )

    def test_entrypoint_runs_virtualenv_python(self):
        """Dockerfile 的 ENTRYPOINT 必須以絕對路徑執行虛擬環境的 python，路徑和 UV_PROJECT_ENVIRONMENT 對得上。"""
        dockerfile = _read_dockerfile()
        expected = _virtualenv_python(_uv_project_environment(dockerfile))
        program = _entrypoint_program(dockerfile)
        self.assertEqual(
            program,
            expected,
            f"Dockerfile 的 ENTRYPOINT 執行的是 {program}，但 UV_PROJECT_ENVIRONMENT 指向的虛擬環境 python 是 {expected}。"
            "兩邊必須相同：請改 ENTRYPOINT 的第一個元素，或改 ENV UV_PROJECT_ENVIRONMENT，讓兩邊一致。",
        )

    def test_ruff_unsafe_fixes_not_enabled(self):
        """pyproject.toml 的 [tool.ruff] 不能把 unsafe-fixes 設為 true，否則自動修正 job 會把不安全的修正推回 PR。"""
        self.assertFalse(
            _ruff_unsafe_fixes(_read_pyproject()),
            f"pyproject.toml 的 [tool.ruff] 把 unsafe-fixes 設成了 true。{RUFF_UNSAFE_FIXES_REASON}"
            "請移除這個設定，或把它改成 false。",
        )

    def test_ruff_does_not_extend_other_config(self):
        """pyproject.toml 的 [tool.ruff] 不能設定 extend，否則被引用的設定檔可以打開不安全的修正，而這裡看守不到。"""
        extend = _ruff_extend(_read_pyproject())
        self.assertIsNone(
            extend,
            f"pyproject.toml 的 [tool.ruff] 設定了 extend = {extend!r}。{RUFF_EXTEND_REASON}"
            "請移除 extend，並把需要的設定搬進 apps/backend/pyproject.toml 的 [tool.ruff]。",
        )

    def test_no_extra_ruff_config_files(self):
        """apps/backend 底下不能有另外的 Ruff 設定檔，否則那個資料夾會改用另一套設定，繞過 pyproject.toml 的看守。"""
        skip_dirs = _virtualenv_skip_dirs(BACKEND_DIR, os.environ.get("UV_PROJECT_ENVIRONMENT"))
        found = _find_extra_ruff_configs(BACKEND_DIR, skip_dirs)
        self.assertEqual(
            found,
            [],
            f"apps/backend 底下發現另外的 Ruff 設定檔：{', '.join(found)}。"
            "Ruff 對每個檔案會找「離它最近」的設定檔，這些檔案會讓所在的資料夾改用另一套設定，"
            f"可能繞過 pyproject.toml 的 [tool.ruff] 對 unsafe-fixes 的看守。{RUFF_UNSAFE_FIXES_REASON}"
            "請刪除這些檔案，把 Ruff 設定統一寫在 apps/backend/pyproject.toml 的 [tool.ruff]。",
        )


class BuildConfigParsingTest(unittest.TestCase):
    """直接餵「版本不一致或格式不對」的文字給解析函式，確認不一致會被比對出來、格式不對會大聲失敗。"""

    def test_uv_image_version_differs_from_required_version(self):
        """uv 映像版本和 required-version 不同時，兩邊取出的版本不相等，比對會失敗。"""
        image_version = _uv_image_version("COPY --from=ghcr.io/astral-sh/uv:0.13.9 /uv /bin/uv")
        required_version = _uv_required_version("==0.13.10")
        self.assertEqual(image_version, "0.13.9")
        self.assertEqual(required_version, "0.13.10")
        self.assertNotEqual(image_version, required_version)

    def test_uv_image_version_accepts_matching_value_and_digest(self):
        """uv 映像版本和 required-version 相同時取出的版本相等；映像標籤後面帶 @sha256 摘要也能解析。"""
        self.assertEqual(
            _uv_image_version("COPY --from=ghcr.io/astral-sh/uv:0.13.10 /uv /bin/uv"),
            _uv_required_version("==0.13.10"),
        )
        self.assertEqual(
            _uv_image_version("COPY --from=ghcr.io/astral-sh/uv:0.13.10@sha256:" + "a" * 64 + " /uv /bin/uv"),
            "0.13.10",
        )

    def test_uv_image_version_requires_exactly_one_reference(self):
        """Dockerfile 沒有 uv 映像、出現兩次或標籤不是固定版本時，都要丟出 ValueError。"""
        with self.assertRaises(ValueError):
            _uv_image_version("FROM scratch\n")
        with self.assertRaises(ValueError):
            _uv_image_version(
                "COPY --from=ghcr.io/astral-sh/uv:0.13.10 /uv /bin/uv\nCOPY --from=ghcr.io/astral-sh/uv:0.13.10 /uv /bin/uv\n"
            )
        with self.assertRaises(ValueError):
            _uv_image_version("COPY --from=ghcr.io/astral-sh/uv:latest /uv /bin/uv")
        with self.assertRaises(ValueError):
            _uv_image_version("COPY --from=ghcr.io/astral-sh/uv:0.13 /uv /bin/uv")

    def test_uv_image_version_ignores_comment_lines(self):
        """註解裡提到的 uv 映像不算數：註解加上一行真正的設定，仍然只算一處。"""
        dockerfile_text = "# 範例：ghcr.io/astral-sh/uv:9.9.9\nCOPY --from=ghcr.io/astral-sh/uv:0.13.10 /uv /bin/uv\n"
        self.assertEqual(_uv_image_version(dockerfile_text), "0.13.10")

    def test_uv_required_version_must_be_exact(self):
        """required-version 不是 ==X.Y.Z 這種固定版本（例如 >=、省略版本）時，要丟出 ValueError。"""
        for required_version in (">=0.13.10", "~=0.13", "==0.13", ""):
            with self.subTest(required_version=required_version), self.assertRaises(ValueError):
                _uv_required_version(required_version)

    def test_playwright_base_version_reads_tag(self):
        """Playwright 基底映像標籤能取出版本，換系統名稱或帶 @sha256 摘要、加 AS 階段名稱也能解析。"""
        self.assertEqual(
            _playwright_base_version("FROM mcr.microsoft.com/playwright/python:v1.65.3-noble\n"),
            "1.65.3",
        )
        self.assertEqual(
            _playwright_base_version("FROM mcr.microsoft.com/playwright/python:v1.40.0-jammy AS base\n"),
            "1.40.0",
        )
        self.assertEqual(
            _playwright_base_version(
                "FROM mcr.microsoft.com/playwright/python:v1.65.3-noble@sha256:" + "b" * 64 + "\nRUN true\n"
            ),
            "1.65.3",
        )

    def test_playwright_base_version_differs_from_locked_version(self):
        """Dockerfile 基底映像版本和 pyproject.toml 鎖定的版本不同時，兩邊取出的版本不相等，比對會失敗。"""
        image_version = _playwright_base_version("FROM mcr.microsoft.com/playwright/python:v1.65.2-noble\n")
        locked_version = _pinned_version("playwright==1.65.3", "playwright")
        self.assertNotEqual(image_version, locked_version)

    def test_playwright_base_version_requires_exactly_one_valid_from(self):
        """找不到 Playwright 基底映像的 FROM、出現兩行或標籤格式不對時，都要丟出 ValueError。"""
        with self.assertRaises(ValueError):
            _playwright_base_version("FROM python:3.12\n")
        with self.assertRaises(ValueError):
            _playwright_base_version("")
        with self.assertRaises(ValueError):
            _playwright_base_version(
                "FROM mcr.microsoft.com/playwright/python:v1.65.3-noble AS first\n"
                "FROM mcr.microsoft.com/playwright/python:v1.65.3-noble\n"
            )
        with self.assertRaises(ValueError):
            _playwright_base_version("FROM mcr.microsoft.com/playwright/python:1.65.3-noble\n")
        with self.assertRaises(ValueError):
            _playwright_base_version("FROM mcr.microsoft.com/playwright/python:v1.65-noble\n")
        with self.assertRaises(ValueError):
            _playwright_base_version("FROM mcr.microsoft.com/playwright/python:latest\n")

    def test_pinned_version_reads_exact_version(self):
        """playwright==X.Y.Z 這種固定版本能取出版本。"""
        self.assertEqual(_pinned_version("playwright==1.65.3", "playwright"), "1.65.3")
        self.assertEqual(_pinned_version(" playwright == 1.65.3 ", "playwright"), "1.65.3")

    def test_pinned_version_rejects_unpinned_requirement(self):
        """寫 >=、~=、省略版本、版本不完整，或名稱不是指定的套件時，都判定為沒有固定版本並丟出 ValueError。"""
        for requirement in (
            "playwright>=1.65.3",
            "playwright~=1.65.3",
            "playwright",
            "playwright==1.65",
            "playwright==1.65.*",
            "pytest-playwright==1.65.3",
        ):
            with self.subTest(requirement=requirement), self.assertRaises(ValueError):
                _pinned_version(requirement, "playwright")

    def test_pinned_version_error_explains_reason(self):
        """沒有固定版本的錯誤訊息，要附上呼叫端給的原因，說明為什麼必須固定。"""
        with self.assertRaises(ValueError) as context:
            _pinned_version("playwright>=1.65.3", "playwright", reason=PLAYWRIGHT_PIN_REASON)
        self.assertIn("瀏覽器版本是跟著 Dockerfile 的 Playwright 基底映像走的", str(context.exception))

    def test_find_requirement_requires_exactly_one_match(self):
        """依賴清單裡沒有或有多個同名套件時要丟出 ValueError，名字相近的其他套件不能被誤認。"""
        self.assertEqual(
            _find_requirement(["boto3", "playwright==1.65.3", "playwright-stealth==2.0.0"], "playwright"),
            "playwright==1.65.3",
        )
        with self.assertRaises(ValueError):
            _find_requirement(["boto3", "httpx"], "playwright")
        with self.assertRaises(ValueError):
            _find_requirement(["playwright-stealth==2.0.0"], "playwright")
        with self.assertRaises(ValueError):
            _find_requirement(["playwright==1.65.3", "playwright>=1.60"], "playwright")

    def test_uv_python_reads_value(self):
        """ENV UV_PYTHON=3.12 能取出值，值加雙引號也能解析；其他以 UV_PYTHON 開頭的變數不會被誤認。"""
        self.assertEqual(_uv_python("ENV UV_PYTHON=3.12\n"), "3.12")
        self.assertEqual(_uv_python('ENV UV_PYTHON="3.12"\n'), "3.12")
        self.assertEqual(_uv_python("ENV UV_PYTHON_DOWNLOADS=never\nENV UV_PYTHON=3.12\n"), "3.12")

    def test_uv_python_differs_from_python_version(self):
        """Dockerfile 的 UV_PYTHON 和 .python-version 不同時，取出的版本不相等，比對會失敗。"""
        self.assertNotEqual(_uv_python("ENV UV_PYTHON=3.13\n"), _python_version_file_value("3.12\n"))

    def test_uv_python_requires_exactly_one_line(self):
        """找不到 ENV UV_PYTHON、出現兩行，或沒有單獨成行時，都要丟出 ValueError。"""
        with self.assertRaises(ValueError):
            _uv_python("ENV PYTHONUNBUFFERED=1\n")
        with self.assertRaises(ValueError):
            _uv_python("ENV UV_PYTHON_DOWNLOADS=never\n")
        with self.assertRaises(ValueError):
            _uv_python("ENV UV_PYTHON=3.12\nENV UV_PYTHON=3.12\n")
        with self.assertRaises(ValueError):
            _uv_python("ENV PYTHONUNBUFFERED=1 UV_PYTHON=3.12\n")
        with self.assertRaises(ValueError):
            _uv_python("# ENV UV_PYTHON=3.12\n")

    def test_uv_project_environment_reads_value(self):
        """ENV UV_PROJECT_ENVIRONMENT=/opt/venv 能取出路徑，路徑加雙引號也能解析。"""
        self.assertEqual(_uv_project_environment("ENV UV_PROJECT_ENVIRONMENT=/opt/venv\n"), "/opt/venv")
        self.assertEqual(_uv_project_environment('ENV UV_PROJECT_ENVIRONMENT="/opt/venv"\n'), "/opt/venv")

    def test_uv_project_environment_requires_exactly_one_line(self):
        """找不到 ENV UV_PROJECT_ENVIRONMENT、出現兩行、和別的變數寫在同一行，或只出現在註解行時，都要丟出 ValueError。"""
        with self.assertRaises(ValueError):
            _uv_project_environment("ENV UV_PYTHON=3.12\n")
        with self.assertRaises(ValueError):
            _uv_project_environment("ENV UV_PROJECT_ENVIRONMENT=/opt/venv\nENV UV_PROJECT_ENVIRONMENT=/opt/venv\n")
        with self.assertRaises(ValueError):
            _uv_project_environment("ENV A=1 UV_PROJECT_ENVIRONMENT=/opt/venv\n")
        with self.assertRaises(ValueError):
            _uv_project_environment("# ENV UV_PROJECT_ENVIRONMENT=/opt/venv\n")

    def test_entrypoint_program_reads_exec_form(self):
        """ENTRYPOINT 的 exec 形式（JSON 陣列）能取出第一個元素；前面的註解行不影響結果。"""
        self.assertEqual(
            _entrypoint_program('ENTRYPOINT [ "/opt/venv/bin/python", "-m", "awslambdaric" ]\n'),
            "/opt/venv/bin/python",
        )
        text = '# ENTRYPOINT [ "python" ]\nENTRYPOINT [ "/opt/venv/bin/python", "-m", "awslambdaric" ]\n'
        self.assertEqual(_entrypoint_program(text), "/opt/venv/bin/python")

    def test_entrypoint_program_reads_exec_form_split_across_lines(self):
        """以行尾反斜線拆成多行的 exec 形式仍是合法的 JSON 陣列，能取出第一個元素；反斜線後的空白與中間夾的註解行不影響結果。"""
        text = 'ENTRYPOINT [ "/opt/venv/bin/python", \\\n  "-m", "awslambdaric" ]\n'
        self.assertEqual(_entrypoint_program(text), "/opt/venv/bin/python")
        text = 'ENTRYPOINT [ "/opt/venv/bin/python", \\  \n# 說明\n  "-m", "awslambdaric" ]\n'
        self.assertEqual(_entrypoint_program(text), "/opt/venv/bin/python")

    def test_entrypoint_program_requires_exactly_one_exec_form(self):
        """找不到 ENTRYPOINT、出現兩行、shell 形式、空陣列，或第一個元素不是字串時，都要丟出 ValueError。"""
        with self.assertRaises(ValueError):
            _entrypoint_program('CMD [ "app.lambda_handler" ]\n')
        with self.assertRaises(ValueError):
            _entrypoint_program('ENTRYPOINT [ "python" ]\nENTRYPOINT [ "python" ]\n')
        with self.assertRaises(ValueError):
            _entrypoint_program("ENTRYPOINT python -m awslambdaric\n")
        with self.assertRaises(ValueError):
            _entrypoint_program("ENTRYPOINT []\n")
        with self.assertRaises(ValueError):
            _entrypoint_program('ENTRYPOINT [1, "-m"]\n')

    def test_entrypoint_program_differs_from_virtualenv_python(self):
        """ENTRYPOINT 只寫 python 時，取出的 python 和虛擬環境裡的 python 路徑不相等，比對會失敗。"""
        self.assertNotEqual(
            _entrypoint_program('ENTRYPOINT [ "python", "-m", "awslambdaric" ]\n'),
            _virtualenv_python("/opt/venv"),
        )

    def test_virtualenv_python_builds_absolute_path(self):
        """虛擬環境的絕對路徑（有無結尾斜線都行）能換算成 bin/python；不是絕對路徑、只有根目錄或空字串時要丟出 ValueError。"""
        self.assertEqual(_virtualenv_python("/opt/venv"), "/opt/venv/bin/python")
        self.assertEqual(_virtualenv_python("/opt/venv/"), "/opt/venv/bin/python")
        for environment in ("opt/venv", "/", ""):
            with self.subTest(environment=environment), self.assertRaises(ValueError):
                _virtualenv_python(environment)

    def test_python_version_file_value_requires_major_minor(self):
        """.python-version 去掉前後空白後必須是 X.Y；空的、含修訂號或寫成其他格式時要丟出 ValueError。"""
        self.assertEqual(_python_version_file_value("3.12\n"), "3.12")
        for text in ("", "\n", "3.12.1\n", "3\n", "cpython-3.12\n", "3.12\n3.13\n"):
            with self.subTest(text=text), self.assertRaises(ValueError):
                _python_version_file_value(text)

    def test_requires_python_floor_requires_lower_bound_only(self):
        """requires-python 必須剛好是 >=X.Y；有上限、用 == 或其他寫法時都要丟出 ValueError。"""
        self.assertEqual(_requires_python_floor(">=3.12"), "3.12")
        for requires_python in (">=3.12,<3.14", "==3.12", ">3.12", ">=3.12.1", "3.12", ""):
            with self.subTest(requires_python=requires_python), self.assertRaises(ValueError):
                _requires_python_floor(requires_python)

    def test_ruff_target_to_python_converts_target(self):
        """ruff 的 target-version 能換算成 Python 版本；格式不對時要丟出 ValueError。"""
        self.assertEqual(_ruff_target_to_python("py312"), "3.12")
        self.assertEqual(_ruff_target_to_python("py39"), "3.9")
        self.assertNotEqual(_ruff_target_to_python("py313"), _python_version_file_value("3.12\n"))
        for target in ("3.12", "py3", "py", "py3.12", "py3123"):
            with self.subTest(target=target), self.assertRaises(ValueError):
                _ruff_target_to_python(target)

    def test_toml_value_requires_existing_setting(self):
        """pyproject.toml 缺少要檢查的設定時要丟出 ValueError，不能當成沒事。"""
        data = {"tool": {"uv": {"required-version": "==0.13.10"}}}
        self.assertEqual(_toml_value(data, "tool", "uv", "required-version"), "==0.13.10")
        with self.assertRaises(ValueError):
            _toml_value(data, "tool", "ruff", "target-version")
        with self.assertRaises(ValueError):
            _toml_value(data, "project", "requires-python")

    def test_ruff_unsafe_fixes_is_off_by_default(self):
        """沒設定 unsafe-fixes、設成 false，或另外設了 extend-safe-fixes 時都算沒打開，檢查會通過。"""
        for pyproject in (
            {},
            {"tool": {"uv": {"required-version": "==0.13.10"}}},
            {"tool": {"ruff": {"line-length": 120}}},
            {"tool": {"ruff": {"unsafe-fixes": False}}},
            {"tool": {"ruff": {"lint": {"extend-safe-fixes": ["UP"]}}}},
            {"tool": {"ruff": {"unsafe-fixes": False, "lint": {"extend-safe-fixes": ["UP", "B"]}}}},
        ):
            with self.subTest(pyproject=pyproject):
                self.assertFalse(_ruff_unsafe_fixes(pyproject))

    def test_ruff_unsafe_fixes_enabled_is_detected(self):
        """[tool.ruff] 把 unsafe-fixes 設為 true 時要被讀出來（對應的檢查會失敗），即使同時設了 extend-safe-fixes 也一樣。"""
        for pyproject in (
            {"tool": {"ruff": {"unsafe-fixes": True}}},
            {"tool": {"ruff": {"unsafe-fixes": True, "lint": {"extend-safe-fixes": ["UP"]}}}},
        ):
            with self.subTest(pyproject=pyproject):
                self.assertTrue(_ruff_unsafe_fixes(pyproject))

    def test_ruff_unsafe_fixes_ignores_lint_table(self):
        """只有 [tool.ruff] 這一層的 unsafe-fixes 才算；[tool.ruff.lint] 底下的同名設定不是 Ruff 認得的位置，不影響結果。"""
        self.assertFalse(_ruff_unsafe_fixes({"tool": {"ruff": {"lint": {"unsafe-fixes": True}}}}))

    def test_ruff_unsafe_fixes_requires_boolean(self):
        """unsafe-fixes 不是 true 或 false（例如字串、數字、清單）時要丟出 ValueError，不能當成沒打開。"""
        for value in ("true", "false", 1, 0, ["UP"]):
            with self.subTest(value=value), self.assertRaises(ValueError):
                _ruff_unsafe_fixes({"tool": {"ruff": {"unsafe-fixes": value}}})

    def test_ruff_unsafe_fixes_reason_explains_why(self):
        """不安全修正的原因說明要提到自動修正 job 與沒有人審查，也要指出允許用 extend-safe-fixes。"""
        self.assertIn("自動修正 job", RUFF_UNSAFE_FIXES_REASON)
        self.assertIn("沒有人逐一審查", RUFF_UNSAFE_FIXES_REASON)
        self.assertIn("extend-safe-fixes", RUFF_UNSAFE_FIXES_REASON)

    def test_ruff_extend_not_set_passes(self):
        """沒有設定 extend 時檢查會通過；名字開頭相同的其他設定（extend-exclude、extend-safe-fixes 等）不算 extend。"""
        for pyproject in (
            {},
            {"tool": {"uv": {"required-version": "==0.13.10"}}},
            {"tool": {"ruff": {"line-length": 120}}},
            {"tool": {"ruff": {"extend-exclude": ["generated"]}}},
            {"tool": {"ruff": {"lint": {"extend-safe-fixes": ["UP"], "extend-select": ["B"]}}}},
        ):
            with self.subTest(pyproject=pyproject):
                self.assertIsNone(_ruff_extend(pyproject))

    def test_ruff_extend_is_detected(self):
        """[tool.ruff] 設定 extend（例如 base-ruff.toml）時要被讀出來，對應的檢查會失敗；不論同時有沒有設 unsafe-fixes 都一樣。"""
        for pyproject, expected in (
            ({"tool": {"ruff": {"extend": "base-ruff.toml"}}}, "base-ruff.toml"),
            ({"tool": {"ruff": {"extend": "../ruff.toml"}}}, "../ruff.toml"),
            ({"tool": {"ruff": {"extend": "base-ruff.toml", "unsafe-fixes": False}}}, "base-ruff.toml"),
        ):
            with self.subTest(pyproject=pyproject):
                self.assertEqual(_ruff_extend(pyproject), expected)

    def test_ruff_extend_reason_explains_why(self):
        """extend 的原因說明要提到被引用的檔案看守不到、可能打開不安全的修正，也要指引設定直接寫在這份 pyproject.toml。"""
        self.assertIn("unsafe-fixes", RUFF_EXTEND_REASON)
        self.assertIn("不會去追蹤被引用的檔案", RUFF_EXTEND_REASON)
        self.assertIn("直接寫在 apps/backend/pyproject.toml", RUFF_EXTEND_REASON)

    def _write_file(self, root, relative_path, text=""):
        """在 root 底下建立 relative_path 這個檔案（需要的子資料夾一併建立），內容為 text。"""
        path = root / relative_path
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text, encoding="utf-8")

    def test_find_extra_ruff_configs_finds_ruff_toml_files(self):
        """root 與任何子資料夾裡的 ruff.toml、.ruff.toml 都要被找出來，回傳依字母排序、用 / 分隔的相對路徑。"""
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            self._write_file(root, "tests/ruff.toml", "line-length = 100\n")
            self._write_file(root, "src/routes/.ruff.toml", "line-length = 100\n")
            self._write_file(root, "ruff.toml", "line-length = 100\n")
            self.assertEqual(
                _find_extra_ruff_configs(root),
                ["ruff.toml", "src/routes/.ruff.toml", "tests/ruff.toml"],
            )

    def test_find_extra_ruff_configs_finds_root_hidden_ruff_toml(self):
        """root 自己那一層的 .ruff.toml 也會被找出來。"""
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            self._write_file(root, ".ruff.toml", "line-length = 100\n")
            self.assertEqual(_find_extra_ruff_configs(root), [".ruff.toml"])

    def test_find_extra_ruff_configs_finds_pyproject_with_ruff_table(self):
        """子資料夾裡含 [tool.ruff]（包含只有 [tool.ruff.lint] 這類子表）的 pyproject.toml 要被找出來。"""
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            self._write_file(root, "tests/pyproject.toml", "[tool.ruff]\nline-length = 100\n")
            self._write_file(root, "src/pyproject.toml", '[tool.ruff.lint]\nselect = ["E"]\n')
            self.assertEqual(
                _find_extra_ruff_configs(root),
                ["src/pyproject.toml", "tests/pyproject.toml"],
            )

    def test_find_extra_ruff_configs_ignores_root_pyproject_and_pyproject_without_ruff(self):
        """root 自己的 pyproject.toml 不算；子資料夾的 pyproject.toml 沒有 [tool.ruff] 時 Ruff 會略過，也不算。"""
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            self._write_file(root, "pyproject.toml", "[tool.ruff]\nline-length = 120\n")
            self._write_file(root, "docs/pyproject.toml", '[project]\nname = "docs"\n')
            self._write_file(root, "tools/pyproject.toml", '[tool.uv]\nrequired-version = "==0.13.10"\n')
            self._write_file(root, "src/app.py", "print('hello')\n")
            self.assertEqual(_find_extra_ruff_configs(root), [])

    def test_find_extra_ruff_configs_skips_non_source_dirs(self):
        """虛擬環境、快取、git 資料與名稱以 . 開頭的資料夾不屬於專案原始碼，裡面的設定檔不算。"""
        for dir_name in (".venv", ".ruff_cache", "__pycache__", ".git", ".pytest_cache", ".hidden"):
            with self.subTest(dir_name=dir_name), tempfile.TemporaryDirectory() as directory:
                root = pathlib.Path(directory)
                self._write_file(root, f"{dir_name}/ruff.toml", "line-length = 100\n")
                self._write_file(root, f"{dir_name}/lib/.ruff.toml", "line-length = 100\n")
                self._write_file(root, f"{dir_name}/pyproject.toml", "[tool.ruff]\nline-length = 100\n")
                self.assertEqual(_find_extra_ruff_configs(root), [])

    def test_find_extra_ruff_configs_skips_non_source_dirs_at_any_depth(self):
        """在更深的子資料夾裡的 .venv 一樣要略過，但同一層旁邊的一般資料夾仍然要檢查。"""
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            self._write_file(root, "src/.venv/lib/ruff.toml", "line-length = 100\n")
            self._write_file(root, "src/pkg/ruff.toml", "line-length = 100\n")
            self.assertEqual(_find_extra_ruff_configs(root), ["src/pkg/ruff.toml"])

    def test_find_extra_ruff_configs_skips_listed_dirs(self):
        """skip_dirs 列出的資料夾（例如 UV_PROJECT_ENVIRONMENT 指向的虛擬環境）整個略過，其他資料夾仍然要檢查。"""
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            self._write_file(root, "envs/py/ruff.toml", "line-length = 100\n")
            self._write_file(root, "envs/py/lib/pyproject.toml", "[tool.ruff]\nline-length = 100\n")
            self._write_file(root, "envs/other/ruff.toml", "line-length = 100\n")
            self.assertEqual(
                _find_extra_ruff_configs(root),
                ["envs/other/ruff.toml", "envs/py/lib/pyproject.toml", "envs/py/ruff.toml"],
            )
            self.assertEqual(
                _find_extra_ruff_configs(root, [root / "envs" / "py"]),
                ["envs/other/ruff.toml"],
            )

    def test_find_extra_ruff_configs_requires_readable_pyproject(self):
        """子資料夾的 pyproject.toml 不是合法的 TOML 時，無法判斷有沒有 [tool.ruff]，要丟出 ValueError。"""
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            self._write_file(root, "src/pyproject.toml", "這不是 toml = = =\n")
            with self.assertRaises(ValueError):
                _find_extra_ruff_configs(root)

    def test_find_extra_ruff_configs_does_not_follow_symlinks(self):
        """捷徑（符號連結）指到別處的資料夾不會被走進去，不會因為指到 root 外面而誤報，也不會因為繞圈而卡住。"""
        with tempfile.TemporaryDirectory() as directory, tempfile.TemporaryDirectory() as outside:
            root = pathlib.Path(directory)
            self._write_file(pathlib.Path(outside), "ruff.toml", "line-length = 100\n")
            (root / "linked").symlink_to(outside, target_is_directory=True)
            (root / "loop").symlink_to(root, target_is_directory=True)
            self.assertEqual(_find_extra_ruff_configs(root), [])

    def test_virtualenv_skip_dirs_follows_uv_rules(self):
        """沒設定或空字串時沒有要略過的資料夾；相對路徑從 root 算起，絕對路徑照原樣使用。"""
        root = pathlib.Path("/work/backend")
        self.assertEqual(_virtualenv_skip_dirs(root, None), ())
        self.assertEqual(_virtualenv_skip_dirs(root, ""), ())
        self.assertEqual(_virtualenv_skip_dirs(root, "envs/py"), (root / "envs" / "py",))
        self.assertEqual(_virtualenv_skip_dirs(root, "/opt/venv"), (pathlib.Path("/opt/venv"),))

    def test_virtualenv_skip_dirs_skips_relative_environment_inside_root(self):
        """UV_PROJECT_ENVIRONMENT 是 root 底下的相對路徑時，算出來的資料夾交給 _find_extra_ruff_configs 就會被略過。"""
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            self._write_file(root, "envs/py/ruff.toml", "line-length = 100\n")
            self._write_file(root, "src/ruff.toml", "line-length = 100\n")
            skip_dirs = _virtualenv_skip_dirs(root, "envs/py")
            self.assertEqual(_find_extra_ruff_configs(root, skip_dirs), ["src/ruff.toml"])


if __name__ == "__main__":
    unittest.main()
