"""看守 Dockerfile 與映像：Dockerfile 寫的版本、映像摘要、入口點與預先編譯步驟，必須和其他設定檔對得上。

Dockerfile 與 pyproject.toml、.python-version 各自寫著同一件事的版本。只改其中一處、忘了改另一處時，建置出來的映像就會和 CI 的環境不一致，
而且不會立刻出錯，要等到部署後才發現。例如：
- Playwright：pyproject.toml 鎖定的 Playwright，若和 Dockerfile 基底映像預先裝好的瀏覽器版本不同，
  虛擬環境裡的 Playwright 就找不到它要用的瀏覽器。
- uv：CI 依 pyproject.toml 的 required-version 安裝 uv，Dockerfile 另外從映像複製 uv；
  兩邊版本不同，本機、CI 與映像安裝依賴的行為就可能不一樣。
  repo 根目錄的 Dev Container（.devcontainer/Dockerfile）也從同一個 uv 映像複製 uv，映像參照（標籤與摘要）必須和 Dockerfile 的逐字相同，
  否則開發環境的 uv 會和 required-version 不同，uv 直接拒絕處理這個專案。
- Python：.python-version 決定本機與 CI 用的 Python 次版本，Dockerfile 的 UV_PYTHON 決定映像裡的虛擬環境用哪個 Python，兩邊必須一致；
  pyproject.toml 的 requires-python 下限與 ruff 的 target-version 也必須和 .python-version 一致，那兩項由 test_build_config_versions.py 檢查。
- 入口點：Dockerfile 的 ENTRYPOINT 以絕對路徑執行虛擬環境的 python，路徑必須和 UV_PROJECT_ENVIRONMENT 對得上，否則映像找不到 python。
- 映像摘要：Dockerfile 的 Playwright 基底映像與 uv 映像都必須以 tag@sha256:<digest> 固定。tag 可以被發布者重新指向別的內容，
  摘要鎖定的是確切內容，正式映像才能重現；升級時版號與摘要要一起改，沒帶摘要或摘要格式不對（不是剛好 64 碼小寫十六進位）都會被擋下來。
- 預先編譯：UV_COMPILE_BYTECODE 只編譯虛擬環境裡的套件，COPY src/ 進來的應用程式碼沒有 .pyc，Lambda 的檔案系統唯讀，
  每次冷啟動都得重新編譯；所以 Dockerfile 必須在 COPY src/ 之後，以虛擬環境的 python 執行 compileall 編譯 /var/task。

路徑與讀檔函式等共用內容放在 build_config_support.py。
找不到、格式不對或有重複時一律以 ValueError 大聲失敗，不會因為「找不到」而默默通過。
"""

import json
import re
import shlex
import unittest

from build_config_support import (
    PLAYWRIGHT_PIN_REASON,
    _find_requirement,
    _pinned_version,
    _python_version_file_value,
    _read_devcontainer_dockerfile,
    _read_dockerfile,
    _read_pyproject,
    _read_python_version,
    _toml_value,
    _uv_required_version,
)

# IMAGE_DIGEST_REASON 說明 Dockerfile 的映像為什麼必須以 digest 固定、升級時怎麼處理、怎麼查 digest，會附在錯誤訊息後面。
IMAGE_DIGEST_REASON = (
    "映像的 tag（例如 v1.65.3-noble、0.13.10）可以被發布者重新指向別的內容，同一個 tag 今天和明天建出來的映像可能不一樣；"
    "digest（寫在 tag 後面的 @sha256: 加上 64 碼小寫十六進位）鎖定的是映像的確切內容，正式映像才能重現。"
    "所以 Dockerfile 的 Playwright 基底映像與 uv 映像都要寫成 tag@sha256:<digest>，升級時 tag 的版號與 digest 要一起改。"
    "查 digest 請執行 docker buildx imagetools inspect <映像:tag>，取輸出最上方的 Digest（多架構 index 的 digest，"
    "不是下面 Manifests 清單裡單一架構的 digest）。"
)

# COMPILE_STEP_REASON 說明 Dockerfile 為什麼要在 COPY src/ 之後預先編譯應用程式碼、該怎麼寫，會附在錯誤訊息後面。
COMPILE_STEP_REASON = (
    "UV_COMPILE_BYTECODE=1 只會編譯虛擬環境裡的套件，從 src/ 複製進映像的應用程式碼沒有 .pyc；"
    "Lambda 的檔案系統唯讀，沒有預先編譯好的 .pyc，每次冷啟動都得在記憶體裡重新編譯，啟動會變慢。"
    "所以 Dockerfile 要在 COPY src/ 之後，用虛擬環境的 python（不是系統 python，編譯出來的版本才和執行時一致）"
    "執行 <python> -m compileall <資料夾>，資料夾要寫 ${LAMBDA_TASK_ROOT}（或 /var/task）。"
)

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

