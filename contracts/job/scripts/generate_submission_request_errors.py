"""從 photo-jobs spec 產生 contracts/job/submission_request_errors.json，或檢查檔案和 spec 是否一致

來源是 spec 的需求「Photo job submissions name the reason for a rejected request with an error code」：
- 需求本文的代碼表（Value、Member、Meaning）產生 codes。
- 三張範例表「requests and their codes」「requests with several problems」「numbers at the top level」的每一列產生 cases。

本文欄的寫法只有下面幾種，出現其他寫法時直接失敗，不猜測：
- 反引號裡的文字：原樣使用。
- `an empty string`、`one space`、`three spaces`、`U+000B`（四到六位十六進位）、`a tab character (U+0009)`。
- `5000 `9` characters`：反引號裡的文字重複指定的次數。
- 以 ` followed by `、` and ` 連接前後兩段。
- 結尾的 ` without the closing brace`：只是說明，不影響本文。

用法（在 repo 根目錄；只用標準函式庫，不需要安裝任何套件）：
    uv run --no-project python contracts/job/scripts/generate_submission_request_errors.py          # 重新產生檔案
    uv run --no-project python contracts/job/scripts/generate_submission_request_errors.py --check  # 只比對，不同就以結束代碼 1 結束
還沒封存的 change 改了這個需求時，加 --spec openspec/changes/<change>/specs/photo-jobs/spec.md，以 delta spec 為來源。
"""

import argparse
import re
import sys
from pathlib import Path

# repo 根目錄：這個檔案在 contracts/job/scripts/ 底下，往上三層
REPOSITORY_ROOT = Path(__file__).resolve().parents[3]
# 產生的檔案
OUTPUT_PATH = REPOSITORY_ROOT / "contracts" / "job" / "submission_request_errors.json"
# 預設的來源：已封存進主 spec 的需求
DEFAULT_SPEC_PATH = REPOSITORY_ROOT / "openspec" / "specs" / "photo-jobs" / "spec.md"
# 需求標題：只讀這個需求底下的表格
REQUIREMENT_HEADING = "### Requirement: Photo job submissions name the reason for a rejected request with an error code"
# 範例表標題（「##### Example: 」之後的文字）對應的案例名稱開頭
CASE_PREFIXES = {
    "requests and their codes": "codes",
    "requests with several problems": "order",
    "numbers at the top level": "numbers",
}
# spec 說的 the valid key
VALID_KEY = "00000000-0000-4000-8000-000000000011"
# 代碼表標題列的前三欄，也是產生 codes 用到的三欄；後面的欄位（訊息、由哪一邊產生）不寫進共用檔
CODE_TABLE_COLUMNS = ["Value", "Member", "Meaning (`error_meaning`)"]
# 標準寫法的標頭名稱
KEY_HEADER = "Idempotency-Key"
# 以文字描述的本文與標頭值
NAMED_TEXTS = {"an empty string": "", "one space": " ", "three spaces": "   "}
# 本文欄的一段：反引號文字、重複的字元、碼位，或以文字描述的內容
PART_PATTERN = re.compile(
    r"(?P<count>\d+) `(?P<repeated>[^`]+)` characters"
    r"|`(?P<literal>[^`]+)`"
    r"|(?P<tab>a tab character \(U\+0009\))"
    r"|U\+(?P<code_point>[0-9A-F]{4,6})(?!\))"
    r"|(?P<named>an empty string|one space|three spaces)"
)
# 連接兩段的文字
JOINERS = (" followed by ", " and ")
# 只是說明、不影響本文的結尾
IGNORED_SUFFIX = " without the closing brace"


def requirement_lines(spec_text: str) -> list[str]:
    """取出需求標題之後、下一個需求之前的每一行；找不到需求時失敗"""
    lines = spec_text.splitlines()
    if REQUIREMENT_HEADING not in lines:
        raise SystemExit(f"spec 裡找不到需求：{REQUIREMENT_HEADING}")
    start = lines.index(REQUIREMENT_HEADING) + 1
    end = next((index for index in range(start, len(lines)) if lines[index].startswith("### ")), len(lines))
    return lines[start:end]


