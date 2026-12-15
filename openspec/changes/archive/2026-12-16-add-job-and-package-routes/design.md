## Context

- 目前 API 只有兩條路由：`POST /api/photos`（照片函式 `<stack>`，即正式的 `naver-blog-image-downloader`）與 `POST /api/photos/agent`（Go 函式）。任務進度（`status`）、送出打包（`package`）、打包進度（`package_status`）都是 `POST /api/photos` 的 action。
- 照片函式查任務進度時直接呼叫 `jobs.service.get`；打包相關的兩個 action 經 `packager.client` 同步呼叫打包服務，再由 `routes/photos.py` 把內部 API 的結果轉成 HTTP 回應。
- 任務服務（`<stack>-python-jobs`，入口 `job_service_app.lambda_handler`）與打包服務（`<stack>-python-packager`，入口 `packager_app.lambda_handler`）目前只接受內部事件 `{"op": ...}`；打包服務另外處理帶 `_async_worker` 的背景 worker 事件。photo-resources 模板已匯出兩者的 ARN（`<環境>-JobServiceFunctionArn`、`<環境>-PackagerFunctionArn`），目前沒有匯入方。
- 嚴格請求內容檢查（`_read_request_body` 與它用到的解析函式、`_MALFORMED_BODY_MESSAGE`）只寫在照片函式的入口 `app.py`。
- 照片函式的路由登記表（`router.py` 的 `_routes`）以字面路徑比對，不支援 `{job_id}` 這類路徑參數；`routes/__init__.py` 匯入 `routes.photos`，所以載入任何 `routes.*` 模組都會連帶載入照片路由。
- 架構邊界測試（`tests/test_architecture_boundaries.py`）看守三個入口的匯入鏈：任務服務不能載入 `extraction`、`packager`、`routes`、`playwright`；打包服務不能載入 `extraction`、`playwright`、`jobs.service`、`jobs.repository`；照片函式不能載入 `packager.worker`、`packager.service`。
- `response_builder.build_response` 與 `build_cors_preflight` 回傳的 `headers` 就是模組層級的 `CORS_HEADERS` 物件本身，不是複本。
- Deploy Test workflow 的映像由輸入的 commit 建置，CloudFormation 模板與參數檔一律取自 `main`；要在測試環境試分支上的模板，要另外以 `naver-test-deployer` 用分支的模板更新 stack（`split-job-service` 的任務 1.8 就是這樣做）。
- `infra/README.md` 的「順序錯了的後果」寫「新增路由時，路由比程式先上線，只是短暫由舊程式回 404」；「回復的下限」表目前沒有和 API 路由有關的映像下限。
- 正式環境的部署角色（`infra/account-bootstrap.yaml` 的 `ManageProdPrefixedFunctions`）對 `prod-photo-resources-*` 已有 `lambda:AddPermission` 與 `lambda:RemovePermission`，註解寫明是給 `prod-api-gateway` 設定呼叫權限；測試環境的部署角色對 `test-*` 也有這兩個動作。新增呼叫權限不需要改帳戶基礎模板。

## Goals / Non-Goals

**Goals:**

- 新增 `GET /api/jobs/{job_id}`、`POST /api/packages`、`GET /api/packages/{package_id}`，分別由任務服務與打包服務直接回應，狀態碼與回應內容和 `POST /api/photos` 的 `status`、`package`、`package_status` 相同。
- 新舊路由用同一份程式產生回應，`POST /api/photos` 的行為與回應逐字不變。
- 兩條查詢路由改用 GET：Web（#68）切換後，輪詢不再需要 CORS 預檢。
- 每條路由有自己的整合與呼叫權限，日後可以分開看指標與節流。

**Non-Goals:**

