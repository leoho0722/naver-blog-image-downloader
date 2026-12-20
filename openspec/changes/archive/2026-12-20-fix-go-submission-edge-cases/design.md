## Context

Go 的提交入口（`apps/backend-go/http.go` 的 `Submitter.Handle` 與 `parseSubmissionRequest`）與背景 worker 讀文章的步驟（`apps/backend-go/article.go` 的 `readArticleCandidates`）各有幾個邊界情況和其他地方的規則不一致，#130 列了五項，這個 change 全部修掉，並一起做 #135 的測試搬家：

1. **重新導向後的文章識別比提交入口窄**：提交入口的 `NormalizeBlogURL` 接受四種單篇文章寫法（`/{blogId}/{logNo}`、`/PostView.naver`、`/PostView.nhn`、`/{blogId}?logNo=...`），但讀文章時判斷「最終網址是不是同一篇」的 `articleIdentityFromURL` 只認得 `/PostView.naver` 與兩段路徑。Naver 把桌面版導到 `PostView.nhn` 或 `/{blogId}?logNo=...` 時，同一篇文章會被當成別篇：桌面版直接失敗、不改讀手機版；手機版的最終網址也用同一個函式比對，一樣受影響（#130 原本只寫桌面版，已於 2026-12-20 更正）。
2. **stage 名稱是 `api` 時裁掉合法路徑**：`requestPathWithoutStage` 先去掉與 stage 同名的第一段，再和 `/api/photos/agent` 比對；stage 叫 `api` 時，`/api/photos/agent` 會被裁成 `/photos/agent` 而回 404。目前測試環境的 stage 是 `test`、正式是 `default`，這是潛在問題，現在不會發生（#130 原本寫兩個環境都是 `default`，已於 2026-12-20 更正）。
3. **重複或大小寫不同的 `blog_url`**：`encoding/json` 的解碼對欄位名稱不分大小寫，重複的鍵以最後一個為準，所以 `{"BLOG_URL": ...}`、`{"blog_url": "a", "blog_url": "b"}` 都會被受理；Python 的任務服務會拒絕 `BLOG_URL`。
4. **405 沒有 `Allow` 標頭**：方法不是 POST 時回 405，但沒有告訴呼叫端允許哪個方法（HTTP 規定 405 要帶 `Allow`）。API Gateway 只把 `POST /api/photos/agent` 送到 Go，所以實際上只有直接呼叫函式才會走到這裡。
5. **本文最外層是 JSON `null`**：`encoding/json` 把 `null` 解成空的結構，所以本文 `null` 被當成「缺少文章網址」回網址的 400 訊息，而不是請求格式的 400 訊息；Python 的嚴格檢查把它當成格式錯誤。

#135：`TestRuntimeHandlerWiresParserSetupFailureIntoSubmitter` 直接呼叫 `main.go` 的 `assembleHandler`，`TestLambdaHandlerDirectErrorsUsePlainLanguage` 測的是 `lambdaHandler.Handle`，兩者卻都放在 `http_test.go`；`split-go-submit-and-parser` 拆檔時的封存前補充點名它們應該搬到 `main_test.go`。只有前者有 `spectra-scenario` 標註（`backend-ai-photo-parser / Reject submissions while the parser is not configured`），後者沒有（#135 原本寫「連同它們的 spectra-scenario 標註」，已於 2026-12-20 更正）。

Python 任務服務的 `POST /api/photos`（2026-12-20 依使用者決定併入）：`apps/backend/src/request_body.py` 的 `read_request_body` 以 `json.loads` 解析本文，沒有傳 `object_pairs_hook`，同名的鍵以最後一個為準，所以 `{"blog_url": "a", "blog_url": "b"}` 以 b 建立任務。Python 已經拒絕 `BLOG_URL` 這類大小寫不同的名稱（`routes/jobs.py` 的 `_read_submitted_blog_url` 只允許名稱完全是 `blog_url`）與最外層不是物件的本文（含 `null`）。和 Go 的新規則比，Python 的差異有兩項：重複的鍵（Python 受理、Go 拒絕），以及 `blog_url` 的查詢或片段含落單代理字元的跳脫（Python 拒絕、Go 受理，見下面的實測）。同一個 `read_request_body` 也給打包服務的 `POST /api/packages` 使用。

**提交的 400 沒有原因代碼**（2026-12-20 使用者決定採用錯誤代碼提案）：兩個提交入口把所有請求格式的問題都回「這次送出的內容無法處理，請重新整理頁面後再試一次。」，網址的問題都回「請貼上單篇 Naver 部落格文章的網址。」。Python 的 `submit_rejected` 只有 `reason: "invalid_request"`，沒有細分；Go 另有 `detail`，但那是中文句子，不好統計。打包已經有同樣的做法：失敗訊息後面加「（錯誤代碼：N）」，`package_failed` 紀錄帶整數的 `error_code` 與 `error_meaning`（`apps/backend/src/packager/error_codes.py`、`packager/worker.py`）。

**落單代理字元的實測**（2026-12-20，在 devcontainer 以 Go 1.27.5 對目前的程式執行暫時的測試，經 `parseSubmissionRequest` 與 `Submitter.Handle`，任務服務與派送都用替身；測試沒有 commit）：

| 本文（`\ud800` 是本文裡的六個字元） | Go 目前的結果 | Python 目前的結果 |
| --- | --- | --- |
| `{"blog_url":"https://blog.naver.com/user/12345?x=\ud800"}` | 受理，正規網址 `https://blog.naver.com/user/12345`，202，呼叫 `create` 與 `confirm_dispatch` | 400 請求格式 |
| 同上，但 `\ud800` 在片段 `#` 之後 | 受理，202 | 400 請求格式 |
| `{"blog_url":"https://blog.naver.com/user/12345\ud800"}`、`.../user\ud800/12345` | 400 網址訊息 | 400 請求格式 |
| `{"x":"\ud800"}`、`{"\ud800":1}` | 400 請求格式 | 400 請求格式 |

Go 依 v1 的規則把落單代理字元的跳脫換成 U+FFFD；查詢與片段裡的 U+FFFD 能通過 `checkBlogURLSpelling`，正規網址又丟掉查詢與片段，所以整個請求被受理。存下的網址沒有不合格的文字，沒有安全上的後果，但兩個提交入口的規則不一致。同一次實測也確認：重複的 `blog_url` 以後面的值受理（202）、只有 `BLOG_URL` 受理（202）、本文 `null` 回網址訊息，都和 #130 的描述相同；被截斷的 `{"blog_url":"..."`、只有 `{`、只有空白，目前的 `Decode` 都回請求格式的 400。

**第二次審查的測試矩陣實測**（2026-12-20，在 devcontainer 以 Go 1.27.5 與 Python 3.12.16 執行暫時的探測程式，沒有 commit）：審查第二部分的 45 種頂層數字寫法、審查列的其他案例（數字大小、落單代理字元的寫法、JSON 空白、重複名稱）與 spec 範例表的本文，共 110 筆，分別交給照這份 design 寫的 Go 步驟（標準庫的 `json.Decoder`、`json.RawMessage.IsValid` 與 `UseNumber`）與照這份 design 寫的 Python 步驟（`raw_decode` 加上下面幾個決策的修正），兩邊的代碼逐筆相同，也和審查推演的 Go 欄位與「Python 統一後」欄位逐筆相同。同一次實測也確認修訂前的做法會出錯：

| 修訂前的做法 | 本文 | 修訂前的結果 | 這份 design 的結果 |
| --- | --- | --- | --- |
| Go 的第 4 步沒有呼叫 `UseNumber()` | `1e400`、`{"blog_url": 1e400}`、`{"x": 1e400}`、`{"blog_url":` 加 5000 位數的整數 | 都是 2011（`Token` 把數字換成浮點數時溢位） | 依位置 2013、2016、2015、2016 |
| Python 直接以 `decimal.Decimal` 讀數字 | `1e9999999999999999999`、`{"blog_url": -1e-9999999999999999999}` | 拋出 `decimal.InvalidOperation`，路由會變成 500 | 依位置 2013、2015 或 2016 |
| Python 只檢查解析後的 dict | `{"x":"\ud800","x":1}`、`{"x":["\ud800"],"x":1}`、`{"x":{"a":"\ud800","a":1}}` | 2014（落單代理字元在被蓋掉的值裡） | 2017 |
| Python 讀到數字能成立的部分就停 | `1.`、`1e`、`1.e5`、`1e+`、`0.`、`-1e` 等 18 種 | 2012 | 2011，和 Go 相同 |

目前的 Go 程式對這 110 筆本文只分得出「請求格式」與「網址」兩種訊息（還沒有代碼）；查詢含 `\ud800` 的網址、重複或大小寫不同的 `blog_url` 都被受理，和第一次實測相同。

相關的既有決策（`spectra decisions` 查到、都仍有效；這個 change 只取代 `02-accept-regular-jobs-in-job-service` 的一條 Non-Goal 與這個 change 自己的兩條 Non-Goal，見 Decisions 各節的 **Supersedes**）：

