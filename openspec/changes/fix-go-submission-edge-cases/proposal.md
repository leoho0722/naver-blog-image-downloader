## Problem

Go 的 AI 提交入口（`POST /api/photos/agent`）與 worker 讀文章的步驟，有五個邊界情況和其他規則不一致（#130）；另外，`main.go` 的兩個測試放在名稱對不上的測試檔（#135）。五個情況都是 #62 拆檔（PR #129）之前就存在的行為，拆檔只搬移原文，所以留到這裡處理。

這個 change 也涵蓋 Python 任務服務 `POST /api/photos` 的同類問題（第 7 點），以及兩個提交入口共同的問題：400 說不出是哪一種問題（第 8 點）。三者都依使用者 2026-12-20 的決定併進同一個 change，change 名稱維持 `fix-go-submission-edge-cases`。

1. **重新導向後的同一篇文章被當成另一篇**：提交入口接受四種文章寫法（`/{blogId}/{logNo}`、`/PostView.naver`、`/PostView.nhn`、`/{blogId}?logNo=…`），但 worker 核對讀到的頁面是不是同一篇文章時，只認 `/PostView.naver` 與 `/{blogId}/{logNo}`。桌面版被導到 `/PostView.nhn?blogId=…&logNo=…` 或 `/{blogId}?logNo=…` 時，即使部落格 ID 與文章編號都相同，worker 也判成另一篇文章而直接失敗，不改讀手機版；手機版的最終網址是這兩種寫法時也一樣失敗。使用者看到的是「無法讀取 Naver 文章正文」。Naver 目前會不會這樣導向沒有實測，這是依程式推論的情況。
2. **stage 名稱是 `api` 時，不帶 stage 的合法路徑回 404**：事件的 `requestContext.stage` 是 `api`、路徑是 `/api/photos/agent` 時，入口先把開頭的 `/api` 當成 stage 裁掉，剩下 `/photos/agent`，回 404。目前正式環境的 stage 是 `default`、測試環境是 `test`（`infra/platform/api-gateway.yaml` 的 `StageName`，測試環境留空時使用環境名稱），都不會遇到。
3. **重複或大小寫不同的 `blog_url` 仍被受理**：本文 `{"blog_url": "<A>", "blog_url": "<B>"}` 以後面的 B 建立任務；只有 `{"BLOG_URL": "<網址>"}` 的請求也被受理。Python 任務服務的 `POST /api/photos` 對 `BLOG_URL` 回 400，兩邊的請求規則在這裡不一致。
4. **405 回應沒有 `Allow` 標頭**：路徑正確、方法不是 POST 時回 405，回應只有 `content-type`；HTTP 規定 405 要以 `Allow` 告知支援的方法。
5. **本文是 JSON `null` 時說明錯誤**：本文只有 `null` 時，入口把它當成缺少網址，回「請貼上單篇 Naver 部落格文章的網址。」。這是請求格式問題，使用者換網址也沒有用，應該回「這次送出的內容無法處理，請重新整理頁面後再試一次。」。
6. **`main.go` 的測試放在 `http_test.go`**：`TestLambdaHandlerDirectErrorsUsePlainLanguage`（受測的是 `lambdaHandler.Handle`）與 `TestRuntimeHandlerWiresParserSetupFailureIntoSubmitter`（受測的是 `assembleHandler`）都在 `http_test.go`，之後有人改 `main.go`、照檔名找測試時找不到它們。CI 仍會執行這兩個測試，沒有漏掉回歸。
7. **Python 任務服務也受理重複的 `blog_url`**：任務服務的 `POST /api/photos` 收到 `{"blog_url": "<A>", "blog_url": "<B>"}` 時以後面的 B 建立任務，不回 400。Python 已經拒絕 `BLOG_URL` 這類大小寫不同的名稱與最外層是 `null` 的本文；Go 改成拒絕重複的 `blog_url` 之後，若 Python 照舊受理，兩個提交入口會反過來不一致。
8. **提交的 400 說不出是哪一種問題**：兩個提交入口把十幾種請求問題（沒有本文、本文過大、不是 JSON、多餘資料、重複或不允許的成員、`Idempotency-Key` 缺少或格式不對……）都回同一句「這次送出的內容無法處理，請重新整理頁面後再試一次。」，網址的問題則都回「請貼上單篇 Naver 部落格文章的網址。」。使用者回報時只看得到這兩句之一，開發者分不出是哪一種；Python 的 `submit_rejected` 紀錄沒有原因欄位，Go 的 `detail` 是中文句子，也不好統計。
9. **Go 受理查詢字串或片段裡含落單代理字元跳脫的網址**：2026-12-20 在 devcontainer 以暫時的測試（沒有 commit）實測目前的 Go 程式，本文 `{"blog_url":"https://blog.naver.com/user/12345?x=\ud800"}`（`\ud800` 是本文裡的六個字元）與片段是 `#\ud800` 的同一種本文，都回 202 並呼叫任務服務的 `create` 與 `confirm_dispatch`；Python 對同樣的本文回請求格式的 400。存下的是正規網址 `https://blog.naver.com/user/12345`（查詢與片段被丟掉），沒有不合格的文字被保存，但兩個提交入口的規則不一致。