- Web 改用新路由（#68）。
- 下架 `POST /api/photos` 的 `status`、`package`、`package_status` action（#69）。
- 新路由的路由層級節流：正式環境的 `RouteSettings` 照舊只節流 AI 路由，新路由與 `POST /api/photos` 一樣只受 stage 與帳戶的上限限制；要分開節流時另開變更。
- 修改後端自帶的 CORS 標頭（`response_builder.CORS_HEADERS` 仍是 `POST, OPTIONS`）：API 設定了 CORS 時 API Gateway 會忽略它們，沿用 `restrict-prod-cors-to-github-pages` 的決策「只改 API Gateway，不改後端自帶的 CORS 標頭」。
- 照片函式改經任務服務查任務（#69）。
- 模板的 `RouteKey`、路徑參數名與 Python 路由對照表的比對測試（#158，要在 #68 之前完成）。
- 收掉過渡期的結構（#69）：舊 action 下架後，`packager.client`、照片函式的 `PACKAGER_FUNCTION_NAME` 與呼叫打包服務的權限沒有呼叫者；`packager.api` 的 `{"op": ...}` 信封只剩 `routes.packages` 在同一個行程呼叫；`router.route`／`find_handler` 只服務一條路由；`routes.job_responses`、`routes.package_responses` 各剩一個使用者；任務路由直接呼叫 `jobs.service`、打包路由經內部 API，兩種寫法屆時收成一種。這次經內部 API 是為了保證過渡期新舊路由的回應一致。

## Decisions

### 新路由的 HTTP 處理放在 routes 套件，各服務入口只載入自己的路由模組

新增四個模組，全部放在 `routes/`：

| 模組 | 內容 | 載入它的入口 |
| --- | --- | --- |
| `routes.jobs` | `GET /api/jobs/{job_id}` 的處理 | 任務服務 |
| `routes.job_responses` | 任務進度的回應對照（從 `routes/photos.py` 的 `_handle_status` 搬出） | 照片函式、任務服務 |
| `routes.packages` | `POST /api/packages`、`GET /api/packages/{package_id}` 的處理 | 打包服務 |
| `routes.package_responses` | 打包內部 API 結果的回應對照（從 `routes/photos.py` 搬出） | 照片函式、打包服務 |

`routes/__init__.py` 不再匯入任何子模組，`app.py` 改成明確匯入 `routes.photos` 觸發 `@route` 登記；這樣任務服務載入 `routes.jobs` 時不會連帶載入照片路由（照片路由會載入 `packager.client`）。

- 理由：`02-split-python-backend-by-responsibility` 的決策「模組邊界與依賴方向」把 HTTP 狀態碼與回應形狀集中在路由層（當時只有 `routes/photos.py` 一個 HTTP 入口），`02-split-python-backend-by-responsibility` 的決策「任務規則以具名例外回報，HTTP 對應留在入口」也要求規則層只丟具名例外或回錯誤代號。新路由照同一個原則放在 `routes/`，`jobs/`、`packager/` 仍然不碰 HTTP。對齊計畫的模組規劃也寫了 `routes/jobs.py`、`routes/packages.py`。
- 三個入口各自以清單限定能載入的 `routes` 模組（以 `ImportWalk.reached` 比對，不是列舉禁止的模組，之後新增的路由模組預設不會被任何入口載入）：

  | 入口 | 匯入鏈裡允許的 `routes` 模組 |
  | --- | --- |
  | 照片函式（`app`） | `routes`、`routes.photos`、`routes.job_responses`、`routes.package_responses` |
  | 任務服務（`job_service_app`） | `routes`、`routes.jobs`、`routes.job_responses` |
  | 打包服務（`packager_app`） | `routes`、`routes.packages`、`routes.package_responses` |

  任務服務的載入邊界因此從「不載入 `routes`」改成上表那一列；`split-job-service` 的 Non-Goals 已把「任務服務接 API 路由（HTTP 事件）」留給 #67。打包服務那一列也寫進 spec；照片函式那一列只由測試看守。
- 匯入方向另外以 `disallowed_importers` 看守：只有 `routes/` 底下的模組與三個入口（`app.py`、`job_service_app.py`、`packager_app.py`）可以匯入 `routes` 套件；只有 `routes/` 底下的模組與 `app.py` 可以匯入 `response_builder`。這把「`jobs/`、`packager/` 不碰 HTTP」從 docstring 的約定變成測試；只看載入清單擋不住，例如 `jobs/api.py` 匯入 `routes.job_responses` 仍在任務服務的允許清單裡。
- 替代方案：在服務套件內新增 `jobs/http.py`、`packager/http.py`。不採用：HTTP 對應會分散到規則所在的套件，`packager/api.py` 也寫明它不能匯入 `response_builder`，兩條原則都要改。
- 替代方案：照片函式也登記新路由，再轉給兩個服務。不採用：多一次 Lambda 呼叫，也無法分開看指標，失去這次變更的目的。

