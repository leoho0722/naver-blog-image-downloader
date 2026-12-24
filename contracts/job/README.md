# contracts/job：共用任務案例、任務服務操作範例、文章網址案例與提交請求的錯誤代碼

這個資料夾放 **Python 後端、Go 後端與 Web 共用的範例**：任務文件的案例、任務服務寫入操作的請求與回應範例、「哪些網址算單篇 Naver 部落格文章」的判斷案例，以及提交照片任務被拒絕時的錯誤代碼與案例。任務文件案例、操作範例與提交請求的錯誤代碼由兩個後端共用，文章網址案例由三邊共用。

「任務文件」是 AI 照片解析流程存在 S3 上的任務記錄，裡面有任務編號、狀態、結果與各種時間。Python 後端（`apps/backend`）與 Go 後端（`apps/backend-go`）都要能正確讀寫同一種格式，所以案例放在 repo 根目錄，兩邊都看得到，不屬於任何一個後端。

「文章網址案例」是一張「網址 → 判斷結果」的對照表：同一個字串交給 Web、Go 後端與 Python 後端，三邊都要得到同樣的答案（接受或拒絕；兩個後端接受時，還要得到同一個正規網址）。規則本身寫在 `photo-jobs` spec 的「Photo jobs accept only single Naver blog article URLs」，這份檔案只是讓三邊用同一批案例測試它，不是規則的來源；案例的預期值和 spec 不同時，以 spec 為準。

## 檔案

- `cases.json`：六個任務案例（任務文件本身），兩邊的測試都讀這一份。
- `operations.json`：任務服務寫入操作（建立提交、記錄派送、認領、寫回結果、保存擷取 log）的請求與回應範例，每個範例都附上呼叫前後保存的任務文件。Python 與 Go 的範例測試都讀它：Python 以任務服務的實際行為執行每個範例，Go 以它檢查任務服務客戶端組出的請求與對回應的解讀；Go 客戶端不會送出的範例（一般任務與保存擷取 log 的範例）由 Go 的測試列名略過，見下面「讀取它的測試」。
- `blog_urls.json`：文章網址案例，每個案例是一個提交的網址，加上它該得到的判斷結果。Python 後端、Go 後端與 Web 的測試都讀這一份，逐筆比對。
- `submission_request_errors.json`：提交照片任務（`POST /api/photos` 與 `POST /api/photos/agent`）被拒絕時的錯誤代碼表，以及一批「請求 → 該得到的代碼」案例。Python 後端與 Go 後端的測試都讀這一份。這個檔案由下面的產生器寫出，不要手改。
- `scripts/generate_submission_request_errors.py`：從 `photo-jobs` spec 的代碼表與範例表產生 `submission_request_errors.json`，加上 `--check` 時只比對。用法見下面「修改案例時」。

## cases.json 的格式

檔案是一個 JSON 陣列，每個元素就是一個案例，只有兩個欄位：

```json
[
  {
    "case": "new_pending",
    "job": { "job_id": "00000000-0000-4000-8000-000000000001", "status": "processing", "...": "其餘欄位見檔案" }
  }
]
```

- `case`：案例名稱。測試靠它找到要用的案例，名稱不能空白，也不能重複。
- `job`：任務文件本身，欄位與 S3 上的任務記錄相同，例如 `job_id`、`status`、`result`、`parser`、`expires_at`。
- 時間欄位是 Unix 秒，例如 `1900000000`。

## 六個案例