- `validate-extraction-blog-url` 的 Non-Goals「不處理 Go 端的 #130」：當時是那個 change 自己的範圍限制，不是拒絕這項工作，所以這個 change 接手。
- `add-go-agent-photo-parser` / 「測試環境按 URL 路徑分流」：Go 比照 Python 去掉 stage 前綴；這個 change 保留這個做法，只在比對前先看完整路徑。
- `add-go-agent-photo-parser` / 「第三輪審查修正（2026-12-01）」：400 依原因分成「請求格式」與「文章網址」兩種訊息。這兩種訊息保留，錯誤代碼加在訊息後面；重複鍵、大小寫不同的鍵、最外層不是物件都屬於請求格式。
- `validate-extraction-blog-url` / 「缺少與不合格分成兩種訊息」：`blog_url` 是 `null` 視同缺少，維持回網址訊息，代碼是 2021。
- `reject-malformed-request-body` / 「以嚴格模式解析請求內容」與「以 UTF-8 嚴格編碼判斷，成對的代理字元照常接受」：Python 把最外層不是物件（含 `null`）與落單代理字元當成格式錯誤，Go 改成一致；那個決策以 `json.loads` 的掛勾在解析時擋下不合格的內容，這個 change 的 Python 修正沿用同一種做法。
- `reject-malformed-request-body` / 「後端版號 patch bump 到 2.1.4」：同類的請求內容修正 bump 後端 patch，這個 change 照做。
- `stream-package-zip-and-ci-followups` / 「打包的非預期失敗改寫固定訊息與錯誤代碼」：錯誤代碼的寫法（列舉、對照表、查說明的函式、訊息後面加全形括號、紀錄帶 `error_code` 與 `error_meaning`）照這個先例。
- `stream-package-zip-and-ci-followups` / 「版號：後端升 patch，其他線不升版」與它的 Non-Goal「**不改 Web**：Web 原樣顯示後端給的 `error`，錯誤代碼跟著訊息一起顯示。…」：在既有的 `error` 字串後面加代碼、API 欄位不變算修正，Web 不改也不升版。
- `expire-and-claim-packages` / 「狀態查詢收斂逾期的打包，錯誤代碼 1004」：打包的 1000 區段還在增加，所以提交請求的代碼從 2000 區段開始。
- `split-go-submit-and-parser` / 「只搬移原文，以宣告為單位」與「測試檔跟著拆，共用的放 helpers_test.go」：#135 的搬移照這兩條做；新的 `submission_error_codes.go` 也照後者配一個 `submission_error_codes_test.go`。
- `split-go-submit-and-parser` / 「Go 版號 bump patch」：這個 change 也 bump patch（1.0.10 → 1.0.11）。
- `02-accept-regular-jobs-in-job-service` / 「任務服務的提交入口比照 Go 的請求規則，但不共用請求案例檔」：仍然有效，這個 change 照它的做法改程式：建立與派送的流程放在 `jobs/submission.py`、路由只做請求檢查與回應、`jobs.api` 不得匯入 `jobs.submission`、`failed` 時訊息的取法、本文 → 網址 → `Idempotency-Key` 的檢查順序、16384 位元組上限與 `blog_url` 的型別檢查。只有其中「不共用請求案例檔」這一點，以及 02 的 Non-Goal「**共用請求案例檔**」，由決策「Go 與 Python 共用提交請求的代碼表與案例檔」取代。

## Goals / Non-Goals

**Goals:**

- 讀文章時，桌面版與手機版的最終網址只要和提交的網址是同一篇（不論是四種寫法的哪一種），就視為同一篇；`mainFrame` 仍只接受 `/PostView.naver`。
- stage 名稱是 `api` 時，`/api/photos/agent` 與 `/api/api/photos/agent` 都受理。
- 本文必須是 JSON 物件，任何一層物件的成員名稱都不能重複，最外層只能有一個名稱完全是小寫 `blog_url` 的成員；重複、大小寫不同、其他成員、最外層不是物件（含 `null`）都回請求格式的 400。
- 405 回應帶 `Allow: POST`。
- `main.go` 的兩個測試原文搬到新的 `main_test.go`，搬移前後的測試名稱清單相同。
- backend-go 版號 1.0.10 → 1.0.11，README 與 CLAUDE.md 跟著更新。
- 任務服務的一般提交入口也拒絕任何一層物件裡重複的成員名稱（值相同或不同都算），回請求格式的 400，和 Go 的新規則一致。
- 兩個提交入口的每一個 400 都帶錯誤代碼（`SubmissionRequestErrorCode`，2001–2041），同一個請求在兩邊得到同一個代碼（已知差異除外，見 Decisions）；代碼表與判斷順序寫在 `photo-jobs` spec，`contracts/job/submission_request_errors.json` 是兩邊測試讀取的機器可讀版本。
- Go 和 Python 一樣拒絕本文任何位置的落單代理字元跳脫（代碼 2017）。
- 後端（Python）版號以開 PR 當時 `main` 上的版號 bump patch，`uv.lock` 跟著更新；後端的 README、兩份 `docs/` 說明與 CLAUDE.md 跟著更新。

**Non-Goals:**

- （已被決定『Python 任務服務的 POST /api/photos 也拒絕重複的成員名稱』取代）Python 的同類問題（任務服務的 `POST /api/photos` 接受重複的 `blog_url`、`router.extract_route_info` 在 stage 叫 `api` 時裁錯路徑）不在這個 change；要修時另開 change。
- `router.extract_route_info` 在 stage 叫 `api` 時裁掉 `/api`（只影響 404 訊息裡的路徑文字，路由靠 `routeKey`）不在這個 change。
- 不改打包服務 `POST /api/packages` 的本文檢查與錯誤訊息：重複的鍵照舊以最後一個為準，400 不帶錯誤代碼（理由見「Python 任務服務的 POST /api/photos 也拒絕重複的成員名稱」）。
- 不改文章網址規則本身（`photo-jobs` 的「Photo jobs accept only single Naver blog article URLs」與 `contracts/job/blog_urls.json` 不變），也不改 `NormalizeBlogURL` 的輸出與錯誤文字；網址的細部原因不另外分代碼，都是 2022。
- 不改 base64 本文的處理（Python 一律拒絕，代碼是 2003；Go 解得開就照常處理，解不開是 2003，編碼或解碼後是空的是 2001、過大是 2002，見「共用案例檔只放兩邊結果相同的請求」）、16 KiB 上限，以及 `Idempotency-Key` 接受與拒絕的規則；這次只替它們加上代碼。
- （已被決定『共用案例檔只放兩邊結果相同的請求』取代）不建立 Go 與 Python 共用的請求案例檔。
- 不改 Web：回應不新增欄位，Web 原樣顯示 `error`，代碼跟著訊息一起顯示；Web 不升版。
- 擷取 worker 把網址不合格的一般任務標成失敗時，結果裡的「請貼上單篇 Naver 部落格文章的網址。」不帶代碼：那不是提交的 400。
- #135 只搬那兩個測試，不改內容、不改名、不搬其他測試。

## Decisions

### 文章識別與提交入口共用同一段判斷

把 `NormalizeBlogURL` 裡「從已解析的網址取出部落格 ID 與文章編號」的那一段（路徑不得含 `%2F`、`%5C`、反斜線，四種寫法的分支，以及 `blogIDPattern`、`postIDPattern`、文章編號不能全是 0 的檢查）抽成 `http.go` 的新函式，例如 `postIdentityFromArticleURL(parsed *url.URL) (postIdentity, error)`，回傳的錯誤文字與現在 `NormalizeBlogURL` 回的相同。`NormalizeBlogURL` 仍先做 `checkBlogURLSpelling`、HTTPS、主機、帳號與連接埠的檢查，再呼叫它，最後由識別資料組出正規網址；`article.go` 的 `articleIdentityFromURL` 改成呼叫它並把錯誤轉成 `false`，`samePostURL`、`articleIdentityFromString` 與 `parser.go` 的呼叫端都不用改。

- 理由：#130 建議的做法；兩個地方用同一段程式，之後規則再改也不會只改一邊。函式放在 `http.go`，因為 `blogIDPattern`、`postIDPattern` 本來就在那裡，`article.go` 已經依賴它們。
- `postIdentity` 型別留在 `article.go`。
- `findMatchingMainFrame` 另外要求 `mainFrame` 的路徑完全是 `/PostView.naver`，這個限制保留：內嵌頁只有這一種寫法，放寬沒有好處。
- 新函式比舊的 `articleIdentityFromURL` 多兩個條件：路徑必須以 `/` 開頭、不能含 `%2F` 與 `%5C`。HTTP 回應的最終網址路徑一定以 `/` 開頭，帶 `%2F` 的最終網址也本來就不該當成同一篇，所以不會讓原本能讀的文章變成讀不到。
- 除了經過整個解析器的情境測試，另外在 `article_test.go` 加一個小表格直接測 `articleIdentityFromURL`：四種寫法的同一篇與不同篇、路徑含 `%2F`、查詢裡重複的 `logNo`。
- 考慮過的做法：只在 `articleIdentityFromURL` 補上 `PostView.nhn` 與 `?logNo=` 兩個分支。沒採用，因為兩份規則還是會各自演變，#130 要的正是共用。

### 先比對完整路徑，再去掉 stage 前綴

`Submitter.Handle` 的路徑檢查改成：原始路徑（`RawPath`）完全等於 `agentPhotoPath` 就符合；不符合時才用 `requestPathWithoutStage` 去掉 stage 前綴再比對一次。可以寫成一個小函式（例如 `matchesAgentPhotoPath(request)`），`requestPathWithoutStage` 本身不改。

