## 1. 網址檢查模組

- [x] 1.1 新增 `apps/backend/src/blog_url.py`，實作「Python opens only Naver blog URLs」的共用檢查：一個收任何值、合格時回傳去掉前後空白的字串、不合格時回傳 `None`、任何輸入都不拋錯的函式，以及不合格時的固定訊息常數（決策「網址檢查放在獨立的純函式模組 blog_url.py」）。依決策「以 urlsplit 解析前先擋控制字元與反斜線」與「只檢查主機層級，不檢查單篇文章格式」，照 design「Implementation Contract」列出的順序檢查，不看路徑、查詢參數與片段。新增 `apps/backend/tests/test_blog_url.py`，以表格測試 spec 範例「check results」的每一列，並直接呼叫函式跑 spec 範例「rejected blog URL values」與「accepted blog URL values」的每個值；驗證：在 devcontainer 的 `apps/backend` 執行 `PYTHONPATH=src uv run --no-sync python -m unittest tests.test_blog_url tests.test_architecture_boundaries` 通過（新模組只匯入標準函式庫）。

## 2. 提交入口

- [x] 2.1 [after: 1.1] `apps/backend/src/routes/photos.py` 的 `_handle_submit` 改成符合修改後的「Python accepts regular extraction jobs asynchronously」：`blog_url` 缺少、`null` 或 `""` 照舊回「缺少 blog_url 參數」；其他不合格的值回 HTTP 400 與固定訊息，不建立任務、不派送 worker（決策「缺少與不合格分成兩種訊息」）；合格時以去掉前後空白的值建立任務並派送（決策「存入與派送去掉前後空白的網址」）。在 `apps/backend/tests/test_extraction_flow.py` 經由 `app.lambda_handler`（`backend.request`）新增 spec 情境「Reject a submission whose blog URL is not a Naver blog URL」與「Accept the spellings of a Naver blog URL」的表格測試，斷言狀態碼、回應本文、`backend.s3.written_keys()`、`backend.lambda_client.invocations`，以及合格時任務文件與 worker 事件的 `blog_url`；驗證：在 devcontainer 執行 `tests.test_extraction_flow`、`tests.test_malformed_request_body`、`tests.test_routes` 通過。

## 3. 擷取 worker

- [x] 3.1 [after: 1.1] `apps/backend/src/extraction/naver.py` 的 `handle_extraction_worker` 依「Python opens only Naver blog URLs」與決策「worker 開啟瀏覽器前再檢查一次」：在任務與完成期限兩個既有檢查之後、清理與啟動瀏覽器之前檢查事件的 `blog_url`；不合格時不擷取，任務改成 `failed`、結果是 `{"error": <固定訊息>}`，以 `helper.log_event` 印一行 `extraction_rejected`（原因 `blog_url_not_allowed`，事件名稱與原因各自定義成模組常數），並保存擷取 log。在 `apps/backend/tests/test_extraction_deadline.py` 新增 spec 情境「Refuse a worker event whose blog URL is not a Naver blog URL」與「Skip a settled job before checking its blog URL」的測試，斷言擷取替身沒有被呼叫、任務狀態與結果、log 物件是否存在，以及 `extraction_rejected`／`extraction_skipped` 的行數；驗證：在 devcontainer 執行 `tests.test_extraction_deadline`、`tests.test_extraction_flow`、`tests.test_browser_cleanup` 通過。

## 4. 版號、文件與完整檢查

- [x] 4.1 依決策「Python 版號 minor」，在 `apps/backend` 執行 `uv version --bump minor`，`pyproject.toml` 與 `uv.lock` 的專案版號一起從 apply 當時的版號升一個 minor（目前是 `2.1.7` → `2.2.0`）；驗證：在 devcontainer 執行 `tests.test_build_config_versions` 通過，且 `uv sync --locked` 成功。
- [x] 4.2 [after: 2.1, 3.1] 更新 `apps/backend/README.md` 的 API 說明（`blog_url` 的規則、缺少與不合格的兩種 400 訊息、存入時去掉前後空白）與 `apps/backend/CLAUDE.md`（`routes/photos.py`、擷取 worker 的開始前檢查加上網址檢查與 `extraction_rejected`、新模組 `blog_url.py` 的說明）；驗證：內容審查，文件寫的訊息文字、事件名稱與原因和程式的常數逐字相同。
- [x] 4.3 [after: 4.1, 4.2] 完整檢查：在 devcontainer 的 `apps/backend` 執行 `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests`、`uv run --no-sync ruff check .`、`uv run --no-sync ruff format --check .`，並在主目錄執行 `spectra validate validate-extraction-blog-url`；驗證：四個指令都成功，記下 unittest 的測試數。
  - 4.3 紀錄（2026-12-13，devcontainer `boring_dijkstra`）：unittest 353 個測試全部通過；`ruff check` 沒有問題；`ruff format --check` 58 個檔案都已格式化；`spectra validate validate-extraction-blog-url` 通過。

## 5. 部署後確認

- [x] 5.1 [after: 4.3] 合併後確認 Backend CD 部署並發布 `backend-v2.2.0`，再對正式 API 的 `POST /api/photos` 送 `{"action": "download", "blog_url": "https://example.com/"}` 與一個合格的文章網址；驗證：前者回 HTTP 400 與固定訊息、後者回 HTTP 202，CD run 編號與兩個回應的狀態碼記在這個任務底下（不寫出 API ID）。

  > 5.1 正式環境確認（2026-12-13）：
  > - PR #141 以 squash 合併為 `622b9dc`。Backend CD run 49117257678 成功，發布 `backend-v2.2.0`（Release「Backend v2.2.0」，2026-12-13T13:52:16Z）。
  > - 正式 API（stage `default`）的 `POST /api/photos`：
  >   - `{"action": "download", "blog_url": "https://example.com/"}` 回 HTTP 400，內容是 `{"error": "blog_url 必須是 Naver 部落格的 HTTPS 網址（blog.naver.com 或 m.blog.naver.com）。"}`。
  >   - 合格文章 `https://blog.naver.com/b_melda/224502579003` 回 HTTP 202 與 `status: "processing"`，約 13 秒後查詢狀態為 `completed`，111 張圖片。
  > - 另一篇合格文章 `https://blog.naver.com/14bogang/224508317507` 也回 HTTP 202，但約 300 秒後任務變成 `failed`。這篇就是 #125 在測試環境量測時三次記憶體不足的文章，屬於既有問題，和這次的網址檢查無關。