# _SHA256_DIGEST 比對完整的映像摘要：sha256: 後面剛好 64 碼小寫十六進位。上面兩個標籤的規則為了只取版號，對摘要不限長度，
# 摘要的精確檢查（長度、大小寫）統一由這個規則負責。
_SHA256_DIGEST = re.compile(r"sha256:[0-9a-f]{64}")

# _UV_PYTHON_LINE 比對 Dockerfile 中單獨設定 UV_PYTHON 的 ENV 行（值可加雙引號），第二個群組是值。
_UV_PYTHON_LINE = re.compile(r'^[ \t]*(?i:ENV)[ \t]+UV_PYTHON=("?)([^\s"]+)\1[ \t]*$', re.MULTILINE)

# _UV_PROJECT_ENVIRONMENT_LINE 比對 Dockerfile 中單獨設定 UV_PROJECT_ENVIRONMENT 的 ENV 行（值可加雙引號），第二個群組是虛擬環境路徑。
_UV_PROJECT_ENVIRONMENT_LINE = re.compile(
    r'^[ \t]*(?i:ENV)[ \t]+UV_PROJECT_ENVIRONMENT=("?)([^\s"]+)\1[ \t]*$', re.MULTILINE
)

# _ENTRYPOINT_LINE 比對 Dockerfile 中的 ENTRYPOINT 行，第一個群組是 ENTRYPOINT 後面的整段內容（應為 JSON 陣列）。
_ENTRYPOINT_LINE = re.compile(r"^[ \t]*(?i:ENTRYPOINT)[ \t]+(.*?)[ \t]*$", re.MULTILINE)

# _COPY_SRC_LINE 比對 Dockerfile 中把 src/ 複製進映像的 COPY 行（src 或 src/ 當來源）；--from 這種從別的映像複製的寫法不算。
_COPY_SRC_LINE = re.compile(r"^[ \t]*(?i:COPY)[ \t]+(?:--(?!from)\S+[ \t]+)*src/?[ \t]+\S")

# _RUN_LINE 比對 Dockerfile 中的 RUN 行，第一個群組是 RUN 後面的整段命令。
_RUN_LINE = re.compile(r"^[ \t]*(?i:RUN)[ \t]+(.*?)[ \t]*$")

# _COMPILE_COMMAND_SEPARATORS 是 shell 串接多個命令用的符號；解析 compileall 的參數時，遇到它們就代表這個命令結束了。
_COMPILE_COMMAND_SEPARATORS = frozenset({"&&", "||", ";", "|"})

# _APP_ROOT_PATHS 是 compileall 允許的編譯對象（已去掉結尾斜線）：應用程式碼放的資料夾，也就是 ${LAMBDA_TASK_ROOT}，Lambda 固定是 /var/task。
_APP_ROOT_PATHS = frozenset({"${LAMBDA_TASK_ROOT}", "$LAMBDA_TASK_ROOT", "/var/task"})

# _LINE_CONTINUATION 比對 Dockerfile 行尾的反斜線（後面可以有空白）與換行，也就是「指令接到下一行」的寫法。
_LINE_CONTINUATION = re.compile(r"\\[ \t]*\n")


def _dockerfile_instructions(dockerfile_text):
    """整理 Dockerfile 的文字，讓每個指令只佔一行，方便逐行比對。

    先去掉以 # 開頭的註解行，避免註解中提到的映像名稱被誤當成真正的設定；
    再把行尾的反斜線（後面可以有空白）和換行換成一個空白，讓拆成多行的指令接回一行，
    例如分兩行寫的 ENTRYPOINT [ ... ] 才能當成一個完整的 JSON 陣列讀取。Docker 也是先略過註解行再接續多行指令。
    """
    lines = dockerfile_text.splitlines()
    text = "\n".join(line for line in lines if not line.lstrip().startswith("#"))
    return _LINE_CONTINUATION.sub(" ", text)


def _playwright_base_tag(dockerfile_text):
    """從 Dockerfile 取出 Playwright 基底映像冒號後面的整段標籤（有的話連 @sha256 摘要一起）；必須剛好一行 FROM，否則丟出 ValueError。"""
    tags = _PLAYWRIGHT_FROM_LINE.findall(_dockerfile_instructions(dockerfile_text))
    if len(tags) != 1:
        raise ValueError(
            "Dockerfile 必須剛好有一行以 mcr.microsoft.com/playwright/python 為基底映像的 FROM，"
            f"但實際找到 {len(tags)} 行。"
        )
    return tags[0]