- 理由：#130 建議的做法，改動最小；stage 叫 `api` 時，`/api/photos/agent` 與 `/api/api/photos/agent` 都受理，stage 叫 `test` 時行為完全不變。
- `/photos/agent` 在 stage 叫 `api` 時仍是 404：去掉前綴後是 `/photos/agent`，與 `agentPhotoPath` 不同。

### 逐一讀取本文的成員，只接受一個小寫 blog_url

（2026-12-20 依錯誤代碼方案修訂：原本以同一個 `json.Decoder` 的 `Token` 從頭讀到尾、所有問題都歸在「請求本文格式錯誤」，現在改成先讀出完整的第一個值，再逐一讀成員，每一類問題各有代碼。同一天依第二次審查再修訂：第 3 步改用標準庫的 `IsValid` 判斷落單代理字元，第 4 步的 `json.Decoder` 先呼叫 `UseNumber()`。）

`parseSubmissionRequest` 不再用 `DisallowUnknownFields` 加 `Decode` 一次解完。本文通過大小與 base64 的檢查之後，依下面的步驟處理，每一步失敗就回那一步的代碼（代碼見「提交請求的錯誤代碼從 2001 起，以十位數分組」，順序見「兩個後端用同一個判斷順序」）：

1. 以 `json.Decoder` 把第一個 JSON 值讀成 `json.RawMessage`。`Decode` 回傳**任何**錯誤都是 2011（`BODY_NOT_JSON`），包括 `io.EOF`（只有空白的本文）與 `io.ErrUnexpectedEOF`（被截斷的本文，例如只有 `{`、`{"blog_url":"..."` 少了 `}`）。
2. 第一個值後面只能有 JSON 空白（只有空格、`\t`、`\n`、`\r`，`json.Decoder` 本來就只略過這四個字元）：再呼叫一次 `Decode`，結果必須是 `io.EOF`；不是就是 2012（`BODY_TRAILING_DATA`）。
3. 以標準庫判斷落單代理字元：`!raw.IsValid(jsontext.AllowDuplicateNames(true))` 就是 2017（`TEXT_NOT_ENCODABLE`），見「Go 也拒絕落單代理字元的跳脫」。
   - `IsValid` 預設會檢查每個字串（成員名稱與值）的跳脫解出來是不是合格的文字；加上 `AllowDuplicateNames(true)` 之後，重複的名稱不算失敗，留給第 4 步給 2014。
   - 第 1 步已確認語法正確，所以這裡失敗只有兩種原因：落單代理字元的跳脫（大寫的十六進位也算，例如 `\uD800`；順序顛倒的一對 `\ude00\ud83d` 也是），或字串裡的位元組不是合格的 UTF-8。後者只有 base64 解碼後的本文會有，base64 不放進共用案例。
   - 跳脫的反斜線後面接文字不算跳脫：`{"x":"\\ud800"}` 是反斜線加上文字 `ud800`，通過這一步，最後是 2015。
   - `json.RawMessage` 在 Go 1.27 有 `IsValid` 方法，`encoding/json/jsontext` 不必另外開實驗旗標；2026-12-20 在 devcontainer 編譯並實測過。
4. 以新的 `json.Decoder` 對這個 `RawMessage` 逐一讀 token，讀第一個 token 之前先呼叫 `UseNumber()`。沒有它，`Token` 會把數字換成浮點數，`1e400` 這類溢位的數字會回錯誤而變成 2011（見 Context 的實測）；開了之後數字以 `json.Number` 的原文回傳，大小不影響結果。
   - 第一個 token 不是 `{`（`null`、陣列、字串、數字、布林）就是 2013（`BODY_NOT_OBJECT`）。
   - 走完整個值，每一層物件各自記住已出現的成員名稱（以堆疊保存）；同一個物件裡名稱出現第二次就記下 2014（`MEMBER_NAME_REPEATED`）。內層物件也要檢查，例如 `{"x": {"a": 1, "a": 2}}`。
   - 最外層的成員名稱不是逐字的 `blog_url`（包括 `BLOG_URL`、`Blog_Url`）就記下 2015（`MEMBER_NOT_ALLOWED`）。
   - 最外層 `blog_url` 的值不是字串也不是 `null`（數字、布林、陣列、物件）就記下 2016（`BLOG_URL_NOT_STRING`）；字串照常取出；`null` 視同沒有帶。
   - 只有讀到對應的 `}` 才算物件結束。`Token` 回傳**任何**錯誤（包括 `io.EOF`）都算 2011，不能當成「讀完了」；步驟 1 已確認語法正確，所以這條規則只是防止寫錯時把壞掉的本文當成合格。
   - 走完之後依「兩個後端用同一個判斷順序」挑出記下的第一個代碼，所以問題出現在本文的哪個位置不影響結果。
5. 記下 `blog_url` 有沒有出現：沒有出現或值是 `null` 是 2021（`BLOG_URL_MISSING`）；是字串就交給 `NormalizeBlogURL`，不合格（包括空字串與超過 2048 位元組）是 2022（`BLOG_URL_INVALID`）。
6. `Idempotency-Key`：見「每個提交的 400 在訊息後面加錯誤代碼，紀錄帶 error_code 與 error_meaning」裡 Go 要對齊 Python 的部分。

- `submissionRequest` 型別保留（`helpers_test.go` 用它組請求本文，也說明本文的形狀），解析完填進它的 `BlogURL`。
- `parseSubmissionRequest` 回傳的錯誤帶著代碼（例如新的錯誤型別，或讓 `articleURLError` 與請求格式的錯誤都實作同一個取得代碼的方法），`submissionRejectionMessage` 依代碼組出訊息。紀錄的 `detail` 沿用既有的文字；新的情況（重複、大小寫不同、最外層不是物件、落單代理字元）各自寫一句白話的 `detail`，不含使用者送來的內容。
- 考慮過的做法：
  - 第 3 步手寫掃描 `\u` 跳脫（第一次修訂的做法）：容易漏掉跳脫的反斜線（`{"x":"\\ud800"}` 應該是 2015）、大寫的十六進位與順序顛倒的一對（審查 🟡5）。標準庫的 `IsValid` 和 `Token` 用同一套字串規則，不必另外維護一份。
  - 只用 `Token` 從頭讀到尾（修訂前的做法）：要在每一步分辨語法錯誤與多餘資料，`Token` 對合法 JSON 的前半段只回 `io.EOF`，容易寫成把截斷的本文當成讀完（審查 🟡1）。先讀成 `RawMessage` 讓語法與多餘資料各自只有一個判斷點。
  - 改用 Go 1.27 標準函式庫的 `encoding/json/v2`。在 devcontainer 實測，它預設拒絕重複的成員名稱、比對名稱分大小寫，加上 `RejectUnknownMembers(true)` 也拒絕其他成員；但最外層是 `null` 時仍解成空結構、不回錯誤，還是要另外檢查，多餘資料也會和其他錯誤混成同一種錯誤，無法對應到不同的代碼。Go 1.27 的 `encoding/json` 本身已由 v2 實作，所以這裡比較的是同一套實作的兩種 API，不是兩套函式庫；選擇 v1 的 API 是因為它的 `Token` 能讓每一類問題落在自己的判斷點。

### 405 回應帶 Allow: POST

方法不是 POST 時，照舊以 `reject` 回 405 與固定說明、寫 `submit_rejected`（`reason` 是 `method_not_allowed`），再在這個回應的標頭加上 `allow: POST`。標頭名稱比照同一個回應裡的 `content-type` 用小寫（HTTP 標頭名稱不分大小寫）；只有 405 帶這個標頭，其他回應不變。405 不是 400，不帶錯誤代碼。

### main.go 的兩個測試原文搬到 main_test.go

新增 `apps/backend-go/main_test.go`，把 `TestRuntimeHandlerWiresParserSetupFailureIntoSubmitter`（連同它上方的 `spectra-scenario` 註解）與 `TestLambdaHandlerDirectErrorsUsePlainLanguage` 從 `http_test.go` 原文剪下貼上，只調整兩個檔案的 `import`。兩個測試用到的 `countingParser`、`newFakeJobService`、`fakeDispatcher`、`requirePlainLanguage` 都在 `helpers_test.go`，`workerWithProductionParser` 是正式程式 `worker.go` 的函式，都不在 `http_test.go`，不必跟著搬。

- 理由：沿用 `split-go-submit-and-parser` 的「只搬移原文，以宣告為單位」與「測試檔跟著拆，共用的放 helpers_test.go」。
- 這一項排在其他改動之前、單獨完成並驗收：搬移前後在 `apps/backend-go` 執行 `go test -list '.*' .`，去掉最後一行的套件結果（`ok` 那一行含執行時間，每次都不同）之後，排序後的測試名稱必須完全相同（propose 時的基準是 170 個測試，名稱沒有重複）。先搬再加新測試，比對才不會被這個 change 新增的測試干擾。
- 封存時：搬過去的測試帶著 `backend-ai-photo-parser / Reject submissions while the parser is not configured` 的標註，封存後要和 `main` 原本的 `@trace` 清單取聯集，並確認 tests 清單有 `apps/backend-go/main_test.go`（見 tasks 的提醒）。

### backend-go bump patch 到 1.0.11

