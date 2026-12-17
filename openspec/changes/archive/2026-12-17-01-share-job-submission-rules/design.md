## Context

路由切換 C（#69）分成六個依序上線的 change，這是第一個：

1. `01-share-job-submission-rules`：本 change，共用文章網址規則。
2. `02-accept-regular-jobs-in-job-service`：任務服務接受一般任務的提交。
3. `03-move-extraction-worker-to-job-service`：擷取 worker 改經任務服務認領與寫回。
4. `04-forward-photo-submissions-to-job-service`：照片函式把提交轉給任務服務，並移除 action（Python major）。
5. `05-point-photo-route-at-job-service`：API Gateway 的 `POST /api/photos` 改接任務服務。
6. `06-retire-photo-function-routes`：收掉過渡期的結構。

#69 要求所有任務只接受 `blog.naver.com`、`m.blog.naver.com` 上指向單篇文章的網址，規則與案例放在 `contracts/job`，Python 與 Go 都對它測試；#68 的交接再要求 Web 也讀同一份案例。

目前三個實作的規則（2026-12-17 盤點）：

- **Python** `apps/backend/src/blog_url.py` 的 `check_blog_url`：
  - 只檢查 scheme、帳號密碼、連接埠、主機與長度，不看路徑、查詢、片段。
  - 合格時回傳只去掉前後空白的原字串；前後空白用 `str.strip()` 去掉，這也會去掉 U+001F 這類控制字元。
  - 一般任務的提交（`routes/photos.py` 的 `_handle_submit`）與擷取 worker（`extraction/naver.py`）都用它。
  - 手機版轉桌面版在 `download_images_from_naver_blog`，用分大小寫的字串取代（#140）。
- **Go** `apps/backend-go/http.go` 的 `NormalizeBlogURL`：
  - 檢查單篇文章，輸出 `https://blog.naver.com/{PathEscape(blogId)}/{logNo}`。
  - 但它以 `url.Parse` 為主：空的連接埠、查詢裡的 `;` 或壞掉的 `%`、`%FF`、查詢或片段的反斜線、片段的控制字元、非 ASCII 部落格 ID 後的 `%2F` 都會接受。
- **Web** `apps/web/src/lib/services/url-validator.ts` 的 `isValid`：
  - 規則最嚴格，主 spec 寫明「不能接受 Go 拒絕的網址」。
  - 測試以資料陣列 `ARTICLE_URL_CASES`（70 筆）與 `RULE_BOUNDARY_CASES`（81 筆）寫成，其中 8 筆標了「比 Go 嚴格」。

測試與 CI：Backend CI、Backend Go CI 已監聽 `contracts/job/**`，Web CI 只監聽 `apps/web/**` 與自己的 workflow 檔。

## Goals / Non-Goals

**Goals:**

- 三個實作對同一份案例得到相同的判斷，兩個後端輸出相同的正規網址。
- 一般任務保存正規網址，擷取 worker 開啟正規網址，大寫的手機版主機也能擷取（#140）。
- 規則寫在一個地方：新 capability `photo-jobs` 的需求「Photo jobs accept only single Naver blog article URLs」。

**Non-Goals:**

- 改 Web 的 `isValid` 或 `normalize` 的行為。Web 已經是最嚴格的一邊；`normalize` 仍只換小寫的手機版主機，後端會自己正規化。
- 一般任務改由任務服務建立、Idempotency-Key、8 分鐘期限：屬於 02 與 03。
- 任務服務檢查網址規則：01 design 的決策「欄位格式錯誤一律回 bad_request，網址規則留在提交入口」照舊，任務服務原樣保存提交入口送來的正規網址。
- 開啟之後的導覽與重新導向（#142）。
- 已保存的舊任務：01 上線前建立、還在處理中的一般任務如果不是單篇文章，worker 會以網址不合格把它標成失敗（見 Risks）；不另外搬移或改寫既有的任務文件。

## Decisions

### 共用的文章網址規則以 Web 現行規則為準，寫進 photo-jobs

**Supersedes**: validate-extraction-blog-url / 只檢查主機層級，不檢查單篇文章格式

規則條文從 `web-app-foundation` 的「Naver URL validator ported from mobile」搬到 `photo-jobs` 的「Photo jobs accept only single Naver blog article URLs」，三個實作都以它為準。正規化的結果沿用 Go 現在的輸出。