def _playwright_base_version(dockerfile_text):
    """從 Dockerfile 的 Playwright 基底映像標籤（vX.Y.Z-<系統>）取出 X.Y.Z；找不到、重複或格式不對時丟出 ValueError。"""
    tag = _playwright_base_tag(dockerfile_text)
    match = _PLAYWRIGHT_TAG.fullmatch(tag)
    if match is None:
        raise ValueError(
            f"Dockerfile 的 Playwright 基底映像標籤「{tag}」格式不對，必須是 vX.Y.Z-<系統>（例如 v1.65.3-noble）。"
        )
    return match.group(1)


def _uv_image_tag(dockerfile_text):
    """從 Dockerfile 取出 ghcr.io/astral-sh/uv: 冒號後面的整段標籤（有的話連 @sha256 摘要一起）；必須剛好一處，否則丟出 ValueError。"""
    tags = _UV_IMAGE.findall(_dockerfile_instructions(dockerfile_text))
    if len(tags) != 1:
        raise ValueError(f"Dockerfile 必須剛好有一處 ghcr.io/astral-sh/uv:<版本>，但實際找到 {len(tags)} 處。")
    return tags[0]


def _uv_image_version(dockerfile_text):
    """從 Dockerfile 的 ghcr.io/astral-sh/uv:<版本> 取出版本；找不到、重複或格式不對時丟出 ValueError。"""
    tag = _uv_image_tag(dockerfile_text)
    match = _UV_TAG.fullmatch(tag)
    if match is None:
        raise ValueError(f"Dockerfile 的 uv 映像標籤「{tag}」格式不對，必須是固定的 X.Y.Z（例如 0.13.10）。")
    return match.group(1)


def _image_digest(tag, image_name, *, reason=""):
    """從映像標籤（例如 v1.65.3-noble@sha256:<64 碼>）取出 digest（sha256:<64 碼小寫十六進位>）。

    標籤後面完全沒有 @（沒有固定 digest）時回傳 None，由呼叫端決定怎麼處理；
    有 @ 但後面不是剛好「sha256: 加 64 碼小寫十六進位」（長度不對、有大寫、不是十六進位、只有 @sha256:、寫了兩次 @ 等）時，
    代表 digest 寫壞了，丟出 ValueError，image_name 與 reason 會附在訊息裡。
    """
    _, separator, digest = tag.partition("@")
    if not separator:
        return None
    if _SHA256_DIGEST.fullmatch(digest) is None:
        raise ValueError(
            f"Dockerfile 的 {image_name}標籤「{tag}」帶了 @，但後面「{digest}」不是 sha256: 加上剛好 64 碼小寫十六進位的 digest。{reason}"
        )
    return digest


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


def _compile_step_program(dockerfile_text, *, reason=""):
    """檢查 Dockerfile 在 COPY src/ 之後有預先編譯應用程式碼的步驟，並取出它執行的 python（照 Dockerfile 的寫法，不展開變數）。

    必須剛好有一行 COPY src/ 與一個執行 compileall 的 RUN；RUN 要排在 COPY src/ 之後，
    寫成 <python> -m compileall ... <資料夾>，而且資料夾要是 ${LAMBDA_TASK_ROOT}（或 $LAMBDA_TASK_ROOT、/var/task，結尾斜線不拘）。
    只認 -m compileall 這種寫法；其中任何一項不符都丟出 ValueError，reason 會附在訊息後面。
    取出的 python 是不是虛擬環境的那一個，由呼叫端自行比對（見 _expand_variable）。
    """
    lines = _dockerfile_instructions(dockerfile_text).splitlines()
    copy_indexes = [index for index, line in enumerate(lines) if _COPY_SRC_LINE.match(line)]
    if len(copy_indexes) != 1:
        raise ValueError(f"Dockerfile 必須剛好有一行 COPY src/ ...，但實際找到 {len(copy_indexes)} 行。{reason}")
    steps = []
    for index, line in enumerate(lines):
        match = _RUN_LINE.match(line)
        # 先用字串比對挑出可能的步驟，才去拆解命令，避免無關的 RUN 因為引號寫法特殊而誤報。
        if match is None or "compileall" not in match.group(1):
            continue
        try:
            tokens = shlex.split(match.group(1))
        except ValueError as error:
            raise ValueError(f"Dockerfile 的 RUN「{match.group(1)}」無法拆解，請確認引號有成對。") from error
        if "compileall" in tokens:
            steps.append((index, tokens))
    if len(steps) != 1:
        raise ValueError(
            "Dockerfile 必須剛好有一個執行 compileall 的 RUN 步驟（寫成 <python> -m compileall <資料夾>），"
            f"但實際找到 {len(steps)} 個。{reason}"
        )
    index, tokens = steps[0]
    if index < copy_indexes[0]:
        raise ValueError(
            f"Dockerfile 執行 compileall 的 RUN 排在 COPY src/ 之前，那時還沒有應用程式碼可以編譯。{reason}"
        )
    position = tokens.index("compileall")
    if position < 2 or tokens[position - 1] != "-m":
        raise ValueError(
            f"Dockerfile 的 compileall 必須寫成 <python> -m compileall <資料夾>，但實際是「{' '.join(tokens)}」。{reason}"
        )
    targets = []
    for token in tokens[position + 1 :]:
        # 遇到串接下一個命令的符號就結束，後面的詞不屬於這個 compileall。
        if token in _COMPILE_COMMAND_SEPARATORS:
            break
        targets.append(token.rstrip("/"))
    if not any(target in _APP_ROOT_PATHS for target in targets):
        raise ValueError(
            f"Dockerfile 的 compileall 沒有編譯應用程式碼所在的資料夾（必須是 ${{LAMBDA_TASK_ROOT}} 或 /var/task），實際的參數是「{' '.join(tokens[position + 1 :])}」。{reason}"
        )
    return tokens[position - 2]