`apps/backend-go/VERSION` 從 1.0.10 改成 1.0.11。這個 change 會拒絕幾種以前受理的請求（重複或大小寫不同的 `blog_url`、查詢或片段含落單代理字元的網址），並在 400 的訊息後面加上代碼，但 Web 只送一個小寫的 `blog_url`、原樣顯示 `error`，API 欄位不變；其餘是修正錯誤行為，所以照 #130、`split-go-submit-and-parser` / 「Go 版號 bump patch」與 `stream-package-zip-and-ci-followups` / 「版號：後端升 patch，其他線不升版」的先例 bump patch。

### Python 任務服務的 POST /api/photos 也拒絕重複的成員名稱

**Supersedes**: fix-go-submission-edge-cases / （已被決定『Python 任務服務的 POST /api/photos 也拒絕重複的成員名稱』取代）Python 的同類問題（任務服務的 `POST /api/photos` 接受重複的 `blog_url`、`router.extract_route_info` 在 stage 叫 `api` 時裁錯路徑）不在這個 change；要修時另開 change。

使用者 2026-12-20 決定把 Python 的重複 `blog_url` 併進這個 change（原本的 Non-Goal 只保留 `router.extract_route_info` 那一半，見 Non-Goals 的第二條）。同一天採用錯誤代碼方案後，介面從「布林選項、不合格回 `None`」修訂成「回報不合格的原因」，路由才能依原因給代碼。做法：

- `request_body.py` 新增會回報原因的檢查函式，例如 `inspect_request_body(event, *, reject_duplicate_member_names=False, numbers_as_decimal=False) -> RequestBodyInspection`：
  - `RequestBodyInspection` 是不可變的結果，兩個欄位：`body`（合格時是 dict，否則 `None`）與 `problem`（合格時是 `None`，否則是新的列舉 `RequestBodyProblem` 的一個成員）。
  - `RequestBodyProblem` 的五個成員：
    - `NOT_JSON`：第一個 JSON 值的語法不對，含 `NaN`、`Infinity`、`-Infinity`、只有空白、解析器拒絕的巢狀深度、寫到小數點或指數就結束的頂層數字；`numbers_as_decimal` 關閉時也含溢位成無限大的數字與超過 4300 位數的整數。
    - `TRAILING_DATA`：第一個值後面還有 JSON 空白以外的資料。
    - `TEXT_NOT_ENCODABLE`：任何字串含落單代理字元。
    - `NOT_OBJECT`：最外層不是物件。
    - `MEMBER_NAME_REPEATED`：開啟 `reject_duplicate_member_names` 時，任何一層物件有重複的成員名稱。
  - 不看 `isBase64Encoded`，和現在的 `read_request_body` 相同。第一次修訂的設計有 `BASE64_ENCODED`，但它會讓 `read_request_body` 對標成 base64 的空本文改回 `None`（現在是 `{}`），所以拿掉（審查 🟢6）。被標成 base64 的非空本文照舊被拒絕，因為 base64 文字不可能是 JSON 物件（結果是 `NOT_JSON`、`TRAILING_DATA` 或 `NOT_OBJECT`，例如 `0123` 只讀得到開頭的 `0`，後面是多餘資料）；任務服務的路由在呼叫它之前，就以 2003 拒絕所有標成 base64 的本文。
  - 檢查順序和「兩個後端用同一個判斷順序」相同：
    1. 以 `json.decoder.WHITESPACE` 略過開頭的 JSON 空白。JSON 空白只有空格、`\t`、`\n`、`\r`；不用 `str.strip`、`lstrip` 或 `isspace`，它們也會略過 U+000B、U+000C、U+00A0、U+3000，和 Go 不同（審查 🟢7）。
    2. 以 `json.JSONDecoder.raw_decode` 從那個位置讀第一個值，失敗是 `NOT_JSON`。
    3. 以和 Go 相同的貪婪規則再量一次頂層數字，比讀到的長就是 `NOT_JSON`，見「頂層數字寫到一半時兩邊都回 2011」。
    4. 再以 `json.decoder.WHITESPACE` 確認後面只剩 JSON 空白，否則是 `TRAILING_DATA`。
    5. 找落單代理字元（`TEXT_NOT_ENCODABLE`）：檢查解析後的值，並看掛勾有沒有記下「被蓋掉的值裡有落單代理字元」（見下一點）。
    6. 最外層不是物件是 `NOT_OBJECT`。
    7. 最後才看重複的名稱（`MEMBER_NAME_REPEATED`）。
  - 重複名稱的掛勾：`object_pairs_hook` 自己組 dict，同名時以後面的值為準（和現在相同），並記下「看過重複的名稱」，不拋例外。開啟 `reject_duplicate_member_names` 時，掛勾也對被後面蓋掉的值呼叫 `_contains_unencodable_text`，有落單代理字元就記下來，所以 `{"x": "\ud800", "x": 1}` 是 `TEXT_NOT_ENCODABLE`（2017），不是 `MEMBER_NAME_REPEATED`（審查 🔴3）。被蓋掉的名稱和留下的名稱相同，留在 dict 裡照常被檢查。沒有開啟時不檢查被蓋掉的值，和現在相同。
  - `parse_constant` 照舊對 `NaN`、`Infinity`、`-Infinity` 拋例外。解析時拋出的 `ValueError`（含 `json.JSONDecodeError`）與 `RecursionError` 都是 `NOT_JSON`。
  - `numbers_as_decimal` 開啟時，`parse_float` 與 `parse_int` 都用不會失敗的函式，見「Python 的任務服務路由把數字讀成精確的十進位數」。
  - 事件的 `body` 本身就是 dict（只有手動組出的事件）時照舊直接採用，照舊檢查落單代理字元；dict 不可能有重複的鍵。沒有 `body`、`body` 是 `null` 或空字串，以及其他型別，照舊當成空物件。
- `read_request_body(event)` 的簽章不變，改成呼叫 `inspect_request_body(event)`（兩個選項都關閉）並回傳它的 `body`。它對每一個事件回傳的值（同一個 dict 或 `None`）都和現在相同，包括標成 base64 的事件：
  - 兩個選項關閉時，`raw_decode` 加上前後的 JSON 空白檢查，就是 `json.loads` 做的事。
  - 新增的頂層數字檢查只會把原因從 `TRAILING_DATA` 改成 `NOT_JSON`，兩者都回 `None`。
  - 檢查的先後順序和現在不同，但任何一項不合格都回 `None`。
  - 不同的只有呼叫端可以另外取得不合格的原因。打包服務的 `POST /api/packages` 照舊呼叫它。
- `routes/jobs.py` 的 `_read_submitted_blog_url` 改呼叫 `inspect_request_body(event, reject_duplicate_member_names=True, numbers_as_decimal=True)`，把 `problem` 對應成代碼：`NOT_JSON` → 2011、`TRAILING_DATA` → 2012、`TEXT_NOT_ENCODABLE` → 2017、`NOT_OBJECT` → 2013、`MEMBER_NAME_REPEATED` → 2014（路由在呼叫它之前，已經以 2003 拒絕被標成 base64 的本文）。之後的成員檢查各自給 2015、2016，網址給 2021、2022，`_read_job_id` 的兩種失敗給 2031、2032。
- 模組說明（目前寫「兩條路由共用」）、`_read_submitted_blog_url` 的 docstring 與新函式、新參數、新列舉成員各自用正體中文寫明意思。

**其他重複的鍵要不要一起拒絕**：任務服務的 `POST /api/photos` 拒絕任何一層物件裡任何重複的成員名稱，不只限 `blog_url`。掛勾只需要一條規則、不必知道欄位名稱，也和 Go 的新規則得到相同的判斷；有了代碼之後，`{"x": {"a": 1, "a": 2}}` 這類本文兩邊都是 2014，不會一邊 2014、一邊 2015。

**打包服務 `POST /api/packages` 不開啟**：

- 使用者給的範圍只有重複的 `blog_url` 與提交的 400。
- Go 沒有對應的打包路由，沒有「和 Go 一致」的需要。
- 改打包路由要一併修改 `backend-image-packaging` 的規格，另一條線（打包可靠性 #195）也在改打包。
- 之後要讓打包也拒絕重複的鍵，只要在 `routes/packages.py` 改用 `inspect_request_body` 並開啟同一個選項，另開 change 改規格。

**考慮過的做法**：

- 讓 `read_request_body` 一律拒絕重複的名稱（兩條路由都適用）：沒採用，理由同上。
- 修訂前的介面 `read_request_body(event, *, reject_duplicate_member_names=False)`、不合格回 `None`：沒採用，路由分不出是哪一種問題，給不了代碼。
- 讓 `inspect_request_body` 也回報 `BASE64_ENCODED`（第一次修訂的做法）：沒採用，理由見上面「不看 `isBase64Encoded`」那一點。
- 在 `routes/jobs.py` 另外用 `object_pairs_hook` 再解析一次本文文字：沒採用，同一份本文要解析兩次，嚴格解析的規則也會分散在兩個地方。

### Python 的任務服務路由把數字讀成精確的十進位數

（2026-12-20 依第二次審查修訂：原本直接用 `decimal.Decimal`，指數太大時會拋出例外而變成 500。）

