## Problem

一般擷取的提交（`POST /api/photos`，沒有 `action` 或 `action: "download"`）在後端只檢查 `blog_url` 有沒有值，沒有檢查它是不是 Naver 部落格的網址（issue #93）。

- 直接呼叫 API（不經過 Web）時，可以送任何網址，例如 `{"blog_url": "https://example.com/"}`。後端照樣建立任務、回 HTTP 202，擷取 worker 再用 Playwright（Chromium）開啟這個網址，並把頁面上符合選擇器的圖片網址存成任務結果。
- `blog_url` 不是字串時（例如數字或陣列）也會被寫進任務文件。
- 打包從 #64 起只下載核准圖片主機的 HTTPS 網址，所以任意網址的圖片不會由 Lambda 下載；但「Lambda 裡的瀏覽器開啟任意網址」這一段仍然存在。

重現：對 `/api/photos` 送 `{"blog_url": "https://example.com/"}`，回 HTTP 202，並派送一個擷取 worker。

## Root Cause

網址規則只寫在其他兩個入口，Python 的提交入口沒有：

- Web 前端：`apps/web/src/lib/services/url-validator.ts` 的 `isValid` 只放行 `https://blog.naver.com/` 或 `https://m.blog.naver.com/` 開頭的網址，但它只保護經過 Web 的請求。
- Go 的 AI 解析：`apps/backend-go/http.go` 的 `NormalizeBlogURL` 在提交時檢查 HTTPS、主機、帳號密碼與連接埠。
- Python：`apps/backend/src/routes/photos.py` 的 `_handle_submit` 只做 `if not blog_url`，之後直接 `job_service.create(blog_url)` 並派送 worker；`apps/backend/src/extraction/naver.py` 的 `handle_extraction_worker` 也不檢查事件裡的 `blog_url` 就交給 Playwright。

## Proposed Solution

在 Python 補上和 Go 相同的主機層級網址檢查，從根源擋掉非 Naver 網址：

- 新增一個不依賴 AWS 與 Playwright 的網址檢查模組，規則對齊 Go 的 `NormalizeBlogURL` 前半段（去掉前後空白後：字串、UTF-8 最多 2048 位元組、沒有控制字元與反斜線、scheme 是 `https`（不分大小寫）、沒有帳號密碼與連接埠號碼、主機轉小寫後剛好是 `blog.naver.com` 或 `m.blog.naver.com`）。
- 提交入口：`blog_url` 缺少或是空值時照舊回「缺少 blog_url 參數」；有值但不通過檢查時回 HTTP 400 與固定訊息，不建立任務、不派送 worker、不寫任何 S3 物件。通過時存入與派送去掉前後空白的網址。
- 擷取 worker：開啟瀏覽器之前用同一個檢查再看一次事件的 `blog_url`，不通過就不開瀏覽器，把任務標成 `failed`。這擋住部署前已排入的舊事件，也讓「交給瀏覽器開啟的起始網址只能是 Naver 部落格網址」不依賴入口。起始網址之後的重新導向與導覽不在這次範圍，由 #142 處理。
- spec `backend-photo-extraction`：修改提交需求，補上網址檢查；新增 worker 只開啟 Naver 部落格網址的需求。
- Python 版號 minor（`2.1.7` → `2.2.0`）：直接呼叫 API 的人會收到原本不會有的 400。

## Success Criteria

- `apps/backend/tests/test_extraction_flow.py` 經由 `app.lambda_handler` 送出 spec 範例表裡的每個不合格網址，都回 HTTP 400 與固定訊息，`backend.s3.written_keys()` 是空的、`backend.lambda_client.invocations` 是空的。
- 同一組測試送出合格的寫法（大寫 scheme 與主機、手機版主機、前後有空白），回 HTTP 202，任務文件與 worker 事件裡的 `blog_url` 是去掉前後空白的值。
- `apps/backend/tests/test_extraction_deadline.py`：擷取 worker 收到不合格網址的事件時，擷取替身沒有被呼叫，任務變成 `failed`，結果帶固定訊息，標準輸出剛好一行 `extraction_rejected`。
- 既有的測試全部通過：在 `apps/backend` 執行 PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests、uv run --no-sync ruff check . 與 uv run --no-sync ruff format --check .（在 devcontainer 執行）。
- `spectra validate validate-extraction-blog-url` 通過。

## Impact

- Affected specs: backend-photo-extraction
- Affected code:
  - Modified:
    - apps/backend/src/routes/photos.py
    - apps/backend/src/extraction/naver.py
    - apps/backend/tests/test_extraction_flow.py
    - apps/backend/tests/test_extraction_deadline.py
    - apps/backend/pyproject.toml
    - apps/backend/uv.lock
    - apps/backend/README.md
    - apps/backend/CLAUDE.md
    - apps/backend/docs/README_zh-TW.md
    - apps/backend/docs/README_en-US.md
  - New:
    - apps/backend/src/blog_url.py
    - apps/backend/tests/test_blog_url.py
  - Removed: (none)
