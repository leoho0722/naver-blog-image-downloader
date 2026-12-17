## 1. 共用案例與三邊的實作（Python minor 2.3.2 → 2.4.0、Go patch 1.0.8 → 1.0.9）

- [x] 1.1 依設計「共用的文章網址規則以 Web 現行規則為準，寫進 photo-jobs」與「共用案例放在 contracts/job/blog_urls.json，只放三種語言都能表達的字串」，新增 `contracts/job/blog_urls.json`，讓三邊有同一份案例可以測試 spec「Photo jobs accept only single Naver blog article URLs」。
  - **內容**：`{"cases": [{"input", "normalized", "note"}]}`。
  - **案例來源**：Web 的 `ARTICLE_URL_CASES` 與 `RULE_BOUNDARY_CASES`，Go `http_test.go` 的網址表，以及 Python `test_blog_url.py` 的字串案例。去掉重複；只保留三種語言都能表達成同一個字串的輸入，不放含落單代理字元的字串。
  - **`normalized`**：接受的案例照 spec 的正規化規則寫出；拒絕的案例為 `null`。
  - **必收的案例**：spec 範例表的每一列都要收。
  - **`contracts/job/README.md`**：
    - 「檔案」與格式說明加上這個檔。
    - 讀取它的測試寫出 Python、Go、Web 三處。
    - 「這個資料夾放 Python 後端與 Go 後端共用」改成也包含 Web。
    - 「變動時會發生什麼」加上 Web CI。
  - **驗證**：
    - 以 `python3 -I -m json.tool` 確認是合法 JSON。
    - 以腳本確認 `input` 不重複、每一筆都有三個欄位。
    - 逐列比對 spec 範例表與 Web 兩個陣列，都已收入。
- [x] 1.2 [after: 1.1] 依設計「Python 的檢查改名 normalize_blog_url 並回傳正規網址」與 spec「Python opens only Naver blog URLs」，把 `apps/backend/src/blog_url.py` 的 `check_blog_url` 改成 `normalize_blog_url(value) -> str | None`，行為如下：
  - 照 `photo-jobs` 的規則切原始字串。
  - 前後空白依 Unicode `White_Space` 去掉。
  - 合格時回正規網址，部落格 ID 以 `urllib.parse.quote(blog_id, safe="")` 編碼。
  - 任何輸入都不拋例外。

  `tests/test_blog_url.py` 改成：
  - 逐筆讀 `contracts/job/blog_urls.json`（路徑常數放在 `tests/flow_wiring.py`，比照 `SHARED_JOB_CASES_PATH`）。
  - 不是字串的輸入（`None`、數字、bytes、清單、`object()`）與落單代理字元，留在這支測試自己的案例表。

  驗證：在 devcontainer 執行 `python -m unittest tests.test_blog_url` 與 `ruff check`、`ruff format --check`，全部通過；spec 範例表「check results」的每一列都有對應的斷言。
- [x] 1.3 [after: 1.2] 依 spec「Python accepts regular extraction jobs asynchronously」「Python opens only Naver blog URLs」「The photo function rejects malformed request bodies」與設計「擷取 worker 開啟正規網址，修正 #140」「拒絕訊息改用 Go 的訊息」，修改照片函式的提交與擷取 worker。
  - **提交**：`routes/photos.py` 的 `_handle_submit` 保存 `normalize_blog_url` 回傳的網址，worker 事件也帶這個網址；不合格回 400 `{"error": "請貼上單篇 Naver 部落格文章的網址。"}`（`BLOG_URL_REJECTED_MESSAGE` 改成這句）。
  - **擷取 worker**：`extraction/naver.py` 對事件的 `blog_url` 呼叫 `normalize_blog_url`，開啟它回傳的網址；不合格時的 `extraction_rejected` 與 `result` 用同一句。
  - **刪除**：`download_images_from_naver_blog` 裡把 `m.blog.naver.com` 換成 `blog.naver.com` 的字串取代。
  - **測試**：
    - `tests/test_extraction_flow.py` 刪除和 `test_blog_url.py` 重複的案例表，改成 spec 兩張範例表（rejected／accepted blog URL values）的列，並斷言保存與派送的是正規網址。
    - `tests/test_extraction_deadline.py` 的網址拒絕案例改用新訊息，並新增 spec 範例「URLs the browser opens」的斷言：以替身記錄瀏覽器開啟的第一個網址。
    - `tests/test_malformed_request_body.py` 的 `test_valid_surrogate_pair_is_accepted_and_restored` 照 `backend-api-routes` 情境「Accept text with a valid surrogate pair」改成斷言保存的是正規網址 `https://blog.naver.com/user/1`（1.2 之後這支測試與 `test_extraction_flow.py` 的四個接受案例因保存值改成正規網址而失敗，屬於這個任務要更新的預期）。
  - **驗證**：
    - 在 devcontainer 執行完整的 `python -m unittest`、`ruff check`、`ruff format --check`，全部通過。
    - `grep -rn "check_blog_url\|m.blog.naver.com\", \"blog.naver.com" apps/backend/src` 沒有結果。
