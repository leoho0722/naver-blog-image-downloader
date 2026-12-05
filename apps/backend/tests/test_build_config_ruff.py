"""看守「不安全的修正不能從 Ruff 的設定打開」：Ruff 的設定只能寫在 pyproject.toml，也不能有另外的設定檔。

Backend CI 的自動修正 job 會把 Ruff 的修正 commit 推回 PR，只能套用「安全的修正」（ruff check --fix，不帶 --unsafe-fixes），
因為不安全的修正可能改變程式行為，沒有人審查就不該自動推回。workflow 的旗標另有測試看守，但 Ruff 也能從設定檔打開不安全的修正，所以這裡確認：
- pyproject.toml 的 [tool.ruff] 沒有把 unsafe-fixes 設為 true。
- apps/backend 底下沒有另外的 Ruff 設定檔（Ruff 對每個檔案找「離它最近」的設定檔，子資料夾放一份就能繞過上面那一條）。
  隱藏資料夾（名稱以 . 開頭）也要檢查，因為 Ruff 會進去處理；只有 Ruff 預設就會排除的資料夾（見 _NON_SOURCE_DIR_NAMES）可以略過。
  這份清單是依某一版 Ruff 實測手寫的，所以也確認它記錄的 Ruff 版本（_NON_SOURCE_DIR_NAMES_RUFF_VERSION）等於 pyproject.toml 鎖定的 Ruff 版本，
  升級 Ruff 後不重新確認清單就無法通過測試。
- pyproject.toml 的 [tool.ruff] 沒有設定 extend（它會引入另一個設定檔，那個檔案可以打開 unsafe-fixes，這裡卻看不到）。
[tool.ruff.lint] 的 extend-safe-fixes 是逐條規則、經人審查後才把某些修正升為安全，允許使用，不在限制範圍內。

路徑與讀檔函式等共用內容放在 build_config_support.py。
找不到、格式不對或有重複時一律以 ValueError 大聲失敗，不會因為「找不到」而默默通過。
"""

import os
import pathlib
import re
import tempfile
import tomllib
import unittest

from build_config_support import BACKEND_DIR, _find_requirement, _read_pyproject, _toml_value

# RUFF_EXCLUDE_LIST_REASON 說明 Ruff 預設排除的資料夾清單為什麼綁定版本、升級 Ruff 後怎麼更新，會附在錯誤訊息後面。
RUFF_EXCLUDE_LIST_REASON = (
    "Ruff 預設會排除哪些資料夾（見 _NON_SOURCE_DIR_NAMES）是依某一版 Ruff 實測後手寫的，不同版本的預設清單可能不一樣，"
    "清單過期就可能多略過或漏掉某些資料夾裡的 Ruff 設定檔。"
    "升級 Ruff 後，請在 apps/backend 執行 uv run ruff check --show-settings .，查輸出裡 file_resolver.exclude 的清單，"
    "確認 _NON_SOURCE_DIR_NAMES 仍然對得上（有出入就補上或調整），再把 _NON_SOURCE_DIR_NAMES_RUFF_VERSION 改成新的 Ruff 版本。"
)

# RUFF_PIN_REASON 說明 Ruff 為什麼必須在 pyproject.toml 的 dev 群組固定版本，會附在錯誤訊息後面。
RUFF_PIN_REASON = "Ruff 預設排除的資料夾清單是依固定版本實測的，Ruff 沒有固定版本，就無法確認清單還對得上。"

# _RUFF_PIN 比對 dev 群組裡固定版本的 Ruff（ruff==X.Y.Z）並取出 X.Y.Z；名稱大小寫不拘，名稱後面可以有 [extras]，各處可以有空白。
_RUFF_PIN = re.compile(r"\s*ruff\s*(?:\[[^\]]*\])?\s*==\s*(\d+\.\d+\.\d+)\s*", re.IGNORECASE)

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

