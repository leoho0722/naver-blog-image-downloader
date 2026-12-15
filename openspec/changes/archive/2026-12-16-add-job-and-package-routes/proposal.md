## Why

Web 現在查任務進度、送出打包、查打包進度，都要以 `POST /api/photos` 帶 `action` 送到照片函式，照片函式再轉給任務規則或打包服務；查詢是 JSON 的 POST，每次輪詢都先送一次 CORS 預檢，三種流量也擠在同一條路由，無法分開看指標或節流。任務服務（#66）與打包服務（#65）都已上線並匯出函式 ARN，依「後端與 CI/CD 對齊計畫」的步驟 A（#67），現在把這三種請求改由新的資源路由直接接到各自的服務。

## What Changes

- 新增三條 API 路由，回應與 `POST /api/photos` 對應 action 的狀態碼與內容相同：
  - `GET /api/jobs/{job_id}`：接到任務服務函式，取代 `status`。
  - `POST /api/packages`（內容 `{"job_id": ..., "indices": ...}`）：接到打包服務函式，取代 `package`。
  - `GET /api/packages/{package_id}`：接到打包服務函式，取代 `package_status`。
- 任務服務與打包服務的入口能分辨 API Gateway 的 HTTP 事件：HTTP 事件交給新的路由模組，其他事件照舊交給內部 API（打包服務的背景 worker 事件也照舊）。收到沒設定的路由時回 404，並留下 `http_route_unknown` 紀錄。
- 兩條 GET 路由的回應帶 `Cache-Control: no-store`，進度與下載連結不會被瀏覽器或中間的快取重用；`build_response` 改成每次回傳新的標頭，額外的標頭不會影響其他回應。
- `POST /api/packages` 沿用照片函式的嚴格請求內容檢查，格式錯誤一樣回 400；檢查程式從照片函式的入口抽成共用模組。
- 照片函式的任務狀態與打包回應對照抽成 `routes/` 套件裡的共用模組，新舊路由用同一份程式產生回應；`POST /api/photos` 的所有 action 行為與回應不變。
- API Gateway 模板新增三條路由，各有自己的整合與呼叫權限，經 `<環境>-JobServiceFunctionArn`、`<環境>-PackagerFunctionArn` 接到函式；兩個環境的 CORS 允許方法加上 `GET`。
- 架構邊界測試改成三個入口各自限定能載入的路由模組，並看守只有路由層與入口可以匯入路由套件與回應組裝模組。
- 分兩個 PR 上線：先合併後端（2.2.4 → 2.3.0）並確認 Backend CD 部署成功，再合併平台（1.2.0 → 1.3.0）加路由。

## Non-Goals

（寫在 design.md 的 Goals / Non-Goals）

## Capabilities

### New Capabilities

（無）

### Modified Capabilities

- `backend-job-service`：任務服務回應 `GET /api/jobs/{job_id}`；內部 API 的「無法辨識的請求」不含 HTTP 事件；入口的載入邊界從「不載入整個 `routes` 套件」改成「不載入照片路由與打包路由」。
- `backend-image-packaging`：打包服務回應 `POST /api/packages` 與 `GET /api/packages/{package_id}`；內部 API 的「無法辨識的請求」不含 HTTP 事件；清空收集紀錄的事件種類多了 HTTP 事件；打包服務只能載入 `routes`、`routes.packages`、`routes.package_responses` 這三個路由模組。
- `infrastructure-environments`：API Gateway 模板擁有三條新路由，並因此要求 photo-resources stack 先於 API Gateway stack 部署。
- `backend-ai-photo-parser`：正式環境的 CORS 允許方法加上 `GET`，GitHub Pages 以外的來源一樣拿不到允許標頭。

## Impact

- Affected specs：`backend-job-service`、`backend-image-packaging`、`infrastructure-environments`、`backend-ai-photo-parser`
- Affected code:
  - New:
    - apps/backend/src/request_body.py
    - apps/backend/src/routes/job_responses.py
    - apps/backend/src/routes/package_responses.py
    - apps/backend/src/routes/jobs.py
    - apps/backend/src/routes/packages.py
    - apps/backend/tests/test_resource_routes.py
  - Modified:
    - apps/backend/src/app.py
    - apps/backend/src/router.py
    - apps/backend/src/response_builder.py
    - apps/backend/src/routes/__init__.py
    - apps/backend/src/routes/photos.py
    - apps/backend/src/job_service_app.py
    - apps/backend/src/packager_app.py
    - apps/backend/src/packager/api.py
    - apps/backend/tests/test_architecture_boundaries.py
    - apps/backend/tests/flow_fakes.py
    - apps/backend/tests/api.http
    - apps/backend/pyproject.toml
    - apps/backend/uv.lock
    - apps/backend/CLAUDE.md
    - apps/backend/README.md
    - apps/backend/docs/README_zh-TW.md
    - apps/backend/docs/README_en-US.md
    - infra/platform/api-gateway.yaml
    - infra/platform/VERSION
    - infra/contract/platform/api_gateway_test.go
    - infra/README.md
  - Removed：（無）
- API：新增三條路由；`POST /api/photos` 不變。Web 改用新路由是 #68，舊 action 下架是 #69；模板與 Python 路由名稱的比對測試是 #158（要在 #68 之前完成）。
- 部署順序：後端 PR 的 Backend CD 成功後，才合併平台 PR；平台 PR 合併後，`<環境>-PackagerFunctionArn` 與 `<環境>-JobServiceFunctionArn` 有了匯入方，photo-resources 模板不能再改名或移除這兩個匯出；`prod-photo-resources` 用目前的模板搭配舊映像回復時，映像最早只能是 `backend-v2.3.0`。
