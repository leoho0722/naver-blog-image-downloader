# contracts/job：共用任務案例

這個資料夾放 **Python 後端與 Go 後端共用的任務文件案例**。

「任務文件」是 AI 照片解析流程存在 S3 上的任務記錄，裡面有任務編號、狀態、結果與各種時間。Python 後端（`apps/backend`）與 Go 後端（`apps/backend-go`）都要能正確讀寫同一種格式，所以案例放在 repo 根目錄，兩邊都看得到，不屬於任何一個後端。

## 檔案

- `cases.json`：五個任務案例，兩邊的測試都讀這一份。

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

## 五個案例

| 案例名稱 | 任務狀態 | 案例內容 | 用途 |
| --- | --- | --- | --- |
| `new_pending` | `processing` | 剛提交的任務，還沒有派送確認，也沒有被 worker 認領 | Python 的狀態查詢測試用它確認：未逾期時回報處理中，逾期時改成失敗。Go 的提交與認領測試也以它為起點 |
| `claimed` | `processing` | 已有認領時間（`worker_claimed_at`），已被背景 worker 接手 | Go 的提交測試用它確認：已認領的任務被重新提交時，回傳原任務、不再派送，也不改寫任務 |
| `completed` | `completed` | 解析成功，結果有兩張圖片網址，依序排列 | Python 測試確認完成的結果原樣回傳。Go 的 worker 測試確認：已完成的任務，即使解析器不可用也不會被覆寫 |
| `expired_failed` | `failed` | 已逾時，錯誤訊息是「AI 解析逾時，請重新提交文章。」 | Go 的 worker 測試確認：已逾期失敗的任務，即使解析器不可用也不會被覆寫 |
| `legacy_completed_without_ai_fields` | `completed` | 加入 AI 欄位之前就完成的舊任務，沒有 `parser`、`expires_at`、派送與認領時間 | Python 測試確認舊任務仍照原來的方式回報結果 |

## 讀取它的測試

- **Python**：`apps/backend/tests/flow_wiring.py` 的 `load_shared_job_cases()` 會讀這個檔案，回傳「案例名稱 → 任務文件」，供 `test_ai_job_state.py` 等 AI 任務狀態測試使用。檔案位置由 `flow_wiring.py` 的 `SHARED_JOB_CASES_PATH` 指向這裡。
- **Go**：`apps/backend-go/helpers_test.go` 的 `loadAIPhotoJobFixtures` 會讀這個檔案，並要求五個案例名稱都存在，少一個就讓測試失敗。認領、背景 worker 與觀測紀錄的測試也透過它取得案例。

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
