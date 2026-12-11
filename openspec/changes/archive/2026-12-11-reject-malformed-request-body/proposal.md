## Problem

照片函式（`POST /api/photos`）遇到格式不對的請求內容時，大多以未處理的錯誤結束（API 回 500），有些則把不合法的值寫進 S3 或轉給打包服務。這個 change 一併解決 #113 與 #106，以及審查時發現的第三類問題。以下是 2026-12-11 在 devcontainer 以記憶體替身實測的結果。

**一、字串含落單的代理字元（#113）。** 落單的代理字元是 U+D800–U+DFFF 範圍內不成對的單一字元，JSON 的 `"\ud800"` 跳脫會解成這種字元，它無法編碼成 UTF-8。S3 key 一列是另外以「key 比照真實 botocore 以 UTF-8 嚴格編碼」的改造替身跑出來的：

| 請求內容 | 目前的結果 |
| --- | --- |
| `{"action": "\ud800"}` | HTTP 400，但回應本文帶回原值：`{"error": "未知的 action: <落單代理字元>"}`，無法編碼成 UTF-8 |
| `{"action": "download", "blog_url": "\ud800"}` | 寫入任務文件時拋出 `UnicodeEncodeError`（API 500） |
| `{"action": "status", "job_id": "\ud800"}` | 以這個 `job_id` 組出的 S3 key 無法編碼，拋出 `UnicodeEncodeError`（API 500） |
| `{"action": "package", "job_id": "\ud800"}` | 打包服務讀 S3 時同樣拋錯，照片函式以 `ServiceInvocationError` 結束（API 500） |
| `{"action": "package_status", "package_id": "\ud800"}` | 同上（API 500） |

以真實的 boto3／botocore 1.44.18 確認（只攔下送出的 HTTP 請求，不連 AWS）：`put_object` 的字串 `Body`、`get_object` 的 `Key` 含落單代理字元時，都在送出前拋出 `UnicodeEncodeError`。`{"action": "\ud800"}` 的回應交給 Lambda 執行環境（awslambdaric 4.2.3）序列化時，結果取決於 `AWS_EXECUTION_ENV`：沒設定時跳脫成 `\ud800`，設成 `AWS_Lambda_python3.12` 等值時，送回執行環境前的 UTF-8 編碼會失敗。2026-12-11 對正式 API 實測，這個請求回 HTTP 400，本文是合法的 UTF-8 JSON，落單代理字元以 `\ud800` 跳脫文字出現：推論正式函式沒有設定這個變數（設了的話，執行環境會送不出回應），API Gateway 也原樣轉送跳脫文字。

**二、請求內容不是合法的 JSON 物件。**

| 請求內容 | 目前的結果 |
| --- | --- |
| `{`（不是合法 JSON） | `JSONDecodeError`（API 500） |
| `[]`、`"abc"`、`1`、`null` | 路由對結果呼叫 `.get` 時拋出 `AttributeError`（API 500） |
| 巢狀 10000 層的陣列 | `json.loads` 拋出 `RecursionError`（API 500） |
| `isBase64Encoded: true` 的 base64 文字 | `JSONDecodeError`（API 500） |
| 送到 `POST /api/whatsNew`、內容是 `{` | 解析在查路由之前執行，拋出 `JSONDecodeError`（API 500），不是 spec 規定的 404 |

**三、非標準的 JSON 數值（#106）。** Python 的 `json.loads` 會接受 `NaN`、`Infinity`、`-Infinity`，`1e400` 這類溢位的數字也會變成無限大。

- `indices` 含這些值時，照片函式把它原樣轉給打包服務。依 #106 的描述，`json.dumps` 產生的事件不是合法 JSON，Lambda 拒收；2026-12-11 正式環境實測確實回 500。測試替身接受這種事件，所以替身裡回 400「照片選擇格式錯誤」。
- `{"action": "download", "blog_url": NaN}` 回 HTTP 202，並把非標準的 `NaN` 寫進 S3 的任務文件。

**部署前的正式環境結果**（2026-12-11 11:40 UTC，以 `curl` 對正式 API 實測；這些請求都不會改動任何資料）：

| 請求內容 | 正式環境的回應 |
| --- | --- |
| `{"action": "download"}`（對照） | HTTP 400 `{"error": "缺少 blog_url 參數"}` |
| `{"action": "zip"}`（對照） | HTTP 400 `{"error": "未知的 action: zip"}` |
| `{"action": "status", "job_id": "\ud800"}` | HTTP 500 `{"message":"Internal Server Error"}` |
| `{` | HTTP 500 `{"message":"Internal Server Error"}` |
| `{"action": "package", "job_id": "<隨機 UUID>", "indices": [NaN]}` | HTTP 500 `{"message":"Internal Server Error"}` |
| `{"action": "\ud800"}` | HTTP 400 `{"error": "未知的 action: \ud800"}`，其中 `\ud800` 是 6 個 ASCII 字元的跳脫文字；本文可以 UTF-8 嚴格解碼，也是合法 JSON |