| 案例名稱 | 任務狀態 | 案例內容 | 用途 |
| --- | --- | --- | --- |
| `new_pending` | `processing` | 剛提交的任務，還沒有派送確認，也沒有被 worker 認領 | Python 的狀態查詢測試用它確認：未逾期時回報處理中，逾期時改成失敗。Go 的提交與認領測試也以它為起點 |
| `claimed` | `processing` | 已有認領時間（`worker_claimed_at`），已被背景 worker 接手 | Go 的提交測試把它當成任務服務替身回報的已認領任務，確認重新提交時依 `create` 的 `next` 回 202 與原任務 ID、不再派送 |
| `completed` | `completed` | 解析成功，結果有兩張圖片網址，依序排列 | Python 測試確認完成的結果原樣回傳。Go 的 worker 測試確認：已完成的任務收到重複的背景事件時，`claim` 回 `not_processing`，worker 不重新解析、不送 `complete` 或 `fail`，已發布的照片順序不變 |
| `expired_failed` | `failed` | 已逾時，錯誤訊息是「AI 解析逾時，請重新提交文章。」 | Go 的 `loadAIPhotoJobFixtures` 只要求它存在；目前 Go 與 Python 的測試都沒有用到它的內容 |
| `legacy_completed_without_ai_fields` | `completed` | 加入 AI 欄位之前就完成的舊任務，沒有 `parser`、`expires_at`、派送與認領時間 | Python 測試確認舊任務仍照原來的方式回報結果 |
| `claimed_with_token` | `processing` | 由任務服務的 `claim` 寫入的已認領任務，帶著 `worker_claim_token` 與 `worker_request_id` | 讓兩邊確認認領操作寫出的欄位形狀 |

Go 的 `loadAIPhotoJobFixtures` 仍只要求原本五個名稱（`new_pending`、`claimed`、`completed`、`expired_failed`、`legacy_completed_without_ai_fields`），`claimed_with_token` 不在它的必要清單裡。

## operations.json 的格式

檔案是一個物件，只有一個欄位 `examples`，它的值是陣列，每個元素是一個範例。每個範例有七個欄位，依序是：

- `name`：範例名稱，不能空白，也不能重複。
- `op`：操作名稱，只會是 `create`、`confirm_dispatch`、`reject_dispatch`、`claim`、`complete`、`fail`、`save_extraction_log` 其中之一。
- `now`：呼叫時的現在時間，是 Unix 秒（UTC），例如 `1900000000`。
- `stored`：呼叫前保存在 S3 的任務文件；是 `null` 代表呼叫前還沒有這個任務。
- `request`：送進任務服務的請求。
- `response`：任務服務應該回傳的完整內容，成功或失敗都是完整的物件（失敗時是 `{"ok": false, "error": {...}}`）。
- `stored_after`：呼叫後保存在 S3 的任務文件；是 `null` 代表呼叫後仍然沒有這個任務。沒有寫入時，它等於 `stored`。

任務文件裡的時間欄位（`created_at`、`expires_at`、`updated_at` 等）也是 Unix 秒，和 `cases.json` 相同。

兩類範例有特別的寫法：

- **一般任務的範例**：`create_regular_new`、`create_regular_replay_expired`、`create_conflict_regular_on_ai`、`claim_regular`，請求的 `parser` 是 `regular`（`create_conflict_regular_on_ai` 是用 `regular` 重送 AI 任務，所以回 `conflict`）。
- **保存擷取 log 的範例**：`save_extraction_log_saved`、`save_extraction_log_claim_mismatch`、`save_extraction_log_not_found`、`save_extraction_log_bad_request`。`save_extraction_log` 不改任務文件，所以 `stored_after` 等於 `stored`；它寫的擷取 log 物件（`jobs/{job_id}/{job_id}_logs.json`）不在上面七個欄位裡，內容由 `apps/backend/tests/test_job_service_writes.py` 的 `SaveExtractionLogTest` 檢查。

`unavailable` 沒有放進範例：它要讓同一個任務連續被別人搶先寫入、重試次數用完才會出現。範例檔只記錄一次呼叫的結果，所以這個情況由 `apps/backend/tests/test_job_service_writes.py` 涵蓋。

## blog_urls.json 的格式

檔案是一個物件，只有一個欄位 `cases`，它的值是陣列，每個元素是一個案例。每個案例有三個欄位，依序是：

```json
{
  "cases": [
    {
      "input": "https://m.blog.naver.com/user/12345/?from=share#photos",
      "normalized": "https://blog.naver.com/user/12345",
      "note": "mobile host, trailing slash, query, and fragment"
    }
  ]
}
```

