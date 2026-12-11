## Context

這個 change 原本只處理 #113（落單的代理字元）。審查後擁有者決定（2026-12-11）一併處理兩件根源相同的事：請求內容不是合法 JSON 物件時回 500（審查時發現的第三類問題），以及 #106（`indices` 含 `NaN`、`Infinity` 或溢位數字時回 500）。三者都發生在照片函式入口解析請求內容的同一步，所以 change 由 `reject-unencodable-request-text` 改名為 `reject-malformed-request-body`。

背景：#104 修正了 `helper.log_event`。落單的代理字元（U+D800–U+DFFF 範圍內不成對的單一字元，JSON 的 `"\ud800"` 跳脫會解成這種字元）印到 UTF-8 標準輸出時會拋錯，修正後改成印出跳脫文字。這是 `log-ignored-worker-events` 的決策「helper.log_event 把 UTF-8 無法編碼的字元印成 JSON 跳脫」，理由是印紀錄不應該因為內容而失敗。這個 change 不推翻它。

實測結果（2026-12-11，devcontainer；Python 3.12.16、boto3／botocore 1.44.18、awslambdaric 4.2.3；不連 AWS）：

- **botocore**：`put_object` 收到含落單代理字元的字串 `Body`、`get_object` 收到含落單代理字元的 `Key`，都在送出前拋出 `UnicodeEncodeError`。
- **awslambdaric**：`AWS_EXECUTION_ENV` 沒設定時，把回應裡的落單代理字元跳脫成 `\ud800`。設成 `AWS_Lambda_python3.12` 到 `3.15` 時改用 `ensure_ascii=False`，送回執行環境前的 UTF-8 編碼會失敗。後端 Dockerfile 沒有設定這個變數。2026-12-11 對正式 API 送出 `{"action": "\ud800"}`，回 HTTP 400，本文以 `\ud800` 跳脫文字出現：推論正式函式沒有設定這個變數（設了的話，執行環境會送不出回應），API Gateway 也原樣轉送跳脫文字。
- **以現有記憶體替身跑照片函式入口**，各種請求的結果見 proposal 的三張表：
  - 不合法 JSON、不是物件、巢狀 10000 層、base64 文字：未處理的錯誤。
  - `indices` 含 `NaN`、`Infinity`、`-Infinity`、`1e400`：回 400「照片選擇格式錯誤」，打包服務被同步呼叫一次。替身接受非標準 JSON 的事件；正式環境實測回 500（2026-12-11），#106 描述的原因是 Lambda 拒收非標準 JSON 的事件。
  - `blog_url` 是 `NaN`：回 202，並寫入 S3、派送 worker。
- **Python 3.12 的 `json.loads`**：接受 3000 層巢狀陣列，10000 層時自己拋出 `RecursionError`。以遞迴函式走訪解析結果，900 層就超過預設的遞迴上限 1000。

照片函式只接 API Gateway 的 `POST /api/photos`（`infra/platform/api-gateway.yaml` 的 `PhotosRoute`），所以請求內容是唯一由使用者控制、又會流到 S3、Lambda 事件與 HTTP 回應的來源。打包服務函式的請求只來自照片函式的 `workers.invoke_sync`，它以預設的 `json.dumps`（`ensure_ascii=True`）送出事件。

以下既有決策仍然有效，這個 change 不推翻：

- `unify-packaging-rules` 的 Non-Goal「不檢查 `blog_url` 的網域（#93）」：這個 change 只檢查請求內容的格式，不檢查網址。
- `split-packaging-service` 的決策「原函式以同步呼叫轉給打包服務」：合法的 `indices` 仍原樣轉交，由打包服務驗證格式（例如 `[0, "2"]` 仍回打包服務的「照片選擇格式錯誤」）。這個 change 只擋下根本不是標準 JSON 的請求內容。

## Goals / Non-Goals

**Goals:**