`POST /api/photos` 開啟 `numbers_as_decimal`：`parse_float` 與 `parse_int` 都用同一個不會失敗的函式（例如 `_read_number_exactly(text)`）。它先以 `decimal.Decimal(text)` 讀成精確的十進位數；`Decimal` 拋出 `decimal.DecimalException`（實測是它的子類別 `InvalidOperation`）時，回傳一個「無法表示的數字」標記物件（例如模組裡唯一的 `_UnrepresentableNumber` 實例），不讓例外跑出解析器。所以數字不會因為溢位（`1e400`）、位數太多（Python 的 `int` 對超過 4300 位數的整數字串拋例外）或指數太大而讓解析失敗。

- 理由：Go 的第 4 步開了 `UseNumber()`，數字以原文讀進來，所以 `{"blog_url": 1e400}` 在 Go 是 2016、`{"x": 1e400}` 是 2015、`1e400` 是 2013。Python 若在解析時拒絕，同一份本文會變成 2011。這條路由的本文只能有字串或 `null` 的 `blog_url`，任何數字最後都會被拒絕，所以這個讀法只影響代碼，不會讓不合格的本文通過。
- `Decimal` 的門檻（2026-12-20 在 devcontainer 的 Python 3.12.16 實測）：指數的絕對值到 999999999999999999 都讀得進來；`1e9999999999999999999` 與 `-1e-9999999999999999999` 拋 `InvalidOperation`。`InvalidOperation` 的繼承鏈是 `DecimalException → ArithmeticError`，不是 `ValueError`；`job_service_app.lambda_handler` 與路由都沒有最外層的例外處理，沒接住就是 500（審查 🔴2）。
- 標記物件不能是 `str` 的子類別：路由以 `isinstance(value, str)` 判斷 `blog_url` 是不是字串，標記是字串的話會被當成網址而變成 2022。它也不是 dict，所以本文只有這一個問題時，在最外層是 2013、在 `blog_url` 是 2016、在其他成員是 2015，和 Go 相同；本文同時有其他問題時，代碼依判斷順序決定（例如 `{"blog_url": 1e9999999999999999999, "x": 1}` 是 2015）。
- 不把 `DecimalException` 歸成 `NOT_JSON`：那會變成 2011，和 Go 不同。
- 標記物件只留在解析後的 dict 裡，這次請求一定被拒絕（代碼依判斷順序決定），不會寫進紀錄、回應或任務。
- 打包路由照舊拒絕 `1e400`（`backend-api-routes` 的範例表不變），因為它的 `indices` 需要整數。

### 後端（Python）以開 PR 當時 main 的版號 bump patch

Python 這次是修正錯誤行為，照根目錄 CLAUDE.md 的規則與 `reject-malformed-request-body` / 「後端版號 patch bump 到 2.1.4」、`stream-package-zip-and-ci-followups` / 「版號：後端升 patch，其他線不升版」的先例 bump patch，和 Go 的 1.0.11 在同一個 PR。錯誤代碼只加在既有的 `error` 字串後面，API 欄位不變，仍算 patch。

- **基準**：開 PR 當時 `main` 上 `apps/backend/pyproject.toml` 的版號。2026-12-20 量測（`git fetch` 後讀 `origin/main`，commit `dce23dc`）是 3.0.7，所以目前預期是 3.0.8。
- **另一條線先合併時**：打包可靠性（#195）也會 bump 後端，預計是 minor。它先合併時，把這個分支 rebase 到新的 `main`，`pyproject.toml` 與 `uv.lock` 的衝突一律先取 `main` 的內容，再從那個版號重新 bump patch（例如 3.1.0 → 3.1.1）。
- **改版號的指令**：一律在 devcontainer 裡的 `apps/backend` 執行 `uv version --bump patch`，它會同時更新 `uv.lock` 記錄的專案版號；不手動改 `pyproject.toml`。不在主機上執行：`uv version` 預設會更新鎖定檔並同步環境，在主機上會動到 `apps/backend/.venv`；加 `--no-sync` 也不行，因為它隱含 `--frozen`，不會更新 `uv.lock`。
- **確認**：
  - `tests/test_build_config_versions.py` 確認兩邊的版號相同。
  - 新版號要比最新的 `backend-v*` tag 新，見根目錄 CLAUDE.md 的「版號管理與發布流程」。

### 提交請求的錯誤代碼從 2001 起，以十位數分組

新增 `SubmissionRequestErrorCode`，兩個後端的成員名稱、數值與說明完全相同；某一邊不會產生的代碼也照樣定義，註解寫明「Go 不會產生」或「Python 不會產生」：

| 數值 | 成員名稱 | 說明（`error_meaning`） | 訊息 | 哪邊會產生 |
| --- | --- | --- | --- | --- |
| 2001 | `BODY_MISSING` | 沒有請求本文，或本文是空的 | 請求格式 | 兩邊 |
| 2002 | `BODY_TOO_LARGE` | 請求本文超過 16384 位元組 | 請求格式 | 兩邊 |
| 2003 | `BODY_BASE64_UNUSABLE` | 請求本文以 base64 送來，無法使用 | 請求格式 | 兩邊（條件不同，見「共用案例檔只放兩邊結果相同的請求」） |
| 2011 | `BODY_NOT_JSON` | 請求本文不是合法的 JSON | 請求格式 | 兩邊 |
| 2012 | `BODY_TRAILING_DATA` | JSON 後面還有多餘的資料 | 請求格式 | 兩邊 |
| 2013 | `BODY_NOT_OBJECT` | 請求本文最外層不是 JSON 物件 | 請求格式 | 兩邊 |
| 2014 | `MEMBER_NAME_REPEATED` | 同一個物件裡有重複的成員名稱 | 請求格式 | 兩邊 |
| 2015 | `MEMBER_NOT_ALLOWED` | 有 blog_url 以外的成員 | 請求格式 | 兩邊 |
| 2016 | `BLOG_URL_NOT_STRING` | blog_url 不是字串也不是 null | 請求格式 | 兩邊 |
| 2017 | `TEXT_NOT_ENCODABLE` | 請求本文含有無法以 UTF-8 表示的文字 | 請求格式 | 兩邊 |
| 2021 | `BLOG_URL_MISSING` | 沒有帶文章網址 | 網址 | 兩邊 |
| 2022 | `BLOG_URL_INVALID` | 文章網址不是單篇 Naver 部落格文章 | 網址 | 兩邊 |
| 2031 | `IDEMPOTENCY_KEY_MISSING_OR_REPEATED` | 沒有剛好一個 Idempotency-Key 標頭 | 請求格式 | 兩邊 |
| 2032 | `IDEMPOTENCY_KEY_NOT_UUID` | Idempotency-Key 不是標準寫法的 UUID | 請求格式 | 兩邊 |
| 2041 | `EVENT_VERSION_UNSUPPORTED` | API Gateway 的事件版本不是 2.0 | 請求格式 | 只有 Go |

「請求格式」是「這次送出的內容無法處理，請重新整理頁面後再試一次。」，「網址」是「請貼上單篇 Naver 部落格文章的網址。」。

- **數值範圍**：從 2000 區段開始，千位數一看就知道是哪一塊（1xxx 打包、2xxx 提交請求），使用者回報「錯誤代碼 2015」時不必再問是哪個操作；打包的 1000 區段還在增加（`expire-and-claim-packages` 的 1004），從 1100 這類鄰近數字開始會擠到它。
- **十位數分組**：200x 本文、201x JSON 內容、202x 網址、203x `Idempotency-Key`、204x 事件。每組都留了空號，之後新增不必改既有的數值；既有的數值不能改，因為它們會出現在使用者的回報與紀錄裡。
- **2000 留空不用**：打包的 1000 是「其他非預期的錯誤」，提交請求的 400 都是明確的分類，沒有「其他」；先不佔用。
- **網址與 `Idempotency-Key` 也給代碼**：規則因此單純，「每一個提交的 400 都有代碼」，看到沒有代碼的 400 就知道不是提交入口回的。2021 與 2022 分開有用：Web 送出前已經用 `blog_urls.json` 同一套規則檢查網址，所以 2021 多半是用戶端程式有問題，2022 才是規則不一致或不是 Web 的用戶端。網址的細部原因不再細分：Python 的 `normalize_blog_url` 只回 `None`，細分要改共用網址規則的實作；Go 繼續把細節寫在 `detail`。
- **程式的位置**：
  - Python：新模組 `apps/backend/src/submission_request_errors.py`（只匯入標準函式庫），放 `SubmissionRequestErrorCode`（`IntEnum`，成員名稱大寫底線）、`SUBMISSION_REQUEST_ERROR_MEANINGS`（以數值為鍵的說明對照表）與 `submission_request_error_meaning(code_value)`；查不到時回「未知的錯誤代碼」，比照 `packager/error_codes.py` 的 `packaging_error_meaning` 與 `UNKNOWN_ERROR_CODE_MEANING`（可以直接重用那個常數，或在新模組定義同一句，實作時擇一並在模組說明寫明）。
  - Go：新檔 `apps/backend-go/submission_error_codes.go`，具名整數型別 `SubmissionRequestErrorCode`，常數名稱是型別名稱加成員名稱的 PascalCase（例如 `SubmissionRequestErrorCodeBodyMissing`），比照 `JobServiceOperationCreate` 的寫法；說明對照表與 `SubmissionRequestErrorMeaning(value)`，查不到回「未知的錯誤代碼」。每個常數、對照表與函式各自一則正體中文註解。`apps/backend-go/CLAUDE.md` 的正式檔數從 13 改成 14。