### 入口以 requestContext.http 分辨 HTTP 事件，路由以 routeKey 比對

- `router.py` 新增 `is_http_api_event(event) -> bool`：事件是 dict、`requestContext` 是 dict、其中的 `http` 也是 dict 時為 `True`。內部事件（`{"op": ...}`）與背景 worker 事件都沒有 `requestContext`。
- `routes.jobs` 與 `routes.packages` 各自持有「`routeKey` → 處理函式」的對照表，以 API Gateway 事件的 `routeKey`（例如 `GET /api/jobs/{job_id}`）比對，識別碼從 `pathParameters` 取得；對照表找不到時回 404 `{"error": "未知的路徑: <path>"}`，`<path>` 由 `router.extract_route_info` 取得（與照片函式相同），並以 `helper.log_event` 印出一筆 `http_route_unknown` 紀錄（帶 `route_key`），比照 `worker_event_ignored`。API Gateway 只會送出模板設定的路由，走到這裡就代表模板與程式的路由名稱對不上；4xx 不進錯誤監控，這筆紀錄是唯一的線索。模板與程式之間的路由名稱比對測試由 #158 處理。
- 兩個路由模組的入口函式都是 `handle_http_event(event, context)`，與 `jobs.api.handle_request`、`packager.api.handle_request` 保留 `context` 的慣例一致；任務路由目前用不到 `context`。
- 照片函式的路由方式不變（`rawPath` 加上 `find_handler`），沿用 `reject-malformed-request-body` 的決策「先查路由，找到才解析與檢查請求內容」。
- 理由：`routeKey` 是 API Gateway 已經比對好的路由樣板，不必在 Python 再實作一次路徑參數比對；而且 `_routes` 是整個行程共用的登記表，測試在同一個行程載入三個入口時，新路由登記進去會讓照片函式也查得到它們。
- 替代方案：擴充 `router.route` 支援 `{param}` 樣板。不採用：要自己寫樣板比對，也有上面的共用登記表問題。

### 新舊路由共用同一份回應對照

- `routes.job_responses.job_status_response(job_id: str, *, extra_headers=None) -> dict`：內容就是現在 `_handle_status` 在檢查完 `job_id` 之後的部分（呼叫 `jobs.service.get`，把 `JobNotFoundError`、`JobConflictError`、`MalformedJobError` 對應成 404、503、500，其餘回 `{job_id, status, result?}`，`failed` 回 500、其他 200）。`_handle_status` 保留原本的 `if not job_id` 檢查，之後改呼叫這個函式。
- `routes.package_responses`：搬出 `_PACKAGE_ERROR_STATUS_CODES`（改名為公開的 `PACKAGE_ERROR_STATUS_CODES`）、三組欄位清單，以及把內部 API 結果轉成 HTTP 回應的兩個函式 `request_package_response(result: dict) -> dict`、`package_status_response(result: dict, *, extra_headers=None) -> dict`。結果帶 `bad_request`、不認得的代號或形狀不對時，照舊拋出 `workers.ServiceInvocationError`。這個模組只匯入 `response_builder`、`data_models`、`workers` 與 `helper`，不匯入 `packager.api` 或 `packager.service`（照片函式的匯入鏈不能有 `packager.service`）。
- `routes.packages` 在打包服務的行程裡直接呼叫 `packager.api.handle_request(<內部請求>, context)`，內部請求和 `packager.client` 送出的完全相同：`{"op": PackagerOperation.REQUEST_PACKAGE, "job_id": <job_id>, "indices": <請求內容的 indices，沒有時是 None>}` 與 `{"op": PackagerOperation.GET_PACKAGE, "package_id": <package_id>}`，再把結果交給上面兩個函式。
- 理由：`split-packaging-service` 的決策「打包服務的內部 API：request_package 與 get_package」寫明錯誤訊息由打包服務決定、入口只負責把代號對應成狀態碼，#67 讓 API Gateway 直接接到打包服務時同一份訊息可以沿用。經內部 API 處理，驗證順序、錯誤代號與 `unavailable`（任務服務被節流）都和照片函式看到的一樣，兩條路徑的回應不會分岔。
- 替代方案：`routes.packages` 直接呼叫 `packager.service`。不採用：要重寫一次內部 API 的驗證與例外對應。

### 嚴格請求內容檢查抽成共用模組

