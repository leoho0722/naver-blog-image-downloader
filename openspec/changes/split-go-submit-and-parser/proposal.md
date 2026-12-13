## Why

Go AI 解析器（`apps/backend-go`）的 16 個檔案都在 `package main`，分層只靠檔名約定，但兩個最大的檔案各混了好幾層（#62）：

- `submit.go`（1038 行）同時是 HTTP 提交入口（驗證請求、組回應）、提交規則（建立任務、重送判斷、確認派送）與呼叫 Lambda 的派送實作（`LambdaDispatcher` 與錯誤分類）。
- `parser.go`（1404 行）同時是解析器的設定與整體流程、讀文章頁（mainFrame、手機版）、請模型挑選照片（含 SmartEditor 備援規則）與驗證選中的照片。

要找某一層的程式得在大檔案裡翻；Python 後端已在 `02-split-python-backend-by-responsibility` 依職責拆開，兩個後端用不同的方式組織，也不方便對照。

## What Changes

- `submit.go` 拆成三個檔案：
  - `http.go`：提交入口與回應。
  - `submission.go`：建立任務、重送判斷、確認派送。
  - `dispatch.go`：`LambdaDispatcher` 與派送錯誤的分類。
- `parser.go` 拆成四個檔案：
  - `article.go`：讀文章頁、找 mainFrame、改讀手機版。
  - `selection.go`：請模型挑選照片與 SmartEditor 備援規則。
  - `verify.go`：驗證選中的照片。
  - `parser.go`：只留設定與整體流程。
- 測試檔跟著拆：`submit_test.go`、`parser_test.go` 依受測的程式拆到對應的 `_test.go`，多個測試檔共用的替身與輔助函式放到 `helpers_test.go`，不再有以已不存在的檔案命名的測試檔。
- 只搬移宣告，不改內容：每個宣告（含它的註解）原文搬到新檔，只調整各檔的 import。仍在 `package main`。
- `apps/backend-go/README.md` 新增一段「程式的分層」，用和 Python 相同的層次名稱（入口、任務、擷取、儲存）列出每個檔案屬於哪一層。
- `contracts/job/README.md` 指向 `submit_test.go` 的說明改成新的檔名。
- Go 版號 bump patch：`apps/backend-go/VERSION` 從 1.0.5 改成 1.0.6。

## Non-Goals

- 不改任何行為、錯誤訊息、紀錄欄位、API 回應或測試的斷言；不重新命名任何宣告。
- 不新增 routes 套件，也不改用 `internal/` 子套件：仍是一個 `package main`（#62 的範圍）。
- 不拆其他檔案：`worker.go`、`job_store.go`、`candidates.go`、`observability.go`、`secret.go`、`main.go` 維持原樣，只在 README 標出所屬的層次。`worker.go` 裡的任務狀態轉換（逾期、解析器無法使用）不搬到任務層。
- 不重畫 `.archify/` 的架構圖：Python 的架構圖在 `02-split-python-backend-by-responsibility` 之後也還沒更新，兩張後端圖要一起以 archify 重畫（產生、套用 LeoKit 外觀、以瀏覽器審閱），工作量和這次拆檔無關，另開 issue 處理。#62 範圍中的「圖」改由那個 issue 負責。
- 不在檔案開頭加說明檔案用途的註解：`package main` 前的註解會被當成套件說明合併，檔案所屬的層次寫在 README。

## Impact

- Affected specs: none
- Affected code:
  - New:
    - apps/backend-go/http.go
    - apps/backend-go/submission.go
    - apps/backend-go/dispatch.go
    - apps/backend-go/article.go
    - apps/backend-go/selection.go
    - apps/backend-go/verify.go
    - apps/backend-go/http_test.go
    - apps/backend-go/submission_test.go
    - apps/backend-go/dispatch_test.go
    - apps/backend-go/article_test.go
    - apps/backend-go/selection_test.go
    - apps/backend-go/verify_test.go
    - apps/backend-go/helpers_test.go
  - Modified:
    - apps/backend-go/parser.go
    - apps/backend-go/parser_test.go
    - apps/backend-go/README.md
    - apps/backend-go/VERSION
    - contracts/job/README.md
  - Removed:
    - apps/backend-go/submit.go
    - apps/backend-go/submit_test.go
- Compatibility: no capability-level observable behavior changes