- 考慮過的做法：網址的 400 只在紀錄帶代碼、訊息不加。沒採用，規則會變成「有些 400 訊息有代碼、有些沒有」。

### 每個提交的 400 在訊息後面加錯誤代碼，紀錄帶 error_code 與 error_meaning

- **回應**：`error` 是原本的訊息加上「（錯誤代碼：N）」，例如「這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2015）」，寫法和打包的 `f"{_PACKAGING_FAILED_MESSAGE}（錯誤代碼：{error_code_value}）"` 相同。訊息常數本身不改：Python 的 `BLOG_URL_REJECTED_MESSAGE` 也用在擷取 worker 把任務標成失敗的結果，所以由路由組出帶代碼的訊息；Go 由 `submissionRejectionMessage` 依代碼組出，事件版本的 400 也帶 2041。回應不新增欄位，Web 不用改。
- **紀錄**：每個 HTTP 400 的 `submit_rejected` 多帶 `error_code`（JSON 整數）與 `error_meaning`（說明文字），`reason` 照舊是 `invalid_request`（Go 的事件版本是 `unsupported_event_version`）；Go 保留既有的 `detail`。欄位名稱沿用 `error_code`：它在 `dispatch_failure` 與 `job_service_call` 裡是 AWS 的錯誤代碼字串，但打包已經在同一個日誌群組讓 `package_failed` 的 `error_code` 是整數，查詢都先依 `event` 篩選。409、503、404、405 不帶這兩個欄位。
- **Python 的紀錄函式**：`routes/jobs.py` 的 `_log_submit_rejected` 與 `_rejected_response` 現在把額外欄位標成 `**fields: str`；`error_code` 是整數，所以改成 `**fields: str | int`，docstring 跟著寫明（審查 🟢8）。
- **Go 要對齊 Python 的細節**：`uniqueHeaderValue` 現在把「標頭數量不是 1」與「值去掉空白後是空的」混成同一個失敗；改成數量不是 1 是 2031、只有一個但值是空的或只有空白是 2032（Python 把只有空白的值去掉空白後交給 UUID 檢查，所以是 2032）。接受與拒絕的結果不變，只有代碼的分類。
- 考慮過的做法：回應新增 `error_code` 欄位。沒採用，Web 只讀 `error`（`apps/web/src/lib/api/client.ts` 的 `extractServerError`），加欄位對使用者沒有差別；之後若要讓 Web 依代碼顯示翻譯過的訊息，再新增欄位並 bump Web。

### 兩個後端用同一個判斷順序

一個請求有好幾個問題時，回第一個符合的代碼。順序：

1. （只有 Go）事件版本不是 `2.0` → 2041。
2. 本文本身：Python 依序是 base64 → 2003、沒有本文或空字串 → 2001、含無法以 UTF-8 編碼的字元（落單的代理字元本身，不是跳脫）→ 2017、超過 16384 位元組 → 2002；Go 是 base64 的長度與解碼（空的 → 2001、過大 → 2002、解不開 → 2003）或非 base64 的長度（空的 → 2001、過大 → 2002）。
3. 第一個 JSON 值的語法 → 2011，包括寫到小數點、`e`、`E` 或指數的正負號就結束的數字（見「頂層數字寫到一半時兩邊都回 2011」）。開頭與結尾的 JSON 空白只有空格、`\t`、`\n`、`\r`。
4. 第一個值後面的多餘資料 → 2012。
5. 任何字串裡的落單代理字元跳脫 → 2017，包括被重複名稱蓋掉的值裡的字串。
6. 最外層不是物件 → 2013。
7. 任何一層物件有重複的成員名稱 → 2014。
8. 最外層有 `blog_url` 以外的成員 → 2015。
9. `blog_url` 不是字串也不是 `null` → 2016。
10. 沒有 `blog_url` 或值是 `null` → 2021；字串不合格 → 2022。
11. `Idempotency-Key` 的數量 → 2031；值不是標準寫法的 UUID → 2032。

- 文章網址排在 `Idempotency-Key` 之前，沿用兩邊既有的順序（`routes/jobs.py` 的 `_parse_submission_request`）。
- **修訂**：使用者核准的提案把 2017 排在 2016 之後（只有 Python 會產生），理由是讓 `{"x":"\ud800"}`、`{"\ud800":1}` 兩邊都得到 2015。Go 改成也拒絕落單代理字元的跳脫之後，這個理由不在了，而且排在後面會產生新的不一致：Go 在讀成員時把跳脫換成 U+FFFD，`{"\ud800":1,"\udc00":2}` 在 Go 是兩個相同的名稱（2014），在 Python 是兩個不同的名稱（2015）。所以 2017 移到語法與多餘資料之後、其他成員檢查之前，重複名稱的比對只會遇到合格的文字。
- Go 走完整個本文、記下各類問題後依這個順序挑第一個；Python 依同樣的順序逐項檢查。Python 要做到「2017 排在 2014 前面」，必須在掛勾裡檢查被蓋掉的值（見「Python 任務服務的 POST /api/photos 也拒絕重複的成員名稱」）；Go 的第 3 步看的是整個第一個值的原文，本來就包含被蓋掉的值。
- 考慮過的做法：依問題在本文出現的位置決定代碼。沒採用，兩邊的讀法不同（Python 先解析整份、Go 逐 token），依位置會讓同一份本文在兩邊得到不同代碼。

### 頂層數字寫到一半時兩邊都回 2011

使用者 2026-12-20 決定統一第一次 ingest 時列為已知差異的頂層數字寫法：本文最外層是數字、後面接 `.`、`e` 或 `E` 卻沒有寫完（例如 `1.`、`1e`、`1.e5`、`1e+`），兩邊都是 2011。只改 Python，Go 不改。

- 原因：Go 的 `json.Decoder` 讀數字是貪婪的，整數部分後面看到 `.`，或看到 `e`、`E`（可接正負號），就認定小數或指數開始了，後面沒有數字就是語法錯誤（2011）。Python 的 `raw_decode` 把小數與指數當成可省略的部分，不完整就回頭只讀 `1`，剩下的 `.` 或 `e` 變成多餘資料（2012）。這個差異只出現在最外層；在物件或陣列裡，兩邊都是整份語法錯誤。
- 做法：Python 在 `raw_decode` 讀完第一個值之後、檢查多餘資料之前，從同一個開頭位置以和 Go 相同的貪婪規則再量一次數字前綴：`-?(?:0|[1-9][0-9]*)(?:\.[0-9]*)?(?:[eE][+-]?[0-9]*)?`。量到的比 `raw_decode` 讀到的長，就是 `NOT_JSON`。
  - 數字一律寫 `[0-9]`，不用 `\d`：`\d` 也會比對到其他語言的數字。
  - 第一個值不是數字時這個比對不會成功，不必另外判斷型別。
  - 不會誤判寫完的數字後面接其他資料：`1.5.`、`1e5.`、`1e5e`、`1.5e5.` 量到的長度和讀到的相同，照舊是 2012；`01`、`1x`、`1 .` 也照舊是 2012。
- 實測：審查第二部分的矩陣（45 種本文）在 devcontainer 對 Go 1.27.5 的 `json.Decoder` 與修訂後的 Python 步驟逐筆執行，兩邊的代碼完全相同，也和審查推演的 Go 欄位與「Python 統一後」欄位相同（見 Context）。整份矩陣列在 `photo-jobs` 的情境「Read a number cut off before its digits as malformed JSON」，並放進共用案例檔。
- 打包路由不受影響：原因從 `TRAILING_DATA` 變成 `NOT_JSON`，`read_request_body` 都回 `None`，回應是同一句 400。
- 考慮過的做法：
  - 改 Go：Go 的錯誤分不出「數字沒寫完」和其他語法錯誤，要自己再判斷一次，比改 Python 麻煩。
  - 維持差異、兩邊各自以固定的測試鎖住：共用案例檔的目的就是消除差異；而且 `photo-jobs` 第 3 步把「被截斷的值」定義成 2011，`1.` 正是被截斷的數字，維持 2012 會和 spec 自己的定義矛盾。

### Go 也拒絕落單代理字元的跳脫

Go 在逐一讀成員之前，先以標準庫的 `json.RawMessage.IsValid` 檢查第一個 JSON 值裡每個字串的跳脫（步驟見「逐一讀取本文的成員，只接受一個小寫 blog_url」的第 3 步），不成對的代理字元跳脫出現在任何位置都是 2017，和 Python 的 `reject-malformed-request-body` / 「以 UTF-8 嚴格編碼判斷，成對的代理字元照常接受」相同。

- 理由：實測（見 Context）顯示 Go 目前受理查詢或片段含 `\ud800` 的網址，Python 拒絕；這是既有的規則不一致。存下的正規網址不含不合格的文字，所以沒有資料上的後果，但「兩個提交入口接受同一組請求」是 `photo-jobs` 的目標。
- 成對的跳脫（例如 `\ud83d\ude00`，😀）照常接受。
- 考慮過的做法：讓 Python 放寬成和 Go 一樣把跳脫換成 U+FFFD。沒採用，Python 的規則已寫在 `backend-api-routes`，打包路由也依賴它；放寬會讓兩條 Python 路由的規則不同。

