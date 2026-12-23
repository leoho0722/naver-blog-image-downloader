"""API Gateway 模板與服務路由對照表的比對測試：驗證 spec infrastructure-environments 的需求
「Service routes in the API template have handlers in the service route tables」

任務服務與打包服務依 API Gateway 事件的 routeKey，到自己的路由對照表（routes.jobs 與 routes.packages 的 _ROUTES）
找處理函式。模板 infra/platform/api-gateway.yaml 接到這兩支函式的每一條路由，路由鍵都必須和對照表的某個鍵逐字相同；
對不上的話，上線後那條路由的請求會落入未知路由，回 404「未知的路徑」，只有 http_route_unknown 紀錄看得到。

模板的每條路由都必須匯入三個已知的函式匯出之一：任務服務與打包服務（要和路由對照表比對），
以及 AI 解析器（只認得、不比對）。照片函式（PythonFunctionArn）不接任何 API 路由：
匯入它的路由，和匯入其他不認得的名稱一樣，解析時直接失敗。

誰擋下哪一種錯誤：
- 這個測試由 Backend CI 執行，擋下「只改 Python」的 PR，例如移除或改名對照表的鍵，而模板仍在使用它。
- 「只改模板」的 PR（例如改了路由鍵，或在後端之前先加路由）由 infra/contract/platform/route_tables_test.go 擋下，
  它讀這兩支 Python 檔的對照表原始碼，由 Platform CI 與 Infra CI 執行。
- 兩個 CI 的觸發路徑都不改：Backend CI 不監聽平台檔案，Platform CI 不監聽 Python 後端，
  所以各自只在自己這一邊有變更時執行，執行時再讀另一邊的檔案比對。

比對是單向的：模板裡接到服務的路由鍵都要在對照表裡，對照表多出的鍵允許。
這樣新增路由可以先合併後端（對照表先有鍵）、再合併平台（模板才加路由）；移除路由則相反，先合併平台、再合併後端。

這個檔案涵蓋：
- 純函式解析模板（parse_template_routes）：讀出每條路由的邏輯名稱、路由鍵與整合匯入的函式名稱，
  讀不出來或遇到不認得的寫法就拋出例外，不靜默略過。後端沒有 YAML 套件，加套件要改映像的依賴來源，
  所以像 apps/backend-go/infra_contract_test.go 一樣，以縮排逐行解析，只抽出要比對的值
- 解析函式的固定字串案例：每種讀不出來的寫法各一個，另有一個成功案例
- 不是空轉的檢查：真實模板解析得出路由，兩個服務的對照表都不是空的，而且每個服務在模板裡都至少有一條路由匯入它的函式
- 單向比對：真實模板與兩個服務的路由對照表，各服務一個子測試
- 範例表逐列寫死：spec 範例表「Route tables compared per service」的四列（服務、匯出、路由鍵、處理函式讀的路徑參數名稱）
  寫死在測試裡，逐列確認模板、對照表與處理函式三方都對得上，不從模板或對照表推出來
- 路徑參數名比對：對照表的每一個鍵（包含模板還沒用到的鍵）各送一個 HTTP 事件進該服務的公開入口，
  確認處理函式從 pathParameters 讀取的名稱，剛好等於路由鍵大括號裡寫的名稱；鍵沒有大括號時，處理函式不能讀任何路徑參數
- 對照表原始碼的寫法：用平台合約測試逐行讀的規則，檢查兩支路由檔的 _ROUTES 區塊，讀到的鍵要和執行時的對照表鍵依序相同

兩邊的解析器接受的寫法要一致：平台合約測試（infra/contract/platform/route_tables_test.go）逐行讀 _ROUTES 的原始碼，
而不是執行 Python，所以後端的 PR 若把 _ROUTES 改成它讀不出來的寫法（項目拆成多行、值改成 functools.partial 等），
Backend CI 本身會通過，要等合併之後下一個 Platform CI 與 Infra CI 才失敗。這個檔案因此也用 Go 端的規則檢查 _ROUTES 原始碼，
讓問題在後端的 PR 就被擋下。模板這一邊，Type、RouteKey 與兩個 !Sub 字串都接受單引號或雙引號，和 Go 端用 YAML 解析器的結果一致。

路徑參數名的比對怎麼做：事件的 pathParameters 換成一個會記下被讀取的鍵的 dict 子類別（鍵與值都是路由鍵大括號裡的名稱），
事件交給 flow_wiring 的 Backend.handle_event_at，由服務的公開入口處理，S3 與 Lambda 都是記憶體替身，不連真的 AWS。
參數名從事件的 pathParameters 觀察，不替換 router.path_parameter，也不直接呼叫處理函式的私有名稱，
所以不依賴處理函式的匯入寫法與名稱。路徑參數的值直接用參數名本身，請求內容是 None。
若處理函式之後會先驗證請求內容或參數值的格式，可能在讀取路徑參數之前就回 400，造成這個測試誤擋，
這時要改成依路由提供合格的請求內容與參數值。
"""

import contextlib
import io
import json
import re
import unittest
from collections.abc import Collection, Iterable, Mapping
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from flow_fakes import api_request, event_json_lines, response_body
from flow_wiring import Entry, install_backend_fakes

# 後端模組要在 flow_wiring 替換 boto3.client 之後才載入，所以 routes 要排在上面的 flow_wiring 之後匯入
import routes.jobs as job_routes
import routes.packages as package_routes

# API Gateway 模板的路徑：放在 repo 根目錄的 infra/platform 底下，不屬於後端。
# 這個檔案位於 apps/backend/tests 底下，往上數三層（依序經過 backend、apps）就是 repo 根目錄，所以用 parents[3]，
# 寫法與 flow_wiring.SHARED_JOB_CASES_PATH 相同
API_GATEWAY_TEMPLATE_PATH = Path(__file__).resolve().parents[3] / "infra" / "platform" / "api-gateway.yaml"

# 路由資源的 CloudFormation 類型
ROUTE_RESOURCE_TYPE = "AWS::ApiGatewayV2::Route"

# 整合資源的 CloudFormation 類型
INTEGRATION_RESOURCE_TYPE = "AWS::ApiGatewayV2::Integration"

# 任務服務函式在模板裡的匯出名稱（匯入時寫成 ${Environment}-JobServiceFunctionArn，這裡只放 ${Environment}- 之後的部分）
JOB_SERVICE_EXPORT = "JobServiceFunctionArn"

# 打包服務函式在模板裡的匯出名稱
PACKAGER_EXPORT = "PackagerFunctionArn"

# 照片函式（Python 原函式）的匯出名稱：照片函式不接任何 API 路由，任何路由匯入它都算失敗
PHOTO_EXPORT = "PythonFunctionArn"

# AI 解析器（Go 函式）在模板裡的匯出名稱
AI_EXPORT = "GoFunctionArn"

# 要和路由對照表比對的匯出名稱：這兩支函式以 API Gateway 事件的 routeKey 分派請求
COMPARED_EXPORTS = frozenset({JOB_SERVICE_EXPORT, PACKAGER_EXPORT})

# 認得但不比對的匯出名稱，值是不比對的原因；原因只是說明，組成已知名稱時只用它的鍵
SKIPPED_EXPORT_REASONS = {
    AI_EXPORT: "AI 路由由 apps/backend-go/infra_contract_test.go 比對",
}

# 模板裡每條路由的整合都必須匯入其中一個名稱：要比對的兩個加上不比對的一個。
# 出現第四個名稱時解析會失敗（照片函式的 PythonFunctionArn 也一樣，它不接任何 API 路由），逼人決定新的函式要不要納入比對
KNOWN_EXPORTS = COMPARED_EXPORTS | frozenset(SKIPPED_EXPORT_REASONS)

# Target 必須寫成 !Sub "integrations/${<整合的邏輯名稱>}"，字串用雙引號或單引號都可以（前後要同一種），
# 名稱群組（name）捕捉到的是整合的邏輯名稱；沒有引號或引號前後不同種都不認得
TARGET_PATTERN = re.compile(r"""!Sub\s+(["'])integrations/\$\{(?P<name>[A-Za-z0-9]+)\}\1""")

# 整合的 IntegrationUri 底下必須寫成 Fn::ImportValue: !Sub "${Environment}-<匯出名稱>"，字串用雙引號或單引號都可以（前後要同一種），
# 名稱群組（name）捕捉到的是 ${Environment}- 之後的匯出名稱；這個樣式只套在 Fn::ImportValue 那一行的值
IMPORT_VALUE_PATTERN = re.compile(r"""!Sub\s+(["'])\$\{Environment\}-(?P<name>[A-Za-z0-9_.:-]+)\1""")

# 路由對照表開頭的那一行（和 infra/contract/platform/route_tables_test.go 的 routeTableStartPattern 同一個規則）：
# 第 0 欄就是 _ROUTES（後面不能再接識別字的字元，所以 _ROUTES_OTHER 不算），而且以左大括號結尾（結尾可以有空白）。
# 型別標註與等號怎麼寫都可以，例如「_ROUTES: dict[str, _RouteHandler] = {」。
# 加 re.ASCII，空白與字元邊界才和 Go 的規則一樣只看 ASCII：全形空白不算空白，_ROUTES 後面接中文字也還是邊界
ROUTE_TABLE_START_PATTERN = re.compile(r"^_ROUTES\b.*\{\s*$", re.ASCII)