def table_cells(line: str) -> list[str]:
    """把表格的一行拆成欄位；本文欄沒有直線字元，所以直接以 | 分欄"""
    return [cell.strip() for cell in line.strip().strip("|").split(" | ")]


def table_rows(lines: list[str], start: int, title: str) -> list[list[str]]:
    """從第 start 行之後的第一張表格取出每一列的欄位（不含標題列與分隔列）

    找不到表格，或某一列的欄數和標題列不同時失敗；title 只用在失敗訊息。
    """
    index = next((index for index in range(start, len(lines)) if lines[index].startswith("|")), None)
    if index is None:
        raise SystemExit(f"spec 裡找不到「{title}」的表格")
    column_count = len(table_cells(lines[index]))
    rows = []
    for line in lines[index + 2 :]:
        if not line.startswith("|"):
            break
        cells = table_cells(line)
        if len(cells) != column_count:
            raise SystemExit(f"「{title}」的表格應該每列 {column_count} 欄，這一列有 {len(cells)} 欄：{line}")
        rows.append(cells)
    return rows


def code_table_start(lines: list[str]) -> int:
    """找出代碼表標題列的位置：以標題列的前三欄辨認，前面多了別的表格也不會讀錯；找不到時失敗"""
    for index, line in enumerate(lines):
        if line.startswith("|") and table_cells(line)[: len(CODE_TABLE_COLUMNS)] == CODE_TABLE_COLUMNS:
            return index
    raise SystemExit(f"spec 裡找不到標題列以 {'、'.join(CODE_TABLE_COLUMNS)} 開頭的代碼表")


def example_start(lines: list[str], title: str) -> int:
    """找出範例表標題的位置；找不到時失敗"""
    heading = f"##### Example: {title}"
    if heading not in lines:
        raise SystemExit(f"spec 裡找不到範例表：{heading}")
    return lines.index(heading)


def text_of(description: str) -> str:
    """把本文欄或標頭欄的描述轉成實際的文字；遇到不認得的寫法就失敗，不猜測"""
    remaining = description.removesuffix(IGNORED_SUFFIX)
    text = ""
    while remaining:
        match = PART_PATTERN.match(remaining)
        if match is None:
            raise SystemExit(f"不認得的寫法：{description!r}，剩下 {remaining!r}")
        if match["count"] is not None:
            text += match["repeated"] * int(match["count"])
        elif match["literal"] is not None:
            text += match["literal"]
        elif match["tab"] is not None:
            text += "\t"
        elif match["code_point"] is not None:
            text += chr(int(match["code_point"], 16))
        else:
            text += NAMED_TEXTS[match["named"]]
        remaining = remaining[match.end() :]
        joiner = next((joiner for joiner in JOINERS if remaining.startswith(joiner)), "")
        if remaining and not joiner:
            raise SystemExit(f"不認得的寫法：{description!r}，剩下 {remaining!r}")
        remaining = remaining[len(joiner) :]
    return text


def headers_of(description: str) -> dict[str, str]:
    """把標頭欄的描述轉成標頭；(version `0`) 這種括號裡的補充說明不算在值裡"""
    if description == "the valid key":
        return {KEY_HEADER: VALID_KEY}
    if description == "none":
        return {}
    if description == "both `Idempotency-Key` and `idempotency-key`, each with the valid key":
        return {KEY_HEADER: VALID_KEY, KEY_HEADER.lower(): VALID_KEY}
    return {KEY_HEADER: text_of(re.sub(r" \(version `\d`\)$", "", description))}


def case_name(prefix: str, body: str, key: str) -> str:
    """組出案例名稱：去掉反引號，連續的空白合成一個；標頭不是有效的鍵時再加上標頭的描述"""
    name = f"{prefix}: {body}" if key == "the valid key" else f"{prefix}: {body} / key: {key}"
    return re.sub(r" {2,}", " ", name.replace("`", ""))