- 請求內容不是標準 JSON 物件、含非標準數值，或含無法編碼成 UTF-8 的字串時，照片函式回 HTTP 400，不再以未處理的錯誤結束，也不把這些值寫進 S3 或轉給打包服務。
- 這種請求在處理期間不讀寫 S3、不呼叫任何 Lambda、不建立 AWS client。
- 回應本文一定能編碼成 UTF-8，不再受 `AWS_EXECUTION_ENV` 與 API Gateway 轉送方式的影響。
- 找不到路由的請求不論內容都回 404，符合 `backend-api-routes` 的 What's New 規定。
- 中文、韓文與成對的代理字元（例如 😀 的 `\ud83d\ude00`）照常接受；空的請求內容照舊當成空物件。

**Non-Goals:**

- 不改 `storage/s3.py` 的 `write_json`、`write_json_if_match` 與 `response_builder.build_response` 的序列化方式（理由見決策「不改 S3 寫入與 HTTP 回應的序列化方式」）。
- 不在打包服務入口（`packager_app`／`packager/api.py`）另加同樣的檢查：它只收照片函式送出的事件，照片函式已經擋下。
- 不支援 base64 編碼的請求內容（理由見決策「不解碼 base64 請求內容」）。
- 不檢查 `blog_url` 的網域或格式（仍由 #93 處理），也不檢查各欄位的型別：那是各 action 自己的規則。
- 不碰 Go 函式（`POST /api/photos/agent`）：它不經過照片函式的入口。

## Decisions

### 先查路由，找到才解析與檢查請求內容

`router.py` 新增 `find_handler(path, method)`：回傳登記的 handler，找不到時回傳 `None`，路徑比對方式與原本的 `dispatch` 相同（去掉結尾的 `/`、方法轉大寫）。`app.lambda_handler` 的流程改成：

1. 背景 worker 事件（帶 `_async_worker`）：照舊交給 `workers.dispatch`。
2. `extract_route_info`；`OPTIONS` 照舊回 preflight。
3. `find_handler`：找不到時照舊回 `build_response(404, {"error": f"未知的路徑: {path}"})`，不解析請求內容。
4. 解析與檢查請求內容，不合法就回 400。
5. 以 `handler(body=..., event=..., context=...)` 呼叫 handler。

原本的 `router.dispatch` 移除。只有 `src/app.py` 匯入它（`src`、`tests` 都已搜尋確認），`tests/test_routes.py` 用的是 `router._routes`，不受影響。

- **理由**：
  - 審查指出，檢查放在查路由之前，會讓內容不合法的 `POST /api/whatsNew` 回 400，和 What's New 需求的「SHALL receive HTTP 404」衝突。改成先查路由，未知路徑一律 404，也順帶修好「未知路徑加上不合法 JSON 回 500」的既有問題。
  - 不帶 `requestContext.http` 的事件（不是 API Gateway 的請求）查不到路由，照舊回 404。
- **替代方案**：
  - 保留 `dispatch`，另外加 `find_handler`：不採用。`dispatch` 不再有呼叫端，留著是死碼。
  - 把檢查放進 `routes/photos.py` 的 `handle_photos`：不採用。請求內容的格式屬於入口解析，和必填欄位、action 分派不同層；之後新增的路由也應該受到同樣保護。

### 以嚴格模式解析請求內容

`_parse_request_body` 改成只處理 API Gateway 事件（走到這一步的事件一定有路由），規則如下：

| 事件的 `body` | 請求內容 |
| --- | --- |
| 沒有這個欄位、`None` 或空字串 | `{}`（照舊） |
| 字串 | 嚴格解析，見下方 |
| `dict`（只有手動組出的事件會這樣） | 原樣使用（照舊） |
| 其他型別 | `{}`（照舊） |

嚴格解析是 `json.loads(text, parse_constant=..., parse_float=...)`：

- `parse_constant` 收到 `NaN`、`Infinity`、`-Infinity` 時拋出 `ValueError`。
- `parse_float` 以 `float()` 轉換，結果不是有限數（`math.isfinite` 為假，例如 `1e400`、`-1e400`）時拋出 `ValueError`。
- 攔下 `ValueError`（`json.JSONDecodeError` 是它的子類別；位數超過 Python 上限的整數也拋這個）與 `RecursionError`，算不合法。
- 解析結果不是 `dict` 也算不合法。