# 路由對照表裡一個項目的那一行（和 route_tables_test.go 的 routeTableEntryPattern 同一個規則）：
# 前面可以有縮排，路由鍵放在雙引號裡（不含雙引號與反斜線），處理函式是單純的識別字，後面一定要有逗號，
# 行尾可以再接 # 開頭的註解。括號捕捉到的是路由鍵。加 re.ASCII 的原因和 ROUTE_TABLE_START_PATTERN 相同
ROUTE_TABLE_ENTRY_PATTERN = re.compile(r'^\s*"([^"\\]+)"\s*:\s*[A-Za-z_][A-Za-z0-9_]*\s*,\s*(#.*)?$', re.ASCII)

# 平台合約測試記錄兩支路由檔路徑的 Go 檔案：它的常數值就是平台合約測試逐行讀的檔案
CONTRACT_PATHS_FILE = Path(__file__).resolve().parents[3] / "infra" / "contract" / "platform" / "paths.go"

# 路由鍵裡大括號包起來的路徑參數名，括號捕捉到的是名稱；
# API Gateway 的貪婪參數 {proxy+} 在事件的 pathParameters 裡的名稱是 proxy，所以結尾的加號不算名稱
PATH_PARAMETER_PATTERN = re.compile(r"\{([^{}+]+)\+?\}")

# 解析失敗的訊息最後固定附上的提醒
SYNC_HINT = "模板的寫法改了，要同步這個測試。"

# 路由對照表與模板對不上時，附在失敗訊息最後的上線順序提醒
ORDER_HINT = "新增路由要先合併後端、再合併平台；移除路由要先合併平台、再合併後端。"

# 服務收到對不上路由表的 routeKey 時，印出的那一行 JSON 紀錄的 event 欄位值
UNKNOWN_ROUTE_EVENT = "http_route_unknown"

# 平台合約測試的檔案：它也逐行讀兩支路由檔的 _ROUTES，解析的規則要和這個測試一致
ROUTE_TABLES_CONTRACT_TEST = "infra/contract/platform/route_tables_test.go"

# 對照表的原始碼讀不出來或對不上時，失敗訊息最後固定附上的提醒（接在 ROUTE_TABLES_CONTRACT_TEST 的檔名之後）
LAYOUT_HINT = " 逐行讀這個區塊，寫法改了要兩邊一起同步，否則 Platform CI 與 Infra CI 會在之後的 PR 失敗。"


class TemplateParseError(Exception):
    """模板的寫法讀不出來，或出現這個測試還不認得的內容；訊息說明哪個資源、哪一種寫法"""


class RouteTableLayoutError(Exception):
    """路由對照表的原始碼，寫法不符合平台合約測試逐行讀的規則；訊息說明檔案、行號與哪一種寫法"""


@dataclass(frozen=True)
class TemplateRoute:
    """模板裡一條 API Gateway 路由的解析結果"""

    # 路由在模板 Resources 底下的邏輯名稱，例如 JobStatusRoute
    logical_name: str
    # 路由的 RouteKey，例如 GET /api/jobs/{job_id}
    route_key: str
    # 路由的整合匯入的函式匯出名稱（${Environment}- 之後的部分），例如 JobServiceFunctionArn
    export_name: str


@dataclass(frozen=True)
class ServiceRouteTable:
    """以 routeKey 分派請求的服務，與它的路由對照表"""

    # 服務名稱，寫在失敗訊息裡，例如「任務服務」
    name: str
    # 這個服務的函式 ARN 在模板裡的匯出名稱
    export_name: str
    # 這個服務的公開入口：測試把 HTTP 事件交給 Backend.handle_event_at(entry, event)，由它交給該服務的 lambda_handler
    entry: Entry
    # 這個服務的路由對照表（routes 模組的 _ROUTES），鍵是 routeKey
    route_table: Mapping[str, Any]
    # 這個服務的路由對照表所在的原始碼檔案（routes 模組的 __file__）：平台合約測試逐行讀的就是這個檔案
    source_file: Path
    # 平台合約測試的 paths.go 裡，記錄這支路由檔路徑的常數名稱
    contract_path_constant: str


# 以 routeKey 分派請求的兩個服務，以及各自的公開入口、路由對照表與原始碼檔案
SERVICE_ROUTE_TABLES = (
    ServiceRouteTable(
        name="任務服務",
        export_name=JOB_SERVICE_EXPORT,
        entry=Entry.JOB_SERVICE,
        route_table=job_routes._ROUTES,
        source_file=Path(job_routes.__file__),
        contract_path_constant="JobServiceRoutesFile",
    ),
    ServiceRouteTable(
        name="打包服務",
        export_name=PACKAGER_EXPORT,
        entry=Entry.PACKAGER,
        route_table=package_routes._ROUTES,
        source_file=Path(package_routes.__file__),
        contract_path_constant="PackagerRoutesFile",
    ),
)


@dataclass(frozen=True)
class RouteTableExample:
    """spec 範例表「Route tables compared per service」的一列：值都是寫死的，不從模板或對照表推出來"""

    # 服務名稱，寫在失敗訊息裡，例如「任務服務」
    service_name: str
    # 這條路由的整合匯入的函式匯出名稱（${Environment}- 之後的部分），例如 JobServiceFunctionArn
    export_name: str
    # 模板與服務的路由對照表共用的路由鍵，例如 GET /api/jobs/{job_id}
    route_key: str
    # 處理函式從 pathParameters 讀取的名稱；路由鍵沒有大括號時是空集合
    path_parameter_names: frozenset[str]


# spec 範例表「Route tables compared per service」的四列，逐列寫死：
# 值直接抄自 spec，不引用上面的匯出名稱常數，也不從 SERVICE_ROUTE_TABLES 或模板推出來，
# 這樣模板與對照表（甚至上面的常數）被一起改錯時，這個測試仍會失敗
ROUTE_TABLE_EXAMPLES = (
    RouteTableExample("任務服務", "JobServiceFunctionArn", "POST /api/photos", frozenset()),
    RouteTableExample("任務服務", "JobServiceFunctionArn", "GET /api/jobs/{job_id}", frozenset({"job_id"})),
    RouteTableExample("打包服務", "PackagerFunctionArn", "POST /api/packages", frozenset()),
    RouteTableExample("打包服務", "PackagerFunctionArn", "GET /api/packages/{package_id}", frozenset({"package_id"})),
)


@dataclass(frozen=True)
class _Entry:
    """縮排區塊底下的一個直接子項目"""

    # 子項目的名稱，例如 RouteKey
    key: str
    # 寫在同一行的值，已去掉行尾註解與前後空白；值寫在下面幾行時是空字串
    value: str
    # 寫在這個子項目下面、縮排比它更深的所有行（空白行與整行註解不含在內）
    children: tuple[str, ...]


def _parse_error(*parts: str) -> TemplateParseError:
    """把說明接成一則例外，最後固定附上「要同步這個測試」的提醒

    Args:
        *parts: 說明的各段文字，依序接在一起

    Returns:
        TemplateParseError，呼叫端用 raise 拋出
    """
    return TemplateParseError("".join(parts) + SYNC_HINT)


def _indent_of(line: str) -> int:
    """回傳一行開頭的空白字元數

    Args:
        line: 模板的一行文字

    Returns:
        開頭的空白字元數
    """
    return len(line) - len(line.lstrip(" "))


def _is_ignorable(line: str) -> bool:
    """判斷空白行與整行註解：這兩種行不參與縮排判斷，也不是子項目

    Args:
        line: 模板的一行文字

    Returns:
        是空白行或整行註解時為 True
    """
    stripped = line.strip()
    return stripped == "" or stripped.startswith("#")


def _strip_trailing_comment(line: str) -> str:
    """去掉一行 YAML 後面的行尾註解（空白或 tab 加 #，連同前面多出來的空白一起去掉）

    引號字串裡的 # 不是註解：逐字掃描並記住目前是否在單引號或雙引號裡，只有不在引號裡的才算註解開頭。
    雙引號字串裡的反斜線會跳脫下一個字元。

    Args:
        line: 模板的一行文字

    Returns:
        去掉行尾註解的文字；沒有行尾註解時原樣回傳
    """
    quote = ""
    index = 0
    while index < len(line):
        char = line[index]
        if quote:
            if char == "\\" and quote == '"':
                index += 1
            elif char == quote:
                quote = ""
        elif char in ("'", '"'):
            quote = char
        elif char == "#" and index > 0 and line[index - 1] in (" ", "\t"):
            return line[:index].rstrip(" \t")
        index += 1
    return line


def _split_key_value(text: str) -> tuple[str, str] | None:
    """把「名稱: 值」拆成名稱與值；只有「名稱:」（後面沒有值）時，值是空字串

    Args:
        text: 已去掉行尾註解與前後空白的一行文字

    Returns:
        (名稱, 值)；不是這兩種寫法（例如清單項目）時回傳 None
    """
    if ": " in text:
        key, _, value = text.partition(": ")
        return key.strip(), value.strip()
    if text.endswith(":"):
        return text[:-1].strip(), ""
    return None


def _unquote(value: str) -> str:
    """去掉值外層成對的單引號或雙引號

    Args:
        value: 寫在同一行的值

    Returns:
        去掉外層引號的值；沒有成對的引號時原樣回傳
    """
    if len(value) >= 2 and value[0] == value[-1] and value[0] in ("'", '"'):
        return value[1:-1]
    return value


