## Why

路由切換 C（#69）的第四步。03 之後，照片函式（`<環境>-python-photo-parser`）的擷取 worker 已經只經任務服務讀寫任務，但 `POST /api/photos` 仍由照片函式依請求裡的 `action` 做四件事：

- `download`：以舊的 `jobs.service.create` 建立任務（期限 5 分鐘）。
- `status`：直接讀 `jobs/`。
- `package`、`package_status`：轉給打包服務。

這造成兩個問題：

- **兩套提交規則**：一般任務有兩套提交規則（照片函式與 02 的任務服務路由），期限也不一致（5 分鐘與 8 分鐘）。
- **兩條查詢路徑**：Web 1.9.0 起已不送 `action`，改用 `GET /api/jobs/{job_id}`、`POST /api/packages`、`GET /api/packages/{package_id}`，但舊 action 仍是第二條讀取任務與打包的路徑。

#69 的版號規劃是 Python major、平台 patch：破壞性變更（拿掉 action）由 Python 上線，平台之後只換整合對象。所以這一步讓照片函式把 `POST /api/photos` 原樣轉給任務服務，提交與拒絕都由任務服務決定。05 再讓 API Gateway 直接接任務服務，行為不變。

## What Changes

- **轉送提交**：照片函式收到 `POST /api/photos` 時，不讀本文與標頭，以同步呼叫把整個事件原樣交給任務服務（`JOB_SERVICE_FUNCTION_NAME`，03 已提供），並原樣回傳任務服務的回應。
  - **呼叫方式**：讀取逾時 15 秒，不重試。
  - **被節流**：回 503「服務暫時忙碌，請稍後再試一次。」。
  - **其他失敗**：以函式錯誤結束。
  - **紀錄**：每次印一行 `submission_forward`（`outcome`、`duration_ms`、成功時的 `http_status`）。
- **移除 action（破壞性變更）**：
  - 照片函式不再處理 `download`、`status`、`package`、`package_status`，也不再回「未知的 action」。
  - Web 1.9.0 之前的頁面送來帶 `action` 的請求，由任務服務回 400「這次送出的內容無法處理，請重新整理頁面後再試一次。」（02 的規則）。
  - 一般任務改由任務服務建立：`parser: "regular"`，期限 8 分鐘。
- **移除不再使用的程式**：
  - `routes/photos.py` 的四個 action 處理、`data_models.PhotoAction`。
  - `jobs.service.create`。
  - `packager/client.py`（照片函式不再呼叫打包服務）。
  - `app.py` 的請求內容檢查（只剩任務服務與打包服務需要）。
  - 新的邊界測試：照片函式入口不匯入 `jobs.service`、`jobs.repository`、`packager` 底下任何模組與 `request_body`。
- **spec 改寫**：所有以 action 描述的需求改成以路由描述。
  - 打包：`package`／`package_status` → `POST /api/packages`／`GET /api/packages/{package_id}`。
  - 狀態查詢：→ `GET /api/jobs/{job_id}`。
  - 請求內容檢查：改成任務服務與打包服務共用的規則。
  - 「Photo function forwards package actions to the packaging service」整條移除。
  - `photo-jobs` 新增兩種任務共用同一套建立、期限、查詢與打包路由的需求。
- **合併前的門檻**（#68 交接）：以 `naver-readonly` 唯讀查正式環境照片函式的 `legacy_action_request`（03 加的紀錄，只有舊頁面的請求會帶 `action`），最近連續 3 天都是 0 筆才合併。
- **回復下限**（`infra/README.md`）：
  - Web 不能回到 `web-v1.9.0` 之前。
  - 記錄 Python 3.0.0 的回復方式。
- **版號**：Python major（2.5.0 → 3.0.0）。

## Non-Goals

- **API Gateway 的 `POST /api/photos` 改接任務服務**：`05-point-photo-route-at-job-service`（平台 patch）。這一步之後，照片函式的轉送只是多一段呼叫，行為與 05 之後相同。
- **刪除轉送、`routes/photos.py`、`router.route`／`find_handler`，收回照片函式的 S3 權限、`PACKAGER_FUNCTION_NAME`、`LambdaPackagerInvoke`、`LambdaSelfInvoke` 與 `PythonFunctionArn` 匯出**：`06-retire-photo-function-routes`。
  - 部署當下還在執行的舊程式仍會直接讀寫 `jobs/`，同一次部署收回權限不安全，比照 Go 的兩個 PR。
