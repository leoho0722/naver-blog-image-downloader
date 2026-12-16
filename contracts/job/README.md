# contracts/job：共用任務案例與任務服務操作範例

這個資料夾放 **Python 後端與 Go 後端共用的任務範例**：任務文件的案例，以及任務服務寫入操作的請求與回應範例。

「任務文件」是 AI 照片解析流程存在 S3 上的任務記錄，裡面有任務編號、狀態、結果與各種時間。Python 後端（`apps/backend`）與 Go 後端（`apps/backend-go`）都要能正確讀寫同一種格式，所以案例放在 repo 根目錄，兩邊都看得到，不屬於任何一個後端。

## 檔案

- `cases.json`：六個任務案例（任務文件本身），兩邊的測試都讀這一份。
- `operations.json`：任務服務寫入操作（建立提交、記錄派送、認領、寫回結果）的請求與回應範例，每個範例都附上呼叫前後保存的任務文件。Python 與 Go 的範例測試都讀它：Python 以任務服務的實際行為執行每個範例，Go 以它檢查任務服務客戶端組出的請求與對回應的解讀。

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
- `op`：操作名稱，只會是 `create`、`confirm_dispatch`、`reject_dispatch`、`claim`、`complete`、`fail` 其中之一。
- `now`：呼叫時的現在時間，是 Unix 秒（UTC），例如 `1900000000`。
- `stored`：呼叫前保存在 S3 的任務文件；是 `null` 代表呼叫前還沒有這個任務。
- `request`：送進任務服務的請求。
- `response`：任務服務應該回傳的完整內容，成功或失敗都是完整的物件（失敗時是 `{"ok": false, "error": {...}}`）。
- `stored_after`：呼叫後保存在 S3 的任務文件；是 `null` 代表呼叫後仍然沒有這個任務。沒有寫入時，它等於 `stored`。

任務文件裡的時間欄位（`created_at`、`expires_at`、`updated_at` 等）也是 Unix 秒，和 `cases.json` 相同。

`unavailable` 沒有放進範例：它要讓同一個任務連續被別人搶先寫入、重試次數用完才會出現。範例檔只記錄一次呼叫的結果，所以這個情況由 `apps/backend/tests/test_job_service_writes.py` 涵蓋。

## 讀取它的測試

- **Python**：`apps/backend/tests/flow_wiring.py` 的 `load_shared_job_cases()` 會讀 `cases.json`，回傳「案例名稱 → 任務文件」，供 `test_ai_job_state.py` 等 AI 任務狀態測試使用。檔案位置由 `flow_wiring.py` 的 `SHARED_JOB_CASES_PATH` 指向這裡。
- **Python**（寫入操作範例）：`apps/backend/tests/test_job_operation_contracts.py` 逐一以任務服務入口執行 `operations.json` 的範例，比對回應與保存的任務；並檢查每個寫入操作（`create`、`confirm_dispatch`、`reject_dispatch`、`claim`、`complete`、`fail`），以及 `conflict`、`not_processing`、`already_claimed`、`claim_mismatch`、`expired`、`not_found`、`malformed`、`bad_request` 這八個錯誤代號，都至少有一個範例；`unavailable` 除外（理由見上面「operations.json 的格式」）。檔案位置由 `flow_wiring.py` 的 `SHARED_JOB_OPERATIONS_PATH` 指向這裡。
- **Go**：`apps/backend-go/helpers_test.go` 的 `loadAIPhotoJobFixtures` 會讀 `cases.json`，並要求五個案例名稱都存在，少一個就讓測試失敗。認領、背景 worker 與觀測紀錄的測試也透過它取得案例。
- **Go**（寫入操作範例）：`apps/backend-go/job_service_client_test.go` 的 `TestJobServiceClientMatchesSharedExamples` 逐一比對 `operations.json` 的每個範例（Go 從 1.0.7 起經任務服務客戶端存取任務，客戶端的六個操作都以它檢查）：
  - **請求**：客戶端以範例 `request` 裡的輸入（任務 ID、文章網址、認領代號等）呼叫對應的方法，送出的請求內容必須和範例的 `request` 完全相同；同步操作（`create`、`confirm_dispatch`、`reject_dispatch`、`claim`）用 `RequestResponse` 並停用 SDK 重試，非同步操作（`complete`、`fail`）用 `Event` 並沿用 SDK 的預設重試。
  - **回應**：把範例的 `response` 交給客戶端解讀，結果必須和測試裡「以範例名稱為鍵」的預期結果相同（成功時的 `next` 與任務狀態，或規則錯誤的代號，`conflict` 的 `field`，`not_processing` 的 `status`）。`complete` 與 `fail` 是非同步呼叫，客戶端看不到回應，所以測試直接把範例的 `response` 交給解讀函式確認。
  - **新增範例時 Go 一定要跟著決定**：範例沒有預期結果時測試失敗並列出範例名稱；預期結果對應不到任何範例（範例被改名或刪除）也會失敗；六個操作都至少要有一個範例。
  - **客戶端不會送出的範例**：`complete_bad_request` 這類範例的請求格式不對（`result` 是陣列），是用來確認任務服務對壞請求回 `bad_request`。Go 的客戶端只接受正確型別的結果，根本組不出這種請求，所以這種範例不呼叫客戶端，改以「無法組出請求」確認（測試會確認 `complete` 的 `result` 真的轉不成 `JobResult`，或 `fail` 的內容真的組不出來，所以標記不會過期；仍會把它的 `response` 交給解讀函式，確認解讀成 `bad_request`）。只有 `complete` 與 `fail` 的範例可以這樣標記。

## 變動時會發生什麼

- **Backend CI**（Python 後端）與 **Backend Go CI**（Go 後端）都監聽這個資料夾，只要它有變動，兩個 CI 都會執行。
- 合併到 `main` 後，Backend CD 與 Backend Go CD 會接著執行；兩個元件目前的版號都已發布（對應的 tag 已存在）時，兩個 CD 略過、不部署；如果之前已經 bump 但還沒發布的版號，CD 會照常部署那個版號。

## 和 infra/contract/ 的差別

- `contracts/job/`：兩個後端共用的「資料案例」，是程式讀取的測試資料。
- `infra/contract/`：一組 Go 測試，檢查 CloudFormation 模板與 GitHub workflow 的設定是否一致，例如 workflow 的觸發路徑與模板的字面值。它不是資料，也不被後端程式讀取。

## 修改案例時

- 兩邊的測試都要通過：Python 的 `apps/backend` 單元測試，以及 Go 的 `apps/backend-go` 測試。
- 不要改名或刪除案例。Go 的 `loadAIPhotoJobFixtures` 會要求五個名稱都在，Python 測試也用名稱找案例。新增案例時，也要確認兩邊的測試仍然通過。
- 欄位格式是 Python 與 Go 共用的約定，改動前要確認兩邊的任務讀寫程式都跟得上。
- 改 `operations.json` 時，Python 的範例測試與 Go 的範例測試（`apps/backend-go/job_service_client_test.go`）都要通過；任務服務的規則改了，範例要一起改。新增範例時，Go 的 `sharedJobExampleExpectations` 要補上這個範例的預期結果（客戶端要怎麼解讀它），否則 Go 的測試會失敗並列出範例名稱。
