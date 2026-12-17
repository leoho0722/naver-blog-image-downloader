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

- [x] 2.1 [after: 1.6] 經擁有者同意後，在測試環境演練，做法見設計「Python minor、Go patch，同一個 PR 先演練再上線」。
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
  - 演練紀錄（2026-12-17，時間皆為 UTC；帳號 ID 以 `<ACCOUNT>`、API 主機以 `<api>` 遮蔽，預先簽名網址不記錄）：
    - 部署：Deploy Test run 50045285783（ref `feat/share-job-submission-rules` @`d117a0d`）成功，建置映像 11:45:45–11:48:08、部署 11:48:17–11:53:03（映像 tag `d117a0de8282-50045285783-1`）；之後執行 `gh workflow disable deploy-test.yml`（狀態 `disabled_manually`）。
    - 一般任務（`POST /api/photos`，11:53:30–11:54:12）：接受的四種寫法都回 202 並 `completed`，保存的 `blog_url` 都是正規網址，擷取 log 的「正在訪問」都是桌面版：手機版 `https://m.blog.naver.com/danharutravel/224192039897` → `https://blog.naver.com/danharutravel/224192039897`（14 張）；大寫的手機版主機 `HTTPS://M.BLOG.NAVER.COM/edament/224238392216` → `https://blog.naver.com/edament/224238392216`（23 張）；PostView `https://blog.naver.com/PostView.naver?blogId=agrippa0603&logNo=224502345639` → `https://blog.naver.com/agrippa0603/224502345639`（4 張）；前後空白與換行 → `https://blog.naver.com/danharutravel/224192039897`（14 張）。拒絕的三種寫法（部落格首頁、空的連接埠、`?x=%FF`）都回 400 `{"error": "請貼上單篇 Naver 部落格文章的網址。"}`。
    - AI 任務（`POST /api/photos/agent`）：Go 新拒絕的三種寫法（空的連接埠、`?a=1;b=2`、`?x=%FF`）都回 400 同一句訊息；手機版網址回 202 → `completed`（8 張），保存的 `blog_url` 是 `https://blog.naver.com/danharutravel/224192039897`、`parser` 是 `ai`。
    - 沒有任務文件：演練期間 `jobs/` 底下新增的任務文件剛好 8 個（API 5 個、Web 3 個），全部是被接受的請求；7 個被拒絕的請求沒有建立任務。擷取 log 5 個（一般任務 4 個、Web 一般任務 1 個）。
    - 讀取身分：Python 三支函式的日誌與任務文件以 `naver-test-deployer` 唯讀查詢（Logs Insights、`s3api get-object`／`list-objects-v2`；當時 `naver-readonly` 的 SSO 尚未授權）；它不能讀 Go 的日誌群組與 CloudWatch 指標，這兩項在 SSO 授權後以 `naver-readonly` 查詢。
    - (1) 任務服務的耗時：11:53–11:58 共 34 次呼叫，Duration 平均 67.8 ms、p95 175.4 ms、最大 195.0 ms，Max Memory Used 81 MB；冷啟動 2 次，Init Duration 1,900.15 ms（11:53:37，部署後第一次）、583.74 ms（11:57:04）。Go 的 `job_service_call`（3 個 AI 任務）：`create` ok 3 筆（平均 164 ms，129–186 ms）、`confirm_dispatch` ok 3 筆（平均 110 ms，81–124 ms）、`claim` ok 3 筆（平均 177 ms，100–225 ms）、`complete` queued 3 筆（平均 35 ms，23–42 ms）。
    - (2) Go 的耗時（REPORT）：提交入口冷啟動 Init Duration 1,370.83 ms（第一個請求是被拒絕的網址，Duration 2.14 ms）；拒絕的 400 Duration 1.25–2.14 ms；接受的提交 271–346 ms；worker Duration 3,299 ms（8 張）、2,330 ms（Web，Init Duration 195.5 ms）、1,989 ms（chrome-devtools）；Max Memory Used 39–43 MB。
    - (3) 提交的整體耗時（curl）：一般任務冷啟動 4.24 s（照片函式 Init Duration 3,557.44 ms、Duration 235.94 ms），熱呼叫 0.24–0.29 s，拒絕的 400 0.13–0.15 s；AI 的第一個請求（拒絕）1.74 s，之後的拒絕 0.14 s，接受 0.41 s。提交到 `completed`：一般任務 9.0 s（冷）、6.7–6.8 s（熱），AI 3.5 s。
    - (4) 打包的耗時：Web 一般任務（23 張）`POST /api/packages` 1,840 ms（打包服務冷啟動，Init Duration 990.83 ms），約 8.9 s 後 `completed`，ZIP 23 檔、82,847,249 B，打包 worker Duration 6,250 ms、338 MB；Web AI 任務（4 張）`POST` 522 ms、約 3.6 s 後 `completed`，ZIP 4 檔、13,187,060 B，worker Duration 1,261 ms。
    - (5) Go 的錯誤日誌：沒有 `ERROR`、`panic`、`Task timed out`、`AccessDenied`，也沒有 `WARN`；`job_service_call` 沒有任何一筆帶 `error_code`；`submit_rejected` 3 筆（`reason` 為 `invalid_request`，就是新拒絕的三種寫法）；`model_call` success 3 筆、`job_summary` 3 筆。任務服務這一側沒有 `job_result_ignored`、`job_result_failed`。
    - (6) 任務服務的錯誤日誌：錯誤 0、應用程式紀錄 0（`job_result_ignored`、`job_result_failed` 都是 0），觀察被丟掉的付費結果的兩個查詢都是 0 筆；`Invocations` 34（與 REPORT 筆數相同），`Errors`、`Throttles`、`AsyncEventsDropped` 都是 0（`naver-readonly`）。
    - (7) 打包服務的錯誤日誌：錯誤、`image_host_blocked`、`package_log_not_saved` 都是 0。
    - (8) 照片函式的錯誤日誌：Init Duration 3,557.44 ms；5 個擷取 worker Duration 8,055（冷）、4,498、4,223、6,052、4,350 ms，Max Memory Used 最高 859 MB；三個 400 各約 1.2–1.5 ms；錯誤、`extraction_skipped`、`extraction_rejected`、`worker_event_ignored` 都是 0（`extraction_resources` 10 筆，5 個 worker 各 start／end）。
    - (9) Web 的實際操作：本機預覽容器 `naver-web-test-preview`（Web 1.9.0，埠 4173，指向測試 API；本 change 沒有改 Web 的程式）以 Claude in Chrome 走一般任務（手機版網址）→ 相簿（23 張）→ 全部下載，以及 AI 解析（手機版網址）→ 相簿（4 張）→ 全部下載。下載網址在頁面內換成 `#zip-ready`，ZIP 以 API 取到 scratchpad，擁有者的下載資料夾沒有新增檔案。用 `http://127.0.0.1:4173` 開頁面時，測試 API 的 CORS 只允許 `http://localhost:4173`，畫面顯示「網路連線異常」，改用 `localhost` 後正常（環境設定，與本 change 無關）。
    - (10) Web 的耗時（resource timing）：一般任務 `POST /api/photos` 395 ms，任務查詢在 3.4 s（150 ms）、6.6 s（95 ms）各一次，第二次 `completed`；AI `POST /api/photos/agent` 460 ms，任務查詢在 3.5 s（101 ms）`completed`。
    - (11) Web 的錯誤訊息：貼上部落格首頁 `https://blog.naver.com/edament`，Web 直接顯示「請貼上單篇 Naver Blog 文章的網址」，沒有送出任何 API 請求。
    - (12) Web 的截圖：每一步共 14 張，存在 scratchpad（不錄 GIF）。
    - (13) Web 的網路請求：一般任務 `POST <api>/api/photos` 202、`GET <api>/api/jobs/<id>` 兩次 200、`POST <api>/api/packages` 202、`GET <api>/api/packages/<id>` 兩次 200；AI `POST <api>/api/photos/agent` 202、`GET <api>/api/jobs/<id>` 200、`POST <api>/api/packages` 202、`GET <api>/api/packages/<id>` 200。另以 chrome-devtools（隔離的瀏覽器環境）送一篇大寫手機版網址的 AI 解析：CORS 預檢 `OPTIONS` 204（`access-control-allow-headers: content-type,idempotency-key`、`access-control-allow-methods: GET,POST`、`access-control-allow-origin: http://localhost:4173`）；`POST` 帶 `content-type` 與 `idempotency-key`（值等於回傳的 job ID），請求內容是使用者輸入的原字串，保存的 `blog_url` 是 `https://blog.naver.com/agrippa0603/224502345639`。
    - (14) Web 的 console 訊息：本頁沒有訊息；Claude in Chrome 列出的 7 則都來自其他瀏覽器擴充功能的 content script，與本專案無關；chrome-devtools 的隔離環境沒有任何訊息。