- 新增 `request_body.py`：把 `app.py` 的 `_read_request_body` 與它用到的 `_reject_non_standard_constant`、`_parse_finite_float`、`_parse_json_object`、`_contains_unencodable_text` 原樣搬過來，公開 `read_request_body(event) -> dict | None` 與 `MALFORMED_BODY_MESSAGE`（值不變：`請求內容格式錯誤，請檢查輸入後再試一次。`）。只匯入標準函式庫與 `helper`。
- `app.py` 與 `routes.packages` 的 `POST /api/packages` 都用它；兩條 GET 路由不讀請求內容。
- 理由：`reject-malformed-request-body` 的決策「先查路由，找到才解析與檢查請求內容」不採用「把檢查放進 `handle_photos`」時寫明「之後新增的路由也應該受到同樣保護」。搬移不改行為，照片函式的既有測試（`tests/test_malformed_request_body.py`）照樣看守。

### GET 回應帶 Cache-Control: no-store

- 兩條 GET 路由的每一個回應（包括 400、404、500、503）都在 headers 加上 `Cache-Control: no-store`。
- `response_builder.build_response(status_code, body, extra_headers=None)` 每次回傳新的 headers dict：內容是 `CORS_HEADERS` 的複本，再加上 `extra_headers`；沒給 `extra_headers` 時內容與現在相同，所以 `POST /api/photos` 的回應逐字不變。`build_cors_preflight` 也回傳新的 dict。兩條 GET 路由只傳 `{"Cache-Control": "no-store"}`。
- 根源在 `build_response` 把模組層級的 `CORS_HEADERS` 原樣交出去：若由每條路由自己記得複製，之後新增要加標頭的路由（例如 #69）忘記一次，同一個執行環境之後的所有回應都會帶上那個標頭，而且只在暖啟動的第二個請求才出現。在源頭改掉，呼叫端就不必知道這件事。
- 理由：GET 回應預設可以被快取，任務進度與打包進度每次都要是最新的，下載連結也有期限。
- 替代方案：由路由自己建立 `{**response["headers"], ...}`。不採用：理由同上。
- 替代方案：不加。不採用：瀏覽器在沒有快取標頭時通常不會重用，但中間的代理或之後加上的 CDN 不一定，明講比較安全，成本只有一個標頭。

### API Gateway 每條路由有自己的整合與呼叫權限，CORS 允許 GET

- 新增三組資源（路由、整合、呼叫權限各一）：

  | 路由 | 邏輯名稱（路由／整合／呼叫權限） | 函式的匯入名稱 | 呼叫權限的 SourceArn 路徑 |
  | --- | --- | --- | --- |
  | `GET /api/jobs/{job_id}` | `JobStatusRoute`／`JobStatusIntegration`／`JobStatusInvokePermission` | `${Environment}-JobServiceFunctionArn` | `/*/*/api/jobs/*` |
  | `POST /api/packages` | `PackageCreateRoute`／`PackageCreateIntegration`／`PackageCreateInvokePermission` | `${Environment}-PackagerFunctionArn` | `/*/*/api/packages` |
  | `GET /api/packages/{package_id}` | `PackageStatusRoute`／`PackageStatusIntegration`／`PackageStatusInvokePermission` | `${Environment}-PackagerFunctionArn` | `/*/*/api/packages/*` |

  邏輯名稱以操作命名，不以資源命名：部署後改名等於刪除再建立，路由與呼叫權限會短暫消失；#69 若在同一個路徑加上別的方法（例如 `POST /api/jobs`），以操作命名才不會撞名。合約測試照這份名稱固定。

  整合照舊是 `AWS_PROXY`、`IntegrationMethod: POST`、payload 2.0、`TimeoutInMillis: 30000`；路由的 `DependsOn` 是自己的呼叫權限；stage 的 `DependsOn` 加上三條新路由（合約測試要求它等於所有不帶條件的路由）。