### Go 與 Python 共用提交請求的代碼表與案例檔

**Supersedes**: 02-accept-regular-jobs-in-job-service / **共用請求案例檔**：見決策「任務服務的提交入口比照 Go 的請求規則，但不共用請求案例檔」。

新增 `contracts/job/submission_request_errors.json`，兩個後端的測試都讀它：

- `codes`：每個代碼一筆，欄位是 `value`（整數）、`name`（成員名稱）、`meaning`（說明）。兩邊的測試確認列舉的成員名稱、數值與說明和檔案逐一相同，不多也不少。
- `cases`：每筆是一個提交請求與預期代碼，欄位是 `name`（不能空白也不能重複）、`body`（本文文字）、`headers`（標頭物件）、`error_code`。收錄 `photo-jobs` 需求「Photo job submissions name the reason for a rejected request with an error code」每一張範例表的每一列，包括頂層數字的整份矩陣、數字大小、落單代理字元的各種寫法、JSON 空白與重複名稱的各列；兩個後端的表格測試都讀它，不在測試裡另外抄一份。兩邊的測試把每一筆組成 `POST` 事件（Go 送到 `/api/photos/agent`，Python 送到 `/api/photos`），斷言 HTTP 400、帶代碼的訊息、`submit_rejected` 的 `error_code` 與 `error_meaning`，而且沒有呼叫任何任務服務操作或 Lambda。
- 落單代理字元的案例在 JSON 檔裡要寫成 `\\ud800`（反斜線重複一次），讀進來之後本文才是六個字元的跳脫；寫成 `\ud800` 會讓本文帶著真正的落單代理字元，兩邊讀檔時的處理不同。本文本身就是跳脫的反斜線加文字的案例（本文 `{"x":"\\ud800"}`），在 JSON 檔裡要寫成 `\\\\ud800`。寫入後以 `grep` 與 `od -c` 確認檔案裡的跳脫仍是原文，沒有被工具轉成實際的字元。
- JSON 空白以外的空白字元（U+000B、U+000C、U+00A0、U+3000）與字串裡未跳脫的定位字元，在 JSON 檔裡以 `\u000b` 這類跳脫寫，讀進來之後本文裡就是那個字元本身；這些不是代理字元，兩邊讀檔時的處理相同。
- 兩邊結果不同的請求不放進 `cases`，見「共用案例檔只放兩邊結果相同的請求」。
- `contracts/job/README.md` 補上這份檔案的格式與讀取它的測試；檔案只是讓兩邊用同一批案例測試，規則的依據是 `photo-jobs` 的需求「Photo job submissions name the reason for a rejected request with an error code」，兩者不同時以 spec 為準（和 `blog_urls.json` 的說法相同）。CI 已涵蓋：`backend-ci.yml` 與 `backend-go-ci.yml` 都會因 `contracts/job/**` 變動而執行。

被取代的是 02 的 Non-Goal「**共用請求案例檔**」，它指向 02 的決策「任務服務的提交入口比照 Go 的請求規則，但不共用請求案例檔」裡「不共用請求案例檔」這一點。那一點的理由是：Go 比對欄位名稱不分大小寫、會解開 base64 本文，Python 若要通過同一份案例就得照抄這兩種寬鬆行為。這個 change 讓 Go 拒絕 `BLOG_URL`，base64 的案例不放進共用檔，所以那個理由已不成立；使用者 2026-12-20 核准以這份檔案和 `photo-jobs` spec 當唯一依據。

02 那條決策的其他內容仍然有效，這個 change 照著做、不改：建立與派送的流程放在 `jobs/submission.py`、路由只做請求檢查與回應、`jobs.api` 不得匯入 `jobs.submission`（由邊界測試看守）、`failed` 時訊息的取法、本文 → 網址 → `Idempotency-Key` 的檢查順序、16384 位元組上限與 `blog_url` 的型別檢查。第一次修訂時這裡取代的是 02 的整條決策，會把仍然有效的內容一起標成已取代，02 的 Non-Goal 卻仍然有效（審查 🟡4），所以 2026-12-20 改成只取代那條 Non-Goal。

### 共用案例檔只放兩邊結果相同的請求

**Supersedes**: fix-go-submission-edge-cases / （已被決定『共用案例檔只放兩邊結果相同的請求』取代）不建立 Go 與 Python 共用的請求案例檔。

（2026-12-20 依第二次審查修訂：頂層數字寫到一半的差異已統一成 2011，見「頂層數字寫到一半時兩邊都回 2011」，從這份清單移除。）

`contracts/job/submission_request_errors.json` 的 `cases` 只放兩個後端都會得到同一個代碼的請求。下面這些已知差異（同一個請求在兩邊得到不同代碼或結果）不放進去，各自寫在自己的測試，這次不統一：

- base64 本文：Python 一律 2003；Go 解得開就照常處理（可能受理），解不開是 2003，編碼或解碼後是空的是 2001。使用者決定維持現狀。
- 事件裡本來就帶著落單代理字元（不是跳脫）的本文：Python 在大小檢查那一步給 2017；Go 的執行環境解開事件時已把它換成 U+FFFD，不會看到。
- `Idempotency-Key` 的標頭名稱：Python 只把 ASCII 的 A–Z 視為與小寫相同；Go 的 `strings.EqualFold` 也把 Unicode 的大小寫對應算進去（例如開爾文符號 U+212A 對應 `k`）。這是既有的差異，只有刻意構造的標頭名稱會遇到。
- 事件版本（2041）只有 Go 檢查。

- 理由：這個 change 原本不建共用案例檔，是因為兩邊的請求規則還有差異；Go 改成拒絕 `BLOG_URL`、重複的成員名稱與落單代理字元的跳脫，Python 改成和 Go 一樣讀頂層數字之後，差異只剩上面幾項，排除它們就能讓其餘的案例由兩邊共用。
- 之後若統一了其中一項，就把對應的案例移進共用檔，並從各自的測試刪掉。

## Implementation Contract

**行為（Go 1.0.11 與後端新版號上線後）：**

- `POST /api/photos/agent`：
  - 本文 `{"blog_url": "<合格網址>"}` 照常受理（202 或依任務服務回應）。
  - 每個 400 的 `error` 是請求格式或網址的訊息加上「（錯誤代碼：N）」，`submit_rejected` 帶 `error_code` 與 `error_meaning`，代碼依「提交請求的錯誤代碼從 2001 起，以十位數分組」與「兩個後端用同一個判斷順序」；不呼叫任務服務、不派送。例如：`{"blog_url": "a", "blog_url": "b"}` 與兩個相同的 `blog_url` 是 2014；`{"BLOG_URL": "..."}`、`{"blog_url": "...", "Blog_Url": "..."}` 是 2015；`null`、`[]`、`"text"`、`123` 是 2013；只有空白、只有 `{`、被截斷的物件是 2011；`{"blog_url": 123}`、`true`、陣列、物件是 2016；`{"blog_url": null}` 與 `{}` 是 2021（網址訊息）；查詢或片段含 `\ud800` 跳脫的網址是 2017；`1.`、`1e`、`1.e5`、`{"blog_url": 1.}` 是 2011，`1.5.` 是 2012；`{"blog_url": 1e400}` 與 `{"blog_url": 1e9999999999999999999}` 是 2016，`{"x": 1e400}` 是 2015，`1e400` 是 2013。
  - stage 是 `api` 時，`rawPath` 為 `/api/photos/agent` 或 `/api/api/photos/agent` 都受理，`/photos/agent` 回 404；stage 是 `test`、`default` 或空字串時行為不變。
  - 方法不是 POST：405，回應標頭有 `allow: POST` 與 `content-type`，本文與說明不變，不帶代碼。
- 背景 worker 讀文章：
  - 桌面版最終網址是同一篇文章的任何一種寫法（`/{blogId}/{logNo}`、`/PostView.naver?...`、`/PostView.nhn?...`、`/{blogId}?logNo=...`）時繼續處理；是別篇文章時照舊直接失敗、不改讀手機版、不呼叫模型。
  - 手機版最終網址的判斷用同一套規則。
  - `mainFrame` 的網址不是 `/PostView.naver` 時，照舊當成讀不到。
- Python 任務服務的 `POST /api/photos`：
  - 每個 400 的 `error` 與 `submit_rejected` 和 Go 一樣帶代碼；`contracts/job/submission_request_errors.json` 的每一筆案例在兩邊得到同一個代碼。
  - 本文 `{"blog_url": "<A>", "blog_url": "<B>"}` 與 `{"blog_url": "<A>", "blog_url": "<A>"}`（帶有效的 `Idempotency-Key`）：400、代碼 2014，不讀寫 S3、不呼叫任何 Lambda。
  - 數字不論多大都不會讓這條路由拋出例外：`{"blog_url": 1e9999999999999999999}` 是 400、代碼 2016，不是 500。
  - 接受與拒絕的結果，除了重複的成員名稱，其他都不變。
- 打包服務的 `POST /api/packages`：完全不變（訊息不帶代碼、重複的鍵以最後一個為準、`1e400` 照舊拒絕）。

**介面：**

