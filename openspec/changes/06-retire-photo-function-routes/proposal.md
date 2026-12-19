## Why

路由切換 C（#69）的最後一步。05（平台 1.3.1）已在測試與正式環境上線，API Gateway 把 `POST /api/photos` 直接交給任務服務，照片函式（`<環境>-python-photo-parser`）只剩擷取 worker，但還留著過渡期的東西：

- **程式**：轉送提交的程式、`router.route`／`find_handler` 與 `app.py` 的路由查找。`extract_route_info` 遇到形狀不對的事件會拋錯（#116）。
- **權限與設定**：
  - 讀寫 `jobs/` 的 S3 權限與 `S3_BUCKET_NAME`。
  - 呼叫打包服務的權限與 `PACKAGER_FUNCTION_NAME`。
  - 呼叫自己的權限（派送改由任務服務負責）。
  - `<環境>-PythonFunctionArn` 匯出。
- **#67 留下的過渡結構**：
  - 打包服務仍接受照片函式以前送的內部請求（`request_package`、`get_package`），打包路由也經同一組信封呼叫打包規則。
  - `routes.job_responses`、`routes.package_responses` 各只剩一個使用者。
  - 兩個路由模組的未知路由處理重複一份。
  - 兩個匯出的 `Description` 還是 #67 之前的說法。
- **說明過時**：程式註解與文件還寫著「`POST /api/photos` 由照片函式轉送」（#81 留給 06 的項目）。

這些都只在 action 下架、路由切走之後才能收掉。#69 規劃 Python 這一步是 patch：沒有任何對外行為改變。

後端 3.0.1（`fix-regular-dispatch-and-debug-logs`）已上線：照片函式入口每次呼叫先記一行不含請求內容的事件摘要。這一步保留這個行為。

## What Changes

- **照片函式只跑擷取 worker**：
  - `app.lambda_handler` 清空收集的紀錄，記一行事件摘要（3.0.1 的行為不變），然後只把 `_async_worker` 事件交給 `workers.dispatch`。
  - 其他事件（含 API Gateway 事件、不是物件的事件、`requestContext` 不是物件的事件）一律忽略：印一行不含事件內容的 `event_ignored`，回傳 `None`，不拋錯。
  - 刪除：
    - `routes/photos.py`。
    - `router.route`、`find_handler`。
    - `app.py` 的路由查找與 CORS preflight 分支。
  - 照片函式的匯入鏈不再含 `router`；事件摘要判斷 HTTP 事件改在 `app.py` 自己做。
- **#116**：`router.extract_route_info` 先確認事件、`requestContext` 與 `http` 都是物件，否則回傳空字串。照片函式也不再呼叫它。Closes #116。
- **打包服務只接打包路由與打包 worker**：
  - 刪除內部請求的處理與 `packager.api` 的信封，`routes.packages` 在同一個行程直接呼叫打包規則。
  - 帶 `op` 的事件改成忽略（`event_ignored`）。
- **合併回應模組、統一未知路由**：
  - `routes.job_responses` 併入 `routes.jobs`，`routes.package_responses` 併入 `routes.packages`。
  - 兩個路由模組的未知路由回應改用 `router` 的同一個函式。
- **模板 `infra/photo-resources.yaml`**：
  - 照片函式的受管政策移除 `S3JobStorage`、`S3BucketObjectCheck`、`LambdaSelfInvoke`、`LambdaPackagerInvoke`，只剩呼叫任務服務。
  - 照片函式移除 `S3_BUCKET_NAME`、`PACKAGER_FUNCTION_NAME`。
  - 移除 `PythonFunctionArn` 輸出。
  - 更新 `PackagerFunctionArn`、`JobServiceFunctionArn` 的 `Description`。
- **合約測試**：`infra/contract/shared/photo_resources_test.go` 對照新的權限、環境變數與兩個匯出。
- **說明同步**（#81 留給 06 的項目）：
  - Python 原始碼註解不再寫照片函式轉送（`job_service_app.py`、`routes/jobs.py`、`jobs/__init__.py`、`app.py`、`workers.py`）。
  - 文件不再寫死「目前正式是 `backend-v3.0.1`」。
  - 節流時 503 的說明只留一份完整版本。
  - `infra/README.md` 的匯出表刪除 `PythonFunctionArn` 那一列。
- **合併前確認**：以 `naver-readonly` 確認 `prod-PythonFunctionArn` 已沒有匯入方，並預覽變更清單。
- **記錄 `get` 的呼叫者**（#69 範圍）：任務服務的 `get` 操作若仍沒有呼叫者，開 issue 移除。
- **版號**：Python patch（3.0.1 → 3.0.2）。

## Non-Goals