原本的兩個分支移除：事件本身是字串時解析整個事件，以及事件沒有 `body` 時把整個事件當成請求內容。這兩種事件都不會有路由，查路由時就回 404；所有送進照片函式入口的測試事件都是 API Gateway 事件或背景 worker 事件（已搜尋確認）。

- **理由**：
  - 只靠 `json.loads` 的兩個掛勾就能拒絕非標準數值，不用自己寫解析器。
  - 溢位的數字在解析時就變成 `inf`，只能在 `parse_float` 攔下。
  - `isBase64Encoded` 為真時，base64 文字通常不是合法 JSON，就算剛好是（例如只有數字），也不會是物件，所以一定算不合法。
- **替代方案**：
  - #106 提的「在 `routes/photos.py` 以 `json.dumps(indices, allow_nan=False)` 檢查」：不採用。只擋 `indices` 一條路，`blog_url` 等欄位的 `NaN` 仍會寫進 S3。
  - 解析後再走訪一次找非有限數：不採用。掛勾已經在解析時處理，不用多走一次。

### 檢查整份請求內容，包括物件的鍵與用不到的欄位

解析結果裡的每一個字串都檢查：物件的值、物件的鍵、陣列的元素，任何深度都算。用不到的多餘欄位含落單代理字元也回 400。

- **理由**：規則簡單，不必知道哪個欄位會被用到。含這種字元的請求本來就不是正常用戶端會送的內容：Web 的 `JSON.stringify` 只有在字串本身已經壞掉時，才會送出不成對的跳脫。
- **替代方案**：
  - 只檢查 `routes/photos.py` 用得到的欄位：不採用。要維護一份欄位清單，新增欄位時容易漏掉。
  - 不檢查物件的鍵：不採用。鍵也是使用者控制的文字，多一個例外沒有好處。

### 以迴圈走訪請求內容，不用遞迴

檢查函式維護一份待檢查清單（堆疊），逐一取出值來看：遇到物件就把鍵和值放進清單，遇到陣列就把元素放進清單，函式不呼叫自己。

- **理由**：實測 `json.loads` 接受 3000 層巢狀，遞迴走訪在 900 層就拋出 `RecursionError`，這種請求會又變回 500。
- **替代方案**：把解析結果以 `json.dumps(..., ensure_ascii=False).encode("utf-8")` 重新序列化一次，攔 `UnicodeEncodeError`：不採用。`json.dumps` 也有遞迴深度限制，而且要多做一次完整序列化。

### 以 UTF-8 嚴格編碼判斷，成對的代理字元照常接受

對每個字串呼叫 `str.encode("utf-8")`（預設的嚴格模式），拋出 `UnicodeEncodeError` 就算無法編碼。

- **理由**：
  - 這和實際出錯的地方用的是同一個判斷（botocore 編碼 `Body` 與 `Key`、執行環境編碼回應），不會多擋，也不會漏擋。
  - Python 的字串只有代理字元無法編碼成 UTF-8。`json.loads` 會把成對的跳脫（例如 `\ud83d\ude00`）合成一個正常字元（😀），所以只有落單的代理字元會被擋下。
- **替代方案**：以正規表示式比對 U+D800–U+DFFF：不採用。判斷結果相同，但和實際出錯的邊界是兩套寫法。

### 所有格式問題回同一個 400 固定訊息，不帶回原值

不合法的請求內容一律回 HTTP 400，本文 `{"error": "請求內容格式錯誤，請檢查輸入後再試一次。"}`，訊息定義成 `app.py` 的常數 `_MALFORMED_BODY_MESSAGE`。

- **理由**：
  - 入口在解析階段判斷，不知道欄位的意義，一個訊息涵蓋所有情況。
  - Web 會讀出後端回應的 `error` 字串（`apps/web/src/lib/api/client.ts` 的 `extractServerError`），畫面要原樣顯示還是改顯示語系訊息，由各 store 決定，所以訊息要讓一般使用者看得懂。
  - 不帶回原值，回應本文就一定能編碼成 UTF-8。
  - #106 原本要求 `indices` 含非標準數值時沿用「照片選擇格式錯誤」的訊息；擁有者已同意改用這個通用訊息（2026-12-11）。Web 一律以 `JSON.stringify` 送出，不會產生這些值。