def _expand_variable(text, name, value):
    """把 text 裡的 ${name} 與 $name（後面不能緊接著變數名稱的字元）換成 value，沒有這個變數就原樣回傳。

    Dockerfile 的 RUN 以 shell 執行，可以用 ${UV_PROJECT_ENVIRONMENT} 引用 ENV 設定的值；
    測試要拿它和算出來的虛擬環境 python 路徑比對，所以先照 shell 的規則把變數展開。
    """
    pattern = re.compile(rf"\$\{{{re.escape(name)}\}}|\${re.escape(name)}(?![A-Za-z0-9_])")
    # 用函式回傳 value，才不會把 value 裡的反斜線當成取代規則的跳脫字元。
    return pattern.sub(lambda _: value, text)


def _locked_playwright_version(pyproject):
    """取出 pyproject.toml 的 [project].dependencies 中固定的 Playwright 版本。"""
    requirement = _find_requirement(_toml_value(pyproject, "project", "dependencies"), "playwright")
    return _pinned_version(requirement, "playwright", reason=PLAYWRIGHT_PIN_REASON)


def _locked_uv_version(pyproject):
    """取出 pyproject.toml 的 [tool.uv] required-version 固定的 uv 版本。"""
    return _uv_required_version(_toml_value(pyproject, "tool", "uv", "required-version"))