- `input`：要檢查的網址字串，原樣照寫，包含前後空白與控制字元（控制字元與看起來像空白的字元，在檔案裡一律寫成 `\u0000` 這種跳脫寫法，才看得出來）。不能重複，以字串完全相同判斷。
- `normalized`：這個網址該得到的結果。
  - **接受**：寫出正規網址，也就是 `https://blog.naver.com/`，接著是部落格 ID 以 UTF-8 編碼的結果（除了 ASCII 字母、數字、`-`、`_` 以外的每個位元組，都寫成 `%` 加兩位大寫十六進位），再接 `/` 與文章編號（原樣保留，前導零不去掉）。
  - **拒絕**：寫 `null`。
- `note`：用英文短句說明這筆案例測的是哪一條規則，例如 `mobile host in upper case`、`empty port`。不能重複，也只能用可顯示的 ASCII 字元：Web 的測試用它當標題，重複時看不出是哪一筆失敗；Go 讀檔時會檢查。

收案例的原則：

- **只收三種語言都能表達成同一個字串的輸入**：不是字串的輸入（`None`、數字、位元組、清單），以及含落單代理字元（U+D800 到 U+DFFF 單獨出現）的字串，不放在這裡，留在各語言自己的測試。原因是 JSON 解碼時，Go 會把落單代理字元換成 U+FFFD，JavaScript 與 Python 則原樣保留，三邊收到的不是同一個字串。
- **案例涵蓋規則的每一條邊界**：長度上限剛好與超過、通訊協定與主機的各種寫法（帳號密碼、連接埠、相似字元、編碼繞過）、`%` 的跳脫、路徑與查詢的限制、三種單篇文章寫法、部落格 ID 與文章編號的格式，每條都同時有接受與拒絕的案例。
- **不收各版本 Unicode 分類不同的字元**：三邊用各自內建的 Unicode 資料判斷字母與數字，版本不一定相同（Python 3.12 是 15.0，Go 1.27 是 17.0，Web 依使用者的瀏覽器）。較新版本才加入的字元，例如 U+2EBF0，可能一邊接受、一邊拒絕；這種差異來自執行環境，補案例也修不好，所以不放進來。查版本：Python 是 `unicodedata.unidata_version`，Go 是 `unicode.Version`，Node 是 `process.versions.unicode`；瀏覽器沒有查詢方式，只能直接測該字元。

## submission_request_errors.json 的格式

提交照片任務的請求有問題時，兩個後端都回 HTTP 400，並在訊息後面加上 `（錯誤代碼：2011）` 這樣的代碼，讓使用者回報或查紀錄時知道是哪一種問題。代碼表、判斷順序與每一列範例寫在 `photo-jobs` spec 的需求「Photo job submissions name the reason for a rejected request with an error code」；這份檔案只是讓兩個後端用同一批案例測試它，不是規則的來源，**檔案和 spec 不同時，以 spec 為準**。

檔案是一個物件，有兩個陣列：

```json
{
  "codes": [
    { "value": 2001, "name": "BODY_MISSING", "meaning": "沒有請求本文，或本文是空的" }
  ],
  "cases": [
    {
      "name": "codes: an empty string",
      "body": "",
      "headers": { "Idempotency-Key": "00000000-0000-4000-8000-000000000011" },
      "error_code": 2001
    }
  ]
}
```

- `codes`：每個錯誤代碼一筆，和 spec 的代碼表逐字相同。
  - `value`：代碼的數值（整數），例如 `2011`。數值一旦上線就不能改，使用者回報與紀錄會引用它。
  - `name`：程式裡的成員名稱，大寫加底線，例如 `BODY_NOT_JSON`。Python 的 `SubmissionRequestErrorCode` 直接用這個名稱；Go 的常數是型別名稱加上這個名稱的大小寫駝峰寫法，例如 `SubmissionRequestErrorCodeBodyNotJSON`。
  - `meaning`：代碼的白話說明，也就是 `submit_rejected` 紀錄的 `error_meaning`。