- [x] 1.4 [after: 1.1] 依設計「Go 在解析網址前先套用整串檢查」與 spec「API submits AI photo extraction asynchronously」（情境 Reject the spellings that the Web rejects），讓 `apps/backend-go/http.go` 的 `NormalizeBlogURL` 在 `url.Parse` 之前，對去掉前後空白後的整串套用以下檢查，其餘判斷與輸出不變：
  - 不能有反斜線與控制字元。
  - 每個 `%` 後接兩個十六進位數字。
  - 主機字串完全等於兩個主機之一，所以空的連接埠會被擋。
  - 查詢不能有 `;`。
  - 路徑與每個查詢片段都能解碼成合法的 UTF-8。

  `http_test.go` 新增一個測試，逐筆讀 `contracts/job/blog_urls.json`（讀檔的輔助函式放在 `helpers_test.go`，比照 `loadAIPhotoJobFixtures`），比對 `NormalizeBlogURL` 的回傳值；`normalized` 是 `null` 時要回錯誤。spec 範例表「spellings that Go accepted before the rule was shared」的每一列，另外經 `Submitter.Handle` 確認回 400 `請貼上單篇 Naver 部落格文章的網址。`，而且沒有呼叫任務服務。驗證：在 devcontainer 的 `apps/backend-go` 執行 `gofmt -l .`（沒有輸出）、`go vet ./...`、`go test -race -count=1 ./...`，全部通過。
- [x] 1.5 [after: 1.1] 依設計「Web 只改測試與 CI，不升版」與 spec「Naver URL validator ported from mobile」（情境 Check the validator against the shared cases），修改 Web 的測試與 CI，Web 的程式不動。
  - **測試**：`apps/web/src/__tests__/lib/services/url-validator.test.ts` 讀 `contracts/job/blog_urls.json`，以 `it.each` 斷言 `isValid(input) === (normalized !== null)`；`ARTICLE_URL_CASES`、`RULE_BOUNDARY_CASES` 裡已收進共用檔的案例刪除，只留 Web 特有的「不拋例外」清單與 `normalize` 的測試。
  - **Web CI**：`.github/workflows/web-ci.yml` 的 push 與 pull_request 路徑加上 `contracts/job/**`。
  - **合約測試不改**：`infra/contract/workflows/release_lines_test.go` 規則 8 的反例「Web 的樣本路徑觸發 Backend 的 CI」用 `contracts/job/sample.json`，Web CI 監聽 `contracts/job/**` 之後，Backend CI 仍監聽它，反例照樣成立；改成只屬於 Web 的路徑反而不會觸發 Backend CI，反例會失敗（2026-12-17 實測：Web CI 加上 `contracts/job/**` 後 `infra/contract` 的測試不改即通過）。
  - **文件**：`apps/web/CLAUDE.md` 的 Web CI 觸發說明。
  - **驗證**：
    - 在 devcontainer 的 `apps/web` 執行 Web CI 的三個檢查：`pnpm exec tsc -b`、`pnpm test`、`pnpm format:check`（Web 沒有 `lint` 指令）。
    - 在 `infra/contract` 執行 `gofmt -l .`、`go vet ./...`、`go test -count=1 ./...`。
    - 全部通過；`git diff --stat apps/web/src` 只有測試檔。

  驗證紀錄（2026-12-17）：
  - devcontainer 的共用 `node_modules` 是 macOS 版，LeoKit 需要讀取 GitHub Packages 的 token，所以在容器內另外複製一份 Web、拿掉 LeoKit 後安裝，跑這支測試能跑的部分：`vitest run src/__tests__/lib/services/url-validator.test.ts` 362 個通過；只含這支測試檔與 `setup.ts` 的 `tsc --noEmit` 通過；`prettier --check` 通過。
  - `infra/contract` 的 `gofmt -l .`、`go vet ./...`、`go test -count=1 ./...` 通過；`git diff --stat apps/web/src` 只有 `url-validator.test.ts`。
  - Web 完整的 `pnpm exec tsc -b`、`pnpm test`、`pnpm format:check` 由 PR 上的 Web CI（以 `github.token` 安裝 LeoKit）執行，結果記在任務 2.2。
