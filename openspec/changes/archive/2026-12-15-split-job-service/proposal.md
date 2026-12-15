## Summary

新增 Python 任務服務函式，擁有 `jobs/` 的讀取與逾期收斂，先提供兩個讀取類的內部操作（`get`、`get_packageable`）；打包服務改經任務服務確認任務能不能打包，之後收回打包服務對 `jobs/*` 的全部權限。

## Motivation

- 打包服務（#65 拆出）現在仍自己讀 `jobs/` 的任務文件，讀到逾期的處理中任務時還會自己改寫成 `failed`。它的角色因此暫時保有 `jobs/*` 的 `s3:GetObject` 與 `s3:PutObject`（`infra/photo-resources.yaml` 的 `PackagerRole`，`S3JobStorage` 這一段），任務規則與任務資料的寫入者不只一個。
- #72 已把打包 log 搬到 `packages/`（PR #149，後端 2.2.1），收回 `s3:PutObject` 的前置條件已滿足；剩下的寫入只來自逾期收斂，讀取只來自「確認任務能不能打包」，兩者都能交給任務服務。
- 依「後端與 CI/CD 對齊計畫」（2026-12-04 定案），任務服務是 `jobs/` 唯一的讀寫者；這次先讓打包服務不再碰 `jobs/`，照片函式與 Go 改經任務服務是後續的 #69、#70。
- 後續的 #67（`GET /api/jobs/{job_id}` 接到任務服務）需要任務服務已部署並匯出函式 ARN；新增函式要先部署提供方，所以這次一併匯出。

## Proposed Solution

- **任務服務函式**：`photo-resources` 模板在兩個環境新增 `<stack 名稱>-python-jobs`，沿用同一個 Python 映像，以 `ImageConfig.Command` 換成新入口 `job_service_app.lambda_handler`；自己的執行角色只開 `jobs/*` 的讀寫與整個 bucket 的 `s3:ListBucket`，自己的日誌群組；匯出 `<環境>-JobServiceFunctionArn`。
- **內部 API**：Lambda 直接呼叫（`RequestResponse`），事件是 `{"op": ...}`，回傳 JSON 物件，比照打包服務的寫法：
  - `get`：讀任務，逾期的處理中任務（AI 或一般）先收斂成 `failed`，回傳任務文件。
  - `get_packageable`：同樣先收斂，任務已完成才回傳保存的任務文件（打包會用到其中的任務種類與照片網址）；不能打包時回 `not_ready` 並帶已保存的狀態與任務種類。
  - 錯誤以固定代號回報並附 `retryable`；逾期收斂持續被搶先時回可重試的 `unavailable`。任務規則沿用 `jobs/service.py`，不改任何規則。
- **打包服務改經任務服務**：`request_package` 與打包 worker 改呼叫新的 `jobs/client.py`（經 `workers.invoke_sync` 同步呼叫一次、不重試），不再匯入 `jobs.service` 與 `jobs.repository`，由邊界測試看守。任務服務被節流時，`request_package` 回可重試的 `unavailable`，照片函式轉成 HTTP 503「打包服務忙碌中，請稍後再試。」；打包 worker 則把打包標成失敗並帶同一句訊息。
- **兩個 PR 依序上線**（同一個 change）：
  1. 第一個 PR（後端 2.2.2）：新增任務服務函式與內部 API、打包服務改呼叫任務服務；打包服務暫時保留 `jobs/*` 權限，部署當下仍在跑的舊程式不受影響。
  2. 第二個 PR（後端 2.2.3）：第一個 PR 正式部署並確認後，收回打包服務角色對 `jobs/*` 的 `s3:GetObject` 與 `s3:PutObject`。

## Impact

- Affected specs:
  - `backend-job-service`（新增）：任務服務的內部 API、入口清空收集的紀錄、入口不載入擷取與打包程式。
  - `backend-image-packaging`：打包服務的內部 API 多一個 `unavailable` 代號；照片函式把 `unavailable` 轉成 503；打包服務只經任務服務讀任務；打包 worker 在任務服務被節流時的失敗訊息；一般任務逾期收斂改由任務服務執行。
  - `infrastructure-environments`：模板多一支任務服務函式與匯出；打包服務角色可以同步呼叫任務服務；三個角色的 S3 權限表（打包服務不再有 `jobs/*`，任務服務只有 `jobs/*`）。
- Affected code:
  - New:
    - apps/backend/src/job_service_app.py
    - apps/backend/src/jobs/api.py
    - apps/backend/src/jobs/client.py
    - apps/backend/src/jobs/errors.py
    - apps/backend/tests/test_job_service.py
    - apps/backend/tests/test_job_service_packaging.py
  - Modified:
    - apps/backend/src/jobs/__init__.py
    - apps/backend/src/jobs/service.py
    - apps/backend/src/data_models.py
    - apps/backend/src/workers.py
    - apps/backend/src/packager/service.py
    - apps/backend/src/packager/api.py
    - apps/backend/src/packager/worker.py
    - apps/backend/src/routes/photos.py
    - apps/backend/tests/flow_fakes.py
    - apps/backend/tests/flow_wiring.py
    - apps/backend/tests/test_flow_fakes_lambda.py
    - apps/backend/tests/test_architecture_boundaries.py
    - apps/backend/tests/test_invocation_log_scope.py
    - apps/backend/tests/test_packager_service.py
    - apps/backend/tests/test_package_forwarding.py
    - apps/backend/tests/test_packaging_flow.py
    - apps/backend/tests/test_workers.py
    - apps/backend/pyproject.toml
    - apps/backend/uv.lock
    - apps/backend/CLAUDE.md
    - apps/backend/README.md
    - apps/backend/docs/README_en-US.md
    - apps/backend/docs/README_zh-TW.md
    - infra/photo-resources.yaml
    - infra/contract/shared/photo_resources_test.go
    - infra/contract/account/account_bootstrap_test.go
    - infra/README.md
  - Removed: 無