- **#116（非 API Gateway 事件查路由可能拋錯）**：`extract_route_info` 在 06 隨路由程式一起改寫；這一步只收 `POST /api/photos` 與未知路徑，不改它的行為。
- **`packager.api` 的回應外殼、`job_responses` 與 `package_responses` 的合併、兩種路由寫法的統一**：06。
- **記憶體用完的根本解法**：#125。

## Capabilities

### New Capabilities

(none)

### Modified Capabilities

- `backend-photo-extraction`:
  - 「Python accepts regular extraction jobs asynchronously」改名並改寫成照片函式轉送提交。
  - 「Status query reports the stored regular job」改名並改寫成任務狀態路由。
  - 「Regular jobs end at their deadline」改由任務服務的讀取說明。
- `backend-image-packaging`：
  - 「Package action accepts job_id and optional indices」與「Package status query returns current state」改名並改寫成路由。
  - 快取、派送、worker、逾期收斂、經任務服務讀任務、打包路由、入口匯入共七條需求改寫成不提 action。
  - 「Photo function forwards package actions to the packaging service」移除。
- `backend-job-service`：「The job service answers internal requests」與「The job service answers the job status route」不再以照片函式的狀態查詢為準，改成獨立描述。
- `backend-api-routes`：
  - 「The photo function rejects malformed request bodies」改名為任務服務與打包服務共用的請求內容檢查。
  - 「The photo function keeps collected log entries only for the current invocation」的情境改成轉送與 worker。
- `backend-ai-photo-parser`：「Python can look up a stable AI extraction result」的狀態查詢改成 `GET /api/jobs/{job_id}`。
- `photo-jobs`：新增兩種任務共用同一套路由與期限的需求。

## Impact

- Affected specs: `backend-photo-extraction`, `backend-image-packaging`, `backend-job-service`, `backend-api-routes`, `backend-ai-photo-parser`, `photo-jobs`
- Affected code:
  - Modified:
    - apps/backend/CLAUDE.md
    - apps/backend/README.md
    - apps/backend/docs/README_en-US.md
    - apps/backend/docs/README_zh-TW.md
    - apps/backend/pyproject.toml
    - apps/backend/src/app.py
    - apps/backend/src/data_models.py
    - apps/backend/src/extraction/naver.py
    - apps/backend/src/job_service_app.py
    - apps/backend/src/jobs/__init__.py
    - apps/backend/src/jobs/api.py
    - apps/backend/src/jobs/client.py
    - apps/backend/src/jobs/repository.py
    - apps/backend/src/jobs/service.py
    - apps/backend/src/packager/api.py
    - apps/backend/src/packager/service.py
    - apps/backend/src/packager_app.py
    - apps/backend/src/request_body.py
    - apps/backend/src/routes/__init__.py
    - apps/backend/src/routes/job_responses.py
    - apps/backend/src/routes/jobs.py
    - apps/backend/src/routes/package_responses.py
    - apps/backend/src/routes/packages.py
    - apps/backend/src/routes/photos.py
    - apps/backend/src/workers.py
    - apps/backend/tests/api.http
    - apps/backend/tests/flow_fakes.py
    - apps/backend/tests/flow_wiring.py
    - apps/backend/tests/test_ai_job_state.py
    - apps/backend/tests/test_ai_packaging.py
    - apps/backend/tests/test_architecture_boundaries.py
    - apps/backend/tests/test_extraction_flow.py
    - apps/backend/tests/test_flow_fakes_lambda.py
    - apps/backend/tests/test_invocation_log_scope.py
    - apps/backend/tests/test_job_service_packaging.py
    - apps/backend/tests/test_malformed_request_body.py
    - apps/backend/tests/test_packaging_flow.py
    - apps/backend/tests/test_regular_job_expiry.py
    - apps/backend/tests/test_resource_routes.py
    - apps/backend/tests/test_route_table_template.py
    - apps/backend/tests/test_workers.py
    - apps/backend/uv.lock
    - infra/README.md
    - infra/contract/platform/route_tables_test.go
  - New:
    - apps/backend/tests/test_photo_submission_forward.py
  - Removed:
    - apps/backend/src/packager/client.py
    - apps/backend/tests/test_package_forwarding.py
