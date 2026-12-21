"""看守根目錄 AGENTS.md 的註解規則：每個宣告的識別字（函式內的區域變數除外）都要有自己的說明。

Python 的範圍與寫法：
- 模組層級的常數與變數：上方寫 # 註解。
- 模組層級的函式與類別、類別的每個方法與巢狀類別：有 docstring，或上方（有裝飾器時是第一個裝飾器上方）寫 # 註解。
- 類別的成員（enum 成員、dataclass 欄位、類別屬性）：各自在上方寫 # 註解，不能只列在類別 docstring 的 Attributes: 裡。
- 一行宣告多個名稱（a, b = ...、a = b = ...）時，一則註解會同時說明它們，所以也算缺漏。
- 上方連續的 # 註解裡，只有標記（例如 # spectra-scenario:、# noqa、# type: ignore）的不算說明。
- 函式裡的區域變數與巢狀函式（和 Go 函式內指定給變數的 func 一樣算區域變數）不檢查。

這裡抓不到、要靠審查的情況：
- 註解文字一次說明兩個名稱（例如「a 與 b 是…」）。
- 群組上方的整體說明緊接著第一個成員時，會被當成那個成員的說明。
- __init__ 裡設定的實例屬性（慣例是在每個 self.x = ... 上方寫 # 註解；workers.ServiceCallFailure 的欄位寫在類別 docstring 的 Attributes:）。
- 模組最外層 if、try、with 區塊裡的宣告與 type X = ... 別名（目前沒有這種寫法）。

做法：不匯入任何後端模組，只用 ast 解析 src/ 與 tests/ 底下每個 .py 檔，失敗時列出每個缺漏的檔案、行號、種類與名稱。
"""

import ast
import pathlib
import unittest
from dataclasses import dataclass

# 後端的根目錄（apps/backend）
BACKEND_DIR = pathlib.Path(__file__).resolve().parent.parent

# 要檢查的資料夾，相對於 BACKEND_DIR
SCANNED_DIRECTORIES = ("src", "tests")

# 不算說明的註解開頭：這些是給工具或追蹤用的標記，不是寫給人看的說明
MARKER_PREFIXES = ("# spectra-scenario:", "# noqa", "# type:", "# pragma:", "# fmt:", "# ruff:")

# 掃描範圍至少要有這麼多個檔案，少於它代表路徑設錯，看守等於沒有做（目前 src 與 tests 合計約 80 個）
MINIMUM_SCANNED_FILES = 50


@dataclass(frozen=True)
class MissingComment:
    """一個沒有自己說明的識別字"""

    # 識別字所在的行號
    line: int
    # 宣告的種類（例如「類別成員」），讓失敗訊息看得出要補哪一種說明
    kind: str
    # 識別字的名稱；類別裡的成員寫成「類別.成員」
    name: str


def has_comment_above(lines: list[str], line: int) -> bool:
    """回報第 line 行（從 1 起算）上方連續的 # 註解裡，有沒有至少一行不是標記的說明

    Args:
        lines (list[str]): 檔案的每一行
        line (int): 宣告的第一行（有裝飾器時是第一個裝飾器那一行）
    """
    index = line - 2
    while index >= 0 and lines[index].strip().startswith("#"):
        if not lines[index].strip().startswith(MARKER_PREFIXES):
            return True
        index -= 1
    return False


def assigned_names(node: ast.stmt) -> list[str] | None:
    """取出賦值敘述宣告的名稱；不是賦值敘述時回傳 None

    a = b = 1 與 a, b = 1, 2 會回傳兩個名稱；self.x = 1、x[0] = 1 這類不宣告新名稱的目標不算。
    """
    if isinstance(node, ast.AnnAssign):
        return [node.target.id] if isinstance(node.target, ast.Name) else []
    if not isinstance(node, ast.Assign):
        return None
    names = []
    for target in node.targets:
        if isinstance(target, ast.Name):
            names.append(target.id)
        elif isinstance(target, (ast.Tuple, ast.List)):
            names.extend(element.id for element in target.elts if isinstance(element, ast.Name))
    return names


def find_missing_comments(source: str) -> list[MissingComment]:
    """列出一份原始碼裡沒有自己說明的識別字，依行號排列"""
    lines = source.splitlines()
    found: list[MissingComment] = []

    def first_line(node: ast.FunctionDef | ast.AsyncFunctionDef | ast.ClassDef) -> int:
        """定義的第一行：有裝飾器時是第一個裝飾器那一行"""
        return node.decorator_list[0].lineno if node.decorator_list else node.lineno

    def check_definition(node: ast.FunctionDef | ast.AsyncFunctionDef | ast.ClassDef, kind: str, name: str) -> None:
        """函式或類別沒有 docstring、上方也沒有說明時記成缺漏"""
        if not ast.get_docstring(node) and not has_comment_above(lines, first_line(node)):
            found.append(MissingComment(node.lineno, kind, name))

    def check_assignment(node: ast.stmt, names: list[str], kind: str, owner: str) -> None:
        """賦值一次宣告多個名稱，或唯一的名稱上方沒有說明時記成缺漏；owner 是所屬類別，模組層級時是空字串"""
        prefix = f"{owner}." if owner else ""
        if len(names) > 1:
            found.append(
                MissingComment(node.lineno, f"{kind}（一行宣告多個名稱）", ", ".join(prefix + name for name in names))
            )
        elif names and not has_comment_above(lines, node.lineno):
            found.append(MissingComment(node.lineno, kind, prefix + names[0]))

    def check_class(node: ast.ClassDef, qualified_name: str) -> None:
        """檢查類別本體的方法、巢狀類別與成員；巢狀類別會再往裡面檢查"""
        for member in node.body:
            if isinstance(member, (ast.FunctionDef, ast.AsyncFunctionDef)):
                check_definition(member, "方法", f"{qualified_name}.{member.name}")
            elif isinstance(member, ast.ClassDef):
                check_definition(member, "巢狀類別", f"{qualified_name}.{member.name}")
                check_class(member, f"{qualified_name}.{member.name}")
            else:
                names = assigned_names(member)
                if names is not None:
                    check_assignment(member, names, "類別成員", qualified_name)

    for node in ast.parse(source).body:
        if isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef)):
            check_definition(node, "函式", node.name)
        elif isinstance(node, ast.ClassDef):
            check_definition(node, "類別", node.name)
            check_class(node, node.name)
        else:
            names = assigned_names(node)
            if names is not None:
                check_assignment(node, names, "模組層級的名稱", "")
    return sorted(found, key=lambda missing: missing.line)