def _read_entries(lines: Iterable[str]) -> list[_Entry]:
    """依出現順序讀出一段縮排區塊的所有直接子項目

    直接子項目的縮排是區塊內最淺的縮排，比它更深的行歸給前一個子項目。空白行與整行註解一律略過。
    縮排和直接子項目相同、卻不是「名稱: 值」的行（例如清單項目）不是子項目，它底下更深的行也一併略過。

    Args:
        lines: 區塊的所有原始文字行，不含區塊標題那一行

    Returns:
        直接子項目的清單，順序與模板相同
    """
    code_lines = [line for line in lines if not _is_ignorable(line)]
    if not code_lines:
        return []
    indent = min(_indent_of(line) for line in code_lines)
    found: list[tuple[str, str, list[str]]] = []
    current: list[str] | None = None
    for line in code_lines:
        if _indent_of(line) == indent:
            parsed = _split_key_value(_strip_trailing_comment(line).strip())
            if parsed is None:
                current = None
            else:
                current = []
                found.append((parsed[0], parsed[1], current))
        elif current is not None:
            current.append(line)
    return [_Entry(key, value, tuple(children)) for key, value, children in found]


def _find_entry(entries: Iterable[_Entry], key: str) -> _Entry | None:
    """找出名為 key 的第一個子項目

    Args:
        entries: 一個區塊的直接子項目
        key: 要找的名稱

    Returns:
        找到的子項目；沒有時回傳 None
    """
    return next((entry for entry in entries if entry.key == key), None)


def _entry_value(entries: Iterable[_Entry], key: str) -> str | None:
    """取得名為 key 的子項目寫在同一行的值

    Args:
        entries: 一個區塊的直接子項目
        key: 要找的名稱

    Returns:
        子項目的值；沒有這個子項目時回傳 None，值寫在下面幾行時是空字串
    """
    entry = _find_entry(entries, key)
    return None if entry is None else entry.value


def _resource_type(fields: Iterable[_Entry]) -> str:
    """讀出資源的 Type，去掉外層成對的單引號或雙引號

    Args:
        fields: 資源的直接子項目（Type、Properties 等）

    Returns:
        資源的類型，例如 AWS::ApiGatewayV2::Route；資源沒有 Type 時是空字串
    """
    return _unquote(_entry_value(fields, "Type") or "")


def _properties_of(fields: Iterable[_Entry]) -> list[_Entry]:
    """讀出資源的 Properties 區塊底下的直接子項目

    Args:
        fields: 資源的直接子項目（Type、Properties 等）

    Returns:
        Properties 底下的直接子項目；資源沒有 Properties 時是空清單
    """
    properties = _find_entry(fields, "Properties")
    return [] if properties is None else _read_entries(properties.children)


def _read_resources(template_text: str) -> dict[str, list[_Entry]]:
    """在頂層 Resources 區塊裡，以最淺的縮排切出每個資源

    Args:
        template_text: 模板的完整文字

    Returns:
        「資源的邏輯名稱 → 資源的直接子項目（Type、Properties 等）」，順序與模板相同

    Raises:
        TemplateParseError: 找不到頂層的 Resources 區塊
    """
    lines = template_text.replace("\r\n", "\n").split("\n")
    start = None
    for index, line in enumerate(lines):
        if _strip_trailing_comment(line).rstrip() == "Resources:":
            start = index + 1
            break
    if start is None:
        raise _parse_error("找不到頂層的「Resources:」區塊。")
    end = len(lines)
    for index in range(start, len(lines)):
        if not _is_ignorable(lines[index]) and _indent_of(lines[index]) == 0:
            end = index
            break
    return {entry.key: _read_entries(entry.children) for entry in _read_entries(lines[start:end])}


def _read_imported_export(integration_fields: Iterable[_Entry]) -> str | None:
    """讀出整合的 IntegrationUri 匯入的函式匯出名稱

    只看整合的 IntegrationUri：呼叫權限（AWS::Lambda::Permission）的 FunctionName 也有 Fn::ImportValue，
    但那不是路由送往的函式，不能拿來判斷。

    Args:
        integration_fields: 整合資源的直接子項目

    Returns:
        ${Environment}- 之後的匯出名稱；IntegrationUri 不是 Fn::ImportValue: !Sub "${Environment}-<名稱>" 時回傳 None
    """
    uri = _find_entry(_properties_of(integration_fields), "IntegrationUri")
    if uri is None:
        return None
    imported = _entry_value(_read_entries(uri.children), "Fn::ImportValue")
    if imported is None:
        return None
    match = IMPORT_VALUE_PATTERN.fullmatch(imported)
    return None if match is None else match.group("name")


def _parse_route(name: str, fields: list[_Entry], resources: Mapping[str, list[_Entry]]) -> TemplateRoute:
    """解析一條路由：讀出路由鍵，找到它的整合，再讀出整合匯入的函式匯出名稱

    Args:
        name: 路由的邏輯名稱
        fields: 路由資源的直接子項目
        resources: 模板的所有資源，鍵是邏輯名稱，用來找路由 Target 指向的整合

    Returns:
        這條路由的解析結果

    Raises:
        TemplateParseError: 路由或整合帶 Condition、讀不出路由鍵、Target 不是 !Sub "integrations/${...}"、
            Target 指向的整合不存在、整合沒有可辨識的匯入，或匯入的名稱不在已知的三個之內
    """
    if _find_entry(fields, "Condition") is not None:
        raise _parse_error(
            f"路由 {name} 帶有 Condition：",
            "逐行解析不求值條件，無法判斷哪個環境有這條路由。",
        )

    properties = _properties_of(fields)
    route_key = _unquote(_entry_value(properties, "RouteKey") or "")
    if route_key == "" or route_key.startswith("!"):
        raise _parse_error(
            f"路由 {name} 讀不出 RouteKey：",
            "Properties 底下要有一行「RouteKey: <方法> <路徑>」，值要直接寫出文字。",
        )

    target = _entry_value(properties, "Target") or ""
    target_match = TARGET_PATTERN.fullmatch(target)
    if target_match is None:
        raise _parse_error(
            f"路由 {name} 的 Target 讀不出整合：目前是「{target}」，",
            '要寫成 !Sub "integrations/${<整合的邏輯名稱>}"。',
        )

    integration_name = target_match.group("name")
    integration_fields = resources.get(integration_name)
    if integration_fields is None:
        raise _parse_error(
            f"路由 {name} 的 Target 指向整合 {integration_name}，",
            "但模板的 Resources 裡沒有這個資源。",
        )
    integration_type = _resource_type(integration_fields)
    if integration_type != INTEGRATION_RESOURCE_TYPE:
        shown_type = integration_type or "（沒有 Type）"
        raise _parse_error(
            f"路由 {name} 的 Target 指向資源 {integration_name}，",
            f"但它的 Type 是「{shown_type}」，不是 {INTEGRATION_RESOURCE_TYPE}。",
        )
    if _find_entry(integration_fields, "Condition") is not None:
        raise _parse_error(
            f"路由 {name} 的整合 {integration_name} 帶有 Condition：",
            "逐行解析不求值條件，無法判斷哪個環境有這條路由。",
        )

    export_name = _read_imported_export(integration_fields)
    if export_name is None:
        raise _parse_error(
            f"路由 {name} 的整合 {integration_name} 讀不出匯入的函式：",
            'IntegrationUri 底下要有一行「Fn::ImportValue: !Sub "${Environment}-<匯出名稱>"」。',
        )
    if export_name == PHOTO_EXPORT:
        raise _parse_error(
            f"路由 {name} 的整合 {integration_name} 匯入了照片函式的 {PHOTO_EXPORT}：",
            "照片函式不接任何 API 路由，路由不能匯入它。",
        )
    if export_name not in KNOWN_EXPORTS:
        known_names = "、".join(sorted(KNOWN_EXPORTS))
        raise _parse_error(
            f"路由 {name} 的整合 {integration_name} 匯入了這個測試不認得的函式匯出 {export_name}，",
            f"目前只認得 {known_names}。",
            "請決定這個新函式要不要納入路由鍵的比對，再更新這個測試的已知名稱。",
        )
    return TemplateRoute(name, route_key, export_name)


def parse_template_routes(template_text: str) -> list[TemplateRoute]:
    """從模板文字解析出每一條 AWS::ApiGatewayV2::Route

    依賴的寫法（逐行解析，不求值條件與內建函式）：
    - Resources 區塊在頂層（縮排 0），底下每個資源的名稱縮排相同，用 Type 判斷是路由還是整合
    - 路由的 Properties 底下有直接寫出文字的 RouteKey，以及 !Sub "integrations/${<整合名稱>}" 的 Target
    - 整合的 Properties 底下，IntegrationUri 的下一層是 Fn::ImportValue: !Sub "${Environment}-<匯出名稱>"
    - 路由與它的整合都沒有 Condition
    - Type、RouteKey，以及兩個 !Sub 的字串，都接受雙引號或單引號（和 Go 端用 YAML 解析器的結果一致），
      其他不認得的寫法（例如沒有引號的 !Sub 字串，或前後引號不同種）一律拋出例外

    Args:
        template_text: API Gateway 模板的完整文字

    Returns:
        每條路由的解析結果，順序與模板相同

    Raises:
        TemplateParseError: 找不到 Resources 區塊，或任何一條路由讀不出來、帶 Condition、匯入未知的函式
    """
    resources = _read_resources(template_text)
    return [
        _parse_route(name, fields, resources)
        for name, fields in resources.items()
        if _resource_type(fields) == ROUTE_RESOURCE_TYPE
    ]