- `cases`：每筆是一個提交請求和它該得到的代碼，收錄 spec 那個需求三張範例表（「requests and their codes」、「requests with several problems」、「numbers at the top level」）的每一列，一列一筆，由產生器從 spec 產生；測試會確認檔案和 spec 一致。
  - `name`：案例名稱，不能空白，也不能重複。開頭是範例表的簡稱（`codes`、`order`、`numbers`），後面是 spec 表格裡對本文的描述；標頭不是有效的 `Idempotency-Key` 時，再加上 `/ key:` 與標頭的描述。
  - `body`：請求本文的文字，一個字元都不差。
  - `headers`：請求的標頭，是「標頭名稱 → 值」的物件。大多數案例只有一個有效的 `Idempotency-Key`（`00000000-0000-4000-8000-000000000011`）；`{}` 代表沒有帶任何標頭；同時帶 `Idempotency-Key` 與 `idempotency-key` 的案例有兩個鍵。
  - `error_code`：該得到的代碼，一定是 `codes` 裡的某個 `value`。

本文裡的跳脫要特別注意寫法：

- **落單代理字元的跳脫**（本文裡是 `\ud800` 這六個字元）在檔案裡寫成 `\\ud800`，反斜線重複一次，讀進來之後本文才是六個字元的跳脫。寫成 `\ud800` 的話，讀進來的本文會帶著真正的落單代理字元，兩個後端讀檔時的處理不同，測的就不是同一件事。
- **跳脫的反斜線後面接文字**（本文裡是 `\\ud800`，代表反斜線加上 `ud800` 這段文字，不是代理字元）在檔案裡寫成 `\\\\ud800`。
- **JSON 空白以外看不見或像空白的字元**（例如 U+000B、U+000C、U+00A0、U+3000）與字串裡的定位字元，在檔案裡寫成 `\u000b`、`\u0009` 這種跳脫，讀進來之後本文裡就是那個字元本身。這些不是代理字元，兩個後端讀檔時的處理相同。

收案例的原則：

- **只收兩個後端會得到同一個代碼的請求**。下面這些已知差異不放進來，留在各自的測試：
  - 以 base64 送來的本文（`isBase64Encoded`）：Python 一律回 2003，Go 會先解碼再處理。
  - 事件裡本來就帶著落單代理字元（不是跳脫）的本文：Python 回 2017，Go 的執行環境收到事件時已經把它換成 U+FFFD。
  - 只有在 Unicode 大小寫對應下才等於 `Idempotency-Key` 的標頭名稱：只有 Go 會把它算進去。
  - API Gateway 事件版本不是 `2.0`（2041），以及事件是 JSON 物件、不是背景 worker 的事件，卻讀不成 API Gateway 的請求格式（2042）：只有 Go 檢查。
- **spec 的範例表多了一列，這裡就跟著多一筆**：重新執行產生器就會補上。

## 讀取它的測試