送完上表最後一個請求後，再送一次對照請求，0.2 秒就回 400，沒有冷啟動的跡象。

重現方式：對 API 送出 body 為 `{"action": "status", "job_id": "\ud800"}`、`{` 或 `{"action": "package", "job_id": "<任務 ID>", "indices": [NaN]}` 的請求。

## Root Cause

`app.lambda_handler` 先以 `_parse_request_body` 解析請求內容，再交給 `router.dispatch` 查路由。`_parse_request_body` 用 Python 預設的 `json.loads`，並假設請求內容一定是可以安全使用的 JSON 物件：

- 解析失敗（不合法 JSON、太深的巢狀、base64 文字）沒有攔下，以未處理的錯誤結束。
- 沒有確認解析結果是物件，路由對陣列、字串、數字或 `null` 呼叫 `.get` 時出錯。
- 預設接受非標準的 `NaN`、`Infinity`，以及溢位成無限大的數字；之後 `json.dumps` 寫出的 S3 文件與 Lambda 事件也就不是標準 JSON。
- 把 `\ud800` 解成落單代理字元。之後每個需要 UTF-8 的邊界都會失敗：S3 物件內容（`storage/s3.py` 的 `write_json`）、S3 key（以 `job_id`、`package_id` 組成），以及帶回原值的 HTTP 回應本文（`response_builder.build_response`）。
- 解析在查路由之前執行，所以找不到路由的請求也會因為解析失敗回 500，而不是 404。

入口只檢查必填欄位是否存在、是不是非空字串，沒有把整份請求內容當成不可信的輸入檢查。

## Proposed Solution

照片函式入口改成以下順序：

1. **先查路由**：找不到路由時照舊回 404，不解析請求內容。
2. **找到路由才嚴格解析請求內容**：只接受標準 JSON，拒絕 `NaN`、`Infinity`、`-Infinity` 與溢位成無限大的數字；解析失敗（包括太深的巢狀）也算不合法；解析結果必須是物件；整份內容的每一個字串（物件的值、物件的鍵、陣列元素，任何深度）都要能編碼成 UTF-8。
3. **任何一項不符**：回 HTTP 400，本文是 `{"error": "請求內容格式錯誤，請檢查輸入後再試一次。"}`。處理這個請求時不讀寫 S3、不呼叫任何 Lambda、不建立 AWS client。

事件沒有 `body` 欄位、`body` 欄位的值是 JSON null，或 body 是空字串時，照舊當成空物件。請求內容寫成文字 `null` 不一樣：解析後不是物件，算不合法、回 400。

這直接移除根本原因：不合法的請求內容在入口就被擋下，不會流到路由、S3 物件、S3 key、Lambda 事件與 HTTP 回應。上面三張表的請求一律得到同一個 400，不再帶回無法編碼的字元，所以回應不受 `AWS_EXECUTION_ENV` 與 API Gateway 轉送方式的影響；`POST /api/whatsNew` 不論內容都回 404。

## Non-Goals (optional)

範圍排除與不採用的做法記在 design.md 的 Goals / Non-Goals。

## Success Criteria

- 新的測試檔 `apps/backend/tests/test_malformed_request_body.py` 通過，涵蓋以下行為：
  - 上面三張表的請求，以及落單代理字元出現在物件的鍵、`indices` 陣列元素、3000 層巢狀陣列裡的請求，都回 HTTP 400 與錯誤訊息 `請求內容格式錯誤，請檢查輸入後再試一次。`。
  - 這些 400 請求的 `backend.s3.calls`、`backend.lambda_client.invocations`、`backend.lambda_client.sync_invocations`、`backend.aws.requested_services` 都是空的。
  - `blog_url` 含中文、韓文與成對的跳脫（`\ud83d\ude00`，也就是 😀）時照常回 HTTP 202，存進任務文件的 `blog_url` 是解碼後的字串。
  - 空的請求內容照舊回 400「缺少 blog_url 參數」：body 是空字串、事件沒有 `body` 欄位、`body` 欄位的值是 JSON null，三種都一樣。
  - `POST /api/whatsNew` 的內容是 `{` 時回 404「未知的路徑: /api/whatsNew」。
- 在 devcontainer 的 `apps/backend`（`UV_PROJECT_ENVIRONMENT` 指向容器內的獨立環境）執行以下三個指令，全部通過：
  - `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests`
  - `uv run --no-sync ruff check .`
  - `uv run --no-sync ruff format --check .`
- `apps/backend/pyproject.toml` 與 `apps/backend/uv.lock` 的後端版號都是 `2.1.4`。

## Impact

- Affected specs: backend-api-routes, backend-photo-extraction, backend-image-packaging
- Affected code:
  - Modified: apps/backend/src/app.py, apps/backend/src/router.py, apps/backend/pyproject.toml, apps/backend/uv.lock, apps/backend/CLAUDE.md, apps/backend/README.md, apps/backend/docs/README_zh-TW.md, apps/backend/docs/README_en-US.md
  - New: apps/backend/tests/test_malformed_request_body.py
  - Removed: 無
