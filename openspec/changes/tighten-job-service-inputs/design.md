## Context

任務服務是唯一讀寫任務文件的函式。它的內部請求只來自自己的程式：打包服務送 `get_packageable`，Go 送 `create`、`confirm_dispatch`、`reject_dispatch`，兩個 worker 送 `claim`、`complete`、`fail`，擷取 worker 另外送 `save_extraction_log`。任務服務自己的一般任務提交也在同一個行程裡經 `jobs.api.handle_request` 送 `create` 與 `reject_dispatch`；它們的任務 ID 已經是小寫 UUID，不受新的檢查影響。

相關的既有決定（以 `spectra decisions` 查詢）：

- `01-add-job-service-write-operations`的「complete 與 fail 以非同步呼叫」：沒有人收得到回應，所以要靠 `job_result_ignored` 與 `job_result_failed` 查原因。這次維持。
- `03-move-extraction-worker-to-job-service` 的「job_result_ignored 帶 parser，被丟掉的付費結果只算 AI 任務」：欄位與查詢不變。
- `fix-regular-dispatch-and-debug-logs`（2026-12-19）的「重送時的確定拒絕比照結果不明，不呼叫 reject_dispatch」：第一次提交仍會呼叫 `reject_dispatch`，這次不改。

## Goals / Non-Goals

**Goals:**

- 格式不對的寫入請求在讀寫 S3 之前就被拒絕。
- 紀錄看得出真正的原因，長度有上限。
- worker 需要的欄位由客戶端先確認。

**Non-Goals:**

- 不改 `get_packageable` 接受的任務 ID，也不在 `POST /api/packages` 檢查格式：格式不對的任務 ID 照舊回 404 與「任務不存在」。
- 不改 `request_id` 的格式：它是 Lambda 的 request id，不進 S3 路徑。
- 不改「第一次提交與同時重送」之間的窗口：要同一把 `Idempotency-Key` 的兩個請求同時進行，重送的派送成功，原本的派送又剛好遇到權限或函式變更，而且 worker 還沒認領。後果只有使用者要重新提交一次。改成一律回「忙碌」會讓設定真的壞掉時的說明變差，也和 Go 的提交入口不同，所以接受，已寫在 `apps/backend/CLAUDE.md` 的「已知的取捨」（PR #232）。
- 不改 Go 的 `JobServiceRuleError`：Go 的名稱代表所有規則錯誤，意思正確。

## Decisions

### 在分派操作之前檢查寫入操作的任務 ID

`_answer` 認出 `op` 之後、呼叫各操作之前，除了 `get_packageable` 以外都要求小寫 UUID，`create` 自己的檢查拿掉。之後新增的寫入操作不必各自記得檢查。

檢查放在各操作的欄位之前，所以 `complete` 與 `fail` 的任務 ID 格式不對時，和其他欄位不對一樣印出 `reason: "bad_request"`。

### 紀錄的任務 ID 最多 64 個字元

正常的任務 ID 是 36 個字元。取 64 是為了看得出「比正常的長」，又不會讓一行變得很長。兩種紀錄共用同一個組紀錄的函式，只改一處。

不改成「格式不對就不寫任務 ID」：查問題時需要知道對方送了什麼。

### 印紀錄失敗時往外拋原本的例外

只在印 `job_result_failed` 的地方忽略錯誤，然後重新拋出原本的例外。Lambda 的非同步重試與日誌裡的錯誤都以原本的例外為準。

### 客戶端只檢查 claim 的 expires_at

擷取 worker 用它計算完成期限。`malformed_response` 屬於結果不明，worker 會以同一個代號再認領一次，不必新增規則。

這是防禦性的檢查：任務服務在回答認領之前已經檢查過期限，正常不會送出這種回應。偶發一次的壞回應靠再認領一次救回；連續兩次都不合格時，worker 以 `malformed_response` 結束，任務仍由期限收斂成逾時失敗。改善的是紀錄看得出原因，不是任務不會再停住。

`get_packageable` 不檢查：規格允許已完成的任務不論 `expires_at` 是什麼都能打包。錯誤訊息不寫出收到的值。

### 非 202 的失敗不帶狀態碼欄位

`error_http_status` 只代表 AWS 錯誤帶的狀態碼。收到的狀態碼仍寫在例外的訊息裡。

### 三種例外的 parser 由共同的基底保存

`job_result_ignored` 要不要帶 `parser`，現在分別寫在代號清單、型別判斷與三個例外裡，新增一種時要三處都改。改成讀到任務之後才失敗的三種例外繼承同一個基底，紀錄只看是不是這個基底。基底只給紀錄使用，不拿來當處理條件。

### 改名只改會誤用的兩處

`jobs/api.py` 的 `_Answer` 改成 `_RequestAnswer`，`jobs/client.py` 的改成 `_InterpretedAnswer`。Python 的 `JobServiceRuleError` 只代表「沒有對應例外的代號」，改成 `UnmappedJobServiceRuleError`，照 Go 的寫法搬程式時才不會漏接其他規則錯誤。

## Implementation Contract

- **看得到的行為**：spec 的情境與範例表。
- **對外介面**：`contracts/job/` 的檔案不變；`jobs.client` 各函式的參數與回傳不變，`JobServiceRuleError` 換成新名稱。
- **紀錄**：事件與欄位名稱、順序都不變。
- **範圍內**：任務服務的內部請求、Python 客戶端、呼叫 Lambda 的共用函式，以及對應的測試。
- **範圍外**：Go、打包服務的規則、擷取 worker 的流程、模板與 Web。

## Risks / Trade-offs

- [還有使用其他格式任務 ID 的任務] → 提交時就檢查小寫 UUID，而且任務文件建立 1 天後就會刪除，不會有。
- [改名漏改] → `ruff check` 與全部測試會發現；兩個 `_Answer` 只在自己的檔案使用。

## Migration Plan

和另外兩個後端 change 同一個 PR，合併後由 Backend CD 部署 3.2.1。要復原時依 `infra/README.md` 的回復程序部署前一個映像。