- SourceArn 的路徑參數一律寫成 `*`：execute-api 的 ARN 用的是實際請求路徑（例如 `.../GET/api/jobs/<任務識別碼>`），寫字面的 `{job_id}` 會讓 API Gateway 沒有權限呼叫函式。
- CORS 的 `CorsAllowMethods`：測試環境由 `[POST]` 改成 `[GET, POST]`，正式環境由 `[POST, OPTIONS]` 改成 `[GET, POST, OPTIONS]`；允許的來源與標頭不變。
- 合約測試（`infra/contract/platform/api_gateway_test.go`）跟著改：路由清單加三條；「每條路由只有 POST」改成「方法只能是 GET 或 POST，不能是 ANY 或 `$default`」；SourceArn 比對時把路由路徑裡的 `{...}` 換成 `*`；CORS 方法的預期值加上 GET。
- 理由：每條路由自己一組，與既有兩條路由一致，也是合約測試「每個整合與呼叫權限只屬於一條路由」的要求；之後要分開節流或移除某條路由時互不影響。

### 兩個 PR 依序上線

1. 後端 PR（`apps/backend/pyproject.toml` 2.2.4 → 2.3.0，minor：服務多了對外的 HTTP 行為）：上面所有 Python 改動、測試與文件。合併後等 Backend CD 成功、三支函式都換成新映像，再進行下一步。
2. 平台 PR（`infra/platform/VERSION` 1.2.0 → 1.3.0，minor：API 多了三條路由）：`api-gateway.yaml`、合約測試、`infra/README.md`。
- 理由：`apps/backend/CLAUDE.md` 規定新增路由時先合併後端並確認 Backend CD 部署成功，再開另一個 PR bump 平台版號並加路由；先上路由的話，請求會打到還不認得 HTTP 事件的舊程式（見 Risks）。平台路由上線後，`prod-photo-resources` 搭配的映像最早只能是 `backend-v2.3.0`，這個回復下限寫進 `infra/README.md` 的「回復的下限」。

## Implementation Contract

**對外行為**

`GET /api/jobs/{job_id}`（任務服務）：

| 情況 | 狀態碼 | 回應內容 |
| --- | --- | --- |
| 任務處理中或已完成 | 200 | `{"job_id", "status", "result"?}`，與 `status` action 相同 |
| 任務已失敗（包括逾期收斂成 `failed`） | 500 | 同上 |
| 任務不存在 | 404 | `{"error": "任務不存在"}` |
| 逾期收斂 3 次都被搶先 | 503 | `{"error": "任務狀態更新發生競爭，請稍後重試。"}` |
| AI 欄位格式錯誤 | 500 | `{"error": "AI 任務資料格式錯誤，無法查詢狀態。"}` |
| `pathParameters.job_id` 缺少、不是字串或是空字串 | 400 | `{"error": "缺少 job_id 參數"}` |

`POST /api/packages`（打包服務），請求內容 `{"job_id": <字串>, "indices": <整數陣列，可省略>}`，其他欄位忽略：

| 情況 | 狀態碼 | 回應內容 |
| --- | --- | --- |
| 請求內容不是合法的 JSON 物件（同照片函式的檢查） | 400 | `{"error": "請求內容格式錯誤，請檢查輸入後再試一次。"}`，不呼叫內部 API |
| `job_id` 缺少、不是字串或是空字串 | 400 | `{"error": "缺少 job_id 參數"}`，不呼叫內部 API |
| 其他 | 同 `package` action | 由 `routes.package_responses.request_package_response` 產生 |

`GET /api/packages/{package_id}`（打包服務）：`package_id` 缺少、不是字串或是空字串回 400 `{"error": "缺少 package_id 參數"}`；其他回應同 `package_status` action，由 `routes.package_responses.package_status_response` 產生。

共通規則：

- 兩條 GET 路由不讀請求內容；它們的每個回應都帶 `Cache-Control: no-store`。`POST /api/packages` 與 `POST /api/photos` 的回應不帶這個標頭。
- 三條路由的回應 headers 其餘部分與 `build_response` 相同（`Content-Type: application/json` 與後端自帶的 CORS 標頭）。
- 服務收到 `routeKey` 不在自己對照表裡的 HTTP 事件：回 404 `{"error": "未知的路徑: <path>"}`，印出一筆 `event` 為 `http_route_unknown`、帶 `route_key` 的紀錄，不呼叫任務規則或內部 API。
- 每次呼叫一開始照舊清空收集的紀錄（`helper.clear_logs()`），HTTP 事件也一樣。

**介面**