- **理由**：
  - Web 的規則逐字切原始字串，主 spec 已寫明它不接受 Go 拒絕的寫法，只在少數地方更嚴格。所以以它為準時，Go 只需要多拒絕幾種罕見寫法，Web 完全不用改。
  - 以 Go 為準的話，Web 要放寬 8 種寫法，例如查詢裡的反斜線、片段的控制字元。這些寫法沒有使用者需要。
- **被取代的決策**：`validate-extraction-blog-url` 的「只檢查主機層級，不檢查單篇文章格式」。
  - 它的理由之一是 Web 的 `isValid` 當時不檢查路徑，改成只收單篇文章會讓 Web 原本送得出的請求變成 400。Web 1.9.0（#68）已經只送單篇文章，這個理由已不成立。
  - 該決策也寫明，「如果擁有者希望 Python 也只收單篇文章，另開 change，Web 的 `isValid` 也要一起改」。本 change 就是那個 change，Web 已先改好。
  - 擁有者 2026-12-17 同意推翻。
- **替代方案**：只共用「主機層級」的規則。不採用，因為 #69 要求所有任務只接受單篇文章。

### 共用案例放在 contracts/job/blog_urls.json，只放三種語言都能表達的字串

格式是 `{"cases": [{"input": <字串>, "normalized": <正規網址或 null>, "note": <原因>}]}`。

- **案例來源**：Web 的 `ARTICLE_URL_CASES`、`RULE_BOUNDARY_CASES`，Go `http_test.go` 的網址表，以及 Python `test_blog_url.py` 裡的字串案例，去掉重複。
- **`normalized` 的取得**：以本 change 收緊後的 Go `NormalizeBlogURL` 產生，再由 Python 與 Web 的測試驗證。
- **各語言的讀法**：
  - Python：`tests/test_blog_url.py` 逐筆以 `subTest` 比對 `normalize_blog_url(input) == normalized`。
  - Go：`http_test.go` 逐筆比對 `NormalizeBlogURL`，`normalized` 是 `null` 時要回錯誤；拒絕的案例另外抽幾筆經 `Submitter.Handle` 確認回 400。
  - Web：`url-validator.test.ts` 逐筆比對 `isValid(input) === (normalized !== null)`。
- **只留在各自測試的案例**：不是字串的輸入（`None`、數字、bytes、清單），以及含落單代理字元的字串。JSON 解碼時，Go 會把落單代理字元換成 U+FFFD，JavaScript 與 Python 則保留原樣，三邊收到的不是同一個字串。
- **重複的案例**：`test_extraction_flow.py` 裡和 `test_blog_url.py` 同名、重複的案例表刪除，提交流程只留少數幾筆代表性的案例。
- **替代方案**：每個語言各自維護案例，靠 spec 的範例表對齊。不採用，因為這次盤點就是靠人工比對才找到二十多處不一致。

### Python 的檢查改名 normalize_blog_url 並回傳正規網址

`blog_url.check_blog_url` 改成 `blog_url.normalize_blog_url(value) -> str | None`，實作 `photo-jobs` 的規則。

- **實作方式**：照規則切原始字串，不先用 `urlsplit` 解析。
- **前後空白**：依 Unicode 的 `White_Space`，和 Go 的 `strings.TrimSpace` 相同，不用 `str.strip()`。
- **部落格 ID**：依 Unicode 類別 `L*`、`N*` 判斷字母與數字。
- **正規網址**：部落格 ID 以 `urllib.parse.quote(blog_id, safe="")` 編碼。部落格 ID 只含字母、數字、`_`、`-`，所以這和 Go 的 `url.PathEscape` 結果相同。
- **理由**：名稱比照 Go，讓兩個後端的對應函式一眼就能找到（擁有者的命名規則：識別字不縮寫、跨語言一致）。
- **替代方案**：保留 `check_blog_url` 的名稱、另外加正規化函式。不採用，因為兩個呼叫端都需要正規網址，分成兩個函式只會多一次呼叫。

### 擷取 worker 開啟正規網址，修正 #140

- 照片函式的提交保存 `normalize_blog_url` 回傳的網址，worker 事件也帶這個網址。
- worker 對事件的 `blog_url` 再呼叫一次 `normalize_blog_url`，沿用「worker 開啟瀏覽器前再檢查一次」的決策，並開啟它回傳的網址。
- 刪除 `download_images_from_naver_blog` 裡把 `m.blog.naver.com` 換成 `blog.naver.com` 的字串取代。正規網址一律是桌面版，取代已經沒有作用。
- **結果**：大寫的手機版主機也會開桌面版頁面；路徑裡的 `m.blog.naver.com` 不會被改到，因為那種網址本來就不是單篇文章、會被拒絕。#140 的兩個問題都消失，所以關閉 #140。