def load_template_routes() -> list[TemplateRoute]:
    """讀取真實的 API Gateway 模板，解析出所有路由

    Returns:
        每條路由的解析結果

    Raises:
        TemplateParseError: 模板有讀不出來的路由
    """
    return parse_template_routes(API_GATEWAY_TEMPLATE_PATH.read_text(encoding="utf-8"))


def find_missing_route_keys(
    routes: Iterable[TemplateRoute],
    export_name: str,
    route_table: Collection[str],
) -> list[str]:
    """找出模板裡匯入指定函式的路由鍵之中，對照表沒有的那些

    對照表多出模板沒有的鍵不算缺少，這是單向比對。

    Args:
        routes: 模板解析出的路由
        export_name: 服務的函式匯出名稱，只看匯入它的路由
        route_table: 服務的路由對照表（鍵是 routeKey）

    Returns:
        對照表缺少的路由鍵，排序後回傳；都有時是空清單
    """
    template_keys = {route.route_key for route in routes if route.export_name == export_name}
    return sorted(template_keys - set(route_table))


def describe_missing_route_keys(service_name: str, missing_keys: Iterable[str]) -> str:
    """寫出對照表缺少哪些路由鍵的失敗訊息，並提醒新增與移除路由的合併順序

    Args:
        service_name: 服務名稱，例如「任務服務」
        missing_keys: 對照表缺少的路由鍵

    Returns:
        正體中文的失敗訊息，路由鍵排序後列出
    """
    key_text = "、".join(f"「{key}」" for key in sorted(missing_keys))
    return f"{service_name}的路由對照表缺少模板用到的路由鍵：{key_text}。{ORDER_HINT}"


class RecordingPathParameters(dict[str, str]):
    """會記下被讀取的鍵的 pathParameters：鍵與值都是路由鍵大括號裡的名稱

    router.path_parameter 先確認 pathParameters 是 dict，再用 .get(名稱) 取值，所以 dict 的子類別可以直接放進事件。
    只攔「讀取某個鍵」的方法（get、[]、in）；json.dumps 與印出事件都不會呼叫它們，所以不會誤記。
    讀取不存在的鍵也會記下來，處理函式讀錯名稱時，才看得出它讀了什麼。
    """

    def __init__(self, names: Iterable[str]) -> None:
        """建立記錄用的路徑參數

        Args:
            names: 路由鍵大括號裡的名稱，每個名稱同時當鍵與值
        """
        super().__init__({name: name for name in names})
        # 被讀取過的鍵，不論這個鍵存不存在
        self.read_keys: set[str] = set()

    def get(self, key: str, default: str | None = None) -> str | None:
        """取值，並記下這個鍵被讀取過"""
        self.read_keys.add(key)
        return super().get(key, default)

    def __getitem__(self, key: str) -> str:
        """用 [] 取值，並記下這個鍵被讀取過；鍵不存在時照常拋出 KeyError"""
        self.read_keys.add(key)
        return super().__getitem__(key)

    def __contains__(self, key: object) -> bool:
        """用 in 判斷鍵存不存在，也算讀取，記下這個鍵"""
        if isinstance(key, str):
            self.read_keys.add(key)
        return super().__contains__(key)


def path_parameter_names(route_key: str) -> list[str]:
    """取出路由鍵裡大括號的名稱，順序與路由鍵相同

    Args:
        route_key: 路由鍵，例如 GET /api/jobs/{job_id}

    Returns:
        大括號裡的名稱，例如 ["job_id"]；路由鍵沒有大括號時是空清單
    """
    return PATH_PARAMETER_PATTERN.findall(route_key)


def describe_path_parameter_mismatch(
    route_key: str,
    expected_names: Iterable[str],
    read_names: Iterable[str],
) -> str:
    """寫出路徑參數名對不上的失敗訊息：路由鍵、鍵裡的名稱，以及處理函式讀取的名稱

    Args:
        route_key: 路由鍵，例如 GET /api/jobs/{job_id}
        expected_names: 路由鍵大括號裡的名稱
        read_names: 處理函式從 pathParameters 讀取的名稱

    Returns:
        正體中文的失敗訊息，兩組名稱都排序後列出，沒有名稱時寫「（沒有）」
    """
    expected_text = "、".join(f"「{name}」" for name in sorted(expected_names)) or "（沒有）"
    read_text = "、".join(f"「{name}」" for name in sorted(read_names)) or "（沒有）"
    parts = [
        f"路由 {route_key} 的鍵裡寫的路徑參數名是 {expected_text}，",
        f"但處理函式從 pathParameters 讀取的名稱是 {read_text}。",
        "兩者必須完全一致；處理函式改讀別的名稱，API Gateway 送來的路徑參數就會被當成缺少。",
    ]
    return "".join(parts)


def describe_service_without_template_route(service_name: str, export_name: str) -> str:
    """寫出「模板裡沒有任何路由匯入某個服務的函式」的失敗訊息，並提醒要一併更新服務清單

    Args:
        service_name: 服務名稱，例如「任務服務」
        export_name: 服務的函式匯出名稱，例如 JobServiceFunctionArn

    Returns:
        正體中文的失敗訊息
    """
    parts = [
        f"模板裡沒有任何路由匯入{service_name}的函式（{export_name}），比對會變成空轉。",
        "若這個服務的路由真的全部從模板移除了，要一併更新 SERVICE_ROUTE_TABLES。",
    ]
    return "".join(parts)


def send_route_event(
    test_case: unittest.TestCase,
    service: ServiceRouteTable,
    route_key: str,
) -> tuple[Any, RecordingPathParameters, str]:
    """送一個該路由鍵的 HTTP 事件進服務的公開入口

    事件的 routeKey 是這個路由鍵，請求內容是 None；pathParameters 是記錄用的 dict，鍵與值都是路由鍵大括號裡的名稱。
    後端接上記憶體替身（S3 與 Lambda），不連真的 AWS。只有交給入口的這一次呼叫，標準輸出會被擷取下來。
    每次呼叫都重新接上替身是刻意的：同一個測試逐列送多個路由鍵，全新的替身讓前一列寫入的任務或呼叫紀錄不會影響下一列。

    Args:
        test_case: 目前執行的測試，替身接上後端時用它在測試結束時還原
        service: 要送進哪個服務的公開入口
        route_key: 路由鍵，例如 GET /api/jobs/{job_id}

    Returns:
        (入口的回應, 記錄用的路徑參數, 這一次呼叫印到標準輸出的文字)
    """
    method, path = route_key.split(" ", 1)
    parameters = RecordingPathParameters(path_parameter_names(route_key))
    event = api_request(None, path=path, method=method, route_key=route_key)
    # 事件裡放的是記錄用的物件本身，不是複本，處理函式讀取時才記得到
    event["pathParameters"] = parameters
    backend = install_backend_fakes(test_case)
    output = io.StringIO()
    with contextlib.redirect_stdout(output):
        response = backend.handle_event_at(service.entry, event)
    return response, parameters, output.getvalue()


def _layout_error(*parts: str) -> RouteTableLayoutError:
    """把說明接成一則例外，最後固定附上「平台合約測試也逐行讀這個區塊，寫法要兩邊一起同步」的提醒

    Args:
        *parts: 說明的各段文字，依序接在一起

    Returns:
        RouteTableLayoutError，呼叫端用 raise 拋出
    """
    return RouteTableLayoutError("".join(parts) + ROUTE_TABLES_CONTRACT_TEST + LAYOUT_HINT)


def read_route_table_keys(source: str, path: str) -> list[str]:
    """逐行讀路由檔的原始碼，取出 _ROUTES 對照表的全部路由鍵，依出現的順序回傳

    規則和平台合約測試（infra/contract/platform/route_tables_test.go 的 readRouteTableKeys）完全相同：
    從第一行符合 ROUTE_TABLE_START_PATTERN 的行往下讀，到第 0 欄的單獨一行右大括號為止（右大括號之後只能有空白）。
    區塊裡每一行只能是空白行、# 開頭的註解（可以有縮排），或「"<路由鍵>": <處理函式名稱>,」（行尾可以接 # 註解）。
    右大括號有縮排、項目拆成多行、拿常數當鍵、值不是單純的名稱（例如 functools.partial(...)），都讀不出來。

    Args:
        source: 路由檔的完整原始碼
        path: 路由檔的名稱，只用在失敗訊息

    Returns:
        對照表的路由鍵，順序與原始碼相同

    Raises:
        RouteTableLayoutError: 找不到對照表、沒有以單獨一行右大括號結束、區塊裡沒有任何路由鍵，或有一行不是上面三種
    """
    lines = source.split("\n")
    start = next((index for index, line in enumerate(lines) if ROUTE_TABLE_START_PATTERN.match(line)), None)
    if start is None:
        raise _layout_error(
            f"{path} 找不到 _ROUTES 對照表：",
            "要有一行開頭是 _ROUTES（第 0 欄）、結尾是左大括號的程式。",
        )

    keys: list[str] = []
    for index in range(start + 1, len(lines)):
        line = lines[index]
        stripped = line.strip()
        if line.rstrip(" \t\r") == "}":
            if not keys:
                raise _layout_error(
                    f"{path} 第 {start + 1} 行開始的 _ROUTES 對照表裡，",
                    "沒有讀到任何路由鍵。",
                )
            return keys
        if stripped == "" or stripped.startswith("#"):
            continue
        match = ROUTE_TABLE_ENTRY_PATTERN.match(line)
        if match is None:
            raise _layout_error(
                f"{path} 第 {index + 1} 行讀不出對照表的鍵（{stripped!r}），",
                '這一行只能是空白行、# 開頭的註解，或「"路由鍵": 處理函式名稱,」（行尾可以接 # 註解）。',
            )
        keys.append(match.group(1))
    raise _layout_error(
        f"{path} 第 {start + 1} 行開始的 _ROUTES 對照表，",
        "沒有以單獨一行右大括號結束。",
    )