# _NON_SOURCE_DIR_NAMES 是找 Ruff 設定檔時要整個略過的資料夾名稱：Ruff 自己預設就不會處理的資料夾，再加上 Python 編譯快取 __pycache__。
# 清單來源是 Ruff 的 exclude 預設值，以專案固定的 Ruff 0.17.6 執行 ruff check --show-settings 實測（2026-12-05）；
# 升級 Ruff 時要重新確認，確認後同步更新下面的 _NON_SOURCE_DIR_NAMES_RUFF_VERSION（測試會檢查它等於 pyproject.toml 鎖定的 Ruff 版本）。
# 注意：Ruff 官方文件（docs.astral.sh/ruff/settings/#exclude，同日查詢）列出的預設值少了 .ipynb_checkpoints、.pyenv、.pytest_cache、.vscode、site-packages 這五個，
# 但實際執行 ruff check --show-files 時它們都會被排除，所以以實測為準。
# 名稱以 . 開頭但不在清單內的資料夾（例如 .scripts、.idea）Ruff 照樣會進去處理，也會套用裡面的設定檔，所以不能略過；判斷見 _is_non_source_dir。
_NON_SOURCE_DIR_NAMES = frozenset(
    {
        ".bzr",  # Bazaar 版本控制的資料
        ".direnv",  # direnv 工具自動產生的環境資料
        ".eggs",  # 舊式打包工具下載的 egg 套件
        ".git",  # git 版本控制的資料
        ".git-rewrite",  # git 改寫歷史（例如 filter-branch）時的暫存資料
        ".hg",  # Mercurial 版本控制的資料
        ".ipynb_checkpoints",  # Jupyter Notebook 的自動存檔
        ".mypy_cache",  # mypy 型別檢查的快取
        ".nox",  # nox 測試工具建立的虛擬環境
        ".pants.d",  # Pants 建置工具的輸出
        ".pyenv",  # pyenv 安裝的 Python 版本
        ".pytest_cache",  # pytest 的快取
        ".pytype",  # pytype 型別檢查的快取
        ".ruff_cache",  # Ruff 自己的快取
        ".svn",  # Subversion 版本控制的資料
        ".tox",  # tox 測試工具建立的虛擬環境
        ".venv",  # 最常見的虛擬環境資料夾
        ".vscode",  # VS Code 的編輯器設定
        "__pycache__",  # Python 的編譯快取（Ruff 預設清單沒有，另外加上；裡面不會有設定檔）
        "__pypackages__",  # PEP 582 的套件資料夾
        "_build",  # 文件或套件建置的輸出
        "buck-out",  # Buck 建置工具的輸出
        "dist",  # 打包完成的發行檔
        "node_modules",  # Node.js 的依賴套件
        "site-packages",  # 虛擬環境或 Python 安裝處存放第三方套件的資料夾
        "venv",  # 另一種常見的虛擬環境資料夾
    }
)

# _NON_SOURCE_DIR_NAMES_RUFF_VERSION 記錄上面的 _NON_SOURCE_DIR_NAMES 是依哪一版 Ruff 實測出來的。
# Ruff 不同版本的預設排除清單可能不一樣，所以測試會檢查它必須等於 pyproject.toml 的 dev 群組鎖定的 Ruff 版本；
# 升級 Ruff 後要先重新實測清單，確認後再改這個值（做法見 RUFF_EXCLUDE_LIST_REASON）。
_NON_SOURCE_DIR_NAMES_RUFF_VERSION = "0.17.6"


def _ruff_pinned_version(requirements):
    """從 dev 依賴群組的項目清單找出 ruff，取出它固定的 X.Y.Z；找不到、重複或不是 ==X.Y.Z 時丟出 ValueError。

    名稱大小寫不拘，名稱後面可以有 [extras]（例如 ruff[foo]==0.17.6），各處的空白也都允許；
    寫 >=、~=、!=、省略版本或版本不完整（例如 0.17）都不算固定版本。名稱只是開頭相似的套件（例如 ruff-lsp）不會被誤認為 ruff。
    """
    requirement = _find_requirement(requirements, "ruff", location="pyproject.toml 的 [dependency-groups] dev 群組")
    match = _RUFF_PIN.fullmatch(requirement)
    if match is None:
        raise ValueError(
            f"「{requirement.strip()}」不是 ruff==X.Y.Z 這種固定版本。"
            f"請在 pyproject.toml 的 dev 群組用 == 固定成完整的三段版本號，不要用 >=、~= 或省略版本。{RUFF_PIN_REASON}"
        )
    return match.group(1)


def _locked_ruff_version(pyproject):
    """取出 pyproject.toml 的 [dependency-groups] dev 群組中固定的 Ruff 版本；include-group 這類不是字串的項目會略過。"""
    group = _toml_value(pyproject, "dependency-groups", "dev")
    if not isinstance(group, list):
        raise ValueError("pyproject.toml 的 [dependency-groups] dev 必須是依賴項目的清單。")
    return _ruff_pinned_version([item for item in group if isinstance(item, str)])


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
    """判斷資料夾名稱是不是 Ruff 預設就會排除的資料夾（見 _NON_SOURCE_DIR_NAMES），是的話找 Ruff 設定檔時要略過。

    只看名稱在不在清單內，不用「是否以 . 開頭」判斷：Ruff 會進入清單以外的隱藏資料夾（例如 .scripts）、處理裡面的 .py，
    也會套用那裡的 ruff.toml，所以這些資料夾裡的設定檔一樣要被找出來。
    """
    return name in _NON_SOURCE_DIR_NAMES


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

    Ruff 預設就會排除的資料夾（見 _is_non_source_dir）與 skip_dirs 列出的資料夾整個略過；
    其他資料夾（包含名稱以 . 開頭、但不在 Ruff 預設排除清單內的隱藏資料夾）都要檢查。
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