- [x] 2.2 [after: 2.1] 開 PR，本文寫 `Closes #140` 與 `Refs #69`，依 `/code-review high` 的結果修正後合併，確認正式部署。
  - **部署確認**：
    - Backend CD 建立 `backend-v2.4.0`，Backend Go CD 建立 `backend-go-v1.0.9`。
    - 執行 `gh workflow enable deploy-test.yml` 後，以 Deploy Test 部署 `main`。
  - **正式確認**：
    - 以 `naver-readonly` 在正式 API 各送一篇手機版網址：一般任務一篇、AI 一篇。
    - 兩個任務都 `completed`，保存的 `blog_url` 是 `https://blog.naver.com/{blogId}/{logNo}`。
    - 部署後到確認時，照片函式與 Go 沒有新的錯誤。
    - 任務服務沿用三個訊號：`job_result_ignored`、`job_result_failed`，以及 `Throttles`、`Errors`、`AsyncEventsDropped`。
  - **驗證**：上述紀錄寫在本任務下方。
  - 部署紀錄（2026-12-17，時間皆為 UTC；帳號 ID、API 主機與 bucket 名稱遮蔽，預先簽名網址不記錄）：
    - PR #172（`feat/share-job-submission-rules`）：CI 全部通過。Web CI 的 `Build, Test & Format` 在 PR 與 `main` 都通過完整檢查（`pnpm exec tsc -b`、`pnpm test` 27 個檔案 636 個測試、`tsc -b && vite build`、Prettier `format:check`），補上任務 1.5 本機做不到的 Web 檢查。LKAIKit 結論「沒有擋合併的問題」，五項可選建議移到 #81；`/code-review high` 沒有重要問題。13:01 以 squash 合併為 `8087d1b`，#140 隨 PR 關閉。
    - 正式部署：Backend Go CD（run 50059198902）13:04:15–13:05:20 部署，建立 `backend-go-v1.0.9`；Backend CD（run 50059205370）13:04:55–13:08:47 部署，建立 `backend-v2.4.0`；兩者的 GitHub Release 都已建立。Web CD 只跑版號檢查，網站部署與發版都略過（Web 版號沒變）。
    - 測試環境：執行 `gh workflow enable deploy-test.yml`（狀態回到 `active`）後，以 Deploy Test 部署 `main`（run 50060676932）：成功，建置映像 13:11:05–13:13:43、部署 13:13:47–13:18:48（映像 tag `8087d1b053a6-50060676932-1`），測試環境回到 `main` 的程式；Deploy Test 維持啟用。
    - 正式確認（13:11:16–13:11:29，`naver-readonly` 讀 stack 輸出、任務文件與日誌；請求送到 `<api>`）：
      - 一般任務 `POST /api/photos`，網址 `https://m.blog.naver.com/edament/224238392216`：202（4.71 s，照片函式冷啟動 Init Duration 3,940.65 ms），約 3.5 s 後 `completed`、23 張；保存的 `blog_url` 是 `https://blog.naver.com/edament/224238392216`，擷取 log 的「正在訪問」也是這個網址；worker Duration 8,580 ms、689 MB。
      - AI 任務 `POST /api/photos/agent`，網址 `https://m.blog.naver.com/agrippa0603/224502345639`：202（5.71 s，Go 冷啟動 Init Duration 2,746.37 ms，任務服務冷啟動 Init Duration 1,926.08 ms），輪詢第一次就 `completed`、4 張；保存的 `blog_url` 是 `https://blog.naver.com/agrippa0603/224502345639`、`parser` 是 `ai`。Go 的 `job_service_call`：`create` ok 2,401 ms（任務服務冷啟動）、`confirm_dispatch` ok 108 ms、`claim` ok 97 ms、`complete` queued 50 ms；`model_call` success 1 筆；worker Duration 1,979 ms。
    - 錯誤檢查（部署開始 13:04:15 到 13:12:18）：照片函式（`/aws/lambda/naver-blog-image-downloader`）、Go、任務服務、打包服務的日誌群組都沒有 `ERROR`、`Traceback`、`Task timed out`、`panic`、`AccessDenied`，REPORT 沒有任何一筆帶錯誤類型；照片函式沒有 `extraction_rejected`、`extraction_skipped`、`worker_event_ignored`；Go 沒有 `WARN`／`ERROR` 等級的紀錄。
    - 任務服務的三個訊號（同一段時間）：`job_result_ignored` 與 `job_result_failed` 都是 0 筆（含 `op = "complete"` 的兩個查詢）；`Invocations` 7（與 REPORT 筆數相同）、`Errors`、`Throttles`、`AsyncEventsDropped` 都是 0。