## Root Cause

1. 文章寫法的解析有兩份：`apps/backend-go/http.go` 的 `NormalizeBlogURL` 認得四種寫法，`apps/backend-go/article.go` 的 `articleIdentityFromURL`（`samePostURL` 經它核對最終網址）另寫一份，只認兩種。兩份規則沒有共用，`photo-jobs` 的網址規則後來擴充時只改了提交入口。
2. `http.go` 的 `requestPathWithoutStage` 只要路徑以 `/{stage}/` 開頭就裁掉前綴，沒有先看路徑本身是不是 `agentPhotoPath`。
3. `http.go` 的 `parseSubmissionRequest` 以 `encoding/json` 解碼到 `submissionRequest` 結構。`DisallowUnknownFields` 只擋對不上任何欄位的鍵，而 `encoding/json` 比對欄位名稱不分大小寫（`BLOG_URL` 對得上 `blog_url`），同一個鍵出現兩次時後者覆蓋前者，也不回錯誤。
4. `Submitter.Handle` 方法不符的分支用共用的 `reject`，回應由 `jsonResponse` 組出，只設 `content-type`。
5. `encoding/json` 把 `null` 解碼到結構時不回錯誤，結構維持零值；`BlogURL` 是空字串，交給 `NormalizeBlogURL` 時就和沒帶網址一樣。
6. #62 拆檔時沒有另建 `main_test.go`，這兩個測試跟著原本 `submit_test.go` 的內容放進 `http_test.go`（change `split-go-submit-and-parser` 的決策「測試檔跟著拆，共用的放 helpers_test.go」的封存前補充，已記下搬移由 #135 追蹤）。
7. `apps/backend/src/request_body.py` 的 `read_request_body` 以 `json.loads` 解析本文，沒有傳 `object_pairs_hook`：`json.loads` 遇到同名的鍵時以最後一個為準，不回錯誤，`apps/backend/src/routes/jobs.py` 的 `_read_submitted_blog_url` 拿到的 dict 只剩一個 `blog_url`，看不出它重複過。
8. 兩個後端各自只有兩句固定訊息（Go 的 `requestFormatMessage`、`invalidArticleURLMessage`，Python 的 `_REQUEST_FORMAT_MESSAGE`、`BLOG_URL_REJECTED_MESSAGE`），沒有共用的原因分類；Python 的檢查只回「合格或不合格」（`read_request_body` 回 `None`），路由不知道是哪一項不合格。
9. Go 的 `encoding/json` 依 v1 的規則把落單代理字元的跳脫換成 U+FFFD；查詢與片段裡的 U+FFFD 能通過 `checkBlogURLSpelling`，正規網址又丟掉查詢與片段，所以整個請求被受理。Python 的 `read_request_body` 會檢查每個字串能不能以 UTF-8 編碼，所以拒絕。

## Proposed Solution