- **記憶體用完的根本解法**：#125。
- **任務服務 `get` 操作的移除**：這一步只記錄呼叫者；沒有呼叫者時另開 issue，不在這裡刪除。
- **Go、Web、平台**：不動。05 已讓平台不再匯入照片函式的 ARN。
- **`infra/platform/api-gateway.yaml` 檔頭註解的「既有的 Python 路由」**（#81 的第 5 條）：改平台模板要 bump 平台版號，留給下一次平台變更。
- **#81 的其他項目**（第 1、2、4、7、8、10、11 條）：留在 #81，不在這一步處理。
- **03、04 之前任務的過渡分支**（沒有 `parser` 當成一般任務、以 `created_at` 推算期限）：這一步不刪，開 issue 記錄刪除條件，Web 的過時註解也記在同一個 issue。

## Capabilities

### New Capabilities

(none)

### Modified Capabilities

- `backend-photo-extraction`：
  - 新增「The photo function runs only the extraction worker」。
  - 移除「The photo function forwards regular job submissions to the job service」。
  - 「Extraction worker publishes the job result」不再說照片函式處理 `POST /api/photos`。
- `backend-ai-photo-parser`：「Test extraction infrastructure can be provisioned independently」改成照片函式的角色只能呼叫任務服務、沒有 S3 權限、不匯出 ARN。
- `backend-api-routes`：
  - 「API routes reject malformed request bodies」不再引用轉送。
  - 「The photo function keeps collected log entries only for the current invocation」的事件改成 worker 與被忽略的事件，紀錄仍是事件摘要。
  - 「The What's New endpoint is retired」：後端的 404 改由任務服務與打包服務回應，照片函式忽略。
  - 「Debug output does not record request contents」：`POST /api/photos` 直接送到任務服務；照片函式收到請求時只記摘要與 `event_ignored`。
- `backend-image-packaging`：
  - 新增「The packaging service serves only package routes and package workers」。
  - 移除「Packaging service answers internal requests」。
  - 「Packaging service loads no extraction code」「The packaging service reads jobs only through the job service」「The packaging service keeps collected log entries only for the current invocation」「The packaging service answers the package routes」改成沒有內部請求與回應模組的說法。
- `backend-job-service`：「The job service loads only job code」的路由模組只剩 `routes` 與 `routes.jobs`。
- `infrastructure-environments`：
  - 「Environments are defined by shared templates」：照片函式沒有 S3 設定，不匯出它的 ARN。
  - 「Python self-invocation accepts qualified function ARNs」：照片函式只能呼叫任務服務。
  - 「Packaging service owns package storage access」：照片函式沒有任何 S3 權限。
  - 「Service routes in the API template have handlers in the service route tables」：照片函式的 ARN 不再匯出，平台匯入它會被當成未知匯出。

## Impact

- Affected specs: `backend-photo-extraction`, `backend-api-routes`, `backend-image-packaging`, `backend-job-service`, `infrastructure-environments`, `backend-ai-photo-parser`
- Affected code:
  - Modified:
    - apps/backend/src/app.py
    - apps/backend/src/router.py
    - apps/backend/src/packager_app.py
    - apps/backend/src/routes/jobs.py
    - apps/backend/src/routes/packages.py
    - apps/backend/src/job_service_app.py
    - apps/backend/src/jobs/__init__.py
    - apps/backend/src/workers.py
    - apps/backend/src/data_models.py
    - apps/backend/src/packager/service.py
    - apps/backend/src/routes/__init__.py
    - apps/backend/tests/test_http_helpers.py
    - apps/backend/tests/test_packager_service.py
    - apps/backend/tests/test_architecture_boundaries.py
    - apps/backend/tests/test_resource_routes.py
    - apps/backend/tests/test_invocation_log_scope.py
    - apps/backend/tests/test_debug_output_scope.py
    - apps/backend/tests/test_flow_fakes_lambda.py
    - apps/backend/tests/test_job_service_packaging.py
    - apps/backend/tests/test_workers.py
    - apps/backend/tests/flow_wiring.py
    - apps/backend/tests/test_routes.py
    - apps/backend/tests/test_extraction_flow.py
    - apps/backend/tests/test_job_service_client_calls.py
    - apps/backend/tests/test_packaging_flow.py
    - infra/photo-resources.yaml
    - infra/contract/shared/photo_resources_test.go
    - apps/backend/pyproject.toml
    - apps/backend/uv.lock
    - apps/backend/CLAUDE.md
    - apps/backend/README.md
    - apps/backend/docs/README_zh-TW.md
    - apps/backend/docs/README_en-US.md
    - infra/README.md
  - New:
    - apps/backend/tests/test_photo_function_entry.py
    - apps/backend/tests/test_photo_job_routes.py
  - Removed:
    - apps/backend/src/routes/photos.py
    - apps/backend/src/routes/job_responses.py
    - apps/backend/src/routes/package_responses.py
    - apps/backend/src/packager/api.py
    - apps/backend/tests/test_photo_submission_forward.py