def describe_route_table_keys_mismatch(path: str, source_keys: list[str], runtime_keys: list[str]) -> str:
    """寫出「原始碼逐行讀出的鍵」和「執行時的對照表鍵」不同的失敗訊息

    Args:
        path: 路由檔的名稱
        source_keys: 逐行讀原始碼取出的路由鍵，依出現的順序
        runtime_keys: 執行時 _ROUTES 的鍵，依插入的順序

    Returns:
        正體中文的失敗訊息，附上平台合約測試也逐行讀這個區塊的提醒
    """
    parts = [
        f"{path} 逐行讀出的鍵是 {source_keys}，",
        f"和執行時的對照表鍵 {runtime_keys} 不同（鍵與順序都要一樣）。",
        ROUTE_TABLES_CONTRACT_TEST,
        LAYOUT_HINT,
    ]
    return "".join(parts)


# 一份有效的最小模板：頂層有 Parameters 與 Outputs，Resources 裡有三條路由。
# 提交路由的呼叫權限匯入的是別的函式（Go 函式），解析不能拿它判斷；狀態路由寫在它的整合前面，路由鍵加引號並帶行尾註解；
# 階段資源有巢狀內容與帶引號的鍵，解析要略過
VALID_TEMPLATE = """\
AWSTemplateFormatVersion: "2010-09-09"

Parameters:
  Environment:
    Type: String

# 頂層的整行註解不是資源
Resources:
  # 任務服務的提交整合
  PhotosIntegration:
    Type: AWS::ApiGatewayV2::Integration
    DependsOn:
      - PhotosInvokePermission
    Properties:
      ApiId: !Ref HttpApi
      IntegrationType: AWS_PROXY
      IntegrationUri:
        Fn::ImportValue: !Sub "${Environment}-JobServiceFunctionArn"

  # 呼叫權限的 FunctionName 也有 Fn::ImportValue，但匯入的是別的函式
  PhotosInvokePermission:
    Type: AWS::Lambda::Permission
    Properties:
      FunctionName:
        Fn::ImportValue: !Sub "${Environment}-GoFunctionArn"

  PhotosRoute:
    Type: AWS::ApiGatewayV2::Route
    DependsOn:
      - PhotosInvokePermission
    Properties:
      ApiId: !Ref HttpApi
      RouteKey: POST /api/photos
      Target: !Sub "integrations/${PhotosIntegration}"

  JobStatusRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      ApiId: !Ref HttpApi
      RouteKey: "GET /api/jobs/{job_id}"  # 行尾註解不屬於路由鍵
      Target: !Sub "integrations/${JobStatusIntegration}"

  JobStatusIntegration:
    Type: AWS::ApiGatewayV2::Integration
    Properties:
      ApiId: !Ref HttpApi
      IntegrationUri:
        Fn::ImportValue: !Sub "${Environment}-JobServiceFunctionArn"  # 任務服務

  PackageCreateRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      RouteKey: POST /api/packages
      Target: !Sub "integrations/${PackageCreateIntegration}"

  PackageCreateIntegration:
    Type: AWS::ApiGatewayV2::Integration
    Properties:
      IntegrationUri:
        Fn::ImportValue: !Sub "${Environment}-PackagerFunctionArn"

  ApiStage:
    Type: AWS::ApiGatewayV2::Stage
    Properties:
      RouteSettings: !If
        - ThrottleAiRouteOnly
        - "POST /api/photos/agent":
            ThrottlingBurstLimit: 5
        - !Ref AWS::NoValue

Outputs:
  ApiId:
    Value: !Ref HttpApi
"""

# 只有一條匯入任務服務函式的路由的最小模板，用來測單向比對
JOB_ROUTE_TEMPLATE = """\
Resources:
  JobStatusIntegration:
    Type: AWS::ApiGatewayV2::Integration
    Properties:
      IntegrationUri:
        Fn::ImportValue: !Sub "${Environment}-JobServiceFunctionArn"

  JobStatusRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      RouteKey: GET /api/jobs/{job_id}
      Target: !Sub "integrations/${JobStatusIntegration}"
"""

# 沒有 Resources 區塊的模板
NO_RESOURCES_TEMPLATE = """\
Parameters:
  Environment:
    Type: String
"""

# 路由沒有 RouteKey
MISSING_ROUTE_KEY_TEMPLATE = """\
Resources:
  BrokenIntegration:
    Type: AWS::ApiGatewayV2::Integration
    Properties:
      IntegrationUri:
        Fn::ImportValue: !Sub "${Environment}-JobServiceFunctionArn"

  BrokenRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      Target: !Sub "integrations/${BrokenIntegration}"
"""

# 路由的 Target 不是 !Sub "integrations/${...}"，而是直接引用整合
TARGET_NOT_SUB_TEMPLATE = """\
Resources:
  BrokenIntegration:
    Type: AWS::ApiGatewayV2::Integration
    Properties:
      IntegrationUri:
        Fn::ImportValue: !Sub "${Environment}-JobServiceFunctionArn"

  BrokenRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      RouteKey: GET /api/jobs/{job_id}
      Target: !Ref BrokenIntegration
"""

# 路由的 Target 指向的整合不在模板裡
TARGET_MISSING_INTEGRATION_TEMPLATE = """\
Resources:
  BrokenRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      RouteKey: GET /api/jobs/{job_id}
      Target: !Sub "integrations/${MissingIntegration}"
"""

# 整合的 IntegrationUri 不是 Fn::ImportValue（直接取函式的 ARN），沒有可辨識的匯入
NO_IMPORT_TEMPLATE = """\
Resources:
  BrokenIntegration:
    Type: AWS::ApiGatewayV2::Integration
    Properties:
      IntegrationUri: !GetAtt SomeFunction.Arn

  BrokenRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      RouteKey: GET /api/jobs/{job_id}
      Target: !Sub "integrations/${BrokenIntegration}"
"""

# 整合匯入了三個已知名稱以外的函式匯出
UNKNOWN_EXPORT_TEMPLATE = """\
Resources:
  NewFunctionIntegration:
    Type: AWS::ApiGatewayV2::Integration
    Properties:
      IntegrationUri:
        Fn::ImportValue: !Sub "${Environment}-NewFunctionArn"

  NewFunctionRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      RouteKey: GET /api/new/{new_id}
      Target: !Sub "integrations/${NewFunctionIntegration}"
"""

# 整合匯入了照片函式的匯出（PythonFunctionArn）：照片函式不接任何 API 路由，不是已知名稱
PHOTO_FUNCTION_EXPORT_TEMPLATE = """\
Resources:
  PhotoFunctionIntegration:
    Type: AWS::ApiGatewayV2::Integration
    Properties:
      IntegrationUri:
        Fn::ImportValue: !Sub "${Environment}-PythonFunctionArn"

  PhotoFunctionRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      RouteKey: POST /api/photos
      Target: !Sub "integrations/${PhotoFunctionIntegration}"
"""

# 路由帶 Condition
ROUTE_CONDITION_TEMPLATE = """\
Resources:
  ConditionalIntegration:
    Type: AWS::ApiGatewayV2::Integration
    Properties:
      IntegrationUri:
        Fn::ImportValue: !Sub "${Environment}-JobServiceFunctionArn"

  ConditionalRoute:
    Type: AWS::ApiGatewayV2::Route
    Condition: HasNewRoute
    Properties:
      RouteKey: GET /api/jobs/{job_id}
      Target: !Sub "integrations/${ConditionalIntegration}"
"""

# 路由的整合帶 Condition
INTEGRATION_CONDITION_TEMPLATE = """\
Resources:
  ConditionalIntegration:
    Type: AWS::ApiGatewayV2::Integration
    Condition: HasNewRoute
    Properties:
      IntegrationUri:
        Fn::ImportValue: !Sub "${Environment}-JobServiceFunctionArn"

  PlainRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      RouteKey: GET /api/jobs/{job_id}
      Target: !Sub "integrations/${ConditionalIntegration}"
"""

# 路由的 Target 指向的資源存在，但它是呼叫權限，不是整合（Type 也加了雙引號，訊息要寫出去掉引號之後的類型）
TARGET_NOT_INTEGRATION_TEMPLATE = """\
Resources:
  NotAnIntegration:
    Type: "AWS::Lambda::Permission"
    Properties:
      FunctionName:
        Fn::ImportValue: !Sub "${Environment}-JobServiceFunctionArn"

  BrokenRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      RouteKey: GET /api/jobs/{job_id}
      Target: !Sub "integrations/${NotAnIntegration}"
"""

# 路由與整合的 Type 分別加了單引號與雙引號：兩種引號都要能解析
QUOTED_TYPE_TEMPLATE = """\
Resources:
  QuotedIntegration:
    Type: "AWS::ApiGatewayV2::Integration"
    Properties:
      IntegrationUri:
        Fn::ImportValue: !Sub "${Environment}-JobServiceFunctionArn"

  QuotedRoute:
    Type: 'AWS::ApiGatewayV2::Route'
    Properties:
      RouteKey: GET /api/jobs/{job_id}
      Target: !Sub "integrations/${QuotedIntegration}"
"""