### Go 在解析網址前先套用整串檢查

`NormalizeBlogURL` 在 `url.Parse` 之前，先對去掉前後空白後的整串，套用 Web 規則中 `url.Parse` 不會擋的部分：

- 不能有反斜線或控制字元。
- 每個 `%` 後面要接兩個十六進位數字。
- 主機字串要完全等於兩個主機之一，所以空的連接埠會被擋。
- 查詢不能有 `;`。
- 路徑與查詢的每一段都要能解碼成合法的 UTF-8。
- 開頭是 `https://`（只有 ASCII `A`–`Z` 視為小寫），讓整串檢查能自己切出主機。
- 原始路徑不能有 `%2F` 或 `%5C`（大小寫都算）：路徑含非 ASCII 字元時，`url.Parse` 之後重新編碼的路徑已把 `%2F` 解成 `/`，原本在解析後的檢查看不到（spec 範例 `https://blog.naver.com/한글%2F12345`）。實作時發現，2026-12-17 補進清單。

之後的文章寫法判斷與輸出不變。

- **理由**：只補差異，`url.Parse` 之後的程式與既有測試都不動，風險最小。
- **替代方案**：照 Web 重寫整個函式。不採用，因為改動大，而且輸出格式（`PathEscape`）要重新驗證。

### 拒絕訊息改用 Go 的訊息

Python 的網址不合格訊息改成和 Go 的 `invalidArticleURLMessage` 相同：「請貼上單篇 Naver 部落格文章的網址。」

- 照片函式的提交與 worker 的 `extraction_rejected` 都用這句。
- 缺少 `blog_url` 的「缺少 blog_url 參數」不變，提交入口在 02、03 改由任務服務接手時，再比照 Go。
- **理由**：原本的訊息「blog_url 必須是 Naver 部落格的 HTTPS 網址（blog.naver.com 或 m.blog.naver.com）。」在主機正確、只是不是單篇文章時會誤導；Go 的訊息也已經是白話、可以照著做的說法。

### Web 只改測試與 CI，不升版

- **Web 的程式不動**：`url-validator.test.ts` 讀共用案例；原本的 `ARTICLE_URL_CASES`、`RULE_BOUNDARY_CASES` 裡已搬進共用檔的案例刪除，只留 Web 特有的檢查（不拋例外的清單、`normalize` 的測試）。
- **Web CI**：`.github/workflows/web-ci.yml` 的 push 與 pull_request 都加上 `contracts/job/**`。
- **合約測試不改**：`infra/contract/workflows/release_lines_test.go` 規則 8 的反例「Web 的樣本路徑觸發 Backend 的 CI」用 `contracts/job/sample.json`。Web CI 監聽 `contracts/job/**` 之後，Backend CI 仍監聽它，反例照樣成立；改用只屬於 Web 的路徑反而不會觸發 Backend CI，反例會失敗。2026-12-17 實測：Web CI 加上 `contracts/job/**` 後，`infra/contract` 的測試不改即通過。
- **不升版**：`contracts/job` 不在 Web 的部署內容裡，Web CD 會照版號關卡略過，不部署網站。
- **文件**：`apps/web/CLAUDE.md` 的 Web CI 觸發說明，以及 `contracts/job/README.md` 的「這個資料夾放 Python 後端與 Go 後端共用」「變動時會發生什麼」一起更新。

### Python minor、Go patch，同一個 PR 先演練再上線

- **Python minor（2.3.2 → 2.4.0）**：一般任務接受的網址變少、保存的網址改成正規網址，是看得到的行為變更。用 `uv version --bump minor`。
- **Go patch（1.0.8 → 1.0.9）**：修正驗證缺口，對 Web 使用者沒有差異。
- **同一個 PR**：合併後 Backend CD 與 Backend Go CD 各自部署，兩條線互不依賴，先後順序不影響行為。
- **不預覽變更清單**：模板不變，和一般的後端發版相同。
- **合併前在測試環境演練**：以 Deploy Test 部署分支，執行 `gh workflow disable deploy-test.yml`，對測試 API 送出共用案例中的代表網址（一般與 AI 各一組），確認保存的網址與回應；再用 Claude in Chrome 操作本機 Web。記錄沿用 `02-switch-go-to-job-service` 任務 1.8 的 14 項清單，不含閒置測試與 GIF。
- **合併後**：恢復 Deploy Test 並部署 `main`，在正式環境各送一篇手機版網址（一般與 AI 各一篇），確認保存的是正規網址。