- **替代方案**：沿用各 action 原本的訊息（例如「缺少 job_id 參數」）：不採用，欄位其實沒有缺，訊息會誤導。

### 不解碼 base64 請求內容

`isBase64Encoded` 為真的請求，不先做 base64 解碼，照一般字串嚴格解析，結果一定不合法，回 400。

- **理由**：
  - Web 一律送 `Content-Type: application/json`（`apps/web/src/lib/api/client.ts`）。
  - API Gateway HTTP API 在什麼情況下會把請求內容改成 base64，沒有實測。
  - 支援解碼是新增功能，不在修正範圍內。從 500 改成 400 已經是正確的失敗。

### 不改 S3 寫入與 HTTP 回應的序列化方式

`write_json`、`write_json_if_match`、`build_response` 照舊以 `json.dumps(..., ensure_ascii=False)` 序列化，不加 `backslashreplace`，也不改 `allow_nan`。

- **理由**：
  - 入口擋下之後，目前沒有已知的路徑會把落單代理字元或非標準數值帶到這三處。請求內容已檢查；其他寫入的內容來自後端自己產生的識別碼與狀態、擷取結果，以及 Go 寫入的 AI 任務文件。
  - 萬一日後出現新的來源，維持「寫入時拋錯」比默默寫進跳脫文字更容易被發現。`log_event` 採用跳脫的理由（印紀錄不應該因內容失敗）不適用於資料寫入。
- **替代方案**：同時把三處都改成跳脫，當作第二道防線：不採用。沒有已知的來源要防，卻會改變三個共用函式的輸出。

### 後端版號 patch bump 到 2.1.4

在 devcontainer 的 `apps/backend` 執行 `uv version --bump patch --no-sync`，`pyproject.toml` 與 `uv.lock` 一起從 2.1.3 變成 2.1.4。

- **理由**：
  - 這是 bug 修正：原本回 500（或把不合法的值寫進 S3）的請求改回 400，對外 API 的形狀沒有變。依 monorepo 的版號規則屬於 patch，Backend CD 才會部署。
  - `--no-sync` 避免同步到掛載進容器、由 macOS 建立的 `apps/backend/.venv`。

## Implementation Contract

**行為：**

- 照片函式收到 API Gateway 的 HTTP 事件時，先查路由：
  - 找不到路由，照舊回 404「未知的路徑: <path>」，不解析請求內容。
  - 找到路由，以嚴格模式解析請求內容，以下任一情況回 HTTP 400，本文 `{"error": "請求內容格式錯誤，請檢查輸入後再試一次。"}`，headers 與其他回應相同（`build_response` 的 CORS headers）：
    - 不是合法 JSON，或解析時拋出 `RecursionError`。
    - 含 `NaN`、`Infinity`、`-Infinity`，或溢位成無限大的數字。
    - 解析結果不是物件。
    - 有任何字串（物件的值、鍵、陣列元素，任何深度）以 UTF-8 嚴格編碼會失敗。
- 這個 400 優先於所有 action 的回應，包括 `未知的 action: <action>`、`缺少 blog_url 參數`、打包服務的「照片選擇格式錯誤」等。
- 回這個 400 時，處理這個請求期間沒有任何 S3 呼叫、沒有任何 Lambda 呼叫（`Event` 與 `RequestResponse` 都沒有）、沒有建立任何 AWS client。
- 沒有 `body`、`body` 是 `None` 或空字串時，請求內容是 `{}`，回應和現在相同。
- 合法的請求內容，行為與現在完全相同。
- 背景 worker 事件與 `OPTIONS` preflight 不做這些檢查。

**介面：**

- `router.find_handler(path: str, method: str) -> Callable | None`；移除 `router.dispatch`。
- `app.py`：
  - `_parse_request_body(event) -> dict | None`：回傳 `None` 代表請求內容不合法；建議改名以反映新契約，例如 `_read_request_body`。
  - 新增私有函式 `_contains_unencodable_text(value) -> bool`：以迴圈走訪。
  - 新增常數 `_MALFORMED_BODY_MESSAGE`。
  - 函式、常數、掛勾各自寫正體中文 docstring 或註解。