- `router.is_http_api_event(event) -> bool`。
- `router.path_parameter(event, name) -> str | None`：`pathParameters[name]` 是非空字串時才回傳，其餘（缺少、型別不對、空字串）回 `None`。
- `response_builder.build_response(status_code, body, extra_headers=None) -> dict`：每次回傳新的 headers dict；`build_cors_preflight()` 也是。
- `request_body.read_request_body(event) -> dict | None`、`request_body.MALFORMED_BODY_MESSAGE`。
- `routes.jobs.handle_http_event(event, context) -> dict`。
- `routes.packages.handle_http_event(event, context) -> dict`（`context` 原樣交給 `packager.api.handle_request`，派送打包 worker 時要用它的 ARN）。
- `routes.job_responses.job_status_response(job_id: str, *, extra_headers=None) -> dict`：`extra_headers` 併進這次回應的標頭，GET 路由以它帶 `Cache-Control: no-store`，舊 action 不傳。
- `routes.package_responses.PACKAGE_ERROR_STATUS_CODES`、`request_package_response(result: dict) -> dict`、`package_status_response(result: dict, *, extra_headers=None) -> dict`（`extra_headers` 同上，失敗回應也帶）。
- `job_service_app.lambda_handler`：清空紀錄 → HTTP 事件交給 `routes.jobs.handle_http_event` → 其他事件照舊交給 `jobs.api.handle_request`。
- `packager_app.lambda_handler`：清空紀錄 → 帶 `_async_worker` 的事件照舊交給 `workers.dispatch` → HTTP 事件交給 `routes.packages.handle_http_event` → 其他事件照舊交給 `packager.api.handle_request`。

**失敗模式**

- `routes.packages` 從內部 API 拿到 `bad_request`、不認得的代號或形狀不對的結果：拋出 `workers.ServiceInvocationError`，這次呼叫以函式錯誤結束（API 回 500），錯誤監控看得到；與照片函式相同。
- 任務規則或內部 API 的其他例外不攔截，同樣以函式錯誤結束。
- 函式本身沒有並行名額（Lambda 拒絕呼叫）時，回應由 API Gateway 產生，函式的程式碼不會執行（見 Risks）。

**驗收方式**

- 新測試 `apps/backend/tests/test_resource_routes.py`：以 `tests/flow_fakes.py` 的 `api_request` 組出帶 `routeKey`、`pathParameters` 的事件（`api_request` 加上這兩個參數，GET 時 `body` 是 `None`），經 `flow_wiring` 的 `handle_event_at` 送進任務服務與打包服務的入口，逐一比對上面三張表；並以同一組假資料比對新舊路由的狀態碼與回應內容相同。
- 標頭共用的看守：`build_response` 兩次呼叫回傳不同的 headers 物件，傳入 `extra_headers` 不會改動 `CORS_HEADERS`；同一個行程先呼叫一條 GET 路由、再呼叫 `POST /api/photos`，後者的 headers 沒有 `Cache-Control`。
- `tests/test_architecture_boundaries.py`：三個入口的匯入鏈各自只含上表允許的 `routes` 模組；只有 `routes/` 與三個入口匯入 `routes`，只有 `routes/` 與 `app.py` 匯入 `response_builder`；`ScanSanityTests` 的預期集合補上新模組（照片函式走得到 `routes.job_responses`、`routes.package_responses`、`request_body`，任務服務走得到 `routes.jobs`，打包服務走得到 `routes.packages`）；打包服務與照片函式原有的規則照舊通過。
- `tests/test_package_forwarding.py` 改從 `routes.package_responses` 匯入 `PACKAGE_ERROR_STATUS_CODES`，其餘既有測試不改斷言即通過。
- 後端：devcontainer 內整套 unittest、`ruff check`、`ruff format --check`、`uv lock --check` 通過。
- 平台：`cfn-lint infra/*.yaml infra/platform/*.yaml` 與 `infra/contract` 的 `go test -race -count=1 ./...` 通過。
- 正式環境：平台 PR 部署後，以既有任務與打包實際呼叫三條路由，結果與舊 action 相同；GitHub Pages 來源的 GET 拿到 `access-control-allow-origin`，其他來源拿不到；三支函式的日誌沒有錯誤。

**範圍**

- 範圍內：上面列出的 Python 模組、`response_builder.py`、兩個服務入口、`app.py` 與 `routes/__init__.py` 的匯入調整、測試、後端文件（`apps/backend/CLAUDE.md`、三份 README、`tests/api.http`）、`api-gateway.yaml`、API Gateway 合約測試、`infra/README.md`、兩個版號，以及把 #69 要接手的事項寫進 #68、#69。
- 範圍外：Web（#68）、舊 action 下架與照片函式改經任務服務（#69）、路由層級節流、模板與 Python 路由名稱的比對測試（#158）、`photo-resources.yaml`、`account-bootstrap.yaml`、Go 函式。

