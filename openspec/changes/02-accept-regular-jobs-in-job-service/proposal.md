## Why

路由切換 C（#69）的目標，是讓一般任務也改由任務服務建立，照片函式只剩擷取 worker。#70 已經讓任務服務有六個寫入操作，Go 的 AI 任務也改經任務服務，但一般任務還用不了：

- `create` 與 `claim` 只接受 `parser: "ai"`。
- 擷取 log 寫在 `jobs/{job_id}/{job_id}_logs.json`，只有照片函式自己能寫；之後收回照片函式的 S3 權限時，就沒有人能寫。
- 任務服務沒有提交入口，也不能呼叫任何 Lambda 函式，無法觸發擷取 worker。

依「提供方先上線」的做法（比照 #67 與 #70），這個 change 先讓任務服務具備這三件事，但還沒有呼叫者：API Gateway 仍接照片函式，照片函式照舊。後面的 change 才讓擷取 worker 改用它們（03）、照片函式把提交轉給任務服務（04）、API Gateway 改接任務服務（05）。

## What Changes

- **`create` 與 `claim` 接受 `parser: "regular"`**：
  - 一般任務的期限和 AI 任務相同，是建立後 8 分鐘。
  - 保存的任務沒有 `parser` 時，當成 `"regular"`；照片函式建立的舊任務因此能被新的擷取 worker 認領。
  - 逾時訊息依 `parser` 決定，一般任務是「照片擷取逾時，請重新提交文章。」。
- **新操作 `save_extraction_log`**：
  - 同步呼叫，由認領任務的 worker 帶自己的認領代號保存擷取 log。
  - 位置不變，仍是 `jobs/{job_id}/{job_id}_logs.json`。
  - 認領代號不符時不寫入。
- **任務服務的 HTTP 路由 `POST /api/photos`**：一般任務的提交入口，請求規則與回應比照 Go 的 `POST /api/photos/agent`。
  - **請求檢查**：
    - 本文只能有 `blog_url`，舊頁面送的 `action` 這類欄位回 400「這次送出的內容無法處理，請重新整理頁面後再試一次。」。
    - 網址不合格回 400「請貼上單篇 Naver 部落格文章的網址。」。
    - `Idempotency-Key` 必須剛好一個且是 UUID，它就是 `job_id`。
  - **建立與派送**：
    - 經 `jobs.api` 呼叫 `create`（`parser: "regular"`），走同一段欄位檢查。
    - `next` 是 `dispatch` 時，以非同步呼叫觸發擷取 worker，事件只帶 `job_id`。
    - 派送結果分三類：已確認、結果不明、確定拒絕。確定拒絕時呼叫 `reject_dispatch`；已確認時不呼叫 `confirm_dispatch`，重複派送由 `claim` 去重。
  - **回應**：202、409、500、503 比照 Go。
  - **紀錄**：`submit_rejected` 與 `dispatch_failure` 兩個事件，名稱與欄位和 Go 相同。
- **任務服務角色可以呼叫照片函式**：
  - 只能以非同步方式呼叫同一個 stack 的照片函式，ARN 由照片函式的名稱組成，不用 `GetAtt`，03 讓照片函式反過來呼叫任務服務時才不會互相依賴。
  - 任務服務新增環境變數 `EXTRACTION_FUNCTION_NAME`。
- **共用範例**：`contracts/job/operations.json` 加上一般任務的 `create`、`claim` 與 `save_extraction_log` 的範例。Go 的客戶端不會送這些請求，Go 測試要逐一列名略過。
- **版號**：
  - Python patch（2.4.0 → 2.4.1）：沒有呼叫者，對使用者沒有差異，但模板與程式都要部署。
  - Go patch（1.0.9 → 1.0.10）：只改測試，但 Go 的映像會帶入測試檔。

## Non-Goals

- 擷取 worker 改用任務服務：屬於 `03-move-extraction-worker-to-job-service`。
- 照片函式把提交轉給任務服務、移除 `action`：屬於 `04-forward-photo-submissions-to-job-service`。
- API Gateway 改接任務服務：屬於 `05-point-photo-route-at-job-service`。
- 收回照片函式的 S3 權限、刪除舊的 `jobs.service` 函式：屬於 03、04 與 `06-retire-photo-function-routes`。
- 給 `POST /api/photos` 加節流，或把任務服務拆成只收內部呼叫的函式：沿用 #70 的決定，等三個觀察訊號出現時再評估。

## Capabilities

### New Capabilities

（無）

### Modified Capabilities

- `backend-job-service`：
  - 「The job service answers internal requests」加入保存擷取 log 的操作，並允許任務服務派送擷取 worker。
  - 「The job service creates and replays submitted jobs」與「The job service lets one worker claim a job」接受 `parser: "regular"`。
  - 「The job service answers the job status route」的未知路由不再包含 `POST /api/photos`。
  - 「Job service operations have shared examples」要求一般任務與保存擷取 log 的範例。
  - 新增「The job service stores the extraction log」與「The job service accepts regular job submissions」。
- `backend-ai-photo-parser`：「The Go backend reaches jobs only through the job service」的共用範例檢查，排除 Go 測試列名不送出的範例。
- `infrastructure-environments`：「Python self-invocation accepts qualified function ARNs」改成任務服務角色可以非同步呼叫同一個 stack 的照片函式，任務服務有 `EXTRACTION_FUNCTION_NAME`。

## Impact

- Python：
  - 程式：`apps/backend/src/jobs/api.py`、`apps/backend/src/jobs/service.py`、`apps/backend/src/jobs/repository.py`、`apps/backend/src/data_models.py`、`apps/backend/src/routes/jobs.py`、`apps/backend/src/workers.py`、`apps/backend/src/job_service_app.py`、`apps/backend/src/jobs/submission.py`（新增）。
  - 測試：`apps/backend/tests/test_job_service_writes.py`、`apps/backend/tests/test_job_operation_contracts.py`、`apps/backend/tests/test_resource_routes.py`、`apps/backend/tests/test_workers.py`、`apps/backend/tests/test_architecture_boundaries.py`、`apps/backend/tests/test_regular_job_submission.py`（新增）、`apps/backend/tests/flow_wiring.py`、`apps/backend/tests/flow_fakes.py`。
  - 版號：`apps/backend/pyproject.toml`、`apps/backend/uv.lock`。
  - 文件：`apps/backend/CLAUDE.md`、`apps/backend/README.md`。
- 共用契約：`contracts/job/operations.json`、`contracts/job/README.md`。
- 模板：`infra/photo-resources.yaml`；合約測試在 `infra/contract/`。
- Go：`apps/backend-go/job_service_client_test.go`、`apps/backend-go/VERSION`。
- 文件：`infra/README.md`。
