## Why

路由切換 D（#70，父 issue #75）要讓 Go AI 解析器不再直接讀寫 S3 的 `jobs/`，改經任務服務（`<stack 名稱>-python-jobs`）存取任務；但任務服務目前只有讀取類的 `get` 與 `get_packageable`，建立任務、記錄派送結果、認領與寫回結果的規則都還寫在 Go（`apps/backend-go/submission.go`、`apps/backend-go/worker.go`）。Go 要能呼叫，這些寫入操作必須先由 Backend CD 部署到任務服務，所以提供方先獨立成這個 change，Go 的切換在 `02-switch-go-to-job-service`。

## What Changes

- 任務服務的內部 API 新增六個寫入操作：
  - `create`：以呼叫端給的任務 ID（Go 的 Idempotency-Key）建立 AI 任務，任務期限是建立後 8 分鐘；任務已存在時套用重送規則，並以 `next` 告訴呼叫端下一步（`dispatch`、`accepted`、`failed`）。逾期又沒有受理紀錄的任務在這裡收斂成逾時失敗，已受理的任務不改寫。
  - `confirm_dispatch`：記錄背景 worker 已受理（`dispatch_confirmed_at`）。
  - `reject_dispatch`：派送被確定拒絕時，把還沒受理的任務改成失敗，訊息「服務暫時無法開始處理這篇文章，請稍後再重新提交。」從 Go 搬到任務服務。
  - `claim`：worker 以自己每次產生的認領代號認領任務；同一個代號重送得到相同結果，別的代號回 `already_claimed`。
  - `complete`、`fail`：worker 以非同步呼叫寫回結果，任務服務只接受同一個認領代號、期限前送到的結果；`fail` 也能只回報「解析到期」，由任務服務寫入逾時結果。
- 新增錯誤代號 `conflict`、`not_processing`、`already_claimed`、`claim_mismatch`、`expired`，沿用「一個代號一種訊息」的對照表；`unavailable` 擴大到所有會做條件寫入的同步操作。
- S3 出口新增「只在不存在時建立」的條件寫入（`IfNoneMatch: *`）。
- 新增 `contracts/job/operations.json`：每個操作的請求與回應範例，任務服務以它測試自己的回應，Go 在 `02-switch-go-to-job-service` 以同一份檔案測試客戶端。
- 後端版號 patch（部署時 `main` 上的版號加一個 patch；2026-12-16 是 2.3.0 → 2.3.1）。對外的 HTTP 路由與行為不變；在 `02-switch-go-to-job-service` 上線前，新操作沒有呼叫者。
- 封存前補一個 patch（2.3.1 → 2.3.2），讓 02 上線後查得到被丟掉的付費結果：`complete`／`fail` 沒有成功時印的 `job_result_ignored`，在 `not_processing` 時多帶已保存的 `status`；這兩個操作以函式錯誤結束時，先印一行帶任務 ID 的 `job_result_failed`；觀察方式改成同時看這兩種紀錄與任務服務的 `Throttles`、`Errors`、`AsyncEventsDropped` 指標。

## Capabilities

### New Capabilities

（無）

### Modified Capabilities

- `backend-job-service`：內部 API 從兩個讀取操作擴大成八個操作，新增建立與重送、派送結果、認領、寫回結果的規則、錯誤代號，以及操作範例的共用契約。

## Impact

- Affected specs: backend-job-service
- Affected code:
  - Modified:
    - apps/backend/src/data_models.py
    - apps/backend/src/jobs/api.py
    - apps/backend/src/jobs/errors.py
    - apps/backend/src/jobs/repository.py
    - apps/backend/src/jobs/service.py
    - apps/backend/src/storage/s3.py
    - apps/backend/tests/flow_fakes.py
    - apps/backend/tests/flow_wiring.py
    - apps/backend/pyproject.toml
    - apps/backend/uv.lock
    - apps/backend/CLAUDE.md
    - apps/backend/README.md
    - apps/backend/docs/README_zh-TW.md
    - apps/backend/docs/README_en-US.md
    - contracts/job/README.md
    - contracts/job/cases.json
    - infra/README.md
  - New:
    - apps/backend/tests/test_job_service_writes.py
    - apps/backend/tests/test_job_operation_contracts.py
    - contracts/job/operations.json
  - Removed: 無
- 部署：只換三支 Python 函式的映像，`infra/photo-resources.yaml` 不變（任務服務的角色已有 `jobs/*` 的讀寫）。