- `contracts/job/submission_request_errors.json`：物件，兩個陣列 `codes`（`value`、`name`、`meaning`）與 `cases`（`name`、`body`、`headers`、`error_code`）。
- Go：`submission_error_codes.go` 的 `SubmissionRequestErrorCode`、15 個常數、說明對照表與 `SubmissionRequestErrorMeaning`；`parseSubmissionRequest` 以 `json.RawMessage.IsValid(jsontext.AllowDuplicateNames(true))` 判斷 2017，逐一讀 token 的 `json.Decoder` 開 `UseNumber()`；`http.go` 新增從已解析網址取出 `postIdentity` 的函式（回 `(postIdentity, error)`，錯誤文字沿用 `NormalizeBlogURL` 現有的文字）與路徑比對的小函式；`parseSubmissionRequest` 的簽章不變，回傳的錯誤帶代碼；`NormalizeBlogURL` 的簽章、輸出與錯誤文字不變。
- `article.go`：`articleIdentityFromURL`、`articleIdentityFromString`、`samePostURL` 的簽章不變。
- Python：`submission_request_errors.py` 的 `SubmissionRequestErrorCode`、`SUBMISSION_REQUEST_ERROR_MEANINGS`、`submission_request_error_meaning`；`request_body.py` 的 `inspect_request_body`、`RequestBodyInspection`、`RequestBodyProblem`（五個成員，沒有 base64）、讀數字的函式與無法表示的數字的標記；`read_request_body(event)` 的簽章不變，對每一個事件回傳的值都和現在相同；`MALFORMED_BODY_MESSAGE` 不變；`routes/jobs.py` 的 `_log_submit_rejected` 與 `_rejected_response` 的額外欄位是 `**fields: str | int`。
- 每個新識別字各自寫正體中文註解。

**失敗情況：** 提交的每一個 400 都有代碼，代碼表以外的數值不會出現；查說明的函式收到表外的數值回「未知的錯誤代碼」、不拋例外。Python 讀數字的函式不拋例外，讀不了的數字變成標記物件。新程式不新增紀錄事件，只在 `submit_rejected` 加兩個欄位。

**驗收：**

- 新增的 Go 測試涵蓋 delta spec 的每個新情境，各自標 `// spectra-scenario: backend-ai-photo-parser / <情境名稱>`：Accept the AI route under a stage named api、Reject a body that repeats or misspells blog_url、Reject a body that ends before its JSON value is complete、Reject a lone surrogate escape in the article URL、Treat a null blog_url as a missing article URL、Name the allowed method when the method is wrong、Follow a desktop redirect to another form of the same article、Follow a mobile redirect to another form of the same article、Read only a PostView.naver frame、Classify a number of any size by where it sits。
- 兩個後端讀共用檔的測試各自標 `spectra-scenario: photo-jobs / Every implementation agrees on the shared submission cases`，以及共用檔涵蓋的範例表所屬的情境（含 `photo-jobs / Read a number cut off before its digits as malformed JSON`）。
- 既有測試裡寫死訊息的預期值改成帶代碼（Go 的 `wantRejectedArticleURLMessage`、`wantRequestFormatMessage`；Python 的 `REQUEST_FORMAT_MESSAGE`、`INVALID_ARTICLE_URL_MESSAGE`、`JOB_SERVICE_MALFORMED_BODY_ERROR`、`RELOAD_MESSAGE` 與 `test_extraction_flow.py` 裡提交 400 的那一處），每一列各自寫出預期的代碼；擷取 worker 失敗結果的預期值（`test_extraction_flow.py` 的 worker 結果與 `test_extraction_deadline.py`）與 `test_blog_url.py` 對常數本身的斷言不改。
- #135：搬移前後 `go test -list '.*' .` 的測試名稱（不含最後一行的套件結果）排序後完全相同。
- 在 devcontainer 的 `apps/backend-go` 執行 `gofmt -l .`（沒有輸出）、`go vet ./...`、`go test -race -count=1 ./...` 都通過。
- 在 devcontainer 的 `apps/backend` 執行 `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests`、`uv run --no-sync ruff check .`、`uv run --no-sync ruff format --check .` 都通過。

**範圍：**

- 範圍內：
  - 共用：`contracts/job/submission_request_errors.json`、`contracts/job/README.md`。
  - Go：`apps/backend-go/http.go`、`article.go`、新增的 `submission_error_codes.go`、`http_test.go`、`article_test.go`、新增的 `main_test.go` 與 `submission_error_codes_test.go`、`VERSION`、`README.md`、`CLAUDE.md`。
  - Python：`apps/backend/src/request_body.py`、`src/routes/jobs.py`、新增的 `src/submission_request_errors.py`、`tests/test_regular_job_submission.py`、`tests/test_malformed_request_body.py`、`tests/test_photo_job_routes.py`、`tests/test_extraction_flow.py`（只有提交 400 的預期值）、新增的 `tests/test_submission_request_errors.py`、`pyproject.toml`、`uv.lock`、`CLAUDE.md`、`README.md`、`docs/README_zh-TW.md`、`docs/README_en-US.md`。
- 範圍外：Python 的打包路由 `routes/packages.py` 與 `router.extract_route_info`、擷取 worker 的失敗結果、Web、`infra/`、`contracts/job/` 的其他檔案、其他 Go 與 Python 檔案的行為。

## Risks / Trade-offs

- [Go 與 Python 必須一起上線才一致] → 兩邊在同一個 PR，但由兩條 CD（Backend Go CD 與 Backend CD）各自部署，中間可能有幾分鐘只有一邊拒絕重複的鍵、只有一邊帶代碼。Web 不會送重複的鍵，訊息只多了代碼，對使用者沒有影響，兩條 CD 不必排順序。
- [兩條 POST 路由的嚴格程度不同] → 任務服務的 `POST /api/photos` 拒絕重複的鍵、400 帶代碼；打包服務的 `POST /api/packages` 照舊以最後一個為準、不帶代碼。這是刻意的範圍限制（見 Decisions），之後要改只需改用同一個函式並修改規格。
- [代碼的數值一旦上線就不能改] → 使用者回報與紀錄會引用它們；兩邊的測試以共用檔逐一比對成員名稱、數值與說明，改動數值會讓測試失敗。
- [`error_code` 在不同紀錄事件裡的型別不同] → `submit_rejected` 與 `package_failed` 是整數，`dispatch_failure` 與 `job_service_call` 是 AWS 的字串；查詢時先依 `event` 篩選（打包已經是這樣）。
- [後端版號和另一條線撞號] → 兩條線都 bump 後端，後合併的那一個要 rebase 並重新 bump（見 Decisions「後端（Python）以開 PR 當時 main 的版號 bump patch」）；沒有重新 bump 時，同版號的部署內容規則會讓 CD 略過或失敗，不會默默蓋掉。
- [新的識別函式比舊的多兩個條件] → 理論上能讓某個以前視為同一篇的最終網址變成不同篇；條件是路徑不以 `/` 開頭或含 `%2F`、`%5C`，HTTP 回應的最終網址不會出現這兩種，視為不會發生。
- [405 與 stage `api` 實際上碰不到] → API Gateway 只送 `POST /api/photos/agent`，現有 stage 也不叫 `api`，這兩項是讓程式符合規格，上線後觀察不到差異。
- [Go 的本文解析比一次解碼多一些程式] → 每一步只對應一個代碼，測試逐列斷言代碼；表格測試包含兩次審查列出的負面案例（截斷、只有 `{`、只有空白、非物件、`blog_url` 的各種型別、各種大小的數字、落單代理字元的各種寫法）。第 3 步用標準庫的 `IsValid`、第 4 步開 `UseNumber()`，不自己掃描文字或轉換數字。
- [Go 的 `IsValid` 也拒絕不合格的 UTF-8 位元組] → 只有 base64 解碼後的本文會有這種位元組，現在的 Go 會把它換成 U+FFFD 照常處理，改了之後是 2017。Web 不送 base64，base64 本來就是已知差異。
- [Python 的數字標記物件] → 它只留在解析後的 dict 裡，路由一定拒絕含有它的本文（2013、2015 或 2016）；打包路由不開這個選項，不會遇到。
- [已知差異仍在] → base64、事件裡的原始落單代理字元、標頭名稱的 Unicode 大小寫與只有 Go 檢查的事件版本，見決策「共用案例檔只放兩邊結果相同的請求」；都回 400 或只有刻意構造的請求會遇到，這次不統一。

## Migration Plan

- 部署：合併後 `apps/backend-go/VERSION` 是 1.0.11，Backend Go CD 建置並部署 `prod-ai-parser`，建立 `backend-go-v1.0.11` 的 tag。模板與參數檔不改。
- 部署（Python）：合併後 `apps/backend/pyproject.toml` 是新的 patch 版號，Backend CD 部署 `prod-photo-resources`（三支函式換映像），建立 `backend-v<新版號>` 的 tag。模板與參數檔不改。
- 兩條 CD 互不依賴，不必排順序（見 Risks）。Web 不改、不部署。
- 回復：revert 這個 PR，再把 `apps/backend-go/VERSION` 改成比最新的 `backend-go-v*` tag 更新的 patch（例如 1.0.12），並在 devcontainer 的 `apps/backend` 以 `uv version <比最新 backend-v* tag 更新的 patch>` 指定後端版號（revert 之後檔案裡是舊版號，不要用 `--bump`，理由見 `infra/README.md` 的「標準回復」）。沒有資料或任務格式的變更，回復是安全的；代碼只出現在回應與紀錄。