class RuffConfigConsistencyTest(unittest.TestCase):
    """讀取真正的 pyproject.toml 與 apps/backend 資料夾，確認 Ruff 沒有打開不安全的修正、沒有另外的設定檔，預設排除清單也對得上鎖定的 Ruff 版本。"""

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

    def test_non_source_dir_names_match_locked_ruff_version(self):
        """_NON_SOURCE_DIR_NAMES 記錄的實測 Ruff 版本必須等於 pyproject.toml 鎖定的 Ruff 版本，升級 Ruff 後才會被提醒重新確認清單。"""
        locked_version = _locked_ruff_version(_read_pyproject())
        self.assertEqual(
            locked_version,
            _NON_SOURCE_DIR_NAMES_RUFF_VERSION,
            f"pyproject.toml 的 dev 群組鎖定的 Ruff 是 {locked_version}，"
            f"但 _NON_SOURCE_DIR_NAMES 這份清單是依 Ruff {_NON_SOURCE_DIR_NAMES_RUFF_VERSION} 實測的。{RUFF_EXCLUDE_LIST_REASON}",
        )


class RuffConfigParsingTest(unittest.TestCase):
    """直接餵「設定不合規或格式不對」的內容與暫存資料夾給解析函式，確認問題會被找出來、格式不對會大聲失敗。"""

    def test_ruff_pinned_version_reads_exact_version(self):
        """dev 群組裡的 ruff==X.Y.Z 能取出版本，旁邊有其他工具也不影響。"""
        self.assertEqual(_ruff_pinned_version(["ruff==0.17.6"]), "0.17.6")
        self.assertEqual(_ruff_pinned_version(["pytest==8.0.0", "ruff==0.17.6", "mypy==1.0.0"]), "0.17.6")

    def test_ruff_pinned_version_accepts_extras_spaces_and_any_case(self):
        """名稱後面有 [extras]、各處有空白、名稱大小寫不同時，仍能取出版本。"""
        for requirement in (
            "ruff[foo]==0.17.6",
            "ruff[foo,bar]==0.17.6",
            " ruff == 0.17.6 ",
            " ruff [ foo , bar ] == 0.17.6 ",
            "Ruff==0.17.6",
            "RUFF==0.17.6",
        ):
            with self.subTest(requirement=requirement):
                self.assertEqual(_ruff_pinned_version([requirement]), "0.17.6")

    def test_ruff_pinned_version_rejects_non_exact_requirement(self):
        """寫 >=、~=、!=、省略版本、版本不完整或帶萬用字元時，都不算固定版本，要丟出 ValueError，並說明怎麼寫。"""
        for requirement in (
            "ruff>=0.17.6",
            "ruff~=0.17.6",
            "ruff!=0.17.6",
            "ruff>0.17.6",
            "ruff",
            "ruff==0.17",
            "ruff==0.17.*",
            "ruff===0.17.6",
            "ruff==0.17.6,<0.18",
        ):
            with self.subTest(requirement=requirement):
                with self.assertRaises(ValueError) as context:
                    _ruff_pinned_version([requirement])
                self.assertIn("ruff==X.Y.Z", str(context.exception))

    def test_ruff_pinned_version_requires_exactly_one_ruff(self):
        """清單裡找不到 ruff、重複出現，或只有名字開頭相似的其他工具（例如 ruff-lsp）時，都要丟出 ValueError，並指出是 dev 群組。"""
        for requirements in (
            [],
            ["pytest==8.0.0"],
            ["ruff-lsp==0.0.1"],
            ["ruff==0.17.6", "ruff==0.17.7"],
            ["ruff==0.17.6", "Ruff>=0.17"],
        ):
            with self.subTest(requirements=requirements):
                with self.assertRaises(ValueError) as context:
                    _ruff_pinned_version(requirements)
                self.assertIn("dev 群組", str(context.exception))

    def test_ruff_pinned_version_differs_from_recorded_version(self):
        """pyproject.toml 鎖定的 Ruff 版本和清單記錄的版本不同時，兩邊取出的版本不相等，比對會失敗。"""
        self.assertEqual(_ruff_pinned_version(["ruff==0.17.6"]), _NON_SOURCE_DIR_NAMES_RUFF_VERSION)
        self.assertNotEqual(_ruff_pinned_version(["ruff==0.17.7"]), _NON_SOURCE_DIR_NAMES_RUFF_VERSION)
        self.assertNotEqual(_ruff_pinned_version(["ruff==0.18.0"]), _NON_SOURCE_DIR_NAMES_RUFF_VERSION)

    def test_locked_ruff_version_reads_dev_group(self):
        """從 pyproject.toml 解析後的 [dependency-groups] dev 取出 Ruff 版本；include-group 這種不是字串的項目會略過。"""
        self.assertEqual(_locked_ruff_version({"dependency-groups": {"dev": ["ruff==0.17.6"]}}), "0.17.6")
        pyproject = {"dependency-groups": {"dev": [{"include-group": "lint"}, "ruff==0.17.6"], "lint": ["ruff==0.1.0"]}}
        self.assertEqual(_locked_ruff_version(pyproject), "0.17.6")

    def test_locked_ruff_version_requires_dev_group(self):
        """沒有 [dependency-groups] dev、dev 不是清單，或 dev 裡沒有 ruff 時，要丟出 ValueError，不能當成沒事。"""
        for pyproject in (
            {},
            {"dependency-groups": {}},
            {"dependency-groups": {"dev": "ruff==0.17.6"}},
            {"dependency-groups": {"dev": []}},
            {"dependency-groups": {"dev": [{"include-group": "lint"}]}},
            {"project": {"dependencies": ["ruff==0.17.6"]}},
        ):
            with self.subTest(pyproject=pyproject), self.assertRaises(ValueError):
                _locked_ruff_version(pyproject)

    def test_ruff_exclude_list_reason_explains_how_to_update(self):
        """Ruff 排除清單的原因說明要寫出怎麼更新：查 file_resolver.exclude、確認清單、再改記錄的 Ruff 版本。"""
        self.assertIn("uv run ruff check --show-settings .", RUFF_EXCLUDE_LIST_REASON)
        self.assertIn("file_resolver.exclude", RUFF_EXCLUDE_LIST_REASON)
        self.assertIn("_NON_SOURCE_DIR_NAMES", RUFF_EXCLUDE_LIST_REASON)
        self.assertIn("_NON_SOURCE_DIR_NAMES_RUFF_VERSION", RUFF_EXCLUDE_LIST_REASON)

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
        """Ruff 預設就會排除的資料夾（虛擬環境、各種快取、git 資料、node_modules）與 __pycache__ 不算專案原始碼，裡面的設定檔不算。"""
        for dir_name in (
            ".venv",
            ".ruff_cache",
            "__pycache__",
            ".git",
            "node_modules",
            ".mypy_cache",
            ".pytest_cache",
            ".vscode",
            "site-packages",
        ):
            with self.subTest(dir_name=dir_name), tempfile.TemporaryDirectory() as directory:
                root = pathlib.Path(directory)
                self._write_file(root, f"{dir_name}/ruff.toml", "line-length = 100\n")
                self._write_file(root, f"{dir_name}/lib/.ruff.toml", "line-length = 100\n")
                self._write_file(root, f"{dir_name}/pyproject.toml", "[tool.ruff]\nline-length = 100\n")
                self.assertEqual(_find_extra_ruff_configs(root), [])

    def test_find_extra_ruff_configs_finds_hidden_dirs_not_excluded_by_ruff(self):
        """名稱以 . 開頭、但不在 Ruff 預設排除清單內的資料夾，Ruff 照樣會處理，裡面的設定檔都要被找出來。"""
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            self._write_file(root, ".hidden/ruff.toml", "line-length = 100\n")
            self._write_file(root, ".scripts/.ruff.toml", "unsafe-fixes = true\n")
            self._write_file(root, ".idea/ruff.toml", "line-length = 100\n")
            self._write_file(root, ".config/pyproject.toml", "[tool.ruff]\nline-length = 100\n")
            self.assertEqual(
                _find_extra_ruff_configs(root),
                [".config/pyproject.toml", ".hidden/ruff.toml", ".idea/ruff.toml", ".scripts/.ruff.toml"],
            )

    def test_is_non_source_dir_only_matches_listed_names(self):
        """只有清單內的名稱算不屬於原始碼；名稱以 . 開頭但不在清單內的資料夾，與名稱只是相近的資料夾都不算。"""
        for name in (".venv", ".git", ".ruff_cache", "__pycache__", "node_modules", "dist", "venv"):
            with self.subTest(name=name):
                self.assertTrue(_is_non_source_dir(name))
        for name in (".hidden", ".scripts", ".idea", ".github", "src", "tests", "build", ".venv2", "my.venv"):
            with self.subTest(name=name):
                self.assertFalse(_is_non_source_dir(name))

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