## Implementation Contract

**可觀察的行為**

- 一般任務的提交（`POST /api/photos`，沒有 `action` 或 `action: "download"`）：
  - 共用案例中 `normalized` 不是 `null` 的輸入回 202，任務文件與 worker 事件的 `blog_url` 都等於 `normalized`。
  - `normalized` 是 `null` 的輸入回 400 `{"error": "請貼上單篇 Naver 部落格文章的網址。"}`，不寫 S3、不派送。
  - 缺少 `blog_url` 仍回「缺少 blog_url 參數」。
- 擷取 worker：
  - 開啟的網址是 `normalize_blog_url(事件的 blog_url)`。
  - 不合格時任務變成 `failed`，`result` 是 `{"error": "請貼上單篇 Naver 部落格文章的網址。"}`，印一行 `extraction_rejected`。
  - 已結束或過期的任務照舊印 `extraction_skipped`。
- AI 任務的提交（`POST /api/photos/agent`）：共用案例中 `normalized` 是 `null` 的輸入回 400 `{"error": "請貼上單篇 Naver 部落格文章的網址。"}`，不呼叫任務服務。合格的輸入照舊。
- Web：行為不變。

**介面與資料形狀**

- `blog_url.normalize_blog_url(value: object) -> str | None`，取代 `check_blog_url`，不拋例外。
- `contracts/job/blog_urls.json`：`{"cases": [{"input": str, "normalized": str | null, "note": str}]}`。`input` 不重複，`note` 是英文或正體中文短句。
- Go `NormalizeBlogURL(raw string) (string, error)` 的簽章不變。

**失敗模式**

- `normalize_blog_url` 遇到任何輸入都不拋例外，只回 `None`。
- worker 的網址不合格時，沿用既有的更新規則，任務已不存在時不建立。

**驗收**

- 在 devcontainer 執行：
  - Python：`ruff check`、`ruff format --check` 與 `python -m unittest`。
  - Go：`gofmt -l .`、`go vet ./...`、`go test -race -count=1 ./...`。
  - Web：`pnpm exec tsc -b`、`pnpm test` 與 `pnpm format:check`（Web CI 的三個檢查）。
  - 三邊都讀到同一份 `contracts/job/blog_urls.json`，每個案例都有比對。
- `grep` 確認 `check_blog_url` 與 `m.blog.naver.com` 的字串取代已不在 `apps/backend/src`。
- 測試環境演練與正式確認的紀錄寫在 tasks.md 對應任務下方。

**範圍**

- **在範圍內**：上述 Python、Go、Web 測試與 CI、文件、版號。
- **不在範圍內**：任務服務、模板、Web 程式、Idempotency-Key 與期限。

## Risks / Trade-offs

- [部署當下還在處理中的一般任務，如果提交時是非文章網址，worker 會以網址不合格把它標成失敗] → 只影響部署前幾分鐘內直接呼叫 API 送出的非文章網址；Web 1.9.0 不會送這種網址。演練與正式確認時檢查 `extraction_rejected` 的筆數。
- [Python 與 Go 的實作細節不同（Unicode 類別、空白字元、百分號解碼），共用案例沒涵蓋的輸入可能判斷不一致] → 案例涵蓋每一條規則的邊界；之後發現新的不一致時，先把案例加進共用檔。
- [直接呼叫 API 的人原本送得出的非文章網址改回 400] → 這是 #69 要的行為；Web 使用者不受影響。
- [Web CI 因 `contracts/job` 的改動多跑一次] → 只多耗一點 CI 時間，Web CD 依版號略過、不部署。

## Migration Plan

1. 實作與驗證：任務 1.1–1.6。
2. 測試環境演練（任務 1.7）。
3. 開 PR、審查、合併（任務 1.8）。Backend CD 部署 `backend-v2.4.0`，Backend Go CD 部署 `backend-go-v1.0.9`，之後做正式確認。
4. **回復**：revert 這個 PR，Python 與 Go 各 bump patch。
   - 兩條線的回復互不依賴。
   - 回復後一般任務又接受非文章網址，worker 又改用字串取代，#140 重新出現。
   - 回復下限不變。
