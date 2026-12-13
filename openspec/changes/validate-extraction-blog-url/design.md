## Context

一般擷取的提交入口（`apps/backend/src/routes/photos.py` 的 `_handle_submit`）只檢查 `blog_url` 有沒有值，擷取 worker（`apps/backend/src/extraction/naver.py` 的 `handle_extraction_worker`）也直接把事件的 `blog_url` 交給 Playwright。issue #93 要在後端補上網址檢查。

另外兩個入口已有的規則（2026-12-13 讀原始碼確認）：

| 項目 | Web（`apps/web/src/lib/services/url-validator.ts` 的 `isValid`） | Go（`apps/backend-go/http.go` 的 `NormalizeBlogURL`） |
| --- | --- | --- |
| 前後空白 | 送出前先 `trim()`（`use-blog-input-store.ts`） | `strings.TrimSpace` 後再檢查 |
| scheme | 只接受小寫 `https://` | `https`，不分大小寫 |
| 主機 | 只接受小寫 `blog.naver.com`、`m.blog.naver.com`，後面一定要接 `/` | 轉小寫後剛好是兩者之一；不接受結尾的點、含 `%` 的主機 |
| 帳號密碼 | 正規表示式從主機開始比對，有帳號密碼就不符 | 有 `User` 就拒絕 |
| 連接埠 | 主機後面一定要接 `/`，所以帶連接埠就不符 | 有連接埠號碼就拒絕；`blog.naver.com:` 這種冒號後面沒有數字的寫法照 Go 的解析器視為沒有連接埠 |
| 長度 | 不限 | 最多 2048 位元組 |
| 控制字元、反斜線 | 不限 | `url.Parse` 拒絕控制字元；路徑含反斜線、`%2f`、`%5c` 時拒絕 |
| 路徑 | 不檢查（部落格首頁也通過） | 必須是四種單篇文章格式之一，並驗證部落格 ID 與文章編號 |
| 送出的值 | 手機版改成桌面版再送 | 正規化成 `https://blog.naver.com/{blogId}/{logNo}` |

兩邊在主機層級的規則一致，差別在 Web 對大小寫較嚴、Go 另外檢查路徑。依 issue 的說明，主機層級不一致的地方以 Go 為準。

既有決策：`reject-malformed-request-body` 與 `unify-packaging-rules` 的 Non-Goals 都把「檢查 `blog_url` 的網域」留給 #93，這次接手，沒有推翻任何決策。請求內容的嚴格解析（`reject-malformed-request-body` 的決策「以嚴格模式解析請求內容」）仍然先於這次的檢查。

## Goals / Non-Goals

**Goals:**

- 提交時在後端擋下不是 Naver 部落格網址的 `blog_url`，回 HTTP 400，不建立任務、不派送 worker、不寫任何 S3 物件。
- 主機層級的規則和 Go 一致，任何 Web 送得出來的網址都照常受理。
- 擷取 worker 不論事件從哪裡來，交給瀏覽器開啟的起始網址都是 Naver 部落格網址。

**Non-Goals:**

- 不檢查路徑是不是單篇文章（見決策「只檢查主機層級，不檢查單篇文章格式」）。
- 不處理 Go 端的 #130（重新導向後的文章識別、`api` stage、重複的 `blog_url`、405 的 `Allow`）。
- 不改 AI 解析的提交入口（Go，已經有 `NormalizeBlogURL`）。
- 不改 Web。
- 不為被拒絕的提交另外印紀錄或計數；擋下的請求只回 400。
- 不限制瀏覽器開啟起始網址之後的導覽：HTTP 重新導向、meta refresh 與頁面的 JS 導覽仍可能前往其他主機。限制實際導覽目的地要在瀏覽器攔截請求，另由 #142 處理（PR #141 的審查指出）。
- 不改 IAM、模板或參數檔。

## Decisions

### 只檢查主機層級，不檢查單篇文章格式

**待擁有者確認的預設。** 檢查 scheme、帳號密碼、連接埠、主機與長度，不檢查路徑、查詢參數與片段。