- **Python**：`apps/backend/tests/flow_wiring.py` 的 `load_shared_job_cases()` 會讀 `cases.json`，回傳「案例名稱 → 任務文件」，供 `test_ai_job_state.py` 等 AI 任務狀態測試使用。檔案位置由 `flow_wiring.py` 的 `SHARED_JOB_CASES_PATH` 指向這裡。
- **Python**（寫入操作範例）：`apps/backend/tests/test_job_operation_contracts.py` 逐一以任務服務入口執行 `operations.json` 的範例，比對回應與保存的任務；並檢查每個寫入操作（`create`、`confirm_dispatch`、`reject_dispatch`、`claim`、`complete`、`fail`、`save_extraction_log`），以及 `conflict`、`not_processing`、`already_claimed`、`claim_mismatch`、`expired`、`not_found`、`malformed`、`bad_request` 這八個錯誤代號，以及 `next` 的三個值 `dispatch`、`accepted`、`failed`，都至少有一個範例，`create` 與 `claim` 也都至少有一個 `parser` 是 `regular` 的範例；`unavailable` 除外（理由見上面「operations.json 的格式」）。另外把提交、確認派送、認領與寫回四個範例依序套在同一個任務上，確認前一步寫下的任務下一步真的能接著用。檔案位置由 `flow_wiring.py` 的 `SHARED_JOB_OPERATIONS_PATH` 指向這裡。
- **Go**：`apps/backend-go/helpers_test.go` 的 `loadAIPhotoJobFixtures` 會讀 `cases.json`，並要求五個案例名稱都存在，少一個就讓測試失敗。認領、背景 worker 與觀測紀錄的測試也透過它取得案例。
- **Python**（文章網址案例）：`apps/backend/tests/test_blog_url.py` 讀 `blog_urls.json`，逐筆以 `subTest` 比對 `blog_url.normalize_blog_url(input)` 與 `normalized`（`normalized` 是 `null` 時要回 `None`）。
- **Go**（文章網址案例）：`apps/backend-go/http_test.go` 讀 `blog_urls.json`（讀檔的輔助函式在 `helpers_test.go`），逐筆比對 `NormalizeBlogURL`，`normalized` 是 `null` 時要回錯誤；拒絕的案例另外抽幾筆經 `Submitter.Handle` 確認回 400。
- **Web**（文章網址案例）：`apps/web/src/__tests__/lib/services/url-validator.test.ts` 讀 `blog_urls.json`，逐筆確認 `isValid(input)` 等於 `normalized !== null`；Web 的 `isValid` 只回答接受或拒絕，不產生正規網址。
- **Python**（提交請求的錯誤代碼）：`apps/backend/tests/test_submission_request_errors.py` 讀 `submission_request_errors.json`，確認 `SubmissionRequestErrorCode` 的成員名稱、數值與說明和 `codes` 逐一相同、不多也不少；再把 `cases` 逐筆組成 `POST /api/photos` 的事件送進任務服務的路由，斷言 HTTP 400、訊息後面的代碼、`submit_rejected` 紀錄的 `error_code` 與 `error_meaning`，而且沒有呼叫任何任務服務操作或 Lambda。同一個檔案也確認 `submission_request_errors.json` 等於產生器從 spec 產生的內容。
- **Go**（提交請求的錯誤代碼）：`apps/backend-go/submission_error_codes_test.go` 讀 `submission_request_errors.json`，確認 `SubmissionRequestErrorCode` 的常數名稱（去掉型別前綴、轉成大寫底線之後）、數值與說明和 `codes` 逐一相同、不多也不少；`apps/backend-go/http_test.go` 把 `cases` 逐筆組成 `POST /api/photos/agent` 的事件送進 `Submitter.Handle`，斷言的內容和 Python 相同。
- **Go**（寫入操作範例）：`apps/backend-go/job_service_client_test.go` 的 `TestJobServiceClientMatchesSharedExamples` 逐一比對 `operations.json` 的範例，只有 `examplesNotSentByGoClient` 列名的八個範例不比對（Go 從 1.0.7 起經任務服務客戶端存取任務，客戶端的六個操作都以它檢查）：
  - **請求**：客戶端以範例 `request` 裡的輸入（任務 ID、文章網址、認領代號等）呼叫對應的方法，送出的請求內容必須和範例的 `request` 完全相同；同步操作（`create`、`confirm_dispatch`、`reject_dispatch`、`claim`）用 `RequestResponse` 並停用 SDK 重試，非同步操作（`complete`、`fail`）用 `Event` 並沿用 SDK 的預設重試。
  - **回應**：把範例的 `response` 交給客戶端解讀，結果必須和測試裡「以範例名稱為鍵」的預期結果相同（成功時的 `next` 與任務狀態，或規則錯誤的代號，`conflict` 的 `field`，`not_processing` 的 `status`）。`complete` 與 `fail` 是非同步呼叫，客戶端看不到回應，所以測試直接把範例的 `response` 交給解讀函式確認。
  - **新增範例時 Go 一定要跟著決定**：範例沒有預期結果、也不在 `examplesNotSentByGoClient` 時測試失敗並列出範例名稱；預期結果對應不到任何範例（範例被改名或刪除）也會失敗；六個操作都至少要有一個會檢查的範例。
  - **客戶端不會送出的範例**：`complete_bad_request` 這類範例的請求格式不對（`result` 是陣列），是用來確認任務服務對壞請求回 `bad_request`。Go 的客戶端只接受正確型別的結果，根本組不出這種請求，所以這種範例不呼叫客戶端，改以「無法組出請求」確認（測試會確認 `complete` 的 `result` 真的轉不成 `JobResult`，或 `fail` 的內容真的組不出來，所以標記不會過期；仍會把它的 `response` 交給解讀函式，確認解讀成 `bad_request`）。只有 `complete` 與 `fail` 的範例可以這樣標記。
  - **列名略過的範例（`examplesNotSentByGoClient`）**：Go 不會送出一般任務的請求（`parser` 是 `regular`），也沒有 `save_extraction_log` 這個操作，所以這八個範例對 Go 沒有意義，不需要預期結果，測試直接略過：`create_regular_new`、`create_regular_replay_expired`、`create_conflict_regular_on_ai`、`claim_regular`、`save_extraction_log_saved`、`save_extraction_log_claim_mismatch`、`save_extraction_log_not_found`、`save_extraction_log_bad_request`。
    - **用列名、不用自動判斷**：清單明確寫出範例名稱，不依 `parser` 或 `op` 自動略過，所以之後新增的範例仍然會逼 Go 的測試做一次決定（補預期結果，或確定它不會送出再加進清單），不會被悄悄漏掉。
    - **清單不會過期**：清單裡的名稱不是檔案裡的範例（範例被改名或刪除了）時，測試失敗並列出名稱；同一個範例不能同時有預期結果又在清單裡。