- [x] 1.6 [after: 1.3, 1.4, 1.5] 依設計「Python minor、Go patch，同一個 PR 先演練再上線」，更新版號與說明文件，讓讀者知道網址規則已共用、在哪裡改。
  - **版號**：
    - 在 `apps/backend` 執行 `uv version --bump minor`，`pyproject.toml` 與 `uv.lock` 都是 2.4.0。
    - `apps/backend-go/VERSION` 改成 1.0.9。
  - **Python 文件**：
    - `apps/backend/CLAUDE.md` 改寫網址檢查一段：`normalize_blog_url`、共用案例、worker 開正規網址；其他提到 `check_blog_url` 的地方（`routes/photos.py` 的說明、擷取 worker 的流程、`tests/test_blog_url.py`、`tests/test_extraction_flow.py` 的說明）一併改成新名稱與正規網址。
    - `apps/backend/CLAUDE.md`、`apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md` 與 `apps/backend/docs/README_en-US.md` 的拒絕訊息與網址規則改成新的（英文版的規則說明用英文，訊息本身照原文）。
  - **Go 文件**：`apps/backend-go/README.md` 與 `apps/backend-go/CLAUDE.md` 的網址規則段，寫出共用案例與收緊的寫法。
  - **CI 文件**：`infra/README.md` 的 Web CI 觸發條件（CI 一覽表的 Web CI 列、「只改 `contracts/job/` 的 PR」段落、Web CD 的「接線錯誤」說明）加上 `contracts/job/**`，並寫出 `blog_urls.json` 也由 Web 的測試讀取；改 `contracts/job/` 的 PR 合併後，Web CI 也會執行，Web CD 因版號已有 tag 而略過。
  - **驗證**：
    - 在 devcontainer 執行 `uv sync --locked` 與 `python -m unittest tests.test_build_config_versions`，都通過。
    - 內容審閱：文件提到的函式名稱、訊息與檔名，和 1.2–1.5 完成後的程式一致；`grep -rn "check_blog_url\|blog_url 必須是 Naver" apps infra --include='*.md'` 沒有結果。

## 2. 演練與上線

- [ ] 2.1 [after: 1.6] 經擁有者同意後，在測試環境演練，做法見設計「Python minor、Go patch，同一個 PR 先演練再上線」。
  - **部署**：以 Deploy Test 部署分支，執行 `gh workflow disable deploy-test.yml`。
  - **一般任務**：對測試 API 的 `POST /api/photos` 送出 spec 範例表的代表網址：
    - 接受的：手機版、大寫的手機版主機、PostView、前後空白。
    - 拒絕的：部落格首頁、空的連接埠、`%FF`。
  - **AI 任務**：對 `POST /api/photos/agent` 送出 Go 新拒絕的三種寫法，以及一篇手機版網址。
  - **Web**：用 Claude in Chrome 操作本機 Web 開發伺服器（指向測試 API），以手機版網址走一次一般任務與 AI 解析、相簿、全部下載（ZIP 只存到 scratchpad）。
  - **紀錄**：比照 `02-switch-go-to-job-service` 任務 1.8 的 14 項清單（不含閒置測試與 GIF），寫在本任務下方；帳號 ID、API ID、ARN、預先簽名網址一律遮蔽。
  - **驗證**：
    - 接受的網址回 202，保存的 `blog_url` 是正規網址，擷取 worker 開的是桌面版並完成。
    - 拒絕的網址回 400「請貼上單篇 Naver 部落格文章的網址。」，沒有任務文件。
    - Go 的 `job_service_call` 沒有失敗分類。
    - 照片函式沒有非預期的 `extraction_rejected`。
- [ ] 2.2 [after: 2.1] 開 PR，本文寫 `Closes #140` 與 `Refs #69`，依 `/code-review high` 的結果修正後合併，確認正式部署。
  - **部署確認**：
    - Backend CD 建立 `backend-v2.4.0`，Backend Go CD 建立 `backend-go-v1.0.9`。
    - 執行 `gh workflow enable deploy-test.yml` 後，以 Deploy Test 部署 `main`。
  - **正式確認**：
    - 以 `naver-readonly` 在正式 API 各送一篇手機版網址：一般任務一篇、AI 一篇。
    - 兩個任務都 `completed`，保存的 `blog_url` 是 `https://blog.naver.com/{blogId}/{logNo}`。
    - 部署後到確認時，照片函式與 Go 沒有新的錯誤。
    - 任務服務沿用三個訊號：`job_result_ignored`、`job_result_failed`，以及 `Throttles`、`Errors`、`AsyncEventsDropped`。
  - **驗證**：上述紀錄寫在本任務下方。

## 3. 進度記錄

- [ ] 3.1 [after: 2.2] 依 roadmap 進度記在 issue 樹的做法，更新 issue。
  - **#140**：確認已由 PR 關閉。
  - **#69**：在本文的範圍勾選「規則與案例放在 `contracts/job`」中屬於網址的部分。
  - **#69 留言**：寫出 01 已完成，並列出：
    - 共用案例的位置。
    - 三邊的函式：`normalize_blog_url`、`NormalizeBlogURL`、`isValid`。
    - 下一步是 `02-accept-regular-jobs-in-job-service`。
  - **驗證**：以 `gh issue view 69 --comments` 與 `gh issue view 140` 確認內容與狀態。