# RouteKey、Target 的 !Sub 字串與匯入名稱的 !Sub 字串都用單引號：和雙引號一樣要能解析
SINGLE_QUOTED_TEMPLATE = """\
Resources:
  SingleQuoteIntegration:
    Type: AWS::ApiGatewayV2::Integration
    Properties:
      IntegrationUri:
        Fn::ImportValue: !Sub '${Environment}-PackagerFunctionArn'

  SingleQuoteRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      RouteKey: 'POST /api/packages'
      Target: !Sub 'integrations/${SingleQuoteIntegration}'
"""

# Target 的 !Sub 字串前後的引號不同種（雙引號開頭、單引號結尾）：不認得，要失敗
MIXED_QUOTES_TEMPLATE = """\
Resources:
  BrokenIntegration:
    Type: AWS::ApiGatewayV2::Integration
    Properties:
      IntegrationUri:
        Fn::ImportValue: !Sub "${Environment}-JobServiceFunctionArn"

  BrokenRoute:
    Type: AWS::ApiGatewayV2::Route
    Properties:
      RouteKey: GET /api/jobs/{job_id}
      Target: !Sub "integrations/${BrokenIntegration}'
"""

# 路由對照表原始碼的有效寫法：型別標註、空白行、有縮排的註解、行尾註解都接受；
# 前面還有一個名稱相近的 _ROUTES_OTHER 區塊，不能被當成對照表
ROUTE_TABLE_VALID_SOURCE = """\
_ROUTES_OTHER = {
    "GET /api/other": _handle_other,
}

# 對照表上方的註解
_ROUTES: dict[str, _RouteHandler] = {
    # 有縮排的註解行
    "GET /api/jobs/{job_id}": _handle_job_status,  # 行尾註解

    "POST /api/packages": _handle_package_create,
}

def other():
    pass
"""

# 只有名稱相近的 _ROUTES_OTHER，沒有 _ROUTES
ROUTE_TABLE_MISSING_SOURCE = """\
_ROUTES_OTHER = {
    "GET /api/other": _handle_other,
}
"""

# 對照表的項目拆成多行：第 2 行只有「鍵: partial(」，讀不出完整的項目
ROUTE_TABLE_MULTILINE_ENTRY_SOURCE = """\
_ROUTES = {
    "GET /api/jobs/{job_id}": partial(
        _handle_job_status,
    ),
}
"""

# 對照表的值不是單純的名稱，而是帶點的名稱與呼叫
ROUTE_TABLE_CALL_VALUE_SOURCE = """\
_ROUTES = {
    "GET /api/jobs/{job_id}": functools.partial(_handle_job_status, name="job_id"),
}
"""

# 對照表拿常數當鍵，不是雙引號包起來的路由鍵
ROUTE_TABLE_CONSTANT_KEY_SOURCE = """\
_ROUTES = {
    JOB_ROUTE_KEY: _handle_job_status,
}
"""

# 對照表結尾的右大括號有縮排：只認第 0 欄的單獨一行右大括號
ROUTE_TABLE_INDENTED_CLOSING_SOURCE = """\
_ROUTES = {
    "GET /api/jobs/{job_id}": _handle_job_status,
    }
"""

# 開頭那一行的左大括號後面接了全形空白：Go 的規則只認 ASCII 空白，所以找不到對照表
ROUTE_TABLE_FULLWIDTH_SPACE_SOURCE = """\
_ROUTES = {\u3000
    "GET /api/jobs/{job_id}": _handle_job_status,
}
"""

# 對照表沒有以單獨一行右大括號結束
ROUTE_TABLE_UNCLOSED_SOURCE = """\
_ROUTES = {
    "GET /api/jobs/{job_id}": _handle_job_status,
"""

# 對照表是空的：區塊裡沒有任何路由鍵
ROUTE_TABLE_EMPTY_SOURCE = """\
_ROUTES = {
}
"""


class ParseTemplateRoutesTests(unittest.TestCase):
    """parse_template_routes 的固定字串案例：成功時結果正確，每一種讀不出來的寫法都拋出說明原因的例外"""

    def assert_parse_error(self, template: str, *keywords: str) -> str:
        """確認解析會拋出 TemplateParseError，訊息含有每個關鍵字，並提醒要同步這個測試

        Args:
            template: 要解析的模板文字
            *keywords: 訊息裡必須出現的關鍵字，例如資源名稱或匯入名稱

        Returns:
            例外的完整訊息，呼叫端可以再確認它沒有寫某段文字
        """
        with self.assertRaises(TemplateParseError) as context:
            parse_template_routes(template)
        message = str(context.exception)
        for keyword in (*keywords, "要同步這個測試"):
            self.assertIn(keyword, message)
        return message

    def test_read_name_route_key_and_imported_export_of_every_route(self):
        """每條路由都讀出邏輯名稱、路由鍵與整合匯入的名稱；呼叫權限、階段與註解都不影響結果"""
        routes = parse_template_routes(VALID_TEMPLATE)

        self.assertEqual(
            routes,
            [
                TemplateRoute("PhotosRoute", "POST /api/photos", "JobServiceFunctionArn"),
                TemplateRoute("JobStatusRoute", "GET /api/jobs/{job_id}", "JobServiceFunctionArn"),
                TemplateRoute("PackageCreateRoute", "POST /api/packages", "PackagerFunctionArn"),
            ],
        )

    def test_reject_template_without_resources_block(self):
        """沒有頂層的 Resources 區塊時失敗，不回傳空清單"""
        self.assert_parse_error(NO_RESOURCES_TEMPLATE, "Resources")

    def test_reject_route_without_route_key(self):
        """(a) 讀不出 RouteKey 時失敗，訊息寫出路由的邏輯名稱"""
        self.assert_parse_error(MISSING_ROUTE_KEY_TEMPLATE, "BrokenRoute", "RouteKey")

    def test_reject_target_that_is_not_sub_integrations(self):
        """(b) Target 不是 !Sub "integrations/${...}" 時失敗，訊息寫出路由的邏輯名稱"""
        self.assert_parse_error(TARGET_NOT_SUB_TEMPLATE, "BrokenRoute", "Target")

    def test_reject_target_that_points_at_a_missing_integration(self):
        """(b) Target 指向的整合不在模板裡時失敗，訊息寫出路由與找不到的整合名稱"""
        self.assert_parse_error(TARGET_MISSING_INTEGRATION_TEMPLATE, "BrokenRoute", "MissingIntegration")

    def test_reject_target_that_points_at_a_resource_that_is_not_an_integration(self):
        """(b) Target 指向存在、但不是整合的資源（例如呼叫權限）時失敗，訊息寫出路由、資源與去掉引號後的類型"""
        self.assert_parse_error(
            TARGET_NOT_INTEGRATION_TEMPLATE,
            "BrokenRoute",
            "NotAnIntegration",
            "「AWS::Lambda::Permission」",
        )

    def test_reject_target_with_mismatched_quotes(self):
        """(b) Target 的 !Sub 字串前後的引號不同種時失敗：只認得前後同一種的單引號或雙引號"""
        self.assert_parse_error(MIXED_QUOTES_TEMPLATE, "BrokenRoute", "Target")

    def test_read_route_and_integration_whose_type_is_quoted(self):
        """路由的 Type 用單引號、整合的 Type 用雙引號時，兩者都照常解析，不會被悄悄略過"""
        routes = parse_template_routes(QUOTED_TYPE_TEMPLATE)

        self.assertEqual(
            routes,
            [TemplateRoute("QuotedRoute", "GET /api/jobs/{job_id}", "JobServiceFunctionArn")],
        )

    def test_read_route_key_target_and_import_written_with_single_quotes(self):
        """RouteKey、Target 的 !Sub 字串與匯入名稱的 !Sub 字串都用單引號時，照常解析，結果與雙引號相同"""
        routes = parse_template_routes(SINGLE_QUOTED_TEMPLATE)

        self.assertEqual(
            routes,
            [TemplateRoute("SingleQuoteRoute", "POST /api/packages", "PackagerFunctionArn")],
        )

    def test_reject_integration_without_recognizable_import(self):
        """(c) 整合的 IntegrationUri 不是 Fn::ImportValue 時失敗，訊息寫出路由與整合的邏輯名稱"""
        self.assert_parse_error(NO_IMPORT_TEMPLATE, "BrokenRoute", "BrokenIntegration", "IntegrationUri")

    def test_reject_unknown_export_name(self):
        """(d) 匯入名稱不是三個已知名稱之一時失敗，訊息寫出路由與匯入名稱，並說要決定新函式要不要納入比對，不附照片函式的說明"""
        message = self.assert_parse_error(UNKNOWN_EXPORT_TEMPLATE, "NewFunctionRoute", "NewFunctionArn", "納入")

        self.assertNotIn("不接任何 API 路由", message)

    # spectra-scenario: infrastructure-environments / Reject a template route that imports an unknown function export
    def test_reject_route_that_imports_the_photo_function_export(self):
        """(d) 路由匯入照片函式的匯出（PythonFunctionArn）時失敗：照片函式不接任何 API 路由，訊息寫出路由與匯入名稱"""
        self.assertNotIn(PHOTO_EXPORT, KNOWN_EXPORTS)

        self.assert_parse_error(
            PHOTO_FUNCTION_EXPORT_TEMPLATE,
            "PhotoFunctionRoute",
            PHOTO_EXPORT,
            "不接任何 API 路由",
        )

    def test_reject_route_with_condition(self):
        """(e) 路由帶 Condition 時失敗：逐行解析不求值條件"""
        self.assert_parse_error(ROUTE_CONDITION_TEMPLATE, "ConditionalRoute", "Condition")

    def test_reject_integration_with_condition(self):
        """(e) 路由的整合帶 Condition 時失敗：逐行解析不求值條件"""
        self.assert_parse_error(INTEGRATION_CONDITION_TEMPLATE, "PlainRoute", "ConditionalIntegration", "Condition")