## 內部 API 的相容規則

任務服務的內部 API（`jobs/api.py`，請求與回應的形狀由這個資料夾的範例固定）有兩種呼叫者：Python 的 `jobs.client` 與 Go 的任務服務客戶端。改動內部 API 的形狀之前，先分清楚誰會受影響：

- **約束的對象**：跨發版線的呼叫者，目前只有 Go。Go 與任務服務各自部署（Go 由 Backend Go CD，任務服務由 Backend CD），部署當下兩邊的版本可能不同。Python 的 `jobs.client` 和任務服務用同一個映像、一起部署，不受這組規則限制。
- **對 Go 是破壞性變更**（要先讓 Go 認得，再讓任務服務送出）：
  - **新的錯誤代號**：Go 把它當成 `unknown_error_code`（呼叫失敗，不是規則錯誤）。
  - **新的 `next` 值**：Go 把它當成 `malformed_response`。
  - **任務文件的 `status` 出現新的值**；以及 `job_id`、`status`、`blog_url`、`created_at`、`parser`、`expires_at` 缺少、是 `null` 或改了型別：Go 把它當成 `malformed_response`。
  - **既有操作新增必填的請求欄位**：Go 不會送，任務服務就會回 `bad_request`。
- **不是破壞性變更**：
  - `conflict` 的 `field` 出現新的字串：Go 原樣保留，提交入口回 409 與通用說明，並記一筆 `reason` 是 `key_conflict_unknown_field` 的紀錄。使用者看不到是哪個欄位不符，所以仍要讓 Go 跟著加上，只是不必排在前面。`field` 沒有帶或不是字串，Go 仍當成 `malformed_response`。
  - 回應多出 Go 不讀的欄位（Go 忽略）。
  - 新增操作（Go 不送它）。
  - 任務服務接受更多請求欄位值，例如 `create` 與 `claim` 的 `parser: "regular"`（Go 仍然只送 `ai`）。
- **要改既有操作的回應形狀時**：另開新操作，不直接改既有操作的回應。
- **加入新的錯誤代號之前**：先決定 Go 要不要依 `retryable` 分流。現在 Go 不看 `retryable`：提交入口對 `conflict` 以外的規則錯誤一律回 503，worker 的 `claim` 只認 `already_claimed`、`not_processing`、`not_found`、`expired` 四個代號，其他讓 Lambda 重送。
- **目前的狀態**：`02-accept-regular-jobs-in-job-service` 新增 `parser: "regular"` 與 `save_extraction_log`，沒有新增錯誤代號，對 Go 完全相容。

## 變動時會發生什麼

- **Backend CI**（Python 後端）、**Backend Go CI**（Go 後端）與 **Web CI**（Web）都監聽這個資料夾，只要它有變動，三個 CI 都會執行。Web CI 監聽它是因為 Web 的測試也讀 `blog_urls.json`。
- 合併到 `main` 後，Backend CD 與 Backend Go CD 會接著執行；兩個元件目前的版號都已發布（對應的 tag 已存在）時，兩個 CD 略過、不部署；如果之前已經 bump 但還沒發布的版號，CD 會照常部署那個版號。
- Web CI 成功後，Web CD 也會接著執行，但這個資料夾不在 Web 的部署內容裡（Web 的程式沒有讀它，只有測試讀）：沒有 bump 版號時，Web CD 依版號關卡略過、不部署網站，所以只改這個資料夾不需要升 Web 的版號。

