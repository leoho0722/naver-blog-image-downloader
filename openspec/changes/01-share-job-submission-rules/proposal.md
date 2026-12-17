## Why

路由切換 C（#69）要讓兩種任務共用同一套提交規則，第一步是文章網址。現在三個地方各有一份規則，而且判斷不一致：

- Python 的一般任務只檢查主機，部落格首頁、空的連接埠、壞掉的 `%` 都會建立任務，保存的網址也沒有正規化。
- Go 的 AI 任務檢查單篇文章，但比 Web 寬鬆：查詢裡的 `;`、`%FF`、查詢或片段裡的反斜線、片段裡的控制字元都接受。
- Web 1.9.0 最嚴格，只送單篇文章的網址。

此外，手機版網址在擷取時才換成桌面版。換的方式是分大小寫的字串取代（#140），所以大寫的手機版主機不會被轉換。

C 之後一般任務會改由任務服務建立。在那之前先把規則與案例寫成共用契約，讓三邊對同一份案例測試，後面的 change 才能直接沿用。

## What Changes

- **新增共用案例** `contracts/job/blog_urls.json`：每個案例是一個網址字串，以及它正規化後的結果（不合格時是 `null`）。案例來源是 Web 的 `ARTICLE_URL_CASES` 與 `RULE_BOUNDARY_CASES`，再加上 Go 與 Python 現有測試裡能用 JSON 表達的案例。
- **新增 capability `photo-jobs`**：第一個需求是兩種任務只接受指向單篇 Naver 部落格文章的網址。
  - 規則以 Web 目前的規則為準。
  - 合格的網址一律正規化成 `https://blog.naver.com/{blogId}/{logNo}`。
- **BREAKING（對直接呼叫 API 的人）**：Python 的一般任務提交改用單篇文章規則。
  - 部落格首頁等非文章網址改回 400，訊息改成和 Go 相同的「請貼上單篇 Naver 部落格文章的網址。」。
  - 任務保存正規化後的網址。
  - Web 1.9.0 本來就只送單篇文章，所以不受影響。
- **Python 的網址檢查改名**：`blog_url.check_blog_url` 改成 `blog_url.normalize_blog_url`，名稱與 Go 的 `NormalizeBlogURL` 一致，回傳正規網址或 `None`。
- **擷取 worker 開啟正規網址**：刪除 `download_images_from_naver_blog` 把 `m.blog.naver.com` 換成 `blog.naver.com` 的字串取代，修正 #140。
- **Go 的 `NormalizeBlogURL` 收緊**：Web 會拒絕的寫法，Go 也要拒絕。包括空的連接埠、查詢裡的 `;` 或壞掉的 `%`、解碼後不是 UTF-8 的查詢、查詢或片段裡的反斜線、片段裡的控制字元，以及非 ASCII 部落格 ID 後面接 `%2F`。
- **三邊的測試都讀共用案例**：
  - Python 是 `tests/test_blog_url.py`。
  - Go 是 `http_test.go`。
  - Web 是 `url-validator.test.ts`。
  - Web CI 改成也監聽 `contracts/job/**`。
- **版號**：
  - Python minor（2.3.2 → 2.4.0），一般任務接受的網址改變，屬於可見的行為變更。
  - Go patch（1.0.8 → 1.0.9），修正驗證缺口。
  - Web 的程式不變，不升版。

## Capabilities

### New Capabilities

- `photo-jobs`：AI 任務與一般任務共用的規則。這個 change 先寫入文章網址的規則、正規化的結果，以及共用案例；後面的 change 再加入建立、期限、認領與查詢的規則。

### Modified Capabilities

- `backend-photo-extraction`：
  - 「Python accepts regular extraction jobs asynchronously」改用單篇文章規則、保存正規網址，並更換拒絕訊息。
  - 「Python opens only Naver blog URLs」改成 worker 以同一個規則檢查，並開啟正規網址。
- `backend-ai-photo-parser`：「API submits AI photo extraction asynchronously」改成依 `photo-jobs` 的規則檢查與正規化，Web 會拒絕的寫法也拒絕。
- `web-app-foundation`：「Naver URL validator ported from mobile」改成與 `photo-jobs` 的規則相同，並對共用案例測試；不再寫「比 Go 嚴格」。
- `backend-api-routes`：「The photo function rejects malformed request bodies」的情境「Accept text with a valid surrogate pair」，保存的 `blog_url` 改成正規網址（實作 1.2 時發現原本寫的是帶查詢的原網址）。

## Impact

- 共用契約：`contracts/job/blog_urls.json`（新增）、`contracts/job/README.md`。
- Python：
  - 程式：`apps/backend/src/blog_url.py`、`apps/backend/src/routes/photos.py`、`apps/backend/src/extraction/naver.py`。
  - 測試：`apps/backend/tests/test_blog_url.py`、`apps/backend/tests/test_extraction_flow.py`、`apps/backend/tests/test_extraction_deadline.py`、`apps/backend/tests/flow_wiring.py`、`apps/backend/tests/test_malformed_request_body.py`。
  - 版號：`apps/backend/pyproject.toml`、`apps/backend/uv.lock`。
  - 文件：`apps/backend/CLAUDE.md`、`apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md`。
- Go：
  - 程式與測試：`apps/backend-go/http.go`、`apps/backend-go/http_test.go`、`apps/backend-go/helpers_test.go`。
  - 版號：`apps/backend-go/VERSION`。
  - 文件：`apps/backend-go/README.md`、`apps/backend-go/CLAUDE.md`。
- Web：`apps/web/src/__tests__/lib/services/url-validator.test.ts`、`apps/web/CLAUDE.md`。
- CI：`.github/workflows/web-ci.yml`；說明在 `infra/README.md`。
- 部署：Backend CD 與 Backend Go CD 各部署一次，不改模板。Web 不部署。
- 關閉 #140。