class RouteKeyComparisonTests(unittest.TestCase):
    """單向比對函式的固定字串案例：對照表多出的鍵允許，缺少的鍵要被找出來並寫進失敗訊息"""

    # spectra-scenario: infrastructure-environments / Accept a route table key that the template does not route yet
    def test_accept_route_table_key_that_template_does_not_route_yet(self):
        """對照表比模板多一個鍵時，比對判定通過；對照表缺少模板在用的鍵時，仍然找得出來"""
        routes = parse_template_routes(JOB_ROUTE_TEMPLATE)

        table_with_extra_key = {"GET /api/jobs/{job_id}", "GET /api/jobs/{job_id}/extra"}
        self.assertEqual(find_missing_route_keys(routes, JOB_SERVICE_EXPORT, table_with_extra_key), [])

        table_without_template_key = {"GET /api/jobs/{job_id}/extra"}
        self.assertEqual(
            find_missing_route_keys(routes, JOB_SERVICE_EXPORT, table_without_template_key),
            ["GET /api/jobs/{job_id}"],
        )

    def test_only_compare_routes_that_import_the_service_export(self):
        """只比對匯入該服務函式的路由：匯入別的函式（例如 AI 解析器）的路由鍵不算這個服務缺少"""
        routes = [
            TemplateRoute("JobStatusRoute", "GET /api/jobs/{job_id}", JOB_SERVICE_EXPORT),
            TemplateRoute("AiAgentRoute", "POST /api/photos/agent", AI_EXPORT),
            TemplateRoute("PackageCreateRoute", "POST /api/packages", PACKAGER_EXPORT),
        ]

        self.assertEqual(find_missing_route_keys(routes, JOB_SERVICE_EXPORT, set()), ["GET /api/jobs/{job_id}"])
        self.assertEqual(find_missing_route_keys(routes, PACKAGER_EXPORT, set()), ["POST /api/packages"])

    def test_failure_message_names_the_service_and_lists_sorted_missing_keys(self):
        """失敗訊息寫出服務名稱與排序後的缺少路由鍵，並提醒新增與移除路由的合併順序"""
        routes = [
            TemplateRoute("SecondRoute", "GET /api/jobs/{job_id}/b", JOB_SERVICE_EXPORT),
            TemplateRoute("FirstRoute", "GET /api/jobs/{job_id}", JOB_SERVICE_EXPORT),
        ]

        missing = find_missing_route_keys(routes, JOB_SERVICE_EXPORT, set())
        message = describe_missing_route_keys("任務服務", missing)

        self.assertEqual(missing, ["GET /api/jobs/{job_id}", "GET /api/jobs/{job_id}/b"])
        self.assertIn("任務服務", message)
        self.assertIn("「GET /api/jobs/{job_id}」、「GET /api/jobs/{job_id}/b」", message)
        self.assertIn("新增路由要先合併後端、再合併平台", message)
        self.assertIn("移除路由要先合併平台、再合併後端", message)


class TemplateAndRouteTableTests(unittest.TestCase):
    """真實的 API Gateway 模板與兩個服務的路由對照表：模板接到服務的路由，路由鍵都要在對照表裡"""

    def test_every_compared_export_has_a_route_table(self):
        """要比對的匯出名稱和兩個服務的路由對照表一一對應，新增要比對的名稱時不會漏掉對照表"""
        exports = {service.export_name for service in SERVICE_ROUTE_TABLES}

        self.assertEqual(exports, COMPARED_EXPORTS)

    def test_template_has_routes_and_route_tables_are_not_empty(self):
        """不是空轉的檢查：模板至少解析出一條路由，兩個服務的路由對照表都不是空的"""
        routes = load_template_routes()

        self.assertTrue(routes, "從模板解析不出任何路由，比對會變成空轉")
        for service in SERVICE_ROUTE_TABLES:
            with self.subTest(service=service.name):
                self.assertTrue(service.route_table, f"{service.name}的路由對照表是空的，比對會變成空轉")

    def test_every_service_has_a_route_in_the_template(self):
        """不是空轉的檢查：要比對的每個服務，在真實模板裡都至少有一條路由匯入它的函式

        這樣某個服務的路由全部掉出模板的解析結果（例如寫法改了被略過）時，比對不會悄悄變成空轉。
        """
        routes = load_template_routes()

        for service in SERVICE_ROUTE_TABLES:
            with self.subTest(service=service.name):
                imported = [route for route in routes if route.export_name == service.export_name]
                message = describe_service_without_template_route(service.name, service.export_name)
                self.assertTrue(imported, message)

    # spectra-scenario: infrastructure-environments / Accept matching templates and route tables
    # spectra-scenario: infrastructure-environments / Accept matching templates and route tables / Route tables compared per service
    # spectra-scenario: infrastructure-environments / Reject removing a route table key that the template still uses
    def test_route_table_has_every_template_route_key(self):
        """模板裡匯入該服務函式的每個路由鍵，都是該服務路由對照表的鍵；對照表多出的鍵不算失敗"""
        routes = load_template_routes()

        for service in SERVICE_ROUTE_TABLES:
            with self.subTest(service=service.name):
                missing = find_missing_route_keys(routes, service.export_name, service.route_table)
                self.assertEqual(missing, [], describe_missing_route_keys(service.name, missing))

    # spectra-scenario: infrastructure-environments / Accept matching templates and route tables / Route tables compared per service
    def test_each_example_route_is_wired_through_template_route_table_and_handler(self):
        """範例表的每一列都用寫死的值，逐列確認模板、服務的路由對照表與處理函式三方對得上

        每一列確認三件事：模板有這個路由鍵，而且匯入表中的匯出；該服務的對照表有這個鍵；
        經服務入口送一個該路由鍵的事件，處理函式讀的路徑參數名稱剛好等於表中的值。

        和 test_route_table_has_every_template_route_key、
        test_handler_reads_exactly_the_path_parameter_names_in_its_route_key 不同：
        那兩個測試要比對的值是從模板或對照表推出來的，模板與對照表被一起改錯
        （例如 POST /api/photos 又被改接到別的函式，或兩邊同時改了路由鍵）時仍會通過；
        這個測試的期望值寫死在 ROUTE_TABLE_EXAMPLES，不會跟著一起變。
        服務只用寫死的匯出名稱，從 SERVICE_ROUTE_TABLES 找出公開入口與對照表。
        """
        routes = load_template_routes()
        services_by_export = {service.export_name: service for service in SERVICE_ROUTE_TABLES}

        for example in ROUTE_TABLE_EXAMPLES:
            with self.subTest(service=example.service_name, route_key=example.route_key):
                template_exports = [route.export_name for route in routes if route.route_key == example.route_key]
                self.assertEqual(
                    template_exports,
                    [example.export_name],
                    f"模板裡路由鍵 {example.route_key} 應該剛好有一條路由，而且匯入 {example.export_name}（{example.service_name}）",
                )

                self.assertIn(
                    example.export_name,
                    services_by_export,
                    f"沒有任何服務的路由對照表對應到 {example.export_name}（{example.service_name}）",
                )
                service = services_by_export[example.export_name]
                self.assertIn(
                    example.route_key,
                    service.route_table,
                    f"{example.service_name}的路由對照表沒有路由鍵 {example.route_key}",
                )

                response, parameters, output = send_route_event(self, service, example.route_key)

                self.assertIsInstance(response, dict)
                self.assertIn("statusCode", response)
                self.assertNotIn("未知的路徑", str(response_body(response)))
                self.assertEqual(
                    event_json_lines(output, UNKNOWN_ROUTE_EVENT),
                    [],
                    f"路由鍵 {example.route_key} 的事件被當成未知路由，模板與對照表的路由名稱對不上",
                )
                self.assertEqual(
                    parameters.read_keys,
                    set(example.path_parameter_names),
                    describe_path_parameter_mismatch(
                        example.route_key,
                        example.path_parameter_names,
                        parameters.read_keys,
                    ),
                )