class DockerfileConsistencyTest(unittest.TestCase):
    """讀取真正的 Dockerfile、pyproject.toml 與 .python-version，確認 Dockerfile 的映像、版本、入口點與預先編譯步驟都對得上。"""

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

    def test_devcontainer_uv_image_matches_lambda_image(self):
        """Dev Container 複製 uv 的映像參照（標籤與 @sha256 摘要）必須和 Dockerfile 的 uv 映像逐字相同。

        Dockerfile 的 uv 映像已由上面兩個測試確認等於 required-version、而且帶摘要，所以兩邊逐字相同，
        Dev Container 的 uv 也就是 required-version 的版本，內容也和 Lambda 映像裡的 uv 相同。
        """
        devcontainer_tag = _uv_image_tag(_read_devcontainer_dockerfile())
        lambda_tag = _uv_image_tag(_read_dockerfile())
        self.assertEqual(
            devcontainer_tag,
            lambda_tag,
            f".devcontainer/Dockerfile 的 uv 映像是「{devcontainer_tag}」，但 apps/backend/Dockerfile 的是「{lambda_tag}」。"
            "兩邊必須逐字相同（標籤與 @sha256 摘要都一樣），開發環境的 uv 才會等於 pyproject.toml 的 required-version："
            "升級 uv 時 required-version、apps/backend/Dockerfile 與 .devcontainer/Dockerfile 要一起改。",
        )

    def test_playwright_base_image_is_pinned_by_digest(self):
        """Dockerfile 的 Playwright 基底映像必須帶 @sha256: 加上剛好 64 碼小寫十六進位的 digest，正式映像才能重現。"""
        digest = _image_digest(
            _playwright_base_tag(_read_dockerfile()), "Playwright 基底映像", reason=IMAGE_DIGEST_REASON
        )
        self.assertIsNotNone(
            digest,
            "Dockerfile 的 Playwright 基底映像只有 tag、沒有以 @sha256:<digest> 固定。"
            f"{IMAGE_DIGEST_REASON}請在 Dockerfile 第一行的映像 tag 後面補上 @sha256:<digest>。",
        )

    def test_uv_image_is_pinned_by_digest(self):
        """Dockerfile 複製 uv 的映像必須帶 @sha256: 加上剛好 64 碼小寫十六進位的 digest，正式映像才能重現。"""
        digest = _image_digest(_uv_image_tag(_read_dockerfile()), "uv 映像", reason=IMAGE_DIGEST_REASON)
        self.assertIsNotNone(
            digest,
            "Dockerfile 的 uv 映像只有 tag、沒有以 @sha256:<digest> 固定。"
            f"{IMAGE_DIGEST_REASON}請在 Dockerfile 的 ghcr.io/astral-sh/uv: 版本後面補上 @sha256:<digest>。",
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

    def test_dockerfile_precompiles_app_code_with_virtualenv_python(self):
        """Dockerfile 必須在 COPY src/ 之後，以虛擬環境的 python 執行 compileall 編譯 ${LAMBDA_TASK_ROOT}，冷啟動才不用重新編譯。"""
        dockerfile = _read_dockerfile()
        environment = _uv_project_environment(dockerfile)
        expected = _virtualenv_python(environment)
        # 步驟不存在、排在 COPY src/ 之前或編譯對象不對時，這裡就會丟出 ValueError 並說明原因。
        written = _compile_step_program(dockerfile, reason=COMPILE_STEP_REASON)
        program = _expand_variable(written, "UV_PROJECT_ENVIRONMENT", environment)
        self.assertEqual(
            program,
            expected,
            f"Dockerfile 預先編譯應用程式碼用的是 {written}（展開後是 {program}），但 UV_PROJECT_ENVIRONMENT 指向的虛擬環境 python 是 {expected}。"
            f"必須用虛擬環境的 python，不能用系統 python。{COMPILE_STEP_REASON}",
        )


class DockerfileParsingTest(unittest.TestCase):
    """直接餵「版本不一致或格式不對」的 Dockerfile 文字給解析函式，確認不一致會被比對出來、格式不對會大聲失敗。"""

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

    def test_image_tag_functions_return_whole_tag(self):
        """取標籤的函式要回傳冒號後面的整段（連 @sha256 摘要一起）；找不到或重複時丟出 ValueError，註解裡提到的映像不算數。"""
        digest = "sha256:" + "c" * 64
        self.assertEqual(
            _playwright_base_tag(f"FROM mcr.microsoft.com/playwright/python:v1.65.3-noble@{digest} AS base\n"),
            f"v1.65.3-noble@{digest}",
        )
        self.assertEqual(
            _playwright_base_tag("FROM mcr.microsoft.com/playwright/python:v1.65.3-noble\n"), "v1.65.3-noble"
        )
        self.assertEqual(
            _uv_image_tag(
                f"# 範例：ghcr.io/astral-sh/uv:9.9.9\nCOPY --from=ghcr.io/astral-sh/uv:0.13.10@{digest} /uv /bin/uv\n"
            ),
            f"0.13.10@{digest}",
        )
        with self.assertRaises(ValueError):
            _playwright_base_tag("FROM python:3.12\n")
        with self.assertRaises(ValueError):
            _uv_image_tag("FROM scratch\n")

    def test_image_digest_reads_valid_digest(self):
        """tag 後面帶 @sha256: 加上剛好 64 碼小寫十六進位時，取出 sha256:<64 碼>；不論 tag 長什麼樣子都一樣。"""
        digest = "sha256:" + "0123456789abcdef" * 4
        for tag in (f"v1.65.3-noble@{digest}", f"0.13.10@{digest}", f"latest@{digest}"):
            with self.subTest(tag=tag):
                self.assertEqual(_image_digest(tag, "映像"), digest)

    def test_image_digest_is_none_without_digest(self):
        """tag 後面完全沒有 @（沒有固定 digest）時回傳 None，由呼叫端決定怎麼處理，不丟出錯誤。"""
        for tag in ("v1.65.3-noble", "0.13.10", ""):
            with self.subTest(tag=tag):
                self.assertIsNone(_image_digest(tag, "映像"))

    def test_image_digest_rejects_malformed_digest(self):
        """有 @ 但 digest 寫壞（長度不對、大寫、不是十六進位、只有 @ 或 @sha256:、演算法不對、寫兩次）時，都要丟出 ValueError。"""
        hex64 = "a" * 64
        for tag in (
            "v1.65.3-noble@",
            "v1.65.3-noble@sha256:",
            f"v1.65.3-noble@sha256:{'a' * 63}",
            f"v1.65.3-noble@sha256:{'a' * 65}",
            f"v1.65.3-noble@sha256:{'A' * 64}",
            f"v1.65.3-noble@sha256:{'a' * 63}g",
            f"v1.65.3-noble@sha1:{'a' * 40}",
            f"v1.65.3-noble@SHA256:{hex64}",
            f"v1.65.3-noble@{hex64}",
            f"v1.65.3-noble@sha256:{hex64}@sha256:{hex64}",
        ):
            with self.subTest(tag=tag), self.assertRaises(ValueError):
                _image_digest(tag, "映像")

    def test_image_digest_error_names_image_and_explains_reason(self):
        """digest 寫壞的錯誤訊息要指出是哪個映像，並附上呼叫端給的原因（為什麼要固定、怎麼查 digest）。"""
        with self.assertRaises(ValueError) as context:
            _image_digest("0.13.10@sha256:abc", "uv 映像", reason=IMAGE_DIGEST_REASON)
        message = str(context.exception)
        self.assertIn("uv 映像", message)
        self.assertIn("docker buildx imagetools inspect", message)

    def test_image_digest_reads_digest_from_dockerfile_text_without_breaking_version_checks(self):
        """從 Dockerfile 文字取出兩種映像的 digest；沒帶 digest 時回傳 None；有沒有 digest 都不影響原本的版本比對。"""
        digest = "sha256:" + "b" * 64
        playwright = f"FROM mcr.microsoft.com/playwright/python:v1.65.3-noble@{digest}\n"
        uv = f"COPY --from=ghcr.io/astral-sh/uv:0.13.10@{digest} /uv /bin/uv\n"
        self.assertEqual(_image_digest(_playwright_base_tag(playwright), "Playwright 基底映像"), digest)
        self.assertEqual(_image_digest(_uv_image_tag(uv), "uv 映像"), digest)
        self.assertEqual(_playwright_base_version(playwright), "1.65.3")
        self.assertEqual(_uv_image_version(uv), "0.13.10")
        no_digest_playwright = "FROM mcr.microsoft.com/playwright/python:v1.65.3-noble\n"
        no_digest_uv = "COPY --from=ghcr.io/astral-sh/uv:0.13.10 /uv /bin/uv\n"
        self.assertIsNone(_image_digest(_playwright_base_tag(no_digest_playwright), "Playwright 基底映像"))
        self.assertIsNone(_image_digest(_uv_image_tag(no_digest_uv), "uv 映像"))

    def test_image_digest_reason_explains_why_and_how(self):
        """digest 的原因說明要寫出為什麼固定（tag 可被重新指向、digest 鎖定內容）、升級要一起改，以及怎麼查（多架構 index）。"""
        self.assertIn("重新指向", IMAGE_DIGEST_REASON)
        self.assertIn("鎖定的是映像的確切內容", IMAGE_DIGEST_REASON)
        self.assertIn("tag@sha256:<digest>", IMAGE_DIGEST_REASON)
        self.assertIn("一起改", IMAGE_DIGEST_REASON)
        self.assertIn("docker buildx imagetools inspect <映像:tag>", IMAGE_DIGEST_REASON)
        self.assertIn("多架構 index", IMAGE_DIGEST_REASON)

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

    def _dockerfile_with_compile_step(self, before_copy="", after_copy=""):
        """組出一份只有重點指令的 Dockerfile 文字：before_copy 接在 ENV 後面、放在 COPY src/ 之前，after_copy 放在 COPY src/ 之後。"""
        return "ENV UV_PROJECT_ENVIRONMENT=/opt/venv\n" + before_copy + "COPY src/ ${LAMBDA_TASK_ROOT}/\n" + after_copy

    def test_compile_step_program_reads_python_of_step_after_copy(self):
        """COPY src/ 之後有 <python> -m compileall <應用程式資料夾> 時，取出它的 python；變數、結尾斜線、引號、續行、串接命令都能解析。"""
        for compile_step, expected in (
            (
                "RUN ${UV_PROJECT_ENVIRONMENT}/bin/python -m compileall -q ${LAMBDA_TASK_ROOT}\n",
                "${UV_PROJECT_ENVIRONMENT}/bin/python",
            ),
            ("RUN /opt/venv/bin/python -m compileall -q /var/task\n", "/opt/venv/bin/python"),
            (
                "RUN $UV_PROJECT_ENVIRONMENT/bin/python -m compileall $LAMBDA_TASK_ROOT\n",
                "$UV_PROJECT_ENVIRONMENT/bin/python",
            ),
            ('run /opt/venv/bin/python -m compileall "${LAMBDA_TASK_ROOT}/"\n', "/opt/venv/bin/python"),
            ("RUN /opt/venv/bin/python -m compileall /var/task/\n", "/opt/venv/bin/python"),
            (
                "RUN /opt/venv/bin/python -m compileall -q \\\n    --invalidation-mode unchecked-hash \\\n    ${LAMBDA_TASK_ROOT}\n",
                "/opt/venv/bin/python",
            ),
            (
                "RUN chmod -R a+rX /var/task && /opt/venv/bin/python -m compileall -q /var/task\n",
                "/opt/venv/bin/python",
            ),
            (
                "RUN /opt/venv/bin/python -m compileall -q /var/task && chmod -R a+rX /var/task\n",
                "/opt/venv/bin/python",
            ),
            ("RUN python -m compileall -q ${LAMBDA_TASK_ROOT}\n", "python"),
        ):
            with self.subTest(compile_step=compile_step):
                dockerfile = self._dockerfile_with_compile_step(after_copy=compile_step)
                self.assertEqual(_compile_step_program(dockerfile), expected)

    def test_compile_step_program_ignores_comments_and_unrelated_steps(self):
        """註解裡提到 compileall 不算數；沒有 compileall 的其他 RUN（含引號寫法特殊的）不影響結果。"""
        dockerfile = self._dockerfile_with_compile_step(
            before_copy="# RUN python -m compileall /opt/venv\nRUN echo '引號沒有成對\n",
            after_copy="# 說明：RUN python -m compileall /var/task\nRUN /opt/venv/bin/python -m compileall -q /var/task\nRUN chmod -R 777 /ms-playwright\n",
        )
        self.assertEqual(_compile_step_program(dockerfile), "/opt/venv/bin/python")

    def test_compile_step_program_requires_compile_step(self):
        """沒有執行 compileall 的 RUN（含只出現在註解、用 python -c 呼叫、名字相近的套件）或沒有 COPY src/ 時，都要丟出 ValueError。"""
        copy_without_run = self._dockerfile_with_compile_step()
        for dockerfile in (
            "",
            copy_without_run,
            copy_without_run + "# RUN /opt/venv/bin/python -m compileall /var/task\n",
            copy_without_run + "RUN chmod -R 777 /ms-playwright\n",
            copy_without_run
            + "RUN /opt/venv/bin/python -c 'import compileall; compileall.compile_dir(\"/var/task\")'\n",
            copy_without_run + "RUN pip install compileall-helper\n",
            copy_without_run + 'RUN /opt/venv/bin/python -m compileall "/var/task\n',
            "ENV UV_PROJECT_ENVIRONMENT=/opt/venv\nRUN /opt/venv/bin/python -m compileall -q /var/task\n",
            "COPY --from=ghcr.io/astral-sh/uv:0.13.10 /uv /bin/uv\nCOPY pyproject.toml uv.lock ./\nRUN /opt/venv/bin/python -m compileall /var/task\n",
        ):
            with self.subTest(dockerfile=dockerfile), self.assertRaises(ValueError):
                _compile_step_program(dockerfile)

    def test_compile_step_program_requires_step_after_copy(self):
        """compileall 排在 COPY src/ 之前時，那時還沒有程式碼可以編譯，要丟出 ValueError 並指出順序不對。"""
        dockerfile = self._dockerfile_with_compile_step(
            before_copy="RUN /opt/venv/bin/python -m compileall -q /var/task\n"
        )
        with self.assertRaises(ValueError) as context:
            _compile_step_program(dockerfile)
        self.assertIn("排在 COPY src/ 之前", str(context.exception))

    def test_compile_step_program_requires_exactly_one_copy_and_one_step(self):
        """COPY src/ 或 compileall 的步驟重複出現時（不論前後），都要丟出 ValueError，不去猜該看哪一個。"""
        step = "RUN /opt/venv/bin/python -m compileall -q /var/task\n"
        for dockerfile in (
            self._dockerfile_with_compile_step(after_copy=step + step),
            self._dockerfile_with_compile_step(before_copy=step, after_copy=step),
            self._dockerfile_with_compile_step(after_copy="COPY src/ /var/task/\n" + step),
        ):
            with self.subTest(dockerfile=dockerfile), self.assertRaises(ValueError):
                _compile_step_program(dockerfile)

    def test_compile_step_program_requires_module_form(self):
        """compileall 必須寫成 <python> -m compileall；直接執行 compileall、沒有 python 或少了 -m 時，都要丟出 ValueError。"""
        for compile_step in (
            "RUN compileall -q /var/task\n",
            "RUN /opt/venv/bin/python compileall -q /var/task\n",
            "RUN -m compileall -q /var/task\n",
        ):
            with self.subTest(compile_step=compile_step), self.assertRaises(ValueError):
                _compile_step_program(self._dockerfile_with_compile_step(after_copy=compile_step))

    def test_compile_step_program_requires_app_root_target(self):
        """編譯對象必須是 ${LAMBDA_TASK_ROOT}（或 /var/task）本身；只編譯虛擬環境、其中一個子資料夾、當前資料夾，或對象在串接的下一個命令裡，都要丟出 ValueError。"""
        for compile_step in (
            "RUN /opt/venv/bin/python -m compileall -q /opt/venv\n",
            "RUN /opt/venv/bin/python -m compileall -q .\n",
            "RUN /opt/venv/bin/python -m compileall -q /var/task/routes\n",
            "RUN /opt/venv/bin/python -m compileall -q /var/taskx\n",
            "RUN /opt/venv/bin/python -m compileall -q /var\n",
            "RUN /opt/venv/bin/python -m compileall -q\n",
            "RUN /opt/venv/bin/python -m compileall -q /var/task/routes && chmod -R a+rX /var/task\n",
        ):
            with self.subTest(compile_step=compile_step), self.assertRaises(ValueError):
                _compile_step_program(self._dockerfile_with_compile_step(after_copy=compile_step))

    def test_compile_step_program_error_includes_reason(self):
        """步驟有問題的錯誤訊息要附上呼叫端給的原因，說明為什麼要預先編譯、該怎麼寫。"""
        with self.assertRaises(ValueError) as context:
            _compile_step_program(self._dockerfile_with_compile_step(), reason=COMPILE_STEP_REASON)
        self.assertIn("每次冷啟動都得在記憶體裡重新編譯", str(context.exception))

    def test_expand_variable_replaces_references_like_shell(self):
        """${NAME} 與 $NAME 都換成指定的值；名字只是開頭相同的其他變數、沒有變數的文字不會被動到，值裡的反斜線也原樣保留。"""
        for text in ("${UV_PROJECT_ENVIRONMENT}/bin/python", "$UV_PROJECT_ENVIRONMENT/bin/python"):
            with self.subTest(text=text):
                self.assertEqual(_expand_variable(text, "UV_PROJECT_ENVIRONMENT", "/opt/venv"), "/opt/venv/bin/python")
        for text in (
            "/opt/venv/bin/python",
            "python",
            "$UV_PROJECT_ENVIRONMENT_OTHER/bin/python",
            "${UV_PROJECT_ENVIRONMENT_OTHER}/bin/python",
            "$UV_PROJECT_ENVIRONMENTS/bin/python",
        ):
            with self.subTest(text=text):
                self.assertEqual(_expand_variable(text, "UV_PROJECT_ENVIRONMENT", "/opt/venv"), text)
        self.assertEqual(_expand_variable("$X", "X", "a\\1"), "a\\1")

    def test_compile_step_program_distinguishes_virtualenv_python_from_system_python(self):
        """用虛擬環境的 python（寫成變數或寫死路徑）展開後等於虛擬環境 python 的路徑；用系統 python 則不相等，比對會失敗。"""
        expected = _virtualenv_python("/opt/venv")
        for program in (
            "${UV_PROJECT_ENVIRONMENT}/bin/python",
            "$UV_PROJECT_ENVIRONMENT/bin/python",
            "/opt/venv/bin/python",
        ):
            with self.subTest(program=program):
                dockerfile = self._dockerfile_with_compile_step(
                    after_copy=f"RUN {program} -m compileall -q /var/task\n"
                )
                written = _compile_step_program(dockerfile)
                self.assertEqual(_expand_variable(written, "UV_PROJECT_ENVIRONMENT", "/opt/venv"), expected)
        for program in ("python", "python3", "/usr/bin/python3", "/usr/local/bin/python", "/opt/other/bin/python"):
            with self.subTest(program=program):
                dockerfile = self._dockerfile_with_compile_step(
                    after_copy=f"RUN {program} -m compileall -q /var/task\n"
                )
                written = _compile_step_program(dockerfile)
                self.assertNotEqual(_expand_variable(written, "UV_PROJECT_ENVIRONMENT", "/opt/venv"), expected)

    def test_compile_step_reason_explains_why_and_how(self):
        """預先編譯的原因說明要寫出為什麼（只編譯了虛擬環境、唯讀檔案系統、冷啟動）與該怎麼寫（COPY src/ 之後、虛擬環境的 python、compileall）。"""
        self.assertIn("UV_COMPILE_BYTECODE=1 只會編譯虛擬環境裡的套件", COMPILE_STEP_REASON)
        self.assertIn("唯讀", COMPILE_STEP_REASON)
        self.assertIn("冷啟動", COMPILE_STEP_REASON)
        self.assertIn("COPY src/ 之後", COMPILE_STEP_REASON)
        self.assertIn("虛擬環境的 python", COMPILE_STEP_REASON)
        self.assertIn("-m compileall", COMPILE_STEP_REASON)


if __name__ == "__main__":
    unittest.main()