- **理由**：
  - issue #93 的範圍就是網域檢查；要擋下「把任意網站的網址交給瀏覽器開啟」，只需要確定起始網址的主機。之後的導覽不在這次範圍（見 Non-Goals 與 #142）。
  - Web 的 `isValid` 不檢查路徑，部落格首頁（例如 `https://blog.naver.com/user`）目前可以送出並建立任務。改成要求單篇文章會讓 Web 使用者原本送得出去的請求變成 400，這是另一個行為變更。
- **替代方案**：
  - 照搬 Go 的 `NormalizeBlogURL`，連路徑格式一起檢查：不採用。理由同上；如果擁有者希望 Python 也只收單篇文章，另開 change，Web 的 `isValid` 也要一起改，兩邊的錯誤訊息才對得上。
  - 照搬 Web 的正規表示式：不採用。它分大小寫，和 Go 不一致，也沒有處理 Python 解析器和 Chromium 的差異（見下一個決策）。

### 以 urlsplit 解析前先擋控制字元與反斜線

用標準函式庫的 `urllib.parse.urlsplit` 取出 scheme、`hostname`、`username`、`port`，但先拒絕控制字元（U+0000–U+001F、U+007F）與反斜線。

- **理由**（2026-12-13 以本機 Python 實測 `urlsplit`）：
  - `urlsplit` 會默默刪掉網址裡的 tab 與換行，`https://bl\tog.naver.com/x` 解析出的主機是 `blog.naver.com`；Go 的 `url.Parse` 遇到控制字元直接報錯。
  - `urlsplit("https://evil.example\\@blog.naver.com/")` 解析出的主機是 `blog.naver.com`（`evil.example\` 被當成帳號），但 Chromium 把反斜線當成路徑分隔，實際開啟的是 `evil.example`。拒絕帳號密碼就擋下這個例子，再拒絕所有反斜線，和 Go「路徑不得含反斜線」一致，也不必逐一分析其他寫法。
  - `port` 遇到不是數字的連接埠會拋 `ValueError`，`[` 開頭卻沒有對應 `]` 的主機會讓 `urlsplit` 本身拋 `ValueError`；兩者都當成不合格。`blog.naver.com:` 的 `port` 是 `None`，和 Go 一樣視為沒有連接埠。
- **替代方案**：自己寫正規表示式：不採用。要自己重做主機、帳號與連接埠的切分，更容易和 Chromium 的解析不一致。

### 網址檢查放在獨立的純函式模組 blog_url.py

新增 `apps/backend/src/blog_url.py`，提供一個函式：收任何值，合格時回傳去掉前後空白的網址，不合格時回傳 `None`，任何輸入都不拋錯。另外提供不合格時的固定訊息常數，提交入口與 worker 共用同一句。

- **理由**：
  - 提交入口（`routes/photos.py`）與擷取 worker（`extraction/naver.py`）都要用，放在任何一邊都會讓另一邊匯入不相干的模組；和 `helper.py`、`data_models.py` 一樣放在 `src/` 第一層，只用標準函式庫，不碰 `boto3` 與 Playwright，符合 `tests/test_architecture_boundaries.py` 的依賴規則。
  - 純函式可以直接用表格測試，不必經過 Lambda 替身。
- **替代方案**：放進 `jobs/service.py` 的 `create`：不採用。網址格式是請求的欄位驗證，依 `apps/backend/CLAUDE.md`，欄位驗證屬於 `routes/`；而且 worker 檢查的是事件的值，不是任務規則。之後拆出任務服務（#66）時，再決定要不要讓任務服務的 create 也呼叫這個函式。

### 缺少與不合格分成兩種訊息

`blog_url` 缺少、是 `null` 或空字串時，照舊回「缺少 blog_url 參數」；其他不合格的值（包括不是字串、只有空白）回新的固定訊息「blog_url 必須是 Naver 部落格的 HTTPS 網址（blog.naver.com 或 m.blog.naver.com）。」。訊息不帶回使用者送來的任何文字。

- **理由**：保留既有測試與 spec 對「缺少」的約定；`0`、`false`、`[]` 這類值以前被 `if not blog_url` 當成缺少，現在改回「不合格」的訊息，兩者都是 400、都不寫入，只有訊息不同，語意比較準。
- **替代方案**：沿用 Go 的「請貼上單篇 Naver 部落格文章的網址。」：不採用，因為 Python 不要求單篇文章（見第一個決策），這句話會和實際規則不符。

### 存入與派送去掉前後空白的網址

通過檢查時，任務文件與 worker 事件的 `blog_url` 都是去掉前後空白後的值；其他部分原樣保留，不做大小寫或手機版的正規化（worker 原本就會把手機版換成桌面版）。

- **理由**：和 Go 的 `TrimSpace`、Web 送出前的 `trim()` 方向一致（三者去掉的字元範圍不完全相同：Python 的 `str.strip()` 另外會去掉 U+001C–U+001F，Go 會把它們留下再因控制字元拒絕；JS 的 `trim()` 會去掉 U+FEFF。存入與開啟的都是去掉後的值，主機層級不受影響，所以接受這個差異）；既有 spec（`backend-api-routes` 中保留 Unicode 查詢參數的情境）要求其他字元原樣保存，這裡不改。

### worker 開啟瀏覽器前再檢查一次

擷取 worker 在開始前的兩個檢查（任務存在且處理中、還沒過完成期限）之後、清理與啟動瀏覽器之前，用同一個函式檢查事件的 `blog_url`。不合格時不開瀏覽器、把任務標成 `failed`（結果是 `{"error": <固定訊息>}`，和擷取拋例外時的形狀相同）、印一行 `extraction_rejected`，並保存 log。

- **理由**：
  - 真正有風險的動作是「瀏覽器開啟網址」，在這裡擋住，就不必依賴每個入口都記得檢查；之後拆出任務服務（#66）或新增入口時也成立。
  - 部署當下已排入的舊事件：模板沒有設定 `EventInvokeConfig`，Lambda 預設把非同步事件保留最長 6 小時並重試 2 次，部署前提交的不合格網址可能由新版 worker 處理。
  - 標成 `failed` 而不是略過：略過時任務要等 5 分鐘的期限才收斂成「照片擷取逾時」，訊息會誤導；直接標成失敗，查詢立刻看到原因。
  - 檢查放在兩個既有檢查之後：已結束或已過期的任務照舊只印 `extraction_skipped`、不寫任何東西，重試不會蓋掉已結束的任務。
- **替代方案**：只在提交入口檢查：不採用，理由見上。worker 改成只印紀錄、不寫任務：不採用，理由是上面的期限收斂問題。

### Python 版號 minor

在 `apps/backend` 執行 `uv version --bump minor`（`2.1.7` → `2.2.0`，以 apply 當時 `pyproject.toml` 的版號為準），一併更新 `uv.lock`。

- **理由**：直接呼叫 API 的人會收到原本不會有的 400，是對外可見的行為變更；依根目錄 `CLAUDE.md`，行為調整屬於 minor。

## Implementation Contract

**行為**

- `POST /api/photos` 的下載提交：
  - `blog_url` 缺少、`null`、`""` → HTTP 400 `{"error": "缺少 blog_url 參數"}`（不變）。
  - 其他不合格的值 → HTTP 400 `{"error": "blog_url 必須是 Naver 部落格的 HTTPS 網址（blog.naver.com 或 m.blog.naver.com）。"}`；不寫任何 S3 物件，不呼叫 Lambda。
  - 合格 → HTTP 202，任務文件與 `photos` worker 事件的 `blog_url` 是去掉前後空白的值。
- 擷取 worker：任務不存在、不是處理中或已過完成期限時，照舊只印 `extraction_skipped`。否則事件的 `blog_url` 不合格時，不清理、不啟動瀏覽器、不擷取；任務改成 `failed`，`result` 是 `{"error": <同一句固定訊息>}`；印一行 `{"event": "extraction_rejected", "job_id": <job_id>, "reason": "blog_url_not_allowed"}`（`helper.log_event`，不受 `DEBUG_MODE` 影響）；保存 `jobs/{job_id}/{job_id}_logs.json`。

**介面**

- `apps/backend/src/blog_url.py`：
  - 一個函式，收任何值：合格時回傳去掉前後空白的字串，不合格時回傳 `None`，任何輸入都不拋錯（包括含落單代理字元的字串、`None`、清單）。
  - 一個常數：不合格時的固定訊息。
  - 只匯入標準函式庫。函式與常數的名稱由實作決定，docstring 與註解用正體中文，每個識別字各自註解。
- 規則（對去掉前後空白後的值依序檢查，任一不符就不合格）：是字串 → UTF-8 編碼最多 2048 位元組（編碼失敗就不合格）→ 不含 U+0000–U+001F、U+007F 與反斜線 → `urlsplit` 不拋錯 → scheme（`urlsplit` 已轉小寫）是 `https` → `hostname` 不是空的 → `username` 是 `None`（`password` 只會在有 `username` 時出現）→ `port` 不拋錯且是 `None` → `hostname`（已轉小寫）剛好是 `blog.naver.com` 或 `m.blog.naver.com`。
- `routes/photos.py` 的 `_handle_submit`：先判斷缺少，再呼叫檢查函式，最後以檢查回傳的值建立任務與派送。
- `extraction/naver.py` 的 `handle_extraction_worker`：在完成期限檢查之後、外層 `try` 之前檢查；新的紀錄事件名稱與原因各自定義成模組常數，和 `_SKIPPED_EVENT` 等常數放在一起。

**驗收**

- `apps/backend/tests/test_blog_url.py`：spec「Check a blog URL without raising」的範例表，加上提交情境兩張範例表裡的每一個值，直接呼叫檢查函式。
- `apps/backend/tests/test_extraction_flow.py`：經由 `app.lambda_handler`（`backend.request`）跑 spec「Reject a submission whose blog URL is not a Naver blog URL」與「Accept the spellings of a Naver blog URL」的每一列，斷言狀態碼、回應本文、`backend.s3.written_keys()`、`backend.lambda_client.invocations`，以及合格時任務文件與事件的 `blog_url`；跑 worker 的兩個情境，斷言擷取替身沒有被呼叫、任務狀態、`extraction_rejected`／`extraction_skipped` 的行數。
- 每個測試上方加 `# spectra-scenario: backend-photo-extraction / <scenario>`（範例再加 ` / <example>`）。
- devcontainer 內，在 `apps/backend` 執行完整的 unittest、ruff check、ruff format --check 全部通過。

