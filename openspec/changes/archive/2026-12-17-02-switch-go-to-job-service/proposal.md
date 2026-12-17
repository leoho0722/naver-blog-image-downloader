## Summary

Go AI 解析器不再直接讀寫 S3 的 `jobs/`，改成呼叫任務服務（`<stack 名稱>-python-jobs`）在 `01-add-job-service-write-operations` 新增的寫入操作，建立、確認派送、認領與寫回任務；切換確認後收回 Go 的 S3 權限。這是路由切換的步驟 D（#70，父 issue #75）的呼叫方。

## Motivation

- **任務規則寫了兩份**：AI 任務的建立、重送判斷、逾期收斂、認領與寫回結果，Go 的 `apps/backend-go/submission.go`、`apps/backend-go/worker.go` 寫一份，Python 的 `apps/backend/src/jobs/service.py` 又寫一份；兩邊各自以 S3 ETag 條件寫入同一份文件，逾時訊息「AI 解析逾時，請重新提交文章。」也各存一份。01 把規則放進任務服務後，Go 那一份要拿掉才真的只剩一份。
- **`jobs/` 有兩個寫入者**：擁有者 2026-12-04 定案的「後端與 CI/CD 對齊計畫」要求任務服務是 `jobs/` 唯一的讀寫者、Go 不再需要 S3 權限。#66 已收回打包服務的 `jobs/*` 權限，剩下照片函式（#69）與 Go（這次）。
- **為什麼現在做**：D 的切換時機不受路由切換 A–C 限制（#75 的跨步驟規則）；C（#69）要等 Web 1.9.0 之前的舊頁面走完才能上線，先做 D 能利用等待時間，並讓寫入操作先在正式環境跑過，C 直接沿用。

## Proposed Solution

- **Go 改用任務服務**：新增任務服務客戶端，以同步呼叫 `create`、`confirm_dispatch`、`reject_dispatch`、`claim`，以非同步呼叫 `complete`、`fail`；提交與 worker 只保留 HTTP 對應、派送、解析器檢查、讀文章與模型挑選，依任務服務回的 `next` 與錯誤代號決定回應或下一步，不再自己判斷受理、期限或做條件寫入。對外的 HTTP 狀態碼與訊息不變。
- **移除 Go 的任務儲存**：刪除 `S3JobStore` 與 S3 SDK 依賴，Go 測試改以任務服務替身與 `contracts/job/operations.json` 的範例驗證；任務規則本身的測試已在 01 的 Python 端。`operations.json` 先補 8 個範例（spec 範例表中還沒有共用範例的 7 列成功結果與 `create` 的 `parser` 衝突），讓 Go 客戶端對每一種 `next` 與錯誤代號都有範例可比對；只改共用範例，不改 Python 程式、不升後端版號。
- **Go 的開發指引**：新建 `apps/backend-go/CLAUDE.md`（比照 `apps/backend/CLAUDE.md`），根目錄 `CLAUDE.md` 的元件清單加上 Go 後端。
- **模板**：AI 解析器模板匯入 `<環境>-JobServiceFunctionArn`，Go 函式多了 `JOB_SERVICE_FUNCTION_NAME` 與呼叫任務服務的 `lambda:InvokeFunction`。
- **兩個 PR 依序上線**：第一個 PR 切換程式並加上呼叫權限，暫時保留 Go 角色的 `jobs/*` 權限與 `S3_BUCKET_NAME`，讓部署當下還在執行的舊程式照常寫完（Go patch）；確認後第二個 PR 收回 Go 的 S3 權限與 `S3_BUCKET_NAME`（Go patch）。兩個 PR 都在 01 正式部署之後才合併（01 已於 2026-12-16 以 `backend-v2.3.2` 正式部署並封存在 `openspec/changes/archive/2026-12-16-01-add-job-service-write-operations`）。

## Non-Goals

（寫在 design.md 的 Goals / Non-Goals。）

## Alternatives Considered

- **Go 改呼叫現有的 `get` 讀任務，寫入照舊**：只少一半的重複規則，`jobs/` 仍有兩個寫入者，Go 仍需要 S3 權限；`get` 收斂逾期 AI 任務的條件也和 Go 重送的規則不同（#70 列出的差異）。不採用。
- **只把 S3 讀寫搬到任務服務（通用 storage API）**：擁有者 2026-12-04 已否決。
- **一個 PR 同時切換與收回權限**：部署當下還在執行的舊 worker 會在收回權限後寫不回結果。不採用，沿用 `split-job-service` 的決策「兩個 PR：先加任務服務並切換，再收回打包服務的 jobs/* 權限」的理由。

## Impact

- Affected specs: backend-ai-photo-parser, infrastructure-environments, delivery-pipelines
- Affected code:
  - Modified:
    - apps/backend-go/main.go
    - apps/backend-go/http.go
    - apps/backend-go/dispatch.go
    - apps/backend-go/parser.go
    - apps/backend-go/submission.go
    - apps/backend-go/worker.go
    - apps/backend-go/observability.go
    - apps/backend-go/go.mod
    - apps/backend-go/go.sum
    - apps/backend-go/helpers_test.go
    - apps/backend-go/submission_test.go
    - apps/backend-go/worker_claim_test.go
    - apps/backend-go/job_state_test.go
    - apps/backend-go/observability_test.go
    - apps/backend-go/http_test.go
    - apps/backend-go/dispatch_test.go
    - apps/backend-go/parser_test.go
    - apps/backend-go/secret_test.go
    - apps/backend-go/infra_contract_test.go
    - apps/backend-go/README.md
    - apps/backend-go/VERSION
    - infra/ai-parser.yaml
    - infra/contract/aiparser/ai_parser_test.go
    - infra/contract/aiparser/doc.go
    - infra/contract/aiparser/helpers_test.go
    - infra/contract/aiparser/paths.go
    - infra/contract/platform/exports_test.go
    - infra/contract/platform/doc.go
    - infra/contract/platform/paths.go
    - infra/contract/platform/photo_storage_test.go
    - infra/contract/shared/paths.go
    - infra/contract/shared/photo_resources_test.go
    - infra/README.md
    - contracts/job/README.md
    - apps/backend/CLAUDE.md
    - contracts/job/operations.json
    - CLAUDE.md
  - New:
    - apps/backend-go/job_service_client.go
    - apps/backend-go/job_service_client_test.go
    - apps/backend-go/CLAUDE.md
  - Removed:
    - apps/backend-go/job_store.go