class PathParameterHelperTests(unittest.TestCase):
    """路徑參數名比對用的小工具：取出路由鍵的大括號名稱、記錄被讀取的鍵、寫出對不上的失敗訊息"""

    def test_read_names_in_braces_of_a_route_key(self):
        """取出路由鍵大括號裡的名稱，順序與路由鍵相同；沒有大括號時是空清單；貪婪參數 {proxy+} 的名稱是 proxy"""
        self.assertEqual(path_parameter_names("GET /api/jobs/{job_id}"), ["job_id"])
        self.assertEqual(path_parameter_names("POST /api/packages"), [])
        self.assertEqual(path_parameter_names("GET /api/{group_id}/items/{item_id}"), ["group_id", "item_id"])
        self.assertEqual(path_parameter_names("GET /api/files/{proxy+}"), ["proxy"])

    def test_recording_path_parameters_records_reads_but_not_serialization(self):
        """用 get、[]、in 讀取的鍵都會記下來，包括不存在的鍵；轉成 JSON 與印出時不會誤記"""
        parameters = RecordingPathParameters(["job_id"])

        json.dumps(parameters)
        repr(parameters)
        self.assertEqual(parameters.read_keys, set())

        self.assertEqual(parameters.get("job_id"), "job_id")
        self.assertIsNone(parameters.get("id"))
        with self.assertRaises(KeyError):
            _ = parameters["other"]
        self.assertNotIn("missing", parameters)
        self.assertEqual(parameters.read_keys, {"job_id", "id", "other", "missing"})

    def test_mismatch_message_lists_route_key_and_both_sorted_name_sets(self):
        """失敗訊息寫出路由鍵、鍵裡的名稱與處理函式讀取的名稱，兩組都排序；沒有名稱時寫「（沒有）」"""
        message = describe_path_parameter_mismatch("GET /api/a/{b}/{a}", {"b", "a"}, {"id"})

        self.assertIn("GET /api/a/{b}/{a}", message)
        self.assertIn("「a」、「b」", message)
        self.assertIn("「id」", message)

        message_without_names = describe_path_parameter_mismatch("POST /api/packages", set(), {"job_id"})

        self.assertIn("（沒有）", message_without_names)
        self.assertIn("「job_id」", message_without_names)


class PathParameterNameTests(unittest.TestCase):
    """處理函式讀取的路徑參數名：經服務的公開入口送入 HTTP 事件，從事件的 pathParameters 觀察處理函式讀了哪些名稱"""

    # spectra-scenario: infrastructure-environments / Reject a handler that reads a different path parameter name
    def test_handler_reads_exactly_the_path_parameter_names_in_its_route_key(self):
        """對照表的每一個鍵（包含模板還沒用到的）各送一個事件：處理函式讀取的名稱剛好等於路由鍵大括號裡的名稱

        鍵沒有大括號時，處理函式不能讀任何路徑參數。回應要是有 statusCode 的 dict，而且不是未知路由的 404，
        才能確定事件真的進到那個鍵的處理函式，而不是被當成對不上的路由。判斷「不是未知路由」用兩個依據：
        回應內容沒有「未知的路徑」的文字，而且這次呼叫沒有印出 http_route_unknown 紀錄（不依賴訊息文字）。
        """
        for service in SERVICE_ROUTE_TABLES:
            for route_key in list(service.route_table):
                with self.subTest(route_key=route_key):
                    response, parameters, output = send_route_event(self, service, route_key)
                    expected_names = set(path_parameter_names(route_key))

                    self.assertIsInstance(response, dict)
                    self.assertIn("statusCode", response)
                    self.assertNotIn("未知的路徑", str(response_body(response)))
                    self.assertEqual(
                        event_json_lines(output, UNKNOWN_ROUTE_EVENT),
                        [],
                        f"路由鍵 {route_key} 的事件被當成未知路由，模板與對照表的路由名稱對不上",
                    )
                    self.assertEqual(
                        parameters.read_keys,
                        expected_names,
                        describe_path_parameter_mismatch(route_key, expected_names, parameters.read_keys),
                    )


class RouteTableSourceLayoutTests(unittest.TestCase):
    """_ROUTES 原始碼的寫法：用平台合約測試逐行讀的規則檢查，兩邊的解析器接受的寫法要一致

    平台合約測試（infra/contract/platform/route_tables_test.go）讀這兩支路由檔的文字，不執行 Python。
    後端的 PR 若把 _ROUTES 改成它讀不出來的寫法（例如項目拆成多行、值改成 functools.partial），
    Backend CI 本身會通過，要等合併之後下一個 Platform CI 或 Infra CI 才失敗。所以這裡用同一套規則檢查，在後端的 PR 就擋下。
    """

    def assert_layout_error(self, source: str, *keywords: str) -> None:
        """確認逐行讀取會拋出 RouteTableLayoutError，訊息含有每個關鍵字，並提醒兩邊要一起同步

        Args:
            source: 要讀取的路由檔原始碼
            *keywords: 訊息裡必須出現的關鍵字，例如行號
        """
        with self.assertRaises(RouteTableLayoutError) as context:
            read_route_table_keys(source, "測試用路由檔")
        message = str(context.exception)
        for keyword in (*keywords, "測試用路由檔", "要兩邊一起同步", ROUTE_TABLES_CONTRACT_TEST):
            self.assertIn(keyword, message)

    def test_read_keys_in_order_and_accept_comments_blank_lines_and_type_annotation(self):
        """有型別標註的開頭、空白行、有縮排的註解與行尾註解都接受，鍵依出現的順序回傳，名稱相近的 _ROUTES_OTHER 不算"""
        keys = read_route_table_keys(ROUTE_TABLE_VALID_SOURCE, "測試用路由檔")

        self.assertEqual(keys, ["GET /api/jobs/{job_id}", "POST /api/packages"])

    def test_reject_source_without_route_table(self):
        """沒有 _ROUTES（只有名稱相近的 _ROUTES_OTHER）時失敗"""
        self.assert_layout_error(ROUTE_TABLE_MISSING_SOURCE, "找不到 _ROUTES")

    def test_reject_entry_split_over_several_lines(self):
        """項目拆成多行時失敗（例如 ruff 把過長的項目拆行），訊息寫出讀不出來的行號"""
        self.assert_layout_error(ROUTE_TABLE_MULTILINE_ENTRY_SOURCE, "第 2 行")

    def test_reject_value_that_is_not_a_plain_name(self):
        """值不是單純的名稱（例如 functools.partial(...)）時失敗，訊息寫出讀不出來的行號"""
        self.assert_layout_error(ROUTE_TABLE_CALL_VALUE_SOURCE, "第 2 行")

    def test_reject_constant_as_key(self):
        """拿常數當鍵，不是雙引號包起來的路由鍵時失敗，訊息寫出讀不出來的行號"""
        self.assert_layout_error(ROUTE_TABLE_CONSTANT_KEY_SOURCE, "第 2 行")

    def test_reject_indented_closing_brace(self):
        """結尾的右大括號有縮排時失敗：只認第 0 欄的單獨一行右大括號"""
        self.assert_layout_error(ROUTE_TABLE_INDENTED_CLOSING_SOURCE, "第 3 行")

    def test_reject_fullwidth_space_after_opening_brace(self):
        """左大括號後面接全形空白時失敗：和 Go 端一樣只認 ASCII 空白"""
        self.assert_layout_error(ROUTE_TABLE_FULLWIDTH_SPACE_SOURCE, "找不到 _ROUTES")

    def test_reject_route_table_that_is_not_closed(self):
        """沒有以單獨一行右大括號結束時失敗"""
        self.assert_layout_error(ROUTE_TABLE_UNCLOSED_SOURCE, "沒有以單獨一行右大括號結束")

    def test_reject_empty_route_table(self):
        """區塊裡沒有任何路由鍵時失敗"""
        self.assert_layout_error(ROUTE_TABLE_EMPTY_SOURCE, "沒有讀到任何路由鍵")

    def test_mismatch_message_lists_both_key_lists_and_the_sync_reminder(self):
        """原始碼讀出的鍵與執行時的對照表鍵不同時，失敗訊息列出兩邊的鍵，並提醒平台合約測試也逐行讀這個區塊"""
        message = describe_route_table_keys_mismatch("測試用路由檔", ["GET /a"], ["GET /b"])

        self.assertIn("測試用路由檔", message)
        self.assertIn("GET /a", message)
        self.assertIn("GET /b", message)
        self.assertIn(ROUTE_TABLES_CONTRACT_TEST, message)
        self.assertIn("要兩邊一起同步", message)

    def test_contract_test_reads_the_same_route_files(self):
        """平台合約測試 paths.go 記錄的兩支路由檔，就是執行時載入 _ROUTES 的那兩支檔案

        搬動或改名路由檔卻沒有改 paths.go 時，Backend CI 就會失敗，不必等到下一個 Platform CI。
        """
        repo_root = CONTRACT_PATHS_FILE.parents[3]
        contract_paths = CONTRACT_PATHS_FILE.read_text(encoding="utf-8")
        for service in SERVICE_ROUTE_TABLES:
            with self.subTest(service=service.name):
                match = re.search(
                    rf'^\s*{service.contract_path_constant}\s*=\s*"([^"]+)"', contract_paths, re.MULTILINE
                )
                self.assertIsNotNone(match, f"paths.go 裡找不到常數 {service.contract_path_constant}")
                self.assertEqual(match.group(1), service.source_file.resolve().relative_to(repo_root).as_posix())

    def test_route_table_source_can_be_read_line_by_line_and_matches_runtime_keys(self):
        """兩支真實的路由檔都能用平台合約測試的規則逐行讀出 _ROUTES，讀到的鍵和執行時的對照表鍵依序相同

        鍵相同才能確認逐行讀到的就是執行時的對照表（不是檔案裡另一段長得像的內容）。
        """
        for service in SERVICE_ROUTE_TABLES:
            with self.subTest(service=service.name):
                path = str(service.source_file)
                source = service.source_file.read_text(encoding="utf-8")
                source_keys = read_route_table_keys(source, path)
                runtime_keys = list(service.route_table)

                self.assertEqual(
                    source_keys,
                    runtime_keys,
                    describe_route_table_keys_mismatch(path, source_keys, runtime_keys),
                )


if __name__ == "__main__":
    unittest.main()