## 和 infra/contract/ 的差別

- `contracts/job/`：Python 後端、Go 後端與 Web 共用的「資料案例」（任務文件、操作範例與提交請求的錯誤代碼由兩個後端共用，文章網址案例由三邊共用），是測試讀取的資料。
- `infra/contract/`：一組 Go 測試，檢查 CloudFormation 模板與 GitHub workflow 的設定是否一致，例如 workflow 的觸發路徑與模板的字面值。它不是資料，也不被後端程式讀取。

## 修改案例時

- 兩邊的測試都要通過：Python 的 `apps/backend` 單元測試，以及 Go 的 `apps/backend-go` 測試。改了 `blog_urls.json` 時，Web 的測試（在 `apps/web` 執行 `pnpm test`）也要通過，三邊都要讀到同一份檔案。
- 不要改名或刪除案例。Go 的 `loadAIPhotoJobFixtures` 會要求五個名稱都在，Python 測試也用名稱找案例。新增案例時，也要確認兩邊的測試仍然通過。
- 欄位格式是 Python 與 Go 共用的約定，改動前要確認兩邊的任務讀寫程式都跟得上。
- 新增 `blog_urls.json` 的案例時：
  - **預期值以 spec 為準**：`normalized` 照 `photo-jobs` spec 的規則寫，不要為了讓某一邊的測試通過而改預期值；三邊有一邊的結果和它不同，就是那一邊的實作要修。
  - **`input` 與 `note` 都不能重複**，也不能放不是字串的輸入或落單代理字元（理由見上面「blog_urls.json 的格式」）。
  - **用腳本產生檔案**，不要手打 JSON：控制字元與看起來像空白的字元（例如 U+0000、U+001F、U+00A0、U+3000）要保持 `\uXXXX` 的跳脫寫法，直接貼進編輯器容易被轉成看不見的實際字元。寫完用 `grep` 確認跳脫寫法還在。
  - 要補的是新發現的不一致時，先把案例加進這份檔案，再修實作，才不會再漏。
- 改 `submission_request_errors.json` 時：
  - **預期值以 spec 為準**：`codes` 與 `cases` 都照 `photo-jobs` spec 的代碼表與範例表寫，不要為了讓某一邊的測試通過而改預期代碼；兩個後端有一邊的結果和它不同，就是那一邊的實作要修。
  - **代碼的數值不能改**；新增代碼時，Python 的 `SubmissionRequestErrorCode` 與 Go 的常數都要一起加，否則兩邊讀 `codes` 的測試會失敗。
  - **用產生器產生檔案**，不要手改 JSON。先改 spec 的代碼表或範例表，再在 repo 根目錄執行（只用標準函式庫，不必安裝套件）：

    ```bash
    uv run --no-project python contracts/job/scripts/generate_submission_request_errors.py          # 重新產生檔案
    uv run --no-project python contracts/job/scripts/generate_submission_request_errors.py --check  # 只比對，不同就以結束代碼 1 結束
    ```

    需求還在沒封存的 change 裡時，兩個指令都加上 `--spec openspec/changes/<change>/specs/photo-jobs/spec.md`。產生器會處理跳脫寫法（理由見上面「submission_request_errors.json 的格式」）；範例表出現它不認得的寫法時會直接失敗，不會猜。
  - 範例表的標題與儲存格描述（例如 `the valid key`、`followed by`）是產生器解析的依據，spec 改寫成中文時這些要照抄。
  - 兩個後端的測試都要通過：Python 的 `apps/backend` 單元測試，以及 Go 的 `apps/backend-go` 測試。
- 改 `operations.json` 時，Python 的範例測試與 Go 的範例測試（`apps/backend-go/job_service_client_test.go`）都要通過；任務服務的規則改了，範例要一起改。新增範例時，Go 要二選一：在 `sharedJobExampleExpectations` 補上這個範例的預期結果（客戶端要怎麼解讀它），或確定 Go 客戶端不會送出它時，把名稱加進 `examplesNotSentByGoClient`；兩個都沒做，Go 的測試會失敗並列出範例名稱。