## Risks / Trade-offs

- [函式沒有並行名額時的回應改由 API Gateway 產生] 舊路徑上，打包服務被節流時照片函式回 503「打包服務忙碌中，請稍後再試。」；新路由由 API Gateway 直接呼叫服務，Lambda 拒絕時函式不會執行，狀態碼由 API Gateway 決定。這次查到的 AWS 文件沒有寫明 HTTP API 這時回 500 還是 503，這次沒有實測（未量測）。三支函式都沒有設定保留並行數，只有帳戶層級的上限，推估在現在的流量下少見（未量測，可由各函式的 `Throttles` 指標確認）。實測方式：把測試環境打包服務的保留並行數暫時設成 0，再呼叫 `GET /api/packages/{package_id}`。這次的設計不依賴這個結果；Web 在 #68 切換時要能處理 500 與 503 兩種。
- [新路由打到早於 2.3.0 的程式會靜默回 200] 舊的服務入口把 HTTP 事件當成無法辨識的內部請求，回傳不含 `statusCode` 的 `bad_request` 物件，API Gateway 會把它當成 200 的 JSON 內容回給用戶端；這不是 5xx，日誌也沒有 `ERROR`。#68 之後，Web 會把它當成成功的回應解析。會發生的時機有兩種：平台 PR 比後端先部署，以及平台路由上線後，緊急回復用「目前的模板搭配舊映像」退到早於 `backend-v2.3.0` 的映像。→ 依「兩個 PR 依序上線」的順序部署；`infra/README.md` 的「回復的下限」新增一列寫明這個映像下限，並修正「順序錯了的後果」那句「只是短暫由舊程式回 404」（對這兩支服務函式不成立）。Web 切換（#68）之後，`prod-api-gateway` 的回復下限也從 `platform-v1.0.0` 移到 `platform-v1.3.0`，這點寫進 #68。
- [兩個匯出有了匯入方] 平台 PR 部署後，photo-resources stack 不能再改名或移除 `<環境>-JobServiceFunctionArn`、`<環境>-PackagerFunctionArn`。→ 寫進 `infra/README.md` 的匯出表。
- [任務服務的逾時比整合逾時短] 任務服務逾時 10 秒，整合逾時 30 秒；逾時的話 API 回 500，而舊路徑是照片函式（逾時 120 秒）被整合逾時切斷。2026-12-15 正式環境量到任務服務最長一次呼叫 98 毫秒（3 次呼叫，量測值），離 10 秒很遠，不另外處理。
- [失敗回 500 的語意會定型] 已失敗的任務與打包照舊回 500，和資料格式錯誤、API Gateway 自己產生的函式錯誤同一個狀態碼，Web 目前靠回應內容分辨。這次維持與舊 action 一致；#68 讓 Web 改用新路由之後，這個語意就跟著新路由定型，若要改成 200，成本最低的時點是 #68 之前。
- [整個 API 的 CORS 需求放在 `backend-ai-photo-parser`] 既有狀況：每加一條路由都要改這份 spec 的「The AI route answers cross-origin requests in production」。這次照舊修改它，下次新增路由時再考慮搬到 `infrastructure-environments`。

## Migration Plan

1. 合併後端 PR → Backend CD 部署 → 確認 `backend-v2.3.0` 建立，三支函式的映像 tag 相同且 LastModified 在這次部署之後；這時 API 還沒有新路由，`POST /api/photos` 照舊。
2. 合併平台 PR → Platform CD 部署 `prod-api-gateway` → 確認 `platform-v1.3.0` 建立，以正式環境驗收（見 Implementation Contract 的驗收方式）。
3. 回復：平台 PR 有問題時，revert 並 bump 平台 patch 版號（1.3.1）重新部署，路由與整合、呼叫權限會隨模板定義一起刪除；Web 還沒用新路由，回復不影響使用者。後端 PR 有問題時同樣 revert 並 bump patch 版號；平台路由若已上線，要先回復平台，否則三條新路由會打到舊程式而靜默回 200（見 Risks）。