def shared_file(spec_text: str) -> dict:
    """依 spec 組出整份檔案的內容：codes 與 cases，順序和 spec 相同"""
    lines = requirement_lines(spec_text)
    codes = [
        {"value": int(value), "name": name.strip("`"), "meaning": meaning.strip("`")}
        for value, name, meaning, *_ in table_rows(lines, code_table_start(lines), "代碼表")
    ]
    cases = []
    for title, prefix in CASE_PREFIXES.items():
        for body, *others in table_rows(lines, example_start(lines, title), title):
            # 「numbers at the top level」沒有標頭欄，情境的 GIVEN 寫明都帶有效的鍵
            key = "the valid key" if prefix == "numbers" else others.pop(0)
            cases.append(
                {
                    "name": case_name(prefix, body, key),
                    "body": text_of(body),
                    "headers": headers_of(key),
                    "error_code": int(others[0]),
                }
            )
    return {"codes": codes, "cases": cases}


def json_string(text: str) -> str:
    """把文字寫成 JSON 字串：控制字元、看不見或像空白的字元（一般空格除外）一律寫成 \\uXXXX，不用 \\t、\\f 這種簡寫"""
    escaped = []
    for character in text:
        if character in '"\\':
            escaped.append("\\" + character)
        elif character == " " or character.isprintable():
            escaped.append(character)
        else:
            escaped.append("".join(f"\\u{unit:04x}" for unit in utf16_units(character)))
    return '"' + "".join(escaped) + '"'


def utf16_units(character: str) -> list[int]:
    """把一個字元拆成 UTF-16 的編碼單位：基本平面一個，其他兩個（JSON 的 \\uXXXX 以編碼單位為準）"""
    data = character.encode("utf-16-be", "surrogatepass")
    return [int.from_bytes(data[index : index + 2], "big") for index in range(0, len(data), 2)]


def json_text(value: object, indent: str = "") -> str:
    """把內容寫成縮排兩格的 JSON 文字：和 json.dumps(indent=2) 的版面相同，只有字串的跳脫照 json_string

    只認得物件、清單、字串與整數；其他型別（包括布林值與 None）直接失敗，不寫出不合法的 JSON。
    """
    inner = indent + "  "
    if isinstance(value, dict):
        if not value:
            return "{}"
        members = [f"{inner}{json_string(key)}: {json_text(item, inner)}" for key, item in value.items()]
        return "{\n" + ",\n".join(members) + "\n" + indent + "}"
    if isinstance(value, list):
        if not value:
            return "[]"
        return "[\n" + ",\n".join(inner + json_text(item, inner) for item in value) + "\n" + indent + "]"
    if isinstance(value, str):
        return json_string(value)
    if type(value) is int:
        return str(value)
    raise TypeError(f"產生的內容只能有物件、清單、字串與整數，不能有 {type(value).__name__}")


def generate(spec_path: Path) -> str:
    """讀 spec，回傳產生的檔案全文（結尾一個換行）"""
    return json_text(shared_file(spec_path.read_text(encoding="utf-8"))) + "\n"


def main() -> int:
    """依命令列參數產生檔案或比對，回傳結束代碼"""
    parser = argparse.ArgumentParser(description="從 photo-jobs spec 產生提交請求錯誤代碼的共用檔")
    parser.add_argument("--spec", type=Path, default=DEFAULT_SPEC_PATH, help="來源 spec，預設是主 spec")
    parser.add_argument("--check", action="store_true", help="只比對，不寫檔；不同就以 1 結束")
    options = parser.parse_args()
    generated = generate(options.spec)
    if not options.check:
        OUTPUT_PATH.write_text(generated, encoding="utf-8")
        return 0
    if OUTPUT_PATH.read_text(encoding="utf-8") != generated:
        print(f"{OUTPUT_PATH} 和 {options.spec} 不一致，請重新產生", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