def scanned_files() -> list[pathlib.Path]:
    """列出要檢查的每個 .py 檔"""
    return sorted(path for directory in SCANNED_DIRECTORIES for path in (BACKEND_DIR / directory).rglob("*.py"))


class IdentifierCommentTests(unittest.TestCase):
    """確認後端每個 Python 檔都遵守註解規則"""

    def test_every_identifier_has_its_own_comment(self):
        """src 與 tests 底下每個識別字都有自己的說明，缺漏時列出檔案、行號、種類與名稱"""
        problems = []
        for path in scanned_files():
            relative = path.relative_to(BACKEND_DIR)
            for missing in find_missing_comments(path.read_text(encoding="utf-8")):
                problems.append(f"{relative}:{missing.line} {missing.kind} {missing.name}")
        self.assertEqual(
            problems,
            [],
            "下列識別字沒有自己的說明（規則見根目錄 AGENTS.md 的「程式碼註解與 log 語言」）：\n" + "\n".join(problems),
        )


class ScanSanityTests(unittest.TestCase):
    """確認看守真的掃得到目標，也抓得到每一種缺漏，不會空轉通過"""

    def test_scans_enough_files(self):
        """src 與 tests 都掃得到檔案，總數不少於 MINIMUM_SCANNED_FILES"""
        files = scanned_files()
        for directory in SCANNED_DIRECTORIES:
            self.assertTrue(
                any(path.is_relative_to(BACKEND_DIR / directory) for path in files),
                f"{directory} 底下沒有掃到任何 .py 檔，路徑設錯了",
            )
        self.assertGreaterEqual(len(files), MINIMUM_SCANNED_FILES)

    def test_finds_each_kind_of_missing_comment(self):
        """合成的原始碼裡每一種缺漏各放一個，也放了寫好說明、不該被抓到的宣告"""
        source = '''"""模組說明"""

from enum import StrEnum

# DOCUMENTED_CONSTANT 有自己的註解
DOCUMENTED_CONSTANT = 1
BARE_CONSTANT = 2
FIRST, SECOND = 3, 4
LEFT = RIGHT = 5


def documented_by_docstring():
    """有 docstring"""
    local_variable = 1
    return local_variable


# 上方的註解也算說明
def documented_by_comment():
    def nested_function():
        return 1

    return nested_function()


def bare_function():
    return 1


# spectra-scenario: some-spec / Some scenario
def marker_only_function():
    return 1


# 標記上方還有說明就算
# spectra-scenario: some-spec / Some scenario
def described_above_marker():
    return 1


@staticmethod
def bare_decorated():
    return 1


class Color(StrEnum):
    """顏色

    Attributes:
        RED: 只列在 Attributes 裡不算
    """

    # BLUE 有自己的註解
    BLUE = "blue"
    RED = "red"

    def documented_method(self):
        """有 docstring"""
        self.instance_attribute = 1

    def bare_method(self):
        return 1

    class Inner:
        value = 1


class BareClass:
    pass
'''
        found = [f"{missing.line} {missing.kind} {missing.name}" for missing in find_missing_comments(source)]
        self.assertEqual(
            found,
            [
                "7 模組層級的名稱 BARE_CONSTANT",
                "8 模組層級的名稱（一行宣告多個名稱） FIRST, SECOND",
                "9 模組層級的名稱（一行宣告多個名稱） LEFT, RIGHT",
                "26 函式 bare_function",
                "31 函式 marker_only_function",
                "42 函式 bare_decorated",
                "55 類別成員 Color.RED",
                "61 方法 Color.bare_method",
                "64 巢狀類別 Color.Inner",
                "65 類別成員 Color.Inner.value",
                "68 類別 BareClass",
            ],
        )

    def test_markers_alone_are_not_a_description(self):
        """上方只有標記的註解不算說明，標記上方另有說明的註解才算"""
        lines = ["# spectra-scenario: a / b", "# noqa: E501", "VALUE = 1"]
        self.assertFalse(has_comment_above(lines, 3))
        self.assertTrue(has_comment_above(["# 說明", *lines], 4))


if __name__ == "__main__":
    unittest.main()