## 3. 進度記錄

- [x] 3.1 [after: 2.2] 依 roadmap 進度記在 issue 樹的做法，更新 issue。
  - **#140**：確認已由 PR 關閉。
  - **#69**：在本文的範圍勾選「規則與案例放在 `contracts/job`」中屬於網址的部分。
  - **#69 留言**：寫出 01 已完成，並列出：
    - 共用案例的位置。
    - 三邊的函式：`normalize_blog_url`、`NormalizeBlogURL`、`isValid`。
    - 下一步是 `02-accept-regular-jobs-in-job-service`。
  - **驗證**：以 `gh issue view 69 --comments` 與 `gh issue view 140` 確認內容與狀態。
  - 進度紀錄（2026-12-17）：#140 由 PR #172 關閉（`closedByPullRequestsReferences` 是 172）。#69 本文範圍的「所有任務套用 8 分鐘期限，並只接受…單一文章的網址」拆成兩項，勾選網址的一項（註明 01、PR #172），8 分鐘期限維持未勾選。#69 留言（issuecomment-7807261995）寫出 01 已完成、共用案例 `contracts/job/blog_urls.json`、三邊的函式 `normalize_blog_url`、`NormalizeBlogURL`、`isValid`、「#68 留給這一步的事項」第 2、3 點的處理，以及下一步是 `02-accept-regular-jobs-in-job-service`。PR #172 的 LKAIKit 可選建議記在 #81（issuecomment-7806789713）。