1. 把四種文章寫法的解析抽成一個函式，`NormalizeBlogURL` 與 `articleIdentityFromURL` 都經它取得部落格 ID 與文章編號，規則只剩一份；`findMatchingMainFrame` 仍只接受 `/PostView.naver` 的 `mainFrame` 來源。提交入口的判斷、輸出與紀錄的 `detail` 不變。
2. 提交入口的路徑檢查先比對整個路徑是不是 `agentPhotoPath`，相符就直接採用；不相符時才用 `requestPathWithoutStage` 照原本的規則裁掉 stage 前綴（`requestPathWithoutStage` 本身不改）。
3. `parseSubmissionRequest` 先把本文的第一個 JSON 值完整讀出、確認後面沒有多餘資料，再逐一讀成員：最外層必須是 JSON 物件，任何一層物件的成員名稱都不能重複，最外層只能有一個名稱逐字等於 `blog_url` 的成員；重複、大小寫不同或其他名稱都是請求格式問題，各自回對應的錯誤代碼，不建立任務也不派送。逐一讀成員時數字以原文讀入（`UseNumber()`），數字的大小不會讓本文變成格式錯誤。
4. 只在方法不符的分支，在回應加上 `Allow: POST`。
5. 第 3 點「最外層必須是 JSON 物件」同時涵蓋 `null`：回請求格式的 400，不再被當成缺少網址。
6. 新增 `apps/backend-go/main_test.go`，把兩個測試原文搬過去（只搬移、不改內容），搬移前後 `go test -list '.*' .` 的測試名稱清單相同。
7. `request_body.py` 新增會回報原因的檢查函式，可以要求拒絕任何一層物件裡重複的成員名稱；任務服務的 `POST /api/photos` 改用它並開啟這個要求，所以重複的 `blog_url` 回請求格式的 400，不建立任務也不派送。同一條路由把數字讀成精確的十進位數，讀不了的數字換成一個標記物件，不讓解析拋出例外；被重複名稱蓋掉的值也檢查落單代理字元；JSON 空白只認空格、`\t`、`\n`、`\r`。打包服務的 `POST /api/packages` 照舊用 `read_request_body`，行為不變（理由見 design）。
8. 新增提交請求的錯誤代碼 `SubmissionRequestErrorCode`：數值從 2001 起、以十位數分組（2000 留空不用），每個提交的 400 都有一個代碼。代碼表與兩邊共同的判斷順序寫在 `photo-jobs` spec 的新需求，`contracts/job/submission_request_errors.json` 放機器可讀的代碼表與共用案例（spec 每一張範例表的每一列），兩個後端的表格測試都讀它。最外層是寫到小數點或指數就結束的數字（例如 `1.`、`1e`）時，Python 以和 Go 相同的貪婪規則讀數字，兩邊都回 2011。回應的 `error` 在原本的訊息後面加「（錯誤代碼：N）」，`submit_rejected` 紀錄多帶 `error_code`（整數）與 `error_meaning`，比照打包失敗的 `package_failed`。回應不新增欄位，Web 原樣顯示 `error`，不用改。
9. Go 在逐一讀成員之前，先以標準庫的 `json.RawMessage.IsValid` 檢查第一個 JSON 值裡的字串跳脫：落單代理字元的跳脫出現在本文任何位置都回代碼 2017，和 Python 相同。

九項修正都消除了各自的根本原因，不是只壓住症狀。

## Success Criteria

