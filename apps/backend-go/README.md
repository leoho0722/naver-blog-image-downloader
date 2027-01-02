# Backend Go AI 解析服務

這個目錄是 AI 照片解析服務，測試與正式兩個環境都有部署（見[部署與發版](#部署與發版)），以一個 Go Lambda 同時扮演兩個角色：

- **提交入口**：處理 HTTP API v2 的 `POST /api/photos/agent`，驗證請求、經任務服務建立解析任務，再把任務派送給背景 worker。
- **背景 worker**：收到派送事件後經任務服務認領任務、讀取 Naver 文章並收集候選照片，請 Claude 挑出哪些是正文照片，由 Go 驗證選中的照片，最後經任務服務把結果寫回任務。

任務文件存放在 S3 的 `jobs/{job_id}/{job_id}_results.json`，格式與 Python 後端共用，`job_id` 直接使用經驗證的 `Idempotency-Key`（UUID）。**Go 從 1.0.7 起不直接讀寫 S3**：任務的建立、認領與寫回都經 Python 的任務服務函式（見[任務服務客戶端](#任務服務客戶端)），任務規則（受理、期限、條件寫入、競爭時重讀）也只在任務服務裡有一份。Web 前端建立任務後，會透過 Python 後端的狀態查詢讀取同一份文件。

## 程式的分層

所有程式都在同一個 `main` 套件裡，依職責分成幾個檔案。層次名稱和 Python 後端（`apps/backend`）相同：

| 層次 | 檔案 | 說明 |
| --- | --- | --- |
| 入口 | `main.go` | Lambda 入口：依事件種類交給提交入口或背景 worker，並讀取環境變數（含 `JOB_SERVICE_FUNCTION_NAME`）組出正式的處理器 |
| 入口 | `http.go` | 提交入口的 HTTP 部分：比對路徑與方法、解析與檢查請求本文（先讀完第一個 JSON 值，再逐一讀成員）、正規化文章網址、組出回應與白話的錯誤說明（每個 400 的說明後面都帶錯誤代碼） |
| 入口 | `submission_error_codes.go` | 提交請求被拒絕（400）時的錯誤代碼：`SubmissionRequestErrorCode` 與它的說明對照表，代碼表以 `photo-jobs` spec 為準（見[回應碼與錯誤訊息](#回應碼與錯誤訊息)） |
| 任務 | `job_service_client.go` | 任務服務客戶端：六個操作（`create`、`confirm_dispatch`、`reject_dispatch`、`claim`、`complete`、`fail`）的 Lambda 呼叫與回應解讀、規則錯誤與呼叫失敗兩種分類、`job_service_call` 紀錄（見[任務服務客戶端](#任務服務客戶端)）；任務文件的型別 `Job`、`JobResult` 也定義在這裡 |
| 任務 | `submission.go` | 提交流程：經任務服務的 `create` 建立（或讀回）任務，依它回報的 `next` 與錯誤代號回應；派送確認時呼叫 `confirm_dispatch`，第一次提交的派送被確定拒絕時呼叫 `reject_dispatch` |
| 任務 | `dispatch.go` | 把任務派送給背景 worker（非同步呼叫 Lambda），並把派送結果分成已確認、確定拒絕、結果不明三類（見[派送結果的三種分類](#派送結果的三種分類)） |
| 擷取 | `worker.go` | 背景 worker：先檢查解析器、再經任務服務認領任務、在期限內呼叫解析器，最後以非同步的 `complete`／`fail` 把結果寫回 |
| 擷取 | `parser.go` | 解析器的設定與整體流程，以及讀文章與驗證照片共用的對外連線工具 |
| 擷取 | `article.go` | 讀取 Naver 文章頁（桌面版找不到時改讀手機版），確認是同一篇文章並取出候選照片 |
| 擷取 | `selection.go` | 請 Claude 從候選照片挑出正文照片，模型無法使用時改用編輯器規則 |
| 擷取 | `verify.go` | 逐張驗證選中的照片的格式與尺寸，可以時改用 w3840 的高畫質版本；單張失敗只略過那一張 |
| 擷取 | `candidates.go` | 從文章 HTML 收集候選照片，整理成交給模型判斷的文字特徵 |
| 擷取 | `secret.go` | 從 Secrets Manager 讀取 Anthropic 金鑰，並分類讀取失敗的原因 |
| 共用：紀錄 | `observability.go` | 結構化紀錄與模型用量 |

和 Python 後端的對應：路由層對應「入口」，`jobs/` 對應「任務」（Go 的「任務」層是呼叫 Python 任務服務的客戶端，任務規則在 Python 的 `jobs/`），`extraction/` 對應「擷取」，`helper.py` 的紀錄函式對應「共用：紀錄」。Go 沒有「儲存」層：不直接讀寫 S3，也不帶 S3 用戶端。

`submission.go` 與 `worker.go` 只依任務服務回報的 `next` 與錯誤代號決定下一步，不自己判斷任務是否已受理、是否逾期，也不做條件寫入。

## 任務服務客戶端

Go 存取任務的唯一方式，是用 Lambda Invoke 呼叫 Python 的任務服務函式（內部 API 的規則見 [`apps/backend/src/jobs/api.py`](../backend/src/jobs/api.py) 的模組說明，請求與回應範例在 [`contracts/job/operations.json`](../../contracts/job/operations.json)）。`job_service_client.go` 的 `JobServiceClient` 介面有六個方法，各對應一個操作；函式由環境變數 `JOB_SERVICE_FUNCTION_NAME` 指定（部署的值是任務服務函式的 ARN）。提交入口與背景 worker 都只依賴這個介面，測試可以換成替身。

| 操作 | 方法 | 呼叫方式 | 誰在什麼時候呼叫 |
| --- | --- | --- | --- |
| `create` | `Create` | 同步（`RequestResponse`） | 提交入口：建立任務，或讀回同一把 `Idempotency-Key` 的既有任務，回報 `next` |
| `confirm_dispatch` | `ConfirmDispatch` | 同步 | 提交入口：背景事件派送已確認 |
| `reject_dispatch` | `RejectDispatch` | 同步 | 提交入口：第一次提交的背景事件被確定拒絕，任務改為失敗（重送時不呼叫） |
| `claim` | `Claim` | 同步 | worker：認領任務，每個任務只能認領一次 |
| `complete` | `Complete` | 非同步（`Event`） | worker：寫回解析成功的結果 |
| `fail` | `Fail` | 非同步（`Event`） | worker：寫回失敗的結果，或回報解析期限已到（`timed_out: true`） |

**呼叫的時間限制與重試**：

- 同步呼叫關閉 SDK 自己的重試（`aws.NopRetryer`，和派送一致），每次最多等 15 秒（任務服務自己的執行上限是 10 秒，再留 5 秒給冷啟動）。呼叫端 context 剩餘的時間更短時以它為準，所以提交裡的每次呼叫都是 15 秒與整體 25 秒剩餘時間中較短的那一個。
- 非同步呼叫沿用 SDK 的預設重試；整個呼叫（含 SDK 重試的所有嘗試）同樣以 15 秒與呼叫端剩餘時間中較短的為上限，連線卡住時才不會一路等到 Lambda 逾時。成功只代表事件已排進佇列（Lambda 回 HTTP 202），任務服務有沒有寫入，要看任務服務的日誌。
- `claim` 的結果不明時（被節流以外的呼叫失敗），worker 以**同一個認領代號**再呼叫一次，原因見[背景 worker](#背景-worker)。
- `complete` 與 `fail` 的請求內容以實際送出的 JSON 計算，超過 256 KiB（剛好 256 KiB 仍送出）就不送，回傳分類 `request_too_large` 的呼叫失敗，由 worker 改送內容較小的 `fail`。

**錯誤只有兩種**，呼叫端用 `errors.As` 取出後依型別處理：

| 錯誤型別 | 意思 | 內容 |
| --- | --- | --- |
| `JobServiceRuleError` | 任務服務確實處理過這個請求，並依規則給了答案 | `Operation`、`Code`（`not_found`、`malformed`、`unavailable`、`bad_request`、`conflict`、`not_processing`、`already_claimed`、`claim_mismatch`、`expired`）、`Message`、`Retryable`；`conflict` 另帶 `Field`（`parser` 或 `blog_url`；任務服務回了其他字串時原樣保留），`not_processing` 另帶已保存的 `Status` |
| `JobServiceCallFailure` | 呼叫本身失敗，沒有拿到可以採信的回答，所以不知道任務服務有沒有處理 | `Operation`、`Kind`（分類，見下）；呼叫失敗來自 AWS 的錯誤時另帶 `ErrorCode`（AWS 錯誤代碼）與 `HTTPStatus` |

呼叫失敗的分類（`Kind`）：`throttled`（Lambda 節流，HTTP 429，任務服務沒有執行這次呼叫）、`function_error`（任務服務執行失敗）、`timeout`、`canceled`、`connection_error`、`invoke_error`（Lambda 服務回了其他錯誤，例如沒有呼叫權限、函式不存在）、`not_json_object`（回應不是 JSON 物件）、`malformed_response`（回應形狀不對：缺少必要欄位、欄位型別不對、`next` 不認得、成功回應裡的任務 ID 和請求不同、非同步呼叫的狀態碼不是 202）、`unknown_error_code`、`request_not_built`（客戶端自己組不出請求，完全沒有呼叫）、`request_too_large`（見上）。

**不認得的錯誤代號算呼叫失敗，不算規則錯誤**：任務服務回了上表沒有列出的代號（包括只有打包才會用到的 `not_ready`），客戶端記成 `unknown_error_code`。呼叫端無法對不認得的代號分支，結果和其他呼叫失敗一樣（提交回 503，worker 回錯誤），也和 Python 的 `jobs/client.py` 一致。兩種錯誤的文字都只有操作與分類，不含回應內容、函式 ARN 或帳號 ID，也不保留底層錯誤（SDK 的錯誤文字可能含 ARN）。

### `job_service_call` 紀錄

每次呼叫任務服務結束時寫一行紀錄（每次呼叫剛好一筆），用 `event = "job_service_call"` 篩選：

| 欄位 | 說明 |
| --- | --- |
| `event` | 固定是 `job_service_call` |
| `op` | 操作名稱：`create`、`confirm_dispatch`、`reject_dispatch`、`claim`、`complete`、`fail` |
| `job_id` | 任務 ID（就是 `Idempotency-Key`） |
| `outcome` | 呼叫結果：同步呼叫成功是 `ok`，非同步呼叫已排進佇列是 `queued`；任務服務回規則錯誤時是它的錯誤代號（例如 `already_claimed`）；呼叫失敗時是上面的分類（例如 `timeout`）。`unclassified` 代表客戶端遇到沒有預期的錯誤型別，客戶端自己不會產生，出現就代表程式有誤 |
| `duration_ms` | 這次呼叫花的時間，單位是毫秒（非同步呼叫包含 SDK 重試在內） |
| `next` | 選用。`create`、`confirm_dispatch`、`reject_dispatch` 成功時才有，是任務服務回報的下一步：`dispatch`（要派送）、`accepted`（已受理）或 `failed`（任務已失敗） |
| `error_code` | 選用。呼叫失敗來自 AWS 的錯誤時才有，是 AWS 錯誤代碼（例如 `AccessDeniedException`），用來判斷是不是權限還沒生效；只收英數字、底線、句點、連字號且不超過 64 字元的值，其他一律不記 |
| `error_http_status` | 選用。呼叫失敗帶有 Lambda 服務的 HTTP 狀態碼時才有 |

紀錄等級：`ok` 與 `queued` 是 info，任務服務回規則錯誤是 warn，呼叫失敗是 error。呼叫失敗裡只有 `request_too_large` 是 warn：那是結果太大、客戶端照規則不送出，worker 會改送較小的 `fail`，不需要有人處理。紀錄不含回應內容、函式 ARN 與帳號 ID。

**提交入口因任務服務而沒有受理時**，`submit_rejected` 紀錄的 `reason` 與欄位：

| `reason` | 意思 | 欄位 |
| --- | --- | --- |
| `key_bound_to_other_job` | `create` 回 `conflict`，不符的欄位是 `parser`：這把 key 已綁定其他任務（回 409） | `job_id` |
| `key_used_for_other_article` | `create` 回 `conflict`，不符的欄位是 `blog_url`：這把 key 已用於另一篇文章（回 409） | `job_id` |
| `key_conflict_unknown_field` | `create` 回 `conflict`，不符的欄位是 Go 還不認得的值（回 409，等級是 warn）：任務服務比 Go 先上線新的 `field`，Go 要跟著加上 | `job_id` |
| `job_service_rule_error` | 任務服務回了提交入口無法處理的規則錯誤（`conflict` 以外的代號，例如 `unavailable`、`not_found`、`bad_request`，回 503） | `job_service_operation`（呼叫的操作）、`job_service_outcome`（錯誤代號） |
| `job_service_call_failed` | 呼叫任務服務本身失敗（回 503） | `job_service_operation`、`job_service_outcome`（失敗的分類） |
| `job_service_unexpected_next` | 任務服務回的 `next` 不是這個操作該有的值，提交入口不猜測（回 503） | `job_service_operation` |

**`complete` 與 `fail` 有沒有真的寫入**，客戶端看不到（非同步呼叫），要看任務服務函式的日誌群組 `/aws/lambda/<stack 名稱>-python-jobs`：任務服務在結果沒有成功寫入時印 `job_result_ignored`（`reason` 是原因，`not_processing` 時另帶已保存的 `status`；後端 2.5.0 起 `not_processing`、`claim_mismatch`、`expired` 另帶已保存任務的 `parser`），以函式錯誤結束時印 `job_result_failed`。部署後確認 Go 與任務服務之間沒有問題，可以用 CloudWatch Logs Insights 查：

```text
# Go 的日誌群組（/aws/lambda/<stack 名稱>-go-photo-parser）：呼叫失敗的紀錄，依操作與分類統計
fields op, outcome, error_code
| filter event = "job_service_call" and level = "ERROR"
| stats count() by op, outcome, error_code

# 任務服務的日誌群組：被丟掉的付費結果（status = "completed" 的 not_processing 是同一個認領代號重複送達，不算；
# 後端 2.5.0 起一般任務也經 complete 寫回，以 parser = "ai" 只算 AI 任務，一般任務的同類紀錄另外看）
filter event = "job_result_ignored" and op = "complete" and parser = "ai" and (reason = "expired" or (reason = "not_processing" and status = "failed"))
| stats count()

# 任務服務的日誌群組：以函式錯誤結束、交給 Lambda 重試的 complete
filter event = "job_result_failed" and op = "complete"
| stats count()
```

另外看任務服務函式的 Lambda 指標 `Throttles`、`Errors`、`AsyncEventsDropped`。三個訊號的意義與日常檢查見 [`infra/README.md`](../../infra/README.md) 的「期限之後送到的結果會被丟掉」。

## 提交流程

請求：`POST /api/photos/agent`，標頭帶 `Idempotency-Key`（UUID），本文為 `{"blog_url": "<文章網址>"}`，本文上限 16 KiB，且最外層只能有一個名稱完全是小寫 `blog_url` 的欄位。

請求的路徑、方法與本文這樣檢查：

- **路徑**：先拿原始路徑直接和完整的 `agentPhotoPath`（`/api/photos/agent`）比對，相同就受理，不先去掉任何 stage 前綴；不相同時才去掉與 stage 同名的前綴，再比對一次。所以 API Gateway 的 stage 取名為 `api` 時，`/api/photos/agent` 與帶 stage 前綴的 `/api/api/photos/agent` 都受理，`/photos/agent` 回 404。
- **方法**：不是 POST 就回 405，並在回應帶 `Allow: POST` 標頭，告訴呼叫端這個入口只接受 POST；只有 405 帶這個標頭。
- **本文先讀完第一個 JSON 值，再逐一讀成員**：
  - 先把第一個 JSON 值完整讀出來，下面三種情況在這一步就擋下：不是合法 JSON（包括只有空白、寫到一半就結束）；第一個值後面還有別的資料（空白除外）；值裡任何字串（成員名稱也算）含有「落單的代理字元」的 `\u` 跳脫，也就是沒有配對的 `\ud800` 這類文字，它無法以 UTF-8 表示。落單代理字元交給 Go 標準庫的 `IsValid` 判斷，不另外維護一份掃描程式；成對的跳脫（例如 `\ud83d\ude00`）不算問題。
  - 再逐一讀成員。數字以原文讀入、不換成浮點數，所以 `1e400` 或再長的整數不會讓本文被當成格式錯誤，只依它所在的位置判斷。最外層必須是 JSON 物件；任何一層物件的成員名稱都不能重複（不論值是否相同）；最外層只能有一個名稱逐字是小寫 `blog_url` 的成員，`BLOG_URL` 這類只差在大小寫的名稱也不接受；`blog_url` 的值必須是字串或 null，null 視同沒有帶。
  - 本文有好幾個問題時，只回固定順序裡的第一個；順序見下方[回應碼與錯誤訊息](#回應碼與錯誤訊息)提到的 spec。

文章網址只接受 `blog.naver.com` 或 `m.blog.naver.com` 的 HTTPS 單篇文章：`/{blogId}/{logNo}`、`PostView.naver`、`PostView.nhn`，或 `/{blogId}?logNo=...`。程式會正規化成 `https://blog.naver.com/{blogId}/{logNo}` 再交給任務服務保存，追蹤參數與片段不參與同鍵比對。完整規則（含 `url.Parse` 之前的整串檢查）見下方的[文章網址規則](#文章網址規則)。

提交入口不自己讀寫任務，也不判斷任務是否已受理、是否逾期：這些規則都在 Python 的任務服務，提交入口只依任務服務回報的 `next` 與錯誤代號決定回應（客戶端見[任務服務客戶端](#任務服務客戶端)）。

處理順序：

1. 檢查事件格式（只收 HTTP API v2 的 2.0 版）、路徑與 HTTP 方法；解析器尚未就緒時直接回 503，不建立任務也不派送。解析器尚未就緒指的是初始化時設定有誤，或讀取 Anthropic 金鑰暫時失敗、還沒恢復（見[金鑰讀取](#金鑰讀取)）。
2. 驗證請求本文、文章網址與 `Idempotency-Key`（檢查方式見上方「請求的路徑、方法與本文這樣檢查」），不合格回 400，說明後面帶錯誤代碼。
3. 呼叫任務服務的 `create`（`job_id` 就是 `Idempotency-Key`，網址是正規化後的結果）建立任務。任務服務以 S3 條件寫入（`If-None-Match: *`）原子地判斷任務是否已存在，所以同一把 `Idempotency-Key` 同時送達多次，也只有一個請求能建立成功。回應的 `next` 決定下一步：`dispatch` 往下派送；`accepted` 回 202 與原任務 ID，不派送；`failed` 回 500 與任務裡保存的錯誤說明，不派送。
4. `next` 是 `dispatch` 才派送背景事件（Lambda 非同步 Invoke，使用目前執行環境的 invoked ARN，保留呼叫時的 alias）。
5. 派送確認後，呼叫任務服務的 `confirm_dispatch`，依它回報的 `next` 回 202 或 500。

**時間上限**：整個提交（含派送與每一次任務服務呼叫）以 25 秒為上限（`defaultSubmissionTimeLimit`），比 API Gateway 的 30 秒整合逾時短；每次呼叫任務服務最多等 15 秒，或整體剩下的時間，取較短的那一個。用完就回可重試的 503，Web 會以同一把 `Idempotency-Key` 重送；`create`、`confirm_dispatch`、`reject_dispatch` 對同一個請求重送都是安全的。

### 文章網址規則

提交的 `blog_url` 由 `NormalizeBlogURL`（`http.go`）檢查並正規化；不合格就回 400「請貼上單篇 Naver 部落格文章的網址。（錯誤代碼：2022）」（Python 後端用同一句）。規則的依據是 `photo-jobs` spec 的「Photo jobs accept only single Naver blog article URLs」，Web、Go 後端與 Python 後端用同一套規則，並以同一份案例檔 [`contracts/job/blog_urls.json`](../../contracts/job/blog_urls.json) 測試（案例檔的格式與用法見 [`contracts/job/README.md`](../../contracts/job/README.md)）。

`NormalizeBlogURL` 依序做下面幾件事：

1. 去掉前後的空白（Unicode 定義的 `White_Space` 字元，`strings.TrimSpace`；U+001F 這類控制字元不算空白），空字串或超過 2048 位元組就拒絕。
2. **`url.Parse` 之前先檢查整串網址**（`checkBlogURLSpelling`，連片段 `#...` 也看）。Go 的 `url.Parse` 會放過一些 Web 與 Python 不接受的寫法，所以先擋下：
   - 必須以 `https://` 開頭；只有 ASCII 的 `A`–`Z` 視同小寫，`ſ`（U+017F）這類看起來像字母的非 ASCII 字元不算
   - 不能有反斜線與控制字元（U+0000–U+001F、U+007F；U+0080–U+009F 不在其中）
   - 每個 `%` 後面都要接兩個十六進位數字
   - 主機（`https://` 之後、第一個 `/`、`?` 或 `#` 之前的文字）必須完全等於 `blog.naver.com` 或 `m.blog.naver.com`（只有 ASCII 的 `A`–`Z` 視同小寫），所以帳號密碼、連接埠（含空的連接埠）、`%`、結尾的點都被擋下
   - 原始路徑不能有 `%2F` 或 `%5C`（大小寫都算）
   - 查詢（第一個 `?` 之後、片段之前的文字）不能有 `;`
   - 路徑（`+` 維持原樣）與查詢的每一段（以 `&` 分段、略過空段、以第一個 `=` 分成名稱與值，`+` 先當成空白）都要能解碼成合法的 UTF-8，連網址用不到的參數也一樣，例如 `?x=%FF` 整個網址不合格
3. 通過之後才交給 `url.Parse`，再判斷是不是單篇文章（這一段的判斷沒有改變，只是負責的程式變了）：HTTPS、主機、沒有帳號與連接埠，以及四種文章寫法：`/{blogId}/{logNo}`（結尾可以多一個 `/`）、`/PostView.naver` 與 `/PostView.nhn`（都要加上 `blogId` 與 `logNo` 查詢）、`/{blogId}?logNo=...`；其他查詢參數與片段不影響結果。部落格 ID 以 Unicode 的字母或數字開頭，只含字母、數字、`_`、`-`，最多 64 個字元；文章編號是 1 到 20 個 ASCII 數字，不能全是 0。HTTPS、主機、帳號與連接埠仍由 `NormalizeBlogURL` 檢查，其餘「這個網址是哪一篇文章」的部分改由共用函式 `postIdentityFromArticleURL` 負責；讀文章時比對最終網址的 `article.go` 也呼叫同一個函式（見[解析流程](#解析流程)的「讀文章」），所以提交入口與讀文章對「哪些寫法算同一篇」的規則一致，不會各改各的。
4. 輸出 `https://blog.naver.com/{blogId}/{logNo}`：部落格 ID 以 UTF-8 做百分號編碼（`url.PathEscape`），文章編號原樣保留（前導零不去掉）。

套用共用規則之前，下面七種寫法 Go 會受理，現在都回 400，不呼叫任務服務、不派送背景事件：空的連接埠（`https://blog.naver.com:/user/12345`）、查詢裡的 `;`（`?a=1;b=2`）、解碼後不是 UTF-8 的查詢（`?x=%FF`）、查詢裡格式不對的百分號跳脫（`?x=%zz`）、查詢裡的反斜線、片段裡的控制字元（U+0000）、非 ASCII 部落格 ID 後的 `%2F`（`https://blog.naver.com/한글%2F12345`）。

### 回應碼與錯誤訊息

回給呼叫端的 `error` 都是一般使用者看得懂、能照著做的白話說明，不出現 `Idempotency-Key` 等內部用語。沒有受理的技術原因寫在 `submit_rejected` 紀錄的 `reason` 欄位（見[結構化紀錄與用量](#結構化紀錄與用量)）。

| 狀態碼 | 意義 | 回應中的 `error` |
| --- | --- | --- |
| 202 | 任務已受理，回傳 `job_id` 與 `status: processing`。新建立或同一把 key 重送都可能得到 202。 | 無 |
| 400 | 文章網址本身不是支援的單篇文章（網址規則見上方），或請求沒有帶 `blog_url`（含值是 null），不建立任務。 | 「請貼上單篇 Naver 部落格文章的網址。（錯誤代碼：N）」 |
| 400 | 請求格式有問題，不建立任務：`Idempotency-Key` 缺少、重複或格式錯誤；本文是空的、過大或 base64 解不開；本文不是合法 JSON、後面還有多餘資料、最外層不是 JSON 物件、有重複的成員名稱、有 `blog_url` 以外的成員（含 `BLOG_URL` 這類只差在大小寫的名稱）、`blog_url` 不是字串、含有無法以 UTF-8 表示的文字（落單代理字元的跳脫）；事件格式不是 HTTP API v2 的 2.0 版，或事件讀不成 API Gateway 的請求格式。 | 「這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：N）」 |
| 404 | API 路徑不對。 | 「找不到要求的服務，請重新整理頁面後再試一次。」 |
| 405 | 不是 POST。回應帶 `Allow: POST` 標頭，告訴呼叫端這個入口只接受 POST。 | 「這個操作目前不支援，請重新整理頁面後再試一次。」 |
| 409 | 這把 `Idempotency-Key` 已綁定其他任務，或綁定的不是 AI 任務（`create` 回 `conflict`，`field` 是 `parser`，或是 Go 還不認得的欄位）。用同一把 key 重送不會成功，所以不回可重試的 503。 | 「這次送出與先前的請求衝突，請重新送出一次。」 |
| 409 | 這把 `Idempotency-Key` 已用於另一篇文章（`create` 回 `conflict`，`field` 是 `blog_url`）。 | 「這次送出與先前另一篇文章的請求衝突，請重新送出一次。」 |
| 503 | 暫時無法處理。可能是解析器尚未就緒、任務服務暫時無法使用（被節流、函式錯誤、逾時、連線錯誤、回應形狀不對、不認得的錯誤代號，或寫入反覆競爭而回 `unavailable`）、整個提交的 25 秒用完、派送結果不明、重送時派送被確定拒絕（任務維持處理中），或提交入口自己出錯（檢查請求時回了沒有錯誤代碼的錯誤，這是程式錯誤，提交入口不猜測代碼，改回可重試的 503，紀錄的 `reason` 是 `uncoded_rejection`，等級是 error）。 | 「服務暫時忙碌，請稍後再試一次。」 |
| 503 | Go 函式同時執行的數量達到上限（10 個，提交與背景解析合計）。函式不會執行，由 API Gateway 回應，Go 的日誌沒有紀錄，要看這支函式的 `Throttles` 指標。 | API Gateway 的 `{"message":"Service Unavailable"}`，不是 Go 的 `error` 格式 |
| 500 | 任務已確定失敗（任務服務回報 `next` 是 `failed`，例如第一次提交的派送被確定拒絕，或重送時發現任務已逾期且從未被受理），回傳已保存的錯誤說明；任務沒有任何可顯示的說明時，回「文章解析失敗，請稍後再重新提交。」。 | 例如「服務暫時無法開始處理這篇文章，請稍後再重新提交。」 |

Web 會自動重試 502、503、504，重試沿用同一次提交的 `Idempotency-Key`，所以不會建立重複任務；Web 不會自動重試 500，並會直接顯示回應中的 `error`。

**每個 400 都帶錯誤代碼**：`error` 是上表的白話說明，後面接全形括號的「（錯誤代碼：N）」，`N` 是 2001 到 2042 之間的代碼，例如「這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2015）」；回應沒有 `error` 以外的欄位。同一個請求有好幾個問題時，只回固定順序裡的第一個。錯誤代碼讓使用者回報問題、或開發者查紀錄時，不必靠中文說明就知道是哪一種問題。

- 代碼表、每個代碼的意思、判斷順序與範例，以 `photo-jobs` spec 的需求「Photo job submissions name the reason for a rejected request with an error code」為準，這份文件不另抄一份。Python 的任務服務（`POST /api/photos`）用同一張表，同一個請求得到同一個代碼（差別只有 spec 列出的幾種請求，例如 base64 的本文、本文裡有真正的落單代理字元、標頭名稱只在 Unicode 大小寫對應下才相同）。
- 機器可讀的版本是 [`contracts/job/submission_request_errors.json`](../../contracts/job/submission_request_errors.json)（`codes` 是代碼表，`cases` 是「請求 → 代碼」案例，說明見 [`contracts/job/README.md`](../../contracts/job/README.md)）；Go 與 Python 的測試都讀它。檔案和 spec 不同時以 spec 為準。代碼的定義在 `submission_error_codes.go`，已發布的數值不能改。
- `submit_rejected` 紀錄的 400 另外帶 `error_code`（JSON 整數）與 `error_meaning`（代碼的白話意思），`reason` 與 `detail` 照舊；404、405、409、503 的紀錄與回應都不帶代碼。
- Lambda 入口收到的事件是 JSON 物件、不是背景 worker 的事件，卻讀不成 API Gateway 的請求格式（例如標頭不是物件；只有直接呼叫函式時才可能發生，經 API Gateway 不會發生）時，也一樣帶代碼，是 2042，並寫一筆 `reason` 為 `unreadable_event` 的 `submit_rejected` 紀錄；紀錄不含事件內容。連事件種類都分不出來時（例如最外層是陣列，或 `_worker_type` 不是字串），這次呼叫以函式錯誤「Lambda 事件格式錯誤」結束，沒有代碼也沒有這筆紀錄。

### 派送結果的三種分類

| 分類 | 情況 | 處理 |
| --- | --- | --- |
| 已確認 | Lambda 回 HTTP 202 | 呼叫任務服務的 `confirm_dispatch`，依它回報的 `next` 回 202（`accepted`）或 500（`failed`） |
| 結果不明 | 逾時、沒有回應、限流、函式更新中、服務端錯誤，以及任何無法分類的錯誤 | 不呼叫任務服務，任務維持處理中，回 503 |
| 確定拒絕 | 權限不足、函式不存在、請求無效或過大（HTTP 400、403、404、413） | **第一次提交**（`create` 回 `created` 是 true）：呼叫任務服務的 `reject_dispatch`，由任務服務把任務改為 `failed`，依它回報的 `next` 回 500（`failed`），任務已被受理時回 202（`accepted`）。<br>**重送**（`created` 是 false）：不呼叫任務服務，任務維持處理中，回 503 |

重送時不把任務改成失敗，是因為先前可能已經派送過同一個任務，那次的事件可能已經送達，只是沒有記錄到；這次被拒絕，證明不了先前的沒有送達。代價是權限真的壞掉時，重送的任務要到 8 分鐘期限才會失敗。通常問題還是馬上看得到，因為第一次提交會立刻回 500；例外是第一次的 `create` 已寫入任務、但 Go 沒收到回應（回 503、沒有派送），之後的重送只會看到 503，要從 error 等級的 `dispatch_failure` 發現。一般任務（`POST /api/photos`）用同一套規則。

判斷只看 SDK 回傳的錯誤代碼與 HTTP 狀態碼，不看錯誤訊息文字；無法判斷時一律當成「結果不明」，避免把可能已送達的任務永久標為失敗。每次派送只呼叫一次 Lambda，刻意停用 SDK 的自動重試；要不要再派送，交給客戶端以同一把 `Idempotency-Key` 重送時決定。派送失敗的原因分類寫在 `dispatch_failure` 紀錄。`confirm_dispatch` 或 `reject_dispatch` 本身出錯（任何錯誤代號、被節流、逾時等）時回 503；回報的 `next` 不是這個操作該有的值時也回 503（紀錄的 `reason` 是 `job_service_unexpected_next`）。

### 同鍵重送與重新派送

同一把 `Idempotency-Key` 再次送達時，不會建立第二個任務：提交入口一樣呼叫 `create`，任務服務讀回既有任務，依重送規則判斷，提交入口只看 `next` 與錯誤代號：

- 綁定其他文章、不是 AI 任務，或不符的欄位是 Go 還不認得的值：`conflict`，回 409。
- 已受理（已確認派送，或 worker 已認領），或任務已完成（`next` 是 `accepted`）：回 202 與原任務 ID，不再派送。
- 已失敗而且沒有受理紀錄，例如第一次提交的派送被確定拒絕（`next` 是 `failed`）：回 500 與已保存的錯誤說明，不再派送。處理中、已逾期、尚未確認也沒被認領的任務，由任務服務就地改為 `failed`（說明為「AI 解析逾時，請重新提交文章。」），同樣回 `failed`。
- 處理中、未逾期、尚未確認也沒被認領（`next` 是 `dispatch`）：**重新派送同一個任務**。已確認和結果不明的回應與第一次提交相同；確定拒絕時和結果不明一樣回 503，任務維持處理中，不呼叫 `reject_dispatch`（理由見上一節）。重複派送是安全的，因為 worker 認領時帶著自己的認領代號，任務服務對每個任務只接受第一個認領，所以每個任務最多只會啟動一次付費解析。
- 其餘情況（例如寫入反覆競爭回 `unavailable`、保存的任務資料格式錯誤回 `malformed`）：回 503，不派送。

和直接讀寫 S3 的做法比，有一處行為不同：確認派送時，若任務服務發現任務是沒有受理紀錄的 `failed`，現在回 500 與已保存的錯誤說明（原本回 503）。

## 任務期限與解析期限

任務期限是**提交後 8 分鐘**：6 分鐘給解析視窗，2 分鐘給非同步事件排隊，總長須小於 Web 的 10 分鐘輪詢上限。期限以 UTC Unix 秒保存在 `expires_at`，由任務服務在 `create` 建立任務時寫入。

背景事件在 Lambda 的非同步佇列裡最多保留 480 秒，等於任務期限（`infra/ai-parser.yaml` 的 `GoEventInvokeConfig`；worker 回傳錯誤時最多再重試 2 次，被節流時在保留時間內一直重送）。待滿就丟棄，並算進 Go 函式的 `AsyncEventsDropped`：事件在任務建立之後才派送，所以這時任務一定已經逾期，丟掉不改變結果，任務由狀態查詢收斂成逾時失敗。改任務期限時要一起改這個設定，`infra/contract/aiparser/event_invoke_config_test.go` 會檢查兩者相等。

逾期的任務會收斂成 `failed`，說明為「AI 解析逾時，請重新提交文章。」。判斷期限與寫入都由任務服務負責，Go 不比對期限，也不保留逾時說明的副本。收斂可能發生在：

- worker 認領時任務已逾期：任務服務回 `expired`（它已把任務改為逾時失敗），worker 不啟動解析，記一筆 `terminal_status` 為 `failed` 的 `job_summary`。
- worker 解析途中發現解析期限已到：不發布照片，送 `fail` 並帶 `timed_out: true`，逾時結果由任務服務寫入。
- worker 的結果在期限之後才送到任務服務（`complete` 或 `fail`）：任務服務以它處理這次呼叫的時間比對期限，逾期的結果不會成為 `completed`，任務改成逾時失敗；這件事記在任務服務日誌的 `job_result_ignored`（見[任務服務客戶端](#任務服務客戶端)）。
- Python 後端狀態查詢發現逾期：同樣由條件寫入收斂。
- 用同一把 `Idempotency-Key` 重送時，`create` 發現任務已逾期且從未被受理：任務服務同樣收斂，回報 `next` 是 `failed`，提交入口直接回 500。

任務服務對任務的所有寫入都使用 ETag 條件，競爭時會重讀任務，保留別人先寫入的終態，不會互相覆蓋；規則見 [`apps/backend/src/jobs/service.py`](../backend/src/jobs/service.py) 的模組說明。

**解析期限**：worker 認領任務後，會把解析必須結束的時間定為下面三者中最早的一個，其中「保留時間」是留給保存結果的 20 秒：

- 任務期限 `expires_at` 減保留時間。
- Lambda 執行期限減保留時間。
- 解析器自己的視窗：從開始解析算起 6 分鐘減保留時間，也就是 5 分 40 秒。

提交後很快被認領時，第三項最早；事件排隊較久時，前兩項會讓解析時間更短。認領時已經沒有時間就不啟動解析；解析期限到了之後，不會再開始任何模型呼叫，也不會退回 SmartEditor 圖片規則，任務以失敗收斂。

## 背景 worker

worker 收到事件後（事件只帶 `_worker_type` 與 `job_id`，文章網址由 `claim` 回傳的任務取得），依下面的順序執行，所有任務的讀寫都經任務服務：

1. 驗證事件類型、`job_id` 與 Lambda request id（認領時一定要帶它，缺少時直接回傳錯誤，不呼叫任務服務）。
2. **先檢查解析器**。解析器不可用時，依原因分兩種處理，兩種都只在紀錄留下設定錯誤的分類，不含金鑰：
   - **暫時性**（讀取 Anthropic 金鑰失敗，分類 `secret_read_failed`）：先在冷卻時間過後嘗試重讀；仍然讀不到時，**不呼叫任務服務**，任務維持處理中、不認領，worker 回傳錯誤讓 Lambda 重送背景事件，等金鑰讀取恢復後再處理。這一步一定排在認領之前：認領之後重送的事件會用新的認領代號，認領不到同一個任務。
   - **永久性**（金鑰、模型名稱或圖片主機設定有誤，secret 讀取被拒絕（分類 `secret_inaccessible`），secret 內容格式錯誤）：不重讀，繼續下一步認領，認領成功後直接送 `fail`，說明為「服務暫時無法解析這篇文章，請稍後再重新提交。」，讓使用者盡快看到原因。
3. **認領**：以新的隨機認領代號（小寫 UUID，每次處理事件都產生一個）與這次呼叫的 Lambda request id 呼叫 `claim`，**只有認領成功的事件才會呼叫解析器**。Lambda 重送同一個背景事件時代號不同，任務服務回 `already_claimed`，所以重複的事件是安全的。認領的結果：
   - 成功：繼續往下。
   - `already_claimed`、`not_processing`（任務已完成或已失敗）、`not_found`：結束，不回傳錯誤。
   - `expired`：任務服務已把任務改成逾時失敗，記一筆 `terminal_status` 為 `failed` 的 `job_summary` 後結束，不回傳錯誤。
   - 呼叫失敗，而且不是被節流（逾時、連線錯誤、函式錯誤、回應不是 JSON 物件或形狀不對）：結果不明，任務服務可能已經寫入認領才逾時或失敗，所以以**同一個認領代號再呼叫一次**，同一個代號會得到相同的結果；再呼叫仍失敗就回傳錯誤。
   - 被節流：這次呼叫沒有執行，直接回傳錯誤，讓 Lambda 重送事件。
   - 其他代號（例如 `conflict`、`unavailable`）：回傳錯誤，讓 Lambda 重送事件。
4. 認領回來的 `blog_url` 不是正規化後的結果（只有資料被改壞時才會發生）：不解析，寫一筆 `parse_failed` 紀錄（分類 `article_url_invalid`，等級是 error，不含網址），送 `fail`，說明為「文章解析失敗，請稍後再重新提交。」。
5. 在解析期限內呼叫解析器（見上一節）。
6. 解析結束後先寫模型呼叫紀錄，再以非同步呼叫把結果寫回：
   - 解析期限已到：寫一筆 `parse_failed` 紀錄（分類 `extraction_deadline`），送 `fail` 並帶 `timed_out: true`；解析器隨期限一起回傳的結果一律捨棄。
   - 解析失敗：寫一筆 `parse_failed` 紀錄，送 `fail`，結果只含依失敗分類選定的固定說明（見下表）。
   - 解析成功：送 `complete`。
   - **256 KiB 上限**：`complete` 的請求內容（實際送出的 JSON）超過 256 KiB 時，客戶端不會送出它；worker 改送 `fail`，說明為「解析出來的照片資料太多，無法保存，請改用照片較少的文章。」，並寫入 `result_too_large` 紀錄。剛好 256 KiB 仍送 `complete`。
7. 任務合計紀錄（`job_summary`）在 `complete` 或 `fail` 送出成功之後才寫，狀態是送出的狀態；送出失敗時 worker 回傳錯誤、不寫合計紀錄。`complete` 與 `fail` 是非同步呼叫，送出成功只代表事件已排進佇列；若任務服務之後因逾期或任務已被收斂而忽略這個結果，要看任務服務日誌的 `job_result_ignored`（見[任務服務客戶端](#任務服務客戶端)）。送出失敗而回傳錯誤時，Lambda 重送的事件會拿到 `already_claimed` 而結束，任務之後由期限收斂成逾時失敗。

解析失敗時，任務的 `errors` 只保存依失敗分類選定的一句固定白話說明，不帶入底層錯誤文字、網址、金鑰或遠端回應內容；分類代號另外寫進 `parse_failed` 紀錄的 `failure_category` 欄位，方便查原因（`extraction_deadline` 的說明由任務服務寫入，worker 只送 `timed_out`）：

| 分類代號 | 情況 | 使用者看到的說明 |
|---|---|---|
| `article_not_found` | 文章不存在：讀不到正文，而且桌面版、`mainFrame` 或手機版對這篇文章回 404，或頁面含有 Naver 的刪除說明 | 找不到這篇文章，可能已被刪除，或網址有誤。 |
| `article_unreadable` | 讀不到文章，或讀到的不是同一篇文章 | 無法讀取這篇文章，請確認網址是否正確，或稍後再試。 |
| `no_body_photo` | 判斷不出哪些候選是正文照片 | 這篇文章找不到可下載的照片，請確認網址是否正確。 |
| `photos_unverifiable` | 選中的照片全部無法驗證 | 文章中的照片暫時無法下載，請稍後再試。 |
| `model_unavailable` | AI 解析服務暫時無法完成 | AI 解析服務暫時無法完成，請稍後再試。 |
| `article_url_invalid` | 任務保存的文章網址不是正規化後的結果，沒有開始解析（紀錄等級為 ERROR，代表任務資料被改壞） | 文章解析失敗，請稍後再重新提交。 |
| `extraction_deadline` | 解析期限已到 | AI 解析逾時，請重新提交文章。 |
| `other` | 其他尚未歸類的失敗（紀錄等級為 ERROR，值得留意） | AI 解析失敗，請稍後重新提交文章。 |

`article_not_found` 是唯一也寫進任務結果的分類：送出的 `result` 多一個 `failure_category: "article_not_found"`，`GET /api/jobs/{job_id}` 依它回 HTTP 404；其他分類的結果沒有這個欄位，查詢回 HTTP 500。這些失敗都發生在 worker 認領之後，所以以同一把 `Idempotency-Key` 重送時，不論哪一種分類，`POST /api/photos/agent` 都回 HTTP 202，不重新解析；結果要查詢任務才知道。

## 解析流程

由 Go 讀文章、收集候選照片並驗證，Claude 只負責判斷哪些候選是正文照片，不能自行提供網址。每篇文章最多呼叫模型一次。

1. **讀文章**：只連 `blog.naver.com` 與 `m.blog.naver.com`，最多跟隨 4 次重新導向，頁面上限 4 MiB，單次請求逾時 15 秒。先讀桌面版（含 `mainFrame`）；桌面版讀不到、`mainFrame` 有問題或找不到正文時，改讀手機版。最終網址必須仍是同一篇文章：`/{blogId}/{logNo}`、`/PostView.naver`、`/PostView.nhn`、`/{blogId}?logNo=...` 這四種單篇文章寫法，只要部落格 ID 與文章編號相同就都算同一篇（例如桌面版被導到 `PostView.nhn` 的同一篇，照常讀那一頁，不必改讀手機版），判斷和提交入口共用同一個函式（見[文章網址規則](#文章網址規則)）。桌面版最終網址屬於其他文章時直接失敗，不改讀手機版。桌面版內嵌的 `mainFrame` 例外：它的來源只接受 `/PostView.naver`，指向同一篇的 `/PostView.nhn` 等其他寫法時不會請求那個頁面，改讀手機版。途中看到文章不存在的證據（見上表的 `article_not_found`）時照樣讀完，讀得到正文就照常完成；讀不到正文才以文章不存在失敗。文章讀不到就失敗，**不呼叫模型**，所以不會產生模型費用。
2. **收集候選**：收集來自核准圖片主機（`IMAGE_HOSTS`）的 HTTPS 圖片，依出現順序從 1 編號，同一個網址重複引用只留第一個。頁面有 SmartEditor 的正文區（`se-main-container`）時只收正文區內的圖片，不限 `se-image-resource`；沒有正文區時（例如舊版編輯器）改收整頁的圖片。圖片來源先取 `data-lazy-src`，沒有再取 `src`；沒有來源、不是 HTTPS 或主機未核准的圖片不會成為候選，也不會被請求。
3. **沒有候選就直接完成**：文章讀到了、正文區也確實有可讀內容，卻沒有任何候選時，以空陣列完成任務，不呼叫模型。
4. **模型挑選**：把候選清單交給模型，請它挑出正文照片。請求使用 structured outputs，要求回答 `{"photo_ids": [...]}`（候選編號，依文章順序），不使用工具，也不送圖片。每個候選只帶文字特徵：編號、是否在正文區、所屬模組類型、class、頁面標示的寬高、圖片主機與檔名、alt、照片說明、前後最近的文字（過長會截短）。清單裡的文字只是待判斷的資料，提示明講不可當成指示。
5. **只驗證選中的候選**：選中的編號依文章順序排列後，才對這些候選驗證網址與尺寸；沒被選中的候選不發出任何請求。
6. **發布**：至少一張通過驗證就以 `completed` 發布，發布的網址一律是 Go 驗證過的網址。

### 模型回應無法使用與退路

下列情況都改用 **SmartEditor 圖片規則**（選取正文區內 class 含 `se-image-resource` 的候選），並在任務合計紀錄標記挑選來源為 `heuristic_fallback`：

- 模型呼叫失敗，包含 SDK 重試用盡，例如 API 回了錯誤（401、429、529 等）或連線失敗。
- 模型回應無法使用：回應不是正常結束、不是只有 `photo_ids` 的 JSON、有不認得的候選編號，或有重複的編號。
- 模型回了空陣列，但規則選得到照片：空答案與規則不一致，視為無法使用。
- 候選超過 200 張：**不呼叫模型**，直接用規則。

模型回了空陣列且規則也選不到任何候選時，雙方都認為沒有正文照片，以空陣列完成，挑選來源仍是 `model`。

改用規則卻也選不到任何候選時（例如舊版編輯器的文章：沒有正文區，規則一張也選不到），任務以 `failed` 發布，說明為「這篇文章找不到可下載的照片，請確認網址是否正確。」（分類 `no_body_photo`）。

模型呼叫遇到暫時性錯誤（HTTP 408、409、429、5xx，含 529 overloaded，以及連線錯誤）時，SDK 最多**重試 2 次**；單次請求上限 30 秒，重試也受解析期限限制。解析期限到了（含模型呼叫途中到期）時**不退回規則**，任務以失敗收斂。

### 照片驗證

1. **逐張驗證**：讀取圖片檔頭確認格式與尺寸（最多讀 1 MiB，不下載整張圖片），支援 JPEG、PNG、GIF 與 **WebP**，寬、高各不超過 30000 像素，總像素不超過 4 億；同時最多驗證 4 張。驗證通過後再嘗試改用 `w3840` 的高畫質版本，只有確認是同一張圖且像素較大時才採用。
2. **單張失敗略過**：選中的照片中，單張的問題（HTTP 錯誤、尺寸無法驗證、被導向未核准的目的地、單張請求逾時）只略過那一張，並在結果 `errors` 記一則「第 N 張照片無法驗證，已略過。」；N 是該照片在**選中照片**中的順序（從 1 起算）。對未核准的目的地不會發出請求。
3. **全部失敗才失敗**：選中的照片全部無法驗證時，任務以 `failed` 發布，說明為「文章中的照片暫時無法下載，請稍後再試。」（分類 `photos_unverifiable`）。
4. **張數**：`total_images` 是選中的照片張數（已驗證加略過），所以等於 `successful_downloads` 加 `failure_downloads`；選中的照片升級後若指向同一張圖，只算一張。

## 結構化紀錄與用量

worker、提交入口與任務服務客戶端以 JSON 格式把紀錄寫到標準輸出（CloudWatch Logs），每筆一行，用 `event` 欄位區分種類，任務相關的紀錄都帶 `job_id`。紀錄只有數字與分類，不含模型輸出文字、文章內容、照片網址、候選編號或金鑰。

| `event` | 時機 | 主要欄位 |
| --- | --- | --- |
| `model_call` | 每次模型呼叫一筆（每篇文章最多一次）。成功為 info，其他結果為 warn | `job_id`、`call_number`、`http_attempts`（實際送出的 HTTP 請求次數，含 SDK 重試）、`outcome`（`success`、`api_error`、`transport_error`、`unverifiable`）、`http_status`、`api_error_type`（兩者有值才輸出）、`input_tokens`、`output_tokens`、`cache_creation_input_tokens`、`cache_read_input_tokens` |
| `job_summary` | 任務進入終態時一筆：worker 的 `complete` 或 `fail` 送出成功之後（狀態是送出的狀態），或 `claim` 回 `expired` 時（狀態是 `failed`）；送出失敗時不寫 | `job_id`、`terminal_status`、`photo_count`、`failed_photo_count`、`total_input_tokens`、`total_output_tokens`、`total_cache_creation_input_tokens`、`total_cache_read_input_tokens`、`elapsed_seconds`，以及挑選結果的欄位（見下表） |
| `parser_unavailable` | 解析器無法使用時。**暫時性**（`config_error` 為 `secret_read_failed`）：warn，任務維持處理中，回傳錯誤讓 Lambda 重送背景事件。**永久性**（其他分類，包含 `secret_inaccessible`）：error，在送出 `fail` 之前先寫，訊息是「任務將改為失敗」；`fail` 送出成功後另有一筆 `job_summary` | `job_id`、`config_error`（設定錯誤的分類） |
| `parse_failed` | 解析失敗、任務即將改存為失敗時（包含解析期限已到，以及任務保存的網址不對而沒有解析）。分類 `other` 與 `article_url_invalid` 為 error，其他分類為 warn | `job_id`、`failure_category`（失敗分類：`article_not_found`、`article_unreadable`、`no_body_photo`、`photos_unverifiable`、`model_unavailable`、`article_url_invalid`、`extraction_deadline`、`other`，意思見[背景 worker](#背景-worker)） |
| `submit_rejected` | 提交入口沒有受理請求（回 400、404、405、409 或 503）時。三種 503 不寫這一筆：派送結果不明、重送時派送被確定拒絕（兩者改查 `dispatch_failure`），以及函式初始化失敗、沒有提交入口（查啟動時的「Lambda 初始化失敗」）。同時執行數達到上限時函式不會執行，也沒有任何紀錄（查 `Throttles` 指標）。依情況為 info 或 warn；`reason` 為 `uncoded_rejection`（檢查請求時回了沒有錯誤代碼的錯誤，是程式錯誤，回 503）時為 error | `job_id`（已知才有）、`http_status`、`reason`（沒有受理的原因分類；與任務服務有關的六個原因見[任務服務客戶端](#任務服務客戶端)）、`error_code`（JSON 整數）與 `error_meaning`（代碼的白話意思；只有回 400 的紀錄才帶，見[回應碼與錯誤訊息](#回應碼與錯誤訊息)，404、405、409、503 不帶）、`detail`（`reason` 為 `invalid_request` 時，說明哪一項驗證沒通過）、`job_service_operation` 與 `job_service_outcome`（`reason` 為 `job_service_rule_error`、`job_service_call_failed` 或 `job_service_unexpected_next` 時，呼叫的操作與錯誤代號或失敗分類） |
| `dispatch_failure` | 背景任務派送失敗時 | `job_id`、`failure_kind`（`rejected` 為 error：第一次提交時任務將保存為失敗，重送時任務維持處理中，看訊息分辨；`outcome_unknown` 為 warn，任務維持處理中）、`error_type`、`error_code`、`error_http_status`（有才輸出） |
| `job_service_call` | 每次呼叫任務服務結束時一筆。`ok` 與 `queued` 為 info，任務服務回規則錯誤為 warn，呼叫失敗為 error（只有 `request_too_large` 為 warn） | `op`、`job_id`、`outcome`、`duration_ms`，以及選用的 `next`、`error_code`、`error_http_status`（欄位的意思見[任務服務客戶端](#任務服務客戶端)） |
| `result_too_large` | 解析結果太大、`complete` 的請求內容超過 256 KiB，worker 改送 `fail` 時（warn） | `job_id`、`image_url_count`、`max_request_bytes`（大小上限，單位是位元組） |

`job_summary` 的挑選結果欄位，用來比較模型與 SmartEditor 圖片規則的挑選結果：

| 欄位 | 說明 |
| --- | --- |
| `selection_source` | 發布的照片由誰挑選：`model`（模型，含模型與規則都認為沒有正文照片）或 `heuristic_fallback`（改用 SmartEditor 圖片規則）。沒有挑選照片的任務（逾期、解析器不可用、文章讀不到、沒有候選照片，或解析期限在挑選完成前到期）沒有這個欄位。 |
| `model_selected_count` | 模型選中的張數。模型沒有給出可用回答（呼叫失敗、回應無法使用、候選過多而沒有呼叫）時為 0。 |
| `rule_selected_count` | SmartEditor 圖片規則選中的張數；沒有走到挑選時為 0。 |
| `model_only_count` | 模型選了、規則沒選的張數。 |
| `rule_only_count` | 規則選了、模型沒選的張數。改用規則時模型清單視為空，所以會等於 `rule_selected_count`，要比較兩者的差異時請先篩選 `selection_source = "model"`。 |

後四個欄位一律輸出，沒有時為 0。例如模型選了 23 張，其中 1 張不符合規則，規則選了 22 張：

```json
{"time":"2026-12-01T10:00:00.123456+08:00","level":"INFO","msg":"AI 解析任務已進入終態","event":"job_summary","job_id":"<job_id>","terminal_status":"completed","photo_count":23,"failed_photo_count":0,"total_input_tokens":4000,"total_output_tokens":90,"total_cache_creation_input_tokens":0,"total_cache_read_input_tokens":0,"elapsed_seconds":3.2,"selection_source":"model","model_selected_count":23,"rule_selected_count":22,"model_only_count":1,"rule_only_count":0}
```

（數值為示意。）

`job_id` 就是提交時的 `Idempotency-Key`。要查某個任務的 token 用量與挑選結果，可在 CloudWatch Logs Insights 依 `job_id` 查詢（同一個任務的 `job_service_call` 紀錄也會出現，`op`、`next` 與 `duration_ms` 是它的欄位，可以看到每次呼叫任務服務的操作、任務服務回報的下一步與往返時間）：

```text
fields @timestamp, event, op, next, duration_ms, reason, failure_kind, failure_category, terminal_status, call_number, http_attempts, outcome, input_tokens, output_tokens, total_input_tokens, total_output_tokens, selection_source, model_selected_count, rule_selected_count, model_only_count, rule_only_count
| filter job_id = "<job_id>"
| sort @timestamp asc
```

`model_call` 是每次呼叫的用量，`job_summary` 的 `total_*` 是該任務所有呼叫的合計。逾期、解析器不可用、文章讀不到或候選過多而沒有呼叫模型的任務，合計為 0。每篇文章的模型費用，可由 `total_*` 乘上模型單價得出。

## 相依套件

模型呼叫使用 Anthropic 官方 Go SDK：`github.com/anthropics/anthropic-sdk-go/v2`（版本見 `go.mod`）。其他主要相依套件有 AWS SDK for Go v2（Lambda、Secrets Manager；Go 不直接讀寫 S3，沒有 S3 的 SDK）、`golang.org/x/net/html`（解析文章 HTML）與 `golang.org/x/image/webp`（WebP 圖片）。

## 環境變數

| 名稱 | 說明 |
| --- | --- |
| `JOB_SERVICE_FUNCTION_NAME` | 必要。任務服務 Lambda 函式的名稱或 ARN（部署的值是 ARN，由 `infra/ai-parser.yaml` 匯入 `<環境>-JobServiceFunctionArn`）；提交入口與背景 worker 都用它存取任務。缺少或只有空白時初始化失敗，之後每個提交請求都回 503，背景事件回傳錯誤。 |
| `ANTHROPIC_SECRET_ARN` | 部署時必要。存放 Anthropic 金鑰的 Secrets Manager secret 完整 ARN；secret 內容須是 JSON 物件，且 `ANTHROPIC_API_KEY` 欄位是非空白文字。讀取方式見[金鑰讀取](#金鑰讀取)。讀不到時**不會**退回使用環境變數裡的金鑰。金鑰本身不放進函式設定。 |
| `ANTHROPIC_MODEL` | 必要。Anthropic 模型名稱，只接受英數字、`.`、`_`、`-`，且以英數字開頭，長度最多 128。 |
| `IMAGE_HOSTS` | 必要。核准的圖片主機，以逗號分隔，目前只接受 `postfiles.pstatic.net`、`mblogthumb-phinf.pstatic.net` 與 `blogfiles.pstatic.net` 三個主機；不可空白、重複，或含連接埠與萬用字元。Python 的打包 worker（在打包服務函式）也讀同名的環境變數。 |
| `ANTHROPIC_API_KEY` | **僅供本機替身測試使用**，直接放金鑰。只有沒設 `ANTHROPIC_SECRET_ARN` 時才會讀取；部署的函式設定不會有它。 |

AWS 憑證使用 Lambda 執行角色提供的預設憑證鏈，程式不含靜態憑證。

### 金鑰讀取

Lambda 初始化時會向 Secrets Manager 讀取一次金鑰（每次讀取最多等 5 秒），讀到的金鑰只存在記憶體中。讀取結果分兩種：

- **暫時性失敗**（分類 `secret_read_failed`）：讀取呼叫失敗，而且 AWS 沒有回傳下面列出的拒絕錯誤代碼，包含逾時、限流（`ThrottlingException`）、服務端錯誤（`InternalServiceError`）、連線中斷與無法辨識的錯誤，稍後重讀可能就成功。不會把失敗結果留在整個執行環境裡。冷卻 30 秒後，下一次請求（提交入口的就緒檢查或背景事件）會重新讀取，讀取成功才建立解析器並保存；冷卻期間的請求不會再碰 Secrets Manager。重讀成功前，提交入口回 503，背景事件則讓任務維持處理中並回傳錯誤等待重送（見[背景 worker](#背景-worker)）。
- **永久性設定錯誤**：重讀也不會改變結果，所以不會重讀；背景事件會把任務改為失敗。包含：
  - **secret 讀取被拒絕**（分類 `secret_inaccessible`）：程式依 AWS 回傳的錯誤代碼判斷，權限不足（`AccessDeniedException`）、找不到 secret（`ResourceNotFoundException`）、參數或請求有誤（`InvalidParameterException`、`InvalidRequestException`）、解密失敗（`DecryptionFailure`）都屬於這一類，白話說就是 Lambda 角色無法讀取或找不到這個 secret，要修正 ARN 或角色權限後，讓新的執行環境重新讀取才會恢復。
  - secret 內容格式不符（`secret_invalid`）、模型名稱不合規則、圖片主機清單錯誤、沒有金鑰等其他設定錯誤。

金鑰讀取成功後就不再重讀，所以輪替金鑰時，用 `put-secret-value` 更新同一個 secret，之後新建立的執行環境才會讀到新值。

## 工具鏈與本機驗證

Dockerfile 使用 Go 1.27.4 建置 Linux Lambda 執行檔，並依 Docker BuildKit 目標架構（`TARGETARCH`）產生 amd64 或 arm64 映像；部署時（Deploy Test 與 Backend Go CD）一律以 `--platform linux/amd64` 建置，與函式的 `x86_64` 架構一致，並關閉 provenance 與 SBOM（Lambda 只接受單一映像的 manifest，不接受 manifest list）。版號放在 `apps/backend-go/VERSION`，不影響執行檔。

在 `apps/backend-go/` 執行：

```bash
gofmt -l .               # 必須沒有任何輸出
go vet ./...
go test -race -count=1 ./...
```

測試使用任務服務替身（`helpers_test.go` 的 `fakeJobService`：測試指定每個操作要回的結果，替身記錄收到的請求）與本機伺服器，不需要真實的 Anthropic 金鑰或 AWS 帳號，涵蓋提交與回應碼（依任務服務的 `next` 與錯誤代號）、背景派送、worker 的檢查解析器、認領與寫回的順序、解析流程、模型與規則的挑選差異、結構化紀錄與金鑰讀取。任務規則本身（受理、期限、條件寫入競爭）由 Python 任務服務的測試涵蓋（`apps/backend/tests/test_job_service_writes.py` 與共用範例），Go 不重寫一份。測試會讀取 repo 根目錄 `contracts/job/` 的四份共用檔案：任務案例 `../../contracts/job/cases.json`（Python 後端也讀取它）、任務服務操作的請求與回應範例 `../../contracts/job/operations.json`、文章網址案例 `../../contracts/job/blog_urls.json`（Python 後端與 Web 也讀取它），以及提交請求的錯誤代碼表與案例 `../../contracts/job/submission_request_errors.json`（Python 後端也讀取它）；`submission_error_codes_test.go` 用 `go/parser` 讀 `submission_error_codes.go` 的常數，確認常數的名稱（去掉型別前綴、轉成大寫底線之後）、數值與說明和 `codes` 逐一相同、不多也不少；`http_test.go` 的 `TestSubmitAgreesWithSharedSubmissionRequestCases` 把 `cases` 逐筆組成請求送進提交入口，確認 400、訊息後面的錯誤代碼、`submit_rejected` 紀錄的 `error_code` 與 `error_meaning`，而且沒有呼叫任務服務也沒有派送；`http_test.go` 的 `TestNormalizeBlogURLMatchesSharedCases` 逐筆比對 `NormalizeBlogURL`（接受的案例要回傳 `normalized`，`normalized` 是 `null` 的案例要回傳錯誤），`TestSubmitRejectsSpellingsThatTheWebRejects` 確認七種原本 Go 會受理的寫法（見[文章網址規則](#文章網址規則)）經提交入口回 400、不呼叫任務服務、不派送；`job_service_client_test.go` 逐一比對範例，確認客戶端組出的請求和範例的 `request` 相同，範例的 `response` 解讀成測試裡以範例名稱為鍵的預期結果（範例沒有預期結果、也不在 `examplesNotSentByGoClient` 時失敗並列出名稱，所以任務服務新增範例時，Go 一定要跟著二選一：在 `sharedJobExampleExpectations` 補上預期結果，或確定 Go 客戶端不會送出它時，把名稱加進 `examplesNotSentByGoClient`；`complete_bad_request` 這種客戶端不會送出的範例，以「無法組出請求」確認。`examplesNotSentByGoClient` 目前列了八個範例：一般任務的四個（`parser` 是 `regular`；Go 只建立與認領 `parser` 是 `ai` 的任務）與 `save_extraction_log` 的四個（Go 沒有這個操作，也沒有對應的常數），測試對清單裡的範例不檢查，也不需要預期結果。略過清單的規則：清單明確列出範例名稱，不依 `parser` 或 `op` 自動略過，所以之後真正需要 Go 處理的範例不會被悄悄漏掉；清單裡的名稱不是檔案裡的範例（範例被改名或刪除了）時，測試也會失敗並列出名稱，清單才不會留下過期的名稱；同一個範例不能同時有預期結果又在清單裡），Python 的 `tests/test_job_operation_contracts.py` 則以任務服務的實際行為確認同一份範例，兩邊的解讀因此一致（見 [`contracts/job/README.md`](../../contracts/job/README.md)）。測試也會讀取 `../../infra/` 的 CloudFormation 模板（`infra_contract_test.go` 只核對 Go 常數與模板字面值一致）。這些檢查也由 `.github/workflows/backend-go-ci.yml` 在 CI 執行。

### 命名規則

型別、常數、變數、欄位與函式的名稱**不縮寫**：不用 `Op`、`Req`、`Resp`、`Cfg` 這類，改用完整單字（例如 `Operation`、`Request`、`Response`、`Config`）；Go 慣例的哨兵錯誤 `ErrXxx` 可以保留。同一個概念在 Python 已經有名稱時，沿用同一個名稱，兩邊對照閱讀與搜尋才找得到同一個詞：任務服務的操作名稱、錯誤代號與下一步，Go 的 `JobServiceOperation`、`JobServiceErrorCode`、`JobSubmissionNext` 對應 `apps/backend/src/data_models.py` 的同名型別；常數以完整的型別名稱為前綴，例如 `JobServiceOperationCreate`、`JobServiceErrorCodeNotFound`、`JobSubmissionNextDispatch`。Python 沒有對應名稱的概念（例如呼叫失敗的分類 `CallFailureKind`）也用完整單字。新增或改名時，Python 與 Go 兩邊一起改。任務服務請求的 `op` 欄位是既有的介面名稱，不受這條規則影響（Go 紀錄的 `op` 欄位也是同一個名稱）。寫法和 [`apps/backend/CLAUDE.md`](../backend/CLAUDE.md) 的「命名」一致。

### 測試範圍與 `infra/contract` 的分工

模板的檢查依性質分兩處，避免同一件事檢查兩次，也避免 Go Lambda 的測試套件去解析整份模板的結構：

| 檢查 | 位置 | 由哪個 CI 執行 |
| --- | --- | --- |
| Go 常數與模板字面值的一致性：API 模板的 AI 路由與呼叫權限路徑等於 `agentPhotoPath`、模型名稱符合 Go 的規則、Go 函式的環境變數只有 `ANTHROPIC_SECRET_ARN` 而沒有 `ANTHROPIC_API_KEY`、模板裡匯入任務服務函式 ARN 的環境變數名稱等於 Go 讀取的 `JOB_SERVICE_FUNCTION_NAME`、兩份模板（`infra/photo-resources.yaml`、`infra/ai-parser.yaml`）的圖片主機清單等於 Go 的核准清單 | `apps/backend-go/infra_contract_test.go` | Backend Go CI |
| AI 解析器模板 `infra/ai-parser.yaml` 的結構不變量：Go 角色只對單一 secret 授權、角色沒有任何 S3 權限、角色呼叫任務服務的權限只涵蓋匯入的那一個函式 ARN、刪除政策分類、export 名稱、權限邊界、環境變數與固定值；任務服務函式 ARN 以 `Fn::ImportValue` 匯入，而且 `infra/photo-resources.yaml` 以同一個名稱匯出，模板沒有儲存桶資源與儲存桶名稱（照片儲存桶與 photo-storage 的對照在 `infra/contract/platform`） | `infra/contract/aiparser` | Backend Go CI |
| photo-resources 模板（`infra/photo-resources.yaml`）的結構不變量：不含 Go 資源、刪除政策分類、自呼叫權限、export 名稱、正式環境沒有公開入口 | `infra/contract/shared` | Backend CI 的模板檢查 job |
| 平台的 API Gateway 模板（`infra/platform/api-gateway.yaml`）的結構不變量：AI 路由、整合與呼叫權限在測試與正式兩個環境一律建立（沒有開關）、刪除政策分類、匯入的名稱都有對應的 export、正式環境沒有公開入口 | `infra/contract/platform` | Platform CI 的 `contract-tests` job |
| 帳戶基礎模板 `infra/account-bootstrap.yaml` 的信任與權限範圍，以及模板與參數檔不含帳號 ID | `infra/contract/account` | Infra CI |
| workflow 的結構：觸發條件、來源條件、權限分配、concurrency、映像標籤格式、每次部署都傳入參數檔，以及 Backend Go CD 的版號檔、略過、與 Python、平台兩條發版線互不重疊 | `infra/contract/workflows` | Infra CI |

在 repo 根目錄可以這樣在本機執行 `infra/contract`：

```bash
cd infra/contract
go test -race -count=1 ./...
```

## 部署與發版

兩個環境共用同一份 AI 解析器模板（`infra/ai-parser.yaml`），以參數 `Environment` 區分；API 的 `POST /api/photos/agent` 路由、整合與呼叫權限在兩個環境都有（沒有開關，由 `infra/platform/api-gateway.yaml` 一律建立）。

### 測試環境的部署

測試環境由手動觸發的 **Deploy Test** workflow（`.github/workflows/deploy-test.yml`）部署：輸入要部署的分支或 commit，workflow 以該 commit 建置 Go 與 Python 映像，再以 `main` 上的模板與參數檔依序更新 `test-photo-storage`、`test-photo-resources`、`test-ai-parser` 與 `test-api-gateway`；Anthropic secret 與測試 Web 來源是受保護的值，不經過這個 workflow，由 stack 沿用前值。合併到 `main` 不會部署測試環境。

測試環境的首次建立、受保護值的給定方式、金鑰輪替與其他操作，請見 [`infra/README.md`](../../infra/README.md)。測試的 AI 費用由整個 stage 的節流限制。

### 正式環境的部署：Backend Go CD

Go 有自己的版號與正式部署流程，和 Python 後端各自獨立：

- **版號**：`apps/backend-go/VERSION`，純文字，只有一行 X.Y.Z（第一個發布的版本是 `1.0.1`）。Go 程式、AI 解析器模板（`infra/ai-parser.yaml`）或它的正式參數檔（`infra/params/prod-ai-parser.json`）有變動，都要 bump 這個版號才會部署；新功能或行為變更 bump minor，bug 修正 bump patch（規則見根目錄的 `AGENTS.md`）。
- **流程**：合併到 `main` 後，Backend Go CI 成功會觸發 **Backend Go CD**（`.github/workflows/backend-go-cd.yml`）：在沒有 AWS 權限的 job 以 `apps/backend-go/Dockerfile` 建置 `linux/amd64` 映像，推送到正式 Go ECR repository（標籤 `<版號>-<commit 前 12 碼>`），以 GitHub OIDC 取得正式部署角色，經正式 CloudFormation 執行角色更新 `prod-ai-parser`（傳入 `infra/params/prod-ai-parser.json` 與以 digest 指定的 `GoImageUri`），更新成功後才在部署的 commit 上建立 `backend-go-v<版號>` tag 與 Release。更新失敗時 CloudFormation 回滾，Backend Go CD 失敗，不建立 tag 與 Release。
- **版號已發布時略過，不是失敗**：只改 Go 程式、模板或正式參數檔、沒有 bump 版號的合併，Backend Go CD 不建置、不更新任何 stack，只輸出 notice，逐一註明自上一個 Go tag 以來 `apps/backend-go`、`infra/ai-parser.yaml` 與 `infra/params/prod-ai-parser.json` 各自有沒有變更（每個路徑一行）；有變更代表還沒部署，要 bump 版號才會套用。Backend Go CD 先檢查 tag：tag 已存在就略過，不比對 `main` 宣告的版號；tag 不存在才要求版號等於 `main` 宣告的版號，不相等時失敗（避免較舊的 commit 在較新的版本之後才部署）。
- **與 Python、平台互相獨立**：Backend Go CD 只更新 `prod-ai-parser`，不更新 `prod-photo-resources`（由 Backend CD 負責）與 `prod-api-gateway`（由 Platform CD 負責）；Python 發版（Backend CD）與平台發版（Platform CD）也不會重新部署 Go。三條發版線（Python、Go、平台）共用同一個可重複使用的部署 workflow（`.github/workflows/deploy-component.yml`），保護措施相同（只部署 `main` 上由 push 觸發的 commit、版號必須等於 `main` 宣告的版號、部署 job 不執行該 commit 的腳本等）。同一次合併同時改到發版線之間互相依賴的檔案時，先發提供 export 或讀取資料的一方（規則見 [`infra/README.md`](../../infra/README.md) 的「三條發版線的部署順序」）。
- **正式 secret**：Anthropic 金鑰放在使用者在 Secrets Manager 建立的正式 secret，名稱在 `prod/` 之下，內容是 JSON，頂層欄位是 `ANTHROPIC_API_KEY`（與測試 secret 相同）。secret 的 ARN 含帳號 ID，不寫進 repo 或 GitHub：只在本機第一次建立 `prod-ai-parser` 時給定，之後 Backend Go CD 的更新不傳它，沿用 stack 上的現值。
- **首次建立 `prod-ai-parser`** 與其他正式操作（緊急回復、金鑰輪替）見 [`infra/README.md`](../../infra/README.md)。`prod-ai-parser` 只匯入 `prod-photo-resources` 的 `prod-JobServiceFunctionArn`，所以 `prod-photo-resources` 要先存在。
- **Go 依賴後端的任務服務**：新增任務服務的操作時，先部署 Python 再部署 Go；要移除操作或舊的寫法時，Python 先同時接受新舊兩種，等 Go 改用新的並部署成功，再從 Python 移除舊的（見 [`infra/README.md`](../../infra/README.md) 的「三條發版線的部署順序」）。Go 角色只有寫日誌、呼叫自己、呼叫任務服務與讀取 Anthropic secret 的權限，沒有 S3 權限，所以目前的模板不能搭配早於 Go 1.0.7 的映像（推論，未實測；見同一份文件的「回復的下限」）。

### AI 費用的緊急關閉

正式 AI 路由有節流（每秒 2 個請求、突發 5 個，只限這一條路由），Go 函式最多同時執行 10 個（保留並行數），但都沒有總量上限；建議同時在 Anthropic Console 設定用量上限（Anthropic 帳戶的設定，不在 repo）。需要立刻停止 AI 解析時：

1. **立即止血（stack 外的手動變更，立刻生效、不需要發版）**：由使用者決定，或在使用者同意後，以暫時啟用的 `naver-prod-deployer` 執行。AI 提交會被節流而失敗，不會呼叫模型；Python 路由不受影響。依下面四項處理，完整指令與詳細原因見 [`infra/README.md`](../../infra/README.md) 的「AI 費用的緊急關閉」。

   - **已驗證的做法**：把正式 Go 函式的保留並行數設為 0，Lambda 一律節流這個函式的呼叫：

     ```bash
     aws lambda put-function-concurrency \
       --function-name prod-ai-parser-go-photo-parser \
       --reserved-concurrent-executions 0
     ```

     演練結果（2026-12-03 的上線驗收，已成功）：當時帳戶的 Lambda 並行上限雖然只有 10，仍允許把保留並行數設為 0；設為 0 之後 AI 請求回 HTTP 503（被 Lambda 節流，不會呼叫模型），Python 路由維持正常。

   - **備案（尚未實測）**：只在上面的做法失敗時才使用。改以 `aws apigatewayv2 update-stage` 把正式 stage 中 AI 路由的節流暫時設為每秒 0 個請求、突發 0；預期 AI 提交一律回 HTTP 429，但 API Gateway 是否接受 0 尚未確認。

   - **恢復與確認**：
     - 保留並行數（已驗證的做法）：設回部署中的模板的值（目前是 10，讀取方式見 `infra/README.md`），再以 `get-function-concurrency` 確認。不要用 `delete-function-concurrency`，它會把同時執行的上限一起移除：

       ```bash
       aws lambda put-function-concurrency \
         --function-name prod-ai-parser-go-photo-parser \
         --reserved-concurrent-executions 10
       aws lambda get-function-concurrency --function-name prod-ai-parser-go-photo-parser
       ```

     - 關閉期間先不要更新 `prod-ai-parser`（包含 Backend Go 發版）；非更新不可時，更新一完成就立刻再設一次 0 並確認。發版會不會把它改回模板的值，還沒有實測。也不要用 `backend-go-v1.1.2` 之前的模板做緊急回復，它會移除這個設定，AI 立刻恢復呼叫模型。
     - 恢復要自己做，不要期待 CD 自動恢復；完成後對 `prod-ai-parser` 做漂移偵測，確認沒有差異。
     - 備案：恢復一律以 `update-stage` 把節流設回模板的值（每秒 2 個請求、突發 5 個，詳細指標與 stage 預設相同），以 `aws apigatewayv2 get-stage` 確認與模板相同，再對 `prod-api-gateway` 做漂移偵測確認沒有差異。
     - **備案的節流，CD 不會自動恢復**：CloudFormation 只更新模板中屬性有變的資源，模板沒有變更時重新部署只會得到空的變更集，有發版也不會恢復（只有 `ApiStage` 本身的設定在模板中改變時才會重新套用 stage 的設定），所以不要期待 CD 自動恢復，也不必因此凍結其他發版。

   - **所需權限**：`lambda:PutFunctionConcurrency`、`lambda:DeleteFunctionConcurrency`、`apigateway:PATCH` 都來自上線 AI 解析時新增的 `NaverProdDeployerPolicy` 版本；兩個 Lambda 權限已在演練中確認足夠，備案的 `apigateway:PATCH` 尚未實測。

2. **長期關閉**：AI 路由沒有開關，要修改 `infra/platform/api-gateway.yaml` 移除 AI 路由、整合與呼叫權限，經 PR 並 bump 平台版號（`infra/platform/VERSION`）由 Platform CD 部署；不要移除打包服務函式（`PackagerFunction`）的 `IMAGE_HOSTS`（在 `infra/photo-resources.yaml`），所有打包（含一般任務）都要用它，移除會讓每一次打包都失敗；同時發布 Web 版本，移除網站的「使用 AI 解析」開關。在那之前，立即止血的設定維持不動。