**範圍**

- 範圍內：上述兩個入口、新模組、測試、版號、`apps/backend/README.md` 的 API 說明（`blog_url` 的規則與新的 400）、`apps/backend/CLAUDE.md`（`photos.py`、擷取 worker 與新模組的說明）。
- 範圍外：見 Non-Goals。

## Risks / Trade-offs

- [Web 使用者送出的網址被擋] → Web 的 `isValid` 只放行小寫 `https://blog.naver.com/` 或 `https://m.blog.naver.com/` 開頭、已去掉前後空白的字串，這種字串不會有帳號密碼或連接埠，主機也一定合格；剩下只有路徑含控制字元、反斜線，或超過 2048 位元組會被擋，一般貼上的文章網址不會這樣。這是讀程式推得的結論，沒有另外量測；1.1 的測試包含 Web 會送出的寫法（小寫的桌面版網址）。
- [Python 解析器與 Chromium 的其他差異] → 拒絕帳號密碼、反斜線與控制字元之後，剩下的主機只能是兩個固定字串，Chromium 對這兩個字串的解析結果相同。
- [部署前已排入的不合格事件被標成失敗] → 這是預期行為，使用者查詢時看到固定訊息。
- [回復] → revert 這個 PR 時要再 bump Python 版號才會部署（同版號已有 tag 的規則，見根目錄 `CLAUDE.md`）。