- 同一篇文章被導到 `/PostView.nhn`、`/{blogId}?logNo=…` 時，worker 照常讀到文章；導到不同文章時仍然失敗、不改讀手機版（`article_test.go` 新增的情境測試）；共用的文章識別函式有直接的表格測試（四種寫法的同一篇與不同篇、`%2F`、重複的 `logNo`）。
- `requestContext.stage` 是 `api` 時，`/api/photos/agent` 與 `/api/api/photos/agent` 都受理、`/photos/agent` 回 404（`http_test.go` 新增的情境測試）。
- 重複的 `blog_url`（值相同或不同）、只有 `BLOG_URL`、本文是 `null`、被截斷的物件、只有空白的本文，都回 400 與請求格式訊息加上各自的錯誤代碼，不呼叫任務服務、不派送（`http_test.go` 新增的表格測試，每列斷言代碼）；`{"blog_url": null}` 回網址訊息加代碼 2021。
- 方法不符的 405 回應帶 `allow: POST`，其他回應不帶（`http_test.go` 新增的情境測試）。
- #135 的搬移排在其他改動之前單獨完成，搬移前後 `go test -list '.*' .` 的測試名稱（不含最後一行的套件結果）排序後完全相同；兩個被搬的測試在 `main_test.go`，`http_test.go` 不再有它們。
- 任務服務的 `POST /api/photos` 收到重複的 `blog_url`（值相同或不同）時回 400 與請求格式訊息加代碼 2014，不讀寫 S3、不呼叫任何 Lambda（`apps/backend/tests/test_regular_job_submission.py` 的範例表）；打包服務的既有測試不改預期值仍通過。
- 兩個後端的測試都讀 `contracts/job/submission_request_errors.json`：列舉的成員名稱、數值與說明和檔案的 `codes` 逐一相同，`cases` 的每一筆都得到預期的代碼、HTTP 400、帶代碼的訊息，而且 `submit_rejected` 帶同一個 `error_code` 與 `error_meaning`。
- 本文 `{"blog_url":"https://blog.naver.com/user/12345?x=\ud800"}` 在兩個後端都回 400 與代碼 2017（共用案例檔的一筆）。
- 頂層數字的 45 種寫法（例如 `1.`、`1e` 是 2011，`1.5.`、`1e5.` 是 2012，`1e400` 是 2013）、各種大小的數字（`{"blog_url": 1e9999999999999999999}` 是 2016，不是 500）、落單代理字元的各種寫法（包括被重複名稱蓋掉的值）、JSON 空白以外的空白字元，都在共用案例檔裡，兩個後端逐筆得到同一個代碼。2026-12-20 已在 devcontainer 以暫時的探測程式，對照修訂後的兩邊做法實測過同一批本文。
- 在 `apps/backend-go` 執行 `gofmt -l .` 沒有輸出，`go vet ./...` 與 `go test -race -count=1 ./...` 通過；`apps/backend-go/VERSION` 是 `1.0.11`。
- 在 devcontainer 的 `apps/backend` 執行單元測試、`ruff check` 與 `ruff format --check` 都通過。
- 後端（Python）版號比開 PR 當時 `main` 上的版號多一個 patch（2026-12-20 的 `main` 是 3.0.7，所以目前預期是 3.0.8；另一條線先合併時，以 rebase 後的新版號為基準），`uv.lock` 記錄的專案版號相同。Web 的版號不變。

## Impact

- Affected specs:
  - Modified Capabilities：
    - `photo-jobs`（新增需求「Photo job submissions name the reason for a rejected request with an error code」：代碼表、判斷順序與共用案例；修改「Both kinds of photo jobs use the same routes and deadline」：帶 `action` 的本文回代碼 2015）
    - `backend-ai-photo-parser`（需求「API submits AI photo extraction asynchronously」與「AI extraction returns verified photos in article order」）
    - `backend-job-service`（需求「The job service accepts regular job submissions」：重複的成員名稱、每個拒絕的代碼與紀錄欄位）
    - `backend-api-routes`（需求「API routes reject malformed request bodies」：任務服務的路由可以要求拒絕重複的成員名稱，並依原因回錯誤代碼；打包路由不變）
  - 相關但不修改：`backend-image-packaging`（`POST /api/packages` 與打包的 1000 區段錯誤代碼不變）、`web-blog-input`（Web 原樣顯示 `error`，不改）、`backend-photo-extraction`（擷取 worker 把網址不合格的任務標成失敗時，結果裡的訊息不帶代碼，不變）
- Affected code:
  - Modified:
    - apps/backend-go/http.go
    - apps/backend-go/article.go
    - apps/backend-go/http_test.go
    - apps/backend-go/article_test.go
    - apps/backend-go/VERSION
    - apps/backend-go/README.md
    - apps/backend-go/CLAUDE.md
    - apps/backend/src/request_body.py
    - apps/backend/src/routes/jobs.py
    - apps/backend/tests/test_regular_job_submission.py
    - apps/backend/tests/test_malformed_request_body.py
    - apps/backend/tests/test_photo_job_routes.py
    - apps/backend/tests/test_extraction_flow.py
    - apps/backend/pyproject.toml
    - apps/backend/uv.lock
    - apps/backend/CLAUDE.md
    - apps/backend/README.md
    - apps/backend/docs/README_zh-TW.md
    - apps/backend/docs/README_en-US.md
    - contracts/job/README.md
  - New:
    - apps/backend-go/main_test.go
    - apps/backend-go/submission_error_codes.go
    - apps/backend-go/submission_error_codes_test.go
    - apps/backend/src/submission_request_errors.py
    - apps/backend/tests/test_submission_request_errors.py
    - contracts/job/submission_request_errors.json
  - Removed: 無