**失敗模式：**

- 檢查本身不能拋出 `RecursionError`：`json.loads` 接受的深度（實測至少 3000 層）都要能檢查完；`json.loads` 自己拋出的 `RecursionError` 算不合法、回 400。
- 呼叫 handler 之後的錯誤（例如 S3 的 `AccessDenied`），照舊以未處理的錯誤結束。

**驗收：**

- 新測試檔 `apps/backend/tests/test_malformed_request_body.py`：
  - 不要用 `Backend.request`：它經 `flow_fakes.api_request` 以 `json.dumps(body, ensure_ascii=False)` 組出 body，送不出跳脫文字，也送不出原始字串。
  - 先以 `api_request({...})` 組出事件，再把 `event["body"]` 換成 `json.dumps(body)`（`ensure_ascii=True`，會產生 API Gateway 交給函式的 `\ud800` 跳脫文字）或直接組好的原始字串，以 `backend.handle_event(event)` 送入。
  - 測試 😀 時，Python 的值直接寫實際的 emoji 字元，由 `json.dumps` 產生跳脫對。不要在 Python 字面值裡寫兩個 `\u` 代理字元：那是兩個落單代理字元，不是 😀。
- 斷言 400、`error` 文字，以及 `backend.s3.calls`、`backend.lambda_client.invocations`、`backend.lambda_client.sync_invocations`、`backend.aws.requested_services` 都是空清單。
- 不修改 `tests/flow_fakes.py` 與 `tests/flow_wiring.py`。
- 對應 spec 情境的測試方法上方加 `# spectra-scenario: <capability> / <情境名稱>` 註解（比照 `tests/test_routes.py`）；情境有範例表時，下一行再加 `# spectra-scenario: <capability> / <情境名稱> / <範例名稱>`（比照 `tests/test_package_forwarding.py`）。
- 在 devcontainer 的 `apps/backend`，先 `export UV_PROJECT_ENVIRONMENT=$HOME/.venvs/naver-backend`，再執行以下三個指令，全部通過：
  - `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests`
  - `uv run --no-sync ruff check .`
  - `uv run --no-sync ruff format --check .`

**範圍：**

- **範圍內**：
  - `apps/backend/src/app.py` 的入口流程、解析與檢查。
  - `apps/backend/src/router.py` 的 `find_handler`，以及移除 `dispatch`。
  - 新測試檔、後端版號。
  - `apps/backend/CLAUDE.md`、`apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md` 的說明。
- **範圍外**：`storage/s3.py`、`response_builder.py`、`helper.py`、`routes/photos.py`、`packager/`、`packager_app.py`、`tests/flow_fakes.py`、`tests/flow_wiring.py`、Web、Go 函式、`infra/`。

## Risks / Trade-offs

- **[正常使用者被擋]** 使用者貼上的文字本身就含落單代理字元時，以前得到 500，現在得到 400 與可讀的訊息 → 這是預期的改善；Web 收到的是一般的 400，處理方式和其他 400 相同。
- **[多餘欄位含這種字元也被擋]** 用不到的欄位含落單代理字元或非標準數值時也回 400，以前可能會成功 → 正常用戶端不會送出這種內容，接受這個取捨。
- **[錯誤訊息變得籠統]** `indices` 含 `NaN` 的請求，從（測試替身裡的）「照片選擇格式錯誤」變成通用訊息 → 擁有者已同意；Web 不會送出這種內容。
- **[每個請求多走訪一次請求內容]** 走訪時間和請求內容大小成正比。照片 API 的請求通常只有幾個欄位，估計增加的時間可以忽略（估計值，未實測；要確認，可在 devcontainer 對接近 API Gateway 上限的大型請求內容計時）。沒有任何決策依賴這個估計。
- **[其他來源仍可能帶入落單代理字元]** 例如擷取結果裡的字串；這種情況照舊在寫入 S3 時拋錯 → 刻意維持會被看見的失敗，出現時再另開 issue。
